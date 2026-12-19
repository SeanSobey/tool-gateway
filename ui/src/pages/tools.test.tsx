// The Tool store screen (the lock file's entries from the sync route's dry run, the sync
// with a reason and what it did to each entry, its refusals), who sees it, and backend
// versions told apart by origin on the integrations screen and in the connection form. As
// elsewhere nothing waits on the clock: mark() counts answered requests. Every value here is
// invented.
import { act, screen, within } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { ApiError } from '../api/client';
import { MOCK_LOCK_ENTRIES, MOCK_LOCK_FILE, TENANT_IDS } from '../api/mock/fixtures';
import { MockApiClient } from '../api/mock/mockClient';
import type { ToolsSyncRequest, ToolsSyncResult } from '../api/types';
import { makeMock, renderApp, warmUp } from '../test/render';
import { nextTurn } from '../test/turn';
import { fill, setupUser } from '../test/user';

await warmUp();

const A = TENANT_IDS.alpha;
const asMember = () => new MockApiClient({ latency: [0, 0], liveTraffic: false, actorId: 'p-sam' });
const row = (name: string) => screen.getByRole('row', { name });
const sha = (pack: string, version: string, platform: string) => MOCK_LOCK_ENTRIES.find((e) => e.pack === pack && e.version === version && e.platform === platform)!.sha256;

/** Opens the sync dialog, gives a reason and sends it; resolves when the answers are in. */
async function syncWithReason(user: ReturnType<typeof setupUser>, mark: () => (n?: number) => Promise<void>, reason = 'Install the reviewed gh release') {
  await user.click(screen.getByRole('button', { name: /Sync the tool store/ }));
  const dialog = screen.getByRole('dialog', { name: 'Sync the tool store' });
  await fill(user, within(dialog).getByLabelText('Reason'), reason);
  const done = mark();
  await user.click(within(dialog).getByRole('button', { name: 'Sync now' }));
  await done(2);
  return dialog;
}

describe('the tool store screen', () => {
  it('lists every lock entry from a dry run: state, reason, source, checksum and install path', async () => {
    const user = setupUser();
    const client = makeMock();
    const sync = vi.spyOn(client, 'syncTools');
    await renderApp('/tools', client);
    // Opening the screen only reads: a dry run, with no reason.
    expect(sync).toHaveBeenCalledTimes(1);
    expect(sync).toHaveBeenCalledWith({ dry_run: true });

    expect(screen.getByRole('heading', { name: 'Tool store', level: 1 })).toBeTruthy();
    expect(screen.getByRole('note').textContent).toMatch(/Versions come only from the reviewed lock file/);
    // The lock file's path and hash at the top.
    const lock = screen.getByRole('region', { name: 'Lock file' });
    expect(within(lock).getByText(MOCK_LOCK_FILE)).toBeTruthy();
    expect(within(lock).getByText('windows-amd64')).toBeTruthy();
    expect(lock.textContent).toMatch(/8 entries: 4 installed, 1 declared, 1 failed, 2 for another platform/);

    const installed = row('glab 1.115.0 windows-amd64');
    expect(within(installed).getByText('Installed')).toBeTruthy();
    expect(within(installed).getByText('C:\\tg\\home\\tools\\glab\\1.115.0\\windows-amd64\\bin\\glab.exe')).toBeTruthy();
    expect(within(installed).getByText('https://downloads.example.test/glab/v1.115.0/glab_1.115.0_windows_amd64.zip')).toBeTruthy();
    // The SHA-256 shortened, the whole value on hover and with the copy button.
    const full = sha('glab', '1.115.0', 'windows-amd64');
    const short = within(installed).getByText(`${full.slice(0, 12)}…`);
    expect(short.getAttribute('title')).toBe(full);
    expect(installed.textContent).not.toContain(full);
    await user.click(within(installed).getByRole('button', { name: 'Copy the SHA-256 of glab 1.115.0 windows-amd64' }));
    expect(await navigator.clipboard.readText()).toBe(full);

    const linux = row('glab 1.115.0 linux-amd64');
    expect(within(linux).getByText('Other platform')).toBeTruthy();
    expect(within(linux).queryByText(/C:\\tg\\home/)).toBeNull();
    const declared = row('gh 2.63.1 windows-amd64');
    expect(within(declared).getByText('Declared')).toBeTruthy();
    expect(within(declared).getByText('Not installed yet')).toBeTruthy();
    const failed = row('dataview 2.4.0 windows-amd64');
    expect(within(failed).getByText('Failed')).toBeTruthy();
    expect(within(failed).getByText(/^checksum mismatch: the lock file says sha256 [0-9a-f]{64}, the download is [0-9a-f]{64}; nothing was unpacked$/)).toBeTruthy();
    // An MCP server's install path is its folder.
    expect(within(row('paperback 0.3.0 windows-amd64')).getByText('C:\\tg\\home\\tools\\paperback\\0.3.0\\windows-amd64')).toBeTruthy();

    // A store version the lock file no longer lists: retired by the next sync.
    const retired = screen.getByRole('region', { name: 'Retired versions' });
    expect(within(retired).getByRole('listitem', { name: 'glab 1.116.0: retired at the next sync' })).toBeTruthy();
    // Nothing on the screen edits the lock file or takes a URL.
    expect(screen.queryByRole('textbox')).toBeNull();
  });

  it('syncs with a reason, shows what happened to each entry and lists the store again', async () => {
    const user = setupUser();
    const client = makeMock();
    const sync = vi.spyOn(client, 'syncTools');
    const { mark } = await renderApp('/tools', client);
    await user.click(screen.getByRole('button', { name: /Sync the tool store/ }));
    let dialog = screen.getByRole('dialog', { name: 'Sync the tool store' });
    // It names what it will try to install.
    expect(dialog.textContent).toMatch(/gh 2\.63\.1, dataview 2\.4\.0/);
    // No reason yet: refused before anything is sent.
    await user.click(within(dialog).getByRole('button', { name: 'Sync now' }));
    expect(within(dialog).getByRole('alert').textContent).toMatch(/Give a reason/);
    expect(sync).toHaveBeenCalledTimes(1);
    await user.click(within(dialog).getByRole('button', { name: 'Cancel' }));

    dialog = await syncWithReason(user, mark);
    expect(sync).toHaveBeenCalledWith({ reason: 'Install the reviewed gh release' });
    expect(screen.queryByRole('dialog', { name: 'Sync the tool store' })).toBeNull();

    const result = screen.getByRole('status', { name: 'Sync result' });
    expect(result.textContent).toMatch(/Sync finished: 1 installed, 1 failed, 1 retired\./);
    expect(within(result).getByRole('listitem', { name: 'gh 2.63.1 windows-amd64: installed' })).toBeTruthy();
    const dataview = within(result).getByRole('listitem', { name: 'dataview 2.4.0 windows-amd64: failed' });
    expect(dataview.textContent).toMatch(/checksum mismatch: the lock file says sha256/);
    expect(within(result).getByRole('listitem', { name: 'glab 1.115.0 windows-amd64: no change' })).toBeTruthy();
    expect(within(result).getByRole('listitem', { name: 'gcx 1.9.1 linux-amd64: not for this machine' })).toBeTruthy();
    expect(within(result).getByRole('listitem', { name: 'glab 1.116.0: retired' })).toBeTruthy();

    // The list was read again (a second dry run): gh is installed now, and glab 1.116.0 retired.
    expect(sync).toHaveBeenLastCalledWith({ dry_run: true });
    const gh = row('gh 2.63.1 windows-amd64');
    expect(within(gh).getByText('Installed')).toBeTruthy();
    expect(within(gh).getByText('C:\\tg\\home\\tools\\gh\\2.63.1\\windows-amd64\\bin\\gh.exe')).toBeTruthy();
    const retired = screen.getByRole('region', { name: 'Retired versions' });
    expect(within(retired).getByRole('listitem', { name: 'glab 1.116.0: retired' })).toBeTruthy();
    expect(within(retired).queryByRole('listitem', { name: /retired at the next sync/ })).toBeNull();
    // Kept in the audit log with the reason.
    const audit = (await client.listAllAudit({ limit: 5 })).items;
    expect(audit[0]).toMatchObject({ action: 'tools.sync', tenant_id: null, reason: 'Install the reviewed gh release' });
  });

  it('keeps the sync button off while a sync runs', async () => {
    const user = setupUser();
    const client = makeMock();
    const real = client.syncTools.bind(client);
    let release: () => void = () => {};
    const held = new Promise<void>((r) => (release = r));
    vi.spyOn(client, 'syncTools').mockImplementation(async (body: ToolsSyncRequest): Promise<ToolsSyncResult> => {
      if (!body.dry_run) await held;
      return real(body);
    });
    const { mark } = await renderApp('/tools', client);
    await user.click(screen.getByRole('button', { name: /Sync the tool store/ }));
    const dialog = screen.getByRole('dialog', { name: 'Sync the tool store' });
    await fill(user, within(dialog).getByLabelText('Reason'), 'Install the reviewed gh release');
    await user.click(within(dialog).getByRole('button', { name: 'Sync now' }));
    for (let i = 0; i < 5; i++) {
      await act(async () => {
        await nextTurn();
      });
    }
    const button = screen.getByRole('button', { name: /Syncing…/ }) as HTMLButtonElement;
    expect(button.disabled).toBe(true);
    const done = mark();
    release();
    await done(2);
    const again = screen.getByRole('button', { name: /Sync the tool store/ }) as HTMLButtonElement;
    expect(again.disabled).toBe(false);
    expect(screen.getByRole('status', { name: 'Sync result' })).toBeTruthy();
  });
});

describe('the tool store’s refusals', () => {
  it('says plainly that there is no lock file, for the list and for a sync', async () => {
    const user = setupUser();
    const client = makeMock();
    client.simulateLockFile('missing');
    const { mark } = await renderApp('/tools', client);
    const list = screen.getByRole('alert', { name: 'The lock file cannot be listed' });
    expect(list.textContent).toMatch(/This gateway has no lock file: config\.yaml names none \(tools\.lock_file\)/);
    expect(screen.queryByRole('table')).toBeNull();
    await syncWithReason(user, mark);
    const refused = screen.getByRole('alert', { name: 'The sync was refused' });
    expect(refused.textContent).toMatch(/This gateway has no lock file/);
    expect(refused.textContent).not.toMatch(/no_lock_file/);
  });

  it('shows a lock file’s mistakes, each with its line, in a monospace block', async () => {
    const user = setupUser();
    const client = makeMock();
    const { mark } = await renderApp('/tools', client);
    // Someone changed the file on disk after the screen loaded it.
    client.simulateLockFile('invalid');
    await syncWithReason(user, mark);
    const refused = screen.getByRole('alert', { name: 'The sync was refused' });
    expect(refused.textContent).toMatch(/The lock file has mistakes, so the gateway refused it whole and installed nothing\./);
    const block = within(refused).getByLabelText('What the gateway found in the lock file');
    expect(block.tagName).toBe('PRE');
    expect(block.textContent).toBe(
      `the lock file is refused, and nothing was installed:\n${MOCK_LOCK_FILE}:31: tools[4].url: must be an https URL\n${MOCK_LOCK_FILE}:32: tools[4].sha256: must be 64 hex characters`,
    );
    // The list, read again, is refused the same way.
    const list = screen.getByRole('alert', { name: 'The lock file cannot be listed' });
    expect(within(list).getByLabelText('What the gateway found in the lock file').textContent).toMatch(/tools\.lock\.yaml:31: tools\[4\]\.url/);
  });

  it('says plainly that another sync is running', async () => {
    const user = setupUser();
    const client = makeMock();
    const { mark } = await renderApp('/tools', client);
    client.simulateSyncRunning(true); // tg tools sync in a terminal
    await syncWithReason(user, mark);
    const refused = screen.getByRole('alert', { name: 'The sync was refused' });
    expect(refused.textContent).toMatch(/Another sync of the tool store is running, from this screen or from tg tools sync in a terminal\./);
    expect(screen.queryByRole('dialog', { name: 'Sync the tool store' })).toBeNull();
  });

  it('the mock refuses as the core does: two syncs at once, a missing reason, a field the route does not take', async () => {
    const client = makeMock();
    const [first, second] = await Promise.allSettled([client.syncTools({ dry_run: true }), client.syncTools({ reason: 'Install the reviewed versions' })]);
    expect(first.status).toBe('fulfilled');
    expect(second).toMatchObject({ status: 'rejected', reason: { status: 409, code: 'sync_in_progress' } });
    await expect(client.syncTools({ reason: 'short' })).rejects.toMatchObject({ status: 422, code: 'reason_required' });
    const withUrl = { dry_run: true, url: 'https://downloads.example.test/x.zip' } as ToolsSyncRequest;
    await expect(client.syncTools(withUrl)).rejects.toMatchObject({ status: 400, code: 'invalid_body' });
  });
});

describe('who sees the tool store', () => {
  it('is hidden from a person who is not a platform administrator, and the mock refuses them', async () => {
    const user = setupUser();
    const client = asMember();
    const { settle } = await renderApp('/', client);
    const nav = screen.getByRole('navigation', { name: 'Areas' });
    expect(within(nav).getByRole('link', { name: /Audit log/ })).toBeTruthy();
    expect(within(nav).queryByRole('link', { name: /Tool store/ })).toBeNull();
    // Nor in the command palette.
    await user.click(screen.getByRole('button', { name: /Go to/ }));
    await settle();
    await fill(user, screen.getByRole('combobox', { name: /Search screens/ }), 'tool store');
    expect(screen.queryByRole('option', { name: /Tool store/ })).toBeNull();
    await expect(client.syncTools({ dry_run: true })).rejects.toMatchObject({ status: 403, code: 'forbidden' });
  });

  it('says so at its address, and asks nothing of the server', async () => {
    const client = asMember();
    const sync = vi.spyOn(client, 'syncTools');
    await renderApp('/tools', client);
    expect(screen.getByText('Platform administrators only')).toBeTruthy();
    expect(screen.queryByRole('button', { name: /Sync the tool store/ })).toBeNull();
    expect(sync).not.toHaveBeenCalled();
  });

  it('is in the navigation for a platform administrator', async () => {
    await renderApp('/');
    expect(within(screen.getByRole('navigation', { name: 'Areas' })).getByRole('link', { name: /Tool store/ })).toBeTruthy();
  });
});

describe('retired versions and failure reasons from the core', () => {
  it('lists every retired version from the dry run alone: pending ones and ones retired earlier', async () => {
    const client = makeMock();
    // The dry run's answer gives both kinds itself: the next sync's retirement as pending.
    const before = await client.syncTools({ dry_run: true });
    expect(before.retired).toEqual([{ pack: 'glab', version: '1.116.0', backend_version_id: 'bv-glab-1160', pending: true }]);
    await client.syncTools({ reason: 'Retire what the lock file dropped' });
    const after = await client.syncTools({ dry_run: true });
    expect(after.retired).toEqual([{ pack: 'glab', version: '1.116.0', backend_version_id: 'bv-glab-1160', pending: false }]);

    const listIntegrations = vi.spyOn(client, 'listIntegrations');
    await renderApp('/tools', client);
    const retired = screen.getByRole('region', { name: 'Retired versions' });
    expect(within(retired).getByRole('listitem', { name: 'glab 1.116.0: retired' })).toBeTruthy();
    expect(within(retired).queryByRole('listitem', { name: /retired at the next sync/ })).toBeNull();
    // The screen no longer reads the integrations to find versions retired earlier.
    expect(listIntegrations).not.toHaveBeenCalled();
  });

  it('shows why a store version failed on the integrations screen, from its status_reason', async () => {
    await renderApp('/integrations');
    const dataview = screen.getByRole('region', { name: /Dataview/ });
    const failed = within(dataview).getByRole('listitem', { name: '2.4.0, tool store, failed, pinned' });
    expect(failed.textContent).toMatch(/checksum mismatch: the lock file says sha256 [0-9a-f]{64}, the download is [0-9a-f]{64}; nothing was unpacked/);
    // The connection pinned to it says why too.
    const pin = within(dataview).getByText('Dataview-dev', { selector: 'b' }).closest('tr')!;
    expect(pin.textContent).toMatch(/failed\s*checksum mismatch/);
    // An installed version shows no reason.
    const glab = screen.getByRole('region', { name: 'GitLab' });
    expect(within(glab).getByRole('listitem', { name: '1.118.2, host CLI, installed' }).querySelector('.err-text')).toBeNull();
  });
});

describe('backend versions told apart by origin', () => {
  it('shows the origin of two versions with the same number, in the list, the pins and the form', async () => {
    const user = setupUser();
    await renderApp('/integrations');
    const glab = screen.getByRole('region', { name: 'GitLab' });
    expect(within(glab).getByRole('listitem', { name: '1.118.2, host CLI, installed' })).toBeTruthy();
    expect(within(glab).getByRole('listitem', { name: '1.118.2, tool store, installed' })).toBeTruthy();
    // A connection's pin names its origin too.
    const pin = within(glab).getByText('GitLab', { selector: 'b' }).closest('tr')!;
    expect(pin.textContent).toMatch(/1\.115\.0 tool store/);

    await user.click(screen.getByRole('button', { name: 'Change GitLab' }));
    const dialog = screen.getByRole('dialog', { name: 'Change GitLab' });
    const select = within(dialog).getByLabelText('Backend version');
    const options = within(select)
      .getAllByRole('option')
      .map((o) => o.textContent);
    expect(options).toEqual(expect.arrayContaining(['1.118.2 (host CLI)', '1.118.2 (tool store)', '1.115.0 (tool store)']));
  });

  it('sends the chosen version’s id, never its number, and explains an ambiguous version in plain words', async () => {
    const user = setupUser();
    const client = makeMock();
    const update = vi.spyOn(client, 'updateConnection');
    const { mark } = await renderApp('/integrations', client);
    await user.click(screen.getByRole('button', { name: 'Change GitLab' }));
    const dialog = screen.getByRole('dialog', { name: 'Change GitLab' });
    await user.selectOptions(within(dialog).getByLabelText('Backend version'), within(dialog).getByRole('option', { name: '1.118.2 (tool store)' }));
    await fill(user, within(dialog).getByLabelText('Reason'), 'Move to the store build of 1.118.2');

    // If the server ever answers ambiguous_backend_version, the dialog says what it means.
    update.mockRejectedValueOnce(
      new ApiError(422, 'ambiguous_backend_version', 'glab 1.118.2 is installed more than once: bv-glab-1118-host (host), bv-glab-1182 (store); give the backend version id'),
    );
    await user.click(within(dialog).getByRole('button', { name: 'Save changes' }));
    await act(async () => {
      await nextTurn();
    });
    expect(within(dialog).getByRole('alert').textContent).toBe(
      'That version number is installed twice, once on the host and once in the tool store, so the gateway cannot tell which one is meant. Choose the version from the list, which names where each one comes from. glab 1.118.2 is installed more than once: bv-glab-1118-host (host), bv-glab-1182 (store); give the backend version id',
    );

    const done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Save changes' }));
    await done(2);
    expect(update).toHaveBeenLastCalledWith(A, 'c-alpha-glab', { reason: 'Move to the store build of 1.118.2', backend_version_id: 'bv-glab-1182' });
    expect(screen.queryByRole('dialog', { name: 'Change GitLab' })).toBeNull();
    // The mock refuses the version text as the core does.
    await expect(client.updateConnection(A, 'c-alpha-glab', { backend_version_id: '1.118.2', reason: 'By its number only' })).rejects.toMatchObject({
      status: 422,
      code: 'ambiguous_backend_version',
    });
  });
});
