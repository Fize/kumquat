import {useState, type ReactNode} from 'react';
import {Link, useNavigate} from 'react-router-dom';
import {useOperations, useProject, useSubmit} from '../../api/queries';
import type {Operation, Resource} from '../../api/types';
import {useI18n} from '../../i18n';
import {formatTime, resourcePath} from '../../lib/format';
import {
  Badge,
  Button,
  Card,
  ConfirmDelete,
  DataTable,
  Dialog,
  Empty,
  ErrorMessage,
  Field,
  Message,
  Pagination,
  QueryState,
  Select,
  StatusBadge,
  type Option,
} from '../../design';
import {useTrack} from '../../app/activity';
import {useScope} from '../../app/scope';
import {useSession} from '../../app/session';
import {can} from '../../lib/permissions';
import {moduleLabel} from '../../lib/modules';

// useAccepted returns the onAccepted handler shared by every async write:
// track the operation in the activity tray.
export function useAccepted(after?: (op: Operation) => void) {
  const track = useTrack();
  return (op: Operation) => {
    track(op);
    after?.(op);
  };
}

export function AcceptedNotice({op}: {op: Operation | null}) {
  const {t} = useI18n();
  if (!op) return null;
  return (
    <Message tone="success" title={t('Request accepted')}>
      <span>
        {t('Operation')} <Link to={`/operations/${op.id}`}>{op.id}</Link> · {t('Accepted is not the same as healthy: check observed status after it succeeds.')}
      </span>
    </Message>
  );
}

// SubmitError explains failed writes; uncertain outcomes offer a retry
// with the same idempotency key.
export function SubmitError({submit}: {submit: {error: unknown; uncertain: boolean; retry: () => void; discard: () => void}}) {
  const {t} = useI18n();
  if (!submit.error) return null;
  if (submit.uncertain) {
    return (
      <Message
        tone="warning"
        title={t('The outcome is unknown')}
        actions={
          <>
            <Button onClick={submit.retry}>{t('Retry safely')}</Button>
            <Button variant="subtle" onClick={submit.discard}>
              {t('Discard')}
            </Button>
          </>
        }
      >
        {t('The connection failed before a response arrived. Retrying reuses the same idempotency key, so the change is applied at most once.')}
      </Message>
    );
  }
  return <ErrorMessage error={submit.error} />;
}

export function SyncHealth({resource}: {resource: Resource}) {
  const health =
    resource.kind === 'application'
      ? resource.observed.application?.healthPhase
      : resource.kind === 'workspace'
        ? resource.observed.workspace
          ? resource.observed.workspace.ready
            ? 'Ready'
            : 'Progressing'
          : undefined
        : resource.observed.cluster?.state;
  return (
    <span className="row">
      <StatusBadge kind="sync" value={resource.syncState} />
      <StatusBadge kind={resource.kind === 'cluster' ? 'cluster' : 'health'} value={health} />
    </span>
  );
}

export function LifecycleBadge({state}: {state: Resource['state']}) {
  if (!state || state === 'adopted') return null;
  return <StatusBadge kind="lifecycle" value={state} />;
}

export function JsonBlock({value, label}: {value: unknown; label: string}) {
  const {t} = useI18n();
  const text = JSON.stringify(value ?? {}, null, 2);
  return (
    <div className="stack stack--s">
      <div className="row row--end">
        <Button
          icon="copy"
          onClick={() => {
            void navigator.clipboard?.writeText(text);
          }}
        >
          {t('Copy JSON')}
        </Button>
      </div>
      <pre className="code" aria-label={label} tabIndex={0}>
        {text}
      </pre>
    </div>
  );
}

export function OperationsTable({resourceId}: {resourceId: string}) {
  const {t, locale} = useI18n();
  const [page, setPage] = useState(1);
  const query = useOperations({resourceId, page, size: 10});
  return (
    <Card title={t('Operations')} flush>
      <QueryState query={query}>
        {(data) => (
          <>
            <DataTable
              caption={t('Operations')}
              rows={data.list}
              rowKey={(op) => op.id}
              empty={<Empty title={t('No operations yet')} />}
              columns={[
                {key: 'id', header: t('ID'), render: (op) => <Link className="mono" to={`/operations/${op.id}`}>{op.id}</Link>},
                {key: 'action', header: t('Action'), render: (op) => <Badge>{op.action}</Badge>},
                {key: 'state', header: t('Status'), render: (op) => <StatusBadge kind="operation" value={op.state} />},
                {key: 'updated', header: t('Updated'), render: (op) => formatTime(op.updatedAt, locale)},
                {key: 'error', header: t('Error'), render: (op) => (op.error ? <span className="text-danger">{op.error}</span> : '—')},
              ]}
            />
            {data.total > 10 && <Pagination page={page} size={10} total={data.total} onPage={setPage} />}
          </>
        )}
      </QueryState>
    </Card>
  );
}

// DeleteResource deletes an application or workspace asynchronously.
export function DeleteResource({
  resource,
  open,
  onOpenChange,
  remove,
  listPath,
  description,
}: {
  resource: {id: string; name: string};
  description?: ReactNode;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  remove: (id: string, key: string) => Promise<Operation>;
  listPath: string;
}) {
  const navigate = useNavigate();
  const accepted = useAccepted(() => {
    onOpenChange(false);
    navigate(listPath);
  });
  const submit = useSubmit<string>(remove, {invalidate: [], onAccepted: accepted});
  return (
    <ConfirmDelete
      open={open}
      onOpenChange={onOpenChange}
      name={resource.name}
      description={description}
      onConfirm={() => submit.submit(resource.id)}
      pending={submit.isPending}
      error={submit.error}
    />
  );
}

// AdoptDialog assigns an unassigned engine object to a parent (project for
// workspaces, workspace for applications). Administrators only.
export function AdoptDialog({
  open,
  onOpenChange,
  title,
  parentLabel,
  parents,
  adopt,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  parentLabel: string;
  parents: Option[];
  adopt: (parentId: string, key: string) => Promise<Operation>;
}) {
  const {t} = useI18n();
  const [parent, setParent] = useState('');
  const submit = useSubmit<string>(adopt, {invalidate: [], onAccepted: useAccepted(() => onOpenChange(false))});
  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      title={title}
      description={t('Adoption assigns this existing object to the console. It happens once and cannot be undone.')}
      actions={
        <>
          <Button onClick={() => onOpenChange(false)}>{t('Cancel')}</Button>
          <Button variant="primary" icon="adopt" disabled={!parent || submit.isPending} onClick={() => submit.submit(parent)}>
            {t('Adopt')}
          </Button>
        </>
      }
    >
      <Field label={parentLabel} required>
        <Select value={parent} onChange={setParent} options={parents} placeholder={t('Select…')} />
      </Field>
      <SubmitError submit={submit} />
    </Dialog>
  );
}

export function IdLink({id, fallback}: {id?: string; fallback?: ReactNode}) {
  if (!id) return <>{fallback ?? '—'}</>;
  const path = resourcePath(id);
  return path ? (
    <Link className="mono" to={path}>
      {id}
    </Link>
  ) : (
    <code>{id}</code>
  );
}

// ProjectLink and ModuleLink show names for parent references, falling back
// to the public ID when the caller cannot read the parent.
export function ProjectLink({id}: {id?: string}) {
  const {user} = useSession();
  const project = useProject(id, can(user, 'project', 'read'));
  if (!id) return <>—</>;
  return <Link to={`/organization/projects?selected=${id}`}>{project.data?.name ?? id}</Link>;
}

export function ModuleLink({id}: {id?: string}) {
  const {modules} = useScope();
  if (!id) return <>—</>;
  return <Link to={`/organization/modules?selected=${id}`}>{moduleLabel(modules, id)}</Link>;
}
