package helm

import (
	"helm.sh/helm/v3/pkg/release"
)

type MockClient struct {
	InstallOrUpgradeFn func(releaseName string, chartPath string, values map[string]interface{}) (*release.Release, error)
	UninstallFn        func(releaseName string) error

	InstallOrUpgradeCalls []InstallOrUpgradeCall
	UninstallCalls        []string
}

type InstallOrUpgradeCall struct {
	ReleaseName string
	ChartPath   string
	Values      map[string]interface{}
}

var _ HelmClient = (*MockClient)(nil)

func NewMockClient() *MockClient {
	return &MockClient{
		InstallOrUpgradeFn: func(releaseName string, chartPath string, values map[string]interface{}) (*release.Release, error) {
			return &release.Release{
				Name:      releaseName,
				Namespace: "default",
				Version:   1,
				Info: &release.Info{
					Status: release.StatusDeployed,
				},
			}, nil
		},
		UninstallFn: func(releaseName string) error {
			return nil
		},
		InstallOrUpgradeCalls: []InstallOrUpgradeCall{},
		UninstallCalls:        []string{},
	}
}

func (m *MockClient) InstallOrUpgrade(releaseName string, chartPath string, values map[string]interface{}) (*release.Release, error) {
	m.InstallOrUpgradeCalls = append(m.InstallOrUpgradeCalls, InstallOrUpgradeCall{
		ReleaseName: releaseName,
		ChartPath:   chartPath,
		Values:      values,
	})
	if m.InstallOrUpgradeFn != nil {
		return m.InstallOrUpgradeFn(releaseName, chartPath, values)
	}
	return nil, nil
}

func (m *MockClient) Uninstall(releaseName string) error {
	m.UninstallCalls = append(m.UninstallCalls, releaseName)
	if m.UninstallFn != nil {
		return m.UninstallFn(releaseName)
	}
	return nil
}
