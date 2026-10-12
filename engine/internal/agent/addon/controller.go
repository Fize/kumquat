package addon

import (
	"context"
	"errors"
	"time"

	"github.com/fize/kumquat/engine/internal/addon"
	storagev1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
)

type AddonReconciler struct {
	HubClient      client.Client
	LocalClient    client.Client
	LocalAPIReader client.Reader
	Scheme         *runtime.Scheme
	ClusterName    string
	Controllers    map[string]addon.AddonController
	Registry       addon.AddonRegistry
}

func (r *AddonReconciler) getRegistry() addon.AddonRegistry {
	if r.Registry != nil {
		return r.Registry
	}
	return addon.GetRegistry()
}

func (r *AddonReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	if req.Name != r.ClusterName {
		return ctrl.Result{}, nil
	}

	var cluster storagev1alpha1.ManagedCluster
	if err := r.HubClient.Get(ctx, req.NamespacedName, &cluster); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	logger.Info("Reconciling addons for cluster", "cluster", cluster.Name)

	statusUpdated := false
	needsRetry := false
	addonStatuses := cluster.Status.AddonStatus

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
			controller := r.Controllers[addonName]
			if controller == nil {
				addonStatuses = updateAddonStatus(addonStatuses, addonName, "Pending", "Cleanup controller not registered")
				needsRetry = true
			} else if err := controller.Cleanup(ctx, addon.AddonConfig{ClusterName: cluster.Name, Config: config, Client: r.LocalClient, APIReader: r.LocalAPIReader}); err != nil {
				addonStatuses = updateAddonStatus(addonStatuses, addonName, "Failed", err.Error())
				needsRetry = true
			} else {
				addonStatuses = updateAddonStatus(addonStatuses, addonName, "Disabled", "Addon cleanup completed")
			}
			statusUpdated = true
			continue
		}

		controller, ok := r.Controllers[addonName]
		if !ok || controller == nil {
			logger.V(1).Info("No AgentController for addon, skipping", "addon", addonName)
			addonStatuses = updateAddonStatus(addonStatuses, addonName, "Pending", "Controller not registered")
			statusUpdated = true
			continue
		}

		addonConfig := addon.AddonConfig{
			ClusterName: cluster.Name,
			Config:      config,
			Client:      r.LocalClient,
			APIReader:   r.LocalAPIReader,
		}

		logger.Info("Calling AgentController.Reconcile", "addon", addonName)
		if err := controller.Reconcile(ctx, addonConfig); err != nil {
			if errors.Is(err, addon.ErrPrerequisitesNotMet) {
				logger.V(1).Info("Addon prerequisites not met, will retry", "addon", addonName, "error", err)
				addonStatuses = updateAddonStatus(addonStatuses, addonName, "Pending", err.Error())
			} else {
				logger.Error(err, "Failed to reconcile addon", "addon", addonName)
				addonStatuses = updateAddonStatus(addonStatuses, addonName, "Failed", err.Error())
			}
			statusUpdated = true
			continue
		}
		logger.Info("Successfully reconciled addon", "addon", addonName)
		addonStatuses = updateAddonStatus(addonStatuses, addonName, "Applied", "Addon successfully applied")
		statusUpdated = true
	}

	if statusUpdated {
		var latestCluster storagev1alpha1.ManagedCluster
		if err := r.HubClient.Get(ctx, req.NamespacedName, &latestCluster); err != nil {
			return ctrl.Result{}, err
		}
		latestCluster.Status.AddonStatus = addonStatuses
		if err := r.HubClient.Status().Update(ctx, &latestCluster); err != nil {
			logger.Error(err, "Failed to update addon status on Hub")
			return ctrl.Result{}, err
		}
	}

	if needsRetry {
		return ctrl.Result{RequeueAfter: 30 * time.Second}, nil
	}
	return ctrl.Result{}, nil
}

func updateAddonStatus(statuses []storagev1alpha1.AddonStatus, name, state, message string) []storagev1alpha1.AddonStatus {
	for i := range statuses {
		if statuses[i].Name == name {
			statuses[i].State = state
			statuses[i].Message = message
			return statuses
		}
	}
	return append(statuses, storagev1alpha1.AddonStatus{
		Name:    name,
		State:   state,
		Message: message,
	})
}

func (r *AddonReconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.LocalAPIReader = mgr.GetAPIReader()
	r.Controllers = make(map[string]addon.AddonController)

	for _, a := range r.getRegistry().List() {
		c, err := a.AgentController(mgr)
		if err != nil {
			return err
		}
		if c != nil {
			r.Controllers[a.Name()] = c
		}
	}

	return mgr.Add(r)
}

// Start implements the manager.Runnable interface for periodic reconciliation.
// Since Sub clusters typically do not have the ManagedCluster CRD installed,
// we cannot rely on controller-runtime watches. Instead we poll the Hub
// every 30 seconds and reconcile addons locally.
func (r *AddonReconciler) Start(ctx context.Context) error {
	logger := log.FromContext(ctx)
	logger.Info("Starting periodic addon reconciliation", "cluster", r.ClusterName)

	req := ctrl.Request{NamespacedName: types.NamespacedName{Name: r.ClusterName}}

	// Initial reconciliation
	if _, err := r.Reconcile(ctx, req); err != nil {
		logger.Error(err, "Initial addon reconciliation failed")
	}

	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if _, err := r.Reconcile(ctx, req); err != nil {
				logger.Error(err, "Periodic addon reconciliation failed")
			}
		}
	}
}
