import {useState} from 'react';
import {Link, useNavigate, useParams, useSearchParams} from 'react-router-dom';
import {endpoints} from '../../api/endpoints';
import {keys, useApplications, useProject, useProjects, useSave, useWorkspaces} from '../../api/queries';
import type {ApplicationResource, Project, ProjectConfig, WorkspaceResource} from '../../api/types';
import {useI18n} from '../../i18n';
import {can} from '../../lib/permissions';
import {formatTime} from '../../lib/format';
import {quotaNearlyFull} from '../../lib/desired';
import {moduleLabel} from '../../lib/modules';
import {
  ActionsMenu,
  Badge,
  Button,
  Card,
  ConfirmDelete,
  CopyId,
  DataTable,
  Dialog,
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
  Skeleton,
  Tabs,
  needsAttention,
} from '../../design';
import {useSession} from '../../app/session';
import {useScope} from '../../app/scope';
import {useTab} from '../../app/urlState';
import {Breadcrumb, ModuleLink, ResourceStatus, useApplicationColumns} from '../resources/shared';

const SIZE = 20;

// Health sums up the applications of a project or workspace: how many need
// someone, or that all is well.
export function Health({apps}: {apps: ApplicationResource[]}) {
  const {t} = useI18n();
  if (apps.length === 0) return <span className="text-secondary">—</span>;
  const attention = apps.filter((a) => needsAttention(a.status)).length;
  return attention ? (
    <Badge tone="danger" icon="error">
      {t('{count} need attention', {count: attention})}
    </Badge>
  ) : (
    <Badge tone="success" icon="success">
      {t('Healthy')}
    </Badge>
  );
}

// ProjectsPage is where work on the business starts: each project with its
// workspaces, applications and their health. Projects with applications in
// trouble come first.
export function ProjectsPage() {
  const {t} = useI18n();
  const {user} = useSession();
  const navigate = useNavigate();
  const {modules, moduleId: scopeModule} = useScope();
  const [params, setParams] = useSearchParams();
  const moduleFilter = params.get('module') ?? scopeModule;
  const [page, setPage] = useState(1);
  const [creating, setCreating] = useState(false);
  const query = useProjects({page, size: SIZE}, moduleFilter || undefined);
  const workspaces = useWorkspaces(can(user, 'workspace', 'read'));
  const apps = useApplications(can(user, 'application', 'read'));
  const writable = can(user, 'project', 'write');
  const owned = (p: Project) => ({
    workspaces: (workspaces.data ?? []).filter((w) => w.projectId === p.id),
    apps: (apps.data ?? []).filter((a) => a.projectId === p.id),
  });
  const attention = (p: Project) => owned(p).apps.filter((a) => needsAttention(a.status)).length;

  return (
    <>
      <PageHeader
        title={t('Projects')}
        description={t('Projects belong to a module and own workspaces and applications.')}
        actions={
          writable && (
            <Button variant="primary" icon="plus" onClick={() => setCreating(true)}>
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
                const next = new URLSearchParams(params);
                if (v) next.set('module', v);
                else next.delete('module');
                setParams(next, {replace: true});
              }}
              options={[
                {value: '', label: t('All modules')},
                ...modules.map((m) => ({
                  value: m.id,
                  label: m.path || m.name,
                })),
              ]}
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
                rows={[...data.list].sort((a, b) => attention(b) - attention(a) || a.name.localeCompare(b.name))}
                rowKey={(p) => p.id}
                onRowClick={(p) => navigate(`/projects/${p.id}`)}
                empty={
                  <Empty title={t('No projects')}>
                    {writable ? (
                      <Button icon="plus" onClick={() => setCreating(true)}>
                        {t('New project')}
                      </Button>
                    ) : (
                      <span>{t('Projects are created by an administrator.')}</span>
                    )}
                  </Empty>
                }
                columns={[
                  {
                    key: 'name',
                    header: t('Project'),
                    sortValue: (p) => p.name,
                    render: (p) => <Link to={`/projects/${p.id}`}>{p.name}</Link>,
                  },
                  {
                    key: 'module',
                    header: t('Module'),
                    sortValue: (p) => moduleLabel(modules, p.moduleId),
                    render: (p) => p.module?.path || moduleLabel(modules, p.moduleId),
                  },
                  {
                    key: 'workspaces',
                    header: t('Workspaces'),
                    sortValue: (p) => owned(p).workspaces.length,
                    render: (p) => owned(p).workspaces.length,
                  },
                  {
                    key: 'apps',
                    header: t('Applications'),
                    sortValue: (p) => owned(p).apps.length,
                    render: (p) => owned(p).apps.length,
                  },
                  {
                    key: 'health',
                    header: t('Status'),
                    sortValue: (p) => -attention(p),
                    render: (p) => <Health apps={owned(p).apps} />,
                  },
                ]}
              />
              {data.total > SIZE && <Pagination page={page} size={SIZE} total={data.total} onPage={setPage} />}
            </>
          )}
        </QueryState>
      </Card>
      {creating && <ProjectDialog defaultModule={moduleFilter} onClose={() => setCreating(false)} />}
    </>
  );
}

export function ProjectDetailPage() {
  const {id} = useParams();
  const query = useProject(id);
  return <QueryState query={query}>{(p) => <ProjectDetail project={p} />}</QueryState>;
}

const projectTabs = ['apps', 'workspaces', 'settings'] as const;

// ProjectDetail is a developer's home in the business: the applications of
// the project grouped by the workspace they run in, with deploying one a
// click away from where it lands.
function ProjectDetail({project}: {project: Project}) {
  const {t, locale} = useI18n();
  const {user} = useSession();
  const navigate = useNavigate();
  const [tab, setTab] = useTab(projectTabs);
  const [editing, setEditing] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const workspaces = useWorkspaces(can(user, 'workspace', 'read'));
  const apps = useApplications(can(user, 'application', 'read'));
  const owned = (workspaces.data ?? []).filter((w) => w.projectId === project.id).sort((a, b) => a.name.localeCompare(b.name));
  const ownedApps = (apps.data ?? []).filter((a) => a.projectId === project.id);
  const deployable = owned.filter((w) => w.state !== 'unassigned' && w.syncState !== 'deleting');
  const canDeploy = can(user, 'application', 'write') && deployable.length > 0;
  const writable = can(user, 'project', 'write');
  const loading = workspaces.isPending || apps.isPending;
  const remove = useSave(
    () => endpoints.deleteProject(project.id),
    [keys.projects],
    () => navigate('/projects'),
  );
  const deployTo = (w?: WorkspaceResource) =>
    navigate(w ? `/applications/new?workspaceId=${w.id}` : deployable.length === 1 ? `/applications/new?workspaceId=${deployable[0].id}` : '/applications/new');

  return (
    <>
      <PageHeader
        breadcrumb={<Breadcrumb items={[{to: '/projects', label: t('Projects')}]} />}
        title={
          <span className="row">
            {project.name}
            {!loading && ownedApps.length > 0 && <Health apps={ownedApps} />}
          </span>
        }
        description={
          <span className="row">
            <span>
              {t('Module')} <ModuleLink id={project.moduleId} />
            </span>
            <span aria-hidden="true">·</span>
            <CopyId value={project.id} />
          </span>
        }
        actions={
          <>
            {canDeploy && (
              <Button variant="primary" icon="plus" onClick={() => deployTo()}>
                {t('Deploy application')}
              </Button>
            )}
            {can(user, 'workspace', 'write') && (
              <Button icon="workspace" onClick={() => navigate(`/workspaces/new?projectId=${project.id}`)}>
                {t('Create workspace')}
              </Button>
            )}
            {writable && (
              <ActionsMenu
                label={t('Actions for {name}', {name: project.name})}
                actions={[
                  {
                    label: t('Edit'),
                    icon: 'edit',
                    onSelect: () => setEditing(true),
                  },
                  {
                    label: t('Delete'),
                    icon: 'trash',
                    danger: true,
                    onSelect: () => setDeleting(true),
                  },
                ]}
              />
            )}
          </>
        }
      />
      <Tabs
        label={t('Project sections')}
        value={tab}
        onChange={(v) => setTab(v)}
        items={[
          {
            value: 'apps',
            label: t('Applications ({count})', {count: ownedApps.length}),
            content: loading ? (
              <Card>
                <Skeleton />
              </Card>
            ) : owned.length === 0 ? (
              <NoWorkspaces projectId={project.id} />
            ) : (
              <div className="stack">
                {owned.map((w) => (
                  <WorkspaceGroup
                    key={w.id}
                    workspace={w}
                    apps={ownedApps.filter((a) => a.parentId === w.id)}
                    onDeploy={can(user, 'application', 'write') ? deployTo : undefined}
                  />
                ))}
              </div>
            ),
          },
          {
            value: 'workspaces',
            label: t('Workspaces ({count})', {count: owned.length}),
            content: (
              <Card flush>
                {loading ? (
                  <div style={{padding: 'var(--spacing-l)'}}>
                    <Skeleton />
                  </div>
                ) : owned.length === 0 ? (
                  <NoWorkspaces projectId={project.id} />
                ) : (
                  <DataTable
                    caption={t('Workspaces')}
                    rows={owned}
                    rowKey={(w) => w.id}
                    onRowClick={(w) => navigate(`/workspaces/${w.id}`)}
                    columns={[
                      {
                        key: 'name',
                        header: t('Name'),
                        sortValue: (w) => w.name,
                        render: (w) => <Link to={`/workspaces/${w.id}`}>{w.name}</Link>,
                      },
                      {
                        key: 'status',
                        header: t('Status'),
                        render: (w) => <ResourceStatus resource={w} />,
                      },
                      {
                        key: 'namespace',
                        header: t('Namespace'),
                        render: (w) => <code>{w.desired.workspace.namespace}</code>,
                      },
                      {
                        key: 'clusters',
                        header: t('Clusters'),
                        render: (w) => (w.observed.workspace?.appliedClusters ?? []).join(', ') || '—',
                      },
                      {
                        key: 'quota',
                        header: t('Quota'),
                        render: (w) => {
                          const full = quotaNearlyFull(w.observed.workspace?.quota);
                          return full.length ? (
                            <Badge tone="warning" icon="warning">
                              {t('Quota {resource} at {percent}%', {
                                resource: full[0].name,
                                percent: Math.round(full[0].ratio * 100),
                              })}
                            </Badge>
                          ) : (
                            '—'
                          );
                        },
                      },
                      {
                        key: 'apps',
                        header: t('Applications'),
                        render: (w) => ownedApps.filter((a) => a.parentId === w.id).length,
                      },
                    ]}
                  />
                )}
              </Card>
            ),
          },
          {
            value: 'settings',
            label: t('Settings'),
            content: (
              <div className="grid-2">
                <Card title={t('Summary')}>
                  <dl className="meta">
                    <dt>{t('ID')}</dt>
                    <dd>
                      <CopyId value={project.id} />
                    </dd>
                    <dt>{t('Module')}</dt>
                    <dd>
                      <ModuleLink id={project.moduleId} />
                    </dd>
                    <dt>{t('Created')}</dt>
                    <dd>{formatTime(project.createdAt, locale)}</dd>
                    <dt>{t('Updated')}</dt>
                    <dd>{formatTime(project.updatedAt, locale)}</dd>
                  </dl>
                </Card>
                <Card
                  title={t('Settings')}
                  actions={
                    writable && (
                      <Button icon="edit" onClick={() => setEditing(true)}>
                        {t('Edit')}
                      </Button>
                    )
                  }
                >
                  {Object.keys(project.config ?? {}).length === 0 ? (
                    <span className="text-secondary">{t('No settings')}</span>
                  ) : (
                    <dl className="meta">
                      {Object.entries(project.config ?? {}).map(([k, v]) => (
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
              </div>
            ),
          },
        ]}
      />
      {editing && <ProjectDialog existing={project} defaultModule={project.moduleId} onClose={() => setEditing(false)} />}
      {deleting && (
        <ConfirmDelete
          open
          onOpenChange={(open) => !open && setDeleting(false)}
          name={project.name}
          description={
            owned.length
              ? t('Delete the {count} workspaces of this project first.', {
                  count: owned.length,
                })
              : t('Projects that still own workspaces cannot be deleted.')
          }
          onConfirm={() => remove.mutate(undefined)}
          pending={remove.isPending}
          error={remove.error}
        />
      )}
    </>
  );
}

// NoWorkspaces is the first thing a new project shows: applications run in a
// workspace, so that comes first.
function NoWorkspaces({projectId}: {projectId: string}) {
  const {t} = useI18n();
  const {user} = useSession();
  return (
    <Empty title={t('This project has no workspaces yet')}>
      {can(user, 'workspace', 'write') ? (
        <Link to={`/workspaces/new?projectId=${projectId}`}>{t('Create a workspace first: applications run in one.')}</Link>
      ) : (
        <span>{t('Applications run in a workspace. Ask an administrator for one.')}</span>
      )}
    </Empty>
  );
}

// WorkspaceGroup is one workspace of a project with the applications in it.
// The header says where it deploys: the namespace and the clusters it is on,
// and warns when a quota is nearly used up, before a deploy fails on it.
function WorkspaceGroup({workspace, apps, onDeploy}: {workspace: WorkspaceResource; apps: ApplicationResource[]; onDeploy?: (w: WorkspaceResource) => void}) {
  const {t} = useI18n();
  const navigate = useNavigate();
  const columns = useApplicationColumns();
  const clusters = workspace.observed.workspace?.appliedClusters ?? [];
  const full = quotaNearlyFull(workspace.observed.workspace?.quota);
  const open = workspace.state !== 'unassigned' && workspace.syncState !== 'deleting';
  return (
    <Card
      flush
      title={
        <span className="stack stack--s">
          <span className="row">
            <Link to={`/workspaces/${workspace.id}`}>{workspace.name}</Link>
            <ResourceStatus resource={workspace} />
            {full.length > 0 && (
              <Link to={`/workspaces/${workspace.id}`} title={full.map((f) => `${f.name} ${Math.round(f.ratio * 100)}%`).join(', ')}>
                <Badge tone="warning" icon="warning">
                  {t('Quota {resource} at {percent}%', {
                    resource: full[0].name,
                    percent: Math.round(full[0].ratio * 100),
                  })}
                </Badge>
              </Link>
            )}
          </span>
          {/* Where the workspace is provisioned is in its own page; here only a
              workspace that cannot take applications yet says so. */}
          {clusters.length === 0 && (
            <span className="text-secondary text-small" style={{fontWeight: 'normal'}}>
              {t('Not provisioned on any cluster yet')}
            </span>
          )}
        </span>
      }
      actions={
        onDeploy &&
        open && (
          <Button icon="plus" onClick={() => onDeploy(workspace)}>
            {t('Deploy here')}
          </Button>
        )
      }
    >
      <DataTable
        caption={workspace.name}
        rows={[...apps].sort((a, b) => Number(needsAttention(b.status)) - Number(needsAttention(a.status)) || a.name.localeCompare(b.name))}
        rowKey={(a) => a.id}
        onRowClick={(a) => navigate(`/applications/${a.id}`)}
        empty={<Empty title={t('No applications in this workspace')} />}
        columns={columns}
      />
    </Card>
  );
}

type ConfigType = 'string' | 'number' | 'boolean';
type ConfigRow = {key: string; type: ConfigType; value: string};

const toRows = (config: ProjectConfig | undefined): ConfigRow[] =>
  Object.entries(config ?? {}).map(([key, v]) => ({
    key,
    type: typeof v as ConfigType,
    value: String(v),
  }));

function toConfig(rows: ConfigRow[]): {
  config: ProjectConfig;
  invalid: string[];
} {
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
    () => (existing ? endpoints.updateProject(existing.id, {name: name.trim(), config}) : endpoints.createProject({name: name.trim(), moduleId, config})),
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
          options={modules.map((m) => ({
            value: m.id,
            label: m.path || m.name,
          }))}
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
                onChange={(v) =>
                  set(i, {
                    type: v as ConfigType,
                    value: v === 'boolean' ? 'false' : r.value,
                  })
                }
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
