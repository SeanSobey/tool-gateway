package core

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/token"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Environment lists and the switch per environment (D142, D143,
// D145): evaluation, scopes and the switch read lists.

// TestCommandUsablePrecedence is the precedence table of D142 through
// commandUsable, for a pack with environments (a request in uat) and for a
// glab-like request with none: general on, off or no row, times uat's row
// on, off or none. Wherever the switch says on, the command's review is
// still checked: a changed command is refused in every enabled cell,
// whichever row decided.
func TestCommandUsablePrecedence(t *testing.T) {
	t.Parallel()
	const uat = "uat0000000"
	ps := &packState{pack: &pack.Pack{ID: "fake", Command: "fake"}}
	type state int
	const (
		absent state = iota
		on
		off
	)
	name := map[state]string{absent: "none", on: "on", off: "off"}
	rows := func(general, envRow state) []*storage.CommandSetting {
		var out []*storage.CommandSetting
		if general != absent {
			out = append(out, &storage.CommandSetting{PackID: "fake", CommandPath: "echo", Enabled: general == on})
		}
		if envRow != absent {
			out = append(out, &storage.CommandSetting{PackID: "fake", CommandPath: "echo", EnvironmentID: uat, Enabled: envRow == on})
		}
		return out
	}
	for _, general := range []state{absent, on, off} {
		for _, envRow := range []state{absent, on, off} {
			for _, reqEnv := range []string{uat, ""} {
				wantOn, wantRow := false, "(no setting)"
				switch {
				case reqEnv != "" && envRow != absent:
					wantOn, wantRow = envRow == on, "(setting for environment "+uat+")"
				case general != absent:
					wantOn, wantRow = general == on, "(setting for every environment)"
				}
				cell := fmt.Sprintf("general %s, uat row %s, request in %q", name[general], name[envRow], reqEnv)
				for _, review := range []string{storage.ReviewReviewed, storage.ReviewChanged} {
					cl := &call{tenant: &storage.Tenant{Name: "team-a"}, envID: reqEnv, settings: map[string][]*storage.CommandSetting{"echo": rows(general, envRow)},
						review: map[string]string{"echo": review}}
					if reqEnv != "" {
						cl.envLabel = "uat"
					}
					ok, reason, msg := commandUsable(cl, ps, "echo", "read", reqEnv)
					switch {
					case !wantOn:
						if ok || reason != "command_setting: fake echo is not enabled "+wantRow {
							t.Errorf("%s: %t %q, want not enabled %s", cell, ok, reason, wantRow)
						}
						fix := `tg admin command enable fake echo --reason "<why>"`
						if reqEnv != "" {
							fix = `in environment uat; a tenant administrator enables it there with: tg admin command enable fake echo --env uat --reason "<why>"`
						}
						if !strings.Contains(msg, fix) {
							t.Errorf("%s: message %q, want %q", cell, msg, fix)
						}
					case review == storage.ReviewChanged:
						if ok || !strings.Contains(reason, "is changed, not reviewed") {
							t.Errorf("%s: a changed command: %t %q, want review required", cell, ok, reason)
						}
					case !ok:
						t.Errorf("%s: refused %q, want usable", cell, reason)
					}
				}
			}
		}
	}
}

// listsEnv is a core with a pack that has environments, connections in
// dev, sit and uat, and the AllowAll grant (every fake read enabled by its
// every-environment row and reviewed).
func listsEnv(t *testing.T) (e *env, dev, sit, uat string) {
	t.Helper()
	e = newEnvWith(t, envOptions{noConnection: true}, fakebackend.PackOptions{HasEnvironments: true}, fakebackend.AllowAll)
	dev, sit, uat = e.envID(e.tenant, "dev"), e.envID(e.tenant, "sit"), e.envID(e.tenant, "uat")
	e.addEnvConnection(e.tenant, "dev.example.test", dev)
	e.addEnvConnection(e.tenant, "sit.example.test", sit)
	e.addEnvConnection(e.tenant, "uat.example.test", uat)
	return e, dev, sit, uat
}

// writeTenantRules makes a new current version of the tenant's policy with
// rules and the current whitelist, and returns the rules as written.
func (e *env) writeTenantRules(rules []*storage.Rule) []*storage.Rule {
	e.t.Helper()
	cur := e.current(e.tenant)
	e.write(func(tx storage.Tx) error {
		_, _, _, err := storage.WriteVersion(tx.Tenant(e.tenant), storage.TenantPolicyName, e.core.LocalPerson().ID, "test: environment lists", time.Now(), rules, cur.Whitelist)
		return err
	})
	return e.current(e.tenant).Rules
}

func tenantRule(effect, pattern string, envs []string) *storage.Rule {
	return &storage.Rule{Effect: effect, SubjectKind: storage.SubjectTenant, PackID: "fake", CommandPattern: pattern, EnvironmentIDs: envs}
}

// runIn runs a command as alex with --env.
func (e *env) runIn(envRef string, args ...string) *wire.ExecResponse {
	e.t.Helper()
	return e.callAs(nil, wire.PathExec, wire.ExecRequest{Args: args, Env: envRef})
}

// TestEnvironmentListRulesDecide: a rule for [dev, sit] allows in dev and
// sit and not in uat; a deny for [uat] beats an allow for every
// environment there and nowhere else; a hand-made listed rule with no ids
// fails closed (its allow allows nothing, its deny denies everywhere) and
// so does a hand-made listed entry with no ids (it lets nothing through);
// the simulator names the deciding rule's list.
func TestEnvironmentListRulesDecide(t *testing.T) {
	t.Parallel()
	e, dev, sit, uat := listsEnv(t)
	rules := e.writeTenantRules([]*storage.Rule{
		tenantRule(storage.EffectAllow, "echo", []string{dev, sit}),
		tenantRule(storage.EffectAllow, "show", nil),
		tenantRule(storage.EffectDeny, "show", []string{uat}),
		tenantRule(storage.EffectAllow, "sleep", nil),
	})
	echoRule, showAll, showDeny := rules[0].ID, rules[1].ID, rules[2].ID
	if !slices.Equal(rules[0].EnvironmentIDs, []string{dev, sit}) {
		t.Fatalf("rule lists %v", rules[0].EnvironmentIDs)
	}
	for _, c := range []struct {
		env  string
		args []string
		exit int
		rule string
	}{
		{"dev", []string{"fake", "echo", "-R", "a/b"}, 0, echoRule},
		{"sit", []string{"fake", "echo", "-R", "a/b"}, 0, echoRule},
		{"uat", []string{"fake", "echo", "-R", "a/b"}, wire.ExitDenied, ""},
		{"dev", []string{"fake", "show", "1", "-R", "a/b"}, 0, showAll},
		{"uat", []string{"fake", "show", "1", "-R", "a/b"}, wire.ExitDenied, showDeny},
	} {
		r := e.runIn(c.env, c.args...)
		rec := e.lastRecord()
		if r.ExitCode != c.exit || rec.RuleID != c.rule {
			t.Errorf("%s %q: exit %d, rule %s (%v); want %d, rule %s", c.env, c.args, r.ExitCode, rec.RuleID, r.Messages, c.exit, c.rule)
		}
	}
	// The simulator names a one-environment rule's list, and none for a
	// rule with none.
	sim := e.simulate(alex, e.tenant, admin.SimulateInput{Args: []string{"fake", "show", "1", "-R", "a/b"}, Environment: "uat"})
	if deref(sim.RuleID) != showDeny || len(sim.RuleEnvironments) != 1 || sim.RuleEnvironments[0].ID != uat || sim.RuleEnvironments[0].Label != "uat" {
		t.Errorf("simulated uat show: rule %s, environments %+v", deref(sim.RuleID), sim.RuleEnvironments)
	}
	sim = e.simulate(alex, e.tenant, admin.SimulateInput{Args: []string{"fake", "show", "1", "-R", "a/b"}, Environment: "dev"})
	if deref(sim.RuleID) != showAll || sim.RuleEnvironments != nil {
		t.Errorf("simulated dev show: rule %s, environments %+v", deref(sim.RuleID), sim.RuleEnvironments)
	}

	// Hand-made listed rows with no ids, which nothing above storage
	// writes: a new version gets an allow for flood and a deny for sleep
	// marked listed with no join rows, and an entry for c/* likewise.
	rules = e.writeTenantRules([]*storage.Rule{
		tenantRule(storage.EffectAllow, "sleep", nil),
		tenantRule(storage.EffectAllow, "echo", nil),
	})
	version := rules[0].PolicyVersionID
	e.rawExec(fmt.Sprintf(`INSERT INTO rule (id, policy_version_id, tenant_id, position, effect, subject_kind, subject_id, pack_id, command_pattern, environments_listed)
VALUES ('%s', '%s', '%s', 10, 'allow', 'tenant', NULL, 'fake', 'flood', 1)`, ids.New(), version, e.tenant))
	e.rawExec(fmt.Sprintf(`INSERT INTO rule (id, policy_version_id, tenant_id, position, effect, subject_kind, subject_id, pack_id, command_pattern, environments_listed)
VALUES ('%s', '%s', '%s', 11, 'deny', 'tenant', NULL, 'fake', 'sleep', 1)`, ids.New(), version, e.tenant))
	e.rawExec(fmt.Sprintf(`INSERT INTO whitelist_entry (id, policy_version_id, tenant_id, position, subject_kind, subject_id, pack_id, target_kind, pattern, environments_listed)
VALUES ('%s', '%s', '%s', 10, 'tenant', NULL, 'fake', 'repository', 'c/*', 1)`, ids.New(), version, e.tenant))
	// Beside it, the same entry for d/* with no list, which does let its
	// targets through: only the marker differs.
	e.rawExec(fmt.Sprintf(`INSERT INTO whitelist_entry (id, policy_version_id, tenant_id, position, subject_kind, subject_id, pack_id, target_kind, pattern, environments_listed)
VALUES ('%s', '%s', '%s', 11, 'tenant', NULL, 'fake', 'repository', 'd/*', 0)`, ids.New(), version, e.tenant))
	for _, c := range []struct {
		env  string
		args []string
		why  string
	}{
		{"dev", []string{"fake", "flood", "-R", "a/b"}, "a listed allow with no ids allowed flood"},
		{"dev", []string{"fake", "sleep", "-R", "a/b"}, "a listed deny with no ids did not deny sleep"},
		{"uat", []string{"fake", "sleep", "-R", "a/b"}, "a listed deny with no ids did not deny sleep in uat"},
		{"dev", []string{"fake", "echo", "-R", "c/d"}, "a listed entry with no ids let c/d through"},
	} {
		if r := e.runIn(c.env, c.args...); r.ExitCode != wire.ExitDenied {
			t.Errorf("%s: %+v", c.why, r)
		}
	}
	if r := e.runIn("dev", "fake", "echo", "-R", "a/b"); r.ExitCode != 0 {
		t.Errorf("echo on a/b beside the hand-made rows: %+v", r)
	}
	if r := e.runIn("dev", "fake", "echo", "-R", "d/e"); r.ExitCode != 0 {
		t.Errorf("echo on d/e, the unlisted hand-made entry: %+v", r)
	}
	// The views cannot show such a row with one environment:
	// they refuse, never show it as every environment. So does an export,
	// rather than write the rule with no environment.
	if status, code, _ := e.api(alex, "GET", "/tenants/"+e.tenant+"/policy", nil); status != http.StatusInternalServerError || code != "internal" {
		t.Errorf("policy view of a hand-made listed rule: %d %s", status, code)
	}
	if status, code, _ := e.api(alex, "GET", "/tenants/"+e.tenant+"/policy/export", nil); status != http.StatusInternalServerError || code != "internal" {
		t.Errorf("export of a hand-made listed rule: %d %s", status, code)
	}
	if !strings.Contains(e.logs.String(), `lists the environments []`) {
		t.Errorf("the core log does not name the row:\n%s", e.logs.String())
	}
}

// TestEnvironmentListExportRefusesTwo: an export of a policy holding a rule
// or an entry for two environments refuses (the bundle carries one),
// naming the row in the core log; one environment exports as
// before.
func TestEnvironmentListExportRefusesTwo(t *testing.T) {
	t.Parallel()
	e, dev, sit, _ := listsEnv(t)
	e.writeTenantRules([]*storage.Rule{tenantRule(storage.EffectAllow, "echo", []string{dev})})
	if b := e.exportBundle(alex, e.tenant, ""); !strings.Contains(b.Bundle, "environment:") {
		t.Errorf("a one-environment rule: %s", b.Bundle)
	}
	rules := e.writeTenantRules([]*storage.Rule{tenantRule(storage.EffectAllow, "echo", []string{dev, sit})})
	if status, code, _ := e.api(alex, "GET", "/tenants/"+e.tenant+"/policy/export", nil); status != http.StatusInternalServerError || code != "internal" {
		t.Errorf("export of a two-environment rule: %d %s", status, code)
	}
	if want := "rule " + rules[0].ID + " lists the environments"; !strings.Contains(e.logs.String(), want) {
		t.Errorf("the core log does not say %q", want)
	}
	// An entry likewise.
	cur := e.current(e.tenant)
	e.write(func(tx storage.Tx) error {
		_, _, _, err := storage.WriteVersion(tx.Tenant(e.tenant), storage.TenantPolicyName, e.core.LocalPerson().ID, "test: an entry for two", time.Now(),
			[]*storage.Rule{tenantRule(storage.EffectAllow, "echo", nil)},
			append(cur.Whitelist, &storage.WhitelistEntry{SubjectKind: storage.SubjectTenant, PackID: "fake", TargetKind: "repository", Pattern: "two/*", EnvironmentIDs: []string{sit, dev}}))
		return err
	})
	if status, _, _ := e.api(alex, "GET", "/tenants/"+e.tenant+"/policy/export", nil); status != http.StatusInternalServerError {
		t.Errorf("export of a two-environment entry: %d", status)
	}
	// Evaluation reads the entry's list: two/x is reachable in sit and
	// dev, not in uat.
	for env, exit := range map[string]int{"dev": 0, "sit": 0, "uat": wire.ExitDenied} {
		if r := e.runIn(env, "fake", "echo", "-R", "two/x"); r.ExitCode != exit {
			t.Errorf("two/x in %s: %+v", env, r)
		}
	}
}

// TestExportRefusesEnvironmentSwitch: until the bundle carries switches per
// environment, an export refuses while the tenant has a switch
// row for one environment: written with the every-environment rows alone,
// "on, but off in uat" would come out on everywhere. The row is named in
// core.log.
func TestExportRefusesEnvironmentSwitch(t *testing.T) {
	t.Parallel()
	e, _, _, uat := listsEnv(t)
	if b := e.exportBundle(alex, e.tenant, ""); !strings.Contains(b.Bundle, "echo") {
		t.Fatalf("export before the uat row: %s", b.Bundle)
	}
	e.write(func(tx storage.Tx) error {
		now := time.Now()
		return tx.Tenant(e.tenant).PutCommandSetting(&storage.CommandSetting{PackID: "fake", CommandPath: "echo", EnvironmentID: uat, Enabled: false, ChangedAt: &now})
	})
	if status, code, _ := e.api(alex, "GET", "/tenants/"+e.tenant+"/policy/export", nil); status != http.StatusInternalServerError || code != "internal" {
		t.Errorf("export with echo off in uat: %d %s", status, code)
	}
	if want := "command setting fake echo for environment " + uat; !strings.Contains(e.logs.String(), want) {
		t.Errorf("the core log does not say %q", want)
	}
}

// TestScopeChainNoCommonEnvironmentWithoutEnvironments: a chain whose lists
// share no environment ([dev] under [sit]) allows nothing, also for a pack
// without environments, whose requests have none and which otherwise
// ignores the lists; a chain that shares one lets such a pack through.
func TestScopeChainNoCommonEnvironmentWithoutEnvironments(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	dev, sit := e.envID(e.tenant, "dev"), e.envID(e.tenant, "sit")
	parent, _ := e.listedScope(nil, []string{sit})
	child, childTok := e.listedScope(parent, []string{dev})
	status, r := e.as(childTok, wire.PathExec, wire.ExecRequest{Args: []string{"fake", "echo", "-R", "a/b"}})
	if want := "scopes " + child.ID + ", " + parent.ID + " share no environment, so they allow nothing"; status != http.StatusOK ||
		r.ExitCode != wire.ExitDenied || !strings.Contains(messages(r), want) {
		t.Errorf("[dev] under [sit], a pack without environments: %d %+v, want 121 %q", status, r, want)
	}
	var p idPage
	e.meRead(childTok, "GET", "/me/catalog", nil, &p)
	if len(p.Items) != 0 {
		t.Errorf("the catalog of a chain with no environment in common: %v", p.ids("path"))
	}
	if status, h := e.as(childTok, wire.PathHelp, wire.ExecRequest{Args: []string{"fake", "echo"}}); status != http.StatusOK || h.ExitCode != wire.ExitDenied {
		t.Errorf("help under that chain: %d %+v", status, h)
	}
	// The same pack under [dev] within [dev, sit]: the lists do not narrow it.
	wide, _ := e.listedScope(nil, []string{dev, sit})
	_, okTok := e.listedScope(wide, []string{dev})
	if status, r := e.as(okTok, wire.PathExec, wire.ExecRequest{Args: []string{"fake", "echo", "-R", "a/b"}}); status != http.StatusOK || r.ExitCode != 0 {
		t.Errorf("[dev] under [dev, sit], a pack without environments: %d %+v", status, r)
	}
}

// TestSwitchPerEnvironment: the switch through exec, help, the catalog and
// the simulator (D142, D58): the environment's row wins over the row for
// every environment, the refusal names the deciding row and the fix for
// the environment, and help and the catalog list exactly what exec runs
// in each environment. Review is still checked under an environment row.
func TestSwitchPerEnvironment(t *testing.T) {
	t.Parallel()
	e, dev, _, uat := listsEnv(t)
	put := func(path, envID string, enabled bool) {
		e.t.Helper()
		e.write(func(tx storage.Tx) error {
			now := time.Now()
			return tx.Tenant(e.tenant).PutCommandSetting(&storage.CommandSetting{PackID: "fake", CommandPath: path, EnvironmentID: envID, Enabled: enabled, ChangedAt: &now})
		})
	}
	help := func(envRef string) *wire.ExecResponse {
		return e.callAs(nil, wire.PathHelp, wire.ExecRequest{Args: []string{"fake", "echo"}, Env: envRef})
	}
	catalog := func(envRef string) []string {
		var p idPage
		e.meRead(e.sessionToken(alex), "GET", "/me/catalog?environment="+envRef, nil, &p)
		return p.ids("path")
	}
	check := func(when string, want map[string]bool) {
		t.Helper()
		for envRef, on := range want {
			r := e.runIn(envRef, "fake", "echo", "-R", "a/b")
			h := help(envRef)
			listed := slices.Contains(catalog(envRef), "echo")
			if (r.ExitCode == 0) != on || (h.ExitCode == 0) != on || listed != on {
				t.Errorf("%s, %s: exec %d %v, help %d, catalog %t; want usable %t", when, envRef, r.ExitCode, r.Messages, h.ExitCode, listed, on)
			}
		}
	}
	check("general on", map[string]bool{"dev": true, "uat": true})

	// uat's row off: uat is off, dev follows the general row.
	put("echo", uat, false)
	check("uat off", map[string]bool{"dev": true, "uat": false})
	r := e.runIn("uat", "fake", "echo", "-R", "a/b")
	rec := e.lastRecord()
	wantReason := "command_setting: fake echo is not enabled (setting for environment " + uat + ")"
	wantMsg := `" in environment uat; a tenant administrator enables it there with: tg admin command enable fake echo --env uat --reason "<why>"`
	if r.ExitCode != wire.ExitDenied || rec.DecisionReason != wantReason || !strings.HasPrefix(messages(r), `denied: fake echo is not enabled in tenant "`) ||
		!strings.HasSuffix(messages(r), wantMsg) {
		t.Errorf("uat refusal: %d %q %q\nwant %q\n%q", r.ExitCode, rec.DecisionReason, messages(r), wantReason, wantMsg)
	}
	sim := e.simulate(alex, e.tenant, admin.SimulateInput{Args: []string{"fake", "echo", "-R", "a/b"}, Environment: "uat"})
	if s := sim.CommandSetting; s == nil || s.Enabled || s.Row != policy.SwitchEnvironment || deref(s.EnvironmentID) != uat {
		t.Errorf("simulated uat setting %+v", s)
	}
	sim = e.simulate(alex, e.tenant, admin.SimulateInput{Args: []string{"fake", "echo", "-R", "a/b"}, Environment: "dev"})
	if s := sim.CommandSetting; s == nil || !s.Enabled || s.Row != policy.SwitchEvery || s.EnvironmentID != nil {
		t.Errorf("simulated dev setting %+v", s)
	}

	// General off, dev's row on: dev on, uat still off by its own row.
	put("echo", "", false)
	put("echo", dev, true)
	check("general off, dev on", map[string]bool{"dev": true, "uat": false})
	put("echo", uat, true)
	check("uat on again", map[string]bool{"dev": true, "uat": true})
	put("echo", dev, false)
	e.runIn("dev", "fake", "echo", "-R", "a/b")
	if rec := e.lastRecord(); rec.DecisionReason != "command_setting: fake echo is not enabled (setting for environment "+dev+")" {
		t.Errorf("dev refusal %q", rec.DecisionReason)
	}

	// Review is checked after the switch, whichever row decided.
	e.write(func(tx storage.Tx) error {
		p := tx.Platform()
		cmd, err := p.FindCommand("fake", "echo")
		if err != nil {
			return err
		}
		cmd.ReviewState = storage.ReviewChanged
		return p.UpdateCommand(cmd)
	})
	check("changed", map[string]bool{"uat": false})
	e.runIn("uat", "fake", "echo", "-R", "a/b")
	if rec := e.lastRecord(); rec.DecisionReason != "command_setting: fake echo is changed, not reviewed" {
		t.Errorf("a changed command with uat's row on: %q", rec.DecisionReason)
	}
	// A request refused before the switch carries no command_setting.
	sim = e.simulate(alex, e.tenant, admin.SimulateInput{Args: []string{"fake", "nope"}, Environment: "uat"})
	if sim.CommandSetting != nil {
		t.Errorf("an unknown command's setting %+v", sim.CommandSetting)
	}
}

// TestSwitchWithoutEnvironments: a pack without environments (glab-like)
// sees only the every-environment row: a row for an environment, which
// storage keeps but never decides for such a request, changes nothing,
// and a command with no row is off with "(no setting)".
func TestSwitchWithoutEnvironments(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, echoOnAB)
	dev := e.envID(e.tenant, "dev")
	e.write(func(tx storage.Tx) error {
		now := time.Now()
		return tx.Tenant(e.tenant).PutCommandSetting(&storage.CommandSetting{PackID: "fake", CommandPath: "echo", EnvironmentID: dev, Enabled: false, ChangedAt: &now})
	})
	if r := e.exec("fake", "echo", "-R", "a/b"); r.ExitCode != 0 {
		t.Errorf("echo with a dev row off: %+v", r)
	}
	sim := e.simulate(alex, e.tenant, admin.SimulateInput{Args: []string{"fake", "echo", "-R", "a/b"}})
	if s := sim.CommandSetting; s == nil || !s.Enabled || s.Row != policy.SwitchEvery {
		t.Errorf("simulated echo setting %+v", s)
	}
	r := e.exec("fake", "show", "1", "-R", "a/b")
	rec := e.lastRecord()
	if r.ExitCode != wire.ExitDenied || rec.DecisionReason != "command_setting: fake show is not enabled (no setting)" ||
		!strings.Contains(messages(r), `tg admin command enable fake show --reason "<why>"`) || strings.Contains(messages(r), "--env") {
		t.Errorf("show with no row: %d %q %v", r.ExitCode, rec.DecisionReason, r.Messages)
	}
	sim = e.simulate(alex, e.tenant, admin.SimulateInput{Args: []string{"fake", "show", "1", "-R", "a/b"}})
	if s := sim.CommandSetting; s == nil || s.Enabled || s.Row != policy.SwitchNone || s.EnvironmentID != nil {
		t.Errorf("simulated show setting %+v", s)
	}
}

// listedScope stores a scope for alex's session directly (the API takes one
// environment) and returns its token.
func (e *env) listedScope(parent *storage.Scope, envs []string) (*storage.Scope, string) {
	e.t.Helper()
	base := e.newScope(e.sessionToken(alex), e.tenant, scopeBody([]string{"fake echo"}, nil))
	row := e.scopeRow(e.tenant, base.Scope.ID)
	tok, hash := token.New(token.KindScope)
	s := &storage.Scope{ID: ids.New(), TenantID: e.tenant, SessionID: row.SessionID, PersonID: row.PersonID,
		Commands: []storage.ScopeCommand{{PackID: "fake", Pattern: "echo"}, {PackID: "fake", Pattern: "show"}}, Targets: []storage.ScopeTarget{},
		EnvironmentIDs: envs, MaxCalls: 20, TokenHash: hash, CreatedAt: time.Now(), ExpiresAt: row.ExpiresAt}
	if parent != nil {
		s.ParentScopeID = parent.ID
	}
	e.write(func(tx storage.Tx) error { return tx.Tenant(e.tenant).InsertScope(s) })
	return e.scopeRow(e.tenant, s.ID), tok
}

// TestScopeEnvironmentLists: a scope for two environments, used with no
// --env, chooses neither (123 and the message); with one of them it runs,
// with another it is refused naming both. A chain whose lists have nothing
// in common allows nothing. A child may not be wider than its parent, and
// a child that names none is checked in every environment it takes.
func TestScopeEnvironmentLists(t *testing.T) {
	t.Parallel()
	e, dev, sit, uat := listsEnv(t)
	two, tok := e.listedScope(nil, []string{dev, sit})
	if !slices.Equal(two.EnvironmentIDs, []string{dev, sit}) {
		t.Fatalf("scope lists %v", two.EnvironmentIDs)
	}
	run := func(tok, envRef string, args ...string) *wire.ExecResponse {
		t.Helper()
		status, r := e.as(tok, wire.PathExec, wire.ExecRequest{Args: args, Env: envRef})
		if status != http.StatusOK {
			t.Fatalf("%q in %q: status %d", args, envRef, status)
		}
		return r
	}
	r := run(tok, "", "fake", "echo", "-R", "a/b")
	if want := "this scope allows environments dev, sit: name one with --env"; r.ExitCode != wire.ExitGatewayError || !slices.Contains(r.Messages, want) {
		t.Errorf("no --env under a two-environment scope: %d %q, want 123 %q", r.ExitCode, messages(r), want)
	}
	// Help says the same as exec: 123 and the same line, not "policy
	// does not allow".
	status, h := e.as(tok, wire.PathHelp, wire.ExecRequest{Args: []string{"fake", "echo"}})
	if want := "this scope allows environments dev, sit: name one with --env"; status != http.StatusOK || h.ExitCode != wire.ExitGatewayError ||
		!slices.Contains(h.Messages, want) {
		t.Errorf("help with no --env under a two-environment scope: %d %d %q, want 123 %q", status, h.ExitCode, h.Messages, want)
	}
	if status, h := e.as(tok, wire.PathHelp, wire.ExecRequest{Args: []string{"fake", "echo"}, Env: "sit"}); status != http.StatusOK || h.ExitCode != 0 {
		t.Errorf("help with --env sit: %d %+v", status, h)
	}
	if r := run(tok, "sit", "fake", "echo", "-R", "a/b"); r.ExitCode != 0 {
		t.Errorf("--env sit: %+v", r)
	}
	r = run(tok, "uat", "fake", "echo", "-R", "a/b")
	if want := "scope " + two.ID + " allows only environments " + dev + ", " + sit; r.ExitCode != wire.ExitDenied || !strings.Contains(messages(r), want) {
		t.Errorf("--env uat: %d %v, want %q", r.ExitCode, r.Messages, want)
	}

	// A child listing uat under the [dev, sit] parent: nothing in common,
	// so nothing runs in any environment, and the catalog lists nothing.
	_, childTok := e.listedScope(two, []string{uat})
	for _, envRef := range []string{"dev", "sit", "uat"} {
		if r := run(childTok, envRef, "fake", "echo", "-R", "a/b"); r.ExitCode != wire.ExitDenied {
			t.Errorf("a chain with no environment in common ran in %s: %+v", envRef, r)
		}
		var p idPage
		e.meRead(childTok, "GET", "/me/catalog?environment="+envRef, nil, &p)
		if len(p.Items) != 0 {
			t.Errorf("the catalog of a chain with no environment in common, %s: %v", envRef, p.ids("path"))
		}
	}

	// A child of the [dev, sit] scope through the API: uat is wider than
	// its parent; dev is within it.
	e.refuseScope(tok, e.tenant, http.StatusForbidden, "wider_than_parent", scopeBody([]string{"fake echo"}, nil, "environment", "uat"))
	if status, _, data := e.apiAs(tok, "POST", "/tenants/"+e.tenant+"/scopes", scopeBody([]string{"fake echo"}, nil, "environment", "uat")); !strings.Contains(string(data),
		"the parent scope "+two.ID+" allows only environments "+dev+", "+sit) {
		t.Errorf("uat under [dev, sit]: %d %s", status, scrub(data))
	}
	child := e.newScope(tok, e.tenant, scopeBody([]string{"fake echo"}, nil, "environment", "dev"))
	if row := e.scopeRow(e.tenant, child.Scope.ID); !slices.Equal(row.EnvironmentIDs, []string{dev}) {
		t.Errorf("child under [dev, sit] naming dev lists %v", row.EnvironmentIDs)
	}

	// A child that names none takes [dev, sit], and every check runs in
	// both: echo switched off in sit, or show denied there by a rule,
	// refuses it, naming sit; dev alone still passes.
	e.write(func(tx storage.Tx) error {
		now := time.Now()
		return tx.Tenant(e.tenant).PutCommandSetting(&storage.CommandSetting{PackID: "fake", CommandPath: "echo", EnvironmentID: sit, Enabled: false, ChangedAt: &now})
	})
	status, code, data := e.apiAs(tok, "POST", "/tenants/"+e.tenant+"/scopes", scopeBody([]string{"fake echo"}, nil))
	if status != http.StatusForbidden || code != "wider_than_parent" || !strings.Contains(string(data), "not enabled and reviewed in this tenant in environment sit") {
		t.Errorf("a child taking [dev, sit] with echo off in sit: %d %s %s", status, code, scrub(data))
	}
	e.newScope(tok, e.tenant, scopeBody([]string{"fake echo"}, nil, "environment", "dev"))
	cur := e.current(e.tenant)
	e.write(func(tx storage.Tx) error {
		_, _, _, err := storage.WriteVersion(tx.Tenant(e.tenant), storage.TenantPolicyName, e.core.LocalPerson().ID, "test: show denied in sit", time.Now(),
			append(append([]*storage.Rule{}, cur.Rules...), tenantRule(storage.EffectDeny, "show", []string{sit})), cur.Whitelist)
		return err
	})
	status, code, data = e.apiAs(tok, "POST", "/tenants/"+e.tenant+"/scopes", scopeBody([]string{"fake show"}, nil))
	if status != http.StatusForbidden || code != "wider_than_parent" || !strings.Contains(string(data), "your session's policy does not allow in environment sit") {
		t.Errorf("a child taking [dev, sit] with show denied in sit: %d %s %s", status, code, scrub(data))
	}
	e.newScope(tok, e.tenant, scopeBody([]string{"fake show"}, nil, "environment", "dev"))
}
