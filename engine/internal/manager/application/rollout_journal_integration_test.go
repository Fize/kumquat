package application

import (
	"context"
	"fmt"
	"testing"

	kruise "github.com/fize/kumquat/engine/internal/addon/kruiserollout/adapter"
	contract "github.com/fize/kumquat/engine/internal/manager/rollout"
	ext "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"

	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// These integration regressions exercise real Hub journal status writes crossing
// the adapter/Application boundary. A stub cannot reproduce journal RV behavior.
func journalIntegrationRoutingFixture(t *testing.T) (*appsv1alpha1.Application, client.Client, *corev1.Service, *unstructured.Unstructured) {
	t.Helper()
	app := rolloutApp()
	ensureTestApplicationIdentity(app)
	s := app.Spec.RolloutStrategy
	s.Type = appsv1alpha1.RolloutTypeBlueGreen
	s.Canary = nil
	s.BlueGreen = &appsv1alpha1.BlueGreenStrategy{ActiveService: "active", PromotionPolicy: appsv1alpha1.PromotionAutomatic}
	s.ProviderConfig = &appsv1alpha1.RolloutProviderConfig{Kruise: &appsv1alpha1.KruiseProviderConfig{Patches: []appsv1alpha1.RolloutPatch{{Op: "add", Path: "/spec/strategy/blueGreen/trafficRoutings", Value: &ext.JSON{Raw: []byte(`[{"ingress":{"name":"route"}}]`)}}}}}
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "active", Namespace: app.Namespace, UID: "service-uid", Labels: map[string]string{"kumquat.io/application-id": "original-app", "kumquat.io/workspace-id": "original-space", "app.kubernetes.io/managed-by": "original-manager", "unrelated": "kept"}, Annotations: map[string]string{contract.RoutingAuthorizationKey: contract.RoutingAuthorization(app), "unrelated": "kept"}}}
	ingress := &unstructured.Unstructured{}
	ingress.SetAPIVersion("networking.k8s.io/v1")
	ingress.SetKind("Ingress")
	ingress.SetName("route")
	ingress.SetNamespace(app.Namespace)
	ingress.SetUID("ingress-uid")
	ingress.SetAnnotations(map[string]string{contract.RoutingAuthorizationKey: contract.RoutingAuthorization(app), "unrelated": "kept"})
	return app, fake.NewClientBuilder().WithScheme(setupTestScheme()).WithObjects(svc, ingress).Build(), svc, ingress
}
func journalIntegrationStore(t *testing.T, app *appsv1alpha1.Application) *kruise.RoutingClaimStore {
	t.Helper()
	hub := fake.NewClientBuilder().WithScheme(setupTestScheme()).WithObjects(app.DeepCopy()).WithStatusSubresource(&appsv1alpha1.Application{}).Build()
	return &kruise.RoutingClaimStore{Client: hub, Reader: hub}
}
func journalIntegrationAdapter(t *testing.T, app *appsv1alpha1.Application) *kruise.KruiseAdapter {
	return &kruise.KruiseAdapter{Claims: journalIntegrationStore(t, app)}
}

func journalControllerFixture(t *testing.T, app *appsv1alpha1.Application, targets map[string]client.Client) *ApplicationReconciler {
	r := rolloutControllerFixture(t, app, targets)
	r.RolloutCoordinator.Adapters[appsv1alpha1.RolloutProviderKruise] = &kruise.KruiseAdapter{Claims: &kruise.RoutingClaimStore{Client: r.Client, Reader: r.Client}, DryRun: func(context.Context, client.Client, *unstructured.Unstructured) error { return nil }}
	return r
}
func TestRolloutJournalPreservesConcurrentSchedulerStatus(t *testing.T) {
	ctx := context.Background()
	app, target, _, _ := journalIntegrationRoutingFixture(t)
	app.Finalizers = []string{ApplicationFinalizer}
	app.Spec.Template = toRaw(&corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "new"}}}})
	app.Status.Placement.Topology = []appsv1alpha1.ClusterTopology{{Name: "a", Replicas: 4}}
	app.Status.SchedulingPhase = appsv1alpha1.Pending
	blocked := interceptor.NewClient(target.(client.WithWatch), interceptor.Funcs{Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
		if obj.GetObjectKind().GroupVersionKind().Kind == "Rollout" {
			return fmt.Errorf("stop after journal")
		}
		return c.Create(ctx, obj, opts...)
	}})
	r := journalControllerFixture(t, app, map[string]client.Client{"a": blocked})
	hub := r.Client
	updated := false
	source := interceptor.NewClient(hub.(client.WithWatch), interceptor.Funcs{SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
		if a, ok := obj.(*appsv1alpha1.Application); ok && len(a.Status.RoutingClaims) > 0 && !updated {
			updated = true
			fresh := &appsv1alpha1.Application{}
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(app), fresh))
			fresh.Status.Placement.Topology = []appsv1alpha1.ClusterTopology{{Name: "b", Replicas: 7}}
			fresh.Status.SchedulingPhase = appsv1alpha1.Scheduled
			require.NoError(t, c.Status().Update(ctx, fresh))
		}
		return c.SubResource(sub).Update(ctx, obj, opts...)
	}})
	r.Client = source
	r.APIReader = source
	r.RolloutCoordinator.Adapters[appsv1alpha1.RolloutProviderKruise].(*kruise.KruiseAdapter).Claims = &kruise.RoutingClaimStore{Client: source, Reader: source}
	_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(app)})
	require.ErrorContains(t, err, "stop after journal")
	require.True(t, updated)
	got := &appsv1alpha1.Application{}
	require.NoError(t, hub.Get(ctx, client.ObjectKeyFromObject(app), got))
	require.Equal(t, []appsv1alpha1.ClusterTopology{{Name: "b", Replicas: 7}}, got.Status.Placement.Topology)
	require.Equal(t, appsv1alpha1.Scheduled, got.Status.SchedulingPhase)
	require.NotEmpty(t, got.Status.RoutingClaims)
	require.NotEmpty(t, got.Status.ClustersStatus)
	require.Equal(t, appsv1alpha1.RolloutPhaseFailed, got.Status.ClustersStatus[0].Rollout.Phase)
}

func TestJournalMutationCannotCommitStaleProviderTransition(t *testing.T) {
	ctx := context.Background()
	app, target, _, _ := journalIntegrationRoutingFixture(t)
	app.Status.AppliedClusters = []string{"a"}
	app.Finalizers = []string{ApplicationFinalizer}
	app.Annotations = map[string]string{lastRolloutProviderKey: string(appsv1alpha1.RolloutProviderKruise)}
	require.NoError(t, journalIntegrationAdapter(t, app).Reconcile(ctx, app, RolloutTarget{Client: target, Cluster: "a", Replicas: 4}))
	app.Spec.RolloutStrategy = nil
	r := journalControllerFixture(t, app, map[string]client.Client{"a": target})
	hub := r.Client
	mutated := false
	source := interceptor.NewClient(hub.(client.WithWatch), interceptor.Funcs{SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
		if !mutated {
			mutated = true
			fresh := &appsv1alpha1.Application{}
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(app), fresh))
			fresh.Spec.RolloutStrategy = rolloutApp().Spec.RolloutStrategy
			fresh.Annotations["user.example/note"] = "concurrent"
			fresh.Finalizers = append(fresh.Finalizers, "other.example/finalizer")
			require.NoError(t, c.Update(ctx, fresh))
		}
		return c.SubResource(sub).Update(ctx, obj, opts...)
	}})
	r.Client = source
	r.APIReader = source
	r.RolloutCoordinator.Adapters[appsv1alpha1.RolloutProviderKruise].(*kruise.KruiseAdapter).Claims = &kruise.RoutingClaimStore{Client: source, Reader: source}
	require.NoError(t, r.Get(ctx, client.ObjectKeyFromObject(app), app))
	err := r.reconcileRolloutTransition(ctx, app)
	require.Error(t, err, "stale provider transition must retry")
	got := &appsv1alpha1.Application{}
	require.NoError(t, hub.Get(ctx, client.ObjectKeyFromObject(app), got))
	require.NotNil(t, got.Spec.RolloutStrategy)
	require.Equal(t, "concurrent", got.Annotations["user.example/note"])
	require.Contains(t, got.Finalizers, "other.example/finalizer")
	require.Equal(t, string(appsv1alpha1.RolloutProviderKruise), got.Annotations[lastRolloutProviderKey])
}

func TestJournalDeletionPreservesConcurrentFinalizerAndMetadata(t *testing.T) {
	ctx := context.Background()
	app, target, _, _ := journalIntegrationRoutingFixture(t)
	app.Status.AppliedClusters = []string{"a"}
	app.Finalizers = []string{ApplicationFinalizer}
	app.Annotations = map[string]string{lastRolloutProviderKey: string(appsv1alpha1.RolloutProviderKruise)}
	require.NoError(t, journalIntegrationAdapter(t, app).Reconcile(ctx, app, RolloutTarget{Client: target, Cluster: "a", Replicas: 4}))
	r := journalControllerFixture(t, app, map[string]client.Client{"a": target})
	hub := r.Client
	require.NoError(t, r.Delete(ctx, app))
	require.NoError(t, r.Get(ctx, client.ObjectKeyFromObject(app), app))
	mutated := false
	source := interceptor.NewClient(hub.(client.WithWatch), interceptor.Funcs{SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
		if !mutated {
			mutated = true
			fresh := &appsv1alpha1.Application{}
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(app), fresh))
			fresh.Annotations["user.example/note"] = "retained"
			fresh.Finalizers = append(fresh.Finalizers, "other.example/finalizer")
			require.NoError(t, c.Update(ctx, fresh))
		}
		return c.SubResource(sub).Update(ctx, obj, opts...)
	}})
	r.Client = source
	r.APIReader = source
	r.RolloutCoordinator.Adapters[appsv1alpha1.RolloutProviderKruise].(*kruise.KruiseAdapter).Claims = &kruise.RoutingClaimStore{Client: source, Reader: source}
	_, err := r.reconcileDelete(ctx, app)
	require.NoError(t, err)
	got := &appsv1alpha1.Application{}
	require.NoError(t, hub.Get(ctx, client.ObjectKeyFromObject(app), got))
	require.Equal(t, "retained", got.Annotations["user.example/note"])
	require.Equal(t, []string{"other.example/finalizer"}, got.Finalizers)
}
