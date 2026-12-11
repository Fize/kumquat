import {useEffect, useMemo, useRef, useState, type KeyboardEvent} from 'react';
import {Link, useNavigate, useSearchParams} from 'react-router-dom';
import {endpoints} from '../../api/endpoints';
import {keys, useApplications, useModule, useModuleChildren, useModules, useProjects, useSave, useWorkspaces} from '../../api/queries';
import type {ApplicationResource, Module} from '../../api/types';
import {useI18n} from '../../i18n';
import {can} from '../../lib/permissions';
import {formatTime} from '../../lib/format';
import {flattenModules, moduleLabel} from '../../lib/modules';
import {
  Button,
  Card,
  ConfirmDelete,
  CopyId,
  DataTable,
  Dialog,
  Empty,
  ErrorMessage,
  Field,
  Icon,
  Input,
  NumberInput,
  PageHeader,
  QueryState,
  Select,
  Stat,
  needsAttention,
} from '../../design';
import {ProjectLink, useApplicationColumns} from '../resources/shared';
import {Health} from './ProjectsPage';
import {useSession} from '../../app/session';

export function ModulesPage() {
  const {t} = useI18n();
  const {user} = useSession();
  const query = useModules();
  const [params, setParams] = useSearchParams();
  const selected = params.get('selected') ?? '';
  const select = (id: string) => setParams(id ? {selected: id} : {});
  const [creating, setCreating] = useState<{parentId: string} | null>(null);
  const flat = useMemo(() => flattenModules(query.data ?? []), [query.data]);
  const writable = can(user, 'module', 'write');

  return (
    <>
      <PageHeader
        title={t('Modules')}
        description={t('Modules divide the business into a tree; projects, applications and workspaces belong to one. Users bound to a module manage everything beneath it.')}
        actions={
          writable && (
            <Button variant="primary" icon="plus" onClick={() => setCreating({parentId: ''})}>
              {t('New top-level module')}
            </Button>
          )
        }
      />
      <div className="split">
        <Card title={t('Module tree')}>
          <QueryState query={query}>
            {() => (flat.length ? <ModuleTree flat={flat} selected={selected} onSelect={select} /> : <Empty title={t('No modules yet')} />)}
          </QueryState>
        </Card>
        {selected ? (
          <ModuleDetail key={selected} id={selected} flat={flat} onSelect={select} onAddChild={(parentId) => setCreating({parentId})} />
        ) : (
          <Card>
            <Empty title={t('Select a module')}>{t('Pick a module in the tree to see how its projects and applications are doing.')}</Empty>
          </Card>
        )}
      </div>
      {creating && (
        <ModuleDialog
          flat={flat}
          parentId={creating.parentId}
          onClose={(created) => {
            setCreating(null);
            if (created) select(created.id);
          }}
        />
      )}
    </>
  );
}

// ModuleTree implements the WAI-ARIA tree pattern with roving focus.
function ModuleTree({flat, selected, onSelect}: {flat: Module[]; selected: string; onSelect: (id: string) => void}) {
  const {t} = useI18n();
  const [expanded, setExpanded] = useState<Set<string>>(() => new Set(flat.filter((m) => !m.parentId).map((m) => m.id)));
  const refs = useRef(new Map<string, HTMLDivElement>());
  const childrenOf = (id?: string) => flat.filter((m) => (m.parentId ?? '') === (id ?? '') || (!id && m.parentId && !flat.some((p) => p.id === m.parentId)));

  // Reveal the selected module by expanding its ancestors.
  useEffect(() => {
    let node = flat.find((m) => m.id === selected);
    const open = new Set(expanded);
    while (node?.parentId) {
      open.add(node.parentId);
      node = flat.find((m) => m.id === node!.parentId);
    }
    if (open.size !== expanded.size) setExpanded(open);
  }, [selected, flat]);

  const visible: Module[] = [];
  const walk = (parent?: string) => {
    for (const m of childrenOf(parent)) {
      visible.push(m);
      if (expanded.has(m.id)) walk(m.id);
    }
  };
  walk();
  const focusId = visible.some((m) => m.id === selected) ? selected : visible[0]?.id;
  const toggle = (id: string, open?: boolean) =>
    setExpanded((s) => {
      const next = new Set(s);
      if (open ?? !next.has(id)) next.add(id);
      else next.delete(id);
      return next;
    });
  const move = (id?: string) => id && refs.current.get(id)?.focus();

  const onKey = (e: KeyboardEvent, m: Module, i: number) => {
    const hasChildren = childrenOf(m.id).length > 0;
    switch (e.key) {
      case 'ArrowDown':
        move(visible[i + 1]?.id);
        break;
      case 'ArrowUp':
        move(visible[i - 1]?.id);
        break;
      case 'ArrowRight':
        if (hasChildren && !expanded.has(m.id)) toggle(m.id, true);
        else move(childrenOf(m.id)[0]?.id);
        break;
      case 'ArrowLeft':
        if (hasChildren && expanded.has(m.id)) toggle(m.id, false);
        else move(m.parentId);
        break;
      case 'Enter':
      case ' ':
        onSelect(m.id);
        break;
      default:
        return;
    }
    e.preventDefault();
  };

  return (
    <div className="tree" role="tree" aria-label={t('Module tree')}>
      {visible.map((m, i) => {
        const hasChildren = childrenOf(m.id).length > 0;
        const depth = (m.path?.split('/').filter(Boolean).length ?? 1) - 1;
        return (
          <div
            key={m.id}
            ref={(el) => {
              if (el) refs.current.set(m.id, el);
              else refs.current.delete(m.id);
            }}
            className="tree__item"
            role="treeitem"
            aria-level={depth + 1}
            aria-selected={m.id === selected}
            aria-expanded={hasChildren ? expanded.has(m.id) : undefined}
            tabIndex={m.id === focusId ? 0 : -1}
            style={{paddingInlineStart: `calc(${depth} * var(--spacing-l))`}}
            onClick={() => onSelect(m.id)}
            onKeyDown={(e) => onKey(e, m, i)}
          >
            <span
              className="tree__toggle"
              onClick={(e) => {
                e.stopPropagation();
                if (hasChildren) toggle(m.id);
              }}
            >
              {hasChildren && <Icon name={expanded.has(m.id) ? 'chevronDown' : 'chevronRight'} />}
            </span>
            <span className="grow">{m.name}</span>
          </div>
        );
      })}
    </div>
  );
}

// ModuleDetail is the view over one part of the business: how its projects
// and applications are doing, rolled up over the sub-modules, and what needs
// someone. Applications are listed only when they need attention; the rest
// are reached through their project, where they live.
function ModuleDetail({
  id,
  flat,
  onSelect,
  onAddChild,
}: {
  id: string;
  flat: Module[];
  onSelect: (id: string) => void;
  onAddChild: (parentId: string) => void;
}) {
  const {t, locale} = useI18n();
  const {user} = useSession();
  const navigate = useNavigate();
  const query = useModule(id);
  const children = useModuleChildren(id);
  const projects = useProjects({page: 1, size: 50}, id, can(user, 'project', 'read'));
  const workspaces = useWorkspaces(can(user, 'workspace', 'read'));
  const apps = useApplications(can(user, 'application', 'read'));
  const columns = useApplicationColumns();
  // The server refuses to delete a subtree that still holds projects or users; projects are known here.
  const hasProjects = (projects.data?.total ?? 0) > 0;
  const [editing, setEditing] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const writable = can(user, 'module', 'write');
  const remove = useSave((moduleId: string) => endpoints.deleteModule(moduleId), [keys.modules], () => {
    setDeleting(false);
    onSelect('');
  });

  // subtree is a module with everything beneath it, by path.
  const subtree = (moduleId: string) => {
    const root = flat.find((m) => m.id === moduleId);
    return new Set(flat.filter((m) => m.id === moduleId || (root?.path && m.path.startsWith(`${root.path}/`))).map((m) => m.id));
  };
  const appsIn = (ids: Set<string>) => (apps.data ?? []).filter((a) => a.moduleId && ids.has(a.moduleId));
  const mine = subtree(id);
  const ownApps = appsIn(mine);
  const ownWorkspaces = (workspaces.data ?? []).filter((w) => w.moduleId && mine.has(w.moduleId));
  const attention = ownApps.filter((a) => needsAttention(a.status));
  const workspaceNames = new Map((workspaces.data ?? []).map((w) => [w.id, w.name]));
  const loading = apps.isPending || workspaces.isPending;
  const dash = (n: number) => (loading ? '…' : n);

  return (
    <QueryState query={query}>
      {(m) => (
        <div className="stack">
          <Card
            title={m.name}
            actions={
              writable && (
                <>
                  <Button icon="plus" onClick={() => onAddChild(m.id)}>
                    {t('Add sub-module')}
                  </Button>
                  <Button icon="edit" onClick={() => setEditing(true)}>
                    {t('Edit')}
                  </Button>
                  <Button
                    icon="trash"
                    disabled={hasProjects}
                    title={hasProjects ? t('Move or delete the projects of this module and its sub-modules first.') : undefined}
                    onClick={() => setDeleting(true)}
                  >
                    {t('Delete')}
                  </Button>
                </>
              )
            }
          >
            <div className="grid-4">
              <Stat label={t('Projects')} value={projects.data ? projects.data.total : '…'} />
              <Stat label={t('Workspaces')} value={dash(ownWorkspaces.length)} />
              <Stat label={t('Applications')} value={dash(ownApps.length)} />
              <Stat label={t('Needs attention')} value={dash(attention.length)} />
            </div>
          </Card>
          {attention.length > 0 && (
            <Card title={t('Applications that need attention')} flush>
              <DataTable
                caption={t('Applications that need attention')}
                rows={attention}
                rowKey={(a) => a.id}
                onRowClick={(a) => navigate(`/applications/${a.id}`)}
                columns={[
                  columns[1],
                  {key: 'project', header: t('Project'), render: (a: ApplicationResource) => <ProjectLink id={a.projectId} />},
                  {key: 'workspace', header: t('Workspace'), render: (a: ApplicationResource) => workspaceNames.get(a.parentId ?? '') ?? '—'},
                  columns[2],
                  columns[3],
                ]}
              />
            </Card>
          )}
          {can(user, 'project', 'read') && (
            <Card title={t('Projects, including sub-modules')} flush actions={<Link to={`/projects?module=${m.id}`}>{t('Manage projects')}</Link>}>
              <QueryState query={projects}>
                {(page) => {
                  const projectApps = (projectId: string) => (apps.data ?? []).filter((a) => a.projectId === projectId);
                  const rank = (projectId: string) => projectApps(projectId).filter((a) => needsAttention(a.status)).length;
                  return (
                    <DataTable
                      caption={t('Projects, including sub-modules')}
                      rows={[...page.list].sort((a, b) => rank(b.id) - rank(a.id) || a.name.localeCompare(b.name))}
                      rowKey={(p) => p.id}
                      onRowClick={(p) => navigate(`/projects/${p.id}`)}
                      empty={<Empty title={t('No projects in this module')} />}
                      columns={[
                        {key: 'name', header: t('Name'), render: (p) => <Link to={`/projects/${p.id}`}>{p.name}</Link>},
                        {key: 'module', header: t('Module'), render: (p) => moduleLabel(flat, p.moduleId)},
                        {key: 'apps', header: t('Applications'), render: (p) => projectApps(p.id).length},
                        {key: 'health', header: t('Status'), render: (p) => <Health apps={projectApps(p.id)} />},
                      ]}
                    />
                  );
                }}
              </QueryState>
            </Card>
          )}
          <Card title={t('Sub-modules')} flush>
            <QueryState query={children}>
              {(list) => (
                <DataTable
                  caption={t('Sub-modules')}
                  rows={list}
                  rowKey={(c) => c.id}
                  onRowClick={(c) => onSelect(c.id)}
                  empty={<Empty title={t('No sub-modules')} />}
                  columns={[
                    {key: 'name', header: t('Name'), sortValue: (c) => c.name, render: (c) => c.name},
                    {key: 'apps', header: t('Applications'), render: (c) => appsIn(subtree(c.id)).length},
                    {key: 'health', header: t('Status'), render: (c) => <Health apps={appsIn(subtree(c.id))} />},
                    {key: 'sort', header: t('Sort order'), sortValue: (c) => c.sort, render: (c) => c.sort},
                  ]}
                />
              )}
            </QueryState>
          </Card>
          <Card title={t('Details')}>
            <dl className="meta">
              <dt>{t('ID')}</dt>
              <dd>
                <CopyId value={m.id} />
              </dd>
              <dt>{t('Path')}</dt>
              <dd>{m.path}</dd>
              <dt>{t('Parent module')}</dt>
              <dd>
                {!m.parentId ? (
                  t('None (top level)')
                ) : flat.some((p) => p.id === m.parentId) ? (
                  <Link to={`?selected=${m.parentId}`}>{moduleLabel(flat, m.parentId)}</Link>
                ) : (
                  // The parent lies outside the caller's scope: name it, but do not link to a page they cannot open.
                  m.path.slice(0, m.path.lastIndexOf('/')) || m.parentId
                )}
              </dd>
              <dt>{t('Level')}</dt>
              <dd>{m.level}</dd>
              <dt>{t('Created')}</dt>
              <dd>{formatTime(m.createdAt, locale)}</dd>
            </dl>
          </Card>
          {editing && <ModuleDialog flat={flat} existing={m} onClose={() => setEditing(false)} />}
          <ConfirmDelete
            open={deleting}
            onOpenChange={setDeleting}
            name={m.name}
            description={t('Sub-modules are deleted with it. A module whose subtree still has projects or users cannot be deleted.')}
            onConfirm={() => remove.mutate(m.id)}
            pending={remove.isPending}
            error={remove.error}
          />
        </div>
      )}
    </QueryState>
  );
}

function ModuleDialog({
  flat,
  existing,
  parentId = '',
  onClose,
}: {
  flat: Module[];
  existing?: Module;
  parentId?: string;
  onClose: (created?: Module) => void;
}) {
  const {t} = useI18n();
  const [name, setName] = useState(existing?.name ?? '');
  const [parent, setParent] = useState(existing?.parentId ?? parentId);
  const [sort, setSort] = useState<number | undefined>(existing?.sort);
  const save = useSave(
    () =>
      existing
        ? endpoints.updateModule(existing.id, {name: name.trim(), ...(sort !== undefined ? {sort} : {})})
        : endpoints.createModule({name: name.trim(), ...(parent ? {parentId: parent} : {}), ...(sort !== undefined ? {sort} : {})}),
    [keys.modules],
    (m) => onClose(existing ? undefined : m),
  );
  return (
    <Dialog
      open
      onOpenChange={(open) => !open && !save.isPending && onClose()}
      title={existing ? t('Edit {name}', {name: existing.name}) : t('New module')}
      actions={
        <>
          <Button onClick={() => onClose()} disabled={save.isPending}>
            {t('Cancel')}
          </Button>
          <Button variant="primary" disabled={!name.trim() || save.isPending} onClick={() => save.mutate(undefined)}>
            {save.isPending ? t('Saving…') : t('Save')}
          </Button>
        </>
      }
    >
      <Field label={t('Name')} required>
        <Input value={name} onChange={(e) => setName(e.target.value)} autoFocus />
      </Field>
      <Field label={t('Parent module')} hint={existing ? t('The parent cannot be changed after creation.') : undefined}>
        <Select
          value={parent}
          onChange={setParent}
          disabled={!!existing}
          options={[{value: '', label: t('None (top level)')}, ...flat.map((m) => ({value: m.id, label: m.path || m.name}))]}
        />
      </Field>
      <Field label={t('Sort order')} hint={t('Lower numbers are listed first.')}>
        <NumberInput value={sort} onChange={setSort} />
      </Field>
      <ErrorMessage error={save.error} />
    </Dialog>
  );
}
