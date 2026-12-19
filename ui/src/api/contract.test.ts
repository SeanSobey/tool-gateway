// @vitest-environment node
//
// Checks the HTTP client and the sign-in exchange against the contract, api/openapi.yaml:
// every request they send is an operation in the contract, with only the query parameters
// that operation lists, and every request says `referrerPolicy: 'same-origin'` (with
// `no-referrer` a same-origin POST, PUT or PATCH carries `Origin: null`, which the core
// refuses). The types themselves are guarded by `pnpm gen:api --check`, which `pnpm test`
// runs before vitest.
//
// The YAML is read with a small reader for the style api/openapi.yaml is written in
// (block mappings, flow lists on one line).

import { describe, expect, it } from 'vitest';
import { HttpApiClient } from './http';
import { createHttpSession } from './session';
import openapiText from '../../../api/openapi.yaml?raw';

const YAML: string[] = openapiText.split(/\r?\n/);

const indentOf = (l: string) => l.length - l.trimStart().length;

/** Lines from `start + 1` while they are blank or indented deeper than `indent`. */
function blockAfter(lines: string[], start: number, indent: number): { lines: string[]; end: number } {
  let i = start + 1;
  while (i < lines.length && (lines[i]!.trim() === '' || indentOf(lines[i]!) > indent)) i++;
  return { lines: lines.slice(start + 1, i), end: i };
}


// ---- operations ----------------------------------------------------------------------

interface Operation {
  method: string;
  template: string;
  re: RegExp;
  query: Set<string>;
}

function yamlOperations(): Operation[] {
  const params = new Map<string, { name: string; in: string }>();
  const pStart = YAML.findIndex((l) => l === '  parameters:');
  const pBlock = blockAfter(YAML, pStart, 2).lines;
  for (let i = 0; i < pBlock.length; i++) {
    const m = /^ {4}([A-Za-z]+):\s*$/.exec(pBlock[i]!);
    if (!m) continue;
    const b = blockAfter(pBlock, i, 4).lines.join('\n');
    params.set(m[1]!, { name: /name: ([\w-]+)/.exec(b)![1]!, in: /in: (\w+)/.exec(b)![1]! });
  }
  const ops: Operation[] = [];
  const start = YAML.findIndex((l) => l === 'paths:');
  const { lines } = blockAfter(YAML, start, 0);
  for (let i = 0; i < lines.length; i++) {
    const pm = /^ {2}(\/\S*):\s*$/.exec(lines[i]!);
    if (!pm) continue;
    const template = pm[1]!;
    const pathBlock = blockAfter(lines, i, 2).lines;
    for (let k = 0; k < pathBlock.length; k++) {
      const mm = /^ {4}(get|post|put|patch|delete):\s*$/.exec(pathBlock[k]!);
      if (!mm) continue;
      const body = blockAfter(pathBlock, k, 4).lines.join('\n');
      const query = new Set<string>();
      for (const r of body.matchAll(/\$ref: '#\/components\/parameters\/(\w+)'/g)) {
        const p = params.get(r[1]!);
        if (p?.in === 'query') query.add(p.name);
      }
      for (const r of body.matchAll(/- name: (\w+)\n\s+in: query/g)) query.add(r[1]!);
      ops.push({ method: mm[1]!.toUpperCase(), template, re: new RegExp(`^${template.replace(/\{[a-z_]+\}/g, '[^/]+')}$`), query });
    }
  }
  return ops;
}

describe('the HTTP client against the contract’s operations', () => {
  it('sends only requests the contract describes', async () => {
    const ops = yamlOperations();
    expect(ops.length).toBeGreaterThan(40);
    const sent: { method: string; path: string; query: string[]; referrerPolicy: RequestInit['referrerPolicy'] }[] = [];
    const fakeFetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = new URL(String(input), 'http://127.0.0.1:1');
      sent.push({
        method: init?.method ?? 'GET',
        path: url.pathname.replace(/^\/api\/v1/, ''),
        query: [...url.searchParams.keys()],
        referrerPolicy: init?.referrerPolicy,
      });
      // Also a valid sign-in answer, for the exchange.
      return new Response(JSON.stringify({ items: [], next_cursor: null, token: 'tok-not-real', expires_at: '2026-11-29T20:00:00Z' }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }) as typeof fetch;
    // The sign-in exchange goes through the session, not the client.
    const session = createHttpSession({ baseUrl: '/api/v1', fetch: fakeFetch });
    const c = new HttpApiClient({ baseUrl: '/api/v1', session: { getToken: () => null, unauthorized: () => {} }, fetch: fakeFetch });
    const T = 't-1';
    const tenant = { kind: 'tenant', tenantId: T } as const;
    const platform = { kind: 'platform' } as const;
    const page = { cursor: 'c1', limit: 10 };
    const calls: Promise<unknown>[] = [
      c.getMe(),
      c.setDefaultTenant({ tenant: T }),
      c.setDefaultProfile({ profile: '' }),
      c.listTenants(page),
      c.listPeople(T, page),
      c.addMember(T, { external_id: 'jamie.example', reason: 'joining the team' }),
      session.signIn('code-not-real'),
      c.setMemberRole(T, 'p-1', { role: 'admin', reason: 'leads the team now' }),
      c.removeMember(T, 'p-1', 'left the team now'),
      c.getDashboard(T),
      c.listCommands(T, { ...page, pack_id: 'glab', review_state: 'new' }),
      c.setCommandEnabled(T, 'glab', 'mr list', { enabled: true, reason: 'needed for triage' }),
      c.markCommandReviewed('cmd-1', 'checked the flags'),
      c.listExecutions(T, {
        ...page,
        started_after: '2026-11-28T00:00:00Z',
        started_before: '2026-11-29T00:00:00Z',
        pack_id: 'glab',
        command_path: 'mr list',
        decision: 'deny',
        status: 'not_run',
        person_id: 'p-1',
        target: 'group',
      }),
      c.getExecution(T, 'ex-1'),
      c.listIntegrations(T, page),
      c.listConnections(T, page),
      c.createConnection(T, { pack_id: 'glab', name: 'GitLab', upstream_url: 'gitlab.example.test', reason: 'first connection' }),
      c.updateConnection(T, 'c-1', { name: 'GitLab-2', reason: 'renamed for clarity' }),
      c.disableConnection(T, 'c-1', 'not used any more'),
      c.createConnection(T, { pack_id: 'paperback', name: 'Library', upstream_url: 'paperback.example.test', credential_ref_id: 'cred-1', reason: 'MCP connection' }),
      c.updateConnection(T, 'c-1', { credential_ref_id: 'cred-2', reason: 'a new reference' }),
      c.listCredentials(T, page),
      c.createCredential(T, { provider: 'env_file', file: 'C:\\tg\\env-files\\paperback.env', variables: ['DEMO_API_KEY'], reason: 'Library key file' }),
      c.setCredentialSecret(T, 'cred-1', 'DEMO_API_KEY', { value: 'not-a-real-secret', reason: 'first key set' }),
      c.removeCredential(T, 'cred-1', 'replaced by a new one'),
      c.getOnboardingStatus(T, { pack_id: 'gcx', environment: 'uat' }),
      c.planOnboarding(T, { pack_id: 'gcx', environment: 'uat', host: 'grafana.example.test', choice: 0 }),
      c.applyOnboarding(T, { pack_id: 'gcx', environment: 'uat', host: 'grafana.example.test', via: 'ui', reason: 'set up Grafana for uat' }),
      c.rotateOnboarding(T, { pack_id: 'gcx', environment: 'uat', reason: 'the token was replaced' }),
      c.listOnboardingTargets(T, { pack_id: 'gcx', environment: 'uat', kind: 'datasource' }),
      c.verifyOnboarding(T, { pack_id: 'gcx', environment: 'uat' }),
      c.listTenantAudit(T, page),
      c.listAllAudit(page),
      c.verifyAudit(),
      c.syncTools({ dry_run: true }),
      c.syncTools({ reason: 'install the reviewed versions' }),
      c.testPolicy(T, { args: ['glab', 'mr', 'list'], scope: 'scp-1' }),
      c.createScope(T, { commands: [{ pack: 'glab', command_pattern: 'mr view' }] }),
      c.listScopes(T, page),
      c.getScope(T, 'scp-1'),
      c.revokeScope(T, 'scp-1', 'subagent finished'),
      c.revokeSession(T, 'ses-1'),
      c.listEnvironments(),
      c.listEnvironments({ status: 'active' }),
      c.createEnvironment({ label: 'UAT', description: 'user acceptance', is_production: false, reason: 'the team tests here' }),
      c.labelEnvironment('e7k2q9m4xa', { label: 'Staging', reason: 'renamed by the team' }),
      c.describeEnvironment('e7k2q9m4xa', { description: '', reason: 'description cleared' }),
      c.setEnvironmentProduction('e7k2q9m4xa', { is_production: true, reason: 'customers use it now' }),
      c.moveEnvironment('e7k2q9m4xa', { position: 1, reason: 'first in the list' }),
      c.retireEnvironment('e7k2q9m4xa', 'not used any more'),
    ];
    for (const owner of [tenant, platform]) {
      calls.push(
        c.getPolicy(owner),
        c.listPolicyVersions(owner, page),
        c.getPolicyVersion(owner, 2),
        c.addRule(owner, { effect: 'allow', pack_id: 'glab', command_pattern: 'mr *', reason: 'merge requests' }),
        c.removeRule(owner, 'r-1', 'not needed any more'),
        c.addWhitelistEntry(owner, { pack_id: 'glab', target_kind: 'repository', pattern: 'group/*', reason: 'team repositories' }),
        c.removeWhitelistEntry(owner, 'w-1', 'not needed any more'),
        c.rollbackPolicy(owner, { version: 1, reason: 'back to the first' }),
        c.listProfiles(owner, page),
        c.getProfile(owner, 'prof-1'),
        c.createProfile(owner, { name: 'bug-analysis', reason: 'for bug triage' }),
        c.disableProfile(owner, 'prof-1', 'replaced by another'),
      );
    }
    await Promise.all(calls);
    expect(sent).toHaveLength(calls.length);

    const problems: string[] = [];
    const used = new Set<string>();
    for (const s of sent) {
      if (s.referrerPolicy !== 'same-origin') problems.push(`${s.method} ${s.path} has referrerPolicy ${String(s.referrerPolicy)}, not same-origin`);
      const op = ops.find((o) => o.method === s.method && o.re.test(s.path));
      if (!op) {
        problems.push(`${s.method} ${s.path} is not in the contract`);
        continue;
      }
      used.add(`${op.method} ${op.template}`);
      for (const q of s.query) if (!op.query.has(q)) problems.push(`${s.method} ${op.template} has no query parameter ${q}`);
    }
    expect(problems).toEqual([]);
    // Everything the contract offers except tenant administration (createTenant, getTenant,
    // listPolicies, getConnection), which no screen needs, and the caller's own reads under
    // /me (D58), which serve agents through `tg` and `tg mcp`; the admin UI reads the same data
    // through the admin routes. The team policy bundle routes serve `tg admin policy` until the
    // UI's import dialog (D79). The OpenTelemetry export's status serves
    // `tg admin export status`; it has no UI page (D103 to D110). The approval routes (D153)
    // serve `tg approvals` and `tg approve` until the UI's approvals list.
    const unused = ops.map((o) => `${o.method} ${o.template}`).filter((k) => !used.has(k));
    expect(unused.sort()).toEqual([
      'GET /policies', 'GET /tenants/{tenant_id}', 'GET /tenants/{tenant_id}/connections/{connection_id}', 'POST /tenants',
      'GET /me/caller', 'GET /me/catalog', 'GET /me/catalog/{pack_id}/{command_path}', 'GET /me/executions',
      'GET /me/policy', 'GET /me/scopes', 'POST /me/simulate',
      'GET /tenants/{tenant_id}/policy/export', 'POST /tenants/{tenant_id}/policy/import', 'POST /tenants/{tenant_id}/policy/import-plan',
      'GET /platform/export/status',
      'GET /me/approvals', 'GET /me/approvals/{approval_id}', 'POST /me/approvals/{approval_id}/approve', 'POST /me/approvals/{approval_id}/reject',
    ].sort());
  });
});


describe('a secret through the HTTP client', () => {
  it('goes in the body of one PUT, never in the address, and an error carries only the server’s words', async () => {
    const SECRET = 'invented-value-7Qx2';
    const seen: { url: string; method: string; body: string | null; headers: string }[] = [];
    const fakeFetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      seen.push({ url: String(input), method: init?.method ?? 'GET', body: typeof init?.body === 'string' ? init.body : null, headers: JSON.stringify(init?.headers ?? {}) });
      return new Response(JSON.stringify({ error: { code: 'store_failed', message: 'the credential store refused the secret (recorded as credential_ref.secret.set_failed): writing the Credential Manager: Access is denied' } }), {
        status: 502,
        headers: { 'Content-Type': 'application/json' },
      });
    }) as typeof fetch;
    const c = new HttpApiClient({ baseUrl: '/api/v1', session: { getToken: () => null, unauthorized: () => {} }, fetch: fakeFetch });
    const err = await c.setCredentialSecret('t-1', 'cred-1', 'DEMO_API_KEY', { value: SECRET, reason: 'first key set' }).catch((e: unknown) => e);
    expect(seen).toHaveLength(1);
    expect(seen[0]!.method).toBe('PUT');
    expect(seen[0]!.url).toBe('/api/v1/tenants/t-1/credentials/cred-1/secrets/DEMO_API_KEY');
    expect(seen[0]!.headers).not.toContain(SECRET);
    expect(JSON.parse(seen[0]!.body!)).toEqual({ value: SECRET, reason: 'first key set' });
    expect(err).toMatchObject({ status: 502, code: 'store_failed' });
    expect(JSON.stringify(err)).not.toContain(SECRET);
    expect((err as Error).message).not.toContain(SECRET);
  });
});
