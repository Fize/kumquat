import {Fragment, useState, type ReactNode} from 'react';
import {Link, useNavigate} from 'react-router-dom';
import {endpoints} from '../../api/endpoints';
import {keys, useOperations, useProject, useRevisions, useSubmit} from '../../api/queries';
import type {ApplicationDesired, ApplicationResource, Condition, Operation, Resource, Revision, WorkspaceDesired, WorkspaceResource} from '../../api/types';
import {useI18n, type MessageKey} from '../../i18n';
import {FieldPath, formatValue} from './fields';
import {diff, type Change} from '../../lib/desired';
import {formatTime, relativeTime, resourcePath} from '../../lib/format';
import {
  IconButton,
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
  PhaseBadge,
  QueryState,
  Select,
  StatusBadge,
  type Column,
  type Option,
} from '../../design';
import {useTrack} from '../../app/activity';
import {useScope} from '../../app/scope';
import {useSession} from '../../app/session';
import {can} from '../../lib/permissions';
import {moduleLabel} from '../../lib/modules';
import {setFavorite, useFavoriteApplications} from '../../lib/favorites';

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

// ResourceStatus shows the one phase the API derives for a resource, with
// its reason and message on hover.
export function ResourceStatus({resource}: {resource: Pick<Resource, 'status'>}) {
  return <PhaseBadge status={resource.status} />;
}

export const actionLabels: Record<string, MessageKey> = {
  create: 'Create',
  apply: 'Update',
  configure: 'Configure',
  delete: 'Delete',
  adopt: 'Adopt',
  'adopt-existing': 'Adopt',
  scale: 'Scale',
  restart: 'Restart',
  'rollout-pause': 'Pause rollout',
  'rollout-resume': 'Resume rollout',
  'rollout-promote': 'Promote',
  rollback: 'Roll back',
};

export function ActionLabel({action}: {action: string}) {
  const {t} = useI18n();
  const label = actionLabels[action];
  return <>{label ? t(label) : action}</>;
}

export function ChangeList({changes, limit = 30, empty}: {changes: Change[]; limit?: number; empty?: string}) {
  const {t} = useI18n();
  if (!changes.length) return <span className="text-secondary">{empty ?? t('No differences')}</span>;
  return (
    <div className="diff">
      {changes.slice(0, limit).map((c) => (
        <div key={c.path} className="stack" style={{gap: 'var(--spacing-xxs)'}}>
          <span className="diff__path">
            <FieldPath path={c.path} />
          </span>
          {c.before !== undefined && <span className="diff__before">- {formatValue(c.before, t)}</span>}
          {c.after !== undefined && <span className="diff__after">+ {formatValue(c.after, t)}</span>}
        </div>
      ))}
      {changes.length > limit && <span className="text-secondary">{t('{count} more changes', {count: changes.length - limit})}</span>}
    </div>
  );
}

// Conditions lists engine observations; the ones not True carry the reason
// something is not done yet.
export function Conditions({conditions}: {conditions: Condition[] | undefined}) {
  const {t, locale} = useI18n();
  return (
    <DataTable
      caption={t('Conditions')}
      rows={conditions ?? []}
      rowKey={(c) => c.type}
      empty={<Empty title={t('No conditions reported')} />}
      columns={[
        {key: 'type', header: t('Type'), render: (c) => c.type},
        {
          key: 'status',
          header: t('Status'),
          render: (c) => <Badge tone={c.status === 'True' ? 'success' : c.status === 'False' ? 'warning' : 'neutral'}>{c.status}</Badge>,
        },
        {key: 'reason', header: t('Reason'), render: (c) => c.reason || '—'},
        {key: 'message', header: t('Message'), render: (c) => c.message || '—'},
        {key: 'time', header: t('Changed'), render: (c) => formatTime(c.lastTransitionTime, locale)},
      ]}
    />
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
                {key: 'action', header: t('Action'), render: (op) => <Link to={`/operations/${op.id}`}><ActionLabel action={op.action} /></Link>},
                {key: 'state', header: t('Status'), render: (op) => <StatusBadge kind="operation" value={op.state} />},
                {key: 'actor', header: t('By'), render: (op) => op.actor ?? '—'},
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

// Revisions lists the desired-state history of an application or workspace.
// Selecting one shows how it differs from the current desired state, and
// rolling back makes it the next revision.
export function Revisions({
  kind,
  resource,
  writable,
}: {
  kind: 'application' | 'workspace';
  resource: ApplicationResource | WorkspaceResource;
  writable: boolean;
}) {
  const {t, locale} = useI18n();
  const [page, setPage] = useState(1);
  const [selected, setSelected] = useState<Revision | null>(null);
  const [confirming, setConfirming] = useState(false);
  const query = useRevisions(kind, resource.id, {page, size: 10});
  // The operation behind each revision tells whether the change went
  // through; the latest ones are enough for a page of revisions.
  const ops = useOperations({resourceId: resource.id, page: 1, size: 50});
  const opById = new Map((ops.data?.list ?? []).map((op) => [op.id, op]));
  const rollback = kind === 'application' ? endpoints.rollbackApplication : endpoints.rollbackWorkspace;
  const submit = useSubmit<number>((revision, key) => rollback(resource.id, revision, key), {
    invalidate: [kind === 'application' ? keys.applications : keys.workspaces],
    onAccepted: useAccepted(() => {
      setConfirming(false);
      setSelected(null);
    }),
  });
  // A rollback keeps the rollout control and the last restart, so they are
  // left out of the comparison.
  const comparable = (d: ApplicationDesired | WorkspaceDesired) =>
    'workload' in d ? {...d, restartedAt: undefined, rolloutStrategy: d.rolloutStrategy && {...d.rolloutStrategy, control: undefined}} : d;
  const current = comparable(kind === 'application' ? (resource as ApplicationResource).desired.application : (resource as WorkspaceResource).desired.workspace);
  const revisionDesired = (r: Revision) => comparable('application' in r.desired ? r.desired.application : r.desired.workspace);
  return (
    <div className="stack">
      <Card title={t('Change history')} flush actions={<Link to={`/operations?resourceId=${resource.id}`}>{t('All operations')}</Link>}>
        <QueryState query={query}>
          {(data) => (
            <>
              <DataTable
                caption={t('Revisions')}
                rows={data.list}
                rowKey={(r) => String(r.revision)}
                selectedKey={selected ? String(selected.revision) : undefined}
                onRowClick={setSelected}
                empty={<Empty title={t('No revisions yet')} />}
                columns={[
                  {
                    key: 'revision',
                    header: t('Revision'),
                    render: (r) => (
                      <span className="row">
                        <strong>#{r.revision}</strong>
                        {r.current && <Badge tone="brand">{t('Current')}</Badge>}
                      </span>
                    ),
                  },
                  {
                    key: 'action',
                    header: t('Change'),
                    // The change links to the operation that made it.
                    render: (r) =>
                      r.operationId ? (
                        <Link to={`/operations/${r.operationId}`} onClick={(e) => e.stopPropagation()}>
                          <ActionLabel action={r.action} />
                        </Link>
                      ) : (
                        <ActionLabel action={r.action} />
                      ),
                  },
                  {
                    key: 'state',
                    header: t('Result'),
                    render: (r) => {
                      const op = r.operationId ? opById.get(r.operationId) : undefined;
                      if (!op) return '—';
                      return (
                        <span className="stack" style={{gap: 0}}>
                          <StatusBadge kind="operation" value={op.state} />
                          {op.error && <span className="text-small text-danger">{op.error}</span>}
                        </span>
                      );
                    },
                  },
                  {key: 'actor', header: t('By'), render: (r) => r.actor},
                  {key: 'created', header: t('When'), render: (r) => <span title={formatTime(r.createdAt, locale)}>{relativeTime(r.createdAt, locale)}</span>},
                  {
                    key: 'compare',
                    header: <span className="visually-hidden">{t('Compare')}</span>,
                    className: 'table__actions',
                    render: (r) => (
                      <Button
                        variant="subtle"
                        aria-pressed={selected?.revision === r.revision}
                        onClick={(e) => {
                          e.stopPropagation();
                          setSelected(r);
                        }}
                      >
                        {t('Compare')}
                      </Button>
                    ),
                  },
                ]}
              />
              {data.total > 10 && <Pagination page={page} size={10} total={data.total} onPage={setPage} />}
            </>
          )}
        </QueryState>
      </Card>
      <Card
        title={selected ? t('Revision #{n}', {n: selected.revision}) : t('Compare')}
        actions={
          selected &&
          writable &&
          !selected.current && (
            <Button icon="undo" onClick={() => setConfirming(true)}>
              {t('Roll back to this revision')}
            </Button>
          )
        }
      >
        {selected ? (
          selected.current ? (
            <span className="text-secondary">{t('This is the current desired state.')}</span>
          ) : (
            <div className="stack stack--s">
              <span className="text-secondary">{t('Changes a rollback to #{n} makes to the current desired state:', {n: selected.revision})}</span>
              <ChangeList changes={diff(current, revisionDesired(selected))} />
            </div>
          )
        ) : (
          <span className="text-secondary">{t('Select a revision to compare it with the current desired state.')}</span>
        )}
      </Card>
      {selected && (
        <Dialog
          open={confirming}
          onOpenChange={setConfirming}
          title={t('Roll back to revision #{n}?', {n: selected.revision})}
          description={t('The desired state of #{n} becomes a new revision and is applied to every cluster. Later revisions stay in the history.', {
            n: selected.revision,
          })}
          actions={
            <>
              <Button onClick={() => setConfirming(false)}>{t('Cancel')}</Button>
              <Button variant="primary" icon="undo" disabled={submit.isPending} onClick={() => submit.submit(selected.revision)}>
                {t('Roll back')}
              </Button>
            </>
          }
        >
          <SubmitError submit={submit} />
        </Dialog>
      )}
    </div>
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
  return <Link to={`/projects/${id}`}>{project.data?.name ?? id}</Link>;
}

export function ModuleLink({id}: {id?: string}) {
  const {modules} = useScope();
  if (!id) return <>—</>;
  return <Link to={`/modules?selected=${id}`}>{moduleLabel(modules, id)}</Link>;
}

// Breadcrumb follows where a resource lives, not the menu: the list, then
// its owners. The page title names the resource itself.
export interface Crumb {
  to?: string;
  label: ReactNode;
}

export function Breadcrumb({items}: {items: (Crumb | false | null | undefined)[]}) {
  const shown = items.filter((c): c is Crumb => !!c);
  return (
    <>
      {shown.map((c, i) => (
        <Fragment key={i}>
          {i > 0 && <span aria-hidden="true">/</span>}
          {c.to ? <Link to={c.to}>{c.label}</Link> : <span>{c.label}</span>}
        </Fragment>
      ))}
    </>
  );
}

// useOwnerTrail is the breadcrumb of what a workspace or application
// belongs to: Projects, its project, then its workspace. Owners the user
// cannot read are shown without a link.
export function useOwnerTrail(projectId: string | undefined, workspace?: {id: string; name?: string}): Crumb[] {
  const {t} = useI18n();
  const {user} = useSession();
  const readable = can(user, 'project', 'read');
  const project = useProject(projectId, readable);
  const trail: Crumb[] = [{to: readable ? '/projects' : undefined, label: t('Projects')}];
  if (projectId) trail.push({to: readable ? `/projects/${projectId}` : undefined, label: project.data?.name ?? projectId});
  if (workspace) trail.push({to: can(user, 'workspace', 'read') ? `/workspaces/${workspace.id}` : undefined, label: workspace.name ?? workspace.id});
  return trail;
}

// FavoriteButton marks an application the dashboard lists first.
export function FavoriteButton({id}: {id: string}) {
  const {t} = useI18n();
  const favorite = useFavoriteApplications().includes(id);
  return (
    <IconButton
      icon="star"
      label={favorite ? t('Remove from favorites') : t('Add to favorites')}
      aria-pressed={favorite}
      onClick={(e) => {
        // Inside a table row, starring must not also open the row.
        e.stopPropagation();
        setFavorite(id, !favorite);
      }}
    />
  );
}

// useApplicationColumns are the columns every list of applications shares:
// a favorite star, then name, health and rollout state.
export function useApplicationColumns(): Column<ApplicationResource>[] {
  const {t} = useI18n();
  return [
    {key: 'favorite', header: <span className="visually-hidden">{t('Favorite')}</span>, render: (a) => <FavoriteButton id={a.id} />, className: 'table__icon'},
    {key: 'name', header: t('Name'), render: (a) => <Link to={`/applications/${a.id}`}>{a.name}</Link>},
    {key: 'status', header: t('Status'), render: (a) => <ResourceStatus resource={a} />},
    {
      key: 'ready',
      header: t('Ready'),
      render: (a) => (a.observed.application ? `${a.observed.application.globalReadyReplicas}/${a.observed.application.globalReplicas}` : '—'),
    },
    {key: 'clusters', header: t('Clusters'), render: (a) => a.observed.application?.clusters?.length ?? 0},
    {key: 'revision', header: t('Revision'), render: (a) => `#${a.revision}`},
  ];
}
