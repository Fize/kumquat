// Package bootstraptoken names the Hub bootstrap token that authenticates an
// Edge cluster's agent. charts/manager/scripts/create-bootstrap-secrets.sh
// creates it with the same naming.
package bootstraptoken

import (
	"crypto/sha256"
	"fmt"

	bootstraputil "k8s.io/cluster-bootstrap/token/util"
)

// ClusterAnnotation records, on the token Secret, the cluster the token was
// issued for.
const ClusterAnnotation = "cluster.kumquat.io/bootstrap-cluster-name"

// Namespace holds bootstrap token Secrets.
const Namespace = "kube-system"

// ID is the token ID of a cluster's agent: the first six hex digits of the
// SHA-256 of the cluster name.
func ID(clusterName string) string {
	sum := sha256.Sum256([]byte(clusterName))
	return fmt.Sprintf("%x", sum)[:6]
}

// SecretName is the name of the Secret holding a cluster's agent token.
func SecretName(clusterName string) string {
	return bootstraputil.BootstrapTokenSecretName(ID(clusterName))
}
