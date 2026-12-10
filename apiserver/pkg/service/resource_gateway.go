package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/fize/kumquat/apiserver/pkg/dto"
	"github.com/fize/kumquat/apiserver/pkg/model"
	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	storagev1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	workspacev1alpha1 "github.com/fize/kumquat/engine/pkg/apis/workspace/v1alpha1"
	enginelabels "github.com/fize/kumquat/engine/pkg/util/labels"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var ErrParentImmutable = errors.New("parent association is immutable")
var ErrWorkspaceNamespaceInUse = errors.New("workspace namespace is immutable while applications exist")
var ErrForbidden = errors.New("resource is outside the actor scope")
var ErrIdempotencyConflict = errors.New("idempotency key was already used for a different request")
var ErrResourceArchived = errors.New("resource is archived")
var ErrConcurrentModification = errors.New("resource changed concurrently; retry with a new idempotency key")
var ErrParentUnavailable = errors.New("parent workspace is not active")

type Principal struct {
	UserID         uint
	RoleID         uint
	RoleName       string
	ModulePublicID string
	Admin          bool
}

type principalContextKey struct{}

func ContextWithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalContextKey{}, p)
}

// RequestPrincipal returns the principal attached by the HTTP principal
// middleware. Unlike PrincipalFromContext it never falls back to the trusted
// internal principal, so authorization code fails closed.
func RequestPrincipal(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalContextKey{}).(Principal)
	return p, ok
}

// ErrUnknownUser means the token's subject no longer exists.
var ErrUnknownUser = errors.New("authenticated user no longer exists")

// ErrUserDisabled means the token's subject was disabled after signing in.
var ErrUserDisabled = errors.New("user is disabled")

// PrincipalForUser derives role and scope from durable user/module records.
// HTTP handlers must use this rather than accepting ownership fields from
// clients or trusting token claims.
func (s *ResourceGateway) PrincipalForUser(ctx context.Context, userPublicID string) (Principal, error) {
	var user model.User
	if err := s.db.WithContext(ctx).Preload("Role").Preload("Module").Where("public_id = ?", userPublicID).First(&user).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return Principal{}, ErrUnknownUser
		}
		return Principal{}, err
	}
	if user.Disabled {
		return Principal{}, ErrUserDisabled
	}
	p := Principal{UserID: user.ID, RoleID: user.RoleID, RoleName: user.Role.Name, Admin: user.Role.Name == model.RoleAdmin}
	if p.Admin {
		return p, nil
	}
	if user.ModuleID == nil || user.Module == nil || user.Module.PublicID == "" {
		return Principal{}, ErrForbidden
	}
	p.ModulePublicID = user.Module.PublicID
	return p, nil
}

// PrincipalFromContext returns the server-derived business principal. Callers
// must never synthesize this value from request parameters.
func PrincipalFromContext(ctx context.Context) Principal {
	if p, ok := ctx.Value(principalContextKey{}).(Principal); ok {
		return p
	}
	// Background controller/tests are trusted internal callers. Northbound
	// requests always pass through the authenticated handler context.
	return Principal{Admin: true, RoleName: model.RoleAdmin}
}

func principalFrom(ctx context.Context) Principal { return PrincipalFromContext(ctx) }

func scopedModuleIDs(db *gorm.DB, p Principal) ([]uint, error) {
	var root model.Module
	query := db.Session(&gorm.Session{NewDB: true})
	if err := query.Where("public_id = ?", p.ModulePublicID).First(&root).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return descendantModuleIDs(db.Session(&gorm.Session{NewDB: true}), root.ID)
}

func scopeDB(db *gorm.DB, p Principal) *gorm.DB {
	if p.Admin {
		return db
	}
	ids, err := scopedModuleIDs(db, p)
	if err != nil {
		db.AddError(err)
		return db
	}
	subquery := db.Session(&gorm.Session{NewDB: true}).Model(&model.Module{}).Select("public_id").Where("id IN ?", ids)
	return db.Where("module_public_id IN (?)", subquery)
}

func resourceActive(db *gorm.DB) *gorm.DB { return db.Where("archived_at IS NULL") }

func requestFingerprint(actor Principal, route, action, target string, payload any) string {
	b, _ := json.Marshal(payload)
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d\x00%s\x00%s\x00%s\x00%s", actor.UserID, route, action, target, b)))
	return hex.EncodeToString(sum[:])
}

func desiredDigest(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func activeIdentity(kind, name, namespace string) string {
	if kind == model.ResourceApplication {
		return kind + ":" + namespace + ":" + name
	}
	if kind == model.ResourceWorkspace {
		return kind + ":namespace:" + namespace
	}
	return kind + ":" + name
}

type ResourceInput struct {
	Name        string           `json:"name"`
	ProjectID   string           `json:"projectId,omitempty"`
	WorkspaceID string           `json:"workspaceId,omitempty"`
	Desired     dto.DesiredState `json:"desired" binding:"required"`
}

type ResourceGateway struct {
	db            *gorm.DB
	k8s           client.Client
	mu            sync.RWMutex
	reconcileMu   sync.Mutex
	workerStarted bool
	workerContext context.Context
	lastLoopError error
	// engineNamespace holds Engine's cluster credential Secrets.
	engineNamespace string
	// probeCluster checks registration credentials; tests replace it.
	probeCluster func(context.Context, *rest.Config) error
}

func NewResourceGateway(db *gorm.DB, k8s client.Client) *ResourceGateway {
	return &ResourceGateway{db: db, k8s: k8s}
}

func newPublicID(prefix string) string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return prefix + "_" + hex.EncodeToString(b)
}

func (s *ResourceGateway) Create(ctx context.Context, kind string, in ResourceInput, idempotencyKey string) (*model.Operation, error) {
	actor := principalFrom(ctx)
	if in.Name == "" {
		return nil, errors.New("name is required")
	}
	if err := validateDesired(kind, in.Desired, false); err != nil {
		return nil, err
	}
	desired, err := json.Marshal(in.Desired)
	if err != nil {
		return nil, fmt.Errorf("encode desired state: %w", err)
	}
	if idempotencyKey == "" {
		idempotencyKey = newPublicID("idem")
	}
	route := "/api/v1/" + kind + "s"
	fingerprint := requestFingerprint(actor, route, "create", "", in)
	var result model.Operation
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if found, e := findIdempotent(tx, actor, idempotencyKey, fingerprint, &result); found || e != nil {
			return e
		}
		record := model.ResourceRecord{ID: newPublicID(kind), Kind: kind, Name: in.Name, EngineName: in.Name, DesiredJSON: string(desired), DesiredHash: desiredDigest(string(desired)), DesiredRevision: 1, SyncState: "pending", Source: "api"}
		switch kind {
		case model.ResourceWorkspace:
			if in.ProjectID == "" {
				return errors.New("projectId is required")
			}
			var project model.Project
			query := tx.Preload("Module").Where("projects.public_id = ?", in.ProjectID)
			if !actor.Admin {
				ids, scopeErr := scopedModuleIDs(tx, actor)
				if scopeErr != nil {
					return scopeErr
				}
				query = query.Where("projects.module_id IN ?", ids)
			}
			if err := query.First(&project).Error; errors.Is(err, gorm.ErrRecordNotFound) {
				return errors.New("project not found")
			} else if err != nil {
				return err
			}
			record.ProjectID = &project.ID
			record.ModuleID = &project.ModuleID
			record.ProjectPublicID = project.PublicID
			record.ModulePublicID = project.Module.PublicID
			record.ParentID = project.PublicID
			namespace := in.Name
			if in.Desired.Workspace != nil && in.Desired.Workspace.Namespace != "" {
				namespace = in.Desired.Workspace.Namespace
			}
			record.EngineNamespace = namespace
		case model.ResourceApplication:
			if in.WorkspaceID == "" {
				return errors.New("workspaceId is required")
			}
			var parent model.ResourceRecord
			query := resourceActive(scopeDB(tx, actor)).Where("id = ? AND kind = ? AND sync_state <> ? AND state <> ?", in.WorkspaceID, model.ResourceWorkspace, "deleting", "archived")
			if err := query.First(&parent).Error; err != nil {
				return errors.New("workspace not found")
			}
			namespace, err := effectiveWorkspaceNamespace(parent)
			if err != nil {
				return err
			}
			record.ParentID = parent.ID
			record.ProjectID = parent.ProjectID
			record.ModuleID = parent.ModuleID
			record.ProjectPublicID = parent.ProjectPublicID
			record.ModulePublicID = parent.ModulePublicID
			record.EngineNamespace = namespace
		default:
			return fmt.Errorf("unsupported resource kind %q", kind)
		}
		key := activeIdentity(kind, record.EngineName, record.EngineNamespace)
		record.ActiveKey = &key
		if err := tx.Create(&record).Error; err != nil {
			return err
		}
		result = model.Operation{ID: newPublicID("op"), IdempotencyKey: idempotencyKey, ActorID: actor.UserID, ModulePublicID: record.ModulePublicID, Route: route, Fingerprint: fingerprint, ResourceID: record.ID, Action: "apply", State: "pending"}
		if err := tx.Create(&result).Error; err != nil {
			return err
		}
		if err := recordRevision(tx, record, "create", actor.UserID, result.ID); err != nil {
			return err
		}
		return tx.Create(&model.OutboxEvent{ID: newPublicID("evt"), OperationID: result.ID, ResourceID: record.ID, Action: "apply", DesiredRevision: record.DesiredRevision, AvailableAt: time.Now()}).Error
	})
	if err != nil && isUniqueConflict(err) {
		if found, replayErr := findIdempotent(s.db.WithContext(ctx), actor, idempotencyKey, fingerprint, &result); found || replayErr != nil {
			return &result, replayErr
		}
	}
	return &result, err
}

func findIdempotent(db *gorm.DB, actor Principal, key, fingerprint string, op *model.Operation) (bool, error) {
	err := db.Where("actor_id = ? AND idempotency_key = ?", actor.UserID, key).First(op).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !actor.Admin {
		var scoped model.Operation
		if err := operationScope(db.Session(&gorm.Session{NewDB: true}), actor).Where("id = ? AND actor_id = ?", op.ID, actor.UserID).First(&scoped).Error; err != nil {
			*op = model.Operation{}
			return true, err
		}
	}
	if op.Fingerprint != fingerprint {
		return true, ErrIdempotencyConflict
	}
	return true, nil
}

func isUniqueConflict(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "unique constraint") || strings.Contains(s, "duplicate key")
}

func (s *ResourceGateway) Update(ctx context.Context, id, kind string, in ResourceInput, idempotencyKey string) (*model.Operation, error) {
	actor := principalFrom(ctx)
	var record model.ResourceRecord
	if err := resourceActive(scopeDB(s.db.WithContext(ctx), actor)).Where("id = ? AND kind = ? AND sync_state <> ? AND state <> ?", id, kind, "deleting", "archived").First(&record).Error; err != nil {
		return nil, err
	}
	expectedParent := in.WorkspaceID
	if kind == model.ResourceWorkspace {
		expectedParent = in.ProjectID
	}
	if expectedParent != "" && expectedParent != record.ParentID {
		return nil, ErrParentImmutable
	}
	if err := validateDesired(kind, in.Desired, true); err != nil {
		return nil, err
	}
	if in.Name != "" && in.Name != record.Name {
		return nil, errors.New("resource name is immutable")
	}
	if kind == model.ResourceWorkspace && hasDesired(in.Desired) {
		if err := s.checkNamespaceChange(ctx, record, in.Desired); err != nil {
			return nil, err
		}
	}
	if idempotencyKey == "" {
		idempotencyKey = newPublicID("idem")
	}
	route := "/api/v1/" + kind + "s/" + id
	fingerprint := requestFingerprint(actor, route, "update", id, in)
	if kind == model.ResourceApplication && in.Desired.Application != nil {
		if err := carryOverActions(record, in.Desired.Application); err != nil {
			return nil, err
		}
	}
	var desired *dto.DesiredState
	if hasDesired(in.Desired) {
		desired = &in.Desired
	}
	return s.commitDesired(ctx, actor, record, desired, "apply", route, fingerprint, idempotencyKey)
}

// checkNamespaceChange refuses to move a workspace that still holds
// applications to another namespace.
func (s *ResourceGateway) checkNamespaceChange(ctx context.Context, record model.ResourceRecord, next dto.DesiredState) error {
	currentNamespace, err := effectiveWorkspaceNamespace(record)
	if err != nil {
		return err
	}
	candidate := record
	encoded, err := json.Marshal(next)
	if err != nil {
		return err
	}
	candidate.DesiredJSON = string(encoded)
	newNamespace, err := effectiveWorkspaceNamespace(candidate)
	if err != nil {
		return err
	}
	if currentNamespace == newNamespace {
		return nil
	}
	var children int64
	if err := s.db.WithContext(ctx).Model(&model.ResourceRecord{}).Where("parent_id = ? AND kind = ? AND archived_at IS NULL", record.ID, model.ResourceApplication).Count(&children).Error; err != nil {
		return err
	}
	if children > 0 {
		return ErrWorkspaceNamespaceInUse
	}
	return nil
}

// commitDesired stores desired as the next revision of record, or re-applies
// the current one when desired is nil, and queues it for Engine. The record
// must still be at the revision it was read at; action names the operation.
func (s *ResourceGateway) commitDesired(ctx context.Context, actor Principal, record model.ResourceRecord, desired *dto.DesiredState, action, route, fingerprint, idempotencyKey string) (*model.Operation, error) {
	kind := record.Kind
	var op model.Operation
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if found, e := findIdempotent(tx, actor, idempotencyKey, fingerprint, &op); found || e != nil {
			return e
		}
		previousRevision := record.DesiredRevision
		if desired != nil {
			encoded, marshalErr := json.Marshal(desired)
			if marshalErr != nil {
				return marshalErr
			}
			record.DesiredJSON = string(encoded)
			record.DesiredHash = desiredDigest(string(encoded))
			record.DesiredRevision++
		}
		updates := map[string]any{"desired_json": record.DesiredJSON, "desired_hash": record.DesiredHash, "desired_revision": record.DesiredRevision, "sync_state": "pending"}
		if kind == model.ResourceWorkspace && desired != nil {
			namespace, e := effectiveWorkspaceNamespace(record)
			if e != nil {
				return e
			}
			key := activeIdentity(kind, record.EngineName, namespace)
			updates["engine_namespace"] = namespace
			updates["active_key"] = key
		}
		result := scopeDB(tx.Model(&model.ResourceRecord{}), actor).Where("id = ? AND archived_at IS NULL AND desired_revision = ? AND sync_state <> ? AND state <> ?", record.ID, previousRevision, "deleting", "archived").Updates(updates)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrConcurrentModification
		}
		op = model.Operation{ID: newPublicID("op"), IdempotencyKey: idempotencyKey, ActorID: actor.UserID, ModulePublicID: record.ModulePublicID, Route: route, Fingerprint: fingerprint, ResourceID: record.ID, Action: action, State: "pending"}
		if err := tx.Create(&op).Error; err != nil {
			return err
		}
		if desired != nil {
			if err := recordRevision(tx, record, action, actor.UserID, op.ID); err != nil {
				return err
			}
		}
		return tx.Create(&model.OutboxEvent{ID: newPublicID("evt"), OperationID: op.ID, ResourceID: record.ID, Action: "apply", DesiredRevision: record.DesiredRevision, AvailableAt: time.Now()}).Error
	})
	if err != nil && isUniqueConflict(err) {
		if found, replayErr := findIdempotent(s.db.WithContext(ctx), actor, idempotencyKey, fingerprint, &op); found || replayErr != nil {
			return &op, replayErr
		}
	}
	return &op, err
}

// recordRevision keeps the record's current desired state in its history.
func recordRevision(tx *gorm.DB, record model.ResourceRecord, action string, actorID uint, operationID string) error {
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.ResourceRevision{ResourceID: record.ID, Revision: record.DesiredRevision, Action: action, ActorID: actorID, OperationID: operationID, DesiredJSON: record.DesiredJSON}).Error
}

func (s *ResourceGateway) Delete(ctx context.Context, id, kind, idempotencyKey string) (*model.Operation, error) {
	actor := principalFrom(ctx)
	if idempotencyKey == "" {
		idempotencyKey = newPublicID("idem")
	}
	route := "/api/v1/" + kind + "s/" + id
	fingerprint := requestFingerprint(actor, route, "delete", id, nil)
	var op model.Operation
	if kind == model.ResourceCluster {
		if found, e := findIdempotent(s.db.WithContext(ctx), actor, idempotencyKey, fingerprint, &op); found || e != nil {
			return &op, e
		}
		if err := s.checkClusterDeletable(ctx, id); err != nil {
			return nil, err
		}
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if found, e := findIdempotent(tx, actor, idempotencyKey, fingerprint, &op); found || e != nil {
			return e
		}
		var record model.ResourceRecord
		if err := resourceActive(kindScope(tx, actor, kind)).Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND kind = ?", id, kind).First(&record).Error; err != nil {
			return err
		}
		var children int64
		if err := resourceActive(tx.Model(&model.ResourceRecord{})).Where("parent_id = ?", id).Count(&children).Error; err != nil {
			return err
		}
		if children > 0 {
			return errors.New("cannot delete resource with children")
		}
		record.SyncState = "deleting"
		result := tx.Model(&model.ResourceRecord{}).Where("id = ? AND archived_at IS NULL AND desired_revision = ? AND sync_state <> ?", id, record.DesiredRevision, "deleting").Update("sync_state", "deleting")
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrConcurrentModification
		}
		op = model.Operation{ID: newPublicID("op"), IdempotencyKey: idempotencyKey, ActorID: actor.UserID, ModulePublicID: record.ModulePublicID, Route: route, Fingerprint: fingerprint, ResourceID: id, Action: "delete", State: "pending"}
		if err := tx.Create(&op).Error; err != nil {
			return err
		}
		return tx.Create(&model.OutboxEvent{ID: newPublicID("evt"), OperationID: op.ID, ResourceID: id, Action: "delete", DesiredRevision: record.DesiredRevision, AvailableAt: time.Now()}).Error
	})
	if err != nil && isUniqueConflict(err) {
		if found, replayErr := findIdempotent(s.db.WithContext(ctx), actor, idempotencyKey, fingerprint, &op); found || replayErr != nil {
			return &op, replayErr
		}
	}
	return &op, err
}

func recordView(r model.ResourceRecord) (dto.ResourceView, error) {
	var desired dto.DesiredState
	if r.DesiredJSON != "" {
		if err := json.Unmarshal([]byte(r.DesiredJSON), &desired); err != nil {
			return dto.ResourceView{}, fmt.Errorf("decode desired projection: %w", err)
		}
	}
	if desired.Application != nil {
		for i := range desired.Application.Template.Containers {
			for j := range desired.Application.Template.Containers[i].Env {
				desired.Application.Template.Containers[i].Env[j].Value = ""
			}
		}
		for i := range desired.Application.Overrides {
			for j := range desired.Application.Overrides[i].Env {
				desired.Application.Overrides[i].Env[j].Value = ""
			}
		}
	}
	var observed dto.ObservedState
	if r.ObservedJSON != "" {
		if err := json.Unmarshal([]byte(r.ObservedJSON), &observed); err != nil {
			return dto.ResourceView{}, fmt.Errorf("decode observed projection: %w", err)
		}
	}
	return dto.ResourceView{ID: r.ID, Kind: r.Kind, Name: r.Name, ParentID: r.ParentID, ProjectID: r.ProjectPublicID, ModuleID: r.ModulePublicID, Desired: desired, Observed: observed, ObservedAt: r.ObservedAt, SyncState: r.SyncState, Source: r.Source, State: r.State, Status: resourceStatus(r, desired, observed), Revision: r.DesiredRevision}, nil
}

// kindScope applies module scope to business resources. Clusters are shared
// infrastructure outside the module tree; the cluster permission gates them.
func kindScope(db *gorm.DB, actor Principal, kind string) *gorm.DB {
	if kind == model.ResourceCluster {
		return db
	}
	return scopeDB(db, actor)
}

func (s *ResourceGateway) Get(ctx context.Context, id, kind string) (*dto.ResourceView, error) {
	actor := principalFrom(ctx)
	var r model.ResourceRecord
	if err := resourceActive(kindScope(s.db.WithContext(ctx), actor, kind)).Where("id = ? AND kind = ?", id, kind).First(&r).Error; err != nil {
		return nil, err
	}
	v, err := recordView(r)
	if err != nil {
		return nil, err
	}
	return &v, nil
}
func (s *ResourceGateway) List(ctx context.Context, kind string) ([]dto.ResourceView, error) {
	actor := principalFrom(ctx)
	var rs []model.ResourceRecord
	query := resourceActive(kindScope(s.db.WithContext(ctx), actor, kind)).Where("kind = ?", kind)
	if err := query.Order("created_at desc").Find(&rs).Error; err != nil {
		return nil, err
	}
	out := make([]dto.ResourceView, len(rs))
	for i := range rs {
		view, err := recordView(rs[i])
		if err != nil {
			return nil, err
		}
		out[i] = view
	}
	return out, nil
}

// operationScope limits non-admin callers to operations on resources inside
// their module subtree (whoever submitted them), plus their own operations on
// module-less resources such as clusters. Operations carry no request body, so
// this exposes nothing beyond the resources the caller can already read.
func operationScope(db *gorm.DB, actor Principal) *gorm.DB {
	if actor.Admin {
		return db
	}
	ids, err := scopedModuleIDs(db, actor)
	if err != nil {
		db.AddError(err)
		return db
	}
	modules := db.Session(&gorm.Session{NewDB: true}).Model(&model.Module{}).Select("public_id").Where("id IN ?", ids)
	return db.Where("module_public_id IN (?) OR (module_public_id = '' AND actor_id = ?)", modules, actor.UserID)
}

// AdoptCluster accepts an Edge cluster its agent registered. Engine starts
// taking its heartbeats and scheduling onto it once spec.adopted is set.
func (s *ResourceGateway) AdoptCluster(ctx context.Context, id, key string) (*model.Operation, error) {
	// Authorization is the cluster:write permission checked by the route.
	actor := principalFrom(ctx)
	if key == "" {
		key = newPublicID("idem")
	}
	route := "/api/v1/clusters/" + id + "/adopt"
	fingerprint := requestFingerprint(actor, route, "adopt", id, nil)
	var op model.Operation
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if found, e := findIdempotent(tx, actor, key, fingerprint, &op); found || e != nil {
			return e
		}
		var r model.ResourceRecord
		if err := resourceActive(tx).Where("id = ? AND kind = ?", id, model.ResourceCluster).First(&r).Error; err != nil {
			return err
		}
		if r.State != "discovered" {
			return ErrClusterNotAwaitingAdoption
		}
		result := tx.Model(&model.ResourceRecord{}).Where("id = ? AND state = ? AND archived_at IS NULL", r.ID, "discovered").Updates(map[string]any{"state": "adopting", "sync_state": "pending"})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrConcurrentModification
		}
		op = model.Operation{ID: newPublicID("op"), IdempotencyKey: key, ActorID: actor.UserID, Route: route, Fingerprint: fingerprint, ResourceID: id, Action: "adopt", State: "pending"}
		if err := tx.Create(&op).Error; err != nil {
			return err
		}
		return tx.Create(&model.OutboxEvent{ID: newPublicID("evt"), OperationID: op.ID, ResourceID: id, Action: "adopt", DesiredRevision: r.DesiredRevision, AvailableAt: time.Now()}).Error
	})
	if err != nil && isUniqueConflict(err) {
		if found, replayErr := findIdempotent(s.db.WithContext(ctx), actor, key, fingerprint, &op); found || replayErr != nil {
			return &op, replayErr
		}
	}
	return &op, err
}

// AdoptExisting performs the one-time assignment of a discovered Engine
// object. Once assigned, ParentID remains immutable; this is not a transfer.
func (s *ResourceGateway) AdoptExisting(ctx context.Context, id, kind string, in ResourceInput, key string) (*model.Operation, error) {
	actor := principalFrom(ctx)
	// Scope rule, not a role shortcut: unassigned objects belong to no module,
	// so only an unscoped principal can see them. Letting a scoped principal
	// claim them would pull another tenant's workload into its own module.
	if !actor.Admin {
		return nil, ErrForbidden
	}
	if kind != model.ResourceWorkspace && kind != model.ResourceApplication {
		return nil, errors.New("only discovered workspaces and applications can be adopted")
	}
	if key == "" {
		key = newPublicID("idem")
	}
	route := "/api/v1/" + kind + "s/" + id + "/adopt-existing"
	fingerprint := requestFingerprint(actor, route, "adopt", id, in)
	var op model.Operation
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if found, e := findIdempotent(tx, actor, key, fingerprint, &op); found || e != nil {
			return e
		}
		var r model.ResourceRecord
		if err := resourceActive(tx).Where("id = ? AND kind = ? AND state = ? AND source = ?", id, kind, "unassigned", "engine").First(&r).Error; err != nil {
			return err
		}
		if r.CapabilityError != "" {
			return fmt.Errorf("unsupported Engine application cannot be adopted without loss: %s", r.CapabilityError)
		}
		updates := map[string]any{"sync_state": "pending", "state": "adopting", "source": "api"}
		if kind == model.ResourceWorkspace {
			if in.ProjectID == "" {
				return errors.New("projectId is required")
			}
			var p model.Project
			if err := tx.Preload("Module").Where("public_id = ?", in.ProjectID).First(&p).Error; err != nil {
				return errors.New("project not found")
			}
			updates["parent_id"], updates["project_id"], updates["module_id"], updates["project_public_id"], updates["module_public_id"] = p.PublicID, p.ID, p.ModuleID, p.PublicID, p.Module.PublicID
			r.ModulePublicID = p.Module.PublicID
		} else {
			if in.WorkspaceID == "" {
				return errors.New("workspaceId is required")
			}
			var parent model.ResourceRecord
			parentQuery := resourceActive(tx).Clauses(clause.Locking{Strength: "UPDATE"}).Where(
				"id = ? AND kind = ? AND sync_state <> ? AND state NOT IN ?",
				in.WorkspaceID, model.ResourceWorkspace, "deleting", []string{"unassigned", "archived"},
			)
			if err := parentQuery.First(&parent).Error; errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrParentUnavailable
			} else if err != nil {
				return err
			}
			namespace, e := effectiveWorkspaceNamespace(parent)
			if e != nil {
				return e
			}
			if namespace != r.EngineNamespace {
				return errors.New("application namespace does not match workspace namespace")
			}
			updates["parent_id"], updates["project_id"], updates["module_id"], updates["project_public_id"], updates["module_public_id"] = parent.ID, parent.ProjectID, parent.ModuleID, parent.ProjectPublicID, parent.ModulePublicID
			r.ModulePublicID = parent.ModulePublicID
		}
		adoptionQuery := tx.Model(&model.ResourceRecord{}).Where("id = ? AND state = ? AND parent_id = ''", r.ID, "unassigned")
		// Application adoption already selected the active parent FOR UPDATE in
		// this transaction. That row lock keeps the lifecycle predicate true
		// until commit and avoids MySQL error 1093 (updating a table while a
		// subquery selects from the same table). The child state/empty-parent
		// predicate below still provides the compare-and-set for one-time adoption.
		result := adoptionQuery.Updates(updates)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			if kind == model.ResourceApplication {
				var activeParents int64
				if err := tx.Model(&model.ResourceRecord{}).Where(
					"id = ? AND kind = ? AND archived_at IS NULL AND sync_state <> ? AND state NOT IN ?",
					in.WorkspaceID, model.ResourceWorkspace, "deleting", []string{"unassigned", "archived"},
				).Count(&activeParents).Error; err != nil {
					return err
				}
				if activeParents != 1 {
					return ErrParentUnavailable
				}
			}
			return ErrConcurrentModification
		}
		op = model.Operation{ID: newPublicID("op"), IdempotencyKey: key, ActorID: actor.UserID, ModulePublicID: r.ModulePublicID, Route: route, Fingerprint: fingerprint, ResourceID: r.ID, Action: "adopt-existing", State: "pending"}
		if err := tx.Create(&op).Error; err != nil {
			return err
		}
		if err := recordRevision(tx, r, "adopt", actor.UserID, op.ID); err != nil {
			return err
		}
		return tx.Create(&model.OutboxEvent{ID: newPublicID("evt"), OperationID: op.ID, ResourceID: r.ID, Action: "adopt-existing", DesiredRevision: r.DesiredRevision, AvailableAt: time.Now()}).Error
	})
	if err != nil && isUniqueConflict(err) {
		if found, replayErr := findIdempotent(s.db.WithContext(ctx), actor, key, fingerprint, &op); found || replayErr != nil {
			return &op, replayErr
		}
	}
	return &op, err
}

func (s *ResourceGateway) Run(ctx context.Context) {
	if s.k8s == nil || ctx.Err() != nil {
		return
	}
	s.mu.Lock()
	s.workerStarted = true
	s.workerContext = ctx
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.workerStarted = false
		s.mu.Unlock()
	}()
	for {
		if ctx.Err() != nil {
			return
		}

		var loopErr error
		for _, work := range []func(context.Context) error{s.DiscoverClusters, s.DiscoverEngineResources, s.EnsureDesired, s.SyncObserved, s.ReconcileOne} {
			if err := work(ctx); err != nil {
				loopErr = errors.Join(loopErr, err)
			}
		}
		s.mu.Lock()
		s.lastLoopError = loopErr
		s.mu.Unlock()
		timer := time.NewTimer(2 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// EnsureDesired continuously compares the API-owned desired revision with its
// Engine projection. It creates at most one repair event per resource and
// backs off terminal failures to avoid a hot loop.
func (s *ResourceGateway) EnsureDesired(ctx context.Context) error {
	if s.k8s == nil {
		return nil
	}
	var records []model.ResourceRecord
	if err := resourceActive(s.db.WithContext(ctx)).Where("kind IN ? AND source = ? AND sync_state <> ?", []string{model.ResourceWorkspace, model.ResourceApplication, model.ResourceCluster}, "api", "deleting").Find(&records).Error; err != nil {
		return err
	}
	for i := range records {
		r := records[i]
		if r.SyncState == "failed" && time.Since(r.UpdatedAt) < 30*time.Second {
			continue
		}
		drifted, err := s.projectionDrifted(ctx, &r)
		if err != nil {
			return err
		}
		if !drifted && r.AppliedRevision >= r.DesiredRevision {
			continue
		}
		if err := s.enqueueRepair(ctx, r); err != nil {
			return err
		}
	}
	return nil
}

func (s *ResourceGateway) enqueueRepair(ctx context.Context, r model.ResourceRecord) error {
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// EnsureDesired and SyncObserved work from snapshots. Serialize repair
		// eligibility with Delete so a stale snapshot cannot enqueue work after
		// deletion, archival, or a newer desired revision has taken authority.
		var current model.ResourceRecord
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where(
			"id = ? AND desired_revision = ? AND archived_at IS NULL AND sync_state <> ? AND state <> ? AND source = ?",
			r.ID, r.DesiredRevision, "deleting", "archived", "api",
		).First(&current).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		var count int64
		if err := tx.Model(&model.OutboxEvent{}).Where("resource_id = ? AND processed_at IS NULL", current.ID).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return nil
		}
		op := model.Operation{ID: newPublicID("op"), IdempotencyKey: newPublicID("repair"), Route: "internal/reconcile", Fingerprint: current.DesiredHash, ResourceID: current.ID, Action: "apply", State: "pending", ModulePublicID: current.ModulePublicID}
		if err := tx.Create(&op).Error; err != nil {
			return err
		}
		return tx.Create(&model.OutboxEvent{ID: newPublicID("evt"), OperationID: op.ID, ResourceID: current.ID, Action: "apply", DesiredRevision: current.DesiredRevision, AvailableAt: time.Now()}).Error
	}); err != nil {
		return err
	}
	return nil
}

func (s *ResourceGateway) projectionDrifted(ctx context.Context, r *model.ResourceRecord) (bool, error) {
	if r.Kind == model.ResourceCluster {
		return s.clusterDrifted(ctx, r)
	}
	var desired dto.DesiredState
	if err := json.Unmarshal([]byte(r.DesiredJSON), &desired); err != nil {
		return false, err
	}
	switch r.Kind {
	case model.ResourceWorkspace:
		var current workspacev1alpha1.Workspace
		if err := s.k8s.Get(ctx, client.ObjectKey{Name: r.EngineName}, &current); apierrors.IsNotFound(err) {
			return true, nil
		} else if err != nil {
			return false, err
		}
		if desired.Workspace == nil {
			return false, errors.New("workspace desired state missing")
		}
		expected, err := workspaceSpec(*desired.Workspace)
		if err != nil {
			return false, err
		}
		return !apiequality.Semantic.DeepEqual(current.Spec, expected) || !businessLabelsMatch(current.Labels, s.businessLabels(r)), nil
	case model.ResourceApplication:
		var current appsv1alpha1.Application
		if err := s.k8s.Get(ctx, client.ObjectKey{Name: r.EngineName, Namespace: r.EngineNamespace}, &current); apierrors.IsNotFound(err) {
			return true, nil
		} else if err != nil {
			return false, err
		}
		if desired.Application == nil {
			return false, errors.New("application desired state missing")
		}
		expected, err := applicationSpec(*desired.Application)
		if err != nil {
			return false, err
		}
		equal, err := applicationSpecEqual(current.Spec, expected)
		if err != nil {
			return false, err
		}
		return !equal || !businessLabelsMatch(current.Labels, s.businessLabels(r)), nil
	}
	return false, nil
}

func businessLabelsMatch(current, expected map[string]string) bool {
	for key, value := range expected {
		if current[key] != value {
			return false
		}
	}
	return true
}

// DiscoverEngineResources imports pre-existing Engine objects as unassigned
// records. It deliberately does not invent Project/Module ownership; explicit
// association remains a separate administrative migration, not a transfer.
func (s *ResourceGateway) DiscoverEngineResources(ctx context.Context) error {
	if s.k8s == nil {
		return nil
	}
	var workspaces workspacev1alpha1.WorkspaceList
	if err := s.k8s.List(ctx, &workspaces); err != nil {
		return err
	}
	for i := range workspaces.Items {
		w := &workspaces.Items[i]
		// An object being deleted is on its way out, possibly by a delete
		// accepted here whose record is already archived.
		if !w.DeletionTimestamp.IsZero() {
			continue
		}
		var count int64
		if err := resourceActive(s.db.WithContext(ctx).Model(&model.ResourceRecord{})).Where("kind = ? AND engine_name = ?", model.ResourceWorkspace, w.Name).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			continue
		}
		namespace := w.Spec.Name
		if namespace == "" {
			namespace = w.Name
		}
		workspaceInput := workspaceDesired(w.Spec)
		if workspaceInput.Namespace == "" {
			workspaceInput.Namespace = namespace
		}
		desired := dto.DesiredState{Workspace: &workspaceInput}
		raw, _ := json.Marshal(desired)
		key := activeIdentity(model.ResourceWorkspace, w.Name, namespace)
		now := time.Now()
		record := model.ResourceRecord{ID: newPublicID("workspace"), Kind: model.ResourceWorkspace, Name: w.Name, EngineName: w.Name, EngineNamespace: namespace, ActiveKey: &key, DesiredJSON: string(raw), DesiredHash: desiredDigest(string(raw)), DesiredRevision: 1, AppliedRevision: 1, SyncState: "synced", Source: "engine", State: "unassigned", ObservedAt: &now}
		if err := s.db.WithContext(ctx).Create(&record).Error; err != nil && !isUniqueConflict(err) {
			return err
		}
	}
	var applications appsv1alpha1.ApplicationList
	if err := s.k8s.List(ctx, &applications); err != nil {
		return err
	}
	for i := range applications.Items {
		a := &applications.Items[i]
		if !a.DeletionTimestamp.IsZero() {
			continue
		}
		var count int64
		if err := resourceActive(s.db.WithContext(ctx).Model(&model.ResourceRecord{})).Where("kind = ? AND engine_name = ? AND engine_namespace = ?", model.ResourceApplication, a.Name, a.Namespace).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			continue
		}
		desired, adaptationErr := applicationDesired(a.Spec)
		raw := []byte("{}")
		capabilityError, syncState := "", "synced"
		if adaptationErr != nil {
			capabilityError, syncState = adaptationErr.Error(), "unsupported"
		} else {
			raw, _ = json.Marshal(dto.DesiredState{Application: &desired})
		}
		key := activeIdentity(model.ResourceApplication, a.Name, a.Namespace)
		now := time.Now()
		record := model.ResourceRecord{ID: newPublicID("application"), Kind: model.ResourceApplication, Name: a.Name, EngineName: a.Name, EngineNamespace: a.Namespace, ActiveKey: &key, DesiredJSON: string(raw), DesiredHash: desiredDigest(string(raw)), DesiredRevision: 1, AppliedRevision: 1, SyncState: syncState, Source: "engine", State: "unassigned", CapabilityError: capabilityError, ObservedAt: &now}
		if err := s.db.WithContext(ctx).Create(&record).Error; err != nil && !isUniqueConflict(err) {
			return err
		}
	}
	return nil
}

func (s *ResourceGateway) Ready(ctx context.Context) error {
	if s.k8s == nil {
		return errors.New("engine client unavailable")
	}
	if s.db == nil {
		return errors.New("database unavailable")
	}
	if sqlDB, err := s.db.DB(); err != nil {
		return err
	} else if err := sqlDB.PingContext(ctx); err != nil {
		return err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.workerStarted || (s.workerContext != nil && s.workerContext.Err() != nil) {
		return errors.New("resource worker not started")
	}
	return nil
}

// SyncObserved refreshes the read projection from Engine status. Desired state
// is never reconstructed from this data.
func (s *ResourceGateway) SyncObserved(ctx context.Context) error {
	if s.k8s == nil {
		return nil
	}
	var records []model.ResourceRecord
	if err := resourceActive(s.db.WithContext(ctx)).Where("kind IN ?", []string{model.ResourceWorkspace, model.ResourceApplication}).Find(&records).Error; err != nil {
		return err
	}
	for i := range records {
		r := &records[i]
		var observed dto.ObservedState
		switch r.Kind {
		case model.ResourceWorkspace:
			var obj workspacev1alpha1.Workspace
			if getErr := s.k8s.Get(ctx, client.ObjectKey{Name: r.EngineName}, &obj); getErr != nil {
				if apierrors.IsNotFound(getErr) {
					if err := s.markMissingAndRepair(ctx, *r); err != nil {
						return err
					}
					continue
				}
				return getErr
			}
			observed.Workspace = pointer(workspaceObserved(obj.Status))
		case model.ResourceApplication:
			var obj appsv1alpha1.Application
			if getErr := s.k8s.Get(ctx, client.ObjectKey{Name: r.EngineName, Namespace: r.EngineNamespace}, &obj); getErr != nil {
				if apierrors.IsNotFound(getErr) {
					if err := s.markMissingAndRepair(ctx, *r); err != nil {
						return err
					}
					continue
				}
				return getErr
			}
			observed.Application = pointer(applicationObserved(obj.Status))
		}
		encoded, err := json.Marshal(observed)
		if err != nil {
			return err
		}
		now := time.Now()
		if err := s.db.WithContext(ctx).Model(&model.ResourceRecord{}).Where("id = ? AND desired_revision = ? AND archived_at IS NULL", r.ID, r.DesiredRevision).Updates(map[string]any{"observed_json": string(encoded), "observed_at": &now}).Error; err != nil {
			return err
		}
	}
	return nil
}

func (s *ResourceGateway) markMissingAndRepair(ctx context.Context, r model.ResourceRecord) error {
	if r.SyncState == "deleting" {
		return nil
	}
	now := time.Now()
	// A record discovered in Engine and never adopted only mirrors the Engine
	// object; once that is gone there is nothing left to adopt or repair.
	if r.Source == "engine" && r.State == "unassigned" {
		return s.db.WithContext(ctx).Model(&model.ResourceRecord{}).Where(
			"id = ? AND state = ? AND archived_at IS NULL", r.ID, "unassigned",
		).Updates(map[string]any{"state": "archived", "archived_at": &now, "active_key": nil, "observed_json": ""}).Error
	}
	result := s.db.WithContext(ctx).Model(&model.ResourceRecord{}).Where(
		"id = ? AND desired_revision = ? AND archived_at IS NULL AND sync_state <> ? AND state <> ?",
		r.ID, r.DesiredRevision, "deleting", "archived",
	).Updates(map[string]any{"sync_state": "stale", "observed_json": "", "observed_at": &now})
	if result.Error != nil {
		return result.Error
	}
	// A stale read may no longer describe an eligible record. Do not clear its
	// current status or queue a repair when the guarded update did not apply.
	if result.RowsAffected != 1 || r.Source != "api" {
		return nil
	}
	// EnsureDesired is also called independently by the worker; enqueue here so
	// a direct SyncObserved call has the same repair semantics.
	return s.enqueueRepair(ctx, r)
}

// DiscoverClusters mirrors every Engine ManagedCluster into the cluster
// projection. Clusters without an API record are recorded as discovered with
// their source (agent or engine) and await adoption; API-registered clusters
// only get their observed state refreshed. Records of non-API clusters that
// left Engine are archived.
func (s *ResourceGateway) DiscoverClusters(ctx context.Context) error {
	if s.k8s == nil {
		return nil
	}
	var list storagev1alpha1.ManagedClusterList
	if err := s.k8s.List(ctx, &list); err != nil {
		return err
	}
	present := make([]string, 0, len(list.Items))
	for i := range list.Items {
		c := &list.Items[i]
		present = append(present, c.Name)
		observed, err := json.Marshal(dto.ObservedState{Cluster: pointer(clusterObserved(*c))})
		if err != nil {
			return err
		}
		now := time.Now()
		var r model.ResourceRecord
		err = resourceActive(s.db.WithContext(ctx)).Where("kind = ? AND engine_name = ?", model.ResourceCluster, c.Name).First(&r).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			key := activeIdentity(model.ResourceCluster, c.Name, "")
			r = model.ResourceRecord{ID: newPublicID("cluster"), Kind: model.ResourceCluster, Name: c.Name, EngineName: c.Name, ActiveKey: &key, ObservedJSON: string(observed), ObservedAt: &now, SyncState: "synced", Source: clusterSource(c), State: clusterLifecycle(c)}
			if err := s.db.WithContext(ctx).Create(&r).Error; err != nil && !isUniqueConflict(err) {
				return err
			}
			continue
		} else if err != nil {
			return err
		}
		updates := map[string]any{"observed_json": string(observed), "observed_at": &now}
		// Engine owns clusters it did not get from this API: an agent can
		// attach to a cluster declared in Engine beforehand, so the source
		// follows the current registration, and adoption follows Engine,
		// which may also have adopted the cluster directly. An adoption in
		// flight stays adopting until its operation completes.
		if r.SyncState == "deleting" {
			// Being deleted; the record only follows the observed state
			// until the cluster is gone.
		} else if r.Source != ClusterSourceAPI {
			updates["source"] = clusterSource(c)
			if lifecycle := clusterLifecycle(c); r.State != "adopting" || lifecycle != "discovered" {
				updates["state"] = lifecycle
			}
		}
		if err := s.db.WithContext(ctx).Model(&model.ResourceRecord{}).Where("id = ?", r.ID).Updates(updates).Error; err != nil {
			return err
		}
	}
	now := time.Now()
	// A cluster registered here is only archived once its deletion went
	// through; until then a vanished object is repaired.
	vanished := resourceActive(s.db.WithContext(ctx).Model(&model.ResourceRecord{})).Where("kind = ? AND (source <> ? OR sync_state = ?)", model.ResourceCluster, ClusterSourceAPI, "deleting")
	if len(present) > 0 {
		vanished = vanished.Where("engine_name NOT IN ?", present)
	}
	// Garbage collection removes the credentials of a deleted cluster
	// registered here, since the cluster owns them; this covers a Secret
	// that never got its owner.
	var unregistered []model.ResourceRecord
	if err := vanished.Session(&gorm.Session{}).Where("source = ?", ClusterSourceAPI).Find(&unregistered).Error; err != nil {
		return err
	}
	for _, r := range unregistered {
		if err := s.deleteCredentials(ctx, r.EngineName); err != nil {
			return err
		}
	}
	return vanished.Updates(map[string]any{"state": "archived", "archived_at": &now, "active_key": nil, "observed_json": ""}).Error
}

func (s *ResourceGateway) ReconcileOne(ctx context.Context) error {
	s.reconcileMu.Lock()
	defer s.reconcileMu.Unlock()
	token := newPublicID("claim")
	now := time.Now()
	var event model.OutboxEvent
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var candidate model.OutboxEvent
		// MySQL rounds stored fractional seconds to the column precision, so an
		// event queued this very millisecond can read as slightly in the future.
		due := now.Add(time.Millisecond)
		if err := tx.Where("processed_at IS NULL AND available_at <= ? AND (claim_until IS NULL OR claim_until < ?)", due, now).Order("created_at").First(&candidate).Error; err != nil {
			return err
		}
		until := now.Add(30 * time.Second)
		result := tx.Model(&model.OutboxEvent{}).Where("id = ? AND processed_at IS NULL AND (claim_until IS NULL OR claim_until < ?)", candidate.ID, now).Updates(map[string]any{"claim_token": token, "claim_until": &until})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return gorm.ErrRecordNotFound
		}
		if err := tx.First(&event, "id = ?", candidate.ID).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.Operation{}).Where("id = ? AND state IN ?", event.OperationID, []string{"pending", "retrying"}).Update("state", "running").Error; err != nil {
			return err
		}
		return addOperationEvent(tx, event.OperationID, EventStarted, fmt.Sprintf("Attempt %d of %d.", event.Attempts+1, maxOutboxAttempts))
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	var r model.ResourceRecord
	resourceQuery := s.db.WithContext(ctx).Where("id = ?", event.ResourceID)
	switch event.Action {
	case "apply", "adopt-existing":
		resourceQuery = resourceQuery.Where("archived_at IS NULL AND sync_state <> ? AND state <> ? AND source = ? AND desired_revision = ?", "deleting", "archived", "api", event.DesiredRevision)
	case "delete":
		resourceQuery = resourceQuery.Where("archived_at IS NULL AND sync_state = ? AND desired_revision = ?", "deleting", event.DesiredRevision)
	default:
		resourceQuery = resourceQuery.Where("archived_at IS NULL")
	}
	if err := resourceQuery.First(&r).Error; errors.Is(err, gorm.ErrRecordNotFound) {
		var exists int64
		if countErr := s.db.WithContext(ctx).Model(&model.ResourceRecord{}).Where("id = ?", event.ResourceID).Count(&exists).Error; countErr != nil {
			return s.failEvent(&event, countErr)
		}
		if exists == 0 {
			return s.failEvent(&event, gorm.ErrRecordNotFound)
		}
		return s.discardEvent(&event, ErrResourceArchived)
	} else if err != nil {
		return s.failEvent(&event, err)
	}
	if s.k8s == nil {
		return s.failEvent(&event, errors.New("engine client unavailable"))
	}
	err = s.project(ctx, &r, event.Action)
	now = time.Now()
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var claimed model.OutboxEvent
		if e := tx.Where("id = ? AND claim_token = ? AND processed_at IS NULL", event.ID, token).First(&claimed).Error; e != nil {
			return nil
		}
		var op model.Operation
		if e := tx.First(&op, "id = ?", event.OperationID).Error; e != nil {
			return e
		}
		eventType, eventMessage := EventSucceeded, ""
		if err != nil {
			claimed.Attempts++
			claimed.LastError = err.Error()
			op.Error = err.Error()
			eventType, eventMessage = EventAttemptFailed, err.Error()
			if claimed.Attempts >= maxOutboxAttempts {
				claimed.ProcessedAt = &now
				op.State = "failed"
				r.SyncState = "failed"
				eventType = EventFailed
			} else {
				claimed.AvailableAt = time.Now().Add(time.Duration(claimed.Attempts) * time.Second)
				op.State = "retrying"
				if event.Action == "delete" {
					// The delete event's next attempt requires the durable deleting
					// intent. Retry progress belongs to the operation, not a loss of
					// that resource lifecycle predicate.
					r.SyncState = "deleting"
				} else {
					r.SyncState = "retrying"
				}
			}
		} else {
			claimed.ProcessedAt = &now
			op.State = "succeeded"
			r.SyncState = "synced"
			if event.Action == "adopt" || event.Action == "adopt-existing" {
				r.State = "adopted"
			} else if event.Action == "delete" && r.Kind == model.ResourceCluster {
				// Engine releases the cluster once nothing depends on it;
				// discovery archives the record when it is gone.
				op.Error = ""
				r.SyncState = "deleting"
				r.State = "deleting"
			} else if event.Action == "delete" {
				op.Error = ""
				r.State = "archived"
				r.ArchivedAt = &now
				r.ActiveKey = nil
			}
		}
		claimed.ClaimToken = ""
		claimed.ClaimUntil = nil
		if e := tx.Save(&claimed).Error; e != nil {
			return e
		}
		if e := tx.Model(&model.Operation{}).Where("id = ? AND state NOT IN ?", op.ID, []string{"succeeded", "failed"}).Updates(map[string]any{"state": op.State, "error": op.Error}).Error; e != nil {
			return e
		}
		if e := addOperationEvent(tx, op.ID, eventType, eventMessage); e != nil {
			return e
		}
		updates := map[string]any{"sync_state": r.SyncState, "state": r.State, "archived_at": r.ArchivedAt, "active_key": r.ActiveKey, "sync_error": ""}
		if err != nil {
			updates["sync_error"] = err.Error()
		}
		if err == nil && (event.Action == "apply" || event.Action == "adopt-existing") {
			updates["applied_revision"] = r.DesiredRevision
		}
		query := tx.Model(&model.ResourceRecord{}).Where("id = ? AND desired_revision = ?", r.ID, r.DesiredRevision)
		if event.Action == "apply" || event.Action == "adopt-existing" {
			query = query.Where("archived_at IS NULL AND sync_state <> ? AND state <> ? AND source = ?", "deleting", "archived", "api")
		}
		return query.Updates(updates).Error
	})
}

// discardEvent terminates a stale event which is no longer allowed to mutate
// Engine. Retrying an apply after delete/archive would violate API authority.
func (s *ResourceGateway) discardEvent(e *model.OutboxEvent, cause error) error {
	now := time.Now()
	return s.db.Transaction(func(tx *gorm.DB) error {
		var claimed model.OutboxEvent
		if err := tx.Where("id = ? AND claim_token = ? AND processed_at IS NULL", e.ID, e.ClaimToken).First(&claimed).Error; errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		} else if err != nil {
			return err
		}
		claimed.ProcessedAt = &now
		claimed.LastError = cause.Error()
		claimed.ClaimToken = ""
		claimed.ClaimUntil = nil
		if err := tx.Save(&claimed).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.Operation{}).Where("id = ? AND state NOT IN ?", claimed.OperationID, []string{"succeeded", "failed"}).Updates(map[string]any{"state": "failed", "error": cause.Error()}).Error; err != nil {
			return err
		}
		return addOperationEvent(tx, claimed.OperationID, EventDiscarded, cause.Error())
	})
}
func (s *ResourceGateway) failEvent(e *model.OutboxEvent, cause error) error {
	now := time.Now()
	return s.db.Transaction(func(tx *gorm.DB) error {
		var claimed model.OutboxEvent
		if err := tx.Where("id = ? AND claim_token = ? AND processed_at IS NULL", e.ID, e.ClaimToken).First(&claimed).Error; errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		} else if err != nil {
			return err
		}
		var op model.Operation
		if err := tx.First(&op, "id = ?", claimed.OperationID).Error; err != nil {
			return err
		}
		claimed.Attempts++
		claimed.LastError = cause.Error()
		op.Error = cause.Error()
		eventType := EventAttemptFailed
		if claimed.Attempts >= maxOutboxAttempts {
			claimed.ProcessedAt = &now
			op.State = "failed"
			eventType = EventFailed
		} else {
			claimed.AvailableAt = now.Add(time.Duration(claimed.Attempts) * time.Second)
			op.State = "retrying"
		}
		claimed.ClaimToken = ""
		claimed.ClaimUntil = nil
		if err := tx.Save(&claimed).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.Operation{}).Where("id = ? AND state NOT IN ?", op.ID, []string{"succeeded", "failed"}).Updates(map[string]any{"state": op.State, "error": op.Error}).Error; err != nil {
			return err
		}
		return addOperationEvent(tx, op.ID, eventType, cause.Error())
	})
}
func (s *ResourceGateway) project(ctx context.Context, r *model.ResourceRecord, action string) error {
	if action == "adopt" {
		var c storagev1alpha1.ManagedCluster
		if err := s.k8s.Get(ctx, client.ObjectKey{Name: r.EngineName}, &c); err != nil {
			return err
		}
		if c.Spec.Adopted {
			return nil
		}
		c.Spec.Adopted = true
		return s.k8s.Update(ctx, &c)
	}
	switch r.Kind {
	case model.ResourceCluster:
		return s.projectCluster(ctx, r, action)
	case model.ResourceWorkspace:
		var obj workspacev1alpha1.Workspace
		obj.Name = r.EngineName
		if action == "delete" {
			return client.IgnoreNotFound(s.k8s.Delete(ctx, &obj))
		}
		var desired dto.DesiredState
		if err := json.Unmarshal([]byte(r.DesiredJSON), &desired); err != nil {
			return fmt.Errorf("decode workspace desired state: %w", err)
		}
		if desired.Workspace == nil {
			return errors.New("decode workspace desired state: workspace is missing")
		}
		spec, err := workspaceSpec(*desired.Workspace)
		if err != nil {
			return fmt.Errorf("adapt workspace desired state: %w", err)
		}
		obj.Spec = spec
		obj.Labels = s.businessLabels(r)
		var current workspacev1alpha1.Workspace
		err = s.k8s.Get(ctx, client.ObjectKey{Name: obj.Name}, &current)
		if client.IgnoreNotFound(err) != nil {
			return err
		}
		if err == nil {
			if apiequality.Semantic.DeepEqual(current.Spec, obj.Spec) && reflect.DeepEqual(current.Labels, obj.Labels) {
				return nil
			}
			current.Spec = obj.Spec
			current.Labels = obj.Labels
			return s.k8s.Update(ctx, &current)
		}
		return s.k8s.Create(ctx, &obj)
	case model.ResourceApplication:
		var obj appsv1alpha1.Application
		obj.Name = r.EngineName
		obj.Namespace = r.EngineNamespace
		if action == "delete" {
			return client.IgnoreNotFound(s.k8s.Delete(ctx, &obj))
		}
		var desired dto.DesiredState
		if err := json.Unmarshal([]byte(r.DesiredJSON), &desired); err != nil {
			return fmt.Errorf("decode application desired state: %w", err)
		}
		if desired.Application == nil {
			return errors.New("decode application desired state: application is missing")
		}
		spec, err := applicationSpec(*desired.Application)
		if err != nil {
			return fmt.Errorf("adapt application desired state: %w", err)
		}
		obj.Spec = spec
		obj.Labels = s.businessLabels(r)
		var current appsv1alpha1.Application
		err = s.k8s.Get(ctx, client.ObjectKey{Name: obj.Name, Namespace: obj.Namespace}, &current)
		if client.IgnoreNotFound(err) != nil {
			return err
		}
		if err == nil {
			if reflect.DeepEqual(current.Spec, obj.Spec) && reflect.DeepEqual(current.Labels, obj.Labels) {
				return nil
			}
			current.Spec = obj.Spec
			current.Labels = obj.Labels
			return s.k8s.Update(ctx, &current)
		}
		return s.k8s.Create(ctx, &obj)
	}
	return nil
}
func (s *ResourceGateway) businessLabels(r *model.ResourceRecord) map[string]string {
	m := map[string]string{enginelabels.ManagedByKey: enginelabels.ManagedByValue}
	if r.Kind == model.ResourceApplication {
		m[enginelabels.ApplicationIDKey] = r.ID
		m[enginelabels.WorkspaceIDKey] = r.ParentID
	}
	if r.Kind == model.ResourceWorkspace {
		m[enginelabels.WorkspaceIDKey] = r.ID
	}
	if r.ProjectPublicID != "" {
		m[enginelabels.ProjectIDKey] = r.ProjectPublicID
	}
	if r.ModulePublicID != "" {
		m[enginelabels.ModuleIDKey] = r.ModulePublicID
	}
	return m
}

const maxOutboxAttempts = 3

// carryOverActions keeps what the application actions own across a desired
// state update: the rollout control (pause, approved steps) and the restart
// time. A new pod template starts a new release, whose steps need approval
// again.
func carryOverActions(record model.ResourceRecord, next *dto.ApplicationDesired) error {
	var current dto.DesiredState
	if err := json.Unmarshal([]byte(record.DesiredJSON), &current); err != nil {
		return fmt.Errorf("decode application desired state: %w", err)
	}
	next.RestartedAt = nil
	if next.RolloutStrategy != nil {
		next.RolloutStrategy.Control = nil
	}
	if current.Application == nil {
		return nil
	}
	next.RestartedAt = current.Application.RestartedAt
	if next.RolloutStrategy == nil || current.Application.RolloutStrategy == nil || current.Application.RolloutStrategy.Control == nil {
		return nil
	}
	control := *current.Application.RolloutStrategy.Control
	if !reflect.DeepEqual(current.Application.Template, next.Template) {
		control.ApprovedStep = nil
	}
	if control.Paused || control.ApprovedStep != nil {
		next.RolloutStrategy.Control = &control
	}
	return nil
}

func hasDesired(in dto.DesiredState) bool {
	return in.Workspace != nil || in.Application != nil
}

func validateDesired(kind string, in dto.DesiredState, optional bool) error {
	if optional && !hasDesired(in) {
		return nil
	}
	switch kind {
	case model.ResourceWorkspace:
		if in.Workspace == nil || in.Application != nil {
			return errors.New("desired.workspace is required and must be the only desired state")
		}
		if _, err := workspaceSpec(*in.Workspace); err != nil {
			return err
		}
	case model.ResourceApplication:
		if in.Application == nil || in.Workspace != nil {
			return errors.New("desired.application is required and must be the only desired state")
		}
		if _, err := applicationSpec(*in.Application); err != nil {
			return err
		}
		for _, container := range in.Application.Template.Containers {
			if err := validateEnvironment(container.Env); err != nil {
				return err
			}
		}
		for _, override := range in.Application.Overrides {
			if err := validateEnvironment(override.Env); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("unsupported resource kind %q", kind)
	}
	return nil
}

func validateEnvironment(envs []dto.EnvironmentVariable) error {
	for _, env := range envs {
		if env.Value != "" {
			return fmt.Errorf("inline environment value for %s is forbidden; use valueFrom.secretName/key", env.Name)
		}
		if env.ValueFrom == nil || env.ValueFrom.SecretName == "" || env.ValueFrom.Key == "" {
			return fmt.Errorf("environment %s requires valueFrom.secretName and key", env.Name)
		}
	}
	return nil
}

func pointer[T any](value T) *T { return &value }

func effectiveWorkspaceNamespace(record model.ResourceRecord) (string, error) {
	var desired dto.DesiredState
	if err := json.Unmarshal([]byte(record.DesiredJSON), &desired); err != nil {
		return "", fmt.Errorf("decode workspace desired state: %w", err)
	}
	if desired.Workspace == nil {
		return "", errors.New("decode workspace desired state: workspace is missing")
	}
	if desired.Workspace.Namespace != "" {
		return desired.Workspace.Namespace, nil
	}
	return record.EngineName, nil
}
