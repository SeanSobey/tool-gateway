// Writes (D146 to D151): the access of whitelist entries, write commands in the
// catalog, what an execution made, and the notes the mock gives. As in the other screen tests
// nothing waits on the clock: renderApp() and mark() count event-loop turns.
import { screen, within } from '@testing-library/react';
import { fill, setupUser } from '../test/user';
import { describe, expect, it } from 'vitest';
import { readAll } from '../api/client';
import { TENANT_IDS } from '../api/mock/fixtures';
import { MockApiClient } from '../api/mock/mockClient';
import { DECISION_SOURCE_LABEL } from '../lib/policy';
import { makeMock, renderApp, warmUp } from '../test/render';

await warmUp();

const A = TENANT_IDS.alpha;
const tenant = { kind: 'tenant', tenantId: A } as const;
const platform = { kind: 'platform' } as const;

describe('whitelist entries carry an access', () => {
  it('shows read entries with a Read badge and takes a write entry for an exact project', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/policies');
    expect(within(screen.getByRole('region', { name: /Whitelist/ })).getAllByText('Read').length).toBeGreaterThan(0);
    await user.click(screen.getByRole('button', { name: /Add entry/ }));
    const dialog = screen.getByRole('dialog', { name: 'Add to the whitelist' });
    expect((within(dialog).getByLabelText('Access') as HTMLSelectElement).value).toBe('read');
    expect(within(dialog).queryByRole('note')).toBeNull();
    await user.selectOptions(within(dialog).getByLabelText('Integration'), 'glab');
    await user.selectOptions(within(dialog).getByLabelText('Access'), 'write');
    expect(within(dialog).getByRole('note').textContent).toMatch(/exact project.*group\/\* is allowed only in the platform whitelist for tenants.*suffix pattern is never allowed/);
    await fill(user, within(dialog).getByLabelText('Pattern'), 'group/project');
    await fill(user, within(dialog).getByLabelText('Reason'), 'Triage team opens merge requests here');
    const done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Add entry' }));
    await done();
    expect(screen.getByRole('button', { name: 'Remove whitelist entry group/project (repository, write)' })).toBeTruthy();
    expect(within(screen.getByRole('region', { name: /Whitelist/ })).getAllByText('Write').length).toBe(1);
  });

  it('refuses group/* and a suffix for a write before sending, for a tenant', async () => {
    const user = setupUser();
    await renderApp('/policies');
    await user.click(screen.getByRole('button', { name: /Add entry/ }));
    const dialog = screen.getByRole('dialog', { name: 'Add to the whitelist' });
    await user.selectOptions(within(dialog).getByLabelText('Integration'), 'glab');
    await user.selectOptions(within(dialog).getByLabelText('Access'), 'write');
    await fill(user, within(dialog).getByLabelText('Pattern'), 'group/*');
    expect(within(dialog).getByText(/names one exact target.*only in the platform whitelist for tenants/)).toBeTruthy();
    // An exact project goes through; the suffix rule is checked by validateWriteEntry's own tests.
    await fill(user, within(dialog).getByLabelText('Pattern'), 'group/project');
    expect(within(dialog).queryByText(/names one exact target/)).toBeNull();
  });

  it('the mock refuses what the core refuses (invalid_access, invalid_pattern)', async () => {
    const c = makeMock();
    const base = { pack_id: 'glab', target_kind: 'repository', reason: 'Writes for the triage team' } as const;
    await expect(c.addWhitelistEntry(tenant, { ...base, pattern: 'group/project', access: 'Write' as never })).rejects.toMatchObject({ code: 'invalid_access' });
    await expect(c.addWhitelistEntry(tenant, { ...base, pattern: 'group/*', access: 'write' })).rejects.toMatchObject({ code: 'invalid_pattern' });
    // The platform's ceiling for tenants may be group/*; a platform profile's entry may not.
    const detail = await c.addWhitelistEntry(platform, { ...base, pattern: 'group/*', access: 'write', subject_kind: 'tenant' });
    expect(detail.whitelist.some((w) => w.pattern === 'group/*' && w.access === 'write')).toBe(true);
    await expect(c.addWhitelistEntry(tenant, { ...base, pattern: 'group/project' })).resolves.toBeTruthy();
  });
});

describe('write commands in the catalog', () => {
  it('marks a write command and its content flag', async () => {
    const c = makeMock();
    const cmds = await readAll((cursor) => c.listCommands(A, { cursor }));
    const mr = cmds.find((x) => x.pack_id === 'glab' && x.path === 'mr create')!;
    expect(mr.operation).toBe('write');
    await renderApp(`/catalog?command=${mr.id}`, c);
    const panel = screen.getByRole('dialog', { name: /glab mr create/ });
    expect(within(panel).getByRole('region', { name: 'Write command' })).toBeTruthy();
    const row = within(panel).getByRole('row', { name: 'Flag --description' });
    expect(row.textContent).toMatch(/Content/);
    expect(row.textContent).toMatch(/up to 8192 bytes, not logged in clear/);
    expect(row.textContent).toMatch(/no line may start with \//);
    // A flag that is not content does not say so.
    expect(within(panel).getByRole('row', { name: 'Flag --title' }).textContent).not.toMatch(/Content/);
  });

  it('needs a reason of 8 characters to enable a write, and shows the 409 text when writes are off', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/catalog');
    await user.click(screen.getByRole('switch', { name: 'Enable glab mr create' }));
    const dialog = screen.getByRole('dialog', { name: 'Enable glab mr create' });
    // Required, not optional, and the content flag is named.
    expect(within(dialog).getByLabelText('Reason')).toBeTruthy();
    expect(within(dialog).queryByLabelText('Reason (optional)')).toBeNull();
    expect(within(dialog).getByRole('note').textContent).toMatch(/Write command.*--description \(up to 8192 bytes\) is content: its text is never logged/);
    await fill(user, within(dialog).getByLabelText('Reason'), 'short');
    await user.click(within(dialog).getByRole('button', { name: 'Enable command' }));
    expect(within(dialog).getByRole('alert').textContent).toMatch(/at least 8 characters/);
    await fill(user, within(dialog).getByLabelText('Reason'), 'Triage team opens merge requests');
    const done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Enable command' }));
    await done();
    // Writes are off for glab at this core: the server's own words are shown.
    expect(within(dialog).getByRole('alert').textContent).toMatch(/cannot be enabled: Writes are off for glab on this core/);
  });

  it('enables a write once writes are on for the pack, and a disable needs no reason', async () => {
    const user = setupUser();
    const c = makeMock();
    c.simulateWritesOn('glab');
    const { mark } = await renderApp('/catalog', c);
    await user.click(screen.getByRole('switch', { name: 'Enable glab mr create' }));
    const dialog = screen.getByRole('dialog', { name: 'Enable glab mr create' });
    await fill(user, within(dialog).getByLabelText('Reason'), 'Triage team opens merge requests');
    const done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Enable command' }));
    await done();
    expect(screen.getByRole('switch', { name: 'Enable glab mr create' }).getAttribute('aria-checked')).toBe('true');
    await user.click(screen.getByRole('switch', { name: 'Enable glab mr create' }));
    expect(within(screen.getByRole('dialog', { name: 'Disable glab mr create' })).getByLabelText('Reason (optional)')).toBeTruthy();
  });

  it('the mock refuses a write without a reason (D149)', async () => {
    const c = makeMock();
    c.simulateWritesOn('glab');
    await expect(c.setCommandEnabled(A, 'glab', 'mr create', { enabled: true })).rejects.toMatchObject({ status: 422, code: 'reason_required' });
    await expect(c.setCommandEnabled(A, 'glab', 'mr create', { enabled: true, reason: 'seven' })).rejects.toMatchObject({ code: 'reason_required' });
    await expect(c.setCommandEnabled(A, 'glab', 'mr create', { enabled: true, reason: 'Triage opens them' })).resolves.toMatchObject({ enabled: true });
  });
});

describe('what a write made, on an execution', () => {
  async function withResult(result: { ref: string | null; url: string | null; content?: { flag: string; bytes: number }[] }) {
    const c = makeMock();
    const all = await readAll((cursor) => c.listExecutions(A, { cursor, limit: 50 }));
    const id = all[0]!.id;
    c.simulateWriteResult(id, result);
    await renderApp(`/executions?id=${id}`, c);
    return within(screen.getByRole('dialog', { name: 'Execution details' }));
  }

  it('links result_ref to an https result_url and shows content as a byte count only', async () => {
    const panel = await withResult({
      ref: 'group/project!42',
      url: 'https://gitlab.example.test/group/project/-/merge_requests/42',
      content: [{ flag: '--description', bytes: 1 }, { flag: '--body', bytes: 311 }],
    });
    const link = panel.getByRole('link', { name: 'group/project!42' });
    expect(link.getAttribute('href')).toBe('https://gitlab.example.test/group/project/-/merge_requests/42');
    expect(link.getAttribute('rel')).toContain('noopener');
    const list = panel.getByRole('list', { name: 'Content values' });
    expect(list.textContent).toMatch(/--description: 1 byte /);
    expect(list.textContent).toMatch(/--body: 311 bytes/);
    expect(list.textContent).not.toMatch(/sha256/);
  });

  it.each([
    ['javascript:', 'javascript:alert(1)'],
    ['http:', 'http://gitlab.example.test/group/project/-/merge_requests/42'],
    ['data:', 'data:text/html,hello'],
    ['a login in the address', 'https://user:pw@gitlab.example.test/x'],
    ['no address at all', 'not a url'],
  ])('does not link a result_url that is %s', async (_name, url) => {
    const panel = await withResult({ ref: 'group/project!42', url });
    expect(panel.queryByRole('link', { name: 'group/project!42' })).toBeNull();
    expect(panel.getByText('group/project!42')).toBeTruthy();
    // The address is shown as text, never as markup.
    expect(panel.getByText(/not linked: only an https address is/)).toBeTruthy();
  });

  it('shows nothing extra for a read', async () => {
    const panel = await withResult({ ref: null, url: null });
    expect(panel.queryByText('What it made')).toBeNull();
    expect(panel.queryByText('Content sent')).toBeNull();
  });

  it('names the write_class decision source', async () => {
    expect(DECISION_SOURCE_LABEL.write_class).toMatch(/writes are off/);
    const c = makeMock();
    await c.setCommandEnabled(A, 'glab', 'mr create', { enabled: true, reason: 'x'.repeat(8) }).catch(() => undefined);
    const r = await c.testPolicy(A, { args: ['glab', 'mr', 'create', '--repo', 'group/project', '--title', 'T', '--source-branch', 'feat'] });
    expect(r.decision).toBe('deny');
    expect(r.decision_source).toBe('write_class');
  });
});

describe('the glab credential help (the pack’s own words)', () => {
  it('says reads need read_api, writes need api, and a container refuses writes for now', async () => {
    const c = new MockApiClient({ latency: [0, 0], liveTraffic: false });
    c.simulateCoreMode('docker');
    const plan = await c.planOnboarding(A, { pack_id: 'glab', host: 'gitlab.example.test' });
    const text = JSON.stringify(plan);
    expect(text).toMatch(/Writes \(glab mr create\) would need the api scope, but a core in a container refuses them for now, so read_api is the scope to give\./);
    c.simulateCoreMode('local');
    expect(JSON.stringify(await c.planOnboarding(A, { pack_id: 'glab', host: 'gitlab.example.test' }))).toMatch(/Writes \(glab mr create\) need that login's token to have the api scope; the reads need only read_api\./);
  });
});
