//go:build e2e

package e2e

import (
	"context"
	"reflect"
	"testing"
	"time"

	kruiseaddon "github.com/fize/kumquat/engine/internal/addon/kruiserollout"
	rollout "github.com/fize/kumquat/engine/internal/manager/rollout"
	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestKruiseRolloutE2EResilience(t *testing.T) {
	env := SetupTestEnvironment(t)
	require.Contains(t, env.EdgeClients, "edge-2")
	clusterName := "rollout-resilience-edge"
	target := "rollout-resilience"
	env.CreateEdgeClusterOn(t, clusterName, map[string]string{"env": target, "e2e.kumquat.io/rollout-target": target}, "edge-2")
	defer env.DeleteCluster(clusterName)
	require.NoError(t, enableKruiseRolloutAddon(env.Context(), env.Client, clusterName))
	reconcileEdgeKruiseRolloutAddon(t, env, clusterName, "edge-2")
	require.NoError(t, waitKruiseRolloutAddonApplied(env.Context(), env.Client, clusterName))

	t.Run("ControllerRestartDuringManualPause", func(t *testing.T) {
		testKruiseControllerRestartDuringPause(t, env, clusterName, target, env.EdgeClients["edge-2"])
	})
	t.Run("DeletePausedBlueGreenCleansOwnedState", func(t *testing.T) {
		testDeletePausedKruiseBlueGreen(t, env, target, env.EdgeClients["edge-2"])
	})
}

func testKruiseControllerRestartDuringPause(t *testing.T, env *TestEnvironment, clusterName, target string, edge client.Client) {
	t.Helper()
	ctx := env.Context()
	appName := "test-kruise-controller-restart"
	app := newRolloutApplication(appName, target, 3)
	env.CreateApplication(t, app)
	defer deleteApplicationAndWait(t, env, appName, "default")
	env.WaitForApplicationScheduled(t, appName, "default", 60*time.Second)
	waitForDeploymentRevisionReady(t, ctx, edge, appName, "v1", 3)

	manual := true
	require.NoError(t, updateApplicationWithRetry(t, env, appName, func(current *appsv1alpha1.Application) error {
		setApplicationRevision(t, current, "v2")
		current.Spec.RolloutStrategy = &appsv1alpha1.RolloutStrategy{
			Provider: appsv1alpha1.RolloutProviderKruise,
			Type:     appsv1alpha1.RolloutTypeCanary,
			Canary: &appsv1alpha1.CanaryStrategy{Steps: []appsv1alpha1.CanaryStep{
				{Replicas: intstr.FromString("50%"), Pause: &appsv1alpha1.RolloutPause{Manual: &manual}},
				{Replicas: intstr.FromString("100%")},
			}},
		}
		return nil
	}))
	require.NoError(t, waitForKruiseRolloutPaused(ctx, edge, appName, "default"))
	assertActiveBatchRelease(t, ctx, edge, appName, "apps/v1", "Deployment")

	var before corev1.PodList
	require.NoError(t, edge.List(ctx, &before, client.InNamespace(kruiseaddon.DefaultNamespace), client.MatchingLabels{"control-plane": "kruise-rollout-controller-manager"}))
	require.NotEmpty(t, before.Items)
	oldUIDs := map[types.UID]bool{}
	zero := int64(0)
	for i := range before.Items {
		oldUIDs[before.Items[i].UID] = true
		require.NoError(t, edge.Delete(ctx, &before.Items[i], &client.DeleteOptions{GracePeriodSeconds: &zero}))
	}
	err := wait.PollUntilContextTimeout(ctx, time.Second, 3*time.Minute, true, func(ctx context.Context) (bool, error) {
		var pods corev1.PodList
		if err := edge.List(ctx, &pods, client.InNamespace(kruiseaddon.DefaultNamespace), client.MatchingLabels{"control-plane": "kruise-rollout-controller-manager"}); err != nil {
			return false, err
		}
		ready := 0
		for i := range pods.Items {
			if oldUIDs[pods.Items[i].UID] {
				return false, nil
			}
			for _, condition := range pods.Items[i].Status.Conditions {
				if condition.Type == corev1.PodReady && condition.Status == corev1.ConditionTrue {
					ready++
				}
			}
		}
		return ready >= len(before.Items), nil
	})
	require.NoError(t, err, "Kruise Rollout controller pods must be recreated and Ready")
	require.NoError(t, waitForKruiseRolloutPaused(ctx, edge, appName, "default"), "manual pause must survive the controller restart")

	approved := int32(1)
	require.NoError(t, updateApplicationWithRetry(t, env, appName, func(current *appsv1alpha1.Application) error {
		current.Spec.RolloutStrategy.Control = &appsv1alpha1.RolloutControl{ApprovedStep: &approved}
		return nil
	}))
	require.NoError(t, waitForKruiseRolloutHealthy(ctx, edge, appName, "default"))
	waitForDeploymentRevisionReady(t, ctx, edge, appName, "v2", 3)
	assertApplicationRolloutPhase(t, ctx, env.Client, appName, clusterName, appsv1alpha1.RolloutPhaseSucceeded)
}

func testDeletePausedKruiseBlueGreen(t *testing.T, env *TestEnvironment, target string, edge client.Client) {
	t.Helper()
	ctx := env.Context()
	appName := "test-delete-paused-kruise-bg"
	serviceName := appName + "-active"
	ingressName := appName + "-ingress"
	service := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: serviceName, Namespace: "default"}, Spec: corev1.ServiceSpec{
		Selector: map[string]string{"app": appName},
		Ports:    []corev1.ServicePort{{Name: "http", Port: 80, TargetPort: intstr.FromInt(80)}},
	}}
	pathType := networkingv1.PathTypePrefix
	ingress := &networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: ingressName, Namespace: "default"}, Spec: networkingv1.IngressSpec{Rules: []networkingv1.IngressRule{{
		IngressRuleValue: networkingv1.IngressRuleValue{HTTP: &networkingv1.HTTPIngressRuleValue{Paths: []networkingv1.HTTPIngressPath{{
			Path: "/", PathType: &pathType, Backend: networkingv1.IngressBackend{Service: &networkingv1.IngressServiceBackend{Name: serviceName, Port: networkingv1.ServiceBackendPort{Number: 80}}},
		}}}},
	}}}}
	require.NoError(t, edge.Create(ctx, service))
	require.NoError(t, edge.Create(ctx, ingress))
	defer edge.Delete(context.Background(), service)
	defer edge.Delete(context.Background(), ingress)

	app := newRolloutApplication(appName, target, 3)
	env.CreateApplication(t, app)
	var liveApp appsv1alpha1.Application
	require.NoError(t, env.Client.Get(ctx, types.NamespacedName{Name: appName, Namespace: "default"}, &liveApp))
	authorization := rollout.RoutingAuthorization(&liveApp)
	for _, object := range []client.Object{service, ingress} {
		require.NoError(t, edge.Get(ctx, client.ObjectKeyFromObject(object), object))
		object.SetAnnotations(map[string]string{rollout.RoutingAuthorizationKey: authorization})
		require.NoError(t, edge.Update(ctx, object))
	}
	originalService := service.DeepCopy()
	originalIngress := ingress.DeepCopy()
	env.WaitForApplicationScheduled(t, appName, "default", 60*time.Second)
	waitForDeploymentRevisionReady(t, ctx, edge, appName, "v1", 3)

	require.NoError(t, updateApplicationWithRetry(t, env, appName, func(current *appsv1alpha1.Application) error {
		setApplicationRevision(t, current, "v2")
		current.Spec.RolloutStrategy = &appsv1alpha1.RolloutStrategy{
			Provider:       appsv1alpha1.RolloutProviderKruise,
			ProviderConfig: blueGreenRoutingConfigForIngress(ingressName),
			Type:           appsv1alpha1.RolloutTypeBlueGreen,
			BlueGreen: &appsv1alpha1.BlueGreenStrategy{
				ActiveService: serviceName, PromotionPolicy: appsv1alpha1.PromotionManual,
			},
		}
		return nil
	}))
	require.NoError(t, waitForKruiseRolloutPaused(ctx, edge, appName, "default"))
	assertActiveBatchRelease(t, ctx, edge, appName, "apps/v1", "Deployment")
	assertServiceEndpointsRevision(t, ctx, edge, serviceName, "v1", 3)

	deleteApplicationAndWait(t, env, appName, "default")
	for _, ref := range []struct{ apiVersion, kind, name string }{
		{"apps/v1", "Deployment", appName},
		{"rollouts.kruise.io/v1beta1", "Rollout", appName},
		{"rollouts.kruise.io/v1beta1", "BatchRelease", appName},
	} {
		require.NoError(t, waitForUnstructuredAbsent(ctx, edge, ref.apiVersion, ref.kind, ref.name, "default"))
	}
	err := wait.PollUntilContextTimeout(ctx, time.Second, 3*time.Minute, true, func(ctx context.Context) (bool, error) {
		var gotService corev1.Service
		if err := edge.Get(ctx, types.NamespacedName{Name: serviceName, Namespace: "default"}, &gotService); err != nil {
			return false, err
		}
		var gotIngress networkingv1.Ingress
		if err := edge.Get(ctx, types.NamespacedName{Name: ingressName, Namespace: "default"}, &gotIngress); err != nil {
			return false, err
		}
		return reflect.DeepEqual(gotService.Labels, originalService.Labels) &&
			reflect.DeepEqual(gotService.Annotations, originalService.Annotations) &&
			reflect.DeepEqual(gotService.Spec.Selector, originalService.Spec.Selector) &&
			reflect.DeepEqual(gotIngress.Labels, originalIngress.Labels) &&
			reflect.DeepEqual(gotIngress.Annotations, originalIngress.Annotations) &&
			reflect.DeepEqual(gotIngress.Spec, originalIngress.Spec), nil
	})
	require.NoError(t, err, "owned Service and Ingress must be restored after deleting a paused rollout")

	var objects unstructured.UnstructuredList
	objects.SetAPIVersion("apps/v1")
	objects.SetKind("DeploymentList")
	require.NoError(t, edge.List(ctx, &objects, client.InNamespace("default")))
	for i := range objects.Items {
		require.NotEqual(t, string(liveApp.UID), objects.Items[i].GetLabels()[rollout.OwnerLabel], "paused rollout must not leave an owned Deployment")
	}
}

func waitForUnstructuredAbsent(ctx context.Context, c client.Client, apiVersion, kind, name, namespace string) error {
	return wait.PollUntilContextTimeout(ctx, time.Second, 3*time.Minute, true, func(ctx context.Context) (bool, error) {
		object := &unstructured.Unstructured{}
		object.SetAPIVersion(apiVersion)
		object.SetKind(kind)
		err := c.Get(ctx, types.NamespacedName{Name: name, Namespace: namespace}, object)
		return apierrors.IsNotFound(err), client.IgnoreNotFound(err)
	})
}
