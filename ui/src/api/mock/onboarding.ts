// Guided onboarding in the mock client's API, for the "Add connection" page. It follows
// internal/admin/onboarding.go: the same steps in the same order, each found by its natural
// key first and reported `exists` when done, the same codes, and the same rule that no
// onboarding body or answer ever holds a secret. Secrets go only through the mock's
// setCredentialSecret, which records `rotated_at` and the person-entered expiry, never the value.
//
// The onboarding blocks below are copied from packs/<pack>/pack.yaml (pack-format.md section
// 12): help, prompts, choices, the host import, the verify read, the listing reads and the
// default reads. The contract carries none of it, so only the mock knows it. Where the mock's
// catalog (commands.ts) lacks a command a block names (sf's `sobject list` and `apex ... log`),
// the read is `unavailable` and skipped, and verify answers `command_not_found`, as the core
// would for a grammar without it. What the listing reads and verify "answer" is canned: the
// mock runs no backend, but every read goes through the mock's decide() first, as the core's
// goes through decide then run.

import { ApiError } from '../client';
import type {
  AuditEvent,
  CatalogCommand,
  Connection,
  CredentialRef,
  Execution,
  OnboardingApply,
  OnboardingHostImport,
  OnboardingInput,
  OnboardingPlan,
  OnboardingResult,
  OnboardingRotate,
  OnboardingRotation,
  OnboardingStatus,
  OnboardingStatusList,
  OnboardingStatusParams,
  OnboardingStep,
  OnboardingTargets,
  OnboardingTargetsRequest,
  OnboardingVariable,
  OnboardingVerify,
  OnboardingVerifyRequest,
  Pack,
  Rule,
  TargetKind,
  TargetPick,
  WhitelistEntry,
} from '../types';
import { canEnable, validateNote, validateReason } from '../../lib/catalog';
import { isSuffixPattern, isValidTarget } from '../../lib/policy';
import { secondaryKinds } from '../../lib/targets';
import { TEAM, CHANNEL } from './commands';
import { decide } from './engine';
import { draftsOf, matchEnvironment, nextId, writeVersion, type EntryDraft, type FixtureDb, type RuleDraft } from './fixtures';

// ---- the packs' onboarding blocks -------------------------------------------------------

interface MockHelp {
  text: string;
  /** An https link; `<host>` is the connection's host. */
  link?: string;
}

interface MockRead {
  command: string;
  args?: string[];
}

export interface MockOnboardingBlock {
  /** `onboarding.host_example`: an invented host, the host field's placeholder. */
  hostExample?: string;
  help: { local: MockHelp | null; docker: MockHelp | null };
  prompts: { name?: string; pattern?: string; prompt: string }[];
  choices?: string[];
  /** `connection.credential` of the pack.yaml: variables in every mode, or the isolated mode's. */
  credential: {
    variables?: string[];
    /** `optional_variables` (D126): names a reference may supply and need not, in every mode. */
    optional?: string[];
    /** Each set's names and patterns (`DEMO_<NAME>_USER`). */
    one_of?: { variables?: string[]; patterns?: string[] }[];
    /** A CLI pack without credential variables, in docker mode: its secret and optional names. */
    isolated?: { secret: string; optional?: string[]; imported?: boolean };
  };
  /** `connection.host.target`: the kind the connection's host is (twg's site). */
  hostTarget?: TargetKind;
  /** `container.refused`: why the pack cannot run in a container. */
  containerRefused?: string;
  hostImport?: { variable: string; args: string[]; value: string; answers: Record<string, string> };
  verify: MockRead;
  targetsFrom?: (MockRead & { kind: TargetKind })[];
  defaultReads: string[];
}

const STATION_HELP: MockHelp = {
  text: "A Weather demo API key, made on your account page. The same in every mode.",
};
const GCX_HELP: MockHelp = {
  text: 'Your Grafana login (user name and password), or a token of a Grafana service account with the Viewer role, made under Administration, Service accounts. The same in every mode.',
  link: 'https://<host>/org/serviceaccounts',
};
const LIBRARY_HELP: MockHelp = {
  text: "A Library demo API token, made on your profile's settings page. The same in every mode.",
  link: 'https://<host>/settings/api-keys',
};
const RD_HELP: MockHelp = {
  text: 'A personal API token of a read-only Rundeck user, made on your Rundeck profile page (an administrator may have to allow token creation first). The same in every mode.',
  link: 'https://<host>/user/profile',
};

/** A reference's variables for a person: "secret A", or "secrets A, B and C" (as the core says it). */
function secretsWord(vars: string[]): string {
  if (vars.length === 0) return 'secrets';
  if (vars.length === 1) return `secret ${vars[0]}`;
  return `secrets ${vars.slice(0, -1).join(', ')} and ${vars[vars.length - 1]}`;
}

/** s with a capital first letter. */
function sentence(s: string): string {
  return s.charAt(0).toUpperCase() + s.slice(1);
}

/** Copied from packs/<pack>/pack.yaml, `onboarding:` and `connection.credential`. */
export const MOCK_ONBOARDING: Record<string, MockOnboardingBlock> = {
  glab: {
    hostExample: 'gitlab.example.test',
    help: {
      local: {
        text: 'Nothing to create: sign in once with glab auth login on this machine. A local core runs glab with your own login. Writes (glab mr create) need that login\'s token to have the api scope; the reads need only read_api.',
      },
      docker: {
        text: "A GitLab personal access token with the read_api scope, made on your GitLab's access token page (the link opens it with the name and the scope filled in). Writes (glab mr create) would need the api scope, but a core in a container refuses them for now, so read_api is the scope to give.",
        link: 'https://<host>/-/user_settings/personal_access_tokens?name=tg&scopes=read_api',
      },
    },
    prompts: [{ name: 'GITLAB_TOKEN', prompt: 'Your GitLab personal access token (scope read_api)' }],
    credential: { isolated: { secret: 'GITLAB_TOKEN' } },
    verify: { command: 'mr list', args: ['--per-page', '1', '--output', 'json'] },
    defaultReads: ['mr list', 'mr view', 'ci status', 'repo view', 'repo list', 'ci list', 'ci get'],
  },
  sf: {
    hostExample: 'login.example.test',
    help: {
      local: { text: 'Nothing to create: sign in to the org once with sf org login web on this machine. A local core runs sf with your own logins.' },
      docker: {
        text: 'Your org login as an SFDX auth URL (force://...; it holds a refresh token, so treat it as a password). The client can read it from your own sf login on this machine, with your confirmation, or run sf org display --verbose with --target-org and your username and copy the Sfdx Auth Url.',
      },
    },
    prompts: [{ name: 'SFDX_AUTH_URL', prompt: "Your org's SFDX auth URL (force://...)" }],
    credential: { isolated: { secret: 'SFDX_AUTH_URL', imported: true } },
    hostImport: {
      variable: 'SFDX_AUTH_URL',
      args: ['org', 'display', '--verbose', '--json', '--target-org', '<org>'],
      value: 'result.sfdxAuthUrl',
      answers: { org: 'result.username' },
    },
    verify: { command: 'sobject list', args: ['--json'] },
    defaultReads: ['sobject describe', 'sobject list', 'data query', 'apex get log', 'apex list log'],
  },
  twg: {
    hostExample: 'jira.example.test',
    help: {
      local: { text: "Nothing to create: sign in once with twg login on this machine. A local core runs twg with your own login; the connection's host is your Atlassian site." },
      docker: {
        text: 'A TWG app token, made from twg\'s own link to the Atlassian API token page (change the expiry there if you want). Its scopes are all, write included: the gateway keeps twg to reads. Leave TWG_USER unset.',
        link: 'https://id.atlassian.com/manage-profile/security/api-tokens?autofillToken=&appId=twg&selectedScopes=all&expiryDays=30',
      },
    },
    prompts: [{ name: 'TWG_TOKEN', prompt: 'Your TWG app token' }],
    credential: { isolated: { secret: 'TWG_TOKEN', optional: ['TWG_USER'] } },
    hostTarget: 'site',
    verify: { command: 'jira workitem search', args: ['tg', '--limit', '1', '--output', 'json'] },
    defaultReads: [
      'jira workitem get',
      'jira workitem search',
      'jira workitem query',
      'confluence content get',
      'confluence content list',
      'confluence search query',
      'confluence search text',
    ],
  },
  gcx: {
    hostExample: 'grafana.example.test',
    help: { local: GCX_HELP, docker: GCX_HELP },
    prompts: [
      { name: 'GRAFANA_USER', prompt: 'Your Grafana user name' },
      { name: 'GRAFANA_PASSWORD', prompt: 'Your Grafana password' },
      { name: 'GRAFANA_TOKEN', prompt: 'The Grafana service-account token (Viewer role)' },
    ],
    choices: ['Grafana user name and password (basic auth)', 'Grafana service-account token'],
    credential: { one_of: [{ variables: ['GRAFANA_USER', 'GRAFANA_PASSWORD'] }, { variables: ['GRAFANA_TOKEN'] }] },
    verify: { command: 'datasources list', args: ['--output', 'json'] },
    targetsFrom: [{ kind: 'datasource', command: 'datasources list', args: ['--output', 'json'] }],
    defaultReads: [
      'datasources list',
      'datasources get',
      'datasources health',
      'metrics query',
      'metrics labels',
      'metrics series',
      'metrics metadata',
      'metrics list-names',
      'logs query',
      'logs labels',
      'logs series',
      'logs metrics',
      'logs query-patterns',
    ],
  },
  paperback: {
    hostExample: 'paperback.example.test',
    help: { local: LIBRARY_HELP, docker: LIBRARY_HELP },
    prompts: [{ name: 'DEMO_API_KEY', prompt: 'Your Library API token' }],
    credential: { variables: ['DEMO_API_KEY'] },
    verify: { command: 'list-shelves' },
    targetsFrom: [{ kind: 'project', command: 'list-shelves' }],
    defaultReads: ['list-shelves', 'list-books', 'get-book', 'list-authors'],
  },
  forecast: {
    hostExample: 'forecast.example.test',
    help: { local: STATION_HELP, docker: STATION_HELP },
    prompts: [{ name: 'DEMO_API_KEY', prompt: 'Your Weather API key' }],
    credential: { variables: ['DEMO_API_KEY'] },
    verify: { command: 'list-stations' },
    defaultReads: ['get-forecast', 'list-stations'],
  },
  m365: {
    hostExample: 'teams.example.test',
    help: {
      local: { text: 'Nothing to create: sign in once with m365 login --authType browser on this machine. A local core runs m365 with your own sign-in and never signs in or out itself.' },
      docker: null,
    },
    prompts: [],
    credential: {},
    containerRefused:
      'Teams (m365) is left out of a core in a container: m365 takes no token it is given, and its sign-in is a browser login on the developer\'s own machine; use a local core (mode 1) for Teams',
    verify: { command: 'teams team list', args: ['--joined', '--output', 'json'] },
    targetsFrom: [
      { kind: TEAM, command: 'teams team list', args: ['--joined', '--output', 'json'] },
      { kind: CHANNEL, command: 'teams channel list', args: ['--output', 'json'] },
    ],
    defaultReads: [
      'teams team list',
      'teams team get',
      'teams team app list',
      'teams user list',
      'teams channel list',
      'teams channel get',
      'teams channel member list',
      'teams message list',
      'teams message get',
      'teams message reply list',
      'teams tab list',
      'teams tab get',
      'teams funsettings list',
      'teams guestsettings list',
      'teams membersettings list',
      'teams messagingsettings list',
    ],
  },
  rd: {
    hostExample: 'rundeck.example.test',
    help: { local: RD_HELP, docker: RD_HELP },
    prompts: [{ name: 'RD_TOKEN', prompt: 'Your Rundeck API token' }],
    credential: { variables: ['RD_TOKEN'] },
    verify: { command: 'projects list' },
    targetsFrom: [{ kind: 'project', command: 'projects list' }],
    defaultReads: ['projects list', 'projects readme get', 'projects acls list', 'projects acls get', 'jobs list', 'executions list', 'executions query', 'executions metrics', 'nodes list'],
  },
};

/** What the mock's listing reads "answer": value and label pairs only, as the core keeps. Invented. */
export const MOCK_TARGET_CHOICES: Record<string, Partial<Record<TargetKind, { value: string; label: string }[]>>> = {
  gcx: {
    datasource: [
      { value: 'loki-uat', label: 'Loki (uat)' },
      { value: 'prometheus-uat', label: 'Prometheus (uat)' },
      { value: 'tempo-uat', label: 'Tempo (uat)' },
    ],
  },
  paperback: {
    project: [
      { value: 'shelf-1', label: 'Fiction' },
      { value: 'shelf-2', label: 'Reference' },
    ],
  },
  rd: {
    project: [
      { value: 'ops-jobs', label: 'ops-jobs' },
      { value: 'nightly-batch', label: 'nightly-batch' },
    ],
  },
  m365: {
    [TEAM]: [
      { value: '0a1b2c3d-1111-4222-8333-444455556666', label: 'Platform team' },
      { value: '7f6e5d4c-aaaa-4bbb-8ccc-ddddeeeeffff', label: 'Incident room' },
    ],
    [CHANNEL]: [
      { value: '19:general0example@thread.tacv2', label: 'General' },
      { value: '19:alerts0example@thread.tacv2', label: 'Alerts' },
    ],
  },
};

// ---- the mock client's side --------------------------------------------------------------

type AuditInput = Omit<AuditEvent, 'seq' | 'id' | 'prev_hash' | 'hash' | 'at' | 'actor_person_id' | 'actor'>;

/** What the onboarding mock needs of the mock client. */
export interface OnboardHost {
  readonly db: FixtureDb;
  readonly actorId: string;
  readonly mode: 'local' | 'docker';
  readonly store: 'refuse' | 'unavailable' | null;
  isPlatformAdmin(): boolean;
  iso(): string;
  now(): number;
  audit(e: AuditInput): void;
  /** The mock client's checkTargetLevel: the parent for a secondary pattern, null for a primary one. */
  checkTargetLevel(packId: string, kind: string, parent: string, pattern: string): string | null;
  envFileCheck(p: string): { path: string } | { problem: string };
  /** What the backend does when a read is allowed to run: exit 0, or fail. */
  runOutcome(packId: string): 'ok' | 'failing';
  upstreamValid(host: string): boolean;
}

const fail = (status: number, code: string, message: string): never => {
  throw new ApiError(status, code, message);
};

const MAX_PICKS = 100;
const EXPIRING_DAYS = 14;
const DAY = 86_400_000;

type StepId = OnboardingStep['id'];
type StepState = OnboardingStep['state'];
const step = (id: StepId, state: StepState, detail: string, error_code: string | null = null): OnboardingStep => ({ id, state, detail, error_code });

interface Resolved {
  pack: Pack;
  block: MockOnboardingBlock;
  envId: string;
  envName: string;
  host: string;
  reads: string[];
  picks: TargetPick[];
  envNeeded: string[];
}

interface CredNeed {
  none: boolean;
  required: string[];
  optional: string[];
  patterns: string[];
  sets: number;
  choice: number;
}

interface Situation {
  conn: Connection | null;
  cred: CredentialRef | null;
  rules: Rule[];
  entries: WhitelistEntry[];
  versionId: string | null;
  cmds: Map<string, CatalogCommand>;
  settings: Map<string, boolean>;
}

const patternParts = (p: string) => {
  const [prefix = '', suffix = ''] = p.split('<NAME>');
  return { prefix, suffix };
};
const patternHas = (p: string, v: string) => {
  const { prefix, suffix } = patternParts(p);
  return v.length > prefix.length + suffix.length && v.startsWith(prefix) && v.endsWith(suffix);
};

const hasCredentialVariables = (b: MockOnboardingBlock) =>
  (b.credential.variables?.length ?? 0) > 0 || (b.credential.optional?.length ?? 0) > 0 || (b.credential.one_of?.length ?? 0) > 0;

/** Every credential variable optional (D126, pack.RequiresNoCredential): a connection may supply none. */
const requiresNoCredential = (b: MockOnboardingBlock) =>
  (b.credential.optional?.length ?? 0) > 0 && (b.credential.variables?.length ?? 0) === 0 && (b.credential.one_of?.length ?? 0) === 0;

/** A pack's optional variables with their verb, as the core says it: "A is", or "A and B are". */
function optionalWord(vars: string[]): string {
  if (vars.length === 0) return 'credential variables are';
  if (vars.length === 1) return `${vars[0]} is`;
  return `${vars.slice(0, -1).join(', ')} and ${vars[vars.length - 1]} are`;
}

/** Guided onboarding against the mock's state. Each method is one route. */
export class MockOnboarding {
  constructor(private readonly h: OnboardHost) {}

  private get db() {
    return this.h.db;
  }

  // ---- what plan and apply were given -----------------------------------------------------

  private resolve(input: OnboardingInput): Resolved {
    const pack = this.db.packs.find((p) => p.id === input.pack_id);
    if (!pack) return fail(422, 'unknown_pack', `no pack ${JSON.stringify(input.pack_id ?? '')} is loaded`);
    const block = MOCK_ONBOARDING[pack.id];
    if (!block) return fail(422, 'no_onboarding', `pack ${pack.id} has no onboarding block; set it up with tg admin connection add`);
    const { envId, envName } = this.environment(pack, input.environment);
    const envNeeded = !input.environment && pack.has_environments ? this.db.environments.filter((e) => e.status === 'active').map((e) => e.label).sort() : [];
    let host = '';
    if (input.host) {
      if (!this.h.upstreamValid(input.host)) fail(422, 'invalid_upstream', 'host must be a host name with an optional port, with no scheme or path');
      host = input.host;
    }
    let reads = [...block.defaultReads];
    if (input.reads) {
      reads = [];
      for (const r of input.reads) {
        if (!block.defaultReads.includes(r) || reads.includes(r)) {
          fail(422, 'invalid_reads', `reads lists each of pack ${pack.id}'s default reads at most once (${block.defaultReads.join(', ')}); ${JSON.stringify(r)} is not one, or is listed twice`);
        }
        reads.push(r);
      }
    }
    const targets = input.targets ?? [];
    if (targets.length > MAX_PICKS) fail(422, 'too_many_targets', `at most ${MAX_PICKS} whitelist picks in one apply`);
    const picks: TargetPick[] = [];
    for (const t of targets) {
      if (!pack.target_kinds.includes(t.kind)) fail(422, 'unknown_target_kind', `pack ${pack.id} has no target kind ${JSON.stringify(t.kind)}`);
      // As POST .../policy/whitelist: no bare "*" for a primary kind (D72).
      this.h.checkTargetLevel(pack.id, t.kind, t.parent_target ?? '', t.pattern);
      if (!picks.some((p) => p.kind === t.kind && p.pattern === t.pattern && (p.parent_target ?? '') === (t.parent_target ?? ''))) picks.push(t);
    }
    return { pack, block, envId, envName, host, reads, picks, envNeeded };
  }

  private environment(pack: Pack, ref: string | undefined): { envId: string; envName: string } {
    if (!ref) return { envId: '', envName: '' };
    if (!pack.has_environments) return fail(422, 'environment_not_applicable', `pack ${pack.id} has no environments`);
    const env = matchEnvironment(this.db.environments, ref);
    if (!env) return fail(422, 'unknown_environment', `no environment ${JSON.stringify(ref)}`);
    return { envId: env.id, envName: env.label };
  }

  private environmentRequired(o: Resolved): never {
    return fail(422, 'environment_required', `pack ${o.pack.id} has environments, and its allow rule and whitelist entries are per environment: give environment, one of ${o.envNeeded.join(', ')}`);
  }

  private need(o: Resolved, choice: number | undefined): CredNeed {
    const b = o.block;
    const sets = b.credential.one_of?.length ?? 0;
    const n: CredNeed = { none: false, required: [], optional: [], patterns: [], sets, choice: -1 };
    if (choice !== undefined && (sets === 0 || choice < 0 || choice >= sets || !Number.isInteger(choice))) {
      fail(422, 'invalid_choice', sets === 0 ? `pack ${o.pack.id} takes one login, so it takes no choice` : `choice is the index of one of pack ${o.pack.id}'s ${sets} credential sets, from 0`);
    }
    if (hasCredentialVariables(b)) {
      n.required.push(...(b.credential.variables ?? []));
      n.optional.push(...(b.credential.optional ?? []));
      n.choice = choice ?? (sets === 1 ? 0 : -1);
      if (n.choice >= 0) {
        const set = b.credential.one_of![n.choice]!;
        n.required.push(...(set.variables ?? []));
        n.patterns = set.patterns ?? [];
      }
    } else if (this.h.mode === 'local') {
      n.none = true;
    } else if (b.credential.isolated) {
      n.required = [b.credential.isolated.secret];
      if (!b.credential.isolated.imported) n.optional = b.credential.isolated.optional ?? [];
    }
    return n;
  }

  private offeredProviders(): ('os_store' | 'env_file' | 'volume_store')[] {
    // The mock's docker core has a volume store and no env_file_dirs (its folders are
    // Windows paths); its local core is a Windows machine with both.
    return this.h.mode === 'docker' ? ['volume_store'] : ['os_store', 'env_file'];
  }

  private situation(tenantId: string, packId: string, envId: string): Situation {
    const conn = this.db.connections.find((c) => c.tenant_id === tenantId && c.pack_id === packId && c.status === 'active' && (c.environment_id ?? '') === envId) ?? null;
    const cred = conn ? (this.db.credentialRefs.find((r) => r.id === conn.credential_ref_id && r.tenant_id === tenantId) ?? null) : null;
    const versionId = this.db.policies.find((p) => p.tenant_id === tenantId)?.current_version_id ?? null;
    const cmds = new Map(this.db.commands.filter((c) => c.pack_id === packId).map((c) => [c.path, c]));
    const settings = new Map(this.db.settings.filter((s) => s.tenant_id === tenantId && s.pack_id === packId).map((s) => [s.command_path, s.enabled]));
    return {
      conn,
      cred,
      versionId,
      rules: this.db.rules.filter((r) => r.policy_version_id === versionId),
      entries: this.db.whitelist.filter((w) => w.policy_version_id === versionId),
      cmds,
      settings,
    };
  }

  /** The one tenant allow rule (D72): the pack, every command, the environment, nothing else. */
  private ruleDraft(tenantId: string, packId: string, envId: string): RuleDraft {
    return {
      effect: 'allow',
      subject_kind: 'tenant',
      subject_id: tenantId,
      pack_id: packId,
      command_pattern: '*',
      version_range: null,
      environment_id: envId || null,
      argument_constraints: {},
      limits: {},
    };
  }

  private hasRule(s: Situation, nr: RuleDraft): boolean {
    const empty = (o: object) => Object.values(o).every((v) => v === undefined || (typeof v === 'object' && v !== null && Object.keys(v).length === 0));
    return s.rules.some(
      (r) =>
        r.effect === nr.effect &&
        r.subject_kind === 'tenant' &&
        r.subject_id === nr.subject_id &&
        r.pack_id === nr.pack_id &&
        r.command_pattern === nr.command_pattern &&
        (r.version_range ?? null) === null &&
        (r.environment_id ?? null) === nr.environment_id &&
        empty(r.argument_constraints) &&
        empty(r.limits),
    );
  }

  private pickDraft(tenantId: string, packId: string, envId: string, t: TargetPick): EntryDraft {
    return {
      subject_kind: 'tenant',
      subject_id: tenantId,
      pack_id: packId,
      target_kind: t.kind,
      pattern: t.pattern,
      environment_id: envId || null,
      parent_target: t.parent_target || null,
      level: t.parent_target ? 'secondary' : 'primary',
      access: 'read', // onboarding writes read entries (D146)
    };
  }

  private hasEntry(s: Situation, d: EntryDraft): boolean {
    return s.entries.some(
      (e) =>
        e.subject_kind === 'tenant' &&
        e.subject_id === d.subject_id &&
        e.pack_id === d.pack_id &&
        e.target_kind === d.target_kind &&
        e.pattern === d.pattern &&
        (e.environment_id ?? null) === d.environment_id &&
        (e.parent_target ?? null) === d.parent_target,
    );
  }

  /** The tenant's entries for a pack and kind that hold in an environment. */
  private entries(s: Situation, tenantId: string, packId: string, envId: string, kind: string): WhitelistEntry[] {
    return s.entries.filter(
      (e) => e.pack_id === packId && e.target_kind === kind && e.subject_kind === 'tenant' && e.subject_id === tenantId && (e.environment_id === null || e.environment_id === (envId || null)),
    );
  }

  private firstExact(s: Situation, tenantId: string, packId: string, envId: string, kind: string, picks: TargetPick[]): string {
    const e = this.entries(s, tenantId, packId, envId, kind).find((x) => !x.parent_target && isValidTarget(x.pattern));
    if (e) return e.pattern;
    return picks.find((t) => t.kind === kind && !t.parent_target && isValidTarget(t.pattern))?.pattern ?? '';
  }

  /** As the core's situation.suffixes (D150): whether the kind's entries hold a suffix pattern `*@<domain>`. */
  private hasSuffix(s: Situation, tenantId: string, packId: string, envId: string, kind: string): boolean {
    return this.entries(s, tenantId, packId, envId, kind).some((x) => !x.parent_target && isSuffixPattern(x.pattern, kind));
  }

  private requiredKind(cmd: CatalogCommand): string {
    return cmd.target_args.required && cmd.target_args.kind ? cmd.target_args.kind : '';
  }

  private verifyKind(o: Resolved, s: Situation): string {
    const cmd = s.cmds.get(o.block.verify.command);
    return cmd ? this.requiredKind(cmd) : '';
  }

  private targetNeed(o: Resolved, s: Situation, cmd: CatalogCommand, tenantId: string, envId: string, explicit: string): { kind: string; value: string } {
    const kind = this.requiredKind(cmd);
    if (!kind) return { kind: '', value: '' };
    if (explicit) return { kind, value: explicit };
    if (kind === o.block.hostTarget && s.conn) return { kind, value: s.conn.upstream_url };
    if (kind === o.block.hostTarget && o.host) return { kind, value: o.host };
    return { kind, value: this.firstExact(s, tenantId, o.pack.id, envId, kind, o.picks) };
  }

  private readStates(o: Resolved, s: Situation, admin: boolean): OnboardingPlan['reads'] {
    return o.reads.map((path) => {
      const cmd = s.cmds.get(path);
      let state: OnboardingPlan['reads'][number]['state'];
      if (!cmd || cmd.review_state === 'removed' || cmd.operation !== 'read' || cmd.exposes_credentials) state = 'unavailable';
      else if (cmd.review_state === 'new' || cmd.review_state === 'changed') state = admin ? 'will_review' : 'needs_review';
      else if (s.settings.get(path)) state = 'enabled';
      else state = 'will_enable';
      return { path, state, free_form: cmd?.free_form ?? false };
    });
  }

  private helpFor(o: Resolved, host: string): OnboardingPlan['help'] {
    const h = this.h.mode === 'docker' ? o.block.help.docker : o.block.help.local;
    if (!h) return null;
    if (!h.link) return { text: h.text, link: null, link_needs_host: false };
    if (h.link.includes('<host>') && !host) return { text: h.text, link: null, link_needs_host: true };
    return { text: h.text, link: h.link.split('<host>').join(host), link_needs_host: false };
  }

  private suggestedExpiry(o: Resolved): number | null {
    const h = this.h.mode === 'docker' ? o.block.help.docker : o.block.help.local;
    const m = h?.link ? /[?&]expiryDays=(\d+)/.exec(h.link) : null;
    const n = m ? Number(m[1]) : NaN;
    return n >= 1 && n <= 3660 ? n : null;
  }

  private variablesFor(o: Resolved): OnboardingVariable[] {
    const prompt = (name: string | null, pattern: string | null) => o.block.prompts.find((p) => (name && p.name === name) || (pattern && p.pattern === pattern))?.prompt ?? '';
    const out: OnboardingVariable[] = [];
    const add = (name: string | null, pattern: string | null, required: boolean, choice: number | null) => out.push({ name, pattern, prompt: prompt(name, pattern), required, choice });
    const c = o.block.credential;
    if (this.h.mode === 'docker' && o.block.containerRefused) return out;
    if (hasCredentialVariables(o.block)) {
      for (const n of c.variables ?? []) add(n, null, true, null);
      for (const n of c.optional ?? []) add(n, null, false, null);
      (c.one_of ?? []).forEach((set, i) => {
        for (const n of set.variables ?? []) add(n, null, true, i);
        for (const p of set.patterns ?? []) add(null, p, true, i);
      });
    } else if (this.h.mode === 'docker' && c.isolated) {
      add(c.isolated.secret, null, true, null);
      if (!c.isolated.imported) for (const n of c.isolated.optional ?? []) add(n, null, false, null);
    }
    return out;
  }

  private hostImportFor(o: Resolved, vars: OnboardingVariable[]): OnboardingHostImport | null {
    const hi = o.block.hostImport;
    if (!hi || !vars.some((v) => v.name === hi.variable)) return null;
    // The executable data is the mock's own invention; the browser never runs it.
    return {
      ...hi,
      args: [...hi.args],
      answers: { ...hi.answers },
      executable: { windows: `${o.pack.id}.cmd`, linux: o.pack.id, script: { windows: { interpreter: 'node', path: 'bin/run.js' }, linux: null }, java: null },
      client_only: true,
    };
  }

  private setOf(o: Resolved, vars: string[]): number {
    const c = o.block.credential;
    return (c.one_of ?? []).findIndex(
      (set) => vars.length > 0 && vars.every((v) => (c.variables ?? []).includes(v) || (set.variables ?? []).includes(v) || (set.patterns ?? []).some((p) => patternHas(p, v))),
    );
  }

  private referenceVariables(o: Resolved, n: CredNeed, extra: string[]): string[] {
    const out = [...n.required];
    for (const v of extra) {
      if (!/^[A-Z_][A-Z0-9_]*$/.test(v) || v.length > 128) fail(422, 'invalid_variables', `${JSON.stringify(v.slice(0, 80))} is not a variable name (capitals, digits and _, not starting with a digit)`);
      const ok = n.optional.includes(v) || n.patterns.some((p) => patternHas(p, v));
      if (!ok) fail(422, 'invalid_variables', `pack ${o.pack.id} does not take ${v} here (in ${this.h.mode} mode, with the credential set chosen)`);
      if (!out.includes(v)) out.push(v);
    }
    if (n.patterns.length > 0) {
      const missing = n.patterns.filter((p) => !extra.some((v) => patternHas(p, v)));
      if (missing.length === n.patterns.length) {
        fail(422, 'variables_required', `the chosen credential set is named per instance: give variables, one name per pattern ${n.patterns.join(' and ')} for each (the same <NAME> in each)`);
      }
      if (missing.length > 0) fail(422, 'credential_not_applicable', `the reference would not serve a ${o.pack.id} connection: it supplies no ${missing.join(', ')}`);
    }
    return out.sort();
  }

  /** What the credential step would do: its step, and the new reference's variables and provider. */
  private credentialPlan(o: Resolved, input: OnboardingInput, s: Situation): { st: OnboardingStep; vars: string[]; provider: string } {
    const n = this.need(o, input.choice);
    if (s.conn) return this.existingCredential(o, input, n, s.cred);
    if (n.none) {
      if (input.provider || input.file !== undefined || (input.variables?.length ?? 0) > 0 || input.choice !== undefined) {
        fail(422, 'invalid_field', `pack ${o.pack.id} runs with the developer's own login in local mode; it takes no provider, file, variables or choice`);
      }
      return { st: step('credential', 'not_needed', 'the host provider: the backend uses your own login on this machine'), vars: [], provider: 'host' };
    }
    // Every credential variable optional (D126) and none named: no reference, no secret.
    const opt = o.block.credential.optional ?? [];
    if (requiresNoCredential(o.block) && (input.variables?.length ?? 0) === 0) {
      if (input.provider || input.file !== undefined) {
        fail(422, 'invalid_variables', `pack ${o.pack.id}'s ${optionalWord(opt)} optional; name in variables the ones you give, or leave the provider out to go without`);
      }
      return { st: step('credential', 'not_needed', `no credential: ${optionalWord(opt)} optional and not given`), vars: [], provider: 'host' };
    }
    const offered = this.offeredProviders();
    const provider = input.provider || offered[0]!;
    if (!offered.includes(provider as never)) fail(422, 'provider_not_offered', `provider must be one of ${offered.join(', ')} here`);
    if (provider !== 'env_file' && input.file !== undefined) fail(422, 'invalid_field', 'file is for provider env_file only');
    if (n.sets > 1 && n.choice < 0) return { st: step('credential', 'needs_input', `choose a credential set: ${(o.block.choices ?? []).join('; or ')}`), vars: [], provider };
    if (provider === 'env_file' && input.file === undefined) {
      return { st: step('credential', 'needs_input', "give file: the env file's absolute path, inside a folder credentials.env_file_dirs lists"), vars: [], provider };
    }
    if (n.patterns.length > 0 && (input.variables?.length ?? 0) === 0) {
      return { st: step('credential', 'needs_input', 'give variables: the names for each instance of the chosen set'), vars: [], provider };
    }
    const vars = this.referenceVariables(o, n, input.variables ?? []);
    return { st: step('credential', 'create', `a new ${provider} reference supplying ${vars.join(', ')}`), vars, provider };
  }

  private existingCredential(o: Resolved, input: OnboardingInput, n: CredNeed, cred: CredentialRef | null): { st: OnboardingStep; vars: string[]; provider: string } {
    if (!cred) return fail(409, 'credential_not_found', "the connection's credential reference is missing");
    const differs = (what: string) =>
      fail(
        409,
        'choice_differs',
        `the ${o.pack.id} connection already has credential reference ${cred.id} (${cred.provider}, ${cred.variables.join(', ')}); ${what}, which onboarding does not change: set it up by hand, or disable the connection and onboard again`,
      );
    if (input.provider && input.provider !== cred.provider) differs(`provider ${input.provider} was asked`);
    if (n.choice >= 0 && n.sets > 0) {
      const have = this.setOf(o, cred.variables);
      if (have >= 0 && have !== n.choice) differs(`it supplies set ${have}, and set ${n.choice} was asked`);
    }
    for (const v of input.variables ?? []) if (!cred.variables.includes(v)) differs(`variable ${v} was asked`);
    if (cred.provider === 'host') {
      if (requiresNoCredential(o.block) && cred.variables.length === 0) {
        return { st: step('credential', 'not_needed', `no credential: ${optionalWord(o.block.credential.optional ?? [])} optional and was not given`), vars: [], provider: 'host' };
      }
      if (!n.none) {
        fail(409, 'credential_not_applicable', `the ${o.pack.id} connection runs on the host provider, and in ${this.h.mode} mode it needs a reference that supplies ${n.required.join(', ')}`);
      }
      return { st: step('credential', 'not_needed', 'the host provider: the backend uses your own login on this machine'), vars: [], provider: 'host' };
    }
    return { st: step('credential', 'exists', `reference ${cred.id} (${cred.provider}) supplies ${cred.variables.join(', ')}`), vars: cred.variables, provider: cred.provider };
  }

  private hostDiffers(o: Resolved, conn: Connection): string | null {
    if (!o.host || o.host.toLowerCase() === conn.upstream_url.toLowerCase()) return null;
    return `the ${o.pack.id} connection ${conn.name} is on host ${conn.upstream_url}, not ${o.host}; onboarding never moves a connection (its secret and whitelist would go with it): move it deliberately with tg admin connection update ${conn.name} --host ${o.host} --reason "<why>", or leave host out`;
  }

  private connectionName(o: Resolved, input: OnboardingInput): string {
    if (input.name) return input.name;
    return o.envName ? `${o.pack.id}-${o.envName}` : o.pack.id;
  }

  private whitelistStep(o: Resolved, s: Situation, tenantId: string, envId: string, done: boolean): OnboardingStep {
    let added = 0;
    let had = 0;
    for (const t of o.picks) {
      if (this.hasEntry(s, this.pickDraft(tenantId, o.pack.id, envId, t))) had++;
      else added++;
    }
    if (added > 0) return step('whitelist', done ? 'created' : 'create', `${added} whitelist entries added, ${had} already there`);
    if (had > 0) return step('whitelist', 'exists', `all ${had} picks are already in the whitelist`);
    if (o.pack.target_kinds.some((k) => this.entries(s, tenantId, o.pack.id, envId, k).length > 0)) {
      return step('whitelist', 'exists', `no picks given; the whitelist already has entries for ${o.pack.id}`);
    }
    const kind = this.verifyKind(o, s);
    if (kind && kind !== o.block.hostTarget) {
      return step('whitelist', 'needs_input', `pick at least one ${kind}: list them with onboarding targets, or type a pattern (none is preselected)`);
    }
    return step('whitelist', 'not_needed', 'no picks given');
  }

  private verifyPlanStep(o: Resolved, s: Situation, tenantId: string, envId: string): OnboardingStep {
    const cmd = s.cmds.get(o.block.verify.command);
    if (!cmd) return step('verify', 'blocked', "the verify read is not in the connection's grammar");
    const { kind, value } = this.targetNeed(o, s, cmd, tenantId, envId, '');
    if (kind && !value) return step('verify', 'needs_input', `verify runs ${o.block.verify.command} on one ${kind}: pick one exact ${kind}`);
    return step('verify', 'create', `after apply and the secrets: run ${o.block.verify.command}${value ? ` on ${kind} ${value}` : ''}`);
  }

  private availability(o: Resolved): { ok: boolean; why: string | null } {
    if (this.h.mode === 'docker' && o.block.containerRefused) return { ok: false, why: o.block.containerRefused };
    return { ok: true, why: null };
  }

  // ---- plan ----------------------------------------------------------------------------------

  plan(tenantId: string, input: OnboardingInput): OnboardingPlan {
    const o = this.resolve(input);
    const s = this.situation(tenantId, o.pack.id, o.envId);
    const n = this.need(o, input.choice);
    const host = o.host || s.conn?.upstream_url || '';
    const variables = this.variablesFor(o);
    const avail = this.availability(o);
    const plan: OnboardingPlan = {
      pack_id: o.pack.id,
      mode: this.h.mode,
      environment_id: o.envId || null,
      environment: o.envName || null,
      available: avail.ok,
      unavailable_reason: avail.why,
      setup: null,
      host_example: o.block.hostExample ?? null,
      help: this.helpFor(o, host),
      providers: [],
      variables,
      choices: (o.block.credential.one_of ?? []).map((set, index) => ({ index, label: o.block.choices?.[index] ?? '', variables: [...(set.variables ?? []), ...(set.patterns ?? [])] })),
      choice: n.choice >= 0 ? n.choice : null,
      suggested_expiry_days: this.suggestedExpiry(o),
      host_import: this.hostImportFor(o, variables),
      connection_id: s.conn?.id ?? null,
      steps: [],
      reads: [],
      target_kinds: [],
    };
    if (s.conn && s.cred && n.sets > 0 && plan.choice === null) {
      const have = this.setOf(o, s.cred.variables);
      if (have >= 0) plan.choice = have;
    }
    if (!avail.ok) return plan;
    if (!n.none && !s.conn) plan.providers = this.offeredProviders().map((provider, i) => ({ provider, default: i === 0 }));
    const admin = this.h.isPlatformAdmin();

    let cs: OnboardingStep;
    try {
      cs = this.credentialPlan(o, input, s).st;
    } catch (e) {
      if (!(e instanceof ApiError)) throw e;
      cs = step('credential', 'blocked', e.message, e.code);
    }
    plan.steps.push(cs);

    const hd = s.conn ? this.hostDiffers(o, s.conn) : null;
    if (s.conn && hd) plan.steps.push(step('connection', 'blocked', hd, 'host_differs'));
    else if (s.conn) plan.steps.push(step('connection', 'exists', `connection ${s.conn.name} on ${s.conn.upstream_url}`));
    else if (!o.host) plan.steps.push(step('connection', 'needs_input', "give host: the connection's upstream host"));
    else plan.steps.push(step('connection', 'create', `connection ${this.connectionName(o, input)} on ${o.host}`));

    plan.reads = this.readStates(o, s, admin);
    const toReview = plan.reads.filter((r) => r.state === 'will_review').map((r) => r.path);
    const waiting = plan.reads.filter((r) => r.state === 'needs_review').map((r) => r.path);
    const toEnable = plan.reads.filter((r) => r.state === 'will_review' || r.state === 'will_enable').map((r) => r.path);
    if (waiting.length) plan.steps.push(step('review', 'blocked', `a platform administrator must review: ${waiting.join(', ')}`, 'needs_platform_admin'));
    else if (toReview.length) plan.steps.push(step('review', 'create', `review: ${toReview.join(', ')}`));
    else plan.steps.push(step('review', 'exists', 'every read is reviewed'));
    if (toEnable.length) plan.steps.push(step('enable', 'create', `enable: ${toEnable.join(', ')}`));
    else if (waiting.length) plan.steps.push(step('enable', 'blocked', `waiting for review: ${waiting.join(', ')}`, 'needs_platform_admin'));
    else plan.steps.push(step('enable', 'exists', 'every read is enabled'));

    const envId = s.conn ? (s.conn.environment_id ?? '') : o.envId;
    const nr = this.ruleDraft(tenantId, o.pack.id, envId);
    plan.steps.push(this.hasRule(s, nr) ? step('rule', 'exists', `the tenant allows ${o.pack.id} in the environment`) : step('rule', 'create', `allow ${o.pack.id} "*" for the tenant in the environment`));
    plan.steps.push(this.whitelistStep(o, s, tenantId, envId, false));
    plan.steps.push(this.verifyPlanStep(o, s, tenantId, envId));

    if (o.envNeeded.length) {
      const msg = `pack ${o.pack.id} has environments, and its allow rule and whitelist entries are per environment: give environment, one of ${o.envNeeded.join(', ')}`;
      plan.steps = plan.steps.map((st) => (st.id === 'connection' || st.id === 'rule' || st.id === 'whitelist' ? step(st.id, 'needs_input', msg) : st));
    }

    const secondary = secondaryKinds(this.db.commands).get(o.pack.id);
    for (const kind of o.pack.target_kinds) {
      const parent = secondary?.get(kind) ?? null;
      plan.target_kinds.push({
        kind,
        level: parent ? 'secondary' : 'primary',
        parent_kind: (parent as TargetKind | null) ?? null,
        connection_host: kind === o.block.hostTarget,
        listable: (o.block.targetsFrom ?? []).some((t) => t.kind === kind),
        whitelist_entries: this.entries(s, tenantId, o.pack.id, envId, kind).map((e) => (e.parent_target ? `${e.pattern} in ${e.parent_target}` : e.pattern)),
      });
    }
    return plan;
  }

  // ---- apply ---------------------------------------------------------------------------------

  apply(tenantId: string, body: OnboardingApply): OnboardingResult {
    if (validateReason((body.reason ?? '').trim())) fail(422, 'reason_required', 'A reason of at least 8 characters is required.');
    if (body.via !== 'cli' && body.via !== 'ui') fail(422, 'invalid_via', 'via names the client: cli or ui');
    const o = this.resolve(body);
    if (body.host_import_used && !o.block.hostImport) fail(422, 'invalid_field', `pack ${o.pack.id} has no host import`);
    this.need(o, body.choice);
    const avail = this.availability(o);
    if (!avail.ok) fail(422, 'onboarding_unavailable', avail.why ?? 'not available here');
    if (o.envNeeded.length) this.environmentRequired(o);
    const pre = this.situation(tenantId, o.pack.id, o.envId);
    const cp = this.credentialPlan(o, body, pre);
    if (cp.st.state === 'needs_input') fail(422, 'missing_field', cp.st.detail);
    if (pre.conn) {
      const hd = this.hostDiffers(o, pre.conn);
      if (hd) fail(422, 'host_differs', hd);
    }
    if (!pre.conn && !o.host) fail(422, 'missing_field', "host is required: the connection's upstream host");

    const runId = nextId(this.db, 'run');
    const reason = `${body.reason.trim()} (onboarding run ${runId})`;
    const res: OnboardingResult = {
      run_id: runId,
      pack_id: o.pack.id,
      environment_id: o.envId || null,
      outcome: 'complete',
      steps: [],
      credential_ref_id: null,
      connection_id: null,
      policy_version_number: null,
      secrets_needed: [],
      next: '',
    };
    const skip = (...ids: StepId[]) => ids.forEach((id) => res.steps.push(step(id, 'skipped', 'an earlier step failed')));
    let failed = false;

    // 1. The reference and the connection: checked first, then written together.
    let conn: Connection | null = pre.conn;
    let cred: CredentialRef | null = pre.cred;
    if (pre.conn) {
      res.steps.push(cp.st, step('connection', 'exists', `connection ${pre.conn.name} on ${pre.conn.upstream_url}`));
    } else {
      const name = this.connectionName(o, body);
      let credFailure: ApiError | null = null;
      let locator = '';
      if (cp.st.state === 'create') {
        if (cp.provider === 'env_file') {
          const checked = this.h.envFileCheck(body.file ?? '');
          if ('problem' in checked) credFailure = new ApiError(422, 'invalid_file', checked.problem);
          else locator = checked.path;
        }
      }
      const connFailure = credFailure
        ? null
        : !/^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/.test(name)
          ? new ApiError(422, 'invalid_name', 'Invalid name.')
          : this.db.connections.some((c) => c.tenant_id === tenantId && c.name === name)
            ? new ApiError(409, 'name_taken', 'the tenant already has a connection with that name; give another name')
            : !this.defaultVersion(o.pack.id)
              ? new ApiError(422, 'backend_version_required', 'No installed version of the backend.')
              : null;
      if (credFailure) {
        failed = true;
        res.steps.push(step('credential', 'failed', credFailure.message, credFailure.code));
        skip('connection');
      } else if (connFailure) {
        failed = true;
        res.steps.push(
          cp.st.state === 'create' ? step('credential', 'skipped', 'not written: the connection step failed in the same transaction') : cp.st,
          step('connection', 'failed', connFailure.message, connFailure.code),
        );
      } else {
        const credId = nextId(this.db, 'cred');
        const provider = cp.st.state === 'create' ? cp.provider : 'host';
        cred = {
          id: credId,
          tenant_id: tenantId,
          provider: provider as CredentialRef['provider'],
          locator: provider === 'host' ? 'host' : provider === 'env_file' ? locator : provider === 'volume_store' ? `secrets/${credId}/` : `tg/${credId}/`,
          expires_at: null,
          rotated_at: null,
          last_check_at: null,
          last_check_status: null,
          variables: cp.vars,
          removed_at: null,
        };
        this.db.credentialRefs.push(cred);
        this.h.audit({ tenant_id: tenantId, action: 'credential_ref.create', object_kind: 'credential_ref', object_id: credId, before: null, after: { provider, locator: cred.locator, variables: cred.variables }, reason });
        conn = {
          id: nextId(this.db, 'c'),
          tenant_id: tenantId,
          pack_id: o.pack.id,
          environment_id: o.envId || null,
          name,
          upstream_url: o.host,
          credential_ref_id: credId,
          backend_version_id: this.defaultVersion(o.pack.id)!,
          require_exact_grammar: false,
          settings: {},
          status: 'active',
          last_health_at: null,
          last_health_status: 'not_checked',
          created_at: this.h.iso(),
        };
        this.db.connections.push(conn);
        this.h.audit({ tenant_id: tenantId, action: 'connection.create', object_kind: 'connection', object_id: conn.id, before: null, after: { name, pack_id: o.pack.id, upstream_url: o.host }, reason });
        res.steps.push(
          cp.st.state === 'create' ? step('credential', 'created', `reference ${credId} (${provider}) supplying ${cred.variables.join(', ')}`) : cp.st,
          step('connection', 'created', `connection ${name} on ${o.host}`),
        );
      }
      if (failed) {
        conn = null;
        cred = null;
        skip('review', 'enable', 'rule', 'whitelist');
      }
    }
    if (conn && cred) {
      res.connection_id = conn.id;
      res.credential_ref_id = cred.id;
    }

    // 2. Review: a platform administrator only (D72: no queue).
    const blocked: string[] = [];
    if (!failed) {
      const reviewed: string[] = [];
      let err: ApiError | null = null;
      for (const path of o.reads) {
        const cmd = this.db.commands.find((c) => c.pack_id === o.pack.id && c.path === path);
        if (!cmd) continue; // not in the mock's catalog: unavailable, skipped (see the top)
        if (cmd.review_state === 'reviewed') continue;
        if (cmd.review_state === 'removed') {
          err = new ApiError(409, 'command_removed', `${o.pack.id} ${path} is no longer in any grammar`);
          break;
        }
        if (!this.h.isPlatformAdmin()) {
          blocked.push(path);
          continue;
        }
        const before = cmd.review_state;
        cmd.review_state = 'reviewed';
        this.h.audit({ tenant_id: null, action: 'command.review', object_kind: 'command', object_id: cmd.id, before: { review_state: before }, after: { review_state: 'reviewed' }, reason });
        reviewed.push(path);
      }
      if (err) {
        failed = true;
        res.steps.push(step('review', 'failed', err.message, err.code));
        skip('enable', 'rule', 'whitelist');
      } else if (blocked.length) {
        const d = `a platform administrator must review: ${blocked.join(', ')}`;
        res.steps.push(step('review', 'blocked', reviewed.length ? `reviewed: ${reviewed.join(', ')}; ${d}` : d, 'needs_platform_admin'));
      } else if (reviewed.length) res.steps.push(step('review', 'created', `reviewed: ${reviewed.join(', ')}`));
      else res.steps.push(step('review', 'exists', 'every read is reviewed'));
    }

    // 3. Enable the reviewed reads (D73: free-form reads included).
    if (!failed) {
      const enabled: string[] = [];
      let err: ApiError | null = null;
      for (const path of o.reads) {
        if (blocked.includes(path)) continue;
        const cmd = this.db.commands.find((c) => c.pack_id === o.pack.id && c.path === path);
        if (!cmd) continue;
        const check = canEnable(cmd);
        if (!check.ok) {
          err = new ApiError(409, check.code, check.reason);
          break;
        }
        let setting = this.db.settings.find((x) => x.tenant_id === tenantId && x.pack_id === o.pack.id && x.command_path === path);
        if (setting?.enabled) continue;
        if (!setting) {
          setting = { tenant_id: tenantId, pack_id: o.pack.id, command_path: path, enabled: false, changed_by: null, changed_at: null };
          this.db.settings.push(setting);
        }
        setting.enabled = true;
        setting.changed_by = this.h.actorId;
        setting.changed_at = this.h.iso();
        this.h.audit({ tenant_id: tenantId, action: 'command.enable', object_kind: 'command_setting', object_id: `${o.pack.id} ${path}`, before: { enabled: false }, after: { enabled: true }, reason });
        enabled.push(path);
      }
      if (err) {
        failed = true;
        res.steps.push(step('enable', 'failed', err.message, err.code));
        skip('rule', 'whitelist');
      } else if (blocked.length) {
        const d = `waiting for review: ${blocked.join(', ')}`;
        res.steps.push(step('enable', 'blocked', enabled.length ? `enabled: ${enabled.join(', ')}; ${d}` : d, 'needs_platform_admin'));
      } else if (enabled.length) res.steps.push(step('enable', 'created', `enabled: ${enabled.join(', ')}`));
      else res.steps.push(step('enable', 'exists', 'every read is enabled'));
    }

    // 4. The allow rule and the picks: one policy version, none when nothing is new.
    if (!failed && conn) {
      const envId = conn.environment_id ?? '';
      const s = this.situation(tenantId, o.pack.id, o.envId);
      const nr = this.ruleDraft(tenantId, o.pack.id, envId);
      const ruleNew = !this.hasRule(s, nr);
      const wl = this.whitelistStep(o, s, tenantId, envId, true);
      const newPicks = o.picks.map((t) => this.pickDraft(tenantId, o.pack.id, envId, t)).filter((d) => !this.hasEntry(s, d));
      if (ruleNew || newPicks.length) {
        const { rules, entries } = draftsOf(this.db, s.versionId);
        const v = writeVersion(this.db, tenantId, ruleNew ? [...rules, nr] : rules, [...entries, ...newPicks], { author: this.h.actorId, reason, at: this.h.iso() });
        res.policy_version_number = v.number;
      }
      res.steps.push(ruleNew ? step('rule', 'created', `allow ${o.pack.id} "*" for the tenant in the environment`) : step('rule', 'exists', `the tenant allows ${o.pack.id} in the environment`), wl);
    }

    for (const st of res.steps) {
      if (st.state === 'failed') res.outcome = 'failed';
      else if ((st.state === 'blocked' || st.state === 'needs_input') && res.outcome !== 'failed') res.outcome = 'incomplete';
    }
    const next: string[] = [];
    if (cred && (cred.provider === 'os_store' || cred.provider === 'volume_store') && !cred.rotated_at) {
      res.secrets_needed = [...cred.variables];
      next.push(`set the ${secretsWord(cred.variables)}`);
    }
    for (const st of res.steps) {
      let say = '';
      if (st.state === 'blocked') say = 'ask a platform administrator to approve the new reads, then set it up again';
      else if (st.id === 'whitelist' && st.state === 'needs_input') say = 'pick the targets the tenant may use, then set it up again';
      if (say && !next.includes(say)) next.push(say);
    }
    next.push(failed ? 'fix what the failed step says and set it up again: what is done is kept' : 'check that the connection works');
    res.next = sentence(next.join('; then '));

    this.h.audit({
      tenant_id: tenantId,
      action: 'onboarding.apply',
      object_kind: 'onboarding_run',
      object_id: runId,
      before: null,
      after: {
        run_id: runId,
        pack_id: o.pack.id,
        environment_id: o.envId || null,
        via: body.via,
        host_import_used: { value: !!body.host_import_used, client_asserted: true },
        picks: o.picks,
        reads: o.reads,
        steps: res.steps.map((st) => ({ id: st.id, state: st.state, ...(st.error_code ? { error_code: st.error_code } : {}) })),
        outcome: res.outcome,
        connection_id: res.connection_id,
        credential_ref_id: res.credential_ref_id,
      },
      reason: body.reason.trim(),
    });
    return res;
  }

  /** The version a new connection pins: the installed host one, else an installed tool store one. */
  private defaultVersion(packId: string): string | null {
    const rows = this.db.backendVersions.filter((b) => b.pack_id === packId && b.status === 'installed');
    return (rows.find((b) => b.origin === 'host') ?? rows[0])?.id ?? null;
  }

  // ---- rotate --------------------------------------------------------------------------------

  rotate(tenantId: string, body: OnboardingRotate): OnboardingRotation {
    if (validateReason((body.reason ?? '').trim())) fail(422, 'reason_required', 'A reason of at least 8 characters is required.');
    const o = this.resolve({ pack_id: body.pack_id, environment: body.environment });
    const s = this.situation(tenantId, o.pack.id, o.envId);
    if (!s.conn) return fail(404, 'connection_not_found', `the tenant has no active ${o.pack.id} connection in that environment; onboard it first`);
    const c = s.cred;
    if (!c) return fail(409, 'credential_not_found', "the connection's credential reference is missing");
    if (c.removed_at) return fail(409, 'credential_removed', "the connection's credential reference was removed");
    if (c.provider === 'host' && requiresNoCredential(o.block)) {
      return fail(
        409,
        'nothing_to_rotate',
        `the ${o.pack.id} connection was set up without a secret (${optionalWord(o.block.credential.optional ?? [])} optional); to give one, add a reference with tg admin credential add and name it with tg admin connection update ${s.conn.name} --credential <id>`,
      );
    }
    if (c.provider === 'host') {
      return fail(409, 'nothing_to_rotate', `the ${o.pack.id} connection runs on your own login on this machine (the host provider); sign in again with the backend's own CLI`);
    }
    if (c.provider === 'env_file') return fail(409, 'env_file_reference', `the ${o.pack.id} connection reads its secrets from the env file ${c.locator}; replace them in that file`);
    if (c.provider !== 'os_store' && c.provider !== 'volume_store') return fail(409, 'provider_has_no_store', `a ${c.provider} reference keeps no secrets in the gateway's store`);
    if ((c.provider === 'os_store') !== (this.h.mode === 'local')) {
      return fail(409, 'provider_not_available', `a ${c.provider} reference cannot be written by a core in ${this.h.mode} mode`);
    }
    if (this.h.store === 'unavailable') return fail(503, 'store_unavailable', 'this core has no credential store');
    this.h.audit({ tenant_id: tenantId, action: 'onboarding.rotate', object_kind: 'credential_ref', object_id: c.id, before: null, after: { pack_id: o.pack.id, environment_id: s.conn.environment_id, connection_id: s.conn.id, variables: c.variables }, reason: body.reason.trim() });
    return {
      pack_id: o.pack.id,
      environment_id: s.conn.environment_id,
      connection_id: s.conn.id,
      credential_ref_id: c.id,
      provider: c.provider,
      variables: [...c.variables],
      rotated_at: c.rotated_at,
      expires_at: c.expires_at,
      suggested_expiry_days: this.suggestedExpiry(o),
      next: sentence(`set the new ${secretsWord(c.variables)}, with its expiry date if it has one; then check that the connection works`),
    };
  }

  // ---- verify and targets --------------------------------------------------------------------

  private readSetup(tenantId: string, packId: string, env: string | undefined, target: string | undefined) {
    if (target && !isValidTarget(target)) fail(422, 'invalid_target', `target ${JSON.stringify(target.slice(0, 80))} is not a valid target value`);
    const o = this.resolve({ pack_id: packId, environment: env });
    const s = this.situation(tenantId, o.pack.id, o.envId);
    if (!s.conn) return fail(404, 'connection_not_found', `the tenant has no active ${o.pack.id} connection in that environment; apply first`);
    return { o, s, conn: s.conn };
  }

  private command(o: Resolved, s: Situation, path: string): CatalogCommand {
    const cmd = s.cmds.get(path);
    if (!cmd) return fail(409, 'command_not_found', `${o.pack.id} ${path} is not in the grammar of the connection's backend version`);
    if (cmd.operation !== 'read' || cmd.exposes_credentials || cmd.needs_local_files) return fail(409, 'operation_not_available', `${o.pack.id} ${path} is not a read onboarding may run`);
    return cmd;
  }

  /** The command line: the pack's word, the command's words, its fixed arguments, then the target. */
  private readArgs(o: Resolved, cmd: CatalogCommand, read: MockRead, target: string): string[] {
    const args = [o.pack.id, ...read.command.split(' '), ...(read.args ?? [])];
    if (!target) return args;
    for (const src of cmd.target_args.from) {
      const [kind, name] = src.split(':');
      if (kind === 'flag') {
        const f = cmd.schema.flags.find((x) => x.name === name || x.long === `--${name}`);
        if (f) return [...args, f.long, target];
      } else if (kind === 'argument' && cmd.schema.arguments.some((a) => a.name === name)) {
        return [...args, target];
      }
    }
    return args;
  }

  /** decide, then the canned run; the execution row is written as exec writes it. */
  private run(tenantId: string, conn: Connection, args: string[]) {
    const env = conn.environment_id ?? undefined;
    const d = decide(this.db, { tenantId, personId: this.h.actorId, request: { args, ...(env ? { environment: env } : {}) }, now: this.h.now() });
    const ran = d.decision === 'allow';
    const outcome = ran ? this.h.runOutcome(conn.pack_id) : null;
    const exit = ran ? (outcome === 'ok' ? 0 : 1) : d.exit_code;
    const backendMs = ran ? 840 : 0;
    const cmd = this.db.commands.find((c) => c.pack_id === d.pack_id && c.path === d.command_path);
    const row: Execution = {
      id: nextId(this.db, 'ex'),
      tenant_id: tenantId,
      person_id: this.h.actorId,
      session_id: null,
      scope_id: null,
      trace_id: `trace-onboard-${this.db.nextId}`,
      pack_id: d.pack_id,
      command_path: d.command_path,
      connection_id: d.connection_id,
      environment_id: d.environment_id,
      backend_version_id: conn.backend_version_id,
      grammar_id: cmd?.grammar_id ?? null,
      unverified_version: false,
      target_kind: (d.target_kind as TargetKind | null) ?? null,
      target: d.target,
      operation: cmd?.operation ?? null,
      risk: cmd?.risk ?? null,
      arguments: args.slice(1 + (d.command_path?.split(' ').length ?? 0)),
      request_hash: null,
      decision: d.decision,
      decision_source: d.decision_source,
      policy_version_id: d.policy_version_id,
      rule_id: d.rule_id,
      whitelist_entry_id: d.whitelist_entry_id,
      decision_reason: d.decision_reason,
      status: ran ? (outcome === 'ok' ? 'ok' : 'backend_error') : 'not_run',
      exit_code: exit,
      started_at: this.h.iso(),
      gateway_ms: 12,
      backend_ms: backendMs,
      result_bytes: ran ? 2048 : 0,
      truncated: false,
      cache_hit: false,
      error: ran && outcome !== 'ok' ? 'the backend exited 1' : null,
      effective_limits: d.effective_limits,
      secondary_target_kind: d.secondary_target_kind,
      secondary_target: d.secondary_target,
      secondary_whitelist_entry_id: d.secondary_whitelist_entry_id,
      result_ref: null,
      result_url: null,
      content: null,
      approval_id: null,
      dry_run: false,
    };
    this.db.executions.unshift(row);
    const messages = [...d.messages];
    if (!ran) messages.push(d.decision_reason);
    return {
      ran,
      ok: outcome === 'ok',
      run: {
        execution_id: row.id,
        decision: d.decision,
        decision_source: d.decision_source,
        exit_code: exit,
        gateway_ms: 12,
        backend_ms: backendMs,
        messages,
      },
    };
  }

  verify(tenantId: string, body: OnboardingVerifyRequest): OnboardingVerify {
    let reason = (body.reason ?? '').trim();
    if (validateNote(reason)) fail(422, 'invalid_reason', 'At most 500 characters, without control characters.');
    if (!reason) reason = 'verified with onboarding';
    const { o, s, conn } = this.readSetup(tenantId, body.pack_id, body.environment, body.target);
    const cmd = this.command(o, s, o.block.verify.command);
    const out: OnboardingVerify = {
      pack_id: o.pack.id,
      environment_id: conn.environment_id,
      connection_id: conn.id,
      outcome: 'needs_targets',
      needs_kind: null,
      target: null,
      health: conn.last_health_status,
      execution_id: null,
      decision: null,
      decision_source: null,
      exit_code: null,
      gateway_ms: null,
      backend_ms: null,
      messages: [],
    };
    const { kind, value } = this.targetNeed(o, s, cmd, tenantId, conn.environment_id ?? '', body.target ?? '');
    if (kind && !value) {
      out.needs_kind = kind as TargetKind;
      out.messages.push(`verify runs ${o.block.verify.command} on one ${kind}: pick an exact ${kind} for the whitelist, or give target`);
      return out;
    }
    out.target = value || null;
    const r = this.run(tenantId, conn, this.readArgs(o, cmd, o.block.verify, value));
    Object.assign(out, r.run);
    out.outcome = r.run.decision === 'limited' ? 'limited' : !r.ran ? 'configuration_gap' : r.ok ? 'healthy' : 'failing';
    if (out.outcome === 'healthy' || out.outcome === 'failing') {
      const c = this.db.connections.find((x) => x.id === conn.id)!;
      c.last_health_status = out.outcome;
      c.last_health_at = this.h.iso();
      out.health = out.outcome;
    }
    this.h.audit({
      tenant_id: tenantId,
      action: 'onboarding.verify',
      object_kind: 'connection',
      object_id: conn.id,
      before: null,
      after: { pack_id: o.pack.id, environment_id: conn.environment_id, outcome: out.outcome, decision: out.decision, decision_source: out.decision_source, exit_code: out.exit_code, health: out.health, execution_id: out.execution_id },
      reason,
    });
    return out;
  }

  targets(tenantId: string, body: OnboardingTargetsRequest): OnboardingTargets {
    const { o, s, conn } = this.readSetup(tenantId, body.pack_id, body.environment, body.target);
    const tf = (o.block.targetsFrom ?? []).find((t) => t.kind === body.kind);
    if (!tf) return fail(422, 'not_listable', `no read of pack ${o.pack.id} lists ${JSON.stringify(body.kind)}; type a pattern instead`);
    const cmd = this.command(o, s, tf.command);
    const out: OnboardingTargets = {
      pack_id: o.pack.id,
      environment_id: conn.environment_id,
      connection_id: conn.id,
      kind: body.kind,
      outcome: 'needs_targets',
      needs_kind: null,
      parent_target: null,
      choices: [],
      truncated: false,
      skipped: 0,
      execution_id: null,
      decision: null,
      decision_source: null,
      exit_code: null,
      gateway_ms: null,
      backend_ms: null,
      messages: [],
    };
    const { kind, value } = this.targetNeed(o, s, cmd, tenantId, conn.environment_id ?? '', body.target ?? '');
    if (kind && !value) {
      out.needs_kind = kind as TargetKind;
      out.messages.push(`${tf.command} lists ${body.kind} inside one ${kind}: pick an exact ${kind} first, or give target`);
      return out;
    }
    if (secondaryKinds(this.db.commands).get(o.pack.id)?.get(body.kind)) out.parent_target = value || null;
    const r = this.run(tenantId, conn, this.readArgs(o, cmd, tf, value));
    Object.assign(out, r.run);
    out.outcome = r.run.decision === 'limited' ? 'limited' : !r.ran ? 'configuration_gap' : r.ok ? 'listed' : 'failed';
    if (out.outcome === 'listed') out.choices = (MOCK_TARGET_CHOICES[o.pack.id]?.[body.kind] ?? []).map((c) => ({ ...c }));
    return out;
  }

  // ---- status --------------------------------------------------------------------------------

  status(tenantId: string, params: OnboardingStatusParams = {}): OnboardingStatusList {
    const packFilter = params.pack_id ?? '';
    const envFilter = params.environment ?? '';
    const ids = this.db.packs
      .filter((p) => MOCK_ONBOARDING[p.id] && (!packFilter || packFilter === p.id) && (!envFilter || packFilter || p.has_environments))
      .map((p) => p.id)
      .sort();
    if (packFilter && ids.length === 0) fail(422, 'no_onboarding', `no loaded pack ${JSON.stringify(packFilter)} has an onboarding block`);
    const items: OnboardingStatus[] = [];
    for (const id of ids) {
      const pack = this.db.packs.find((p) => p.id === id)!;
      const o: Resolved = { pack, block: MOCK_ONBOARDING[id]!, envId: '', envName: '', host: '', reads: [...MOCK_ONBOARDING[id]!.defaultReads], picks: [], envNeeded: [] };
      let envIds: string[];
      if (envFilter) envIds = [this.environment(pack, envFilter).envId];
      else {
        envIds = [...new Set(this.db.connections.filter((c) => c.tenant_id === tenantId && c.pack_id === id && c.status === 'active').map((c) => c.environment_id ?? ''))];
        if (envIds.length === 0) envIds = [''];
      }
      for (const envId of envIds.sort()) {
        o.envId = envId;
        o.envName = this.db.environments.find((e) => e.id === envId)?.label ?? '';
        items.push(this.statusOf(o, this.situation(tenantId, id, envId), tenantId));
      }
    }
    return { items };
  }

  private statusOf(o: Resolved, s: Situation, tenantId: string): OnboardingStatus {
    // The next step in plain words, naming both front ends; never an API path.
    const connect = `tg connect ${o.pack.id}${o.envName ? ` --env ${o.envName}` : o.pack.has_environments ? ' --env <environment>' : ''}`;
    const both = ` (${connect}, or Add connection in the admin UI)`;
    const st: OnboardingStatus = {
      pack_id: o.pack.id,
      environment_id: o.envId || null,
      environment: o.envName || null,
      state: 'not_started',
      next_step: `Not set up yet: set it up with ${connect} or Add connection in the admin UI`,
      connection_id: null,
      host: null,
      credential_ref_id: null,
      provider: null,
      rotated_at: null,
      expires_at: null,
      expiry_state: 'none',
      secret_age_days: null,
      last_verify_at: null,
      last_health_status: null,
    };
    const c = s.conn;
    if (!c) return st;
    const now = this.h.now();
    st.connection_id = c.id;
    st.host = c.upstream_url;
    st.last_health_status = c.last_health_status;
    st.last_verify_at = c.last_health_at;
    let store = false;
    const cr = s.cred;
    if (cr) {
      st.credential_ref_id = cr.id;
      st.provider = cr.provider;
      st.rotated_at = cr.rotated_at;
      st.expires_at = cr.expires_at;
      store = cr.provider === 'os_store' || cr.provider === 'volume_store';
      const exp = cr.expires_at ? Date.parse(cr.expires_at) : null;
      if (exp !== null) st.expiry_state = now >= exp ? 'expired' : exp - now <= EXPIRING_DAYS * DAY ? 'expiring' : 'ok';
      if (cr.rotated_at) st.secret_age_days = Math.floor((now - Date.parse(cr.rotated_at)) / DAY);
    }
    // Verified after the secret was last set (the same millisecond counts: the mock's clock can stand still).
    const verified = !!c.last_health_at && c.last_health_status !== 'not_checked' && (!st.rotated_at || Date.parse(c.last_health_at) >= Date.parse(st.rotated_at));
    const waiting = this.readStates(o, s, false).some((r) => r.state === 'needs_review');
    const enabled = !!s.settings.get(o.block.verify.command);
    const envId = c.environment_id ?? '';
    const kind = this.verifyKind(o, s);
    if (store && !st.rotated_at) [st.state, st.next_step] = ['secret_missing', `Set the ${cr ? secretsWord(cr.variables) : 'secret'}${both}`];
    else if (waiting) [st.state, st.next_step] = ['needs_review', `A platform administrator approves the new reads, then sets it up again${both}`];
    else if (!enabled || !this.hasRule(s, this.ruleDraft(tenantId, o.pack.id, envId))) {
      [st.state, st.next_step] = ['incomplete', `Set it up again${both}: a read is not switched on, or the tenant's allow rule is missing`];
    } else if (kind && kind !== o.block.hostTarget && !this.firstExact(s, tenantId, o.pack.id, envId, kind, []) && !this.hasSuffix(s, tenantId, o.pack.id, envId, kind)) {
      [st.state, st.next_step] = ['needs_targets', `Pick at least one ${kind} the tenant may use${both}`];
    } else if (!verified) [st.state, st.next_step] = ['not_verified', `Check that the connection works${both}`];
    else if (c.last_health_status === 'healthy') [st.state, st.next_step] = ['connected', 'Nothing to do'];
    else [st.state, st.next_step] = ['verify_failed', `The last check failed: check the secret and the host, then check the connection again${both}`];
    if (st.expiry_state === 'expiring' || st.expiry_state === 'expired') {
      const expiry = `the secret ${st.expiry_state === 'expiring' ? 'expires soon' : 'has expired'}: replace it with ${connect} --rotate, or Replace secret in the admin UI`;
      st.next_step = sentence(st.state === 'connected' ? expiry : `${st.next_step}; ${expiry}`);
    }
    return st;
  }
}
