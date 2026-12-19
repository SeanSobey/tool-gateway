// In-memory implementation of ApiClient. It serves fabricated fixtures with realistic
// latency, applies the rules the core applies (who may call what, enable rules, reasons,
// policy versions, cursor paging, filters) and keeps writes in memory until the page
// reloads. It answers with the contract's error codes, so screens show the same plain
// words against the mock and the core.

import { ApiError, type ApiClient } from '../client';
import type {
  AuditEvent,
  AuditPage,
  AuditVerifyResult,
  BackendVersion,
  CatalogCommand,
  CatalogCommandPage,
  Command,
  CommandListParams,
  CommandSetting,
  CommandSettingChange,
  Connection,
  ConnectionCreate,
  ConnectionPage,
  ConnectionUpdate,
  CredentialCreate,
  CredentialPage,
  CredentialRef,
  CredentialSecret,
  DashboardSummary,
  DefaultProfileChange,
  DefaultTenantChange,
  Environment,
  EnvironmentCreate,
  EnvironmentDescribeChange,
  EnvironmentLabelChange,
  EnvironmentList,
  EnvironmentListParams,
  EnvironmentMove,
  EnvironmentProductionChange,
  EnvironmentRef,
  Execution,
  ExecutionDetail,
  ExecutionFilter,
  ExecutionPage,
  Id,
  IntegrationPage,
  Me,
  Member,
  MemberAdd,
  MemberPage,
  MemberRoleChange,
  OnboardingApply,
  OnboardingInput,
  OnboardingPlan,
  OnboardingResult,
  OnboardingRotate,
  OnboardingRotation,
  OnboardingStatusList,
  OnboardingStatusParams,
  OnboardingTargets,
  OnboardingTargetsRequest,
  OnboardingVerify,
  OnboardingVerifyRequest,
  Page,
  PageParams,
  PolicyDetail,
  PolicyOwner,
  PolicyRollback,
  PolicyVersion,
  PolicyVersionPage,
  Profile,
  ProfileCreate,
  ProfilePage,
  RuleCreate,
  Scope,
  ScopeCreate,
  ScopeCreated,
  ScopePage,
  ScopeRevoked,
  Session,
  SessionRevoked,
  SimulateRequest,
  SimulateResult,
  Tenant,
  TenantPage,
  ToolsSyncRequest,
  ToolsSyncResult,
  WhitelistEntry,
  WhitelistEntryCreate,
} from '../types';
import { canEnable, needsReason, validateNote, validateReason } from '../../lib/catalog';
import {
  commandPatternMatches,
  normaliseConstraints,
  targetPatternCovers,
  targetPatternMatches,
  validateCommandPattern,
  validateLimits,
  validateSecondaryPattern,
  validateTargetPattern,
  validateVersionRange,
  validateWriteEntry,
} from '../../lib/policy';
import { secondaryKinds } from '../../lib/targets';
import { chainEnvironment, currentLayer, decide, policyAllowsCommand, resolveProfile, scopeChain, scopeStatus } from './engine';
import {
  createExecutionGenerator,
  createFixtures,
  draftsOf,
  expectedHash,
  matchEnvironment,
  MOCK_ENV_FILE_DIRS,
  MOCK_LOCK_FILE,
  MOCK_LOCK_PROBLEMS,
  MOCK_PACK_CREDENTIALS,
  MOCK_PLATFORM,
  mockInstallPath,
  type MockLockEntry,
  nextId,
  prng,
  writeAudit,
  writeVersion,
  type EntryDraft,
  type FixtureDb,
  type MockProfile,
  type MockScope,
  chainHash,
  personName,
  type RuleDraft,
} from './fixtures';
import { MockOnboarding } from './onboarding';

export type MockOperation = keyof Omit<ApiClient, 'mode'>;

export interface MockOptions {
  /** Latency range in ms. [0, 0] answers on the next tick. */
  latency?: [number, number];
  /** Clock, injectable so tests do not depend on real time. */
  now?: () => number;
  /**
   * When true, new executions are generated as the clock moves on (one every few
   * seconds per active tenant), so the dashboard's live feed has something to show.
   */
  liveTraffic?: boolean;
  /** The person the mock treats as signed in. Alex Example is a platform administrator. */
  actorId?: Id;
}

type Rule_ = 'tenant-member' | 'tenant-admin' | 'platform-admin';

const DEFAULT_LIMIT = 25;
const MAX_LIMIT = 200;
const LIVE_INTERVAL_MS = 4_000;

export function encodeCursor(offset: number): string {
  return btoa(`o:${offset}`);
}

export function decodeCursor(cursor: string | null | undefined): number {
  if (!cursor) return 0;
  try {
    const raw = atob(cursor);
    const m = /^o:(\d+)$/.exec(raw);
    if (m?.[1]) return Number(m[1]);
  } catch {
    /* fall through */
  }
  throw new ApiError(400, 'invalid_cursor', 'The cursor is not valid. Start again from the first page.');
}

export function pageOf<T>(items: T[], cursor: string | null | undefined, limit: number | undefined): Page<T> {
  const lim = Math.min(Math.max(limit ?? DEFAULT_LIMIT, 1), MAX_LIMIT);
  const start = decodeCursor(cursor);
  const slice = items.slice(start, start + lim);
  const next = start + lim < items.length ? encodeCursor(start + lim) : null;
  return { items: slice, next_cursor: next };
}

function clone<T>(v: T): T {
  return structuredClone(v);
}

// The value formats the core checks secondary entries against (docs/pack-format.md 4.1).
const FORMATS: Record<string, RegExp> = {
  'atlassian-site': /^(?=.{1,253}$)[a-z0-9](?:[a-z0-9-]*[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]*[a-z0-9])?)*$/,
  'jira-project': /^(?=.{1,100}$)[A-Z][A-Z0-9_]*$/,
  'confluence-space': /^~?[A-Za-z0-9_:-]+$/,
  // (internal/grammar/formats.go): a Grafana datasource uid, a Rundeck
  // project, a Teams team's id (a lower-case GUID) and a Teams channel's id.
  'grafana-uid': /^[A-Za-z0-9_][A-Za-z0-9_-]{0,39}$/,
  'rundeck-project': /^[A-Za-z0-9_+][A-Za-z0-9_.+-]{0,99}$/,
  guid: /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/,
  'teams-channel-id': /^19:[A-Za-z0-9_-]{1,200}@thread\.(?:tacv2|skype)$/,
};
// A jira-issue argument names its project's key (D56).
const VALUE_FORMAT: Record<string, string> = { 'jira-issue': 'jira-project' };

const fail = (status: number, code: string, message: string): never => {
  throw new ApiError(status, code, message);
};

/**
 * An optional reason (D54: enabling, disabling and reviewing a command): trimmed, at most
 * 500 characters, no control characters; missing or blank is recorded as empty.
 */
function optionalReason(reason: string | undefined): string {
  const r = (reason ?? '').trim();
  if (validateNote(r)) fail(422, 'invalid_reason', 'At most 500 characters, without control characters.');
  return r;
}

/**
 * What is wrong with an environment's label or description (D83), as the core's checks say it:
 * a control character, a line or paragraph separator, or a bidirectional-formatting character.
 * Null when nothing is.
 */
function environmentTextProblem(s: string): string | null {
  for (const ch of s) {
    const c = ch.codePointAt(0)!;
    if (c < 0x20 || (c >= 0x7f && c <= 0x9f)) return 'holds a control character';
    if (c === 0x2028 || c === 0x2029) return 'holds a line or paragraph separator';
    if (c === 0x061c || c === 0x200e || c === 0x200f || (c >= 0x202a && c <= 0x202e) || (c >= 0x2066 && c <= 0x2069)) {
      return 'holds a bidirectional-formatting character';
    }
  }
  return null;
}

function requireReason(reason: string | undefined): string {
  const r = (reason ?? '').trim();
  if (validateReason(r)) fail(422, 'reason_required', 'A reason of at least 8 characters is required.');
  return r;
}

/**
 * What the core's credential.CheckEnvFile says about an env file's path (D60), for the paths
 * the mock can judge without a disk: its shape, then whether it lies, by whole path elements
 * and without regard to case, inside a folder MOCK_ENV_FILE_DIRS lists. The core then also
 * opens the file and checks its real path; the mock takes any path that passes as readable.
 * As the core's normalizePath on Windows: forward slashes are the same path as backslashes
 * (C:/envs/x.env is C:\envs\x.env), and network and device paths are refused before that.
 */
export function envFileCheck(p: string): { path: string } | { problem: string } {
  const no = (problem: string) => ({ problem });
  if (p === '' || p.length > 1024) return no("the env file's path is empty or longer than 1024 characters");
  if (/[\u0000-\u001f\u007f]/.test(p)) return no("the env file's path holds a control character");
  if (/^(\\|\/\/|\/\\)/.test(p)) return no("the env file's path is a network or device path; only a local path is allowed");
  const q = p.replace(/\//g, '\\');
  if (!/^[A-Za-z]:\\/.test(q)) return no("the env file's path must be absolute");
  const parts = q.slice(3).split('\\');
  for (let i = 0; i < parts.length; i++) {
    const part = parts[i];
    if (part === '.' || part === '..') return no(`the env file's path holds a "${part}" part; give the path without it`);
    if (part === '' && i === parts.length - 1) return no("the env file's path ends with a separator; leave it out");
    if (part === '') return no("the env file's path holds a doubled separator");
  }
  const lower = q.toLowerCase();
  const inside = MOCK_ENV_FILE_DIRS.some((d) => lower.startsWith(`${d.toLowerCase()}\\`));
  if (!inside) {
    return no('the env file is not inside a folder credentials.env_file_dirs in config.yaml lists (checked on the path as given, then on its real path with links and junctions resolved)');
  }
  return { path: q };
}

/** What the core's credential.CheckSecret says about a value. The message never quotes it. */
function secretProblem(v: string): string | null {
  // D134: only white space is no secret, as an empty value is.
  if (!v.trim()) return 'the secret is empty';
  if (new TextEncoder().encode(v).length > 8192) return 'the secret is longer than 8192 bytes';
  if (/[\uD800-\uDBFF](?![\uDC00-\uDFFF])|(?<![\uD800-\uDBFF])[\uDC00-\uDFFF]/.test(v)) return 'the secret is not valid UTF-8';
  if (/[\u0000-\u001f\u007f-\u009f]/.test(v)) return 'the secret holds a control character';
  return null;
}

const NAME_RE = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/;
const PROFILE_NAME_RE = /^[a-z0-9][a-z0-9._-]{0,63}$/;
const UPSTREAM_RE = /^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)*(:\d{1,5})?$/;

export class MockApiClient implements ApiClient {
  readonly mode = 'mock' as const;
  private db: FixtureDb;
  private readonly latency: [number, number];
  private readonly now: () => number;
  private readonly liveTraffic: boolean;
  private readonly actorId: Id;
  private readonly jitter = prng(99);
  private readonly gen: ReturnType<typeof createExecutionGenerator>;
  private lastLiveAt: number;
  private failing: 'all' | Set<MockOperation> | null = null;

  constructor(opts: MockOptions = {}) {
    this.now = opts.now ?? (() => Date.now());
    this.latency = opts.latency ?? [180, 520];
    this.liveTraffic = opts.liveTraffic ?? false;
    this.actorId = opts.actorId ?? 'p-alex';
    this.db = createFixtures(this.now());
    this.gen = createExecutionGenerator(this.db, 4242);
    this.lastLiveAt = this.now();
    this.mySession();
    const self = this;
    this.onboarding = new MockOnboarding({
      get db() {
        return self.db;
      },
      actorId: this.actorId,
      get mode() {
        return self.coreMode;
      },
      get store() {
        return self.store;
      },
      isPlatformAdmin: () => self.me().is_platform_admin,
      iso: () => self.iso(),
      now: () => self.now(),
      audit: (e) => self.audit(e),
      checkTargetLevel: (packId, kind, parent, pattern) => self.checkTargetLevel(packId, kind, parent, pattern),
      envFileCheck,
      runOutcome: (packId) => (self.failingRuns.has(packId) ? 'failing' : 'ok'),
      upstreamValid: (host) => UPSTREAM_RE.test(host) && !host.includes('://'),
    });
  }

  private readonly onboarding: MockOnboarding;
  private coreMode: 'local' | 'docker' = 'local';
  private readonly failingRuns = new Set<string>();

  /**
   * The core's mode (D72): `local` (the default: a Windows machine with the Credential
   * Manager and env_file_dirs) or `docker` (a container with a volume store: every pack takes a
   * reference, m365 is refused). Onboarding and the secret route follow it.
   */
  simulateCoreMode(mode: 'local' | 'docker'): void {
    this.coreMode = mode;
  }

  /** Makes the backend of a pack fail (exit 1) when an onboarding read is allowed to run. */
  simulateOnboardingRun(packId: string, outcome: 'ok' | 'failing'): void {
    if (outcome === 'failing') this.failingRuns.add(packId);
    else this.failingRuns.delete(packId);
  }

  /**
   * The session this browser holds: the actor's live one, issued in their default tenant
   * when there is none (as the client asks for a new one after a revocation).
   */
  private mySession(): Session | null {
    const live = this.db.sessions.find((s) => s.person_id === this.actorId && !s.revoked_at && Date.parse(s.expires_at ?? '') > this.now());
    if (live) return live;
    const tenant = this.db.preferences[this.actorId]?.default_tenant_id ?? this.db.memberships.find((m) => m.person_id === this.actorId && !m.until)?.tenant_id;
    if (!tenant) return null;
    const s: Session = {
      id: nextId(this.db, 'ses'),
      tenant_id: tenant,
      person_id: this.actorId,
      profile_id: null,
      client_kind: 'other',
      started_at: this.iso(),
      expires_at: new Date(this.now() + 12 * 3_600_000).toISOString(),
      revoked_at: null,
    };
    this.db.sessions.push(s);
    return s;
  }

  // ---- controls for previews and tests (not part of ApiClient) -------------

  /** Make every call, or the named calls, fail with a 503 until cleared. */
  simulateFailure(which: 'all' | MockOperation[] | null): void {
    this.failing = which === null ? null : which === 'all' ? 'all' : new Set(which);
  }

  get failureMode(): 'all' | 'some' | null {
    return this.failing === null ? null : this.failing === 'all' ? 'all' : 'some';
  }

  /**
   * Writes on (or off) for a pack at this core (config.yaml `writes.enabled`, D146). A fresh
   * core has them off, so enabling a write command is refused with 409 until this is called.
   */
  simulateWritesOn(packId: string, on = true): void {
    const has = this.db.writePacks.includes(packId);
    if (on && !has) this.db.writePacks.push(packId);
    if (!on && has) this.db.writePacks = this.db.writePacks.filter((p) => p !== packId);
  }

  /**
   * Gives an existing execution the fields of a write that ran (D146, D149): what it made and
   * the content values it sent (lengths and digests only). For previews and tests.
   */
  simulateWriteResult(
    executionId: Id,
    result: { ref: string | null; url: string | null; content?: { flag: string; bytes: number }[] },
  ): void {
    const ex = this.db.executions.find((e) => e.id === executionId);
    if (!ex) return;
    ex.result_ref = result.ref;
    ex.result_url = result.url;
    ex.content = result.content ? result.content.map((c) => ({ ...c, sha256: `sha256:${'0'.repeat(64)}` })) : null;
  }

  /** As if a new grammar changed a command after the screen loaded it. */
  markCommandChanged(packId: string, path: string): void {
    const cmd = this.db.commands.find((c) => c.pack_id === packId && c.path === path);
    if (cmd) cmd.review_state = 'changed';
  }

  /**
   * The Windows Credential Manager as the core sees it: `refuse` makes every write and
   * delete fail after the record is committed (502 `store_failed`); `unavailable` is a core
   * with no store at all (503 `store_unavailable`, as on Linux). The mock never keeps a
   * secret, so `null` (a working store) only records that it was set.
   */
  simulateCredentialStore(mode: 'refuse' | 'unavailable' | null): void {
    this.store = mode;
  }

  private store: 'refuse' | 'unavailable' | null = null;

  /** Breaks the audit chain at one row, so the verify screen has something to find. */
  tamperAudit(seq: number): void {
    const e = this.db.audit.find((x) => x.seq === seq);
    if (e) e.reason = `${e.reason} (edited)`;
  }

  // ---- plumbing -------------------------------------------------------------

  /** Requests started and not yet answered, and requests answered so far. Tests read these. */
  pending = 0;
  answered = 0;

  private async respond<T>(op: MockOperation, fn: () => T): Promise<T> {
    this.pending += 1;
    try {
      const [lo, hi] = this.latency;
      const delay = lo + (hi - lo) * this.jitter();
      await new Promise((r) => setTimeout(r, delay));
      if (this.failing === 'all' || (this.failing instanceof Set && this.failing.has(op))) {
        throw new ApiError(503, 'mock_unavailable', 'The gateway did not answer (simulated by the mock client).', 'mock-trace-0001');
      }
      return clone(fn());
    } finally {
      this.pending -= 1;
      this.answered += 1;
    }
  }

  private iso(): string {
    return new Date(this.now()).toISOString();
  }

  private me() {
    const p = this.db.people.find((x) => x.id === this.actorId);
    if (!p) return fail(401, 'unauthenticated', 'No session.');
    return p;
  }

  private membership(tenantId: Id) {
    return this.db.memberships.find((m) => m.tenant_id === tenantId && m.person_id === this.actorId && m.until === null);
  }

  /** The operation's x-tg-rule, as the core checks it. */
  private check(rule: Rule_, tenantId?: Id): void {
    const me = this.me();
    if (rule === 'platform-admin') {
      if (!me.is_platform_admin) fail(403, 'forbidden', 'Platform administrators only.');
      return;
    }
    const tenant = this.db.tenants.find((t) => t.id === tenantId);
    const ms = tenantId ? this.membership(tenantId) : undefined;
    if (!tenant || (!ms && !me.is_platform_admin)) fail(404, 'tenant_not_found', 'No such tenant.');
    if (rule === 'tenant-admin' && !me.is_platform_admin && ms?.role !== 'admin') {
      fail(403, 'forbidden', 'Tenant administrators only.');
    }
  }

  private checkOwner(owner: PolicyOwner, write: boolean): string | null {
    if (owner.kind === 'platform') {
      this.check('platform-admin');
      return null;
    }
    this.check(write ? 'tenant-admin' : 'tenant-member', owner.tenantId);
    return owner.tenantId;
  }

  private audit(e: Omit<AuditEvent, 'seq' | 'id' | 'prev_hash' | 'hash' | 'at' | 'actor_person_id' | 'actor'>): void {
    writeAudit(this.db, { ...e, actor_person_id: this.actorId, at: this.iso() });
  }

  /** Adds executions for the time that passed since the last call. */
  private advanceTraffic(): void {
    if (!this.liveTraffic) return;
    const now = this.now();
    let added = 0;
    while (this.lastLiveAt + LIVE_INTERVAL_MS <= now && added < 20) {
      this.lastLiveAt += LIVE_INTERVAL_MS + Math.round(this.jitter() * 2_000);
      const tenant = this.jitter() < 0.8 ? this.db.tenants[0] : this.db.tenants[1];
      if (tenant) this.db.executions.unshift(this.gen.make(tenant.id, Math.min(this.lastLiveAt, now)));
      added += 1;
    }
    if (added === 20) this.lastLiveAt = now;
  }

  private catalogFor(tenantId: Id): CatalogCommand[] {
    return this.db.commands
      .map((c) => ({
        ...c,
        setting:
          this.db.settings.find((s) => s.tenant_id === tenantId && s.pack_id === c.pack_id && s.command_path === c.path) ?? null,
      }))
      .sort((a, b) => a.pack_id.localeCompare(b.pack_id) || a.path.localeCompare(b.path));
  }

  private filterExecutions(tenantId: Id, f: ExecutionFilter): Execution[] {
    const target = f.target?.trim().toLowerCase();
    return this.db.executions.filter(
      (e) =>
        e.tenant_id === tenantId &&
        (!f.started_after || e.started_at >= f.started_after) &&
        (!f.started_before || e.started_at < f.started_before) &&
        (!f.pack_id || e.pack_id === f.pack_id) &&
        (!f.command_path || e.command_path === f.command_path) &&
        (!f.decision || e.decision === f.decision) &&
        (!f.status || e.status === f.status) &&
        (!f.person_id || e.person_id === f.person_id) &&
        // Either target: the target, or the project or space inside it (D56).
        (!target || (e.target ?? '').toLowerCase().includes(target) || (e.secondary_target ?? '').toLowerCase().includes(target)),
    );
  }

  private memberOf(tenantId: Id, personId: Id): Member | null {
    const ms = this.db.memberships.find((m) => m.tenant_id === tenantId && m.person_id === personId && m.until === null);
    const p = this.db.people.find((x) => x.id === personId);
    return ms && p ? { ...p, role: ms.role, since: ms.since, until: ms.until } : null;
  }

  private hasEnvironments(packId: string): boolean {
    return this.db.packs.find((p) => p.id === packId)?.has_environments === true;
  }

  private findTenantRef(ref: string): Tenant | undefined {
    return this.db.tenants.find((t) => t.id === ref || t.name === ref);
  }

  private findEnvironment(ref: string | undefined) {
    if (!ref) return null;
    return matchEnvironment(this.db.environments, ref) ?? fail(422, 'unknown_environment', 'No such environment.');
  }

  // ---- me ----------------------------------------------------------------------

  getMe(): Promise<Me> {
    return this.respond('getMe', () => {
      const person = this.me();
      const prefs = this.db.preferences[person.id] ?? { default_tenant_id: null, default_profile_id: null };
      const memberships = this.db.memberships
        .filter((m) => m.person_id === person.id && m.until === null)
        .map((m) => ({ tenant: this.db.tenants.find((t) => t.id === m.tenant_id)!, role: m.role, since: m.since }));
      const selected = this.db.tenants.find((t) => t.id === prefs.default_tenant_id) ?? null;
      return {
        person,
        memberships,
        default_tenant_id: prefs.default_tenant_id,
        default_profile_id: prefs.default_profile_id,
        selected_tenant: selected,
        selected_by: selected ? 'default' : null,
        selected_error: selected ? null : 'No default tenant: choose one with tg use.',
        session: this.mySession(),
        scope: null,
      };
    });
  }

  setDefaultTenant(change: DefaultTenantChange): Promise<Tenant> {
    return this.respond('setDefaultTenant', () => {
      const person = this.me();
      const t = this.findTenantRef(change.tenant);
      if (!t || !this.membership(t.id)) return fail(404, 'tenant_not_found', 'No such tenant, or you are not a member.');
      const prefs = (this.db.preferences[person.id] ??= { default_tenant_id: null, default_profile_id: null });
      if (prefs.default_tenant_id !== t.id) {
        const before = prefs.default_tenant_id;
        prefs.default_tenant_id = t.id;
        const reason = change.reason?.trim() || 'chosen with tg use';
        this.audit({ tenant_id: null, action: 'person.default_tenant.set', object_kind: 'person', object_id: person.id, before: { default_tenant_id: before }, after: { default_tenant_id: t.id }, reason });
        if (prefs.default_profile_id) {
          this.audit({ tenant_id: null, action: 'person.default_profile.set', object_kind: 'person', object_id: person.id, before: { default_profile_id: prefs.default_profile_id }, after: { default_profile_id: null }, reason: 'default tenant changed' });
          prefs.default_profile_id = null;
        }
      }
      return t;
    });
  }

  setDefaultProfile(change: DefaultProfileChange): Promise<{ default_profile: Profile | null }> {
    return this.respond('setDefaultProfile', () => {
      const person = this.me();
      const prefs = (this.db.preferences[person.id] ??= { default_tenant_id: null, default_profile_id: null });
      if (!prefs.default_tenant_id) return fail(409, 'no_default_tenant', 'Choose a default tenant first.');
      let profile: MockProfile | undefined;
      if (change.profile !== '') {
        profile = resolveProfile(this.db, prefs.default_tenant_id, change.profile);
        if (!profile) return fail(404, 'profile_not_found', 'No such profile in the default tenant.');
        if (profile.status !== 'active') return fail(409, 'profile_disabled', 'That profile is disabled.');
      }
      const next = profile?.id ?? null;
      if (prefs.default_profile_id !== next) {
        this.audit({ tenant_id: null, action: 'person.default_profile.set', object_kind: 'person', object_id: person.id, before: { default_profile_id: prefs.default_profile_id }, after: { default_profile_id: next }, reason: change.reason?.trim() || 'chosen with tg use --profile' });
        prefs.default_profile_id = next;
      }
      return { default_profile: profile ? { ...profile, rules: null, whitelist: null } : null };
    });
  }

  // ---- tenants and people ----------------------------------------------------------

  listTenants(params: PageParams = {}): Promise<TenantPage> {
    return this.respond('listTenants', () => {
      const me = this.me();
      const tenants = me.is_platform_admin ? this.db.tenants : this.db.tenants.filter((t) => this.membership(t.id));
      return pageOf(tenants, params.cursor, params.limit);
    });
  }

  listPeople(tenantId: Id, params: PageParams = {}): Promise<MemberPage> {
    return this.respond('listPeople', () => {
      this.check('tenant-member', tenantId);
      const members = this.db.memberships
        .filter((m) => m.tenant_id === tenantId && m.until === null)
        .map((m) => this.memberOf(tenantId, m.person_id)!)
        .sort((a, b) => a.display_name.localeCompare(b.display_name));
      return pageOf(members, params.cursor, params.limit);
    });
  }

  addMember(tenantId: Id, body: MemberAdd): Promise<Member> {
    return this.respond('addMember', () => {
      this.check('tenant-admin', tenantId);
      const reason = requireReason(body.reason);
      const ext = (body.external_id ?? '').trim();
      if (ext.length < 1 || ext.length > 256 || /\s/.test(ext)) return fail(422, 'invalid_external_id', 'The login name is not valid.');
      const role = body.role ?? 'member';
      if (role !== 'member' && role !== 'admin') return fail(422, 'invalid_role', 'Role must be member or admin.');
      let person = this.db.people.find((p) => p.external_id === ext);
      if (!person) {
        const name = (body.display_name ?? '').trim();
        if (!name) return fail(422, 'display_name_required', 'This person is new: give a display name.');
        if (name.length > 128) return fail(422, 'invalid_display_name', 'The display name is too long.');
        person = { id: nextId(this.db, 'p'), display_name: name, external_id: ext, is_platform_admin: false, status: 'active' };
        this.db.people.push(person);
        this.audit({ tenant_id: null, action: 'person.create', object_kind: 'person', object_id: person.id, before: null, after: { external_id: ext, display_name: name }, reason });
      }
      if (this.memberOf(tenantId, person.id)) return fail(409, 'already_member', 'Already a member.');
      this.db.memberships.push({ person_id: person.id, tenant_id: tenantId, role, since: this.iso(), until: null });
      this.audit({ tenant_id: tenantId, action: 'membership.create', object_kind: 'membership', object_id: `${tenantId}/${person.id}`, before: null, after: { person_id: person.id, role }, reason });
      return this.memberOf(tenantId, person.id)!;
    });
  }

  setMemberRole(tenantId: Id, personId: Id, body: MemberRoleChange): Promise<Member> {
    return this.respond('setMemberRole', () => {
      this.check('tenant-admin', tenantId);
      const ms = this.db.memberships.find((m) => m.tenant_id === tenantId && m.person_id === personId && m.until === null);
      if (!ms) return fail(404, 'member_not_found', 'Not a member.');
      const reason = requireReason(body.reason);
      if (body.role !== 'member' && body.role !== 'admin') return fail(422, 'invalid_role', 'Role must be member or admin.');
      if (ms.role === body.role) return fail(422, 'no_change', 'The member already has that role.');
      const admins = this.db.memberships.filter((m) => m.tenant_id === tenantId && m.until === null && m.role === 'admin');
      if (ms.role === 'admin' && admins.length === 1) return fail(409, 'last_admin', 'The last administrator cannot be made a member.');
      const before = ms.role;
      ms.role = body.role;
      this.audit({ tenant_id: tenantId, action: 'membership.role.set', object_kind: 'membership', object_id: `${tenantId}/${personId}`, before: { role: before }, after: { role: body.role }, reason });
      return this.memberOf(tenantId, personId)!;
    });
  }

  removeMember(tenantId: Id, personId: Id, reason: string): Promise<Member> {
    return this.respond('removeMember', () => {
      this.check('tenant-admin', tenantId);
      const r = requireReason(reason);
      const ms = this.db.memberships.find((m) => m.tenant_id === tenantId && m.person_id === personId && m.until === null);
      if (!ms) return fail(404, 'member_not_found', 'Not a member.');
      const admins = this.db.memberships.filter((m) => m.tenant_id === tenantId && m.until === null && m.role === 'admin');
      if (ms.role === 'admin' && admins.length === 1) return fail(409, 'last_admin', 'The last administrator cannot be removed.');
      const member = this.memberOf(tenantId, personId)!;
      ms.until = this.iso();
      this.audit({ tenant_id: tenantId, action: 'membership.end', object_kind: 'membership', object_id: `${tenantId}/${personId}`, before: { role: ms.role }, after: { until: ms.until }, reason: r });
      return { ...member, until: ms.until };
    });
  }

  // ---- dashboard -----------------------------------------------------------------

  getDashboard(tenantId: Id): Promise<DashboardSummary> {
    return this.respond('getDashboard', () => {
      this.check('tenant-member', tenantId);
      this.advanceTraffic();
      const now = this.now();
      const catalog = this.catalogFor(tenantId);
      const conns = this.db.connections.filter((c) => c.tenant_id === tenantId && c.status === 'active');
      const health = { healthy: 0, degraded: 0, failing: 0, not_checked: 0 };
      conns.forEach((c) => (health[c.last_health_status] += 1));

      const hourMs = 3_600_000;
      const startHour = Math.floor(now / hourMs) * hourMs - 23 * hourMs;
      const buckets = Array.from({ length: 24 }, (_, i) => ({
        hour: new Date(startHour + i * hourMs).toISOString(),
        allow: 0,
        deny: 0,
        refused: 0,
        limited: 0,
      }));
      const recent = this.db.executions.filter((e) => e.tenant_id === tenantId && Date.parse(e.started_at) >= startHour);
      for (const e of recent) {
        const idx = Math.floor((Date.parse(e.started_at) - startHour) / hourMs);
        const b = buckets[idx];
        // D153: the dashboard's volume has no approval series yet,
        // as the core's has none.
        if (b && e.decision !== 'approval') b[e.decision] += 1;
      }
      const g = recent.map((e) => e.gateway_ms).sort((a, b) => a - b);
      const pct = (p: number) => (g.length ? (g[Math.min(g.length - 1, Math.floor((p / 100) * g.length))] ?? 0) : 0);

      return {
        generated_at: new Date(now).toISOString(),
        command_counts: {
          discovered: catalog.filter((c) => c.review_state !== 'removed').length,
          enabled: catalog.filter((c) => c.setting?.enabled).length,
          awaiting_review: catalog.filter((c) => c.review_state === 'new' || c.review_state === 'changed').length,
        },
        connection_health: health,
        volume_24h: buckets,
        gateway_ms: { p50: pct(50), p95: pct(95), budget_ms: 50, samples: g.length },
      };
    });
  }

  // ---- catalog -----------------------------------------------------------------------

  listCommands(tenantId: Id, params: CommandListParams = {}): Promise<CatalogCommandPage> {
    return this.respond('listCommands', () => {
      this.check('tenant-member', tenantId);
      const rows = this.catalogFor(tenantId).filter(
        (c) => (!params.pack_id || c.pack_id === params.pack_id) && (!params.review_state || c.review_state === params.review_state),
      );
      return pageOf(rows, params.cursor, params.limit);
    });
  }

  setCommandEnabled(tenantId: Id, packId: string, commandPath: string, change: CommandSettingChange): Promise<CommandSetting> {
    return this.respond('setCommandEnabled', () => {
      this.check('tenant-admin', tenantId);
      const cmd = this.db.commands.find((c) => c.pack_id === packId && c.path === commandPath);
      if (!cmd) return fail(404, 'command_not_found', `No command "${packId} ${commandPath}".`);
      if (typeof change.enabled !== 'boolean') return fail(422, 'missing_field', 'enabled is required.');
      const reason = optionalReason(change.reason);
      if (change.enabled) {
        const check = canEnable(cmd);
        if (!check.ok) return fail(409, check.code, check.reason);
        // D146: a write is enabled only where the pack's writes are on at this core.
        if (cmd.operation === 'write' && !this.db.writePacks.includes(packId)) {
          return fail(409, 'operation_not_available', `Writes are off for ${packId} on this core (config.yaml writes.enabled), so ${packId} ${commandPath} cannot be enabled.`);
        }
        // D149: and a write needs a reason of at least 8 characters.
        if (needsReason(cmd) && validateReason(change.reason ?? '')) return fail(422, 'reason_required', 'Enabling a write needs a reason of at least 8 characters.');
      }
      let setting = this.db.settings.find((s) => s.tenant_id === tenantId && s.pack_id === packId && s.command_path === commandPath);
      if (setting?.enabled === change.enabled) return setting;
      if (!setting) {
        setting = { tenant_id: tenantId, pack_id: packId, command_path: commandPath, enabled: false, changed_by: null, changed_at: null };
        this.db.settings.push(setting);
      }
      setting.enabled = change.enabled;
      setting.changed_by = this.actorId;
      setting.changed_at = this.iso();
      this.audit({ tenant_id: tenantId, action: change.enabled ? 'command.enable' : 'command.disable', object_kind: 'command_setting', object_id: `${packId} ${commandPath}`, before: { enabled: !change.enabled }, after: { enabled: change.enabled }, reason });
      return setting;
    });
  }

  markCommandReviewed(commandId: Id, reason?: string): Promise<Command> {
    return this.respond('markCommandReviewed', () => {
      this.check('platform-admin');
      const cmd = this.db.commands.find((c) => c.id === commandId);
      if (!cmd) return fail(404, 'command_not_found', `No command with id ${commandId}.`);
      const r = optionalReason(reason);
      if (cmd.review_state === 'removed') return fail(409, 'command_removed', 'The command is no longer in the grammar.');
      if (cmd.review_state === 'reviewed') return fail(409, 'already_reviewed', 'Already reviewed.');
      const before = cmd.review_state;
      cmd.review_state = 'reviewed';
      this.audit({ tenant_id: null, action: 'command.review', object_kind: 'command', object_id: cmd.id, before: { review_state: before }, after: { review_state: 'reviewed' }, reason: r });
      const { setting: _s, grammar_version_range: _g, ...command } = cmd;
      return command;
    });
  }

  // ---- executions ----------------------------------------------------------------------

  listExecutions(tenantId: Id, filter: ExecutionFilter = {}): Promise<ExecutionPage> {
    return this.respond('listExecutions', () => {
      this.check('tenant-member', tenantId);
      this.advanceTraffic();
      const page = pageOf(this.filterExecutions(tenantId, filter), filter.cursor, filter.limit);
      return { ...page, items: page.items.map((e) => this.withEnv(e)) };
    });
  }

  getExecution(tenantId: Id, executionId: Id): Promise<ExecutionDetail> {
    return this.respond('getExecution', () => {
      this.check('tenant-member', tenantId);
      const e = this.db.executions.find((x) => x.id === executionId && x.tenant_id === tenantId);
      if (!e) return fail(404, 'execution_not_found', 'No such execution in this tenant.');
      // Rows of the tenant's policy, then (platform administrators only) the platform's.
      const visible = (owner: string | null) => owner === tenantId || (owner === null && this.me().is_platform_admin);
      const rule = this.db.rules.find((r) => r.id === e.rule_id && visible(r.tenant_id)) ?? null;
      const entry = this.db.whitelist.find((w) => w.id === e.whitelist_entry_id && visible(w.tenant_id)) ?? null;
      const secondary = this.db.whitelist.find((w) => w.id === e.secondary_whitelist_entry_id && visible(w.tenant_id)) ?? null;
      const version = this.db.versions.find((v) => v.id === e.policy_version_id && visible(v.tenant_id));
      const conn = this.db.connections.find((c) => c.id === e.connection_id);
      return {
        ...this.withEnv(e),
        rule: rule && this.withEnv(rule),
        whitelist_entry: entry && this.withEnv(entry),
        secondary_whitelist_entry: secondary && this.withEnv(secondary),
        person: this.db.people.find((p) => p.id === e.person_id) ?? null,
        connection: conn ? this.withEnv(conn) : null,
        policy_version_number: version?.number ?? null,
      };
    });
  }

  // ---- integrations and connections -----------------------------------------------------

  listIntegrations(tenantId: Id, params: PageParams = {}): Promise<IntegrationPage> {
    return this.respond('listIntegrations', () => {
      this.check('tenant-member', tenantId);
      const items = this.db.packs.map((pack) => {
        const connections = this.db.connections.filter((c) => c.tenant_id === tenantId && c.pack_id === pack.id);
        const credIds = new Set(connections.map((c) => c.credential_ref_id));
        return {
          pack,
          backend_versions: this.db.backendVersions.filter((b) => b.pack_id === pack.id),
          grammars: this.db.grammars.filter((g) => g.pack_id === pack.id),
          connections: connections.map((c) => this.withEnv(c)),
          credential_refs: this.db.credentialRefs.filter((c) => credIds.has(c.id)),
          // Active ones only, in position order: what pickers offer (D83).
          environments: this.orderedEnvironments().filter((e) => e.status === 'active'),
          command_count: this.db.commands.filter((c) => c.pack_id === pack.id).length,
        };
      });
      return pageOf(items, params.cursor, params.limit);
    });
  }

  listConnections(tenantId: Id, params: PageParams = {}): Promise<ConnectionPage> {
    return this.respond('listConnections', () => {
      this.check('tenant-member', tenantId);
      return pageOf(this.db.connections.filter((c) => c.tenant_id === tenantId).map((c) => this.withEnv(c)), params.cursor, params.limit);
    });
  }

  /** Checks a connection's fields as the core does; returns the resolved ids. */
  private connectionFields(
    tenantId: Id,
    packId: string,
    f: { name?: string; upstream_url?: string; environment_id?: string; backend_version_id?: string },
    self: Connection | null,
  ) {
    if (f.name !== undefined && !NAME_RE.test(f.name)) fail(422, 'invalid_name', 'Invalid name.');
    if (f.upstream_url !== undefined && (!UPSTREAM_RE.test(f.upstream_url) || f.upstream_url.includes('://'))) {
      fail(422, 'invalid_upstream', 'A host name with an optional port, no scheme or path.');
    }
    let envId: string | null | undefined;
    if (f.environment_id !== undefined) {
      if (f.environment_id === '') envId = null;
      else {
        if (!this.hasEnvironments(packId)) fail(422, 'environment_not_applicable', 'This pack has no environments.');
        envId = this.findEnvironment(f.environment_id)!.id;
      }
    }
    let bvId: string | undefined;
    if (f.backend_version_id !== undefined) {
      // As the core: an id names one row; a version text may name a host and a tool store
      // row, and two installed ones are refused, so a pin never lands on a row the
      // caller did not mean.
      const ref = f.backend_version_id;
      const rows = this.db.backendVersions.filter((b) => b.pack_id === packId);
      const byText = rows.filter((b) => b.version === ref);
      const installedByText = byText.filter((b) => b.status === 'installed');
      const bv = rows.find((b) => b.id === ref) ?? installedByText[0] ?? byText[0];
      if (bv && bv.id !== ref && installedByText.length > 1) {
        fail(
          422,
          'ambiguous_backend_version',
          `${packId} ${ref} is installed more than once: ${installedByText.map((b) => `${b.id} (${b.origin})`).join(', ')}; give the backend version id`,
        );
      }
      if (!bv) fail(422, 'unknown_backend_version', 'Unknown backend version.');
      else if (bv.status !== 'installed') fail(422, 'backend_version_not_installed', 'Not installed.');
      else bvId = bv.id;
    }
    const name = f.name ?? self?.name;
    if (name && this.db.connections.some((c) => c.tenant_id === tenantId && c.name === name && c.id !== self?.id)) {
      fail(409, 'name_taken', 'A connection has that name.');
    }
    return { envId, bvId };
  }

  /**
   * One active connection per pack and environment, as the core's connectionExists: but a pack
   * whose connection host is a target (`host_target`, host-target routing) may have one per
   * host in an environment, host names compared with case ignored.
   */
  private connectionExists(tenantId: Id, packId: string, env: string | null, host: string, self: Connection | null): void {
    const pack = this.db.packs.find((p) => p.id === packId)!;
    const other = this.db.connections.find(
      (x) =>
        x.id !== self?.id &&
        x.tenant_id === tenantId &&
        x.pack_id === packId &&
        x.environment_id === env &&
        x.status === 'active' &&
        (!pack.host_target || x.upstream_url.toLowerCase() === host.toLowerCase()),
    );
    if (!other) return;
    if (pack.host_target) {
      fail(409, 'connection_exists', `the tenant already has an active ${packId} connection on host ${other.upstream_url} in that environment (${other.name}); a command picks its connection by host, so each host has one`);
    }
    fail(409, 'connection_exists', `the tenant already has an active connection for ${packId} in that environment (${other.name})`);
  }

  /**
   * A connection's settings (D140), checked as the core's CheckSettings: only those the pack
   * declares, each one of its values. Undefined when none were sent.
   */
  private connectionSettings(packId: string, settings: Record<string, string> | undefined): Record<string, string> | undefined {
    if (settings === undefined) return undefined;
    const pack = this.db.packs.find((p) => p.id === packId)!;
    if (typeof settings !== 'object' || settings === null || Array.isArray(settings)) return fail(422, 'invalid_settings', 'settings must be a JSON object');
    const out: Record<string, string> = {};
    for (const [k, v] of Object.entries(settings)) {
      const decl = pack.connection_settings.find((s) => s.name === k);
      if (!decl) {
        return pack.connection_settings.length === 0
          ? fail(422, 'invalid_settings', `pack ${packId} takes no connection settings; "${k}" is not one`)
          : fail(422, 'invalid_settings', `pack ${packId} has no connection setting "${k}"; its settings are: ${pack.connection_settings.map((s) => s.name).join(', ')}`);
      }
      if (typeof v !== 'string' || !decl.values.includes(v)) return fail(422, 'invalid_settings', `setting ${k} takes one of ${decl.values.join(', ')}`);
      out[k] = v;
    }
    return out;
  }

  /**
   * The reference a connection names, checked as the core's applyConnection and
   * checkConnectionCredential check it, with their codes and messages. Returns the id to
   * store, or undefined when none was named (a new connection then gets a host reference).
   */
  private connectionCredential(tenantId: Id, packId: string, refId: string | undefined, self: Connection | null): string | undefined {
    const pack = this.db.packs.find((p) => p.id === packId)!;
    const spec = MOCK_PACK_CREDENTIALS[packId] ?? { variables: [], patterns: [] };
    // As the core's HasCredentialVariables: every MCP pack, and a
    // CLI pack that declares credential variables (gcx, rd).
    const takesVariables = pack.adapter_kind === 'mcp' || spec.variables.length > 0 || spec.patterns.length > 0;
    if (refId === undefined) {
      if (!self && spec.variables.length > 0) {
        fail(422, 'credential_required', `pack ${packId} needs ${spec.variables.join(', ')} from a credential reference; add one with tg admin credential add and name it with credential_ref_id`);
      }
      return undefined;
    }
    const ref = this.db.credentialRefs.find((r) => r.id === refId && r.tenant_id === tenantId);
    if (!ref) return fail(422, 'unknown_credential', `the tenant has no credential reference ${JSON.stringify(refId)}`);
    if (ref.removed_at) return fail(409, 'credential_removed', `credential reference ${ref.id} was removed`);
    if (!takesVariables) {
      if (ref.provider !== 'host') {
        fail(422, 'credential_not_applicable', `pack ${packId} runs a CLI with the developer's own login in local mode; its connections take no credential reference`);
      }
    } else {
      const takes = (v: string) =>
        spec.variables.includes(v) || spec.patterns.some((p) => v.length > p.prefix.length + p.suffix.length && v.startsWith(p.prefix) && v.endsWith(p.suffix));
      const extra = ref.variables.find((v) => !takes(v));
      if (extra) fail(422, 'credential_not_applicable', `credential reference ${ref.id} supplies ${extra}, which pack ${packId} does not take`);
      const missing = spec.variables.filter((v) => !ref.variables.includes(v));
      if (missing.length) fail(422, 'credential_not_applicable', `pack ${packId} needs ${missing.join(', ')}, which credential reference ${ref.id} does not supply`);
    }
    // One reference per connection (threat model C1), whether the other is active or not.
    const other = this.db.connections.find((c) => c.tenant_id === tenantId && c.credential_ref_id === ref.id && c.id !== self?.id);
    if (other) fail(409, 'credential_shared', `connection ${other.name} already uses credential reference ${ref.id}; each connection has its own`);
    return ref.id;
  }

  createConnection(tenantId: Id, body: ConnectionCreate): Promise<Connection> {
    return this.respond('createConnection', () => {
      this.check('tenant-admin', tenantId);
      const reason = requireReason(body.reason);
      if (!body.pack_id || !body.name || !body.upstream_url) return fail(422, 'missing_field', 'pack_id, name and upstream_url are required.');
      if (!this.db.packs.some((p) => p.id === body.pack_id)) return fail(422, 'unknown_pack', 'Unknown pack.');
      const { envId, bvId } = this.connectionFields(tenantId, body.pack_id, body, null);
      let backend = bvId;
      if (!backend) {
        const host = this.db.backendVersions.find((b) => b.pack_id === body.pack_id && b.origin === 'host' && b.status === 'installed');
        if (!host) return fail(422, 'backend_version_required', 'No installed host version.');
        backend = host.id;
      }
      const named = this.connectionCredential(tenantId, body.pack_id, body.credential_ref_id, null);
      const env = envId ?? null;
      const settings = this.connectionSettings(body.pack_id, body.settings);
      this.connectionExists(tenantId, body.pack_id, env, body.upstream_url, null);
      // Local mode: without a reference, the host provider, which holds nothing.
      const credId = named ?? nextId(this.db, 'cred');
      if (!named) {
        this.db.credentialRefs.push({ id: credId, tenant_id: tenantId, provider: 'host', locator: 'host', expires_at: null, rotated_at: null, last_check_at: null, last_check_status: null, variables: [], removed_at: null });
      }
      const c: Connection = {
        id: nextId(this.db, 'c'),
        tenant_id: tenantId,
        pack_id: body.pack_id,
        environment_id: env,
        name: body.name,
        upstream_url: body.upstream_url,
        credential_ref_id: credId,
        backend_version_id: backend,
        require_exact_grammar: body.require_exact_grammar ?? false,
        settings: settings ?? {},
        status: 'active',
        last_health_at: null,
        last_health_status: 'not_checked',
        created_at: this.iso(),
      };
      this.db.connections.push(c);
      if (!named) this.audit({ tenant_id: tenantId, action: 'credential_ref.create', object_kind: 'credential_ref', object_id: credId, before: null, after: { provider: 'host' }, reason });
      this.audit({ tenant_id: tenantId, action: 'connection.create', object_kind: 'connection', object_id: c.id, before: null, after: { name: c.name, pack_id: c.pack_id, upstream_url: c.upstream_url }, reason });
      return this.withEnv(c);
    });
  }

  updateConnection(tenantId: Id, connectionId: Id, body: ConnectionUpdate): Promise<Connection> {
    return this.respond('updateConnection', () => {
      this.check('tenant-admin', tenantId);
      const c = this.db.connections.find((x) => x.id === connectionId && x.tenant_id === tenantId);
      if (!c) return fail(404, 'connection_not_found', 'No such connection.');
      const reason = requireReason(body.reason);
      const { envId, bvId } = this.connectionFields(tenantId, c.pack_id, body, c);
      const credId = this.connectionCredential(tenantId, c.pack_id, body.credential_ref_id, c);
      if (body.status !== undefined && body.status !== 'active' && body.status !== 'disabled') return fail(422, 'invalid_status', 'Invalid status.');
      const next: Connection = {
        ...c,
        credential_ref_id: credId ?? c.credential_ref_id,
        name: body.name ?? c.name,
        upstream_url: body.upstream_url ?? c.upstream_url,
        environment_id: envId === undefined ? c.environment_id : envId,
        backend_version_id: bvId ?? c.backend_version_id,
        require_exact_grammar: body.require_exact_grammar ?? c.require_exact_grammar,
        settings: this.connectionSettings(c.pack_id, body.settings) ?? c.settings,
        status: body.status ?? c.status,
      };
      if (JSON.stringify(next) === JSON.stringify(c)) return fail(422, 'no_change', 'Nothing would change.');
      if (next.status === 'active') this.connectionExists(tenantId, c.pack_id, next.environment_id, next.upstream_url, c);
      Object.assign(c, next);
      this.audit({ tenant_id: tenantId, action: 'connection.update', object_kind: 'connection', object_id: c.id, before: null, after: { name: c.name, upstream_url: c.upstream_url, environment_id: c.environment_id, status: c.status, credential_ref_id: c.credential_ref_id }, reason });
      return this.withEnv(c);
    });
  }

  disableConnection(tenantId: Id, connectionId: Id, reason: string): Promise<Connection> {
    return this.respond('disableConnection', () => {
      this.check('tenant-admin', tenantId);
      const c = this.db.connections.find((x) => x.id === connectionId && x.tenant_id === tenantId);
      if (!c) return fail(404, 'connection_not_found', 'No such connection.');
      const r = requireReason(reason);
      if (c.status === 'disabled') return fail(409, 'already_disabled', 'Already disabled.');
      c.status = 'disabled';
      this.audit({ tenant_id: tenantId, action: 'connection.disable', object_kind: 'connection', object_id: c.id, before: { status: 'active' }, after: { status: 'disabled' }, reason: r });
      return this.withEnv(c);
    });
  }

  // ---- credential references (D52) ------------------------------------------------------
  // As internal/admin/credentials.go: the same order of checks, codes and messages. The mock
  // has no credential store and never keeps a secret's value, not even for a moment longer
  // than the call: setting one records only the variable's name and the time.

  listCredentials(tenantId: Id, params: PageParams = {}): Promise<CredentialPage> {
    return this.respond('listCredentials', () => {
      this.check('tenant-member', tenantId);
      const rows = this.db.credentialRefs.filter((r) => r.tenant_id === tenantId).sort((a, b) => a.id.localeCompare(b.id));
      return pageOf(rows, params.cursor, params.limit);
    });
  }

  createCredential(tenantId: Id, body: CredentialCreate): Promise<CredentialRef> {
    return this.respond('createCredential', () => {
      this.check('tenant-admin', tenantId);
      const reason = requireReason(body.reason);
      const id = nextId(this.db, 'cred');
      let locator: string;
      if (body.provider === 'os_store') {
        if (body.file !== undefined) return fail(422, 'invalid_field', 'an os_store reference names no file; its entries are named after the reference');
        locator = `tg/${id}/`;
      } else if (body.provider === 'env_file') {
        if (body.file === undefined) return fail(422, 'missing_field', "an env_file reference needs file: the env file's absolute path");
        const checked = envFileCheck(body.file);
        if ('problem' in checked) return fail(422, 'invalid_file', checked.problem);
        // Stored in the platform's form, as the core stores it (backslashes on Windows).
        locator = checked.path;
      } else {
        return fail(422, 'invalid_provider', 'provider must be os_store or env_file (a connection without one uses the host provider, which holds nothing)');
      }
      const vars = body.variables ?? [];
      if (vars.length === 0 || vars.length > 32) return fail(422, 'invalid_variables', 'variables must list from 1 to 32 names');
      const seen = new Set<string>();
      for (const v of vars) {
        if (!/^[A-Z_][A-Z0-9_]*$/.test(v) || v.length > 128) {
          return fail(422, 'invalid_variables', `${JSON.stringify(v.slice(0, 80))} is not a variable name (capitals, digits and _, not starting with a digit)`);
        }
        if (v === 'PATH') return fail(422, 'invalid_variables', 'PATH is never a credential');
        if (seen.has(v)) return fail(422, 'invalid_variables', `${v} is listed twice`);
        seen.add(v);
      }
      const ref: CredentialRef = {
        id,
        tenant_id: tenantId,
        provider: body.provider,
        locator,
        expires_at: null,
        rotated_at: null,
        last_check_at: null,
        last_check_status: null,
        variables: [...vars].sort(),
        removed_at: null,
      };
      this.db.credentialRefs.push(ref);
      this.audit({ tenant_id: tenantId, action: 'credential_ref.create', object_kind: 'credential_ref', object_id: id, before: null, after: { provider: ref.provider, locator, variables: ref.variables }, reason });
      return ref;
    });
  }

  setCredentialSecret(tenantId: Id, credentialId: Id, variable: string, body: CredentialSecret): Promise<CredentialRef> {
    return this.respond('setCredentialSecret', () => {
      this.check('tenant-admin', tenantId);
      const reason = requireReason(body.reason);
      // Checked, never kept: only its length and characters are looked at.
      const problem = secretProblem(body.value);
      if (problem) return fail(422, 'invalid_secret', problem);
      // D72: the person-entered expiry, a day after today and at most 3660 days ahead;
      // an empty string clears it, and left out the reference keeps its own.
      let expires: string | null | undefined;
      if (body.expires_at !== undefined) {
        if (body.expires_at === '') expires = null;
        else {
          const at = /^\d{4}-\d{2}-\d{2}$/.test(body.expires_at) ? Date.parse(`${body.expires_at}T00:00:00Z`) : NaN;
          const today = Date.parse(`${this.iso().slice(0, 10)}T00:00:00Z`);
          if (Number.isNaN(at) || new Date(at).toISOString().slice(0, 10) !== body.expires_at || at <= today || at > today + 3660 * 86_400_000) {
            return fail(422, 'invalid_expiry', 'expires_at is a day (YYYY-MM-DD) after today and at most 3660 days ahead');
          }
          expires = new Date(at).toISOString();
        }
      }
      if (this.store === 'unavailable') return fail(503, 'store_unavailable', 'this core has no credential store');
      const ref = this.db.credentialRefs.find((r) => r.id === credentialId && r.tenant_id === tenantId);
      if (!ref) return fail(404, 'credential_not_found', 'No such credential reference.');
      if (ref.removed_at) return fail(409, 'credential_removed', 'the credential reference was removed');
      if (ref.provider !== 'os_store' && ref.provider !== 'volume_store') {
        return fail(409, 'provider_has_no_store', `only an os_store or volume_store reference keeps secrets in the gateway's store; an ${ref.provider} reference reads them from where it names`);
      }
      // Each store belongs to one mode.
      if ((ref.provider === 'os_store') !== (this.coreMode === 'local')) {
        return fail(409, 'provider_not_available', `a ${ref.provider} reference cannot be written by a core in ${this.coreMode} mode`);
      }
      if (!ref.variables.includes(variable)) {
        return fail(422, 'unknown_variable', `the reference does not supply ${variable.slice(0, 80)}; its variables are ${ref.variables.join(', ')}`);
      }
      // The record first, then the store (data-model.md section 18).
      const before = clone(ref);
      ref.rotated_at = this.iso();
      if (expires !== undefined) ref.expires_at = expires;
      this.audit({
        tenant_id: tenantId,
        action: 'credential_ref.secret.set',
        object_kind: 'credential_ref',
        object_id: ref.id,
        before,
        after: { variable, rotated_at: ref.rotated_at, ...(expires !== undefined ? { expires_at: expires } : {}) },
        reason,
      });
      if (this.store === 'refuse') {
        this.audit({ tenant_id: tenantId, action: 'credential_ref.secret.set_failed', object_kind: 'credential_ref', object_id: ref.id, before: null, after: { variable }, reason });
        return fail(502, 'store_failed', 'the credential store refused the secret (recorded as credential_ref.secret.set_failed): writing the Credential Manager: Access is denied (simulated by the mock client)');
      }
      return ref;
    });
  }

  removeCredential(tenantId: Id, credentialId: Id, reason: string): Promise<CredentialRef> {
    return this.respond('removeCredential', () => {
      this.check('tenant-admin', tenantId);
      const r = requireReason(reason);
      const ref = this.db.credentialRefs.find((x) => x.id === credentialId && x.tenant_id === tenantId);
      if (!ref) return fail(404, 'credential_not_found', 'No such credential reference.');
      if (ref.removed_at) return fail(409, 'credential_removed', 'the credential reference is already removed');
      const active = this.db.connections.find((c) => c.tenant_id === tenantId && c.credential_ref_id === ref.id && c.status === 'active');
      if (active) return fail(409, 'credential_in_use', `active connection ${active.name} uses it; give the connection another or disable it first`);
      if (ref.provider === 'os_store' && this.store === 'unavailable') return fail(503, 'store_unavailable', 'this core has no credential store');
      const before = clone(ref);
      ref.removed_at = this.iso();
      this.audit({ tenant_id: tenantId, action: 'credential_ref.remove', object_kind: 'credential_ref', object_id: ref.id, before, after: clone(ref), reason: r });
      // The removal is committed first, then the entries are deleted.
      if (ref.provider === 'os_store' && this.store === 'refuse') {
        const left = ref.variables.map((v) => `${ref.locator}${v}`).join(', ');
        return fail(502, 'store_failed', `the reference is removed and will not be used again, but the credential store kept ${left}; delete it there by hand`);
      }
      return ref;
    });
  }

  // ---- environments (D81 to D83) --------------------------------------------------------------

  /** The environment a stored row names, as the core's views show it: retired ones keep their label. */
  private envRef(id: string | null | undefined): EnvironmentRef | null {
    if (!id) return null;
    const e = this.db.environments.find((x) => x.id === id);
    return e ? { id: e.id, label: e.label, status: e.status } : { id, label: id, status: 'unknown' };
  }

  /** A row that names an environment, with the reference beside its id. */
  private withEnv<T extends { environment_id: string | null }>(x: T): T & { environment: EnvironmentRef | null } {
    return { ...x, environment: this.envRef(x.environment_id) };
  }

  /** Every environment, active first, each group in position order. */
  private orderedEnvironments(): Environment[] {
    const rank = (e: Environment) => (e.status === 'active' ? 0 : 1);
    return [...this.db.environments].sort((a, b) => rank(a) - rank(b) || a.position - b.position);
  }

  listEnvironments(params: EnvironmentListParams = {}): Promise<EnvironmentList> {
    return this.respond('listEnvironments', () => {
      this.me();
      if (params.status !== undefined && params.status !== 'active' && params.status !== 'retired') {
        return fail(400, 'invalid_parameter', 'status is active or retired');
      }
      return { items: this.orderedEnvironments().filter((e) => !params.status || e.status === params.status) };
    });
  }

  /** The label's rules (the core's CheckEnvironmentLabel and the id and uniqueness checks). */
  private checkEnvironmentLabel(raw: string | undefined, selfId: string | null): string {
    if (raw === undefined) return fail(422, 'missing_field', 'label is the environment’s name, 1 to 64 characters');
    const label = raw.trim();
    const problem = environmentTextProblem(label);
    if (!label || [...label].length > 64 || problem) {
      return fail(422, 'invalid_label', problem ? `the label ${problem}` : 'the label is 1 to 64 characters');
    }
    const asId = this.db.environments.find((e) => e.id.toLowerCase() === label.toLowerCase());
    if (asId) {
      return fail(422, 'invalid_label', `the label "${label}" is the id of the environment ${asId.label} (${asId.id}); a label may not be an environment’s id, so that an id always names one environment`);
    }
    const taken = this.db.environments.find((e) => e.id !== selfId && e.status === 'active' && e.label.toLowerCase() === label.toLowerCase());
    if (taken) {
      return fail(409, 'label_taken', `the environment ${taken.label} (${taken.id}) already has the label "${label}"; labels are unique among active environments, case aside`);
    }
    return label;
  }

  private checkEnvironmentDescription(raw: string | undefined): string {
    const d = (raw ?? '').trim();
    const problem = environmentTextProblem(d);
    if (problem || new TextEncoder().encode(d).length > 200) {
      return fail(422, 'invalid_description', problem ? `the description ${problem}` : 'the description is at most 200 bytes');
    }
    return d;
  }

  /** A new id: ten characters of [a-z0-9], none an environment has as its id or label. */
  private newEnvironmentId(label: string): string {
    const chars = 'abcdefghijklmnopqrstuvwxyz0123456789';
    for (;;) {
      let id = '';
      for (let i = 0; i < 10; i++) id += chars[Math.floor(this.jitter() * chars.length) % chars.length];
      const clash = id === label.toLowerCase() || this.db.environments.some((e) => e.id === id || e.label.toLowerCase() === id);
      if (!clash) return id;
    }
  }

  createEnvironment(body: EnvironmentCreate): Promise<Environment> {
    return this.respond('createEnvironment', () => {
      this.check('platform-admin');
      const reason = requireReason(body.reason);
      const label = this.checkEnvironmentLabel(body.label, null);
      const description = this.checkEnvironmentDescription(body.description);
      const e: Environment = {
        id: this.newEnvironmentId(label),
        tenant_id: null,
        label,
        name: label,
        description,
        is_production: body.is_production ?? false,
        position: Math.max(0, ...this.db.environments.map((x) => x.position)) + 1,
        status: 'active',
        retired_at: null,
      };
      this.db.environments.push(e);
      this.audit({ tenant_id: null, action: 'environment.create', object_kind: 'environment', object_id: e.id, before: null, after: { ...e }, reason });
      return e;
    });
  }

  /**
   * One change route, as the core's changeEnvironment: platform administrators, a reason,
   * the id only (404 environment_not_found), never a retired one (409 environment_retired),
   * 409 unchanged when nothing changes. apply changes the copy and returns false for no change.
   */
  private changeEnvironment(environmentId: Id, rawReason: string | undefined, action: string, apply: (next: Environment) => boolean): Environment {
    this.check('platform-admin');
    const reason = requireReason(rawReason);
    const cur = this.db.environments.find((e) => e.id === environmentId);
    if (!cur) return fail(404, 'environment_not_found', 'no environment with that id; the routes under /environments/{id} take the id, not the label');
    if (cur.status !== 'active') return fail(409, 'environment_retired', `the environment ${cur.label} (${cur.id}) is retired: a retired environment is never changed`);
    const next = { ...cur };
    if (!apply(next)) return fail(409, 'unchanged', `the environment ${cur.label} (${cur.id}) already is as asked; nothing was changed`);
    const before = { ...cur };
    Object.assign(cur, next, { name: next.label });
    this.audit({ tenant_id: null, action, object_kind: 'environment', object_id: cur.id, before, after: { ...cur }, reason });
    return cur;
  }

  labelEnvironment(environmentId: Id, body: EnvironmentLabelChange): Promise<Environment> {
    return this.respond('labelEnvironment', () =>
      this.changeEnvironment(environmentId, body.reason, 'environment.label', (e) => {
        if (body.label === undefined) return fail(422, 'missing_field', 'label is required');
        if (body.label.trim() === e.label) return false;
        e.label = this.checkEnvironmentLabel(body.label, e.id);
        return true;
      }),
    );
  }

  describeEnvironment(environmentId: Id, body: EnvironmentDescribeChange): Promise<Environment> {
    return this.respond('describeEnvironment', () =>
      this.changeEnvironment(environmentId, body.reason, 'environment.describe', (e) => {
        if (body.description === undefined) return fail(422, 'missing_field', 'description is required');
        const d = this.checkEnvironmentDescription(body.description);
        if (d === e.description) return false;
        e.description = d;
        return true;
      }),
    );
  }

  setEnvironmentProduction(environmentId: Id, body: EnvironmentProductionChange): Promise<Environment> {
    return this.respond('setEnvironmentProduction', () =>
      this.changeEnvironment(environmentId, body.reason, 'environment.production.set', (e) => {
        if (typeof body.is_production !== 'boolean') return fail(422, 'missing_field', 'is_production is required');
        if (body.is_production === e.is_production) return false;
        e.is_production = body.is_production;
        return true;
      }),
    );
  }

  moveEnvironment(environmentId: Id, body: EnvironmentMove): Promise<Environment> {
    return this.respond('moveEnvironment', () =>
      this.changeEnvironment(environmentId, body.reason, 'environment.move', (e) => {
        const active = this.orderedEnvironments().filter((x) => x.status === 'active');
        const to = body.position;
        if (!Number.isInteger(to) || to < 1 || to > active.length) {
          return fail(422, 'invalid_position', `position is from 1 to ${active.length}, the number of active environments`);
        }
        const from = active.findIndex((x) => x.id === e.id) + 1;
        if (from === to) return false;
        const order = active.filter((x) => x.id !== e.id);
        order.splice(to - 1, 0, e);
        order.forEach((x, i) => {
          if (x.id === e.id) e.position = i + 1;
          else x.position = i + 1;
        });
        return true;
      }),
    );
  }

  retireEnvironment(environmentId: Id, reason: string): Promise<Environment> {
    return this.respond('retireEnvironment', () =>
      this.changeEnvironment(environmentId, reason, 'environment.retire', (e) => {
        const use = this.environmentUse(e.id);
        if (use) return fail(409, 'environment_in_use', `the environment ${e.label} (${e.id}) is in use: ${use}; retire it once nothing uses it`);
        e.status = 'retired';
        e.retired_at = this.iso();
        return true;
      }),
    );
  }

  /**
   * What uses an environment now, as the core's useText says it (counts per kind and tenant
   * names, never a row): active connections in any tenant, rules and whitelist entries in the
   * current version of any policy, scopes neither revoked nor expired. Empty when nothing does.
   */
  private environmentUse(id: string): string {
    const owner = (t: string | null) => (t ? `tenant ${this.db.tenants.find((x) => x.id === t)?.name ?? t}` : 'the platform');
    const current = new Set(this.db.policies.map((p) => p.current_version_id).filter((v): v is string => !!v));
    const kinds: [number, string, string, (string | null)[]][] = [];
    const conns = this.db.connections.filter((c) => c.status === 'active' && c.environment_id === id);
    kinds.push([conns.length, 'active connection', 'active connections', conns.map((c) => c.tenant_id)]);
    const rules = this.db.rules.filter((r) => current.has(r.policy_version_id) && r.environment_id === id);
    kinds.push([rules.length, 'rule in a current policy version', 'rules in current policy versions', rules.map((r) => r.tenant_id)]);
    const entries = this.db.whitelist.filter((w) => current.has(w.policy_version_id) && w.environment_id === id);
    kinds.push([entries.length, 'whitelist entry in a current policy version', 'whitelist entries in current policy versions', entries.map((w) => w.tenant_id)]);
    const now = this.now();
    const scopes = this.db.scopes.filter((s) => s.environment_id === id && !s.revoked_at && Date.parse(s.expires_at) > now);
    kinds.push([scopes.length, 'scope that is neither revoked nor expired', 'scopes that are neither revoked nor expired', scopes.map((s) => s.tenant_id)]);
    return kinds
      .filter(([n]) => n > 0)
      .map(([n, one, many, owners]) => `${n} ${n === 1 ? one : many} (${[...new Set(owners.map(owner))].sort().join(', ')})`)
      .join(', ');
  }

  // ---- guided onboarding (./onboarding.ts) ---------------------------------------------
  // No body or answer holds a secret: secrets go only through setCredentialSecret above.

  getOnboardingStatus(tenantId: Id, params: OnboardingStatusParams = {}): Promise<OnboardingStatusList> {
    return this.respond('getOnboardingStatus', () => {
      this.check('tenant-member', tenantId);
      return this.onboarding.status(tenantId, params);
    });
  }

  planOnboarding(tenantId: Id, body: OnboardingInput): Promise<OnboardingPlan> {
    return this.respond('planOnboarding', () => {
      this.check('tenant-admin', tenantId);
      return this.onboarding.plan(tenantId, body);
    });
  }

  applyOnboarding(tenantId: Id, body: OnboardingApply): Promise<OnboardingResult> {
    return this.respond('applyOnboarding', () => {
      this.check('tenant-admin', tenantId);
      return this.onboarding.apply(tenantId, body);
    });
  }

  rotateOnboarding(tenantId: Id, body: OnboardingRotate): Promise<OnboardingRotation> {
    return this.respond('rotateOnboarding', () => {
      this.check('tenant-admin', tenantId);
      return this.onboarding.rotate(tenantId, body);
    });
  }

  listOnboardingTargets(tenantId: Id, body: OnboardingTargetsRequest): Promise<OnboardingTargets> {
    return this.respond('listOnboardingTargets', () => {
      this.check('tenant-admin', tenantId);
      return this.onboarding.targets(tenantId, body);
    });
  }

  verifyOnboarding(tenantId: Id, body: OnboardingVerifyRequest): Promise<OnboardingVerify> {
    return this.respond('verifyOnboarding', () => {
      this.check('tenant-admin', tenantId);
      return this.onboarding.verify(tenantId, body);
    });
  }

  // ---- audit ------------------------------------------------------------------------------

  listTenantAudit(tenantId: Id, params: PageParams = {}): Promise<AuditPage> {
    return this.respond('listTenantAudit', () => {
      this.check('tenant-member', tenantId);
      const rows = this.db.audit.filter((e) => e.tenant_id === tenantId).slice().reverse();
      return pageOf(rows, params.cursor, params.limit);
    });
  }

  listAllAudit(params: PageParams = {}): Promise<AuditPage> {
    return this.respond('listAllAudit', () => {
      this.check('platform-admin');
      return pageOf(this.db.audit.slice().reverse(), params.cursor, params.limit);
    });
  }

  verifyAudit(): Promise<AuditVerifyResult> {
    return this.respond('verifyAudit', () => {
      this.check('platform-admin');
      let prev = '0'.repeat(64);
      for (let i = 0; i < this.db.audit.length; i++) {
        const e = this.db.audit[i]!;
        if (e.seq !== i + 1) return { checked: i + 1, ok: false, break_seq: e.seq, problem: `Rows are missing before seq ${e.seq}.`, last_seq: e.seq, last_hash: e.hash };
        if (e.prev_hash !== prev) return { checked: i + 1, ok: false, break_seq: e.seq, problem: 'prev_hash does not match the row before.', last_seq: e.seq, last_hash: e.hash };
        if (expectedHash(e) !== e.hash) return { checked: i + 1, ok: false, break_seq: e.seq, problem: 'The row was changed after it was written: its hash does not match.', last_seq: e.seq, last_hash: e.hash };
        prev = e.hash;
      }
      const last = this.db.audit[this.db.audit.length - 1];
      return { checked: this.db.audit.length, ok: true, last_seq: last?.seq ?? 0, last_hash: last?.hash ?? '' };
    });
  }

  // ---- the tool store -------------------------------------------------------------------

  /**
   * The lock file as the core finds it when a sync reads it again: `missing` is a config.yaml
   * that names none (409 `no_lock_file`), `invalid` one with mistakes (422 `lock_file_invalid`,
   * every problem with its line); null is the fixtures' lock file.
   */
  simulateLockFile(mode: 'missing' | 'invalid' | null): void {
    this.lockMode = mode;
  }

  /** Another sync holds the core's sync lock, as `tg tools sync` in a terminal would (409 `sync_in_progress`). */
  simulateSyncRunning(on: boolean): void {
    this.syncElsewhere = on;
  }

  private lockMode: 'missing' | 'invalid' | null = null;
  private syncElsewhere = false;
  private syncsInFlight = 0;

  syncTools(body: ToolsSyncRequest): Promise<ToolsSyncResult> {
    // The core takes its sync lock when the request arrives and holds it, dry runs included,
    // until it answers; a second request meanwhile is refused.
    const another = this.syncsInFlight > 0;
    this.syncsInFlight += 1;
    return this.respond('syncTools', () => {
      this.check('platform-admin');
      // The body takes a reason and dry_run, nothing else: no request names a URL, file or version.
      const unknown = Object.keys(body ?? {}).find((k) => k !== 'reason' && k !== 'dry_run');
      if (unknown) fail(400, 'invalid_body', `json: unknown field "${unknown}"`);
      const dry = body.dry_run === true;
      const reason = dry ? (body.reason ?? '').trim() : requireReason(body.reason);
      if (another || this.syncElsewhere) fail(409, 'sync_in_progress', 'another tools sync is running; try again when it has finished');
      if (this.lockMode === 'missing') fail(409, 'no_lock_file', 'config.yaml names no lock file (tools.lock_file), so there is nothing to install');
      if (this.lockMode === 'invalid') fail(422, 'lock_file_invalid', `the lock file is refused, and nothing was installed:\n${MOCK_LOCK_PROBLEMS.join('\n')}`);
      return this.runToolsSync(dry, reason);
    }).finally(() => {
      this.syncsInFlight -= 1;
    });
  }

  /** What the core's syncTools does after its checks: install, mirror, audit, answer. */
  private runToolsSync(dry: boolean, reason: string): ToolsSyncResult {
    const { entries } = this.db.tools;
    const key = (e: { pack: string; version: string; platform: string }) => `${e.pack} ${e.version} ${e.platform}`;
    const mine = entries.filter((e) => e.platform === MOCK_PLATFORM);
    const storeRow = (e: MockLockEntry) => this.db.backendVersions.find((b) => b.origin === 'store' && b.pack_id === e.pack && b.version === e.version);
    const adapter = (packId: string) => this.db.packs.find((p) => p.id === packId)!.adapter_kind;

    // Install every entry of this platform whose folder is not in the store: an installed
    // version's folder is there; a declared or failed one has none.
    const installed = new Set<string>();
    const failed = new Map<string, string>();
    if (!dry) {
      for (const e of mine) {
        if (storeRow(e)?.status === 'installed') continue;
        if (e.fails) failed.set(key(e), e.fails);
        else installed.add(key(e));
      }
    }

    // Plan every store row, as the core's planStore: the lock's entries, then the store rows
    // it no longer lists (retired; their folders stay).
    const at = this.iso();
    const planned = mine.map((e) => {
      const old = storeRow(e);
      const row: BackendVersion = old
        ? { ...old }
        : { id: `bv-${e.pack}-${e.version.replace(/\./g, '')}-store`, pack_id: e.pack, version: e.version, origin: 'store', source_url: e.url, checksum: `sha256:${e.sha256}`, install_path: '', status: 'declared', status_reason: null, checked_at: null };
      let why = old?.status_reason ?? null;
      // Listed again after it was retired: back to what its folder says.
      if (row.status === 'retired') {
        row.status = row.install_path ? 'installed' : 'declared';
        why = null;
      }
      if (installed.has(key(e))) {
        Object.assign(row, { status: 'installed', install_path: mockInstallPath(e, adapter(e.pack)), source_url: e.url, checksum: `sha256:${e.sha256}`, checked_at: at });
        why = null;
      } else if (failed.has(key(e))) {
        Object.assign(row, { status: 'failed', install_path: '', checked_at: at });
        why = failed.get(key(e))!;
      }
      return { e, row, isNew: !old, why };
    });
    const listed = new Set(mine.map((e) => `${e.pack} ${e.version}`));
    const retired = this.db.backendVersions.filter((b) => b.origin === 'store' && b.status !== 'retired' && !listed.has(`${b.pack_id} ${b.version}`));

    if (!dry) {
      for (const p of planned) {
        if (p.isNew) this.db.backendVersions.push(p.row);
        else Object.assign(this.db.backendVersions.find((b) => b.id === p.row.id)!, p.row);
        Object.assign(this.db.backendVersions.find((b) => b.id === p.row.id)!, { status_reason: p.why });
      }
      for (const b of retired) {
        b.status = 'retired';
        b.status_reason = 'no longer in the lock file; its folder, if any, is left in place';
      }
      this.audit({
        tenant_id: null,
        action: 'tools.sync',
        object_kind: 'tool_store',
        object_id: this.lockSha256(),
        before: null,
        after: {
          lock_file: MOCK_LOCK_FILE,
          lock_sha256: this.lockSha256(),
          platform: MOCK_PLATFORM,
          installed: planned.filter((p) => installed.has(key(p.e))).map((p) => ({ pack: p.e.pack, version: p.e.version })),
          failed: planned.filter((p) => failed.has(key(p.e))).map((p) => ({ pack: p.e.pack, version: p.e.version, reason: p.why })),
          retired: retired.map((b) => ({ pack: b.pack_id, version: b.version })),
        },
        reason,
      });
    }

    const byKey = new Map(planned.map((p) => [key(p.e), p]));
    return {
      lock_file: MOCK_LOCK_FILE,
      lock_sha256: this.lockSha256(),
      platform: MOCK_PLATFORM,
      dry_run: dry,
      entries: entries.map((e) => {
        const p = byKey.get(key(e));
        const base = { pack: e.pack, version: e.version, platform: e.platform, url: e.url, sha256: e.sha256, unpack: e.unpack, executable: e.executable };
        if (!p) return { ...base, state: 'other_platform', action: 'none', reason: null, backend_version_id: null, install_path: null };
        const state = p.row.status as Exclude<BackendVersion['status'], 'retired'>;
        return {
          ...base,
          state,
          action: installed.has(key(e)) ? 'installed' : failed.has(key(e)) ? 'failed' : 'none',
          reason: p.why,
          backend_version_id: p.row.id,
          install_path: p.row.status === 'installed' ? p.row.install_path : null,
        };
      }),
      // A sync lists what it retired; a dry run every retired store version, those the next
      // sync would retire marked pending.
      retired: [
        ...retired.map((b) => ({ pack: b.pack_id, version: b.version, backend_version_id: b.id, pending: dry })),
        ...(dry
          ? this.db.backendVersions
              .filter((b) => b.origin === 'store' && b.status === 'retired')
              .map((b) => ({ pack: b.pack_id, version: b.version, backend_version_id: b.id, pending: false }))
          : []),
      ],
    };
  }

  /** The lock file's SHA-256 stand-in: a hash of its entries, so it changes when they do. */
  private lockSha256(): string {
    return chainHash(JSON.stringify(this.db.tools.entries.map(({ fails: _fails, ...e }) => e)));
  }

  // ---- policies -----------------------------------------------------------------------------

  private detail(owner: string | null, versionId?: string | null): PolicyDetail {
    const policy = this.db.policies.find((p) => p.tenant_id === owner);
    if (!policy) return { policy: null, version: null, rules: [], whitelist: [] };
    const vid = versionId === undefined ? policy.current_version_id : versionId;
    const v = this.db.versions.find((x) => x.id === vid);
    const current = this.db.versions.find((x) => x.id === policy.current_version_id);
    return {
      policy: { ...policy, current_version_number: current?.number ?? null },
      version: v ? { ...v, current: v.id === policy.current_version_id, author: personName(this.db, v.author_person_id) } : null,
      rules: this.db.rules.filter((r) => r.policy_version_id === vid).sort((a, b) => a.position - b.position).map((r) => this.withEnv(r)),
      whitelist: this.db.whitelist.filter((w) => w.policy_version_id === vid).sort((a, b) => a.position - b.position).map((w) => this.withEnv(w)),
    };
  }

  private currentDrafts(owner: string | null) {
    const policy = this.db.policies.find((p) => p.tenant_id === owner);
    return draftsOf(this.db, policy?.current_version_id ?? null);
  }

  getPolicy(owner: PolicyOwner): Promise<PolicyDetail> {
    return this.respond('getPolicy', () => this.detail(this.checkOwner(owner, false)));
  }

  listPolicyVersions(owner: PolicyOwner, params: PageParams = {}): Promise<PolicyVersionPage> {
    return this.respond('listPolicyVersions', () => {
      const o = this.checkOwner(owner, false);
      const policy = this.db.policies.find((p) => p.tenant_id === o);
      const rows: PolicyVersion[] = this.db.versions
        .filter((v) => v.policy_id === policy?.id)
        .sort((a, b) => b.number - a.number)
        .map((v) => ({ ...v, current: v.id === policy?.current_version_id, author: personName(this.db, v.author_person_id) }));
      return pageOf(rows, params.cursor, params.limit);
    });
  }

  getPolicyVersion(owner: PolicyOwner, number: number): Promise<PolicyDetail> {
    return this.respond('getPolicyVersion', () => {
      const o = this.checkOwner(owner, false);
      const policy = this.db.policies.find((p) => p.tenant_id === o);
      const v = this.db.versions.find((x) => x.policy_id === policy?.id && x.number === number);
      if (!v) return fail(404, 'version_not_found', 'No such version.');
      return this.detail(o, v.id);
    });
  }

  /** Resolves a rule's or entry's subject for an owner, as the core does. */
  private subject(owner: string | null, kind: 'tenant' | 'profile' | 'person', ref: string | undefined): string | null {
    if (kind === 'tenant') {
      if (owner === null) {
        if (!ref) return null;
        return this.findTenantRef(ref)?.id ?? fail(422, 'unknown_tenant', 'No such tenant.');
      }
      if (!ref || ref === owner || this.findTenantRef(ref)?.id === owner) return owner;
      return fail(422, 'invalid_subject', 'A tenant rule can name only the tenant itself.');
    }
    if (!ref) return fail(422, 'missing_field', 'subject_id is required for this subject.');
    if (kind === 'profile') {
      const p = this.db.profiles.find((x) => x.tenant_id === owner && (x.id === ref || x.name === ref));
      return p?.id ?? fail(422, 'unknown_profile', 'No such profile of this owner.');
    }
    if (owner === null) return this.db.people.find((p) => p.id === ref)?.id ?? fail(422, 'unknown_person', 'No such person.');
    return this.memberOf(owner, ref)?.id ?? fail(422, 'unknown_person', 'Not a current member.');
  }

  addRule(owner: PolicyOwner, body: RuleCreate): Promise<PolicyDetail> {
    return this.respond('addRule', () => {
      const o = this.checkOwner(owner, true);
      const reason = requireReason(body.reason);
      const effect = body.effect as string;
      if (effect === 'approval') return fail(422, 'effect_reserved', 'Approval is reserved.');
      if (effect !== 'allow' && effect !== 'deny') return fail(422, 'invalid_effect', 'Invalid effect.');
      const hasConstraints = Object.keys(body.argument_constraints ?? {}).length > 0 || Object.keys(body.limits ?? {}).length > 0;
      if (effect === 'deny' && hasConstraints) return fail(422, 'not_on_deny', 'Constraints and limits go on allow rules only.');
      if (!body.pack_id || body.command_pattern === undefined) return fail(422, 'missing_field', 'pack_id and command_pattern are required.');
      if (!this.db.packs.some((p) => p.id === body.pack_id)) return fail(422, 'unknown_pack', 'Unknown pack.');
      if (validateCommandPattern(body.command_pattern)) return fail(422, 'invalid_command_pattern', 'Invalid command pattern.');
      if (body.version_range && validateVersionRange(body.version_range)) return fail(422, 'invalid_version_range', 'Invalid version range.');
      let envId: string | null = null;
      if (body.environment_id) {
        if (!this.hasEnvironments(body.pack_id)) return fail(422, 'environment_not_applicable', 'This pack has no environments.');
        envId = this.findEnvironment(body.environment_id)!.id;
      }
      const covered = this.db.commands.filter(
        (c) => c.pack_id === body.pack_id && c.review_state !== 'removed' && commandPatternMatches(body.command_pattern, c.path),
      );
      const norm = normaliseConstraints(body.argument_constraints, covered);
      if ('error' in norm) return fail(422, 'invalid_argument_constraints', norm.error);
      const limitsProblem = validateLimits(body.limits);
      if (limitsProblem) return fail(422, 'invalid_limits', limitsProblem);
      const kind = body.subject_kind ?? 'tenant';
      const draft: RuleDraft = {
        effect,
        subject_kind: kind,
        subject_id: this.subject(o, kind, body.subject_id),
        pack_id: body.pack_id,
        command_pattern: body.command_pattern,
        version_range: body.version_range || null,
        environment_id: envId,
        argument_constraints: norm.ok,
        limits: body.limits ?? {},
      };
      const { rules, entries } = this.currentDrafts(o);
      if (rules.some((r) => JSON.stringify(r) === JSON.stringify(draft))) return fail(409, 'duplicate_rule', 'Duplicate rule.');
      // Two allow rules of one policy covering a common command may not fill a name differently.
      for (const where of ['flags', 'arguments'] as const) {
        for (const [name, c] of Object.entries(norm.ok[where] ?? {})) {
          if (!c.absent || c.absent === 'refuse') continue;
          const clash = rules.some((r) => {
            const other = r.argument_constraints[where]?.[name]?.absent;
            if (r.effect !== 'allow' || r.pack_id !== body.pack_id || !other || other === 'refuse') return false;
            if (String(other.fill) === String((c.absent as { fill: string | number }).fill)) return false;
            return covered.some((cmd) => commandPatternMatches(r.command_pattern, cmd.path));
          });
          if (clash) return fail(422, 'invalid_argument_constraints', `Another rule fills ${name} with a different value.`);
        }
      }
      const v = writeVersion(this.db, o, [...rules, draft], entries, { author: this.actorId, reason, at: this.iso() });
      return this.detail(o, v.id);
    });
  }

  removeRule(owner: PolicyOwner, ruleId: Id, reason: string): Promise<PolicyDetail> {
    return this.respond('removeRule', () => {
      const o = this.checkOwner(owner, true);
      const r = requireReason(reason);
      const policy = this.db.policies.find((p) => p.tenant_id === o);
      const target = this.db.rules.find((x) => x.id === ruleId && x.policy_version_id === policy?.current_version_id);
      if (!target) return fail(404, 'rule_not_found', 'No such rule in the current version.');
      const { rules, entries } = this.currentDrafts(o);
      const v = writeVersion(this.db, o, rules.filter((_, i) => i !== target.position - 1), entries, { author: this.actorId, reason: r, at: this.iso() });
      return this.detail(o, v.id);
    });
  }

  addWhitelistEntry(owner: PolicyOwner, body: WhitelistEntryCreate): Promise<PolicyDetail> {
    return this.respond('addWhitelistEntry', () => {
      const o = this.checkOwner(owner, true);
      const reason = requireReason(body.reason);
      if (!body.pack_id || !body.target_kind || body.pattern === undefined) return fail(422, 'missing_field', 'pack_id, target_kind and pattern are required.');
      const pack = this.db.packs.find((p) => p.id === body.pack_id);
      if (!pack) return fail(422, 'unknown_pack', 'Unknown pack.');
      if (!pack.target_kinds.includes(body.target_kind)) return fail(422, 'unknown_target_kind', 'This pack has no such target kind.');
      const parent = this.checkTargetLevel(pack.id, body.target_kind, body.parent_target ?? '', body.pattern);
      let envId: string | null = null;
      if (body.environment_id) {
        if (!this.hasEnvironments(body.pack_id)) return fail(422, 'environment_not_applicable', 'This pack has no environments.');
        envId = this.findEnvironment(body.environment_id)!.id;
      }
      const kind = body.subject_kind ?? 'tenant';
      // D146/D149: the access is exactly read or write; a write names one exact primary target.
      if (body.access !== undefined && body.access !== 'read' && body.access !== 'write') return fail(422, 'invalid_access', 'access must be read or write, in lower case.');
      if (body.access === 'write') {
        if (parent) return fail(422, 'invalid_access', 'A write entry names a primary target, not one inside a site.');
        const problem = validateWriteEntry('write', body.pattern, { platform: o === null, subjectKind: kind, kind: body.target_kind });
        if (problem) return fail(422, 'invalid_pattern', problem);
      }
      const draft: EntryDraft = {
        subject_kind: kind,
        subject_id: this.subject(o, kind, body.subject_id),
        pack_id: body.pack_id,
        target_kind: body.target_kind,
        pattern: body.pattern,
        environment_id: envId,
        level: parent ? 'secondary' : 'primary',
        parent_target: parent,
        // D146: read when left out.
        access: body.access ?? 'read',
      };
      const { rules, entries } = this.currentDrafts(o);
      if (entries.some((w) => JSON.stringify(w) === JSON.stringify(draft))) return fail(409, 'duplicate_entry', 'Duplicate entry.');
      const v = writeVersion(this.db, o, rules, [...entries, draft], { author: this.actorId, reason, at: this.iso() });
      return this.detail(o, v.id);
    });
  }

  removeWhitelistEntry(owner: PolicyOwner, entryId: Id, reason: string): Promise<PolicyDetail> {
    return this.respond('removeWhitelistEntry', () => {
      const o = this.checkOwner(owner, true);
      const r = requireReason(reason);
      const policy = this.db.policies.find((p) => p.tenant_id === o);
      const target = this.db.whitelist.find((x) => x.id === entryId && x.policy_version_id === policy?.current_version_id);
      if (!target) return fail(404, 'entry_not_found', 'No such entry in the current version.');
      const { rules, entries } = this.currentDrafts(o);
      const v = writeVersion(this.db, o, rules, entries.filter((_, i) => i !== target.position - 1), { author: this.actorId, reason: r, at: this.iso() });
      return this.detail(o, v.id);
    });
  }

  rollbackPolicy(owner: PolicyOwner, body: PolicyRollback): Promise<PolicyDetail> {
    return this.respond('rollbackPolicy', () => {
      const o = this.checkOwner(owner, true);
      const reason = requireReason(body.reason);
      const policy = this.db.policies.find((p) => p.tenant_id === o);
      const v = this.db.versions.find((x) => x.policy_id === policy?.id && x.number === body.version);
      if (!policy || !v) return fail(404, 'version_not_found', 'No such version.');
      if (policy.current_version_id === v.id) return fail(409, 'already_current', 'Already current.');
      const before = policy.current_version_id;
      policy.current_version_id = v.id;
      this.audit({ tenant_id: o, action: 'policy.rollback', object_kind: 'policy', object_id: policy.id, before: { current_version_id: before }, after: { current_version_id: v.id, number: v.number }, reason });
      return this.detail(o);
    });
  }

  testPolicy(tenantId: Id, body: SimulateRequest): Promise<SimulateResult> {
    return this.respond('testPolicy', () => {
      this.check('tenant-member', tenantId);
      if (!Array.isArray(body.args) || body.args.length === 0) return fail(422, 'missing_field', 'No command line.');
      if (body.scope) this.visibleScope(tenantId, body.scope);
      return decide(this.db, { tenantId, personId: this.actorId, request: body, now: this.now() });
    });
  }

  // ---- profiles -----------------------------------------------------------------------------

  private asProfile(p: MockProfile, withItems: boolean): Profile {
    if (!withItems) return { ...p, rules: null, whitelist: null };
    const layer = currentLayer(this.db, p.tenant_id, '');
    return {
      ...p,
      rules: layer.rules.filter((r) => r.subject_kind === 'profile' && r.subject_id === p.id).map((r) => this.withEnv(r)),
      whitelist: layer.entries.filter((w) => w.subject_kind === 'profile' && w.subject_id === p.id).map((w) => this.withEnv(w)),
    };
  }

  listProfiles(owner: PolicyOwner, params: PageParams = {}): Promise<ProfilePage> {
    return this.respond('listProfiles', () => {
      const o = this.checkOwner(owner, false);
      const byName = (a: MockProfile, b: MockProfile) => a.name.localeCompare(b.name);
      const own = this.db.profiles.filter((p) => p.tenant_id === o).sort(byName);
      const platform = o === null ? [] : this.db.profiles.filter((p) => p.tenant_id === null).sort(byName);
      return pageOf([...own, ...platform].map((p) => this.asProfile(p, false)), params.cursor, params.limit);
    });
  }

  getProfile(owner: PolicyOwner, profileId: Id): Promise<Profile> {
    return this.respond('getProfile', () => {
      const o = this.checkOwner(owner, false);
      const p = this.db.profiles.find((x) => x.id === profileId && (x.tenant_id === o || (o !== null && x.tenant_id === null)));
      if (!p) return fail(404, 'profile_not_found', 'No such profile.');
      const withItems = p.tenant_id !== null || this.me().is_platform_admin;
      return this.asProfile(p, withItems);
    });
  }

  createProfile(owner: PolicyOwner, body: ProfileCreate): Promise<Profile> {
    return this.respond('createProfile', () => {
      const o = this.checkOwner(owner, true);
      const reason = requireReason(body.reason);
      if (!PROFILE_NAME_RE.test(body.name ?? '')) return fail(422, 'invalid_name', 'Invalid name.');
      if ((body.description ?? '').length > 500) return fail(422, 'invalid_description', 'Too long.');
      const taken =
        o === null
          ? this.db.profiles.some((p) => p.name === body.name)
          : this.db.profiles.some((p) => p.name === body.name && (p.tenant_id === o || p.tenant_id === null));
      if (taken) return fail(409, 'name_taken', 'That name is taken.');
      const p: MockProfile = { id: nextId(this.db, 'prof'), tenant_id: o, name: body.name, description: body.description ?? '', status: 'active', created_at: this.iso() };
      this.db.profiles.push(p);
      this.audit({ tenant_id: o, action: 'profile.create', object_kind: 'profile', object_id: p.id, before: null, after: { name: p.name }, reason });
      return this.asProfile(p, true);
    });
  }

  disableProfile(owner: PolicyOwner, profileId: Id, reason: string): Promise<Profile> {
    return this.respond('disableProfile', () => {
      const o = this.checkOwner(owner, true);
      const r = requireReason(reason);
      const p = this.db.profiles.find((x) => x.id === profileId && x.tenant_id === o);
      if (!p) return fail(404, 'profile_not_found', 'No such profile of this owner.');
      if (p.status === 'disabled') return fail(409, 'already_disabled', 'Already disabled.');
      p.status = 'disabled';
      this.audit({ tenant_id: o, action: 'profile.disable', object_kind: 'profile', object_id: p.id, before: { status: 'active' }, after: { status: 'disabled' }, reason: r });
      return this.asProfile(p, true);
    });
  }

  // ---- scopes and sessions ---------------------------------------------------------

  private asScope(s: MockScope): Scope {
    const { token_hash: _h, ...rest } = s;
    return { ...rest, environment: this.envRef(s.environment_id), calls_left: Math.max(0, s.max_calls - s.calls_used), status: scopeStatus(s, this.now()) };
  }

  private isAdmin(tenantId: Id): boolean {
    return this.me().is_platform_admin || this.membership(tenantId)?.role === 'admin';
  }

  /** A scope the caller may see: their own, or any for an administrator. */
  private visibleScope(tenantId: Id, scopeId: Id): MockScope {
    const s = this.db.scopes.find((x) => x.id === scopeId && x.tenant_id === tenantId);
    if (!s || (s.person_id !== this.actorId && !this.isAdmin(tenantId))) return fail(404, 'scope_not_found', 'No such scope.');
    return s;
  }

  createScope(tenantId: Id, body: ScopeCreate): Promise<ScopeCreated> {
    return this.respond('createScope', () => this.createScopeFrom(tenantId, null, body));
  }

  /**
   * As if a subagent called createScope with the token of `parentScopeId`: a child scope.
   * The browser holds only a session token, so only tests and previews use this.
   */
  createChildScope(tenantId: Id, parentScopeId: Id, body: ScopeCreate): Promise<ScopeCreated> {
    return this.respond('createScope', () => this.createScopeFrom(tenantId, parentScopeId, body));
  }

  /**
   * A whitelist entry's or scope pattern's level (D56), as the core's checkTargetLevel: a
   * primary kind takes a target pattern and no parent; a secondary kind needs one exact
   * parent that passes the parent kind's format, and takes "*" or one key in the format of
   * the value its sources name. Returns the parent, or null for a primary pattern.
   */
  private checkTargetLevel(packId: string, kind: string, parent: string, pattern: string): string | null {
    const parentKind = secondaryKinds(this.db.commands).get(packId)?.get(kind);
    const formatsOf = (k: string) => {
      const out = new Set<string>();
      for (const c of this.db.commands) {
        if (c.pack_id !== packId) continue;
        for (const x of [...c.schema.flags, ...c.schema.arguments]) if (x.target === k && x.format) out.add(x.format);
      }
      return [...out];
    };
    if (!parentKind) {
      if (parent) return fail(422, 'invalid_parent_target', kind + ' is a primary target kind of pack ' + packId + ', so the entry takes no parent_target');
      const why = validateTargetPattern(pattern, kind);
      if (why) return fail(422, 'invalid_pattern', 'pattern "' + pattern + '" ' + why);
      return null;
    }
    if (!parent) return fail(422, 'invalid_parent_target', kind + ' is inside a ' + parentKind + ' in pack ' + packId + ': name the ' + parentKind + ' in parent_target');
    for (const f of formatsOf(parentKind)) {
      if (FORMATS[f] && !FORMATS[f].test(parent)) {
        return fail(422, 'invalid_parent_target', 'parent_target "' + parent + '" is not a valid ' + parentKind + ' (' + f + '), so no request could name it');
      }
    }
    if (pattern === '*') return parent;
    if (pattern.startsWith('~')) {
      return fail(422, 'invalid_pattern', 'pattern "' + pattern + '" is a personal space key, which an entry cannot name; personal spaces are reachable only through "*"');
    }
    // One key, as CheckSecondaryPattern: ":" is allowed (a Teams channel id).
    const keyProblem = validateSecondaryPattern(pattern);
    if (keyProblem) return fail(422, 'invalid_pattern', 'pattern "' + pattern + '" ' + keyProblem);
    const formats = formatsOf(kind);
    if (formats.length === 0) return fail(422, 'invalid_pattern', 'no command of pack ' + packId + ' names a ' + kind + ', so only "*" can match');
    for (const f of formats) {
      const vf = VALUE_FORMAT[f] ?? f;
      if (FORMATS[vf] && !FORMATS[vf].test(pattern)) {
        return fail(422, 'invalid_pattern', 'pattern "' + pattern + '" is not a valid ' + kind + ' (format ' + vf + '), so no request could name it');
      }
      if (vf === 'confluence-space' && /^[0-9]+$/.test(pattern)) {
        return fail(422, 'invalid_pattern', 'pattern "' + pattern + '" is all digits, which the backend may read as a space id and so reach another space; use the space\'s key, or "*"');
      }
    }
    return parent;
  }

  /** The core's narrow-only check (architecture.md section 7), part by part. */
  private createScopeFrom(tenantId: Id, parentId: Id | null, body: ScopeCreate): ScopeCreated {
    this.check('tenant-member', tenantId);
    const now = this.now();
    let parent: MockScope | null = null;
    let session: Session | undefined;
    if (parentId) {
      parent = this.db.scopes.find((x) => x.id === parentId && x.person_id === this.actorId) ?? null;
      if (!parent) return fail(404, 'scope_not_found', 'No such scope.');
      const st = scopeStatus(parent, now);
      if (st === 'revoked' || st === 'expired') return fail(409, 'parent_unusable', 'The parent scope is ' + st + '.');
      session = this.db.sessions.find((x) => x.id === parent!.session_id);
    } else {
      session = this.mySession() ?? undefined;
    }
    if (!session) return fail(401, 'session_expired', 'No session.');
    if (session.revoked_at) return fail(409, 'parent_unusable', 'The session was revoked.');
    if (session.tenant_id !== tenantId) return fail(409, 'scope_tenant', 'A scope is created in its session’s tenant.');
    const chain = parent ? scopeChain(this.db, parent) : [];
    if (chain.some((x) => scopeStatus(x, now) === 'revoked' || scopeStatus(x, now) === 'expired')) return fail(409, 'parent_unusable', 'A scope above is unusable.');
    if (chain.length + 1 > 8) return fail(422, 'too_deep', 'Scopes stand at most 8 deep.');

    const commands = body.commands ?? [];
    const targets = body.targets ?? [];
    if (commands.length === 0) return fail(422, 'missing_field', 'Name at least one command.');
    if (commands.length > 50 || targets.length > 100) return fail(422, 'too_many', 'Too many commands or targets.');
    const wider = (what: string): never => fail(403, 'wider_than_parent', what);

    // The environment: the parent's when it has one; a child that names none takes it.
    const parentEnv = chainEnvironment(chain);
    let envId: string | null = null;
    if (body.environment) {
      envId = matchEnvironment(this.db.environments, body.environment)?.id ?? fail(422, 'unknown_environment', 'No such environment.');
      if (parentEnv && envId !== parentEnv) wider('The environment is not the parent scope’s.');
    } else envId = parentEnv;

    const allowedCommands = commands.map((c) => {
      const pack = this.db.packs.find((p) => p.id === c.pack);
      if (!pack) return fail(422, 'unknown_pack', 'Unknown pack ' + c.pack + '.');
      if (validateCommandPattern(c.command_pattern)) return fail(422, 'invalid_command_pattern', 'Invalid command pattern.');
      const covered = this.db.commands.filter((x) => x.pack_id === pack.id && x.review_state !== 'removed' && commandPatternMatches(c.command_pattern, x.path));
      if (covered.length === 0) return fail(422, 'no_command', pack.id + ' "' + c.command_pattern + '" covers no command.');
      for (const cmd of covered) {
        const name = pack.id + ' ' + cmd.path;
        const enabled = this.db.settings.some((x) => x.tenant_id === tenantId && x.pack_id === pack.id && x.command_path === cmd.path && x.enabled);
        if (cmd.operation !== 'read' || !enabled || cmd.review_state !== 'reviewed') wider(name + ' is not an enabled, reviewed read command here.');
        const allowed = policyAllowsCommand(this.db, { tenantId, personId: session!.person_id, profileId: session!.profile_id, packId: pack.id, path: cmd.path, environmentId: envId });
        if (!allowed) wider('Policy does not allow ' + name + ' for your session.');
        for (const above of chain) {
          if (!above.allowed_commands.some((a) => a.pack_id === pack.id && commandPatternMatches(a.command_pattern, cmd.path))) wider(name + ' is outside scope ' + above.id + '.');
        }
      }
      return { pack_id: pack.id, command_pattern: c.command_pattern };
    });
    const seen = new Set(allowedCommands.map((c) => c.pack_id + ' ' + c.command_pattern));
    if (seen.size !== allowedCommands.length) return fail(422, 'duplicate', 'A command is listed twice.');

    const tenantLayer = currentLayer(this.db, tenantId, '');
    const platformLayer = currentLayer(this.db, null, '');
    const profile = session.profile_id ? this.db.profiles.find((p) => p.id === session!.profile_id) : undefined;
    const profileLayer = profile ? currentLayer(this.db, profile.tenant_id, '') : null;
    const envOk = (w: { environment_id: string | null }) => w.environment_id === null || w.environment_id === envId;
    // As the core (internal/admin/scope.go): the same pack, kind, pattern and parent twice is `duplicate`.
    const seenTargets = new Set<string>();
    const allowedTargets = targets.map((t) => {
      const pack = this.db.packs.find((p) => p.id === t.pack);
      if (!pack) return fail(422, 'unknown_pack', 'Unknown pack ' + t.pack + '.');
      if (!pack.target_kinds.includes(t.target_kind as never)) return fail(422, 'unknown_target_kind', 'Unknown target kind.');
      const parent = this.checkTargetLevel(pack.id, t.target_kind, t.parent_target ?? '', t.pattern);
      const key = [pack.id, t.target_kind, t.pattern, parent ?? ''].join(' | ');
      if (seenTargets.has(key)) return fail(422, 'duplicate', 'target ' + pack.id + ' ' + t.target_kind + ' ' + t.pattern + (parent ? ' in ' + parent : '') + ' is listed twice');
      seenTargets.add(key);
      if (parent) return { pack_id: pack.id, target_kind: t.target_kind, pattern: t.pattern, parent_target: parent };
      const ofKind = (w: { pack_id: string; target_kind: string; parent_target: string | null }) =>
        w.pack_id === pack.id && w.target_kind === t.target_kind && w.parent_target === null;
      const label = t.target_kind + ' ' + t.pattern;
      const platformEntries = platformLayer.entries.filter((w) => ofKind(w) && w.subject_kind === 'tenant' && (w.subject_id === null || w.subject_id === tenantId));
      if (platformEntries.length && !platformEntries.some((w) => envOk(w) && targetPatternCovers(w.pattern, t.pattern, t.target_kind))) wider(label + ' is outside the platform’s whitelist.');
      if (!tenantLayer.entries.some((w) => ofKind(w) && w.subject_kind === 'tenant' && envOk(w) && targetPatternCovers(w.pattern, t.pattern, t.target_kind))) wider(label + ' is outside this tenant’s whitelist.');
      if (profileLayer && !profileLayer.entries.some((w) => ofKind(w) && w.subject_kind === 'profile' && w.subject_id === profile!.id && envOk(w) && targetPatternCovers(w.pattern, t.pattern, t.target_kind))) {
        wider(label + ' is outside the whitelist of profile ' + profile!.name + '.');
      }
      for (const above of chain) {
        const theirs = above.allowed_targets.filter((a) => a.pack_id === pack.id);
        if (theirs.length && !theirs.some((a) => a.target_kind === t.target_kind && a.parent_target === null && targetPatternCovers(a.pattern, t.pattern, t.target_kind))) wider(label + ' is outside scope ' + above.id + '.');
      }
      return { pack_id: pack.id, target_kind: t.target_kind, pattern: t.pattern, parent_target: null as string | null };
    });
    // A project or space pattern (D56) needs its site listed in the scope too, and must be
    // within every whitelist and every scope above that lists that kind for the site ("*"
    // only where each such one has "*").
    const kindsOf = secondaryKinds(this.db.commands);
    for (const t of allowedTargets) {
      if (t.parent_target === null) continue;
      const parentKind = kindsOf.get(t.pack_id)?.get(t.target_kind) ?? '';
      const what = 'target ' + t.pack_id + ' ' + t.target_kind + ' ' + t.pattern + ' in ' + t.parent_target;
      if (!allowedTargets.some((x) => x.pack_id === t.pack_id && x.target_kind === parentKind && x.parent_target === null && targetPatternMatches(x.pattern, t.parent_target!, parentKind))) {
        return fail(422, 'invalid_parent_target', what + ' needs the scope to list ' + parentKind + ' ' + t.parent_target + ' too');
      }
      const covers = (pattern: string) => pattern === '*' || pattern === t.pattern;
      const layers: { label: string; entries: WhitelistEntry[] }[] = [
        { label: 'platform', entries: platformLayer.entries.filter((w) => w.subject_kind === 'tenant' && (w.subject_id === null || w.subject_id === tenantId)) },
        { label: 'tenant', entries: tenantLayer.entries.filter((w) => w.subject_kind === 'tenant') },
      ];
      if (profileLayer && profile) layers.push({ label: 'profile ' + profile.name, entries: profileLayer.entries.filter((w) => w.subject_kind === 'profile' && w.subject_id === profile.id) });
      for (const ly of layers) {
        const listed = ly.entries.filter((w) => w.pack_id === t.pack_id && w.target_kind === t.target_kind && w.parent_target === t.parent_target);
        if (listed.length && !listed.some((w) => envOk(w) && covers(w.pattern))) {
          wider(what + ' is wider than your session may reach: the ' + ly.label + ' whitelist does not allow ' + t.target_kind + ' ' + t.pattern + ' in ' + t.parent_target);
        }
      }
      for (const above of chain) {
        const theirs = above.allowed_targets.filter((a) => a.pack_id === t.pack_id && a.target_kind === t.target_kind && a.parent_target === t.parent_target);
        if (theirs.length && !theirs.some((a) => covers(a.pattern))) wider(what + ' is wider than the parent scope ' + above.id + ' allows');
      }
    }

    // Expiry and budget: never past what the session and every scope above may give.
    const ceilings = [Date.parse(session.expires_at ?? '') || Infinity, ...chain.map((x) => Date.parse(x.expires_at))];
    const latest = Math.min(...ceilings);
    if (body.ttl_seconds !== undefined && (!Number.isInteger(body.ttl_seconds) || body.ttl_seconds < 1 || body.ttl_seconds > 604800)) return fail(422, 'invalid_ttl', 'Invalid time to live.');
    let expires = now + (body.ttl_seconds ?? 3600) * 1000;
    if (expires > latest) {
      if (body.ttl_seconds !== undefined) wider('The scope would outlive ' + (chain.length ? 'the scope above it' : 'your session') + '.');
      expires = latest;
    }
    if (body.max_calls !== undefined && (!Number.isInteger(body.max_calls) || body.max_calls < 1 || body.max_calls > 1_000_000)) return fail(422, 'invalid_max_calls', 'Invalid call budget.');
    const parentLeft = parent ? Math.max(0, parent.max_calls - parent.calls_used) : Infinity;
    let maxCalls = body.max_calls ?? 100;
    if (maxCalls > parentLeft) {
      if (body.max_calls !== undefined) wider('The budget is more than the parent scope has left (' + parentLeft + ').');
      maxCalls = parentLeft;
    }
    if (maxCalls < 1) wider('The parent scope has no calls left.');

    const bytes = new Uint8Array(32);
    crypto.getRandomValues(bytes);
    const token = 'tg_scope_' + [...bytes].map((b) => b.toString(16).padStart(2, '0')).join('');
    const scope: MockScope = {
      id: nextId(this.db, 'scp'),
      tenant_id: tenantId,
      session_id: session.id,
      parent_scope_id: parent?.id ?? null,
      person_id: this.actorId,
      allowed_commands: allowedCommands,
      allowed_targets: allowedTargets,
      environment_id: envId,
      max_calls: maxCalls,
      calls_used: 0,
      created_at: this.iso(),
      expires_at: new Date(expires).toISOString(),
      revoked_at: null,
      token_hash: chainHash(token),
    };
    this.db.scopes.push(scope);
    // The audit event names the scope, never its token.
    this.audit({ tenant_id: tenantId, action: 'scope.create', object_kind: 'scope', object_id: scope.id, before: null, after: { commands: allowedCommands, targets: allowedTargets, max_calls: maxCalls }, reason: body.reason?.trim() || 'created with tg scope create' });
    return { scope: this.asScope(scope), token };
  }

  listScopes(tenantId: Id, params: PageParams = {}): Promise<ScopePage> {
    return this.respond('listScopes', () => {
      this.check('tenant-member', tenantId);
      const admin = this.isAdmin(tenantId);
      const rows = this.db.scopes
        .filter((s) => s.tenant_id === tenantId && (admin || s.person_id === this.actorId))
        .sort((a, b) => b.created_at.localeCompare(a.created_at))
        .map((s) => this.asScope(s));
      return pageOf(rows, params.cursor, params.limit);
    });
  }

  getScope(tenantId: Id, scopeId: Id): Promise<Scope> {
    return this.respond('getScope', () => {
      this.check('tenant-member', tenantId);
      return this.asScope(this.visibleScope(tenantId, scopeId));
    });
  }

  revokeScope(tenantId: Id, scopeId: Id, reason?: string): Promise<ScopeRevoked> {
    return this.respond('revokeScope', () => {
      this.check('tenant-member', tenantId);
      const root = this.visibleScope(tenantId, scopeId);
      // The scope and every scope created from it.
      const tree: MockScope[] = [root];
      for (let i = 0; i < tree.length; i++) tree.push(...this.db.scopes.filter((x) => x.parent_scope_id === tree[i]!.id));
      const live = tree.filter((x) => !x.revoked_at);
      if (live.length === 0) return fail(409, 'already_revoked', 'Already revoked.');
      const at = this.iso();
      live.forEach((x) => (x.revoked_at = at));
      const revoked = live.map((x) => x.id);
      this.audit({ tenant_id: tenantId, action: 'scope.revoke', object_kind: 'scope', object_id: root.id, before: null, after: { revoked }, reason: reason?.trim() || 'revoked with tg scope revoke' });
      return { scope_id: root.id, revoked };
    });
  }

  revokeSession(tenantId: Id, sessionId: Id, reason?: string): Promise<SessionRevoked> {
    return this.respond('revokeSession', () => {
      this.check('tenant-member', tenantId);
      const s = this.db.sessions.find((x) => x.id === sessionId && x.tenant_id === tenantId);
      if (!s || (s.person_id !== this.actorId && !this.isAdmin(tenantId))) return fail(404, 'session_not_found', 'No such session.');
      if (s.revoked_at) return fail(409, 'already_revoked', 'Already revoked.');
      const at = this.iso();
      s.revoked_at = at;
      const scopes = this.db.scopes.filter((x) => x.session_id === s.id && !x.revoked_at);
      scopes.forEach((x) => (x.revoked_at = at));
      const revoked_scopes = scopes.map((x) => x.id);
      this.audit({ tenant_id: tenantId, action: 'session.revoke', object_kind: 'session', object_id: s.id, before: null, after: { revoked_scopes }, reason: reason?.trim() || 'session revoked' });
      return { session_id: s.id, revoked_scopes };
    });
  }

}
