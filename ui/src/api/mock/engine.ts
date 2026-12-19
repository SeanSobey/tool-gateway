// The mock's decision function: what the core's `decide` does // (docs/architecture.md sections 7 and 9: policy layers, whitelists, scopes, argument
// constraints, limits), close enough for the simulator and for fixtures that agree with
// the policies shown. Only src/api/mock/* imports this file.

import type { CatalogCommand, Connection, Constraint, EffectiveLimits, FlagSpec, Rule, SimulateRequest, SimulateResult, WhitelistEntry } from '../types';
import { commandPatternMatches, isValidTarget, secondaryPatternMatches, targetPatternMatches } from '../../lib/policy';
import { sourceFlag } from '../../lib/targets';
import { matchEnvironment, MOCK_AT_FILES_PACKS, type FixtureDb, type MockProfile, type MockScope } from './fixtures';


export interface DecideInput {
  tenantId: string;
  personId: string;
  request: SimulateRequest;
  /** False for generated history: flags the fabricated schemas lack are ignored. */
  strictFlags?: boolean;
  /** The clock, for scope expiry. */
  now?: number;
}

/** A scope's state at `now`, as the contract's `Scope.status` says it. */
export function scopeStatus(s: MockScope, now: number): 'active' | 'expired' | 'revoked' | 'spent' {
  if (s.revoked_at) return 'revoked';
  if (Date.parse(s.expires_at) <= now) return 'expired';
  if (s.calls_used >= s.max_calls) return 'spent';
  return 'active';
}

/** The scope and every scope above it, nearest first. */
export function scopeChain(db: FixtureDb, scope: MockScope): MockScope[] {
  const out: MockScope[] = [];
  let cur: MockScope | undefined = scope;
  while (cur) {
    out.push(cur);
    const parent: string | null = cur.parent_scope_id;
    cur = parent ? db.scopes.find((x) => x.id === parent) : undefined;
  }
  return out;
}

/** The environment a scope chain sets (a child that names none takes its parent's). */
export function chainEnvironment(chain: MockScope[]): string | null {
  return chain.find((s) => s.environment_id)?.environment_id ?? null;
}

interface Layer {
  name: string;
  versionId: string | null;
  versionNumber: number | null;
  rules: Rule[];
  entries: WhitelistEntry[];
}

const EXIT = { ok: 0, refused: 120, denied: 121 } as const;

function blank(): SimulateResult {
  return {
    decision: 'deny',
    decision_source: 'gateway',
    decision_reason: '',
    exit_code: EXIT.denied,
    would_run: false,
    messages: [],
    pack_id: null,
    command_path: null,
    target_kind: null,
    target: null,
    connection_id: null,
    environment_id: null,
    profile_id: null,
    policy_version_id: null,
    rule_id: null,
    whitelist_entry_id: null,
    rule: null,
    whitelist_entry: null,
    scope_id: null,
    effective_limits: null,
    error: null,
    secondary_target_kind: null,
    secondary_target: null,
    secondary_whitelist_entry_id: null,
    secondary_whitelist_entry: null,
  };
}

/** The current version of an owner's policy, with its rules and whitelist. */
export function currentLayer(db: FixtureDb, owner: string | null, name: string): Layer {
  const policy = db.policies.find((p) => p.tenant_id === owner);
  const version = policy?.current_version_id ? db.versions.find((v) => v.id === policy.current_version_id) : undefined;
  return {
    name,
    versionId: version?.id ?? null,
    versionNumber: version?.number ?? null,
    rules: version ? db.rules.filter((r) => r.policy_version_id === version.id).sort((a, b) => a.position - b.position) : [],
    entries: version ? db.whitelist.filter((w) => w.policy_version_id === version.id).sort((a, b) => a.position - b.position) : [],
  };
}

/** Finds a profile the tenant may use: by id, then the tenant's own by name, then the platform's. */
export function resolveProfile(db: FixtureDb, tenantId: string, ref: string): MockProfile | undefined {
  return (
    db.profiles.find((p) => p.id === ref && (p.tenant_id === tenantId || p.tenant_id === null)) ??
    db.profiles.find((p) => p.tenant_id === tenantId && p.name === ref) ??
    db.profiles.find((p) => p.tenant_id === null && p.name === ref)
  );
}

function findFlag(cmd: CatalogCommand, token: string): FlagSpec | undefined {
  return cmd.schema.flags.find((f) => f.long === token || f.short === token);
}

/** Reads the target from where the command's grammar says it comes from, in order. */
function extractTarget(
  cmd: CatalogCommand,
  flags: Map<string, string | true>,
  positional: string[],
  hints: Record<string, string>,
): string | null {
  for (const src of cmd.target_args.from) {
    const [kind, name] = src.split(':');
    if (kind === 'flag' && name) {
      // `flag:<name>` names the flag whose key (FlagSpec.name) is <name>, as the core's
      // FlagByName does: paperback's `flag:project` is `--shelf-id`.
      const flag = sourceFlag(cmd, src);
      const v = flag ? flags.get(flag.long) : undefined;
      if (typeof v !== 'string') continue;
      if (name === 'jql') {
        const m = /project\s*=\s*"?([A-Za-z0-9_-]+)/i.exec(v);
        if (m?.[1]) return m[1];
        continue;
      }
      return v;
    }
    if (kind === 'argument' && name) {
      const idx = cmd.schema.arguments.findIndex((a) => a.name === name);
      const v = idx >= 0 ? positional[idx] : undefined;
      if (!v) continue;
      return v;
    }
    if (kind === 'hint' && name && hints[name]) return hints[name] ?? null;
    // `scope:` sources arrive with scopes.
  }
  return null;
}

/**
 * The project or space a command names (D56), from a typed flag or argument only: `--space`,
 * or the project part of a Jira issue key (PROJ-123 names PROJ; an issue number names none).
 * Null when it names none. Sources that disagree are refused by the core's parser; the mock
 * takes the first.
 */
function extractSecondary(cmd: CatalogCommand, flags: Map<string, string | true>, positional: string[]): string | null {
  for (const src of cmd.target_args.secondary?.from ?? []) {
    const [kind, name] = src.split(':');
    if (kind === 'flag' && name) {
      const flag = sourceFlag(cmd, src);
      const v = flag ? flags.get(flag.long) : undefined;
      if (typeof v === 'string') return v;
    }
    if (kind === 'argument' && name) {
      const idx = cmd.schema.arguments.findIndex((a) => a.name === name);
      const v = idx >= 0 ? positional[idx] : undefined;
      if (!v) continue;
      if (cmd.schema.arguments[idx]?.format === 'jira-issue') {
        const m = /^([A-Z][A-Z0-9_]*)-\d+$/.exec(v);
        return m?.[1] ?? null;
      }
      return v;
    }
  }
  return null;
}

/**
 * A secondary pattern matches `*` (anything, and none) or the exact key, as the core's
 * MatchSecondary (a key may hold ":", a Teams channel id).
 */
function secondaryMatches(pattern: string, value: string | null): boolean {
  return secondaryPatternMatches(pattern, value);
}

function ruleApplies(r: Rule, tenantId: string, personId: string, profileId: string | null, layer: 'owner' | 'profile'): boolean {
  if (layer === 'profile') return r.subject_kind === 'profile' && r.subject_id === profileId;
  if (r.subject_kind === 'tenant') return r.subject_id === null || r.subject_id === tenantId;
  if (r.subject_kind === 'person') return r.subject_id === personId;
  return false;
}

function entryApplies(w: WhitelistEntry, tenantId: string, profileId: string | null, layer: 'owner' | 'profile'): boolean {
  if (layer === 'profile') return w.subject_kind === 'profile' && w.subject_id === profileId;
  return w.subject_kind === 'tenant' && (w.subject_id === null || w.subject_id === tenantId);
}

/**
 * The layer the evaluator matched a rule in, as the contract's DecidingRule names it. The
 * profile layer uses the rules whose subject is the chosen profile, a platform profile's
 * included; the platform and tenant layers use the others.
 */
export function ruleLayer(r: Rule): 'platform' | 'tenant' | 'profile' {
  if (r.subject_kind === 'profile') return 'profile';
  return r.tenant_id === null ? 'platform' : 'tenant';
}

/**
 * What the executor would decide, as the caller in the tenant. Writes nothing. The
 * deciding rule (with its layer) and whitelist entry come back whole, as the core sends them.
 */
export function decide(db: FixtureDb, input: DecideInput): SimulateResult {
  const r = decideIds(db, input);
  const rule = r.rule_id ? db.rules.find((x) => x.id === r.rule_id) : undefined;
  const entry = r.whitelist_entry_id ? db.whitelist.find((x) => x.id === r.whitelist_entry_id) : undefined;
  const secondary = r.secondary_whitelist_entry_id ? db.whitelist.find((x) => x.id === r.secondary_whitelist_entry_id) : undefined;
  return {
    ...r,
    rule: rule ? { ...rule, layer: ruleLayer(rule) } : null,
    whitelist_entry: entry ?? null,
    secondary_whitelist_entry: secondary ?? null,
  };
}

function decideIds(db: FixtureDb, input: DecideInput): SimulateResult {
  const { tenantId, request } = input;
  let personId = input.personId;
  const strict = input.strictFlags ?? true;
  const now = input.now ?? Date.now();
  const out = blank();
  const args = request.args;
  const hints = request.hints ?? {};

  const refuse = (reason: string) => ({ ...out, decision: 'refused' as const, decision_source: 'grammar' as const, decision_reason: reason, exit_code: EXIT.refused });
  const deny = (source: SimulateResult['decision_source'], reason: string) => ({ ...out, decision: 'deny' as const, decision_source: source, decision_reason: reason, exit_code: EXIT.denied });

  const packId = args[0] ?? '';
  const pack = db.packs.find((p) => p.id === packId);
  if (!pack) return refuse(`"${packId}" is not an integration the gateway knows. Run tg --help for the list.`);
  out.pack_id = pack.id;

  // The longest command path that the words start with.
  const words: string[] = [];
  for (const a of args.slice(1)) {
    if (a.startsWith('-')) break;
    words.push(a);
  }
  const candidates = db.commands
    .filter((c) => c.pack_id === pack.id && c.review_state !== 'removed')
    .filter((c) => {
      const p = c.path.split(' ');
      return p.length <= words.length && p.every((w, i) => w === words[i]);
    })
    .sort((a, b) => b.path.split(' ').length - a.path.split(' ').length);
  const cmd = candidates[0];
  if (!cmd) return refuse(`"${[pack.id, ...words].join(' ')}" is not in the ${pack.id} grammar. Accepted commands are listed in tg ${pack.id} --help.`);
  out.command_path = cmd.path;
  out.target_kind = cmd.target_args.kind;
  out.secondary_target_kind = cmd.target_args.secondary?.kind ?? null;

  // Flags and positional values after the path.
  const rest = args.slice(1 + cmd.path.split(' ').length);
  const flags = new Map<string, string | true>();
  const positional: string[] = [];
  // Required bool flags given as --flag=false: missing_argument, as the core.
  const falseBools = new Set<string>();
  // A grammar with at_files (rd, m365): the backend reads a value starting with "@" as a local
  // file's name, so the core refuses it, without quoting the value. The contract does not say
  // which grammars have it, so the mock keeps the list (MOCK_AT_FILES_PACKS).
  const atFiles = MOCK_AT_FILES_PACKS.includes(pack.id);
  const atRefusal = (what: string) => refuse(`${what}: the value starts with @, which this backend reads as the name of a local file`);
  for (let i = 0; i < rest.length; i++) {
    const tok = rest[i] ?? '';
    if (!tok.startsWith('-')) {
      if (atFiles && tok.startsWith('@')) return atRefusal(`argument ${cmd.schema.arguments[positional.length]?.name ?? positional.length + 1}`);
      positional.push(tok);
      continue;
    }
    const [name, inline] = tok.includes('=') ? [tok.slice(0, tok.indexOf('=')), tok.slice(tok.indexOf('=') + 1)] : [tok, undefined];
    const spec = findFlag(cmd, name);
    if (!spec) {
      if (strict) return refuse(`${name} is not a flag of ${pack.id} ${cmd.path}.`);
      const next = rest[i + 1];
      if (inline !== undefined) flags.set(name, inline);
      else if (next !== undefined && !next.startsWith('-')) {
        flags.set(name, next);
        i++;
      } else flags.set(name, true);
      continue;
    }
    if (spec.forbidden) return refuse(`${spec.long} is refused by the gateway: ${spec.forbidden}`);
    // Generated history records the value the gateway itself set.
    if (spec.gateway_only && strict) return refuse(`${spec.long} is set by the gateway; a caller may not set it.`);
    if (spec.type === 'bool') {
      flags.set(spec.long, true);
      if (inline === 'false') falseBools.add(spec.long);
      else falseBools.delete(spec.long);
      continue;
    }
    const value = inline ?? rest[i + 1];
    if (value === undefined) return refuse(`${spec.long} needs a value.`);
    if (inline === undefined) i++;
    if (atFiles && value.startsWith('@')) return atRefusal(spec.long);
    if (spec.type === 'enum' && spec.values && !spec.values.includes(value)) return refuse(`${spec.long} must be one of ${spec.values.join(', ')}.`);
    flags.set(spec.long, value);
  }
  // A flag the grammar requires, as the core's checkRequiredFlags.
  for (const spec of cmd.schema.flags) {
    if (!spec.required) continue;
    if (!flags.has(spec.long)) return refuse(`${spec.long} is required`);
    if (spec.type === 'bool' && falseBools.has(spec.long)) return refuse(`${spec.long} is required and must be true`);
  }

  // A scope token: its session's person, tenant and profile, the scope and every scope above.
  let chain: MockScope[] = [];
  if (request.scope) {
    const sc = db.scopes.find((x) => x.id === request.scope && x.tenant_id === tenantId);
    if (!sc) return deny('gateway', `There is no scope ${request.scope} in this tenant.`);
    chain = scopeChain(db, sc);
    out.scope_id = sc.id;
    personId = sc.person_id;
    const unusable = chain.find((x) => scopeStatus(x, now) === 'revoked' || scopeStatus(x, now) === 'expired');
    if (unusable) {
      return deny(
        'scope',
        unusable === sc ? `The scope is ${scopeStatus(sc, now)}.` : `A scope above this one (${unusable.id}) is ${scopeStatus(unusable, now)}.`,
      );
    }
    const session = db.sessions.find((x) => x.id === sc.session_id);
    if (session?.revoked_at) return deny('scope', 'The session this scope descends from was revoked.');
  }

  // The environment: --env, else TG_ENV (ignored by a pack without environments). Under a
  // scope with an environment, a request that names none uses it.
  const hasEnv = pack.has_environments;
  if (request.environment && !hasEnv) return deny('gateway', `${pack.id} has no environments, so --env is refused.`);
  const scopeEnv = chain.length ? chainEnvironment(chain) : null;
  const scopeEnvName = scopeEnv ? (db.environments.find((e) => e.id === scopeEnv)?.label ?? '') : '';
  const envName = hasEnv ? request.environment || request.environment_var || scopeEnvName : '';
  const env = envName ? matchEnvironment(db.environments, envName) : undefined;
  if (envName && !env) return deny('gateway', `There is no environment "${envName}".`);
  out.environment_id = env?.id ?? null;

  // The profile: TG_PROFILE, else the stored one when this is the default tenant.
  const prefs = db.preferences[personId];
  let profile: MockProfile | undefined;
  const scopeSession = chain.length ? db.sessions.find((x) => x.id === chain[0]!.session_id) : undefined;
  if (chain.length) {
    profile = scopeSession?.profile_id ? db.profiles.find((p) => p.id === scopeSession.profile_id) : undefined;
    if (request.profile && request.profile !== profile?.name && request.profile !== profile?.id) {
      return deny('gateway', `Under a scope the profile is its session's${profile ? ` (${profile.name})` : ' (none)'}; TG_PROFILE names another.`);
    }
  } else if (request.profile) {
    profile = resolveProfile(db, tenantId, request.profile);
    if (!profile) return deny('gateway', `This tenant may not use a profile "${request.profile}".`);
  } else if (prefs?.default_tenant_id === tenantId && prefs.default_profile_id) {
    profile = db.profiles.find((p) => p.id === prefs.default_profile_id);
    if (profile) out.messages.push(`Using your stored profile ${profile.name} (tg use --profile).`);
  }
  if (profile?.status === 'disabled') return deny('gateway', `The profile ${profile.name} is disabled.`);
  out.profile_id = profile?.id ?? null;

  // The connection for the pack and environment.
  const conns = db.connections.filter((c) => c.tenant_id === tenantId && c.pack_id === pack.id && c.status === 'active');
  let conn: Connection | undefined = env ? conns.find((c) => c.environment_id === env.id) : conns.find((c) => c.environment_id === null);
  if (!conn && !env && conns.length === 1) conn = conns[0];
  if (!conn) {
    return deny('gateway', env ? `This tenant has no active ${pack.id} connection in ${env.label}.` : `This tenant has no active ${pack.id} connection${hasEnv ? '; choose an environment with --env or TG_ENV' : ''}.`);
  }
  out.connection_id = conn.id;
  out.environment_id = conn.environment_id;

  if (cmd.operation !== 'read' && cmd.operation !== 'write') return deny('read_only', `${pack.id} ${cmd.path} is a ${cmd.operation} command. Only read and write commands run.`);
  // D146: a write runs only where the pack's writes are on at this core.
  if (cmd.operation === 'write' && !db.writePacks.includes(pack.id)) {
    return deny('write_class', `${pack.id} ${cmd.path} is a write command, and writes are off for ${pack.id} on this core.`);
  }
  // D146: a read entry lets reads reach a target, a write entry lets writes.
  const wantAccess = cmd.operation === 'write' ? 'write' : 'read';

  const setting = db.settings.find((s) => s.tenant_id === tenantId && s.pack_id === pack.id && s.command_path === cmd.path);
  if (!setting?.enabled) return deny('command_setting', `"${pack.id} ${cmd.path}" is not enabled for this tenant.`);
  if (cmd.review_state === 'new' || cmd.review_state === 'changed') {
    return deny('command_setting', `"${pack.id} ${cmd.path}" changed after it was enabled and must be reviewed again.`);
  }

  // Policy: the platform's layer, the tenant's, then the profile's. Each must allow.
  const platform = currentLayer(db, null, 'platform policy');
  const tenant = currentLayer(db, tenantId, 'tenant policy');
  const layers: { layer: Layer; kind: 'owner' | 'profile' }[] = [
    { layer: platform, kind: 'owner' },
    { layer: tenant, kind: 'owner' },
  ];
  if (profile) layers.push({ layer: currentLayer(db, profile.tenant_id, `profile ${profile.name}`), kind: 'profile' });

  let allowRule: Rule | null = null;
  let allowLayer: Layer | null = null;
  // Every matching allow rule of every layer: their constraints and limits apply together.
  const allowRules: Rule[] = [];
  for (const { layer, kind } of layers) {
    if (!layer.versionId) {
      return deny('policy', kind === 'profile' ? `The ${layer.name} has no policy to allow anything.` : `The ${layer.name} does not exist yet, so it allows nothing.`);
    }
    const matching = layer.rules.filter(
      (r) =>
        r.pack_id === pack.id &&
        commandPatternMatches(r.command_pattern, cmd.path) &&
        (r.environment_id === null || r.environment_id === out.environment_id) &&
        ruleApplies(r, tenantId, personId, profile?.id ?? null, kind),
    );
    const denyRule = matching.find((r) => r.effect === 'deny');
    if (denyRule) {
      return {
        ...deny('policy', `Denied by rule ${denyRule.position} of the ${layer.name} (version ${layer.versionNumber}): deny ${pack.id} "${denyRule.command_pattern}".`),
        policy_version_id: layer.versionId,
        rule_id: denyRule.id,
      };
    }
    const allow = matching.find((r) => r.effect === 'allow');
    if (!allow) {
      return {
        ...deny('policy', `No rule in the ${layer.name} (version ${layer.versionNumber}) allows ${pack.id} ${cmd.path}.`),
        policy_version_id: layer.versionId,
      };
    }
    allowRule = allow;
    allowLayer = layer;
    allowRules.push(...matching.filter((r) => r.effect === 'allow'));
  }

  // Whitelists: the platform's ceiling (when it has entries for the pack and kind), the
  // tenant's, and the profile's.
  let entry: WhitelistEntry | null = null;
  const kind = cmd.target_args.kind;
  if (kind) {
    const target = extractTarget(cmd, flags, positional, hints);
    out.target = target;
    if (!target) return { ...deny('whitelist', `No target for ${pack.id} ${cmd.path}: name the ${kind}. The gateway never lets a backend use its own default.`) };
    if (!isValidTarget(target)) return { ...deny('whitelist', `"${target}" is not a valid ${kind}.`), policy_version_id: tenant.versionId };
    // Primary entries only: a project or space entry (one with a parent) never names a target.
    const matches = (w: WhitelistEntry) =>
      w.pack_id === pack.id &&
      w.target_kind === kind &&
      w.parent_target === null &&
      w.access === wantAccess &&
      (w.environment_id === null || w.environment_id === out.environment_id) &&
      targetPatternMatches(w.pattern, target, kind);
    const platformEntries = platform.entries.filter((w) => w.pack_id === pack.id && w.target_kind === kind && w.parent_target === null && w.access === wantAccess && entryApplies(w, tenantId, null, 'owner'));
    if (platformEntries.length > 0 && !platformEntries.some(matches)) {
      return { ...deny('whitelist', `${kind} ${target} is outside the platform's whitelist for ${pack.id}.`), policy_version_id: platform.versionId };
    }
    const tenantEntry = tenant.entries.find((w) => entryApplies(w, tenantId, null, 'owner') && matches(w));
    if (!tenantEntry) return { ...deny('whitelist', `${kind} ${target} is not on this tenant's whitelist for ${pack.id}.`), policy_version_id: tenant.versionId };
    entry = tenantEntry;
    const profLayer = profile ? currentLayer(db, profile.tenant_id, `profile ${profile.name}`) : null;
    if (profile && profLayer) {
      const profEntry = profLayer.entries.find((w) => entryApplies(w, tenantId, profile.id, 'profile') && matches(w));
      if (!profEntry) return { ...deny('whitelist', `${kind} ${target} is not on the whitelist of profile ${profile.name}.`), policy_version_id: profLayer.versionId };
      entry = profEntry;
    }

    // The project or space inside the site (D56), as the core's secondaryDecision: a layer
    // with entries of the command's secondary kind for this site (in any environment) lets
    // the request through only with a matching one in its environment, "*" also when the
    // command names none; a layer with none does not narrow this level.
    const secKind = cmd.target_args.secondary?.kind;
    if (secKind) {
      const value = extractSecondary(cmd, flags, positional);
      out.secondary_target = value;
      const what = `${pack.id} ${cmd.path}`;
      const secLayers: { label: string; layer: Layer; applies: (w: WhitelistEntry) => boolean }[] = [
        { label: 'platform', layer: platform, applies: (w) => entryApplies(w, tenantId, null, 'owner') },
        { label: 'tenant', layer: tenant, applies: (w) => entryApplies(w, tenantId, null, 'owner') },
      ];
      if (profile && profLayer) secLayers.push({ label: `profile ${profile.name}`, layer: profLayer, applies: (w) => entryApplies(w, tenantId, profile.id, 'profile') });
      let secEntry: WhitelistEntry | null = null;
      for (const { label, layer, applies } of secLayers) {
        const listed = layer.entries.filter((w) => applies(w) && w.pack_id === pack.id && w.target_kind === secKind && w.parent_target === target);
        if (listed.length === 0) continue;
        const hit = listed.find((w) => (w.environment_id === null || w.environment_id === out.environment_id) && secondaryMatches(w.pattern, value));
        if (!hit) {
          const reason =
            value === null
              ? `the ${label} whitelist lists ${secKind}s for ${kind} ${target}, and ${what} names no ${secKind}; only an entry "*" for ${target} allows a command that names none`
              : `the ${label} whitelist does not allow ${what} on ${kind} ${target}, ${secKind} ${value}`;
          return { ...deny('whitelist', reason), policy_version_id: layer.versionId };
        }
        if (label !== 'platform') secEntry = hit;
      }
      out.secondary_whitelist_entry_id = secEntry?.id ?? null;
    }
    // Kept when a later step (the scope, a constraint) refuses the request (D56 wording).
    out.whitelist_entry_id = entry.id;
  }

  // The scope and every scope above it.
  if (chain.length) {
    for (const sc of chain) {
      if (!sc.allowed_commands.some((c) => c.pack_id === pack.id && commandPatternMatches(c.command_pattern, cmd.path))) {
        return deny('scope', `${pack.id} ${cmd.path} is outside the commands of scope ${sc.id}.`);
      }
      const targets = sc.allowed_targets.filter((t) => t.pack_id === pack.id);
      if (kind && targets.length > 0) {
        const ok = targets.some((t) => t.target_kind === kind && t.parent_target === null && out.target !== null && targetPatternMatches(t.pattern, out.target, kind));
        if (!ok) return deny('scope', `${kind} ${out.target} is outside the targets of scope ${sc.id}.`);
        const secKind = out.secondary_target_kind;
        const sec = secKind ? targets.filter((t) => t.target_kind === secKind && t.parent_target === out.target) : [];
        if (sec.length > 0 && !sec.some((t) => secondaryMatches(t.pattern, out.secondary_target))) {
          const named = out.secondary_target === null ? `no ${secKind}` : `${secKind} ${out.secondary_target}`;
          return deny('scope', `scope ${sc.id} does not allow ${pack.id} ${cmd.path} on ${kind} ${out.target} with ${named}`);
        }
      }
      if (hasEnv && sc.environment_id && sc.environment_id !== out.environment_id) {
        return deny('scope', `Scope ${sc.id} is for another environment.`);
      }
    }
    const own = chain[0]!;
    if (scopeStatus(own, now) === 'spent') {
      return { ...out, decision: 'limited', decision_source: 'scope', decision_reason: `The scope's budget of ${own.max_calls} calls is spent.`, exit_code: 122 };
    }
  }

  // Argument constraints of every matching allow rule (never quoting the caller's value).
  const argNames = cmd.schema.arguments.map((a) => a.name);
  const valueOf = (where: 'flags' | 'arguments', name: string): string | true | undefined =>
    where === 'flags' ? flags.get(name) : positional[argNames.indexOf(name)];
  const fills = new Map<string, string>();
  for (const r of allowRules) {
    for (const where of ['flags', 'arguments'] as const) {
      for (const [name, c] of Object.entries(r.argument_constraints[where] ?? {})) {
        const label = where === 'flags' ? name : `argument ${name}`;
        const refusal = checkConstraint(c, valueOf(where, name), label);
        if (refusal === 'fill') {
          const fill = String((c.absent as { fill: string | number }).fill);
          const key = `${where}:${name}`;
          if (fills.has(key) && fills.get(key) !== fill) {
            return { ...deny('policy', `argument_constraint: rules fill ${label} differently.`), rule_id: r.id, policy_version_id: r.policy_version_id };
          }
          fills.set(key, fill);
          continue;
        }
        if (refusal) return { ...deny('policy', `argument_constraint: ${refusal}`), rule_id: r.id, policy_version_id: r.policy_version_id };
      }
    }
  }
  if (fills.size) out.messages.push(`The gateway fills ${[...fills.keys()].map((k) => k.split(':')[1]).join(', ')} as the policy says.`);

  // Limits: the strictest of every matching allow rule, recorded when a rule sets any.
  const limited = allowRules.filter((r) => Object.keys(r.limits).length > 0);
  if (limited.length) {
    const eff: EffectiveLimits = {};
    for (const r of limited) {
      const l = r.limits;
      if (l.timeout_seconds !== undefined) eff.timeout_seconds = Math.min(eff.timeout_seconds ?? Infinity, l.timeout_seconds);
      if (l.max_output_bytes !== undefined) eff.max_output_bytes = Math.min(eff.max_output_bytes ?? Infinity, l.max_output_bytes);
      if (l.concurrency !== undefined) (eff.concurrency ??= []).push({ rule_id: r.id, max: l.concurrency });
      if (l.rate) (eff.rates ??= []).push({ rule_id: r.id, calls: l.rate.calls, window_seconds: l.rate.window_seconds });
    }
    out.effective_limits = eff;
  }

  return {
    ...out,
    decision: 'allow',
    decision_source: 'policy',
    decision_reason: `Allowed by rule ${allowRule?.position} of the ${allowLayer?.name} (version ${allowLayer?.versionNumber}): allow ${pack.id} "${allowRule?.command_pattern}".`,
    exit_code: EXIT.ok,
    would_run: true,
    policy_version_id: allowLayer?.versionId ?? null,
    rule_id: allowRule?.id ?? null,
    whitelist_entry_id: entry?.id ?? null,
  };
}

/**
 * Checks one constraint against what the request carries. Returns null when it passes,
 * 'fill' when the gateway fills the absent value, or the refusal (naming the bound, never
 * the caller's value).
 */
function checkConstraint(c: Constraint, value: string | true | undefined, label: string): string | null | 'fill' {
  if (c.forbidden) return value === undefined ? null : `${label} may not be given.`;
  if (c.fixed !== undefined) return value === undefined ? null : `${label} is set by the gateway; it may not be given.`;
  if (value === undefined) {
    const bounded = c.values !== undefined || c.min !== undefined || c.max !== undefined;
    if (!bounded) return null;
    if (c.absent && c.absent !== 'refuse') return 'fill';
    return `policy requires ${label}, ${boundText(c)}.`;
  }
  const v = value === true ? 'true' : value;
  if (c.values && !c.values.map(String).includes(v)) return `${label} must be ${boundText(c)}.`;
  if (c.min !== undefined && !(Number(v) >= c.min)) return `${label} must be ${boundText(c)}.`;
  if (c.max !== undefined && !(Number(v) <= c.max)) return `${label} must be ${boundText(c)}.`;
  if (c.max_length !== undefined && [...v].length > c.max_length) return `${label} may be at most ${c.max_length} characters.`;
  return null;
}

export function boundText(c: Constraint): string {
  if (c.values) return `one of ${c.values.join(', ')}`;
  if (c.min !== undefined && c.max !== undefined) return `${c.min} to ${c.max}`;
  if (c.min !== undefined) return `at least ${c.min}`;
  if (c.max !== undefined) return `at most ${c.max}`;
  return 'within its bounds';
}

/**
 * Whether every policy layer of a session (platform, tenant, the session's profile)
 * allows a command in an environment: what creating a scope checks for each command a
 * pattern covers. A version-ranged allow does not count here (architecture.md section 7).
 */
export function policyAllowsCommand(
  db: FixtureDb,
  q: { tenantId: string; personId: string; profileId: string | null; packId: string; path: string; environmentId: string | null },
): boolean {
  const layers: { layer: Layer; kind: 'owner' | 'profile' }[] = [
    { layer: currentLayer(db, null, ''), kind: 'owner' },
    { layer: currentLayer(db, q.tenantId, ''), kind: 'owner' },
  ];
  const profile = q.profileId ? db.profiles.find((p) => p.id === q.profileId) : undefined;
  if (profile) layers.push({ layer: currentLayer(db, profile.tenant_id, ''), kind: 'profile' });
  return layers.every(({ layer, kind }) => {
    if (!layer.versionId) return false;
    const matching = layer.rules.filter(
      (r) =>
        r.pack_id === q.packId &&
        commandPatternMatches(r.command_pattern, q.path) &&
        (r.environment_id === null || r.environment_id === q.environmentId) &&
        ruleApplies(r, q.tenantId, q.personId, profile?.id ?? null, kind),
    );
    if (matching.some((r) => r.effect === 'deny')) return false;
    return matching.some((r) => r.effect === 'allow' && r.version_range === null);
  });
}
