import { createContext, useContext, useEffect, useMemo, useState, useSyncExternalStore, type ReactNode } from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { readAll, type ApiClient } from './client';
import type { Id, Me, MembershipRole, Tenant } from './types';
import { HttpApiClient } from './http';
import { MockApiClient, type MockOperation } from './mock/mockClient';
import { createMockSession, openHttpSession, type Session, type SessionState } from './session';

/** Preview-only controls the shell shows while the mock client is active. */
export interface MockControls {
  simulateFailure(which: 'all' | MockOperation[] | null): void;
  readonly failureMode: 'all' | 'some' | null;
}

export interface ApiValue {
  client: ApiClient;
  mock: MockControls | null;
  session: Session;
}

const ApiContext = createContext<ApiValue | null>(null);

export const API_BASE = './api/v1';

/**
 * Picks the client from VITE_API_MODE: "http" for the real core, with the sign-in flow;
 * anything else (the default) for the in-memory mock. In http mode a sign-in code in the
 * address is taken out of it here, before anything renders, and exchanged for a token.
 */
export function createDefaultClient(): ApiValue {
  const mode = import.meta.env.VITE_API_MODE;
  if (mode === 'http') {
    const session = openHttpSession({ baseUrl: API_BASE }, window);
    return { client: new HttpApiClient({ baseUrl: API_BASE, session }), mock: null, session };
  }
  const mock = new MockApiClient({ liveTraffic: true });
  return { client: mock, mock, session: createMockSession() };
}

export function ApiProvider({ value, children }: { value: ApiValue; children: ReactNode }) {
  return <ApiContext.Provider value={value}>{children}</ApiContext.Provider>;
}

function useApiValue(): ApiValue {
  const v = useContext(ApiContext);
  if (!v) throw new Error('useApi must be used inside ApiProvider');
  return v;
}

export function useApi(): ApiClient {
  return useApiValue().client;
}

export function useMockControls(): MockControls | null {
  return useContext(ApiContext)?.mock ?? null;
}

export function useSession(): { state: SessionState; session: Session } {
  const { session } = useApiValue();
  const state = useSyncExternalStore(session.subscribe, session.getState, session.getState);
  return { state, session };
}

/** Drops every cached answer when the session ends, so nothing of it stays on screen. */
export function useClearCacheOnSignOut(state: SessionState) {
  const qc = useQueryClient();
  useEffect(() => {
    if (state.status === 'signed-out') qc.clear();
  }, [state.status, qc]);
}

// ---- who the person is, and the tenant they are working in ------------------------

export const TENANT_STORAGE_KEY = 'tg.tenant';

/** What an operation's `x-tg-rule` asks for. A platform administrator passes every rule. */
export type Ability = 'tenant-member' | 'tenant-admin' | 'platform-admin';

export interface TenantOption {
  tenant: Tenant;
  /** The person's role in it; null when a platform administrator is not a member. */
  role: MembershipRole | null;
}

export interface TenantValue {
  me: Me | null;
  options: TenantOption[];
  tenants: Tenant[];
  tenantId: Id | null;
  tenant: Tenant | null;
  /** The person's membership role in the selected tenant, or null. */
  role: MembershipRole | null;
  isPlatformAdmin: boolean;
  /** Whether the person's role allows an operation in the selected tenant. The server decides. */
  can: (ability: Ability) => boolean;
  setTenantId: (id: Id) => void;
  isLoading: boolean;
  error: unknown;
  refetch: () => void;
}

const TenantContext = createContext<TenantValue | null>(null);

export function TenantProvider({ children }: { children: ReactNode }) {
  const client = useApi();
  const meQ = useQuery({ queryKey: ['me'], queryFn: () => client.getMe(), staleTime: 60_000 });
  const isPlatformAdmin = meQ.data?.person.is_platform_admin === true;
  // Platform administrators may work in every tenant, member or not.
  const allQ = useQuery({
    queryKey: ['tenants'],
    queryFn: () => readAll((cursor) => client.listTenants({ cursor, limit: 200 })),
    enabled: isPlatformAdmin,
    staleTime: 60_000,
  });
  const [chosen, setChosen] = useState<Id | null>(() => {
    try {
      return localStorage.getItem(TENANT_STORAGE_KEY);
    } catch {
      return null;
    }
  });

  const options = useMemo<TenantOption[]>(() => {
    const own = (meQ.data?.memberships ?? []).map((m) => ({ tenant: m.tenant, role: m.role }));
    const others = (allQ.data ?? []).filter((t) => !own.some((o) => o.tenant.id === t.id)).map((t) => ({ tenant: t, role: null }));
    return [...own, ...others];
  }, [meQ.data, allQ.data]);

  const fallback = meQ.data?.selected_tenant?.id ?? meQ.data?.default_tenant_id ?? null;
  const option =
    options.find((o) => o.tenant.id === chosen) ?? options.find((o) => o.tenant.id === fallback) ?? options[0] ?? null;
  const tenant = option?.tenant ?? null;

  useEffect(() => {
    if (!tenant) return;
    try {
      localStorage.setItem(TENANT_STORAGE_KEY, tenant.id);
    } catch {
      /* ignore */
    }
  }, [tenant]);

  const value = useMemo<TenantValue>(() => {
    const role = option?.role ?? null;
    const can = (a: Ability) => {
      if (isPlatformAdmin) return true;
      if (a === 'platform-admin') return false;
      if (a === 'tenant-admin') return role === 'admin';
      return role !== null;
    };
    return {
      me: meQ.data ?? null,
      options,
      tenants: options.map((o) => o.tenant),
      tenantId: tenant?.id ?? null,
      tenant,
      role,
      isPlatformAdmin,
      can,
      setTenantId: setChosen,
      isLoading: meQ.isLoading || (isPlatformAdmin && allQ.isLoading),
      error: meQ.error,
      refetch: () => void meQ.refetch(),
    };
  }, [meQ.data, meQ.isLoading, meQ.error, meQ.refetch, allQ.isLoading, options, option, tenant, isPlatformAdmin]);
  return <TenantContext.Provider value={value}>{children}</TenantContext.Provider>;
}

export function useTenant(): TenantValue {
  const v = useContext(TenantContext);
  if (!v) throw new Error('useTenant must be used inside TenantProvider');
  return v;
}
