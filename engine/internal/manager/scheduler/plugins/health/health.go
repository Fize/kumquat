package health

import (
	"context"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/fize/kumquat/engine/internal/manager/scheduler/framework"
	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
)

type Health struct{}

func (h *Health) Name() string { return "Health" }

func (h *Health) Filter(ctx context.Context, state *framework.CycleState, app *appsv1alpha1.Application, cluster *clusterv1alpha1.ManagedCluster) *framework.Status {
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

func New() framework.Plugin { return &Health{} }
