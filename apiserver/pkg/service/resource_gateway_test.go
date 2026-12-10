package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fize/kumquat/apiserver/internal/testdb"
	"github.com/fize/kumquat/apiserver/pkg/dto"
	"github.com/fize/kumquat/apiserver/pkg/model"
	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	storagev1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	workspacev1alpha1 "github.com/fize/kumquat/engine/pkg/apis/workspace/v1alpha1"
	"github.com/fize/kumquat/engine/pkg/constants"
	enginelabels "github.com/fize/kumquat/engine/pkg/util/labels"
	"gorm.io/gorm"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func createOwnershipFixture(t *testing.T, db *gorm.DB, moduleName, projectName string) (model.Module, model.Project) {
	t.Helper()
	m := model.Module{Name: moduleName}
	requireNoError(t, db.Create(&m).Error)
	p := model.Project{Name: projectName, ModuleID: m.ID}
	requireNoError(t, db.Omit("config").Create(&p).Error)
	return m, p
}

func TestResourceGatewayScopesResourcesAndOperationsToActorModule(t *testing.T) {
	db := resourceDB(t)
	moduleA, projectA := createOwnershipFixture(t, db, "team-a", "project-a")
	_, projectB := createOwnershipFixture(t, db, "team-b", "project-b")
	g := NewResourceGateway(db, nil)
	actorA := ContextWithPrincipal(context.Background(), Principal{UserID: 11, ModulePublicID: moduleA.PublicID})
	desired := dto.DesiredState{Workspace: &dto.WorkspaceDesired{Namespace: "tenant-a"}}
	op, err := g.Create(actorA, model.ResourceWorkspace, ResourceInput{Name: "a", ProjectID: projectA.PublicID, Desired: desired}, "create")
	requireNoError(t, err)
	if _, err := g.Create(actorA, model.ResourceWorkspace, ResourceInput{Name: "b", ProjectID: projectB.PublicID, Desired: dto.DesiredState{Workspace: &dto.WorkspaceDesired{Namespace: "tenant-b"}}}, "cross"); err == nil {
		t.Fatal("cross-module parent accepted")
	}
	other := ContextWithPrincipal(context.Background(), Principal{UserID: 22, ModulePublicID: "module_other"})
	if _, err := g.Get(other, op.ResourceID, model.ResourceWorkspace); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("cross-scope get=%v", err)
	}
	if _, err := g.Operation(other, op.ID); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("cross-scope operation=%v", err)
	}
}

func TestResourceGatewayScopesDescendantsAndExcludesSiblings(t *testing.T) {
	db := resourceDB(t)
	root, _ := createOwnershipFixture(t, db, "root", "root-project")
	otherRoot, siblingProject := createOwnershipFixture(t, db, "other", "other-project")
	child := model.Module{Name: "child", ParentID: &root.ID}
	requireNoError(t, db.Create(&child).Error)
	grandchild := model.Module{Name: "grandchild", ParentID: &child.ID}
	requireNoError(t, db.Create(&grandchild).Error)
	project := model.Project{Name: "descendant-project", ModuleID: grandchild.ID}
	requireNoError(t, db.Omit("config").Create(&project).Error)
	gateway := NewResourceGateway(db, nil)
	actor := ContextWithPrincipal(context.Background(), Principal{UserID: 11, ModulePublicID: root.PublicID})
	desired := dto.DesiredState{Workspace: &dto.WorkspaceDesired{Namespace: "descendant"}}
	operation, err := gateway.Create(actor, model.ResourceWorkspace, ResourceInput{Name: "descendant", ProjectID: project.PublicID, Desired: desired}, "descendant-create")
	requireNoError(t, err)
	if _, err = gateway.Create(actor, model.ResourceWorkspace, ResourceInput{Name: "sibling", ProjectID: siblingProject.PublicID, Desired: desired}, "sibling-create"); err == nil {
		t.Fatal("sibling project accepted")
	}
	adminActor := ContextWithPrincipal(context.Background(), Principal{UserID: 11, Admin: true})
	siblingOperation, err := gateway.Create(adminActor, model.ResourceWorkspace, ResourceInput{Name: "sibling", ProjectID: siblingProject.PublicID, Desired: dto.DesiredState{Workspace: &dto.WorkspaceDesired{Namespace: "sibling"}}}, "admin-sibling-create")
	requireNoError(t, err)
	if _, err = gateway.Get(actor, siblingOperation.ResourceID, model.ResourceWorkspace); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("sibling get = %v", err)
	}
	if _, err = gateway.Operation(actor, siblingOperation.ID); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("own sibling operation = %v", err)
	}
	if _, err = gateway.Get(actor, operation.ResourceID, model.ResourceWorkspace); err != nil {
		t.Fatalf("descendant get: %v", err)
	}
	items, err := gateway.List(actor, model.ResourceWorkspace)
	requireNoError(t, err)
	if len(items) != 1 || items[0].ID != operation.ResourceID {
		t.Fatalf("descendant list = %+v", items)
	}
	if _, err = gateway.Operation(actor, operation.ID); err != nil {
		t.Fatalf("own descendant operation: %v", err)
	}
	// Operations follow module scope, not the submitter: a teammate in the
	// same subtree sees them, a sibling-module actor does not.
	otherActor := ContextWithPrincipal(context.Background(), Principal{UserID: 12, ModulePublicID: root.PublicID})
	if _, err = gateway.Operation(otherActor, operation.ID); err != nil {
		t.Fatalf("same-scope teammate operation: %v", err)
	}
	siblingActor := ContextWithPrincipal(context.Background(), Principal{UserID: 13, ModulePublicID: otherRoot.PublicID})
	if _, err = gateway.Operation(siblingActor, operation.ID); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("sibling actor operation = %v", err)
	}
	ops, total, err := gateway.ListOperations(otherActor, OperationFilter{}, 1, 20)
	requireNoError(t, err)
	if total != 1 || len(ops) != 1 || ops[0].ID != operation.ID {
		t.Fatalf("scoped operation list = %d %+v", total, ops)
	}
	if _, total, err = gateway.ListOperations(adminActor, OperationFilter{}, 1, 20); err != nil || total != 2 {
		t.Fatalf("admin operation list = %d, %v", total, err)
	}
	_, err = gateway.Update(actor, operation.ResourceID, model.ResourceWorkspace, ResourceInput{Desired: desired}, "descendant-update")
	requireNoError(t, err)
	application := dto.DesiredState{Application: &dto.ApplicationDesired{Workload: dto.WorkloadRef{APIVersion: "apps/v1", Kind: "Deployment"}, Template: dto.PodTemplate{Containers: []dto.Container{{Name: "app", Image: "example"}}}}}
	appOperation, err := gateway.Create(actor, model.ResourceApplication, ResourceInput{Name: "app", WorkspaceID: operation.ResourceID, Desired: application}, "descendant-app")
	requireNoError(t, err)
	if _, err = gateway.Get(actor, appOperation.ResourceID, model.ResourceApplication); err != nil {
		t.Fatalf("descendant application get: %v", err)
	}
	if _, err = gateway.Create(actor, model.ResourceApplication, ResourceInput{Name: "sibling-app", WorkspaceID: siblingOperation.ResourceID, Desired: application}, "sibling-app"); err == nil {
		t.Fatal("sibling workspace accepted")
	}
	deletableInput := ResourceInput{Name: "deletable", ProjectID: project.PublicID, Desired: dto.DesiredState{Workspace: &dto.WorkspaceDesired{Namespace: "deletable"}}}
	deletable, err := gateway.Create(actor, model.ResourceWorkspace, deletableInput, "deletable-create")
	requireNoError(t, err)
	deleted, err := gateway.Delete(actor, deletable.ResourceID, model.ResourceWorkspace, "deletable-delete")
	requireNoError(t, err)
	replayed, err := gateway.Delete(actor, deletable.ResourceID, model.ResourceWorkspace, "deletable-delete")
	requireNoError(t, err)
	if replayed.ID != deleted.ID {
		t.Fatal("authorized retry returned a different operation")
	}
	reboundActor := ContextWithPrincipal(context.Background(), Principal{UserID: 11, ModulePublicID: otherRoot.PublicID})
	if _, err = gateway.Operation(reboundActor, operation.ID); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("rebound actor retained operation access: %v", err)
	}
	if _, err = gateway.Create(reboundActor, model.ResourceWorkspace, deletableInput, "deletable-create"); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("rebound actor create replay = %v", err)
	}
	// Scope follows parent IDs, rather than mutable path or stale snapshots.
	requireNoError(t, db.Model(&model.Module{}).Where("id = ?", child.ID).Update("parent_id", otherRoot.ID).Error)
	if _, err = gateway.Get(actor, operation.ResourceID, model.ResourceWorkspace); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("moved descendant remains visible: %v", err)
	}
	if _, err = gateway.Operation(actor, operation.ID); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("moved descendant operation remains visible: %v", err)
	}
	if _, err = gateway.Delete(actor, operation.ResourceID, model.ResourceWorkspace, "after-move"); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("moved descendant delete = %v", err)
	}
	if _, err = gateway.Create(actor, model.ResourceWorkspace, deletableInput, "deletable-create"); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("moved descendant create replay = %v", err)
	}
	if _, err = gateway.Delete(actor, deletable.ResourceID, model.ResourceWorkspace, "deletable-delete"); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("moved descendant delete replay = %v", err)
	}
}

func TestResourceGatewayRepairsDeletedProjectionAndArchivesForRecreation(t *testing.T) {
	db := resourceDB(t)
	_, project := createOwnershipFixture(t, db, "team", "project")
	scheme := runtime.NewScheme()
	requireNoError(t, workspacev1alpha1.AddToScheme(scheme))
	k8s := fake.NewClientBuilder().WithScheme(scheme).Build()
	g := NewResourceGateway(db, k8s)
	ctx := context.Background()
	in := ResourceInput{Name: "workspace", ProjectID: project.PublicID, Desired: dto.DesiredState{Workspace: &dto.WorkspaceDesired{Namespace: "tenant"}}}
	op, err := g.Create(ctx, model.ResourceWorkspace, in, "create")
	requireNoError(t, err)
	requireNoError(t, g.ReconcileOne(ctx))
	var engine workspacev1alpha1.Workspace
	requireNoError(t, k8s.Get(ctx, client.ObjectKey{Name: "workspace"}, &engine))
	requireNoError(t, k8s.Delete(ctx, &engine))
	requireNoError(t, g.SyncObserved(ctx))
	requireNoError(t, g.ReconcileOne(ctx))
	requireNoError(t, k8s.Get(ctx, client.ObjectKey{Name: "workspace"}, &engine))
	engine.Spec.Name = "drifted"
	requireNoError(t, k8s.Update(ctx, &engine))
	requireNoError(t, g.EnsureDesired(ctx))
	requireNoError(t, g.ReconcileOne(ctx))
	requireNoError(t, k8s.Get(ctx, client.ObjectKey{Name: "workspace"}, &engine))
	if engine.Spec.Name != "tenant" {
		t.Fatalf("drift not repaired: %s", engine.Spec.Name)
	}
	_, err = g.Delete(ctx, op.ResourceID, model.ResourceWorkspace, "delete")
	requireNoError(t, err)
	requireNoError(t, g.ReconcileOne(ctx))
	if _, err := g.Get(ctx, op.ResourceID, model.ResourceWorkspace); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("archived resource visible: %v", err)
	}
	if _, err := g.Create(ctx, model.ResourceWorkspace, in, "recreate"); err != nil {
		t.Fatalf("recreate after archive: %v", err)
	}
}

func TestResourceGatewayIdempotencyFingerprintAndOutboxClaim(t *testing.T) {
	db := resourceDB(t)
	_, project := createOwnershipFixture(t, db, "team", "project")
	scheme := runtime.NewScheme()
	requireNoError(t, workspacev1alpha1.AddToScheme(scheme))
	k8s := fake.NewClientBuilder().WithScheme(scheme).Build()
	g := NewResourceGateway(db, k8s)
	ctx := ContextWithPrincipal(context.Background(), Principal{UserID: 7, Admin: true})
	in := ResourceInput{Name: "workspace", ProjectID: project.PublicID, Desired: dto.DesiredState{Workspace: &dto.WorkspaceDesired{Namespace: "tenant"}}}
	op, err := g.Create(ctx, model.ResourceWorkspace, in, "same")
	requireNoError(t, err)
	mismatch := in
	mismatch.Desired.Workspace.Namespace = "other"
	if _, err := g.Create(ctx, model.ResourceWorkspace, mismatch, "same"); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("mismatch=%v", err)
	}
	var wg sync.WaitGroup
	wg.Add(2)
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { defer wg.Done(); errs <- g.ReconcileOne(context.Background()) }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil && !strings.Contains(err.Error(), "locked") {
			t.Fatal(err)
		}
	}
	var event model.OutboxEvent
	requireNoError(t, db.First(&event, "operation_id = ?", op.ID).Error)
	if event.ProcessedAt == nil {
		t.Fatal("event was not completed")
	}
}

func TestResourceGatewayConcurrentIdempotencyReturnsWinningOperation(t *testing.T) {
	db := resourceDB(t)
	sqlDB, err := db.DB()
	requireNoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	_, project := createOwnershipFixture(t, db, "team", "project")
	g := NewResourceGateway(db, nil)
	ctx := ContextWithPrincipal(context.Background(), Principal{UserID: 9, Admin: true})
	in := ResourceInput{Name: "workspace", ProjectID: project.PublicID, Desired: dto.DesiredState{Workspace: &dto.WorkspaceDesired{Namespace: "tenant"}}}
	type result struct {
		op  *model.Operation
		err error
	}
	results := make(chan result, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	for i := 0; i < 2; i++ {
		go func() {
			defer wg.Done()
			op, err := g.Create(ctx, model.ResourceWorkspace, in, "concurrent")
			results <- result{op, err}
		}()
	}
	wg.Wait()
	close(results)
	var winner string
	for got := range results {
		requireNoError(t, got.err)
		if got.op == nil {
			t.Fatal("nil operation")
		}
		if winner == "" {
			winner = got.op.ID
		} else if winner != got.op.ID {
			t.Fatalf("operations differ: %s %s", winner, got.op.ID)
		}
	}
	var operations, events int64
	requireNoError(t, db.Model(&model.Operation{}).Count(&operations).Error)
	requireNoError(t, db.Model(&model.OutboxEvent{}).Count(&events).Error)
	if operations != 1 || events != 1 {
		t.Fatalf("operations/events=%d/%d", operations, events)
	}
}

func TestResourceGatewayRejectsAndRedactsInlineEnvironmentValues(t *testing.T) {
	db := resourceDB(t)
	g := NewResourceGateway(db, nil)
	desired := dto.DesiredState{Application: &dto.ApplicationDesired{Workload: dto.WorkloadRef{APIVersion: "apps/v1", Kind: "Deployment"}, Template: dto.PodTemplate{Containers: []dto.Container{{Name: "app", Image: "nginx", Env: []dto.EnvironmentVariable{{Name: "TOKEN", Value: "secret"}}}}}}}
	if err := validateDesired(model.ResourceApplication, desired, false); err == nil {
		t.Fatal("inline secret accepted")
	}
	desired.Application.Template.Containers[0].Env[0] = dto.EnvironmentVariable{Name: "TOKEN", ValueFrom: &dto.SecretKeyRef{SecretName: "app", Key: "token"}}
	if err := validateDesired(model.ResourceApplication, desired, false); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(desired)
	view, err := recordView(model.ResourceRecord{DesiredJSON: string(raw)})
	requireNoError(t, err)
	if view.Desired.Application.Template.Containers[0].Env[0].Value != "" {
		t.Fatal("inline value returned")
	}
	_ = g
}

func resourceDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := testdb.Open(t)
	if err := db.AutoMigrate(&model.Role{}, &model.User{}, &model.Module{}, &model.Project{}, &model.ResourceRecord{}, &model.Operation{}, &model.OutboxEvent{}, &model.ResourceRevision{}, &model.OperationEvent{}); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestDiscoverClustersDoesNotPersistCredentialAnnotations(t *testing.T) {
	db := resourceDB(t)
	scheme := runtime.NewScheme()
	if err := storagev1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	cluster := &storagev1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "edge-1", Labels: map[string]string{constants.LabelRegistrationSource: constants.RegistrationSourceAgent}, Annotations: map[string]string{"kumquat.io/token": "top-secret"}}, Spec: storagev1alpha1.ManagedClusterSpec{ConnectionMode: storagev1alpha1.ClusterConnectionModeEdge}}
	unlabeledEdge := &storagev1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "edge-unlabeled"}, Spec: storagev1alpha1.ManagedClusterSpec{ConnectionMode: storagev1alpha1.ClusterConnectionModeEdge}}
	hub := &storagev1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "hub", Labels: map[string]string{constants.LabelRegistrationSource: constants.RegistrationSourceAgent}}, Spec: storagev1alpha1.ManagedClusterSpec{ConnectionMode: storagev1alpha1.ClusterConnectionModeHub}}
	g := NewResourceGateway(db, fake.NewClientBuilder().WithScheme(scheme).WithObjects(cluster, unlabeledEdge, hub).Build())
	if err := g.DiscoverClusters(context.Background()); err != nil {
		t.Fatal(err)
	}
	var records []model.ResourceRecord
	requireNoError(t, db.Where("kind = ?", model.ResourceCluster).Order("engine_name").Find(&records).Error)
	sources := map[string]string{}
	// Self-registered Edge clusters wait for adoption; Hub clusters are
	// managed from creation.
	wantState := map[string]string{"edge-1": "discovered", "edge-unlabeled": "discovered", "hub": ""}
	for _, record := range records {
		if record.State != wantState[record.EngineName] {
			t.Fatalf("%s state=%q, want %q", record.EngineName, record.State, wantState[record.EngineName])
		}
		if strings.Contains(record.ObservedJSON, "top-secret") || strings.Contains(record.ObservedJSON, "annotations") {
			t.Fatalf("credential metadata leaked: %s", record.ObservedJSON)
		}
		sources[record.EngineName] = record.Source
	}
	// Only an Edge cluster whose agent registered it is agent-sourced; a Hub
	// cluster carrying the agent label is still an Engine-declared cluster.
	want := map[string]string{"edge-1": ClusterSourceAgent, "edge-unlabeled": ClusterSourceEngine, "hub": ClusterSourceEngine}
	if fmt.Sprint(sources) != fmt.Sprint(want) {
		t.Fatalf("sources = %v, want %v", sources, want)
	}
}

func TestDiscoverAndAdoptExistingWorkspaceAndApplicationWithoutTransfer(t *testing.T) {
	db := resourceDB(t)
	module, project := createOwnershipFixture(t, db, "team", "project")
	scheme := runtime.NewScheme()
	requireNoError(t, workspacev1alpha1.AddToScheme(scheme))
	requireNoError(t, appsv1alpha1.AddToScheme(scheme))
	template, _ := json.Marshal(map[string]interface{}{"spec": map[string]interface{}{"containers": []interface{}{map[string]interface{}{"name": "app", "image": "nginx"}}}})
	workspace := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "legacy"}, Spec: workspacev1alpha1.WorkspaceSpec{Name: "tenant", ClusterSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"region": "east"}}}}
	application := &appsv1alpha1.Application{ObjectMeta: metav1.ObjectMeta{Name: "legacy-app", Namespace: "tenant"}, Spec: appsv1alpha1.ApplicationSpec{Workload: appsv1alpha1.WorkloadGVK{APIVersion: "apps/v1", Kind: "Deployment"}, Template: runtime.RawExtension{Raw: template}}}
	k8s := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace, application).Build()
	g := NewResourceGateway(db, k8s)
	ctx := context.Background()
	requireNoError(t, g.DiscoverEngineResources(ctx))
	var ws, app model.ResourceRecord
	requireNoError(t, db.Where("kind = ? AND engine_name = ?", model.ResourceWorkspace, "legacy").First(&ws).Error)
	requireNoError(t, db.Where("kind = ? AND engine_name = ?", model.ResourceApplication, "legacy-app").First(&app).Error)
	if ws.State != "unassigned" || app.State != "unassigned" || ws.ModulePublicID != "" || app.ParentID != "" {
		t.Fatalf("invented ownership: %#v %#v", ws, app)
	}
	_, err := g.AdoptExisting(ctx, ws.ID, model.ResourceWorkspace, ResourceInput{ProjectID: project.PublicID}, "adopt-ws")
	requireNoError(t, err)
	requireNoError(t, g.ReconcileOne(ctx))
	requireNoError(t, k8s.Get(ctx, client.ObjectKey{Name: workspace.Name}, workspace))
	if workspace.Spec.ClusterSelector == nil || workspace.Spec.ClusterSelector.MatchLabels["region"] != "east" {
		t.Fatalf("workspace adoption lost selector: %#v", workspace.Spec)
	}
	_, err = g.AdoptExisting(ctx, app.ID, model.ResourceApplication, ResourceInput{WorkspaceID: ws.ID}, "adopt-app")
	requireNoError(t, err)
	requireNoError(t, g.ReconcileOne(ctx))
	requireNoError(t, db.First(&app, "id = ?", app.ID).Error)
	if app.State != "adopted" || app.Source != "api" || app.ModulePublicID != module.PublicID || app.ParentID != ws.ID {
		t.Fatalf("adoption=%#v", app)
	}
	requireNoError(t, k8s.Delete(ctx, application))
	requireNoError(t, g.EnsureDesired(ctx))
	for i := 0; i < 3; i++ {
		requireNoError(t, g.ReconcileOne(ctx))
	}
	requireNoError(t, k8s.Get(ctx, client.ObjectKey{Name: application.Name, Namespace: application.Namespace}, application))
	application.Spec.Replicas = pointer(int32(9))
	requireNoError(t, k8s.Update(ctx, application))
	requireNoError(t, g.EnsureDesired(ctx))
	for i := 0; i < 3; i++ {
		requireNoError(t, g.ReconcileOne(ctx))
	}
	requireNoError(t, k8s.Get(ctx, client.ObjectKey{Name: application.Name, Namespace: application.Namespace}, application))
	if application.Spec.Replicas != nil {
		t.Fatalf("adopted drift was not repaired: %#v", application.Spec.Replicas)
	}
	if _, err := g.AdoptExisting(ctx, app.ID, model.ResourceApplication, ResourceInput{WorkspaceID: ws.ID}, "second-adopt"); err == nil {
		t.Fatal("already adopted application was reassigned")
	}
}

func TestAdoptExistingApplicationRejectsDeletingAndArchivedWorkspace(t *testing.T) {
	db := resourceDB(t)
	_, project := createOwnershipFixture(t, db, "team", "project")
	scheme := runtime.NewScheme()
	requireNoError(t, workspacev1alpha1.AddToScheme(scheme))
	requireNoError(t, appsv1alpha1.AddToScheme(scheme))
	template, _ := json.Marshal(map[string]interface{}{"spec": map[string]interface{}{"containers": []interface{}{map[string]interface{}{"name": "app", "image": "nginx"}}}})
	workspace := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "legacy"}, Spec: workspacev1alpha1.WorkspaceSpec{Name: "tenant"}}
	application := &appsv1alpha1.Application{ObjectMeta: metav1.ObjectMeta{Name: "legacy-app", Namespace: "tenant"}, Spec: appsv1alpha1.ApplicationSpec{Workload: appsv1alpha1.WorkloadGVK{APIVersion: "apps/v1", Kind: "Deployment"}, Template: runtime.RawExtension{Raw: template}}}
	k8s := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace, application).Build()
	g := NewResourceGateway(db, k8s)
	ctx := context.Background()
	requireNoError(t, g.DiscoverEngineResources(ctx))
	var ws, app model.ResourceRecord
	requireNoError(t, db.Where("kind = ? AND engine_name = ?", model.ResourceWorkspace, "legacy").First(&ws).Error)
	requireNoError(t, db.Where("kind = ? AND engine_name = ?", model.ResourceApplication, "legacy-app").First(&app).Error)
	_, err := g.AdoptExisting(ctx, ws.ID, model.ResourceWorkspace, ResourceInput{ProjectID: project.PublicID}, "adopt-ws-before-delete")
	requireNoError(t, err)
	requireNoError(t, g.ReconcileOne(ctx))
	_, err = g.Delete(ctx, ws.ID, model.ResourceWorkspace, "delete-ws-before-adopt")
	requireNoError(t, err)
	if _, err = g.AdoptExisting(ctx, app.ID, model.ResourceApplication, ResourceInput{WorkspaceID: ws.ID}, "adopt-app-while-deleting"); !errors.Is(err, ErrParentUnavailable) {
		t.Fatalf("adopt under deleting workspace = %v, want %v", err, ErrParentUnavailable)
	}
	requireNoError(t, g.ReconcileOne(ctx))
	if _, err = g.AdoptExisting(ctx, app.ID, model.ResourceApplication, ResourceInput{WorkspaceID: ws.ID}, "adopt-app-after-archive"); !errors.Is(err, ErrParentUnavailable) {
		t.Fatalf("adopt under archived workspace = %v, want %v", err, ErrParentUnavailable)
	}
	requireNoError(t, db.First(&app, "id = ?", app.ID).Error)
	if app.State != "unassigned" || app.Source != "engine" || app.ParentID != "" {
		t.Fatalf("failed adoption mutated application: %#v", app)
	}
}

func TestResourceGatewayDeletingAndRevisionGuardsPreventStaleApply(t *testing.T) {
	db := resourceDB(t)
	_, project := createOwnershipFixture(t, db, "team", "project")
	scheme := runtime.NewScheme()
	requireNoError(t, workspacev1alpha1.AddToScheme(scheme))
	requireNoError(t, appsv1alpha1.AddToScheme(scheme))
	k8s := fake.NewClientBuilder().WithScheme(scheme).Build()
	g := NewResourceGateway(db, k8s)
	ctx := context.Background()
	op, err := g.Create(ctx, model.ResourceWorkspace, ResourceInput{Name: "doomed", ProjectID: project.PublicID, Desired: dto.DesiredState{Workspace: &dto.WorkspaceDesired{Namespace: "doomed"}}}, "create-doomed")
	requireNoError(t, err)
	_, err = g.Delete(ctx, op.ResourceID, model.ResourceWorkspace, "delete-doomed")
	requireNoError(t, err)
	if _, err := g.Update(ctx, op.ResourceID, model.ResourceWorkspace, ResourceInput{Name: "doomed", Desired: dto.DesiredState{Workspace: &dto.WorkspaceDesired{Namespace: "doomed"}}}, "update-deleting"); err == nil {
		t.Fatal("update accepted while deleting")
	}
	applicationDesired := dto.DesiredState{Application: &dto.ApplicationDesired{Workload: dto.WorkloadRef{APIVersion: "apps/v1", Kind: "Deployment"}, Template: dto.PodTemplate{Containers: []dto.Container{{Name: "app", Image: "nginx"}}}}}
	if _, err := g.Create(ctx, model.ResourceApplication, ResourceInput{Name: "child", WorkspaceID: op.ResourceID, Desired: applicationDesired}, "child-deleting"); err == nil {
		t.Fatal("child accepted under deleting workspace")
	}
	requireNoError(t, g.ReconcileOne(ctx)) // stale apply is discarded
	var engine workspacev1alpha1.Workspace
	if err := k8s.Get(ctx, client.ObjectKey{Name: "doomed"}, &engine); !apierrors.IsNotFound(err) {
		t.Fatalf("stale apply projected archived resource: %v", err)
	}
	requireNoError(t, g.ReconcileOne(ctx)) // delete archives
	if err := k8s.Get(ctx, client.ObjectKey{Name: "doomed"}, &engine); !apierrors.IsNotFound(err) {
		t.Fatalf("deleted resource exists: %v", err)
	}

	op2, err := g.Create(ctx, model.ResourceWorkspace, ResourceInput{Name: "revised", ProjectID: project.PublicID, Desired: dto.DesiredState{Workspace: &dto.WorkspaceDesired{Namespace: "v1"}}}, "create-revised")
	requireNoError(t, err)
	_, err = g.Update(ctx, op2.ResourceID, model.ResourceWorkspace, ResourceInput{Name: "revised", Desired: dto.DesiredState{Workspace: &dto.WorkspaceDesired{Namespace: "v2"}}}, "update-revised")
	requireNoError(t, err)
	requireNoError(t, g.ReconcileOne(ctx))
	requireNoError(t, g.ReconcileOne(ctx))
	requireNoError(t, k8s.Get(ctx, client.ObjectKey{Name: "revised"}, &engine))
	if engine.Spec.Name != "v2" {
		t.Fatalf("stale revision won: %s", engine.Spec.Name)
	}
}

func TestOverrideEnvironmentIsSecretOnlyPersistedAndRedacted(t *testing.T) {
	db := resourceDB(t)
	_, project := createOwnershipFixture(t, db, "team", "project")
	g := NewResourceGateway(db, nil)
	ctx := context.Background()
	ws, err := g.Create(ctx, model.ResourceWorkspace, ResourceInput{Name: "workspace", ProjectID: project.PublicID, Desired: dto.DesiredState{Workspace: &dto.WorkspaceDesired{Namespace: "tenant"}}}, "ws")
	requireNoError(t, err)
	base := dto.ApplicationDesired{Workload: dto.WorkloadRef{APIVersion: "apps/v1", Kind: "Deployment"}, Template: dto.PodTemplate{Containers: []dto.Container{{Name: "app", Image: "nginx"}}}, Overrides: []dto.PolicyOverride{{Env: []dto.EnvironmentVariable{{Name: "TOKEN", Value: "plaintext"}}}}}
	if _, err := g.Create(ctx, model.ResourceApplication, ResourceInput{Name: "bad", WorkspaceID: ws.ResourceID, Desired: dto.DesiredState{Application: &base}}, "bad"); err == nil {
		t.Fatal("inline override environment accepted")
	}
	base.Overrides[0].Env[0] = dto.EnvironmentVariable{Name: "TOKEN", ValueFrom: &dto.SecretKeyRef{SecretName: "credentials", Key: "token"}}
	op, err := g.Create(ctx, model.ResourceApplication, ResourceInput{Name: "good", WorkspaceID: ws.ResourceID, Desired: dto.DesiredState{Application: &base}}, "good")
	requireNoError(t, err)
	var record model.ResourceRecord
	requireNoError(t, db.First(&record, "id = ?", op.ResourceID).Error)
	if strings.Contains(record.DesiredJSON, "plaintext") || !strings.Contains(record.DesiredJSON, "credentials") {
		t.Fatalf("unsafe persistence: %s", record.DesiredJSON)
	}
	view, err := recordView(record)
	requireNoError(t, err)
	got := view.Desired.Application.Overrides[0].Env[0]
	if got.Value != "" || got.ValueFrom == nil || got.ValueFrom.SecretName != "credentials" || got.ValueFrom.Key != "token" {
		t.Fatalf("override round trip=%#v", got)
	}
}

func TestUnsupportedImportedApplicationIsDiscoverableButCannotBecomeAuthoritative(t *testing.T) {
	db := resourceDB(t)
	_, project := createOwnershipFixture(t, db, "team", "project")
	scheme := runtime.NewScheme()
	requireNoError(t, workspacev1alpha1.AddToScheme(scheme))
	requireNoError(t, appsv1alpha1.AddToScheme(scheme))
	template, _ := json.Marshal(corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "nginx", Ports: []corev1.ContainerPort{{ContainerPort: 80}}}}}})
	workspace := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "legacy"}, Spec: workspacev1alpha1.WorkspaceSpec{Name: "tenant"}}
	application := &appsv1alpha1.Application{ObjectMeta: metav1.ObjectMeta{Name: "unsupported", Namespace: "tenant"}, Spec: appsv1alpha1.ApplicationSpec{Workload: appsv1alpha1.WorkloadGVK{APIVersion: "apps/v1", Kind: "Deployment"}, Template: runtime.RawExtension{Raw: template}}}
	g := NewResourceGateway(db, fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace, application).Build())
	ctx := context.Background()
	requireNoError(t, g.DiscoverEngineResources(ctx))
	var ws, app model.ResourceRecord
	requireNoError(t, db.Where("kind = ?", model.ResourceWorkspace).First(&ws).Error)
	requireNoError(t, db.Where("kind = ?", model.ResourceApplication).First(&app).Error)
	if app.SyncState != "unsupported" || app.CapabilityError == "" {
		t.Fatalf("unsupported import=%#v", app)
	}
	_, err := g.AdoptExisting(ctx, ws.ID, model.ResourceWorkspace, ResourceInput{ProjectID: project.PublicID}, "adopt-ws")
	requireNoError(t, err)
	requireNoError(t, g.ReconcileOne(ctx))
	if _, err := g.AdoptExisting(ctx, app.ID, model.ResourceApplication, ResourceInput{WorkspaceID: ws.ID}, "adopt-unsupported"); err == nil || !strings.Contains(err.Error(), "cannot be adopted without loss") {
		t.Fatalf("unsupported adoption error=%v", err)
	}
	requireNoError(t, db.First(&app, "id = ?", app.ID).Error)
	if app.Source != "engine" || app.State != "unassigned" {
		t.Fatalf("unsupported app became authoritative: %#v", app)
	}
}

func TestResourceGatewayTransactionIdempotencyAndImmutableParent(t *testing.T) {
	db := resourceDB(t)
	module := model.Module{Name: "team"}
	if err := db.Create(&module).Error; err != nil {
		t.Fatal(err)
	}
	project := model.Project{Name: "project", ModuleID: module.ID}
	if err := db.Omit("config").Create(&project).Error; err != nil {
		t.Fatal(err)
	}
	g := NewResourceGateway(db, nil)
	ctx := context.Background()
	projectID := project.PublicID
	desired := dto.DesiredState{Workspace: &dto.WorkspaceDesired{Namespace: "workspace"}}
	ws, err := g.Create(ctx, model.ResourceWorkspace, ResourceInput{Name: "workspace", ProjectID: projectID, Desired: desired}, "create-ws")
	if err != nil {
		t.Fatal(err)
	}
	again, err := g.Create(ctx, model.ResourceWorkspace, ResourceInput{Name: "workspace", ProjectID: projectID, Desired: desired}, "create-ws")
	if err != nil {
		t.Fatal(err)
	}
	if ws.ID != again.ID {
		t.Fatalf("idempotency returned %s, want %s", again.ID, ws.ID)
	}
	var record model.ResourceRecord
	if err := db.First(&record, "id = ?", ws.ResourceID).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := g.Update(ctx, record.ID, model.ResourceWorkspace, ResourceInput{Name: record.Name, ProjectID: "2"}, "move"); !errors.Is(err, ErrParentImmutable) {
		t.Fatalf("expected immutable parent conflict, got %v", err)
	}
	var events int64
	db.Model(&model.OutboxEvent{}).Count(&events)
	if events != 1 {
		t.Fatalf("events=%d", events)
	}
}

func TestResourceGatewayProjectionLifecycleObservedAndClusterAdoption(t *testing.T) {
	db := resourceDB(t)
	module := model.Module{Name: "team"}
	requireNoError(t, db.Create(&module).Error)
	project := model.Project{Name: "project", ModuleID: module.ID}
	requireNoError(t, db.Omit("config").Create(&project).Error)

	scheme := runtime.NewScheme()
	requireNoError(t, appsv1alpha1.AddToScheme(scheme))
	requireNoError(t, workspacev1alpha1.AddToScheme(scheme))
	requireNoError(t, storagev1alpha1.AddToScheme(scheme))
	edge := &storagev1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "edge", Labels: map[string]string{constants.LabelRegistrationSource: constants.RegistrationSourceAgent}}, Spec: storagev1alpha1.ManagedClusterSpec{ConnectionMode: storagev1alpha1.ClusterConnectionModeEdge}}
	k8s := fake.NewClientBuilder().WithScheme(scheme).WithObjects(edge).WithStatusSubresource(&workspacev1alpha1.Workspace{}, &appsv1alpha1.Application{}).Build()
	gateway := NewResourceGateway(db, k8s)
	ctx := context.Background()

	workspaceDesired := dto.DesiredState{Workspace: &dto.WorkspaceDesired{Namespace: "tenant-a"}}
	workspaceOp, err := gateway.Create(ctx, model.ResourceWorkspace, ResourceInput{Name: "workspace", ProjectID: project.PublicID, Desired: workspaceDesired}, "workspace-create")
	requireNoError(t, err)
	requireNoError(t, gateway.ReconcileOne(ctx))
	var workspace workspacev1alpha1.Workspace
	requireNoError(t, k8s.Get(ctx, client.ObjectKey{Name: "workspace"}, &workspace))
	if workspace.Labels[enginelabels.ProjectIDKey] != project.PublicID || workspace.Labels[enginelabels.ModuleIDKey] != module.PublicID {
		t.Fatalf("workspace ownership labels = %#v", workspace.Labels)
	}
	workspace.Status.Conditions = []metav1.Condition{{Type: "Ready", Status: metav1.ConditionTrue}}
	workspace.Status.AppliedClusters = []string{"edge"}
	requireNoError(t, k8s.Status().Update(ctx, &workspace))
	requireNoError(t, gateway.SyncObserved(ctx))
	workspaceView, err := gateway.Get(ctx, workspaceOp.ResourceID, model.ResourceWorkspace)
	requireNoError(t, err)
	if workspaceView.ObservedAt == nil || workspaceView.Observed.Workspace == nil || !workspaceView.Observed.Workspace.Ready {
		t.Fatalf("workspace observed projection is not fresh: %#v", workspaceView)
	}

	workspaceDesired.Workspace.Namespace = "tenant-b"
	_, err = gateway.Update(ctx, workspaceOp.ResourceID, model.ResourceWorkspace, ResourceInput{Name: "workspace", ProjectID: project.PublicID, Desired: workspaceDesired}, "workspace-update")
	requireNoError(t, err)
	requireNoError(t, gateway.ReconcileOne(ctx))
	requireNoError(t, k8s.Get(ctx, client.ObjectKey{Name: "workspace"}, &workspace))
	if workspace.Spec.Name != "tenant-b" {
		t.Fatalf("workspace namespace = %q", workspace.Spec.Name)
	}

	applicationDesired := dto.DesiredState{Application: &dto.ApplicationDesired{Workload: dto.WorkloadRef{APIVersion: "apps/v1", Kind: "Deployment"}, Template: dto.PodTemplate{Containers: []dto.Container{{Name: "app", Image: "nginx"}}}}}
	applicationOp, err := gateway.Create(ctx, model.ResourceApplication, ResourceInput{Name: "application", WorkspaceID: workspaceOp.ResourceID, Desired: applicationDesired}, "application-create")
	requireNoError(t, err)
	requireNoError(t, gateway.ReconcileOne(ctx))
	var application appsv1alpha1.Application
	requireNoError(t, k8s.Get(ctx, client.ObjectKey{Name: "application", Namespace: "tenant-b"}, &application))
	if application.Labels[enginelabels.ProjectIDKey] != project.PublicID || application.Labels[enginelabels.ModuleIDKey] != module.PublicID {
		t.Fatalf("application ownership labels = %#v", application.Labels)
	}
	changedNamespace := dto.DesiredState{Workspace: &dto.WorkspaceDesired{Namespace: "tenant-c"}}
	if _, err := gateway.Update(ctx, workspaceOp.ResourceID, model.ResourceWorkspace, ResourceInput{Name: "workspace", ProjectID: project.PublicID, Desired: changedNamespace}, "workspace-namespace-in-use"); !errors.Is(err, ErrWorkspaceNamespaceInUse) {
		t.Fatalf("workspace namespace update with children error = %v", err)
	}
	_, err = gateway.Delete(ctx, applicationOp.ResourceID, model.ResourceApplication, "application-delete")
	requireNoError(t, err)
	requireNoError(t, gateway.ReconcileOne(ctx))
	if err := k8s.Get(ctx, client.ObjectKey{Name: "application", Namespace: "tenant-b"}, &application); client.IgnoreNotFound(err) != nil || err == nil {
		t.Fatalf("application delete error = %v", err)
	}

	// A self-registered cluster waits until an administrator adopts it;
	// adoption is recorded in Engine, which then takes its heartbeats.
	requireNoError(t, gateway.DiscoverClusters(ctx))
	var clusterRecord model.ResourceRecord
	requireNoError(t, db.Where("kind = ? AND engine_name = ?", model.ResourceCluster, "edge").First(&clusterRecord).Error)
	if clusterRecord.State != "discovered" {
		t.Fatalf("self-registered cluster state = %q", clusterRecord.State)
	}
	_, err = gateway.AdoptCluster(ctx, clusterRecord.ID, "cluster-adopt")
	requireNoError(t, err)
	requireNoError(t, gateway.ReconcileOne(ctx))
	requireNoError(t, k8s.Get(ctx, client.ObjectKey{Name: "edge"}, edge))
	if !edge.Spec.Adopted {
		t.Fatal("adoption was not recorded in Engine")
	}
	requireNoError(t, db.First(&clusterRecord, "id = ?", clusterRecord.ID).Error)
	if clusterRecord.State != "adopted" {
		t.Fatalf("adopted cluster state = %q", clusterRecord.State)
	}
	requireNoError(t, gateway.DiscoverClusters(ctx))
	requireNoError(t, db.First(&clusterRecord, "id = ?", clusterRecord.ID).Error)
	if clusterRecord.State != "adopted" {
		t.Fatalf("discovery changed adopted cluster to %q", clusterRecord.State)
	}
	if _, err := gateway.AdoptCluster(ctx, clusterRecord.ID, "cluster-adopt-again"); !errors.Is(err, ErrClusterNotAwaitingAdoption) {
		t.Fatalf("second adoption error = %v", err)
	}
}

func TestResourceGatewayRetryStateIsNonTerminalUntilExhausted(t *testing.T) {
	db := resourceDB(t)
	module := model.Module{Name: "team"}
	requireNoError(t, db.Create(&module).Error)
	project := model.Project{Name: "project", ModuleID: module.ID}
	requireNoError(t, db.Omit("config").Create(&project).Error)
	scheme := runtime.NewScheme()
	requireNoError(t, workspacev1alpha1.AddToScheme(scheme))
	k8s := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error {
		return fmt.Errorf("temporary engine failure")
	}}).Build()
	gateway := NewResourceGateway(db, k8s)
	op, err := gateway.Create(context.Background(), model.ResourceWorkspace, ResourceInput{Name: "workspace", ProjectID: project.PublicID, Desired: dto.DesiredState{Workspace: &dto.WorkspaceDesired{Namespace: "tenant"}}}, "retry")
	requireNoError(t, err)
	for attempt := 1; attempt <= maxOutboxAttempts; attempt++ {
		requireNoError(t, db.Model(&model.OutboxEvent{}).Where("operation_id = ?", op.ID).Update("available_at", time.Now().Add(-time.Second)).Error)
		requireNoError(t, gateway.ReconcileOne(context.Background()))
		requireNoError(t, db.First(op, "id = ?", op.ID).Error)
		if attempt < maxOutboxAttempts && op.State != "retrying" {
			t.Fatalf("attempt %d state = %q", attempt, op.State)
		}
	}
	if op.State != "failed" {
		t.Fatalf("exhausted state = %q", op.State)
	}
	var event model.OutboxEvent
	requireNoError(t, db.First(&event, "operation_id = ?", op.ID).Error)
	if event.ProcessedAt == nil {
		t.Fatal("exhausted event remains retry eligible")
	}
}

func TestResourceGatewayMissingRecordRetryEventuallyFailsOperation(t *testing.T) {
	db := resourceDB(t)
	op := model.Operation{ID: model.NewPublicID("op"), IdempotencyKey: "missing-record", ResourceID: model.NewPublicID("workspace"), Action: "apply", State: "pending"}
	requireNoError(t, db.Create(&op).Error)
	event := model.OutboxEvent{ID: model.NewPublicID("evt"), OperationID: op.ID, ResourceID: op.ResourceID, Action: "apply", AvailableAt: time.Now().Add(-time.Second)}
	requireNoError(t, db.Create(&event).Error)
	gateway := NewResourceGateway(db, nil)
	for attempt := 1; attempt <= maxOutboxAttempts; attempt++ {
		requireNoError(t, db.Model(&event).Update("available_at", time.Now().Add(-time.Second)).Error)
		requireNoError(t, gateway.ReconcileOne(context.Background()))
		requireNoError(t, db.First(&op, "id = ?", op.ID).Error)
		if attempt < maxOutboxAttempts && op.State != "retrying" {
			t.Fatalf("attempt %d state = %q", attempt, op.State)
		}
	}
	if op.State != "failed" {
		t.Fatalf("exhausted missing-record operation state = %q", op.State)
	}
	requireNoError(t, db.First(&event, "id = ?", event.ID).Error)
	if event.ProcessedAt == nil {
		t.Fatal("missing-record event remains retry eligible after exhaustion")
	}
}

func requireNoError(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestResourceGatewayReadyDuringInitialSweep(t *testing.T) {
	db := resourceDB(t)
	scheme := runtime.NewScheme()
	requireNoError(t, storagev1alpha1.AddToScheme(scheme))
	requireNoError(t, workspacev1alpha1.AddToScheme(scheme))
	requireNoError(t, appsv1alpha1.AddToScheme(scheme))
	entered := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	k8s := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
		if _, ok := list.(*storagev1alpha1.ManagedClusterList); ok {
			close(entered)
			<-ctx.Done()
			return ctx.Err()
		}
		return c.List(ctx, list, opts...)
	}}).Build()
	g := NewResourceGateway(db, k8s)
	go func() { defer close(done); g.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("worker did not stop after cancellation")
		}
	})
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("initial sweep did not start")
	}
	requestCtx, requestCancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer requestCancel()
	start := time.Now()
	if err := g.Ready(requestCtx); err != nil {
		t.Fatalf("readiness must not wait for external sweep: %v (elapsed %s)", err, time.Since(start))
	}
	t.Logf("ready while initial external sweep remains blocked: %s", time.Since(start))
}
func TestResourceGatewayReadyAfterSweepErrorPreservesDurableReads(t *testing.T) {
	db := resourceDB(t)
	_, project := createOwnershipFixture(t, db, "restart", "restart-project")
	before := NewResourceGateway(db, nil)
	op, err := before.Create(context.Background(), model.ResourceWorkspace, ResourceInput{Name: "durable", ProjectID: project.PublicID, Desired: dto.DesiredState{Workspace: &dto.WorkspaceDesired{Namespace: "durable"}}}, "durable-create")
	requireNoError(t, err)
	scheme := runtime.NewScheme()
	requireNoError(t, storagev1alpha1.AddToScheme(scheme))
	requireNoError(t, workspacev1alpha1.AddToScheme(scheme))
	requireNoError(t, appsv1alpha1.AddToScheme(scheme))
	k8s := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
		if _, ok := list.(*storagev1alpha1.ManagedClusterList); ok {
			return errors.New("one discovery item unavailable")
		}
		return c.List(ctx, list, opts...)
	}}).Build()
	g := NewResourceGateway(db, k8s)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); g.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("worker did not stop")
		}
	})
	deadline := time.Now().Add(2 * time.Second)
	for {
		g.mu.RLock()
		failed := g.lastLoopError != nil
		g.mu.RUnlock()
		if failed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("sweep error not observed")
		}
		time.Sleep(5 * time.Millisecond)
	}
	requireNoError(t, g.Ready(context.Background()))
	start := time.Now()
	view, err := g.Get(context.Background(), op.ResourceID, model.ResourceWorkspace)
	requireNoError(t, err)
	if view.ID != op.ResourceID {
		t.Fatalf("durable ID changed: %s", view.ID)
	}
	views, err := g.List(context.Background(), model.ResourceWorkspace)
	requireNoError(t, err)
	if len(views) != 1 || views[0].ID != op.ResourceID {
		t.Fatalf("durable list lost ID: %#v", views)
	}
	t.Logf("durable GET/List after worker restart and sweep error: %s", time.Since(start))
}
func TestResourceGatewayCanceledWorkerIsUnready(t *testing.T) {
	db := resourceDB(t)
	scheme := runtime.NewScheme()
	requireNoError(t, storagev1alpha1.AddToScheme(scheme))
	requireNoError(t, workspacev1alpha1.AddToScheme(scheme))
	requireNoError(t, appsv1alpha1.AddToScheme(scheme))
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var released sync.Once
	k8s := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
		if _, ok := list.(*storagev1alpha1.ManagedClusterList); ok {
			close(entered)
			<-release
			return ctx.Err()
		}
		return c.List(ctx, list, opts...)
	}}).Build()
	g := NewResourceGateway(db, k8s)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { defer close(done); g.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		released.Do(func() { close(release) })
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("canceled worker did not return")
		}
	})
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("worker did not enter sweep")
	}
	requireNoError(t, g.Ready(context.Background()))
	cancel()
	if err := g.Ready(context.Background()); err == nil {
		t.Fatal("canceled worker must be unready even while sweep is still blocked")
	}
	released.Do(func() { close(release) })
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("worker did not stop")
	}
	if err := g.Ready(context.Background()); err == nil {
		t.Fatal("stopped worker must be unready")
	}
}
func TestResourceGatewayWaitsFullIntervalAfterSlowSweep(t *testing.T) {
	db := resourceDB(t)
	scheme := runtime.NewScheme()
	requireNoError(t, storagev1alpha1.AddToScheme(scheme))
	requireNoError(t, workspacev1alpha1.AddToScheme(scheme))
	requireNoError(t, appsv1alpha1.AddToScheme(scheme))
	finished, next := make(chan time.Time, 1), make(chan time.Time, 1)
	visits := 0
	k8s := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
		if _, ok := list.(*storagev1alpha1.ManagedClusterList); ok {
			visits++
			if visits == 1 {
				timer := time.NewTimer(2200 * time.Millisecond)
				defer timer.Stop()
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-timer.C:
				}
				finished <- time.Now()
			} else if visits == 2 {
				next <- time.Now()
			}
		}
		return c.List(ctx, list, opts...)
	}}).Build()
	g := NewResourceGateway(db, k8s)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); g.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("worker cancellation did not stop promptly")
		}
	})
	var end, start time.Time
	select {
	case end = <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("slow sweep did not finish")
	}
	select {
	case start = <-next:
	case <-time.After(5 * time.Second):
		t.Fatal("next sweep did not start")
	}
	gap := start.Sub(end)
	t.Logf("gap after overrun sweep: %s", gap)
	if gap < 2*time.Second {
		t.Fatalf("overrun sweep hot-looped: gap=%s, want full 2s interval", gap)
	}
	canceled := time.Now()
	cancel()
	select {
	case <-done:
		t.Logf("worker cancellation: %s", time.Since(canceled))
	case <-time.After(time.Second):
		t.Fatal("worker did not stop promptly")
	}
}
func TestResourceGatewayUninitializedDBIsUnready(t *testing.T) {
	g := NewResourceGateway(nil, fake.NewClientBuilder().Build())
	defer func() {
		if p := recover(); p != nil {
			t.Fatalf("uninitialized database must return unready rather than panic: %v", p)
		}
	}()
	if err := g.Ready(context.Background()); err == nil {
		t.Fatal("uninitialized database accepted")
	}
}
func TestResourceGatewayReadinessDependenciesRemainRequired(t *testing.T) {
	db := resourceDB(t)
	k8s := fake.NewClientBuilder().Build()
	g := NewResourceGateway(db, k8s)
	if err := g.Ready(context.Background()); err == nil {
		t.Fatal("worker not started must remain unready")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	g.Run(canceled)
	if err := g.Ready(context.Background()); err == nil {
		t.Fatal("already-canceled worker must remain unready")
	}
	g.mu.Lock()
	g.workerStarted = true
	g.workerContext = context.Background()
	g.mu.Unlock()
	requireNoError(t, g.Ready(context.Background()))
	sqlDB, err := db.DB()
	requireNoError(t, err)
	requireNoError(t, sqlDB.Close())
	if err := g.Ready(context.Background()); err == nil {
		t.Fatal("unavailable database must remain unready")
	}
	if err := NewResourceGateway(db, nil).Ready(context.Background()); err == nil {
		t.Fatal("missing Kubernetes client must remain unready")
	}
}

func TestGatewayRejectsUnsupportedRolloutBeforePersistence(t *testing.T) {
	// A nil DB deliberately proves this invalid input never reaches DB/outbox code.
	g := NewResourceGateway(nil, nil)
	for _, raw := range []string{`{"provider":"Kruise","type":"Canary","canary":{"steps":[{"weight":20}]}}`, `{"provider":"Kumquat","type":"Canary","canary":{"steps":[{"replicas":1}]}}`, `{"provider":"Kruise","type":"BlueGreen","blueGreen":{"activeService":"active","promotionPolicy":"Automatic","previewService":"preview"}}`} {
		_, err := g.Create(context.Background(), model.ResourceApplication, ResourceInput{Name: "bad", Desired: dto.DesiredState{Application: &dto.ApplicationDesired{Workload: dto.WorkloadRef{APIVersion: "apps/v1", Kind: "StatefulSet"}, Template: dto.PodTemplate{Containers: []dto.Container{{Name: "app", Image: "nginx"}}}, RolloutStrategy: rolloutFromJSON(t, raw)}}}, "invalid-rollout")
		if err == nil {
			t.Fatalf("invalid rollout persisted: %s", raw)
		}
	}
}

func TestResourceGatewayStaleMissingSnapshotDoesNotCancelDelete(t *testing.T) {
	for _, kind := range []string{model.ResourceWorkspace, model.ResourceApplication} {
		t.Run(kind, func(t *testing.T) {
			db := resourceDB(t)
			_, project := createOwnershipFixture(t, db, "team", "project")
			scheme := runtime.NewScheme()
			requireNoError(t, workspacev1alpha1.AddToScheme(scheme))
			requireNoError(t, appsv1alpha1.AddToScheme(scheme))
			gateway := NewResourceGateway(db, fake.NewClientBuilder().WithScheme(scheme).Build())
			ctx := context.Background()
			workspace, err := gateway.Create(ctx, model.ResourceWorkspace, ResourceInput{Name: "workspace", ProjectID: project.PublicID, Desired: dto.DesiredState{Workspace: &dto.WorkspaceDesired{Namespace: "tenant"}}}, "create-workspace")
			requireNoError(t, err)
			resourceID := workspace.ResourceID
			if kind == model.ResourceApplication {
				requireNoError(t, gateway.ReconcileOne(ctx))
				app, err := gateway.Create(ctx, model.ResourceApplication, ResourceInput{Name: "application", WorkspaceID: workspace.ResourceID, Desired: dto.DesiredState{Application: &dto.ApplicationDesired{Workload: dto.WorkloadRef{APIVersion: "apps/v1", Kind: "Deployment"}, Template: dto.PodTemplate{Containers: []dto.Container{{Name: "app", Image: "nginx"}}}}}}, "create-application")
				requireNoError(t, err)
				resourceID = app.ResourceID
			}
			// SyncObserved can have read this snapshot before Delete commits, then
			// receive Engine NotFound before the delete event is reconciled.
			var snapshot model.ResourceRecord
			requireNoError(t, db.First(&snapshot, "id = ?", resourceID).Error)
			deleteOp, err := gateway.Delete(ctx, resourceID, kind, "delete-resource")
			requireNoError(t, err)
			requireNoError(t, gateway.markMissingAndRepair(ctx, snapshot))
			var current model.ResourceRecord
			requireNoError(t, db.First(&current, "id = ?", resourceID).Error)
			if current.SyncState != "deleting" {
				t.Fatalf("stale missing snapshot canceled accepted deletion: sync_state=%q", current.SyncState)
			}
			requireNoError(t, gateway.ReconcileOne(ctx)) // stale create apply is discarded
			requireNoError(t, gateway.ReconcileOne(ctx)) // accepted delete archives missing projection
			finished, err := gateway.Operation(ctx, deleteOp.ID)
			requireNoError(t, err)
			if finished.State != "succeeded" {
				t.Fatalf("delete operation state=%q error=%q", finished.State, finished.Error)
			}
			if _, err := gateway.Get(ctx, resourceID, kind); !errors.Is(err, gorm.ErrRecordNotFound) {
				t.Fatalf("deleted resource remains visible: %v", err)
			}
		})
	}
}

func TestResourceGatewayStaleMissingSnapshotDoesNotQueueRepairForNewRevision(t *testing.T) {
	db := resourceDB(t)
	_, project := createOwnershipFixture(t, db, "team", "project")
	scheme := runtime.NewScheme()
	requireNoError(t, workspacev1alpha1.AddToScheme(scheme))
	gateway := NewResourceGateway(db, fake.NewClientBuilder().WithScheme(scheme).Build())
	ctx := context.Background()
	op, err := gateway.Create(ctx, model.ResourceWorkspace, ResourceInput{Name: "workspace", ProjectID: project.PublicID, Desired: dto.DesiredState{Workspace: &dto.WorkspaceDesired{Namespace: "before"}}}, "create-workspace")
	requireNoError(t, err)
	requireNoError(t, gateway.ReconcileOne(ctx))
	var snapshot model.ResourceRecord
	requireNoError(t, db.First(&snapshot, "id = ?", op.ResourceID).Error)
	_, err = gateway.Update(ctx, op.ResourceID, model.ResourceWorkspace, ResourceInput{Desired: dto.DesiredState{Workspace: &dto.WorkspaceDesired{Namespace: "after"}}}, "update-workspace")
	requireNoError(t, err)
	requireNoError(t, gateway.ReconcileOne(ctx))
	var before int64
	requireNoError(t, db.Model(&model.Operation{}).Where("resource_id = ?", op.ResourceID).Count(&before).Error)
	requireNoError(t, gateway.markMissingAndRepair(ctx, snapshot))
	var after int64
	requireNoError(t, db.Model(&model.Operation{}).Where("resource_id = ?", op.ResourceID).Count(&after).Error)
	if after != before {
		t.Fatalf("stale revision queued a repair: operations before=%d after=%d", before, after)
	}
	var current model.ResourceRecord
	requireNoError(t, db.First(&current, "id = ?", op.ResourceID).Error)
	if current.DesiredRevision != snapshot.DesiredRevision+1 || current.SyncState != "synced" {
		t.Fatalf("stale missing snapshot changed newer revision: revision=%d sync_state=%q", current.DesiredRevision, current.SyncState)
	}
}

func TestResourceGatewayStaleRepairSnapshotSkipsArchivedResource(t *testing.T) {
	db := resourceDB(t)
	_, project := createOwnershipFixture(t, db, "team", "project")
	scheme := runtime.NewScheme()
	requireNoError(t, workspacev1alpha1.AddToScheme(scheme))
	gateway := NewResourceGateway(db, fake.NewClientBuilder().WithScheme(scheme).Build())
	ctx := context.Background()
	op, err := gateway.Create(ctx, model.ResourceWorkspace, ResourceInput{Name: "workspace", ProjectID: project.PublicID, Desired: dto.DesiredState{Workspace: &dto.WorkspaceDesired{Namespace: "tenant"}}}, "create-workspace")
	requireNoError(t, err)
	requireNoError(t, gateway.ReconcileOne(ctx))
	var snapshot model.ResourceRecord
	requireNoError(t, db.First(&snapshot, "id = ?", op.ResourceID).Error)
	_, err = gateway.Delete(ctx, op.ResourceID, model.ResourceWorkspace, "delete-workspace")
	requireNoError(t, err)
	requireNoError(t, gateway.ReconcileOne(ctx))
	var before int64
	requireNoError(t, db.Model(&model.Operation{}).Where("resource_id = ?", op.ResourceID).Count(&before).Error)
	requireNoError(t, gateway.enqueueRepair(ctx, snapshot))
	var after int64
	requireNoError(t, db.Model(&model.Operation{}).Where("resource_id = ?", op.ResourceID).Count(&after).Error)
	if after != before {
		t.Fatalf("archived resource queued a stale repair: operations before=%d after=%d", before, after)
	}
}

func TestResourceGatewayTransientDeleteRetryRemainsEligible(t *testing.T) {
	db := resourceDB(t)
	_, project := createOwnershipFixture(t, db, "team", "project")
	scheme := runtime.NewScheme()
	requireNoError(t, workspacev1alpha1.AddToScheme(scheme))
	deleteAttempts := 0
	k8s := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{Delete: func(ctx context.Context, actual client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
		deleteAttempts++
		if deleteAttempts == 1 {
			return errors.New("temporary engine delete failure")
		}
		return actual.Delete(ctx, obj, opts...)
	}}).Build()
	gateway := NewResourceGateway(db, k8s)
	ctx := context.Background()
	op, err := gateway.Create(ctx, model.ResourceWorkspace, ResourceInput{Name: "workspace", ProjectID: project.PublicID, Desired: dto.DesiredState{Workspace: &dto.WorkspaceDesired{Namespace: "tenant"}}}, "create-workspace")
	requireNoError(t, err)
	requireNoError(t, gateway.ReconcileOne(ctx))
	deleteOp, err := gateway.Delete(ctx, op.ResourceID, model.ResourceWorkspace, "delete-workspace")
	requireNoError(t, err)
	requireNoError(t, gateway.ReconcileOne(ctx))
	retrying, err := gateway.Operation(ctx, deleteOp.ID)
	requireNoError(t, err)
	if retrying.State != "retrying" {
		t.Fatalf("transient delete operation state=%q", retrying.State)
	}
	var current model.ResourceRecord
	requireNoError(t, db.First(&current, "id = ?", op.ResourceID).Error)
	if current.SyncState != "deleting" {
		t.Fatalf("transient delete lost retry eligibility: sync_state=%q", current.SyncState)
	}
	requireNoError(t, db.Model(&model.OutboxEvent{}).Where("operation_id = ?", deleteOp.ID).Update("available_at", time.Now().Add(-time.Second)).Error)
	requireNoError(t, gateway.ReconcileOne(ctx))
	finished, err := gateway.Operation(ctx, deleteOp.ID)
	requireNoError(t, err)
	if deleteAttempts != 2 || finished.State != "succeeded" || finished.Error != "" {
		t.Fatalf("delete retry attempts=%d state=%q error=%q", deleteAttempts, finished.State, finished.Error)
	}
	if _, err := gateway.Get(ctx, op.ResourceID, model.ResourceWorkspace); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("successfully retried deletion remains visible: %v", err)
	}
}

func TestResourceGatewayTerminalDeleteFailureRemainsVisible(t *testing.T) {
	db := resourceDB(t)
	_, project := createOwnershipFixture(t, db, "team", "project")
	scheme := runtime.NewScheme()
	requireNoError(t, workspacev1alpha1.AddToScheme(scheme))
	k8s := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{Delete: func(context.Context, client.WithWatch, client.Object, ...client.DeleteOption) error {
		return errors.New("persistent engine delete failure")
	}}).Build()
	gateway := NewResourceGateway(db, k8s)
	ctx := context.Background()
	op, err := gateway.Create(ctx, model.ResourceWorkspace, ResourceInput{Name: "workspace", ProjectID: project.PublicID, Desired: dto.DesiredState{Workspace: &dto.WorkspaceDesired{Namespace: "tenant"}}}, "create-workspace")
	requireNoError(t, err)
	requireNoError(t, gateway.ReconcileOne(ctx))
	deleteOp, err := gateway.Delete(ctx, op.ResourceID, model.ResourceWorkspace, "delete-workspace")
	requireNoError(t, err)
	for attempt := 1; attempt <= maxOutboxAttempts; attempt++ {
		requireNoError(t, db.Model(&model.OutboxEvent{}).Where("operation_id = ?", deleteOp.ID).Update("available_at", time.Now().Add(-time.Second)).Error)
		requireNoError(t, gateway.ReconcileOne(ctx))
		var current model.ResourceRecord
		requireNoError(t, db.First(&current, "id = ?", op.ResourceID).Error)
		expectedState := "deleting"
		if attempt == maxOutboxAttempts {
			expectedState = "failed"
		}
		if current.SyncState != expectedState || current.ArchivedAt != nil {
			t.Fatalf("attempt %d resource state=%q archived=%v", attempt, current.SyncState, current.ArchivedAt)
		}
	}
	finished, err := gateway.Operation(ctx, deleteOp.ID)
	requireNoError(t, err)
	if finished.State != "failed" || finished.Error != "persistent engine delete failure" {
		t.Fatalf("terminal delete operation state=%q error=%q", finished.State, finished.Error)
	}
	var event model.OutboxEvent
	requireNoError(t, db.First(&event, "operation_id = ?", deleteOp.ID).Error)
	if event.ProcessedAt == nil || event.Attempts != maxOutboxAttempts {
		t.Fatalf("terminal delete event processed=%v attempts=%d", event.ProcessedAt, event.Attempts)
	}
	if _, err := gateway.Get(ctx, op.ResourceID, model.ResourceWorkspace); err != nil {
		t.Fatalf("failed deletion should remain visible for a new explicit request: %v", err)
	}
}

// A resource found in Engine and never adopted leaves the projection with
// its Engine object, instead of waiting for an adoption that cannot happen.
func TestDiscoveredResourceLeavesWithItsEngineObject(t *testing.T) {
	db := resourceDB(t)
	scheme := runtime.NewScheme()
	requireNoError(t, workspacev1alpha1.AddToScheme(scheme))
	requireNoError(t, appsv1alpha1.AddToScheme(scheme))
	template, _ := json.Marshal(map[string]interface{}{"spec": map[string]interface{}{"containers": []interface{}{map[string]interface{}{"name": "app", "image": "nginx"}}}})
	workspace := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "probe-ws"}, Spec: workspacev1alpha1.WorkspaceSpec{Name: "probe"}}
	application := &appsv1alpha1.Application{ObjectMeta: metav1.ObjectMeta{Name: "probe-app", Namespace: "probe"}, Spec: appsv1alpha1.ApplicationSpec{Workload: appsv1alpha1.WorkloadGVK{APIVersion: "apps/v1", Kind: "Deployment"}, Template: runtime.RawExtension{Raw: template}}}
	k8s := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace, application).Build()
	g := NewResourceGateway(db, k8s)
	ctx := context.Background()
	requireNoError(t, g.DiscoverEngineResources(ctx))
	var app model.ResourceRecord
	requireNoError(t, db.Where("kind = ? AND engine_name = ?", model.ResourceApplication, "probe-app").First(&app).Error)

	requireNoError(t, k8s.Delete(ctx, application))
	requireNoError(t, k8s.Delete(ctx, workspace))
	requireNoError(t, g.SyncObserved(ctx))

	var active int64
	requireNoError(t, resourceActive(db.Model(&model.ResourceRecord{})).Where("kind IN ?", []string{model.ResourceWorkspace, model.ResourceApplication}).Count(&active).Error)
	if active != 0 {
		t.Fatalf("vanished discovered resources remain listed: %d", active)
	}
	if _, err := g.Get(ctx, app.ID, model.ResourceApplication); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("vanished discovered application remains visible: %v", err)
	}

	// Found again later, it is discovered afresh.
	workspace.ResourceVersion = ""
	requireNoError(t, k8s.Create(ctx, workspace))
	requireNoError(t, g.DiscoverEngineResources(ctx))
	requireNoError(t, resourceActive(db.Model(&model.ResourceRecord{})).Where("kind = ? AND engine_name = ? AND state = ?", model.ResourceWorkspace, "probe-ws", "unassigned").Count(&active).Error)
	if active != 1 {
		t.Fatalf("expected the workspace discovered again, got %d", active)
	}
}

// A resource deleted here is archived as soon as Engine accepts the delete;
// while its Engine object finishes deleting it is not discovered again.
func TestDeletingEngineObjectIsNotDiscovered(t *testing.T) {
	db := resourceDB(t)
	scheme := runtime.NewScheme()
	requireNoError(t, workspacev1alpha1.AddToScheme(scheme))
	requireNoError(t, appsv1alpha1.AddToScheme(scheme))
	now := metav1.Now()
	workspace := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "leaving", DeletionTimestamp: &now, Finalizers: []string{"kumquat.io/cleanup"}}}
	k8s := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace).Build()
	requireNoError(t, NewResourceGateway(db, k8s).DiscoverEngineResources(context.Background()))
	var count int64
	requireNoError(t, db.Model(&model.ResourceRecord{}).Where("engine_name = ?", "leaving").Count(&count).Error)
	if count != 0 {
		t.Fatalf("a workspace being deleted was discovered")
	}
}
