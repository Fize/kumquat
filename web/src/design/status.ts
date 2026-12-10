// One mapping table for every status shown in the console. Resources show
// the one phase the API derives (ResourceStatus); the other tables are for
// the per-dimension details behind it.
import type {MessageKey} from '../i18n';
import type {IconName} from './Icon';

export type Tone = 'success' | 'warning' | 'danger' | 'info' | 'neutral' | 'brand';

export interface StatusStyle {
  tone: Tone;
  icon: IconName;
  // null: the value is not in the table; render it verbatim.
  label: MessageKey | null;
}

const sync: Record<string, StatusStyle> = {
  pending: {tone: 'info', icon: 'clock', label: 'Pending'},
  retrying: {tone: 'warning', icon: 'refresh', label: 'Retrying'},
  synced: {tone: 'success', icon: 'success', label: 'Synced'},
  failed: {tone: 'danger', icon: 'error', label: 'Failed'},
  deleting: {tone: 'warning', icon: 'trash', label: 'Deleting'},
  stale: {tone: 'warning', icon: 'warning', label: 'Stale'},
};

const health: Record<string, StatusStyle> = {
  Healthy: {tone: 'success', icon: 'success', label: 'Healthy'},
  Ready: {tone: 'success', icon: 'success', label: 'Ready'},
  Progressing: {tone: 'info', icon: 'clock', label: 'Progressing'},
  Degraded: {tone: 'warning', icon: 'warning', label: 'Degraded'},
  Unhealthy: {tone: 'danger', icon: 'error', label: 'Unhealthy'},
  Failed: {tone: 'danger', icon: 'error', label: 'Failed'},
  Unknown: {tone: 'neutral', icon: 'info', label: 'Unknown'},
  Scheduled: {tone: 'success', icon: 'success', label: 'Scheduled'},
  Pending: {tone: 'info', icon: 'clock', label: 'Pending'},
  Unschedulable: {tone: 'danger', icon: 'error', label: 'Unschedulable'},
  Scheduling: {tone: 'info', icon: 'clock', label: 'Scheduling'},
  Descheduling: {tone: 'warning', icon: 'refresh', label: 'Descheduling'},
  Succeeded: {tone: 'success', icon: 'success', label: 'Succeeded'},
  Suspended: {tone: 'neutral', icon: 'pause', label: 'Suspended'},
};

// phase is the API's ResourceStatus.phase, the main status of every
// workspace, application and cluster.
const phase: Record<string, StatusStyle> = {
  Ready: {tone: 'success', icon: 'success', label: 'Ready'},
  Healthy: {tone: 'success', icon: 'success', label: 'Healthy'},
  Progressing: {tone: 'info', icon: 'clock', label: 'Progressing'},
  Connecting: {tone: 'info', icon: 'clock', label: 'Connecting'},
  Adopting: {tone: 'info', icon: 'clock', label: 'Adopting'},
  AwaitingAdoption: {tone: 'brand', icon: 'adopt', label: 'Awaiting adoption'},
  Paused: {tone: 'warning', icon: 'pause', label: 'Paused'},
  Suspended: {tone: 'neutral', icon: 'pause', label: 'Suspended'},
  Degraded: {tone: 'warning', icon: 'warning', label: 'Degraded'},
  Stale: {tone: 'warning', icon: 'warning', label: 'Stale'},
  Deleting: {tone: 'warning', icon: 'trash', label: 'Deleting'},
  PartiallyFailed: {tone: 'danger', icon: 'error', label: 'Partially failed'},
  Unschedulable: {tone: 'danger', icon: 'error', label: 'Unschedulable'},
  Offline: {tone: 'danger', icon: 'error', label: 'Offline'},
  Rejected: {tone: 'danger', icon: 'error', label: 'Rejected'},
  Failed: {tone: 'danger', icon: 'error', label: 'Failed'},
  Unsupported: {tone: 'danger', icon: 'error', label: 'Unsupported'},
  Unknown: {tone: 'neutral', icon: 'info', label: 'Unknown'},
};

// Phases that need someone to act; the overview and the "Needs attention"
// filters list them.
export const attentionPhases = ['AwaitingAdoption', 'Failed', 'Unschedulable', 'Degraded', 'Offline', 'Rejected', 'PartiallyFailed', 'Stale', 'Unsupported'];

const operation: Record<string, StatusStyle> = {
  pending: {tone: 'info', icon: 'clock', label: 'Pending'},
  running: {tone: 'info', icon: 'refresh', label: 'Running'},
  retrying: {tone: 'warning', icon: 'refresh', label: 'Retrying'},
  succeeded: {tone: 'success', icon: 'success', label: 'Succeeded'},
  failed: {tone: 'danger', icon: 'error', label: 'Failed'},
};

const cluster: Record<string, StatusStyle> = {
  Ready: {tone: 'success', icon: 'success', label: 'Ready'},
  Offline: {tone: 'danger', icon: 'error', label: 'Offline'},
  Pending: {tone: 'info', icon: 'clock', label: 'Pending'},
  Rejected: {tone: 'danger', icon: 'error', label: 'Rejected'},
};

const addon: Record<string, StatusStyle> = {
  Ready: {tone: 'success', icon: 'success', label: 'Ready'},
  Healthy: {tone: 'success', icon: 'success', label: 'Healthy'},
  Applied: {tone: 'info', icon: 'clock', label: 'Applied'},
  Prepared: {tone: 'info', icon: 'clock', label: 'Prepared'},
  Pending: {tone: 'info', icon: 'clock', label: 'Pending'},
  Degraded: {tone: 'warning', icon: 'warning', label: 'Degraded'},
  Disabled: {tone: 'neutral', icon: 'pause', label: 'Disabled'},
  Failed: {tone: 'danger', icon: 'error', label: 'Failed'},
};

const lifecycle: Record<string, StatusStyle> = {
  discovered: {tone: 'brand', icon: 'adopt', label: 'Awaiting adoption'},
  unassigned: {tone: 'brand', icon: 'adopt', label: 'Unassigned'},
  adopting: {tone: 'info', icon: 'clock', label: 'Adopting'},
  adopted: {tone: 'success', icon: 'success', label: 'Adopted'},
  archived: {tone: 'neutral', icon: 'pause', label: 'Archived'},
  deleting: {tone: 'warning', icon: 'trash', label: 'Deleting'},
};

const unknown: StatusStyle = {tone: 'neutral', icon: 'info', label: null};

export const statusTables = {phase, sync, health, operation, cluster, addon, lifecycle};
export type StatusKind = keyof typeof statusTables;

export function statusStyle(kind: StatusKind, value: string | undefined | null): StatusStyle | null {
  if (!value) return null;
  return statusTables[kind][value] ?? unknown;
}

export function needsAttention(status: {phase: string}): boolean {
  return attentionPhases.includes(status.phase);
}
