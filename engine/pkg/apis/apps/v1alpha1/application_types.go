/*
Copyright 2025.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package v1alpha1

import (
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// SchedulingPhase defines the scheduling lifecycle phase of the application
type SchedulingPhase string

const (
	Pending      SchedulingPhase = "Pending"
	Scheduling   SchedulingPhase = "Scheduling"
	Scheduled    SchedulingPhase = "Scheduled"
	Descheduling SchedulingPhase = "Descheduling"
	Failed       SchedulingPhase = "Failed"
)

// HealthPhase defines the health phase of the application
type HealthPhase string

const (
	Healthy     HealthPhase = "Healthy"
	Progressing HealthPhase = "Progressing"
	Degraded    HealthPhase = "Degraded"
	// PartiallyFailed means the workload could not be applied to some of
	// the placed clusters.
	PartiallyFailed HealthPhase = "PartiallyFailed"
	Unknown         HealthPhase = "Unknown"
)

// ClusterPhase defines the phase of the application in a specific cluster
type ClusterPhase string

const (
	ClusterPhaseHealthy     ClusterPhase = "Healthy"
	ClusterPhaseProgressing ClusterPhase = "Progressing"
	ClusterPhaseDegraded    ClusterPhase = "Degraded"
	// ClusterPhaseFailed means the workload could not be applied to the
	// cluster; Message holds the error.
	ClusterPhaseFailed  ClusterPhase = "Failed"
	ClusterPhaseUnknown ClusterPhase = "Unknown"
)

// ClusterStatus describes the observed state of the application in a specific cluster
type ClusterStatus struct {
	// ClusterName is the name of the cluster
	ClusterName string `json:"clusterName"`
	// Phase is the current phase of the application in this cluster
	Phase ClusterPhase `json:"phase"`
	// Replicas is the desired number of replicas
	Replicas int32 `json:"replicas"`
	// ReadyReplicas is the number of ready replicas
	ReadyReplicas int32 `json:"readyReplicas"`
	// AvailableReplicas is the number of available replicas
	AvailableReplicas int32 `json:"availableReplicas"`
	// Message provides details about the current state
	// +optional
	Message string `json:"message,omitempty"`
	// Rollout contains the rollout status for this cluster
	// +optional
	Rollout *RolloutStatus `json:"rollout,omitempty"`
}

// JobAttributes defines configuration specific to Job and CronJob workloads
type JobAttributes struct {
	// Completions specifies the desired number of successfully finished pods
	// +optional
	Completions *int32 `json:"completions,omitempty"`

	// Parallelism specifies the maximum desired number of pods the job should run at any given time.
	// +optional
	Parallelism *int32 `json:"parallelism,omitempty"`

	// BackoffLimit specifies the number of retries before marking this job failed.
	// +optional
	BackoffLimit *int32 `json:"backoffLimit,omitempty"`

	// TTLSecondsAfterFinished limits the lifetime of a Job that has finished
	// +optional
	TTLSecondsAfterFinished *int32 `json:"ttlSecondsAfterFinished,omitempty"`

	// SuccessfulJobsHistoryLimit specifying how many completed jobs to keep.
	// +optional
	SuccessfulJobsHistoryLimit *int32 `json:"successfulJobsHistoryLimit,omitempty"`

	// FailedJobsHistoryLimit specifying how many failed jobs to keep.
	// +optional
	FailedJobsHistoryLimit *int32 `json:"failedJobsHistoryLimit,omitempty"`
}

// WorkloadGVK defines the GroupVersionKind of the workload
type WorkloadGVK struct {
	// APIVersion specifies the group and version of the workload to create
	APIVersion string `json:"apiVersion"`

	// Kind specifies the kind of the workload to create
	Kind string `json:"kind"`
}

// ApplicationSpec defines the desired state of Application
type ApplicationSpec struct {
	// Workload specifies the GVK of the workload to create
	Workload WorkloadGVK `json:"workload"`

	// Selector is a label query over pods that should match the replica count.
	// +optional
	Selector *metav1.LabelSelector `json:"selector,omitempty"`

	// Replicas is the desired number of replicas
	// +optional
	Replicas *int32 `json:"replicas,omitempty"`

	// Template describes the pods that will be created.
	// +optional
	// +kubebuilder:validation:XPreserveUnknownFields
	Template runtime.RawExtension `json:"template,omitempty"`

	// Schedule allows specifying a cron schedule. Only applicable for CronJob workload.
	// +optional
	Schedule string `json:"schedule,omitempty"`

	// Suspend allows suspending the execution of the workload.
	// +optional
	Suspend *bool `json:"suspend,omitempty"`

	// JobAttributes defines configuration specific to Job and CronJob workloads.
	// +optional
	JobAttributes *JobAttributes `json:"jobAttributes,omitempty"`

	// ClusterAffinity describes cluster affinity scheduling rules for the application.
	// +optional
	ClusterAffinity *v1.NodeAffinity `json:"clusterAffinity,omitempty"`

	// ClusterTolerations allows the application to schedule onto clusters with matching taints.
	// +optional
	ClusterTolerations []v1.Toleration `json:"clusterTolerations,omitempty"`

	// Overrides lists specific configurations for selected clusters.
	// These settings take precedence over the global configuration.
	// +optional
	Overrides []PolicyOverride `json:"overrides,omitempty"`

	// Resiliency defines the disruption budget and topology policy
	// +optional
	Resiliency *ResiliencyPolicy `json:"resiliency,omitempty"`

	// RolloutStrategy defines the rollout strategy for the application
	// The selected adapter owns single-cluster release execution.
	// +optional
	RolloutStrategy *RolloutStrategy `json:"rolloutStrategy,omitempty"`

	// Configs are rendered into immutable, content-addressed ConfigMaps on
	// every placed cluster and injected into the pod template: env configs as
	// envFrom, file configs as one read-only file per key under Path.
	// +optional
	// +listType=map
	// +listMapKey=name
	Configs []ApplicationConfig `json:"configs,omitempty"`

	// Secrets mounts existing Secrets of the member cluster as read-only
	// directories. The platform never reads their data.
	// +optional
	// +listType=map
	// +listMapKey=name
	Secrets []SecretMount `json:"secrets,omitempty"`
}

// ConfigType says how a config reaches the containers.
// +kubebuilder:validation:Enum=env;file
type ConfigType string

const (
	// ConfigTypeEnv injects every key as an environment variable.
	ConfigTypeEnv ConfigType = "env"
	// ConfigTypeFile mounts every key as a file under the config's path.
	ConfigTypeFile ConfigType = "file"
)

// DefaultConfigPath is the directory of a file config without a path.
const DefaultConfigPath = "/etc/kumquat"

// ApplicationConfig is configuration data owned by the application.
// +kubebuilder:validation:XValidation:rule="self.type == 'file' || (!has(self.path) && !has(self.mode) && !has(self.binaryData))",message="path, mode and binaryData apply only to file configs"
type ApplicationConfig struct {
	// Name is unique within the application. It is kept short enough to
	// prefix the volume name it is mounted through.
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	// +kubebuilder:validation:MaxLength=40
	Name string `json:"name"`

	// Type is env or file.
	Type ConfigType `json:"type"`

	// +optional
	Data map[string]string `json:"data,omitempty"`

	// BinaryData is only valid for file configs.
	// +optional
	BinaryData map[string][]byte `json:"binaryData,omitempty"`

	// Path is the directory holding the files of a file config. It defaults
	// to DefaultConfigPath/<name>.
	// +optional
	Path string `json:"path,omitempty"`

	// Mode is the permission of the mounted files; it defaults to 0644.
	// +optional
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=511
	Mode *int32 `json:"mode,omitempty"`

	// Containers limits injection to the named containers; empty means all.
	// +optional
	Containers []string `json:"containers,omitempty"`
}

// MountPath returns the directory of a file config.
func (c ApplicationConfig) MountPath() string {
	if c.Path != "" {
		return c.Path
	}
	return DefaultConfigPath + "/" + c.Name
}

// SecretMount mounts an existing Secret of the member cluster.
type SecretMount struct {
	// Name is the Secret name.
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// Path is the directory the Secret is mounted at. It is owned by the
	// Secret: anything the image keeps there is hidden.
	// +kubebuilder:validation:MinLength=1
	Path string `json:"path"`

	// Mode is the permission of the mounted files; it defaults to 0400.
	// +optional
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=511
	Mode *int32 `json:"mode,omitempty"`

	// Optional lets pods start while the Secret is missing.
	// +optional
	Optional bool `json:"optional,omitempty"`

	// Containers limits the mount to the named containers; empty means all.
	// +optional
	Containers []string `json:"containers,omitempty"`
}

// PodTemplatePath returns where a workload kind keeps its pod template.
func PodTemplatePath(kind string) []string {
	if kind == "CronJob" {
		return []string{"spec", "jobTemplate", "spec", "template"}
	}
	return []string{"spec", "template"}
}

// ResiliencyPolicy defines the disruption budget
type ResiliencyPolicy struct {
	// MinAvailable is the minimum number of available pods
	// +optional
	MinAvailable *intstr.IntOrString `json:"minAvailable,omitempty"`

	// MaxUnavailable is the maximum number of unavailable pods
	// +optional
	MaxUnavailable *intstr.IntOrString `json:"maxUnavailable,omitempty"`
}

// PolicyOverride defines specific configuration for clusters matching the selector
type PolicyOverride struct {
	// ClusterSelector selects the clusters where this override applies
	// +optional
	ClusterSelector *metav1.LabelSelector `json:"clusterSelector,omitempty"`

	// Containers overrides pod template containers matched by name.
	// +optional
	Containers []ContainerOverride `json:"containers,omitempty"`

	// Configs replaces keys of the application's configs matched by name.
	// +optional
	Configs []ConfigOverride `json:"configs,omitempty"`
}

// ContainerOverride overrides one pod template container.
type ContainerOverride struct {
	// Name selects the container.
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// Image overrides the container image
	// +optional
	Image string `json:"image,omitempty"`

	// Env overrides or appends environment variables by name
	// +optional
	Env []v1.EnvVar `json:"env,omitempty"`

	// Resources overrides the compute resource requirements
	// +optional
	Resources *v1.ResourceRequirements `json:"resources,omitempty"`

	// Command overrides the entrypoint array
	// +optional
	Command []string `json:"command,omitempty"`

	// Args overrides the arguments to the entrypoint
	// +optional
	Args []string `json:"args,omitempty"`
}

// ConfigOverride replaces or adds keys of one config. Its type, path and mode
// are fixed by the config itself.
type ConfigOverride struct {
	// Name selects the config.
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// +optional
	Data map[string]string `json:"data,omitempty"`

	// +optional
	BinaryData map[string][]byte `json:"binaryData,omitempty"`
}

// ClusterTopology describes the distribution of replicas across a cluster
type ClusterTopology struct {
	// Name is the name of the cluster
	Name string `json:"name"`
	// Replicas is the number of replicas scheduled to this cluster
	// +optional
	Replicas int32 `json:"replicas,omitempty"`
}

// PlacementStatus describes where the application is actually scheduled
type PlacementStatus struct {
	// Topology describes the scheduling result for each cluster
	// +optional
	Topology []ClusterTopology `json:"topology,omitempty"`
}

// ApplicationStatus defines the observed state of Application
// RoutingClaim is controller-authoritative cleanup state held on the Hub status subresource.
type RoutingClaim struct {
	// +kubebuilder:validation:MinLength=1
	ApplicationUID string `json:"applicationUID"`
	// +kubebuilder:validation:MinLength=1
	Cluster string `json:"cluster"`
	// +kubebuilder:validation:MinLength=1
	APIVersion string `json:"apiVersion"`
	// +kubebuilder:validation:MinLength=1
	Kind string `json:"kind"`
	// +kubebuilder:validation:MinLength=1
	Namespace string `json:"namespace"`
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
	// +kubebuilder:validation:MinLength=1
	UID string `json:"uid"`
	// +kubebuilder:validation:Pattern=`^[a-f0-9]{64}$`
	Token string `json:"token"`
	// +kubebuilder:validation:Enum=Prepared;Active;Releasing
	State string `json:"state"`
	// +kubebuilder:validation:Pattern=`^[a-f0-9]{64}$`
	Plan string `json:"plan"`
	// OriginalServiceSelector is the Service selector captured before the
	// provider receives routing ownership. It is restored during cleanup.
	// +optional
	OriginalServiceSelector map[string]string `json:"originalServiceSelector,omitempty"`
}

type ApplicationStatus struct {
	// RoutingClaims is never accepted from target-cluster ConfigMaps or the spec.
	// +optional
	RoutingClaims []RoutingClaim `json:"routingClaims,omitempty"`

	// SchedulingPhase is the current scheduling lifecycle phase of the application
	SchedulingPhase SchedulingPhase `json:"schedulingPhase,omitempty"`

	// HealthPhase is the current health phase of the application
	HealthPhase HealthPhase `json:"healthPhase,omitempty"`

	// GlobalReadyReplicas is the total number of ready replicas across all clusters
	GlobalReadyReplicas int32 `json:"globalReadyReplicas,omitempty"`

	// GlobalReplicas is the total desired replicas
	GlobalReplicas int32 `json:"globalReplicas,omitempty"`

	// Placement indicates where the application has been scheduled
	// +optional
	Placement PlacementStatus `json:"placement,omitempty"`

	// AppliedClusters tracks the clusters where the workload has been applied.
	// This is used for cleanup when clusters are removed from placement.
	// +optional
	AppliedClusters []string `json:"appliedClusters,omitempty"`

	// ClustersStatus tracks the detailed status of the application in each cluster
	// +optional
	// +listType=map
	// +listMapKey=clusterName
	ClustersStatus []ClusterStatus `json:"clustersStatus,omitempty"`

	// ObservedGeneration represents the .metadata.generation that the condition was set based upon.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Conditions represent the latest available observations of the application's state
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="SCHED",type="string",JSONPath=".status.schedulingPhase"
// +kubebuilder:printcolumn:name="HEALTH",type="string",JSONPath=".status.healthPhase"
// +kubebuilder:printcolumn:name="KIND",type="string",JSONPath=".spec.workload.kind"
// +kubebuilder:printcolumn:name="AGE",type="date",JSONPath=".metadata.creationTimestamp"

// Application is the Schema for the applications API
type Application struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ApplicationSpec   `json:"spec,omitempty"`
	Status ApplicationStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// ApplicationList contains a list of Application
type ApplicationList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Application `json:"items"`
}

func init() {
	SchemeBuilder.Register(&Application{}, &ApplicationList{})
}

// UsesCluster reports whether the application is scheduled onto, or still
// applied to, the cluster.
func UsesCluster(app *Application, clusterName string) bool {
	for _, t := range app.Status.Placement.Topology {
		if t.Name == clusterName {
			return true
		}
	}
	for _, name := range app.Status.AppliedClusters {
		if name == clusterName {
			return true
		}
	}
	return false
}
