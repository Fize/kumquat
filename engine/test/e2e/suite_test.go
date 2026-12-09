//go:build e2e

// Package e2e provides end-to-end tests for the Kumquat multi-cluster management system.
// These tests require a Kind multi-cluster environment to be set up beforehand.
//
// To run the tests:
//  1. Set up the environment: make e2e-setup
//  2. Run the tests: make e2e-test
//  3. Cleanup: make e2e-cleanup
package e2e

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fize/kumquat/engine/internal/addon"
	_ "github.com/fize/kumquat/engine/internal/addon/kruiserollout"
	kruiseadapter "github.com/fize/kumquat/engine/internal/addon/kruiserollout/adapter"
	_ "github.com/fize/kumquat/engine/internal/addon/mcs"
	_ "github.com/fize/kumquat/engine/internal/addon/victoriametrics"
	"github.com/fize/kumquat/engine/internal/agent/cluster"
	addoncontroller "github.com/fize/kumquat/engine/internal/manager/addon"
	"github.com/fize/kumquat/engine/internal/manager/apiserver/handler"
	"github.com/fize/kumquat/engine/internal/manager/application"
	managercluster "github.com/fize/kumquat/engine/internal/manager/cluster"
	rolloutcontract "github.com/fize/kumquat/engine/internal/manager/rollout"
	kumquatrollout "github.com/fize/kumquat/engine/internal/manager/rollout/kumquat"
	"github.com/fize/kumquat/engine/internal/manager/scheduler"
	"github.com/fize/kumquat/engine/internal/manager/scheduler/cache"
	"github.com/fize/kumquat/engine/internal/manager/scheduler/framework"
	"github.com/fize/kumquat/engine/internal/manager/scheduler/queue"
	"github.com/fize/kumquat/engine/internal/manager/sharding"
	"github.com/fize/kumquat/engine/internal/manager/workspace"
	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	"github.com/fize/kumquat/engine/pkg/constants"
	kumlabels "github.com/fize/kumquat/engine/pkg/util/labels"
	"github.com/rancher/remotedialer"
	appsv1 "k8s.io/api/apps/v1"
	authv1 "k8s.io/api/authentication/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	bootstrapapi "k8s.io/cluster-bootstrap/token/api"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

const (
	// TestNamespace is the namespace used for e2e tests
	TestNamespace = "kumquat-system"
	// DefaultTimeout is the default timeout for waiting operations
	DefaultTimeout = 30 * time.Second
	// DefaultInterval is the default interval for polling operations
	DefaultInterval = 1 * time.Second
)

// TestEnvironment holds the shared test environment
type TestEnvironment struct {
	Config          *rest.Config
	EdgeConfig      *rest.Config
	EdgeClient      client.Client
	EdgeConfigs     map[string]*rest.Config
	EdgeClients     map[string]client.Client
	EdgeKubeconfigs map[string]string
	Client          client.Client
	Manager         ctrl.Manager
	TunnelServer    *remotedialer.Server
	ClientManager   *managercluster.ClientManager
	SchedCache      cache.Cache
	SchedQueue      queue.SchedulingQueue
	Scheduler       *scheduler.Scheduler
	ShardManager    *sharding.ShardManager

	// Mock tunnel server for agent connections
	MockTunnelServer *httptest.Server

	// Context for the test run
	ctx    context.Context
	cancel context.CancelFunc

	// Secret for Hub-mode cluster credentials
	ClusterSecretName string
}

var (
	testEnv     *TestEnvironment
	testEnvOnce sync.Once
	testEnvErr  error
)

// SetupTestEnvironment initializes the shared test environment.
// This should be called once at the beginning of the test suite.
func SetupTestEnvironment(t *testing.T) *TestEnvironment {
	testEnvOnce.Do(func() {
		testEnv, testEnvErr = setupTestEnvironmentInternal(t)
	})

	if testEnvErr != nil {
		t.Fatalf("Failed to setup test environment: %v", testEnvErr)
	}
	return testEnv
}

func setupTestEnvironmentInternal(t *testing.T) (*TestEnvironment, error) {
	ctrl.SetLogger(zap.New(zap.WriteTo(os.Stdout), zap.UseDevMode(true)))

	ctx, cancel := context.WithCancel(context.Background())

	cfg, err := ctrl.GetConfig()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("failed to get config: %w", err)
	}

	// Resolve kubeconfig file-backed credentials before copying them to Secrets.
	if err := loadCredentialData(cfg); err != nil {
		cancel()
		return nil, err
	}
	scheme := setupScheme()

	// Create client
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		cancel()
		return nil, fmt.Errorf("failed to create client: %w", err)
	}

	edgeConfigs := map[string]*rest.Config{}
	edgeClients := map[string]client.Client{}
	edgeKubeconfigs := map[string]string{}
	edgeFiles := map[string]string{
		"edge-1": os.Getenv("KUMQUAT_E2E_EDGE_1_KUBECONFIG"),
		"edge-2": os.Getenv("KUMQUAT_E2E_EDGE_2_KUBECONFIG"),
	}
	if edgeFiles["edge-1"] == "" {
		edgeFiles["edge-1"] = os.Getenv("KUMQUAT_E2E_EDGE_KUBECONFIG")
	}
	seenHosts := map[string]string{cfg.Host: "hub"}
	for _, edgeName := range []string{"edge-1", "edge-2"} {
		file := edgeFiles[edgeName]
		if file == "" {
			continue
		}
		edgeConfig, loadErr := clientcmd.BuildConfigFromFlags("", file)
		if loadErr != nil {
			cancel()
			return nil, fmt.Errorf("load %s kubeconfig: %w", edgeName, loadErr)
		}
		if other, duplicate := seenHosts[edgeConfig.Host]; duplicate {
			cancel()
			return nil, fmt.Errorf("%s kubeconfig must target a distinct physical cluster; API server is already used by %s", edgeName, other)
		}
		seenHosts[edgeConfig.Host] = edgeName
		if err := loadCredentialData(edgeConfig); err != nil {
			cancel()
			return nil, err
		}
		if err := configureEdgeServiceAccount(ctx, edgeConfig); err != nil {
			cancel()
			return nil, err
		}
		edgeClient, clientErr := client.New(edgeConfig, client.Options{Scheme: scheme})
		if clientErr != nil {
			cancel()
			return nil, clientErr
		}
		edgeConfigs[edgeName] = edgeConfig
		edgeClients[edgeName] = edgeClient
		edgeKubeconfigs[edgeName] = file
	}
	var edgeConfig *rest.Config
	var edgeClient client.Client
	if configured, ok := edgeConfigs["edge-1"]; ok {
		edgeConfig = configured
		edgeClient = edgeClients["edge-1"]
	}

	// Create namespace
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: TestNamespace}}
	_ = c.Create(ctx, ns)

	// Create Manager
	mgr, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme:  scheme,
		Metrics: metricsserver.Options{BindAddress: "0"},
	})
	if err != nil {
		cancel()
		return nil, fmt.Errorf("failed to create manager: %w", err)
	}

	// Setup components
	tunnelServer := handler.NewRemoteDialerServer(mgr.GetClient())
	clientManager := managercluster.NewClientManager(mgr.GetClient(), tunnelServer, TestNamespace)
	shardManager := sharding.NewShardManager(0, 1)

	// Setup controllers
	if err := (&application.ApplicationReconciler{
		RolloutCoordinator: application.NewRolloutCoordinator(clientManager, map[appsv1alpha1.RolloutProvider]rolloutcontract.Adapter{
			appsv1alpha1.RolloutProviderKumquat: &kumquatrollout.KumquatAdapter{},
			appsv1alpha1.RolloutProviderKruise:  &kruiseadapter.KruiseAdapter{Claims: &kruiseadapter.RoutingClaimStore{Client: mgr.GetClient(), Reader: mgr.GetAPIReader()}},
		}),
		Client:        mgr.GetClient(),
		Scheme:        mgr.GetScheme(),
		ClientManager: clientManager,
	}).SetupWithManager(mgr); err != nil {
		cancel()
		return nil, fmt.Errorf("failed to setup application reconciler: %w", err)
	}

	if err := (&application.StatusReconciler{
		Client:        mgr.GetClient(),
		Scheme:        mgr.GetScheme(),
		ClientManager: clientManager,
		ShardManager:  shardManager,
	}).SetupWithManager(mgr); err != nil {
		cancel()
		return nil, fmt.Errorf("failed to setup status reconciler: %w", err)
	}

	if err := (&managercluster.ClusterReconciler{
		Client:           mgr.GetClient(),
		Scheme:           mgr.GetScheme(),
		HeartbeatTimeout: 1 * time.Minute,
		Namespace:        TestNamespace,
		ClientManager:    clientManager,
	}).SetupWithManager(mgr); err != nil {
		cancel()
		return nil, fmt.Errorf("failed to setup cluster reconciler: %w", err)
	}

	if err := (&addoncontroller.AddonReconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
		Controllers: func() map[string]addon.AddonController {
			controllers := map[string]addon.AddonController{}
			for _, a := range addon.GetRegistry().List() {
				ctrl, err := a.ManagerController(mgr)
				if err != nil || ctrl == nil {
					continue
				}
				controllers[a.Name()] = ctrl
			}
			return controllers
		}(),
	}).SetupWithManager(mgr); err != nil {
		cancel()
		return nil, fmt.Errorf("failed to setup addon reconciler: %w", err)
	}

	if err := (&workspace.WorkspaceReconciler{
		Client:        mgr.GetClient(),
		Scheme:        mgr.GetScheme(),
		ClientManager: clientManager,
	}).SetupWithManager(mgr); err != nil {
		cancel()
		return nil, fmt.Errorf("failed to setup workspace reconciler: %w", err)
	}

	// Setup scheduler
	schedCache := cache.NewCache()
	schedQueue := queue.NewSchedulingQueue()
	config := framework.DefaultSchedulerConfig()
	config.ScorePlugins = append(config.ScorePlugins, framework.PluginConfig{Name: "TopologySpread", Enabled: true, Weight: 1})
	sched := scheduler.NewSchedulerWithConfig(mgr.GetClient(), schedCache, schedQueue, config)

	if err := mgr.Add(&runnableFunc{fn: func(ctx context.Context) error {
		sched.Run(ctx)
		return nil
	}}); err != nil {
		cancel()
		return nil, fmt.Errorf("failed to add scheduler: %w", err)
	}

	if err := (&scheduler.EventHandler{
		Client: mgr.GetClient(),
		Cache:  schedCache,
		Queue:  schedQueue,
	}).SetupWithManager(mgr); err != nil {
		cancel()
		return nil, fmt.Errorf("failed to setup scheduler event handler: %w", err)
	}

	// Start manager in background
	go func() {
		if err := mgr.Start(ctx); err != nil {
			fmt.Printf("Manager failed: %v\n", err)
		}
	}()

	// Create mock tunnel server
	mockTunnelServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/connect" {
			tunnelServer.ServeHTTP(w, r)
		} else {
			w.WriteHeader(http.StatusNotFound)
		}
	}))

	// Create cluster secret with credentials
	secretName := "e2e-cluster-secret"
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      secretName,
			Namespace: TestNamespace,
		},
		Data: map[string][]byte{},
	}
	if cfg.BearerToken != "" {
		secret.Data["token"] = []byte(cfg.BearerToken)
	}
	if cfg.TLSClientConfig.CAData != nil {
		secret.Data["caData"] = cfg.TLSClientConfig.CAData
	}
	if cfg.TLSClientConfig.CertData != nil {
		secret.Data["certData"] = cfg.TLSClientConfig.CertData
	}
	if cfg.TLSClientConfig.KeyData != nil {
		secret.Data["keyData"] = cfg.TLSClientConfig.KeyData
	}
	_ = c.Delete(ctx, secret)
	if err := c.Create(ctx, secret); err != nil {
		cancel()
		mockTunnelServer.Close()
		return nil, fmt.Errorf("failed to create cluster secret: %w", err)
	}

	// Wait for manager to be ready
	time.Sleep(2 * time.Second)

	return &TestEnvironment{
		Config:            cfg,
		EdgeConfig:        edgeConfig,
		EdgeClient:        edgeClient,
		EdgeConfigs:       edgeConfigs,
		EdgeClients:       edgeClients,
		EdgeKubeconfigs:   edgeKubeconfigs,
		Client:            c,
		Manager:           mgr,
		TunnelServer:      tunnelServer,
		ClientManager:     clientManager,
		SchedCache:        schedCache,
		SchedQueue:        schedQueue,
		Scheduler:         sched,
		ShardManager:      shardManager,
		MockTunnelServer:  mockTunnelServer,
		ctx:               ctx,
		cancel:            cancel,
		ClusterSecretName: secretName,
	}, nil
}

// Cleanup cleans up the test environment
func (e *TestEnvironment) Cleanup() {
	for _, edgeClient := range e.EdgeClients {
		_ = edgeClient.Delete(context.Background(), &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "kumquat-e2e-edge-agent"}})
		_ = edgeClient.Delete(context.Background(), &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "kumquat-e2e-edge-agent", Namespace: TestNamespace}})
	}
	if e.MockTunnelServer != nil {
		e.MockTunnelServer.Close()
	}
	if e.cancel != nil {
		e.cancel()
	}
}

// Context returns the test context
func (e *TestEnvironment) Context() context.Context {
	return e.ctx
}

// CreateHubCluster creates a Hub-mode ManagedCluster for testing
func (e *TestEnvironment) CreateHubCluster(t *testing.T, name string, labels map[string]string) *clusterv1alpha1.ManagedCluster {
	ctx := e.Context()

	// Create a unique secret for this cluster to avoid conflicts
	// (the controller deletes clusters that share the same SecretRef)
	secretName := fmt.Sprintf("cluster-secret-%s", name)
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      secretName,
			Namespace: TestNamespace,
		},
		Data: map[string][]byte{},
	}
	if e.Config.BearerToken != "" {
		secret.Data["token"] = []byte(e.Config.BearerToken)
	}
	if e.Config.TLSClientConfig.CAData != nil {
		secret.Data["caData"] = e.Config.TLSClientConfig.CAData
	}
	if e.Config.TLSClientConfig.CertData != nil {
		secret.Data["certData"] = e.Config.TLSClientConfig.CertData
	}
	if e.Config.TLSClientConfig.KeyData != nil {
		secret.Data["keyData"] = e.Config.TLSClientConfig.KeyData
	}
	_ = e.Client.Delete(ctx, secret)
	if err := e.Client.Create(ctx, secret); err != nil {
		t.Logf("Warning: failed to create cluster secret %s: %v", secretName, err)
	}

	mc := &clusterv1alpha1.ManagedCluster{
		ObjectMeta: metav1.ObjectMeta{
			Name:   name,
			Labels: labels,
		},
		Spec: clusterv1alpha1.ManagedClusterSpec{
			ConnectionMode: clusterv1alpha1.ClusterConnectionModeHub,
			APIServer:      e.Config.Host,
			SecretRef:      &corev1.LocalObjectReference{Name: secretName},
		},
	}

	// Delete if exists
	_ = e.Client.Delete(ctx, mc)
	wait.PollUntilContextTimeout(ctx, 100*time.Millisecond, 5*time.Second, true, func(ctx context.Context) (bool, error) {
		err := e.Client.Get(ctx, types.NamespacedName{Name: name}, &clusterv1alpha1.ManagedCluster{})
		return client.IgnoreNotFound(err) == nil && err != nil, nil
	})

	if err := e.Client.Create(ctx, mc); err != nil {
		t.Fatalf("Failed to create Hub cluster %s: %v", name, err)
	}

	// Wait for cluster controller to reconcile and set state to Ready first
	err := wait.PollUntilContextTimeout(ctx, 100*time.Millisecond, 15*time.Second, true, func(ctx context.Context) (bool, error) {
		var got clusterv1alpha1.ManagedCluster
		if err := e.Client.Get(ctx, types.NamespacedName{Name: name}, &got); err != nil {
			return false, nil
		}
		return got.Status.State == clusterv1alpha1.ClusterReady, nil
	})
	if err != nil {
		t.Logf("Warning: cluster %s may not have been reconciled to Ready state", name)
	}

	// Update status with resources (after controller has reconciled)
	e.UpdateClusterStatus(t, name, "10", "10Gi")

	return mc
}

// CreateEdgeCluster creates an Edge-mode ManagedCluster with an agent for testing
func (e *TestEnvironment) CreateEdgeCluster(t *testing.T, name string, labels map[string]string) (*clusterv1alpha1.ManagedCluster, *cluster.Agent) {
	return e.CreateEdgeClusterOn(t, name, labels, "edge-1")
}

// CreateEdgeClusterOn maps one ManagedCluster to one physical Edge API server.
func (e *TestEnvironment) CreateEdgeClusterOn(t *testing.T, name string, labels map[string]string, edgeName string) (*clusterv1alpha1.ManagedCluster, *cluster.Agent) {
	ctx := e.Context()
	edgeConfig := e.EdgeConfigs[edgeName]
	edgeClient := e.EdgeClients[edgeName]
	if edgeConfig == nil || edgeClient == nil {
		t.Fatalf("%s kubeconfig must identify an independent Edge cluster", edgeName)
	}
	mc := &clusterv1alpha1.ManagedCluster{
		ObjectMeta: metav1.ObjectMeta{
			Name:   name,
			Labels: labels,
		},
		Spec: clusterv1alpha1.ManagedClusterSpec{
			ConnectionMode: clusterv1alpha1.ClusterConnectionModeEdge,
			APIServer:      edgeConfig.Host,
			// The fixture stands for a cluster an administrator adopted;
			// an unadopted cluster never becomes Ready.
			Adopted: true,
		},
	}

	// Delete if exists
	_ = e.Client.Delete(ctx, mc)
	wait.PollUntilContextTimeout(ctx, 100*time.Millisecond, 5*time.Second, true, func(ctx context.Context) (bool, error) {
		err := e.Client.Get(ctx, types.NamespacedName{Name: name}, &clusterv1alpha1.ManagedCluster{})
		return client.IgnoreNotFound(err) == nil && err != nil, nil
	})

	if err := e.Client.Create(ctx, mc); err != nil {
		t.Fatalf("Failed to create Edge cluster %s: %v", name, err)
	}

	// This host-process fixture emulates projected registration using real cluster
	// credentials. Pod-only Agent.Register is exercised by deployment acceptance.
	sum := sha256.Sum256([]byte(name))
	tokenID := fmt.Sprintf("%x", sum)[:6]
	tokenSecret := "1234567890abcdef"
	token := tokenID + "." + tokenSecret
	bootstrap := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "bootstrap-token-" + tokenID, Namespace: "kube-system", Annotations: map[string]string{"cluster.kumquat.io/bootstrap-cluster-name": name}}, Type: bootstrapapi.SecretTypeBootstrapToken, Data: map[string][]byte{
		bootstrapapi.BootstrapTokenIDKey: []byte(tokenID), bootstrapapi.BootstrapTokenSecretKey: []byte(tokenSecret), bootstrapapi.BootstrapTokenUsageAuthentication: []byte("true"), bootstrapapi.BootstrapTokenExtraGroupsKey: []byte("system:bootstrappers:engine-agent:" + name), bootstrapapi.BootstrapTokenExpirationKey: []byte(time.Now().Add(time.Hour).Format(time.RFC3339)),
	}}
	_ = e.Client.Delete(ctx, bootstrap)
	if err := e.Client.Create(ctx, bootstrap); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Client.Delete(context.Background(), bootstrap) })
	tokenPath := filepath.Join(t.TempDir(), "bootstrap-token")
	if err := os.WriteFile(tokenPath, []byte(token), 0600); err != nil {
		t.Fatal(err)
	}
	caPath := filepath.Join(t.TempDir(), "tunnel-ca.crt")
	if err := os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: e.MockTunnelServer.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	agent := cluster.NewAgent(cluster.AgentOptions{TunnelCAFile: caPath, ClusterName: name, TunnelURL: e.MockTunnelServer.URL, HubURL: e.Config.Host, BootstrapTokenFile: tokenPath, HeartbeatInterval: 2 * time.Second})
	agent.HubClient = e.Client
	agent.HubConfig = e.Config

	// Update cluster with credentials for the tunnel
	err := wait.PollUntilContextTimeout(ctx, 100*time.Millisecond, 10*time.Second, true, func(ctx context.Context) (bool, error) {
		var got clusterv1alpha1.ManagedCluster
		if err := e.Client.Get(ctx, types.NamespacedName{Name: name}, &got); err != nil {
			return false, nil
		}
		if got.Annotations == nil {
			got.Annotations = make(map[string]string)
		}
		// Set credentials annotations (base64 encoded where needed)
		if edgeConfig.BearerToken != "" {
			got.Annotations[constants.AnnotationCredentialsToken] = edgeConfig.BearerToken
		}
		if len(edgeConfig.CAData) > 0 {
			got.Annotations[constants.AnnotationCredentialsCA] = base64.StdEncoding.EncodeToString(edgeConfig.CAData)
		}
		if len(edgeConfig.CertData) > 0 {
			got.Annotations["cluster.kumquat.io/credentials-cert"] = base64.StdEncoding.EncodeToString(edgeConfig.CertData)
		}
		if len(edgeConfig.KeyData) > 0 {
			got.Annotations["cluster.kumquat.io/credentials-key"] = base64.StdEncoding.EncodeToString(edgeConfig.KeyData)
		}
		got.Annotations[constants.AnnotationAPIServerURL] = edgeConfig.Host
		got.Spec.APIServer = edgeConfig.Host
		got.Annotations[constants.AnnotationCredentialsHash] = fixtureCredentialsHash(got.Annotations)
		return e.Client.Update(ctx, &got) == nil, nil
	})
	if err != nil {
		t.Fatalf("Failed to update Edge cluster credentials: %v", err)
	}

	// Start agent heartbeat in background (this updates LastKeepAliveTime)
	agentCtx, agentCancel := context.WithCancel(ctx)
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-agentCtx.Done():
				return
			case <-ticker.C:
				// Send heartbeat
				var latest clusterv1alpha1.ManagedCluster
				if err := e.Client.Get(agentCtx, types.NamespacedName{Name: name}, &latest); err == nil {
					now := metav1.Now()
					latest.Status.LastKeepAliveTime = &now
					_ = e.Client.Status().Update(agentCtx, &latest)
				}
			}
		}
	}()

	// Register cleanup for agent
	t.Cleanup(func() {
		agentCancel()
	})

	// Start tunnel connection to the mock server
	go func() {
		// In a real scenario, this would establish a WebSocket connection
		// For e2e test, the tunnel server already handles requests through mockTunnelServer
		_ = agent.StartTunnel(agentCtx)
	}()

	// Update cluster status with resources
	e.UpdateClusterStatus(t, name, "10", "10Gi")

	// Wait for cluster to become Ready
	err = wait.PollUntilContextTimeout(ctx, 1*time.Second, 30*time.Second, true, func(ctx context.Context) (bool, error) {
		var got clusterv1alpha1.ManagedCluster
		if err := e.Client.Get(ctx, types.NamespacedName{Name: name}, &got); err != nil {
			return false, nil
		}
		return got.Status.State == clusterv1alpha1.ClusterReady && e.TunnelServer.HasSession(name), nil
	})
	if err != nil {
		t.Fatalf("Edge cluster %s did not become Ready: %v", name, err)
	}

	return mc, agent
}

// UpdateClusterStatus updates a cluster's status with resources and marks it as Ready
func (e *TestEnvironment) UpdateClusterStatus(t *testing.T, name, cpu, memory string) {
	ctx := e.Context()
	// Update status with retry for conflict resolution - increased timeout for stability
	err := wait.PollUntilContextTimeout(ctx, 200*time.Millisecond, 30*time.Second, true, func(ctx context.Context) (bool, error) {
		var latest clusterv1alpha1.ManagedCluster
		if err := e.Client.Get(ctx, types.NamespacedName{Name: name}, &latest); err != nil {
			return false, nil
		}
		latest.Status.ResourceSummary = []clusterv1alpha1.ResourceSummary{
			{
				Allocatable: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse(cpu),
					corev1.ResourceMemory: resource.MustParse(memory),
				},
				Allocated: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("0"),
					corev1.ResourceMemory: resource.MustParse("0"),
				},
			},
		}
		latest.Status.State = clusterv1alpha1.ClusterReady
		return e.Client.Status().Update(ctx, &latest) == nil, nil
	})
	if err != nil {
		t.Logf("Failed to update cluster status for %s: %v", name, err)
		t.FailNow()
	}

	// Verify the status was actually set - increased timeout
	err = wait.PollUntilContextTimeout(ctx, 200*time.Millisecond, 10*time.Second, true, func(ctx context.Context) (bool, error) {
		var latest clusterv1alpha1.ManagedCluster
		if err := e.Client.Get(ctx, types.NamespacedName{Name: name}, &latest); err != nil {
			return false, nil
		}
		return latest.Status.State == clusterv1alpha1.ClusterReady && len(latest.Status.ResourceSummary) > 0, nil
	})
	if err != nil {
		t.Logf("Warning: cluster %s status may not have been properly set", name)
	}
}

// UpdateClusterStatusWithAllocation updates a cluster's status with specific resource allocation
func (e *TestEnvironment) UpdateClusterStatusWithAllocation(t *testing.T, name, allocatableCPU, allocatableMemory, allocatedCPU, allocatedMemory string) {
	ctx := e.Context()
	err := wait.PollUntilContextTimeout(ctx, 200*time.Millisecond, 30*time.Second, true, func(ctx context.Context) (bool, error) {
		var latest clusterv1alpha1.ManagedCluster
		if err := e.Client.Get(ctx, types.NamespacedName{Name: name}, &latest); err != nil {
			return false, nil
		}
		latest.Status.ResourceSummary = []clusterv1alpha1.ResourceSummary{
			{
				Allocatable: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse(allocatableCPU),
					corev1.ResourceMemory: resource.MustParse(allocatableMemory),
				},
				Allocated: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse(allocatedCPU),
					corev1.ResourceMemory: resource.MustParse(allocatedMemory),
				},
			},
		}
		latest.Status.State = clusterv1alpha1.ClusterReady
		return e.Client.Status().Update(ctx, &latest) == nil, nil
	})
	if err != nil {
		t.Logf("Failed to update cluster status with allocation for %s: %v", name, err)
		t.FailNow()
	}
}

// DeleteCluster deletes a test ManagedCluster outright. Test clusters have
// no agent to stop and no workloads to move, so the protection finalizer,
// which would hold a Ready cluster, is dropped.
func (e *TestEnvironment) DeleteCluster(name string) {
	ctx := e.Context()
	mc := &clusterv1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: name}}
	_ = e.Client.Delete(ctx, mc)
	if err := e.Client.Get(ctx, client.ObjectKey{Name: name}, mc); err == nil && len(mc.Finalizers) > 0 {
		before := mc.DeepCopy()
		mc.Finalizers = nil
		_ = e.Client.Patch(ctx, mc, client.MergeFrom(before))
	}
}

// CreateApplication creates an Application for testing
func (e *TestEnvironment) CreateApplication(t *testing.T, app *appsv1alpha1.Application) {
	ctx := e.Context()
	if app.Labels == nil {
		app.Labels = map[string]string{}
	}
	app.Labels[kumlabels.ApplicationIDKey] = "e2e-" + app.Name
	app.Labels[kumlabels.WorkspaceIDKey] = "e2e-" + app.Namespace
	// Delete if exists
	_ = e.Client.Delete(ctx, app)
	wait.PollUntilContextTimeout(ctx, 100*time.Millisecond, 5*time.Second, true, func(ctx context.Context) (bool, error) {
		err := e.Client.Get(ctx, types.NamespacedName{Name: app.Name, Namespace: app.Namespace}, &appsv1alpha1.Application{})
		return client.IgnoreNotFound(err) == nil && err != nil, nil
	})

	// Also delete underlying workload if exists (to avoid immutable field errors)
	switch app.Spec.Workload.Kind {
	case "Deployment":
		deploy := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: app.Name, Namespace: app.Namespace}}
		_ = e.Client.Delete(ctx, deploy)
	case "StatefulSet":
		sts := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: app.Name, Namespace: app.Namespace}}
		_ = e.Client.Delete(ctx, sts)
	case "DaemonSet":
		ds := &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: app.Name, Namespace: app.Namespace}}
		_ = e.Client.Delete(ctx, ds)
	case "Job":
		job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: app.Name, Namespace: app.Namespace}}
		_ = e.Client.Delete(ctx, job)
	case "CronJob":
		cj := &batchv1.CronJob{ObjectMeta: metav1.ObjectMeta{Name: app.Name, Namespace: app.Namespace}}
		_ = e.Client.Delete(ctx, cj)
	}
	// Also delete PDB if resiliency is set
	if app.Spec.Resiliency != nil {
		pdb := &policyv1.PodDisruptionBudget{ObjectMeta: metav1.ObjectMeta{Name: app.Name, Namespace: app.Namespace}}
		_ = e.Client.Delete(ctx, pdb)
	}
	// Wait a bit for deletion to propagate
	time.Sleep(500 * time.Millisecond)

	if err := e.Client.Create(ctx, app); err != nil {
		t.Fatalf("Failed to create application %s: %v", app.Name, err)
	}
}

// DeleteApplication deletes an Application
func (e *TestEnvironment) DeleteApplication(name, namespace string) {
	ctx := e.Context()
	app := &appsv1alpha1.Application{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace}}
	_ = e.Client.Delete(ctx, app)
}

// WaitForApplicationScheduled waits for an application to be scheduled
func (e *TestEnvironment) WaitForApplicationScheduled(t *testing.T, name, namespace string, timeout time.Duration) *appsv1alpha1.Application {
	ctx := e.Context()
	var app appsv1alpha1.Application
	err := wait.PollUntilContextTimeout(ctx, 1*time.Second, timeout, true, func(ctx context.Context) (bool, error) {
		if err := e.Client.Get(ctx, types.NamespacedName{Name: name, Namespace: namespace}, &app); err != nil {
			return false, nil
		}
		return len(app.Status.Placement.Topology) > 0, nil
	})
	if err != nil {
		t.Fatalf("Application %s/%s was not scheduled within %v", namespace, name, timeout)
	}
	return &app
}

// WaitForClusterState waits for a cluster to reach a specific state
func (e *TestEnvironment) WaitForClusterState(t *testing.T, name string, state clusterv1alpha1.ClusterState, timeout time.Duration) *clusterv1alpha1.ManagedCluster {
	ctx := e.Context()
	var cluster clusterv1alpha1.ManagedCluster
	err := wait.PollUntilContextTimeout(ctx, 500*time.Millisecond, timeout, true, func(ctx context.Context) (bool, error) {
		if err := e.Client.Get(ctx, types.NamespacedName{Name: name}, &cluster); err != nil {
			return false, nil
		}
		return cluster.Status.State == state, nil
	})
	if err != nil {
		t.Fatalf("Cluster %s did not reach state %s within %v", name, state, timeout)
	}
	return &cluster
}

// WaitForClusterSecret waits for the Edge credentials secret to be created
func (e *TestEnvironment) WaitForClusterSecret(t *testing.T, clusterName string, timeout time.Duration) *corev1.Secret {
	ctx := e.Context()
	secretName := fmt.Sprintf("cluster-creds-%s", clusterName)
	var secret corev1.Secret
	err := wait.PollUntilContextTimeout(ctx, 500*time.Millisecond, timeout, true, func(ctx context.Context) (bool, error) {
		if err := e.Client.Get(ctx, types.NamespacedName{Name: secretName, Namespace: TestNamespace}, &secret); err != nil {
			return false, nil
		}
		return len(secret.Data) > 0, nil
	})
	if err != nil {
		t.Fatalf("Cluster secret %s was not created within %v", secretName, timeout)
	}
	return &secret
}

// PatchClusterAnnotations patches annotations on a ManagedCluster
func (e *TestEnvironment) PatchClusterAnnotations(t *testing.T, name string, annotations map[string]string) {
	ctx := e.Context()
	err := wait.PollUntilContextTimeout(ctx, 200*time.Millisecond, 10*time.Second, true, func(ctx context.Context) (bool, error) {
		var cluster clusterv1alpha1.ManagedCluster
		if err := e.Client.Get(ctx, types.NamespacedName{Name: name}, &cluster); err != nil {
			return false, nil
		}
		if cluster.Annotations == nil {
			cluster.Annotations = map[string]string{}
		}
		for k, v := range annotations {
			cluster.Annotations[k] = v
		}
		cluster.Annotations[constants.AnnotationCredentialsHash] = fixtureCredentialsHash(cluster.Annotations)
		return e.Client.Update(ctx, &cluster) == nil, nil
	})
	if err != nil {
		t.Fatalf("Failed to patch annotations for cluster %s: %v", name, err)
	}
}

// CreateClusterSecret creates a secret in the test namespace for hub cluster auth
func (e *TestEnvironment) CreateClusterSecret(t *testing.T, name string) *corev1.Secret {
	ctx := e.Context()
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: TestNamespace,
		},
		Data: map[string][]byte{},
	}
	if e.Config.BearerToken != "" {
		secret.Data["token"] = []byte(e.Config.BearerToken)
	}
	if e.Config.TLSClientConfig.CAData != nil {
		secret.Data["caData"] = e.Config.TLSClientConfig.CAData
	}
	if e.Config.TLSClientConfig.CertData != nil {
		secret.Data["certData"] = e.Config.TLSClientConfig.CertData
	}
	if e.Config.TLSClientConfig.KeyData != nil {
		secret.Data["keyData"] = e.Config.TLSClientConfig.KeyData
	}
	_ = e.Client.Delete(ctx, secret)
	if err := e.Client.Create(ctx, secret); err != nil {
		t.Fatalf("Failed to create cluster secret %s: %v", name, err)
	}
	return secret
}

// runnableFunc wraps a function to implement the Runnable interface
type runnableFunc struct {
	fn func(context.Context) error
}

func (r *runnableFunc) Start(ctx context.Context) error {
	return r.fn(ctx)
}

func loadCredentialData(cfg *rest.Config) error {
	raw := clientcmdapi.NewConfig()
	raw.Clusters["test"] = &clientcmdapi.Cluster{CertificateAuthority: cfg.CAFile, CertificateAuthorityData: cfg.CAData}
	raw.AuthInfos["test"] = &clientcmdapi.AuthInfo{ClientCertificate: cfg.CertFile, ClientCertificateData: cfg.CertData, ClientKey: cfg.KeyFile, ClientKeyData: cfg.KeyData}
	if err := clientcmdapi.FlattenConfig(raw); err != nil {
		return err
	}
	cfg.CAData = raw.Clusters["test"].CertificateAuthorityData
	cfg.CertData = raw.AuthInfos["test"].ClientCertificateData
	cfg.KeyData = raw.AuthInfos["test"].ClientKeyData
	if cfg.BearerToken == "" && cfg.BearerTokenFile != "" {
		data, err := os.ReadFile(cfg.BearerTokenFile)
		if err != nil {
			return err
		}
		cfg.BearerToken = strings.TrimSpace(string(data))
	}
	return nil
}

func fixtureCredentialsHash(creds map[string]string) string {
	h := sha256.New()
	for _, key := range []string{constants.AnnotationAPIServerURL, constants.AnnotationCredentialsCA, constants.AnnotationCredentialsCert, constants.AnnotationCredentialsKey, constants.AnnotationCredentialsToken} {
		_, _ = h.Write([]byte(key))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(creds[key]))
		_, _ = h.Write([]byte{0})
	}
	return fmt.Sprintf("sha256:%x", h.Sum(nil))
}
func configureEdgeServiceAccount(ctx context.Context, cfg *rest.Config) error {
	c, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return err
	}
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: TestNamespace}}
	if _, err := c.CoreV1().Namespaces().Create(ctx, ns, metav1.CreateOptions{}); client.IgnoreAlreadyExists(err) != nil {
		return err
	}
	sa := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "kumquat-e2e-edge-agent", Namespace: TestNamespace}}
	if _, err := c.CoreV1().ServiceAccounts(TestNamespace).Create(ctx, sa, metav1.CreateOptions{}); client.IgnoreAlreadyExists(err) != nil {
		return err
	}
	binding := &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: sa.Name}, RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "cluster-admin"}, Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Name: sa.Name, Namespace: TestNamespace}}}
	if _, err := c.RbacV1().ClusterRoleBindings().Create(ctx, binding, metav1.CreateOptions{}); client.IgnoreAlreadyExists(err) != nil {
		return err
	}
	expiration := int64(7200)
	token, err := c.CoreV1().ServiceAccounts(TestNamespace).CreateToken(ctx, sa.Name, &authv1.TokenRequest{Spec: authv1.TokenRequestSpec{ExpirationSeconds: &expiration}}, metav1.CreateOptions{})
	if err != nil {
		return err
	}
	cfg.BearerToken = token.Status.Token
	cfg.CertData = nil
	cfg.CertFile = ""
	cfg.KeyData = nil
	cfg.KeyFile = ""
	return nil
}
