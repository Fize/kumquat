package mcs

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/fize/kumquat/engine/internal/addon"
	storagev1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	"github.com/fize/kumquat/engine/pkg/helm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	helm_release "helm.sh/helm/v3/pkg/release"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestControllersCleanupExactResourcesAndRBAC(t *testing.T) {
	manager := &ManagerController{lastBrokerConfig: map[string]string{"key": "value"}}
	agent := &AgentController{lastSubmarinerConfig: map[string]string{"key": "value"}}
	for _, tc := range []struct {
		name, release, namespace string
		controller               interface{}
		setHelm                  func(helm.HelmClient)
		last                     func() map[string]string
	}{
		{"manager", "submariner-k8s-broker", BrokerNamespace, manager, manager.SetHelmClient, func() map[string]string { return manager.lastBrokerConfig }},
		{"agent", "submariner", "submariner-operator", agent, agent.SetHelmClient, func() map[string]string { return agent.lastSubmarinerConfig }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cleanup, ok := tc.controller.(interface {
				Cleanup(context.Context, addon.AddonConfig) error
			})
			require.True(t, ok, "provider must implement Cleanup")
			scheme := runtime.NewScheme()
			require.NoError(t, clientgoscheme.AddToScheme(scheme))
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "gateway", Labels: map[string]string{"submariner.io/gateway": "true"}}}).WithObjects(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: tc.namespace, Annotations: map[string]string{addon.OwnershipKey: tc.release}}},
				&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: submarinerOperatorCRDRBACName, Labels: map[string]string{addon.OwnershipKey: "submariner"}}},
				&rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: submarinerOperatorCRDRBACName, Labels: map[string]string{addon.OwnershipKey: "submariner"}}},
				&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "unrelated-role"}},
			).Build()
			hc := helm.NewMockClient()
			hc.UninstallFn = func(string) error { return errors.New("uninstall failed") }
			tc.setHelm(hc)
			cfg := addon.AddonConfig{Client: cli}
			require.ErrorContains(t, cleanup.Cleanup(context.Background(), cfg), "uninstall failed")
			require.NotNil(t, tc.last())
			require.NoError(t, cli.Get(context.Background(), client.ObjectKey{Name: tc.namespace}, &corev1.Namespace{}))
			if tc.name == "agent" {
				require.NoError(t, cli.Get(context.Background(), client.ObjectKey{Name: submarinerOperatorCRDRBACName}, &rbacv1.ClusterRole{}))
				require.NoError(t, cli.Get(context.Background(), client.ObjectKey{Name: submarinerOperatorCRDRBACName}, &rbacv1.ClusterRoleBinding{}))
			}
			require.NoError(t, cli.Get(context.Background(), client.ObjectKey{Name: "unrelated-role"}, &rbacv1.ClusterRole{}))
			hc.UninstallFn = func(string) error { return nil }
			require.NoError(t, cleanup.Cleanup(context.Background(), cfg))
			require.Nil(t, tc.last())
			if tc.name == "agent" {
				require.True(t, apierrors.IsNotFound(cli.Get(context.Background(), client.ObjectKey{Name: submarinerOperatorCRDRBACName}, &rbacv1.ClusterRoleBinding{})))
			}
			if tc.name == "agent" {
				require.True(t, apierrors.IsNotFound(cli.Get(context.Background(), client.ObjectKey{Name: submarinerOperatorCRDRBACName}, &rbacv1.ClusterRole{})))
			}
			require.True(t, apierrors.IsNotFound(cli.Get(context.Background(), client.ObjectKey{Name: tc.namespace}, &corev1.Namespace{})))
			require.Equal(t, []string{tc.release, tc.release}, hc.UninstallCalls)
		})
	}
}

func TestControllersReenableAfterInterruptedCleanup(t *testing.T) {
	manager := &ManagerController{lastBrokerConfig: map[string]string{"key": "value"}}
	agent := &AgentController{lastSubmarinerConfig: map[string]string{"key": "value"}}
	for _, tc := range []struct {
		name, namespace string
		controller      interface {
			Cleanup(context.Context, addon.AddonConfig) error
			Reconcile(context.Context, addon.AddonConfig) error
		}
		setHelm func(helm.HelmClient)
	}{
		{"manager", BrokerNamespace, manager, manager.SetHelmClient},
		{"agent", "submariner-operator", agent, agent.SetHelmClient},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			scheme := runtime.NewScheme()
			require.NoError(t, clientgoscheme.AddToScheme(scheme))
			owner := "submariner-k8s-broker"
			if tc.name == "agent" {
				owner = "submariner"
			}
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: tc.namespace, Annotations: map[string]string{addon.OwnershipKey: owner}, Finalizers: []string{"test/hold"}}}
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "gateway", Labels: map[string]string{"submariner.io/gateway": "true"}}}).WithObjects(ns, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: BrokerSecretName, Namespace: BrokerNamespace}, Data: map[string][]byte{"token": []byte("token"), "ca.crt": []byte("ca")}}).Build()
			manager.mgrClient = cli
			hc := helm.NewMockClient()
			tc.setHelm(hc)
			cfg := addon.AddonConfig{Client: cli, Config: map[string]string{"brokerURL": "https://hub.example.test", "brokerToken": "token", "brokerCA": base64.StdEncoding.EncodeToString([]byte("ca")), "brokerNamespace": BrokerNamespace}}
			require.ErrorContains(t, tc.controller.Cleanup(ctx, cfg), "namespace cleanup pending")
			hc.InstallOrUpgradeFn = func(string, string, map[string]interface{}) (*helm_release.Release, error) {
				return nil, errors.New("install blocked")
			}
			require.ErrorContains(t, tc.controller.Reconcile(ctx, cfg), "install blocked")
			require.Len(t, hc.InstallOrUpgradeCalls, 1)
			flag := reflect.ValueOf(tc.controller).Elem().FieldByName("cleanupInProgress")
			require.True(t, flag.IsValid())
			require.True(t, flag.Bool())
			require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(ns), ns))
			ns.Finalizers = nil
			require.NoError(t, cli.Update(ctx, ns))
			hc.InstallOrUpgradeFn = func(string, string, map[string]interface{}) (*helm_release.Release, error) {
				return &helm_release.Release{}, nil
			}
			require.NoError(t, tc.controller.Reconcile(ctx, cfg))
			expectedInstalls := 2
			if tc.name == "manager" {
				expectedInstalls = 3
			}
			require.Len(t, hc.InstallOrUpgradeCalls, expectedInstalls)
			require.False(t, reflect.ValueOf(tc.controller).Elem().FieldByName("cleanupInProgress").Bool())
		})
	}
}

func TestControllersRejectUnownedNamespaceBeforeInstall(t *testing.T) {
	for _, name := range []string{"manager", "agent"} {
		t.Run(name, func(t *testing.T) {
			namespace := BrokerNamespace
			if name == "agent" {
				namespace = "submariner-operator"
			}
			scheme := runtime.NewScheme()
			require.NoError(t, clientgoscheme.AddToScheme(scheme))
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace, Annotations: map[string]string{"foreign": "kept"}}}
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "gateway", Labels: map[string]string{"submariner.io/gateway": "true"}}}).WithObjects(ns, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: BrokerSecretName, Namespace: BrokerNamespace}, Data: map[string][]byte{"token": []byte("token"), "ca.crt": []byte("ca")}}).Build()
			hc := helm.NewMockClient()
			cfg := addon.AddonConfig{Client: cli, APIReader: cli, Config: map[string]string{"brokerURL": "https://hub.example.test", "brokerToken": "token", "brokerCA": base64.StdEncoding.EncodeToString([]byte("ca")), "brokerNamespace": BrokerNamespace}}
			var err error
			if name == "agent" {
				c := &AgentController{mgrClient: cli}
				c.SetHelmClient(hc)
				err = c.Reconcile(context.Background(), cfg)
			} else {
				c := &ManagerController{mgrClient: cli}
				c.SetHelmClient(hc)
				err = c.Reconcile(context.Background(), cfg)
			}
			require.ErrorContains(t, err, "not owned")
			require.Empty(t, hc.InstallOrUpgradeCalls)
			got := &corev1.Namespace{}
			require.NoError(t, cli.Get(context.Background(), client.ObjectKeyFromObject(ns), got))
			require.Equal(t, ns.Annotations, got.Annotations)
			require.True(t, apierrors.IsNotFound(cli.Get(context.Background(), client.ObjectKey{Name: submarinerOperatorCRDRBACName}, &rbacv1.ClusterRole{})))
		})
	}
}

func TestAgentCleanupPreservesRBACOnNamespaceOwnershipReadFailure(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	role := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: submarinerOperatorCRDRBACName, Labels: map[string]string{addon.OwnershipKey: "submariner"}}}
	cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "gateway", Labels: map[string]string{"submariner.io/gateway": "true"}}}).WithObjects(role).Build()
	reader := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "gateway", Labels: map[string]string{"submariner.io/gateway": "true"}}}).WithInterceptorFuncs(interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
		if _, ok := obj.(*corev1.Namespace); ok {
			return errors.New("ownership unavailable")
		}
		return cli.Get(ctx, key, obj, opts...)
	}}).Build()
	c := &AgentController{lastSubmarinerConfig: map[string]string{"key": "value"}}
	hc := helm.NewMockClient()
	c.SetHelmClient(hc)
	require.ErrorContains(t, c.Cleanup(context.Background(), addon.AddonConfig{Client: cli, APIReader: reader}), "ownership unavailable")
	require.NoError(t, cli.Get(context.Background(), client.ObjectKeyFromObject(role), &rbacv1.ClusterRole{}))
	require.Empty(t, hc.UninstallCalls)
	require.NotNil(t, c.lastSubmarinerConfig)
}

func TestAgentCleanupPreservesUnownedOperatorRBAC(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	role := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: submarinerOperatorCRDRBACName, Labels: map[string]string{"app.kubernetes.io/managed-by": "kumquat"}}}
	binding := &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: submarinerOperatorCRDRBACName, Labels: map[string]string{addon.OwnershipKey: "other"}}}
	cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "gateway", Labels: map[string]string{"submariner.io/gateway": "true"}}}).WithObjects(role, binding).Build()
	c := &AgentController{}
	hc := helm.NewMockClient()
	c.SetHelmClient(hc)
	require.NoError(t, c.Cleanup(context.Background(), addon.AddonConfig{Client: cli, APIReader: cli}))
	require.NoError(t, cli.Get(context.Background(), client.ObjectKeyFromObject(role), &rbacv1.ClusterRole{}))
	require.NoError(t, cli.Get(context.Background(), client.ObjectKeyFromObject(binding), &rbacv1.ClusterRoleBinding{}))
	require.Empty(t, hc.UninstallCalls)
}

func TestAgentRejectsUnownedOperatorRBAC(t *testing.T) {
	for _, binding := range []bool{false, true} {
		t.Run(fmt.Sprint(binding), func(t *testing.T) {
			scheme := runtime.NewScheme()
			require.NoError(t, clientgoscheme.AddToScheme(scheme))
			role := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: submarinerOperatorCRDRBACName, Labels: map[string]string{"app.kubernetes.io/managed-by": "kumquat"}}}
			if binding {
				role.Labels[addon.OwnershipKey] = "submariner"
			}
			rb := &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: submarinerOperatorCRDRBACName}}
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "gateway", Labels: map[string]string{"submariner.io/gateway": "true"}}}).WithObjects(role, rb, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "submariner-operator", Annotations: map[string]string{addon.OwnershipKey: "submariner"}}}).Build()
			c := &AgentController{mgrClient: cli}
			hc := helm.NewMockClient()
			c.SetHelmClient(hc)
			err := c.Reconcile(context.Background(), addon.AddonConfig{Client: cli, APIReader: cli, Config: map[string]string{"brokerURL": "https://hub.example.test", "brokerToken": "token"}})
			require.ErrorContains(t, err, "not owned")
			require.Empty(t, hc.InstallOrUpgradeCalls)
			got := &rbacv1.ClusterRoleBinding{}
			require.NoError(t, cli.Get(context.Background(), client.ObjectKeyFromObject(rb), got))
			require.Equal(t, rb.Labels, got.Labels)
		})
	}
}

func TestAgentCleanupWaitsForBothRBACResources(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	role := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: submarinerOperatorCRDRBACName, Labels: map[string]string{addon.OwnershipKey: "submariner"}, Finalizers: []string{"test/hold"}}}
	binding := &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: submarinerOperatorCRDRBACName, Labels: map[string]string{addon.OwnershipKey: "submariner"}, Finalizers: []string{"test/hold"}}}
	cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "gateway", Labels: map[string]string{"submariner.io/gateway": "true"}}}).WithObjects(role, binding, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "unrelated-role"}}).Build()
	agent := &AgentController{lastSubmarinerConfig: map[string]string{"key": "value"}}
	agent.SetHelmClient(helm.NewMockClient())
	cfg := addon.AddonConfig{Client: cli}
	err := agent.Cleanup(ctx, cfg)
	require.ErrorContains(t, err, "RBAC cleanup pending")
	require.ErrorContains(t, err, "ClusterRoleBinding")
	require.NotNil(t, agent.lastSubmarinerConfig)
	for _, obj := range []client.Object{role, binding} {
		require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(obj), obj))
		require.False(t, obj.GetDeletionTimestamp().IsZero())
		obj.SetFinalizers(nil)
		require.NoError(t, cli.Update(ctx, obj))
	}
	require.NoError(t, agent.Cleanup(ctx, cfg))
	require.Nil(t, agent.lastSubmarinerConfig)
	require.True(t, apierrors.IsNotFound(cli.Get(ctx, client.ObjectKeyFromObject(role), &rbacv1.ClusterRole{})))
	require.True(t, apierrors.IsNotFound(cli.Get(ctx, client.ObjectKeyFromObject(binding), &rbacv1.ClusterRoleBinding{})))
	require.NoError(t, cli.Get(ctx, client.ObjectKey{Name: "unrelated-role"}, &rbacv1.ClusterRole{}))
}

func TestAgentCleanupUsesAuthoritativeRBACReader(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	cached := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "gateway", Labels: map[string]string{"submariner.io/gateway": "true"}}}).Build()
	role := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: submarinerOperatorCRDRBACName, Labels: map[string]string{addon.OwnershipKey: "submariner"}}}
	binding := &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: submarinerOperatorCRDRBACName, Labels: map[string]string{addon.OwnershipKey: "submariner"}}}
	authoritative := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "gateway", Labels: map[string]string{"submariner.io/gateway": "true"}}}).WithObjects(role, binding).Build()
	agent := &AgentController{lastSubmarinerConfig: map[string]string{"key": "value"}}
	agent.SetHelmClient(helm.NewMockClient())
	cfg := addon.AddonConfig{Client: cached, APIReader: authoritative}
	require.ErrorContains(t, agent.Cleanup(ctx, cfg), "RBAC cleanup pending")
	require.NotNil(t, agent.lastSubmarinerConfig)
	require.NoError(t, authoritative.Delete(ctx, role))
	require.NoError(t, authoritative.Delete(ctx, binding))
	require.NoError(t, agent.Cleanup(ctx, cfg))
	require.Nil(t, agent.lastSubmarinerConfig)
}

func TestAgentCleanupAggregatesRBACObservationErrors(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "gateway", Labels: map[string]string{"submariner.io/gateway": "true"}}}).Build()
	reader := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "gateway", Labels: map[string]string{"submariner.io/gateway": "true"}}}).WithInterceptorFuncs(interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			switch obj.(type) {
			case *rbacv1.ClusterRole:
				return errors.New("role observation denied")
			case *rbacv1.ClusterRoleBinding:
				return errors.New("binding observation denied")
			}
			return c.Get(ctx, key, obj, opts...)
		},
	}).Build()
	agent := &AgentController{lastSubmarinerConfig: map[string]string{"key": "value"}}
	agent.SetHelmClient(helm.NewMockClient())
	err := agent.Cleanup(context.Background(), addon.AddonConfig{Client: cli, APIReader: reader})
	require.ErrorContains(t, err, "role observation denied")
	require.ErrorContains(t, err, "binding observation denied")
	require.NotNil(t, agent.lastSubmarinerConfig)
}

func TestGetBrokerInfo(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)

	tests := []struct {
		name          string
		existingObjs  []runtime.Object
		expectedInfo  map[string]string
		expectedError string
	}{
		{
			name: "Secret exists directly",
			existingObjs: []runtime.Object{
				&corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{
						Name:      BrokerSecretName,
						Namespace: BrokerNamespace,
					},
					Data: map[string][]byte{
						"token":  []byte("my-token"),
						"ca.crt": []byte("my-ca"),
					},
				},
			},
			expectedInfo: map[string]string{
				"brokerURL":   "https://kubernetes.default.svc:443",
				"brokerToken": "my-token",
				"brokerCA":    base64.StdEncoding.EncodeToString([]byte("my-ca")),
			},
		},
		{
			name:          "No secret",
			existingObjs:  []runtime.Object{},
			expectedError: "failed to get broker secret",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := fake.NewClientBuilder().
				WithScheme(scheme).WithObjects(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "gateway", Labels: map[string]string{"submariner.io/gateway": "true"}}}).
				WithRuntimeObjects(tt.existingObjs...).
				Build()

			c := &ManagerController{
				mgrClient: client,
			}

			info, err := c.getBrokerInfo(context.Background(), nil)

			if tt.expectedError != "" {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.expectedError)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.expectedInfo, info)
			}
		})
	}
}

func TestMCSAddon_Name(t *testing.T) {
	a := &MCSAddon{}
	assert.Equal(t, AddonName, a.Name())
}

func TestMCSAddon_Manifests(t *testing.T) {
	a := &MCSAddon{}
	manifests := a.Manifests()
	assert.Empty(t, manifests)
}

func TestMCSAddon_AgentController(t *testing.T) {
	a := &MCSAddon{}
	// AgentController doesn't require manager
	ctrl, err := a.AgentController(nil)
	assert.NoError(t, err)
	assert.NotNil(t, ctrl)
}

func TestAgentController_Reconcile_NotReady(t *testing.T) {
	ac := &AgentController{}
	config := addon.AddonConfig{
		ClusterName: "test-cluster",
		Config:      map[string]string{},
	}

	// Should return ErrPrerequisitesNotMet when not ready (no broker URL/token)
	err := ac.Reconcile(context.Background(), config)
	assert.Error(t, err)
	assert.ErrorIs(t, err, addon.ErrPrerequisitesNotMet)
}

func TestAgentController_Reconcile_PartialConfig(t *testing.T) {
	ac := &AgentController{}
	config := addon.AddonConfig{
		ClusterName: "test-cluster",
		Config: map[string]string{
			"brokerURL": "https://broker.example.com",
			// Missing token - should not proceed
		},
	}

	err := ac.Reconcile(context.Background(), config)
	assert.Error(t, err)
	assert.ErrorIs(t, err, addon.ErrPrerequisitesNotMet)
}

func TestManagerController_Reconcile_NeedUpdate(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	require.NoError(t, storagev1alpha1.AddToScheme(scheme))

	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      BrokerSecretName,
			Namespace: BrokerNamespace,
		},
		Data: map[string][]byte{
			"token":  []byte("new-token"),
			"ca.crt": []byte("new-ca"),
		},
	}

	cluster := &storagev1alpha1.ManagedCluster{
		ObjectMeta: metav1.ObjectMeta{
			Name: "test-cluster",
		},
		Spec: storagev1alpha1.ManagedClusterSpec{
			Addons: []storagev1alpha1.ClusterAddon{
				{
					Name:    AddonName,
					Enabled: true,
					Config: map[string]string{
						"brokerURL":   "old-url",
						"brokerToken": "old-token",
					},
				},
			},
		},
	}

	client := fake.NewClientBuilder().
		WithScheme(scheme).WithObjects(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "gateway", Labels: map[string]string{"submariner.io/gateway": "true"}}}).
		WithRuntimeObjects(secret, cluster).
		Build()

	mc := &ManagerController{
		mgrClient: client,
	}
	mockHelm := helm.NewMockClient()
	mc.SetHelmClient(mockHelm)

	config := addon.AddonConfig{
		ClusterName: "test-cluster",
		Config: map[string]string{
			"brokerURL":   "old-url",
			"brokerToken": "old-token",
		},
		Client: client,
	}

	err := mc.Reconcile(context.Background(), config)
	assert.NoError(t, err)

	var updated storagev1alpha1.ManagedCluster
	require.NoError(t, client.Get(context.Background(), types.NamespacedName{Name: "test-cluster"}, &updated))
	require.Len(t, updated.Spec.Addons, 1)
	assert.Equal(t, "old-url", updated.Spec.Addons[0].Config["brokerURL"])
	assert.Equal(t, "new-token", updated.Spec.Addons[0].Config["brokerToken"])
	assert.Equal(t, BrokerNamespace, updated.Spec.Addons[0].Config["brokerNamespace"])
}

func TestConstants(t *testing.T) {
	assert.Equal(t, "mcs-lighthouse", AddonName)
	assert.Equal(t, "submariner-k8s-broker", BrokerNamespace)
	assert.Equal(t, "submariner-k8s-broker-client-token", BrokerSecretName)
}

// ============== New tests using mock Helm client ==============

func TestManagerController_EnsureBroker_Success(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)

	client := fake.NewClientBuilder().
		WithScheme(scheme).WithObjects(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "gateway", Labels: map[string]string{"submariner.io/gateway": "true"}}}).
		Build()

	mockHelm := helm.NewMockClient()

	mc := &ManagerController{
		mgrClient: client,
	}
	mc.SetHelmClient(mockHelm)

	err := mc.ensureBroker(context.Background(), addon.AddonConfig{
		Config: map[string]string{},
		Client: client,
	})
	assert.NoError(t, err)

	// Verify helm was called correctly
	require.Len(t, mockHelm.InstallOrUpgradeCalls, 1)
	call := mockHelm.InstallOrUpgradeCalls[0]
	assert.Equal(t, "submariner-k8s-broker", call.ReleaseName)
	assert.Contains(t, call.ChartPath, "submariner-k8s-broker")
}

func TestManagerController_EnsureBroker_HelmError(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)

	client := fake.NewClientBuilder().
		WithScheme(scheme).WithObjects(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "gateway", Labels: map[string]string{"submariner.io/gateway": "true"}}}).
		Build()

	mockHelm := helm.NewMockClient()
	mockHelm.InstallOrUpgradeFn = func(releaseName string, chartPath string, values map[string]interface{}) (*helm_release.Release, error) {
		return nil, errors.New("helm install failed")
	}

	mc := &ManagerController{
		mgrClient: client,
	}
	mc.SetHelmClient(mockHelm)

	err := mc.ensureBroker(context.Background(), addon.AddonConfig{
		Config: map[string]string{},
		Client: client,
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "helm install failed")
}

func TestManagerController_Reconcile_Success(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	require.NoError(t, storagev1alpha1.AddToScheme(scheme))

	// Setup broker secret
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      BrokerSecretName,
			Namespace: BrokerNamespace,
		},
		Data: map[string][]byte{
			"token":  []byte("broker-token"),
			"ca.crt": []byte("broker-ca"),
		},
	}

	// Setup cluster with addon
	cluster := &storagev1alpha1.ManagedCluster{
		ObjectMeta: metav1.ObjectMeta{
			Name: "test-cluster",
		},
		Spec: storagev1alpha1.ManagedClusterSpec{
			Addons: []storagev1alpha1.ClusterAddon{
				{
					Name:    AddonName,
					Enabled: true,
					Config:  map[string]string{},
				},
			},
		},
	}

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).WithObjects(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "gateway", Labels: map[string]string{"submariner.io/gateway": "true"}}}).
		WithRuntimeObjects(secret, cluster).
		Build()

	mockHelm := helm.NewMockClient()

	mc := &ManagerController{
		mgrClient: fakeClient,
	}
	mc.SetHelmClient(mockHelm)

	config := addon.AddonConfig{
		ClusterName: "test-cluster",
		Config:      map[string]string{},
		Client:      fakeClient,
	}

	err := mc.Reconcile(context.Background(), config)
	assert.NoError(t, err)

	// Verify broker was installed
	require.Len(t, mockHelm.InstallOrUpgradeCalls, 2)
}

func TestAgentController_Reconcile_WithMockHelm(t *testing.T) {
	mockHelm := helm.NewMockClient()

	ac := &AgentController{}
	ac.SetHelmClient(mockHelm)

	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	config := addon.AddonConfig{
		Client:      fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "gateway", Labels: map[string]string{"submariner.io/gateway": "true"}}}).Build(),
		ClusterName: "test-cluster",
		Config: map[string]string{
			"brokerURL":       "https://broker.example.com",
			"brokerToken":     "test-token",
			"brokerCA":        base64.StdEncoding.EncodeToString([]byte("test-ca")),
			"brokerNamespace": BrokerNamespace,
		},
	}

	err := ac.Reconcile(context.Background(), config)
	assert.NoError(t, err)

	// Verify helm was called with correct values
	require.Len(t, mockHelm.InstallOrUpgradeCalls, 1)
	call := mockHelm.InstallOrUpgradeCalls[0]
	assert.Equal(t, "submariner", call.ReleaseName)
	assert.Contains(t, call.ChartPath, "submariner")

	// Verify values contain broker info
	broker := call.Values["broker"].(map[string]interface{})
	assert.Equal(t, "broker.example.com", broker["server"])
	assert.Equal(t, "test-token", broker["token"])

	// Verify submariner config
	submariner := call.Values["submariner"].(map[string]interface{})
	assert.Equal(t, "test-cluster", submariner["clusterId"])
	assert.Equal(t, true, submariner["serviceDiscovery"])
}

func TestAgentController_Reconcile_HelmError(t *testing.T) {
	mockHelm := helm.NewMockClient()
	mockHelm.InstallOrUpgradeFn = func(releaseName string, chartPath string, values map[string]interface{}) (*helm_release.Release, error) {
		return nil, errors.New("helm install failed")
	}

	ac := &AgentController{}
	ac.SetHelmClient(mockHelm)

	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	config := addon.AddonConfig{
		Client:      fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "gateway", Labels: map[string]string{"submariner.io/gateway": "true"}}}).Build(),
		ClusterName: "test-cluster",
		Config: map[string]string{
			"brokerURL":       "https://broker.example.com",
			"brokerToken":     "test-token",
			"brokerCA":        base64.StdEncoding.EncodeToString([]byte("test-ca")),
			"brokerNamespace": BrokerNamespace,
		},
	}

	err := ac.Reconcile(context.Background(), config)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to install submariner agent")
}

func TestGetHelmClient_DefaultCreation(t *testing.T) {
	// Test that getHelmClient returns injected client when available
	mc := &ManagerController{}
	mockHelm := helm.NewMockClient()
	mc.SetHelmClient(mockHelm)

	client, err := mc.getHelmClient(BrokerNamespace)
	assert.NoError(t, err)
	assert.Equal(t, mockHelm, client)
}

func TestResolveChartURL_VersionOptional(t *testing.T) {
	// Test that version can be omitted and defaults to "*" (latest)
	tests := []struct {
		name    string
		cfg     chartURLConfig
		want    string
		wantErr bool
	}{
		{
			name: "With explicit version",
			cfg: chartURLConfig{
				RepoURL:      "https://submariner-io.github.io/submariner-charts/charts",
				ChartName:    "submariner-k8s-broker",
				ChartVersion: "0.23.0-m0",
			},
			want: "https://submariner-io.github.io/submariner-charts/charts/submariner-k8s-broker-0.23.0-m0.tgz",
		},
		{
			name: "Without version (uses latest)",
			cfg: chartURLConfig{
				RepoURL:      "https://submariner-io.github.io/submariner-charts/charts",
				ChartName:    "submariner-k8s-broker",
				ChartVersion: "",
			},
			want: "https://submariner-io.github.io/submariner-charts/charts/submariner-k8s-broker-*.tgz",
		},
		{
			name: "With direct URL (ignores version)",
			cfg: chartURLConfig{
				URL:          "https://example.com/charts/my-chart.tgz",
				ChartVersion: "1.0.0", // Should be ignored
			},
			want: "https://example.com/charts/my-chart.tgz",
		},
		{
			name: "Missing chart name",
			cfg: chartURLConfig{
				RepoURL:      "https://submariner-io.github.io/submariner-charts/charts",
				ChartName:    "",
				ChartVersion: "0.23.0",
			},
			wantErr: true,
		},
		{
			name: "Invalid repo URL",
			cfg: chartURLConfig{
				RepoURL:      "not-a-url",
				ChartName:    "my-chart",
				ChartVersion: "1.0.0",
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := resolveChartURL(tt.cfg)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.want, got)
			}
		})
	}
}

func TestAgentController_GetHelmClient_DefaultCreation(t *testing.T) {
	// Test that getHelmClient returns injected client when available
	ac := &AgentController{}
	mockHelm := helm.NewMockClient()
	ac.SetHelmClient(mockHelm)

	client, err := ac.getHelmClient("submariner-operator")
	assert.NoError(t, err)
	assert.Equal(t, mockHelm, client)
}
func TestManagerController_BrokerConfigChanged_Detection(t *testing.T) {
	// Test that broker config changes are properly detected and trigger upgrade
	mc := &ManagerController{}

	// First reconciliation - should detect as changed (first time)
	config1 := addon.AddonConfig{
		Config: map[string]string{
			ConfigBrokerChartVersion: "0.23.0-m0",
		},
	}
	changed := mc.shouldUpdateBroker(config1.Config)
	assert.True(t, changed, "should detect change on first reconciliation")

	// Second reconciliation with same config - should still detect change
	// because we haven't called updateLastBrokerConfig
	changed = mc.shouldUpdateBroker(config1.Config)
	assert.True(t, changed, "should still detect change when config hasn't been marked as applied")

	// Third reconciliation with version change - should detect change
	config2 := addon.AddonConfig{
		Config: map[string]string{
			ConfigBrokerChartVersion: "0.24.0", // Changed version
		},
	}
	changed = mc.shouldUpdateBroker(config2.Config)
	assert.True(t, changed, "should detect change when version updated")

	// Fourth reconciliation with different repo - should detect change
	config3 := addon.AddonConfig{
		Config: map[string]string{
			ConfigBrokerChartVersion: "0.24.0",
			ConfigBrokerChartRepoURL: "https://custom-repo.example.com", // Changed repo
		},
	}
	changed = mc.shouldUpdateBroker(config3.Config)
	assert.True(t, changed, "should detect change when repo URL updated")
}

func TestAgentController_SubmarinerConfigChanged_Detection(t *testing.T) {
	// Test that submariner config changes are properly detected and trigger upgrade
	ac := &AgentController{}

	// First reconciliation - should detect as changed (first time)
	config1 := addon.AddonConfig{
		Config: map[string]string{
			ConfigSubmarinerChartVersion: "0.7.0",
			"brokerURL":                  "https://broker.example.com",
			"brokerToken":                "token123",
		},
	}
	changed := ac.hasSubmarinerConfigChanged(config1.Config)
	assert.True(t, changed, "should detect change on first reconciliation")

	// Second reconciliation with same config - should not detect change
	changed = ac.hasSubmarinerConfigChanged(config1.Config)
	assert.False(t, changed, "should not detect change when config is same")

	// Third reconciliation with chart version change - should detect change
	config2 := addon.AddonConfig{
		Config: map[string]string{
			ConfigSubmarinerChartVersion: "0.8.0", // Changed version
			"brokerURL":                  "https://broker.example.com",
			"brokerToken":                "token123",
		},
	}
	changed = ac.hasSubmarinerConfigChanged(config2.Config)
	assert.True(t, changed, "should detect change when chart version updated")

	// Fourth reconciliation with broker token change - should detect change
	config3 := addon.AddonConfig{
		Config: map[string]string{
			ConfigSubmarinerChartVersion: "0.8.0",
			"brokerURL":                  "https://broker.example.com",
			"brokerToken":                "token456", // Changed token
		},
	}
	changed = ac.hasSubmarinerConfigChanged(config3.Config)
	assert.True(t, changed, "should detect change when broker token updated")

	// Fifth reconciliation with same token - should not detect change
	changed = ac.hasSubmarinerConfigChanged(config3.Config)
	assert.False(t, changed, "should not detect change when config is same after update")
}
func TestAgentCleanupRBACUIDReplacementIsPreserved(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	role := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: submarinerOperatorCRDRBACName, UID: types.UID("original"), Labels: map[string]string{addon.OwnershipKey: "submariner"}}}
	cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "gateway", Labels: map[string]string{"submariner.io/gateway": "true"}}}).WithObjects(role).WithInterceptorFuncs(interceptor.Funcs{Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
		if _, ok := obj.(*rbacv1.ClusterRole); !ok {
			return c.Delete(ctx, obj, opts...)
		}
		options := &client.DeleteOptions{}
		options.ApplyOptions(opts)
		require.NotNil(t, options.Preconditions)
		require.NotNil(t, options.Preconditions.UID)
		require.Equal(t, role.UID, *options.Preconditions.UID)
		require.NoError(t, c.Delete(ctx, role))
		replacement := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: role.Name, UID: types.UID("replacement")}}
		require.NoError(t, c.Create(ctx, replacement))
		// The fake client does not enforce UID preconditions; emulate API-server Conflict.
		return apierrors.NewConflict(schema.GroupResource{Group: rbacv1.GroupName, Resource: "clusterroles"}, role.Name, errors.New("UID conflict"))
	}}).Build()
	c := &AgentController{lastSubmarinerConfig: map[string]string{"key": "value"}}
	c.SetHelmClient(helm.NewMockClient())
	require.ErrorContains(t, c.Cleanup(ctx, addon.AddonConfig{Client: cli, APIReader: cli}), "UID conflict")
	got := &rbacv1.ClusterRole{}
	require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(role), got))
	require.Equal(t, types.UID("replacement"), got.UID)
	require.NotNil(t, c.lastSubmarinerConfig)
}
func TestOperatorRBACUsesReleaseNamespaceInsteadOfAgentPodNamespace(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "gateway", Labels: map[string]string{"submariner.io/gateway": "true"}}}).Build()
	c := &AgentController{namespace: "kumquat-system", mgrClient: cli}
	require.NoError(t, c.ensureOperatorCRDRBAC(context.Background(), addon.AddonConfig{Client: cli, APIReader: cli}))
	binding := &rbacv1.ClusterRoleBinding{}
	require.NoError(t, cli.Get(context.Background(), client.ObjectKey{Name: submarinerOperatorCRDRBACName}, binding))
	require.Equal(t, []rbacv1.Subject{{Kind: rbacv1.ServiceAccountKind, Name: "submariner-operator", Namespace: "submariner-operator"}}, binding.Subjects)
}
func TestOperatorRBACRepairsOwnedBindingFromOldNamespace(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	binding := &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: submarinerOperatorCRDRBACName, Labels: map[string]string{addon.OwnershipKey: "submariner"}}, RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: submarinerOperatorCRDRBACName}, Subjects: []rbacv1.Subject{{Kind: rbacv1.ServiceAccountKind, Name: "submariner-operator", Namespace: "kumquat-system"}}}
	cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "gateway", Labels: map[string]string{"submariner.io/gateway": "true"}}}).WithObjects(binding).Build()
	c := &AgentController{namespace: "kumquat-system", mgrClient: cli}
	require.NoError(t, c.ensureOperatorCRDRBAC(context.Background(), addon.AddonConfig{Client: cli, APIReader: cli}))
	got := &rbacv1.ClusterRoleBinding{}
	require.NoError(t, cli.Get(context.Background(), client.ObjectKeyFromObject(binding), got))
	require.Equal(t, []rbacv1.Subject{{Kind: rbacv1.ServiceAccountKind, Name: "submariner-operator", Namespace: "submariner-operator"}}, got.Subjects)
	require.Equal(t, binding.Labels, got.Labels)
	require.Equal(t, binding.RoleRef, got.RoleRef)
}

func TestManagerInstallsHubMemberWithInternalBroker(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	require.NoError(t, storagev1alpha1.AddToScheme(scheme))
	cluster := &storagev1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "edge"}, Spec: storagev1alpha1.ManagedClusterSpec{Addons: []storagev1alpha1.ClusterAddon{{Name: AddonName, Enabled: true, Config: map[string]string{"brokerURL": "https://external-hub:6443"}}}}}
	cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "gateway", Labels: map[string]string{"submariner.io/gateway": "true"}}}).WithObjects(cluster,
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "hub-node", Labels: map[string]string{"submariner.io/gateway": "true"}}},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: BrokerSecretName, Namespace: BrokerNamespace}, Data: map[string][]byte{"token": []byte("token"), "ca.crt": []byte("ca")}}).Build()
	hc := helm.NewMockClient()
	c := &ManagerController{mgrClient: cli, helmClient: hc}
	require.NoError(t, c.Reconcile(context.Background(), addon.AddonConfig{Client: cli, APIReader: cli, ClusterName: "edge", Config: cluster.Spec.Addons[0].Config}))
	require.Len(t, hc.InstallOrUpgradeCalls, 2, "Hub must install broker and its own operator member")
	member := hc.InstallOrUpgradeCalls[1]
	require.Equal(t, "submariner", member.ReleaseName)
	require.Equal(t, "hub", member.Values["submariner"].(map[string]interface{})["clusterId"])
	require.Equal(t, "kubernetes.default.svc:443", member.Values["broker"].(map[string]interface{})["server"])
	require.NoError(t, cli.Get(context.Background(), client.ObjectKey{Name: "edge"}, cluster))
	require.Equal(t, "https://external-hub:6443", cluster.Spec.Addons[0].Config["brokerURL"])
}

func TestMembersRequireExplicitGatewayBeforeSideEffects(t *testing.T) {
	for _, manager := range []bool{false, true} {
		t.Run(fmt.Sprint(manager), func(t *testing.T) {
			scheme := runtime.NewScheme()
			require.NoError(t, clientgoscheme.AddToScheme(scheme))
			cli := fake.NewClientBuilder().WithScheme(scheme).Build()
			hc := helm.NewMockClient()
			cfg := addon.AddonConfig{Client: cli, APIReader: cli, Config: map[string]string{"brokerURL": "https://broker", "brokerToken": "token"}}
			var err error
			if manager {
				c := &ManagerController{mgrClient: cli, helmClient: hc}
				err = c.Reconcile(context.Background(), cfg)
			} else {
				c := &AgentController{helmClient: hc}
				err = c.Reconcile(context.Background(), cfg)
			}
			require.ErrorIs(t, err, addon.ErrPrerequisitesNotMet)
			require.ErrorContains(t, err, "submariner.io/gateway=true")
			require.Empty(t, hc.InstallOrUpgradeCalls)
			ns := &corev1.NamespaceList{}
			require.NoError(t, cli.List(context.Background(), ns))
			require.Empty(t, ns.Items)
		})
	}
}

func TestManagerCleanupWaitsForHubMemberBeforeBroker(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	member := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "submariner-operator", Annotations: map[string]string{addon.OwnershipKey: "submariner"}, Finalizers: []string{"test/hold"}}}
	broker := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: BrokerNamespace, Annotations: map[string]string{addon.OwnershipKey: "submariner-k8s-broker"}}}
	role := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: submarinerOperatorCRDRBACName, Labels: map[string]string{addon.OwnershipKey: "submariner"}}}
	cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(member, broker, role).Build()
	hc := helm.NewMockClient()
	c := &ManagerController{helmClient: hc, lastBrokerConfig: map[string]string{"kept": "true"}}
	cfg := addon.AddonConfig{Client: cli, APIReader: cli}
	require.ErrorContains(t, c.Cleanup(ctx, cfg), "namespace cleanup pending")
	require.Equal(t, []string{"submariner"}, hc.UninstallCalls)
	require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(broker), broker))
	require.NotNil(t, c.lastBrokerConfig)
	require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(member), member))
	member.Finalizers = nil
	require.NoError(t, cli.Update(ctx, member))
	require.NoError(t, c.Cleanup(ctx, cfg))
	require.Equal(t, []string{"submariner", "submariner-k8s-broker"}, hc.UninstallCalls)
	require.True(t, apierrors.IsNotFound(cli.Get(ctx, client.ObjectKeyFromObject(role), role)))
	require.Nil(t, c.lastBrokerConfig)
}

func TestManagerReadsBrokerCredentialsAuthoritatively(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	require.NoError(t, storagev1alpha1.AddToScheme(scheme))
	cluster := &storagev1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "edge"}, Spec: storagev1alpha1.ManagedClusterSpec{Addons: []storagev1alpha1.ClusterAddon{{Name: AddonName, Enabled: true}}}}
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: BrokerSecretName, Namespace: BrokerNamespace}, Data: map[string][]byte{"token": []byte("stale"), "ca.crt": []byte("ca")}}
	cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cluster, secret).Build()
	fresh := secret.DeepCopy()
	fresh.Data["token"] = []byte("fresh")
	reader := fake.NewClientBuilder().WithScheme(scheme).WithObjects(fresh, &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "gateway", Labels: map[string]string{"submariner.io/gateway": "true"}}}).Build()
	// Namespace/RBAC ownership reads must observe writes, while the broker read must bypass the cache.
	authoritative := interceptor.NewClient(cli, interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
		if _, ok := obj.(*corev1.Secret); ok && key.Name == BrokerSecretName {
			return reader.Get(ctx, key, obj, opts...)
		}
		return c.Get(ctx, key, obj, opts...)
	}, List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
		return reader.List(ctx, list, opts...)
	}})
	hc := helm.NewMockClient()
	c := &ManagerController{mgrClient: cli, helmClient: hc}
	require.NoError(t, c.Reconcile(context.Background(), addon.AddonConfig{Client: cli, APIReader: authoritative, ClusterName: "edge", Config: map[string]string{}}))
	require.Equal(t, "fresh", hc.InstallOrUpgradeCalls[1].Values["broker"].(map[string]interface{})["token"])
}

func TestHubMemberIdentityCannotBeOverriddenByChartValues(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	require.NoError(t, storagev1alpha1.AddToScheme(scheme))
	cfg := map[string]string{"brokerURL": "https://external-hub:6443", ConfigSubmarinerValuesConfigMap: "operator-values"}
	cluster := &storagev1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "edge"}, Spec: storagev1alpha1.ManagedClusterSpec{Addons: []storagev1alpha1.ClusterAddon{{Name: AddonName, Enabled: true, Config: cfg}}}}
	cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cluster, &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "gateway", Labels: map[string]string{"submariner.io/gateway": "true"}}},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: BrokerSecretName, Namespace: BrokerNamespace}, Data: map[string][]byte{"token": []byte("token"), "ca.crt": []byte("ca")}},
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "operator-values", Namespace: "submariner-operator"}, Data: map[string]string{"values.yaml": "submariner:\n  clusterId: edge\n  cableDriver: libreswan\nbroker:\n  server: https://external-override\n"}}).Build()
	hc := helm.NewMockClient()
	c := &ManagerController{mgrClient: cli, helmClient: hc}
	require.NoError(t, c.Reconcile(ctx, addon.AddonConfig{Client: cli, APIReader: cli, ClusterName: "edge", Config: cfg}))
	member := hc.InstallOrUpgradeCalls[1]
	require.Equal(t, "hub", member.Values["submariner"].(map[string]interface{})["clusterId"])
	require.Equal(t, "libreswan", member.Values["submariner"].(map[string]interface{})["cableDriver"])
	require.Equal(t, "kubernetes.default.svc:443", member.Values["broker"].(map[string]interface{})["server"])
}

func TestReservedHubIDRejectedBeforeInstallation(t *testing.T) {
	for _, manager := range []bool{false, true} {
		t.Run(fmt.Sprint(manager), func(t *testing.T) {
			scheme := runtime.NewScheme()
			require.NoError(t, clientgoscheme.AddToScheme(scheme))
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "gateway", Labels: map[string]string{"submariner.io/gateway": "true"}}}).Build()
			hc := helm.NewMockClient()
			cfg := addon.AddonConfig{Client: cli, APIReader: cli, ClusterName: "hub", Config: map[string]string{"brokerURL": "https://broker", "brokerToken": "token"}}
			var err error
			if manager {
				c := &ManagerController{mgrClient: cli, helmClient: hc}
				err = c.Reconcile(context.Background(), cfg)
			} else {
				c := &AgentController{helmClient: hc}
				err = c.Reconcile(context.Background(), cfg)
			}
			require.ErrorIs(t, err, addon.ErrPrerequisitesNotMet)
			require.ErrorContains(t, err, "reserved Hub cluster ID")
			require.Empty(t, hc.InstallOrUpgradeCalls)
			ns := &corev1.NamespaceList{}
			require.NoError(t, cli.List(context.Background(), ns))
			require.Empty(t, ns.Items)
		})
	}
}

func TestOperatorChartBrokerServerUsesHTTPSURLHost(t *testing.T) {
	for _, tc := range [][2]string{{"https://kubernetes.default.svc:443", "kubernetes.default.svc:443"}, {"https://external-hub:6443", "external-hub:6443"}, {"https://external-hub/", "external-hub"}, {"https://[2001:db8::1]:6443/", "[2001:db8::1]:6443"}} {
		endpoint := tc[0]
		t.Run(endpoint, func(t *testing.T) {
			scheme := runtime.NewScheme()
			require.NoError(t, clientgoscheme.AddToScheme(scheme))
			cli := fake.NewClientBuilder().WithScheme(scheme).Build()
			hc := helm.NewMockClient()
			cfg := addon.AddonConfig{Client: cli, Config: map[string]string{"brokerURL": endpoint, "brokerToken": "token"}}
			require.NoError(t, installOperator(context.Background(), cfg, "edge", func(string) (helm.HelmClient, error) { return hc, nil }))
			require.Len(t, hc.InstallOrUpgradeCalls, 1)
			want := tc[1]
			require.Equal(t, want, hc.InstallOrUpgradeCalls[0].Values["broker"].(map[string]interface{})["server"])
			require.Equal(t, endpoint, cfg.Config["brokerURL"])
		})
	}
}

func TestOperatorRejectsInvalidBrokerURLBeforeSideEffects(t *testing.T) {
	for _, endpoint := range []string{"", "hub:6443", "http://hub:6443", "https://", "https://user:password@hub:6443", "https://hub:6443/path", "https://hub:6443?query=yes", "https://hub:6443?", "https://hub:6443#fragment", "https://hub:6443#", "https://hub:", "https://hub:70000"} {
		t.Run(endpoint, func(t *testing.T) {
			scheme := runtime.NewScheme()
			require.NoError(t, clientgoscheme.AddToScheme(scheme))
			cli := fake.NewClientBuilder().WithScheme(scheme).Build()
			hc := helm.NewMockClient()
			err := installOperator(context.Background(), addon.AddonConfig{Client: cli, Config: map[string]string{"brokerURL": endpoint, "brokerToken": "token"}}, "edge", func(string) (helm.HelmClient, error) { return hc, nil })
			require.ErrorContains(t, err, "brokerURL")
			require.Empty(t, hc.InstallOrUpgradeCalls)
			ns := &corev1.NamespaceList{}
			require.NoError(t, cli.List(context.Background(), ns))
			require.Empty(t, ns.Items)
		})
	}
}

func TestMemberCleanupWaitsForNativeCRFinalizers(t *testing.T) {
	for _, manager := range []bool{false, true} {
		t.Run(fmt.Sprint(manager), func(t *testing.T) {
			ctx := context.Background()
			scheme := runtime.NewScheme()
			require.NoError(t, clientgoscheme.AddToScheme(scheme))
			submarine := nativeMemberCR("Submariner", "submariner")
			discovery := nativeMemberCR("ServiceDiscovery", "service-discovery")
			submarine.SetFinalizers([]string{"controllers.submariner.io/cleanup"})
			discovery.SetFinalizers([]string{"controllers.submariner.io/cleanup"})
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "submariner-operator", UID: "member-ns", Annotations: map[string]string{addon.OwnershipKey: "submariner"}}}
			role := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: submarinerOperatorCRDRBACName, Labels: map[string]string{addon.OwnershipKey: "submariner"}}}
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns, role, submarine, discovery).Build()
			hc := helm.NewMockClient()
			var controller interface {
				Cleanup(context.Context, addon.AddonConfig) error
			}
			if manager {
				controller = &ManagerController{helmClient: hc}
			} else {
				controller = &AgentController{helmClient: hc}
			}
			cfg := addon.AddonConfig{Client: cli, APIReader: cli}
			require.ErrorContains(t, controller.Cleanup(ctx, cfg), "pending")
			require.Empty(t, hc.UninstallCalls)
			for _, obj := range []*unstructured.Unstructured{discovery, submarine} {
				require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(obj), obj))
				require.NotNil(t, obj.GetDeletionTimestamp())
				obj.SetFinalizers(nil)
				require.NoError(t, cli.Update(ctx, obj))
			}
			require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(ns), ns))
			require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(role), role))
			require.NoError(t, controller.Cleanup(ctx, cfg))
			require.Equal(t, []string{"submariner"}, hc.UninstallCalls)
		})
	}
}

func nativeMemberCR(kind, name string) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{}
	obj.SetAPIVersion("submariner.io/v1alpha1")
	obj.SetKind(kind)
	obj.SetName(name)
	obj.SetNamespace("submariner-operator")
	obj.SetUID(types.UID(name + "-uid"))
	return obj
}

func TestMemberCleanupAggregatesDeleteFailuresBeforeUninstall(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "submariner-operator", Annotations: map[string]string{addon.OwnershipKey: "submariner"}}}
	calls := []string{}
	cli := interceptor.NewClient(fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns, nativeMemberCR("Submariner", "submariner"), nativeMemberCR("ServiceDiscovery", "service-discovery")).Build(), interceptor.Funcs{Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
		if _, ok := obj.(*unstructured.Unstructured); ok {
			calls = append(calls, obj.GetName())
			return fmt.Errorf("denied %s", obj.GetName())
		}
		return c.Delete(ctx, obj, opts...)
	}})
	hc := helm.NewMockClient()
	err := (&AgentController{helmClient: hc}).Cleanup(ctx, addon.AddonConfig{Client: cli, APIReader: cli})
	require.ErrorContains(t, err, "denied service-discovery")
	require.ErrorContains(t, err, "denied submariner")
	require.Equal(t, []string{"service-discovery", "submariner"}, calls)
	require.Empty(t, hc.UninstallCalls)
}

func TestMemberCleanupForeignNamespacePreservesNativeCRs(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "submariner-operator", Annotations: map[string]string{addon.OwnershipKey: "foreign"}}}
	submarine := nativeMemberCR("Submariner", "submariner")
	discovery := nativeMemberCR("ServiceDiscovery", "service-discovery")
	cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns, submarine, discovery).Build()
	hc := helm.NewMockClient()
	require.NoError(t, (&AgentController{helmClient: hc}).Cleanup(ctx, addon.AddonConfig{Client: cli, APIReader: cli}))
	require.Empty(t, hc.UninstallCalls)
	for _, obj := range []client.Object{ns, submarine, discovery} {
		require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(obj), obj))
	}
}

func TestMemberCleanupAuthoritativeObservationBlocksUninstall(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "submariner-operator", Annotations: map[string]string{addon.OwnershipKey: "submariner"}}}
	cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns).Build()
	reader := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns, nativeMemberCR("Submariner", "submariner"), nativeMemberCR("ServiceDiscovery", "service-discovery")).Build()
	hc := helm.NewMockClient()
	require.ErrorContains(t, (&ManagerController{helmClient: hc}).Cleanup(ctx, addon.AddonConfig{Client: cli, APIReader: reader}), "pending")
	require.Empty(t, hc.UninstallCalls)
}

func TestMemberCleanupUIDRacePreservesReplacement(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "submariner-operator", Annotations: map[string]string{addon.OwnershipKey: "submariner"}}}
	discovery := nativeMemberCR("ServiceDiscovery", "service-discovery")
	submarine := nativeMemberCR("Submariner", "submariner")
	deletes := []string{}
	cli := interceptor.NewClient(fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns, discovery, submarine).Build(), interceptor.Funcs{Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
		deletes = append(deletes, obj.GetName())
		options := &client.DeleteOptions{}
		for _, opt := range opts {
			opt.ApplyToDelete(options)
		}
		require.NotNil(t, options.Preconditions)
		require.Equal(t, obj.GetUID(), *options.Preconditions.UID)
		if obj.GetName() == "service-discovery" {
			require.NoError(t, c.Delete(ctx, obj))
			replacement := discovery.DeepCopy()
			replacement.SetResourceVersion("")
			replacement.SetUID("replacement")
			require.NoError(t, c.Create(ctx, replacement))
			return apierrors.NewConflict(schema.GroupResource{Group: "submariner.io", Resource: "servicediscoveries"}, obj.GetName(), fmt.Errorf("UID changed"))
		}
		return c.Delete(ctx, obj, opts...)
	}})
	hc := helm.NewMockClient()
	require.ErrorContains(t, (&AgentController{helmClient: hc}).Cleanup(ctx, addon.AddonConfig{Client: cli, APIReader: cli}), "UID changed")
	require.Empty(t, hc.UninstallCalls)
	require.Equal(t, []string{"service-discovery", "submariner"}, deletes)
	require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(discovery), discovery))
	require.Equal(t, types.UID("replacement"), discovery.GetUID())
}

func TestMemberCleanupMissingCRDAndObservationFailures(t *testing.T) {
	for _, mode := range []string{"no-match", "delete-no-match", "observation-error"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			scheme := runtime.NewScheme()
			require.NoError(t, clientgoscheme.AddToScheme(scheme))
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "submariner-operator", Annotations: map[string]string{addon.OwnershipKey: "submariner"}}}
			builder := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns)
			if mode == "observation-error" {
				builder = builder.WithObjects(nativeMemberCR("Submariner", "submariner"), nativeMemberCR("ServiceDiscovery", "service-discovery"))
			}
			cli := builder.Build()
			gets := map[string]int{}
			noMatch := func(obj client.Object) error {
				return &meta.NoKindMatchError{GroupKind: obj.GetObjectKind().GroupVersionKind().GroupKind(), SearchedVersions: []string{"v1alpha1"}}
			}
			wrapped := interceptor.NewClient(cli, interceptor.Funcs{
				Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					if u, ok := obj.(*unstructured.Unstructured); ok {
						gets[key.Name]++
						if mode == "no-match" {
							return noMatch(u)
						}
						if mode == "delete-no-match" {
							if gets[key.Name] == 1 {
								u.Object = nativeMemberCR(u.GetKind(), key.Name).Object
								return nil
							}
							return noMatch(u)
						}
						if gets[key.Name] > 1 {
							return fmt.Errorf("observation unavailable %s", key.Name)
						}
					}
					return c.Get(ctx, key, obj, opts...)
				}, Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
					if _, ok := obj.(*unstructured.Unstructured); ok && mode == "delete-no-match" {
						return noMatch(obj)
					}
					return c.Delete(ctx, obj, opts...)
				},
			})
			hc := helm.NewMockClient()
			err := (&AgentController{helmClient: hc}).Cleanup(ctx, addon.AddonConfig{Client: wrapped, APIReader: wrapped})
			if mode == "observation-error" {
				require.ErrorContains(t, err, "observation unavailable submariner")
				require.ErrorContains(t, err, "observation unavailable service-discovery")
				require.Empty(t, hc.UninstallCalls)
			} else {
				require.NoError(t, err)
				require.Equal(t, []string{"submariner"}, hc.UninstallCalls)
			}
		})
	}
}

func TestMemberCleanupNamespaceReplacementPreservesForeignCR(t *testing.T) {
	for _, scenario := range []struct {
		afterFirst bool
		owner      string
	}{{false, "foreign"}, {false, "submariner"}, {true, "foreign"}, {true, "submariner"}} {
		t.Run(fmt.Sprint(scenario), func(t *testing.T) {
			afterFirst := scenario.afterFirst
			ctx := context.Background()
			scheme := runtime.NewScheme()
			require.NoError(t, clientgoscheme.AddToScheme(scheme))
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "submariner-operator", UID: "original-ns", Annotations: map[string]string{addon.OwnershipKey: "submariner"}}}
			submarine := nativeMemberCR("Submariner", "submariner")
			discovery := nativeMemberCR("ServiceDiscovery", "service-discovery")
			replaced := false
			deleted := []string{}
			cli := interceptor.NewClient(fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns, submarine, discovery).Build(), interceptor.Funcs{
				Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					if u, ok := obj.(*unstructured.Unstructured); ok && !replaced && ((!afterFirst && u.GetKind() == "ServiceDiscovery") || (afterFirst && u.GetKind() == "Submariner")) {
						require.NoError(t, c.Delete(ctx, ns))
						replacement := ns.DeepCopy()
						replacement.ResourceVersion = ""
						replacement.UID = "replacement-ns"
						replacement.Annotations[addon.OwnershipKey] = scenario.owner
						require.NoError(t, c.Create(ctx, replacement))
						require.NoError(t, c.Delete(ctx, u))
						foreignCR := nativeMemberCR(u.GetKind(), key.Name)
						foreignCR.SetUID(types.UID("foreign-" + key.Name))
						require.NoError(t, c.Create(ctx, foreignCR))
						replaced = true
					}
					return c.Get(ctx, key, obj, opts...)
				}, Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
					if _, ok := obj.(*unstructured.Unstructured); ok {
						deleted = append(deleted, obj.GetName())
					}
					return c.Delete(ctx, obj, opts...)
				},
			})
			hc := helm.NewMockClient()
			err := (&AgentController{helmClient: hc}).Cleanup(ctx, addon.AddonConfig{Client: cli, APIReader: cli})
			require.ErrorContains(t, err, "namespace")
			require.Empty(t, hc.UninstallCalls)
			if afterFirst {
				require.Equal(t, []string{"service-discovery"}, deleted)
			} else {
				require.Empty(t, deleted)
			}
			require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(submarine), submarine))
		})
	}
}

func TestMemberCleanupNamespaceRevalidationFailureBlocksDeletion(t *testing.T) {
	for _, missing := range []bool{true, false} {
		t.Run(fmt.Sprint(missing), func(t *testing.T) {
			ctx := context.Background()
			scheme := runtime.NewScheme()
			require.NoError(t, clientgoscheme.AddToScheme(scheme))
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "submariner-operator", UID: "owned-ns", Annotations: map[string]string{addon.OwnershipKey: "submariner"}}}
			reads := 0
			cli := interceptor.NewClient(fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns, nativeMemberCR("Submariner", "submariner"), nativeMemberCR("ServiceDiscovery", "service-discovery")).Build(), interceptor.Funcs{
				Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					if _, ok := obj.(*corev1.Namespace); ok {
						reads++
						if reads > 1 {
							if missing {
								return apierrors.NewNotFound(schema.GroupResource{Resource: "namespaces"}, key.Name)
							}
							return fmt.Errorf("namespace reader unavailable")
						}
					}
					return c.Get(ctx, key, obj, opts...)
				},
				Delete: func(context.Context, client.WithWatch, client.Object, ...client.DeleteOption) error {
					t.Fatal("failed namespace proof must block every deletion")
					return nil
				},
			})
			hc := helm.NewMockClient()
			err := (&ManagerController{helmClient: hc}).Cleanup(ctx, addon.AddonConfig{Client: cli, APIReader: cli})
			require.ErrorContains(t, err, "revalidate MCS member namespace")
			require.Empty(t, hc.UninstallCalls)
		})
	}
}
