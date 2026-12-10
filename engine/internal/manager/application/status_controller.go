package application

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fize/kumquat/engine/internal/manager/cluster"
	"github.com/fize/kumquat/engine/internal/manager/sharding"
	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	"github.com/fize/kumquat/engine/pkg/util/labels"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"
)

type StatusReconciler struct {
	client.Client
	APIReader     client.Reader
	Scheme        *runtime.Scheme
	ClientManager *cluster.ClientManager
	ShardManager  *sharding.ShardManager

	ctrl            controller.Controller
	watchedClusters sync.Map
}

func (r *StatusReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	app := &appsv1alpha1.Application{}
	if err := r.Get(ctx, req.NamespacedName, app); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	if !app.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}

	if len(app.Status.AppliedClusters) == 0 {
		return ctrl.Result{}, nil
	}

	needsRequeue := false

	for _, clusterName := range app.Status.AppliedClusters {
		if !r.ShardManager.IsResponsibleFor(clusterName) {
			continue
		}

		if err := r.ensureWatch(ctx, clusterName, app.Spec.Workload); err != nil {
			log.FromContext(ctx).Error(err, "Failed to ensure watch for cluster", "cluster", clusterName)
			if isTunnelNotConnected(err) {
				needsRequeue = true
			}
		}
	}

	reader := r.APIReader
	if reader == nil {
		reader = r.Client
	}
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		fresh := &appsv1alpha1.Application{}
		if err := reader.Get(ctx, req.NamespacedName, fresh); err != nil {
			return err
		}
		if !fresh.DeletionTimestamp.IsZero() {
			return nil
		}
		newStatus, err := r.aggregateStatus(ctx, fresh)
		if err != nil {
			return err
		}
		for _, cs := range newStatus.ClustersStatus {
			if strings.Contains(cs.Message, "not connected via tunnel") {
				needsRequeue = true
			}
		}
		merged := r.mergeClusterStatus(fresh.Status.ClustersStatus, newStatus.ClustersStatus)
		phase := r.calculatePhase(merged)
		if reflect.DeepEqual(fresh.Status.ClustersStatus, merged) && fresh.Status.HealthPhase == phase {
			return nil
		}
		fresh.Status.ClustersStatus = merged
		fresh.Status.HealthPhase = phase
		return r.Status().Update(ctx, fresh)
	})
	if err != nil {
		return ctrl.Result{}, err
	}

	if needsRequeue {
		return ctrl.Result{RequeueAfter: 30 * time.Second}, nil
	}

	return ctrl.Result{}, nil
}

func isTunnelNotConnected(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "not connected via tunnel")
}

func (r *StatusReconciler) mergeClusterStatus(existing, new []appsv1alpha1.ClusterStatus) []appsv1alpha1.ClusterStatus {
	statusMap := make(map[string]appsv1alpha1.ClusterStatus)
	for _, s := range existing {
		statusMap[s.ClusterName] = s
	}

	for _, s := range new {
		if previous, found := statusMap[s.ClusterName]; found && s.Rollout == nil {
			s.Rollout = previous.Rollout.DeepCopy()
		}
		statusMap[s.ClusterName] = s
	}

	result := make([]appsv1alpha1.ClusterStatus, 0, len(statusMap))
	for _, s := range statusMap {
		result = append(result, s)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ClusterName < result[j].ClusterName })
	return result
}

func (r *StatusReconciler) calculatePhase(statuses []appsv1alpha1.ClusterStatus) appsv1alpha1.HealthPhase {
	return HealthPhaseOf(statuses)
}

// HealthPhaseOf sums up the per-cluster phases: a cluster the workload could
// not be applied to outweighs one that runs degraded.
func HealthPhaseOf(statuses []appsv1alpha1.ClusterStatus) appsv1alpha1.HealthPhase {
	if len(statuses) == 0 {
		return appsv1alpha1.Unknown
	}
	allHealthy := true
	anyDegraded := false
	anyFailed := false
	for _, cs := range statuses {
		switch cs.Phase {
		case appsv1alpha1.ClusterPhaseHealthy:
			continue
		case appsv1alpha1.ClusterPhaseFailed:
			anyFailed = true
		case appsv1alpha1.ClusterPhaseDegraded:
			anyDegraded = true
		}
		allHealthy = false
	}
	switch {
	case anyFailed:
		return appsv1alpha1.PartiallyFailed
	case anyDegraded:
		return appsv1alpha1.Degraded
	case allHealthy:
		return appsv1alpha1.Healthy
	}
	return appsv1alpha1.Progressing
}

func (r *StatusReconciler) ensureWatch(ctx context.Context, clusterName string, workload appsv1alpha1.WorkloadGVK) error {
	key := fmt.Sprintf("%s/%s/%s", clusterName, workload.APIVersion, workload.Kind)
	if _, ok := r.watchedClusters.Load(key); ok {
		return nil
	}

	c, err := r.ClientManager.GetCluster(ctx, clusterName)
	if err != nil {
		return err
	}

	u := &unstructured.Unstructured{}
	u.SetAPIVersion(workload.APIVersion)
	u.SetKind(workload.Kind)

	informer, err := c.GetCache().GetInformer(ctx, u)
	if err != nil {
		return err
	}

	src := &source.Informer{
		Informer: informer,
		Handler: handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, o client.Object) []reconcile.Request {
			objectLabels := o.GetLabels()
			appID := objectLabels[labels.ApplicationIDKey]
			if appID == "" {
				return nil
			}
			var apps appsv1alpha1.ApplicationList
			if err := r.Client.List(ctx, &apps, client.InNamespace(o.GetNamespace()), client.MatchingLabels{labels.ApplicationIDKey: appID}); err != nil || len(apps.Items) != 1 {
				return nil
			}
			return []reconcile.Request{
				{NamespacedName: types.NamespacedName{
					Name:      apps.Items[0].Name,
					Namespace: o.GetNamespace(),
				}},
			}
		}),
	}

	err = r.ctrl.Watch(src)
	if err != nil {
		return err
	}

	r.watchedClusters.Store(key, true)
	return nil
}

func (r *StatusReconciler) aggregateStatus(ctx context.Context, app *appsv1alpha1.Application) (*appsv1alpha1.ApplicationStatus, error) {
	status := &appsv1alpha1.ApplicationStatus{}
	status.ClustersStatus = []appsv1alpha1.ClusterStatus{}

	for _, clusterName := range app.Status.AppliedClusters {
		if !r.ShardManager.IsResponsibleFor(clusterName) {
			continue
		}

		clusterStatus := appsv1alpha1.ClusterStatus{
			ClusterName: clusterName,
			Phase:       appsv1alpha1.ClusterPhaseUnknown,
		}

		c, err := r.ClientManager.GetClient(ctx, clusterName)
		if err != nil {
			clusterStatus.Message = fmt.Sprintf("Failed to get client: %v", err)
			status.ClustersStatus = append(status.ClustersStatus, clusterStatus)
			continue
		}

		u := &unstructured.Unstructured{}
		u.SetAPIVersion(app.Spec.Workload.APIVersion)
		u.SetKind(app.Spec.Workload.Kind)

		if err := c.Get(ctx, types.NamespacedName{Name: app.Name, Namespace: app.Namespace}, u); err != nil {
			if errors.IsNotFound(err) {
				clusterStatus.Phase = appsv1alpha1.ClusterPhaseUnknown
				clusterStatus.Message = "Workload not found"
			} else {
				clusterStatus.Message = err.Error()
			}
		} else {
			replicas, _, _ := unstructured.NestedInt64(u.Object, "spec", "replicas")
			readyReplicas, _, _ := unstructured.NestedInt64(u.Object, "status", "readyReplicas")
			availableReplicas, _, _ := unstructured.NestedInt64(u.Object, "status", "availableReplicas")

			clusterStatus.Replicas = int32(replicas)
			clusterStatus.ReadyReplicas = int32(readyReplicas)
			clusterStatus.AvailableReplicas = int32(availableReplicas)

			if clusterStatus.ReadyReplicas == clusterStatus.Replicas && clusterStatus.Replicas > 0 {
				clusterStatus.Phase = appsv1alpha1.ClusterPhaseHealthy
			} else {
				clusterStatus.Phase = appsv1alpha1.ClusterPhaseProgressing
			}

			if conditions, found, _ := unstructured.NestedSlice(u.Object, "status", "conditions"); found {
				for _, cond := range conditions {
					if cMap, ok := cond.(map[string]interface{}); ok {
						cType, _ := cMap["type"].(string)
						cStatus, _ := cMap["status"].(string)
						cMessage, _ := cMap["message"].(string)

						if (cType == "Progressing" && cStatus == "False") ||
							(cType == "ReplicaFailure" && cStatus == "True") {
							clusterStatus.Phase = appsv1alpha1.ClusterPhaseDegraded
							clusterStatus.Message = cMessage
						}
					}
				}
			}
		}

		// Only the application controller, which applies the workload,
		// clears a failure to apply it.
		for _, previous := range app.Status.ClustersStatus {
			if previous.ClusterName == clusterName && previous.Phase == appsv1alpha1.ClusterPhaseFailed {
				clusterStatus.Phase = previous.Phase
				clusterStatus.Message = previous.Message
				break
			}
		}

		status.ClustersStatus = append(status.ClustersStatus, clusterStatus)
	}

	status.HealthPhase = HealthPhaseOf(status.ClustersStatus)

	return status, nil
}

func (r *StatusReconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.APIReader = mgr.GetAPIReader()
	c, err := controller.New("application-status-controller", mgr, controller.Options{
		Reconciler: r,
	})
	if err != nil {
		return err
	}
	r.ctrl = c

	return c.Watch(source.Kind(mgr.GetCache(), client.Object(&appsv1alpha1.Application{}), &handler.EnqueueRequestForObject{}))
}
