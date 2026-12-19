package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

var ctx = context.Background()

func open(t *testing.T) (*DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tg.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db, path
}

// raw opens the file directly, as someone editing it outside the gateway.
func raw(t *testing.T, path string) *sql.DB {
	t.Helper()
	r, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return r
}

func write(t *testing.T, db storage.Store, fn func(tx storage.Tx) error) {
	t.Helper()
	if err := db.Write(ctx, fn); err != nil {
		t.Fatal(err)
	}
}

func TestMigrationsFromEmptyAndAgain(t *testing.T) {
	db, path := open(t)
	v, err := db.SchemaVersion(ctx)
	if err != nil || v != Latest() || v < 1 {
		t.Fatalf("version %d, latest %d, %v", v, Latest(), err)
	}
	r := raw(t, path)
	var mode string
	if err := r.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "wal" {
		t.Errorf("journal mode %q %v", mode, err)
	}
	var fk int
	if err := db.w.QueryRow(`PRAGMA foreign_keys`).Scan(&fk); err != nil || fk != 1 {
		t.Errorf("foreign keys %d %v", fk, err)
	}
	for _, table := range []string{"tenant", "person", "membership", "environment", "credential_ref", "connection", "pack",
		"backend_version", "grammar", "command", "session", "execution", "audit_event",
		"profile", "policy", "policy_version", "rule", "whitelist_entry", "command_setting", "scope"} {
		var n int
		if err := r.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&n); err != nil || n != 1 {
			t.Errorf("table %s: %d %v", table, n, err)
		}
	}
	for _, later := range []string{"target", "health_check"} {
		var n int
		_ = r.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, later).Scan(&n)
		if n != 0 {
			t.Errorf("table %s belongs to a later stage", later)
		}
	}
	db.Close()
	// Opening again applies nothing and keeps one row per migration.
	db2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	var rows int
	if err := r.QueryRow(`SELECT COUNT(*) FROM schema_migration`).Scan(&rows); err != nil || rows != Latest() {
		t.Errorf("schema_migration rows %d %v", rows, err)
	}
}

func TestNewerDatabaseIsRefused(t *testing.T) {
	db, path := open(t)
	db.Close()
	r := raw(t, path)
	if _, err := r.Exec(`INSERT INTO schema_migration (version, name, applied_at) VALUES (?, 'later.sql', 'x')`, Latest()+1); err != nil {
		t.Fatal(err)
	}
	_, err := Open(path)
	if !errors.Is(err, storage.ErrTooNew) {
		t.Fatalf("a newer database opened: %v", err)
	}
}

func TestMigrationIsAtomic(t *testing.T) {
	// A database where a table of the first migration already exists:
	// the migration fails, and nothing of it is left behind.
	path := filepath.Join(t.TempDir(), "tg.db")
	r := raw(t, path)
	if _, err := r.Exec(`CREATE TABLE audit_event (x INTEGER)`); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); err == nil {
		t.Fatal("the migration succeeded over a conflicting table")
	}
	var n int
	if err := r.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name IN ('tenant', 'person', 'schema_migration')`).Scan(&n); err != nil || n != 0 {
		t.Errorf("a failed migration left %d tables (%v)", n, err)
	}
}

type fixture struct {
	a, b         *storage.Tenant
	pa, pb       *storage.Person
	connA, connB *storage.Connection
	execA, execB *storage.Execution
}

func seed(t *testing.T, db storage.Store) *fixture {
	t.Helper()
	now := time.Now()
	f := &fixture{
		a:  &storage.Tenant{ID: ids.New(), Kind: storage.TenantTeam, Name: "team-a", Status: storage.StatusActive, CreatedAt: now},
		b:  &storage.Tenant{ID: ids.New(), Kind: storage.TenantTeam, Name: "team-b", Status: storage.StatusActive, CreatedAt: now},
		pa: &storage.Person{ID: ids.New(), DisplayName: "casey.tester", ExternalID: "uid-2001", Status: storage.StatusActive},
		pb: &storage.Person{ID: ids.New(), DisplayName: "drew.tester", ExternalID: "uid-2002", Status: storage.StatusActive},
	}
	write(t, db, func(tx storage.Tx) error {
		p := tx.Platform()
		for _, x := range []*storage.Tenant{f.a, f.b} {
			if err := p.InsertTenant(x); err != nil {
				return err
			}
		}
		for _, x := range []*storage.Person{f.pa, f.pb} {
			if err := p.InsertPerson(x); err != nil {
				return err
			}
		}
		if err := p.UpsertPack(&storage.Pack{ID: "fake", AdapterKind: "cli", Title: "Fake", TargetKinds: []string{"repository"}, ContentHash: "h", LoadedAt: now}); err != nil {
			return err
		}
		for _, side := range []struct {
			tenant *storage.Tenant
			person *storage.Person
			conn   **storage.Connection
			exec   **storage.Execution
		}{{f.a, f.pa, &f.connA, &f.execA}, {f.b, f.pb, &f.connB, &f.execB}} {
			ts := tx.Tenant(side.tenant.ID)
			if err := ts.AddMembership(&storage.Membership{PersonID: side.person.ID, Role: storage.RoleAdmin, Since: now}); err != nil {
				return err
			}
			cred := &storage.CredentialRef{ID: ids.New(), Provider: storage.ProviderHost, Locator: "host"}
			if err := ts.InsertCredentialRef(cred); err != nil {
				return err
			}
			c := &storage.Connection{ID: ids.New(), PackID: "fake", Name: "fake", UpstreamURL: side.tenant.Name + ".example.test",
				CredentialRefID: cred.ID, Status: storage.StatusActive, LastHealthStatus: storage.HealthNotChecked, CreatedAt: now}
			if err := ts.InsertConnection(c); err != nil {
				return err
			}
			*side.conn = c
			e := &storage.Execution{ID: ids.New(), PersonID: side.person.ID, TraceID: "t", PackID: "fake", Decision: "allow",
				DecisionSource: "policy", DecisionReason: "ok", Status: "ok", StartedAt: now, Arguments: []string{"x"}}
			if err := ts.InsertExecution(e); err != nil {
				return err
			}
			*side.exec = e
			if err := ts.AppendAudit(&storage.AuditEvent{ID: ids.New(), ActorPersonID: side.person.ID, Action: storage.ActionConnectionCreate,
				ObjectKind: "connection", ObjectID: c.ID, After: json.RawMessage(`{"name":"fake"}`), Reason: "seed for a test", At: now}); err != nil {
				return err
			}
		}
		return nil
	})
	return f
}

// TestTenantHandleIsolation checks that a handle bound to tenant A can
// neither see nor change tenant B's rows, by id or by listing.
func TestTenantHandleIsolation(t *testing.T) {
	db, _ := open(t)
	f := seed(t, db)
	err := db.Read(ctx, func(tx storage.Tx) error {
		a := tx.Tenant(f.a.ID)
		if _, err := a.GetConnection(f.connB.ID); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("A read B's connection: %v", err)
		}
		if _, err := a.GetExecution(f.execB.ID); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("A read B's execution: %v", err)
		}
		if _, err := a.Membership(f.pb.ID); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("A read B's membership: %v", err)
		}
		conns, err := a.ListConnections(storage.Page{})
		if err != nil || len(conns) != 1 || conns[0].ID != f.connA.ID {
			t.Errorf("A's connections: %+v %v", conns, err)
		}
		execs, err := a.ListExecutions(storage.ExecutionFilter{})
		if err != nil || len(execs) != 1 || execs[0].ID != f.execA.ID {
			t.Errorf("A's executions: %+v %v", execs, err)
		}
		members, err := a.Members(storage.Page{})
		if err != nil || len(members) != 1 || members[0].PersonID != f.pa.ID {
			t.Errorf("A's members: %+v %v", members, err)
		}
		events, err := a.ListAudit(storage.AuditFilter{})
		if err != nil || len(events) != 1 || events[0].TenantID != f.a.ID {
			t.Errorf("A's audit events: %+v %v", events, err)
		}
		if active, err := a.ActiveConnections("fake", ""); err != nil || len(active) != 1 || active[0].ID != f.connA.ID {
			t.Errorf("A's active connections: %+v %v", active, err)
		}
		if creds, err := a.ListCredentialRefs(); err != nil || len(creds) != 1 {
			t.Errorf("A's credentials: %+v %v", creds, err)
		}
		if _, err := tx.Tenant("").ListConnections(storage.Page{}); err == nil {
			t.Error("a handle with no tenant listed connections")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Writes through A's handle never reach B's rows.
	err = db.Write(ctx, func(tx storage.Tx) error {
		a := tx.Tenant(f.a.ID)
		stolen := *f.connB
		stolen.UpstreamURL = "evil.example.test"
		if err := a.UpdateConnection(&stolen); err == nil {
			t.Error("A updated B's connection")
		}
		stolen.TenantID = "" // even without the tenant id on the row
		if err := a.UpdateConnection(&stolen); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("A updated B's connection by id: %v", err)
		}
		if err := a.EndMembership(f.pb.ID, time.Now()); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("A ended B's membership: %v", err)
		}
		e := &storage.Execution{ID: ids.New(), TenantID: f.b.ID, TraceID: "t", Decision: "deny", DecisionSource: "gateway",
			DecisionReason: "x", Status: "not_run", StartedAt: time.Now()}
		if err := a.InsertExecution(e); err == nil {
			t.Error("A wrote an execution into B")
		}
		if err := tx.Tenant("").InsertExecution(&storage.Execution{ID: ids.New()}); err == nil {
			t.Error("a handle with no tenant wrote an execution")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	err = db.Read(ctx, func(tx storage.Tx) error {
		c, err := tx.Tenant(f.b.ID).GetConnection(f.connB.ID)
		if err != nil || c.UpstreamURL != "team-b.example.test" {
			t.Errorf("B's connection changed: %+v %v", c, err)
		}
		if _, err := tx.Tenant(f.b.ID).Membership(f.pb.ID); err != nil {
			t.Errorf("B's membership ended: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestNoDeletesAndAppendOnly(t *testing.T) {
	db, path := open(t)
	f := seed(t, db)
	r := raw(t, path)
	for _, s := range []struct{ stmt, arg string }{
		{`DELETE FROM tenant WHERE id = ?`, f.a.ID},
		{`DELETE FROM person WHERE id = ?`, f.pa.ID},
		{`DELETE FROM connection WHERE id = ?`, f.connA.ID},
		{`UPDATE execution SET decision = 'deny' WHERE id = ?`, f.execA.ID},
		{`DELETE FROM execution WHERE id = ?`, f.execA.ID},
		{`UPDATE audit_event SET reason = 'x' WHERE id <> ?`, ""},
		{`DELETE FROM audit_event WHERE id <> ?`, ""},
	} {
		if _, err := r.Exec(s.stmt, s.arg); err == nil {
			t.Errorf("allowed: %s", s.stmt)
		}
	}
}

func TestAuditChainAndTamperDetection(t *testing.T) {
	db, path := open(t)
	seed(t, db)
	write(t, db, func(tx storage.Tx) error {
		for i := 0; i < 5; i++ {
			if err := tx.Platform().AppendAudit(&storage.AuditEvent{ID: ids.New(), Action: "tenant.create", ObjectKind: "tenant",
				ObjectID: "x", After: json.RawMessage(`{"n":1}`), Reason: "another event", At: time.Now()}); err != nil {
				return err
			}
		}
		return nil
	})
	verify := func() *storage.VerifyResult {
		t.Helper()
		var res *storage.VerifyResult
		err := db.Read(ctx, func(tx storage.Tx) error {
			var err error
			res, err = storage.VerifyAudit(tx.Platform())
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	res := verify()
	if !res.OK || res.Checked != 7 || res.LastSeq != 7 {
		t.Fatalf("intact chain: %+v", res)
	}
	r := raw(t, path)
	// Someone with the file drops the guard triggers first.
	for _, trg := range []string{"audit_event_no_update", "audit_event_no_delete"} {
		if _, err := r.Exec(`DROP TRIGGER ` + trg); err != nil {
			t.Fatal(err)
		}
	}
	// An edited row.
	if _, err := r.Exec(`UPDATE audit_event SET reason = 'nothing to see' WHERE seq = 4`); err != nil {
		t.Fatal(err)
	}
	if res := verify(); res.OK || res.BreakSeq != 4 || !strings.Contains(res.Problem, "changed") {
		t.Errorf("edit: %+v", res)
	}
	// Edited, with its own hash recomputed: the next row no longer links.
	var e *storage.AuditEvent
	err := db.Read(ctx, func(tx storage.Tx) error {
		return tx.Platform().WalkAudit(func(x *storage.AuditEvent) error {
			if x.Seq == 4 {
				e = x
			}
			return nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Exec(`UPDATE audit_event SET hash = ? WHERE seq = 4`, storage.AuditHash(e)); err != nil {
		t.Fatal(err)
	}
	if res := verify(); res.OK || res.BreakSeq != 5 || !strings.Contains(res.Problem, "previous hash") {
		t.Errorf("rehashed edit: %+v", res)
	}
	// A deleted row in the middle.
	db2, path2 := open(t)
	seed(t, db2)
	write(t, db2, func(tx storage.Tx) error {
		return tx.Platform().AppendAudit(&storage.AuditEvent{ID: ids.New(), Action: "x", ObjectKind: "x", ObjectID: "x", Reason: "third event", At: time.Now()})
	})
	r2 := raw(t, path2)
	if _, err := r2.Exec(`DROP TRIGGER audit_event_no_delete`); err != nil {
		t.Fatal(err)
	}
	if _, err := r2.Exec(`DELETE FROM audit_event WHERE seq = 2`); err != nil {
		t.Fatal(err)
	}
	err = db2.Read(ctx, func(tx storage.Tx) error {
		res, err := storage.VerifyAudit(tx.Platform())
		if err == nil && (res.OK || res.BreakSeq != 3 || !strings.Contains(res.Problem, "missing")) {
			t.Errorf("delete: %+v", res)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestAuditChainTamperBeyondOneRow (threat model C4) extends the
// single-row tamper test above to edits that move or remove whole rows, by
// someone who can write the file and drops the guard triggers first. A row
// deleted from the middle, with or without the rows after it renumbered, and
// two rows swapped, with or without the swapped pair re-linked and re-hashed,
// each break verification. Removing rows from the end does not: the chain
// alone cannot show it (storage.VerifyResult says so), and only a last_seq and
// last_hash kept from an earlier verification, compared with the new answer,
// reveal it. That is checked here as it is, so a change to it is seen.
func TestAuditChainTamperBeyondOneRow(t *testing.T) {
	const rows = 8
	// chain makes a database whose audit chain has eight rows, opened a
	// second time as the editor, with the guard triggers dropped.
	chain := func(t *testing.T) (*DB, *sql.DB) {
		t.Helper()
		db, path := open(t)
		seed(t, db)
		write(t, db, func(tx storage.Tx) error {
			res, err := storage.VerifyAudit(tx.Platform())
			if err != nil {
				return err
			}
			for n := res.Checked; n < rows; n++ {
				if err := tx.Platform().AppendAudit(&storage.AuditEvent{ID: ids.New(), Action: "tenant.create", ObjectKind: "tenant",
					ObjectID: fmt.Sprintf("x%d", n), After: json.RawMessage(`{"n":1}`), Reason: "another event", At: time.Now()}); err != nil {
					return err
				}
			}
			return nil
		})
		r := raw(t, path)
		for _, trg := range []string{"audit_event_no_update", "audit_event_no_delete"} {
			if _, err := r.Exec(`DROP TRIGGER ` + trg); err != nil {
				t.Fatal(err)
			}
		}
		return db, r
	}
	verify := func(t *testing.T, db *DB) *storage.VerifyResult {
		t.Helper()
		var res *storage.VerifyResult
		err := db.Read(ctx, func(tx storage.Tx) error {
			var err error
			res, err = storage.VerifyAudit(tx.Platform())
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	exec := func(t *testing.T, r *sql.DB, stmts ...string) {
		t.Helper()
		for _, s := range stmts {
			if _, err := r.Exec(s); err != nil {
				t.Fatalf("%s: %v", s, err)
			}
		}
	}
	// event reads one row as the gateway does.
	event := func(t *testing.T, db *DB, seq int64) *storage.AuditEvent {
		t.Helper()
		var e *storage.AuditEvent
		err := db.Read(ctx, func(tx storage.Tx) error {
			return tx.Platform().WalkAudit(func(x *storage.AuditEvent) error {
				if x.Seq == seq {
					e = x
				}
				return nil
			})
		})
		if err != nil || e == nil {
			t.Fatalf("row %d: %v", seq, err)
		}
		return e
	}

	t.Run("intact", func(t *testing.T) {
		db, _ := chain(t)
		if res := verify(t, db); !res.OK || res.Checked != rows || res.LastSeq != rows {
			t.Fatalf("intact chain: %+v", res)
		}
	})

	t.Run("middle row deleted", func(t *testing.T) {
		db, r := chain(t)
		exec(t, r, `DELETE FROM audit_event WHERE seq = 4`)
		if res := verify(t, db); res.OK || res.BreakSeq != 5 || !strings.Contains(res.Problem, "missing") {
			t.Errorf("a deleted middle row: %+v", res)
		}
	})

	t.Run("middle row deleted and the rest renumbered", func(t *testing.T) {
		// The gap is closed, so the sequence looks whole: the row now at 4
		// still names the deleted row's hash as its previous one.
		db, r := chain(t)
		exec(t, r, `DELETE FROM audit_event WHERE seq = 4`,
			`UPDATE audit_event SET seq = seq + 1000 WHERE seq > 4`,
			`UPDATE audit_event SET seq = seq - 1001 WHERE seq > 1000`)
		if res := verify(t, db); res.OK || res.BreakSeq != 4 || !strings.Contains(res.Problem, "previous hash") {
			t.Errorf("a deleted middle row, renumbered: %+v", res)
		}
	})

	t.Run("two rows swapped", func(t *testing.T) {
		db, r := chain(t)
		exec(t, r, `UPDATE audit_event SET seq = -4 WHERE seq = 4`,
			`UPDATE audit_event SET seq = 4 WHERE seq = 5`,
			`UPDATE audit_event SET seq = 5 WHERE seq = -4`)
		if res := verify(t, db); res.OK || res.BreakSeq != 4 || !strings.Contains(res.Problem, "previous hash") {
			t.Errorf("rows 4 and 5 swapped: %+v", res)
		}
	})

	t.Run("two rows swapped, re-linked and re-hashed", func(t *testing.T) {
		// The editor makes the swapped pair consistent with each other and
		// with the row before them: the row after them still names the
		// old row 5's hash. Only rewriting every row to the end goes
		// unseen (threat model C4's residual).
		db, r := chain(t)
		prev, four, five := event(t, db, 3), event(t, db, 4), event(t, db, 5)
		a, b := *five, *four
		a.Seq, a.PrevHash = 4, prev.Hash
		a.Hash = storage.AuditHash(&a)
		b.Seq, b.PrevHash = 5, a.Hash
		b.Hash = storage.AuditHash(&b)
		exec(t, r, `DELETE FROM audit_event WHERE seq IN (4, 5)`)
		for _, x := range []*storage.AuditEvent{&a, &b} {
			if _, err := r.Exec(`INSERT INTO audit_event (seq, id, tenant_id, actor_person_id, action, object_kind, object_id, before, after, reason, at, prev_hash, hash)
				SELECT ?, ?, NULL, NULL, ?, ?, ?, NULL, ?, ?, ?, ?, ?`,
				x.Seq, x.ID, x.Action, x.ObjectKind, x.ObjectID, string(x.After), x.Reason, storage.FormatTime(x.At), x.PrevHash, x.Hash); err != nil {
				t.Fatal(err)
			}
		}
		if got := event(t, db, 4); storage.AuditHash(got) != got.Hash || got.ID != five.ID {
			t.Fatalf("the re-hashed row 4 does not read back as written: %+v", got)
		}
		if res := verify(t, db); res.OK || res.BreakSeq != 6 || !strings.Contains(res.Problem, "previous hash") {
			t.Errorf("rows 4 and 5 swapped and re-hashed: %+v", res)
		}
	})

	t.Run("tail truncated", func(t *testing.T) {
		db, r := chain(t)
		kept := verify(t, db) // what an earlier verification printed
		removed7 := event(t, db, 7).Hash
		exec(t, r, `DELETE FROM audit_event WHERE seq > 6`)
		res := verify(t, db)
		// The chain alone: still whole, two rows shorter.
		if !res.OK || res.Checked != 6 || res.LastSeq != 6 {
			t.Errorf("a truncated tail: %+v", res)
		}
		// Against the last row an earlier verification reported, it shows.
		if res.LastSeq == kept.LastSeq || res.LastHash == kept.LastHash {
			t.Errorf("the truncated chain reports the same last row as before: %+v, kept %+v", res, kept)
		}
		// A later event links to the new tail, and the chain still holds:
		// the truncation is then visible only as a reused sequence number
		// whose hash differs from the one kept.
		write(t, db, func(tx storage.Tx) error {
			return tx.Platform().AppendAudit(&storage.AuditEvent{ID: ids.New(), Action: "x", ObjectKind: "x", ObjectID: "x", Reason: "after the cut", At: time.Now()})
		})
		if res := verify(t, db); !res.OK || res.LastSeq != 7 {
			t.Errorf("an event after the truncation: %+v", res)
		}
		if got := event(t, db, 7); got.Hash == removed7 {
			t.Error("the event after the truncation has the hash of the removed row 7")
		}
	})
}

func TestConcurrentWritesAreSerialised(t *testing.T) {
	db, path := open(t)
	f := seed(t, db)
	// Two stores on one file, as two processes would have.
	other, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	const n = 100
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s := storage.Store(db)
			if i%2 == 1 {
				s = other
			}
			errs <- s.Write(ctx, func(tx storage.Tx) error {
				ts := tx.Tenant(f.a.ID)
				if err := ts.InsertExecution(&storage.Execution{ID: ids.New(), TraceID: "t", Decision: "allow", DecisionSource: "policy",
					DecisionReason: "ok", Status: "ok", StartedAt: time.Now()}); err != nil {
					return err
				}
				return ts.AppendAudit(&storage.AuditEvent{ID: ids.New(), Action: "x", ObjectKind: "x", ObjectID: "x", Reason: "concurrent", At: time.Now()})
			})
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	err = db.Read(ctx, func(tx storage.Tx) error {
		execs, err := tx.Tenant(f.a.ID).ListExecutions(storage.ExecutionFilter{Limit: 1000})
		if err != nil {
			return err
		}
		if len(execs) != n+1 {
			t.Errorf("%d executions, want %d", len(execs), n+1)
		}
		res, err := storage.VerifyAudit(tx.Platform())
		if err == nil && (!res.OK || res.Checked != n+2) {
			t.Errorf("chain after concurrent appends: %+v", res)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestExecutionFilters(t *testing.T) {
	db, _ := open(t)
	f := seed(t, db)
	base := time.Now().Add(-time.Hour)
	write(t, db, func(tx storage.Tx) error {
		ts := tx.Tenant(f.a.ID)
		for i, target := range []string{"Group/Repo_1", "group/other", "x%y"} {
			if err := ts.InsertExecution(&storage.Execution{ID: ids.New(), TraceID: "t", PackID: "fake", CommandPath: "mr list",
				Target: target, Decision: "deny", DecisionSource: "policy", DecisionReason: "no", Status: "not_run",
				StartedAt: base.Add(time.Duration(i) * time.Minute)}); err != nil {
				return err
			}
		}
		return nil
	})
	err := db.Read(ctx, func(tx storage.Tx) error {
		ts := tx.Tenant(f.a.ID)
		check := func(name string, flt storage.ExecutionFilter, want int) {
			got, err := ts.ListExecutions(flt)
			if err != nil || len(got) != want {
				t.Errorf("%s: %d rows, want %d (%v)", name, len(got), want, err)
			}
		}
		check("target substring, any case", storage.ExecutionFilter{Target: "group/"}, 2)
		check("wildcards are literal", storage.ExecutionFilter{Target: "%"}, 1)
		check("underscore is literal", storage.ExecutionFilter{Target: "o_1"}, 1)
		check("decision", storage.ExecutionFilter{Decision: "deny"}, 3)
		check("command", storage.ExecutionFilter{CommandPath: "mr list", PackID: "fake"}, 3)
		after := base.Add(30 * time.Second)
		check("started after", storage.ExecutionFilter{StartedAfter: &after}, 3) // two later rows and the seed row
		check("person", storage.ExecutionFilter{PersonID: f.pa.ID}, 1)
		all, _ := ts.ListExecutions(storage.ExecutionFilter{})
		check("cursor", storage.ExecutionFilter{Before: all[1].ID}, len(all)-2)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestPolicyRowsAreOwnerBound checks that policies, versions, rules,
// whitelist entries, profiles and command settings of one tenant cannot be
// read or changed through another tenant's handle, and that tenant and
// platform rows do not mix.
func TestPolicyRowsAreOwnerBound(t *testing.T) {
	db, path := open(t)
	f := seed(t, db)
	now := time.Now()
	type owned struct {
		pol     *storage.Policy
		ver     *storage.PolicyVersion
		rule    string
		entry   string
		profile *storage.Profile
	}
	var a, plat owned
	write(t, db, func(tx storage.Tx) error {
		for _, side := range []struct {
			ps storage.PolicyStore
			o  *owned
		}{{tx.Tenant(f.a.ID), &a}, {tx.Platform().PlatformPolicy(), &plat}} {
			side.o.profile = &storage.Profile{ID: ids.New(), Name: "shared-name", Status: storage.StatusActive, CreatedAt: now}
			if err := side.ps.InsertProfile(side.o.profile); err != nil {
				return err
			}
			pol, v, created, err := storage.WriteVersion(side.ps, "p", f.pa.ID, "a version for the test", now,
				[]*storage.Rule{{Effect: "allow", SubjectKind: "tenant", PackID: "fake", CommandPattern: "*"}},
				[]*storage.WhitelistEntry{{SubjectKind: "tenant", PackID: "fake", TargetKind: "repository", Pattern: "a/*"}})
			if err != nil || !created || v.Number != 1 {
				return fmt.Errorf("write version: %v %t %+v", err, created, v)
			}
			side.o.pol, side.o.ver = pol, v
			rules, err := side.ps.ListRules(v.ID)
			if err != nil {
				return err
			}
			wl, err := side.ps.ListWhitelist(v.ID)
			if err != nil {
				return err
			}
			side.o.rule, side.o.entry = rules[0].ID, wl[0].ID
		}
		return tx.Tenant(f.a.ID).PutCommandSetting(&storage.CommandSetting{PackID: "fake", CommandPath: "echo", Enabled: true, ChangedAt: &now})
	})
	err := db.Read(ctx, func(tx storage.Tx) error {
		b := tx.Tenant(f.b.ID)
		for name, err := range map[string]error{
			"policy":          second(b.GetPolicy()),
			"version":         second(b.GetPolicyVersion(a.ver.ID)),
			"version by num":  second(b.PolicyVersionByNumber(a.pol.ID, 1)),
			"rule":            second(b.GetRule(a.rule)),
			"entry":           second(b.GetWhitelistEntry(a.entry)),
			"profile":         second(b.GetProfile(a.profile.ID)),
			"profile by name": second(b.FindProfileByName("shared-name")),
			"setting":         second(b.GetCommandSetting("fake", "echo", "")),
			// The platform's handle does not reach a tenant's rows, nor the
			// reverse.
			"platform reads A's rule":      second(tx.Platform().PlatformPolicy().GetRule(a.rule)),
			"A reads the platform rule":    second(tx.Tenant(f.a.ID).GetRule(plat.rule)),
			"A reads the platform entry":   second(tx.Tenant(f.a.ID).GetWhitelistEntry(plat.entry)),
			"A reads the platform profile": second(tx.Tenant(f.a.ID).GetProfile(plat.profile.ID)),
		} {
			if !errors.Is(err, storage.ErrNotFound) {
				t.Errorf("%s: %v", name, err)
			}
		}
		if vs, err := b.ListPolicyVersions(a.pol.ID); err != nil || len(vs) != 0 {
			t.Errorf("B lists A's versions: %d %v", len(vs), err)
		}
		if rs, err := b.ListRules(a.ver.ID); err != nil || len(rs) != 0 {
			t.Errorf("B lists A's rules: %d %v", len(rs), err)
		}
		if ws, err := b.ListWhitelist(a.ver.ID); err != nil || len(ws) != 0 {
			t.Errorf("B lists A's whitelist: %d %v", len(ws), err)
		}
		if ps, err := b.ListProfiles(); err != nil || len(ps) != 0 {
			t.Errorf("B lists profiles: %d %v", len(ps), err)
		}
		if ss, err := b.ListCommandSettings(""); err != nil || len(ss) != 0 {
			t.Errorf("B lists settings: %d %v", len(ss), err)
		}
		if p, err := tx.Tenant(f.a.ID).GetPolicy(); err != nil || p.ID != a.pol.ID {
			t.Errorf("A's policy: %+v %v", p, err)
		}
		if p, err := tx.Platform().PlatformPolicy().GetPolicy(); err != nil || p.ID != plat.pol.ID || p.TenantID != "" {
			t.Errorf("platform policy: %+v %v", p, err)
		}
		if ps, err := tx.Platform().ListPolicies(); err != nil || len(ps) != 2 || ps[0].ID != plat.pol.ID {
			t.Errorf("all policies: %+v %v", ps, err)
		}
		if _, err := tx.Tenant("").GetPolicy(); err == nil || errors.Is(err, storage.ErrNotFound) {
			t.Errorf("a handle with no tenant read a policy: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Writes through B never land in A's policy.
	err = db.Write(ctx, func(tx storage.Tx) error {
		b := tx.Tenant(f.b.ID)
		if err := b.InsertRule(&storage.Rule{ID: ids.New(), PolicyVersionID: a.ver.ID, Position: 9, Effect: "allow", SubjectKind: "tenant", PackID: "fake", CommandPattern: "*"}); err == nil {
			t.Error("B added a rule to A's version")
		}
		if err := b.InsertWhitelistEntry(&storage.WhitelistEntry{ID: ids.New(), PolicyVersionID: a.ver.ID, Position: 9, SubjectKind: "tenant", PackID: "fake", TargetKind: "repository", Pattern: "x"}); err == nil {
			t.Error("B added an entry to A's version")
		}
		if err := b.InsertPolicyVersion(&storage.PolicyVersion{ID: ids.New(), PolicyID: a.pol.ID, Number: 2, Reason: "x", CreatedAt: now}); err == nil {
			t.Error("B added a version to A's policy")
		}
		if err := b.SetCurrentVersion(a.pol.ID, a.ver.ID); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("B moved A's pointer: %v", err)
		}
		if err := tx.Tenant(f.a.ID).SetCurrentVersion(a.pol.ID, plat.ver.ID); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("A pointed at the platform's version: %v", err)
		}
		if err := b.SetProfileStatus(a.profile.ID, storage.StatusDisabled); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("B disabled A's profile: %v", err)
		}
		if err := b.InsertProfile(&storage.Profile{ID: ids.New(), TenantID: f.a.ID, Name: "x", Status: "active", CreatedAt: now}); err == nil {
			t.Error("B wrote a profile into A")
		}
		if err := b.PutCommandSetting(&storage.CommandSetting{TenantID: f.a.ID, PackID: "fake", CommandPath: "echo"}); err == nil {
			t.Error("B wrote a setting into A")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Versions, rules and entries are never edited or deleted in place.
	r := raw(t, path)
	for _, s := range []struct{ stmt, arg string }{
		{`UPDATE rule SET command_pattern = 'x' WHERE id = ?`, a.rule},
		{`DELETE FROM rule WHERE id = ?`, a.rule},
		{`UPDATE whitelist_entry SET pattern = 'x' WHERE id = ?`, a.entry},
		{`DELETE FROM whitelist_entry WHERE id = ?`, a.entry},
		{`UPDATE policy_version SET reason = 'x' WHERE id = ?`, a.ver.ID},
		{`DELETE FROM policy_version WHERE id = ?`, a.ver.ID},
		{`DELETE FROM policy WHERE id = ?`, a.pol.ID},
		{`DELETE FROM profile WHERE id = ?`, a.profile.ID},
	} {
		if _, err := r.Exec(s.stmt, s.arg); err == nil {
			t.Errorf("allowed: %s", s.stmt)
		}
	}
}

func second[T any](_ T, err error) error { return err }
