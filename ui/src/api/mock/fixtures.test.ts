// @vitest-environment node
//
// The mock's history is built from the time it is made: busy daytime hours and quiet nights
// give different calls. The screen tests open particular kinds of call, so these must exist
// whatever the hour. Only Date is faked here; timers stay real.
import { afterEach, describe, expect, it, vi } from 'vitest';
import { readAll } from '../client';
import type { Execution } from '../types';
import { CREDENTIAL_IDS, MOCK_ENV_FILE_DIRS, SITE, TENANT_IDS } from './fixtures';
import { MockApiClient } from './mockClient';

const A = TENANT_IDS.alpha;
// 06:30: without the pinned calls, the random history had no triage-scope call then.
const TIMES = ['00:30', '03:00', '06:30', '09:45', '12:00', '20:59', '23:30'];

afterEach(() => {
  vi.useRealTimers();
});

describe.each(TIMES)('the mock history made at %s UTC', (hhmm) => {
  async function history() {
    vi.useFakeTimers({ toFake: ['Date'] });
    vi.setSystemTime(new Date(`2026-11-30T${hhmm}:00Z`));
    // As the screen tests make it: the default clock, now faked.
    const c = new MockApiClient({ latency: [0, 0], liveTraffic: false });
    const all = await readAll((cursor) => c.listExecutions(A, { cursor, limit: 200 }));
    return { c, all };
  }

  it('has a call under the triage scope and one under a rule’s limits (scopes.test.tsx)', async () => {
    const { all } = await history();
    expect(all.some((e) => e.scope_id === 'scp-alex-triage')).toBe(true);
    const limited = all.find((e) => e.effective_limits);
    expect(limited?.effective_limits?.timeout_seconds).toBe(30);
    expect(limited?.effective_limits?.rates).toContainEqual(expect.objectContaining({ calls: 60, window_seconds: 60 }));
  });

  it('has a two-target call whose site, inner target and entry all differ (targets.test.tsx)', async () => {
    const { c, all } = await history();
    const twoTargets = all.filter((e) => e.pack_id === 'twg' && e.target === SITE && e.secondary_target && e.secondary_whitelist_entry_id);
    let distinct = false;
    for (const e of twoTargets) {
      const d = await c.getExecution(A, e.id);
      if (d.secondary_whitelist_entry && d.secondary_whitelist_entry.pattern !== e.secondary_target && e.secondary_target !== SITE) distinct = true;
    }
    expect(distinct).toBe(true);
  });

  it('has the rows the history screens look for (targets.test.tsx, screens.test.tsx)', async () => {
    const { c, all } = await history();
    const twg = (pred: (e: Execution) => boolean) => all.some((e) => e.pack_id === 'twg' && !!e.command_path && pred(e));
    expect(twg((e) => !!e.secondary_target)).toBe(true);
    expect(twg((e) => !!e.secondary_target_kind && !e.secondary_target)).toBe(true);
    expect(all.some((e) => e.pack_id === 'glab' && !!e.target && !!e.command_path)).toBe(true);
    expect(all.some((e) => e.secondary_target === 'ENG' && e.target === SITE)).toBe(true);
    expect(all.some((e) => e.pack_id === 'glab' && e.command_path === 'mr list' && e.decision === 'allow')).toBe(true);
    // A first page of 20 and an older page, with refused calls among them.
    expect(all.length).toBeGreaterThan(20);
    expect(all.some((e) => e.decision === 'refused')).toBe(true);
    // Pat Example's tenant stays empty, for the empty states.
    expect((await c.listExecutions(TENANT_IDS.pat)).items).toHaveLength(0);
  });

  it('has the credential references and MCP connections the credential screens use (credentials.test.tsx)', async () => {
    const { c } = await history();
    const refs = (await c.listCredentials(A, { limit: 200 })).items;
    const ref = (id: string) => refs.find((r) => r.id === id);
    expect(ref(CREDENTIAL_IDS.dvDev)).toMatchObject({ provider: 'os_store', rotated_at: null, removed_at: null, variables: ['DATAVIEW_PASSWORD', 'DATAVIEW_USERNAME'] });
    expect(ref(CREDENTIAL_IDS.paperUatFile)).toMatchObject({ provider: 'env_file', removed_at: null, variables: ['DEMO_API_KEY'] });
    expect(ref(CREDENTIAL_IDS.paperOld)?.removed_at).not.toBeNull();
    expect(ref('cred-c-alpha-paper-prod')).toMatchObject({ provider: 'os_store', removed_at: null });
    expect(ref('cred-c-alpha-paper-sit')).toMatchObject({ provider: 'env_file', locator: `${MOCK_ENV_FILE_DIRS[0]}\\paperback-sit.env` });
    expect(refs.filter((r) => r.provider === 'host')).toHaveLength(6);
    const conns = (await c.listConnections(A, { limit: 200 })).items;
    expect(conns.find((x) => x.id === 'c-alpha-paper-sit')).toMatchObject({ status: 'active', credential_ref_id: 'cred-c-alpha-paper-sit' });
    expect(conns.find((x) => x.id === 'c-alpha-paper-prod')).toMatchObject({ status: 'active', credential_ref_id: 'cred-c-alpha-paper-prod' });
    // One reference per connection.
    const used = conns.map((x) => x.credential_ref_id);
    expect(new Set(used).size).toBe(used.length);
    // No active connection for Library in uat, so one can be added there.
    expect(conns.some((x) => x.pack_id === 'paperback' && x.environment_id === 'env-uat')).toBe(false);
  });

  it('has the CLI packs’ references, connections and versions (clipacks.test.tsx)', async () => {
    const { c } = await history();
    const refs = (await c.listCredentials(A, { limit: 200 })).items;
    expect(refs.find((r) => r.id === CREDENTIAL_IDS.grafanaDevFile)).toMatchObject({ provider: 'env_file', removed_at: null, variables: ['GRAFANA_PASSWORD', 'GRAFANA_USER'] });
    expect(refs.find((r) => r.id === 'cred-c-alpha-gcx-uat')).toMatchObject({ provider: 'os_store', variables: ['GRAFANA_PASSWORD', 'GRAFANA_USER'] });
    const conns = (await c.listConnections(A, { limit: 200 })).items;
    // The env file reference is free, and gcx has no dev connection yet; rd has none at all.
    expect(conns.some((x) => x.credential_ref_id === CREDENTIAL_IDS.grafanaDevFile)).toBe(false);
    expect(conns.some((x) => x.pack_id === 'gcx' && x.environment_id === 'env-dev')).toBe(false);
    expect(conns.some((x) => x.pack_id === 'rd')).toBe(false);
    // m365 keeps the developer's own sign-in.
    expect(conns.find((x) => x.name === 'Teams')).toMatchObject({ pack_id: 'm365', credential_ref_id: 'cred-c-alpha-teams' });
    expect(refs.find((r) => r.id === 'cred-c-alpha-teams')?.provider).toBe('host');
    const integrations = (await c.listIntegrations(A, { limit: 200 })).items;
    const rd = integrations.find((i) => i.pack.id === 'rd')!;
    expect(rd.backend_versions.map((b) => [b.id, b.origin, b.status])).toEqual([['bv-rd-221-host', 'host', 'installed']]);
  });
});
