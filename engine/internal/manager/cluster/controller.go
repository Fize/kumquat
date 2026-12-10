package cluster

import (
	"context"
	"encoding/base64"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/fize/kumquat/engine/internal/bootstraptoken"
	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	workspacev1alpha1 "github.com/fize/kumquat/engine/pkg/apis/workspace/v1alpha1"
	"github.com/fize/kumquat/engine/pkg/constants"
	"github.com/fize/kumquat/engine/pkg/observability"
	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/util/retry"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/fize/kumquat/engine/internal/manager/metrics"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

type ClusterReconciler struct {
	client.Client
	Scheme *runtime.Scheme
	// HeartbeatTimeout marks a cluster Offline when its heartbeat is older
	// than this: sent by the agent for Edge clusters, and by the manager's
	// HubStatusReporter for remote Hub clusters.
	HeartbeatTimeout time.Duration
	// HubStatusInterval is the remote Hub heartbeat interval; the reconciler
	// re-evaluates those clusters at this pace.
	HubStatusInterval time.Duration
	Namespace         string
	ClientManager     *ClientManager
	// HubReporter runs one heartbeat goroutine per remote Hub cluster.
	HubReporter *HubStatusReporter
}

const (
	defaultHeartbeatTimeout  = 5 * time.Minute
	defaultHubStatusInterval = time.Minute
)

// +kubebuilder:rbac:groups=storage.kumquat.io,resources=managedclusters,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=storage.kumquat.io,resources=managedclusters/status,verbs=get;update;patch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=apps.kumquat.io,resources=applications,verbs=get;list;watch
// +kubebuilder:rbac:groups=workspace.kumquat.io,resources=workspaces,verbs=get;list;watch

func (r *ClusterReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var cluster clusterv1alpha1.ManagedCluster
	if err := r.Get(ctx, req.NamespacedName, &cluster); err != nil {
		metrics.RemoveClusterMetrics(req.Name)
		if apierrors.IsNotFound(err) {
			r.stopHubHeartbeat(req.Name)
			if r.ClientManager != nil {
				r.ClientManager.RemoveClient(req.Name)
			}
		}
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !cluster.DeletionTimestamp.IsZero() {
		return r.reconcileDeletion(ctx, &cluster)
	}
	if !controllerutil.ContainsFinalizer(&cluster, constants.ClusterProtectionFinalizer) {
		before := cluster.DeepCopy()
		controllerutil.AddFinalizer(&cluster, constants.ClusterProtectionFinalizer)
		if err := r.Patch(ctx, &cluster, client.MergeFrom(before)); err != nil {
			return ctrl.Result{}, err
		}
	}
	original := cluster.DeepCopy()

	ctx, span := observability.Tracer().Start(ctx, "ClusterReconcile",
		trace.WithAttributes(
			attribute.String("cluster.name", cluster.Name),
			attribute.String("cluster.mode", string(cluster.Spec.ConnectionMode)),
		),
	)
	defer span.End()

	clusterList := &clusterv1alpha1.ManagedClusterList{}
	if err := r.List(ctx, clusterList); err == nil {
		metrics.SetManagedClusterTotal(len(clusterList.Items))
	}

	mode := cluster.Spec.ConnectionMode
	if mode == "" {
		mode = clusterv1alpha1.ClusterConnectionModeHub
	}

	var result ctrl.Result
	var err error
	if mode == clusterv1alpha1.ClusterConnectionModeHub {
		result, err = r.reconcileHub(ctx, &cluster, original)
	} else {
		r.stopHubHeartbeat(cluster.Name)
		result, err = r.reconcileEdge(ctx, &cluster, original)
	}
	if err == nil {
		r.warmCache(ctx, &cluster)
	}
	return result, err
}

// warmCache starts loading the pods of a ready, adopted cluster, so pod
// queries find them cached instead of waiting for the first full list.
func (r *ClusterReconciler) warmCache(ctx context.Context, cluster *clusterv1alpha1.ManagedCluster) {
	if r.ClientManager == nil || !cluster.IsAdopted() || cluster.Status.State != clusterv1alpha1.ClusterReady {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := r.ClientManager.Warm(ctx, cluster.Name); err != nil {
		ctrl.LoggerFrom(ctx).V(1).Info("Cannot warm the cluster cache yet", "cluster", cluster.Name, "error", err.Error())
	}
}

func (r *ClusterReconciler) reconcileHub(ctx context.Context, cluster, original *clusterv1alpha1.ManagedCluster) (ctrl.Result, error) {
	noSecretRef := cluster.Spec.SecretRef == nil || cluster.Spec.SecretRef.Name == ""

	if cluster.Spec.APIServer == clusterv1alpha1.LocalAPIServer || noSecretRef {
		// The Engine host cluster is reported by its own agent; a remote
		// cluster without credentials cannot be reached.
		r.stopHubHeartbeat(cluster.Name)
	}
	if cluster.Spec.APIServer == clusterv1alpha1.LocalAPIServer {
		if !noSecretRef {
			cluster.Status.State = clusterv1alpha1.ClusterRejected
			return ctrl.Result{}, r.patchStatus(ctx, cluster, original)
		}
		if cluster.Status.State != clusterv1alpha1.ClusterReady {
			if cluster.Status.ID == "" {
				cluster.Status.ID = uuid.New().String()
			}
			cluster.Status.State = clusterv1alpha1.ClusterReady
			metrics.SetClusterConnectionState(cluster.Name, true)
			return ctrl.Result{}, r.patchStatus(ctx, cluster, original)
		}
		return ctrl.Result{}, nil
	}
	if noSecretRef {
		cluster.Status.State = clusterv1alpha1.ClusterRejected
		metrics.SetClusterConnectionState(cluster.Name, false)
		return ctrl.Result{}, r.patchStatus(ctx, cluster, original)
	}
	if r.ClientManager != nil && r.ClientManager.ReleaseIfStale(cluster.Name, cluster.Annotations[constants.AnnotationCredentialsAppliedHash]) {
		ctrl.Log.Info("Released client built from rotated credentials", "cluster", cluster.Name)
	}

	if cluster.Status.ID == "" {
		cluster.Status.ID = uuid.New().String()
	}
	if cluster.Status.State == "" {
		cluster.Status.State = clusterv1alpha1.ClusterPending
	}

	interval := r.HubStatusInterval
	if interval <= 0 {
		interval = defaultHubStatusInterval
	}
	if r.HubReporter != nil && !r.HubReporter.Ensure(cluster.Name) {
		// The reporter starts with the manager; try again shortly.
		return ctrl.Result{RequeueAfter: time.Second}, r.patchStatus(ctx, cluster, original)
	}
	r.applyHeartbeat(cluster)
	return ctrl.Result{RequeueAfter: interval}, r.patchStatus(ctx, cluster, original)
}

// applyHeartbeat derives an adopted cluster's state from its heartbeat, sent
// by the agent for Edge clusters and by the HubStatusReporter goroutine for
// remote Hub clusters: Pending until the first heartbeat, Ready while it is
// fresh, Offline once it is older than HeartbeatTimeout, and Ready again when
// heartbeats resume. The scheduler only places onto Ready clusters.
func (r *ClusterReconciler) applyHeartbeat(cluster *clusterv1alpha1.ManagedCluster) {
	timeout := r.HeartbeatTimeout
	if timeout <= 0 {
		timeout = defaultHeartbeatTimeout
	}
	last := cluster.Status.LastKeepAliveTime
	switch {
	case last == nil:
		cluster.Status.State = clusterv1alpha1.ClusterPending
	case time.Since(last.Time) > timeout:
		if cluster.Status.State != clusterv1alpha1.ClusterOffline {
			cluster.Status.State = clusterv1alpha1.ClusterOffline
			metrics.SetClusterConnectionState(cluster.Name, false)
			ctrl.Log.Info("Cluster went offline", "cluster", cluster.Name, "last_heartbeat", last.Time)
		}
	default:
		metrics.SetHeartbeatLatency(cluster.Name, time.Since(last.Time))
		if cluster.Status.State != clusterv1alpha1.ClusterReady {
			cluster.Status.State = clusterv1alpha1.ClusterReady
			metrics.SetClusterConnectionState(cluster.Name, true)
		}
	}
}

func (r *ClusterReconciler) stopHubHeartbeat(name string) {
	if r.HubReporter != nil {
		r.HubReporter.Stop(name)
	}
}

func (r *ClusterReconciler) reconcileEdge(ctx context.Context, cluster, original *clusterv1alpha1.ManagedCluster) (ctrl.Result, error) {
	if cluster.Annotations != nil {
		hasCredentials := cluster.Annotations[constants.AnnotationCredentialsToken] != "" ||
			cluster.Annotations[constants.AnnotationCredentialsCert] != "" ||
			cluster.Annotations[constants.AnnotationCredentialsCA] != ""
		if hasCredentials {
			if err := r.handleEdgeCredentials(ctx, cluster); err != nil {
				return ctrl.Result{}, err
			}
			return ctrl.Result{}, nil
		}
	}

	if cluster.Status.ID == "" {
		cluster.Status.ID = uuid.New().String()
	}
	if !cluster.IsAdopted() {
		// A self-registered cluster waits for an administrator. Its agent
		// sends no heartbeat meanwhile, and Pending keeps the scheduler off
		// it. Adopting it changes the spec, which triggers a reconcile.
		cluster.Status.State = clusterv1alpha1.ClusterPending
		return ctrl.Result{}, r.patchStatus(ctx, cluster, original)
	}

	previousState := cluster.Status.State
	r.applyHeartbeat(cluster)
	// When the cluster comes online, drop the cached client so the next one
	// is built through the new tunnel session.
	if cluster.Status.State == clusterv1alpha1.ClusterReady && previousState != clusterv1alpha1.ClusterReady && r.ClientManager != nil {
		r.ClientManager.RemoveClient(cluster.Name)
		ctrl.Log.Info("Removed stale client cache for cluster coming online", "cluster", cluster.Name, "previousState", previousState)
	}
	return ctrl.Result{RequeueAfter: 10 * time.Second}, r.patchStatus(ctx, cluster, original)
}

func (r *ClusterReconciler) handleEdgeCredentials(ctx context.Context, consumed *clusterv1alpha1.ManagedCluster) error {
	consumedHash := consumed.Annotations[constants.AnnotationCredentialsHash]
	if consumedHash == "" {
		return fmt.Errorf("published credential hash is required")
	}
	secretName := fmt.Sprintf("cluster-creds-%s", consumed.Name)
	secretNamespace := r.Namespace
	if secretNamespace == "" {
		secretNamespace = constants.DefaultNamespace
	}

	var applied bool
	var apiServerURL string
	clusterKey := client.ObjectKeyFromObject(consumed)
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var live clusterv1alpha1.ManagedCluster
		if err := r.Get(ctx, clusterKey, &live); err != nil {
			return err
		}
		if live.Annotations[constants.AnnotationCredentialsHash] != consumedHash {
			return nil
		}
		caDataB64 := live.Annotations[constants.AnnotationCredentialsCA]
		token := live.Annotations[constants.AnnotationCredentialsToken]
		certDataB64 := live.Annotations[constants.AnnotationCredentialsCert]
		keyDataB64 := live.Annotations[constants.AnnotationCredentialsKey]
		if caDataB64 == "" || (token == "" && (certDataB64 == "" || keyDataB64 == "")) {
			return fmt.Errorf("published credentials are incomplete")
		}
		caData, err := base64.StdEncoding.DecodeString(caDataB64)
		if err != nil {
			return fmt.Errorf("decode credential CA: %w", err)
		}
		var certData, keyData []byte
		if token == "" {
			certData, err = base64.StdEncoding.DecodeString(certDataB64)
			if err != nil {
				return fmt.Errorf("decode client certificate: %w", err)
			}
			keyData, err = base64.StdEncoding.DecodeString(keyDataB64)
			if err != nil {
				return fmt.Errorf("decode client key: %w", err)
			}
		}
		apiServerURL = live.Annotations[constants.AnnotationAPIServerURL]
		secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: secretName, Namespace: secretNamespace}}
		if _, err := ctrl.CreateOrUpdate(ctx, r.Client, secret, func() error {
			secret.Annotations = map[string]string{constants.AnnotationCredentialsAppliedHash: consumedHash}
			secret.Data = map[string][]byte{"caData": caData}
			if token != "" {
				secret.Data["token"] = []byte(token)
			} else {
				secret.Data["certData"] = certData
				secret.Data["keyData"] = keyData
			}
			return nil
		}); err != nil {
			return err
		}
		var latest clusterv1alpha1.ManagedCluster
		if err := r.Get(ctx, clusterKey, &latest); err != nil {
			return err
		}
		if latest.Annotations[constants.AnnotationCredentialsHash] != consumedHash {
			return nil
		}
		latest.Spec.SecretRef = &corev1.LocalObjectReference{Name: secretName}
		latest.Annotations[constants.AnnotationCredentialsAppliedHash] = consumedHash
		delete(latest.Annotations, constants.AnnotationCredentialsCA)
		delete(latest.Annotations, constants.AnnotationCredentialsToken)
		delete(latest.Annotations, constants.AnnotationAPIServerURL)
		delete(latest.Annotations, constants.AnnotationCredentialsCert)
		delete(latest.Annotations, constants.AnnotationCredentialsKey)
		if err := r.Update(ctx, &latest); err != nil {
			return err
		}
		applied = true
		return nil
	})
	if err != nil || !applied {
		return err
	}
	if r.ClientManager != nil {
		r.ClientManager.RemoveClient(consumed.Name)
	}
	var updated clusterv1alpha1.ManagedCluster
	if err := r.Get(ctx, clusterKey, &updated); err != nil {
		return err
	}
	original := updated.DeepCopy()
	// The state follows adoption and heartbeats, not credential delivery.
	updated.Status.APIServerURL = apiServerURL
	return r.Status().Patch(ctx, &updated, client.MergeFrom(original))
}

// deletionRecheckInterval is how often a blocked deletion is re-evaluated.
const deletionRecheckInterval = 10 * time.Second

// reconcileDeletion releases a deleting cluster once nothing depends on it.
//
// A Hub cluster is connected with credentials an administrator supplied; it
// is released once no application is placed on it and every workspace has
// removed its namespace from it (workspaces stop selecting a deleting
// cluster, and clean up there once no application remains).
//
// An Edge cluster is reached through its agent, so its agent must be stopped
// first: the cluster is released once it is no longer Ready (its heartbeat
// timed out, or it was never adopted). Applications still placed on it are
// rescheduled when it is gone. Its bootstrap token is revoked, so the agent
// cannot return.
func (r *ClusterReconciler) reconcileDeletion(ctx context.Context, cluster *clusterv1alpha1.ManagedCluster) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(cluster, constants.ClusterProtectionFinalizer) {
		return ctrl.Result{}, nil
	}
	original := cluster.DeepCopy()
	var reason, blocked string
	if cluster.Spec.ConnectionMode == clusterv1alpha1.ClusterConnectionModeEdge {
		r.stopHubHeartbeat(cluster.Name)
		if cluster.IsAdopted() {
			// Keep ageing the heartbeat so a stopped agent turns Offline.
			r.applyHeartbeat(cluster)
		}
		if cluster.Status.State == clusterv1alpha1.ClusterReady {
			reason = "AgentRunning"
			blocked = "the cluster's agent is still reporting; stop the agent, and the cluster is removed once its heartbeat times out"
		}
	} else {
		apps, err := r.placedApplications(ctx, cluster.Name)
		if err != nil {
			return ctrl.Result{}, err
		}
		if len(apps) > 0 {
			reason = "ApplicationsPlaced"
			blocked = fmt.Sprintf("applications are still placed on the cluster: %s", joinNames(apps))
		} else {
			workspaces, err := r.workspacesOn(ctx, cluster.Name)
			if err != nil {
				return ctrl.Result{}, err
			}
			if len(workspaces) > 0 {
				reason = "WorkspacesPresent"
				blocked = fmt.Sprintf("waiting for workspaces to remove their namespaces: %s", joinNames(workspaces))
			}
		}
	}
	if blocked != "" {
		meta.SetStatusCondition(&cluster.Status.Conditions, metav1.Condition{
			Type:    constants.ConditionDeletionBlocked,
			Status:  metav1.ConditionTrue,
			Reason:  reason,
			Message: blocked,
		})
		return ctrl.Result{RequeueAfter: deletionRecheckInterval}, r.patchStatus(ctx, cluster, original)
	}

	if cluster.Spec.ConnectionMode == clusterv1alpha1.ClusterConnectionModeEdge {
		if err := r.revokeBootstrapToken(ctx, cluster.Name); err != nil {
			return ctrl.Result{}, err
		}
	}
	r.stopHubHeartbeat(cluster.Name)
	if r.ClientManager != nil {
		r.ClientManager.RemoveClient(cluster.Name)
	}
	before := cluster.DeepCopy()
	controllerutil.RemoveFinalizer(cluster, constants.ClusterProtectionFinalizer)
	return ctrl.Result{}, client.IgnoreNotFound(r.Patch(ctx, cluster, client.MergeFrom(before)))
}

// placedApplications lists the applications scheduled onto, or still applied
// to, the cluster.
func (r *ClusterReconciler) placedApplications(ctx context.Context, clusterName string) ([]string, error) {
	var apps appsv1alpha1.ApplicationList
	if err := r.List(ctx, &apps); err != nil {
		return nil, fmt.Errorf("list applications: %w", err)
	}
	var names []string
	for i := range apps.Items {
		if appsv1alpha1.UsesCluster(&apps.Items[i], clusterName) {
			names = append(names, apps.Items[i].Namespace+"/"+apps.Items[i].Name)
		}
	}
	return names, nil
}

// workspacesOn lists the workspaces whose namespace is still on the cluster.
func (r *ClusterReconciler) workspacesOn(ctx context.Context, clusterName string) ([]string, error) {
	var workspaces workspacev1alpha1.WorkspaceList
	if err := r.List(ctx, &workspaces); err != nil {
		return nil, fmt.Errorf("list workspaces: %w", err)
	}
	var names []string
	for _, ws := range workspaces.Items {
		if slices.Contains(ws.Status.AppliedClusters, clusterName) {
			names = append(names, ws.Name)
		}
	}
	return names, nil
}

// revokeBootstrapToken deletes the Edge agent's bootstrap token, if it was
// issued for this cluster.
func (r *ClusterReconciler) revokeBootstrapToken(ctx context.Context, clusterName string) error {
	var secret corev1.Secret
	key := client.ObjectKey{Name: bootstraptoken.SecretName(clusterName), Namespace: bootstraptoken.Namespace}
	if err := r.Get(ctx, key, &secret); err != nil {
		return client.IgnoreNotFound(err)
	}
	if secret.Annotations[bootstraptoken.ClusterAnnotation] != clusterName {
		return nil
	}
	if err := r.Delete(ctx, &secret); client.IgnoreNotFound(err) != nil {
		return fmt.Errorf("revoke bootstrap token: %w", err)
	}
	ctrl.Log.Info("Revoked the bootstrap token of a deleted Edge cluster", "cluster", clusterName)
	return nil
}

func joinNames(names []string) string {
	const shown = 5
	if len(names) > shown {
		return fmt.Sprintf("%s and %d more", strings.Join(names[:shown], ", "), len(names)-shown)
	}
	return strings.Join(names, ", ")
}

func (r *ClusterReconciler) patchStatus(ctx context.Context, cluster, original *clusterv1alpha1.ManagedCluster) error {
	return r.Status().Patch(ctx, cluster, client.MergeFrom(original))
}

func (r *ClusterReconciler) SetupWithManager(mgr ctrl.Manager) error {
	// Reconciling a remote Hub cluster now reads it over the network; one slow
	// cluster must not hold up the others.
	return ctrl.NewControllerManagedBy(mgr).
		For(&clusterv1alpha1.ManagedCluster{}).
		WithOptions(controller.Options{MaxConcurrentReconciles: 4}).
		Complete(r)
}
