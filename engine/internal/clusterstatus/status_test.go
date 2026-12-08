package clusterstatus

import (
	"context"
	"errors"
	"testing"

	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func node(name, cpu string, ready bool) *corev1.Node {
	status := corev1.ConditionFalse
	if ready {
		status = corev1.ConditionTrue
	}
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Status: corev1.NodeStatus{
			Allocatable: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(cpu)},
			Conditions:  []corev1.NodeCondition{{Type: corev1.NodeReady, Status: status}},
		},
	}
}

func pod(name string, phase corev1.PodPhase, cpu string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{
			Name:      "c",
			Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(cpu)}},
		}}},
		Status: corev1.PodStatus{Phase: phase},
	}
}

func scheme() *runtime.Scheme {
	s := runtime.NewScheme()
	_ = corev1.AddToScheme(s)
	return s
}

func TestCollectSumsNodesAndActivePodRequests(t *testing.T) {
	reader := fake.NewClientBuilder().WithScheme(scheme()).WithObjects(
		node("a", "4", true), node("b", "2", false),
		pod("running", corev1.PodRunning, "500m"),
		pod("pending", corev1.PodPending, "250m"),
		pod("done", corev1.PodSucceeded, "8"),
	).Build()
	got, err := Collect(context.Background(), reader)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Nodes) != 1 || got.Nodes[0].TotalNum != 2 || got.Nodes[0].ReadyNum != 1 {
		t.Fatalf("nodes = %+v", got.Nodes)
	}
	if len(got.Resources) != 1 {
		t.Fatalf("resources = %+v", got.Resources)
	}
	allocatable, allocated := got.Resources[0].Allocatable[corev1.ResourceCPU], got.Resources[0].Allocated[corev1.ResourceCPU]
	if allocatable.String() != "6" || allocated.String() != "750m" {
		t.Fatalf("cpu allocatable=%s allocated=%s", allocatable.String(), allocated.String())
	}
}

func TestCollectWithoutNodesKeepsPreviousResources(t *testing.T) {
	got, err := Collect(context.Background(), fake.NewClientBuilder().WithScheme(scheme()).Build())
	if err != nil {
		t.Fatal(err)
	}
	previous := []clusterv1alpha1.ResourceSummary{{Name: "default"}}
	status := clusterv1alpha1.ManagedClusterStatus{ResourceSummary: previous, KubernetesVersion: "v1.29.2"}
	got.Apply(&status)
	if len(status.ResourceSummary) != 1 || status.KubernetesVersion != "v1.29.2" {
		t.Fatalf("status = %+v", status)
	}
	if len(status.NodeSummary) != 1 || status.NodeSummary[0].TotalNum != 0 {
		t.Fatalf("node summary = %+v", status.NodeSummary)
	}
}

func TestCollectReportsListFailures(t *testing.T) {
	reader := fake.NewClientBuilder().WithScheme(scheme()).WithInterceptorFuncs(interceptor.Funcs{
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
			return errors.New("forbidden")
		},
	}).Build()
	if _, err := Collect(context.Background(), reader); err == nil {
		t.Fatal("list failure was not reported")
	}
}
