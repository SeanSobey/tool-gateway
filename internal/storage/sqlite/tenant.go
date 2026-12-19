package sqlite

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

var (
	errorWriteInRead = errors.New("storage: a write in a read transaction")
	errNoTenant      = errors.New("storage: a tenant handle with no tenant")
)

// tenantScope is a handle bound to one tenant. Every statement it runs has
// tenant_id = s.id in its WHERE clause or its inserted values.
type tenantScope struct {
	policyRows
	t  *tx
	id string
}

func (s *tenantScope) ID() string { return s.id }

// bind checks the handle and sets or checks a row's tenant id, so a row of
// another tenant can never be written through this handle.
func (s *tenantScope) bind(rowTenant *string) error {
	if s.id == "" {
		return errNoTenant
	}
	if rowTenant == nil {
		return nil
	}
	if *rowTenant == "" {
		*rowTenant = s.id
		return nil
	}
	if *rowTenant != s.id {
		return fmt.Errorf("storage: a row of tenant %s written through the handle of tenant %s", *rowTenant, s.id)
	}
	return nil
}

func (s *tenantScope) Tenant() (*storage.Tenant, error) {
	if err := s.bind(nil); err != nil {
		return nil, err
	}
	t, err := scanTenant(s.t.q.QueryRow(`SELECT `+tenantCols+` FROM tenant WHERE id = ?`, s.id))
	return t, notFound(err)
}

func (s *tenantScope) Members(pg storage.Page) ([]*storage.Member, error) {
	if err := s.bind(nil); err != nil {
		return nil, err
	}
	rows, err := s.t.q.Query(`SELECT m.person_id, m.tenant_id, m.role, m.since, m.until,
    p.id, p.display_name, p.external_id, p.is_platform_admin, p.status, p.default_tenant_id
FROM membership m JOIN person p ON p.id = m.person_id
WHERE m.tenant_id = ? AND m.until IS NULL AND m.person_id > ?
ORDER BY m.person_id LIMIT ?`, s.id, pg.After, limitOf(pg.Limit))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*storage.Member
	for rows.Next() {
		m := &storage.Member{}
		p := &m.Person
		if err := rows.Scan(&m.PersonID, &m.TenantID, &m.Role, timeCol{&m.Since}, ptrTimeCol{&m.Until},
			&p.ID, &p.DisplayName, &p.ExternalID, boolCol{&p.IsPlatformAdmin}, &p.Status, strCol{&p.DefaultTenantID}); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *tenantScope) Membership(personID string) (*storage.Membership, error) {
	if err := s.bind(nil); err != nil {
		return nil, err
	}
	m, err := scanMembership(s.t.q.QueryRow(`SELECT `+membershipCols+` FROM membership
WHERE tenant_id = ? AND person_id = ? AND until IS NULL`, s.id, personID))
	return m, notFound(err)
}

func (s *tenantScope) AddMembership(m *storage.Membership) error {
	if err := s.bind(&m.TenantID); err != nil {
		return err
	}
	_, err := s.t.exec(`INSERT INTO membership (`+membershipCols+`) VALUES (?, ?, ?, ?, ?)`,
		m.PersonID, m.TenantID, m.Role, ts(m.Since), nullTime(m.Until))
	return err
}

func (s *tenantScope) EndMembership(personID string, at time.Time) error {
	if err := s.bind(nil); err != nil {
		return err
	}
	return one(s.t.exec(`UPDATE membership SET until = ? WHERE tenant_id = ? AND person_id = ? AND until IS NULL`,
		ts(at), s.id, personID))
}

func (s *tenantScope) CountAdmins() (int, error) {
	if err := s.bind(nil); err != nil {
		return 0, err
	}
	var n int
	err := s.t.q.QueryRow(`SELECT COUNT(*) FROM membership WHERE tenant_id = ? AND role = 'admin' AND until IS NULL`, s.id).Scan(&n)
	return n, err
}

func (s *tenantScope) Environments() ([]*storage.Environment, error) {
	if err := s.bind(nil); err != nil {
		return nil, err
	}
	return collect(s.t.q, scanEnvironment, `SELECT `+environmentCols+` FROM environment
WHERE (tenant_id = ? OR tenant_id IS NULL) AND status = 'active'`+environmentOrder, s.id)
}

func (s *tenantScope) AllEnvironments() ([]*storage.Environment, error) {
	if err := s.bind(nil); err != nil {
		return nil, err
	}
	return collect(s.t.q, scanEnvironment, `SELECT `+environmentCols+` FROM environment
WHERE tenant_id = ? OR tenant_id IS NULL`+environmentOrder, s.id)
}

func (s *tenantScope) InsertCredentialRef(c *storage.CredentialRef) error {
	if err := s.bind(&c.TenantID); err != nil {
		return err
	}
	vars := c.Variables
	if vars == nil {
		vars = []string{}
	}
	vj, err := json.Marshal(vars)
	if err != nil {
		return err
	}
	_, err = s.t.exec(`INSERT INTO credential_ref (`+credentialCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.TenantID, c.Provider, c.Locator, nullTime(c.ExpiresAt), nullTime(c.RotatedAt), nullTime(c.LastCheckAt),
		nullStr(c.LastCheckStatus), string(vj), nullTime(c.RemovedAt))
	return err
}

func (s *tenantScope) UpdateCredentialRef(c *storage.CredentialRef) error {
	if err := s.bind(&c.TenantID); err != nil {
		return err
	}
	return one(s.t.exec(`UPDATE credential_ref SET expires_at = ?, rotated_at = ?, last_check_at = ?, last_check_status = ?, removed_at = ?
WHERE id = ? AND tenant_id = ?`, nullTime(c.ExpiresAt), nullTime(c.RotatedAt), nullTime(c.LastCheckAt), nullStr(c.LastCheckStatus),
		nullTime(c.RemovedAt), c.ID, s.id))
}

func (s *tenantScope) GetCredentialRef(id string) (*storage.CredentialRef, error) {
	if err := s.bind(nil); err != nil {
		return nil, err
	}
	c, err := scanCredential(s.t.q.QueryRow(`SELECT `+credentialCols+` FROM credential_ref WHERE id = ? AND tenant_id = ?`, id, s.id))
	return c, notFound(err)
}

func (s *tenantScope) ListCredentialRefs() ([]*storage.CredentialRef, error) {
	if err := s.bind(nil); err != nil {
		return nil, err
	}
	return collect(s.t.q, scanCredential, `SELECT `+credentialCols+` FROM credential_ref WHERE tenant_id = ? ORDER BY id`, s.id)
}

func settingsText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "{}"
	}
	return string(raw)
}

func (s *tenantScope) InsertConnection(c *storage.Connection) error {
	if err := s.bind(&c.TenantID); err != nil {
		return err
	}
	_, err := s.t.exec(`INSERT INTO connection (`+connectionCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.TenantID, c.PackID, nullStr(c.EnvironmentID), c.Name, c.UpstreamURL, c.CredentialRefID,
		nullStr(c.BackendVersionID), b2i(c.RequireExactGrammar), settingsText(c.Settings), c.Status,
		nullTime(c.LastHealthAt), c.LastHealthStatus, ts(c.CreatedAt))
	return err
}

func (s *tenantScope) UpdateConnection(c *storage.Connection) error {
	if err := s.bind(&c.TenantID); err != nil {
		return err
	}
	return one(s.t.exec(`UPDATE connection SET environment_id = ?, name = ?, upstream_url = ?, credential_ref_id = ?,
    backend_version_id = ?, require_exact_grammar = ?, settings = ?, status = ?, last_health_at = ?, last_health_status = ?
WHERE id = ? AND tenant_id = ?`,
		nullStr(c.EnvironmentID), c.Name, c.UpstreamURL, c.CredentialRefID, nullStr(c.BackendVersionID),
		b2i(c.RequireExactGrammar), settingsText(c.Settings), c.Status, nullTime(c.LastHealthAt), c.LastHealthStatus,
		c.ID, s.id))
}

func (s *tenantScope) GetConnection(id string) (*storage.Connection, error) {
	if err := s.bind(nil); err != nil {
		return nil, err
	}
	c, err := scanConnection(s.t.q.QueryRow(`SELECT `+connectionCols+` FROM connection WHERE id = ? AND tenant_id = ?`, id, s.id))
	return c, notFound(err)
}

func (s *tenantScope) ListConnections(pg storage.Page) ([]*storage.Connection, error) {
	if err := s.bind(nil); err != nil {
		return nil, err
	}
	return collect(s.t.q, scanConnection, `SELECT `+connectionCols+` FROM connection
WHERE tenant_id = ? AND id > ? ORDER BY id LIMIT ?`, s.id, pg.After, limitOf(pg.Limit))
}

func (s *tenantScope) ConnectionsUsingCredential(credentialRefID string) ([]*storage.Connection, error) {
	if err := s.bind(nil); err != nil {
		return nil, err
	}
	return collect(s.t.q, scanConnection, `SELECT `+connectionCols+` FROM connection
WHERE tenant_id = ? AND credential_ref_id = ? ORDER BY id`, s.id, credentialRefID)
}

func (s *tenantScope) ActiveConnections(packID, environmentID string) ([]*storage.Connection, error) {
	if err := s.bind(nil); err != nil {
		return nil, err
	}
	return collect(s.t.q, scanConnection, `SELECT `+connectionCols+` FROM connection
WHERE tenant_id = ? AND pack_id = ? AND status = 'active'
  AND ((? = '' AND environment_id IS NULL) OR environment_id = ?)
ORDER BY id`, s.id, packID, environmentID, environmentID)
}

func (s *tenantScope) InsertSession(x *storage.Session) error {
	if err := s.bind(&x.TenantID); err != nil {
		return err
	}
	_, err := s.t.exec(`INSERT INTO session (id, tenant_id, person_id, profile_id, client_kind, token_hash, started_at, expires_at, revoked_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		x.ID, x.TenantID, x.PersonID, nullStr(x.ProfileID), x.ClientKind, nullStr(x.TokenHash), ts(x.StartedAt),
		nullTime(x.ExpiresAt), nullTime(x.RevokedAt))
	return err
}

func (s *tenantScope) InsertExecution(e *storage.Execution) error {
	if err := s.bind(&e.TenantID); err != nil {
		return err
	}
	var args any
	if e.Arguments != nil {
		data, err := json.Marshal(e.Arguments)
		if err != nil {
			return err
		}
		args = string(data)
	}
	var freeForm any
	if len(e.FreeFormPositions) > 0 {
		data, err := json.Marshal(e.FreeFormPositions)
		if err != nil {
			return err
		}
		freeForm = string(data)
	}
	var content any
	if len(e.Content) > 0 {
		data, err := json.Marshal(e.Content)
		if err != nil {
			return err
		}
		content = string(data)
	}
	if !s.t.write {
		return errorWriteInRead
	}
	// The seq comes from the counter row, inside this write transaction, so
	// seqs rise in commit order (migration 0009).
	var seq int64
	if err := s.t.q.QueryRow(`UPDATE execution_seq SET last = last + 1 WHERE id = 1 RETURNING last`).Scan(&seq); err != nil {
		return fmt.Errorf("storage: taking an execution seq: %w", err)
	}
	_, err := s.t.exec(`INSERT INTO execution (`+executionCols+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.ID, e.TenantID, nullStr(e.PersonID), nullStr(e.SessionID), nullStr(e.ScopeID), e.TraceID, nullStr(e.PackID),
		nullStr(e.CommandPath), nullStr(e.ConnectionID), nullStr(e.EnvironmentID), nullStr(e.BackendVersionID),
		nullStr(e.GrammarID), b2i(e.Unverified), nullStr(e.TargetKind), nullStr(e.Target), nullStr(e.Operation),
		nullStr(e.Risk), args, nullStr(e.RequestHash), e.Decision, e.DecisionSource, nullStr(e.PolicyVersionID),
		nullStr(e.RuleID), nullStr(e.WhitelistEntryID), e.DecisionReason, e.Status, e.ExitCode, ts(e.StartedAt),
		e.GatewayMS, e.BackendMS, e.ResultBytes, b2i(e.Truncated), b2i(e.CacheHit), nullStr(e.Error), nullJSON(e.EffectiveLimits),
		nullStr(e.SecondaryTargetKind), nullStr(e.SecondaryTarget), nullStr(e.SecondaryWhitelistEntryID), seq, freeForm,
		nullStr(e.ResultRef), nullStr(e.ResultURL), content, nullStr(e.ApprovalID), b2i(e.DryRun))
	if err == nil {
		e.Seq = seq
	}
	return err
}

func (s *tenantScope) ExecutionsAfter(seq int64, limit int) ([]*storage.Execution, error) {
	if err := s.bind(nil); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	return collect(s.t.q, scanExecution, `SELECT `+executionCols+` FROM execution
WHERE tenant_id = ? AND seq > ? ORDER BY seq LIMIT ?`, s.id, seq, limit)
}

func (s *tenantScope) CountExecutionsAfter(seq int64) (int64, error) {
	if err := s.bind(nil); err != nil {
		return 0, err
	}
	var n int64
	err := s.t.q.QueryRow(`SELECT COUNT(*) FROM execution WHERE tenant_id = ? AND seq > ?`, s.id, seq).Scan(&n)
	return n, err
}

func (s *tenantScope) MaxExecutionSeq() (int64, error) {
	if err := s.bind(nil); err != nil {
		return 0, err
	}
	var n int64
	err := s.t.q.QueryRow(`SELECT COALESCE(MAX(seq), 0) FROM execution WHERE tenant_id = ?`, s.id).Scan(&n)
	return n, err
}

func (s *tenantScope) GetExportCursor() (*storage.ExportCursor, error) {
	if err := s.bind(nil); err != nil {
		return nil, err
	}
	return getExportCursor(s.t, storage.ExportExecutions, s.id)
}

func (s *tenantScope) CreateExportCursor(position int64, lastHash string, at time.Time) error {
	if err := s.bind(nil); err != nil {
		return err
	}
	return createExportCursor(s.t, storage.ExportExecutions, s.id, position, lastHash, at)
}

func (s *tenantScope) AdvanceExportCursor(a storage.ExportAdvance) error {
	if err := s.bind(nil); err != nil {
		return err
	}
	return advanceExportCursor(s.t, storage.ExportExecutions, s.id, a)
}

func (s *tenantScope) NoteExportError(msg string, at time.Time) error {
	if err := s.bind(nil); err != nil {
		return err
	}
	return noteExportError(s.t, storage.ExportExecutions, s.id, msg, at)
}

func (s *tenantScope) GetExecution(id string) (*storage.Execution, error) {
	if err := s.bind(nil); err != nil {
		return nil, err
	}
	e, err := scanExecution(s.t.q.QueryRow(`SELECT `+executionCols+` FROM execution WHERE id = ? AND tenant_id = ?`, id, s.id))
	return e, notFound(err)
}

// likeEscape escapes LIKE's wildcards so a filter matches them literally.
func likeEscape(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + strings.ToLower(r.Replace(s)) + "%"
}

func (s *tenantScope) ListExecutions(f storage.ExecutionFilter) ([]*storage.Execution, error) {
	if err := s.bind(nil); err != nil {
		return nil, err
	}
	after, before := "", ""
	if f.StartedAfter != nil {
		after = ts(*f.StartedAfter)
	}
	if f.StartedBefore != nil {
		before = ts(*f.StartedBefore)
	}
	target := ""
	if f.Target != "" {
		target = likeEscape(f.Target)
	}
	return collect(s.t.q, scanExecution, `SELECT `+executionCols+` FROM execution
WHERE tenant_id = ?
  AND (? = '' OR id < ?)
  AND (? = '' OR started_at > ?)
  AND (? = '' OR started_at < ?)
  AND (? = '' OR pack_id = ?)
  AND (? = '' OR command_path = ?)
  AND (? = '' OR decision = ?)
  AND (? = '' OR status = ?)
  AND (? = '' OR person_id = ?)
  AND (? = '' OR LOWER(target) LIKE ? ESCAPE '\' OR LOWER(secondary_target) LIKE ? ESCAPE '\')
  AND (? = '' OR scope_id IN (`+subtreeSQL+`))
ORDER BY id DESC LIMIT ?`,
		s.id, f.Before, f.Before, after, after, before, before, f.PackID, f.PackID, f.CommandPath, f.CommandPath,
		f.Decision, f.Decision, f.Status, f.Status, f.PersonID, f.PersonID, target, target, target,
		f.ScopeSubtree, f.ScopeSubtree, s.id, s.id, limitOf(f.Limit))
}

func (s *tenantScope) AppendAudit(e *storage.AuditEvent) error {
	if err := s.bind(nil); err != nil {
		return err
	}
	return appendAudit(s.t, s.id, e)
}

func (s *tenantScope) ListAudit(f storage.AuditFilter) ([]*storage.AuditEvent, error) {
	if err := s.bind(nil); err != nil {
		return nil, err
	}
	return collect(s.t.q, scanAudit, `SELECT `+auditCols+` FROM audit_event
WHERE tenant_id = ? AND (? = 0 OR seq < ?) ORDER BY seq DESC LIMIT ?`, s.id, f.BeforeSeq, f.BeforeSeq, limitOf(f.Limit))
}

func (s *tenantScope) SetMembershipRole(personID, role string) error {
	if err := s.bind(nil); err != nil {
		return err
	}
	return one(s.t.exec(`UPDATE membership SET role = ? WHERE tenant_id = ? AND person_id = ? AND until IS NULL`,
		role, s.id, personID))
}

// hourLayout is the first 13 characters of storage.TimeFormat: the hour.
const hourLayout = "2006-01-02T15"

func (s *tenantScope) ExecutionStats(since time.Time) (*storage.ExecutionStats, error) {
	if err := s.bind(nil); err != nil {
		return nil, err
	}
	from, at := ids.Floor(since), ts(since)
	out := &storage.ExecutionStats{}
	rows, err := s.t.q.Query(`SELECT substr(started_at, 1, 13), decision, COUNT(*) FROM execution
WHERE tenant_id = ? AND id >= ? AND started_at >= ?
GROUP BY 1, 2 ORDER BY 1, 2`, s.id, from, at)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var hour string
		var c storage.HourCount
		if err := rows.Scan(&hour, &c.Decision, &c.Count); err != nil {
			return nil, err
		}
		if c.Hour, err = time.Parse(hourLayout, hour); err != nil {
			return nil, fmt.Errorf("storage: execution started_at %q: %w", hour, err)
		}
		out.ByHour = append(out.ByHour, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	ms, err := s.t.q.Query(`SELECT gateway_ms, COUNT(*) FROM execution
WHERE tenant_id = ? AND id >= ? AND started_at >= ?
GROUP BY gateway_ms ORDER BY gateway_ms`, s.id, from, at)
	if err != nil {
		return nil, err
	}
	defer ms.Close()
	for ms.Next() {
		var v storage.ValueCount
		if err := ms.Scan(&v.Value, &v.Count); err != nil {
			return nil, err
		}
		out.GatewayMS = append(out.GatewayMS, v)
	}
	return out, ms.Err()
}

func (s *tenantScope) ConnectionHealth() (map[string]int, error) {
	if err := s.bind(nil); err != nil {
		return nil, err
	}
	rows, err := s.t.q.Query(`SELECT last_health_status, COUNT(*) FROM connection
WHERE tenant_id = ? AND status = 'active' GROUP BY last_health_status`, s.id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var status string
		var n int
		if err := rows.Scan(&status, &n); err != nil {
			return nil, err
		}
		out[status] = n
	}
	return out, rows.Err()
}

func (s *tenantScope) CountEnabledCommands() (int, error) {
	if err := s.bind(nil); err != nil {
		return 0, err
	}
	var n int
	// Distinct commands: a command on in several environments counts once.
	err := s.t.q.QueryRow(`SELECT COUNT(*) FROM command c
WHERE c.review_state <> 'removed' AND EXISTS (SELECT 1 FROM command_setting s
    WHERE s.tenant_id = ? AND s.pack_id = c.pack_id AND s.command_path = c.path AND s.enabled = 1)`, s.id).Scan(&n)
	return n, err
}
