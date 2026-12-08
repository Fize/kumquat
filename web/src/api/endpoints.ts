// One function per OpenAPI operationId. tests/api-coverage.test.cjs checks
// that every operationId in apiserver/openapi/openapi.yaml appears here and
// is called from a feature module.
import {request} from './client';
import type {
  ApplicationCreate,
  ApplicationResource,
  ApplicationUpdate,
  ClusterAddon,
  ClusterAddons,
  ClusterRegistration,
  ClusterResource,
  ClusterUpdate,
  Items,
  Module,
  ModuleCreate,
  ModuleUpdate,
  Operation,
  Page,
  Permission,
  Project,
  ProjectCreate,
  ProjectUpdate,
  PublicID,
  Role,
  User,
  UserCreate,
  UserUpdate,
  WorkspaceCreate,
  WorkspaceResource,
  WorkspaceUpdate,
} from './types';

export interface Paging {
  page?: number;
  size?: number;
}

const path = (...parts: string[]) => '/' + parts.map(encodeURIComponent).join('/');
const idem = (key: string) => ({'Idempotency-Key': key});

export const endpoints = {
  // auth
  login: (username: string, password: string) =>
    request<{token: string; user: User}>({method: 'POST', url: '/auth/login', data: {username, password}}),
  getCurrentUser: () => request<User>({url: '/auth/me'}),
  changePassword: (oldPassword: string, newPassword: string) =>
    request<null>({method: 'PUT', url: '/auth/change-password', data: {oldPassword, newPassword}}),

  // users
  listUsers: (paging: Paging) => request<Page<User>>({url: '/users', params: paging}),
  getUser: (id: PublicID) => request<User>({url: path('users', id)}),
  createUser: (body: UserCreate) => request<User>({method: 'POST', url: '/users', data: body}),
  updateUser: (id: PublicID, body: UserUpdate) => request<User>({method: 'PUT', url: path('users', id), data: body}),
  deleteUser: (id: PublicID) => request<null>({method: 'DELETE', url: path('users', id)}),

  // roles
  listRoles: () => request<Role[]>({url: '/roles'}),
  getRole: (id: PublicID) => request<Role>({url: path('roles', id)}),
  getRolePermissions: (id: PublicID) =>
    request<{permissions: Permission[]}>({url: path('roles', id, 'permissions')}),

  // modules
  listModules: () => request<Module[]>({url: '/modules'}),
  getModule: (id: PublicID) => request<Module>({url: path('modules', id)}),
  listModuleChildren: (id: PublicID) => request<Module[]>({url: path('modules', id, 'children')}),
  createModule: (body: ModuleCreate) => request<Module>({method: 'POST', url: '/modules', data: body}),
  updateModule: (id: PublicID, body: ModuleUpdate) =>
    request<Module>({method: 'PUT', url: path('modules', id), data: body}),
  deleteModule: (id: PublicID) => request<null>({method: 'DELETE', url: path('modules', id)}),

  // projects
  listProjects: (paging: Paging) => request<Page<Project>>({url: '/projects', params: paging}),
  listProjectsByModule: (moduleId: PublicID, paging: Paging) =>
    request<Page<Project>>({url: path('projects', 'module', moduleId), params: paging}),
  getProject: (id: PublicID) => request<Project>({url: path('projects', id)}),
  createProject: (body: ProjectCreate) => request<Project>({method: 'POST', url: '/projects', data: body}),
  updateProject: (id: PublicID, body: ProjectUpdate) =>
    request<Project>({method: 'PUT', url: path('projects', id), data: body}),
  deleteProject: (id: PublicID) => request<null>({method: 'DELETE', url: path('projects', id)}),

  // workspaces
  listWorkspaces: () => request<Items<WorkspaceResource>>({url: '/workspaces'}),
  getWorkspace: (id: PublicID) => request<WorkspaceResource>({url: path('workspaces', id)}),
  createWorkspace: (body: WorkspaceCreate, key: string) =>
    request<Operation>({method: 'POST', url: '/workspaces', data: body, headers: idem(key)}),
  updateWorkspace: (id: PublicID, body: WorkspaceUpdate, key: string) =>
    request<Operation>({method: 'PUT', url: path('workspaces', id), data: body, headers: idem(key)}),
  deleteWorkspace: (id: PublicID, key: string) =>
    request<Operation>({method: 'DELETE', url: path('workspaces', id), headers: idem(key)}),
  adoptExistingWorkspace: (id: PublicID, projectId: PublicID, key: string) =>
    request<Operation>({
      method: 'POST',
      url: path('workspaces', id, 'adopt-existing'),
      data: {projectId},
      headers: idem(key),
    }),

  // applications
  listApplications: () => request<Items<ApplicationResource>>({url: '/applications'}),
  getApplication: (id: PublicID) => request<ApplicationResource>({url: path('applications', id)}),
  createApplication: (body: ApplicationCreate, key: string) =>
    request<Operation>({method: 'POST', url: '/applications', data: body, headers: idem(key)}),
  updateApplication: (id: PublicID, body: ApplicationUpdate, key: string) =>
    request<Operation>({method: 'PUT', url: path('applications', id), data: body, headers: idem(key)}),
  deleteApplication: (id: PublicID, key: string) =>
    request<Operation>({method: 'DELETE', url: path('applications', id), headers: idem(key)}),
  adoptExistingApplication: (id: PublicID, workspaceId: PublicID, key: string) =>
    request<Operation>({
      method: 'POST',
      url: path('applications', id, 'adopt-existing'),
      data: {workspaceId},
      headers: idem(key),
    }),

  // clusters
  listClusters: () => request<Items<ClusterResource>>({url: '/clusters'}),
  getCluster: (id: PublicID) => request<ClusterResource>({url: path('clusters', id)}),
  registerCluster: (body: ClusterRegistration, key: string) =>
    request<Operation>({method: 'POST', url: '/clusters', data: body, headers: idem(key)}),
  updateCluster: (id: PublicID, body: ClusterUpdate, key: string) =>
    request<Operation>({method: 'PUT', url: path('clusters', id), data: body, headers: idem(key)}),
  unregisterCluster: (id: PublicID, key: string) =>
    request<Operation>({method: 'DELETE', url: path('clusters', id), headers: idem(key)}),
  adoptCluster: (id: PublicID, key: string) =>
    request<Operation>({method: 'POST', url: path('clusters', id, 'adopt'), headers: idem(key)}),
  getClusterAddons: (id: PublicID) => request<ClusterAddons>({url: path('clusters', id, 'addons')}),
  updateClusterAddons: (id: PublicID, addons: ClusterAddon[]) =>
    request<ClusterAddons>({method: 'PUT', url: path('clusters', id, 'addons'), data: {addons}}),

  // operations
  listOperations: (filter: Paging & {resourceId?: PublicID}) =>
    request<Page<Operation>>({url: '/operations', params: filter}),
  getOperation: (id: PublicID) => request<Operation>({url: path('operations', id)}),
};

export type OperationId = keyof typeof endpoints;
