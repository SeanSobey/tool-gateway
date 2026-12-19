package storage

import (
	"encoding/json"
	"time"
)

// Values of the text columns that take a fixed set of values.
const (
	TenantIndividual = "individual"
	TenantTeam       = "team"
	TenantDepartment = "department"

	StatusActive    = "active"
	StatusSuspended = "suspended"
	StatusDisabled  = "disabled"

	RoleMember = "member"
	RoleAdmin  = "admin"

	ProviderHost = "host"
	// ProviderOSStore keeps a reference's secrets in the operating
	// system's credential store (the Windows Credential Manager), one entry
	// per variable, under a name the gateway derives from the reference's
	// id (D52).
	ProviderOSStore = "os_store"
	// ProviderEnvFile reads a reference's variables from an env file the
	// reference names (D52).
	ProviderEnvFile = "env_file"
	// ProviderVolumeStore keeps a reference's secrets as files in the
	// state folder's secrets/ (docker mode), one per variable, under
	// the same names as os_store: the developer's own Docker volume.
	ProviderVolumeStore = "volume_store"

	OriginHost  = "host"
	OriginStore = "store"

	VersionDeclared  = "declared"
	VersionInstalled = "installed"
	VersionFailed    = "failed"
	VersionRetired   = "retired"

	ReviewNew      = "new"
	ReviewChanged  = "changed"
	ReviewReviewed = "reviewed"
	ReviewRemoved  = "removed"

	HealthHealthy    = "healthy"
	HealthDegraded   = "degraded"
	HealthFailing    = "failing"
	HealthNotChecked = "not_checked"

	ClientClaudeCode = "claude-code"
	ClientKiro       = "kiro"
	ClientAdminUI    = "admin-ui"
	ClientOther      = "other"
	// ClientOnboarding (decision D72) is the client kind of
	// the session an onboarding verify or target listing is recorded in: a
	// session row with no token, which can never authenticate, so the
	// execution log tells those runs from an agent's. Like admin-ui it is
	// not in ClientKinds: no client can ask for it.
	ClientOnboarding = "onboarding"
)

// Tenant kinds, roles and client kinds as lists, for validation.
var (
	TenantKinds = []string{TenantIndividual, TenantTeam, TenantDepartment}
	Roles       = []string{RoleMember, RoleAdmin}
	ClientKinds = []string{ClientClaudeCode, ClientKiro, ClientOther}
)

// Tenant is a row of `tenant`.
type Tenant struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Name      string    `json:"name"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

// Person is a row of `person`. DefaultTenantID is the tenant `tg use` chose;
// empty when none was chosen.
type Person struct {
	ID              string `json:"id"`
	DisplayName     string `json:"display_name"`
	ExternalID      string `json:"external_id"`
	IsPlatformAdmin bool   `json:"is_platform_admin"`
	Status          string `json:"status"`
	DefaultTenantID string `json:"default_tenant_id,omitempty"`
	// DefaultProfileID is the profile `tg use --profile` chose. It applies
	// only to requests in the default tenant, and is cleared when the
	// default tenant changes.
	DefaultProfileID string `json:"default_profile_id,omitempty"`
}

// Membership is a row of `membership`. Until is nil while it is current.
type Membership struct {
	PersonID string     `json:"person_id"`
	TenantID string     `json:"tenant_id"`
	Role     string     `json:"role"`
	Since    time.Time  `json:"since"`
	Until    *time.Time `json:"until"`
}

// Member is a membership together with its person.
type Member struct {
	Membership
	Person Person `json:"person"`
}

// Environment is a row of `environment` (decisions D81 to D83,
// migration 0008). TenantID is empty for the platform's environments, the
// only ones there are. The id never changes and is never reused; Label is
// the human name, unique among active environments case-insensitively, and
// may change. Position orders the list. A retired environment is never
// written to again, and is kept: rows that name it keep naming it.
type Environment struct {
	ID           string     `json:"id"`
	TenantID     string     `json:"tenant_id"`
	Label        string     `json:"label"`
	Description  string     `json:"description"`
	IsProduction bool       `json:"is_production"`
	Position     int        `json:"position"`
	Status       string     `json:"status"`
	RetiredAt    *time.Time `json:"retired_at"`
}

// Values of environment.status.
const (
	EnvironmentActive  = "active"
	EnvironmentRetired = "retired"
)

// EnvironmentUse is what keeps an environment from being retired: counts
// per kind, with the names of the tenants involved ("" for the platform's
// own policy).
type EnvironmentUse struct {
	Connections       int
	ConnectionTenants []string
	Rules             int
	RuleTenants       []string
	WhitelistEntries  int
	WhitelistTenants  []string
	Scopes            int
	ScopeTenants      []string
}

// InUse reports whether anything in u keeps the environment in use.
func (u *EnvironmentUse) InUse() bool {
	return u.Connections+u.Rules+u.WhitelistEntries+u.Scopes > 0
}

// CredentialRef is a row of `credential_ref`. It never holds a secret.
type CredentialRef struct {
	ID              string     `json:"id"`
	TenantID        string     `json:"tenant_id"`
	Provider        string     `json:"provider"`
	Locator         string     `json:"locator"`
	ExpiresAt       *time.Time `json:"expires_at"`
	RotatedAt       *time.Time `json:"rotated_at"`
	LastCheckAt     *time.Time `json:"last_check_at"`
	LastCheckStatus string     `json:"last_check_status"`
	// Variables are the names of the variables the reference
	// supplies to a server's environment; never their values. Empty for
	// the host provider.
	Variables []string `json:"variables"`
	// RemovedAt is when the reference was removed; a removed
	// reference is never used again.
	RemovedAt *time.Time `json:"removed_at"`
}

// Connection is a row of `connection`. EnvironmentID is empty for a system
// with no environments. BackendVersionID is empty only for a connection
// imported before any version of its backend was seen.
type Connection struct {
	ID                  string          `json:"id"`
	TenantID            string          `json:"tenant_id"`
	PackID              string          `json:"pack_id"`
	EnvironmentID       string          `json:"environment_id"`
	Name                string          `json:"name"`
	UpstreamURL         string          `json:"upstream_url"`
	CredentialRefID     string          `json:"credential_ref_id"`
	BackendVersionID    string          `json:"backend_version_id"`
	RequireExactGrammar bool            `json:"require_exact_grammar"`
	Settings            json.RawMessage `json:"settings"`
	Status              string          `json:"status"`
	LastHealthAt        *time.Time      `json:"last_health_at"`
	LastHealthStatus    string          `json:"last_health_status"`
	CreatedAt           time.Time       `json:"created_at"`
}

// Pack is a row of `pack`.
type Pack struct {
	ID          string    `json:"id"`
	AdapterKind string    `json:"adapter_kind"`
	Title       string    `json:"title"`
	TargetKinds []string  `json:"target_kinds"`
	ContentHash string    `json:"content_hash"`
	LoadedAt    time.Time `json:"loaded_at"`
}

// BackendVersion is a row of `backend_version`.
type BackendVersion struct {
	ID          string     `json:"id"`
	PackID      string     `json:"pack_id"`
	Version     string     `json:"version"`
	Origin      string     `json:"origin"`
	SourceURL   string     `json:"source_url"`
	Checksum    string     `json:"checksum"`
	InstallPath string     `json:"install_path"`
	Status      string     `json:"status"`
	CheckedAt   *time.Time `json:"checked_at"`
	// ExecutableChecksum (store versions) is the SHA-256 of the file
	// the version starts, taken at install and checked at every start;
	// StatusReason says why a version is failed.
	ExecutableChecksum string `json:"executable_checksum,omitempty"`
	StatusReason       string `json:"status_reason,omitempty"`
}

// Grammar is a row of `grammar`. File is the grammar file's path inside the
// pack; with PackID it identifies the row.
type Grammar struct {
	ID           string    `json:"id"`
	PackID       string    `json:"pack_id"`
	File         string    `json:"file"`
	VersionRange string    `json:"version_range"`
	ContentHash  string    `json:"content_hash"`
	LoadedAt     time.Time `json:"loaded_at"`
}

// Command is a row of `command`, the tool catalog.
type Command struct {
	ID                 string          `json:"id"`
	GrammarID          string          `json:"grammar_id"`
	PackID             string          `json:"pack_id"`
	Path               string          `json:"path"`
	Operation          string          `json:"operation"`
	Risk               string          `json:"risk"`
	TargetArgs         json.RawMessage `json:"target_args"`
	ExposesCredentials bool            `json:"exposes_credentials"`
	NeedsLocalFiles    bool            `json:"needs_local_files"`
	CacheSeconds       int             `json:"cache_seconds"`
	FreeForm           bool            `json:"free_form"`
	Schema             json.RawMessage `json:"schema"`
	SchemaHash         string          `json:"schema_hash"`
	Description        string          `json:"description"`
	ReviewState        string          `json:"review_state"`
	FirstSeenAt        time.Time       `json:"first_seen_at"`
	ChangedAt          time.Time       `json:"changed_at"`
}

// Session is a row of `session`. A session is issued with a
// token, of which only the hash is kept (TokenHash, never shown in JSON).
// Sessions written have no token and no expiry, and can
// never be used to authenticate.
type Session struct {
	ID         string     `json:"id"`
	TenantID   string     `json:"tenant_id"`
	PersonID   string     `json:"person_id"`
	ProfileID  string     `json:"profile_id"`
	ClientKind string     `json:"client_kind"`
	TokenHash  string     `json:"-"`
	StartedAt  time.Time  `json:"started_at"`
	ExpiresAt  *time.Time `json:"expires_at"`
	RevokedAt  *time.Time `json:"revoked_at"`
}

// ScopeCommand is one command pattern a scope allows, in one pack.
type ScopeCommand struct {
	PackID  string `json:"pack_id"`
	Pattern string `json:"command_pattern"`
}

// ScopeTarget is one target pattern a scope allows, for one pack and target
// kind.
type ScopeTarget struct {
	PackID     string `json:"pack_id"`
	TargetKind string `json:"target_kind"`
	Pattern    string `json:"pattern"`
	// ParentTarget is the primary target a secondary pattern belongs to
	// (D56): the site of a project or space. Left out of the stored JSON
	// for a primary pattern, so scopes written before it read unchanged.
	ParentTarget string `json:"parent_target,omitempty"`
}

// Scope is a row of `scope`: a narrower set of permissions a
// parent hands to a subagent. SessionID is the session it descends from;
// ParentScopeID is set when it narrows another scope. Only CallsUsed and
// RevokedAt ever change after it is written.
type Scope struct {
	ID            string         `json:"id"`
	TenantID      string         `json:"tenant_id"`
	SessionID     string         `json:"session_id"`
	ParentScopeID string         `json:"parent_scope_id"`
	PersonID      string         `json:"person_id"`
	Commands      []ScopeCommand `json:"allowed_commands"`
	Targets       []ScopeTarget  `json:"allowed_targets"`
	// EnvironmentIDs are the environments the scope allows (D143,
	// migration 0010): nil for every environment. A non-nil empty list is
	// a listed scope with no environment, which InsertScope refuses and
	// the scope checks fail closed on.
	EnvironmentIDs []string   `json:"environment_ids"`
	MaxCalls       int        `json:"max_calls"`
	CallsUsed      int        `json:"calls_used"`
	TokenHash      string     `json:"-"`
	CreatedAt      time.Time  `json:"created_at"`
	ExpiresAt      time.Time  `json:"expires_at"`
	RevokedAt      *time.Time `json:"revoked_at"`
}

// ScopeFilter selects a tenant's scopes, newest first. PersonID "" for every
// person's. Before is the cursor.
type ScopeFilter struct {
	PersonID string
	// Subtree, when set, keeps only that scope and the scopes created from
	// it, at any depth (D58).
	Subtree string
	Before  string
	Limit   int
}

// Execution is a row of `execution`: one request, allowed or not. Field
// names follow docs/data-model.md section 8. Empty strings are stored as
// nulls.
type Execution struct {
	ID               string `json:"id"`
	TenantID         string `json:"tenant_id"`
	PersonID         string `json:"person_id"`
	SessionID        string `json:"session_id"`
	ScopeID          string `json:"scope_id,omitempty"`
	TraceID          string `json:"trace_id"`
	PackID           string `json:"pack_id,omitempty"`
	CommandPath      string `json:"command_path,omitempty"`
	ConnectionID     string `json:"connection_id,omitempty"`
	EnvironmentID    string `json:"environment_id,omitempty"`
	BackendVersionID string `json:"backend_version_id,omitempty"`
	GrammarID        string `json:"grammar_id,omitempty"`
	Unverified       bool   `json:"unverified_version"`
	TargetKind       string `json:"target_kind,omitempty"`
	Target           string `json:"target,omitempty"`
	// The secondary target (D56, migration 0005): the kind the command
	// acts in inside its target, and the one it named ("" when it named
	// none), with the whitelist entry that let it through.
	SecondaryTargetKind       string    `json:"secondary_target_kind,omitempty"`
	SecondaryTarget           string    `json:"secondary_target,omitempty"`
	SecondaryWhitelistEntryID string    `json:"secondary_whitelist_entry_id,omitempty"`
	Operation                 string    `json:"operation,omitempty"`
	Risk                      string    `json:"risk,omitempty"`
	Arguments                 []string  `json:"arguments,omitempty"`
	RequestHash               string    `json:"request_hash,omitempty"`
	Decision                  string    `json:"decision"`
	DecisionSource            string    `json:"decision_source"`
	PolicyVersionID           string    `json:"policy_version_id,omitempty"`
	RuleID                    string    `json:"rule_id,omitempty"`
	WhitelistEntryID          string    `json:"whitelist_entry_id,omitempty"`
	DecisionReason            string    `json:"decision_reason"`
	Status                    string    `json:"status"`
	ExitCode                  int       `json:"exit_code"`
	StartedAt                 time.Time `json:"started_at"`
	GatewayMS                 int64     `json:"gateway_ms"`
	BackendMS                 int64     `json:"backend_ms"`
	ResultBytes               int64     `json:"result_bytes"`
	Truncated                 bool      `json:"truncated"`
	CacheHit                  bool      `json:"cache_hit"`
	Error                     string    `json:"error,omitempty"`
	// EffectiveLimits are the limits the request ran under, as JSON, when
	// a rule made them tighter than the pack's defaults.
	EffectiveLimits json.RawMessage `json:"effective_limits,omitempty"`
	// Seq is the execution's place in commit order (migration 0009, D107),
	// set by the store at insert; 0 for a row written before it. The
	// OpenTelemetry export's cursor follows it. Not part of any answer.
	Seq int64 `json:"-"`
	// FreeFormPositions are the positions in Arguments that hold a
	// free-form value (a query), from the grammar (D106): the export ships
	// those as a length and an HMAC, never as text. Not part of any answer.
	FreeFormPositions []int `json:"-"`
	// What a write left behind (D146, migration 0011), filled before the
	// row is inserted: ResultRef the object it made ("group/project!42")
	// and ResultURL its address, both "" unless the write succeeded and
	// printed the URL its pack's result template expects; Content the
	// content values it sent (a byte count and a digest each, never the
	// text), nil when none.
	ResultRef string         `json:"result_ref,omitempty"`
	ResultURL string         `json:"result_url,omitempty"`
	Content   []ContentValue `json:"content,omitempty"`
	// D153, migration 0012: the approval the run used ("" when none), and
	// whether the request gave a flag its pack marks side_effect_free (a dry
	// run, which needs no approval). Filled before the insert.
	ApprovalID string `json:"approval_id,omitempty"`
	DryRun     bool   `json:"dry_run,omitempty"`
}

// ContentValue is one content value a write sent (D149, an element of the
// execution's content column): its flag, its length in bytes of UTF-8 and
// the SHA-256 of its text ("sha256:" and hex), so the row says what was sent
// without holding it.
type ContentValue struct {
	Flag   string `json:"flag"`
	Bytes  int    `json:"bytes"`
	SHA256 string `json:"sha256"`
	// File, Name and Direction describe a file (D153): a file the client
	// sent (direction in), or one the backend wrote and the core returned
	// (out; Bytes and SHA256 are what came back, 0 and "" when nothing did).
	// Name is the file's path inside the client's root, for display. Left
	// out for a content value, so earlier rows read the same.
	File      bool   `json:"file,omitempty"`
	Name      string `json:"name,omitempty"`
	Direction string `json:"direction,omitempty"`
}

// Export streams (migration 0009): what an export cursor follows.
const (
	ExportExecutions = "execution" // one tenant's executions, by seq
	ExportAudit      = "audit"     // the audit chain, by seq
)

// ExportCursor is a row of `export_cursor`: how far the OpenTelemetry
// export has shipped one stream (D107). TenantID is empty for the audit
// stream.
type ExportCursor struct {
	Stream   string
	TenantID string
	// Position is the last seq the endpoint accepted, or that was skipped
	// after a permanent refusal (D108).
	Position int64
	// LastHash is the hash of the audit event at Position ("" for the
	// execution stream, and for an audit cursor at 0).
	LastHash  string
	EnabledAt time.Time
	// LastSuccessAt is when the endpoint last accepted a batch.
	LastSuccessAt *time.Time
	// LastError is the last failure, redacted, and when it happened.
	LastError      string
	LastErrorAt    *time.Time
	SkippedBatches int64
	// Refusing is set by a skip and cleared by the next accepted batch: the
	// endpoint is refusing this stream's batches for good (D108). Only the
	// first skip of such an episode writes an audit event.
	Refusing bool
}

// ExportAdvance moves an export cursor from From to To, in one statement:
// after a batch the endpoint accepted (Skipped false: LastSuccessAt is set),
// or one it refused permanently and that is skipped (Skipped true:
// SkippedBatches rises by one and Error is recorded as the last error).
type ExportAdvance struct {
	From, To int64
	LastHash string
	At       time.Time
	Skipped  bool
	Error    string
}

// ExportCursorStore reads and writes the export cursor of one handle: a
// tenant's handle has its executions' cursor, the platform's handle the
// audit chain's.
type ExportCursorStore interface {
	// GetExportCursor returns the handle's cursor, or ErrNotFound when
	// export never started for it.
	GetExportCursor() (*ExportCursor, error)
	// CreateExportCursor starts the handle's cursor at position (and, for
	// the audit chain, the hash of the event there). ErrConflict when it
	// exists.
	CreateExportCursor(position int64, lastHash string, at time.Time) error
	// AdvanceExportCursor moves the cursor. It changes nothing and returns
	// ErrNotFound when the cursor is not at a.From (another core moved it).
	AdvanceExportCursor(a ExportAdvance) error
	// NoteExportError records a failure that leaves the cursor where it is.
	NoteExportError(msg string, at time.Time) error
}

// AuditEvent is a row of `audit_event`. TenantID is empty for a platform
// action. Before and After are redacted JSON, or nil. Seq, PrevHash and Hash
// are set by the store when the row is appended.
type AuditEvent struct {
	Seq           int64           `json:"seq"`
	ID            string          `json:"id"`
	TenantID      string          `json:"tenant_id"`
	ActorPersonID string          `json:"actor_person_id"`
	Action        string          `json:"action"`
	ObjectKind    string          `json:"object_kind"`
	ObjectID      string          `json:"object_id"`
	Before        json.RawMessage `json:"before"`
	After         json.RawMessage `json:"after"`
	Reason        string          `json:"reason"`
	At            time.Time       `json:"at"`
	PrevHash      string          `json:"prev_hash"`
	Hash          string          `json:"hash"`
}

// Profile is a row of `profile`. TenantID is empty for a platform profile,
// which any tenant may use.
type Profile struct {
	ID          string    `json:"id"`
	TenantID    string    `json:"tenant_id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Status      string    `json:"status"`
	CreatedAt   time.Time `json:"created_at"`
}

// Policy is a row of `policy`: the one policy of the platform (TenantID
// empty) or of one tenant. CurrentVersionID is the version in force.
type Policy struct {
	ID               string    `json:"id"`
	TenantID         string    `json:"tenant_id"`
	Name             string    `json:"name"`
	CurrentVersionID string    `json:"current_version_id"`
	CreatedAt        time.Time `json:"created_at"`
}

// PolicyVersion is a row of `policy_version`. A version holds the whole
// rule and whitelist set; it is never changed after it is written.
type PolicyVersion struct {
	ID             string    `json:"id"`
	PolicyID       string    `json:"policy_id"`
	TenantID       string    `json:"tenant_id"`
	Number         int       `json:"number"`
	AuthorPersonID string    `json:"author_person_id"`
	Reason         string    `json:"reason"`
	CreatedAt      time.Time `json:"created_at"`
}

// Rule is a row of `rule`. Position orders the rules of one version.
// SubjectID is empty for a platform rule that applies to every tenant.
// ArgumentConstraints and Limits are validated when a rule is written and stored in their normalised form; `{}` when the rule has none.
type Rule struct {
	ID              string `json:"id"`
	PolicyVersionID string `json:"policy_version_id"`
	TenantID        string `json:"tenant_id"`
	Position        int    `json:"position"`
	Effect          string `json:"effect"`
	SubjectKind     string `json:"subject_kind"`
	SubjectID       string `json:"subject_id"`
	PackID          string `json:"pack_id"`
	CommandPattern  string `json:"command_pattern"`
	VersionRange    string `json:"version_range"`
	// EnvironmentIDs are the environments the rule covers (D143,
	// migration 0010): nil for every environment. A non-nil empty list is
	// a listed rule with no environment: WriteVersion refuses to write one,
	// and a read gives one back only for a hand-made row.
	EnvironmentIDs      []string        `json:"environment_ids"`
	ArgumentConstraints json.RawMessage `json:"argument_constraints"`
	Limits              json.RawMessage `json:"limits"`
}

// WhitelistEntry is a row of `whitelist_entry`. SubjectID is empty for a
// platform entry that applies to every tenant.
type WhitelistEntry struct {
	ID              string `json:"id"`
	PolicyVersionID string `json:"policy_version_id"`
	TenantID        string `json:"tenant_id"`
	Position        int    `json:"position"`
	SubjectKind     string `json:"subject_kind"`
	SubjectID       string `json:"subject_id"`
	PackID          string `json:"pack_id"`
	TargetKind      string `json:"target_kind"`
	Pattern         string `json:"pattern"`
	// EnvironmentIDs are the environments the entry covers (D143,
	// migration 0010): nil for every environment; a non-nil empty list as
	// for Rule.EnvironmentIDs.
	EnvironmentIDs []string `json:"environment_ids"`
	// ParentTarget is the primary target a secondary entry belongs to
	// (D56, targets): the site of a project or space entry. "" for a
	// primary entry, and on every row written before migration 0005.
	ParentTarget string `json:"parent_target"`
	// Access is what the entry lets through (D146, migration 0011):
	// AccessRead, every row written before 0011 and the default, or
	// AccessWrite. A write request counts only write entries and a read only
	// read entries. "" is written and compared as AccessRead (AccessOf).
	Access string `json:"access"`
}

// Whitelist entry access (migration 0011).
const (
	AccessRead  = "read"
	AccessWrite = "write"
)

// AccessOf is an entry's access, AccessRead for "" (an entry built in code
// before it is written, which is stored as read).
func AccessOf(e *WhitelistEntry) string {
	if e.Access == "" {
		return AccessRead
	}
	return e.Access
}

// CommandSetting is a row of `command_setting`: one tenant's switch for one
// command, in every environment (EnvironmentID "") or in one (D142,
// migration 0010). A command with no row is disabled.
type CommandSetting struct {
	TenantID    string `json:"tenant_id"`
	PackID      string `json:"pack_id"`
	CommandPath string `json:"command_path"`
	// EnvironmentID is the environment the row is for, "" for the row
	// that covers every environment. Left out of JSON images when "", so
	// an every-environment row's audit image is what it was before 0010.
	EnvironmentID string     `json:"environment_id,omitempty"`
	Enabled       bool       `json:"enabled"`
	ChangedBy     string     `json:"changed_by"`
	ChangedAt     *time.Time `json:"changed_at"`
}

// Values of rule and whitelist columns.
const (
	EffectAllow = "allow"
	EffectDeny  = "deny"
	// EffectApproval (D153) grants a write on the condition that a person
	// approves each run (tg approve). A team bundle never carries it.
	EffectApproval = "approval"

	SubjectTenant  = "tenant"
	SubjectProfile = "profile"
	SubjectPerson  = "person"
)

// Audit actions.
const (
	ActionPersonCreate      = "person.create"
	ActionPersonDefault     = "person.default_tenant.set"
	ActionTenantCreate      = "tenant.create"
	ActionMembershipCreate  = "membership.create"
	ActionMembershipEnd     = "membership.end"
	ActionEnvironmentCreate = "environment.create"
	// D81 to D83: a platform administrator manages the environments.
	// Platform-level events (tenant null), object kind environment, the
	// row before and after.
	ActionEnvironmentLabel      = "environment.label"
	ActionEnvironmentDescribe   = "environment.describe"
	ActionEnvironmentProduction = "environment.production.set"
	ActionEnvironmentMove       = "environment.move"
	ActionEnvironmentRetire     = "environment.retire"
	// D85: once, at start-up, an environment with an id from before short
	// ids gets a short one. Before {id: old}, after {id: new, label,
	// id_source: derived or random}.
	ActionEnvironmentRekey = "environment.rekey"
	ActionCredentialCreate = "credential_ref.create"
	// A secret of an os_store reference was set (the event holds no
	// value), and a reference was removed.
	ActionCredentialSecretSet = "credential_ref.secret.set"
	ActionCredentialRemove    = "credential_ref.remove"
	// The store refused a secret after its credential_ref.secret.set was
	// recorded (the record comes first: data-model section 18).
	ActionCredentialSecretSetFailed = "credential_ref.secret.set_failed"
	ActionConnectionCreate          = "connection.create"
	ActionConnectionUpdate          = "connection.update"
	ActionConnectionDisable         = "connection.disable"
	ActionConnectionImport          = "connection.import"
	ActionCommandReview             = "command.review"

	// Policy.
	ActionPolicyCreate        = "policy.create"
	ActionPolicyVersionCreate = "policy.version.create"
	ActionPolicyRollback      = "policy.rollback"
	ActionPolicyImport        = "policy.import"
	ActionProfileCreate       = "profile.create"
	ActionProfileDisable      = "profile.disable"
	ActionPersonProfile       = "person.default_profile.set"
	ActionCommandEnable       = "command.enable"
	ActionCommandDisable      = "command.disable"

	// Scopes and sessions.
	ActionScopeCreate   = "scope.create"
	ActionScopeRevoke   = "scope.revoke"
	ActionSessionRevoke = "session.revoke"

	ActionMembershipRole = "membership.role.set"

	// Tg tools sync (POST /platform/tools/sync), platform-level. The event
	// names the lock file and its hash, and what was installed, failed and
	// retired.
	ActionToolsSync = "tools.sync"

	// (decisions D71 to D73): guided onboarding. apply names
	// the run id, the step states, the whitelist picks, the client (via)
	// and whether the client says it used a host import; rotate names the
	// reference whose secrets are to be replaced; verify the outcome of the
	// verify read. None holds a secret. The steps apply reuses keep their
	// own events.
	ActionOnboardingApply  = "onboarding.apply"
	ActionOnboardingRotate = "onboarding.rotate"
	ActionOnboardingVerify = "onboarding.verify"

	// (decisions D77 and D79): a team policy bundle imported
	// into a tenant. Object kind policy_bundle, object id the bundle text's
	// sha256; after names the version written, the bundle's name and
	// version, and what changed. The import's own steps (profile.create,
	// policy.version.create, command.enable) keep their events.
	ActionPolicyBundleImport = "policy.bundle.import"

	// D146: the set of packs config.yaml's writes.enabled lists changed
	// since the last such event (or there was none and it is not empty).
	// Platform-level, object kind config, object id writes; before and
	// after are {"enabled": [...]}, sorted. Written at core start.
	ActionConfigWrites = "config.writes"

	// D153: approvals, in the tenant's chain, object kind approval_request.
	// request: a write that needs approval made a new pending request (its
	// actor is the requesting person); approve and reject: a person decided
	// it; cancel: a pending request was withdrawn (no route does that yet).
	// Expiry is only the row's state. No image holds a content value's text.
	ActionApprovalRequest = "approval.request"
	ActionApprovalApprove = "approval.approve"
	ActionApprovalReject  = "approval.reject"
	ActionApprovalCancel  = "approval.cancel"
)

// Approval states (D153, migration 0012). pending moves to approved,
// rejected, cancelled or expired; approved to used or expired; used goes
// back to approved only when the run's backend never started.
const (
	ApprovalPending   = "pending"
	ApprovalApproved  = "approved"
	ApprovalRejected  = "rejected"
	ApprovalExpired   = "expired"
	ApprovalCancelled = "cancelled"
	ApprovalUsed      = "used"
)

// ApprovalStates lists every state, in the order they are described.
var ApprovalStates = []string{ApprovalPending, ApprovalApproved, ApprovalRejected, ApprovalExpired, ApprovalCancelled, ApprovalUsed}

// ApprovalBinding is what an approval is bound to (D153): a rerun uses an
// approval only when every field is the same. RequestHash covers the pack,
// the command, the target and the rebuilt arguments (content values in
// full), and a files element when files are attached.
type ApprovalBinding struct {
	TenantID, PersonID, ProfileID, EnvironmentID, ConnectionID, BackendVersionID, RequestHash string
}

// ApprovalContent is one content value, or one file the backend would read
// (D153, file transfer), a request carries: its flag, length and SHA-256,
// never its text. File and Name are for an attached file.
type ApprovalContent struct {
	Flag   string `json:"flag"`
	Bytes  int    `json:"bytes"`
	SHA256 string `json:"sha256"`
	File   bool   `json:"file,omitempty"`
	Name   string `json:"name,omitempty"`
}

// ApprovalRequest is a row of approval_request (D153, migration 0012).
type ApprovalRequest struct {
	ID string `json:"id"`
	ApprovalBinding
	PackID              string            `json:"pack_id"`
	CommandPath         string            `json:"command_path"`
	TargetKind          string            `json:"target_kind,omitempty"`
	Target              string            `json:"target,omitempty"`
	SecondaryTargetKind string            `json:"secondary_target_kind,omitempty"`
	SecondaryTarget     string            `json:"secondary_target,omitempty"`
	Arguments           []string          `json:"arguments"`
	Content             []ApprovalContent `json:"content,omitempty"`
	RuleID              string            `json:"rule_id,omitempty"`
	PolicyVersionID     string            `json:"policy_version_id,omitempty"`
	Risk                string            `json:"risk,omitempty"`
	Client              string            `json:"client,omitempty"`
	State               string            `json:"state"`
	CreatedAt           time.Time         `json:"created_at"`
	ExpiresAt           time.Time         `json:"expires_at"`
	DecidedAt           *time.Time        `json:"decided_at,omitempty"`
	DecidedBy           string            `json:"decided_by,omitempty"`
	Reason              string            `json:"reason,omitempty"`
	UsedAt              *time.Time        `json:"used_at,omitempty"`
	ExecutionID         string            `json:"execution_id,omitempty"`
}

// ApprovalFilter selects a tenant's approval requests, newest first. State
// "" is every state; PersonID "" every person. Before is the cursor.
type ApprovalFilter struct {
	State    string
	PersonID string
	Before   string
	Limit    int
}

// ExecutionStats summarises a tenant's executions in a time window (the dashboard).
type ExecutionStats struct {
	// ByHour counts executions by the UTC hour they started in and their
	// decision.
	ByHour []HourCount
	// GatewayMS counts executions by their gateway_ms value, lowest first.
	GatewayMS []ValueCount
}

// HourCount is how many executions started in one hour with one decision.
type HourCount struct {
	Hour     time.Time
	Decision string
	Count    int
}

// ValueCount is how many rows have one value.
type ValueCount struct {
	Value int64
	Count int
}

// The names of the one policy of each owner.
const (
	PlatformPolicyName = "platform"
	TenantPolicyName   = "tenant"
)
