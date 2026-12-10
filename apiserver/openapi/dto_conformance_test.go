package openapi_test

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/fize/kumquat/apiserver/pkg/dto"
	"github.com/fize/kumquat/apiserver/pkg/model"
	"github.com/fize/kumquat/apiserver/pkg/service"
	"gopkg.in/yaml.v3"
)

// TestResourceDTOsMatchSchemas keeps the Go DTOs of the resource API and their
// OpenAPI schemas in step, field by field, in both directions.
func TestResourceDTOsMatchSchemas(t *testing.T) {
	b, err := os.ReadFile("openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]interface{} `yaml:"properties"`
			} `yaml:"schemas"`
		} `yaml:"components"`
	}
	if err := yaml.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	pairs := map[string]interface{}{
		"Container": dto.Container{}, "PodTemplate": dto.PodTemplate{}, "PolicyOverride": dto.PolicyOverride{},
		"ContainerOverride": dto.ContainerOverride{}, "ConfigOverride": dto.ConfigOverride{}, "Config": dto.Config{}, "SecretMount": dto.SecretMount{},
		"EnvironmentVariable": dto.EnvironmentVariable{}, "EnvValueSource": dto.EnvValueSource{}, "SecretKeyRef": dto.SecretKeyRef{},
		"ResourceRequirements": dto.ResourceRequirements{}, "ApplicationDesired": dto.ApplicationDesired{},
		"ClusterAffinity": dto.ClusterAffinity{}, "ClusterSelectorTerm": dto.ClusterSelectorTerm{},
		"ClusterSelectorRequirement": dto.ClusterSelectorRequirement{}, "WeightedClusterSelectorTerm": dto.WeightedClusterSelectorTerm{},
		"RolloutStrategy": dto.RolloutStrategy{}, "CanaryStrategy": dto.CanaryStrategy{}, "CanaryStep": dto.CanaryStep{},
		"RolloutPause": dto.RolloutPause{}, "BlueGreenStrategy": dto.BlueGreenStrategy{}, "ClusterOrder": dto.ClusterOrder{},
		"RolloutControl": dto.RolloutControl{}, "RolloutPatch": dto.RolloutPatch{}, "RolloutProviderConfig": dto.RolloutProviderConfig{},
		"WorkspaceDesired": dto.WorkspaceDesired{}, "WorkspaceConstraints": dto.WorkspaceConstraints{}, "LimitRangeItem": dto.LimitRangeItem{},
		"Condition": dto.Condition{}, "RolloutProgress": dto.RolloutProgress{}, "ClusterApplicationStatus": dto.ClusterApplicationStatus{},
		"ApplicationObserved": dto.ApplicationObserved{}, "WorkspaceQuotaUsage": dto.WorkspaceQuotaUsage{}, "WorkspaceObserved": dto.WorkspaceObserved{},
		"ClusterObserved": dto.ClusterObserved{}, "NodeCount": dto.NodeCount{}, "ClusterResourceUsage": dto.ClusterResourceUsage{},
		"ResourceStatus": dto.ResourceStatus{}, "ClusterDesired": dto.ClusterDesired{}, "Taint": dto.Taint{},
		"Operation": service.OperationView{}, "OperationEvent": model.OperationEvent{}, "PermissionInput": service.PermissionInput{},
		"Pod": dto.Pod{}, "PodOwner": dto.PodOwner{}, "PodContainer": dto.PodContainer{}, "PodSource": dto.PodSource{}, "PodPage": dto.PodPage{}, "PodLog": dto.PodLog{}, "PodEvent": dto.PodEvent{},
	}
	for name, value := range pairs {
		t.Run(name, func(t *testing.T) {
			schema, ok := doc.Components.Schemas[name]
			if !ok {
				t.Fatalf("schema %s is missing", name)
			}
			fields := jsonFields(reflect.TypeOf(value))
			for field := range fields {
				if _, ok := schema.Properties[field]; !ok {
					t.Errorf("Go field %q is not in schema %s", field, name)
				}
			}
			for property := range schema.Properties {
				if !fields[property] {
					t.Errorf("schema property %q of %s has no Go field", property, name)
				}
			}
		})
	}
	// ResourceView and RevisionView are a base schema plus the kind-specific
	// desired state.
	for name, value := range map[string]interface{}{"ResourceBase": dto.ResourceView{}, "RevisionBase": service.RevisionView{}} {
		fields := jsonFields(reflect.TypeOf(value))
		delete(fields, "desired")
		base := doc.Components.Schemas[name].Properties
		for field := range fields {
			if _, ok := base[field]; !ok {
				t.Errorf("Go field %q is not in %s", field, name)
			}
		}
		for property := range base {
			if !fields[property] {
				t.Errorf("%s property %q has no Go field", name, property)
			}
		}
	}
}

func jsonFields(t reflect.Type) map[string]bool {
	out := map[string]bool{}
	for i := 0; i < t.NumField(); i++ {
		if t.Field(i).Anonymous {
			for name := range jsonFields(t.Field(i).Type) {
				out[name] = true
			}
			continue
		}
		tag := t.Field(i).Tag.Get("json")
		name := strings.Split(tag, ",")[0]
		if name != "" && name != "-" {
			out[name] = true
		}
	}
	return out
}
