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

	// ClusterProtectionFinalizer holds a ManagedCluster's deletion until it
	// is safe: a Hub cluster must host no applications and keep no workspace
	// namespaces; an Edge cluster's agent must be stopped (not Ready).
	ClusterProtectionFinalizer = "storage.kumquat.io/cluster-protection"
	// ConditionDeletionBlocked explains, on a deleting ManagedCluster, what
	// its deletion still waits for.
	ConditionDeletionBlocked = "DeletionBlocked"
	// ConditionScheduled says whether an application is placed on clusters;
	// when it is not, its message lists why each cluster was ruled out.
	ConditionScheduled = "Scheduled"

	// WorkspaceCleanupFinalizer holds a Workspace's deletion until its
	// namespaces are removed from the member clusters.
	WorkspaceCleanupFinalizer = "workspace.kumquat.io/cleanup"
	// AnnotationWorkspaceCreated marks a member-cluster namespace that a
	// workspace created, naming the workspace. Only such namespaces are
	// deleted with the workspace; a namespace that already existed keeps
	// running and only loses the quota and limits the workspace added.
	AnnotationWorkspaceCreated = "workspace.kumquat.io/created-by"

	DefaultNamespace           = "kumquat-system"
	DefaultAPIServerURL        = "https://kubernetes.default.svc:443"
	DefaultKubeSystemNamespace = "kube-system"
)
