package application

import (
	"context"
	"testing"
	"time"

	"github.com/rancher/remotedialer"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/fize/kumquat/engine/internal/manager/cluster"
	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	kumlabels "github.com/fize/kumquat/engine/pkg/util/labels"
)

func int32p(v int32) *int32 { return &v }

func configApp(kind string) *appsv1alpha1.Application {
	apiVersion := "apps/v1"
	if kind == "CronJob" || kind == "Job" {
		apiVersion = "batch/v1"
	}
	app := &appsv1alpha1.Application{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default", Finalizers: []string{ApplicationFinalizer}},
		Spec: appsv1alpha1.ApplicationSpec{
			Workload: appsv1alpha1.WorkloadGVK{APIVersion: apiVersion, Kind: kind},
			Template: toRaw(&corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{
				{Name: "app", Image: "nginx", Env: []corev1.EnvVar{{Name: "LOG_LEVEL", Value: "warn"}}},
				{Name: "sidecar", Image: "envoy"},
			}}}),
			Configs: []appsv1alpha1.ApplicationConfig{
				{Name: "runtime", Type: appsv1alpha1.ConfigTypeEnv, Data: map[string]string{"LOG_LEVEL": "info", "PORT": "8080"}},
				{Name: "nginx", Type: appsv1alpha1.ConfigTypeFile, Path: "/etc/nginx", Data: map[string]string{"nginx.conf": "events {}"}, BinaryData: map[string][]byte{"ca.der": {1, 2}}, Containers: []string{"app"}},
				{Name: "scripts", Type: appsv1alpha1.ConfigTypeFile, Mode: int32p(0o755), Data: map[string]string{"entry.sh": "#!/bin/sh"}},
			},
			Secrets: []appsv1alpha1.SecretMount{{Name: "app-tls", Path: "/etc/tls"}},
		},
	}
	if kind == "CronJob" {
		app.Spec.Schedule = "*/5 * * * *"
	}
	ensureTestApplicationIdentity(app)
	return app
}

func prodCluster() *clusterv1alpha1.ManagedCluster {
	return &clusterv1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "prod", Labels: map[string]string{"region": "eu"}}}
}

func renderedPodSpec(t *testing.T, app *appsv1alpha1.Application, cluster *clusterv1alpha1.ManagedCluster) corev1.PodSpec {
	t.Helper()
	cli := fake.NewClientBuilder().WithScheme(setupScheme()).Build()
	u, err := renderWorkload(context.Background(), cli, app, cluster, 0)
	require.NoError(t, err)
	switch app.Spec.Workload.Kind {
	case "CronJob":
		var cj batchv1.CronJob
		require.NoError(t, runtimeFromUnstructured(u.Object, &cj))
		return cj.Spec.JobTemplate.Spec.Template.Spec
	default:
		var d appsv1.Deployment
		require.NoError(t, runtimeFromUnstructured(u.Object, &d))
		return d.Spec.Template.Spec
	}
}

func volumeByName(spec corev1.PodSpec, name string) *corev1.Volume {
	for i := range spec.Volumes {
		if spec.Volumes[i].Name == name {
			return &spec.Volumes[i]
		}
	}
	return nil
}

func TestRenderWorkload_InjectsConfigsSecretsAndClusterName(t *testing.T) {
	app := configApp("Deployment")
	spec := renderedPodSpec(t, app, prodCluster())
	configs, err := renderConfigs(app, nil)
	require.NoError(t, err)
	runtimeCM, nginxCM, scriptsCM := configs[0].ConfigMap.Name, configs[1].ConfigMap.Name, configs[2].ConfigMap.Name

	main, sidecar := spec.Containers[0], spec.Containers[1]
	for _, c := range []corev1.Container{main, sidecar} {
		assert.Equal(t, []corev1.EnvFromSource{{ConfigMapRef: &corev1.ConfigMapEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: runtimeCM}}}}, c.EnvFrom, c.Name)
		assert.Contains(t, c.Env, corev1.EnvVar{Name: ClusterEnv, Value: "prod"}, c.Name)
		assert.Contains(t, c.VolumeMounts, corev1.VolumeMount{Name: "kq-cfg-scripts", MountPath: "/etc/kumquat/scripts/entry.sh", SubPath: "entry.sh", ReadOnly: true}, c.Name)
		assert.Contains(t, c.VolumeMounts, corev1.VolumeMount{Name: secretVolumeName("app-tls"), MountPath: "/etc/tls", ReadOnly: true}, c.Name)
	}
	assert.Contains(t, main.Env, corev1.EnvVar{Name: "LOG_LEVEL", Value: "warn"}, "explicit env stays; it wins over envFrom at runtime")

	// The nginx config is scoped to "app", one subPath mount per key.
	assert.Contains(t, main.VolumeMounts, corev1.VolumeMount{Name: "kq-cfg-nginx", MountPath: "/etc/nginx/nginx.conf", SubPath: "nginx.conf", ReadOnly: true})
	assert.Contains(t, main.VolumeMounts, corev1.VolumeMount{Name: "kq-cfg-nginx", MountPath: "/etc/nginx/ca.der", SubPath: "ca.der", ReadOnly: true})
	for _, m := range sidecar.VolumeMounts {
		assert.NotEqual(t, "kq-cfg-nginx", m.Name, "sidecar is outside the nginx config's containers")
	}

	nginx := volumeByName(spec, "kq-cfg-nginx")
	require.NotNil(t, nginx)
	assert.Equal(t, nginxCM, nginx.ConfigMap.Name)
	assert.Equal(t, int32(0o644), *nginx.ConfigMap.DefaultMode)
	scripts := volumeByName(spec, "kq-cfg-scripts")
	require.NotNil(t, scripts)
	assert.Equal(t, scriptsCM, scripts.ConfigMap.Name)
	assert.Equal(t, int32(0o755), *scripts.ConfigMap.DefaultMode)
	tls := volumeByName(spec, secretVolumeName("app-tls"))
	require.NotNil(t, tls)
	assert.Equal(t, "app-tls", tls.Secret.SecretName)
	assert.Equal(t, int32(0o400), *tls.Secret.DefaultMode)
	assert.Nil(t, tls.Secret.Optional)
}

func TestRenderWorkload_CronJobGetsOverridesAndConfigs(t *testing.T) {
	app := configApp("CronJob")
	app.Spec.Overrides = []appsv1alpha1.PolicyOverride{{
		ClusterSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"region": "eu"}},
		Containers:      []appsv1alpha1.ContainerOverride{{Name: "app", Image: "nginx:eu"}},
	}}
	spec := renderedPodSpec(t, app, prodCluster())
	assert.Equal(t, "nginx:eu", spec.Containers[0].Image, "CronJob pod templates live under jobTemplate")
	assert.NotEmpty(t, spec.Containers[0].EnvFrom)
	assert.NotNil(t, volumeByName(spec, "kq-cfg-nginx"))
}

func TestRenderConfigs_HashFollowsContentAndOverrides(t *testing.T) {
	app := configApp("Deployment")
	base, err := renderConfigs(app, nil)
	require.NoError(t, err)
	again, err := renderConfigs(app, nil)
	require.NoError(t, err)
	assert.Equal(t, base[0].ConfigMap.Name, again[0].ConfigMap.Name, "rendering is deterministic")
	assert.Regexp(t, `^web-runtime-[0-9a-f]{10}$`, base[0].ConfigMap.Name)
	assert.True(t, *base[0].ConfigMap.Immutable)
	assert.Equal(t, "runtime", base[0].ConfigMap.Labels[ConfigLabel])
	assert.Equal(t, "application_test", base[0].ConfigMap.Labels[kumlabels.ApplicationIDKey])

	eu := []appsv1alpha1.PolicyOverride{{Configs: []appsv1alpha1.ConfigOverride{{Name: "runtime", Data: map[string]string{"LOG_LEVEL": "debug"}}}}}
	overridden, err := renderConfigs(app, eu)
	require.NoError(t, err)
	assert.NotEqual(t, base[0].ConfigMap.Name, overridden[0].ConfigMap.Name, "a cluster override changes the hash")
	assert.Equal(t, base[1].ConfigMap.Name, overridden[1].ConfigMap.Name, "other configs keep theirs")
	assert.Equal(t, "8080", overridden[0].ConfigMap.Data["PORT"])
}

func TestRequiredSecrets(t *testing.T) {
	optional := true
	spec := &corev1.PodSpec{
		Volumes: []corev1.Volume{
			{Name: "a", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "tls"}}},
			{Name: "b", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "maybe", Optional: &optional}}},
		},
		Containers: []corev1.Container{{Env: []corev1.EnvVar{
			{Name: "P", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "db"}, Key: "p"}}},
			{Name: "Q", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "opt"}, Key: "q", Optional: &optional}}},
		}}},
	}
	assert.Equal(t, []string{"db", "tls"}, requiredSecrets(spec))
}

// configFixture wires a reconciler to one hub cluster whose client is target.
func configFixture(t *testing.T, app *appsv1alpha1.Application, target client.Client) (*ApplicationReconciler, client.Client) {
	t.Helper()
	scheme := setupScheme()
	cluster0 := prodCluster()
	cluster0.Spec = clusterv1alpha1.ManagedClusterSpec{ConnectionMode: clusterv1alpha1.ClusterConnectionModeHub, APIServer: "https://localhost:6443", SecretRef: &corev1.LocalObjectReference{Name: "creds"}}
	app.Status.Placement.Topology = []appsv1alpha1.ClusterTopology{{Name: cluster0.Name, Replicas: 1}}
	hub := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(app, cluster0, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "kumquat-system"}, Data: map[string][]byte{"token": []byte("t")}}).
		WithStatusSubresource(&appsv1alpha1.Application{}).Build()
	cm := cluster.NewClientManager(hub, remotedialer.New(nil, nil), "kumquat-system")
	cm.ClientCreator = func(*rest.Config, client.Options) (client.Client, error) { return target, nil }
	return &ApplicationReconciler{Client: hub, Scheme: scheme, ClientManager: cm, RolloutCoordinator: newTestCoordinator(cm)}, hub
}

func reconcileApp(r *ApplicationReconciler, app *appsv1alpha1.Application) error {
	_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: app.Name, Namespace: app.Namespace}})
	return err
}

func TestReconcile_MissingSecretKeepsWorkloadOff(t *testing.T) {
	ctx := context.Background()
	app := configApp("Deployment")
	target := fake.NewClientBuilder().WithScheme(setupScheme()).Build()
	r, hub := configFixture(t, app, target)

	err := reconcileApp(r, app)
	require.ErrorContains(t, err, "missing secret app-tls")

	var d appsv1.Deployment
	assert.True(t, client.IgnoreNotFound(target.Get(ctx, types.NamespacedName{Name: "web", Namespace: "default"}, &d)) == nil && d.Name == "", "no workload before its Secret exists")
	var got appsv1alpha1.Application
	require.NoError(t, hub.Get(ctx, client.ObjectKeyFromObject(app), &got))
	require.Len(t, got.Status.ClustersStatus, 1)
	assert.Equal(t, appsv1alpha1.ClusterPhaseFailed, got.Status.ClustersStatus[0].Phase)
	assert.Contains(t, got.Status.ClustersStatus[0].Message, "missing secret app-tls")

	require.NoError(t, target.Create(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "app-tls", Namespace: "default"}}))
	require.NoError(t, reconcileApp(r, app))
	require.NoError(t, target.Get(ctx, types.NamespacedName{Name: "web", Namespace: "default"}, &d))
	var cms corev1.ConfigMapList
	require.NoError(t, target.List(ctx, &cms, client.InNamespace("default")))
	assert.Len(t, cms.Items, 3)
	assert.NotEmpty(t, d.Spec.Template.Spec.Containers[0].EnvFrom)
}

func TestReconcile_ConfigChangeRollsAndCollectsUnusedVersions(t *testing.T) {
	ctx := context.Background()
	app := configApp("Deployment")
	app.Spec.Secrets = nil
	app.Spec.Configs = app.Spec.Configs[:1]
	target := fake.NewClientBuilder().WithScheme(setupScheme()).Build()
	r, hub := configFixture(t, app, target)

	names := []string{}
	for i, level := range []string{"info", "debug", "trace", "error"} {
		var fresh appsv1alpha1.Application
		require.NoError(t, hub.Get(ctx, client.ObjectKeyFromObject(app), &fresh))
		fresh.Spec.Configs[0].Data = map[string]string{"LOG_LEVEL": level}
		require.NoError(t, hub.Update(ctx, &fresh))
		dropWorkload(t, target)
		require.NoError(t, reconcileApp(r, &fresh))

		var d appsv1.Deployment
		require.NoError(t, target.Get(ctx, types.NamespacedName{Name: "web", Namespace: "default"}, &d))
		current := d.Spec.Template.Spec.Containers[0].EnvFrom[0].ConfigMapRef.Name
		names = append(names, current)
		if i == 0 {
			// A pod still running the first version pins it.
			require.NoError(t, target.Create(ctx, &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "old-pod", Namespace: "default", Labels: map[string]string{kumlabels.ApplicationIDKey: "application_test"}},
				Spec:       *d.Spec.Template.Spec.DeepCopy(),
			}))
		}
		// Fake clients stamp no creation time; give each version its own.
		var cm corev1.ConfigMap
		require.NoError(t, target.Get(ctx, types.NamespacedName{Name: current, Namespace: "default"}, &cm))
		cm.CreationTimestamp = metav1.NewTime(time.Unix(int64(1000+i), 0))
		require.NoError(t, target.Update(ctx, &cm))
	}
	require.Len(t, names, 4)
	assert.NotEqual(t, names[0], names[1], "a config change renames the ConfigMap and so rolls the pods")

	// One more reconcile collects with the final timestamps in place.
	dropWorkload(t, target)
	require.NoError(t, reconcileApp(r, app))
	var cms corev1.ConfigMapList
	require.NoError(t, target.List(ctx, &cms, client.InNamespace("default")))
	left := map[string]bool{}
	for _, cm := range cms.Items {
		left[cm.Name] = true
	}
	assert.True(t, left[names[3]], "current version")
	assert.True(t, left[names[2]], "newest superseded version kept for rollback")
	assert.True(t, left[names[0]], "version a pod still reads")
	assert.False(t, left[names[1]], "unused older version collected")
}

func TestReconcileDelete_RemovesConfigs(t *testing.T) {
	ctx := context.Background()
	app := configApp("Deployment")
	app.Spec.Secrets = nil
	target := fake.NewClientBuilder().WithScheme(setupScheme()).Build()
	r, hub := configFixture(t, app, target)
	require.NoError(t, reconcileApp(r, app))

	var fresh appsv1alpha1.Application
	require.NoError(t, hub.Get(ctx, client.ObjectKeyFromObject(app), &fresh))
	require.NotEmpty(t, fresh.Status.AppliedClusters)
	require.NoError(t, hub.Delete(ctx, &fresh))
	require.NoError(t, reconcileApp(r, app))

	var cms corev1.ConfigMapList
	require.NoError(t, target.List(ctx, &cms, client.InNamespace("default")))
	assert.Empty(t, cms.Items)
}

func TestDesiredDeployment_RolloutPathRendersTheSameWorkload(t *testing.T) {
	app := configApp("Deployment")
	app.Spec.Overrides = []appsv1alpha1.PolicyOverride{{Containers: []appsv1alpha1.ContainerOverride{{Name: "app", Image: "nginx:2"}}}}
	cli := fake.NewClientBuilder().WithScheme(setupScheme()).Build()
	d, err := desiredDeployment(context.Background(), app, appsv1alpha1.ClusterTopology{Name: "prod", Replicas: 2}, cli, prodCluster())
	require.NoError(t, err)
	assert.Equal(t, int32(2), *d.Spec.Replicas)
	assert.Equal(t, renderedPodSpec(t, configApp("Deployment"), prodCluster()).Volumes, d.Spec.Template.Spec.Volumes)
	assert.Equal(t, "nginx:2", d.Spec.Template.Spec.Containers[0].Image)
	assert.Contains(t, d.Spec.Template.Spec.Containers[0].Env, corev1.EnvVar{Name: ClusterEnv, Value: "prod"})
}

func runtimeFromUnstructured(obj map[string]interface{}, into interface{}) error {
	return runtime.DefaultUnstructuredConverter.FromUnstructured(obj, into)
}

// dropWorkload lets the fake client, which has no server-side apply, take the
// next reconcile's write as a create.
func dropWorkload(t *testing.T, target client.Client) {
	t.Helper()
	err := target.Delete(context.Background(), &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"}})
	require.NoError(t, client.IgnoreNotFound(err))
}
