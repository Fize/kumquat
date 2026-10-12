package application

import (
	"context"
	"fmt"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/util/retry"
	"reflect"

	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime/schema"
	utilerrors "k8s.io/apimachinery/pkg/util/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
)

type RolloutCoordinator struct {
	ClientManager clientManager
	Builder       *RolloutBuilder
	Calculator    *GlobalReplicaCalculator
}

type clientManager interface {
	GetClient(ctx context.Context, clusterName string) (client.Client, error)
}

func NewRolloutCoordinator(cm clientManager) *RolloutCoordinator {
	return &RolloutCoordinator{
		ClientManager: cm,
		Builder:       NewRolloutBuilder(),
		Calculator:    NewGlobalReplicaCalculator(),
	}
}

func (c *RolloutCoordinator) ReconcileRollout(ctx context.Context, app *appsv1alpha1.Application, topology []appsv1alpha1.ClusterTopology) error {
	logger := log.FromContext(ctx)

	if app.Spec.RolloutStrategy == nil {
		logger.V(1).Info("No rollout strategy, skipping")
		return nil
	}

	strategy := app.Spec.RolloutStrategy

	var totalReplicas int32
	for _, t := range topology {
		totalReplicas += t.Replicas
	}

	var orderedClusters []string
	if strategy.ClusterOrder != nil && strategy.ClusterOrder.Type == appsv1alpha1.ClusterOrderSequential {
		for _, t := range topology {
			orderedClusters = append(orderedClusters, t.Name)
		}
	} else {
		for _, t := range topology {
			orderedClusters = append(orderedClusters, t.Name)
		}
	}

	var clusterAssignments map[string]ClusterReplicaAssignment
	if strategy.Type == appsv1alpha1.RolloutTypeCanary && strategy.Canary != nil && strategy.Canary.GlobalReplicaDistribution != nil {
		currentPercent := c.getCurrentStepPercent(app)

		var err error
		clusterAssignments, err = c.Calculator.CalculateReplicas(
			currentPercent,
			totalReplicas,
			topology,
			strategy.Canary.GlobalReplicaDistribution,
		)
		if err != nil {
			return fmt.Errorf("failed to calculate replica distribution: %w", err)
		}

		logger.Info("Global replica distribution calculated", "totalReplicas", totalReplicas, "currentPercent", currentPercent)
		for clusterName, assignment := range clusterAssignments {
			logger.Info("Cluster assignment", "cluster", clusterName, "canary", assignment.CanaryReplicas, "stable", assignment.StableReplicas)
		}
	}

	for i, clusterName := range orderedClusters {
		logger := logger.WithValues("cluster", clusterName, "index", i)

		if strategy.ClusterOrder != nil && strategy.ClusterOrder.Type == appsv1alpha1.ClusterOrderSequential && i > 0 {
			prevCluster := orderedClusters[i-1]
			if !c.isRolloutComplete(ctx, app, prevCluster) {
				logger.Info("Pausing sequential rollout: previous cluster not complete", "previous", prevCluster)
				continue
			}
		}

		targetClient, err := c.ClientManager.GetClient(ctx, clusterName)
		if err != nil {
			logger.Error(err, "Failed to get client for cluster")
			continue
		}

		var assignment *ClusterReplicaAssignment
		if clusterAssignments != nil {
			if a, ok := clusterAssignments[clusterName]; ok {
				assignment = &a
			}
		}

		rollout, err := c.Builder.BuildRollout(app, clusterName, assignment)
		if err != nil {
			logger.Error(err, "Failed to build rollout resource")
			continue
		}

		if err := c.applyRollout(ctx, targetClient, rollout); err != nil {
			logger.Error(err, "Failed to apply rollout")
			continue
		}

		logger.Info("Rollout applied successfully", "cluster", clusterName)
	}

	return nil
}

func (c *RolloutCoordinator) getCurrentStepPercent(app *appsv1alpha1.Application) int32 {
	for _, status := range app.Status.ClustersStatus {
		if status.Rollout != nil && status.Rollout.CurrentStepWeight > 0 {
			return status.Rollout.CurrentStepWeight
		}
	}

	if app.Spec.RolloutStrategy != nil && app.Spec.RolloutStrategy.Canary != nil && len(app.Spec.RolloutStrategy.Canary.Steps) > 0 {
		return app.Spec.RolloutStrategy.Canary.Steps[0].Weight
	}

	return 0
}

func (c *RolloutCoordinator) isRolloutComplete(ctx context.Context, app *appsv1alpha1.Application, clusterName string) bool {
	for _, status := range app.Status.ClustersStatus {
		if status.ClusterName == clusterName && status.Rollout != nil {
			return status.Rollout.Phase == appsv1alpha1.RolloutPhaseSucceeded || status.Rollout.Phase == appsv1alpha1.RolloutPhaseInitial
		}
	}
	return false
}

func (c *RolloutCoordinator) applyRollout(ctx context.Context, cli client.Client, rollout client.Object) error {
	if err := cli.Create(ctx, rollout, &client.CreateOptions{Raw: &metav1.CreateOptions{FieldValidation: "Strict"}}); err != nil {
		if errors.IsAlreadyExists(err) {
			desired, ok := rollout.(*unstructured.Unstructured)
			if !ok {
				return fmt.Errorf("rollout must be unstructured")
			}
			return retry.RetryOnConflict(retry.DefaultRetry, func() error {
				live := &unstructured.Unstructured{}
				live.SetGroupVersionKind(desired.GroupVersionKind())
				if err := cli.Get(ctx, client.ObjectKeyFromObject(desired), live); err != nil {
					return err
				}
				before := live.DeepCopy()
				if spec, found, err := unstructured.NestedFieldCopy(desired.Object, "spec"); err != nil {
					return err
				} else if found {
					live.Object["spec"] = spec
				}
				labels := live.GetLabels()
				if labels == nil {
					labels = map[string]string{}
				}
				for key, value := range desired.GetLabels() {
					labels[key] = value
				}
				live.SetLabels(labels)
				annotations := live.GetAnnotations()
				if annotations == nil {
					annotations = map[string]string{}
				}
				for key, value := range desired.GetAnnotations() {
					annotations[key] = value
				}
				live.SetAnnotations(annotations)
				if owners := desired.GetOwnerReferences(); len(owners) > 0 {
					live.SetOwnerReferences(owners)
				}
				if reflect.DeepEqual(before.Object, live.Object) {
					return nil
				}
				// Use live resourceVersion and retain finalizers/status/controller metadata.
				return cli.Update(ctx, live, &client.UpdateOptions{Raw: &metav1.UpdateOptions{FieldValidation: "Strict"}})
			})
		}
		return fmt.Errorf("failed to create rollout: %w", err)
	}
	return nil
}

func (c *RolloutCoordinator) DeleteRollout(ctx context.Context, app *appsv1alpha1.Application, clusters []string) error {
	logger := log.FromContext(ctx)
	var errs []error

	for _, clusterName := range clusters {
		targetClient, err := c.ClientManager.GetClient(ctx, clusterName)
		if err != nil {
			logger.Error(err, "Failed to get client for cluster during rollout deletion", "cluster", clusterName)
			errs = append(errs, fmt.Errorf("cluster %s rollout client: %w", clusterName, err))
			continue
		}

		rollout := c.Builder.BuildEmptyRollout(app)
		if err := targetClient.Delete(ctx, rollout); err != nil && !errors.IsNotFound(err) && !meta.IsNoMatchError(err) {
			logger.Error(err, "Failed to delete rollout", "cluster", clusterName)
			errs = append(errs, fmt.Errorf("cluster %s delete rollout: %w", clusterName, err))
			continue
		}

		if err := targetClient.Get(ctx, client.ObjectKeyFromObject(rollout), rollout); err == nil {
			errs = append(errs, fmt.Errorf("cluster %s rollout still exists after delete", clusterName))
			continue
		} else if !errors.IsNotFound(err) && !meta.IsNoMatchError(err) {
			errs = append(errs, fmt.Errorf("cluster %s observe rollout deletion: %w", clusterName, err))
			continue
		}
		logger.Info("Rollout deleted", "cluster", clusterName)
	}

	return utilerrors.NewAggregate(errs)
}

func getRolloutGVR() schema.GroupVersionResource {
	return schema.GroupVersionResource{
		Group:    "rollouts.kruise.io",
		Version:  "v1alpha1",
		Resource: "rollouts",
	}
}
