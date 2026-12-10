package service

import (
	"fmt"
	"sort"
	"strings"

	"github.com/fize/kumquat/apiserver/pkg/dto"
	"github.com/fize/kumquat/apiserver/pkg/model"
)

// Phases of ResourceStatus. Each resource takes the first phase of its kind
// that applies, in the order listed in resourceStatus; Web and CLI show this
// one status instead of combining sync, lifecycle and health themselves.
const (
	PhaseDeleting         = "Deleting"
	PhaseAwaitingAdoption = "AwaitingAdoption"
	PhaseAdopting         = "Adopting"
	PhaseUnsupported      = "Unsupported"
	PhaseFailed           = "Failed"
	PhaseStale            = "Stale"
	PhaseRejected         = "Rejected"
	PhaseOffline          = "Offline"
	PhaseConnecting       = "Connecting"
	PhaseReady            = "Ready"
	PhaseUnschedulable    = "Unschedulable"
	PhaseDegraded         = "Degraded"
	PhasePaused           = "Paused"
	PhaseSuspended        = "Suspended"
	PhaseProgressing      = "Progressing"
	PhaseHealthy          = "Healthy"
	PhaseUnknown          = "Unknown"
	PhasePartiallyFailed  = "PartiallyFailed"
)

const conditionScheduled = "Scheduled"

func resourceStatus(r model.ResourceRecord, desired dto.DesiredState, observed dto.ObservedState) dto.ResourceStatus {
	switch r.Kind {
	case model.ResourceCluster:
		return clusterStatus(r, observed.Cluster)
	case model.ResourceApplication:
		return applicationStatus(r, desired.Application, observed.Application)
	case model.ResourceWorkspace:
		return workspaceStatus(r, observed.Workspace)
	}
	return dto.ResourceStatus{Phase: PhaseUnknown}
}

// syncStatus covers what every resource kind shares: deletion, adoption and
// failures to apply its desired state.
func syncStatus(r model.ResourceRecord) (dto.ResourceStatus, bool) {
	switch {
	case r.SyncState == "deleting" || r.State == "deleting":
		return dto.ResourceStatus{Phase: PhaseDeleting, Reason: "DeletionRequested"}, true
	case r.State == "unassigned" && r.CapabilityError != "":
		return dto.ResourceStatus{Phase: PhaseUnsupported, Reason: "UnsupportedSpec", Message: r.CapabilityError}, true
	case r.State == "unassigned":
		return dto.ResourceStatus{Phase: PhaseAwaitingAdoption, Reason: "FoundInEngine", Message: "Found in Engine; an administrator assigns it to a parent to manage it here."}, true
	case r.State == "adopting":
		return dto.ResourceStatus{Phase: PhaseAdopting, Reason: "AdoptionInProgress"}, true
	case r.SyncState == "failed":
		return dto.ResourceStatus{Phase: PhaseFailed, Reason: "SyncFailed", Message: r.SyncError}, true
	case r.SyncState == "stale":
		return dto.ResourceStatus{Phase: PhaseStale, Reason: "EngineObjectMissing", Message: "The Engine object is missing; it is being recreated."}, true
	}
	return dto.ResourceStatus{}, false
}

// pendingSync reports a desired state that is not applied yet.
func pendingSync(r model.ResourceRecord) (dto.ResourceStatus, bool) {
	switch r.SyncState {
	case "pending":
		return dto.ResourceStatus{Phase: PhaseProgressing, Reason: "Applying"}, true
	case "retrying":
		return dto.ResourceStatus{Phase: PhaseProgressing, Reason: "RetryingApply", Message: r.SyncError}, true
	}
	return dto.ResourceStatus{}, false
}

func clusterStatus(r model.ResourceRecord, o *dto.ClusterObserved) dto.ResourceStatus {
	if r.SyncState == "deleting" || r.State == "deleting" || (o != nil && o.Deleting) {
		message := "Engine is releasing the cluster."
		if o != nil && o.DeletionBlocked != "" {
			message = o.DeletionBlocked
		}
		return dto.ResourceStatus{Phase: PhaseDeleting, Reason: "DeletionRequested", Message: message}
	}
	switch r.State {
	case "discovered":
		return dto.ResourceStatus{Phase: PhaseAwaitingAdoption, Reason: "AgentRegistered", Message: "Registered by its agent. Until it is adopted, Kumquat takes no heartbeat from it and schedules nothing onto it."}
	case "adopting":
		return dto.ResourceStatus{Phase: PhaseAdopting, Reason: "AdoptionInProgress"}
	}
	if r.SyncState == "failed" {
		return dto.ResourceStatus{Phase: PhaseFailed, Reason: "SyncFailed", Message: r.SyncError}
	}
	if o == nil {
		return dto.ResourceStatus{Phase: PhaseConnecting, Reason: "NotObserved"}
	}
	switch o.State {
	case "Rejected":
		return dto.ResourceStatus{Phase: PhaseRejected, Reason: "CredentialsUnusable", Message: "Engine has no usable credentials for this cluster."}
	case "Offline":
		message := "No heartbeat received."
		if o.LastKeepAliveTime != nil {
			message = fmt.Sprintf("No heartbeat since %s.", o.LastKeepAliveTime.UTC().Format("2006-01-02 15:04:05 MST"))
		}
		return dto.ResourceStatus{Phase: PhaseOffline, Reason: "HeartbeatTimedOut", Message: message}
	case "Ready":
		if s, ok := pendingSync(r); ok {
			return s
		}
		return dto.ResourceStatus{Phase: PhaseReady}
	}
	return dto.ResourceStatus{Phase: PhaseConnecting, Reason: "AwaitingHeartbeat", Message: "Waiting for the first heartbeat."}
}

func findCondition(conditions []dto.Condition, kind string) *dto.Condition {
	for i := range conditions {
		if conditions[i].Type == kind {
			return &conditions[i]
		}
	}
	return nil
}

func applicationStatus(r model.ResourceRecord, desired *dto.ApplicationDesired, o *dto.ApplicationObserved) dto.ResourceStatus {
	if s, ok := syncStatus(r); ok {
		return s
	}
	if o == nil {
		if s, ok := pendingSync(r); ok {
			return s
		}
		return dto.ResourceStatus{Phase: PhaseProgressing, Reason: "NotObserved"}
	}
	if c := findCondition(o.Conditions, conditionScheduled); c != nil && c.Status == "False" && o.SchedulingPhase != "Scheduled" {
		return dto.ResourceStatus{Phase: PhaseUnschedulable, Reason: c.Reason, Message: c.Message}
	}
	if o.SchedulingPhase == "Failed" {
		message := ""
		if c := findCondition(o.Conditions, "Validated"); c != nil {
			message = c.Message
		}
		return dto.ResourceStatus{Phase: PhaseUnschedulable, Reason: "InvalidSpec", Message: message}
	}
	if o.HealthPhase == "PartiallyFailed" {
		var reasons []string
		for _, c := range o.Clusters {
			if c.Phase == "Failed" {
				reasons = append(reasons, c.ClusterName+": "+c.Message)
			}
		}
		sort.Strings(reasons)
		phase := PhasePartiallyFailed
		if len(reasons) == len(o.Clusters) {
			phase = PhaseFailed
		}
		return dto.ResourceStatus{Phase: phase, Reason: "ApplyFailed", Message: strings.Join(reasons, "; ")}
	}
	if o.HealthPhase == "Degraded" {
		var reasons []string
		for _, c := range o.Clusters {
			if c.Phase == "Degraded" {
				reason := fmt.Sprintf("%s: %d/%d ready", c.ClusterName, c.ReadyReplicas, c.Replicas)
				if c.Message != "" {
					reason += ", " + c.Message
				}
				reasons = append(reasons, reason)
			}
		}
		sort.Strings(reasons)
		return dto.ResourceStatus{Phase: PhaseDegraded, Reason: "ReplicasUnavailable", Message: strings.Join(reasons, "; ")}
	}
	for _, c := range o.Clusters {
		if c.Rollout == nil || c.Rollout.Phase != "Paused" {
			continue
		}
		if desired != nil && desired.RolloutStrategy != nil && desired.RolloutStrategy.Control != nil && desired.RolloutStrategy.Control.Paused {
			return dto.ResourceStatus{Phase: PhasePaused, Reason: "RolloutPaused", Message: "The rollout is paused; resume it to continue."}
		}
		return dto.ResourceStatus{Phase: PhasePaused, Reason: "AwaitingPromotion", Message: fmt.Sprintf("Step %d on %s waits for promotion.", c.Rollout.CurrentStep+1, c.ClusterName)}
	}
	if desired != nil && desired.Suspend != nil && *desired.Suspend {
		return dto.ResourceStatus{Phase: PhaseSuspended, Reason: "Suspended"}
	}
	if s, ok := pendingSync(r); ok {
		return s
	}
	switch o.SchedulingPhase {
	case "", "Pending", "Scheduling", "Descheduling":
		return dto.ResourceStatus{Phase: PhaseProgressing, Reason: "Scheduling"}
	}
	switch o.HealthPhase {
	case "Progressing":
		return dto.ResourceStatus{Phase: PhaseProgressing, Reason: "RollingOut", Message: fmt.Sprintf("%d/%d replicas ready.", o.GlobalReadyReplicas, o.GlobalReplicas)}
	case "Healthy":
		return dto.ResourceStatus{Phase: PhaseHealthy}
	}
	return dto.ResourceStatus{Phase: PhaseUnknown, Reason: "HealthUnknown"}
}

func workspaceStatus(r model.ResourceRecord, o *dto.WorkspaceObserved) dto.ResourceStatus {
	if s, ok := syncStatus(r); ok {
		return s
	}
	if o != nil && len(o.FailedClusters) > 0 {
		reasons := make([]string, len(o.FailedClusters))
		for i, f := range o.FailedClusters {
			reasons[i] = f.Name + ": " + f.Message
		}
		return dto.ResourceStatus{Phase: PhasePartiallyFailed, Reason: "ClustersFailed", Message: strings.Join(reasons, "; ")}
	}
	if s, ok := pendingSync(r); ok {
		return s
	}
	if o == nil {
		return dto.ResourceStatus{Phase: PhaseProgressing, Reason: "NotObserved"}
	}
	if !o.Ready {
		return dto.ResourceStatus{Phase: PhaseProgressing, Reason: "Provisioning"}
	}
	if c := findCondition(o.Conditions, "Ready"); c != nil && c.Reason == "NoTargetClusters" {
		return dto.ResourceStatus{Phase: PhaseReady, Reason: "NoTargetClusters", Message: "No cluster matches the selector."}
	}
	return dto.ResourceStatus{Phase: PhaseReady}
}
