import {useEffect, useRef, useState, type ReactNode} from 'react';
import {useI18n} from '../i18n';
import type {EnvVar, LabelSelector, LabelSelectorRequirement, PodField, SelectorOperator, Taint, Toleration} from '../api/types';
import type {Catalog} from '../lib/desired';
import {ChoiceInput, MultiChoiceInput} from './choice';
import {Button, IconButton, Input, NumberInput, Select} from './primitives';

/* Fieldset ---------------------------------------------------------------- */

// Fieldset groups a multi-control editor under one label (Field wraps a
// single control only).
export function Fieldset({legend, hint, error, children}: {legend: ReactNode; hint?: ReactNode; error?: ReactNode; children: ReactNode}) {
  return (
    <fieldset className="field" style={{border: 'none', margin: 0, padding: 0}}>
      <legend className="field__label" style={{padding: 0, marginBlockEnd: 'var(--spacing-xs)'}}>
        {legend}
      </legend>
      {children}
      {hint && <span className="field__hint">{hint}</span>}
      {error && (
        <span className="field__error" role="alert">
          {error}
        </span>
      )}
    </fieldset>
  );
}

// useRows keeps an editable row list in sync with an external value: rows
// are rebuilt only when the value changes from outside (e.g. switching the
// selector mode), so in-progress edits such as an empty key are not lost.
export function useRows<T, O, R>(value: T, toRows: (v: T) => R[], fromRows: (rows: R[]) => O, onChange: (v: O) => void) {
  const [rows, setRows] = useState<R[]>(() => toRows(value));
  const emitted = useRef(JSON.stringify(value));
  useEffect(() => {
    const incoming = JSON.stringify(value);
    if (incoming !== emitted.current) {
      emitted.current = incoming;
      setRows(toRows(value));
    }
  }, [value, toRows]);
  const update = (next: R[]) => {
    setRows(next);
    const out = fromRows(next);
    emitted.current = JSON.stringify(out);
    onChange(out);
  };
  return [rows, update] as const;
}

/* Key / value ------------------------------------------------------------- */

// unusedKeys offers the catalog keys no other row has taken yet.
const unusedKeys = (catalog: Catalog | undefined, taken: string[], own: string) =>
  Object.keys(catalog ?? {}).filter((k) => k === own || !taken.includes(k));

type KV = {key: string; value: string};
const kvRows = (v: Record<string, string> | undefined): KV[] => Object.entries(v ?? {}).map(([key, value]) => ({key, value}));
const kvValue = (rows: KV[]) => Object.fromEntries(rows.filter((r) => r.key.trim()).map((r) => [r.key.trim(), r.value]));

export function KeyValueEditor({
  value,
  onChange,
  keyLabel,
  valueLabel,
  addLabel,
  disabled,
  catalog,
}: {
  value: Record<string, string> | undefined;
  onChange: (value: Record<string, string>) => void;
  keyLabel?: string;
  valueLabel?: string;
  addLabel?: string;
  disabled?: boolean;
  // Keys and values already in use elsewhere, offered for picking.
  catalog?: Catalog;
}) {
  const {t} = useI18n();
  const [rows, setRows] = useRows(value, kvRows, kvValue, onChange);
  const set = (i: number, patch: Partial<KV>) => setRows(rows.map((r, j) => (j === i ? {...r, ...patch} : r)));
  return (
    <div className="editor-rows">
      {rows.map((row, i) => (
        <div className="editor-row" key={i}>
          <ChoiceInput
            aria-label={keyLabel ?? t('Key')}
            placeholder={keyLabel ?? t('Key')}
            value={row.key}
            disabled={disabled}
            choices={unusedKeys(catalog, rows.map((r) => r.key), row.key)}
            onChange={(key) => set(i, {key})}
          />
          <ChoiceInput
            aria-label={valueLabel ?? t('Value')}
            placeholder={valueLabel ?? t('Value')}
            value={row.value}
            disabled={disabled}
            choices={catalog?.[row.key] ?? []}
            onChange={(value) => set(i, {value})}
          />
          <IconButton label={t('Remove')} icon="trash" disabled={disabled} onClick={() => setRows(rows.filter((_, j) => j !== i))} />
        </div>
      ))}
      <div>
        <Button icon="plus" disabled={disabled} onClick={() => setRows([...rows, {key: '', value: ''}])}>
          {addLabel ?? t('Add')}
        </Button>
      </div>
    </div>
  );
}

/* String list ------------------------------------------------------------- */

const listRows = (v: string[] | undefined) => [...(v ?? [])];
const listValue = (rows: string[]) => rows;

export function StringListEditor({
  value,
  onChange,
  itemLabel,
  addLabel,
  choices,
}: {
  value: string[] | undefined;
  onChange: (value: string[]) => void;
  itemLabel: string;
  addLabel: string;
  // Known items, each offered once.
  choices?: string[];
}) {
  const {t} = useI18n();
  const [rows, setRows] = useRows(value, listRows, listValue, onChange);
  return (
    <div className="editor-rows">
      {rows.map((row, i) => (
        <div className="editor-row editor-row--single" key={i}>
          <ChoiceInput
            aria-label={`${itemLabel} ${i + 1}`}
            value={row}
            choices={(choices ?? []).filter((c) => c === row || !rows.includes(c))}
            onChange={(next) => setRows(rows.map((r, j) => (j === i ? next : r)))}
          />
          <IconButton label={t('Remove')} icon="trash" onClick={() => setRows(rows.filter((_, j) => j !== i))} />
        </div>
      ))}
      <div>
        <Button icon="plus" onClick={() => setRows([...rows, ''])}>
          {addLabel}
        </Button>
      </div>
    </div>
  );
}

/* Label selector ---------------------------------------------------------- */

const labelOperators: SelectorOperator[] = ['In', 'NotIn', 'Exists', 'DoesNotExist'];
type Requirement<Op extends string> = {key: string; operator: Op; values?: string[]};
type ExprRow<Op extends string> = {key: string; operator: Op; values: string[]};
const noValueOperators = new Set(['Exists', 'DoesNotExist']);

// ExpressionsEditor edits selector expressions. Label selectors use the
// default operators; cluster affinity adds Gt and Lt.
export function ExpressionsEditor<Op extends string = SelectorOperator>({
  value,
  onChange,
  operators = labelOperators as Op[],
  catalog,
}: {
  value: Requirement<Op>[] | undefined;
  onChange: (value: Requirement<Op>[]) => void;
  operators?: readonly Op[];
  catalog?: Catalog;
}) {
  const {t} = useI18n();
  const toRows = (v: Requirement<Op>[] | undefined): ExprRow<Op>[] =>
    (v ?? []).map((e) => ({key: e.key, operator: e.operator, values: e.values ?? []}));
  const toValue = (rows: ExprRow<Op>[]): Requirement<Op>[] =>
    rows.map((r) => {
      const values = r.values;
      return noValueOperators.has(r.operator) || values.length === 0
        ? {key: r.key.trim(), operator: r.operator}
        : {key: r.key.trim(), operator: r.operator, values};
    });
  const [rows, setRows] = useRows(value, toRows, toValue, onChange);
  const set = (i: number, patch: Partial<ExprRow<Op>>) => setRows(rows.map((r, j) => (j === i ? {...r, ...patch} : r)));
  return (
    <div className="editor-rows">
      {rows.map((row, i) => {
        const noValues = noValueOperators.has(row.operator);
        return (
          <div className="editor-row editor-row--3" key={i}>
            <ChoiceInput aria-label={t('Key')} placeholder={t('Key')} value={row.key} choices={Object.keys(catalog ?? {})} onChange={(key) => set(i, {key})} />
            <Select
              aria-label={t('Operator')}
              value={row.operator}
              onChange={(v) => set(i, {operator: v as Op})}
              options={operators.map((o) => ({value: o, label: o}))}
            />
            <MultiChoiceInput
              key={`${row.key}/${noValues}`}
              aria-label={t('Values')}
              placeholder={noValues ? '—' : t('Values (comma separated)')}
              value={noValues ? [] : row.values}
              disabled={noValues}
              choices={catalog?.[row.key] ?? []}
              onChange={(values) => set(i, {values})}
            />
            <IconButton label={t('Remove')} icon="trash" onClick={() => setRows(rows.filter((_, j) => j !== i))} />
          </div>
        );
      })}
      <div>
        <Button icon="plus" onClick={() => setRows([...rows, {key: '', operator: operators[0], values: []}])}>
          {t('Add expression')}
        </Button>
      </div>
    </div>
  );
}

export function SelectorEditor({value, onChange, catalog}: {value: LabelSelector | undefined; onChange: (value: LabelSelector) => void; catalog?: Catalog}) {
  const {t} = useI18n();
  const current = value ?? {};
  return (
    <div className="stack stack--s">
      <Fieldset legend={t('Match labels')}>
        <KeyValueEditor
          value={current.matchLabels}
          onChange={(matchLabels) => onChange({...current, matchLabels})}
          addLabel={t('Add label')}
          catalog={catalog}
        />
      </Fieldset>
      <Fieldset legend={t('Match expressions')}>
        <ExpressionsEditor
          value={current.matchExpressions}
          onChange={(matchExpressions) => onChange({...current, matchExpressions})}
          catalog={catalog}
        />
      </Fieldset>
    </div>
  );
}

/* Tolerations ------------------------------------------------------------- */

const tolRows = (v: Toleration[] | undefined) => (v ?? []).map((x) => ({...x}));
const tolValue = (rows: Toleration[]) => rows;

// TolerationsEditor offers the taints the clusters carry (catalog) as keys
// and values.
export function TolerationsEditor({value, onChange, catalog}: {value: Toleration[] | undefined; onChange: (value: Toleration[]) => void; catalog?: Catalog}) {
  const {t} = useI18n();
  const [rows, setRows] = useRows(value, tolRows, tolValue, onChange);
  const set = (i: number, patch: Partial<Toleration>) => setRows(rows.map((r, j) => (j === i ? {...r, ...patch} : r)));
  const text = (v: string) => (v === '' ? undefined : v);
  return (
    <div className="editor-rows">
      {rows.map((row, i) => (
        <div className="editor-row editor-row--toleration" key={i}>
          <ChoiceInput aria-label={t('Key')} placeholder={t('Key')} value={row.key ?? ''} choices={Object.keys(catalog ?? {})} onChange={(key) => set(i, {key: text(key)})} />
          <Select
            aria-label={t('Operator')}
            value={row.operator ?? ''}
            onChange={(v) => set(i, {operator: text(v)})}
            options={[
              {value: '', label: t('Default (Equal)')},
              {value: 'Equal', label: 'Equal'},
              {value: 'Exists', label: 'Exists'},
            ]}
          />
          <ChoiceInput
            aria-label={t('Value')}
            placeholder={t('Value')}
            value={row.value ?? ''}
            disabled={row.operator === 'Exists'}
            choices={catalog?.[row.key ?? ''] ?? []}
            onChange={(v) => set(i, {value: text(v)})}
          />
          <Select
            aria-label={t('Effect')}
            value={row.effect ?? ''}
            onChange={(v) => set(i, {effect: text(v)})}
            options={[
              {value: '', label: t('All effects')},
              {value: 'NoSchedule', label: 'NoSchedule'},
              {value: 'PreferNoSchedule', label: 'PreferNoSchedule'},
              {value: 'NoExecute', label: 'NoExecute'},
            ]}
          />
          <NumberInput
            aria-label={t('Toleration seconds')}
            placeholder={t('Seconds')}
            min={0}
            value={row.tolerationSeconds}
            onChange={(v) => set(i, {tolerationSeconds: v})}
          />
          <IconButton label={t('Remove')} icon="trash" onClick={() => setRows(rows.filter((_, j) => j !== i))} />
        </div>
      ))}
      <div>
        <Button icon="plus" onClick={() => setRows([...rows, {}])}>
          {t('Add toleration')}
        </Button>
      </div>
    </div>
  );
}

/* Taints ------------------------------------------------------------------ */

type TaintRow = {key: string; value: string; effect: Taint['effect']};
const taintRows = (v: Taint[] | undefined): TaintRow[] => (v ?? []).map((x) => ({key: x.key, value: x.value ?? '', effect: x.effect}));
const taintValue = (rows: TaintRow[]): Taint[] =>
  rows.filter((r) => r.key.trim()).map((r) => ({key: r.key.trim(), ...(r.value ? {value: r.value} : {}), effect: r.effect}));

// TaintsEditor edits cluster taints: applications land on a tainted cluster
// only when they tolerate the taint.
export function TaintsEditor({value, onChange, catalog}: {value: Taint[] | undefined; onChange: (value: Taint[]) => void; catalog?: Catalog}) {
  const {t} = useI18n();
  const [rows, setRows] = useRows(value, taintRows, taintValue, onChange);
  const set = (i: number, patch: Partial<TaintRow>) => setRows(rows.map((r, j) => (j === i ? {...r, ...patch} : r)));
  return (
    <div className="editor-rows">
      {rows.map((row, i) => (
        <div className="editor-row editor-row--taint" key={i}>
          <ChoiceInput aria-label={t('Key')} placeholder={t('Key')} value={row.key} choices={Object.keys(catalog ?? {})} onChange={(key) => set(i, {key})} />
          <ChoiceInput aria-label={t('Value')} placeholder={t('Value')} value={row.value} choices={catalog?.[row.key] ?? []} onChange={(v) => set(i, {value: v})} />
          <Select
            aria-label={t('Effect')}
            value={row.effect}
            onChange={(v) => set(i, {effect: v as Taint['effect']})}
            options={[
              {value: 'NoSchedule', label: 'NoSchedule'},
              {value: 'PreferNoSchedule', label: 'PreferNoSchedule'},
              {value: 'NoExecute', label: 'NoExecute'},
            ]}
          />
          <IconButton label={t('Remove')} icon="trash" onClick={() => setRows(rows.filter((_, j) => j !== i))} />
        </div>
      ))}
      <div>
        <Button icon="plus" onClick={() => setRows([...rows, {key: '', value: '', effect: 'NoSchedule'}])}>
          {t('Add taint')}
        </Button>
      </div>
    </div>
  );
}

/* Environment variables --------------------------------------------------- */

type EnvSource = 'value' | 'secret' | 'pod';
type EnvRow = {name: string; source: EnvSource; value: string; secretName: string; key: string; optional?: boolean; pod: PodField};

export const podFields: PodField[] = ['name', 'namespace', 'ip', 'nodeName', 'serviceAccount'];

const envRows = (v: EnvVar[] | undefined): EnvRow[] =>
  (v ?? []).map((e) => ({
    name: e.name,
    source: e.valueFrom?.secret ? 'secret' : e.valueFrom?.pod ? 'pod' : 'value',
    value: e.value ?? '',
    secretName: e.valueFrom?.secret?.name ?? '',
    key: e.valueFrom?.secret?.key ?? '',
    optional: e.valueFrom?.secret?.optional,
    pod: e.valueFrom?.pod ?? 'name',
  }));
const envValue = (rows: EnvRow[]): EnvVar[] =>
  rows.map((r) => {
    switch (r.source) {
      case 'secret':
        return {name: r.name, valueFrom: {secret: {name: r.secretName, key: r.key, ...(r.optional ? {optional: true} : {})}}};
      case 'pod':
        return {name: r.name, valueFrom: {pod: r.pod}};
      default:
        return {name: r.name, value: r.value};
    }
  });

// EnvEditor edits variables whose value is typed in, read from a Secret of
// the member cluster, or read from the running pod.
export function EnvEditor({value, onChange}: {value: EnvVar[] | undefined; onChange: (value: EnvVar[]) => void}) {
  const {t} = useI18n();
  const [rows, setRows] = useRows(value, envRows, envValue, onChange);
  const set = (i: number, patch: Partial<EnvRow>) => setRows(rows.map((r, j) => (j === i ? {...r, ...patch} : r)));
  const podLabels: Record<PodField, string> = {
    name: t('Pod name'),
    namespace: t('Namespace'),
    ip: t('Pod IP'),
    nodeName: t('Node name'),
    serviceAccount: t('Service account'),
  };
  return (
    <div className="editor-rows">
      {rows.map((row, i) => (
        <div className="editor-row editor-row--env" key={i}>
          <Input aria-label={t('Variable name')} placeholder={t('Variable name')} value={row.name} onChange={(e) => set(i, {name: e.target.value})} />
          <Select
            aria-label={t('Source')}
            value={row.source}
            onChange={(source) => set(i, {source: source as EnvSource})}
            options={[
              {value: 'value', label: t('Value')},
              {value: 'secret', label: t('Secret')},
              {value: 'pod', label: t('Pod field')},
            ]}
          />
          {row.source === 'value' && (
            <Input aria-label={t('Value')} placeholder={t('Value')} value={row.value} onChange={(e) => set(i, {value: e.target.value})} />
          )}
          {row.source === 'secret' && (
            <div className="editor-row__pair">
              <Input aria-label={t('Secret')} placeholder={t('Secret')} value={row.secretName} onChange={(e) => set(i, {secretName: e.target.value})} />
              <Input aria-label={t('Secret key')} placeholder={t('Secret key')} value={row.key} onChange={(e) => set(i, {key: e.target.value})} />
            </div>
          )}
          {row.source === 'pod' && (
            <Select
              aria-label={t('Pod field')}
              value={row.pod}
              onChange={(pod) => set(i, {pod: pod as PodField})}
              options={podFields.map((f) => ({value: f, label: podLabels[f]}))}
            />
          )}
          <IconButton label={t('Remove')} icon="trash" onClick={() => setRows(rows.filter((_, j) => j !== i))} />
        </div>
      ))}
      <div>
        <Button icon="plus" onClick={() => setRows([...rows, {name: '', source: 'value', value: '', secretName: '', key: '', pod: 'name'}])}>
          {t('Add variable')}
        </Button>
      </div>
    </div>
  );
}

