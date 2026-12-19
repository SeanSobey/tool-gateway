// The (decision D53): gcx (Grafana, Prometheus, Loki), rd (Rundeck)
// and m365 (Teams). Required flags and camel-case flag names in the catalog, a Teams channel
// id (with ":") as a whitelist entry inside its team, and credential references for gcx and
// rd connections, with the server's refusals in plain words. glab stays as it was. As
// elsewhere nothing waits on the clock: mark() counts answered requests. Every value here is
// invented.
import { screen, within } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { CREDENTIAL_IDS, MOCK_ENV_FILE_DIRS, TENANT_IDS, createFixtures } from '../api/mock/fixtures';
import { makeMock, renderApp, warmUp } from '../test/render';
import { fill, setupUser } from '../test/user';

await warmUp();

const A = TENANT_IDS.alpha;
const commands = createFixtures(Date.parse('2026-11-28T12:00:00Z')).commands;
const commandId = (pack: string, path: string) => commands.find((c) => c.pack_id === pack && c.path === path)!.id;

/** An invented Teams team id (a lower-case GUID) and a channel id inside it. */
const TEAM_ID = '0f1e2d3c-4b5a-4968-8778-695a4b3c2d1e';
const CHANNEL_ID = '19:a1b2c3d4e5f6@thread.tacv2';

describe('CLI packs in the catalog', () => {
  it('marks a required flag as required, enforced by the gateway (m365 teams team list --joined)', async () => {
    await renderApp(`/catalog?command=${commandId('m365', 'teams team list')}`);
    const panel = screen.getByRole('dialog', { name: /m365 teams team list/ });
    const joined = within(panel).getByRole('row', { name: 'Flag --joined' });
    expect(within(joined).getByText('Required: enforced by the gateway')).toBeTruthy();
    expect(joined.textContent).toMatch(/The gateway refuses a call without it, or with it set to false\./);
    // A flag that is not required says nothing of the kind.
    expect(within(panel).getByRole('row', { name: 'Flag --output' }).textContent).not.toMatch(/Required/);
  });

  it('shows camel-case flag names exactly as the contract gives them (m365 --teamId, --channelId), and --since required', async () => {
    await renderApp(`/catalog?command=${commandId('m365', 'teams message list')}`);
    const panel = screen.getByRole('dialog', { name: /m365 teams message list/ });
    // --since: a date, required, so the list is bounded.
    const since = within(panel).getByRole('row', { name: 'Flag --since' });
    expect(within(since).getByText('Required: enforced by the gateway')).toBeTruthy();
    expect(since.textContent).toMatch(/The gateway refuses a call without it\./);
    const team = within(panel).getByRole('row', { name: 'Flag --teamId' });
    expect(within(team).getByText('--teamId')).toBeTruthy();
    expect(team.textContent).toMatch(/Target: team.*format guid/s);
    expect(within(panel).getByRole('row', { name: 'Flag --channelId' }).textContent).toMatch(/Target: channel.*format teams-channel-id/s);
    expect(within(panel).queryByRole('row', { name: 'Flag --teamid' })).toBeNull();
    expect(within(panel).queryByText('--teamid')).toBeNull();
    // The target sources name the flags by their key, shown by the real long name.
    expect(within(panel).getByText('flag:teamId', { selector: 'code' }).closest('li')!.textContent).toBe('the --teamId flag flag:teamId');
    expect(within(panel).getByText(/^channel: from --channelId \(required\)$/)).toBeTruthy();
  });

  it('shows a glab command unchanged: no required flag, the same flags and names', async () => {
    await renderApp(`/catalog?command=${commandId('glab', 'mr list')}`);
    expect(screen.getByRole('treeitem', { name: /^glab mr list\./ }).getAttribute('aria-label')).toBe('glab mr list. read, low risk, reviewed, enabled.');
    const panel = screen.getByRole('dialog', { name: /glab mr list/ });
    expect(within(panel).queryByText(/Required: enforced by the gateway/)).toBeNull();
    const rows = within(panel)
      .getAllByRole('row')
      .map((r) => r.getAttribute('aria-label'))
      .filter((n): n is string => !!n?.startsWith('Flag '));
    expect(rows.slice(0, 8)).toEqual(['Flag --repo', 'Flag --group', 'Flag --output', 'Flag --jq', 'Flag --page', 'Flag --per-page', 'Flag --all', 'Flag --assignee']);
    expect(within(panel).getByRole('row', { name: 'Flag --repo' }).textContent).toMatch(/Target: repository.*format project-path/s);
    expect(within(panel).getByText('CLI, started with an argument list')).toBeTruthy();
  });
});

describe('a Teams channel in the whitelist', () => {
  it('accepts a channel id with ":" as a secondary entry inside its team', async () => {
    const user = setupUser();
    const client = makeMock();
    const add = vi.spyOn(client, 'addWhitelistEntry');
    const { mark } = await renderApp('/policies', client);
    await user.click(screen.getByRole('button', { name: /Add entry/ }));
    const dialog = screen.getByRole('dialog', { name: 'Add to the whitelist' });
    await user.selectOptions(within(dialog).getByLabelText('Integration'), 'm365');
    expect(within(dialog).getByRole('option', { name: 'channel (inside a team)' })).toBeTruthy();
    await user.selectOptions(within(dialog).getByLabelText('Target kind'), 'channel');
    // The form's examples come from the catalog's formats: a team id and a channel id.
    expect(within(dialog).getByLabelText<HTMLInputElement>('Pattern').placeholder).toBe(`${CHANNEL_ID}, or *`);
    await fill(user, within(dialog).getByLabelText('Parent team'), TEAM_ID);
    await fill(user, within(dialog).getByLabelText('Pattern'), CHANNEL_ID);
    // Nothing in the browser refuses the ":".
    expect(within(dialog).queryByText(/Use segments of letters/)).toBeNull();
    await fill(user, within(dialog).getByLabelText('Reason'), 'The incident channel for the on-call rota');
    const done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Add entry' }));
    await done();
    expect(add).toHaveBeenCalledWith(
      { kind: 'tenant', tenantId: A },
      expect.objectContaining({ pack_id: 'm365', target_kind: 'channel', pattern: CHANNEL_ID, parent_target: TEAM_ID }),
    );
    expect(screen.queryByRole('dialog', { name: 'Add to the whitelist' })).toBeNull();
    expect(within(screen.getByRole('region', { name: 'Current version' })).getByText('Version 4')).toBeTruthy();
    const inside = screen.getByRole('group', { name: `Inside ${TEAM_ID}` });
    expect(within(inside).getByRole('button', { name: `Remove whitelist entry ${CHANNEL_ID} (channel in ${TEAM_ID})` })).toBeTruthy();
  });

  it('shows the server’s refusal of a channel name with its reason', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/policies');
    await user.click(screen.getByRole('button', { name: /Add entry/ }));
    const dialog = screen.getByRole('dialog', { name: 'Add to the whitelist' });
    await user.selectOptions(within(dialog).getByLabelText('Integration'), 'm365');
    await user.selectOptions(within(dialog).getByLabelText('Target kind'), 'channel');
    await fill(user, within(dialog).getByLabelText('Parent team'), TEAM_ID);
    await user.type(within(dialog).getByLabelText('Pattern'), 'General');
    await fill(user, within(dialog).getByLabelText('Reason'), 'Trying a channel name the server refuses');
    const done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Add entry' }));
    await done();
    expect(within(dialog).getByRole('alert').textContent).toBe(
      'The gateway refused the pattern: pattern "General" is not a valid channel (format teams-channel-id), so no request could name it',
    );
    expect(within(screen.getByRole('region', { name: 'Current version' })).getByText('Version 3')).toBeTruthy();
  });
});

describe('credential references for CLI connections', () => {
  it('adds a gcx connection with an env file reference', async () => {
    const user = setupUser();
    const client = makeMock();
    const create = vi.spyOn(client, 'createConnection');
    const { mark } = await renderApp('/integrations', client);
    const opened = mark();
    await user.click(screen.getByRole('button', { name: 'Add a Grafana connection' }));
    await opened(2);
    const dialog = screen.getByRole('dialog', { name: 'Add a Grafana connection' });
    expect(dialog.textContent).toMatch(/The Grafana CLI has no sign-in of its own: each run gets its secrets from the credential reference you choose/);
    await user.type(within(dialog).getByLabelText('Name'), 'Grafana-dev');
    await fill(user, within(dialog).getByLabelText('Upstream host'), 'grafana-dev.example.test');
    await user.selectOptions(within(dialog).getByLabelText('Environment'), 'env-dev');
    await user.selectOptions(within(dialog).getByLabelText('Backend version'), 'bv-gcx-191');
    const picker = within(dialog).getByLabelText('Credential reference');
    // The uat connection's own reference is offered apart, and marked.
    expect(within(picker).getByRole('option', { name: /cred-c-alpha-gcx-uat .*\(used by Grafana-uat\)/ })).toBeTruthy();
    await user.selectOptions(picker, CREDENTIAL_IDS.grafanaDevFile);
    await fill(user, within(dialog).getByLabelText('Reason'), 'Dev dashboards for the team');
    const done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Add connection' }));
    await done(2);
    expect(create).toHaveBeenCalledWith(A, expect.objectContaining({ pack_id: 'gcx', credential_ref_id: CREDENTIAL_IDS.grafanaDevFile, environment_id: 'env-dev' }));
    expect(screen.queryByRole('dialog', { name: 'Add a Grafana connection' })).toBeNull();
    const grafana = screen.getByRole('region', { name: 'Grafana' });
    expect(within(grafana).getByRole('link', { name: `Credential reference ${CREDENTIAL_IDS.grafanaDevFile} of Grafana-dev` })).toBeTruthy();
    const refs = (await client.listCredentials(A, { limit: 200 })).items;
    expect(refs.find((r) => r.id === CREDENTIAL_IDS.grafanaDevFile)).toMatchObject({
      provider: 'env_file',
      locator: `${MOCK_ENV_FILE_DIRS[0]}\\grafana-dev.env`,
      variables: ['GRAFANA_PASSWORD', 'GRAFANA_USER'],
    });
  });

  it('shows plainly that an rd connection is refused without a credential, and with one that does not fit', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/integrations');
    const opened = mark();
    await user.click(screen.getByRole('button', { name: 'Add a Rundeck connection' }));
    await opened(2);
    const dialog = screen.getByRole('dialog', { name: 'Add a Rundeck connection' });
    await user.type(within(dialog).getByLabelText('Name'), 'Rundeck-uat');
    await fill(user, within(dialog).getByLabelText('Upstream host'), 'rundeck.example.test');
    await user.selectOptions(within(dialog).getByLabelText('Environment'), 'env-uat');
    await user.selectOptions(within(dialog).getByLabelText('Backend version'), 'bv-rd-221-host');
    await fill(user, within(dialog).getByLabelText('Reason'), 'Job lists for the release team');
    let done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Add connection' }));
    await done();
    expect(within(dialog).getByRole('alert').textContent).toBe(
      'This integration needs secrets from a credential reference. Choose one, or create one on the Credentials screen first. pack rd needs RD_TOKEN from a credential reference; add one with tg admin credential add and name it with credential_ref_id',
    );
    await user.selectOptions(within(dialog).getByLabelText('Credential reference'), CREDENTIAL_IDS.paperUatFile);
    done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Add connection' }));
    await done();
    expect(within(dialog).getByRole('alert').textContent).toBe(
      `This integration cannot use that credential reference: credential reference ${CREDENTIAL_IDS.paperUatFile} supplies DEMO_API_KEY, which pack rd does not take`,
    );
  });

  it('keeps host for the other CLI packs: a glab or m365 connection offers no reference', async () => {
    const user = setupUser();
    await renderApp('/integrations');
    await user.click(screen.getByRole('button', { name: 'Change Teams' }));
    const dialog = screen.getByRole('dialog', { name: 'Change Teams' });
    expect(within(dialog).queryByLabelText('Credential reference')).toBeNull();
    expect(within(dialog).getByLabelText<HTMLInputElement>('Credential').value).toBe('Host login: holds nothing, the CLI uses your own login');
    await user.click(within(dialog).getByRole('button', { name: 'Cancel' }));
    await user.click(screen.getByRole('button', { name: 'Add a GitLab connection' }));
    const glab = screen.getByRole('dialog', { name: 'Add a GitLab connection' });
    expect(within(glab).queryByLabelText('Credential reference')).toBeNull();
    expect(glab.textContent).toMatch(/In local mode the backend uses your own login on this computer/);
  });
});
