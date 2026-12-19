package sqlite

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// Approvals (D153, migration 0012).

// TestApprovalsMigration checks migration 0012 on a database as schema 11
// left it, with an execution: the execution gains approval_id (null) and
// dry_run (0), execution_no_update still refuses setting either, and
// approval_request exists.
func TestApprovalsMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tg.db")
	old, err := OpenUpTo(path, 11)
	if err != nil {
		t.Fatal(err)
	}
	old.Close()
	at := storage.FormatTime(time.Now().UTC())
	tenant, person, exec := ids.New(), ids.New(), ids.New()
	r := rawFK(t, path)
	for _, s := range []struct {
		q    string
		args []any
	}{
		{`INSERT INTO tenant (id, kind, name, status, created_at) VALUES (?, 'team', 'team-ap', 'active', ?)`, []any{tenant, at}},
		{`INSERT INTO person (id, display_name, external_id, is_platform_admin, status) VALUES (?, 'approve.tester', 'uid-7001', 1, 'active')`, []any{person}},
		{`INSERT INTO execution (id, tenant_id, person_id, trace_id, pack_id, operation, decision, decision_source, decision_reason, status, started_at, gateway_ms)
VALUES (?, ?, ?, 't', 'fake', 'write', 'allow', 'policy', 'ok', 'ok', ?, 1)`, []any{exec, tenant, person, at}},
	} {
		if _, err := r.Exec(s.q, s.args...); err != nil {
			t.Fatalf("%s: %v", s.q, err)
		}
	}
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if v, _ := db.SchemaVersion(ctx); v != Latest() || v < 12 {
		t.Fatalf("schema version %d", v)
	}
	if n := count(t, r, `SELECT COUNT(*) FROM execution WHERE approval_id IS NOT NULL OR dry_run <> 0`); n != 0 {
		t.Errorf("%d executions gained an approval or a dry run", n)
	}
	if n := count(t, r, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'approval_request'`); n != 1 {
		t.Error("no approval_request table")
	}
	for _, q := range []string{`UPDATE execution SET approval_id = 'ap_x' WHERE id = ?`, `UPDATE execution SET dry_run = 1 WHERE id = ?`} {
		if _, err := r.Exec(q, exec); err == nil {
			t.Errorf("%s: an execution was changed after the insert", q)
		}
	}
	if _, err := r.Exec(`INSERT INTO execution (id, tenant_id, person_id, trace_id, decision, decision_source, decision_reason, status, started_at, gateway_ms, dry_run)
VALUES (?, ?, ?, 't', 'allow', 'policy', 'ok', 'ok', ?, 1, 2)`, ids.New(), tenant, person, at); err == nil {
		t.Error("dry_run 2 was stored")
	}
}

// TestApprovalRuleStored: an approval rule is written as effect allow with
// approval set (rule.effect's CHECK takes allow and deny only) and read back
// as approval, through every version it is copied into; the column refuses
// approval on a deny and any value but 0 and 1, and the guard refuses a
// change; rules written before have approval 0.
func TestApprovalRuleStored(t *testing.T) {
	db, path := open(t)
	f := seed(t, db)
	now := time.Now()
	rules := []*storage.Rule{
		{Effect: storage.EffectApproval, SubjectKind: storage.SubjectTenant, PackID: "fake", CommandPattern: "push"},
		{Effect: storage.EffectAllow, SubjectKind: storage.SubjectTenant, PackID: "fake", CommandPattern: "*"},
		{Effect: storage.EffectDeny, SubjectKind: storage.SubjectTenant, PackID: "fake", CommandPattern: "show"},
	}
	var set *storage.PolicySet
	write(t, db, func(tx storage.Tx) error {
		ts := tx.Tenant(f.a.ID)
		if _, _, _, err := storage.WriteVersion(ts, storage.TenantPolicyName, f.pa.ID, "approval rules", now, rules, nil); err != nil {
			return err
		}
		cur, err := storage.CurrentSet(ts)
		if err != nil {
			return err
		}
		// A second version copies the rules.
		if _, _, _, err := storage.WriteVersion(ts, storage.TenantPolicyName, f.pa.ID, "copied", now, cur.Rules, nil); err != nil {
			return err
		}
		set, err = storage.CurrentSet(ts)
		return err
	})
	got := map[string]string{}
	for _, r := range set.Rules {
		got[r.CommandPattern] = r.Effect
	}
	if got["push"] != storage.EffectApproval || got["*"] != storage.EffectAllow || got["show"] != storage.EffectDeny {
		t.Errorf("read back %v", got)
	}
	r := rawFK(t, path)
	if n := count(t, r, `SELECT COUNT(*) FROM rule WHERE approval = 1 AND effect = 'allow' AND command_pattern = 'push'`); n != 2 {
		t.Errorf("%d approval rows stored as allow with approval", n)
	}
	if n := count(t, r, `SELECT COUNT(*) FROM rule WHERE effect = 'approval'`); n != 0 {
		t.Errorf("%d rows hold effect approval", n)
	}
	for _, q := range []string{
		`INSERT INTO rule (id, policy_version_id, tenant_id, position, effect, subject_kind, pack_id, command_pattern, approval)
SELECT 'x1', policy_version_id, tenant_id, 90, 'deny', 'tenant', 'fake', 'x', 1 FROM rule LIMIT 1`,
		`INSERT INTO rule (id, policy_version_id, tenant_id, position, effect, subject_kind, pack_id, command_pattern, approval)
SELECT 'x2', policy_version_id, tenant_id, 91, 'allow', 'tenant', 'fake', 'x', 2 FROM rule LIMIT 1`,
		`INSERT INTO rule (id, policy_version_id, tenant_id, position, effect, subject_kind, pack_id, command_pattern)
SELECT 'x3', policy_version_id, tenant_id, 92, 'approval', 'tenant', 'fake', 'x' FROM rule LIMIT 1`,
		`UPDATE rule SET approval = 0 WHERE approval = 1`,
	} {
		if _, err := r.Exec(q); err == nil {
			t.Errorf("%s: allowed", q)
		}
	}
}

// approvalFixture is a pending request of person pa in tenant a.
func approvalFixture(f *fixture, now time.Time) *storage.ApprovalRequest {
	return &storage.ApprovalRequest{ID: "ap_" + ids.New(), ApprovalBinding: storage.ApprovalBinding{TenantID: f.a.ID, PersonID: f.pa.ID,
		ConnectionID: f.connA.ID, BackendVersionID: "bv-1", EnvironmentID: "dev0000000", RequestHash: "sha256:aa"},
		PackID: "fake", CommandPath: "jira comment create", TargetKind: "site", Target: "jira.example.test", SecondaryTargetKind: "project",
		SecondaryTarget: "ABC", Arguments: []string{"jira", "comment", "create", "ABC-1", "--body", "[content: 5 bytes]"},
		Content: []storage.ApprovalContent{{Flag: "--body", Bytes: 5, SHA256: "sha256:bb"}}, RuleID: "R-1", Risk: "high", Client: "claude-code",
		State: storage.ApprovalPending, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
}

// TestApprovalStore: a request is written and read back whole through its
// tenant's handle only; FindApproval matches only the whole binding; a
// pending request is decided once; an approved one is used once and given
// back only by the execution that used it; deadlines expire both; a person
// who is not a member cannot have a request; and the triggers refuse every
// other change, a delete included.
func TestApprovalStore(t *testing.T) {
	db, path := open(t)
	f := seed(t, db)
	now := time.Now().UTC().Truncate(time.Millisecond)
	a := approvalFixture(f, now)
	write(t, db, func(tx storage.Tx) error { return tx.Tenant(f.a.ID).InsertApproval(a) })

	err := db.Read(ctx, func(tx storage.Tx) error {
		got, err := tx.Tenant(f.a.ID).GetApproval(a.ID)
		if err != nil {
			return err
		}
		if got.RequestHash != a.RequestHash || got.State != storage.ApprovalPending || len(got.Arguments) != 6 || len(got.Content) != 1 ||
			got.Content[0].SHA256 != "sha256:bb" || got.ProfileID != "" || got.EnvironmentID != "dev0000000" || !got.ExpiresAt.Equal(a.ExpiresAt) {
			t.Errorf("read back %+v", got)
		}
		if _, err := tx.Tenant(f.b.ID).GetApproval(a.ID); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("another tenant read it: %v", err)
		}
		if n, err := tx.Tenant(f.a.ID).CountPending(f.pa.ID, now); err != nil || n != 1 {
			t.Errorf("pending %d %v", n, err)
		}
		// The whole binding must match: each field changed finds nothing.
		for name, change := range map[string]func(b *storage.ApprovalBinding){
			"person":          func(b *storage.ApprovalBinding) { b.PersonID = f.pb.ID },
			"profile":         func(b *storage.ApprovalBinding) { b.ProfileID = "PR-1" },
			"environment":     func(b *storage.ApprovalBinding) { b.EnvironmentID = "sit0000000" },
			"no environment":  func(b *storage.ApprovalBinding) { b.EnvironmentID = "" },
			"connection":      func(b *storage.ApprovalBinding) { b.ConnectionID = f.connB.ID },
			"backend version": func(b *storage.ApprovalBinding) { b.BackendVersionID = "bv-2" },
			"no version":      func(b *storage.ApprovalBinding) { b.BackendVersionID = "" },
			"request hash":    func(b *storage.ApprovalBinding) { b.RequestHash = "sha256:ab" },
		} {
			b := a.ApprovalBinding
			change(&b)
			if _, err := tx.Tenant(f.a.ID).FindApproval(b, storage.ApprovalPending, now); !errors.Is(err, storage.ErrNotFound) {
				t.Errorf("%s changed: found it (%v)", name, err)
			}
		}
		if got, err := tx.Tenant(f.a.ID).FindApproval(a.ApprovalBinding, storage.ApprovalPending, now); err != nil || got.ID != a.ID {
			t.Errorf("the same binding: %+v %v", got, err)
		}
		if _, err := tx.Tenant(f.b.ID).FindApproval(a.ApprovalBinding, storage.ApprovalPending, now); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("another tenant's handle found it: %v", err)
		}
		if _, err := tx.Tenant(f.a.ID).FindApproval(a.ApprovalBinding, storage.ApprovalPending, now.Add(time.Hour)); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("found after its deadline: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// A person who is not a member of the tenant has no request there.
	stranger := approvalFixture(f, now)
	stranger.PersonID = f.pb.ID
	if err := db.Write(ctx, func(tx storage.Tx) error { return tx.Tenant(f.a.ID).InsertApproval(stranger) }); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("a non-member's request: %v", err)
	}

	// Approved once; a second decision does nothing.
	write(t, db, func(tx storage.Tx) error {
		ts := tx.Tenant(f.a.ID)
		if moved, err := tx.Tenant(f.b.ID).DecideApproval(a.ID, storage.ApprovalApproved, f.pb.ID, "", now, now.Add(15*time.Minute)); err != nil || moved {
			t.Errorf("another tenant decided it: %t %v", moved, err)
		}
		if moved, err := ts.DecideApproval(a.ID, storage.ApprovalApproved, f.pa.ID, "looks right", now, now.Add(15*time.Minute)); err != nil || !moved {
			t.Errorf("approve: %t %v", moved, err)
		}
		if moved, err := ts.DecideApproval(a.ID, storage.ApprovalRejected, f.pa.ID, "changed my mind", now, now); err != nil || moved {
			t.Errorf("rejected after approval: %t %v", moved, err)
		}
		return nil
	})
	// Used once, given back only by its execution, used again, never twice.
	exec, other := ids.New(), ids.New()
	write(t, db, func(tx storage.Tx) error {
		ts := tx.Tenant(f.a.ID)
		if ok, err := ts.UseApproval(a.ID, exec, now.Add(16*time.Minute)); err != nil || ok {
			t.Errorf("used after its deadline: %t %v", ok, err)
		}
		if ok, err := ts.UseApproval(a.ID, exec, now); err != nil || !ok {
			t.Errorf("use: %t %v", ok, err)
		}
		if ok, err := ts.UseApproval(a.ID, other, now); err != nil || ok {
			t.Errorf("used twice: %t %v", ok, err)
		}
		if err := ts.ReturnApproval(a.ID, other); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("given back by another execution: %v", err)
		}
		if err := ts.ReturnApproval(a.ID, exec); err != nil {
			t.Errorf("give back: %v", err)
		}
		if ok, err := ts.UseApproval(a.ID, other, now); err != nil || !ok {
			t.Errorf("use after give back: %t %v", ok, err)
		}
		got, err := ts.GetApproval(a.ID)
		if err != nil || got.State != storage.ApprovalUsed || got.ExecutionID != other || got.DecidedBy != f.pa.ID || got.Reason != "looks right" {
			t.Errorf("after use %+v %v", got, err)
		}
		return nil
	})

	// Expiry: a pending request after its deadline, and an approved one.
	b, c := approvalFixture(f, now), approvalFixture(f, now)
	c.RequestHash = "sha256:cc"
	write(t, db, func(tx storage.Tx) error {
		ts := tx.Tenant(f.a.ID)
		for _, x := range []*storage.ApprovalRequest{b, c} {
			if err := ts.InsertApproval(x); err != nil {
				return err
			}
		}
		if _, err := ts.DecideApproval(c.ID, storage.ApprovalApproved, f.pa.ID, "", now, now.Add(15*time.Minute)); err != nil {
			return err
		}
		expired, err := ts.ExpireApprovals(now.Add(20 * time.Minute))
		if err != nil || len(expired) != 1 || expired[0] != c.ID {
			t.Errorf("at 20 minutes: %v %v", expired, err)
		}
		expired, err = ts.ExpireApprovals(now.Add(time.Hour))
		if err != nil || len(expired) != 1 || expired[0] != b.ID {
			t.Errorf("at an hour: %v %v", expired, err)
		}
		if moved, err := ts.DecideApproval(b.ID, storage.ApprovalApproved, f.pa.ID, "", now, now.Add(time.Minute)); err != nil || moved {
			t.Errorf("an expired request approved: %t %v", moved, err)
		}
		left, err := ts.PendingApprovalIDs()
		if err != nil || len(left) != 0 {
			t.Errorf("pending %v %v", left, err)
		}
		return nil
	})

	// The triggers, for anyone who edits the file directly.
	r := rawFK(t, path)
	d := approvalFixture(f, now)
	d.RequestHash = "sha256:dd"
	write(t, db, func(tx storage.Tx) error { return tx.Tenant(f.a.ID).InsertApproval(d) })
	for _, q := range []string{
		`DELETE FROM approval_request WHERE id = ?`,
		`UPDATE approval_request SET request_hash = 'sha256:ff' WHERE id = ?`,
		`UPDATE approval_request SET connection_id = 'other' WHERE id = ?`,
		`UPDATE approval_request SET backend_version_id = 'bv-9' WHERE id = ?`,
		`UPDATE approval_request SET person_id = person_id WHERE id = ?`,
		`UPDATE approval_request SET content = '[]' WHERE id = ?`,
		`UPDATE approval_request SET arguments = '[]' WHERE id = ?`,
		`UPDATE approval_request SET state = 'used' WHERE id = ?`,
		`UPDATE approval_request SET state = 'pending' WHERE id = ?`,
		`UPDATE approval_request SET state = 'unknown' WHERE id = ?`,
		`UPDATE approval_request SET reason = 'x' WHERE id = ?`,
		`UPDATE approval_request SET expires_at = '2999-01-01T00:00:00.000000000Z' WHERE id = ?`,
		`UPDATE approval_request SET used_at = expires_at WHERE id = ?`,
	} {
		if _, err := r.Exec(q, d.ID); err == nil {
			t.Errorf("%s: allowed", q)
		}
	}
	// Moves back from a final state are refused too.
	for _, q := range []string{
		`UPDATE approval_request SET state = 'approved' WHERE id = ?`,
		`UPDATE approval_request SET state = 'pending' WHERE id = ?`,
	} {
		if _, err := r.Exec(q, b.ID); err == nil {
			t.Errorf("%s on an expired request: allowed", q)
		}
	}
	if _, err := r.Exec(`UPDATE approval_request SET state = 'approved', used_at = NULL, execution_id = NULL WHERE id = ?`, a.ID); err != nil {
		t.Errorf("used back to approved with no run: %v", err)
	}
	if _, err := r.Exec(`UPDATE approval_request SET state = 'pending' WHERE id = ?`, a.ID); err == nil {
		t.Error("approved back to pending: allowed")
	}
}
