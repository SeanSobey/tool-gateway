// @vitest-environment node
//
// The mock client on its own, called directly: no DOM, so no jsdom to build for this file.
import { describe, expect, it } from 'vitest';
import { ApiError, readAll } from '../client';
import { CHANNEL, TEAM } from './commands';
import { TENANT_IDS } from './fixtures';
import { MockApiClient, decodeCursor, encodeCursor } from './mockClient';

const NOW = Date.parse('2026-11-28T12:00:00Z');
const make = () => new MockApiClient({ latency: [0, 0], now: () => NOW, liveTraffic: false });
const A = TENANT_IDS.alpha;

describe('mock client: executions', () => {
  it('pages through every row exactly once with cursors', async () => {
    const c = make();
    const all = await readAll((cursor) => c.listExecutions(A, { cursor, limit: 17 }));
    const ids = all.map((e) => e.id);
    expect(ids.length).toBeGreaterThan(100);
    expect(new Set(ids).size).toBe(ids.length);
    // newest first
    const times = all.map((e) => e.started_at);
    expect([...times].sort().reverse()).toEqual(times);
  });

  it('returns no next cursor on the last page and caps the page size', async () => {
    const c = make();
    const total = (await readAll((cursor) => c.listExecutions(A, { cursor, limit: 50 }))).length;
    const big = await c.listExecutions(A, { limit: 5000 });
    expect(big.items.length).toBe(Math.min(200, total));
    const small = await c.listExecutions(A, { limit: 0 });
    expect(small.items.length).toBe(1);
    const page = await c.listExecutions(A, { decision: 'refused', limit: 200 });
    expect(page.next_cursor).toBeNull();
  });

  it('filters by decision, pack, person, target and time', async () => {
    const c = make();
    const denied = await readAll((cursor) => c.listExecutions(A, { decision: 'deny', cursor, limit: 50 }));
    expect(denied.length).toBeGreaterThan(0);
    expect(denied.every((e) => e.decision === 'deny')).toBe(true);

    const glab = await readAll((cursor) => c.listExecutions(A, { pack_id: 'glab', command_path: 'mr list', cursor }));
    expect(glab.length).toBeGreaterThan(0);
    expect(glab.every((e) => e.pack_id === 'glab' && e.command_path === 'mr list')).toBe(true);

    const sam = await readAll((cursor) => c.listExecutions(A, { person_id: 'p-sam', cursor }));
    expect(sam.every((e) => e.person_id === 'p-sam')).toBe(true);

    const target = await readAll((cursor) => c.listExecutions(A, { target: 'API-SERVICE', cursor }));
    expect(target.length).toBeGreaterThan(0);
    expect(target.every((e) => e.target?.includes('api-service'))).toBe(true);

    const since = new Date(NOW - 3_600_000 * 6).toISOString();
    const recent = await readAll((cursor) => c.listExecutions(A, { started_after: since, cursor }));
    expect(recent.every((e) => e.started_at >= since)).toBe(true);
    const total = await readAll((cursor) => c.listExecutions(A, { cursor }));
    expect(recent.length).toBeLessThan(total.length);
  });

  it('keeps tenants apart and has an empty tenant', async () => {
    const c = make();
    const bravo = await readAll((cursor) => c.listExecutions(TENANT_IDS.bravo, { cursor }));
    expect(bravo.every((e) => e.tenant_id === TENANT_IDS.bravo)).toBe(true);
    const pat = await c.listExecutions(TENANT_IDS.pat);
    expect(pat.items).toEqual([]);
    expect(pat.next_cursor).toBeNull();
    const first = (await c.listExecutions(A, { limit: 1 })).items[0]!;
    await expect(c.getExecution(TENANT_IDS.bravo, first.id)).rejects.toMatchObject({ status: 404 });
  });

  it('rejects a cursor it did not issue', async () => {
    expect(decodeCursor(encodeCursor(40))).toBe(40);
    const c = make();
    await expect(c.listExecutions(A, { cursor: 'not-a-cursor' })).rejects.toBeInstanceOf(ApiError);
  });

  it('explains a decision with its rule', async () => {
    const c = make();
    const allowed = (await c.listExecutions(A, { decision: 'allow', limit: 50 })).items.find((e) => e.rule_id);
    expect(allowed).toBeDefined();
    const detail = await c.getExecution(A, allowed!.id);
    expect(detail.rule?.id).toBe(allowed!.rule_id);
    expect(detail.policy_version_number).not.toBeNull();
  });
});

describe('mock client: catalog writes', () => {
  it('pages the catalog', async () => {
    const c = make();
    const p1 = await c.listCommands(A, { limit: 10 });
    expect(p1.items).toHaveLength(10);
    expect(p1.next_cursor).not.toBeNull();
    const all = await readAll((cursor) => c.listCommands(A, { cursor, limit: 10 }));
    expect(new Set(all.map((x) => x.id)).size).toBe(all.length);
  });

  it('enables a reviewed read command and records who and when', async () => {
    const c = make();
    const setting = await c.setCommandEnabled(A, 'glab', 'mr view', { enabled: false, reason: 'Pausing while we check' });
    expect(setting.enabled).toBe(false);
    const on = await c.setCommandEnabled(A, 'gcx', 'metrics metadata', { enabled: true, reason: 'Needed for triage' });
    expect(on).toMatchObject({ enabled: true, changed_by: 'p-alex', changed_at: new Date(NOW).toISOString() });
    const cmds = await readAll((cursor) => c.listCommands(A, { cursor }));
    expect(cmds.find((x) => x.pack_id === 'gcx' && x.path === 'metrics metadata')?.setting?.enabled).toBe(true);
    // other tenants are unaffected
    const bravo = await readAll((cursor) => c.listCommands(TENANT_IDS.bravo, { cursor }));
    expect(bravo.find((x) => x.pack_id === 'gcx' && x.path === 'metrics metadata')?.setting).toBeNull();
  });

  it('refuses write, execute and deploy commands', async () => {
    const c = make();
    await expect(c.setCommandEnabled(A, 'gh', 'pr create', { enabled: true, reason: 'Trying it out' })).rejects.toMatchObject({
      status: 409,
      code: 'operation_not_available',
    });
    await expect(c.setCommandEnabled(A, 'sf', 'project deploy start', { enabled: true, reason: 'Trying it out' })).rejects.toMatchObject({
      code: 'operation_not_available',
    });
  });

  it('refuses new or changed commands until reviewed', async () => {
    const c = make();
    await expect(c.setCommandEnabled(A, 'glab', 'repo view', { enabled: true, reason: 'For triage work' })).rejects.toMatchObject({
      code: 'review_required',
    });
    const cmd = (await readAll((cursor) => c.listCommands(A, { cursor }))).find((x) => x.pack_id === 'glab' && x.path === 'repo view')!;
    await c.markCommandReviewed(cmd.id, 'Checked flags and target');
    const on = await c.setCommandEnabled(A, 'glab', 'repo view', { enabled: true, reason: 'For triage work' });
    expect(on.enabled).toBe(true);
  });

  it('takes an optional reason for switches and reviews (D54), and refuses a bad one', async () => {
    const c = make();
    await expect(c.setCommandEnabled(A, 'gcx', 'metrics metadata', { enabled: true, reason: '  ' })).resolves.toMatchObject({ enabled: true });
    await expect(c.setCommandEnabled(A, 'gcx', 'metrics metadata', { enabled: false })).resolves.toMatchObject({ enabled: false });
    const audit = (await c.listTenantAudit(A, { limit: 2 })).items;
    expect(audit.map((e) => e.reason)).toEqual(['', '']);
    await expect(c.setCommandEnabled(A, 'gcx', 'metrics metadata', { enabled: true, reason: 'one\ntwo' })).rejects.toMatchObject({
      status: 422,
      code: 'invalid_reason',
    });
    await expect(c.setCommandEnabled(A, 'gcx', 'metrics metadata', { enabled: true, reason: 'x'.repeat(501) })).rejects.toMatchObject({
      code: 'invalid_reason',
    });
    const cmd = (await readAll((cursor) => c.listCommands(A, { cursor }))).find((x) => x.pack_id === 'glab' && x.path === 'repo view')!;
    await expect(c.markCommandReviewed(cmd.id)).resolves.toMatchObject({ review_state: 'reviewed' });
    // Every other change still needs a reason of at least 8 characters.
    await expect(c.addMember(A, { external_id: 'jamie.example', display_name: 'Jamie Example', reason: 'short' })).rejects.toMatchObject({
      code: 'reason_required',
    });
  });

  it('can simulate an outage', async () => {
    const c = make();
    c.simulateFailure('all');
    await expect(c.listTenants()).rejects.toMatchObject({ status: 503 });
    c.simulateFailure(['listExecutions']);
    await expect(c.listTenants().then((p) => p.items)).resolves.toHaveLength(3);
    await expect(c.listExecutions(A)).rejects.toBeInstanceOf(ApiError);
    c.simulateFailure(null);
    await expect(c.listExecutions(A)).resolves.toBeDefined();
  });

  it('generates live traffic only as the clock moves', async () => {
    let now = NOW;
    const c = new MockApiClient({ latency: [0, 0], now: () => now, liveTraffic: true });
    const before = (await c.listExecutions(A, { limit: 1 })).items[0]!;
    now += 30_000;
    const after = (await c.listExecutions(A, { limit: 1 })).items[0]!;
    expect(after.id).not.toBe(before.id);
  });
});

describe('mock client: dashboard and integrations', () => {
  it('summarises the tenant', async () => {
    const c = make();
    const d = await c.getDashboard(A);
    expect(d.volume_24h).toHaveLength(24);
    expect(d.command_counts.awaiting_review).toBeGreaterThan(0);
    expect(d.connection_health.failing).toBeGreaterThan(0);
    expect(d.gateway_ms.budget_ms).toBe(50);
  });

  it('pins two versions of one backend on different connections', async () => {
    const c = make();
    const demoPack = (await c.listIntegrations(A)).items.find((i) => i.pack.id === 'paperback')!;
    const pins = new Set(demoPack.connections.map((x) => x.backend_version_id));
    expect(pins.size).toBe(2);
    const testdesk = (await c.listIntegrations(A)).items.find((i) => i.pack.id === 'testdesk')!;
    expect(testdesk.connections).toEqual([]);
    expect(testdesk.backend_versions).toEqual([]);
  });
});

describe('mock client: credential references', () => {
  it('creates both kinds, with the core’s refusals', async () => {
    const c = make();
    const os = await c.createCredential(A, { provider: 'os_store', variables: ['SVC_USER', 'SVC_PASSWORD'], reason: 'SIT report server' });
    expect(os).toMatchObject({ provider: 'os_store', locator: `tg/${os.id}/`, variables: ['SVC_PASSWORD', 'SVC_USER'], rotated_at: null, removed_at: null });
    const file = await c.createCredential(A, { provider: 'env_file', file: 'C:\\tg\\env-files\\dr.env', variables: ['DEMO_API_KEY'], reason: 'DR Library key' });
    expect(file).toMatchObject({ provider: 'env_file', locator: 'C:\\tg\\env-files\\dr.env' });
    const refuse = (body: Parameters<MockApiClient['createCredential']>[1]) => c.createCredential(A, body).catch((e: unknown) => e);
    expect(await refuse({ provider: 'env_file', file: 'C:\\tg\\env-files-other\\dr.env', variables: ['DEMO_API_KEY'], reason: 'DR Library key' })).toMatchObject({ status: 422, code: 'invalid_file' });
    // Whole path elements, without regard to case (Windows).
    expect(await refuse({ provider: 'env_file', file: 'c:\\TG\\ENV-FILES\\dr2.env', variables: ['DEMO_API_KEY'], reason: 'DR Library key' })).not.toBeInstanceOf(ApiError);
    expect(await refuse({ provider: 'env_file', file: 'C:\\tg\\env-files\\..\\dr.env', variables: ['DEMO_API_KEY'], reason: 'DR Library key' })).toMatchObject({
      code: 'invalid_file',
      message: `the env file's path holds a ".." part; give the path without it`,
    });
    // Forward slashes are the same path (stored with backslashes, as the core stores it on
    // Windows); network paths are refused in either spelling.
    const slashed = await c.createCredential(A, { provider: 'env_file', file: 'C:/tg/env-files/dr3.env', variables: ['DEMO_API_KEY'], reason: 'DR Library key' });
    expect(slashed.locator).toBe('C:\\tg\\env-files\\dr3.env');
    for (const file of ['//files.example.test/share/dr.env', '\\\\files.example.test\\share\\dr.env']) {
      expect(await refuse({ provider: 'env_file', file, variables: ['DEMO_API_KEY'], reason: 'DR Library key' })).toMatchObject({
        code: 'invalid_file',
        message: "the env file's path is a network or device path; only a local path is allowed",
      });
    }
    expect(await refuse({ provider: 'env_file', variables: ['DEMO_API_KEY'], reason: 'DR Library key' })).toMatchObject({ code: 'missing_field' });
    expect(await refuse({ provider: 'os_store', file: 'C:\\tg\\env-files\\dr.env', variables: ['DEMO_API_KEY'], reason: 'DR Library key' })).toMatchObject({ code: 'invalid_field' });
    expect(await refuse({ provider: 'os_store', variables: ['PATH'], reason: 'DR Library key' })).toMatchObject({ code: 'invalid_variables', message: 'PATH is never a credential' });
    expect(await refuse({ provider: 'os_store', variables: [], reason: 'DR Library key' })).toMatchObject({ code: 'invalid_variables' });
    expect(await refuse({ provider: 'os_store', variables: ['A_B'], reason: 'short' })).toMatchObject({ code: 'reason_required' });
    const member = new MockApiClient({ latency: [0, 0], now: () => NOW, liveTraffic: false, actorId: 'p-sam' });
    await expect(member.createCredential(A, { provider: 'os_store', variables: ['A_B'], reason: 'DR Library key' })).rejects.toMatchObject({ status: 403 });
    await expect(member.listCredentials(A)).resolves.toMatchObject({ items: expect.any(Array) });
  });

  it('records that a secret was set, never the secret, and refuses where the core does', async () => {
    const c = make();
    const SECRET = 'invented-value-91Hq';
    const db = () => JSON.stringify((c as unknown as { db: unknown }).db);
    const ref = await c.setCredentialSecret(A, 'cred-alpha-dv-dev', 'DATAVIEW_PASSWORD', { value: SECRET, reason: 'first dev password' });
    expect(ref.rotated_at).toBe(new Date(NOW).toISOString());
    expect(db()).not.toContain(SECRET);
    const set = (id: string, variable: string, value = SECRET) => c.setCredentialSecret(A, id, variable, { value, reason: 'first dev password' }).catch((e: unknown) => e);
    expect(await set('cred-c-alpha-paper-sit', 'DEMO_API_KEY')).toMatchObject({ status: 409, code: 'provider_has_no_store' });
    expect(await set('cred-alpha-paper-old', 'DEMO_API_KEY')).toMatchObject({ status: 409, code: 'credential_removed' });
    expect(await set('cred-alpha-dv-dev', 'OTHER')).toMatchObject({ status: 422, code: 'unknown_variable' });
    expect(await set('cred-nope', 'OTHER')).toMatchObject({ status: 404, code: 'credential_not_found' });
    const bad = await set('cred-alpha-dv-dev', 'DATAVIEW_PASSWORD', `${SECRET}\n`);
    expect(bad).toMatchObject({ status: 422, code: 'invalid_secret', message: 'the secret holds a control character' });
    // D134: only spaces or tabs is refused as an empty value is, with the same message.
    for (const blank of ['', '   ', '\t', ' \t ']) {
      expect(await set('cred-alpha-dv-dev', 'DATAVIEW_PASSWORD', blank)).toMatchObject({ status: 422, code: 'invalid_secret', message: 'the secret is empty' });
    }
    c.simulateCredentialStore('unavailable');
    expect(await set('cred-alpha-dv-dev', 'DATAVIEW_PASSWORD')).toMatchObject({ status: 503, code: 'store_unavailable' });
    c.simulateCredentialStore('refuse');
    const failed = await set('cred-alpha-dv-dev', 'DATAVIEW_PASSWORD');
    expect(failed).toMatchObject({ status: 502, code: 'store_failed' });
    expect((failed as Error).message).not.toContain(SECRET);
    const actions = (await c.listTenantAudit(A, { limit: 3 })).items.map((e) => e.action);
    expect(actions.slice(0, 2)).toEqual(['credential_ref.secret.set_failed', 'credential_ref.secret.set']);
    expect(db()).not.toContain(SECRET);
  });

  it('removes a reference unless an active connection uses it; a store that refuses still leaves it removed', async () => {
    const c = make();
    await expect(c.removeCredential(A, 'cred-c-alpha-paper-prod', 'not needed any more')).rejects.toMatchObject({ status: 409, code: 'credential_in_use' });
    c.simulateCredentialStore('refuse');
    const err = await c.removeCredential(A, 'cred-alpha-dv-dev', 'not needed any more').catch((e: unknown) => e);
    expect(err).toMatchObject({
      status: 502,
      code: 'store_failed',
      message: expect.stringMatching(/kept tg\/cred-alpha-dv-dev\/DATAVIEW_PASSWORD, tg\/cred-alpha-dv-dev\/DATAVIEW_USERNAME/),
    });
    const refs = (await c.listCredentials(A, { limit: 200 })).items;
    expect(refs.find((r) => r.id === 'cred-alpha-dv-dev')?.removed_at).toBe(new Date(NOW).toISOString());
    await expect(c.removeCredential(A, 'cred-alpha-dv-dev', 'not needed any more')).rejects.toMatchObject({ status: 409, code: 'credential_removed' });
  });

  it('checks the reference a connection names, as the core does', async () => {
    const c = make();
    const base = { pack_id: 'paperback', name: 'Library-uat', upstream_url: 'paperback.example.test', environment_id: 'env-uat', reason: 'UAT library' };
    const create = (extra: object) => c.createConnection(A, { ...base, ...extra }).catch((e: unknown) => e);
    expect(await create({})).toMatchObject({ status: 422, code: 'credential_required' });
    expect(await create({ credential_ref_id: 'cred-c-alpha-paper-prod' })).toMatchObject({ status: 409, code: 'credential_shared' });
    expect(await create({ credential_ref_id: 'cred-alpha-paper-old' })).toMatchObject({ status: 409, code: 'credential_removed' });
    expect(await create({ credential_ref_id: 'cred-alpha-dv-dev' })).toMatchObject({ status: 422, code: 'credential_not_applicable' });
    expect(await create({ credential_ref_id: 'cred-nope' })).toMatchObject({ status: 422, code: 'unknown_credential' });
    const conn = await c.createConnection(A, { ...base, credential_ref_id: 'cred-alpha-paper-uat-file' });
    expect(conn.credential_ref_id).toBe('cred-alpha-paper-uat-file');
    // A CLI connection takes only host.
    await expect(c.updateConnection(A, 'c-alpha-glab', { credential_ref_id: 'cred-alpha-dv-dev', reason: 'should be refused' })).rejects.toMatchObject({
      code: 'credential_not_applicable',
    });
    // Disabled, the connection still holds its reference: another connection may not take it.
    await c.disableConnection(A, conn.id, 'pausing the UAT connection');
    await expect(c.updateConnection(A, 'c-alpha-paper-sit', { credential_ref_id: 'cred-alpha-paper-uat-file', reason: 'swap the key file' })).rejects.toMatchObject({
      code: 'credential_shared',
    });
  });
});

describe('mock client: the CLI packs, as the core decides', () => {
  const sim = (args: string[]) => make().testPolicy(A, { args });

  it('refuses a missing required flag, and a required bool set to false (missing_argument)', async () => {
    await expect(sim(['m365', 'teams', 'team', 'list'])).resolves.toMatchObject({ decision: 'refused', decision_source: 'grammar', decision_reason: '--joined is required' });
    await expect(sim(['m365', 'teams', 'team', 'list', '--joined=false'])).resolves.toMatchObject({
      decision: 'refused',
      decision_reason: '--joined is required and must be true',
    });
    const r = await sim(['m365', 'teams', 'message', 'list', '--teamId', '0f1e2d3c-4b5a-4968-8778-695a4b3c2d1e', '--channelId', '19:a1b2c3d4e5f6@thread.tacv2']);
    expect(r).toMatchObject({ decision: 'refused', decision_reason: '--since is required' });
  });

  it('refuses a value starting with @ where the backend reads it as a file (rd, m365), without quoting it', async () => {
    const r = await sim(['rd', 'jobs', 'list', '--project', '@secrets.txt']);
    expect(r).toMatchObject({ decision: 'refused', decision_reason: '--project: the value starts with @, which this backend reads as the name of a local file' });
    expect(r.decision_reason).not.toContain('secrets');
    // gcx has no such rule: the value goes on to the whitelist.
    expect((await sim(['gcx', 'datasources', 'get', '@x'])).decision_source).not.toBe('grammar');
  });

  it('matches a Teams channel id exactly as a secondary key inside its team', async () => {
    const c = make();
    const team = '0f1e2d3c-4b5a-4968-8778-695a4b3c2d1e';
    const ch = '19:a1b2c3d4e5f6@thread.tacv2';
    const owner = { kind: 'tenant' as const, tenantId: A };
    await c.setCommandEnabled(A, 'm365', 'teams channel get', { enabled: true });
    await c.addRule(owner, { effect: 'allow', subject_kind: 'tenant', subject_id: A, pack_id: 'm365', command_pattern: 'teams *', reason: 'Teams reads for the rota' });
    await c.addWhitelistEntry(owner, { subject_kind: 'tenant', subject_id: A, pack_id: 'm365', target_kind: TEAM, pattern: team, reason: 'The on-call team' });
    const detail = await c.addWhitelistEntry(owner, { subject_kind: 'tenant', subject_id: A, pack_id: 'm365', target_kind: CHANNEL, pattern: ch, parent_target: team, reason: 'Its incident channel' });
    const entry = detail.whitelist.find((w) => w.pattern === ch)!;
    expect(entry).toMatchObject({ parent_target: team, level: 'secondary' });
    const get = (id: string) => c.testPolicy(A, { args: ['m365', 'teams', 'channel', 'get', '--teamId', team, '--id', id] });
    expect(await get(ch)).toMatchObject({ decision: 'allow', target_kind: 'team', target: team, secondary_target_kind: 'channel', secondary_target: ch, secondary_whitelist_entry_id: entry.id });
    // Another channel of the team, or the same id from older Teams, is not listed.
    expect(await get('19:a1b2c3d4e5f6@thread.skype')).toMatchObject({ decision: 'deny', decision_source: 'whitelist' });
  });
});
