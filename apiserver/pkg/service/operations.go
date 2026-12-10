package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/fize/kumquat/apiserver/pkg/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrOperationNotRetryable = errors.New("only a failed operation can be retried")
	ErrOperationSuperseded   = errors.New("the resource changed after this operation; it can no longer be retried")
	ErrOperationInProgress   = errors.New("another operation on this resource is still in progress")
)

// Types of OperationEvent, the timeline of one operation.
const (
	EventAccepted      = "accepted"
	EventStarted       = "started"
	EventAttemptFailed = "attempt-failed"
	EventSucceeded     = "succeeded"
	EventFailed        = "failed"
	EventDiscarded     = "discarded"
	EventRetried       = "retried"
)

// OperationView is an operation with who submitted it, what it changed and,
// for a single operation, its timeline.
type OperationView struct {
	model.Operation
	Actor        string                 `json:"actor"`
	ResourceName string                 `json:"resourceName"`
	ResourceKind string                 `json:"resourceKind"`
	Events       []model.OperationEvent `json:"events,omitempty"`
}

// OperationFilter narrows the operation list; empty fields match everything.
type OperationFilter struct {
	ResourceID string
	State      string
	Kind       string
	Action     string
	// Mine keeps the operations the caller submitted.
	Mine bool
}

func addOperationEvent(tx *gorm.DB, operationID, kind, message string) error {
	return tx.Create(&model.OperationEvent{OperationID: operationID, Type: kind, Message: message}).Error
}

func (s *ResourceGateway) operationViews(ctx context.Context, ops []model.Operation) ([]OperationView, error) {
	actorIDs := make([]uint, 0, len(ops))
	resourceIDs := make([]string, 0, len(ops))
	for _, op := range ops {
		actorIDs = append(actorIDs, op.ActorID)
		resourceIDs = append(resourceIDs, op.ResourceID)
	}
	names, err := s.usernamesByID(ctx, actorIDs)
	if err != nil {
		return nil, err
	}
	var records []model.ResourceRecord
	if len(resourceIDs) > 0 {
		if err := s.db.WithContext(ctx).Select("id", "kind", "name").Where("id IN ?", resourceIDs).Find(&records).Error; err != nil {
			return nil, err
		}
	}
	byID := make(map[string]model.ResourceRecord, len(records))
	for _, r := range records {
		byID[r.ID] = r
	}
	out := make([]OperationView, len(ops))
	for i, op := range ops {
		r := byID[op.ResourceID]
		actor := names[op.ActorID]
		if op.ActorID == 0 {
			// Repairs of Engine drift are queued by Kumquat itself.
			actor = "system"
		}
		out[i] = OperationView{Operation: op, Actor: actor, ResourceName: r.Name, ResourceKind: r.Kind}
	}
	return out, nil
}

// Operation returns one visible operation with its timeline. The first entry
// is its acceptance; Engine attempts follow.
func (s *ResourceGateway) Operation(ctx context.Context, id string) (*OperationView, error) {
	var op model.Operation
	if err := operationScope(s.db.WithContext(ctx), principalFrom(ctx)).Where("id = ?", id).First(&op).Error; err != nil {
		return nil, err
	}
	views, err := s.operationViews(ctx, []model.Operation{op})
	if err != nil {
		return nil, err
	}
	view := views[0]
	var events []model.OperationEvent
	if err := s.db.WithContext(ctx).Where("operation_id = ?", id).Order("created_at").Order("id").Find(&events).Error; err != nil {
		return nil, err
	}
	view.Events = append([]model.OperationEvent{{OperationID: op.ID, Type: EventAccepted, CreatedAt: op.CreatedAt}}, events...)
	return &view, nil
}

// ListOperations returns visible operations newest first. This is the
// durable history shared by Web and CLI.
func (s *ResourceGateway) ListOperations(ctx context.Context, filter OperationFilter, page, size int) ([]OperationView, int64, error) {
	query := operationScope(s.db.WithContext(ctx).Model(&model.Operation{}), principalFrom(ctx))
	if filter.ResourceID != "" {
		query = query.Where("resource_id = ?", filter.ResourceID)
	}
	if filter.State != "" {
		query = query.Where("state = ?", filter.State)
	}
	if filter.Action != "" {
		query = query.Where("action = ?", filter.Action)
	}
	if filter.Mine {
		query = query.Where("actor_id = ?", principalFrom(ctx).UserID)
	}
	if filter.Kind != "" {
		kinds := s.db.Session(&gorm.Session{NewDB: true}).Model(&model.ResourceRecord{}).Select("id").Where("kind = ?", filter.Kind)
		query = query.Where("resource_id IN (?)", kinds)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	ops := []model.Operation{}
	if err := query.Order("created_at desc").Order("id desc").Offset((page - 1) * size).Limit(size).Find(&ops).Error; err != nil {
		return nil, 0, err
	}
	views, err := s.operationViews(ctx, ops)
	if err != nil {
		return nil, 0, err
	}
	return views, total, nil
}

// RetryOperation queues a failed operation again. Only the latest desired
// revision may be retried: an older one would undo later changes, which is
// what rollback is for.
func (s *ResourceGateway) RetryOperation(ctx context.Context, id string) (*OperationView, error) {
	actor := principalFrom(ctx)
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var op model.Operation
		if err := operationScope(tx, actor).Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).First(&op).Error; err != nil {
			return err
		}
		if op.State != "failed" {
			return ErrOperationNotRetryable
		}
		var event model.OutboxEvent
		if err := tx.Where("operation_id = ?", op.ID).First(&event).Error; errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrOperationNotRetryable
		} else if err != nil {
			return err
		}
		var record model.ResourceRecord
		if err := tx.Where("id = ? AND archived_at IS NULL", event.ResourceID).First(&record).Error; errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrOperationSuperseded
		} else if err != nil {
			return err
		}
		if event.DesiredRevision != record.DesiredRevision {
			return ErrOperationSuperseded
		}
		var pending int64
		if err := tx.Model(&model.OutboxEvent{}).Where("resource_id = ? AND processed_at IS NULL AND id <> ?", record.ID, event.ID).Count(&pending).Error; err != nil {
			return err
		}
		if pending > 0 {
			return ErrOperationInProgress
		}
		syncState := "pending"
		if event.Action == "delete" {
			syncState = "deleting"
		} else if record.SyncState == "deleting" {
			return ErrOperationSuperseded
		}
		result := tx.Model(&model.ResourceRecord{}).Where("id = ? AND desired_revision = ?", record.ID, record.DesiredRevision).Update("sync_state", syncState)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrConcurrentModification
		}
		if err := tx.Model(&model.OutboxEvent{}).Where("id = ?", event.ID).Updates(map[string]any{"attempts": 0, "last_error": "", "processed_at": nil, "available_at": time.Now(), "claim_token": "", "claim_until": nil}).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.Operation{}).Where("id = ?", op.ID).Updates(map[string]any{"state": "pending", "error": ""}).Error; err != nil {
			return err
		}
		var user model.User
		if err := tx.Unscoped().Select("username").First(&user, actor.UserID).Error; err != nil {
			return err
		}
		return addOperationEvent(tx, op.ID, EventRetried, fmt.Sprintf("Retried by %s.", user.Username))
	})
	if err != nil {
		return nil, err
	}
	return s.Operation(ctx, id)
}
