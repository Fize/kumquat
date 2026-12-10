// Domain types for the console, taken from the generated OpenAPI schema.
import type {components} from './schema';

type S = components['schemas'];

export type PublicID = string;
export type Json = Record<string, unknown>;

export type Permission = S['PermissionDTO'];
export type Role = S['RoleDTO'];
export type Module = S['ModuleDTO'];
export type User = S['UserDTO'];
export type Project = S['ProjectDTO'];
export type ProjectConfig = S['ProjectConfig'];
export type Operation = S['Operation'];
export type ClusterAddon = S['ClusterAddon'];
export type AddonStatus = S['AddonStatus'];
export type ClusterAddons = S['ClusterAddonsData'];

export type LabelSelector = S['LabelSelector'];
export type LabelSelectorRequirement = S['LabelSelectorRequirement'];
export type SelectorOperator = LabelSelectorRequirement['operator'];
export type EnvVar = S['EnvironmentVariable'];
export type PodField = NonNullable<S['EnvValueSource']['pod']>;
export type AppConfig = S['Config'];
export type ConfigType = AppConfig['type'];
export type SecretMount = S['SecretMount'];
export type ContainerOverride = S['ContainerOverride'];
export type ConfigOverride = S['ConfigOverride'];
export type Toleration = S['Toleration'];
export type JobAttributes = S['JobAttributes'];
export type Resiliency = S['ResiliencyPolicy'];
export type WorkloadKind = S['WorkloadRef']['kind'];

export type Container = S['Container'];
export type PolicyOverride = S['PolicyOverride'];
export type ResourceList = S['ResourceList'];
export type ResourceRequirements = S['ResourceRequirements'];
export type ClusterAffinity = S['ClusterAffinity'];
export type ClusterSelectorTerm = S['ClusterSelectorTerm'];
export type ClusterSelectorRequirement = S['ClusterSelectorRequirement'];
export type RolloutStrategy = S['RolloutStrategy'];
export type CanaryStep = S['CanaryStep'];
export type ApplicationDesired = S['ApplicationDesired'];
export type WorkspaceConstraints = S['WorkspaceConstraints'];
export type LimitRangeItem = S['LimitRangeItem'];
export type WorkspaceDesired = S['WorkspaceDesired'];
export type Condition = S['Condition'];
export type RolloutProgress = S['RolloutProgress'];
export type ClusterApplicationStatus = S['ClusterApplicationStatus'];
export type ResourceStatus = S['ResourceStatus'];
export type Phase = ResourceStatus['phase'];
export type OperationEvent = S['OperationEvent'];
export type OperationAction = S['OperationAction'];
export type OperationState = S['OperationState'];
export type PermissionInput = S['PermissionInput'];
export type WorkspaceRevision = S['WorkspaceRevision'];
export type ApplicationRevision = S['ApplicationRevision'];
export type Revision = WorkspaceRevision | ApplicationRevision;

export type SyncState = S['ResourceBase']['syncState'];
export type ResourceKind = 'workspace' | 'application' | 'cluster';

interface ResourceBase extends Omit<S['ResourceBase'], 'kind'> {}

export interface ApplicationResource extends ResourceBase {
  kind: 'application';
  desired: {application: ApplicationDesired};
}
export interface WorkspaceResource extends ResourceBase {
  kind: 'workspace';
  desired: {workspace: WorkspaceDesired};
}
// Clusters registered with a kubeconfig (source "api") carry their desired
// endpoint, labels and taints; agent and engine clusters carry desired
// labels and taints only once configured here.
export type ClusterDesired = S['ClusterDesired'];
export type ClusterSource = S['ResourceBase']['source'];
export type ClusterRegistration = S['ClusterRegistration'];
export type ClusterUpdate = S['ClusterUpdate'];
export type Taint = S['Taint'];
export interface ClusterResource extends ResourceBase {
  kind: 'cluster';
  desired: {cluster?: ClusterDesired};
}
export type Resource = ApplicationResource | WorkspaceResource | ClusterResource;

export type Pod = S['Pod'];
export type PodPage = S['PodPage'];
export type PodSource = S['PodSource'];
export type PodPhase = Pod['phase'];
export type PodLog = S['PodLog'];
export type PodEvent = S['PodEvent'];

export interface Page<T> {
  list: T[];
  total: number;
  page: number;
  size: number;
}
export interface Items<T> {
  items: T[];
}

export type UserCreate = S['UserCreate'];
export type UserUpdate = S['UserUpdate'];
export type ModuleCreate = S['ModuleCreate'];
export type ModuleUpdate = S['ModuleUpdate'];
export type ProjectCreate = S['ProjectCreate'];
export type ProjectUpdate = S['ProjectUpdate'];

export interface ApplicationCreate {
  name: string;
  workspaceId: PublicID;
  desired: {application: ApplicationDesired};
}
export interface ApplicationUpdate {
  desired: {application: ApplicationDesired};
}
export interface WorkspaceCreate {
  name: string;
  projectId: PublicID;
  desired: {workspace: WorkspaceDesired};
}
export interface WorkspaceUpdate {
  desired: {workspace: WorkspaceDesired};
}
export type RoleCreate = S['RoleCreate'];
