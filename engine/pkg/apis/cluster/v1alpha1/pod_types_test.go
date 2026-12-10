package v1alpha1

import (
	"testing"

	"k8s.io/apimachinery/pkg/runtime"
)

func TestClusterPodFieldSelectorsPassTheAPIServer(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	gvk := GroupVersion.WithKind("ClusterPod")
	for _, field := range []string{ClusterPodFieldCluster, ClusterPodFieldNamespace, ClusterPodFieldName, ClusterPodFieldNode, ClusterPodFieldPhase} {
		if _, _, err := scheme.ConvertFieldLabel(gvk, field, "x"); err != nil {
			t.Errorf("%s rejected: %v", field, err)
		}
	}
	if _, _, err := scheme.ConvertFieldLabel(gvk, "spec.schedulerName", "x"); err == nil {
		t.Error("unsupported field accepted")
	}
}
