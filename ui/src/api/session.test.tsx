// Sign-in in local mode: the code from `tg ui` is taken out of the
// address bar, exchanged for a token, the token lives in sessionStorage only and goes out
// only in the Authorization header, and any 401 shows the signed-out screen.
//
// The token is never printed here either: comparisons are made to booleans first, so a
// failing assertion cannot show it.
import { act, render, screen } from '@testing-library/react';
import { QueryClient } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { App } from '../App';
import { AppProviders } from '../AppProviders';
import { HttpApiClient } from './http';
import { EXPIRES_KEY, TOKEN_KEY, createHttpSession, openHttpSession, takeSignInCode } from './session';
import { createFixtures } from './mock/fixtures';
import { warmUp } from '../test/render';
import { nextTurn } from '../test/turn';

// One-off first-render costs are paid here, during collection, not inside the first test.
await warmUp();

const TOKEN = 'tok-0123456789-not-a-real-token';
const CODE = 'code-abc123-single-use';
const NOW = Date.parse('2026-11-29T10:00:00Z');

/** A fake core: the exchange, /me, the tenant's catalog, and a switch that makes it answer 401. */
function fakeCore() {
  const db = createFixtures(NOW);
  const state = { rejectAll: false, exchanges: 0, tooMany: false };
  const seen: {
    path: string;
    auth: string | null;
    cookie: string | null;
    credentials: RequestCredentials | undefined;
    referrerPolicy: ReferrerPolicy | undefined;
  }[] = [];
  const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
  const fetchFn = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input), 'http://127.0.0.1:7777/');
    const headers = new Headers(init?.headers);
    const path = url.pathname.replace(/^\/api\/v1/, '');
    seen.push({ path, auth: headers.get('Authorization'), cookie: headers.get('Cookie'), credentials: init?.credentials, referrerPolicy: init?.referrerPolicy });
    if (path === '/auth/exchange') {
      state.exchanges += 1;
      if (state.tooMany) return json(429, { error: { code: 'too_many_attempts', message: 'Too many attempts.' } });
      const body = JSON.parse(String(init?.body)) as { code: string };
      if (body.code !== CODE || state.exchanges > 1) return json(401, { error: { code: 'invalid_code', message: 'unknown code' } });
      return json(200, { token: TOKEN, expires_at: '2026-11-29T18:00:00Z' });
    }
    if (state.rejectAll || headers.get('Authorization') !== `Bearer ${TOKEN}`) {
      return json(401, { error: { code: 'unauthenticated', message: 'No valid session.' } });
    }
    if (path === '/me') {
      const person = db.people.find((p) => p.id === 'p-alex')!;
      const t = db.tenants[0]!;
      return json(200, {
        person,
        memberships: [{ tenant: t, role: 'admin', since: t.created_at }],
        default_tenant_id: t.id,
        default_profile_id: null,
        selected_tenant: t,
        selected_by: 'default',
        selected_error: null,
      });
    }
    if (path === '/tenants') return json(200, { items: db.tenants, next_cursor: null });
    if (/\/commands$/.test(path)) return json(200, { items: db.commands, next_cursor: null });
    return json(200, { items: [], next_cursor: null });
  });
  return { fetchFn, state, seen };
}

function renderHttp(core: ReturnType<typeof fakeCore>, path = '/catalog') {
  const session = createHttpSession({ baseUrl: '/api/v1', fetch: core.fetchFn as typeof fetch, now: () => NOW });
  const client = new HttpApiClient({ baseUrl: '/api/v1', session, fetch: core.fetchFn as typeof fetch });
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity }, mutations: { retry: false } } });
  render(
    <AppProviders client={client} session={session} queryClient={qc} liveIntervalMs={false}>
      <MemoryRouter initialEntries={[path]}>
        <App />
      </MemoryRouter>
    </AppProviders>,
  );
  return { session, client, qc };
}

/** Event-loop turns, not milliseconds: lets the fake core answer and React render. */
async function turns(n = 40) {
  for (let i = 0; i < n; i++) {
    await act(async () => {
      await nextTurn();
    });
  }
}

const consoleCalls: unknown[][] = [];

beforeEach(() => {
  sessionStorage.clear();
  window.history.replaceState(null, '', '/');
  consoleCalls.length = 0;
  for (const m of ['log', 'info', 'warn', 'error', 'debug'] as const) {
    vi.spyOn(console, m).mockImplementation((...args: unknown[]) => {
      consoleCalls.push(args);
    });
  }
});

afterEach(() => {
  vi.restoreAllMocks();
  sessionStorage.clear();
});

function tokenInConsole(): boolean {
  return consoleCalls.some((args) => args.some((a) => {
    try {
      return (typeof a === 'string' ? a : JSON.stringify(a) ?? String(a)).includes(TOKEN);
    } catch {
      return String(a).includes(TOKEN);
    }
  }));
}

describe('sign-in code in the address', () => {
  it('is taken out of the address bar at once', () => {
    window.history.replaceState(null, '', `/#/sign-in?code=${CODE}`);
    const code = takeSignInCode(window);
    expect(code === CODE).toBe(true);
    expect(window.location.hash).toBe('#/');
    expect(window.location.href.includes(CODE)).toBe(false);
  });

  it('leaves other addresses alone', () => {
    window.history.replaceState(null, '', '/#/catalog?command=x');
    expect(takeSignInCode(window)).toBeNull();
    expect(window.location.hash).toBe('#/catalog?command=x');
  });
});

describe('signing in and out', () => {
  it('exchanges the code, keeps the token in sessionStorage only and sends it as a bearer header', async () => {
    const core = fakeCore();
    window.history.replaceState(null, '', `/#/sign-in?code=${CODE}`);
    const code = takeSignInCode(window)!;
    const { session } = renderHttp(core);
    const signing = session.signIn(code);
    await turns(2);
    await signing;
    await turns();

    expect(screen.getByRole('heading', { name: 'Tool catalog', level: 1 })).toBeTruthy();
    // The exchange went out without Authorization and without credentials.
    const exchange = core.seen.find((s) => s.path === '/auth/exchange')!;
    expect(exchange.auth).toBeNull();
    expect(exchange.credentials).toBe('omit');
    // Every later call carried the token as a bearer header, never a cookie.
    const later = core.seen.filter((s) => s.path !== '/auth/exchange');
    expect(later.length).toBeGreaterThan(1);
    expect(later.every((s) => s.auth === `Bearer ${TOKEN}`)).toBe(true);
    expect(later.every((s) => s.cookie === null && s.credentials === 'omit')).toBe(true);
    // Stored in sessionStorage, and nowhere else.
    expect(sessionStorage.getItem(TOKEN_KEY) === TOKEN).toBe(true);
    expect(sessionStorage.getItem(EXPIRES_KEY)).toBe('2026-11-29T18:00:00Z');
    expect(Object.keys(localStorage).some((k) => (localStorage.getItem(k) ?? '').includes(TOKEN))).toBe(false);
    expect(document.cookie.includes(TOKEN)).toBe(false);
    expect(window.location.href.includes(TOKEN) || window.location.href.includes(CODE)).toBe(false);
    expect(document.body.innerHTML.includes(TOKEN)).toBe(false);
    expect(tokenInConsole()).toBe(false);
    // Same-origin, never no-referrer: with no-referrer a same-origin POST carries
    // Origin: null, and the core refuses it.
    expect(core.seen.every((s) => s.referrerPolicy === 'same-origin')).toBe(true);
  });

  it('replaces a stale token: a new sign-in link exchanges its code without Authorization', async () => {
    const core = fakeCore();
    const STALE = 'tok-stale-from-an-earlier-tab-session';
    sessionStorage.setItem(TOKEN_KEY, STALE);
    sessionStorage.setItem(EXPIRES_KEY, '2026-11-29T18:00:00Z');
    window.history.replaceState(null, '', `/#/sign-in?code=${CODE}`);
    const session = openHttpSession({ baseUrl: '/api/v1', fetch: core.fetchFn as typeof fetch, now: () => NOW }, window);
    // Cleared at once, before any request could carry it.
    expect(sessionStorage.getItem(TOKEN_KEY)).toBeNull();
    expect(window.location.href.includes(CODE)).toBe(false);
    await act(async () => {
      while (session.getState().status === 'signing-in') await nextTurn();
    });
    const exchange = core.seen.find((s) => s.path === '/auth/exchange')!;
    expect(exchange.auth).toBeNull();
    expect(core.seen.some((s) => s.auth === `Bearer ${STALE}`)).toBe(false);
    expect(session.getState().status).toBe('signed-in');
    expect(sessionStorage.getItem(TOKEN_KEY) === TOKEN).toBe(true);
  });

  it('says to wait a minute when the core refuses sign-ins for a while (429)', async () => {
    const core = fakeCore();
    core.state.tooMany = true;
    const { session } = renderHttp(core);
    await act(async () => {
      await session.signIn(CODE);
    });
    await turns(2);
    expect(screen.getByRole('heading', { name: 'Too many sign-in attempts' })).toBeTruthy();
    expect(screen.getByText(/Wait a minute, then run tg ui again/)).toBeTruthy();
    expect(sessionStorage.getItem(TOKEN_KEY)).toBeNull();
  });

  it('shows the signed-out screen, and forgets the token, when a screen’s request gets 401', async () => {
    const core = fakeCore();
    core.state.rejectAll = true; // the core restarted: it no longer knows this token
    sessionStorage.setItem(TOKEN_KEY, TOKEN);
    renderHttp(core, '/executions');
    await turns();
    expect(core.seen.some((s) => s.auth === `Bearer ${TOKEN}`)).toBe(true);
    expect(screen.getByRole('heading', { name: 'You are signed out' })).toBeTruthy();
    expect(sessionStorage.getItem(TOKEN_KEY)).toBeNull();
    expect(document.body.innerHTML.includes(TOKEN)).toBe(false);
    expect(tokenInConsole()).toBe(false);
  });

  it('a 401 from the client clears sessionStorage and says to run tg ui', async () => {
    const core = fakeCore();
    sessionStorage.setItem(TOKEN_KEY, TOKEN);
    const { client } = renderHttp(core);
    await turns();
    core.state.rejectAll = true;
    await act(async () => {
      await client.getMe().catch(() => undefined);
    });
    await turns(4);
    expect(screen.getByRole('heading', { name: 'You are signed out' })).toBeTruthy();
    expect(screen.getByText('tg ui')).toBeTruthy();
    expect(sessionStorage.getItem(TOKEN_KEY)).toBeNull();
    expect(screen.queryByRole('heading', { name: 'Tool catalog' })).toBeNull();
    expect(document.body.innerHTML.includes(TOKEN)).toBe(false);
    expect(tokenInConsole()).toBe(false);
  });

  it('says the link was used when the code is refused', async () => {
    const core = fakeCore();
    core.state.exchanges = 1; // the code was used already
    const { session } = renderHttp(core);
    await act(async () => {
      await session.signIn(CODE);
    });
    await turns(2);
    expect(screen.getByRole('heading', { name: 'This sign-in link has already been used' })).toBeTruthy();
    expect(sessionStorage.getItem(TOKEN_KEY)).toBeNull();
  });

  it('starts signed out, asking for tg ui, when the tab has no session', async () => {
    renderHttp(fakeCore());
    await turns(2);
    expect(screen.getByRole('heading', { name: 'Open the admin application with tg ui' })).toBeTruthy();
  });

  it('treats an expired session as signed out', async () => {
    sessionStorage.setItem(TOKEN_KEY, TOKEN);
    sessionStorage.setItem(EXPIRES_KEY, '2026-11-29T09:00:00Z');
    renderHttp(fakeCore());
    await turns(2);
    expect(screen.getByRole('heading', { name: 'Your session has ended' })).toBeTruthy();
    expect(sessionStorage.getItem(TOKEN_KEY)).toBeNull();
  });

  it('signs out from Settings, leaving nothing in the tab', async () => {
    const core = fakeCore();
    sessionStorage.setItem(TOKEN_KEY, TOKEN);
    renderHttp(core, '/settings');
    await turns();
    await act(async () => {
      screen.getByRole('button', { name: /Sign out/ }).click();
    });
    await turns(2);
    expect(screen.getByRole('heading', { name: 'You have signed out' })).toBeTruthy();
    expect(sessionStorage.getItem(TOKEN_KEY)).toBeNull();
  });
});
