// Names for the admin API v1 types, every one taken from the contract (api/openapi.yaml)
// through ./schema.gen.ts, which `pnpm gen:api` generates with openapi-typescript. Nothing
// here declares a field of its own: a contract change that the UI does not follow fails
// `pnpm typecheck`, and a stale schema.gen.ts fails `pnpm test`.
import type { components, operations } from './schema.gen';

type S = components['schemas'];

export type Id = S['Id'];
export type Time = S['Time'];

export type ApiErrorBody = S['Error'];

export type Tenant = S['Tenant'];
export type TenantKind = Tenant['kind'];
export type Person = S['Person'];
export type Member = S['Member'];
export type MemberAdd = S['MemberAdd'];
export type MemberRoleChange = S['MemberRoleChange'];
export type PersonName = S['PersonName'];
export type SignInExchange = S['SignInExchange'];
export type SignInSession = S['SignInSession'];
export type TenantRole = S['TenantRole'];
export type Me = S['Me'];
export type MembershipRole = TenantRole['role'];
export type DefaultTenantChange = S['DefaultTenantChange'];
export type DefaultProfileChange = S['DefaultProfileChange'];
export type ReasonOnly = S['ReasonOnly'];

export type TargetKind = S['TargetKind'];
export type Pack = S['Pack'];
export type AdapterKind = Pack['adapter_kind'];
export type BackendVersion = S['BackendVersion'];
export type Grammar = S['Grammar'];
export type FlagSpec = S['FlagSpec'];
export type ArgumentSpec = S['ArgumentSpec'];
export type ValueType = FlagSpec['type'];

export type Command = S['Command'];
export type CommandSchema = Command['schema'];
export type TargetArgs = Command['target_args'];
export type Operation = Command['operation'];
export type Risk = Command['risk'];
export type ReviewState = Command['review_state'];
export type CommandSetting = S['CommandSetting'];
export type CommandSettingChange = S['CommandSettingChange'];
export type CatalogCommand = S['CatalogCommand'];

export type Environment = S['Environment'];
export type EnvironmentStatus = Environment['status'];
/** The environment a stored row names (D83): its label, and whether it is retired. */
export type EnvironmentRef = S['EnvironmentRef'];
export type EnvironmentList = S['EnvironmentList'];
export type EnvironmentCreate = S['EnvironmentCreate'];
export type EnvironmentLabelChange = S['EnvironmentLabelChange'];
export type EnvironmentDescribeChange = S['EnvironmentDescribeChange'];
export type EnvironmentProductionChange = S['EnvironmentProductionChange'];
export type EnvironmentMove = S['EnvironmentMove'];
/** Query of `listEnvironments`. */
export type EnvironmentListParams = Query<'listEnvironments'>;
export type CredentialRef = S['CredentialRef'];
export type CredentialProvider = CredentialRef['provider'];
export type CredentialCreate = S['CredentialCreate'];
/** The body that sets one secret. Its value goes into the request body once and nowhere else. */
export type CredentialSecret = S['CredentialSecret'];
export type HealthStatus = S['HealthStatus'];
export type Connection = S['Connection'];
export type ConnectionCreate = S['ConnectionCreate'];
export type ConnectionUpdate = S['ConnectionUpdate'];
export type Integration = S['Integration'];

export type Rule = S['Rule'];
export type RuleCreate = S['RuleCreate'];
export type RuleEffect = Rule['effect'];
export type RuleSubjectKind = Rule['subject_kind'];
export type WhitelistEntry = S['WhitelistEntry'];
export type WhitelistEntryCreate = S['WhitelistEntryCreate'];
export type Policy = S['Policy'];
export type PolicyVersion = S['PolicyVersion'];
export type PolicyDetail = S['PolicyDetail'];
export type PolicyRollback = S['PolicyRollback'];
export type Profile = S['Profile'];
export type ProfileCreate = S['ProfileCreate'];
export type SimulateRequest = S['SimulateRequest'];
export type SimulateResult = S['SimulateResult'];
export type DecidingRule = S['DecidingRule'];
export type ArgumentConstraints = S['ArgumentConstraints'];
export type Constraint = S['Constraint'];
export type Limits = S['Limits'];
export type EffectiveLimits = S['EffectiveLimits'];

export type Session = S['Session'];
export type Scope = S['Scope'];
export type ScopeStatus = Scope['status'];
export type ScopeCommand = S['ScopeCommand'];
export type ScopeTarget = S['ScopeTarget'];
export type ScopeCreate = S['ScopeCreate'];
export type ScopeCreated = S['ScopeCreated'];
export type ScopePage = S['ScopePage'];
export type ReasonOptional = S['ReasonOptional'];
/** The answer of `revokeScope`. */
export type ScopeRevoked = operations['revokeScope']['responses'][200]['content']['application/json'];
/** The answer of `revokeSession`. */
export type SessionRevoked = operations['revokeSession']['responses'][200]['content']['application/json'];

export type Decision = S['Decision'];
export type DecisionSource = S['DecisionSource'];
export type ExecutionStatus = S['ExecutionStatus'];
export type Execution = S['Execution'];
export type ExecutionDetail = S['ExecutionDetail'];
export type VolumeBucket = S['VolumeBucket'];
export type DashboardSummary = S['DashboardSummary'];
export type AuditEvent = S['AuditEvent'];
export type AuditVerifyResult = S['AuditVerifyResult'];

// The tool store
export type ToolsSyncRequest = S['ToolsSyncRequest'];
export type ToolsSyncResult = S['ToolsSyncResult'];
export type ToolEntry = S['ToolEntry'];
export type ToolState = ToolEntry['state'];
export type ToolAction = ToolEntry['action'];
export type RetiredTool = S['RetiredTool'];

// Guided onboarding (D71 to D73). No onboarding body ever holds a secret: secrets go
// only through `setCredentialSecret`.
export type TargetPick = S['TargetPick'];
export type OnboardingInput = S['OnboardingInput'];
export type OnboardingApply = S['OnboardingApply'];
export type OnboardingStep = S['OnboardingStep'];
export type OnboardingStepId = OnboardingStep['id'];
export type OnboardingStepState = OnboardingStep['state'];
export type OnboardingVariable = S['OnboardingVariable'];
export type OnboardingHostImport = S['OnboardingHostImport'];
export type OnboardingPlan = S['OnboardingPlan'];
export type OnboardingReadView = OnboardingPlan['reads'][number];
export type OnboardingTargetKind = OnboardingPlan['target_kinds'][number];
export type OnboardingProvider = OnboardingPlan['providers'][number]['provider'];
export type OnboardingResult = S['OnboardingResult'];
export type OnboardingRotate = S['OnboardingRotate'];
export type OnboardingRotation = S['OnboardingRotation'];
export type OnboardingTargetsRequest = S['OnboardingTargetsRequest'];
export type OnboardingTargets = S['OnboardingTargets'];
export type OnboardingVerifyRequest = S['OnboardingVerifyRequest'];
export type OnboardingVerify = S['OnboardingVerify'];
export type OnboardingStatus = S['OnboardingStatus'];
export type OnboardingStatusList = S['OnboardingStatusList'];
/** Query of `getOnboardingStatus`. */
export type OnboardingStatusParams = Query<'getOnboardingStatus'>;

export type TenantPage = S['TenantPage'];
export type MemberPage = S['MemberPage'];
export type ConnectionPage = S['ConnectionPage'];
export type CredentialPage = S['CredentialPage'];
export type AuditPage = S['AuditPage'];
export type CatalogCommandPage = S['CatalogCommandPage'];
export type ExecutionPage = S['ExecutionPage'];
export type IntegrationPage = S['IntegrationPage'];
export type PolicyVersionPage = S['PolicyVersionPage'];
export type ProfilePage = S['ProfilePage'];

/** Every list page in the contract has this shape (`{items, next_cursor}`). */
export interface Page<T> {
  items: T[];
  next_cursor: string | null;
}

// ---- query parameters ---------------------------------------------------------
// From the operations' `parameters`. The UI passes `cursor: null` for a first page,
// which the HTTP client leaves out of the query.

type Query<Op extends keyof operations> = NonNullable<operations[Op]['parameters']['query']>;
type WithNullCursor<Q> = Omit<Q, 'cursor'> & { cursor?: string | null };

/** `cursor` and `limit` of every list operation. */
export type PageParams = WithNullCursor<Query<'listTenants'>>;

/** Query of `listExecutions`. */
export type ExecutionFilter = WithNullCursor<Query<'listExecutions'>>;

/** Query of `listCommands`. */
export type CommandListParams = WithNullCursor<Query<'listCommands'>>;

/** Whose policy or profiles an operation addresses: the platform's or one tenant's. */
export type PolicyOwner = { kind: 'platform' } | { kind: 'tenant'; tenantId: Id };
