package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/fize/kumquat/apiserver/pkg/dto"
	"github.com/fize/kumquat/apiserver/pkg/model"
	storagev1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	"github.com/fize/kumquat/engine/pkg/constants"
	enginelabels "github.com/fize/kumquat/engine/pkg/util/labels"
	"gorm.io/gorm"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Cluster sources. A cluster joins Kumquat in one of two ways, and the source
// records which one, because it decides who owns the cluster's lifecycle:
//
//   - ClusterSourceAPI: an administrator registered a remote cluster with its
//     kubeconfig. Engine dials it directly (connectionMode Hub). The API owns
//     the Engine object and its credentials Secret, so the cluster can be
//     updated and unregistered here.
//   - ClusterSourceAgent: the cluster's agent registered itself and dials
//     Engine through a tunnel (connectionMode Edge). The agent owns the
//     registration; the API discovers the cluster and an administrator adopts
//     it.
//
// ClusterSourceEngine covers clusters created in Engine outside both paths,
// such as the Engine host cluster (apiServer in-cluster://) declared at
// install time. They are discovered and adoptable like agent clusters.
const (
	ClusterSourceAPI    = "api"
	ClusterSourceAgent  = "agent"
	ClusterSourceEngine = "engine"
)

var ErrClusterExists = errors.New("a cluster with this name already exists")
var ErrClusterNotRegistered = errors.New("cluster was not registered through the API; manage it where it was registered")
var ErrClusterNotAwaitingAdoption = errors.New("cluster is not awaiting adoption; only clusters registered by their agent are adopted")

// ClusterRegistration registers a remote cluster that Engine dials with the
// credentials of the kubeconfig's current context.
type ClusterRegistration struct {
	Name       string            `json:"name"`
	Kubeconfig string            `json:"kubeconfig"`
	Labels     map[string]string `json:"labels,omitempty"`
}

// ClusterUpdate replaces the labels of a registered cluster and, when a
// kubeconfig is given, rotates its endpoint and credentials.
type ClusterUpdate struct {
	Kubeconfig string            `json:"kubeconfig,omitempty"`
	Labels     map[string]string `json:"labels"`
}

// clusterCredentials is the connection material taken from a kubeconfig. It
// is only ever written to the Engine Secret, never to the database.
type clusterCredentials struct {
	APIServer string
	CA        []byte
	Token     string
	Cert      []byte
	Key       []byte
}

func (c clusterCredentials) hash() string {
	h := sha256.New()
	for _, part := range [][]byte{[]byte(c.APIServer), c.CA, []byte(c.Token), c.Cert, c.Key} {
		h.Write([]byte(fmt.Sprintf("%d:", len(part))))
		h.Write(part)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// secretData uses the keys Engine's ClientManager reads.
func (c clusterCredentials) secretData() map[string][]byte {
	data := map[string][]byte{"caData": c.CA}
	if c.Token != "" {
		data["token"] = []byte(c.Token)
	}
	if len(c.Cert) > 0 {
		data["certData"] = c.Cert
		data["keyData"] = c.Key
	}
	return data
}

func (c clusterCredentials) restConfig() *rest.Config {
	return &rest.Config{
		Host:            c.APIServer,
		BearerToken:     c.Token,
		TLSClientConfig: rest.TLSClientConfig{CAData: c.CA, CertData: c.Cert, KeyData: c.Key},
		Timeout:         10 * time.Second,
	}
}

// parseKubeconfig extracts the current context's endpoint and credentials.
// Everything must be embedded: file references would be read from the API
// server's own filesystem, and exec or auth-provider plugins would run there.
func parseKubeconfig(raw string) (clusterCredentials, error) {
	if strings.TrimSpace(raw) == "" {
		return clusterCredentials{}, errors.New("kubeconfig is required")
	}
	cfg, err := clientcmd.Load([]byte(raw))
	if err != nil {
		return clusterCredentials{}, fmt.Errorf("kubeconfig is invalid: %w", err)
	}
	contextName := cfg.CurrentContext
	if contextName == "" && len(cfg.Contexts) == 1 {
		for name := range cfg.Contexts {
			contextName = name
		}
	}
	kubeContext := cfg.Contexts[contextName]
	if kubeContext == nil {
		return clusterCredentials{}, errors.New("kubeconfig must set current-context")
	}
	cluster := cfg.Clusters[kubeContext.Cluster]
	if cluster == nil {
		return clusterCredentials{}, fmt.Errorf("kubeconfig context %q references unknown cluster %q", contextName, kubeContext.Cluster)
	}
	user := cfg.AuthInfos[kubeContext.AuthInfo]
	if user == nil {
		return clusterCredentials{}, fmt.Errorf("kubeconfig context %q references unknown user %q", contextName, kubeContext.AuthInfo)
	}
	server, err := url.Parse(cluster.Server)
	if err != nil || server.Scheme != "https" || server.Host == "" {
		return clusterCredentials{}, errors.New("kubeconfig cluster server must be an https:// URL")
	}
	switch {
	case cluster.InsecureSkipTLSVerify:
		return clusterCredentials{}, errors.New("kubeconfig must not skip TLS verification")
	case cluster.CertificateAuthority != "" || user.ClientCertificate != "" || user.ClientKey != "" || user.TokenFile != "":
		return clusterCredentials{}, errors.New("kubeconfig must embed credentials (certificate-authority-data, client-certificate-data, client-key-data, token) instead of referencing files")
	case user.Exec != nil || user.AuthProvider != nil:
		return clusterCredentials{}, errors.New("kubeconfig exec and auth-provider plugins are not supported; use a service account token or client certificate")
	case user.Username != "" || user.Password != "" || user.Impersonate != "" || len(user.ImpersonateGroups) > 0:
		return clusterCredentials{}, errors.New("kubeconfig basic auth and impersonation are not supported; use a service account token or client certificate")
	case len(cluster.CertificateAuthorityData) == 0:
		return clusterCredentials{}, errors.New("kubeconfig cluster must include certificate-authority-data")
	}
	creds := clusterCredentials{APIServer: cluster.Server, CA: cluster.CertificateAuthorityData, Token: user.Token, Cert: user.ClientCertificateData, Key: user.ClientKeyData}
	hasCert := len(creds.Cert) > 0 && len(creds.Key) > 0
	if (len(creds.Cert) > 0) != (len(creds.Key) > 0) {
		return clusterCredentials{}, errors.New("kubeconfig client certificate and key must be given together")
	}
	if creds.Token == "" && !hasCert {
		return clusterCredentials{}, errors.New("kubeconfig user must include a token or a client certificate and key")
	}
	return creds, nil
}

func validateClusterName(name string) error {
	if name == "" {
		return errors.New("name is required")
	}
	if errs := validation.IsDNS1123Label(name); len(errs) > 0 {
		return fmt.Errorf("name %q is invalid: %s", name, strings.Join(errs, "; "))
	}
	return nil
}

// reservedClusterLabels are set by Kumquat itself and cannot be chosen.
var reservedClusterLabels = map[string]bool{constants.LabelRegistrationSource: true, enginelabels.ManagedByKey: true}

func validateClusterLabels(labels map[string]string) error {
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if reservedClusterLabels[k] {
			return fmt.Errorf("label %q is reserved", k)
		}
		if errs := validation.IsQualifiedName(k); len(errs) > 0 {
			return fmt.Errorf("label key %q is invalid: %s", k, strings.Join(errs, "; "))
		}
		if errs := validation.IsValidLabelValue(labels[k]); len(errs) > 0 {
			return fmt.Errorf("label %q value is invalid: %s", k, strings.Join(errs, "; "))
		}
	}
	return nil
}

// probeCluster proves the credentials authenticate and can read what Engine
// observes before they are stored: Engine pulls a Hub cluster's status by
// listing its nodes and pods, and places workspaces as namespaces. /version is
// often anonymous, so it is not a proof.
func probeCluster(ctx context.Context, cfg *rest.Config) error {
	clientset, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	one := metav1.ListOptions{Limit: 1}
	if _, err := clientset.CoreV1().Namespaces().List(ctx, one); err != nil {
		return fmt.Errorf("list namespaces: %w", err)
	}
	if _, err := clientset.CoreV1().Nodes().List(ctx, one); err != nil {
		return fmt.Errorf("list nodes: %w", err)
	}
	if _, err := clientset.CoreV1().Pods("").List(ctx, one); err != nil {
		return fmt.Errorf("list pods in all namespaces: %w", err)
	}
	return nil
}

func clusterCredentialsSecretName(cluster string) string { return "hub-creds-" + cluster }

// SetEngineNamespace sets the namespace Engine reads cluster credentials from.
func (s *ResourceGateway) SetEngineNamespace(namespace string) {
	if namespace != "" {
		s.engineNamespace = namespace
	}
}

func (s *ResourceGateway) namespace() string {
	if s.engineNamespace == "" {
		return constants.DefaultNamespace
	}
	return s.engineNamespace
}

func (s *ResourceGateway) probe(ctx context.Context, creds clusterCredentials) error {
	probe := s.probeCluster
	if probe == nil {
		probe = probeCluster
	}
	if err := probe(ctx, creds.restConfig()); err != nil {
		return fmt.Errorf("cannot reach the cluster with the kubeconfig credentials: %w", err)
	}
	return nil
}

func (s *ResourceGateway) writeCredentials(ctx context.Context, cluster string, creds clusterCredentials, create bool) error {
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
		Name:        clusterCredentialsSecretName(cluster),
		Namespace:   s.namespace(),
		Labels:      map[string]string{enginelabels.ManagedByKey: enginelabels.ManagedByValue, constants.LabelRegistrationSource: constants.RegistrationSourceAPI},
		Annotations: map[string]string{constants.AnnotationCredentialsAppliedHash: creds.hash()},
	}, Type: corev1.SecretTypeOpaque, Data: creds.secretData()}
	if create {
		if err := s.k8s.Create(ctx, secret); apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("%w: credentials Secret %s/%s is already present", ErrClusterExists, secret.Namespace, secret.Name)
		} else if err != nil {
			return err
		}
		return nil
	}
	var current corev1.Secret
	if err := s.k8s.Get(ctx, client.ObjectKeyFromObject(secret), &current); err != nil {
		return err
	}
	current.Labels, current.Annotations, current.Data, current.Type = secret.Labels, secret.Annotations, secret.Data, secret.Type
	return s.k8s.Update(ctx, &current)
}

// RegisterCluster validates the kubeconfig, proves it can reach the cluster,
// stores the credentials in Engine and queues projection of the Hub-mode
// ManagedCluster. Labels are what workspace cluster selectors match.
func (s *ResourceGateway) RegisterCluster(ctx context.Context, in ClusterRegistration, key string) (*model.Operation, error) {
	actor := principalFrom(ctx)
	if s.k8s == nil {
		return nil, errors.New("engine client unavailable")
	}
	if err := validateClusterName(in.Name); err != nil {
		return nil, err
	}
	if err := validateClusterLabels(in.Labels); err != nil {
		return nil, err
	}
	creds, err := parseKubeconfig(in.Kubeconfig)
	if err != nil {
		return nil, err
	}
	if key == "" {
		key = newPublicID("idem")
	}
	route := "/api/v1/clusters"
	fingerprint := requestFingerprint(actor, route, "register", in.Name, map[string]any{"labels": in.Labels, "credentials": creds.hash()})
	var op model.Operation
	if found, err := findIdempotent(s.db.WithContext(ctx), actor, key, fingerprint, &op); found || err != nil {
		return &op, err
	}
	var existing int64
	if err := resourceActive(s.db.WithContext(ctx).Model(&model.ResourceRecord{})).Where("kind = ? AND engine_name = ?", model.ResourceCluster, in.Name).Count(&existing).Error; err != nil {
		return nil, err
	}
	if existing > 0 {
		return nil, ErrClusterExists
	}
	var engineCluster storagev1alpha1.ManagedCluster
	if err := s.k8s.Get(ctx, client.ObjectKey{Name: in.Name}, &engineCluster); err == nil {
		return nil, ErrClusterExists
	} else if !apierrors.IsNotFound(err) {
		return nil, err
	}
	if err := s.probe(ctx, creds); err != nil {
		return nil, err
	}
	desired, err := json.Marshal(dto.DesiredState{Cluster: &dto.ClusterDesired{APIServer: creds.APIServer, Labels: in.Labels}})
	if err != nil {
		return nil, err
	}
	if err := s.writeCredentials(ctx, in.Name, creds, true); err != nil {
		return nil, err
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		activeKey := activeIdentity(model.ResourceCluster, in.Name, "")
		record := model.ResourceRecord{ID: newPublicID("cluster"), Kind: model.ResourceCluster, Name: in.Name, EngineName: in.Name, ActiveKey: &activeKey, DesiredJSON: string(desired), DesiredHash: desiredDigest(string(desired)), DesiredRevision: 1, SyncState: "pending", Source: ClusterSourceAPI}
		if err := tx.Create(&record).Error; err != nil {
			if isUniqueConflict(err) {
				return ErrClusterExists
			}
			return err
		}
		op = model.Operation{ID: newPublicID("op"), IdempotencyKey: key, ActorID: actor.UserID, Route: route, Fingerprint: fingerprint, ResourceID: record.ID, Action: "apply", State: "pending"}
		if err := tx.Create(&op).Error; err != nil {
			return err
		}
		return tx.Create(&model.OutboxEvent{ID: newPublicID("evt"), OperationID: op.ID, ResourceID: record.ID, Action: "apply", DesiredRevision: record.DesiredRevision, AvailableAt: time.Now()}).Error
	})
	if err != nil {
		// Without a record nothing references the Secret; do not leave
		// credentials behind.
		_ = client.IgnoreNotFound(s.k8s.Delete(context.WithoutCancel(ctx), &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: clusterCredentialsSecretName(in.Name), Namespace: s.namespace()}}))
		if isUniqueConflict(err) {
			if found, replayErr := findIdempotent(s.db.WithContext(ctx), actor, key, fingerprint, &op); found || replayErr != nil {
				return &op, replayErr
			}
		}
		return nil, err
	}
	return &op, nil
}

// UpdateCluster replaces the labels of an API-registered cluster and, when a
// kubeconfig is given, rotates its endpoint and credentials.
func (s *ResourceGateway) UpdateCluster(ctx context.Context, id string, in ClusterUpdate, key string) (*model.Operation, error) {
	actor := principalFrom(ctx)
	if s.k8s == nil {
		return nil, errors.New("engine client unavailable")
	}
	if err := validateClusterLabels(in.Labels); err != nil {
		return nil, err
	}
	var record model.ResourceRecord
	if err := resourceActive(s.db.WithContext(ctx)).Where("id = ? AND kind = ? AND sync_state <> ?", id, model.ResourceCluster, "deleting").First(&record).Error; err != nil {
		return nil, err
	}
	if record.Source != ClusterSourceAPI {
		return nil, ErrClusterNotRegistered
	}
	current, err := decodeClusterDesired(&record)
	if err != nil {
		return nil, err
	}
	var creds *clusterCredentials
	credentialsHash := ""
	if in.Kubeconfig != "" {
		parsed, err := parseKubeconfig(in.Kubeconfig)
		if err != nil {
			return nil, err
		}
		creds, credentialsHash = &parsed, parsed.hash()
	}
	if key == "" {
		key = newPublicID("idem")
	}
	route := "/api/v1/clusters/" + id
	fingerprint := requestFingerprint(actor, route, "update", id, map[string]any{"labels": in.Labels, "credentials": credentialsHash})
	var op model.Operation
	if found, err := findIdempotent(s.db.WithContext(ctx), actor, key, fingerprint, &op); found || err != nil {
		return &op, err
	}
	next := dto.ClusterDesired{APIServer: current.APIServer, Labels: in.Labels}
	var previous corev1.Secret
	if creds != nil {
		if err := s.probe(ctx, *creds); err != nil {
			return nil, err
		}
		if err := s.k8s.Get(ctx, client.ObjectKey{Name: clusterCredentialsSecretName(record.EngineName), Namespace: s.namespace()}, &previous); client.IgnoreNotFound(err) != nil {
			return nil, err
		}
		if previous.Name == "" {
			// The Secret was removed out of band; recreate it.
			if err := s.writeCredentials(ctx, record.EngineName, *creds, true); err != nil {
				return nil, err
			}
		} else if err := s.writeCredentials(ctx, record.EngineName, *creds, false); err != nil {
			return nil, err
		}
		next.APIServer = creds.APIServer
	}
	encoded, err := json.Marshal(dto.DesiredState{Cluster: &next})
	if err != nil {
		return nil, err
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&model.ResourceRecord{}).Where("id = ? AND archived_at IS NULL AND desired_revision = ? AND sync_state <> ?", record.ID, record.DesiredRevision, "deleting").
			Updates(map[string]any{"desired_json": string(encoded), "desired_hash": desiredDigest(string(encoded)), "desired_revision": record.DesiredRevision + 1, "sync_state": "pending"})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrConcurrentModification
		}
		op = model.Operation{ID: newPublicID("op"), IdempotencyKey: key, ActorID: actor.UserID, Route: route, Fingerprint: fingerprint, ResourceID: id, Action: "apply", State: "pending"}
		if err := tx.Create(&op).Error; err != nil {
			return err
		}
		return tx.Create(&model.OutboxEvent{ID: newPublicID("evt"), OperationID: op.ID, ResourceID: id, Action: "apply", DesiredRevision: record.DesiredRevision + 1, AvailableAt: time.Now()}).Error
	})
	if err != nil {
		if creds != nil && previous.Name != "" {
			// Keep the stored credentials consistent with the unchanged desired
			// endpoint.
			restore := previous.DeepCopy()
			restore.ResourceVersion = ""
			var current corev1.Secret
			if getErr := s.k8s.Get(context.WithoutCancel(ctx), client.ObjectKeyFromObject(restore), &current); getErr == nil {
				current.Annotations, current.Data = restore.Annotations, restore.Data
				_ = s.k8s.Update(context.WithoutCancel(ctx), &current)
			}
		}
		if isUniqueConflict(err) {
			if found, replayErr := findIdempotent(s.db.WithContext(ctx), actor, key, fingerprint, &op); found || replayErr != nil {
				return &op, replayErr
			}
		}
		return nil, err
	}
	return &op, nil
}

// clusterLabels are the full label set of an API-registered ManagedCluster:
// the API owns the object, so user labels plus Kumquat's own markers.
func clusterLabels(desired dto.ClusterDesired) map[string]string {
	labels := make(map[string]string, len(desired.Labels)+2)
	for k, v := range desired.Labels {
		labels[k] = v
	}
	labels[enginelabels.ManagedByKey] = enginelabels.ManagedByValue
	labels[constants.LabelRegistrationSource] = constants.RegistrationSourceAPI
	return labels
}

func decodeClusterDesired(r *model.ResourceRecord) (dto.ClusterDesired, error) {
	var desired dto.DesiredState
	if err := json.Unmarshal([]byte(r.DesiredJSON), &desired); err != nil {
		return dto.ClusterDesired{}, fmt.Errorf("decode cluster desired state: %w", err)
	}
	if desired.Cluster == nil {
		return dto.ClusterDesired{}, errors.New("decode cluster desired state: cluster is missing")
	}
	return *desired.Cluster, nil
}

// projectCluster creates or updates the Hub-mode ManagedCluster of an
// API-registered cluster. Fields owned elsewhere (addons, taints, status)
// are preserved.
func (s *ResourceGateway) projectCluster(ctx context.Context, r *model.ResourceRecord, action string) error {
	secretKey := client.ObjectKey{Name: clusterCredentialsSecretName(r.EngineName), Namespace: s.namespace()}
	if action == "delete" {
		if err := client.IgnoreNotFound(s.k8s.Delete(ctx, &storagev1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: r.EngineName}})); err != nil {
			return err
		}
		return client.IgnoreNotFound(s.k8s.Delete(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: secretKey.Name, Namespace: secretKey.Namespace}}))
	}
	desired, err := decodeClusterDesired(r)
	if err != nil {
		return err
	}
	var secret corev1.Secret
	if err := s.k8s.Get(ctx, secretKey, &secret); err != nil {
		return fmt.Errorf("cluster credentials: %w", err)
	}
	var current storagev1alpha1.ManagedCluster
	err = s.k8s.Get(ctx, client.ObjectKey{Name: r.EngineName}, &current)
	if client.IgnoreNotFound(err) != nil {
		return err
	}
	exists := err == nil
	if !exists {
		current = storagev1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: r.EngineName}}
	}
	before := current.DeepCopy()
	current.Labels = clusterLabels(desired)
	if current.Annotations == nil {
		current.Annotations = map[string]string{}
	}
	current.Annotations[constants.AnnotationCredentialsAppliedHash] = secret.Annotations[constants.AnnotationCredentialsAppliedHash]
	current.Spec.ConnectionMode = storagev1alpha1.ClusterConnectionModeHub
	current.Spec.APIServer = desired.APIServer
	current.Spec.SecretRef = &corev1.LocalObjectReference{Name: secretKey.Name}
	if !exists {
		return s.k8s.Create(ctx, &current)
	}
	if reflect.DeepEqual(before.Labels, current.Labels) && reflect.DeepEqual(before.Annotations, current.Annotations) && reflect.DeepEqual(before.Spec, current.Spec) {
		return nil
	}
	return s.k8s.Update(ctx, &current)
}

// clusterDrifted reports whether an API-registered cluster's Engine object no
// longer matches its desired state and stored credentials.
func (s *ResourceGateway) clusterDrifted(ctx context.Context, r *model.ResourceRecord) (bool, error) {
	desired, err := decodeClusterDesired(r)
	if err != nil {
		return false, err
	}
	var current storagev1alpha1.ManagedCluster
	if err := s.k8s.Get(ctx, client.ObjectKey{Name: r.EngineName}, &current); apierrors.IsNotFound(err) {
		return true, nil
	} else if err != nil {
		return false, err
	}
	var secret corev1.Secret
	if err := s.k8s.Get(ctx, client.ObjectKey{Name: clusterCredentialsSecretName(r.EngineName), Namespace: s.namespace()}, &secret); apierrors.IsNotFound(err) {
		// Lost credentials cannot be repaired from the database; a repair
		// would only fail. Engine reports the cluster unreachable instead.
		return false, nil
	} else if err != nil {
		return false, err
	}
	return current.Spec.ConnectionMode != storagev1alpha1.ClusterConnectionModeHub ||
		current.Spec.APIServer != desired.APIServer ||
		current.Spec.SecretRef == nil || current.Spec.SecretRef.Name != secret.Name ||
		current.Annotations[constants.AnnotationCredentialsAppliedHash] != secret.Annotations[constants.AnnotationCredentialsAppliedHash] ||
		!reflect.DeepEqual(current.Labels, clusterLabels(desired)), nil
}

// clusterSource classifies a cluster found in Engine without an API record.
// clusterLifecycle mirrors Engine's adoption decision. Hub clusters are
// connected with credentials an administrator supplied and are managed from
// creation (no lifecycle state); Edge clusters registered by their agent wait
// as discovered until adopted.
func clusterLifecycle(c *storagev1alpha1.ManagedCluster) string {
	switch {
	case !c.IsAdopted():
		return "discovered"
	case c.Spec.ConnectionMode == storagev1alpha1.ClusterConnectionModeEdge:
		return "adopted"
	default:
		return ""
	}
}

func clusterSource(c *storagev1alpha1.ManagedCluster) string {
	if c.Spec.ConnectionMode == storagev1alpha1.ClusterConnectionModeEdge && c.Labels[constants.LabelRegistrationSource] == constants.RegistrationSourceAgent {
		return ClusterSourceAgent
	}
	return ClusterSourceEngine
}
