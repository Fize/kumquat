package cluster

import (
	"context"
	"sync"
	"time"

	"github.com/fize/kumquat/engine/internal/clusterstatus"
	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
)

// HubStatusReporter is the agent heartbeat for remote Hub clusters, run inside
// the manager. No agent runs in a cluster that Engine dials, so the manager
// runs one heartbeat goroutine per such cluster. Each goroutine does what an
// agent does: observe its cluster every interval and publish the same status
// fields (lastKeepAliveTime, resourceSummary, nodeSummary, kubernetesVersion).
// The ClusterReconciler then applies the same heartbeat-timeout rules it
// applies to Edge clusters.
//
// It is a manager Runnable, so it only runs on the elected leader and all
// goroutines stop with the manager.
type HubStatusReporter struct {
	// Client writes ManagedCluster status on the Hub.
	Client   client.Client
	Interval time.Duration
	// Observe reads one cluster; ClientManager.Observe in production.
	Observe func(ctx context.Context, clusterName string) (clusterstatus.Status, error)

	mu      sync.Mutex
	ctx     context.Context
	cancels map[string]context.CancelFunc
}

// Start implements manager.Runnable.
func (h *HubStatusReporter) Start(ctx context.Context) error {
	h.mu.Lock()
	h.ctx = ctx
	if h.cancels == nil {
		h.cancels = map[string]context.CancelFunc{}
	}
	h.mu.Unlock()
	<-ctx.Done()
	h.mu.Lock()
	for name, cancel := range h.cancels {
		cancel()
		delete(h.cancels, name)
	}
	h.mu.Unlock()
	return nil
}

// Ensure starts the cluster's heartbeat goroutine unless it is running. It
// reports false before the reporter has started; callers requeue.
func (h *HubStatusReporter) Ensure(clusterName string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ctx == nil || h.ctx.Err() != nil {
		return false
	}
	if _, running := h.cancels[clusterName]; running {
		return true
	}
	ctx, cancel := context.WithCancel(h.ctx)
	h.cancels[clusterName] = cancel
	go h.run(ctx, clusterName)
	return true
}

// Stop ends the cluster's heartbeat goroutine, if any.
func (h *HubStatusReporter) Stop(clusterName string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if cancel, ok := h.cancels[clusterName]; ok {
		cancel()
		delete(h.cancels, clusterName)
	}
}

// Running reports whether the cluster has a heartbeat goroutine.
func (h *HubStatusReporter) Running(clusterName string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, ok := h.cancels[clusterName]
	return ok
}

func (h *HubStatusReporter) interval() time.Duration {
	if h.Interval <= 0 {
		return defaultHubStatusInterval
	}
	return h.Interval
}

func (h *HubStatusReporter) run(ctx context.Context, clusterName string) {
	logger := log.Log.WithValues("cluster", clusterName)
	logger.Info("Starting hub cluster heartbeat", "interval", h.interval())
	ticker := time.NewTicker(h.interval())
	defer ticker.Stop()
	for {
		if gone := h.beat(ctx, clusterName); gone {
			h.Stop(clusterName)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// beat performs one heartbeat. A failed observation publishes nothing, so the
// last heartbeat ages until the reconciler marks the cluster Offline. It
// reports true when the cluster no longer exists.
func (h *HubStatusReporter) beat(ctx context.Context, clusterName string) bool {
	observed, err := h.Observe(ctx, clusterName)
	if err != nil {
		if ctx.Err() == nil {
			log.Log.Info("Hub cluster heartbeat failed", "cluster", clusterName, "error", err.Error())
		}
		return false
	}
	var cluster clusterv1alpha1.ManagedCluster
	if err := h.Client.Get(ctx, client.ObjectKey{Name: clusterName}, &cluster); err != nil {
		return apierrors.IsNotFound(err)
	}
	original := cluster.DeepCopy()
	now := metav1.Now()
	cluster.Status.LastKeepAliveTime = &now
	observed.Apply(&cluster.Status)
	// A merge patch of the heartbeat fields only, so it never overwrites the
	// state the reconciler owns.
	if err := h.Client.Status().Patch(ctx, &cluster, client.MergeFrom(original)); err != nil && ctx.Err() == nil {
		log.Log.Error(err, "Failed to publish hub cluster heartbeat", "cluster", clusterName)
	}
	return false
}
