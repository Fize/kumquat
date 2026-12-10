package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ClusterPod field selectors. Every one matches exactly; combine them with
// commas. metadata.namespace also comes from the request namespace.
const (
	ClusterPodFieldCluster   = "cluster"
	ClusterPodFieldNamespace = "metadata.namespace"
	ClusterPodFieldName      = "metadata.name"
	ClusterPodFieldNode      = "spec.nodeName"
	ClusterPodFieldPhase     = "status.phase"
)

// ClusterPod is a read-only summary of a pod in a member cluster, served from
// Engine's informer cache. It has no CRD: the aggregated API only lists it.
//
// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object
type ClusterPod struct {
	metav1.TypeMeta `json:",inline"`
	// Name, namespace, labels, owner references and creation time of the pod.
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// Cluster is the member cluster the pod runs in.
	Cluster string           `json:"cluster"`
	Spec    ClusterPodSpec   `json:"spec,omitempty"`
	Status  ClusterPodStatus `json:"status,omitempty"`
}

type ClusterPodSpec struct {
	NodeName   string                `json:"nodeName,omitempty"`
	Containers []ClusterPodContainer `json:"containers,omitempty"`
}

type ClusterPodContainer struct {
	Name  string `json:"name"`
	Image string `json:"image,omitempty"`
}

type ClusterPodStatus struct {
	Phase   string       `json:"phase,omitempty"`
	Reason  string       `json:"reason,omitempty"`
	Message string       `json:"message,omitempty"`
	PodIP   string       `json:"podIP,omitempty"`
	HostIP  string       `json:"hostIP,omitempty"`
	StartAt *metav1.Time `json:"startTime,omitempty"`
	// Ready is the pod's Ready condition.
	Ready             bool                        `json:"ready"`
	ContainerStatuses []ClusterPodContainerStatus `json:"containerStatuses,omitempty"`
}

type ClusterPodContainerStatus struct {
	Name         string `json:"name"`
	Ready        bool   `json:"ready"`
	RestartCount int32  `json:"restartCount"`
	// State is Waiting, Running or Terminated; Reason explains Waiting and
	// Terminated (CrashLoopBackOff, ImagePullBackOff, OOMKilled, ...).
	State  string `json:"state,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// ClusterPodList is one page of pods across member clusters, ordered by
// cluster, namespace and name. metadata.continue requests the next page and
// metadata.remainingItemCount counts the pods after it.
//
// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object
type ClusterPodList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ClusterPod `json:"items"`
	// Sources tells, per cluster the query covered, whether its pods are
	// included and how fresh they are.
	Sources []ClusterPodSource `json:"sources"`
}

// ClusterPodSource describes the cache a cluster's pods came from.
type ClusterPodSource struct {
	Cluster string `json:"cluster"`
	// Synced is false while the cache of a newly connected cluster is still
	// loading, or when Engine cannot connect; its pods are then missing.
	Synced bool `json:"synced"`
	// Stale is true when the cluster is not Ready: its pods are the last
	// ones Engine saw.
	Stale             bool         `json:"stale"`
	LastKeepAliveTime *metav1.Time `json:"lastKeepAliveTime,omitempty"`
	Message           string       `json:"message,omitempty"`
}

// ClusterPodLog reads the log of one container of a member-cluster pod. Like
// TokenReview it is only created: Engine fills the status from the member
// cluster and stores nothing.
//
// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object
type ClusterPodLog struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              ClusterPodLogSpec   `json:"spec"`
	Status            ClusterPodLogStatus `json:"status,omitempty"`
}

type ClusterPodLogSpec struct {
	Cluster   string `json:"cluster"`
	Namespace string `json:"namespace"`
	Pod       string `json:"pod"`
	// Container defaults to the pod's only container.
	Container string `json:"container,omitempty"`
	// Previous reads the log of the last terminated instance, the one that
	// crashed.
	Previous bool `json:"previous,omitempty"`
	// TailLines is how many lines from the end to return; default 500, at
	// most 5000.
	TailLines *int64 `json:"tailLines,omitempty"`
}

type ClusterPodLogStatus struct {
	Content string `json:"content"`
	// Truncated is true when the log was cut at Engine's size limit.
	Truncated bool `json:"truncated,omitempty"`
}

// ClusterPodEvents reads the events of a member-cluster pod, newest first.
// Like ClusterPodLog it is only created and never stored.
//
// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object
type ClusterPodEvents struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              ClusterPodEventsSpec   `json:"spec"`
	Status            ClusterPodEventsStatus `json:"status,omitempty"`
}

type ClusterPodEventsSpec struct {
	Cluster   string `json:"cluster"`
	Namespace string `json:"namespace"`
	Pod       string `json:"pod"`
}

type ClusterPodEventsStatus struct {
	Items []ClusterPodEvent `json:"items"`
}

// ClusterPodEvent is one event of a pod.
type ClusterPodEvent struct {
	// Type is Normal or Warning.
	Type    string `json:"type"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
	// Count is how many times the event happened between the first and the
	// last time.
	Count     int32        `json:"count"`
	FirstTime *metav1.Time `json:"firstTime,omitempty"`
	LastTime  *metav1.Time `json:"lastTime,omitempty"`
	// Source is the component that reported it, such as kubelet.
	Source string `json:"source,omitempty"`
}
