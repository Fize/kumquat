// Field paths and values of a desired state, in words. Change lists and
// validation messages name fields the way the forms do ("Containers 1 ›
// Image") and show values as text, never as JSON.
import {Fragment} from 'react';
import {useI18n, type MessageKey, type Translate} from '../../i18n';

const fieldLabels: Record<string, MessageKey> = {
  activeService: 'Active service',
  apiServer: 'API server',
  apiVersion: 'API version',
  approvedStep: 'Approved step',
  args: 'Arguments',
  backoffLimit: 'Backoff limit',
  blueGreen: 'Blue-green',
  canary: 'Canary',
  clusterAffinity: 'Cluster affinity',
  clusterMatchLabels: 'Cluster labels',
  clusterOrder: 'Cluster order',
  clusterSelector: 'Cluster selector',
  clusterTolerations: 'Cluster tolerations',
  clusters: 'Clusters',
  command: 'Command',
  completions: 'Completions',
  configs: 'Configs',
  containers: 'Containers',
  control: 'Control',
  data: 'Content',
  binaryData: 'Content',
  default: 'Default limit',
  defaultRequest: 'Default request',
  durationSeconds: 'Duration (seconds)',
  effect: 'Effect',
  env: 'Environment variables',
  failedJobsHistoryLimit: 'Failed jobs to keep',
  image: 'Image',
  jobAttributes: 'Job settings',
  key: 'Key',
  kind: 'Kind',
  labels: 'Labels',
  limitRange: 'Limit range',
  limits: 'Limits',
  manual: 'Manual',
  matchExpressions: 'Match expressions',
  matchLabels: 'Labels',
  max: 'Maximum',
  maxLimitRequestRatio: 'Max limit/request ratio',
  maxUnavailable: 'Maximum unavailable',
  min: 'Minimum',
  minAvailable: 'Minimum available',
  mode: 'Mode',
  name: 'Name',
  namespace: 'Namespace',
  operator: 'Operator',
  overrides: 'Per-cluster overrides',
  path: 'Directory',
  pod: 'Pod field',
  parallelism: 'Parallelism',
  pause: 'Pause',
  paused: 'Paused',
  preference: 'Preference',
  preferred: 'Preferred rules',
  previewService: 'Preview service',
  promotionPolicy: 'Promotion',
  provider: 'Provider',
  quota: 'Quota',
  replicas: 'Replicas',
  requests: 'Requests',
  required: 'Required',
  resiliency: 'Resiliency',
  resourceConstraints: 'Resource constraints',
  resources: 'Resources',
  restartedAt: 'Restarted at',
  rolloutStrategy: 'Rollout strategy',
  scaleDownDelaySeconds: 'Scale down old version after (s)',
  schedule: 'Schedule',
  secret: 'Secret',
  secrets: 'Secret mounts',
  selector: 'Selector',
  steps: 'Canary steps',
  successfulJobsHistoryLimit: 'Successful jobs to keep',
  suspend: 'Suspend',
  taints: 'Taints',
  template: 'Template',
  tolerationSeconds: 'Toleration seconds',
  ttlSecondsAfterFinished: 'TTL after finished (s)',
  type: 'Type',
  value: 'Value',
  valueFrom: 'Source',
  values: 'Values',
  weight: 'Weight',
  workload: 'Workload',
};

// Children of these fields are keys the user chose (label keys, resource
// names), shown as written rather than looked up.
const userKeyed = new Set(['data', 'binaryData', 'labels', 'matchLabels', 'clusterMatchLabels', 'hard', 'requests', 'limits', 'default', 'defaultRequest', 'max', 'min', 'maxLimitRequestRatio', 'quota', 'providerConfig']);
// The kind wrapper of a desired state ("application.replicas") adds nothing.
const wrappers = new Set(['application', 'workspace', 'cluster']);

interface Segment {
  text: string;
  raw: boolean;
}

// fieldSegments accepts both "template.containers[0].image" (diffs) and
// "template.containers.0.image" (validation errors).
export function fieldSegments(path: string, t: Translate): Segment[] {
  const parts = path.replace(/\[(\d+)\]/g, '.$1').split('.').filter(Boolean);
  const out: Segment[] = [];
  parts.forEach((part, i) => {
    const parent = parts[i - 1];
    if (i === 0 && wrappers.has(part) && parts.length > 1) return;
    if (/^\d+$/.test(part) && out.length && parent !== undefined && !userKeyed.has(parent)) {
      const last = out[out.length - 1];
      out[out.length - 1] = {text: `${last.text} ${Number(part) + 1}`, raw: last.raw};
      return;
    }
    const label = parent !== undefined && userKeyed.has(parent) ? undefined : fieldLabels[part];
    out.push(label ? {text: t(label), raw: false} : {text: part, raw: true});
  });
  return out;
}

export function FieldPath({path}: {path: string}) {
  const {t} = useI18n();
  const segments = fieldSegments(path, t);
  if (!segments.length) return <>{t('Whole configuration')}</>;
  return (
    <>
      {segments.map((s, i) => (
        <Fragment key={i}>
          {i > 0 && ' › '}
          {s.raw ? <span className="mono">{s.text}</span> : s.text}
        </Fragment>
      ))}
    </>
  );
}

export function formatValue(value: unknown, t: Translate): string {
  if (value === undefined || value === null || value === '') return t('Not set');
  if (typeof value === 'boolean') return value ? t('Yes') : t('No');
  if (typeof value === 'number' || typeof value === 'string') return String(value);
  if (Array.isArray(value)) {
    if (!value.length) return t('None');
    return value.every((v) => v === null || typeof v !== 'object') ? value.map((v) => formatValue(v, t)).join(', ') : t('{count} items', {count: value.length});
  }
  const entries = Object.entries(value as Record<string, unknown>);
  if (!entries.length) return t('None');
  return entries.every(([, v]) => v === null || typeof v !== 'object')
    ? entries.map(([k, v]) => `${k}=${formatValue(v, t)}`).join(', ')
    : t('{count} items', {count: entries.length});
}
