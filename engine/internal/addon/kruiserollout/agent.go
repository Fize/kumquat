package kruiserollout

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/fize/kumquat/engine/internal/addon"
	storage "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	"github.com/fize/kumquat/engine/pkg/helm"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"
)

type ManagerController struct {
	helmClient        helm.HelmClient
	mu                sync.RWMutex
	lastConfig        map[string]string
	cleanupInProgress bool
}

func (c *ManagerController) SetHelmClient(hc helm.HelmClient) {
	c.helmClient = hc
}

func (c *ManagerController) getHelmClient(namespace string) (helm.HelmClient, error) {
	if c.helmClient != nil {
		return c.helmClient, nil
	}
	return helm.NewClientInCluster(namespace)
}

func (c *ManagerController) Reconcile(ctx context.Context, config addon.AddonConfig) error {
	if config.ClusterName != "" && config.Client != nil {
		reader := config.APIReader
		if reader == nil {
			reader = config.Client
		}
		var cluster storage.ManagedCluster
		if err := reader.Get(ctx, client.ObjectKey{Name: config.ClusterName}, &cluster); err != nil {
			return err
		}
		if cluster.Spec.ConnectionMode == storage.ClusterConnectionModeEdge {
			// Only Hub-mode consumers own the manager release. Inspect current
			// cluster state and namespace ownership on every retry, not memory.
			var clusters storage.ManagedClusterList
			if err := reader.List(ctx, &clusters); err != nil {
				return fmt.Errorf("list Hub provider consumers: %w", err)
			}
			for _, other := range clusters.Items {
				if other.Spec.ConnectionMode != storage.ClusterConnectionModeHub {
					continue
				}
				for _, a := range other.Spec.Addons {
					if a.Name == AddonName && a.Enabled {
						return nil
					}
				}
			}
			return c.Cleanup(ctx, config)
		}
	}

	if err := addon.EnsureOwnedNamespace(ctx, config, DefaultReleaseName, DefaultNamespace); err != nil {
		return err
	}
	if c.hasConfigChanged(config.Config) {
		c.mu.Lock()
		c.lastConfig = nil
		c.mu.Unlock()
	}

	chartURL, err := resolveChartURL(ChartConfig{
		URL:          config.Config[ConfigChartURL],
		RepoURL:      firstNonEmpty(config.Config[ConfigChartRepoURL], os.Getenv(EnvChartRepoURL), DefaultRepoURL),
		ChartName:    firstNonEmpty(config.Config[ConfigChartName], os.Getenv(EnvChartName), DefaultChartName),
		ChartVersion: firstNonEmpty(config.Config[ConfigChartVersion], os.Getenv(EnvChartVersion), DefaultVersion),
	})
	if err != nil {
		return fmt.Errorf("failed to resolve chart URL: %w", err)
	}

	helmClient, err := c.getHelmClient(DefaultNamespace)
	if err != nil {
		return fmt.Errorf("failed to create Helm client: %w", err)
	}

	// Set createNamespace=false so the chart does not create the namespace itself;
	// Helm's CreateNamespace=true will handle namespace creation with proper ownership labels.
	values := map[string]interface{}{
		"installation": map[string]interface{}{
			"namespace":       DefaultNamespace,
			"createNamespace": false,
		},
	}

	extraValues, err := loadValuesFromRef(ctx, config.Client, valuesRef{
		ConfigMapName: config.Config[ConfigValuesConfigMap],
		SecretName:    config.Config[ConfigValuesSecret],
		Namespace:     firstNonEmpty(config.Config[ConfigValuesNamespace], DefaultNamespace),
	})
	if err != nil {
		return fmt.Errorf("failed to load custom values: %w", err)
	}
	if extraValues != nil {
		values = mergeValues(values, extraValues)
	}

	_, err = helmClient.InstallOrUpgrade(DefaultReleaseName, chartURL, values)
	if err != nil {
		return fmt.Errorf("failed to install/upgrade kruise-rollout: %w", err)
	}

	c.mu.Lock()
	c.updateLastConfig(config.Config)
	c.cleanupInProgress = false
	c.mu.Unlock()

	return nil
}

func (c *ManagerController) hasConfigChanged(cfg map[string]string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	chartKeys := []string{
		ConfigChartURL,
		ConfigChartRepoURL,
		ConfigChartName,
		ConfigChartVersion,
		ConfigValuesConfigMap,
		ConfigValuesSecret,
		ConfigValuesNamespace,
	}

	if c.lastConfig == nil {
		c.lastConfig = make(map[string]string)
		for _, key := range chartKeys {
			c.lastConfig[key] = cfg[key]
		}
		return true
	}

	for _, key := range chartKeys {
		oldVal := c.lastConfig[key]
		newVal := cfg[key]
		if oldVal != newVal {
			return true
		}
	}

	return false
}

func (c *ManagerController) updateLastConfig(cfg map[string]string) {
	chartKeys := []string{
		ConfigChartURL,
		ConfigChartRepoURL,
		ConfigChartName,
		ConfigChartVersion,
		ConfigValuesConfigMap,
		ConfigValuesSecret,
		ConfigValuesNamespace,
	}

	if c.lastConfig == nil {
		c.lastConfig = make(map[string]string)
	}
	for _, key := range chartKeys {
		c.lastConfig[key] = cfg[key]
	}
}

type AgentController struct {
	helmClient        helm.HelmClient
	mu                sync.RWMutex
	lastConfig        map[string]string
	cleanupInProgress bool
}

func (c *AgentController) SetHelmClient(hc helm.HelmClient) {
	c.helmClient = hc
}

func (c *AgentController) getHelmClient(namespace string) (helm.HelmClient, error) {
	if c.helmClient != nil {
		return c.helmClient, nil
	}
	return helm.NewClientInCluster(namespace)
}

func (c *AgentController) Reconcile(ctx context.Context, config addon.AddonConfig) error {
	if err := addon.EnsureOwnedNamespace(ctx, config, DefaultReleaseName, DefaultNamespace); err != nil {
		return err
	}
	if c.hasConfigChanged(config.Config) {
		c.mu.Lock()
		c.lastConfig = nil
		c.mu.Unlock()
	}

	chartURL, err := resolveChartURL(ChartConfig{
		URL:          config.Config[ConfigChartURL],
		RepoURL:      firstNonEmpty(config.Config[ConfigChartRepoURL], os.Getenv(EnvChartRepoURL), DefaultRepoURL),
		ChartName:    firstNonEmpty(config.Config[ConfigChartName], os.Getenv(EnvChartName), DefaultChartName),
		ChartVersion: firstNonEmpty(config.Config[ConfigChartVersion], os.Getenv(EnvChartVersion), DefaultVersion),
	})
	if err != nil {
		return fmt.Errorf("failed to resolve chart URL: %w", err)
	}

	helmClient, err := c.getHelmClient(DefaultNamespace)
	if err != nil {
		return fmt.Errorf("failed to create Helm client: %w", err)
	}

	// Set createNamespace=false so the chart does not create the namespace itself;
	// Helm's CreateNamespace=true will handle namespace creation with proper ownership labels.
	values := map[string]interface{}{
		"installation": map[string]interface{}{
			"namespace":       DefaultNamespace,
			"createNamespace": false,
		},
	}

	extraValues, err := loadValuesFromRef(ctx, config.Client, valuesRef{
		ConfigMapName: config.Config[ConfigValuesConfigMap],
		SecretName:    config.Config[ConfigValuesSecret],
		Namespace:     firstNonEmpty(config.Config[ConfigValuesNamespace], DefaultNamespace),
	})
	if err != nil {
		return fmt.Errorf("failed to load custom values: %w", err)
	}
	if extraValues != nil {
		values = mergeValues(values, extraValues)
	}

	_, err = helmClient.InstallOrUpgrade(DefaultReleaseName, chartURL, values)
	if err != nil {
		return fmt.Errorf("failed to install/upgrade kruise-rollout: %w", err)
	}

	c.mu.Lock()
	c.updateLastConfig(config.Config)
	c.cleanupInProgress = false
	c.mu.Unlock()

	return nil
}

func (c *AgentController) hasConfigChanged(cfg map[string]string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	chartKeys := []string{
		ConfigChartURL,
		ConfigChartRepoURL,
		ConfigChartName,
		ConfigChartVersion,
		ConfigValuesConfigMap,
		ConfigValuesSecret,
		ConfigValuesNamespace,
	}

	if c.lastConfig == nil {
		c.lastConfig = make(map[string]string)
		for _, key := range chartKeys {
			c.lastConfig[key] = cfg[key]
		}
		return true
	}

	for _, key := range chartKeys {
		oldVal := c.lastConfig[key]
		newVal := cfg[key]
		if oldVal != newVal {
			return true
		}
	}

	return false
}

func (c *AgentController) updateLastConfig(cfg map[string]string) {
	chartKeys := []string{
		ConfigChartURL,
		ConfigChartRepoURL,
		ConfigChartName,
		ConfigChartVersion,
		ConfigValuesConfigMap,
		ConfigValuesSecret,
		ConfigValuesNamespace,
	}

	if c.lastConfig == nil {
		c.lastConfig = make(map[string]string)
	}
	for _, key := range chartKeys {
		c.lastConfig[key] = cfg[key]
	}
}

func resolveChartURL(cfg ChartConfig) (string, error) {
	if cfg.URL != "" {
		if !strings.HasPrefix(cfg.URL, "http://") && !strings.HasPrefix(cfg.URL, "https://") {
			return "", fmt.Errorf("chartURL must be a valid HTTP/HTTPS URL")
		}
		return cfg.URL, nil
	}

	if !strings.HasPrefix(cfg.RepoURL, "http://") && !strings.HasPrefix(cfg.RepoURL, "https://") {
		return "", fmt.Errorf("chart repo URL must be a valid HTTP/HTTPS URL")
	}
	if cfg.ChartName == "" {
		return "", fmt.Errorf("chart name must be set")
	}
	if cfg.ChartVersion == "" {
		cfg.ChartVersion = DefaultVersion
	}

	// For GitHub Releases format: https://github.com/owner/repo/releases/download/tag/chart-version.tgz
	releaseTag := fmt.Sprintf("%s-%s", cfg.ChartName, cfg.ChartVersion)
	return fmt.Sprintf("%s/%s/%s-%s.tgz", strings.TrimRight(cfg.RepoURL, "/"), releaseTag, cfg.ChartName, cfg.ChartVersion), nil
}

type valuesRef struct {
	ConfigMapName string
	SecretName    string
	Namespace     string
}

// loadValuesFromRef loads custom values from a ConfigMap or Secret
func loadValuesFromRef(ctx context.Context, c client.Client, ref valuesRef) (map[string]interface{}, error) {
	if ref.ConfigMapName != "" && ref.SecretName != "" {
		return nil, fmt.Errorf("only one of values ConfigMap or Secret can be specified")
	}
	if ref.ConfigMapName == "" && ref.SecretName == "" {
		return nil, nil
	}
	if ref.Namespace == "" {
		return nil, fmt.Errorf("values namespace must be set")
	}

	var raw []byte

	// Load from ConfigMap
	if ref.ConfigMapName != "" {
		cm := &corev1.ConfigMap{}
		if err := c.Get(ctx, client.ObjectKey{Name: ref.ConfigMapName, Namespace: ref.Namespace}, cm); err != nil {
			return nil, err
		}
		if v, ok := cm.Data["values.yaml"]; ok {
			raw = []byte(v)
		} else if v, ok := cm.Data["values"]; ok {
			raw = []byte(v)
		} else {
			return nil, fmt.Errorf("values ConfigMap must contain values.yaml or values")
		}
	}

	// Load from Secret
	if ref.SecretName != "" {
		secret := &corev1.Secret{}
		if err := c.Get(ctx, client.ObjectKey{Name: ref.SecretName, Namespace: ref.Namespace}, secret); err != nil {
			return nil, err
		}
		if v, ok := secret.Data["values.yaml"]; ok {
			raw = v
		} else if v, ok := secret.Data["values"]; ok {
			raw = v
		} else {
			return nil, fmt.Errorf("values Secret must contain values.yaml or values")
		}
	}

	var values map[string]interface{}
	if err := yaml.Unmarshal(raw, &values); err != nil {
		return nil, err
	}
	if values == nil {
		values = map[string]interface{}{}
	}
	return values, nil
}

// mergeValues recursively merges source values into destination
func mergeValues(dst, src map[string]interface{}) map[string]interface{} {
	if dst == nil {
		dst = map[string]interface{}{}
	}
	for k, v := range src {
		if srcMap, ok := v.(map[string]interface{}); ok {
			if dstMap, ok := dst[k].(map[string]interface{}); ok {
				dst[k] = mergeValues(dstMap, srcMap)
				continue
			}
		}
		dst[k] = v
	}
	return dst
}

// firstNonEmpty returns the first non-empty string from the provided values
func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func (c *ManagerController) Cleanup(ctx context.Context, config addon.AddonConfig) error {
	c.mu.Lock()
	c.cleanupInProgress = true
	c.mu.Unlock()
	hc, err := c.getHelmClient(DefaultNamespace)
	cleanupErr := addon.CleanupHelmRelease(ctx, config, hc, "kruise-rollout", DefaultNamespace)
	if err != nil {
		return fmt.Errorf("create cleanup Helm client: %w; cleanup: %v", err, cleanupErr)
	}
	if cleanupErr != nil {
		return cleanupErr
	}
	c.mu.Lock()
	c.lastConfig = nil
	c.cleanupInProgress = false
	c.mu.Unlock()
	return nil
}

func (c *AgentController) Cleanup(ctx context.Context, config addon.AddonConfig) error {
	c.mu.Lock()
	c.cleanupInProgress = true
	c.mu.Unlock()
	hc, err := c.getHelmClient(DefaultNamespace)
	cleanupErr := addon.CleanupHelmRelease(ctx, config, hc, "kruise-rollout", DefaultNamespace)
	if err != nil {
		return fmt.Errorf("create cleanup Helm client: %w; cleanup: %v", err, cleanupErr)
	}
	if cleanupErr != nil {
		return cleanupErr
	}
	c.mu.Lock()
	c.lastConfig = nil
	c.cleanupInProgress = false
	c.mu.Unlock()
	return nil
}
