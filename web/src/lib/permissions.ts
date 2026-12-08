// Authorization mirrors the API: a role's permission table of
// resource × action rules, `*` wildcards, and deny overriding allow.
// The console never decides by role name, except for adopting existing
// Kubernetes objects, which the API restricts to administrators.
import type {Permission, User} from '../api/types';

// Deletes are authorized as 'write' by the API.
export type Action = 'read' | 'write';

export function can(user: Pick<User, 'permissions'> | null | undefined, resource: string, action: Action): boolean {
  const rules = user?.permissions;
  if (!Array.isArray(rules)) return false;
  const matches = rules.filter(
    (p: Permission) =>
      (p.resource === '*' || p.resource === resource) && (p.action === '*' || p.action === action),
  );
  return matches.some((p) => p.effect === 'allow') && !matches.some((p) => p.effect === 'deny');
}

export function isAdmin(user: Pick<User, 'role'> | null | undefined): boolean {
  return user?.role?.name === 'admin';
}

export const organizationResources = ['module', 'project', 'user', 'role'] as const;

export function canSeeOrganization(user: Pick<User, 'permissions'> | null | undefined): boolean {
  return organizationResources.some((resource) => can(user, resource, 'read'));
}
