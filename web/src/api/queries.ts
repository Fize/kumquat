import {useState} from 'react';
import {keepPreviousData, QueryClient, useMutation, useQuery, useQueryClient} from '@tanstack/react-query';
import {endpoints, type OperationFilter, type Paging} from './endpoints';
import {newIdempotencyKey, RequestError} from './client';
import type {Operation, Page, PodPage, PublicID, Revision} from './types';

export const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 5_000,
      retry: (count, error) => {
        const status = (error as RequestError).status ?? 0;
        return count < 2 && (status === 0 || status >= 500);
      },
      refetchOnWindowFocus: true,
    },
  },
});

// Query keys are grouped by API resource so a write invalidates every view
// of that resource with one prefix.
export const keys = {
  me: ['me'] as const,
  users: ['users'] as const,
  roles: ['roles'] as const,
  modules: ['modules'] as const,
  projects: ['projects'] as const,
  workspaces: ['workspaces'] as const,
  applications: ['applications'] as const,
  clusters: ['clusters'] as const,
  operations: ['operations'] as const,
};

const LIVE = 10_000;

export const useMe = (enabled: boolean) =>
  useQuery({queryKey: keys.me, queryFn: endpoints.getCurrentUser, enabled, retry: false});

export const useUsers = (paging: Paging, enabled = true) =>
  useQuery({queryKey: [...keys.users, 'list', paging], queryFn: () => endpoints.listUsers(paging), enabled});
export const useUser = (id: PublicID | undefined) =>
  useQuery({queryKey: [...keys.users, id], queryFn: () => endpoints.getUser(id!), enabled: !!id});

export const useRoles = (enabled = true) => useQuery({queryKey: [...keys.roles, 'list'], queryFn: endpoints.listRoles, enabled});
export const useRole = (id: PublicID | undefined) =>
  useQuery({queryKey: [...keys.roles, id], queryFn: () => endpoints.getRole(id!), enabled: !!id});
export const useRolePermissions = (id: PublicID | undefined) =>
  useQuery({
    queryKey: [...keys.roles, id, 'permissions'],
    queryFn: () => endpoints.getRolePermissions(id!),
    enabled: !!id,
  });

export const useModules = (enabled = true) =>
  useQuery({queryKey: [...keys.modules, 'tree'], queryFn: endpoints.listModules, enabled});
export const useModule = (id: PublicID | undefined) =>
  useQuery({queryKey: [...keys.modules, id], queryFn: () => endpoints.getModule(id!), enabled: !!id});
export const useModuleChildren = (id: PublicID | undefined) =>
  useQuery({
    queryKey: [...keys.modules, id, 'children'],
    queryFn: () => endpoints.listModuleChildren(id!),
    enabled: !!id,
  });

export const useProjects = (paging: Paging, moduleId?: PublicID, enabled = true) =>
  useQuery({
    queryKey: [...keys.projects, 'list', moduleId ?? '', paging],
    queryFn: () => (moduleId ? endpoints.listProjectsByModule(moduleId, paging) : endpoints.listProjects(paging)),
    enabled,
  });
export const useProject = (id: PublicID | undefined, enabled = true) =>
  useQuery({queryKey: [...keys.projects, id], queryFn: () => endpoints.getProject(id!), enabled: enabled && !!id});

// useAllProjects pages through the full project list for selectors.
export const useAllProjects = (enabled = true) =>
  useQuery({
    queryKey: [...keys.projects, 'all'],
    enabled,
    queryFn: async () => {
      const all = [];
      for (let page = 1; ; page++) {
        const result = await endpoints.listProjects({page, size: 100});
        all.push(...result.list);
        if (all.length >= result.total || result.list.length === 0) return all;
      }
    },
  });

export const useWorkspaces = (enabled = true) =>
  useQuery({
    queryKey: [...keys.workspaces, 'list'],
    queryFn: async () => (await endpoints.listWorkspaces()).items,
    enabled,
    refetchInterval: LIVE,
  });
export const useWorkspace = (id: PublicID | undefined) =>
  useQuery({
    queryKey: [...keys.workspaces, id],
    queryFn: () => endpoints.getWorkspace(id!),
    enabled: !!id,
    refetchInterval: LIVE,
  });

export const useApplications = (enabled = true) =>
  useQuery({
    queryKey: [...keys.applications, 'list'],
    queryFn: async () => (await endpoints.listApplications()).items,
    enabled,
    refetchInterval: LIVE,
  });
export const useApplication = (id: PublicID | undefined) =>
  useQuery({
    queryKey: [...keys.applications, id],
    queryFn: () => endpoints.getApplication(id!),
    enabled: !!id,
    refetchInterval: LIVE,
  });

export const useClusters = (enabled = true) =>
  useQuery({
    queryKey: [...keys.clusters, 'list'],
    queryFn: async () => (await endpoints.listClusters()).items,
    enabled,
    refetchInterval: LIVE,
  });
export const useCluster = (id: PublicID | undefined) =>
  useQuery({
    queryKey: [...keys.clusters, id],
    queryFn: () => endpoints.getCluster(id!),
    enabled: !!id,
    refetchInterval: LIVE,
  });
export const useClusterAddons = (id: PublicID | undefined) =>
  useQuery({
    queryKey: [...keys.clusters, id, 'addons'],
    queryFn: () => endpoints.getClusterAddons(id!),
    enabled: !!id,
  });

export const useOperations = (filter: OperationFilter, enabled = true) =>
  useQuery({
    queryKey: [...keys.operations, 'list', filter],
    queryFn: () => endpoints.listOperations(filter),
    enabled,
    refetchInterval: 5_000,
  });

export const useRevisions = (kind: 'application' | 'workspace', id: PublicID, paging: Paging) =>
  useQuery({
    queryKey: [...(kind === 'application' ? keys.applications : keys.workspaces), id, 'revisions', paging],
    queryFn: (): Promise<Page<Revision>> =>
      kind === 'application' ? endpoints.listApplicationRevisions(id, paging) : endpoints.listWorkspaceRevisions(id, paging),
  });

// usePods polls one page of pods. The previous page stays on screen while
// a changed filter or page loads.
export const usePods = (key: readonly unknown[], fetch: () => Promise<PodPage>, enabled = true) =>
  useQuery({queryKey: key, queryFn: fetch, enabled, refetchInterval: LIVE, placeholderData: keepPreviousData});

const terminal = (op?: Operation) => op?.state === 'succeeded' || op?.state === 'failed';
export const isTerminal = terminal;

export const useOperation = (id: PublicID | undefined) =>
  useQuery({
    queryKey: [...keys.operations, id],
    queryFn: () => endpoints.getOperation(id!),
    enabled: !!id,
    refetchInterval: (query) => (terminal(query.state.data) ? false : 1_500),
  });

// useSave wraps a synchronous write (users, modules, projects, addons):
// invalidate the affected resources on success.
export function useSave<V, R>(fn: (vars: V) => Promise<R>, invalidate: readonly (readonly string[])[], onSuccess?: (result: R) => void) {
  const client = useQueryClient();
  return useMutation<R, RequestError, V>({
    mutationFn: fn,
    onSuccess: async (result) => {
      await Promise.all(invalidate.map((queryKey) => client.invalidateQueries({queryKey})));
      onSuccess?.(result);
    },
  });
}

// useSubmit wraps an asynchronous resource write that returns 202 with an
// Operation. The idempotency key is created per attempt and kept when the
// outcome is uncertain, so "retry" can never apply the change twice.
export function useSubmit<V>(
  fn: (vars: V, key: string) => Promise<Operation>,
  options: {invalidate: readonly (readonly string[])[]; onAccepted?: (op: Operation) => void},
) {
  const client = useQueryClient();
  const [pending, setPending] = useState<{vars: V; key: string} | null>(null);
  const mutation = useMutation<Operation, RequestError, {vars: V; key: string}>({
    mutationFn: ({vars, key}) => fn(vars, key),
    onSuccess: async (op) => {
      setPending(null);
      await Promise.all(
        [...options.invalidate, keys.operations].map((queryKey) => client.invalidateQueries({queryKey})),
      );
      options.onAccepted?.(op);
    },
    onError: (error, attempt) => setPending(error.uncertain ? attempt : null),
  });
  return {
    submit: (vars: V) => {
      if (pending || mutation.isPending) return;
      mutation.mutate({vars, key: newIdempotencyKey()});
    },
    retry: () => pending && mutation.mutate(pending),
    discard: () => {
      setPending(null);
      mutation.reset();
    },
    isPending: mutation.isPending,
    error: mutation.error,
    uncertain: !!pending,
  };
}
