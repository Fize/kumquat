package workspace

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/fize/kumquat/engine/internal/manager/cluster"
	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	storagev1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	workspacev1alpha1 "github.com/fize/kumquat/engine/pkg/apis/workspace/v1alpha1"
	"github.com/fize/kumquat/engine/pkg/constants"
)

type cleanupFixture struct {
	hub, member client.Client
	reconciler  *WorkspaceReconciler
}

// newCleanupFixture runs one Hub cluster labelled env=prod and a workspace
// that selects it, with a quota; extra objects go to the member cluster.
func newCleanupFixture(t *testing.T, namespace string, member ...client.Object) *cleanupFixture {
	t.Helper()
	scheme := setupScheme()
	require.NoError(t, appsv1alpha1.AddToScheme(scheme))
	ws := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "team"},
		Spec: workspacev1alpha1.WorkspaceSpec{
			Name:            namespace,
			ClusterSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"env": "prod"}},
			ResourceConstraints: &workspacev1alpha1.WorkspaceConstraints{
				Quota: &corev1.ResourceQuotaSpec{Hard: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2")}},
			},
		},
	}
	mc := &storagev1alpha1.ManagedCluster{
		ObjectMeta: metav1.ObjectMeta{Name: "c1", Labels: map[string]string{"env": "prod"}},
		Spec: storagev1alpha1.ManagedClusterSpec{
			ConnectionMode: storagev1alpha1.ClusterConnectionModeHub,
			APIServer:      "https://c1.example.test:6443",
			SecretRef:      &corev1.LocalObjectReference{Name: "c1-secret"},
		},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "c1-secret", Namespace: "kumquat-system"},
		Data:       map[string][]byte{"token": []byte("t")},
	}
	hub := fake.NewClientBuilder().WithScheme(scheme).
		WithStatusSubresource(&workspacev1alpha1.Workspace{}, &appsv1alpha1.Application{}).
		WithObjects(ws, mc, secret).Build()
	memberClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(member...).Build()
	cm := cluster.NewClientManager(hub, nil, "kumquat-system")
	cm.ClientCreator = func(*rest.Config, client.Options) (client.Client, error) { return memberClient, nil }
	return &cleanupFixture{hub: hub, member: memberClient, reconciler: &WorkspaceReconciler{Client: hub, Scheme: scheme, ClientManager: cm}}
}

func (f *cleanupFixture) reconcile(t *testing.T) {
	t.Helper()
	_, err := f.reconciler.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "team"}})
	require.NoError(t, err)
}

func (f *cleanupFixture) workspace(t *testing.T) *workspacev1alpha1.Workspace {
	t.Helper()
	var ws workspacev1alpha1.Workspace
	require.NoError(t, f.hub.Get(context.Background(), types.NamespacedName{Name: "team"}, &ws))
	return &ws
}

func (f *cleanupFixture) memberHas(t *testing.T, obj client.Object) bool {
	t.Helper()
	err := f.member.Get(context.Background(), client.ObjectKeyFromObject(obj), obj)
	if apierrors.IsNotFound(err) {
		return false
	}
	require.NoError(t, err)
	return true
}

func quotaIn(namespace string) *corev1.ResourceQuota {
	return &corev1.ResourceQuota{ObjectMeta: metav1.ObjectMeta{Name: "workspace-quota", Namespace: namespace}}
}

// Deleting a workspace removes the namespace it created on each member
// cluster, then lets the workspace go.
func TestWorkspaceDeletionRemovesTheNamespaceItCreated(t *testing.T) {
	ctx := context.Background()
	f := newCleanupFixture(t, "")
	f.reconcile(t)

	ws := f.workspace(t)
	assert.Contains(t, ws.Finalizers, constants.WorkspaceCleanupFinalizer)
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team"}}
	require.True(t, f.memberHas(t, ns))
	assert.Equal(t, "team", ns.Annotations[constants.AnnotationWorkspaceCreated])

	require.NoError(t, f.hub.Delete(ctx, ws))
	f.reconcile(t)

	assert.False(t, f.memberHas(t, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team"}}))
	err := f.hub.Get(ctx, types.NamespacedName{Name: "team"}, &workspacev1alpha1.Workspace{})
	assert.True(t, apierrors.IsNotFound(err), "the workspace is released once cleaned up")
}

// A namespace that existed before the workspace keeps running; the workspace
// only takes back the quota it added.
func TestWorkspaceDeletionKeepsANamespaceItDidNotCreate(t *testing.T) {
	ctx := context.Background()
	existing := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "shared"}}
	f := newCleanupFixture(t, "shared", existing)
	f.reconcile(t)
	require.True(t, f.memberHas(t, quotaIn("shared")))

	require.NoError(t, f.hub.Delete(ctx, f.workspace(t)))
	f.reconcile(t)

	assert.True(t, f.memberHas(t, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "shared"}}))
	assert.False(t, f.memberHas(t, quotaIn("shared")))
}

// A cluster the workspace no longer selects keeps its namespace while
// applications are placed there, and loses it once they move.
func TestWorkspaceReleasesADeselectedClusterOnceApplicationsMove(t *testing.T) {
	ctx := context.Background()
	f := newCleanupFixture(t, "")
	f.reconcile(t)

	app := &appsv1alpha1.Application{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "team"},
		Status: appsv1alpha1.ApplicationStatus{
			Placement: appsv1alpha1.PlacementStatus{Topology: []appsv1alpha1.ClusterTopology{{Name: "c1", Replicas: 1}}},
		},
	}
	require.NoError(t, f.hub.Create(ctx, app))
	app.Status = appsv1alpha1.ApplicationStatus{Placement: appsv1alpha1.PlacementStatus{Topology: []appsv1alpha1.ClusterTopology{{Name: "c1", Replicas: 1}}}}
	require.NoError(t, f.hub.Status().Update(ctx, app))

	var mc storagev1alpha1.ManagedCluster
	require.NoError(t, f.hub.Get(ctx, types.NamespacedName{Name: "c1"}, &mc))
	mc.Labels = map[string]string{"env": "dev"}
	require.NoError(t, f.hub.Update(ctx, &mc))

	f.reconcile(t)
	ws := f.workspace(t)
	assert.Contains(t, ws.Status.AppliedClusters, "c1", "the namespace stays while applications run there")
	require.Len(t, ws.Status.FailedClusters, 1)
	assert.True(t, f.memberHas(t, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team"}}))

	app.Status.Placement.Topology = nil
	require.NoError(t, f.hub.Status().Update(ctx, app))
	f.reconcile(t)
	ws = f.workspace(t)
	assert.NotContains(t, ws.Status.AppliedClusters, "c1")
	assert.Empty(t, ws.Status.FailedClusters)
	assert.False(t, f.memberHas(t, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team"}}))
}

// The quota of each cluster is reported back: the cluster's figures once its
// quota controller counted them, the spec until then.
func TestWorkspaceReportsQuotaUsagePerCluster(t *testing.T) {
	ctx := context.Background()
	f := newCleanupFixture(t, "")
	result, err := f.reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: "team"}})
	require.NoError(t, err)
	assert.Equal(t, quotaRefreshInterval, result.RequeueAfter, "usage is refreshed periodically")

	usage := f.workspace(t).Status.QuotaUsage
	require.Len(t, usage, 1)
	assert.Equal(t, "c1", usage[0].Cluster)
	assert.True(t, usage[0].Hard.Cpu().Equal(resource.MustParse("2")))
	assert.Empty(t, usage[0].Used)

	quota := quotaIn("team")
	require.True(t, f.memberHas(t, quota))
	quota.Status = corev1.ResourceQuotaStatus{
		Hard: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2")},
		Used: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("500m")},
	}
	require.NoError(t, f.member.Update(ctx, quota))
	f.reconcile(t)
	usage = f.workspace(t).Status.QuotaUsage
	require.Len(t, usage, 1)
	assert.True(t, usage[0].Used.Cpu().Equal(resource.MustParse("500m")))
}

// A workspace stops selecting a cluster that is being deleted.
func TestWorkspaceSkipsAClusterBeingDeleted(t *testing.T) {
	ctx := context.Background()
	f := newCleanupFixture(t, "")
	var mc storagev1alpha1.ManagedCluster
	require.NoError(t, f.hub.Get(ctx, types.NamespacedName{Name: "c1"}, &mc))
	mc.Finalizers = []string{constants.ClusterProtectionFinalizer}
	require.NoError(t, f.hub.Update(ctx, &mc))
	require.NoError(t, f.hub.Delete(ctx, &mc))

	f.reconcile(t)
	assert.Empty(t, f.workspace(t).Status.AppliedClusters)
	assert.False(t, f.memberHas(t, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team"}}))
}
