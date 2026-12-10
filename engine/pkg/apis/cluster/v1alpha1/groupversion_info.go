// +kubebuilder:object:generate=true
// +groupName=cluster.kumquat.io
package v1alpha1

import (
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var (
	// GroupVersion is group version used to register these objects
	GroupVersion = schema.GroupVersion{Group: "cluster.kumquat.io", Version: "v1alpha1"}

	// SchemeBuilder is used to add go types to the GroupVersionKind scheme
	SchemeBuilder = runtime.NewSchemeBuilder(addKnownTypes)

	// AddToScheme adds the types in this group-version to the given scheme.
	AddToScheme = SchemeBuilder.AddToScheme
)

// Resource takes an unqualified resource and returns a Group qualified GroupResource
func Resource(resource string) schema.GroupResource {
	return GroupVersion.WithResource(resource).GroupResource()
}

func addKnownTypes(scheme *runtime.Scheme) error {
	scheme.AddKnownTypes(GroupVersion,
		&Cluster{},
		&ClusterList{},
		&ClusterPod{},
		&ClusterPodList{},
		&ClusterPodLog{},
		&ClusterPodEvents{},
	)
	metav1.AddToGroupVersion(scheme, GroupVersion)
	// The API server checks field selectors against this list before the
	// storage sees them; only metadata.name and metadata.namespace pass
	// without it.
	return scheme.AddFieldLabelConversionFunc(GroupVersion.WithKind("ClusterPod"), func(label, value string) (string, string, error) {
		switch label {
		case ClusterPodFieldCluster, ClusterPodFieldNamespace, ClusterPodFieldName, ClusterPodFieldNode, ClusterPodFieldPhase:
			return label, value, nil
		}
		return "", "", fmt.Errorf("field label %q is not supported for ClusterPod", label)
	})
}
