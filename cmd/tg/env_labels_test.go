package main

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Tests that the plain-text views print an environment's label, not its id
// (D83), and the CLI's words for environment_retired on export and rollback.

const labelsWhy = "--reason=an environment label test"

// hasEnvColumn reports whether some table row holding marker ends
// with the given ENV cell.
func hasEnvColumn(out, marker, want string) bool {
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, marker) && strings.HasSuffix(strings.TrimSpace(line), want) {
			return true
		}
	}
	return false
}

// hasEntryEnvColumn is hasEnvColumn for a whitelist row, whose last cells
// are ENV and then ACCESS (D146): the row ends with the ENV cell want and
// the ACCESS cell access.
func hasEntryEnvColumn(out, marker, want, access string) bool {
	for _, line := range strings.Split(out, "\n") {
		rest, ok := strings.CutSuffix(strings.TrimSpace(line), "  "+access)
		if strings.Contains(line, marker) && ok && strings.HasSuffix(strings.TrimSpace(rest), want) {
			return true
		}
	}
	return false
}

func TestE2EEnvironmentLabelsInViews(t *testing.T) {
	t.Parallel()
	e := newE2E(t, fakebackend.PackOptions{HasEnvironments: true}, fakebackend.AllowAll)
	uat := e.envList(false)["uat"]["id"].(string)

	e.mustTG(0, "admin", "policy", "rule", "add", "--effect", "allow", "--pack", "fake", "--command", "echo", "--env", uat, labelsWhy)
	e.mustTG(0, "admin", "whitelist", "add", "--pack", "fake", "--kind", "repository", "--pattern", "lab/el", "--env", uat, labelsWhy)

	// policy show and whitelist list print the label, never the id.
	out, _ := e.mustTG(0, "admin", "policy", "show")
	if strings.Contains(out, uat) || !hasEnvColumn(out, "echo", "uat") || !hasEntryEnvColumn(out, "lab/el", "uat", "read") {
		t.Errorf("policy show:\n%s", out)
	}
	out, _ = e.mustTG(0, "admin", "whitelist", "list")
	if strings.Contains(out, uat) || !hasEntryEnvColumn(out, "lab/el", "uat", "read") {
		t.Errorf("whitelist list:\n%s", out)
	}
	// --json is the core's own answer: the id and the reference.
	out, _ = e.mustTG(0, "admin", "policy", "show", "--json")
	var shown struct {
		Rules []struct {
			EnvironmentID string `json:"environment_id"`
			Environment   *struct {
				Label string `json:"label"`
			} `json:"environment"`
		} `json:"rules"`
	}
	if err := json.Unmarshal([]byte(out), &shown); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range shown.Rules {
		if r.EnvironmentID == uat && r.Environment != nil && r.Environment.Label == "uat" {
			found = true
		}
	}
	if !found {
		t.Errorf("policy show --json:\n%s", out)
	}

	// policy test looks the label up; it needs a connection in uat.
	e.mustTG(0, "admin", "connection", "add", "--pack", "fake", "--host", "uat.example.test", "--env", "uat", "--name", "fake-uat", labelsWhy)

	out, _ = e.mustTG(0, "admin", "policy", "test", "--env", "uat", "fake", "echo", "--repo", "lab/el")
	if !strings.Contains(out, "environment:     uat\n") || strings.Contains(out, uat) {
		t.Errorf("policy test:\n%s", out)
	}
	out, _ = e.mustTG(0, "admin", "policy", "test", "fake", "echo", "--repo", "lab/el")
	if !strings.Contains(out, "environment:     -\n") {
		t.Errorf("policy test without an environment:\n%s", out)
	}

	// scope show prints the label, and "(retired)" once it is retired.
	out, _ = e.mustTG(0, "scope", "create", "--allow", "fake echo", "--env", "uat", "--max-calls", "3")
	createOut := out
	m := scopeIDRe.FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("scope create:\n%s", out)
	}
	scope := m[1]
	out, _ = e.mustTG(0, "scope", "show", scope)
	if !strings.Contains(out, "environment: uat\n") || strings.Contains(out, uat) {
		t.Errorf("scope show:\n%s", out)
	}

	// tg whitelist show, run with the scope's own token, prints the label.
	if tm := scopeTokenRe.FindStringSubmatch(createOut); tm == nil {
		t.Fatalf("scope create printed no token:\n%s", createOut)
	} else {
		saved := e.extra
		e.extra = append(append([]string{}, saved...), wire.EnvScope+"="+tm[1])
		out, _ = e.mustTG(0, "whitelist", "show")
		e.extra = saved
		if !strings.Contains(out, "scope "+scope+": targets") || !strings.Contains(out, "environment uat\n") || strings.Contains(out, uat) {
			t.Errorf("whitelist show under the scope:\n%s", out)
		}
	}

	// Stop using uat: the scope is revoked, the rule and entry removed. The
	// version that had them is rolled back to once uat is retired.
	e.mustTG(0, "scope", "revoke", scope)
	out, _ = e.mustTG(0, "admin", "policy", "show", "--json")
	var ids struct {
		Rules []struct {
			ID            string `json:"id"`
			EnvironmentID string `json:"environment_id"`
		} `json:"rules"`
		Whitelist []struct {
			ID            string `json:"id"`
			EnvironmentID string `json:"environment_id"`
		} `json:"whitelist"`
		Version struct {
			Number int `json:"number"`
		} `json:"version"`
	}
	if err := json.Unmarshal([]byte(out), &ids); err != nil {
		t.Fatal(err)
	}
	withUat := ids.Version.Number
	for _, r := range ids.Rules {
		if r.EnvironmentID == uat {
			e.mustTG(0, "admin", "policy", "rule", "remove", r.ID, labelsWhy)
		}
	}
	// Removing the rule made a new version, so the entry has a new id.
	out, _ = e.mustTG(0, "admin", "policy", "show", "--json")
	ids.Whitelist = nil
	if err := json.Unmarshal([]byte(out), &ids); err != nil {
		t.Fatal(err)
	}
	for _, w := range ids.Whitelist {
		if w.EnvironmentID == uat {
			e.mustTG(0, "admin", "whitelist", "remove", w.ID, labelsWhy)
		}
	}
	e.mustTG(0, "admin", "connection", "disable", "fake-uat", labelsWhy)
	e.mustTG(0, "admin", "environment", "retire", "uat", labelsWhy)

	out, _ = e.mustTG(0, "scope", "show", scope)
	if !strings.Contains(out, "environment: uat (retired)\n") {
		t.Errorf("scope show of a retired environment:\n%s", out)
	}

	// Rollback to the version that names retired uat: refused in words.
	code, _, errOut := e.tg("admin", "policy", "rollback", strconv.Itoa(withUat), labelsWhy)
	if code != exitFailed || !strings.Contains(errOut, "names an environment this core has retired, so it cannot be made current again (environment_retired)") ||
		!strings.Contains(errOut, "uat ("+uat+")") {
		t.Errorf("rollback: exit %d: %s", code, errOut)
	}

	// A current version that names a retired environment (as an older core
	// may have left it), written with the core stopped: the views mark it,
	// and export refuses it.
	e.mustTG(0, "core", "stop")
	db := e.db()
	err := db.Write(context.Background(), func(tx storage.Tx) error {
		tenants, err := tx.Platform().ListTenants(storage.Page{})
		if err != nil || len(tenants) == 0 {
			return err
		}
		ps := tx.Tenant(tenants[0].ID)
		cur, err := storage.CurrentSet(ps)
		if err != nil {
			return err
		}
		author := ""
		if v, err := ps.GetPolicyVersion(cur.Policy.CurrentVersionID); err == nil {
			author = v.AuthorPersonID
		}
		rules := append([]*storage.Rule(nil), cur.Rules...)
		rules = append(rules, &storage.Rule{Effect: storage.EffectDeny, SubjectKind: storage.SubjectTenant, SubjectID: tenants[0].ID,
			PackID: "fake", CommandPattern: "sleep", EnvironmentIDs: []string{uat}})
		entries := append([]*storage.WhitelistEntry(nil), cur.Whitelist...)
		entries = append(entries, &storage.WhitelistEntry{SubjectKind: storage.SubjectTenant, SubjectID: tenants[0].ID,
			PackID: "fake", TargetKind: "repository", Pattern: "old/uat", EnvironmentIDs: []string{uat}})
		_, _, _, err = storage.WriteVersion(ps, storage.TenantPolicyName, author, "test: names retired uat", time.Now(), rules, entries)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	db.Close()

	out, _ = e.mustTG(0, "admin", "policy", "show")
	if strings.Contains(out, uat) || !hasEnvColumn(out, "sleep", "uat (retired)") || !hasEntryEnvColumn(out, "old/uat", "uat (retired)", "read") {
		t.Errorf("policy show with a retired environment:\n%s", out)
	}
	out, _ = e.mustTG(0, "admin", "whitelist", "list")
	if !hasEntryEnvColumn(out, "old/uat", "uat (retired)", "read") {
		t.Errorf("whitelist list with a retired environment:\n%s", out)
	}
	code, _, errOut = e.tg("admin", "policy", "export")
	if code != exitFailed || !strings.Contains(errOut, "the policy names an environment this core has retired, so it cannot be exported (environment_retired)") ||
		!strings.Contains(errOut, "uat ("+uat+")") {
		t.Errorf("export: exit %d: %s", code, errOut)
	}
}

// TestE2EPolicyTestSwitchAndRuleEnvironments: tg admin policy test prints
// the switch row that decided (D142), by the environment's label, and the
// deciding rule's environments (D143); --json carries command_setting and
// rule_environments as the core sent them.
func TestE2EPolicyTestSwitchAndRuleEnvironments(t *testing.T) {
	t.Parallel()
	e := newE2E(t, fakebackend.PackOptions{HasEnvironments: true}, fakebackend.AllowAll)
	uat := e.envList(false)["uat"]["id"].(string)
	e.mustTG(0, "admin", "connection", "add", "--pack", "fake", "--host", "uat.example.test", "--env", "uat", "--name", "fake-uat", labelsWhy)
	e.mustTG(0, "admin", "policy", "rule", "add", "--effect", "deny", "--pack", "fake", "--command", "show", "--env", "uat", labelsWhy)

	out, _ := e.mustTG(0, "admin", "policy", "test", "--env", "uat", "fake", "show", "1", "--repo", "a/b")
	if !strings.Contains(out, "decision:        deny") || !strings.Contains(out, " (environment uat)\n") || strings.Contains(out, uat) ||
		!strings.Contains(out, "command setting: enabled (row for every environment)\n") {
		t.Errorf("policy test of show in uat:\n%s", out)
	}
	out, _ = e.mustTG(0, "admin", "policy", "test", "--env", "uat", "fake", "echo", "--repo", "a/b")
	if !strings.Contains(out, "decision:        allow") || strings.Contains(out, "(environment") {
		t.Errorf("policy test of echo, decided by a rule for every environment:\n%s", out)
	}
	out, _ = e.mustTG(0, "admin", "policy", "test", "--env", "uat", "fake", "nope")
	if strings.Contains(out, "command setting:") {
		t.Errorf("policy test of an unknown command printed a setting:\n%s", out)
	}

	// A row for uat (the CLI writes them; here with the core
	// stopped) decides in uat, and the line names uat by its label.
	e.mustTG(0, "core", "stop")
	db := e.db()
	err := db.Write(context.Background(), func(tx storage.Tx) error {
		tenants, err := tx.Platform().ListTenants(storage.Page{})
		if err != nil || len(tenants) == 0 {
			return err
		}
		now := time.Now()
		return tx.Tenant(tenants[0].ID).PutCommandSetting(&storage.CommandSetting{PackID: "fake", CommandPath: "echo", EnvironmentID: uat, Enabled: false, ChangedAt: &now})
	})
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	out, _ = e.mustTG(0, "admin", "policy", "test", "--env", "uat", "fake", "echo", "--repo", "a/b")
	// The reason names the row by id, as the execution log holds it; the
	// setting line and the message use the label.
	if !strings.Contains(out, "command setting: disabled (row for uat)\n") || !strings.Contains(out, "--env uat") ||
		!strings.Contains(out, "(setting for environment "+uat+")") {
		t.Errorf("policy test with uat's row off:\n%s", out)
	}
	out, _ = e.mustTG(0, "admin", "policy", "test", "--json", "--env", "uat", "--", "fake", "show", "1", "--repo", "a/b")
	var sim struct {
		CommandSetting *struct {
			EnvironmentID *string `json:"environment_id"`
			Enabled       bool    `json:"enabled"`
			Row           string  `json:"row"`
		} `json:"command_setting"`
		RuleEnvironments []struct {
			ID    string `json:"id"`
			Label string `json:"label"`
		} `json:"rule_environments"`
	}
	if err := json.Unmarshal([]byte(out), &sim); err != nil || sim.CommandSetting == nil || sim.CommandSetting.Row != "every" ||
		sim.CommandSetting.EnvironmentID != nil || len(sim.RuleEnvironments) != 1 || sim.RuleEnvironments[0].ID != uat {
		t.Errorf("policy test --json: %s %v", out, err)
	}
}
