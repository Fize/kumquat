package constants

const (
	AnnotationCredentialsCA          = "cluster.kumquat.io/credentials-ca"
	AnnotationCredentialsToken       = "cluster.kumquat.io/credentials-token"
	AnnotationAPIServerURL           = "cluster.kumquat.io/apiserver-url"
	AnnotationCredentialsCert        = "cluster.kumquat.io/credentials-cert"
	AnnotationCredentialsKey         = "cluster.kumquat.io/credentials-key"
	AnnotationCredentialsHash        = "cluster.kumquat.io/credentials-hash"
	AnnotationCredentialsAppliedHash = "cluster.kumquat.io/credentials-applied-hash"
	LabelRegistrationSource          = "kumquat.io/registration-source"
	RegistrationSourceAgent          = "agent"
	// RegistrationSourceAPI marks remote Hub clusters registered through the
	// Kumquat API with user-supplied credentials.
	RegistrationSourceAPI = "api"

	// AgentGroupPrefix prefixes the Hub authentication group of an Edge
	// agent's bootstrap token; the cluster name completes it.
	AgentGroupPrefix = "system:bootstrappers:engine-agent:"

	DefaultNamespace           = "kumquat-system"
	DefaultAPIServerURL        = "https://kubernetes.default.svc:443"
	DefaultKubeSystemNamespace = "kube-system"
)
