import {useEffect, useRef, useState, type ReactNode} from 'react';
import {useI18n} from '../i18n';
import type {EnvVar, Json, LabelSelector, LabelSelectorRequirement, SelectorOperator, Taint, Toleration} from '../api/types';
import {Button, IconButton, Input, NumberInput, Select, Textarea} from './primitives';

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
// are rebuilt only when the value changes from outside (e.g. the JSON tab),
// so in-progress edits such as an empty key are not lost.
function useRows<T, O, R>(value: T, toRows: (v: T) => R[], fromRows: (rows: R[]) => O, onChange: (v: O) => void) {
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
}: {
  value: Record<string, string> | undefined;
  onChange: (value: Record<string, string>) => void;
  keyLabel?: string;
  valueLabel?: string;
  addLabel?: string;
  disabled?: boolean;
}) {
  const {t} = useI18n();
  const [rows, setRows] = useRows(value, kvRows, kvValue, onChange);
  const set = (i: number, patch: Partial<KV>) => setRows(rows.map((r, j) => (j === i ? {...r, ...patch} : r)));
  return (
    <div className="editor-rows">
      {rows.map((row, i) => (
        <div className="editor-row" key={i}>
          <Input
            aria-label={keyLabel ?? t('Key')}
            placeholder={keyLabel ?? t('Key')}
            value={row.key}
            disabled={disabled}
            onChange={(e) => set(i, {key: e.target.value})}
          />
          <Input
            aria-label={valueLabel ?? t('Value')}
            placeholder={valueLabel ?? t('Value')}
            value={row.value}
            disabled={disabled}
            onChange={(e) => set(i, {value: e.target.value})}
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
}: {
  value: string[] | undefined;
  onChange: (value: string[]) => void;
  itemLabel: string;
  addLabel: string;
}) {
  const {t} = useI18n();
  const [rows, setRows] = useRows(value, listRows, listValue, onChange);
  return (
    <div className="editor-rows">
      {rows.map((row, i) => (
        <div className="editor-row editor-row--single" key={i}>
          <Input
            aria-label={`${itemLabel} ${i + 1}`}
            value={row}
            onChange={(e) => setRows(rows.map((r, j) => (j === i ? e.target.value : r)))}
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

const operators: SelectorOperator[] = ['In', 'NotIn', 'Exists', 'DoesNotExist'];
type ExprRow = {key: string; operator: SelectorOperator; values: string};
const exprRows = (v: LabelSelectorRequirement[] | undefined): ExprRow[] =>
  (v ?? []).map((e) => ({key: e.key, operator: e.operator, values: (e.values ?? []).join(', ')}));
const exprValue = (rows: ExprRow[]): LabelSelectorRequirement[] =>
  rows.map((r) => {
    const values = r.values.split(',').map((s) => s.trim()).filter(Boolean);
    return r.operator === 'Exists' || r.operator === 'DoesNotExist' || values.length === 0
      ? {key: r.key.trim(), operator: r.operator}
      : {key: r.key.trim(), operator: r.operator, values};
  });

export function ExpressionsEditor({
  value,
  onChange,
}: {
  value: LabelSelectorRequirement[] | undefined;
  onChange: (value: LabelSelectorRequirement[]) => void;
}) {
  const {t} = useI18n();
  const [rows, setRows] = useRows(value, exprRows, exprValue, onChange);
  const set = (i: number, patch: Partial<ExprRow>) => setRows(rows.map((r, j) => (j === i ? {...r, ...patch} : r)));
  return (
    <div className="editor-rows">
      {rows.map((row, i) => {
        const noValues = row.operator === 'Exists' || row.operator === 'DoesNotExist';
        return (
          <div className="editor-row editor-row--3" key={i}>
            <Input aria-label={t('Key')} placeholder={t('Key')} value={row.key} onChange={(e) => set(i, {key: e.target.value})} />
            <Select
              aria-label={t('Operator')}
              value={row.operator}
              onChange={(v) => set(i, {operator: v as SelectorOperator})}
              options={operators.map((o) => ({value: o, label: o}))}
            />
            <Input
              aria-label={t('Values (comma separated)')}
              placeholder={noValues ? '—' : t('Values (comma separated)')}
              value={noValues ? '' : row.values}
              disabled={noValues}
              onChange={(e) => set(i, {values: e.target.value})}
            />
            <IconButton label={t('Remove')} icon="trash" onClick={() => setRows(rows.filter((_, j) => j !== i))} />
          </div>
        );
      })}
      <div>
        <Button icon="plus" onClick={() => setRows([...rows, {key: '', operator: 'In', values: ''}])}>
          {t('Add expression')}
        </Button>
      </div>
    </div>
  );
}

export function SelectorEditor({value, onChange}: {value: LabelSelector | undefined; onChange: (value: LabelSelector) => void}) {
  const {t} = useI18n();
  const current = value ?? {};
  return (
    <div className="stack stack--s">
      <Fieldset legend={t('Match labels')}>
        <KeyValueEditor
          value={current.matchLabels}
          onChange={(matchLabels) => onChange({...current, matchLabels})}
          addLabel={t('Add label')}
        />
      </Fieldset>
      <Fieldset legend={t('Match expressions')}>
        <ExpressionsEditor
          value={current.matchExpressions}
          onChange={(matchExpressions) => onChange({...current, matchExpressions})}
        />
      </Fieldset>
    </div>
  );
}

/* Tolerations ------------------------------------------------------------- */

const tolRows = (v: Toleration[] | undefined) => (v ?? []).map((x) => ({...x}));
const tolValue = (rows: Toleration[]) => rows;

export function TolerationsEditor({value, onChange}: {value: Toleration[] | undefined; onChange: (value: Toleration[]) => void}) {
  const {t} = useI18n();
  const [rows, setRows] = useRows(value, tolRows, tolValue, onChange);
  const set = (i: number, patch: Partial<Toleration>) => setRows(rows.map((r, j) => (j === i ? {...r, ...patch} : r)));
  const text = (v: string) => (v === '' ? undefined : v);
  return (
    <div className="editor-rows">
      {rows.map((row, i) => (
        <div className="editor-row editor-row--toleration" key={i}>
          <Input aria-label={t('Key')} placeholder={t('Key')} value={row.key ?? ''} onChange={(e) => set(i, {key: text(e.target.value)})} />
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
          <Input
            aria-label={t('Value')}
            placeholder={t('Value')}
            value={row.value ?? ''}
            disabled={row.operator === 'Exists'}
            onChange={(e) => set(i, {value: text(e.target.value)})}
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
export function TaintsEditor({value, onChange}: {value: Taint[] | undefined; onChange: (value: Taint[]) => void}) {
  const {t} = useI18n();
  const [rows, setRows] = useRows(value, taintRows, taintValue, onChange);
  const set = (i: number, patch: Partial<TaintRow>) => setRows(rows.map((r, j) => (j === i ? {...r, ...patch} : r)));
  return (
    <div className="editor-rows">
      {rows.map((row, i) => (
        <div className="editor-row editor-row--taint" key={i}>
          <Input aria-label={t('Key')} placeholder={t('Key')} value={row.key} onChange={(e) => set(i, {key: e.target.value})} />
          <Input aria-label={t('Value')} placeholder={t('Value')} value={row.value} onChange={(e) => set(i, {value: e.target.value})} />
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

/* Secret-referenced environment variables -------------------------------- */

const envRows = (v: EnvVar[] | undefined) =>
  (v ?? []).map((e) => ({name: e.name, secretName: e.valueFrom?.secretName ?? '', key: e.valueFrom?.key ?? '', optional: e.valueFrom?.optional}));
type EnvRow = ReturnType<typeof envRows>[number];
const envValue = (rows: EnvRow[]): EnvVar[] =>
  rows.map((r) => ({
    name: r.name,
    valueFrom: {secretName: r.secretName, key: r.key, ...(r.optional ? {optional: true} : {})},
  }));

export function EnvEditor({value, onChange}: {value: EnvVar[] | undefined; onChange: (value: EnvVar[]) => void}) {
  const {t} = useI18n();
  const [rows, setRows] = useRows(value, envRows, envValue, onChange);
  const set = (i: number, patch: Partial<EnvRow>) => setRows(rows.map((r, j) => (j === i ? {...r, ...patch} : r)));
  return (
    <div className="editor-rows">
      {rows.map((row, i) => (
        <div className="editor-row editor-row--3" key={i}>
          <Input aria-label={t('Variable name')} placeholder={t('Variable name')} value={row.name} onChange={(e) => set(i, {name: e.target.value})} />
          <Input aria-label={t('Secret')} placeholder={t('Secret')} value={row.secretName} onChange={(e) => set(i, {secretName: e.target.value})} />
          <Input aria-label={t('Secret key')} placeholder={t('Secret key')} value={row.key} onChange={(e) => set(i, {key: e.target.value})} />
          <IconButton label={t('Remove')} icon="trash" onClick={() => setRows(rows.filter((_, j) => j !== i))} />
        </div>
      ))}
      <div>
        <Button icon="key" onClick={() => setRows([...rows, {name: '', secretName: '', key: '', optional: undefined}])}>
          {t('Add secret reference')}
        </Button>
      </div>
    </div>
  );
}

/* JSON sub-editor --------------------------------------------------------- */

// JsonObjectEditor edits a free-form object field (schema `type: object`).
// The value is only emitted when the text parses to an object.
export function JsonObjectEditor({
  value,
  onChange,
  onValidity,
  rows = 6,
  label,
}: {
  value: Json | undefined;
  onChange: (value: Json | undefined) => void;
  onValidity?: (valid: boolean) => void;
  rows?: number;
  label: string;
}) {
  const {t} = useI18n();
  const format = (v: Json | undefined) => (v && Object.keys(v).length ? JSON.stringify(v, null, 2) : '');
  const [text, setText] = useState(() => format(value));
  const [error, setError] = useState('');
  const emitted = useRef(JSON.stringify(value ?? null));
  useEffect(() => {
    const incoming = JSON.stringify(value ?? null);
    if (incoming !== emitted.current) {
      emitted.current = incoming;
      setText(format(value));
      setError('');
    }
  }, [value]);
  const edit = (next: string) => {
    setText(next);
    if (!next.trim()) {
      setError('');
      onValidity?.(true);
      emitted.current = 'null';
      onChange(undefined);
      return;
    }
    try {
      const parsed = JSON.parse(next);
      if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) throw new Error();
      setError('');
      onValidity?.(true);
      emitted.current = JSON.stringify(parsed);
      onChange(parsed);
    } catch {
      setError(t('Enter a JSON object.'));
      onValidity?.(false);
    }
  };
  return (
    <div className="field">
      <Textarea code aria-label={label} rows={rows} value={text} onChange={(e) => edit(e.target.value)} aria-invalid={!!error || undefined} spellCheck={false} />
      {error && (
        <span className="field__error" role="alert">
          {error}
        </span>
      )}
    </div>
  );
}
