package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"k8s.io/client-go/util/retry"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	"github.com/fize/kumquat/engine/internal/manager/scheduler/cache"
	"github.com/fize/kumquat/engine/internal/manager/scheduler/queue"
	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	workspacev1alpha1 "github.com/fize/kumquat/engine/pkg/apis/workspace/v1alpha1"
)

type EventHandler struct {
	client.Client
	Cache cache.Cache
	Queue queue.SchedulingQueue
}

func needsScheduling(app *appsv1alpha1.Application) bool {
	if !app.DeletionTimestamp.IsZero() {
		return false
	}
	if app.Status.SchedulingPhase == appsv1alpha1.Pending && len(app.Status.Placement.Topology) > 0 {
		// Released from a deleted cluster; the rest of its placement stands
		// until it is scheduled again.
		return true
	}
	if len(app.Status.Placement.Topology) == 0 {
		return app.Status.SchedulingPhase == "" || app.Status.SchedulingPhase == appsv1alpha1.Pending
	}

	if app.Spec.Replicas != nil {
		desired := *app.Spec.Replicas
		var scheduled int32 = 0
		for _, t := range app.Status.Placement.Topology {
			scheduled += t.Replicas
		}
		if desired != scheduled {
			return true
		}
	}

	return false
}

func (e *EventHandler) SetupWithManager(mgr ctrl.Manager) error {
	if err := ctrl.NewControllerManagedBy(mgr).
		For(&appsv1alpha1.Application{}).
		WithEventFilter(predicate.Funcs{
			CreateFunc: func(e event.CreateEvent) bool {
				return needsScheduling(e.Object.(*appsv1alpha1.Application))
			},
			UpdateFunc: func(e event.UpdateEvent) bool {
				newApp := e.ObjectNew.(*appsv1alpha1.Application)
				oldApp := e.ObjectOld.(*appsv1alpha1.Application)

				if newApp.ResourceVersion == oldApp.ResourceVersion {
					return false
				}

				return needsScheduling(newApp)
			},
			DeleteFunc: func(e event.DeleteEvent) bool {
				return true
			},
		}).
		Complete(&AppReconciler{
			Client: e.Client,
			Queue:  e.Queue,
			Cache:  e.Cache,
		}); err != nil {
		return err
	}

	if err := ctrl.NewControllerManagedBy(mgr).
		For(&clusterv1alpha1.ManagedCluster{}).
		Complete(&ClusterReconciler{
			Client: e.Client,
			Cache:  e.Cache,
			Queue:  e.Queue,
		}); err != nil {
		return err
	}

	if err := ctrl.NewControllerManagedBy(mgr).
		Named("scheduler-workspace").
		For(&workspacev1alpha1.Workspace{}).
		Complete(&WorkspaceReconciler{
			Client: e.Client,
			Queue:  e.Queue,
		}); err != nil {
		return err
	}

	return nil
}

type AppReconciler struct {
	client.Client
	Queue queue.SchedulingQueue
	Cache cache.Cache
}

func (r *AppReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var app appsv1alpha1.Application
	if err := r.Get(ctx, req.NamespacedName, &app); err != nil {
		dummy := &appsv1alpha1.Application{}
		dummy.Name = req.Name
		dummy.Namespace = req.Namespace
		r.Queue.Delete(dummy)
		r.Cache.RemoveAssumedApplication(fmt.Sprintf("%s/%s", req.Namespace, req.Name))
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	if needsScheduling(&app) {
		r.Queue.Add(&app)
	} else {
		r.Cache.RemoveAssumedApplication(fmt.Sprintf("%s/%s", app.Namespace, app.Name))
	}

	return ctrl.Result{}, nil
}

// ClusterReconciler keeps the scheduler cache in step with ManagedClusters.
// It also acts on the two cluster changes that move applications:
//   - a cluster that becomes schedulable, or whose labels or taints change,
//     wakes the applications waiting for a cluster, so they need not sit out
//     their backoff;
//   - a cluster that is gone releases the applications placed on it, which
//     are then scheduled again.
type ClusterReconciler struct {
	client.Client
	Cache cache.Cache
	Queue queue.SchedulingQueue

	mu sync.Mutex
	// seen is the last scheduling fingerprint of each cluster.
	seen map[string]string
}

func (r *ClusterReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var cluster clusterv1alpha1.ManagedCluster
	if err := r.Get(ctx, req.NamespacedName, &cluster); err != nil {
		if client.IgnoreNotFound(err) != nil {
			return ctrl.Result{}, err
		}
		dummy := &clusterv1alpha1.ManagedCluster{}
		dummy.Name = req.Name
		_ = r.Cache.RemoveCluster(dummy)
		r.forget(req.Name)
		return ctrl.Result{}, r.releasePlacements(ctx, req.Name)
	}

	if cluster.DeletionTimestamp != nil {
		_ = r.Cache.RemoveCluster(&cluster)
	} else {
		if err := r.Cache.AddCluster(&cluster); err != nil {
			_ = r.Cache.UpdateCluster(&cluster, &cluster)
		}
	}

	if r.changed(&cluster) && schedulable(&cluster) {
		return ctrl.Result{}, r.wakeWaiting(ctx)
	}
	return ctrl.Result{}, nil
}

// schedulable mirrors the Health filter: adopted, Ready and not deleting.
func schedulable(c *clusterv1alpha1.ManagedCluster) bool {
	return c.IsAdopted() && c.Status.State == clusterv1alpha1.ClusterReady && c.DeletionTimestamp.IsZero()
}

// fingerprint covers what decides whether an application fits a cluster,
// leaving out the resource figures every heartbeat refreshes.
func fingerprint(c *clusterv1alpha1.ManagedCluster) string {
	data, _ := json.Marshal(struct {
		Schedulable bool
		Labels      map[string]string
		Taints      any
	}{schedulable(c), c.Labels, c.Spec.Taints})
	return string(data)
}

func (r *ClusterReconciler) changed(c *clusterv1alpha1.ManagedCluster) bool {
	fp := fingerprint(c)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.seen == nil {
		r.seen = map[string]string{}
	}
	if r.seen[c.Name] == fp {
		return false
	}
	r.seen[c.Name] = fp
	return true
}

func (r *ClusterReconciler) forget(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.seen, name)
}

// wakeWaiting queues every application still waiting for a placement now,
// resetting its backoff.
func (r *ClusterReconciler) wakeWaiting(ctx context.Context) error {
	if r.Queue == nil {
		return nil
	}
	var apps appsv1alpha1.ApplicationList
	if err := r.List(ctx, &apps); err != nil {
		return err
	}
	for i := range apps.Items {
		if needsScheduling(&apps.Items[i]) {
			r.Queue.Forget(&apps.Items[i])
			r.Queue.Add(&apps.Items[i])
		}
	}
	return nil
}

// releasePlacements drops a cluster that no longer exists from every
// application placed on it and marks those applications for scheduling.
func (r *ClusterReconciler) releasePlacements(ctx context.Context, clusterName string) error {
	var apps appsv1alpha1.ApplicationList
	if err := r.List(ctx, &apps); err != nil {
		return err
	}
	for i := range apps.Items {
		if !appsv1alpha1.UsesCluster(&apps.Items[i], clusterName) {
			continue
		}
		key := client.ObjectKeyFromObject(&apps.Items[i])
		released, err := release(ctx, r.Client, key, func(name string) bool { return name == clusterName })
		if err != nil {
			return fmt.Errorf("release %s from deleted cluster %s: %w", key, clusterName, err)
		}
		if released {
			log.FromContext(ctx).Info("Released application from a deleted cluster", "application", key, "cluster", clusterName)
		}
	}
	return nil
}

// release drops the clusters matching drop from an application's placement
// and marks it for scheduling. It reports whether anything was dropped.
func release(ctx context.Context, c client.Client, key client.ObjectKey, drop func(cluster string) bool) (bool, error) {
	released := false
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		released = false
		var app appsv1alpha1.Application
		if err := c.Get(ctx, key, &app); err != nil {
			return client.IgnoreNotFound(err)
		}
		if !app.DeletionTimestamp.IsZero() {
			return nil
		}
		kept := make([]appsv1alpha1.ClusterTopology, 0, len(app.Status.Placement.Topology))
		for _, t := range app.Status.Placement.Topology {
			if !drop(t.Name) {
				kept = append(kept, t)
			}
		}
		if len(kept) == len(app.Status.Placement.Topology) {
			return nil
		}
		app.Status.Placement.Topology = kept
		app.Status.SchedulingPhase = appsv1alpha1.Pending
		if err := c.Status().Update(ctx, &app); err != nil {
			return err
		}
		released = true
		return nil
	})
	return released, err
}

// WorkspaceReconciler keeps applications on the clusters their workspace
// provisions. When the clusters of a workspace change, it releases its
// applications from clusters the workspace does not reach or no longer
// selects, and wakes those waiting for a provisioned cluster.
type WorkspaceReconciler struct {
	client.Client
	Queue queue.SchedulingQueue

	mu sync.Mutex
	// seen is the last cluster fingerprint of each workspace.
	seen map[string]string
}

func (r *WorkspaceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var ws workspacev1alpha1.Workspace
	if err := r.Get(ctx, req.NamespacedName, &ws); err != nil {
		if client.IgnoreNotFound(err) != nil {
			return ctrl.Result{}, err
		}
		r.forget(req.Name)
		return ctrl.Result{}, nil
	}
	if !ws.DeletionTimestamp.IsZero() || !r.changed(&ws) {
		return ctrl.Result{}, nil
	}

	var apps appsv1alpha1.ApplicationList
	if err := r.List(ctx, &apps, client.InNamespace(workspaceNamespace(&ws))); err != nil {
		r.forget(ws.Name)
		return ctrl.Result{}, err
	}
	for i := range apps.Items {
		app := &apps.Items[i]
		key := client.ObjectKeyFromObject(app)
		released, err := release(ctx, r.Client, key, func(cluster string) bool { return uncovered(&ws, cluster) })
		if err != nil {
			r.forget(ws.Name)
			return ctrl.Result{}, fmt.Errorf("release %s from clusters outside workspace %s: %w", key, ws.Name, err)
		}
		if released {
			log.FromContext(ctx).Info("Released application from clusters its workspace does not provision", "application", key, "workspace", ws.Name)
			continue
		}
		if r.Queue != nil && needsScheduling(app) {
			r.Queue.Forget(app)
			r.Queue.Add(app)
		}
	}
	return ctrl.Result{}, nil
}

// workspaceFingerprint covers what decides where the workspace's
// applications may run.
func workspaceFingerprint(ws *workspacev1alpha1.Workspace) string {
	failed := make([]string, 0, len(ws.Status.FailedClusters))
	for _, f := range ws.Status.FailedClusters {
		failed = append(failed, f.Name)
	}
	data, _ := json.Marshal(struct {
		Namespace string
		Applied   []string
		Failed    []string
	}{workspaceNamespace(ws), ws.Status.AppliedClusters, failed})
	return string(data)
}

func (r *WorkspaceReconciler) changed(ws *workspacev1alpha1.Workspace) bool {
	fp := workspaceFingerprint(ws)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.seen == nil {
		r.seen = map[string]string{}
	}
	if r.seen[ws.Name] == fp {
		return false
	}
	r.seen[ws.Name] = fp
	return true
}

func (r *WorkspaceReconciler) forget(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.seen, name)
}
