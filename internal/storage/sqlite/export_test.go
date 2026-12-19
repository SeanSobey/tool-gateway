package sqlite

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// TestExportMigration checks migration 0009 (D107): a database from
// migration 0008 keeps its executions with no seq, and they are never read
// for the export; new executions get seqs that rise by one in commit order,
// and keep their free-form positions; executions stay append-only (the
// trigger is the one 0001 made, untouched); the counter only rises.
func TestExportMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tg.db")
	old, err := OpenUpTo(path, 8)
	if err != nil {
		t.Fatal(err)
	}
	old.Close()
	// One execution written at schema 8, with the columns it had then.
	oldTenant, oldExec := ids.New(), ids.New()
	r := raw(t, path)
	at := storage.FormatTime(time.Now().UTC())
	if _, err := r.Exec(`INSERT INTO tenant (id, kind, name, status, created_at) VALUES (?, 'individual', 'old.tester', 'active', ?)`, oldTenant, at); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Exec(`INSERT INTO execution (id, tenant_id, trace_id, pack_id, decision, decision_source, decision_reason, status, started_at, gateway_ms)
VALUES (?, ?, 't', 'fake', 'allow', 'policy', 'ok', 'ok', ?, 3)`, oldExec, oldTenant, at); err != nil {
		t.Fatal(err)
	}
	var before string
	if err := r.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'trigger' AND name = 'execution_no_update'`).Scan(&before); err != nil {
		t.Fatal(err)
	}

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if v, _ := db.SchemaVersion(ctx); v != Latest() || v < 9 {
		t.Fatalf("schema version %d", v)
	}
	var after string
	if err := r.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'trigger' AND name = 'execution_no_update'`).Scan(&after); err != nil || after != before {
		t.Errorf("the append-only trigger changed: %q -> %q (%v)", before, after, err)
	}
	var seq sql.NullInt64
	if err := r.QueryRow(`SELECT seq FROM execution WHERE id = ?`, oldExec).Scan(&seq); err != nil || seq.Valid {
		t.Errorf("an old row's seq: %v %v", seq, err)
	}
	err = db.Read(ctx, func(tx storage.Tx) error {
		if rows, err := tx.Tenant(oldTenant).ExecutionsAfter(0, 10); err != nil || len(rows) != 0 {
			t.Errorf("an old row is read for the export: %+v %v", rows, err)
		}
		got, err := tx.Tenant(oldTenant).GetExecution(oldExec)
		if err == nil && (got.Seq != 0 || got.FreeFormPositions != nil) {
			t.Errorf("the old row reads as %+v", got)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	f := seed(t, db) // its two executions take seqs 1 and 2

	now := time.Now()
	var news []*storage.Execution
	for i, tid := range []string{f.a.ID, f.b.ID, f.a.ID} {
		e := &storage.Execution{ID: ids.New(), TraceID: "t", PackID: "fake", Decision: "allow", DecisionSource: "policy", DecisionReason: "ok",
			Status: "ok", StartedAt: now, Arguments: []string{"query", "--q", "SELECT 1", "--x=-y"}}
		if i == 0 {
			e.FreeFormPositions = []int{2, 3}
		}
		write(t, db, func(tx storage.Tx) error { return tx.Tenant(tid).InsertExecution(e) })
		news = append(news, e)
	}
	if f.execA.Seq != 1 || f.execB.Seq != 2 || news[0].Seq != 3 || news[1].Seq != 4 || news[2].Seq != 5 {
		t.Errorf("seqs %d %d %d %d %d", f.execA.Seq, f.execB.Seq, news[0].Seq, news[1].Seq, news[2].Seq)
	}
	err = db.Read(ctx, func(tx storage.Tx) error {
		a := tx.Tenant(f.a.ID)
		rows, err := a.ExecutionsAfter(1, 10)
		if err != nil {
			return err
		}
		if len(rows) != 2 || rows[0].ID != news[0].ID || rows[1].ID != news[2].ID || rows[0].Seq != 3 ||
			len(rows[0].FreeFormPositions) != 2 || rows[0].FreeFormPositions[1] != 3 || rows[1].FreeFormPositions != nil {
			t.Errorf("tenant a after 1: %+v", rows)
		}
		if rows, err := a.ExecutionsAfter(3, 10); err != nil || len(rows) != 1 || rows[0].Seq != 5 {
			t.Errorf("tenant a after 3: %+v %v", rows, err)
		}
		if rows, err := a.ExecutionsAfter(0, 1); err != nil || len(rows) != 1 || rows[0].Seq != 1 {
			t.Errorf("limit 1: %+v %v", rows, err)
		}
		if n, err := a.CountExecutionsAfter(1); err != nil || n != 2 {
			t.Errorf("count after 1: %d %v", n, err)
		}
		if n, err := a.MaxExecutionSeq(); err != nil || n != 5 {
			t.Errorf("max seq of a: %d %v", n, err)
		}
		if n, err := tx.Tenant(f.b.ID).MaxExecutionSeq(); err != nil || n != 4 {
			t.Errorf("max seq of b: %d %v", n, err)
		}
		if got, err := a.GetExecution(news[0].ID); err != nil || got.Seq != 3 || len(got.FreeFormPositions) != 2 {
			t.Errorf("get: %+v %v", got, err)
		}
		if rows, err := tx.Tenant(f.b.ID).ExecutionsAfter(0, 10); err != nil || len(rows) != 2 || rows[0].TenantID != f.b.ID || rows[1].TenantID != f.b.ID {
			t.Errorf("tenant b reads %+v %v", rows, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`UPDATE execution SET seq = 99 WHERE id = '` + news[0].ID + `'`,
		`UPDATE execution SET free_form_positions = NULL WHERE id = '` + news[0].ID + `'`,
		`DELETE FROM execution WHERE id = '` + news[0].ID + `'`,
		`UPDATE execution_seq SET last = 1`,
		`DELETE FROM execution_seq`,
	} {
		if _, err := r.Exec(q); err == nil {
			t.Errorf("allowed: %s", q)
		}
	}
	if _, err := r.Exec(`INSERT INTO execution (id, tenant_id, trace_id, decision, decision_source, decision_reason, status, started_at, gateway_ms, seq, free_form_positions)
VALUES ('x', ?, 't', 'allow', 'policy', 'ok', 'ok', 'now', 1, 50, '{"not":"a list"}')`, f.a.ID); err == nil {
		t.Error("free_form_positions that is not a JSON list was stored")
	}
}

// TestExportCursors checks the cursor rows: one per tenant through the
// tenant's handle and one for the audit chain through the platform handle,
// each invisible to the others; created once; moved only from where it is,
// never back; a skip counted and its error kept in the same statement; a
// failure recorded without moving; never deleted.
func TestExportCursors(t *testing.T) {
	db, path := open(t)
	f := seed(t, db)
	at := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	write(t, db, func(tx storage.Tx) error {
		if _, err := tx.Tenant(f.a.ID).GetExportCursor(); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("a cursor before any: %v", err)
		}
		if err := tx.Tenant(f.a.ID).CreateExportCursor(5, "", at); err != nil {
			return err
		}
		if err := tx.Platform().CreateExportCursor(2, "hash-2", at); err != nil {
			return err
		}
		if err := tx.Tenant(f.a.ID).CreateExportCursor(0, "", at); !errors.Is(err, storage.ErrConflict) {
			t.Errorf("a second cursor: %v", err)
		}
		if _, err := tx.Tenant(f.b.ID).GetExportCursor(); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("tenant b sees a cursor: %v", err)
		}
		if err := tx.Tenant(f.b.ID).AdvanceExportCursor(storage.ExportAdvance{From: 5, To: 9, At: at}); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("tenant b moved tenant a's cursor: %v", err)
		}
		if err := tx.Tenant("").CreateExportCursor(0, "", at); err == nil {
			t.Error("a handle with no tenant made a cursor")
		}
		return nil
	})
	later := at.Add(time.Minute)
	write(t, db, func(tx storage.Tx) error {
		a := tx.Tenant(f.a.ID)
		if err := a.AdvanceExportCursor(storage.ExportAdvance{From: 4, To: 9, At: later}); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("moved from the wrong place: %v", err)
		}
		if err := a.AdvanceExportCursor(storage.ExportAdvance{From: 5, To: 9, At: later}); err != nil {
			return err
		}
		if err := a.NoteExportError("HTTP 503: busy", later); err != nil {
			return err
		}
		if err := a.AdvanceExportCursor(storage.ExportAdvance{From: 9, To: 12, At: later, Skipped: true, Error: "HTTP 400: too old"}); err != nil {
			return err
		}
		return tx.Platform().AdvanceExportCursor(storage.ExportAdvance{From: 2, To: 3, LastHash: "hash-3", At: later})
	})
	err := db.Read(ctx, func(tx storage.Tx) error {
		c, err := tx.Tenant(f.a.ID).GetExportCursor()
		if err != nil {
			return err
		}
		if c.Stream != storage.ExportExecutions || c.TenantID != f.a.ID || c.Position != 12 || c.SkippedBatches != 1 || !c.Refusing ||
			c.LastError != "HTTP 400: too old" || c.LastErrorAt == nil || c.LastSuccessAt == nil || !c.LastSuccessAt.Equal(later) || !c.EnabledAt.Equal(at) {
			t.Errorf("tenant a's cursor %+v", c)
		}
		p, err := tx.Platform().GetExportCursor()
		if err != nil {
			return err
		}
		if p.Stream != storage.ExportAudit || p.TenantID != "" || p.Position != 3 || p.LastHash != "hash-3" || p.SkippedBatches != 0 || p.Refusing {
			t.Errorf("the audit cursor %+v", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// An accepted batch ends the refusal episode.
	write(t, db, func(tx storage.Tx) error {
		return tx.Tenant(f.a.ID).AdvanceExportCursor(storage.ExportAdvance{From: 12, To: 13, At: later})
	})
	err = db.Read(ctx, func(tx storage.Tx) error {
		c, err := tx.Tenant(f.a.ID).GetExportCursor()
		if err == nil && (c.Refusing || c.SkippedBatches != 1 || c.Position != 13) {
			t.Errorf("after an accepted batch: %+v", c)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	r := raw(t, path)
	for _, q := range []string{
		`UPDATE export_cursor SET position = 1 WHERE stream = 'audit'`,
		`UPDATE export_cursor SET skipped_batches = 0 WHERE stream = 'execution'`,
		`UPDATE export_cursor SET enabled_at = 'x'`,
		`UPDATE export_cursor SET tenant_id = NULL WHERE stream = 'execution'`,
		`UPDATE export_cursor SET refusing = 2`,
		`DELETE FROM export_cursor`,
		`INSERT INTO export_cursor (stream, tenant_id, position, enabled_at) VALUES ('audit', '` + f.a.ID + `', 0, 'now')`,
		`INSERT INTO export_cursor (stream, tenant_id, position, enabled_at) VALUES ('execution', NULL, 0, 'now')`,
		`INSERT INTO export_cursor (stream, tenant_id, position, enabled_at) VALUES ('audit', NULL, 0, 'now')`,
	} {
		if _, err := r.Exec(q); err == nil {
			t.Errorf("allowed: %s", q)
		} else if !strings.Contains(err.Error(), "constraint") && !strings.Contains(err.Error(), "export cursor") && !strings.Contains(err.Error(), "never") {
			t.Logf("%s: %v", q, err)
		}
	}
	err = db.Read(ctx, func(tx storage.Tx) error {
		if n, err := tx.Platform().CountAuditAfter(0); err != nil || n != 2 {
			t.Errorf("audit after 0: %d %v", n, err)
		}
		rows, err := tx.Platform().AuditAfter(1, 10)
		if err != nil || len(rows) != 1 || rows[0].Seq != 2 {
			t.Errorf("audit after 1: %+v %v", rows, err)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}
