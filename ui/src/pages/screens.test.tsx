// Screen tests. Nothing here waits on the clock: renderApp() and settle() count
// event-loop turns until every query and mutation is done, and the one test that needs
// animation frames drives them by hand. No findBy/waitFor timeouts.
import { act, fireEvent, screen, within } from '@testing-library/react';
import { fill, setupUser } from '../test/user';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { ApiError } from '../api/client';
import { errorMessage } from '../api/errors';
import { MockApiClient } from '../api/mock/mockClient';
import { makeMock, renderApp, warmUp } from '../test/render';
import { media } from '../test/setup';

// One-off first-render costs are paid here, during collection, not inside the first test.
await warmUp();

describe('app shell', () => {
  it('has landmarks, the mock marker, a tenant switcher and every area in the navigation', async () => {
    await renderApp('/');
    expect(screen.getByRole('banner')).toBeTruthy();
    expect(screen.getByRole('main')).toBeTruthy();
    expect(screen.getByRole('button', { name: /Mock data/ })).toBeTruthy();
    const nav = screen.getByRole('navigation', { name: 'Areas' });
    for (const name of ['Dashboard', 'Tool catalog', 'Execution history', 'Integrations and connections', 'Policies and simulator', 'Profiles', 'Scopes and sessions', 'Approvals', 'People', 'Audit log', 'Settings']) {
      expect(within(nav).getByRole('link', { name: new RegExp(name) })).toBeTruthy();
    }
    expect((screen.getByLabelText('Tenant') as HTMLSelectElement).value).toBe('t-01-team-alpha');
    // Who the person is comes from GET /me: Alex Example is a platform administrator.
    expect(screen.getByText('Platform admin')).toBeTruthy();
  });

  it('opens the command palette with Ctrl+K and jumps to a command', async () => {
    const user = setupUser();
    const { settle } = await renderApp('/');
    expect(screen.getByText('Commands discovered')).toBeTruthy();
    fireEvent.keyDown(window, { key: 'k', ctrlKey: true });
    await settle(); // the palette loads the catalog it searches
    const input = screen.getByRole('combobox', { name: /Search screens/ });
    await fill(user, input, 'glab mr view'); // the list follows the value; only arrows and Enter are keys
    expect(screen.getByRole('option', { name: /glab mr view/ })).toBeTruthy();
    await user.keyboard('{Enter}');
    await settle();
    expect(screen.getByRole('heading', { name: 'Tool catalog', level: 1 })).toBeTruthy();
    expect(screen.getByRole('dialog', { name: /glab mr view/ })).toBeTruthy();
  });
});

describe('dashboard', () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('shows counts, the chart, health, problems and the live feed', async () => {
    await renderApp('/');
    expect(screen.getByRole('heading', { name: 'Dashboard', level: 1 })).toBeTruthy();
    expect(screen.getByText('Commands discovered')).toBeTruthy();
    expect(screen.getByText('Awaiting review')).toBeTruthy();
    expect(screen.getByRole('group', { name: /Executions per hour/ })).toBeTruthy();
    expect(screen.getAllByText('Failing').length).toBeGreaterThan(0);
    expect(screen.getByRole('heading', { name: 'Recent denied and failed' })).toBeTruthy();
    expect(screen.getByRole('button', { name: /Pause/ })).toBeTruthy();
    // gateway_ms.samples: how many calls the percentiles are over.
    expect(screen.getByText(/^based on [0-9]+ calls?$/)).toBeTruthy();
  });

  it('renders the final numbers at once under reduced motion', async () => {
    media.reduceMotion = true;
    const client = makeMock();
    const expected = await client.getDashboard('t-01-team-alpha');
    await renderApp('/', client);
    const card = screen.getByText('Commands discovered').closest('li')!;
    expect(card.querySelector('.kpi-value')!.textContent).toBe(String(expected.command_counts.discovered));
    // no stagger or entrance offset is left on the card
    const t = (card as HTMLElement).style.transform;
    expect(t === '' || t === 'none').toBe(true);
  });

  it('counts up from zero, frame by frame, when motion is allowed', async () => {
    media.reduceMotion = false;
    // Animation frames are run by hand so the test does not depend on how fast frames come.
    const frames = new Map<number, FrameRequestCallback>();
    let nextId = 1;
    vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => {
      const id = nextId++;
      frames.set(id, cb);
      return id;
    });
    vi.stubGlobal('cancelAnimationFrame', (id: number) => frames.delete(id));
    const runFrame = (t: number) =>
      act(() => {
        const due = [...frames.values()];
        frames.clear();
        due.forEach((cb) => cb(t));
      });

    await renderApp('/');
    const card = screen.getByText('Commands discovered').closest('li')!;
    const final = Number(within(card as HTMLElement).getByText(/^\d+$/, { selector: '.sr-only' }).textContent);
    const shown = () => Number(card.querySelector('.kpi-value')!.textContent);
    expect(final).toBeGreaterThan(0);
    expect(shown()).toBe(0);
    runFrame(1000); // first frame starts the count
    runFrame(1350); // half way through the 700 ms count
    expect(shown()).toBeGreaterThan(0);
    expect(shown()).toBeLessThan(final);
    runFrame(2000); // past the end
    expect(shown()).toBe(final);
  });

  it('shows an error state with a retry when the API fails', async () => {
    const client = makeMock();
    client.simulateFailure(['getDashboard']);
    await renderApp('/', client);
    expect(screen.getByText('Could not load the summary')).toBeTruthy();
    expect(screen.getAllByRole('button', { name: /Try again/ }).length).toBeGreaterThan(0);
  });

  it('says calmly that the summary is not available when the core does not serve it yet', async () => {
    class CoreWithoutDashboard extends MockApiClient {
      override getDashboard(): never {
        throw new ApiError(404, 'not_found', 'No such endpoint.');
      }
    }
    await renderApp('/', new CoreWithoutDashboard({ latency: [0, 0], liveTraffic: false }));
    expect(screen.getByText('The summary is not available yet')).toBeTruthy();
    expect(screen.getByText('Not available yet')).toBeTruthy();
    expect(screen.queryByText('Could not load the summary')).toBeNull();
    // The panels that do not need the endpoint still work.
    expect(screen.getByRole('heading', { name: 'Connection health' })).toBeTruthy();
  });

  it('shows empty states for a tenant with no activity', async () => {
    localStorage.setItem('tg.tenant', 't-03-pat-example');
    await renderApp('/');
    expect(screen.getByText('No executions in the last 24 hours')).toBeTruthy();
    expect(screen.getByText('No activity yet')).toBeTruthy();
  });
});

describe('tool catalog', () => {
  it('lists commands in a tree and filters them', async () => {
    const user = setupUser();
    await renderApp('/catalog');
    const tree = screen.getByRole('tree', { name: /Commands by integration/ });
    expect(within(tree).getByRole('treeitem', { name: /^GitLab, 5 commands/ })).toBeTruthy();
    await user.type(screen.getByLabelText('Search'), 'mr list');
    expect(within(tree).queryByRole('treeitem', { name: /^glab ci status/ })).toBeNull();
    expect(within(tree).getByRole('treeitem', { name: /^glab mr list/ })).toBeTruthy();
    expect(screen.getByRole('button', { name: /Remove filter “mr list”/ })).toBeTruthy();
  });

  it('filters by operation with a toggle and shows an empty state when nothing matches', async () => {
    const user = setupUser();
    await renderApp('/catalog');
    await user.click(screen.getByRole('button', { name: 'Deploy', pressed: false }));
    expect(screen.getByRole('treeitem', { name: /^sf project deploy start/ })).toBeTruthy();
    expect(screen.queryByRole('treeitem', { name: /^glab mr list/ })).toBeNull();
    await user.type(screen.getByLabelText('Search'), 'zzz');
    expect(screen.getByText('No commands match these filters')).toBeTruthy();
  });

  it('enables a reviewed read command without a reason (D54), recording none', async () => {
    const user = setupUser();
    const client = makeMock();
    const { mark } = await renderApp('/catalog', client);
    const sw = screen.getByRole('switch', { name: 'Enable gcx metrics metadata' });
    expect(sw.getAttribute('aria-checked')).toBe('false');
    await user.click(sw);
    const dialog = screen.getByRole('dialog', { name: 'Enable gcx metrics metadata' });
    expect(within(dialog).getByLabelText('Reason (optional)')).toBeTruthy();
    const done1 = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Enable command' }));
    await done1();
    expect(screen.getByRole('switch', { name: 'Enable gcx metrics metadata' }).getAttribute('aria-checked')).toBe('true');
    expect(screen.getByText('Enabled gcx metrics metadata')).toBeTruthy();
    expect(screen.queryByRole('dialog', { name: 'Enable gcx metrics metadata' })).toBeNull();
    const audit = (await client.listTenantAudit('t-01-team-alpha', { limit: 1 })).items[0]!;
    expect(audit.action).toBe('command.enable');
    expect(audit.reason).toBe('');
  });

  it('disables a command with a short note, and Enter is enough', async () => {
    const user = setupUser();
    const client = makeMock();
    const { mark } = await renderApp('/catalog', client);
    await user.click(screen.getByRole('switch', { name: 'Enable glab mr view' }));
    const dialog = screen.getByRole('dialog', { name: 'Disable glab mr view' });
    const done = mark();
    await user.type(within(dialog).getByLabelText('Reason (optional)'), 'ok{Enter}');
    await done();
    expect(screen.getByRole('switch', { name: 'Enable glab mr view' }).getAttribute('aria-checked')).toBe('false');
    const audit = (await client.listTenantAudit('t-01-team-alpha', { limit: 1 })).items[0]!;
    expect(audit.action).toBe('command.disable');
    expect(audit.reason).toBe('ok');
  });

  it('refuses a note with control characters or over 500 characters, in plain words', async () => {
    const user = setupUser();
    await renderApp('/catalog');
    await user.click(screen.getByRole('switch', { name: 'Enable gcx metrics metadata' }));
    const dialog = screen.getByRole('dialog', { name: 'Enable gcx metrics metadata' });
    const note = within(dialog).getByLabelText('Reason (optional)');
    await user.click(note);
    await user.paste('first\u0007second');
    await user.click(within(dialog).getByRole('button', { name: 'Enable command' }));
    expect(within(dialog).getByRole('alert').textContent).toBe('Keep the note on one line, without tabs or other control characters.');
    await user.clear(note);
    await user.paste('x'.repeat(501));
    await user.click(within(dialog).getByRole('button', { name: 'Enable command' }));
    expect(within(dialog).getByRole('alert').textContent).toBe('Write at most 500 characters.');
    expect(screen.getByRole('switch', { name: 'Enable gcx metrics metadata' }).getAttribute('aria-checked')).toBe('false');
  });

  it('says invalid_reason from the gateway in plain words', () => {
    expect(errorMessage(new ApiError(422, 'invalid_reason', 'raw'))).toBe(
      'The note can be at most 500 characters, on one line, without tabs or other control characters.',
    );
  });

  it('blocks deploy commands and unreviewed commands, and explains why', async () => {
    const user = setupUser();
    await renderApp('/catalog');
    const deploy = screen.getByRole('switch', { name: 'Enable sf project deploy start' });
    expect(deploy.getAttribute('aria-disabled')).toBe('true');
    await user.click(deploy);
    const panel = screen.getByRole('dialog', { name: /sf project deploy start/ });
    expect(within(panel).getByText(/Deploy commands are not available/)).toBeTruthy();
    expect(screen.queryByRole('dialog', { name: /Enable sf project deploy start/ })).toBeNull();
  });

  it('marks a new command reviewed, then lets it be enabled', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/catalog?command=cmd-004-glab-repo-view');
    const panel = screen.getByRole('dialog', { name: /glab repo view/ });
    expect(within(panel).getByText(/New command: mark it reviewed/)).toBeTruthy();
    expect(within(panel).getByRole('switch').getAttribute('aria-disabled')).toBe('true');
    // flags show forbidden reasons and the target source
    expect(within(panel).getByText('Refused: Opens a browser.')).toBeTruthy();
    expect(within(panel).getByText(/the repository argument/)).toBeTruthy();
    await user.click(within(panel).getByRole('button', { name: /Mark reviewed/ }));
    const dlg = screen.getByRole('dialog', { name: 'Mark glab repo view reviewed' });
    // No reason needed (D54).
    const done2 = mark();
    await user.click(within(dlg).getByRole('button', { name: 'Mark reviewed' }));
    await done2();
    expect(within(screen.getByRole('dialog', { name: /glab repo view/ })).getByRole('switch').getAttribute('aria-disabled')).toBeNull();
  });

  it('moves through the tree with the keyboard', async () => {
    const user = setupUser();
    await renderApp('/catalog');
    const tree = screen.getByRole('tree');
    const items = within(tree).getAllByRole('treeitem');
    act(() => items[0]!.focus());
    await user.keyboard('{ArrowDown}');
    expect(document.activeElement).toBe(within(tree).getAllByRole('treeitem')[1]);
    await user.keyboard('{Home}');
    expect(document.activeElement).toBe(within(tree).getAllByRole('treeitem')[0]);
    await user.keyboard('{ArrowLeft}');
    expect(within(tree).getAllByRole('treeitem')[0]!.getAttribute('aria-expanded')).toBe('false');
  });
});

describe('execution history', () => {
  it('shows a table, pages with cursors and opens a detail view', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/executions');
    const rows = within(screen.getByRole('table')).getAllByRole('row');
    expect(rows.length).toBe(21); // header + 20
    const done3 = mark();
    await user.click(screen.getByRole('button', { name: /Older/ }));
    await done3();
    expect(screen.getAllByText('Page 2').length).toBeGreaterThan(0);
    const done4 = mark();
    await user.click(within(screen.getByRole('table')).getAllByRole('row')[1]!);
    await done4();
    const panel = screen.getByRole('dialog', { name: 'Execution details' });
    expect(within(panel).getByText('Arguments, after redaction')).toBeTruthy();
    expect(within(panel).getByText('Gateway')).toBeTruthy();
    expect(within(panel).getByText('Backend')).toBeTruthy();
  });

  it('filters by decision', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/executions');
    const done5 = mark();
    await user.selectOptions(screen.getByLabelText('Decision'), 'refused');
    await done5();
    const badges = within(screen.getByRole('table')).getAllByText(/^(Allowed|Denied|Refused|Limited)$/);
    expect(badges.length).toBeGreaterThan(0);
    expect(badges.every((b) => b.textContent === 'Refused')).toBe(true);
  });

  it('shows an empty state for a tenant with no executions', async () => {
    localStorage.setItem('tg.tenant', 't-03-pat-example');
    await renderApp('/executions');
    expect(screen.getByText('No executions yet')).toBeTruthy();
  });
});

describe('integrations', () => {
  it('lists packs with versions and connections, including failing and empty ones', async () => {
    await renderApp('/integrations');
    const demoPack = screen.getByRole('region', { name: 'Library demo' });
    expect(within(demoPack).getAllByText('pinned')).toHaveLength(2);
    expect(within(demoPack).getByText('Library-production')).toBeTruthy();
    const testdesk = screen.getByRole('region', { name: 'Testdesk' });
    expect(within(testdesk).getByText('No connections for this tenant.')).toBeTruthy();
    expect(screen.getAllByText('Failing').length).toBeGreaterThan(0);
  });

  it('shows an error state', async () => {
    const client = makeMock();
    client.simulateFailure(['listIntegrations']);
    await renderApp('/integrations', client);
    expect(screen.getByText('Could not load integrations')).toBeTruthy();
  });
});

describe('areas not built yet', () => {
  it('/approvals says plainly it is not built', async () => {
    await renderApp('/approvals');
    expect(screen.getByRole('heading', { name: 'Approvals', level: 1 })).toBeTruthy();
    expect(screen.getByText('This screen is not built yet')).toBeTruthy();
    expect(screen.queryByRole('textbox')).toBeNull();
  });

  it('/whitelists opens the policy screen at the whitelist', async () => {
    await renderApp('/whitelists');
    expect(screen.getByRole('heading', { name: 'Policies and simulator', level: 1 })).toBeTruthy();
    expect(screen.getByRole('heading', { name: 'Whitelist', level: 2 })).toBeTruthy();
  });
});

describe('catalog refusals and roles', () => {
  it('shows, in plain words, why the gateway refused to enable a command', async () => {
    const user = setupUser();
    const client = makeMock();
    const { mark } = await renderApp('/catalog', client);
    // A new grammar changed the command after the screen loaded it.
    client.markCommandChanged('gcx', 'metrics metadata');
    await user.click(screen.getByRole('switch', { name: 'Enable gcx metrics metadata' }));
    const dialog = screen.getByRole('dialog', { name: 'Enable gcx metrics metadata' });
    await fill(user, within(dialog).getByLabelText('Reason (optional)'), 'Needed for incident triage');
    const done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Enable command' }));
    await done(2);
    expect(within(dialog).getByRole('alert').textContent).toMatch(/new or has changed since it was last reviewed.*platform administrator must mark it reviewed/);
    // The catalog was read again and shows the server's state.
    await user.click(within(dialog).getByRole('button', { name: 'Cancel' }));
    expect(screen.getByRole('switch', { name: 'Enable gcx metrics metadata' }).getAttribute('aria-disabled')).toBe('true');
  });

  it('a member sees switches locked, with the reason, and no change buttons', async () => {
    const user = setupUser();
    const sam = new MockApiClient({ latency: [0, 0], liveTraffic: false, actorId: 'p-sam' });
    await renderApp('/catalog', sam);
    expect(screen.getByText('Member')).toBeTruthy();
    const sw = screen.getByRole('switch', { name: 'Enable gcx metrics metadata' });
    expect(sw.getAttribute('aria-disabled')).toBe('true');
    await user.click(sw);
    const panel = screen.getByRole('dialog', { name: /gcx metrics metadata/ });
    expect(within(panel).getByText('Only an administrator of this tenant can switch commands on or off.')).toBeTruthy();
    expect(screen.queryByRole('dialog', { name: 'Enable gcx metrics metadata' })).toBeNull();
  });

  it('a member cannot reach platform-only data even by asking (the server refuses)', async () => {
    const sam = new MockApiClient({ latency: [0, 0], liveTraffic: false, actorId: 'p-sam' });
    await expect(sam.verifyAudit()).rejects.toMatchObject({ status: 403, code: 'forbidden' });
    await expect(sam.getPolicy({ kind: 'platform' })).rejects.toMatchObject({ status: 403 });
    await expect(sam.listPeople('t-03-pat-example')).rejects.toMatchObject({ status: 404, code: 'tenant_not_found' });
    await expect(
      sam.setCommandEnabled('t-01-team-alpha', 'gcx', 'metrics metadata', { enabled: true, reason: 'Needed for incident triage' }),
    ).rejects.toMatchObject({ status: 403 });
  });

  it('a tenant administrator switches commands but does not mark them reviewed', async () => {
    const riley = new MockApiClient({ latency: [0, 0], liveTraffic: false, actorId: 'p-riley' });
    await renderApp('/catalog?command=cmd-004-glab-repo-view', riley);
    expect(screen.getByText('Tenant admin')).toBeTruthy();
    const panel = screen.getByRole('dialog', { name: /glab repo view/ });
    expect(within(panel).queryByRole('button', { name: /Mark reviewed/ })).toBeNull();
    expect(within(panel).getByText('A platform administrator marks commands reviewed.')).toBeTruthy();
    expect(screen.getByRole('switch', { name: 'Enable glab mr view' }).getAttribute('aria-disabled')).toBeNull();
  });
});

describe('free-form and credential-exposing commands', () => {
  it('marks a free-form command and its free-form input, and warns before enabling it', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/catalog?command=cmd-019-twg-jira-workitem-query');
    expect(screen.getByRole('treeitem', { name: /^twg jira workitem query\..*free-form/ })).toBeTruthy();
    const panel = screen.getByRole('dialog', { name: /twg jira workitem query/ });
    // Decision 4 of targets: the query is never read, so the site is the only limit; under a
    // project whitelist the command runs only where it holds "*". Never "a whitelisted project".
    const notice = within(panel).getByRole('region', { name: 'Free-form command' }).textContent!;
    expect(notice).toMatch(/never reads jql, so twg jira workitem query is limited by its site only/);
    expect(notice).toMatch(/Under a project whitelist for the site, it runs only where that whitelist holds \* for the site\./);
    expect(notice).not.toMatch(/whitelisted project/);
    expect(within(panel).getByText('Free-form: not inspected')).toBeTruthy();
    await user.click(within(panel).getByRole('switch', { name: 'Enable twg jira workitem query' }));
    const dialog = screen.getByRole('dialog', { name: 'Enable twg jira workitem query' });
    const confirm = within(dialog).getByRole('note').textContent!;
    expect(confirm).toMatch(/Free-form: any query\..*limited by its site only.*runs only where that whitelist holds \* for the site/);
    expect(confirm).not.toMatch(/whitelisted project/);
    // The reason stays optional (D54).
    const done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Enable command' }));
    await done();
    const tree = screen.getByRole('tree');
    expect(within(tree).getByRole('switch', { name: 'Enable twg jira workitem query' }).getAttribute('aria-checked')).toBe('true');
  });

  it('shows why a command that shows a credential can never be enabled', async () => {
    const user = setupUser();
    await renderApp('/catalog');
    const sw = screen.getByRole('switch', { name: 'Enable sf org display' });
    expect(sw.getAttribute('aria-disabled')).toBe('true');
    await user.click(sw);
    const panel = screen.getByRole('dialog', { name: /sf org display/ });
    expect(within(panel).getByText(/shows a credential \(a token or password\) in its output, so the gateway never lets it be enabled/)).toBeTruthy();
    expect(screen.queryByRole('dialog', { name: 'Enable sf org display' })).toBeNull();
  });

  it('the mock refuses to enable it with 409, said in plain words', async () => {
    const c = makeMock();
    const err = await c.setCommandEnabled('t-01-team-alpha', 'sf', 'org display', { enabled: true }).catch((e: unknown) => e);
    expect(err).toMatchObject({ status: 409, code: 'operation_not_available' });
    // The server's own words follow the plain ones (a write's refusal names its pack, D146).
    expect(errorMessage(err)).toMatch(/cannot be enabled: .*shows a credential \(a token or password\) in its output/);
  });
});
