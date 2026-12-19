package sqlite

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/token"
)

// platform is the platform-level handle.
type platform struct{ t *tx }

func (p *platform) InsertTenant(t *storage.Tenant) error {
	_, err := p.t.exec(`INSERT INTO tenant (`+tenantCols+`) VALUES (?, ?, ?, ?, ?)`,
		t.ID, t.Kind, t.Name, t.Status, ts(t.CreatedAt))
	return err
}

func (p *platform) GetTenant(id string) (*storage.Tenant, error) {
	t, err := scanTenant(p.t.q.QueryRow(`SELECT `+tenantCols+` FROM tenant WHERE id = ?`, id))
	return t, notFound(err)
}

func (p *platform) FindTenantByName(name string) (*storage.Tenant, error) {
	t, err := scanTenant(p.t.q.QueryRow(`SELECT `+tenantCols+` FROM tenant WHERE name = ?`, name))
	return t, notFound(err)
}

func (p *platform) ListTenants(pg storage.Page) ([]*storage.Tenant, error) {
	return collect(p.t.q, scanTenant, `SELECT `+tenantCols+` FROM tenant WHERE id > ? ORDER BY id LIMIT ?`,
		pg.After, limitOf(pg.Limit))
}

func (p *platform) InsertPerson(x *storage.Person) error {
	_, err := p.t.exec(`INSERT INTO person (`+personCols+`) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		x.ID, x.DisplayName, x.ExternalID, b2i(x.IsPlatformAdmin), x.Status, nullStr(x.DefaultTenantID), nullStr(x.DefaultProfileID))
	return err
}

func (p *platform) GetPerson(id string) (*storage.Person, error) {
	x, err := scanPerson(p.t.q.QueryRow(`SELECT `+personCols+` FROM person WHERE id = ?`, id))
	return x, notFound(err)
}

func (p *platform) FindPersonByExternalID(externalID string) (*storage.Person, error) {
	x, err := scanPerson(p.t.q.QueryRow(`SELECT `+personCols+` FROM person WHERE external_id = ?`, externalID))
	return x, notFound(err)
}

func (p *platform) CountPlatformAdmins() (int, error) {
	var n int
	err := p.t.q.QueryRow(`SELECT COUNT(*) FROM person WHERE is_platform_admin = 1 AND status = 'active'`).Scan(&n)
	return n, err
}

func (p *platform) SetDefaultTenant(personID, tenantID string) error {
	return one(p.t.exec(`UPDATE person SET default_tenant_id = ? WHERE id = ?`, nullStr(tenantID), personID))
}

func (p *platform) MembershipsOf(personID string) ([]*storage.Membership, error) {
	return collect(p.t.q, scanMembership, `SELECT `+membershipCols+` FROM membership
WHERE person_id = ? AND until IS NULL ORDER BY tenant_id`, personID)
}

func (p *platform) InsertEnvironment(e *storage.Environment) error {
	if e.Status == "" {
		e.Status = storage.EnvironmentActive
	}
	_, err := p.t.exec(`INSERT INTO environment (`+environmentCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		e.ID, nullStr(e.TenantID), e.Label, b2i(e.IsProduction), e.Description, e.Position, e.Status, nullTime(e.RetiredAt))
	return err
}

func (p *platform) UpdateEnvironment(e *storage.Environment) error {
	return one(p.t.exec(`UPDATE environment SET label = ?, is_production = ?, description = ?, position = ?, status = ?, retired_at = ?
WHERE id = ?`, e.Label, b2i(e.IsProduction), e.Description, e.Position, e.Status, nullTime(e.RetiredAt), e.ID))
}

func (p *platform) GetEnvironment(id string) (*storage.Environment, error) {
	e, err := scanEnvironment(p.t.q.QueryRow(`SELECT `+environmentCols+` FROM environment WHERE id = ?`, id))
	return e, notFound(err)
}

func (p *platform) PlatformEnvironments() ([]*storage.Environment, error) {
	return collect(p.t.q, scanEnvironment, `SELECT `+environmentCols+` FROM environment WHERE tenant_id IS NULL`+environmentOrder)
}

// EnvironmentUse counts what uses an environment, across tenants, with the
// tenants' names. A policy's current version is the one its
// current_version_id names.
func (p *platform) EnvironmentUse(id string, now time.Time) (*storage.EnvironmentUse, error) {
	u := &storage.EnvironmentUse{}
	count := func(query string, n *int, names *[]string, args ...any) error {
		rows, err := p.t.q.Query(query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var name string
			var c int
			if err := rows.Scan(&name, &c); err != nil {
				return err
			}
			*n += c
			*names = append(*names, name)
		}
		return rows.Err()
	}
	if err := count(`SELECT t.name, COUNT(*) FROM connection c JOIN tenant t ON t.id = c.tenant_id
WHERE c.environment_id = ? AND c.status = 'active' GROUP BY t.name ORDER BY t.name`, &u.Connections, &u.ConnectionTenants, id); err != nil {
		return nil, err
	}
	// Rules, entries and scopes through their environment lists (migration
	// 0010; the migration copied every legacy value into a list). Command
	// settings do not count: a row naming a retired environment is inert.
	if err := count(`SELECT COALESCE(t.name, ''), COUNT(*) FROM rule_environment j JOIN rule r ON r.id = j.rule_id
JOIN policy y ON y.current_version_id = r.policy_version_id
LEFT JOIN tenant t ON t.id = y.tenant_id WHERE j.environment_id = ? GROUP BY 1 ORDER BY 1`, &u.Rules, &u.RuleTenants, id); err != nil {
		return nil, err
	}
	if err := count(`SELECT COALESCE(t.name, ''), COUNT(*) FROM whitelist_entry_environment j JOIN whitelist_entry w ON w.id = j.whitelist_entry_id
JOIN policy y ON y.current_version_id = w.policy_version_id
LEFT JOIN tenant t ON t.id = y.tenant_id WHERE j.environment_id = ? GROUP BY 1 ORDER BY 1`, &u.WhitelistEntries, &u.WhitelistTenants, id); err != nil {
		return nil, err
	}
	if err := count(`SELECT t.name, COUNT(*) FROM scope_environment j JOIN scope s ON s.id = j.scope_id JOIN tenant t ON t.id = s.tenant_id
WHERE j.environment_id = ? AND s.revoked_at IS NULL AND s.expires_at > ? GROUP BY t.name ORDER BY t.name`, &u.Scopes, &u.ScopeTenants, id, ts(now)); err != nil {
		return nil, err
	}
	return u, nil
}

func (p *platform) UpsertPack(x *storage.Pack) error {
	kinds, err := json.Marshal(x.TargetKinds)
	if err != nil {
		return err
	}
	res, err := p.t.exec(`UPDATE pack SET adapter_kind = ?, title = ?, target_kinds = ?, content_hash = ?, loaded_at = ? WHERE id = ?`,
		x.AdapterKind, x.Title, string(kinds), x.ContentHash, ts(x.LoadedAt), x.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}
	_, err = p.t.exec(`INSERT INTO pack (`+packCols+`) VALUES (?, ?, ?, ?, ?, ?)`,
		x.ID, x.AdapterKind, x.Title, string(kinds), x.ContentHash, ts(x.LoadedAt))
	return err
}

func (p *platform) GetPack(id string) (*storage.Pack, error) {
	x, err := scanPack(p.t.q.QueryRow(`SELECT `+packCols+` FROM pack WHERE id = ?`, id))
	return x, notFound(err)
}

func (p *platform) ListPacks() ([]*storage.Pack, error) {
	return collect(p.t.q, scanPack, `SELECT `+packCols+` FROM pack ORDER BY id`)
}

func (p *platform) InsertBackendVersion(v *storage.BackendVersion) error {
	_, err := p.t.exec(`INSERT INTO backend_version (`+backendVersionCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		v.ID, v.PackID, v.Version, v.Origin, nullStr(v.SourceURL), nullStr(v.Checksum), v.InstallPath, v.Status, nullTime(v.CheckedAt),
		nullStr(v.ExecutableChecksum), nullStr(v.StatusReason))
	return err
}

func (p *platform) UpdateBackendVersion(v *storage.BackendVersion) error {
	return one(p.t.exec(`UPDATE backend_version SET version = ?, origin = ?, source_url = ?, checksum = ?, install_path = ?,
    status = ?, checked_at = ?, executable_checksum = ?, status_reason = ? WHERE id = ?`,
		v.Version, v.Origin, nullStr(v.SourceURL), nullStr(v.Checksum), v.InstallPath, v.Status, nullTime(v.CheckedAt),
		nullStr(v.ExecutableChecksum), nullStr(v.StatusReason), v.ID))
}

func (p *platform) GetBackendVersion(id string) (*storage.BackendVersion, error) {
	v, err := scanBackendVersion(p.t.q.QueryRow(`SELECT `+backendVersionCols+` FROM backend_version WHERE id = ?`, id))
	return v, notFound(err)
}

func (p *platform) ListBackendVersions(packID string) ([]*storage.BackendVersion, error) {
	return collect(p.t.q, scanBackendVersion, `SELECT `+backendVersionCols+` FROM backend_version WHERE pack_id = ? ORDER BY id`, packID)
}

func (p *platform) InsertGrammar(g *storage.Grammar) error {
	_, err := p.t.exec(`INSERT INTO grammar (`+grammarCols+`) VALUES (?, ?, ?, ?, ?, ?)`,
		g.ID, g.PackID, g.File, g.VersionRange, g.ContentHash, ts(g.LoadedAt))
	return err
}

func (p *platform) UpdateGrammar(g *storage.Grammar) error {
	return one(p.t.exec(`UPDATE grammar SET version_range = ?, content_hash = ?, loaded_at = ? WHERE id = ?`,
		g.VersionRange, g.ContentHash, ts(g.LoadedAt), g.ID))
}

func (p *platform) ListGrammars(packID string) ([]*storage.Grammar, error) {
	return collect(p.t.q, scanGrammar, `SELECT `+grammarCols+` FROM grammar WHERE pack_id = ? ORDER BY file`, packID)
}

func (p *platform) InsertCommand(c *storage.Command) error {
	_, err := p.t.exec(`INSERT INTO command (`+commandCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.GrammarID, c.PackID, c.Path, c.Operation, c.Risk, string(c.TargetArgs), b2i(c.ExposesCredentials),
		b2i(c.NeedsLocalFiles), c.CacheSeconds, string(c.Schema), c.SchemaHash, c.Description, c.ReviewState,
		ts(c.FirstSeenAt), ts(c.ChangedAt), b2i(c.FreeForm))
	return err
}

func (p *platform) UpdateCommand(c *storage.Command) error {
	return one(p.t.exec(`UPDATE command SET grammar_id = ?, operation = ?, risk = ?, target_args = ?, exposes_credentials = ?,
    needs_local_files = ?, cache_seconds = ?, schema = ?, schema_hash = ?, description = ?, review_state = ?, changed_at = ?,
    free_form = ?
WHERE id = ?`,
		c.GrammarID, c.Operation, c.Risk, string(c.TargetArgs), b2i(c.ExposesCredentials), b2i(c.NeedsLocalFiles),
		c.CacheSeconds, string(c.Schema), c.SchemaHash, c.Description, c.ReviewState, ts(c.ChangedAt), b2i(c.FreeForm), c.ID))
}

func (p *platform) ListCommands(f storage.CommandFilter) ([]*storage.Command, error) {
	return collect(p.t.q, scanCommand, `SELECT `+commandCols+` FROM command
WHERE (? = '' OR pack_id = ?)
  AND (? = '' OR review_state = ?)
  AND (pack_id > ? OR (pack_id = ? AND path > ?))
ORDER BY pack_id, path LIMIT ?`,
		f.PackID, f.PackID, f.ReviewState, f.ReviewState, f.AfterPack, f.AfterPack, f.AfterPath, limitOf(f.Limit))
}

func (p *platform) CountCommands(packID string) (int, error) {
	var n int
	err := p.t.q.QueryRow(`SELECT COUNT(*) FROM command WHERE pack_id = ? AND review_state <> 'removed'`, packID).Scan(&n)
	return n, err
}

func (p *platform) GetCommand(id string) (*storage.Command, error) {
	c, err := scanCommand(p.t.q.QueryRow(`SELECT `+commandCols+` FROM command WHERE id = ?`, id))
	return c, notFound(err)
}

func (p *platform) FindCommand(packID, path string) (*storage.Command, error) {
	c, err := scanCommand(p.t.q.QueryRow(`SELECT `+commandCols+` FROM command WHERE pack_id = ? AND path = ?`, packID, path))
	return c, notFound(err)
}

func (p *platform) SetDefaultProfile(personID, profileID string) error {
	return one(p.t.exec(`UPDATE person SET default_profile_id = ? WHERE id = ?`, nullStr(profileID), personID))
}

func (p *platform) PlatformPolicy() storage.PolicyStore {
	return &policyRows{t: p.t, platform: true}
}

func (p *platform) ListPolicies() ([]*storage.Policy, error) {
	return collect(p.t.q, scanPolicy, `SELECT `+policyCols+` FROM policy ORDER BY tenant_id IS NOT NULL, tenant_id`)
}

func (p *platform) CountTenantProfilesNamed(name string) (int, error) {
	var n int
	err := p.t.q.QueryRow(`SELECT COUNT(*) FROM profile WHERE tenant_id IS NOT NULL AND name = ?`, name).Scan(&n)
	return n, err
}

func (p *platform) AppendAudit(e *storage.AuditEvent) error {
	return appendAudit(p.t, "", e)
}

func (p *platform) ListAudit(f storage.AuditFilter) ([]*storage.AuditEvent, error) {
	return collect(p.t.q, scanAudit, `SELECT `+auditCols+` FROM audit_event
WHERE (? = 0 OR seq < ?) ORDER BY seq DESC LIMIT ?`, f.BeforeSeq, f.BeforeSeq, limitOf(f.Limit))
}

func (p *platform) WalkAudit(fn func(*storage.AuditEvent) error) error {
	rows, err := p.t.q.Query(`SELECT ` + auditCols + ` FROM audit_event ORDER BY seq`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		e, err := scanAudit(rows)
		if err != nil {
			return err
		}
		if err := fn(e); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (p *platform) CountAuditAction(action string) (int, error) {
	var n int
	err := p.t.q.QueryRow(`SELECT COUNT(*) FROM audit_event WHERE action = ?`, action).Scan(&n)
	return n, err
}

func (p *platform) LastPlatformAudit(action string) (*storage.AuditEvent, error) {
	e, err := scanAudit(p.t.q.QueryRow(`SELECT `+auditCols+` FROM audit_event
WHERE action = ? AND tenant_id IS NULL ORDER BY seq DESC LIMIT 1`, action))
	if err != nil {
		return nil, notFound(err)
	}
	return e, nil
}

// FindToken looks a token hash up among sessions, then scopes, in every
// tenant. Only rows with a hash can match; the caller compares the stored
// hash again in constant time and reads the row through the tenant's
// handle.
func (p *platform) FindToken(hash string) (string, string, string, error) {
	if hash == "" {
		return "", "", "", storage.ErrNotFound
	}
	var tenantID, id string
	err := p.t.q.QueryRow(`SELECT tenant_id, id FROM session WHERE token_hash = ?`, hash).Scan(&tenantID, &id)
	if err == nil {
		return token.KindSession, tenantID, id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", "", "", err
	}
	err = p.t.q.QueryRow(`SELECT tenant_id, id FROM scope WHERE token_hash = ?`, hash).Scan(&tenantID, &id)
	if err != nil {
		return "", "", "", notFound(err)
	}
	return token.KindScope, tenantID, id, nil
}

// appendAudit chains and inserts one audit event. tenantID is "" for a
// platform action. It must run in a write transaction, which also makes the
// read of the last row and the insert atomic.
func appendAudit(t *tx, tenantID string, e *storage.AuditEvent) error {
	if !t.write {
		return errorWriteInRead
	}
	e.TenantID = tenantID
	last, err := scanAudit(t.q.QueryRow(`SELECT ` + auditCols + ` FROM audit_event ORDER BY seq DESC LIMIT 1`))
	if err = notFound(err); err != nil && err != storage.ErrNotFound {
		return err
	}
	if err == storage.ErrNotFound {
		last = nil
	}
	storage.ChainAudit(e, last)
	_, err = t.exec(`INSERT INTO audit_event (`+auditCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.Seq, e.ID, nullStr(e.TenantID), nullStr(e.ActorPersonID), e.Action, e.ObjectKind, e.ObjectID,
		nullJSON(e.Before), nullJSON(e.After), e.Reason, ts(e.At), e.PrevHash, e.Hash)
	return err
}

func (p *platform) CommandReviewCounts() (map[string]int, error) {
	rows, err := p.t.q.Query(`SELECT review_state, COUNT(*) FROM command GROUP BY review_state`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var state string
		var n int
		if err := rows.Scan(&state, &n); err != nil {
			return nil, err
		}
		out[state] = n
	}
	return out, rows.Err()
}
