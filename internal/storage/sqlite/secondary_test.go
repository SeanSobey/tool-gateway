package sqlite

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// TestSecondaryTargetMigration checks migration 0005 (D56): an execution
// row written before it keeps null secondary columns and reads as naming
// no secondary target, a new row keeps all three, and a whitelist entry
// keeps its parent target, with an empty parent refused by the schema.
func TestSecondaryTargetMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tg.db")
	old, err := OpenUpTo(path, 4)
	if err != nil {
		t.Fatal(err)
	}
	old.Close()
	// One execution written at schema 4, with the columns it had then.
	oldTenant, oldPerson, oldExec := ids.New(), ids.New(), ids.New()
	at := storage.FormatTime(time.Now().UTC())
	r4, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []struct {
		q    string
		args []any
	}{
		{`INSERT INTO tenant (id, kind, name, status, created_at) VALUES (?, 'individual', 'old.tester', 'active', ?)`, []any{oldTenant, at}},
		{`INSERT INTO person (id, display_name, external_id, is_platform_admin, status, default_tenant_id) VALUES (?, 'old.tester', 'uid-3001', 0, 'active', ?)`,
			[]any{oldPerson, oldTenant}},
		{`INSERT INTO execution (id, tenant_id, person_id, trace_id, pack_id, target_kind, target, decision, decision_source, decision_reason, status, started_at, gateway_ms)
VALUES (?, ?, ?, 't', 'twg', 'site', 'jira.example.test', 'allow', 'policy', 'ok', 'ok', ?, 3)`, []any{oldExec, oldTenant, oldPerson, at}},
	} {
		if _, err := r4.Exec(s.q, s.args...); err != nil {
			r4.Close()
			t.Fatalf("%s: %v", s.q, err)
		}
	}
	r4.Close()

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if v, _ := db.SchemaVersion(ctx); v != Latest() || v < 5 {
		t.Fatalf("schema version %d", v)
	}
	f := seed(t, db)
	r := raw(t, path)
	var kind, target, entry sql.NullString
	if err := r.QueryRow(`SELECT secondary_target_kind, secondary_target, secondary_whitelist_entry_id FROM execution WHERE id = ?`, oldExec).
		Scan(&kind, &target, &entry); err != nil || kind.Valid || target.Valid || entry.Valid {
		t.Errorf("an old row: %v %v %v %v", kind, target, entry, err)
	}
	err = db.Read(ctx, func(tx storage.Tx) error {
		got, err := tx.Tenant(oldTenant).GetExecution(oldExec)
		if err == nil && (got.Target != "jira.example.test" || got.SecondaryTargetKind != "" || got.SecondaryTarget != "" || got.SecondaryWhitelistEntryID != "") {
			t.Errorf("the old row reads as %+v", got)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	e := &storage.Execution{ID: ids.New(), PersonID: f.pa.ID, TraceID: "t", PackID: "fake", Decision: "allow", DecisionSource: "policy",
		DecisionReason: "ok", Status: "ok", StartedAt: now, Target: "jira.example.test", TargetKind: "site",
		SecondaryTargetKind: "project", SecondaryTarget: "ABC", SecondaryWhitelistEntryID: "W-1"}
	query := &storage.Execution{ID: ids.New(), PersonID: f.pa.ID, TraceID: "t", PackID: "fake", Decision: "deny", DecisionSource: "whitelist",
		DecisionReason: "no", Status: "not_run", StartedAt: now, Target: "jira.example.test", TargetKind: "site", SecondaryTargetKind: "project"}
	write(t, db, func(tx storage.Tx) error {
		ts := tx.Tenant(f.a.ID)
		if err := ts.InsertExecution(e); err != nil {
			return err
		}
		return ts.InsertExecution(query)
	})
	err = db.Read(ctx, func(tx storage.Tx) error {
		ts := tx.Tenant(f.a.ID)
		got, err := ts.GetExecution(e.ID)
		if err != nil {
			return err
		}
		if got.SecondaryTargetKind != "project" || got.SecondaryTarget != "ABC" || got.SecondaryWhitelistEntryID != "W-1" {
			t.Errorf("a new row: %+v", got)
		}
		// The target filter finds a secondary target too.
		rows, err := ts.ListExecutions(storage.ExecutionFilter{Target: "abc"})
		if err != nil || len(rows) != 1 || rows[0].ID != e.ID {
			t.Errorf("filter on the project: %d rows %v", len(rows), err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.QueryRow(`SELECT secondary_target FROM execution WHERE id = ?`, query.ID).Scan(&target); err != nil || target.Valid {
		t.Errorf("a command that names none stores null: %v %v", target, err)
	}

	// Whitelist entries keep their parent; an empty parent is refused.
	var entryID string
	write(t, db, func(tx storage.Tx) error {
		ps := tx.Tenant(f.a.ID)
		_, v, _, err := storage.WriteVersion(ps, storage.TenantPolicyName, f.pa.ID, "a test version", now, nil, []*storage.WhitelistEntry{
			{SubjectKind: storage.SubjectTenant, SubjectID: f.a.ID, PackID: "fake", TargetKind: "repository", Pattern: "a/b"},
			{SubjectKind: storage.SubjectTenant, SubjectID: f.a.ID, PackID: "fake", TargetKind: "project", Pattern: "ABC", ParentTarget: "a/b"},
		})
		if err != nil {
			return err
		}
		wl, err := ps.ListWhitelist(v.ID)
		if err != nil {
			return err
		}
		if len(wl) != 2 || wl[0].ParentTarget != "" || wl[1].ParentTarget != "a/b" {
			t.Errorf("entries: %+v %+v", wl[0], wl[1])
		}
		entryID = wl[1].ID
		return nil
	})
	if _, err := r.Exec(`UPDATE whitelist_entry SET parent_target = 'x' WHERE id = ?`, entryID); err == nil {
		t.Error("a whitelist entry was changed in place")
	}
	if _, err := r.Exec(`INSERT INTO whitelist_entry (id, policy_version_id, tenant_id, position, subject_kind, pack_id, target_kind, pattern, parent_target)
SELECT ?, policy_version_id, tenant_id, 99, subject_kind, pack_id, target_kind, pattern, '' FROM whitelist_entry WHERE id = ?`, ids.New(), entryID); err == nil ||
		!strings.Contains(err.Error(), "CHECK") {
		t.Errorf("an empty parent target: %v", err)
	}
}
