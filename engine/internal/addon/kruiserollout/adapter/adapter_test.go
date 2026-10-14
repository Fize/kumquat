package adapter

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"testing"

	contract "github.com/fize/kumquat/engine/internal/manager/rollout"
	apps "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	storage "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	kumlabels "github.com/fize/kumquat/engine/pkg/util/labels"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	ext "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestKruiseLiveUpdateAndDelete(t *testing.T) {
	ctx := context.Background()
	app := rolloutApp()
	a := &KruiseAdapter{Claims: testRoutingStore(t, app), DryRun: func(context.Context, client.Client, *unstructured.Unstructured) error { return nil }}
	u, e := a.builder().BuildRollout(app, "a")
	require.NoError(t, e)
	u.SetFinalizers([]string{"provider/finalizer"})
	u.Object["status"] = map[string]interface{}{"phase": "Healthy"}
	c := fake.NewClientBuilder().WithScheme(setupTestScheme()).WithObjects(u).Build()
	target := contract.Target{Client: c, Cluster: "a"}
	app.Spec.RolloutStrategy.Canary.Steps[0].Replicas = intstr.FromString("30%")
	require.NoError(t, a.Reconcile(ctx, app, target))
	got := a.builder().BuildEmptyRollout(app)
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(got), got))
	require.Equal(t, []string{"provider/finalizer"}, got.GetFinalizers())
	phase, _, _ := unstructured.NestedString(got.Object, "status", "phase")
	require.Equal(t, "Healthy", phase)
	require.Empty(t, got.GetOwnerReferences())
	require.ErrorContains(t, a.Delete(ctx, app, target), "pending")
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(got), got))
	got.SetFinalizers(nil)
	require.NoError(t, c.Update(ctx, got))
	require.NoError(t, a.Delete(ctx, app, target))
}
func TestKruiseConflictRetry(t *testing.T) {
	app := rolloutApp()
	u, e := NewRolloutBuilder().BuildRollout(app, "a")
	require.NoError(t, e)
	app.Spec.RolloutStrategy.Canary.Steps[0].Replicas = intstr.FromString("30%")
	count := 0
	c := fake.NewClientBuilder().WithScheme(setupTestScheme()).WithObjects(u).WithInterceptorFuncs(interceptor.Funcs{Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
		count++
		if count == 1 {
			return apierrors.NewConflict(schema.GroupResource{Group: "rollouts.kruise.io", Resource: "rollouts"}, obj.GetName(), errors.New("concurrent update"))
		}
		return c.Update(ctx, obj, opts...)
	}}).Build()
	require.NoError(t, (testKruiseAdapter(t, app)).Reconcile(context.Background(), app, contract.Target{Client: c, Cluster: "a"}))
	require.Equal(t, 2, count)
}

func TestKruiseReconcileSignalsWorkloadGenerationWithoutOverwritingProviderMetadata(t *testing.T) {
	ctx := context.Background()
	app := rolloutApp()
	rollout, err := NewRolloutBuilder().BuildRollout(app, "a")
	require.NoError(t, err)
	annotations := rollout.GetAnnotations()
	annotations["rollouts.kruise.io/hash"] = "provider-hash"
	rollout.SetAnnotations(annotations)
	workload := &unstructured.Unstructured{}
	workload.SetAPIVersion(app.Spec.Workload.APIVersion)
	workload.SetKind(app.Spec.Workload.Kind)
	workload.SetName(app.Name)
	workload.SetNamespace(app.Namespace)
	workload.SetGeneration(7)
	c := fake.NewClientBuilder().WithScheme(setupTestScheme()).WithObjects(rollout, workload).Build()
	adapter := testKruiseAdapter(t, app)
	target := contract.Target{Client: c, Cluster: "a"}

	require.NoError(t, adapter.Reconcile(ctx, app, target))
	got := NewRolloutBuilder().BuildEmptyRollout(app)
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(got), got))
	require.Equal(t, "7", got.GetAnnotations()[workloadGenerationAnnotation])
	require.Equal(t, "provider-hash", got.GetAnnotations()["rollouts.kruise.io/hash"])

	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(workload), workload))
	workload.SetGeneration(8)
	require.NoError(t, c.Update(ctx, workload))
	require.NoError(t, adapter.Reconcile(ctx, app, target))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(got), got))
	require.Equal(t, "8", got.GetAnnotations()[workloadGenerationAnnotation])
	require.Equal(t, "provider-hash", got.GetAnnotations()["rollouts.kruise.io/hash"])
}

func TestKruiseWorkloadReadyRequiresOwnedObservedRollout(t *testing.T) {
	ctx := context.Background()
	app := rolloutApp()
	target := contract.Target{Cluster: "edge"}
	adapter := testKruiseAdapter(t, app)

	t.Run("missing", func(t *testing.T) {
		target.Client = fake.NewClientBuilder().WithScheme(setupTestScheme()).Build()
		ready, err := adapter.WorkloadReady(ctx, app, target)
		require.NoError(t, err)
		require.False(t, ready)
	})

	for _, tc := range []struct {
		name       string
		generation int64
		observed   *int64
		want       bool
	}{
		{name: "unobserved", generation: 2},
		{name: "lagging", generation: 2, observed: int64Pointer(1)},
		{name: "equal", generation: 2, observed: int64Pointer(2), want: true},
		{name: "ahead", generation: 2, observed: int64Pointer(3), want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u, err := adapter.builder().BuildRollout(app, target.Cluster)
			require.NoError(t, err)
			u.SetGeneration(tc.generation)
			if tc.observed != nil {
				u.Object["status"] = map[string]interface{}{"observedGeneration": *tc.observed}
			}
			target.Client = fake.NewClientBuilder().WithScheme(setupTestScheme()).WithObjects(u).Build()
			ready, err := adapter.WorkloadReady(ctx, app, target)
			require.NoError(t, err)
			require.Equal(t, tc.want, ready)
		})
	}
}

func TestKruiseWorkloadReadyRejectsForeignRollout(t *testing.T) {
	ctx := context.Background()
	app := rolloutApp()
	adapter := testKruiseAdapter(t, app)
	for _, mutate := range []func(*unstructured.Unstructured){
		func(u *unstructured.Unstructured) {
			u.SetLabels(map[string]string{contract.OwnerLabel: "another-application"})
		},
		func(u *unstructured.Unstructured) {
			u.SetAnnotations(map[string]string{contract.ApplicationAnnotation: app.Namespace + "/" + app.Name, "rollouts.kumquat.io/cluster": "another-edge"})
		},
	} {
		u, err := adapter.builder().BuildRollout(app, "edge")
		require.NoError(t, err)
		u.SetGeneration(1)
		u.Object["status"] = map[string]interface{}{"observedGeneration": int64(1)}
		mutate(u)
		target := contract.Target{Client: fake.NewClientBuilder().WithScheme(setupTestScheme()).WithObjects(u).Build(), Cluster: "edge"}
		ready, err := adapter.WorkloadReady(ctx, app, target)
		require.Error(t, err)
		require.False(t, ready)
	}
}

func int64Pointer(value int64) *int64 { return &value }

func TestKruisePreflightUsesStrictDryRun(t *testing.T) {
	app := rolloutApp()
	called := false
	c := fake.NewClientBuilder().WithScheme(setupTestScheme()).WithInterceptorFuncs(interceptor.Funcs{Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
		called = true
		options := (&client.CreateOptions{}).ApplyOptions(opts)
		require.Equal(t, []string{"All"}, options.DryRun)
		require.NotNil(t, options.Raw)
		require.Equal(t, "Strict", options.Raw.FieldValidation)
		return nil
	}}).Build()
	require.NoError(t, (testKruiseAdapter(t, app)).Preflight(context.Background(), app, contract.Target{Client: c, Cluster: "a"}))
	require.True(t, called)
	list := &unstructured.UnstructuredList{}
	list.SetAPIVersion("rollouts.kruise.io/v1beta1")
	list.SetKind("RolloutList")
	require.NoError(t, c.List(context.Background(), list))
	require.Empty(t, list.Items, "preflight must make no real write")
}

func TestKruiseMissingWorkloadAPIPreventsAnyWrite(t *testing.T) {
	app := rolloutApp()
	app.Spec.Workload = apps.WorkloadGVK{APIVersion: "apps.kruise.io/v1alpha1", Kind: "CloneSet"}
	creates := 0
	c := fake.NewClientBuilder().WithScheme(setupTestScheme()).WithInterceptorFuncs(interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
		if obj.GetObjectKind().GroupVersionKind().Kind == "CloneSet" {
			return &meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: "apps.kruise.io", Kind: "CloneSet"}}
		}
		return c.Get(ctx, key, obj, opts...)
	}, Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error {
		creates++
		return nil
	}}).Build()
	err := (testKruiseAdapter(t, app)).Preflight(context.Background(), app, contract.Target{Client: c, Cluster: "edge"})
	require.ErrorContains(t, err, "unsupported target workload API")
	require.Zero(t, creates)
}

func TestKruiseRejectsForeignRoutingBeforeAnyAdoption(t *testing.T) {
	for _, kind := range []string{"Service", "Ingress", "HTTPRoute", "ConfigMap"} {
		t.Run(kind, func(t *testing.T) {
			app := rolloutApp()
			s := app.Spec.RolloutStrategy
			s.Type = apps.RolloutTypeBlueGreen
			s.Canary = nil
			s.BlueGreen = &apps.BlueGreenStrategy{ActiveService: "active", PromotionPolicy: apps.PromotionAutomatic}
			entry := map[string]interface{}{"ingress": map[string]interface{}{"name": "route"}}
			apiVersion := "networking.k8s.io/v1"
			resourceKind := "Ingress"
			if kind == "HTTPRoute" {
				entry = map[string]interface{}{"gateway": map[string]interface{}{"httpRouteName": "route"}}
				apiVersion = "gateway.networking.k8s.io/v1alpha2"
				resourceKind = "HTTPRoute"
			}
			if kind == "ConfigMap" {
				entry = map[string]interface{}{"customNetworkRefs": []interface{}{map[string]interface{}{"apiVersion": "v1", "kind": "ConfigMap", "name": "route"}}}
				apiVersion = "v1"
				resourceKind = "ConfigMap"
			}
			raw, err := json.Marshal([]interface{}{entry})
			require.NoError(t, err)
			s.ProviderConfig = &apps.RolloutProviderConfig{Kruise: &apps.KruiseProviderConfig{Patches: []apps.RolloutPatch{{Op: "add", Path: "/spec/strategy/blueGreen/trafficRoutings", Value: &ext.JSON{Raw: raw}}}}}
			svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "active", Namespace: app.Namespace, Annotations: map[string]string{contract.RoutingAuthorizationKey: contract.RoutingAuthorization(app)}}}
			route := &unstructured.Unstructured{}
			route.SetAPIVersion(apiVersion)
			route.SetKind(resourceKind)
			route.SetName("route")
			route.SetNamespace(app.Namespace)
			route.SetAnnotations(map[string]string{contract.RoutingAuthorizationKey: contract.RoutingAuthorization(app)})
			if kind == "Service" {
				svc.Labels = map[string]string{contract.OwnerLabel: "foreign-uid"}
				svc.Annotations[contract.ApplicationAnnotation] = "default/foreign"
			} else {
				route.SetLabels(map[string]string{contract.OwnerLabel: "foreign-uid"})
				route.SetAnnotations(map[string]string{contract.ApplicationAnnotation: "default/foreign"})
			}
			writes := 0
			c := fake.NewClientBuilder().WithScheme(setupTestScheme()).WithObjects(svc, route).WithInterceptorFuncs(interceptor.Funcs{Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error {
				writes++
				return nil
			}, Update: func(context.Context, client.WithWatch, client.Object, ...client.UpdateOption) error {
				writes++
				return nil
			}}).Build()
			a := &KruiseAdapter{Claims: testRoutingStore(t, app), DryRun: func(context.Context, client.Client, *unstructured.Unstructured) error { return nil }}
			target := contract.Target{Client: c, Cluster: "a", Replicas: 4}
			require.ErrorContains(t, a.Preflight(context.Background(), app, target), "not authorized")
			require.ErrorContains(t, a.Reconcile(context.Background(), app, target), "not authorized")
			require.Zero(t, writes)
		})
	}
}

func TestKruiseAuthorizedRoutingStampsDurableIdentity(t *testing.T) {
	app := rolloutApp()
	s := app.Spec.RolloutStrategy
	s.Type = apps.RolloutTypeBlueGreen
	s.Canary = nil
	s.BlueGreen = &apps.BlueGreenStrategy{ActiveService: "active", PromotionPolicy: apps.PromotionAutomatic}
	s.ProviderConfig = &apps.RolloutProviderConfig{Kruise: &apps.KruiseProviderConfig{Patches: []apps.RolloutPatch{{Op: "add", Path: "/spec/strategy/blueGreen/trafficRoutings", Value: &ext.JSON{Raw: []byte(`[{"ingress":{"name":"route"}}]`)}}}}}
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "active", Namespace: app.Namespace, UID: "service-uid", Annotations: map[string]string{contract.RoutingAuthorizationKey: contract.RoutingAuthorization(app)}}}
	ingress := &unstructured.Unstructured{}
	ingress.SetAPIVersion("networking.k8s.io/v1")
	ingress.SetKind("Ingress")
	ingress.SetName("route")
	ingress.SetUID("ingress-uid")
	ingress.SetNamespace(app.Namespace)
	ingress.SetAnnotations(map[string]string{contract.RoutingAuthorizationKey: contract.RoutingAuthorization(app)})
	c := fake.NewClientBuilder().WithScheme(setupTestScheme()).WithObjects(svc, ingress).Build()
	require.NoError(t, (testKruiseAdapter(t, app)).Reconcile(context.Background(), app, contract.Target{Client: c, Cluster: "a", Replicas: 4}))
	require.NoError(t, c.Get(context.Background(), client.ObjectKeyFromObject(svc), svc))
	require.True(t, contract.Owns(svc, app))
	require.NoError(t, c.Get(context.Background(), client.ObjectKeyFromObject(ingress), ingress))
	require.True(t, contract.Owns(ingress, app))
}

func TestKruisePartialRoutingStampRollsBackWithoutChangingBusinessIdentity(t *testing.T) {
	app, c, svc, _ := routingCleanupFixture(t)
	labels := svc.Labels
	annotations := svc.Annotations
	cli := interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
		if u, ok := obj.(*unstructured.Unstructured); ok && u.GetKind() == "Ingress" && u.GetLabels()[contract.OwnerLabel] == string(app.UID) {
			return errors.New("ingress stamp denied")
		}
		return c.Update(ctx, obj, opts...)
	}})
	require.ErrorContains(t, (testKruiseAdapter(t, app)).Reconcile(context.Background(), app, contract.Target{Client: cli, Cluster: "a", Replicas: 4}), "ingress stamp denied")
	require.NoError(t, c.Get(context.Background(), client.ObjectKeyFromObject(svc), svc))
	require.Equal(t, labels, svc.Labels)
	require.Equal(t, annotations, svc.Annotations)
}
func TestKruiseMissingRolloutCleanupPreservesMetadataAndAllowsNewUID(t *testing.T) {
	ctx := context.Background()
	app, c, svc, ingress := routingCleanupFixture(t)
	originalLabels := svc.Labels
	originalAnnotations := svc.Annotations
	originalSelector := maps.Clone(svc.Spec.Selector)
	adapter := testKruiseAdapter(t, app)
	require.NoError(t, adapter.Reconcile(ctx, app, contract.Target{Client: c, Cluster: "a", Replicas: 4}))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(svc), svc))
	svc.Spec.Selector["pod-template-hash"] = "provider-revision"
	require.NoError(t, c.Update(ctx, svc))
	u := NewRolloutBuilder().BuildEmptyRollout(app)
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(u), u))
	require.NoError(t, c.Delete(ctx, u))
	app.Spec.RolloutStrategy = nil
	require.NoError(t, adapter.Delete(ctx, app, contract.Target{Client: c, Cluster: "a"}))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(svc), svc))
	require.Equal(t, originalLabels, svc.Labels)
	require.Equal(t, originalAnnotations, svc.Annotations)
	require.Equal(t, originalSelector, svc.Spec.Selector)
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(ingress), ingress))
	require.False(t, contract.Owns(ingress, app))
	require.Empty(t, ingress.GetAnnotations()[routingClaimKey])
	require.Equal(t, "kept", ingress.GetAnnotations()["unrelated"])
	replacement, _, _, _ := routingCleanupFixture(t)
	replacement.UID = "new-application-uid"
	require.NoError(t, adapter.Claims.Client.Delete(ctx, app))
	replacement.ResourceVersion = ""
	require.NoError(t, adapter.Claims.Client.Create(ctx, replacement))
	svc.Annotations[contract.RoutingAuthorizationKey] = contract.RoutingAuthorization(replacement)
	require.NoError(t, c.Update(ctx, svc))
	annotations := ingress.GetAnnotations()
	annotations[contract.RoutingAuthorizationKey] = contract.RoutingAuthorization(replacement)
	ingress.SetAnnotations(annotations)
	require.NoError(t, c.Update(ctx, ingress))
	require.NoError(t, adapter.Reconcile(ctx, replacement, contract.Target{Client: c, Cluster: "a", Replicas: 4}))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(svc), svc))
	require.True(t, contract.Owns(svc, replacement))
	require.Equal(t, "original-app", svc.Labels["kumquat.io/application-id"])
}
func TestKruiseRolloutWriteFailureRollsBackRoutingClaims(t *testing.T) {
	app, c, svc, ingress := routingCleanupFixture(t)
	adapter := testKruiseAdapter(t, app)
	cli := interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
		if u, ok := obj.(*unstructured.Unstructured); ok && u.GetKind() == "Rollout" {
			return errors.New("rollout create denied")
		}
		return c.Create(ctx, obj, opts...)
	}})
	require.ErrorContains(t, adapter.Reconcile(context.Background(), app, contract.Target{Client: cli, Cluster: "a", Replicas: 4}), "rollout create denied")
	require.NoError(t, c.Get(context.Background(), client.ObjectKeyFromObject(svc), svc))
	require.False(t, contract.Owns(svc, app))
	require.NoError(t, c.Get(context.Background(), client.ObjectKeyFromObject(ingress), ingress))
	require.False(t, contract.Owns(ingress, app))
	app.Spec.RolloutStrategy = nil
	require.NoError(t, adapter.Delete(context.Background(), app, contract.Target{Client: c, Cluster: "a"}))
	present, err := adapter.Claims.Has(context.Background(), app, "a")
	require.NoError(t, err)
	require.False(t, present)
}
func TestKruiseRoutingCleanupConflictPreservesConcurrentMetadataAndReplacement(t *testing.T) {
	ctx := context.Background()
	app, c, svc, ingress := routingCleanupFixture(t)
	adapter := testKruiseAdapter(t, app)
	require.NoError(t, adapter.Reconcile(ctx, app, contract.Target{Client: c, Cluster: "a", Replicas: 4}))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(ingress), ingress))
	require.NoError(t, c.Delete(ctx, ingress))
	ingress.SetResourceVersion("")
	ingress.SetUID("replacement-uid")
	ingress.SetLabels(map[string]string{contract.OwnerLabel: "foreign-uid"})
	ingress.SetAnnotations(map[string]string{contract.ApplicationAnnotation: "default/foreign", "unrelated": "replacement"})
	require.NoError(t, c.Create(ctx, ingress))
	conflict := true
	cli := interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
		if u, ok := obj.(*unstructured.Unstructured); ok && u.GetKind() == "Service" && u.GetLabels()[contract.OwnerLabel] == "" && conflict {
			conflict = false
			live := &corev1.Service{}
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(svc), live))
			live.Annotations["concurrent"] = "kept"
			require.NoError(t, c.Update(ctx, live))
			return apierrors.NewConflict(schema.GroupResource{Resource: "services"}, u.GetName(), errors.New("concurrent edit"))
		}
		return c.Update(ctx, obj, opts...)
	}})
	require.NoError(t, adapter.Delete(ctx, app, contract.Target{Client: cli, Cluster: "a"}))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(svc), svc))
	require.False(t, contract.Owns(svc, app))
	require.Equal(t, "kept", svc.Annotations["concurrent"])
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(ingress), ingress))
	require.Equal(t, "foreign-uid", ingress.GetLabels()[contract.OwnerLabel])
	require.Equal(t, "replacement", ingress.GetAnnotations()["unrelated"])
}

func TestKruiseFailedRollbackRecoversWithoutRolloutFromDurableInventory(t *testing.T) {
	ctx := context.Background()
	app, c, svc, _ := routingCleanupFixture(t)
	adapter := testKruiseAdapter(t, app)
	cli := interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
		if u, ok := obj.(*unstructured.Unstructured); ok {
			if u.GetKind() == "Ingress" && contract.Owns(u, app) {
				return errors.New("ingress denied")
			}
			if u.GetKind() == "Service" && !contract.Owns(u, app) {
				return errors.New("rollback denied")
			}
		}
		return c.Update(ctx, obj, opts...)
	}})
	err := adapter.Reconcile(ctx, app, contract.Target{Client: cli, Cluster: "a", Replicas: 4})
	require.ErrorContains(t, err, "ingress denied")
	require.ErrorContains(t, err, "rollback denied")
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(svc), svc))
	require.True(t, contract.Owns(svc, app))
	present, err := adapter.Claims.Has(ctx, app, "a")
	require.NoError(t, err)
	require.True(t, present)
	app.Spec.RolloutStrategy = nil
	require.NoError(t, adapter.Delete(ctx, app, contract.Target{Client: c, Cluster: "a"}))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(svc), svc))
	require.False(t, contract.Owns(svc, app))
	require.Equal(t, "original-app", svc.Labels["kumquat.io/application-id"])
	require.Equal(t, "kept", svc.Annotations["unrelated"])
	present, err = adapter.Claims.Has(ctx, app, "a")
	require.NoError(t, err)
	require.False(t, present)
}
func TestKruiseAmbiguousCommittedStampFailureAlsoRollsBack(t *testing.T) {
	ctx := context.Background()
	app, c, svc, ingress := routingCleanupFixture(t)
	cli := interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
		if u, ok := obj.(*unstructured.Unstructured); ok && u.GetKind() == "Ingress" && contract.Owns(u, app) {
			require.NoError(t, c.Update(ctx, obj, opts...))
			return errors.New("response lost after committed stamp")
		}
		return c.Update(ctx, obj, opts...)
	}})
	require.ErrorContains(t, (testKruiseAdapter(t, app)).Reconcile(ctx, app, contract.Target{Client: cli, Cluster: "a", Replicas: 4}), "response lost")
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(svc), svc))
	require.False(t, contract.Owns(svc, app))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(ingress), ingress))
	require.False(t, contract.Owns(ingress, app))
	require.Empty(t, ingress.GetAnnotations()[routingClaimKey])
}

func TestKruiseRetiresChangedRoutesOnlyAfterObservedGeneration(t *testing.T) {
	ctx := context.Background()
	app, c, _, old := routingCleanupFixture(t)
	replacement := old.DeepCopy()
	replacement.SetName("route-b")
	replacement.SetUID("route-b-uid")
	replacement.SetResourceVersion("")
	require.NoError(t, c.Create(ctx, replacement))
	cli := interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
		if u, ok := obj.(*unstructured.Unstructured); ok && u.GetKind() == "Rollout" {
			u.SetGeneration(1)
		}
		return c.Create(ctx, obj, opts...)
	}, Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
		if u, ok := obj.(*unstructured.Unstructured); ok && u.GetKind() == "Rollout" {
			previous := NewRolloutBuilder().BuildEmptyRollout(app)
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(previous), previous))
			if !reflect.DeepEqual(previous.Object["spec"], u.Object["spec"]) {
				u.SetGeneration(previous.GetGeneration() + 1)
			}
		}
		return c.Update(ctx, obj, opts...)
	}})
	adapter := testKruiseAdapter(t, app)
	require.NoError(t, adapter.Reconcile(ctx, app, contract.Target{Client: cli, Cluster: "a", Replicas: 4}))
	app.Spec.RolloutStrategy.ProviderConfig.Kruise.Patches[0].Value.Raw = []byte(`[{"ingress":{"name":"route-b"}}]`)
	require.NoError(t, adapter.Reconcile(ctx, app, contract.Target{Client: cli, Cluster: "a", Replicas: 4}))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(old), old))
	require.True(t, contract.Owns(old, app))
	u := NewRolloutBuilder().BuildEmptyRollout(app)
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(u), u))
	u.Object["status"] = map[string]interface{}{"observedGeneration": u.GetGeneration()}
	require.NoError(t, c.Update(ctx, u))
	require.NoError(t, adapter.Reconcile(ctx, app, contract.Target{Client: cli, Cluster: "a", Replicas: 4}))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(old), old))
	require.False(t, contract.Owns(old, app))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(replacement), replacement))
	require.True(t, contract.Owns(replacement, app))
}

func TestForgedTargetConfigMapCannotAuthorizeCleanup(t *testing.T) {
	ctx := context.Background()
	app := rolloutApp()
	app.Spec.RolloutStrategy = nil
	victim := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: app.Name, Namespace: app.Namespace, UID: "victim-uid", Labels: map[string]string{contract.OwnerLabel: string(app.UID)}, Annotations: map[string]string{contract.ApplicationAnnotation: app.Namespace + "/" + app.Name, routingClaimKey: "copied-token"}}}
	record := routingRecord(app)
	record.Labels = map[string]string{contract.OwnerLabel: string(app.UID)}
	record.Annotations = map[string]string{contract.ApplicationAnnotation: app.Namespace + "/" + app.Name}
	record.Data = map[string]string{"routes": `[{"apiVersion":"apps/v1","kind":"Deployment","name":"demo","uid":"victim-uid"}]`}
	c := fake.NewClientBuilder().WithScheme(setupTestScheme()).WithObjects(victim, record).Build()
	require.NoError(t, (testKruiseAdapter(t, app)).Delete(ctx, app, contract.Target{Client: c, Cluster: "a"}))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(victim), victim))
	require.True(t, contract.Owns(victim, app))
	require.Equal(t, "copied-token", victim.Annotations[routingClaimKey])
}
func routingCleanupFixture(t *testing.T) (*apps.Application, client.Client, *corev1.Service, *unstructured.Unstructured) {
	t.Helper()
	app := rolloutApp()
	ensureTestApplicationIdentity(app)
	s := app.Spec.RolloutStrategy
	s.Type = apps.RolloutTypeBlueGreen
	s.Canary = nil
	s.BlueGreen = &apps.BlueGreenStrategy{ActiveService: "active", PromotionPolicy: apps.PromotionAutomatic}
	s.ProviderConfig = &apps.RolloutProviderConfig{Kruise: &apps.KruiseProviderConfig{Patches: []apps.RolloutPatch{{Op: "add", Path: "/spec/strategy/blueGreen/trafficRoutings", Value: &ext.JSON{Raw: []byte(`[{"ingress":{"name":"route"}}]`)}}}}}
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "active", Namespace: app.Namespace, UID: "service-uid", Labels: map[string]string{"kumquat.io/application-id": "original-app", "kumquat.io/workspace-id": "original-space", "app.kubernetes.io/managed-by": "original-manager", "unrelated": "kept"}, Annotations: map[string]string{contract.RoutingAuthorizationKey: contract.RoutingAuthorization(app), "unrelated": "kept"}},
		Spec:       corev1.ServiceSpec{Selector: map[string]string{"app": "original"}},
	}
	ingress := &unstructured.Unstructured{}
	ingress.SetAPIVersion("networking.k8s.io/v1")
	ingress.SetKind("Ingress")
	ingress.SetName("route")
	ingress.SetNamespace(app.Namespace)
	ingress.SetUID("ingress-uid")
	ingress.SetAnnotations(map[string]string{contract.RoutingAuthorizationKey: contract.RoutingAuthorization(app), "unrelated": "kept"})
	return app, fake.NewClientBuilder().WithScheme(setupTestScheme()).WithObjects(svc, ingress).Build(), svc, ingress
}
func testRoutingStore(t *testing.T, app *apps.Application) *RoutingClaimStore {
	t.Helper()
	hub := fake.NewClientBuilder().WithScheme(setupTestScheme()).WithObjects(app.DeepCopy()).WithStatusSubresource(&apps.Application{}).Build()
	return &RoutingClaimStore{Client: hub, Reader: hub}
}
func testKruiseAdapter(t *testing.T, app *apps.Application) *KruiseAdapter {
	return &KruiseAdapter{Claims: testRoutingStore(t, app)}
}
func routingRecord(app *apps.Application) *corev1.ConfigMap {
	sum := sha256.Sum256([]byte(contract.RoutingAuthorization(app)))
	return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("kumquat-routing-%x", sum[:12]), Namespace: app.Namespace}}
}
func setupTestScheme() *runtime.Scheme {
	s := runtime.NewScheme()
	_ = apps.AddToScheme(s)
	_ = storage.AddToScheme(s)
	_ = corev1.AddToScheme(s)
	_ = appsv1.AddToScheme(s)
	return s
}

func ensureTestApplicationIdentity(app *apps.Application) {
	if app.UID == "" {
		app.UID = types.UID("test-" + app.Name)
	}
	if app.Labels == nil {
		app.Labels = map[string]string{}
	}
	app.Labels[kumlabels.ApplicationIDKey] = "application_test"
	app.Labels[kumlabels.WorkspaceIDKey] = "workspace_test"
}
