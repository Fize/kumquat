package v1alpha1

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestNativeBlueGreenRoundTripAndDeepCopy(t *testing.T) {
	data := []byte(`{"steps":[{"replicas":"100%","traffic":"0%","pause":{"duration":0},"matches":[{"headers":[{"name":"X-Preview","type":"Exact","value":"yes"}]}],"requestHeaderModifier":{"set":[{"name":"X-Release","value":"green"}]}}],"trafficRoutings":[{"service":"active","gracePeriodSeconds":3,"gateway":{"httpRouteName":"release-route"},"customNetworkRefs":[{"apiVersion":"networking.istio.io/v1alpha3","kind":"VirtualService","name":"release-vs"}]}],"failureThreshold":"10%","disableGenerateCanaryService":true,"trafficRoutingRef":"shared-routing"}`)
	var strategy BlueGreenStrategy
	if err := json.Unmarshal(data, &strategy); err != nil {
		t.Fatal(err)
	}
	copied := strategy.DeepCopy()
	strategy.Steps[0].Replicas.StrVal = "50%"
	strategy.Steps[0].Matches[0].Raw[0] = 'x'
	*strategy.Steps[0].Pause.Duration = 10
	*strategy.TrafficRoutings[0].Gateway.HTTPRouteName = "changed"
	encoded, err := json.Marshal(copied)
	if err != nil {
		t.Fatal(err)
	}
	var before, after interface{}
	_ = json.Unmarshal(data, &before)
	_ = json.Unmarshal(encoded, &after)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("native fields changed or copied aliases source: %s", encoded)
	}
	rollout := &RolloutStrategy{Type: RolloutTypeBlueGreen, BlueGreen: copied}
	if err := rollout.Validate(WorkloadGVK{APIVersion: "apps.kruise.io/v1alpha1", Kind: "CloneSet"}); err != nil {
		t.Fatal(err)
	}
}

func TestNativeBlueGreenAdjacentComparableOrdering(t *testing.T) {
	for _, tc := range []struct {
		name  string
		steps string
		valid bool
	}{
		{"descending percentages", `[{"replicas":"80%"},{"replicas":"20%"}]`, false},
		{"descending absolute", `[{"replicas":8},{"replicas":2}]`, false},
		{"ascending percentages", `[{"replicas":"20%"},{"replicas":"80%"}]`, true},
		{"ascending absolute", `[{"replicas":2},{"replicas":8}]`, true},
		{"equal", `[{"replicas":"80%"},{"replicas":"80%"}]`, true},
		{"mixed percentage boundary", `[{"replicas":"80%"},{"replicas":8},{"replicas":"20%"}]`, true},
		{"mixed absolute boundary", `[{"replicas":8},{"replicas":"80%"},{"replicas":2}]`, true},
		{"duplicate later descending", `[{"replicas":"80%"},{"replicas":8},{"replicas":"20%"},{"replicas":"80%"},{"replicas":"20%"}]`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var native BlueGreenStrategy
			if err := json.Unmarshal([]byte(`{"steps":`+tc.steps+`}`), &native); err != nil {
				t.Fatal(err)
			}
			err := (&RolloutStrategy{Type: RolloutTypeBlueGreen, BlueGreen: &native}).Validate(WorkloadGVK{APIVersion: "apps/v1", Kind: "Deployment"})
			if (err == nil) != tc.valid {
				t.Fatalf("validation=%v, valid=%v", err, tc.valid)
			}
		})
	}
}
