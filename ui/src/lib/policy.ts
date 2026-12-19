// Policy rules as docs/architecture.md section 9 describes them ("As built"),
// as pure functions. The forms use them for instant feedback; the mock client uses them
// to answer as the core would. The core stays the authority.

import type { ArgumentConstraints, Command, Constraint, DecisionSource, EffectiveLimits, Limits, PolicyDetail, Profile, Rule, WhitelistEntry } from '../api/types';
import { sourceFlag } from './targets';

// As internal/policy/pattern.go: a word starts with a letter or digit.
const WORD = /^[a-z0-9][a-z0-9-]*$/;

/**
 * A command pattern is command words separated by single spaces (lower-case letters,
 * digits and dashes); the last word may be `*`, or the pattern is `*` alone.
 */
export function validateCommandPattern(pattern: string): string | null {
  if (pattern === '') return 'Give a command pattern, for example mr * or mr list.';
  if (pattern === '*') return null;
  if (pattern !== pattern.trim() || pattern.includes('  ')) return 'Separate words with single spaces, with none at the start or end.';
  const words = pattern.split(' ');
  for (let i = 0; i < words.length; i++) {
    const w = words[i] ?? '';
    if (w === '*' && i === words.length - 1) continue;
    if (w.includes('*')) return '* may only be the last word, or the whole pattern.';
    if (!WORD.test(w)) return 'Words may hold only lower-case letters, digits and dashes, and start with a letter or digit.';
  }
  return null;
}

/** Whether a command path matches a pattern: `mr *` covers `mr list` and `mr note list`, not `mr`. */
export function commandPatternMatches(pattern: string, path: string): boolean {
  if (pattern === '*') return true;
  const p = pattern.split(' ');
  const w = path.split(' ');
  if (p[p.length - 1] === '*') {
    const prefix = p.slice(0, -1);
    return w.length > prefix.length && prefix.every((x, i) => x === w[i]);
  }
  return p.length === w.length && p.every((x, i) => x === w[i]);
}

// As internal/policy/pattern.go: a segment may also hold "@" and "+", so a
// Salesforce org can be named by its username (dev.user@example.test).
const SEGMENT = /^[A-Za-z0-9_.@+-]+$/;

function validSegment(s: string): boolean {
  return SEGMENT.test(s) && s !== '.' && s !== '..' && !s.startsWith('-');
}

/** A target is one or more segments separated by single slashes. */
export function isValidTarget(target: string): boolean {
  if (target === '') return false;
  return target.split('/').every(validSegment);
}

// As internal/policy/pattern.go (D150): a pattern of target kind org (sf's org, named by its
// username) may also be `*@<domain>`, every username whose part after its last @ is the domain,
// case aside. The domain is lower-case ASCII letters, digits. and -, not starting or ending
// with . or -, with no .., at most 253 characters. No other kind takes it.
export const SUFFIX_KIND = 'org';
const SUFFIX_DOMAIN = /^[a-z0-9.-]{1,253}$/;

function suffixDomain(pattern: string): string | null {
  if (!pattern.startsWith('*@')) return null;
  const d = pattern.slice(2);
  if (!SUFFIX_DOMAIN.test(d) || d.includes('..') || /^[.-]|[.-]$/.test(d)) return null;
  return d;
}

/** Whether a pattern is a suffix pattern `*@<domain>` of a kind that takes one (org only). */
export function isSuffixPattern(pattern: string, kind?: string): boolean {
  return kind === SUFFIX_KIND && suffixDomain(pattern) !== null;
}

/**
 * A whitelist pattern is an exact target, or whole segments followed by `/*`; for kind org
 * also `*@<domain>` (D150). Without a kind, the suffix form is refused.
 */
export function validateTargetPattern(pattern: string, kind?: string): string | null {
  const org = kind === SUFFIX_KIND;
  if (pattern === '') return org ? 'Give a pattern, for example dev.user@example.test or *@example.test.' : 'Give a pattern, for example group/project or group/*.';
  if (org && pattern.startsWith('*')) {
    return suffixDomain(pattern) !== null
      ? null
      : 'A pattern starting with * is *@ and a domain: lower-case letters, digits, . and -, not starting or ending with . or -, no .., at most 253 characters.';
  }
  if (!org && suffixDomain(pattern) !== null) return `*@ and a domain is only for target kind ${SUFFIX_KIND}.`;
  const body = pattern.endsWith('/*') ? pattern.slice(0, -2) : pattern;
  if (!isValidTarget(body)) {
    return org
      ? 'Use segments of letters, digits, _, ., -, @ and + separated by single slashes, optionally ending in /*, or *@ and a domain.'
      : 'Use segments of letters, digits, _, ., -, @ and + separated by single slashes, optionally ending in /* (no other *).';
  }
  return null;
}

// D146/D149, as the core: an entry's access is `read` or `write`. A write entry names one exact
// primary target (never a pattern, never inside a site); `group/*` is allowed only in the
// platform's whitelist for tenants (the ceiling).
export type EntryAccess = 'read' | 'write';
export const ENTRY_ACCESS: readonly EntryAccess[] = ['read', 'write'];

export const WRITE_ENTRY_NOTE =
  'A write entry needs one exact project (or other target) for a tenant or a profile. group/* is allowed only in the platform whitelist for tenants. A suffix pattern is never allowed.';

/**
 * Early feedback for a write entry; null when it is fine (or the access is read). The core
 * stays the authority (`invalid_access`, `invalid_pattern`).
 */
export function validateWriteEntry(
  access: EntryAccess,
  pattern: string,
  opts: { platform: boolean; subjectKind: 'tenant' | 'profile'; secondary?: boolean; kind?: string },
): string | null {
  if (access !== 'write') return null;
  if (opts.secondary) return 'A write entry names a target, not a project or space inside a site.';
  if (pattern.startsWith('*')) return 'A write entry never takes a suffix pattern: name one exact target.';
  if (pattern.endsWith('/*')) {
    return opts.platform && opts.subjectKind === 'tenant'
      ? null
      : 'A write entry names one exact target. group/* is allowed only in the platform whitelist for tenants.';
  }
  return null;
}

// As internal/policy/pattern.go: a secondary key may also hold ":", so a
// Teams channel can be named by its id (19:abc@thread.tacv2). A secondary key is compared
// whole and exactly, so ":" means nothing in it; primary targets and their prefix patterns
// keep the segment rule above.
const SECONDARY_KEY = /^[A-Za-z0-9_.@+:-]+$/;

/** One secondary key (validSecondaryKey): not "." or "..", not starting with a dash, no slash. */
export function isValidSecondaryKey(v: string): boolean {
  return SECONDARY_KEY.test(v) && v !== '.' && v !== '..' && !v.startsWith('-');
}

/**
 * A secondary pattern (CheckSecondaryPattern): `*` or one key. Returns the core's words when
 * it is not one. The core also checks the key against the format of the value the kind names
 * (and twg's space rules); only the server knows those, so forms leave them to it.
 */
export function validateSecondaryPattern(pattern: string): string | null {
  if (pattern === '*' || isValidSecondaryKey(pattern)) return null;
  return 'must be "*" or one key: letters, digits, "_", ".", "-", "@", "+" and ":", not starting with a dash';
}

/** As MatchSecondary: `*` matches anything (and a command that names none), else the exact key. */
export function secondaryPatternMatches(pattern: string, value: string | null): boolean {
  if (pattern === '*') return true;
  if (validateSecondaryPattern(pattern) !== null || value === null || value === '' || !isValidSecondaryKey(value)) return false;
  return pattern === value;
}

/** As matchSuffix: one segment with something before its last @, the rest the domain (ASCII case aside). */
function matchesSuffix(domain: string, target: string): boolean {
  if (target.includes('/')) return false;
  const at = target.lastIndexOf('@');
  if (at <= 0) return false;
  return target.slice(at + 1).replace(/[A-Z]/g, (c) => c.toLowerCase()) === domain;
}

/**
 * `group/*` matches `group/a` and `group/a/b`, not `group` or `group-evil/x`. Case-sensitive.
 * For kind org, `*@example.test` matches `dev.user@Example.test`, not `user@evil.example.test`.
 */
export function targetPatternMatches(pattern: string, target: string, kind?: string): boolean {
  if (!isValidTarget(target) || validateTargetPattern(pattern, kind) !== null) return false;
  const domain = suffixDomain(pattern);
  if (domain !== null) return matchesSuffix(domain, target);
  if (pattern.endsWith('/*')) {
    const prefix = pattern.slice(0, -2);
    return target.startsWith(`${prefix}/`) && target.length > prefix.length + 1;
  }
  return pattern === target;
}

/** A version range is one or more comparators such as `>=1.115.0 <2.0.0`. */
export function validateVersionRange(range: string): string | null {
  if (range.trim() === '') return null;
  const ok = range
    .trim()
    .split(/\s+/)
    .every((c) => /^(>=|<=|>|<|=)?\d+\.\d+\.\d+$/.test(c));
  return ok ? null : 'Use comparators such as >=1.115.0 <2.0.0.';
}

/**
 * Splits a command line into arguments the way a shell would for simple cases: spaces
 * separate, single or double quotes keep spaces. A leading `tg` is dropped.
 */
export function splitCommandLine(line: string): string[] {
  const out: string[] = [];
  let cur = '';
  let quote: '"' | "'" | null = null;
  let has = false;
  for (const ch of line) {
    if (quote) {
      if (ch === quote) quote = null;
      else cur += ch;
    } else if (ch === '"' || ch === "'") {
      quote = ch;
      has = true;
    } else if (/\s/.test(ch)) {
      if (has || cur) out.push(cur);
      cur = '';
      has = false;
    } else {
      cur += ch;
      has = true;
    }
  }
  if (has || cur) out.push(cur);
  if (out[0] === 'tg') out.shift();
  return out;
}

export const DECISION_SOURCE_LABEL: Record<DecisionSource, string> = {
  gateway: 'The gateway’s own checks (caller, tenant, profile or connection)',
  grammar: 'The grammar (the command or a flag is not accepted)',
  write_class: 'The write class (the pack’s writes are off on this core)',
  read_only: 'Read-only rule (execute and deploy commands never run)',
  command_setting: 'The tenant’s enable switch for the command',
  policy: 'Policy rules',
  whitelist: 'The whitelist (the target)',
  scope: 'The scope the request’s token carries (its commands, targets, environment, expiry or budget)',
  limit: 'A rate or concurrency limit',
  approval: 'The approval step (a person approves the write with tg approve, then it is run again)',
};

export const DECISION_SOURCE_SHORT: Record<DecisionSource, string> = {
  gateway: 'Gateway',
  grammar: 'Grammar',
  write_class: 'Write class',
  read_only: 'Read only',
  command_setting: 'Enable switch',
  policy: 'Policy',
  whitelist: 'Whitelist',
  scope: 'Scope',
  limit: 'Limit',
  approval: 'Approval',
};

/** Names for subjects: tenants, profiles and people, as far as the screen knows them. */
export interface SubjectNames {
  tenant?: (id: string) => string | undefined;
  profile?: (id: string) => string | undefined;
  person?: (id: string) => string | undefined;
}

export function describeSubject(
  r: Pick<Rule, 'subject_kind' | 'subject_id' | 'tenant_id'> | Pick<WhitelistEntry, 'subject_kind' | 'subject_id' | 'tenant_id'>,
  names: SubjectNames = {},
): string {
  if (r.subject_kind === 'tenant') {
    if (r.subject_id === null) return 'Every tenant';
    return r.tenant_id === null ? `Tenant ${names.tenant?.(r.subject_id) ?? r.subject_id}` : 'This tenant';
  }
  if (r.subject_kind === 'profile') return `Profile ${names.profile?.(r.subject_id ?? '') ?? r.subject_id}`;
  return `Person ${names.person?.(r.subject_id ?? '') ?? r.subject_id}`;
}

/** The rules and entries of a profile, read from its owner's policy. */
export function profileItems(detail: PolicyDetail | undefined, profile: Pick<Profile, 'id'>) {
  return {
    rules: (detail?.rules ?? []).filter((r) => r.subject_kind === 'profile' && r.subject_id === profile.id),
    whitelist: (detail?.whitelist ?? []).filter((w) => w.subject_kind === 'profile' && w.subject_id === profile.id),
  };
}

// ----: scope target patterns, argument constraints and limits ----------------

/**
 * Whether every target `inner` can match is also matched by `outer` (both whitelist or
 * scope patterns): `group/*` covers `group/a`, `group/a/*` and `group/*`; an exact
 * pattern covers only itself. For kind org (D150) `*@example.test` covers itself and the
 * domain's usernames; nothing else covers it.
 */
export function targetPatternCovers(outer: string, inner: string, kind?: string): boolean {
  if (isSuffixPattern(inner, kind)) return outer === inner;
  if (isSuffixPattern(outer, kind)) return !inner.endsWith('/*') && targetPatternMatches(outer, inner, kind);
  if (outer === inner) return true;
  if (!outer.endsWith('/*')) return false;
  const prefix = outer.slice(0, -2);
  const body = inner.endsWith('/*') ? inner.slice(0, -2) : inner;
  return body.startsWith(`${prefix}/`) && body.length > prefix.length + 1;
}

type CmdShape = Pick<Command, 'pack_id' | 'path' | 'schema' | 'target_args'>;

const CONSTRAINT_KEYS = new Set(['values', 'min', 'max', 'max_length', 'forbidden', 'fixed', 'absent']);

/**
 * Checks argument constraints against every command a rule's pattern covers, as the core
 * does when a rule is written (architecture.md section 9), and returns them
 * normalised: every constraint with `values`, `min` or `max` carries an explicit `absent`.
 * Returns the problem in plain words when they cannot be stored.
 */
export function normaliseConstraints(
  ac: ArgumentConstraints | undefined,
  covered: CmdShape[],
): { ok: ArgumentConstraints } | { error: string } {
  const out: ArgumentConstraints = {};
  if (!ac) return { ok: out };
  for (const key of Object.keys(ac)) if (key !== 'flags' && key !== 'arguments') return { error: `Unknown key ${key}.` };
  const entries = [...Object.entries(ac.flags ?? {}).map(([n, c]) => ['flags', n, c] as const), ...Object.entries(ac.arguments ?? {}).map(([n, c]) => ['arguments', n, c] as const)];
  if (entries.length === 0) return { ok: out };
  if (covered.length === 0) return { error: 'The pattern covers no command, so it cannot take constraints.' };
  for (const [where, name, c] of entries) {
    const keys = Object.keys(c);
    if (keys.length === 0) return { error: `The constraint on ${name} is empty.` };
    for (const k of keys) if (!CONSTRAINT_KEYS.has(k)) return { error: `Unknown key ${k} on ${name}.` };
    if ((c.fixed !== undefined || c.forbidden) && keys.length > 1) return { error: `fixed and forbidden stand alone (${name}).` };
    const bounded = c.values !== undefined || c.min !== undefined || c.max !== undefined;
    if (c.absent !== undefined && !bounded) return { error: `absent goes only with values, min or max (${name}).` };
    if (c.values !== undefined && c.values.length === 0) return { error: `The list of values for ${name} is empty.` };
    if (c.min !== undefined && c.max !== undefined && c.min > c.max) return { error: `min is above max for ${name}.` };
    for (const cmd of covered) {
      const spec =
        where === 'flags' ? cmd.schema.flags.find((f) => f.long === name) : cmd.schema.arguments.find((a) => a.name === name);
      if (!spec) return { error: `${cmd.pack_id} ${cmd.path} has no ${where === 'flags' ? 'flag' : 'argument'} ${name}.` };
      // A flag source names the flag by its key (FlagSpec.name), not its long name.
      const sources = cmd.target_args.from;
      const carriesTarget =
        where === 'flags' ? sources.some((s) => sourceFlag(cmd, s)?.long === name) : sources.includes(`argument:${name}`);
      if (spec.target || carriesTarget) {
        return { error: `${name} carries the target; whitelists and scopes limit targets.` };
      }
      if ('forbidden' in spec && spec.forbidden) return { error: `The grammar already refuses ${name}.` };
      if ('gateway_only' in spec && spec.gateway_only) return { error: `The gateway sets ${name} itself.` };
      // As the core: a flag the grammar requires (m365's --joined, --since)
      // cannot be refused, and a required bool cannot be fixed to anything but true.
      const required = where === 'flags' ? 'required' in spec && !!spec.required : false;
      if (required && c.forbidden) return { error: `${name} of ${cmd.path} is required, so forbidding it would refuse every call.` };
      if (required && spec.type === 'bool' && c.fixed !== undefined && String(c.fixed) !== 'true') {
        return { error: `${name} of ${cmd.path} is a required bool, so fixing it to ${String(c.fixed)} would refuse every call.` };
      }
      if ((c.min !== undefined || c.max !== undefined) && spec.type !== 'int') return { error: `min and max are for whole-number flags; ${name} is ${spec.type}.` };
      if (c.max_length !== undefined && spec.type !== 'string') return { error: `max_length is for text; ${name} is ${spec.type}.` };
      if (c.values !== undefined && !['string', 'enum', 'int', 'date'].includes(spec.type)) return { error: `values do not apply to ${name} (${spec.type}).` };
      if (c.values && spec.values && c.values.some((v) => !spec.values!.includes(String(v)))) return { error: `${name} only accepts ${spec.values.join(', ')}.` };
    }
    const n: Constraint = { ...c };
    if (bounded && n.absent === undefined) n.absent = 'refuse';
    if (n.absent && n.absent !== 'refuse') {
      const fill = n.absent.fill;
      const fs = String(fill);
      if (where === 'arguments' && fs.startsWith('-')) return { error: `The fill for ${name} may not start with a dash.` };
      if (n.values && !n.values.map(String).includes(fs)) return { error: `The fill for ${name} is not one of its values.` };
      if (n.min !== undefined && !(Number(fs) >= n.min)) return { error: `The fill for ${name} is below its minimum.` };
      if (n.max !== undefined && !(Number(fs) <= n.max)) return { error: `The fill for ${name} is above its maximum.` };
    }
    (out[where] ??= {})[name] = n;
  }
  return { ok: out };
}

/** Checks a rule's limits as the contract bounds them. */
export function validateLimits(l: Limits | undefined): string | null {
  if (!l) return null;
  for (const k of Object.keys(l)) if (!['rate', 'concurrency', 'max_output_bytes', 'timeout_seconds'].includes(k)) return `Unknown limit ${k}.`;
  const int = (v: unknown, lo: number, hi: number) => typeof v === 'number' && Number.isInteger(v) && v >= lo && v <= hi;
  if (l.rate && (!int(l.rate.calls, 1, 100000) || !int(l.rate.window_seconds, 1, 86400))) return 'A rate is 1 to 100000 calls in 1 to 86400 seconds.';
  if (l.concurrency !== undefined && !int(l.concurrency, 1, 64)) return 'Concurrency is 1 to 64.';
  if (l.max_output_bytes !== undefined && !int(l.max_output_bytes, 1, Number.MAX_SAFE_INTEGER)) return 'The output limit is a whole number of bytes, at least 1.';
  if (l.timeout_seconds !== undefined && !int(l.timeout_seconds, 1, 3600)) return 'The timeout is 1 to 3600 seconds.';
  return null;
}

function describeOne(name: string, c: Constraint): string {
  if (c.forbidden) return `${name} refused`;
  if (c.fixed !== undefined) return `${name} fixed to ${String(c.fixed)}`;
  const parts: string[] = [];
  if (c.values) parts.push(`one of ${c.values.join(', ')}`);
  if (c.min !== undefined && c.max !== undefined) parts.push(`${c.min} to ${c.max}`);
  else if (c.min !== undefined) parts.push(`≥ ${c.min}`);
  else if (c.max !== undefined) parts.push(`≤ ${c.max}`);
  if (c.max_length !== undefined) parts.push(`at most ${c.max_length} characters`);
  let s = `${name} ${parts.join(', ')}`;
  if (c.absent === 'refuse') s += '; required';
  else if (c.absent) s += `; filled with ${String(c.absent.fill)} when left out`;
  return s;
}

/** A rule's constraints and limits as short lines for people. */
export function describeConstraintsAndLimits(r: Pick<Rule, 'argument_constraints' | 'limits'>): string[] {
  const out: string[] = [];
  for (const [n, c] of Object.entries(r.argument_constraints.flags ?? {})) out.push(describeOne(n, c));
  for (const [n, c] of Object.entries(r.argument_constraints.arguments ?? {})) out.push(describeOne(`argument ${n}`, c));
  const l = r.limits;
  if (l.rate) out.push(`at most ${l.rate.calls} calls per ${l.rate.window_seconds} s per person`);
  if (l.concurrency !== undefined) out.push(`${l.concurrency} at a time per person`);
  if (l.timeout_seconds !== undefined) out.push(`timeout ${l.timeout_seconds} s`);
  if (l.max_output_bytes !== undefined) out.push(`output at most ${l.max_output_bytes} bytes`);
  return out;
}

/** The limits a request ran under, as short lines. */
export function describeEffectiveLimits(e: EffectiveLimits): string[] {
  const out: string[] = [];
  if (e.timeout_seconds !== undefined) out.push(`timeout ${e.timeout_seconds} s`);
  if (e.max_output_bytes !== undefined) out.push(`output at most ${e.max_output_bytes} bytes`);
  if (e.pack_concurrency !== undefined) out.push(`${e.pack_concurrency} at a time for the integration`);
  for (const c of e.concurrency ?? []) out.push(`${c.max} at a time (rule ${c.rule_id})`);
  for (const r of e.rates ?? []) out.push(`${r.calls} calls per ${r.window_seconds} s (rule ${r.rule_id})`);
  return out;
}
