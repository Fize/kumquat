package dto

import "time"

// Pod is a pod of an application, workspace or cluster, read from Engine's
// cache of the member cluster.
type Pod struct {
	Cluster   string `json:"cluster"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Node      string `json:"node,omitempty"`
	// Phase is Pending, Running, Succeeded, Failed or Unknown.
	Phase string `json:"phase"`
	// Reason explains a pod that is not running well: the pod's own reason
	// (Evicted, ...) or that of its first waiting or terminated container
	// (CrashLoopBackOff, ImagePullBackOff, OOMKilled, ...).
	Reason          string         `json:"reason,omitempty"`
	Message         string         `json:"message,omitempty"`
	Ready           bool           `json:"ready"`
	ReadyContainers int            `json:"readyContainers"`
	Restarts        int32          `json:"restarts"`
	PodIP           string         `json:"podIP,omitempty"`
	Owner           *PodOwner      `json:"owner,omitempty"`
	CreatedAt       time.Time      `json:"createdAt"`
	StartedAt       *time.Time     `json:"startedAt,omitempty"`
	Deleting        bool           `json:"deleting"`
	Containers      []PodContainer `json:"containers"`
}

// PodOwner is the controller of a pod, such as its ReplicaSet or Job.
type PodOwner struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

type PodContainer struct {
	Name     string `json:"name"`
	Image    string `json:"image,omitempty"`
	Ready    bool   `json:"ready"`
	Restarts int32  `json:"restarts"`
	// State is Waiting, Running or Terminated; empty before the kubelet
	// reports it.
	State  string `json:"state,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// PodSource tells how complete and fresh the pods of one cluster are.
type PodSource struct {
	Cluster string `json:"cluster"`
	// Synced is false while Engine is still loading the cluster's pods or
	// cannot reach it; the page then lacks its pods.
	Synced bool `json:"synced"`
	// Stale is true when the cluster is not Ready: its pods are the last
	// ones Engine saw.
	Stale           bool       `json:"stale"`
	LastHeartbeatAt *time.Time `json:"lastHeartbeatAt,omitempty"`
	Message         string     `json:"message,omitempty"`
}

// PodPage is one page of pods ordered by cluster, namespace and name, with
// the clusters they were read from.
type PodPage struct {
	Total   int64       `json:"total"`
	Page    int         `json:"page"`
	Size    int         `json:"size"`
	List    []Pod       `json:"list"`
	Sources []PodSource `json:"sources"`
}

// PodLog is the tail of one container's log.
type PodLog struct {
	Container string `json:"container"`
	// Previous is true for the log of the last terminated instance.
	Previous bool   `json:"previous"`
	Content  string `json:"content"`
	// Truncated is true when the log was cut at Engine's size limit.
	Truncated bool `json:"truncated"`
}

// PodEvent is one event of a pod, newest first in a list.
type PodEvent struct {
	// Type is Normal or Warning.
	Type        string     `json:"type"`
	Reason      string     `json:"reason,omitempty"`
	Message     string     `json:"message,omitempty"`
	Count       int32      `json:"count"`
	FirstSeenAt *time.Time `json:"firstSeenAt,omitempty"`
	LastSeenAt  *time.Time `json:"lastSeenAt,omitempty"`
	// Source is the component that reported it, such as kubelet.
	Source string `json:"source,omitempty"`
}
