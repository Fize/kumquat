import {Fragment, useState} from 'react';
import {Link, useNavigate, useParams, useSearchParams} from 'react-router-dom';
import {endpoints} from '../../api/endpoints';
import {keys, useApplication, useApplications, useSubmit, useWorkspaces} from '../../api/queries';
import type {ApplicationDesired, ApplicationResource, ClusterApplicationStatus, Operation} from '../../api/types';
import {useI18n} from '../../i18n';
import {can, isAdmin} from '../../lib/permissions';
import {formatTime} from '../../lib/format';
import {configDir} from '../../lib/desired';
import {
  ActionsMenu,
  Button,
  Card,
  DataTable,
  Dialog,
  Empty,
  Field,
  Input,
  Message,
  NumberInput,
  PageHeader,
  QueryState,
  Select,
  StatusBadge,
  Tabs,
  Tag,
  needsAttention,
} from '../../design';
import {useSession} from '../../app/session';
import {useScope} from '../../app/scope';
import {
  AdoptDialog,
  Conditions,
  DeleteResource,
 
  IdLink,
  OperationsTable,
  ProjectLink,
  ResourceStatus,
  Revisions,
  SubmitError,
  useAccepted,
} from '../resources/shared';
import {AffinitySummary, RequirementsText, RolloutSummary, SelectorText, TolerationsText} from '../resources/specViews';

const scalable = new Set(['Deployment', 'StatefulSet', 'ReplicaSet']);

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
  const [params, setParams] = useSearchParams();
  const [search, setSearch] = useState('');
  const filter = params.get('show') ?? '';
  const setFilter = (show: string) => setParams(show ? {show} : {}, {replace: true});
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
              {value: 'progressing', label: t('Rolling out')},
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
                (filter !== 'attention' || needsAttention(a.status)) &&
                (filter !== 'progressing' || a.status.phase === 'Progressing' || a.status.phase === 'Paused') &&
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
                  {key: 'status', header: t('Status'), sortValue: (a) => a.status.phase, render: (a) => <ResourceStatus resource={a} />},
                  {key: 'kind', header: t('Workload'), sortValue: (a) => a.desired.application.workload.kind, render: (a) => <Tag>{a.desired.application.workload.kind}</Tag>},
                  {key: 'workspace', header: t('Workspace'), sortValue: (a) => workspaceName(a.parentId), render: (a) => workspaceName(a.parentId)},
                  {key: 'replicas', header: t('Ready'), render: replicaText},
                  {key: 'clusters', header: t('Clusters'), sortValue: (a) => a.observed.application?.clusters?.length ?? 0, render: (a) => a.observed.application?.clusters?.length ?? 0},
                  {key: 'revision', header: t('Revision'), sortValue: (a) => a.revision, render: (a) => `#${a.revision}`},
                  {
                    key: 'actions',
                    header: <span className="visually-hidden">{t('Actions')}</span>,
                    className: 'table__actions',
                    render: (a) => (
                      <ActionsMenu
                        label={t('Actions for {name}', {name: a.name})}
                        actions={[
                          {label: t('Edit'), icon: 'edit', hidden: !writable || a.state === 'unassigned', onSelect: () => navigate(`/applications/${a.id}/edit`)},
                          {label: t('Delete'), icon: 'trash', danger: true, hidden: !writable || a.state === 'unassigned', onSelect: () => setRemoving(a)},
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

// promotable reports whether some cluster waits at a step the desired state
// has not approved yet; the API applies the same rule.
function promotable(app: ApplicationResource): boolean {
  const control = app.desired.application.rolloutStrategy?.control;
  const next = Math.max(0, ...(app.observed.application?.clusters ?? []).filter((c) => c.rollout?.phase === 'Paused').map((c) => (c.rollout?.currentStep ?? 0) + 1));
  return next > 0 && (control?.approvedStep ?? 0) < next;
}

type Action = 'scale' | 'restart' | 'pause' | 'resume' | 'promote';

function ApplicationDetail({app}: {app: ApplicationResource}) {
  const {t, locale} = useI18n();
  const {user} = useSession();
  const navigate = useNavigate();
  const workspaces = useWorkspaces();
  const [removing, setRemoving] = useState(false);
  const [adopting, setAdopting] = useState(false);
  const [action, setAction] = useState<Action | null>(null);
  const observed = app.observed.application;
  const desired = app.desired.application;
  const unassigned = app.state === 'unassigned';
  const managed = !unassigned && app.source === 'api' && app.syncState !== 'deleting';
  const writable = managed && can(user, 'application', 'write');
  const workspace = workspaces.data?.find((w) => w.id === app.parentId);
  const rollout = desired.rolloutStrategy;
  const paused = !!rollout?.control?.paused;
  const canPromote = !!rollout && !paused && promotable(app);

  return (
    <>
      <PageHeader
        breadcrumb={<Link to="/applications">{t('Applications')}</Link>}
        title={
          <span className="row">
            {app.name}
            <ResourceStatus resource={app} />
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
            {writable && canPromote && (
              <Button variant="primary" icon="promote" onClick={() => setAction('promote')}>
                {t('Promote')}
              </Button>
            )}
            {writable && (
              <Button icon="edit" onClick={() => navigate(`/applications/${app.id}/edit`)}>
                {t('Edit')}
              </Button>
            )}
            {writable && (
              <ActionsMenu
                label={t('More actions for {name}', {name: app.name})}
                actions={[
                  {label: t('Scale'), icon: 'scale', hidden: !scalable.has(desired.workload.kind), onSelect: () => setAction('scale')},
                  {label: t('Restart'), icon: 'refresh', onSelect: () => setAction('restart')},
                  {label: t('Pause rollout'), icon: 'pause', hidden: !rollout || paused, onSelect: () => setAction('pause')},
                  {label: t('Resume rollout'), icon: 'play', hidden: !rollout || !paused, onSelect: () => setAction('resume')},
                  {label: t('Delete'), icon: 'trash', danger: true, onSelect: () => setRemoving(true)},
                ]}
              />
            )}
          </>
        }
      />
      <StatusMessage app={app} canPromote={writable && canPromote} paused={paused} onPromote={() => setAction('promote')} onResume={() => setAction('resume')} />
      <Tabs
        label={t('Application sections')}
        items={[
          {
            value: 'overview',
            label: t('Overview'),
            content: (
              <div className="stack">
                <div className="grid-2">
                  <Card title={t('Summary')}>
                    <dl className="meta">
                      <dt>{t('Workspace')}</dt>
                      <dd>{workspace ? <Link to={`/workspaces/${workspace.id}`}>{workspace.name}</Link> : <IdLink id={app.parentId} />}</dd>
                      <dt>{t('Project')}</dt>
                      <dd>
                        <ProjectLink id={app.projectId} />
                      </dd>
                      <dt>{t('Workload')}</dt>
                      <dd>
                        <Tag>{desired.workload.kind}</Tag>
                      </dd>
                      <dt>{t('Images')}</dt>
                      <dd className="mono">{desired.template.containers.map((c) => c.image).join(', ')}</dd>
                      <dt>{t('Revision')}</dt>
                      <dd>#{app.revision}</dd>
                      <dt>{t('Source')}</dt>
                      <dd>
                        <Tag>{app.source}</Tag>
                      </dd>
                    </dl>
                  </Card>
                  <Card title={t('Runtime')}>
                    {observed ? (
                      <dl className="meta">
                        <dt>{t('Ready replicas')}</dt>
                        <dd>
                          <ReplicaBar ready={observed.globalReadyReplicas} total={observed.globalReplicas} />
                        </dd>
                        {desired.replicas !== undefined && (
                          <>
                            <dt>{t('Desired replicas')}</dt>
                            <dd>{desired.replicas}</dd>
                          </>
                        )}
                        <dt>{t('Clusters')}</dt>
                        <dd>{observed.clusters?.length ?? 0}</dd>
                        <dt>{t('Observed at')}</dt>
                        <dd>{formatTime(app.observedAt, locale)}</dd>
                      </dl>
                    ) : (
                      <Empty title={t('Not observed yet')}>{t('Status appears after the engine reports it.')}</Empty>
                    )}
                  </Card>
                </div>
                <Card title={t('Conditions')} flush>
                  <Conditions conditions={observed?.conditions} />
                </Card>
              </div>
            ),
          },
          {
            value: 'runtime',
            label: t('Clusters'),
            content: <ClusterRuntime clusters={observed?.clusters ?? []} rollout={!!rollout} />,
          },
          {
            value: 'configuration',
            label: t('Configuration'),
            content: <Configuration app={app} />,
          },
          {
            value: 'revisions',
            label: t('Revisions'),
            content: <Revisions kind="application" resource={app} writable={writable} />,
          },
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
      {action === 'scale' && <ScaleDialog app={app} onClose={() => setAction(null)} />}
      {action && action !== 'scale' && <ActionDialog app={app} action={action} onClose={() => setAction(null)} />}
    </>
  );
}

// StatusMessage explains a status that needs a decision and offers it.
function StatusMessage({
  app,
  canPromote,
  paused,
  onPromote,
  onResume,
}: {
  app: ApplicationResource;
  canPromote: boolean;
  paused: boolean;
  onPromote: () => void;
  onResume: () => void;
}) {
  const {t} = useI18n();
  if (paused) {
    return (
      <Message tone="warning" title={t('The rollout is paused')} actions={<Button onClick={onResume}>{t('Resume rollout')}</Button>}>
        {t('Clusters hold at their current step until the rollout is resumed.')}
      </Message>
    );
  }
  if (canPromote) {
    return (
      <Message tone="info" title={t('Waiting for promotion')} actions={<Button variant="primary" onClick={onPromote}>{t('Promote')}</Button>}>
        {t('The new version runs at the current step. Check it, then promote to continue the rollout.')}
      </Message>
    );
  }
  if (needsAttention(app.status) && (app.status.message || app.status.reason)) {
    return (
      <Message tone={app.status.phase === 'Degraded' || app.status.phase === 'Stale' ? 'warning' : 'danger'} title={app.status.reason ?? app.status.phase}>
        {app.status.message}
      </Message>
    );
  }
  return null;
}

function ReplicaBar({ready, total}: {ready: number; total: number}) {
  return (
    <div className="stack stack--s" style={{minInlineSize: 120}}>
      <span>
        {ready}/{total}
      </span>
      <div className="bar" role="presentation">
        <div className={`bar__fill ${ready < total ? 'bar__fill--warning' : ''}`} style={{inlineSize: `${total ? (100 * ready) / total : 0}%`}} />
      </div>
    </div>
  );
}

function ClusterRuntime({clusters, rollout}: {clusters: ClusterApplicationStatus[]; rollout: boolean}) {
  const {t} = useI18n();
  return (
    <Card flush>
      <DataTable
        caption={t('Clusters')}
        rows={clusters}
        rowKey={(c) => c.clusterName}
        empty={<Empty title={t('Not placed on any cluster yet')}>{t('Placement appears after the engine schedules the application.')}</Empty>}
        columns={[
          {key: 'cluster', header: t('Cluster'), sortValue: (c) => c.clusterName, render: (c) => c.clusterName},
          {key: 'phase', header: t('Status'), render: (c) => <StatusBadge kind="health" value={c.phase} />},
          {key: 'ready', header: t('Ready'), render: (c) => <ReplicaBar ready={c.readyReplicas} total={c.replicas} />},
          {key: 'available', header: t('Available'), render: (c) => c.availableReplicas},
          ...(rollout
            ? [
                {
                  key: 'rollout',
                  header: t('Rollout'),
                  render: (c: ClusterApplicationStatus) =>
                    c.rollout ? (
                      <span className="stack" style={{gap: 0}}>
                        <span className="row">
                          <StatusBadge kind="health" value={c.rollout.phase} />
                          <span>{t('Step {n}', {n: c.rollout.currentStep + 1})}</span>
                        </span>
                        <span className="text-small text-secondary">
                          {t('{updated} updated · {ready} ready', {updated: c.rollout.updatedReplicas, ready: c.rollout.readyReplicas})}
                        </span>
                      </span>
                    ) : (
                      '—'
                    ),
                },
              ]
            : []),
          {key: 'message', header: t('Message'), render: (c) => c.rollout?.message || c.message || '—'},
        ]}
      />
    </Card>
  );
}

function Configuration({app}: {app: ApplicationResource}) {
  const {t, locale} = useI18n();
  const d: ApplicationDesired = app.desired.application;
  return (
    <div className="stack">
      <Card title={t('Containers')} flush>
        <DataTable
          caption={t('Containers')}
          rows={d.template.containers}
          rowKey={(c) => c.name}
          columns={[
            {key: 'name', header: t('Name'), render: (c) => c.name},
            {key: 'image', header: t('Image'), render: (c) => <span className="mono">{c.image}</span>},
            {key: 'command', header: t('Command'), render: (c) => (c.command?.length || c.args?.length ? <span className="mono">{[...(c.command ?? []), ...(c.args ?? [])].join(' ')}</span> : '—')},
            {key: 'env', header: t('Environment variables'), render: (c) => c.env?.length ?? 0},
            {key: 'requests', header: t('Requests'), render: (c) => <RequirementsText list={c.resources?.requests} />},
            {key: 'limits', header: t('Limits'), render: (c) => <RequirementsText list={c.resources?.limits} />},
          ]}
        />
      </Card>
      <div className="grid-2">
        <Card title={t('Workload')}>
          <dl className="meta">
            <dt>{t('Workload kind')}</dt>
            <dd>{d.workload.kind}</dd>
            {d.replicas !== undefined && (
              <>
                <dt>{t('Replicas')}</dt>
                <dd>{d.replicas}</dd>
              </>
            )}
            {d.schedule && (
              <>
                <dt>{t('Schedule')}</dt>
                <dd className="mono">{d.schedule}</dd>
              </>
            )}
            {d.suspend && (
              <>
                <dt>{t('Suspend')}</dt>
                <dd>{t('Yes')}</dd>
              </>
            )}
            {d.resiliency && (
              <>
                <dt>{t('Minimum available')}</dt>
                <dd>{d.resiliency.minAvailable ?? '—'}</dd>
                <dt>{t('Maximum unavailable')}</dt>
                <dd>{d.resiliency.maxUnavailable ?? '—'}</dd>
              </>
            )}
            <dt>{t('Pod selector')}</dt>
            <dd>
              <SelectorText selector={d.selector} empty={t('Derived from the pod labels')} />
            </dd>
            {d.restartedAt && (
              <>
                <dt>{t('Last restart')}</dt>
                <dd>{formatTime(d.restartedAt, locale)}</dd>
              </>
            )}
          </dl>
        </Card>
        <Card title={t('Cluster scheduling')}>
          <dl className="meta">
            <dt>{t('Cluster affinity')}</dt>
            <dd>
              <AffinitySummary affinity={d.clusterAffinity} />
            </dd>
            <dt>{t('Cluster tolerations')}</dt>
            <dd>
              <TolerationsText tolerations={d.clusterTolerations} />
            </dd>
            <dt>{t('Per-cluster overrides')}</dt>
            <dd>{d.overrides?.length ? t('{count} overrides', {count: d.overrides.length}) : t('None')}</dd>
          </dl>
        </Card>
      </div>
      <Card title={t('Configuration')}>
        <dl className="meta">
          {(d.configs ?? []).map((c) => (
            <Fragment key={c.name}>
              <dt className="mono">{c.name}</dt>
              <dd>
                {c.type === 'env' ? (
                  <span className="mono">{Object.keys(c.data ?? {}).join(', ') || t('None')}</span>
                ) : (
                  <span className="mono">
                    {[...Object.keys(c.data ?? {}), ...Object.keys(c.binaryData ?? {})].map((k) => `${configDir(c)}/${k}`).join(', ') || t('None')}
                  </span>
                )}
              </dd>
            </Fragment>
          ))}
          {(d.secrets ?? []).map((s) => (
            <Fragment key={`secret/${s.name}`}>
              <dt>
                {t('Secret')} <span className="mono">{s.name}</span>
              </dt>
              <dd className="mono">{s.path}</dd>
            </Fragment>
          ))}
          {!d.configs?.length && !d.secrets?.length && (
            <>
              <dt>{t('Configs')}</dt>
              <dd>{t('None')}</dd>
            </>
          )}
        </dl>
      </Card>
      <Card title={t('Rollout strategy')}>
        <RolloutSummary strategy={d.rolloutStrategy} />
      </Card>
    </div>
  );
}

function ScaleDialog({app, onClose}: {app: ApplicationResource; onClose: () => void}) {
  const {t} = useI18n();
  const [replicas, setReplicas] = useState<number | undefined>(app.desired.application.replicas ?? 1);
  const submit = useSubmit<number>((n, key) => endpoints.scaleApplication(app.id, n, key), {
    invalidate: [keys.applications],
    onAccepted: useAccepted(onClose),
  });
  return (
    <Dialog
      open
      onOpenChange={(open) => !open && onClose()}
      title={t('Scale {name}', {name: app.name})}
      description={t('Sets the total replicas across all clusters. The change is a new revision you can roll back.')}
      actions={
        <>
          <Button onClick={onClose}>{t('Cancel')}</Button>
          <Button variant="primary" disabled={replicas === undefined || replicas < 0 || submit.isPending} onClick={() => submit.submit(replicas!)}>
            {t('Scale')}
          </Button>
        </>
      }
    >
      <Field label={t('Replicas')} required hint={t('Currently {n}.', {n: app.desired.application.replicas ?? 0})}>
        <NumberInput min={0} value={replicas} onChange={setReplicas} />
      </Field>
      <SubmitError submit={submit} />
    </Dialog>
  );
}

const actionCopy = {
  restart: {
    title: 'Restart {name}?',
    body: 'Every pod is replaced once, as a rolling restart on every cluster.',
    confirm: 'Restart',
    run: endpoints.restartApplication,
  },
  pause: {
    title: 'Pause the rollout of {name}?',
    body: 'Clusters hold at their current step until the rollout is resumed.',
    confirm: 'Pause rollout',
    run: endpoints.pauseApplicationRollout,
  },
  resume: {
    title: 'Resume the rollout of {name}?',
    body: 'Clusters continue from the step they hold at.',
    confirm: 'Resume rollout',
    run: endpoints.resumeApplicationRollout,
  },
  promote: {
    title: 'Promote {name}?',
    body: 'Approves the step the clusters wait at; the rollout continues to the next pause or completes.',
    confirm: 'Promote',
    run: endpoints.promoteApplicationRollout,
  },
} as const;

function ActionDialog({app, action, onClose}: {app: ApplicationResource; action: Exclude<Action, 'scale'>; onClose: () => void}) {
  const {t} = useI18n();
  const copy = actionCopy[action];
  const submit = useSubmit<void>((_, key): Promise<Operation> => copy.run(app.id, key), {
    invalidate: [keys.applications],
    onAccepted: useAccepted(onClose),
  });
  return (
    <Dialog
      open
      onOpenChange={(open) => !open && onClose()}
      title={t(copy.title, {name: app.name})}
      description={t(copy.body)}
      actions={
        <>
          <Button onClick={onClose}>{t('Cancel')}</Button>
          <Button variant="primary" disabled={submit.isPending} onClick={() => submit.submit()}>
            {t(copy.confirm)}
          </Button>
        </>
      }
    >
      <SubmitError submit={submit} />
    </Dialog>
  );
}

