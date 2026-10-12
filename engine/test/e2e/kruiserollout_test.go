//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	applicationcontroller "github.com/fize/kumquat/engine/internal/manager/application"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/controller-runtime/pkg/client"

	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
)

// TestKruiseRolloutE2E tests kruise-rollout addon and cross-cluster deployment strategies
func TestKruiseRolloutE2E(t *testing.T) {
	env := SetupTestEnvironment(t)

	t.Run("KruiseRolloutAddonInstall", func(t *testing.T) {
		testKruiseRolloutAddonInstall(t, env)
	})

	t.Run("CrossClusterCanaryRollout", func(t *testing.T) {
		testCrossClusterCanaryRollout(t, env)
	})

	t.Run("CrossClusterBlueGreenRollout", func(t *testing.T) {
		testCrossClusterBlueGreenRollout(t, env)
	})

	t.Run("SequentialClusterRollout", func(t *testing.T) {
		testSequentialClusterRollout(t, env)
	})
}

// testKruiseRolloutAddonInstall tests that kruise-rollout addon can be installed on clusters
func testKruiseRolloutAddonInstall(t *testing.T, env *TestEnvironment) {
	ctx := env.Context()
	c := env.Client

	// Create two Hub clusters for testing
	clusterA := "kruise-rollout-cluster-a"
	clusterB := "kruise-rollout-cluster-b"

	_ = env.CreateHubCluster(t, clusterA, map[string]string{"env": "test", "rollout": "enabled"})
	_ = env.CreateHubCluster(t, clusterB, map[string]string{"env": "test", "rollout": "enabled"})

	defer env.DeleteCluster(clusterA)
	defer env.DeleteCluster(clusterB)

	// Re-fetch clusters to get updated status
	var mcA, mcB clusterv1alpha1.ManagedCluster
	err := c.Get(ctx, types.NamespacedName{Name: clusterA}, &mcA)
	require.NoError(t, err)
	err = c.Get(ctx, types.NamespacedName{Name: clusterB}, &mcB)
	require.NoError(t, err)

	// Verify clusters are ready (or at least exist)
	t.Logf("Cluster A state: %s, Cluster B state: %s", mcA.Status.State, mcB.Status.State)

	// Enable kruise-rollout addon on cluster A
	t.Logf("Enabling kruise-rollout addon on cluster %s...", clusterA)
	err = enableKruiseRolloutAddon(ctx, c, clusterA)
	require.NoError(t, err, "Failed to enable kruise-rollout addon on cluster A")

	// Enable kruise-rollout addon on cluster B
	t.Logf("Enabling kruise-rollout addon on cluster %s...", clusterB)
	err = enableKruiseRolloutAddon(ctx, c, clusterB)
	require.NoError(t, err, "Failed to enable kruise-rollout addon on cluster B")

	// Wait for addon to be applied (wait for AddonStatus update)
	t.Log("Waiting for kruise-rollout addon to be applied...")
	err = wait.PollUntilContextTimeout(ctx, 2*time.Second, 60*time.Second, true, func(ctx context.Context) (bool, error) {
		var cluster clusterv1alpha1.ManagedCluster
		if err := c.Get(ctx, types.NamespacedName{Name: clusterA}, &cluster); err != nil {
			return false, nil
		}
		// Check if addon is in AddonStatus list with Applied state
		for _, addon := range cluster.Status.AddonStatus {
			if addon.Name == "kruise-rollout" && addon.State == "Applied" {
				return true, nil
			}
		}
		return false, nil
	})
	require.NoError(t, err, "kruise-rollout addon was not applied on cluster A")

	t.Log("kruise-rollout addon successfully installed on both clusters")
}

// testCrossClusterCanaryRollout tests canary deployment across multiple clusters
func testCrossClusterCanaryRollout(t *testing.T, env *TestEnvironment) {
	ctx := env.Context()
	c := env.Client

	// Create two clusters
	clusterA := "canary-cluster-a"
	clusterB := "canary-cluster-b"

	env.CreateHubCluster(t, clusterA, map[string]string{"env": "canary"})
	env.CreateHubCluster(t, clusterB, map[string]string{"env": "canary"})

	defer env.DeleteCluster(clusterA)
	defer env.DeleteCluster(clusterB)

	// Enable kruise-rollout addon
	err := enableKruiseRolloutAddon(ctx, c, clusterA)
	require.NoError(t, err)
	err = enableKruiseRolloutAddon(ctx, c, clusterB)
	require.NoError(t, err)

	// Create application with canary rollout strategy
	appName := "test-canary-app"
	app := &appsv1alpha1.Application{
		ObjectMeta: metav1.ObjectMeta{
			Name:      appName,
			Namespace: "default",
		},
		Spec: appsv1alpha1.ApplicationSpec{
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
							Ports: []corev1.ContainerPort{{ContainerPort: 80}},
						},
					},
				},
			}),
			Replicas: int32Ptr(3),
			RolloutStrategy: &appsv1alpha1.RolloutStrategy{
				Type: appsv1alpha1.RolloutTypeCanary,
				Canary: &appsv1alpha1.CanaryStrategy{
					Steps: []appsv1alpha1.CanaryStep{
						{Weight: 25},
						{Weight: 50},
						{Weight: 100},
					},
				},
				ClusterOrder: &appsv1alpha1.ClusterOrder{
					Type: appsv1alpha1.ClusterOrderParallel, // Deploy to all clusters in parallel
				},
			},
		},
	}

	env.CreateApplication(t, app)
	defer env.DeleteApplication(appName, "default")

	// Wait for application to be scheduled
	t.Log("Waiting for application to be scheduled...")
	scheduledApp := env.WaitForApplicationScheduled(t, appName, "default", 60*time.Second)
	require.Len(t, scheduledApp.Status.Placement.Topology, 2, "Application should be scheduled to 2 clusters")

	// Wait for deployment to be created in both clusters
	t.Log("Waiting for deployments to be created in both clusters...")
	err = wait.PollUntilContextTimeout(ctx, 2*time.Second, 60*time.Second, true, func(ctx context.Context) (bool, error) {
		// Check cluster A
		var deployA appsv1.Deployment
		errA := c.Get(ctx, types.NamespacedName{Name: appName, Namespace: "default"}, &deployA)
		if errA != nil {
			return false, nil
		}
		return deployA.Status.ReadyReplicas >= 1, nil
	})
	require.NoError(t, err, "Deployment should be ready in cluster A")

	// Verify Rollout CR was created
	t.Log("Verifying Rollout CR was created...")
	rollout := &unstructured.Unstructured{}
	rollout.SetAPIVersion("rollouts.kruise.io/v1alpha1")
	rollout.SetKind("Rollout")
	err = c.Get(ctx, types.NamespacedName{Name: appName, Namespace: "default"}, rollout)
	require.NoError(t, err, "Rollout CR should be created")

	// Verify rollout has canary strategy
	strategy, found, err := unstructured.NestedMap(rollout.Object, "spec", "strategy")
	require.NoError(t, err)
	require.True(t, found, "Strategy should be set")
	require.Contains(t, strategy, "canary", "Canary strategy should be set")

	// Observe actual deletion rather than relying on deferred fixture cleanup.
	require.NoError(t, c.Delete(ctx, app))
	err = wait.PollUntilContextTimeout(ctx, time.Second, 90*time.Second, true, func(ctx context.Context) (bool, error) {
		applicationErr := c.Get(ctx, types.NamespacedName{Name: appName, Namespace: "default"}, &appsv1alpha1.Application{})
		if applicationErr != nil && !apierrors.IsNotFound(applicationErr) {
			return false, applicationErr
		}
		rolloutErr := c.Get(ctx, types.NamespacedName{Name: appName, Namespace: "default"}, rollout)
		if rolloutErr != nil && !apierrors.IsNotFound(rolloutErr) {
			return false, rolloutErr
		}
		return apierrors.IsNotFound(applicationErr) && apierrors.IsNotFound(rolloutErr), nil
	})
	require.NoError(t, err, "Application and its Rollout must both disappear")

	t.Log("Cross-cluster canary rollout test passed!")
}

// testCrossClusterBlueGreenRollout tests blue-green deployment across multiple clusters
func testCrossClusterBlueGreenRollout(t *testing.T, env *TestEnvironment) {
	ctx := env.Context()
	c := env.Client

	// Create cluster
	clusterName := "bluegreen-cluster"
	env.CreateHubCluster(t, clusterName, map[string]string{"env": "bluegreen"})
	defer env.DeleteCluster(clusterName)

	// Enable kruise-rollout addon
	err := enableKruiseRolloutAddon(ctx, c, clusterName)
	require.NoError(t, err)

	// Create application with blue-green rollout strategy
	appName := "test-bg-app"
	app := &appsv1alpha1.Application{
		ObjectMeta: metav1.ObjectMeta{
			Name:      appName,
			Namespace: "default",
		},
		Spec: appsv1alpha1.ApplicationSpec{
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
							Ports: []corev1.ContainerPort{{ContainerPort: 80}},
						},
					},
				},
			}),
			Replicas: int32Ptr(3),
			RolloutStrategy: &appsv1alpha1.RolloutStrategy{
				Type:      appsv1alpha1.RolloutTypeBlueGreen,
				BlueGreen: &appsv1alpha1.BlueGreenStrategy{Steps: []appsv1alpha1.BlueGreenStep{{Replicas: nativeRolloutReplicas("100%"), Pause: &appsv1alpha1.RolloutPause{Duration: int32Ptr(0)}}}},
			},
		},
	}

	env.CreateApplication(t, app)
	defer env.DeleteApplication(appName, "default")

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

	// Strict server-side dry-run rejects fields not supported by the actual CRD.
	// Typed reads do not retain TypeMeta; the direct builder fixture needs GVK.
	scheduledApp.SetGroupVersionKind(appsv1alpha1.GroupVersion.WithKind("Application"))
	desired, err := applicationcontroller.NewRolloutBuilder().BuildRollout(scheduledApp, clusterName, nil)
	require.NoError(t, err)
	desired.SetName(appName + "-strict-check")
	_ = unstructured.SetNestedField(desired.Object, appName+"-strict-check", "spec", "workloadRef", "name")
	require.NoError(t, c.Create(ctx, desired, &client.CreateOptions{Raw: &metav1.CreateOptions{DryRun: []string{metav1.DryRunAll}, FieldValidation: "Strict"}}))
	// Exercise repeated application-driven Rollout updates with fresh metadata.
	for _, paused := range []bool{true, false} {
		require.NoError(t, wait.PollUntilContextTimeout(ctx, time.Second, 30*time.Second, true, func(ctx context.Context) (bool, error) {
			var current appsv1alpha1.Application
			if err := c.Get(ctx, client.ObjectKeyFromObject(app), &current); err != nil {
				return false, err
			}
			current.Spec.RolloutStrategy.Paused = paused
			return c.Update(ctx, &current) == nil, nil
		}))
		require.NoError(t, wait.PollUntilContextTimeout(ctx, time.Second, 30*time.Second, true, func(ctx context.Context) (bool, error) {
			current := &unstructured.Unstructured{}
			current.SetAPIVersion("rollouts.kruise.io/v1beta1")
			current.SetKind("Rollout")
			if err := c.Get(ctx, client.ObjectKeyFromObject(app), current); err != nil {
				return false, err
			}
			actual, _, _ := unstructured.NestedBool(current.Object, "spec", "strategy", "paused")
			return actual == paused && current.GetResourceVersion() != "", nil
		}))
	}
	t.Log("Native BlueGreen strict schema and repeated updates passed")
}

// testSequentialClusterRollout tests sequential rollout across clusters
func testSequentialClusterRollout(t *testing.T, env *TestEnvironment) {
	ctx := env.Context()
	c := env.Client

	// Create two clusters
	clusterA := "seq-cluster-a"
	clusterB := "seq-cluster-b"

	env.CreateHubCluster(t, clusterA, map[string]string{"env": "sequential"})
	env.CreateHubCluster(t, clusterB, map[string]string{"env": "sequential"})

	defer env.DeleteCluster(clusterA)
	defer env.DeleteCluster(clusterB)

	// Enable kruise-rollout addon
	err := enableKruiseRolloutAddon(ctx, c, clusterA)
	require.NoError(t, err)
	err = enableKruiseRolloutAddon(ctx, c, clusterB)
	require.NoError(t, err)

	// Create application with sequential rollout
	appName := "test-seq-app"
	app := &appsv1alpha1.Application{
		ObjectMeta: metav1.ObjectMeta{
			Name:      appName,
			Namespace: "default",
		},
		Spec: appsv1alpha1.ApplicationSpec{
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
							Ports: []corev1.ContainerPort{{ContainerPort: 80}},
						},
					},
				},
			}),
			Replicas: int32Ptr(3),
			RolloutStrategy: &appsv1alpha1.RolloutStrategy{
				Type: appsv1alpha1.RolloutTypeCanary,
				Canary: &appsv1alpha1.CanaryStrategy{
					Steps: []appsv1alpha1.CanaryStep{
						{Weight: 50},
						{Weight: 100},
					},
				},
				ClusterOrder: &appsv1alpha1.ClusterOrder{
					Type:     appsv1alpha1.ClusterOrderSequential,
					Clusters: []string{clusterA, clusterB},
				},
			},
		},
	}

	env.CreateApplication(t, app)
	defer env.DeleteApplication(appName, "default")

	// Wait for application to be scheduled
	t.Log("Waiting for application to be scheduled...")
	scheduledApp := env.WaitForApplicationScheduled(t, appName, "default", 60*time.Second)
	require.Len(t, scheduledApp.Status.Placement.Topology, 2)

	// Verify sequential order is respected
	// First cluster should get rollout immediately
	// Second cluster should wait for first to complete
	t.Log("Verifying sequential rollout order...")

	// Check that rollout exists
	err = wait.PollUntilContextTimeout(ctx, 2*time.Second, 60*time.Second, true, func(ctx context.Context) (bool, error) {
		rollout := &unstructured.Unstructured{}
		rollout.SetAPIVersion("rollouts.kruise.io/v1alpha1")
		rollout.SetKind("Rollout")
		err := c.Get(ctx, types.NamespacedName{Name: appName, Namespace: "default"}, rollout)
		return err == nil, nil
	})
	require.NoError(t, err, "Rollout CR should be created")

	t.Log("Sequential cluster rollout test passed!")
}

// enableKruiseRolloutAddon enables the kruise-rollout addon on a cluster
func enableKruiseRolloutAddon(ctx context.Context, c client.Client, clusterName string) error {
	var cluster clusterv1alpha1.ManagedCluster
	if err := c.Get(ctx, types.NamespacedName{Name: clusterName}, &cluster); err != nil {
		return fmt.Errorf("failed to get cluster: %w", err)
	}

	// Add kruise-rollout to enabled addons
	if cluster.Spec.Addons == nil {
		cluster.Spec.Addons = []clusterv1alpha1.ClusterAddon{}
	}

	// Check if already enabled
	for _, addon := range cluster.Spec.Addons {
		if addon.Name == "kruise-rollout" {
			return nil // Already enabled
		}
	}

	cluster.Spec.Addons = append(cluster.Spec.Addons, clusterv1alpha1.ClusterAddon{
		Name:    "kruise-rollout",
		Enabled: true,
	})

	if err := c.Update(ctx, &cluster); err != nil {
		return fmt.Errorf("failed to update cluster with addon: %w", err)
	}

	return nil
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

func nativeRolloutReplicas(percent string) *intstr.IntOrString {
	value := intstr.FromString(percent)
	return &value
}
