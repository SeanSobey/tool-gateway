package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/storage/sqlite"
)

// TestEnvironmentRekeyOnUpgrade (D85): a core started on a database from
// before short environment ids (schema 7: sortable ids, with connections,
// rules in two policy versions, whitelist entries, a scope and executions
// naming them) gives every environment the id derived from its old one and
// moves every reference with it, in one transaction: labels unchanged, one
// environment.rekey event per environment, the audit chain verifies, no
// foreign key broken, the guard triggers back as the migrations wrote them;
// a restart changes nothing; the old id no longer resolves, the new one does.
func TestEnvironmentRekeyOnUpgrade(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	packs := filepath.Join(dir, "packs")
	if err := fakebackend.WritePack(packs, fakebackend.PackOptions{HasEnvironments: true}); err != nil {
		t.Fatal(err)
	}
	if err := fakebackend.WriteConfig(dir, packs); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dir, state.DBFile)
	old, err := sqlite.OpenUpTo(dbPath, 7)
	if err != nil {
		t.Fatal(err)
	}
	old.Close()
	at := storage.FormatTime(time.Now().UTC())
	envs := map[string]string{"dev": ids.New(), "sit": ids.New(), "uat": ids.New(), "prod": ids.New()}
	tenant, person, cred, conn, pol, v1, v2, sess, scope := ids.New(), ids.New(), ids.New(), ids.New(), ids.New(), ids.New(), ids.New(), ids.New(), ids.New()
	execs := []string{ids.New(), ids.New()}
	raw, err := sql.Open("sqlite", dbPath+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	stmts := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO tenant (id, kind, name, status, created_at) VALUES (?, 'individual', ?, 'active', ?)`, []any{tenant, alex.DisplayName, at}},
		{`INSERT INTO person (id, display_name, external_id, is_platform_admin, status, default_tenant_id) VALUES (?, ?, ?, 1, 'active', ?)`,
			[]any{person, alex.DisplayName, alex.ExternalID, tenant}},
		{`INSERT INTO membership (person_id, tenant_id, role, since) VALUES (?, ?, 'admin', ?)`, []any{person, tenant, at}},
		{`INSERT INTO pack (id, adapter_kind, title, target_kinds, content_hash, loaded_at) VALUES ('fake', 'cli', 'Fake', '[]', 'h', ?)`, []any{at}},
		{`INSERT INTO credential_ref (id, tenant_id, provider, locator) VALUES (?, ?, 'host', 'host')`, []any{cred, tenant}},
	}
	add := func(q string, args ...any) {
		stmts = append(stmts, struct {
			q    string
			args []any
		}{q, args})
	}
	for _, name := range []string{"dev", "sit", "uat", "prod"} {
		add(`INSERT INTO environment (id, name, is_production) VALUES (?, ?, ?)`, envs[name], name, name == "prod")
	}
	add(`INSERT INTO connection (id, tenant_id, pack_id, environment_id, name, upstream_url, credential_ref_id, settings, status, last_health_status, created_at)
VALUES (?, ?, 'fake', ?, 'fake-uat', 'uat.example.test', ?, '{}', 'active', 'not_checked', ?)`, conn, tenant, envs["uat"], cred, at)
	add(`INSERT INTO policy (id, tenant_id, name, current_version_id, created_at) VALUES (?, ?, 'tenant', NULL, ?)`, pol, tenant, at)
	add(`INSERT INTO policy_version (id, policy_id, tenant_id, number, author_person_id, reason, created_at) VALUES (?, ?, ?, 1, ?, 'first', ?)`, v1, pol, tenant, person, at)
	add(`INSERT INTO policy_version (id, policy_id, tenant_id, number, author_person_id, reason, created_at) VALUES (?, ?, ?, 2, ?, 'second', ?)`, v2, pol, tenant, person, at)
	add(`UPDATE policy SET current_version_id = ? WHERE id = ?`, v2, pol)
	add(`INSERT INTO rule (id, policy_version_id, tenant_id, position, effect, subject_kind, subject_id, pack_id, command_pattern, environment_id)
VALUES (?, ?, ?, 1, 'allow', 'tenant', ?, 'fake', 'show', ?)`, ids.New(), v1, tenant, tenant, envs["dev"])
	add(`INSERT INTO rule (id, policy_version_id, tenant_id, position, effect, subject_kind, subject_id, pack_id, command_pattern, environment_id)
VALUES (?, ?, ?, 1, 'allow', 'tenant', ?, 'fake', 'echo', ?)`, ids.New(), v2, tenant, tenant, envs["uat"])
	add(`INSERT INTO rule (id, policy_version_id, tenant_id, position, effect, subject_kind, subject_id, pack_id, command_pattern, environment_id)
VALUES (?, ?, ?, 2, 'deny', 'tenant', ?, 'fake', 'push', ?)`, ids.New(), v2, tenant, tenant, envs["prod"])
	add(`INSERT INTO whitelist_entry (id, policy_version_id, tenant_id, position, subject_kind, subject_id, pack_id, target_kind, pattern, environment_id)
VALUES (?, ?, ?, 1, 'tenant', ?, 'fake', 'repository', 'a/*', ?)`, ids.New(), v1, tenant, tenant, envs["dev"])
	add(`INSERT INTO whitelist_entry (id, policy_version_id, tenant_id, position, subject_kind, subject_id, pack_id, target_kind, pattern, environment_id)
VALUES (?, ?, ?, 1, 'tenant', ?, 'fake', 'repository', 'a/b', ?)`, ids.New(), v2, tenant, tenant, envs["uat"])
	add(`INSERT INTO session (id, tenant_id, person_id, client_kind, started_at) VALUES (?, ?, ?, 'other', ?)`, sess, tenant, person, at)
	add(`INSERT INTO scope (id, tenant_id, session_id, person_id, allowed_commands, allowed_targets, environment_id, max_calls, token_hash, created_at, expires_at)
VALUES (?, ?, ?, ?, '[]', '[]', ?, 5, 'h-upgrade', ?, ?)`, scope, tenant, sess, person, envs["sit"], at, at)
	add(`INSERT INTO execution (id, tenant_id, person_id, trace_id, pack_id, environment_id, decision, decision_source, decision_reason, status, started_at, gateway_ms)
VALUES (?, ?, ?, 't1', 'fake', ?, 'allow', 'policy', 'ok', 'ok', ?, 1)`, execs[0], tenant, person, envs["uat"], at)
	add(`INSERT INTO execution (id, tenant_id, person_id, trace_id, pack_id, environment_id, decision, decision_source, decision_reason, status, started_at, gateway_ms)
VALUES (?, ?, ?, 't2', 'fake', ?, 'deny', 'policy', 'no', 'not_run', ?, 1)`, execs[1], tenant, person, envs["prod"], at)
	for _, s := range stmts {
		if _, err := raw.Exec(s.q, s.args...); err != nil {
			raw.Close()
			t.Fatalf("%s: %v", s.q, err)
		}
	}
	raw.Close()

	// The guard triggers as the migrations write them, from a fresh file.
	freshPath := filepath.Join(t.TempDir(), "fresh.db")
	fresh, err := sqlite.Open(freshPath)
	if err != nil {
		t.Fatal(err)
	}
	fresh.Close()
	triggerDefs := func(path string) map[string]string {
		t.Helper()
		r, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		out := map[string]string{}
		for _, name := range []string{"execution_no_update", "rule_no_update", "whitelist_entry_no_update", "scope_fixed"} {
			var def string
			if err := r.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'trigger' AND name = ?`, name).Scan(&def); err != nil {
				t.Fatalf("trigger %s: %v", name, err)
			}
			out[name] = def
		}
		return out
	}
	freshDefs := triggerDefs(freshPath)

	e := &env{t: t, dir: dir, packs: packs, noEnvironments: true}
	e.start(nil)
	e.tenant = tenant
	if e.core.LocalPerson().ID != person {
		t.Fatalf("a new person was created: %s", e.core.LocalPerson().ID)
	}

	newID := map[string]string{}
	for name, id := range envs {
		newID[name] = policy.DerivedEnvironmentID(id)
	}
	check := func(when string) {
		t.Helper()
		got := e.environments(alex, "")
		if len(got) != 4 {
			t.Fatalf("%s: environments %+v", when, got)
		}
		for _, v := range got {
			if v.ID != newID[v.Label] || !policy.IsEnvironmentID(v.ID) {
				t.Errorf("%s: environment %s has id %s, want %s", when, v.Label, v.ID, newID[v.Label])
			}
		}
		r, err := sql.Open("sqlite", dbPath+"?_pragma=query_only(1)")
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		for _, c := range []struct{ q, want string }{
			{`SELECT environment_id FROM connection WHERE id = '` + conn + `'`, newID["uat"]},
			{`SELECT environment_id FROM execution WHERE id = '` + execs[0] + `'`, newID["uat"]},
			{`SELECT environment_id FROM execution WHERE id = '` + execs[1] + `'`, newID["prod"]},
			{`SELECT environment_id FROM rule WHERE policy_version_id = '` + v1 + `'`, newID["dev"]},
			{`SELECT environment_id FROM rule WHERE policy_version_id = '` + v2 + `' AND position = 1`, newID["uat"]},
			{`SELECT environment_id FROM rule WHERE policy_version_id = '` + v2 + `' AND position = 2`, newID["prod"]},
			{`SELECT environment_id FROM whitelist_entry WHERE policy_version_id = '` + v1 + `'`, newID["dev"]},
			{`SELECT environment_id FROM whitelist_entry WHERE policy_version_id = '` + v2 + `'`, newID["uat"]},
			{`SELECT environment_id FROM scope WHERE id = '` + scope + `'`, newID["sit"]},
			// The lists migration 0010 copied from those columns move too.
			{`SELECT j.environment_id FROM rule_environment j JOIN rule r ON r.id = j.rule_id WHERE r.policy_version_id = '` + v1 + `'`, newID["dev"]},
			{`SELECT j.environment_id FROM rule_environment j JOIN rule r ON r.id = j.rule_id WHERE r.policy_version_id = '` + v2 + `' AND r.position = 2`, newID["prod"]},
			{`SELECT j.environment_id FROM whitelist_entry_environment j JOIN whitelist_entry w ON w.id = j.whitelist_entry_id WHERE w.policy_version_id = '` + v2 + `'`, newID["uat"]},
			{`SELECT environment_id FROM scope_environment WHERE scope_id = '` + scope + `'`, newID["sit"]},
		} {
			var got string
			if err := r.QueryRow(c.q).Scan(&got); err != nil || got != c.want {
				t.Errorf("%s: %s: %q %v, want %q", when, c.q, got, err, c.want)
			}
		}
		rows, err := r.Query(`PRAGMA foreign_key_check`)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var tbl, parent string
			var rowid, fk any
			_ = rows.Scan(&tbl, &rowid, &parent, &fk)
			t.Errorf("%s: foreign key broken: %s row %v -> %s", when, tbl, rowid, parent)
		}
		rows.Close()
		rekeys := e.platformAudit(storage.ActionEnvironmentRekey)
		if len(rekeys) != 4 {
			t.Fatalf("%s: %d environment.rekey events", when, len(rekeys))
		}
		for _, ev := range rekeys {
			var before, after map[string]string
			_ = json.Unmarshal(ev.Before, &before)
			_ = json.Unmarshal(ev.After, &after)
			label := after["label"]
			if before["id"] != envs[label] || after["id"] != newID[label] || ev.ObjectID != newID[label] || after["id_source"] != "derived" ||
				ev.Reason != "short environment ids (D85)" || ev.ActorPersonID != person {
				t.Errorf("%s: rekey event %+v %s %s", when, ev, ev.Before, ev.After)
			}
		}
		e.verifyAudit()
	}
	check("after the upgrade")
	if got := triggerDefs(dbPath); len(got) != 4 || strings.Join(sortedValues(got), "\n") != strings.Join(sortedValues(freshDefs), "\n") {
		t.Errorf("the guard triggers are not the migrations':\n%v\nwant\n%v", got, freshDefs)
	}

	// The old id resolves no more; the new one does; the label still does.
	e.apiCode(alex, 422, "unknown_environment", "GET", "/me/catalog?environment="+envs["uat"], nil)
	e.apiOK(alex, 200, "GET", "/me/catalog?environment="+newID["uat"], nil)
	e.apiOK(alex, 200, "GET", "/me/catalog?environment=uat", nil)

	// A second start re-keys nothing.
	e.stopCore()
	e.start(nil)
	check("after a restart")
	if !strings.Contains(e.logs.String(), "gave 4 environment(s) short ids") {
		t.Errorf("the first start did not say what it did:\n%s", e.logs.String())
	}
	if n := strings.Count(e.logs.String(), "short ids (D85)"); n != 1 {
		t.Errorf("%d re-key notices across two starts", n)
	}
}

func sortedValues(m map[string]string) []string {
	var out []string
	for _, k := range []string{"execution_no_update", "rule_no_update", "whitelist_entry_no_update", "scope_fixed"} {
		out = append(out, m[k])
	}
	return out
}

// TestEnvironmentRekeyCollision: when the derived id is already an
// environment's label, a random one is drawn and the event says so.
func TestEnvironmentRekeyCollision(t *testing.T) {
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "tg.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	oldID := ids.New()
	clash := policy.DerivedEnvironmentID(oldID)
	err = db.Write(context.Background(), func(tx storage.Tx) error {
		p := tx.Platform()
		if err := p.InsertEnvironment(&storage.Environment{ID: oldID, Label: "uat", Position: 1}); err != nil {
			return err
		}
		return p.InsertEnvironment(&storage.Environment{ID: "abcdefghij", Label: strings.ToUpper(clash), Position: 2})
	})
	if err != nil {
		t.Fatal(err)
	}
	old := rekeyRandom
	t.Cleanup(func() { rekeyRandom = old })
	rekeyRandom = func() (string, error) { return "r4nd0m0000", nil }
	if n, err := RekeyEnvironments(context.Background(), db, "", time.Now()); err != nil || n != 1 {
		t.Fatalf("re-key: %d %v", n, err)
	}
	err = db.Read(context.Background(), func(tx storage.Tx) error {
		e, err := tx.Platform().GetEnvironment("r4nd0m0000")
		if err != nil || e.Label != "uat" {
			t.Errorf("re-keyed environment %+v %v", e, err)
		}
		var ev *storage.AuditEvent
		err = tx.Platform().WalkAudit(func(a *storage.AuditEvent) error { ev = a; return nil })
		if ev == nil || !strings.Contains(string(ev.After), `"id_source":"random"`) {
			t.Errorf("event %+v", ev)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := RekeyEnvironments(context.Background(), db, "", time.Now()); err != nil || n != 0 {
		t.Errorf("second re-key: %d %v", n, err)
	}
}
