// screens: credential references (create, set a secret, remove), the reference a
// connection uses, and MCP commands in the catalog. As elsewhere, nothing waits on the clock:
// mark() counts answered requests. Every value here is invented.
import { screen, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { CREDENTIAL_IDS, MOCK_ENV_FILE_DIRS, createFixtures } from '../api/mock/fixtures';
import { MockApiClient } from '../api/mock/mockClient';
import { makeMock, renderApp, warmUp } from '../test/render';
import { fill, setupUser } from '../test/user';

await warmUp();

const commands = createFixtures(Date.parse('2026-11-28T12:00:00Z')).commands;
const commandId = (pack: string, path: string) => commands.find((c) => c.pack_id === pack && c.path === path)!.id;
const rowOf = (text: string) => screen.getByText(text, { selector: 'code' }).closest('tr')!;

describe('credential references', () => {
  it('lists the references with provider, variables, the connection that uses each, and removed ones', async () => {
    const user = setupUser();
    await renderApp('/credentials');
    expect(screen.getByRole('heading', { name: 'Credential references', level: 1 })).toBeTruthy();
    const prod = rowOf('cred-c-alpha-paper-prod');
    expect(prod.textContent).toMatch(/Windows Credential Manager/);
    expect(within(prod).getByText('DEMO_API_KEY')).toBeTruthy();
    expect(within(prod).getByRole('link', { name: 'Library-production' })).toBeTruthy();
    expect(prod.textContent).toMatch(/A secret was last set/);
    const sit = rowOf('cred-c-alpha-paper-sit');
    expect(sit.textContent).toMatch(/Env file/);
    expect(within(sit).getByText(`${MOCK_ENV_FILE_DIRS[0]}\\paperback-sit.env`)).toBeTruthy();
    // Nothing reads which variables of an os_store reference are set: the contract says when one was.
    expect(rowOf(CREDENTIAL_IDS.dvDev).textContent).toMatch(/No secret set.*Not used|Not used.*No secret set/s);
    const old = rowOf(CREDENTIAL_IDS.paperOld);
    expect(within(old).getByText('Removed')).toBeTruthy();
    expect(within(old).queryByRole('button', { name: /^Remove/ })).toBeNull();
    expect(within(old).queryByRole('button', { name: /^Set / })).toBeNull();
    // An env file reference has no secrets to set here.
    expect(within(sit).queryByRole('button', { name: /^Set / })).toBeNull();
    // The six CLI connections' host references hold nothing and are listed only on request.
    expect(screen.queryByText('cred-c-alpha-glab', { selector: 'code' })).toBeNull();
    await user.click(screen.getByRole('button', { name: 'Show 6 host references' }));
    expect(rowOf('cred-c-alpha-glab').textContent).toMatch(/Host login/);
    expect(screen.getByRole('region', { name: 'About env files' }).textContent).toMatch(/credentials\.env_file_dirs.*Network paths/s);
  });

  it('shows a member the references without any change buttons', async () => {
    await renderApp('/credentials', new MockApiClient({ latency: [0, 0], liveTraffic: false, actorId: 'p-sam' }));
    expect(rowOf('cred-c-alpha-paper-prod')).toBeTruthy();
    expect(screen.queryByRole('button', { name: /New reference/ })).toBeNull();
    expect(screen.queryByRole('button', { name: /^Set / })).toBeNull();
    expect(screen.queryByRole('button', { name: /^Remove / })).toBeNull();
  });

  it('creates a Windows Credential Manager reference', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/credentials');
    await user.click(screen.getByRole('button', { name: /New reference/ }));
    const dialog = screen.getByRole('dialog', { name: 'New credential reference' });
    // Checked early against the contract's pattern; the core is still the judge.
    await fill(user, within(dialog).getByLabelText('Variables'), 'demo_password');
    expect(within(dialog).getByText(/demo_password is not a variable name/)).toBeTruthy();
    await user.clear(within(dialog).getByLabelText('Variables'));
    await fill(user, within(dialog).getByLabelText('Variables'), 'SVC_USER, SVC_PASSWORD');
    await fill(user, within(dialog).getByLabelText('Reason'), 'Login for the SIT report server');
    const done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Add reference' }));
    await done(2);
    expect(screen.queryByRole('dialog', { name: 'New credential reference' })).toBeNull();
    const row = screen.getByText('SVC_PASSWORD').closest('tr')!;
    expect(row.textContent).toMatch(/Windows Credential Manager/);
    expect(row.textContent).toMatch(/No secret set/);
    expect(within(row).getByRole('button', { name: /^Set SVC_USER of / })).toBeTruthy();
  });

  it('creates an env file reference inside an allowed folder', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/credentials');
    await user.click(screen.getByRole('button', { name: /New reference/ }));
    const dialog = screen.getByRole('dialog', { name: 'New credential reference' });
    await user.selectOptions(within(dialog).getByLabelText('Where the secrets are'), 'env_file');
    // The form says where the file must be (D60), and checks nothing about the path itself.
    expect(within(dialog).getByText(/must be inside a folder this machine's/).textContent).toMatch(/credentials\.env_file_dirs.*network paths are refused/s);
    await fill(user, within(dialog).getByLabelText('Variables'), 'DEMO_API_KEY');
    await fill(user, within(dialog).getByLabelText('Env file'), `${MOCK_ENV_FILE_DIRS[0]}\\paperback-dr.env`);
    await fill(user, within(dialog).getByLabelText('Reason'), 'Key file for the DR Library');
    const done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Add reference' }));
    await done(2);
    expect(screen.queryByRole('dialog', { name: 'New credential reference' })).toBeNull();
    const row = screen.getByText(`${MOCK_ENV_FILE_DIRS[0]}\\paperback-dr.env`).closest('tr')!;
    expect(row.textContent).toMatch(/Env file/);
    expect(within(row).getByText('DEMO_API_KEY')).toBeTruthy();
  });

  it('shows the server’s refusal of an env file outside the allowed folders, and of a network path', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/credentials');
    await user.click(screen.getByRole('button', { name: /New reference/ }));
    const dialog = screen.getByRole('dialog', { name: 'New credential reference' });
    await user.selectOptions(within(dialog).getByLabelText('Where the secrets are'), 'env_file');
    await fill(user, within(dialog).getByLabelText('Variables'), 'DEMO_API_KEY');
    const file = within(dialog).getByLabelText('Env file');
    await fill(user, file, 'C:\\Users\\someone\\Documents\\keys.env');
    await fill(user, within(dialog).getByLabelText('Reason'), 'Key file for the DR Library');
    let done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Add reference' }));
    await done();
    expect(within(dialog).getByRole('alert').textContent).toBe(
      'The gateway refused the env file: the env file is not inside a folder credentials.env_file_dirs in config.yaml lists (checked on the path as given, then on its real path with links and junctions resolved)',
    );
    await user.clear(file);
    await fill(user, file, '\\\\files.example.test\\share\\keys.env');
    done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Add reference' }));
    await done();
    expect(within(dialog).getByRole('alert').textContent).toMatch(/^The gateway refused the env file: .*network or device path; only a local path is allowed/);
  });

  describe('setting a secret', () => {
    const SECRET = 'invented-Secret-4kT9wz';
    let logged: string[] = [];
    beforeEach(() => {
      logged = [];
      for (const m of ['log', 'info', 'warn', 'error', 'debug'] as const) {
        vi.spyOn(console, m).mockImplementation((...args: unknown[]) => void logged.push(args.map(String).join(' ')));
      }
    });
    afterEach(() => {
      vi.restoreAllMocks();
    });

    /** Everywhere the value must not be once the request has settled. */
    function expectGone(client: MockApiClient, qc: { getQueryCache(): { getAll(): { state: unknown }[] }; getMutationCache(): { getAll(): { state: unknown }[] } }) {
      expect(document.body.innerHTML).not.toContain(SECRET);
      expect(document.body.textContent).not.toContain(SECRET);
      for (const el of document.querySelectorAll<HTMLInputElement | HTMLTextAreaElement>('input, textarea')) expect(el.value).not.toContain(SECRET);
      const storage = [localStorage, sessionStorage].flatMap((s) => Object.keys(s).map((k) => `${k}=${s.getItem(k)}`)).join('\n');
      expect(storage).not.toContain(SECRET);
      expect(document.cookie).not.toContain(SECRET);
      expect(JSON.stringify((client as unknown as { db: unknown }).db)).not.toContain(SECRET);
      expect(JSON.stringify(qc.getQueryCache().getAll().map((q) => q.state))).not.toContain(SECRET);
      expect(JSON.stringify(qc.getMutationCache().getAll().map((m) => m.state))).not.toContain(SECRET);
      expect(logged.join('\n')).not.toContain(SECRET);
    }

    it('sends it once from a password field, then it is in neither the DOM nor storage', async () => {
      const user = setupUser();
      const client = makeMock();
      const { mark, qc } = await renderApp('/credentials', client);
      await user.click(screen.getByRole('button', { name: `Set DATAVIEW_PASSWORD of ${CREDENTIAL_IDS.dvDev}` }));
      const dialog = screen.getByRole('dialog', { name: `Set DATAVIEW_PASSWORD of ${CREDENTIAL_IDS.dvDev}` });
      expect(within(dialog).getByText(`tg/${CREDENTIAL_IDS.dvDev}/DATAVIEW_PASSWORD`)).toBeTruthy();
      const field = within(dialog).getByLabelText<HTMLInputElement>('Value of DATAVIEW_PASSWORD');
      expect(field.type).toBe('password');
      expect(field.getAttribute('autocomplete')).toBe('new-password');
      await fill(user, field, SECRET);
      await fill(user, within(dialog).getByLabelText('Reason'), 'First password for the dev station');
      const done = mark();
      await user.click(within(dialog).getByRole('button', { name: 'Set secret' }));
      await done(2);
      expect(screen.queryByRole('dialog', { name: /^Set DATAVIEW_PASSWORD/ })).toBeNull();
      expect(rowOf(CREDENTIAL_IDS.dvDev).textContent).toMatch(/A secret was last set/);
      expectGone(client, qc);
      // The audit log names the variable, never the value.
      const event = (await client.listTenantAudit('t-01-team-alpha', { limit: 1 })).items[0]!;
      expect(event).toMatchObject({ action: 'credential_ref.secret.set', object_id: CREDENTIAL_IDS.dvDev, after: expect.objectContaining({ variable: 'DATAVIEW_PASSWORD' }) });
    });

    it('asks for a value when only spaces are typed, as when nothing is (D134), and sends nothing', async () => {
      const user = setupUser();
      const client = makeMock();
      const spy = vi.spyOn(client, 'setCredentialSecret');
      await renderApp('/credentials', client);
      await user.click(screen.getByRole('button', { name: `Set DATAVIEW_PASSWORD of ${CREDENTIAL_IDS.dvDev}` }));
      const dialog = screen.getByRole('dialog', { name: `Set DATAVIEW_PASSWORD of ${CREDENTIAL_IDS.dvDev}` });
      await fill(user, within(dialog).getByLabelText('Value of DATAVIEW_PASSWORD'), '   ');
      await fill(user, within(dialog).getByLabelText('Reason'), 'First password for the dev station');
      await user.click(within(dialog).getByRole('button', { name: 'Set secret' }));
      expect(within(dialog).getByText('Type the value of DATAVIEW_PASSWORD.')).toBeTruthy();
      expect(spy).not.toHaveBeenCalled();
    });

    it('empties the field when the store refuses, and shows the refusal without the value', async () => {
      const user = setupUser();
      const client = makeMock();
      client.simulateCredentialStore('refuse');
      const { mark, qc } = await renderApp('/credentials', client);
      await user.click(screen.getByRole('button', { name: 'Set DEMO_API_KEY of cred-c-alpha-paper-prod' }));
      const dialog = screen.getByRole('dialog', { name: 'Set DEMO_API_KEY of cred-c-alpha-paper-prod' });
      const field = within(dialog).getByLabelText<HTMLInputElement>('Value of DEMO_API_KEY');
      await fill(user, field, SECRET);
      await fill(user, within(dialog).getByLabelText('Reason'), 'Rotating the production key');
      const done = mark();
      await user.click(within(dialog).getByRole('button', { name: 'Set secret' }));
      await done(2);
      expect(within(dialog).getByRole('alert').textContent).toMatch(
        /^The Windows Credential Manager refused the change\. The gateway recorded the attempt\. the credential store refused the secret \(recorded as credential_ref\.secret\.set_failed\)/,
      );
      expect(field.value).toBe('');
      expectGone(client, qc);
      const [failed, set] = (await client.listTenantAudit('t-01-team-alpha', { limit: 2 })).items;
      expect(failed).toMatchObject({ action: 'credential_ref.secret.set_failed', after: { variable: 'DEMO_API_KEY' } });
      expect(set).toMatchObject({ action: 'credential_ref.secret.set' });
    });
  });

  it('names what is removed before removing a reference, and marks it removed', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/credentials');
    await user.click(screen.getByRole('button', { name: `Remove ${CREDENTIAL_IDS.dvDev}` }));
    const dialog = screen.getByRole('dialog', { name: `Remove credential reference ${CREDENTIAL_IDS.dvDev}` });
    expect(dialog.textContent).toMatch(/Removes the Windows Credential Manager reference cred-alpha-dv-dev with its 2 variables DATAVIEW_PASSWORD, DATAVIEW_USERNAME/);
    expect(dialog.textContent).toMatch(/entries are deleted: tg\/cred-alpha-dv-dev\/DATAVIEW_PASSWORD, tg\/cred-alpha-dv-dev\/DATAVIEW_USERNAME/);
    expect(dialog.textContent).toMatch(/never used again/);
    await fill(user, within(dialog).getByLabelText('Reason'), 'The dev station was retired');
    const done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Remove reference' }));
    await done(2);
    expect(screen.queryByRole('dialog', { name: /^Remove credential reference/ })).toBeNull();
    expect(within(rowOf(CREDENTIAL_IDS.dvDev)).getByText('Removed')).toBeTruthy();
  });

  it('says an env file is not touched, and shows the refusal while an active connection uses a reference', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/credentials');
    await user.click(screen.getByRole('button', { name: 'Remove cred-c-alpha-paper-sit' }));
    const dialog = screen.getByRole('dialog', { name: 'Remove credential reference cred-c-alpha-paper-sit' });
    expect(dialog.textContent).toMatch(/The env file C:\\tg\\env-files\\paperback-sit\.env itself is not touched/);
    expect(dialog.textContent).toMatch(/Active connection Library-test-instance uses it/);
    await fill(user, within(dialog).getByLabelText('Reason'), 'Trying to remove it anyway');
    const done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Remove reference' }));
    await done();
    expect(within(dialog).getByRole('alert').textContent).toBe(
      'An active connection still uses this reference. Give that connection another reference, or disable it, first. active connection Library-test-instance uses it; give the connection another or disable it first',
    );
  });
});

describe('connections and their references', () => {
  it('shows which reference each connection uses', async () => {
    await renderApp('/integrations');
    const demoPack = screen.getByRole('region', { name: 'Library demo' });
    expect(within(demoPack).getByRole('link', { name: 'Credential reference cred-c-alpha-paper-prod of Library-production' })).toBeTruthy();
    expect(within(demoPack).getByRole('link', { name: 'Credential reference cred-c-alpha-paper-sit of Library-test-instance' })).toBeTruthy();
    expect(within(demoPack).getAllByText('DEMO_API_KEY')).toHaveLength(2);
    const gitlab = screen.getByRole('region', { name: 'GitLab' });
    expect(within(gitlab).getByText('Holds nothing: your own login')).toBeTruthy();
  });

  it('adds an MCP connection with a reference, after the server asks for one', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/integrations');
    const opened = mark();
    await user.click(screen.getByRole('button', { name: 'Add a Library demo connection' }));
    await opened(2);
    const dialog = screen.getByRole('dialog', { name: 'Add a Library demo connection' });
    await user.type(within(dialog).getByLabelText('Name'), 'Library-uat');
    await fill(user, within(dialog).getByLabelText('Upstream host'), 'paperback.example.test');
    await user.selectOptions(within(dialog).getByLabelText('Environment'), 'env-uat');
    await fill(user, within(dialog).getByLabelText('Reason'), 'Deployment history in UAT');
    let done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Add connection' }));
    await done();
    expect(within(dialog).getByRole('alert').textContent).toMatch(/^This integration needs secrets from a credential reference\..*needs DEMO_API_KEY/);
    const picker = within(dialog).getByLabelText('Credential reference');
    // Removed references are not offered; one in use is offered apart, and marked.
    expect(within(picker).queryByRole('option', { name: new RegExp(CREDENTIAL_IDS.paperOld) })).toBeNull();
    expect(within(picker).getByRole('option', { name: /cred-c-alpha-paper-prod .*\(used by Library-production\)/ })).toBeTruthy();
    await user.selectOptions(picker, CREDENTIAL_IDS.paperUatFile);
    done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Add connection' }));
    await done(2);
    expect(screen.queryByRole('dialog', { name: 'Add a Library demo connection' })).toBeNull();
    const demoPack = screen.getByRole('region', { name: 'Library demo' });
    expect(within(demoPack).getByRole('link', { name: `Credential reference ${CREDENTIAL_IDS.paperUatFile} of Library-uat` })).toBeTruthy();
  });

  it('shows plainly that a reference another connection uses is refused (credential_shared)', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/integrations');
    const opened = mark();
    await user.click(screen.getByRole('button', { name: 'Change Library-test-instance' }));
    await opened(2);
    const dialog = screen.getByRole('dialog', { name: 'Change Library-test-instance' });
    const picker = within(dialog).getByLabelText<HTMLSelectElement>('Credential reference');
    expect(picker.value).toBe('cred-c-alpha-paper-sit');
    await user.selectOptions(picker, 'cred-c-alpha-paper-prod');
    await fill(user, within(dialog).getByLabelText('Reason'), 'Use the production key here');
    const done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Save changes' }));
    await done();
    expect(within(dialog).getByRole('alert').textContent).toBe(
      'Each connection has its own credential reference, and another connection already uses this one. Create a new reference for this connection. connection Library-production already uses credential reference cred-c-alpha-paper-prod; each connection has its own',
    );
  });
});

describe('MCP commands in the catalog', () => {
  it('shows an MCP command’s tool, the flag the gateway sets and its json value as free-form', async () => {
    await renderApp(`/catalog?command=${commandId('forecast', 'get-forecast')}`);
    expect(screen.getByRole('treeitem', { name: /^forecast get-forecast\..*free-form.*MCP tool get_forecast/ })).toBeTruthy();
    const panel = screen.getByRole('dialog', { name: /forecast get-forecast/ });
    expect(within(panel).getByRole('region', { name: 'MCP tool' }).textContent).toMatch(/Calls get_forecast on the Weather server/);
    const outputDir = within(panel).getByRole('row', { name: 'Flag --cache-dir' });
    expect(within(outputDir).getByText('Set by the gateway')).toBeTruthy();
    expect(outputDir.textContent).toMatch(/On every call, to the call's own work folder, removed after the call\. A caller may not give it\./);
    expect(outputDir.textContent).toMatch(/Tool property cache_folder/);
    const query = within(panel).getByRole('row', { name: 'Flag --extras' });
    expect(within(query).getByText('json')).toBeTruthy();
    expect(within(query).getByText('Free-form: not inspected')).toBeTruthy();
    expect(query.textContent).toMatch(/one JSON value: object, checked for that type only/);
    expect(within(panel).getByRole('row', { name: 'Flag --station' }).textContent).toMatch(/Target: site/);
    expect(within(panel).getByRole('row', { name: 'Flag --subscribe' }).textContent).toMatch(/Refused: Not offered: a subscription/);
    expect(within(panel).getByRole('region', { name: 'Free-form command' }).textContent).toMatch(/never reads --extras, so forecast get-forecast is limited by its site only/);
  });

  it('says the target comes from --shelf-id: the flag whose key flag:project names', async () => {
    await renderApp(`/catalog?command=${commandId('paperback', 'list-books')}`);
    const panel = screen.getByRole('dialog', { name: /paperback list-books/ });
    const from = within(panel).getByText('flag:project', { selector: 'code' }).closest('li')!;
    expect(from.textContent).toBe('the --shelf-id flag flag:project');
    expect(within(panel).queryByText(/the --project flag/)).toBeNull();
  });

  it('shows Library’s genre flag as a filter, not a target', async () => {
    await renderApp(`/catalog?command=${commandId('paperback', 'list-books')}`);
    const panel = screen.getByRole('dialog', { name: /paperback list-books/ });
    const lane = within(panel).getByRole('row', { name: 'Flag --genre' }).textContent;
    expect(lane).toMatch(/Tool property genre.*format genre-code/s);
    expect(lane).not.toMatch(/Target:/);
  });


  it('has no such note on other Library commands, and keeps get-feed-token locked', async () => {
    const user = setupUser();
    await renderApp(`/catalog?command=${commandId('paperback', 'get-book')}`);
    const panel = screen.getByRole('dialog', { name: /paperback get-book/ });
    expect(within(panel).queryByRole('region', { name: 'Checks the project only' })).toBeNull();
    const sw = screen.getByRole('switch', { name: 'Enable paperback get-feed-token' });
    expect(sw.getAttribute('aria-disabled')).toBe('true');
    await user.click(sw);
    const vars = screen.getByRole('dialog', { name: /paperback get-feed-token/ });
    expect(within(vars).getByText(/shows a credential \(a token or password\) in its output, so the gateway never lets it be enabled/)).toBeTruthy();
    expect(screen.queryByRole('dialog', { name: 'Enable paperback get-feed-token' })).toBeNull();
  });

  it('shows a glab command as before: a CLI, with no MCP tool, property or note', async () => {
    await renderApp(`/catalog?command=${commandId('glab', 'mr list')}`);
    const item = screen.getByRole('treeitem', { name: /^glab mr list\./ });
    expect(item.getAttribute('aria-label')).toBe('glab mr list. read, low risk, reviewed, enabled.');
    const panel = screen.getByRole('dialog', { name: /glab mr list/ });
    expect(within(panel).queryByRole('region', { name: 'MCP tool' })).toBeNull();
    expect(within(panel).queryByText('MCP tool')).toBeNull();
    expect(within(panel).queryByRole('region', { name: 'Checks the project only' })).toBeNull();
    expect(within(panel).queryByText(/Tool property/)).toBeNull();
    expect(within(panel).getByText('CLI, started with an argument list')).toBeTruthy();
    const repo = within(panel).getByRole('row', { name: 'Flag --repo' });
    expect(repo.textContent).toMatch(/Target: repository/);
    expect(repo.textContent).toMatch(/format project-path/);
  });
});
