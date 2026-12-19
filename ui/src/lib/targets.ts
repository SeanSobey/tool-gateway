// Secondary targets (decision D56): a Jira project or a Confluence space inside an
// Atlassian site, and a Teams channel inside its team (m365).
// docs/architecture.md section 9, "As built targets", has the rules.
// These helpers only describe and arrange what the core sends; they never decide whether a
// request passes. The core is the authority on validity and on decisions.

import type { CatalogCommand, FlagSpec, ScopeTarget, WhitelistEntry } from '../api/types';

/**
 * Which target kinds of a pack are secondary, and the kind each sits inside, worked out from
 * the catalog: a command's primary kind is the parent of its `target_args.secondary.kind`.
 * The contract's `Pack` has no list of a pack's target kinds with their parents, so the
 * catalog is the only source (a contract gap, reported with targets UI).
 */
export function secondaryKinds(commands: Pick<CatalogCommand, 'pack_id' | 'target_args'>[]): Map<string, Map<string, string>> {
  const out = new Map<string, Map<string, string>>();
  for (const c of commands) {
    const sec = c.target_args.secondary;
    if (!sec || !c.target_args.kind) continue;
    const m = out.get(c.pack_id) ?? new Map<string, string>();
    m.set(sec.kind, c.target_args.kind);
    out.set(c.pack_id, m);
  }
  return out;
}

/**
 * The value formats a pack's flags and arguments give a target kind, from the catalog
 * (`FlagSpec.format` and `ArgumentSpec.format` where `target` is the kind): `guid` for an m365
 * team, `teams-channel-id` for its channel, `jira-project` and `jira-issue` for a Jira project.
 */
export function kindFormats(commands: Pick<CatalogCommand, 'pack_id' | 'schema'>[] | undefined, packId: string, kind: string): string[] {
  const out = new Set<string>();
  for (const c of commands ?? []) {
    if (c.pack_id !== packId) continue;
    for (const x of [...c.schema.flags, ...c.schema.arguments]) if (x.target === kind && x.format) out.add(x.format);
  }
  return [...out];
}

/** An invented example value per format, for a form's hint and placeholder. */
const FORMAT_EXAMPLE: Record<string, string> = {
  'atlassian-site': 'jira.example.test',
  'jira-project': 'PROJ',
  'jira-issue': 'PROJ',
  'confluence-space': 'ENG',
  guid: '0f1e2d3c-4b5a-4968-8778-695a4b3c2d1e',
  'teams-channel-id': '19:a1b2c3d4e5f6@thread.tacv2',
};

/** An example value of a kind with these formats, or `fallback` when none is known. */
export function formatExample(formats: string[], fallback: string): string {
  for (const f of formats) if (FORMAT_EXAMPLE[f]) return FORMAT_EXAMPLE[f];
  return fallback;
}

/** "project in jira.example.test" for a secondary entry, else the kind alone. */
export function entryKindText(w: Pick<WhitelistEntry, 'target_kind' | 'parent_target'> | Pick<ScopeTarget, 'target_kind' | 'parent_target'>): string {
  return w.parent_target ? `${w.target_kind} in ${w.parent_target}` : w.target_kind;
}

/** The plural of a target kind, for sentences ("projects", "spaces"). */
export function plural(kind: string): string {
  return kind.endsWith('y') ? `${kind.slice(0, -1)}ies` : `${kind}s`;
}

/**
 * The rule a site's project or space entries bring, in the contract's words
 * (`WhitelistEntry`): with any entries of a kind for a site, a command on that site must name
 * a matching one, and one that names none passes only an entry `*`.
 */
export function failClosedText(kind: string, site: string, hasAny: boolean, examples: string): string {
  return hasAny
    ? `* lets through any ${kind} of ${site}, and a command on ${site} that names no ${kind}.`
    : `A command on ${site} must name one of these ${plural(kind)}. One that names no ${kind} (${examples}) is refused unless * is listed for ${site}.`;
}

/** Examples of what names no project or space, for when the catalog is not loaded. */
const NAMES_NONE_FALLBACK: Record<string, string> = {
  project: 'a free-form JQL query, a text search, an issue number',
  space: 'a free-form CQL query, a text search, content by id',
};

/**
 * What names no `kind` in a pack, from the catalog: the commands whose
 * `target_args.secondary` has that kind and no sources (a free-form one said as "a free-form
 * JQL query", from its free-form input), and "an issue number" where a source is a Jira issue
 * key argument (a bare number names no project). Falls back to fixed examples per kind when
 * the catalog has none (not loaded yet).
 */
export function namesNoneExamples(commands: Pick<CatalogCommand, 'pack_id' | 'path' | 'free_form' | 'schema' | 'target_args'>[] | undefined, packId: string, kind: string): string {
  const ofKind = (commands ?? []).filter((c) => c.pack_id === packId && c.target_args.secondary?.kind === kind);
  const none = ofKind.filter((c) => c.target_args.secondary!.from.length === 0);
  const freeForm = none.filter((c) => c.free_form).map((c) => {
    // A long name's prefix is the grammar's: `--` or, in a single-dash grammar (D125), `-`.
    const inputs = [...c.schema.flags.filter((f) => f.free_form).map((f) => f.long.replace(/^--?/, '')), ...c.schema.arguments.filter((x) => x.free_form).map((x) => x.name)];
    return `a free-form ${inputs.length ? inputs.map((i) => i.toUpperCase()).join(' or ') : ''} query`.replace('  ', ' ');
  });
  const others = none.filter((c) => !c.free_form).map((c) => c.path);
  const issueNumber = ofKind.some((c) =>
    c.schema.arguments.some((x) => x.format === 'jira-issue' && c.target_args.secondary!.from.includes(`argument:${x.name}`)),
  )
    ? ['an issue number']
    : [];
  const parts = [...new Set([...freeForm, ...others, ...issueNumber])];
  if (parts.length === 0) return NAMES_NONE_FALLBACK[kind] ?? `a command that names no ${kind}`;
  return parts.join(', ');
}

/** Entries of one parent site and kind, as a block under that site. */
export interface SecondaryBlock<T> {
  pack_id: string;
  parent: string;
  kind: string;
  entries: T[];
  /** Whether one of the entries is `*`. */
  hasAny: boolean;
}

/** A primary entry with the secondary blocks of its site under it. */
export interface PrimaryRow<T> {
  entry: T | null;
  /** The pack and target the row stands for (the entry's pattern, or the parent site of orphans). */
  pack_id: string;
  target: string;
  blocks: SecondaryBlock<T>[];
}

type Nestable = { pack_id: string; target_kind: string; pattern: string; parent_target: string | null };

/**
 * Arranges entries (whitelist entries or scope targets) so project and space entries sit
 * under their site. A primary entry is matched to secondary entries whose `parent_target` is
 * exactly its pattern. Secondary entries whose site has no primary entry in the list still
 * get a row of their own, with no entry, so the parent is always shown.
 */
export function nestBySite<T extends Nestable>(entries: T[]): PrimaryRow<T>[] {
  const rows: PrimaryRow<T>[] = [];
  const byKey = new Map<string, PrimaryRow<T>>();
  const key = (pack: string, target: string) => `${pack}\u0000${target}`;
  for (const e of entries) {
    if (e.parent_target !== null) continue;
    const row: PrimaryRow<T> = { entry: e, pack_id: e.pack_id, target: e.pattern, blocks: [] };
    rows.push(row);
    if (!byKey.has(key(e.pack_id, e.pattern))) byKey.set(key(e.pack_id, e.pattern), row);
  }
  for (const e of entries) {
    if (e.parent_target === null) continue;
    let row = byKey.get(key(e.pack_id, e.parent_target));
    if (!row) {
      row = { entry: null, pack_id: e.pack_id, target: e.parent_target, blocks: [] };
      rows.push(row);
      byKey.set(key(e.pack_id, e.parent_target), row);
    }
    let block = row.blocks.find((b) => b.kind === e.target_kind);
    if (!block) {
      block = { pack_id: e.pack_id, parent: e.parent_target, kind: e.target_kind, entries: [], hasAny: false };
      row.blocks.push(block);
    }
    block.entries.push(e);
    if (e.pattern === '*') block.hasAny = true;
  }
  return rows;
}

/**
 * The flag a `flag:<name>` source names. `<name>` is the flag's key (`FlagSpec.name`): the
 * `shared_flags` key or the long name without its dashes, so paperback's `flag:project` is
 * `--shelf-id`. Undefined for any other source, or a key that matches no flag of the
 * command (then show the raw source; never make a flag name up from the key).
 */
export function sourceFlag(cmd: Pick<CatalogCommand, 'schema'>, src: string): FlagSpec | undefined {
  const i = src.indexOf(':');
  if (i < 0 || src.slice(0, i) !== 'flag') return undefined;
  const key = src.slice(i + 1);
  return cmd.schema.flags.find((f) => f.name === key);
}

/** How a source in `target_args.secondary.from` names the secondary target, in words. */
function describeSecondarySource(cmd: Pick<CatalogCommand, 'schema'>, src: string): string {
  const [kind, name] = src.split(':');
  if (kind === 'flag') return sourceFlag(cmd, src)?.long ?? src;
  if (kind === 'argument') {
    const a = cmd.schema.arguments.find((x) => x.name === name);
    if (a?.format === 'jira-issue') return `the issue key argument (${name}): PROJ-123 names PROJ, an issue number names none`;
    return `the ${name} argument`;
  }
  return src;
}

/**
 * Where a command's secondary target comes from, in one line, or null for a command with
 * none (every glab and sf command). For example "project: from the issue key argument (id)"
 * or "names no space: refused under a space whitelist without *".
 */
export function secondarySummary(cmd: Pick<CatalogCommand, 'target_args' | 'schema'>): string | null {
  const sec = cmd.target_args.secondary;
  if (!sec) return null;
  if (sec.from.length === 0) return `names no ${sec.kind}: refused under a ${sec.kind} whitelist without *`;
  const from = sec.from.map((s) => describeSecondarySource(cmd, s)).join(', then ');
  return `${sec.kind}: from ${from}${sec.required ? ' (required)' : ''}`;
}
