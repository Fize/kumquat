package addon

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	parentaddon "github.com/fize/kumquat/engine/internal/addon"
	storagev1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	"github.com/fize/kumquat/engine/pkg/helm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// mockAddonController implements parentaddon.AddonController for testing
type mockAddonController struct {
	reconcileFunc  func(ctx context.Context, config parentaddon.AddonConfig) error
	reconcileCalls []parentaddon.AddonConfig
	cleanupFunc    func(context.Context, parentaddon.AddonConfig) error
	cleanupCalls   []parentaddon.AddonConfig
}

func (m *mockAddonController) Cleanup(ctx context.Context, config parentaddon.AddonConfig) error {
	m.cleanupCalls = append(m.cleanupCalls, config)
	if m.cleanupFunc != nil {
		return m.cleanupFunc(ctx, config)
	}
	return nil
}

func (m *mockAddonController) Reconcile(ctx context.Context, config parentaddon.AddonConfig) error {
	m.reconcileCalls = append(m.reconcileCalls, config)
	if m.reconcileFunc != nil {
		return m.reconcileFunc(ctx, config)
	}
	return nil
}

// mockAddon implements parentaddon.Addon for testing
type mockAddon struct {
	name           string
	managerCtrl    parentaddon.AddonController
	managerCtrlErr error
}

func (m *mockAddon) Name() string {
	return m.name
}

func (m *mockAddon) ManagerController(mgr ctrl.Manager) (parentaddon.AddonController, error) {
	return m.managerCtrl, m.managerCtrlErr
}

func (m *mockAddon) AgentController(mgr ctrl.Manager) (parentaddon.AddonController, error) {
	return nil, nil
}

func (m *mockAddon) Manifests() []runtime.Object {
	return nil
}

func TestAddonReconciler_Reconcile_ClusterNotFound(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, storagev1alpha1.AddToScheme(scheme))

	c := fake.NewClientBuilder().
		WithScheme(scheme).
		Build()

	r := &AddonReconciler{
		Client:      c,
		Scheme:      scheme,
		Controllers: make(map[string]parentaddon.AddonController),
	}

	req := reconcile.Request{
		NamespacedName: types.NamespacedName{
			Name: "non-existent",
		},
	}

	result, err := r.Reconcile(context.Background(), req)
	assert.NoError(t, err)
	assert.Equal(t, ctrl.Result{}, result)
}

func TestAddonReconciler_Reconcile_ClusterWithNoAddons(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, storagev1alpha1.AddToScheme(scheme))

	cluster := &storagev1alpha1.ManagedCluster{
		ObjectMeta: metav1.ObjectMeta{
			Name: "test-cluster",
		},
		Spec: storagev1alpha1.ManagedClusterSpec{},
	}

	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(cluster).
		Build()

	r := &AddonReconciler{
		Client:      c,
		Scheme:      scheme,
		Controllers: make(map[string]parentaddon.AddonController),
	}

	req := reconcile.Request{
		NamespacedName: types.NamespacedName{
			Name: cluster.Name,
		},
	}

	result, err := r.Reconcile(context.Background(), req)
	assert.NoError(t, err)
	assert.Equal(t, ctrl.Result{}, result)
}

func TestAddonReconciler_Reconcile_ClusterWithAddons(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, storagev1alpha1.AddToScheme(scheme))

	cluster := &storagev1alpha1.ManagedCluster{
		ObjectMeta: metav1.ObjectMeta{
			Name: "test-cluster",
		},
		Spec: storagev1alpha1.ManagedClusterSpec{
			Addons: []storagev1alpha1.ClusterAddon{
				{
					Name:    "test-addon",
					Enabled: true,
					Config: map[string]string{
						"key": "value",
					},
				},
			},
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(cluster).
		Build()

	r := &AddonReconciler{
		Client:      c,
		Scheme:      scheme,
		Controllers: make(map[string]parentaddon.AddonController),
	}

	req := reconcile.Request{
		NamespacedName: types.NamespacedName{
			Name: cluster.Name,
		},
	}

	// Even with addons in spec, no controller registered means nothing happens
	result, err := r.Reconcile(context.Background(), req)
	assert.NoError(t, err)
	assert.Equal(t, ctrl.Result{}, result)
}

func TestAddonReconciler_Fields(t *testing.T) {
	scheme := runtime.NewScheme()

	c := fake.NewClientBuilder().
		WithScheme(scheme).
		Build()

	r := &AddonReconciler{
		Client:      c,
		Scheme:      scheme,
		Controllers: make(map[string]parentaddon.AddonController),
	}

	assert.NotNil(t, r.Client)
	assert.NotNil(t, r.Scheme)
	assert.NotNil(t, r.Controllers)
	assert.Empty(t, r.Controllers)
}

func TestAddonReconciler_Reconcile_WithMockRegistry(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, storagev1alpha1.AddToScheme(scheme))

	// Create mock registry with addon
	mockReg := parentaddon.NewRegistry()
	mockCtrl := &mockAddonController{}
	mockReg.Register(&mockAddon{
		name:        "test-addon",
		managerCtrl: mockCtrl,
	})

	cluster := &storagev1alpha1.ManagedCluster{
		ObjectMeta: metav1.ObjectMeta{
			Name: "test-cluster",
		},
		Spec: storagev1alpha1.ManagedClusterSpec{
			ConnectionMode: "Hub", // Manager controller only updates status for Hub clusters
			Addons: []storagev1alpha1.ClusterAddon{
				{
					Name:    "test-addon",
					Enabled: true,
					Config: map[string]string{
						"key": "value",
					},
				},
			},
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(cluster).
		WithStatusSubresource(&storagev1alpha1.ManagedCluster{}).
		Build()

	r := &AddonReconciler{
		Client:    c,
		APIReader: c,
		Scheme:    scheme,
		Registry:  mockReg,
		Controllers: map[string]parentaddon.AddonController{
			"test-addon": mockCtrl,
		},
	}

	req := reconcile.Request{
		NamespacedName: types.NamespacedName{
			Name: cluster.Name,
		},
	}

	result, err := r.Reconcile(context.Background(), req)
	assert.NoError(t, err)
	assert.Equal(t, ctrl.Result{}, result)

	// Verify addon controller was called
	require.Len(t, mockCtrl.reconcileCalls, 1)
	require.Same(t, c, mockCtrl.reconcileCalls[0].APIReader)
	assert.Equal(t, "test-cluster", mockCtrl.reconcileCalls[0].ClusterName)
	assert.Equal(t, "value", mockCtrl.reconcileCalls[0].Config["key"])

	// Verify addon status was updated (only for Hub clusters)
	var updatedCluster storagev1alpha1.ManagedCluster
	err = c.Get(context.Background(), types.NamespacedName{Name: cluster.Name}, &updatedCluster)
	require.NoError(t, err)
	require.Len(t, updatedCluster.Status.AddonStatus, 1)
	assert.Equal(t, "test-addon", updatedCluster.Status.AddonStatus[0].Name)
	assert.Equal(t, "Applied", updatedCluster.Status.AddonStatus[0].State)
}

func TestAddonReconciler_Reconcile_AddonDisabled(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, storagev1alpha1.AddToScheme(scheme))

	mockReg := parentaddon.NewRegistry()
	mockCtrl := &mockAddonController{}
	mockReg.Register(&mockAddon{
		name:        "test-addon",
		managerCtrl: mockCtrl,
	})

	cluster := &storagev1alpha1.ManagedCluster{
		ObjectMeta: metav1.ObjectMeta{
			Name: "test-cluster",
		},
		Spec: storagev1alpha1.ManagedClusterSpec{
			Addons: []storagev1alpha1.ClusterAddon{
				{
					Name:    "test-addon",
					Enabled: false, // Disabled
				},
			},
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(cluster).
		WithStatusSubresource(&storagev1alpha1.ManagedCluster{}).
		Build()

	r := &AddonReconciler{
		Client:   c,
		Scheme:   scheme,
		Registry: mockReg,
		Controllers: map[string]parentaddon.AddonController{
			"test-addon": mockCtrl,
		},
	}

	req := reconcile.Request{
		NamespacedName: types.NamespacedName{
			Name: cluster.Name,
		},
	}

	result, err := r.Reconcile(context.Background(), req)
	assert.NoError(t, err)
	assert.Equal(t, ctrl.Result{}, result)

	// Verify addon controller was NOT called
	assert.Len(t, mockCtrl.reconcileCalls, 0)

	// Verify addon status was updated to Disabled
	var updatedCluster storagev1alpha1.ManagedCluster
	err = c.Get(context.Background(), types.NamespacedName{Name: cluster.Name}, &updatedCluster)
	require.NoError(t, err)
	require.Len(t, updatedCluster.Status.AddonStatus, 1)
	assert.Equal(t, "test-addon", updatedCluster.Status.AddonStatus[0].Name)
	assert.Equal(t, "Disabled", updatedCluster.Status.AddonStatus[0].State)
}

func TestAddonReconciler_DisabledCleanupFailureThenSuccess(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, storagev1alpha1.AddToScheme(scheme))
	cluster := &storagev1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "disabled"}}
	cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cluster).WithStatusSubresource(cluster).Build()
	ctrlMock := &mockAddonController{cleanupFunc: func(context.Context, parentaddon.AddonConfig) error { return fmt.Errorf("cleanup pending") }}
	registry := parentaddon.NewRegistry()
	registry.Register(&mockAddon{name: "test-addon", managerCtrl: ctrlMock})
	r := &AddonReconciler{Client: cli, Registry: registry, Controllers: map[string]parentaddon.AddonController{"test-addon": ctrlMock}}
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(cluster)}
	result, err := r.Reconcile(context.Background(), req)
	require.NoError(t, err)
	require.Len(t, ctrlMock.cleanupCalls, 1)
	require.Empty(t, ctrlMock.reconcileCalls)
	require.Equal(t, 30*time.Second, result.RequeueAfter)
	updated := &storagev1alpha1.ManagedCluster{}
	require.NoError(t, cli.Get(context.Background(), req.NamespacedName, updated))
	require.Equal(t, "Failed", updated.Status.AddonStatus[0].State)
	require.Contains(t, updated.Status.AddonStatus[0].Message, "cleanup pending")
	ctrlMock.cleanupFunc = nil
	_, err = r.Reconcile(context.Background(), req)
	require.NoError(t, err)
	require.NoError(t, cli.Get(context.Background(), req.NamespacedName, updated))
	require.Equal(t, "Disabled", updated.Status.AddonStatus[0].State)
}

func TestAddonReconciler_SharedAddonUninstallsOnlyLastUser(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, storagev1alpha1.AddToScheme(scheme))
	disabled := &storagev1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "disabled"}}
	other := &storagev1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "other"}, Spec: storagev1alpha1.ManagedClusterSpec{Addons: []storagev1alpha1.ClusterAddon{{Name: "test-addon", Enabled: true}}}}
	cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(disabled, other).WithStatusSubresource(disabled).Build()
	mock := &mockAddonController{}
	registry := parentaddon.NewRegistry()
	registry.Register(&mockAddon{name: "test-addon", managerCtrl: mock})
	r := &AddonReconciler{Client: cli, Registry: registry, Controllers: map[string]parentaddon.AddonController{"test-addon": mock}}
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(disabled)}
	_, err := r.Reconcile(context.Background(), req)
	require.NoError(t, err)
	require.Empty(t, mock.cleanupCalls, "another cluster still needs the Hub release")
	updated := &storagev1alpha1.ManagedCluster{}
	require.NoError(t, cli.Get(context.Background(), req.NamespacedName, updated))
	require.Equal(t, "Disabled", updated.Status.AddonStatus[0].State)
	other.Spec.Addons = nil
	require.NoError(t, cli.Update(context.Background(), other))
	_, err = r.Reconcile(context.Background(), req)
	require.NoError(t, err)
	require.Len(t, mock.cleanupCalls, 1)
}

func TestAddonReconciler_AuthoritativeCurrentEnableRejectsStaleDisable(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, storagev1alpha1.AddToScheme(scheme))
	cached := &storagev1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "current"}, Status: storagev1alpha1.ManagedClusterStatus{AddonStatus: []storagev1alpha1.AddonStatus{{Name: "test-addon", State: "Applied"}}}}
	authoritative := cached.DeepCopy()
	authoritative.Spec.Addons = []storagev1alpha1.ClusterAddon{{Name: "test-addon", Enabled: true}}
	cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cached).WithStatusSubresource(cached).Build()
	reader := fake.NewClientBuilder().WithScheme(scheme).WithObjects(authoritative).Build()
	mock := &mockAddonController{}
	registry := parentaddon.NewRegistry()
	registry.Register(&mockAddon{name: "test-addon", managerCtrl: mock})
	r := &AddonReconciler{Client: cli, APIReader: reader, Registry: registry, Controllers: map[string]parentaddon.AddonController{"test-addon": mock}}
	result, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(cached)})
	require.NoError(t, err)
	require.Equal(t, 30*time.Second, result.RequeueAfter)
	require.Empty(t, mock.cleanupCalls, "current authoritative enable must protect its own release")
	updated := &storagev1alpha1.ManagedCluster{}
	require.NoError(t, cli.Get(context.Background(), client.ObjectKeyFromObject(cached), updated))
	require.Equal(t, cached.Status.AddonStatus, updated.Status.AddonStatus)
}

type orderedAddonRegistry struct {
	parentaddon.AddonRegistry
	ordered []parentaddon.Addon
}

func (r *orderedAddonRegistry) List() []parentaddon.Addon { return r.ordered }

func TestAddonReconciler_StaleDisableDoesNotOverwriteOtherAddonStatus(t *testing.T) {
	for _, aFirst := range []bool{true, false} {
		t.Run(fmt.Sprint(aFirst), func(t *testing.T) {
			ctx := context.Background()
			scheme := runtime.NewScheme()
			require.NoError(t, storagev1alpha1.AddToScheme(scheme))
			cached := &storagev1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "current"}, Spec: storagev1alpha1.ManagedClusterSpec{ConnectionMode: "Hub"}, Status: storagev1alpha1.ManagedClusterStatus{AddonStatus: []storagev1alpha1.AddonStatus{{Name: "a", State: "Disabled"}, {Name: "b", State: "Pending"}}}}
			latest := cached.DeepCopy()
			latest.Spec.Addons = []storagev1alpha1.ClusterAddon{{Name: "a", Enabled: true}}
			latest.Status.AddonStatus[0].State = "Applied"
			reads := 0
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(latest).WithStatusSubresource(latest).WithInterceptorFuncs(interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				reads++
				if reads == 1 {
					*obj.(*storagev1alpha1.ManagedCluster) = *cached.DeepCopy()
					return nil
				}
				return c.Get(ctx, key, obj, opts...)
			}}).Build()
			reader := fake.NewClientBuilder().WithScheme(scheme).WithObjects(latest).Build()
			a, b := &mockAddonController{}, &mockAddonController{}
			aa, bb := &mockAddon{name: "a", managerCtrl: a}, &mockAddon{name: "b", managerCtrl: b}
			ordered := []parentaddon.Addon{aa, bb}
			if !aFirst {
				ordered = []parentaddon.Addon{bb, aa}
			}
			registry := &orderedAddonRegistry{AddonRegistry: parentaddon.NewRegistry(), ordered: ordered}
			r := &AddonReconciler{Client: cli, APIReader: reader, Registry: registry, Controllers: map[string]parentaddon.AddonController{"a": a, "b": b}}
			result, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(cached)})
			require.NoError(t, err)
			got := &storagev1alpha1.ManagedCluster{}
			require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(latest), got))
			require.Equal(t, "Applied", got.Status.AddonStatus[0].State, "fresh A status must not be overwritten by the cached status slice")
			require.Equal(t, latest.Status.AddonStatus, got.Status.AddonStatus)
			require.Equal(t, 30*time.Second, result.RequeueAfter)
			require.Empty(t, a.cleanupCalls)
			if aFirst {
				require.Empty(t, b.cleanupCalls)
			} else {
				require.Len(t, b.cleanupCalls, 1)
			}
		})
	}
}

func TestAddonReconciler_SharedGuardUsesAuthoritativeReaderAndFailsClosed(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, storagev1alpha1.AddToScheme(scheme))
	disabled := &storagev1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "disabled"}}
	cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(disabled).WithStatusSubresource(disabled).Build()
	failedReader := fake.NewClientBuilder().WithScheme(scheme).WithObjects(disabled).WithInterceptorFuncs(interceptor.Funcs{
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
			return fmt.Errorf("authoritative list unavailable")
		},
	}).Build()
	mock := &mockAddonController{}
	registry := parentaddon.NewRegistry()
	registry.Register(&mockAddon{name: "test-addon", managerCtrl: mock})
	r := &AddonReconciler{Client: cli, APIReader: failedReader, Registry: registry, Controllers: map[string]parentaddon.AddonController{"test-addon": mock}}
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(disabled)}
	result, err := r.Reconcile(context.Background(), req)
	require.NoError(t, err)
	require.Empty(t, mock.cleanupCalls)
	require.Equal(t, 30*time.Second, result.RequeueAfter)
	updated := &storagev1alpha1.ManagedCluster{}
	require.NoError(t, cli.Get(context.Background(), req.NamespacedName, updated))
	require.Equal(t, "Failed", updated.Status.AddonStatus[0].State)
	other := &storagev1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "other"}, Spec: storagev1alpha1.ManagedClusterSpec{Addons: []storagev1alpha1.ClusterAddon{{Name: "test-addon", Enabled: true}}}}
	require.NoError(t, cli.Get(context.Background(), req.NamespacedName, disabled))
	r.APIReader = fake.NewClientBuilder().WithScheme(scheme).WithObjects(disabled, other).Build()
	_, err = r.Reconcile(context.Background(), req)
	require.NoError(t, err)
	require.Empty(t, mock.cleanupCalls, "authoritative other user must protect shared release")
}

func TestAddonReconciler_EdgeCleanupPreservesAgentStatusAndRetries(t *testing.T) {
	for _, state := range []string{"Pending", "Failed"} {
		t.Run(state, func(t *testing.T) {
			scheme := runtime.NewScheme()
			require.NoError(t, storagev1alpha1.AddToScheme(scheme))
			cluster := &storagev1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "edge"}, Spec: storagev1alpha1.ManagedClusterSpec{ConnectionMode: storagev1alpha1.ClusterConnectionModeEdge}, Status: storagev1alpha1.ManagedClusterStatus{AddonStatus: []storagev1alpha1.AddonStatus{{Name: "test-addon", State: state, Message: "local cleanup pending"}}}}
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cluster).WithStatusSubresource(cluster).Build()
			mock := &mockAddonController{}
			registry := parentaddon.NewRegistry()
			registry.Register(&mockAddon{name: "test-addon", managerCtrl: mock})
			r := &AddonReconciler{Client: cli, Registry: registry, Controllers: map[string]parentaddon.AddonController{"test-addon": mock}}
			req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(cluster)}
			_, err := r.Reconcile(context.Background(), req)
			require.NoError(t, err)
			updated := &storagev1alpha1.ManagedCluster{}
			require.NoError(t, cli.Get(context.Background(), req.NamespacedName, updated))
			require.Equal(t, cluster.Status.AddonStatus, updated.Status.AddonStatus)
			mock.cleanupFunc = func(context.Context, parentaddon.AddonConfig) error { return fmt.Errorf("Hub cleanup pending") }
			result, err := r.Reconcile(context.Background(), req)
			require.ErrorContains(t, err, "Hub cleanup pending")
			require.Equal(t, 30*time.Second, result.RequeueAfter)
			require.NoError(t, cli.Get(context.Background(), req.NamespacedName, updated))
			require.Equal(t, cluster.Status.AddonStatus, updated.Status.AddonStatus)
		})
	}
}

func TestAddonReconciler_Reconcile_ControllerError(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, storagev1alpha1.AddToScheme(scheme))

	mockReg := parentaddon.NewRegistry()
	mockCtrl := &mockAddonController{
		reconcileFunc: func(ctx context.Context, config parentaddon.AddonConfig) error {
			return errors.New("reconcile failed")
		},
	}
	mockReg.Register(&mockAddon{
		name:        "test-addon",
		managerCtrl: mockCtrl,
	})

	cluster := &storagev1alpha1.ManagedCluster{
		ObjectMeta: metav1.ObjectMeta{
			Name: "test-cluster",
		},
		Spec: storagev1alpha1.ManagedClusterSpec{
			Addons: []storagev1alpha1.ClusterAddon{
				{
					Name:    "test-addon",
					Enabled: true,
				},
			},
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(cluster).
		WithStatusSubresource(&storagev1alpha1.ManagedCluster{}).
		Build()

	r := &AddonReconciler{
		Client:   c,
		Scheme:   scheme,
		Registry: mockReg,
		Controllers: map[string]parentaddon.AddonController{
			"test-addon": mockCtrl,
		},
	}

	req := reconcile.Request{
		NamespacedName: types.NamespacedName{
			Name: cluster.Name,
		},
	}

	// Error is logged but does not fail reconciliation
	result, err := r.Reconcile(context.Background(), req)
	assert.NoError(t, err)
	assert.Equal(t, ctrl.Result{RequeueAfter: 30 * time.Second}, result)

	// Verify addon status was updated to Failed
	var updatedCluster storagev1alpha1.ManagedCluster
	err = c.Get(context.Background(), types.NamespacedName{Name: cluster.Name}, &updatedCluster)
	require.NoError(t, err)
	require.Len(t, updatedCluster.Status.AddonStatus, 1)
	assert.Equal(t, "test-addon", updatedCluster.Status.AddonStatus[0].Name)
	assert.Equal(t, "Failed", updatedCluster.Status.AddonStatus[0].State)
}

func TestAddonReconciler_Reconcile_NilController(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, storagev1alpha1.AddToScheme(scheme))

	mockReg := parentaddon.NewRegistry()
	mockReg.Register(&mockAddon{
		name:        "test-addon",
		managerCtrl: nil, // No controller
	})

	cluster := &storagev1alpha1.ManagedCluster{
		ObjectMeta: metav1.ObjectMeta{
			Name: "test-cluster",
		},
		Spec: storagev1alpha1.ManagedClusterSpec{
			Addons: []storagev1alpha1.ClusterAddon{
				{
					Name:    "test-addon",
					Enabled: true,
				},
			},
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(cluster).
		WithStatusSubresource(&storagev1alpha1.ManagedCluster{}).
		Build()

	r := &AddonReconciler{
		Client:      c,
		Scheme:      scheme,
		Registry:    mockReg,
		Controllers: map[string]parentaddon.AddonController{},
	}

	req := reconcile.Request{
		NamespacedName: types.NamespacedName{
			Name: cluster.Name,
		},
	}

	result, err := r.Reconcile(context.Background(), req)
	assert.NoError(t, err)
	assert.Equal(t, ctrl.Result{}, result)

	// Verify addon status was updated to Pending (no controller registered)
	var updatedCluster storagev1alpha1.ManagedCluster
	err = c.Get(context.Background(), types.NamespacedName{Name: cluster.Name}, &updatedCluster)
	require.NoError(t, err)
	require.Len(t, updatedCluster.Status.AddonStatus, 1)
	assert.Equal(t, "test-addon", updatedCluster.Status.AddonStatus[0].Name)
	assert.Equal(t, "Pending", updatedCluster.Status.AddonStatus[0].State)
}

func TestAddonReconciler_GetRegistry(t *testing.T) {
	scheme := runtime.NewScheme()

	c := fake.NewClientBuilder().
		WithScheme(scheme).
		Build()

	// With custom registry
	mockReg := parentaddon.NewRegistry()
	r := &AddonReconciler{
		Client:   c,
		Scheme:   scheme,
		Registry: mockReg,
	}
	assert.Equal(t, mockReg, r.getRegistry())

	// Without custom registry - falls back to global
	r2 := &AddonReconciler{
		Client: c,
		Scheme: scheme,
	}
	assert.Equal(t, parentaddon.GetRegistry(), r2.getRegistry())
}

func TestOmittedAddonPreservesForeignNamespace(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, storagev1alpha1.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))
	cluster := &storagev1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "omitted"}, Spec: storagev1alpha1.ManagedClusterSpec{ConnectionMode: "Hub"}}
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "kruise-rollout", Labels: map[string]string{"app.kubernetes.io/managed-by": "Helm"}}}
	cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cluster, ns).WithStatusSubresource(cluster).Build()
	hc := helm.NewMockClient()
	provider := &mockAddonController{cleanupFunc: func(ctx context.Context, cfg parentaddon.AddonConfig) error {
		return parentaddon.CleanupHelmRelease(ctx, cfg, hc, "kruise-rollout", "kruise-rollout")
	}}
	registry := parentaddon.NewRegistry()
	registry.Register(&mockAddon{name: "kruise-rollout", managerCtrl: provider})
	r := &AddonReconciler{Client: cli, APIReader: cli, Registry: registry, Controllers: map[string]parentaddon.AddonController{"kruise-rollout": provider}}
	_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(cluster)})
	require.NoError(t, err)
	require.Empty(t, hc.UninstallCalls)
	got := &corev1.Namespace{}
	require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(ns), got))
	require.True(t, got.DeletionTimestamp.IsZero())
	require.Equal(t, ns.Labels, got.Labels)
	require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(cluster), cluster))
	require.Len(t, cluster.Status.AddonStatus, 1)
	require.Equal(t, "Disabled", cluster.Status.AddonStatus[0].State)
}
func TestAddonReconciler_PrerequisitesPendingAndRetry(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, storagev1alpha1.AddToScheme(scheme))
	cluster := &storagev1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "waiting"}, Spec: storagev1alpha1.ManagedClusterSpec{ConnectionMode: "Hub", Addons: []storagev1alpha1.ClusterAddon{{Name: "vm", Enabled: true}}}}
	cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cluster).WithStatusSubresource(cluster).Build()
	mock := &mockAddonController{reconcileFunc: func(context.Context, parentaddon.AddonConfig) error {
		return fmt.Errorf("export not synced: %w", parentaddon.ErrPrerequisitesNotMet)
	}}
	registry := parentaddon.NewRegistry()
	registry.Register(&mockAddon{name: "vm", managerCtrl: mock})
	r := &AddonReconciler{Client: cli, APIReader: cli, Registry: registry, Controllers: map[string]parentaddon.AddonController{"vm": mock}}
	result, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(cluster)})
	require.NoError(t, err)
	require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(cluster), cluster))
	require.Len(t, cluster.Status.AddonStatus, 1)
	require.Equal(t, "Pending", cluster.Status.AddonStatus[0].State)
	require.Contains(t, cluster.Status.AddonStatus[0].Message, "export not synced")
	require.Equal(t, 30*time.Second, result.RequeueAfter)
}
func TestAddonReconciler_StaleEnabledPrerequisitePreservesFreshStatus(t *testing.T) {
	for _, removed := range []bool{true, false} {
		t.Run(fmt.Sprint(removed), func(t *testing.T) {
			ctx := context.Background()
			scheme := runtime.NewScheme()
			require.NoError(t, storagev1alpha1.AddToScheme(scheme))
			cached := &storagev1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "current"}, Spec: storagev1alpha1.ManagedClusterSpec{ConnectionMode: "Hub", Addons: []storagev1alpha1.ClusterAddon{{Name: "victoriametrics", Enabled: true}}}, Status: storagev1alpha1.ManagedClusterStatus{AddonStatus: []storagev1alpha1.AddonStatus{{Name: "victoriametrics", State: "Applied", Message: "cached"}, {Name: "other", State: "Failed", Message: "cached"}}}}
			latest := cached.DeepCopy()
			if removed {
				latest.Spec.Addons = nil
			} else {
				latest.Spec.Addons[0].Enabled = false
			}
			latest.Status.AddonStatus = []storagev1alpha1.AddonStatus{{Name: "victoriametrics", State: "Disabled", Message: "fresh cleanup complete"}, {Name: "other", State: "Applied", Message: "fresh"}}
			initialRead := true
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(latest).WithStatusSubresource(latest).WithInterceptorFuncs(interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if initialRead {
					initialRead = false
					*obj.(*storagev1alpha1.ManagedCluster) = *cached.DeepCopy()
					return nil
				}
				return c.Get(ctx, key, obj, opts...)
			}}).Build()
			reader := fake.NewClientBuilder().WithScheme(scheme).WithObjects(latest).Build()
			sideEffects := 0
			provider := &mockAddonController{reconcileFunc: func(ctx context.Context, cfg parentaddon.AddonConfig) error {
				current := &storagev1alpha1.ManagedCluster{}
				if err := cfg.APIReader.Get(ctx, client.ObjectKey{Name: cfg.ClusterName}, current); err != nil {
					return err
				}
				for _, a := range current.Spec.Addons {
					if a.Name == "victoriametrics" && a.Enabled {
						sideEffects++
						return nil
					}
				}
				return fmt.Errorf("%w: addon removed or disabled", parentaddon.ErrPrerequisitesNotMet)
			}}
			registry := parentaddon.NewRegistry()
			registry.Register(&mockAddon{name: "victoriametrics", managerCtrl: provider})
			r := &AddonReconciler{Client: cli, APIReader: reader, Registry: registry, Controllers: map[string]parentaddon.AddonController{"victoriametrics": provider}}
			result, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(cached)})
			require.NoError(t, err)
			got := &storagev1alpha1.ManagedCluster{}
			require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(latest), got))
			require.Equal(t, latest.Status.AddonStatus, got.Status.AddonStatus)
			require.Equal(t, 30*time.Second, result.RequeueAfter)
			require.Zero(t, sideEffects)
		})
	}
}
func TestAddonReconciler_MergesOnlyChangedStatusesFromAuthoritativeObject(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, storagev1alpha1.AddToScheme(scheme))
	latest := &storagev1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "current"}, Spec: storagev1alpha1.ManagedClusterSpec{ConnectionMode: "Hub", Addons: []storagev1alpha1.ClusterAddon{{Name: "vm", Enabled: true}}}, Status: storagev1alpha1.ManagedClusterStatus{AddonStatus: []storagev1alpha1.AddonStatus{{Name: "vm", State: "Pending", Message: "old"}, {Name: "other", State: "Applied", Message: "fresh"}, {Name: "new", State: "Applied", Message: "fresh new entry"}}}}
	backend := fake.NewClientBuilder().WithScheme(scheme).WithObjects(latest).WithStatusSubresource(latest).Build()
	require.NoError(t, backend.Get(ctx, client.ObjectKeyFromObject(latest), latest))
	cached := latest.DeepCopy()
	cached.Status.AddonStatus = []storagev1alpha1.AddonStatus{{Name: "vm", State: "Pending", Message: "cached"}, {Name: "other", State: "Failed", Message: "cached"}}
	cli := interceptor.NewClient(backend.(client.WithWatch), interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
		*obj.(*storagev1alpha1.ManagedCluster) = *cached.DeepCopy()
		return nil
	}})
	provider := &mockAddonController{reconcileFunc: func(context.Context, parentaddon.AddonConfig) error {
		return fmt.Errorf("%w: export waiting", parentaddon.ErrPrerequisitesNotMet)
	}}
	registry := parentaddon.NewRegistry()
	registry.Register(&mockAddon{name: "vm", managerCtrl: provider})
	r := &AddonReconciler{Client: cli, APIReader: backend, Registry: registry, Controllers: map[string]parentaddon.AddonController{"vm": provider}}
	result, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(latest)})
	require.NoError(t, err)
	require.Equal(t, 30*time.Second, result.RequeueAfter)
	got := &storagev1alpha1.ManagedCluster{}
	require.NoError(t, backend.Get(ctx, client.ObjectKeyFromObject(latest), got))
	expected := latest.DeepCopy()
	expected.Status.AddonStatus[0].Message = "addon prerequisites not met: export waiting"
	require.Equal(t, expected.Status.AddonStatus, got.Status.AddonStatus)
}
func TestAddonReconciler_PrerequisiteDisableBeforePersistenceAborts(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, storagev1alpha1.AddToScheme(scheme))
	latest := &storagev1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "current"}, Spec: storagev1alpha1.ManagedClusterSpec{ConnectionMode: "Hub", Addons: []storagev1alpha1.ClusterAddon{{Name: "vm", Enabled: false}}}, Status: storagev1alpha1.ManagedClusterStatus{AddonStatus: []storagev1alpha1.AddonStatus{{Name: "vm", State: "Disabled", Message: "fresh"}, {Name: "other", State: "Applied", Message: "fresh"}}}}
	backend := fake.NewClientBuilder().WithScheme(scheme).WithObjects(latest).WithStatusSubresource(latest).Build()
	require.NoError(t, backend.Get(ctx, client.ObjectKeyFromObject(latest), latest))
	cached := latest.DeepCopy()
	cached.Spec.Addons[0].Enabled = true
	cli := interceptor.NewClient(backend.(client.WithWatch), interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
		*obj.(*storagev1alpha1.ManagedCluster) = *cached.DeepCopy()
		return nil
	}})
	reads := 0
	reader := interceptor.NewClient(backend.(client.WithWatch), interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
		if err := c.Get(ctx, key, obj, opts...); err != nil {
			return err
		}
		reads++
		if reads == 1 {
			obj.(*storagev1alpha1.ManagedCluster).Spec.Addons[0].Enabled = true
		}
		return nil
	}})
	provider := &mockAddonController{reconcileFunc: func(context.Context, parentaddon.AddonConfig) error {
		return fmt.Errorf("%w: waiting", parentaddon.ErrPrerequisitesNotMet)
	}}
	registry := parentaddon.NewRegistry()
	registry.Register(&mockAddon{name: "vm", managerCtrl: provider})
	r := &AddonReconciler{Client: cli, APIReader: reader, Registry: registry, Controllers: map[string]parentaddon.AddonController{"vm": provider}}
	result, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(latest)})
	require.NoError(t, err)
	require.Equal(t, 30*time.Second, result.RequeueAfter)
	require.Equal(t, 2, reads)
	got := &storagev1alpha1.ManagedCluster{}
	require.NoError(t, backend.Get(ctx, client.ObjectKeyFromObject(latest), got))
	require.Equal(t, latest.Status.AddonStatus, got.Status.AddonStatus)
	require.Equal(t, latest.ResourceVersion, got.ResourceVersion)
}
