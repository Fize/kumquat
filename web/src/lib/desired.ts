// Pure helpers for desired-state editing. Forms edit a desired object
// directly; these functions supply defaults, keep kind-specific fields
// consistent, validate, compact and compare.
import type {
  ApplicationDesired,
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
  | 'Add at least one label or expression to select clusters';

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
    (c.env ?? []).forEach((e, j) => {
      const p = `template.containers.${i}.env.${j}`;
      if (!e.name?.trim()) errors.push({path: `${p}.name`, message: 'Required'});
      if (!e.valueFrom?.secretName?.trim()) errors.push({path: `${p}.secretName`, message: 'Required'});
      if (!e.valueFrom?.key?.trim()) errors.push({path: `${p}.key`, message: 'Required'});
    });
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
  (desired.overrides ?? []).forEach((o, i) => validateSelector(o.clusterSelector, `overrides.${i}.clusterSelector`, errors));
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

// diff lists leaf-level changes between two JSON values, for the
// "changes since the current version" review shown before an update.
export function diff(before: unknown, after: unknown, path = ''): Change[] {
  const isObject = (v: unknown) => v !== null && typeof v === 'object';
  if (!isObject(before) || !isObject(after) || Array.isArray(before) !== Array.isArray(after)) {
    return JSON.stringify(before) === JSON.stringify(after) ? [] : [{path: path || '(root)', before, after}];
  }
  const keys = new Set([...Object.keys(before as Json), ...Object.keys(after as Json)]);
  const changes: Change[] = [];
  for (const key of [...keys].sort()) {
    const child = Array.isArray(before) ? `${path}[${key}]` : path ? `${path}.${key}` : key;
    changes.push(...diff((before as Json)[key], (after as Json)[key], child));
  }
  return changes;
}

export function parseJsonObject(text: string): Json {
  const value = JSON.parse(text);
  if (!value || typeof value !== 'object' || Array.isArray(value)) throw new Error('A JSON object is required');
  return value;
}
