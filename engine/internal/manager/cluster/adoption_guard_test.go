package cluster

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	admissionv1 "k8s.io/api/admission/v1"
	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	"github.com/fize/kumquat/engine/pkg/constants"
)

const agentGroup = "system:bootstrappers:engine-agent:edge"

func edgeCluster(adopted bool, mode clusterv1alpha1.ClusterConnectionMode, annotations map[string]string) *clusterv1alpha1.ManagedCluster {
	return &clusterv1alpha1.ManagedCluster{
		TypeMeta:   metav1.TypeMeta{APIVersion: clusterv1alpha1.GroupVersion.String(), Kind: "ManagedCluster"},
		ObjectMeta: metav1.ObjectMeta{Name: "edge", Annotations: annotations},
		Spec:       clusterv1alpha1.ManagedClusterSpec{ConnectionMode: mode, Adopted: adopted},
	}
}

// registered is what an agent creates: an unadopted Edge cluster carrying its
// credentials and source label.
func registered() *clusterv1alpha1.ManagedCluster {
	c := edgeCluster(false, clusterv1alpha1.ClusterConnectionModeEdge, map[string]string{
		constants.AnnotationCredentialsCA:    "ca",
		constants.AnnotationCredentialsToken: "token",
		constants.AnnotationAPIServerURL:     "https://kubernetes.default.svc",
		constants.AnnotationCredentialsHash:  "a",
	})
	c.Labels = map[string]string{constants.LabelRegistrationSource: constants.RegistrationSourceAgent}
	return c
}

func withSpec(c *clusterv1alpha1.ManagedCluster, mutate func(*clusterv1alpha1.ManagedClusterSpec)) *clusterv1alpha1.ManagedCluster {
	mutate(&c.Spec)
	return c
}

func withLabels(c *clusterv1alpha1.ManagedCluster, labels map[string]string) *clusterv1alpha1.ManagedCluster {
	if c.Labels == nil {
		c.Labels = map[string]string{}
	}
	for k, v := range labels {
		c.Labels[k] = v
	}
	return c
}

func withFinalizers(c *clusterv1alpha1.ManagedCluster, finalizers ...string) *clusterv1alpha1.ManagedCluster {
	c.Finalizers = finalizers
	return c
}

func admissionRequest(t *testing.T, op admissionv1.Operation, groups []string, subResource string, obj, old *clusterv1alpha1.ManagedCluster) admission.Request {
	t.Helper()
	raw := func(o *clusterv1alpha1.ManagedCluster) runtime.RawExtension {
		if o == nil {
			return runtime.RawExtension{}
		}
		data, err := json.Marshal(o)
		require.NoError(t, err)
		return runtime.RawExtension{Raw: data}
	}
	return admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
		Operation:   op,
		SubResource: subResource,
		UserInfo:    authenticationv1.UserInfo{Username: "system:bootstrap:abc123", Groups: groups},
		Object:      raw(obj),
		OldObject:   raw(old),
	}}
}

func TestAdoptionGuard(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, clusterv1alpha1.AddToScheme(scheme))
	guard := &AdoptionGuard{Decoder: admission.NewDecoder(scheme)}
	edge := clusterv1alpha1.ClusterConnectionModeEdge
	hub := clusterv1alpha1.ClusterConnectionModeHub
	agent := []string{"system:bootstrappers", agentGroup, "system:authenticated"}
	admin := []string{"system:masters", "system:authenticated"}

	cases := []struct {
		name    string
		req     admission.Request
		allowed bool
	}{
		{"agent registers an Edge cluster", admissionRequest(t, admissionv1.Create, agent, "", edgeCluster(false, edge, nil), nil), true},
		{"agent registers itself adopted", admissionRequest(t, admissionv1.Create, agent, "", edgeCluster(true, edge, nil), nil), false},
		{"agent registers a Hub cluster", admissionRequest(t, admissionv1.Create, agent, "", edgeCluster(false, hub, nil), nil), false},
		{"agent publishes credentials", admissionRequest(t, admissionv1.Update, agent, "", edgeCluster(false, edge, map[string]string{"cluster.kumquat.io/credentials-hash": "b"}), edgeCluster(false, edge, nil)), true},
		{"agent of an adopted cluster publishes credentials", admissionRequest(t, admissionv1.Update, agent, "", edgeCluster(true, edge, map[string]string{"cluster.kumquat.io/credentials-hash": "b"}), edgeCluster(true, edge, nil)), true},
		{"agent adopts its cluster", admissionRequest(t, admissionv1.Update, agent, "", edgeCluster(true, edge, nil), edgeCluster(false, edge, nil)), false},
		{"agent drops its adoption", admissionRequest(t, admissionv1.Update, agent, "", edgeCluster(false, edge, nil), edgeCluster(true, edge, nil)), false},
		{"agent switches to Hub mode", admissionRequest(t, admissionv1.Update, agent, "", edgeCluster(false, hub, nil), edgeCluster(false, edge, nil)), false},
		{"agent heartbeat on status", admissionRequest(t, admissionv1.Update, agent, "status", edgeCluster(true, edge, nil), edgeCluster(false, edge, nil)), true},
		{"administrator adopts the cluster", admissionRequest(t, admissionv1.Update, admin, "", edgeCluster(true, edge, nil), edgeCluster(false, edge, nil)), true},
		{"administrator creates an adopted cluster", admissionRequest(t, admissionv1.Create, admin, "", edgeCluster(true, edge, nil), nil), true},
		{"agent deletes its cluster", admissionRequest(t, admissionv1.Delete, agent, "", nil, edgeCluster(false, edge, nil)), true},
		{"agent registers with its credentials and source label", admissionRequest(t, admissionv1.Create, agent, "", registered(), nil), true},
		{"agent registers with a secretRef", admissionRequest(t, admissionv1.Create, agent, "", withSpec(edgeCluster(false, edge, nil), func(s *clusterv1alpha1.ManagedClusterSpec) {
			s.SecretRef = &corev1.LocalObjectReference{Name: "other-cluster-credentials"}
		}), nil), false},
		{"agent registers with a selector label", admissionRequest(t, admissionv1.Create, agent, "", withLabels(registered(), map[string]string{"env": "prod"}), nil), false},
		{"agent registers as API-registered", admissionRequest(t, admissionv1.Create, agent, "", withLabels(edgeCluster(false, edge, nil), map[string]string{constants.LabelRegistrationSource: constants.RegistrationSourceAPI}), nil), false},
		{"agent marks an Engine-declared cluster as agent-registered", admissionRequest(t, admissionv1.Update, agent, "",
			withLabels(edgeCluster(true, edge, nil), map[string]string{constants.LabelRegistrationSource: constants.RegistrationSourceAgent}),
			withLabels(edgeCluster(true, edge, nil), map[string]string{constants.LabelRegistrationSource: "engine"})), true},
		{"agent points its secretRef at another cluster's credentials", admissionRequest(t, admissionv1.Update, agent, "",
			withSpec(edgeCluster(true, edge, nil), func(s *clusterv1alpha1.ManagedClusterSpec) {
				s.SecretRef = &corev1.LocalObjectReference{Name: "other-cluster-credentials"}
			}),
			withSpec(edgeCluster(true, edge, nil), func(s *clusterv1alpha1.ManagedClusterSpec) {
				s.SecretRef = &corev1.LocalObjectReference{Name: "edge-credentials"}
			})), false},
		{"agent changes its apiServer", admissionRequest(t, admissionv1.Update, agent, "",
			withSpec(edgeCluster(true, edge, nil), func(s *clusterv1alpha1.ManagedClusterSpec) { s.APIServer = "https://10.0.0.1:6443" }),
			edgeCluster(true, edge, nil)), false},
		{"agent removes its taints", admissionRequest(t, admissionv1.Update, agent, "",
			edgeCluster(true, edge, nil),
			withSpec(edgeCluster(true, edge, nil), func(s *clusterv1alpha1.ManagedClusterSpec) {
				s.Taints = []corev1.Taint{{Key: "maintenance", Effect: corev1.TaintEffectNoSchedule}}
			})), false},
		{"agent enables an addon", admissionRequest(t, admissionv1.Update, agent, "",
			withSpec(edgeCluster(true, edge, nil), func(s *clusterv1alpha1.ManagedClusterSpec) {
				s.Addons = []clusterv1alpha1.ClusterAddon{{Name: "mcs", Enabled: true}}
			}),
			edgeCluster(true, edge, nil)), false},
		{"agent adds a selector label", admissionRequest(t, admissionv1.Update, agent, "",
			withLabels(edgeCluster(true, edge, nil), map[string]string{"env": "prod"}), edgeCluster(true, edge, nil)), false},
		{"agent removes an administrator's label", admissionRequest(t, admissionv1.Update, agent, "",
			edgeCluster(true, edge, nil), withLabels(edgeCluster(true, edge, nil), map[string]string{"env": "prod"})), false},
		{"agent sets the applied-credentials annotation", admissionRequest(t, admissionv1.Update, agent, "",
			edgeCluster(true, edge, map[string]string{constants.AnnotationCredentialsAppliedHash: "b"}), edgeCluster(true, edge, nil)), false},
		{"agent adds a finalizer", admissionRequest(t, admissionv1.Update, agent, "",
			withFinalizers(edgeCluster(true, edge, nil), "agent/keep"), edgeCluster(true, edge, nil)), false},
		{"administrator configures the cluster", admissionRequest(t, admissionv1.Update, admin, "",
			withLabels(withSpec(edgeCluster(true, edge, nil), func(s *clusterv1alpha1.ManagedClusterSpec) {
				s.Taints = []corev1.Taint{{Key: "maintenance", Effect: corev1.TaintEffectNoSchedule}}
			}), map[string]string{"env": "prod"}),
			edgeCluster(true, edge, nil)), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := guard.Handle(context.Background(), tc.req)
			assert.Equal(t, tc.allowed, resp.Allowed, "result: %+v", resp.Result)
		})
	}
}
