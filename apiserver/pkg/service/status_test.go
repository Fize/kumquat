package service

import (
	"testing"
	"time"

	"github.com/fize/kumquat/apiserver/pkg/dto"
	"github.com/fize/kumquat/apiserver/pkg/model"
)

func cluster(state, syncState, lifecycle string, observed *dto.ClusterObserved) dto.ResourceStatus {
	r := model.ResourceRecord{Kind: model.ResourceCluster, State: state, SyncState: syncState}
	if lifecycle != "" {
		r.State = lifecycle
	}
	return resourceStatus(r, dto.DesiredState{}, dto.ObservedState{Cluster: observed})
}

func TestClusterStatusPhases(t *testing.T) {
	beat := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, tc := range []struct {
		name      string
		lifecycle string
		syncState string
		observed  *dto.ClusterObserved
		phase     string
	}{
		// An agent cluster waiting for adoption is never Ready, whatever
		// Engine reports.
		{"awaiting adoption", "discovered", "synced", &dto.ClusterObserved{State: "Ready"}, PhaseAwaitingAdoption},
		{"adopting", "adopting", "pending", &dto.ClusterObserved{State: "Pending"}, PhaseAdopting},
		{"deleting wins", "discovered", "deleting", &dto.ClusterObserved{State: "Ready"}, PhaseDeleting},
		{"engine deleting", "", "synced", &dto.ClusterObserved{State: "Ready", Deleting: true, DeletionBlocked: "applications placed"}, PhaseDeleting},
		{"sync failed", "", "failed", &dto.ClusterObserved{State: "Ready"}, PhaseFailed},
		{"rejected", "", "synced", &dto.ClusterObserved{State: "Rejected"}, PhaseRejected},
		{"offline", "adopted", "synced", &dto.ClusterObserved{State: "Offline", LastKeepAliveTime: &beat}, PhaseOffline},
		{"first heartbeat", "adopted", "synced", &dto.ClusterObserved{State: "Pending"}, PhaseConnecting},
		{"not observed", "", "pending", nil, PhaseConnecting},
		{"applying labels", "", "pending", &dto.ClusterObserved{State: "Ready"}, PhaseProgressing},
		{"ready", "adopted", "synced", &dto.ClusterObserved{State: "Ready"}, PhaseReady},
		{"ready hub", "", "synced", &dto.ClusterObserved{State: "Ready"}, PhaseReady},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := cluster("", tc.syncState, tc.lifecycle, tc.observed)
			if got.Phase != tc.phase {
				t.Fatalf("phase = %s (%s), want %s", got.Phase, got.Reason, tc.phase)
			}
		})
	}
	if got := cluster("", "synced", "", &dto.ClusterObserved{State: "Ready", Deleting: true, DeletionBlocked: "applications placed"}); got.Message != "applications placed" {
		t.Fatalf("deletion message = %q", got.Message)
	}
	if got := cluster("", "synced", "adopted", &dto.ClusterObserved{State: "Offline", LastKeepAliveTime: &beat}); got.Message != "No heartbeat since 2026-01-02 03:04:05 UTC." {
		t.Fatalf("offline message = %q", got.Message)
	}
}

func TestApplicationStatusPhases(t *testing.T) {
	yes := true
	paused := &dto.ApplicationDesired{RolloutStrategy: &dto.RolloutStrategy{Control: &dto.RolloutControl{Paused: true}}}
	suspended := &dto.ApplicationDesired{Suspend: &yes}
	healthy := &dto.ApplicationObserved{SchedulingPhase: "Scheduled", HealthPhase: "Healthy", GlobalReplicas: 2, GlobalReadyReplicas: 2}
	rollout := func(phase string) *dto.ApplicationObserved {
		return &dto.ApplicationObserved{SchedulingPhase: "Scheduled", HealthPhase: "Progressing", Clusters: []dto.ClusterApplicationStatus{{ClusterName: "east", Phase: "Progressing", Rollout: &dto.RolloutProgress{Phase: phase, CurrentStep: 1}}}}
	}
	for _, tc := range []struct {
		name     string
		record   model.ResourceRecord
		desired  *dto.ApplicationDesired
		observed *dto.ApplicationObserved
		phase    string
		reason   string
	}{
		{"deleting", model.ResourceRecord{SyncState: "deleting"}, nil, healthy, PhaseDeleting, "DeletionRequested"},
		{"unassigned", model.ResourceRecord{SyncState: "synced", State: "unassigned"}, nil, healthy, PhaseAwaitingAdoption, "FoundInEngine"},
		{"unsupported", model.ResourceRecord{SyncState: "unsupported", State: "unassigned", CapabilityError: "volumes"}, nil, healthy, PhaseUnsupported, "UnsupportedSpec"},
		{"sync failed", model.ResourceRecord{SyncState: "failed", SyncError: "boom"}, nil, healthy, PhaseFailed, "SyncFailed"},
		{"stale", model.ResourceRecord{SyncState: "stale"}, nil, nil, PhaseStale, "EngineObjectMissing"},
		{"unschedulable", model.ResourceRecord{SyncState: "synced"}, nil, &dto.ApplicationObserved{SchedulingPhase: "Pending", Conditions: []dto.Condition{{Type: "Scheduled", Status: "False", Reason: "Unschedulable", Message: "no cluster fits"}}}, PhaseUnschedulable, "Unschedulable"},
		{"invalid spec", model.ResourceRecord{SyncState: "synced"}, nil, &dto.ApplicationObserved{SchedulingPhase: "Failed"}, PhaseUnschedulable, "InvalidSpec"},
		{"partially failed", model.ResourceRecord{SyncState: "synced"}, nil, &dto.ApplicationObserved{SchedulingPhase: "Scheduled", HealthPhase: "PartiallyFailed", Clusters: []dto.ClusterApplicationStatus{{ClusterName: "east", Phase: "Healthy", Replicas: 2, ReadyReplicas: 2}, {ClusterName: "west", Phase: "Failed", Message: "Failed to apply: namespace missing"}}}, PhasePartiallyFailed, "ApplyFailed"},
		{"failed everywhere", model.ResourceRecord{SyncState: "synced"}, nil, &dto.ApplicationObserved{SchedulingPhase: "Scheduled", HealthPhase: "PartiallyFailed", Clusters: []dto.ClusterApplicationStatus{{ClusterName: "west", Phase: "Failed", Message: "Failed to apply: namespace missing"}}}, PhaseFailed, "ApplyFailed"},
		{"degraded", model.ResourceRecord{SyncState: "synced"}, nil, &dto.ApplicationObserved{SchedulingPhase: "Scheduled", HealthPhase: "Degraded", Clusters: []dto.ClusterApplicationStatus{{ClusterName: "east", Phase: "Degraded", Replicas: 2, ReadyReplicas: 1}}}, PhaseDegraded, "ReplicasUnavailable"},
		{"awaiting promotion", model.ResourceRecord{SyncState: "synced"}, &dto.ApplicationDesired{}, rollout("Paused"), PhasePaused, "AwaitingPromotion"},
		{"rollout paused", model.ResourceRecord{SyncState: "synced"}, paused, rollout("Paused"), PhasePaused, "RolloutPaused"},
		{"suspended", model.ResourceRecord{SyncState: "synced"}, suspended, healthy, PhaseSuspended, "Suspended"},
		{"applying", model.ResourceRecord{SyncState: "pending"}, nil, healthy, PhaseProgressing, "Applying"},
		{"retrying", model.ResourceRecord{SyncState: "retrying", SyncError: "conflict"}, nil, healthy, PhaseProgressing, "RetryingApply"},
		{"not observed", model.ResourceRecord{SyncState: "synced"}, nil, nil, PhaseProgressing, "NotObserved"},
		{"scheduling", model.ResourceRecord{SyncState: "synced"}, nil, &dto.ApplicationObserved{SchedulingPhase: "Pending"}, PhaseProgressing, "Scheduling"},
		{"rolling out", model.ResourceRecord{SyncState: "synced"}, nil, rollout("Progressing"), PhaseProgressing, "RollingOut"},
		{"healthy", model.ResourceRecord{SyncState: "synced"}, nil, healthy, PhaseHealthy, ""},
		{"unknown", model.ResourceRecord{SyncState: "synced"}, nil, &dto.ApplicationObserved{SchedulingPhase: "Scheduled", HealthPhase: "Unknown"}, PhaseUnknown, "HealthUnknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.record.Kind = model.ResourceApplication
			got := resourceStatus(tc.record, dto.DesiredState{Application: tc.desired}, dto.ObservedState{Application: tc.observed})
			if got.Phase != tc.phase || got.Reason != tc.reason {
				t.Fatalf("status = %s/%s, want %s/%s", got.Phase, got.Reason, tc.phase, tc.reason)
			}
		})
	}
}

func TestWorkspaceStatusPhases(t *testing.T) {
	for _, tc := range []struct {
		name     string
		record   model.ResourceRecord
		observed *dto.WorkspaceObserved
		phase    string
	}{
		{"deleting", model.ResourceRecord{SyncState: "deleting"}, nil, PhaseDeleting},
		{"unassigned", model.ResourceRecord{SyncState: "synced", State: "unassigned"}, nil, PhaseAwaitingAdoption},
		{"failed", model.ResourceRecord{SyncState: "failed"}, nil, PhaseFailed},
		// A failed cluster is reported even though the workspace is not ready.
		{"partially failed", model.ResourceRecord{SyncState: "synced"}, &dto.WorkspaceObserved{AppliedClusters: []string{"a"}, FailedClusters: []dto.WorkspaceClusterError{{Name: "b", Message: "forbidden"}}}, PhasePartiallyFailed},
		{"applying", model.ResourceRecord{SyncState: "pending"}, &dto.WorkspaceObserved{Ready: true}, PhaseProgressing},
		{"provisioning", model.ResourceRecord{SyncState: "synced"}, &dto.WorkspaceObserved{}, PhaseProgressing},
		{"ready", model.ResourceRecord{SyncState: "synced"}, &dto.WorkspaceObserved{Ready: true}, PhaseReady},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.record.Kind = model.ResourceWorkspace
			got := resourceStatus(tc.record, dto.DesiredState{}, dto.ObservedState{Workspace: tc.observed})
			if got.Phase != tc.phase {
				t.Fatalf("phase = %s (%s), want %s", got.Phase, got.Reason, tc.phase)
			}
		})
	}
}
