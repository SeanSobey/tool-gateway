// Catalog rules and filtering. Pure functions, shared by the catalog screen and the
// mock client so both apply the same enable rules.

import type { CatalogCommand, FlagSpec, Operation, ReviewState, Risk } from '../api/types';

export type EnableCheck = { ok: true } | { ok: false; reason: string; code: string };

/**
 * Read and write commands can be enabled (D146). Whether the pack's writes are on at this core
 * only the server knows: it answers 409 operation_not_available, and the UI shows its text.
 */
export const AVAILABLE_OPERATIONS: readonly Operation[] = ['read', 'write'];

/** The content flags of a command (D149): free text, bounded in bytes, never logged in clear. */
export function contentFlags(cmd: Pick<CatalogCommand, 'schema'>): (FlagSpec & { content: NonNullable<FlagSpec['content']> })[] {
  return cmd.schema.flags.filter((f): f is FlagSpec & { content: NonNullable<FlagSpec['content']> } => !!f.content);
}

/**
 * A content flag (D149) in words: its limit in bytes, and that its text is never logged, only
 * its length and a digest. Line starts and whole values the pack refuses are listed.
 */
export function contentText(c: NonNullable<FlagSpec['content']>): string {
  const parts = [`up to ${c.max_bytes} bytes, not logged in clear (only its length and a digest are kept)`];
  if (c.refused_line_start?.length) parts.push(`no line may start with ${c.refused_line_start.join(' or ')}`);
  if (c.refused_values?.length) parts.push(`${c.refused_values.join(' or ')} alone is refused`);
  return parts.join('; ');
}

/** Enabling a write needs a reason of at least 8 characters (D149). */
export function needsReason(cmd: Pick<CatalogCommand, 'operation'>): boolean {
  return cmd.operation === 'write';
}

export function isEnabled(cmd: CatalogCommand): boolean {
  return cmd.setting?.enabled === true;
}

/** Whether a command may be switched on. Switching off is always allowed. */
export function canEnable(cmd: Pick<CatalogCommand, 'operation' | 'review_state'> & { exposes_credentials?: boolean }): EnableCheck {
  if (!AVAILABLE_OPERATIONS.includes(cmd.operation)) {
    return {
      ok: false,
      code: 'operation_not_available',
      reason: `${capitalise(cmd.operation)} commands are not available. Only read and write commands can be enabled.`,
    };
  }
  // The gateway refuses these with 409 operation_not_available, whatever the review.
  if (cmd.exposes_credentials) {
    return {
      ok: false,
      code: 'operation_not_available',
      reason: 'This command shows a credential (a token or password) in its output, so the gateway never lets it be enabled.',
    };
  }
  if (cmd.review_state === 'removed') {
    return { ok: false, code: 'command_removed', reason: 'This command is no longer in the grammar.' };
  }
  if (cmd.review_state === 'new' || cmd.review_state === 'changed') {
    return {
      ok: false,
      code: 'review_required',
      reason:
        cmd.review_state === 'new'
          ? 'New command: mark it reviewed before it can be enabled.'
          : 'Changed since last review: mark it reviewed before it can be enabled.',
    };
  }
  return { ok: true };
}

export function canMarkReviewed(cmd: Pick<CatalogCommand, 'review_state'>): boolean {
  return cmd.review_state === 'new' || cmd.review_state === 'changed';
}

export const MIN_REASON_LENGTH = 8;
export const MAX_NOTE_LENGTH = 500;

/** Control characters, line breaks and tabs included (refused in an optional reason). */
const CONTROL = /[\u0000-\u001f\u007f-\u009f]/;

/**
 * An optional reason (decision D54: enabling, disabling and reviewing a command):
 * empty is fine; otherwise at most 500 characters on one line, no control characters
 * (`422 invalid_reason` otherwise).
 */
export function validateNote(note: string): string | null {
  const r = note.trim();
  if (r.length > MAX_NOTE_LENGTH) return `Write at most ${MAX_NOTE_LENGTH} characters.`;
  if (CONTROL.test(r)) return 'Keep the note on one line, without tabs or other control characters.';
  return null;
}

export function validateReason(reason: string): string | null {
  const r = reason.trim();
  if (r.length === 0) return 'Give a reason. It is kept in the audit log.';
  if (r.length < MIN_REASON_LENGTH) return `Write at least ${MIN_REASON_LENGTH} characters.`;
  return null;
}

export type EnabledFilter = 'all' | 'enabled' | 'disabled';

export interface CatalogFilters {
  text: string;
  packs: string[];
  operations: Operation[];
  risks: Risk[];
  enabled: EnabledFilter;
  review: ReviewState[];
}

export const EMPTY_FILTERS: CatalogFilters = {
  text: '',
  packs: [],
  operations: [],
  risks: [],
  enabled: 'all',
  review: [],
};

export function isFiltered(f: CatalogFilters): boolean {
  return (
    f.text.trim() !== '' ||
    f.packs.length > 0 ||
    f.operations.length > 0 ||
    f.risks.length > 0 ||
    f.enabled !== 'all' ||
    f.review.length > 0
  );
}

/** Text search matches the full name ("glab mr list"), the description and flag names. */
export function matchesText(cmd: CatalogCommand, text: string): boolean {
  const words = text.trim().toLowerCase().split(/\s+/).filter(Boolean);
  if (words.length === 0) return true;
  const hay = [
    `${cmd.pack_id} ${cmd.path}`,
    cmd.description,
    // An MCP command is also found by its tool's own name (get_forecast).
    cmd.schema.tool ?? '',
    ...cmd.schema.flags.map((f) => f.long),
    ...cmd.schema.arguments.map((a) => a.name),
  ]
    .join(' ')
    .toLowerCase();
  return words.every((w) => hay.includes(w));
}

export function filterCommands(cmds: CatalogCommand[], f: CatalogFilters): CatalogCommand[] {
  return cmds.filter((c) => {
    if (f.packs.length && !f.packs.includes(c.pack_id)) return false;
    if (f.operations.length && !f.operations.includes(c.operation)) return false;
    if (f.risks.length && !f.risks.includes(c.risk)) return false;
    if (f.review.length && !f.review.includes(c.review_state)) return false;
    if (f.enabled === 'enabled' && !isEnabled(c)) return false;
    if (f.enabled === 'disabled' && isEnabled(c)) return false;
    return matchesText(c, f.text);
  });
}

export interface TreeGroup {
  /** First word of the command path, e.g. "mr" in "mr list"; "" for single-word paths. */
  key: string;
  commands: CatalogCommand[];
}

export interface TreePack {
  pack_id: string;
  groups: TreeGroup[];
  total: number;
}

/** Groups commands by integration, then by the first word of the command path. */
export function buildTree(cmds: CatalogCommand[]): TreePack[] {
  const packs = new Map<string, Map<string, CatalogCommand[]>>();
  for (const c of cmds) {
    const words = c.path.split(' ');
    const key = words.length > 1 ? (words[0] ?? '') : '';
    let groups = packs.get(c.pack_id);
    if (!groups) {
      groups = new Map();
      packs.set(c.pack_id, groups);
    }
    const list = groups.get(key) ?? [];
    list.push(c);
    groups.set(key, list);
  }
  return [...packs.entries()].map(([pack_id, groups]) => {
    const gs = [...groups.entries()]
      .map(([key, commands]) => ({ key, commands: commands.sort((a, b) => a.path.localeCompare(b.path)) }))
      .sort((a, b) => (a.key === '' ? 1 : b.key === '' ? -1 : a.key.localeCompare(b.key)));
    return { pack_id, groups: gs, total: gs.reduce((n, g) => n + g.commands.length, 0) };
  });
}

function capitalise(s: string): string {
  return s.charAt(0).toUpperCase() + s.slice(1);
}
