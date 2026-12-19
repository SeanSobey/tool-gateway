// Package storage is the gateway's database, behind interfaces, so the
// SQLite implementation used in local and Docker modes can be joined later by
// a PostgreSQL one without touching callers.
//
// Everything is reached through a transaction (Tx). A transaction hands out
// two kinds of handle:
//
//   - TenantScope, bound to one tenant when it is made. Every query it runs
//     carries that tenant's id, so a caller cannot forget the filter and
//     cannot reach another tenant's rows through it.
//   - PlatformScope, for platform-level rows (people, tenants, the pack
//     catalog) and for the few reads that must cross tenants, such as the
//     tenants a person belongs to and the audit chain. Its name says so.
//
// Writes are serialised: a store runs at most one write transaction at a
// time.
package storage

import (
	"context"
	"errors"
	"time"
)

// Errors the stores return. Implementations wrap them, so test with
// errors.Is.
var (
	// ErrNotFound means no row matched, including a row that exists but
	// belongs to another tenant.
	ErrNotFound = errors.New("not found")
	// ErrConflict means a unique constraint would be broken.
	ErrConflict = errors.New("conflict")
	// ErrTooNew means the database was migrated by a newer core.
	ErrTooNew = errors.New("the database is newer than this core understands")
	// ErrNoEnvironments means a rule, whitelist entry or scope lists
	// environments but names none (a non-nil empty EnvironmentIDs). An
	// empty list never means every environment (D143): nil does.
	ErrNoEnvironments = errors.New("a row that lists environments names none: leave the list out for every environment")
)

// Store is an open database.
type Store interface {
	// Read runs fn in a read-only transaction.
	Read(ctx context.Context, fn func(Tx) error) error
	// Write runs fn in a write transaction, committed when fn returns nil
	// and rolled back otherwise. Write transactions never overlap.
	Write(ctx context.Context, fn func(Tx) error) error
	// SchemaVersion is the highest migration applied.
	SchemaVersion(ctx context.Context) (int, error)
	// Close releases the database.
	Close() error
}

// Tx is one transaction.
type Tx interface {
	// Platform returns the platform-level handle.
	Platform() PlatformScope
	// Tenant returns a handle bound to one tenant. Every method of the
	// handle filters on, or writes, that tenant's id. An empty id gives a
	// handle whose methods all fail.
	Tenant(tenantID string) TenantScope
}

// Page asks for one page of a list ordered by id: rows after After, at most
// Limit of them. The store returns up to Limit+1 rows so the caller can tell
// whether another page follows.
type Page struct {
	After string
	Limit int
}

// ExecutionFilter selects executions, newest first. Before is the cursor:
// only ids lower than it are returned.
type ExecutionFilter struct {
	StartedAfter  *time.Time
	StartedBefore *time.Time
	PackID        string
	CommandPath   string
	Decision      string
	Status        string
	PersonID      string
	// Target is matched as a case-insensitive substring.
	Target string
	// ScopeSubtree, when set, keeps only executions made under that scope
	// or a scope created from it, at any depth (D58: the history a scope
	// token may read).
	ScopeSubtree string
	Before       string
	Limit        int
}

// AuditFilter selects audit events, newest first. BeforeSeq is the cursor;
// 0 means from the newest.
type AuditFilter struct {
	BeforeSeq int64
	Limit     int
}

// CommandFilter selects catalog commands, ordered by pack and path. The
// cursor is the last pack and path seen.
type CommandFilter struct {
	PackID      string
	ReviewState string
	AfterPack   string
	AfterPath   string
	Limit       int
}

// PlatformScope reads and writes platform-level rows.
type PlatformScope interface {
	InsertTenant(t *Tenant) error
	GetTenant(id string) (*Tenant, error)
	FindTenantByName(name string) (*Tenant, error)
	ListTenants(p Page) ([]*Tenant, error)

	InsertPerson(p *Person) error
	GetPerson(id string) (*Person, error)
	FindPersonByExternalID(externalID string) (*Person, error)
	CountPlatformAdmins() (int, error)
	// SetDefaultTenant records the tenant `tg use` chose for a person.
	SetDefaultTenant(personID, tenantID string) error
	// MembershipsOf returns a person's current memberships in every tenant.
	MembershipsOf(personID string) ([]*Membership, error)

	// InsertEnvironment inserts a platform environment (D81 to D83). A
	// label an active environment has, case aside, is ErrConflict (the
	// unique index covers ASCII case; callers compare the rest).
	InsertEnvironment(e *Environment) error
	// UpdateEnvironment writes an environment's label, description,
	// production flag, position, status and retired_at; its id never
	// changes. ErrNotFound when there is no such row.
	UpdateEnvironment(e *Environment) error
	// GetEnvironment returns an environment by id, retired or not.
	GetEnvironment(id string) (*Environment, error)
	// PlatformEnvironments returns every platform environment (tenant
	// null), active first, each group in position order.
	PlatformEnvironments() ([]*Environment, error)
	// EnvironmentUse says what uses an environment now: active connections
	// in any tenant, rules and whitelist entries in the current version of
	// any policy (platform or tenant; profile rules are in those), and
	// scopes neither revoked nor expired at now. Rules, entries and scopes
	// count when their environment list names it (migration 0010);
	// command settings do not count.
	EnvironmentUse(id string, now time.Time) (*EnvironmentUse, error)
	// RekeyEnvironments gives environments new ids (old id to new id) and
	// moves every row that names an old id to the new one: connections,
	// executions, rules and whitelist entries of every policy version and
	// their environment lists, scopes and theirs, and command settings
	// (D85, once, at start-up; internal/core/rekey.go). It is the one
	// place the append-only and never-changed guards of those tables are
	// lifted, inside this transaction only; it refuses to finish while any
	// foreign key is broken. Audit events keep the ids they recorded.
	RekeyEnvironments(newIDs map[string]string) error

	UpsertPack(p *Pack) error
	GetPack(id string) (*Pack, error)
	ListPacks() ([]*Pack, error)

	InsertBackendVersion(v *BackendVersion) error
	UpdateBackendVersion(v *BackendVersion) error
	GetBackendVersion(id string) (*BackendVersion, error)
	ListBackendVersions(packID string) ([]*BackendVersion, error)

	InsertGrammar(g *Grammar) error
	UpdateGrammar(g *Grammar) error
	ListGrammars(packID string) ([]*Grammar, error)

	InsertCommand(c *Command) error
	UpdateCommand(c *Command) error
	// ListCommands returns commands; an empty filter returns them all.
	ListCommands(f CommandFilter) ([]*Command, error)
	CountCommands(packID string) (int, error)
	// CommandReviewCounts counts the catalog's commands by review state
	// (the dashboard).
	CommandReviewCounts() (map[string]int, error)

	// GetCommand returns a catalog command by id.
	GetCommand(id string) (*Command, error)
	// FindCommand returns a catalog command by pack and path.
	FindCommand(packID, path string) (*Command, error)

	// SetDefaultProfile records the profile `tg use --profile` chose for a
	// person; "" clears it.
	SetDefaultProfile(personID, profileID string) error

	// PlatformPolicy is the handle for the platform's own policy rows and
	// platform profiles (tenant null).
	PlatformPolicy() PolicyStore
	// ListPolicies lists the policies of the platform and of every tenant,
	// the platform's first.
	ListPolicies() ([]*Policy, error)
	// CountTenantProfilesNamed counts the profiles of any tenant with a name,
	// so a platform profile cannot take a name a tenant already uses.
	CountTenantProfilesNamed(name string) (int, error)

	// AppendAudit appends a platform-level audit event (tenant null),
	// setting its sequence number and hashes.
	AppendAudit(e *AuditEvent) error
	// ListAudit lists audit events of every tenant and the platform.
	ListAudit(f AuditFilter) ([]*AuditEvent, error)
	// WalkAudit calls fn for every audit event in sequence order.
	WalkAudit(fn func(*AuditEvent) error) error
	// CountAuditAction counts audit events with an action, in any tenant.
	CountAuditAction(action string) (int, error)
	// LastPlatformAudit returns the newest platform-level audit event
	// (tenant null) with an action, or ErrNotFound when there is none
	// (config.writes compares the set with it, D146).
	LastPlatformAudit(action string) (*AuditEvent, error)

	// FindToken finds the session or scope whose token hash is hash, in any
	// tenant (a token does not say its tenant). It returns the kind
	// (token.KindSession or token.KindScope), the tenant and the row id, or
	// ErrNotFound. The row itself is then read through the tenant's handle.
	FindToken(hash string) (kind, tenantID, id string, err error)

	// AuditAfter returns up to limit audit events of every tenant and the
	// platform whose seq is above seq, in seq order (the export, D107).
	AuditAfter(seq int64, limit int) ([]*AuditEvent, error)
	// CountAuditAfter counts the audit events whose seq is above seq.
	CountAuditAfter(seq int64) (int64, error)
	// The audit chain's export cursor (D107).
	ExportCursorStore
}

// PolicyStore reads and writes the policy rows and profiles of one owner:
// the platform (from PlatformScope.PlatformPolicy) or one tenant (every
// TenantScope is one). Each owner has at most one policy. Every statement
// filters on the owner, so a tenant's handle never reaches platform rows or
// another tenant's, and the platform's handle never reaches a tenant's.
type PolicyStore interface {
	// Owner is the tenant id, or "" for the platform.
	Owner() string

	// GetPolicy returns the owner's policy, or ErrNotFound.
	GetPolicy() (*Policy, error)
	InsertPolicy(p *Policy) error
	// SetCurrentVersion moves the policy's current version pointer.
	SetCurrentVersion(policyID, versionID string) error
	InsertPolicyVersion(v *PolicyVersion) error
	GetPolicyVersion(id string) (*PolicyVersion, error)
	// PolicyVersionByNumber returns one version of the owner's policy.
	PolicyVersionByNumber(policyID string, number int) (*PolicyVersion, error)
	// ListPolicyVersions returns every version of a policy, newest first.
	ListPolicyVersions(policyID string) ([]*PolicyVersion, error)
	InsertRule(r *Rule) error
	// ListRules returns a version's rules in position order.
	ListRules(versionID string) ([]*Rule, error)
	GetRule(id string) (*Rule, error)
	InsertWhitelistEntry(e *WhitelistEntry) error
	// ListWhitelist returns a version's whitelist entries in position order.
	ListWhitelist(versionID string) ([]*WhitelistEntry, error)
	GetWhitelistEntry(id string) (*WhitelistEntry, error)

	InsertProfile(p *Profile) error
	SetProfileStatus(id, status string) error
	GetProfile(id string) (*Profile, error)
	FindProfileByName(name string) (*Profile, error)
	// ListProfiles returns the owner's profiles, ordered by name.
	ListProfiles() ([]*Profile, error)

	// AppendAudit appends an audit event for the owner (tenant null for the
	// platform).
	AppendAudit(e *AuditEvent) error
}

// TenantScope reads and writes one tenant's rows.
type TenantScope interface {
	// The tenant's policy rows and profiles.
	PolicyStore

	// ID is the tenant the handle is bound to.
	ID() string
	// Tenant returns the tenant's own row.
	Tenant() (*Tenant, error)

	// Members lists the tenant's current memberships with their people,
	// ordered by person id.
	Members(p Page) ([]*Member, error)
	// Membership returns a person's current membership in the tenant.
	Membership(personID string) (*Membership, error)
	AddMembership(m *Membership) error
	EndMembership(personID string, at time.Time) error
	CountAdmins() (int, error)
	// SetMembershipRole changes a current member's role. It gives
	// ErrNotFound when the person is not a current member.
	SetMembershipRole(personID, role string) error

	// Environments returns the environments the tenant may use: the
	// platform's active ones (and the tenant's own, a column no code
	// writes), in position order.
	Environments() ([]*Environment, error)
	// AllEnvironments returns them retired ones included, active first,
	// for showing an id that a stored row holds by its label.
	AllEnvironments() ([]*Environment, error)

	InsertCredentialRef(c *CredentialRef) error
	GetCredentialRef(id string) (*CredentialRef, error)
	ListCredentialRefs() ([]*CredentialRef, error)
	// UpdateCredentialRef writes a reference's times (rotated_at,
	// removed_at, the last check); its provider, locator and variables
	// never change.
	UpdateCredentialRef(c *CredentialRef) error

	InsertConnection(c *Connection) error
	UpdateConnection(c *Connection) error
	GetConnection(id string) (*Connection, error)
	ListConnections(p Page) ([]*Connection, error)
	// ConnectionsUsingCredential returns every connection, active or not,
	// that names the credential reference.
	ConnectionsUsingCredential(credentialRefID string) ([]*Connection, error)
	// ActiveConnections returns the active connections for a pack in an
	// environment ("" for none).
	ActiveConnections(packID, environmentID string) ([]*Connection, error)

	InsertSession(s *Session) error
	GetSession(id string) (*Session, error)
	// RevokeSession sets the session's revoked_at, and that of every scope
	// descended from it that is not revoked yet, and returns the scope ids
	// it revoked. A session already revoked gives ErrNotFound.
	RevokeSession(id string, at time.Time) ([]string, error)

	InsertScope(s *Scope) error
	GetScope(id string) (*Scope, error)
	// ListScopes lists the tenant's scopes, newest first.
	ListScopes(f ScopeFilter) ([]*Scope, error)
	// RevokeScope sets revoked_at on a scope and on every scope below it
	// that is not revoked yet, in one statement, and returns the ids it
	// revoked (none when the whole tree was already revoked).
	RevokeScope(id string, at time.Time) ([]string, error)
	// UseScopeCall counts one call against a scope's budget, atomically:
	// only when the scope is not revoked, has not expired at now, and has
	// calls left. It reports whether the call was counted.
	UseScopeCall(id string, now time.Time) (bool, error)
	// ReturnScopeCall gives back one call counted by UseScopeCall whose
	// backend never started.
	ReturnScopeCall(id string) error

	// GetCommandSetting returns the tenant's row for a command in one
	// environment, environmentID "" for the row that covers every
	// environment, or ErrNotFound when there is none (D142, migration
	// 0010).
	GetCommandSetting(packID, path, environmentID string) (*CommandSetting, error)
	// ListCommandSettings returns the tenant's rows, every-environment and
	// per-environment alike; packID "" for all. Ordered by pack, path, then
	// the every-environment row before the environment rows (by id).
	ListCommandSettings(packID string) ([]*CommandSetting, error)
	// PutCommandSetting inserts or replaces the tenant's row for (pack,
	// path, environment): one row per key, "" being every environment.
	PutCommandSetting(s *CommandSetting) error

	InsertExecution(e *Execution) error
	GetExecution(id string) (*Execution, error)
	ListExecutions(f ExecutionFilter) ([]*Execution, error)
	// ExecutionStats summarises the tenant's executions that started at or
	// after since (the dashboard). It reads only rows whose id is at or
	// above ids.Floor(since), a range of the (tenant_id, id) index, and
	// aggregates in the query, so its cost follows the rows in the window,
	// not the table.
	ExecutionStats(since time.Time) (*ExecutionStats, error)
	// ConnectionHealth counts the tenant's active connections by their
	// last health status.
	ConnectionHealth() (map[string]int, error)
	// CountEnabledCommands counts the catalog commands, not removed, that
	// have at least one of the tenant's rows switched on (every-environment
	// or one environment's).
	CountEnabledCommands() (int, error)

	// AppendAudit appends an audit event for this tenant.
	AppendAudit(e *AuditEvent) error
	ListAudit(f AuditFilter) ([]*AuditEvent, error)

	// ExecutionsAfter returns up to limit of the tenant's executions whose
	// seq is above seq, in seq order (the export, D107). Rows written before
	// migration 0009 have no seq and are never returned.
	ExecutionsAfter(seq int64, limit int) ([]*Execution, error)
	// CountExecutionsAfter counts the tenant's executions whose seq is
	// above seq.
	CountExecutionsAfter(seq int64) (int64, error)
	// MaxExecutionSeq is the highest seq of the tenant's executions, 0 for
	// none.
	MaxExecutionSeq() (int64, error)
	// The tenant's executions' export cursor (D107).
	ExportCursorStore

	// Approvals (D153, migration 0012).
	ApprovalStore
}

// ApprovalStore reads and writes one tenant's approval requests (D153).
// Every move of a request's state is one UPDATE whose WHERE clause is the
// whole check, so two callers can never both decide, or both use, one
// request.
type ApprovalStore interface {
	// InsertApproval writes a new request; its state is pending.
	InsertApproval(a *ApprovalRequest) error
	// GetApproval returns one request, or ErrNotFound.
	GetApproval(id string) (*ApprovalRequest, error)
	// FindApproval returns the newest request with the binding in a state
	// whose deadline is after now, or ErrNotFound.
	FindApproval(b ApprovalBinding, state string, now time.Time) (*ApprovalRequest, error)
	// ListApprovals lists requests, newest first.
	ListApprovals(f ApprovalFilter) ([]*ApprovalRequest, error)
	// CountPending counts a person's pending requests whose deadline is
	// after now.
	CountPending(personID string, now time.Time) (int, error)
	// ExpireApprovals moves every pending or approved request whose deadline
	// is at or before now to expired, and returns their ids.
	ExpireApprovals(now time.Time) ([]string, error)
	// DecideApproval moves a pending request whose deadline is after now to
	// state (approved, rejected or cancelled), recording who, when and why;
	// an approved one gets the deadline approvedUntil. It reports whether
	// the request moved.
	DecideApproval(id, state, by, reason string, now, approvedUntil time.Time) (bool, error)
	// UseApproval moves an approved request whose deadline is after now to
	// used, naming the execution that uses it. It reports whether it moved.
	UseApproval(id, executionID string, now time.Time) (bool, error)
	// ReturnApproval moves a used request back to approved, for a run whose
	// backend never started; only the execution that used it can.
	ReturnApproval(id, executionID string) error
	// PendingApprovalIDs lists the ids of every request still pending (its
	// kept content is wanted); the core removes any other kept content.
	PendingApprovalIDs() ([]string, error)
}
