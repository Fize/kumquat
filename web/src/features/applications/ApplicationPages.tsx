import {useState} from 'react';
import {Link, useNavigate, useParams} from 'react-router-dom';
import {endpoints} from '../../api/endpoints';
import {useApplication, useApplications, useWorkspaces} from '../../api/queries';
import type {ApplicationResource} from '../../api/types';
import {useI18n} from '../../i18n';
import {can, isAdmin} from '../../lib/permissions';
import {formatTime} from '../../lib/format';
import {
  ActionsMenu,
  Badge,
  Button,
  Card,
  DataTable,
  Empty,
  Field,
  Input,
  PageHeader,
  QueryState,
  Select,
  StatusBadge,
  Tabs,
  needsAttention,
} from '../../design';
import {useSession} from '../../app/session';
import {useScope} from '../../app/scope';
import {AdoptDialog, DeleteResource, IdLink, JsonBlock, LifecycleBadge, OperationsTable, SyncHealth} from '../resources/shared';

const replicaText = (app: ApplicationResource) => {
  const o = app.observed.application;
  return o ? `${o.globalReadyReplicas}/${o.globalReplicas}` : '—';
};

export function ApplicationListPage() {
  const {t} = useI18n();
  const {user} = useSession();
  const {inScope} = useScope();
  const navigate = useNavigate();
  const query = useApplications();
  const workspaces = useWorkspaces();
  const [search, setSearch] = useState('');
  const [filter, setFilter] = useState('');
  const [removing, setRemoving] = useState<ApplicationResource | null>(null);
  const writable = can(user, 'application', 'write');
  const workspaceName = (id?: string) => workspaces.data?.find((w) => w.id === id)?.name ?? id ?? '—';

  return (
    <>
      <PageHeader
        title={t('Applications')}
        description={t('Workloads delivered to member clusters through workspaces.')}
        actions={
          writable && (
            <Button variant="primary" icon="plus" onClick={() => navigate('/applications/new')}>
              {t('Deploy application')}
            </Button>
          )
        }
      />
      <div className="toolbar">
        <Field label={t('Search')}>
          <Input type="search" value={search} placeholder={t('Name or ID')} onChange={(e) => setSearch(e.target.value)} />
        </Field>
        <Field label={t('Show')}>
          <Select
            value={filter}
            onChange={setFilter}
            options={[
              {value: '', label: t('All')},
              {value: 'attention', label: t('Needs attention')},
              {value: 'unassigned', label: t('Awaiting adoption')},
            ]}
          />
        </Field>
      </div>
      <Card flush>
        <QueryState query={query}>
          {(apps) => {
            const q = search.trim().toLowerCase();
            const rows = apps.filter(
              (a) =>
                (a.state === 'unassigned' || inScope(a.moduleId)) &&
                (!q || a.name.toLowerCase().includes(q) || a.id.includes(q)) &&
                (filter !== 'attention' || needsAttention(a.syncState, a.observed.application?.healthPhase)) &&
                (filter !== 'unassigned' || a.state === 'unassigned'),
            );
            return (
              <DataTable
                caption={t('Applications')}
                rows={rows}
                rowKey={(a) => a.id}
                onRowClick={(a) => navigate(`/applications/${a.id}`)}
                empty={
                  <Empty title={apps.length ? t('No matching applications') : t('No applications yet')}>
                    {writable && apps.length === 0 && <Link to="/applications/new">{t('Deploy the first application')}</Link>}
                  </Empty>
                }
                columns={[
                  {
                    key: 'name',
                    header: t('Name'),
                    sortValue: (a) => a.name,
                    render: (a) => (
                      <div className="stack" style={{gap: 0}}>
                        <Link to={`/applications/${a.id}`} onClick={(e) => e.stopPropagation()}>
                          {a.name}
                        </Link>
                        <span className="text-small text-secondary mono">{a.id}</span>
                      </div>
                    ),
                  },
                  {key: 'kind', header: t('Workload'), sortValue: (a) => a.desired.application.workload.kind, render: (a) => <Badge>{a.desired.application.workload.kind}</Badge>},
                  {key: 'workspace', header: t('Workspace'), sortValue: (a) => workspaceName(a.parentId), render: (a) => workspaceName(a.parentId)},
                  {key: 'status', header: t('Status'), render: (a) => (
                    <span className="row">
                      <SyncHealth resource={a} />
                      <LifecycleBadge state={a.state} />
                    </span>
                  )},
                  {key: 'replicas', header: t('Ready'), render: replicaText},
                  {key: 'clusters', header: t('Clusters'), sortValue: (a) => a.observed.application?.clusters?.length ?? 0, render: (a) => a.observed.application?.clusters?.length ?? 0},
                  {
                    key: 'actions',
                    header: <span className="visually-hidden">{t('Actions')}</span>,
                    className: 'table__actions',
                    render: (a) => (
                      <ActionsMenu
                        label={t('Actions for {name}', {name: a.name})}
                        actions={[
                          {label: t('Edit'), icon: 'edit', hidden: !writable || a.state === 'unassigned', onSelect: () => navigate(`/applications/${a.id}/edit`)},
                          {label: t('Delete'), icon: 'trash', danger: true, hidden: !can(user, 'application', 'write') || a.state === 'unassigned', onSelect: () => setRemoving(a)},
                        ]}
                      />
                    ),
                  },
                ]}
              />
            );
          }}
        </QueryState>
      </Card>
      {removing && (
        <DeleteResource
          resource={removing}
          open
          onOpenChange={(open) => !open && setRemoving(null)}
          remove={endpoints.deleteApplication}
          listPath="/applications"
        />
      )}
    </>
  );
}

export function ApplicationDetailPage() {
  const {id} = useParams();
  const query = useApplication(id);
  return <QueryState query={query}>{(app) => <ApplicationDetail app={app} />}</QueryState>;
}

function ApplicationDetail({app}: {app: ApplicationResource}) {
  const {t, locale} = useI18n();
  const {user} = useSession();
  const navigate = useNavigate();
  const workspaces = useWorkspaces();
  const [removing, setRemoving] = useState(false);
  const [adopting, setAdopting] = useState(false);
  const observed = app.observed.application;
  const desired = app.desired.application;
  const unassigned = app.state === 'unassigned';
  const workspace = workspaces.data?.find((w) => w.id === app.parentId);

  return (
    <>
      <PageHeader
        breadcrumb={<Link to="/applications">{t('Applications')}</Link>}
        title={
          <span className="row">
            {app.name}
            <SyncHealth resource={app} />
            <LifecycleBadge state={app.state} />
          </span>
        }
        description={<code>{app.id}</code>}
        actions={
          <>
            {unassigned && isAdmin(user) && (
              <Button variant="primary" icon="adopt" onClick={() => setAdopting(true)}>
                {t('Adopt')}
              </Button>
            )}
            {!unassigned && can(user, 'application', 'write') && (
              <Button icon="edit" onClick={() => navigate(`/applications/${app.id}/edit`)}>
                {t('Edit')}
              </Button>
            )}
            {!unassigned && can(user, 'application', 'write') && (
              <Button icon="trash" onClick={() => setRemoving(true)}>
                {t('Delete')}
              </Button>
            )}
          </>
        }
      />
      <Tabs
        label={t('Application sections')}
        items={[
          {
            value: 'overview',
            label: t('Overview'),
            content: (
              <div className="grid-2">
                <Card title={t('Summary')}>
                  <dl className="meta">
                    <dt>{t('Workspace')}</dt>
                    <dd>{workspace ? <Link to={`/workspaces/${workspace.id}`}>{workspace.name}</Link> : <IdLink id={app.parentId} />}</dd>
                    <dt>{t('Project')}</dt>
                    <dd>{app.projectId ? <Link to={`/organization/projects?selected=${app.projectId}`}>{app.projectId}</Link> : '—'}</dd>
                    <dt>{t('Workload')}</dt>
                    <dd>{desired.workload.kind}</dd>
                    <dt>{t('Images')}</dt>
                    <dd className="mono">{desired.template.containers.map((c) => c.image).join(', ')}</dd>
                    {desired.replicas !== undefined && (
                      <>
                        <dt>{t('Desired replicas')}</dt>
                        <dd>{desired.replicas}</dd>
                      </>
                    )}
                    {desired.schedule && (
                      <>
                        <dt>{t('Schedule')}</dt>
                        <dd className="mono">{desired.schedule}</dd>
                      </>
                    )}
                    <dt>{t('Source')}</dt>
                    <dd>{app.source}</dd>
                    <dt>{t('Observed at')}</dt>
                    <dd>{formatTime(app.observedAt, locale)}</dd>
                  </dl>
                </Card>
                <Card title={t('Runtime')}>
                  {observed ? (
                    <dl className="meta">
                      <dt>{t('Scheduling')}</dt>
                      <dd>
                        <StatusBadge kind="health" value={observed.schedulingPhase} />
                      </dd>
                      <dt>{t('Health')}</dt>
                      <dd>
                        <StatusBadge kind="health" value={observed.healthPhase} />
                      </dd>
                      <dt>{t('Ready replicas')}</dt>
                      <dd>
                        {observed.globalReadyReplicas}/{observed.globalReplicas}
                      </dd>
                      <dt>{t('Clusters')}</dt>
                      <dd>{observed.clusters?.length ?? 0}</dd>
                    </dl>
                  ) : (
                    <Empty title={t('Not observed yet')}>{t('Status appears after the engine reports it.')}</Empty>
                  )}
                </Card>
              </div>
            ),
          },
          {
            value: 'clusters',
            label: t('Cluster placement'),
            content: (
              <Card flush>
                <DataTable
                  caption={t('Cluster placement')}
                  rows={observed?.clusters ?? []}
                  rowKey={(c) => c.clusterName}
                  empty={<Empty title={t('Not placed on any cluster yet')} />}
                  columns={[
                    {key: 'cluster', header: t('Cluster'), sortValue: (c) => c.clusterName, render: (c) => c.clusterName},
                    {key: 'phase', header: t('Phase'), render: (c) => <StatusBadge kind="health" value={c.phase} />},
                    {
                      key: 'ready',
                      header: t('Ready'),
                      render: (c) => (
                        <div className="stack stack--s" style={{minInlineSize: 120}}>
                          <span>
                            {c.readyReplicas}/{c.replicas}
                          </span>
                          <div className="bar" role="presentation">
                            <div
                              className={`bar__fill ${c.readyReplicas < c.replicas ? 'bar__fill--warning' : ''}`}
                              style={{inlineSize: `${c.replicas ? (100 * c.readyReplicas) / c.replicas : 0}%`}}
                            />
                          </div>
                        </div>
                      ),
                    },
                    {key: 'message', header: t('Message'), render: (c) => c.message || '—'},
                  ]}
                />
              </Card>
            ),
          },
          {value: 'desired', label: t('Desired state'), content: <JsonBlock value={app.desired} label={t('Desired state')} />},
          {value: 'observed', label: t('Observed state'), content: <JsonBlock value={app.observed} label={t('Observed state')} />},
          {value: 'operations', label: t('Operations'), content: <OperationsTable resourceId={app.id} />},
        ]}
      />
      <DeleteResource resource={app} open={removing} onOpenChange={setRemoving} remove={endpoints.deleteApplication} listPath="/applications" />
      <AdoptDialog
        open={adopting}
        onOpenChange={setAdopting}
        title={t('Adopt {name}', {name: app.name})}
        parentLabel={t('Workspace')}
        parents={(workspaces.data ?? []).filter((w) => w.state !== 'unassigned').map((w) => ({value: w.id, label: w.name}))}
        adopt={(workspaceId, key) => endpoints.adoptExistingApplication(app.id, workspaceId, key)}
      />
    </>
  );
}
