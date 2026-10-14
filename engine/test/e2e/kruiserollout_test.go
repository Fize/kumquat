//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/fize/kumquat/engine/internal/addon"
	kruiseaddon "github.com/fize/kumquat/engine/internal/addon/kruiserollout"
	kruise "github.com/fize/kumquat/engine/internal/addon/kruiserollout/adapter"
	agentaddon "github.com/fize/kumquat/engine/internal/agent/addon"
	rollout "github.com/fize/kumquat/engine/internal/manager/rollout"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	extv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/util/retry"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
)

// TestKruiseRolloutE2E tests kruise-rollout addon and cross-cluster deployment strategies
func TestKruiseRolloutE2E(t *testing.T) {
	env := SetupTestEnvironment(t)
	require.Contains(t, env.EdgeConfigs, "edge-1")
	require.Contains(t, env.EdgeConfigs, "edge-2")

	t.Run("BuiltinCanaryManualPromotion", func(t *testing.T) {
		testBuiltinCanaryManualPromotion(t, env)
	})
	t.Run("BuiltinBlueGreenManual", func(t *testing.T) {
		testBuiltinBlueGreen(t, env, appsv1alpha1.PromotionManual)
	})
	t.Run("BuiltinBlueGreenAutomatic", func(t *testing.T) {
		testBuiltinBlueGreen(t, env, appsv1alpha1.PromotionAutomatic)
	})
	t.Run("BuiltinGlobalPaused", func(t *testing.T) {
		testBuiltinGlobalPaused(t, env)
	})

	edgeA := "rollout-edge-a"
	edgeB := "rollout-edge-b"
	edgeLabelsA := map[string]string{"env": "rollout-edge", "e2e.kumquat.io/rollout-target": "edge-1"}
	edgeLabelsB := map[string]string{"env": "rollout-edge", "e2e.kumquat.io/rollout-target": "edge-2"}
	env.CreateEdgeClusterOn(t, edgeA, edgeLabelsA, "edge-1")
	env.CreateEdgeClusterOn(t, edgeB, edgeLabelsB, "edge-2")
	defer env.DeleteCluster(edgeA)
	defer env.DeleteCluster(edgeB)
	require.NoError(t, enableKruiseRolloutAddon(env.Context(), env.Client, edgeA))
	require.NoError(t, enableKruiseRolloutAddon(env.Context(), env.Client, edgeB))
	reconcileEdgeKruiseRolloutAddon(t, env, edgeA, "edge-1")
	reconcileEdgeKruiseRolloutAddon(t, env, edgeB, "edge-2")
	require.NoError(t, waitKruiseRolloutAddonApplied(env.Context(), env.Client, edgeA))
	require.NoError(t, waitKruiseRolloutAddonApplied(env.Context(), env.Client, edgeB))

	t.Run("KruiseRolloutAddonInstall", func(t *testing.T) {
		testKruiseRolloutAddonInstall(t, env, edgeA, edgeB)
	})

	t.Run("KruiseCanaryRollout", func(t *testing.T) {
		testKruiseCanaryRollout(t, env, edgeA, env.EdgeClients["edge-1"])
	})

	t.Run("KruiseBlueGreenRollout", func(t *testing.T) {
		testKruiseBlueGreenRollout(t, env, edgeA, env.EdgeClients["edge-1"])
	})
	t.Run("KruiseCanaryTimedPause", func(t *testing.T) {
		testKruiseCanaryTimedPause(t, env, env.EdgeClients["edge-1"])
	})
	t.Run("KruiseGlobalPaused", func(t *testing.T) {
		testKruiseGlobalPaused(t, env, env.EdgeClients["edge-1"])
	})
	t.Run("KruiseBlueGreenManual", func(t *testing.T) {
		testKruiseBlueGreenManual(t, env, env.EdgeClients["edge-1"])
	})
	t.Run("KruiseCloneSetCanary", func(t *testing.T) {
		testKruiseCanaryWorkload(t, env, env.EdgeClients["edge-1"], "test-cloneset-canary", "apps.kruise.io/v1alpha1", "CloneSet", false)
	})
	t.Run("KruiseCloneSetBlueGreen", func(t *testing.T) {
		testKruiseCloneSetBlueGreen(t, env, env.EdgeClients["edge-1"])
	})
	t.Run("KruiseNativeStatefulSetCanary", func(t *testing.T) {
		testKruiseCanaryWorkload(t, env, env.EdgeClients["edge-1"], "test-native-stateful-canary", "apps/v1", "StatefulSet", true)
	})
	t.Run("KruiseAdvancedStatefulSetCanary", func(t *testing.T) {
		testKruiseCanaryWorkload(t, env, env.EdgeClients["edge-1"], "test-kruise-stateful-canary", "apps.kruise.io/v1beta1", "StatefulSet", true)
	})

	t.Run("SequentialTwoEdgeRollout", func(t *testing.T) {
		testSequentialTwoEdgeRollout(t, env, edgeA, edgeB)
	})
	t.Run("SequentialStopsOnForeignRollout", func(t *testing.T) {
		testSequentialStopsOnForeignRollout(t, env, edgeA, edgeB)
	})

	t.Run("ParallelTwoEdgeRollout", func(t *testing.T) {
		testParallelTwoEdgeRollout(t, env, edgeA, edgeB)
	})
}

// testKruiseRolloutAddonInstall tests that kruise-rollout addon can be installed on clusters
func testKruiseRolloutAddonInstall(t *testing.T, env *TestEnvironment, clusterA, clusterB string) {
	ctx := env.Context()
	c := env.Client

	// Re-fetch clusters to get updated status
	var mcA, mcB clusterv1alpha1.ManagedCluster
	err := c.Get(ctx, types.NamespacedName{Name: clusterA}, &mcA)
	require.NoError(t, err)
	err = c.Get(ctx, types.NamespacedName{Name: clusterB}, &mcB)
	require.NoError(t, err)
	require.Equal(t, clusterv1alpha1.ClusterConnectionModeEdge, mcA.Spec.ConnectionMode)
	require.Equal(t, clusterv1alpha1.ClusterConnectionModeEdge, mcB.Spec.ConnectionMode)
	require.NotEqual(t, mcA.Spec.APIServer, mcB.Spec.APIServer, "the two rollout targets must be independent physical Edge API servers")

	// Verify clusters are ready (or at least exist)
	t.Logf("Cluster A state: %s, Cluster B state: %s", mcA.Status.State, mcB.Status.State)

	require.NoError(t, waitKruiseRolloutAddonApplied(ctx, c, clusterA))
	require.NoError(t, waitKruiseRolloutAddonApplied(ctx, c, clusterB))
	for edgeName, edgeClient := range env.EdgeClients {
		crd := &unstructured.Unstructured{}
		crd.SetAPIVersion("apiextensions.k8s.io/v1")
		crd.SetKind("CustomResourceDefinition")
		require.NoError(t, edgeClient.Get(ctx, types.NamespacedName{Name: "rollouts.rollouts.kruise.io"}, crd), "%s must receive the Kruise Rollout CRD from the addon chart", edgeName)
		var deployments appsv1.DeploymentList
		require.NoError(t, edgeClient.List(ctx, &deployments, client.InNamespace(kruiseaddon.DefaultNamespace)))
		require.NotEmpty(t, deployments.Items, "%s must run a real Kruise Rollout controller", edgeName)
		ready := false
		for _, deployment := range deployments.Items {
			ready = ready || deployment.Status.ReadyReplicas > 0
		}
		require.True(t, ready, "%s must have a ready Kruise Rollout controller", edgeName)
	}

	t.Log("kruise-rollout addon successfully installed on both clusters")
}

func testBuiltinCanaryManualPromotion(t *testing.T, env *TestEnvironment) {
	ctx := env.Context()
	c := env.Client
	clusterName := "builtin-rollout-cluster"
	env.CreateHubCluster(t, clusterName, map[string]string{"env": "builtin-rollout", "e2e.kumquat.io/rollout-target": "builtin-rollout"})
	defer env.DeleteCluster(clusterName)

	appName := "test-builtin-rollout"
	manual := true
	app := &appsv1alpha1.Application{
		ObjectMeta: metav1.ObjectMeta{Name: appName, Namespace: "default"},
		Spec: appsv1alpha1.ApplicationSpec{
			ClusterAffinity: rolloutClusterAffinity("builtin-rollout"),
			Workload:        appsv1alpha1.WorkloadGVK{APIVersion: "apps/v1", Kind: "Deployment"},
			Template: mustEncodeTemplate(&corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": appName}},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "nginx", Image: "nginx:1.25", Env: []corev1.EnvVar{{Name: "ROLLOUT_REVISION", Value: "v1"}}}}},
			}),
			Replicas: int32Ptr(3),
		},
	}
	env.CreateApplication(t, app)
	defer deleteApplicationAndWait(t, env, appName, "default")
	env.WaitForApplicationScheduled(t, appName, "default", 60*time.Second)

	// Let the first revision become stable before changing its Pod template.
	err := wait.PollUntilContextTimeout(ctx, time.Second, 3*time.Minute, true, func(ctx context.Context) (bool, error) {
		var deployment appsv1.Deployment
		if err := c.Get(ctx, types.NamespacedName{Name: appName, Namespace: "default"}, &deployment); err != nil {
			return false, nil
		}
		return deployment.Status.ReadyReplicas == 3 && deployment.Status.UpdatedReplicas == 3, nil
	})
	require.NoError(t, err, "initial built-in Deployment should become ready")

	require.NoError(t, updateApplicationWithRetry(t, env, appName, func(current *appsv1alpha1.Application) error {
		var template corev1.PodTemplateSpec
		if err := json.Unmarshal(current.Spec.Template.Raw, &template); err != nil {
			return err
		}
		template.Spec.Containers[0].Env[0].Value = "v2"
		current.Spec.Template = mustEncodeTemplate(&template)
		current.Spec.RolloutStrategy = &appsv1alpha1.RolloutStrategy{
			Provider: appsv1alpha1.RolloutProviderKumquat,
			Type:     appsv1alpha1.RolloutTypeCanary,
			Canary: &appsv1alpha1.CanaryStrategy{Steps: []appsv1alpha1.CanaryStep{
				{Replicas: intstr.FromString("50%"), Pause: &appsv1alpha1.RolloutPause{Manual: &manual}},
				{Replicas: intstr.FromString("100%")},
			}},
		}
		return nil
	}))

	// 50% of three replicas rounds up to two candidate replicas. The stable
	// revision remains at one replica while the rollout waits for approval.
	err = wait.PollUntilContextTimeout(ctx, time.Second, 4*time.Minute, true, func(ctx context.Context) (bool, error) {
		var observed appsv1alpha1.Application
		if err := c.Get(ctx, types.NamespacedName{Name: appName, Namespace: "default"}, &observed); err != nil {
			return false, err
		}
		for _, status := range observed.Status.ClustersStatus {
			if status.ClusterName == clusterName && status.Rollout != nil && status.Rollout.Phase == appsv1alpha1.RolloutPhasePaused && status.Rollout.CandidateReplicas == 2 {
				var stable appsv1.Deployment
				if err := c.Get(ctx, types.NamespacedName{Name: appName, Namespace: "default"}, &stable); err != nil {
					return false, err
				}
				return stable.Spec.Replicas != nil && *stable.Spec.Replicas == 1, nil
			}
		}
		return false, nil
	})
	require.NoError(t, err, "built-in rollout should pause with two ready canary replicas")

	approvedStep := int32(1)
	require.NoError(t, updateApplicationWithRetry(t, env, appName, func(current *appsv1alpha1.Application) error {
		current.Spec.RolloutStrategy.Control = &appsv1alpha1.RolloutControl{ApprovedStep: &approvedStep}
		return nil
	}))
	err = wait.PollUntilContextTimeout(ctx, time.Second, 4*time.Minute, true, func(ctx context.Context) (bool, error) {
		var observed appsv1alpha1.Application
		if err := c.Get(ctx, types.NamespacedName{Name: appName, Namespace: "default"}, &observed); err != nil {
			return false, err
		}
		for _, status := range observed.Status.ClustersStatus {
			if status.ClusterName == clusterName && status.Rollout != nil && status.Rollout.Phase == appsv1alpha1.RolloutPhaseSucceeded {
				var stable appsv1.Deployment
				if err := c.Get(ctx, types.NamespacedName{Name: appName, Namespace: "default"}, &stable); err != nil {
					return false, err
				}
				return stable.Status.ReadyReplicas == 3 && stable.Status.UpdatedReplicas == 3, nil
			}
		}
		return false, nil
	})
	require.NoError(t, err, "built-in rollout should promote and complete after approval")
	var finalApp appsv1alpha1.Application
	require.NoError(t, c.Get(ctx, types.NamespacedName{Name: appName, Namespace: "default"}, &finalApp))
	var ownedDeployments appsv1.DeploymentList
	require.NoError(t, c.List(ctx, &ownedDeployments, client.InNamespace("default"), client.MatchingLabels{rollout.OwnerLabel: string(finalApp.UID)}))
	require.Len(t, ownedDeployments.Items, 1, "completed built-in rollout should clean up its candidate")
	require.Equal(t, appName, ownedDeployments.Items[0].Name)
}

func testBuiltinBlueGreen(t *testing.T, env *TestEnvironment, promotion appsv1alpha1.PromotionPolicy) {
	ctx := env.Context()
	c := env.Client
	suffix := "automatic"
	if promotion == appsv1alpha1.PromotionManual {
		suffix = "manual"
	}
	clusterName := "builtin-bg-" + suffix
	appName := "test-builtin-bg-" + suffix
	activeName := appName + "-active"
	previewName := appName + "-preview"
	env.CreateHubCluster(t, clusterName, map[string]string{"e2e.kumquat.io/rollout-target": clusterName})
	defer env.DeleteCluster(clusterName)
	for _, name := range []string{activeName, previewName} {
		require.NoError(t, c.Create(ctx, &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"}, Spec: corev1.ServiceSpec{Selector: map[string]string{"app": appName}, Ports: []corev1.ServicePort{{Port: 80, TargetPort: intstr.FromInt(80)}}}}))
		defer c.Delete(ctx, &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"}})
	}
	app := newRolloutApplication(appName, clusterName, 3)
	env.CreateApplication(t, app)
	defer deleteApplicationAndWait(t, env, appName, "default")
	for _, name := range []string{activeName, previewName} {
		var service corev1.Service
		require.NoError(t, c.Get(ctx, types.NamespacedName{Name: name, Namespace: "default"}, &service))
		service.Annotations = map[string]string{rollout.RoutingAuthorizationKey: rollout.RoutingAuthorization(app)}
		require.NoError(t, c.Update(ctx, &service))
	}
	waitForDeploymentRevisionReady(t, ctx, c, appName, "v1", 3)
	delay := int32(4)
	require.NoError(t, updateApplicationWithRetry(t, env, appName, func(current *appsv1alpha1.Application) error {
		setApplicationRevision(t, current, "v2")
		current.Spec.RolloutStrategy = &appsv1alpha1.RolloutStrategy{Provider: appsv1alpha1.RolloutProviderKumquat, Type: appsv1alpha1.RolloutTypeBlueGreen, BlueGreen: &appsv1alpha1.BlueGreenStrategy{ActiveService: activeName, PreviewService: previewName, PromotionPolicy: promotion, ScaleDownDelaySeconds: &delay}}
		return nil
	}))
	if promotion == appsv1alpha1.PromotionAutomatic {
		assertServiceEndpointsRevision(t, ctx, c, activeName, "v2", 3)
		waitForDeploymentRevisionReady(t, ctx, c, appName, "v2", 3)
		err := wait.PollUntilContextTimeout(ctx, 500*time.Millisecond, 2*time.Minute, true, func(ctx context.Context) (bool, error) {
			candidate, err := findBuiltinCandidate(ctx, c, app)
			return candidate == nil, err
		})
		require.NoError(t, err, "automatic BlueGreen must clean its candidate without approval")
		return
	}

	var candidateRevision, stableRevision string
	err := wait.PollUntilContextTimeout(ctx, 500*time.Millisecond, 4*time.Minute, true, func(ctx context.Context) (bool, error) {
		phase, ok, err := applicationRolloutPhase(ctx, c, appName, clusterName)
		if err != nil || !ok {
			return false, err
		}
		if promotion == appsv1alpha1.PromotionManual && phase != appsv1alpha1.RolloutPhasePaused {
			return false, nil
		}
		candidate, err := findBuiltinCandidate(ctx, c, app)
		if err != nil || candidate == nil || candidate.Status.ReadyReplicas != 3 {
			return false, err
		}
		var active, preview corev1.Service
		if err := c.Get(ctx, types.NamespacedName{Name: activeName, Namespace: "default"}, &active); err != nil {
			return false, err
		}
		if err := c.Get(ctx, types.NamespacedName{Name: previewName, Namespace: "default"}, &preview); err != nil {
			return false, err
		}
		candidateRevision = candidate.Spec.Template.Labels["rollouts.kumquat.io/revision"]
		stableRevision = active.Spec.Selector["rollouts.kumquat.io/revision"]
		return candidateRevision != "" && stableRevision != "" && candidateRevision != stableRevision && preview.Spec.Selector["rollouts.kumquat.io/revision"] == candidateRevision, nil
	})
	require.NoError(t, err, "candidate must be ready and preview must route to v2 before promotion")
	if promotion == appsv1alpha1.PromotionManual {
		assertServiceEndpointsRevision(t, ctx, c, activeName, "v1", 3)
		approved := int32(1)
		require.NoError(t, updateApplicationWithRetry(t, env, appName, func(current *appsv1alpha1.Application) error {
			current.Spec.RolloutStrategy.Control = &appsv1alpha1.RolloutControl{ApprovedStep: &approved}
			return nil
		}))
	}
	err = wait.PollUntilContextTimeout(ctx, 250*time.Millisecond, 2*time.Minute, true, func(ctx context.Context) (bool, error) {
		var active corev1.Service
		if err := c.Get(ctx, types.NamespacedName{Name: activeName, Namespace: "default"}, &active); err != nil {
			return false, err
		}
		return active.Spec.Selector["rollouts.kumquat.io/revision"] == candidateRevision, nil
	})
	require.NoError(t, err, "active Service must switch to the candidate")
	assertServiceEndpointsRevision(t, ctx, c, activeName, "v2", 3)
	// The configured delay must keep the old canonical Deployment unchanged briefly after traffic switches.
	time.Sleep(time.Second)
	var stable appsv1.Deployment
	require.NoError(t, c.Get(ctx, types.NamespacedName{Name: appName, Namespace: "default"}, &stable))
	require.Equal(t, "v1", containerEnvValue(stable.Spec.Template.Spec.Containers[0].Env, "ROLLOUT_REVISION"))
	require.NotNil(t, mustFindBuiltinCandidate(t, ctx, c, app))
	err = wait.PollUntilContextTimeout(ctx, 500*time.Millisecond, 4*time.Minute, true, func(ctx context.Context) (bool, error) {
		phase, ok, err := applicationRolloutPhase(ctx, c, appName, clusterName)
		if err != nil || !ok || phase != appsv1alpha1.RolloutPhaseSucceeded {
			return false, err
		}
		candidate, err := findBuiltinCandidate(ctx, c, app)
		if err != nil || candidate != nil {
			return false, err
		}
		var deployment appsv1.Deployment
		if err := c.Get(ctx, types.NamespacedName{Name: appName, Namespace: "default"}, &deployment); err != nil {
			return false, err
		}
		return deployment.Status.ReadyReplicas == 3 && containerEnvValue(deployment.Spec.Template.Spec.Containers[0].Env, "ROLLOUT_REVISION") == "v2", nil
	})
	require.NoError(t, err, "built-in BlueGreen must promote and clean its candidate")
}

func testBuiltinGlobalPaused(t *testing.T, env *TestEnvironment) {
	ctx := env.Context()
	c := env.Client
	clusterName := "builtin-global-paused"
	appName := "test-builtin-global-paused"
	env.CreateHubCluster(t, clusterName, map[string]string{"e2e.kumquat.io/rollout-target": clusterName})
	defer env.DeleteCluster(clusterName)
	app := newRolloutApplication(appName, clusterName, 3)
	env.CreateApplication(t, app)
	defer deleteApplicationAndWait(t, env, appName, "default")
	waitForDeploymentRevisionReady(t, ctx, c, appName, "v1", 3)
	require.NoError(t, updateApplicationWithRetry(t, env, appName, func(current *appsv1alpha1.Application) error {
		setApplicationRevision(t, current, "v2")
		current.Spec.RolloutStrategy = &appsv1alpha1.RolloutStrategy{Provider: appsv1alpha1.RolloutProviderKumquat, Type: appsv1alpha1.RolloutTypeCanary, Canary: &appsv1alpha1.CanaryStrategy{Steps: []appsv1alpha1.CanaryStep{{Replicas: intstr.FromString("50%")}, {Replicas: intstr.FromString("100%")}}}, Control: &appsv1alpha1.RolloutControl{Paused: true}}
		return nil
	}))
	assertApplicationRolloutPhase(t, ctx, c, appName, clusterName, appsv1alpha1.RolloutPhasePaused)
	time.Sleep(3 * time.Second)
	assertDeploymentRevision(t, ctx, c, appName, "default", "v1")
	candidate, err := findBuiltinCandidate(ctx, c, app)
	require.NoError(t, err)
	require.Nil(t, candidate, "global pause must stop candidate creation and step progress")
	require.NoError(t, updateApplicationWithRetry(t, env, appName, func(current *appsv1alpha1.Application) error {
		current.Spec.RolloutStrategy.Control.Paused = false
		return nil
	}))
	assertApplicationRolloutPhase(t, ctx, c, appName, clusterName, appsv1alpha1.RolloutPhaseSucceeded)
	waitForDeploymentRevisionReady(t, ctx, c, appName, "v2", 3)
}

// testKruiseCanaryRollout exercises a real revision update on the local Kruise controller.
func testKruiseCanaryRollout(t *testing.T, env *TestEnvironment, clusterA string, c client.Client) {
	ctx := env.Context()

	// Create application with canary rollout strategy
	appName := "test-canary-app"
	app := &appsv1alpha1.Application{
		ObjectMeta: metav1.ObjectMeta{
			Name:      appName,
			Namespace: "default",
		},
		Spec: appsv1alpha1.ApplicationSpec{
			ClusterAffinity: rolloutClusterAffinity("edge-1"),
			Workload: appsv1alpha1.WorkloadGVK{
				APIVersion: "apps/v1",
				Kind:       "Deployment",
			},
			Template: mustEncodeTemplate(&corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{"app": appName},
				},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{
							Name:  "nginx",
							Image: "nginx:1.25",
							Env:   []corev1.EnvVar{{Name: "ROLLOUT_REVISION", Value: "v1"}},
							Ports: []corev1.ContainerPort{{ContainerPort: 80}},
						},
					},
				},
			}),
			Replicas: int32Ptr(3),
		},
	}

	env.CreateApplication(t, app)
	defer deleteApplicationAndWait(t, env, appName, "default")

	// Establish the old version before enabling Kruise Canary.
	scheduledApp := env.WaitForApplicationScheduled(t, appName, "default", 60*time.Second)
	require.Len(t, scheduledApp.Status.Placement.Topology, 1, "Application should be scheduled to its one physical test cluster")
	err := wait.PollUntilContextTimeout(ctx, 2*time.Second, 60*time.Second, true, func(ctx context.Context) (bool, error) {
		var deployment appsv1.Deployment
		if err := c.Get(ctx, types.NamespacedName{Name: appName, Namespace: "default"}, &deployment); err != nil {
			return false, nil
		}
		return deployment.Status.ReadyReplicas == 3 && deployment.Status.UpdatedReplicas == 3, nil
	})
	require.NoError(t, err, "baseline Deployment should be ready before Canary starts")
	require.NoError(t, updateApplicationWithRetry(t, env, appName, func(current *appsv1alpha1.Application) error {
		automatic := int32(0)
		var template corev1.PodTemplateSpec
		if err := json.Unmarshal(current.Spec.Template.Raw, &template); err != nil {
			return err
		}
		template.Spec.Containers[0].Env[0].Value = "v2"
		current.Spec.Template = mustEncodeTemplate(&template)
		current.Spec.RolloutStrategy = &appsv1alpha1.RolloutStrategy{
			Provider: appsv1alpha1.RolloutProviderKruise,
			Type:     appsv1alpha1.RolloutTypeCanary,
			Canary: &appsv1alpha1.CanaryStrategy{Steps: []appsv1alpha1.CanaryStep{
				{Replicas: intstr.FromString("25%"), Pause: &appsv1alpha1.RolloutPause{DurationSeconds: &automatic}},
				{Replicas: intstr.FromString("50%"), Pause: &appsv1alpha1.RolloutPause{DurationSeconds: &automatic}},
				{Replicas: intstr.FromString("100%")},
			}},
			ClusterOrder: &appsv1alpha1.ClusterOrder{Mode: appsv1alpha1.ClusterOrderParallel},
		}
		return nil
	}))

	// Verify Rollout CR was created
	t.Log("Verifying Rollout CR was created...")
	err = wait.PollUntilContextTimeout(ctx, time.Second, 60*time.Second, true, func(ctx context.Context) (bool, error) {
		rollout := &unstructured.Unstructured{}
		rollout.SetAPIVersion("rollouts.kruise.io/v1beta1")
		rollout.SetKind("Rollout")
		err := c.Get(ctx, types.NamespacedName{Name: appName, Namespace: "default"}, rollout)
		return err == nil, client.IgnoreNotFound(err)
	})
	require.NoError(t, err, "Rollout CR should be created")
	rollout := &unstructured.Unstructured{}
	rollout.SetAPIVersion("rollouts.kruise.io/v1beta1")
	rollout.SetKind("Rollout")
	require.NoError(t, c.Get(ctx, types.NamespacedName{Name: appName, Namespace: "default"}, rollout))

	// Verify rollout has canary strategy
	strategy, found, err := unstructured.NestedMap(rollout.Object, "spec", "strategy")
	require.NoError(t, err)
	require.True(t, found, "Strategy should be set")
	require.Contains(t, strategy, "canary", "Canary strategy should be set")
	require.NoError(t, waitForKruiseRolloutHealthy(ctx, c, appName, "default"))
	require.NoError(t, c.Get(ctx, types.NamespacedName{Name: appName, Namespace: "default"}, rollout))
	phase, found, err := unstructured.NestedString(rollout.Object, "status", "phase")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "Healthy", phase)
	stepState, found, err := unstructured.NestedString(rollout.Object, "status", "currentStepState")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "Completed", stepState)

	t.Log("Kruise Canary rollout reached Healthy after changing the workload revision")
}

// testKruiseBlueGreenRollout exercises traffic switching after a real revision update.
func testKruiseBlueGreenRollout(t *testing.T, env *TestEnvironment, clusterName string, c client.Client) {
	ctx := env.Context()

	// Create services for blue-green
	serviceActive := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-bg-app-active",
			Namespace: "default",
		},
		Spec: corev1.ServiceSpec{
			Selector: map[string]string{"app": "test-bg-app"},
			Ports:    []corev1.ServicePort{{Port: 80, TargetPort: intstr.FromInt(80)}},
		},
	}
	servicePreview := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-bg-app-preview",
			Namespace: "default",
		},
		Spec: corev1.ServiceSpec{
			Selector: map[string]string{"app": "test-bg-app"},
			Ports:    []corev1.ServicePort{{Port: 80, TargetPort: intstr.FromInt(80)}},
		},
	}

	// Create services (ignore if already exists)
	_ = c.Create(ctx, serviceActive)
	_ = c.Create(ctx, servicePreview)

	pathType := networkingv1.PathTypePrefix
	ingress := &networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: "test-bg-app-ingress", Namespace: "default"}, Spec: networkingv1.IngressSpec{Rules: []networkingv1.IngressRule{{IngressRuleValue: networkingv1.IngressRuleValue{HTTP: &networkingv1.HTTPIngressRuleValue{Paths: []networkingv1.HTTPIngressPath{{Path: "/", PathType: &pathType, Backend: networkingv1.IngressBackend{Service: &networkingv1.IngressServiceBackend{Name: serviceActive.Name, Port: networkingv1.ServiceBackendPort{Number: 80}}}}}}}}}}}
	if err := c.Create(ctx, ingress); err != nil && !apierrors.IsAlreadyExists(err) {
		require.NoError(t, err)
	}
	defer c.Delete(ctx, ingress)

	// Create application with blue-green rollout strategy
	appName := "test-bg-app"
	app := &appsv1alpha1.Application{
		ObjectMeta: metav1.ObjectMeta{
			Name:      appName,
			Namespace: "default",
		},
		Spec: appsv1alpha1.ApplicationSpec{
			ClusterAffinity: rolloutClusterAffinity("edge-1"),
			Workload: appsv1alpha1.WorkloadGVK{
				APIVersion: "apps/v1",
				Kind:       "Deployment",
			},
			Template: mustEncodeTemplate(&corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{"app": appName},
				},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{
							Name:  "nginx",
							Image: "nginx:1.25",
							Env:   []corev1.EnvVar{{Name: "ROLLOUT_REVISION", Value: "v1"}},
							Ports: []corev1.ContainerPort{{ContainerPort: 80}},
						},
					},
				},
			}),
			Replicas: int32Ptr(3),
		},
	}

	env.CreateApplication(t, app)
	for _, obj := range []client.Object{serviceActive, servicePreview, ingress} {
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(obj), obj))
		annotations := obj.GetAnnotations()
		if annotations == nil {
			annotations = map[string]string{}
		}
		annotations[rollout.RoutingAuthorizationKey] = rollout.RoutingAuthorization(app)
		obj.SetAnnotations(annotations)
		require.NoError(t, c.Update(ctx, obj))
	}
	defer deleteApplicationAndWait(t, env, appName, "default")
	err := wait.PollUntilContextTimeout(ctx, time.Second, 3*time.Minute, true, func(ctx context.Context) (bool, error) {
		var deployment appsv1.Deployment
		if err := c.Get(ctx, types.NamespacedName{Name: appName, Namespace: "default"}, &deployment); err != nil {
			return false, nil
		}
		return deployment.Status.ReadyReplicas == 3 && deployment.Status.UpdatedReplicas == 3, nil
	})
	require.NoError(t, err, "baseline Deployment should be ready before Blue-Green starts")
	require.NoError(t, updateApplicationWithRetry(t, env, appName, func(current *appsv1alpha1.Application) error {
		var template corev1.PodTemplateSpec
		if err := json.Unmarshal(current.Spec.Template.Raw, &template); err != nil {
			return err
		}
		template.Spec.Containers[0].Env[0].Value = "v2"
		current.Spec.Template = mustEncodeTemplate(&template)
		current.Spec.RolloutStrategy = &appsv1alpha1.RolloutStrategy{
			Provider:       appsv1alpha1.RolloutProviderKruise,
			ProviderConfig: blueGreenRoutingConfig(),
			Type:           appsv1alpha1.RolloutTypeBlueGreen,
			BlueGreen: &appsv1alpha1.BlueGreenStrategy{
				ActiveService:   "test-bg-app-active",
				PromotionPolicy: appsv1alpha1.PromotionAutomatic,
			},
		}
		return nil
	}))

	// Wait for application to be scheduled
	t.Log("Waiting for application to be scheduled...")
	scheduledApp := env.WaitForApplicationScheduled(t, appName, "default", 60*time.Second)
	require.Len(t, scheduledApp.Status.Placement.Topology, 1)

	// Verify Rollout CR was created with blue-green strategy
	t.Log("Verifying Blue-Green Rollout CR was created...")
	err = wait.PollUntilContextTimeout(ctx, 2*time.Second, 60*time.Second, true, func(ctx context.Context) (bool, error) {
		rollout := &unstructured.Unstructured{}
		rollout.SetAPIVersion("rollouts.kruise.io/v1beta1")
		rollout.SetKind("Rollout")
		err := c.Get(ctx, types.NamespacedName{Name: appName, Namespace: "default"}, rollout)
		if err != nil {
			return false, nil
		}

		strategy, found, err := unstructured.NestedMap(rollout.Object, "spec", "strategy")
		if err != nil || !found {
			return false, nil
		}

		_, hasBlueGreen := strategy["blueGreen"]
		return hasBlueGreen, nil
	})
	require.NoError(t, err, "Blue-Green Rollout CR should be created")
	assertKruiseBlueGreenTrafficSteps(t, ctx, c, appName, "100%")
	err = wait.PollUntilContextTimeout(ctx, time.Second, 4*time.Minute, true, func(ctx context.Context) (bool, error) {
		rollout := &unstructured.Unstructured{}
		rollout.SetAPIVersion("rollouts.kruise.io/v1beta1")
		rollout.SetKind("Rollout")
		if err := c.Get(ctx, types.NamespacedName{Name: appName, Namespace: "default"}, rollout); err != nil {
			return false, client.IgnoreNotFound(err)
		}
		phase, _, err := unstructured.NestedString(rollout.Object, "status", "phase")
		if err != nil || phase != "Healthy" {
			return false, err
		}
		var deployment appsv1.Deployment
		if err := c.Get(ctx, types.NamespacedName{Name: appName, Namespace: "default"}, &deployment); err != nil {
			return false, client.IgnoreNotFound(err)
		}
		if deployment.Status.ReadyReplicas != 3 || containerEnvValue(deployment.Spec.Template.Spec.Containers[0].Env, "ROLLOUT_REVISION") != "v2" {
			return false, nil
		}
		var endpoints corev1.Endpoints
		if err := c.Get(ctx, types.NamespacedName{Name: serviceActive.Name, Namespace: serviceActive.Namespace}, &endpoints); err != nil {
			return false, client.IgnoreNotFound(err)
		}
		ready := 0
		for _, subset := range endpoints.Subsets {
			for _, address := range subset.Addresses {
				if address.TargetRef == nil || address.TargetRef.Kind != "Pod" {
					return false, nil
				}
				var pod corev1.Pod
				if err := c.Get(ctx, types.NamespacedName{Name: address.TargetRef.Name, Namespace: "default"}, &pod); err != nil {
					return false, client.IgnoreNotFound(err)
				}
				if containerEnvValue(pod.Spec.Containers[0].Env, "ROLLOUT_REVISION") != "v2" {
					return false, nil
				}
				ready++
			}
		}
		return ready == 3, nil
	})
	require.NoError(t, err, "Blue-Green Rollout, Deployment, and active endpoints should converge on v2")
	active := &corev1.Service{}
	require.NoError(t, c.Get(ctx, types.NamespacedName{Name: serviceActive.Name, Namespace: serviceActive.Namespace}, active))
	require.Equal(t, map[string]string{"app": appName}, active.Spec.Selector)
	var promoted appsv1.Deployment
	require.NoError(t, c.Get(ctx, types.NamespacedName{Name: appName, Namespace: "default"}, &promoted))
	require.Equal(t, int32(3), promoted.Status.ReadyReplicas)
	require.Equal(t, "v2", containerEnvValue(promoted.Spec.Template.Spec.Containers[0].Env, "ROLLOUT_REVISION"))
	var endpoints corev1.Endpoints
	require.NoError(t, c.Get(ctx, types.NamespacedName{Name: serviceActive.Name, Namespace: serviceActive.Namespace}, &endpoints))
	readyEndpoints := 0
	endpointPods := map[string]bool{}
	for _, subset := range endpoints.Subsets {
		readyEndpoints += len(subset.Addresses)
		for _, address := range subset.Addresses {
			if address.TargetRef != nil && address.TargetRef.Kind == "Pod" {
				endpointPods[address.TargetRef.Name] = true
			}
		}
	}
	require.Equal(t, 3, readyEndpoints, "active service should route to the three promoted pods")
	var pods corev1.PodList
	require.NoError(t, c.List(ctx, &pods, client.InNamespace("default"), client.MatchingLabels{"app": appName}))
	readyPods := map[string]bool{}
	for _, pod := range pods.Items {
		isReady := false
		for _, condition := range pod.Status.Conditions {
			if condition.Type == corev1.PodReady && condition.Status == corev1.ConditionTrue {
				isReady = true
				break
			}
		}
		if pod.Status.Phase != corev1.PodRunning || !isReady {
			continue
		}
		require.Equal(t, "v2", containerEnvValue(pod.Spec.Containers[0].Env, "ROLLOUT_REVISION"), "active traffic must not reach old-version pods")
		readyPods[pod.Name] = true
	}
	require.Len(t, readyPods, 3)
	require.Equal(t, readyPods, endpointPods, "active Service endpoints should be exactly the promoted Pods")

	t.Log("Kruise Blue-Green rollout reached Healthy after changing the workload revision")
}

func testKruiseCanaryTimedPause(t *testing.T, env *TestEnvironment, c client.Client) {
	ctx := env.Context()
	appName := "test-kruise-timed-pause"
	app := newRolloutApplication(appName, "edge-1", 4)
	env.CreateApplication(t, app)
	defer deleteApplicationAndWait(t, env, appName, "default")
	waitForDeploymentRevisionReady(t, ctx, c, appName, "v1", 4)
	duration := int32(30)
	require.NoError(t, updateApplicationWithRetry(t, env, appName, func(current *appsv1alpha1.Application) error {
		setApplicationRevision(t, current, "v2")
		current.Spec.RolloutStrategy = &appsv1alpha1.RolloutStrategy{Provider: appsv1alpha1.RolloutProviderKruise, Type: appsv1alpha1.RolloutTypeCanary, Canary: &appsv1alpha1.CanaryStrategy{Steps: []appsv1alpha1.CanaryStep{{Replicas: intstr.FromString("50%"), Pause: &appsv1alpha1.RolloutPause{DurationSeconds: &duration}}, {Replicas: intstr.FromString("100%")}}}}
		return nil
	}))
	require.NoError(t, waitForKruiseRolloutPaused(ctx, c, appName, "default"))
	pausedAt := time.Now()
	assertKruiseStepStateFor(t, ctx, c, appName, "default", "StepPaused", 3*time.Second)
	require.NoError(t, waitForKruiseRolloutHealthy(ctx, c, appName, "default"))
	require.GreaterOrEqual(t, time.Since(pausedAt), 4*time.Second, "non-zero timed pause must not advance immediately")
	waitForDeploymentRevisionReady(t, ctx, c, appName, "v2", 4)
}

func testKruiseGlobalPaused(t *testing.T, env *TestEnvironment, c client.Client) {
	ctx := env.Context()
	appName := "test-kruise-global-paused"
	app := newRolloutApplication(appName, "edge-1", 4)
	env.CreateApplication(t, app)
	defer deleteApplicationAndWait(t, env, appName, "default")
	waitForDeploymentRevisionReady(t, ctx, c, appName, "v1", 4)
	require.NoError(t, updateApplicationWithRetry(t, env, appName, func(current *appsv1alpha1.Application) error {
		setApplicationRevision(t, current, "v2")
		current.Spec.RolloutStrategy = &appsv1alpha1.RolloutStrategy{Provider: appsv1alpha1.RolloutProviderKruise, Type: appsv1alpha1.RolloutTypeCanary, Canary: &appsv1alpha1.CanaryStrategy{Steps: []appsv1alpha1.CanaryStep{{Replicas: intstr.FromString("50%")}, {Replicas: intstr.FromString("100%")}}}, Control: &appsv1alpha1.RolloutControl{Paused: true}}
		return nil
	}))
	err := wait.PollUntilContextTimeout(ctx, 500*time.Millisecond, 2*time.Minute, true, func(ctx context.Context) (bool, error) {
		u, err := getKruiseRollout(ctx, c, appName, "default")
		if err != nil {
			return false, client.IgnoreNotFound(err)
		}
		paused, found, err := unstructured.NestedBool(u.Object, "spec", "strategy", "paused")
		return found && paused, err
	})
	require.NoError(t, err, "global pause must be rendered into the Kruise Rollout")
	time.Sleep(3 * time.Second)
	assertReadyPodsRevision(t, ctx, c, appName, "v1", 4)
	require.NoError(t, updateApplicationWithRetry(t, env, appName, func(current *appsv1alpha1.Application) error {
		current.Spec.RolloutStrategy.Control.Paused = false
		return nil
	}))
	err = wait.PollUntilContextTimeout(ctx, 500*time.Millisecond, 2*time.Minute, true, func(ctx context.Context) (bool, error) {
		u, err := getKruiseRollout(ctx, c, appName, "default")
		if err != nil {
			return false, client.IgnoreNotFound(err)
		}
		paused, found, err := unstructured.NestedBool(u.Object, "spec", "strategy", "paused")
		return found && !paused, err
	})
	require.NoError(t, err, "clearing global pause must update the Kruise Rollout")
	require.NoError(t, waitForKruiseRolloutHealthy(ctx, c, appName, "default"))
	waitForDeploymentRevisionReady(t, ctx, c, appName, "v2", 4)
}

func testKruiseBlueGreenManual(t *testing.T, env *TestEnvironment, c client.Client) {
	ctx := env.Context()
	appName := "test-kruise-bg-manual"
	activeName := appName + "-active"
	previewName := appName + "-preview"
	ingressName := appName + "-ingress"
	for _, name := range []string{activeName, previewName} {
		require.NoError(t, c.Create(ctx, &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"}, Spec: corev1.ServiceSpec{Selector: map[string]string{"app": appName}, Ports: []corev1.ServicePort{{Port: 80, TargetPort: intstr.FromInt(80)}}}}))
		defer c.Delete(ctx, &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"}})
	}
	pathType := networkingv1.PathTypePrefix
	ingress := &networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: ingressName, Namespace: "default"}, Spec: networkingv1.IngressSpec{Rules: []networkingv1.IngressRule{{IngressRuleValue: networkingv1.IngressRuleValue{HTTP: &networkingv1.HTTPIngressRuleValue{Paths: []networkingv1.HTTPIngressPath{{Path: "/", PathType: &pathType, Backend: networkingv1.IngressBackend{Service: &networkingv1.IngressServiceBackend{Name: activeName, Port: networkingv1.ServiceBackendPort{Number: 80}}}}}}}}}}}
	require.NoError(t, c.Create(ctx, ingress))
	defer c.Delete(ctx, ingress)
	app := newRolloutApplication(appName, "edge-1", 3)
	env.CreateApplication(t, app)
	defer deleteApplicationAndWait(t, env, appName, "default")
	for _, obj := range []client.Object{&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: activeName, Namespace: "default"}}, &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: previewName, Namespace: "default"}}, ingress} {
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(obj), obj))
		annotations := obj.GetAnnotations()
		if annotations == nil {
			annotations = map[string]string{}
		}
		annotations[rollout.RoutingAuthorizationKey] = rollout.RoutingAuthorization(app)
		obj.SetAnnotations(annotations)
		require.NoError(t, c.Update(ctx, obj))
	}
	waitForDeploymentRevisionReady(t, ctx, c, appName, "v1", 3)
	require.NoError(t, updateApplicationWithRetry(t, env, appName, func(current *appsv1alpha1.Application) error {
		setApplicationRevision(t, current, "v2")
		current.Spec.RolloutStrategy = &appsv1alpha1.RolloutStrategy{Provider: appsv1alpha1.RolloutProviderKruise, ProviderConfig: blueGreenRoutingConfigForIngress(ingressName), Type: appsv1alpha1.RolloutTypeBlueGreen, BlueGreen: &appsv1alpha1.BlueGreenStrategy{ActiveService: activeName, PromotionPolicy: appsv1alpha1.PromotionManual}}
		return nil
	}))
	assertKruiseBlueGreenTrafficSteps(t, ctx, c, appName, "0%", "100%")
	require.NoError(t, waitForKruiseRolloutPaused(ctx, c, appName, "default"))
	assertServiceEndpointsRevision(t, ctx, c, activeName, "v1", 3)
	approved := int32(1)
	require.NoError(t, updateApplicationWithRetry(t, env, appName, func(current *appsv1alpha1.Application) error {
		current.Spec.RolloutStrategy.Control = &appsv1alpha1.RolloutControl{ApprovedStep: &approved}
		return nil
	}))
	require.NoError(t, waitForKruiseRolloutHealthy(ctx, c, appName, "default"))
	assertServiceEndpointsRevision(t, ctx, c, activeName, "v2", 3)
	waitForDeploymentRevisionReady(t, ctx, c, appName, "v2", 3)
}

func testSequentialTwoEdgeRollout(t *testing.T, env *TestEnvironment, edgeA, edgeB string) {
	appName := "test-sequential-two-edge"
	app := newTwoEdgeRolloutApplication(appName)
	createTwoEdgeBaseline(t, env, app, edgeA, edgeB)
	defer deleteApplicationAndWait(t, env, appName, "default")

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
			ClusterOrder: &appsv1alpha1.ClusterOrder{Mode: appsv1alpha1.ClusterOrderSequential, Clusters: []string{edgeA, edgeB}},
		}
		return nil
	}))

	require.NoError(t, waitForKruiseRolloutPaused(env.Context(), env.EdgeClients["edge-1"], appName, "default"))
	assertRolloutAbsentFor(t, env.Context(), env.EdgeClients["edge-2"], appName, "default", 5*time.Second)
	assertDeploymentRevision(t, env.Context(), env.EdgeClients["edge-2"], appName, "default", "v1")
	assertClusterRolloutPhase(t, env, appName, edgeB, appsv1alpha1.RolloutPhasePending)

	approved := int32(1)
	beforeApproval := applicationGeneration(t, env, appName)
	require.NoError(t, updateApplicationWithRetry(t, env, appName, func(current *appsv1alpha1.Application) error {
		current.Spec.RolloutStrategy.Control = &appsv1alpha1.RolloutControl{ApprovedStep: &approved}
		return nil
	}))
	assertApprovalPersisted(t, env, appName, beforeApproval, approved)
	require.NoError(t, waitForApplicationRolloutsSucceeded(env.Context(), env.Client, appName, edgeA, edgeB))
	require.NoError(t, waitForKruiseRolloutHealthy(env.Context(), env.EdgeClients["edge-1"], appName, "default"))
	require.NoError(t, waitForKruiseRolloutHealthy(env.Context(), env.EdgeClients["edge-2"], appName, "default"))
	assertDeploymentRevision(t, env.Context(), env.EdgeClients["edge-1"], appName, "default", "v2")
	assertDeploymentRevision(t, env.Context(), env.EdgeClients["edge-2"], appName, "default", "v2")
}

func testSequentialStopsOnForeignRollout(t *testing.T, env *TestEnvironment, edgeA, edgeB string) {
	appName := "test-sequential-foreign-rollout"
	app := newTwoEdgeRolloutApplication(appName)
	createTwoEdgeBaseline(t, env, app, edgeA, edgeB)
	defer deleteApplicationAndWait(t, env, appName, "default")

	foreign := &unstructured.Unstructured{}
	foreign.SetAPIVersion("rollouts.kruise.io/v1beta1")
	foreign.SetKind("Rollout")
	foreign.SetName(appName)
	foreign.SetNamespace("default")
	foreign.Object["spec"] = map[string]interface{}{
		"workloadRef": map[string]interface{}{"apiVersion": "apps/v1", "kind": "Deployment", "name": appName},
		"strategy":    map[string]interface{}{"canary": map[string]interface{}{"steps": []interface{}{map[string]interface{}{"replicas": "100%"}}}},
	}
	require.NoError(t, env.EdgeClients["edge-1"].Create(env.Context(), foreign))
	defer func() {
		require.NoError(t, client.IgnoreNotFound(env.EdgeClients["edge-1"].Delete(context.Background(), foreign)))
		require.NoError(t, waitForUnstructuredAbsent(context.Background(), env.EdgeClients["edge-1"], "rollouts.kruise.io/v1beta1", "Rollout", appName, "default"))
	}()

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
			ClusterOrder: &appsv1alpha1.ClusterOrder{Mode: appsv1alpha1.ClusterOrderSequential, Clusters: []string{edgeA, edgeB}},
		}
		return nil
	}))

	assertRolloutAbsentFor(t, env.Context(), env.EdgeClients["edge-2"], appName, "default", 5*time.Second)
	assertDeploymentRevision(t, env.Context(), env.EdgeClients["edge-1"], appName, "default", "v1")
	assertDeploymentRevision(t, env.Context(), env.EdgeClients["edge-2"], appName, "default", "v1")
}

func testParallelTwoEdgeRollout(t *testing.T, env *TestEnvironment, edgeA, edgeB string) {
	appName := "test-parallel-two-edge"
	app := newTwoEdgeRolloutApplication(appName)
	createTwoEdgeBaseline(t, env, app, edgeA, edgeB)
	defer deleteApplicationAndWait(t, env, appName, "default")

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
			ClusterOrder: &appsv1alpha1.ClusterOrder{Mode: appsv1alpha1.ClusterOrderParallel},
		}
		return nil
	}))

	require.NoError(t, waitForKruiseRolloutPaused(env.Context(), env.EdgeClients["edge-1"], appName, "default"))
	require.NoError(t, waitForKruiseRolloutPaused(env.Context(), env.EdgeClients["edge-2"], appName, "default"))
	assertClusterRolloutPhase(t, env, appName, edgeA, appsv1alpha1.RolloutPhaseProgressing, appsv1alpha1.RolloutPhasePaused)
	assertClusterRolloutPhase(t, env, appName, edgeB, appsv1alpha1.RolloutPhaseProgressing, appsv1alpha1.RolloutPhasePaused)

	approved := int32(1)
	beforeApproval := applicationGeneration(t, env, appName)
	require.NoError(t, updateApplicationWithRetry(t, env, appName, func(current *appsv1alpha1.Application) error {
		current.Spec.RolloutStrategy.Control = &appsv1alpha1.RolloutControl{ApprovedStep: &approved}
		return nil
	}))
	assertApprovalPersisted(t, env, appName, beforeApproval, approved)
	require.NoError(t, waitForApplicationRolloutsSucceeded(env.Context(), env.Client, appName, edgeA, edgeB))
	assertDeploymentRevision(t, env.Context(), env.EdgeClients["edge-1"], appName, "default", "v2")
	assertDeploymentRevision(t, env.Context(), env.EdgeClients["edge-2"], appName, "default", "v2")
}

func testKruiseCanaryWorkload(t *testing.T, env *TestEnvironment, c client.Client, appName, apiVersion, kind string, headless bool) {
	t.Helper()
	ctx := env.Context()
	if headless {
		service := &corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Name: appName, Namespace: "default"},
			Spec: corev1.ServiceSpec{
				ClusterIP: corev1.ClusterIPNone,
				Selector:  map[string]string{"app": appName},
				Ports:     []corev1.ServicePort{{Name: "http", Port: 80, TargetPort: intstr.FromInt(80)}},
			},
		}
		require.NoError(t, c.Create(ctx, service))
		defer c.Delete(context.Background(), service)
	}

	app := newKruiseWorkloadApplication(appName, apiVersion, kind)
	if kind == "CloneSet" {
		app.Spec.Selector = nil
	}
	env.CreateApplication(t, app)
	defer deleteApplicationAndWait(t, env, appName, "default")
	env.WaitForApplicationScheduled(t, appName, "default", 60*time.Second)
	waitForUnstructuredWorkloadReady(t, ctx, c, appName, apiVersion, kind, "v1", 3)
	if kind == "CloneSet" {
		assertGeneratedCloneSetSelector(t, ctx, c, appName)
	}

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

	require.NoError(t, waitForKruiseRolloutPaused(ctx, c, appName, "default"), "%s %s rollout should pause at its first canary step", apiVersion, kind)
	assertKruiseCanarySteps(t, ctx, c, appName, apiVersion, kind)
	assertActiveBatchRelease(t, ctx, c, appName, apiVersion, kind)
	if kind == "CloneSet" {
		assertGeneratedCloneSetSelector(t, ctx, c, appName)
	}

	approvedStep := int32(1)
	require.NoError(t, updateApplicationWithRetry(t, env, appName, func(current *appsv1alpha1.Application) error {
		current.Spec.RolloutStrategy.Control = &appsv1alpha1.RolloutControl{ApprovedStep: &approvedStep}
		return nil
	}))
	require.NoError(t, waitForKruiseRolloutHealthy(ctx, c, appName, "default"), "%s %s rollout should complete", apiVersion, kind)
	waitForUnstructuredWorkloadReady(t, ctx, c, appName, apiVersion, kind, "v2", 3)
	assertWorkloadReadyPodsRevision(t, ctx, c, appName, apiVersion, kind, "v2", 3)
}

func testKruiseCloneSetBlueGreen(t *testing.T, env *TestEnvironment, c client.Client) {
	t.Helper()
	ctx := env.Context()
	appName := "test-cloneset-bluegreen"
	serviceName := appName + "-active"
	ingressName := appName + "-ingress"
	service := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: serviceName, Namespace: "default"},
		Spec:       corev1.ServiceSpec{Selector: map[string]string{"app": appName}, Ports: []corev1.ServicePort{{Name: "http", Port: 80, TargetPort: intstr.FromInt(80)}}},
	}
	pathType := networkingv1.PathTypePrefix
	ingress := &networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{Name: ingressName, Namespace: "default"},
		Spec: networkingv1.IngressSpec{Rules: []networkingv1.IngressRule{{
			IngressRuleValue: networkingv1.IngressRuleValue{HTTP: &networkingv1.HTTPIngressRuleValue{Paths: []networkingv1.HTTPIngressPath{{
				Path:     "/",
				PathType: &pathType,
				Backend: networkingv1.IngressBackend{Service: &networkingv1.IngressServiceBackend{
					Name: serviceName,
					Port: networkingv1.ServiceBackendPort{Number: 80},
				}},
			}}}},
		}}},
	}
	require.NoError(t, c.Create(ctx, service))
	require.NoError(t, c.Create(ctx, ingress))
	t.Cleanup(func() {
		if !t.Failed() {
			_ = c.Delete(context.Background(), service)
			_ = c.Delete(context.Background(), ingress)
		}
	})

	app := newKruiseWorkloadApplication(appName, "apps.kruise.io/v1alpha1", "CloneSet")
	env.CreateApplication(t, app)
	t.Cleanup(func() {
		if !t.Failed() {
			deleteApplicationAndWait(t, env, appName, "default")
		}
	})
	for _, object := range []client.Object{service, ingress} {
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(object), object))
		annotations := object.GetAnnotations()
		if annotations == nil {
			annotations = map[string]string{}
		}
		annotations[rollout.RoutingAuthorizationKey] = rollout.RoutingAuthorization(app)
		object.SetAnnotations(annotations)
		require.NoError(t, c.Update(ctx, object))
	}
	env.WaitForApplicationScheduled(t, appName, "default", 60*time.Second)
	waitForUnstructuredWorkloadReady(t, ctx, c, appName, "apps.kruise.io/v1alpha1", "CloneSet", "v1", 3)
	assertWorkloadSelector(t, ctx, c, appName, "apps.kruise.io/v1alpha1", "CloneSet", map[string]string{"app": appName})

	require.NoError(t, updateApplicationWithRetry(t, env, appName, func(current *appsv1alpha1.Application) error {
		setApplicationRevision(t, current, "v2")
		current.Spec.RolloutStrategy = &appsv1alpha1.RolloutStrategy{
			Provider:       appsv1alpha1.RolloutProviderKruise,
			ProviderConfig: blueGreenRoutingConfigForIngress(ingressName),
			Type:           appsv1alpha1.RolloutTypeBlueGreen,
			BlueGreen: &appsv1alpha1.BlueGreenStrategy{
				ActiveService:   serviceName,
				PromotionPolicy: appsv1alpha1.PromotionManual,
			},
		}
		return nil
	}))

	require.NoError(t, waitForKruiseRolloutPausedWithin(ctx, c, appName, "default", 5*time.Minute), "CloneSet BlueGreen should pause before traffic promotion")
	assertKruiseBlueGreenTrafficSteps(t, ctx, c, appName, "0%", "100%")
	assertActiveBatchRelease(t, ctx, c, appName, "apps.kruise.io/v1alpha1", "CloneSet")
	assertWorkloadSelector(t, ctx, c, appName, "apps.kruise.io/v1alpha1", "CloneSet", map[string]string{"app": appName})
	assertReadyPodRevisionCounts(t, ctx, c, map[string]string{"app": appName}, map[string]int{"v1": 3, "v2": 3})

	approvedStep := int32(1)
	require.NoError(t, updateApplicationWithRetry(t, env, appName, func(current *appsv1alpha1.Application) error {
		current.Spec.RolloutStrategy.Control = &appsv1alpha1.RolloutControl{ApprovedStep: &approvedStep}
		return nil
	}))
	require.NoError(t, waitForKruiseRolloutHealthy(ctx, c, appName, "default"))
	waitForUnstructuredWorkloadReady(t, ctx, c, appName, "apps.kruise.io/v1alpha1", "CloneSet", "v2", 3)
	assertReadyPodsRevision(t, ctx, c, appName, "v2", 3)
	assertServiceEndpointsRevision(t, ctx, c, serviceName, "v2", 3)
}

func newKruiseWorkloadApplication(name, apiVersion, kind string) *appsv1alpha1.Application {
	return &appsv1alpha1.Application{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec: appsv1alpha1.ApplicationSpec{
			ClusterAffinity: rolloutClusterAffinity("edge-1"),
			Workload:        appsv1alpha1.WorkloadGVK{APIVersion: apiVersion, Kind: kind},
			Selector:        &metav1.LabelSelector{MatchLabels: map[string]string{"app": name}},
			Template: mustEncodeTemplate(&corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": name}},
				Spec: corev1.PodSpec{Containers: []corev1.Container{{
					Name: "nginx", Image: "nginx:1.25", Env: []corev1.EnvVar{{Name: "ROLLOUT_REVISION", Value: "v1"}}, Ports: []corev1.ContainerPort{{ContainerPort: 80}},
				}}},
			}),
			Replicas: int32Ptr(3),
		},
	}
}

func waitForUnstructuredWorkloadReady(t *testing.T, ctx context.Context, c client.Client, name, apiVersion, kind, revision string, replicas int64) {
	t.Helper()
	err := wait.PollUntilContextTimeout(ctx, time.Second, 5*time.Minute, true, func(ctx context.Context) (bool, error) {
		workload := &unstructured.Unstructured{}
		workload.SetAPIVersion(apiVersion)
		workload.SetKind(kind)
		if err := c.Get(ctx, types.NamespacedName{Name: name, Namespace: "default"}, workload); err != nil {
			return false, client.IgnoreNotFound(err)
		}
		ready, _, err := unstructured.NestedInt64(workload.Object, "status", "readyReplicas")
		if err != nil || ready != replicas {
			return false, err
		}
		containers, found, err := unstructured.NestedSlice(workload.Object, "spec", "template", "spec", "containers")
		if err != nil || !found || len(containers) == 0 {
			return false, err
		}
		container, ok := containers[0].(map[string]interface{})
		if !ok {
			return false, nil
		}
		env, found, err := unstructured.NestedSlice(container, "env")
		if err != nil || !found {
			return false, err
		}
		for _, raw := range env {
			entry, ok := raw.(map[string]interface{})
			if ok && entry["name"] == "ROLLOUT_REVISION" && entry["value"] == revision {
				return true, nil
			}
		}
		return false, nil
	})
	require.NoError(t, err, "%s %s should have %d ready replicas at %s", apiVersion, kind, replicas, revision)
}

func assertWorkloadSelector(t *testing.T, ctx context.Context, c client.Client, name, apiVersion, kind string, expected map[string]string) {
	t.Helper()
	workload := &unstructured.Unstructured{}
	workload.SetAPIVersion(apiVersion)
	workload.SetKind(kind)
	require.NoError(t, c.Get(ctx, types.NamespacedName{Name: name, Namespace: "default"}, workload))
	selector, found, err := unstructured.NestedStringMap(workload.Object, "spec", "selector", "matchLabels")
	require.NoError(t, err)
	require.True(t, found, "%s %s selector must be present", apiVersion, kind)
	require.Equal(t, expected, selector, "%s %s selector must stay stable across rollout updates", apiVersion, kind)
}

func assertGeneratedCloneSetSelector(t *testing.T, ctx context.Context, c client.Client, name string) {
	t.Helper()
	workload := &unstructured.Unstructured{}
	workload.SetAPIVersion("apps.kruise.io/v1alpha1")
	workload.SetKind("CloneSet")
	require.NoError(t, c.Get(ctx, types.NamespacedName{Name: name, Namespace: "default"}, workload))
	selector, found, err := unstructured.NestedStringMap(workload.Object, "spec", "selector", "matchLabels")
	require.NoError(t, err)
	require.True(t, found, "CloneSet selector must be generated when Application.spec.selector is omitted")
	expected := map[string]string{
		"kumquat.io/application-id":    "e2e-" + name,
		"kumquat.io/workspace-id":      "e2e-default",
		"app.kubernetes.io/managed-by": "kumquat",
	}
	for key, value := range expected {
		require.Equal(t, value, selector[key], "generated CloneSet selector must contain stable identity %s", key)
	}
	templateLabels, found, err := unstructured.NestedStringMap(workload.Object, "spec", "template", "metadata", "labels")
	require.NoError(t, err)
	require.True(t, found)
	for key, value := range selector {
		require.Equal(t, value, templateLabels[key], "CloneSet template must match generated selector %s", key)
	}
}

func assertWorkloadReadyPodsRevision(t *testing.T, ctx context.Context, c client.Client, name, apiVersion, kind, revision string, replicas int) {
	t.Helper()
	workload := &unstructured.Unstructured{}
	workload.SetAPIVersion(apiVersion)
	workload.SetKind(kind)
	require.NoError(t, c.Get(ctx, types.NamespacedName{Name: name, Namespace: "default"}, workload))
	selector, found, err := unstructured.NestedStringMap(workload.Object, "spec", "selector", "matchLabels")
	require.NoError(t, err)
	require.True(t, found)
	assertReadyPodRevisionCounts(t, ctx, c, selector, map[string]int{revision: replicas})
}

func assertReadyPodRevisionCounts(t *testing.T, ctx context.Context, c client.Client, selector map[string]string, expected map[string]int) {
	t.Helper()
	err := wait.PollUntilContextTimeout(ctx, time.Second, 3*time.Minute, true, func(ctx context.Context) (bool, error) {
		var pods corev1.PodList
		if err := c.List(ctx, &pods, client.InNamespace("default"), client.MatchingLabels(selector)); err != nil {
			return false, err
		}
		actual := map[string]int{}
		for i := range pods.Items {
			pod := &pods.Items[i]
			ready := false
			for _, condition := range pod.Status.Conditions {
				if condition.Type == corev1.PodReady && condition.Status == corev1.ConditionTrue {
					ready = true
					break
				}
			}
			if ready {
				actual[containerEnvValue(pod.Spec.Containers[0].Env, "ROLLOUT_REVISION")]++
			}
		}
		return reflect.DeepEqual(expected, actual), nil
	})
	require.NoError(t, err, "ready Pod revision counts should become %v", expected)
}

func assertKruiseCanarySteps(t *testing.T, ctx context.Context, c client.Client, name, apiVersion, kind string) {
	t.Helper()
	rolloutObject, err := getKruiseRollout(ctx, c, name, "default")
	require.NoError(t, err)
	workloadRef, found, err := unstructured.NestedMap(rolloutObject.Object, "spec", "workloadRef")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, apiVersion, workloadRef["apiVersion"])
	require.Equal(t, kind, workloadRef["kind"])
	require.Equal(t, name, workloadRef["name"])
	steps, found, err := unstructured.NestedSlice(rolloutObject.Object, "spec", "strategy", "canary", "steps")
	require.NoError(t, err)
	require.True(t, found)
	require.Len(t, steps, 2)
	require.Equal(t, "50%", steps[0].(map[string]interface{})["replicas"])
	require.Equal(t, "100%", steps[1].(map[string]interface{})["replicas"])
	state, found, err := unstructured.NestedString(rolloutObject.Object, "status", "currentStepState")
	require.NoError(t, err)
	require.True(t, found)
	require.Contains(t, []string{"StepPaused", "Paused"}, state)
}

func assertActiveBatchRelease(t *testing.T, ctx context.Context, c client.Client, workloadName, apiVersion, kind string) {
	t.Helper()
	err := wait.PollUntilContextTimeout(ctx, 500*time.Millisecond, 2*time.Minute, true, func(ctx context.Context) (bool, error) {
		list := &unstructured.UnstructuredList{}
		list.SetAPIVersion("rollouts.kruise.io/v1beta1")
		list.SetKind("BatchReleaseList")
		if err := c.List(ctx, list, client.InNamespace("default")); err != nil {
			return false, err
		}
		for i := range list.Items {
			item := &list.Items[i]
			ref, found, err := unstructured.NestedMap(item.Object, "spec", "workloadRef")
			if err != nil {
				return false, err
			}
			if !found || ref["name"] != workloadName || ref["apiVersion"] != apiVersion || ref["kind"] != kind {
				continue
			}
			phase, found, err := unstructured.NestedString(item.Object, "status", "phase")
			if err != nil || !found || phase == "" {
				return false, err
			}
			observed, found, err := unstructured.NestedInt64(item.Object, "status", "observedGeneration")
			if err != nil || !found || observed < item.GetGeneration() {
				return false, err
			}
			stable, _, err := unstructured.NestedString(item.Object, "status", "stableRevision")
			if err != nil {
				return false, err
			}
			update, _, err := unstructured.NestedString(item.Object, "status", "updateRevision")
			return stable != "" && update != "" && stable != update, err
		}
		return false, nil
	})
	require.NoError(t, err, "%s %s should have an observed active BatchRelease", apiVersion, kind)
}

func newRolloutApplication(name, target string, replicas int32) *appsv1alpha1.Application {
	return &appsv1alpha1.Application{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec: appsv1alpha1.ApplicationSpec{
			ClusterAffinity: rolloutClusterAffinity(target),
			Workload:        appsv1alpha1.WorkloadGVK{APIVersion: "apps/v1", Kind: "Deployment"},
			Template: mustEncodeTemplate(&corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": name}},
				Spec: corev1.PodSpec{Containers: []corev1.Container{{
					Name:  "nginx",
					Image: "nginx:1.25",
					Env:   []corev1.EnvVar{{Name: "ROLLOUT_REVISION", Value: "v1"}},
					Ports: []corev1.ContainerPort{{ContainerPort: 80}},
				}}},
			}),
			Replicas: int32Ptr(replicas),
		},
	}
}

func waitForDeploymentRevisionReady(t *testing.T, ctx context.Context, c client.Client, name, revision string, replicas int32) {
	t.Helper()
	err := wait.PollUntilContextTimeout(ctx, 500*time.Millisecond, 4*time.Minute, true, func(ctx context.Context) (bool, error) {
		var deployment appsv1.Deployment
		if err := c.Get(ctx, types.NamespacedName{Name: name, Namespace: "default"}, &deployment); err != nil {
			return false, client.IgnoreNotFound(err)
		}
		return deployment.Status.ReadyReplicas == replicas && deployment.Status.UpdatedReplicas == replicas && containerEnvValue(deployment.Spec.Template.Spec.Containers[0].Env, "ROLLOUT_REVISION") == revision, nil
	})
	require.NoError(t, err, "Deployment %s must converge on %s", name, revision)
}

func applicationRolloutPhase(ctx context.Context, c client.Client, appName, clusterName string) (appsv1alpha1.RolloutStatusPhase, bool, error) {
	var app appsv1alpha1.Application
	if err := c.Get(ctx, types.NamespacedName{Name: appName, Namespace: "default"}, &app); err != nil {
		return "", false, err
	}
	for _, status := range app.Status.ClustersStatus {
		if status.ClusterName == clusterName && status.Rollout != nil {
			return status.Rollout.Phase, true, nil
		}
	}
	return "", false, nil
}

func assertApplicationRolloutPhase(t *testing.T, ctx context.Context, c client.Client, appName, clusterName string, phase appsv1alpha1.RolloutStatusPhase) {
	t.Helper()
	err := wait.PollUntilContextTimeout(ctx, 500*time.Millisecond, 4*time.Minute, true, func(ctx context.Context) (bool, error) {
		actual, found, err := applicationRolloutPhase(ctx, c, appName, clusterName)
		return found && actual == phase, err
	})
	require.NoError(t, err, "Application %s cluster %s must reach %s", appName, clusterName, phase)
}

func findBuiltinCandidate(ctx context.Context, c client.Client, app *appsv1alpha1.Application) (*appsv1.Deployment, error) {
	var deployments appsv1.DeploymentList
	if err := c.List(ctx, &deployments, client.InNamespace(app.Namespace), client.MatchingLabels{rollout.OwnerLabel: string(app.UID)}); err != nil {
		return nil, err
	}
	for i := range deployments.Items {
		if deployments.Items[i].Name != app.Name {
			return deployments.Items[i].DeepCopy(), nil
		}
	}
	return nil, nil
}

func mustFindBuiltinCandidate(t *testing.T, ctx context.Context, c client.Client, app *appsv1alpha1.Application) *appsv1.Deployment {
	t.Helper()
	candidate, err := findBuiltinCandidate(ctx, c, app)
	require.NoError(t, err)
	require.NotNil(t, candidate)
	return candidate
}

func assertServiceEndpointsRevision(t *testing.T, ctx context.Context, c client.Client, serviceName, revision string, replicas int) {
	t.Helper()
	err := wait.PollUntilContextTimeout(ctx, 250*time.Millisecond, 2*time.Minute, true, func(ctx context.Context) (bool, error) {
		var endpoints corev1.Endpoints
		if err := c.Get(ctx, types.NamespacedName{Name: serviceName, Namespace: "default"}, &endpoints); err != nil {
			return false, client.IgnoreNotFound(err)
		}
		ready := 0
		for _, subset := range endpoints.Subsets {
			for _, address := range subset.Addresses {
				if address.TargetRef == nil || address.TargetRef.Kind != "Pod" {
					return false, nil
				}
				var pod corev1.Pod
				if err := c.Get(ctx, types.NamespacedName{Name: address.TargetRef.Name, Namespace: "default"}, &pod); err != nil {
					return false, client.IgnoreNotFound(err)
				}
				if containerEnvValue(pod.Spec.Containers[0].Env, "ROLLOUT_REVISION") != revision {
					return false, nil
				}
				ready++
			}
		}
		return ready == replicas, nil
	})
	require.NoError(t, err, "Service %s endpoints must exclusively target %s", serviceName, revision)
}

func assertReadyPodsRevision(t *testing.T, ctx context.Context, c client.Client, appName, revision string, replicas int) {
	t.Helper()
	var pods corev1.PodList
	require.NoError(t, c.List(ctx, &pods, client.InNamespace("default"), client.MatchingLabels{"app": appName}))
	ready := 0
	for _, pod := range pods.Items {
		podReady := false
		for _, condition := range pod.Status.Conditions {
			podReady = podReady || condition.Type == corev1.PodReady && condition.Status == corev1.ConditionTrue
		}
		if !podReady {
			continue
		}
		require.Equal(t, revision, containerEnvValue(pod.Spec.Containers[0].Env, "ROLLOUT_REVISION"), "ready Pod %s has unexpected revision", pod.Name)
		ready++
	}
	require.Equal(t, replicas, ready)
}

func getKruiseRollout(ctx context.Context, c client.Client, name, namespace string) (*unstructured.Unstructured, error) {
	u := &unstructured.Unstructured{}
	u.SetAPIVersion("rollouts.kruise.io/v1beta1")
	u.SetKind("Rollout")
	return u, c.Get(ctx, types.NamespacedName{Name: name, Namespace: namespace}, u)
}

func assertKruiseBlueGreenTrafficSteps(t *testing.T, ctx context.Context, c client.Client, name string, traffic ...string) {
	t.Helper()
	err := wait.PollUntilContextTimeout(ctx, 250*time.Millisecond, 2*time.Minute, true, func(ctx context.Context) (bool, error) {
		u, err := getKruiseRollout(ctx, c, name, "default")
		if err != nil {
			return false, client.IgnoreNotFound(err)
		}
		steps, found, err := unstructured.NestedSlice(u.Object, "spec", "strategy", "blueGreen", "steps")
		if err != nil || !found || len(steps) != len(traffic) {
			return false, err
		}
		for i, expected := range traffic {
			step, ok := steps[i].(map[string]interface{})
			if !ok || step["traffic"] != expected {
				return false, nil
			}
		}
		return true, nil
	})
	require.NoError(t, err, "Kruise BlueGreen steps must render traffic %v", traffic)
}

func assertKruiseStepStateFor(t *testing.T, ctx context.Context, c client.Client, name, namespace, state string, duration time.Duration) {
	t.Helper()
	deadline := time.Now().Add(duration)
	for time.Now().Before(deadline) {
		u, err := getKruiseRollout(ctx, c, name, namespace)
		require.NoError(t, err)
		actual, found, err := unstructured.NestedString(u.Object, "status", "currentStepState")
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, state, actual)
		time.Sleep(250 * time.Millisecond)
	}
}

func reconcileEdgeKruiseRolloutAddon(t *testing.T, env *TestEnvironment, clusterName, edgeName string) {
	t.Helper()
	edgeClient := env.EdgeClients[edgeName]
	require.NotNil(t, edgeClient)
	edgeController := &kruiseaddon.AgentController{}
	edgeController.SetHelmClient(&edgeHelmClient{t: t, ctx: env.Context(), namespace: kruiseaddon.DefaultNamespace, kubeconfig: env.EdgeKubeconfigs[edgeName]})
	registry := addon.NewRegistry()
	registry.Register(&kruiseaddon.KruiseRolloutAddon{})
	reconciler := &agentaddon.AddonReconciler{
		HubClient:      env.Client,
		LocalClient:    edgeClient,
		LocalAPIReader: edgeClient,
		ClusterName:    clusterName,
		Controllers:    map[string]addon.AddonController{kruiseaddon.AddonName: edgeController},
		Registry:       registry,
	}
	_, err := reconciler.Reconcile(env.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: clusterName}})
	require.NoError(t, err)
}

func newTwoEdgeRolloutApplication(name string) *appsv1alpha1.Application {
	return &appsv1alpha1.Application{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec: appsv1alpha1.ApplicationSpec{
			ClusterAffinity: rolloutClusterAffinity("edge-1", "edge-2"),
			Workload:        appsv1alpha1.WorkloadGVK{APIVersion: "apps/v1", Kind: "Deployment"},
			Template: mustEncodeTemplate(&corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": name}},
				Spec: corev1.PodSpec{Containers: []corev1.Container{{
					Name: "nginx", Image: "nginx:1.25", Env: []corev1.EnvVar{{Name: "ROLLOUT_REVISION", Value: "v1"}},
				}}},
			}),
			Replicas: int32Ptr(6),
		},
	}
}

func createTwoEdgeBaseline(t *testing.T, env *TestEnvironment, app *appsv1alpha1.Application, edgeA, edgeB string) {
	t.Helper()
	env.CreateApplication(t, app)
	ctx := env.Context()
	err := wait.PollUntilContextTimeout(ctx, time.Second, 2*time.Minute, true, func(ctx context.Context) (bool, error) {
		var current appsv1alpha1.Application
		if err := env.Client.Get(ctx, client.ObjectKeyFromObject(app), &current); err != nil {
			return false, nil
		}
		found := map[string]bool{}
		for _, target := range current.Status.Placement.Topology {
			if target.Replicas > 0 {
				found[target.Name] = true
			}
		}
		return found[edgeA] && found[edgeB] && len(found) == 2, nil
	})
	require.NoError(t, err, "baseline must be placed on both independent Edges")
	for _, edgeName := range []string{"edge-1", "edge-2"} {
		err = wait.PollUntilContextTimeout(ctx, time.Second, 3*time.Minute, true, func(ctx context.Context) (bool, error) {
			var deployment appsv1.Deployment
			if err := env.EdgeClients[edgeName].Get(ctx, types.NamespacedName{Name: app.Name, Namespace: app.Namespace}, &deployment); err != nil {
				return false, nil
			}
			return deployment.Status.ReadyReplicas > 0 && deployment.Status.ReadyReplicas == deployment.Status.Replicas && containerEnvValue(deployment.Spec.Template.Spec.Containers[0].Env, "ROLLOUT_REVISION") == "v1", nil
		})
		require.NoError(t, err, "%s baseline Deployment must be ready", edgeName)
	}
}

func setApplicationRevision(t *testing.T, app *appsv1alpha1.Application, revision string) {
	t.Helper()
	var template corev1.PodTemplateSpec
	require.NoError(t, json.Unmarshal(app.Spec.Template.Raw, &template))
	template.Spec.Containers[0].Env[0].Value = revision
	app.Spec.Template = mustEncodeTemplate(&template)
}

func waitForKruiseRolloutPaused(ctx context.Context, c client.Client, name, namespace string) error {
	return waitForKruiseRolloutPausedWithin(ctx, c, name, namespace, 3*time.Minute)
}

func waitForKruiseRolloutPausedWithin(ctx context.Context, c client.Client, name, namespace string, timeout time.Duration) error {
	return wait.PollUntilContextTimeout(ctx, time.Second, timeout, true, func(ctx context.Context) (bool, error) {
		rollout := &unstructured.Unstructured{}
		rollout.SetAPIVersion("rollouts.kruise.io/v1beta1")
		rollout.SetKind("Rollout")
		if err := c.Get(ctx, types.NamespacedName{Name: name, Namespace: namespace}, rollout); err != nil {
			return false, client.IgnoreNotFound(err)
		}
		state, _, err := unstructured.NestedString(rollout.Object, "status", "currentStepState")
		return state == "StepPaused" || state == "Paused", err
	})
}

func assertRolloutAbsentFor(t *testing.T, ctx context.Context, c client.Client, name, namespace string, duration time.Duration) {
	t.Helper()
	deadline := time.Now().Add(duration)
	for time.Now().Before(deadline) {
		rollout := &unstructured.Unstructured{}
		rollout.SetAPIVersion("rollouts.kruise.io/v1beta1")
		rollout.SetKind("Rollout")
		err := c.Get(ctx, types.NamespacedName{Name: name, Namespace: namespace}, rollout)
		require.True(t, apierrors.IsNotFound(err), "sequential follower Rollout must remain absent, got %v", err)
		time.Sleep(500 * time.Millisecond)
	}
}

func assertDeploymentRevision(t *testing.T, ctx context.Context, c client.Client, name, namespace, revision string) {
	t.Helper()
	var deployment appsv1.Deployment
	require.NoError(t, c.Get(ctx, types.NamespacedName{Name: name, Namespace: namespace}, &deployment))
	require.Equal(t, revision, containerEnvValue(deployment.Spec.Template.Spec.Containers[0].Env, "ROLLOUT_REVISION"))
}

func assertClusterRolloutPhase(t *testing.T, env *TestEnvironment, appName, clusterName string, phases ...appsv1alpha1.RolloutStatusPhase) {
	t.Helper()
	err := wait.PollUntilContextTimeout(env.Context(), time.Second, time.Minute, true, func(ctx context.Context) (bool, error) {
		var app appsv1alpha1.Application
		if err := env.Client.Get(ctx, types.NamespacedName{Name: appName, Namespace: "default"}, &app); err != nil {
			return false, nil
		}
		for _, status := range app.Status.ClustersStatus {
			if status.ClusterName != clusterName || status.Rollout == nil {
				continue
			}
			for _, phase := range phases {
				if status.Rollout.Phase == phase {
					return true, nil
				}
			}
		}
		return false, nil
	})
	require.NoError(t, err, "cluster %s did not reach expected rollout phase", clusterName)
}

func applicationGeneration(t *testing.T, env *TestEnvironment, appName string) int64 {
	t.Helper()
	var app appsv1alpha1.Application
	require.NoError(t, env.Client.Get(env.Context(), types.NamespacedName{Name: appName, Namespace: "default"}, &app))
	return app.Generation
}

func assertApprovalPersisted(t *testing.T, env *TestEnvironment, appName string, beforeGeneration int64, approved int32) {
	t.Helper()
	var app appsv1alpha1.Application
	require.NoError(t, env.Client.Get(env.Context(), types.NamespacedName{Name: appName, Namespace: "default"}, &app))
	require.Greater(t, app.Generation, beforeGeneration, "approval must advance Application generation")
	require.NotNil(t, app.Spec.RolloutStrategy)
	require.NotNil(t, app.Spec.RolloutStrategy.Control, "approval must be persisted by the Hub API")
	require.NotNil(t, app.Spec.RolloutStrategy.Control.ApprovedStep, "approvedStep must be persisted by the Hub API")
	require.Equal(t, approved, *app.Spec.RolloutStrategy.Control.ApprovedStep)
	t.Logf("Application %s approval persisted: generation %d -> %d, approvedStep=%d", appName, beforeGeneration, app.Generation, approved)
}

func waitForApplicationRolloutsSucceeded(ctx context.Context, c client.Client, name string, clusters ...string) error {
	return wait.PollUntilContextTimeout(ctx, 2*time.Second, 6*time.Minute, true, func(ctx context.Context) (bool, error) {
		var app appsv1alpha1.Application
		if err := c.Get(ctx, types.NamespacedName{Name: name, Namespace: "default"}, &app); err != nil {
			return false, nil
		}
		if app.Spec.RolloutStrategy == nil || app.Spec.RolloutStrategy.Control == nil || app.Spec.RolloutStrategy.Control.ApprovedStep == nil || *app.Spec.RolloutStrategy.Control.ApprovedStep != 1 {
			return false, fmt.Errorf("Application %s approval missing while waiting for rollout success at generation %d", name, app.Generation)
		}
		succeeded := map[string]bool{}
		for _, status := range app.Status.ClustersStatus {
			if status.Rollout != nil && status.Rollout.Phase == appsv1alpha1.RolloutPhaseSucceeded {
				succeeded[status.ClusterName] = true
			}
		}
		for _, cluster := range clusters {
			if !succeeded[cluster] {
				return false, nil
			}
		}
		return true, nil
	})
}

// enableKruiseRolloutAddon enables the kruise-rollout addon on a cluster
func enableKruiseRolloutAddon(ctx context.Context, c client.Client, clusterName string) error {
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var cluster clusterv1alpha1.ManagedCluster
		if err := c.Get(ctx, types.NamespacedName{Name: clusterName}, &cluster); err != nil {
			return err
		}

		for _, addon := range cluster.Spec.Addons {
			if addon.Name == "kruise-rollout" {
				return nil
			}
		}

		cluster.Spec.Addons = append(cluster.Spec.Addons, clusterv1alpha1.ClusterAddon{
			Name:    "kruise-rollout",
			Enabled: true,
		})
		return c.Update(ctx, &cluster)
	})
	if err != nil {
		return fmt.Errorf("enable kruise-rollout addon on cluster %s: %w", clusterName, err)
	}
	return nil
}

func waitKruiseRolloutAddonApplied(ctx context.Context, c client.Client, clusterName string) error {
	return wait.PollUntilContextTimeout(ctx, time.Second, 2*time.Minute, true, func(ctx context.Context) (bool, error) {
		var cluster clusterv1alpha1.ManagedCluster
		if err := c.Get(ctx, types.NamespacedName{Name: clusterName}, &cluster); err != nil {
			return false, err
		}
		for _, addon := range cluster.Status.AddonStatus {
			if addon.Name == "kruise-rollout" && addon.State == "Applied" {
				return true, nil
			}
		}
		return false, nil
	})
}

func waitForKruiseRolloutHealthy(ctx context.Context, c client.Client, name, namespace string) error {
	return wait.PollUntilContextTimeout(ctx, 2*time.Second, 4*time.Minute, true, func(ctx context.Context) (bool, error) {
		rollout := &unstructured.Unstructured{}
		rollout.SetAPIVersion("rollouts.kruise.io/v1beta1")
		rollout.SetKind("Rollout")
		if err := c.Get(ctx, types.NamespacedName{Name: name, Namespace: namespace}, rollout); err != nil {
			if apierrors.IsNotFound(err) {
				return false, nil
			}
			return false, err
		}
		phase, _, err := unstructured.NestedString(rollout.Object, "status", "phase")
		return phase == "Healthy", err
	})
}

func deleteApplicationAndWait(t *testing.T, env *TestEnvironment, name, namespace string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	app := &appsv1alpha1.Application{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace}}
	err := env.Client.Delete(ctx, app)
	if err != nil && !apierrors.IsNotFound(err) {
		require.NoError(t, err, "delete Application %s/%s", namespace, name)
	}
	err = wait.PollUntilContextTimeout(ctx, time.Second, 2*time.Minute, true, func(ctx context.Context) (bool, error) {
		var current appsv1alpha1.Application
		err := env.Client.Get(ctx, types.NamespacedName{Name: name, Namespace: namespace}, &current)
		if apierrors.IsNotFound(err) {
			return true, nil
		}
		return false, err
	})
	require.NoError(t, err, "Application %s/%s should finish finalizer cleanup", namespace, name)
}

func updateApplicationWithRetry(t *testing.T, env *TestEnvironment, name string, mutate func(*appsv1alpha1.Application) error) error {
	t.Helper()
	ctx := env.Context()
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var current appsv1alpha1.Application
		if err := env.Client.Get(ctx, types.NamespacedName{Name: name, Namespace: "default"}, &current); err != nil {
			return err
		}
		if err := mutate(&current); err != nil {
			return err
		}
		return env.Client.Update(ctx, &current)
	})
}

// mustEncodeTemplate encodes a PodTemplateSpec to RawExtension
func mustEncodeTemplate(template *corev1.PodTemplateSpec) runtime.RawExtension {
	data, err := json.Marshal(template)
	if err != nil {
		panic(err)
	}
	return runtime.RawExtension{Raw: data}
}

func int32Ptr(i int32) *int32 {
	return &i
}

func rolloutClusterAffinity(values ...string) *corev1.NodeAffinity {
	return &corev1.NodeAffinity{RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
		NodeSelectorTerms: []corev1.NodeSelectorTerm{{MatchExpressions: []corev1.NodeSelectorRequirement{{
			Key:      "e2e.kumquat.io/rollout-target",
			Operator: corev1.NodeSelectorOpIn,
			Values:   values,
		}}}},
	}}
}

func containerEnvValue(env []corev1.EnvVar, name string) string {
	for _, variable := range env {
		if variable.Name == name {
			return variable.Value
		}
	}
	return ""
}

// Routing is explicit because pinned Kruise requires a network target alongside service.
func blueGreenRoutingConfig() *appsv1alpha1.RolloutProviderConfig {
	return blueGreenRoutingConfigForIngress("test-bg-app-ingress")
}

func blueGreenRoutingConfigForIngress(name string) *appsv1alpha1.RolloutProviderConfig {
	raw, err := json.Marshal([]map[string]interface{}{{"ingress": map[string]string{"name": name}}})
	if err != nil {
		panic(err)
	}
	return &appsv1alpha1.RolloutProviderConfig{Kruise: &appsv1alpha1.KruiseProviderConfig{Patches: []appsv1alpha1.RolloutPatch{{Op: "add", Path: "/spec/strategy/blueGreen/trafficRoutings", Value: &extv1.JSON{Raw: raw}}}}}
}

// This contract test exercises preflight only; it does not claim live provider execution.
func TestKruiseBlueGreenRoutingContract(t *testing.T) {
	app := &appsv1alpha1.Application{ObjectMeta: metav1.ObjectMeta{Name: "test-bg-app", Namespace: "default", UID: "fixture-uid"}, Spec: appsv1alpha1.ApplicationSpec{Workload: appsv1alpha1.WorkloadGVK{APIVersion: "apps/v1", Kind: "Deployment"}, RolloutStrategy: &appsv1alpha1.RolloutStrategy{Provider: appsv1alpha1.RolloutProviderKruise, Type: appsv1alpha1.RolloutTypeBlueGreen, BlueGreen: &appsv1alpha1.BlueGreenStrategy{ActiveService: "test-bg-app-active", PromotionPolicy: appsv1alpha1.PromotionAutomatic}}}}
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "test-bg-app-active", Namespace: app.Namespace, Annotations: map[string]string{rollout.RoutingAuthorizationKey: rollout.RoutingAuthorization(app)}}}
	ingress := &unstructured.Unstructured{}
	ingress.SetAPIVersion("networking.k8s.io/v1")
	ingress.SetKind("Ingress")
	ingress.SetName("test-bg-app-ingress")
	ingress.SetNamespace(app.Namespace)
	ingress.SetAnnotations(map[string]string{rollout.RoutingAuthorizationKey: rollout.RoutingAuthorization(app)})
	target := rollout.Target{Client: fake.NewClientBuilder().WithObjects(svc, ingress).Build(), Cluster: "fixture"}
	called := false
	adapter := &kruise.KruiseAdapter{DryRun: func(_ context.Context, _ client.Client, u *unstructured.Unstructured) error {
		called = true
		rs, found, err := unstructured.NestedSlice(u.Object, "spec", "strategy", "blueGreen", "trafficRoutings")
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, "test-bg-app-active", rs[0].(map[string]interface{})["service"])
		return nil
	}}
	t.Run("UnsupportedNoRoutingRejected", func(t *testing.T) {
		require.ErrorContains(t, adapter.Preflight(context.Background(), app, target), "trafficRoutings")
		require.False(t, called)
	})
	t.Run("SupportedRoutingPatch", func(t *testing.T) {
		app.Spec.RolloutStrategy.ProviderConfig = blueGreenRoutingConfig()
		require.NoError(t, adapter.Preflight(context.Background(), app, target))
		require.True(t, called)
	})
}
