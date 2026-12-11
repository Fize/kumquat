import {useState} from 'react';
import {useSearchParams} from 'react-router-dom';
import {endpoints} from '../../api/endpoints';
import {keys, useRole, useRolePermissions, useRoles, useSave} from '../../api/queries';
import type {Permission, PermissionInput, Role} from '../../api/types';
import {useI18n, type MessageKey} from '../../i18n';
import {can} from '../../lib/permissions';
import {formatTime} from '../../lib/format';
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
  Icon,
  Input,
  Message,
  PageHeader,
  QueryState,
  Select,
  Tag,
  useToast,
} from '../../design';
import {useSession} from '../../app/session';

type GrantResource = PermissionInput['resource'];
type GrantAction = PermissionInput['action'];

const resources: [Exclude<GrantResource, '*'>, MessageKey][] = [
  ['application', 'Applications'],
  ['workspace', 'Workspaces'],
  ['cluster', 'Clusters'],
  ['addon', 'Add-ons'],
  ['module', 'Modules'],
  ['project', 'Projects'],
  ['user', 'Users'],
  ['role', 'Roles'],
];
const actions = ['read', 'write'] as const;
const actionLabel = (a: GrantAction, t: (k: MessageKey) => string) => (a === 'read' ? t('Read') : a === 'write' ? t('Write and delete') : t('All actions'));

// PermissionMatrix shows the effective decision per resource and action,
// evaluated with the same rules as the API (wildcards, deny wins).
export function PermissionMatrix({permissions}: {permissions: Permission[]}) {
  const {t} = useI18n();
  const subject = {permissions};
  const explicitDeny = (resource: string, action: string) =>
    permissions.some((p) => p.effect === 'deny' && (p.resource === '*' || p.resource === resource) && (p.action === '*' || p.action === action));
  return (
    <div className="table-wrap">
      <table className="table matrix">
        <caption className="visually-hidden">{t('Effective permissions')}</caption>
        <thead>
          <tr>
            <th scope="col">{t('Resource')}</th>
            {actions.map((a) => (
              <th key={a} scope="col">
                {actionLabel(a, t)}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {resources.map(([resource, label]) => (
            <tr key={resource}>
              <th scope="row" style={{fontWeight: 'var(--font-weight-regular)'}}>
                {t(label)}
              </th>
              {actions.map((action) => {
                const allowed = can(subject, resource, action);
                const denied = explicitDeny(resource, action);
                return (
                  <td key={action}>
                    {allowed ? (
                      <Badge tone="success" icon="check">
                        {t('Allowed')}
                      </Badge>
                    ) : denied ? (
                      <Badge tone="danger" icon="close">
                        {t('Denied')}
                      </Badge>
                    ) : (
                      <span className="text-secondary" aria-label={t('Not granted')}>
                        —
                      </span>
                    )}
                  </td>
                );
              })}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

type Cell = '' | 'allow' | 'deny';
const cellKey = (resource: string, action: string) => `${resource}:${action}`;

// RuleEditor edits the rules of a role as a grid: every resource (and all
// resources) by read, write and all actions, each unset, allowed or denied.
function RuleEditor({value, onChange}: {value: Record<string, Cell>; onChange: (value: Record<string, Cell>) => void}) {
  const {t} = useI18n();
  const rows: [GrantResource, string][] = [['*', t('All resources')], ...resources.map(([r, l]) => [r, t(l)] as [GrantResource, string])];
  const columns: GrantAction[] = ['read', 'write', '*'];
  return (
    <div className="table-wrap">
      <table className="table matrix">
        <caption className="visually-hidden">{t('Rules')}</caption>
        <thead>
          <tr>
            <th scope="col">{t('Resource')}</th>
            {columns.map((a) => (
              <th key={a} scope="col">
                {actionLabel(a, t)}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map(([resource, label]) => (
            <tr key={resource}>
              <th scope="row" style={{fontWeight: resource === '*' ? 'var(--font-weight-semibold)' : 'var(--font-weight-regular)'}}>
                {label}
              </th>
              {columns.map((action) => {
                const key = cellKey(resource, action);
                return (
                  <td key={action}>
                    <Select
                      aria-label={`${label} · ${actionLabel(action, t)}`}
                      value={value[key] ?? ''}
                      onChange={(cell) => onChange({...value, [key]: cell as Cell})}
                      options={[
                        {value: '', label: '—'},
                        {value: 'allow', label: t('Allow')},
                        {value: 'deny', label: t('Deny')},
                      ]}
                    />
                  </td>
                );
              })}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

const toCells = (permissions: Permission[]): Record<string, Cell> =>
  Object.fromEntries(permissions.map((p) => [cellKey(p.resource, p.action), p.effect]));
const toRules = (cells: Record<string, Cell>): PermissionInput[] =>
  Object.entries(cells)
    .filter(([, effect]) => effect)
    .map(([key, effect]) => {
      const [resource, action] = key.split(':');
      return {resource: resource as GrantResource, action: action as GrantAction, effect: effect as 'allow' | 'deny'};
    });

const rolePattern = /^[a-z][a-z0-9-]{1,31}$/;

export function RolesPage() {
  const {t} = useI18n();
  const {user} = useSession();
  const query = useRoles();
  const [params, setParams] = useSearchParams();
  const [creating, setCreating] = useState(false);
  const selected = params.get('selected') ?? query.data?.[0]?.id ?? '';
  const writable = can(user, 'role', 'write');
  return (
    <>
      <PageHeader
        title={t('Roles and permissions')}
        description={t('Every page and action in the console follows these permissions. The admin, member and guest roles are built in.')}
        actions={
          writable && (
            <Button variant="primary" icon="plus" onClick={() => setCreating(true)}>
              {t('Create role')}
            </Button>
          )
        }
      />
      <div className="split">
        <Card title={t('Roles')} flush>
          <QueryState query={query}>
            {(roles) => (
              <DataTable
                caption={t('Roles')}
                rows={roles}
                rowKey={(r) => r.id}
                selectedKey={selected}
                onRowClick={(r) => setParams({selected: r.id})}
                empty={<Empty title={t('No roles')} />}
                columns={[
                  {
                    key: 'name',
                    header: t('Name'),
                    render: (r) => (
                      <span className="row">
                        <Icon name="shield" />
                        {r.name}
                        {r.builtin && <Tag>{t('Built in')}</Tag>}
                      </span>
                    ),
                  },
                ]}
              />
            )}
          </QueryState>
        </Card>
        {selected ? (
          <RoleDetail key={selected} id={selected} writable={writable} onDeleted={() => setParams({})} />
        ) : (
          <Card>
            <Empty title={t('Select a role')} />
          </Card>
        )}
      </div>
      {creating && <CreateRole onClose={() => setCreating(false)} onCreated={(role) => setParams({selected: role.id})} />}
    </>
  );
}

function CreateRole({onClose, onCreated}: {onClose: () => void; onCreated: (role: Role) => void}) {
  const {t} = useI18n();
  const [name, setName] = useState('');
  const [cells, setCells] = useState<Record<string, Cell>>({});
  const [touched, setTouched] = useState(false);
  const save = useSave(() => endpoints.createRole({name, permissions: toRules(cells)}), [keys.roles], (role) => {
    onCreated(role);
    onClose();
  });
  const nameError = !rolePattern.test(name) ? t('Lowercase letters, digits and hyphens; 2–32 characters, starting with a letter.') : undefined;
  return (
    <Dialog
      open
      wide
      onOpenChange={(open) => !open && onClose()}
      title={t('Create role')}
      description={t('You can only grant permissions you have yourself.')}
      actions={
        <>
          <Button onClick={onClose}>{t('Cancel')}</Button>
          <Button
            variant="primary"
            disabled={save.isPending}
            onClick={() => {
              setTouched(true);
              if (!nameError) save.mutate(undefined);
            }}
          >
            {t('Create')}
          </Button>
        </>
      }
    >
      <Field label={t('Name')} required error={touched ? nameError : undefined}>
        <Input value={name} onChange={(e) => setName(e.target.value.trim())} />
      </Field>
      <RuleEditor value={cells} onChange={setCells} />
      {save.error && <ErrorMessage error={save.error} />}
    </Dialog>
  );
}

function RoleDetail({id, writable, onDeleted}: {id: string; writable: boolean; onDeleted: () => void}) {
  const {t, locale} = useI18n();
  const toast = useToast();
  const role = useRole(id);
  const permissions = useRolePermissions(id);
  const [renaming, setRenaming] = useState(false);
  const [removing, setRemoving] = useState(false);
  const [editing, setEditing] = useState<Record<string, Cell> | null>(null);
  const remove = useSave(() => endpoints.deleteRole(id), [keys.roles], () => {
    setRemoving(false);
    onDeleted();
  });
  const saveRules = useSave((rules: PermissionInput[]) => endpoints.setRolePermissions(id, rules), [keys.roles, keys.me], () => {
    setEditing(null);
    toast({tone: 'success', title: t('Permissions saved')});
  });
  return (
    <div className="stack">
      <QueryState query={role}>
        {(r) => {
          const fixed = r.name === 'admin';
          return (
            <>
              <Card
                title={
                  <span className="row">
                    {r.name}
                    {r.builtin && <Tag>{t('Built in')}</Tag>}
                  </span>
                }
                actions={
                  writable && (
                    <ActionsMenu
                      label={t('Actions for {name}', {name: r.name})}
                      actions={[
                        {label: t('Edit permissions'), icon: 'edit', hidden: fixed || !!editing, onSelect: () => setEditing(toCells(permissions.data?.permissions ?? []))},
                        {label: t('Rename'), icon: 'edit', hidden: r.builtin, onSelect: () => setRenaming(true)},
                        {label: t('Delete'), icon: 'trash', danger: true, hidden: r.builtin, onSelect: () => setRemoving(true)},
                      ]}
                    />
                  )
                }
              >
                <dl className="meta">
                  <dt>{t('ID')}</dt>
                  <dd>
                    <CopyId value={r.id} />
                  </dd>
                  <dt>{t('Created')}</dt>
                  <dd>{formatTime(r.createdAt, locale)}</dd>
                </dl>
                {fixed && <span className="field__hint">{t('The admin role can do everything; its permissions cannot be changed.')}</span>}
              </Card>
              {renaming && <RenameRole role={r} onClose={() => setRenaming(false)} />}
              <ConfirmDelete
                open={removing}
                onOpenChange={setRemoving}
                name={r.name}
                description={t('Roles still assigned to users cannot be deleted.')}
                onConfirm={() => remove.mutate(undefined)}
                pending={remove.isPending}
                error={remove.error}
              />
            </>
          );
        }}
      </QueryState>
      {editing ? (
        <Card
          title={t('Edit permissions')}
          actions={
            <>
              <Button onClick={() => setEditing(null)}>{t('Cancel')}</Button>
              <Button variant="primary" disabled={saveRules.isPending} onClick={() => saveRules.mutate(toRules(editing))}>
                {t('Save')}
              </Button>
            </>
          }
        >
          <div className="stack">
            <Message>{t('Deny wins over allow. Write also allows deleting. You can only grant permissions you have yourself.')}</Message>
            <RuleEditor value={editing} onChange={setEditing} />
            {saveRules.error && <ErrorMessage error={saveRules.error} />}
            <span className="field__label">{t('Effective permissions')}</span>
            <PermissionMatrix permissions={toRules(editing)} />
          </div>
        </Card>
      ) : (
        <QueryState query={permissions}>
          {(data) => (
            <>
              <Card title={t('Effective permissions')} flush>
                <PermissionMatrix permissions={data.permissions} />
              </Card>
              <Card title={t('Rules')} flush>
                <DataTable
                  caption={t('Rules')}
                  rows={data.permissions}
                  rowKey={(p) => `${p.resource}:${p.action}:${p.effect}`}
                  empty={<Empty title={t('No rules: this role can do nothing.')} />}
                  columns={[
                    {key: 'resource', header: t('Resource'), render: (p) => <code>{p.resource}</code>},
                    {key: 'action', header: t('Action'), render: (p) => <code>{p.action}</code>},
                    {key: 'effect', header: t('Effect'), render: (p) => <Badge tone={p.effect === 'allow' ? 'success' : 'danger'}>{p.effect === 'allow' ? t('Allow') : t('Deny')}</Badge>},
                  ]}
                />
              </Card>
            </>
          )}
        </QueryState>
      )}
    </div>
  );
}

function RenameRole({role, onClose}: {role: Role; onClose: () => void}) {
  const {t} = useI18n();
  const [name, setName] = useState(role.name);
  const save = useSave(() => endpoints.renameRole(role.id, name), [keys.roles], onClose);
  const valid = rolePattern.test(name);
  return (
    <Dialog
      open
      onOpenChange={(open) => !open && onClose()}
      title={t('Rename {name}', {name: role.name})}
      actions={
        <>
          <Button onClick={onClose}>{t('Cancel')}</Button>
          <Button variant="primary" disabled={!valid || name === role.name || save.isPending} onClick={() => save.mutate(undefined)}>
            {t('Save')}
          </Button>
        </>
      }
    >
      <Field label={t('Name')} required error={valid ? undefined : t('Lowercase letters, digits and hyphens; 2–32 characters, starting with a letter.')}>
        <Input value={name} onChange={(e) => setName(e.target.value.trim())} />
      </Field>
      {save.error && <ErrorMessage error={save.error} />}
    </Dialog>
  );
}
