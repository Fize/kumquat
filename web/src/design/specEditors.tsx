// Structured editors for the typed parts of the desired state: resource
// quantities, cluster affinity, rollout strategy and workspace constraints.
import type {
  CanaryStep,
  ClusterAffinity,
  ClusterSelectorRequirement,
  ClusterSelectorTerm,
  LimitRangeItem,
  ResourceList,
  ResourceRequirements,
  RolloutStrategy,
  WorkspaceConstraints,
} from '../api/types';
import {useI18n, type MessageKey} from '../i18n';
import {useState} from 'react';
import {affinityAdmits, formatQuantity, labelCatalog, parseQuantity, type Catalog, type Quantity} from '../lib/desired';
import {ChoiceInput} from './choice';
import {ExpressionsEditor, Fieldset, StringListEditor, useRows} from './editors';
import {Badge, Button, Field, IconButton, Input, NumberInput, Select, Switch} from './primitives';

/* Quantities -------------------------------------------------------------- */

type QuantityKind = 'cpu' | 'memory';

const unitOptions: Record<QuantityKind, {value: string; label: string}[]> = {
  cpu: [
    {value: '', label: 'cores'},
    {value: 'm', label: 'm'},
  ],
  memory: [
    {value: 'Mi', label: 'Mi'},
    {value: 'Gi', label: 'Gi'},
    {value: 'Ti', label: 'Ti'},
  ],
};

// QuantityInput edits a CPU or memory quantity as a number plus a unit. A
// unit the picker does not list (such as Ki) is kept and offered as is.
// The number and unit are held here, not re-read from the value: a unit
// picked before any number, or a number mid-typing such as "1.", must not
// fall back to the default. A value changed from outside replaces them.
export function QuantityInput({
  kind,
  value,
  onChange,
  label,
}: {
  kind: QuantityKind;
  value: string | undefined;
  onChange: (value: string | undefined) => void;
  label: string;
}) {
  const {t} = useI18n();
  const fallback = kind === 'cpu' ? 'm' : 'Mi';
  const fromValue = (v: string | undefined): Quantity => (v ? parseQuantity(v) : {amount: '', unit: fallback});
  const [draft, setDraft] = useState<Quantity>(() => fromValue(value));
  const [seen, setSeen] = useState(value);
  if (value !== seen) {
    setSeen(value);
    setDraft(fromValue(value));
  }
  const emit = (next: Quantity) => {
    const out = formatQuantity(next);
    setDraft(next);
    setSeen(out);
    onChange(out);
  };
  const options = unitOptions[kind].map((o) => ({value: o.value, label: o.value === '' ? t('cores') : o.label}));
  if (!options.some((o) => o.value === draft.unit)) options.push({value: draft.unit, label: draft.unit || 'B'});
  return (
    <div className="quantity">
      <Input
        aria-label={label}
        inputMode="decimal"
        placeholder={kind === 'cpu' ? '500' : '512'}
        value={draft.amount}
        onChange={(e) => emit({amount: e.target.value, unit: draft.unit})}
      />
      <Select aria-label={t('Unit of {field}', {field: label})} value={draft.unit} onChange={(unit) => emit({amount: draft.amount, unit})} options={options} />
    </div>
  );
}

// CpuMemoryEditor edits cpu and memory of a resource list and keeps any
// other resource names in it unchanged.
export function CpuMemoryEditor({
  value,
  onChange,
  label,
}: {
  value: ResourceList | undefined;
  onChange: (value: ResourceList | undefined) => void;
  label: string;
}) {
  const {t} = useI18n();
  const set = (name: QuantityKind, quantity: string | undefined) => {
    const next = {...(value ?? {})};
    if (quantity === undefined) delete next[name];
    else next[name] = quantity;
    onChange(Object.keys(next).length ? next : undefined);
  };
  return (
    <div className="grid-2">
      <Field label={`${label} · CPU`}>
        <QuantityInput kind="cpu" label={`${label} CPU`} value={value?.cpu} onChange={(v) => set('cpu', v)} />
      </Field>
      <Field label={`${label} · ${t('Memory')}`}>
        <QuantityInput kind="memory" label={`${label} ${t('Memory')}`} value={value?.memory} onChange={(v) => set('memory', v)} />
      </Field>
    </div>
  );
}

export function ResourceRequirementsEditor({
  value,
  onChange,
}: {
  value: ResourceRequirements | undefined;
  onChange: (value: ResourceRequirements | undefined) => void;
}) {
  const {t} = useI18n();
  const set = (part: 'requests' | 'limits', list: ResourceList | undefined) => {
    const next = {...(value ?? {}), [part]: list};
    if (!next.requests) delete next.requests;
    if (!next.limits) delete next.limits;
    onChange(next.requests || next.limits ? next : undefined);
  };
  return (
    <div className="stack stack--s">
      <CpuMemoryEditor label={t('Requests')} value={value?.requests} onChange={(v) => set('requests', v)} />
      <CpuMemoryEditor label={t('Limits')} value={value?.limits} onChange={(v) => set('limits', v)} />
    </div>
  );
}

/* Cluster affinity -------------------------------------------------------- */

const clusterOperators: ClusterSelectorRequirement['operator'][] = ['In', 'NotIn', 'Exists', 'DoesNotExist', 'Gt', 'Lt'];

function TermEditor({
  value,
  onChange,
  onRemove,
  title,
  children,
  catalog,
}: {
  value: ClusterSelectorTerm;
  onChange: (value: ClusterSelectorTerm) => void;
  onRemove: () => void;
  title: string;
  children?: React.ReactNode;
  catalog: Catalog;
}) {
  const {t} = useI18n();
  return (
    <div className="subcard">
      <div className="row row--between">
        <strong>{title}</strong>
        <IconButton label={t('Remove rule')} icon="trash" onClick={onRemove} />
      </div>
      {children}
      <ExpressionsEditor
        operators={clusterOperators}
        catalog={catalog}
        value={value.matchExpressions}
        onChange={(matchExpressions) => onChange({matchExpressions})}
      />
    </div>
  );
}

// ClusterAffinityEditor edits required and preferred cluster rules and
// lists the clusters the required rules admit as they are edited.
export function ClusterAffinityEditor({
  value,
  onChange,
  clusters,
}: {
  value: ClusterAffinity | undefined;
  onChange: (value: ClusterAffinity | undefined) => void;
  clusters?: {name: string; labels?: Record<string, string>}[];
}) {
  const {t} = useI18n();
  const required = value?.required ?? [];
  const preferred = value?.preferred ?? [];
  const emit = (next: ClusterAffinity) => {
    const out: ClusterAffinity = {};
    if (next.required?.length) out.required = next.required;
    if (next.preferred?.length) out.preferred = next.preferred;
    onChange(out.required || out.preferred ? out : undefined);
  };
  const catalog = labelCatalog((clusters ?? []).map((c) => c.labels));
  const admitted = (clusters ?? [])
    .map((c) => ({name: c.name, ...affinityAdmits(value, c.labels)}))
    .filter((c) => c.admitted)
    .sort((a, b) => b.score - a.score);
  return (
    <div className="stack">
      <Fieldset legend={t('Required rules')} hint={t('A cluster qualifies when it matches any rule; a rule matches when every expression does.')}>
        <div className="stack stack--s">
          {required.map((term, i) => (
            <TermEditor
              key={i}
              title={t('Rule {n}', {n: i + 1})}
              catalog={catalog}
              value={term}
              onChange={(next) => emit({...value, required: required.map((x, j) => (j === i ? next : x))})}
              onRemove={() => emit({...value, required: required.filter((_, j) => j !== i)})}
            />
          ))}
          <div>
            <Button icon="plus" onClick={() => emit({...value, required: [...required, {matchExpressions: [{key: '', operator: 'In', values: []}]}]})}>
              {t('Add required rule')}
            </Button>
          </div>
        </div>
      </Fieldset>
      <Fieldset legend={t('Preferred rules')} hint={t('Qualifying clusters that match a preferred rule score higher by its weight.')}>
        <div className="stack stack--s">
          {preferred.map((p, i) => (
            <TermEditor
              key={i}
              title={t('Preference {n}', {n: i + 1})}
              catalog={catalog}
              value={p.preference}
              onChange={(preference) => emit({...value, preferred: preferred.map((x, j) => (j === i ? {...x, preference} : x))})}
              onRemove={() => emit({...value, preferred: preferred.filter((_, j) => j !== i)})}
            >
              <Field label={t('Weight')} hint={t('1–100')}>
                <NumberInput
                  min={1}
                  max={100}
                  value={p.weight}
                  onChange={(weight) => emit({...value, preferred: preferred.map((x, j) => (j === i ? {...x, weight: weight ?? 1} : x))})}
                />
              </Field>
            </TermEditor>
          ))}
          <div>
            <Button icon="plus" onClick={() => emit({...value, preferred: [...preferred, {weight: 50, preference: {matchExpressions: [{key: '', operator: 'In', values: []}]}}]})}>
              {t('Add preferred rule')}
            </Button>
          </div>
        </div>
      </Fieldset>
      {clusters && (
        <div className="stack stack--s" aria-live="polite">
          <span className="field__label">{t('Clusters these rules admit')}</span>
          {admitted.length ? (
            <div className="row row--wrap">
              {admitted.map((c) => (
                <Badge key={c.name} tone={c.score > 0 ? 'brand' : 'neutral'}>
                  {c.name}
                  {c.score > 0 && ` · ${c.score}`}
                </Badge>
              ))}
            </div>
          ) : (
            <span className="text-warning">{t('No cluster matches the required rules.')}</span>
          )}
        </div>
      )}
    </div>
  );
}

/* Rollout strategy -------------------------------------------------------- */

type PauseMode = 'none' | 'manual' | 'timed';

const pauseMode = (step: CanaryStep): PauseMode => (!step.pause ? 'none' : step.pause.manual ? 'manual' : 'timed');

function CanaryStepsEditor({value, onChange}: {value: CanaryStep[]; onChange: (value: CanaryStep[]) => void}) {
  const {t} = useI18n();
  const set = (i: number, step: CanaryStep) => onChange(value.map((x, j) => (j === i ? step : x)));
  return (
    <ol className="steps">
      {value.map((step, i) => {
        const mode = pauseMode(step);
        return (
          <li className="steps__item" key={i}>
            <span className="steps__index" aria-hidden="true">
              {i + 1}
            </span>
            <div className="editor-row editor-row--step">
              <Input
                aria-label={t('Replicas of step {n}', {n: i + 1})}
                placeholder="20%"
                value={String(step.replicas ?? '')}
                onChange={(e) => {
                  const text = e.target.value.trim();
                  set(i, {...step, replicas: /^\d+$/.test(text) ? Number(text) : text});
                }}
              />
              <Select
                aria-label={t('Pause after step {n}', {n: i + 1})}
                value={mode}
                onChange={(next) =>
                  set(i, {
                    ...step,
                    pause: next === 'none' ? undefined : next === 'manual' ? {manual: true} : {durationSeconds: step.pause?.durationSeconds ?? 60},
                  })
                }
                options={[
                  {value: 'none', label: t('Continue')},
                  {value: 'manual', label: t('Wait for promotion')},
                  {value: 'timed', label: t('Wait for a time')},
                ]}
              />
              <NumberInput
                aria-label={t('Seconds to wait after step {n}', {n: i + 1})}
                placeholder={t('Seconds')}
                min={0}
                disabled={mode !== 'timed'}
                value={mode === 'timed' ? step.pause?.durationSeconds : undefined}
                onChange={(durationSeconds) => set(i, {...step, pause: {durationSeconds: durationSeconds ?? 0}})}
              />
              <IconButton label={t('Remove step')} icon="trash" disabled={value.length <= 1} onClick={() => onChange(value.filter((_, j) => j !== i))} />
            </div>
          </li>
        );
      })}
      <li>
        <Button icon="plus" onClick={() => onChange([...value, {replicas: '100%'}])}>
          {t('Add step')}
        </Button>
      </li>
    </ol>
  );
}

// RolloutStrategyEditor edits a progressive rollout. The rollout control
// (paused, approved step) belongs to the rollout actions and is kept as is.
export function RolloutStrategyEditor({
  value,
  onChange,
  clusters,
}: {
  value: RolloutStrategy | undefined;
  onChange: (value: RolloutStrategy | undefined) => void;
  // Names of the clusters the sequential order can list.
  clusters?: string[];
}) {
  const {t} = useI18n();
  const enabled = !!value;
  const patch = (p: Partial<RolloutStrategy>) => value && onChange({...value, ...p});
  const order = value?.clusterOrder;
  return (
    <div className="stack">
      <Field label={t('Progressive rollout')} hint={t('Without one, every cluster updates at once with the workload’s own strategy.')}>
        <Switch
          label={t('Progressive rollout')}
          checked={enabled}
          onChange={(on) =>
            onChange(on ? {provider: 'Kumquat', type: 'Canary', canary: {steps: [{replicas: '20%', pause: {manual: true}}, {replicas: '100%'}]}} : undefined)
          }
        />
      </Field>
      {value && (
        <>
          <div className="grid-2">
            <Field label={t('Provider')} hint={t('Kruise requires OpenKruise Rollout on the member clusters.')}>
              <Select
                value={value.provider}
                onChange={(provider) => patch({provider: provider as RolloutStrategy['provider']})}
                options={[
                  {value: 'Kumquat', label: 'Kumquat'},
                  {value: 'Kruise', label: 'Kruise'},
                ]}
              />
            </Field>
            <Field label={t('Strategy')}>
              <Select
                value={value.type}
                onChange={(type) =>
                  patch(
                    type === 'Canary'
                      ? {type: 'Canary', blueGreen: undefined, canary: value.canary ?? {steps: [{replicas: '100%'}]}}
                      : {type: 'BlueGreen', canary: undefined, blueGreen: value.blueGreen ?? {activeService: '', promotionPolicy: 'Manual'}},
                  )
                }
                options={[
                  {value: 'Canary', label: t('Canary')},
                  {value: 'BlueGreen', label: t('Blue-green')},
                ]}
              />
            </Field>
          </div>
          {value.type === 'Canary' && (
            <Fieldset legend={t('Canary steps')} hint={t('Each step moves replicas (a count or a percentage) to the new version, then continues or waits.')}>
              <CanaryStepsEditor value={value.canary?.steps ?? []} onChange={(steps) => patch({canary: {steps}})} />
            </Fieldset>
          )}
          {value.type === 'BlueGreen' && value.blueGreen && (
            <div className="grid-2">
              <Field label={t('Active service')} required>
                <Input value={value.blueGreen.activeService} onChange={(e) => patch({blueGreen: {...value.blueGreen!, activeService: e.target.value}})} />
              </Field>
              <Field label={t('Preview service')}>
                <Input value={value.blueGreen.previewService ?? ''} onChange={(e) => patch({blueGreen: {...value.blueGreen!, previewService: e.target.value || undefined}})} />
              </Field>
              <Field label={t('Promotion')}>
                <Select
                  value={value.blueGreen.promotionPolicy}
                  onChange={(promotionPolicy) => patch({blueGreen: {...value.blueGreen!, promotionPolicy: promotionPolicy as 'Automatic' | 'Manual'}})}
                  options={[
                    {value: 'Manual', label: t('Wait for promotion')},
                    {value: 'Automatic', label: t('Automatic')},
                  ]}
                />
              </Field>
              <Field label={t('Scale down old version after (s)')}>
                <NumberInput min={0} value={value.blueGreen.scaleDownDelaySeconds} onChange={(scaleDownDelaySeconds) => patch({blueGreen: {...value.blueGreen!, scaleDownDelaySeconds}})} />
              </Field>
            </div>
          )}
          <Fieldset legend={t('Cluster order')} hint={t('Sequential releases one cluster after another, in the order listed.')}>
            <div className="stack stack--s">
              <Select
                aria-label={t('Cluster order')}
                value={order?.mode ?? ''}
                onChange={(mode) => patch({clusterOrder: mode ? {mode: mode as 'Sequential' | 'Parallel', clusters: order?.clusters} : undefined})}
                options={[
                  {value: '', label: t('Default (parallel)')},
                  {value: 'Parallel', label: t('Parallel')},
                  {value: 'Sequential', label: t('Sequential')},
                ]}
              />
              {order?.mode === 'Sequential' && (
                <StringListEditor
                  value={order.clusters}
                  onChange={(clusters) => patch({clusterOrder: {mode: 'Sequential', clusters}})}
                  itemLabel={t('Cluster')}
                  addLabel={t('Add cluster')}
                  choices={clusters}
                />
              )}
            </div>
          </Fieldset>
        </>
      )}
    </div>
  );
}

/* Workspace constraints --------------------------------------------------- */

type QuotaKind = QuantityKind | 'count';

const quotaResources: {name: string; label: MessageKey; kind: QuotaKind}[] = [
  {name: 'requests.cpu', label: 'CPU requests', kind: 'cpu'},
  {name: 'limits.cpu', label: 'CPU limits', kind: 'cpu'},
  {name: 'requests.memory', label: 'Memory requests', kind: 'memory'},
  {name: 'limits.memory', label: 'Memory limits', kind: 'memory'},
  {name: 'requests.storage', label: 'Storage requests', kind: 'memory'},
  {name: 'pods', label: 'Pods', kind: 'count'},
  {name: 'services', label: 'Services', kind: 'count'},
  {name: 'services.loadbalancers', label: 'LoadBalancer services', kind: 'count'},
  {name: 'services.nodeports', label: 'NodePort services', kind: 'count'},
  {name: 'persistentvolumeclaims', label: 'Volume claims', kind: 'count'},
  {name: 'configmaps', label: 'ConfigMaps', kind: 'count'},
  {name: 'secrets', label: 'Secrets', kind: 'count'},
];

type QuotaRow = {name: string; quantity: string};
const quotaRows = (v: ResourceList | undefined): QuotaRow[] => Object.entries(v ?? {}).map(([name, quantity]) => ({name, quantity}));
const quotaValue = (rows: QuotaRow[]): ResourceList =>
  Object.fromEntries(rows.filter((r) => r.name.trim() && r.quantity.trim()).map((r) => [r.name.trim(), r.quantity.trim()]));

// QuotaEditor offers the common quota resources and edits each amount the
// way its resource is measured: CPU, bytes or a count. Resources not on the
// list are typed in with their quantity.
function QuotaEditor({value, onChange}: {value: ResourceList | undefined; onChange: (value: ResourceList) => void}) {
  const {t} = useI18n();
  const [rows, setRows] = useRows(value, quotaRows, quotaValue, onChange);
  const set = (i: number, patch: Partial<QuotaRow>) => setRows(rows.map((r, j) => (j === i ? {...r, ...patch} : r)));
  return (
    <div className="editor-rows">
      {rows.map((row, i) => {
        const known = quotaResources.find((r) => r.name === row.name);
        const label = known ? t(known.label) : row.name || t('Quantity');
        return (
          <div className="editor-row" key={i}>
            <ChoiceInput
              aria-label={t('Resource')}
              placeholder={t('Resource')}
              value={row.name}
              choices={quotaResources
                .filter((r) => r.name === row.name || !rows.some((x) => x.name === r.name))
                .map((r) => ({
                  value: r.name,
                  label: (
                    <>
                      {t(r.label)} <span className="mono text-secondary">{r.name}</span>
                    </>
                  ),
                }))}
              onChange={(name) => set(i, {name, quantity: name === row.name ? row.quantity : ''})}
            />
            {known && known.kind !== 'count' ? (
              <QuantityInput kind={known.kind} label={label} value={row.quantity || undefined} onChange={(q) => set(i, {quantity: q ?? ''})} />
            ) : known ? (
              <NumberInput aria-label={label} min={0} value={row.quantity === '' ? undefined : Number(row.quantity)} onChange={(n) => set(i, {quantity: n === undefined ? '' : String(n)})} />
            ) : (
              <Input aria-label={label} placeholder={t('Quantity')} value={row.quantity} onChange={(e) => set(i, {quantity: e.target.value})} />
            )}
            <IconButton label={t('Remove')} icon="trash" onClick={() => setRows(rows.filter((_, j) => j !== i))} />
          </div>
        );
      })}
      <div>
        <Button icon="plus" onClick={() => setRows([...rows, {name: '', quantity: ''}])}>
          {t('Add quota')}
        </Button>
      </div>
    </div>
  );
}

const limitTypes: LimitRangeItem['type'][] = ['Container', 'Pod', 'PersistentVolumeClaim'];

// ConstraintsEditor edits the quota and default limits applied to the
// workspace namespace on every cluster.
export function ConstraintsEditor({
  value,
  onChange,
}: {
  value: WorkspaceConstraints | undefined;
  onChange: (value: WorkspaceConstraints | undefined) => void;
}) {
  const {t} = useI18n();
  const limits = value?.limitRange?.limits ?? [];
  const emit = (next: WorkspaceConstraints) => {
    const out: WorkspaceConstraints = {};
    if (next.quota && Object.keys(next.quota.hard ?? {}).length) out.quota = next.quota;
    if (next.limitRange?.limits.length) out.limitRange = next.limitRange;
    onChange(out.quota || out.limitRange ? out : undefined);
  };
  const setLimit = (i: number, item: LimitRangeItem) =>
    emit({...value, limitRange: {limits: limits.map((x, j) => (j === i ? item : x))}});
  return (
    <div className="stack">
      <Fieldset legend={t('Quota')} hint={t('The most the namespace may use on each cluster. Choose a resource, or Other… for one not listed.')}>
        <QuotaEditor value={value?.quota?.hard} onChange={(hard) => emit({...value, quota: {hard}})} />
      </Fieldset>
      <Fieldset legend={t('Default limits')} hint={t('Applied to containers, pods or volume claims that do not set their own.')}>
        <div className="stack stack--s">
          {limits.map((item, i) => (
            <div className="subcard" key={i}>
              <div className="row row--between">
                <Select
                  aria-label={t('Applies to')}
                  value={item.type}
                  onChange={(type) => setLimit(i, {...item, type: type as LimitRangeItem['type']})}
                  options={limitTypes.map((type) => ({value: type, label: type}))}
                />
                <IconButton label={t('Remove')} icon="trash" onClick={() => emit({...value, limitRange: {limits: limits.filter((_, j) => j !== i)}})} />
              </div>
              {item.type === 'Container' && (
                <>
                  <CpuMemoryEditor label={t('Default request')} value={item.defaultRequest} onChange={(defaultRequest) => setLimit(i, {...item, defaultRequest})} />
                  <CpuMemoryEditor label={t('Default limit')} value={item.default} onChange={(d) => setLimit(i, {...item, default: d})} />
                </>
              )}
              <CpuMemoryEditor label={t('Minimum')} value={item.min} onChange={(min) => setLimit(i, {...item, min})} />
              <CpuMemoryEditor label={t('Maximum')} value={item.max} onChange={(max) => setLimit(i, {...item, max})} />
            </div>
          ))}
          <div>
            <Button icon="plus" onClick={() => emit({...value, limitRange: {limits: [...limits, {type: 'Container'}]}})}>
              {t('Add default limits')}
            </Button>
          </div>
        </div>
      </Fieldset>
    </div>
  );
}
