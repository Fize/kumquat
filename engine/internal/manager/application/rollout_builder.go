package application

import (
	"encoding/json"
	"fmt"
	kubejson "k8s.io/apimachinery/pkg/util/json"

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

	if err := app.Spec.RolloutStrategy.Validate(app.Spec.Workload); err != nil {
		return nil, err
	}
	strategy := app.Spec.RolloutStrategy

	rollout := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": rolloutAPIVersion(app),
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

	if strategy.Type == appsv1alpha1.RolloutTypeBlueGreen {
		spec["workloadRef"] = spec["objectRef"].(map[string]interface{})["workloadRef"]
		delete(spec, "objectRef")
	}
	switch strategy.Type {
	case appsv1alpha1.RolloutTypeCanary:
		if s := b.buildCanaryStrategy(strategy, assignment, app.Name); s != nil {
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

	if strategy.Paused {
		if generated, ok := spec["strategy"].(map[string]interface{}); ok {
			generated["paused"] = true
		}
	}
	return spec
}

// When GlobalReplicaDistribution is enabled, it uses absolute replica counts;
// otherwise, it falls back to percentage-based steps.
func (b *RolloutBuilder) buildCanaryStrategy(strategy *appsv1alpha1.RolloutStrategy, assignment *ClusterReplicaAssignment, serviceName string) map[string]interface{} {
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
		canary["trafficRoutings"] = []interface{}{b.buildTrafficRouting(strategy.Canary.TrafficRouting, serviceName)}
	}

	return map[string]interface{}{
		"canary": canary,
	}
}

func (b *RolloutBuilder) buildBlueGreenStrategy(strategy *appsv1alpha1.RolloutStrategy) map[string]interface{} {
	if strategy.BlueGreen == nil {
		return nil
	}

	encoded, _ := json.Marshal(strategy.BlueGreen)
	var blueGreen map[string]interface{}
	_ = kubejson.Unmarshal(encoded, &blueGreen)
	return map[string]interface{}{"blueGreen": blueGreen}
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

func (b *RolloutBuilder) buildTrafficRouting(tr *appsv1alpha1.TrafficRouting, serviceName string) map[string]interface{} {
	traffic := map[string]interface{}{"service": serviceName}
	if tr.Istio != nil {
		refs := []interface{}{map[string]interface{}{"apiVersion": "networking.istio.io/v1alpha3", "kind": "VirtualService", "name": tr.Istio.VirtualService}}
		if tr.Istio.DestinationRule != "" {
			refs = append(refs, map[string]interface{}{"apiVersion": "networking.istio.io/v1alpha3", "kind": "DestinationRule", "name": tr.Istio.DestinationRule})
		}
		traffic["customNetworkRefs"] = refs
	}
	if tr.Nginx != nil {
		traffic["ingress"] = map[string]interface{}{"name": tr.Nginx.Ingress, "classType": "nginx"}
	}
	return traffic
}

func rolloutAPIVersion(app *appsv1alpha1.Application) string {
	if app.Spec.RolloutStrategy != nil && app.Spec.RolloutStrategy.Type == appsv1alpha1.RolloutTypeBlueGreen {
		return "rollouts.kruise.io/v1beta1"
	}
	return "rollouts.kruise.io/v1alpha1"
}

func (b *RolloutBuilder) BuildEmptyRollout(app *appsv1alpha1.Application) *unstructured.Unstructured {
	return &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": rolloutAPIVersion(app),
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
