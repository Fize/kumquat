package application

import (
	"context"
	"fmt"
	"testing"

	contract "github.com/fize/kumquat/engine/internal/manager/rollout"
	appsv1 "k8s.io/api/apps/v1"
	policyv1 "k8s.io/api/policy/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestRolloutSkipsUnchangedAppliedClustersStatusWrite(t *testing.T) {
	ctx := context.Background()
	app := rolloutApp()
	app.Finalizers = []string{ApplicationFinalizer}
	app.Annotations = map[string]string{lastRolloutProviderKey: string(appsv1alpha1.RolloutProviderKruise)}
	app.Spec.Template = toRaw(&corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "new"}}}})
	app.Status.Placement.Topology = []appsv1alpha1.ClusterTopology{{Name: "a", Replicas: 1}}
	app.Status.AppliedClusters = []string{"a"}
	r := rolloutControllerFixture(t, app, map[string]client.Client{"a": fake.NewClientBuilder().WithScheme(setupScheme()).Build()})
	hub := r.Client
	statusUpdates := 0
	preAdapterStatusUpdates := 0
	adapterCalled := false
	conflicting := interceptor.NewClient(hub.(client.WithWatch), interceptor.Funcs{SubResourceUpdate: func(context.Context, client.Client, string, client.Object, ...client.SubResourceUpdateOption) error {
		statusUpdates++
		if !adapterCalled {
			preAdapterStatusUpdates++
		}
		return errors.NewConflict(schema.GroupResource{Group: appsv1alpha1.GroupVersion.Group, Resource: "applications"}, app.Name, fmt.Errorf("concurrent status update"))
	}})
	r.Client = conflicting
	r.APIReader = conflicting
	r.RolloutCoordinator.Adapters[appsv1alpha1.RolloutProviderKruise] = &stubRolloutAdapter{reconcile: func(context.Context, *appsv1alpha1.Application, RolloutTarget) error {
		adapterCalled = true
		return nil
	}}

	_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(app)})
	require.Error(t, err)
	require.True(t, errors.IsConflict(err))
	require.True(t, adapterCalled, "unchanged cleanup coverage must not block adapter reconciliation")
	require.Zero(t, preAdapterStatusUpdates, "unchanged cleanup coverage must skip its status write")
	require.Positive(t, statusUpdates, "rollout status persistence should still report its conflict")
}

func TestRolloutPersistsNewAppliedClustersBeforeAdapter(t *testing.T) {
	ctx := context.Background()
	app := rolloutApp()
	app.Finalizers = []string{ApplicationFinalizer}
	app.Annotations = map[string]string{lastRolloutProviderKey: string(appsv1alpha1.RolloutProviderKruise)}
	app.Spec.Template = toRaw(&corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "new"}}}})
	app.Status.Placement.Topology = []appsv1alpha1.ClusterTopology{{Name: "a", Replicas: 1}}
	r := rolloutControllerFixture(t, app, map[string]client.Client{"a": fake.NewClientBuilder().WithScheme(setupScheme()).Build()})
	hub := r.Client
	statusUpdates := 0
	conflicting := interceptor.NewClient(hub.(client.WithWatch), interceptor.Funcs{SubResourceUpdate: func(context.Context, client.Client, string, client.Object, ...client.SubResourceUpdateOption) error {
		statusUpdates++
		return errors.NewConflict(schema.GroupResource{Group: appsv1alpha1.GroupVersion.Group, Resource: "applications"}, app.Name, fmt.Errorf("concurrent status update"))
	}})
	r.Client = conflicting
	r.APIReader = conflicting
	adapterCalled := false
	r.RolloutCoordinator.Adapters[appsv1alpha1.RolloutProviderKruise] = &stubRolloutAdapter{reconcile: func(context.Context, *appsv1alpha1.Application, RolloutTarget) error {
		adapterCalled = true
		return nil
	}}

	_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(app)})
	require.Error(t, err)
	require.True(t, errors.IsConflict(err), "the initial cleanup-coverage write must preserve conflict semantics")
	require.Equal(t, 1, statusUpdates)
	require.False(t, adapterCalled, "adapter must wait until cleanup coverage is durable")
}

func TestSequentialNotStartedTargetsRemainPending(t *testing.T) {
	ctx := context.Background()
	app := rolloutApp()
	app.Annotations = map[string]string{lastRolloutProviderKey: string(appsv1alpha1.RolloutProviderKruise)}
	app.Finalizers = []string{ApplicationFinalizer}
	app.Spec.Template = toRaw(&corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "new"}}}})
	app.Spec.RolloutStrategy.ClusterOrder = &appsv1alpha1.ClusterOrder{Mode: appsv1alpha1.ClusterOrderSequential, Clusters: []string{"a", "b"}}
	app.Status.Placement.Topology = []appsv1alpha1.ClusterTopology{{Name: "a", Replicas: 1}, {Name: "b", Replicas: 1}}
	a := fake.NewClientBuilder().WithScheme(setupScheme()).Build()
	getsB := 0
	b := fake.NewClientBuilder().WithScheme(setupScheme()).WithInterceptorFuncs(interceptor.Funcs{Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
		getsB++
		return fmt.Errorf("unstarted target observed")
	}}).Build()
	r := rolloutControllerFixture(t, app, map[string]client.Client{"a": a, "b": b})
	events := []string{}
	r.RolloutCoordinator.Adapters[appsv1alpha1.RolloutProviderKruise] = &recordingAdapter{events: &events, phase: appsv1alpha1.RolloutPhaseProgressing}
	_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(app)})
	require.NoError(t, err)
	require.Zero(t, getsB)
	got := &appsv1alpha1.Application{}
	require.NoError(t, r.Get(ctx, client.ObjectKeyFromObject(app), got))
	for _, cs := range got.Status.ClustersStatus {
		if cs.ClusterName == "b" {
			require.NotNil(t, cs.Rollout)
			require.Equal(t, appsv1alpha1.RolloutPhasePending, cs.Rollout.Phase)
			return
		}
	}
	t.Fatal("missing pending target status")
}

func TestFinalizerRemovalConflictPreservesNewFinalizer(t *testing.T) {
	ctx := context.Background()
	app := rolloutApp()
	app.Spec.RolloutStrategy = nil
	app.Finalizers = []string{ApplicationFinalizer}
	r := rolloutControllerFixture(t, app, map[string]client.Client{})
	hub := r.Client
	require.NoError(t, r.Delete(ctx, app))
	require.NoError(t, r.Get(ctx, client.ObjectKeyFromObject(app), app))
	attempts := 0
	guarded := interceptor.NewClient(hub.(client.WithWatch), interceptor.Funcs{Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
		attempts++
		if attempts == 1 {
			fresh := &appsv1alpha1.Application{}
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(app), fresh))
			fresh.Finalizers = append(fresh.Finalizers, "other.example/finalizer")
			if fresh.Annotations == nil {
				fresh.Annotations = map[string]string{}
			}
			fresh.Annotations["other.example/note"] = "fresh"
			require.NoError(t, c.Update(ctx, fresh))
		}
		return c.Patch(ctx, obj, patch, opts...)
	}})
	r.Client = guarded
	r.APIReader = guarded
	_, err := r.reconcileDelete(ctx, app)
	require.NoError(t, err)
	require.Greater(t, attempts, 1)
	got := &appsv1alpha1.Application{}
	require.NoError(t, hub.Get(ctx, client.ObjectKeyFromObject(app), got))
	require.Equal(t, []string{"other.example/finalizer"}, got.Finalizers)
	require.Equal(t, "fresh", got.Annotations["other.example/note"])
}

// Opaque ConfigMap state stands in for provider-owned resources; Application
// must neither interpret it nor forget cleanup across a fresh reconciler.
func opaqueStateAdapter() *stubRolloutAdapter {
	object := func(app *appsv1alpha1.Application) *corev1.ConfigMap {
		return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "provider-state", Namespace: app.Namespace}}
	}
	return &stubRolloutAdapter{
		reconcile: func(ctx context.Context, app *appsv1alpha1.Application, target RolloutTarget) error {
			err := target.Client.Create(ctx, object(app))
			if errors.IsAlreadyExists(err) {
				return nil
			}
			return err
		},
		state: func(ctx context.Context, app *appsv1alpha1.Application, target RolloutTarget) (bool, error) {
			err := target.Client.Get(ctx, client.ObjectKeyFromObject(object(app)), object(app))
			if errors.IsNotFound(err) {
				return false, nil
			}
			return err == nil, err
		},
		delete: func(ctx context.Context, app *appsv1alpha1.Application, target RolloutTarget) error {
			obj := object(app)
			err := target.Client.Delete(ctx, obj)
			if err != nil && !errors.IsNotFound(err) {
				return err
			}
			err = target.Client.Get(ctx, client.ObjectKeyFromObject(obj), obj)
			if errors.IsNotFound(err) {
				return nil
			}
			if err != nil {
				return err
			}
			return fmt.Errorf("provider cleanup pending")
		},
	}
}
func TestPartialRolloutPersistsCleanupCoverageBeforeDeletion(t *testing.T) {
	ctx := context.Background()
	app := rolloutApp()
	app.Finalizers = []string{ApplicationFinalizer}
	app.Spec.Template = toRaw(&corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "new"}}}})
	app.Status.Placement.Topology = []appsv1alpha1.ClusterTopology{{Name: "a", Replicas: 1}, {Name: "b", Replicas: 1}}
	a := fake.NewClientBuilder().WithScheme(setupScheme()).Build()
	b := fake.NewClientBuilder().WithScheme(setupScheme()).WithInterceptorFuncs(interceptor.Funcs{Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error {
		return fmt.Errorf("b write denied")
	}}).Build()
	r := rolloutControllerFixture(t, app, map[string]client.Client{"a": a, "b": b})
	r.RolloutCoordinator.Adapters[appsv1alpha1.RolloutProviderKruise] = opaqueStateAdapter()
	_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(app)})
	require.ErrorContains(t, err, "b write denied")
	got := &appsv1alpha1.Application{}
	require.NoError(t, r.Get(ctx, client.ObjectKeyFromObject(app), got))
	require.ElementsMatch(t, []string{"a", "b"}, got.Status.AppliedClusters)
	obj := &corev1.ConfigMap{}
	key := client.ObjectKey{Name: "provider-state", Namespace: app.Namespace}
	require.NoError(t, a.Get(ctx, key, obj))
	require.NoError(t, r.Delete(ctx, got))
	require.NoError(t, r.Get(ctx, client.ObjectKeyFromObject(app), got))
	_, err = r.reconcileDelete(ctx, got)
	require.NoError(t, err)
	require.True(t, errors.IsNotFound(a.Get(ctx, key, obj)))
	require.True(t, errors.IsNotFound(r.Get(ctx, client.ObjectKeyFromObject(app), got)))
}
func TestDeletionStillCleansWorkloadAndPDBWhileRolloutPending(t *testing.T) {
	ctx := context.Background()
	app := rolloutApp()
	app.Finalizers = []string{ApplicationFinalizer}
	app.Status.AppliedClusters = []string{"a"}
	app.Spec.Resiliency = &appsv1alpha1.ResiliencyPolicy{}
	d := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: app.Name, Namespace: app.Namespace}}
	pdb := &policyv1.PodDisruptionBudget{ObjectMeta: d.ObjectMeta}
	target := fake.NewClientBuilder().WithScheme(setupScheme()).WithObjects(d, pdb).Build()
	r := rolloutControllerFixture(t, app, map[string]client.Client{"a": target})
	pending := true
	r.RolloutCoordinator.Adapters[appsv1alpha1.RolloutProviderKruise] = &stubRolloutAdapter{delete: func(context.Context, *appsv1alpha1.Application, RolloutTarget) error {
		if pending {
			return fmt.Errorf("provider cleanup pending")
		}
		return nil
	}}
	require.NoError(t, r.Delete(ctx, app))
	require.NoError(t, r.Get(ctx, client.ObjectKeyFromObject(app), app))
	_, err := r.reconcileDelete(ctx, app)
	require.ErrorContains(t, err, "pending")
	require.True(t, errors.IsNotFound(target.Get(ctx, client.ObjectKeyFromObject(d), d)))
	require.True(t, errors.IsNotFound(target.Get(ctx, client.ObjectKeyFromObject(pdb), pdb)))
	got := &appsv1alpha1.Application{}
	require.NoError(t, r.Get(ctx, client.ObjectKeyFromObject(app), got))
	require.Contains(t, got.Finalizers, ApplicationFinalizer)
	pending = false
	_, err = r.reconcileDelete(ctx, got)
	require.NoError(t, err)
}
func TestDeletionAggregatesRolloutWorkloadAndPDBFailures(t *testing.T) {
	ctx := context.Background()
	app := rolloutApp()
	app.Finalizers = []string{ApplicationFinalizer}
	app.Status.AppliedClusters = []string{"a"}
	app.Spec.Resiliency = &appsv1alpha1.ResiliencyPolicy{}
	d := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: app.Name, Namespace: app.Namespace}}
	pdb := &policyv1.PodDisruptionBudget{ObjectMeta: d.ObjectMeta}
	deletes := []string{}
	target := fake.NewClientBuilder().WithScheme(setupScheme()).WithObjects(d, pdb).WithInterceptorFuncs(interceptor.Funcs{Delete: func(_ context.Context, _ client.WithWatch, obj client.Object, _ ...client.DeleteOption) error {
		kind := obj.GetObjectKind().GroupVersionKind().Kind
		deletes = append(deletes, kind)
		return fmt.Errorf("delete %s denied", kind)
	}}).Build()
	r := rolloutControllerFixture(t, app, map[string]client.Client{"a": target})
	r.RolloutCoordinator.Adapters[appsv1alpha1.RolloutProviderKruise] = &stubRolloutAdapter{delete: func(context.Context, *appsv1alpha1.Application, RolloutTarget) error {
		deletes = append(deletes, "provider")
		return fmt.Errorf("delete provider denied")
	}}
	require.NoError(t, r.Delete(ctx, app))
	require.NoError(t, r.Get(ctx, client.ObjectKeyFromObject(app), app))
	_, err := r.reconcileDelete(ctx, app)
	require.Error(t, err)
	for _, kind := range []string{"provider", "Deployment", "PodDisruptionBudget"} {
		require.Contains(t, deletes, kind)
		require.Contains(t, err.Error(), "delete "+kind+" denied")
	}
	got := &appsv1alpha1.Application{}
	require.NoError(t, r.Get(ctx, client.ObjectKeyFromObject(app), got))
	require.Contains(t, got.Finalizers, ApplicationFinalizer)
}
func TestDeletionRetainsRecoveryAcrossRestart(t *testing.T) {
	ctx := context.Background()
	app := rolloutApp()
	app.Finalizers = []string{ApplicationFinalizer}
	app.Status.AppliedClusters = []string{"a", "b"}
	app.Spec.Resiliency = &appsv1alpha1.ResiliencyPolicy{}
	d := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: app.Name, Namespace: app.Namespace, Annotations: map[string]string{"opaque-recovery": "retained"}}}
	pdb := &policyv1.PodDisruptionBudget{ObjectMeta: metav1.ObjectMeta{Name: app.Name, Namespace: app.Namespace}}
	a := fake.NewClientBuilder().WithScheme(setupScheme()).WithObjects(d, pdb).Build()
	b := fake.NewClientBuilder().WithScheme(setupScheme()).WithObjects(d.DeepCopy(), pdb.DeepCopy()).Build()
	r := rolloutControllerFixture(t, app, map[string]client.Client{"a": a, "b": b})
	independent := []string{}
	r.RolloutCoordinator.Adapters[appsv1alpha1.RolloutProviderKruise] = &stubRolloutAdapter{delete: func(_ context.Context, _ *appsv1alpha1.Application, target RolloutTarget) error {
		independent = append(independent, target.Cluster)
		return nil
	}}
	r.RolloutCoordinator.Adapters[appsv1alpha1.RolloutProviderKumquat] = &stubRolloutAdapter{delete: func(_ context.Context, _ *appsv1alpha1.Application, target RolloutTarget) error {
		if target.Cluster == "a" {
			return fmt.Errorf("%w: transient recovery failure", contract.ErrRecoveryRequired)
		}
		return nil
	}}
	require.NoError(t, r.Delete(ctx, app))
	require.NoError(t, r.Get(ctx, client.ObjectKeyFromObject(app), app))
	_, err := r.reconcileDelete(ctx, app)
	require.ErrorContains(t, err, "transient recovery failure")
	got := &appsv1alpha1.Application{}
	require.NoError(t, r.Get(ctx, client.ObjectKeyFromObject(app), got))
	require.Contains(t, got.Finalizers, ApplicationFinalizer)
	retained := &appsv1.Deployment{}
	require.NoError(t, a.Get(ctx, client.ObjectKeyFromObject(d), retained))
	require.Equal(t, "retained", retained.Annotations["opaque-recovery"])
	require.True(t, errors.IsNotFound(a.Get(ctx, client.ObjectKeyFromObject(pdb), &policyv1.PodDisruptionBudget{})))
	require.True(t, errors.IsNotFound(b.Get(ctx, client.ObjectKeyFromObject(d), &appsv1.Deployment{})))
	require.True(t, errors.IsNotFound(b.Get(ctx, client.ObjectKeyFromObject(pdb), &policyv1.PodDisruptionBudget{})))
	require.ElementsMatch(t, []string{"a", "b"}, independent)
	fresh := &ApplicationReconciler{Client: r.Client, ClientManager: r.ClientManager, RolloutCoordinator: newTestCoordinator(r.ClientManager)}
	_, err = fresh.reconcileDelete(ctx, got)
	require.NoError(t, err)
	require.True(t, errors.IsNotFound(a.Get(ctx, client.ObjectKeyFromObject(d), &appsv1.Deployment{})))
	require.True(t, errors.IsNotFound(fresh.Get(ctx, client.ObjectKeyFromObject(app), &appsv1alpha1.Application{})))
}
func TestRolloutAdapterTransitionsRecoverAcrossRestart(t *testing.T) {
	for _, tc := range []struct{ old, next appsv1alpha1.RolloutProvider }{{appsv1alpha1.RolloutProviderKumquat, ""}, {appsv1alpha1.RolloutProviderKruise, ""}, {appsv1alpha1.RolloutProviderKumquat, appsv1alpha1.RolloutProviderKruise}, {appsv1alpha1.RolloutProviderKruise, appsv1alpha1.RolloutProviderKumquat}} {
		t.Run(string(tc.old)+"-"+string(tc.next), func(t *testing.T) {
			ctx := context.Background()
			app := rolloutApp()
			app.Status.AppliedClusters = []string{"a"}
			app.Annotations = map[string]string{lastRolloutProviderKey: string(tc.old)}
			if tc.next == "" {
				app.Spec.RolloutStrategy = nil
			} else {
				app.Spec.RolloutStrategy.Provider = tc.next
			}
			obj := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "provider-state", Namespace: app.Namespace, Finalizers: []string{"test/hold"}}}
			target := fake.NewClientBuilder().WithScheme(setupScheme()).WithObjects(obj).Build()
			r := rolloutControllerFixture(t, app, map[string]client.Client{"a": target})
			r.RolloutCoordinator.Adapters[tc.old] = opaqueStateAdapter()
			require.ErrorContains(t, r.reconcileRolloutTransition(ctx, app), "pending")
			require.Equal(t, string(tc.old), app.Annotations[lastRolloutProviderKey])
			require.NoError(t, target.Get(ctx, client.ObjectKeyFromObject(obj), obj))
			obj.Finalizers = nil
			require.NoError(t, target.Update(ctx, obj))
			got := &appsv1alpha1.Application{}
			require.NoError(t, r.Get(ctx, client.ObjectKeyFromObject(app), got))
			fresh := &ApplicationReconciler{Client: r.Client, ClientManager: r.ClientManager, RolloutCoordinator: newTestCoordinator(r.ClientManager)}
			fresh.RolloutCoordinator.Adapters[tc.old] = opaqueStateAdapter()
			require.NoError(t, fresh.reconcileRolloutTransition(ctx, got))
			require.Equal(t, string(tc.next), got.Annotations[lastRolloutProviderKey])
			require.True(t, errors.IsNotFound(target.Get(ctx, client.ObjectKeyFromObject(obj), obj)))
		})
	}
}

// A cluster that was deleted cannot be reached and has nothing left to clean
// up; it must not hold the application's deletion forever.
func TestDeletionSkipsAClusterThatNoLongerExists(t *testing.T) {
	ctx := context.Background()
	app := rolloutApp()
	app.Finalizers = []string{ApplicationFinalizer}
	app.Status.AppliedClusters = []string{"a", "deleted"}
	d := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: app.Name, Namespace: app.Namespace}}
	target := fake.NewClientBuilder().WithScheme(setupScheme()).WithObjects(d).Build()
	r := rolloutControllerFixture(t, app, map[string]client.Client{"a": target})
	r.RolloutCoordinator.Adapters[appsv1alpha1.RolloutProviderKruise] = &stubRolloutAdapter{delete: func(context.Context, *appsv1alpha1.Application, RolloutTarget) error { return nil }}

	require.NoError(t, r.Delete(ctx, app))
	require.NoError(t, r.Get(ctx, client.ObjectKeyFromObject(app), app))
	_, err := r.reconcileDelete(ctx, app)
	require.NoError(t, err)
	require.True(t, errors.IsNotFound(target.Get(ctx, client.ObjectKeyFromObject(d), d)), "the reachable cluster is still cleaned up")
	require.True(t, errors.IsNotFound(r.Get(ctx, client.ObjectKeyFromObject(app), app)), "the application is released")
}
