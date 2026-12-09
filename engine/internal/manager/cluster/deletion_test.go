package cluster

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/fize/kumquat/engine/internal/bootstraptoken"
	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	workspacev1alpha1 "github.com/fize/kumquat/engine/pkg/apis/workspace/v1alpha1"
	"github.com/fize/kumquat/engine/pkg/constants"
)

func deletionScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := newClusterScheme(t)
	require.NoError(t, appsv1alpha1.AddToScheme(scheme))
	require.NoError(t, workspacev1alpha1.AddToScheme(scheme))
	return scheme
}

// deleting marks a cluster as already being deleted, held by the protection
// finalizer.
func deleting(c *clusterv1alpha1.ManagedCluster) *clusterv1alpha1.ManagedCluster {
	now := metav1.Now()
	c.Finalizers = []string{constants.ClusterProtectionFinalizer}
	c.DeletionTimestamp = &now
	return c
}

func edgeClusterNamed(name string, adopted bool, state clusterv1alpha1.ClusterState, heartbeat time.Time) *clusterv1alpha1.ManagedCluster {
	beat := metav1.NewTime(heartbeat)
	return &clusterv1alpha1.ManagedCluster{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec:       clusterv1alpha1.ManagedClusterSpec{ConnectionMode: clusterv1alpha1.ClusterConnectionModeEdge, Adopted: adopted},
		Status:     clusterv1alpha1.ManagedClusterStatus{State: state, LastKeepAliveTime: &beat},
	}
}

func bootstrapToken(cluster, claimedBy string) *corev1.Secret {
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
		Name:        bootstraptoken.SecretName(cluster),
		Namespace:   bootstraptoken.Namespace,
		Annotations: map[string]string{bootstraptoken.ClusterAnnotation: claimedBy},
	}}
}

func reconcileCluster(t *testing.T, r *ClusterReconciler, name string) ctrl.Result {
	t.Helper()
	result, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: name}})
	require.NoError(t, err)
	return result
}

func blockedReason(t *testing.T, cl client.Client, name string) string {
	t.Helper()
	var got clusterv1alpha1.ManagedCluster
	require.NoError(t, cl.Get(context.Background(), types.NamespacedName{Name: name}, &got))
	cond := meta.FindStatusCondition(got.Status.Conditions, constants.ConditionDeletionBlocked)
	require.NotNil(t, cond, "a blocked deletion explains itself")
	return cond.Reason
}

func clusterGone(t *testing.T, cl client.Client, name string) bool {
	t.Helper()
	err := cl.Get(context.Background(), types.NamespacedName{Name: name}, &clusterv1alpha1.ManagedCluster{})
	return apierrors.IsNotFound(err)
}

func TestClusterReconciler_ProtectsEveryCluster(t *testing.T) {
	scheme := deletionScheme(t)
	cluster := edgeClusterNamed("edge", false, "", time.Now())
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cluster).WithStatusSubresource(cluster).Build()
	reconcileCluster(t, &ClusterReconciler{Client: cl, Scheme: scheme}, "edge")

	var got clusterv1alpha1.ManagedCluster
	require.NoError(t, cl.Get(context.Background(), types.NamespacedName{Name: "edge"}, &got))
	assert.Contains(t, got.Finalizers, constants.ClusterProtectionFinalizer)
}

// A Hub cluster is released only once no application is placed on it and
// every workspace has removed its namespace from it.
func TestClusterReconciler_HubDeletionWaitsForApplicationsAndWorkspaces(t *testing.T) {
	ctx := context.Background()
	scheme := deletionScheme(t)
	cluster := deleting(remoteHubCluster(clusterv1alpha1.ClusterReady, nil))
	app := &appsv1alpha1.Application{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "team"},
		Status: appsv1alpha1.ApplicationStatus{
			Placement:       appsv1alpha1.PlacementStatus{Topology: []appsv1alpha1.ClusterTopology{{Name: "remote", Replicas: 1}}},
			AppliedClusters: []string{"remote"},
		},
	}
	ws := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "team"},
		Status:     workspacev1alpha1.WorkspaceStatus{AppliedClusters: []string{"remote"}},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cluster, app, ws).
		WithStatusSubresource(cluster, ws).Build()
	r := &ClusterReconciler{Client: cl, Scheme: scheme}

	result := reconcileCluster(t, r, "remote")
	assert.Equal(t, deletionRecheckInterval, result.RequeueAfter)
	assert.Equal(t, "ApplicationsPlaced", blockedReason(t, cl, "remote"))

	require.NoError(t, cl.Delete(ctx, app))
	reconcileCluster(t, r, "remote")
	assert.Equal(t, "WorkspacesPresent", blockedReason(t, cl, "remote"))

	ws.Status.AppliedClusters = nil
	require.NoError(t, cl.Status().Update(ctx, ws))
	reconcileCluster(t, r, "remote")
	assert.True(t, clusterGone(t, cl, "remote"))
}

// An adopted Edge cluster is released only once its agent stopped: its
// heartbeat timed out. Its bootstrap token is then revoked.
func TestClusterReconciler_EdgeDeletionWaitsForTheAgentToStop(t *testing.T) {
	ctx := context.Background()
	scheme := deletionScheme(t)
	cluster := deleting(edgeClusterNamed("edge", true, clusterv1alpha1.ClusterReady, time.Now()))
	token := bootstrapToken("edge", "edge")
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cluster, token).WithStatusSubresource(cluster).Build()
	r := &ClusterReconciler{Client: cl, Scheme: scheme, HeartbeatTimeout: time.Minute}

	result := reconcileCluster(t, r, "edge")
	assert.Equal(t, deletionRecheckInterval, result.RequeueAfter)
	assert.Equal(t, "AgentRunning", blockedReason(t, cl, "edge"))
	require.NoError(t, cl.Get(ctx, client.ObjectKeyFromObject(token), &corev1.Secret{}), "the token stays while the agent runs")

	// The agent stops: no heartbeat for longer than the timeout.
	var current clusterv1alpha1.ManagedCluster
	require.NoError(t, cl.Get(ctx, types.NamespacedName{Name: "edge"}, &current))
	stale := metav1.NewTime(time.Now().Add(-2 * time.Minute))
	current.Status.LastKeepAliveTime = &stale
	require.NoError(t, cl.Status().Update(ctx, &current))

	reconcileCluster(t, r, "edge")
	assert.True(t, clusterGone(t, cl, "edge"))
	err := cl.Get(ctx, client.ObjectKeyFromObject(token), &corev1.Secret{})
	assert.True(t, apierrors.IsNotFound(err), "the agent's bootstrap token is revoked")
}

// An Edge cluster that was never adopted runs nothing and is not Ready, so
// it is released at once; a token issued for another cluster is untouched.
func TestClusterReconciler_UnadoptedEdgeDeletionRevokesOnlyItsToken(t *testing.T) {
	ctx := context.Background()
	scheme := deletionScheme(t)
	cluster := deleting(edgeClusterNamed("edge", false, clusterv1alpha1.ClusterPending, time.Now()))
	foreign := bootstrapToken("edge", "someone-else")
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cluster, foreign).WithStatusSubresource(cluster).Build()
	r := &ClusterReconciler{Client: cl, Scheme: scheme, HeartbeatTimeout: time.Minute}

	reconcileCluster(t, r, "edge")
	assert.True(t, clusterGone(t, cl, "edge"))
	require.NoError(t, cl.Get(ctx, client.ObjectKeyFromObject(foreign), &corev1.Secret{}), "a token claimed by another cluster is kept")
}
