import type {ReactNode} from 'react';
import {Link, useNavigate} from 'react-router-dom';
import {isTerminal, useApplications, useClusters, useOperations, useWorkspaces} from '../../api/queries';
import type {ApplicationResource, ClusterResource, Operation, WorkspaceResource} from '../../api/types';
import {useI18n} from '../../i18n';
import {can, isAdmin} from '../../lib/permissions';
import {formatTime, relativeTime} from '../../lib/format';
import {moduleLabel} from '../../lib/modules';
import {recentApplications} from '../../lib/recent';
import {nearlyFull} from '../../lib/desired';
import {Button, Card, DataTable, Empty, Icon, PageHeader, Skeleton, Stat, needsAttention, type IconName, type Tone} from '../../design';
import {useSession} from '../../app/session';
import {useScope} from '../../app/scope';
import {ActionLabel, ResourceStatus} from '../resources/shared';
import {promotable} from '../applications/ApplicationPages';

// How long a failed operation stays on the workbench; older ones live in
// the operation log.
const FAILED_WINDOW = 3 * 24 * 3600 * 1000;

interface Task {
  key: string;
  tone: Tone;
  icon: IconName;
  title: ReactNode;
  detail?: ReactNode;
  // to is where the next step happens; label names it.
  to: string;
  label: string;
}

const toneIcon: Record<Tone, IconName> = {danger: 'error', warning: 'warning', info: 'info', success: 'success', neutral: 'info', brand: 'info'};

function TaskList({tasks}: {tasks: Task[]}) {
  return (
    <div className="queue">
      {tasks.map((task) => (
        <div key={task.key} className="queue__item">
          <span className={`text-${task.tone === 'danger' ? 'danger' : task.tone === 'warning' ? 'warning' : 'secondary'}`}>
            <Icon name={task.icon} />
          </span>
          <div className="queue__main">
            <span className="queue__title">{task.title}</span>
            {task.detail && <span className="queue__detail">{task.detail}</span>}
          </div>
          <Link className="btn" to={task.to}>
            {task.label}
          </Link>
        </div>
      ))}
    </div>
  );
}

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

// WorkbenchPage is where everyone starts: what needs them now, what is under
// way, and their applications. Platform admins also see the fleet.
export function WorkbenchPage() {
  const {t, locale} = useI18n();
  const {user} = useSession();
  const {moduleId, modules, inScope} = useScope();
  const navigate = useNavigate();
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
      tasks.push({key: a.id, tone: 'warning', icon: 'pause', title: a.name, detail: t('The rollout is paused'), to: appPath(a), label: t('Resume')});
    } else if (promotable(a)) {
      tasks.push({key: a.id, tone: 'info', icon: 'promote', title: a.name, detail: t('Waiting for promotion'), to: appPath(a), label: t('Promote')});
    } else if (needsAttention(a.status) && a.state !== 'unassigned') {
      const bad = (a.observed.application?.clusters ?? []).filter((c) => c.phase !== 'Healthy' && c.phase !== 'Progressing');
      const where = bad.length ? bad.map((c) => `${c.clusterName} ${c.readyReplicas}/${c.replicas}`).join(' · ') : '';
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
        tasks.push({key: c.id, tone: 'info', icon: 'adopt', title: c.name, detail: t('A new cluster is waiting to be adopted'), to: `/clusters/${c.id}`, label: t('Adopt')});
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
          detail: [c.observed.cluster?.lastKeepAliveTime && t('Last heartbeat {time}', {time: relativeTime(c.observed.cluster.lastKeepAliveTime, locale)}), c.status.message]
            .filter(Boolean)
            .join(' · '),
          to: `/clusters/${c.id}`,
          label: t('View'),
        });
      }
      const full = nearlyFull((c.observed.cluster?.resources ?? []).map((r) => ({name: r.name, used: r.allocated, hard: r.allocatable})));
      if (full.length) {
        tasks.push({
          key: `${c.id}/capacity`,
          tone: 'warning',
          icon: 'warning',
          title: c.name,
          detail: t('Requests near capacity: {resources}', {resources: percent(full)}),
          to: `/clusters/${c.id}`,
          label: t('View'),
        });
      }
    }
  }
  // Those who can raise a quota hear when one is nearly used up.
  if (canWriteSpaces) {
    for (const ws of (spaces.data ?? []).filter((w: WorkspaceResource) => inScope(w.moduleId))) {
      const full = (ws.observed.workspace?.quota ?? []).flatMap((q) =>
        nearlyFull(Object.entries(q.hard ?? {}).map(([name, hard]) => ({name, used: q.used?.[name], hard}))).map((i) => ({...i, name: `${q.cluster} ${i.name}`})),
      );
      if (full.length) {
        tasks.push({
          key: `${ws.id}/quota`,
          tone: 'warning',
          icon: 'warning',
          title: ws.name,
          detail: t('Quota nearly used up: {resources}', {resources: percent(full.sort((a, b) => b.ratio - a.ratio))}),
          to: `/workspaces/${ws.id}`,
          label: t('View quota'),
        });
      }
    }
  }

  const rolling = scoped.filter((a) => a.status.phase === 'Progressing' && !tasks.some((task) => task.key === a.id));
  const running = (mine.data?.list ?? []).filter((op) => !isTerminal(op));
  const loading = (canApps && apps.isPending) || mine.isPending;

  return (
    <>
      <PageHeader
        title={t('Workbench')}
        description={moduleId ? t('Scope: {module}', {module: moduleLabel(modules, moduleId)}) : t('What needs you now, what is under way, and your applications.')}
        actions={
          canWriteApps && (
            <Button variant="primary" icon="plus" onClick={() => navigate('/applications/new')}>
              {t('Deploy application')}
            </Button>
          )
        }
      />
      <div className="stack">
        <Card title={tasks.length ? t('Needs you ({count})', {count: tasks.length}) : t('Needs you')} flush>
          {loading ? (
            <div style={{padding: 'var(--spacing-l)'}}>
              <Skeleton />
            </div>
          ) : tasks.length ? (
            <TaskList tasks={tasks} />
          ) : (
            <div className="row text-secondary" style={{padding: 'var(--spacing-l)'}}>
              <Icon name="success" />
              {t('Nothing needs you. Everything you can access is healthy or on its way.')}
            </div>
          )}
        </Card>

        {(rolling.length > 0 || running.length > 0) && (
          <Card title={t('Under way')} flush>
            <TaskList
              tasks={[
                ...rolling.map(
                  (a): Task => ({
                    key: a.id,
                    tone: 'info',
                    icon: 'refresh',
                    title: a.name,
                    detail: t('Rolling out revision #{n} · {ready}/{total} ready', {
                      n: a.revision,
                      ready: a.observed.application?.globalReadyReplicas ?? 0,
                      total: a.observed.application?.globalReplicas ?? 0,
                    }),
                    to: appPath(a),
                    label: t('View'),
                  }),
                ),
                ...running
                  .filter((op) => !rolling.some((a) => a.id === op.resourceId))
                  .map(
                    (op): Task => ({
                      key: op.id,
                      tone: 'info',
                      icon: 'activity',
                      title: (
                        <>
                          <ActionLabel action={op.action} /> {op.resourceName ?? op.resourceId}
                        </>
                      ),
                      detail: t('Submitted {time}', {time: relativeTime(op.createdAt, locale)}),
                      to: `/operations/${op.id}`,
                      label: t('View'),
                    }),
                  ),
              ]}
            />
          </Card>
        )}

        {canApps && <MyApplications apps={scoped} loading={apps.isPending} hasWorkspaces={(spaces.data ?? []).length > 0} />}

        {canClusters && <Fleet clusters={allClusters} loading={clusters.isPending} />}
      </div>
    </>
  );
}

// MyApplications puts the applications someone opened recently first, then
// the ones in trouble, then the rest of their scope.
function MyApplications({apps, loading, hasWorkspaces}: {apps: ApplicationResource[]; loading: boolean; hasWorkspaces: boolean}) {
  const {t} = useI18n();
  const {user} = useSession();
  const navigate = useNavigate();
  const recent = recentApplications();
  const rank = (a: ApplicationResource) => {
    const i = recent.indexOf(a.id);
    return i >= 0 ? i : recent.length + (needsAttention(a.status) ? 0 : 1000);
  };
  const rows = [...apps].sort((a, b) => rank(a) - rank(b) || a.name.localeCompare(b.name)).slice(0, 8);
  const writable = can(user, 'application', 'write');
  return (
    <Card title={t('My applications')} flush actions={<Link to="/applications">{t('All applications ({count})', {count: apps.length})}</Link>}>
      {loading ? (
        <div style={{padding: 'var(--spacing-l)'}}>
          <Skeleton />
        </div>
      ) : (
        <DataTable
          caption={t('My applications')}
          rows={rows}
          rowKey={(a) => a.id}
          onRowClick={(a) => navigate(`/applications/${a.id}`)}
          empty={
            <Empty title={t('No applications yet')}>
              {writable && hasWorkspaces && <Link to="/applications/new">{t('Deploy the first application')}</Link>}
              {writable && !hasWorkspaces &&
                (can(user, 'workspace', 'write') ? (
                  <Link to="/workspaces/new">{t('Create a workspace first: applications run in one.')}</Link>
                ) : (
                  <span>{t('Applications run in a workspace. Ask an administrator for one.')}</span>
                ))}
            </Empty>
          }
          columns={[
            {key: 'name', header: t('Name'), render: (a) => <Link to={`/applications/${a.id}`}>{a.name}</Link>},
            {key: 'status', header: t('Status'), render: (a) => <ResourceStatus resource={a} />},
            {
              key: 'ready',
              header: t('Ready'),
              render: (a) => (a.observed.application ? `${a.observed.application.globalReadyReplicas}/${a.observed.application.globalReplicas}` : '—'),
            },
            {key: 'clusters', header: t('Clusters'), render: (a) => a.observed.application?.clusters?.length ?? 0},
            {key: 'revision', header: t('Revision'), render: (a) => `#${a.revision}`},
          ]}
        />
      )}
    </Card>
  );
}

// Fleet is the platform view: how many clusters are ready and how much of
// their capacity is allocated.
function Fleet({clusters, loading}: {clusters: ClusterResource[]; loading: boolean}) {
  const {t, locale} = useI18n();
  const {user} = useSession();
  const navigate = useNavigate();
  const ready = clusters.filter((c) => c.status.phase === 'Ready').length;
  const awaiting = clusters.filter((c) => c.status.phase === 'AwaitingAdoption').length;
  const nodes = clusters.reduce((n, c) => n + (c.observed.cluster?.nodes?.total ?? 0), 0);
  const readyNodes = clusters.reduce((n, c) => n + (c.observed.cluster?.nodes?.ready ?? 0), 0);
  const dash = (v: ReactNode) => (loading ? '…' : v);
  if (!loading && clusters.length === 0) {
    return (
      <Card title={t('Clusters')}>
        <Empty title={t('No clusters registered')}>{can(user, 'cluster', 'write') && <Link to="/clusters?register=1">{t('Connect the first cluster')}</Link>}</Empty>
      </Card>
    );
  }
  return (
    <Card title={t('Fleet')} flush actions={<Link to="/clusters">{t('All clusters')}</Link>}>
      <div className="grid-3" style={{padding: 'var(--spacing-l)'}}>
        <Stat label={t('Clusters ready')} value={dash(`${ready}/${clusters.length}`)} />
        <Stat label={t('Nodes ready')} value={dash(`${readyNodes}/${nodes}`)} />
        <Stat label={t('Awaiting adoption')} value={dash(awaiting)} hint={awaiting ? <Link to="/clusters?show=discovered">{t('Review')}</Link> : undefined} />
      </div>
      <DataTable
        caption={t('Clusters')}
        rows={[...clusters].sort((a, b) => Number(a.status.phase === 'Ready') - Number(b.status.phase === 'Ready') || a.name.localeCompare(b.name))}
        rowKey={(c) => c.id}
        onRowClick={(c) => navigate(`/clusters/${c.id}`)}
        columns={[
          {key: 'name', header: t('Cluster'), render: (c) => <Link to={`/clusters/${c.id}`}>{c.name}</Link>},
          {key: 'state', header: t('Status'), render: (c) => <ResourceStatus resource={c} />},
          {key: 'nodes', header: t('Nodes'), render: (c) => (c.observed.cluster?.nodes ? `${c.observed.cluster.nodes.ready}/${c.observed.cluster.nodes.total}` : '—')},
          {
            key: 'heartbeat',
            header: t('Last heartbeat'),
            render: (c) => <span title={formatTime(c.observed.cluster?.lastKeepAliveTime, locale)}>{relativeTime(c.observed.cluster?.lastKeepAliveTime, locale)}</span>,
          },
        ]}
      />
    </Card>
  );
}
