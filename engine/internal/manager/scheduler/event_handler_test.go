package scheduler

import (
	"context"
	"fmt"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	schedcache "github.com/fize/kumquat/engine/internal/manager/scheduler/cache"
	"github.com/fize/kumquat/engine/internal/manager/scheduler/queue"
	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	workspacev1alpha1 "github.com/fize/kumquat/engine/pkg/apis/workspace/v1alpha1"
)

// Test fakes

type fakeCache struct {
	addCalls    int
	updateCalls int
	removeCalls int

	addErr error

	removedNames []string
}

func (c *fakeCache) AddCluster(cluster *clusterv1alpha1.ManagedCluster) error {
	c.addCalls++
	if c.addErr != nil {
		return c.addErr
	}
	return nil
}

func (c *fakeCache) UpdateCluster(oldCluster, newCluster *clusterv1alpha1.ManagedCluster) error {
	c.updateCalls++
	return nil
}

func (c *fakeCache) RemoveCluster(cluster *clusterv1alpha1.ManagedCluster) error {
	c.removeCalls++
	if cluster != nil {
		c.removedNames = append(c.removedNames, cluster.Name)
	}
	return nil
}

func (c *fakeCache) Snapshot() *schedcache.Snapshot {
	return &schedcache.Snapshot{Clusters: map[string]*schedcache.ClusterInfo{}}
}

func (c *fakeCache) AssumeApplication(app *appsv1alpha1.Application, clusterName string, replicas int32) error {
	return nil
}

func (c *fakeCache) ForgetApplication(app *appsv1alpha1.Application, clusterName string, replicas int32) error {
	return nil
}

func (c *fakeCache) RemoveAssumedApplication(appKey string) {}

type fakeQueue struct {
	adds    []types.NamespacedName
	deletes []types.NamespacedName
}

func (q *fakeQueue) Add(app *appsv1alpha1.Application) {
	q.adds = append(q.adds, types.NamespacedName{Namespace: app.Namespace, Name: app.Name})
}

func (q *fakeQueue) AddUnschedulableIfNotPresent(app *appsv1alpha1.Application, pInfo *queue.QueuedApplicationInfo) error {
	return nil
}

func (q *fakeQueue) Pop() (*appsv1alpha1.Application, error) { return nil, fmt.Errorf("not used") }

func (q *fakeQueue) Done(app *appsv1alpha1.Application)                            {}
func (q *fakeQueue) Forget(app *appsv1alpha1.Application)                          {}
func (q *fakeQueue) Requeue(app *appsv1alpha1.Application)                         {}
func (q *fakeQueue) RequeueAfter(app *appsv1alpha1.Application, delay interface{}) {}
func (q *fakeQueue) Update(oldApp, newApp *appsv1alpha1.Application)               {}

func (q *fakeQueue) Delete(app *appsv1alpha1.Application) {
	q.deletes = append(q.deletes, types.NamespacedName{Namespace: app.Namespace, Name: app.Name})
}

func (q *fakeQueue) Len() int { return 0 }
func (q *fakeQueue) Run()     {}
func (q *fakeQueue) Close()   {}

// Tests

func TestNeedsScheduling(t *testing.T) {
	base := &appsv1alpha1.Application{}

	app1 := base.DeepCopy()
	app1.Status.SchedulingPhase = ""
	if !needsScheduling(app1) {
		t.Fatalf("expected pending when phase empty and no placement")
	}

	app2 := base.DeepCopy()
	app2.Status.SchedulingPhase = appsv1alpha1.Pending
	if !needsScheduling(app2) {
		t.Fatalf("expected pending when phase Pending and no placement")
	}

	app3 := base.DeepCopy()
	app3.Status.SchedulingPhase = appsv1alpha1.Scheduled
	if needsScheduling(app3) {
		t.Fatalf("expected not pending when phase Scheduled")
	}

	app4 := base.DeepCopy()
	app4.Status.SchedulingPhase = appsv1alpha1.Pending
	app4.Status.Placement.Topology = []appsv1alpha1.ClusterTopology{{Name: "c1", Replicas: 1}}
	if !needsScheduling(app4) {
		t.Fatalf("expected an application released from a deleted cluster (Pending with the rest of its placement) to be scheduled again")
	}

	// Test Scaling Logic
	app5 := base.DeepCopy()
	app5.Status.SchedulingPhase = appsv1alpha1.Scheduled
	app5.Spec.Replicas = ptrInt32(5)
	app5.Status.Placement.Topology = []appsv1alpha1.ClusterTopology{{Name: "c1", Replicas: 3}}
	if !needsScheduling(app5) {
		t.Fatalf("expected scheduling needed when replicas differ (5 desired vs 3 scheduled)")
	}

	app6 := base.DeepCopy()
	app6.Status.SchedulingPhase = appsv1alpha1.Scheduled
	app6.Spec.Replicas = ptrInt32(5)
	app6.Status.Placement.Topology = []appsv1alpha1.ClusterTopology{{Name: "c1", Replicas: 3}, {Name: "c2", Replicas: 2}}
	if needsScheduling(app6) {
		t.Fatalf("expected not scheduling needed when replicas match (5 vs 3+2)")
	}
}

func TestAppReconciler_Reconcile_AddsPendingToQueue(t *testing.T) {
	ctx := context.Background()
	scheme := testScheme(t)

	app := &appsv1alpha1.Application{}
	app.Namespace = "default"
	app.Name = "app1"
	app.Spec.Replicas = ptrInt32(1)
	app.Status.SchedulingPhase = appsv1alpha1.Pending

	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(app).Build()
	q := &fakeQueue{}
	fc := &fakeCache{}

	r := &AppReconciler{Client: c, Queue: q, Cache: fc}
	_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "app1"}})
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	if len(q.adds) != 1 || q.adds[0].Name != "app1" {
		t.Fatalf("expected app enqueued once, got %+v", q.adds)
	}
}

func TestAppReconciler_Reconcile_DeleteNotFoundFromQueue(t *testing.T) {
	ctx := context.Background()
	scheme := testScheme(t)

	c := fake.NewClientBuilder().WithScheme(scheme).Build()
	q := &fakeQueue{}
	fc := &fakeCache{}

	r := &AppReconciler{Client: c, Queue: q, Cache: fc}
	_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "missing"}})
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	if len(q.deletes) != 1 || q.deletes[0].Name != "missing" {
		t.Fatalf("expected delete called once, got %+v", q.deletes)
	}
}

func TestClusterReconciler_Reconcile_AddOrUpdateCache(t *testing.T) {
	ctx := context.Background()
	scheme := testScheme(t)

	cluster := &clusterv1alpha1.ManagedCluster{}
	cluster.Name = "c1"

	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cluster).Build()
	fc := &fakeCache{}

	r := &ClusterReconciler{Client: c, Cache: fc}
	_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: "c1"}})
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if fc.addCalls != 1 {
		t.Fatalf("expected AddCluster called once, got %d", fc.addCalls)
	}
	if fc.updateCalls != 0 {
		t.Fatalf("expected UpdateCluster not called, got %d", fc.updateCalls)
	}
}

func TestClusterReconciler_Reconcile_UpdateWhenAddFails(t *testing.T) {
	ctx := context.Background()
	scheme := testScheme(t)

	cluster := &clusterv1alpha1.ManagedCluster{}
	cluster.Name = "c1"

	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cluster).Build()
	fc := &fakeCache{addErr: fmt.Errorf("already exists")}

	r := &ClusterReconciler{Client: c, Cache: fc}
	_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: "c1"}})
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if fc.addCalls != 1 {
		t.Fatalf("expected AddCluster called once, got %d", fc.addCalls)
	}
	if fc.updateCalls != 1 {
		t.Fatalf("expected UpdateCluster called once, got %d", fc.updateCalls)
	}
}

func TestClusterReconciler_Reconcile_RemovesDeletedCluster(t *testing.T) {
	ctx := context.Background()
	scheme := testScheme(t)

	ts := metav1.NewTime(time.Now())
	cluster := &clusterv1alpha1.ManagedCluster{}
	cluster.Name = "c1"
	cluster.DeletionTimestamp = &ts
	cluster.Finalizers = []string{"test-finalizer"} // Add finalizer so fake client accepts it

	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cluster).Build()
	fc := &fakeCache{}

	r := &ClusterReconciler{Client: c, Cache: fc}
	_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: "c1"}})
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if fc.removeCalls != 1 {
		t.Fatalf("expected RemoveCluster called once, got %d", fc.removeCalls)
	}
	if len(fc.removedNames) != 1 || fc.removedNames[0] != "c1" {
		t.Fatalf("expected removed c1, got %+v", fc.removedNames)
	}
}

func TestClusterReconciler_Reconcile_RemovesMissingCluster(t *testing.T) {
	ctx := context.Background()
	scheme := testScheme(t)

	c := fake.NewClientBuilder().WithScheme(scheme).Build()
	fc := &fakeCache{}

	r := &ClusterReconciler{Client: c, Cache: fc}
	_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: "missing"}})
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if fc.removeCalls != 1 {
		t.Fatalf("expected RemoveCluster called once, got %d", fc.removeCalls)
	}
}

func TestClusterReconciler_Reconcile_RemovesMissingCluster_NoRemovedName(t *testing.T) {
	// Extra assertion: missing cluster should still call RemoveCluster even if no object existed.
	ctx := context.Background()
	scheme := testScheme(t)

	c := fake.NewClientBuilder().WithScheme(scheme).Build()
	fc := &fakeCache{}

	r := &ClusterReconciler{Client: c, Cache: fc}
	_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: "missing"}})
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if fc.removeCalls != 1 {
		t.Fatalf("expected RemoveCluster called once, got %d", fc.removeCalls)
	}
	if len(fc.removedNames) != 1 || fc.removedNames[0] != "missing" {
		// In the not-found path, reconciler passes a dummy object with Name set.
		t.Fatalf("expected removedNames contains 'missing', got %+v", fc.removedNames)
	}
}

// Applications placed on a cluster that is gone lose that part of their
// placement and are scheduled again; others are untouched.
func TestClusterReconciler_ReleasesApplicationsFromADeletedCluster(t *testing.T) {
	ctx := context.Background()
	scheme := testScheme(t)
	placed := &appsv1alpha1.Application{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "team"},
		Status: appsv1alpha1.ApplicationStatus{
			SchedulingPhase: appsv1alpha1.Scheduled,
			Placement:       appsv1alpha1.PlacementStatus{Topology: []appsv1alpha1.ClusterTopology{{Name: "gone", Replicas: 2}, {Name: "kept", Replicas: 1}}},
		},
	}
	elsewhere := &appsv1alpha1.Application{
		ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "team"},
		Status: appsv1alpha1.ApplicationStatus{
			SchedulingPhase: appsv1alpha1.Scheduled,
			Placement:       appsv1alpha1.PlacementStatus{Topology: []appsv1alpha1.ClusterTopology{{Name: "kept", Replicas: 1}}},
		},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(placed, elsewhere).WithStatusSubresource(placed, elsewhere).Build()
	r := &ClusterReconciler{Client: c, Cache: &fakeCache{}}

	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: "gone"}}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	var got appsv1alpha1.Application
	if err := c.Get(ctx, types.NamespacedName{Namespace: "team", Name: "web"}, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Status.Placement.Topology) != 1 || got.Status.Placement.Topology[0].Name != "kept" {
		t.Fatalf("expected only the kept cluster to remain, got %+v", got.Status.Placement.Topology)
	}
	if got.Status.SchedulingPhase != appsv1alpha1.Pending || !needsScheduling(&got) {
		t.Fatalf("expected the application to be scheduled again, phase %q", got.Status.SchedulingPhase)
	}
	if err := c.Get(ctx, types.NamespacedName{Namespace: "team", Name: "api"}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.SchedulingPhase != appsv1alpha1.Scheduled {
		t.Fatalf("an application on other clusters must be untouched, phase %q", got.Status.SchedulingPhase)
	}
}

// A cluster that becomes schedulable, or is relabelled, wakes the
// applications waiting for a placement; heartbeats alone do not.
func TestClusterReconciler_WakesWaitingApplications(t *testing.T) {
	ctx := context.Background()
	scheme := testScheme(t)
	waiting := &appsv1alpha1.Application{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "team"},
		Status:     appsv1alpha1.ApplicationStatus{SchedulingPhase: appsv1alpha1.Pending},
	}
	scheduled := &appsv1alpha1.Application{
		ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "team"},
		Status: appsv1alpha1.ApplicationStatus{
			SchedulingPhase: appsv1alpha1.Scheduled,
			Placement:       appsv1alpha1.PlacementStatus{Topology: []appsv1alpha1.ClusterTopology{{Name: "c1", Replicas: 1}}},
		},
	}
	cluster := &clusterv1alpha1.ManagedCluster{
		ObjectMeta: metav1.ObjectMeta{Name: "c1"},
		Spec:       clusterv1alpha1.ManagedClusterSpec{ConnectionMode: clusterv1alpha1.ClusterConnectionModeEdge},
		Status:     clusterv1alpha1.ManagedClusterStatus{State: clusterv1alpha1.ClusterPending},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(waiting, scheduled, cluster).WithStatusSubresource(cluster).Build()
	q := &fakeQueue{}
	r := &ClusterReconciler{Client: c, Cache: &fakeCache{}, Queue: q}
	reconcile := func() {
		t.Helper()
		if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: "c1"}}); err != nil {
			t.Fatalf("reconcile: %v", err)
		}
	}
	update := func(mutate func(*clusterv1alpha1.ManagedCluster)) {
		t.Helper()
		var current clusterv1alpha1.ManagedCluster
		if err := c.Get(ctx, types.NamespacedName{Name: "c1"}, &current); err != nil {
			t.Fatal(err)
		}
		// Update returns the stored status, so apply the change again for
		// the status write.
		mutate(&current)
		if err := c.Update(ctx, &current); err != nil {
			t.Fatal(err)
		}
		mutate(&current)
		if err := c.Status().Update(ctx, &current); err != nil {
			t.Fatal(err)
		}
	}

	reconcile()
	if len(q.adds) != 0 {
		t.Fatalf("an unadopted cluster wakes nothing, got %v", q.adds)
	}

	update(func(c *clusterv1alpha1.ManagedCluster) {
		c.Spec.Adopted = true
		c.Status.State = clusterv1alpha1.ClusterReady
	})
	reconcile()
	if len(q.adds) != 1 || q.adds[0].Name != "web" {
		t.Fatalf("expected only the waiting application woken, got %v", q.adds)
	}

	update(func(c *clusterv1alpha1.ManagedCluster) {
		now := metav1.Now()
		c.Status.LastKeepAliveTime = &now
	})
	reconcile()
	if len(q.adds) != 1 {
		t.Fatalf("a heartbeat must not wake applications, got %v", q.adds)
	}

	update(func(c *clusterv1alpha1.ManagedCluster) { c.Labels = map[string]string{"zone": "a"} })
	reconcile()
	if len(q.adds) != 2 {
		t.Fatalf("a relabelled cluster wakes waiting applications, got %v", q.adds)
	}
}

// When a workspace's clusters change, its applications leave the clusters it
// does not reach or no longer selects, keep those it failed to update, and
// those waiting for a cluster are woken.
func TestWorkspaceReconciler_KeepsApplicationsOnProvisionedClusters(t *testing.T) {
	ctx := context.Background()
	scheme := testScheme(t)
	placed := func(name string, clusters ...string) *appsv1alpha1.Application {
		app := &appsv1alpha1.Application{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "team"}}
		app.Spec.Replicas = ptrInt32(int32(len(clusters)))
		app.Status.SchedulingPhase = appsv1alpha1.Scheduled
		for _, c := range clusters {
			app.Status.Placement.Topology = append(app.Status.Placement.Topology, appsv1alpha1.ClusterTopology{Name: c, Replicas: 1})
		}
		return app
	}
	misplaced := placed("web", "hub", "member")
	retained := placed("api", "hub", "flaky")
	leaving := placed("db", "hub", "old")
	waiting := &appsv1alpha1.Application{ObjectMeta: metav1.ObjectMeta{Name: "job", Namespace: "team"}, Status: appsv1alpha1.ApplicationStatus{SchedulingPhase: appsv1alpha1.Pending}}
	other := &appsv1alpha1.Application{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "elsewhere"}}
	other.Status.SchedulingPhase = appsv1alpha1.Scheduled
	other.Status.Placement.Topology = []appsv1alpha1.ClusterTopology{{Name: "member", Replicas: 1}}
	ws := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "team"},
		Status: workspacev1alpha1.WorkspaceStatus{
			AppliedClusters: []string{"hub", "old"},
			FailedClusters: []workspacev1alpha1.ClusterError{
				{Name: "flaky", Message: "connection refused"},
				{Name: "old", Message: "no longer selected"},
			},
		},
	}
	objs := []client.Object{misplaced, retained, leaving, waiting, other, ws}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).WithStatusSubresource(misplaced, retained, leaving, waiting, other).Build()
	q := &fakeQueue{}
	r := &WorkspaceReconciler{Client: c, Queue: q}
	reconcile := func() {
		t.Helper()
		if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: "team"}}); err != nil {
			t.Fatalf("reconcile: %v", err)
		}
	}
	reconcile()

	clustersOf := func(ns, name string) []string {
		t.Helper()
		var app appsv1alpha1.Application
		if err := c.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &app); err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, t := range app.Status.Placement.Topology {
			names = append(names, t.Name)
		}
		return names
	}
	if got := clustersOf("team", "web"); len(got) != 1 || got[0] != "hub" {
		t.Fatalf("expected web released from member, got %v", got)
	}
	if got := clustersOf("team", "db"); len(got) != 1 || got[0] != "hub" {
		t.Fatalf("expected db released from the deselected cluster, got %v", got)
	}
	if got := clustersOf("team", "api"); len(got) != 2 {
		t.Fatalf("a cluster the workspace failed to update keeps its applications, got %v", got)
	}
	if got := clustersOf("elsewhere", "web"); len(got) != 1 {
		t.Fatalf("applications of other namespaces are untouched, got %v", got)
	}
	if len(q.adds) != 1 || q.adds[0].Name != "job" {
		t.Fatalf("expected the waiting application woken, got %v", q.adds)
	}

	// Nothing changed: nothing is woken again.
	reconcile()
	if len(q.adds) != 1 {
		t.Fatalf("an unchanged workspace wakes nothing, got %v", q.adds)
	}
}
