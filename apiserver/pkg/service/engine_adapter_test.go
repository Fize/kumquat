package service

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/fize/kumquat/apiserver/pkg/dto"
	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	storagev1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
)

func TestApplicationAdapterExplicitAdvancedAndSecretRefRoundTrip(t *testing.T) {
	resources := &dto.ResourceRequirements{Limits: dto.ResourceList{"cpu": "1"}}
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
	if out.Overrides[0].Resources == nil || out.Overrides[0].Resources.Limits["cpu"] != "1" {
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
	in := dto.ApplicationDesired{Workload: dto.WorkloadRef{APIVersion: "apps/v1", Kind: "Deployment"}, Template: dto.PodTemplate{Containers: []dto.Container{{Name: "app", Image: "nginx"}}}, RolloutStrategy: rolloutFromJSON(t, `{"provider":"Kruise","type":"Canary","canary":{"steps":[{"replicas":"20%","pause":{"manual":true}},{"replicas":"100%"}]},"control":{"approvedStep":1},"providerConfig":{"kruise":{"patches":[{"op":"add","path":"/spec/strategy/canary/failureThreshold","value":"20%"}]}}}`)}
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
		in.RolloutStrategy = rolloutFromJSON(t, invalid)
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

// rolloutFromJSON decodes a rollout strategy as the HTTP binding does.
func rolloutFromJSON(t *testing.T, raw string) *dto.RolloutStrategy {
	t.Helper()
	var out dto.RolloutStrategy
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return &out
}

// Every typed field survives Engine and back, so adopting an Engine object
// loses nothing.
func TestApplicationAdapterTypedFieldsRoundTrip(t *testing.T) {
	restarted := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	half := intstr.FromString("50%")
	in := dto.ApplicationDesired{
		Workload: dto.WorkloadRef{APIVersion: "apps/v1", Kind: "Deployment"},
		Template: dto.PodTemplate{Containers: []dto.Container{{Name: "app", Image: "nginx", Resources: &dto.ResourceRequirements{Requests: dto.ResourceList{"cpu": "250m"}, Limits: dto.ResourceList{"memory": "1Gi"}}}}},
		ClusterAffinity: &dto.ClusterAffinity{
			Required:  []dto.ClusterSelectorTerm{{MatchExpressions: []dto.ClusterSelectorRequirement{{Key: "region", Operator: "In", Values: []string{"east", "west"}}}}},
			Preferred: []dto.WeightedClusterSelectorTerm{{Weight: 10, Preference: dto.ClusterSelectorTerm{MatchExpressions: []dto.ClusterSelectorRequirement{{Key: "gpu", Operator: "Exists"}}}}},
		},
		Resiliency:  &dto.ResiliencyPolicy{MaxUnavailable: &half},
		RestartedAt: &restarted,
	}
	spec, err := applicationSpec(in)
	if err != nil {
		t.Fatal(err)
	}
	var template corev1.PodTemplateSpec
	if err := json.Unmarshal(spec.Template.Raw, &template); err != nil {
		t.Fatal(err)
	}
	if template.Annotations[annotationRestartedAt] != "2026-03-04T05:06:07Z" {
		t.Fatalf("restart annotation = %v", template.Annotations)
	}
	if got := template.Spec.Containers[0].Resources.Requests.Cpu().String(); got != "250m" {
		t.Fatalf("cpu request = %s", got)
	}
	out, err := applicationDesired(spec)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(out.ClusterAffinity, in.ClusterAffinity) || !out.RestartedAt.Equal(restarted) || out.Template.Containers[0].Resources.Limits["memory"] != "1Gi" || out.Resiliency.MaxUnavailable.String() != "50%" {
		t.Fatalf("round trip lost data: %+v", out)
	}
}

func TestApplicationAdapterRejectsInvalidTypedFields(t *testing.T) {
	base := func() dto.ApplicationDesired {
		return dto.ApplicationDesired{Workload: dto.WorkloadRef{APIVersion: "apps/v1", Kind: "Deployment"}, Template: dto.PodTemplate{Containers: []dto.Container{{Name: "app", Image: "nginx"}}}}
	}
	cases := map[string]func(*dto.ApplicationDesired){
		"bad quantity": func(d *dto.ApplicationDesired) {
			d.Template.Containers[0].Resources = &dto.ResourceRequirements{Limits: dto.ResourceList{"cpu": "lots"}}
		},
		"bad operator": func(d *dto.ApplicationDesired) {
			d.ClusterAffinity = &dto.ClusterAffinity{Required: []dto.ClusterSelectorTerm{{MatchExpressions: []dto.ClusterSelectorRequirement{{Key: "a", Operator: "Equals"}}}}}
		},
		"empty term": func(d *dto.ApplicationDesired) {
			d.ClusterAffinity = &dto.ClusterAffinity{Required: []dto.ClusterSelectorTerm{{}}}
		},
		"weight out of range": func(d *dto.ApplicationDesired) {
			d.ClusterAffinity = &dto.ClusterAffinity{Preferred: []dto.WeightedClusterSelectorTerm{{Weight: 0, Preference: dto.ClusterSelectorTerm{MatchExpressions: []dto.ClusterSelectorRequirement{{Key: "a", Operator: "Exists"}}}}}}
		},
		"bad override quantity": func(d *dto.ApplicationDesired) {
			d.Overrides = []dto.PolicyOverride{{Resources: &dto.ResourceRequirements{Requests: dto.ResourceList{"memory": "1 GB"}}}}
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			in := base()
			mutate(&in)
			if _, err := applicationSpec(in); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}

func TestWorkspaceConstraintsRoundTripAndValidation(t *testing.T) {
	in := dto.WorkspaceDesired{Namespace: "team", ResourceConstraints: &dto.WorkspaceConstraints{
		Quota:      &dto.WorkspaceQuota{Hard: dto.ResourceList{"cpu": "4", "memory": "8Gi", "pods": "20"}},
		LimitRange: &dto.WorkspaceLimitRange{Limits: []dto.LimitRangeItem{{Type: "Container", Default: dto.ResourceList{"cpu": "500m"}, DefaultRequest: dto.ResourceList{"cpu": "100m"}}}},
	}}
	spec, err := workspaceSpec(in)
	if err != nil {
		t.Fatal(err)
	}
	if got := spec.ResourceConstraints.Quota.Hard.Memory().String(); got != "8Gi" {
		t.Fatalf("memory = %s", got)
	}
	if out := workspaceDesired(spec); !reflect.DeepEqual(out.ResourceConstraints, in.ResourceConstraints) {
		t.Fatalf("round trip = %+v", out.ResourceConstraints)
	}
	in.ResourceConstraints.LimitRange.Limits[0].Type = "Namespace"
	if _, err := workspaceSpec(in); err == nil {
		t.Fatal("unknown limit type accepted")
	}
	in.ResourceConstraints.LimitRange = nil
	in.ResourceConstraints.Quota.Hard["cpu"] = "four"
	if _, err := workspaceSpec(in); err == nil {
		t.Fatal("invalid quantity accepted")
	}
}

func TestClusterCapacitySumsPools(t *testing.T) {
	status := storagev1alpha1.ManagedClusterStatus{
		NodeSummary: []storagev1alpha1.NodeSummary{{TotalNum: 3, ReadyNum: 2}, {TotalNum: 2, ReadyNum: 2}},
		ResourceSummary: []storagev1alpha1.ResourceSummary{
			{Allocatable: corev1.ResourceList{"cpu": resource.MustParse("4"), "memory": resource.MustParse("8Gi")}, Allocated: corev1.ResourceList{"cpu": resource.MustParse("1500m")}},
			{Allocatable: corev1.ResourceList{"cpu": resource.MustParse("2")}, Allocated: corev1.ResourceList{"cpu": resource.MustParse("500m")}, Allocating: corev1.ResourceList{"cpu": resource.MustParse("1")}},
		},
	}
	nodes, resources := clusterCapacity(status)
	if nodes == nil || nodes.Total != 5 || nodes.Ready != 4 {
		t.Fatalf("nodes = %+v", nodes)
	}
	want := []dto.ClusterResourceUsage{{Name: "cpu", Allocatable: "6", Allocated: "2", Allocating: "1"}, {Name: "memory", Allocatable: "8Gi", Allocated: "0"}}
	if !reflect.DeepEqual(resources, want) {
		t.Fatalf("resources = %+v", resources)
	}
}
