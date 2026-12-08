import {Link, useNavigate} from 'react-router-dom';
import {isTerminal, useApplications, useClusters, useOperations, useWorkspaces} from '../../api/queries';
import {useI18n} from '../../i18n';
import {can} from '../../lib/permissions';
import {relativeTime} from '../../lib/format';
import {moduleLabel} from '../../lib/modules';
import {Badge, Button, Card, DataTable, Empty, PageHeader, Stat, StatusBadge, needsAttention} from '../../design';
import {useSession} from '../../app/session';
import {useScope} from '../../app/scope';
import {IdLink, SyncHealth} from '../resources/shared';

export function OverviewPage() {
  const {t, locale} = useI18n();
  const {user} = useSession();
  const {moduleId, modules, inScope} = useScope();
  const navigate = useNavigate();
  const canApps = can(user, 'application', 'read');
  const canSpaces = can(user, 'workspace', 'read');
  const canClusters = can(user, 'cluster', 'read');
  const apps = useApplications(canApps);
  const spaces = useWorkspaces(canSpaces);
  const clusters = useClusters(canClusters);
  const ops = useOperations({page: 1, size: 6});

  const scopedApps = (apps.data ?? []).filter((a) => a.state !== 'unassigned' && inScope(a.moduleId));
  const scopedSpaces = (spaces.data ?? []).filter((w) => w.state !== 'unassigned' && inScope(w.moduleId));
  const attention = scopedApps.filter((a) => needsAttention(a.syncState, a.observed.application?.healthPhase));
  const readyClusters = (clusters.data ?? []).filter((c) => c.observed.cluster?.state === 'Ready').length;
  const awaiting =
    (apps.data ?? []).filter((a) => a.state === 'unassigned').length +
    (spaces.data ?? []).filter((w) => w.state === 'unassigned').length +
    (clusters.data ?? []).filter((c) => c.state === 'discovered').length;
  const running = (ops.data?.list ?? []).filter((op) => !isTerminal(op)).length;
  const dash = (loading: boolean, value: number) => (loading ? '…' : value);

  return (
    <>
      <PageHeader
        title={t('Overview')}
        description={moduleId ? t('Scope: {module}', {module: moduleLabel(modules, moduleId)}) : t('Health of everything you can access.')}
        actions={
          can(user, 'application', 'write') && (
            <Button variant="primary" icon="plus" onClick={() => navigate('/applications/new')}>
              {t('Deploy application')}
            </Button>
          )
        }
      />
      <div className="stack">
        <div className="grid-4">
          {canApps && <Stat label={t('Applications')} value={dash(apps.isPending, scopedApps.length)} hint={t('{count} need attention', {count: attention.length})} />}
          {canSpaces && <Stat label={t('Workspaces')} value={dash(spaces.isPending, scopedSpaces.length)} />}
          {canClusters && (
            <Stat
              label={t('Clusters ready')}
              value={clusters.isPending ? '…' : `${readyClusters}/${clusters.data?.length ?? 0}`}
              hint={awaiting ? t('{count} awaiting adoption', {count: awaiting}) : undefined}
            />
          )}
          <Stat label={t('Operations in progress')} value={dash(ops.isPending, running)} />
        </div>

        <div className="grid-2">
          {canApps && (
            <Card title={t('Needs attention')} flush actions={<Link to="/applications">{t('All applications')}</Link>}>
              <DataTable
                caption={t('Needs attention')}
                rows={attention}
                rowKey={(a) => a.id}
                onRowClick={(a) => navigate(`/applications/${a.id}`)}
                empty={<Empty title={t('All applications are healthy')} />}
                columns={[
                  {key: 'name', header: t('Application'), render: (a) => <Link to={`/applications/${a.id}`}>{a.name}</Link>},
                  {key: 'status', header: t('Status'), render: (a) => <SyncHealth resource={a} />},
                ]}
              />
            </Card>
          )}
          {canClusters && (
            <Card title={t('Clusters')} flush actions={<Link to="/clusters">{t('All clusters')}</Link>}>
              <DataTable
                caption={t('Clusters')}
                rows={clusters.data ?? []}
                rowKey={(c) => c.id}
                onRowClick={(c) => navigate(`/clusters/${c.id}`)}
                empty={<Empty title={t('No clusters registered')} />}
                columns={[
                  {key: 'name', header: t('Cluster'), render: (c) => <Link to={`/clusters/${c.id}`}>{c.name}</Link>},
                  {key: 'state', header: t('State'), render: (c) => <StatusBadge kind="cluster" value={c.observed.cluster?.state} />},
                  {key: 'heartbeat', header: t('Last heartbeat'), render: (c) => relativeTime(c.observed.cluster?.lastKeepAliveTime, locale)},
                ]}
              />
            </Card>
          )}
        </div>

        <Card title={t('Recent operations')} flush actions={<Link to="/operations">{t('All operations')}</Link>}>
          <DataTable
            caption={t('Recent operations')}
            rows={ops.data?.list ?? []}
            rowKey={(op) => op.id}
            onRowClick={(op) => navigate(`/operations/${op.id}`)}
            empty={<Empty title={t('No operations yet')} />}
            columns={[
              {key: 'id', header: t('ID'), render: (op) => <Link className="mono" to={`/operations/${op.id}`}>{op.id}</Link>},
              {key: 'action', header: t('Action'), render: (op) => <Badge>{op.action}</Badge>},
              {key: 'resource', header: t('Resource'), render: (op) => <IdLink id={op.resourceId} />},
              {key: 'state', header: t('Status'), render: (op) => <StatusBadge kind="operation" value={op.state} />},
              {key: 'when', header: t('Updated'), render: (op) => relativeTime(op.updatedAt, locale)},
            ]}
          />
        </Card>
      </div>
    </>
  );
}
