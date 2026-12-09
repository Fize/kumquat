package health

import (
	"context"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/fize/kumquat/engine/internal/manager/scheduler/framework"
	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
)

type Health struct{}

func (h *Health) Name() string { return "Health" }

// Filter admits only Ready clusters: adopted and with a fresh heartbeat.
// Pending (not adopted, or not yet observed) and Offline clusters are skipped.
func (h *Health) Filter(ctx context.Context, state *framework.CycleState, app *appsv1alpha1.Application, cluster *clusterv1alpha1.ManagedCluster) *framework.Status {
	// Adoption is checked on its own: an agent writes its cluster's status, so
	// status.state alone does not prove an administrator adopted it.
	if !cluster.IsAdopted() {
		return framework.NewStatus(framework.Unschedulable, "cluster is not adopted")
	}
	if !cluster.DeletionTimestamp.IsZero() {
		return framework.NewStatus(framework.Unschedulable, "cluster is being deleted")
	}
	if cluster.Status.State != clusterv1alpha1.ClusterReady {
		return framework.NewStatus(framework.Unschedulable, fmt.Sprintf("cluster is %s", stateName(cluster.Status.State)))
	}
	for _, cond := range cluster.Status.Conditions {
		switch cond.Type {
		case "Ready":
			if cond.Status != metav1.ConditionTrue {
				return framework.NewStatus(framework.Unschedulable, "cluster is not ready")
			}
		case "Reachable":
			if cond.Status != metav1.ConditionTrue {
				return framework.NewStatus(framework.Unschedulable, "cluster is not reachable")
			}
		}
	}
	return framework.NewStatus(framework.Success, "")
}

func stateName(state clusterv1alpha1.ClusterState) string {
	if state == "" {
		return "not reconciled"
	}
	return string(state)
}

func New() framework.Plugin { return &Health{} }
