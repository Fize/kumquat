package service

import (
	"encoding/json"
	"testing"

	"github.com/fize/kumquat/apiserver/pkg/dto"
	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

func TestApplicationAdapterExplicitAdvancedAndSecretRefRoundTrip(t *testing.T) {
	resources := json.RawMessage(`{"limits":{"cpu":"1"}}`)
	in := dto.ApplicationDesired{
		Workload:           dto.WorkloadRef{APIVersion: "apps/v1", Kind: "Deployment"},
		Selector:           &dto.LabelSelector{MatchLabels: map[string]string{"tier": "api"}},
		Template:           dto.PodTemplate{Labels: map[string]string{"app": "demo"}, Containers: []dto.Container{{Name: "app", Image: "nginx", Env: []dto.EnvironmentVariable{{Name: "MAIN_TOKEN", ValueFrom: &dto.SecretKeyRef{SecretName: "main", Key: "token"}}}}}},
		ClusterTolerations: []dto.Toleration{{Key: "dedicated", Operator: "Equal", Value: "api", Effect: "NoSchedule"}},
		Overrides:          []dto.PolicyOverride{{ClusterSelector: &dto.LabelSelector{MatchLabels: map[string]string{"region": "east"}}, Image: "nginx:2", Env: []dto.EnvironmentVariable{{Name: "OVERRIDE_TOKEN", ValueFrom: &dto.SecretKeyRef{SecretName: "override", Key: "token", Optional: true}}}, Resources: resources, Command: []string{"run"}, Args: []string{"--safe"}}},
	}
	spec, err := applicationSpec(in)
	if err != nil {
		t.Fatal(err)
	}
	out, err := applicationDesired(spec)
	if err != nil {
		t.Fatal(err)
	}
	rebuilt, err := applicationSpec(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(rebuilt.Overrides) != 1 || rebuilt.Overrides[0].Env[0].ValueFrom == nil || rebuilt.Overrides[0].Env[0].ValueFrom.SecretKeyRef == nil || rebuilt.Overrides[0].Env[0].ValueFrom.SecretKeyRef.Name != "override" {
		t.Fatalf("override mapping=%#v", rebuilt.Overrides)
	}
	if out.Template.Containers[0].Env[0].ValueFrom == nil || out.Template.Containers[0].Env[0].ValueFrom.SecretName != "main" {
		t.Fatalf("main env mapping=%#v", out.Template.Containers[0].Env)
	}
	if string(out.Overrides[0].Resources) == "" {
		t.Fatal("resources were lost")
	}
}

func TestApplicationAdapterRejectsUnsupportedTemplateAndInlineOverride(t *testing.T) {
	template := corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "nginx", VolumeMounts: []corev1.VolumeMount{{Name: "data", MountPath: "/data"}}}}, Volumes: []corev1.Volume{{Name: "data"}}}}
	raw, _ := json.Marshal(template)
	if _, err := applicationDesired(appsv1alpha1.ApplicationSpec{Workload: appsv1alpha1.WorkloadGVK{APIVersion: "apps/v1", Kind: "Deployment"}, Template: runtime.RawExtension{Raw: raw}}); err == nil {
		t.Fatal("unsupported template was silently truncated")
	}
	supported := corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "nginx"}}}}
	raw, _ = json.Marshal(supported)
	spec := appsv1alpha1.ApplicationSpec{Workload: appsv1alpha1.WorkloadGVK{APIVersion: "apps/v1", Kind: "Deployment"}, Template: runtime.RawExtension{Raw: raw}, Overrides: []appsv1alpha1.PolicyOverride{{ClusterSelector: &metav1.LabelSelector{}, Env: []corev1.EnvVar{{Name: "TOKEN", Value: "secret"}}}}}
	if _, err := applicationDesired(spec); err == nil {
		t.Fatal("inline override was accepted")
	}
}

func TestProviderNeutralRolloutAdapterStrictRoundTrip(t *testing.T) {
	in := dto.ApplicationDesired{Workload: dto.WorkloadRef{APIVersion: "apps/v1", Kind: "Deployment"}, Template: dto.PodTemplate{Containers: []dto.Container{{Name: "app", Image: "nginx"}}}, RolloutStrategy: json.RawMessage(`{"provider":"Kruise","type":"Canary","canary":{"steps":[{"replicas":"20%","pause":{"manual":true}},{"replicas":"100%"}]},"control":{"approvedStep":1},"providerConfig":{"kruise":{"patches":[{"op":"add","path":"/spec/strategy/canary/failureThreshold","value":"20%"}]}}}`)}
	spec, err := applicationSpec(in)
	if err != nil {
		t.Fatal(err)
	}
	out, err := applicationDesired(spec)
	if err != nil {
		t.Fatal(err)
	}
	again, err := applicationSpec(out)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(spec.RolloutStrategy)
	b, _ := json.Marshal(again.RolloutStrategy)
	if string(a) != string(b) {
		t.Fatalf("roundtrip differs: %s / %s", a, b)
	}
	for _, invalid := range []string{`{"type":"Canary","canary":{"steps":[{"replicas":1}]}}`, `{"provider":"Kumquat","type":"ABTest"}`, `{"provider":"Kruise","type":"Canary","canary":{"steps":[{"weight":20}]}}`, `{"provider":"Kruise","type":"BlueGreen","blueGreen":{"activeService":"active","promotionPolicy":"Automatic","scaleDownDelaySeconds":0}}`, `{"provider":"Kruise","type":"Canary","canary":{"steps":[{"replicas":1}]},"providerConfig":{"kruise":{"patches":[{"op":"replace","path":"/metadata/name","value":"other"}]}}}`} {
		in.RolloutStrategy = json.RawMessage(invalid)
		if _, err = applicationSpec(in); err == nil {
			t.Fatalf("invalid accepted: %s", invalid)
		}
	}
}

// Kubernetes stores the raw template re-serialized with sorted keys, so the
// drift check must not compare bytes; otherwise every application is
// "repaired" on each reconcile tick.
func TestApplicationSpecEqualIgnoresTemplateSerialization(t *testing.T) {
	replicas := int32(3)
	expected, err := applicationSpec(dto.ApplicationDesired{
		Workload: dto.WorkloadRef{APIVersion: "apps/v1", Kind: "Deployment"},
		Replicas: &replicas,
		Template: dto.PodTemplate{Containers: []dto.Container{{Name: "app", Image: "nginx:1.27-alpine"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	live := expected
	live.Template = runtime.RawExtension{Raw: []byte(`{"metadata":{"creationTimestamp":null},"spec":{"containers":[{"image":"nginx:1.27-alpine","name":"app","resources":{}}]}}`)}
	if string(live.Template.Raw) == string(expected.Template.Raw) {
		t.Fatal("test needs differently serialized templates")
	}
	equal, err := applicationSpecEqual(live, expected)
	if err != nil || !equal {
		t.Fatalf("semantically equal specs reported as drifted: equal=%v err=%v", equal, err)
	}

	changed := expected
	changed.Template = runtime.RawExtension{Raw: []byte(`{"spec":{"containers":[{"image":"nginx:1.28","name":"app"}]}}`)}
	if equal, _ := applicationSpecEqual(changed, expected); equal {
		t.Fatal("image change not detected")
	}
	more := int32(4)
	scaled := live
	scaled.Replicas = &more
	if equal, _ := applicationSpecEqual(scaled, expected); equal {
		t.Fatal("replica change not detected")
	}
}
