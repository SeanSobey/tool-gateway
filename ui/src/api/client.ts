// The one typed client every screen uses. Two implementations exist:
//  - HttpApiClient talks to the core's /api/v1 (VITE_API_MODE=http), with sign-in;
//  - MockApiClient serves fixtures in memory (src/api/mock), the default.
// Screens never import either implementation or the fixtures; they get the client
// from ApiProvider (src/api/ApiContext.tsx).
//
// Each method is one operation of api/openapi.yaml (named in its comment). Methods that
// take a PolicyOwner map to the platform's or the tenant's operation of the same name.

import type {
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
  Page,
  PageParams,
  PolicyDetail,
  PolicyOwner,
  PolicyRollback,
  PolicyVersionPage,
  Profile,
  ProfileCreate,
  ProfilePage,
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

export interface ApiClient {
  readonly mode: 'mock' | 'http';

  // me
  /** getMe */
  getMe(): Promise<Me>;
  /** setDefaultTenant */
  setDefaultTenant(change: DefaultTenantChange): Promise<Tenant>;
  /** setDefaultProfile */
  setDefaultProfile(change: DefaultProfileChange): Promise<{ default_profile: Profile | null }>;

  // tenants and people
  /** listTenants */
  listTenants(params?: PageParams): Promise<TenantPage>;
  /** listPeople */
  listPeople(tenantId: Id, params?: PageParams): Promise<MemberPage>;
  /** addMember */
  addMember(tenantId: Id, body: MemberAdd): Promise<Member>;
  /** setMemberRole */
  setMemberRole(tenantId: Id, personId: Id, body: MemberRoleChange): Promise<Member>;
  /** removeMember */
  removeMember(tenantId: Id, personId: Id, reason: string): Promise<Member>;

  // dashboard
  /** getDashboard (not implemented by the core yet) */
  getDashboard(tenantId: Id): Promise<DashboardSummary>;

  // catalog
  /** listCommands */
  listCommands(tenantId: Id, params?: CommandListParams): Promise<CatalogCommandPage>;
  /** setCommandEnabled */
  setCommandEnabled(tenantId: Id, packId: string, commandPath: string, change: CommandSettingChange): Promise<CommandSetting>;
  /** markCommandReviewed */
  markCommandReviewed(commandId: Id, reason?: string): Promise<Command>;

  // executions
  /** listExecutions */
  listExecutions(tenantId: Id, filter?: ExecutionFilter): Promise<ExecutionPage>;
  /** getExecution */
  getExecution(tenantId: Id, executionId: Id): Promise<ExecutionDetail>;

  // integrations and connections
  /** listIntegrations */
  listIntegrations(tenantId: Id, params?: PageParams): Promise<IntegrationPage>;
  /** listConnections */
  listConnections(tenantId: Id, params?: PageParams): Promise<ConnectionPage>;
  /** createConnection */
  createConnection(tenantId: Id, body: ConnectionCreate): Promise<Connection>;
  /** updateConnection */
  updateConnection(tenantId: Id, connectionId: Id, body: ConnectionUpdate): Promise<Connection>;
  /** disableConnection */
  disableConnection(tenantId: Id, connectionId: Id, reason: string): Promise<Connection>;

  // credential references: references only, never a secret in an answer
  /** listCredentials */
  listCredentials(tenantId: Id, params?: PageParams): Promise<CredentialPage>;
  /** createCredential */
  createCredential(tenantId: Id, body: CredentialCreate): Promise<CredentialRef>;
  /**
   * setCredentialSecret: the value goes in the request body, once. No implementation keeps,
   * logs or caches it, and the caller forgets it when the call settles.
   */
  setCredentialSecret(tenantId: Id, credentialId: Id, variable: string, body: CredentialSecret): Promise<CredentialRef>;
  /** removeCredential */
  removeCredential(tenantId: Id, credentialId: Id, reason: string): Promise<CredentialRef>;

  // environments (D81 to D83): one platform-wide list; anyone signed in reads it, a platform
  // administrator changes it, each change with a reason. The path takes the id, never the label.
  /** listEnvironments: active first, each group in position order */
  listEnvironments(params?: EnvironmentListParams): Promise<EnvironmentList>;
  /** createEnvironment: the core makes the id */
  createEnvironment(body: EnvironmentCreate): Promise<Environment>;
  /** labelEnvironment */
  labelEnvironment(environmentId: Id, body: EnvironmentLabelChange): Promise<Environment>;
  /** describeEnvironment */
  describeEnvironment(environmentId: Id, body: EnvironmentDescribeChange): Promise<Environment>;
  /** setEnvironmentProduction */
  setEnvironmentProduction(environmentId: Id, body: EnvironmentProductionChange): Promise<Environment>;
  /** moveEnvironment: to a 1-based place among the active environments */
  moveEnvironment(environmentId: Id, body: EnvironmentMove): Promise<Environment>;
  /** retireEnvironment: refused while anything uses it (environment_in_use) */
  retireEnvironment(environmentId: Id, reason: string): Promise<Environment>;

  // guided onboarding: no body or answer holds a secret; the page sets each secret
  // with setCredentialSecret after apply or rotate names the variables
  /** getOnboardingStatus */
  getOnboardingStatus(tenantId: Id, params?: OnboardingStatusParams): Promise<OnboardingStatusList>;
  /** planOnboarding: writes nothing */
  planOnboarding(tenantId: Id, body: OnboardingInput): Promise<OnboardingPlan>;
  /** applyOnboarding: idempotent, step by step */
  applyOnboarding(tenantId: Id, body: OnboardingApply): Promise<OnboardingResult>;
  /** rotateOnboarding: names the reference and the variables to set again */
  rotateOnboarding(tenantId: Id, body: OnboardingRotate): Promise<OnboardingRotation>;
  /** listOnboardingTargets: value and label pairs only, none preselected */
  listOnboardingTargets(tenantId: Id, body: OnboardingTargetsRequest): Promise<OnboardingTargets>;
  /** verifyOnboarding */
  verifyOnboarding(tenantId: Id, body: OnboardingVerifyRequest): Promise<OnboardingVerify>;

  // audit
  /** listTenantAudit */
  listTenantAudit(tenantId: Id, params?: PageParams): Promise<AuditPage>;
  /** listAllAudit */
  listAllAudit(params?: PageParams): Promise<AuditPage>;
  /** verifyAudit */
  verifyAudit(): Promise<AuditVerifyResult>;

  // the tool store, platform administrators
  /**
   * syncTools: installs what the reviewed lock file lists, or with dry_run reports every
   * entry's state and changes nothing. The body holds only a reason and dry_run: no request
   * can name a URL, a file or a version to install.
   */
  syncTools(body: ToolsSyncRequest): Promise<ToolsSyncResult>;

  // policies
  /** getPlatformPolicy, getTenantPolicy */
  getPolicy(owner: PolicyOwner): Promise<PolicyDetail>;
  /** listPlatformPolicyVersions, listTenantPolicyVersions */
  listPolicyVersions(owner: PolicyOwner, params?: PageParams): Promise<PolicyVersionPage>;
  /** getPlatformPolicyVersion, getTenantPolicyVersion */
  getPolicyVersion(owner: PolicyOwner, number: number): Promise<PolicyDetail>;
  /** addPlatformRule, addTenantRule */
  addRule(owner: PolicyOwner, body: RuleCreate): Promise<PolicyDetail>;
  /** removePlatformRule, removeTenantRule */
  removeRule(owner: PolicyOwner, ruleId: Id, reason: string): Promise<PolicyDetail>;
  /** addPlatformWhitelistEntry, addTenantWhitelistEntry */
  addWhitelistEntry(owner: PolicyOwner, body: WhitelistEntryCreate): Promise<PolicyDetail>;
  /** removePlatformWhitelistEntry, removeTenantWhitelistEntry */
  removeWhitelistEntry(owner: PolicyOwner, entryId: Id, reason: string): Promise<PolicyDetail>;
  /** rollbackPlatformPolicy, rollbackTenantPolicy */
  rollbackPolicy(owner: PolicyOwner, body: PolicyRollback): Promise<PolicyDetail>;
  /** testPolicy (the simulator) */
  testPolicy(tenantId: Id, body: SimulateRequest): Promise<SimulateResult>;

  // profiles
  /** listPlatformProfiles, listTenantProfiles (the tenant's own, then the platform's) */
  listProfiles(owner: PolicyOwner, params?: PageParams): Promise<ProfilePage>;
  /** getPlatformProfile, getTenantProfile */
  getProfile(owner: PolicyOwner, profileId: Id): Promise<Profile>;
  /** createPlatformProfile, createTenantProfile */
  createProfile(owner: PolicyOwner, body: ProfileCreate): Promise<Profile>;
  /** disablePlatformProfile, disableTenantProfile */
  disableProfile(owner: PolicyOwner, profileId: Id, reason: string): Promise<Profile>;

  // scopes and sessions
  /** createScope: from the caller's session. The token is in the answer this once. */
  createScope(tenantId: Id, body: ScopeCreate): Promise<ScopeCreated>;
  /** listScopes: a member's own, or every one for an administrator */
  listScopes(tenantId: Id, params?: PageParams): Promise<ScopePage>;
  /** getScope */
  getScope(tenantId: Id, scopeId: Id): Promise<Scope>;
  /** revokeScope: the scope and every scope created from it */
  revokeScope(tenantId: Id, scopeId: Id, reason?: string): Promise<ScopeRevoked>;
  /** revokeSession: the session and every scope descended from it */
  revokeSession(tenantId: Id, sessionId: Id, reason?: string): Promise<SessionRevoked>;
}

/**
 * An answer that was not a success. `message` is what the server said, never anything
 * from the request: no header, no token, no body.
 */
export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly traceId: string | undefined;

  constructor(status: number, code: string, message: string, traceId?: string) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.code = code;
    this.traceId = traceId;
  }
}

/** Reads every page of a cursor-paged list. */
export async function readAll<T>(fetchPage: (cursor: string | null) => Promise<Page<T>>, maxPages = 50): Promise<T[]> {
  const out: T[] = [];
  let cursor: string | null = null;
  for (let i = 0; i < maxPages; i++) {
    const page: Page<T> = await fetchPage(cursor);
    out.push(...page.items);
    if (!page.next_cursor) break;
    cursor = page.next_cursor;
  }
  return out;
}
