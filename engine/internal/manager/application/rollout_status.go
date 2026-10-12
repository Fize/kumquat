package application

import (
	"context"
	"strconv"
	"strings"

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
	rollout.SetAPIVersion(rolloutAPIVersion(app))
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
		if phase == "Healthy" {
			// Kruise 0.6.2 uses Healthy for a completed rollout.
			status.Phase = appsv1alpha1.RolloutPhaseSucceeded
		} else {
			status.Phase = appsv1alpha1.RolloutStatusPhase(phase)
		}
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

	// Kruise publishes strategy-specific observations under nested status.
	branch := "canaryStatus"
	strategy := "canary"
	if _, found, _ := unstructured.NestedMap(rollout.Object, "status", "blueGreenStatus"); found {
		branch = "blueGreenStatus"
		strategy = "blueGreen"
	}
	if nested, found, _ := unstructured.NestedMap(rollout.Object, "status", branch); found {
		if current, ok := nested["currentStepIndex"].(int64); ok {
			if current > 0 {
				status.CurrentStep = int32(current - 1)
			}
			steps, _, _ := unstructured.NestedSlice(rollout.Object, "spec", "strategy", strategy, "steps")
			if current > 0 && int(current) <= len(steps) {
				step, _ := steps[current-1].(map[string]interface{})
				if replicas, ok := step["replicas"].(string); ok && strings.HasSuffix(replicas, "%") {
					weight, err := strconv.ParseInt(strings.TrimSuffix(replicas, "%"), 10, 32)
					if err == nil {
						status.CurrentStepWeight = int32(weight)
					}
				}
			}
		}
		if message, ok := nested["message"].(string); ok && message != "" {
			status.Message = message
		}
		if branch == "blueGreenStatus" {
			if count, ok := nested["updatedReplicas"].(int64); ok {
				status.UpdatedReplicas = int32(count)
			}
			if count, ok := nested["updatedReadyReplicas"].(int64); ok {
				status.ReadyReplicas = int32(count)
			}
		} else {
			if count, ok := nested["canaryReplicas"].(int64); ok {
				status.CanaryReplicas = int32(count)
				status.UpdatedReplicas = int32(count)
			}
			if count, ok := nested["canaryReadyReplicas"].(int64); ok {
				status.ReadyReplicas = int32(count)
			}
		}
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
