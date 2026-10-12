package victoriametrics

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/fize/kumquat/engine/internal/addon"
	storagev1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	"github.com/fize/kumquat/engine/pkg/helm"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"
)

const (
	AddonName = "victoriametrics"

	// Namespace for VictoriaMetrics components
	VictoriaMetricsNamespace = "victoriametrics"
	VmAgentNamespace         = "vm-agent"

	// Default chart configuration - use GitHub Releases for direct tgz download
	defaultVMChartRepoURL = "https://github.com/VictoriaMetrics/helm-charts/releases/download"
	defaultVMChartName    = "victoria-metrics-single"
	defaultVMChartVersion = "0.35.0"

	defaultVmAgentChartRepoURL = "https://github.com/VictoriaMetrics/helm-charts/releases/download"
	defaultVmAgentChartName    = "victoria-metrics-agent"
	defaultVmAgentChartVersion = "0.36.0"

	// Service names
	VictoriaMetricsServiceName = "victoria-metrics-victoria-metrics-single-server"

	// Environment variables for custom charts
	EnvVMChartURL      = "CHART_VICTORIAMETRICS_URL"
	EnvVmAgentChartURL = "CHART_VMAGENT_URL"

	// Config keys for VictoriaMetrics chart
	ConfigVMChartURL        = "vmChartURL"
	ConfigVMChartRepoURL    = "vmChartRepoURL"
	ConfigVMChartName       = "vmChartName"
	ConfigVMChartVersion    = "vmChartVersion"
	ConfigVMValuesConfigMap = "vmValuesConfigMap"
	ConfigVMValuesSecret    = "vmValuesSecret"
	ConfigVMValuesNamespace = "vmValuesNamespace"

	// Config keys for vmagent chart
	ConfigVmAgentChartURL        = "vmAgentChartURL"
	ConfigVmAgentChartRepoURL    = "vmAgentChartRepoURL"
	ConfigVmAgentChartName       = "vmAgentChartName"
	ConfigVmAgentChartVersion    = "vmAgentChartVersion"
	ConfigVmAgentValuesConfigMap = "vmAgentValuesConfigMap"
	ConfigVmAgentValuesSecret    = "vmAgentValuesSecret"
	ConfigVmAgentValuesNamespace = "vmAgentValuesNamespace"

	// Config keys for storage
	ConfigVMStorageClass      = "vmStorageClass"
	ConfigVMStorageSize       = "vmStorageSize"
	ConfigVmAgentStorageClass = "vmAgentStorageClass"
	ConfigVmAgentStorageSize  = "vmAgentStorageSize"

	// Config keys for connection
	ConfigVictoriaMetricsURL = "victoriametricsURL"
)

var vmChartKeys = []string{
	ConfigVMChartURL,
	ConfigVMChartRepoURL,
	ConfigVMChartName,
	ConfigVMChartVersion,
	ConfigVMValuesConfigMap,
	ConfigVMValuesSecret,
	ConfigVMValuesNamespace,
}

var vmAgentChartKeys = []string{
	ConfigVmAgentChartURL,
	ConfigVmAgentChartRepoURL,
	ConfigVmAgentChartName,
	ConfigVmAgentChartVersion,
	ConfigVmAgentValuesConfigMap,
	ConfigVmAgentValuesSecret,
	ConfigVmAgentValuesNamespace,
}

func init() {
	addon.Register(&VictoriaMetricsAddon{})
}

type VictoriaMetricsAddon struct{}

func (a *VictoriaMetricsAddon) Name() string {
	return AddonName
}

func (a *VictoriaMetricsAddon) ManagerController(mgr ctrl.Manager) (addon.AddonController, error) {
	return &ManagerController{
		mgrClient: mgr.GetClient(),
	}, nil
}

func (a *VictoriaMetricsAddon) AgentController(mgr ctrl.Manager) (addon.AddonController, error) {
	return &AgentController{}, nil
}

func (a *VictoriaMetricsAddon) Manifests() []runtime.Object {
	return []runtime.Object{}
}

type ManagerController struct {
	mgrClient         client.Client
	helmClient        helm.HelmClient
	mu                sync.RWMutex
	lastVMConfig      map[string]string
	cleanupInProgress bool
}

func (c *ManagerController) SetHelmClient(hc helm.HelmClient) {
	c.helmClient = hc
}

func (c *ManagerController) getHelmClient(namespace string) (helm.HelmClient, error) {
	if c.helmClient != nil {
		return c.helmClient, nil
	}
	return helm.NewClient(namespace)
}

func (c *ManagerController) Reconcile(ctx context.Context, config addon.AddonConfig) error {
	cluster, index, err := currentVMAddon(ctx, config)
	if err != nil {
		return err
	}
	config.Config = cluster.Spec.Addons[index].Config

	if err := addon.EnsureOwnedNamespace(ctx, config, "victoria-metrics", VictoriaMetricsNamespace); err != nil {
		return err
	}
	c.mu.Lock()
	shouldUpdate := c.cleanupInProgress || c.shouldUpdateVM(config.Config)
	c.mu.Unlock()

	if shouldUpdate {
		if err := c.ensureVictoriaMetrics(ctx, config); err != nil {
			return fmt.Errorf("failed to ensure VictoriaMetrics: %v", err)
		}

		c.mu.Lock()
		c.updateLastVMConfig(config.Config)
		c.mu.Unlock()
	}

	vmURL, err := c.resolveVictoriaMetricsURL(ctx, config, cluster)
	if err != nil {
		return fmt.Errorf("failed to get VictoriaMetrics URL: %w", err)
	}

	if config.Config[ConfigVictoriaMetricsURL] != vmURL {
		if config.Client == nil {
			return fmt.Errorf("ManagedCluster writer unavailable")
		}
		if cluster.Spec.Addons[index].Config == nil {
			cluster.Spec.Addons[index].Config = make(map[string]string)
		}
		cluster.Spec.Addons[index].Config[ConfigVictoriaMetricsURL] = vmURL
		if err := config.Client.Update(ctx, cluster); err != nil {
			return err
		}
	}

	c.mu.Lock()
	c.cleanupInProgress = false
	c.mu.Unlock()
	return nil
}

func (c *ManagerController) shouldUpdateVM(cfg map[string]string) bool {
	if c.lastVMConfig == nil {
		return true
	}

	for _, key := range vmChartKeys {
		oldVal := c.lastVMConfig[key]
		newVal := cfg[key]
		if oldVal != newVal {
			return true
		}
	}

	return false
}

func (c *ManagerController) updateLastVMConfig(cfg map[string]string) {
	if c.lastVMConfig == nil {
		c.lastVMConfig = make(map[string]string)
	}
	for _, key := range vmChartKeys {
		c.lastVMConfig[key] = cfg[key]
	}
}

func (c *ManagerController) ensureVictoriaMetrics(ctx context.Context, config addon.AddonConfig) error {
	chartURL, err := resolveChartURL(chartURLConfig{
		URL:          config.Config[ConfigVMChartURL],
		RepoURL:      firstNonEmpty(config.Config[ConfigVMChartRepoURL], os.Getenv(EnvVMChartURL), defaultVMChartRepoURL),
		ChartName:    firstNonEmpty(config.Config[ConfigVMChartName], defaultVMChartName),
		ChartVersion: firstNonEmpty(config.Config[ConfigVMChartVersion], defaultVMChartVersion),
	})
	if err != nil {
		return err
	}

	helmClient, err := c.getHelmClient(VictoriaMetricsNamespace)
	if err != nil {
		return err
	}

	values := map[string]interface{}{
		"server": map[string]interface{}{
			"service": map[string]interface{}{
				"type": "ClusterIP",
			},
		},
	}

	if storageClass := config.Config[ConfigVMStorageClass]; storageClass != "" {
		values["server"].(map[string]interface{})["persistentVolume"] = map[string]interface{}{
			"enabled":          true,
			"storageClassName": storageClass,
			"size":             firstNonEmpty(config.Config[ConfigVMStorageSize], "16Gi"),
		}
	} else {
		values["server"].(map[string]interface{})["persistentVolume"] = map[string]interface{}{
			"enabled": false,
		}
	}

	extraValues, err := loadValuesFromRef(ctx, config.Client, valuesRef{
		ConfigMapName: config.Config[ConfigVMValuesConfigMap],
		SecretName:    config.Config[ConfigVMValuesSecret],
		Namespace:     firstNonEmpty(config.Config[ConfigVMValuesNamespace], VictoriaMetricsNamespace),
	})
	if err != nil {
		return err
	}
	if extraValues != nil {
		values = mergeValues(values, extraValues)
	}

	_, err = helmClient.InstallOrUpgrade("victoria-metrics", chartURL, values)
	if err != nil {
		return fmt.Errorf("failed to install VictoriaMetrics: %v", err)
	}

	return nil
}

func currentVMAddon(ctx context.Context, config addon.AddonConfig) (*storagev1alpha1.ManagedCluster, int, error) {
	reader := config.APIReader
	if reader == nil {
		reader = config.Client
	}
	if reader == nil {
		return nil, -1, fmt.Errorf("ManagedCluster reader unavailable")
	}
	cluster := &storagev1alpha1.ManagedCluster{}
	if err := reader.Get(ctx, client.ObjectKey{Name: config.ClusterName}, cluster); err != nil {
		return nil, -1, fmt.Errorf("read current ManagedCluster: %w", err)
	}
	for i, a := range cluster.Spec.Addons {
		if a.Name == AddonName && a.Enabled {
			return cluster, i, nil
		}
	}
	return nil, -1, fmt.Errorf("%w: VictoriaMetrics addon is removed or disabled", addon.ErrPrerequisitesNotMet)
}
func (c *ManagerController) getVictoriaMetricsURL(ctx context.Context, config addon.AddonConfig) (string, error) {
	cluster, index, err := currentVMAddon(ctx, config)
	if err != nil {
		return "", err
	}
	config.Config = cluster.Spec.Addons[index].Config
	return c.resolveVictoriaMetricsURL(ctx, config, cluster)
}
func (c *ManagerController) resolveVictoriaMetricsURL(ctx context.Context, config addon.AddonConfig, cluster *storagev1alpha1.ManagedCluster) (string, error) {
	reader := config.APIReader
	if reader == nil {
		reader = config.Client
	}

	// Construct the service URL
	// Format: http://<service-name>.<namespace>.svc.cluster.local:<port>
	serviceName := VictoriaMetricsServiceName
	namespace := VictoriaMetricsNamespace
	port := 8428 // Default VictoriaMetrics port

	// Allow override from config
	localURL := fmt.Sprintf("http://%s.%s.svc.cluster.local:%d", serviceName, namespace, port)
	clustersetURL := fmt.Sprintf("http://%s.%s.svc.clusterset.local:%d", serviceName, namespace, port)
	if url := config.Config[ConfigVictoriaMetricsURL]; url != "" && url != localURL && url != clustersetURL {
		return url, nil
	}

	if cluster.Spec.ConnectionMode == storagev1alpha1.ClusterConnectionModeEdge {
		enabled := false
		for _, a := range cluster.Spec.Addons {
			if a.Name == "mcs-lighthouse" && a.Enabled {
				enabled = true
			}
		}
		if !enabled {
			return "", fmt.Errorf("%w: Edge auto VictoriaMetrics URL requires mcs-lighthouse", addon.ErrPrerequisitesNotMet)
		}
	}
	// Verify service exists
	svc := &corev1.Service{}
	err := reader.Get(ctx, types.NamespacedName{
		Name:      serviceName,
		Namespace: namespace,
	}, svc)
	if err != nil {
		return "", fmt.Errorf("VictoriaMetrics service not found: %w", err)
	}

	if cluster.Spec.ConnectionMode == storagev1alpha1.ClusterConnectionModeEdge {
		export := &unstructured.Unstructured{}
		export.SetGroupVersionKind(schema.GroupVersionKind{Group: "multicluster.x-k8s.io", Version: "v1alpha1", Kind: "ServiceExport"})
		export.SetName(serviceName)
		export.SetNamespace(namespace)
		if err := reader.Get(ctx, client.ObjectKeyFromObject(export), export); apierrors.IsNotFound(err) {
			if config.Client == nil {
				return "", fmt.Errorf("ServiceExport writer unavailable")
			}
			if err := config.Client.Create(ctx, export); err != nil && !apierrors.IsAlreadyExists(err) {
				if meta.IsNoMatchError(err) {
					return "", fmt.Errorf("%w: ServiceExport CRD unavailable: %v", addon.ErrPrerequisitesNotMet, err)
				}
				return "", fmt.Errorf("create VictoriaMetrics ServiceExport: %w", err)
			}
			return "", fmt.Errorf("%w: VictoriaMetrics ServiceExport created; waiting for Valid=True and Ready=True", addon.ErrPrerequisitesNotMet)
		} else if err != nil {
			if meta.IsNoMatchError(err) {
				return "", fmt.Errorf("%w: ServiceExport CRD unavailable: %v", addon.ErrPrerequisitesNotMet, err)
			}
			return "", fmt.Errorf("read VictoriaMetrics ServiceExport: %w", err)
		}
		conditions, _, err := unstructured.NestedSlice(export.Object, "status", "conditions")
		if err != nil {
			return "", fmt.Errorf("read ServiceExport conditions: %w", err)
		}
		valid, ready := false, false
		for _, item := range conditions {
			condition, ok := item.(map[string]interface{})
			if !ok {
				continue
			}
			if condition["type"] == "Valid" {
				valid = condition["status"] == "True"
			}
			if condition["type"] == "Ready" {
				ready = condition["status"] == "True"
			}
		}
		if valid && ready {
			return fmt.Sprintf("http://%s.%s.svc.clusterset.local:%d", serviceName, namespace, port), nil
		}
		return "", fmt.Errorf("%w: VictoriaMetrics ServiceExport requires Valid=True and Ready=True", addon.ErrPrerequisitesNotMet)
	}
	// Construct internal DNS name
	vmURL := fmt.Sprintf("http://%s.%s.svc.cluster.local:%d", serviceName, namespace, port)
	return vmURL, nil
}

type AgentController struct {
	helmClient        helm.HelmClient
	mu                sync.RWMutex
	lastVmAgentConfig map[string]string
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
	vmURL := config.Config[ConfigVictoriaMetricsURL]

	if vmURL == "" {
		return fmt.Errorf("%w: victoriametricsURL not configured", addon.ErrPrerequisitesNotMet)
	}

	if err := addon.EnsureOwnedNamespace(ctx, config, "vm-agent", VmAgentNamespace); err != nil {
		return err
	}
	if c.hasVmAgentConfigChanged(config.Config) {
		c.mu.Lock()
		c.lastVmAgentConfig = nil
		c.mu.Unlock()
	}

	chartURL, err := resolveChartURL(chartURLConfig{
		URL:          config.Config[ConfigVmAgentChartURL],
		RepoURL:      firstNonEmpty(config.Config[ConfigVmAgentChartRepoURL], os.Getenv(EnvVmAgentChartURL), defaultVmAgentChartRepoURL),
		ChartName:    firstNonEmpty(config.Config[ConfigVmAgentChartName], defaultVmAgentChartName),
		ChartVersion: firstNonEmpty(config.Config[ConfigVmAgentChartVersion], defaultVmAgentChartVersion),
	})
	if err != nil {
		return err
	}

	helmClient, err := c.getHelmClient(VmAgentNamespace)
	if err != nil {
		return err
	}

	// Configure vmagent to scrape local cluster and send to VictoriaMetrics
	// remoteWrite must be a list of objects for the Helm chart
	values := map[string]interface{}{
		"remoteWrite": []interface{}{
			map[string]interface{}{
				"url": vmURL + "/api/v1/write",
			},
		},
		"service": map[string]interface{}{
			"type": "ClusterIP",
		},
	}

	if storageClass := config.Config[ConfigVmAgentStorageClass]; storageClass != "" {
		values["persistentVolume"] = map[string]interface{}{
			"enabled":          true,
			"storageClassName": storageClass,
			"size":             firstNonEmpty(config.Config[ConfigVmAgentStorageSize], "10Gi"),
		}
	} else {
		values["persistentVolume"] = map[string]interface{}{
			"enabled": false,
		}
	}

	extraValues, err := loadValuesFromRef(ctx, config.Client, valuesRef{
		ConfigMapName: config.Config[ConfigVmAgentValuesConfigMap],
		SecretName:    config.Config[ConfigVmAgentValuesSecret],
		Namespace:     firstNonEmpty(config.Config[ConfigVmAgentValuesNamespace], VmAgentNamespace),
	})
	if err != nil {
		return err
	}
	if extraValues != nil {
		values = mergeValues(values, extraValues)
	}

	_, err = helmClient.InstallOrUpgrade("vm-agent", chartURL, values)
	if err != nil {
		return fmt.Errorf("failed to install vmagent: %v", err)
	}

	c.mu.Lock()
	c.cleanupInProgress = false
	c.mu.Unlock()
	return nil
}

func (c *AgentController) hasVmAgentConfigChanged(cfg map[string]string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.lastVmAgentConfig == nil {
		c.lastVmAgentConfig = make(map[string]string)
		for _, key := range vmAgentChartKeys {
			c.lastVmAgentConfig[key] = cfg[key]
		}
		c.lastVmAgentConfig[ConfigVictoriaMetricsURL] = cfg[ConfigVictoriaMetricsURL]
		return true
	}

	allKeys := append(vmAgentChartKeys, ConfigVictoriaMetricsURL)
	for _, key := range allKeys {
		oldVal := c.lastVmAgentConfig[key]
		newVal := cfg[key]
		if oldVal != newVal {
			c.lastVmAgentConfig[key] = newVal
			return true
		}
	}

	return false
}

// Helper types and functions

type chartURLConfig struct {
	URL          string
	RepoURL      string
	ChartName    string
	ChartVersion string
}

type valuesRef struct {
	ConfigMapName string
	SecretName    string
	Namespace     string
}

func resolveChartURL(cfg chartURLConfig) (string, error) {
	// If full URL is provided, use it
	if cfg.URL != "" {
		return cfg.URL, nil
	}

	// Otherwise construct from repo URL, chart name, and version
	if cfg.RepoURL == "" {
		return "", fmt.Errorf("chart repo URL must be set")
	}
	if cfg.ChartName == "" {
		return "", fmt.Errorf("chart name must be set")
	}
	if cfg.ChartVersion == "" {
		cfg.ChartVersion = "*"
	}

	// Construct chart URL using GitHub Releases format:
	// <repo-url>/<chart-name>-<version>/<chart-name>-<version>.tgz
	// Example: https://github.com/VictoriaMetrics/helm-charts/releases/download/victoria-metrics-single-0.35.0/victoria-metrics-single-0.35.0.tgz
	releaseTag := fmt.Sprintf("%s-%s", cfg.ChartName, cfg.ChartVersion)
	return fmt.Sprintf("%s/%s/%s-%s.tgz", strings.TrimRight(cfg.RepoURL, "/"), releaseTag, cfg.ChartName, cfg.ChartVersion), nil
}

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
	if ref.ConfigMapName != "" {
		cm := &corev1.ConfigMap{}
		if err := c.Get(ctx, types.NamespacedName{Name: ref.ConfigMapName, Namespace: ref.Namespace}, cm); err != nil {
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

	if ref.SecretName != "" {
		secret := &corev1.Secret{}
		if err := c.Get(ctx, types.NamespacedName{Name: ref.SecretName, Namespace: ref.Namespace}, secret); err != nil {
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
	hc, err := c.getHelmClient(VictoriaMetricsNamespace)
	cleanupErr := addon.CleanupHelmRelease(ctx, config, hc, "victoria-metrics", VictoriaMetricsNamespace)
	if err != nil {
		return fmt.Errorf("create cleanup Helm client: %w; cleanup: %v", err, cleanupErr)
	}
	if cleanupErr != nil {
		return cleanupErr
	}
	c.mu.Lock()
	c.lastVMConfig = nil
	c.cleanupInProgress = false
	c.mu.Unlock()
	return nil
}

func (c *AgentController) Cleanup(ctx context.Context, config addon.AddonConfig) error {
	c.mu.Lock()
	c.cleanupInProgress = true
	c.mu.Unlock()
	hc, err := c.getHelmClient(VmAgentNamespace)
	cleanupErr := addon.CleanupHelmRelease(ctx, config, hc, "vm-agent", VmAgentNamespace)
	if err != nil {
		return fmt.Errorf("create cleanup Helm client: %w; cleanup: %v", err, cleanupErr)
	}
	if cleanupErr != nil {
		return cleanupErr
	}
	c.mu.Lock()
	c.lastVmAgentConfig = nil
	c.cleanupInProgress = false
	c.mu.Unlock()
	return nil
}
