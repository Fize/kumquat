package v1alpha1

import (
	"bytes"
	"encoding/json"
	"fmt"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	"strings"
)

// RolloutType defines the type of rollout strategy
type RolloutType string

const (
	// RolloutTypeCanary represents a canary deployment strategy
	RolloutTypeCanary RolloutType = "Canary"
	// RolloutTypeBlueGreen represents a blue-green deployment strategy
	RolloutTypeBlueGreen RolloutType = "BlueGreen"
	// RolloutTypeABTest represents an A/B testing deployment strategy
	RolloutTypeABTest RolloutType = "ABTest"
)

// ClusterOrderType defines how clusters are ordered for rollout
type ClusterOrderType string

const (
	// ClusterOrderSequential means clusters are updated one after another
	ClusterOrderSequential ClusterOrderType = "Sequential"
	// ClusterOrderParallel means all clusters are updated simultaneously
	ClusterOrderParallel ClusterOrderType = "Parallel"
)

// RolloutStrategy defines the rollout strategy for an application
type RolloutStrategy struct {
	// Type specifies the rollout type (Canary, BlueGreen, ABTest)
	Type RolloutType `json:"type"`

	// Canary defines the canary deployment configuration
	// +optional
	Canary *CanaryStrategy `json:"canary,omitempty"`

	// BlueGreen defines the blue-green deployment configuration
	// +optional
	BlueGreen *BlueGreenStrategy `json:"blueGreen,omitempty"`

	// ABTest defines the A/B testing configuration
	// +optional
	ABTest *ABTestStrategy `json:"abTest,omitempty"`

	// ClusterOrder defines how clusters are ordered during rollout
	// +optional
	ClusterOrder *ClusterOrder `json:"clusterOrder,omitempty"`

	// Paused indicates if the rollout is paused
	// +optional
	Paused bool `json:"paused,omitempty"`

	// Rollback indicates if we should rollback to the previous version
	// +optional
	Rollback bool `json:"rollback,omitempty"`
}

// CanaryStrategy defines the configuration for canary deployment
type CanaryStrategy struct {
	// Steps define the sequence of steps for the canary deployment
	// Each step specifies the percentage of pods to update
	Steps []CanaryStep `json:"steps"`

	// TrafficRouting specifies how to route traffic to canary pods
	// +optional
	TrafficRouting *TrafficRouting `json:"trafficRouting,omitempty"`

	// GlobalReplicaDistribution controls how canary pods are distributed across clusters
	// When enabled, the platform calculates pod counts per cluster instead of applying
	// the same percentage to all clusters
	// +optional
	GlobalReplicaDistribution *GlobalReplicaDistribution `json:"globalReplicaDistribution,omitempty"`
}

// GlobalReplicaDistribution defines how canary pods are distributed globally across clusters
type GlobalReplicaDistribution struct {
	// Mode specifies the distribution mode
	// - Equal: Distribute pods equally across all clusters
	// - Weighted: Distribute pods based on cluster weights
	// - Sequential: Update one cluster at a time (requires ClusterOrder)
	// +kubebuilder:validation:Enum=Equal;Weighted;Sequential
	Mode DistributionMode `json:"mode"`

	// ClusterWeights specifies the weight for each cluster when mode is Weighted
	// The weight determines what percentage of canary pods go to each cluster
	// +optional
	ClusterWeights []ClusterReplicaWeight `json:"clusterWeights,omitempty"`

	// MaxUnavailable is the maximum number of pods that can be unavailable during the update
	// This is a global constraint across all clusters
	// +optional
	MaxUnavailable *int32 `json:"maxUnavailable,omitempty"`
}

// DistributionMode defines how pods are distributed across clusters
type DistributionMode string

const (
	// DistributionModeEqual distributes pods equally across all clusters
	DistributionModeEqual DistributionMode = "Equal"
	// DistributionModeWeighted distributes pods based on cluster weights
	DistributionModeWeighted DistributionMode = "Weighted"
	// DistributionModeSequential updates one cluster at a time
	DistributionModeSequential DistributionMode = "Sequential"
)

// ClusterReplicaWeight defines the weight for a cluster in replica distribution
type ClusterReplicaWeight struct {
	// ClusterName is the name of the cluster
	ClusterName string `json:"clusterName"`

	// Weight is the relative weight for this cluster (e.g., 30 means 30%)
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=100
	Weight int32 `json:"weight"`
}

// CanaryStep defines a single step in the canary deployment
type CanaryStep struct {
	// Weight is the percentage of traffic to route to canary pods
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=100
	Weight int32 `json:"weight"`

	// Pause specifies how long to pause at this step
	// +optional
	Pause *RolloutPause `json:"pause,omitempty"`
}

// BlueGreenStrategy follows Kruise Rollouts v1beta1 BlueGreenStrategy.
// +kubebuilder:validation:XValidation:rule="!has(self.activeService) && !has(self.previewService) && !has(self.autoPromotionEnabled) && !has(self.scaleDownDelaySeconds)",message="Legacy BlueGreen fields are unsupported; use native Kruise steps and trafficRoutings"
// +kubebuilder:validation:XValidation:rule="has(self.steps) && size(self.steps) > 0",message="BlueGreen requires at least one native Kruise step"
type BlueGreenStrategy struct {
	Steps []BlueGreenStep `json:"steps"`
	// +optional
	TrafficRoutings []BlueGreenTrafficRouting `json:"trafficRoutings,omitempty"`
	// +optional
	TrafficRoutingRef string `json:"trafficRoutingRef,omitempty"`
	// +optional
	FailureThreshold *intstr.IntOrString `json:"failureThreshold,omitempty"`
	// +optional
	DisableGenerateCanaryService bool `json:"disableGenerateCanaryService,omitempty"`
	// Legacy fields remain declared only to reject them before CRD pruning.
	// +optional
	ActiveService string `json:"activeService,omitempty"`
	// +optional
	PreviewService string `json:"previewService,omitempty"`
	// +optional
	AutoPromotionEnabled bool `json:"autoPromotionEnabled,omitempty"`
	// +optional
	ScaleDownDelaySeconds int32 `json:"scaleDownDelaySeconds,omitempty"`
}

type BlueGreenStep struct {
	// +optional
	Replicas *intstr.IntOrString `json:"replicas,omitempty"`
	// +optional
	Traffic *string `json:"traffic,omitempty"`
	// +optional
	Pause *RolloutPause `json:"pause,omitempty"`
	// +optional
	// +kubebuilder:validation:Schemaless
	// +kubebuilder:pruning:PreserveUnknownFields
	Matches []runtime.RawExtension `json:"matches,omitempty"`
	// +optional
	// +kubebuilder:validation:Schemaless
	// +kubebuilder:pruning:PreserveUnknownFields
	RequestHeaderModifier *runtime.RawExtension `json:"requestHeaderModifier,omitempty"`
}

type BlueGreenTrafficRouting struct {
	Service string `json:"service"`
	// +optional
	GracePeriodSeconds *int32 `json:"gracePeriodSeconds,omitempty"`
	// +optional
	Ingress *BlueGreenIngress `json:"ingress,omitempty"`
	// +optional
	Gateway *BlueGreenGateway `json:"gateway,omitempty"`
	// +optional
	CustomNetworkRefs []BlueGreenObjectRef `json:"customNetworkRefs,omitempty"`
}

type BlueGreenIngress struct {
	Name      string `json:"name"`
	ClassType string `json:"classType,omitempty"`
}
type BlueGreenGateway struct {
	HTTPRouteName *string `json:"httpRouteName,omitempty"`
}
type BlueGreenObjectRef struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Name       string `json:"name"`
}

func (b *BlueGreenStrategy) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	for _, legacy := range []string{"activeService", "previewService", "autoPromotionEnabled", "scaleDownDelaySeconds"} {
		for provided := range fields {
			if strings.EqualFold(provided, legacy) {
				return fmt.Errorf("blueGreen.%s is unsupported; use Kruise v1beta1 steps and trafficRoutings", provided)
			}
		}
	}
	type native BlueGreenStrategy
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return decoder.Decode((*native)(b))
}

func (s *RolloutStrategy) Validate(workload WorkloadGVK) error {
	if s == nil || s.Type != RolloutTypeBlueGreen {
		return nil
	}
	b := s.BlueGreen
	if b == nil {
		return fmt.Errorf("BlueGreen requires blueGreen configuration")
	}
	if b.ActiveService != "" || b.PreviewService != "" || b.AutoPromotionEnabled || b.ScaleDownDelaySeconds != 0 {
		return fmt.Errorf("legacy BlueGreen fields are unsupported; use Kruise v1beta1 steps and trafficRoutings")
	}
	if !(workload.Kind == "Deployment" && workload.APIVersion == "apps/v1") && !(workload.Kind == "CloneSet" && workload.APIVersion == "apps.kruise.io/v1alpha1") {
		return fmt.Errorf("Kruise BlueGreen supports only apps/v1 Deployment or apps.kruise.io/v1alpha1 CloneSet")
	}
	if len(b.Steps) == 0 {
		return fmt.Errorf("BlueGreen requires at least one native Kruise step")
	}
	for i, step := range b.Steps {
		if step.Replicas == nil {
			return fmt.Errorf("blueGreen.steps[%d].replicas is required", i)
		}
		replicas, err := intstr.GetScaledValueFromIntOrPercent(step.Replicas, 100, true)
		if err != nil || replicas <= 0 || (step.Replicas.Type == intstr.String && replicas > 100) {
			return fmt.Errorf("blueGreen.steps[%d].replicas must be positive or a percentage up to 100%%", i)
		}
		if step.Traffic != nil {
			traffic := intstr.FromString(*step.Traffic)
			percentage, err := intstr.GetScaledValueFromIntOrPercent(&traffic, 100, true)
			if err != nil || percentage < 0 || percentage > 100 {
				return fmt.Errorf("blueGreen.steps[%d].traffic must be a percentage from 0%% to 100%%", i)
			}
		}
	}
	for i := 1; i < len(b.Steps); i++ {
		previous, current := b.Steps[i-1].Replicas, b.Steps[i].Replicas
		if previous.Type != current.Type {
			continue
		}
		before, _ := intstr.GetScaledValueFromIntOrPercent(previous, 100, true)
		after, _ := intstr.GetScaledValueFromIntOrPercent(current, 100, true)
		if after < before {
			return fmt.Errorf("blueGreen.steps[%d].replicas must not decrease from the preceding comparable step", i)
		}
	}
	if len(b.TrafficRoutings) > 1 {
		return fmt.Errorf("Kruise supports at most one BlueGreen trafficRouting")
	}
	for _, routing := range b.TrafficRoutings {
		if routing.Service == "" || (routing.Ingress == nil && routing.Gateway == nil && len(routing.CustomNetworkRefs) == 0) {
			return fmt.Errorf("blueGreen.trafficRoutings requires service and ingress, gateway or customNetworkRefs")
		}
		if routing.GracePeriodSeconds != nil && *routing.GracePeriodSeconds < 0 {
			return fmt.Errorf("blueGreen gracePeriodSeconds cannot be negative")
		}
		if routing.Ingress != nil && routing.Ingress.Name == "" {
			return fmt.Errorf("blueGreen ingress name is required")
		}
		if routing.Gateway != nil && (routing.Gateway.HTTPRouteName == nil || *routing.Gateway.HTTPRouteName == "") {
			return fmt.Errorf("blueGreen gateway httpRouteName is required")
		}
	}
	return nil
}

// ABTestStrategy defines the configuration for A/B testing
type ABTestStrategy struct {
	// BaselineCluster specifies the cluster that serves the baseline version
	BaselineCluster string `json:"baselineCluster"`

	// CandidateClusters specifies the clusters that serve the candidate version
	CandidateClusters []string `json:"candidateClusters"`

	// TrafficSplit specifies the percentage of traffic to route to candidate clusters
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=100
	TrafficSplit int32 `json:"trafficSplit"`
}

// ClusterOrder defines the order of cluster updates during rollout
type ClusterOrder struct {
	// Type specifies the ordering type (Sequential or Parallel)
	Type ClusterOrderType `json:"type"`

	// Clusters specifies the explicit order of clusters for sequential rollout
	// Only used when Type is Sequential
	// +optional
	Clusters []string `json:"clusters,omitempty"`
}

// TrafficRouting defines how traffic is routed to different versions
type TrafficRouting struct {
	// Istio specifies Istio traffic routing configuration
	// +optional
	Istio *IstioTrafficRouting `json:"istio,omitempty"`

	// Nginx specifies NGINX Ingress traffic routing configuration
	// +optional
	Nginx *NginxTrafficRouting `json:"nginx,omitempty"`
}

// IstioTrafficRouting defines Istio traffic routing configuration
type IstioTrafficRouting struct {
	// VirtualService specifies the VirtualService name
	VirtualService string `json:"virtualService"`

	// DestinationRule specifies the DestinationRule name
	// +optional
	DestinationRule string `json:"destinationRule,omitempty"`
}

// NginxTrafficRouting defines NGINX Ingress traffic routing configuration
type NginxTrafficRouting struct {
	// AnnotationPrefix specifies the NGINX annotation prefix
	// +optional
	AnnotationPrefix string `json:"annotationPrefix,omitempty"`

	// Ingress specifies the Ingress resource name
	Ingress string `json:"ingress"`
}

// RolloutPause defines how to pause a rollout
type RolloutPause struct {
	// Duration specifies the duration of the pause in seconds
	// +optional
	Duration *int32 `json:"duration,omitempty"`
}

// RolloutStatusPhase defines the phase of a rollout
type RolloutStatusPhase string

const (
	// RolloutPhaseInitial indicates the rollout is in initial state
	RolloutPhaseInitial RolloutStatusPhase = "Initial"
	// RolloutPhaseProgressing indicates the rollout is in progress
	RolloutPhaseProgressing RolloutStatusPhase = "Progressing"
	// RolloutPhasePaused indicates the rollout is paused
	RolloutPhasePaused RolloutStatusPhase = "Paused"
	// RolloutPhaseSucceeded indicates the rollout has succeeded
	RolloutPhaseSucceeded RolloutStatusPhase = "Succeeded"
	// RolloutPhaseFailed indicates the rollout has failed
	RolloutPhaseFailed RolloutStatusPhase = "Failed"
)

// RolloutStatus describes the status of a rollout in a cluster
type RolloutStatus struct {
	// Phase is the current phase of the rollout
	Phase RolloutStatusPhase `json:"phase"`

	// CurrentStep is the current step index (0-indexed)
	// +optional
	CurrentStep int32 `json:"currentStep,omitempty"`

	// CurrentStepWeight is the weight percentage of the current step
	// +optional
	CurrentStepWeight int32 `json:"currentStepWeight,omitempty"`

	// StableReplicas is the number of stable replicas
	// +optional
	StableReplicas int32 `json:"stableReplicas,omitempty"`

	// CanaryReplicas is the number of canary replicas
	// +optional
	CanaryReplicas int32 `json:"canaryReplicas,omitempty"`

	// UpdatedReplicas is the number of updated replicas
	// +optional
	UpdatedReplicas int32 `json:"updatedReplicas,omitempty"`

	// ReadyReplicas is the number of ready replicas
	// +optional
	ReadyReplicas int32 `json:"readyReplicas,omitempty"`

	// Message provides details about the current state
	// +optional
	Message string `json:"message,omitempty"`

	// LastUpdateTime is the last time the status was updated
	// +optional
	LastUpdateTime metav1.Time `json:"lastUpdateTime,omitempty"`
}
