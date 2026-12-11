import type {ReactNode} from 'react';
import {Link, useNavigate} from 'react-router-dom';
import type {ApplicationResource, ClusterResource} from '../../api/types';
import {useI18n} from '../../i18n';
import {can} from '../../lib/permissions';
import {formatTime, relativeTime} from '../../lib/format';
import {moduleLabel} from '../../lib/modules';
import {recentApplications} from '../../lib/recent';
import {useFavoriteApplications} from '../../lib/favorites';
import {Button, Card, DataTable, Empty, Icon, PageHeader, Skeleton, Stat, needsAttention} from '../../design';
import {useSession} from '../../app/session';
import {useScope} from '../../app/scope';
import {ActionLabel, ProjectLink, ResourceStatus, useApplicationColumns} from '../resources/shared';
import {useWorkbench, type Task} from './tasks';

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

// WorkbenchPage is where everyone starts: what needs them now, what is under
// way, and their applications. Platform admins also see the fleet.
export function WorkbenchPage() {
  const {t, locale} = useI18n();
  const {moduleId, modules} = useScope();
  const navigate = useNavigate();
  const {tasks, rolling, running, loading, scoped, spaces, allClusters, clusters, apps, canApps, canClusters, canWriteApps, appPath} = useWorkbench();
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
                ...rolling.map((a): Task => ({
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
                })),
                ...running
                  .filter((op) => !rolling.some((a) => a.id === op.resourceId))
                  .map((op): Task => ({
                    key: op.id,
                    tone: 'info',
                    icon: 'activity',
                    title: (
                      <>
                        <ActionLabel action={op.action} /> {op.resourceName ?? op.resourceId}
                      </>
                    ),
                    detail: t('Submitted {time}', {
                      time: relativeTime(op.createdAt, locale),
                    }),
                    to: `/operations/${op.id}`,
                    label: t('View'),
                  })),
              ]}
            />
          </Card>
        )}

        {canApps && <Favorites apps={apps.data ?? []} workspaces={spaces.data ?? []} />}

        {canApps && <MyApplications apps={scoped} loading={apps.isPending} hasWorkspaces={(spaces.data ?? []).length > 0} />}

        {canClusters && <Fleet clusters={allClusters} loading={clusters.isPending} />}
      </div>
    </>
  );
}

// projectColumn tells which project an application belongs to; the
// workbench lists applications across projects.
const projectColumn = {key: 'project', header: <ProjectHeader />, render: (a: ApplicationResource) => <ProjectLink id={a.projectId} />};

function ProjectHeader() {
  const {t} = useI18n();
  return <>{t('Project')}</>;
}

// Favorites are the applications someone starred. They are listed by name
// across every module, so each keeps its place; the workspace tells
// same-named applications apart. Nothing starred, nothing shown.
function Favorites({apps, workspaces}: {apps: ApplicationResource[]; workspaces: {id: string; name: string}[]}) {
  const {t} = useI18n();
  const navigate = useNavigate();
  const favorites = useFavoriteApplications();
  const columns = useApplicationColumns();
  const names = new Map(workspaces.map((w) => [w.id, w.name]));
  const workspace = (a: ApplicationResource) => names.get(a.parentId ?? '') ?? '';
  const rows = apps.filter((a) => favorites.includes(a.id)).sort((a, b) => a.name.localeCompare(b.name) || workspace(a).localeCompare(workspace(b)));
  if (rows.length === 0) return null;
  return (
    <Card title={t('Favorites')} flush>
      <DataTable
        caption={t('Favorites')}
        rows={rows}
        rowKey={(a) => a.id}
        onRowClick={(a) => navigate(`/applications/${a.id}`)}
        columns={[
          ...columns.slice(0, 2),
          projectColumn,
          {
            key: 'workspace',
            header: t('Workspace'),
            render: (a) => workspace(a) || '—',
          },
          ...columns.slice(2),
        ]}
      />
    </Card>
  );
}

// MyApplications lists the rest of someone's scope: the ones they opened
// recently first, then the ones in trouble. Starring one moves it up to
// Favorites.
function MyApplications({apps, loading, hasWorkspaces}: {apps: ApplicationResource[]; loading: boolean; hasWorkspaces: boolean}) {
  const {t} = useI18n();
  const {user} = useSession();
  const navigate = useNavigate();
  const favorites = useFavoriteApplications();
  const columns = useApplicationColumns();
  const recent = recentApplications();
  const rank = (a: ApplicationResource) => {
    const i = recent.indexOf(a.id);
    return i >= 0 ? i : recent.length + (needsAttention(a.status) ? 0 : 1000);
  };
  const rest = apps.filter((a) => !favorites.includes(a.id));
  const rows = rest.sort((a, b) => rank(a) - rank(b) || a.name.localeCompare(b.name)).slice(0, 8);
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
            apps.length > 0 ? (
              <Empty title={t('Every application here is in your favorites.')} />
            ) : (
              <Empty title={t('No applications yet')}>
                {writable && hasWorkspaces && <Link to="/applications/new">{t('Deploy the first application')}</Link>}
                {writable &&
                  !hasWorkspaces &&
                  (can(user, 'workspace', 'write') ? (
                    <Link to="/workspaces/new">{t('Create a workspace first: applications run in one.')}</Link>
                  ) : (
                    <span>{t('Applications run in a workspace. Ask an administrator for one.')}</span>
                  ))}
              </Empty>
            )
          }
          columns={[...columns.slice(0, 2), projectColumn, ...columns.slice(2)]}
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
          {
            key: 'name',
            header: t('Cluster'),
            render: (c) => <Link to={`/clusters/${c.id}`}>{c.name}</Link>,
          },
          {
            key: 'state',
            header: t('Status'),
            render: (c) => <ResourceStatus resource={c} />,
          },
          {
            key: 'nodes',
            header: t('Nodes'),
            render: (c) => (c.observed.cluster?.nodes ? `${c.observed.cluster.nodes.ready}/${c.observed.cluster.nodes.total}` : '—'),
          },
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
