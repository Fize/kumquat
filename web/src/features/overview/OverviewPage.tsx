import {Link, useNavigate} from 'react-router-dom';
import {isTerminal, useApplications, useClusters, useOperations, useWorkspaces} from '../../api/queries';
import type {Resource} from '../../api/types';
import {useI18n, type MessageKey} from '../../i18n';
import {can} from '../../lib/permissions';
import {relativeTime} from '../../lib/format';
import {moduleLabel} from '../../lib/modules';
import {Button, Card, DataTable, Empty, PageHeader, Stat, StatusBadge, Tag, needsAttention} from '../../design';
import {useSession} from '../../app/session';
import {useScope} from '../../app/scope';
import {ActionLabel, ResourceStatus} from '../resources/shared';

const kindLabel: Record<Resource['kind'], MessageKey> = {application: 'Application', workspace: 'Workspace', cluster: 'Cluster'};
const kindPath: Record<Resource['kind'], string> = {application: '/applications', workspace: '/workspaces', cluster: '/clusters'};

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
  const failedOps = useOperations({state: 'failed', page: 1, size: 1});
  const failed = failedOps.data?.total ?? 0;

  const scopedApps = (apps.data ?? []).filter((a) => a.state === 'unassigned' || inScope(a.moduleId));
  const scopedSpaces = (spaces.data ?? []).filter((w) => w.state === 'unassigned' || inScope(w.moduleId));
  const allClusters = clusters.data ?? [];
  // One list of everything that needs someone to act, across kinds.
  const attention: Resource[] = [...scopedApps, ...scopedSpaces, ...allClusters].filter((r) => needsAttention(r.status));
  const appAttention = scopedApps.filter((a) => needsAttention(a.status)).length;
  const rolling = scopedApps.filter((a) => a.status.phase === 'Progressing' || a.status.phase === 'Paused');
  const readyClusters = allClusters.filter((c) => c.status.phase === 'Ready').length;
  const awaiting = attention.filter((r) => r.status.phase === 'AwaitingAdoption').length;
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
          {canApps && (
            <Stat
              label={t('Applications')}
              value={dash(apps.isPending, scopedApps.length)}
              hint={appAttention ? <Link to="/applications?show=attention">{t('{count} need attention', {count: appAttention})}</Link> : t('All healthy')}
            />
          )}
          {canSpaces && <Stat label={t('Workspaces')} value={dash(spaces.isPending, scopedSpaces.length)} />}
          {canClusters && (
            <Stat
              label={t('Clusters ready')}
              value={clusters.isPending ? '…' : `${readyClusters}/${allClusters.length}`}
              hint={awaiting ? <Link to="/clusters?show=discovered">{t('{count} awaiting adoption', {count: awaiting})}</Link> : undefined}
            />
          )}
          <Stat label={t('Operations in progress')} value={dash(ops.isPending, running)} hint={
              failed > 0 ? (
                <Link to="/operations?state=failed">{t('{count} failed', {count: failed})}</Link>
              ) : (
                <Link to="/operations">{t('All operations')}</Link>
              )
            }
          />
        </div>

        <Card title={t('Needs attention')} flush>
          <DataTable
            caption={t('Needs attention')}
            rows={attention}
            rowKey={(r) => r.id}
            onRowClick={(r) => navigate(`${kindPath[r.kind]}/${r.id}`)}
            empty={<Empty title={t('Nothing needs attention')}>{t('Every application, workspace and cluster you can access is healthy or on its way.')}</Empty>}
            columns={[
              {key: 'kind', header: t('Kind'), render: (r) => <Tag>{t(kindLabel[r.kind])}</Tag>},
              {key: 'name', header: t('Name'), render: (r) => <Link to={`${kindPath[r.kind]}/${r.id}`}>{r.name}</Link>},
              {key: 'status', header: t('Status'), render: (r) => <ResourceStatus resource={r} />},
              {key: 'message', header: t('Why'), render: (r) => <span className="text-secondary">{r.status.message || r.status.reason || '—'}</span>},
            ]}
          />
        </Card>

        <div className="grid-2">
          {canApps && (
            <Card title={t('Rollouts in progress')} flush actions={<Link to="/applications?show=progressing">{t('All applications')}</Link>}>
              <DataTable
                caption={t('Rollouts in progress')}
                rows={rolling}
                rowKey={(a) => a.id}
                onRowClick={(a) => navigate(`/applications/${a.id}`)}
                empty={<Empty title={t('No rollout in progress')} />}
                columns={[
                  {key: 'name', header: t('Application'), render: (a) => <Link to={`/applications/${a.id}`}>{a.name}</Link>},
                  {key: 'status', header: t('Status'), render: (a) => <ResourceStatus resource={a} />},
                  {
                    key: 'ready',
                    header: t('Ready'),
                    render: (a) => (a.observed.application ? `${a.observed.application.globalReadyReplicas}/${a.observed.application.globalReplicas}` : '—'),
                  },
                ]}
              />
            </Card>
          )}
          {canClusters && (
            <Card title={t('Clusters')} flush actions={<Link to="/clusters">{t('All clusters')}</Link>}>
              <DataTable
                caption={t('Clusters')}
                rows={allClusters}
                rowKey={(c) => c.id}
                onRowClick={(c) => navigate(`/clusters/${c.id}`)}
                empty={<Empty title={t('No clusters registered')} />}
                columns={[
                  {key: 'name', header: t('Cluster'), render: (c) => <Link to={`/clusters/${c.id}`}>{c.name}</Link>},
                  {key: 'state', header: t('Status'), render: (c) => <ResourceStatus resource={c} />},
                  {key: 'nodes', header: t('Nodes'), render: (c) => (c.observed.cluster?.nodes ? `${c.observed.cluster.nodes.ready}/${c.observed.cluster.nodes.total}` : '—')},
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
              {key: 'action', header: t('Action'), render: (op) => <Link to={`/operations/${op.id}`}><ActionLabel action={op.action} /></Link>},
              {key: 'resource', header: t('Resource'), render: (op) => op.resourceName ?? op.resourceId},
              {key: 'state', header: t('Status'), render: (op) => <StatusBadge kind="operation" value={op.state} />},
              {key: 'actor', header: t('By'), render: (op) => op.actor ?? '—'},
              {key: 'when', header: t('Updated'), render: (op) => relativeTime(op.updatedAt, locale)},
            ]}
          />
        </Card>
      </div>
    </>
  );
}
