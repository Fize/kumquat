package helm

import (
	"fmt"
	"io"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/action"
	kubefake "helm.sh/helm/v3/pkg/kube/fake"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage"
	"helm.sh/helm/v3/pkg/storage/driver"
)

type unavailableKubeClient struct{ kubefake.PrintingKubeClient }

func (*unavailableKubeClient) IsReachable() error { return fmt.Errorf("cluster unreachable") }

func TestUninstallIsIdempotentWithoutHidingOtherErrors(t *testing.T) {
	c := &Client{cfg: &action.Configuration{
		Releases: storage.Init(driver.NewMemory()), KubeClient: &kubefake.PrintingKubeClient{Out: io.Discard},
		Log: func(string, ...interface{}) {},
	}}
	require.NoError(t, c.Uninstall("missing-release"))
	c.cfg.KubeClient = &unavailableKubeClient{}
	require.ErrorContains(t, c.Uninstall("missing-release"), "cluster unreachable")
}

// mockHelmClient is a mock implementation of HelmClient for testing.
type mockHelmClient struct {
	installOrUpgradeErr error
	uninstallErr        error
	lastReleaseName     string
	lastChartPath       string
	lastValues          map[string]interface{}
}

// InstallOrUpgrade mocks the Helm install or upgrade operation.
func (m *mockHelmClient) InstallOrUpgrade(releaseName string, chartPath string, values map[string]interface{}) (*release.Release, error) {
	m.lastReleaseName = releaseName
	m.lastChartPath = chartPath
	m.lastValues = values
	return &release.Release{
		Name:      releaseName,
		Namespace: "default",
	}, m.installOrUpgradeErr
}

// Uninstall mocks the Helm uninstall operation.
func (m *mockHelmClient) Uninstall(releaseName string) error {
	m.lastReleaseName = releaseName
	return m.uninstallErr
}

// TestHelmClientInterface verifies that mockHelmClient implements HelmClient.
func TestHelmClientInterface(t *testing.T) {
	var _ HelmClient = &mockHelmClient{}
	t.Log("mockHelmClient correctly implements HelmClient interface")
}

// TestMockHelmClient verifies that our mock works as expected.
func TestMockHelmClient(t *testing.T) {
	mock := &mockHelmClient{
		installOrUpgradeErr: nil,
		uninstallErr:        nil,
	}

	// Test InstallOrUpgrade
	rel, err := mock.InstallOrUpgrade("test-release", "test-chart", map[string]interface{}{"key": "value"})
	if err != nil {
		t.Errorf("Expected no error, got %v", err)
	}
	if rel == nil {
		t.Errorf("Expected non-nil release")
	}
	if mock.lastReleaseName != "test-release" {
		t.Errorf("Expected lastReleaseName=test-release, got %s", mock.lastReleaseName)
	}

	// Test Uninstall
	err = mock.Uninstall("test-release")
	if err != nil {
		t.Errorf("Expected no error, got %v", err)
	}
	if mock.lastReleaseName != "test-release" {
		t.Errorf("Expected lastReleaseName=test-release, got %s", mock.lastReleaseName)
	}
}

// Note: More comprehensive tests for InstallOrUpgrade would require:
// 1. Mocking Helm's action.Configuration
// 2. Creating test chart files
// 3. Setting up a test Kubernetes environment
// These are better suited for integration tests rather than unit tests.

func TestNewClientPinsSettingsNamespaceBeforeConfigurationInit(t *testing.T) {
	kubeconfig := t.TempDir() + "/config"
	require.NoError(t, os.WriteFile(kubeconfig, []byte(`apiVersion: v1
kind: Config
current-context: test
clusters:
- name: test
  cluster: {server: "https://127.0.0.1:1"}
contexts:
- name: test
  context: {cluster: test, namespace: kumquat-system}
users: []
`), 0600))
	t.Setenv("KUBECONFIG", kubeconfig)
	t.Setenv("HELM_NAMESPACE", "kumquat-system")
	t.Setenv("HELM_DRIVER", "memory")
	for _, namespace := range []string{"submariner-operator", "victoriametrics"} {
		t.Run(namespace, func(t *testing.T) {
			c, err := NewClient(namespace)
			require.NoError(t, err)
			require.Equal(t, namespace, c.settings.Namespace())
			actual, _, err := c.settings.RESTClientGetter().ToRawKubeConfigLoader().Namespace()
			require.NoError(t, err)
			require.Equal(t, namespace, actual)
			require.Equal(t, namespace, c.ns)
		})
	}
}
