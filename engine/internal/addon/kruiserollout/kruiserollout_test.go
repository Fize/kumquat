package kruiserollout

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/fize/kumquat/engine/internal/addon"
	storage "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	"github.com/fize/kumquat/engine/pkg/helm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/release"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// mockHelmClient implements helm.HelmClient for testing
type mockHelmClient struct {
	installOrUpgradeCalled bool
	lastReleaseName        string
	lastChartURL           string
	lastValues             map[string]interface{}
	installOrUpgradeError  error
	uninstallCalls         []string
	uninstallError         error
}

func (m *mockHelmClient) InstallOrUpgrade(releaseName, chartURL string, values map[string]interface{}) (*release.Release, error) {
	m.installOrUpgradeCalled = true
	m.lastReleaseName = releaseName
	m.lastChartURL = chartURL
	m.lastValues = values
	return &release.Release{Name: releaseName}, m.installOrUpgradeError
}

func (m *mockHelmClient) Uninstall(releaseName string) error {
	m.uninstallCalls = append(m.uninstallCalls, releaseName)
	return m.uninstallError
}

func TestControllersCleanupOwnedReleaseAndResetOnlyAfterSuccess(t *testing.T) {
	manager := &ManagerController{lastConfig: map[string]string{"key": "value"}}
	agent := &AgentController{lastConfig: map[string]string{"key": "value"}}
	for _, tc := range []struct {
		name       string
		controller interface{}
		setHelm    func(helm.HelmClient)
		last       func() map[string]string
	}{
		{"manager", manager, manager.SetHelmClient, func() map[string]string { return manager.lastConfig }},
		{"agent", agent, agent.SetHelmClient, func() map[string]string { return agent.lastConfig }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cleanup, ok := tc.controller.(interface {
				Cleanup(context.Context, addon.AddonConfig) error
			})
			require.True(t, ok, "provider must implement real Cleanup")
			scheme := runtime.NewScheme()
			require.NoError(t, corev1.AddToScheme(scheme))
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: DefaultNamespace, Annotations: map[string]string{addon.OwnershipKey: DefaultReleaseName}}}).Build()
			hc := &mockHelmClient{uninstallError: fmt.Errorf("uninstall denied")}
			tc.setHelm(hc)
			cfg := addon.AddonConfig{Client: cli}
			require.ErrorContains(t, cleanup.Cleanup(context.Background(), cfg), "uninstall denied")
			require.NotNil(t, tc.last())
			require.NoError(t, cli.Get(context.Background(), client.ObjectKey{Name: DefaultNamespace}, &corev1.Namespace{}))
			hc.uninstallError = nil
			require.NoError(t, cleanup.Cleanup(context.Background(), cfg))
			require.Nil(t, tc.last())
			require.True(t, apierrors.IsNotFound(cli.Get(context.Background(), client.ObjectKey{Name: DefaultNamespace}, &corev1.Namespace{})))
			require.Equal(t, []string{"kruise-rollout", "kruise-rollout"}, hc.uninstallCalls)
		})
	}
}

func TestControllersReenableAfterInterruptedCleanup(t *testing.T) {
	manager := &ManagerController{lastConfig: map[string]string{"key": "value"}}
	agent := &AgentController{lastConfig: map[string]string{"key": "value"}}
	for _, tc := range []struct {
		name       string
		controller interface {
			Cleanup(context.Context, addon.AddonConfig) error
			Reconcile(context.Context, addon.AddonConfig) error
		}
		setHelm func(helm.HelmClient)
	}{
		{"manager", manager, manager.SetHelmClient}, {"agent", agent, agent.SetHelmClient},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			scheme := runtime.NewScheme()
			require.NoError(t, corev1.AddToScheme(scheme))
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: DefaultNamespace, Annotations: map[string]string{addon.OwnershipKey: DefaultReleaseName}, Finalizers: []string{"test/hold"}}}
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns).Build()
			hc := &mockHelmClient{}
			tc.setHelm(hc)
			cfg := addon.AddonConfig{Client: cli}
			require.ErrorContains(t, tc.controller.Cleanup(ctx, cfg), "namespace cleanup pending")
			hc.installOrUpgradeError = fmt.Errorf("install blocked")
			require.ErrorContains(t, tc.controller.Reconcile(ctx, cfg), "install blocked")
			require.True(t, hc.installOrUpgradeCalled)
			flag := reflect.ValueOf(tc.controller).Elem().FieldByName("cleanupInProgress")
			require.True(t, flag.IsValid())
			require.True(t, flag.Bool())
			require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(ns), ns))
			ns.Finalizers = nil
			require.NoError(t, cli.Update(ctx, ns))
			hc.installOrUpgradeError = nil
			hc.installOrUpgradeCalled = false
			require.NoError(t, tc.controller.Reconcile(ctx, cfg))
			require.True(t, hc.installOrUpgradeCalled)
			require.False(t, reflect.ValueOf(tc.controller).Elem().FieldByName("cleanupInProgress").Bool())
		})
	}
}

func TestControllersRejectUnownedNamespaceBeforeInstall(t *testing.T) {
	for _, agent := range []bool{false, true} {
		t.Run(fmt.Sprint(agent), func(t *testing.T) {
			scheme := runtime.NewScheme()
			require.NoError(t, corev1.AddToScheme(scheme))
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: DefaultNamespace, Annotations: map[string]string{"foreign": "kept"}}}
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns).Build()
			hc := &mockHelmClient{}
			cfg := addon.AddonConfig{Client: cli, APIReader: cli}
			var err error
			if agent {
				c := &AgentController{}
				c.SetHelmClient(hc)
				err = c.Reconcile(context.Background(), cfg)
			} else {
				c := &ManagerController{}
				c.SetHelmClient(hc)
				err = c.Reconcile(context.Background(), cfg)
			}
			require.ErrorContains(t, err, "not owned")
			require.False(t, hc.installOrUpgradeCalled)
			got := &corev1.Namespace{}
			require.NoError(t, cli.Get(context.Background(), client.ObjectKeyFromObject(ns), got))
			require.Equal(t, ns.Annotations, got.Annotations)
		})
	}
}

// Ensure mock implements interface
var _ helm.HelmClient = (*mockHelmClient)(nil)

func TestKruiseRolloutAddon_Name(t *testing.T) {
	a := &KruiseRolloutAddon{}
	assert.Equal(t, "kruise-rollout", a.Name())
}

func TestKruiseRolloutAddon_ManagerController(t *testing.T) {
	a := &KruiseRolloutAddon{}
	// Test that ManagerController returns a valid controller without needing a real manager
	controller, err := a.ManagerController(nil)
	require.NoError(t, err)
	assert.NotNil(t, controller)
}

func TestKruiseRolloutAddon_AgentController(t *testing.T) {
	a := &KruiseRolloutAddon{}
	// Test that AgentController returns a valid controller without needing a real manager
	controller, err := a.AgentController(nil)
	require.NoError(t, err)
	assert.NotNil(t, controller)
}

func TestKruiseRolloutAddon_Manifests(t *testing.T) {
	a := &KruiseRolloutAddon{}
	manifests := a.Manifests()
	assert.Empty(t, manifests)
}

func TestManagerController_Reconcile(t *testing.T) {
	mockClient := &mockHelmClient{}
	controller := &ManagerController{}
	controller.SetHelmClient(mockClient)

	config := addon.AddonConfig{
		Client:      testAddonClient(t),
		ClusterName: "test-cluster",
		Config:      map[string]string{},
	}

	err := controller.Reconcile(context.Background(), config)
	assert.NoError(t, err)
	assert.True(t, mockClient.installOrUpgradeCalled)
}

func TestAgentController_Reconcile(t *testing.T) {
	mockClient := &mockHelmClient{}
	controller := &AgentController{}
	controller.SetHelmClient(mockClient)

	config := addon.AddonConfig{
		Client:      testAddonClient(t),
		ClusterName: "test-cluster",
		Config: map[string]string{
			ConfigChartRepoURL: "https://github.com/openkruise/charts/releases/download",
			ConfigChartName:    "kruise-rollout",
			ConfigChartVersion: "0.6.2",
		},
	}

	err := controller.Reconcile(context.Background(), config)
	assert.NoError(t, err)
	assert.True(t, mockClient.installOrUpgradeCalled)
	assert.Equal(t, "kruise-rollout", mockClient.lastReleaseName)
}

func TestAgentController_Reconcile_Defaults(t *testing.T) {
	mockClient := &mockHelmClient{}
	controller := &AgentController{}
	controller.SetHelmClient(mockClient)

	config := addon.AddonConfig{
		Client:      testAddonClient(t),
		ClusterName: "test-cluster",
		Config:      map[string]string{},
	}

	err := controller.Reconcile(context.Background(), config)
	assert.NoError(t, err)
	assert.True(t, mockClient.installOrUpgradeCalled)
}

func TestResolveChartURL(t *testing.T) {
	tests := []struct {
		name        string
		cfg         ChartConfig
		wantURL     string
		wantErr     bool
		errContains string
	}{
		{
			name: "full URL provided",
			cfg: ChartConfig{
				URL: "https://example.com/chart.tgz",
			},
			wantURL: "https://example.com/chart.tgz",
		},
		{
			name: "construct from repo",
			cfg: ChartConfig{
				RepoURL:      "https://charts.example.com",
				ChartName:    "my-chart",
				ChartVersion: "1.0.0",
			},
			wantURL: "https://charts.example.com/my-chart-1.0.0/my-chart-1.0.0.tgz",
		},
		{
			name: "repo URL with trailing slash",
			cfg: ChartConfig{
				RepoURL:      "https://charts.example.com/",
				ChartName:    "my-chart",
				ChartVersion: "1.0.0",
			},
			wantURL: "https://charts.example.com/my-chart-1.0.0/my-chart-1.0.0.tgz",
		},
		{
			name: "empty version uses default",
			cfg: ChartConfig{
				RepoURL:      "https://charts.example.com",
				ChartName:    "my-chart",
				ChartVersion: "",
			},
			wantURL: "https://charts.example.com/my-chart-0.6.2/my-chart-0.6.2.tgz",
		},
		{
			name: "invalid URL scheme",
			cfg: ChartConfig{
				URL: "ftp://example.com/chart.tgz",
			},
			wantErr:     true,
			errContains: "must be a valid HTTP/HTTPS URL",
		},
		{
			name: "missing chart name",
			cfg: ChartConfig{
				RepoURL:      "https://charts.example.com",
				ChartName:    "",
				ChartVersion: "1.0.0",
			},
			wantErr:     true,
			errContains: "chart name must be set",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := resolveChartURL(tt.cfg)
			if tt.wantErr {
				assert.Error(t, err)
				if tt.errContains != "" {
					assert.Contains(t, err.Error(), tt.errContains)
				}
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tt.wantURL, got)
		})
	}
}

func TestAgentController_ConfigChanged(t *testing.T) {
	controller := &AgentController{}

	// First call should return true (initialization)
	cfg1 := map[string]string{
		ConfigChartURL:     "https://example.com/chart1.tgz",
		ConfigChartVersion: "1.0.0",
	}
	assert.True(t, controller.hasConfigChanged(cfg1))

	// Same config should return false
	assert.False(t, controller.hasConfigChanged(cfg1))

	// Different config should return true
	cfg2 := map[string]string{
		ConfigChartURL:     "https://example.com/chart2.tgz",
		ConfigChartVersion: "2.0.0",
	}
	assert.True(t, controller.hasConfigChanged(cfg2))
}

func TestAgentController_updateLastConfig(t *testing.T) {
	controller := &AgentController{}

	cfg := map[string]string{
		ConfigChartURL:        "https://example.com/chart.tgz",
		ConfigChartRepoURL:    "https://charts.example.com",
		ConfigChartName:       "kruise-rollout",
		ConfigChartVersion:    "1.0.0",
		ConfigValuesConfigMap: "my-configmap",
		ConfigValuesSecret:    "my-secret",
		ConfigValuesNamespace: "default",
	}

	controller.updateLastConfig(cfg)

	// Verify the config was stored
	assert.NotNil(t, controller.lastConfig)
	assert.Equal(t, "https://example.com/chart.tgz", controller.lastConfig[ConfigChartURL])
	assert.Equal(t, "1.0.0", controller.lastConfig[ConfigChartVersion])
}

func TestFirstNonEmpty(t *testing.T) {
	tests := []struct {
		name   string
		values []string
		want   string
	}{
		{
			name:   "first non-empty",
			values: []string{"", "a", "b"},
			want:   "a",
		},
		{
			name:   "all empty",
			values: []string{"", "", ""},
			want:   "",
		},
		{
			name:   "first value",
			values: []string{"first", "second"},
			want:   "first",
		},
		{
			name:   "no values",
			values: []string{},
			want:   "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := firstNonEmpty(tt.values...)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestMergeValues(t *testing.T) {
	tests := []struct {
		name string
		dst  map[string]interface{}
		src  map[string]interface{}
		want map[string]interface{}
	}{
		{
			name: "simple merge",
			dst:  map[string]interface{}{"a": "1"},
			src:  map[string]interface{}{"b": "2"},
			want: map[string]interface{}{"a": "1", "b": "2"},
		},
		{
			name: "nested merge",
			dst:  map[string]interface{}{"outer": map[string]interface{}{"a": "1"}},
			src:  map[string]interface{}{"outer": map[string]interface{}{"b": "2"}},
			want: map[string]interface{}{"outer": map[string]interface{}{"a": "1", "b": "2"}},
		},
		{
			name: "src overrides dst",
			dst:  map[string]interface{}{"a": "1"},
			src:  map[string]interface{}{"a": "2"},
			want: map[string]interface{}{"a": "2"},
		},
		{
			name: "nil dst",
			dst:  nil,
			src:  map[string]interface{}{"a": "1"},
			want: map[string]interface{}{"a": "1"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := mergeValues(tt.dst, tt.src)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestManagerDoesNotInstallProviderForEdgeOnly(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, storage.AddToScheme(scheme))
	cluster := &storage.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "edge"}, Spec: storage.ManagedClusterSpec{ConnectionMode: storage.ClusterConnectionModeEdge}}
	reader := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cluster).Build()
	hc := &mockHelmClient{}
	c := &ManagerController{}
	c.SetHelmClient(hc)
	require.NoError(t, c.Reconcile(context.Background(), addon.AddonConfig{ClusterName: "edge", Client: reader, APIReader: reader}))
	require.False(t, hc.installOrUpgradeCalled, "Edge execution provider must not be installed on the management-only Hub")
}

func testAddonClient(t *testing.T) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, storage.AddToScheme(scheme))
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(&storage.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "test-cluster"}, Spec: storage.ManagedClusterSpec{ConnectionMode: storage.ClusterConnectionModeHub}}).Build()
}

func TestManagerHubToEdgeTransitionPreservesSharedOwnerAndRetries(t *testing.T) {
	for _, shared := range []bool{false, true} {
		t.Run(fmt.Sprint(shared), func(t *testing.T) {
			scheme := runtime.NewScheme()
			require.NoError(t, corev1.AddToScheme(scheme))
			require.NoError(t, storage.AddToScheme(scheme))
			edge := &storage.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "changed"}, Spec: storage.ManagedClusterSpec{ConnectionMode: storage.ClusterConnectionModeEdge}}
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: DefaultNamespace, Annotations: map[string]string{addon.OwnershipKey: DefaultReleaseName}, Finalizers: []string{"test/hold"}}}
			objects := []client.Object{edge, ns}
			if shared {
				hub := &storage.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "other-hub"}, Spec: storage.ManagedClusterSpec{ConnectionMode: storage.ClusterConnectionModeHub, Addons: []storage.ClusterAddon{{Name: AddonName, Enabled: true}}}}
				objects = append(objects, hub)
			}
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
			hc := &mockHelmClient{}
			cfg := addon.AddonConfig{Client: cli, APIReader: cli, ClusterName: edge.Name}
			manager := &ManagerController{}
			manager.SetHelmClient(hc)
			err := manager.Reconcile(context.Background(), cfg)
			if shared {
				require.NoError(t, err)
				require.Empty(t, hc.uninstallCalls)
				return
			}
			require.ErrorContains(t, err, "pending")
			require.Equal(t, []string{DefaultReleaseName}, hc.uninstallCalls)
			require.NoError(t, cli.Get(context.Background(), client.ObjectKeyFromObject(ns), ns))
			ns.Finalizers = nil
			require.NoError(t, cli.Update(context.Background(), ns))
			fresh := &ManagerController{}
			fresh.SetHelmClient(hc)
			require.NoError(t, fresh.Reconcile(context.Background(), cfg))
			require.False(t, hc.installOrUpgradeCalled)
			require.True(t, apierrors.IsNotFound(cli.Get(context.Background(), client.ObjectKeyFromObject(ns), &corev1.Namespace{})))
		})
	}
}
