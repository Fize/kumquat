package application

import (
	"fmt"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
)

type RolloutBuilder struct {
	calculator *GlobalReplicaCalculator
}

func NewRolloutBuilder() *RolloutBuilder {
	return &RolloutBuilder{
		calculator: NewGlobalReplicaCalculator(),
	}
}

func (b *RolloutBuilder) BuildRollout(
	app *appsv1alpha1.Application,
	clusterName string,
	assignment *ClusterReplicaAssignment,
) (*unstructured.Unstructured, error) {
	if app.Spec.RolloutStrategy == nil {
		return nil, fmt.Errorf("no rollout strategy specified")
	}

	strategy := app.Spec.RolloutStrategy

	rollout := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "rollouts.kruise.io/v1alpha1",
			"kind":       "Rollout",
			"metadata": map[string]interface{}{
				"name":      app.Name,
				"namespace": app.Namespace,
				"labels": map[string]interface{}{
					"app.kubernetes.io/name":       app.Name,
					"app.kubernetes.io/managed-by": "kumquat",
					"kumquat.io/application":       app.Name,
					"kumquat.io/cluster":           clusterName,
				},
				"ownerReferences": []interface{}{
					map[string]interface{}{
						"apiVersion":         app.APIVersion,
						"blockOwnerDeletion": true,
						"controller":         true,
						"kind":               app.Kind,
						"name":               app.Name,
						"uid":                string(app.UID),
					},
				},
			},
			"spec": b.buildRolloutSpec(app, strategy, assignment),
		},
	}

	return rollout, nil
}

func (b *RolloutBuilder) buildRolloutSpec(
	app *appsv1alpha1.Application,
	strategy *appsv1alpha1.RolloutStrategy,
	assignment *ClusterReplicaAssignment,
) map[string]interface{} {
	spec := map[string]interface{}{
		"objectRef": map[string]interface{}{
			"workloadRef": map[string]interface{}{
				"apiVersion": app.Spec.Workload.APIVersion,
				"kind":       app.Spec.Workload.Kind,
				"name":       app.Name,
			},
		},
	}

	switch strategy.Type {
	case appsv1alpha1.RolloutTypeCanary:
		if s := b.buildCanaryStrategy(strategy, assignment); s != nil {
			spec["strategy"] = s
		}
	case appsv1alpha1.RolloutTypeBlueGreen:
		if s := b.buildBlueGreenStrategy(strategy); s != nil {
			spec["strategy"] = s
		}
	case appsv1alpha1.RolloutTypeABTest:
		if s := b.buildABTestStrategy(strategy, assignment); s != nil {
			spec["strategy"] = s
		}
	}

	return spec
}

// When GlobalReplicaDistribution is enabled, it uses absolute replica counts;
// otherwise, it falls back to percentage-based steps.
func (b *RolloutBuilder) buildCanaryStrategy(strategy *appsv1alpha1.RolloutStrategy, assignment *ClusterReplicaAssignment) map[string]interface{} {
	if strategy.Canary == nil {
		return nil
	}

	var steps []interface{}

	if strategy.Canary.GlobalReplicaDistribution != nil && assignment != nil {
		steps = []interface{}{
			map[string]interface{}{
				"replicas": int64(assignment.CanaryReplicas),
			},
		}
	} else {
		steps = b.buildCanarySteps(strategy.Canary.Steps)
	}

	canary := map[string]interface{}{
		"steps": steps,
	}

	if strategy.Canary.TrafficRouting != nil {
		canary["trafficRouting"] = b.buildTrafficRouting(strategy.Canary.TrafficRouting)
	}

	return map[string]interface{}{
		"canary": canary,
	}
}

func (b *RolloutBuilder) buildBlueGreenStrategy(strategy *appsv1alpha1.RolloutStrategy) map[string]interface{} {
	if strategy.BlueGreen == nil {
		return nil
	}

	blueGreen := map[string]interface{}{
		"activeService": strategy.BlueGreen.ActiveService,
	}

	if strategy.BlueGreen.PreviewService != "" {
		blueGreen["previewService"] = strategy.BlueGreen.PreviewService
	}

	if strategy.BlueGreen.AutoPromotionEnabled {
		blueGreen["autoPromotionEnabled"] = true
	}

	if strategy.BlueGreen.ScaleDownDelaySeconds > 0 {
		blueGreen["scaleDownDelaySeconds"] = int64(strategy.BlueGreen.ScaleDownDelaySeconds)
	}

	return map[string]interface{}{
		"blueGreen": blueGreen,
	}
}

func (b *RolloutBuilder) buildABTestStrategy(strategy *appsv1alpha1.RolloutStrategy, assignment *ClusterReplicaAssignment) map[string]interface{} {
	if strategy.ABTest == nil || assignment == nil {
		return nil
	}

	isCandidate := false
	for _, c := range strategy.ABTest.CandidateClusters {
		if c == assignment.ClusterName {
			isCandidate = true
			break
		}
	}

	var canaryReplicas int32
	if isCandidate {
		canaryReplicas = int32(float64(assignment.TotalReplicas) * float64(strategy.ABTest.TrafficSplit) / 100.0)
	} else {
		canaryReplicas = 0
	}

	steps := []interface{}{
		map[string]interface{}{
			"replicas": int64(canaryReplicas),
		},
	}

	canary := map[string]interface{}{
		"steps": steps,
	}

	return map[string]interface{}{
		"canary": canary,
	}
}

func (b *RolloutBuilder) buildCanarySteps(steps []appsv1alpha1.CanaryStep) []interface{} {
	var result []interface{}

	for _, step := range steps {
		stepObj := map[string]interface{}{
			"replicas": fmt.Sprintf("%d%%", step.Weight),
		}

		if step.Pause != nil && step.Pause.Duration != nil {
			stepObj["pause"] = map[string]interface{}{
				"duration": int64(*step.Pause.Duration),
			}
		}

		result = append(result, stepObj)
	}

	return result
}

func (b *RolloutBuilder) buildTrafficRouting(tr *appsv1alpha1.TrafficRouting) map[string]interface{} {
	traffic := map[string]interface{}{}

	if tr.Istio != nil {
		istioConfig := map[string]interface{}{
			"virtualService": map[string]interface{}{
				"name": tr.Istio.VirtualService,
			},
		}
		if tr.Istio.DestinationRule != "" {
			istioConfig["destinationRule"] = map[string]interface{}{
				"name": tr.Istio.DestinationRule,
			}
		}
		traffic["istio"] = istioConfig
	}

	if tr.Nginx != nil {
		traffic["nginx"] = map[string]interface{}{
			"annotation": map[string]interface{}{
				"name": tr.Nginx.Ingress,
			},
		}
	}

	return traffic
}

func (b *RolloutBuilder) BuildEmptyRollout(app *appsv1alpha1.Application) *unstructured.Unstructured {
	return &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "rollouts.kruise.io/v1alpha1",
			"kind":       "Rollout",
			"metadata": map[string]interface{}{
				"name":      app.Name,
				"namespace": app.Namespace,
			},
		},
	}
}

func getRolloutGVK() schema.GroupVersionKind {
	return schema.GroupVersionKind{
		Group:   "rollouts.kruise.io",
		Version: "v1alpha1",
		Kind:    "Rollout",
	}
}
