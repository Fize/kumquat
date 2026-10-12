package mcs

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync"

	"github.com/fize/kumquat/engine/internal/addon"
	storagev1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	"github.com/fize/kumquat/engine/pkg/constants"
	"github.com/fize/kumquat/engine/pkg/helm"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	utilerrors "k8s.io/apimachinery/pkg/util/errors"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"
)

const (
	AddonName        = "mcs-lighthouse"
	BrokerNamespace  = "submariner-k8s-broker"
	BrokerSecretName = "submariner-k8s-broker-client-token" // Secret created by broker chart

	// Env vars for chart URLs and metadata (version is optional, defaults to latest)
	EnvBrokerChart     = "CHART_SUBMARINER_BROKER"
	EnvSubmarinerChart = "CHART_SUBMARINER"

	EnvBrokerChartName    = "CHART_SUBMARINER_BROKER_NAME"
	EnvBrokerChartVersion = "CHART_SUBMARINER_BROKER_VERSION" // Optional: if not set, uses latest (*)
	EnvSubmarinerName     = "CHART_SUBMARINER_NAME"
	EnvSubmarinerVersion  = "CHART_SUBMARINER_VERSION" // Optional: if not set, uses latest (*)

	defaultRepoURL                = "https://submariner-io.github.io/submariner-charts/charts"
	defaultBrokerChartName        = "submariner-k8s-broker"
	defaultBrokerChartVersion     = "0.23.0-m0"
	defaultSubmarinerChartName    = "submariner-operator"
	defaultSubmarinerChartVersion = "0.23.0-m0"

	ConfigBrokerChartURL        = "brokerChartURL"
	ConfigBrokerChartRepoURL    = "brokerChartRepoURL"
	ConfigBrokerChartName       = "brokerChartName"
	ConfigBrokerChartVersion    = "brokerChartVersion"
	ConfigBrokerValuesConfigMap = "brokerValuesConfigMap"
	ConfigBrokerValuesSecret    = "brokerValuesSecret"
	ConfigBrokerValuesNamespace = "brokerValuesNamespace"

	ConfigSubmarinerChartURL        = "submarinerChartURL"
	ConfigSubmarinerChartRepoURL    = "submarinerChartRepoURL"
	ConfigSubmarinerChartName       = "submarinerChartName"
	ConfigSubmarinerChartVersion    = "submarinerChartVersion"
	ConfigSubmarinerValuesConfigMap = "submarinerValuesConfigMap"
	ConfigSubmarinerValuesSecret    = "submarinerValuesSecret"
	ConfigSubmarinerValuesNamespace = "submarinerValuesNamespace"
)

var brokerChartKeys = []string{
	ConfigBrokerChartURL,
	ConfigBrokerChartRepoURL,
	ConfigBrokerChartName,
	ConfigBrokerChartVersion,
	ConfigBrokerValuesConfigMap,
	ConfigBrokerValuesSecret,
	ConfigBrokerValuesNamespace,
}

func init() {
	addon.Register(&MCSAddon{})
}

type MCSAddon struct{}

func (a *MCSAddon) Name() string {
	return AddonName
}

func (a *MCSAddon) ManagerController(mgr ctrl.Manager) (addon.AddonController, error) {
	return &ManagerController{
		mgrClient: mgr.GetClient(),
	}, nil
}

func (a *MCSAddon) AgentController(mgr ctrl.Manager) (addon.AddonController, error) {
	if mgr == nil {
		return &AgentController{namespace: firstNonEmpty(os.Getenv("NAMESPACE"), "default")}, nil
	}
	return &AgentController{
		mgrClient: mgr.GetClient(),
		namespace: firstNonEmpty(os.Getenv("NAMESPACE"), "default"),
	}, nil
}

func (a *MCSAddon) Manifests() []runtime.Object {
	return []runtime.Object{}
}

type ManagerController struct {
	mgrClient         client.Client
	helmClient        helm.HelmClient
	mu                sync.RWMutex
	lastBrokerConfig  map[string]string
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
	if config.ClusterName == hubClusterID {
		return fmt.Errorf("%w: cluster name %q conflicts with reserved Hub cluster ID", addon.ErrPrerequisitesNotMet, hubClusterID)
	}
	if err := requireGateway(ctx, config); err != nil {
		return err
	}
	if err := addon.EnsureOwnedNamespace(ctx, config, "submariner-k8s-broker", BrokerNamespace); err != nil {
		return err
	}
	c.mu.Lock()
	shouldUpdate := c.cleanupInProgress || c.shouldUpdateBroker(config.Config)
	c.mu.Unlock()

	if shouldUpdate {
		if err := c.ensureBroker(ctx, config); err != nil {
			return fmt.Errorf("failed to ensure broker: %v", err)
		}

		c.mu.Lock()
		c.updateLastBrokerConfig(config.Config)
		c.mu.Unlock()
	}

	reader := config.APIReader
	if reader == nil {
		reader = config.Client
	}
	brokerInfo, err := readBrokerInfo(ctx, reader, config.Config)
	if err != nil {
		return fmt.Errorf("failed to get broker info: %v", err)
	}

	hubConfig := config
	hubConfig.Config = make(map[string]string, len(config.Config)+4)
	for k, v := range config.Config {
		hubConfig.Config[k] = v
	}
	for k, v := range brokerInfo {
		hubConfig.Config[k] = v
	}
	hubConfig.Config["brokerURL"] = "https://kubernetes.default.svc:443"
	hubConfig.Config["brokerNamespace"] = BrokerNamespace
	if hubConfig.Config["brokerToken"] == "" {
		return fmt.Errorf("%w: broker token not ready", addon.ErrPrerequisitesNotMet)
	}
	if err := installOperator(ctx, hubConfig, hubClusterID, c.getHelmClient); err != nil {
		return err
	}

	needUpdate := false
	newConfig := make(map[string]string)
	for k, v := range config.Config {
		newConfig[k] = v
	}

	if newConfig["brokerURL"] != brokerInfo["brokerURL"] {
		newConfig["brokerURL"] = brokerInfo["brokerURL"]
		needUpdate = true
	}
	if newConfig["brokerToken"] != brokerInfo["brokerToken"] {
		newConfig["brokerToken"] = brokerInfo["brokerToken"]
		needUpdate = true
	}
	if newConfig["brokerCA"] != brokerInfo["brokerCA"] {
		newConfig["brokerCA"] = brokerInfo["brokerCA"]
		needUpdate = true
	}
	if newConfig["brokerNamespace"] != BrokerNamespace {
		newConfig["brokerNamespace"] = BrokerNamespace
		needUpdate = true
	}

	if needUpdate {
		// We need to update the ManagedCluster resource
		cluster := &storagev1alpha1.ManagedCluster{}
		if err := config.Client.Get(ctx, types.NamespacedName{Name: config.ClusterName}, cluster); err != nil {
			return err
		}

		for i, addons := range cluster.Spec.Addons {
			if addons.Name == AddonName {
				cluster.Spec.Addons[i].Config = newConfig
				break
			}
		}

		if err := config.Client.Update(ctx, cluster); err != nil {
			return err
		}
	}

	c.mu.Lock()
	c.cleanupInProgress = false
	c.mu.Unlock()
	return nil
}

func (c *ManagerController) shouldUpdateBroker(cfg map[string]string) bool {
	if c.lastBrokerConfig == nil {
		return true
	}

	for _, key := range brokerChartKeys {
		oldVal := c.lastBrokerConfig[key]
		newVal := cfg[key]
		if oldVal != newVal {
			return true
		}
	}

	return false
}

func (c *ManagerController) updateLastBrokerConfig(cfg map[string]string) {
	if c.lastBrokerConfig == nil {
		c.lastBrokerConfig = make(map[string]string)
	}
	for _, key := range brokerChartKeys {
		c.lastBrokerConfig[key] = cfg[key]
	}
}

func (c *ManagerController) ensureBroker(ctx context.Context, config addon.AddonConfig) error {
	chartURL, err := resolveChartURL(chartURLConfig{
		URL:          config.Config[ConfigBrokerChartURL],
		RepoURL:      firstNonEmpty(config.Config[ConfigBrokerChartRepoURL], os.Getenv(EnvBrokerChart), defaultRepoURL),
		ChartName:    firstNonEmpty(config.Config[ConfigBrokerChartName], os.Getenv(EnvBrokerChartName), defaultBrokerChartName),
		ChartVersion: firstNonEmpty(config.Config[ConfigBrokerChartVersion], os.Getenv(EnvBrokerChartVersion), defaultBrokerChartVersion),
	})
	if err != nil {
		return err
	}

	helmClient, err := c.getHelmClient(BrokerNamespace)
	if err != nil {
		return err
	}

	// Basic values
	values := map[string]interface{}{
		"submariner": map[string]interface{}{
			"serviceDiscovery": true,
		},
	}

	extraValues, err := loadValuesFromRef(ctx, config.Client, valuesRef{
		ConfigMapName: config.Config[ConfigBrokerValuesConfigMap],
		SecretName:    config.Config[ConfigBrokerValuesSecret],
		Namespace:     firstNonEmpty(config.Config[ConfigBrokerValuesNamespace], BrokerNamespace),
	})
	if err != nil {
		return err
	}
	if extraValues != nil {
		values = mergeValues(values, extraValues)
	}

	_, err = helmClient.InstallOrUpgrade("submariner-k8s-broker", chartURL, values)
	if err != nil {
		return err
	}

	writer := config.Client
	if writer == nil {
		writer = c.mgrClient
	}
	if writer == nil {
		return fmt.Errorf("MCS broker writer unavailable")
	}
	// Workaround: Ensure ServiceAccount and Secret exist (for K8s 1.24+ and/or broken chart)
	saName := "submariner-k8s-broker-client"
	sa := &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{
			Name:      saName,
			Namespace: BrokerNamespace,
		},
	}
	if err := writer.Create(ctx, sa); err != nil {
		if !k8serrors.IsAlreadyExists(err) {
			return fmt.Errorf("failed to create ServiceAccount: %v", err)
		}
	}

	secretName := BrokerSecretName
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      secretName,
			Namespace: BrokerNamespace,
			Annotations: map[string]string{
				"kubernetes.io/service-account.name": saName,
			},
		},
		Type: corev1.SecretTypeServiceAccountToken,
	}
	if err := writer.Create(ctx, secret); err != nil {
		if !k8serrors.IsAlreadyExists(err) {
			return fmt.Errorf("failed to create Secret: %v", err)
		}
	}

	return nil
}

func (c *ManagerController) getBrokerInfo(ctx context.Context, config map[string]string) (map[string]string, error) {
	return readBrokerInfo(ctx, c.mgrClient, config)
}

func readBrokerInfo(ctx context.Context, reader client.Reader, config map[string]string) (map[string]string, error) {
	if reader == nil {
		return nil, fmt.Errorf("MCS broker reader unavailable")
	}
	// Read the Secret created by the Broker
	secret := &corev1.Secret{}
	err := reader.Get(ctx, types.NamespacedName{Name: BrokerSecretName, Namespace: BrokerNamespace}, secret)
	if err != nil {
		return nil, fmt.Errorf("failed to get broker secret %s/%s: %w", BrokerNamespace, BrokerSecretName, err)
	}

	token := string(secret.Data["token"])
	ca := base64.StdEncoding.EncodeToString(secret.Data["ca.crt"])

	brokerURL := constants.DefaultAPIServerURL
	if u, ok := config["brokerURL"]; ok && u != "" {
		brokerURL = u
	}

	return map[string]string{
		"brokerURL":   brokerURL,
		"brokerToken": token,
		"brokerCA":    ca,
	}, nil
}

type AgentController struct {
	mgrClient            client.Client
	namespace            string
	helmClient           helm.HelmClient
	mu                   sync.RWMutex
	lastSubmarinerConfig map[string]string
	cleanupInProgress    bool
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
	if config.ClusterName == hubClusterID {
		return fmt.Errorf("%w: cluster name %q conflicts with reserved Hub cluster ID", addon.ErrPrerequisitesNotMet, hubClusterID)
	}
	brokerURL := config.Config["brokerURL"]
	brokerToken := config.Config["brokerToken"]

	if brokerURL == "" || brokerToken == "" {
		return fmt.Errorf("%w: brokerURL or brokerToken not configured", addon.ErrPrerequisitesNotMet)
	}

	if err := requireGateway(ctx, config); err != nil {
		return err
	}
	if c.hasSubmarinerConfigChanged(config.Config) {
		c.mu.Lock()
		c.lastSubmarinerConfig = nil
		c.mu.Unlock()
	}

	if err := installOperator(ctx, config, config.ClusterName, c.getHelmClient); err != nil {
		return err
	}

	c.mu.Lock()
	c.cleanupInProgress = false
	c.mu.Unlock()
	return nil
}

func requireGateway(ctx context.Context, config addon.AddonConfig) error {
	reader := config.APIReader
	if reader == nil {
		reader = config.Client
	}
	if reader == nil {
		return fmt.Errorf("MCS gateway reader unavailable")
	}
	nodes := &corev1.NodeList{}
	if err := reader.List(ctx, nodes, client.MatchingLabels{"submariner.io/gateway": "true"}); err != nil {
		return fmt.Errorf("list MCS gateway nodes: %w", err)
	}
	if len(nodes.Items) == 0 {
		return fmt.Errorf("%w: at least one Node must be explicitly labeled submariner.io/gateway=true", addon.ErrPrerequisitesNotMet)
	}
	return nil
}

const hubClusterID = "hub"

// Config keeps the HTTPS URL; the provider broker server field expects host[:port].
func brokerServerFromURL(raw string) (string, error) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("invalid brokerURL: cannot parse HTTPS URL")
	}
	if parsed.Scheme != "https" || parsed.Host == "" || parsed.Hostname() == "" || parsed.Opaque != "" || parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || strings.Contains(raw, "#") || (parsed.Path != "" && parsed.Path != "/") || parsed.RawPath != "" {
		return "", fmt.Errorf("invalid brokerURL: expected HTTPS URL with a host and optional port, without userinfo, query, fragment or non-root path")
	}
	if strings.HasSuffix(parsed.Host, ":") {
		return "", fmt.Errorf("invalid brokerURL: empty port")
	}
	if port := parsed.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return "", fmt.Errorf("invalid brokerURL: port must be between 1 and 65535")
		}
	}
	return parsed.Host, nil
}

func installOperator(ctx context.Context, config addon.AddonConfig, clusterID string, getHelmClient func(string) (helm.HelmClient, error)) error {
	brokerURL, brokerToken := config.Config["brokerURL"], config.Config["brokerToken"]
	brokerServer, err := brokerServerFromURL(brokerURL)
	if err != nil {
		return err
	}
	brokerCA, brokerNS := config.Config["brokerCA"], config.Config["brokerNamespace"]
	if err := addon.EnsureOwnedNamespace(ctx, config, "submariner", "submariner-operator"); err != nil {
		return err
	}
	if err := ensureOperatorCRDRBAC(ctx, config); err != nil {
		return fmt.Errorf("failed to prepare submariner operator RBAC: %w", err)
	}
	chartURL, err := resolveChartURL(chartURLConfig{
		URL:          config.Config[ConfigSubmarinerChartURL],
		RepoURL:      firstNonEmpty(config.Config[ConfigSubmarinerChartRepoURL], os.Getenv(EnvSubmarinerChart), defaultRepoURL),
		ChartName:    firstNonEmpty(config.Config[ConfigSubmarinerChartName], os.Getenv(EnvSubmarinerName), defaultSubmarinerChartName),
		ChartVersion: firstNonEmpty(config.Config[ConfigSubmarinerChartVersion], os.Getenv(EnvSubmarinerVersion), defaultSubmarinerChartVersion),
	})
	if err != nil {
		return err
	}

	helmClient, err := getHelmClient("submariner-operator")
	if err != nil {
		return err
	}

	// Note: submariner-operator chart expects CA in base64-encoded format
	values := map[string]interface{}{
		"broker": map[string]interface{}{
			"server":    brokerServer,
			"token":     brokerToken,
			"namespace": brokerNS,
			"ca":        brokerCA,
		},
		"submariner": map[string]interface{}{
			"clusterId":        clusterID,
			"natEnabled":       false,
			"serviceDiscovery": true,
		},
		"serviceAccounts": map[string]interface{}{
			"globalnet": map[string]interface{}{
				"create": false,
			},
		},
	}

	extraValues, err := loadValuesFromRef(ctx, config.Client, valuesRef{
		ConfigMapName: config.Config[ConfigSubmarinerValuesConfigMap],
		SecretName:    config.Config[ConfigSubmarinerValuesSecret],
		Namespace:     firstNonEmpty(config.Config[ConfigSubmarinerValuesNamespace], "submariner-operator"),
	})
	if err != nil {
		return err
	}
	if extraValues != nil {
		values = mergeValues(values, extraValues)
	}

	// Membership identity and broker endpoint belong to Kumquat, not chart overrides.
	sub, ok := values["submariner"].(map[string]interface{})
	if !ok {
		return fmt.Errorf("submariner chart values must be an object")
	}
	broker, ok := values["broker"].(map[string]interface{})
	if !ok {
		return fmt.Errorf("broker chart values must be an object")
	}
	sub["clusterId"] = clusterID
	broker["server"] = brokerServer

	_, err = helmClient.InstallOrUpgrade("submariner", chartURL, values)
	if err != nil {
		return fmt.Errorf("failed to install submariner agent: %v", err)
	}

	return nil
}

const submarinerOperatorCRDRBACName = "kumquat-mcs-submariner-operator-crds"

func (c *AgentController) ensureOperatorCRDRBAC(ctx context.Context, config addon.AddonConfig) error {
	return ensureOperatorCRDRBAC(ctx, config)
}

func ensureOperatorCRDRBAC(ctx context.Context, config addon.AddonConfig) error {
	reader := config.APIReader
	if reader == nil {
		reader = config.Client
	}
	if config.Client == nil || reader == nil {
		return fmt.Errorf("MCS operator RBAC client unavailable")
	}
	objects := []client.Object{
		&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: submarinerOperatorCRDRBACName, Labels: map[string]string{addon.OwnershipKey: "submariner", "app.kubernetes.io/managed-by": "kumquat"}}, Rules: []rbacv1.PolicyRule{{APIGroups: []string{"apiextensions.k8s.io"}, Resources: []string{"customresourcedefinitions"}, Verbs: []string{"get", "list", "watch", "create", "update", "patch"}}}},
		&rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: submarinerOperatorCRDRBACName, Labels: map[string]string{addon.OwnershipKey: "submariner", "app.kubernetes.io/managed-by": "kumquat"}}, RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: submarinerOperatorCRDRBACName}, Subjects: []rbacv1.Subject{{Kind: rbacv1.ServiceAccountKind, Name: "submariner-operator", Namespace: "submariner-operator"}}},
	}
	for _, desired := range objects {
		observed := desired.DeepCopyObject().(client.Object)
		err := reader.Get(ctx, client.ObjectKeyFromObject(desired), observed)
		if k8serrors.IsNotFound(err) {
			if err = config.Client.Create(ctx, desired); err == nil {
				continue
			} else if !k8serrors.IsAlreadyExists(err) {
				return err
			}
			err = reader.Get(ctx, client.ObjectKeyFromObject(desired), observed)
		}
		if err != nil {
			return err
		}
		if observed.GetLabels()[addon.OwnershipKey] != "submariner" {
			return fmt.Errorf("MCS operator RBAC %T is not owned by submariner", observed)
		}
		if binding, ok := observed.(*rbacv1.ClusterRoleBinding); ok {
			subjects := desired.(*rbacv1.ClusterRoleBinding).Subjects
			if !reflect.DeepEqual(binding.Subjects, subjects) {
				binding.Subjects = subjects
				if err := config.Client.Update(ctx, binding); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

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
	if cfg.URL != "" {
		if !strings.HasPrefix(cfg.URL, "http://") && !strings.HasPrefix(cfg.URL, "https://") {
			return "", fmt.Errorf("chartURL must be a URL")
		}
		return cfg.URL, nil
	}
	if !strings.HasPrefix(cfg.RepoURL, "http://") && !strings.HasPrefix(cfg.RepoURL, "https://") {
		return "", fmt.Errorf("chart repo URL must be a URL")
	}
	if cfg.ChartName == "" {
		return "", fmt.Errorf("chart name must be set")
	}
	// If version is not specified, use latest (represented by *)
	// Helm will resolve * to the latest available version in the repo
	if cfg.ChartVersion == "" {
		cfg.ChartVersion = "*"
	}
	return fmt.Sprintf("%s/%s-%s.tgz", strings.TrimRight(cfg.RepoURL, "/"), cfg.ChartName, cfg.ChartVersion), nil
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

// hasSubmarinerConfigChanged checks if submariner-related chart configuration has changed
// Returns true if any of the chart configuration keys have been modified
func (c *AgentController) hasSubmarinerConfigChanged(cfg map[string]string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	submarinerChartKeys := []string{
		ConfigSubmarinerChartURL,
		ConfigSubmarinerChartRepoURL,
		ConfigSubmarinerChartName,
		ConfigSubmarinerChartVersion,
		ConfigSubmarinerValuesConfigMap,
		ConfigSubmarinerValuesSecret,
		ConfigSubmarinerValuesNamespace,
		// Also monitor broker config changes which affect agent installation
		"brokerURL",
		"brokerToken",
		"brokerCA",
		"brokerNamespace",
	}

	// Initialize lastConfig if first time
	if c.lastSubmarinerConfig == nil {
		c.lastSubmarinerConfig = make(map[string]string)
		for _, key := range submarinerChartKeys {
			c.lastSubmarinerConfig[key] = cfg[key]
		}
		return true
	}

	// Check if any configuration has changed
	for _, key := range submarinerChartKeys {
		oldVal := c.lastSubmarinerConfig[key]
		newVal := cfg[key]
		if oldVal != newVal {
			// Update lastConfig for next reconciliation
			c.lastSubmarinerConfig[key] = newVal
			return true
		}
	}

	return false
}

func (c *ManagerController) Cleanup(ctx context.Context, config addon.AddonConfig) error {
	c.mu.Lock()
	c.cleanupInProgress = true
	c.mu.Unlock()
	if err := cleanupOperator(ctx, config, c.getHelmClient); err != nil {
		return err
	}
	hc, err := c.getHelmClient(BrokerNamespace)
	cleanupErr := addon.CleanupHelmRelease(ctx, config, hc, "submariner-k8s-broker", BrokerNamespace)
	if err != nil {
		return utilerrors.NewAggregate([]error{err, cleanupErr})
	}
	if cleanupErr != nil {
		return cleanupErr
	}
	c.mu.Lock()
	c.lastBrokerConfig = nil
	c.cleanupInProgress = false
	c.mu.Unlock()
	return nil
}

func (c *AgentController) Cleanup(ctx context.Context, config addon.AddonConfig) error {
	c.mu.Lock()
	c.cleanupInProgress = true
	c.mu.Unlock()
	if err := cleanupOperator(ctx, config, c.getHelmClient); err != nil {
		return err
	}

	c.mu.Lock()
	c.lastSubmarinerConfig = nil
	c.cleanupInProgress = false
	c.mu.Unlock()
	return nil
}

func cleanupOperator(ctx context.Context, config addon.AddonConfig, getHelmClient func(string) (helm.HelmClient, error)) error {
	if err := cleanupMemberCRs(ctx, config); err != nil {
		return err
	}
	hc, err := getHelmClient("submariner-operator")
	if err != nil {
		return err
	}
	cleanupErr := addon.CleanupHelmRelease(ctx, config, hc, "submariner", "submariner-operator")
	if errors.Is(cleanupErr, addon.ErrHelmUninstallFailed) {
		return cleanupErr
	}
	errs := []error{cleanupErr}
	if config.Client != nil {
		reader := config.APIReader
		if reader == nil {
			reader = config.Client
		}
		for _, obj := range []client.Object{
			&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: submarinerOperatorCRDRBACName}},
			&rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: submarinerOperatorCRDRBACName}},
		} {
			if err := reader.Get(ctx, client.ObjectKeyFromObject(obj), obj); k8serrors.IsNotFound(err) {
				continue
			} else if err != nil {
				errs = append(errs, fmt.Errorf("read MCS operator RBAC ownership %T: %w", obj, err))
				continue
			}
			if obj.GetLabels()[addon.OwnershipKey] != "submariner" {
				continue
			}
			uid := obj.GetUID()
			if err := config.Client.Delete(ctx, obj, &client.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}}); err != nil && !k8serrors.IsNotFound(err) {
				errs = append(errs, fmt.Errorf("delete MCS operator RBAC %T: %w", obj, err))
			}
			if err := reader.Get(ctx, client.ObjectKeyFromObject(obj), obj); err == nil {
				errs = append(errs, fmt.Errorf("MCS operator RBAC cleanup pending: %T still exists", obj))
			} else if !k8serrors.IsNotFound(err) {
				errs = append(errs, fmt.Errorf("observe MCS operator RBAC %T: %w", obj, err))
			}
		}
	}
	if err := utilerrors.NewAggregate(errs); err != nil {
		return err
	}
	return nil
}

// Keep the operator alive while native finalizers clean discovery and member resources.
func cleanupMemberCRs(ctx context.Context, config addon.AddonConfig) error {
	reader := config.APIReader
	if reader == nil {
		reader = config.Client
	}
	if reader == nil {
		return fmt.Errorf("MCS member cleanup reader unavailable")
	}
	ns := &corev1.Namespace{}
	if err := reader.Get(ctx, client.ObjectKey{Name: "submariner-operator"}, ns); k8serrors.IsNotFound(err) {
		return nil
	} else if err != nil {
		return fmt.Errorf("read MCS member namespace ownership: %w", err)
	}
	if ns.Annotations[addon.OwnershipKey] != "submariner" {
		return nil
	}
	if config.Client == nil {
		return fmt.Errorf("MCS member cleanup writer unavailable")
	}
	namespaceUID := ns.UID
	var errs []error
	// Discovery goes first so its controller can still consult the Submariner object.
	for _, target := range [][2]string{{"ServiceDiscovery", "service-discovery"}, {"Submariner", "submariner"}} {
		obj := &unstructured.Unstructured{}
		obj.SetAPIVersion("submariner.io/v1alpha1")
		obj.SetKind(target[0])
		obj.SetName(target[1])
		obj.SetNamespace("submariner-operator")
		key := client.ObjectKeyFromObject(obj)
		readErr := reader.Get(ctx, key, obj)
		if readErr != nil && !k8serrors.IsNotFound(readErr) && !meta.IsNoMatchError(readErr) {
			errs = append(errs, fmt.Errorf("read MCS %s: %w", target[0], readErr))
		}
		verified := &corev1.Namespace{}
		if err := reader.Get(ctx, client.ObjectKeyFromObject(ns), verified); err != nil {
			errs = append(errs, fmt.Errorf("revalidate MCS member namespace before %s cleanup: %w", target[0], err))
			break
		}
		if verified.UID != namespaceUID || verified.Annotations[addon.OwnershipKey] != "submariner" {
			errs = append(errs, fmt.Errorf("MCS member namespace identity changed; cleanup pending"))
			break
		}
		if readErr != nil {
			continue
		}
		uid := obj.GetUID()
		if err := config.Client.Delete(ctx, obj, &client.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}}); err != nil && !k8serrors.IsNotFound(err) && !meta.IsNoMatchError(err) {
			errs = append(errs, fmt.Errorf("delete MCS %s: %w", target[0], err))
		}
		observed := &unstructured.Unstructured{}
		observed.SetGroupVersionKind(obj.GroupVersionKind())
		if err := reader.Get(ctx, key, observed); err == nil {
			errs = append(errs, fmt.Errorf("MCS member cleanup pending: %s still exists", target[0]))
		} else if !k8serrors.IsNotFound(err) && !meta.IsNoMatchError(err) {
			errs = append(errs, fmt.Errorf("observe MCS %s deletion: %w", target[0], err))
		}
	}
	return utilerrors.NewAggregate(errs)
}
