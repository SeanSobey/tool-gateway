// Screens for scopes and sessions, scopes in the simulator, argument constraints and
// limits. As elsewhere, nothing waits on the clock: mark() counts answered requests.
import { screen, within } from '@testing-library/react';
import { fill, setupUser } from '../test/user';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { readAll } from '../api/client';
import { TENANT_IDS } from '../api/mock/fixtures';
import { MockApiClient } from '../api/mock/mockClient';
import { makeMock, renderApp, warmUp } from '../test/render';

await warmUp();

const A = TENANT_IDS.alpha;
const instant = (actorId?: string) => new MockApiClient({ latency: [0, 0], liveTraffic: false, ...(actorId ? { actorId } : {}) });

describe('scopes and sessions', () => {
  it('lists scopes as a tree with their state and budget', async () => {
    await renderApp('/scopes');
    expect(screen.getByRole('heading', { name: 'Scopes and sessions', level: 1 })).toBeTruthy();
    expect(screen.getByRole('heading', { name: 'Your session' })).toBeTruthy();
    const triage = screen.getByRole('button', { name: 'Show scope scp-alex-triage' }).closest('li')!;
    expect(within(triage).getByText('Active')).toBeTruthy();
    expect(within(triage).getByLabelText('37 of 200 calls used, 163 left')).toBeTruthy();
    const child = screen.getByRole('button', { name: 'Show scope scp-alex-triage-mr' }).closest('li')!;
    expect(within(child).getByText('Budget spent')).toBeTruthy();
    expect(within(child).getByText(/child scope/)).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Show scope scp-sam-weather' }).closest('li')!.textContent).toMatch(/Revoked/);
    expect(screen.getByRole('button', { name: 'Show scope scp-alex-yesterday' }).closest('li')!.textContent).toMatch(/Expired/);
  });

  it('shows a member only their own scopes', async () => {
    await renderApp('/scopes', instant('p-sam'));
    expect(screen.getByRole('button', { name: 'Show scope scp-sam-weather' })).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Show scope scp-alex-triage' })).toBeNull();
  });

  it('shows a scope in full: commands, targets, budget, parent and what is below', async () => {
    const user = setupUser();
    await renderApp('/scopes?scope=scp-alex-triage-mr');
    const panel = screen.getByRole('dialog', { name: 'scp-alex-triage-mr' });
    expect(within(panel).getByText('glab mr view')).toBeTruthy();
    expect(within(panel).getByText('group/project')).toBeTruthy();
    expect(within(panel).getByLabelText('20 of 20 calls used, 0 left')).toBeTruthy();
    await user.click(within(panel).getByRole('button', { name: 'scp-alex-triage' }));
    const parent = screen.getByRole('dialog', { name: 'scp-alex-triage' });
    expect(within(parent).getByRole('button', { name: 'scp-alex-triage-mr' })).toBeTruthy();
    expect(within(parent).getByText(/Not narrowed|group\/\*/)).toBeTruthy();
  });

  it('revokes a scope and, in the same step, every scope below it', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/scopes?scope=scp-alex-triage');
    const panel = screen.getByRole('dialog', { name: 'scp-alex-triage' });
    await user.click(within(panel).getByRole('button', { name: 'Revoke scope and 1 below' }));
    const dialog = screen.getByRole('dialog', { name: 'Revoke scope scp-alex-triage' });
    expect(within(dialog).getByText(/1 scope created from it is revoked too/)).toBeTruthy();
    expect(within(dialog).getByText(/scp-alex-triage-mr/)).toBeTruthy();
    // The reason is optional here (D46b).
    const done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Revoke 2 scopes' }));
    await done(2);
    expect(screen.getByText('Revoked 2 scopes')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Show scope scp-alex-triage-mr' }).closest('li')!.textContent).toMatch(/Revoked/);
  });

  it('revokes the session with its scopes', async () => {
    const user = setupUser();
    const client = makeMock();
    const { mark } = await renderApp('/scopes', client);
    await user.click(screen.getByRole('button', { name: 'Revoke session' }));
    const dialog = screen.getByRole('dialog', { name: 'Revoke your session' });
    expect(within(dialog).getByText(/2 scopes descended from it are revoked too/)).toBeTruthy();
    const done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Revoke session' }));
    await done(2);
    expect(screen.getByText('Session revoked')).toBeTruthy();
    const scopes = await readAll((cursor) => client.listScopes(A, { cursor }));
    expect(scopes.filter((s) => s.session_id === 'ses-alex-1').every((s) => s.status === 'revoked' || s.revoked_at !== null)).toBe(true);
  });
});

describe('creating a scope', () => {
  const calls: unknown[][] = [];
  beforeEach(() => {
    calls.length = 0;
    // Records every storage write and lets it through, so the stores can be read after.
    const real = Storage.prototype.setItem;
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(function (this: Storage, k: string, v: string) {
      calls.push(['setItem', k, v]);
      real.call(this, k, v);
    });
    for (const m of ['log', 'info', 'warn', 'error', 'debug'] as const) vi.spyOn(console, m).mockImplementation((...a: unknown[]) => void calls.push(a));
  });
  afterEach(() => vi.restoreAllMocks());

  it('shows the token once with the TG_SCOPE line, and keeps it nowhere', async () => {
    const user = setupUser();
    const client = makeMock();
    const { mark, qc, settle } = await renderApp('/scopes', client);
    await user.click(screen.getByRole('button', { name: /New scope/ }));
    await settle(); // the form loads the integrations and commands it offers
    const form = screen.getByRole('dialog', { name: 'New scope' });
    await user.selectOptions(within(form).getByLabelText('Integration of command 1'), 'glab');
    await user.type(within(form).getByLabelText('Command pattern 1'), 'mr view');
    await user.click(within(form).getByRole('button', { name: 'Add a target' }));
    await user.selectOptions(within(form).getByLabelText('Integration of target 1'), 'glab');
    await fill(user, within(form).getByLabelText('Target pattern 1'), 'group/project');
    await user.clear(within(form).getByLabelText('Call budget'));
    await user.type(within(form).getByLabelText('Call budget'), '25');
    const done = mark();
    await user.click(within(form).getByRole('button', { name: 'Create scope' }));
    await done(2);

    const shown = screen.getByRole('dialog', { name: 'Scope created: copy its token now' });
    const token = within(shown).getAllByText(/^tg_scope_[0-9a-f]{64}$/)[0]!.textContent!;
    expect(within(shown).getByText(`export TG_SCOPE=${token}`)).toBeTruthy();
    expect(within(shown).getByText(/only time the token is shown/)).toBeTruthy();
    await user.click(within(shown).getByRole('button', { name: /Copy token/ }));
    expect((await navigator.clipboard.readText()) === token).toBe(true);
    // The new scope is listed, with its budget.
    expect(screen.getByLabelText('0 of 25 calls used, 25 left')).toBeTruthy();

    await user.click(within(shown).getByRole('button', { name: 'I have copied it' }));
    // Gone from the page, and never written to storage, the console, any cache or the audit log.
    expect(document.body.innerHTML.includes(token)).toBe(false);
    expect(JSON.stringify(calls).includes(token)).toBe(false);
    for (const store of [localStorage, sessionStorage]) {
      expect(Object.keys(store).some((k) => (store.getItem(k) ?? '').includes(token))).toBe(false);
    }
    const cached = JSON.stringify([...qc.getQueryCache().getAll().map((q) => q.state.data), ...qc.getMutationCache().getAll().map((m) => m.state.data)]);
    expect(cached.includes(token)).toBe(false);
    const audit = await readAll((cursor) => client.listTenantAudit(A, { cursor }));
    expect(audit.some((e) => e.action === 'scope.create')).toBe(true);
    expect(JSON.stringify(audit).includes(token)).toBe(false);
  });

  it('refuses a scope wider than the session, saying which part', async () => {
    const user = setupUser();
    const { mark, settle } = await renderApp('/scopes');
    await user.click(screen.getByRole('button', { name: /New scope/ }));
    await settle(); // the form loads the integrations and commands it offers
    const form = screen.getByRole('dialog', { name: 'New scope' });
    await user.selectOptions(within(form).getByLabelText('Integration of command 1'), 'glab');
    // Not enabled for Team Alpha, so wider than anything the session may do.
    await user.type(within(form).getByLabelText('Command pattern 1'), 'ci status');
    const done = mark();
    await user.click(within(form).getByRole('button', { name: 'Create scope' }));
    await done();
    expect(within(form).getByRole('alert').textContent).toMatch(/wider than what you may do.*glab ci status/);
    expect(screen.queryByRole('dialog', { name: 'Scope created: copy its token now' })).toBeNull();
  });
});

describe('the mock refuses scopes wider than their parent, as the core does', () => {
  it('refuses a child with a target, budget or command beyond its parent, and allows a narrower one', async () => {
    const c = instant();
    const parent = 'scp-alex-triage'; // glab mr *, repository group/*, 163 calls left
    const cmd = [{ pack: 'glab', command_pattern: 'mr view' }];
    await expect(
      c.createChildScope(A, parent, { commands: cmd, targets: [{ pack: 'glab', target_kind: 'repository', pattern: 'platform/tooling' }] }),
    ).rejects.toMatchObject({ status: 403, code: 'wider_than_parent' });
    await expect(c.createChildScope(A, parent, { commands: cmd, max_calls: 500 })).rejects.toMatchObject({ code: 'wider_than_parent' });
    await expect(c.createChildScope(A, parent, { commands: [{ pack: 'gcx', command_pattern: 'logs query' }] })).rejects.toMatchObject({
      code: 'wider_than_parent',
    });
    await expect(c.createChildScope(A, parent, { commands: cmd, ttl_seconds: 7 * 86_400 })).rejects.toMatchObject({ code: 'wider_than_parent' });
    const ok = await c.createChildScope(A, parent, { commands: cmd, targets: [{ pack: 'glab', target_kind: 'repository', pattern: 'group/project' }], max_calls: 10 });
    expect(ok.scope.parent_scope_id).toBe(parent);
    expect(ok.scope.calls_left).toBe(10);
  });

  it('refuses a scope from the session beyond its whitelists or in another tenant', async () => {
    const c = instant();
    await expect(
      c.createScope(A, { commands: [{ pack: 'glab', command_pattern: 'mr list' }], targets: [{ pack: 'glab', target_kind: 'repository', pattern: 'other/*' }] }),
    ).rejects.toMatchObject({ code: 'wider_than_parent' });
    await expect(c.createScope(A, { commands: [{ pack: 'glab', command_pattern: 'nothing here' }] })).rejects.toMatchObject({ code: 'no_command' });
    await expect(c.createScope(TENANT_IDS.bravo, { commands: [{ pack: 'glab', command_pattern: 'mr list' }] })).rejects.toMatchObject({ code: 'scope_tenant' });
  });

  it('cascades a revocation and refuses one already done', async () => {
    const c = instant();
    const r = await c.revokeScope(A, 'scp-alex-triage');
    expect(r.revoked.sort()).toEqual(['scp-alex-triage', 'scp-alex-triage-mr']);
    await expect(c.revokeScope(A, 'scp-alex-triage')).rejects.toMatchObject({ code: 'already_revoked' });
    await expect(instant('p-sam').revokeScope(A, 'scp-alex-triage')).rejects.toMatchObject({ code: 'scope_not_found' });
  });
});

describe('scopes, constraints and limits in decisions', () => {
  it('simulates as a scope: a target outside it is denied by the scope; a spent budget is limited', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/policies?view=simulator');
    const line = screen.getByLabelText('Command line');
    await fill(user, line, 'glab mr list --repo platform/tooling');
    await user.selectOptions(screen.getByLabelText('As a scope (TG_SCOPE)'), 'scp-alex-triage');
    let done = mark();
    await user.click(screen.getByRole('button', { name: /Simulate/ }));
    await done();
    let result = screen.getByRole('region', { name: 'Decision' });
    expect(within(result).getByText('Denied')).toBeTruthy();
    expect(within(result).getByText('Scope', { selector: 'b' })).toBeTruthy();
    expect(within(result).getByText(/outside the targets of scope scp-alex-triage/)).toBeTruthy();

    await user.clear(line);
    await fill(user, line, 'glab mr view --repo group/project 12');
    await user.selectOptions(screen.getByLabelText('As a scope (TG_SCOPE)'), 'scp-alex-triage-mr');
    done = mark();
    await user.click(screen.getByRole('button', { name: /Simulate/ }));
    await done();
    result = screen.getByRole('region', { name: 'Decision' });
    expect(within(result).getByText('Limited')).toBeTruthy();
    expect(within(result).getByText(/budget of 20 calls is spent/)).toBeTruthy();
  });

  it('denies a value outside an argument constraint and shows the limits a call runs under', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/policies?view=simulator');
    const line = screen.getByLabelText('Command line');
    await fill(user, line, 'glab mr list --repo group/project --per-page 80');
    let done = mark();
    await user.click(screen.getByRole('button', { name: /Simulate/ }));
    await done();
    let result = screen.getByRole('region', { name: 'Decision' });
    expect(within(result).getByText('Denied')).toBeTruthy();
    expect(within(result).getByText('argument_constraint: --per-page must be at most 50.')).toBeTruthy();
    expect(result.textContent!.includes('80')).toBe(false);

    await user.clear(line);
    await fill(user, line, 'glab mr list --repo group/project');
    done = mark();
    await user.click(screen.getByRole('button', { name: /Simulate/ }));
    await done();
    result = screen.getByRole('region', { name: 'Decision' });
    expect(within(result).getByText('Allowed')).toBeTruthy();
    expect(within(result).getByText(/fills --per-page, --output/)).toBeTruthy();
    expect(within(result).getByText('timeout 30 s')).toBeTruthy();
    expect(within(result).getByText(/60 calls per 60 s/)).toBeTruthy();
  });

  it('shows constraints and limits in the rules table', async () => {
    await renderApp('/policies');
    const rules = screen.getByRole('table', { name: /Rules of the current version/ });
    expect(within(rules).getByText('--per-page ≤ 50; filled with 20 when left out')).toBeTruthy();
    expect(within(rules).getByText('at most 60 calls per 60 s per person')).toBeTruthy();
  });

  it('adds a rule with an argument constraint and a rate limit', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/policies');
    await user.click(screen.getByRole('button', { name: /Add rule/ }));
    const dialog = screen.getByRole('dialog', { name: 'Add a rule to the tenant policy' });
    await user.selectOptions(within(dialog).getByLabelText('Integration'), 'glab');
    await user.type(within(dialog).getByLabelText('Command pattern'), 'mr list');
    await user.click(within(dialog).getByRole('button', { name: 'Add a constraint' }));
    await user.selectOptions(within(dialog).getByLabelText('Constraint 1: flag or argument'), 'flag:--per-page');
    await user.type(within(dialog).getByLabelText('Constraint 1: maximum'), '30');
    await user.selectOptions(within(dialog).getByLabelText('Constraint 1: when left out'), 'fill');
    await user.type(within(dialog).getByLabelText('Constraint 1: value filled in'), '10');
    await user.type(within(dialog).getByLabelText('Calls'), '10');
    await user.type(within(dialog).getByLabelText('Per seconds'), '60');
    await fill(user, within(dialog).getByLabelText('Reason'), 'Smaller pages for the triage agent');
    const done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Add rule' }));
    await done();
    // The policy's other rule fills --per-page with 20; one policy may not fill it with 10.
    expect(within(dialog).getByRole('alert').textContent).toMatch(/cannot be stored.*fills --per-page with a different value/);
    await user.clear(within(dialog).getByLabelText('Constraint 1: value filled in'));
    await user.type(within(dialog).getByLabelText('Constraint 1: value filled in'), '20');
    const again = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Add rule' }));
    await again();
    expect(within(screen.getByRole('region', { name: 'Current version' })).getByText('Version 4')).toBeTruthy();
    const rules = screen.getByRole('table', { name: /Rules of the current version/ });
    expect(within(rules).getByText('--per-page ≤ 30; filled with 20 when left out')).toBeTruthy();
    expect(within(rules).getByText('at most 10 calls per 60 s per person')).toBeTruthy();
  });

  it('the mock refuses constraints on a deny rule or on the target flag', async () => {
    const c = instant();
    const t = { kind: 'tenant', tenantId: A } as const;
    await expect(
      c.addRule(t, { effect: 'deny', pack_id: 'glab', command_pattern: 'mr list', limits: { concurrency: 1 }, reason: 'Trying a deny with limits' }),
    ).rejects.toMatchObject({ code: 'not_on_deny' });
    await expect(
      c.addRule(t, { effect: 'allow', pack_id: 'glab', command_pattern: 'mr list', argument_constraints: { flags: { '--repo': { values: ['group/project'] } } }, reason: 'Trying the target flag' }),
    ).rejects.toMatchObject({ code: 'invalid_argument_constraints' });
  });

  it('shows the scope an execution ran under', async () => {
    const c = makeMock();
    const all = await readAll((cursor) => c.listExecutions(A, { cursor, limit: 200 }));
    const scoped = all.find((e) => e.scope_id === 'scp-alex-triage');
    expect(scoped).toBeDefined();
    await renderApp(`/executions?id=${scoped!.id}`, c);
    const panel = screen.getByRole('dialog', { name: 'Execution details' });
    expect(within(panel).getByRole('link', { name: 'scp-alex-triage' }).getAttribute('href')).toBe('/scopes?scope=scp-alex-triage');
  });

  it('shows the limits an execution ran under', async () => {
    const c = makeMock();
    const all = await readAll((cursor) => c.listExecutions(A, { cursor, limit: 200 }));
    const limited = all.find((e) => e.effective_limits);
    expect(limited).toBeDefined();
    await renderApp(`/executions?id=${limited!.id}`, c);
    const panel = screen.getByRole('dialog', { name: 'Execution details' });
    expect(within(panel).getByText('timeout 30 s')).toBeTruthy();
    expect(within(panel).getByText(/60 calls per 60 s/)).toBeTruthy();
  });
});
