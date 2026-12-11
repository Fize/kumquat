// Pure helpers for desired-state editing. Forms edit a desired object
// directly; these functions supply defaults, keep kind-specific fields
// consistent, validate, compact and compare.
import type {
  AppConfig,
  ApplicationDesired,
  ClusterAffinity,
  ClusterSelectorRequirement,
  EnvVar,
  Json,
  LabelSelector,
  LabelSelectorRequirement,
  WorkloadKind,
  WorkspaceDesired,
} from '../api/types';

export const workloadKinds: WorkloadKind[] = ['Deployment', 'StatefulSet', 'DaemonSet', 'ReplicaSet', 'Job', 'CronJob'];

export const kindTraits = (kind: WorkloadKind) => ({
  replicas: kind === 'Deployment' || kind === 'StatefulSet' || kind === 'ReplicaSet',
  schedule: kind === 'CronJob',
  job: kind === 'Job' || kind === 'CronJob',
  apiVersion: kind === 'Job' || kind === 'CronJob' ? 'batch/v1' : 'apps/v1',
});

export function clone<T>(value: T): T {
  return value === undefined ? value : JSON.parse(JSON.stringify(value));
}

export function defaultApplication(): ApplicationDesired {
  return {
    workload: {apiVersion: 'apps/v1', kind: 'Deployment'},
    replicas: 1,
    template: {containers: [{name: 'app', image: ''}]},
  };
}

export function defaultWorkspace(): WorkspaceDesired {
  return {namespace: '', clusterMatchLabels: {}};
}

// setWorkloadKind switches the workload kind and drops fields the new kind
// does not accept, so a submitted desired state never mixes kinds.
export function setWorkloadKind(desired: ApplicationDesired, kind: WorkloadKind): ApplicationDesired {
  const next = clone(desired);
  const traits = kindTraits(kind);
  next.workload = {kind, apiVersion: traits.apiVersion};
  if (!traits.replicas) delete next.replicas;
  else if (next.replicas === undefined) next.replicas = 1;
  if (!traits.schedule) {
    delete next.schedule;
    delete next.suspend;
  }
  if (!traits.job) delete next.jobAttributes;
  return next;
}

export interface FieldError {
  path: string;
  message: ValidationMessage;
}

export type ValidationMessage =
  | 'Required'
  | 'Must be a non-negative integer'
  | 'At least one container is required'
  | 'Container names must be unique'
  | 'Must be an integer or a percentage'
  | 'Values are required for In and NotIn'
  | 'Values must be empty for Exists and DoesNotExist'
  | 'Add at least one label or expression to select clusters'
  | 'Set the Secret and its key'
  | 'Must be a valid variable name'
  | 'Reserved for the platform'
  | 'Variable names must be unique'
  | 'Lowercase letters, digits and hyphens, at most 40'
  | 'Config names must be unique'
  | 'Must be an absolute path'
  | 'Must be an octal permission such as 0644'
  | 'Must be a valid file name';

// The Engine injects KUMQUAT_CLUSTER and keeps the prefix for itself.
const reservedEnvPrefix = 'KUMQUAT_';
const envNamePattern = /^[-._a-zA-Z][-._a-zA-Z0-9]*$/;
const configNamePattern = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;
const fileNamePattern = /^[-._a-zA-Z0-9]+$/;
const modePattern = /^0?[0-7]{3}$/;

// configDir is the directory a file config's files land in.
export function configDir(c: Pick<AppConfig, 'name' | 'path'>): string {
  return c.path || `/etc/kumquat/${c.name || '<name>'}`;
}

function validateEnvList(env: EnvVar[] | undefined, path: string, errors: FieldError[]) {
  const seen = new Set<string>();
  (env ?? []).forEach((e, j) => {
    const p = `${path}.${j}`;
    if (!e.name?.trim()) errors.push({path: `${p}.name`, message: 'Required'});
    else if (!envNamePattern.test(e.name)) errors.push({path: `${p}.name`, message: 'Must be a valid variable name'});
    else if (e.name.startsWith(reservedEnvPrefix)) errors.push({path: `${p}.name`, message: 'Reserved for the platform'});
    else if (seen.has(e.name)) errors.push({path: `${p}.name`, message: 'Variable names must be unique'});
    seen.add(e.name);
    const secret = e.valueFrom?.secret;
    if (secret && (!secret.name?.trim() || !secret.key?.trim())) errors.push({path: `${p}.valueFrom`, message: 'Set the Secret and its key'});
  });
}

function validateDataKeys(data: Record<string, string> | undefined, type: AppConfig['type'], path: string, errors: FieldError[]) {
  for (const key of Object.keys(data ?? {})) {
    if (type === 'env') {
      if (!envNamePattern.test(key)) errors.push({path, message: 'Must be a valid variable name'});
      else if (key.startsWith(reservedEnvPrefix)) errors.push({path, message: 'Reserved for the platform'});
    } else if (!fileNamePattern.test(key)) {
      errors.push({path, message: 'Must be a valid file name'});
    }
  }
}

const isMountDir = (p: string) => p.startsWith('/') && p !== '/' && !p.endsWith('/') && !p.split('/').includes('..');

function validateConfigs(desired: ApplicationDesired, errors: FieldError[]) {
  const names = new Set<string>();
  (desired.configs ?? []).forEach((c, i) => {
    const p = `configs.${i}`;
    if (!c.name?.trim()) errors.push({path: `${p}.name`, message: 'Required'});
    else if (!configNamePattern.test(c.name) || c.name.length > 40) errors.push({path: `${p}.name`, message: 'Lowercase letters, digits and hyphens, at most 40'});
    else if (names.has(c.name)) errors.push({path: `${p}.name`, message: 'Config names must be unique'});
    names.add(c.name);
    if (c.path && !isMountDir(c.path)) errors.push({path: `${p}.path`, message: 'Must be an absolute path'});
    if (c.mode && !modePattern.test(c.mode)) errors.push({path: `${p}.mode`, message: 'Must be an octal permission such as 0644'});
    validateDataKeys(c.data, c.type, `${p}.data`, errors);
  });
  (desired.secrets ?? []).forEach((s, i) => {
    const p = `secrets.${i}`;
    if (!s.name?.trim()) errors.push({path: `${p}.name`, message: 'Required'});
    if (!s.path?.trim()) errors.push({path: `${p}.path`, message: 'Required'});
    else if (!isMountDir(s.path)) errors.push({path: `${p}.path`, message: 'Must be an absolute path'});
    if (s.mode && !modePattern.test(s.mode)) errors.push({path: `${p}.mode`, message: 'Must be an octal permission such as 0644'});
  });
}

const isNonNegativeInt = (v: unknown) => Number.isInteger(v) && (v as number) >= 0;
const isIntOrPercent = (v: unknown) =>
  v === undefined || isNonNegativeInt(v) || (typeof v === 'string' && /^\d+%$/.test(v));

function validateSelector(selector: LabelSelector | undefined, path: string, errors: FieldError[]) {
  (selector?.matchExpressions ?? []).forEach((expr, i) => validateRequirement(expr, `${path}.matchExpressions.${i}`, errors));
  Object.keys(selector?.matchLabels ?? {}).forEach((key) => {
    if (!key.trim()) errors.push({path: `${path}.matchLabels`, message: 'Required'});
  });
}

function validateRequirement(expr: LabelSelectorRequirement, path: string, errors: FieldError[]) {
  if (!expr.key?.trim()) errors.push({path: `${path}.key`, message: 'Required'});
  const values = expr.values ?? [];
  if ((expr.operator === 'In' || expr.operator === 'NotIn') && values.length === 0) {
    errors.push({path: `${path}.values`, message: 'Values are required for In and NotIn'});
  }
  if ((expr.operator === 'Exists' || expr.operator === 'DoesNotExist') && values.length > 0) {
    errors.push({path: `${path}.values`, message: 'Values must be empty for Exists and DoesNotExist'});
  }
}

export function validateApplication(desired: ApplicationDesired): FieldError[] {
  const errors: FieldError[] = [];
  const traits = kindTraits(desired.workload.kind);
  const containers = desired.template?.containers ?? [];
  if (containers.length === 0) errors.push({path: 'template.containers', message: 'At least one container is required'});
  const names = new Set<string>();
  containers.forEach((c, i) => {
    if (!c.name?.trim()) errors.push({path: `template.containers.${i}.name`, message: 'Required'});
    else if (names.has(c.name)) errors.push({path: `template.containers.${i}.name`, message: 'Container names must be unique'});
    names.add(c.name);
    if (!c.image?.trim()) errors.push({path: `template.containers.${i}.image`, message: 'Required'});
    validateEnvList(c.env, `template.containers.${i}.env`, errors);
  });
  if (traits.replicas && !isNonNegativeInt(desired.replicas)) {
    errors.push({path: 'replicas', message: 'Must be a non-negative integer'});
  }
  if (traits.schedule && !desired.schedule?.trim()) errors.push({path: 'schedule', message: 'Required'});
  Object.entries(desired.jobAttributes ?? {}).forEach(([key, value]) => {
    if (value !== undefined && !isNonNegativeInt(value)) {
      errors.push({path: `jobAttributes.${key}`, message: 'Must be a non-negative integer'});
    }
  });
  if (!isIntOrPercent(desired.resiliency?.minAvailable)) {
    errors.push({path: 'resiliency.minAvailable', message: 'Must be an integer or a percentage'});
  }
  if (!isIntOrPercent(desired.resiliency?.maxUnavailable)) {
    errors.push({path: 'resiliency.maxUnavailable', message: 'Must be an integer or a percentage'});
  }
  validateSelector(desired.selector, 'selector', errors);
  (desired.overrides ?? []).forEach((o, i) => {
    validateSelector(o.clusterSelector, `overrides.${i}.clusterSelector`, errors);
    (o.containers ?? []).forEach((c, j) => validateEnvList(c.env, `overrides.${i}.containers.${j}.env`, errors));
    (o.configs ?? []).forEach((c, j) => {
      const base = desired.configs?.find((x) => x.name === c.name);
      if (base) validateDataKeys(c.data, base.type, `overrides.${i}.configs.${j}.data`, errors);
    });
  });
  validateConfigs(desired, errors);
  return errors;
}

export function validateWorkspace(desired: WorkspaceDesired): FieldError[] {
  const errors: FieldError[] = [];
  if (!desired.namespace?.trim()) errors.push({path: 'namespace', message: 'Required'});
  validateSelector(desired.clusterSelector, 'clusterSelector', errors);
  if (!effectiveSelector(desired)) {
    errors.push({path: 'clusterSelector', message: 'Add at least one label or expression to select clusters'});
  }
  return errors;
}

// The workspace adapter prefers clusterSelector whenever it is present;
// clusterMatchLabels is the shorthand form. An empty selector reaches the
// engine as nil, which matches no cluster, so it is reported as null.
export function effectiveSelector(desired: WorkspaceDesired): LabelSelector | null {
  const selector = desired.clusterSelector ?? {matchLabels: desired.clusterMatchLabels ?? {}};
  const empty = Object.keys(selector.matchLabels ?? {}).length === 0 && (selector.matchExpressions ?? []).length === 0;
  return empty ? null : selector;
}

// selectorMatches follows Kubernetes semantics; a null selector matches
// nothing.
export function selectorMatches(selector: LabelSelector | null | undefined, labels: Record<string, string> = {}): boolean {
  if (!selector) return false;
  for (const [key, value] of Object.entries(selector.matchLabels ?? {})) {
    if (labels[key] !== value) return false;
  }
  for (const expr of selector.matchExpressions ?? []) {
    const has = Object.prototype.hasOwnProperty.call(labels, expr.key);
    const values = expr.values ?? [];
    switch (expr.operator) {
      case 'In':
        if (!has || !values.includes(labels[expr.key])) return false;
        break;
      case 'NotIn':
        if (has && values.includes(labels[expr.key])) return false;
        break;
      case 'Exists':
        if (!has) return false;
        break;
      case 'DoesNotExist':
        if (has) return false;
        break;
    }
  }
  return true;
}

// requirementMatches follows Kubernetes node-selector semantics, which
// cluster affinity reuses for cluster labels (Gt and Lt compare integers).
export function requirementMatches(expr: ClusterSelectorRequirement, labels: Record<string, string> = {}): boolean {
  const has = Object.prototype.hasOwnProperty.call(labels, expr.key);
  const values = expr.values ?? [];
  switch (expr.operator) {
    case 'In':
      return has && values.includes(labels[expr.key]);
    case 'NotIn':
      return !has || !values.includes(labels[expr.key]);
    case 'Exists':
      return has;
    case 'DoesNotExist':
      return !has;
    case 'Gt':
    case 'Lt': {
      const label = Number.parseInt(labels[expr.key] ?? '', 10);
      const bound = Number.parseInt(values[0] ?? '', 10);
      if (!has || Number.isNaN(label) || Number.isNaN(bound)) return false;
      return expr.operator === 'Gt' ? label > bound : label < bound;
    }
  }
  return false;
}

// affinityAdmits reports whether a cluster qualifies under the required
// terms (any term, every expression in it); no required terms admit every
// cluster. score sums the weights of the preferred terms it matches.
export function affinityAdmits(affinity: ClusterAffinity | undefined, labels: Record<string, string> = {}): {admitted: boolean; score: number} {
  const terms = affinity?.required ?? [];
  const admitted = terms.length === 0 || terms.some((term) => term.matchExpressions.every((e) => requirementMatches(e, labels)));
  const score = (affinity?.preferred ?? [])
    .filter((p) => p.preference.matchExpressions.every((e) => requirementMatches(e, labels)))
    .reduce((sum, p) => sum + p.weight, 0);
  return {admitted, score};
}

// A Kubernetes quantity split into its number and unit suffix, for inputs
// that edit the number with a unit picker.
export interface Quantity {
  amount: string;
  unit: string;
}

const quantityPattern = /^([0-9]*\.?[0-9]+)([a-zA-Z]*)$/;

export function parseQuantity(value: string | undefined): Quantity {
  const match = quantityPattern.exec((value ?? '').trim());
  return match ? {amount: match[1], unit: match[2]} : {amount: (value ?? '').trim(), unit: ''};
}

export function formatQuantity(q: Quantity): string | undefined {
  return q.amount.trim() === '' ? undefined : `${q.amount.trim()}${q.unit}`;
}

export function isQuantity(value: string): boolean {
  return quantityPattern.test(value.trim());
}

const unitScale: Record<string, number> = {
  '': 1,
  n: 1e-9,
  u: 1e-6,
  m: 1e-3,
  k: 1e3,
  M: 1e6,
  G: 1e9,
  T: 1e12,
  P: 1e15,
  Ki: 2 ** 10,
  Mi: 2 ** 20,
  Gi: 2 ** 30,
  Ti: 2 ** 40,
  Pi: 2 ** 50,
};

// quantityValue converts a quantity to its base unit (cores, bytes, count)
// so usage can be compared with a limit; NaN when it cannot be read.
export function quantityValue(value: string | undefined): number {
  const q = parseQuantity(value);
  const scale = unitScale[q.unit];
  return scale === undefined || q.amount === '' ? NaN : Number(q.amount) * scale;
}

// NEARLY_FULL is the share of a quota or of allocatable capacity from which
// the console warns: meters turn amber and the workbench lists it.
export const NEARLY_FULL = 0.85;

// nearlyFull returns the resources at or above NEARLY_FULL, fullest first.
export function nearlyFull(items: {name: string; used: string | undefined; hard: string | undefined}[]): {name: string; ratio: number}[] {
  return items
    .map((i) => ({name: i.name, ratio: usageRatio(i.used, i.hard)}))
    .filter((i): i is {name: string; ratio: number} => i.ratio !== null && i.ratio >= NEARLY_FULL)
    .sort((a, b) => b.ratio - a.ratio);
}

// quotaNearlyFull lists a workspace's quotas at or above NEARLY_FULL on any
// cluster, named "<cluster> <resource>", fullest first.
export function quotaNearlyFull(quota: {cluster: string; hard?: Record<string, string>; used?: Record<string, string>}[] | undefined): {name: string; ratio: number}[] {
  return (quota ?? [])
    .flatMap((q) => nearlyFull(Object.entries(q.hard ?? {}).map(([name, hard]) => ({name, used: q.used?.[name], hard}))).map((i) => ({...i, name: `${q.cluster} ${i.name}`})))
    .sort((a, b) => b.ratio - a.ratio);
}

// usageRatio is used / hard between 0 and 1, or null when either is unknown.
export function usageRatio(used: string | undefined, hard: string | undefined): number | null {
  const u = quantityValue(used ?? '0');
  const h = quantityValue(hard);
  if (!Number.isFinite(u) || !Number.isFinite(h) || h <= 0) return null;
  return Math.min(1, u / h);
}

// compact removes undefined values, empty strings in optional positions,
// empty arrays and empty objects, so optional sections the user left blank
// are omitted from the request rather than sent as empty values.
export function compact<T>(value: T): T {
  if (Array.isArray(value)) {
    return value.map((item) => compact(item)) as T;
  }
  if (value && typeof value === 'object') {
    const out: Json = {};
    for (const [key, raw] of Object.entries(value as Json)) {
      const item = compact(raw);
      if (item === undefined) continue;
      if (Array.isArray(item) && item.length === 0) continue;
      if (item && typeof item === 'object' && !Array.isArray(item) && Object.keys(item).length === 0) continue;
      out[key] = item;
    }
    return out as T;
  }
  return value;
}

export interface Change {
  path: string;
  before: unknown;
  after: unknown;
}

// diff lists leaf-level changes between two desired states, for the
// "changes since the current version" review shown before an update. A
// section added or removed as a whole is listed field by field, so every
// change names a single value.
export function diff(before: unknown, after: unknown, path = ''): Change[] {
  const isObject = (v: unknown): v is Json => v !== null && typeof v === 'object';
  const absent = (v: unknown) => v === undefined || v === null;
  const nested = isObject(before) && isObject(after) && Array.isArray(before) === Array.isArray(after);
  const expand = (isObject(before) && absent(after)) || (absent(before) && isObject(after));
  if (!nested && !expand) {
    return JSON.stringify(before) === JSON.stringify(after) ? [] : [{path, before, after}];
  }
  const b = isObject(before) ? before : undefined;
  const a = isObject(after) ? after : undefined;
  const list = Array.isArray(b ?? a);
  const keys = new Set([...Object.keys(b ?? {}), ...Object.keys(a ?? {})]);
  const changes: Change[] = [];
  for (const key of [...keys].sort()) {
    const child = list ? `${path}[${key}]` : path ? `${path}.${key}` : key;
    changes.push(...diff(b?.[key], a?.[key], child));
  }
  return changes;
}

// Catalog of known keys and the values seen for each, gathered from label
// maps or taints, to offer them in the editors instead of typing.
export type Catalog = Record<string, string[]>;

export function catalogOf(entries: Iterable<[string, string | undefined]>): Catalog {
  const out: Record<string, Set<string>> = {};
  for (const [key, value] of entries) {
    if (!key) continue;
    out[key] ??= new Set();
    if (value) out[key].add(value);
  }
  return Object.fromEntries(Object.keys(out).sort().map((k) => [k, [...out[k]].sort()]));
}

export function labelCatalog(maps: (Record<string, string> | undefined)[]): Catalog {
  return catalogOf(maps.flatMap((m) => Object.entries(m ?? {})));
}

export function taintCatalog(taints: ({key: string; value?: string} | undefined)[]): Catalog {
  return catalogOf(taints.flatMap((x) => (x ? [[x.key, x.value] as [string, string | undefined]] : [])));
}
