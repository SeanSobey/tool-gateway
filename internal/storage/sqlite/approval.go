package sqlite

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// Approvals (D153, migration 0012). Every statement carries the handle's
// tenant id, and every move of a request's state is one UPDATE whose WHERE
// clause is the whole check: two callers can never both decide, or both
// use, one request.

const approvalCols = `id, tenant_id, person_id, profile_id, environment_id, connection_id, backend_version_id, request_hash,
    pack_id, command_path, target_kind, target, secondary_target_kind, secondary_target, arguments, content, rule_id,
    policy_version_id, risk, client, state, created_at, expires_at, decided_at, decided_by, reason, used_at, execution_id`

func scanApproval(s scanner) (*storage.ApprovalRequest, error) {
	a := &storage.ApprovalRequest{}
	var args string
	var content json.RawMessage
	err := s.Scan(&a.ID, &a.TenantID, &a.PersonID, strCol{&a.ProfileID}, strCol{&a.EnvironmentID}, &a.ConnectionID,
		strCol{&a.BackendVersionID}, &a.RequestHash, &a.PackID, &a.CommandPath, strCol{&a.TargetKind}, strCol{&a.Target},
		strCol{&a.SecondaryTargetKind}, strCol{&a.SecondaryTarget}, &args, rawCol{&content}, strCol{&a.RuleID},
		strCol{&a.PolicyVersionID}, strCol{&a.Risk}, strCol{&a.Client}, &a.State, timeCol{&a.CreatedAt}, timeCol{&a.ExpiresAt},
		ptrTimeCol{&a.DecidedAt}, strCol{&a.DecidedBy}, strCol{&a.Reason}, ptrTimeCol{&a.UsedAt}, strCol{&a.ExecutionID})
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(args), &a.Arguments); err != nil {
		return nil, fmt.Errorf("storage: approval request %s arguments: %w", a.ID, err)
	}
	if a.Arguments == nil {
		a.Arguments = []string{}
	}
	if content != nil {
		if err := json.Unmarshal(content, &a.Content); err != nil {
			return nil, fmt.Errorf("storage: approval request %s content: %w", a.ID, err)
		}
	}
	return a, nil
}

func (s *tenantScope) InsertApproval(a *storage.ApprovalRequest) error {
	if err := s.bind(&a.TenantID); err != nil {
		return err
	}
	if a.State != storage.ApprovalPending {
		return fmt.Errorf("storage: a new approval request is pending, not %q", a.State)
	}
	args, err := json.Marshal(nonNil(a.Arguments))
	if err != nil {
		return err
	}
	var content any
	if len(a.Content) > 0 {
		data, err := json.Marshal(a.Content)
		if err != nil {
			return err
		}
		content = string(data)
	}
	// The person must be a current member of this tenant: the insert writes
	// nothing otherwise.
	res, err := s.t.exec(`INSERT INTO approval_request (`+approvalCols+`)
SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, NULL, NULL, NULL, NULL
WHERE EXISTS (SELECT 1 FROM membership WHERE tenant_id = ? AND person_id = ? AND until IS NULL)`,
		a.ID, a.TenantID, a.PersonID, nullStr(a.ProfileID), nullStr(a.EnvironmentID), a.ConnectionID, nullStr(a.BackendVersionID),
		a.RequestHash, a.PackID, a.CommandPath, nullStr(a.TargetKind), nullStr(a.Target), nullStr(a.SecondaryTargetKind),
		nullStr(a.SecondaryTarget), string(args), content, nullStr(a.RuleID), nullStr(a.PolicyVersionID), nullStr(a.Risk),
		nullStr(a.Client), a.State, ts(a.CreatedAt), ts(a.ExpiresAt), s.id, a.PersonID)
	return one(res, err)
}

func (s *tenantScope) GetApproval(id string) (*storage.ApprovalRequest, error) {
	if err := s.bind(nil); err != nil {
		return nil, err
	}
	a, err := scanApproval(s.t.q.QueryRow(`SELECT `+approvalCols+` FROM approval_request WHERE id = ? AND tenant_id = ?`, id, s.id))
	return a, notFound(err)
}

func (s *tenantScope) FindApproval(b storage.ApprovalBinding, state string, now time.Time) (*storage.ApprovalRequest, error) {
	if err := s.bind(nil); err != nil {
		return nil, err
	}
	if b.TenantID != s.id {
		return nil, storage.ErrNotFound
	}
	// Every binding column must be equal; a null column matches only an
	// empty value (IS: null is null).
	a, err := scanApproval(s.t.q.QueryRow(`SELECT `+approvalCols+` FROM approval_request
WHERE tenant_id = ? AND person_id = ? AND profile_id IS ? AND environment_id IS ? AND connection_id = ?
  AND backend_version_id IS ? AND request_hash = ? AND state = ? AND expires_at > ?
ORDER BY id DESC LIMIT 1`,
		s.id, b.PersonID, nullStr(b.ProfileID), nullStr(b.EnvironmentID), b.ConnectionID, nullStr(b.BackendVersionID),
		b.RequestHash, state, ts(now)))
	return a, notFound(err)
}

func (s *tenantScope) ListApprovals(f storage.ApprovalFilter) ([]*storage.ApprovalRequest, error) {
	if err := s.bind(nil); err != nil {
		return nil, err
	}
	return collect(s.t.q, scanApproval, `SELECT `+approvalCols+` FROM approval_request
WHERE tenant_id = ?
  AND (? = '' OR id < ?)
  AND (? = '' OR state = ?)
  AND (? = '' OR person_id = ?)
ORDER BY id DESC LIMIT ?`,
		s.id, f.Before, f.Before, f.State, f.State, f.PersonID, f.PersonID, limitOf(f.Limit))
}

func (s *tenantScope) CountPending(personID string, now time.Time) (int, error) {
	if err := s.bind(nil); err != nil {
		return 0, err
	}
	var n int
	err := s.t.q.QueryRow(`SELECT COUNT(*) FROM approval_request WHERE tenant_id = ? AND person_id = ? AND state = 'pending' AND expires_at > ?`,
		s.id, personID, ts(now)).Scan(&n)
	return n, err
}

func (s *tenantScope) ExpireApprovals(now time.Time) ([]string, error) {
	if err := s.bind(nil); err != nil {
		return nil, err
	}
	if !s.t.write {
		return nil, errorWriteInRead
	}
	ids, err := collect(s.t.q, scanID, `SELECT id FROM approval_request
WHERE tenant_id = ? AND state IN ('pending', 'approved') AND expires_at <= ? ORDER BY id`, s.id, ts(now))
	if err != nil || len(ids) == 0 {
		return ids, err
	}
	if _, err := s.t.exec(`UPDATE approval_request SET state = 'expired'
WHERE tenant_id = ? AND state IN ('pending', 'approved') AND expires_at <= ?`, s.id, ts(now)); err != nil {
		return nil, err
	}
	return ids, nil
}

func (s *tenantScope) DecideApproval(id, state, by, reason string, now, approvedUntil time.Time) (bool, error) {
	if err := s.bind(nil); err != nil {
		return false, err
	}
	var res interface{ RowsAffected() (int64, error) }
	var err error
	switch state {
	case storage.ApprovalApproved:
		res, err = s.t.exec(`UPDATE approval_request SET state = 'approved', decided_at = ?, decided_by = ?, reason = ?, expires_at = ?
WHERE id = ? AND tenant_id = ? AND state = 'pending' AND expires_at > ?`, ts(now), by, nullStr(reason), ts(approvedUntil), id, s.id, ts(now))
	case storage.ApprovalRejected, storage.ApprovalCancelled:
		res, err = s.t.exec(`UPDATE approval_request SET state = ?, decided_at = ?, decided_by = ?, reason = ?
WHERE id = ? AND tenant_id = ? AND state = 'pending' AND expires_at > ?`, state, ts(now), by, nullStr(reason), id, s.id, ts(now))
	default:
		return false, fmt.Errorf("storage: a pending approval request is decided approved, rejected or cancelled, not %q", state)
	}
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (s *tenantScope) UseApproval(id, executionID string, now time.Time) (bool, error) {
	if err := s.bind(nil); err != nil {
		return false, err
	}
	res, err := s.t.exec(`UPDATE approval_request SET state = 'used', used_at = ?, execution_id = ?
WHERE id = ? AND tenant_id = ? AND state = 'approved' AND expires_at > ?`, ts(now), executionID, id, s.id, ts(now))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (s *tenantScope) ReturnApproval(id, executionID string) error {
	if err := s.bind(nil); err != nil {
		return err
	}
	return one(s.t.exec(`UPDATE approval_request SET state = 'approved', used_at = NULL, execution_id = NULL
WHERE id = ? AND tenant_id = ? AND state = 'used' AND execution_id = ?`, id, s.id, executionID))
}

func (s *tenantScope) PendingApprovalIDs() ([]string, error) {
	if err := s.bind(nil); err != nil {
		return nil, err
	}
	return collect(s.t.q, scanID, `SELECT id FROM approval_request WHERE tenant_id = ? AND state = 'pending' ORDER BY id`, s.id)
}
