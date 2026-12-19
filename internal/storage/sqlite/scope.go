package sqlite

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// Sessions and scopes. Every statement carries the handle's
// tenant id.

const sessionCols = `id, tenant_id, person_id, profile_id, client_kind, token_hash, started_at, expires_at, revoked_at`

func scanSession(s scanner) (*storage.Session, error) {
	x := &storage.Session{}
	err := s.Scan(&x.ID, &x.TenantID, &x.PersonID, strCol{&x.ProfileID}, &x.ClientKind, strCol{&x.TokenHash},
		timeCol{&x.StartedAt}, ptrTimeCol{&x.ExpiresAt}, ptrTimeCol{&x.RevokedAt})
	return orNil(x, err)
}

func (s *tenantScope) GetSession(id string) (*storage.Session, error) {
	if err := s.bind(nil); err != nil {
		return nil, err
	}
	x, err := scanSession(s.t.q.QueryRow(`SELECT `+sessionCols+` FROM session WHERE id = ? AND tenant_id = ?`, id, s.id))
	return x, notFound(err)
}

func (s *tenantScope) RevokeSession(id string, at time.Time) ([]string, error) {
	if err := s.bind(nil); err != nil {
		return nil, err
	}
	if err := one(s.t.exec(`UPDATE session SET revoked_at = ? WHERE id = ? AND tenant_id = ? AND revoked_at IS NULL`,
		ts(at), id, s.id)); err != nil {
		return nil, err
	}
	ids, err := collect(s.t.q, scanID, `SELECT id FROM scope WHERE session_id = ? AND tenant_id = ? AND revoked_at IS NULL ORDER BY id`, id, s.id)
	if err != nil {
		return nil, err
	}
	if _, err := s.t.exec(`UPDATE scope SET revoked_at = ? WHERE session_id = ? AND tenant_id = ? AND revoked_at IS NULL`,
		ts(at), id, s.id); err != nil {
		return nil, err
	}
	return ids, nil
}

// scopeCols: environment_id is the legacy column (migration 0010), written
// null and read only to tell whether the scope is listed (envlists.go).
const scopeCols = `id, tenant_id, session_id, parent_scope_id, person_id, allowed_commands, allowed_targets, environment_id,
    max_calls, calls_used, token_hash, created_at, expires_at, revoked_at, environments_listed`

func scanScope(s scanner) (*storage.Scope, error) {
	x := &storage.Scope{}
	var cmds, targets, legacy string
	var listed bool
	err := s.Scan(&x.ID, &x.TenantID, &x.SessionID, strCol{&x.ParentScopeID}, &x.PersonID, &cmds, &targets,
		strCol{&legacy}, &x.MaxCalls, &x.CallsUsed, &x.TokenHash, timeCol{&x.CreatedAt}, timeCol{&x.ExpiresAt},
		ptrTimeCol{&x.RevokedAt}, boolCol{&listed})
	if err != nil {
		return nil, err
	}
	x.EnvironmentIDs = listedOf(listed, legacy)
	if err := json.Unmarshal([]byte(cmds), &x.Commands); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(targets), &x.Targets); err != nil {
		return nil, err
	}
	if x.Commands == nil {
		x.Commands = []storage.ScopeCommand{}
	}
	if x.Targets == nil {
		x.Targets = []storage.ScopeTarget{}
	}
	return x, nil
}

func scanID(s scanner) (string, error) {
	var id string
	err := s.Scan(&id)
	return id, err
}

// InsertScope writes a scope and, for a listed one (non-nil
// EnvironmentIDs), its environments as scope_environment rows; the legacy
// environment_id column is written null (migration 0010).
func (s *tenantScope) InsertScope(x *storage.Scope) error {
	if err := s.bind(&x.TenantID); err != nil {
		return err
	}
	if x.EnvironmentIDs != nil && len(x.EnvironmentIDs) == 0 {
		return storage.ErrNoEnvironments
	}
	cmds, err := json.Marshal(nonNil(x.Commands))
	if err != nil {
		return err
	}
	targets, err := json.Marshal(nonNil(x.Targets))
	if err != nil {
		return err
	}
	// The session and the parent scope must be this tenant's: the insert
	// writes nothing otherwise.
	res, err := s.t.exec(`INSERT INTO scope (`+scopeCols+`)
SELECT ?, ?, ?, ?, ?, ?, ?, NULL, ?, ?, ?, ?, ?, ?, ?
WHERE EXISTS (SELECT 1 FROM session WHERE id = ? AND tenant_id = ?)
  AND (? IS NULL OR EXISTS (SELECT 1 FROM scope WHERE id = ? AND tenant_id = ?))`,
		x.ID, x.TenantID, x.SessionID, nullStr(x.ParentScopeID), x.PersonID, string(cmds), string(targets),
		x.MaxCalls, x.CallsUsed, x.TokenHash, ts(x.CreatedAt), ts(x.ExpiresAt), nullTime(x.RevokedAt), b2i(x.EnvironmentIDs != nil),
		x.SessionID, s.id, nullStr(x.ParentScopeID), x.ParentScopeID, s.id)
	if err := one(res, err); err != nil {
		return err
	}
	for _, env := range x.EnvironmentIDs {
		// Written only beside a listed scope of this tenant.
		if err := one(s.t.exec(`INSERT INTO scope_environment (scope_id, tenant_id, environment_id)
SELECT id, tenant_id, ? FROM scope WHERE id = ? AND tenant_id = ? AND environments_listed = 1`, env, x.ID, s.id)); err != nil {
			return fmt.Errorf("scope %s, environment %q: %w", x.ID, env, err)
		}
	}
	return nil
}

// scopeLists fills the lists of scopes read through this handle, from
// the join rows of the tenant's scopes whose ids lie between the lowest
// and highest of them (one query; rows of other scopes in that range are
// read and left).
func (s *tenantScope) scopeLists(scopes []*storage.Scope) error {
	if len(scopes) == 0 {
		return nil
	}
	lo, hi := scopes[0].ID, scopes[0].ID
	for _, x := range scopes {
		lo, hi = min(lo, x.ID), max(hi, x.ID)
	}
	lists, err := environmentLists(s.t.q, `SELECT j.scope_id, j.environment_id FROM scope_environment j
JOIN scope p ON p.id = j.scope_id
JOIN environment e ON e.id = j.environment_id
WHERE j.tenant_id = ? AND p.tenant_id = ? AND j.scope_id >= ? AND j.scope_id <= ?`+environmentListOrder, s.id, s.id, lo, hi)
	if err != nil {
		return err
	}
	for _, x := range scopes {
		x.EnvironmentIDs = fillList(x.EnvironmentIDs, lists[x.ID])
	}
	return nil
}

func nonNil[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}

func (s *tenantScope) GetScope(id string) (*storage.Scope, error) {
	if err := s.bind(nil); err != nil {
		return nil, err
	}
	x, err := scanScope(s.t.q.QueryRow(`SELECT `+scopeCols+` FROM scope WHERE id = ? AND tenant_id = ?`, id, s.id))
	if err != nil {
		return nil, notFound(err)
	}
	if err := s.scopeLists([]*storage.Scope{x}); err != nil {
		return nil, err
	}
	return x, nil
}

func (s *tenantScope) ListScopes(f storage.ScopeFilter) ([]*storage.Scope, error) {
	if err := s.bind(nil); err != nil {
		return nil, err
	}
	scopes, err := collect(s.t.q, scanScope, `SELECT `+scopeCols+` FROM scope
WHERE tenant_id = ? AND (? = '' OR person_id = ?) AND (? = '' OR id < ?)
  AND (? = '' OR id IN (`+subtreeSQL+`))
ORDER BY id DESC LIMIT ?`, s.id, f.PersonID, f.PersonID, f.Before, f.Before, f.Subtree, f.Subtree, s.id, s.id, limitOf(f.Limit))
	if err != nil {
		return nil, err
	}
	if err := s.scopeLists(scopes); err != nil {
		return nil, err
	}
	return scopes, nil
}

// subtreeSQL selects the ids of a scope and of every scope below it, in the
// handle's tenant (D58). Its parameters: the scope id, the tenant, the
// tenant.
const subtreeSQL = `WITH RECURSIVE tree(id) AS (
    SELECT id FROM scope WHERE id = ? AND tenant_id = ?
    UNION SELECT c.id FROM scope c JOIN tree ON c.parent_scope_id = tree.id WHERE c.tenant_id = ?
) SELECT id FROM tree`

// RevokeScope revokes a scope and its whole subtree in one statement.
func (s *tenantScope) RevokeScope(id string, at time.Time) ([]string, error) {
	if err := s.bind(nil); err != nil {
		return nil, err
	}
	if _, err := s.GetScope(id); err != nil {
		return nil, err
	}
	const tree = `WITH RECURSIVE tree(id) AS (
    SELECT id FROM scope WHERE id = ? AND tenant_id = ?
    UNION SELECT c.id FROM scope c JOIN tree ON c.parent_scope_id = tree.id WHERE c.tenant_id = ?
)`
	ids, err := collect(s.t.q, scanID, tree+` SELECT id FROM scope WHERE id IN (SELECT id FROM tree) AND tenant_id = ? AND revoked_at IS NULL ORDER BY id`,
		id, s.id, s.id, s.id)
	if err != nil {
		return nil, err
	}
	if _, err := s.t.exec(tree+` UPDATE scope SET revoked_at = ? WHERE id IN (SELECT id FROM tree) AND tenant_id = ? AND revoked_at IS NULL`,
		id, s.id, s.id, ts(at), s.id); err != nil {
		return nil, err
	}
	return ids, nil
}

// UseScopeCall is one UPDATE whose WHERE clause is the whole check, so two
// calls can never both take the last call of a budget.
func (s *tenantScope) UseScopeCall(id string, now time.Time) (bool, error) {
	if err := s.bind(nil); err != nil {
		return false, err
	}
	res, err := s.t.exec(`UPDATE scope SET calls_used = calls_used + 1
WHERE id = ? AND tenant_id = ? AND revoked_at IS NULL AND expires_at > ? AND calls_used < max_calls`, id, s.id, ts(now))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// ReturnScopeCall gives back one counted call, for a backend that never
// started. The trigger allows a count to go down by one at a time only.
func (s *tenantScope) ReturnScopeCall(id string) error {
	if err := s.bind(nil); err != nil {
		return err
	}
	return one(s.t.exec(`UPDATE scope SET calls_used = calls_used - 1 WHERE id = ? AND tenant_id = ? AND calls_used > 0`, id, s.id))
}
