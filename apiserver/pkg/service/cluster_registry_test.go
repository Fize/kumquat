package service

import (
	"context"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fize/kumquat/apiserver/pkg/model"
	storagev1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	"github.com/fize/kumquat/engine/pkg/constants"
	enginelabels "github.com/fize/kumquat/engine/pkg/util/labels"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func testKubeconfig(t *testing.T, server, token string, mutate ...func(*clientcmdapi.Cluster, *clientcmdapi.AuthInfo)) string {
	t.Helper()
	cluster := &clientcmdapi.Cluster{Server: server, CertificateAuthorityData: []byte("ca-pem")}
	user := &clientcmdapi.AuthInfo{Token: token}
	for _, m := range mutate {
		m(cluster, user)
	}
	cfg := clientcmdapi.Config{
		Clusters:       map[string]*clientcmdapi.Cluster{"remote": cluster},
		AuthInfos:      map[string]*clientcmdapi.AuthInfo{"admin": user},
		Contexts:       map[string]*clientcmdapi.Context{"remote": {Cluster: "remote", AuthInfo: "admin"}},
		CurrentContext: "remote",
	}
	raw, err := clientcmd.Write(cfg)
	requireNoError(t, err)
	return string(raw)
}

func TestParseKubeconfigRequiresEmbeddedVerifiableCredentials(t *testing.T) {
	creds, err := parseKubeconfig(testKubeconfig(t, "https://remote:6443", "secret-token"))
	requireNoError(t, err)
	if creds.APIServer != "https://remote:6443" || creds.Token != "secret-token" || string(creds.CA) != "ca-pem" {
		t.Fatalf("parsed credentials = %+v", creds)
	}
	_, err = parseKubeconfig(testKubeconfig(t, "https://remote:6443", "", func(_ *clientcmdapi.Cluster, u *clientcmdapi.AuthInfo) {
		u.ClientCertificateData, u.ClientKeyData = []byte("cert"), []byte("key")
	}))
	requireNoError(t, err)

	rejected := map[string]string{
		"plain http": testKubeconfig(t, "http://remote:6443", "t"),
		"insecure":   testKubeconfig(t, "https://remote:6443", "t", func(c *clientcmdapi.Cluster, _ *clientcmdapi.AuthInfo) { c.InsecureSkipTLSVerify = true }),
		"no CA":      testKubeconfig(t, "https://remote:6443", "t", func(c *clientcmdapi.Cluster, _ *clientcmdapi.AuthInfo) { c.CertificateAuthorityData = nil }),
		"CA file":    testKubeconfig(t, "https://remote:6443", "t", func(c *clientcmdapi.Cluster, _ *clientcmdapi.AuthInfo) { c.CertificateAuthority = "/etc/ca.crt" }),
		"token file": testKubeconfig(t, "https://remote:6443", "", func(_ *clientcmdapi.Cluster, u *clientcmdapi.AuthInfo) { u.TokenFile = "/var/run/token" }),
		"exec plugin": testKubeconfig(t, "https://remote:6443", "", func(_ *clientcmdapi.Cluster, u *clientcmdapi.AuthInfo) {
			u.Exec = &clientcmdapi.ExecConfig{Command: "aws"}
		}),
		"basic auth":       testKubeconfig(t, "https://remote:6443", "t", func(_ *clientcmdapi.Cluster, u *clientcmdapi.AuthInfo) { u.Username, u.Password = "a", "b" }),
		"no credentials":   testKubeconfig(t, "https://remote:6443", ""),
		"cert without key": testKubeconfig(t, "https://remote:6443", "", func(_ *clientcmdapi.Cluster, u *clientcmdapi.AuthInfo) { u.ClientCertificateData = []byte("cert") }),
		"not a kubeconfig": "{{{",
		"empty":            "  ",
	}
	for name, raw := range rejected {
		if _, err := parseKubeconfig(raw); err == nil {
			t.Errorf("%s: kubeconfig accepted", name)
		}
	}
}

func TestValidateClusterLabelsRejectsReservedAndMalformed(t *testing.T) {
	requireNoError(t, validateClusterLabels(map[string]string{"region": "east", "kumquat.io/demo-cluster": "hub"}))
	for _, labels := range []map[string]string{
		{constants.LabelRegistrationSource: "api"},
		{enginelabels.ManagedByKey: "me"},
		{"bad key!": "v"},
		{"region": "not valid value"},
	} {
		if err := validateClusterLabels(labels); err == nil {
			t.Errorf("labels %v accepted", labels)
		}
	}
}

type clusterRegistryFixture struct {
	gateway *ResourceGateway
	k8s     client.Client
	probed  []string
	probe   error
}

func newClusterRegistryFixture(t *testing.T, objects ...client.Object) *clusterRegistryFixture {
	t.Helper()
	scheme := runtime.NewScheme()
	requireNoError(t, storagev1alpha1.AddToScheme(scheme))
	requireNoError(t, corev1.AddToScheme(scheme))
	f := &clusterRegistryFixture{k8s: fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()}
	f.gateway = NewResourceGateway(resourceDB(t), f.k8s)
	f.gateway.probeCluster = func(_ context.Context, cfg *rest.Config) error {
		f.probed = append(f.probed, cfg.Host+"|"+cfg.BearerToken)
		return f.probe
	}
	return f
}

func (f *clusterRegistryFixture) managedCluster(t *testing.T, name string) storagev1alpha1.ManagedCluster {
	t.Helper()
	var c storagev1alpha1.ManagedCluster
	requireNoError(t, f.k8s.Get(context.Background(), client.ObjectKey{Name: name}, &c))
	return c
}

func (f *clusterRegistryFixture) secret(t *testing.T, name string) corev1.Secret {
	t.Helper()
	var s corev1.Secret
	requireNoError(t, f.k8s.Get(context.Background(), client.ObjectKey{Name: clusterCredentialsSecretName(name), Namespace: constants.DefaultNamespace}, &s))
	return s
}

func TestRegisterClusterProjectsHubClusterWithoutStoringCredentials(t *testing.T) {
	f := newClusterRegistryFixture(t)
	ctx := context.Background()
	in := ClusterRegistration{Name: "prod-east", Kubeconfig: testKubeconfig(t, "https://prod-east:6443", "secret-token"), Labels: map[string]string{"region": "east"}}
	op, err := f.gateway.RegisterCluster(ctx, in, "register-1")
	requireNoError(t, err)
	if len(f.probed) != 1 || f.probed[0] != "https://prod-east:6443|secret-token" {
		t.Fatalf("credentials were not verified before storing: %v", f.probed)
	}
	replay, err := f.gateway.RegisterCluster(ctx, in, "register-1")
	requireNoError(t, err)
	if replay.ID != op.ID {
		t.Fatalf("idempotent replay returned %s, want %s", replay.ID, op.ID)
	}

	var record model.ResourceRecord
	requireNoError(t, f.gateway.db.First(&record, "id = ?", op.ResourceID).Error)
	if record.Source != ClusterSourceAPI || record.Kind != model.ResourceCluster || !strings.HasPrefix(record.ID, "cluster_") {
		t.Fatalf("record = %+v", record)
	}
	if strings.Contains(record.DesiredJSON, "secret-token") || strings.Contains(record.DesiredJSON, "ca-pem") {
		t.Fatalf("credentials stored in the database: %s", record.DesiredJSON)
	}
	secret := f.secret(t, "prod-east")
	if string(secret.Data["token"]) != "secret-token" || string(secret.Data["caData"]) != "ca-pem" {
		t.Fatalf("secret data = %v", secret.Data)
	}

	requireNoError(t, f.gateway.ReconcileOne(ctx))
	mc := f.managedCluster(t, "prod-east")
	if mc.Spec.ConnectionMode != storagev1alpha1.ClusterConnectionModeHub || mc.Spec.APIServer != "https://prod-east:6443" || mc.Spec.SecretRef == nil || mc.Spec.SecretRef.Name != secret.Name {
		t.Fatalf("managed cluster spec = %+v", mc.Spec)
	}
	if mc.Labels["region"] != "east" || mc.Labels[constants.LabelRegistrationSource] != constants.RegistrationSourceAPI || mc.Labels[enginelabels.ManagedByKey] != enginelabels.ManagedByValue {
		t.Fatalf("managed cluster labels = %v", mc.Labels)
	}
	if hash := mc.Annotations[constants.AnnotationCredentialsAppliedHash]; hash == "" || hash != secret.Annotations[constants.AnnotationCredentialsAppliedHash] {
		t.Fatalf("credentials hash not propagated: %q", hash)
	}

	view, err := f.gateway.Get(ctx, op.ResourceID, model.ResourceCluster)
	requireNoError(t, err)
	if view.Source != ClusterSourceAPI || view.SyncState != "synced" || view.Desired.Cluster == nil || view.Desired.Cluster.APIServer != "https://prod-east:6443" {
		t.Fatalf("view = %+v", view)
	}

	// Discovery refreshes observed state of the registered cluster and does
	// not import it a second time.
	requireNoError(t, f.gateway.DiscoverClusters(ctx))
	var count int64
	requireNoError(t, f.gateway.db.Model(&model.ResourceRecord{}).Where("kind = ? AND archived_at IS NULL", model.ResourceCluster).Count(&count).Error)
	view, err = f.gateway.Get(ctx, op.ResourceID, model.ResourceCluster)
	requireNoError(t, err)
	if count != 1 || view.Observed.Cluster == nil || view.Observed.Cluster.ConnectionMode != "Hub" || view.Observed.Cluster.APIServer != "https://prod-east:6443" {
		t.Fatalf("count=%d observed=%+v", count, view.Observed.Cluster)
	}

	// The projection is stable: no repair once applied, repair after drift.
	requireNoError(t, f.gateway.EnsureDesired(ctx))
	var pending int64
	requireNoError(t, f.gateway.db.Model(&model.OutboxEvent{}).Where("processed_at IS NULL").Count(&pending).Error)
	if pending != 0 {
		t.Fatalf("converged cluster queued %d repairs", pending)
	}
	mc.Labels["region"] = "tampered"
	requireNoError(t, f.k8s.Update(ctx, &mc))
	requireNoError(t, f.gateway.EnsureDesired(ctx))
	requireNoError(t, f.gateway.ReconcileOne(ctx))
	if got := f.managedCluster(t, "prod-east").Labels["region"]; got != "east" {
		t.Fatalf("drifted label not repaired: %q", got)
	}
}

func TestRegisterClusterRejectsUnreachableAndTakenNames(t *testing.T) {
	agent := &storagev1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "edge-1", Labels: map[string]string{constants.LabelRegistrationSource: constants.RegistrationSourceAgent}}, Spec: storagev1alpha1.ManagedClusterSpec{ConnectionMode: storagev1alpha1.ClusterConnectionModeEdge}}
	f := newClusterRegistryFixture(t, agent)
	ctx := context.Background()

	if _, err := f.gateway.RegisterCluster(ctx, ClusterRegistration{Name: "edge-1", Kubeconfig: testKubeconfig(t, "https://x:6443", "t")}, ""); !errors.Is(err, ErrClusterExists) {
		t.Fatalf("taken name error = %v", err)
	}
	if _, err := f.gateway.RegisterCluster(ctx, ClusterRegistration{Name: "Bad_Name", Kubeconfig: testKubeconfig(t, "https://x:6443", "t")}, ""); err == nil {
		t.Fatal("invalid name accepted")
	}

	f.probe = errors.New("401 Unauthorized")
	if _, err := f.gateway.RegisterCluster(ctx, ClusterRegistration{Name: "remote", Kubeconfig: testKubeconfig(t, "https://x:6443", "wrong")}, ""); err == nil || !strings.Contains(err.Error(), "cannot reach the cluster") {
		t.Fatalf("unreachable error = %v", err)
	}
	var s corev1.Secret
	if err := f.k8s.Get(ctx, client.ObjectKey{Name: clusterCredentialsSecretName("remote"), Namespace: constants.DefaultNamespace}, &s); !apierrors.IsNotFound(err) {
		t.Fatalf("credentials stored for a rejected registration: %v", err)
	}
	var count int64
	requireNoError(t, f.gateway.db.Model(&model.ResourceRecord{}).Count(&count).Error)
	if count != 0 {
		t.Fatalf("rejected registration left %d records", count)
	}
}

func TestUpdateClusterRotatesCredentialsAndPreservesEngineOwnedFields(t *testing.T) {
	f := newClusterRegistryFixture(t)
	ctx := context.Background()
	op, err := f.gateway.RegisterCluster(ctx, ClusterRegistration{Name: "remote", Kubeconfig: testKubeconfig(t, "https://old:6443", "old-token"), Labels: map[string]string{"region": "east", "tier": "gold"}}, "")
	requireNoError(t, err)
	requireNoError(t, f.gateway.ReconcileOne(ctx))
	mc := f.managedCluster(t, "remote")
	oldHash := mc.Annotations[constants.AnnotationCredentialsAppliedHash]
	mc.Spec.Addons = []storagev1alpha1.ClusterAddon{{Name: "victoriametrics", Enabled: true}}
	requireNoError(t, f.k8s.Update(ctx, &mc))

	// Labels only: credentials and endpoint stay.
	_, err = f.gateway.UpdateCluster(ctx, op.ResourceID, ClusterUpdate{Labels: map[string]string{"region": "west"}}, "")
	requireNoError(t, err)
	requireNoError(t, f.gateway.ReconcileOne(ctx))
	mc = f.managedCluster(t, "remote")
	if mc.Labels["region"] != "west" || mc.Labels["tier"] != "" || mc.Spec.APIServer != "https://old:6443" || mc.Annotations[constants.AnnotationCredentialsAppliedHash] != oldHash {
		t.Fatalf("labels update: labels=%v spec=%+v", mc.Labels, mc.Spec)
	}
	if len(mc.Spec.Addons) != 1 {
		t.Fatalf("addons were dropped: %+v", mc.Spec.Addons)
	}

	// Rotation: new endpoint and token reach the Secret and the hash moves.
	_, err = f.gateway.UpdateCluster(ctx, op.ResourceID, ClusterUpdate{Kubeconfig: testKubeconfig(t, "https://new:6443", "new-token"), Labels: map[string]string{"region": "west"}}, "")
	requireNoError(t, err)
	requireNoError(t, f.gateway.ReconcileOne(ctx))
	mc = f.managedCluster(t, "remote")
	secret := f.secret(t, "remote")
	if string(secret.Data["token"]) != "new-token" || mc.Spec.APIServer != "https://new:6443" {
		t.Fatalf("rotation: token=%q apiServer=%q", secret.Data["token"], mc.Spec.APIServer)
	}
	if hash := mc.Annotations[constants.AnnotationCredentialsAppliedHash]; hash == oldHash || hash != secret.Annotations[constants.AnnotationCredentialsAppliedHash] {
		t.Fatalf("rotation hash = %q (old %q)", hash, oldHash)
	}
	if len(mc.Spec.Addons) != 1 {
		t.Fatalf("addons were dropped: %+v", mc.Spec.Addons)
	}
}

func TestOnlyAPIRegisteredClustersCanBeUpdatedOrUnregistered(t *testing.T) {
	agent := &storagev1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "edge-1", Labels: map[string]string{constants.LabelRegistrationSource: constants.RegistrationSourceAgent}}, Spec: storagev1alpha1.ManagedClusterSpec{ConnectionMode: storagev1alpha1.ClusterConnectionModeEdge}}
	f := newClusterRegistryFixture(t, agent)
	ctx := context.Background()
	requireNoError(t, f.gateway.DiscoverClusters(ctx))
	var edge model.ResourceRecord
	requireNoError(t, f.gateway.db.Where("engine_name = ?", "edge-1").First(&edge).Error)
	if _, err := f.gateway.UpdateCluster(ctx, edge.ID, ClusterUpdate{Labels: map[string]string{"a": "b"}}, ""); !errors.Is(err, ErrClusterNotRegistered) {
		t.Fatalf("update agent cluster error = %v", err)
	}
	if _, err := f.gateway.Delete(ctx, edge.ID, model.ResourceCluster, ""); !errors.Is(err, ErrClusterNotRegistered) {
		t.Fatalf("delete agent cluster error = %v", err)
	}

	op, err := f.gateway.RegisterCluster(ctx, ClusterRegistration{Name: "remote", Kubeconfig: testKubeconfig(t, "https://remote:6443", "t")}, "")
	requireNoError(t, err)
	requireNoError(t, f.gateway.ReconcileOne(ctx))
	_, err = f.gateway.Delete(ctx, op.ResourceID, model.ResourceCluster, "")
	requireNoError(t, err)
	requireNoError(t, f.gateway.ReconcileOne(ctx))
	var mc storagev1alpha1.ManagedCluster
	if err := f.k8s.Get(ctx, client.ObjectKey{Name: "remote"}, &mc); !apierrors.IsNotFound(err) {
		t.Fatalf("managed cluster not removed: %v", err)
	}
	var s corev1.Secret
	if err := f.k8s.Get(ctx, client.ObjectKey{Name: clusterCredentialsSecretName("remote"), Namespace: constants.DefaultNamespace}, &s); !apierrors.IsNotFound(err) {
		t.Fatalf("credentials not removed: %v", err)
	}
	var record model.ResourceRecord
	requireNoError(t, f.gateway.db.First(&record, "id = ?", op.ResourceID).Error)
	if record.State != "archived" || record.ArchivedAt == nil {
		t.Fatalf("unregistered record = %+v", record)
	}
	// The name is free again.
	_, err = f.gateway.RegisterCluster(ctx, ClusterRegistration{Name: "remote", Kubeconfig: testKubeconfig(t, "https://remote:6443", "t")}, "")
	requireNoError(t, err)
}

func TestDiscoverClustersClassifiesSourcesAndArchivesVanished(t *testing.T) {
	localHub := &storagev1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "hub"}, Spec: storagev1alpha1.ManagedClusterSpec{ConnectionMode: storagev1alpha1.ClusterConnectionModeHub, APIServer: storagev1alpha1.LocalAPIServer}}
	declaredEdge := &storagev1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "edge-1"}, Spec: storagev1alpha1.ManagedClusterSpec{ConnectionMode: storagev1alpha1.ClusterConnectionModeEdge}}
	f := newClusterRegistryFixture(t, localHub, declaredEdge)
	ctx := context.Background()
	requireNoError(t, f.gateway.DiscoverClusters(ctx))
	source := func(name string) model.ResourceRecord {
		var r model.ResourceRecord
		requireNoError(t, f.gateway.db.Where("kind = ? AND engine_name = ? AND archived_at IS NULL", model.ResourceCluster, name).First(&r).Error)
		return r
	}
	hub := source("hub")
	if hub.Source != ClusterSourceEngine || hub.State != "" {
		t.Fatalf("local hub = %s/%s", hub.Source, hub.State)
	}
	view, err := f.gateway.Get(ctx, hub.ID, model.ResourceCluster)
	requireNoError(t, err)
	if view.Observed.Cluster.APIServer != storagev1alpha1.LocalAPIServer || view.Observed.Cluster.ConnectionMode != "Hub" {
		t.Fatalf("local hub observed = %+v", view.Observed.Cluster)
	}
	if got := source("edge-1"); got.Source != ClusterSourceEngine || got.State != "discovered" {
		t.Fatalf("declared edge = %s/%s", got.Source, got.State)
	}
	// A Hub cluster is managed from creation; there is nothing to adopt.
	if _, err := f.gateway.AdoptCluster(ctx, hub.ID, "adopt-hub"); !errors.Is(err, ErrClusterNotAwaitingAdoption) {
		t.Fatalf("adopting a Hub cluster = %v", err)
	}

	// The agent connects to the declared cluster and labels it.
	var edge storagev1alpha1.ManagedCluster
	requireNoError(t, f.k8s.Get(ctx, client.ObjectKey{Name: "edge-1"}, &edge))
	edge.Labels = map[string]string{constants.LabelRegistrationSource: constants.RegistrationSourceAgent}
	requireNoError(t, f.k8s.Update(ctx, &edge))
	requireNoError(t, f.gateway.DiscoverClusters(ctx))
	edgeRecord := source("edge-1")
	if edgeRecord.Source != ClusterSourceAgent {
		t.Fatalf("edge source after agent registration = %s", edgeRecord.Source)
	}

	// Adoption is Engine's decision; one made there directly is reflected.
	requireNoError(t, f.k8s.Get(ctx, client.ObjectKey{Name: "edge-1"}, &edge))
	edge.Spec.Adopted = true
	requireNoError(t, f.k8s.Update(ctx, &edge))
	requireNoError(t, f.gateway.DiscoverClusters(ctx))
	if got := source("edge-1").State; got != "adopted" {
		t.Fatalf("edge adopted in Engine = %q", got)
	}

	// The cluster leaves Engine: its record is archived, the name reusable.
	requireNoError(t, f.k8s.Delete(ctx, &edge))
	requireNoError(t, f.gateway.DiscoverClusters(ctx))
	var archived model.ResourceRecord
	requireNoError(t, f.gateway.db.First(&archived, "id = ?", edgeRecord.ID).Error)
	if archived.State != "archived" || archived.ArchivedAt == nil || archived.ActiveKey != nil {
		t.Fatalf("vanished cluster record = %+v", archived)
	}
	if source("hub").ArchivedAt != nil {
		t.Fatal("present cluster was archived")
	}
}

func TestScopedClusterWriterCanReplayRegistration(t *testing.T) {
	f := newClusterRegistryFixture(t)
	module := model.Module{Name: "platform"}
	requireNoError(t, f.gateway.db.Create(&module).Error)
	ctx := ContextWithPrincipal(context.Background(), Principal{UserID: 7, ModulePublicID: module.PublicID})
	in := ClusterRegistration{Name: "remote", Kubeconfig: testKubeconfig(t, "https://remote:6443", "t")}
	op, err := f.gateway.RegisterCluster(ctx, in, "same-key")
	requireNoError(t, err)
	replay, err := f.gateway.RegisterCluster(ctx, in, "same-key")
	requireNoError(t, err)
	if replay.ID != op.ID {
		t.Fatalf("replay = %s, want %s", replay.ID, op.ID)
	}
	if _, err := f.gateway.Operation(ctx, op.ID); err != nil {
		t.Fatalf("registering actor cannot read its operation: %v", err)
	}
}

// The probe must prove what Engine needs: an identity that authenticates but
// cannot list nodes would register and then never become Ready.
func TestProbeClusterRequiresNodeAndPodAccess(t *testing.T) {
	forbidNodes := true
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/v1/nodes" && forbidNodes:
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"Forbidden","code":403,"message":"nodes is forbidden"}`))
		case r.URL.Path == "/api/v1/namespaces" || r.URL.Path == "/api/v1/nodes" || r.URL.Path == "/api/v1/pods":
			_, _ = w.Write([]byte(`{"kind":"List","apiVersion":"v1","metadata":{},"items":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	cfg := &rest.Config{Host: server.URL, BearerToken: "t", TLSClientConfig: rest.TLSClientConfig{CAData: ca}}

	if err := probeCluster(context.Background(), cfg); err == nil || !strings.Contains(err.Error(), "list nodes") {
		t.Fatalf("probe without node access = %v", err)
	}
	forbidNodes = false
	requireNoError(t, probeCluster(context.Background(), cfg))
}
