package helm

import (
	stderrors "errors"
	"fmt"
	"os"
	"strings"
	"time"

	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/cli"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage/driver"
)

type HelmClient interface {
	InstallOrUpgrade(releaseName string, chartPath string, values map[string]interface{}) (*release.Release, error)
	Uninstall(releaseName string) error
}

type Client struct {
	settings *cli.EnvSettings
	cfg      *action.Configuration
	ns       string
}

var _ HelmClient = (*Client)(nil)

func NewClient(namespace string) (*Client, error) {
	settings := cli.New()
	settings.SetNamespace(namespace)
	cfg := new(action.Configuration)

	if err := cfg.Init(settings.RESTClientGetter(), namespace, os.Getenv("HELM_DRIVER"), func(format string, v ...interface{}) {
	}); err != nil {
		return nil, err
	}

	return &Client{
		settings: settings,
		cfg:      cfg,
		ns:       namespace,
	}, nil
}

func NewClientInCluster(namespace string) (*Client, error) {
	return NewClient(namespace)
}

func (c *Client) InstallOrUpgrade(releaseName string, chartPath string, values map[string]interface{}) (*release.Release, error) {
	resolvedChartPath, err := c.resolveChartPath(chartPath)
	if err != nil {
		return nil, err
	}

	histClient := action.NewHistory(c.cfg)
	histClient.Max = 1
	if _, err := histClient.Run(releaseName); err == nil {
		client := action.NewUpgrade(c.cfg)
		client.Namespace = c.ns
		client.ReuseValues = false
		client.Wait = true
		client.Timeout = 10 * time.Minute

		ch, err := loader.Load(resolvedChartPath)
		if err != nil {
			return nil, err
		}

		rel, err := client.Run(releaseName, ch, values)
		if err != nil && strings.Contains(err.Error(), "another operation (install/upgrade/rollback) is in progress") {
			// Release is in pending state; uninstall and retry as fresh install.
			if uninstallErr := c.uninstallPendingRelease(releaseName); uninstallErr != nil {
				return nil, uninstallErr
			}
			instClient := action.NewInstall(c.cfg)
			instClient.ReleaseName = releaseName
			instClient.Namespace = c.ns
			instClient.CreateNamespace = true
			instClient.Wait = true
			instClient.Timeout = 10 * time.Minute
			ch2, _ := loader.Load(resolvedChartPath)
			return instClient.Run(ch2, values)
		}
		return rel, err
	}

	client := action.NewInstall(c.cfg)
	client.ReleaseName = releaseName
	client.Namespace = c.ns
	client.CreateNamespace = true
	client.Wait = true
	client.Timeout = 10 * time.Minute

	ch, err := loader.Load(resolvedChartPath)
	if err != nil {
		return nil, err
	}

	rel, err := client.Run(ch, values)
	if err != nil && strings.Contains(err.Error(), "another operation (install/upgrade/rollback) is in progress") {
		// Release is in pending state; uninstall and retry.
		if uninstallErr := c.uninstallPendingRelease(releaseName); uninstallErr != nil {
			return nil, uninstallErr
		}
		client2 := action.NewInstall(c.cfg)
		client2.ReleaseName = releaseName
		client2.Namespace = c.ns
		client2.CreateNamespace = true
		client2.Wait = true
		client2.Timeout = 10 * time.Minute
		ch2, _ := loader.Load(resolvedChartPath)
		return client2.Run(ch2, values)
	}
	return rel, err
}

func (c *Client) uninstallPendingRelease(releaseName string) error {
	uninstallClient := action.NewUninstall(c.cfg)
	uninstallClient.Timeout = 2 * time.Minute
	_, uninstallErr := uninstallClient.Run(releaseName)
	if uninstallErr != nil && !strings.Contains(uninstallErr.Error(), "not found") {
		return fmt.Errorf("failed to uninstall pending release %s: %w", releaseName, uninstallErr)
	}
	time.Sleep(2 * time.Second)
	return nil
}

func (c *Client) resolveChartPath(chartPath string) (string, error) {
	chartPathOptions := action.ChartPathOptions{}
	return chartPathOptions.LocateChart(chartPath, c.settings)
}

func (c *Client) Uninstall(releaseName string) error {
	client := action.NewUninstall(c.cfg)
	_, err := client.Run(releaseName)
	if stderrors.Is(err, driver.ErrReleaseNotFound) {
		return nil
	}
	return err
}
