package dto

import (
	"encoding/json"
	"time"

	"k8s.io/apimachinery/pkg/util/intstr"
)

type LabelSelector struct {
	MatchLabels      map[string]string          `json:"matchLabels,omitempty"`
	MatchExpressions []LabelSelectorRequirement `json:"matchExpressions,omitempty"`
}
type LabelSelectorRequirement struct {
	Key      string   `json:"key"`
	Operator string   `json:"operator"`
	Values   []string `json:"values,omitempty"`
}
type JobAttributes struct {
	Completions                *int32 `json:"completions,omitempty"`
	Parallelism                *int32 `json:"parallelism,omitempty"`
	BackoffLimit               *int32 `json:"backoffLimit,omitempty"`
	TTLSecondsAfterFinished    *int32 `json:"ttlSecondsAfterFinished,omitempty"`
	SuccessfulJobsHistoryLimit *int32 `json:"successfulJobsHistoryLimit,omitempty"`
	FailedJobsHistoryLimit     *int32 `json:"failedJobsHistoryLimit,omitempty"`
}
type Toleration struct {
	Key               string `json:"key,omitempty"`
	Operator          string `json:"operator,omitempty"`
	Value             string `json:"value,omitempty"`
	Effect            string `json:"effect,omitempty"`
	TolerationSeconds *int64 `json:"tolerationSeconds,omitempty"`
}

// PolicyOverride changes containers and configs on the clusters it selects.
type PolicyOverride struct {
	ClusterSelector *LabelSelector      `json:"clusterSelector,omitempty"`
	Containers      []ContainerOverride `json:"containers,omitempty" binding:"omitempty,dive"`
	Configs         []ConfigOverride    `json:"configs,omitempty" binding:"omitempty,dive"`
}

// ContainerOverride changes one template container, matched by name.
type ContainerOverride struct {
	Name      string                `json:"name" binding:"required"`
	Image     string                `json:"image,omitempty"`
	Env       []EnvironmentVariable `json:"env,omitempty"`
	Resources *ResourceRequirements `json:"resources,omitempty"`
	Command   []string              `json:"command,omitempty"`
	Args      []string              `json:"args,omitempty"`
}

// ConfigOverride replaces or adds keys of one config, matched by name.
type ConfigOverride struct {
	Name       string            `json:"name" binding:"required"`
	Data       map[string]string `json:"data,omitempty"`
	BinaryData map[string][]byte `json:"binaryData,omitempty"`
}

// Config types.
const (
	ConfigTypeEnv  = "env"
	ConfigTypeFile = "file"
)

// Config is configuration data the platform renders into immutable
// ConfigMaps and injects into the containers: an env config as environment
// variables, a file config as one read-only file per key under Path.
type Config struct {
	Name       string            `json:"name" binding:"required"`
	Type       string            `json:"type" binding:"required"`
	Data       map[string]string `json:"data,omitempty"`
	BinaryData map[string][]byte `json:"binaryData,omitempty"`
	// Path is the directory of a file config's files; it defaults to
	// /etc/kumquat/<name>.
	Path string `json:"path,omitempty"`
	// Mode is an octal file permission such as "0644".
	Mode string `json:"mode,omitempty"`
	// Containers limits injection to the named containers; empty means all.
	Containers []string `json:"containers,omitempty"`
}

// SecretMount mounts an existing Secret of the member clusters as a
// read-only directory. The platform never reads the Secret's data.
type SecretMount struct {
	Name     string `json:"name" binding:"required"`
	Path     string `json:"path" binding:"required"`
	Mode     string `json:"mode,omitempty"`
	Optional bool   `json:"optional,omitempty"`
	// Containers limits the mount to the named containers; empty means all.
	Containers []string `json:"containers,omitempty"`
}

// ResourceList maps a resource name (cpu, memory, pods, ...) to a Kubernetes
// quantity such as "500m" or "1Gi".
type ResourceList map[string]string

// ResourceRequirements are the compute requests and limits of a container.
type ResourceRequirements struct {
	Requests ResourceList `json:"requests,omitempty"`
	Limits   ResourceList `json:"limits,omitempty"`
}

type ResiliencyPolicy struct {
	MinAvailable   *intstr.IntOrString `json:"minAvailable,omitempty"`
	MaxUnavailable *intstr.IntOrString `json:"maxUnavailable,omitempty"`
}

// ClusterAffinity selects the clusters an application may go to, by their
// labels. A cluster qualifies when it matches any required term; among those,
// the ones matching preferred terms score higher by the terms' weights.
type ClusterAffinity struct {
	Required  []ClusterSelectorTerm         `json:"required,omitempty"`
	Preferred []WeightedClusterSelectorTerm `json:"preferred,omitempty"`
}

// ClusterSelectorTerm matches a cluster when every expression matches.
type ClusterSelectorTerm struct {
	MatchExpressions []ClusterSelectorRequirement `json:"matchExpressions"`
}

// ClusterSelectorRequirement compares one cluster label. Operator is In,
// NotIn, Exists, DoesNotExist, Gt or Lt.
type ClusterSelectorRequirement struct {
	Key      string   `json:"key"`
	Operator string   `json:"operator"`
	Values   []string `json:"values,omitempty"`
}

type WeightedClusterSelectorTerm struct {
	Weight     int32               `json:"weight"`
	Preference ClusterSelectorTerm `json:"preference"`
}

// RolloutStrategy releases a new version cluster by cluster, in canary steps
// or as a blue-green switch. Control is changed through the rollout actions
// (pause, resume, promote), never through a desired-state update.
type RolloutStrategy struct {
	Provider       string                 `json:"provider"`
	Type           string                 `json:"type"`
	Canary         *CanaryStrategy        `json:"canary,omitempty"`
	BlueGreen      *BlueGreenStrategy     `json:"blueGreen,omitempty"`
	ClusterOrder   *ClusterOrder          `json:"clusterOrder,omitempty"`
	Control        *RolloutControl        `json:"control,omitempty"`
	ProviderConfig *RolloutProviderConfig `json:"providerConfig,omitempty"`
}

type CanaryStrategy struct {
	Steps []CanaryStep `json:"steps"`
}

// CanaryStep moves Replicas (a count or a percentage such as "20%") to the
// new version, then optionally pauses: until promoted (manual) or for a time.
type CanaryStep struct {
	Replicas intstr.IntOrString `json:"replicas"`
	Pause    *RolloutPause      `json:"pause,omitempty"`
}

type RolloutPause struct {
	Manual          *bool  `json:"manual,omitempty"`
	DurationSeconds *int32 `json:"durationSeconds,omitempty"`
}

type BlueGreenStrategy struct {
	ActiveService         string `json:"activeService"`
	PreviewService        string `json:"previewService,omitempty"`
	PromotionPolicy       string `json:"promotionPolicy"`
	ScaleDownDelaySeconds *int32 `json:"scaleDownDelaySeconds,omitempty"`
}

// ClusterOrder releases to the clusters one after another (Sequential, in the
// given order) or all at once (Parallel).
type ClusterOrder struct {
	Mode     string   `json:"mode"`
	Clusters []string `json:"clusters,omitempty"`
}

type RolloutControl struct {
	Paused       bool   `json:"paused,omitempty"`
	ApprovedStep *int32 `json:"approvedStep,omitempty"`
}

type RolloutProviderConfig struct {
	Kruise *KruiseProviderConfig `json:"kruise,omitempty"`
}

type KruiseProviderConfig struct {
	Patches []RolloutPatch `json:"patches,omitempty"`
}

// RolloutPatch is a JSON patch (RFC 6902) applied to the Kruise Rollout the
// adapter generates.
type RolloutPatch struct {
	Op    string          `json:"op"`
	Path  string          `json:"path"`
	Value json.RawMessage `json:"value,omitempty"`
}

// WorkspaceConstraints are the quota and default limits of the workspace
// namespace on every cluster.
type WorkspaceConstraints struct {
	Quota      *WorkspaceQuota      `json:"quota,omitempty"`
	LimitRange *WorkspaceLimitRange `json:"limitRange,omitempty"`
}

type WorkspaceQuota struct {
	Hard ResourceList `json:"hard"`
}

type WorkspaceLimitRange struct {
	Limits []LimitRangeItem `json:"limits"`
}

// LimitRangeItem bounds the resources of each Container, Pod or
// PersistentVolumeClaim, and gives containers their default requests and
// limits.
type LimitRangeItem struct {
	Type                 string       `json:"type"`
	Max                  ResourceList `json:"max,omitempty"`
	Min                  ResourceList `json:"min,omitempty"`
	Default              ResourceList `json:"default,omitempty"`
	DefaultRequest       ResourceList `json:"defaultRequest,omitempty"`
	MaxLimitRequestRatio ResourceList `json:"maxLimitRequestRatio,omitempty"`
}

type WorkloadRef struct {
	APIVersion string `json:"apiVersion" binding:"required"`
	Kind       string `json:"kind" binding:"required"`
}

// EnvironmentVariable has either a literal value or a valueFrom source.
type EnvironmentVariable struct {
	Name      string          `json:"name" binding:"required"`
	Value     string          `json:"value,omitempty"`
	ValueFrom *EnvValueSource `json:"valueFrom,omitempty"`
}

// Pod fields an environment variable can read.
const (
	PodFieldName           = "name"
	PodFieldNamespace      = "namespace"
	PodFieldIP             = "ip"
	PodFieldNodeName       = "nodeName"
	PodFieldServiceAccount = "serviceAccount"
)

// EnvValueSource sets exactly one of its members.
type EnvValueSource struct {
	Secret *SecretKeyRef `json:"secret,omitempty"`
	// Pod is a field of the running pod: name, namespace, ip, nodeName or
	// serviceAccount.
	Pod string `json:"pod,omitempty"`
}

// SecretKeyRef is an API-owned reference. Secret values never cross or persist
// at the business API boundary.
type SecretKeyRef struct {
	Name     string `json:"name" binding:"required"`
	Key      string `json:"key" binding:"required"`
	Optional bool   `json:"optional,omitempty"`
}

type Container struct {
	Name      string                `json:"name" binding:"required"`
	Image     string                `json:"image" binding:"required"`
	Command   []string              `json:"command,omitempty"`
	Args      []string              `json:"args,omitempty"`
	Env       []EnvironmentVariable `json:"env,omitempty"`
	Resources *ResourceRequirements `json:"resources,omitempty"`
}

type PodTemplate struct {
	Labels     map[string]string `json:"labels,omitempty"`
	Containers []Container       `json:"containers" binding:"required,min=1,dive"`
}

type ApplicationDesired struct {
	Workload           WorkloadRef       `json:"workload" binding:"required"`
	Replicas           *int32            `json:"replicas,omitempty"`
	Template           PodTemplate       `json:"template" binding:"required"`
	Schedule           string            `json:"schedule,omitempty"`
	Suspend            *bool             `json:"suspend,omitempty"`
	Selector           *LabelSelector    `json:"selector,omitempty"`
	JobAttributes      *JobAttributes    `json:"jobAttributes,omitempty"`
	ClusterAffinity    *ClusterAffinity  `json:"clusterAffinity,omitempty"`
	ClusterTolerations []Toleration      `json:"clusterTolerations,omitempty"`
	Overrides          []PolicyOverride  `json:"overrides,omitempty" binding:"omitempty,dive"`
	Resiliency         *ResiliencyPolicy `json:"resiliency,omitempty"`
	RolloutStrategy    *RolloutStrategy  `json:"rolloutStrategy,omitempty"`
	Configs            []Config          `json:"configs,omitempty" binding:"omitempty,dive"`
	Secrets            []SecretMount     `json:"secrets,omitempty" binding:"omitempty,dive"`
	// RestartedAt, when set, restarts every pod once: it is the time of the
	// last restart request.
	RestartedAt *time.Time `json:"restartedAt,omitempty"`
}

type WorkspaceDesired struct {
	Namespace           string                `json:"namespace,omitempty"`
	ClusterMatchLabels  map[string]string     `json:"clusterMatchLabels,omitempty"`
	ClusterSelector     *LabelSelector        `json:"clusterSelector,omitempty"`
	ResourceConstraints *WorkspaceConstraints `json:"resourceConstraints,omitempty"`
}

type DesiredState struct {
	Application *ApplicationDesired `json:"application,omitempty"`
	Workspace   *WorkspaceDesired   `json:"workspace,omitempty"`
	Cluster     *ClusterDesired     `json:"cluster,omitempty"`
}

// ClusterDesired is the API-owned part of a cluster registered through the
// API (source "api"). Credentials are never part of it: they live only in the
// Engine Secret the cluster references.
type ClusterDesired struct {
	// APIServer is set for clusters registered through the API only.
	APIServer string            `json:"apiServer,omitempty"`
	Labels    map[string]string `json:"labels,omitempty"`
	Taints    []Taint           `json:"taints,omitempty"`
}

// Condition is one observation Engine reports about an object, such as why
// an application is not scheduled.
type Condition struct {
	Type               string    `json:"type"`
	Status             string    `json:"status"`
	Reason             string    `json:"reason,omitempty"`
	Message            string    `json:"message,omitempty"`
	LastTransitionTime time.Time `json:"lastTransitionTime"`
}

// RolloutProgress is the release of a new version on one cluster.
// CurrentStep counts from 0.
type RolloutProgress struct {
	Phase             string     `json:"phase"`
	CurrentStep       int32      `json:"currentStep"`
	CandidateReplicas int32      `json:"candidateReplicas"`
	StableReplicas    int32      `json:"stableReplicas"`
	UpdatedReplicas   int32      `json:"updatedReplicas"`
	ReadyReplicas     int32      `json:"readyReplicas"`
	Message           string     `json:"message,omitempty"`
	LastUpdateTime    *time.Time `json:"lastUpdateTime,omitempty"`
}

type ClusterApplicationStatus struct {
	ClusterName       string           `json:"clusterName"`
	Phase             string           `json:"phase"`
	Replicas          int32            `json:"replicas"`
	ReadyReplicas     int32            `json:"readyReplicas"`
	AvailableReplicas int32            `json:"availableReplicas"`
	Message           string           `json:"message,omitempty"`
	Rollout           *RolloutProgress `json:"rollout,omitempty"`
}

type ApplicationObserved struct {
	SchedulingPhase     string                     `json:"schedulingPhase"`
	HealthPhase         string                     `json:"healthPhase"`
	GlobalReplicas      int32                      `json:"globalReplicas"`
	GlobalReadyReplicas int32                      `json:"globalReadyReplicas"`
	Clusters            []ClusterApplicationStatus `json:"clusters,omitempty"`
	Conditions          []Condition                `json:"conditions,omitempty"`
}

type WorkspaceClusterError struct {
	Name               string    `json:"name"`
	Message            string    `json:"message"`
	LastTransitionTime time.Time `json:"lastTransitionTime"`
}

// WorkspaceQuotaUsage is the quota of the workspace namespace on one cluster.
type WorkspaceQuotaUsage struct {
	Cluster string       `json:"cluster"`
	Hard    ResourceList `json:"hard,omitempty"`
	Used    ResourceList `json:"used,omitempty"`
}

type WorkspaceObserved struct {
	Ready           bool                    `json:"ready"`
	AppliedClusters []string                `json:"appliedClusters,omitempty"`
	FailedClusters  []WorkspaceClusterError `json:"failedClusters,omitempty"`
	Quota           []WorkspaceQuotaUsage   `json:"quota,omitempty"`
	Conditions      []Condition             `json:"conditions,omitempty"`
}

// Taint keeps applications off a cluster unless they tolerate it
// (clusterTolerations). Effect is NoSchedule, PreferNoSchedule or NoExecute.
type Taint struct {
	Key    string `json:"key"`
	Value  string `json:"value,omitempty"`
	Effect string `json:"effect"`
}

type ClusterObserved struct {
	// ConnectionMode is Hub (Engine dials the cluster) or Edge (the cluster's
	// agent dials Engine through a tunnel).
	ConnectionMode string `json:"connectionMode"`
	State          string `json:"state"`
	// APIServer is the endpoint Engine reaches the cluster at. "in-cluster://"
	// means the cluster hosting Engine itself.
	APIServer string `json:"apiServer,omitempty"`
	// Labels are the cluster's labels as matched by workspace cluster
	// selectors (clusterMatchLabels / clusterSelector).
	Labels            map[string]string `json:"labels,omitempty"`
	KubernetesVersion string            `json:"kubernetesVersion,omitempty"`
	AgentVersion      string            `json:"agentVersion,omitempty"`
	LastKeepAliveTime *time.Time        `json:"lastKeepAliveTime,omitempty"`
	Taints            []Taint           `json:"taints,omitempty"`
	// Deleting is set once the cluster's deletion started; DeletionBlocked
	// says what it still waits for (applications placed on a Hub cluster,
	// workspace namespaces, or a running Edge agent).
	Deleting        bool   `json:"deleting,omitempty"`
	DeletionBlocked string `json:"deletionBlocked,omitempty"`
	// Nodes counts the cluster's nodes; Resources sums its schedulable
	// capacity. Both come from the cluster's heartbeat.
	Nodes      *NodeCount             `json:"nodes,omitempty"`
	Resources  []ClusterResourceUsage `json:"resources,omitempty"`
	Conditions []Condition            `json:"conditions,omitempty"`
}

type NodeCount struct {
	Total int `json:"total"`
	Ready int `json:"ready"`
}

// ClusterResourceUsage is one resource of a cluster: what its nodes can run
// (allocatable), what running pods request (allocated) and what pending pods
// wait for (allocating). Values are Kubernetes quantities.
type ClusterResourceUsage struct {
	Name        string `json:"name"`
	Allocatable string `json:"allocatable"`
	Allocated   string `json:"allocated"`
	Allocating  string `json:"allocating,omitempty"`
}

type ObservedState struct {
	Application *ApplicationObserved `json:"application,omitempty"`
	Workspace   *WorkspaceObserved   `json:"workspace,omitempty"`
	Cluster     *ClusterObserved     `json:"cluster,omitempty"`
}

// ResourceStatus is the one status of a resource, derived from its lifecycle,
// configuration sync and what Engine observes. Phase is the state to show;
// Reason is a machine-readable cause and Message explains it.
type ResourceStatus struct {
	Phase   string `json:"phase"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

type ResourceView struct {
	ID         string         `json:"id"`
	Kind       string         `json:"kind"`
	Name       string         `json:"name"`
	ParentID   string         `json:"parentId,omitempty"`
	ProjectID  string         `json:"projectId,omitempty"`
	ModuleID   string         `json:"moduleId,omitempty"`
	Desired    DesiredState   `json:"desired"`
	Observed   ObservedState  `json:"observed"`
	ObservedAt *time.Time     `json:"observedAt,omitempty"`
	SyncState  string         `json:"syncState"`
	Source     string         `json:"source"`
	State      string         `json:"state,omitempty"`
	Status     ResourceStatus `json:"status"`
	// Revision is the current desired-state revision (0 for resources
	// discovered in Engine that have none).
	Revision uint64 `json:"revision"`
}
