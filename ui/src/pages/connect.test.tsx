// The "Add connection" page (D71 to D73) against the mock's onboarding routes: the full
// flow, reruns, a failed step and a refused secret and their recovery, nothing preselected, an
// environment required where the pack has them, m365 refused in docker mode, the help link's
// attributes, Replace secret, and no secret anywhere but the body of its one PUT. As elsewhere
// nothing waits on the clock: mark() counts answered requests. Every value here is invented.
import { screen, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { TENANT_IDS } from '../api/mock/fixtures';
import type { MockApiClient } from '../api/mock/mockClient';
import { MOCK_ONBOARDING } from '../api/mock/onboarding';
import { makeMock, renderApp, warmUp } from '../test/render';
import { fill, setupUser } from '../test/user';

await warmUp();

const A = TENANT_IDS.alpha;
const SECRET = 'invented-Token-8wQz3';
const REASON = 'Rundeck reads for the on-call rota';

/** Every method call on the mock, with its arguments as JSON: where a value went. */
function record(client: MockApiClient): { op: string; args: string }[] {
  const calls: { op: string; args: string }[] = [];
  const proto = Object.getPrototypeOf(client) as Record<string, unknown>;
  for (const name of Object.getOwnPropertyNames(proto)) {
    const d = Object.getOwnPropertyDescriptor(proto, name);
    if (name === 'constructor' || typeof d?.value !== 'function') continue;
    const orig = d.value as (...a: unknown[]) => unknown;
    (client as unknown as Record<string, unknown>)[name] = (...a: unknown[]) => {
      calls.push({ op: name, args: JSON.stringify(a) });
      return orig.apply(client, a);
    };
  }
  return calls;
}

const region = (name: string) => screen.getByRole('region', { name });

/**
 * Where a value sits in React's own memory: walks the fibre tree of every root rendered into
 * the page (the `__reactContainer$...` key of its container) and searches each fibre's
 * memoizedState (hook state and refs) and memoizedProps, following objects, arrays, maps and
 * sets once each (cycles are cut). DOM nodes are left to the DOM checks. Returns the path to
 * the first string that holds the value, or null. It finds what the DOM cannot show: a value
 * kept in state, or in a ref that is never rendered.
 */
function findInFibres(value: string): string | null {
  const seen = new WeakSet<object>();
  const search = (root: unknown, label: string): string | null => {
    const stack: [unknown, string][] = [[root, label]];
    while (stack.length) {
      const [v, path] = stack.pop()!;
      if (typeof v === 'string') {
        if (v.includes(value)) return path;
        continue;
      }
      if (!v || typeof v !== 'object' || seen.has(v)) continue;
      seen.add(v);
      if (v instanceof Node) continue;
      if (v instanceof Map) {
        for (const [k, x] of v) stack.push([k, `${path}<key>`], [x, `${path}.get(${String(k)})`]);
        continue;
      }
      if (v instanceof Set) {
        for (const x of v) stack.push([x, `${path}<item>`]);
        continue;
      }
      for (const k of Object.keys(v)) {
        try {
          stack.push([(v as Record<string, unknown>)[k], `${path}.${k}`]);
        } catch {
          // a getter that throws holds nothing to find
        }
      }
    }
    return null;
  };
  type Fibre = { child: Fibre | null; sibling: Fibre | null; memoizedState: unknown; memoizedProps: unknown; type: unknown };
  const nameOf = (f: Fibre) => (typeof f.type === 'function' ? (f.type as { name?: string }).name || 'anonymous' : typeof f.type === 'string' ? f.type : 'fibre');
  let roots = 0;
  for (const el of Array.from(document.body.children)) {
    const key = Object.keys(el).find((k) => k.startsWith('__reactContainer$'));
    if (!key) continue;
    roots += 1;
    const fibres: Fibre[] = [(el as unknown as Record<string, Fibre>)[key]!];
    while (fibres.length) {
      const f = fibres.pop()!;
      const hit = search(f.memoizedState, `${nameOf(f)}.memoizedState`) ?? search(f.memoizedProps, `${nameOf(f)}.memoizedProps`);
      if (hit) return hit;
      if (f.child) fibres.push(f.child);
      if (f.sibling) fibres.push(f.sibling);
    }
  }
  if (roots === 0) throw new Error('findInFibres: no React root in the page');
  return null;
}

async function choose(user: ReturnType<typeof setupUser>, mark: () => (n?: number) => Promise<void>, pack: string, env?: string, host?: string) {
  let done = mark();
  await user.selectOptions(screen.getByLabelText('Integration'), pack);
  await done();
  if (env) {
    done = mark();
    await user.selectOptions(screen.getByLabelText('Environment'), env);
    await done();
  }
  if (host) {
    await fill(user, screen.getByLabelText('Host'), host);
    done = mark();
    await user.tab();
    await done();
  }
}

describe('the Add connection page', () => {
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

  /** Everywhere the value must not be once the requests have settled. */
  function expectGone(client: MockApiClient, qc: { getQueryCache(): { getAll(): { state: unknown; queryKey: unknown }[] }; getMutationCache(): { getAll(): { state: unknown }[] } }) {
    expect(document.body.innerHTML).not.toContain(SECRET);
    for (const el of document.querySelectorAll<HTMLInputElement | HTMLTextAreaElement>('input, textarea')) expect(el.value).not.toContain(SECRET);
    const storage = [localStorage, sessionStorage].flatMap((s) => Object.keys(s).map((k) => `${k}=${s.getItem(k)}`)).join('\n');
    expect(storage).not.toContain(SECRET);
    expect(document.cookie).not.toContain(SECRET);
    expect(window.location.href).not.toContain(SECRET);
    expect(JSON.stringify((client as unknown as { db: unknown }).db)).not.toContain(SECRET);
    expect(JSON.stringify(qc.getQueryCache().getAll().map((q) => [q.queryKey, q.state]))).not.toContain(SECRET);
    expect(JSON.stringify(qc.getMutationCache().getAll().map((m) => m.state))).not.toContain(SECRET);
    expect(logged.join('\n')).not.toContain(SECRET);
    // React's own memory: state, refs and props of every component, rendered or not.
    expect(findInFibres(SECRET)).toBeNull();
  }

  it('finds a value in the fibre tree that no screen shows', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/connect');
    await choose(user, mark, 'rd', 'dev');
    expect(findInFibres(SECRET)).toBeNull();
    // A reason is held in React state only (a controlled field), and the walk finds it there.
    await fill(user, within(region('3. Secrets and apply')).getByLabelText('Reason'), `kept ${SECRET} in state`);
    expect(findInFibres(SECRET)).not.toBeNull();
  });

  it('shows each integration’s own example host in the host field', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/connect');
    await choose(user, mark, 'rd', 'dev');
    expect(screen.getByLabelText('Host').getAttribute('placeholder')).toBe('rundeck.example.test');
    await choose(user, mark, 'glab');
    expect(screen.getByLabelText('Host').getAttribute('placeholder')).toBe('gitlab.example.test');
    await choose(user, mark, 'twg');
    expect(screen.getByLabelText('Host').getAttribute('placeholder')).toBe('jira.example.test');
  });

  it('is in the navigation and on the Integrations screen', async () => {
    const user = setupUser();
    const { settle } = await renderApp('/integrations');
    expect(within(screen.getByRole('navigation', { name: 'Areas' })).getByRole('link', { name: /Add connection/ })).toBeTruthy();
    await user.click(within(screen.getByRole('main')).getByRole('link', { name: 'Add connection' }));
    await settle();
    expect(screen.getByRole('heading', { name: 'Add connection', level: 1 })).toBeTruthy();
    // Integrations without an onboarding block are not offered.
    const dataview = within(screen.getByLabelText('Integration')).getByRole('option', { name: /dataview/ }) as HTMLOptionElement;
    expect(dataview.disabled).toBe(true);
  });

  it('sets up an integration end to end, and the secret goes only in the body of its one PUT', async () => {
    const user = setupUser();
    const client = makeMock();
    const calls = record(client);
    const { mark, qc } = await renderApp('/connect', client);
    await choose(user, mark, 'rd', 'dev', 'rundeck.example.test');

    const plan = region('2. The plan');
    expect(within(plan).getByRole('list', { name: 'What applying would do' }).textContent).toMatch(/Credential reference.*Will be done.*a new os_store reference supplying RD_TOKEN/s);
    const setup = region('3. Secrets and apply');
    const field = within(setup).getByLabelText<HTMLInputElement>('Value of RD_TOKEN');
    expect(field.type).toBe('password');
    expect(field.getAttribute('autocomplete')).toBe('new-password');
    await fill(user, field, SECRET);
    await fill(user, within(setup).getByLabelText('Reason'), REASON);
    const done = mark();
    await user.click(within(setup).getByRole('button', { name: 'Apply and set the secrets' }));
    await done(2);
    expect(field.value).toBe('');
    expect(within(setup).getByText(/^Set RD_TOKEN\./)).toBeTruthy();
    expect(within(setup).getByRole('list', { name: 'What applying did' }).textContent).toMatch(/Connection.*Done.*connection rd-dev on rundeck\.example\.test/s);
    expect(within(setup).queryByLabelText('Value of RD_TOKEN')).toBeNull();

    // The secret is in exactly one request: the PUT's body, never its address.
    const holding = calls.filter((c) => c.args.includes(SECRET));
    expect(holding.map((c) => c.op)).toEqual(['setCredentialSecret']);
    const [tenant, ref, variable, body] = JSON.parse(holding[0]!.args) as [string, string, string, { value: string; reason: string }];
    expect([tenant, variable, body]).toEqual([A, 'RD_TOKEN', { value: SECRET, reason: REASON }]);
    expect(ref).not.toContain(SECRET);
    const apply = calls.find((c) => c.op === 'applyOnboarding')!;
    // The picker shows the label and sends the id (D83).
    expect(JSON.parse(apply.args)[1]).toMatchObject({ pack_id: 'rd', environment: 'env-dev', host: 'rundeck.example.test', via: 'ui', reason: REASON });

    // Verify, then where it stands.
    const verify = region('5. Verify');
    let v = mark();
    await user.click(within(verify).getByRole('button', { name: 'Run verify' }));
    await v();
    const result = within(verify).getByRole('status', { name: 'Verify result' });
    expect(result.textContent).toMatch(/Healthy/);
    expect(result.textContent).toMatch(/Exit code0/);
    expect(result.textContent).toMatch(/gateway 12 ms, backend 840 ms/);
    expect(within(result).getByRole('link', { name: /^execution / })).toBeTruthy();
    expect(region('6. Where it stands').textContent).toMatch(/Connected/);
    expectGone(client, qc);
  });

  it('runs again without changing what is there', async () => {
    const user = setupUser();
    const client = makeMock();
    const { mark } = await renderApp('/connect', client);
    await choose(user, mark, 'rd', 'dev', 'rundeck.example.test');
    const setup = region('3. Secrets and apply');
    await fill(user, within(setup).getByLabelText('Value of RD_TOKEN'), SECRET);
    await fill(user, within(setup).getByLabelText('Reason'), REASON);
    let done = mark();
    await user.click(within(setup).getByRole('button', { name: 'Apply and set the secrets' }));
    await done(2);
    const versions = (await client.listPolicyVersions({ kind: 'tenant', tenantId: A })).items.length;
    done = mark();
    await user.click(within(setup).getByRole('button', { name: 'Apply again' }));
    await done();
    const steps = within(setup).getByRole('list', { name: 'What applying did' });
    for (const id of ['credential', 'connection', 'enable', 'rule']) expect(steps.querySelector(`[data-step="${id}"]`)!.getAttribute('data-state')).toBe('exists');
    expect((await client.listPolicyVersions({ kind: 'tenant', tenantId: A })).items.length).toBe(versions);
    expect((await client.listConnections(A, { limit: 200 })).items.filter((c) => c.pack_id === 'rd')).toHaveLength(1);
  });

  it('asks for an environment for an integration with environments, and sends nothing without one', async () => {
    const user = setupUser();
    const client = makeMock();
    const calls = record(client);
    const { mark } = await renderApp('/connect', client);
    await choose(user, mark, 'rd', undefined, 'rundeck.example.test');
    expect(screen.getByText('Choose an environment.')).toBeTruthy();
    const setup = region('3. Secrets and apply');
    await fill(user, within(setup).getByLabelText('Reason'), REASON);
    await user.click(within(setup).getByRole('button', { name: /^Apply/ }));
    expect(within(setup).getByRole('list', { name: 'Before applying' }).textContent).toMatch(/Choose an environment first\./);
    expect(calls.some((c) => c.op === 'applyOnboarding')).toBe(false);
  });

  it('asks for a secret typed as only spaces, as for an empty one (D134), and sends nothing', async () => {
    const user = setupUser();
    const client = makeMock();
    const calls = record(client);
    const { mark } = await renderApp('/connect', client);
    await choose(user, mark, 'rd', 'dev', 'rundeck.example.test');
    const setup = region('3. Secrets and apply');
    await fill(user, within(setup).getByLabelText('Value of RD_TOKEN'), '  ');
    await fill(user, within(setup).getByLabelText('Reason'), REASON);
    await user.click(within(setup).getByRole('button', { name: 'Apply and set the secrets' }));
    expect(within(setup).getByRole('alert').textContent).toBe('Type the value of RD_TOKEN.');
    expect(calls.some((c) => c.op === 'applyOnboarding' || c.op === 'setCredentialSecret')).toBe(false);
  });

  it('shows a failed step, then recovers when it is fixed', async () => {
    const user = setupUser();
    const client = makeMock();
    const { mark } = await renderApp('/connect', client);
    await choose(user, mark, 'rd', 'dev', 'rundeck.example.test');
    await fill(user, screen.getByLabelText('Connection name (optional)'), 'GitLab');
    const setup = region('3. Secrets and apply');
    await fill(user, within(setup).getByLabelText('Value of RD_TOKEN'), SECRET);
    await fill(user, within(setup).getByLabelText('Reason'), REASON);
    let done = mark();
    await user.click(within(setup).getByRole('button', { name: 'Apply and set the secrets' }));
    await done();
    expect(within(setup).getByText('A step failed')).toBeTruthy();
    const steps = within(setup).getByRole('list', { name: 'What applying did' });
    expect(steps.querySelector('[data-step="connection"]')!.textContent).toMatch(/Failed.*That name is already taken/s);
    expect(steps.querySelector('[data-step="credential"]')!.getAttribute('data-state')).toBe('skipped');
    expect(within(setup).getByText('Nothing typed was sent, because a step failed. Type the secrets again when you apply again.')).toBeTruthy();
    expect(within(setup).queryByText(/were set before/)).toBeNull();
    // Nothing was sent: the value was emptied and asked for again.
    const field = within(setup).getByLabelText<HTMLInputElement>('Value of RD_TOKEN');
    expect(field.value).toBe('');
    await user.clear(screen.getByLabelText('Connection name (optional)'));
    await fill(user, screen.getByLabelText('Connection name (optional)'), 'Rundeck-dev');
    await fill(user, field, SECRET);
    done = mark();
    await user.click(within(setup).getByRole('button', { name: 'Apply and set the secrets' }));
    await done(2);
    expect(within(setup).getByText('Applied')).toBeTruthy();
    expect(within(setup).getByText(/^Set RD_TOKEN\./)).toBeTruthy();
  });

  it('keeps the connection when the store refuses a secret, and sets it when asked again', async () => {
    const user = setupUser();
    const client = makeMock();
    client.simulateCredentialStore('refuse');
    const { mark, qc } = await renderApp('/connect', client);
    await choose(user, mark, 'rd', 'dev', 'rundeck.example.test');
    const setup = region('3. Secrets and apply');
    await fill(user, within(setup).getByLabelText('Value of RD_TOKEN'), SECRET);
    await fill(user, within(setup).getByLabelText('Reason'), REASON);
    let done = mark();
    await user.click(within(setup).getByRole('button', { name: 'Apply and set the secrets' }));
    await done(2);
    expect(within(setup).getByRole('alert').textContent).toMatch(/^RD_TOKEN: The Windows Credential Manager refused the change\./);
    expect(within(setup).getByText('Applied')).toBeTruthy();
    expectGone(client, qc);
    client.simulateCredentialStore(null);
    const again = within(setup).getByLabelText<HTMLInputElement>('Value of RD_TOKEN');
    expect(again.value).toBe('');
    await fill(user, again, SECRET);
    done = mark();
    await user.click(within(setup).getByRole('button', { name: 'Set the remaining secrets' }));
    await done();
    expect(within(setup).getByText(/^Set RD_TOKEN\./)).toBeTruthy();
    expectGone(client, qc);
  });

  it('lists targets with none ticked, refuses a bare *, and adds the picks', async () => {
    const user = setupUser();
    const client = makeMock();
    const { mark } = await renderApp('/connect', client);
    await choose(user, mark, 'gcx', 'uat');
    const targets = region('4. Whitelist targets');
    expect(targets.textContent).toMatch(/On the whitelist now: loki-uatprometheus-uat/);
    let done = mark();
    await user.click(within(targets).getByRole('button', { name: 'List datasources' }));
    await done();
    const found = within(targets).getByRole('group', { name: 'datasources found' });
    const boxes = within(found).getAllByRole<HTMLInputElement>('checkbox');
    expect(boxes).toHaveLength(3);
    expect(boxes.every((b) => !b.checked)).toBe(true);
    await user.click(within(found).getByRole('checkbox', { name: /Tempo \(uat\)/ }));
    await fill(user, within(targets).getByLabelText('Type a datasource pattern'), '*');
    await user.click(within(targets).getByRole('button', { name: 'Add the typed datasource' }));
    expect(within(targets).getByText(/A bare \* is not allowed here/)).toBeTruthy();
    expect(within(targets).getByRole('region', { name: 'Your picks' }).textContent).toMatch(/tempo-uat/);
    await fill(user, within(targets).getByLabelText('Reason'), 'Tempo traces for the uat checks');
    done = mark();
    await user.click(within(targets).getByRole('button', { name: 'Add to the whitelist' }));
    await done();
    expect(within(targets).getByRole('list', { name: 'What adding the picks did' }).textContent).toMatch(/Whitelist.*Done.*1 whitelist entries added/s);
    const policy = await client.getPolicy({ kind: 'tenant', tenantId: A });
    expect(policy.whitelist.some((w) => w.pack_id === 'gcx' && w.pattern === 'tempo-uat' && w.environment_id === 'env-uat')).toBe(true);
  });

  // D126. No shipped pack has an optional secret yet, so Rundeck's block is given one here.
  it('offers an optional secret behind a box, and sets the connection up without it', async () => {
    const rd = MOCK_ONBOARDING.rd!;
    MOCK_ONBOARDING.rd = { ...rd, credential: { optional: ['RD_TOKEN'] } };
    try {
      const user = setupUser();
      const client = makeMock();
      const calls = record(client);
      const { mark, settle } = await renderApp('/connect', client);
      await choose(user, mark, 'rd', 'dev', 'rundeck.example.test');
      const box = within(region('2. The plan')).getByRole<HTMLInputElement>('checkbox', { name: /^Give RD_TOKEN \(optional/ });
      expect(box.checked).toBe(false);
      expect(screen.queryByLabelText('Where the secrets are kept')).toBeNull();
      expect(within(region('3. Secrets and apply')).queryByLabelText('Value of RD_TOKEN')).toBeNull();
      expect(region('3. Secrets and apply').textContent).toMatch(/No secret: the connection goes without RD_TOKEN/);

      // Ticked: where to keep it, and its field; unticked again: neither.
      let done = mark();
      await user.click(box);
      await done();
      expect(screen.getByLabelText('Where the secrets are kept')).toBeTruthy();
      expect(within(region('3. Secrets and apply')).getByLabelText('Value of RD_TOKEN')).toBeTruthy();
      await user.click(within(region('2. The plan')).getByRole('checkbox', { name: /^Give RD_TOKEN/ }));
      await settle();
      expect(screen.queryByLabelText('Where the secrets are kept')).toBeNull();
      const setup = region('3. Secrets and apply');
      expect(within(setup).queryByLabelText('Value of RD_TOKEN')).toBeNull();

      await fill(user, within(setup).getByLabelText('Reason'), REASON);
      done = mark();
      await user.click(within(setup).getByRole('button', { name: 'Apply' }));
      await done();
      const sent = JSON.parse(calls.filter((c) => c.op === 'applyOnboarding').at(-1)!.args)[1] as Record<string, unknown>;
      expect(sent).not.toHaveProperty('provider');
      expect(sent).not.toHaveProperty('variables');
      expect(calls.some((c) => c.op === 'setCredentialSecret')).toBe(false);
      const steps = within(setup).getByRole('list', { name: 'What applying did' });
      expect(steps.querySelector('[data-step="credential"]')!.getAttribute('data-state')).toBe('not_needed');
      expect(steps.querySelector('[data-step="connection"]')!.getAttribute('data-state')).toBe('created');
    } finally {
      MOCK_ONBOARDING.rd = rd;
    }
  });

  it('opens the help link in a new tab with no opener and no referrer', async () => {
    const user = setupUser();
    const { mark } = await renderApp('/connect');
    await choose(user, mark, 'paperback', 'dev');
    expect(region('2. The plan').textContent).toMatch(/opens once the host is given/);
    await fill(user, screen.getByLabelText('Host'), 'paperback-dev.example.test');
    const done = mark();
    await user.tab();
    await done();
    const link = within(region('2. The plan')).getByRole('link', { name: /Open the page where you create it/ });
    expect(link.getAttribute('href')).toBe('https://paperback-dev.example.test/settings/api-keys');
    expect(link.getAttribute('target')).toBe('_blank');
    expect(link.getAttribute('rel')).toBe('noopener noreferrer');
    expect(link.getAttribute('referrerpolicy')).toBe('no-referrer');
  });

  it('says Teams cannot be set up on a core in a container, with the plan’s reason', async () => {
    const user = setupUser();
    const client = makeMock();
    client.simulateCoreMode('docker');
    const { mark } = await renderApp('/connect', client);
    await choose(user, mark, 'm365');
    expect(screen.getByRole('alert').textContent).toMatch(/Teams cannot be set up on this gateway\. Teams \(m365\) is left out of a core in a container/);
    expect(screen.queryByRole('region', { name: '3. Secrets and apply' })).toBeNull();
    expect(screen.queryByRole('button', { name: /^Apply/ })).toBeNull();
  });

  it('asks for a token in docker mode and fills the expiry from the help link', async () => {
    const user = setupUser();
    // A fixed clock for the page and the mock alike: the expected day does not depend on when
    // the test runs (Date.now only; the event loop and settle() are untouched).
    vi.spyOn(Date, 'now').mockReturnValue(Date.parse('2026-11-28T23:59:59Z'));
    // Team Bravo (Riley) has no Jira connection yet.
    const { MockApiClient } = await import('../api/mock/mockClient');
    const client = new MockApiClient({ latency: [0, 0], liveTraffic: false, actorId: 'p-riley' });
    client.simulateCoreMode('docker');
    const { mark } = await renderApp('/connect', client);
    await choose(user, mark, 'twg', undefined, 'jira-new.example.test');
    const setup = region('3. Secrets and apply');
    expect(within(setup).getByLabelText('Value of TWG_TOKEN')).toBeTruthy();
    expect(within(setup).queryByLabelText('Value of TWG_USER')).toBeNull();
    const expiry = within(setup).getByLabelText<HTMLInputElement>('Expires on (optional)');
    // twg's help link carries expiryDays=30.
    expect(expiry.value).toBe('2026-12-28');
  });

  it('replaces a secret from a connection on the Integrations screen', async () => {
    const user = setupUser();
    const client = makeMock();
    const calls = record(client);
    const { mark, qc } = await renderApp('/integrations?pack=gcx', client);
    let done = mark();
    await user.click(screen.getByRole('link', { name: 'Replace the secret of Grafana-uat' }));
    await done();
    expect(screen.getByRole('heading', { name: 'Replace a secret', level: 1 })).toBeTruthy();
    for (const v of ['GRAFANA_PASSWORD', 'GRAFANA_USER']) await fill(user, screen.getByLabelText(`Value of ${v}`), `${SECRET}-${v}`);
    await fill(user, screen.getByLabelText('Reason'), 'The Grafana password was changed');
    done = mark();
    await user.click(screen.getByRole('button', { name: 'Replace the secret' }));
    await done(3);
    expect(screen.getByText(/^Set GRAFANA_PASSWORD, GRAFANA_USER\./)).toBeTruthy();
    expect(calls.filter((c) => c.args.includes(SECRET)).map((c) => c.op)).toEqual(['setCredentialSecret', 'setCredentialSecret']);
    expect(JSON.parse(calls.find((c) => c.op === 'rotateOnboarding')!.args)[1]).toEqual({ pack_id: 'gcx', environment: 'env-uat', reason: 'The Grafana password was changed' });
    expect(screen.getByRole('button', { name: 'Run verify' })).toBeTruthy();
    expectGone(client, qc);
  });

  it('clears an old expiry when the new secret is given none, and sends a typed one as it is', async () => {
    const user = setupUser();
    const client = makeMock();
    // Grafana-uat's reference expired three days ago.
    const db = (client as unknown as { db: { credentialRefs: { id: string; expires_at: string | null }[] } }).db;
    const ref = db.credentialRefs.find((r) => r.id === 'cred-c-alpha-gcx-uat')!;
    ref.expires_at = new Date(Date.now() - 3 * 86_400_000).toISOString();
    const calls = record(client);
    const { mark } = await renderApp('/connect?mode=rotate&pack=gcx&env=uat', client);
    const expiry = screen.getByLabelText<HTMLInputElement>('Expires on (optional)');
    expect(expiry.value).toBe('');
    expect(expiry.closest('.field')!.textContent).toMatch(/The current secret expired on .*; left empty, that date is cleared when you replace it\./);
    for (const v of ['GRAFANA_PASSWORD', 'GRAFANA_USER']) await fill(user, screen.getByLabelText(`Value of ${v}`), `${SECRET}-${v}`);
    await fill(user, screen.getByLabelText('Reason'), 'The Grafana password was changed');
    let done = mark();
    await user.click(screen.getByRole('button', { name: 'Replace the secret' }));
    await done(3);
    const bodies = () => calls.filter((c) => c.op === 'setCredentialSecret').map((c) => (JSON.parse(c.args) as [string, string, string, { expires_at?: string }])[3]);
    expect(bodies().map((b) => b.expires_at)).toEqual(['', '']);
    expect(ref.expires_at).toBeNull();
    expect(expiry.closest('.field')!.textContent).toMatch(/Left empty, the reference has no expiry\./);

    // A typed date goes as it is.
    const day = new Date(Date.now() + 90 * 86_400_000).toISOString().slice(0, 10);
    calls.length = 0;
    await user.type(expiry, day);
    for (const v of ['GRAFANA_PASSWORD', 'GRAFANA_USER']) await fill(user, screen.getByLabelText(`Value of ${v}`), `${SECRET}-${v}`);
    done = mark();
    await user.click(screen.getByRole('button', { name: 'Replace the secret' }));
    await done(3);
    expect(bodies().map((b) => b.expires_at)).toEqual([day, day]);
    expect(ref.expires_at).toBe(`${day}T00:00:00.000Z`);
  });

  it('shows a member a notice and requests nothing for the page', async () => {
    const { MockApiClient } = await import('../api/mock/mockClient');
    const client = new MockApiClient({ latency: [0, 0], liveTraffic: false, actorId: 'p-sam' });
    const calls = record(client);
    await renderApp('/connect', client);
    expect(screen.getByText('Tenant administrators only')).toBeTruthy();
    expect(calls.some((c) => c.op === 'planOnboarding' || c.op === 'getOnboardingStatus')).toBe(false);
  });
});
