package cluster

import (
	"context"
	"reflect"
	"testing"

	"github.com/fize/kumquat/engine/internal/clusterstatus"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func fullPod() *corev1.Pod {
	cpu := resource.MustParse("250m")
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: "web-1", Namespace: "shop",
			Labels:          map[string]string{"app": "web", "kumquat.io/application-id": "application_1"},
			Annotations:     map[string]string{lastAppliedAnnotation: `{"big":"json"}`, "keep": "me"},
			ManagedFields:   []metav1.ManagedFieldsEntry{{Manager: "kubelet"}},
			OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "web-abc"}},
		},
		Spec: corev1.PodSpec{
			NodeName: "node-a",
			Volumes: []corev1.Volume{{Name: "cfg", VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "web-cfg-1"}}}}},
			Tolerations: []corev1.Toleration{{Key: "dedicated"}},
			Containers: []corev1.Container{{
				Name: "app", Image: "nginx:1", Command: []string{"nginx"},
				Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: cpu}, Limits: corev1.ResourceList{corev1.ResourceCPU: cpu}},
				EnvFrom:   []corev1.EnvFromSource{{ConfigMapRef: &corev1.ConfigMapEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "web-env-1"}}}},
				Env: []corev1.EnvVar{
					{Name: "LITERAL", Value: "x"},
					{Name: "FROM_CM", ValueFrom: &corev1.EnvVarSource{ConfigMapKeyRef: &corev1.ConfigMapKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "web-key-1"}, Key: "k"}}},
				},
				ReadinessProbe: &corev1.Probe{},
				VolumeMounts:   []corev1.VolumeMount{{Name: "cfg", MountPath: "/etc/cfg"}},
			}},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning, PodIP: "10.0.0.1",
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
			ContainerStatuses: []corev1.ContainerStatus{{
				Name: "app", Ready: true, RestartCount: 3, ImageID: "sha256:abc",
				State:                corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
				LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "OOMKilled"}},
			}},
		},
	}
}

func TestSlimCachedKeepsWhatEngineReads(t *testing.T) {
	out, err := slimCached(fullPod())
	if err != nil {
		t.Fatal(err)
	}
	pod := out.(*corev1.Pod)

	if pod.ManagedFields != nil || pod.Annotations[lastAppliedAnnotation] != "" || pod.Annotations["keep"] != "me" {
		t.Errorf("metadata not slimmed as expected: %+v", pod.ObjectMeta)
	}
	if !reflect.DeepEqual(pod.Labels, fullPod().Labels) || len(pod.OwnerReferences) != 1 {
		t.Errorf("labels or owners lost")
	}
	if pod.Spec.NodeName != "node-a" || len(pod.Spec.Volumes) != 1 || pod.Spec.Tolerations != nil {
		t.Errorf("spec = %+v", pod.Spec)
	}
	c := pod.Spec.Containers[0]
	if c.Name != "app" || c.Image != "nginx:1" || c.Command != nil || c.ReadinessProbe != nil || c.VolumeMounts != nil || c.Resources.Limits != nil {
		t.Errorf("container = %+v", c)
	}
	if c.Resources.Requests.Cpu().String() != "250m" {
		t.Errorf("requests lost: %v", c.Resources.Requests)
	}
	if len(c.EnvFrom) != 1 || len(c.Env) != 1 || c.Env[0].ValueFrom.ConfigMapKeyRef.Name != "web-key-1" {
		t.Errorf("ConfigMap references lost: envFrom=%v env=%v", c.EnvFrom, c.Env)
	}
	s := pod.Status
	if s.Phase != corev1.PodRunning || s.PodIP != "10.0.0.1" || len(s.Conditions) != 1 {
		t.Errorf("status = %+v", s)
	}
	cs := s.ContainerStatuses[0]
	if !cs.Ready || cs.RestartCount != 3 || cs.State.Running == nil || cs.ImageID != "" || cs.LastTerminationState.Terminated != nil {
		t.Errorf("container status = %+v", cs)
	}

	// The cluster heartbeat still sums the requests of slimmed pods.
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-a"}, Status: corev1.NodeStatus{Allocatable: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("4")}}}
	status, err := clusterstatus.Collect(context.Background(), fake.NewClientBuilder().WithObjects(node, pod).Build())
	if err != nil {
		t.Fatal(err)
	}
	if got := status.Resources[0].Allocated.Cpu().String(); got != "250m" {
		t.Errorf("allocated cpu = %s, want 250m", got)
	}
}

func TestSlimCachedStripsManagedFieldsOfOtherObjects(t *testing.T) {
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "x", ManagedFields: []metav1.ManagedFieldsEntry{{Manager: "m"}},
		Annotations: map[string]string{lastAppliedAnnotation: "{}"}}}
	out, err := slimCached(cm)
	if err != nil {
		t.Fatal(err)
	}
	got := out.(*corev1.ConfigMap)
	if got.ManagedFields != nil {
		t.Error("managedFields kept")
	}
	if got.Annotations[lastAppliedAnnotation] == "" {
		t.Error("only pods drop the last-applied annotation; Engine may write other objects back")
	}
}
