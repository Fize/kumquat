import {useSearchParams} from 'react-router-dom';
import {useRole, useRolePermissions, useRoles} from '../../api/queries';
import type {Permission} from '../../api/types';
import {useI18n, type MessageKey} from '../../i18n';
import {can} from '../../lib/permissions';
import {formatTime} from '../../lib/format';
import {Badge, Card, CopyId, DataTable, Empty, Icon, PageHeader, QueryState} from '../../design';

const resources: [string, MessageKey][] = [
  ['application', 'Applications'],
  ['workspace', 'Workspaces'],
  ['cluster', 'Clusters'],
  ['module', 'Modules'],
  ['project', 'Projects'],
  ['user', 'Users'],
  ['role', 'Roles'],
];
const actions = ['read', 'write'] as const;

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
                {a === 'read' ? t('Read') : t('Write and delete')}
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

export function RolesPage() {
  const {t} = useI18n();
  const query = useRoles();
  const [params, setParams] = useSearchParams();
  const selected = params.get('selected') ?? query.data?.[0]?.id ?? '';
  return (
    <>
      <PageHeader title={t('Roles and permissions')} description={t('Roles are predefined. Every page and action in the console follows these permissions.')} />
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
                      </span>
                    ),
                  },
                ]}
              />
            )}
          </QueryState>
        </Card>
        {selected ? <RoleDetail key={selected} id={selected} /> : <Card><Empty title={t('Select a role')} /></Card>}
      </div>
    </>
  );
}

function RoleDetail({id}: {id: string}) {
  const {t, locale} = useI18n();
  const role = useRole(id);
  const permissions = useRolePermissions(id);
  return (
    <div className="stack">
      <QueryState query={role}>
        {(r) => (
          <Card title={r.name}>
            <dl className="meta">
              <dt>{t('ID')}</dt>
              <dd>
                <CopyId value={r.id} />
              </dd>
              <dt>{t('Created')}</dt>
              <dd>{formatTime(r.createdAt, locale)}</dd>
            </dl>
          </Card>
        )}
      </QueryState>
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
                  {key: 'effect', header: t('Effect'), render: (p) => <Badge tone={p.effect === 'allow' ? 'success' : 'danger'}>{p.effect}</Badge>},
                ]}
              />
            </Card>
          </>
        )}
      </QueryState>
    </div>
  );
}
