package application

import (
	"context"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
)

type RolloutStatusAggregator struct {
	ClientManager clientManager
}

func NewRolloutStatusAggregator(cm clientManager) *RolloutStatusAggregator {
	return &RolloutStatusAggregator{
		ClientManager: cm,
	}
}

func (a *RolloutStatusAggregator) AggregateRolloutStatus(ctx context.Context, app *appsv1alpha1.Application, clusters []string) error {
	logger := log.FromContext(ctx)

	if app.Spec.RolloutStrategy == nil {
		logger.V(1).Info("No rollout strategy, skipping status aggregation")
		return nil
	}

	for _, clusterName := range clusters {
		targetClient, err := a.ClientManager.GetClient(ctx, clusterName)
		if err != nil {
			logger.Error(err, "Failed to get client for cluster", "cluster", clusterName)
			continue
		}

		rolloutStatus, err := a.getRolloutStatus(ctx, targetClient, app)
		if err != nil {
			logger.Error(err, "Failed to get rollout status", "cluster", clusterName)
			continue
		}

		a.updateClusterRolloutStatus(app, clusterName, rolloutStatus)
		logger.V(1).Info("Rollout status aggregated", "cluster", clusterName, "phase", rolloutStatus.Phase)
	}

	return nil
}

func (a *RolloutStatusAggregator) getRolloutStatus(ctx context.Context, cli client.Client, app *appsv1alpha1.Application) (*appsv1alpha1.RolloutStatus, error) {
	rollout := &unstructured.Unstructured{}
	rollout.SetAPIVersion("rollouts.kruise.io/v1alpha1")
	rollout.SetKind("Rollout")
	rollout.SetName(app.Name)
	rollout.SetNamespace(app.Namespace)

	if err := cli.Get(ctx, client.ObjectKey{Name: app.Name, Namespace: app.Namespace}, rollout); err != nil {
		return nil, err
	}

	return a.extractRolloutStatus(rollout), nil
}

func (a *RolloutStatusAggregator) extractRolloutStatus(rollout *unstructured.Unstructured) *appsv1alpha1.RolloutStatus {
	status := &appsv1alpha1.RolloutStatus{}

	if phase, found, _ := unstructured.NestedString(rollout.Object, "status", "phase"); found {
		status.Phase = appsv1alpha1.RolloutStatusPhase(phase)
	}

	if message, found, _ := unstructured.NestedString(rollout.Object, "status", "message"); found {
		status.Message = message
	}

	if currentStep, found, _ := unstructured.NestedInt64(rollout.Object, "status", "currentStepIndex"); found {
		status.CurrentStep = int32(currentStep)
	}

	if weight, found, _ := unstructured.NestedInt64(rollout.Object, "status", "currentStepWeight"); found {
		status.CurrentStepWeight = int32(weight)
	}

	if stableReplicas, found, _ := unstructured.NestedInt64(rollout.Object, "status", "stableReplicas"); found {
		status.StableReplicas = int32(stableReplicas)
	}

	if canaryReplicas, found, _ := unstructured.NestedInt64(rollout.Object, "status", "canaryReplicas"); found {
		status.CanaryReplicas = int32(canaryReplicas)
	}

	if updatedReplicas, found, _ := unstructured.NestedInt64(rollout.Object, "status", "updatedReplicas"); found {
		status.UpdatedReplicas = int32(updatedReplicas)
	}

	if readyReplicas, found, _ := unstructured.NestedInt64(rollout.Object, "status", "readyReplicas"); found {
		status.ReadyReplicas = int32(readyReplicas)
	}

	return status
}

func (a *RolloutStatusAggregator) updateClusterRolloutStatus(app *appsv1alpha1.Application, clusterName string, rolloutStatus *appsv1alpha1.RolloutStatus) {
	for i := range app.Status.ClustersStatus {
		if app.Status.ClustersStatus[i].ClusterName == clusterName {
			app.Status.ClustersStatus[i].Rollout = rolloutStatus
			return
		}
	}

	app.Status.ClustersStatus = append(app.Status.ClustersStatus, appsv1alpha1.ClusterStatus{
		ClusterName: clusterName,
		Rollout:     rolloutStatus,
	})
}
