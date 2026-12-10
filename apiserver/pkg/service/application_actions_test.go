package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/fize/kumquat/apiserver/pkg/dto"
	"github.com/fize/kumquat/apiserver/pkg/model"
	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	workspacev1alpha1 "github.com/fize/kumquat/engine/pkg/apis/workspace/v1alpha1"
	"gorm.io/gorm"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

type actionFixture struct {
	db        *gorm.DB
	gateway   *ResourceGateway
	ctx       context.Context
	workspace string
	app       string
}

func newActionFixture(t *testing.T, funcs interceptor.Funcs) actionFixture {
	t.Helper()
	db := resourceDB(t)
	role := model.Role{Name: "admin"}
	requireNoError(t, db.Create(&role).Error)
	user := model.User{Username: "alice", Email: "alice@example.com", Password: "x", RoleID: role.ID}
	requireNoError(t, db.Create(&user).Error)
	_, project := createOwnershipFixture(t, db, "team", "project")
	scheme := runtime.NewScheme()
	requireNoError(t, appsv1alpha1.AddToScheme(scheme))
	requireNoError(t, workspacev1alpha1.AddToScheme(scheme))
	k8s := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&workspacev1alpha1.Workspace{}, &appsv1alpha1.Application{}).WithInterceptorFuncs(funcs).Build()
	gateway := NewResourceGateway(db, k8s)
	ctx := ContextWithPrincipal(context.Background(), Principal{UserID: user.ID, RoleID: role.ID, Admin: true})
	ws, err := gateway.Create(ctx, model.ResourceWorkspace, ResourceInput{Name: "ws", ProjectID: project.PublicID, Desired: dto.DesiredState{Workspace: &dto.WorkspaceDesired{Namespace: "tenant"}}}, "")
	requireNoError(t, err)
	requireNoError(t, gateway.ReconcileOne(ctx))
	replicas := int32(2)
	desired := dto.DesiredState{Application: &dto.ApplicationDesired{
		Workload: dto.WorkloadRef{APIVersion: "apps/v1", Kind: "Deployment"},
		Replicas: &replicas,
		Template: dto.PodTemplate{Containers: []dto.Container{{Name: "app", Image: "nginx:1"}}},
		RolloutStrategy: &dto.RolloutStrategy{Provider: "Kumquat", Type: "Canary", Canary: &dto.CanaryStrategy{Steps: []dto.CanaryStep{
			{Replicas: intstr.FromString("50%"), Pause: &dto.RolloutPause{Manual: pointer(true)}},
			{Replicas: intstr.FromString("100%")},
		}}},
	}}
	app, err := gateway.Create(ctx, model.ResourceApplication, ResourceInput{Name: "web", WorkspaceID: ws.ResourceID, Desired: desired}, "")
	requireNoError(t, err)
	requireNoError(t, gateway.ReconcileOne(ctx))
	return actionFixture{db: db, gateway: gateway, ctx: ctx, workspace: ws.ResourceID, app: app.ResourceID}
}

func (f actionFixture) desired(t *testing.T) (model.ResourceRecord, dto.ApplicationDesired) {
	t.Helper()
	var r model.ResourceRecord
	requireNoError(t, f.db.First(&r, "id = ?", f.app).Error)
	var d dto.DesiredState
	requireNoError(t, json.Unmarshal([]byte(r.DesiredJSON), &d))
	return r, *d.Application
}

func (f actionFixture) observeRollout(t *testing.T, phase string, step int32) {
	t.Helper()
	observed, _ := json.Marshal(dto.ObservedState{Application: &dto.ApplicationObserved{SchedulingPhase: "Scheduled", Clusters: []dto.ClusterApplicationStatus{
		{ClusterName: "east", Rollout: &dto.RolloutProgress{Phase: phase, CurrentStep: step}},
		{ClusterName: "west", Rollout: &dto.RolloutProgress{Phase: phase, CurrentStep: step - 1}},
	}}})
	requireNoError(t, f.db.Model(&model.ResourceRecord{}).Where("id = ?", f.app).Update("observed_json", string(observed)).Error)
}

func TestApplicationActionsCommitRevisions(t *testing.T) {
	f := newActionFixture(t, interceptor.Funcs{})

	op, err := f.gateway.ScaleApplication(f.ctx, f.app, 5, "scale-5")
	requireNoError(t, err)
	if op.Action != ActionScale || op.State != "pending" {
		t.Fatalf("scale operation = %+v", op)
	}
	// Replaying the key returns the same operation and changes nothing.
	again, err := f.gateway.ScaleApplication(f.ctx, f.app, 5, "scale-5")
	requireNoError(t, err)
	record, desired := f.desired(t)
	if again.ID != op.ID || record.DesiredRevision != 2 || *desired.Replicas != 5 {
		t.Fatalf("replay = %s, revision %d, replicas %d", again.ID, record.DesiredRevision, *desired.Replicas)
	}
	if _, err := f.gateway.ScaleApplication(f.ctx, f.app, 6, "scale-5"); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("reused key with another payload = %v", err)
	}
	requireNoError(t, f.gateway.ReconcileOne(f.ctx))
	var app appsv1alpha1.Application
	requireNoError(t, f.gateway.k8s.Get(f.ctx, client.ObjectKey{Namespace: "tenant", Name: "web"}, &app))
	if app.Spec.Replicas == nil || *app.Spec.Replicas != 5 {
		t.Fatalf("engine replicas = %v", app.Spec.Replicas)
	}

	_, err = f.gateway.RestartApplication(f.ctx, f.app, "")
	requireNoError(t, err)
	_, desired = f.desired(t)
	if desired.RestartedAt == nil {
		t.Fatal("restart did not stamp the template")
	}
	requireNoError(t, f.gateway.ReconcileOne(f.ctx))
	requireNoError(t, f.gateway.k8s.Get(f.ctx, client.ObjectKey{Namespace: "tenant", Name: "web"}, &app))
	if !strings.Contains(string(app.Spec.Template.Raw), annotationRestartedAt) {
		t.Fatalf("engine template = %s", app.Spec.Template.Raw)
	}

	// A plain update keeps what the actions set.
	update := desired
	update.RestartedAt = nil
	update.Template.Containers[0].Image = "nginx:2"
	_, err = f.gateway.PauseRollout(f.ctx, f.app, "")
	requireNoError(t, err)
	if _, err := f.gateway.PauseRollout(f.ctx, f.app, ""); !errors.Is(err, ErrRolloutPaused) {
		t.Fatalf("second pause = %v", err)
	}
	_, err = f.gateway.Update(f.ctx, f.app, model.ResourceApplication, ResourceInput{Desired: dto.DesiredState{Application: &update}}, "")
	requireNoError(t, err)
	_, desired = f.desired(t)
	if desired.RestartedAt == nil || desired.RolloutStrategy.Control == nil || !desired.RolloutStrategy.Control.Paused {
		t.Fatalf("update dropped action state: restartedAt=%v control=%+v", desired.RestartedAt, desired.RolloutStrategy.Control)
	}
	_, err = f.gateway.ResumeRollout(f.ctx, f.app, "")
	requireNoError(t, err)
	_, desired = f.desired(t)
	if desired.RolloutStrategy.Control != nil {
		t.Fatalf("resume left control = %+v", desired.RolloutStrategy.Control)
	}
	if _, err := f.gateway.ResumeRollout(f.ctx, f.app, ""); !errors.Is(err, ErrRolloutNotPaused) {
		t.Fatalf("resume when running = %v", err)
	}

	revisions, total, err := f.gateway.Revisions(f.ctx, f.app, model.ResourceApplication, 1, 20)
	requireNoError(t, err)
	want := []string{ActionRolloutResume, "apply", ActionRolloutPause, ActionRestart, ActionScale, "create"}
	if total != int64(len(want)) {
		t.Fatalf("revisions = %d, want %d", total, len(want))
	}
	for i, action := range want {
		if revisions[i].Action != action || revisions[i].Actor != "alice" || revisions[i].Revision != uint64(len(want)-i) {
			t.Fatalf("revision %d = %+v, want %s", i, revisions[i], action)
		}
	}
	if !revisions[0].Current || revisions[1].Current {
		t.Fatal("only the newest revision is current")
	}
}

func TestPromoteApprovesTheStepClustersWaitAt(t *testing.T) {
	f := newActionFixture(t, interceptor.Funcs{})
	if _, err := f.gateway.PromoteRollout(f.ctx, f.app, ""); !errors.Is(err, ErrNothingToPromote) {
		t.Fatalf("promote without paused cluster = %v", err)
	}
	f.observeRollout(t, "Paused", 1)
	_, err := f.gateway.PromoteRollout(f.ctx, f.app, "")
	requireNoError(t, err)
	_, desired := f.desired(t)
	if step := desired.RolloutStrategy.Control.ApprovedStep; step == nil || *step != 2 {
		t.Fatalf("approved step = %v, want 2", step)
	}
	if _, err := f.gateway.PromoteRollout(f.ctx, f.app, ""); !errors.Is(err, ErrNothingToPromote) {
		t.Fatalf("promoting an approved step = %v", err)
	}
	// A new template is a new release: its steps need approval again.
	desired.Template.Containers[0].Image = "nginx:3"
	_, err = f.gateway.Update(f.ctx, f.app, model.ResourceApplication, ResourceInput{Desired: dto.DesiredState{Application: &desired}}, "")
	requireNoError(t, err)
	_, desired = f.desired(t)
	if desired.RolloutStrategy.Control != nil {
		t.Fatalf("new release kept control %+v", desired.RolloutStrategy.Control)
	}
}

func TestApplicationActionsRejectUnsupportedTargets(t *testing.T) {
	f := newActionFixture(t, interceptor.Funcs{})
	record, desired := f.desired(t)
	desired.Workload = dto.WorkloadRef{APIVersion: "batch/v1", Kind: "Job"}
	desired.Replicas = nil
	desired.RolloutStrategy = nil
	encoded, _ := json.Marshal(dto.DesiredState{Application: &desired})
	requireNoError(t, f.db.Model(&record).Update("desired_json", string(encoded)).Error)
	if _, err := f.gateway.ScaleApplication(f.ctx, f.app, 1, ""); !errors.Is(err, ErrScaleUnsupported) {
		t.Fatalf("scale job = %v", err)
	}
	if _, err := f.gateway.PauseRollout(f.ctx, f.app, ""); !errors.Is(err, ErrNoRolloutStrategy) {
		t.Fatalf("pause without strategy = %v", err)
	}
	requireNoError(t, f.db.Model(&record).Update("source", "engine").Error)
	if _, err := f.gateway.RestartApplication(f.ctx, f.app, ""); !errors.Is(err, ErrNotAPIManaged) {
		t.Fatalf("restart unmanaged = %v", err)
	}
	other := ContextWithPrincipal(context.Background(), Principal{UserID: 99, ModulePublicID: "module_other"})
	if _, err := f.gateway.RestartApplication(other, f.app, ""); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("restart out of scope = %v", err)
	}
}

func TestRollbackRestoresAnEarlierRevision(t *testing.T) {
	f := newActionFixture(t, interceptor.Funcs{})
	_, err := f.gateway.ScaleApplication(f.ctx, f.app, 7, "")
	requireNoError(t, err)
	_, err = f.gateway.RestartApplication(f.ctx, f.app, "")
	requireNoError(t, err)
	if _, err := f.gateway.Rollback(f.ctx, f.app, model.ResourceApplication, 3, ""); !errors.Is(err, ErrRevisionIsCurrent) {
		t.Fatalf("rollback to current = %v", err)
	}
	if _, err := f.gateway.Rollback(f.ctx, f.app, model.ResourceApplication, 42, ""); !errors.Is(err, ErrRevisionNotFound) {
		t.Fatalf("rollback to missing = %v", err)
	}
	op, err := f.gateway.Rollback(f.ctx, f.app, model.ResourceApplication, 1, "")
	requireNoError(t, err)
	record, desired := f.desired(t)
	if op.Action != ActionRollback || record.DesiredRevision != 4 || *desired.Replicas != 2 {
		t.Fatalf("rollback: action %s revision %d replicas %d", op.Action, record.DesiredRevision, *desired.Replicas)
	}
	// The restart stays: rolling back configuration does not undo it.
	if desired.RestartedAt == nil {
		t.Fatal("rollback dropped the restart time")
	}

	// Workspaces roll back the same way.
	_, err = f.gateway.Rollback(f.ctx, f.workspace, model.ResourceWorkspace, 1, "")
	if !errors.Is(err, ErrRevisionIsCurrent) {
		t.Fatalf("workspace rollback to current = %v", err)
	}
}

func TestRetryRequeuesTheLatestFailedOperation(t *testing.T) {
	fail := true
	f := newActionFixture(t, interceptor.Funcs{Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
		if fail {
			return fmt.Errorf("engine unavailable")
		}
		return c.Update(ctx, obj, opts...)
	}})
	op, err := f.gateway.ScaleApplication(f.ctx, f.app, 3, "")
	requireNoError(t, err)
	if _, err := f.gateway.RetryOperation(f.ctx, op.ID); !errors.Is(err, ErrOperationNotRetryable) {
		t.Fatalf("retry pending = %v", err)
	}
	for attempt := 0; attempt < maxOutboxAttempts; attempt++ {
		requireNoError(t, f.db.Model(&model.OutboxEvent{}).Where("operation_id = ?", op.ID).Update("available_at", time.Now().Add(-time.Second)).Error)
		requireNoError(t, f.gateway.ReconcileOne(f.ctx))
	}
	view, err := f.gateway.Operation(f.ctx, op.ID)
	requireNoError(t, err)
	if view.State != "failed" || view.Actor != "alice" || view.ResourceName != "web" || view.ResourceKind != model.ResourceApplication {
		t.Fatalf("failed operation view = %+v", view)
	}
	var types []string
	for _, e := range view.Events {
		types = append(types, e.Type)
	}
	want := []string{EventAccepted, EventStarted, EventAttemptFailed, EventStarted, EventAttemptFailed, EventStarted, EventFailed}
	if fmt.Sprint(types) != fmt.Sprint(want) {
		t.Fatalf("timeline = %v, want %v", types, want)
	}

	fail = false
	retried, err := f.gateway.RetryOperation(f.ctx, op.ID)
	requireNoError(t, err)
	if retried.State != "pending" || retried.Error != "" {
		t.Fatalf("retried operation = %+v", retried)
	}
	requireNoError(t, f.gateway.ReconcileOne(f.ctx))
	view, err = f.gateway.Operation(f.ctx, op.ID)
	requireNoError(t, err)
	if view.State != "succeeded" || view.Events[len(view.Events)-1].Type != EventSucceeded || view.Events[len(view.Events)-3].Type != EventRetried {
		t.Fatalf("after retry = %s, events %+v", view.State, view.Events)
	}

	// Once a newer revision exists, the old operation can no longer be retried.
	fail = true
	stale, err := f.gateway.ScaleApplication(f.ctx, f.app, 4, "")
	requireNoError(t, err)
	requireNoError(t, f.db.Model(&model.Operation{}).Where("id = ?", stale.ID).Update("state", "failed").Error)
	requireNoError(t, f.db.Model(&model.OutboxEvent{}).Where("operation_id = ?", stale.ID).Update("processed_at", time.Now()).Error)
	_, err = f.gateway.ScaleApplication(f.ctx, f.app, 5, "")
	requireNoError(t, err)
	if _, err := f.gateway.RetryOperation(f.ctx, stale.ID); !errors.Is(err, ErrOperationSuperseded) {
		t.Fatalf("retry superseded = %v", err)
	}

	ops, total, err := f.gateway.ListOperations(f.ctx, OperationFilter{Kind: model.ResourceApplication, Action: ActionScale}, 1, 20)
	requireNoError(t, err)
	if total != 3 || ops[0].ResourceName != "web" {
		t.Fatalf("filtered operations = %d %+v", total, ops)
	}
	if _, total, _ = f.gateway.ListOperations(f.ctx, OperationFilter{State: "succeeded", Kind: model.ResourceWorkspace}, 1, 20); total != 1 {
		t.Fatalf("succeeded workspace operations = %d", total)
	}
}
