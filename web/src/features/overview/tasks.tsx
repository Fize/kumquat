import type {ReactNode} from 'react';
import {isTerminal, useApplications, useClusters, useOperations, useWorkspaces} from '../../api/queries';
import type {ApplicationResource, Operation, WorkspaceResource} from '../../api/types';
import {useI18n} from '../../i18n';
import {can, isAdmin} from '../../lib/permissions';
import {relativeTime} from '../../lib/format';
import {nearlyFull, quotaNearlyFull} from '../../lib/desired';
import {needsAttention, type IconName, type Tone} from '../../design';
import {useSession} from '../../app/session';
import {useScope} from '../../app/scope';
import {ActionLabel, ResourceStatus} from '../resources/shared';
import {promotable} from '../applications/ApplicationPages';

// How long a failed operation stays on the workbench; older ones live in
// the operation log.
const FAILED_WINDOW = 3 * 24 * 3600 * 1000;

export interface Task {
  key: string;
  tone: Tone;
  icon: IconName;
  title: ReactNode;
  detail?: ReactNode;
  // to is where the next step happens; label names it.
  to: string;
  label: string;
}

const toneIcon: Record<Tone, IconName> = {
  danger: 'error',
  warning: 'warning',
  info: 'info',
  success: 'success',
  neutral: 'info',
  brand: 'info',
};

// The latest operation per resource among the given ones: a failure that a
// later attempt superseded is no longer something to act on.
function latestPerResource(ops: Operation[]): Operation[] {
  const latest = new Map<string, Operation>();
  for (const op of ops) {
    const seen = latest.get(op.resourceId);
    if (!seen || op.createdAt > seen.createdAt) latest.set(op.resourceId, op);
  }
  return [...latest.values()];
}

// useWorkbench gathers what needs the signed-in user now and what is under
// way. The workbench lists it; the navigation counts it, so both agree.
export function useWorkbench() {
  const {t, locale} = useI18n();
  const {user} = useSession();
  const {inScope} = useScope();
  const canApps = can(user, 'application', 'read');
  const canWriteApps = can(user, 'application', 'write');
  const canClusters = can(user, 'cluster', 'read');
  const canWriteSpaces = can(user, 'workspace', 'write');
  const admin = isAdmin(user);
  const apps = useApplications(canApps);
  const spaces = useWorkspaces(can(user, 'workspace', 'read'));
  const clusters = useClusters(canClusters);
  // Developers see their own operations; admins every failure they can see.
  const mine = useOperations({actor: 'me', page: 1, size: 20});
  const failed = useOperations(admin ? {state: 'failed', page: 1, size: 20} : {actor: 'me', state: 'failed', page: 1, size: 20});

  const scoped = (apps.data ?? []).filter((a) => a.state === 'unassigned' || inScope(a.moduleId));
  const allClusters = clusters.data ?? [];
  const appPath = (a: ApplicationResource, query = '') => `/applications/${a.id}${query}`;

  const tasks: Task[] = [];
  const percent = (items: {name: string; ratio: number}[]) => items.map((i) => `${i.name} ${Math.round(i.ratio * 100)}%`).join(' · ');
  for (const a of scoped) {
    const paused = !!a.desired.application.rolloutStrategy?.control?.paused;
    if (paused) {
      tasks.push({
        key: a.id,
        tone: 'warning',
        icon: 'pause',
        title: a.name,
        detail: t('The rollout is paused'),
        to: appPath(a),
        label: t('Resume'),
      });
    } else if (promotable(a)) {
      tasks.push({
        key: a.id,
        tone: 'info',
        icon: 'promote',
        title: a.name,
        detail: t('Waiting for promotion'),
        to: appPath(a),
        label: t('Promote'),
      });
    } else if (needsAttention(a.status) && a.state !== 'unassigned') {
      const bad = (a.observed.application?.clusters ?? []).filter((c) => c.phase !== 'Healthy' && c.phase !== 'Progressing');
      // The developer reads how many replicas are ready, not where they run;
      // the link still narrows the pods to the one cluster in trouble.
      const o = a.observed.application;
      const where =
        o && o.globalReplicas > 0
          ? t('{ready}/{total} ready', {
              ready: o.globalReadyReplicas,
              total: o.globalReplicas,
            })
          : '';
      tasks.push({
        key: a.id,
        tone: a.status.phase === 'Degraded' || a.status.phase === 'Stale' ? 'warning' : 'danger',
        icon: toneIcon[a.status.phase === 'Degraded' || a.status.phase === 'Stale' ? 'warning' : 'danger'],
        title: (
          <>
            {a.name}
            <ResourceStatus resource={a} />
          </>
        ),
        detail: [where, a.status.message || a.status.reason].filter(Boolean).join(' · '),
        to: appPath(a, bad.length === 1 ? `?tab=runtime&cluster=${encodeURIComponent(bad[0].clusterName)}` : '?tab=runtime'),
        label: t('View pods'),
      });
    }
  }
  const now = Date.now();
  // A failure on a resource that has since been deleted has nothing left to
  // fix; it stays in the operation log.
  const live: Record<string, Set<string> | undefined> = {
    application: apps.data && new Set(apps.data.map((r) => r.id)),
    workspace: spaces.data && new Set(spaces.data.map((r) => r.id)),
    cluster: clusters.data && new Set(clusters.data.map((r) => r.id)),
  };
  const gone = (op: Operation) => !!op.resourceKind && !!live[op.resourceKind] && !live[op.resourceKind]!.has(op.resourceId);
  const failures = latestPerResource([...(mine.data?.list ?? []), ...(failed.data?.list ?? [])]).filter(
    (op) => op.state === 'failed' && now - Date.parse(op.updatedAt) < FAILED_WINDOW && !gone(op),
  );
  for (const op of failures) {
    tasks.push({
      key: op.id,
      tone: 'danger',
      icon: 'error',
      title: (
        <>
          <ActionLabel action={op.action} /> {op.resourceName ?? op.resourceId}
        </>
      ),
      detail: [t('Failed {time}', {time: relativeTime(op.updatedAt, locale)}), op.error].filter(Boolean).join(' · '),
      to: `/operations/${op.id}`,
      label: t('View'),
    });
  }
  if (canClusters) {
    for (const c of allClusters) {
      if (c.status.phase === 'AwaitingAdoption') {
        tasks.push({
          key: c.id,
          tone: 'info',
          icon: 'adopt',
          title: c.name,
          detail: t('A new cluster is waiting to be adopted'),
          to: `/clusters/${c.id}`,
          label: t('Adopt'),
        });
      } else if (needsAttention(c.status)) {
        tasks.push({
          key: c.id,
          tone: 'danger',
          icon: 'cluster',
          title: (
            <>
              {c.name}
              <ResourceStatus resource={c} />
            </>
          ),
          detail: [
            c.observed.cluster?.lastKeepAliveTime &&
              t('Last heartbeat {time}', {
                time: relativeTime(c.observed.cluster.lastKeepAliveTime, locale),
              }),
            c.status.message,
          ]
            .filter(Boolean)
            .join(' · '),
          to: `/clusters/${c.id}`,
          label: t('View'),
        });
      }
      const full = nearlyFull(
        (c.observed.cluster?.resources ?? []).map((r) => ({
          name: r.name,
          used: r.allocated,
          hard: r.allocatable,
        })),
      );
      if (full.length) {
        tasks.push({
          key: `${c.id}/capacity`,
          tone: 'warning',
          icon: 'warning',
          title: c.name,
          detail: t('Requests near capacity: {resources}', {
            resources: percent(full),
          }),
          to: `/clusters/${c.id}`,
          label: t('View'),
        });
      }
    }
  }
  // Those who can raise a quota hear when one is nearly used up.
  if (canWriteSpaces) {
    for (const ws of (spaces.data ?? []).filter((w: WorkspaceResource) => inScope(w.moduleId))) {
      const full = quotaNearlyFull(ws.observed.workspace?.quota);
      if (full.length) {
        tasks.push({
          key: `${ws.id}/quota`,
          tone: 'warning',
          icon: 'warning',
          title: ws.name,
          detail: t('Quota nearly used up: {resources}', {
            resources: percent(full),
          }),
          to: `/workspaces/${ws.id}`,
          label: t('View quota'),
        });
      }
    }
  }

  const rolling = scoped.filter((a) => a.status.phase === 'Progressing' && !tasks.some((task) => task.key === a.id));
  const running = (mine.data?.list ?? []).filter((op) => !isTerminal(op));
  const loading = (canApps && apps.isPending) || mine.isPending;

  return {
    tasks,
    rolling,
    running,
    loading,
    scoped,
    apps,
    spaces,
    clusters,
    allClusters,
    canApps,
    canClusters,
    canWriteApps,
    appPath,
  };
}
