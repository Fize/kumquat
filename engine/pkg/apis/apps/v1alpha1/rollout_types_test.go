package v1alpha1

import (
	"context"
	"encoding/json"
	extapi "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions"
	extv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	crdvalidation "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/validation"
	structural "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	celvalidation "k8s.io/apiextensions-apiserver/pkg/apiserver/schema/cel"
	admission "k8s.io/apiextensions-apiserver/pkg/apiserver/validation"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"os"
	"sigs.k8s.io/yaml"
	"strings"
	"testing"
)

func TestRolloutRejectsLegacyJSON(t *testing.T) {
	var strategy RolloutStrategy
	if err := json.Unmarshal([]byte(`{"provider":"Kruise","type":"Canary","canary":{"steps":[{"weight":20}]}}`), &strategy); err == nil {
		t.Fatal("legacy weight must be rejected rather than silently dropped")
	}
}

func TestRolloutValidationAndRoundTrip(t *testing.T) {
	valid := `{"provider":"Kruise","type":"Canary","canary":{"steps":[{"replicas":1,"pause":{"durationSeconds":0}},{"replicas":"20%","pause":{"manual":true}},{"replicas":"100%"}]},"clusterOrder":{"mode":"Sequential","clusters":["b","a"]},"control":{"paused":true,"approvedStep":2},"providerConfig":{"kruise":{"patches":[{"op":"add","path":"/spec/strategy/canary/failureThreshold","value":"20%"}]}}}`
	var s RolloutStrategy
	if e := json.Unmarshal([]byte(valid), &s); e != nil {
		t.Fatal(e)
	}
	w := WorkloadGVK{APIVersion: "apps/v1", Kind: "Deployment"}
	if e := s.Validate(w); e != nil {
		t.Fatal(e)
	}
	if e := s.ValidateTargets([]ClusterTopology{{Name: "a"}, {Name: "b"}}); e != nil {
		t.Fatal(e)
	}
	encoded, e := json.Marshal(s)
	if e != nil {
		t.Fatal(e)
	}
	var round RolloutStrategy
	if e = json.Unmarshal(encoded, &round); e != nil {
		t.Fatal(e)
	}
	again, _ := json.Marshal(round)
	if string(encoded) != string(again) {
		t.Fatal("supported config lost in round-trip")
	}
	for _, raw := range []string{
		`{"provider":"Kumquat","type":"ABTest"}`,
		`{"provider":"Kruise","type":"Canary","canary":{"steps":[{"replicas":0}]}}`,
		`{"provider":"Kruise","type":"Canary","canary":{"steps":[{"replicas":"101%"}]}}`,
		`{"provider":"Kruise","type":"Canary","canary":{"steps":[{"replicas":"50%"},{"replicas":"20%"}]}}`,
		`{"provider":"Kruise","type":"Canary","canary":{"steps":[{"replicas":1,"pause":{"manual":false}}]}}`,
		`{"provider":"Kruise","type":"Canary","canary":{"steps":[{"replicas":1,"pause":{}}]}}`,
		`{"provider":"Kruise","type":"Canary","canary":{"steps":[{"replicas":1,"pause":{"manual":true,"durationSeconds":0}}]}}`,
		`{"provider":"Kruise","type":"BlueGreen","blueGreen":{"activeService":"active","promotionPolicy":"Automatic","scaleDownDelaySeconds":0}}`,
		`{"provider":"Kumquat","type":"BlueGreen","blueGreen":{"activeService":"active","promotionPolicy":"Manual","previewService":"active"}}`,
		`{"provider":"Kruise","type":"Canary","canary":{"steps":[{"replicas":1}]},"clusterOrder":{"mode":"Parallel","clusters":["a"]}}`,
	} {
		var invalid RolloutStrategy
		e := json.Unmarshal([]byte(raw), &invalid)
		if e == nil {
			e = invalid.Validate(w)
		}
		if e == nil {
			t.Fatalf("accepted invalid %s", raw)
		}
	}
	// Mixed adjacent units are not arbitrarily compared against non-adjacent steps.
	s.Canary.Steps = []CanaryStep{{Replicas: intstr.FromString("50%")}, {Replicas: intstr.FromInt(2)}, {Replicas: intstr.FromString("20%")}}
	if e = s.Validate(w); e != nil {
		t.Fatal(e)
	}
	s.Provider = RolloutProviderKumquat
	s.ProviderConfig = nil
	if e = s.Validate(WorkloadGVK{APIVersion: "apps/v1", Kind: "StatefulSet"}); e == nil {
		t.Fatal("native StatefulSet accepted")
	}
	s.ClusterOrder.Clusters = []string{"a", "unknown"}
	if e = s.ValidateTargets([]ClusterTopology{{Name: "a"}, {Name: "b"}}); e == nil {
		t.Fatal("unknown target accepted")
	}
}

func TestGeneratedRolloutCRDIsInstallable(t *testing.T) {
	raw, err := os.ReadFile("../../../../config/crd/bases/apps.kumquat.io_applications.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var external extv1.CustomResourceDefinition
	if err = yaml.Unmarshal(raw, &external); err != nil {
		t.Fatal(err)
	}
	var internal extapi.CustomResourceDefinition
	if err = extv1.Convert_v1_CustomResourceDefinition_To_apiextensions_CustomResourceDefinition(&external, &internal, nil); err != nil {
		t.Fatal(err)
	}
	internal.Status.StoredVersions = []string{external.Spec.Versions[0].Name}
	if errs := crdvalidation.ValidateCustomResourceDefinition(context.Background(), &internal); len(errs) > 0 {
		t.Fatal(errs.ToAggregate())
	}
	schema := external.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties["spec"].Properties["rolloutStrategy"]
	for _, removed := range []string{"abTest", "rollback", "paused"} {
		if _, ok := schema.Properties[removed]; ok {
			t.Fatalf("legacy field %s remains", removed)
		}
	}
	if len(schema.Properties["provider"].Enum) != 2 {
		t.Fatal("provider enum missing")
	}
	if _, ok := schema.Properties["canary"].Properties["steps"].Items.Schema.Properties["weight"]; ok {
		t.Fatal("weight remains")
	}
}

func TestRolloutPatchPreservesExplicitNull(t *testing.T) {
	var patch RolloutPatch
	if err := json.Unmarshal([]byte(`{"op":"add","path":"/spec/strategy/canary/patchPodTemplateMetadata","value":null}`), &patch); err != nil {
		t.Fatal(err)
	}
	if patch.Value == nil || string(patch.Value.Raw) != "null" {
		t.Fatal("explicit RFC6902 null was lost")
	}
	encoded, err := json.Marshal(patch)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"value":null`) {
		t.Fatalf("null omitted: %s", encoded)
	}
}

func TestRolloutCRDAdmissionInstances(t *testing.T) {
	raw, err := os.ReadFile("../../../../config/crd/bases/apps.kumquat.io_applications.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var external extv1.CustomResourceDefinition
	if err = yaml.Unmarshal(raw, &external); err != nil {
		t.Fatal(err)
	}
	var internal extapi.CustomResourceDefinition
	if err = extv1.Convert_v1_CustomResourceDefinition_To_apiextensions_CustomResourceDefinition(&external, &internal, nil); err != nil {
		t.Fatal(err)
	}
	schema := &extapi.JSONSchemaProps{}
	if err = extv1.Convert_v1_JSONSchemaProps_To_apiextensions_JSONSchemaProps(external.Spec.Versions[0].Schema.OpenAPIV3Schema, schema, nil); err != nil {
		t.Fatal(err)
	}
	validator, _, err := admission.NewSchemaValidator(schema)
	if err != nil {
		t.Fatal(err)
	}
	st, err := structural.NewStructural(schema)
	if err != nil {
		t.Fatal(err)
	}
	cv := celvalidation.NewValidator(st, true, 10000000)
	for _, tc := range []struct {
		name, step string
		valid      bool
	}{
		{"integer", `{"replicas":1}`, true}, {"percent", `{"replicas":"100%"}`, true}, {"manual", `{"replicas":"1%","pause":{"manual":true}}`, true}, {"duration", `{"replicas":2,"pause":{"durationSeconds":0}}`, true},
		{"zero", `{"replicas":0}`, false}, {"negative", `{"replicas":-1}`, false}, {"fraction", `{"replicas":1.5}`, false}, {"zero-percent", `{"replicas":"0%"}`, false}, {"over-percent", `{"replicas":"101%"}`, false}, {"empty-pause", `{"replicas":1,"pause":{}}`, false}, {"false-manual", `{"replicas":1,"pause":{"manual":false}}`, false}, {"both", `{"replicas":1,"pause":{"manual":true,"durationSeconds":0}}`, false}, {"negative-duration", `{"replicas":1,"pause":{"durationSeconds":-1}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var obj interface{}
			err := json.Unmarshal([]byte(`{"apiVersion":"apps.kumquat.io/v1alpha1","kind":"Application","metadata":{"name":"demo"},"spec":{"workload":{"apiVersion":"apps/v1","kind":"Deployment"},"template":{},"rolloutStrategy":{"provider":"Kumquat","type":"Canary","canary":{"steps":[`+tc.step+`]}}}}`), &obj)
			if err != nil {
				t.Fatal(err)
			}
			errs := admission.ValidateCustomResource(field.NewPath(""), obj, validator)
			ce, _ := cv.Validate(context.Background(), field.NewPath(""), st, obj, nil, 10000000)
			errs = append(errs, ce...)
			if (len(errs) == 0) != tc.valid {
				t.Fatalf("valid=%v errors=%v", tc.valid, errs)
			}
		})
	}
}
