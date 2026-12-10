// Read-only views of the typed parts of a desired state, shown on detail
// pages instead of raw JSON.
import type {ClusterAffinity, ClusterSelectorRequirement, LabelSelector, ResourceList, RolloutStrategy, Toleration, WorkspaceConstraints} from '../../api/types';
import {useI18n} from '../../i18n';
import {Badge, DataTable, Empty, Tag} from '../../design';

const expression = (e: {key: string; operator: string; values?: string[]}) =>
  e.operator === 'Exists'
    ? e.key
    : e.operator === 'DoesNotExist'
      ? `!${e.key}`
      : e.operator === 'Gt'
        ? `${e.key} > ${e.values?.[0] ?? ''}`
        : e.operator === 'Lt'
          ? `${e.key} < ${e.values?.[0] ?? ''}`
          : `${e.key} ${e.operator === 'In' ? 'in' : 'notin'} (${(e.values ?? []).join(', ')})`;

export function Expressions({items}: {items: {key: string; operator: string; values?: string[]}[]}) {
  return (
    <span className="row row--wrap">
      {items.map((e, i) => (
        <Tag key={i}>
          <span className="mono">{expression(e)}</span>
        </Tag>
      ))}
    </span>
  );
}

export function SelectorText({selector, empty}: {selector: LabelSelector | undefined; empty?: string}) {
  const {t} = useI18n();
  const labels = Object.entries(selector?.matchLabels ?? {}).map(([key, value]) => ({key, operator: 'In', values: [value]}));
  const all = [...labels, ...(selector?.matchExpressions ?? [])];
  if (!all.length) return <span className="text-secondary">{empty ?? t('None')}</span>;
  return <Expressions items={all} />;
}

export function RequirementsText({list}: {list: ResourceList | undefined}) {
  const entries = Object.entries(list ?? {});
  if (!entries.length) return <>—</>;
  return <span className="mono">{entries.map(([k, v]) => `${k} ${v}`).join(' · ')}</span>;
}

export function TolerationsText({tolerations}: {tolerations: Toleration[] | undefined}) {
  const {t} = useI18n();
  if (!tolerations?.length) return <span className="text-secondary">{t('None')}</span>;
  return (
    <span className="row row--wrap">
      {tolerations.map((x, i) => (
        <Tag key={i}>
          <span className="mono">
            {x.key || '*'}
            {x.operator === 'Exists' ? '' : `=${x.value ?? ''}`}
            {x.effect ? `:${x.effect}` : ''}
          </span>
        </Tag>
      ))}
    </span>
  );
}

export function AffinitySummary({affinity}: {affinity: ClusterAffinity | undefined}) {
  const {t} = useI18n();
  if (!affinity?.required?.length && !affinity?.preferred?.length) return <span className="text-secondary">{t('Every workspace cluster')}</span>;
  return (
    <div className="stack stack--s">
      {affinity.required?.map((term, i) => (
        <span key={`r${i}`} className="row row--wrap">
          <Badge tone="info">{t('Required')}</Badge>
          <Expressions items={term.matchExpressions as ClusterSelectorRequirement[]} />
        </span>
      ))}
      {affinity.preferred?.map((p, i) => (
        <span key={`p${i}`} className="row row--wrap">
          <Badge>{t('Preferred · weight {n}', {n: p.weight})}</Badge>
          <Expressions items={p.preference.matchExpressions} />
        </span>
      ))}
    </div>
  );
}

export function RolloutSummary({strategy}: {strategy: RolloutStrategy | undefined}) {
  const {t} = useI18n();
  if (!strategy) return <span className="text-secondary">{t('None: every cluster updates at once with the workload’s own strategy.')}</span>;
  const order = strategy.clusterOrder;
  return (
    <div className="stack">
      <dl className="meta">
        <dt>{t('Strategy')}</dt>
        <dd>
          {strategy.type === 'Canary' ? t('Canary') : t('Blue-green')} · {strategy.provider}
        </dd>
        <dt>{t('Cluster order')}</dt>
        <dd>
          {order?.mode === 'Sequential' ? `${t('Sequential')}: ${(order.clusters ?? []).join(' → ') || '—'}` : t('Parallel')}
        </dd>
        {strategy.control?.paused && (
          <>
            <dt>{t('Control')}</dt>
            <dd>
              <Badge tone="warning" icon="pause">
                {t('Paused')}
              </Badge>
            </dd>
          </>
        )}
        {strategy.blueGreen && (
          <>
            <dt>{t('Active service')}</dt>
            <dd className="mono">{strategy.blueGreen.activeService}</dd>
            <dt>{t('Preview service')}</dt>
            <dd className="mono">{strategy.blueGreen.previewService || '—'}</dd>
            <dt>{t('Promotion')}</dt>
            <dd>{strategy.blueGreen.promotionPolicy === 'Manual' ? t('Wait for promotion') : t('Automatic')}</dd>
          </>
        )}
      </dl>
      {strategy.canary && (
        <ol className="steps">
          {strategy.canary.steps.map((s, i) => {
            const approved = strategy.control?.approvedStep !== undefined && i < strategy.control.approvedStep;
            return (
              <li key={i} className="steps__item">
                <span className="steps__index">{i + 1}</span>
                <span className="row">
                  <strong>{typeof s.replicas === 'number' ? t('{n} replicas', {n: s.replicas}) : s.replicas}</strong>
                  <span className="text-secondary">
                    {!s.pause
                      ? t('then continue')
                      : s.pause.manual
                        ? t('then wait for promotion')
                        : t('then wait {n}s', {n: s.pause.durationSeconds ?? 0})}
                  </span>
                  {approved && <Badge tone="success">{t('Approved')}</Badge>}
                </span>
              </li>
            );
          })}
        </ol>
      )}
    </div>
  );
}

export function ConstraintsView({constraints}: {constraints: WorkspaceConstraints | undefined}) {
  const {t} = useI18n();
  const quota = Object.entries(constraints?.quota?.hard ?? {});
  const limits = constraints?.limitRange?.limits ?? [];
  if (!quota.length && !limits.length) return <Empty title={t('No constraints')}>{t('Workloads in this workspace are limited only by the cluster.')}</Empty>;
  return (
    <div className="stack">
      {quota.length > 0 && (
        <dl className="meta">
          {quota.map(([k, v]) => (
            <div key={k} style={{display: 'contents'}}>
              <dt className="mono">{k}</dt>
              <dd className="mono">{v}</dd>
            </div>
          ))}
        </dl>
      )}
      {limits.length > 0 && (
        <DataTable
          caption={t('Default limits')}
          rows={limits}
          rowKey={(l) => l.type}
          columns={[
            {key: 'type', header: t('Applies to'), render: (l) => l.type},
            {key: 'defaultRequest', header: t('Default request'), render: (l) => <RequirementsText list={l.defaultRequest} />},
            {key: 'default', header: t('Default limit'), render: (l) => <RequirementsText list={l.default} />},
            {key: 'min', header: t('Minimum'), render: (l) => <RequirementsText list={l.min} />},
            {key: 'max', header: t('Maximum'), render: (l) => <RequirementsText list={l.max} />},
          ]}
        />
      )}
    </div>
  );
}
