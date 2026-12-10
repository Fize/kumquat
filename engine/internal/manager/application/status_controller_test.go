package application

import (
	"context"
	"testing"

	"github.com/fize/kumquat/engine/internal/manager/cluster"
	"github.com/fize/kumquat/engine/internal/manager/sharding"
	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	"github.com/rancher/remotedialer"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestCalculatePhase(t *testing.T) {
	r := &StatusReconciler{}

	tests := []struct {
		name     string
		statuses []appsv1alpha1.ClusterStatus
		expected appsv1alpha1.HealthPhase
	}{
		{
			name:     "Empty",
			statuses: []appsv1alpha1.ClusterStatus{},
			expected: appsv1alpha1.Unknown,
		},
		{
			name: "All Healthy",
			statuses: []appsv1alpha1.ClusterStatus{
				{Phase: appsv1alpha1.ClusterPhaseHealthy},
				{Phase: appsv1alpha1.ClusterPhaseHealthy},
			},
			expected: appsv1alpha1.Healthy,
		},
		{
			name: "One Progressing",
			statuses: []appsv1alpha1.ClusterStatus{
				{Phase: appsv1alpha1.ClusterPhaseHealthy},
				{Phase: appsv1alpha1.ClusterPhaseProgressing},
			},
			expected: appsv1alpha1.Progressing,
		},
		{
			name: "One Degraded",
			statuses: []appsv1alpha1.ClusterStatus{
				{Phase: appsv1alpha1.ClusterPhaseHealthy},
				{Phase: appsv1alpha1.ClusterPhaseDegraded},
			},
			expected: appsv1alpha1.Degraded,
		},
		{
			name: "One failed to apply outweighs degraded",
			statuses: []appsv1alpha1.ClusterStatus{
				{Phase: appsv1alpha1.ClusterPhaseDegraded},
				{Phase: appsv1alpha1.ClusterPhaseFailed},
			},
			expected: appsv1alpha1.PartiallyFailed,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			phase := r.calculatePhase(tt.statuses)
			assert.Equal(t, tt.expected, phase)
		})
	}
}

func TestMergeClusterStatus(t *testing.T) {
	r := &StatusReconciler{}

	existing := []appsv1alpha1.ClusterStatus{
		{ClusterName: "c1", Phase: appsv1alpha1.ClusterPhaseHealthy},
		{ClusterName: "c2", Phase: appsv1alpha1.ClusterPhaseProgressing, Rollout: &appsv1alpha1.RolloutStatus{Phase: appsv1alpha1.RolloutPhasePaused}},
	}

	new := []appsv1alpha1.ClusterStatus{
		{ClusterName: "c2", Phase: appsv1alpha1.ClusterPhaseHealthy},
		{ClusterName: "c3", Phase: appsv1alpha1.ClusterPhaseUnknown},
	}

	merged := r.mergeClusterStatus(existing, new)

	assert.Len(t, merged, 3)

	m := make(map[string]appsv1alpha1.ClusterStatus)
	for _, s := range merged {
		m[s.ClusterName] = s
	}

	assert.Equal(t, appsv1alpha1.ClusterPhaseHealthy, m["c1"].Phase)
	assert.Equal(t, appsv1alpha1.ClusterPhaseHealthy, m["c2"].Phase)
	assert.NotNil(t, m["c2"].Rollout)
	assert.Equal(t, appsv1alpha1.RolloutPhasePaused, m["c2"].Rollout.Phase)
	assert.Equal(t, appsv1alpha1.ClusterPhaseUnknown, m["c3"].Phase)
	assert.Equal(t, []string{"c1", "c2", "c3"}, []string{merged[0].ClusterName, merged[1].ClusterName, merged[2].ClusterName})
}

// The per-cluster status carries the workload's available replicas, not
// only the ready ones.
func TestAggregateStatusReportsAvailableReplicas(t *testing.T) {
	ctx := context.Background()
	scheme := setupScheme()
	ns := "kumquat-system"
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: ns}, Data: map[string][]byte{"token": []byte("t")}}
	mc := &clusterv1alpha1.ManagedCluster{
		ObjectMeta: metav1.ObjectMeta{Name: "east"},
		Spec: clusterv1alpha1.ManagedClusterSpec{
			ConnectionMode: clusterv1alpha1.ClusterConnectionModeHub,
			APIServer:      "https://east:6443",
			SecretRef:      &corev1.LocalObjectReference{Name: "creds"},
		},
	}
	hub := fake.NewClientBuilder().WithScheme(scheme).WithObjects(secret, mc).Build()
	replicas := int32(3)
	deploy := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "team"},
		Spec:       appsv1.DeploymentSpec{Replicas: &replicas},
		Status:     appsv1.DeploymentStatus{Replicas: 3, ReadyReplicas: 3, AvailableReplicas: 2},
	}
	member := fake.NewClientBuilder().WithScheme(scheme).WithObjects(deploy).Build()
	cm := cluster.NewClientManager(hub, remotedialer.New(nil, nil), ns)
	cm.ClientCreator = func(*rest.Config, client.Options) (client.Client, error) { return member, nil }
	r := &StatusReconciler{Client: hub, ClientManager: cm, ShardManager: sharding.NewShardManager(0, 1)}

	app := &appsv1alpha1.Application{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "team"},
		Spec:       appsv1alpha1.ApplicationSpec{Workload: appsv1alpha1.WorkloadGVK{APIVersion: "apps/v1", Kind: "Deployment"}},
		Status:     appsv1alpha1.ApplicationStatus{AppliedClusters: []string{"east"}},
	}
	status, err := r.aggregateStatus(ctx, app)
	require.NoError(t, err)
	require.Len(t, status.ClustersStatus, 1)
	cs := status.ClustersStatus[0]
	assert.Equal(t, int32(3), cs.ReadyReplicas)
	assert.Equal(t, int32(2), cs.AvailableReplicas)
}
