package overrides

import (
	"testing"

	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func appWith(overrides ...appsv1alpha1.PolicyOverride) *appsv1alpha1.Application {
	return &appsv1alpha1.Application{Spec: appsv1alpha1.ApplicationSpec{Overrides: overrides}}
}

func twoContainers() *corev1.PodSpec {
	return &corev1.PodSpec{Containers: []corev1.Container{
		{Name: "main", Image: "nginx:latest", Env: []corev1.EnvVar{{Name: "FOO", Value: "BAR"}}},
		{Name: "sidecar", Image: "envoy:1"},
	}}
}

func TestMatching(t *testing.T) {
	app := appWith(
		appsv1alpha1.PolicyOverride{ClusterSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"env": "prod"}}},
		appsv1alpha1.PolicyOverride{},
	)
	matching, err := Matching(app, map[string]string{"env": "dev"})
	require.NoError(t, err)
	assert.Len(t, matching, 1, "an override without selector matches every cluster")

	matching, err = Matching(app, map[string]string{"env": "prod"})
	require.NoError(t, err)
	assert.Len(t, matching, 2)
}

func TestApplyContainers_TargetsContainersByName(t *testing.T) {
	spec := twoContainers()
	cpu := resource.MustParse("500m")
	err := ApplyContainers(spec, []appsv1alpha1.PolicyOverride{{Containers: []appsv1alpha1.ContainerOverride{
		{Name: "sidecar", Image: "envoy:2", Command: []string{"/envoy"}, Args: []string{"-c", "x"},
			Resources: &corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: cpu}}},
		{Name: "main", Env: []corev1.EnvVar{{Name: "FOO", Value: "NEW"}, {Name: "BAZ", Value: "QUX"}}},
	}}})
	require.NoError(t, err)

	assert.Equal(t, "nginx:latest", spec.Containers[0].Image, "main image untouched")
	assert.Equal(t, []corev1.EnvVar{{Name: "FOO", Value: "NEW"}, {Name: "BAZ", Value: "QUX"}}, spec.Containers[0].Env)
	assert.Equal(t, "envoy:2", spec.Containers[1].Image)
	assert.Equal(t, []string{"/envoy"}, spec.Containers[1].Command)
	assert.Equal(t, []string{"-c", "x"}, spec.Containers[1].Args)
	assert.Equal(t, "500m", spec.Containers[1].Resources.Requests.Cpu().String())
}

func TestApplyContainers_LaterOverrideWins(t *testing.T) {
	spec := twoContainers()
	err := ApplyContainers(spec, []appsv1alpha1.PolicyOverride{
		{Containers: []appsv1alpha1.ContainerOverride{{Name: "main", Image: "a"}}},
		{Containers: []appsv1alpha1.ContainerOverride{{Name: "main", Image: "b"}}},
	})
	require.NoError(t, err)
	assert.Equal(t, "b", spec.Containers[0].Image)
}

func TestApplyContainers_UnknownContainer(t *testing.T) {
	err := ApplyContainers(twoContainers(), []appsv1alpha1.PolicyOverride{{Containers: []appsv1alpha1.ContainerOverride{{Name: "ghost", Image: "x"}}}})
	assert.ErrorContains(t, err, `unknown container "ghost"`)
}

func TestMergeEnv_DoesNotAliasInput(t *testing.T) {
	current := []corev1.EnvVar{{Name: "A", Value: "1"}}
	out := MergeEnv(current, []corev1.EnvVar{{Name: "A", Value: "2"}})
	assert.Equal(t, "1", current[0].Value)
	assert.Equal(t, "2", out[0].Value)
}

func TestConfigs_MergesKeysOfMatchingOverrides(t *testing.T) {
	app := appWith(
		appsv1alpha1.PolicyOverride{Configs: []appsv1alpha1.ConfigOverride{{Name: "runtime", Data: map[string]string{"LOG_LEVEL": "debug", "EXTRA": "1"}}}},
		appsv1alpha1.PolicyOverride{Configs: []appsv1alpha1.ConfigOverride{{Name: "certs", BinaryData: map[string][]byte{"ca.der": {1}}}}},
	)
	app.Spec.Configs = []appsv1alpha1.ApplicationConfig{
		{Name: "runtime", Type: appsv1alpha1.ConfigTypeEnv, Data: map[string]string{"LOG_LEVEL": "info", "PORT": "8080"}},
		{Name: "certs", Type: appsv1alpha1.ConfigTypeFile},
	}
	configs, err := Configs(app, app.Spec.Overrides)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"LOG_LEVEL": "debug", "PORT": "8080", "EXTRA": "1"}, configs[0].Data)
	assert.Equal(t, map[string][]byte{"ca.der": {1}}, configs[1].BinaryData)
	assert.Equal(t, "info", app.Spec.Configs[0].Data["LOG_LEVEL"], "the application spec is not mutated")
}

func TestConfigs_UnknownConfig(t *testing.T) {
	app := appWith(appsv1alpha1.PolicyOverride{Configs: []appsv1alpha1.ConfigOverride{{Name: "ghost"}}})
	_, err := Configs(app, app.Spec.Overrides)
	assert.ErrorContains(t, err, `unknown config "ghost"`)
}
