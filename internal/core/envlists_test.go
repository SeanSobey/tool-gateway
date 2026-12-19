package core

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/storage/sqlite"
)

// TestEnvironmentListsUpgrade (D143, migration 0010): a core
// started on a database as schema 9 left it, whose tenant rules and
// whitelist entries name one environment or none, and with a command
// setting, reads every single environment as a list of one and every
// "none" as no list; the command setting becomes the every-environment row
// that a later switch replaces (no second row); and the simulator decides
// every request as the rules decided before the upgrade: an environment's
// rule and entry apply in it and nowhere else, one with none everywhere,
// deny over allow.
func TestEnvironmentListsUpgrade(t *testing.T) {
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
	old, err := sqlite.OpenUpTo(dbPath, 9)
	if err != nil {
		t.Fatal(err)
	}
	old.Close()
	at := storage.FormatTime(time.Now().UTC())
	const dev, uat = "dev0000000", "uat0000000"
	tenant, person, pol, ver := ids.New(), ids.New(), ids.New(), ids.New()
	denyShowUat, allowEchoDev, allowShow, entryDev, entryAll := ids.New(), ids.New(), ids.New(), ids.New(), ids.New()
	raw, err := sql.Open("sqlite", dbPath+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []struct {
		q    string
		args []any
	}{
		{`INSERT INTO tenant (id, kind, name, status, created_at) VALUES (?, 'individual', ?, 'active', ?)`, []any{tenant, alex.DisplayName, at}},
		{`INSERT INTO person (id, display_name, external_id, is_platform_admin, status, default_tenant_id) VALUES (?, ?, ?, 1, 'active', ?)`,
			[]any{person, alex.DisplayName, alex.ExternalID, tenant}},
		{`INSERT INTO membership (person_id, tenant_id, role, since) VALUES (?, ?, 'admin', ?)`, []any{person, tenant, at}},
		{`INSERT INTO pack (id, adapter_kind, title, target_kinds, content_hash, loaded_at) VALUES ('fake', 'cli', 'Fake', '[]', 'h', ?)`, []any{at}},
		{`INSERT INTO environment (id, tenant_id, label, is_production, position) VALUES (?, NULL, 'dev', 0, 1)`, []any{dev}},
		{`INSERT INTO environment (id, tenant_id, label, is_production, position) VALUES (?, NULL, 'uat', 0, 2)`, []any{uat}},
		{`INSERT INTO policy (id, tenant_id, name, current_version_id, created_at) VALUES (?, ?, 'tenant', NULL, ?)`, []any{pol, tenant, at}},
		{`INSERT INTO policy_version (id, policy_id, tenant_id, number, author_person_id, reason, created_at) VALUES (?, ?, ?, 1, ?, 'before 0010', ?)`, []any{ver, pol, tenant, person, at}},
		{`UPDATE policy SET current_version_id = ? WHERE id = ?`, []any{ver, pol}},
		{`INSERT INTO rule (id, policy_version_id, tenant_id, position, effect, subject_kind, subject_id, pack_id, command_pattern, environment_id)
VALUES (?, ?, ?, 1, 'deny', 'tenant', ?, 'fake', 'show', ?)`, []any{denyShowUat, ver, tenant, tenant, uat}},
		{`INSERT INTO rule (id, policy_version_id, tenant_id, position, effect, subject_kind, subject_id, pack_id, command_pattern, environment_id)
VALUES (?, ?, ?, 2, 'allow', 'tenant', ?, 'fake', 'echo', ?)`, []any{allowEchoDev, ver, tenant, tenant, dev}},
		{`INSERT INTO rule (id, policy_version_id, tenant_id, position, effect, subject_kind, subject_id, pack_id, command_pattern, environment_id)
VALUES (?, ?, ?, 3, 'allow', 'tenant', ?, 'fake', 'show', NULL)`, []any{allowShow, ver, tenant, tenant}},
		{`INSERT INTO whitelist_entry (id, policy_version_id, tenant_id, position, subject_kind, subject_id, pack_id, target_kind, pattern, environment_id)
VALUES (?, ?, ?, 1, 'tenant', ?, 'fake', 'repository', 'a/b', ?)`, []any{entryDev, ver, tenant, tenant, dev}},
		{`INSERT INTO whitelist_entry (id, policy_version_id, tenant_id, position, subject_kind, subject_id, pack_id, target_kind, pattern, environment_id)
VALUES (?, ?, ?, 2, 'tenant', ?, 'fake', 'repository', 'c/*', NULL)`, []any{entryAll, ver, tenant, tenant}},
		{`INSERT INTO command_setting (tenant_id, pack_id, command_path, enabled, changed_by, changed_at) VALUES (?, 'fake', 'echo', 0, ?, ?)`, []any{tenant, person, at}},
	} {
		if _, err := raw.Exec(s.q, s.args...); err != nil {
			raw.Close()
			t.Fatalf("%s: %v", s.q, err)
		}
	}
	raw.Close()

	e := &env{t: t, dir: dir, packs: packs, noEnvironments: true}
	e.start(nil)
	e.tenant = tenant
	if e.core.LocalPerson().ID != person {
		t.Fatalf("a new person was created: %s", e.core.LocalPerson().ID)
	}
	set := e.current(tenant)
	if set == nil || len(set.Rules) != 3 || len(set.Whitelist) != 2 {
		t.Fatalf("current set %+v", set)
	}
	for i, want := range [][]string{{uat}, {dev}, nil} {
		if got := set.Rules[i].EnvironmentIDs; !slices.Equal(got, want) || (got == nil) != (want == nil) {
			t.Errorf("rule %d lists %#v, want %#v", i+1, got, want)
		}
	}
	for i, want := range [][]string{{dev}, nil} {
		if got := set.Whitelist[i].EnvironmentIDs; !slices.Equal(got, want) || (got == nil) != (want == nil) {
			t.Errorf("entry %d lists %#v, want %#v", i+1, got, want)
		}
	}
	// The migrated switch row is the every-environment row: switching the
	// command on replaces it.
	e.enable(tenant, "echo")
	e.enable(tenant, "show")
	err = e.core.DB().Read(context.Background(), func(tx storage.Tx) error {
		rows, err := tx.Tenant(tenant).ListCommandSettings("fake")
		if err != nil {
			return err
		}
		if len(rows) != 2 || rows[0].CommandPath != "echo" || !rows[0].Enabled || rows[0].EnvironmentID != "" || rows[1].CommandPath != "show" {
			t.Errorf("settings after the upgrade %+v", rows)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	e.addEnvConnection(tenant, "dev.example.test", dev)
	e.addEnvConnection(tenant, "uat.example.test", uat)

	for _, c := range []struct {
		env      string
		args     []string
		decision string
		rule     string // "" when the case does not pin the deciding rule
		entry    string
		hasEntry bool
	}{
		{env: "dev", args: []string{"fake", "echo", "-R", "a/b"}, decision: "allow", entry: entryDev, hasEntry: true},
		{env: "dev", args: []string{"fake", "echo", "-R", "c/d"}, decision: "allow", entry: entryAll, hasEntry: true},
		{env: "dev", args: []string{"fake", "echo", "-R", "x/y"}, decision: "deny"},
		{env: "uat", args: []string{"fake", "echo", "-R", "c/d"}, decision: "deny"},
		{env: "uat", args: []string{"fake", "echo", "-R", "a/b"}, decision: "deny"},
		{env: "dev", args: []string{"fake", "show", "1", "-R", "a/b"}, decision: "allow", entry: entryDev, hasEntry: true},
		{env: "dev", args: []string{"fake", "show", "1", "-R", "c/e"}, decision: "allow", entry: entryAll, hasEntry: true},
		{env: "uat", args: []string{"fake", "show", "1", "-R", "c/d"}, decision: "deny", rule: denyShowUat},
		{env: uat, args: []string{"fake", "show", "1", "-R", "c/d"}, decision: "deny", rule: denyShowUat},
	} {
		sim := e.simulate(alex, tenant, admin.SimulateInput{Args: c.args, Environment: c.env})
		if sim.Decision != c.decision || (c.rule != "" && deref(sim.RuleID) != c.rule) || (c.hasEntry && deref(sim.WhitelistEntryID) != c.entry) ||
			(c.decision == "allow" && !sim.WouldRun) {
			t.Errorf("%s %q: %s by %s (%s), rule %s, entry %s; want %s, rule %s, entry %s", c.env, c.args, sim.Decision, sim.DecisionSource,
				sim.DecisionReason, deref(sim.RuleID), deref(sim.WhitelistEntryID), c.decision, c.rule, c.entry)
		}
		if c.decision == "allow" && deref(sim.RuleID) == denyShowUat {
			t.Errorf("%s %q: allowed, naming the uat deny rule", c.env, c.args)
		}
	}
}
