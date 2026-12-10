package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/fize/kumquat/apiserver/pkg/dto"
	"github.com/fize/kumquat/apiserver/pkg/model"
	"gorm.io/gorm"
)

// Errors of the application actions. The handler maps all of them to 409: the
// request is well formed, but the resource is not in a state that allows it.
var (
	ErrNotAPIManaged     = errors.New("resource is not managed through the API; adopt it first")
	ErrScaleUnsupported  = errors.New("only Deployment, StatefulSet and ReplicaSet applications can be scaled")
	ErrNoRolloutStrategy = errors.New("application has no rollout strategy")
	ErrRolloutPaused     = errors.New("rollout is already paused")
	ErrRolloutNotPaused  = errors.New("rollout is not paused")
	ErrNothingToPromote  = errors.New("no cluster is waiting for promotion")
	ErrRevisionNotFound  = errors.New("revision not found")
	ErrRevisionIsCurrent = errors.New("revision is already the current desired state")
)

// Operation actions recorded for the application actions and rollback.
const (
	ActionScale          = "scale"
	ActionRestart        = "restart"
	ActionRolloutPause   = "rollout-pause"
	ActionRolloutResume  = "rollout-resume"
	ActionRolloutPromote = "rollout-promote"
	ActionRollback       = "rollback"
)

var scalableWorkloads = map[string]bool{"Deployment": true, "StatefulSet": true, "ReplicaSet": true}

// mutateApplication applies one application action: it changes the current
// desired state with mutate and commits the result as a new revision. A
// replayed idempotency key returns the original operation without mutating.
func (s *ResourceGateway) mutateApplication(ctx context.Context, id, action string, payload any, idempotencyKey string, mutate func(r model.ResourceRecord, desired *dto.ApplicationDesired, observed *dto.ApplicationObserved) error) (*model.Operation, error) {
	actor := principalFrom(ctx)
	route := "/api/v1/applications/" + id + "/" + action
	fingerprint := requestFingerprint(actor, route, action, id, payload)
	if idempotencyKey == "" {
		idempotencyKey = newPublicID("idem")
	} else {
		var op model.Operation
		if found, err := findIdempotent(s.db.WithContext(ctx), actor, idempotencyKey, fingerprint, &op); found || err != nil {
			return &op, err
		}
	}
	record, desired, err := s.mutableRecord(ctx, actor, id, model.ResourceApplication)
	if err != nil {
		return nil, err
	}
	var observed dto.ObservedState
	if record.ObservedJSON != "" {
		if err := json.Unmarshal([]byte(record.ObservedJSON), &observed); err != nil {
			return nil, fmt.Errorf("decode observed state: %w", err)
		}
	}
	if desired.Application == nil {
		return nil, errors.New("application has no desired state")
	}
	if err := mutate(record, desired.Application, observed.Application); err != nil {
		return nil, err
	}
	if err := validateDesired(model.ResourceApplication, desired, false); err != nil {
		return nil, err
	}
	return s.commitDesired(ctx, actor, record, &desired, action, route, fingerprint, idempotencyKey)
}

// mutableRecord loads a resource whose desired state the API owns.
func (s *ResourceGateway) mutableRecord(ctx context.Context, actor Principal, id, kind string) (model.ResourceRecord, dto.DesiredState, error) {
	var record model.ResourceRecord
	var desired dto.DesiredState
	if err := resourceActive(scopeDB(s.db.WithContext(ctx), actor)).Where("id = ? AND kind = ? AND sync_state <> ? AND state <> ?", id, kind, "deleting", "archived").First(&record).Error; err != nil {
		return record, desired, err
	}
	if record.Source != "api" || record.State == "unassigned" {
		return record, desired, ErrNotAPIManaged
	}
	if err := json.Unmarshal([]byte(record.DesiredJSON), &desired); err != nil {
		return record, desired, fmt.Errorf("decode desired state: %w", err)
	}
	return record, desired, nil
}

// ScaleApplication changes only the replica count.
func (s *ResourceGateway) ScaleApplication(ctx context.Context, id string, replicas int32, key string) (*model.Operation, error) {
	if replicas < 0 {
		return nil, errors.New("replicas must not be negative")
	}
	return s.mutateApplication(ctx, id, ActionScale, map[string]int32{"replicas": replicas}, key, func(_ model.ResourceRecord, d *dto.ApplicationDesired, _ *dto.ApplicationObserved) error {
		if !scalableWorkloads[d.Workload.Kind] {
			return ErrScaleUnsupported
		}
		d.Replicas = &replicas
		return nil
	})
}

// RestartApplication restarts every pod once by stamping the pod template.
func (s *ResourceGateway) RestartApplication(ctx context.Context, id, key string) (*model.Operation, error) {
	return s.mutateApplication(ctx, id, ActionRestart, nil, key, func(_ model.ResourceRecord, d *dto.ApplicationDesired, _ *dto.ApplicationObserved) error {
		now := time.Now().UTC().Truncate(time.Second)
		d.RestartedAt = &now
		return nil
	})
}

func rolloutControl(d *dto.ApplicationDesired) (*dto.RolloutControl, error) {
	if d.RolloutStrategy == nil {
		return nil, ErrNoRolloutStrategy
	}
	if d.RolloutStrategy.Control == nil {
		d.RolloutStrategy.Control = &dto.RolloutControl{}
	}
	return d.RolloutStrategy.Control, nil
}

// PauseRollout holds the rollout at its current step on every cluster.
func (s *ResourceGateway) PauseRollout(ctx context.Context, id, key string) (*model.Operation, error) {
	return s.mutateApplication(ctx, id, ActionRolloutPause, nil, key, func(_ model.ResourceRecord, d *dto.ApplicationDesired, _ *dto.ApplicationObserved) error {
		control, err := rolloutControl(d)
		if err != nil {
			return err
		}
		if control.Paused {
			return ErrRolloutPaused
		}
		control.Paused = true
		return nil
	})
}

// ResumeRollout continues a paused rollout.
func (s *ResourceGateway) ResumeRollout(ctx context.Context, id, key string) (*model.Operation, error) {
	return s.mutateApplication(ctx, id, ActionRolloutResume, nil, key, func(_ model.ResourceRecord, d *dto.ApplicationDesired, _ *dto.ApplicationObserved) error {
		control, err := rolloutControl(d)
		if err != nil {
			return err
		}
		if !control.Paused {
			return ErrRolloutNotPaused
		}
		control.Paused = false
		if control.ApprovedStep == nil {
			d.RolloutStrategy.Control = nil
		}
		return nil
	})
}

// PromoteRollout approves the step each cluster waits at. Steps are counted
// from zero; approvedStep n lets steps before n proceed past their pause.
func (s *ResourceGateway) PromoteRollout(ctx context.Context, id, key string) (*model.Operation, error) {
	return s.mutateApplication(ctx, id, ActionRolloutPromote, nil, key, func(_ model.ResourceRecord, d *dto.ApplicationDesired, o *dto.ApplicationObserved) error {
		control, err := rolloutControl(d)
		if err != nil {
			return err
		}
		var next int32
		waiting := false
		if o != nil {
			for _, c := range o.Clusters {
				if c.Rollout != nil && c.Rollout.Phase == "Paused" && c.Rollout.CurrentStep+1 > next {
					next = c.Rollout.CurrentStep + 1
					waiting = true
				}
			}
		}
		if !waiting {
			return ErrNothingToPromote
		}
		if control.ApprovedStep != nil && *control.ApprovedStep >= next {
			return ErrNothingToPromote
		}
		control.ApprovedStep = &next
		return nil
	})
}

// RevisionView is one entry of a resource's desired state history.
type RevisionView struct {
	Revision    uint64           `json:"revision"`
	Action      string           `json:"action"`
	Actor       string           `json:"actor"`
	OperationID string           `json:"operationId,omitempty"`
	CreatedAt   time.Time        `json:"createdAt"`
	Current     bool             `json:"current"`
	Desired     dto.DesiredState `json:"desired"`
}

// Revisions lists a resource's desired state history, newest first.
func (s *ResourceGateway) Revisions(ctx context.Context, id, kind string, page, size int) ([]RevisionView, int64, error) {
	actor := principalFrom(ctx)
	var record model.ResourceRecord
	if err := resourceActive(scopeDB(s.db.WithContext(ctx), actor)).Where("id = ? AND kind = ?", id, kind).First(&record).Error; err != nil {
		return nil, 0, err
	}
	query := s.db.WithContext(ctx).Model(&model.ResourceRevision{}).Where("resource_id = ?", id)
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []model.ResourceRevision
	if err := query.Order("revision desc").Offset((page - 1) * size).Limit(size).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	names, err := s.usernames(ctx, rows)
	if err != nil {
		return nil, 0, err
	}
	out := make([]RevisionView, len(rows))
	for i, row := range rows {
		view, err := recordView(model.ResourceRecord{Kind: kind, DesiredJSON: row.DesiredJSON})
		if err != nil {
			return nil, 0, err
		}
		out[i] = RevisionView{Revision: row.Revision, Action: row.Action, Actor: names[row.ActorID], OperationID: row.OperationID, CreatedAt: row.CreatedAt, Current: row.Revision == record.DesiredRevision, Desired: view.Desired}
	}
	return out, total, nil
}

func (s *ResourceGateway) usernames(ctx context.Context, rows []model.ResourceRevision) (map[uint]string, error) {
	ids := make([]uint, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ActorID)
	}
	return s.usernamesByID(ctx, ids)
}

func (s *ResourceGateway) usernamesByID(ctx context.Context, ids []uint) (map[uint]string, error) {
	names := map[uint]string{}
	if len(ids) == 0 {
		return names, nil
	}
	var users []model.User
	if err := s.db.WithContext(ctx).Unscoped().Select("id", "username").Where("id IN ?", ids).Find(&users).Error; err != nil {
		return nil, err
	}
	for _, u := range users {
		names[u.ID] = u.Username
	}
	return names, nil
}

// Rollback makes an earlier revision's desired state the next revision. The
// rollout control and restart time stay as they are: they belong to the
// actions, not to the configuration being restored.
func (s *ResourceGateway) Rollback(ctx context.Context, id, kind string, revision uint64, key string) (*model.Operation, error) {
	actor := principalFrom(ctx)
	route := "/api/v1/" + kind + "s/" + id + "/rollback"
	fingerprint := requestFingerprint(actor, route, ActionRollback, id, map[string]uint64{"revision": revision})
	if key == "" {
		key = newPublicID("idem")
	} else {
		var op model.Operation
		if found, err := findIdempotent(s.db.WithContext(ctx), actor, key, fingerprint, &op); found || err != nil {
			return &op, err
		}
	}
	record, _, err := s.mutableRecord(ctx, actor, id, kind)
	if err != nil {
		return nil, err
	}
	if revision == record.DesiredRevision {
		return nil, ErrRevisionIsCurrent
	}
	var row model.ResourceRevision
	if err := s.db.WithContext(ctx).Where("resource_id = ? AND revision = ?", id, revision).First(&row).Error; errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrRevisionNotFound
	} else if err != nil {
		return nil, err
	}
	var target dto.DesiredState
	if err := json.Unmarshal([]byte(row.DesiredJSON), &target); err != nil {
		return nil, fmt.Errorf("decode revision %d: %w", revision, err)
	}
	if err := validateDesired(kind, target, false); err != nil {
		return nil, fmt.Errorf("revision %d is no longer valid: %w", revision, err)
	}
	switch kind {
	case model.ResourceApplication:
		if err := carryOverActions(record, target.Application); err != nil {
			return nil, err
		}
	case model.ResourceWorkspace:
		if err := s.checkNamespaceChange(ctx, record, target); err != nil {
			return nil, err
		}
	}
	return s.commitDesired(ctx, actor, record, &target, ActionRollback, route, fingerprint, key)
}
