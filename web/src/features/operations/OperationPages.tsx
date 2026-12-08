import {useState} from 'react';
import {Link, useNavigate, useParams, useSearchParams} from 'react-router-dom';
import {useOperation, useOperations} from '../../api/queries';
import type {Operation} from '../../api/types';
import {useI18n} from '../../i18n';
import {formatTime, relativeTime, resourcePath} from '../../lib/format';
import {Badge, Button, Card, DataTable, Empty, Field, Input, Message, PageHeader, Pagination, QueryState, StatusBadge} from '../../design';
import {IdLink} from '../resources/shared';

const SIZE = 20;

export function OperationListPage() {
  const {t, locale} = useI18n();
  const navigate = useNavigate();
  const [params, setParams] = useSearchParams();
  const resourceId = params.get('resourceId') ?? '';
  const [draft, setDraft] = useState(resourceId);
  const [page, setPage] = useState(1);
  const query = useOperations({resourceId: resourceId || undefined, page, size: SIZE});

  const applyFilter = (value: string) => {
    setPage(1);
    setParams(value ? {resourceId: value} : {});
  };

  return (
    <>
      <PageHeader title={t('Operations')} description={t('Asynchronous changes to applications, workspaces and clusters within your module scope.')} />
      <form
        className="toolbar"
        onSubmit={(e) => {
          e.preventDefault();
          applyFilter(draft.trim());
        }}
      >
        <Field label={t('Resource ID')}>
          <Input value={draft} placeholder="application_…" onChange={(e) => setDraft(e.target.value)} />
        </Field>
        <Button type="submit" icon="search">
          {t('Filter')}
        </Button>
        {resourceId && (
          <Button
            variant="subtle"
            onClick={() => {
              setDraft('');
              applyFilter('');
            }}
          >
            {t('Clear filter')}
          </Button>
        )}
      </form>
      <Card flush>
        <QueryState query={query}>
          {(data) => (
            <>
              <DataTable
                caption={t('Operations')}
                rows={data.list}
                rowKey={(op) => op.id}
                onRowClick={(op) => navigate(`/operations/${op.id}`)}
                empty={<Empty title={t('No operations yet')} />}
                columns={[
                  {key: 'id', header: t('ID'), render: (op) => <Link className="mono" to={`/operations/${op.id}`} onClick={(e) => e.stopPropagation()}>{op.id}</Link>},
                  {key: 'state', header: t('Status'), render: (op) => <StatusBadge kind="operation" value={op.state} />},
                  {key: 'action', header: t('Action'), render: (op) => <Badge>{op.action}</Badge>},
                  {key: 'resource', header: t('Resource'), render: (op) => <IdLink id={op.resourceId} />},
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

export function OperationDetailPage() {
  const {id} = useParams();
  const query = useOperation(id);
  return <QueryState query={query}>{(op) => <OperationDetail op={op} />}</QueryState>;
}

function OperationDetail({op}: {op: Operation}) {
  const {t, locale} = useI18n();
  const done = op.state === 'succeeded' || op.state === 'failed';
  const path = resourcePath(op.resourceId);
  return (
    <>
      <PageHeader
        breadcrumb={<Link to="/operations">{t('Operations')}</Link>}
        title={
          <span className="row">
            <span className="mono">{op.id}</span>
            <StatusBadge kind="operation" value={op.state} />
          </span>
        }
        description={t('{action} on {resource}', {action: op.action, resource: op.resourceId})}
        actions={path && op.action !== 'delete' && <Link className="btn" to={path}>{t('View resource')}</Link>}
      />
      <div className="grid-2">
        <Card title={t('Progress')}>
          <ol className="timeline">
            <li className="timeline__item">
              <span className="timeline__dot timeline__dot--done" />
              <div>
                <strong>{t('Accepted')}</strong>
                <div className="text-secondary">{formatTime(op.createdAt, locale)}</div>
              </div>
            </li>
            <li className="timeline__item">
              <span className={`timeline__dot ${done ? 'timeline__dot--done' : 'timeline__dot--active'}`} />
              <div>
                <strong>{op.state === 'retrying' ? t('Retrying') : t('Applying to the engine')}</strong>
                {!done && <div className="text-secondary">{t('Refreshing automatically…')}</div>}
              </div>
            </li>
            <li className="timeline__item">
              <span className={`timeline__dot ${op.state === 'succeeded' ? 'timeline__dot--done' : op.state === 'failed' ? 'timeline__dot--failed' : ''}`} />
              <div>
                <strong>{op.state === 'failed' ? t('Failed') : t('Succeeded')}</strong>
                {done && <div className="text-secondary">{formatTime(op.updatedAt, locale)}</div>}
              </div>
            </li>
          </ol>
        </Card>
        <Card title={t('Details')}>
          <dl className="meta">
            <dt>{t('Action')}</dt>
            <dd>
              <Badge>{op.action}</Badge>
            </dd>
            <dt>{t('Resource')}</dt>
            <dd>
              <IdLink id={op.resourceId} />
            </dd>
            <dt>{t('Created')}</dt>
            <dd>{formatTime(op.createdAt, locale)}</dd>
            <dt>{t('Updated')}</dt>
            <dd>{formatTime(op.updatedAt, locale)}</dd>
          </dl>
        </Card>
      </div>
      <div className="stack" style={{marginBlockStart: 'var(--spacing-l)'}}>
        {op.error && (
          <Message tone="danger" title={t('Error')}>
            <span>{op.error}</span>
            <span>{t('Fix the configuration and submit a new change; failed operations are not retried manually.')}</span>
          </Message>
        )}
        {op.state === 'succeeded' && op.action !== 'delete' && (
          <Message tone="info">{t('Succeeded means the engine accepted the change. Check the resource for runtime health.')}</Message>
        )}
      </div>
    </>
  );
}
