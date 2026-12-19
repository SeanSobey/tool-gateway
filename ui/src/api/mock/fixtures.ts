// Fabricated data for the mock client. Every person, tenant, host and target here is
// invented (".example.test" hosts, "group/project" style targets). No secrets.
// Only src/api/mock/* may import this file (and lib/catalog.test.ts, for commands).

import type {
  AuditEvent,
  BackendVersion,
  CatalogCommand,
  CommandSetting,
  Connection,
  CredentialRef,
  Environment,
  Execution,
  ExecutionStatus,
  Grammar,
  HealthStatus,
  Pack,
  Person,
  Profile,
  Rule,
  Scope,
  Session,
  Tenant,
  WhitelistEntry,
} from '../types';
import { CHANNEL, STATION_KIND, COMMAND_SEEDS, TEAM } from './commands';
import { decide } from './engine';

const DAY = 86_400_000;
const HOUR = 3_600_000;

/** Small deterministic PRNG so fixtures are the same on every load. */
export function prng(seed: number): () => number {
  let a = seed >>> 0;
  return () => {
    a = (a + 0x6d2b79f5) >>> 0;
    let t = a;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

function fakeHash(rand: () => number, len = 64): string {
  let s = '';
  for (let i = 0; i < len; i++) s += Math.floor(rand() * 16).toString(16);
  return s;
}

/** A stand-in for SHA-256 in the mock's audit chain: deterministic, 64 hex digits. */
export function chainHash(input: string): string {
  let out = '';
  for (let seed = 0; seed < 8; seed++) {
    let h = (0x811c9dc5 ^ seed) >>> 0;
    for (let i = 0; i < input.length; i++) {
      h ^= input.charCodeAt(i);
      h = Math.imul(h, 0x01000193) >>> 0;
    }
    out += h.toString(16).padStart(8, '0');
  }
  return out;
}

const iso = (ms: number) => new Date(ms).toISOString();

export type MockProfile = Omit<Profile, 'rules' | 'whitelist'>;

/** A scope as stored: the count, not what is left or a status (those depend on the clock). */
export type MockScope = Omit<Scope, 'calls_left' | 'status'> & { token_hash: string };

export interface MockMembership {
  person_id: string;
  tenant_id: string;
  role: 'member' | 'admin';
  since: string;
  until: string | null;
}

export interface MockPolicy {
  id: string;
  tenant_id: string | null;
  name: string;
  current_version_id: string | null;
  created_at: string;
}

export interface MockVersion {
  id: string;
  policy_id: string;
  tenant_id: string | null;
  number: number;
  author_person_id: string | null;
  reason: string;
  created_at: string;
}

/**
 * The environment a person names (D83): an active one by its id, else by its label with case
 * ignored, as the core's FindEnvironment.
 */
export function matchEnvironment(envs: Environment[], ref: string | null | undefined): Environment | undefined {
  const r = (ref ?? '').trim();
  if (!r) return undefined;
  const active = envs.filter((e) => e.status === 'active');
  return active.find((e) => e.id === r) ?? active.find((e) => e.label.toLowerCase() === r.toLowerCase());
}

export interface FixtureDb {
  tenants: Tenant[];
  people: Person[];
  memberships: MockMembership[];
  /** The defaults `tg use` stores, per person. */
  preferences: Record<string, { default_tenant_id: string | null; default_profile_id: string | null }>;
  packs: Pack[];
  backendVersions: BackendVersion[];
  grammars: Grammar[];
  commands: CatalogCommand[];
  environments: Environment[];
  credentialRefs: CredentialRef[];
  connections: Connection[];
  settings: CommandSetting[];
  profiles: MockProfile[];
  policies: MockPolicy[];
  versions: MockVersion[];
  rules: Rule[];
  whitelist: WhitelistEntry[];
  audit: AuditEvent[];
  executions: Execution[];
  /** Sessions issued to agents and to this browser. Tokens are never kept. */
  sessions: Session[];
  scopes: MockScope[];
  /** The tool store: the lock file the mock core reads on every sync (a copy, so a test can change it). */
  tools: { entries: MockLockEntry[] };
  /** Packs whose writes are on at this core (config.yaml `writes.enabled`, D146); empty on a fresh core. */
  writePacks: string[];
  /** Counter for ids made after the fixtures (rules, entries, versions, events). */
  nextId: number;
}

export const TENANT_IDS = {
  alpha: 't-01-team-alpha',
  bravo: 't-02-team-bravo',
  pat: 't-03-pat-example',
} as const;

// ---- writing helpers, shared with the mock client --------------------------------

export type RuleDraft = Omit<Rule, 'id' | 'policy_version_id' | 'tenant_id' | 'position'>;
export type EntryDraft = Omit<WhitelistEntry, 'id' | 'policy_version_id' | 'tenant_id' | 'position'>;

export function nextId(db: FixtureDb, prefix: string): string {
  db.nextId += 1;
  return `${prefix}-${db.nextId.toString(36).padStart(4, '0')}`;
}

/** Appends an audit event; `seq`, `prev_hash` and `hash` continue the chain. */
export function writeAudit(
  db: FixtureDb,
  e: Omit<AuditEvent, 'seq' | 'id' | 'prev_hash' | 'hash' | 'actor'>,
): AuditEvent {
  const last = db.audit[db.audit.length - 1];
  const seq = (last?.seq ?? 0) + 1;
  const prev_hash = last?.hash ?? '0'.repeat(64);
  const body = { seq, ...e, prev_hash };
  const event: AuditEvent = {
    ...body,
    id: `ae-${seq.toString().padStart(6, '0')}`,
    hash: chainHash(JSON.stringify(body)),
    // The actor by name, as the core joins it; not part of the hashed row.
    actor: personName(db, e.actor_person_id),
  };
  db.audit.push(event);
  return event;
}

/** A person as another record names them: id and display name, never the external id. */
export function personName(db: FixtureDb, id: string | null): { id: string; display_name: string } | null {
  const p = id ? db.people.find((x) => x.id === id) : undefined;
  return p ? { id: p.id, display_name: p.display_name } : null;
}

/** The hash an event should carry, recomputed from its fields. */
export function expectedHash(e: AuditEvent): string {
  const { seq, tenant_id, actor_person_id, action, object_kind, object_id, before, after, reason, at, prev_hash } = e;
  return chainHash(JSON.stringify({ seq, tenant_id, actor_person_id, action, object_kind, object_id, before, after, reason, at, prev_hash }));
}

/**
 * Writes a new version of an owner's policy holding the whole rule and whitelist set,
 * copied with new ids and positions 1, 2, 3, and makes it current (storage.WriteVersion).
 */
export function writeVersion(
  db: FixtureDb,
  owner: string | null,
  rules: RuleDraft[],
  entries: EntryDraft[],
  meta: { author: string | null; reason: string; at: string },
): MockVersion {
  let policy = db.policies.find((p) => p.tenant_id === owner);
  if (!policy) {
    policy = { id: owner ? `pol-${owner}` : 'pol-platform', tenant_id: owner, name: owner ? 'tenant' : 'platform', current_version_id: null, created_at: meta.at };
    db.policies.push(policy);
    writeAudit(db, { tenant_id: owner, actor_person_id: meta.author, action: 'policy.create', object_kind: 'policy', object_id: policy.id, before: null, after: { name: policy.name }, reason: meta.reason, at: meta.at });
  }
  const number = Math.max(0, ...db.versions.filter((v) => v.policy_id === policy.id).map((v) => v.number)) + 1;
  const tag = owner ? owner.split('-').slice(2).join('-') || owner : 'platform';
  const version: MockVersion = { id: `pv-${tag}-${number}`, policy_id: policy.id, tenant_id: owner, number, author_person_id: meta.author, reason: meta.reason, created_at: meta.at };
  db.versions.push(version);
  rules.forEach((r, i) => db.rules.push({ ...r, id: `r-${tag}-v${number}-${i + 1}`, policy_version_id: version.id, tenant_id: owner, position: i + 1 }));
  entries.forEach((w, i) => db.whitelist.push({ ...w, id: `w-${tag}-v${number}-${i + 1}`, policy_version_id: version.id, tenant_id: owner, position: i + 1 }));
  const before = policy.current_version_id;
  policy.current_version_id = version.id;
  writeAudit(db, {
    tenant_id: owner,
    actor_person_id: meta.author,
    action: 'policy.version.create',
    object_kind: 'policy_version',
    object_id: version.id,
    before: before ? { current_version_id: before } : null,
    after: { number, rules: rules.length, whitelist: entries.length },
    reason: meta.reason,
    at: meta.at,
  });
  return version;
}

/** The rules and entries of a version, as drafts, so a new version can copy them. */
export function draftsOf(db: FixtureDb, versionId: string | null): { rules: RuleDraft[]; entries: EntryDraft[] } {
  const strip = <T extends { id: string; policy_version_id: string; tenant_id: string | null; position: number }>(x: T) => {
    const { id: _id, policy_version_id: _v, tenant_id: _t, position: _p, ...rest } = x;
    return rest;
  };
  return {
    rules: db.rules.filter((r) => r.policy_version_id === versionId).sort((a, b) => a.position - b.position).map(strip),
    entries: db.whitelist.filter((w) => w.policy_version_id === versionId).sort((a, b) => a.position - b.position).map(strip),
  };
}

const rule = (r: Partial<RuleDraft> & Pick<RuleDraft, 'effect' | 'pack_id' | 'command_pattern'>): RuleDraft => ({
  subject_kind: 'tenant',
  subject_id: null,
  version_range: null,
  environment_id: null,
  argument_constraints: {},
  limits: {},
  ...r,
});

/** A whitelist entry; one with `parent_target` is a secondary entry (a project or space in a site, D56). */
const entry = (w: Partial<Omit<EntryDraft, 'level'>> & Pick<EntryDraft, 'pack_id' | 'target_kind' | 'pattern'>): EntryDraft => ({
  subject_kind: 'tenant',
  subject_id: null,
  environment_id: null,
  parent_target: null,
  ...w,
  level: w.parent_target ? 'secondary' : 'primary',
  // D146: read unless the fixture says write.
  access: w.access ?? 'read',
});

/** The invented Atlassian site of the fixtures. */
export const SITE = 'jira.example.test';

/**
 * The folders the mock's machine allows env files in: `credentials.env_file_dirs` of a
 * config.yaml (D60). The browser never checks a path; the mock stands in for the core here.
 */
export const MOCK_ENV_FILE_DIRS = ['C:\\tg\\env-files'] as const;

/** Team Alpha's credential references that no connection uses (credentials.test.tsx). */
export const CREDENTIAL_IDS = {
  /** os_store, for a Weather dev station; no secret set yet. */
  dvDev: 'cred-alpha-dv-dev',
  /** env_file, for a UAT Library; in an allowed folder. */
  paperUatFile: 'cred-alpha-paper-uat-file',
  /** os_store, removed ten days ago. */
  paperOld: 'cred-alpha-paper-old',
  /** env_file with Grafana's basic-auth login, for a dev Grafana (a CLI pack's reference). */
  grafanaDevFile: 'cred-alpha-grafana-dev-file',
} as const;

/**
 * The packs whose grammar has `at_files` (packs/rd and packs/m365): the backend reads a value
 * starting with "@" as a local file's name, so the core refuses such values. The contract
 * does not carry it, so only the mock's decision function uses this list.
 */
export const MOCK_AT_FILES_PACKS: readonly string[] = ['rd', 'm365'];

/**
 * Which variables a pack's connection takes from its reference, as each pack.yaml says
 * (`connection.credential`): required names and allowed shapes. Every MCP pack is here, and
 * the CLI packs that declare credential variables (gcx, rd); a CLI
 * pack missing here keeps the developer's own login and takes only `host`. The contract's
 * `Pack` does not carry this, so only the mock knows it. gcx and rd are copied from
 * their pack.yaml; paperback, forecast, dataview and testdesk are invented demo packs.
 */
export const MOCK_PACK_CREDENTIALS: Record<string, { variables: string[]; patterns: { prefix: string; suffix: string }[] }> = {
  gcx: { variables: ['GRAFANA_USER', 'GRAFANA_PASSWORD'], patterns: [] },
  rd: { variables: ['RD_TOKEN'], patterns: [] },
  paperback: { variables: ['DEMO_API_KEY'], patterns: [] },
  forecast: { variables: ['DEMO_API_KEY'], patterns: [] },
  dataview: { variables: ['DATAVIEW_USERNAME', 'DATAVIEW_PASSWORD'], patterns: [] },
  testdesk: { variables: ['TESTDESK_TOKEN'], patterns: [] },
  // As packs/sqlcmd (D99): the SQL login.
  sqlcmd: { variables: ['SQLCMDUSER', 'SQLCMDPASSWORD'], patterns: [] },
};

// ---- the tool store ------------------------------------------------------------

/** The mock core's platform: only its lock entries are installed. */
export const MOCK_PLATFORM = 'windows-amd64';
/** The lock file `tools.lock_file` names, as the core read it. Invented. */
export const MOCK_LOCK_FILE = 'C:\\tg\\config\\tools.lock.yaml';
/** The tool store inside the mock's state folder: `<state>\tools\<pack>\<version>\<platform>`. Invented. */
export const MOCK_TOOL_STORE = 'C:\\tg\\home\\tools';

/** A lock entry (pack-format.md section 7) and, for the mock only, what installing it does. */
export interface MockLockEntry {
  pack: string;
  version: string;
  platform: 'windows-amd64' | 'linux-amd64';
  url: string;
  sha256: string;
  unpack: 'zip' | 'tar.gz' | 'file';
  executable: string;
  /** Mock only: why a download of this entry fails; installing succeeds when left out. */
  fails?: string;
}

/** An invented archive checksum: 64 lower-case hex digits, the same on every load. */
const lockSum = (key: string) => chainHash(`lock:${key}`);

const lockEntry = (
  pack: string,
  version: string,
  platform: MockLockEntry['platform'],
  file: string,
  executable: string,
  fails?: string,
): MockLockEntry => ({
  pack,
  version,
  platform,
  url: `https://downloads.example.test/${pack}/v${version}/${file}`,
  sha256: lockSum(`${pack}/${version}/${platform}`),
  unpack: file.endsWith('.tar.gz') ? 'tar.gz' : file.endsWith('.zip') ? 'zip' : 'file',
  executable,
  ...(fails ? { fails } : {}),
});

/**
 * The mock's tools.lock.yaml, in the file's order. glab 1.118.2 is also installed on the host,
 * so the same version text names two installed versions; gh is listed and not installed yet;
 * dataview's download does not match its checksum (it failed before, and fails again); two
 * entries are for Linux. rd and sf are not here: the lock parser refuses a pack started
 * through an entry script or the Java launch form.
 */
export const MOCK_LOCK_ENTRIES: MockLockEntry[] = [
  lockEntry('glab', '1.115.0', 'windows-amd64', 'glab_1.115.0_windows_amd64.zip', 'bin/glab.exe'),
  lockEntry('glab', '1.115.0', 'linux-amd64', 'glab_1.115.0_linux_amd64.tar.gz', 'bin/glab'),
  lockEntry('glab', '1.118.2', 'windows-amd64', 'glab_1.118.2_windows_amd64.zip', 'bin/glab.exe'),
  lockEntry('gh', '2.63.1', 'windows-amd64', 'gh_2.63.1_windows_amd64.zip', 'bin/gh.exe'),
  lockEntry('gcx', '1.9.1', 'windows-amd64', 'gcx_1.9.1_windows_amd64.zip', 'gcx.exe'),
  lockEntry('gcx', '1.9.1', 'linux-amd64', 'gcx_1.9.1_linux_amd64.tar.gz', 'gcx'),
  lockEntry('paperback', '0.3.0', 'windows-amd64', 'paperback-0.3.0.zip', 'dist/server.js'),
  lockEntry(
    'dataview',
    '2.4.0',
    'windows-amd64',
    'dataview-mcp-2.4.0-windows-amd64.zip',
    'bin/dataview-mcp.exe',
    `checksum mismatch: the lock file says sha256 ${lockSum('dataview/2.4.0/windows-amd64')}, the download is ${lockSum('dataview/2.4.0/download')}; nothing was unpacked`,
  ),
];

/** What the core says when the lock file has mistakes: every problem with its line. */
export const MOCK_LOCK_PROBLEMS = [
  `${MOCK_LOCK_FILE}:31: tools[4].url: must be an https URL`,
  `${MOCK_LOCK_FILE}:32: tools[4].sha256: must be 64 hex characters`,
];

/** A store version's folder in the mock's tool store. */
export function mockToolDir(e: Pick<MockLockEntry, 'pack' | 'version' | 'platform'>): string {
  return `${MOCK_TOOL_STORE}\\${e.pack}\\${e.version}\\${e.platform}`;
}

/** A store row's install_path as the core sets it: the executable for a CLI, the folder for an MCP server. */
export function mockInstallPath(e: MockLockEntry, adapter: Pack['adapter_kind']): string {
  const dir = mockToolDir(e);
  return adapter === 'mcp' ? dir : `${dir}\\${e.executable.replace(/\//g, '\\')}`;
}

// ---- the fixtures ---------------------------------------------------------------

export function createFixtures(now: number): FixtureDb {
  const rand = prng(7341);

  const tenants: Tenant[] = [
    { id: TENANT_IDS.alpha, kind: 'team', name: 'Team Alpha', status: 'active', created_at: iso(now - 40 * DAY) },
    { id: TENANT_IDS.bravo, kind: 'team', name: 'Team Bravo', status: 'active', created_at: iso(now - 30 * DAY) },
    { id: TENANT_IDS.pat, kind: 'individual', name: 'Pat Example', status: 'active', created_at: iso(now - 20 * DAY) },
  ];

  const people: Person[] = [
    { id: 'p-alex', display_name: 'Alex Example', external_id: 'alex.example', is_platform_admin: true, status: 'active' },
    { id: 'p-sam', display_name: 'Sam Sample', external_id: 'sam.sample', is_platform_admin: false, status: 'active' },
    { id: 'p-jordan', display_name: 'Jordan Test', external_id: 'jordan.test', is_platform_admin: false, status: 'active' },
    { id: 'p-riley', display_name: 'Riley Placeholder', external_id: 'riley.placeholder', is_platform_admin: false, status: 'active' },
    { id: 'p-pat', display_name: 'Pat Example', external_id: 'pat.example', is_platform_admin: false, status: 'active' },
  ];

  const m = (person_id: string, tenant_id: string, role: 'member' | 'admin', days: number): MockMembership => ({
    person_id,
    tenant_id,
    role,
    since: iso(now - days * DAY),
    until: null,
  });
  const memberships: MockMembership[] = [
    m('p-alex', TENANT_IDS.alpha, 'admin', 40),
    m('p-sam', TENANT_IDS.alpha, 'member', 38),
    m('p-jordan', TENANT_IDS.alpha, 'member', 35),
    m('p-riley', TENANT_IDS.bravo, 'admin', 30),
    m('p-sam', TENANT_IDS.bravo, 'member', 29),
    m('p-pat', TENANT_IDS.pat, 'admin', 20),
  ];

  const preferences: FixtureDb['preferences'] = {
    'p-alex': { default_tenant_id: TENANT_IDS.alpha, default_profile_id: null },
    'p-sam': { default_tenant_id: TENANT_IDS.alpha, default_profile_id: null },
    'p-jordan': { default_tenant_id: TENANT_IDS.alpha, default_profile_id: null },
    'p-riley': { default_tenant_id: TENANT_IDS.bravo, default_profile_id: null },
    'p-pat': { default_tenant_id: TENANT_IDS.pat, default_profile_id: null },
  };

  // The last column: the target kinds that belong to an environment (a Salesforce org is
  // dev, sit, uat or prod; a GitLab repository has none).
  const packDefs: [string, Pack['adapter_kind'], string, Pack['target_kinds'], Pack['environment_target_kinds']][] = [
    ['glab', 'cli', 'GitLab (glab CLI)', ['repository', 'group'], []],
    ['gh', 'cli', 'GitHub (gh CLI)', ['repository'], []],
    ['sf', 'cli', 'Salesforce (sf CLI)', ['org'], ['org']],
    // twg: the site is the primary target; project and space are inside it (D56).
    ['twg', 'cli', 'Jira and Confluence (twg CLI)', ['site', 'project', 'space'], []],
    // gcx, rd and m365 as in their pack.yaml: a Grafana datasource and a
    // Rundeck project belong to an environment; a Teams channel sits inside its team (D56).
    ['gcx', 'cli', 'Grafana, Prometheus and Loki (gcx CLI)', ['datasource'], ['datasource']],
    // paperback and forecast, invented demo packs: paperback's project kind has environments.
    ['paperback', 'mcp', 'Library demo (MCP server)', ['project'], ['project']],
    ['forecast', 'mcp', 'Weather (MCP server)', [STATION_KIND], [STATION_KIND]],
    ['dataview', 'mcp', 'Dataview (MCP server)', [], []],
    ['m365', 'cli', 'Microsoft Teams (CLI for Microsoft 365)', [TEAM, CHANNEL], []],
    ['rd', 'cli', 'Rundeck (rd CLI)', ['project'], ['project']],
    ['testdesk', 'mcp', 'Testdesk (MCP server, proposed)', ['project'], []],
    // sqlcmd as in its pack.yaml (D97, D140): the server is the connection's host, so a tenant
    // may have a connection per server in one environment (host-target routing), and a
    // connection carries the encrypt setting.
    ['sqlcmd', 'cli', 'SQL Server (go-sqlcmd)', ['server', 'database'], ['server']],
  ];
  // The target kind each pack's connection host is (connection.host.target), and the
  // connection settings each declares, as in their pack.yaml.
  const hostTargets: Record<string, Pack['host_target']> = { twg: 'site', sqlcmd: 'server' };
  const connectionSettings: Record<string, Pack['connection_settings']> = {
    sqlcmd: [
      {
        name: 'encrypt',
        description:
          'How sqlcmd encrypts its connection to the server (go-sqlcmd’s --encrypt-connection). default adds no flag: TLS for the login only (none when the server says it cannot encrypt), with the server’s certificate trusted unchecked, then the session in clear. optional: the same, the certificate checked. mandatory: the whole session encrypted, the certificate checked. strict: TDS 8 strict encryption, the certificate checked. disable: no TLS at all, so the login and the results cross the network in clear; only for test servers that cannot speak TLS.',
        values: ['default', 'mandatory', 'strict', 'optional', 'disable'],
        default: 'default',
      },
    ],
  };
  const packs: Pack[] = packDefs.map(([id, adapter_kind, title, target_kinds, environment_target_kinds]) => ({
    id,
    adapter_kind,
    title,
    target_kinds,
    has_environments: environment_target_kinds.length > 0,
    environment_target_kinds,
    host_target: hostTargets[id] ?? null,
    connection_settings: connectionSettings[id] ?? [],
    content_hash: fakeHash(rand),
    loaded_at: iso(now - 2 * HOUR),
  }));

  const adapterOf = (packId: string) => packs.find((p) => p.id === packId)!.adapter_kind;
  // A host row: the version found on the machine (or, for an MCP pack, the one config.yaml
  // gives for its install folder), with the program that starts it (data-model.md section 18).
  const hostVersion = (id: string, pack_id: string, version: string, file: string): BackendVersion => ({
    id,
    pack_id,
    version,
    origin: 'host',
    source_url: null,
    checksum: null,
    install_path: `(on PATH) ${file}`,
    status: 'installed',
    status_reason: null,
    checked_at: iso(now - 3 * HOUR),
  });
  // A tool store row, as the core mirrors a lock entry: its URL and archive checksum,
  // and an install path only while it is installed (data-model.md section 20).
  const storeVersion = (id: string, e: MockLockEntry, status: BackendVersion['status']): BackendVersion => ({
    id,
    pack_id: e.pack,
    version: e.version,
    origin: 'store',
    source_url: e.url,
    checksum: `sha256:${e.sha256}`,
    install_path: status === 'installed' || status === 'retired' ? mockInstallPath(e, adapterOf(e.pack)) : '',
    status,
    // Why a store version is failed: the core's status_reason.
    status_reason: status === 'failed' ? (e.fails ?? null) : null,
    checked_at: status === 'declared' ? null : iso(now - 3 * HOUR),
  });
  const locked = (pack: string, version: string) =>
    MOCK_LOCK_ENTRIES.find((e) => e.pack === pack && e.version === version && e.platform === MOCK_PLATFORM)!;

  const backendVersions: BackendVersion[] = [
    storeVersion('bv-glab-1115', locked('glab', '1.115.0'), 'installed'),
    // Installed by an earlier sync and no longer in the lock file: the next sync retires it.
    storeVersion('bv-glab-1160', lockEntry('glab', '1.116.0', MOCK_PLATFORM, 'glab_1.116.0_windows_amd64.zip', 'bin/glab.exe'), 'installed'),
    // The same version text on the host and in the tool store: only the id tells them apart.
    hostVersion('bv-glab-1118-host', 'glab', '1.118.2', 'glab.exe'),
    storeVersion('bv-glab-1182', locked('glab', '1.118.2'), 'installed'),
    storeVersion('bv-gh-2631', locked('gh', '2.63.1'), 'declared'),
    hostVersion('bv-sf-272-host', 'sf', '2.72.6', 'sf.cmd'),
    hostVersion('bv-twg-146-host', 'twg', '1.4.6', 'twg.exe'),
    storeVersion('bv-gcx-191', locked('gcx', '1.9.1'), 'installed'),
    storeVersion('bv-shelf-030', locked('paperback', '0.3.0'), 'installed'),
    hostVersion('bv-shelf-040-host', 'paperback', '0.4.0', 'node'),
    hostVersion('bv-fc-021-host', 'forecast', '0.2.1', 'node'),
    storeVersion('bv-dataview-240', locked('dataview', '2.4.0'), 'failed'),
    // m365 through npm on the host. rd on the host too: it starts through the Java launch
    // form, which the tool store does not install (pack-format.md section 7).
    hostVersion('bv-m365-1200-host', 'm365', '12.0.0', 'm365.cmd'),
    hostVersion('bv-rd-221-host', 'rd', '2.2.1', 'java'),
    hostVersion('bv-sqlcmd-1110-host', 'sqlcmd', '1.11.0', 'sqlcmd.exe'),
  ];

  const grammarRanges: Record<string, string> = {
    glab: '>=1.115.0 <2.0.0',
    gh: '>=2.60.0 <3.0.0',
    sf: '>=2.70.0 <3.0.0',
    twg: '>=1.4.6 <2.0.0',
    gcx: '>=1.9.1 <2.0.0',
    paperback: '>=0.3.0 <1.0.0',
    forecast: '>=0.2.0 <0.3.0',
    dataview: '>=2.0.0 <3.0.0',
    m365: '>=12.0.0 <13.0.0',
    rd: '>=2.2.1 <3.0.0',
    testdesk: '>=0.1.0 <1.0.0',
    sqlcmd: '>=1.11.0 <2.0.0',
  };
  const grammarFiles: Record<string, string> = { forecast: 'grammar/0.2.x.yaml', rd: 'grammar/2.x.yaml', m365: 'grammar/12.x.yaml' };
  const grammars: Grammar[] = packs.map((p) => ({
    id: `g-${p.id}-1x`,
    pack_id: p.id,
    file: grammarFiles[p.id] ?? 'grammar/1.x.yaml',
    version_range: grammarRanges[p.id] ?? '*',
    content_hash: fakeHash(rand),
    loaded_at: iso(now - 2 * HOUR),
  }));

  const commands: CatalogCommand[] = COMMAND_SEEDS.map((s, i) => ({
    id: `cmd-${String(i + 1).padStart(3, '0')}-${s.pack_id}-${s.path.replace(/[^a-z0-9]+/gi, '-')}`,
    grammar_id: `g-${s.pack_id}-1x`,
    pack_id: s.pack_id,
    path: s.path,
    operation: s.operation,
    risk: s.risk,
    target_args: { ...s.target, secondary: s.target.secondary ?? null },
    exposes_credentials: s.exposes_credentials ?? false,
    free_form: s.free_form ?? false,
    needs_local_files: s.needs_local_files ?? false,
    cache_seconds: s.cache_seconds ?? 0,
    schema: s.schema,
    schema_hash: `sha256:${fakeHash(rand, 16)}`,
    description: s.description,
    review_state: s.review_state,
    first_seen_at: iso(now - s.seen_days * DAY),
    changed_at: iso(now - s.changed_days * DAY),
    setting: null,
    grammar_version_range: grammarRanges[s.pack_id] ?? '*',
  }));

  // The demo's environments (D81 to D83: a fresh core has none; the demo adds these four).
  // name repeats the label.
  const environments: Environment[] = (['dev', 'sit', 'uat', 'prod'] as const).map((label, i) => ({
    id: `env-${label}`,
    tenant_id: null,
    label,
    name: label,
    description: '',
    is_production: label === 'prod',
    position: i + 1,
    status: 'active' as const,
    retired_at: null,
  }));

  const db: FixtureDb = {
    tenants,
    people,
    memberships,
    preferences,
    packs,
    backendVersions,
    grammars,
    commands,
    environments,
    credentialRefs: [],
    connections: [],
    settings: [],
    profiles: [],
    policies: [],
    versions: [],
    rules: [],
    whitelist: [],
    audit: [],
    executions: [],
    sessions: [],
    scopes: [],
    tools: { entries: structuredClone(MOCK_LOCK_ENTRIES) },
    writePacks: [],
    nextId: 0,
  };

  // Seed audit events, oldest first, so the chain reads in time order.
  for (const t of tenants) {
    writeAudit(db, { tenant_id: null, actor_person_id: 'p-alex', action: 'tenant.create', object_kind: 'tenant', object_id: t.id, before: null, after: { name: t.name, kind: t.kind }, reason: 'Set up for the demo', at: t.created_at });
  }
  for (const ms of memberships) {
    writeAudit(db, { tenant_id: ms.tenant_id, actor_person_id: 'p-alex', action: 'membership.create', object_kind: 'membership', object_id: `${ms.tenant_id}/${ms.person_id}`, before: null, after: { person_id: ms.person_id, role: ms.role }, reason: 'Joined the team', at: ms.since });
  }

  // ---- connections and their credential references (D52) ----------------------
  // A CLI connection has a `host` reference, which holds nothing (local mode). An MCP
  // connection names an `os_store` reference (Windows Credential Manager entries named
  // tg/<id>/<variable>) or an `env_file` one (a file inside an allowed folder). One
  // reference per connection. No value is ever here: only variable names.
  type CredSpec = { provider: 'host' } | { provider: 'os_store'; variables: string[] } | { provider: 'env_file'; file: string; variables: string[] };
  const credential = (
    tenant_id: string,
    id: string,
    spec: CredSpec,
    opts: { expiresInDays?: number; checkStatus?: string | null; rotatedDaysAgo?: number | null; removedDaysAgo?: number } = {},
  ): CredentialRef => {
    const ref: CredentialRef = {
      id,
      tenant_id,
      provider: spec.provider,
      locator: spec.provider === 'host' ? 'host' : spec.provider === 'os_store' ? `tg/${id}/` : spec.file,
      expires_at: opts.expiresInDays === undefined ? null : iso(now + opts.expiresInDays * DAY),
      // When a secret was last set: os_store only.
      rotated_at: spec.provider === 'os_store' && opts.rotatedDaysAgo !== null ? iso(now - (opts.rotatedDaysAgo ?? 25) * DAY) : null,
      last_check_at: opts.checkStatus === null ? null : iso(now - 20 * 60_000),
      last_check_status: opts.checkStatus === undefined ? 'ok' : opts.checkStatus,
      variables: spec.provider === 'host' ? [] : [...spec.variables].sort(),
      removed_at: opts.removedDaysAgo === undefined ? null : iso(now - opts.removedDaysAgo * DAY),
    };
    db.credentialRefs.push(ref);
    return ref;
  };
  const conn = (
    tenant_id: string,
    id: string,
    pack_id: string,
    name: string,
    upstream_url: string,
    environment_id: string | null,
    backend_version_id: string,
    cred: CredSpec,
    health: HealthStatus,
    opts: { expiresInDays?: number; checkStatus?: string; exact?: boolean } = {},
  ) => {
    const ref = credential(tenant_id, `cred-${id}`, cred, {
      expiresInDays: opts.expiresInDays,
      checkStatus: opts.checkStatus ?? (health === 'failing' ? 'error' : 'ok'),
    });
    db.connections.push({
      id,
      tenant_id,
      pack_id,
      environment_id,
      name,
      upstream_url,
      credential_ref_id: ref.id,
      backend_version_id,
      require_exact_grammar: opts.exact ?? false,
      settings: {},
      status: 'active',
      last_health_at: health === 'not_checked' ? null : iso(now - 4 * 60_000),
      last_health_status: health,
      created_at: iso(now - 30 * DAY),
    });
  };
  const host: CredSpec = { provider: 'host' };

  const A = TENANT_IDS.alpha;
  conn(A, 'c-alpha-glab', 'glab', 'GitLab', 'gitlab.example.test', null, 'bv-glab-1115', host, 'healthy', { exact: true });
  conn(A, 'c-alpha-gh', 'gh', 'GitHub', 'github.example.test', null, 'bv-gh-2631', host, 'not_checked', { checkStatus: 'not checked: backend not installed' });
  conn(A, 'c-alpha-sf-dev', 'sf', 'Salesforce-dev', 'dev-org.salesforce.example.test', 'env-dev', 'bv-sf-272-host', host, 'healthy');
  conn(A, 'c-alpha-sf-uat', 'sf', 'Salesforce-uat', 'uat-org.salesforce.example.test', 'env-uat', 'bv-sf-272-host', host, 'failing', { checkStatus: 'login expired' });
  conn(A, 'c-alpha-twg', 'twg', 'Jira-and-Confluence', 'jira.example.test', null, 'bv-twg-146-host', host, 'healthy');
  // gcx has no personal sign-in: its connection names a reference with
  // Grafana's basic-auth login, like an MCP connection.
  conn(A, 'c-alpha-gcx-uat', 'gcx', 'Grafana-uat', 'grafana-uat.example.test', 'env-uat', 'bv-gcx-191', { provider: 'os_store', variables: ['GRAFANA_USER', 'GRAFANA_PASSWORD'] }, 'degraded', { checkStatus: 'ok (slow: 2.4 s)' });
  conn(A, 'c-alpha-paper-prod', 'paperback', 'Library-production', 'paperback.example.test', 'env-prod', 'bv-shelf-030', { provider: 'os_store', variables: ['DEMO_API_KEY'] }, 'healthy');
  conn(A, 'c-alpha-paper-sit', 'paperback', 'Library-test-instance', 'paperback-next.example.test', 'env-sit', 'bv-shelf-040-host', { provider: 'env_file', file: `${MOCK_ENV_FILE_DIRS[0]}\\paperback-sit.env`, variables: ['DEMO_API_KEY'] }, 'healthy');
  conn(A, 'c-alpha-fc-uat', 'forecast', 'Weather-uat', 'forecast.example.test', 'env-uat', 'bv-fc-021-host', { provider: 'os_store', variables: ['DEMO_API_KEY'] }, 'failing', { checkStatus: 'timeout after 10 s' });
  conn(A, 'c-alpha-dataview-dev', 'dataview', 'Dataview-dev', 'dataview-dev.example.test:9000', null, 'bv-dataview-240', { provider: 'os_store', variables: ['DATAVIEW_USERNAME', 'DATAVIEW_PASSWORD'] }, 'failing', { checkStatus: 'backend failed to start' });
  // m365 keeps the developer's own sign-in (host), like glab.
  conn(A, 'c-alpha-teams', 'm365', 'Teams', 'graph.teams.example.test', null, 'bv-m365-1200-host', host, 'healthy');

  const B = TENANT_IDS.bravo;
  conn(B, 'c-bravo-glab', 'glab', 'GitLab', 'gitlab.example.test', null, 'bv-glab-1118-host', host, 'healthy');
  conn(B, 'c-bravo-sf-dev', 'sf', 'Salesforce-dev', 'dev-org.salesforce.example.test', 'env-dev', 'bv-sf-272-host', host, 'healthy');

  const P = TENANT_IDS.pat;
  conn(P, 'c-pat-glab', 'glab', 'GitLab-my-login', 'gitlab.example.test', null, 'bv-glab-1118-host', host, 'healthy');

  // Team Alpha's references that no connection uses (src/pages/credentials.test.tsx): one
  // whose secrets are not set yet, an env file for a UAT Library, one removed, and an env
  // file for a dev Grafana.
  credential(A, CREDENTIAL_IDS.dvDev, { provider: 'os_store', variables: ['DATAVIEW_USERNAME', 'DATAVIEW_PASSWORD'] }, { rotatedDaysAgo: null, checkStatus: null });
  credential(A, CREDENTIAL_IDS.paperUatFile, { provider: 'env_file', file: `${MOCK_ENV_FILE_DIRS[0]}\\paperback-uat.env`, variables: ['DEMO_API_KEY'] }, { checkStatus: null });
  credential(A, CREDENTIAL_IDS.paperOld, { provider: 'os_store', variables: ['DEMO_API_KEY'] }, { rotatedDaysAgo: 40, removedDaysAgo: 10, checkStatus: null });
  // An env file with a dev Grafana's login, for a gcx connection.
  credential(A, CREDENTIAL_IDS.grafanaDevFile, { provider: 'env_file', file: `${MOCK_ENV_FILE_DIRS[0]}\\grafana-dev.env`, variables: ['GRAFANA_USER', 'GRAFANA_PASSWORD'] }, { checkStatus: null });

  // A reference is written before the connection that names it.
  for (const r of db.credentialRefs) {
    const by = r.tenant_id === B ? 'p-riley' : r.tenant_id === P ? 'p-pat' : 'p-alex';
    const after = { provider: r.provider, locator: r.locator, variables: r.variables };
    writeAudit(db, { tenant_id: r.tenant_id, actor_person_id: by, action: 'credential_ref.create', object_kind: 'credential_ref', object_id: r.id, before: null, after, reason: 'Credentials for the demo', at: iso(now - 30 * DAY) });
    if (r.removed_at) {
      writeAudit(db, { tenant_id: r.tenant_id, actor_person_id: by, action: 'credential_ref.remove', object_kind: 'credential_ref', object_id: r.id, before: after, after: { ...after, removed_at: r.removed_at }, reason: 'Replaced by a new key', at: r.removed_at });
    }
  }
  for (const c of db.connections) {
    writeAudit(db, { tenant_id: c.tenant_id, actor_person_id: c.tenant_id === B ? 'p-riley' : c.tenant_id === P ? 'p-pat' : 'p-alex', action: 'connection.create', object_kind: 'connection', object_id: c.id, before: null, after: { name: c.name, pack_id: c.pack_id, upstream_url: c.upstream_url }, reason: 'Initial connection for the demo', at: c.created_at });
  }

  // ---- profiles -------------------------------------------------------------------
  db.profiles.push(
    { id: 'prof-incident-triage', tenant_id: null, name: 'incident-triage', description: 'Read logs, metrics and deployments while handling an incident.', status: 'active', created_at: iso(now - 25 * DAY) },
    { id: 'prof-bug-analysis', tenant_id: A, name: 'bug-analysis', description: 'Merge requests, pipelines and Salesforce describes for bug triage.', status: 'active', created_at: iso(now - 22 * DAY) },
    { id: 'prof-release-check', tenant_id: A, name: 'release-check', description: 'Deployment history before a release. Replaced by incident-triage.', status: 'disabled', created_at: iso(now - 21 * DAY) },
    { id: 'prof-docs-only', tenant_id: B, name: 'docs-only', description: 'Confluence and Jira reads only.', status: 'active', created_at: iso(now - 18 * DAY) },
  );
  for (const p of db.profiles) {
    writeAudit(db, { tenant_id: p.tenant_id, actor_person_id: p.tenant_id === B ? 'p-riley' : 'p-alex', action: 'profile.create', object_kind: 'profile', object_id: p.id, before: null, after: { name: p.name }, reason: 'Profile for the demo', at: p.created_at });
  }

  // ---- policies -------------------------------------------------------------------
  // The platform: version 1 as the core seeds it (every pack open for every tenant), then
  // two deny rules as a ceiling.
  const platformSeed = packs.map((p) => rule({ effect: 'allow', pack_id: p.id, command_pattern: '*' }));
  writeVersion(db, null, platformSeed, [], { author: null, reason: 'Platform policy created on first start: every loaded pack allowed for every tenant', at: iso(now - 28 * DAY) });
  writeVersion(db, null, [...platformSeed, rule({ effect: 'deny', pack_id: 'sf', command_pattern: 'apex run' })], [], { author: 'p-alex', reason: 'Anonymous Apex stays off for every tenant', at: iso(now - 20 * DAY) });
  writeVersion(
    db,
    null,
    [...platformSeed, rule({ effect: 'deny', pack_id: 'sf', command_pattern: 'apex run' }), rule({ effect: 'deny', pack_id: 'sf', command_pattern: 'project deploy *', environment_id: 'env-prod' })],
    // The ceiling for twg (D56): the one site, with "*" for its projects and spaces, so the
    // tenants' own project and space lists decide.
    [
      entry({ pack_id: 'twg', target_kind: 'site', pattern: SITE }),
      entry({ pack_id: 'twg', target_kind: 'project', pattern: '*', parent_target: SITE }),
      entry({ pack_id: 'twg', target_kind: 'space', pattern: '*', parent_target: SITE }),
    ],
    { author: 'p-alex', reason: 'No deployments to production orgs through agents', at: iso(now - 12 * DAY) },
  );

  // Team Alpha: three versions, the last current.
  const alphaRules1 = [
    rule({ effect: 'allow', pack_id: 'glab', command_pattern: 'mr *', subject_id: A }),
    rule({ effect: 'allow', pack_id: 'gcx', command_pattern: '*', subject_id: A }),
  ];
  const alphaEntries1 = [
    entry({ pack_id: 'glab', target_kind: 'repository', pattern: 'group/*', subject_id: A }),
    entry({ pack_id: 'gcx', target_kind: 'datasource', pattern: 'loki-uat', subject_id: A, environment_id: 'env-uat' }),
    entry({ pack_id: 'gcx', target_kind: 'datasource', pattern: 'prometheus-uat', subject_id: A, environment_id: 'env-uat' }),
  ];
  writeVersion(db, A, alphaRules1, alphaEntries1, { author: 'p-alex', reason: 'First rules: merge requests and Grafana reads', at: iso(now - 26 * DAY) });
  const alphaRules2 = [
    ...alphaRules1,
    rule({ effect: 'allow', pack_id: 'glab', command_pattern: 'ci status', subject_id: A }),
    rule({ effect: 'allow', pack_id: 'sf', command_pattern: 'sobject describe', subject_kind: 'profile', subject_id: 'prof-bug-analysis' }),
    rule({ effect: 'allow', pack_id: 'sf', command_pattern: 'org list', subject_id: A }),
    rule({ effect: 'allow', pack_id: 'sf', command_pattern: 'sobject describe', subject_id: A }),
    rule({ effect: 'allow', pack_id: 'sf', command_pattern: 'data query', subject_id: A, environment_id: 'env-uat' }),
  ];
  const alphaEntries2 = [
    ...alphaEntries1,
    entry({ pack_id: 'glab', target_kind: 'repository', pattern: 'platform/tooling', subject_id: A }),
    entry({ pack_id: 'sf', target_kind: 'org', pattern: 'dev-org', subject_id: A, environment_id: 'env-dev' }),
    entry({ pack_id: 'sf', target_kind: 'org', pattern: 'uat-org', subject_id: A, environment_id: 'env-uat' }),
    entry({ pack_id: 'sf', target_kind: 'org', pattern: 'dev-org', subject_kind: 'profile', subject_id: 'prof-bug-analysis', environment_id: 'env-dev' }),
  ];
  writeVersion(db, A, alphaRules2, alphaEntries2, { author: 'p-alex', reason: 'Salesforce reads for the bug-analysis work', at: iso(now - 15 * DAY) });
  const alphaRules3 = [
    ...alphaRules2,
    rule({ effect: 'allow', pack_id: 'twg', command_pattern: 'jira workitem *', subject_id: A }),
    rule({ effect: 'allow', pack_id: 'twg', command_pattern: 'confluence *', subject_id: A }),
    rule({ effect: 'allow', pack_id: 'forecast', command_pattern: '*', subject_id: A }),
    rule({ effect: 'allow', pack_id: 'paperback', command_pattern: '*', subject_id: A }),
    rule({ effect: 'allow', pack_id: 'gh', command_pattern: 'pr *', subject_id: A }),
    rule({ effect: 'deny', pack_id: 'gh', command_pattern: '*', subject_kind: 'person', subject_id: 'p-jordan' }),
    rule({ effect: 'allow', pack_id: 'glab', command_pattern: 'mr *', subject_kind: 'profile', subject_id: 'prof-bug-analysis' }),
    rule({
      effect: 'allow',
      pack_id: 'glab',
      command_pattern: 'mr list',
      subject_id: A,
      argument_constraints: { flags: { '--per-page': { max: 50, absent: { fill: 20 } }, '--output': { values: ['json', 'text'], absent: { fill: 'json' } } } },
      limits: { rate: { calls: 60, window_seconds: 60 }, timeout_seconds: 30 },
    }),
  ];
  const alphaEntries3 = [
    ...alphaEntries2,
    // twg (D56): the site, two projects and no "*" for projects (so a JQL query, a text
    // search or an issue number is refused), and "*" for spaces (any space, and content by id).
    entry({ pack_id: 'twg', target_kind: 'site', pattern: SITE, subject_id: A }),
    entry({ pack_id: 'twg', target_kind: 'project', pattern: 'PROJ', parent_target: SITE, subject_id: A }),
    entry({ pack_id: 'twg', target_kind: 'project', pattern: 'OPS', parent_target: SITE, subject_id: A }),
    entry({ pack_id: 'twg', target_kind: 'space', pattern: '*', parent_target: SITE, subject_id: A }),
    entry({ pack_id: 'twg', target_kind: 'space', pattern: 'ENG', parent_target: SITE, subject_id: A }),
    // MCP packs: a weather station's site by its code, and
    // Library shelves (the project kind).
    entry({ pack_id: 'forecast', target_kind: STATION_KIND, pattern: 'station-uat', subject_id: A, environment_id: 'env-uat' }),
    entry({ pack_id: 'forecast', target_kind: STATION_KIND, pattern: 'coast-uat', subject_id: A, environment_id: 'env-uat' }),
    entry({ pack_id: 'paperback', target_kind: 'project', pattern: 'shelf-1', subject_id: A, environment_id: 'env-prod' }),
    entry({ pack_id: 'paperback', target_kind: 'project', pattern: 'shelf-1', subject_id: A, environment_id: 'env-sit' }),
    entry({ pack_id: 'gh', target_kind: 'repository', pattern: 'example-org/*', subject_id: A }),
    entry({ pack_id: 'glab', target_kind: 'repository', pattern: 'group/project', subject_kind: 'profile', subject_id: 'prof-bug-analysis' }),
  ];
  writeVersion(db, A, alphaRules3, alphaEntries3, { author: 'p-alex', reason: 'Jira, Confluence, logs and deployments for the on-call rota', at: iso(now - 6 * DAY) });

  // Team Bravo: two versions. Pat Example has none, so allows nothing.
  const bravoRules = [rule({ effect: 'allow', pack_id: 'glab', command_pattern: 'mr list', subject_id: B })];
  const bravoEntries = [entry({ pack_id: 'glab', target_kind: 'repository', pattern: 'group/*', subject_id: B })];
  writeVersion(db, B, bravoRules, bravoEntries, { author: 'p-riley', reason: 'Merge request lists for the team', at: iso(now - 19 * DAY) });
  writeVersion(
    db,
    B,
    [...bravoRules, rule({ effect: 'allow', pack_id: 'sf', command_pattern: 'sobject describe', subject_id: B })],
    [...bravoEntries, entry({ pack_id: 'sf', target_kind: 'org', pattern: 'dev-org', subject_id: B, environment_id: 'env-dev' })],
    { author: 'p-riley', reason: 'Salesforce describes in dev', at: iso(now - 9 * DAY) },
  );

  // ---- command settings ---------------------------------------------------------------
  const enable = (tenant_id: string, pack_id: string, command_path: string, by: string, daysAgo: number) => {
    db.settings.push({ tenant_id, pack_id, command_path, enabled: true, changed_by: by, changed_at: iso(now - daysAgo * DAY) });
    writeAudit(db, { tenant_id, actor_person_id: by, action: 'command.enable', object_kind: 'command_setting', object_id: `${pack_id} ${command_path}`, before: { enabled: false }, after: { enabled: true }, reason: 'Needed by the team', at: iso(now - daysAgo * DAY) });
  };
  [
    ['glab', 'mr list'], ['glab', 'mr view'], ['gh', 'pr list'], ['sf', 'org list'], ['sf', 'sobject describe'],
    ['twg', 'jira workitem get'], ['twg', 'jira workitem search'], ['twg', 'confluence content list'], ['twg', 'confluence content get'],
    ['gcx', 'datasources list'], ['gcx', 'metrics query'], ['gcx', 'logs query'],
    ['paperback', 'list-shelves'], ['paperback', 'list-books'], ['forecast', 'list-stations'], ['forecast', 'get-forecast'],
  ].forEach(([p, c], i) => enable(A, p!, c!, 'p-alex', 5 - (i % 5)));
  enable(B, 'glab', 'mr list', 'p-riley', 4);
  enable(B, 'sf', 'sobject describe', 'p-riley', 3);
  enable(P, 'glab', 'mr list', 'p-pat', 1);
  // One explicit "disabled" row: switched on once, then off again.
  db.settings.push({ tenant_id: A, pack_id: 'gh', command_path: 'pr view', enabled: false, changed_by: 'p-alex', changed_at: iso(now - 1 * DAY) });

  // The audit chain in time order: sort, then write the chain again.
  const events = [...db.audit].sort((a, b) => a.at.localeCompare(b.at) || a.seq - b.seq);
  db.audit = [];
  for (const e of events) {
    const { seq: _s, id: _i, prev_hash: _p, hash: _h, actor: _a, ...rest } = e;
    writeAudit(db, rest);
  }

  // ---- sessions and scopes ---------------------------------------------------
  const sess = (id: string, person_id: string, tenant_id: string, client_kind: Session['client_kind'], hoursAgo: number): Session => ({
    id,
    tenant_id,
    person_id,
    profile_id: null,
    client_kind,
    started_at: iso(now - hoursAgo * HOUR),
    expires_at: iso(now + (12 - hoursAgo) * HOUR),
    revoked_at: null,
  });
  db.sessions.push(
    sess('ses-alex-1', 'p-alex', A, 'claude-code', 2),
    sess('ses-sam-1', 'p-sam', A, 'kiro', 3),
    sess('ses-jordan-1', 'p-jordan', A, 'claude-code', 1),
    sess('ses-riley-1', 'p-riley', B, 'other', 4),
    sess('ses-pat-1', 'p-pat', P, 'claude-code', 1),
  );
  const scope = (x: Omit<MockScope, 'tenant_id' | 'token_hash'>): MockScope => ({ ...x, tenant_id: A, token_hash: fakeHash(rand) });
  db.scopes.push(
    scope({
      id: 'scp-alex-triage',
      session_id: 'ses-alex-1',
      parent_scope_id: null,
      person_id: 'p-alex',
      allowed_commands: [{ pack_id: 'glab', command_pattern: 'mr *' }],
      allowed_targets: [{ pack_id: 'glab', target_kind: 'repository', pattern: 'group/*', parent_target: null }],
      environment_id: null,
      max_calls: 200,
      calls_used: 37,
      created_at: iso(now - 8 * HOUR),
      expires_at: iso(now + 2 * HOUR),
      revoked_at: null,
    }),
    scope({
      id: 'scp-alex-triage-mr',
      session_id: 'ses-alex-1',
      parent_scope_id: 'scp-alex-triage',
      person_id: 'p-alex',
      allowed_commands: [{ pack_id: 'glab', command_pattern: 'mr view' }],
      allowed_targets: [{ pack_id: 'glab', target_kind: 'repository', pattern: 'group/project', parent_target: null }],
      environment_id: null,
      max_calls: 20,
      calls_used: 20,
      created_at: iso(now - 60 * 60_000),
      expires_at: iso(now + HOUR),
      revoked_at: null,
    }),
    scope({
      id: 'scp-sam-weather',
      session_id: 'ses-sam-1',
      parent_scope_id: null,
      person_id: 'p-sam',
      allowed_commands: [{ pack_id: 'forecast', command_pattern: 'get-forecast' }],
      allowed_targets: [{ pack_id: 'forecast', target_kind: STATION_KIND, pattern: 'station-uat', parent_target: null }],
      environment_id: 'env-uat',
      max_calls: 50,
      calls_used: 3,
      created_at: iso(now - 3 * HOUR),
      expires_at: iso(now + HOUR),
      revoked_at: iso(now - 20 * 60_000),
    }),
    scope({
      id: 'scp-alex-yesterday',
      session_id: 'ses-alex-1',
      parent_scope_id: null,
      person_id: 'p-alex',
      allowed_commands: [{ pack_id: 'twg', command_pattern: 'jira workitem *' }],
      allowed_targets: [],
      environment_id: null,
      max_calls: 100,
      calls_used: 12,
      created_at: iso(now - 26 * HOUR),
      expires_at: iso(now - 25 * HOUR),
      revoked_at: null,
    }),
    // A scope that names a project (D56): the site, and PROJ inside it.
    scope({
      id: 'scp-sam-jira',
      session_id: 'ses-sam-1',
      parent_scope_id: null,
      person_id: 'p-sam',
      allowed_commands: [{ pack_id: 'twg', command_pattern: 'jira workitem get' }],
      allowed_targets: [
        { pack_id: 'twg', target_kind: 'site', pattern: SITE, parent_target: null },
        { pack_id: 'twg', target_kind: 'project', pattern: 'PROJ', parent_target: SITE },
      ],
      environment_id: null,
      max_calls: 40,
      calls_used: 6,
      created_at: iso(now - 2 * HOUR),
      expires_at: iso(now + 2 * HOUR),
      revoked_at: null,
    }),
  );

  // ---- history -----------------------------------------------------------------------
  const gen = createExecutionGenerator(db, 7);
  // Its own random stream, so the history does not shift when the catalog grows.
  const historyRand = prng(4848);
  // 48 hours of history for Team Alpha, a quieter Team Bravo, nothing for Pat Example
  // (so the empty states show).
  for (let t = now - 48 * HOUR; t < now; ) {
    const hourOfDay = new Date(t).getUTCHours();
    const busy = hourOfDay >= 6 && hourOfDay <= 16 ? 1 : 0.25;
    t += Math.round((8 * 60_000) / busy + historyRand() * 6 * 60_000);
    if (t >= now) break;
    db.executions.push(gen.make(A, t));
    if (historyRand() < 0.22) db.executions.push(gen.make(B, t + 37_000));
  }
  // The random history above depends on the time of day the fixtures are made (busy and quiet
  // hours), so it cannot promise any particular call. The calls the screens and their tests
  // rely on are pinned here instead: fixed times relative to now, fixed command, person and
  // target, and a generator of their own, so they are the same at any hour and do not shift
  // the history. src/api/mock/fixtures.test.ts checks them at several times of day.
  const pinned = createExecutionGenerator(db, 31, 9000);
  for (const [minutesAgo, pack, path, person, target] of PINNED_EXECUTIONS) {
    db.executions.push(pinned.make(A, now - minutesAgo * 60_000, { pack, path, person, target }));
  }
  db.executions.sort((a, b) => b.started_at.localeCompare(a.started_at));
  return db;
}

/** The command path's words, then each flag (`--merged` alone when true, once per
 * value when repeated) and each positional value, as the core's `arguments`. */
function toArgv(commandPath: string, named: Record<string, unknown>): string[] {
  const argv = commandPath.split(' ');
  for (const [key, value] of Object.entries(named)) {
    // A flag starts with the grammar's prefix: `--`, or `-` in a single-dash grammar (D125).
    if (!key.startsWith('-')) {
      argv.push(String(value));
    } else if (value === true) {
      argv.push(key);
    } else if (Array.isArray(value)) {
      for (const v of value) argv.push(key, String(v));
    } else {
      argv.push(key, String(value));
    }
  }
  return argv;
}

interface Template {
  pack: string;
  path: string;
  connection: Record<string, string>;
  targets: string[];
  /** Named arguments; toArgv turns them into the backend argument list the core stores. */
  args: (target: string, r: () => number) => Record<string, unknown>;
  backend: [number, number];
}

const TEMPLATES: Template[] = [
  {
    pack: 'glab', path: 'mr list', connection: { [TENANT_IDS.alpha]: 'c-alpha-glab', [TENANT_IDS.bravo]: 'c-bravo-glab' },
    targets: ['group/project', 'group/api-service', 'group/web-app', 'platform/tooling'],
    args: (t, r) => ({ '--repo': t, '--output': 'json', ...(r() < 0.5 ? { '--label': ['bug'] } : { '--merged': true }) }),
    backend: [700, 2600],
  },
  {
    pack: 'glab', path: 'mr view', connection: { [TENANT_IDS.alpha]: 'c-alpha-glab' },
    targets: ['group/project', 'group/api-service'],
    args: (t, r) => ({ '--repo': t, id_or_branch: String(100 + Math.floor(r() * 400)), '--comments': true }),
    backend: [900, 3100],
  },
  {
    pack: 'glab', path: 'ci status', connection: { [TENANT_IDS.alpha]: 'c-alpha-glab', [TENANT_IDS.bravo]: 'c-bravo-glab' },
    targets: ['group/project', 'group/web-app'],
    args: (t) => ({ '--repo': t, '--branch': 'main' }),
    backend: [800, 2000],
  },
  {
    pack: 'sf', path: 'sobject describe', connection: { [TENANT_IDS.alpha]: 'c-alpha-sf-dev', [TENANT_IDS.bravo]: 'c-bravo-sf-dev' },
    targets: ['dev-org'],
    args: (t, r) => ({ '--target-org': t, '--sobject': r() < 0.5 ? 'Account' : 'Case', '--json': true }),
    backend: [1800, 6000],
  },
  {
    pack: 'sf', path: 'data query', connection: { [TENANT_IDS.alpha]: 'c-alpha-sf-uat' },
    targets: ['uat-org'],
    args: (t) => ({ '--target-org': t, '--query': '[withheld: query text, 61 characters]', '--result-format': 'json' }),
    backend: [2500, 8900],
  },
  // twg (D56): the site is the target; the project comes from the issue key, the space
  // from --space. ENG is not on Team Alpha's project list, an issue number names no project,
  // and a text search names none, so those are denied by the whitelist.
  {
    pack: 'twg', path: 'jira workitem get', connection: { [TENANT_IDS.alpha]: 'c-alpha-twg' },
    targets: ['PROJ', 'OPS', 'ENG', ''],
    args: (t, r) => ({ '--site': SITE, id: t ? `${t}-${100 + Math.floor(r() * 900)}` : String(10000 + Math.floor(r() * 9000)), '--output': 'json' }),
    backend: [1500, 3200],
  },
  {
    pack: 'twg', path: 'jira workitem search', connection: { [TENANT_IDS.alpha]: 'c-alpha-twg' },
    targets: [''],
    args: () => ({ '--site': SITE, text: 'login timeout', '--limit': 50 }),
    backend: [1700, 3600],
  },
  {
    pack: 'twg', path: 'confluence content list', connection: { [TENANT_IDS.alpha]: 'c-alpha-twg' },
    targets: ['ENG', 'OPS'],
    args: (t) => ({ '--site': SITE, '--space': t, '--content-type': 'page' }),
    backend: [900, 2400],
  },
  {
    // gcx as in its grammar: the datasource uid with -d, the query free-form.
    pack: 'gcx', path: 'logs query', connection: { [TENANT_IDS.alpha]: 'c-alpha-gcx-uat' },
    targets: ['loki-uat'],
    args: (t) => ({ '--datasource': t, expr: '{app="api-service"} |= "error"', '--since': '1h', '--limit': 500 }),
    backend: [1100, 4800],
  },
  {
    pack: 'gcx', path: 'metrics query', connection: { [TENANT_IDS.alpha]: 'c-alpha-gcx-uat' },
    targets: ['prometheus-uat'],
    args: (t) => ({ '--datasource': t, expr: 'sum(rate(http_requests_total[5m]))', '--since': '6h' }),
    backend: [900, 2600],
  },
  {
    // MCP packs (invented demo packs): Library projects by id (shelf-2 is not on
    // the whitelist), weather stations by code.
    pack: 'paperback', path: 'list-books', connection: { [TENANT_IDS.alpha]: 'c-alpha-paper-prod' },
    targets: ['shelf-1', 'shelf-2'],
    args: (t) => ({ '--shelf-id': t, '--limit': 10 }),
    backend: [150, 700],
  },
  {
    pack: 'paperback', path: 'list-shelves', connection: { [TENANT_IDS.alpha]: 'c-alpha-paper-sit' },
    targets: [''],
    args: () => ({}),
    backend: [120, 400],
  },
  {
    pack: 'forecast', path: 'get-forecast', connection: { [TENANT_IDS.alpha]: 'c-alpha-fc-uat' },
    targets: ['station-uat', 'coast-uat'],
    args: (t) => ({ '--station': t, '--units': 'metric', '--extras': '[withheld: extras, 58 characters]', '--days': 5 }),
    backend: [300, 9500],
  },
  {
    pack: 'gh', path: 'pr list', connection: { [TENANT_IDS.alpha]: 'c-alpha-gh' },
    targets: ['example-org/service', 'example-org/docs'],
    args: (t) => ({ '--repo': t, '--state': 'open', '--json': true }),
    backend: [600, 1500],
  },
];

/**
 * Team Alpha calls that exist at any hour (minutes ago, pack, command, person, target), for
 * the screens that show a particular kind of call and the tests that open one:
 * - a merge-request call of Alex's under the triage scope (made after the scope, 8 h ago);
 * - an allowed `glab mr list`, which runs under the limits of the rule that allows it;
 * - Confluence calls in spaces OPS and ENG, let through by the space entry "*": the site,
 *   the space and the space's entry all differ, so each shows once in the details;
 * - a Jira text search, which names no project.
 * Placed two to three hours back, so the newest rows are still the random history's.
 */
const PINNED_EXECUTIONS: [number, string, string, string, string][] = [
  [130, 'glab', 'mr view', 'p-alex', 'group/project'],
  [140, 'glab', 'mr list', 'p-sam', 'group/project'],
  [150, 'twg', 'confluence content list', 'p-sam', 'OPS'],
  [160, 'twg', 'confluence content list', 'p-jordan', 'ENG'],
  [170, 'twg', 'jira workitem search', 'p-sam', ''],
];

const BAD_COMMANDS: Record<string, string[]> = {
  glab: ['mr approve', 'mr merge', 'api --method POST', 'repo delete'],
  gh: ['repo delete', 'secret list'],
  sf: ['org login web', 'data delete record'],
  twg: ['jira workitem delete'],
  gcx: ['dashboards delete'],
  paperback: ['add-book'],
  forecast: ['subscribe'],
};

/**
 * Makes executions whose decisions come from the mock's own decision function, so the
 * history agrees with the policies, whitelists and switches the other screens show.
 */
export function createExecutionGenerator(db: FixtureDb, seed: number, firstCount = 0) {
  const r = prng(seed);
  // Part of each id: a generator that starts higher cannot repeat another's ids.
  let counter = firstCount;
  const pick = <T,>(xs: readonly T[]): T => xs[Math.floor(r() * xs.length)] as T;

  const membersOf = (tenantId: string) =>
    db.memberships.filter((m) => m.tenant_id === tenantId && m.until === null).map((m) => m.person_id);

  /**
   * `pick` chooses the template and person, and with `target` the target too, instead of the
   * random stream (never refused).
   */
  function make(tenantId: string, at: number, pick_?: { pack: string; path: string; person: string; target?: string }): Execution {
    counter += 1;
    const tmplOptions = TEMPLATES.filter((t) => t.connection[tenantId]);
    const tmpl = pick_ ? (tmplOptions.find((t) => t.pack === pick_.pack && t.path === pick_.path) ?? pick(tmplOptions)) : pick(tmplOptions);
    const cmd = db.commands.find((c) => c.pack_id === tmpl.pack && c.path === tmpl.path);
    const connection = db.connections.find((c) => c.id === tmpl.connection[tenantId]) ?? null;
    const env = db.environments.find((e) => e.id === connection?.environment_id);
    const person = pick_ ? pick_.person : pick(membersOf(tenantId));
    const chosen = pick_?.target;
    let target = chosen ?? pick(tmpl.targets);
    // Now and then an agent reaches for a repository outside the whitelist.
    if (chosen === undefined && tmpl.pack === 'glab' && r() < 0.08) target = 'group-other/project';
    const named = tmpl.args(target, r);
    r(); // kept, so the rest of the stream is as before
    // About one call in twenty is refused by the grammar: counted, not drawn, so every day of
    // history has some, whatever the time of day the fixtures are made.
    const refused = !pick_ && counter % 20 === 7;
    const words = refused ? pick(BAD_COMMANDS[tmpl.pack] ?? ['unknown-command']).split(' ') : tmpl.path.split(' ');
    const argv = refused ? words : toArgv(tmpl.path, named);
    // Some of Alex's merge-request calls ran under the triage scope, while it existed.
    const triage = db.scopes.find((x) => x.id === 'scp-alex-triage');
    const underScope =
      !refused && person === 'p-alex' && tmpl.pack === 'glab' && !!triage && at >= Date.parse(triage.created_at);
    const d = decide(db, {
      tenantId,
      personId: person,
      request: { args: [tmpl.pack, ...argv], environment: env?.label, ...(underScope ? { scope: 'scp-alex-triage' } : {}) },
      strictFlags: false,
      now: at,
    });

    const ran = d.decision === 'allow' || d.decision === 'limited';
    let status: ExecutionStatus = 'not_run';
    let error: string | null = null;
    let exit_code = d.exit_code;
    let backend_ms = 0;
    const cacheable = (cmd?.cache_seconds ?? 0) > 0;
    const cache_hit = ran && cacheable && r() < 0.4;
    if (ran) {
      const s = connection?.last_health_status === 'failing' ? r() * 0.6 : r();
      if (s < 0.05) {
        status = 'timeout';
        error = 'Backend did not answer within 60 s; the process was stopped.';
        exit_code = 122;
        backend_ms = 60_000;
      } else if (s < 0.13) {
        status = 'backend_error';
        error = pick(['401 Unauthorized from upstream', 'upstream returned 502 Bad Gateway', 'connection refused']);
        exit_code = 1;
        backend_ms = Math.round(tmpl.backend[0] * (0.4 + r()));
      } else {
        status = 'ok';
        exit_code = 0;
        backend_ms = cache_hit ? 0 : Math.round(tmpl.backend[0] + r() * (tmpl.backend[1] - tmpl.backend[0]));
      }
    }
    // Gateway overhead: mostly well under the 50 ms budget, with a slow tail.
    const g = r();
    const gateway_ms = Math.round(g < 0.9 ? 3 + r() * 22 : g < 0.97 ? 25 + r() * 25 : 50 + r() * 40);
    const unverified = connection?.backend_version_id === 'bv-glab-1118-host' && r() < 0.5;
    const inGrammar = d.command_path !== null;

    const id = `ex-${at.toString(36)}-${counter.toString(36).padStart(4, '0')}`;
    return {
      id,
      tenant_id: tenantId,
      person_id: person,
      session_id: underScope ? 'ses-alex-1' : `ses-${person.slice(2)}-${Math.floor(at / (6 * HOUR)).toString(36)}`,
      scope_id: d.scope_id,
      trace_id: fakeHash(r, 32),
      pack_id: tmpl.pack,
      command_path: d.command_path,
      connection_id: inGrammar ? (d.connection_id ?? connection?.id ?? null) : null,
      environment_id: inGrammar ? (d.environment_id ?? null) : null,
      backend_version_id: inGrammar ? (connection?.backend_version_id ?? null) : null,
      grammar_id: inGrammar ? (cmd?.grammar_id ?? null) : null,
      unverified_version: inGrammar && unverified,
      target_kind: inGrammar ? (cmd?.target_args.kind ?? null) : null,
      target: inGrammar ? d.target : null,
      secondary_target_kind: inGrammar ? (cmd?.target_args.secondary?.kind ?? null) : null,
      secondary_target: inGrammar ? d.secondary_target : null,
      secondary_whitelist_entry_id: d.secondary_whitelist_entry_id,
      operation: inGrammar ? (cmd?.operation ?? null) : null,
      risk: inGrammar ? (cmd?.risk ?? null) : null,
      arguments: inGrammar ? argv : [],
      request_hash: inGrammar ? `sha256:${fakeHash(r, 16)}` : null,
      decision: d.decision,
      decision_source: d.decision_source,
      policy_version_id: d.policy_version_id,
      rule_id: d.rule_id,
      whitelist_entry_id: d.whitelist_entry_id,
      decision_reason: d.decision_reason,
      status,
      exit_code,
      started_at: new Date(at).toISOString(),
      gateway_ms,
      backend_ms,
      result_bytes: status === 'ok' ? Math.round(800 + r() * 180_000) : 0,
      truncated: status === 'ok' && r() < 0.04,
      cache_hit,
      error,
      effective_limits: d.effective_limits,
      // D146: the mock runs no writes (the UI shows them).
      result_ref: null,
      result_url: null,
      content: null,
      // D153: nor approvals (the UI shows them).
      approval_id: null,
      dry_run: false,
    };
  }

  return { make };
}
