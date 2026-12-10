import {useState} from 'react';
import {Link, useNavigate, useParams, useSearchParams} from 'react-router-dom';
import {endpoints} from '../../api/endpoints';
import {useAllProjects, useApplications, useWorkspace, useWorkspaces} from '../../api/queries';
import type {ApplicationResource, WorkspaceResource} from '../../api/types';
import {useI18n} from '../../i18n';
import {can, isAdmin} from '../../lib/permissions';
import {effectiveSelector} from '../../lib/desired';
import {formatTime, relativeTime} from '../../lib/format';
import {
  ActionsMenu,
  Badge,
  Button,
  Card,
  CopyId,
  DataTable,
  Empty,
  Field,
  Input,
  Message,
  PageHeader,
  QueryState,
  Select,
  Tabs,
  Tag,
  needsAttention,
} from '../../design';
import {useSession} from '../../app/session';
import {useScope} from '../../app/scope';
import {useTab} from '../../app/urlState';
import {
  AdoptDialog,
  Conditions,
  DeleteResource,
 
  IdLink,
  ModuleLink,
  ProjectLink,
  ResourceStatus,
  Revisions,
} from '../resources/shared';
import {PodsPanel} from '../resources/pods';
import {ConstraintsView, SelectorText} from '../resources/specViews';
import {NEARLY_FULL, usageRatio} from '../../lib/desired';

export function SelectorSummary({ws}: {ws: WorkspaceResource}) {
  const {t} = useI18n();
  return <SelectorText selector={effectiveSelector(ws.desired.workspace) ?? undefined} empty={t('No cluster selected')} />;
}

export function WorkspaceListPage() {
  const {t} = useI18n();
  const {user} = useSession();
  const {inScope} = useScope();
  const navigate = useNavigate();
  const query = useWorkspaces();
  const apps = useApplications();
  const [search, setSearch] = useState('');
  const [params, setParams] = useSearchParams();
  const filter = params.get('show') ?? '';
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
        <Field label={t('Show')}>
          <Select
            value={filter}
            onChange={(show) => setParams(show ? {show} : {}, {replace: true})}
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
          {(items) => {
            const q = search.trim().toLowerCase();
            const rows = items.filter(
              (w) =>
                (w.state === 'unassigned' || inScope(w.moduleId)) &&
                (filter !== 'attention' || needsAttention(w.status)) &&
                (filter !== 'unassigned' || w.state === 'unassigned') &&
                (!q || w.name.toLowerCase().includes(q) || w.id.includes(q) || (w.desired.workspace.namespace ?? '').includes(q)),
            );
            return (
              <DataTable
                caption={t('Workspaces')}
                rows={rows}
                rowKey={(w) => w.id}
                onRowClick={(w) => navigate(`/workspaces/${w.id}`)}
                empty={
                  <Empty title={items.length ? t('No matching workspaces') : t('No workspaces yet')}>
                    {items.length === 0 &&
                      (writable ? (
                        <Link to="/workspaces/new">{t('Create the first workspace: applications run in one.')}</Link>
                      ) : (
                        <span>{t('Applications run in a workspace. Ask an administrator for one.')}</span>
                      ))}
                  </Empty>
                }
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
                  {key: 'status', header: t('Status'), sortValue: (w) => w.status.phase, render: (w) => <ResourceStatus resource={w} />},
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

const workspaceTabs = ['overview', 'apps', 'runtime', 'configuration', 'history'] as const;

function WorkspaceDetail({ws}: {ws: WorkspaceResource}) {
  const [tab, setTab] = useTab(workspaceTabs);
  const {t, locale} = useI18n();
  const {user} = useSession();
  const navigate = useNavigate();
  const apps = useApplications();
  const [removing, setRemoving] = useState(false);
  const [adopting, setAdopting] = useState(false);
  const unassigned = ws.state === 'unassigned';
  const writable = can(user, 'workspace', 'write') && ws.source === 'api' && ws.syncState !== 'deleting';
  const children = (apps.data ?? []).filter((a) => a.parentId === ws.id);
  const observed = ws.observed.workspace;
  const projects = useAllProjects(adopting);
  const notTrue = (observed?.conditions ?? []).filter((c) => c.status !== 'True');

  return (
    <>
      <PageHeader
        breadcrumb={<Link to="/workspaces">{t('Workspaces')}</Link>}
        title={
          <span className="row">
            {ws.name}
            <ResourceStatus resource={ws} />
          </span>
        }
        description={<CopyId value={ws.id} />}
        actions={
          <>
            {!unassigned && can(user, 'application', 'write') && (
              <Button variant="primary" icon="plus" onClick={() => navigate(`/applications/new?workspaceId=${ws.id}`)}>
                {t('Deploy application')}
              </Button>
            )}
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
        value={tab}
        onChange={(v) => setTab(v)}
        items={[
          {
            value: 'overview',
            label: t('Overview'),
            content: (
              <div className="stack">
                <AppHealth apps={children} onOpen={() => setTab('apps')} />
              <div className="grid-2">
                <Card title={t('Summary')}>
                  <dl className="meta">
                    <dt>{t('Namespace')}</dt>
                    <dd>
                      <code>{ws.desired.workspace.namespace}</code>
                    </dd>
                    <dt>{t('Project')}</dt>
                    <dd>
                      <ProjectLink id={ws.projectId} />
                    </dd>
                    <dt>{t('Module')}</dt>
                    <dd>
                      <ModuleLink id={ws.moduleId} />
                    </dd>
                    <dt>{t('Cluster selection')}</dt>
                    <dd>
                      <SelectorSummary ws={ws} />
                    </dd>
                    <dt>{t('Revision')}</dt>
                    <dd>#{ws.revision}</dd>
                    <dt>{t('Source')}</dt>
                    <dd>
                      <Tag>{ws.source}</Tag>
                    </dd>
                    <dt>{t('Observed at')}</dt>
                    <dd title={formatTime(ws.observedAt, locale)}>{relativeTime(ws.observedAt, locale)}</dd>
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
                <QuotaUsage ws={ws} />
                {notTrue.length > 0 && (
                  <Card title={t('Conditions not met')} flush>
                    <Conditions conditions={notTrue} />
                  </Card>
                )}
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
                  empty={
                    <Empty title={t('No applications in this workspace')}>
                      {can(user, 'application', 'write') && !unassigned && <Link to={`/applications/new?workspaceId=${ws.id}`}>{t('Deploy the first application')}</Link>}
                    </Empty>
                  }
                  columns={[
                    {key: 'name', header: t('Name'), render: (a) => <Link to={`/applications/${a.id}`}>{a.name}</Link>},
                    {key: 'kind', header: t('Workload'), render: (a) => <Tag>{a.desired.application.workload.kind}</Tag>},
                    {key: 'status', header: t('Status'), render: (a) => <ResourceStatus resource={a} />},
                    {key: 'id', header: t('ID'), render: (a) => <IdLink id={a.id} />},
                  ]}
                />
              </Card>
            ),
          },
          {value: 'runtime', label: t('Runtime'), content: <PodsPanel scope="workspace" id={ws.id} />},
          {
            value: 'configuration',
            label: t('Configuration'),
            content: (
              <div className="stack">
                <Card title={t('Cluster selection')}>
                  <SelectorSummary ws={ws} />
                </Card>
                <Card title={t('Resource constraints')}>
                  <ConstraintsView constraints={ws.desired.workspace.resourceConstraints} />
                </Card>
              </div>
            ),
          },
          {value: 'history', label: t('Change history'), content: <Revisions kind="workspace" resource={ws} writable={writable && !unassigned} />},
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

// QuotaUsage shows, per cluster, how much of the workspace quota the
// namespace uses there.
function QuotaUsage({ws}: {ws: WorkspaceResource}) {
  const {t} = useI18n();
  const quota = ws.observed.workspace?.quota ?? [];
  if (!quota.length) {
    return (
      <Card title={t('Quota usage')}>
        <Empty title={t('No quota reported')}>
          {ws.desired.workspace.resourceConstraints?.quota ? t('Usage appears after the engine reports it.') : t('This workspace sets no quota. Edit it to add one.')}
        </Empty>
      </Card>
    );
  }
  return (
    <Card title={t('Quota usage')}>
    <div className="grid-2">
      {quota.map((q) => (
        <div key={q.cluster} className="stack stack--s">
          <strong>{q.cluster}</strong>
          <div className="stack stack--s">
            {Object.entries(q.hard ?? {}).map(([name, hard]) => {
              const used = q.used?.[name] ?? '0';
              const ratio = usageRatio(used, hard);
              return (
                <div key={name} className="meter">
                  <span className="mono text-small">{name}</span>
                  <div className="bar" role="meter" aria-label={name} aria-valuemin={0} aria-valuemax={100} aria-valuenow={ratio === null ? undefined : Math.round(ratio * 100)}>
                    <div className={`bar__fill ${ratio !== null && ratio >= NEARLY_FULL ? 'bar__fill--warning' : ''}`} style={{inlineSize: `${(ratio ?? 0) * 100}%`}} />
                  </div>
                  <span className="mono text-small">
                    {used} / {hard}
                  </span>
                </div>
              );
            })}
          </div>
        </div>
      ))}
    </div>
    </Card>
  );
}

// AppHealth sums up the workspace's applications and names the ones that
// need a look.
function AppHealth({apps, onOpen}: {apps: ApplicationResource[]; onOpen: () => void}) {
  const {t} = useI18n();
  const troubled = apps.filter((a) => needsAttention(a.status));
  const rolling = apps.filter((a) => a.status.phase === 'Progressing');
  return (
    <Card title={t('Applications')} actions={<button type="button" className="link-button" onClick={onOpen}>{t('All applications ({count})', {count: apps.length})}</button>}>
      {apps.length === 0 ? (
        <span className="text-secondary">{t('No applications in this workspace')}</span>
      ) : (
        <div className="stack stack--s">
          <span>
            {t('{healthy} healthy · {rolling} rolling out · {troubled} need attention', {
              healthy: apps.length - troubled.length - rolling.length,
              rolling: rolling.length,
              troubled: troubled.length,
            })}
          </span>
          {troubled.map((a) => (
            <span key={a.id} className="row">
              <Link to={`/applications/${a.id}?tab=runtime`}>{a.name}</Link>
              <ResourceStatus resource={a} />
              <span className="text-secondary text-small">{a.status.message || a.status.reason}</span>
            </span>
          ))}
        </div>
      )}
    </Card>
  );
}
