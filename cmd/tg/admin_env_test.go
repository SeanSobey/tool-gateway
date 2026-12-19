package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/storage/sqlite"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Tests of tg admin environment (D81 to D83) against the fake-backend
// core: every verb, NAME by id and by label, the core's own message for an
// unknown or retired NAME, the refusals in plain words, and a tenant
// administrator who is not a platform administrator.

const envWhy = "--reason=an environment e2e test"

// envList is tg admin environment list --json [--all], by label.
func (e *e2e) envList(all bool) map[string]map[string]any {
	e.t.Helper()
	args := []string{"admin", "environment", "list", "--json"}
	if all {
		args = append(args, "--all")
	}
	out, _ := e.mustTG(0, args...)
	m := map[string]map[string]any{}
	for _, it := range jsonLines(e.t, out) {
		m[it["label"].(string)] = it
	}
	return m
}

func TestE2EEnvironmentCommands(t *testing.T) {
	t.Parallel()
	e := newE2E(t, fakebackend.PackOptions{HasEnvironments: true}, "")

	// The four the test core has, active, in order.
	out, _ := e.mustTG(0, "admin", "environment", "list")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 5 || !strings.HasPrefix(lines[0], "POSITION") || !strings.Contains(lines[0], "LABEL") || !strings.Contains(lines[0], "DESCRIPTION") {
		t.Fatalf("list:\n%s", out)
	}
	for i, label := range []string{"dev", "sit", "uat", "prod"} {
		f := strings.Fields(lines[i+1])
		if len(f) < 5 || f[0] != string(rune('1'+i)) || f[1] != label || f[4] != "active" {
			t.Errorf("list line %d: %q", i+1, lines[i+1])
		}
	}
	if !strings.Contains(lines[4], " yes ") {
		t.Errorf("prod is not shown as production: %q", lines[4])
	}
	envs := e.envList(false)
	uat := envs["uat"]["id"].(string)

	// Flags first: no reason, a short one, no label, an extra argument.
	for _, args := range [][]string{
		{"admin", "environment", "add", "--label", "qa"},
		{"admin", "environment", "add", "--label", "qa", "--reason", "short"},
		{"admin", "environment", "add", envWhy},
		{"admin", "environment", "add", "qa", "--label", "qa", envWhy},
		{"admin", "environment", "label", "uat", "--label", "UAT"},
		{"admin", "environment", "label", "uat", envWhy},
		{"admin", "environment", "describe", "uat", envWhy},
		{"admin", "environment", "production", "uat", envWhy},
		{"admin", "environment", "production", "uat", "--on", "--off", envWhy},
		{"admin", "environment", "move", "uat", envWhy},
		{"admin", "environment", "move", "uat", "--to", "first", envWhy},
		{"admin", "environment", "retire", envWhy},
		{"admin", "environment", "retire", "uat"},
		{"admin", "environment", "list", "extra"},
	} {
		e.mustTG(exitUsage, args...)
	}

	// add prints the new id and says to use it in scripts and files.
	out, _ = e.mustTG(0, "admin", "environment", "add", "--label", "Pre-prod", "--description", "the last stop", "--production", envWhy)
	envs = e.envList(false)
	pre := envs["Pre-prod"]
	if pre == nil || pre["is_production"] != true || pre["description"] != "the last stop" || pre["position"] != float64(5) {
		t.Fatalf("add: %v\n%s", pre, out)
	}
	preID := pre["id"].(string)
	if !strings.Contains(out, "added environment Pre-prod with the id "+preID) || !strings.Contains(out, "should name it by its id, "+preID) {
		t.Errorf("add:\n%s", out)
	}
	_, errOut := e.mustTG(exitFailed, "admin", "environment", "add", "--label", "PRE-PROD", envWhy)
	if !strings.Contains(errOut, "another active environment has that label") || !strings.Contains(errOut, "(label_taken)") {
		t.Errorf("a taken label: %s", errOut)
	}
	_, errOut = e.mustTG(exitFailed, "admin", "environment", "add", "--label", uat, envWhy)
	if !strings.Contains(errOut, "(invalid_label)") {
		t.Errorf("a label that is an id: %s", errOut)
	}
	_, errOut = e.mustTG(exitFailed, "admin", "environment", "add", "--label", "bell\atoll", envWhy)
	if !strings.Contains(errOut, "(invalid_label)") || strings.Contains(errOut, "\a") {
		t.Errorf("a control character: %q", errOut)
	}
	// --json is the core's answer.
	out, _ = e.mustTG(0, "admin", "environment", "add", "--label", "qa", envWhy, "--json")
	var qa map[string]any
	if err := json.Unmarshal([]byte(out), &qa); err != nil || qa["label"] != "qa" || qa["status"] != "active" || !policy.IsEnvironmentID(qa["id"].(string)) {
		t.Fatalf("add --json: %s %v", out, err)
	}
	qaID := qa["id"].(string)

	// label, by id and by label (case aside).
	out, _ = e.mustTG(0, "admin", "environment", "label", preID, "--label", "Staging", envWhy)
	if !strings.Contains(out, "changed environment Pre-prod ("+preID+")") || !strings.Contains(out, "label:       Staging") {
		t.Errorf("label by id:\n%s", out)
	}
	out, _ = e.mustTG(0, "admin", "environment", "label", "STAGING", "--label", "staging", envWhy)
	if !strings.Contains(out, "label:       staging") {
		t.Errorf("label by label:\n%s", out)
	}
	_, errOut = e.mustTG(exitFailed, "admin", "environment", "label", "staging", "--label", "staging", envWhy)
	if !strings.Contains(errOut, "already is as asked; nothing was changed (unchanged)") {
		t.Errorf("unchanged: %s", errOut)
	}
	_, errOut = e.mustTG(exitFailed, "admin", "environment", "label", "staging", "--label", "UAT", envWhy)
	if !strings.Contains(errOut, "(label_taken)") {
		t.Errorf("label taken: %s", errOut)
	}

	// describe, production, move.
	out, _ = e.mustTG(0, "admin", "environment", "describe", "staging", "--description", "before production", envWhy)
	if !strings.Contains(out, "description: before production") {
		t.Errorf("describe:\n%s", out)
	}
	out, _ = e.mustTG(0, "admin", "environment", "describe", "staging", "--description", "", envWhy)
	if !strings.Contains(out, "description: -") {
		t.Errorf("describe to empty:\n%s", out)
	}
	out, _ = e.mustTG(0, "admin", "environment", "production", "staging", "--off", envWhy)
	if !strings.Contains(out, "production:  no") {
		t.Errorf("production --off:\n%s", out)
	}
	_, errOut = e.mustTG(exitFailed, "admin", "environment", "production", "staging", "--off", envWhy)
	if !strings.Contains(errOut, "(unchanged)") {
		t.Errorf("production unchanged: %s", errOut)
	}
	out, _ = e.mustTG(0, "admin", "environment", "move", "qa", "--to", "1", envWhy)
	if !strings.Contains(out, "position:    1") {
		t.Errorf("move:\n%s", out)
	}
	_, errOut = e.mustTG(exitFailed, "admin", "environment", "move", "qa", "--to", "99", envWhy)
	if !strings.Contains(errOut, "the place was refused") || !strings.Contains(errOut, "(invalid_position)") {
		t.Errorf("move too far: %s", errOut)
	}
	out, _ = e.mustTG(0, "admin", "environment", "list")
	lines = strings.Split(strings.TrimSpace(out), "\n")
	var order []string
	for _, l := range lines[1:] {
		order = append(order, strings.Fields(l)[1])
	}
	if strings.Join(order, " ") != "qa dev sit uat prod staging" {
		t.Errorf("order after the move: %v\n%s", order, out)
	}

	// An unknown NAME: the core's own message, naming what the core has.
	_, errOut = e.mustTG(exitFailed, "admin", "environment", "retire", "nowhere", envWhy)
	if !strings.Contains(errOut, `no environment "nowhere" on this core; this core has: qa (`+qaID+`), dev (`) {
		t.Errorf("unknown NAME: %s", errOut)
	}

	// Retire: refused while an active connection uses it, with the counts.
	e.mustTG(0, "admin", "connection", "add", "--pack", "fake", "--host", "uat.example.test", "--env", "uat", "--name", "fake-uat", envWhy)
	_, errOut = e.mustTG(exitFailed, "admin", "environment", "retire", "uat", envWhy)
	if !strings.Contains(errOut, "environment uat ("+uat+") is still in use, so it was not retired (environment_in_use)") ||
		!strings.Contains(errOut, "1 active connection (tenant ") {
		t.Errorf("retire in use: %s", errOut)
	}
	// Once disabled, the connection no longer keeps it in use.
	e.mustTG(0, "admin", "connection", "disable", "fake-uat", envWhy)
	out, _ = e.mustTG(0, "admin", "environment", "retire", "uat", envWhy, "--json")
	var retired map[string]any
	if err := json.Unmarshal([]byte(out), &retired); err != nil || retired["status"] != "retired" || retired["retired_at"] == nil {
		t.Fatalf("retire --json: %s %v", out, err)
	}
	// The disabled connection still shows its label, marked retired.
	out, _ = e.mustTG(0, "admin", "connection", "show", "fake-uat")
	if !strings.Contains(out, "environment:           uat (retired)\n") {
		t.Errorf("connection show of a retired environment:\n%s", out)
	}
	// list hides it, --all shows it.
	if _, ok := e.envList(false)["uat"]; ok {
		t.Error("list shows a retired environment")
	}
	if all := e.envList(true); all["uat"] == nil || all["uat"]["status"] != "retired" {
		t.Errorf("list --all: %v", all)
	}
	out, _ = e.mustTG(0, "admin", "environment", "list", "--all")
	if !strings.Contains(out, "retired") {
		t.Errorf("list --all:\n%s", out)
	}
	// A retired one cannot be named again: the shared message says so.
	for _, name := range []string{"uat", uat} {
		_, errOut = e.mustTG(exitFailed, "admin", "environment", "label", name, "--label", "qa2", envWhy)
		if !strings.Contains(errOut, `no environment "`+name+`" on this core (retired); this core has: `) {
			t.Errorf("retired NAME %q: %s", name, errOut)
		}
	}
	// Its label may be used again.
	e.mustTG(0, "admin", "environment", "add", "--label", "uat", envWhy)

	// Every change is audited at the platform level.
	out, _ = e.mustTG(0, "admin", "audit", "list", "--all", "--last", "200", "--json")
	for action, want := range map[string]int{"environment.create": 3, "environment.label": 2, "environment.describe": 2,
		"environment.production.set": 1, "environment.move": 1, "environment.retire": 1} {
		if n := strings.Count(out, `"action":"`+action+`"`); n != want {
			t.Errorf("%d %s events, want %d", n, action, want)
		}
	}
	e.mustTG(0, "admin", "audit", "verify")
}

// newTenantAdminE2E is a core whose local person is a tenant administrator
// of their own tenant and not a platform administrator: another person was
// made platform administrator before the core first started. It has the
// four test environments.
func newTenantAdminE2E(t *testing.T) *e2e {
	t.Helper()
	home := t.TempDir()
	packs := filepath.Join(t.TempDir(), "packs")
	if err := fakebackend.WritePack(packs, fakebackend.PackOptions{HasEnvironments: true}); err != nil {
		t.Fatal(err)
	}
	if err := fakebackend.WriteConfig(home, packs); err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.Open(filepath.Join(home, state.DBFile))
	if err != nil {
		t.Fatal(err)
	}
	err = db.Write(context.Background(), func(tx storage.Tx) error {
		return tx.Platform().InsertPerson(&storage.Person{ID: ids.New(), DisplayName: "pat.platform", ExternalID: "uid-e2e-platform",
			IsPlatformAdmin: true, Status: storage.StatusActive})
	})
	if err != nil {
		t.Fatal(err)
	}
	seedTestEnvironments(t, db)
	db.Close()
	e := &e2e{t: t, home: home, cwd: t.TempDir()}
	t.Cleanup(e.stopCore)
	return e
}

func TestE2EEnvironmentTenantAdmin(t *testing.T) {
	t.Parallel()
	e := newTenantAdminE2E(t)
	out, _ := e.mustTG(0, "admin", "whoami", "--json")
	var me struct {
		Person struct {
			IsPlatformAdmin bool `json:"is_platform_admin"`
		} `json:"person"`
		Memberships []struct {
			Role string `json:"role"`
		} `json:"memberships"`
	}
	if err := json.Unmarshal([]byte(out), &me); err != nil || me.Person.IsPlatformAdmin || len(me.Memberships) != 1 || me.Memberships[0].Role != "admin" {
		t.Fatalf("whoami: %s %v", out, err)
	}

	// Reading is anyone's; every change is a platform administrator's.
	if envs := e.envList(false); len(envs) != 4 {
		t.Fatalf("list: %v", envs)
	}
	for _, args := range [][]string{
		{"admin", "environment", "add", "--label", "qa", envWhy},
		{"admin", "environment", "label", "uat", "--label", "UAT", envWhy},
		{"admin", "environment", "describe", "uat", "--description", "user acceptance", envWhy},
		{"admin", "environment", "production", "uat", "--on", envWhy},
		{"admin", "environment", "move", "uat", "--to", "1", envWhy},
		{"admin", "environment", "retire", "uat", envWhy},
	} {
		_, errOut := e.mustTG(wire.ExitDenied, args...)
		if !strings.Contains(errOut, "only a platform administrator can add or change environments (forbidden)") {
			t.Errorf("tg %s: %s", strings.Join(args, " "), errOut)
		}
	}
	if envs := e.envList(true); len(envs) != 4 || envs["uat"]["is_production"] != false {
		t.Errorf("a refused change changed something: %v", envs)
	}

	// A bundle that would create an environment: the plan says a platform
	// administrator must, and the import is refused with nothing written.
	id, err := policy.NewEnvironmentID()
	if err != nil {
		t.Fatal(err)
	}
	qa := &policy.BundleEnvRef{ID: id, Label: "qa"}
	b := &policy.Bundle{Schema: policy.BundleSchema, Name: "team", Version: 1,
		Environments: []policy.BundleEnvironment{{ID: id, Label: "qa"}},
		Rules:        []policy.BundleRule{{Effect: "deny", Subject: policy.BundleSubject{Kind: "tenant"}, Pack: "fake", Command: "show", Environment: qa}}}
	text, err := policy.MarshalBundle(b)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "team.yaml")
	if err := os.WriteFile(file, text, 0o644); err != nil {
		t.Fatal(err)
	}
	out, _ = e.mustTG(0, "admin", "policy", "import", "--file", file, "--dry-run")
	if !strings.Contains(out, "qa ("+id+"): NEEDS A PLATFORM ADMINISTRATOR") || !strings.Contains(out, "The import will be refused (platform_admin_required)") {
		t.Errorf("plan:\n%s", out)
	}
	_, errOut := e.mustTG(exitFailed, "admin", "policy", "import", "--file", file, "--yes", envWhy)
	if !strings.Contains(errOut, "only a platform administrator may create one") || !strings.Contains(errOut, "(platform_admin_required)") {
		t.Errorf("import: %s", errOut)
	}
	if envs := e.envList(true); len(envs) != 4 {
		t.Errorf("a refused import created an environment: %v", envs)
	}
}

// TestE2EEnvironmentEmptyCore: a core with no environments says so, and
// how to add one, wherever one is named.
func TestE2EEnvironmentEmptyCore(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	packs := filepath.Join(t.TempDir(), "packs")
	if err := fakebackend.WritePack(packs, fakebackend.PackOptions{HasEnvironments: true}); err != nil {
		t.Fatal(err)
	}
	if err := fakebackend.WriteConfig(home, packs); err != nil {
		t.Fatal(err)
	}
	e := &e2e{t: t, home: home, cwd: t.TempDir()}
	t.Cleanup(e.stopCore)
	out, _ := e.mustTG(0, "admin", "environment", "list")
	if !strings.Contains(out, "this core has no active environments") || !strings.Contains(out, "tg admin environment add --label NAME") {
		t.Errorf("list on an empty core:\n%s", out)
	}
	_, errOut := e.mustTG(exitFailed, "admin", "environment", "retire", "dev", envWhy)
	if !strings.Contains(errOut, `no environment "dev" on this core; this core has no environments yet: add one with tg admin environment add --label NAME`) {
		t.Errorf("an empty core: %s", errOut)
	}
}
