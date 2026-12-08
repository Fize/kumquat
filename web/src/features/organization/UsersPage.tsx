import {useState} from 'react';
import {Link, useSearchParams} from 'react-router-dom';
import {endpoints} from '../../api/endpoints';
import {keys, useRolePermissions, useRoles, useSave, useUser, useUsers} from '../../api/queries';
import type {User} from '../../api/types';
import {useI18n} from '../../i18n';
import {can, isAdmin} from '../../lib/permissions';
import {formatTime} from '../../lib/format';
import {
  ActionsMenu,
  Badge,
  Button,
  ConfirmDelete,
  CopyId,
  DataTable,
  Dialog,
  Drawer,
  Empty,
  ErrorMessage,
  Field,
  Input,
  Card,
  PageHeader,
  Pagination,
  QueryState,
  Select,
} from '../../design';
import {useSession} from '../../app/session';
import {useScope} from '../../app/scope';
import {PermissionMatrix} from './RolesPage';

const SIZE = 20;

export function UsersPage() {
  const {t} = useI18n();
  const {user: me} = useSession();
  const [params, setParams] = useSearchParams();
  const selected = params.get('selected') ?? '';
  const [page, setPage] = useState(1);
  const [editing, setEditing] = useState<User | 'new' | null>(null);
  const [deleting, setDeleting] = useState<User | null>(null);
  const query = useUsers({page, size: SIZE});
  const writable = can(me, 'user', 'write');
  const remove = useSave((id: string) => endpoints.deleteUser(id), [keys.users], () => setDeleting(null));

  return (
    <>
      <PageHeader
        title={t('Users')}
        description={t('Each user has one role and may be bound to a module, which limits what they can manage.')}
        actions={
          writable && (
            <Button variant="primary" icon="plus" onClick={() => setEditing('new')}>
              {t('New user')}
            </Button>
          )
        }
      />
      <Card flush>
        <QueryState query={query}>
          {(data) => (
            <>
              <DataTable
                caption={t('Users')}
                rows={data.list}
                rowKey={(u) => u.id}
                selectedKey={selected}
                onRowClick={(u) => setParams({selected: u.id})}
                empty={<Empty title={t('No users')} />}
                columns={[
                  {
                    key: 'username',
                    header: t('User'),
                    sortValue: (u) => u.username,
                    render: (u) => (
                      <div className="stack" style={{gap: 0}}>
                        <strong>
                          {u.nickname || u.username} {u.id === me?.id && <Badge tone="brand">{t('You')}</Badge>}
                        </strong>
                        <span className="text-small text-secondary">
                          {u.username} · {u.email}
                        </span>
                      </div>
                    ),
                  },
                  {key: 'role', header: t('Role'), sortValue: (u) => u.role?.name ?? '', render: (u) => <Badge tone={u.role?.name === 'admin' ? 'brand' : 'neutral'}>{u.role?.name ?? '—'}</Badge>},
                  {key: 'module', header: t('Module'), render: (u) => u.module?.path || u.module?.name || <span className="text-secondary">{t('No module')}</span>},
                  {
                    key: 'actions',
                    header: <span className="visually-hidden">{t('Actions')}</span>,
                    className: 'table__actions',
                    render: (u) => (
                      <ActionsMenu
                        label={t('Actions for {name}', {name: u.username})}
                        actions={[
                          {label: t('Edit'), icon: 'edit', hidden: !writable, onSelect: () => setEditing(u)},
                          {label: t('Delete'), icon: 'trash', danger: true, hidden: !writable || u.id === me?.id, onSelect: () => setDeleting(u)},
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
      {selected && <UserDrawer id={selected} onClose={() => setParams({})} onEdit={setEditing} />}
      {editing && <UserDialog existing={editing === 'new' ? undefined : editing} onClose={() => setEditing(null)} />}
      {deleting && (
        <ConfirmDelete
          open
          onOpenChange={(open) => !open && setDeleting(null)}
          name={deleting.username}
          description={t('The last administrator cannot be deleted.')}
          onConfirm={() => remove.mutate(deleting.id)}
          pending={remove.isPending}
          error={remove.error}
        />
      )}
    </>
  );
}

function UserDrawer({id, onClose, onEdit}: {id: string; onClose: () => void; onEdit: (u: User) => void}) {
  const {t, locale} = useI18n();
  const {user: me} = useSession();
  const query = useUser(id);
  const roleId = query.data?.role?.id ?? query.data?.roleId;
  const permissions = useRolePermissions(can(me, 'role', 'read') ? roleId : undefined);
  return (
    <Drawer
      open
      onOpenChange={(open) => !open && onClose()}
      title={query.data?.nickname || query.data?.username || t('User')}
      footer={
        query.data &&
        can(me, 'user', 'write') && (
          <Button icon="edit" onClick={() => onEdit(query.data!)}>
            {t('Edit')}
          </Button>
        )
      }
    >
      <QueryState query={query}>
        {(u) => (
          <div className="stack">
            <dl className="meta">
              <dt>{t('ID')}</dt>
              <dd>
                <CopyId value={u.id} />
              </dd>
              <dt>{t('Username')}</dt>
              <dd>{u.username}</dd>
              <dt>{t('Email')}</dt>
              <dd>{u.email}</dd>
              <dt>{t('Role')}</dt>
              <dd>{u.role ? <Link to={`/organization/roles?selected=${u.role.id}`}>{u.role.name}</Link> : '—'}</dd>
              <dt>{t('Module')}</dt>
              <dd>
                {u.module ? <Link to={`/organization/modules?selected=${u.module.id}`}>{u.module.path || u.module.name}</Link> : t('No module')}
              </dd>
              <dt>{t('Created')}</dt>
              <dd>{formatTime(u.createdAt, locale)}</dd>
            </dl>
            {permissions.data && (
              <Card title={t('Effective permissions')} flush>
                <PermissionMatrix permissions={permissions.data.permissions} />
              </Card>
            )}
          </div>
        )}
      </QueryState>
    </Drawer>
  );
}

function UserDialog({existing, onClose}: {existing?: User; onClose: () => void}) {
  const {t} = useI18n();
  const {user: me} = useSession();
  const {modules} = useScope();
  const roles = useRoles(can(me, 'role', 'read'));
  const [username, setUsername] = useState(existing?.username ?? '');
  const [email, setEmail] = useState(existing?.email ?? '');
  const [password, setPassword] = useState('');
  const [nickname, setNickname] = useState(existing?.nickname ?? '');
  const [roleId, setRoleId] = useState(existing?.role?.id ?? existing?.roleId ?? '');
  const [moduleId, setModuleId] = useState(existing?.module?.id ?? existing?.moduleId ?? '');
  const roleOptions = (roles.data ?? [])
    .filter((r) => isAdmin(me) || r.name !== 'admin')
    .map((r) => ({value: r.id, label: r.name}));
  const passwordInvalid = !existing && (password.length < 6 || password.length > 32);
  const save = useSave(
    () =>
      existing
        ? endpoints.updateUser(existing.id, {nickname, roleId, moduleId})
        : endpoints.createUser({username: username.trim(), email: email.trim(), password, nickname, roleId, ...(moduleId ? {moduleId} : {})}),
    [keys.users],
    () => onClose(),
  );
  const invalid = !roleId || (!existing && (!username.trim() || !email.trim() || passwordInvalid));
  return (
    <Dialog
      open
      onOpenChange={(open) => !open && !save.isPending && onClose()}
      title={existing ? t('Edit {name}', {name: existing.username}) : t('New user')}
      actions={
        <>
          <Button onClick={onClose} disabled={save.isPending}>
            {t('Cancel')}
          </Button>
          <Button variant="primary" disabled={invalid || save.isPending} onClick={() => save.mutate(undefined)}>
            {save.isPending ? t('Saving…') : t('Save')}
          </Button>
        </>
      }
    >
      <div className="grid-2">
        <Field label={t('Username')} required hint={existing ? t('Username and email cannot be changed.') : t('3–32 characters.')}>
          <Input value={username} disabled={!!existing} minLength={3} maxLength={32} onChange={(e) => setUsername(e.target.value)} autoComplete="off" />
        </Field>
        <Field label={t('Email')} required>
          <Input type="email" value={email} disabled={!!existing} onChange={(e) => setEmail(e.target.value)} autoComplete="off" />
        </Field>
      </div>
      {!existing && (
        <Field label={t('Initial password')} required hint={t('6–32 characters. Share it securely; the user can change it later.')} error={password && passwordInvalid ? t('6–32 characters.') : undefined}>
          <Input type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="new-password" />
        </Field>
      )}
      <Field label={t('Display name')}>
        <Input value={nickname} onChange={(e) => setNickname(e.target.value)} />
      </Field>
      <div className="grid-2">
        <Field label={t('Role')} required>
          <Select value={roleId} onChange={setRoleId} placeholder={t('Select…')} options={roleOptions} />
        </Field>
        <Field label={t('Module')} hint={t('Non-admin users only see resources inside their module; without a module they see none.')}>
          <Select value={moduleId} onChange={setModuleId} options={[{value: '', label: t('No module')}, ...modules.map((m) => ({value: m.id, label: m.path || m.name}))]} />
        </Field>
      </div>
      <ErrorMessage error={save.error} />
    </Dialog>
  );
}
