import {useState} from 'react';
import {Link, useNavigate, useParams} from 'react-router-dom';
import {endpoints} from '../../api/endpoints';
import {keys, useApplications, useCluster, useClusterAddons, useClusters, useSave, useSubmit, useWorkspaces} from '../../api/queries';
import type {ClusterAddon, ClusterAddons, ClusterResource} from '../../api/types';
import {useI18n} from '../../i18n';
import {can} from '../../lib/permissions';
import {formatTime, relativeTime} from '../../lib/format';
import {
  Badge,
  Button,
  Card,
  DataTable,
  Dialog,
  Empty,
  ErrorMessage,
  Field,
  Fieldset,
  IconButton,
  Input,
  KeyValueEditor,
  Message,
  PageHeader,
  QueryState,
  StatusBadge,
  Switch,
  Tabs,
  useToast,
} from '../../design';
import {useSession} from '../../app/session';
import {JsonBlock, LifecycleBadge, OperationsTable, SubmitError, useAccepted} from '../resources/shared';

function Labels({labels}: {labels?: Record<string, string>}) {
  const entries = Object.entries(labels ?? {});
  if (entries.length === 0) return <span className="text-secondary">—</span>;
  return (
    <span className="row">
      {entries.map(([k, v]) => (
        <code key={k}>
          {k}={v}
        </code>
      ))}
    </span>
  );
}

export function ClusterListPage() {
  const {t, locale} = useI18n();
  const navigate = useNavigate();
  const query = useClusters();
  const [search, setSearch] = useState('');
  return (
    <>
      <PageHeader title={t('Clusters')} description={t('Member clusters registered with the hub. Labels decide which workspaces land on them.')} />
      <div className="toolbar">
        <Field label={t('Search')}>
          <Input type="search" value={search} placeholder={t('Name, label or ID')} onChange={(e) => setSearch(e.target.value)} />
        </Field>
      </div>
      <Card flush>
        <QueryState query={query}>
          {(items) => {
            const q = search.trim().toLowerCase();
            const rows = items.filter(
              (c) =>
                !q ||
                c.name.toLowerCase().includes(q) ||
                c.id.includes(q) ||
                Object.entries(c.observed.cluster?.labels ?? {}).some(([k, v]) => `${k}=${v}`.toLowerCase().includes(q)),
            );
            return (
              <DataTable
                caption={t('Clusters')}
                rows={rows}
                rowKey={(c) => c.id}
                onRowClick={(c) => navigate(`/clusters/${c.id}`)}
                empty={<Empty title={items.length ? t('No matching clusters') : t('No clusters registered')} />}
                columns={[
                  {
                    key: 'name',
                    header: t('Name'),
                    sortValue: (c) => c.name,
                    render: (c) => (
                      <div className="stack" style={{gap: 0}}>
                        <Link to={`/clusters/${c.id}`} onClick={(e) => e.stopPropagation()}>
                          {c.name}
                        </Link>
                        <span className="text-small text-secondary mono">{c.id}</span>
                      </div>
                    ),
                  },
                  {
                    key: 'state',
                    header: t('State'),
                    sortValue: (c) => c.observed.cluster?.state ?? '',
                    render: (c) => (
                      <span className="row">
                        <StatusBadge kind="cluster" value={c.observed.cluster?.state} />
                        <LifecycleBadge state={c.state} />
                      </span>
                    ),
                  },
                  {key: 'mode', header: t('Connection'), render: (c) => c.observed.cluster?.connectionMode ?? '—'},
                  {key: 'version', header: t('Kubernetes'), render: (c) => c.observed.cluster?.kubernetesVersion ?? '—'},
                  {key: 'labels', header: t('Labels'), render: (c) => <Labels labels={c.observed.cluster?.labels} />},
                  {
                    key: 'heartbeat',
                    header: t('Last heartbeat'),
                    sortValue: (c) => c.observed.cluster?.lastKeepAliveTime ?? '',
                    render: (c) => relativeTime(c.observed.cluster?.lastKeepAliveTime, locale),
                  },
                ]}
              />
            );
          }}
        </QueryState>
      </Card>
    </>
  );
}

export function ClusterDetailPage() {
  const {id} = useParams();
  const query = useCluster(id);
  return <QueryState query={query}>{(cluster) => <ClusterDetail cluster={cluster} />}</QueryState>;
}

function ClusterDetail({cluster}: {cluster: ClusterResource}) {
  const {t, locale} = useI18n();
  const {user} = useSession();
  const navigate = useNavigate();
  const [adopting, setAdopting] = useState(false);
  const apps = useApplications(can(user, 'application', 'read'));
  const workspaces = useWorkspaces(can(user, 'workspace', 'read'));
  const observed = cluster.observed.cluster;
  const placed = (apps.data ?? []).filter((a) => a.observed.application?.clusters?.some((c) => c.clusterName === cluster.name));
  const provisioned = (workspaces.data ?? []).filter((w) => w.observed.workspace?.appliedClusters?.includes(cluster.name));

  return (
    <>
      <PageHeader
        breadcrumb={<Link to="/clusters">{t('Clusters')}</Link>}
        title={
          <span className="row">
            {cluster.name}
            <StatusBadge kind="cluster" value={observed?.state} />
            <LifecycleBadge state={cluster.state} />
          </span>
        }
        description={<code>{cluster.id}</code>}
        actions={
          cluster.state === 'discovered' &&
          can(user, 'cluster', 'write') && (
            <Button variant="primary" icon="adopt" onClick={() => setAdopting(true)}>
              {t('Adopt cluster')}
            </Button>
          )
        }
      />
      <Tabs
        label={t('Cluster sections')}
        items={[
          {
            value: 'overview',
            label: t('Overview'),
            content: (
              <div className="grid-2">
                <Card title={t('Summary')}>
                  <dl className="meta">
                    <dt>{t('State')}</dt>
                    <dd>
                      <StatusBadge kind="cluster" value={observed?.state} />
                    </dd>
                    <dt>{t('Connection')}</dt>
                    <dd>{observed?.connectionMode ?? '—'}</dd>
                    <dt>{t('Kubernetes')}</dt>
                    <dd>{observed?.kubernetesVersion ?? '—'}</dd>
                    <dt>{t('Agent')}</dt>
                    <dd>{observed?.agentVersion ?? '—'}</dd>
                    <dt>{t('Last heartbeat')}</dt>
                    <dd>{formatTime(observed?.lastKeepAliveTime, locale)}</dd>
                    <dt>{t('Configuration sync')}</dt>
                    <dd>
                      <StatusBadge kind="sync" value={cluster.syncState} />
                    </dd>
                  </dl>
                </Card>
                <Card title={t('Labels')}>
                  <div className="stack stack--s">
                    <Labels labels={observed?.labels} />
                    <span className="field__hint">{t('Workspaces select clusters by these labels. Labels are managed on the cluster itself.')}</span>
                  </div>
                </Card>
              </div>
            ),
          },
          {value: 'addons', label: t('Add-ons'), content: <AddonsPanel cluster={cluster} />},
          {
            value: 'workloads',
            label: t('Workloads'),
            content: (
              <div className="stack">
                <Card title={t('Applications on this cluster')} flush>
                  <DataTable
                    caption={t('Applications on this cluster')}
                    rows={placed}
                    rowKey={(a) => a.id}
                    onRowClick={(a) => navigate(`/applications/${a.id}`)}
                    empty={<Empty title={t('No applications placed here')} />}
                    columns={[
                      {key: 'name', header: t('Name'), render: (a) => <Link to={`/applications/${a.id}`}>{a.name}</Link>},
                      {
                        key: 'phase',
                        header: t('Phase'),
                        render: (a) => (
                          <StatusBadge kind="health" value={a.observed.application?.clusters?.find((c) => c.clusterName === cluster.name)?.phase} />
                        ),
                      },
                      {
                        key: 'ready',
                        header: t('Ready'),
                        render: (a) => {
                          const c = a.observed.application?.clusters?.find((x) => x.clusterName === cluster.name);
                          return c ? `${c.readyReplicas}/${c.replicas}` : '—';
                        },
                      },
                    ]}
                  />
                </Card>
                <Card title={t('Workspaces on this cluster')} flush>
                  <DataTable
                    caption={t('Workspaces on this cluster')}
                    rows={provisioned}
                    rowKey={(w) => w.id}
                    onRowClick={(w) => navigate(`/workspaces/${w.id}`)}
                    empty={<Empty title={t('No workspaces provisioned here')} />}
                    columns={[
                      {key: 'name', header: t('Name'), render: (w) => <Link to={`/workspaces/${w.id}`}>{w.name}</Link>},
                      {key: 'namespace', header: t('Namespace'), render: (w) => <code>{w.desired.workspace.namespace}</code>},
                    ]}
                  />
                </Card>
              </div>
            ),
          },
          {value: 'observed', label: t('Observed state'), content: <JsonBlock value={cluster.observed} label={t('Observed state')} />},
          {value: 'operations', label: t('Operations'), content: <OperationsTable resourceId={cluster.id} />},
        ]}
      />
      <AdoptCluster cluster={cluster} open={adopting} onOpenChange={setAdopting} />
    </>
  );
}

function AdoptCluster({cluster, open, onOpenChange}: {cluster: ClusterResource; open: boolean; onOpenChange: (open: boolean) => void}) {
  const {t} = useI18n();
  const submit = useSubmit<string>((id, key) => endpoints.adoptCluster(id, key), {
    invalidate: [keys.clusters],
    onAccepted: useAccepted(() => onOpenChange(false)),
  });
  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      title={t('Adopt {name}', {name: cluster.name})}
      description={t('Adopting a discovered cluster lets workspaces and applications be placed on it.')}
      actions={
        <>
          <Button onClick={() => onOpenChange(false)}>{t('Cancel')}</Button>
          <Button variant="primary" icon="adopt" disabled={submit.isPending} onClick={() => submit.submit(cluster.id)}>
            {t('Adopt')}
          </Button>
        </>
      }
    >
      <SubmitError submit={submit} />
    </Dialog>
  );
}

const knownAddons = ['kruise-rollout', 'mcs-lighthouse', 'victoriametrics'];

// AddonsPanel edits the complete add-on list. The API replaces the list on
// save, so add-ons removed here are uninstalled.
function AddonsPanel({cluster}: {cluster: ClusterResource}) {
  const query = useClusterAddons(cluster.id);
  return <QueryState query={query}>{(data) => <AddonsEditor key={JSON.stringify(data.addons)} cluster={cluster} data={data} />}</QueryState>;
}

function AddonsEditor({cluster, data}: {cluster: ClusterResource; data: ClusterAddons}) {
  const {t} = useI18n();
  const {user} = useSession();
  const notify = useToast();
  const writable = can(user, 'cluster', 'write');
  const [addons, setAddons] = useState<ClusterAddon[]>(data.addons ?? []);
  const [newName, setNewName] = useState('');
  const save = useSave((list: ClusterAddon[]) => endpoints.updateClusterAddons(cluster.id, list), [keys.clusters], () =>
    notify({tone: 'success', title: t('Add-on configuration saved'), body: t('Installation runs asynchronously; watch the state column.')}),
  );
  const dirty = JSON.stringify(addons) !== JSON.stringify(data.addons ?? []);
  const removed = (data.addons ?? []).filter((a) => !addons.some((x) => x.name === a.name));
  const status = (name: string) => data.statuses?.find((s) => s.name === name);
  const set = (i: number, patch: Partial<ClusterAddon>) => setAddons(addons.map((a, j) => (j === i ? {...a, ...patch} : a)));
  const add = (name: string) => {
    const trimmed = name.trim();
    if (!trimmed || addons.some((a) => a.name === trimmed)) return;
    setAddons([...addons, {name: trimmed, enabled: true}]);
    setNewName('');
  };

  return (
    <div className="stack">
      {addons.length === 0 && <Empty title={t('No add-ons configured')} />}
      {addons.map((addon, i) => {
        const s = status(addon.name);
        return (
          <Card
            key={addon.name}
            title={addon.name}
            actions={
              <>
                <StatusBadge kind="addon" value={s?.state} />
                <Switch label={t('Enable {name}', {name: addon.name})} checked={addon.enabled} disabled={!writable} onChange={(enabled) => set(i, {enabled})} />
                {writable && <IconButton label={t('Remove {name}', {name: addon.name})} icon="trash" onClick={() => setAddons(addons.filter((_, j) => j !== i))} />}
              </>
            }
          >
            <div className="stack stack--s">
              {s?.message && <Message tone={s.state === 'Failed' ? 'danger' : 'info'}>{s.message}</Message>}
              <Fieldset legend={t('Configuration')}>
                <KeyValueEditor value={addon.config} disabled={!writable} onChange={(config) => set(i, {config})} addLabel={t('Add setting')} />
              </Fieldset>
            </div>
          </Card>
        );
      })}
      {writable && (
        <Card title={t('Add an add-on')}>
          <div className="row">
            {knownAddons
              .filter((n) => !addons.some((a) => a.name === n))
              .map((n) => (
                <Button key={n} icon="plus" onClick={() => add(n)}>
                  {n}
                </Button>
              ))}
            <Input aria-label={t('Add-on name')} placeholder={t('Other add-on name')} value={newName} onChange={(e) => setNewName(e.target.value)} style={{inlineSize: 220}} />
            <Button disabled={!newName.trim()} onClick={() => add(newName)}>
              {t('Add')}
            </Button>
          </div>
        </Card>
      )}
      {removed.length > 0 && (
        <Message tone="warning" title={t('Saving will uninstall: {names}', {names: removed.map((r) => r.name).join(', ')})}>
          {t('The add-on list is replaced as a whole on save.')}
        </Message>
      )}
      <ErrorMessage error={save.error} />
      {writable && (
        <div className="row row--end">
          <Button disabled={!dirty || save.isPending} onClick={() => setAddons(data.addons ?? [])}>
            {t('Reset')}
          </Button>
          <Button variant="primary" disabled={!dirty || save.isPending} onClick={() => save.mutate(addons)}>
            {save.isPending ? t('Saving…') : t('Save add-ons')}
          </Button>
        </div>
      )}
      {(data.statuses ?? []).filter((s) => !addons.some((a) => a.name === s.name)).length > 0 && (
        <Card title={t('Other reported add-ons')}>
          <div className="row">
            {(data.statuses ?? [])
              .filter((s) => !addons.some((a) => a.name === s.name))
              .map((s) => (
                <Badge key={s.name}>
                  {s.name}: {s.state}
                </Badge>
              ))}
          </div>
        </Card>
      )}
    </div>
  );
}
