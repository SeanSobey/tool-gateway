package sqlite

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// The write class's storage (D146 to D149, migration 0011).

// TestWritesMigration checks migration 0011 on a database as schema 10 left
// it, with whitelist entries in two policy versions and an execution: every
// entry becomes a read entry, the execution's new columns are null, the
// guard triggers are as they were and still guard the new columns, and the
// column's CHECK refuses every access but read and write.
func TestWritesMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tg.db")
	old, err := OpenUpTo(path, 10)
	if err != nil {
		t.Fatal(err)
	}
	old.Close()
	at := storage.FormatTime(time.Now().UTC())
	tenant, person, pol, ver0, ver, w0, w1, w2, exec := ids.New(), ids.New(), ids.New(), ids.New(), ids.New(), ids.New(), ids.New(), ids.New(), ids.New()
	r := rawFK(t, path)
	for _, s := range []struct {
		q    string
		args []any
	}{
		{`INSERT INTO tenant (id, kind, name, status, created_at) VALUES (?, 'team', 'team-w', 'active', ?)`, []any{tenant, at}},
		{`INSERT INTO person (id, display_name, external_id, is_platform_admin, status) VALUES (?, 'write.tester', 'uid-6001', 1, 'active')`, []any{person}},
		{`INSERT INTO pack (id, adapter_kind, title, target_kinds, content_hash, loaded_at) VALUES ('fake', 'cli', 'Fake', '["repository"]', 'h', ?)`, []any{at}},
		{`INSERT INTO environment (id, tenant_id, label, is_production, position) VALUES (?, NULL, 'dev', 0, 1)`, []any{devID}},
		{`INSERT INTO policy (id, tenant_id, name, current_version_id, created_at) VALUES (?, ?, 'tenant', NULL, ?)`, []any{pol, tenant, at}},
		{`INSERT INTO policy_version (id, policy_id, tenant_id, number, author_person_id, reason, created_at) VALUES (?, ?, ?, 1, ?, 'first', ?)`, []any{ver0, pol, tenant, person, at}},
		{`INSERT INTO whitelist_entry (id, policy_version_id, tenant_id, position, subject_kind, subject_id, pack_id, target_kind, pattern)
VALUES (?, ?, ?, 1, 'tenant', ?, 'fake', 'repository', 'old/*')`, []any{w0, ver0, tenant, tenant}},
		{`INSERT INTO policy_version (id, policy_id, tenant_id, number, author_person_id, reason, created_at) VALUES (?, ?, ?, 2, ?, 'second', ?)`, []any{ver, pol, tenant, person, at}},
		{`UPDATE policy SET current_version_id = ? WHERE id = ?`, []any{ver, pol}},
		{`INSERT INTO whitelist_entry (id, policy_version_id, tenant_id, position, subject_kind, subject_id, pack_id, target_kind, pattern, environments_listed)
VALUES (?, ?, ?, 1, 'tenant', ?, 'fake', 'repository', 'a/b', 1)`, []any{w1, ver, tenant, tenant}},
		{`INSERT INTO whitelist_entry_environment (whitelist_entry_id, tenant_id, environment_id) VALUES (?, ?, ?)`, []any{w1, tenant, devID}},
		{`INSERT INTO whitelist_entry (id, policy_version_id, tenant_id, position, subject_kind, subject_id, pack_id, target_kind, pattern)
VALUES (?, ?, ?, 2, 'tenant', ?, 'fake', 'repository', 'c/*')`, []any{w2, ver, tenant, tenant}},
		{`INSERT INTO execution (id, tenant_id, person_id, trace_id, pack_id, operation, decision, decision_source, decision_reason, status, started_at, gateway_ms)
VALUES (?, ?, ?, 't', 'fake', 'read', 'allow', 'policy', 'ok', 'ok', ?, 1)`, []any{exec, tenant, person, at}},
	} {
		if _, err := r.Exec(s.q, s.args...); err != nil {
			t.Fatalf("%s: %v", s.q, err)
		}
	}
	guards := []string{"whitelist_entry_no_update", "whitelist_entry_no_delete", "execution_no_update", "execution_no_delete"}
	triggerText := func() []string {
		t.Helper()
		var out []string
		for _, name := range guards {
			var def string
			if err := r.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'trigger' AND name = ?`, name).Scan(&def); err != nil {
				t.Fatalf("trigger %s: %v", name, err)
			}
			out = append(out, def)
		}
		return out
	}
	before := triggerText()

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if v, _ := db.SchemaVersion(ctx); v != Latest() || v < 11 {
		t.Fatalf("schema version %d", v)
	}
	if got := triggerText(); !slices.Equal(got, before) {
		t.Errorf("the guard triggers changed:\n%v\nwas\n%v", got, before)
	}
	if n := count(t, r, `SELECT COUNT(*) FROM whitelist_entry WHERE access <> 'read'`); n != 0 {
		t.Errorf("%d entries are not read entries after the migration", n)
	}
	if n := count(t, r, `SELECT COUNT(*) FROM execution WHERE result_ref IS NOT NULL OR result_url IS NOT NULL OR content IS NOT NULL`); n != 0 {
		t.Errorf("%d executions gained a result or content", n)
	}
	err = db.Read(ctx, func(tx storage.Tx) error {
		ts := tx.Tenant(tenant)
		for _, v := range []string{ver0, ver} {
			wl, err := ts.ListWhitelist(v)
			if err != nil || len(wl) == 0 {
				t.Fatalf("version %s whitelist %+v %v", v, wl, err)
			}
			for _, e := range wl {
				if e.Access != storage.AccessRead {
					t.Errorf("entry %s %s reads access %q", e.ID, e.Pattern, e.Access)
				}
			}
		}
		e, err := ts.GetWhitelistEntry(w1)
		if err != nil || e.Access != storage.AccessRead || !slices.Equal(e.EnvironmentIDs, []string{devID}) {
			t.Errorf("entry by id %+v %v", e, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// The column takes read and write only: case, other words, an empty
	// value, padding and escapes are refused by the database itself.
	// A dotless i (U+0131) upper-cases to I: a look-alike of "write".
	dotless := "wr" + string(rune(0x131)) + "te"
	for i, access := range []string{"Write", "WRITE", "rw", "", " write", "write ", "read\x00", dotless, "write\x1b"} {
		_, err := r.Exec(`INSERT INTO whitelist_entry (id, policy_version_id, tenant_id, position, subject_kind, subject_id, pack_id, target_kind, pattern, access)
VALUES (?, ?, ?, ?, 'tenant', ?, 'fake', 'repository', 'x/y', ?)`, ids.New(), ver, tenant, 10+i, tenant, access)
		if err == nil {
			t.Errorf("access %q was stored", access)
		}
	}
	if _, err := r.Exec(`INSERT INTO whitelist_entry (id, policy_version_id, tenant_id, position, subject_kind, subject_id, pack_id, target_kind, pattern, access)
VALUES (?, ?, ?, 30, 'tenant', ?, 'fake', 'repository', 'x/y', 'write')`, ids.New(), ver, tenant, tenant); err != nil {
		t.Errorf("a write entry: %v", err)
	}
	// The guards cover the new columns: an entry's access and an
	// execution's result are never changed after the insert.
	if _, err := r.Exec(`UPDATE whitelist_entry SET access = 'write' WHERE id = ?`, w2); err == nil {
		t.Error("an entry's access was changed in place")
	}
	if _, err := r.Exec(`UPDATE execution SET result_ref = 'group/project!1' WHERE id = ?`, exec); err == nil {
		t.Error("an execution's result_ref was set after the insert")
	}
	if _, err := r.Exec(`UPDATE execution SET content = '[]' WHERE id = ?`, exec); err == nil {
		t.Error("an execution's content was set after the insert")
	}
}

// TestWriteEntryAccess: WriteVersion writes each entry's access (none given
// is read), reads give it back, a hostile access writes nothing, a write
// entry is bound to its owner like every entry, an earlier version made
// current again keeps its write entries, and the D85 re-key keeps the
// access of the entries it moves.
func TestWriteEntryAccess(t *testing.T) {
	db, _ := open(t)
	f := seed(t, db)
	addListEnvs(t, db)
	now := time.Now()
	var v1, v2 *storage.PolicyVersion
	var pol *storage.Policy
	write(t, db, func(tx storage.Tx) error {
		var err error
		pol, v1, _, err = storage.WriteVersion(tx.Tenant(f.a.ID), "tenant", f.pa.ID, "writes", now, nil,
			[]*storage.WhitelistEntry{
				{SubjectKind: "tenant", PackID: "fake", TargetKind: "repository", Pattern: "a/b", Access: storage.AccessRead},
				{SubjectKind: "tenant", PackID: "fake", TargetKind: "repository", Pattern: "a/b", Access: storage.AccessWrite},
				{SubjectKind: "tenant", PackID: "fake", TargetKind: "repository", Pattern: "c/d"},
				{SubjectKind: "tenant", PackID: "fake", TargetKind: "repository", Pattern: "e/f", Access: storage.AccessWrite, EnvironmentIDs: []string{devID}},
			})
		return err
	})
	want := []string{storage.AccessRead, storage.AccessWrite, storage.AccessRead, storage.AccessWrite}
	var writeID, listedWriteID string
	read := func(tx storage.Tx) error {
		wl, err := tx.Tenant(f.a.ID).ListWhitelist(v1.ID)
		if err != nil || len(wl) != len(want) {
			t.Fatalf("whitelist %+v %v", wl, err)
		}
		for i, e := range wl {
			if e.Access != want[i] {
				t.Errorf("entry %d %s reads access %q, want %q", i+1, e.Pattern, e.Access, want[i])
			}
			one, err := tx.Tenant(f.a.ID).GetWhitelistEntry(e.ID)
			if err != nil || one.Access != want[i] {
				t.Errorf("entry %d by id %+v %v", i+1, one, err)
			}
		}
		writeID, listedWriteID = wl[1].ID, wl[3].ID
		return nil
	}
	if err := db.Read(ctx, read); err != nil {
		t.Fatal(err)
	}

	// A hostile access is refused by the database and the version is not
	// written.
	for _, access := range []string{"Write", "rw", "admin", "write\x1b", "read" + string(rune(0x202E))} {
		err := db.Write(ctx, func(tx storage.Tx) error {
			_, _, _, err := storage.WriteVersion(tx.Tenant(f.a.ID), "tenant", f.pa.ID, "hostile", now, nil,
				[]*storage.WhitelistEntry{{SubjectKind: "tenant", PackID: "fake", TargetKind: "repository", Pattern: "x/y", Access: access}})
			return err
		})
		if err == nil {
			t.Errorf("access %q was written", access)
		}
	}

	// Owner isolation: tenant b and the platform see none of tenant a's
	// write entries.
	err := db.Read(ctx, func(tx storage.Tx) error {
		for name, ps := range map[string]storage.PolicyStore{"tenant b": tx.Tenant(f.b.ID), "platform": tx.Platform().PlatformPolicy()} {
			if e, err := ps.GetWhitelistEntry(writeID); !errors.Is(err, storage.ErrNotFound) {
				t.Errorf("%s reads tenant a's write entry: %+v %v", name, e, err)
			}
			if wl, err := ps.ListWhitelist(v1.ID); err != nil || len(wl) != 0 {
				t.Errorf("%s lists tenant a's whitelist: %+v %v", name, wl, err)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// A later version without the write entries, then the first made
	// current again (rollback): its write entries are back as they were.
	write(t, db, func(tx storage.Tx) error {
		var err error
		_, v2, _, err = storage.WriteVersion(tx.Tenant(f.a.ID), "tenant", f.pa.ID, "reads only", now, nil,
			[]*storage.WhitelistEntry{{SubjectKind: "tenant", PackID: "fake", TargetKind: "repository", Pattern: "a/b"}})
		return err
	})
	write(t, db, func(tx storage.Tx) error {
		set, err := storage.CurrentSet(tx.Tenant(f.a.ID))
		if err != nil || set.Version.ID != v2.ID || len(set.Whitelist) != 1 || set.Whitelist[0].Access != storage.AccessRead {
			t.Errorf("version 2 %+v %v", set, err)
		}
		return tx.Tenant(f.a.ID).SetCurrentVersion(pol.ID, v1.ID)
	})
	err = db.Read(ctx, func(tx storage.Tx) error {
		set, err := storage.CurrentSet(tx.Tenant(f.a.ID))
		if err != nil || set.Version.ID != v1.ID || len(set.Whitelist) != len(want) {
			t.Fatalf("after the rollback %+v %v", set, err)
		}
		for i, e := range set.Whitelist {
			if e.Access != want[i] {
				t.Errorf("after the rollback entry %d reads access %q, want %q", i+1, e.Access, want[i])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// The re-key (D85) moves the listed write entry's environment and keeps
	// its access.
	write(t, db, func(tx storage.Tx) error {
		return tx.Platform().RekeyEnvironments(map[string]string{devID: "n3wn3wn3w0"})
	})
	err = db.Read(ctx, func(tx storage.Tx) error {
		e, err := tx.Tenant(f.a.ID).GetWhitelistEntry(listedWriteID)
		if err != nil || e.Access != storage.AccessWrite || !slices.Equal(e.EnvironmentIDs, []string{"n3wn3wn3w0"}) {
			t.Errorf("after the re-key %+v %v", e, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestExecutionResultColumns: an execution's result_ref,
// result_url and content are written with the row and read back; a row
// with none stores nulls. LastPlatformAudit finds the newest platform event
// of an action and ErrNotFound when there is none.
func TestExecutionResultColumns(t *testing.T) {
	db, _ := open(t)
	f := seed(t, db)
	now := time.Now()
	content := []storage.ContentValue{{Flag: "--description", Bytes: 12, SHA256: "sha256:" + "ab12"}}
	made := &storage.Execution{ID: ids.New(), PersonID: f.pa.ID, TraceID: "t", PackID: "fake", Decision: "allow", DecisionSource: "policy",
		DecisionReason: "ok", Status: "ok", StartedAt: now, Operation: "write", Arguments: []string{"mr", "create", "--description", "[content: 12 bytes]"},
		ResultRef: "group/project!42", ResultURL: "https://gitlab.example.test/group/project/-/merge_requests/42", Content: content}
	plain := &storage.Execution{ID: ids.New(), PersonID: f.pa.ID, TraceID: "t", PackID: "fake", Decision: "allow", DecisionSource: "policy",
		DecisionReason: "ok", Status: "ok", StartedAt: now}
	write(t, db, func(tx storage.Tx) error {
		ts := tx.Tenant(f.a.ID)
		if err := ts.InsertExecution(made); err != nil {
			return err
		}
		return ts.InsertExecution(plain)
	})
	err := db.Read(ctx, func(tx storage.Tx) error {
		ts := tx.Tenant(f.a.ID)
		got, err := ts.GetExecution(made.ID)
		if err != nil {
			return err
		}
		if got.ResultRef != made.ResultRef || got.ResultURL != made.ResultURL || !slices.Equal(got.Content, content) {
			t.Errorf("a write's row reads as %+v", got)
		}
		got, err = ts.GetExecution(plain.ID)
		if err != nil {
			return err
		}
		if got.ResultRef != "" || got.ResultURL != "" || got.Content != nil {
			t.Errorf("a plain row reads as %+v", got)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	err = db.Read(ctx, func(tx storage.Tx) error {
		if _, err := tx.Platform().LastPlatformAudit("config.writes"); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("no event: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, after := range []string{`{"enabled":["a"]}`, `{"enabled":["b"]}`} {
		write(t, db, func(tx storage.Tx) error {
			return tx.Platform().AppendAudit(&storage.AuditEvent{ID: ids.New(), ActorPersonID: f.pa.ID, Action: "config.writes",
				ObjectKind: "config", ObjectID: "writes", After: []byte(after), Reason: "test", At: now})
		})
	}
	// A tenant's event of the same action is not the platform's.
	write(t, db, func(tx storage.Tx) error {
		return tx.Tenant(f.a.ID).AppendAudit(&storage.AuditEvent{ID: ids.New(), ActorPersonID: f.pa.ID, Action: "config.writes",
			ObjectKind: "config", ObjectID: "writes", After: []byte(`{"enabled":["c"]}`), Reason: "test", At: now})
	})
	err = db.Read(ctx, func(tx storage.Tx) error {
		e, err := tx.Platform().LastPlatformAudit("config.writes")
		if err != nil || string(e.After) != `{"enabled":["b"]}` || e.TenantID != "" {
			t.Errorf("the last event %+v %v", e, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
