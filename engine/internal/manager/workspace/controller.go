/*
Copyright 2026.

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

package workspace

import (
	"context"
	stderrors "errors"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/fize/kumquat/engine/internal/manager/cluster"
	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	storagev1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	workspacev1alpha1 "github.com/fize/kumquat/engine/pkg/apis/workspace/v1alpha1"
	"github.com/fize/kumquat/engine/pkg/constants"
	pkglabel "github.com/fize/kumquat/engine/pkg/util/labels"
)

type WorkspaceReconciler struct {
	client.Client
	Scheme        *runtime.Scheme
	ClientManager *cluster.ClientManager
}

// +kubebuilder:rbac:groups=workspace.kumquat.io,resources=workspaces,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=workspace.kumquat.io,resources=workspaces/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=storage.kumquat.io,resources=managedclusters,verbs=get;list;watch
// +kubebuilder:rbac:groups=apps.kumquat.io,resources=applications,verbs=get;list;watch

func (r *WorkspaceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	var workspace workspacev1alpha1.Workspace
	if err := r.Get(ctx, req.NamespacedName, &workspace); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !workspace.DeletionTimestamp.IsZero() {
		return r.reconcileDeletion(ctx, &workspace)
	}
	if !controllerutil.ContainsFinalizer(&workspace, constants.WorkspaceCleanupFinalizer) {
		before := workspace.DeepCopy()
		controllerutil.AddFinalizer(&workspace, constants.WorkspaceCleanupFinalizer)
		if err := r.Patch(ctx, &workspace, client.MergeFrom(before)); err != nil {
			return ctrl.Result{}, err
		}
	}

	nsName := workspace.Spec.Name
	if nsName == "" {
		nsName = workspace.Name
	}

	hubNS := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: nsName,
		},
	}
	if _, err := ctrl.CreateOrUpdate(ctx, r.Client, hubNS, func() error {
		pkglabel.CopyBusinessIdentity(hubNS, &workspace)

		// Set OwnerReference to adopt existing namespace if present.
		return controllerutil.SetControllerReference(&workspace, hubNS, r.Scheme)
	}); err != nil {
		logger.Error(err, "Failed to reconcile hub namespace")
		return ctrl.Result{}, err
	}

	var clusterList storagev1alpha1.ManagedClusterList
	if err := r.List(ctx, &clusterList); err != nil {
		logger.Error(err, "Failed to list managed clusters")
		return ctrl.Result{}, err
	}

	var targetClusters []storagev1alpha1.ManagedCluster
	selector, err := metav1.LabelSelectorAsSelector(workspace.Spec.ClusterSelector)
	if err != nil {
		logger.Error(err, "Invalid cluster selector")
		return ctrl.Result{}, nil
	}

	for _, c := range clusterList.Items {
		// Self-registered clusters receive nothing before an administrator
		// adopts them, and a cluster being deleted receives nothing more.
		if c.IsAdopted() && c.DeletionTimestamp.IsZero() && selector.Matches(labels.Set(c.Labels)) {
			targetClusters = append(targetClusters, c)
		}
	}

	var appliedClusters []string
	var failedClusters []workspacev1alpha1.ClusterError
	var quotaUsage []workspacev1alpha1.ClusterQuotaUsage
	now := metav1.Now()

	for _, c := range targetClusters {
		usage, err := r.reconcileCluster(ctx, &workspace, c.Name, nsName)
		if err != nil {
			logger.Error(err, "Failed to reconcile workspace in cluster", "cluster", c.Name)
			failedClusters = append(failedClusters, workspacev1alpha1.ClusterError{
				Name:               c.Name,
				Message:            err.Error(),
				LastTransitionTime: now,
			})
			continue
		}
		appliedClusters = append(appliedClusters, c.Name)
		if usage != nil {
			quotaUsage = append(quotaUsage, *usage)
		}
	}

	// Clusters the workspace no longer selects (relabelled, or being
	// deleted) lose its namespace once no application is placed there.
	targeted := make(map[string]bool, len(targetClusters))
	for _, c := range targetClusters {
		targeted[c.Name] = true
	}
	for _, name := range workspace.Status.AppliedClusters {
		if targeted[name] {
			continue
		}
		kept, err := r.releaseCluster(ctx, &workspace, name, nsName)
		switch {
		case err != nil:
			logger.Error(err, "Failed to remove workspace from cluster", "cluster", name)
			appliedClusters = append(appliedClusters, name)
			failedClusters = append(failedClusters, workspacev1alpha1.ClusterError{Name: name, Message: err.Error(), LastTransitionTime: now})
		case kept:
			appliedClusters = append(appliedClusters, name)
			failedClusters = append(failedClusters, workspacev1alpha1.ClusterError{
				Name:               name,
				Message:            "no longer selected, but applications are still placed here; the namespace is removed once they move",
				LastTransitionTime: now,
			})
		}
	}

	workspace.Status.AppliedClusters = appliedClusters
	workspace.Status.FailedClusters = failedClusters
	workspace.Status.QuotaUsage = quotaUsage

	readyCondition := metav1.Condition{
		Type:               "Ready",
		LastTransitionTime: now,
	}
	if len(failedClusters) == 0 && len(appliedClusters) > 0 {
		readyCondition.Status = metav1.ConditionTrue
		readyCondition.Reason = "AllClustersReady"
		readyCondition.Message = fmt.Sprintf("Workspace successfully applied to %d cluster(s)", len(appliedClusters))
	} else if len(appliedClusters) > 0 {
		readyCondition.Status = metav1.ConditionFalse
		readyCondition.Reason = "PartialFailure"
		readyCondition.Message = fmt.Sprintf("Workspace applied to %d cluster(s), failed on %d cluster(s)", len(appliedClusters), len(failedClusters))
	} else if len(targetClusters) > 0 {
		readyCondition.Status = metav1.ConditionFalse
		readyCondition.Reason = "AllClustersFailed"
		readyCondition.Message = fmt.Sprintf("Workspace failed to apply to all %d target cluster(s)", len(targetClusters))
	} else {
		readyCondition.Status = metav1.ConditionTrue
		readyCondition.Reason = "NoTargetClusters"
		readyCondition.Message = "No clusters match the selector"
	}

	found := false
	for i, cond := range workspace.Status.Conditions {
		if cond.Type == "Ready" {
			workspace.Status.Conditions[i] = readyCondition
			found = true
			break
		}
	}
	if !found {
		workspace.Status.Conditions = append(workspace.Status.Conditions, readyCondition)
	}

	if err := r.Status().Update(ctx, &workspace); err != nil {
		return ctrl.Result{}, err
	}

	if len(failedClusters) > 0 {
		return ctrl.Result{RequeueAfter: 30 * time.Second}, nil
	}
	if len(quotaUsage) > 0 {
		// Quota usage changes with the workloads; refresh it periodically.
		return ctrl.Result{RequeueAfter: quotaRefreshInterval}, nil
	}

	return ctrl.Result{}, nil
}

// quotaRefreshInterval is how often the quota usage of a workspace is read
// back from its clusters.
const quotaRefreshInterval = time.Minute

// reconcileCluster applies the workspace namespace, quota and limits to one
// cluster and returns the quota usage there, if the workspace has a quota.
func (r *WorkspaceReconciler) reconcileCluster(ctx context.Context, workspace *workspacev1alpha1.Workspace, clusterName, nsName string) (*workspacev1alpha1.ClusterQuotaUsage, error) {
	edgeClient, err := r.ClientManager.GetClient(ctx, clusterName)
	if err != nil {
		return nil, fmt.Errorf("failed to get client: %w", err)
	}

	ns := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: nsName,
		},
	}
	if _, err := ctrl.CreateOrUpdate(ctx, edgeClient, ns, func() error {
		pkglabel.CopyBusinessIdentity(ns, workspace)
		if ns.ResourceVersion == "" {
			// Only a namespace the workspace created is deleted with it.
			if ns.Annotations == nil {
				ns.Annotations = map[string]string{}
			}
			ns.Annotations[constants.AnnotationWorkspaceCreated] = workspace.Name
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("failed to reconcile namespace: %w", err)
	}

	var usage *workspacev1alpha1.ClusterQuotaUsage
	if workspace.Spec.ResourceConstraints != nil && workspace.Spec.ResourceConstraints.Quota != nil {
		quota := &corev1.ResourceQuota{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "workspace-quota",
				Namespace: nsName,
			},
		}
		if _, err := ctrl.CreateOrUpdate(ctx, edgeClient, quota, func() error {
			pkglabel.AddManagedBy(quota)
			quota.Spec = *workspace.Spec.ResourceConstraints.Quota
			return nil
		}); err != nil {
			return nil, fmt.Errorf("failed to reconcile quota: %w", err)
		}
		// The cluster's quota controller fills in the status; until it does,
		// the spec is the limit and nothing is counted yet.
		usage = &workspacev1alpha1.ClusterQuotaUsage{Cluster: clusterName, Hard: quota.Status.Hard, Used: quota.Status.Used}
		if len(usage.Hard) == 0 {
			usage.Hard = quota.Spec.Hard
		}
	}

	if workspace.Spec.ResourceConstraints != nil && workspace.Spec.ResourceConstraints.LimitRange != nil {
		limits := &corev1.LimitRange{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "workspace-limits",
				Namespace: nsName,
			},
		}
		if _, err := ctrl.CreateOrUpdate(ctx, edgeClient, limits, func() error {
			pkglabel.AddManagedBy(limits)
			limits.Spec = *workspace.Spec.ResourceConstraints.LimitRange
			return nil
		}); err != nil {
			return nil, fmt.Errorf("failed to reconcile limitrange: %w", err)
		}
	}

	return usage, nil
}

// reconcileDeletion removes the workspace's namespace from every cluster it
// was applied to, then releases the workspace. A cluster that no longer
// exists has nothing to remove; one that cannot be reached holds the
// deletion until it can be, or until it is deleted itself.
func (r *WorkspaceReconciler) reconcileDeletion(ctx context.Context, workspace *workspacev1alpha1.Workspace) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(workspace, constants.WorkspaceCleanupFinalizer) {
		return ctrl.Result{}, nil
	}
	nsName := workspace.Spec.Name
	if nsName == "" {
		nsName = workspace.Name
	}
	var pending []error
	for _, name := range workspace.Status.AppliedClusters {
		var mc storagev1alpha1.ManagedCluster
		if err := r.Get(ctx, client.ObjectKey{Name: name}, &mc); apierrors.IsNotFound(err) {
			continue
		} else if err != nil {
			pending = append(pending, err)
			continue
		}
		cli, err := r.ClientManager.GetClient(ctx, name)
		if err != nil {
			pending = append(pending, fmt.Errorf("cluster %s: %w", name, err))
			continue
		}
		if err := removeFromCluster(ctx, cli, workspace.Name, nsName); err != nil {
			pending = append(pending, fmt.Errorf("cluster %s: %w", name, err))
		}
	}
	if len(pending) > 0 {
		log.FromContext(ctx).Error(stderrors.Join(pending...), "Workspace cleanup pending; retrying")
		return ctrl.Result{RequeueAfter: 30 * time.Second}, nil
	}
	before := workspace.DeepCopy()
	controllerutil.RemoveFinalizer(workspace, constants.WorkspaceCleanupFinalizer)
	return ctrl.Result{}, client.IgnoreNotFound(r.Patch(ctx, workspace, client.MergeFrom(before)))
}

// releaseCluster removes the workspace from a cluster it no longer selects.
// It reports kept when applications of the workspace are still placed there:
// the namespace stays until the scheduler moves them.
func (r *WorkspaceReconciler) releaseCluster(ctx context.Context, workspace *workspacev1alpha1.Workspace, clusterName, nsName string) (kept bool, err error) {
	var mc storagev1alpha1.ManagedCluster
	if err := r.Get(ctx, client.ObjectKey{Name: clusterName}, &mc); apierrors.IsNotFound(err) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	var apps appsv1alpha1.ApplicationList
	if err := r.List(ctx, &apps, client.InNamespace(nsName)); err != nil {
		return false, err
	}
	for i := range apps.Items {
		if appsv1alpha1.UsesCluster(&apps.Items[i], clusterName) {
			return true, nil
		}
	}
	cli, err := r.ClientManager.GetClient(ctx, clusterName)
	if err != nil {
		return false, err
	}
	return false, removeFromCluster(ctx, cli, workspace.Name, nsName)
}

// removeFromCluster deletes the namespace if the workspace created it;
// otherwise it removes only the quota and limits the workspace added.
func removeFromCluster(ctx context.Context, cli client.Client, workspaceName, nsName string) error {
	var ns corev1.Namespace
	if err := cli.Get(ctx, client.ObjectKey{Name: nsName}, &ns); err != nil {
		return client.IgnoreNotFound(err)
	}
	if ns.Annotations[constants.AnnotationWorkspaceCreated] == workspaceName {
		return client.IgnoreNotFound(cli.Delete(ctx, &ns))
	}
	for _, obj := range []client.Object{
		&corev1.ResourceQuota{ObjectMeta: metav1.ObjectMeta{Name: "workspace-quota", Namespace: nsName}},
		&corev1.LimitRange{ObjectMeta: metav1.ObjectMeta{Name: "workspace-limits", Namespace: nsName}},
	} {
		if err := cli.Get(ctx, client.ObjectKeyFromObject(obj), obj); err != nil {
			if client.IgnoreNotFound(err) != nil {
				return err
			}
			continue
		}
		if !pkglabel.IsManagedBy(obj) {
			continue
		}
		if err := cli.Delete(ctx, obj); client.IgnoreNotFound(err) != nil {
			return err
		}
	}
	return nil
}

// clusterDeletionStarted passes the update that marks a cluster for deletion.
var clusterDeletionStarted = predicate.Funcs{
	CreateFunc:  func(event.CreateEvent) bool { return false },
	DeleteFunc:  func(event.DeleteEvent) bool { return false },
	GenericFunc: func(event.GenericEvent) bool { return false },
	UpdateFunc: func(e event.UpdateEvent) bool {
		return e.ObjectOld.GetDeletionTimestamp().IsZero() && !e.ObjectNew.GetDeletionTimestamp().IsZero()
	},
}

func (r *WorkspaceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&workspacev1alpha1.Workspace{}).
		// A cluster that is adopted or relabelled can enter a workspace's
		// selection, and one being deleted leaves it; these re-evaluate
		// every workspace.
		Watches(&storagev1alpha1.ManagedCluster{}, handler.EnqueueRequestsFromMapFunc(r.allWorkspaces),
			builder.WithPredicates(predicate.Or(predicate.GenerationChangedPredicate{}, predicate.LabelChangedPredicate{}, clusterDeletionStarted))).
		Complete(r)
}

func (r *WorkspaceReconciler) allWorkspaces(ctx context.Context, _ client.Object) []reconcile.Request {
	var list workspacev1alpha1.WorkspaceList
	if err := r.List(ctx, &list); err != nil {
		log.FromContext(ctx).Error(err, "Failed to list workspaces for a cluster change")
		return nil
	}
	requests := make([]reconcile.Request, 0, len(list.Items))
	for i := range list.Items {
		requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&list.Items[i])})
	}
	return requests
}
