package cluster

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	admissionv1 "k8s.io/api/admission/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	"github.com/fize/kumquat/engine/pkg/constants"
)

// AdoptionGuardPath serves the agent adoption guard on the manager's webhook
// server.
const AdoptionGuardPath = "/validate-storage-kumquat-io-v1alpha1-managedcluster-adoption"

// agentAnnotations are the annotations an agent writes on its ManagedCluster:
// the credentials it publishes for the manager to consume.
var agentAnnotations = map[string]bool{
	constants.AnnotationCredentialsCA:    true,
	constants.AnnotationCredentialsToken: true,
	constants.AnnotationAPIServerURL:     true,
	constants.AnnotationCredentialsCert:  true,
	constants.AnnotationCredentialsKey:   true,
	constants.AnnotationCredentialsHash:  true,
}

// agentLabels are the labels an agent writes on its ManagedCluster.
var agentLabels = map[string]bool{constants.LabelRegistrationSource: true}

// AdoptionGuard confines an Edge agent to what it writes on its own
// ManagedCluster: its credential annotations and its registration-source
// label. An agent needs update access there to publish credentials, and RBAC
// cannot restrict fields, so this admission check rejects any other agent
// change: the spec (adoption, connection mode, and the secretRef, apiServer,
// taints and addons the manager acts on), other labels, which select
// clusters for workspaces and placement, other annotations, and finalizers.
// An agent registers an unadopted Edge cluster with an otherwise empty spec.
// Requests from any other identity are allowed.
//
// The webhook configuration only sends agent requests here (matchConditions),
// and never status updates, so heartbeats and all other clients are
// unaffected; the identity check below repeats that filter.
type AdoptionGuard struct {
	Decoder admission.Decoder
}

func (g *AdoptionGuard) Handle(_ context.Context, req admission.Request) admission.Response {
	if !isAgent(req.UserInfo.Groups) || req.SubResource != "" ||
		(req.Operation != admissionv1.Create && req.Operation != admissionv1.Update) {
		return admission.Allowed("")
	}
	var cluster clusterv1alpha1.ManagedCluster
	if err := g.Decoder.Decode(req, &cluster); err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	// On CREATE the agent starts from an empty object.
	var old clusterv1alpha1.ManagedCluster
	if req.Operation == admissionv1.Create {
		old.Spec.ConnectionMode = clusterv1alpha1.ClusterConnectionModeEdge
	} else if err := g.Decoder.DecodeRaw(req.OldObject, &old); err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	if !equality.Semantic.DeepEqual(cluster.Spec, old.Spec) {
		if req.Operation == admissionv1.Create {
			return admission.Denied("an agent can only register an unadopted Edge cluster with no other spec; an administrator adopts and configures it")
		}
		return admission.Denied("an agent cannot change its cluster's spec; an administrator adopts and configures the cluster")
	}
	if source, ok := cluster.Labels[constants.LabelRegistrationSource]; ok &&
		source != constants.RegistrationSourceAgent && source != old.Labels[constants.LabelRegistrationSource] {
		return admission.Denied(fmt.Sprintf("an agent can only mark its cluster as %s-registered", constants.RegistrationSourceAgent))
	}
	if key, ok := foreignChange(cluster.Labels, old.Labels, agentLabels); !ok {
		return admission.Denied(fmt.Sprintf("an agent cannot change label %q", key))
	}
	if key, ok := foreignChange(cluster.Annotations, old.Annotations, agentAnnotations); !ok {
		return admission.Denied(fmt.Sprintf("an agent cannot change annotation %q", key))
	}
	if !equality.Semantic.DeepEqual(cluster.Finalizers, old.Finalizers) {
		return admission.Denied("an agent cannot change finalizers")
	}
	return admission.Allowed("")
}

// foreignChange reports the first key outside allowed whose value differs
// between the two maps; ok is false when there is one.
func foreignChange(updated, old map[string]string, allowed map[string]bool) (key string, ok bool) {
	for _, m := range []map[string]string{updated, old} {
		for k := range m {
			if allowed[k] {
				continue
			}
			newValue, inNew := updated[k]
			oldValue, inOld := old[k]
			if inNew != inOld || newValue != oldValue {
				return k, false
			}
		}
	}
	return "", true
}

func isAgent(groups []string) bool {
	for _, group := range groups {
		if strings.HasPrefix(group, constants.AgentGroupPrefix) {
			return true
		}
	}
	return false
}
