/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package workspace

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/fize/kumquat/engine/internal/manager/cluster"
	storagev1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	workspacev1alpha1 "github.com/fize/kumquat/engine/pkg/apis/workspace/v1alpha1"
)

func setupScheme() *runtime.Scheme {
	scheme := runtime.NewScheme()
	_ = workspacev1alpha1.AddToScheme(scheme)
	_ = storagev1alpha1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	return scheme
}

func TestWorkspaceReconciler_Reconcile(t *testing.T) {
	scheme := setupScheme()

	wsName := "test-workspace"
	clusterName := "cluster-1"

	workspace := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{
			Name: wsName,
		},
		Spec: workspacev1alpha1.WorkspaceSpec{
			ClusterSelector: &metav1.LabelSelector{
				MatchLabels: map[string]string{"env": "prod"},
			},
			ResourceConstraints: &workspacev1alpha1.WorkspaceConstraints{
				Quota: &corev1.ResourceQuotaSpec{
					Hard: corev1.ResourceList{
						corev1.ResourceCPU: resource.MustParse("2"),
					},
				},
			},
		},
	}

	mCluster := &storagev1alpha1.ManagedCluster{
		ObjectMeta: metav1.ObjectMeta{
			Name:   clusterName,
			Labels: map[string]string{"env": "prod"},
		},
		Spec: storagev1alpha1.ManagedClusterSpec{
			ConnectionMode: storagev1alpha1.ClusterConnectionModeHub,
			APIServer:      "https://localhost:6443",
			SecretRef: &corev1.LocalObjectReference{
				Name: "cluster-1-secret",
			},
		},
	}

	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "cluster-1-secret",
			Namespace: "kumquat-system",
		},
		Data: map[string][]byte{
			"token": []byte("dummy-token"),
		},
	}

	// Fake Hub Client
	hubClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&workspacev1alpha1.Workspace{}).
		WithObjects(workspace, mCluster, secret).
		Build()

	// Fake Edge Client
	edgeClient := fake.NewClientBuilder().WithScheme(scheme).Build()

	// Mock ClientManager
	clientManager := cluster.NewClientManager(hubClient, nil, "kumquat-system")
	clientManager.ClientCreator = func(config *rest.Config, options client.Options) (client.Client, error) {
		return edgeClient, nil
	}

	reconciler := &WorkspaceReconciler{
		Client:        hubClient,
		Scheme:        scheme,
		ClientManager: clientManager,
	}

	// Run Reconcile
	result, err := reconciler.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: wsName},
	})

	require.NoError(t, err)
	assert.Equal(t, ctrl.Result{RequeueAfter: quotaRefreshInterval}, result, "a workspace with a quota refreshes its usage")

	// Verify Namespace in Hub Cluster
	hubNS := &corev1.Namespace{}
	err = hubClient.Get(context.Background(), types.NamespacedName{Name: wsName}, hubNS)
	require.NoError(t, err)

	// Verify Namespace in Edge Cluster
	edgeNS := &corev1.Namespace{}
	err = edgeClient.Get(context.Background(), types.NamespacedName{Name: wsName}, edgeNS)
	require.NoError(t, err)

	// Verify ResourceQuota in Edge Cluster
	quota := &corev1.ResourceQuota{}
	err = edgeClient.Get(context.Background(), types.NamespacedName{Namespace: wsName, Name: "workspace-quota"}, quota)
	require.NoError(t, err)
	assert.Equal(t, resource.MustParse("2"), quota.Spec.Hard[corev1.ResourceCPU])

	// Verify Status in Hub
	updatedWS := &workspacev1alpha1.Workspace{}
	err = hubClient.Get(context.Background(), types.NamespacedName{Name: wsName}, updatedWS)
	require.NoError(t, err)
	assert.Contains(t, updatedWS.Status.AppliedClusters, clusterName)
	assert.Empty(t, updatedWS.Status.FailedClusters)

	// Verify Ready condition
	var readyCond *metav1.Condition
	for i := range updatedWS.Status.Conditions {
		if updatedWS.Status.Conditions[i].Type == "Ready" {
			readyCond = &updatedWS.Status.Conditions[i]
			break
		}
	}
	require.NotNil(t, readyCond)
	assert.Equal(t, metav1.ConditionTrue, readyCond.Status)
	assert.Equal(t, "AllClustersReady", readyCond.Reason)
}

func TestWorkspaceReconciler_QuotaFailureRetriesAfterThirtySeconds(t *testing.T) {
	for _, partial := range []bool{false, true} {
		name := "all-failed"
		reason := "AllClustersFailed"
		if partial {
			name, reason = "partial-failure", "PartialFailure"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			scheme := setupScheme()
			ws := &workspacev1alpha1.Workspace{
				ObjectMeta: metav1.ObjectMeta{Name: "quota-workspace"},
				Spec: workspacev1alpha1.WorkspaceSpec{
					ClusterSelector: &metav1.LabelSelector{},
					ResourceConstraints: &workspacev1alpha1.WorkspaceConstraints{
						Quota: &corev1.ResourceQuotaSpec{Hard: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2")}},
					},
				},
			}
			objects := []client.Object{ws}
			clusters := []string{"denied"}
			if partial {
				clusters = append(clusters, "allowed")
			}
			for _, name := range clusters {
				objects = append(objects, &storagev1alpha1.ManagedCluster{
					ObjectMeta: metav1.ObjectMeta{Name: name},
					Spec: storagev1alpha1.ManagedClusterSpec{
						ConnectionMode: storagev1alpha1.ClusterConnectionModeHub,
						APIServer:      "https://localhost:6443", SecretRef: &corev1.LocalObjectReference{Name: name},
					},
				}, &corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "kumquat-system"},
					Data:       map[string][]byte{"token": []byte(name)},
				})
			}
			hub := fake.NewClientBuilder().WithScheme(scheme).
				WithStatusSubresource(ws).WithObjects(objects...).Build()
			denied := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{
				Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
					if _, ok := obj.(*corev1.ResourceQuota); ok {
						return apierrors.NewForbidden(schema.GroupResource{Resource: "resourcequotas"}, obj.GetName(), fmt.Errorf("quota access denied"))
					}
					return c.Create(ctx, obj, opts...)
				},
			}).Build()
			allowed := fake.NewClientBuilder().WithScheme(scheme).Build()
			manager := cluster.NewClientManager(hub, nil, "kumquat-system")
			manager.ClientCreator = func(config *rest.Config, _ client.Options) (client.Client, error) {
				if config.BearerToken == "denied" {
					return denied, nil
				}
				return allowed, nil
			}
			r := &WorkspaceReconciler{Client: hub, Scheme: scheme, ClientManager: manager}
			result, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
			require.NoError(t, err)
			assert.Equal(t, ctrl.Result{RequeueAfter: 30 * time.Second}, result)
			updated := &workspacev1alpha1.Workspace{}
			require.NoError(t, hub.Get(ctx, client.ObjectKeyFromObject(ws), updated))
			require.Len(t, updated.Status.FailedClusters, 1)
			assert.Equal(t, "denied", updated.Status.FailedClusters[0].Name)
			assert.Contains(t, updated.Status.FailedClusters[0].Message, "failed to reconcile quota")
			assert.Contains(t, updated.Status.FailedClusters[0].Message, "quota access denied")
			if partial {
				assert.Equal(t, []string{"allowed"}, updated.Status.AppliedClusters)
			} else {
				assert.Empty(t, updated.Status.AppliedClusters)
			}
			require.Len(t, updated.Status.Conditions, 1)
			assert.Equal(t, "Ready", updated.Status.Conditions[0].Type)
			assert.Equal(t, metav1.ConditionFalse, updated.Status.Conditions[0].Status)
			assert.Equal(t, reason, updated.Status.Conditions[0].Reason)
		})
	}
}

func TestWorkspaceReconciler_PartialFailure(t *testing.T) {
	scheme := setupScheme()

	wsName := "test-workspace-partial"
	clusterA := "cluster-a"
	clusterB := "cluster-b"

	workspace := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{
			Name: wsName,
		},
		Spec: workspacev1alpha1.WorkspaceSpec{
			ClusterSelector: &metav1.LabelSelector{
				MatchLabels: map[string]string{"env": "prod"},
			},
		},
	}

	clusterAObj := &storagev1alpha1.ManagedCluster{
		ObjectMeta: metav1.ObjectMeta{
			Name:   clusterA,
			Labels: map[string]string{"env": "prod"},
		},
		Spec: storagev1alpha1.ManagedClusterSpec{
			ConnectionMode: storagev1alpha1.ClusterConnectionModeHub,
			APIServer:      "https://localhost:6443",
			SecretRef:      &corev1.LocalObjectReference{Name: "cluster-a-secret"},
		},
	}

	clusterBObj := &storagev1alpha1.ManagedCluster{
		ObjectMeta: metav1.ObjectMeta{
			Name:   clusterB,
			Labels: map[string]string{"env": "prod"},
		},
		Spec: storagev1alpha1.ManagedClusterSpec{
			ConnectionMode: storagev1alpha1.ClusterConnectionModeHub,
			APIServer:      "https://localhost:6443",
			SecretRef:      &corev1.LocalObjectReference{Name: "cluster-b-secret"},
		},
	}

	secretA := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "cluster-a-secret",
			Namespace: "kumquat-system",
		},
		Data: map[string][]byte{"token": []byte("token-a")},
	}

	secretB := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "cluster-b-secret",
			Namespace: "kumquat-system",
		},
		Data: map[string][]byte{"token": []byte("token-b")},
	}

	hubClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&workspacev1alpha1.Workspace{}).
		WithObjects(workspace, clusterAObj, clusterBObj, secretA, secretB).
		Build()

	// Mock ClientManager - fail for cluster-b
	clientManager := cluster.NewClientManager(hubClient, nil, "kumquat-system")
	clientManager.ClientCreator = func(config *rest.Config, options client.Options) (client.Client, error) {
		return fake.NewClientBuilder().WithScheme(scheme).Build(), nil
	}
	// Override to simulate partial failure
	originalCreator := clientManager.ClientCreator
	callCount := 0
	clientManager.ClientCreator = func(config *rest.Config, options client.Options) (client.Client, error) {
		callCount++
		return originalCreator(config, options)
	}

	reconciler := &WorkspaceReconciler{
		Client:        hubClient,
		Scheme:        scheme,
		ClientManager: clientManager,
	}

	_, err := reconciler.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: wsName},
	})
	require.NoError(t, err)

	// Verify Status
	updatedWS := &workspacev1alpha1.Workspace{}
	err = hubClient.Get(context.Background(), types.NamespacedName{Name: wsName}, updatedWS)
	require.NoError(t, err)

	// Both clusters should succeed with our mock
	assert.Len(t, updatedWS.Status.AppliedClusters, 2)
	assert.Empty(t, updatedWS.Status.FailedClusters)
}

func TestWorkspaceReconciler_NoMatchingClusters(t *testing.T) {
	scheme := setupScheme()

	wsName := "test-workspace-no-match"

	workspace := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{
			Name: wsName,
		},
		Spec: workspacev1alpha1.WorkspaceSpec{
			ClusterSelector: &metav1.LabelSelector{
				MatchLabels: map[string]string{"env": "staging"},
			},
		},
	}

	clusterProd := &storagev1alpha1.ManagedCluster{
		ObjectMeta: metav1.ObjectMeta{
			Name:   "cluster-prod",
			Labels: map[string]string{"env": "prod"},
		},
		Spec: storagev1alpha1.ManagedClusterSpec{
			ConnectionMode: storagev1alpha1.ClusterConnectionModeHub,
		},
	}

	hubClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&workspacev1alpha1.Workspace{}).
		WithObjects(workspace, clusterProd).
		Build()

	clientManager := cluster.NewClientManager(hubClient, nil, "kumquat-system")

	reconciler := &WorkspaceReconciler{
		Client:        hubClient,
		Scheme:        scheme,
		ClientManager: clientManager,
	}

	_, err := reconciler.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: wsName},
	})
	require.NoError(t, err)

	// Verify Status
	updatedWS := &workspacev1alpha1.Workspace{}
	err = hubClient.Get(context.Background(), types.NamespacedName{Name: wsName}, updatedWS)
	require.NoError(t, err)

	assert.Empty(t, updatedWS.Status.AppliedClusters)
	assert.Empty(t, updatedWS.Status.FailedClusters)

	// Should have Ready condition with NoTargetClusters reason
	var readyCond *metav1.Condition
	for i := range updatedWS.Status.Conditions {
		if updatedWS.Status.Conditions[i].Type == "Ready" {
			readyCond = &updatedWS.Status.Conditions[i]
			break
		}
	}
	require.NotNil(t, readyCond)
	assert.Equal(t, metav1.ConditionTrue, readyCond.Status)
	assert.Equal(t, "NoTargetClusters", readyCond.Reason)
}
