package sqlite

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// Environment lists (D142, D143, D145; migration 0010).

// listEnvs are three platform environments, inserted out of position
// order so a read's order is the environments' own.
var listEnvs = []*storage.Environment{
	{ID: "uat0000000", Label: "uat", Position: 3},
	{ID: "dev0000000", Label: "dev", Position: 1},
	{ID: "sit0000000", Label: "sit", Position: 2},
}

const devID, sitID, uatID = "dev0000000", "sit0000000", "uat0000000"

func addListEnvs(t *testing.T, db storage.Store) {
	t.Helper()
	write(t, db, func(tx storage.Tx) error {
		for _, e := range listEnvs {
			c := *e
			if err := tx.Platform().InsertEnvironment(&c); err != nil {
				return err
			}
		}
		return nil
	})
}

// rawFK opens the file directly with foreign keys on, as the gateway's own
// connections have them.
func rawFK(t *testing.T, path string) *sql.DB {
	t.Helper()
	r, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return r
}

func count(t *testing.T, r *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := r.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

// TestEnvironmentListsMigration checks migration 0010 on a database as
// schema 9 left it, with tenant rules and whitelist entries in two policy
// versions (the older no longer current), platform rules, and scopes that
// name an environment or none, and command settings: every
// single environment becomes a list of one and every row with none stays
// unlisted (nil); every legacy value has its join row and there are no
// others; no marker is set and the guard triggers are as they were;
// command settings are kept as every-environment rows; what uses each
// environment is counted as before; and the compiled policy holds the same
// environment per rule and entry as the legacy column did.
func TestEnvironmentListsMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tg.db")
	old, err := OpenUpTo(path, 9)
	if err != nil {
		t.Fatal(err)
	}
	old.Close()
	now := time.Now().UTC()
	at := storage.FormatTime(now)
	later := storage.FormatTime(now.Add(time.Hour))
	tenant, person, sess := ids.New(), ids.New(), ids.New()
	pol, ver0, ver, ppol, pver := ids.New(), ids.New(), ids.New(), ids.New(), ids.New()
	r0, r0b, w0 := ids.New(), ids.New(), ids.New()
	r1, r2, pr1, w1, w2, s1, s2 := ids.New(), ids.New(), ids.New(), ids.New(), ids.New(), ids.New(), ids.New()
	r9 := rawFK(t, path)
	for _, s := range []struct {
		q    string
		args []any
	}{
		{`INSERT INTO tenant (id, kind, name, status, created_at) VALUES (?, 'team', 'team-m', 'active', ?)`, []any{tenant, at}},
		{`INSERT INTO person (id, display_name, external_id, is_platform_admin, status) VALUES (?, 'mig.tester', 'uid-5001', 1, 'active')`, []any{person}},
		{`INSERT INTO pack (id, adapter_kind, title, target_kinds, content_hash, loaded_at) VALUES ('fake', 'cli', 'Fake', '["repository"]', 'h', ?)`, []any{at}},
		{`INSERT INTO environment (id, tenant_id, label, is_production, position) VALUES (?, NULL, 'dev', 0, 1)`, []any{devID}},
		{`INSERT INTO environment (id, tenant_id, label, is_production, position) VALUES (?, NULL, 'uat', 0, 2)`, []any{uatID}},
		{`INSERT INTO environment (id, tenant_id, label, is_production, position) VALUES (?, NULL, 'sit', 0, 3)`, []any{sitID}},
		{`INSERT INTO policy (id, tenant_id, name, current_version_id, created_at) VALUES (?, ?, 'tenant', NULL, ?)`, []any{pol, tenant, at}},
		// Two versions of the tenant's policy (the first no longer
		// current), each with rules and entries that name an environment.
		{`INSERT INTO policy_version (id, policy_id, tenant_id, number, author_person_id, reason, created_at) VALUES (?, ?, ?, 1, ?, 'first rules', ?)`, []any{ver0, pol, tenant, person, at}},
		{`INSERT INTO rule (id, policy_version_id, tenant_id, position, effect, subject_kind, subject_id, pack_id, command_pattern, environment_id)
VALUES (?, ?, ?, 1, 'allow', 'tenant', ?, 'fake', 'echo', ?)`, []any{r0, ver0, tenant, tenant, sitID}},
		{`INSERT INTO rule (id, policy_version_id, tenant_id, position, effect, subject_kind, subject_id, pack_id, command_pattern, environment_id)
VALUES (?, ?, ?, 2, 'deny', 'tenant', ?, 'fake', 'push', NULL)`, []any{r0b, ver0, tenant, tenant}},
		{`INSERT INTO whitelist_entry (id, policy_version_id, tenant_id, position, subject_kind, subject_id, pack_id, target_kind, pattern, environment_id)
VALUES (?, ?, ?, 1, 'tenant', ?, 'fake', 'repository', 'old/*', ?)`, []any{w0, ver0, tenant, tenant, devID}},
		{`INSERT INTO policy_version (id, policy_id, tenant_id, number, author_person_id, reason, created_at) VALUES (?, ?, ?, 2, ?, 'rules', ?)`, []any{ver, pol, tenant, person, at}},
		{`UPDATE policy SET current_version_id = ? WHERE id = ?`, []any{ver, pol}},
		{`INSERT INTO policy (id, tenant_id, name, current_version_id, created_at) VALUES (?, NULL, 'platform', NULL, ?)`, []any{ppol, at}},
		{`INSERT INTO policy_version (id, policy_id, tenant_id, number, author_person_id, reason, created_at) VALUES (?, ?, NULL, 1, ?, 'ceiling', ?)`, []any{pver, ppol, person, at}},
		{`UPDATE policy SET current_version_id = ? WHERE id = ?`, []any{pver, ppol}},
		{`INSERT INTO rule (id, policy_version_id, tenant_id, position, effect, subject_kind, subject_id, pack_id, command_pattern, environment_id)
VALUES (?, ?, ?, 1, 'allow', 'tenant', ?, 'fake', 'echo', ?)`, []any{r1, ver, tenant, tenant, devID}},
		{`INSERT INTO rule (id, policy_version_id, tenant_id, position, effect, subject_kind, subject_id, pack_id, command_pattern, environment_id)
VALUES (?, ?, ?, 2, 'allow', 'tenant', ?, 'fake', '*', NULL)`, []any{r2, ver, tenant, tenant}},
		{`INSERT INTO rule (id, policy_version_id, tenant_id, position, effect, subject_kind, subject_id, pack_id, command_pattern, environment_id)
VALUES (?, ?, NULL, 1, 'deny', 'tenant', NULL, 'fake', 'push', ?)`, []any{pr1, pver, uatID}},
		{`INSERT INTO whitelist_entry (id, policy_version_id, tenant_id, position, subject_kind, subject_id, pack_id, target_kind, pattern, environment_id)
VALUES (?, ?, ?, 1, 'tenant', ?, 'fake', 'repository', 'a/*', ?)`, []any{w1, ver, tenant, tenant, uatID}},
		{`INSERT INTO whitelist_entry (id, policy_version_id, tenant_id, position, subject_kind, subject_id, pack_id, target_kind, pattern, environment_id)
VALUES (?, ?, ?, 2, 'tenant', ?, 'fake', 'repository', 'b/*', NULL)`, []any{w2, ver, tenant, tenant}},
		{`INSERT INTO session (id, tenant_id, person_id, client_kind, started_at) VALUES (?, ?, ?, 'other', ?)`, []any{sess, tenant, person, at}},
		{`INSERT INTO scope (id, tenant_id, session_id, person_id, allowed_commands, allowed_targets, environment_id, max_calls, token_hash, created_at, expires_at)
VALUES (?, ?, ?, ?, '[]', '[]', ?, 5, 'h-mig-1', ?, ?)`, []any{s1, tenant, sess, person, devID, at, later}},
		{`INSERT INTO scope (id, tenant_id, session_id, person_id, allowed_commands, allowed_targets, environment_id, max_calls, token_hash, created_at, expires_at)
VALUES (?, ?, ?, ?, '[]', '[]', NULL, 5, 'h-mig-2', ?, ?)`, []any{s2, tenant, sess, person, at, later}},
		{`INSERT INTO command_setting (tenant_id, pack_id, command_path, enabled, changed_by, changed_at) VALUES (?, 'fake', 'echo', 1, ?, ?)`, []any{tenant, person, at}},
		{`INSERT INTO command_setting (tenant_id, pack_id, command_path, enabled, changed_by, changed_at) VALUES (?, 'fake', 'show', 0, NULL, NULL)`, []any{tenant}},
	} {
		if _, err := r9.Exec(s.q, s.args...); err != nil {
			t.Fatalf("%s: %v", s.q, err)
		}
	}
	guards := []string{"rule_no_update", "rule_no_delete", "whitelist_entry_no_update", "whitelist_entry_no_delete", "scope_fixed", "scope_no_delete"}
	triggerText := func() []string {
		t.Helper()
		var out []string
		for _, name := range guards {
			var def string
			if err := r9.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'trigger' AND name = ?`, name).Scan(&def); err != nil {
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
	if v, _ := db.SchemaVersion(ctx); v != Latest() || v < 10 {
		t.Fatalf("schema version %d", v)
	}
	if got := triggerText(); !slices.Equal(got, before) {
		t.Errorf("the guard triggers changed:\n%v\nwas\n%v", got, before)
	}
	// Every legacy value has its join row, and the join tables hold nothing
	// else; no marker was set.
	for _, k := range []struct{ parent, join, col string }{
		{"rule", "rule_environment", "rule_id"},
		{"whitelist_entry", "whitelist_entry_environment", "whitelist_entry_id"},
		{"scope", "scope_environment", "scope_id"},
	} {
		missing := count(t, r9, `SELECT COUNT(*) FROM `+k.parent+` p WHERE p.environment_id IS NOT NULL AND NOT EXISTS (
    SELECT 1 FROM `+k.join+` j WHERE j.`+k.col+` = p.id AND j.environment_id = p.environment_id
      AND (j.tenant_id IS p.tenant_id))`)
		if missing != 0 {
			t.Errorf("%d %s rows without their join row", missing, k.parent)
		}
		legacy := count(t, r9, `SELECT COUNT(*) FROM `+k.parent+` WHERE environment_id IS NOT NULL`)
		if joins := count(t, r9, `SELECT COUNT(*) FROM `+k.join); joins != legacy || legacy == 0 {
			t.Errorf("%s: %d join rows for %d legacy values", k.join, joins, legacy)
		}
		if n := count(t, r9, `SELECT COUNT(*) FROM `+k.parent+` WHERE environments_listed <> 0`); n != 0 {
			t.Errorf("the migration set %d %s markers", n, k.parent)
		}
	}
	if n := count(t, r9, `SELECT COUNT(*) FROM command_setting WHERE environment_id IS NOT NULL`); n != 0 {
		t.Errorf("%d command settings gained an environment", n)
	}

	err = db.Read(ctx, func(tx storage.Tx) error {
		ts := tx.Tenant(tenant)
		rules, err := ts.ListRules(ver)
		if err != nil || len(rules) != 2 || !slices.Equal(rules[0].EnvironmentIDs, []string{devID}) || rules[1].EnvironmentIDs != nil {
			t.Errorf("tenant rules %+v %v", rules, err)
		}
		if r, err := ts.GetRule(r1); err != nil || !slices.Equal(r.EnvironmentIDs, []string{devID}) {
			t.Errorf("rule by id %+v %v", r, err)
		}
		prules, err := tx.Platform().PlatformPolicy().ListRules(pver)
		if err != nil || len(prules) != 1 || !slices.Equal(prules[0].EnvironmentIDs, []string{uatID}) {
			t.Errorf("platform rules %+v %v", prules, err)
		}
		wl, err := ts.ListWhitelist(ver)
		if err != nil || len(wl) != 2 || !slices.Equal(wl[0].EnvironmentIDs, []string{uatID}) || wl[1].EnvironmentIDs != nil {
			t.Errorf("whitelist %+v %v", wl, err)
		}
		if e, err := ts.GetWhitelistEntry(w2); err != nil || e.EnvironmentIDs != nil {
			t.Errorf("entry by id %+v %v", e, err)
		}
		if s, err := ts.GetScope(s1); err != nil || !slices.Equal(s.EnvironmentIDs, []string{devID}) {
			t.Errorf("scope %+v %v", s, err)
		}
		scopes, err := ts.ListScopes(storage.ScopeFilter{})
		if err != nil || len(scopes) != 2 {
			t.Fatalf("scopes %+v %v", scopes, err)
		}
		for _, s := range scopes {
			if (s.ID == s1) != (s.EnvironmentIDs != nil) || (s.ID == s1 && !slices.Equal(s.EnvironmentIDs, []string{devID})) {
				t.Errorf("listed scope %s: %v", s.ID, s.EnvironmentIDs)
			}
		}
		if c, err := ts.GetCommandSetting("fake", "echo", ""); err != nil || !c.Enabled || c.ChangedBy != person || c.EnvironmentID != "" {
			t.Errorf("echo setting %+v %v", c, err)
		}
		if c, err := ts.GetCommandSetting("fake", "echo", devID); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("an environment row from nowhere: %+v %v", c, err)
		}
		if all, err := ts.ListCommandSettings(""); err != nil || len(all) != 2 || all[1].Enabled || all[1].CommandPath != "show" {
			t.Errorf("settings %+v %v", all, err)
		}
		// The compiled policy lists the same environment as the legacy
		// column named, and none where it named none.
		set, err := storage.CurrentSet(ts)
		if err != nil {
			return err
		}
		c := policy.Compile(set)
		if !slices.Equal(c.Rules[0].Environments, []string{devID}) || c.Rules[1].Environments != nil ||
			!slices.Equal(c.Whitelist[0].Environments, []string{uatID}) || c.Whitelist[1].Environments != nil {
			t.Errorf("compiled %+v %+v", c.Rules, c.Whitelist)
		}
		// The older version keeps its own lists, read the same way.
		old, err := ts.ListRules(ver0)
		if err != nil || len(old) != 2 || !slices.Equal(old[0].EnvironmentIDs, []string{sitID}) || old[1].EnvironmentIDs != nil {
			t.Errorf("version 1 rules %+v %v", old, err)
		}
		oldWl, err := ts.ListWhitelist(ver0)
		if err != nil || len(oldWl) != 1 || !slices.Equal(oldWl[0].EnvironmentIDs, []string{devID}) {
			t.Errorf("version 1 whitelist %+v %v", oldWl, err)
		}
		if r, err := ts.GetRule(r0); err != nil || !slices.Equal(r.EnvironmentIDs, []string{sitID}) {
			t.Errorf("version 1 rule by id %+v %v", r, err)
		}
		p := tx.Platform()
		// Only current versions count: sit is named by version 1 alone.
		for id, want := range map[string][4]int{devID: {0, 1, 0, 1}, uatID: {0, 1, 1, 0}, sitID: {0, 0, 0, 0}} {
			u, err := p.EnvironmentUse(id, now)
			if err != nil {
				return err
			}
			if got := [4]int{u.Connections, u.Rules, u.WhitelistEntries, u.Scopes}; got != want {
				t.Errorf("%s in use: %v, want %v (%+v)", id, got, want, u)
			}
		}
		if u, _ := p.EnvironmentUse(uatID, now); !slices.Equal(u.RuleTenants, []string{""}) || !slices.Equal(u.WhitelistTenants, []string{"team-m"}) {
			t.Errorf("uat used by %+v", u)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestEnvironmentListsWritten: WriteVersion writes listed rows with their
// join rows (legacy column null, marker set), and reads give each list in
// the environments' order, nil for none. It refuses a listed row with no
// ids, an id listed twice, an unknown id and hostile ids, and writes
// nothing then. A hand-made listed row with no join rows (marker set, or
// a legacy value with no join row) reads as listed with no ids, never as
// every environment. Scopes likewise.
func TestEnvironmentListsWritten(t *testing.T) {
	db, path := open(t)
	f := seed(t, db)
	addListEnvs(t, db)
	r := rawFK(t, path)
	now := time.Now()
	var ver *storage.PolicyVersion
	write(t, db, func(tx storage.Tx) error {
		var err error
		_, ver, _, err = storage.WriteVersion(tx.Tenant(f.a.ID), "tenant", f.pa.ID, "lists", now,
			[]*storage.Rule{
				{Effect: "allow", SubjectKind: "tenant", PackID: "fake", CommandPattern: "*", EnvironmentIDs: []string{uatID, devID}},
				{Effect: "deny", SubjectKind: "tenant", PackID: "fake", CommandPattern: "push"},
				{Effect: "allow", SubjectKind: "tenant", PackID: "fake", CommandPattern: "show", EnvironmentIDs: []string{sitID}},
			},
			[]*storage.WhitelistEntry{
				{SubjectKind: "tenant", PackID: "fake", TargetKind: "repository", Pattern: "a/*", EnvironmentIDs: []string{sitID, devID}},
				{SubjectKind: "tenant", PackID: "fake", TargetKind: "repository", Pattern: "b/*"},
			})
		return err
	})
	wantRules := [][]string{{devID, uatID}, nil, {sitID}}
	wantEntries := [][]string{{devID, sitID}, nil}
	checkLists := func(when string) {
		t.Helper()
		err := db.Read(ctx, func(tx storage.Tx) error {
			ts := tx.Tenant(f.a.ID)
			rules, err := ts.ListRules(ver.ID)
			if err != nil || len(rules) != len(wantRules) {
				t.Fatalf("%s: rules %+v %v", when, rules, err)
			}
			for i, ru := range rules {
				if !slices.Equal(ru.EnvironmentIDs, wantRules[i]) || (ru.EnvironmentIDs == nil) != (wantRules[i] == nil) {
					t.Errorf("%s: rule %d lists %#v, want %#v", when, i+1, ru.EnvironmentIDs, wantRules[i])
				}
				one, err := ts.GetRule(ru.ID)
				if err != nil || !slices.Equal(one.EnvironmentIDs, wantRules[i]) || (one.EnvironmentIDs == nil) != (wantRules[i] == nil) {
					t.Errorf("%s: rule %d by id %+v %v", when, i+1, one, err)
				}
			}
			wl, err := ts.ListWhitelist(ver.ID)
			if err != nil || len(wl) != len(wantEntries) {
				t.Fatalf("%s: whitelist %+v %v", when, wl, err)
			}
			for i, e := range wl {
				one, err := ts.GetWhitelistEntry(e.ID)
				if err != nil || !slices.Equal(e.EnvironmentIDs, wantEntries[i]) || (e.EnvironmentIDs == nil) != (wantEntries[i] == nil) ||
					!slices.Equal(one.EnvironmentIDs, wantEntries[i]) || (one.EnvironmentIDs == nil) != (wantEntries[i] == nil) {
					t.Errorf("%s: entry %d lists %#v (by id %+v %v), want %#v", when, i+1, e.EnvironmentIDs, one, err, wantEntries[i])
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	checkLists("as written")
	// The legacy column is never written; the marker says listed.
	rows, err := r.Query(`SELECT environment_id, environments_listed FROM rule WHERE policy_version_id = ? ORDER BY position`, ver.ID)
	if err != nil {
		t.Fatal(err)
	}
	var markers []int
	for rows.Next() {
		var legacy sql.NullString
		var m int
		if err := rows.Scan(&legacy, &m); err != nil {
			t.Fatal(err)
		}
		if legacy.Valid {
			t.Errorf("a new rule wrote the legacy environment_id %q", legacy.String)
		}
		markers = append(markers, m)
	}
	rows.Close()
	if !slices.Equal(markers, []int{1, 0, 1}) {
		t.Errorf("markers %v", markers)
	}
	if n := count(t, r, `SELECT COUNT(*) FROM whitelist_entry WHERE environment_id IS NOT NULL`); n != 0 {
		t.Errorf("%d entries wrote the legacy column", n)
	}

	// Refused, and nothing written: no new version, no rule, no join row.
	versions := func() int { return count(t, r, `SELECT COUNT(*) FROM policy_version`) }
	joins := func() int {
		return count(t, r, `SELECT (SELECT COUNT(*) FROM rule_environment) + (SELECT COUNT(*) FROM whitelist_entry_environment)`)
	}
	nv, nj, nr := versions(), joins(), count(t, r, `SELECT COUNT(*) FROM rule`)
	ruleWith := func(envs []string) []*storage.Rule {
		return []*storage.Rule{{Effect: "allow", SubjectKind: "tenant", PackID: "fake", CommandPattern: "echo", EnvironmentIDs: envs}}
	}
	refuse := func(name string, rules []*storage.Rule, entries []*storage.WhitelistEntry, want error) {
		t.Helper()
		err := db.Write(ctx, func(tx storage.Tx) error {
			_, _, _, err := storage.WriteVersion(tx.Tenant(f.a.ID), "tenant", f.pa.ID, "refused", now, rules, entries)
			return err
		})
		if err == nil || (want != nil && !errors.Is(err, want)) {
			t.Errorf("%s: %v, want %v", name, err, want)
		}
		if versions() != nv || joins() != nj || count(t, r, `SELECT COUNT(*) FROM rule`) != nr {
			t.Errorf("%s left rows behind", name)
		}
	}
	refuse("a listed rule with no ids", ruleWith([]string{}), nil, storage.ErrNoEnvironments)
	refuse("a listed entry with no ids", nil, []*storage.WhitelistEntry{{SubjectKind: "tenant", PackID: "fake", TargetKind: "repository",
		Pattern: "c/*", EnvironmentIDs: []string{}}}, storage.ErrNoEnvironments)
	refuse("an id listed twice", ruleWith([]string{devID, devID}), nil, storage.ErrConflict)
	refuse("an unknown id", ruleWith([]string{devID, "n0th3r3000"}), nil, nil)
	refuse("an empty id", ruleWith([]string{""}), nil, nil)
	for _, hostile := range []string{
		devID + string(rune(0x202E)),
		string(rune(0x202E)) + "ved0000000",
		"dev0000000\x00",
		"\x1b[31mdev0000000",
		"dev0000000' OR '1'='1",
		"'); DROP TABLE rule_environment; --",
		strings.ToUpper(devID),
		" " + devID,
		"dev",
		strings.Repeat("d", 100000),
	} {
		refuse("hostile id "+jsonQuote(hostile[:min(len(hostile), 40)]), ruleWith([]string{hostile}), nil, nil)
		refuse("hostile entry id "+jsonQuote(hostile[:min(len(hostile), 40)]), nil, []*storage.WhitelistEntry{{SubjectKind: "tenant", PackID: "fake",
			TargetKind: "repository", Pattern: "c/*", EnvironmentIDs: []string{devID, hostile}}}, nil)
	}
	if n := count(t, r, `SELECT COUNT(*) FROM sqlite_master WHERE name = 'rule_environment'`); n != 1 {
		t.Fatal("the join table is gone")
	}
	// The store refuses an empty list itself, below WriteVersion.
	err = db.Write(ctx, func(tx storage.Tx) error {
		return tx.Tenant(f.a.ID).InsertRule(&storage.Rule{ID: ids.New(), PolicyVersionID: ver.ID, Position: 9, Effect: "allow", SubjectKind: "tenant",
			PackID: "fake", CommandPattern: "x", EnvironmentIDs: []string{}})
	})
	if !errors.Is(err, storage.ErrNoEnvironments) {
		t.Errorf("InsertRule with an empty list: %v", err)
	}
	checkLists("after the refusals")

	// Hand-made listed rows with no join rows read as listed with no ids.
	markerOnly, legacyOnly, entryOnly := ids.New(), ids.New(), ids.New()
	for _, s := range []struct {
		q    string
		args []any
	}{
		{`INSERT INTO rule (id, policy_version_id, tenant_id, position, effect, subject_kind, subject_id, pack_id, command_pattern, environments_listed)
VALUES (?, ?, ?, 4, 'allow', 'tenant', NULL, 'fake', 'echo', 1)`, []any{markerOnly, ver.ID, f.a.ID}},
		{`INSERT INTO rule (id, policy_version_id, tenant_id, position, effect, subject_kind, subject_id, pack_id, command_pattern, environment_id)
VALUES (?, ?, ?, 5, 'deny', 'tenant', NULL, 'fake', 'echo', ?)`, []any{legacyOnly, ver.ID, f.a.ID, uatID}},
		{`INSERT INTO whitelist_entry (id, policy_version_id, tenant_id, position, subject_kind, subject_id, pack_id, target_kind, pattern, environments_listed)
VALUES (?, ?, ?, 3, 'tenant', NULL, 'fake', 'repository', 'z/*', 1)`, []any{entryOnly, ver.ID, f.a.ID}},
	} {
		if _, err := r.Exec(s.q, s.args...); err != nil {
			t.Fatalf("%s: %v", s.q, err)
		}
	}
	err = db.Read(ctx, func(tx storage.Tx) error {
		ts := tx.Tenant(f.a.ID)
		rules, err := ts.ListRules(ver.ID)
		if err != nil || len(rules) != 5 {
			t.Fatalf("rules %+v %v", rules, err)
		}
		for _, ru := range rules[3:] {
			if ru.EnvironmentIDs == nil || len(ru.EnvironmentIDs) != 0 {
				t.Errorf("hand-made listed rule %s reads %#v, want listed with no ids", ru.CommandPattern, ru.EnvironmentIDs)
			}
		}
		for _, id := range []string{markerOnly, legacyOnly} {
			if ru, err := ts.GetRule(id); err != nil || ru.EnvironmentIDs == nil || len(ru.EnvironmentIDs) != 0 {
				t.Errorf("hand-made rule by id %+v %v", ru, err)
			}
		}
		if e, err := ts.GetWhitelistEntry(entryOnly); err != nil || e.EnvironmentIDs == nil || len(e.EnvironmentIDs) != 0 {
			t.Errorf("hand-made entry %+v %v", e, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Scopes.
	sess := &storage.Session{ID: ids.New(), PersonID: f.pa.ID, ClientKind: "other", StartedAt: now}
	scope := func(envs []string) *storage.Scope {
		return &storage.Scope{ID: ids.New(), SessionID: sess.ID, PersonID: f.pa.ID, MaxCalls: 3, TokenHash: ids.New(), CreatedAt: now,
			ExpiresAt: now.Add(time.Hour), EnvironmentIDs: envs}
	}
	listed, every := scope([]string{uatID, devID}), scope(nil)
	write(t, db, func(tx storage.Tx) error {
		ts := tx.Tenant(f.a.ID)
		if err := ts.InsertSession(sess); err != nil {
			return err
		}
		if err := ts.InsertScope(listed); err != nil {
			return err
		}
		return ts.InsertScope(every)
	})
	ns := count(t, r, `SELECT COUNT(*) FROM scope`)
	for name, s := range map[string]*storage.Scope{
		"no ids":     scope([]string{}),
		"twice":      scope([]string{devID, devID}),
		"unknown":    scope([]string{"n0th3r3000"}),
		"hostile":    scope([]string{devID + string(rune(0x202E))}),
		"escape":     scope([]string{"\x1b]0;x\x07"}),
		"injection":  scope([]string{"'); DELETE FROM scope_environment; --"}),
		"empty text": scope([]string{""}),
	} {
		err := db.Write(ctx, func(tx storage.Tx) error { return tx.Tenant(f.a.ID).InsertScope(s) })
		if err == nil || (name == "no ids" && !errors.Is(err, storage.ErrNoEnvironments)) {
			t.Errorf("scope with %s: %v", name, err)
		}
	}
	if count(t, r, `SELECT COUNT(*) FROM scope`) != ns || count(t, r, `SELECT COUNT(*) FROM scope_environment`) != 2 {
		t.Error("a refused scope left rows behind")
	}
	if n := count(t, r, `SELECT COUNT(*) FROM scope WHERE environment_id IS NOT NULL`); n != 0 {
		t.Errorf("%d scopes wrote the legacy column", n)
	}
	handMade := ids.New()
	if _, err := r.Exec(`INSERT INTO scope (id, tenant_id, session_id, person_id, allowed_commands, allowed_targets, max_calls, token_hash, created_at, expires_at, environments_listed)
VALUES (?, ?, ?, ?, '[]', '[]', 2, ?, ?, ?, 1)`, handMade, f.a.ID, sess.ID, f.pa.ID, ids.New(), storage.FormatTime(now), storage.FormatTime(now.Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
	err = db.Read(ctx, func(tx storage.Tx) error {
		ts := tx.Tenant(f.a.ID)
		want := map[string][]string{listed.ID: {devID, uatID}, every.ID: nil, handMade: {}}
		got, err := ts.ListScopes(storage.ScopeFilter{})
		if err != nil || len(got) != 3 {
			t.Fatalf("scopes %+v %v", got, err)
		}
		for _, s := range got {
			one, err := ts.GetScope(s.ID)
			w := want[s.ID]
			if err != nil || !slices.Equal(s.EnvironmentIDs, w) || (s.EnvironmentIDs == nil) != (w == nil) ||
				!slices.Equal(one.EnvironmentIDs, w) || (one.EnvironmentIDs == nil) != (w == nil) {
				t.Errorf("scope %s lists %#v (by id %+v %v), want %#v", s.ID, s.EnvironmentIDs, one, err, w)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func jsonQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// TestEnvironmentListGuards: a join row is never changed or deleted
// (triggers), names only an environment that exists (foreign key), and a
// listed marker never changes: the rule and entry guards of 0002 cover it,
// and scope_environments_fixed covers the scope's.
func TestEnvironmentListGuards(t *testing.T) {
	db, path := open(t)
	f := seed(t, db)
	addListEnvs(t, db)
	now := time.Now()
	var ver *storage.PolicyVersion
	sess := &storage.Session{ID: ids.New(), PersonID: f.pa.ID, ClientKind: "other", StartedAt: now}
	sc := &storage.Scope{ID: ids.New(), SessionID: sess.ID, PersonID: f.pa.ID, MaxCalls: 3, TokenHash: ids.New(), CreatedAt: now,
		ExpiresAt: now.Add(time.Hour), EnvironmentIDs: []string{devID}}
	write(t, db, func(tx storage.Tx) error {
		ts := tx.Tenant(f.a.ID)
		var err error
		_, ver, _, err = storage.WriteVersion(ts, "tenant", f.pa.ID, "guards", now,
			[]*storage.Rule{{Effect: "allow", SubjectKind: "tenant", PackID: "fake", CommandPattern: "*", EnvironmentIDs: []string{devID}}},
			[]*storage.WhitelistEntry{{SubjectKind: "tenant", PackID: "fake", TargetKind: "repository", Pattern: "a/*", EnvironmentIDs: []string{devID}}})
		if err != nil {
			return err
		}
		if err := ts.InsertSession(sess); err != nil {
			return err
		}
		return ts.InsertScope(sc)
	})
	r := rawFK(t, path)
	var rule, entry string
	if err := r.QueryRow(`SELECT id FROM rule WHERE policy_version_id = ?`, ver.ID).Scan(&rule); err != nil {
		t.Fatal(err)
	}
	if err := r.QueryRow(`SELECT id FROM whitelist_entry WHERE policy_version_id = ?`, ver.ID).Scan(&entry); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		what, q string
		args    []any
	}{
		{"rule_environment update", `UPDATE rule_environment SET environment_id = ? WHERE rule_id = ?`, []any{uatID, rule}},
		{"rule_environment delete", `DELETE FROM rule_environment WHERE rule_id = ?`, []any{rule}},
		{"whitelist_entry_environment update", `UPDATE whitelist_entry_environment SET environment_id = ? WHERE whitelist_entry_id = ?`, []any{uatID, entry}},
		{"whitelist_entry_environment delete", `DELETE FROM whitelist_entry_environment WHERE whitelist_entry_id = ?`, []any{entry}},
		{"scope_environment update", `UPDATE scope_environment SET environment_id = ? WHERE scope_id = ?`, []any{uatID, sc.ID}},
		{"scope_environment delete", `DELETE FROM scope_environment WHERE scope_id = ?`, []any{sc.ID}},
		{"rule marker", `UPDATE rule SET environments_listed = 0 WHERE id = ?`, []any{rule}},
		{"entry marker", `UPDATE whitelist_entry SET environments_listed = 0 WHERE id = ?`, []any{entry}},
		{"scope marker", `UPDATE scope SET environments_listed = 0 WHERE id = ?`, []any{sc.ID}},
		{"unknown environment, rule", `INSERT INTO rule_environment (rule_id, tenant_id, environment_id) VALUES (?, ?, 'n0th3r3000')`, []any{rule, f.a.ID}},
		{"unknown environment, entry", `INSERT INTO whitelist_entry_environment (whitelist_entry_id, tenant_id, environment_id) VALUES (?, ?, 'n0th3r3000')`, []any{entry, f.a.ID}},
		{"unknown environment, scope", `INSERT INTO scope_environment (scope_id, tenant_id, environment_id) VALUES (?, ?, 'n0th3r3000')`, []any{sc.ID, f.a.ID}},
		{"unknown environment, hostile", `INSERT INTO rule_environment (rule_id, tenant_id, environment_id) VALUES (?, ?, ?)`, []any{rule, f.a.ID, devID + string(rune(0x202E))}},
		{"unknown rule", `INSERT INTO rule_environment (rule_id, tenant_id, environment_id) VALUES ('n0s4ch', ?, ?)`, []any{f.a.ID, uatID}},
		{"no environment", `INSERT INTO rule_environment (rule_id, tenant_id, environment_id) VALUES (?, ?, NULL)`, []any{rule, f.a.ID}},
		{"marker out of range", `INSERT INTO rule (id, policy_version_id, tenant_id, position, effect, subject_kind, pack_id, command_pattern, environments_listed)
VALUES ('m4rk3r', ?, ?, 7, 'allow', 'tenant', 'fake', 'x', 2)`, []any{ver.ID, f.a.ID}},
	} {
		if _, err := r.Exec(c.q, c.args...); err == nil {
			t.Errorf("%s went through", c.what)
		}
	}
	err := db.Read(ctx, func(tx storage.Tx) error {
		ts := tx.Tenant(f.a.ID)
		rules, err := ts.ListRules(ver.ID)
		if err != nil || len(rules) != 1 || !slices.Equal(rules[0].EnvironmentIDs, []string{devID}) {
			t.Errorf("rules after the refused changes %+v %v", rules, err)
		}
		s, err := ts.GetScope(sc.ID)
		if err != nil || !slices.Equal(s.EnvironmentIDs, []string{devID}) {
			t.Errorf("scope after the refused changes %+v %v", s, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestEnvironmentListsOwnerBound: the join rows are reached only through
// their owner's handle. Another tenant's handle (or the platform's) sees
// none of a tenant's lists and cannot add to them; a join row whose
// tenant_id is not its parent's owner (hand-made) is read by neither.
func TestEnvironmentListsOwnerBound(t *testing.T) {
	db, path := open(t)
	f := seed(t, db)
	addListEnvs(t, db)
	now := time.Now()
	var ver *storage.PolicyVersion
	sessA := &storage.Session{ID: ids.New(), PersonID: f.pa.ID, ClientKind: "other", StartedAt: now}
	sessB := &storage.Session{ID: ids.New(), PersonID: f.pb.ID, ClientKind: "other", StartedAt: now}
	scA := &storage.Scope{ID: ids.New(), SessionID: sessA.ID, PersonID: f.pa.ID, MaxCalls: 3, TokenHash: ids.New(), CreatedAt: now,
		ExpiresAt: now.Add(time.Hour), EnvironmentIDs: []string{devID}}
	write(t, db, func(tx storage.Tx) error {
		a := tx.Tenant(f.a.ID)
		var err error
		_, ver, _, err = storage.WriteVersion(a, "tenant", f.pa.ID, "owner", now,
			[]*storage.Rule{{Effect: "allow", SubjectKind: "tenant", PackID: "fake", CommandPattern: "*", EnvironmentIDs: []string{devID}}},
			[]*storage.WhitelistEntry{{SubjectKind: "tenant", PackID: "fake", TargetKind: "repository", Pattern: "a/*", EnvironmentIDs: []string{devID}}})
		if err != nil {
			return err
		}
		if err := a.InsertSession(sessA); err != nil {
			return err
		}
		if err := a.InsertScope(scA); err != nil {
			return err
		}
		return tx.Tenant(f.b.ID).InsertSession(sessB)
	})
	r := rawFK(t, path)
	var rule, entry string
	_ = r.QueryRow(`SELECT id FROM rule WHERE policy_version_id = ?`, ver.ID).Scan(&rule)
	_ = r.QueryRow(`SELECT id FROM whitelist_entry WHERE policy_version_id = ?`, ver.ID).Scan(&entry)
	joins := func() int {
		return count(t, r, `SELECT (SELECT COUNT(*) FROM rule_environment) + (SELECT COUNT(*) FROM whitelist_entry_environment) + (SELECT COUNT(*) FROM scope_environment)`)
	}
	nj := joins()

	// B writes nothing into A's version or under A's scope.
	for name, fn := range map[string]func(tx storage.Tx) error{
		"rule": func(tx storage.Tx) error {
			return tx.Tenant(f.b.ID).InsertRule(&storage.Rule{ID: ids.New(), PolicyVersionID: ver.ID, Position: 2, Effect: "allow",
				SubjectKind: "tenant", PackID: "fake", CommandPattern: "x", EnvironmentIDs: []string{uatID}})
		},
		"entry": func(tx storage.Tx) error {
			return tx.Tenant(f.b.ID).InsertWhitelistEntry(&storage.WhitelistEntry{ID: ids.New(), PolicyVersionID: ver.ID, Position: 2,
				SubjectKind: "tenant", PackID: "fake", TargetKind: "repository", Pattern: "x/*", EnvironmentIDs: []string{uatID}})
		},
		"child scope": func(tx storage.Tx) error {
			return tx.Tenant(f.b.ID).InsertScope(&storage.Scope{ID: ids.New(), SessionID: sessB.ID, ParentScopeID: scA.ID, PersonID: f.pb.ID,
				MaxCalls: 1, TokenHash: ids.New(), CreatedAt: now, ExpiresAt: now.Add(time.Hour), EnvironmentIDs: []string{uatID}})
		},
		"scope on A's session": func(tx storage.Tx) error {
			return tx.Tenant(f.b.ID).InsertScope(&storage.Scope{ID: ids.New(), SessionID: sessA.ID, PersonID: f.pb.ID,
				MaxCalls: 1, TokenHash: ids.New(), CreatedAt: now, ExpiresAt: now.Add(time.Hour), EnvironmentIDs: []string{uatID}})
		},
	} {
		if err := db.Write(ctx, fn); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("B's %s under A's: %v", name, err)
		}
	}
	if joins() != nj {
		t.Error("B wrote join rows under A's rows")
	}
	// Hand-made join rows naming A's rows with B's tenant.
	for _, c := range []struct{ q, id string }{
		{`INSERT INTO rule_environment (rule_id, tenant_id, environment_id) VALUES (?, ?, ?)`, rule},
		{`INSERT INTO whitelist_entry_environment (whitelist_entry_id, tenant_id, environment_id) VALUES (?, ?, ?)`, entry},
		{`INSERT INTO scope_environment (scope_id, tenant_id, environment_id) VALUES (?, ?, ?)`, scA.ID},
	} {
		if _, err := r.Exec(c.q, c.id, f.b.ID, uatID); err != nil {
			t.Fatal(err)
		}
	}
	err := db.Read(ctx, func(tx storage.Tx) error {
		a, b, plat := tx.Tenant(f.a.ID), tx.Tenant(f.b.ID), tx.Platform().PlatformPolicy()
		if ru, err := a.GetRule(rule); err != nil || !slices.Equal(ru.EnvironmentIDs, []string{devID}) {
			t.Errorf("A's rule %+v %v", ru, err)
		}
		if rules, err := a.ListRules(ver.ID); err != nil || len(rules) != 1 || !slices.Equal(rules[0].EnvironmentIDs, []string{devID}) {
			t.Errorf("A's rules %+v %v", rules, err)
		}
		if e, err := a.GetWhitelistEntry(entry); err != nil || !slices.Equal(e.EnvironmentIDs, []string{devID}) {
			t.Errorf("A's entry %+v %v", e, err)
		}
		if s, err := a.GetScope(scA.ID); err != nil || !slices.Equal(s.EnvironmentIDs, []string{devID}) {
			t.Errorf("A's scope %+v %v", s, err)
		}
		if ss, err := a.ListScopes(storage.ScopeFilter{}); err != nil || len(ss) != 1 || !slices.Equal(ss[0].EnvironmentIDs, []string{devID}) {
			t.Errorf("A's scopes %+v %v", ss, err)
		}
		for _, ps := range []storage.PolicyStore{b, plat} {
			if _, err := ps.GetRule(rule); !errors.Is(err, storage.ErrNotFound) {
				t.Errorf("%q read A's rule: %v", ps.Owner(), err)
			}
			if _, err := ps.GetWhitelistEntry(entry); !errors.Is(err, storage.ErrNotFound) {
				t.Errorf("%q read A's entry: %v", ps.Owner(), err)
			}
			if rules, err := ps.ListRules(ver.ID); err != nil || len(rules) != 0 {
				t.Errorf("%q listed A's rules %+v %v", ps.Owner(), rules, err)
			}
			if wl, err := ps.ListWhitelist(ver.ID); err != nil || len(wl) != 0 {
				t.Errorf("%q listed A's entries %+v %v", ps.Owner(), wl, err)
			}
		}
		if _, err := b.GetScope(scA.ID); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("B read A's scope: %v", err)
		}
		if ss, err := b.ListScopes(storage.ScopeFilter{}); err != nil || len(ss) != 0 {
			t.Errorf("B listed %+v %v", ss, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestCommandSettingPerEnvironment (D142): a command's every-environment
// row and its rows for environments coexist, one per (tenant, pack, path,
// environment); a second write of the same key replaces the row (an upsert
// whose conflict target is the expression index command_setting_key); a
// second row for one key is refused by that index, the every-environment
// row included; an unknown or hostile environment is refused by the
// foreign key; another tenant sees none of it; and the dashboard counts a
// command once however many of its rows are on.
func TestCommandSettingPerEnvironment(t *testing.T) {
	db, path := open(t)
	f := seed(t, db)
	addListEnvs(t, db)
	now := time.Now()
	write(t, db, func(tx storage.Tx) error {
		p := tx.Platform()
		g := &storage.Grammar{ID: ids.New(), PackID: "fake", File: "grammar/1.x.yaml", VersionRange: ">=1.0.0", ContentHash: "h", LoadedAt: now}
		if err := p.InsertGrammar(g); err != nil {
			return err
		}
		for _, path := range []string{"echo", "show", "list"} {
			if err := p.InsertCommand(&storage.Command{ID: ids.New(), GrammarID: g.ID, PackID: "fake", Path: path, Operation: "read", Risk: "low",
				TargetArgs: json.RawMessage(`{}`), Schema: json.RawMessage(`{}`), SchemaHash: "h", Description: path,
				ReviewState: storage.ReviewReviewed, FirstSeenAt: now, ChangedAt: now}); err != nil {
				return err
			}
		}
		ts := tx.Tenant(f.a.ID)
		for _, c := range []*storage.CommandSetting{
			{PackID: "fake", CommandPath: "echo", Enabled: true, ChangedBy: f.pa.ID, ChangedAt: &now},
			{PackID: "fake", CommandPath: "echo", EnvironmentID: uatID, Enabled: true, ChangedAt: &now},
			{PackID: "fake", CommandPath: "echo", EnvironmentID: devID, Enabled: false, ChangedAt: &now},
			{PackID: "fake", CommandPath: "show", EnvironmentID: uatID, Enabled: true, ChangedAt: &now},
			{PackID: "fake", CommandPath: "list", Enabled: false, ChangedAt: &now},
		} {
			if err := ts.PutCommandSetting(c); err != nil {
				return err
			}
		}
		// The same keys again: replaced, not added.
		later := now.Add(time.Minute)
		if err := ts.PutCommandSetting(&storage.CommandSetting{PackID: "fake", CommandPath: "echo", EnvironmentID: uatID, Enabled: false,
			ChangedBy: f.pa.ID, ChangedAt: &later}); err != nil {
			return err
		}
		return ts.PutCommandSetting(&storage.CommandSetting{PackID: "fake", CommandPath: "echo", Enabled: true, ChangedBy: f.pb.ID, ChangedAt: &later})
	})
	err := db.Read(ctx, func(tx storage.Tx) error {
		a, b := tx.Tenant(f.a.ID), tx.Tenant(f.b.ID)
		all, err := a.ListCommandSettings("fake")
		if err != nil {
			return err
		}
		var got []string
		for _, c := range all {
			got = append(got, c.CommandPath+"@"+c.EnvironmentID+"="+map[bool]string{true: "on", false: "off"}[c.Enabled])
		}
		if want := []string{"echo@=on", "echo@" + devID + "=off", "echo@" + uatID + "=off", "list@=off", "show@" + uatID + "=on"}; !slices.Equal(got, want) {
			t.Errorf("rows %v, want %v", got, want)
		}
		if c, err := a.GetCommandSetting("fake", "echo", ""); err != nil || !c.Enabled || c.EnvironmentID != "" || c.ChangedBy != f.pb.ID {
			t.Errorf("every-environment row %+v %v", c, err)
		}
		if c, err := a.GetCommandSetting("fake", "echo", uatID); err != nil || c.Enabled || c.EnvironmentID != uatID || c.ChangedBy != f.pa.ID {
			t.Errorf("uat row %+v %v", c, err)
		}
		if _, err := a.GetCommandSetting("fake", "show", ""); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("show has no every-environment row: %v", err)
		}
		if _, err := a.GetCommandSetting("fake", "show", sitID); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("show has no sit row: %v", err)
		}
		if n, err := a.CountEnabledCommands(); err != nil || n != 2 {
			t.Errorf("enabled commands %d %v, want 2 (echo once, show)", n, err)
		}
		if rows, err := b.ListCommandSettings(""); err != nil || len(rows) != 0 {
			t.Errorf("B lists A's settings %+v %v", rows, err)
		}
		if _, err := b.GetCommandSetting("fake", "echo", uatID); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("B read A's uat row: %v", err)
		}
		if n, err := b.CountEnabledCommands(); err != nil || n != 0 {
			t.Errorf("B counts %d %v", n, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, env := range []string{"n0th3r3000", uatID + string(rune(0x202E)), "\x1b[2J", "'); DROP TABLE command_setting; --"} {
		err := db.Write(ctx, func(tx storage.Tx) error {
			return tx.Tenant(f.a.ID).PutCommandSetting(&storage.CommandSetting{PackID: "fake", CommandPath: "echo", EnvironmentID: env, Enabled: true})
		})
		if err == nil {
			t.Errorf("a setting for environment %s went through", jsonQuote(env))
		}
	}
	r := rawFK(t, path)
	for what, q := range map[string]string{
		"a second uat row":                 `INSERT INTO command_setting (tenant_id, pack_id, command_path, environment_id, enabled) VALUES (?, 'fake', 'echo', 'uat0000000', 1)`,
		"a second every-environment row":   `INSERT INTO command_setting (tenant_id, pack_id, command_path, environment_id, enabled) VALUES (?, 'fake', 'echo', NULL, 1)`,
		"a row for an unknown environment": `INSERT INTO command_setting (tenant_id, pack_id, command_path, environment_id, enabled) VALUES (?, 'fake', 'echo', 'n0th3r3000', 1)`,
	} {
		if _, err := r.Exec(q, f.a.ID); err == nil {
			t.Errorf("%s went through", what)
		}
	}
	if n := count(t, r, `SELECT COUNT(*) FROM command_setting WHERE tenant_id = ?`, f.a.ID); n != 5 {
		t.Errorf("%d rows after the refusals, want 5", n)
	}
}
