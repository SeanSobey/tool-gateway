// targets (decision D56): a request carries a site and, for twg, a Jira project or
// Confluence space inside it. Whitelists and scopes name projects and spaces under their site;
// the simulator and history show both targets. As elsewhere nothing waits on the clock:
// renderApp() and mark() count answered requests.
import { screen, within } from '@testing-library/react';
import { fill, setupUser } from '../test/user';
import { describe, expect, it, vi } from 'vitest';
import { readAll } from '../api/client';
import { TENANT_IDS } from '../api/mock/fixtures';
import { makeMock, renderApp, warmUp } from '../test/render';
import { rowName } from './executions/ExecutionsPage';

await warmUp();

const A = TENANT_IDS.alpha;
const SITE = 'jira.example.test';

async function simulate(user: ReturnType<typeof setupUser>, mark: () => (n?: number) => Promise<void>, line: string) {
  const input = screen.getByLabelText('Command line');
  await user.clear(input);
  await fill(user, input, line);
  const done = mark();
  await user.click(screen.getByRole('button', { name: /Simulate/ }));
  await done();
  return screen.getByRole('region', { name: 'Decision' });
}

describe('whitelists with projects and spaces', () => {
  it('shows project and space entries under their site, with the rule they bring', async () => {
    await renderApp('/policies');
    const inside = screen.getByRole('group', { name: `Inside ${SITE}` });
    expect(within(inside).getByRole('button', { name: `Remove whitelist entry PROJ (project in ${SITE})` })).toBeTruthy();
    expect(within(inside).getByRole('button', { name: `Remove whitelist entry OPS (project in ${SITE})` })).toBeTruthy();
    expect(within(inside).getByRole('button', { name: `Remove whitelist entry * (space in ${SITE})` })).toBeTruthy();
    // The site entry itself is the row the group hangs from, and says its level.
    const siteRow = inside.closest('li')!;
    expect(within(siteRow).getByRole('button', { name: `Remove whitelist entry ${SITE} (site)` })).toBeTruthy();
    expect(within(siteRow).getAllByText(/site · primary/).length).toBe(1);
    // No "*" for projects: a command that names none is refused. "*" for spaces lets it through.
    // What names no project comes from the catalog, and is Jira's only.
    const closed = within(inside).getByText(/A command on jira\.example\.test must name one of these projects\./);
    expect(closed.textContent).toBe(
      `A command on ${SITE} must name one of these projects. One that names no project (a free-form JQL query, jira workitem search, an issue number) is refused unless * is listed for ${SITE}.`,
    );
    expect(closed.textContent).not.toMatch(/CQL|content by id/);
    expect(within(inside).getByText(`* lets through any space of ${SITE}, and a command on ${SITE} that names no space.`)).toBeTruthy();
    // glab entries are not given a level or a parent.
    expect(screen.getByRole('button', { name: 'Remove whitelist entry platform/tooling (repository)' }).closest('.wl-item')!.textContent).not.toMatch(/primary/);
  });

  it('shows the platform’s ceiling for the site the same way', async () => {
    await renderApp('/policies?owner=platform');
    const inside = screen.getByRole('group', { name: `Inside ${SITE}` });
    expect(within(inside).getByRole('button', { name: `Remove whitelist entry * (project in ${SITE})` })).toBeTruthy();
    expect(within(inside).getByRole('button', { name: `Remove whitelist entry * (space in ${SITE})` })).toBeTruthy();
  });

  it('adds a project entry with its parent site', async () => {
    const user = setupUser();
    const client = makeMock();
    const add = vi.spyOn(client, 'addWhitelistEntry');
    const { mark } = await renderApp('/policies', client);
    await user.click(screen.getByRole('button', { name: /Add entry/ }));
    const dialog = screen.getByRole('dialog', { name: 'Add to the whitelist' });
    await user.selectOptions(within(dialog).getByLabelText('Integration'), 'twg');
    // A primary kind asks for no parent.
    expect(within(dialog).queryByLabelText('Parent site')).toBeNull();
    expect(within(dialog).getByRole('option', { name: 'project (inside a site)' })).toBeTruthy();
    await user.selectOptions(within(dialog).getByLabelText('Target kind'), 'project');
    // Choosing a secondary kind asks for the site, and says what entries of this kind do.
    expect(within(dialog).getByRole('note').textContent).toMatch(
      /must name a listed project\. One that names none \(a free-form JQL query, jira workitem search, an issue number\) is refused unless the list holds \* for the site/,
    );
    await user.selectOptions(within(dialog).getByLabelText('Target kind'), 'space');
    expect(within(dialog).getByRole('note').textContent).toMatch(
      /must name a listed space\. One that names none \(a free-form CQL query, confluence content get, confluence search text\) is refused/,
    );
    expect(within(dialog).getByRole('note').textContent).not.toMatch(/JQL|issue number/);
    await user.selectOptions(within(dialog).getByLabelText('Target kind'), 'project');
    await user.type(within(dialog).getByLabelText('Pattern'), 'ENG');
    await fill(user, within(dialog).getByLabelText('Reason'), 'Engineering project for triage');
    await user.click(within(dialog).getByRole('button', { name: 'Add entry' }));
    // No site yet: refused before anything is sent.
    expect(within(dialog).getByRole('alert').textContent).toBe('Name the site this project is in.');
    expect(add).not.toHaveBeenCalled();
    await fill(user, within(dialog).getByLabelText('Parent site'), SITE);
    const done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Add entry' }));
    await done();
    expect(add).toHaveBeenCalledWith(
      { kind: 'tenant', tenantId: A },
      expect.objectContaining({ pack_id: 'twg', target_kind: 'project', pattern: 'ENG', parent_target: SITE }),
    );
    expect(within(screen.getByRole('region', { name: 'Current version' })).getByText('Version 4')).toBeTruthy();
    const inside = screen.getByRole('group', { name: `Inside ${SITE}` });
    expect(within(inside).getByRole('button', { name: `Remove whitelist entry ENG (project in ${SITE})` })).toBeTruthy();
  });

  it('a primary entry is sent with no parent', async () => {
    const user = setupUser();
    const client = makeMock();
    const add = vi.spyOn(client, 'addWhitelistEntry');
    const { mark } = await renderApp('/policies', client);
    await user.click(screen.getByRole('button', { name: /Add entry/ }));
    const dialog = screen.getByRole('dialog', { name: 'Add to the whitelist' });
    await user.selectOptions(within(dialog).getByLabelText('Integration'), 'glab');
    await user.type(within(dialog).getByLabelText('Pattern'), 'group/other');
    await fill(user, within(dialog).getByLabelText('Reason'), 'Another repository for triage');
    const done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Add entry' }));
    await done();
    expect(add.mock.calls[0]![1]).not.toHaveProperty('parent_target');
  });

  it.each([
    ['project', 'abc', /^The gateway refused the pattern: pattern "abc" is not a valid project \(format jira-project\), so no request could name it$/],
    ['space', '12345', /^The gateway refused the pattern: pattern "12345" is all digits, which the backend may read as a space id and so reach another space; use the space's key, or "\*"$/],
    ['space', '~alex', /^The gateway refused the pattern: .*personal spaces are reachable only through "\*"$/],
  ])('shows the server’s invalid_pattern refusal of %s %s with its reason', async (kind, pattern, message) => {
    const user = setupUser();
    const { mark } = await renderApp('/policies');
    await user.click(screen.getByRole('button', { name: /Add entry/ }));
    const dialog = screen.getByRole('dialog', { name: 'Add to the whitelist' });
    await user.selectOptions(within(dialog).getByLabelText('Integration'), 'twg');
    await user.selectOptions(within(dialog).getByLabelText('Target kind'), kind);
    await fill(user, within(dialog).getByLabelText('Parent site'), SITE);
    await user.type(within(dialog).getByLabelText('Pattern'), pattern);
    await fill(user, within(dialog).getByLabelText('Reason'), 'Trying a key the server refuses');
    const done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Add entry' }));
    await done();
    expect(within(dialog).getByRole('alert').textContent).toMatch(message);
    expect(within(screen.getByRole('region', { name: 'Current version' })).getByText('Version 3')).toBeTruthy();
  });

  it('shows the server’s invalid_parent_target refusal with its reason', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/policies');
    await user.click(screen.getByRole('button', { name: /Add entry/ }));
    const dialog = screen.getByRole('dialog', { name: 'Add to the whitelist' });
    await user.selectOptions(within(dialog).getByLabelText('Integration'), 'twg');
    await user.selectOptions(within(dialog).getByLabelText('Target kind'), 'space');
    await fill(user, within(dialog).getByLabelText('Parent site'), 'https://jira.example.test');
    await user.type(within(dialog).getByLabelText('Pattern'), '*');
    await fill(user, within(dialog).getByLabelText('Reason'), 'Trying a site the server refuses');
    const done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Add entry' }));
    await done();
    expect(within(dialog).getByRole('alert').textContent).toBe(
      'The gateway refused the parent target: parent_target "https://jira.example.test" is not a valid site (atlassian-site), so no request could name it',
    );
  });
});

describe('scopes with projects', () => {
  it('shows a scope’s project under its site', async () => {
    await renderApp('/scopes?scope=scp-sam-jira');
    const panel = screen.getByRole('dialog', { name: 'scp-sam-jira' });
    expect(within(panel).getByText(SITE)).toBeTruthy();
    const projects = within(panel).getByRole('group', { name: `projects in ${SITE}` });
    expect(within(projects).getByText('PROJ')).toBeTruthy();
    expect(within(projects).getByText(`project in ${SITE}`)).toBeTruthy();
    expect(within(projects).getByText(/must name one of these projects\. One that names no project \(a free-form JQL query, jira workitem search, an issue number\)/)).toBeTruthy();
  });

  it('creates a scope with a site and a project in it', async () => {
    const user = setupUser();
    const client = makeMock();
    const create = vi.spyOn(client, 'createScope');
    const { mark, settle } = await renderApp('/scopes', client);
    await user.click(screen.getByRole('button', { name: /New scope/ }));
    await settle(); // the form loads the integrations and commands it offers
    const form = screen.getByRole('dialog', { name: 'New scope' });
    await user.selectOptions(within(form).getByLabelText('Integration of command 1'), 'twg');
    await fill(user, within(form).getByLabelText('Command pattern 1'), 'jira workitem get');
    await user.click(within(form).getByRole('button', { name: 'Add a target' }));
    await user.selectOptions(within(form).getByLabelText('Integration of target 1'), 'twg');
    await user.selectOptions(within(form).getByLabelText('Target kind 1'), 'site');
    expect(within(form).queryByLabelText('Parent site of target 1')).toBeNull();
    await fill(user, within(form).getByLabelText('Target pattern 1'), SITE);
    await user.click(within(form).getByRole('button', { name: 'Add a target' }));
    await user.selectOptions(within(form).getByLabelText('Integration of target 2'), 'twg');
    await user.selectOptions(within(form).getByLabelText('Target kind 2'), 'project');
    await fill(user, within(form).getByLabelText('Parent site of target 2'), SITE);
    await user.type(within(form).getByLabelText('Target pattern 2'), 'PROJ');
    const done = mark();
    await user.click(within(form).getByRole('button', { name: 'Create scope' }));
    await done(2);
    expect(create).toHaveBeenCalledWith(
      A,
      expect.objectContaining({
        targets: [
          { pack: 'twg', target_kind: 'site', pattern: SITE },
          { pack: 'twg', target_kind: 'project', pattern: 'PROJ', parent_target: SITE },
        ],
      }),
    );
    expect(screen.getByRole('dialog', { name: 'Scope created: copy its token now' })).toBeTruthy();
    const scopes = await readAll((cursor) => client.listScopes(A, { cursor }));
    const made = scopes.find((s) => s.allowed_commands.some((c) => c.command_pattern === 'jira workitem get') && s.person_id === 'p-alex')!;
    expect(made.allowed_targets).toEqual([
      { pack_id: 'twg', target_kind: 'site', pattern: SITE, parent_target: null },
      { pack_id: 'twg', target_kind: 'project', pattern: 'PROJ', parent_target: SITE },
    ]);
  });

  it('says plainly when a project’s site is not in the scope', async () => {
    const user = setupUser();
    const { mark, settle } = await renderApp('/scopes');
    await user.click(screen.getByRole('button', { name: /New scope/ }));
    await settle(); // the form loads the integrations and commands it offers
    const form = screen.getByRole('dialog', { name: 'New scope' });
    await user.selectOptions(within(form).getByLabelText('Integration of command 1'), 'twg');
    await fill(user, within(form).getByLabelText('Command pattern 1'), 'jira workitem get');
    await user.click(within(form).getByRole('button', { name: 'Add a target' }));
    await user.selectOptions(within(form).getByLabelText('Integration of target 1'), 'twg');
    await user.selectOptions(within(form).getByLabelText('Target kind 1'), 'project');
    await user.type(within(form).getByLabelText('Target pattern 1'), 'PROJ');
    // No site: refused before anything is sent.
    await user.click(within(form).getByRole('button', { name: 'Create scope' }));
    expect(within(form).getByRole('alert').textContent).toBe('twg project: name the site it is in.');
    await fill(user, within(form).getByLabelText('Parent site of target 1'), SITE);
    const done = mark();
    await user.click(within(form).getByRole('button', { name: 'Create scope' }));
    await done();
    expect(within(form).getByRole('alert').textContent).toBe(
      `The gateway refused the parent target: target twg project PROJ in ${SITE} needs the scope to list site ${SITE} too`,
    );
  });

  it('the mock refuses a target listed twice, as the core does', async () => {
    const c = makeMock();
    const cmd = [{ pack: 'twg', command_pattern: 'jira workitem get' }];
    const site = { pack: 'twg', target_kind: 'site', pattern: SITE };
    const proj = { pack: 'twg', target_kind: 'project', pattern: 'PROJ', parent_target: SITE };
    await expect(c.createScope(A, { commands: cmd, targets: [site, proj, proj] })).rejects.toMatchObject({
      status: 422,
      code: 'duplicate',
      message: `target twg project PROJ in ${SITE} is listed twice`,
    });
    await expect(c.createScope(A, { commands: cmd, targets: [site, site] })).rejects.toMatchObject({ code: 'duplicate', message: `target twg site ${SITE} is listed twice` });
    // The site and a project in it are not duplicates of each other.
    await expect(c.createScope(A, { commands: cmd, targets: [site, proj] })).resolves.toBeDefined();
  });

  it('the mock refuses a project outside the session’s whitelists, as the core does', async () => {
    const c = makeMock();
    const cmd = [{ pack: 'twg', command_pattern: 'jira workitem get' }];
    const site = { pack: 'twg', target_kind: 'site', pattern: SITE };
    // Team Alpha lists PROJ and OPS, without "*": neither ENG nor "*" is within it.
    for (const pattern of ['ENG', '*']) {
      await expect(c.createScope(A, { commands: cmd, targets: [site, { pack: 'twg', target_kind: 'project', pattern, parent_target: SITE }] })).rejects.toMatchObject({
        status: 403,
        code: 'wider_than_parent',
      });
    }
    await expect(c.createScope(A, { commands: cmd, targets: [{ ...site, parent_target: 'other.example.test' }] })).rejects.toMatchObject({
      code: 'invalid_parent_target',
    });
  });
});

describe('the simulator with two targets', () => {
  it('shows the project a command names and the entry that let it through', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/policies?view=simulator');
    const result = await simulate(user, mark, `twg jira workitem get --site ${SITE} PROJ-123`);
    expect(within(result).getByText('Allowed')).toBeTruthy();
    // The site, and its entry.
    expect(within(result).getAllByText(SITE, { selector: 'code' })).toHaveLength(2);
    expect(within(result).getByText('Inside the target')).toBeTruthy();
    expect(within(result).getByText('Project whitelist entry')).toBeTruthy();
    // The project, and the entry PROJ that matched it.
    expect(within(result).getAllByText('PROJ', { selector: 'code' })).toHaveLength(2);
    expect(within(result).getByText(`(project in ${SITE})`)).toBeTruthy();
  });

  it('shows a command that names no project, refused under a project whitelist without *', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/policies?view=simulator');
    const result = await simulate(user, mark, `twg jira workitem search --site ${SITE} "login timeout"`);
    expect(within(result).getByText('Denied')).toBeTruthy();
    expect(within(result).getByText('Whitelist')).toBeTruthy();
    expect(within(result).getByText('Names no project')).toBeTruthy();
    // The server's own reason.
    expect(
      within(result).getByText(
        `the tenant whitelist lists projects for site ${SITE}, and twg jira workitem search names no project; only an entry "*" for ${SITE} allows a command that names none`,
      ),
    ).toBeTruthy();
    expect(within(result).getByText(/None: no whitelist lists projects for this site, or the request was denied/)).toBeTruthy();
  });

  it('lets a command that names no space through where the list holds *', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/policies?view=simulator');
    const result = await simulate(user, mark, `twg confluence content get --site ${SITE} 98765`);
    expect(within(result).getByText('Allowed')).toBeTruthy();
    expect(within(result).getByText('Names no space')).toBeTruthy();
    expect(within(result).getByText('Space whitelist entry')).toBeTruthy();
    expect(within(result).getByText('*', { selector: 'code' })).toBeTruthy();
  });

  it('shows a glab command with one target and no second-target rows', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/policies?view=simulator');
    const result = await simulate(user, mark, 'glab mr list --repo group/project');
    expect(within(result).getByText('Allowed')).toBeTruthy();
    expect(within(result).queryByText('Inside the target')).toBeNull();
    expect(within(result).queryByText(/Names no/)).toBeNull();
    expect(within(result).getAllByText(/whitelist entry$/i, { selector: 'dt' })).toHaveLength(1);
  });
});

describe('history with two targets', () => {
  it('the target filter matches either target', async () => {
    const c = makeMock();
    const rows = await readAll((cursor) => c.listExecutions(A, { target: 'eng', cursor }));
    expect(rows.length).toBeGreaterThan(0);
    expect(rows.every((e) => (e.target ?? '').toLowerCase().includes('eng') || (e.secondary_target ?? '').toLowerCase().includes('eng'))).toBe(true);
    // ENG is never a site or a repository here: these rows matched on the space or project.
    expect(rows.some((e) => e.secondary_target === 'ENG' && e.target === SITE)).toBe(true);
  });

  it('lists both targets and says the filter matches either', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/executions');
    expect(screen.getByText(/Matches either target/)).toBeTruthy();
    expect(screen.getByLabelText('Either target contains')).toBeTruthy();
    let done = mark();
    await user.click(screen.getByRole('button', { name: 'All' }));
    await done();
    done = mark();
    await user.selectOptions(screen.getByLabelText('Integration'), 'twg');
    await done();
    const table = screen.getByRole('table');
    const cells = within(table).getAllByText(SITE);
    expect(cells.length).toBeGreaterThan(0);
    for (const cell of cells) expect(cell.closest('td')!.querySelector('.ex-secondary')!.textContent).toMatch(/^(project|space) [A-Z]+$|^no (project|space)$/);
  });

  it('names both targets in each row for screen readers, and only the target for glab', async () => {
    const c = makeMock();
    const all = await readAll((cursor) => c.listExecutions(A, { cursor }));
    const named = all.find((e) => e.pack_id === 'twg' && e.secondary_target && e.command_path);
    const none = all.find((e) => e.pack_id === 'twg' && e.secondary_target_kind && !e.secondary_target && e.command_path);
    const glab = all.find((e) => e.pack_id === 'glab' && e.target && e.command_path);
    expect(named && none && glab).toBeTruthy();
    expect(rowName(named!)).toBe(`twg ${named!.command_path} on ${SITE}, ${named!.secondary_target_kind} ${named!.secondary_target}`);
    expect(rowName(none!)).toBe(`twg ${none!.command_path} on ${SITE}, names no ${none!.secondary_target_kind}`);
    expect(rowName(glab!)).toBe(`glab ${glab!.command_path} on ${glab!.target}`);
    // And on the screen.
    const user = setupUser();
    const { mark } = await renderApp('/executions', c);
    let done = mark();
    await user.click(screen.getByRole('button', { name: 'All' }));
    await done();
    done = mark();
    await user.selectOptions(screen.getByLabelText('Integration'), 'twg');
    await done();
    const rows = within(screen.getByRole('table')).getAllByRole('row').slice(1);
    expect(rows.length).toBeGreaterThan(0);
    // A row the grammar refused has no command, so no target either.
    const inGrammar = rows.filter((row) => !row.getAttribute('aria-label')!.includes('(not in grammar)'));
    expect(inGrammar.length).toBeGreaterThan(0);
    for (const row of inGrammar) {
      expect(row.getAttribute('aria-label')).toMatch(/^twg [a-z ]+ on jira\.example\.test, (project [A-Z]+|space [A-Z]+|names no (project|space)) at .+\. Open details\.$/);
    }
  });

  it('shows both targets and both whitelist entries of an execution', async () => {
    const c = makeMock();
    const all = await readAll((cursor) => c.listExecutions(A, { pack_id: 'twg', cursor }));
    // A call whose site, project or space, and entry for it all differ, so each value can be
    // found once (the fixtures pin such calls; fixtures.test.ts checks them at any hour). With
    // an entry that is exactly the project, both would show the same text.
    let ex: Awaited<ReturnType<typeof c.getExecution>> | undefined;
    for (const e of all.filter((x) => x.target === SITE && x.secondary_target && x.secondary_whitelist_entry_id)) {
      const d = await c.getExecution(A, e.id);
      if (d.secondary_whitelist_entry && d.secondary_whitelist_entry.pattern !== e.secondary_target) {
        ex = d;
        break;
      }
    }
    expect(ex).toBeDefined();
    await renderApp(`/executions?id=${ex!.id}`, c);
    const panel = screen.getByRole('dialog', { name: 'Execution details' });
    const kind = ex!.secondary_target_kind!;
    const entryLabel = `${kind[0]!.toUpperCase()}${kind.slice(1)} whitelist entry`;
    /** The value next to a label in the details. */
    const valueOf = (label: string) => within(panel).getByText(label, { selector: 'dt' }).nextElementSibling as HTMLElement;
    expect(within(panel).getByText('Inside the target')).toBeTruthy();
    expect(within(valueOf('Inside the target')).getByText(ex!.secondary_target!, { selector: 'code' })).toBeTruthy();
    expect(within(panel).getAllByText(SITE, { selector: 'code' }).length).toBeGreaterThanOrEqual(2); // the target and its entry
    expect(within(panel).getByText(entryLabel)).toBeTruthy();
    expect(within(valueOf(entryLabel)).getByText(ex!.secondary_whitelist_entry!.pattern, { selector: 'code' })).toBeTruthy();
    expect(within(panel).getByText(new RegExp(`${kind} in ${SITE.replace(/\./g, '\\.')}`))).toBeTruthy();
  });

  it('shows a glab execution with one target and no second-target rows', async () => {
    const c = makeMock();
    const all = await readAll((cursor) => c.listExecutions(A, { pack_id: 'glab', command_path: 'mr list', decision: 'allow', cursor }));
    expect(all.length).toBeGreaterThan(0);
    expect(all.every((e) => e.secondary_target_kind === null && e.secondary_target === null && e.secondary_whitelist_entry_id === null)).toBe(true);
    await renderApp(`/executions?id=${all[0]!.id}`, c);
    const panel = screen.getByRole('dialog', { name: 'Execution details' });
    expect(within(panel).getByText('Whitelist entry')).toBeTruthy();
    expect(within(panel).queryByText('Inside the target')).toBeNull();
    expect(within(panel).queryByText(/(Project|Space) whitelist entry/)).toBeNull();
  });
});

describe('the catalog says where a command’s project or space comes from', () => {
  it.each([
    ['cmd-017-twg-jira-workitem-get', 'twg jira workitem get', /^project: from the issue key argument \(id\): PROJ-123 names PROJ, an issue number names none$/],
    ['cmd-021-twg-confluence-content-list', 'twg confluence content list', /^space: from --space \(required\)$/],
    ['cmd-020-twg-confluence-content-get', 'twg confluence content get', /^names no space: refused under a space whitelist without \*$/],
  ])('%s', async (id, name, text) => {
    await renderApp(`/catalog?command=${id}`);
    const panel = screen.getByRole('dialog', { name: new RegExp(name) });
    expect(within(panel).getByText('Inside the site')).toBeTruthy();
    expect(within(panel).getByText(text)).toBeTruthy();
  });

  it('shows nothing of the kind for a glab command', async () => {
    await renderApp('/catalog?command=cmd-004-glab-repo-view');
    const panel = screen.getByRole('dialog', { name: /glab repo view/ });
    expect(within(panel).queryByText(/^Inside the/)).toBeNull();
  });
});
