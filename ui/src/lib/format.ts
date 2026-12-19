import type { Decision, ExecutionStatus, HealthStatus, Operation, ReviewState, Risk } from '../api/types';

export type Tone = 'good' | 'warn' | 'crit' | 'info' | 'neutral' | 'brand' | 'outline';

export const RISK_TONE: Record<Risk, Tone> = { low: 'good', medium: 'info', high: 'warn', critical: 'crit' };
export const OPERATION_TONE: Record<Operation, Tone> = { read: 'neutral', write: 'warn', execute: 'crit', deploy: 'crit' };
export const REVIEW_TONE: Record<ReviewState, Tone> = { new: 'brand', changed: 'warn', reviewed: 'good', removed: 'neutral' };
export const DECISION_TONE: Record<Decision, Tone> = { allow: 'good', limited: 'info', deny: 'crit', refused: 'warn', approval: 'info' };
export const STATUS_TONE: Record<ExecutionStatus, Tone> = { ok: 'good', backend_error: 'crit', timeout: 'warn', output_limit: 'warn', not_run: 'neutral', canceled: 'neutral' };
export const HEALTH_TONE: Record<HealthStatus, Tone> = { healthy: 'good', degraded: 'warn', failing: 'crit', not_checked: 'neutral' };

export const DECISION_LABEL: Record<Decision, string> = { allow: 'Allowed', limited: 'Limited', deny: 'Denied', refused: 'Refused', approval: 'Needs approval' };
export const STATUS_LABEL: Record<ExecutionStatus, string> = { ok: 'OK', backend_error: 'Backend error', timeout: 'Timed out', output_limit: 'Output limit', not_run: 'Not run', canceled: 'Canceled' };
export const REVIEW_LABEL: Record<ReviewState, string> = { new: 'New', changed: 'Changed', reviewed: 'Reviewed', removed: 'Removed' };
export const HEALTH_LABEL: Record<HealthStatus, string> = { healthy: 'Healthy', degraded: 'Degraded', failing: 'Failing', not_checked: 'Not checked' };
export const RISK_LABEL: Record<Risk, string> = { low: 'Low risk', medium: 'Medium risk', high: 'High risk', critical: 'Critical risk' };
export const OPERATION_LABEL: Record<Operation, string> = { read: 'Read', write: 'Write', execute: 'Execute', deploy: 'Deploy' };

export const PACK_LABEL: Record<string, string> = {
  glab: 'GitLab',
  gh: 'GitHub',
  sf: 'Salesforce',
  twg: 'Jira and Confluence',
  gcx: 'Grafana',
  paperback: 'Library demo',
  forecast: 'Weather',
  dataview: 'Dataview',
  // The CLI packs' packs (D53): the Teams pack's id is its CLI's, m365.
  m365: 'Teams',
  rd: 'Rundeck',
  testdesk: 'Testdesk',
  sqlcmd: 'SQL Server',
};

export function packLabel(id: string): string {
  return PACK_LABEL[id] ?? id;
}

const dtf = new Intl.DateTimeFormat('en-GB', { day: '2-digit', month: 'short', hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false, timeZone: 'UTC' });
const df = new Intl.DateTimeFormat('en-GB', { day: '2-digit', month: 'short', year: 'numeric', timeZone: 'UTC' });

export function formatTime(iso: string | null): string {
  if (!iso) return '—';
  return `${dtf.format(new Date(iso))} UTC`;
}

export function formatDate(iso: string | null): string {
  if (!iso) return '—';
  return df.format(new Date(iso));
}

export function formatHour(iso: string): string {
  return `${new Date(iso).getUTCHours().toString().padStart(2, '0')}:00`;
}

export function relativeTime(iso: string | null, now = Date.now()): string {
  if (!iso) return 'never';
  const diff = Date.parse(iso) - now;
  const abs = Math.abs(diff);
  const fmt = (n: number, unit: string) => `${n} ${unit}${n === 1 ? '' : 's'}`;
  let s: string;
  if (abs < 60_000) s = fmt(Math.max(1, Math.round(abs / 1000)), 'second');
  else if (abs < 3_600_000) s = fmt(Math.round(abs / 60_000), 'minute');
  else if (abs < 86_400_000) s = fmt(Math.round(abs / 3_600_000), 'hour');
  else s = fmt(Math.round(abs / 86_400_000), 'day');
  return diff < 0 ? `${s} ago` : `in ${s}`;
}

export function formatBytes(n: number): string {
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  return `${(n / 1024 / 1024).toFixed(2)} MB`;
}

/**
 * The address of what a write made (`Execution.result_url`), only when it is an https URL
 * without a login in it; anything else (javascript:, http:, data:, a bare word) is shown as
 * plain text, never as a link.
 */
export function safeResultUrl(url: string | null | undefined): string | null {
  if (!url) return null;
  try {
    const u = new URL(url);
    if (u.protocol !== 'https:' || u.username !== '' || u.password !== '') return null;
    return u.toString();
  } catch {
    return null;
  }
}

/** A content value as the log keeps it: its length only, never its text (D149). */
export function contentBytesText(bytes: number): string {
  return `${bytes} byte${bytes === 1 ? '' : 's'}`;
}

export function formatMs(ms: number | null): string {
  if (ms === null) return '—';
  if (ms < 1000) return `${ms} ms`;
  return `${(ms / 1000).toFixed(ms < 10_000 ? 2 : 1)} s`;
}

export function fullName(packId: string | null, path: string | null): string {
  if (!packId) return '(no such pack)';
  return path ? `${packId} ${path}` : `${packId} (not in grammar)`;
}
