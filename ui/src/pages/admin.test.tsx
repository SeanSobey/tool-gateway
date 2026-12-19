// Screen tests admin screens: policies and the simulator, profiles, people,
// connections, audit and settings. As in screens.test.tsx nothing waits on the clock:
// renderApp() and mark() count event-loop turns until every request is answered.
import { screen, within } from '@testing-library/react';
import { fill, setupUser } from '../test/user';
import { describe, expect, it } from 'vitest';
import { CREDENTIAL_IDS, TENANT_IDS } from '../api/mock/fixtures';
import { MockApiClient } from '../api/mock/mockClient';
import { makeMock, renderApp, warmUp } from '../test/render';

await warmUp();

const asMember = () => new MockApiClient({ latency: [0, 0], liveTraffic: false, actorId: 'p-sam' });

describe('policies', () => {
  it('shows the current version with its rules and whitelist', async () => {
    await renderApp('/policies');
    const card = screen.getByRole('region', { name: 'Current version' });
    expect(within(card).getByText('Version 3')).toBeTruthy();
    expect(within(card).getByText('Jira, Confluence, logs and deployments for the on-call rota')).toBeTruthy();
    const rules = screen.getByRole('table', { name: /Rules of the current version/ });
    expect(within(rules).getAllByText('glab mr *')).toHaveLength(2); // the tenant's and bug-analysis's
    expect(within(rules).getByText('Person Jordan Test')).toBeTruthy();
    expect(screen.getByText('Profile bug-analysis · dev')).toBeTruthy();
  });

  it('adds a rule with a reason and shows the new version', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/policies');
    await user.click(screen.getByRole('button', { name: /Add rule/ }));
    const dialog = screen.getByRole('dialog', { name: 'Add a rule to the tenant policy' });
    await user.selectOptions(within(dialog).getByLabelText('Integration'), 'glab');
    await user.type(within(dialog).getByLabelText('Command pattern'), 'repo *');
    // No reason yet: refused before anything is sent.
    await user.click(within(dialog).getByRole('button', { name: 'Add rule' }));
    expect(within(dialog).getByRole('alert').textContent).toMatch(/Give a reason/);
    await fill(user, within(dialog).getByLabelText('Reason'), 'Repository details for triage');
    const done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Add rule' }));
    await done();
    expect(screen.queryByRole('dialog', { name: 'Add a rule to the tenant policy' })).toBeNull();
    expect(within(screen.getByRole('region', { name: 'Current version' })).getByText('Version 4')).toBeTruthy();
    expect(within(screen.getByRole('region', { name: 'Current version' })).getByText('Repository details for triage')).toBeTruthy();
    expect(within(screen.getByRole('table', { name: /Rules of the current version/ })).getByText('glab repo *')).toBeTruthy();
    expect(screen.getByText('Version 4 is now current')).toBeTruthy();
  });

  it('checks a command pattern before sending it', async () => {
    const user = setupUser();
    await renderApp('/policies');
    await user.click(screen.getByRole('button', { name: /Add rule/ }));
    const dialog = screen.getByRole('dialog', { name: 'Add a rule to the tenant policy' });
    await user.type(within(dialog).getByLabelText('Command pattern'), 'mr * list');
    expect(within(dialog).getByText('* may only be the last word, or the whole pattern.')).toBeTruthy();
  });

  it('removes a whitelist entry as a new version', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/policies');
    await user.click(screen.getByRole('button', { name: 'Remove whitelist entry platform/tooling (repository)' }));
    const dialog = screen.getByRole('dialog', { name: 'Remove whitelist entry' });
    await fill(user, within(dialog).getByLabelText('Reason'), 'Tooling repository moved');
    const done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Remove entry' }));
    await done();
    expect(within(screen.getByRole('region', { name: 'Current version' })).getByText('Version 4')).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Remove whitelist entry platform/tooling (repository)' })).toBeNull();
  });

  it('rolls back to an earlier version', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/policies?view=history');
    expect(screen.getByRole('heading', { name: 'Version history' })).toBeTruthy();
    await user.click(screen.getByRole('button', { name: 'Roll back to version 2' }));
    const dialog = screen.getByRole('dialog', { name: 'Roll back to version 2' });
    await fill(user, within(dialog).getByLabelText('Reason'), 'Version 3 opened too much');
    const done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Roll back to version 2' }));
    await done(2);
    const current = screen.getAllByRole('listitem').find((li) => within(li).queryByText('Current'))!;
    expect(within(current).getByText('Version 2')).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Roll back to version 2' })).toBeNull();
    expect(screen.getByRole('button', { name: 'Roll back to version 3' })).toBeTruthy();
  });

  it('lets a platform administrator see the platform policy', async () => {
    await renderApp('/policies?owner=platform');
    expect(within(screen.getByRole('region', { name: 'Current version' })).getByText('Version 3')).toBeTruthy();
    expect(within(screen.getByRole('table', { name: /Rules of the current version/ })).getByText('sf apex run')).toBeTruthy();
  });

  it('hides changes from a member and offers no platform policy', async () => {
    await renderApp('/policies', asMember());
    expect(screen.getByText(/You can read this policy/)).toBeTruthy();
    expect(screen.queryByRole('button', { name: /Add rule/ })).toBeNull();
    expect(screen.queryByRole('button', { name: /Add entry/ })).toBeNull();
    expect(screen.queryByRole('button', { name: /^Remove/ })).toBeNull();
    expect(screen.queryByRole('button', { name: 'The platform' })).toBeNull();
  });
});

describe('simulator', () => {
  it('shows an allow with the rule and whitelist entry that decided it', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/policies?view=simulator');
    await fill(user, screen.getByLabelText('Command line'), 'glab mr list --repo group/project');
    const done = mark();
    await user.click(screen.getByRole('button', { name: /Simulate/ }));
    await done();
    const result = screen.getByRole('region', { name: 'Decision' });
    expect(within(result).getByText('Allowed')).toBeTruthy();
    expect(within(result).getByText('Would run')).toBeTruthy();
    expect(within(result).getByText('Policy')).toBeTruthy();
    expect(within(result).getByText('glab mr *')).toBeTruthy();
    expect(within(result).getByText('group/*')).toBeTruthy();
  });

  it('shows a whitelist denial and a disabled command plainly', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/policies?view=simulator');
    const line = screen.getByLabelText('Command line');
    await fill(user, line, 'glab mr list --repo group-other/project');
    let done = mark();
    await user.click(screen.getByRole('button', { name: /Simulate/ }));
    await done();
    let result = screen.getByRole('region', { name: 'Decision' });
    expect(within(result).getByText('Denied')).toBeTruthy();
    expect(within(result).getByText('Whitelist')).toBeTruthy();
    expect(within(result).getByText(/not on this tenant's whitelist/)).toBeTruthy();

    await user.clear(line);
    await fill(user, line, 'glab ci status --repo group/project');
    done = mark();
    await user.click(screen.getByRole('button', { name: /Simulate/ }));
    await done();
    result = screen.getByRole('region', { name: 'Decision' });
    expect(within(result).getByText('Enable switch')).toBeTruthy();
    expect(within(result).getByText(/is not enabled for this tenant/)).toBeTruthy();
  });

  it('decides with a profile: the profile’s whitelist narrows the tenant’s', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/policies?view=simulator');
    const line = screen.getByLabelText('Command line');
    await fill(user, line, 'glab mr list --repo group/project');
    await user.selectOptions(screen.getByLabelText('Profile (TG_PROFILE)'), 'bug-analysis');
    let done = mark();
    await user.click(screen.getByRole('button', { name: /Simulate/ }));
    await done();
    let result = screen.getByRole('region', { name: 'Decision' });
    expect(within(result).getByText('Allowed')).toBeTruthy();
    expect(within(result).getByText(/profile bug-analysis/, { selector: 'p' })).toBeTruthy();
    // The target, and the profile's own entry that let it through.
    expect(within(result).getAllByText('group/project', { selector: 'code' })).toHaveLength(2);

    await user.clear(line);
    await fill(user, line, 'glab mr list --repo group/api-service');
    done = mark();
    await user.click(screen.getByRole('button', { name: /Simulate/ }));
    await done();
    result = screen.getByRole('region', { name: 'Decision' });
    expect(within(result).getByText('Denied')).toBeTruthy();
    expect(within(result).getByText(/not on the whitelist of profile bug-analysis/)).toBeTruthy();
  });

  it('refuses a flag the gateway sets itself', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/policies?view=simulator');
    await fill(user, screen.getByLabelText('Command line'), 'sf sobject describe --target-org dev-org --sobject Account');
    await user.selectOptions(screen.getByLabelText('Environment (--env)'), 'dev');
    const done = mark();
    await user.click(screen.getByRole('button', { name: /Simulate/ }));
    await done();
    const result = screen.getByRole('region', { name: 'Decision' });
    expect(within(result).getByText('Refused')).toBeTruthy();
    expect(within(result).getByText('Grammar')).toBeTruthy();
  });
});

describe('profiles', () => {
  it('lists the tenant’s and the platform’s profiles and points to scopes', async () => {
    await renderApp('/profiles');
    expect(screen.getByRole('button', { name: 'Show profile bug-analysis' })).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Show profile incident-triage' })).toBeTruthy();
    expect(screen.getByRole('heading', { name: 'Narrower still: scopes' })).toBeTruthy();
  });

  it('creates and disables a profile', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/profiles');
    await user.click(screen.getByRole('button', { name: /New profile/ }));
    const dialog = screen.getByRole('dialog', { name: 'New profile' });
    await fill(user, within(dialog).getByLabelText('Name'), 'release-notes');
    await fill(user, within(dialog).getByLabelText('Reason'), 'Agents drafting release notes');
    let done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Create profile' }));
    await done(2);
    expect(screen.getByRole('button', { name: 'Show profile release-notes' })).toBeTruthy();

    await user.click(screen.getByRole('button', { name: 'Disable profile release-notes' }));
    const confirm = screen.getByRole('dialog', { name: 'Disable profile release-notes' });
    await fill(user, within(confirm).getByLabelText('Reason'), 'Not needed after all');
    done = mark();
    await user.click(within(confirm).getByRole('button', { name: 'Disable profile' }));
    await done(2);
    expect(screen.queryByRole('button', { name: 'Disable profile release-notes' })).toBeNull();
  });

  it('says plainly when a name is taken', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/profiles');
    await user.click(screen.getByRole('button', { name: /New profile/ }));
    const dialog = screen.getByRole('dialog', { name: 'New profile' });
    await fill(user, within(dialog).getByLabelText('Name'), 'incident-triage');
    await fill(user, within(dialog).getByLabelText('Reason'), 'Trying the same name');
    const done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Create profile' }));
    await done();
    expect(within(dialog).getByRole('alert').textContent).toBe('That name is already taken. Choose another.');
  });

  it('shows a profile’s rules and whitelist', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/profiles');
    const done = mark();
    await user.click(screen.getByRole('button', { name: 'Show profile bug-analysis' }));
    await done();
    const panel = screen.getByRole('dialog', { name: 'bug-analysis' });
    expect(within(panel).getByText('sf sobject describe')).toBeTruthy();
    expect(within(panel).getByText('dev-org')).toBeTruthy();
  });
});

describe('people', () => {
  it('adds a new person by their OS account, with a hint that fits local mode', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/people');
    await user.click(screen.getByRole('button', { name: /Add a person/ }));
    const dialog = screen.getByRole('dialog', { name: 'Add a person to Team Alpha' });
    // The hint names a SID on Windows and a user name or uid on Linux, and says a local core
    // serves one person; the old login-name example is gone.
    expect(within(dialog).getByText(/on Windows their SID, on Linux their user name or uid/)).toBeTruthy();
    expect(within(dialog).getByText(/does not let them sign in to it/)).toBeTruthy();
    expect(within(dialog).getByText('S-1-5-21-1111111111-2222222222-3333333333-1001')).toBeTruthy();
    expect(within(dialog).queryByText(/jamie\.example/)).toBeNull();
    // Nothing typed: refused before anything is sent.
    await fill(user, within(dialog).getByLabelText('Reason'), 'Joining the on-call rota');
    await user.click(within(dialog).getByRole('button', { name: 'Add person' }));
    expect(within(dialog).getByRole('alert').textContent).toMatch(/operating-system account/);
    const sid = 'S-1-5-21-1111111111-2222222222-3333333333-1002';
    await fill(user, within(dialog).getByLabelText('OS account'), sid);
    let done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Add person' }));
    await done();
    // A new person needs a display name.
    expect(within(dialog).getByRole('alert').textContent).toMatch(/new to the gateway: give a display name/);
    await fill(user, within(dialog).getByLabelText('Display name'), 'Jamie Example');
    done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Add person' }));
    await done(2);
    // Name first; the account in its own labelled column, whole on hover.
    const table = screen.getByRole('table', { name: 'Members of Team Alpha' });
    const headers = within(table)
      .getAllByRole('columnheader')
      .map((h) => h.textContent);
    expect(headers.slice(0, 2)).toEqual(['Name', 'OS account']);
    const row = within(table).getByText('Jamie Example').closest('tr')!;
    expect(within(row).getByText(sid).getAttribute('title')).toBe(sid);
  });

  it('offers no demote or remove for the last administrator', async () => {
    await renderApp('/people');
    const row = screen.getByText('Alex Example').closest('tr')!;
    expect(within(row).getByText('Last administrator')).toBeTruthy();
    expect(within(row).queryByRole('button')).toBeNull();
    // Everyone else keeps both actions.
    expect(screen.getByRole('button', { name: 'Make Sam Sample an administrator' })).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Remove Sam Sample' })).toBeTruthy();
  });

  it('explains the core’s refusal when the page is out of date', async () => {
    const user = setupUser();
    const client = makeMock();
    await client.setMemberRole('t-01-team-alpha', 'p-sam', { role: 'admin', reason: 'Two administrators to start' });
    const { mark } = await renderApp('/people', client);
    // Behind the page's back Sam is made a member again: Alex is the last administrator,
    // but the page still shows two.
    await client.setMemberRole('t-01-team-alpha', 'p-sam', { role: 'member', reason: 'Changed elsewhere meanwhile' });
    await user.click(screen.getByRole('button', { name: 'Remove Alex Example' }));
    const dialog = screen.getByRole('dialog', { name: 'Remove Alex Example' });
    await fill(user, within(dialog).getByLabelText('Reason'), 'Testing the last admin rule');
    const done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Remove from tenant' }));
    await done();
    expect(within(dialog).getByRole('alert').textContent).toMatch(/last administrator/);
  });

  it('shows members to a member without change buttons', async () => {
    await renderApp('/people', asMember());
    expect(screen.getByText('Jordan Test')).toBeTruthy();
    expect(screen.queryByRole('button', { name: /Add a person/ })).toBeNull();
    expect(screen.queryByRole('button', { name: /^Remove/ })).toBeNull();
  });
});

describe('connections', () => {
  it('adds a connection and explains a refusal in plain words', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/integrations');
    await user.click(screen.getByRole('button', { name: 'Add a Testdesk connection' }));
    const dialog = screen.getByRole('dialog', { name: 'Add a Testdesk connection' });
    await user.type(within(dialog).getByLabelText('Name'), 'Testdesk');
    await fill(user, within(dialog).getByLabelText('Upstream host'), 'https://testdesk.example.test');
    expect(within(dialog).getByText('Only the host name and an optional port: no https:// and no path.')).toBeTruthy();
    await user.clear(within(dialog).getByLabelText('Upstream host'));
    await fill(user, within(dialog).getByLabelText('Upstream host'), 'testdesk.example.test');
    await fill(user, within(dialog).getByLabelText('Reason'), 'Test runs for the release team');
    const done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Add connection' }));
    await done();
    // Testdesk has no backend version at all, on the host or in the tool store, and none was chosen.
    // (Rundeck was this example: it starts through the Java launch form, so it is
    // installed on the host only.)
    expect(within(dialog).getByRole('alert').textContent).toMatch(/No backend version is installed: the gateway has no host copy of it, and the tool store has no installed version/);
  });

  it('adds a connection with an environment and a pinned version', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/integrations');
    // The form reads the tenant's references and connections for its picker.
    const opened = mark();
    await user.click(screen.getByRole('button', { name: 'Add a Grafana connection' }));
    await opened(2);
    const dialog = screen.getByRole('dialog', { name: 'Add a Grafana connection' });
    await user.type(within(dialog).getByLabelText('Name'), 'Grafana-dev');
    await fill(user, within(dialog).getByLabelText('Upstream host'), 'grafana-dev.example.test');
    await user.selectOptions(within(dialog).getByLabelText('Environment'), 'env-dev');
    await user.selectOptions(within(dialog).getByLabelText('Backend version'), 'bv-gcx-191');
    // gcx has no sign-in of its own: its connection names a reference.
    await user.selectOptions(within(dialog).getByLabelText('Credential reference'), CREDENTIAL_IDS.grafanaDevFile);
    await fill(user, within(dialog).getByLabelText('Reason'), 'Dev dashboards for the team');
    const done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Add connection' }));
    await done(2);
    expect(screen.queryByRole('dialog', { name: 'Add a Grafana connection' })).toBeNull();
    expect(within(screen.getByRole('region', { name: 'Grafana' })).getByText('Grafana-dev')).toBeTruthy();
  });

  it('changes a connection, sending only what changed', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/integrations');
    await user.click(screen.getByRole('button', { name: 'Change Teams' }));
    const dialog = screen.getByRole('dialog', { name: 'Change Teams' });
    const up = within(dialog).getByLabelText('Upstream host');
    await user.clear(up);
    await fill(user, up, 'graph2.teams.example.test');
    await fill(user, within(dialog).getByLabelText('Reason'), 'New Graph endpoint');
    const done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Save changes' }));
    await done(2);
    expect(within(screen.getByRole('region', { name: 'Teams' })).getByText('graph2.teams.example.test')).toBeTruthy();
  });

  it('adds a second SQL Server connection in an environment on another server, with its encrypt setting', async () => {
    // Host-target routing and D140: sqlcmd's server is its connection's host, so a tenant has a
    // connection per server in each environment; the same server twice is refused; encrypt is
    // sent only when it is not the default.
    const client = makeMock();
    const refs: string[] = [];
    for (const lab of ['acorn', 'birch', 'grove']) {
      const r = await client.createCredential(TENANT_IDS.alpha, {
        provider: 'env_file',
        file: `C:\\tg\\env-files\\${lab}.env`,
        variables: ['SQLCMDUSER', 'SQLCMDPASSWORD'],
        reason: 'The lab SQL login',
      });
      refs.push(r.id);
    }
    const user = setupUser();
    const { mark, settle } = await renderApp('/integrations', client);
    const add = async (name: string, host: string, ref: string, encrypt?: string) => {
      await user.click(screen.getByRole('button', { name: 'Add a SQL Server connection' }));
      // The form reads the tenant's references and connections for its picker.
      await settle();
      const dialog = screen.getByRole('dialog', { name: 'Add a SQL Server connection' });
      expect(within(dialog).getByText(/one active connection per server in each environment/)).toBeTruthy();
      await user.type(within(dialog).getByLabelText('Name'), name);
      await fill(user, within(dialog).getByLabelText('Upstream host'), host);
      await user.selectOptions(within(dialog).getByLabelText('Environment'), 'env-dev');
      await user.selectOptions(within(dialog).getByLabelText('Credential reference'), ref);
      expect((within(dialog).getByLabelText('Encrypt') as HTMLSelectElement).value).toBe('default');
      if (encrypt) await user.selectOptions(within(dialog).getByLabelText('Encrypt'), encrypt);
      await fill(user, within(dialog).getByLabelText('Reason'), 'Lab queries for the team');
      const done = mark();
      await user.click(within(dialog).getByRole('button', { name: 'Add connection' }));
      await done();
      await settle();
      return dialog;
    };
    const [acorn, birch, grove] = refs as [string, string, string];
    await add('SQL-acorn', 'sql1.example.test', acorn, 'disable');
    await add('SQL-birch', 'sql2.example.test', birch);
    const region = screen.getByRole('region', { name: 'SQL Server' });
    expect(within(region).getByText('SQL-acorn')).toBeTruthy();
    expect(within(region).getByText('SQL-birch')).toBeTruthy();
    expect(within(region).getByText('encrypt: disable')).toBeTruthy();
    const conns = await client.listConnections(TENANT_IDS.alpha, {});
    const sql = conns.items.filter((c) => c.pack_id === 'sqlcmd');
    expect(sql.map((c) => [c.name, c.environment_id, c.settings])).toEqual([
      ['SQL-acorn', 'env-dev', { encrypt: 'disable' }],
      ['SQL-birch', 'env-dev', {}],
    ]);
    // The same server again, case aside: refused, with the server's words.
    const dialog = await add('SQL-acorn-again', 'SQL1.example.test', grove);
    expect(within(dialog).getByRole('alert').textContent).toMatch(/already has an active sqlcmd connection on host sql1\.example\.test/);
  });

  it('disables a connection', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/integrations');
    await user.click(screen.getByRole('button', { name: 'Disable Teams' }));
    const dialog = screen.getByRole('dialog', { name: 'Disable Teams' });
    await fill(user, within(dialog).getByLabelText('Reason'), 'Teams trial finished');
    const done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Disable connection' }));
    await done(2);
    const teams = screen.getByRole('region', { name: 'Teams' });
    expect(within(teams).getByText('Disabled')).toBeTruthy();
    expect(within(teams).queryByRole('button', { name: 'Disable Teams' })).toBeNull();
  });
});

describe('audit', () => {
  it('lists the tenant’s events and checks the chain for a platform administrator', async () => {
    const user = setupUser();
    const client = makeMock();
    const { mark } = await renderApp('/audit', client);
    expect(within(screen.getByRole('table')).getAllByText('policy.version.create').length).toBeGreaterThan(0);
    let done = mark();
    await user.click(screen.getByRole('button', { name: /Check the chain/ }));
    await done();
    expect(screen.getByText(/The chain holds: \d+ rows checked/)).toBeTruthy();

    client.tamperAudit(5);
    done = mark();
    await user.click(screen.getByRole('button', { name: /Check the chain/ }));
    await done();
    expect(screen.getByText('The chain is broken at row 5.')).toBeTruthy();
  });

  it('shows whole-gateway events and the chain check to platform administrators only', async () => {
    await renderApp('/audit', asMember());
    expect(screen.queryByRole('button', { name: /Check the chain/ })).toBeNull();
    expect(screen.queryByRole('button', { name: 'The whole gateway' })).toBeNull();
  });
});

describe('settings', () => {
  it('shows who you are and changes the default tenant', async () => {
    const user = setupUser();
    const sam = asMember();
    const { mark } = await renderApp('/settings', sam);
    expect(screen.getByRole('heading', { name: 'Sam Sample' })).toBeTruthy();
    expect(screen.getByText(/Mock data: no gateway is connected/)).toBeTruthy();
    await user.click(screen.getByRole('button', { name: 'Make Team Bravo my default tenant' }));
    const dialog = screen.getByRole('dialog', { name: 'Make Team Bravo your default tenant' });
    const done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Make default' }));
    await done(2);
    expect(screen.getByText('Team Bravo is your default tenant')).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Make Team Bravo my default tenant' })).toBeNull();
  });
});

describe('core contract', () => {
  it('changes a member’s role with a reason, and lets an administrator step down once another exists', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/people');
    // Alex is the last administrator: nothing to demote.
    expect(screen.queryByRole('button', { name: 'Make Alex Example a member' })).toBeNull();

    await user.click(screen.getByRole('button', { name: 'Make Sam Sample an administrator' }));
    let dialog = screen.getByRole('dialog', { name: 'Make Sam Sample an administrator' });
    await fill(user, within(dialog).getByLabelText('Reason'), 'Sam runs the on-call rota');
    let done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Make administrator' }));
    await done(2);
    expect(screen.getByText('Sam Sample is now an administrator')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Make Sam Sample a member' })).toBeTruthy();

    // With two administrators Alex (you) may step down, with the usual confirmation.
    await user.click(screen.getByRole('button', { name: 'Make Alex Example a member' }));
    dialog = screen.getByRole('dialog', { name: 'Make Alex Example a member' });
    await fill(user, within(dialog).getByLabelText('Reason'), 'Handing over the tenant');
    done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Make member' }));
    await done(2);
    expect(screen.getByText('Alex Example is now a member')).toBeTruthy();
    // Sam is now the last administrator.
    expect(screen.queryByRole('button', { name: 'Make Sam Sample a member' })).toBeNull();
    expect(screen.queryByRole('button', { name: 'Remove Sam Sample' })).toBeNull();
    expect(screen.getByRole('button', { name: 'Make Alex Example an administrator' })).toBeTruthy();
  });

  it('the mock refuses a role change that changes nothing', async () => {
    const c = new MockApiClient({ latency: [0, 0], liveTraffic: false });
    await expect(c.setMemberRole('t-01-team-alpha', 'p-sam', { role: 'member', reason: 'No change at all' })).rejects.toMatchObject({
      status: 422,
      code: 'no_change',
    });
  });

  it('shows the deciding rule’s layer in the simulator', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/policies?view=simulator');
    await fill(user, screen.getByLabelText('Command line'), 'glab mr list --repo group/project');
    await user.selectOptions(screen.getByLabelText('Profile (TG_PROFILE)'), 'bug-analysis');
    const done = mark();
    await user.click(screen.getByRole('button', { name: /Simulate/ }));
    await done();
    const result = screen.getByRole('region', { name: 'Decision' });
    expect(within(result).getByText('Profile layer')).toBeTruthy();
    expect(within(result).getByText(/applies to profile bug-analysis/)).toBeTruthy();
    expect(within(result).getAllByText('group/project', { selector: 'code' })).toHaveLength(2);
  });

  it('shows who made an audit event, by name', async () => {
    await renderApp('/audit');
    expect(within(screen.getByRole('table')).getAllByText('Alex Example').length).toBeGreaterThan(0);
  });

  it('shows who wrote a policy version, by name', async () => {
    await renderApp('/policies?view=history');
    const v3 = screen.getByText('Version 3').closest('li')!;
    expect(within(v3).getByText(/Alex Example/)).toBeTruthy();
  });

  it('offers an environment only for packs and target kinds that have one', async () => {
    const user = setupUser();
    await renderApp('/policies');
    await user.click(screen.getByRole('button', { name: /Add rule/ }));
    const dialog = screen.getByRole('dialog', { name: 'Add a rule to the tenant policy' });
    await user.selectOptions(within(dialog).getByLabelText('Integration'), 'glab');
    expect((within(dialog).getByLabelText('Environment') as HTMLSelectElement).disabled).toBe(true);
    expect(within(dialog).getByText('GitLab has no environments, so its rules take none.')).toBeTruthy();
    await user.selectOptions(within(dialog).getByLabelText('Integration'), 'sf');
    expect((within(dialog).getByLabelText('Environment') as HTMLSelectElement).disabled).toBe(false);
  });
});

describe('Salesforce orgs named by username', () => {
  it('whitelists an org by its username', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/policies');
    await user.click(screen.getByRole('button', { name: /Add entry/ }));
    const dialog = screen.getByRole('dialog', { name: 'Add to the whitelist' });
    await user.selectOptions(within(dialog).getByLabelText('Integration'), 'sf');
    await fill(user, within(dialog).getByLabelText('Pattern'), 'dev.user@example.test');
    expect(within(dialog).queryByText(/Use segments of/)).toBeNull();
    await user.selectOptions(within(dialog).getByLabelText('Environment'), 'env-dev');
    await fill(user, within(dialog).getByLabelText('Reason'), 'The dev org by its username');
    const done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Add entry' }));
    await done();
    expect(within(screen.getByRole('region', { name: 'Current version' })).getByText('Version 4')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Remove whitelist entry dev.user@example.test (org)' })).toBeTruthy();
  });

  it('still refuses a hostile pattern before sending it', async () => {
    const user = setupUser();
    await renderApp('/policies');
    await user.click(screen.getByRole('button', { name: /Add entry/ }));
    const dialog = screen.getByRole('dialog', { name: 'Add to the whitelist' });
    await fill(user, within(dialog).getByLabelText('Pattern'), 'group/../other');
    expect(within(dialog).getByText(/Use segments of letters, digits, _, \., -, @ and \+/)).toBeTruthy();
  });
});
