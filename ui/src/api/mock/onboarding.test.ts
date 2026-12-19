// @vitest-environment node
//
// Guided onboarding in the mock client's routes, for the "Add connection" page: the same steps,
// states and codes as internal/admin/onboarding.go, idempotent reruns, and no secret anywhere
// but the one secret PUT's body. Every value here is invented.
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { ApiError } from '../client';
import type { OnboardingResult } from '../types';
import { TENANT_IDS } from './fixtures';
import { MockApiClient } from './mockClient';
import { MOCK_ONBOARDING } from './onboarding';

const NOW = Date.parse('2026-11-28T12:00:00Z');
const make = (actorId?: string) => new MockApiClient({ latency: [0, 0], now: () => NOW, liveTraffic: false, ...(actorId ? { actorId } : {}) });
const A = TENANT_IDS.alpha;
const B = TENANT_IDS.bravo;
const REASON = 'Set up Rundeck for dev';
const states = (r: { steps: { id: string; state: string }[] }) => Object.fromEntries(r.steps.map((s) => [s.id, s.state]));
const db = (c: MockApiClient) => JSON.stringify((c as unknown as { db: unknown }).db);
const err = (p: Promise<unknown>) => p.then(() => null, (e: unknown) => e as ApiError);

describe('mock onboarding: plan and apply', () => {
  it('asks for an environment for a pack with environments, and apply refuses without one', async () => {
    const c = make();
    const plan = await c.planOnboarding(A, { pack_id: 'rd', host: 'rundeck.example.test' });
    expect(plan.environment_id).toBeNull();
    expect(states(plan)).toMatchObject({ connection: 'needs_input', rule: 'needs_input', whitelist: 'needs_input' });
    expect(plan.steps.find((s) => s.id === 'rule')!.detail).toMatch(/give environment, one of dev, prod, sit, uat/);
    expect(await err(c.applyOnboarding(A, { pack_id: 'rd', host: 'rundeck.example.test', via: 'ui', reason: REASON }))).toMatchObject({ status: 422, code: 'environment_required' });
    expect(await err(c.planOnboarding(A, { pack_id: 'glab', environment: 'dev' }))).toMatchObject({ status: 422, code: 'environment_not_applicable' });
    expect(await err(c.planOnboarding(A, { pack_id: 'dataview' }))).toMatchObject({ status: 422, code: 'no_onboarding' });
  });

  it('sets a pack up step by step, and a rerun changes nothing that is there', async () => {
    const c = make();
    const plan = await c.planOnboarding(A, { pack_id: 'rd', environment: 'dev', host: 'rundeck.example.test' });
    expect(plan).toMatchObject({ available: true, mode: 'local', connection_id: null, help: { link: 'https://rundeck.example.test/user/profile' } });
    expect(plan.providers).toEqual([
      { provider: 'os_store', default: true },
      { provider: 'env_file', default: false },
    ]);
    expect(states(plan)).toEqual({ credential: 'create', connection: 'create', review: 'exists', enable: 'create', rule: 'create', whitelist: 'not_needed', verify: 'create' });
    const versions = async () => (await c.listPolicyVersions({ kind: 'tenant', tenantId: A })).items.length;
    const before = await versions();

    const first = await c.applyOnboarding(A, { pack_id: 'rd', environment: 'dev', host: 'rundeck.example.test', via: 'ui', reason: REASON });
    expect(first.outcome).toBe('complete');
    expect(states(first)).toMatchObject({ credential: 'created', connection: 'created', enable: 'created', rule: 'created' });
    expect(first.secrets_needed).toEqual(['RD_TOKEN']);
    expect(first.policy_version_number).not.toBeNull();
    expect(await versions()).toBe(before + 1);

    const again = await c.applyOnboarding(A, { pack_id: 'rd', environment: 'dev', host: 'rundeck.example.test', via: 'ui', reason: REASON });
    expect(states(again)).toMatchObject({ credential: 'exists', connection: 'exists', review: 'exists', enable: 'exists', rule: 'exists' });
    expect(again.connection_id).toBe(first.connection_id);
    expect(again.credential_ref_id).toBe(first.credential_ref_id);
    expect(again.policy_version_number).toBeNull();
    expect(await versions()).toBe(before + 1);
    // Still asks for the secret until one is set.
    expect(again.secrets_needed).toEqual(['RD_TOKEN']);
    // What to do next, in plain words for a person: no API path (as the core says it).
    expect(first.next).toBe('Set the secret RD_TOKEN; then check that the connection works');
    expect((await c.getOnboardingStatus(A, { pack_id: 'rd', environment: 'dev' })).items[0]!.next_step).toBe(
      'Set the secret RD_TOKEN (tg connect rd --env dev, or Add connection in the admin UI)',
    );
    // The pack's own example host, for the host field.
    expect(plan.host_example).toBe('rundeck.example.test');

    // A host other than the connection's is refused, and nothing is written.
    expect(await err(c.applyOnboarding(A, { pack_id: 'rd', environment: 'dev', host: 'other.example.test', via: 'ui', reason: REASON }))).toMatchObject({ code: 'host_differs' });
    const audit = (await c.listTenantAudit(A, { limit: 1 })).items[0]!;
    expect(audit).toMatchObject({ action: 'onboarding.apply', after: expect.objectContaining({ via: 'ui', host_import_used: { value: false, client_asserted: true } }) });
  });

  it('records the secret PUT as rotated_at and an expiry only, then verifies and is connected', async () => {
    const c = make();
    const SECRET = 'invented-token-Zq81';
    const r = await c.applyOnboarding(A, { pack_id: 'rd', environment: 'dev', host: 'rundeck.example.test', via: 'ui', reason: REASON });
    expect((await c.getOnboardingStatus(A, { pack_id: 'rd', environment: 'dev' })).items[0]).toMatchObject({ state: 'secret_missing' });
    expect(await err(c.setCredentialSecret(A, r.credential_ref_id!, 'RD_TOKEN', { value: SECRET, reason: REASON, expires_at: '2026-11-28' }))).toMatchObject({ code: 'invalid_expiry' });
    const ref = await c.setCredentialSecret(A, r.credential_ref_id!, 'RD_TOKEN', { value: SECRET, reason: REASON, expires_at: '2026-12-05' });
    expect(ref).toMatchObject({ rotated_at: new Date(NOW).toISOString(), expires_at: '2026-12-05T00:00:00.000Z' });
    expect(db(c)).not.toContain(SECRET);
    const st = (await c.getOnboardingStatus(A, { pack_id: 'rd', environment: 'dev' })).items[0]!;
    expect(st).toMatchObject({ state: 'not_verified', expiry_state: 'expiring', secret_age_days: 0 });
    const v = await c.verifyOnboarding(A, { pack_id: 'rd', environment: 'dev' });
    expect(v).toMatchObject({ outcome: 'healthy', decision: 'allow', exit_code: 0, health: 'healthy' });
    expect(v.execution_id).not.toBeNull();
    expect(await c.getExecution(A, v.execution_id!)).toMatchObject({ pack_id: 'rd', command_path: 'projects list', status: 'ok' });
    expect((await c.getOnboardingStatus(A, { pack_id: 'rd', environment: 'dev' })).items[0]).toMatchObject({ state: 'connected' });
    c.simulateOnboardingRun('rd', 'failing');
    expect(await c.verifyOnboarding(A, { pack_id: 'rd', environment: 'dev' })).toMatchObject({ outcome: 'failing', exit_code: 1, health: 'failing' });
  });

  it('says verify was refused by configuration, with the deciding source, and the backend was not asked', async () => {
    const c = make();
    await c.applyOnboarding(A, { pack_id: 'rd', environment: 'dev', host: 'rundeck.example.test', via: 'ui', reason: REASON, reads: ['jobs list'] });
    const v = await c.verifyOnboarding(A, { pack_id: 'rd', environment: 'dev' });
    expect(v).toMatchObject({ outcome: 'configuration_gap', decision: 'deny', decision_source: 'command_setting', backend_ms: 0, health: 'not_checked' });
    expect(v.messages.join(' ')).toMatch(/not enabled/);
  });

  it('stops at the first failed step, skips the rest, and recovers on a rerun', async () => {
    const c = make();
    const bad = await c.applyOnboarding(A, { pack_id: 'rd', environment: 'dev', host: 'rundeck.example.test', name: 'GitLab', via: 'ui', reason: REASON });
    expect(bad.outcome).toBe('failed');
    expect(states(bad)).toEqual({ credential: 'skipped', connection: 'failed', review: 'skipped', enable: 'skipped', rule: 'skipped', whitelist: 'skipped' });
    expect(bad.steps.find((s) => s.id === 'connection')!.error_code).toBe('name_taken');
    expect(bad.connection_id).toBeNull();
    expect((await c.listCredentials(A, { limit: 200 })).items.filter((r) => r.provider === 'os_store' && r.variables.includes('RD_TOKEN'))).toEqual([]);
    const good = await c.applyOnboarding(A, { pack_id: 'rd', environment: 'dev', host: 'rundeck.example.test', via: 'ui', reason: REASON });
    expect(good.outcome).toBe('complete');
    expect(states(good)).toMatchObject({ credential: 'created', connection: 'created' });
  });

  it('takes the host login for a CLI pack in local mode, and no reference', async () => {
    const c = make();
    const plan = await c.planOnboarding(B, { pack_id: 'twg', host: 'jira.example.test' });
    expect(plan.providers).toEqual([]);
    expect(plan.variables).toEqual([]);
    expect(states(plan)).toMatchObject({ credential: 'not_needed', connection: 'create' });
    const r = await c.applyOnboarding(B, { pack_id: 'twg', host: 'jira.example.test', via: 'ui', reason: 'Jira for team Bravo' });
    expect(r.secrets_needed).toEqual([]);
    expect(states(r)).toMatchObject({ credential: 'not_needed', connection: 'created' });
    expect(await err(c.rotateOnboarding(B, { pack_id: 'twg', reason: 'a new token please' }))).toMatchObject({ status: 409, code: 'nothing_to_rotate' });
  });

  it('blocks review for a tenant administrator who is not a platform administrator', async () => {
    const c = make('p-riley');
    c.markCommandChanged('rd', 'jobs list');
    const plan = await c.planOnboarding(B, { pack_id: 'rd', environment: 'dev', host: 'rundeck.example.test' });
    expect(plan.reads.find((r) => r.path === 'jobs list')!.state).toBe('needs_review');
    expect(plan.steps.find((s) => s.id === 'review')).toMatchObject({ state: 'blocked', error_code: 'needs_platform_admin' });
    const r = await c.applyOnboarding(B, { pack_id: 'rd', environment: 'dev', host: 'rundeck.example.test', via: 'ui', reason: REASON });
    expect(r.outcome).toBe('incomplete');
    expect(states(r)).toMatchObject({ review: 'blocked', enable: 'blocked', rule: 'created' });
    expect(await err(make('p-sam').planOnboarding(A, { pack_id: 'rd' }))).toMatchObject({ status: 403, code: 'forbidden' });
  });
});

describe('mock onboarding: choices, targets and modes', () => {
  it('needs a credential set for gcx, and refuses another set once a reference exists', async () => {
    const c = make();
    const plan = await c.planOnboarding(A, { pack_id: 'gcx', environment: 'dev', host: 'grafana.example.test' });
    expect(plan.choices.map((x) => x.label)).toEqual(['Grafana user name and password (basic auth)', 'Grafana service-account token']);
    expect(states(plan).credential).toBe('needs_input');
    expect(await err(c.applyOnboarding(A, { pack_id: 'gcx', environment: 'dev', host: 'grafana.example.test', via: 'ui', reason: REASON }))).toMatchObject({ code: 'missing_field' });
    const r = await c.applyOnboarding(A, { pack_id: 'gcx', environment: 'dev', host: 'grafana.example.test', choice: 1, via: 'ui', reason: REASON });
    expect(r.secrets_needed).toEqual(['GRAFANA_TOKEN']);
    expect(await err(c.applyOnboarding(A, { pack_id: 'gcx', environment: 'dev', choice: 0, via: 'ui', reason: REASON }))).toMatchObject({ status: 409, code: 'choice_differs' });
    expect((await c.planOnboarding(A, { pack_id: 'gcx', environment: 'dev' })).choice).toBe(1);
  });

  it('lists target choices as pairs, none picked, and writes the picks in one version', async () => {
    const c = make();
    await c.applyOnboarding(A, { pack_id: 'paperback', environment: 'dev', host: 'paperback-dev.example.test', via: 'ui', reason: REASON });
    const t = await c.listOnboardingTargets(A, { pack_id: 'paperback', environment: 'dev', kind: 'project' });
    expect(t).toMatchObject({ outcome: 'listed', truncated: false, skipped: 0 });
    expect(t.choices).toEqual([
      { value: 'shelf-1', label: 'Fiction' },
      { value: 'shelf-2', label: 'Reference' },
    ]);
    expect(await err(c.listOnboardingTargets(A, { pack_id: 'paperback', environment: 'dev', kind: 'org' }))).toMatchObject({ code: 'not_listable' });
    expect(await err(c.applyOnboarding(A, { pack_id: 'paperback', environment: 'dev', targets: [{ kind: 'project', pattern: '*' }], via: 'ui', reason: REASON }))).toMatchObject({ code: 'invalid_pattern' });
    const r: OnboardingResult = await c.applyOnboarding(A, { pack_id: 'paperback', environment: 'dev', targets: [{ kind: 'project', pattern: 'shelf-1' }], via: 'ui', reason: REASON });
    expect(states(r)).toMatchObject({ rule: 'exists', whitelist: 'created' });
    const plan = await c.planOnboarding(A, { pack_id: 'paperback', environment: 'dev' });
    expect(plan.target_kinds.find((k) => k.kind === 'project')).toMatchObject({ listable: true, level: 'primary', whitelist_entries: ['shelf-1'] });
  });

  it('names a secondary kind\'s entries as "<pattern> in <parent>", as the core does', async () => {
    const c = make();
    const plan = await c.planOnboarding(A, { pack_id: 'twg', host: 'jira.example.test' });
    const project = plan.target_kinds.find((k) => k.kind === 'project')!;
    expect(project.level).toBe('secondary');
    expect(project.whitelist_entries.length).toBeGreaterThan(0);
    for (const e of project.whitelist_entries) expect(e).toMatch(/^\S+ in \S+$/);
    expect(project.whitelist_entries.some((e) => e.startsWith('PROJ in '))).toBe(true);
  });

  it('in docker mode: every pack takes a volume store reference, and m365 is not available', async () => {
    const c = make();
    c.simulateCoreMode('docker');
    const m365 = await c.planOnboarding(B, { pack_id: 'm365', host: 'graph.example.test' });
    expect(m365).toMatchObject({ available: false, mode: 'docker' });
    expect(m365.unavailable_reason).toMatch(/left out of a core in a container/);
    expect(await err(c.applyOnboarding(B, { pack_id: 'm365', host: 'graph.example.test', via: 'ui', reason: 'Teams for team Bravo' }))).toMatchObject({ code: 'onboarding_unavailable' });
    const twg = await c.planOnboarding(B, { pack_id: 'twg', host: 'jira.example.test' });
    expect(twg.providers).toEqual([{ provider: 'volume_store', default: true }]);
    expect(twg.suggested_expiry_days).toBe(30);
    expect(twg.variables.map((v) => [v.name, v.required])).toEqual([
      ['TWG_TOKEN', true],
      ['TWG_USER', false],
    ]);
    const r = await c.applyOnboarding(B, { pack_id: 'twg', host: 'jira.example.test', via: 'ui', reason: 'Jira for team Bravo' });
    expect(r.secrets_needed).toEqual(['TWG_TOKEN']);
    const ref = await c.setCredentialSecret(B, r.credential_ref_id!, 'TWG_TOKEN', { value: 'invented-token-77', reason: 'Jira for team Bravo' });
    expect(ref.provider).toBe('volume_store');
    const rot = await c.rotateOnboarding(B, { pack_id: 'twg', reason: 'the token was replaced' });
    expect(rot).toMatchObject({ credential_ref_id: r.credential_ref_id, variables: ['TWG_TOKEN'], provider: 'volume_store', suggested_expiry_days: 30 });
    // sf names its host import's data; the browser never runs it.
    const sf = await c.planOnboarding(B, { pack_id: 'sf', environment: 'dev' });
    expect(sf.host_import).toMatchObject({ variable: 'SFDX_AUTH_URL', client_only: true });
  });
});

// D126: a pack whose credential variables are all optional. No shipped pack has one yet, so
// Rundeck's block is given an optional RD_TOKEN for these cases only.
describe('mock onboarding: an optional secret', () => {
  const rd = MOCK_ONBOARDING.rd!;
  beforeEach(() => {
    MOCK_ONBOARDING.rd = { ...rd, credential: { optional: ['RD_TOKEN'] } };
  });
  afterEach(() => {
    MOCK_ONBOARDING.rd = rd;
  });

  it('sets a connection up without it, or with it, as the core does', async () => {
    const c = make();
    const host = 'rundeck.example.test';
    const plan = await c.planOnboarding(A, { pack_id: 'rd', environment: 'dev', host });
    expect(plan.variables.map((v) => [v.name, v.required])).toEqual([['RD_TOKEN', false]]);
    expect(plan.steps.find((s) => s.id === 'credential')).toMatchObject({ state: 'not_needed', detail: 'no credential: RD_TOKEN is optional and not given' });
    expect(plan.providers.length).toBeGreaterThan(0);
    // A provider with no variable would make a reference that supplies nothing.
    expect(await err(c.applyOnboarding(A, { pack_id: 'rd', environment: 'dev', host, provider: 'os_store', via: 'ui', reason: REASON }))).toMatchObject({
      status: 422,
      code: 'invalid_variables',
    });
    const r = await c.applyOnboarding(A, { pack_id: 'rd', environment: 'dev', host, via: 'ui', reason: REASON });
    expect(states(r)).toMatchObject({ credential: 'not_needed', connection: 'created' });
    expect(r.secrets_needed).toEqual([]);
    expect((await c.getOnboardingStatus(A, { pack_id: 'rd', environment: 'dev' })).items[0]!.state).not.toBe('secret_missing');
    const again = await c.applyOnboarding(A, { pack_id: 'rd', environment: 'dev', via: 'ui', reason: REASON });
    expect(again.steps.find((s) => s.id === 'credential')).toMatchObject({ state: 'not_needed', detail: 'no credential: RD_TOKEN is optional and was not given' });
    expect(await err(c.applyOnboarding(A, { pack_id: 'rd', environment: 'dev', variables: ['RD_TOKEN'], via: 'ui', reason: REASON }))).toMatchObject({ code: 'choice_differs' });
    const rot = await err(c.rotateOnboarding(A, { pack_id: 'rd', environment: 'dev', reason: 'replace the token' }));
    expect(rot).toMatchObject({ status: 409, code: 'nothing_to_rotate' });
    expect(rot!.message).toMatch(/set up without a secret \(RD_TOKEN is optional\)/);

    // Named: a reference as for a required one, its secret still to set.
    const sit = await c.applyOnboarding(A, { pack_id: 'rd', environment: 'sit', host, variables: ['RD_TOKEN'], via: 'ui', reason: REASON });
    expect(states(sit)).toMatchObject({ credential: 'created', connection: 'created' });
    expect(sit.secrets_needed).toEqual(['RD_TOKEN']);
    expect((await c.getOnboardingStatus(A, { pack_id: 'rd', environment: 'sit' })).items[0]!.state).toBe('secret_missing');
  });
});
