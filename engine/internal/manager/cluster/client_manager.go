package cluster

import (
	"context"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/fize/kumquat/engine/internal/clusterstatus"
	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	"github.com/fize/kumquat/engine/pkg/constants"
	"github.com/fize/kumquat/engine/pkg/scheme"
	"github.com/rancher/remotedialer"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/cluster"
	"sigs.k8s.io/controller-runtime/pkg/log"
)

type TunnelServer interface {
	HasSession(clientKey string) bool
	Dialer(clientKey string) remotedialer.Dialer
}

var inClusterConfig = rest.InClusterConfig

type ClientManager struct {
	HubClient    client.Client
	TunnelServer TunnelServer
	Namespace    string

	mu       sync.RWMutex
	clusters map[string]cluster.Cluster
	cancels  map[string]context.CancelFunc
	// hashes records the credentials hash each cached Hub client was built
	// from, so rotated credentials replace the stale connection.
	hashes map[string]string

	ClientCreator func(config *rest.Config, options client.Options) (client.Client, error)
}

func NewClientManager(hubClient client.Client, tunnelServer TunnelServer, namespace string) *ClientManager {
	return &ClientManager{
		HubClient:     hubClient,
		TunnelServer:  tunnelServer,
		Namespace:     namespace,
		clusters:      make(map[string]cluster.Cluster),
		cancels:       make(map[string]context.CancelFunc),
		hashes:        make(map[string]string),
		ClientCreator: client.New,
	}
}

func (m *ClientManager) RemoveClient(clusterName string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if cancel, ok := m.cancels[clusterName]; ok {
		cancel()
		delete(m.cancels, clusterName)
	}
	delete(m.clusters, clusterName)
	delete(m.hashes, clusterName)
}

// ReleaseIfStale drops the cached client when it was built from credentials
// other than hash. The next GetCluster call reconnects with the current ones.
func (m *ClientManager) ReleaseIfStale(clusterName, hash string) bool {
	m.mu.RLock()
	_, cached := m.clusters[clusterName]
	current := m.hashes[clusterName]
	m.mu.RUnlock()
	if !cached || current == hash {
		return false
	}
	m.RemoveClient(clusterName)
	return true
}

func (m *ClientManager) GetCluster(ctx context.Context, clusterName string) (cluster.Cluster, error) {
	m.mu.RLock()
	c, ok := m.clusters[clusterName]
	m.mu.RUnlock()
	if ok {
		return c, nil
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if c, ok := m.clusters[clusterName]; ok {
		return c, nil
	}

	clusterObj := &clusterv1alpha1.ManagedCluster{}
	if err := m.HubClient.Get(ctx, client.ObjectKey{Name: clusterName}, clusterObj); err != nil {
		return nil, fmt.Errorf("failed to get cluster %s: %w", clusterName, err)
	}

	var cfg *rest.Config
	var err error

	if clusterObj.Spec.ConnectionMode == clusterv1alpha1.ClusterConnectionModeHub {
		cfg, err = m.buildHubModeConfig(ctx, clusterObj)
	} else {
		cfg, err = m.buildEdgeModeConfig(ctx, clusterObj)
	}

	if err != nil {
		return nil, err
	}

	c, err = cluster.New(cfg, func(o *cluster.Options) {
		o.Scheme = scheme.Scheme
		o.NewClient = m.ClientCreator
		// Member-cluster caches hold every pod of the cluster for status;
		// managedFields are the largest part of most objects and unused.
		o.Cache.DefaultTransform = cache.TransformStripManagedFields()
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create cluster accessor for %s: %w", clusterName, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		if err := c.Start(ctx); err != nil {
			log.Log.Error(err, "Cluster stopped with error", "cluster", clusterName)
		}
	}()

	m.clusters[clusterName] = c
	m.cancels[clusterName] = cancel
	m.hashes[clusterName] = clusterObj.Annotations[constants.AnnotationCredentialsAppliedHash]

	return c, nil
}

// Observe performs one heartbeat of a member cluster through Engine's own
// connection. Nodes and pods come from the cluster's informer cache, like the
// agent's cached client: one LIST at start, then watch events. The cache keeps
// serving the last known objects while the cluster is unreachable, so
// liveness is proved first with one authenticated request to the API server.
func (m *ClientManager) Observe(ctx context.Context, clusterName string) (clusterstatus.Status, error) {
	c, err := m.GetCluster(ctx, clusterName)
	if err != nil {
		return clusterstatus.Status{}, err
	}
	probeCtx, cancel := context.WithTimeout(ctx, observeProbeTimeout)
	err = c.GetAPIReader().List(probeCtx, &corev1.NamespaceList{}, client.Limit(1))
	cancel()
	if err != nil {
		return clusterstatus.Status{}, fmt.Errorf("cluster %s is unreachable: %w", clusterName, err)
	}
	// The first read starts the Node and Pod informers and waits for their
	// initial sync, which takes a while on large clusters.
	syncCtx, cancel := context.WithTimeout(ctx, observeSyncTimeout)
	defer cancel()
	observed, err := clusterstatus.Collect(syncCtx, c.GetClient())
	if err != nil {
		return clusterstatus.Status{}, err
	}
	cfg := rest.CopyConfig(c.GetConfig())
	cfg.Timeout = observeProbeTimeout
	if version, err := clusterstatus.KubernetesVersion(cfg); err == nil {
		observed.KubernetesVersion = version
	}
	return observed, nil
}

const (
	observeProbeTimeout = 15 * time.Second
	observeSyncTimeout  = 2 * time.Minute
)

func (m *ClientManager) GetClient(ctx context.Context, clusterName string) (client.Client, error) {
	c, err := m.GetCluster(ctx, clusterName)
	if err != nil {
		return nil, err
	}
	return c.GetClient(), nil
}

func (m *ClientManager) buildHubModeConfig(ctx context.Context, cluster *clusterv1alpha1.ManagedCluster) (*rest.Config, error) {
	if cluster.Spec.APIServer == clusterv1alpha1.LocalAPIServer {
		if cluster.Spec.SecretRef != nil && cluster.Spec.SecretRef.Name != "" {
			return nil, fmt.Errorf("local hub %s must not specify secretRef", cluster.Name)
		}
		config, err := inClusterConfig()
		if err != nil {
			return nil, fmt.Errorf("build in-cluster config for local hub %s: %w", cluster.Name, err)
		}
		return config, nil
	}
	if cluster.Spec.SecretRef == nil || cluster.Spec.SecretRef.Name == "" {
		return nil, fmt.Errorf("remote hub %s requires secretRef", cluster.Name)
	}

	cfg := &rest.Config{
		Host: cluster.Spec.APIServer,
	}

	if err := m.loadCredentials(ctx, cluster.Spec.SecretRef.Name, cfg); err != nil {
		return nil, err
	}

	return cfg, nil
}

func (m *ClientManager) buildEdgeModeConfig(ctx context.Context, cluster *clusterv1alpha1.ManagedCluster) (*rest.Config, error) {
	if !m.TunnelServer.HasSession(cluster.Name) {
		return nil, fmt.Errorf("cluster %s is not connected via tunnel", cluster.Name)
	}

	dialer := m.TunnelServer.Dialer(cluster.Name)
	host := cluster.Spec.APIServer
	if host == "" {
		host = constants.DefaultAPIServerURL
	}

	cfg := &rest.Config{
		Host: host,
		Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return dialer(ctx, network, addr)
		},
	}

	if cluster.Spec.SecretRef != nil {
		if err := m.loadCredentials(ctx, cluster.Spec.SecretRef.Name, cfg); err != nil {
			return nil, err
		}
	} else {
		// Default to insecure if no credentials provided for edge mode
		cfg.Insecure = true
	}

	return cfg, nil
}

func (m *ClientManager) loadCredentials(ctx context.Context, secretName string, cfg *rest.Config) error {
	secret := &corev1.Secret{}
	if err := m.HubClient.Get(ctx, client.ObjectKey{Name: secretName, Namespace: m.Namespace}, secret); err != nil {
		return fmt.Errorf("failed to get secret %s: %w", secretName, err)
	}

	if caData, ok := secret.Data["caData"]; ok && len(caData) > 0 {
		cfg.CAData = caData
	} else {
		cfg.Insecure = true
	}
	if certData, ok := secret.Data["certData"]; ok && len(certData) > 0 {
		cfg.CertData = certData
	}
	if keyData, ok := secret.Data["keyData"]; ok && len(keyData) > 0 {
		cfg.KeyData = keyData
	}
	if token, ok := secret.Data["token"]; ok && len(token) > 0 {
		cfg.BearerToken = string(token)
	}

	// If no credentials are available, mark as insecure
	if cfg.BearerToken == "" && len(cfg.CertData) == 0 {
		cfg.Insecure = true
	}

	return nil
}
