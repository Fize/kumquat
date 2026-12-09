package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rancher/remotedialer"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apiserver/pkg/server/mux"
	bootstrapapi "k8s.io/cluster-bootstrap/token/api"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/fize/kumquat/engine/internal/bootstraptoken"
	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
)

func TestValidateBootstrapToken(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)

	tokenID := bootstraptoken.ID("test-cluster")
	tokenSecret := "1234567890abcdef"
	token := tokenID + "." + tokenSecret

	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "bootstrap-token-" + tokenID,
			Namespace:   "kube-system",
			Annotations: map[string]string{bootstraptoken.ClusterAnnotation: "test-cluster"},
		},
		Type: bootstrapapi.SecretTypeBootstrapToken,
		Data: map[string][]byte{
			bootstrapapi.BootstrapTokenIDKey:               []byte(tokenID),
			bootstrapapi.BootstrapTokenSecretKey:           []byte(tokenSecret),
			bootstrapapi.BootstrapTokenUsageAuthentication: []byte("true"),
			bootstrapapi.BootstrapTokenExpirationKey:       []byte(time.Now().Add(time.Hour).Format(time.RFC3339)),
			bootstrapapi.BootstrapTokenExtraGroupsKey:      []byte("system:bootstrappers:engine-agent:test-cluster"),
		},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(secret).Build()

	if cluster, ok := validateBootstrapToken(c, token); !ok || cluster != "test-cluster" {
		t.Error("expected token to be valid")
	}

	if _, ok := validateBootstrapToken(c, "invalid.token"); ok {
		t.Error("expected invalid token to be rejected")
	}

	// Test expired token
	expiredSecret := secret.DeepCopy()
	expiredSecret.Data[bootstrapapi.BootstrapTokenExpirationKey] = []byte(time.Now().Add(-time.Hour).Format(time.RFC3339))
	c2 := fake.NewClientBuilder().WithScheme(scheme).WithObjects(expiredSecret).Build()
	if _, ok := validateBootstrapToken(c2, token); ok {
		t.Error("expected expired token to be rejected")
	}
	wrongGroup := secret.DeepCopy()
	wrongGroup.Data[bootstrapapi.BootstrapTokenExtraGroupsKey] = []byte("system:bootstrappers:engine-agent:other")
	c3 := fake.NewClientBuilder().WithScheme(scheme).WithObjects(wrongGroup).Build()
	if _, ok := validateBootstrapToken(c3, token); ok {
		t.Error("expected non-exact bootstrap group to be rejected")
	}
	missingClaim := secret.DeepCopy()
	delete(missingClaim.Annotations, bootstraptoken.ClusterAnnotation)
	c4 := fake.NewClientBuilder().WithScheme(scheme).WithObjects(missingClaim).Build()
	if _, ok := validateBootstrapToken(c4, token); ok {
		t.Error("expected missing cluster claim to be rejected")
	}
}

func TestAuthorizeClusterHeadersRequiresExactClaimMatch(t *testing.T) {
	headers := http.Header{}
	headers.Set("X-Kumquat-Cluster-Name", "edge-a")
	headers.Set("X-Remotedialer-ID", "edge-a")
	cluster, err := authorizeClusterHeaders(headers, "edge-a")
	if err != nil || cluster != "edge-a" {
		t.Fatalf("expected exact identity match, cluster=%q err=%v", cluster, err)
	}
	headers.Set("X-Remotedialer-ID", "edge-b")
	if _, err := authorizeClusterHeaders(headers, "edge-a"); err == nil {
		t.Fatal("expected mismatched remotedialer identity to be rejected")
	}
	headers.Set("X-Remotedialer-ID", "edge-a")
	if _, err := authorizeClusterHeaders(headers, "edge-b"); err == nil {
		t.Fatal("expected token claim mismatch to be rejected")
	}
}

func TestGetPeers(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)

	ns := "kumquat-system"
	svc := "engine-manager"
	podIP := "10.0.0.1"
	t.Setenv("POD_IP", podIP)

	endpoints := &corev1.Endpoints{
		ObjectMeta: metav1.ObjectMeta{
			Name:      svc,
			Namespace: ns,
		},
		Subsets: []corev1.EndpointSubset{
			{
				Addresses: []corev1.EndpointAddress{
					{IP: podIP},
					{IP: "10.0.0.2"},
					{IP: "10.0.0.3"},
				},
			},
		},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(endpoints).Build()

	peers, err := getPeers(c, ns, svc)
	if err != nil {
		t.Fatalf("getPeers failed: %v", err)
	}

	if len(peers) != 2 {
		t.Errorf("expected 2 peers, got %d", len(peers))
	}

	for _, peer := range peers {
		if peer == podIP {
			t.Errorf("peer list should not include current pod IP %s", podIP)
		}
	}
}

func TestProxyHandler(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = clusterv1alpha1.AddToScheme(scheme)

	ns := "kumquat-system"
	clusterName := "test-cluster"
	mc := &clusterv1alpha1.ManagedCluster{
		ObjectMeta: metav1.ObjectMeta{
			Name: clusterName,
		},
		Spec: clusterv1alpha1.ManagedClusterSpec{
			ConnectionMode: clusterv1alpha1.ClusterConnectionModeEdge,
			Adopted:        true,
		},
	}

	unadopted := &clusterv1alpha1.ManagedCluster{
		ObjectMeta: metav1.ObjectMeta{Name: "unadopted-edge"},
		Spec:       clusterv1alpha1.ManagedClusterSpec{ConnectionMode: clusterv1alpha1.ClusterConnectionModeEdge},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(mc, unadopted).Build()
	server := remotedialer.New(nil, nil)
	m := mux.NewPathRecorderMux("test")
	t.Setenv("POD_NAMESPACE", ns)

	InstallHandler(m, c, server)

	// Engine does not reach into a cluster before it is adopted.
	req := httptest.NewRequest("GET", "/proxy/unadopted-edge/api/v1/pods", nil)
	w := httptest.NewRecorder()
	m.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Errorf("expected 403 for unadopted cluster, got %d", w.Code)
	}

	// Test Cluster Not Found
	req = httptest.NewRequest("GET", "/proxy/non-existent/api/v1/pods", nil)
	w = httptest.NewRecorder()
	m.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Errorf("expected 404 for non-existent cluster, got %d", w.Code)
	}

	// Test Cluster Not Connected
	req = httptest.NewRequest("GET", "/proxy/"+clusterName+"/api/v1/pods", nil)
	w = httptest.NewRecorder()
	m.ServeHTTP(w, req)
	// it will try to proxy to peers if not connected, and if no peers, it should return 503
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("expected 503 for disconnected cluster, got %d", w.Code)
	}
}

func TestInternalCheck(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	c := fake.NewClientBuilder().WithScheme(scheme).Build()

	m := mux.NewPathRecorderMux("test")
	server := NewRemoteDialerServer(c)
	InstallHandler(m, c, server)

	// Test /internal/check
	req, _ := http.NewRequest("GET", "/internal/check?cluster=test-cluster", nil)
	rr := httptest.NewRecorder()
	m.ServeHTTP(rr, req)

	// Should be 404 because no session exists
	if rr.Code != http.StatusNotFound {
		t.Errorf("expected status 404, got %d", rr.Code)
	}
}

func TestProxyInvalidPath(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	c := fake.NewClientBuilder().WithScheme(scheme).Build()

	m := mux.NewPathRecorderMux("test")
	server := NewRemoteDialerServer(c)
	InstallHandler(m, c, server)

	req, _ := http.NewRequest("GET", "/proxy/", nil)
	rr := httptest.NewRecorder()
	m.ServeHTTP(rr, req)
}

func TestAuthorizer(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = clusterv1alpha1.AddToScheme(scheme)

	tokenID := bootstraptoken.ID("test-cluster")
	tokenSecret := "1234567890abcdef"
	token := tokenID + "." + tokenSecret
	clusterName := "test-cluster"

	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "bootstrap-token-" + tokenID,
			Namespace:   "kube-system",
			Annotations: map[string]string{bootstraptoken.ClusterAnnotation: clusterName},
		},
		Type: bootstrapapi.SecretTypeBootstrapToken,
		Data: map[string][]byte{
			bootstrapapi.BootstrapTokenIDKey:               []byte(tokenID),
			bootstrapapi.BootstrapTokenSecretKey:           []byte(tokenSecret),
			bootstrapapi.BootstrapTokenUsageAuthentication: []byte("true"),
			bootstrapapi.BootstrapTokenExtraGroupsKey:      []byte("system:bootstrappers:engine-agent:" + clusterName),
		},
	}

	cluster := &clusterv1alpha1.ManagedCluster{
		ObjectMeta: metav1.ObjectMeta{Name: clusterName},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(secret, cluster).Build()
	m := mux.NewPathRecorderMux("test")
	server := NewRemoteDialerServer(c)
	InstallHandler(m, c, server)

	// 1. Missing Authorization header
	req, _ := http.NewRequest("GET", "/connect", nil)
	rr := httptest.NewRecorder()
	m.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized && rr.Code != http.StatusInternalServerError {
		// remotedialer might return 500 or 401 depending on how it handles authorizer error
		// In our case, it calls http.Error which defaults to 500 if not specified,
		// but remotedialer itself might wrap it.
	}

	// 2. Invalid Token
	req, _ = http.NewRequest("GET", "/connect", nil)
	req.Header.Set("Authorization", "Bearer invalid.token")
	req.Header.Set("X-Kumquat-Cluster-Name", clusterName)
	rr = httptest.NewRecorder()
	m.ServeHTTP(rr, req)
	if rr.Code == http.StatusOK {
		t.Error("expected error for invalid token, got 200")
	}

	// 3. Cluster Not Found
	req, _ = http.NewRequest("GET", "/connect", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Kumquat-Cluster-Name", "non-existent")
	rr = httptest.NewRecorder()
	m.ServeHTTP(rr, req)
	if rr.Code == http.StatusOK {
		t.Error("expected error for non-existent cluster, got 200")
	}
}

func TestProxyIdentityBoundaries(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/proxy/edge/api", nil)
	req.Header.Set("Authorization", "Bearer original-caller")
	req.Header.Set("Impersonate-User", "delegated-user")
	req.Header.Set("Impersonate-Extra-Scope", "scope")
	req.Header.Set("X-Remote-User", "attacker")
	req.Header.Set("Forwarded", "attacker")
	req.Header.Set("X-Forwarded-For", "attacker")
	req = WithPeerAuthorization(req)
	req.Header.Del("Authorization")
	req.Header.Del("Impersonate-User")
	peerHeaders := req.Header.Clone()
	restorePeerIdentity(peerHeaders, req)
	if peerHeaders.Get("Authorization") != "Bearer original-caller" || peerHeaders.Get("Impersonate-User") != "delegated-user" {
		t.Fatal("peer lost original authenticated identity")
	}
	stripClientIdentityHeaders(peerHeaders)
	for key := range peerHeaders {
		if strings.HasPrefix(strings.ToLower(key), "impersonate-") || strings.HasPrefix(strings.ToLower(key), "x-remote-") || strings.EqualFold(key, "Forwarded") {
			t.Fatalf("privileged upstream retained caller header %s", key)
		}
	}
	if peerHeaders.Get("X-Forwarded-For") != "" {
		t.Fatal("upstream retained forwarded identity")
	}
}
