// Domain types for the console. Leaf shapes come from the generated OpenAPI
// schema; free-form objects (`type: object` in the contract) are widened to
// records because the generator renders them as `Record<string, never>`.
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
export type Toleration = S['Toleration'];
export type JobAttributes = S['JobAttributes'];
export type Resiliency = S['ResiliencyPolicy'];
export type WorkloadKind = S['WorkloadRef']['kind'];

export interface Container extends Omit<S['Container'], never> {}

export interface PolicyOverride extends Omit<S['PolicyOverride'], 'resources'> {
  resources?: Json;
}

export interface ApplicationDesired
  extends Omit<S['ApplicationDesired'], 'clusterAffinity' | 'rolloutStrategy' | 'overrides'> {
  clusterAffinity?: Json;
  rolloutStrategy?: Json;
  overrides?: PolicyOverride[];
}

export interface WorkspaceDesired extends Omit<S['WorkspaceDesired'], 'resourceConstraints'> {
  resourceConstraints?: Json;
}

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
