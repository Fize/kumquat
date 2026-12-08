package apiserver

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"github.com/gorilla/websocket"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fize/kumquat/engine/internal/manager/apiserver/handler"
	storage "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	"github.com/rancher/remotedialer"
	core "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	"k8s.io/apiserver/pkg/authentication/authenticator"
	"k8s.io/apiserver/pkg/authentication/user"
	"k8s.io/apiserver/pkg/authorization/authorizer"
	generic "k8s.io/apiserver/pkg/server"
	"k8s.io/apiserver/pkg/server/mux"
	bootstrap "k8s.io/cluster-bootstrap/token/api"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestProxyAuthenticatedHandlerChain(t *testing.T) {
	const clusterName = "audit-edge"
	var hits atomic.Int32
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("Authorization") != "Bearer stored-token" {
			t.Error("wrong stored credential")
		}
		for key := range r.Header {
			if strings.HasPrefix(strings.ToLower(key), "x-remote-") || strings.HasPrefix(strings.ToLower(key), "x-forwarded-") || strings.HasPrefix(strings.ToLower(key), "impersonate-") || strings.EqualFold(key, "Forwarded") {
				t.Errorf("caller identity forwarded: %s", key)
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()
	scheme := runtime.NewScheme()
	_ = core.AddToScheme(scheme)
	_ = storage.AddToScheme(scheme)
	sum := sha256.Sum256([]byte(clusterName))
	id := fmt.Sprintf("%x", sum)[:6]
	secret := &core.Secret{ObjectMeta: meta.ObjectMeta{Name: "bootstrap-token-" + id, Namespace: "kube-system", Annotations: map[string]string{"cluster.kumquat.io/bootstrap-cluster-name": clusterName}}, Type: bootstrap.SecretTypeBootstrapToken, Data: map[string][]byte{bootstrap.BootstrapTokenSecretKey: []byte("1234567890abcdef"), bootstrap.BootstrapTokenUsageAuthentication: []byte("true"), bootstrap.BootstrapTokenExtraGroupsKey: []byte("system:bootstrappers:engine-agent:" + clusterName)}}
	creds := &core.Secret{ObjectMeta: meta.ObjectMeta{Name: "creds", Namespace: "kumquat-system"}, Data: map[string][]byte{"token": []byte("stored-token"), "caData": pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: upstream.Certificate().Raw})}}
	decoy := creds.DeepCopy()
	decoy.Namespace = "caller-namespace"
	decoy.Data["token"] = []byte("wrong-token")
	mc := &storage.ManagedCluster{ObjectMeta: meta.ObjectMeta{Name: clusterName}, Spec: storage.ManagedClusterSpec{ConnectionMode: storage.ClusterConnectionModeEdge, Adopted: true, SecretRef: &core.LocalObjectReference{Name: "creds"}}, Status: storage.ManagedClusterStatus{APIServerURL: upstream.URL}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(secret, creds, decoy, mc).Build()
	tunnel := handler.NewRemoteDialerServer(c)
	m := mux.NewPathRecorderMux("security")
	handler.InstallHandler(m, c, tunnel)
	cfg := generic.NewRecommendedConfig(serializer.NewCodecFactory(scheme))
	cfg.RequestInfoResolver = &tunnelRequestInfoResolver{delegate: generic.NewRequestInfoResolver(&cfg.Config)}
	cfg.Authentication.Authenticator = authenticator.RequestFunc(func(r *http.Request) (*authenticator.Response, bool, error) {
		token := r.Header.Get("Authorization")
		if token == "Bearer allowed" || token == "Bearer wrong-cluster" {
			return &authenticator.Response{User: &user.DefaultInfo{Name: strings.TrimPrefix(token, "Bearer ")}}, true, nil
		}
		return nil, false, nil
	})
	cfg.Authorization.Authorizer = authorizer.AuthorizerFunc(func(ctx context.Context, a authorizer.Attributes) (authorizer.Decision, string, error) {
		if a.GetUser().GetName() == "allowed" && a.IsResourceRequest() && a.GetAPIGroup() == "cluster.kumquat.io" && a.GetResource() == "clusters" && a.GetSubresource() == "proxy" && a.GetName() == clusterName && a.GetNamespace() == "" && a.GetVerb() == "get" {
			return authorizer.DecisionAllow, "", nil
		}
		return authorizer.DecisionDeny, "no named cluster grant", nil
	})
	cfg.ExternalAddress = "127.0.0.1:443"
	cfg.Complete()
	server := httptest.NewServer(buildHandlerChain(m, &cfg.Config))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	headers := http.Header{"Authorization": []string{"Bearer " + id + ".1234567890abcdef"}, "X-Remotedialer-ID": []string{clusterName}, "X-Kumquat-Cluster-Name": []string{clusterName}}
	go remotedialer.ConnectToProxy(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/connect", headers, func(proto, addr string) bool { return true }, nil, nil)
	deadline := time.Now().Add(10 * time.Second)
	for !tunnel.HasSession(clusterName) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !tunnel.HasSession(clusterName) {
		t.Fatal("authenticated bootstrap tunnel failed")
	}
	for _, tc := range []struct {
		path, token string
		want        int
	}{
		{"/proxy/" + clusterName + "/api/v1/secrets", "", 401},
		{"/internal/check?cluster=" + clusterName, "", 401},
		{"/proxy/" + clusterName + "/api/v1/secrets", "wrong-cluster", 403},
		{"/internal/check?cluster=" + clusterName, "wrong-cluster", 403},
		{"/proxy/other/api/v1/secrets", "allowed", 403},
		{"/proxy/" + clusterName + "/api/v1/secrets?namespace=caller-namespace", "allowed", 200},
		{"/internal/check?cluster=" + clusterName, "allowed", 200},
	} {
		t.Run(tc.path+tc.token, func(t *testing.T) {
			req, _ := http.NewRequest("GET", server.URL+tc.path, nil)
			if tc.token != "" {
				req.Header.Set("Authorization", "Bearer "+tc.token)
			}
			req.Header.Set("X-Remote-User", "attacker")
			req.Header.Set("X-Forwarded-For", "attacker")
			req.Header.Set("Forwarded", "attacker")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != tc.want {
				t.Fatalf("got %d want %d", resp.StatusCode, tc.want)
			}
		})
	}
	if hits.Load() != 1 {
		t.Fatalf("unauthorized requests reached upstream: %d hits", hits.Load())
	}
}

func TestCreateOnlyCallerPassesAuthenticatedTLSPeerProbe(t *testing.T) {
	const clusterName = "create-only-edge"
	scheme := runtime.NewScheme()
	_ = core.AddToScheme(scheme)
	_ = storage.AddToScheme(scheme)
	sum := sha256.Sum256([]byte(clusterName))
	id := fmt.Sprintf("%x", sum)[:6]
	secret := &core.Secret{ObjectMeta: meta.ObjectMeta{Name: "bootstrap-token-" + id, Namespace: "kube-system", Annotations: map[string]string{"cluster.kumquat.io/bootstrap-cluster-name": clusterName}}, Type: bootstrap.SecretTypeBootstrapToken, Data: map[string][]byte{bootstrap.BootstrapTokenSecretKey: []byte("1234567890abcdef"), bootstrap.BootstrapTokenUsageAuthentication: []byte("true"), bootstrap.BootstrapTokenExtraGroupsKey: []byte("system:bootstrappers:engine-agent:" + clusterName)}}
	cluster := &storage.ManagedCluster{ObjectMeta: meta.ObjectMeta{Name: clusterName}, Spec: storage.ManagedClusterSpec{ConnectionMode: storage.ClusterConnectionModeEdge, Adopted: true}}
	client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(secret, cluster).Build()
	tunnel := handler.NewRemoteDialerServer(client)
	newChain := func(target http.Handler) http.Handler {
		cfg := generic.NewRecommendedConfig(serializer.NewCodecFactory(scheme))
		cfg.ExternalAddress = "127.0.0.1:443"
		cfg.RequestInfoResolver = &tunnelRequestInfoResolver{delegate: generic.NewRequestInfoResolver(&cfg.Config)}
		cfg.Authentication.Authenticator = authenticator.RequestFunc(func(r *http.Request) (*authenticator.Response, bool, error) {
			if r.Header.Get("Authorization") != "Bearer create-only" {
				return nil, false, nil
			}
			return &authenticator.Response{User: &user.DefaultInfo{Name: "create-only"}}, true, nil
		})
		cfg.Authorization.Authorizer = authorizer.AuthorizerFunc(func(_ context.Context, a authorizer.Attributes) (authorizer.Decision, string, error) {
			if a.GetUser().GetName() == "create-only" && a.GetName() == clusterName && a.GetAPIGroup() == "cluster.kumquat.io" && a.GetResource() == "clusters" && a.GetSubresource() == "proxy" && a.GetVerb() == "create" {
				return authorizer.DecisionAllow, "", nil
			}
			return authorizer.DecisionDeny, "only named create grant", nil
		})
		cfg.Complete()
		return buildHandlerChain(target, &cfg.Config)
	}
	peerMux := mux.NewPathRecorderMux("peer-create-only")
	handler.InstallHandler(peerMux, client, tunnel)
	peer := httptest.NewTLSServer(newChain(peerMux))
	defer peer.Close()
	roots := x509.NewCertPool()
	roots.AddCert(peer.Certificate())
	tlsConfig := &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	headers := http.Header{"Authorization": []string{"Bearer " + id + ".1234567890abcdef"}, "X-Remotedialer-ID": []string{clusterName}, "X-Kumquat-Cluster-Name": []string{clusterName}}
	dialer := &websocket.Dialer{TLSClientConfig: tlsConfig}
	socket, _, err := dialer.DialContext(ctx, "wss"+strings.TrimPrefix(peer.URL, "https")+"/connect", headers)
	if err != nil {
		t.Fatal(err)
	}
	session := remotedialer.NewClientSession(func(_, _ string) bool { return true }, socket)
	stopped := make(chan struct{})
	go func() { defer close(stopped); _, _ = session.Serve(ctx); session.Close() }()
	// Close only after Serve has started and exited; this avoids the library's
	// ConnectToProxy startup/Close race without changing the authenticated tunnel.
	defer func() { cancel(); _ = socket.Close(); <-stopped }()
	deadline := time.Now().Add(10 * time.Second)
	for !tunnel.HasSession(clusterName) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !tunnel.HasSession(clusterName) {
		t.Fatal("authenticated peer tunnel failed")
	}
	peerClient := &http.Client{Transport: &http.Transport{TLSClientConfig: tlsConfig}}
	// Both HTTP hops execute the production request-info/authentication/RBAC chain;
	// the peer request uses the same constructor as the actual fallback handler.
	first := httptest.NewTLSServer(newChain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probe, err := handler.NewPeerCheckRequest(r, peer.URL+"/internal/check?cluster="+clusterName)
		if err != nil {
			t.Error(err)
			http.Error(w, "probe construction failed", http.StatusInternalServerError)
			return
		}
		response, err := peerClient.Do(probe)
		if err != nil {
			t.Error(err)
			http.Error(w, "verified TLS probe failed", http.StatusServiceUnavailable)
			return
		}
		defer response.Body.Close()
		w.WriteHeader(response.StatusCode)
	})))
	defer first.Close()
	request, _ := http.NewRequest(http.MethodPost, first.URL+"/proxy/"+clusterName+"/api/v1/namespaces/default/pods", nil)
	request.Header.Set("Authorization", "Bearer create-only")
	response, err := first.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("create-only caller lost authorization on peer: %d", response.StatusCode)
	}
	// Prove this identity has no get permission, so the old GET probe fails.
	get, _ := http.NewRequest(http.MethodGet, peer.URL+"/internal/check?cluster="+clusterName, nil)
	get.Header.Set("Authorization", "Bearer create-only")
	denied, err := peerClient.Do(get)
	if err != nil {
		t.Fatal(err)
	}
	denied.Body.Close()
	if denied.StatusCode != http.StatusForbidden {
		t.Fatalf("create-only caller unexpectedly has get grant: %d", denied.StatusCode)
	}
}
