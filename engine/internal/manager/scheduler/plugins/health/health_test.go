package health

import (
	"context"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/fize/kumquat/engine/internal/manager/scheduler/framework"
	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
)

func TestHealthFilter(t *testing.T) {
	tests := []struct {
		name           string
		cluster        *clusterv1alpha1.ManagedCluster
		expectedStatus int
	}{
		{
			name: "ready without conditions",
			cluster: &clusterv1alpha1.ManagedCluster{
				ObjectMeta: metav1.ObjectMeta{
					Name: "cluster1",
				},
				Status: clusterv1alpha1.ManagedClusterStatus{State: clusterv1alpha1.ClusterReady},
			},
			expectedStatus: framework.Success,
		},
		{
			name: "ready and reachable",
			cluster: &clusterv1alpha1.ManagedCluster{
				ObjectMeta: metav1.ObjectMeta{
					Name: "cluster1",
				},
				Status: clusterv1alpha1.ManagedClusterStatus{
					State: clusterv1alpha1.ClusterReady,
					Conditions: []metav1.Condition{
						{
							Type:   "Ready",
							Status: metav1.ConditionTrue,
						},
						{
							Type:   "Reachable",
							Status: metav1.ConditionTrue,
						},
					},
				},
			},
			expectedStatus: framework.Success,
		},
		{
			name: "not ready",
			cluster: &clusterv1alpha1.ManagedCluster{
				ObjectMeta: metav1.ObjectMeta{
					Name: "cluster1",
				},
				Status: clusterv1alpha1.ManagedClusterStatus{
					State: clusterv1alpha1.ClusterReady,
					Conditions: []metav1.Condition{
						{
							Type:   "Ready",
							Status: metav1.ConditionFalse,
						},
						{
							Type:   "Reachable",
							Status: metav1.ConditionTrue,
						},
					},
				},
			},
			expectedStatus: framework.Unschedulable,
		},
		{
			name: "not reachable",
			cluster: &clusterv1alpha1.ManagedCluster{
				ObjectMeta: metav1.ObjectMeta{
					Name: "cluster1",
				},
				Status: clusterv1alpha1.ManagedClusterStatus{
					State: clusterv1alpha1.ClusterReady,
					Conditions: []metav1.Condition{
						{
							Type:   "Ready",
							Status: metav1.ConditionTrue,
						},
						{
							Type:   "Reachable",
							Status: metav1.ConditionFalse,
						},
					},
				},
			},
			expectedStatus: framework.Unschedulable,
		},
		{
			name: "unknown ready status",
			cluster: &clusterv1alpha1.ManagedCluster{
				ObjectMeta: metav1.ObjectMeta{
					Name: "cluster1",
				},
				Status: clusterv1alpha1.ManagedClusterStatus{
					State: clusterv1alpha1.ClusterReady,
					Conditions: []metav1.Condition{
						{
							Type:   "Ready",
							Status: metav1.ConditionUnknown,
						},
					},
				},
			},
			expectedStatus: framework.Unschedulable,
		},
		{
			name: "only ready condition present",
			cluster: &clusterv1alpha1.ManagedCluster{
				ObjectMeta: metav1.ObjectMeta{
					Name: "cluster1",
				},
				Status: clusterv1alpha1.ManagedClusterStatus{
					State: clusterv1alpha1.ClusterReady,
					Conditions: []metav1.Condition{
						{
							Type:   "Ready",
							Status: metav1.ConditionTrue,
						},
					},
				},
			},
			expectedStatus: framework.Success,
		},
	}

	for _, state := range []clusterv1alpha1.ClusterState{"", clusterv1alpha1.ClusterPending, clusterv1alpha1.ClusterOffline, clusterv1alpha1.ClusterRejected} {
		tests = append(tests, struct {
			name           string
			cluster        *clusterv1alpha1.ManagedCluster
			expectedStatus int
		}{
			name:           "state " + string(state) + " is not schedulable",
			cluster:        &clusterv1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "cluster1"}, Status: clusterv1alpha1.ManagedClusterStatus{State: state}},
			expectedStatus: framework.Unschedulable,
		})
	}

	edge := clusterv1alpha1.ManagedClusterSpec{ConnectionMode: clusterv1alpha1.ClusterConnectionModeEdge}
	adoptedEdge := clusterv1alpha1.ManagedClusterSpec{ConnectionMode: clusterv1alpha1.ClusterConnectionModeEdge, Adopted: true}
	ready := clusterv1alpha1.ManagedClusterStatus{State: clusterv1alpha1.ClusterReady}
	tests = append(tests,
		struct {
			name           string
			cluster        *clusterv1alpha1.ManagedCluster
			expectedStatus int
		}{
			// An agent can write Ready into its own status; adoption decides.
			name:           "unadopted edge reporting Ready is not schedulable",
			cluster:        &clusterv1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "edge"}, Spec: edge, Status: ready},
			expectedStatus: framework.Unschedulable,
		},
		struct {
			name           string
			cluster        *clusterv1alpha1.ManagedCluster
			expectedStatus int
		}{
			name:           "adopted Ready edge is schedulable",
			cluster:        &clusterv1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "edge"}, Spec: adoptedEdge, Status: ready},
			expectedStatus: framework.Success,
		},
	)

	plugin := New().(*Health)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			state := framework.NewCycleState()
			app := &appsv1alpha1.Application{}
			status := plugin.Filter(context.Background(), state, app, tt.cluster)
			if status.Code != tt.expectedStatus {
				t.Errorf("expected status %d, got %d: %s", tt.expectedStatus, status.Code, status.Message)
			}
		})
	}
}
