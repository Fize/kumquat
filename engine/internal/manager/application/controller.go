/*
Copyright 2025.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package application

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/record"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"

	"k8s.io/client-go/util/retry"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/fize/kumquat/engine/internal/manager/application/overrides"
	"github.com/fize/kumquat/engine/internal/manager/cluster"
	managermetrics "github.com/fize/kumquat/engine/internal/manager/metrics"
	rollout "github.com/fize/kumquat/engine/internal/manager/rollout"
	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	"github.com/fize/kumquat/engine/pkg/observability"
	"github.com/fize/kumquat/engine/pkg/util/labels"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

type ApplicationReconciler struct {
	client.Client
	APIReader          client.Reader
	Scheme             *runtime.Scheme
	ClientManager      *cluster.ClientManager
	Recorder           record.EventRecorder
	RolloutCoordinator *RolloutCoordinator
	RolloutStatusAggr  *RolloutStatusAggregator
}

// +kubebuilder:rbac:groups=apps.kumquat.io,resources=applications,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=apps.kumquat.io,resources=applications/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=apps.kumquat.io,resources=applications/finalizers,verbs=update
// +kubebuilder:rbac:groups="",resources=events,verbs=create;patch

const (
	ApplicationFinalizer = "apps.kumquat.io/finalizer"
)

func (r *ApplicationReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := observability.TraceLogger(ctx, log.FromContext(ctx))

	var app appsv1alpha1.Application
	if err := r.Get(ctx, req.NamespacedName, &app); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	ctx, span := observability.Tracer().Start(ctx, "ApplicationReconcile",
		trace.WithAttributes(
			attribute.String("application.name", app.Name),
			attribute.String("application.namespace", app.Namespace),
		),
	)
	defer span.End()

	appList := &appsv1alpha1.ApplicationList{}
	if err := r.List(ctx, appList); err == nil {
		managermetrics.SetManagedApplicationTotal(len(appList.Items))
	}

	if !app.DeletionTimestamp.IsZero() {
		return r.reconcileDelete(ctx, &app)
	}

	if !controllerutil.ContainsFinalizer(&app, ApplicationFinalizer) {
		if err := r.patchApplicationControl(ctx, &app, func(fresh *appsv1alpha1.Application) error {
			controllerutil.AddFinalizer(fresh, ApplicationFinalizer)
			return nil
		}); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}

	if app.Spec.Workload.APIVersion == "" || app.Spec.Workload.Kind == "" || len(app.Spec.Template.Raw) == 0 {
		logger.Error(nil, "Application spec is invalid", "name", app.Name)
		app.Status.SchedulingPhase = appsv1alpha1.Failed
		meta.SetStatusCondition(&app.Status.Conditions, metav1.Condition{
			Type:               "Validated",
			Status:             metav1.ConditionFalse,
			Reason:             "InvalidSpec",
			Message:            "Application spec is invalid: missing apiVersion, kind or template",
			ObservedGeneration: app.Generation,
		})
		if err := r.Status().Update(ctx, &app); err != nil {
			logger.Error(err, "Failed to update application status")
		}
		return ctrl.Result{}, nil
	}

	if err := r.reconcileRolloutTransition(ctx, &app); err != nil {
		return ctrl.Result{}, err
	}

	currentClusters := make(map[string]bool)
	cumulativeReplicas := int32(0)

	topologyList := make([]appsv1alpha1.ClusterTopology, len(app.Status.Placement.Topology))
	copy(topologyList, app.Status.Placement.Topology)
	sort.Slice(topologyList, func(i, j int) bool {
		return topologyList[i].Name < topologyList[j].Name
	})

	// applyErrs holds, per cluster, why the workload could not be applied.
	// Configs and Secrets come first: a workload must never reach a cluster
	// before the ConfigMaps and Secrets its pods read.
	applyErrs := map[string]error{}
	for _, topology := range topologyList {
		var clusterObj clusterv1alpha1.ManagedCluster
		if err := r.Get(ctx, client.ObjectKey{Name: topology.Name}, &clusterObj); err != nil {
			if errors.IsNotFound(err) {
				continue
			}
			return ctrl.Result{}, err
		}
		targetClient, err := r.ClientManager.GetClient(ctx, topology.Name)
		if err != nil {
			continue
		}
		if err := prepareCluster(ctx, targetClient, &app, &clusterObj); err != nil {
			logger.Error(err, "Failed to prepare cluster for workload", "cluster", topology.Name)
			applyErrs[topology.Name] = err
		}
	}

	if app.Spec.RolloutStrategy != nil {
		// Persist cleanup intent before the first target write; a later failure must not orphan earlier targets.
		cleanupCoverageChanged := false
		for _, t := range app.Status.Placement.Topology {
			present := false
			for _, name := range app.Status.AppliedClusters {
				if name == t.Name {
					present = true
					break
				}
			}
			if !present {
				app.Status.AppliedClusters = append(app.Status.AppliedClusters, t.Name)
				cleanupCoverageChanged = true
			}
		}
		if cleanupCoverageChanged {
			sort.Strings(app.Status.AppliedClusters)
			if err := r.Status().Update(ctx, &app); err != nil {
				return ctrl.Result{}, err
			}
		}
		if r.RolloutCoordinator == nil {
			return ctrl.Result{}, fmt.Errorf("rollout coordinator is not initialized")
		}
		// The coordinator preflights every target before its first write, so
		// one unprepared cluster holds the whole rollout back; the per-cluster
		// failures still reach the status below.
		if len(applyErrs) == 0 {
			rolloutErr := r.RolloutCoordinator.ReconcileRollout(ctx, &app, app.Status.Placement.Topology)
			if err := r.persistRolloutStatus(ctx, &app); err != nil {
				return ctrl.Result{}, stderrors.Join(rolloutErr, err)
			}
			if rolloutErr != nil {
				return ctrl.Result{}, rolloutErr
			}
		}
	}

	for i, topology := range topologyList {
		currentClusters[topology.Name] = true
		startTime := time.Now()

		// Sequential Rollout Check for StatefulSet
		// We check if the previous cluster in the topology is healthy before proceeding to the current one.
		if app.Spec.RolloutStrategy == nil && app.Spec.Workload.Kind == "StatefulSet" && i > 0 {
			prevClusterName := topologyList[i-1].Name
			// Find status for previous cluster
			prevHealthy := false
			for _, status := range app.Status.ClustersStatus {
				if status.ClusterName == prevClusterName {
					if status.Phase == appsv1alpha1.ClusterPhaseHealthy {
						prevHealthy = true
					}
					break
				}
			}

			if !prevHealthy {
				// Stop processing subsequent clusters if previous one is not healthy.
				// We log this decision but don't return an error to allow requeue.
				// We might want to set a condition on the Application status indicating it's paused?
				// For now, we update status for the current cluster to indicate it's pending specific condition.
				// Actually, simply breaking the loop means we don't reconcile (create/patch) resources on this cluster.
				// This effectively holds the rollout.
				// NOTE: This assumes the scheduler doesn't shuffle topology order randomly.
				logger.Info("Pausing rollout: previous cluster not healthy", "current", topology.Name, "previous", prevClusterName)
				r.Recorder.Eventf(&app, "Warning", "SequentialRolloutPaused", "Paused rollout to %s because previous cluster %s is not healthy", topology.Name, prevClusterName)

				// We should probably mark this cluster status as Progressing/Pending if we can,
				// but since we break, we won't reach status update logic for this cluster.
				// Existing status will persist.
				break
			}
		}

		var clusterObj clusterv1alpha1.ManagedCluster
		if err := r.Get(ctx, client.ObjectKey{Name: topology.Name}, &clusterObj); err != nil {
			if errors.IsNotFound(err) {
				logger.Info("Cluster not found, skipping", "cluster", topology.Name)
				continue
			}
			return ctrl.Result{}, err
		}

		targetClient, err := r.ClientManager.GetClient(ctx, topology.Name)
		if err != nil {
			logger.Error(err, "Failed to get client for cluster", "cluster", topology.Name)
			continue
		}

		ordinalStart := int32(0)
		if app.Spec.Workload.Kind == "StatefulSet" {
			ordinalStart = cumulativeReplicas
			cumulativeReplicas += topology.Replicas
		}

		if _, failed := applyErrs[topology.Name]; failed {
			continue
		}

		if app.Spec.RolloutStrategy == nil {
			if err := r.reconcileWorkload(ctx, targetClient, &app, &clusterObj, ordinalStart); err != nil {
				// One cluster failing must not hold back the others or hide
				// behind a stale status: record it and carry on.
				logger.Error(err, "Failed to reconcile workload on cluster", "cluster", topology.Name)
				managermetrics.RecordWorkloadDeploy(app.Name, topology.Name, app.Spec.Workload.Kind, "error", time.Since(startTime))
				observability.SpanError(ctx, err)
				applyErrs[topology.Name] = err
				continue
			}
		}
		managermetrics.RecordWorkloadDeploy(app.Name, topology.Name, app.Spec.Workload.Kind, "success", time.Since(startTime))

		if err := r.reconcileResiliency(ctx, targetClient, &app); err != nil {
			logger.Error(err, "Failed to reconcile PDB on cluster", "cluster", topology.Name)
			applyErrs[topology.Name] = err
			continue
		}

	}

	for _, oldCluster := range app.Status.AppliedClusters {
		if !currentClusters[oldCluster] {
			logger.Info("Removing workload from cluster no longer in placement", "cluster", oldCluster)
			targetClient, err := r.ClientManager.GetClient(ctx, oldCluster)
			if err != nil {
				// If the cluster object is gone, we can't clean up, so we skip and allow status update to remove it.
				// GetClient returns wrapped error, so we verify using standard IsNotFound check which supports unwrapping.
				if errors.IsNotFound(err) || (err != nil && strings.Contains(err.Error(), "not found")) {
					logger.Info("Cluster object not found during cleanup, skipping", "cluster", oldCluster)
					continue
				}

				logger.Error(err, "Failed to get client for cluster during cleanup", "cluster", oldCluster)
				return ctrl.Result{}, err
			}

			if r.RolloutCoordinator == nil {
				return ctrl.Result{}, fmt.Errorf("rollout coordinator is not initialized")
			}
			if err := r.RolloutCoordinator.DeleteRollout(ctx, &app, []string{oldCluster}); err != nil {
				return ctrl.Result{}, err
			}

			u := &unstructured.Unstructured{}
			u.SetAPIVersion(app.Spec.Workload.APIVersion)
			u.SetKind(app.Spec.Workload.Kind)
			u.SetName(app.Name)
			u.SetNamespace(app.Namespace)

			if err := targetClient.Delete(ctx, u); err != nil {
				if !errors.IsNotFound(err) {
					logger.Error(err, "Failed to delete workload on cluster during cleanup", "cluster", oldCluster)
					return ctrl.Result{}, err
				}
			}
			if err := deleteConfigs(ctx, targetClient, &app); err != nil {
				logger.Error(err, "Failed to delete configs on cluster during cleanup", "cluster", oldCluster)
				return ctrl.Result{}, err
			}
		}
	}

	var newAppliedClusters []string
	for c := range currentClusters {
		newAppliedClusters = append(newAppliedClusters, c)
	}
	sort.Strings(newAppliedClusters)

	var globalReady int32
	var globalReplicas int32
	var clusterStatuses []appsv1alpha1.ClusterStatus

	for _, clusterName := range newAppliedClusters {
		cs := appsv1alpha1.ClusterStatus{
			ClusterName: clusterName,
			Phase:       appsv1alpha1.ClusterPhaseUnknown,
		}

		for _, previous := range app.Status.ClustersStatus {
			if previous.ClusterName == clusterName {
				cs.Rollout = previous.Rollout
				break
			}
		}
		if err, failed := applyErrs[clusterName]; failed {
			cs.Phase = appsv1alpha1.ClusterPhaseFailed
			cs.Message = fmt.Sprintf("Failed to apply: %v", err)
			clusterStatuses = append(clusterStatuses, cs)
			continue
		}
		if cs.Rollout != nil && cs.Rollout.Phase == appsv1alpha1.RolloutPhasePending {
			cs.Phase = appsv1alpha1.ClusterPhaseProgressing
			clusterStatuses = append(clusterStatuses, cs)
			continue
		}
		targetClient, err := r.ClientManager.GetClient(ctx, clusterName)
		if err != nil {
			cs.Message = fmt.Sprintf("Failed to get client: %v", err)
			clusterStatuses = append(clusterStatuses, cs)
			continue
		}

		u := &unstructured.Unstructured{}
		u.SetAPIVersion(app.Spec.Workload.APIVersion)
		u.SetKind(app.Spec.Workload.Kind)
		u.SetName(app.Name)
		u.SetNamespace(app.Namespace)

		if err := targetClient.Get(ctx, client.ObjectKey{Name: app.Name, Namespace: app.Namespace}, u); err != nil {
			cs.Message = fmt.Sprintf("Failed to get workload: %v", err)
			clusterStatuses = append(clusterStatuses, cs)
			continue
		}

		replicas, found, _ := unstructured.NestedInt64(u.Object, "status", "replicas")
		if !found {
			replicas = 0
		}
		readyReplicas, found, _ := unstructured.NestedInt64(u.Object, "status", "readyReplicas")
		if !found {
			readyReplicas = 0
		}
		availableReplicas, found, _ := unstructured.NestedInt64(u.Object, "status", "availableReplicas")
		if !found {
			availableReplicas = 0
		}

		cs.Replicas = int32(replicas)
		cs.ReadyReplicas = int32(readyReplicas)
		cs.AvailableReplicas = int32(availableReplicas)

		if cs.Replicas == cs.ReadyReplicas && cs.Replicas > 0 {
			cs.Phase = appsv1alpha1.ClusterPhaseHealthy
		} else {
			cs.Phase = appsv1alpha1.ClusterPhaseProgressing
		}

		clusterStatuses = append(clusterStatuses, cs)

		globalReady += cs.ReadyReplicas
		if app.Spec.Replicas != nil {
			globalReplicas += *app.Spec.Replicas
		} else {
			globalReplicas += cs.Replicas
		}

		managermetrics.RecordStatusSync(app.Name, clusterName, "success")
	}

	managermetrics.ClearApplicationHealthPhase(app.Name)
	for _, cs := range clusterStatuses {
		managermetrics.SetApplicationHealthPhase(app.Name, string(cs.Phase))
	}

	patch := client.MergeFrom(app.DeepCopy())

	app.Status.AppliedClusters = newAppliedClusters
	app.Status.GlobalReadyReplicas = globalReady
	var totalDesired int32
	if app.Status.Placement.Topology != nil {
		for _, t := range app.Status.Placement.Topology {
			totalDesired += t.Replicas
		}
	}
	app.Status.GlobalReplicas = totalDesired
	app.Status.ClustersStatus = clusterStatuses
	if len(applyErrs) > 0 {
		app.Status.HealthPhase = appsv1alpha1.PartiallyFailed
	} else if app.Status.HealthPhase == appsv1alpha1.PartiallyFailed {
		app.Status.HealthPhase = HealthPhaseOf(clusterStatuses)
	}

	// RolloutCoordinator already observed every started target; Pending targets have no workload yet.

	if err := r.Status().Patch(ctx, &app, patch); err != nil {
		return ctrl.Result{}, err
	}

	// Superseded ConfigMaps go once no pod reads them. A failure here costs
	// only space, so it is logged and retried on the next reconcile.
	for _, clusterName := range newAppliedClusters {
		if _, failed := applyErrs[clusterName]; failed {
			continue
		}
		var clusterObj clusterv1alpha1.ManagedCluster
		if err := r.Get(ctx, client.ObjectKey{Name: clusterName}, &clusterObj); err != nil {
			continue
		}
		targetClient, err := r.ClientManager.GetClient(ctx, clusterName)
		if err != nil {
			continue
		}
		if err := collectConfigs(ctx, targetClient, &app, &clusterObj); err != nil {
			logger.Error(err, "Failed to collect superseded configs", "cluster", clusterName)
		}
	}

	if len(applyErrs) > 0 {
		names := make([]string, 0, len(applyErrs))
		for name := range applyErrs {
			names = append(names, name)
		}
		sort.Strings(names)
		errs := make([]error, len(names))
		for i, name := range names {
			errs[i] = fmt.Errorf("cluster %s: %w", name, applyErrs[name])
		}
		if r.Recorder != nil {
			r.Recorder.Eventf(&app, "Warning", "ApplyFailed", "Failed to apply to %s", strings.Join(names, ", "))
		}
		return ctrl.Result{}, stderrors.Join(errs...)
	}

	if app.Spec.RolloutStrategy != nil {
		return ctrl.Result{RequeueAfter: 2 * time.Second}, nil
	}
	return ctrl.Result{}, nil
}

func (r *ApplicationReconciler) reconcileDelete(ctx context.Context, app *appsv1alpha1.Application) (ctrl.Result, error) {
	logger := log.FromContext(ctx)
	var errs []error
	if r.RolloutCoordinator == nil {
		errs = append(errs, fmt.Errorf("rollout coordinator is not initialized"))
	}

	// 1. Iterate over AppliedClusters - these are the clusters where we actually deployed something
	// Using AppliedClusters instead of Topology ensures we don't leave orphans if the user
	// removed a cluster from topology just before deleting the Application.
	for _, clusterName := range app.Status.AppliedClusters {
		// A cluster that no longer exists cannot be reached, and its deletion
		// already required it to be stopped or emptied; nothing is left to
		// clean up there.
		var managed clusterv1alpha1.ManagedCluster
		if err := r.Get(ctx, client.ObjectKey{Name: clusterName}, &managed); errors.IsNotFound(err) {
			logger.Info("Cluster no longer exists; skipping its cleanup", "cluster", clusterName)
			continue
		} else if err != nil {
			errs = append(errs, err)
			continue
		}
		targetClient, err := r.ClientManager.GetClient(ctx, clusterName)
		if err != nil {
			logger.Error(err, "Failed to get client for cluster during deletion", "cluster", clusterName)
			errs = append(errs, err)
			continue
		}

		u := &unstructured.Unstructured{}
		u.SetAPIVersion(app.Spec.Workload.APIVersion)
		u.SetKind(app.Spec.Workload.Kind)
		u.SetName(app.Name)
		u.SetNamespace(app.Namespace)

		retainRecovery := r.RolloutCoordinator == nil
		if r.RolloutCoordinator != nil {
			cleanupErr := r.RolloutCoordinator.DeleteRollout(ctx, app, []string{clusterName})
			if cleanupErr != nil {
				errs = append(errs, cleanupErr)
			}
			retainRecovery = stderrors.Is(cleanupErr, rollout.ErrRecoveryRequired)
		}
		if !retainRecovery {
			if err := targetClient.Delete(ctx, u); err != nil {
				if !errors.IsNotFound(err) {
					logger.Error(err, "Failed to delete workload on cluster", "cluster", clusterName)
					errs = append(errs, err)
				}
			}

			if err := targetClient.Get(ctx, client.ObjectKeyFromObject(u), u); err == nil {
				errs = append(errs, fmt.Errorf("workload cleanup pending on %s", clusterName))
			} else if !errors.IsNotFound(err) {
				errs = append(errs, err)
			}
			if err := deleteConfigs(ctx, targetClient, app); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", clusterName, err))
			}
		}
		if app.Spec.Resiliency != nil {
			pdb := &unstructured.Unstructured{}
			pdb.SetAPIVersion("policy/v1")
			pdb.SetKind("PodDisruptionBudget")
			pdb.SetName(app.Name)
			pdb.SetNamespace(app.Namespace)

			if err := targetClient.Delete(ctx, pdb); err != nil {
				if !errors.IsNotFound(err) {
					logger.Error(err, "Failed to delete PDB on cluster", "cluster", clusterName)
					errs = append(errs, err)
				}
			}
			if err := targetClient.Get(ctx, client.ObjectKeyFromObject(pdb), pdb); err == nil {
				errs = append(errs, fmt.Errorf("PDB cleanup pending on %s", clusterName))
			} else if !errors.IsNotFound(err) {
				errs = append(errs, err)
			}
		}
	}

	// 2. If any errors occurred, do NOT remove the finalizer to ensure retry.
	if len(errs) > 0 {
		return ctrl.Result{}, stderrors.Join(errs...)
	}

	if err := r.patchApplicationControl(ctx, app, func(fresh *appsv1alpha1.Application) error {
		if !reflect.DeepEqual(fresh.Status.AppliedClusters, app.Status.AppliedClusters) || len(fresh.Status.RoutingClaims) != 0 {
			return fmt.Errorf("application cleanup coverage changed; retry deletion")
		}
		controllerutil.RemoveFinalizer(fresh, ApplicationFinalizer)
		return nil
	}); err != nil {
		return ctrl.Result{}, err
	}

	managermetrics.ClearApplicationHealthPhase(app.Name)
	return ctrl.Result{}, nil
}

func (r *ApplicationReconciler) reconcileWorkload(ctx context.Context, cli client.Client, app *appsv1alpha1.Application, cluster *clusterv1alpha1.ManagedCluster, ordinalStart int32) error {
	if app.Spec.RolloutStrategy != nil {
		if r.RolloutCoordinator == nil || r.RolloutCoordinator.Adapters[app.Spec.RolloutStrategy.Provider] == nil {
			return fmt.Errorf("rollout adapter is not initialized")
		}
		if r.RolloutCoordinator.Adapters[app.Spec.RolloutStrategy.Provider].OwnsCanonicalWorkload() {
			return nil
		}
	}
	if app.Spec.RolloutStrategy == nil && app.Spec.Workload.APIVersion == "apps/v1" && app.Spec.Workload.Kind == "Deployment" {
		if r.RolloutCoordinator == nil {
			return fmt.Errorf("rollout adapters are not initialized")
		}
		var cleanupErrs []error
		// Every provider owns its state query; Application never interprets provider markers.
		for _, provider := range registeredRolloutProviders(r.RolloutCoordinator.Adapters) {
			adapter := r.RolloutCoordinator.Adapters[provider]
			if adapter == nil {
				cleanupErrs = append(cleanupErrs, fmt.Errorf("missing rollout adapter %s", provider))
				continue
			}
			pending, err := adapter.OwnedState(ctx, app, RolloutTarget{Client: cli, Cluster: cluster.Name})
			if err != nil {
				cleanupErrs = append(cleanupErrs, err)
			}
			if pending {
				cleanupErrs = append(cleanupErrs, fmt.Errorf("native rollout cleanup required before removing rolloutStrategy; restore strategy or delete the Application"))
			}
		}
		if len(cleanupErrs) > 0 {
			return stderrors.Join(cleanupErrs...)
		}
	}

	log.FromContext(ctx).Info("Reconciling workload", "template", app.Spec.Template)
	u, err := renderWorkload(ctx, cli, app, cluster, ordinalStart)
	if err != nil {
		return err
	}

	// Set OwnerReference only if local cluster; remote clusters cannot reference non-existent manager objects.
	if cli == r.Client {
		if err := controllerutil.SetControllerReference(app, u, r.Scheme); err != nil {
			return err
		}
	}

	// Server-Side Apply to avoid Read-Modify-Write conflicts.
	if err := cli.Patch(ctx, u, client.Apply, client.FieldOwner("application-controller"), client.ForceOwnership); err != nil {
		if errors.IsNotFound(err) || strings.Contains(err.Error(), "apply patches are not supported") {
			if err := cli.Create(ctx, u); err != nil {
				return err
			}
		} else {
			return err
		}
	}

	condition := metav1.Condition{
		Type:    "ClusterStatus-" + cluster.Name,
		Status:  metav1.ConditionTrue,
		Reason:  "WorkloadDeployed",
		Message: "Workload successfully deployed to cluster",
	}

	existingCondition := meta.FindStatusCondition(app.Status.Conditions, condition.Type)
	if existingCondition != nil &&
		existingCondition.Status == condition.Status &&
		existingCondition.Reason == condition.Reason &&
		existingCondition.Message == condition.Message {
		condition.LastTransitionTime = existingCondition.LastTransitionTime
	} else {
		condition.LastTransitionTime = metav1.Now()
	}

	meta.SetStatusCondition(&app.Status.Conditions, condition)
	patch := &appsv1alpha1.Application{
		TypeMeta: metav1.TypeMeta{
			APIVersion: appsv1alpha1.GroupVersion.String(),
			Kind:       "Application",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      app.Name,
			Namespace: app.Namespace,
		},
		Status: appsv1alpha1.ApplicationStatus{
			Conditions: []metav1.Condition{condition},
		},
	}

	if err := r.Status().Patch(ctx, patch, client.Apply, client.FieldOwner("application-controller-"+cluster.Name)); err != nil {
		if strings.Contains(err.Error(), "apply patches are not supported") {
			return r.Status().Update(ctx, app)
		}
		return err
	}
	return nil
}

// renderWorkload is the only way a workload for a cluster is built, whether the
// application controller or a rollout adapter applies it.
func renderWorkload(ctx context.Context, cli client.Client, app *appsv1alpha1.Application, cluster *clusterv1alpha1.ManagedCluster, ordinalStart int32) (*unstructured.Unstructured, error) {
	u := &unstructured.Unstructured{}
	u.SetAPIVersion(app.Spec.Workload.APIVersion)
	u.SetKind(app.Spec.Workload.Kind)
	u.SetName(app.Name)
	u.SetNamespace(app.Namespace)
	labels.CopyBusinessIdentity(u, app)

	if err := (&ApplicationReconciler{}).configureWorkload(u, app.Spec, ordinalStart); err != nil {
		return nil, err
	}
	if err := preserveLiveWorkloadSelector(ctx, cli, u, app.Spec.Selector != nil); err != nil {
		return nil, err
	}
	if err := configureImmutablePodIdentity(u, labels.ImmutablePodIdentity(app)); err != nil {
		return nil, err
	}

	matching, err := overrides.Matching(app, cluster.Labels)
	if err != nil {
		return nil, err
	}
	configs, err := renderConfigs(app, matching)
	if err != nil {
		return nil, err
	}
	path := appsv1alpha1.PodTemplatePath(app.Spec.Workload.Kind)
	raw, found, err := unstructured.NestedMap(u.Object, path...)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("%s has no pod template", app.Spec.Workload.Kind)
	}
	var tpl corev1.PodTemplateSpec
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(raw, &tpl); err != nil {
		return nil, err
	}
	if err := finalizePodTemplate(&tpl, app, cluster.Name, matching, configs); err != nil {
		return nil, err
	}
	out, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&tpl)
	if err != nil {
		return nil, err
	}
	unstructured.RemoveNestedField(out, "metadata", "creationTimestamp")
	if err := unstructured.SetNestedMap(u.Object, out, path...); err != nil {
		return nil, err
	}
	return u, nil
}

// prepareCluster makes a cluster ready for the workload: its ConfigMaps exist
// and every Secret the pods need is there. A failure keeps the workload off
// the cluster rather than leaving pods stuck on a missing reference.
func prepareCluster(ctx context.Context, cli client.Client, app *appsv1alpha1.Application, cluster *clusterv1alpha1.ManagedCluster) error {
	matching, err := overrides.Matching(app, cluster.Labels)
	if err != nil {
		return err
	}
	configs, err := renderConfigs(app, matching)
	if err != nil {
		return err
	}
	var tpl corev1.PodTemplateSpec
	if err := json.Unmarshal(app.Spec.Template.Raw, &tpl); err != nil {
		return err
	}
	if err := finalizePodTemplate(&tpl, app, cluster.Name, matching, configs); err != nil {
		return err
	}
	if err := checkSecrets(ctx, cli, app.Namespace, requiredSecrets(&tpl.Spec)); err != nil {
		return err
	}
	return ensureConfigs(ctx, cli, configs)
}

// collectConfigs removes the ConfigMaps of a cluster no pod needs any more.
func collectConfigs(ctx context.Context, cli client.Client, app *appsv1alpha1.Application, cluster *clusterv1alpha1.ManagedCluster) error {
	matching, err := overrides.Matching(app, cluster.Labels)
	if err != nil {
		return err
	}
	configs, err := renderConfigs(app, matching)
	if err != nil {
		return err
	}
	return gcConfigs(ctx, cli, app, configs)
}

func preserveLiveWorkloadSelector(ctx context.Context, cli client.Client, desired *unstructured.Unstructured, selectorExplicit bool) error {
	live := &unstructured.Unstructured{}
	live.SetGroupVersionKind(desired.GroupVersionKind())
	if err := cli.Get(ctx, client.ObjectKeyFromObject(desired), live); err != nil {
		if errors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("read live workload selector: %w", err)
	}
	if desired.GetKind() == "StatefulSet" {
		serviceName, found, err := unstructured.NestedString(live.Object, "spec", "serviceName")
		if err != nil {
			return fmt.Errorf("read live StatefulSet serviceName: %w", err)
		}
		if found && serviceName != "" {
			if err := unstructured.SetNestedField(desired.Object, serviceName, "spec", "serviceName"); err != nil {
				return err
			}
		}
	}
	liveSelector, found, err := unstructured.NestedMap(live.Object, "spec", "selector")
	if err != nil {
		return fmt.Errorf("read live workload selector: %w", err)
	}
	if !found || len(liveSelector) == 0 {
		return nil
	}
	desiredSelector, desiredFound, err := unstructured.NestedMap(desired.Object, "spec", "selector")
	if err != nil {
		return err
	}
	if selectorExplicit && (!desiredFound || !reflect.DeepEqual(liveSelector, desiredSelector)) {
		return errors.NewBadRequest("unsupported immutable workload selector change")
	}
	return unstructured.SetNestedMap(desired.Object, liveSelector, "spec", "selector")
}

func (r *ApplicationReconciler) configureWorkload(u *unstructured.Unstructured, spec appsv1alpha1.ApplicationSpec, ordinalStart int32) error {
	var templateMap map[string]interface{}
	if err := json.Unmarshal(spec.Template.Raw, &templateMap); err != nil {
		return err
	}

	kind := u.GetKind()
	templatePath := appsv1alpha1.PodTemplatePath(kind)

	if err := unstructured.SetNestedField(u.Object, templateMap, templatePath...); err != nil {
		return err
	}
	if kind == "Job" || kind == "CronJob" {
		policyPath := append(templatePath, "spec", "restartPolicy")
		policy, found, err := unstructured.NestedString(u.Object, policyPath...)
		if err != nil {
			return err
		}
		if !found || policy == "" {
			policy = "Never"
			if kind == "CronJob" {
				policy = "OnFailure"
			}
			if err := unstructured.SetNestedField(u.Object, policy, policyPath...); err != nil {
				return err
			}
		}
		if policy != "Never" && policy != "OnFailure" {
			return fmt.Errorf("%s pod template restartPolicy must be Never or OnFailure, got %q", kind, policy)
		}
	}

	templateLabels, found, err := unstructured.NestedStringMap(u.Object, append(templatePath, "metadata", "labels")...)
	if err == nil && found {
		currentSelector, found, _ := unstructured.NestedMap(u.Object, "spec", "selector")
		if !found || len(currentSelector) == 0 {
			matchLabels := make(map[string]interface{})
			for _, key := range []string{labels.ApplicationIDKey, labels.WorkspaceIDKey, labels.ManagedByKey} {
				if value := templateLabels[key]; value != "" {
					matchLabels[key] = value
				}
			}

			selector := map[string]interface{}{
				"matchLabels": matchLabels,
			}
			if len(matchLabels) > 0 && (kind == "Deployment" || kind == "StatefulSet" || kind == "DaemonSet" || kind == "ReplicaSet" || kind == "CloneSet") {
				if err := unstructured.SetNestedField(u.Object, selector, "spec", "selector"); err != nil {
					return err
				}
			}
		}
	}

	// 2. Kind-specific logic
	switch kind {
	case "CronJob":
		if spec.Schedule != "" {
			if err := unstructured.SetNestedField(u.Object, spec.Schedule, "spec", "schedule"); err != nil {
				return err
			}
		}
		if spec.JobAttributes != nil {
			if err := applyJobAttributes(u, spec.JobAttributes, "spec", "jobTemplate", "spec"); err != nil {
				return err
			}
			if err := applyCronJobAttributes(u, spec.JobAttributes); err != nil {
				return err
			}
		}

	case "Job":
		if spec.JobAttributes != nil {
			if err := applyJobAttributes(u, spec.JobAttributes, "spec"); err != nil {
				return err
			}
		}
		if spec.Replicas != nil && (spec.JobAttributes == nil || spec.JobAttributes.Parallelism == nil) {
			if err := unstructured.SetNestedField(u.Object, int64(*spec.Replicas), "spec", "parallelism"); err != nil {
				return err
			}
		}

	default:
		if kind == "StatefulSet" {
			serviceName, found, err := unstructured.NestedString(u.Object, "spec", "serviceName")
			if err != nil {
				return err
			}
			if !found || serviceName == "" {
				if err := unstructured.SetNestedField(u.Object, u.GetName(), "spec", "serviceName"); err != nil {
					return err
				}
			}
		}
		if spec.Selector != nil {
			selectorMap, err := runtime.DefaultUnstructuredConverter.ToUnstructured(spec.Selector)
			if err != nil {
				return err
			}
			if err := unstructured.SetNestedField(u.Object, selectorMap, "spec", "selector"); err != nil {
				return err
			}
		}

		if spec.Replicas != nil && kind != "DaemonSet" {
			if err := unstructured.SetNestedField(u.Object, int64(*spec.Replicas), "spec", "replicas"); err != nil {
				return err
			}
		}

		if kind == "StatefulSet" && ordinalStart > 0 {
			if err := unstructured.SetNestedField(u.Object, int64(ordinalStart), "spec", "ordinals", "start"); err != nil {
				return err
			}
		}
	}

	if spec.Suspend != nil {
		if err := unstructured.SetNestedField(u.Object, *spec.Suspend, "spec", "suspend"); err != nil {
			return err
		}
	}

	return nil
}

func configureImmutablePodIdentity(u *unstructured.Unstructured, identity map[string]string) error {
	if identity[labels.ApplicationIDKey] == "" || identity[labels.WorkspaceIDKey] == "" {
		return errors.NewBadRequest("application-id and workspace-id labels are required stable identities")
	}
	templatePath := appsv1alpha1.PodTemplatePath(u.GetKind())
	current, _, err := unstructured.NestedStringMap(u.Object, append(templatePath, "metadata", "labels")...)
	if err != nil {
		return err
	}
	if current == nil {
		current = map[string]string{}
	}
	delete(current, labels.ModuleIDKey)
	delete(current, labels.ProjectIDKey)
	for key, value := range identity {
		current[key] = value
	}
	if err := unstructured.SetNestedStringMap(u.Object, current, append(templatePath, "metadata", "labels")...); err != nil {
		return err
	}
	if u.GetKind() == "Deployment" || u.GetKind() == "StatefulSet" || u.GetKind() == "DaemonSet" || u.GetKind() == "ReplicaSet" || u.GetKind() == "CloneSet" {
		selector, found, err := unstructured.NestedMap(u.Object, "spec", "selector")
		if err != nil {
			return err
		}
		if found && len(selector) > 0 {
			matchLabels, _, err := unstructured.NestedStringMap(selector, "matchLabels")
			if err != nil {
				return err
			}
			for _, key := range []string{labels.ModuleIDKey, labels.ProjectIDKey} {
				if _, exists := matchLabels[key]; exists {
					return errors.NewBadRequest("unsupported live workload selector contains mutable ownership label " + key)
				}
			}
			for key, value := range matchLabels {
				current[key] = value
			}
			expressions, _, err := unstructured.NestedSlice(selector, "matchExpressions")
			if err != nil {
				return err
			}
			for _, raw := range expressions {
				expression, ok := raw.(map[string]interface{})
				if !ok || !selectorExpressionMatches(expression, current) {
					return errors.NewBadRequest("unsupported live workload selector expression")
				}
			}
			return unstructured.SetNestedStringMap(u.Object, current, append(templatePath, "metadata", "labels")...)
		}
		match := map[string]interface{}{}
		for _, key := range []string{labels.ApplicationIDKey, labels.WorkspaceIDKey, labels.ManagedByKey} {
			if value := identity[key]; value != "" {
				match[key] = value
			}
		}
		return unstructured.SetNestedField(u.Object, map[string]interface{}{"matchLabels": match}, "spec", "selector")
	}
	return nil
}

func selectorExpressionMatches(expression map[string]interface{}, labels map[string]string) bool {
	key, _ := expression["key"].(string)
	operator, _ := expression["operator"].(string)
	value, exists := labels[key]
	values, _, _ := unstructured.NestedStringSlice(expression, "values")
	contains := false
	for _, candidate := range values {
		if value == candidate {
			contains = true
			break
		}
	}
	switch operator {
	case "In":
		return exists && contains
	case "NotIn":
		return !exists || !contains
	case "Exists":
		return exists
	case "DoesNotExist":
		return !exists
	default:
		return false
	}
}

// Helper to apply Job/CronJob attributes
func applyJobAttributes(u *unstructured.Unstructured, attrs *appsv1alpha1.JobAttributes, fields ...string) error {
	if attrs.Completions != nil {
		if err := unstructured.SetNestedField(u.Object, int64(*attrs.Completions), append(fields, "completions")...); err != nil {
			return err
		}
	}
	if attrs.Parallelism != nil {
		if err := unstructured.SetNestedField(u.Object, int64(*attrs.Parallelism), append(fields, "parallelism")...); err != nil {
			return err
		}
	}
	if attrs.BackoffLimit != nil {
		if err := unstructured.SetNestedField(u.Object, int64(*attrs.BackoffLimit), append(fields, "backoffLimit")...); err != nil {
			return err
		}
	}
	if attrs.TTLSecondsAfterFinished != nil {
		if err := unstructured.SetNestedField(u.Object, int64(*attrs.TTLSecondsAfterFinished), append(fields, "ttlSecondsAfterFinished")...); err != nil {
			return err
		}
	}
	return nil
}

func applyCronJobAttributes(u *unstructured.Unstructured, attrs *appsv1alpha1.JobAttributes) error {
	if attrs.SuccessfulJobsHistoryLimit != nil {
		if err := unstructured.SetNestedField(u.Object, int64(*attrs.SuccessfulJobsHistoryLimit), "spec", "successfulJobsHistoryLimit"); err != nil {
			return err
		}
	}
	if attrs.FailedJobsHistoryLimit != nil {
		if err := unstructured.SetNestedField(u.Object, int64(*attrs.FailedJobsHistoryLimit), "spec", "failedJobsHistoryLimit"); err != nil {
			return err
		}
	}
	return nil
}

func (r *ApplicationReconciler) reconcileResiliency(ctx context.Context, cli client.Client, app *appsv1alpha1.Application) error {
	if app.Spec.Resiliency == nil {
		return nil
	}

	matchLabels := labels.ImmutablePodIdentity(app)
	if matchLabels == nil {
		return errors.NewBadRequest("application-id and workspace-id labels are required for resiliency")
	}

	pdb := &policyv1.PodDisruptionBudget{
		TypeMeta: metav1.TypeMeta{
			APIVersion: policyv1.SchemeGroupVersion.String(),
			Kind:       "PodDisruptionBudget",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      app.Name,
			Namespace: app.Namespace,
		},
		Spec: policyv1.PodDisruptionBudgetSpec{
			MinAvailable:   app.Spec.Resiliency.MinAvailable,
			MaxUnavailable: app.Spec.Resiliency.MaxUnavailable,
			Selector: &metav1.LabelSelector{
				MatchLabels: matchLabels,
			},
		},
	}

	_, err := ctrl.CreateOrUpdate(ctx, cli, pdb, func() error {
		labels.AddManagedBy(pdb)

		pdb.Spec = policyv1.PodDisruptionBudgetSpec{
			MinAvailable:   app.Spec.Resiliency.MinAvailable,
			MaxUnavailable: app.Spec.Resiliency.MaxUnavailable,
			Selector: &metav1.LabelSelector{
				MatchLabels: matchLabels,
			},
		}
		return nil
	})
	return err
}

// SetupWithManager sets up the controller with the Manager.
func (r *ApplicationReconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.Recorder = mgr.GetEventRecorderFor("application-controller")

	// Initialize RolloutCoordinator and StatusAggregator
	r.APIReader = mgr.GetAPIReader()
	if r.RolloutCoordinator == nil {
		return fmt.Errorf("rollout providers must be injected by the Manager")
	}
	if len(r.RolloutCoordinator.Adapters) == 0 {
		return fmt.Errorf("no rollout adapters registered")
	}
	for _, provider := range registeredRolloutProviders(r.RolloutCoordinator.Adapters) {
		if r.RolloutCoordinator.Adapters[provider] == nil {
			return fmt.Errorf("missing rollout provider %s", provider)
		}
	}
	r.RolloutCoordinator.ApplyWorkload = func(ctx context.Context, app *appsv1alpha1.Application, target RolloutTarget) error {
		var clusterObj clusterv1alpha1.ManagedCluster
		if err := r.Get(ctx, client.ObjectKey{Name: target.Cluster}, &clusterObj); err != nil {
			return err
		}
		copy := app.DeepCopy()
		ordinal := int32(0)
		ordered := append([]appsv1alpha1.ClusterTopology(nil), app.Status.Placement.Topology...)
		sort.Slice(ordered, func(i, j int) bool { return ordered[i].Name < ordered[j].Name })
		for _, t := range ordered {
			if t.Name == target.Cluster {
				copy.Spec.Replicas = &t.Replicas
				break
			}
			ordinal += t.Replicas
		}
		return r.reconcileWorkload(ctx, target.Client, copy, &clusterObj, ordinal)
	}
	r.RolloutCoordinator.Desired = func(ctx context.Context, app *appsv1alpha1.Application, topology appsv1alpha1.ClusterTopology, cli client.Client) (*appsv1.Deployment, error) {
		var clusterObj clusterv1alpha1.ManagedCluster
		if err := r.Get(ctx, client.ObjectKey{Name: topology.Name}, &clusterObj); err != nil {
			return nil, err
		}
		return desiredDeployment(ctx, app, topology, cli, &clusterObj)
	}
	r.RolloutStatusAggr = NewRolloutStatusAggregator(r.ClientManager, r.RolloutCoordinator.Adapters)

	return ctrl.NewControllerManagedBy(mgr).
		For(&appsv1alpha1.Application{}).
		Complete(r)
}

// persistRolloutStatus merges only rollout observations. Journal writes may have
// advanced resourceVersion while the scheduler changed Placement/SchedulingPhase.
func (r *ApplicationReconciler) persistRolloutStatus(ctx context.Context, app *appsv1alpha1.Application) error {
	observations := app.DeepCopy().Status.ClustersStatus
	reader := r.APIReader
	if reader == nil {
		reader = r.Client
	}
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		fresh := &appsv1alpha1.Application{}
		if err := reader.Get(ctx, client.ObjectKeyFromObject(app), fresh); err != nil {
			return err
		}
		if err := unchangedApplicationPlan(fresh, app); err != nil {
			return err
		}
		for _, observed := range observations {
			if observed.Rollout == nil {
				continue
			}
			found := false
			for i := range fresh.Status.ClustersStatus {
				if fresh.Status.ClustersStatus[i].ClusterName == observed.ClusterName {
					fresh.Status.ClustersStatus[i].Rollout = observed.Rollout.DeepCopy()
					found = true
					break
				}
			}
			if !found {
				fresh.Status.ClustersStatus = append(fresh.Status.ClustersStatus, appsv1alpha1.ClusterStatus{ClusterName: observed.ClusterName, Rollout: observed.Rollout.DeepCopy()})
			}
		}
		if err := r.Status().Update(ctx, fresh); err != nil {
			return err
		}
		*app = *fresh.DeepCopy()
		return nil
	})
}
