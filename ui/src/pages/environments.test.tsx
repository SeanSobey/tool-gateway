// D81 to D83: the Environments screen (platform administrators only), the environment
// pickers (labels shown, ids sent, active ones only, in position order) and displays of a
// stored environment (its label, with a Retired badge for a retired one). As elsewhere nothing
// waits on the clock: mark() counts answered requests. Every value here is invented.
import { screen, within } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { TENANT_IDS } from '../api/mock/fixtures';
import { MockApiClient } from '../api/mock/mockClient';
import { makeMock, renderApp, warmUp } from '../test/render';
import { fill, setupUser } from '../test/user';

await warmUp();

const A = TENANT_IDS.alpha;
const as = (actorId: string) => new MockApiClient({ latency: [0, 0], liveTraffic: false, actorId });
const WHY = 'Environment change for the e2e test';

/** The labels of the active environments' rows, in order. */
function activeLabels(): string[] {
  const table = screen.getByRole('table', { name: 'Active environments, in order' });
  return within(table)
    .getAllByRole('row')
    .slice(1)
    .map((r) => r.getAttribute('aria-label') ?? '');
}

/** Opens an environment's Manage drawer and presses one of its action buttons. */
async function manage(user: ReturnType<typeof setupUser>, label: string, action: string) {
  await user.click(screen.getByRole('button', { name: `Manage ${label}` }));
  const drawer = await screen.findByRole('dialog', { name: label });
  await user.click(within(drawer).getByRole('button', { name: action }));
}

/** Sends the open dialog with a reason; resolves when the answers are in. */
async function confirm(user: ReturnType<typeof setupUser>, mark: () => (n?: number) => Promise<void>, dialogName: string | RegExp, button: string) {
  const dialog = screen.getByRole('dialog', { name: dialogName });
  await fill(user, within(dialog).getByLabelText('Reason'), WHY);
  const done = mark();
  await user.click(within(dialog).getByRole('button', { name: button }));
  await done(1);
  return dialog;
}

describe('the Environments screen', () => {
  it('lists the environments in order with their ids, and adds, relabels and moves one', async () => {
    const user = setupUser();
    const client = makeMock();
    const { mark } = await renderApp('/environments', client);
    expect(screen.getByRole('heading', { name: 'Environments', level: 1 })).toBeTruthy();
    expect(activeLabels()).toEqual(['dev', 'sit', 'uat', 'prod']);
    const prod = screen.getByRole('row', { name: 'prod' });
    expect(within(prod).getByText('env-prod')).toBeTruthy();
    expect(within(prod).getByText('Production')).toBeTruthy();
    await user.click(within(prod).getByRole('button', { name: 'Copy the id of prod' }));
    expect(await navigator.clipboard.readText()).toBe('env-prod');

    // Add: the core makes the id.
    await user.click(screen.getByRole('button', { name: /Add an environment/ }));
    let dialog = screen.getByRole('dialog', { name: 'Add an environment' });
    await fill(user, within(dialog).getByLabelText('Label'), 'qa');
    await fill(user, within(dialog).getByLabelText('Description'), 'the test team’s box');
    await confirm(user, mark, 'Add an environment', 'Add environment');
    expect(activeLabels()).toEqual(['dev', 'sit', 'uat', 'prod', 'qa']);
    const qa = (await client.listEnvironments()).items.find((e) => e.label === 'qa')!;
    expect(qa.id).toMatch(/^[a-z0-9]{10}$/);
    expect(within(screen.getByRole('row', { name: 'qa' })).getByText(qa.id)).toBeTruthy();

    // A label another active environment has, case aside: refused in plain words, dialog open.
    await manage(user, 'qa', 'Change the label of qa');
    dialog = screen.getByRole('dialog', { name: 'Change the label of qa' });
    const label = within(dialog).getByLabelText('Label');
    await user.clear(label);
    await fill(user, label, 'UAT');
    await confirm(user, mark, 'Change the label of qa', 'Save');
    expect(within(dialog).getByRole('alert').textContent).toMatch(/^Another active environment already has that label.*uat \(env-uat\)/);
    await user.clear(label);
    await fill(user, label, 'QA');
    await confirm(user, mark, 'Change the label of qa', 'Save');
    expect(screen.queryByRole('dialog', { name: 'Change the label of qa' })).toBeNull();
    expect(activeLabels()).toEqual(['dev', 'sit', 'uat', 'prod', 'QA']);

    // Move: up one place.
    await user.click(screen.getByRole('button', { name: 'Move QA up' }));
    await confirm(user, mark, 'Move QA up', 'Move');
    expect(activeLabels()).toEqual(['dev', 'sit', 'uat', 'QA', 'prod']);
    expect((screen.getByRole('button', { name: 'Move dev up' }) as HTMLButtonElement).disabled).toBe(true);

    // Every change is in the audit log at the platform level.
    const audit = (await client.listAllAudit({ limit: 50 })).items.map((e) => e.action);
    expect(audit).toEqual(expect.arrayContaining(['environment.create', 'environment.label', 'environment.move']));
  });

  it('refuses to retire an environment in use, with the counts; retires an unused one into the collapsed Retired section', async () => {
    const user = setupUser();
    const client = makeMock();
    const qa = await client.createEnvironment({ label: 'qa', reason: WHY });
    const { mark } = await renderApp('/environments', client);

    await manage(user, 'uat', 'Retire uat');
    const dialog = await confirm(user, mark, 'Retire uat', 'Retire environment');
    const alert = within(dialog).getByRole('alert').textContent ?? '';
    expect(alert).toMatch(/^The environment is still in use, so it was not retired/);
    expect(alert).toMatch(/\d+ active connections \(tenant Team Alpha\)/);
    expect(alert).toMatch(/whitelist entries in current policy versions/);
    await user.click(within(dialog).getByRole('button', { name: 'Cancel' }));
    expect(activeLabels()).toContain('uat');

    await manage(user, 'qa', 'Retire qa');
    await confirm(user, mark, 'Retire qa', 'Retire environment');
    expect(activeLabels()).not.toContain('qa');
    const retired = screen.getByRole('region', { name: 'Retired environments' });
    const details = retired.querySelector('details')!;
    expect(details.open).toBe(false);
    expect(within(retired).getByText(/Retired \(1\)/)).toBeTruthy();
    expect(within(retired).getByRole('listitem', { name: 'qa, retired' }).textContent).toContain(qa.id);
    // Never changed again.
    await expect(client.labelEnvironment(qa.id, { label: 'qa2', reason: WHY })).rejects.toMatchObject({ status: 409, code: 'environment_retired' });
    // Its label may be used again.
    await expect(client.createEnvironment({ label: 'QA', reason: WHY })).resolves.toMatchObject({ label: 'QA', status: 'active' });
  });

  it('the Manage drawer shows the environment and its four actions', async () => {
    const user = setupUser();
    await renderApp('/environments', makeMock());
    await user.click(screen.getByRole('button', { name: 'Manage prod' }));
    const drawer = await screen.findByRole('dialog', { name: 'prod' });
    expect(within(drawer).getByText('env-prod')).toBeTruthy();
    expect(within(drawer).getAllByText('Production')).toHaveLength(2); // the term and the badge
    expect(within(drawer).getByText('Active')).toBeTruthy();
    expect(within(drawer).getByRole('button', { name: 'Copy the id of prod' })).toBeTruthy();
    for (const name of ['Change the label of prod', 'Describe prod', 'Mark prod as not production', 'Retire prod']) {
      expect(within(drawer).getByRole('button', { name })).toBeTruthy();
    }
    // The row itself keeps only Manage and the two move buttons.
    const row = screen.getByRole('row', { name: 'prod' });
    expect(within(row).queryByRole('button', { name: 'Retire prod' })).toBeNull();
  });

  it('Up and Down are icon buttons with names and tooltips; the ends are disabled', async () => {
    await renderApp('/environments', makeMock());
    const up = screen.getByRole('button', { name: 'Move sit up' }) as HTMLButtonElement;
    const down = screen.getByRole('button', { name: 'Move sit down' }) as HTMLButtonElement;
    expect(up.title).toBe('Move sit up');
    expect(down.title).toBe('Move sit down');
    expect(up.textContent).toBe('');
    expect((screen.getByRole('button', { name: 'Move dev up' }) as HTMLButtonElement).disabled).toBe(true);
    expect((screen.getByRole('button', { name: 'Move prod down' }) as HTMLButtonElement).disabled).toBe(true);
  });

  it('the mock refuses as the core does', async () => {
    const client = makeMock();
    await expect(client.createEnvironment({ label: 'qa', reason: 'short' })).rejects.toMatchObject({ status: 422, code: 'reason_required' });
    await expect(client.createEnvironment({ label: 'env-dev', reason: WHY })).rejects.toMatchObject({ status: 422, code: 'invalid_label' });
    await expect(client.createEnvironment({ label: 'Dev', reason: WHY })).rejects.toMatchObject({ status: 409, code: 'label_taken' });
    await expect(client.createEnvironment({ label: 'a\u202Eb', reason: WHY })).rejects.toMatchObject({ status: 422, code: 'invalid_label' });
    await expect(client.createEnvironment({ label: 'x'.repeat(65), reason: WHY })).rejects.toMatchObject({ status: 422, code: 'invalid_label' });
    await expect(client.labelEnvironment('dev', { label: 'Development', reason: WHY })).rejects.toMatchObject({ status: 404, code: 'environment_not_found' });
    await expect(client.setEnvironmentProduction('env-prod', { is_production: true, reason: WHY })).rejects.toMatchObject({ status: 409, code: 'unchanged' });
    await expect(client.moveEnvironment('env-dev', { position: 9, reason: WHY })).rejects.toMatchObject({ status: 422, code: 'invalid_position' });
    await expect(as('p-riley').createEnvironment({ label: 'qa', reason: WHY })).rejects.toMatchObject({ status: 403, code: 'forbidden' });
    // Anyone signed in reads the list.
    await expect(as('p-sam').listEnvironments({ status: 'active' })).resolves.toMatchObject({ items: expect.arrayContaining([expect.objectContaining({ label: 'dev' })]) });
  });
});

describe('who sees the Environments screen', () => {
  for (const [who, actor] of [
    ['a tenant administrator', 'p-riley'],
    ['a member', 'p-sam'],
  ] as const) {
    it(`is hidden from ${who}, and says so at its address`, async () => {
      const client = as(actor);
      const create = vi.spyOn(client, 'createEnvironment');
      await renderApp('/environments', client);
      const nav = screen.getByRole('navigation', { name: 'Areas' });
      expect(within(nav).queryByRole('link', { name: /Environments/ })).toBeNull();
      expect(screen.getByText('Platform administrators only')).toBeTruthy();
      expect(screen.queryByRole('button', { name: /Add an environment/ })).toBeNull();
      expect(create).not.toHaveBeenCalled();
    });
  }

  it('is in the navigation for a platform administrator', async () => {
    await renderApp('/');
    const nav = screen.getByRole('navigation', { name: 'Areas' });
    expect(within(nav).getByRole('link', { name: /Environments/ })).toBeTruthy();
  });
});

describe('environment pickers and displays', () => {
  it('a picker shows labels of active environments in order and sends the id', async () => {
    const user = setupUser();
    const client = makeMock();
    await client.labelEnvironment('env-dev', { label: 'Development', reason: WHY });
    const old = await client.createEnvironment({ label: 'old-lab', reason: WHY });
    await client.retireEnvironment(old.id, WHY);
    await client.moveEnvironment('env-prod', { position: 1, reason: WHY });
    const create = vi.spyOn(client, 'createConnection');
    const { mark } = await renderApp('/integrations', client);
    const opened = mark();
    await user.click(screen.getByRole('button', { name: 'Add a Grafana connection' }));
    await opened(1);
    const dialog = screen.getByRole('dialog', { name: 'Add a Grafana connection' });
    const select = within(dialog).getByLabelText('Environment') as HTMLSelectElement;
    expect([...select.options].map((o) => o.textContent)).toEqual(['None', 'prod (production)', 'Development', 'sit', 'uat']);
    expect([...select.options].map((o) => o.value)).toEqual(['', 'env-prod', 'env-dev', 'env-sit', 'env-uat']);
    await user.selectOptions(select, 'Development');
    await user.type(within(dialog).getByLabelText('Name'), 'Grafana-dev');
    await fill(user, within(dialog).getByLabelText('Upstream host'), 'grafana-dev.example.test');
    await user.selectOptions(within(dialog).getByLabelText('Backend version'), 'bv-gcx-191');
    const refs = within(dialog).getByLabelText('Credential reference') as HTMLSelectElement;
    await user.selectOptions(refs, [...refs.options].find((o) => o.value)!.value);
    await fill(user, within(dialog).getByLabelText('Reason'), 'Dev dashboards for the team');
    const done = mark();
    await user.click(within(dialog).getByRole('button', { name: 'Add connection' }));
    await done(1);
    expect(create).toHaveBeenCalledWith(A, expect.objectContaining({ environment_id: 'env-dev' }));
  });

  it('a connection in a retired environment shows its label with a Retired badge', async () => {
    const client = makeMock();
    const lab = await client.createEnvironment({ label: 'old-lab', reason: WHY });
    const c = await client.createConnection(A, { pack_id: 'sf', name: 'Salesforce-lab', upstream_url: 'lab-org.salesforce.example.test', environment_id: lab.id, reason: WHY });
    expect(c.environment).toEqual({ id: lab.id, label: 'old-lab', status: 'active' });
    await expect(client.retireEnvironment(lab.id, WHY)).rejects.toMatchObject({ code: 'environment_in_use' });
    await client.disableConnection(A, c.id, WHY);
    await client.retireEnvironment(lab.id, WHY);
    await renderApp('/integrations', client);
    const row = screen.getByText('Salesforce-lab').closest('tr')!;
    expect(within(row).getByText('old-lab')).toBeTruthy();
    expect(within(row).getByText('Retired')).toBeTruthy();
    // Another connection's environment, active, has no such badge.
    const uat = screen.getByText('Salesforce-uat').closest('tr')!;
    expect(within(uat).getByText('uat')).toBeTruthy();
    expect(within(uat).queryByText('Retired')).toBeNull();
  });
});
