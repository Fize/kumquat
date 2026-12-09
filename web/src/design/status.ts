// One mapping table for every status shown in the console. Configuration
// sync and runtime health are separate dimensions: "synced" never implies
// "healthy".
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

const operation: Record<string, StatusStyle> = {
  pending: {tone: 'info', icon: 'clock', label: 'Pending'},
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

export const statusTables = {sync, health, operation, cluster, addon, lifecycle};
export type StatusKind = keyof typeof statusTables;

export function statusStyle(kind: StatusKind, value: string | undefined | null): StatusStyle | null {
  if (!value) return null;
  return statusTables[kind][value] ?? unknown;
}

// Health of an application derives from its observed healthPhase.
export function needsAttention(syncState: string, healthPhase: string | undefined): boolean {
  if (syncState === 'failed' || syncState === 'stale') return true;
  return !!healthPhase && !['Healthy', 'Ready', 'Succeeded'].includes(healthPhase);
}
