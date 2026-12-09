package service

import (
	"context"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/fize/kumquat/apiserver/pkg/dto"
	"github.com/fize/kumquat/apiserver/pkg/model"
	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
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
	requireNoError(t, appsv1alpha1.AddToScheme(scheme))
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

func agentEdge(name string, adopted bool, state storagev1alpha1.ClusterState) *storagev1alpha1.ManagedCluster {
	return &storagev1alpha1.ManagedCluster{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{constants.LabelRegistrationSource: constants.RegistrationSourceAgent, "old": "x"}},
		Spec:       storagev1alpha1.ManagedClusterSpec{ConnectionMode: storagev1alpha1.ClusterConnectionModeEdge, Adopted: adopted},
		Status:     storagev1alpha1.ManagedClusterStatus{State: state},
	}
}

func (f *clusterRegistryFixture) record(t *testing.T, name string) model.ResourceRecord {
	t.Helper()
	var r model.ResourceRecord
	requireNoError(t, f.gateway.db.Where("engine_name = ? AND archived_at IS NULL", name).First(&r).Error)
	return r
}

// Labels and taints are managed through the API for every cluster; only a
// cluster registered here takes a kubeconfig. Kumquat's reserved labels stay.
func TestUpdateClusterConfiguresLabelsAndTaintsOfAnyCluster(t *testing.T) {
	f := newClusterRegistryFixture(t, agentEdge("edge-1", true, storagev1alpha1.ClusterReady))
	ctx := context.Background()
	requireNoError(t, f.gateway.DiscoverClusters(ctx))
	edge := f.record(t, "edge-1")

	if _, err := f.gateway.UpdateCluster(ctx, edge.ID, ClusterUpdate{Kubeconfig: testKubeconfig(t, "https://edge:6443", "t")}, ""); !errors.Is(err, ErrClusterCredentialsNotOwned) {
		t.Fatalf("kubeconfig for an agent cluster: %v", err)
	}
	if _, err := f.gateway.UpdateCluster(ctx, edge.ID, ClusterUpdate{Taints: []dto.Taint{{Key: "gpu", Effect: "Sometimes"}}}, ""); err == nil || !strings.Contains(err.Error(), "effect") {
		t.Fatalf("invalid taint effect: %v", err)
	}
	op, err := f.gateway.UpdateCluster(ctx, edge.ID, ClusterUpdate{
		Labels: map[string]string{"zone": "a"},
		Taints: []dto.Taint{{Key: "dedicated", Value: "gpu", Effect: "NoSchedule"}},
	}, "")
	requireNoError(t, err)
	if op.Action != "configure" {
		t.Fatalf("operation action = %q, want configure", op.Action)
	}
	requireNoError(t, f.gateway.ReconcileOne(ctx))

	mc := f.managedCluster(t, "edge-1")
	want := map[string]string{constants.LabelRegistrationSource: constants.RegistrationSourceAgent, "zone": "a"}
	if !reflect.DeepEqual(mc.Labels, want) {
		t.Fatalf("labels = %v, want %v", mc.Labels, want)
	}
	if len(mc.Spec.Taints) != 1 || mc.Spec.Taints[0] != (corev1.Taint{Key: "dedicated", Value: "gpu", Effect: corev1.TaintEffectNoSchedule}) {
		t.Fatalf("taints = %+v", mc.Spec.Taints)
	}
	if !mc.Spec.Adopted || mc.Spec.ConnectionMode != storagev1alpha1.ClusterConnectionModeEdge {
		t.Fatalf("configuring must leave the rest of the spec alone: %+v", mc.Spec)
	}
	var stored model.Operation
	requireNoError(t, f.gateway.db.First(&stored, "id = ?", op.ID).Error)
	if stored.State != "succeeded" {
		t.Fatalf("configure operation = %+v", stored)
	}
}

// A registered cluster's taints are projected and kept from drifting.
func TestRegisteredClusterTaintsAreProjected(t *testing.T) {
	f := newClusterRegistryFixture(t)
	ctx := context.Background()
	_, err := f.gateway.RegisterCluster(ctx, ClusterRegistration{Name: "remote", Kubeconfig: testKubeconfig(t, "https://remote:6443", "t"), Taints: []dto.Taint{{Key: "maintenance", Effect: "NoExecute"}}}, "")
	requireNoError(t, err)
	requireNoError(t, f.gateway.ReconcileOne(ctx))
	mc := f.managedCluster(t, "remote")
	if len(mc.Spec.Taints) != 1 || mc.Spec.Taints[0].Effect != corev1.TaintEffectNoExecute {
		t.Fatalf("taints = %+v", mc.Spec.Taints)
	}
	record := f.record(t, "remote")
	drifted, err := f.gateway.clusterDrifted(ctx, &record)
	requireNoError(t, err)
	if drifted {
		t.Fatal("a freshly projected cluster must not drift")
	}
	mc.Spec.Taints = nil
	requireNoError(t, f.k8s.Update(ctx, &mc))
	drifted, err = f.gateway.clusterDrifted(ctx, &record)
	requireNoError(t, err)
	if !drifted {
		t.Fatal("removing the taints out of band is drift")
	}
}

// An Edge cluster is deleted only once its agent is stopped (not Ready); a
// cluster of the Engine installation is not deleted here.
func TestEdgeClusterDeletionRequiresAStoppedAgent(t *testing.T) {
	hub := &storagev1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "hub"}, Spec: storagev1alpha1.ManagedClusterSpec{ConnectionMode: storagev1alpha1.ClusterConnectionModeHub, APIServer: storagev1alpha1.LocalAPIServer}}
	f := newClusterRegistryFixture(t, agentEdge("running", true, storagev1alpha1.ClusterReady), agentEdge("stopped", true, storagev1alpha1.ClusterOffline), agentEdge("new", false, storagev1alpha1.ClusterPending), hub)
	ctx := context.Background()
	requireNoError(t, f.gateway.DiscoverClusters(ctx))

	if _, err := f.gateway.Delete(ctx, f.record(t, "running").ID, model.ResourceCluster, ""); !errors.Is(err, ErrClusterAgentRunning) {
		t.Fatalf("delete a Ready edge cluster: %v", err)
	}
	if _, err := f.gateway.Delete(ctx, f.record(t, "hub").ID, model.ResourceCluster, ""); !errors.Is(err, ErrClusterNotRegistered) {
		t.Fatalf("delete the Engine host cluster: %v", err)
	}
	for _, name := range []string{"stopped", "new"} {
		id := f.record(t, name).ID
		if _, err := f.gateway.Delete(ctx, id, model.ResourceCluster, ""); err != nil {
			t.Fatalf("delete %s: %v", name, err)
		}
		requireNoError(t, f.gateway.ReconcileOne(ctx))
		if err := f.k8s.Get(ctx, client.ObjectKey{Name: name}, &storagev1alpha1.ManagedCluster{}); !apierrors.IsNotFound(err) {
			t.Fatalf("%s not deleted in Engine: %v", name, err)
		}
	}
	requireNoError(t, f.gateway.DiscoverClusters(ctx))
	var active int64
	requireNoError(t, f.gateway.db.Model(&model.ResourceRecord{}).Where("engine_name IN ? AND archived_at IS NULL", []string{"stopped", "new"}).Count(&active).Error)
	if active != 0 {
		t.Fatalf("deleted clusters must be archived, %d still active", active)
	}
}

// A Hub cluster registered here is deleted only once no application is
// placed on it. Its record stays, marked deleting, while Engine finishes the
// deletion; the credentials outlive the cluster and go with it.
func TestRegisteredClusterDeletionWaitsForApplicationsAndEngine(t *testing.T) {
	app := &appsv1alpha1.Application{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "team"},
		Status:     appsv1alpha1.ApplicationStatus{Placement: appsv1alpha1.PlacementStatus{Topology: []appsv1alpha1.ClusterTopology{{Name: "remote", Replicas: 1}}}},
	}
	f := newClusterRegistryFixture(t, app)
	ctx := context.Background()
	op, err := f.gateway.RegisterCluster(ctx, ClusterRegistration{Name: "remote", Kubeconfig: testKubeconfig(t, "https://remote:6443", "t")}, "")
	requireNoError(t, err)
	requireNoError(t, f.gateway.ReconcileOne(ctx))
	id := op.ResourceID

	if _, err := f.gateway.Delete(ctx, id, model.ResourceCluster, ""); !errors.Is(err, ErrClusterInUse) || !strings.Contains(err.Error(), "team/web") {
		t.Fatalf("delete a cluster hosting applications: %v", err)
	}
	requireNoError(t, f.k8s.Delete(ctx, app))

	// Engine holds the deletion (here: a finalizer) until workspaces leave.
	mc := f.managedCluster(t, "remote")
	mc.Finalizers = []string{constants.ClusterProtectionFinalizer}
	requireNoError(t, f.k8s.Update(ctx, &mc))
	_, err = f.gateway.Delete(ctx, id, model.ResourceCluster, "")
	requireNoError(t, err)
	requireNoError(t, f.gateway.ReconcileOne(ctx))

	secret := f.secret(t, "remote")
	if len(secret.OwnerReferences) != 1 || secret.OwnerReferences[0].Name != "remote" {
		t.Fatalf("credentials must be owned by the cluster: %+v", secret.OwnerReferences)
	}
	requireNoError(t, f.gateway.DiscoverClusters(ctx))
	var records []model.ResourceRecord
	requireNoError(t, f.gateway.db.Where("engine_name = ? AND archived_at IS NULL", "remote").Find(&records).Error)
	if len(records) != 1 || records[0].ID != id || records[0].State != "deleting" {
		t.Fatalf("a deleting cluster keeps its one record: %+v", records)
	}
	view, err := f.gateway.Get(ctx, id, model.ResourceCluster)
	requireNoError(t, err)
	if view.Observed.Cluster == nil || !view.Observed.Cluster.Deleting {
		t.Fatalf("observed state must show the deletion: %+v", view.Observed.Cluster)
	}

	// Engine releases it.
	mc = f.managedCluster(t, "remote")
	mc.Finalizers = nil
	requireNoError(t, f.k8s.Update(ctx, &mc))
	requireNoError(t, f.gateway.DiscoverClusters(ctx))
	var archived model.ResourceRecord
	requireNoError(t, f.gateway.db.First(&archived, "id = ?", id).Error)
	if archived.State != "archived" || archived.ArchivedAt == nil {
		t.Fatalf("record after the cluster is gone = %+v", archived)
	}
	if err := f.k8s.Get(ctx, client.ObjectKey{Name: clusterCredentialsSecretName("remote"), Namespace: constants.DefaultNamespace}, &corev1.Secret{}); !apierrors.IsNotFound(err) {
		t.Fatalf("credentials must go with the cluster: %v", err)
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
