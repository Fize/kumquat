package adapter

import (
	"context"
	"testing"

	contract "github.com/fize/kumquat/engine/internal/manager/rollout"
	apps "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	ext "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func rolloutApp() *apps.Application {
	n := int32(4)
	return &apps.Application{ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "default", UID: types.UID("application-uid")}, Spec: apps.ApplicationSpec{Replicas: &n, Workload: apps.WorkloadGVK{APIVersion: "apps/v1", Kind: "Deployment"}, RolloutStrategy: &apps.RolloutStrategy{Provider: apps.RolloutProviderKruise, Type: apps.RolloutTypeCanary, Canary: &apps.CanaryStrategy{Steps: []apps.CanaryStep{{Replicas: intstr.FromString("20%")}, {Replicas: intstr.FromString("100%")}}}}}}
}
func TestRolloutBuilderCommonPlan(t *testing.T) {
	app := rolloutApp()
	yes := true
	duration := int32(30)
	app.Spec.RolloutStrategy.Canary.Steps[0].Pause = &apps.RolloutPause{Manual: &yes}
	app.Spec.RolloutStrategy.Canary.Steps[1].Pause = &apps.RolloutPause{DurationSeconds: &duration}
	u, e := NewRolloutBuilder().BuildRollout(app, "edge")
	require.NoError(t, e)
	require.Equal(t, "rollouts.kruise.io/v1beta1", u.GetAPIVersion())
	require.Empty(t, u.GetOwnerReferences())
	ref, _, _ := unstructured.NestedString(u.Object, "spec", "workloadRef", "name")
	require.Equal(t, app.Name, ref)
	steps, _, _ := unstructured.NestedSlice(u.Object, "spec", "strategy", "canary", "steps")
	require.Equal(t, "20%", steps[0].(map[string]interface{})["replicas"])
	require.Equal(t, map[string]interface{}{}, steps[0].(map[string]interface{})["pause"])
	require.Equal(t, int64(30), steps[1].(map[string]interface{})["pause"].(map[string]interface{})["duration"])
	approved := int32(1)
	app.Spec.RolloutStrategy.Control = &apps.RolloutControl{ApprovedStep: &approved}
	u, e = NewRolloutBuilder().BuildRollout(app, "edge")
	require.NoError(t, e)
	steps, _, _ = unstructured.NestedSlice(u.Object, "spec", "strategy", "canary", "steps")
	require.Equal(t, int64(0), steps[0].(map[string]interface{})["pause"].(map[string]interface{})["duration"])
}

func TestRolloutBuilderCanaryPauseMapping(t *testing.T) {
	manual := true
	duration := int32(30)
	workloads := []apps.WorkloadGVK{
		{APIVersion: "apps/v1", Kind: "Deployment"},
		{APIVersion: "apps.kruise.io/v1alpha1", Kind: "CloneSet"},
		{APIVersion: "apps/v1", Kind: "StatefulSet"},
	}
	for _, workload := range workloads {
		t.Run(workload.Kind, func(t *testing.T) {
			app := rolloutApp()
			app.Spec.Workload = workload
			app.Spec.RolloutStrategy.Canary.Steps = []apps.CanaryStep{
				{Replicas: intstr.FromString("20%")},
				{Replicas: intstr.FromString("50%"), Pause: &apps.RolloutPause{Manual: &manual}},
				{Replicas: intstr.FromString("100%"), Pause: &apps.RolloutPause{DurationSeconds: &duration}},
			}

			u, err := NewRolloutBuilder().BuildRollout(app, "edge")
			require.NoError(t, err)
			steps, _, _ := unstructured.NestedSlice(u.Object, "spec", "strategy", "canary", "steps")
			require.Equal(t, []interface{}{
				map[string]interface{}{"replicas": "20%", "pause": map[string]interface{}{"duration": int64(0)}},
				map[string]interface{}{"replicas": "50%", "pause": map[string]interface{}{}},
				map[string]interface{}{"replicas": "100%", "pause": map[string]interface{}{"duration": int64(30)}},
			}, steps)

			approved := int32(2)
			app.Spec.RolloutStrategy.Control = &apps.RolloutControl{ApprovedStep: &approved}
			u, err = NewRolloutBuilder().BuildRollout(app, "edge")
			require.NoError(t, err)
			steps, _, _ = unstructured.NestedSlice(u.Object, "spec", "strategy", "canary", "steps")
			require.Equal(t, map[string]interface{}{"duration": int64(0)}, steps[0].(map[string]interface{})["pause"])
			require.Equal(t, map[string]interface{}{"duration": int64(0)}, steps[1].(map[string]interface{})["pause"])
			require.Equal(t, map[string]interface{}{"duration": int64(30)}, steps[2].(map[string]interface{})["pause"])
		})
	}
}

func TestRolloutBuilderBlueGreenAndRestrictedPatch(t *testing.T) {
	for _, workload := range []apps.WorkloadGVK{
		{APIVersion: "apps/v1", Kind: "Deployment"},
		{APIVersion: "apps.kruise.io/v1alpha1", Kind: "CloneSet"},
	} {
		t.Run(workload.Kind, func(t *testing.T) {
			app := rolloutApp()
			app.Spec.Workload = workload
			s := app.Spec.RolloutStrategy
			s.Type = apps.RolloutTypeBlueGreen
			s.Canary = nil
			s.BlueGreen = &apps.BlueGreenStrategy{ActiveService: "active", PromotionPolicy: apps.PromotionManual}
			s.ProviderConfig = &apps.RolloutProviderConfig{Kruise: &apps.KruiseProviderConfig{Patches: []apps.RolloutPatch{{Op: "add", Path: "/spec/strategy/blueGreen/trafficRoutings", Value: &ext.JSON{Raw: []byte(`[{"service":"override","ingress":{"name":"ing"}}]`)}}}}}

			u, e := NewRolloutBuilder().BuildRollout(app, "edge")
			require.NoError(t, e)
			steps, _, _ := unstructured.NestedSlice(u.Object, "spec", "strategy", "blueGreen", "steps")
			require.Len(t, steps, 2)
			require.Equal(t, map[string]interface{}{
				"replicas": "100%",
				"traffic":  "0%",
				"pause":    map[string]interface{}{},
			}, steps[0])
			require.Equal(t, map[string]interface{}{
				"replicas": "100%",
				"traffic":  "100%",
				"pause":    map[string]interface{}{"duration": int64(0)},
			}, steps[1])
			routing, _, _ := unstructured.NestedSlice(u.Object, "spec", "strategy", "blueGreen", "trafficRoutings")
			require.Len(t, routing, 1)
			require.Equal(t, "active", routing[0].(map[string]interface{})["service"])

			approved := int32(1)
			s.Control = &apps.RolloutControl{ApprovedStep: &approved}
			u, e = NewRolloutBuilder().BuildRollout(app, "edge")
			require.NoError(t, e)
			steps, _, _ = unstructured.NestedSlice(u.Object, "spec", "strategy", "blueGreen", "steps")
			require.Equal(t, int64(0), steps[0].(map[string]interface{})["pause"].(map[string]interface{})["duration"])
			require.Equal(t, "0%", steps[0].(map[string]interface{})["traffic"])
			require.Equal(t, "100%", steps[1].(map[string]interface{})["traffic"])

			s.Control = nil
			s.BlueGreen.PromotionPolicy = apps.PromotionAutomatic
			u, e = NewRolloutBuilder().BuildRollout(app, "edge")
			require.NoError(t, e)
			steps, _, _ = unstructured.NestedSlice(u.Object, "spec", "strategy", "blueGreen", "steps")
			require.Equal(t, []interface{}{map[string]interface{}{
				"replicas": "100%",
				"traffic":  "100%",
				"pause":    map[string]interface{}{"duration": int64(0)},
			}}, steps)

			s.BlueGreen.PromotionPolicy = apps.PromotionManual
			for _, path := range []string{"/metadata/name", "/spec/workloadRef/name", "/spec/strategy/canary/trafficRoutings", "/spec/strategy/blueGreen/steps/0", "/spec/strategy/blueGreen/paused"} {
				s.ProviderConfig.Kruise.Patches[0].Path = path
				_, e = NewRolloutBuilder().BuildRollout(app, "edge")
				require.Error(t, e, path)
			}
		})
	}
}

func TestKruiseBlueGreenRequiresRoutingBeforePreflight(t *testing.T) {
	app := rolloutApp()
	app.Spec.RolloutStrategy.Canary = nil
	app.Spec.RolloutStrategy.Type = apps.RolloutTypeBlueGreen
	app.Spec.RolloutStrategy.BlueGreen = &apps.BlueGreenStrategy{ActiveService: "active", PromotionPolicy: apps.PromotionAutomatic}
	_, err := NewRolloutBuilder().BuildRollout(app, "edge")
	require.ErrorContains(t, err, "trafficRoutings")
	preflightCalled := false
	adapter := &KruiseAdapter{DryRun: func(_ context.Context, _ client.Client, u *unstructured.Unstructured) error {
		preflightCalled = true
		rs, _, _ := unstructured.NestedSlice(u.Object, "spec", "strategy", "blueGreen", "trafficRoutings")
		require.Equal(t, "active", rs[0].(map[string]interface{})["service"])
		return nil
	}}
	target := contract.Target{Client: fake.NewClientBuilder().WithScheme(setupTestScheme()).Build(), Cluster: "edge"}
	require.ErrorContains(t, adapter.Preflight(context.Background(), app, target), "trafficRoutings")
	require.False(t, preflightCalled, "unsupported BlueGreen must fail before dry-run or writes")
	app.Spec.RolloutStrategy.ProviderConfig = &apps.RolloutProviderConfig{Kruise: &apps.KruiseProviderConfig{Patches: []apps.RolloutPatch{{Op: "add", Path: "/spec/strategy/blueGreen/trafficRoutings", Value: &ext.JSON{Raw: []byte(`[{"ingress":{"name":"ing"}}]`)}}}}}
	u, err := NewRolloutBuilder().BuildRollout(app, "edge")
	require.NoError(t, err)
	rs, _, _ := unstructured.NestedSlice(u.Object, "spec", "strategy", "blueGreen", "trafficRoutings")
	require.Equal(t, "active", rs[0].(map[string]interface{})["service"])
	require.NoError(t, target.Client.Create(context.Background(), &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "active", Namespace: app.Namespace, Annotations: map[string]string{contract.RoutingAuthorizationKey: contract.RoutingAuthorization(app)}}}))
	ingress := &unstructured.Unstructured{}
	ingress.SetAPIVersion("networking.k8s.io/v1")
	ingress.SetKind("Ingress")
	ingress.SetName("ing")
	ingress.SetNamespace(app.Namespace)
	ingress.SetAnnotations(map[string]string{contract.RoutingAuthorizationKey: contract.RoutingAuthorization(app)})
	require.NoError(t, target.Client.Create(context.Background(), ingress))
	require.NoError(t, adapter.Preflight(context.Background(), app, target))
	require.True(t, preflightCalled)
	app.Spec.RolloutStrategy.ProviderConfig.Kruise.Patches[0].Value.Raw = []byte(`[{"service":"active"}]`)
	_, err = NewRolloutBuilder().BuildRollout(app, "edge")
	require.ErrorContains(t, err, "routing target")
}
