package addon

import (
	"context"
	"fmt"
	"time"

	"github.com/fize/kumquat/engine/internal/addon"
	managermetrics "github.com/fize/kumquat/engine/internal/manager/metrics"
	storagev1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	"github.com/fize/kumquat/engine/pkg/observability"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

type AddonReconciler struct {
	client.Client
	Scheme      *runtime.Scheme
	Controllers map[string]addon.AddonController
	Registry    addon.AddonRegistry
}

func (r *AddonReconciler) getRegistry() addon.AddonRegistry {
	if r.Registry != nil {
		return r.Registry
	}
	return addon.GetRegistry()
}

func (r *AddonReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var cluster storagev1alpha1.ManagedCluster
	if err := r.Get(ctx, req.NamespacedName, &cluster); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	ctx, span := observability.Tracer().Start(ctx, "AddonReconcile",
		trace.WithAttributes(
			attribute.String("cluster.name", cluster.Name),
		),
	)
	defer span.End()

	statusUpdated := false

	for _, a := range r.getRegistry().List() {
		addonName := a.Name()

		enabled := false
		var config map[string]string

		for _, ca := range cluster.Spec.Addons {
			if ca.Name == addonName {
				enabled = ca.Enabled
				config = ca.Config
				break
			}
		}

		if !enabled {
			r.updateAddonStatus(&cluster, addonName, "Disabled", "Addon is disabled")
			statusUpdated = true
			continue
		}

		controller, ok := r.Controllers[addonName]
		if !ok || controller == nil {
			r.updateAddonStatus(&cluster, addonName, "Pending", "Controller not registered")
			statusUpdated = true
			continue
		}

		addonConfig := addon.AddonConfig{
			ClusterName: cluster.Name,
			Config:      config,
			Client:      r.Client,
		}

		addonStart := time.Now()
		if err := controller.Reconcile(ctx, addonConfig); err != nil {
			r.updateAddonStatus(&cluster, addonName, "Failed", fmt.Sprintf("Reconcile error: %v", err))
			managermetrics.RecordAddonReconcile(addonName, "error", time.Since(addonStart))
			observability.SpanError(ctx, err)
			statusUpdated = true
			continue
		}

		// Only update addon status for Hub clusters.
		// Edge clusters' addon status is managed by their agents.
		if cluster.Spec.ConnectionMode == "Hub" {
			r.updateAddonStatus(&cluster, addonName, "Applied", "Addon successfully applied")
		}
		managermetrics.RecordAddonReconcile(addonName, "success", time.Since(addonStart))
		statusUpdated = true
	}

	if statusUpdated {
		var latestCluster storagev1alpha1.ManagedCluster
		if err := r.Get(ctx, req.NamespacedName, &latestCluster); err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to re-fetch cluster: %w", err)
		}
		latestCluster.Status.AddonStatus = cluster.Status.AddonStatus
		if err := r.Status().Update(ctx, &latestCluster); err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to update cluster addon status: %w", err)
		}
	}

	return ctrl.Result{}, nil
}

func (r *AddonReconciler) updateAddonStatus(cluster *storagev1alpha1.ManagedCluster, addonName, state, message string) {
	for i := range cluster.Status.AddonStatus {
		if cluster.Status.AddonStatus[i].Name == addonName {
			cluster.Status.AddonStatus[i].State = state
			cluster.Status.AddonStatus[i].Message = message
			return
		}
	}

	cluster.Status.AddonStatus = append(cluster.Status.AddonStatus, storagev1alpha1.AddonStatus{
		Name:    addonName,
		State:   state,
		Message: message,
	})
}

func (r *AddonReconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.Controllers = make(map[string]addon.AddonController)

	for _, a := range r.getRegistry().List() {
		c, err := a.ManagerController(mgr)
		if err != nil {
			return err
		}
		if c != nil {
			r.Controllers[a.Name()] = c
		}
	}

	return ctrl.NewControllerManagedBy(mgr).
		For(&storagev1alpha1.ManagedCluster{}).
		Complete(r)
}
