import {useState} from 'react';
import {Link, useNavigate, useParams} from 'react-router-dom';
import {endpoints} from '../../api/endpoints';
import {useAllProjects, useApplications, useWorkspace, useWorkspaces} from '../../api/queries';
import type {WorkspaceResource} from '../../api/types';
import {useI18n} from '../../i18n';
import {can, isAdmin} from '../../lib/permissions';
import {effectiveSelector} from '../../lib/desired';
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
  Message,
  PageHeader,
  QueryState,
  Tabs,
} from '../../design';
import {useSession} from '../../app/session';
import {useScope} from '../../app/scope';
import {AdoptDialog, DeleteResource, IdLink, JsonBlock, LifecycleBadge, OperationsTable, SyncHealth} from '../resources/shared';

export function SelectorSummary({ws}: {ws: WorkspaceResource}) {
  const {t} = useI18n();
  const selector = effectiveSelector(ws.desired.workspace);
  if (!selector) return <span className="text-secondary">{t('No cluster selected')}</span>;
  return (
    <span className="row">
      {Object.entries(selector.matchLabels ?? {}).map(([k, v]) => (
        <code key={k}>
          {k}={v}
        </code>
      ))}
      {(selector.matchExpressions ?? []).map((e, i) => (
        <code key={i}>
          {e.key} {e.operator} {(e.values ?? []).join(',')}
        </code>
      ))}
    </span>
  );
}

export function WorkspaceListPage() {
  const {t} = useI18n();
  const {user} = useSession();
  const {inScope} = useScope();
  const navigate = useNavigate();
  const query = useWorkspaces();
  const apps = useApplications();
  const [search, setSearch] = useState('');
  const [removing, setRemoving] = useState<WorkspaceResource | null>(null);
  const writable = can(user, 'workspace', 'write');
  const appCount = (id: string) => (apps.data ?? []).filter((a) => a.parentId === id).length;

  return (
    <>
      <PageHeader
        title={t('Workspaces')}
        description={t('Namespaces provisioned on the clusters selected by labels.')}
        actions={
          writable && (
            <Button variant="primary" icon="plus" onClick={() => navigate('/workspaces/new')}>
              {t('Create workspace')}
            </Button>
          )
        }
      />
      <div className="toolbar">
        <Field label={t('Search')}>
          <Input type="search" value={search} placeholder={t('Name, namespace or ID')} onChange={(e) => setSearch(e.target.value)} />
        </Field>
      </div>
      <Card flush>
        <QueryState query={query}>
          {(items) => {
            const q = search.trim().toLowerCase();
            const rows = items.filter(
              (w) =>
                (w.state === 'unassigned' || inScope(w.moduleId)) &&
                (!q || w.name.toLowerCase().includes(q) || w.id.includes(q) || (w.desired.workspace.namespace ?? '').includes(q)),
            );
            return (
              <DataTable
                caption={t('Workspaces')}
                rows={rows}
                rowKey={(w) => w.id}
                onRowClick={(w) => navigate(`/workspaces/${w.id}`)}
                empty={<Empty title={items.length ? t('No matching workspaces') : t('No workspaces yet')} />}
                columns={[
                  {
                    key: 'name',
                    header: t('Name'),
                    sortValue: (w) => w.name,
                    render: (w) => (
                      <div className="stack" style={{gap: 0}}>
                        <Link to={`/workspaces/${w.id}`} onClick={(e) => e.stopPropagation()}>
                          {w.name}
                        </Link>
                        <span className="text-small text-secondary mono">{w.id}</span>
                      </div>
                    ),
                  },
                  {key: 'namespace', header: t('Namespace'), sortValue: (w) => w.desired.workspace.namespace ?? '', render: (w) => <code>{w.desired.workspace.namespace}</code>},
                  {key: 'selector', header: t('Cluster selection'), render: (w) => <SelectorSummary ws={w} />},
                  {
                    key: 'status',
                    header: t('Status'),
                    render: (w) => (
                      <span className="row">
                        <SyncHealth resource={w} />
                        <LifecycleBadge state={w.state} />
                      </span>
                    ),
                  },
                  {key: 'clusters', header: t('Clusters'), render: (w) => w.observed.workspace?.appliedClusters?.length ?? 0},
                  {key: 'apps', header: t('Applications'), sortValue: (w) => appCount(w.id), render: (w) => appCount(w.id)},
                  {
                    key: 'actions',
                    header: <span className="visually-hidden">{t('Actions')}</span>,
                    className: 'table__actions',
                    render: (w) => (
                      <ActionsMenu
                        label={t('Actions for {name}', {name: w.name})}
                        actions={[
                          {label: t('Edit'), icon: 'edit', hidden: !writable || w.state === 'unassigned', onSelect: () => navigate(`/workspaces/${w.id}/edit`)},
                          {
                            label: t('Delete'),
                            icon: 'trash',
                            danger: true,
                            hidden: !writable || w.state === 'unassigned',
                            disabled: appCount(w.id) > 0,
                            onSelect: () => setRemoving(w),
                          },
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
        <DeleteResource resource={removing} open onOpenChange={(open) => !open && setRemoving(null)} remove={endpoints.deleteWorkspace} listPath="/workspaces" />
      )}
    </>
  );
}

export function WorkspaceDetailPage() {
  const {id} = useParams();
  const query = useWorkspace(id);
  return <QueryState query={query}>{(ws) => <WorkspaceDetail ws={ws} />}</QueryState>;
}

function WorkspaceDetail({ws}: {ws: WorkspaceResource}) {
  const {t, locale} = useI18n();
  const {user} = useSession();
  const navigate = useNavigate();
  const apps = useApplications();
  const [removing, setRemoving] = useState(false);
  const [adopting, setAdopting] = useState(false);
  const unassigned = ws.state === 'unassigned';
  const writable = can(user, 'workspace', 'write');
  const children = (apps.data ?? []).filter((a) => a.parentId === ws.id);
  const observed = ws.observed.workspace;
  const projects = useAllProjects(adopting);

  return (
    <>
      <PageHeader
        breadcrumb={<Link to="/workspaces">{t('Workspaces')}</Link>}
        title={
          <span className="row">
            {ws.name}
            <SyncHealth resource={ws} />
            <LifecycleBadge state={ws.state} />
          </span>
        }
        description={<code>{ws.id}</code>}
        actions={
          <>
            {unassigned && isAdmin(user) && (
              <Button variant="primary" icon="adopt" onClick={() => setAdopting(true)}>
                {t('Adopt')}
              </Button>
            )}
            {!unassigned && writable && (
              <Button icon="edit" onClick={() => navigate(`/workspaces/${ws.id}/edit`)}>
                {t('Edit')}
              </Button>
            )}
            {!unassigned && writable && (
              <Button icon="trash" disabled={children.length > 0} onClick={() => setRemoving(true)}>
                {t('Delete')}
              </Button>
            )}
          </>
        }
      />
      {children.length > 0 && writable && !unassigned && (
        <div style={{marginBlockEnd: 'var(--spacing-l)'}}>
          <Message>{t('Delete the applications in this workspace before deleting it.')}</Message>
        </div>
      )}
      <Tabs
        label={t('Workspace sections')}
        items={[
          {
            value: 'overview',
            label: t('Overview'),
            content: (
              <div className="grid-2">
                <Card title={t('Summary')}>
                  <dl className="meta">
                    <dt>{t('Namespace')}</dt>
                    <dd>
                      <code>{ws.desired.workspace.namespace}</code>
                    </dd>
                    <dt>{t('Project')}</dt>
                    <dd>{ws.projectId ? <Link to={`/organization/projects?selected=${ws.projectId}`}>{ws.projectId}</Link> : '—'}</dd>
                    <dt>{t('Module')}</dt>
                    <dd>{ws.moduleId ? <Link to={`/organization/modules?selected=${ws.moduleId}`}>{ws.moduleId}</Link> : '—'}</dd>
                    <dt>{t('Cluster selection')}</dt>
                    <dd>
                      <SelectorSummary ws={ws} />
                    </dd>
                    <dt>{t('Source')}</dt>
                    <dd>{ws.source}</dd>
                    <dt>{t('Observed at')}</dt>
                    <dd>{formatTime(ws.observedAt, locale)}</dd>
                  </dl>
                </Card>
                <Card title={t('Cluster provisioning')}>
                  {observed ? (
                    <div className="stack">
                      <div className="row">
                        {(observed.appliedClusters ?? []).map((c) => (
                          <Badge key={c} tone="success" icon="success">
                            {c}
                          </Badge>
                        ))}
                        {(observed.appliedClusters ?? []).length === 0 && <span className="text-secondary">{t('Not provisioned on any cluster yet')}</span>}
                      </div>
                      {(observed.failedClusters ?? []).map((f) => (
                        <Message key={f.name} tone="danger" title={f.name}>
                          <span>{f.message}</span>
                          <span className="text-small text-secondary">{formatTime(f.lastTransitionTime, locale)}</span>
                        </Message>
                      ))}
                    </div>
                  ) : (
                    <Empty title={t('Not observed yet')}>{t('Status appears after the engine reports it.')}</Empty>
                  )}
                </Card>
              </div>
            ),
          },
          {
            value: 'apps',
            label: t('Applications ({count})', {count: children.length}),
            content: (
              <Card
                flush
                title={t('Applications')}
                actions={
                  can(user, 'application', 'write') &&
                  !unassigned && (
                    <Button icon="plus" onClick={() => navigate(`/applications/new?workspaceId=${ws.id}`)}>
                      {t('Deploy application')}
                    </Button>
                  )
                }
              >
                <DataTable
                  caption={t('Applications')}
                  rows={children}
                  rowKey={(a) => a.id}
                  onRowClick={(a) => navigate(`/applications/${a.id}`)}
                  empty={<Empty title={t('No applications in this workspace')} />}
                  columns={[
                    {key: 'name', header: t('Name'), render: (a) => <Link to={`/applications/${a.id}`}>{a.name}</Link>},
                    {key: 'kind', header: t('Workload'), render: (a) => <Badge>{a.desired.application.workload.kind}</Badge>},
                    {key: 'status', header: t('Status'), render: (a) => <SyncHealth resource={a} />},
                    {key: 'id', header: t('ID'), render: (a) => <IdLink id={a.id} />},
                  ]}
                />
              </Card>
            ),
          },
          {value: 'desired', label: t('Desired state'), content: <JsonBlock value={ws.desired} label={t('Desired state')} />},
          {value: 'observed', label: t('Observed state'), content: <JsonBlock value={ws.observed} label={t('Observed state')} />},
          {value: 'operations', label: t('Operations'), content: <OperationsTable resourceId={ws.id} />},
        ]}
      />
      <DeleteResource resource={ws} open={removing} onOpenChange={setRemoving} remove={endpoints.deleteWorkspace} listPath="/workspaces" />
      <AdoptDialog
        open={adopting}
        onOpenChange={setAdopting}
        title={t('Adopt {name}', {name: ws.name})}
        parentLabel={t('Project')}
        parents={(projects.data ?? []).map((p) => ({value: p.id, label: p.name}))}
        adopt={(projectId, key) => endpoints.adoptExistingWorkspace(ws.id, projectId, key)}
      />
    </>
  );
}
