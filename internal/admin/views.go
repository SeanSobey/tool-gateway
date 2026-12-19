package admin

import (
	"encoding/json"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// The response shapes. Field names follow the draft contract and the data
// model; a value that is absent is null, as the contract has it.

func nstr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// PersonView is a person as the API shows it. A person's default tenant is
// not shown: it would name a tenant the reader may not belong to.
type PersonView struct {
	ID              string `json:"id"`
	DisplayName     string `json:"display_name"`
	ExternalID      string `json:"external_id"`
	IsPlatformAdmin bool   `json:"is_platform_admin"`
	Status          string `json:"status"`
}

func personView(p *storage.Person) PersonView {
	return PersonView{ID: p.ID, DisplayName: p.DisplayName, ExternalID: p.ExternalID, IsPlatformAdmin: p.IsPlatformAdmin, Status: p.Status}
}

// MemberView is a person in a tenant: the contract's Person plus the
// membership's role and times.
type MemberView struct {
	PersonView
	Role  string     `json:"role"`
	Since time.Time  `json:"since"`
	Until *time.Time `json:"until"`
}

func memberView(p *storage.Person, m *storage.Membership) MemberView {
	return MemberView{PersonView: personView(p), Role: m.Role, Since: m.Since, Until: m.Until}
}

// ConnectionView is a connection.
type ConnectionView struct {
	ID            string  `json:"id"`
	TenantID      string  `json:"tenant_id"`
	PackID        string  `json:"pack_id"`
	EnvironmentID *string `json:"environment_id"`
	// Environment is the environment EnvironmentID names, resolved from
	// every environment: a retired one keeps its label, with status
	// retired (D83). Null for none.
	Environment         *EnvironmentRef `json:"environment"`
	Name                string          `json:"name"`
	UpstreamURL         string          `json:"upstream_url"`
	CredentialRefID     string          `json:"credential_ref_id"`
	BackendVersionID    *string         `json:"backend_version_id"`
	RequireExactGrammar bool            `json:"require_exact_grammar"`
	Settings            json.RawMessage `json:"settings"`
	Status              string          `json:"status"`
	LastHealthAt        *time.Time      `json:"last_health_at"`
	LastHealthStatus    string          `json:"last_health_status"`
	CreatedAt           time.Time       `json:"created_at"`
}

func connectionView(c *storage.Connection, envs EnvironmentIndex) ConnectionView {
	settings := c.Settings
	if len(settings) == 0 {
		settings = json.RawMessage("{}")
	}
	return ConnectionView{ID: c.ID, TenantID: c.TenantID, PackID: c.PackID, EnvironmentID: nstr(c.EnvironmentID), Environment: envs.Ref(c.EnvironmentID), Name: c.Name,
		UpstreamURL: c.UpstreamURL, CredentialRefID: c.CredentialRefID, BackendVersionID: nstr(c.BackendVersionID),
		RequireExactGrammar: c.RequireExactGrammar, Settings: settings, Status: c.Status, LastHealthAt: c.LastHealthAt,
		LastHealthStatus: c.LastHealthStatus, CreatedAt: c.CreatedAt}
}

// ExecutionView is an execution.
type ExecutionView struct {
	ID            string  `json:"id"`
	TenantID      string  `json:"tenant_id"`
	PersonID      *string `json:"person_id"`
	SessionID     *string `json:"session_id"`
	ScopeID       *string `json:"scope_id"`
	TraceID       string  `json:"trace_id"`
	PackID        *string `json:"pack_id"`
	CommandPath   *string `json:"command_path"`
	ConnectionID  *string `json:"connection_id"`
	EnvironmentID *string `json:"environment_id"`
	// Environment is the environment EnvironmentID names, resolved from
	// every environment: a retired one keeps its label, with status
	// retired (D83). Null for none.
	Environment      *EnvironmentRef `json:"environment"`
	BackendVersionID *string         `json:"backend_version_id"`
	GrammarID        *string         `json:"grammar_id"`
	Unverified       bool            `json:"unverified_version"`
	TargetKind       *string         `json:"target_kind"`
	Target           *string         `json:"target"`
	Operation        *string         `json:"operation"`
	Risk             *string         `json:"risk"`
	Arguments        []string        `json:"arguments"`
	RequestHash      *string         `json:"request_hash"`
	Decision         string          `json:"decision"`
	DecisionSource   string          `json:"decision_source"`
	PolicyVersionID  *string         `json:"policy_version_id"`
	RuleID           *string         `json:"rule_id"`
	WhitelistEntryID *string         `json:"whitelist_entry_id"`
	DecisionReason   string          `json:"decision_reason"`
	Status           string          `json:"status"`
	ExitCode         int             `json:"exit_code"`
	StartedAt        time.Time       `json:"started_at"`
	GatewayMS        int64           `json:"gateway_ms"`
	BackendMS        int64           `json:"backend_ms"`
	ResultBytes      int64           `json:"result_bytes"`
	Truncated        bool            `json:"truncated"`
	CacheHit         bool            `json:"cache_hit"`
	Error            *string         `json:"error"`
	// EffectiveLimits are the limits a request ran under when a rule made
	// them tighter than the pack's; null otherwise.
	EffectiveLimits json.RawMessage `json:"effective_limits"`
	// The secondary target (D56): the kind the command acts in inside its
	// target, the one it named (null when it named none, and on rows from
	// before secondary targets), and the whitelist entry that let it
	// through (null when no whitelist lists that kind for the target).
	SecondaryTargetKind       *string `json:"secondary_target_kind"`
	SecondaryTarget           *string `json:"secondary_target"`
	SecondaryWhitelistEntryID *string `json:"secondary_whitelist_entry_id"`
	// What a write made (D146): its reference (group/project!42) and
	// address, null unless the write succeeded and printed the URL its
	// pack's result template expects; and the content values it sent, as a
	// flag, a byte count and a digest each (never the text), null when
	// none.
	ResultRef *string                `json:"result_ref"`
	ResultURL *string                `json:"result_url"`
	Content   []storage.ContentValue `json:"content"`
	// D153: the approval the run used (null when none), and whether the
	// request was a dry run (a flag its pack marks side_effect_free, which
	// needs no approval).
	ApprovalID *string `json:"approval_id"`
	DryRun     bool    `json:"dry_run"`
}

func executionView(e *storage.Execution, envs EnvironmentIndex) ExecutionView {
	args := e.Arguments
	if args == nil {
		args = []string{}
	}
	return ExecutionView{ID: e.ID, TenantID: e.TenantID, PersonID: nstr(e.PersonID), SessionID: nstr(e.SessionID),
		ScopeID: nstr(e.ScopeID), TraceID: e.TraceID, PackID: nstr(e.PackID), CommandPath: nstr(e.CommandPath),
		ConnectionID: nstr(e.ConnectionID), EnvironmentID: nstr(e.EnvironmentID), Environment: envs.Ref(e.EnvironmentID), BackendVersionID: nstr(e.BackendVersionID),
		GrammarID: nstr(e.GrammarID), Unverified: e.Unverified, TargetKind: nstr(e.TargetKind), Target: nstr(e.Target),
		Operation: nstr(e.Operation), Risk: nstr(e.Risk), Arguments: args, RequestHash: nstr(e.RequestHash),
		Decision: e.Decision, DecisionSource: e.DecisionSource, PolicyVersionID: nstr(e.PolicyVersionID),
		RuleID: nstr(e.RuleID), WhitelistEntryID: nstr(e.WhitelistEntryID), DecisionReason: e.DecisionReason,
		Status: e.Status, ExitCode: e.ExitCode, StartedAt: e.StartedAt, GatewayMS: e.GatewayMS, BackendMS: e.BackendMS,
		ResultBytes: e.ResultBytes, Truncated: e.Truncated, CacheHit: e.CacheHit, Error: nstr(e.Error),
		EffectiveLimits: nullRaw(e.EffectiveLimits), SecondaryTargetKind: nstr(e.SecondaryTargetKind),
		SecondaryTarget: nstr(e.SecondaryTarget), SecondaryWhitelistEntryID: nstr(e.SecondaryWhitelistEntryID),
		ResultRef: nstr(e.ResultRef), ResultURL: nstr(e.ResultURL), Content: e.Content,
		ApprovalID: nstr(e.ApprovalID), DryRun: e.DryRun}
}

// ExecutionDetailView is one execution with what explains it: the rule and
// policy version that decided, the whitelist entry that let the target
// through (and the secondary target's, D56), the person and the
// connection. A platform rule or version is
// shown only to platform administrators; for others it is null, while its
// id stays on the execution.
type ExecutionDetailView struct {
	ExecutionView
	Rule           *RuleView           `json:"rule"`
	WhitelistEntry *WhitelistEntryView `json:"whitelist_entry"`
	// SecondaryWhitelistEntry is the entry that let the secondary target
	// through (D56), shown on the same terms as WhitelistEntry.
	SecondaryWhitelistEntry *WhitelistEntryView `json:"secondary_whitelist_entry"`
	Person                  *PersonView         `json:"person"`
	Connection              *ConnectionView     `json:"connection"`
	PolicyVersionNumber     *int                `json:"policy_version_number"`
}

// CommandView is a catalog command as one tenant sees it, with the tenant's
// setting (null when never set, which means disabled).
type CommandView struct {
	ID                  string              `json:"id"`
	GrammarID           string              `json:"grammar_id"`
	PackID              string              `json:"pack_id"`
	Path                string              `json:"path"`
	Operation           string              `json:"operation"`
	Risk                string              `json:"risk"`
	TargetArgs          json.RawMessage     `json:"target_args"`
	ExposesCredentials  bool                `json:"exposes_credentials"`
	NeedsLocalFiles     bool                `json:"needs_local_files"`
	CacheSeconds        int                 `json:"cache_seconds"`
	FreeForm            bool                `json:"free_form"`
	Schema              json.RawMessage     `json:"schema"`
	SchemaHash          string              `json:"schema_hash"`
	Description         string              `json:"description"`
	ReviewState         string              `json:"review_state"`
	FirstSeenAt         time.Time           `json:"first_seen_at"`
	ChangedAt           time.Time           `json:"changed_at"`
	Setting             *CommandSettingView `json:"setting"`
	GrammarVersionRange string              `json:"grammar_version_range"`
}

func commandView(c *storage.Command, versionRange string, setting *CommandSettingView) CommandView {
	return CommandView{ID: c.ID, GrammarID: c.GrammarID, PackID: c.PackID, Path: c.Path, Operation: c.Operation, Risk: c.Risk,
		TargetArgs: c.TargetArgs, ExposesCredentials: c.ExposesCredentials, NeedsLocalFiles: c.NeedsLocalFiles,
		CacheSeconds: c.CacheSeconds, FreeForm: c.FreeForm, Schema: c.Schema, SchemaHash: c.SchemaHash, Description: c.Description,
		ReviewState: c.ReviewState, FirstSeenAt: c.FirstSeenAt, ChangedAt: c.ChangedAt, GrammarVersionRange: versionRange,
		Setting: setting}
}

// BackendVersionView is a backend version.
type BackendVersionView struct {
	ID          string  `json:"id"`
	PackID      string  `json:"pack_id"`
	Version     string  `json:"version"`
	Origin      string  `json:"origin"`
	SourceURL   *string `json:"source_url"`
	Checksum    *string `json:"checksum"`
	InstallPath string  `json:"install_path"`
	Status      string  `json:"status"`
	// StatusReason says why a version is failed or retired, or null.
	StatusReason *string    `json:"status_reason"`
	CheckedAt    *time.Time `json:"checked_at"`
}

func backendVersionView(v *storage.BackendVersion) BackendVersionView {
	return BackendVersionView{ID: v.ID, PackID: v.PackID, Version: v.Version, Origin: v.Origin, SourceURL: nstr(v.SourceURL),
		Checksum: nstr(v.Checksum), InstallPath: v.InstallPath, Status: v.Status, StatusReason: nstr(v.StatusReason), CheckedAt: v.CheckedAt}
}

// EnvironmentView is an environment (D81 to D83). Name repeats the label
// for the clients written before labels (the admin UI's pickers and tg
// admin connection), until they read label.
type EnvironmentView struct {
	ID           string     `json:"id"`
	TenantID     *string    `json:"tenant_id"`
	Label        string     `json:"label"`
	Name         string     `json:"name"`
	Description  string     `json:"description"`
	IsProduction bool       `json:"is_production"`
	Position     int        `json:"position"`
	Status       string     `json:"status"`
	RetiredAt    *time.Time `json:"retired_at"`
}

func environmentView(e *storage.Environment) EnvironmentView {
	return EnvironmentView{ID: e.ID, TenantID: nstr(e.TenantID), Label: e.Label, Name: e.Label, Description: e.Description,
		IsProduction: e.IsProduction, Position: e.Position, Status: e.Status, RetiredAt: e.RetiredAt}
}

// CredentialRefView is a credential reference. It never holds a secret.
type CredentialRefView struct {
	ID              string     `json:"id"`
	TenantID        string     `json:"tenant_id"`
	Provider        string     `json:"provider"`
	Locator         string     `json:"locator"`
	ExpiresAt       *time.Time `json:"expires_at"`
	RotatedAt       *time.Time `json:"rotated_at"`
	LastCheckAt     *time.Time `json:"last_check_at"`
	LastCheckStatus *string    `json:"last_check_status"`
	// Variables are the names of the variables the reference supplies to
	// a server; never their values.
	Variables []string   `json:"variables"`
	RemovedAt *time.Time `json:"removed_at"`
}

func credentialView(c *storage.CredentialRef) CredentialRefView {
	return CredentialRefView{ID: c.ID, TenantID: c.TenantID, Provider: c.Provider, Locator: c.Locator, ExpiresAt: c.ExpiresAt,
		RotatedAt: c.RotatedAt, LastCheckAt: c.LastCheckAt, LastCheckStatus: nstr(c.LastCheckStatus),
		Variables: append([]string{}, c.Variables...), RemovedAt: c.RemovedAt}
}

// IntegrationView is one pack with what the integrations screen needs.
type IntegrationView struct {
	Pack            PackView             `json:"pack"`
	BackendVersions []BackendVersionView `json:"backend_versions"`
	Grammars        []*storage.Grammar   `json:"grammars"`
	Connections     []ConnectionView     `json:"connections"`
	CredentialRefs  []CredentialRefView  `json:"credential_refs"`
	Environments    []EnvironmentView    `json:"environments"`
	CommandCount    int                  `json:"command_count"`
}

// AuditView is an audit event.
type AuditView struct {
	Seq           int64   `json:"seq"`
	ID            string  `json:"id"`
	TenantID      *string `json:"tenant_id"`
	ActorPersonID *string `json:"actor_person_id"`
	// Actor names the actor, also one who is not a current member.
	Actor      *PersonName     `json:"actor"`
	Action     string          `json:"action"`
	ObjectKind string          `json:"object_kind"`
	ObjectID   string          `json:"object_id"`
	Before     json.RawMessage `json:"before"`
	After      json.RawMessage `json:"after"`
	Reason     string          `json:"reason"`
	At         time.Time       `json:"at"`
	PrevHash   string          `json:"prev_hash"`
	Hash       string          `json:"hash"`
}

func auditView(e *storage.AuditEvent, actor *PersonName) AuditView {
	return AuditView{Seq: e.Seq, ID: e.ID, TenantID: nstr(e.TenantID), ActorPersonID: nstr(e.ActorPersonID), Actor: actor, Action: e.Action,
		ObjectKind: e.ObjectKind, ObjectID: e.ObjectID, Before: e.Before, After: e.After, Reason: e.Reason, At: e.At,
		PrevHash: e.PrevHash, Hash: e.Hash}
}

// TenantRole is one of the caller's memberships.
type TenantRole struct {
	Tenant *storage.Tenant `json:"tenant"`
	Role   string          `json:"role"`
	Since  time.Time       `json:"since"`
}

// MeView is who the caller is: GET /me.
type MeView struct {
	Person          PersonView   `json:"person"`
	Memberships     []TenantRole `json:"memberships"`
	DefaultTenantID *string      `json:"default_tenant_id"`
	// DefaultProfileID is the profile tg use --profile stored; it applies
	// in the default tenant when TG_PROFILE is not set.
	DefaultProfileID *string         `json:"default_profile_id"`
	SelectedTenant   *storage.Tenant `json:"selected_tenant"`
	// SelectedBy is "header" when the request named a tenant (TG_TENANT)
	// and "default" when the person's default was used.
	SelectedBy *string `json:"selected_by"`
	// SelectedError says why no tenant is selected, when none is.
	SelectedError *string `json:"selected_error"`
	// Session is the session the caller's token names, or the scope's
	// session. Scope is set for a scope token.
	Session *SessionView `json:"session"`
	Scope   *ScopeView   `json:"scope"`
}

// SessionView is a session. The token is never shown.
type SessionView struct {
	ID         string     `json:"id"`
	TenantID   string     `json:"tenant_id"`
	PersonID   string     `json:"person_id"`
	ProfileID  *string    `json:"profile_id"`
	ClientKind string     `json:"client_kind"`
	StartedAt  time.Time  `json:"started_at"`
	ExpiresAt  *time.Time `json:"expires_at"`
	RevokedAt  *time.Time `json:"revoked_at"`
}

func sessionView(s *storage.Session) *SessionView {
	if s == nil {
		return nil
	}
	return &SessionView{ID: s.ID, TenantID: s.TenantID, PersonID: s.PersonID, ProfileID: nstr(s.ProfileID), ClientKind: s.ClientKind,
		StartedAt: s.StartedAt, ExpiresAt: s.ExpiresAt, RevokedAt: s.RevokedAt}
}

// ScopeTargetView is one target pattern of a scope. ParentTarget is the
// primary target a secondary pattern (a Jira project or a Confluence space,
// D56) belongs to, null for a primary pattern.
type ScopeTargetView struct {
	PackID       string  `json:"pack_id"`
	TargetKind   string  `json:"target_kind"`
	Pattern      string  `json:"pattern"`
	ParentTarget *string `json:"parent_target"`
}

// ScopeView is a scope. The token is shown only once, in ScopeCreated.
type ScopeView struct {
	ID            string                 `json:"id"`
	TenantID      string                 `json:"tenant_id"`
	SessionID     string                 `json:"session_id"`
	ParentScopeID *string                `json:"parent_scope_id"`
	PersonID      string                 `json:"person_id"`
	Commands      []storage.ScopeCommand `json:"allowed_commands"`
	Targets       []ScopeTargetView      `json:"allowed_targets"`
	EnvironmentID *string                `json:"environment_id"`
	// Environment is the environment EnvironmentID names, resolved from
	// every environment: a retired one keeps its label, with status
	// retired (D83). Null for none.
	Environment *EnvironmentRef `json:"environment"`
	MaxCalls    int             `json:"max_calls"`
	CallsUsed   int             `json:"calls_used"`
	CallsLeft   int             `json:"calls_left"`
	CreatedAt   time.Time       `json:"created_at"`
	ExpiresAt   time.Time       `json:"expires_at"`
	RevokedAt   *time.Time      `json:"revoked_at"`
	// Status is active, expired, revoked or spent (no calls left), as of
	// the request.
	Status string `json:"status"`
}

// scopeView is the view of a scope, or nil.
//
// An error for a scope whose environment list the view cannot
// show (viewEnvironment).
func scopeView(s *storage.Scope, now time.Time, envs EnvironmentIndex) (*ScopeView, error) {
	if s == nil {
		return nil, nil
	}
	// The view keeps one environment until it shows lists.
	env, err := viewEnvironment("scope", s.ID, s.EnvironmentIDs)
	if err != nil {
		return nil, err
	}
	v := &ScopeView{ID: s.ID, TenantID: s.TenantID, SessionID: s.SessionID, ParentScopeID: nstr(s.ParentScopeID), PersonID: s.PersonID,
		Commands: s.Commands, Targets: []ScopeTargetView{}, EnvironmentID: nstr(env), Environment: envs.Ref(env), MaxCalls: s.MaxCalls, CallsUsed: s.CallsUsed,
		CallsLeft: s.MaxCalls - s.CallsUsed, CreatedAt: s.CreatedAt, ExpiresAt: s.ExpiresAt, RevokedAt: s.RevokedAt, Status: "active"}
	switch {
	case s.RevokedAt != nil:
		v.Status = "revoked"
	case !now.Before(s.ExpiresAt):
		v.Status = "expired"
	case s.CallsUsed >= s.MaxCalls:
		v.Status = "spent"
	}
	if v.Commands == nil {
		v.Commands = []storage.ScopeCommand{}
	}
	for _, t := range s.Targets {
		v.Targets = append(v.Targets, ScopeTargetView{PackID: t.PackID, TargetKind: t.TargetKind, Pattern: t.Pattern, ParentTarget: nstr(t.ParentTarget)})
	}
	return v, nil
}

// nullRaw is JSON null for an empty column.
func nullRaw(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return json.RawMessage("null")
	}
	return raw
}
