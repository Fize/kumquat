import {useState} from 'react';
import {Link, useNavigate, useParams, useSearchParams} from 'react-router-dom';
import {endpoints} from '../../api/endpoints';
import {keys, useApplications, useCluster, useClusterAddons, useClusters, useSave, useSubmit, useWorkspaces} from '../../api/queries';
import type {ClusterAddon, ClusterAddons, ClusterResource, ClusterSource, Taint} from '../../api/types';
import {useI18n, type MessageKey} from '../../i18n';
import {can} from '../../lib/permissions';
import {formatTime, relativeTime} from '../../lib/format';
import {
  Badge,
  Button,
  Card,
  CopyId,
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
  Select,
  StatusBadge,
  Switch,
  Tag,
  needsAttention,
  TaintsEditor,
  Tabs,
  Textarea,
  Tooltip,
  useToast,
} from '../../design';
import {useSession} from '../../app/session';
import {useTab} from '../../app/urlState';
import {Conditions, DeleteResource, OperationsTable, ResourceStatus, SubmitError, useAccepted} from '../resources/shared';
import {PodsPanel} from '../resources/pods';
import {NEARLY_FULL, labelCatalog, taintCatalog, usageRatio} from '../../lib/desired';

// A cluster joins in one of two ways. Registered clusters (source api) are
// dialled by Kumquat with the kubeconfig given here and are managed from this
// console from creation. Agent clusters dial Kumquat themselves and wait as
// discovered until an administrator adopts them: until then Engine takes no
// heartbeat from them and schedules nothing onto them.
// Shown as one "joined via" fact: the source already fixes the connection
// direction (api dials the cluster, agent dials Kumquat), so the console does
// not show Engine's Hub/Edge connection mode as a separate column.
const sourceLabel: Record<ClusterSource, MessageKey> = {api: 'Via kubeconfig', agent: 'Via agent', engine: 'Built into Engine'};
const sourceHint: Record<ClusterSource, MessageKey> = {
  api: 'Registered here with a kubeconfig; Kumquat connects to the cluster.',
  agent: 'Registered by its agent, which connects to Kumquat.',
  engine: 'Declared in Engine directly, such as the cluster hosting Kumquat.',
};

// Where a cluster came from is a fact, not a state: it takes no status tone.
function SourceBadge({source}: {source: ClusterSource}) {
  const {t} = useI18n();
  return <Tag title={t(sourceHint[source])}>{t(sourceLabel[source])}</Tag>;
}

function ApiServer({value}: {value?: string}) {
  const {t} = useI18n();
  if (!value) return <>—</>;
  if (value === 'in-cluster://') return <>{t('Cluster hosting Kumquat')}</>;
  return <code>{value}</code>;
}

// Kumquat sets these labels itself; they are shown but never edited.
const reservedLabels = ['kumquat.io/registration-source', 'app.kubernetes.io/managed-by'];

function editableLabels(labels?: Record<string, string>) {
  return Object.fromEntries(Object.entries(labels ?? {}).filter(([k]) => !reservedLabels.includes(k)));
}

// The configuration of a registered cluster is its desired state; any other
// cluster is configured on top of what Engine observes.
function clusterLabels(cluster: ClusterResource) {
  return cluster.source === 'api' ? cluster.desired.cluster?.labels : cluster.observed.cluster?.labels;
}

function clusterTaints(cluster: ClusterResource) {
  return cluster.source === 'api' ? cluster.desired.cluster?.taints : cluster.observed.cluster?.taints;
}

function Taints({taints}: {taints?: Taint[]}) {
  if (!taints?.length) return <span className="text-secondary">—</span>;
  return (
    <span className="row row--wrap">
      {taints.map((x) => (
        <Tag key={`${x.key}:${x.effect}`}>
          <span className="mono">
            {x.key}
            {x.value ? `=${x.value}` : ''}:{x.effect}
          </span>
        </Tag>
      ))}
    </span>
  );
}

function isDeleting(cluster: ClusterResource) {
  return cluster.state === 'deleting' || cluster.syncState === 'deleting' || !!cluster.observed.cluster?.deleting;
}

// The labels workspaces select on; the ones Kumquat sets itself are left out.
function Labels({labels}: {labels?: Record<string, string>}) {
  const entries = Object.entries(editableLabels(labels));
  if (entries.length === 0) return <span className="text-secondary">—</span>;
  return (
    <span className="row row--wrap">
      {entries.map(([k, v]) => (
        <Tag key={k}>
          <span className="mono">
            {k}={v}
          </span>
        </Tag>
      ))}
    </span>
  );
}

export function ClusterListPage() {
  const {t, locale} = useI18n();
  const {user} = useSession();
  const navigate = useNavigate();
  const query = useClusters();
  const [search, setSearch] = useState('');
  const [params, setParams] = useSearchParams();
  const filter = params.get('show') ?? '';
  // ?register=1, from the workbench, opens the registration right away.
  const [registering, setRegistering] = useState(params.get('register') === '1');
  return (
    <>
      <PageHeader
        title={t('Clusters')}
        description={t('Register a cluster with its kubeconfig, or install the agent on it to have it register itself. Labels decide which workspaces land on a cluster.')}
        actions={
          can(user, 'cluster', 'write') && (
            <Button variant="primary" icon="plus" onClick={() => setRegistering(true)}>
              {t('Register cluster')}
            </Button>
          )
        }
      />
      <div className="toolbar">
        <Field label={t('Search')}>
          <Input type="search" value={search} placeholder={t('Name, label or ID')} onChange={(e) => setSearch(e.target.value)} />
        </Field>
        <Field label={t('Show')}>
          <Select
            value={filter}
            onChange={(show) => setParams(show ? {show} : {}, {replace: true})}
            options={[
              {value: '', label: t('All')},
              {value: 'attention', label: t('Needs attention')},
              {value: 'discovered', label: t('Awaiting adoption')},
            ]}
          />
        </Field>
      </div>
      <Card flush>
        <QueryState query={query}>
          {(items) => {
            const q = search.trim().toLowerCase();
            const rows = items.filter(
              (c) =>
                (filter !== 'attention' || needsAttention(c.status)) &&
                (filter !== 'discovered' || c.state === 'discovered') &&
                (!q ||
                  c.name.toLowerCase().includes(q) ||
                  c.id.includes(q) ||
                  Object.entries(c.observed.cluster?.labels ?? {}).some(([k, v]) => `${k}=${v}`.toLowerCase().includes(q))),
            );
            return (
              <DataTable
                caption={t('Clusters')}
                rows={rows}
                rowKey={(c) => c.id}
                onRowClick={(c) => navigate(`/clusters/${c.id}`)}
                empty={
                  <Empty title={items.length ? t('No matching clusters') : t('No clusters registered')}>
                    {items.length === 0 && can(user, 'cluster', 'write') && (
                      <Button variant="primary" icon="plus" onClick={() => setRegistering(true)}>
                        {t('Register cluster')}
                      </Button>
                    )}
                  </Empty>
                }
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
                  {key: 'state', header: t('Status'), sortValue: (c) => c.status.phase, render: (c) => <ResourceStatus resource={c} />},
                  {key: 'source', header: t('Joined via'), sortValue: (c) => c.source, render: (c) => <SourceBadge source={c.source} />},
                  {key: 'version', header: t('Kubernetes'), render: (c) => c.observed.cluster?.kubernetesVersion ?? '—'},
                  {
                    key: 'nodes',
                    header: t('Nodes'),
                    render: (c) => (c.observed.cluster?.nodes ? `${c.observed.cluster.nodes.ready}/${c.observed.cluster.nodes.total}` : '—'),
                  },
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
      {registering && <ClusterForm onClose={() => setRegistering(false)} />}
    </>
  );
}

export function ClusterDetailPage() {
  const {id} = useParams();
  const query = useCluster(id);
  return <QueryState query={query}>{(cluster) => <ClusterDetail cluster={cluster} />}</QueryState>;
}

const clusterTabs = ['overview', 'workloads', 'pods', 'addons', 'conditions', 'operations'] as const;

function ClusterDetail({cluster}: {cluster: ClusterResource}) {
  const [tab, setTab] = useTab(clusterTabs);
  const {t, locale} = useI18n();
  const {user} = useSession();
  const navigate = useNavigate();
  const [adopting, setAdopting] = useState(false);
  const [editing, setEditing] = useState(false);
  const [removing, setRemoving] = useState(false);
  const writable = can(user, 'cluster', 'write');
  const apps = useApplications(can(user, 'application', 'read'));
  const workspaces = useWorkspaces(can(user, 'workspace', 'read'));
  const observed = cluster.observed.cluster;
  const placed = (apps.data ?? []).filter((a) => a.observed.application?.clusters?.some((c) => c.clusterName === cluster.name));
  const provisioned = (workspaces.data ?? []).filter((w) => w.observed.workspace?.appliedClusters?.includes(cluster.name));
  const deleting = isDeleting(cluster);
  const edge = observed?.connectionMode === 'Edge';
  // Deletion rules, enforced again by the API: Engine's own cluster stays;
  // an Edge cluster goes once its agent is stopped (no longer Ready); a Hub
  // cluster goes once no application is placed on it.
  const deletable = cluster.source === 'api' || edge;
  const deleteBlocked = edge
    ? observed?.state === 'Ready'
      ? t('Stop the agent on the cluster first. It can be deleted once it is no longer Ready.')
      : undefined
    : placed.length > 0
      ? t('Move or delete the applications placed here first: {names}', {names: placed.map((a) => a.name).join(', ')})
      : undefined;
  const deleteButton = (
    <Button icon="trash" variant="danger" disabled={deleting || !!deleteBlocked} onClick={() => setRemoving(true)}>
      {t('Delete')}
    </Button>
  );

  return (
    <>
      <PageHeader
        breadcrumb={<Link to="/clusters">{t('Clusters')}</Link>}
        title={
          <span className="row">
            {cluster.name}
            <ResourceStatus resource={cluster} />
          </span>
        }
        description={<CopyId value={cluster.id} />}
        actions={
          writable && (
            <>
              {cluster.state === 'discovered' && (
                <Button variant="primary" icon="adopt" onClick={() => setAdopting(true)}>
                  {t('Adopt cluster')}
                </Button>
              )}
              <Button icon="edit" disabled={deleting} onClick={() => setEditing(true)}>
                {t('Edit')}
              </Button>
              {deletable &&
                (deleteBlocked && !deleting ? (
                  <Tooltip content={deleteBlocked}>
                    <span tabIndex={0}>{deleteButton}</span>
                  </Tooltip>
                ) : (
                  deleteButton
                ))}
            </>
          )
        }
      />
      {cluster.state === 'discovered' && (
        <Message
          tone="info"
          title={t('This cluster waits for adoption')}
          actions={
            writable && (
              <Button variant="primary" icon="adopt" onClick={() => setAdopting(true)}>
                {t('Adopt cluster')}
              </Button>
            )
          }
        >
          {t('Its agent registered it, but Kumquat ignores it until an administrator adopts it: no heartbeat is taken and no workspace or application is placed on it. Check the labels and taints below before adopting.')}
        </Message>
      )}
      {deleting && (
        <Message tone="warning" title={t('This cluster is being deleted')}>
          {observed?.deletionBlocked ?? t('Engine is releasing the cluster; it disappears from the list once released.')}
        </Message>
      )}
      <Tabs
        label={t('Cluster sections')}
        value={tab}
        onChange={(v) => setTab(v)}
        items={[
          {
            value: 'overview',
            label: t('Overview'),
            content: (
              <div className="stack">
              <div className="grid-2">
                <Card title={t('Summary')}>
                  <dl className="meta">
                    <dt>{t('Status')}</dt>
                    <dd>
                      <ResourceStatus resource={cluster} />
                    </dd>
                    <dt>{t('Engine state')}</dt>
                    <dd>
                      <StatusBadge kind="cluster" value={observed?.state} />
                    </dd>
                    <dt>{t('Joined via')}</dt>
                    <dd className="stack" style={{gap: 2, alignItems: 'flex-start'}}>
                      <SourceBadge source={cluster.source} />
                      <span className="text-small text-secondary">{t(sourceHint[cluster.source])}</span>
                    </dd>
                    <dt>{t('API server')}</dt>
                    <dd>
                      <ApiServer value={observed?.apiServer ?? cluster.desired.cluster?.apiServer} />
                    </dd>
                    <dt>{t('Kubernetes')}</dt>
                    <dd>{observed?.kubernetesVersion ?? '—'}</dd>
                    <dt>{t('Agent')}</dt>
                    <dd>{observed?.agentVersion ?? '—'}</dd>
                    <dt>{t('Last heartbeat')}</dt>
                    <dd title={formatTime(observed?.lastKeepAliveTime, locale)}>{relativeTime(observed?.lastKeepAliveTime, locale)}</dd>
                    <dt>{t('Configuration sync')}</dt>
                    <dd>
                      <StatusBadge kind="sync" value={cluster.syncState} />
                    </dd>
                  </dl>
                </Card>
                <div className="stack">
                  <Card title={t('Labels')}>
                    <div className="stack stack--s">
                      <Labels labels={clusterLabels(cluster)} />
                      <span className="field__hint">{t('Workspaces select clusters by these labels. Edit the cluster to change them.')}</span>
                    </div>
                  </Card>
                  <Card title={t('Taints')}>
                    <div className="stack stack--s">
                      <Taints taints={clusterTaints(cluster)} />
                      <span className="field__hint">{t('Applications land on a tainted cluster only when they tolerate the taint.')}</span>
                    </div>
                  </Card>
                </div>
              </div>
              <Capacity cluster={cluster} />
              </div>
            ),
          },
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
                        header: t('Status'),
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
          {value: 'pods', label: t('Pods'), content: <PodsPanel scope="cluster" id={cluster.id} />},
          {value: 'addons', label: t('Add-ons'), content: <AddonsPanel cluster={cluster} />},
          {
            value: 'conditions',
            label: t('Conditions'),
            content: (
              <div className="stack">
                <Card flush>
                  <Conditions conditions={observed?.conditions} />
                </Card>
              </div>
            ),
          },
          {value: 'operations', label: t('Operation log'), content: <OperationsTable resourceId={cluster.id} />},
        ]}
      />
      <AdoptCluster cluster={cluster} open={adopting} onOpenChange={setAdopting} />
      {editing && <ClusterForm existing={cluster} onClose={() => setEditing(false)} />}
      <DeleteResource
        resource={cluster}
        open={removing}
        onOpenChange={setRemoving}
        remove={endpoints.deleteCluster}
        listPath="/clusters"
        description={
          edge
            ? t('The cluster is removed from Kumquat and its bootstrap token is revoked, so the agent cannot register it again.')
            : t('Engine first removes the workspace namespaces from the cluster, then the cluster and its stored credentials.')
        }
      />
    </>
  );
}

const clusterName = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;

// ClusterForm registers a cluster with its kubeconfig, or edits any cluster:
// labels and taints are replaced, and for a registered cluster a new
// kubeconfig rotates the credentials. Credentials are write-only; the API
// never returns them.
function ClusterForm({existing, onClose}: {existing?: ClusterResource; onClose: () => void}) {
  const {t} = useI18n();
  const navigate = useNavigate();
  const [name, setName] = useState(existing?.name ?? '');
  const [kubeconfig, setKubeconfig] = useState('');
  const [labels, setLabels] = useState<Record<string, string>>(() => (existing ? editableLabels(clusterLabels(existing)) : {}));
  const [taints, setTaints] = useState<Taint[]>(() => (existing ? (clusterTaints(existing) ?? []) : []));
  const withKubeconfig = !existing || existing.source === 'api';
  // Labels and taints of the other clusters are offered for picking.
  const others = (useClusters().data ?? []).filter((c) => c.id !== existing?.id);
  const labelChoices = labelCatalog(others.map((c) => editableLabels(clusterLabels(c))));
  const taintChoices = taintCatalog(others.flatMap((c) => clusterTaints(c) ?? []));
  const submit = useSubmit<void>(
    (_, key) =>
      existing
        ? endpoints.updateCluster(existing.id, {labels, taints, ...(withKubeconfig && kubeconfig.trim() ? {kubeconfig} : {})}, key)
        : endpoints.registerCluster({name, kubeconfig, labels, taints}, key),
    {
      invalidate: [keys.clusters],
      onAccepted: useAccepted((op) => {
        onClose();
        if (!existing) navigate(`/clusters/${op.resourceId}`);
      }),
    },
  );
  const nameInvalid = !existing && name !== '' && (!clusterName.test(name) || name.length > 63);
  const invalid = !existing && (!name || nameInvalid || !kubeconfig.trim());
  return (
    <Dialog
      open
      onOpenChange={(open) => !open && !submit.isPending && onClose()}
      title={existing ? t('Edit {name}', {name: existing.name}) : t('Register cluster')}
      description={
        existing
          ? undefined
          : t('Kumquat connects to the cluster with this kubeconfig. Clusters running the Kumquat agent register themselves and appear in the list for adoption instead.')
      }
      actions={
        <>
          <Button onClick={onClose} disabled={submit.isPending}>
            {t('Cancel')}
          </Button>
          <Button variant="primary" disabled={invalid || submit.isPending} onClick={() => submit.submit(undefined)}>
            {submit.isPending ? t('Checking connection…') : existing ? t('Save') : t('Register')}
          </Button>
        </>
      }
    >
      <Field
        label={t('Name')}
        required
        hint={existing ? t('The name cannot be changed.') : t('Lowercase letters, digits and hyphens; at most 63 characters.')}
        error={nameInvalid ? t('Lowercase letters, digits and hyphens; at most 63 characters.') : undefined}
      >
        <Input value={name} disabled={!!existing} maxLength={63} onChange={(e) => setName(e.target.value.trim())} autoComplete="off" />
      </Field>
      {withKubeconfig && (
        <Field
          label={existing ? t('New kubeconfig') : t('Kubeconfig')}
          required={!existing}
          hint={
            existing
              ? t('Leave empty to keep the current credentials. A new kubeconfig is checked against the cluster before it replaces them.')
              : t('The current context must embed the CA certificate and a token or client certificate. It is checked against the cluster, stored only in Engine and never shown again.')
          }
        >
          <Textarea code rows={8} value={kubeconfig} spellCheck={false} autoComplete="off" onChange={(e) => setKubeconfig(e.target.value)} />
        </Field>
      )}
      <Fieldset legend={t('Labels')} hint={t('Workspaces select clusters by these labels.')}>
        <KeyValueEditor value={labels} onChange={setLabels} addLabel={t('Add label')} catalog={labelChoices} />
      </Fieldset>
      <Fieldset legend={t('Taints')} hint={t('Applications land on a tainted cluster only when they tolerate the taint.')}>
        <TaintsEditor value={taints} onChange={setTaints} catalog={taintChoices} />
      </Fieldset>
      <SubmitError submit={submit} />
    </Dialog>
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
      description={t('Until it is adopted, Kumquat takes no heartbeat from this cluster and schedules nothing onto it.')}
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

// Capacity shows the nodes and how much of what they can run is requested.
function Capacity({cluster}: {cluster: ClusterResource}) {
  const {t} = useI18n();
  const observed = cluster.observed.cluster;
  const resources = observed?.resources ?? [];
  if (!observed?.nodes && !resources.length) {
    return (
      <Card title={t('Capacity')}>
        <Empty title={t('No capacity reported')}>{t('Capacity appears once the cluster is adopted and reports its nodes.')}</Empty>
      </Card>
    );
  }
  return (
    <div className="grid-2">
      <Card title={t('Nodes')}>
        {observed?.nodes ? (
          <div className="stack stack--s">
            <span className="stat__value">
              {observed.nodes.ready}/{observed.nodes.total}
            </span>
            <span className="text-secondary">{t('Ready nodes')}</span>
          </div>
        ) : (
          '—'
        )}
      </Card>
      <Card title={t('Requested resources')}>
        <div className="stack stack--s">
          {resources.map((r) => {
            const ratio = usageRatio(r.allocated, r.allocatable);
            return (
              <div key={r.name} className="stack" style={{gap: 'var(--spacing-xxs)'}}>
                <div className="meter">
                  <span className="mono text-small">{r.name}</span>
                  <div className="bar" role="meter" aria-label={r.name} aria-valuemin={0} aria-valuemax={100} aria-valuenow={ratio === null ? undefined : Math.round(ratio * 100)}>
                    <div className={`bar__fill ${ratio !== null && ratio >= NEARLY_FULL ? 'bar__fill--warning' : ''}`} style={{inlineSize: `${(ratio ?? 0) * 100}%`}} />
                  </div>
                  <span className="mono text-small">
                    {r.allocated} / {r.allocatable}
                  </span>
                </div>
                {r.allocating && r.allocating !== '0' && (
                  <span className="text-small text-secondary">{t('{amount} more requested by pods waiting to be scheduled', {amount: r.allocating})}</span>
                )}
              </div>
            );
          })}
        </div>
      </Card>
    </div>
  );
}
