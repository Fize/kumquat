package cluster

import (
	"context"
	"fmt"
	"net"
	"testing"

	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	"github.com/fize/kumquat/engine/pkg/constants"
	"github.com/rancher/remotedialer"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

type mockTunnelServer struct {
	hasSession bool
}

func (m *mockTunnelServer) HasSession(clientKey string) bool {
	return m.hasSession
}

func (m *mockTunnelServer) Dialer(clientKey string) remotedialer.Dialer {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		return nil, fmt.Errorf("not implemented")
	}
}

func TestBuildHubModeConfigUsesInClusterIdentityWithoutSecret(t *testing.T) {
	original := inClusterConfig
	t.Cleanup(func() { inClusterConfig = original })
	inClusterConfig = func() (*rest.Config, error) {
		return &rest.Config{Host: "https://kubernetes.default.svc"}, nil
	}

	manager := &ClientManager{}
	config, err := manager.buildHubModeConfig(context.Background(), &clusterv1alpha1.ManagedCluster{
		ObjectMeta: metav1.ObjectMeta{Name: "local-hub"},
		Spec: clusterv1alpha1.ManagedClusterSpec{
			ConnectionMode: clusterv1alpha1.ClusterConnectionModeHub,
			APIServer:      clusterv1alpha1.LocalAPIServer,
		},
	})
	if err != nil {
		t.Fatalf("build local Hub config: %v", err)
	}
	if config.Host != "https://kubernetes.default.svc" {
		t.Fatalf("expected in-cluster host, got %q", config.Host)
	}
}

func TestBuildHubModeConfigRejectsMissingRemoteSecret(t *testing.T) {
	manager := &ClientManager{}
	_, err := manager.buildHubModeConfig(context.Background(), &clusterv1alpha1.ManagedCluster{
		ObjectMeta: metav1.ObjectMeta{Name: "misconfigured-remote"},
		Spec: clusterv1alpha1.ManagedClusterSpec{
			ConnectionMode: clusterv1alpha1.ClusterConnectionModeHub,
			APIServer:      "https://remote.example.test:6443",
		},
	})
	if err == nil {
		t.Fatal("remote Hub cluster without secretRef must be rejected")
	}
}

func TestClientManager_GetClient(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = clusterv1alpha1.AddToScheme(scheme)

	ns := "kumquat-system"

	// Mock ClientCreator to avoid actual rest.Config usage
	mockClientCreator := func(config *rest.Config, options client.Options) (client.Client, error) {
		return fake.NewClientBuilder().WithScheme(scheme).Build(), nil
	}

	tests := []struct {
		name        string
		clusterName string
		objects     []client.Object
		connected   bool
		wantErr     bool
	}{
		{
			name:        "Hub Mode - Success",
			clusterName: "hub-cluster",
			objects: []client.Object{
				&clusterv1alpha1.ManagedCluster{
					ObjectMeta: metav1.ObjectMeta{Name: "hub-cluster"},
					Spec: clusterv1alpha1.ManagedClusterSpec{
						ConnectionMode: clusterv1alpha1.ClusterConnectionModeHub,
						APIServer:      "https://localhost:6443",
						SecretRef:      &corev1.LocalObjectReference{Name: "hub-secret"},
					},
				},
				&corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{Name: "hub-secret", Namespace: ns},
					Data:       map[string][]byte{"token": []byte("test-token")},
				},
			},
			wantErr: false,
		},
		{
			name:        "Hub Mode - Missing Secret",
			clusterName: "hub-missing-secret",
			objects: []client.Object{
				&clusterv1alpha1.ManagedCluster{
					ObjectMeta: metav1.ObjectMeta{Name: "hub-missing-secret"},
					Spec: clusterv1alpha1.ManagedClusterSpec{
						ConnectionMode: clusterv1alpha1.ClusterConnectionModeHub,
						APIServer:      "https://localhost:6443",
						SecretRef:      &corev1.LocalObjectReference{Name: "non-existent"},
					},
				},
			},
			wantErr: true,
		},
		{
			name:        "Edge Mode - Connected",
			clusterName: "edge-connected",
			objects: []client.Object{
				&clusterv1alpha1.ManagedCluster{
					ObjectMeta: metav1.ObjectMeta{Name: "edge-connected"},
					Spec: clusterv1alpha1.ManagedClusterSpec{
						ConnectionMode: clusterv1alpha1.ClusterConnectionModeEdge,
					},
				},
			},
			connected: true,
			wantErr:   false,
		},
		{
			name:        "Edge Mode - Disconnected",
			clusterName: "edge-disconnected",
			objects: []client.Object{
				&clusterv1alpha1.ManagedCluster{
					ObjectMeta: metav1.ObjectMeta{Name: "edge-disconnected"},
					Spec: clusterv1alpha1.ManagedClusterSpec{
						ConnectionMode: clusterv1alpha1.ClusterConnectionModeEdge,
					},
				},
			},
			connected: false,
			wantErr:   true,
		},
		{
			name:        "Cluster Not Found",
			clusterName: "not-found",
			objects:     []client.Object{},
			wantErr:     true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hubClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(tt.objects...).Build()
			tunnelServer := &mockTunnelServer{hasSession: tt.connected}
			manager := NewClientManager(hubClient, tunnelServer, ns)
			manager.ClientCreator = mockClientCreator

			client, err := manager.GetClient(context.Background(), tt.clusterName)
			if (err != nil) != tt.wantErr {
				t.Errorf("GetClient() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if !tt.wantErr && client == nil {
				t.Error("GetClient() returned nil client without error")
			}
		})
	}
}

func TestReleaseIfStaleDropsClientBuiltFromRotatedCredentials(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = clusterv1alpha1.AddToScheme(scheme)
	ns := "kumquat-system"
	hubClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&clusterv1alpha1.ManagedCluster{
			ObjectMeta: metav1.ObjectMeta{Name: "remote", Annotations: map[string]string{constants.AnnotationCredentialsAppliedHash: "v1"}},
			Spec: clusterv1alpha1.ManagedClusterSpec{
				ConnectionMode: clusterv1alpha1.ClusterConnectionModeHub,
				APIServer:      "https://remote.example.test:6443",
				SecretRef:      &corev1.LocalObjectReference{Name: "remote-creds"},
			},
		},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "remote-creds", Namespace: ns}, Data: map[string][]byte{"token": []byte("t")}},
	).Build()
	manager := NewClientManager(hubClient, &mockTunnelServer{}, ns)
	manager.ClientCreator = func(*rest.Config, client.Options) (client.Client, error) {
		return fake.NewClientBuilder().WithScheme(scheme).Build(), nil
	}
	if manager.ReleaseIfStale("remote", "v2") {
		t.Fatal("nothing cached yet, nothing to release")
	}
	if _, err := manager.GetClient(context.Background(), "remote"); err != nil {
		t.Fatalf("GetClient: %v", err)
	}
	if manager.ReleaseIfStale("remote", "v1") {
		t.Fatal("client built from current credentials must be kept")
	}
	if !manager.ReleaseIfStale("remote", "v2") {
		t.Fatal("client built from rotated credentials must be released")
	}
	manager.mu.RLock()
	_, cached := manager.clusters["remote"]
	manager.mu.RUnlock()
	if cached {
		t.Fatal("released client is still cached")
	}
}
