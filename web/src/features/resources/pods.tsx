import {useEffect, useState} from 'react';
import {useQuery} from '@tanstack/react-query';
import {endpoints, type PodFilter, type PodLogQuery, type PodRef} from '../../api/endpoints';
import {keys, useClusters, usePods} from '../../api/queries';
import type {Pod, PodPage, PodSource, PublicID} from '../../api/types';
import {useI18n, type MessageKey} from '../../i18n';
import {formatTime, relativeTime} from '../../lib/format';
import {useUrlState} from '../../app/urlState';
import {
  Badge,
  Button,
  Card,
  DataTable,
  Drawer,
  Empty,
  ErrorMessage,
  Field,
  Input,
  Message,
  Pagination,
  QueryState,
  Select,
  Skeleton,
  Switch,
  Tabs,
  type Tone,
} from '../../design';

const SIZE = 20;

export type PodScope = 'application' | 'workspace' | 'cluster';
// fleet lists pods across every cluster; each pod's log and events are read
// through the cluster it runs on.
export type PanelScope = PodScope | 'fleet';

const phases: {value: string; label: MessageKey}[] = [
  {value: '', label: 'All'},
  {value: 'Running', label: 'Running'},
  {value: 'Pending', label: 'Pending'},
  {value: 'Succeeded', label: 'Succeeded'},
  {value: 'Failed', label: 'Failed'},
  {value: 'Unknown', label: 'Unknown'},
];

// podTone colours a pod by what needs attention: a reason (CrashLoopBackOff,
// OOMKilled, Evicted, ...) or a running pod that is not ready.
export function podTone(pod: Pod): Tone {
  if (pod.deleting) return 'neutral';
  if (pod.phase === 'Failed') return 'danger';
  if (pod.reason && pod.phase !== 'Succeeded') return 'danger';
  if (pod.phase === 'Running') return pod.ready ? 'success' : 'warning';
  if (pod.phase === 'Pending') return 'warning';
  return 'neutral';
}

// troubled is a pod someone should look at.
export const troubled = (pod: Pod) => !pod.deleting && podTone(pod) !== 'success' && pod.phase !== 'Succeeded';

export function PodStatus({pod}: {pod: Pod}) {
  const {t} = useI18n();
  if (pod.deleting) return <Badge>{t('Terminating')}</Badge>;
  return <Badge tone={podTone(pod)}>{pod.reason || pod.phase}</Badge>;
}

// podKey identifies a pod across clusters; it is the ?pod= value.
export const podKey = (p: Pick<Pod, 'cluster' | 'namespace' | 'name'>) => `${p.cluster}/${p.namespace}/${p.name}`;

const fetchers = {
  application: {list: endpoints.listApplicationPods, log: endpoints.getApplicationPodLog, events: endpoints.listApplicationPodEvents, prefix: keys.applications},
  workspace: {list: endpoints.listWorkspacePods, log: endpoints.getWorkspacePodLog, events: endpoints.listWorkspacePodEvents, prefix: keys.workspaces},
  cluster: {list: endpoints.listClusterPods, log: endpoints.getClusterPodLog, events: endpoints.listClusterPodEvents, prefix: keys.clusters},
};
const lists: Record<PanelScope, {list: (id: PublicID, filter: PodFilter) => Promise<PodPage>; prefix: readonly string[]}> = {
  ...fetchers,
  fleet: {list: (_id, filter) => endpoints.listFleetPods(filter), prefix: ['pods']},
};

// SourcesNotice says which clusters the page lacks or shows stale.
function SourcesNotice({sources}: {sources: PodSource[]}) {
  const {t} = useI18n();
  const missing = sources.filter((s) => !s.synced);
  const stale = sources.filter((s) => s.synced && s.stale);
  return (
    <>
      {missing.length > 0 && (
        <Message tone="warning" title={t('Pods of some clusters are missing')}>
          {missing.map((s) => (
            <div key={s.cluster}>
              <strong>{s.cluster}</strong>: {s.message || t('Pods are still loading.')}
            </div>
          ))}
        </Message>
      )}
      {stale.length > 0 && (
        <Message tone="info" title={t('Some clusters are not ready')}>
          {t('Pods of {clusters} are the last ones seen before the cluster stopped reporting.', {clusters: stale.map((s) => s.cluster).join(', ')})}
        </Message>
      )}
    </>
  );
}

function Containers({pod}: {pod: Pod}) {
  const {t} = useI18n();
  return (
    <DataTable
      caption={t('Containers')}
      rows={pod.containers}
      rowKey={(c) => c.name}
      columns={[
        {key: 'name', header: t('Name'), render: (c) => c.name},
        {key: 'image', header: t('Image'), render: (c) => <code>{c.image || '—'}</code>},
        {
          key: 'state',
          header: t('Status'),
          render: (c) =>
            c.state ? (
              <Badge tone={c.state === 'Running' ? (c.ready ? 'success' : 'warning') : c.state === 'Waiting' ? 'warning' : c.reason === 'Completed' ? 'neutral' : 'danger'}>
                {c.reason || c.state}
              </Badge>
            ) : (
              '—'
            ),
        },
        {key: 'ready', header: t('Ready'), render: (c) => (c.ready ? t('Yes') : t('No'))},
        {key: 'restarts', header: t('Restarts'), render: (c) => c.restarts},
      ]}
    />
  );
}

const tails = [200, 500, 2000, 5000];

// PodLogs reads the tail of a container log on demand. A container that
// restarted offers the log of the instance that crashed.
function PodLogs({scope, id, pod}: {scope: PodScope; id: PublicID; pod: Pod}) {
  const {t} = useI18n();
  const crashed = pod.containers.find((c) => c.restarts > 0 && c.state !== 'Running');
  const [container, setContainer] = useState((crashed ?? pod.containers[0])?.name ?? '');
  const current = pod.containers.find((c) => c.name === container);
  const [previous, setPrevious] = useState(!!crashed);
  const [tailLines, setTailLines] = useState(500);
  const ref: PodRef = {cluster: pod.cluster, namespace: scope === 'cluster' ? pod.namespace : undefined, name: pod.name};
  const q: PodLogQuery = {container, previous, tailLines};
  const query = useQuery({
    queryKey: [...fetchers[scope].prefix, id, 'pods', podKey(pod), 'log', q],
    queryFn: () => fetchers[scope].log(id, ref, q),
    retry: false,
    staleTime: Infinity,
  });
  return (
    <div className="stack">
      <div className="toolbar">
        {pod.containers.length > 1 && (
          <Field label={t('Container')}>
            <Select value={container} onChange={setContainer} options={pod.containers.map((c) => ({value: c.name, label: c.name}))} />
          </Field>
        )}
        <Field label={t('Lines')}>
          <Select value={String(tailLines)} onChange={(v) => setTailLines(Number(v))} options={tails.map((n) => ({value: String(n), label: String(n)}))} />
        </Field>
        <span className="row">
          <Switch checked={previous} onChange={setPrevious} disabled={!current?.restarts && !previous} label={t('Previous instance')} />
          <span aria-hidden="true">{t('Previous instance')}</span>
        </span>
        <div className="grow" />
        <Button icon="refresh" disabled={query.isFetching} onClick={() => void query.refetch()}>
          {t('Refresh')}
        </Button>
      </div>
      {previous && <span className="text-secondary text-small">{t('The log of the instance that ran before the last restart, usually the one that crashed.')}</span>}
      {query.isPending ? (
        <Skeleton lines={6} />
      ) : query.isError ? (
        <ErrorMessage error={query.error} onRetry={() => void query.refetch()} />
      ) : query.data.content ? (
        <>
          {query.data.truncated && <Message tone="info" title={t('Only the end of the log is shown')}>{t('The log is larger than 2 MiB. Ask for fewer lines to read the end.')}</Message>}
          <LogView content={query.data.content} />
        </>
      ) : (
        <Empty title={t('The log is empty')} />
      )}
    </div>
  );
}

// LogView scrolls to the newest line, where a crash usually explains itself.
function LogView({content}: {content: string}) {
  const {t} = useI18n();
  return (
    <pre
      className="log-view"
      tabIndex={0}
      aria-label={t('Log')}
      ref={(el) => {
        if (el) el.scrollTop = el.scrollHeight;
      }}
    >
      {content}
    </pre>
  );
}

function PodEvents({scope, id, pod}: {scope: PodScope; id: PublicID; pod: Pod}) {
  const {t, locale} = useI18n();
  const ref: PodRef = {cluster: pod.cluster, namespace: scope === 'cluster' ? pod.namespace : undefined, name: pod.name};
  const query = useQuery({
    queryKey: [...fetchers[scope].prefix, id, 'pods', podKey(pod), 'events'],
    queryFn: () => fetchers[scope].events(id, ref),
    retry: false,
    refetchInterval: 10_000,
  });
  return (
    <QueryState query={query}>
      {(events) => (
        <DataTable
          caption={t('Events')}
          rows={events}
          rowKey={(e) => `${e.reason}/${e.lastSeenAt ?? ''}/${e.message ?? ''}`}
          empty={<Empty title={t('No events')}>{t('Kubernetes keeps events for about an hour.')}</Empty>}
          columns={[
            {key: 'type', header: t('Type'), render: (e) => <Badge tone={e.type === 'Warning' ? 'warning' : 'neutral'}>{e.type}</Badge>},
            {key: 'reason', header: t('Reason'), render: (e) => e.reason || '—'},
            {key: 'message', header: t('Message'), render: (e) => e.message || '—'},
            {key: 'count', header: t('Count'), render: (e) => e.count},
            {
              key: 'last',
              header: t('Last seen'),
              render: (e) => <span title={formatTime(e.lastSeenAt, locale)}>{relativeTime(e.lastSeenAt, locale)}</span>,
            },
          ]}
        />
      )}
    </QueryState>
  );
}

// Where a pod runs is the platform's concern. Pages of the fleet and of a
// cluster serve operators and show it up front; pages of an application or
// workspace serve its developers, who look for logs and restarts, so there it
// is folded away.
const operational = (scope: PodScope | PanelScope) => scope === 'cluster' || scope === 'fleet';

function PodLocation({pod}: {pod: Pod}) {
  const {t} = useI18n();
  return (
    <>
      <dt>{t('Cluster')}</dt>
      <dd>{pod.cluster}</dd>
      <dt>{t('Namespace')}</dt>
      <dd>{pod.namespace}</dd>
      <dt>{t('Node')}</dt>
      <dd>{pod.node || '—'}</dd>
      <dt>{t('IP')}</dt>
      <dd>{pod.podIP || '—'}</dd>
    </>
  );
}

// PodDrawer is where troubleshooting happens: status, then the log and the
// events of the pod, without leaving the page.
function PodDrawer({scope, id, pod, onClose}: {scope: PodScope; id: PublicID; pod: Pod; onClose: () => void}) {
  const {t, locale} = useI18n();
  const [tab, setTab] = useState(troubled(pod) ? 'logs' : 'containers');
  return (
    <Drawer
      open
      wide
      onOpenChange={(open) => !open && onClose()}
      title={
        <span className="row">
          {pod.name}
          <PodStatus pod={pod} />
        </span>
      }
    >
      <div className="stack">
        <dl className="meta">
          {operational(scope) && <PodLocation pod={pod} />}
          {pod.owner && (
            <>
              <dt>{t('Controlled by')}</dt>
              <dd>
                {pod.owner.kind} {pod.owner.name}
              </dd>
            </>
          )}
          <dt>{t('Started')}</dt>
          <dd title={formatTime(pod.startedAt, locale)}>{relativeTime(pod.startedAt, locale)}</dd>
          {pod.message && (
            <>
              <dt>{t('Message')}</dt>
              <dd>{pod.message}</dd>
            </>
          )}
        </dl>
        <Tabs
          label={t('Pod sections')}
          value={tab}
          onChange={setTab}
          items={[
            {value: 'containers', label: t('Containers'), content: <Containers pod={pod} />},
            {value: 'logs', label: t('Logs'), content: <PodLogs scope={scope} id={id} pod={pod} />},
            {value: 'events', label: t('Events'), content: <PodEvents scope={scope} id={id} pod={pod} />},
          ]}
        />
        {!operational(scope) && (
          <details className="disclosure">
            <summary>{t('Where it runs')}</summary>
            <dl className="meta">
              <PodLocation pod={pod} />
            </dl>
          </details>
        )}
      </div>
    </Drawer>
  );
}

// PodsPanel lists the pods of an application, workspace or cluster across
// member clusters, read from Engine's cache and refreshed every few seconds.
// Filters, page and the open pod live in the URL so a link reopens them.
export function PodsPanel({scope, id = ''}: {scope: PanelScope; id?: PublicID}) {
  const {t, locale} = useI18n();
  const [url, setUrl] = useUrlState(['cluster', 'phase', 'ns', 'node', 'page', 'pod'] as const);
  const page = Math.max(1, Number(url.page) || 1);
  // Clusters seen without a cluster filter, so the choice stays complete
  // while one is selected.
  const [clusters, setClusters] = useState<string[]>([]);
  const [node, setNode] = useState(url.node);

  const filter: PodFilter = {page, size: SIZE};
  if (url.cluster) filter.cluster = url.cluster;
  if (url.phase) filter.phase = url.phase;
  const spansNamespaces = scope === 'cluster' || scope === 'fleet';
  if (spansNamespaces && url.ns) filter.namespace = url.ns;
  if (url.node) filter.node = url.node;
  const f = lists[scope];
  const query = usePods([...f.prefix, id, 'pods', filter], () => f.list(id, filter));

  useEffect(() => {
    if (!url.cluster && query.data) setClusters(query.data.sources.map((s) => s.cluster));
  }, [url.cluster, query.data]);

  const refine = (patch: Partial<Record<'cluster' | 'phase' | 'ns' | 'node', string>>) => setUrl({...patch, page: undefined, pod: undefined});
  const listed = query.data?.list.find((p) => podKey(p) === url.pod);
  // A pod opened from a link may be on another page: look it up by name.
  const [cluster, , name] = url.pod.split('/');
  const direct = usePods(
    [...f.prefix, id, 'pods', 'one', url.pod],
    () => f.list(id, {cluster, name, namespace: spansNamespaces ? url.pod.split('/')[1] : undefined, page: 1, size: 1}),
    !!url.pod && !!query.data && !listed,
  );
  const opened = listed ?? (url.pod && !query.isPending ? direct.data?.list[0] : undefined);
  // Across the fleet, a pod's log and events are read through its cluster.
  const fleetClusters = useClusters(scope === 'fleet');
  const target: {scope: PodScope; id: PublicID} | undefined =
    scope !== 'fleet' ? {scope, id} : opened && (fleetClusters.data ?? []).filter((c) => c.name === opened.cluster).map((c) => ({scope: 'cluster' as const, id: c.id}))[0];

  return (
    <div className="stack">
      <div className="toolbar">
        {(scope === 'fleet' || (scope !== 'cluster' && (clusters.length > 1 || !!url.cluster))) && (
          <Field label={t('Cluster')}>
            <Select value={url.cluster} onChange={(v) => refine({cluster: v})} options={[{value: '', label: t('All')}, ...clusters.map((c) => ({value: c, label: c}))]} />
          </Field>
        )}
        {spansNamespaces && (
          <Field label={t('Namespace')}>
            <Input value={url.ns} placeholder={t('All namespaces')} onChange={(e) => refine({ns: e.target.value.trim()})} />
          </Field>
        )}
        <Field label={t('Status')}>
          <Select value={url.phase} onChange={(v) => refine({phase: v})} options={phases.map((p) => ({value: p.value, label: t(p.label)}))} />
        </Field>
        {operational(scope) && (
          <Field label={t('Node')}>
            <Input
              value={node}
              placeholder={t('Any node')}
              onChange={(e) => setNode(e.target.value)}
              onBlur={() => refine({node: node.trim()})}
              onKeyDown={(e) => e.key === 'Enter' && refine({node: node.trim()})}
            />
          </Field>
        )}
      </div>
      <QueryState query={query}>
        {(data) => (
          <>
            <SourcesNotice sources={data.sources} />
            <Card flush>
              <DataTable
                caption={t('Pods')}
                rows={data.list}
                rowKey={podKey}
                selectedKey={url.pod || undefined}
                onRowClick={(p) => setUrl({pod: podKey(p)})}
                empty={<Empty title={t('No pods')}>{url.cluster || url.phase || url.ns || url.node ? t('No pod matches the filters.') : undefined}</Empty>}
                columns={[
                  {
                    key: 'name',
                    header: t('Name'),
                    render: (p) =>
                      spansNamespaces ? (
                        <span className="stack" style={{gap: 0}}>
                          <span>{p.name}</span>
                          <span className="text-secondary">{p.namespace}</span>
                        </span>
                      ) : (
                        p.name
                      ),
                  },
                  ...(scope === 'fleet' ? [{key: 'cluster', header: t('Cluster'), render: (p: Pod) => p.cluster}] : []),
                  {key: 'status', header: t('Status'), render: (p) => <PodStatus pod={p} />},
                  {key: 'ready', header: t('Ready'), render: (p) => `${p.readyContainers}/${p.containers.length}`},
                  {key: 'restarts', header: t('Restarts'), render: (p) => p.restarts},
                  ...(operational(scope)
                    ? [
                        {key: 'node', header: t('Node'), render: (p: Pod) => p.node || '—'},
                        {key: 'ip', header: t('IP'), render: (p: Pod) => p.podIP || '—'},
                      ]
                    : []),
                  {key: 'age', header: t('Created'), render: (p) => <span title={formatTime(p.createdAt, locale)}>{relativeTime(p.createdAt, locale)}</span>},
                ]}
              />
              {data.total > SIZE && <Pagination page={page} size={SIZE} total={data.total} onPage={(n) => setUrl({page: n === 1 ? undefined : n})} />}
            </Card>
          </>
        )}
      </QueryState>
      {opened && target && <PodDrawer key={podKey(opened)} scope={target.scope} id={target.id} pod={opened} onClose={() => setUrl({pod: undefined})} />}
    </div>
  );
}

// PodIssues lists the pods of an application that need a look, for its
// overview: each opens in the runtime tab with its log at hand.
export function PodIssues({id, onOpen}: {id: PublicID; onOpen: (pod: Pod) => void}) {
  const {t} = useI18n();
  const filter: PodFilter = {page: 1, size: 100};
  const query = usePods([...keys.applications, id, 'pods', filter], () => endpoints.listApplicationPods(id, filter));
  const issues = (query.data?.list ?? []).filter(troubled);
  if (!issues.length) return null;
  return (
    <Card title={t('Pods that need a look')} flush>
      <DataTable
        caption={t('Pods that need a look')}
        rows={issues.slice(0, 10)}
        rowKey={podKey}
        onRowClick={onOpen}
        columns={[
          {key: 'name', header: t('Name'), render: (p) => p.name},
          {key: 'status', header: t('Status'), render: (p) => <PodStatus pod={p} />},
          {key: 'restarts', header: t('Restarts'), render: (p) => p.restarts},
          {
            key: 'open',
            header: <span className="visually-hidden">{t('Logs')}</span>,
            className: 'table__actions',
            render: (p) => (
              <Button
                variant="subtle"
                onClick={(e) => {
                  e.stopPropagation();
                  onOpen(p);
                }}
              >
                {t('View logs')}
              </Button>
            ),
          },
        ]}
      />
      {issues.length > 10 && (
        <div className="text-secondary text-small" style={{padding: 'var(--spacing-s) var(--spacing-l)'}}>
          {t('{count} more in Runtime', {count: issues.length - 10})}
        </div>
      )}
    </Card>
  );
}
