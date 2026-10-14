package adapter

import (
	contract "github.com/fize/kumquat/engine/internal/manager/rollout"

	"encoding/json"
	"fmt"

	jsonpatch "github.com/evanphx/json-patch/v5"
	apps "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

type RolloutBuilder struct{}

func NewRolloutBuilder() *RolloutBuilder { return &RolloutBuilder{} }
func (b *RolloutBuilder) BuildEmptyRollout(app *apps.Application) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(getRolloutGVK())
	u.SetName(app.Name)
	u.SetNamespace(app.Namespace)
	return u
}
func getRolloutGVK() schema.GroupVersionKind {
	return schema.GroupVersionKind{Group: "rollouts.kruise.io", Version: "v1beta1", Kind: "Rollout"}
}
func (b *RolloutBuilder) BuildRollout(app *apps.Application, clusterName string) (*unstructured.Unstructured, error) {
	s := app.Spec.RolloutStrategy
	if s == nil {
		return nil, fmt.Errorf("rolloutStrategy required")
	}
	if err := s.Validate(app.Spec.Workload); err != nil {
		return nil, err
	}
	if s.Provider != apps.RolloutProviderKruise {
		return nil, fmt.Errorf("builder requires Kruise")
	}
	u := b.BuildEmptyRollout(app)
	u.SetLabels(map[string]string{contract.OwnerLabel: string(app.UID), "app.kubernetes.io/managed-by": "kumquat"})
	u.SetAnnotations(map[string]string{contract.ApplicationAnnotation: app.Namespace + "/" + app.Name, "rollouts.kumquat.io/cluster": clusterName})
	var steps []interface{}
	approved := int32(0)
	paused := false
	if s.Control != nil {
		paused = s.Control.Paused
		if s.Control.ApprovedStep != nil {
			approved = *s.Control.ApprovedStep
		}
	}
	if s.Type == apps.RolloutTypeCanary {
		for i, step := range s.Canary.Steps {
			var replicas interface{} = step.Replicas.IntVal
			if step.Replicas.Type == 1 {
				replicas = step.Replicas.StrVal
			}
			m := map[string]interface{}{
				"replicas": replicas,
				"pause":    map[string]interface{}{"duration": int32(0)},
			}
			if p := step.Pause; p != nil {
				pause := map[string]interface{}{}
				if p.DurationSeconds != nil {
					pause["duration"] = *p.DurationSeconds
				} else if approved >= int32(i+1) {
					pause["duration"] = int32(0)
				}
				m["pause"] = pause
			}
			steps = append(steps, m)
		}
	} else {
		if s.BlueGreen.PromotionPolicy == apps.PromotionManual {
			previewPause := map[string]interface{}{}
			if approved >= 1 {
				previewPause["duration"] = int32(0)
			}
			steps = append(steps,
				map[string]interface{}{
					"replicas": "100%",
					"traffic":  "0%",
					"pause":    previewPause,
				},
				map[string]interface{}{
					"replicas": "100%",
					"traffic":  "100%",
					"pause":    map[string]interface{}{"duration": int32(0)},
				},
			)
		} else {
			steps = append(steps, map[string]interface{}{
				"replicas": "100%",
				"traffic":  "100%",
				"pause":    map[string]interface{}{"duration": int32(0)},
			})
		}
	}
	branch := "canary"
	if s.Type == apps.RolloutTypeBlueGreen {
		branch = "blueGreen"
	}
	u.Object["spec"] = map[string]interface{}{"disabled": false, "workloadRef": map[string]interface{}{"apiVersion": app.Spec.Workload.APIVersion, "kind": app.Spec.Workload.Kind, "name": app.Name}, "strategy": map[string]interface{}{"paused": paused, branch: map[string]interface{}{"steps": steps}}}
	raw, err := json.Marshal(u.Object)
	if err != nil {
		return nil, err
	}
	if s.ProviderConfig != nil && len(s.ProviderConfig.Kruise.Patches) > 0 {
		encoded, e := json.Marshal(s.ProviderConfig.Kruise.Patches)
		if e != nil {
			return nil, e
		}
		patch, e := jsonpatch.DecodePatch(encoded)
		if e != nil {
			return nil, e
		}
		raw, e = patch.Apply(raw)
		if e != nil {
			return nil, fmt.Errorf("provider patch: %w", e)
		}
	}
	// Decode into Kubernetes JSON primitives before using unstructured clients.
	if err = json.Unmarshal(raw, &u.Object); err != nil {
		return nil, err
	}
	{
		routings, found, e := unstructured.NestedSlice(u.Object, "spec", "strategy", branch, "trafficRoutings")
		if e != nil {
			return nil, e
		}
		if s.Type == apps.RolloutTypeBlueGreen && (!found || len(routings) != 1) {
			return nil, fmt.Errorf("kruise BlueGreen activeService requires one providerConfig.kruise.patches trafficRoutings entry with an ingress, gateway, or customNetworkRefs routing target")
		}
		if found {
			for _, r := range routings {
				m, ok := r.(map[string]interface{})
				if !ok {
					return nil, fmt.Errorf("trafficRoutings must contain objects")
				}
				if s.Type == apps.RolloutTypeBlueGreen {
					m["service"] = s.BlueGreen.ActiveService
					if m["ingress"] == nil && m["gateway"] == nil && m["customNetworkRefs"] == nil {
						return nil, fmt.Errorf("kruise BlueGreen trafficRoutings requires a routing target (ingress, gateway, or customNetworkRefs)")
					}
				}
				if _, found := m["gracePeriodSeconds"]; !found {
					m["gracePeriodSeconds"] = int64(3)
				}
			}
			if e = unstructured.SetNestedSlice(u.Object, routings, "spec", "strategy", branch, "trafficRoutings"); e != nil {
				return nil, e
			}
		}
	}
	// JSON unmarshalling produces floats; Kubernetes requires integer primitives.
	normalized, e := json.Marshal(u.Object)
	if e != nil {
		return nil, e
	}
	decoded := &unstructured.Unstructured{}
	if e = decoded.UnmarshalJSON(normalized); e != nil {
		return nil, e
	}
	return decoded, nil
}
