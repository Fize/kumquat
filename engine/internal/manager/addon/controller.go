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
	utilerrors "k8s.io/apimachinery/pkg/util/errors"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

type AddonReconciler struct {
	client.Client
	APIReader   client.Reader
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
	needsRetry := false
	var cleanupErrors []error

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
			ownsStatus := cluster.Spec.ConnectionMode != storagev1alpha1.ClusterConnectionModeEdge
			var clusters storagev1alpha1.ManagedClusterList
			reader := r.APIReader
			if reader == nil {
				reader = r.Client
			}
			if err := reader.List(ctx, &clusters); err != nil {
				if ownsStatus {
					r.updateAddonStatus(&cluster, addonName, "Failed", fmt.Sprintf("Check shared addon users: %v", err))
					statusUpdated = true
				} else {
					cleanupErrors = append(cleanupErrors, fmt.Errorf("check shared %s users: %w", addonName, err))
				}
				needsRetry = true
				continue
			}
			shared := false
			currentEnabled := false
			for _, other := range clusters.Items {
				for _, otherAddon := range other.Spec.Addons {
					if otherAddon.Name == addonName && otherAddon.Enabled {
						if other.Name == cluster.Name {
							currentEnabled = true
						} else {
							shared = true
						}
					}
				}
			}
			if currentEnabled {
				// The cached status slice is stale too; do not publish it for any addon.
				return ctrl.Result{RequeueAfter: 30 * time.Second}, nil
			}
			if shared {
				if ownsStatus {
					r.updateAddonStatus(&cluster, addonName, "Disabled", "Shared Hub addon retained for another cluster")
					statusUpdated = true
				}
				continue
			}
			controller := r.Controllers[addonName]
			if controller == nil {
				if ownsStatus {
					r.updateAddonStatus(&cluster, addonName, "Pending", "Cleanup controller not registered")
				} else {
					cleanupErrors = append(cleanupErrors, fmt.Errorf("cleanup controller not registered: %s", addonName))
				}
				needsRetry = true
			} else if err := controller.Cleanup(ctx, addon.AddonConfig{ClusterName: cluster.Name, Config: config, Client: r.Client, APIReader: r.APIReader}); err != nil {
				if ownsStatus {
					r.updateAddonStatus(&cluster, addonName, "Failed", fmt.Sprintf("Cleanup error: %v", err))
				} else {
					cleanupErrors = append(cleanupErrors, fmt.Errorf("cleanup %s: %w", addonName, err))
				}
				needsRetry = true
			} else if ownsStatus {
				r.updateAddonStatus(&cluster, addonName, "Disabled", "Addon cleanup completed")
			}
			if ownsStatus {
				statusUpdated = true
			}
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
			APIReader:   r.APIReader,
		}

		addonStart := time.Now()
		if err := controller.Reconcile(ctx, addonConfig); err != nil {
			needsRetry = true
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

	if needsRetry {
		return ctrl.Result{RequeueAfter: 30 * time.Second}, utilerrors.NewAggregate(cleanupErrors)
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
	r.APIReader = mgr.GetAPIReader()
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
