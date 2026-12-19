import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { useState, type ReactNode } from 'react';
import { ApiProvider, TenantProvider, type MockControls } from './api/ApiContext';
import type { ApiClient } from './api/client';
import { createMockSession, type Session } from './api/session';
import { DEFAULT_BRAND, type Brand } from './brand/brand';
import { BrandProvider } from './brand/BrandContext';
import { SessionGate } from './components/SessionScreens';
import { ToastProvider } from './components/Toast';
import { LiveIntervalContext } from './lib/live';
import { MotionRoot } from './lib/motion';
import { ThemeProvider } from './lib/theme';

export function makeQueryClient(): QueryClient {
  return new QueryClient({
    defaultOptions: {
      queries: {
        // A 401 means the session is gone: asking again cannot help.
        retry: (count, error) => count < 1 && !(error && typeof error === 'object' && 'status' in error && (error as { status: number }).status === 401),
        refetchOnWindowFocus: false,
        staleTime: 10_000,
      },
      mutations: { retry: 0 },
    },
  });
}

/** Every provider the app needs, shared by main.tsx and the tests. The router is added by the caller. */
export function AppProviders({
  client,
  mock = null,
  session,
  brand = DEFAULT_BRAND,
  queryClient,
  liveIntervalMs = 4000,
  children,
}: {
  /** Names and logo from ./brand/brand.json, loaded before the first render. */
  brand?: Brand;
  client: ApiClient;
  mock?: MockControls | null;
  /** The sign-in session; the mock client's (always signed in) when left out. */
  session?: Session;
  queryClient?: QueryClient;
  /** Polling interval for live views; false turns polling off. */
  liveIntervalMs?: number | false;
  children: ReactNode;
}) {
  const [qc] = useState(() => queryClient ?? makeQueryClient());
  const [s] = useState(() => session ?? createMockSession());
  return (
    <BrandProvider brand={brand}>
    <ThemeProvider>
      <MotionRoot>
        <QueryClientProvider client={qc}>
          <ApiProvider value={{ client, mock, session: s }}>
            <SessionGate>
              <TenantProvider>
                <LiveIntervalContext.Provider value={liveIntervalMs}>
                  <ToastProvider>{children}</ToastProvider>
                </LiveIntervalContext.Provider>
              </TenantProvider>
            </SessionGate>
          </ApiProvider>
        </QueryClientProvider>
      </MotionRoot>
    </ThemeProvider>
    </BrandProvider>
  );
}
