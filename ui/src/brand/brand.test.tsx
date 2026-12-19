// The brand: names and logo from ./brand/brand.json, with the default brand when it cannot
// be read (decision D48).
import { render, screen, within } from '@testing-library/react';
import { setupUser } from '../test/user';
import { QueryClient } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { App } from '../App';
import { AppProviders } from '../AppProviders';
import { HttpApiClient } from '../api/http';
import { createHttpSession } from '../api/session';
import { renderApp, warmUp } from '../test/render';
import { DEFAULT_BRAND, applyBrand, brandFrom, loadBrand, type Brand } from './brand';

await warmUp();

const ACME: Brand = {
  productName: 'Acme Agent Gateway',
  shortName: 'Acme',
  logoUrl: './brand/acme-mark.svg',
  logoAlt: 'Acme Widgets',
  faviconUrl: './brand/acme-icon.svg',
};

const json = (status: number, body: unknown) =>
  new Response(typeof body === 'string' ? body : JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

afterEach(() => vi.restoreAllMocks());

describe('reading brand.json', () => {
  it('takes names, logo and favicon from the brand folder', async () => {
    const fetchFn = vi.fn(async (_input: RequestInfo | URL, _init?: RequestInit) =>
      json(200, { product_name: 'Acme Agent Gateway', short_name: 'Acme', logo: { file: 'acme-mark.svg', alt: 'Acme Widgets' }, favicon: 'acme-icon.svg' }),
    );
    expect(await loadBrand(fetchFn as typeof fetch)).toEqual(ACME);
    expect(fetchFn.mock.calls[0]![0]).toBe('./brand/brand.json');
  });

  it('uses the defaults, and logs nothing, when brand.json is missing, broken or unreachable', async () => {
    const logged = vi.fn();
    for (const m of ['log', 'info', 'warn', 'error', 'debug'] as const) vi.spyOn(console, m).mockImplementation(logged);
    expect(await loadBrand((async () => json(404, { error: 'x' })) as typeof fetch)).toEqual(DEFAULT_BRAND);
    expect(await loadBrand((async () => json(200, 'not json {')) as typeof fetch)).toEqual(DEFAULT_BRAND);
    expect(await loadBrand((async () => Promise.reject(new TypeError('offline'))) as typeof fetch)).toEqual(DEFAULT_BRAND);
    expect(logged).not.toHaveBeenCalled();
  });

  it('fills each missing field from the defaults and never loads a logo from outside the brand folder', () => {
    expect(brandFrom({ product_name: 'Acme Agent Gateway' })).toEqual({
      ...DEFAULT_BRAND,
      productName: 'Acme Agent Gateway',
      shortName: 'Acme Agent Gateway',
    });
    for (const file of ['../logo.svg', 'https://elsewhere.example.test/logo.svg', 'sub/logo.svg', 'logo.js', '']) {
      const b = brandFrom({ logo: { file, alt: 'x' } });
      expect(b.logoUrl).toBe(DEFAULT_BRAND.logoUrl);
    }
  });

  it('sets the page title and icon', () => {
    applyBrand(ACME);
    expect(document.title).toBe('Acme Agent Gateway');
    expect(document.querySelector<HTMLLinkElement>('link[rel="icon"]')!.getAttribute('href')).toBe('./brand/acme-icon.svg');
  });
});

describe('the shell and the sign-in screens show the brand', () => {
  it('shows the brand’s name and logo in the top bar and the mobile navigation', async () => {
    const user = setupUser();
    await renderApp('/', undefined, ACME);
    const home = screen.getByRole('link', { name: 'Acme Agent Gateway, dashboard' });
    const logo = within(home).getByRole('img', { name: 'Acme Widgets' });
    expect(logo.getAttribute('src')).toBe('./brand/acme-mark.svg');
    expect(within(home).getByText('Acme Agent Gateway')).toBeTruthy();
    await user.click(screen.getByRole('button', { name: 'Open navigation' }));
    expect(within(screen.getByRole('dialog', { name: 'Navigation' })).getByText('Acme')).toBeTruthy();
  });

  it('shows the default brand when none was loaded', async () => {
    await renderApp('/');
    const home = screen.getByRole('link', { name: 'AI Tool Gateway, dashboard' });
    expect(within(home).getByRole('img', { name: 'AI Tool Gateway' }).getAttribute('src')).toBe(DEFAULT_BRAND.logoUrl);
  });

  it('shows the brand on the signed-out screen', async () => {
    sessionStorage.clear();
    const fetchFn = (async () => json(401, { error: { code: 'unauthenticated', message: 'No session.' } })) as typeof fetch;
    const session = createHttpSession({ baseUrl: '/api/v1', fetch: fetchFn });
    const client = new HttpApiClient({ baseUrl: '/api/v1', session, fetch: fetchFn });
    render(
      <AppProviders client={client} session={session} brand={ACME} queryClient={new QueryClient()} liveIntervalMs={false}>
        <MemoryRouter>
          <App />
        </MemoryRouter>
      </AppProviders>,
    );
    expect(screen.getByRole('heading', { name: 'Open the admin application with tg ui' })).toBeTruthy();
    expect(screen.getByRole('img', { name: 'Acme Widgets' }).getAttribute('src')).toBe('./brand/acme-mark.svg');
    expect(screen.getByText('Acme Agent Gateway')).toBeTruthy();
  });
});
