package v1alpha1

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	validation "k8s.io/apimachinery/pkg/util/validation"
	"strconv"
	"strings"
)

type RolloutProvider string

const (
	RolloutProviderKumquat RolloutProvider = "Kumquat"
	RolloutProviderKruise  RolloutProvider = "Kruise"
)

type RolloutType string

const (
	RolloutTypeCanary    RolloutType = "Canary"
	RolloutTypeBlueGreen RolloutType = "BlueGreen"
)

type ClusterOrderType string

const (
	ClusterOrderSequential ClusterOrderType = "Sequential"
	ClusterOrderParallel   ClusterOrderType = "Parallel"
)

type PromotionPolicy string

const (
	PromotionAutomatic PromotionPolicy = "Automatic"
	PromotionManual    PromotionPolicy = "Manual"
)

// RolloutStrategy is the provider-neutral rollout plan.
// +kubebuilder:validation:XValidation:rule="self.type == 'Canary' ? has(self.canary) && !has(self.blueGreen) : has(self.blueGreen) && !has(self.canary)",message="Exactly the selected strategy must be provided"
// +kubebuilder:validation:XValidation:rule="!has(self.providerConfig) || (self.provider == 'Kruise' && has(self.providerConfig.kruise))",message="providerConfig must match Kruise"
// +kubebuilder:validation:XValidation:rule="self.provider != 'Kruise' || !has(self.blueGreen) || (!has(self.blueGreen.previewService) && !has(self.blueGreen.scaleDownDelaySeconds))",message="kruise cannot map previewService or scaleDownDelaySeconds"
type RolloutStrategy struct {
	// +kubebuilder:validation:Enum=Kumquat;Kruise
	Provider RolloutProvider `json:"provider"`
	// +kubebuilder:validation:Enum=Canary;BlueGreen
	Type RolloutType `json:"type"`
	// +optional
	Canary *CanaryStrategy `json:"canary,omitempty"`
	// +optional
	BlueGreen *BlueGreenStrategy `json:"blueGreen,omitempty"`
	// +optional
	ClusterOrder *ClusterOrder `json:"clusterOrder,omitempty"`
	// +optional
	Control *RolloutControl `json:"control,omitempty"`
	// +optional
	ProviderConfig *RolloutProviderConfig `json:"providerConfig,omitempty"`
}
type CanaryStrategy struct {
	// +kubebuilder:validation:MinItems=1
	Steps []CanaryStep `json:"steps"`
}
type CanaryStep struct {
	// +kubebuilder:validation:XIntOrString
	// +kubebuilder:validation:Pattern=`^([1-9][0-9]?|100)%$`
	Replicas intstr.IntOrString `json:"replicas"`
	// +optional
	Pause *RolloutPause `json:"pause,omitempty"`
}

type RolloutPause struct {
	// +optional
	// +kubebuilder:validation:Enum=true
	Manual *bool `json:"manual,omitempty"`
	// +optional
	// +kubebuilder:validation:Minimum=0
	DurationSeconds *int32 `json:"durationSeconds,omitempty"`
}
type BlueGreenStrategy struct {
	// +kubebuilder:validation:MinLength=1
	ActiveService string `json:"activeService"`
	// +optional
	PreviewService string `json:"previewService,omitempty"`
	// +kubebuilder:validation:Enum=Automatic;Manual
	PromotionPolicy PromotionPolicy `json:"promotionPolicy"`
	// +optional
	// +kubebuilder:validation:Minimum=0
	ScaleDownDelaySeconds *int32 `json:"scaleDownDelaySeconds,omitempty"`
}

// +kubebuilder:validation:XValidation:rule="self.mode == 'Sequential' ? has(self.clusters) && size(self.clusters) > 0 : !has(self.clusters) || size(self.clusters) == 0",message="Sequential requires clusters; Parallel forbids an order"
type ClusterOrder struct {
	// +kubebuilder:validation:Enum=Sequential;Parallel
	Mode ClusterOrderType `json:"mode"`
	// +optional
	Clusters []string `json:"clusters,omitempty"`
}
type RolloutControl struct {
	// +optional
	Paused bool `json:"paused,omitempty"`
	// +optional
	// +kubebuilder:validation:Minimum=1
	ApprovedStep *int32 `json:"approvedStep,omitempty"`
}
type RolloutProviderConfig struct {
	// +optional
	Kruise *KruiseProviderConfig `json:"kruise,omitempty"`
}
type KruiseProviderConfig struct {
	// +optional
	Patches []RolloutPatch `json:"patches,omitempty"`
}
type RolloutPatch struct {
	// +kubebuilder:validation:Enum=add;remove;replace;test
	Op   string `json:"op"`
	Path string `json:"path"`
	// +optional
	// +nullable
	// +kubebuilder:validation:Schemaless
	// +kubebuilder:pruning:PreserveUnknownFields
	Value *apiextensionsv1.JSON `json:"value,omitempty"`
}

// UnmarshalJSON preserves an explicit RFC6902 null value and rejects unknown members.
func (p *RolloutPatch) UnmarshalJSON(data []byte) error {
	var raw struct {
		Op    string          `json:"op"`
		Path  string          `json:"path"`
		Value json.RawMessage `json:"value"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&raw); err != nil {
		return err
	}
	p.Op = raw.Op
	p.Path = raw.Path
	p.Value = nil
	if raw.Value != nil {
		p.Value = &apiextensionsv1.JSON{Raw: append([]byte(nil), raw.Value...)}
	}
	return nil
}

// UnmarshalJSON rejects unknown platform fields instead of silently losing intent.
func (s *RolloutStrategy) UnmarshalJSON(data []byte) error {
	type plain RolloutStrategy
	var out plain
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&out); err != nil {
		return err
	}
	if err := d.Decode(new(interface{})); err != io.EOF {
		return fmt.Errorf("rolloutStrategy must contain exactly one JSON object")
	}
	*s = RolloutStrategy(out)
	return nil
}
func ReplicaValue(r intstr.IntOrString) (int32, error) {
	if r.Type == intstr.Int {
		if r.IntVal > 0 {
			return r.IntVal, nil
		}
		return 0, fmt.Errorf("replicas must be positive")
	}
	if r.Type != intstr.String || !strings.HasSuffix(r.StrVal, "%") {
		return 0, fmt.Errorf("replicas must be an integer or 1%%-100%%")
	}
	n, e := strconv.Atoi(strings.TrimSuffix(r.StrVal, "%"))
	if e != nil || n < 1 || n > 100 || strconv.Itoa(n)+"%" != r.StrVal {
		return 0, fmt.Errorf("replicas percentage must be 1%%-100%%")
	}
	return int32(n), nil
}
func (s *RolloutStrategy) Validate(w WorkloadGVK) error {
	if s == nil {
		return nil
	}
	if s.Provider != RolloutProviderKumquat && s.Provider != RolloutProviderKruise {
		return fmt.Errorf("provider must be Kumquat or Kruise")
	}
	deployment := w.APIVersion == "apps/v1" && w.Kind == "Deployment"
	clone := w.APIVersion == "apps.kruise.io/v1alpha1" && w.Kind == "CloneSet"
	stateful := (w.APIVersion == "apps/v1" || w.APIVersion == "apps.kruise.io/v1beta1") && w.Kind == "StatefulSet"
	if s.Provider == RolloutProviderKumquat && (!deployment || s.ProviderConfig != nil) {
		return fmt.Errorf("kumquat supports only apps/v1 Deployment and no providerConfig")
	}
	if s.Provider == RolloutProviderKruise && (!deployment && !clone && !(stateful && s.Type == RolloutTypeCanary)) {
		return fmt.Errorf("kruise does not support %s %s for %s", w.APIVersion, w.Kind, s.Type)
	}
	if s.Control != nil && s.Control.ApprovedStep != nil && *s.Control.ApprovedStep < 1 {
		return fmt.Errorf("approvedStep must be 1-based")
	}
	if s.ClusterOrder != nil {
		o := s.ClusterOrder
		if o.Mode != ClusterOrderSequential && o.Mode != ClusterOrderParallel {
			return fmt.Errorf("clusterOrder.mode must be Sequential or Parallel")
		}
		if o.Mode == ClusterOrderParallel && len(o.Clusters) > 0 {
			return fmt.Errorf("parallel cannot specify clusters")
		}
		if o.Mode == ClusterOrderSequential && len(o.Clusters) == 0 {
			return fmt.Errorf("sequential requires explicit clusters")
		}
		seen := map[string]bool{}
		for _, c := range o.Clusters {
			if c == "" || seen[c] {
				return fmt.Errorf("clusterOrder has empty or duplicate cluster %q", c)
			}
			seen[c] = true
		}
	}
	switch s.Type {
	case RolloutTypeCanary:
		if s.Canary == nil || s.BlueGreen != nil || len(s.Canary.Steps) == 0 {
			return fmt.Errorf("canary requires only canary.steps")
		}
		for i, step := range s.Canary.Steps {
			n, e := ReplicaValue(step.Replicas)
			if e != nil {
				return fmt.Errorf("step %d: %w", i+1, e)
			}
			if i > 0 && step.Replicas.Type == s.Canary.Steps[i-1].Replicas.Type {
				prev, _ := ReplicaValue(s.Canary.Steps[i-1].Replicas)
				if n < prev {
					return fmt.Errorf("comparable adjacent replica steps must not decrease")
				}
			}
			if p := step.Pause; p != nil {
				if (p.Manual != nil) == (p.DurationSeconds != nil) || (p.Manual != nil && !*p.Manual) || (p.DurationSeconds != nil && *p.DurationSeconds < 0) {
					return fmt.Errorf("pause requires exactly manual:true or non-negative durationSeconds")
				}
			}
		}
	case RolloutTypeBlueGreen:
		b := s.BlueGreen
		if b == nil || s.Canary != nil {
			return fmt.Errorf("blueGreen requires only blueGreen")
		}
		if len(b.ActiveService) == 0 || len(validation.IsDNS1035Label(b.ActiveService)) > 0 || (b.PreviewService != "" && (len(validation.IsDNS1035Label(b.PreviewService)) > 0 || b.PreviewService == b.ActiveService)) {
			return fmt.Errorf("blueGreen requires valid, distinct service names")
		}
		if b.PromotionPolicy != PromotionAutomatic && b.PromotionPolicy != PromotionManual {
			return fmt.Errorf("promotionPolicy must be Automatic or Manual")
		}
		if b.ScaleDownDelaySeconds != nil && *b.ScaleDownDelaySeconds < 0 {
			return fmt.Errorf("scaleDownDelaySeconds must be non-negative")
		}
		if s.Provider == RolloutProviderKruise && (b.PreviewService != "" || b.ScaleDownDelaySeconds != nil) {
			return fmt.Errorf("kruise cannot map previewService or scaleDownDelaySeconds; omit them or use Kumquat")
		}
	default:
		return fmt.Errorf("type must be Canary or BlueGreen")
	}
	if p := s.ProviderConfig; p != nil {
		if s.Provider != RolloutProviderKruise || p.Kruise == nil {
			return fmt.Errorf("providerConfig requires matching kruise configuration")
		}
		branch := "canary"
		if s.Type == RolloutTypeBlueGreen {
			branch = "blueGreen"
		}
		prefix := "/spec/strategy/" + branch + "/"
		for _, patch := range p.Kruise.Patches {
			if !strings.HasPrefix(patch.Path, prefix) {
				return fmt.Errorf("patch path must be under %s", prefix)
			}
			part := strings.Split(strings.TrimPrefix(patch.Path, prefix), "/")[0]
			if part == "" || part == "steps" || part == "paused" {
				return fmt.Errorf("patch may not change adapter-managed steps or paused")
			}
			switch patch.Op {
			case "add", "replace", "test":
				if patch.Value == nil || !json.Valid(patch.Value.Raw) {
					return fmt.Errorf("%s patch requires valid value", patch.Op)
				}
			case "remove":
				if patch.Value != nil {
					return fmt.Errorf("remove patch has no value")
				}
			default:
				return fmt.Errorf("unsupported patch operation %q", patch.Op)
			}
		}
	}
	return nil
}
func (s *RolloutStrategy) ValidateTargets(topology []ClusterTopology) error {
	if s == nil || s.ClusterOrder == nil || s.ClusterOrder.Mode != ClusterOrderSequential {
		return nil
	}
	seen := map[string]bool{}
	for _, t := range topology {
		if seen[t.Name] {
			return fmt.Errorf("duplicate Placement target %s", t.Name)
		}
		seen[t.Name] = true
	}
	if len(seen) != len(s.ClusterOrder.Clusters) {
		return fmt.Errorf("sequential clusters must contain every Placement target exactly once")
	}
	for _, c := range s.ClusterOrder.Clusters {
		if !seen[c] {
			return fmt.Errorf("unknown Sequential target %s", c)
		}
	}
	return nil
}

type RolloutStatusPhase string

const (
	RolloutPhasePending     RolloutStatusPhase = "Pending"
	RolloutPhaseInitial     RolloutStatusPhase = "Initial"
	RolloutPhaseProgressing RolloutStatusPhase = "Progressing"
	RolloutPhasePaused      RolloutStatusPhase = "Paused"
	RolloutPhaseSucceeded   RolloutStatusPhase = "Succeeded"
	RolloutPhaseFailed      RolloutStatusPhase = "Failed"
)

type RolloutStatus struct {
	Phase RolloutStatusPhase `json:"phase"`
	// +optional
	CurrentStep int32 `json:"currentStep,omitempty"`
	// +optional
	CandidateReplicas int32 `json:"candidateReplicas,omitempty"`
	// +optional
	StableReplicas int32 `json:"stableReplicas,omitempty"`
	// +optional
	UpdatedReplicas int32 `json:"updatedReplicas,omitempty"`
	// +optional
	ReadyReplicas int32 `json:"readyReplicas,omitempty"`
	// +optional
	Message string `json:"message,omitempty"`
	// +optional
	LastUpdateTime metav1.Time `json:"lastUpdateTime,omitempty"`
}
