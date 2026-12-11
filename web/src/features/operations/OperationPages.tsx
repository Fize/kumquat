import {useState} from 'react';
import {Link, useNavigate, useParams, useSearchParams} from 'react-router-dom';
import {endpoints, type OperationFilter} from '../../api/endpoints';
import {keys, useOperation, useOperations, useSave} from '../../api/queries';
import type {Operation, OperationEvent} from '../../api/types';
import {useI18n, type MessageKey} from '../../i18n';
import {formatTime, relativeTime, resourcePath} from '../../lib/format';
import {can} from '../../lib/permissions';
import {Button, Card, DataTable, Empty, ErrorMessage, Field, Message, PageHeader, Pagination, QueryState, Select, StatusBadge, Tag, useToast} from '../../design';
import {useSession} from '../../app/session';
import {ActionLabel, actionLabels, Breadcrumb, IdLink, type Crumb} from '../resources/shared';

const SIZE = 20;

const kindOptions: {value: string; label: MessageKey}[] = [
  {value: 'application', label: 'Application'},
  {value: 'workspace', label: 'Workspace'},
  {value: 'cluster', label: 'Cluster'},
];
const stateOptions: {value: string; label: MessageKey}[] = [
  {value: 'pending', label: 'Pending'},
  {value: 'running', label: 'Running'},
  {value: 'retrying', label: 'Retrying'},
  {value: 'succeeded', label: 'Succeeded'},
  {value: 'failed', label: 'Failed'},
];
const actionOptions = ['apply', 'configure', 'delete', 'adopt', 'adopt-existing', 'scale', 'restart', 'rollout-pause', 'rollout-resume', 'rollout-promote', 'rollback'];

export function OperationListPage() {
  const {t, locale} = useI18n();
  const navigate = useNavigate();
  const [params, setParams] = useSearchParams();
  const filter = {
    resourceId: params.get('resourceId') ?? undefined,
    state: (params.get('state') ?? undefined) as OperationFilter['state'],
    kind: (params.get('kind') ?? undefined) as OperationFilter['kind'],
    action: (params.get('action') ?? undefined) as OperationFilter['action'],
    actor: (params.get('actor') === 'me' ? 'me' : undefined) as OperationFilter['actor'],
  };
  const [page, setPage] = useState(1);
  const query = useOperations({...filter, page, size: SIZE});
  const set = (name: keyof typeof filter, value: string) => {
    const next = new URLSearchParams(params);
    if (value) next.set(name, value);
    else next.delete(name);
    setPage(1);
    setParams(next, {replace: true});
  };
  const filtered = Object.values(filter).some(Boolean);

  return (
    <>
      <PageHeader title={t('Operation log')} description={t('Asynchronous changes to applications, workspaces and clusters within your module scope.')} />
      <div className="toolbar">
        <Field label={t('Status')}>
          <Select value={filter.state ?? ''} onChange={(v) => set('state', v)} options={[{value: '', label: t('All')}, ...stateOptions.map((o) => ({value: o.value, label: t(o.label)}))]} />
        </Field>
        <Field label={t('Kind')}>
          <Select value={filter.kind ?? ''} onChange={(v) => set('kind', v)} options={[{value: '', label: t('All')}, ...kindOptions.map((o) => ({value: o.value, label: t(o.label)}))]} />
        </Field>
        <Field label={t('Submitted by')}>
          <Select
            value={filter.actor ?? ''}
            onChange={(v) => set('actor', v)}
            options={[
              {value: '', label: t('Anyone')},
              {value: 'me', label: t('Me')},
            ]}
          />
        </Field>
        <Field label={t('Action')}>
          <Select
            value={filter.action ?? ''}
            onChange={(v) => set('action', v)}
            options={[{value: '', label: t('All')}, ...actionOptions.map((a) => ({value: a, label: actionLabels[a] ? `${t(actionLabels[a])} (${a})` : a}))]}
          />
        </Field>
        {filter.resourceId && (
          <Field label={t('Resource')}>
            <Tag>
              <span className="mono">{filter.resourceId}</span>
            </Tag>
          </Field>
        )}
        {filtered && (
          <Button variant="subtle" onClick={() => setParams({}, {replace: true})}>
            {t('Clear filter')}
          </Button>
        )}
      </div>
      <Card flush>
        <QueryState query={query}>
          {(data) => (
            <>
              <DataTable
                caption={t('Operations')}
                rows={data.list}
                rowKey={(op) => op.id}
                onRowClick={(op) => navigate(`/operations/${op.id}`)}
                empty={<Empty title={filtered ? t('No matching operations') : t('No operations yet')} />}
                columns={[
                  {
                    key: 'action',
                    header: t('Action'),
                    render: (op) => (
                      <Link to={`/operations/${op.id}`} onClick={(e) => e.stopPropagation()}>
                        <ActionLabel action={op.action} />
                      </Link>
                    ),
                  },
                  {key: 'state', header: t('Status'), render: (op) => <StatusBadge kind="operation" value={op.state} />},
                  {key: 'resource', header: t('Resource'), render: (op) => <ResourceRef op={op} />},
                  {key: 'actor', header: t('By'), render: (op) => op.actor ?? '—'},
                  {key: 'created', header: t('Created'), render: (op) => relativeTime(op.createdAt, locale)},
                  {key: 'error', header: t('Error'), render: (op) => (op.error ? <span className="text-danger">{op.error}</span> : '—')},
                ]}
              />
              {data.total > SIZE && <Pagination page={page} size={SIZE} total={data.total} onPage={setPage} />}
            </>
          )}
        </QueryState>
      </Card>
    </>
  );
}

function ResourceRef({op}: {op: Operation}) {
  const {t} = useI18n();
  const kind = kindOptions.find((k) => k.value === op.resourceKind);
  const path = resourcePath(op.resourceId);
  const name = op.resourceName ?? op.resourceId;
  return (
    <span className="row">
      {kind && <Tag>{t(kind.label)}</Tag>}
      {path && op.action !== 'delete' ? (
        <Link to={path} onClick={(e) => e.stopPropagation()}>
          {name}
        </Link>
      ) : (
        <span>{name}</span>
      )}
    </span>
  );
}

export function OperationDetailPage() {
  const {id} = useParams();
  const query = useOperation(id);
  return <QueryState query={query}>{(op) => <OperationDetail op={op} />}</QueryState>;
}

const eventCopy: Record<OperationEvent['type'], {label: MessageKey; dot: string}> = {
  accepted: {label: 'Accepted', dot: 'timeline__dot--done'},
  started: {label: 'Applying to the engine', dot: 'timeline__dot--done'},
  'attempt-failed': {label: 'Attempt failed', dot: 'timeline__dot--failed'},
  succeeded: {label: 'Succeeded', dot: 'timeline__dot--done'},
  failed: {label: 'Failed', dot: 'timeline__dot--failed'},
  discarded: {label: 'Discarded', dot: 'timeline__dot--failed'},
  retried: {label: 'Queued again', dot: 'timeline__dot--done'},
};

const resourceLists: Record<string, {to: string; label: MessageKey}> = {
  application: {to: '/applications', label: 'Applications'},
  workspace: {to: '/workspaces', label: 'Workspaces'},
  cluster: {to: '/clusters', label: 'Clusters'},
};

function OperationDetail({op}: {op: Operation}) {
  const {t, locale} = useI18n();
  const {user} = useSession();
  const toast = useToast();
  const done = op.state === 'succeeded' || op.state === 'failed';
  const path = resourcePath(op.resourceId);
  const retry = useSave(() => endpoints.retryOperation(op.id), [keys.operations, keys.applications, keys.workspaces, keys.clusters], () =>
    toast({tone: 'success', title: t('Operation queued again')}),
  );
  const canRetry = op.state === 'failed' && !!op.resourceKind && can(user, op.resourceKind, 'write');
  const events = op.events ?? [];
  // The trail leads back to the resource the operation changed, which is
  // where its author came from; the operation log is the fallback once the
  // resource is gone.
  const list = op.resourceKind && resourceLists[op.resourceKind];
  const gone = !path || op.action === 'delete';
  const trail: Crumb[] =
    list && !gone
      ? [{to: list.to, label: t(list.label)}, {to: path, label: op.resourceName ?? op.resourceId}]
      : can(user, 'cluster', 'read') || !list
        ? [{to: '/operations', label: t('Operation log')}]
        : [{to: list.to, label: t(list.label)}];
  return (
    <>
      <PageHeader
        breadcrumb={<Breadcrumb items={trail} />}
        title={
          <span className="row">
            <ActionLabel action={op.action} />
            <StatusBadge kind="operation" value={op.state} />
          </span>
        }
        description={<code>{op.id}</code>}
        actions={
          <>
            {canRetry && (
              <Button variant="primary" icon="refresh" disabled={retry.isPending} onClick={() => retry.mutate(undefined)}>
                {t('Retry')}
              </Button>
            )}
            {path && op.action !== 'delete' && (
              <Link className="btn" to={path}>
                {t('View resource')}
              </Link>
            )}
          </>
        }
      />
      {retry.error && <ErrorMessage error={retry.error} />}
      {op.error && (
        <Message tone="danger" title={t('Error')}>
          <span>{op.error}</span>
          <span>
            {canRetry
              ? t('Retry runs the same change again, for example after a cluster came back. To undo it instead, roll the resource back to an earlier revision.')
              : t('Fix the configuration and submit a new change, or roll the resource back to an earlier revision.')}
          </span>
        </Message>
      )}
      {op.state === 'succeeded' && op.action !== 'delete' && (
        <Message tone="info">{t('Succeeded means the engine accepted the change. Check the resource for runtime health.')}</Message>
      )}
      <div className="grid-2" style={{marginBlockStart: 'var(--spacing-l)'}}>
        <Card title={t('Progress')}>
          <ol className="timeline">
            {events.map((e, i) => (
              <li className="timeline__item" key={i}>
                <span className={`timeline__dot ${eventCopy[e.type]?.dot ?? ''}`} />
                <div>
                  <strong>{eventCopy[e.type] ? t(eventCopy[e.type].label) : e.type}</strong>
                  {e.message && <div className={e.type.includes('fail') || e.type === 'discarded' ? 'text-danger' : 'text-secondary'}>{e.message}</div>}
                  <div className="text-small text-secondary">{formatTime(e.at, locale)}</div>
                </div>
              </li>
            ))}
            {!done && (
              <li className="timeline__item">
                <span className="timeline__dot timeline__dot--active" />
                <div>
                  <strong>{op.state === 'retrying' ? t('Retrying') : t('Waiting for the engine')}</strong>
                  <div className="text-secondary">{t('Refreshing automatically…')}</div>
                </div>
              </li>
            )}
          </ol>
        </Card>
        <Card title={t('Details')}>
          <dl className="meta">
            <dt>{t('Action')}</dt>
            <dd>
              <ActionLabel action={op.action} />
            </dd>
            <dt>{t('Resource')}</dt>
            <dd>
              <ResourceRef op={op} />
            </dd>
            <dt>{t('Resource ID')}</dt>
            <dd>
              <IdLink id={op.resourceId} />
            </dd>
            <dt>{t('By')}</dt>
            <dd>{op.actor ?? '—'}</dd>
            <dt>{t('Created')}</dt>
            <dd>{formatTime(op.createdAt, locale)}</dd>
            <dt>{t('Updated')}</dt>
            <dd>{formatTime(op.updatedAt, locale)}</dd>
          </dl>
        </Card>
      </div>
    </>
  );
}
