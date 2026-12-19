// React Query hooks over the ApiClient. Every key starts with the tenant id (or
// "platform" for the platform's policy and profiles) so nothing is shared between
// tenants in the cache.

import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { readAll } from './client';
import { useApi, useTenant } from './ApiContext';
import type {
  CatalogCommand,
  CommandSetting,
  ConnectionCreate,
  ConnectionUpdate,
  CredentialCreate,
  CredentialRef,
  CredentialSecret,
  EnvironmentCreate,
  ExecutionFilter,
  MemberAdd,
  MembershipRole,
  OnboardingApply,
  OnboardingInput,
  OnboardingRotate,
  OnboardingStatusParams,
  OnboardingTargetsRequest,
  OnboardingVerifyRequest,
  PolicyDetail,
  PolicyOwner,
  ProfileCreate,
  RuleCreate,
  ScopeCreate,
  ScopeCreated,
  SimulateRequest,
  WhitelistEntryCreate,
} from './types';

export const ownerKey = (owner: PolicyOwner) => (owner.kind === 'platform' ? 'platform' : owner.tenantId);

export function useDashboard() {
  const client = useApi();
  const { tenantId } = useTenant();
  return useQuery({
    queryKey: [tenantId, 'dashboard'],
    queryFn: () => client.getDashboard(tenantId!),
    enabled: !!tenantId,
  });
}

export function useCatalog() {
  const client = useApi();
  const { tenantId } = useTenant();
  return useQuery({
    queryKey: [tenantId, 'commands'],
    queryFn: () => readAll((cursor) => client.listCommands(tenantId!, { cursor, limit: 200 })),
    enabled: !!tenantId,
    staleTime: 30_000,
  });
}

export function useExecutions(filter: ExecutionFilter, opts: { refetchInterval?: number | false } = {}) {
  const client = useApi();
  const { tenantId } = useTenant();
  return useQuery({
    queryKey: [tenantId, 'executions', filter],
    queryFn: () => client.listExecutions(tenantId!, filter),
    enabled: !!tenantId,
    placeholderData: keepPreviousData,
    refetchInterval: opts.refetchInterval ?? false,
    refetchIntervalInBackground: false,
  });
}

export function useExecution(id: string | null) {
  const client = useApi();
  const { tenantId } = useTenant();
  return useQuery({
    queryKey: [tenantId, 'execution', id],
    queryFn: () => client.getExecution(tenantId!, id!),
    enabled: !!tenantId && !!id,
  });
}

export function usePeople() {
  const client = useApi();
  const { tenantId } = useTenant();
  return useQuery({
    queryKey: [tenantId, 'people'],
    queryFn: () => readAll((cursor) => client.listPeople(tenantId!, { cursor, limit: 200 })),
    enabled: !!tenantId,
    staleTime: 60_000,
  });
}

export function useIntegrations() {
  const client = useApi();
  const { tenantId } = useTenant();
  return useQuery({
    queryKey: [tenantId, 'integrations'],
    queryFn: () => readAll((cursor) => client.listIntegrations(tenantId!, { cursor, limit: 200 })),
    enabled: !!tenantId,
  });
}

/** Switches a command on or off and patches the cached catalog at once. */
export function useSetCommandEnabled() {
  const client = useApi();
  const qc = useQueryClient();
  const { tenantId } = useTenant();
  return useMutation({
    mutationFn: (v: { cmd: CatalogCommand; enabled: boolean; reason: string }) =>
      // The reason is optional here (D54): left out when the person gave none.
      client.setCommandEnabled(tenantId!, v.cmd.pack_id, v.cmd.path, { enabled: v.enabled, ...(v.reason ? { reason: v.reason } : {}) }),
    onSuccess: (setting: CommandSetting, v) => {
      qc.setQueryData<CatalogCommand[]>([tenantId, 'commands'], (old) => old?.map((c) => (c.id === v.cmd.id ? { ...c, setting } : c)));
      void qc.invalidateQueries({ queryKey: [tenantId, 'dashboard'] });
      void qc.invalidateQueries({ queryKey: [tenantId, 'audit'] });
    },
    onError: () => {
      // A refusal can mean the catalog moved on (a new grammar); show what the server holds.
      void qc.invalidateQueries({ queryKey: [tenantId, 'commands'] });
    },
  });
}

export function useMarkReviewed() {
  const client = useApi();
  const qc = useQueryClient();
  const { tenantId } = useTenant();
  return useMutation({
    mutationFn: (v: { cmd: CatalogCommand; reason: string }) => client.markCommandReviewed(v.cmd.id, v.reason || undefined),
    onSuccess: (updated, v) => {
      qc.setQueryData<CatalogCommand[]>([tenantId, 'commands'], (old) =>
        old?.map((c) => (c.id === v.cmd.id ? { ...c, review_state: updated.review_state } : c)),
      );
      void qc.invalidateQueries({ queryKey: [tenantId, 'dashboard'] });
    },
  });
}

// ---- policies -------------------------------------------------------------------

export function usePolicy(owner: PolicyOwner | null) {
  const client = useApi();
  return useQuery({
    queryKey: [owner ? ownerKey(owner) : null, 'policy'],
    queryFn: () => client.getPolicy(owner!),
    enabled: !!owner,
  });
}

export function usePolicyVersions(owner: PolicyOwner | null) {
  const client = useApi();
  return useQuery({
    queryKey: [owner ? ownerKey(owner) : null, 'policy-versions'],
    queryFn: () => readAll((cursor) => client.listPolicyVersions(owner!, { cursor, limit: 200 })),
    enabled: !!owner,
  });
}

export function usePolicyVersion(owner: PolicyOwner | null, number: number | null) {
  const client = useApi();
  return useQuery({
    queryKey: [owner ? ownerKey(owner) : null, 'policy-version', number],
    queryFn: () => client.getPolicyVersion(owner!, number!),
    enabled: !!owner && number !== null,
  });
}

/** Every change to a policy makes a new version: the answer becomes the cached policy. */
export function usePolicyChanges(owner: PolicyOwner) {
  const client = useApi();
  const qc = useQueryClient();
  const key = ownerKey(owner);
  const { tenantId } = useTenant();
  const done = (detail: PolicyDetail) => {
    qc.setQueryData([key, 'policy'], detail);
    void qc.invalidateQueries({ queryKey: [key, 'policy-versions'] });
    void qc.invalidateQueries({ queryKey: [key, 'profiles'] });
    void qc.invalidateQueries({ queryKey: [key, 'profile'] });
    void qc.invalidateQueries({ queryKey: [tenantId, 'audit'] });
    void qc.invalidateQueries({ queryKey: ['platform', 'audit'] });
  };
  return {
    addRule: useMutation({ mutationFn: (body: RuleCreate) => client.addRule(owner, body), onSuccess: done }),
    removeRule: useMutation({ mutationFn: (v: { id: string; reason: string }) => client.removeRule(owner, v.id, v.reason), onSuccess: done }),
    addEntry: useMutation({ mutationFn: (body: WhitelistEntryCreate) => client.addWhitelistEntry(owner, body), onSuccess: done }),
    removeEntry: useMutation({
      mutationFn: (v: { id: string; reason: string }) => client.removeWhitelistEntry(owner, v.id, v.reason),
      onSuccess: done,
    }),
    rollback: useMutation({
      mutationFn: (v: { version: number; reason: string }) => client.rollbackPolicy(owner, v),
      onSuccess: done,
    }),
  };
}

export function useSimulate() {
  const client = useApi();
  const { tenantId } = useTenant();
  return useMutation({ mutationFn: (body: SimulateRequest) => client.testPolicy(tenantId!, body) });
}

// ---- profiles -------------------------------------------------------------------

export function useProfiles(owner: PolicyOwner | null) {
  const client = useApi();
  return useQuery({
    queryKey: [owner ? ownerKey(owner) : null, 'profiles'],
    queryFn: () => readAll((cursor) => client.listProfiles(owner!, { cursor, limit: 200 })),
    enabled: !!owner,
  });
}

export function useProfile(owner: PolicyOwner | null, id: string | null) {
  const client = useApi();
  return useQuery({
    queryKey: [owner ? ownerKey(owner) : null, 'profile', id],
    queryFn: () => client.getProfile(owner!, id!),
    enabled: !!owner && !!id,
  });
}

export function useProfileChanges() {
  const client = useApi();
  const qc = useQueryClient();
  const { tenantId } = useTenant();
  const refresh = (owner: PolicyOwner) => {
    void qc.invalidateQueries({ queryKey: [ownerKey(owner), 'profiles'] });
    void qc.invalidateQueries({ queryKey: [ownerKey(owner), 'profile'] });
    // A platform profile also shows in every tenant's list.
    if (owner.kind === 'platform') void qc.invalidateQueries({ queryKey: [tenantId, 'profiles'] });
    void qc.invalidateQueries({ queryKey: [tenantId, 'audit'] });
  };
  return {
    create: useMutation({
      mutationFn: (v: { owner: PolicyOwner; body: ProfileCreate }) => client.createProfile(v.owner, v.body),
      onSuccess: (_p, v) => refresh(v.owner),
    }),
    disable: useMutation({
      mutationFn: (v: { owner: PolicyOwner; id: string; reason: string }) => client.disableProfile(v.owner, v.id, v.reason),
      onSuccess: (_p, v) => refresh(v.owner),
    }),
  };
}

// ---- people ---------------------------------------------------------------------

export function usePeopleChanges() {
  const client = useApi();
  const qc = useQueryClient();
  const { tenantId } = useTenant();
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: [tenantId, 'people'] });
    void qc.invalidateQueries({ queryKey: [tenantId, 'audit'] });
  };
  return {
    add: useMutation({ mutationFn: (body: MemberAdd) => client.addMember(tenantId!, body), onSuccess: refresh }),
    setRole: useMutation({
      mutationFn: (v: { personId: string; role: MembershipRole; reason: string }) =>
        client.setMemberRole(tenantId!, v.personId, { role: v.role, reason: v.reason }),
      onSuccess: () => {
        refresh();
        // The person's own role may have changed.
        void qc.invalidateQueries({ queryKey: ['me'] });
      },
    }),
    remove: useMutation({
      mutationFn: (v: { personId: string; reason: string }) => client.removeMember(tenantId!, v.personId, v.reason),
      onSuccess: refresh,
    }),
  };
}

// ---- connections ----------------------------------------------------------------

export function useConnectionChanges() {
  const client = useApi();
  const qc = useQueryClient();
  const { tenantId } = useTenant();
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: [tenantId, 'integrations'] });
    void qc.invalidateQueries({ queryKey: [tenantId, 'connections'] });
    // Which connection uses which reference, and the host reference a new connection gets.
    void qc.invalidateQueries({ queryKey: [tenantId, 'credentials'] });
    void qc.invalidateQueries({ queryKey: [tenantId, 'dashboard'] });
    void qc.invalidateQueries({ queryKey: [tenantId, 'audit'] });
  };
  return {
    create: useMutation({ mutationFn: (body: ConnectionCreate) => client.createConnection(tenantId!, body), onSuccess: refresh }),
    update: useMutation({
      mutationFn: (v: { id: string; body: ConnectionUpdate }) => client.updateConnection(tenantId!, v.id, v.body),
      onSuccess: refresh,
    }),
    disable: useMutation({
      mutationFn: (v: { id: string; reason: string }) => client.disableConnection(tenantId!, v.id, v.reason),
      onSuccess: refresh,
    }),
  };
}

export function useConnections() {
  const client = useApi();
  const { tenantId } = useTenant();
  return useQuery({
    queryKey: [tenantId, 'connections'],
    queryFn: () => readAll((cursor) => client.listConnections(tenantId!, { cursor, limit: 200 })),
    enabled: !!tenantId,
  });
}

// ---- credential references ----------------------------------------------------

export function useCredentials() {
  const client = useApi();
  const { tenantId } = useTenant();
  return useQuery({
    queryKey: [tenantId, 'credentials'],
    queryFn: () => readAll((cursor) => client.listCredentials(tenantId!, { cursor, limit: 200 })),
    enabled: !!tenantId,
  });
}

function useCredentialRefresh() {
  const qc = useQueryClient();
  const { tenantId } = useTenant();
  return () => {
    void qc.invalidateQueries({ queryKey: [tenantId, 'credentials'] });
    void qc.invalidateQueries({ queryKey: [tenantId, 'integrations'] });
    void qc.invalidateQueries({ queryKey: [tenantId, 'audit'] });
  };
}

/** Creating and removing references. Neither carries a secret, so both may be mutations. */
export function useCredentialChanges() {
  const client = useApi();
  const { tenantId } = useTenant();
  const refresh = useCredentialRefresh();
  return {
    create: useMutation({ mutationFn: (body: CredentialCreate) => client.createCredential(tenantId!, body), onSuccess: refresh }),
    remove: useMutation({
      mutationFn: (v: { id: string; reason: string }) => client.removeCredential(tenantId!, v.id, v.reason),
      // A 502 store_failed answer still means the reference was removed (api/openapi.yaml).
      onSettled: refresh,
    }),
  };
}

/**
 * Sets one secret of an `os_store` reference. Deliberately not a React Query mutation: a
 * mutation keeps its variables (here, the secret) in the mutation cache after it settles.
 * The value lives only in this call's arguments; the caller clears its field when it settles.
 */
export function useSetCredentialSecret() {
  const client = useApi();
  const { tenantId } = useTenant();
  const refresh = useCredentialRefresh();
  return async (credentialId: string, variable: string, body: CredentialSecret): Promise<CredentialRef> => {
    try {
      return await client.setCredentialSecret(tenantId!, credentialId, variable, body);
    } finally {
      // The record is committed before the store is written, so a 502 has an audit event too.
      refresh();
    }
  };
}

// ---- guided onboarding ---------------------------------------------------------
// No onboarding body or answer holds a secret, so these may sit in React Query's caches.
// The secrets themselves go through useSetCredentialSecret, called directly.

/** Where each pack's onboarding stands in the tenant. */
export function useOnboardingStatus(params: OnboardingStatusParams = {}, opts: { enabled?: boolean } = {}) {
  const client = useApi();
  const { tenantId } = useTenant();
  return useQuery({
    queryKey: [tenantId, 'onboarding-status', params],
    queryFn: () => client.getOnboardingStatus(tenantId!, params),
    enabled: !!tenantId && (opts.enabled ?? true),
    retry: false,
  });
}

/**
 * What apply would do (plan writes nothing, so it is a query). Not retried: its refusals
 * (an unknown environment, an invalid host, a choice that differs) do not change by asking again.
 */
export function useOnboardingPlan(input: OnboardingInput | null) {
  const client = useApi();
  const { tenantId } = useTenant();
  return useQuery({
    queryKey: [tenantId, 'onboarding-plan', input],
    queryFn: () => client.planOnboarding(tenantId!, input!),
    enabled: !!tenantId && !!input,
    placeholderData: keepPreviousData,
    retry: false,
  });
}

/** Everything one onboarding step can change: connections, references, the catalog, the policy. */
function useOnboardingRefresh() {
  const qc = useQueryClient();
  const { tenantId } = useTenant();
  return () => {
    for (const key of ['onboarding-plan', 'onboarding-status', 'integrations', 'connections', 'credentials', 'commands', 'policy', 'policy-versions', 'dashboard', 'audit', 'executions']) {
      void qc.invalidateQueries({ queryKey: [tenantId, key] });
    }
  };
}

export function useOnboardingChanges() {
  const client = useApi();
  const { tenantId } = useTenant();
  const refresh = useOnboardingRefresh();
  return {
    /** Runs whatever the steps reached, also on a refusal. */
    apply: useMutation({ mutationFn: (body: OnboardingApply) => client.applyOnboarding(tenantId!, body), onSettled: refresh }),
    rotate: useMutation({ mutationFn: (body: OnboardingRotate) => client.rotateOnboarding(tenantId!, body), onSettled: refresh }),
    targets: useMutation({ mutationFn: (body: OnboardingTargetsRequest) => client.listOnboardingTargets(tenantId!, body), onSettled: refresh }),
    verify: useMutation({ mutationFn: (body: OnboardingVerifyRequest) => client.verifyOnboarding(tenantId!, body), onSettled: refresh }),
    refresh,
  };
}

// ---- audit ----------------------------------------------------------------------

export function useAudit(scope: 'tenant' | 'all', cursor: string | null, limit = 25) {
  const client = useApi();
  const { tenantId } = useTenant();
  return useQuery({
    queryKey: [scope === 'all' ? 'platform' : tenantId, 'audit', scope, cursor],
    queryFn: () => (scope === 'all' ? client.listAllAudit({ cursor, limit }) : client.listTenantAudit(tenantId!, { cursor, limit })),
    enabled: scope === 'all' || !!tenantId,
    placeholderData: keepPreviousData,
  });
}

export function useVerifyAudit() {
  const client = useApi();
  return useMutation({ mutationFn: () => client.verifyAudit() });
}

// ---- me -------------------------------------------------------------------------

export function useMeChanges() {
  const client = useApi();
  const qc = useQueryClient();
  const refresh = () => void qc.invalidateQueries({ queryKey: ['me'] });
  return {
    defaultTenant: useMutation({
      mutationFn: (v: { tenant: string; reason?: string }) => client.setDefaultTenant(v),
      onSuccess: refresh,
    }),
    defaultProfile: useMutation({
      mutationFn: (v: { profile: string; reason?: string }) => client.setDefaultProfile(v),
      onSuccess: refresh,
    }),
  };
}

// ---- scopes and sessions ---------------------------------------------------

export function useScopes() {
  const client = useApi();
  const { tenantId } = useTenant();
  return useQuery({
    queryKey: [tenantId, 'scopes'],
    queryFn: () => readAll((cursor) => client.listScopes(tenantId!, { cursor, limit: 200 })),
    enabled: !!tenantId,
  });
}

/**
 * Creates a scope. Deliberately not a React Query mutation: the answer holds the scope
 * token, which must not sit in any cache. The caller shows it once and forgets it.
 */
export function useCreateScope() {
  const client = useApi();
  const qc = useQueryClient();
  const { tenantId } = useTenant();
  return async (body: ScopeCreate): Promise<ScopeCreated> => {
    const created = await client.createScope(tenantId!, body);
    void qc.invalidateQueries({ queryKey: [tenantId, 'scopes'] });
    void qc.invalidateQueries({ queryKey: [tenantId, 'audit'] });
    return created;
  };
}

export function useScopeChanges() {
  const client = useApi();
  const qc = useQueryClient();
  const { tenantId } = useTenant();
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: [tenantId, 'scopes'] });
    void qc.invalidateQueries({ queryKey: [tenantId, 'audit'] });
    void qc.invalidateQueries({ queryKey: ['me'] });
  };
  return {
    revokeScope: useMutation({
      mutationFn: (v: { id: string; reason?: string }) => client.revokeScope(tenantId!, v.id, v.reason),
      onSuccess: refresh,
    }),
    revokeSession: useMutation({
      mutationFn: (v: { tenantId: string; id: string; reason?: string }) => client.revokeSession(v.tenantId, v.id, v.reason),
      onSuccess: refresh,
    }),
  };
}

// ---- the tool store, platform administrators -------------------------------------

/**
 * Every lock entry and its state: the sync route with `dry_run`, which downloads and writes
 * nothing. Not retried: its refusals (no lock file, a lock file with mistakes, a sync
 * running) do not change by asking again at once.
 */
export function useToolStore() {
  const client = useApi();
  const { isPlatformAdmin } = useTenant();
  return useQuery({
    queryKey: ['platform', 'tools'],
    queryFn: () => client.syncTools({ dry_run: true }),
    enabled: isPlatformAdmin,
    retry: false,
  });
}

/**
 * Installs what the lock file lists. Afterwards, success or refusal, the listing is read
 * again, and every tenant's integrations (whose backend versions a sync changes) and audit
 * pages are refreshed.
 */
export function useSyncTools() {
  const client = useApi();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (reason: string) => client.syncTools({ reason }),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: ['platform', 'tools'] });
      void qc.invalidateQueries({ predicate: (q) => q.queryKey[1] === 'integrations' || q.queryKey[1] === 'audit' });
    },
  });
}

// ---- environments (D81 to D83) ---------------------------------------------------------

/**
 * Every environment, retired ones included, active first, each group in position order. One
 * platform-wide list that anyone signed in may read: displays resolve an id the view did not
 * label with it, and the Environments screen lists it. Pickers use `pickable` (lib/environments).
 */
export function useEnvironments() {
  const client = useApi();
  return useQuery({
    queryKey: ['platform', 'environments'],
    queryFn: async () => (await client.listEnvironments()).items,
    staleTime: 60_000,
  });
}

/**
 * The environment changes, platform administrators only. Afterwards the list is read again,
 * and every tenant's views that show environments (integrations, connections, policies,
 * profiles, scopes, executions) and the audit pages are refreshed.
 */
export function useEnvironmentChanges() {
  const client = useApi();
  const qc = useQueryClient();
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: ['platform', 'environments'] });
    void qc.invalidateQueries({ predicate: (q) => q.queryKey[0] !== 'platform' || q.queryKey[1] === 'audit' || q.queryKey[1] === 'policy' || q.queryKey[1] === 'profiles' });
  };
  return {
    create: useMutation({ mutationFn: (body: EnvironmentCreate) => client.createEnvironment(body), onSuccess: refresh }),
    label: useMutation({ mutationFn: (v: { id: string; label: string; reason: string }) => client.labelEnvironment(v.id, { label: v.label, reason: v.reason }), onSuccess: refresh }),
    describe: useMutation({
      mutationFn: (v: { id: string; description: string; reason: string }) => client.describeEnvironment(v.id, { description: v.description, reason: v.reason }),
      onSuccess: refresh,
    }),
    production: useMutation({
      mutationFn: (v: { id: string; is_production: boolean; reason: string }) => client.setEnvironmentProduction(v.id, { is_production: v.is_production, reason: v.reason }),
      onSuccess: refresh,
    }),
    move: useMutation({ mutationFn: (v: { id: string; position: number; reason: string }) => client.moveEnvironment(v.id, { position: v.position, reason: v.reason }), onSuccess: refresh }),
    retire: useMutation({ mutationFn: (v: { id: string; reason: string }) => client.retireEnvironment(v.id, v.reason), onSuccess: refresh }),
  };
}
