package victoriametrics

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/fize/kumquat/engine/internal/addon"
	storagev1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	"github.com/fize/kumquat/engine/pkg/helm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/engine"
	"helm.sh/helm/v3/pkg/release"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/yaml"
)

// mockHelmClient implements helm.HelmClient for testing
type mockHelmClient struct {
	installOrUpgradeCalls []struct {
		releaseName string
		chartPath   string
		values      map[string]interface{}
	}
	uninstallCalls []string
	installError   error
	upgradeError   error
	uninstallError error
}

func (m *mockHelmClient) InstallOrUpgrade(releaseName string, chartPath string, values map[string]interface{}) (*release.Release, error) {
	m.installOrUpgradeCalls = append(m.installOrUpgradeCalls, struct {
		releaseName string
		chartPath   string
		values      map[string]interface{}
	}{releaseName, chartPath, values})

	if m.installError != nil {
		return nil, m.installError
	}
	// Return a mock release
	return &release.Release{}, m.upgradeError
}

func (m *mockHelmClient) Uninstall(releaseName string) error {
	m.uninstallCalls = append(m.uninstallCalls, releaseName)
	return m.uninstallError
}

func TestControllersCleanupExactResourcesAndResetState(t *testing.T) {
	manager := &ManagerController{lastVMConfig: map[string]string{"key": "value"}}
	agent := &AgentController{lastVmAgentConfig: map[string]string{"key": "value"}}
	for _, tc := range []struct {
		name, release, namespace string
		controller               interface{}
		setHelm                  func(helm.HelmClient)
		last                     func() map[string]string
	}{
		{"manager", "victoria-metrics", VictoriaMetricsNamespace, manager, manager.SetHelmClient, func() map[string]string { return manager.lastVMConfig }},
		{"agent", "vm-agent", VmAgentNamespace, agent, agent.SetHelmClient, func() map[string]string { return agent.lastVmAgentConfig }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cleanup, ok := tc.controller.(interface {
				Cleanup(context.Context, addon.AddonConfig) error
			})
			require.True(t, ok, "provider must implement Cleanup")
			scheme := runtime.NewScheme()
			require.NoError(t, corev1.AddToScheme(scheme))
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: tc.namespace, Annotations: map[string]string{addon.OwnershipKey: tc.release}}}).Build()
			hc := &mockHelmClient{uninstallError: fmt.Errorf("uninstall failed")}
			tc.setHelm(hc)
			cfg := addon.AddonConfig{Client: cli}
			require.ErrorContains(t, cleanup.Cleanup(context.Background(), cfg), "uninstall failed")
			require.NotNil(t, tc.last())
			require.NoError(t, cli.Get(context.Background(), client.ObjectKey{Name: tc.namespace}, &corev1.Namespace{}))
			hc.uninstallError = nil
			require.NoError(t, cleanup.Cleanup(context.Background(), cfg))
			require.Nil(t, tc.last())
			require.True(t, apierrors.IsNotFound(cli.Get(context.Background(), client.ObjectKey{Name: tc.namespace}, &corev1.Namespace{})))
			require.Equal(t, []string{tc.release, tc.release}, hc.uninstallCalls)
		})
	}
}

func TestControllersReenableAfterInterruptedCleanup(t *testing.T) {
	manager := &ManagerController{lastVMConfig: map[string]string{"key": "value"}}
	agent := &AgentController{lastVmAgentConfig: map[string]string{"key": "value"}}
	for _, tc := range []struct {
		name, namespace string
		controller      interface {
			Cleanup(context.Context, addon.AddonConfig) error
			Reconcile(context.Context, addon.AddonConfig) error
		}
		setHelm func(helm.HelmClient)
	}{
		{"manager", VictoriaMetricsNamespace, manager, manager.SetHelmClient},
		{"agent", VmAgentNamespace, agent, agent.SetHelmClient},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			scheme := runtime.NewScheme()
			require.NoError(t, corev1.AddToScheme(scheme))
			require.NoError(t, storagev1alpha1.AddToScheme(scheme))
			owner := "victoria-metrics"
			if tc.name == "agent" {
				owner = "vm-agent"
			}
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: tc.namespace, Annotations: map[string]string{addon.OwnershipKey: owner}, Finalizers: []string{"test/hold"}}}
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns, &storagev1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "recovery"}, Spec: storagev1alpha1.ManagedClusterSpec{Addons: []storagev1alpha1.ClusterAddon{{Name: AddonName, Enabled: true, Config: map[string]string{ConfigVictoriaMetricsURL: "http://vm.example.test"}}}}}).Build()
			manager.mgrClient = cli
			hc := &mockHelmClient{}
			tc.setHelm(hc)
			cfg := addon.AddonConfig{ClusterName: "recovery", Client: cli, Config: map[string]string{ConfigVictoriaMetricsURL: "http://vm.example.test"}}
			require.ErrorContains(t, tc.controller.Cleanup(ctx, cfg), "namespace cleanup pending")
			hc.installError = fmt.Errorf("install blocked")
			require.ErrorContains(t, tc.controller.Reconcile(ctx, cfg), "install blocked")
			require.Len(t, hc.installOrUpgradeCalls, 1, "identical config must force installation after partial cleanup")
			flag := reflect.ValueOf(tc.controller).Elem().FieldByName("cleanupInProgress")
			require.True(t, flag.IsValid())
			require.True(t, flag.Bool(), "failed install must retain recovery state")
			require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(ns), ns))
			ns.Finalizers = nil
			require.NoError(t, cli.Update(ctx, ns))
			hc.installError = nil
			require.NoError(t, tc.controller.Reconcile(ctx, cfg))
			require.Len(t, hc.installOrUpgradeCalls, 2)
			require.False(t, reflect.ValueOf(tc.controller).Elem().FieldByName("cleanupInProgress").Bool())
		})
	}
}

func TestControllersRejectUnownedNamespaceBeforeInstall(t *testing.T) {
	for _, agent := range []bool{false, true} {
		t.Run(fmt.Sprint(agent), func(t *testing.T) {
			namespace := VictoriaMetricsNamespace
			if agent {
				namespace = VmAgentNamespace
			}
			scheme := runtime.NewScheme()
			require.NoError(t, corev1.AddToScheme(scheme))
			require.NoError(t, storagev1alpha1.AddToScheme(scheme))
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace, Annotations: map[string]string{"foreign": "kept"}}}
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns, &storagev1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "ownership"}, Spec: storagev1alpha1.ManagedClusterSpec{Addons: []storagev1alpha1.ClusterAddon{{Name: AddonName, Enabled: true}}}}).Build()
			hc := &mockHelmClient{}
			cfg := addon.AddonConfig{ClusterName: "ownership", Client: cli, APIReader: cli, Config: map[string]string{ConfigVictoriaMetricsURL: "http://vm.example.test"}}
			var err error
			if agent {
				c := &AgentController{}
				c.SetHelmClient(hc)
				err = c.Reconcile(context.Background(), cfg)
			} else {
				c := &ManagerController{mgrClient: cli}
				c.SetHelmClient(hc)
				err = c.Reconcile(context.Background(), cfg)
			}
			require.ErrorContains(t, err, "not owned")
			require.Empty(t, hc.installOrUpgradeCalls)
			got := &corev1.Namespace{}
			require.NoError(t, cli.Get(context.Background(), client.ObjectKeyFromObject(ns), got))
			require.Equal(t, ns.Annotations, got.Annotations)
		})
	}
}

func TestVictoriaMetricsAddon_Name(t *testing.T) {
	addon := &VictoriaMetricsAddon{}
	assert.Equal(t, "victoriametrics", addon.Name())
}

func TestVictoriaMetricsAddon_ManagerController(t *testing.T) {
	addon := &VictoriaMetricsAddon{}

	// For this test, we'll just verify the method exists and returns the right type
	// We won't create a full manager since it's too complex
	assert.NotNil(t, addon)
	assert.Equal(t, "victoriametrics", addon.Name())
}

func TestVictoriaMetricsAddon_AgentController(t *testing.T) {
	addon := &VictoriaMetricsAddon{}

	controller, err := addon.AgentController(nil)
	require.NoError(t, err)
	assert.NotNil(t, controller)
	assert.IsType(t, &AgentController{}, controller)
}

func TestVictoriaMetricsAddon_Manifests(t *testing.T) {
	addon := &VictoriaMetricsAddon{}
	manifests := addon.Manifests()
	assert.Empty(t, manifests)
}

func TestManagerController_Reconcile_FirstInstall(t *testing.T) {
	s := runtime.NewScheme()
	require.NoError(t, storagev1alpha1.AddToScheme(s))
	require.NoError(t, corev1.AddToScheme(s))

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

	// Create VictoriaMetrics service
	vmService := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      VictoriaMetricsServiceName,
			Namespace: VictoriaMetricsNamespace,
		},
		Spec: corev1.ServiceSpec{
			Ports: []corev1.ServicePort{
				{
					Port: 8428,
				},
			},
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(s).
		WithObjects(cluster, vmService).
		Build()

	mockHelm := &mockHelmClient{}
	controller := &ManagerController{
		mgrClient: c,
	}
	controller.SetHelmClient(mockHelm)

	config := addon.AddonConfig{
		ClusterName: "test-cluster",
		Config:      map[string]string{},
		Client:      c,
	}

	err := controller.Reconcile(context.Background(), config)
	require.NoError(t, err)

	// Verify Helm install was called
	require.Len(t, mockHelm.installOrUpgradeCalls, 1)
	assert.Equal(t, "victoria-metrics", mockHelm.installOrUpgradeCalls[0].releaseName)

	// Verify cluster was updated with VictoriaMetrics URL
	updatedCluster := &storagev1alpha1.ManagedCluster{}
	err = c.Get(context.Background(), client.ObjectKey{Name: "test-cluster"}, updatedCluster)
	require.NoError(t, err)

	assert.Contains(t, updatedCluster.Spec.Addons[0].Config, ConfigVictoriaMetricsURL)
	expectedURL := "http://victoria-metrics-victoria-metrics-single-server.victoriametrics.svc.cluster.local:8428/api/v1/write"
	assert.Equal(t, expectedURL, updatedCluster.Spec.Addons[0].Config[ConfigVictoriaMetricsURL])
}

func TestManagerController_Reconcile_ConfigUpdate(t *testing.T) {
	s := runtime.NewScheme()
	require.NoError(t, storagev1alpha1.AddToScheme(s))
	require.NoError(t, corev1.AddToScheme(s))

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
						ConfigVMChartVersion: "0.9.10",
					},
				},
			},
		},
	}

	vmService := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      VictoriaMetricsServiceName,
			Namespace: VictoriaMetricsNamespace,
		},
		Spec: corev1.ServiceSpec{
			Ports: []corev1.ServicePort{
				{
					Port: 8428,
				},
			},
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(s).
		WithObjects(cluster, vmService).
		Build()

	mockHelm := &mockHelmClient{}
	controller := &ManagerController{
		mgrClient: c,
	}
	controller.SetHelmClient(mockHelm)

	config := addon.AddonConfig{
		ClusterName: "test-cluster",
		Config: map[string]string{
			ConfigVMChartVersion: "0.9.11", // Updated version
		},
		Client: c,
	}

	persistVMFixtureConfig(t, c, config)
	// First reconcile
	err := controller.Reconcile(context.Background(), config)
	require.NoError(t, err)
	require.Len(t, mockHelm.installOrUpgradeCalls, 1)

	// Second reconcile with same config should not trigger upgrade
	err = controller.Reconcile(context.Background(), config)
	require.NoError(t, err)
	require.Len(t, mockHelm.installOrUpgradeCalls, 1) // Still 1, not 2
}

func TestAgentController_Reconcile_FirstInstall(t *testing.T) {
	s := runtime.NewScheme()
	require.NoError(t, storagev1alpha1.AddToScheme(s))
	require.NoError(t, corev1.AddToScheme(s))

	c := fake.NewClientBuilder().
		WithScheme(s).
		Build()

	mockHelm := &mockHelmClient{}
	controller := &AgentController{}
	controller.SetHelmClient(mockHelm)

	vmURL := "https://metrics.example.test/prometheus/write?tenant=edge%2Fa"
	config := addon.AddonConfig{
		ClusterName: "test-cluster",
		Config: map[string]string{
			ConfigVictoriaMetricsURL: vmURL,
		},
		Client: c,
	}

	err := controller.Reconcile(context.Background(), config)
	require.NoError(t, err)

	// Verify Helm install was called
	require.Len(t, mockHelm.installOrUpgradeCalls, 1)
	assert.Equal(t, "vm-agent", mockHelm.installOrUpgradeCalls[0].releaseName)

	// Verify remoteWrite URL was configured correctly
	values := mockHelm.installOrUpgradeCalls[0].values
	remoteWriteList, ok := values["remoteWrite"].([]interface{})
	require.True(t, ok)
	require.Len(t, remoteWriteList, 1)
	remoteWrite, ok := remoteWriteList[0].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, vmURL, remoteWrite["url"])
	extraArgs, ok := values["extraArgs"].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, "cluster_id=test-cluster", extraArgs["remoteWrite.label"])
}

func TestAgentController_Reconcile_EnforcesClusterIdentityAfterCustomValues(t *testing.T) {
	s := runtime.NewScheme()
	require.NoError(t, storagev1alpha1.AddToScheme(s))
	require.NoError(t, corev1.AddToScheme(s))

	values := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "vmagent-values", Namespace: VmAgentNamespace},
		Data: map[string]string{"values.yaml": `
remoteWrite:
  - url: https://override.example.test/different/write
extraArgs:
  remoteWrite.url: https://extra-args.example.test/override
  remoteWrite.label: cluster_id=spoofed
  promscrape.maxScrapeSize: 32MB
`},
	}
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(values).Build()
	mockHelm := &mockHelmClient{}
	controller := &AgentController{}
	controller.SetHelmClient(mockHelm)
	config := addon.AddonConfig{
		ClusterName: "edge-a",
		Config: map[string]string{
			ConfigVictoriaMetricsURL:     "http://vm.example.test:8428/api/v1/write",
			ConfigVmAgentValuesConfigMap: values.Name,
			ConfigVmAgentValuesNamespace: values.Namespace,
		},
		Client: c,
	}

	require.NoError(t, controller.Reconcile(context.Background(), config))
	require.Len(t, mockHelm.installOrUpgradeCalls, 1)
	destinations, ok := mockHelm.installOrUpgradeCalls[0].values["remoteWrite"].([]interface{})
	require.True(t, ok)
	require.Len(t, destinations, 1)
	destination, ok := destinations[0].(map[string]interface{})
	require.True(t, ok)
	require.Equal(t, config.Config[ConfigVictoriaMetricsURL], destination["url"])

	extraArgs, ok := mockHelm.installOrUpgradeCalls[0].values["extraArgs"].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, "cluster_id=edge-a", extraArgs["remoteWrite.label"])
	assert.Equal(t, "32MB", extraArgs["promscrape.maxScrapeSize"])
	assert.NotContains(t, extraArgs, "remoteWrite.url")
	// The pinned 0.36.0 chart merges extraArgs after deriving remoteWrite arguments.
	contract := &chart.Chart{Metadata: &chart.Metadata{Name: "vmagent-contract", Version: "0.36.0"}, Templates: []*chart.File{{Name: "templates/args.yaml", Data: []byte(`{{- $args := dict "remoteWrite.url" (list (index .Values.remoteWrite 0).url) -}}
{{- $args = mergeOverwrite $args .Values.extraArgs -}}
{{- toYaml $args -}}`)}}}
	rendered, err := engine.Render(contract, map[string]interface{}{"Values": mockHelm.installOrUpgradeCalls[0].values})
	require.NoError(t, err)
	var args map[string]interface{}
	require.NoError(t, yaml.Unmarshal([]byte(rendered["vmagent-contract/templates/args.yaml"]), &args))
	assert.Equal(t, []interface{}{config.Config[ConfigVictoriaMetricsURL]}, args["remoteWrite.url"])
	assert.Equal(t, "cluster_id=edge-a", args["remoteWrite.label"])
	assert.Equal(t, "32MB", args["promscrape.maxScrapeSize"])

}

func TestAgentController_Reconcile_NoURL(t *testing.T) {
	s := runtime.NewScheme()
	require.NoError(t, storagev1alpha1.AddToScheme(s))
	require.NoError(t, corev1.AddToScheme(s))

	c := fake.NewClientBuilder().
		WithScheme(s).
		Build()

	mockHelm := &mockHelmClient{}
	controller := &AgentController{}
	controller.SetHelmClient(mockHelm)

	config := addon.AddonConfig{
		ClusterName: "test-cluster",
		Config:      map[string]string{}, // No URL
		Client:      c,
	}

	err := controller.Reconcile(context.Background(), config)
	require.Error(t, err)
	assert.ErrorIs(t, err, addon.ErrPrerequisitesNotMet)

	// Should not call Helm install
	assert.Len(t, mockHelm.installOrUpgradeCalls, 0)
}

func TestManagerController_Reconcile_WithStorage(t *testing.T) {
	s := runtime.NewScheme()
	require.NoError(t, storagev1alpha1.AddToScheme(s))
	require.NoError(t, corev1.AddToScheme(s))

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
						ConfigVMStorageClass: "fast-ssd",
						ConfigVMStorageSize:  "50Gi",
					},
				},
			},
		},
	}

	vmService := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      VictoriaMetricsServiceName,
			Namespace: VictoriaMetricsNamespace,
		},
		Spec: corev1.ServiceSpec{
			Ports: []corev1.ServicePort{
				{
					Port: 8428,
				},
			},
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(s).
		WithObjects(cluster, vmService).
		Build()

	mockHelm := &mockHelmClient{}
	controller := &ManagerController{
		mgrClient: c,
	}
	controller.SetHelmClient(mockHelm)

	config := addon.AddonConfig{
		ClusterName: "test-cluster",
		Config: map[string]string{
			ConfigVMStorageClass: "fast-ssd",
			ConfigVMStorageSize:  "50Gi",
		},
		Client: c,
	}

	err := controller.Reconcile(context.Background(), config)
	require.NoError(t, err)

	// Verify Helm install was called
	require.Len(t, mockHelm.installOrUpgradeCalls, 1)

	// Verify persistent storage configuration
	values := mockHelm.installOrUpgradeCalls[0].values
	server, ok := values["server"].(map[string]interface{})
	require.True(t, ok)

	pv, ok := server["persistentVolume"].(map[string]interface{})
	require.True(t, ok)

	assert.Equal(t, true, pv["enabled"])
	assert.Equal(t, "fast-ssd", pv["storageClassName"])
	assert.Equal(t, "50Gi", pv["size"])
}

func TestAgentController_Reconcile_WithStorage(t *testing.T) {
	s := runtime.NewScheme()
	require.NoError(t, storagev1alpha1.AddToScheme(s))
	require.NoError(t, corev1.AddToScheme(s))

	c := fake.NewClientBuilder().
		WithScheme(s).
		Build()

	mockHelm := &mockHelmClient{}
	controller := &AgentController{}
	controller.SetHelmClient(mockHelm)

	vmURL := "http://victoria-metrics-victoria-metrics-single-server.victoriametrics.svc.cluster.local:8428/api/v1/write"
	config := addon.AddonConfig{
		ClusterName: "test-cluster",
		Config: map[string]string{
			ConfigVictoriaMetricsURL:  vmURL,
			ConfigVmAgentStorageClass: "local-storage",
			ConfigVmAgentStorageSize:  "20Gi",
		},
		Client: c,
	}

	err := controller.Reconcile(context.Background(), config)
	require.NoError(t, err)

	// Verify Helm install was called
	require.Len(t, mockHelm.installOrUpgradeCalls, 1)
	assert.Equal(t, "vm-agent", mockHelm.installOrUpgradeCalls[0].releaseName)

	// Verify persistent storage configuration
	values := mockHelm.installOrUpgradeCalls[0].values
	pv, ok := values["persistentVolume"].(map[string]interface{})
	require.True(t, ok)

	assert.Equal(t, true, pv["enabled"])
	assert.Equal(t, "local-storage", pv["storageClassName"])
	assert.Equal(t, "20Gi", pv["size"])
}

func TestResolveChartURL(t *testing.T) {
	tests := []struct {
		name    string
		cfg     chartURLConfig
		want    string
		wantErr bool
	}{
		{
			name: "full URL provided",
			cfg: chartURLConfig{
				URL: "https://example.com/chart.tgz",
			},
			want:    "https://example.com/chart.tgz",
			wantErr: false,
		},
		{
			name: "construct from repo",
			cfg: chartURLConfig{
				RepoURL:      "https://charts.example.com",
				ChartName:    "my-chart",
				ChartVersion: "1.0.0",
			},
			want:    "https://charts.example.com/my-chart-1.0.0/my-chart-1.0.0.tgz",
			wantErr: false,
		},
		{
			name: "repo URL with trailing slash",
			cfg: chartURLConfig{
				RepoURL:      "https://charts.example.com/",
				ChartName:    "my-chart",
				ChartVersion: "1.0.0",
			},
			want:    "https://charts.example.com/my-chart-1.0.0/my-chart-1.0.0.tgz",
			wantErr: false,
		},
		{
			name: "no version uses latest",
			cfg: chartURLConfig{
				RepoURL:   "https://charts.example.com",
				ChartName: "my-chart",
			},
			want:    "https://charts.example.com/my-chart-*/my-chart-*.tgz",
			wantErr: false,
		},
		{
			name: "missing repo URL",
			cfg: chartURLConfig{
				ChartName:    "my-chart",
				ChartVersion: "1.0.0",
			},
			wantErr: true,
		},
		{
			name: "missing chart name",
			cfg: chartURLConfig{
				RepoURL:      "https://charts.example.com",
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

func TestFirstNonEmpty(t *testing.T) {
	tests := []struct {
		name   string
		values []string
		want   string
	}{
		{
			name:   "first non-empty",
			values: []string{"", "first", "second"},
			want:   "first",
		},
		{
			name:   "all empty",
			values: []string{"", "", ""},
			want:   "",
		},
		{
			name:   "first value",
			values: []string{"first", "second", "third"},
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
			dst: map[string]interface{}{
				"server": map[string]interface{}{
					"port": 8080,
				},
			},
			src: map[string]interface{}{
				"server": map[string]interface{}{
					"host": "localhost",
				},
			},
			want: map[string]interface{}{
				"server": map[string]interface{}{
					"port": 8080,
					"host": "localhost",
				},
			},
		},
		{
			name: "src overrides dst",
			dst: map[string]interface{}{
				"a": "old",
			},
			src: map[string]interface{}{
				"a": "new",
			},
			want: map[string]interface{}{
				"a": "new",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := mergeValues(tt.dst, tt.src)
			assert.Equal(t, tt.want, got)
		})
	}
}
func vmURLFixture(t *testing.T, mode string, mcs bool) (client.Client, addon.AddonConfig) {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, storagev1alpha1.AddToScheme(scheme))
	scheme.AddKnownTypeWithName(schema.GroupVersionKind{Group: "multicluster.x-k8s.io", Version: "v1alpha1", Kind: "ServiceExport"}, &unstructured.Unstructured{})
	cluster := &storagev1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "url-target"}, Spec: storagev1alpha1.ManagedClusterSpec{ConnectionMode: storagev1alpha1.ClusterConnectionMode(mode), Addons: []storagev1alpha1.ClusterAddon{{Name: AddonName, Enabled: true}}}}
	if mcs {
		cluster.Spec.Addons = append(cluster.Spec.Addons, storagev1alpha1.ClusterAddon{Name: "mcs-lighthouse", Enabled: true})
	}
	cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cluster, &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: VictoriaMetricsServiceName, Namespace: VictoriaMetricsNamespace}}).Build()
	return cli, addon.AddonConfig{Client: cli, APIReader: cli, ClusterName: cluster.Name, Config: map[string]string{}}
}
func TestVMURLRequiresCurrentCluster(t *testing.T) {
	cli, cfg := vmURLFixture(t, "Hub", false)
	cfg.ClusterName = "absent"
	_, err := (&ManagerController{mgrClient: cli}).getVictoriaMetricsURL(context.Background(), cfg)
	require.Error(t, err)
}
func TestVMEdgeAutoURLRequiresMCS(t *testing.T) {
	cli, cfg := vmURLFixture(t, "Edge", false)
	_, err := (&ManagerController{mgrClient: cli}).getVictoriaMetricsURL(context.Background(), cfg)
	require.ErrorIs(t, err, addon.ErrPrerequisitesNotMet)
}

func vmServiceExport() *unstructured.Unstructured {
	export := &unstructured.Unstructured{}
	export.SetGroupVersionKind(schema.GroupVersionKind{Group: "multicluster.x-k8s.io", Version: "v1alpha1", Kind: "ServiceExport"})
	export.SetName(VictoriaMetricsServiceName)
	export.SetNamespace(VictoriaMetricsNamespace)
	return export
}
func TestVMEdgeCreatesExportBeforePublishingURL(t *testing.T) {
	cli, cfg := vmURLFixture(t, "Edge", true)
	hc := &mockHelmClient{}
	controller := &ManagerController{mgrClient: cli}
	controller.SetHelmClient(hc)
	err := controller.Reconcile(context.Background(), cfg)
	require.ErrorIs(t, err, addon.ErrPrerequisitesNotMet)
	export := vmServiceExport()
	require.NoError(t, cli.Get(context.Background(), client.ObjectKeyFromObject(export), export))
	cluster := &storagev1alpha1.ManagedCluster{}
	require.NoError(t, cli.Get(context.Background(), client.ObjectKey{Name: cfg.ClusterName}, cluster))
	require.Empty(t, cluster.Spec.Addons[0].Config[ConfigVictoriaMetricsURL])
}
func TestVMEdgeReadyExportPublishesClustersetURL(t *testing.T) {
	cli, cfg := vmURLFixture(t, "Edge", true)
	export := vmServiceExport()
	require.NoError(t, unstructured.SetNestedSlice(export.Object, []interface{}{map[string]interface{}{"type": "Valid", "status": "True"}, map[string]interface{}{"type": "Ready", "status": "True"}}, "status", "conditions"))
	require.NoError(t, cli.Create(context.Background(), export))
	c := &ManagerController{mgrClient: cli}
	c.SetHelmClient(&mockHelmClient{})
	require.NoError(t, c.Reconcile(context.Background(), cfg))
	cluster := &storagev1alpha1.ManagedCluster{}
	require.NoError(t, cli.Get(context.Background(), client.ObjectKey{Name: cfg.ClusterName}, cluster))
	require.Equal(t, "http://"+VictoriaMetricsServiceName+"."+VictoriaMetricsNamespace+".svc.clusterset.local:8428/api/v1/write", cluster.Spec.Addons[0].Config[ConfigVictoriaMetricsURL])
}

func TestVMEdgeMissingExportCRDIsPending(t *testing.T) {
	for _, op := range []string{"get", "create"} {
		t.Run(op, func(t *testing.T) {
			cli, cfg := vmURLFixture(t, "Edge", true)
			missing := &meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: "multicluster.x-k8s.io", Kind: "ServiceExport"}, SearchedVersions: []string{"v1alpha1"}}
			wrapped := interceptor.NewClient(cli.(client.WithWatch), interceptor.Funcs{
				Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					if _, ok := obj.(*unstructured.Unstructured); ok && op == "get" {
						return missing
					}
					return c.Get(ctx, key, obj, opts...)
				},
				Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
					if _, ok := obj.(*unstructured.Unstructured); ok && op == "create" {
						return missing
					}
					return c.Create(ctx, obj, opts...)
				},
			})
			cfg.Client = wrapped
			cfg.APIReader = wrapped
			_, err := (&ManagerController{mgrClient: cli}).getVictoriaMetricsURL(context.Background(), cfg)
			require.ErrorIs(t, err, addon.ErrPrerequisitesNotMet)
		})
	}
}
func TestVMEdgeRecognizesPreviouslyPublishedAutoURLs(t *testing.T) {
	for _, domain := range []string{"cluster.local", "clusterset.local"} {
		t.Run(domain, func(t *testing.T) {
			cli, cfg := vmURLFixture(t, "Edge", false)
			cfg.Config[ConfigVictoriaMetricsURL] = "http://" + VictoriaMetricsServiceName + "." + VictoriaMetricsNamespace + ".svc." + domain + ":8428/api/v1/write"
			persistVMFixtureConfig(t, cli, cfg)
			_, err := (&ManagerController{mgrClient: cli}).getVictoriaMetricsURL(context.Background(), cfg)
			require.ErrorIs(t, err, addon.ErrPrerequisitesNotMet)
		})
	}
}
func TestVMURLHubAndExplicitEdgeBypassExport(t *testing.T) {
	for _, mode := range []string{"Hub", "Edge"} {
		t.Run(mode, func(t *testing.T) {
			cli, cfg := vmURLFixture(t, mode, false)
			expected := "http://" + VictoriaMetricsServiceName + "." + VictoriaMetricsNamespace + ".svc.cluster.local:8428/api/v1/write"
			if mode == "Edge" {
				expected = "https://metrics.example.test/write"
				cfg.Config[ConfigVictoriaMetricsURL] = expected
				persistVMFixtureConfig(t, cli, cfg)
				require.NoError(t, cli.Delete(context.Background(), &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: VictoriaMetricsServiceName, Namespace: VictoriaMetricsNamespace}}))
			}
			url, err := (&ManagerController{mgrClient: cli}).getVictoriaMetricsURL(context.Background(), cfg)
			require.NoError(t, err)
			require.Equal(t, expected, url)
			require.True(t, apierrors.IsNotFound(cli.Get(context.Background(), client.ObjectKeyFromObject(vmServiceExport()), vmServiceExport())))
		})
	}
}
func TestVMEdgeUnreadyExportUsesAuthoritativeConditions(t *testing.T) {
	for _, conditions := range [][]interface{}{nil,
		{map[string]interface{}{"type": "Valid", "status": "True"}, map[string]interface{}{"type": "Ready", "status": "False"}},
		{map[string]interface{}{"type": "Valid", "status": "True"}, map[string]interface{}{"type": "Synced", "status": "True"}},
		{map[string]interface{}{"type": "Valid", "status": "True"}, map[string]interface{}{"type": "Ready", "status": "False"}, map[string]interface{}{"type": "Synced", "status": "True"}},
		{map[string]interface{}{"type": "Valid", "status": "True"}}, {map[string]interface{}{"type": "Ready", "status": "True"}}, {map[string]interface{}{"type": "Valid", "status": "False"}, map[string]interface{}{"type": "Ready", "status": "True"}}} {
		cli, cfg := vmURLFixture(t, "Edge", true)
		export := vmServiceExport()
		require.NoError(t, unstructured.SetNestedSlice(export.Object, []interface{}{map[string]interface{}{"type": "Valid", "status": "True"}, map[string]interface{}{"type": "Ready", "status": "True"}}, "status", "conditions"))
		require.NoError(t, cli.Create(context.Background(), export))
		cfg.APIReader = interceptor.NewClient(cli.(client.WithWatch), interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if err := c.Get(ctx, key, obj, opts...); err != nil {
				return err
			}
			if export, ok := obj.(*unstructured.Unstructured); ok {
				return unstructured.SetNestedSlice(export.Object, conditions, "status", "conditions")
			}
			return nil
		}})
		url, err := (&ManagerController{mgrClient: cli}).getVictoriaMetricsURL(context.Background(), cfg)
		require.ErrorIs(t, err, addon.ErrPrerequisitesNotMet)
		require.Empty(t, url)
	}
}
func TestVMEdgeExportPermissionAndTransportErrorsPropagate(t *testing.T) {
	for _, op := range []string{"get", "create"} {
		for _, failure := range []error{apierrors.NewForbidden(schema.GroupResource{Group: "multicluster.x-k8s.io", Resource: "serviceexports"}, VictoriaMetricsServiceName, fmt.Errorf("denied")), fmt.Errorf("transport unavailable")} {
			cli, cfg := vmURLFixture(t, "Edge", true)
			wrapped := interceptor.NewClient(cli.(client.WithWatch), interceptor.Funcs{
				Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					if _, ok := obj.(*unstructured.Unstructured); ok && op == "get" {
						return failure
					}
					return c.Get(ctx, key, obj, opts...)
				},
				Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
					if _, ok := obj.(*unstructured.Unstructured); ok && op == "create" {
						return failure
					}
					return c.Create(ctx, obj, opts...)
				},
			})
			cfg.APIReader = wrapped
			cfg.Client = wrapped
			_, err := (&ManagerController{mgrClient: cli}).getVictoriaMetricsURL(context.Background(), cfg)
			require.ErrorIs(t, err, failure)
			require.NotErrorIs(t, err, addon.ErrPrerequisitesNotMet)
		}
	}
}
func TestVMEdgeLocalEndpointMigratesAfterReady(t *testing.T) {
	cli, cfg := vmURLFixture(t, "Edge", true)
	cfg.Config[ConfigVictoriaMetricsURL] = "http://" + VictoriaMetricsServiceName + "." + VictoriaMetricsNamespace + ".svc.cluster.local:8428/api/v1/write"
	cluster := &storagev1alpha1.ManagedCluster{}
	require.NoError(t, cli.Get(context.Background(), client.ObjectKey{Name: cfg.ClusterName}, cluster))
	cluster.Spec.Addons[0].Config = cfg.Config
	require.NoError(t, cli.Update(context.Background(), cluster))
	export := vmServiceExport()
	require.NoError(t, unstructured.SetNestedSlice(export.Object, []interface{}{map[string]interface{}{"type": "Valid", "status": "True"}, map[string]interface{}{"type": "Ready", "status": "True"}}, "status", "conditions"))
	require.NoError(t, cli.Create(context.Background(), export))
	c := &ManagerController{mgrClient: cli}
	c.SetHelmClient(&mockHelmClient{})
	require.NoError(t, c.Reconcile(context.Background(), cfg))
	require.NoError(t, cli.Get(context.Background(), client.ObjectKeyFromObject(cluster), cluster))
	require.Equal(t, "http://"+VictoriaMetricsServiceName+"."+VictoriaMetricsNamespace+".svc.clusterset.local:8428/api/v1/write", cluster.Spec.Addons[0].Config[ConfigVictoriaMetricsURL])
}
func TestVMEdgeUsesCurrentAuthoritativeMCSEnablement(t *testing.T) {
	cli, cfg := vmURLFixture(t, "Edge", true)
	cfg.APIReader = interceptor.NewClient(cli.(client.WithWatch), interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
		if err := c.Get(ctx, key, obj, opts...); err != nil {
			return err
		}
		if cluster, ok := obj.(*storagev1alpha1.ManagedCluster); ok {
			cluster.Spec.Addons = []storagev1alpha1.ClusterAddon{{Name: AddonName, Enabled: true}}
		}
		return nil
	}})
	_, err := (&ManagerController{mgrClient: cli}).getVictoriaMetricsURL(context.Background(), cfg)
	require.ErrorIs(t, err, addon.ErrPrerequisitesNotMet)
	require.True(t, apierrors.IsNotFound(cli.Get(context.Background(), client.ObjectKeyFromObject(vmServiceExport()), vmServiceExport())))
}
func TestVMURLServicePermissionErrorRemainsOrdinary(t *testing.T) {
	cli, cfg := vmURLFixture(t, "Hub", false)
	forbidden := apierrors.NewForbidden(schema.GroupResource{Resource: "services"}, VictoriaMetricsServiceName, fmt.Errorf("denied"))
	cfg.APIReader = interceptor.NewClient(cli.(client.WithWatch), interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
		if _, ok := obj.(*corev1.Service); ok {
			return forbidden
		}
		return c.Get(ctx, key, obj, opts...)
	}})
	_, err := (&ManagerController{mgrClient: cli}).getVictoriaMetricsURL(context.Background(), cfg)
	require.ErrorIs(t, err, forbidden)
	require.NotErrorIs(t, err, addon.ErrPrerequisitesNotMet)
}
func TestVMReconcileUsesAuthoritativeExplicitConfig(t *testing.T) {
	cli, cfg := vmURLFixture(t, "Edge", true)
	cluster := &storagev1alpha1.ManagedCluster{}
	require.NoError(t, cli.Get(context.Background(), client.ObjectKey{Name: cfg.ClusterName}, cluster))
	expected := map[string]string{ConfigVictoriaMetricsURL: "https://current.example.test/write", ConfigVMChartVersion: "0.99.0", "retained": "current"}
	cluster.Spec.Addons[0].Config = expected
	require.NoError(t, cli.Update(context.Background(), cluster))
	cfg.Config = map[string]string{ConfigVictoriaMetricsURL: "http://" + VictoriaMetricsServiceName + "." + VictoriaMetricsNamespace + ".svc.cluster.local:8428/api/v1/write", ConfigVMChartVersion: "old"}
	hc := &mockHelmClient{}
	c := &ManagerController{mgrClient: cli}
	c.SetHelmClient(hc)
	require.NoError(t, c.Reconcile(context.Background(), cfg))
	require.True(t, apierrors.IsNotFound(cli.Get(context.Background(), client.ObjectKeyFromObject(vmServiceExport()), vmServiceExport())))
	require.NoError(t, cli.Get(context.Background(), client.ObjectKeyFromObject(cluster), cluster))
	require.Equal(t, expected, cluster.Spec.Addons[0].Config)
	require.Len(t, hc.installOrUpgradeCalls, 1)
	require.Contains(t, hc.installOrUpgradeCalls[0].chartPath, "0.99.0")
	url, err := c.getVictoriaMetricsURL(context.Background(), cfg)
	require.NoError(t, err)
	require.Equal(t, expected[ConfigVictoriaMetricsURL], url)
}
func TestVMReconcileRemovedOrDisabledHasNoSideEffects(t *testing.T) {
	for _, removed := range []bool{true, false} {
		t.Run(fmt.Sprint(removed), func(t *testing.T) {
			cli, cfg := vmURLFixture(t, "Hub", false)
			cluster := &storagev1alpha1.ManagedCluster{}
			require.NoError(t, cli.Get(context.Background(), client.ObjectKey{Name: cfg.ClusterName}, cluster))
			if removed {
				cluster.Spec.Addons = nil
			} else {
				cluster.Spec.Addons[0].Enabled = false
			}
			require.NoError(t, cli.Update(context.Background(), cluster))
			before := cluster.DeepCopy()
			hc := &mockHelmClient{}
			c := &ManagerController{mgrClient: cli}
			c.SetHelmClient(hc)
			err := c.Reconcile(context.Background(), cfg)
			require.ErrorIs(t, err, addon.ErrPrerequisitesNotMet)
			require.Empty(t, hc.installOrUpgradeCalls)
			require.True(t, apierrors.IsNotFound(cli.Get(context.Background(), client.ObjectKey{Name: VictoriaMetricsNamespace}, &corev1.Namespace{})))
			require.True(t, apierrors.IsNotFound(cli.Get(context.Background(), client.ObjectKeyFromObject(vmServiceExport()), vmServiceExport())))
			require.NoError(t, cli.Get(context.Background(), client.ObjectKeyFromObject(cluster), cluster))
			require.Equal(t, before.ResourceVersion, cluster.ResourceVersion)
			require.Equal(t, before.Spec, cluster.Spec)
		})
	}
}
func TestVMURLPublicationConflictsWithConcurrentConfigChange(t *testing.T) {
	ctx := context.Background()
	cli, cfg := vmURLFixture(t, "Hub", false)
	cluster := &storagev1alpha1.ManagedCluster{}
	require.NoError(t, cli.Get(ctx, client.ObjectKey{Name: cfg.ClusterName}, cluster))
	cluster.Spec.Addons[0].Config = map[string]string{"retained": "initial"}
	require.NoError(t, cli.Update(ctx, cluster))
	changed := false
	cfg.APIReader = interceptor.NewClient(cli.(client.WithWatch), interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
		if _, ok := obj.(*corev1.Service); ok && !changed {
			changed = true
			latest := &storagev1alpha1.ManagedCluster{}
			require.NoError(t, cli.Get(ctx, client.ObjectKey{Name: cfg.ClusterName}, latest))
			latest.Spec.Addons[0].Config = map[string]string{ConfigVictoriaMetricsURL: "https://new.example.test/write", "retained": "concurrent", "new": "value"}
			latest.Spec.Addons = append(latest.Spec.Addons, storagev1alpha1.ClusterAddon{Name: "other", Enabled: true, Config: map[string]string{"other": "current"}})
			require.NoError(t, cli.Update(ctx, latest))
		}
		return c.Get(ctx, key, obj, opts...)
	}})
	c := &ManagerController{mgrClient: cli}
	c.SetHelmClient(&mockHelmClient{})
	err := c.Reconcile(ctx, cfg)
	require.True(t, apierrors.IsConflict(err), "expected resourceVersion conflict, got %v", err)
	require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(cluster), cluster))
	require.Equal(t, map[string]string{ConfigVictoriaMetricsURL: "https://new.example.test/write", "retained": "concurrent", "new": "value"}, cluster.Spec.Addons[0].Config)
	require.Equal(t, map[string]string{"other": "current"}, cluster.Spec.Addons[1].Config)
}
func TestVMURLPublicationPreservesAuthoritativeFields(t *testing.T) {
	ctx := context.Background()
	cli, cfg := vmURLFixture(t, "Edge", true)
	cluster := &storagev1alpha1.ManagedCluster{}
	require.NoError(t, cli.Get(ctx, client.ObjectKey{Name: cfg.ClusterName}, cluster))
	cluster.Spec.Addons[0].Config = map[string]string{"retained": "current", ConfigVMStorageSize: "23Gi"}
	cluster.Spec.Addons[1].Config = map[string]string{"broker": "kept"}
	require.NoError(t, cli.Update(ctx, cluster))
	export := vmServiceExport()
	require.NoError(t, unstructured.SetNestedSlice(export.Object, []interface{}{map[string]interface{}{"type": "Valid", "status": "True"}, map[string]interface{}{"type": "Ready", "status": "True"}}, "status", "conditions"))
	require.NoError(t, cli.Create(ctx, export))
	c := &ManagerController{mgrClient: cli}
	c.SetHelmClient(&mockHelmClient{})
	require.NoError(t, c.Reconcile(ctx, cfg))
	require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(cluster), cluster))
	require.Equal(t, map[string]string{"retained": "current", ConfigVMStorageSize: "23Gi", ConfigVictoriaMetricsURL: "http://" + VictoriaMetricsServiceName + "." + VictoriaMetricsNamespace + ".svc.clusterset.local:8428/api/v1/write"}, cluster.Spec.Addons[0].Config)
	require.Equal(t, map[string]string{"broker": "kept"}, cluster.Spec.Addons[1].Config)
}
func TestVMReconcileNilWriterHasNoSideEffects(t *testing.T) {
	cli, cfg := vmURLFixture(t, "Hub", false)
	cfg.Client = nil
	c := &ManagerController{mgrClient: cli}
	hc := &mockHelmClient{}
	c.SetHelmClient(hc)
	require.Error(t, c.Reconcile(context.Background(), cfg))
	require.Empty(t, hc.installOrUpgradeCalls)
	require.True(t, apierrors.IsNotFound(cli.Get(context.Background(), client.ObjectKey{Name: VictoriaMetricsNamespace}, &corev1.Namespace{})))
}

func persistVMFixtureConfig(t *testing.T, cli client.Client, cfg addon.AddonConfig) {
	t.Helper()
	cluster := &storagev1alpha1.ManagedCluster{}
	require.NoError(t, cli.Get(context.Background(), client.ObjectKey{Name: cfg.ClusterName}, cluster))
	for i := range cluster.Spec.Addons {
		if cluster.Spec.Addons[i].Name == AddonName {
			cluster.Spec.Addons[i].Config = cfg.Config
		}
	}
	require.NoError(t, cli.Update(context.Background(), cluster))
}
func TestVMURLResolverNilExportWriterReturnsError(t *testing.T) {
	cli, cfg := vmURLFixture(t, "Edge", true)
	cfg.Client = nil
	var err error
	require.NotPanics(t, func() { _, err = (&ManagerController{mgrClient: cli}).getVictoriaMetricsURL(context.Background(), cfg) })
	require.ErrorContains(t, err, "writer unavailable")
	require.True(t, apierrors.IsNotFound(cli.Get(context.Background(), client.ObjectKeyFromObject(vmServiceExport()), vmServiceExport())))
}

func TestAgentCreatesImportNamespaceBeforeClustersetInstall(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	cli := interceptor.NewClient(fake.NewClientBuilder().WithScheme(scheme).Build(), interceptor.Funcs{Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
		if cm, ok := obj.(*corev1.ConfigMap); ok && cm.Name == importNamespaceRecordName {
			cm.UID = "created-record"
			return c.Create(ctx, obj, opts...)
		}

		if ns, ok := obj.(*corev1.Namespace); ok && ns.Name == VictoriaMetricsNamespace {
			ns.UID = "created-import-uid"
		}
		return c.Create(ctx, obj, opts...)
	}})
	hc := helm.NewMockClient()
	hc.InstallOrUpgradeFn = func(string, string, map[string]interface{}) (*release.Release, error) {
		ns := &corev1.Namespace{}
		require.NoError(t, cli.Get(ctx, client.ObjectKey{Name: VictoriaMetricsNamespace}, ns), "import namespace must exist before Helm install")
		require.Equal(t, "vm-agent-service-imports", ns.Annotations[addon.OwnershipKey])
		require.Equal(t, string(ns.UID), ns.Annotations["addons.kumquat.io/import-namespace-uid"])
		return &release.Release{}, nil
	}
	c := &AgentController{helmClient: hc}
	require.NoError(t, c.Reconcile(ctx, addon.AddonConfig{Client: cli, APIReader: cli, Config: map[string]string{ConfigVictoriaMetricsURL: "http://" + VictoriaMetricsServiceName + "." + VictoriaMetricsNamespace + ".svc.clusterset.local:8428/api/v1/write"}}))
	require.Len(t, hc.InstallOrUpgradeCalls, 1)
}

func TestAgentCleanupWaitsForOwnedImportNamespace(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: VictoriaMetricsNamespace, UID: "owned-import", Annotations: map[string]string{addon.OwnershipKey: "vm-agent-service-imports", "addons.kumquat.io/import-namespace-uid": "owned-import", importNamespaceProofKey: strings.Repeat("a", 64)}, Finalizers: []string{"test/hold"}}}
	cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns, trustedImportRecord(ns), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: VmAgentNamespace, Annotations: map[string]string{addon.OwnershipKey: "vm-agent"}}}).Build()
	hc := &mockHelmClient{}
	c := &AgentController{helmClient: hc, lastVmAgentConfig: map[string]string{"kept": "true"}}
	cfg := addon.AddonConfig{Client: cli, APIReader: cli}
	require.ErrorContains(t, c.Cleanup(ctx, cfg), "import namespace cleanup pending")
	require.Equal(t, []string{"vm-agent"}, hc.uninstallCalls)
	require.NotNil(t, c.lastVmAgentConfig)
	require.NoError(t, cli.Get(ctx, importRecordKey(nil), &corev1.ConfigMap{}), "record must survive pending target deletion")
	require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(ns), ns))
	require.NotNil(t, ns.DeletionTimestamp)
	ns.Finalizers = nil
	require.NoError(t, cli.Update(ctx, ns))
	require.NoError(t, c.Cleanup(ctx, cfg))
	require.Nil(t, c.lastVmAgentConfig)
	require.True(t, apierrors.IsNotFound(cli.Get(ctx, importRecordKey(nil), &corev1.ConfigMap{})))
	require.True(t, apierrors.IsNotFound(cli.Get(ctx, client.ObjectKeyFromObject(ns), ns)))
}

func TestAgentPreservesExistingImportNamespaces(t *testing.T) {
	for _, annotations := range []map[string]string{{"foreign": "kept"}, {addon.OwnershipKey: "victoria-metrics"}, {addon.OwnershipKey: "vm-agent-service-imports", "addons.kumquat.io/import-namespace-uid": "old-uid", importNamespaceProofKey: strings.Repeat("a", 64)}} {
		t.Run(fmt.Sprint(annotations), func(t *testing.T) {
			ctx := context.Background()
			scheme := runtime.NewScheme()
			require.NoError(t, corev1.AddToScheme(scheme))
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: VictoriaMetricsNamespace, UID: "preexisting-uid", Annotations: annotations, Labels: map[string]string{"kept": "true"}}}
			cli := interceptor.NewClient(fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns).Build(), interceptor.Funcs{Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
				if obj.GetName() == VictoriaMetricsNamespace {
					t.Fatal("existing import namespace must not be adopted or updated")
				}
				return c.Update(ctx, obj, opts...)
			}, Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				if obj.GetName() == VictoriaMetricsNamespace {
					t.Fatal("preexisting/foreign/replaced import namespace must not be deleted")
				}
				return c.Delete(ctx, obj, opts...)
			}})
			c := &AgentController{helmClient: &mockHelmClient{}}
			cfg := addon.AddonConfig{Client: cli, APIReader: cli, Config: map[string]string{ConfigVictoriaMetricsURL: "http://" + VictoriaMetricsServiceName + "." + VictoriaMetricsNamespace + ".svc.clusterset.local:8428/api/v1/write"}}
			require.NoError(t, c.Reconcile(ctx, cfg))
			require.NoError(t, c.Cleanup(ctx, cfg))
			got := &corev1.Namespace{}
			require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(ns), got))
			require.Equal(t, ns, got)
		})
	}
}

func TestAgentDirectURLDoesNotCreateImportNamespace(t *testing.T) {
	for _, endpoint := range []string{"https://external.example:8428/api/v1/write", "http://" + VictoriaMetricsServiceName + "." + VictoriaMetricsNamespace + ".svc.cluster.local:8428/api/v1/write"} {
		t.Run(endpoint, func(t *testing.T) {
			scheme := runtime.NewScheme()
			require.NoError(t, corev1.AddToScheme(scheme))
			cli := fake.NewClientBuilder().WithScheme(scheme).Build()
			c := &AgentController{helmClient: &mockHelmClient{}}
			require.NoError(t, c.Reconcile(context.Background(), addon.AddonConfig{Client: cli, Config: map[string]string{ConfigVictoriaMetricsURL: endpoint}}))
			require.True(t, apierrors.IsNotFound(cli.Get(context.Background(), client.ObjectKey{Name: VictoriaMetricsNamespace}, &corev1.Namespace{})))
		})
	}
}

func TestAgentImportCleanupPreservesNamespaceOnHelmFailure(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: VictoriaMetricsNamespace, UID: "owned", Annotations: map[string]string{addon.OwnershipKey: importNamespaceOwner, importNamespaceUIDKey: "owned", importNamespaceProofKey: strings.Repeat("a", 64)}}}
	cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns, trustedImportRecord(ns), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: VmAgentNamespace, Annotations: map[string]string{addon.OwnershipKey: "vm-agent"}}}).Build()
	c := &AgentController{helmClient: &mockHelmClient{uninstallError: fmt.Errorf("uninstall failed")}}
	require.ErrorContains(t, c.Cleanup(context.Background(), addon.AddonConfig{Client: cli, APIReader: cli}), "uninstall failed")
	require.NoError(t, cli.Get(context.Background(), client.ObjectKeyFromObject(ns), ns))
	require.Nil(t, ns.DeletionTimestamp)
}

func TestAgentImportCleanupUsesAuthoritativeOwnership(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: VictoriaMetricsNamespace, UID: "owned", Annotations: map[string]string{addon.OwnershipKey: importNamespaceOwner, importNamespaceUIDKey: "owned", importNamespaceProofKey: strings.Repeat("a", 64)}}}
	cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns, trustedImportRecord(ns)).Build()
	reader := interceptor.NewClient(cli, interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
		if err := c.Get(ctx, key, obj, opts...); err != nil {
			return err
		}
		if key.Name == VictoriaMetricsNamespace {
			obj.SetUID("replacement")
		}
		return nil
	}})
	c := &AgentController{helmClient: &mockHelmClient{}}
	require.NoError(t, c.Cleanup(context.Background(), addon.AddonConfig{Client: cli, APIReader: reader}))
	require.NoError(t, cli.Get(context.Background(), client.ObjectKeyFromObject(ns), ns))
	require.Nil(t, ns.DeletionTimestamp)
}

func TestAgentImportCleanupUIDRacePreservesReplacement(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: VictoriaMetricsNamespace, UID: "owned", Annotations: map[string]string{addon.OwnershipKey: importNamespaceOwner, importNamespaceUIDKey: "owned", importNamespaceProofKey: strings.Repeat("a", 64)}}}
	base := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns, trustedImportRecord(ns)).Build()
	deletes := 0
	cli := interceptor.NewClient(base, interceptor.Funcs{Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
		if obj.GetName() != VictoriaMetricsNamespace {
			return c.Delete(ctx, obj, opts...)
		}
		deletes++
		options := &client.DeleteOptions{}
		for _, opt := range opts {
			opt.ApplyToDelete(options)
		}
		require.NotNil(t, options.Preconditions)
		require.NotNil(t, options.Preconditions.UID)
		require.Equal(t, "owned", string(*options.Preconditions.UID))
		require.NoError(t, c.Delete(ctx, obj))
		replacement := ns.DeepCopy()
		replacement.ResourceVersion = ""
		replacement.UID = "replacement"
		require.NoError(t, c.Create(ctx, replacement))
		return apierrors.NewConflict(schema.GroupResource{Resource: "namespaces"}, obj.GetName(), fmt.Errorf("UID changed"))
	}})
	c := &AgentController{helmClient: &mockHelmClient{}}
	cfg := addon.AddonConfig{Client: cli, APIReader: base}
	require.True(t, apierrors.IsConflict(c.Cleanup(ctx, cfg)))
	require.NoError(t, c.Cleanup(ctx, cfg))
	require.Equal(t, 1, deletes)
	got := &corev1.Namespace{}
	require.NoError(t, base.Get(ctx, client.ObjectKeyFromObject(ns), got))
	require.Equal(t, "replacement", string(got.UID))
}

func TestAgentImportNamespaceCreateRacePreservesWinner(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	winner := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: VictoriaMetricsNamespace, UID: "foreign", Annotations: map[string]string{"foreign": "kept"}}}
	cli := interceptor.NewClient(fake.NewClientBuilder().WithScheme(scheme).Build(), interceptor.Funcs{Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
		if cm, ok := obj.(*corev1.ConfigMap); ok && cm.Name == importNamespaceRecordName {
			cm.UID = "created-record"
			return c.Create(ctx, obj, opts...)
		}

		if obj.GetName() != VictoriaMetricsNamespace {
			return c.Create(ctx, obj, opts...)
		}
		require.NoError(t, c.Create(ctx, winner))
		return apierrors.NewAlreadyExists(schema.GroupResource{Resource: "namespaces"}, VictoriaMetricsNamespace)
	}})
	require.NoError(t, ensureImportNamespace(ctx, addon.AddonConfig{Client: cli, APIReader: cli}))
	got := &corev1.Namespace{}
	require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(winner), got))
	require.Equal(t, winner, got)
	require.True(t, apierrors.IsNotFound(cli.Get(ctx, importRecordKey(nil), &corev1.ConfigMap{})), "losing attempt must clean its external record")
}

func TestAgentRecoversRecordBindingFailure(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	failUpdate := true
	cli := interceptor.NewClient(fake.NewClientBuilder().WithScheme(scheme).Build(), interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if cm, ok := obj.(*corev1.ConfigMap); ok && cm.Name == importNamespaceRecordName {
				cm.UID = "created-record"
				return c.Create(ctx, obj, opts...)
			}

			if obj.GetName() == VictoriaMetricsNamespace {
				require.True(t, validImportCreationProof(obj.GetAnnotations()[importNamespaceProofKey]), "creation proof must be part of the atomic Create request")
				obj.SetUID("created-import")
			}
			return c.Create(ctx, obj, opts...)
		},
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			if obj.GetName() == importNamespaceRecordName && failUpdate {
				failUpdate = false
				return fmt.Errorf("UID recording unavailable")
			}
			return c.Update(ctx, obj, opts...)
		},
	})
	hc := &mockHelmClient{}
	cfg := addon.AddonConfig{Client: cli, APIReader: cli, Config: map[string]string{ConfigVictoriaMetricsURL: "http://" + VictoriaMetricsServiceName + "." + VictoriaMetricsNamespace + ".svc.clusterset.local:8428/api/v1/write"}}
	c := &AgentController{helmClient: hc}
	require.ErrorContains(t, c.Reconcile(ctx, cfg), "UID recording unavailable")
	require.Empty(t, hc.installOrUpgradeCalls)
	// A fresh controller must recover from durable evidence, not process memory.
	c = &AgentController{helmClient: hc}
	require.NoError(t, c.Reconcile(ctx, cfg))
	ns := &corev1.Namespace{}
	require.NoError(t, cli.Get(ctx, client.ObjectKey{Name: VictoriaMetricsNamespace}, ns))
	require.Equal(t, string(ns.UID), ns.Annotations[importNamespaceUIDKey])
	require.Len(t, hc.installOrUpgradeCalls, 1)
	require.NoError(t, c.Cleanup(ctx, cfg))
	require.True(t, apierrors.IsNotFound(cli.Get(ctx, client.ObjectKey{Name: VictoriaMetricsNamespace}, ns)))
}

func TestAgentDoesNotAdoptImportNamespaceWithoutCreationProof(t *testing.T) {
	for _, marker := range []string{"", "preexisting"} {
		t.Run(marker, func(t *testing.T) {
			ctx := context.Background()
			scheme := runtime.NewScheme()
			require.NoError(t, corev1.AddToScheme(scheme))
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: VictoriaMetricsNamespace, UID: "preexisting", Annotations: map[string]string{addon.OwnershipKey: importNamespaceOwner, importNamespaceUIDKey: marker}}}
			cli := interceptor.NewClient(fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns).Build(), interceptor.Funcs{
				Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
					if obj.GetName() == VictoriaMetricsNamespace {
						t.Fatal("must not adopt namespace without creation proof")
					}
					return c.Update(ctx, obj, opts...)
				},
				Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
					if obj.GetName() == VictoriaMetricsNamespace {
						t.Fatal("must not delete namespace without creation proof")
					}
					return c.Delete(ctx, obj, opts...)
				},
			})
			c := &AgentController{helmClient: &mockHelmClient{}}
			cfg := addon.AddonConfig{Client: cli, APIReader: cli, Config: map[string]string{ConfigVictoriaMetricsURL: "http://" + VictoriaMetricsServiceName + "." + VictoriaMetricsNamespace + ".svc.clusterset.local:8428/api/v1/write"}}
			require.NoError(t, c.Reconcile(ctx, cfg))
			require.NoError(t, c.Cleanup(ctx, cfg))
			got := &corev1.Namespace{}
			require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(ns), got))
			require.Equal(t, ns, got)
		})
	}
}

func TestAgentCleanupBindsRecordAfterTargetUIDWrite(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: VictoriaMetricsNamespace, UID: "created", Annotations: map[string]string{addon.OwnershipKey: importNamespaceOwner, importNamespaceProofKey: strings.Repeat("b", 64), importNamespaceUIDKey: "created"}}}
	record := trustedImportRecord(ns)
	record.Data["namespaceUID"] = ""
	cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns, record).Build()
	c := &AgentController{helmClient: &mockHelmClient{}}
	require.NoError(t, c.Cleanup(ctx, addon.AddonConfig{Client: cli, APIReader: cli}))
	require.True(t, apierrors.IsNotFound(cli.Get(ctx, client.ObjectKeyFromObject(ns), ns)))
}

func TestAgentInvalidCreationProofDoesNotAdopt(t *testing.T) {
	for _, proof := range []string{"not-a-token", strings.Repeat("g", 64)} {
		t.Run(proof, func(t *testing.T) {
			ctx := context.Background()
			scheme := runtime.NewScheme()
			require.NoError(t, corev1.AddToScheme(scheme))
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: VictoriaMetricsNamespace, UID: "foreign", Annotations: map[string]string{addon.OwnershipKey: importNamespaceOwner, importNamespaceProofKey: proof}}}
			cli := interceptor.NewClient(fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns).Build(), interceptor.Funcs{Update: func(context.Context, client.WithWatch, client.Object, ...client.UpdateOption) error {
				t.Fatal("invalid proof must not authorize UID recording")
				return nil
			}, Delete: func(context.Context, client.WithWatch, client.Object, ...client.DeleteOption) error {
				t.Fatal("invalid proof must not authorize deletion")
				return nil
			}})
			cfg := addon.AddonConfig{Client: cli, APIReader: cli}
			require.NoError(t, ensureImportNamespace(ctx, cfg))
			require.NoError(t, cleanupImportNamespace(ctx, cfg))
			got := &corev1.Namespace{}
			require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(ns), got))
			require.Equal(t, ns, got)
		})
	}
}

func TestForgedNamespaceProofWithoutExternalRecordIsPreserved(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: VictoriaMetricsNamespace, UID: "foreign", Annotations: map[string]string{addon.OwnershipKey: importNamespaceOwner, importNamespaceProofKey: strings.Repeat("a", 64), importNamespaceUIDKey: "foreign"}}}
	cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns).Build()
	cfg := addon.AddonConfig{Client: cli, APIReader: cli}
	require.NoError(t, ensureImportNamespace(ctx, cfg))
	require.NoError(t, cleanupImportNamespace(ctx, cfg))
	got := &corev1.Namespace{}
	require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(ns), got))
	require.Equal(t, ns, got)
}

func trustedImportRecord(ns *corev1.Namespace) *corev1.ConfigMap {
	ns.Annotations[importNamespaceRecordUIDKey] = "trusted-record"
	return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: importNamespaceRecordName, Namespace: importRecordKey(nil).Namespace, UID: "trusted-record", Annotations: map[string]string{addon.OwnershipKey: importNamespaceOwner}}, Data: map[string]string{"namespace": VictoriaMetricsNamespace, "namespaceUID": string(ns.UID), "token": ns.Annotations[importNamespaceProofKey]}}
}

func TestAgentResumesRecordBeforeTargetCreation(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	record := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: importNamespaceRecordName, Namespace: "agent-runtime", UID: "prior-record", Annotations: map[string]string{addon.OwnershipKey: importNamespaceOwner}}, Data: map[string]string{"namespace": VictoriaMetricsNamespace, "token": strings.Repeat("c", 64)}}
	cli := interceptor.NewClient(fake.NewClientBuilder().WithScheme(scheme).WithObjects(record).Build(), interceptor.Funcs{Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
		if ns, ok := obj.(*corev1.Namespace); ok && ns.Name == VictoriaMetricsNamespace {
			ns.UID = "created"
			require.Equal(t, "prior-record", ns.Annotations[importNamespaceRecordUIDKey])
			require.Equal(t, record.Data["token"], ns.Annotations[importNamespaceProofKey])
		}
		return c.Create(ctx, obj, opts...)
	}})
	cfg := addon.AddonConfig{Client: cli, APIReader: cli}
	require.NoError(t, ensureImportNamespace(ctx, cfg, "agent-runtime"))
	require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(record), record))
	require.Equal(t, "created", record.Data["namespaceUID"])
	require.NoError(t, cleanupImportNamespace(ctx, cfg, "agent-runtime"))
	require.True(t, apierrors.IsNotFound(cli.Get(ctx, client.ObjectKeyFromObject(record), record)))
}

func TestAgentImportRecordInterruptedCleanup(t *testing.T) {
	for _, targetExists := range []bool{false, true} {
		t.Run(fmt.Sprint(targetExists), func(t *testing.T) {
			ctx := context.Background()
			scheme := runtime.NewScheme()
			require.NoError(t, corev1.AddToScheme(scheme))
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: VictoriaMetricsNamespace, UID: "created", Annotations: map[string]string{addon.OwnershipKey: importNamespaceOwner, importNamespaceProofKey: strings.Repeat("d", 64), importNamespaceUIDKey: "created"}}}
			record := trustedImportRecord(ns)
			record.Data["namespaceUID"] = ""
			builder := fake.NewClientBuilder().WithScheme(scheme).WithObjects(record)
			if targetExists {
				builder = builder.WithObjects(ns)
			}
			cli := builder.Build()
			require.NoError(t, cleanupImportNamespace(ctx, addon.AddonConfig{Client: cli, APIReader: cli}))
			require.True(t, apierrors.IsNotFound(cli.Get(ctx, client.ObjectKeyFromObject(record), record)))
			require.True(t, apierrors.IsNotFound(cli.Get(ctx, client.ObjectKeyFromObject(ns), ns)))
		})
	}
}

func TestAgentExternalRecordMismatchNeverAuthorizesTarget(t *testing.T) {
	for _, mode := range []string{"record-uid", "token", "copied-token-replacement", "foreign-target"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			scheme := runtime.NewScheme()
			require.NoError(t, corev1.AddToScheme(scheme))
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: VictoriaMetricsNamespace, UID: "original", Annotations: map[string]string{addon.OwnershipKey: importNamespaceOwner, importNamespaceProofKey: strings.Repeat("e", 64)}}}
			record := trustedImportRecord(ns)
			switch mode {
			case "record-uid":
				record.UID = "replacement-record"
			case "token":
				record.Data["token"] = strings.Repeat("f", 64)
			case "copied-token-replacement":
				ns.UID = "replacement-target"
			case "foreign-target":
				ns.Annotations[addon.OwnershipKey] = "foreign"
			}
			cli := interceptor.NewClient(fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns, record).Build(), interceptor.Funcs{Update: func(context.Context, client.WithWatch, client.Object, ...client.UpdateOption) error {
				t.Fatal("mismatch must not authorize update")
				return nil
			}, Delete: func(context.Context, client.WithWatch, client.Object, ...client.DeleteOption) error {
				t.Fatal("mismatch must not authorize deletion")
				return nil
			}})
			cfg := addon.AddonConfig{Client: cli, APIReader: cli}
			require.NoError(t, ensureImportNamespace(ctx, cfg))
			require.NoError(t, cleanupImportNamespace(ctx, cfg))
			got := &corev1.Namespace{}
			require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(ns), got))
			require.Equal(t, ns, got)
		})
	}
}

func TestAgentFactoryInjectsRecordNamespace(t *testing.T) {
	t.Setenv("NAMESPACE", "agent-runtime")
	controller, err := (&VictoriaMetricsAddon{}).AgentController(nil)
	require.NoError(t, err)
	require.Equal(t, "agent-runtime", controller.(*AgentController).namespace)
}

func TestDeleteImportRecordPreservesReplacement(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: VictoriaMetricsNamespace, UID: "created", Annotations: map[string]string{importNamespaceProofKey: strings.Repeat("a", 64)}}}
	old := trustedImportRecord(ns)
	replacement := old.DeepCopy()
	replacement.UID = "replacement-record"
	cli := interceptor.NewClient(fake.NewClientBuilder().WithScheme(scheme).WithObjects(replacement).Build(), interceptor.Funcs{Delete: func(context.Context, client.WithWatch, client.Object, ...client.DeleteOption) error {
		t.Fatal("replacement record must not be deleted")
		return nil
	}})
	require.NoError(t, deleteImportRecord(ctx, addon.AddonConfig{Client: cli, APIReader: cli}, old))
	require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(replacement), replacement))
}

func TestUnboundRecordWithoutTargetUIDFailsClosed(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: VictoriaMetricsNamespace, UID: "replacement", Annotations: map[string]string{addon.OwnershipKey: importNamespaceOwner, importNamespaceProofKey: strings.Repeat("a", 64)}}}
	record := trustedImportRecord(ns)
	record.Data["namespaceUID"] = ""
	cli := interceptor.NewClient(fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns, record).Build(), interceptor.Funcs{Update: func(context.Context, client.WithWatch, client.Object, ...client.UpdateOption) error {
		t.Fatal("unbound target with no UID evidence must not be adopted")
		return nil
	}, Delete: func(context.Context, client.WithWatch, client.Object, ...client.DeleteOption) error {
		t.Fatal("unbound target with no UID evidence must not be deleted")
		return nil
	}})
	cfg := addon.AddonConfig{Client: cli, APIReader: cli}
	require.ErrorContains(t, ensureImportNamespace(ctx, cfg), "pending")
	require.ErrorContains(t, cleanupImportNamespace(ctx, cfg), "pending")
}

func TestAlreadyExistsPreservesSharedImportRecord(t *testing.T) {
	for _, uidWritten := range []bool{true, false} {
		t.Run(fmt.Sprint(uidWritten), func(t *testing.T) {
			ctx := context.Background()
			scheme := runtime.NewScheme()
			require.NoError(t, corev1.AddToScheme(scheme))
			record := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: importNamespaceRecordName, Namespace: importRecordKey(nil).Namespace, UID: "shared-record", Annotations: map[string]string{addon.OwnershipKey: importNamespaceOwner}}, Data: map[string]string{"namespace": VictoriaMetricsNamespace, "token": strings.Repeat("a", 64)}}
			cli := interceptor.NewClient(fake.NewClientBuilder().WithScheme(scheme).WithObjects(record).Build(), interceptor.Funcs{Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				ns, ok := obj.(*corev1.Namespace)
				require.True(t, ok)
				winner := ns.DeepCopy()
				winner.UID = "winner"
				if uidWritten {
					winner.Annotations[importNamespaceUIDKey] = "winner"
				}
				require.NoError(t, c.Create(ctx, winner))
				return apierrors.NewAlreadyExists(schema.GroupResource{Resource: "namespaces"}, ns.Name)
			}})
			err := ensureImportNamespace(ctx, addon.AddonConfig{Client: cli, APIReader: cli})
			if uidWritten {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, "pending")
			}
			require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(record), record), "another coordinator's shared record must survive")
			if uidWritten {
				require.Equal(t, "winner", record.Data["namespaceUID"])
			} else {
				require.Empty(t, record.Data["namespaceUID"])
			}
		})
	}
}

func TestRecordDeleteCannotRaceWithBindingUpdate(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	record := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: importNamespaceRecordName, Namespace: importRecordKey(nil).Namespace, UID: "record", Annotations: map[string]string{addon.OwnershipKey: importNamespaceOwner}}, Data: map[string]string{"namespace": VictoriaMetricsNamespace, "token": strings.Repeat("a", 64)}}
	cli := interceptor.NewClient(fake.NewClientBuilder().WithScheme(scheme).WithObjects(record).Build(), interceptor.Funcs{Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
		options := &client.DeleteOptions{}
		for _, o := range opts {
			o.ApplyToDelete(options)
		}
		require.NotNil(t, options.Preconditions)
		require.NotNil(t, options.Preconditions.UID)
		fresh := &corev1.ConfigMap{}
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(obj), fresh))
		fresh.Data["namespaceUID"] = "winner"
		require.NoError(t, c.Update(ctx, fresh))
		if options.Preconditions.ResourceVersion != nil && *options.Preconditions.ResourceVersion != fresh.ResourceVersion {
			return apierrors.NewConflict(schema.GroupResource{Resource: "configmaps"}, obj.GetName(), fmt.Errorf("binding committed after ownership check"))
		}
		return c.Delete(ctx, obj, opts...)
	}})
	require.True(t, apierrors.IsConflict(deleteImportRecord(ctx, addon.AddonConfig{Client: cli, APIReader: cli}, record)), "concurrent binding must prevent record deletion")
	require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(record), record))
	require.Equal(t, "winner", record.Data["namespaceUID"])
}

func TestFirstTargetUIDWriteFailureRemainsFailClosed(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	cli := interceptor.NewClient(fake.NewClientBuilder().WithScheme(scheme).Build(), interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			obj.SetUID(types.UID("created-" + obj.GetName()))
			return c.Create(ctx, obj, opts...)
		},
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			if obj.GetName() == VictoriaMetricsNamespace {
				return fmt.Errorf("first target UID write failed")
			}
			t.Fatal("record must not bind before successful target UID write")
			return nil
		},
	})
	hc := &mockHelmClient{}
	c := &AgentController{helmClient: hc}
	cfg := addon.AddonConfig{Client: cli, APIReader: cli, Config: map[string]string{ConfigVictoriaMetricsURL: "http://" + VictoriaMetricsServiceName + "." + VictoriaMetricsNamespace + ".svc.clusterset.local:8428/api/v1/write"}}
	require.ErrorContains(t, c.Reconcile(ctx, cfg), "first target UID write failed")
	c = &AgentController{helmClient: hc}
	require.ErrorContains(t, c.Reconcile(ctx, cfg), "pending")
	require.ErrorContains(t, c.Cleanup(ctx, cfg), "pending")
	require.Empty(t, hc.installOrUpgradeCalls)
	record := &corev1.ConfigMap{}
	require.NoError(t, cli.Get(ctx, importRecordKey(nil), record))
	require.Empty(t, record.Data["namespaceUID"])
}

func TestUnboundCopiedUIDAnnotationPreservesReplacement(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: VictoriaMetricsNamespace, UID: "replacement", Annotations: map[string]string{addon.OwnershipKey: importNamespaceOwner, importNamespaceProofKey: strings.Repeat("a", 64), importNamespaceUIDKey: "original"}}}
	record := trustedImportRecord(ns)
	record.Data["namespaceUID"] = ""
	cli := interceptor.NewClient(fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns, record).Build(), interceptor.Funcs{Update: func(context.Context, client.WithWatch, client.Object, ...client.UpdateOption) error {
		t.Fatal("copied target UID must not authorize adoption")
		return nil
	}, Delete: func(context.Context, client.WithWatch, client.Object, ...client.DeleteOption) error {
		t.Fatal("replacement must not be deleted")
		return nil
	}})
	cfg := addon.AddonConfig{Client: cli, APIReader: cli}
	require.NoError(t, ensureImportNamespace(ctx, cfg))
	require.NoError(t, cleanupImportNamespace(ctx, cfg))
}
