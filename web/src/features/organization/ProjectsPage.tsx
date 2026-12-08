import {useState} from 'react';
import {Link, useSearchParams} from 'react-router-dom';
import {endpoints} from '../../api/endpoints';
import {keys, useApplications, useProject, useProjects, useSave, useWorkspaces} from '../../api/queries';
import type {Project, ProjectConfig} from '../../api/types';
import {useI18n} from '../../i18n';
import {can} from '../../lib/permissions';
import {formatTime} from '../../lib/format';
import {moduleLabel} from '../../lib/modules';
import {
  ActionsMenu,
  Button,
  Card,
  ConfirmDelete,
  CopyId,
  DataTable,
  Dialog,
  Drawer,
  Empty,
  ErrorMessage,
  Field,
  Fieldset,
  IconButton,
  Input,
  PageHeader,
  Pagination,
  QueryState,
  Select,
} from '../../design';
import {useSession} from '../../app/session';
import {useScope} from '../../app/scope';

const SIZE = 20;

export function ProjectsPage() {
  const {t} = useI18n();
  const {user} = useSession();
  const {modules, moduleId: scopeModule} = useScope();
  const [params, setParams] = useSearchParams();
  const moduleFilter = params.get('module') ?? scopeModule;
  const selected = params.get('selected') ?? '';
  const [page, setPage] = useState(1);
  const [editing, setEditing] = useState<Project | 'new' | null>(null);
  const [deleting, setDeleting] = useState<Project | null>(null);
  const query = useProjects({page, size: SIZE}, moduleFilter || undefined);
  const writable = can(user, 'project', 'write');
  const remove = useSave((id: string) => endpoints.deleteProject(id), [keys.projects], () => setDeleting(null));
  const setParam = (key: string, value: string) => {
    const next = new URLSearchParams(params);
    if (value) next.set(key, value);
    else next.delete(key);
    setParams(next);
  };

  return (
    <>
      <PageHeader
        title={t('Projects')}
        description={t('Projects belong to a module and own workspaces and applications.')}
        actions={
          writable && (
            <Button variant="primary" icon="plus" onClick={() => setEditing('new')}>
              {t('New project')}
            </Button>
          )
        }
      />
      {modules.length > 0 && (
        <div className="toolbar">
          <Field label={t('Module')} hint={t('Includes projects in sub-modules.')}>
            <Select
              value={moduleFilter}
              onChange={(v) => {
                setPage(1);
                setParam('module', v);
              }}
              options={[{value: '', label: t('All modules')}, ...modules.map((m) => ({value: m.id, label: m.path || m.name}))]}
            />
          </Field>
        </div>
      )}
      <Card flush>
        <QueryState query={query}>
          {(data) => (
            <>
              <DataTable
                caption={t('Projects')}
                rows={data.list}
                rowKey={(p) => p.id}
                selectedKey={selected}
                onRowClick={(p) => setParam('selected', p.id)}
                empty={<Empty title={t('No projects')} />}
                columns={[
                  {key: 'name', header: t('Name'), sortValue: (p) => p.name, render: (p) => <strong>{p.name}</strong>},
                  {key: 'module', header: t('Module'), sortValue: (p) => moduleLabel(modules, p.moduleId), render: (p) => p.module?.path || moduleLabel(modules, p.moduleId)},
                  {key: 'config', header: t('Settings'), render: (p) => Object.keys(p.config ?? {}).length},
                  {key: 'id', header: t('ID'), render: (p) => <code>{p.id}</code>},
                  {
                    key: 'actions',
                    header: <span className="visually-hidden">{t('Actions')}</span>,
                    className: 'table__actions',
                    render: (p) => (
                      <ActionsMenu
                        label={t('Actions for {name}', {name: p.name})}
                        actions={[
                          {label: t('Edit'), icon: 'edit', hidden: !writable, onSelect: () => setEditing(p)},
                          {label: t('Delete'), icon: 'trash', danger: true, hidden: !writable, onSelect: () => setDeleting(p)},
                        ]}
                      />
                    ),
                  },
                ]}
              />
              {data.total > SIZE && <Pagination page={page} size={SIZE} total={data.total} onPage={setPage} />}
            </>
          )}
        </QueryState>
      </Card>
      {selected && <ProjectDrawer id={selected} onClose={() => setParam('selected', '')} onEdit={(p) => setEditing(p)} />}
      {editing && <ProjectDialog existing={editing === 'new' ? undefined : editing} defaultModule={moduleFilter} onClose={() => setEditing(null)} />}
      {deleting && (
        <ConfirmDelete
          open
          onOpenChange={(open) => !open && setDeleting(null)}
          name={deleting.name}
          description={t('Projects that still own workspaces cannot be deleted.')}
          onConfirm={() => remove.mutate(deleting.id)}
          pending={remove.isPending}
          error={remove.error}
        />
      )}
    </>
  );
}

function ProjectDrawer({id, onClose, onEdit}: {id: string; onClose: () => void; onEdit: (p: Project) => void}) {
  const {t, locale} = useI18n();
  const {user} = useSession();
  const query = useProject(id);
  const workspaces = useWorkspaces(can(user, 'workspace', 'read'));
  const apps = useApplications(can(user, 'application', 'read'));
  const owned = (workspaces.data ?? []).filter((w) => w.projectId === id);
  const ownedApps = (apps.data ?? []).filter((a) => a.projectId === id);
  return (
    <Drawer
      open
      onOpenChange={(open) => !open && onClose()}
      title={query.data?.name ?? t('Project')}
      footer={
        query.data &&
        can(user, 'project', 'write') && (
          <Button icon="edit" onClick={() => onEdit(query.data!)}>
            {t('Edit')}
          </Button>
        )
      }
    >
      <QueryState query={query}>
        {(p) => (
          <div className="stack">
            <dl className="meta">
              <dt>{t('ID')}</dt>
              <dd>
                <CopyId value={p.id} />
              </dd>
              <dt>{t('Module')}</dt>
              <dd>
                <Link to={`/organization/modules?selected=${p.moduleId}`}>{p.module?.path || p.moduleId}</Link>
              </dd>
              <dt>{t('Created')}</dt>
              <dd>{formatTime(p.createdAt, locale)}</dd>
              <dt>{t('Updated')}</dt>
              <dd>{formatTime(p.updatedAt, locale)}</dd>
            </dl>
            <Card title={t('Settings')}>
              {Object.keys(p.config ?? {}).length === 0 ? (
                <span className="text-secondary">{t('No settings')}</span>
              ) : (
                <dl className="meta">
                  {Object.entries(p.config ?? {}).map(([k, v]) => (
                    <div key={k} style={{display: 'contents'}}>
                      <dt>
                        <code>{k}</code>
                      </dt>
                      <dd>
                        {String(v)} <span className="text-secondary text-small">({typeof v})</span>
                      </dd>
                    </div>
                  ))}
                </dl>
              )}
            </Card>
            <Card title={t('Workspaces ({count})', {count: owned.length})}>
              {owned.length ? (
                <ul style={{margin: 0, paddingInlineStart: 'var(--spacing-l)'}}>
                  {owned.map((w) => (
                    <li key={w.id}>
                      <Link to={`/workspaces/${w.id}`}>{w.name}</Link>
                    </li>
                  ))}
                </ul>
              ) : (
                <span className="text-secondary">{t('No workspaces')}</span>
              )}
            </Card>
            <Card title={t('Applications ({count})', {count: ownedApps.length})}>
              {ownedApps.length ? (
                <ul style={{margin: 0, paddingInlineStart: 'var(--spacing-l)'}}>
                  {ownedApps.map((a) => (
                    <li key={a.id}>
                      <Link to={`/applications/${a.id}`}>{a.name}</Link>
                    </li>
                  ))}
                </ul>
              ) : (
                <span className="text-secondary">{t('No applications')}</span>
              )}
            </Card>
          </div>
        )}
      </QueryState>
    </Drawer>
  );
}

type ConfigType = 'string' | 'number' | 'boolean';
type ConfigRow = {key: string; type: ConfigType; value: string};

const toRows = (config: ProjectConfig | undefined): ConfigRow[] =>
  Object.entries(config ?? {}).map(([key, v]) => ({key, type: typeof v as ConfigType, value: String(v)}));

function toConfig(rows: ConfigRow[]): {config: ProjectConfig; invalid: string[]} {
  const config: ProjectConfig = {};
  const invalid: string[] = [];
  for (const r of rows) {
    const key = r.key.trim();
    if (!key) continue;
    if (r.type === 'number') {
      if (r.value.trim() === '' || Number.isNaN(Number(r.value))) invalid.push(key);
      else config[key] = Number(r.value);
    } else if (r.type === 'boolean') config[key] = r.value === 'true';
    else config[key] = r.value;
  }
  return {config, invalid};
}

function ProjectDialog({existing, defaultModule, onClose}: {existing?: Project; defaultModule: string; onClose: () => void}) {
  const {t} = useI18n();
  const {modules} = useScope();
  const [name, setName] = useState(existing?.name ?? '');
  const [moduleId, setModuleId] = useState(existing?.moduleId ?? defaultModule);
  const [rows, setRows] = useState<ConfigRow[]>(() => toRows(existing?.config));
  const {config, invalid} = toConfig(rows);
  const save = useSave(
    () =>
      existing
        ? endpoints.updateProject(existing.id, {name: name.trim(), config})
        : endpoints.createProject({name: name.trim(), moduleId, config}),
    [keys.projects, keys.modules],
    () => onClose(),
  );
  const set = (i: number, patch: Partial<ConfigRow>) => setRows(rows.map((r, j) => (j === i ? {...r, ...patch} : r)));

  return (
    <Dialog
      open
      onOpenChange={(open) => !open && !save.isPending && onClose()}
      title={existing ? t('Edit {name}', {name: existing.name}) : t('New project')}
      actions={
        <>
          <Button onClick={onClose} disabled={save.isPending}>
            {t('Cancel')}
          </Button>
          <Button variant="primary" disabled={!name.trim() || !moduleId || invalid.length > 0 || save.isPending} onClick={() => save.mutate(undefined)}>
            {save.isPending ? t('Saving…') : t('Save')}
          </Button>
        </>
      }
    >
      <Field label={t('Name')} required>
        <Input value={name} onChange={(e) => setName(e.target.value)} autoFocus />
      </Field>
      <Field label={t('Module')} required hint={existing ? t('The module cannot be changed after creation.') : undefined}>
        <Select
          value={moduleId}
          onChange={setModuleId}
          disabled={!!existing}
          placeholder={t('Select…')}
          options={modules.map((m) => ({value: m.id, label: m.path || m.name}))}
        />
      </Field>
      <Fieldset
        legend={t('Settings')}
        hint={existing ? t('Saving replaces all settings with this list.') : undefined}
        error={invalid.length ? t('Not a number: {keys}', {keys: invalid.join(', ')}) : undefined}
      >
        <div className="editor-rows">
          {rows.map((r, i) => (
            <div className="editor-row editor-row--3" key={i}>
              <Input aria-label={t('Key')} placeholder={t('Key')} value={r.key} onChange={(e) => set(i, {key: e.target.value})} />
              <Select
                aria-label={t('Type')}
                value={r.type}
                onChange={(v) => set(i, {type: v as ConfigType, value: v === 'boolean' ? 'false' : r.value})}
                options={[
                  {value: 'string', label: t('Text')},
                  {value: 'number', label: t('Number')},
                  {value: 'boolean', label: t('Boolean')},
                ]}
              />
              {r.type === 'boolean' ? (
                <Select
                  aria-label={t('Value')}
                  value={r.value}
                  onChange={(v) => set(i, {value: v})}
                  options={[
                    {value: 'true', label: 'true'},
                    {value: 'false', label: 'false'},
                  ]}
                />
              ) : (
                <Input
                  aria-label={t('Value')}
                  placeholder={t('Value')}
                  inputMode={r.type === 'number' ? 'decimal' : undefined}
                  value={r.value}
                  onChange={(e) => set(i, {value: e.target.value})}
                />
              )}
              <IconButton label={t('Remove')} icon="trash" onClick={() => setRows(rows.filter((_, j) => j !== i))} />
            </div>
          ))}
          <div>
            <Button icon="plus" onClick={() => setRows([...rows, {key: '', type: 'string', value: ''}])}>
              {t('Add setting')}
            </Button>
          </div>
        </div>
      </Fieldset>
      <ErrorMessage error={save.error} />
    </Dialog>
  );
}
