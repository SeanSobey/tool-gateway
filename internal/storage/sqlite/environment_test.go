package sqlite

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// TestEnvironmentMigration checks migration 0008 (D81 to D83) on a
// database as schema 7 left it, holding the four environments a core made
// at first start (written in another order, and one more), a connection, a
// rule and a whitelist entry naming them: every id is kept and every row
// still names its environment; name becomes the label; every environment
// is active; positions follow dev, sit, uat, prod, then the others by name.
func TestEnvironmentMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tg.db")
	old, err := OpenUpTo(path, 7)
	if err != nil {
		t.Fatal(err)
	}
	old.Close()
	at := storage.FormatTime(time.Now().UTC())
	envs := map[string]string{"prod": ids.New(), "uat": ids.New(), "qa": ids.New(), "dev": ids.New(), "sit": ids.New()}
	tenant, person, cred, conn := ids.New(), ids.New(), ids.New(), ids.New()
	pol, ver, rule, entry := ids.New(), ids.New(), ids.New(), ids.New()
	r7, err := sql.Open("sqlite", path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	stmts := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO tenant (id, kind, name, status, created_at) VALUES (?, 'individual', 'old.tester', 'active', ?)`, []any{tenant, at}},
		{`INSERT INTO person (id, display_name, external_id, is_platform_admin, status, default_tenant_id) VALUES (?, 'old.tester', 'uid-3001', 1, 'active', ?)`, []any{person, tenant}},
		{`INSERT INTO pack (id, adapter_kind, title, target_kinds, content_hash, loaded_at) VALUES ('fake', 'cli', 'Fake', '[]', 'h', ?)`, []any{at}},
		{`INSERT INTO credential_ref (id, tenant_id, provider, locator) VALUES (?, ?, 'host', 'host')`, []any{cred, tenant}},
	}
	for _, name := range []string{"prod", "uat", "qa", "dev", "sit"} {
		stmts = append(stmts, struct {
			q    string
			args []any
		}{`INSERT INTO environment (id, tenant_id, name, is_production) VALUES (?, NULL, ?, ?)`, []any{envs[name], name, name == "prod"}})
	}
	stmts = append(stmts, []struct {
		q    string
		args []any
	}{
		{`INSERT INTO connection (id, tenant_id, pack_id, environment_id, name, upstream_url, credential_ref_id, settings, status, last_health_status, created_at)
VALUES (?, ?, 'fake', ?, 'fake-uat', 'uat.example.test', ?, '{}', 'active', 'not_checked', ?)`, []any{conn, tenant, envs["uat"], cred, at}},
		{`INSERT INTO policy (id, tenant_id, name, current_version_id, created_at) VALUES (?, ?, 'tenant', NULL, ?)`, []any{pol, tenant, at}},
		{`INSERT INTO policy_version (id, policy_id, tenant_id, number, author_person_id, reason, created_at) VALUES (?, ?, ?, 1, ?, 'old rules', ?)`, []any{ver, pol, tenant, person, at}},
		{`UPDATE policy SET current_version_id = ? WHERE id = ?`, []any{ver, pol}},
		{`INSERT INTO rule (id, policy_version_id, tenant_id, position, effect, subject_kind, subject_id, pack_id, command_pattern, environment_id)
VALUES (?, ?, ?, 1, 'allow', 'tenant', ?, 'fake', '*', ?)`, []any{rule, ver, tenant, tenant, envs["prod"]}},
		{`INSERT INTO whitelist_entry (id, policy_version_id, tenant_id, position, subject_kind, subject_id, pack_id, target_kind, pattern, environment_id)
VALUES (?, ?, ?, 1, 'tenant', ?, 'fake', 'repository', 'a/*', ?)`, []any{entry, ver, tenant, tenant, envs["dev"]}},
	}...)
	for _, s := range stmts {
		if _, err := r7.Exec(s.q, s.args...); err != nil {
			r7.Close()
			t.Fatalf("%s: %v", s.q, err)
		}
	}
	r7.Close()

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if v, _ := db.SchemaVersion(ctx); v != Latest() || v < 8 {
		t.Fatalf("schema version %d", v)
	}
	want := map[string]int{"dev": 1, "sit": 2, "uat": 3, "prod": 4, "qa": 5}
	err = db.Read(ctx, func(tx storage.Tx) error {
		p := tx.Platform()
		all, err := p.PlatformEnvironments()
		if err != nil {
			return err
		}
		if len(all) != 5 {
			t.Fatalf("%d environments after the migration", len(all))
		}
		for i, e := range all {
			if e.ID != envs[e.Label] || e.Position != want[e.Label] || e.Position != i+1 || e.Status != storage.EnvironmentActive ||
				e.RetiredAt != nil || e.Description != "" || e.IsProduction != (e.Label == "prod") || e.TenantID != "" {
				t.Errorf("environment %d after the migration: %+v", i, e)
			}
		}
		ts := tx.Tenant(tenant)
		c, err := ts.GetConnection(conn)
		if err != nil || c.EnvironmentID != envs["uat"] {
			t.Errorf("connection %+v %v", c, err)
		}
		rules, err := ts.ListRules(ver)
		if err != nil || len(rules) != 1 || !slices.Equal(rules[0].EnvironmentIDs, []string{envs["prod"]}) {
			t.Errorf("rules %+v %v", rules, err)
		}
		wl, err := ts.ListWhitelist(ver)
		if err != nil || len(wl) != 1 || !slices.Equal(wl[0].EnvironmentIDs, []string{envs["dev"]}) {
			t.Errorf("whitelist %+v %v", wl, err)
		}
		active, err := ts.Environments()
		if err != nil || len(active) != 5 {
			t.Errorf("tenant environments %d %v", len(active), err)
		}
		// What uses each: the uat connection, the prod rule, the dev entry.
		for name, kinds := range map[string][4]int{"uat": {1, 0, 0, 0}, "prod": {0, 1, 0, 0}, "dev": {0, 0, 1, 0}, "sit": {}, "qa": {}} {
			u, err := p.EnvironmentUse(envs[name], time.Now())
			if err != nil {
				return err
			}
			if got := [4]int{u.Connections, u.Rules, u.WhitelistEntries, u.Scopes}; got != kinds {
				t.Errorf("%s in use: %v, want %v (%+v)", name, got, kinds, u)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestEnvironmentRows checks the environment table's own rules: a label is
// unique among active environments (ASCII case aside), a retired one's
// label may be used again, an environment is never deleted, and an update
// changes everything but the id.
func TestEnvironmentRows(t *testing.T) {
	db, path := open(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	uat := &storage.Environment{ID: "u4t0000000", Label: "UAT", Position: 1}
	err := db.Write(ctx, func(tx storage.Tx) error {
		p := tx.Platform()
		if err := p.InsertEnvironment(uat); err != nil {
			return err
		}
		if err := p.InsertEnvironment(&storage.Environment{ID: "u4t0000001", Label: "uat", Position: 2}); !errors.Is(err, storage.ErrConflict) {
			t.Errorf("a second active uat: %v", err)
		}
		uat.Status, uat.RetiredAt, uat.Description = storage.EnvironmentRetired, &now, "old"
		if err := p.UpdateEnvironment(uat); err != nil {
			return err
		}
		if err := p.InsertEnvironment(&storage.Environment{ID: "u4t0000002", Label: "uat", Position: 2}); err != nil {
			t.Errorf("the label of a retired environment: %v", err)
		}
		if err := p.UpdateEnvironment(&storage.Environment{ID: "nothere000", Label: "x", Status: storage.EnvironmentActive}); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("update of a missing row: %v", err)
		}
		got, err := p.GetEnvironment(uat.ID)
		if err != nil || got.Status != storage.EnvironmentRetired || got.RetiredAt == nil || !got.RetiredAt.Equal(now) || got.Description != "old" {
			t.Errorf("retired row %+v %v", got, err)
		}
		all, err := p.PlatformEnvironments()
		if err != nil || len(all) != 2 || all[0].ID != "u4t0000002" || all[1].ID != uat.ID {
			t.Errorf("active first: %+v %v", all, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw(t, path).Exec(`DELETE FROM environment WHERE id = ?`, uat.ID); err == nil {
		t.Error("an environment was deleted")
	}
	if _, err := raw(t, path).Exec(`UPDATE environment SET status = 'gone' WHERE id = ?`, uat.ID); err == nil {
		t.Error("a status outside active and retired was written")
	}
}

// TestRekeyEnvironments checks the one re-key of environment ids (D85):
// every row naming the old id names the new one, the guard triggers are back
// with the very definitions they had, they guard again, and a re-key that
// fails leaves everything, the triggers included, as it was.
func TestRekeyEnvironments(t *testing.T) {
	db, path := open(t)
	at := storage.FormatTime(time.Now().UTC())
	old := ids.New() // a sortable id, as before D85
	tenant, person, cred, conn, pol, ver, rule, entry, sess, scope, exec := ids.New(), ids.New(), ids.New(), ids.New(), ids.New(), ids.New(), ids.New(), ids.New(), ids.New(), ids.New(), ids.New()
	r := raw(t, path)
	if _, err := r.Exec(`PRAGMA foreign_keys = ON`); err != nil {
		t.Fatal(err)
	}
	for _, s := range []struct {
		q    string
		args []any
	}{
		{`INSERT INTO tenant (id, kind, name, status, created_at) VALUES (?, 'team', 'team-r', 'active', ?)`, []any{tenant, at}},
		{`INSERT INTO person (id, display_name, external_id, is_platform_admin, status) VALUES (?, 'rekey.tester', 'uid-4001', 0, 'active')`, []any{person}},
		{`INSERT INTO pack (id, adapter_kind, title, target_kinds, content_hash, loaded_at) VALUES ('fake', 'cli', 'Fake', '[]', 'h', ?)`, []any{at}},
		{`INSERT INTO credential_ref (id, tenant_id, provider, locator) VALUES (?, ?, 'host', 'host')`, []any{cred, tenant}},
		{`INSERT INTO environment (id, tenant_id, label, is_production, position) VALUES (?, NULL, 'uat', 0, 1)`, []any{old}},
		{`INSERT INTO connection (id, tenant_id, pack_id, environment_id, name, upstream_url, credential_ref_id, settings, status, last_health_status, created_at)
VALUES (?, ?, 'fake', ?, 'fake-uat', 'uat.example.test', ?, '{}', 'active', 'not_checked', ?)`, []any{conn, tenant, old, cred, at}},
		{`INSERT INTO policy (id, tenant_id, name, current_version_id, created_at) VALUES (?, ?, 'tenant', NULL, ?)`, []any{pol, tenant, at}},
		{`INSERT INTO policy_version (id, policy_id, tenant_id, number, author_person_id, reason, created_at) VALUES (?, ?, ?, 1, ?, 'rules', ?)`, []any{ver, pol, tenant, person, at}},
		{`INSERT INTO rule (id, policy_version_id, tenant_id, position, effect, subject_kind, subject_id, pack_id, command_pattern, environment_id)
VALUES (?, ?, ?, 1, 'allow', 'tenant', ?, 'fake', '*', ?)`, []any{rule, ver, tenant, tenant, old}},
		{`INSERT INTO whitelist_entry (id, policy_version_id, tenant_id, position, subject_kind, subject_id, pack_id, target_kind, pattern, environment_id)
VALUES (?, ?, ?, 1, 'tenant', ?, 'fake', 'repository', 'a/*', ?)`, []any{entry, ver, tenant, tenant, old}},
		{`INSERT INTO session (id, tenant_id, person_id, client_kind, started_at) VALUES (?, ?, ?, 'other', ?)`, []any{sess, tenant, person, at}},
		{`INSERT INTO scope (id, tenant_id, session_id, person_id, allowed_commands, allowed_targets, environment_id, max_calls, token_hash, created_at, expires_at)
VALUES (?, ?, ?, ?, '[]', '[]', ?, 5, 'h-rekey', ?, ?)`, []any{scope, tenant, sess, person, old, at, at}},
		{`INSERT INTO execution (id, tenant_id, person_id, trace_id, pack_id, environment_id, decision, decision_source, decision_reason, status, started_at, gateway_ms)
VALUES (?, ?, ?, 't', 'fake', ?, 'allow', 'policy', 'ok', 'ok', ?, 1)`, []any{exec, tenant, person, old, at}},
		// Migration 0010: the environment lists and a switch row for the
		// environment, beside the every-environment row (which keeps null).
		{`INSERT INTO rule_environment (rule_id, tenant_id, environment_id) VALUES (?, ?, ?)`, []any{rule, tenant, old}},
		{`INSERT INTO whitelist_entry_environment (whitelist_entry_id, tenant_id, environment_id) VALUES (?, ?, ?)`, []any{entry, tenant, old}},
		{`INSERT INTO scope_environment (scope_id, tenant_id, environment_id) VALUES (?, ?, ?)`, []any{scope, tenant, old}},
		{`INSERT INTO command_setting (tenant_id, pack_id, command_path, environment_id, enabled) VALUES (?, 'fake', 'echo', ?, 1)`, []any{tenant, old}},
		{`INSERT INTO command_setting (tenant_id, pack_id, command_path, environment_id, enabled) VALUES (?, 'fake', 'echo', NULL, 0)`, []any{tenant}},
	} {
		if _, err := r.Exec(s.q, s.args...); err != nil {
			t.Fatalf("%s: %v", s.q, err)
		}
	}
	triggers := func() map[string]string {
		t.Helper()
		out := map[string]string{}
		for _, name := range rekeyGuards {
			var def string
			if err := r.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'trigger' AND name = ?`, name).Scan(&def); err != nil {
				t.Fatalf("trigger %s: %v", name, err)
			}
			out[name] = def
		}
		return out
	}
	before := triggers()
	names := func() map[string]string {
		t.Helper()
		out := map[string]string{}
		for _, table := range append([]string{"environment"}, rekeyTables...) {
			col := "environment_id"
			if table == "environment" {
				col = "id"
			}
			var v string
			if err := r.QueryRow(`SELECT ` + col + ` FROM ` + table + ` WHERE ` + col + ` IS NOT NULL`).Scan(&v); err != nil {
				t.Fatalf("%s: %v", table, err)
			}
			out[table] = v
		}
		return out
	}
	for _, want := range []string{"rule_environment", "whitelist_entry_environment", "scope_environment", "command_setting"} {
		if !slices.Contains(rekeyTables, want) {
			t.Errorf("rekeyTables leaves out %s", want)
		}
	}
	for _, want := range []string{"rule_environment_no_update", "whitelist_entry_environment_no_update", "scope_environment_no_update"} {
		if !slices.Contains(rekeyGuards, want) {
			t.Errorf("rekeyGuards leaves out %s", want)
		}
	}

	// A re-key that fails (no such environment) changes nothing.
	err := db.Write(ctx, func(tx storage.Tx) error {
		return tx.Platform().RekeyEnvironments(map[string]string{old: "n3wn3wn3w0", "missing": "n3wn3wn3w1"})
	})
	if err == nil {
		t.Fatal("a re-key of a missing environment went through")
	}
	for table, v := range names() {
		if v != old {
			t.Errorf("after a failed re-key, %s names %s", table, v)
		}
	}
	if got := triggers(); fmt.Sprint(got) != fmt.Sprint(before) {
		t.Errorf("after a failed re-key the triggers are %v", got)
	}

	if err := db.Write(ctx, func(tx storage.Tx) error {
		return tx.Platform().RekeyEnvironments(map[string]string{old: "n3wn3wn3w0"})
	}); err != nil {
		t.Fatal(err)
	}
	for table, v := range names() {
		if v != "n3wn3wn3w0" {
			t.Errorf("%s still names %s", table, v)
		}
	}
	if got := triggers(); fmt.Sprint(got) != fmt.Sprint(before) {
		t.Errorf("the triggers changed:\n%v\nwas\n%v", got, before)
	}
	var general sql.NullString
	if err := r.QueryRow(`SELECT environment_id FROM command_setting WHERE enabled = 0`).Scan(&general); err != nil || general.Valid {
		t.Errorf("the every-environment switch row names %v (%v)", general, err)
	}
	for table, q := range map[string]string{
		"execution":                   `UPDATE execution SET status = 'x' WHERE id = ?`,
		"rule":                        `UPDATE rule SET command_pattern = 'x' WHERE id = ?`,
		"whitelist_entry":             `UPDATE whitelist_entry SET pattern = 'x' WHERE id = ?`,
		"scope":                       `UPDATE scope SET environment_id = NULL WHERE id = ?`,
		"rule_environment":            `UPDATE rule_environment SET environment_id = environment_id WHERE rule_id = ?`,
		"whitelist_entry_environment": `UPDATE whitelist_entry_environment SET environment_id = environment_id WHERE whitelist_entry_id = ?`,
		"scope_environment":           `UPDATE scope_environment SET environment_id = environment_id WHERE scope_id = ?`,
	} {
		id := map[string]string{"execution": exec, "rule": rule, "whitelist_entry": entry, "scope": scope,
			"rule_environment": rule, "whitelist_entry_environment": entry, "scope_environment": scope}[table]
		if _, err := r.Exec(q, id); err == nil {
			t.Errorf("%s is no longer guarded", table)
		}
	}
	rows, err := r.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var tbl, parent string
		var rowid, fk any
		_ = rows.Scan(&tbl, &rowid, &parent, &fk)
		t.Errorf("foreign key broken: %s row %v -> %s", tbl, rowid, parent)
	}
}

// TestOnlyRekeyDropsGuards: no code but RekeyEnvironments (rekey.go) drops
// a trigger: the append-only and never-changed guards, those of the
// environment lists of migration 0010 included, are lifted for the one
// re-key of D85 only. (0010 rebuilds command_setting with DROP TABLE, which
// had no trigger to lift.)
func TestOnlyRekeyDropsGuards(t *testing.T) {
	root := filepath.Join("..", "..")
	found := 0
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, ".sql") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if strings.Contains(strings.ToUpper(string(data)), "DROP TRIGGER") {
			if filepath.ToSlash(p) != "../../storage/sqlite/rekey.go" {
				t.Errorf("%s drops a trigger", p)
			}
			found++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if found != 1 {
		t.Errorf("found DROP TRIGGER in %d files, want rekey.go alone", found)
	}
}
