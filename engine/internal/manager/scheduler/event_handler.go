package scheduler

import (
	"context"
	"fmt"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	"github.com/fize/kumquat/engine/internal/manager/scheduler/cache"
	"github.com/fize/kumquat/engine/internal/manager/scheduler/queue"
	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
)

type EventHandler struct {
	client.Client
	Cache cache.Cache
	Queue queue.SchedulingQueue
}

func needsScheduling(app *appsv1alpha1.Application) bool {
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

type ClusterReconciler struct {
	client.Client
	Cache cache.Cache
}

func (r *ClusterReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var cluster clusterv1alpha1.ManagedCluster
	if err := r.Get(ctx, req.NamespacedName, &cluster); err != nil {
		dummy := &clusterv1alpha1.ManagedCluster{}
		dummy.Name = req.Name
		r.Cache.RemoveCluster(dummy)
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	if cluster.DeletionTimestamp != nil {
		r.Cache.RemoveCluster(&cluster)
	} else {
		if err := r.Cache.AddCluster(&cluster); err != nil {
			_ = r.Cache.UpdateCluster(&cluster, &cluster)
		}
	}

	return ctrl.Result{}, nil
}
