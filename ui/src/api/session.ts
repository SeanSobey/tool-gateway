// Sign-in for local mode (threat model C3).
//
// `tg ui` opens the browser at the core's own address with a single-use, short-lived
// code in the URL fragment: http://127.0.0.1:<port>/#/sign-in?code=<code>. At start the
// code is taken out of the address bar at once (history.replaceState), then exchanged
// for a session token with POST /api/v1/auth/exchange, sent without Authorization.
//
// The token is kept in sessionStorage only: never localStorage, never a cookie, never in
// memory that outlives the tab. It is sent as `Authorization: Bearer` on every call and
// appears nowhere else: not in a log, an error, the console or test output. Any 401
// clears it and shows the signed-out screen.

import { ApiError } from './client';
import type { SignInExchange, SignInSession } from './types';

/** The path, relative to the API base, of `exchangeSignInCode`. */
export const AUTH_EXCHANGE_PATH = '/auth/exchange';

export const TOKEN_KEY = 'tg.session.token';
export const EXPIRES_KEY = 'tg.session.expires_at';

/** Why the person is signed out; each has its own words on the signed-out screen. */
export type SignedOutReason =
  | 'no_session'
  | 'expired'
  | 'invalid_code'
  | 'too_many_attempts'
  | 'refused'
  | 'unauthorized'
  | 'signed_out'
  | 'unreachable';

export type SessionState =
  | { status: 'mock' }
  | { status: 'signing-in' }
  | { status: 'signed-in'; expiresAt: string | null }
  | { status: 'signed-out'; reason: SignedOutReason };

export interface Session {
  getState(): SessionState;
  subscribe(listener: () => void): () => void;
  /** The token for the Authorization header, or null. Read only by the HTTP client. */
  getToken(): string | null;
  /** Called by the HTTP client on any 401: forget the token and show the signed-out screen. */
  unauthorized(): void;
  /** Forget the token at the person's request. */
  signOut(): void;
  /** Exchange a sign-in code for a token. Resolves when signed in or signed out. */
  signIn(code: string): Promise<void>;
}

function storage(): Storage | null {
  try {
    return window.sessionStorage;
  } catch {
    return null;
  }
}

function readToken(): string | null {
  return storage()?.getItem(TOKEN_KEY) ?? null;
}

function readExpiry(): string | null {
  return storage()?.getItem(EXPIRES_KEY) ?? null;
}

function clearStored(): void {
  const s = storage();
  s?.removeItem(TOKEN_KEY);
  s?.removeItem(EXPIRES_KEY);
}

const CODE_RE = /^#\/sign-in\?(.*)$/;

/**
 * Takes the sign-in code out of the address bar, if there is one, and returns it. The
 * address becomes `#/` at once, before anything else runs, so the code is never left in
 * the history, a bookmark or a screenshot.
 */
export function takeSignInCode(win: Window = window): string | null {
  const m = CODE_RE.exec(win.location.hash);
  if (!m) return null;
  const code = new URLSearchParams(m[1] ?? '').get('code');
  win.history.replaceState(win.history.state, '', `${win.location.pathname}${win.location.search}#/`);
  return code && code.trim() ? code.trim() : null;
}

export interface SessionOptions {
  /** Base URL of the API, normally "./api/v1" (the core serves the UI on its own origin). */
  baseUrl: string;
  fetch?: typeof fetch;
  /** Clock for checking `expires_at`; injectable for tests. */
  now?: () => number;
}

/** The session of the HTTP client: token in sessionStorage, state for the screens. */
export function createHttpSession(opts: SessionOptions): Session {
  const doFetch = opts.fetch ?? ((input, init) => fetch(input, init));
  const now = opts.now ?? (() => Date.now());
  const listeners = new Set<() => void>();
  let state: SessionState;

  const set = (s: SessionState) => {
    state = s;
    listeners.forEach((l) => l());
  };

  const expired = (at: string | null) => at !== null && Number.isFinite(Date.parse(at)) && Date.parse(at) <= now();

  // Start from what this tab already holds.
  const token = readToken();
  const expiry = readExpiry();
  if (token && !expired(expiry)) state = { status: 'signed-in', expiresAt: expiry };
  else {
    if (token) clearStored();
    state = { status: 'signed-out', reason: token ? 'expired' : 'no_session' };
  }

  return {
    getState: () => state,
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    getToken() {
      const t = readToken();
      if (t && expired(readExpiry())) {
        clearStored();
        set({ status: 'signed-out', reason: 'expired' });
        return null;
      }
      return t;
    },
    unauthorized() {
      clearStored();
      set({ status: 'signed-out', reason: 'unauthorized' });
    },
    signOut() {
      clearStored();
      set({ status: 'signed-out', reason: 'signed_out' });
    },
    async signIn(code) {
      // A token left from an earlier session goes first, before anything can send it: the
      // core refuses an exchange that carries Authorization (400 token_not_accepted), and
      // the old session is replaced anyway.
      clearStored();
      set({ status: 'signing-in' });
      const body: SignInExchange = { code };
      let res: Response;
      try {
        // No Authorization header, ever: the code is the credential here. The headers are
        // built here, never from getToken().
        res = await doFetch(`${opts.baseUrl}${AUTH_EXCHANGE_PATH}`, {
          method: 'POST',
          headers: { Accept: 'application/json', 'Content-Type': 'application/json' },
          body: JSON.stringify(body),
          credentials: 'omit',
          mode: 'same-origin',
          cache: 'no-store',
          // Explicitly same-origin: with no-referrer a same-origin POST carries
          // `Origin: null`, which the core refuses (see http.ts).
          referrerPolicy: 'same-origin',
        });
      } catch {
        set({ status: 'signed-out', reason: 'unreachable' });
        return;
      }
      if (!res.ok) {
        // 401 invalid_code, 429 too_many_attempts, 400 token_not_accepted (contract).
        const reason: SignedOutReason =
          res.status === 401 ? 'invalid_code' : res.status === 429 ? 'too_many_attempts' : res.status === 400 ? 'refused' : 'unreachable';
        set({ status: 'signed-out', reason });
        return;
      }
      let parsed: SignInSession;
      try {
        parsed = (await res.json()) as SignInSession;
      } catch {
        set({ status: 'signed-out', reason: 'unreachable' });
        return;
      }
      if (typeof parsed?.token !== 'string' || parsed.token === '') {
        set({ status: 'signed-out', reason: 'unreachable' });
        return;
      }
      const s = storage();
      if (!s) {
        set({ status: 'signed-out', reason: 'unreachable' });
        return;
      }
      s.setItem(TOKEN_KEY, parsed.token);
      if (typeof parsed.expires_at === 'string') s.setItem(EXPIRES_KEY, parsed.expires_at);
      set({ status: 'signed-in', expiresAt: typeof parsed.expires_at === 'string' ? parsed.expires_at : null });
    },
  };
}

/**
 * The HTTP client's session at page load: a sign-in code in the address is taken out of
 * it and exchanged at once, replacing any token the tab still holds from an earlier
 * `tg ui`. Called before anything renders, so no request can go out with the old token.
 */
export function openHttpSession(opts: SessionOptions, win: Window = window): Session {
  const session = createHttpSession(opts);
  const code = takeSignInCode(win);
  if (code) void session.signIn(code);
  return session;
}

/** The mock client's session: always signed in, holds no token. */
export function createMockSession(): Session {
  const state: SessionState = { status: 'mock' };
  return {
    getState: () => state,
    subscribe: () => () => {},
    getToken: () => null,
    unauthorized: () => {},
    signOut: () => {},
    signIn: async () => {},
  };
}

/** True for an answer that means the session is gone. */
export function isUnauthorized(error: unknown): boolean {
  return error instanceof ApiError && error.status === 401;
}
