package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/policy"
)

// TestE2EPolicyBundleLocal: tg admin policy import --local (D83). A
// member's personal file adds to the team's: its lines are marked
// (yours), a line the team file has already is shown as skipped, the plan
// prints the files' environments first (one the personal file brings is
// created), both hashes are checked, and a personal file changed after its
// hash was taken is refused.
func TestE2EPolicyBundleLocal(t *testing.T) {
	t.Parallel()
	e := newE2E(t, fakebackend.PackOptions{HasEnvironments: true}, "")
	dir := t.TempDir()
	e.mustTG(0, "admin", "policy", "rule", "add", "--effect", "allow", "--pack", "fake", "--command", "echo", "--env", "uat", bundleWhy)
	e.mustTG(0, "admin", "whitelist", "add", "--pack", "fake", "--kind", "repository", "--pattern", "a/b", "--env", "uat", bundleWhy)
	e.mustTG(0, "admin", "tenant", "create", "--name", "team-member", "--kind", "team", bundleWhy)
	team := filepath.Join(dir, "team.yaml")
	e.mustTG(0, "admin", "policy", "export", "--out", team, "--name", "platform-team")
	tb := readBundle(t, team)
	if len(tb.Rules) != 1 || tb.Rules[0].Environment == nil || tb.Rules[0].Environment.Label != "uat" {
		t.Fatalf("team bundle: %+v", tb)
	}
	uat := *tb.Rules[0].Environment

	// The personal file: the team's rule again (skipped), a deny rule and
	// an entry of its own, and a rule in an environment of its own.
	qaID, err := policy.NewEnvironmentID()
	if err != nil {
		t.Fatal(err)
	}
	qa := &policy.BundleEnvRef{ID: qaID, Label: "qa"}
	var uatEnv policy.BundleEnvironment
	for _, en := range tb.Environments {
		if en.ID == uat.ID {
			uatEnv = en
		}
	}
	tenant := policy.BundleSubject{Kind: "tenant"}
	mine := &policy.Bundle{Schema: policy.BundleSchema, Name: "dana", Version: 2, Note: "my extra reads",
		Environments: []policy.BundleEnvironment{uatEnv, {ID: qaID, Label: "qa", Description: "my own test box"}},
		Rules: []policy.BundleRule{
			tb.Rules[0],
			{Effect: "deny", Subject: tenant, Pack: "fake", Command: "show", Environment: &uat},
			{Effect: "allow", Subject: tenant, Pack: "fake", Command: "echo", Environment: qa},
		},
		Whitelist: []policy.BundleEntry{{Subject: tenant, Pack: "fake", TargetKind: "repository", Pattern: "m/*", Environment: &uat}},
	}
	text, err := policy.MarshalBundle(mine)
	if err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(dir, "mine.yaml")
	if err := os.WriteFile(local, text, 0o644); err != nil {
		t.Fatal(err)
	}
	teamSum, localSum := policy.BundleHash(mustRead(t, team)), policy.BundleHash(text)
	imp := func(extra ...string) []string {
		return append([]string{"admin", "policy", "import", "--tenant", "team-member", "--file", team, "--local", local}, extra...)
	}

	// Flags first.
	for _, args := range [][]string{
		{"admin", "policy", "import", "--tenant", "team-member", "--file", team, "--local-sha256", strings.TrimPrefix(localSum, "sha256:"), "--dry-run"},
		imp("--dry-run", "--local-sha256", "abc"),
		{"admin", "policy", "import", "--tenant", "team-member", "--file", team, "--local", "", "--dry-run"},
	} {
		e.mustTG(exitUsage, args...)
	}

	before := e.versions("team-member")
	out, _ := e.mustTG(0, imp("--dry-run", "--sha256", teamSum, "--local-sha256", localSum)...)
	for _, want := range []string{
		"with your personal policy dana version 2 (lines marked (yours); it only adds)",
		"its note: my extra reads", "its sha256: " + localSum,
		"ENVIRONMENTS the files list:",
		"uat (" + uat.ID + "): exists here\n",
		"qa (" + qaID + "): WILL BE CREATED here with this id, label and production flag, at the end of the list  (yours)",
		`+ rule   allow  tenant  fake  "echo"  env uat` + "\n",
		`+ rule   deny  tenant  fake  "show"  env uat  (yours)`,
		`+ rule   allow  tenant  fake  "echo"  env qa  (yours)`,
		"+ entry  tenant  fake  repository  m/*  env uat  (yours)",
		"Skipped from your personal file: 1 line is already in the team file (left out, not refused):",
		`= rule   allow  tenant  fake  "echo"  env uat  (already in the team file)`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("plan: no %q in\n%s", want, out)
		}
	}
	envAt, removedAt, rulesAt, skippedAt := strings.Index(out, "ENVIRONMENTS"), strings.Index(out, "REMOVED"), strings.Index(out, "\nRules: "), strings.Index(out, "Skipped from")
	if envAt < 0 || !(envAt < removedAt && removedAt < rulesAt && rulesAt < skippedAt) {
		t.Errorf("sections out of order (environments %d, removed %d, rules %d, skipped %d):\n%s", envAt, removedAt, rulesAt, skippedAt, out)
	}

	// The personal file changed after its hash was taken: refused, nothing
	// written, and the message names the personal file.
	changed := append(append([]byte{}, text...), []byte("# one more line\n")...)
	if err := os.WriteFile(local, changed, 0o644); err != nil {
		t.Fatal(err)
	}
	_, errOut := e.mustTG(exitFailed, imp("--yes", bundleWhy, "--sha256", teamSum, "--local-sha256", localSum)...)
	if !strings.Contains(errOut, "your personal file's hash is "+policy.BundleHash(changed)+", not the "+localSum+" given with --local-sha256 (sha256_mismatch)") {
		t.Errorf("changed personal file: %s", errOut)
	}
	if n := e.versions("team-member"); n != before {
		t.Errorf("a refused import wrote a version")
	}
	if _, ok := e.envList(true)["qa"]; ok {
		t.Error("a refused import created an environment")
	}
	if err := os.WriteFile(local, text, 0o644); err != nil {
		t.Fatal(err)
	}

	// The import, with both hashes.
	out, _ = e.mustTG(0, imp("--yes", bundleWhy, "--sha256", teamSum, "--local-sha256", localSum)...)
	if !strings.Contains(out, "environments created: qa ("+qaID+")") {
		t.Errorf("import:\n%s", out)
	}
	if env := e.envList(false)["qa"]; env == nil || env["id"] != qaID || env["description"] != "my own test box" {
		t.Errorf("qa after the import: %v", env)
	}
	out, _ = e.mustTG(0, "admin", "policy", "history", "--tenant", "team-member", "--json")
	if !strings.Contains(out, "import team policy platform-team v") || !strings.Contains(out, "with personal policy dana v2") {
		t.Errorf("history: %s", out)
	}
	out, _ = e.mustTG(0, "admin", "policy", "show", "--tenant", "team-member", "--json")
	if strings.Count(out, `"effect":"deny"`)+strings.Count(out, `"effect": "deny"`) != 1 {
		t.Errorf("the personal file's deny rule is not in the version:\n%s", out)
	}
}

// TestE2EPolicyBundleRelabelledEnvironment: a file that gives this core's
// production environment another environment's label and no production
// flag. The plan prints this core's label and flag, says loudly how the
// file differs, names the rule's environment by this core's label, and the
// import changes neither.
func TestE2EPolicyBundleRelabelledEnvironment(t *testing.T) {
	t.Parallel()
	e := newE2E(t, fakebackend.PackOptions{HasEnvironments: true}, "")
	prod := e.envList(false)["prod"]
	prodID := prod["id"].(string)
	spoof := &policy.BundleEnvRef{ID: prodID, Label: "dev"}
	b := &policy.Bundle{Schema: policy.BundleSchema, Name: "team", Version: 1,
		Environments: []policy.BundleEnvironment{{ID: prodID, Label: "dev", Production: false}},
		Rules:        []policy.BundleRule{{Effect: "allow", Subject: policy.BundleSubject{Kind: "tenant"}, Pack: "fake", Command: "echo", Environment: spoof}}}
	text, err := policy.MarshalBundle(b)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "team.yaml")
	if err := os.WriteFile(file, text, 0o644); err != nil {
		t.Fatal(err)
	}
	out, _ := e.mustTG(0, "admin", "policy", "import", "--file", file, "--dry-run")
	for _, want := range []string{
		"prod (" + prodID + "), production: exists here; DIFFERS: the team file calls it \"dev\" and does not mark it production; the import changes neither",
		`+ rule   allow  tenant  fake  "echo"  env prod` + "\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("plan: no %q in\n%s", want, out)
		}
	}
	e.mustTG(0, "admin", "policy", "import", "--file", file, "--yes", bundleWhy)
	if got := e.envList(false)["prod"]; got == nil || got["id"] != prodID || got["is_production"] != true {
		t.Errorf("prod after the import: %v", got)
	}
}
