// HTTP implementation of ApiClient against the core's /api/v1 (api/openapi.yaml).
//
// Threat model C3: the session token is sent explicitly in the Authorization header,
// never as a cookie; requests carry no credentials mode, so another web page in the
// browser cannot ride on an ambient login to reach the local core. Every request is
// same-origin. Any 401 clears the token (session.unauthorized) and the shell shows the
// signed-out screen. Errors carry only what the server said, never the request.
//
// Referrer policy: every request says `same-origin` explicitly. Under the Fetch standard
// a same-origin POST, PUT or PATCH whose referrer policy is `no-referrer` is sent with
// `Origin: null`, which the core refuses (it accepts only its own exact origin). The
// core's `Referrer-Policy: no-referrer` header still keeps the address from other sites.

import { ApiError, type ApiClient } from './client';
import type { Session } from './session';
import type {
  ApiErrorBody,
  AuditPage,
  AuditVerifyResult,
  CatalogCommandPage,
  Command,
  CommandListParams,
  CommandSetting,
  CommandSettingChange,
  Connection,
  ConnectionCreate,
  ConnectionPage,
  ConnectionUpdate,
  CredentialCreate,
  CredentialPage,
  CredentialRef,
  CredentialSecret,
  DashboardSummary,
  DefaultProfileChange,
  DefaultTenantChange,
  Environment,
  EnvironmentCreate,
  EnvironmentDescribeChange,
  EnvironmentLabelChange,
  EnvironmentList,
  EnvironmentListParams,
  EnvironmentMove,
  EnvironmentProductionChange,
  ExecutionDetail,
  ExecutionFilter,
  ExecutionPage,
  Id,
  IntegrationPage,
  Me,
  Member,
  MemberAdd,
  MemberPage,
  MemberRoleChange,
  OnboardingApply,
  OnboardingInput,
  OnboardingPlan,
  OnboardingResult,
  OnboardingRotate,
  OnboardingRotation,
  OnboardingStatusList,
  OnboardingStatusParams,
  OnboardingTargets,
  OnboardingTargetsRequest,
  OnboardingVerify,
  OnboardingVerifyRequest,
  PageParams,
  PolicyDetail,
  PolicyOwner,
  PolicyRollback,
  PolicyVersionPage,
  Profile,
  ProfileCreate,
  ProfilePage,
  ReasonOnly,
  RuleCreate,
  Scope,
  ScopeCreate,
  ScopeCreated,
  ScopePage,
  ScopeRevoked,
  SessionRevoked,
  SimulateRequest,
  SimulateResult,
  Tenant,
  TenantPage,
  ToolsSyncRequest,
  ToolsSyncResult,
  WhitelistEntryCreate,
} from './types';

export interface HttpClientOptions {
  /** Base URL of the API, normally the same origin: "./api/v1". */
  baseUrl: string;
  session: Pick<Session, 'getToken' | 'unauthorized'>;
  fetch?: typeof fetch;
}

type Method = 'GET' | 'POST' | 'PUT' | 'PATCH';

function query(params: object | undefined): string {
  if (!params) return '';
  const q = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) {
    if (v !== undefined && v !== null && v !== '') q.set(k, String(v));
  }
  const s = q.toString();
  return s ? `?${s}` : '';
}

/**
 * Fills a contract path template ("/tenants/{tenant_id}/people") with URL-encoded values.
 * Keeping the template as written in api/openapi.yaml makes each call easy to check
 * against the contract (src/api/contract.test.ts).
 */
function fill(template: string, values: Record<string, string | number>): string {
  return template.replace(/\{([a-z_]+)\}/g, (_, name: string) => {
    const v = values[name];
    if (v === undefined) throw new Error(`missing path value ${name}`);
    return encodeURIComponent(String(v));
  });
}

const reasonOnly = (reason: string): ReasonOnly => ({ reason });

export class HttpApiClient implements ApiClient {
  readonly mode = 'http' as const;
  private readonly opts: HttpClientOptions;
  private readonly doFetch: typeof fetch;

  constructor(opts: HttpClientOptions) {
    this.opts = opts;
    this.doFetch = opts.fetch ?? ((input, init) => fetch(input, init));
  }

  private async call<T>(
    method: Method,
    template: string,
    values: Record<string, string | number> = {},
    extra: { query?: object; body?: unknown } = {},
  ): Promise<T> {
    const headers: Record<string, string> = { Accept: 'application/json' };
    const token = this.opts.session.getToken();
    if (token) headers.Authorization = `Bearer ${token}`;
    if (extra.body !== undefined) headers['Content-Type'] = 'application/json';
    let res: Response;
    try {
      res = await this.doFetch(`${this.opts.baseUrl}${fill(template, values)}${query(extra.query)}`, {
        method,
        headers,
        body: extra.body === undefined ? undefined : JSON.stringify(extra.body),
        credentials: 'omit',
        mode: 'same-origin',
        cache: 'no-store',
        referrerPolicy: 'same-origin',
      });
    } catch {
      throw new ApiError(0, 'unreachable', 'The gateway did not answer. Check that the core is running (tg ui starts it).');
    }
    if (res.status === 401) this.opts.session.unauthorized();
    if (!res.ok) {
      let parsed: ApiErrorBody | null = null;
      try {
        parsed = (await res.json()) as ApiErrorBody;
      } catch {
        parsed = null;
      }
      throw new ApiError(
        res.status,
        parsed?.error?.code ?? (res.status === 401 ? 'unauthenticated' : 'http_error'),
        parsed?.error?.message ?? `The gateway answered ${res.status}.`,
        parsed?.error?.trace_id,
      );
    }
    return (await res.json()) as T;
  }

  // ---- me --------------------------------------------------------------------
  getMe(): Promise<Me> {
    return this.call('GET', '/me');
  }
  setDefaultTenant(change: DefaultTenantChange): Promise<Tenant> {
    return this.call('PUT', '/me/default-tenant', {}, { body: change });
  }
  setDefaultProfile(change: DefaultProfileChange): Promise<{ default_profile: Profile | null }> {
    return this.call('PUT', '/me/default-profile', {}, { body: change });
  }

  // ---- tenants and people ----------------------------------------------------
  listTenants(params?: PageParams): Promise<TenantPage> {
    return this.call('GET', '/tenants', {}, { query: params });
  }
  listPeople(tenantId: Id, params?: PageParams): Promise<MemberPage> {
    return this.call('GET', '/tenants/{tenant_id}/people', { tenant_id: tenantId }, { query: params });
  }
  addMember(tenantId: Id, body: MemberAdd): Promise<Member> {
    return this.call('POST', '/tenants/{tenant_id}/people', { tenant_id: tenantId }, { body });
  }
  setMemberRole(tenantId: Id, personId: Id, body: MemberRoleChange): Promise<Member> {
    return this.call('PUT', '/tenants/{tenant_id}/people/{person_id}/role', { tenant_id: tenantId, person_id: personId }, { body });
  }
  removeMember(tenantId: Id, personId: Id, reason: string): Promise<Member> {
    return this.call(
      'POST',
      '/tenants/{tenant_id}/people/{person_id}/remove',
      { tenant_id: tenantId, person_id: personId },
      { body: reasonOnly(reason) },
    );
  }

  // ---- dashboard -------------------------------------------------------------
  getDashboard(tenantId: Id): Promise<DashboardSummary> {
    return this.call('GET', '/tenants/{tenant_id}/dashboard', { tenant_id: tenantId });
  }

  // ---- catalog ---------------------------------------------------------------
  listCommands(tenantId: Id, params?: CommandListParams): Promise<CatalogCommandPage> {
    return this.call('GET', '/tenants/{tenant_id}/commands', { tenant_id: tenantId }, { query: params });
  }
  setCommandEnabled(tenantId: Id, packId: string, commandPath: string, change: CommandSettingChange): Promise<CommandSetting> {
    return this.call(
      'PUT',
      '/tenants/{tenant_id}/command-settings/{pack_id}/{command_path}',
      { tenant_id: tenantId, pack_id: packId, command_path: commandPath },
      { body: change },
    );
  }
  markCommandReviewed(commandId: Id, reason?: string): Promise<Command> {
    // The reason is optional here (D54): left out when there is none.
    return this.call('POST', '/commands/{command_id}/review', { command_id: commandId }, { body: reason ? { reason } : {} });
  }

  // ---- executions ------------------------------------------------------------
  listExecutions(tenantId: Id, filter?: ExecutionFilter): Promise<ExecutionPage> {
    return this.call('GET', '/tenants/{tenant_id}/executions', { tenant_id: tenantId }, { query: filter });
  }
  getExecution(tenantId: Id, executionId: Id): Promise<ExecutionDetail> {
    return this.call('GET', '/tenants/{tenant_id}/executions/{execution_id}', { tenant_id: tenantId, execution_id: executionId });
  }

  // ---- integrations and connections -------------------------------------------
  listIntegrations(tenantId: Id, params?: PageParams): Promise<IntegrationPage> {
    return this.call('GET', '/tenants/{tenant_id}/integrations', { tenant_id: tenantId }, { query: params });
  }
  listConnections(tenantId: Id, params?: PageParams): Promise<ConnectionPage> {
    return this.call('GET', '/tenants/{tenant_id}/connections', { tenant_id: tenantId }, { query: params });
  }
  createConnection(tenantId: Id, body: ConnectionCreate): Promise<Connection> {
    return this.call('POST', '/tenants/{tenant_id}/connections', { tenant_id: tenantId }, { body });
  }
  updateConnection(tenantId: Id, connectionId: Id, body: ConnectionUpdate): Promise<Connection> {
    return this.call(
      'PATCH',
      '/tenants/{tenant_id}/connections/{connection_id}',
      { tenant_id: tenantId, connection_id: connectionId },
      { body },
    );
  }
  disableConnection(tenantId: Id, connectionId: Id, reason: string): Promise<Connection> {
    return this.call(
      'POST',
      '/tenants/{tenant_id}/connections/{connection_id}/disable',
      { tenant_id: tenantId, connection_id: connectionId },
      { body: reasonOnly(reason) },
    );
  }

  // ---- credential references ---------------------------------------------
  listCredentials(tenantId: Id, params?: PageParams): Promise<CredentialPage> {
    return this.call('GET', '/tenants/{tenant_id}/credentials', { tenant_id: tenantId }, { query: params });
  }
  createCredential(tenantId: Id, body: CredentialCreate): Promise<CredentialRef> {
    return this.call('POST', '/tenants/{tenant_id}/credentials', { tenant_id: tenantId }, { body });
  }
  // The secret travels only in this request's body (never the URL, whose variable part is the
  // variable's name). call() keeps nothing of a request, and an error carries only what the
  // server said, which never quotes the value (api/openapi.yaml, CredentialSecret).
  setCredentialSecret(tenantId: Id, credentialId: Id, variable: string, body: CredentialSecret): Promise<CredentialRef> {
    return this.call(
      'PUT',
      '/tenants/{tenant_id}/credentials/{credential_id}/secrets/{variable}',
      { tenant_id: tenantId, credential_id: credentialId, variable },
      { body },
    );
  }
  removeCredential(tenantId: Id, credentialId: Id, reason: string): Promise<CredentialRef> {
    return this.call(
      'POST',
      '/tenants/{tenant_id}/credentials/{credential_id}/remove',
      { tenant_id: tenantId, credential_id: credentialId },
      { body: reasonOnly(reason) },
    );
  }

  // ---- environments (D81 to D83) ---------------------------------------------
  listEnvironments(params?: EnvironmentListParams): Promise<EnvironmentList> {
    return this.call('GET', '/environments', {}, { query: params });
  }
  createEnvironment(body: EnvironmentCreate): Promise<Environment> {
    return this.call('POST', '/environments', {}, { body });
  }
  labelEnvironment(environmentId: Id, body: EnvironmentLabelChange): Promise<Environment> {
    return this.call('POST', '/environments/{environment_id}/label', { environment_id: environmentId }, { body });
  }
  describeEnvironment(environmentId: Id, body: EnvironmentDescribeChange): Promise<Environment> {
    return this.call('POST', '/environments/{environment_id}/describe', { environment_id: environmentId }, { body });
  }
  setEnvironmentProduction(environmentId: Id, body: EnvironmentProductionChange): Promise<Environment> {
    return this.call('POST', '/environments/{environment_id}/production', { environment_id: environmentId }, { body });
  }
  moveEnvironment(environmentId: Id, body: EnvironmentMove): Promise<Environment> {
    return this.call('POST', '/environments/{environment_id}/move', { environment_id: environmentId }, { body });
  }
  retireEnvironment(environmentId: Id, reason: string): Promise<Environment> {
    return this.call('POST', '/environments/{environment_id}/retire', { environment_id: environmentId }, { body: reasonOnly(reason) });
  }

  // ---- guided onboarding ---------------------------------------------------
  // No body here holds a secret: the page sets each one with setCredentialSecret.
  getOnboardingStatus(tenantId: Id, params?: OnboardingStatusParams): Promise<OnboardingStatusList> {
    return this.call('GET', '/tenants/{tenant_id}/onboarding', { tenant_id: tenantId }, { query: params });
  }
  planOnboarding(tenantId: Id, body: OnboardingInput): Promise<OnboardingPlan> {
    return this.call('POST', '/tenants/{tenant_id}/onboarding/plan', { tenant_id: tenantId }, { body });
  }
  applyOnboarding(tenantId: Id, body: OnboardingApply): Promise<OnboardingResult> {
    return this.call('POST', '/tenants/{tenant_id}/onboarding/apply', { tenant_id: tenantId }, { body });
  }
  rotateOnboarding(tenantId: Id, body: OnboardingRotate): Promise<OnboardingRotation> {
    return this.call('POST', '/tenants/{tenant_id}/onboarding/rotate', { tenant_id: tenantId }, { body });
  }
  listOnboardingTargets(tenantId: Id, body: OnboardingTargetsRequest): Promise<OnboardingTargets> {
    return this.call('POST', '/tenants/{tenant_id}/onboarding/targets', { tenant_id: tenantId }, { body });
  }
  verifyOnboarding(tenantId: Id, body: OnboardingVerifyRequest): Promise<OnboardingVerify> {
    return this.call('POST', '/tenants/{tenant_id}/onboarding/verify', { tenant_id: tenantId }, { body });
  }

  // ---- audit -----------------------------------------------------------------
  listTenantAudit(tenantId: Id, params?: PageParams): Promise<AuditPage> {
    return this.call('GET', '/tenants/{tenant_id}/audit-events', { tenant_id: tenantId }, { query: params });
  }
  listAllAudit(params?: PageParams): Promise<AuditPage> {
    return this.call('GET', '/audit-events', {}, { query: params });
  }
  verifyAudit(): Promise<AuditVerifyResult> {
    return this.call('GET', '/audit-events/verify');
  }

  // ---- the tool store ---------------------------------------------------
  syncTools(body: ToolsSyncRequest): Promise<ToolsSyncResult> {
    return this.call('POST', '/platform/tools/sync', {}, { body });
  }

  // ---- policies --------------------------------------------------------------
  private policyBase(owner: PolicyOwner): [string, Record<string, string>] {
    return owner.kind === 'platform' ? ['/platform/policy', {}] : ['/tenants/{tenant_id}/policy', { tenant_id: owner.tenantId }];
  }
  getPolicy(owner: PolicyOwner): Promise<PolicyDetail> {
    const [base, v] = this.policyBase(owner);
    return this.call('GET', base, v);
  }
  listPolicyVersions(owner: PolicyOwner, params?: PageParams): Promise<PolicyVersionPage> {
    const [base, v] = this.policyBase(owner);
    return this.call('GET', `${base}/versions`, v, { query: params });
  }
  getPolicyVersion(owner: PolicyOwner, number: number): Promise<PolicyDetail> {
    const [base, v] = this.policyBase(owner);
    return this.call('GET', `${base}/versions/{number}`, { ...v, number });
  }
  addRule(owner: PolicyOwner, body: RuleCreate): Promise<PolicyDetail> {
    const [base, v] = this.policyBase(owner);
    return this.call('POST', `${base}/rules`, v, { body });
  }
  removeRule(owner: PolicyOwner, ruleId: Id, reason: string): Promise<PolicyDetail> {
    const [base, v] = this.policyBase(owner);
    return this.call('POST', `${base}/rules/{rule_id}/remove`, { ...v, rule_id: ruleId }, { body: reasonOnly(reason) });
  }
  addWhitelistEntry(owner: PolicyOwner, body: WhitelistEntryCreate): Promise<PolicyDetail> {
    const [base, v] = this.policyBase(owner);
    return this.call('POST', `${base}/whitelist`, v, { body });
  }
  removeWhitelistEntry(owner: PolicyOwner, entryId: Id, reason: string): Promise<PolicyDetail> {
    const [base, v] = this.policyBase(owner);
    return this.call('POST', `${base}/whitelist/{entry_id}/remove`, { ...v, entry_id: entryId }, { body: reasonOnly(reason) });
  }
  rollbackPolicy(owner: PolicyOwner, body: PolicyRollback): Promise<PolicyDetail> {
    const [base, v] = this.policyBase(owner);
    return this.call('POST', `${base}/rollback`, v, { body });
  }
  testPolicy(tenantId: Id, body: SimulateRequest): Promise<SimulateResult> {
    return this.call('POST', '/tenants/{tenant_id}/policy-test', { tenant_id: tenantId }, { body });
  }

  // ---- profiles --------------------------------------------------------------
  private profileBase(owner: PolicyOwner): [string, Record<string, string>] {
    return owner.kind === 'platform' ? ['/platform/profiles', {}] : ['/tenants/{tenant_id}/profiles', { tenant_id: owner.tenantId }];
  }
  listProfiles(owner: PolicyOwner, params?: PageParams): Promise<ProfilePage> {
    const [base, v] = this.profileBase(owner);
    return this.call('GET', base, v, { query: params });
  }
  getProfile(owner: PolicyOwner, profileId: Id): Promise<Profile> {
    const [base, v] = this.profileBase(owner);
    return this.call('GET', `${base}/{profile_id}`, { ...v, profile_id: profileId });
  }
  createProfile(owner: PolicyOwner, body: ProfileCreate): Promise<Profile> {
    const [base, v] = this.profileBase(owner);
    return this.call('POST', base, v, { body });
  }
  disableProfile(owner: PolicyOwner, profileId: Id, reason: string): Promise<Profile> {
    const [base, v] = this.profileBase(owner);
    return this.call('POST', `${base}/{profile_id}/disable`, { ...v, profile_id: profileId }, { body: reasonOnly(reason) });
  }

  // ---- scopes and sessions -----------------------------------------------------
  // The scope token in createScope's answer goes back to the caller and nowhere else:
  // nothing here keeps, logs or caches it.
  createScope(tenantId: Id, body: ScopeCreate): Promise<ScopeCreated> {
    return this.call('POST', '/tenants/{tenant_id}/scopes', { tenant_id: tenantId }, { body });
  }
  listScopes(tenantId: Id, params?: PageParams): Promise<ScopePage> {
    return this.call('GET', '/tenants/{tenant_id}/scopes', { tenant_id: tenantId }, { query: params });
  }
  getScope(tenantId: Id, scopeId: Id): Promise<Scope> {
    return this.call('GET', '/tenants/{tenant_id}/scopes/{scope_id}', { tenant_id: tenantId, scope_id: scopeId });
  }
  revokeScope(tenantId: Id, scopeId: Id, reason?: string): Promise<ScopeRevoked> {
    return this.call(
      'POST',
      '/tenants/{tenant_id}/scopes/{scope_id}/revoke',
      { tenant_id: tenantId, scope_id: scopeId },
      { body: reason ? { reason } : {} },
    );
  }
  revokeSession(tenantId: Id, sessionId: Id, reason?: string): Promise<SessionRevoked> {
    return this.call(
      'POST',
      '/tenants/{tenant_id}/sessions/{session_id}/revoke',
      { tenant_id: tenantId, session_id: sessionId },
      { body: reason ? { reason } : {} },
    );
  }
}
