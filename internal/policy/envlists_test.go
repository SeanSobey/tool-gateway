package policy

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// Environment lists (D143) and the per-environment switch (D142).

const (
	envDev = "E-DEV"
	envSit = "E-SIT"
)

// hostileEnv is an id that looks like dev's with a right-to-left override
// on the end; it must never match dev.
var hostileEnv = envDev + string(rune(0x202E))

// TestEnvironmentListRules: compiled from stored rows, a rule for [dev,
// sit] allows in dev and sit and not in uat or with no environment; a deny
// for [uat] beats an allow for every environment there and nowhere else;
// and a hand-made listed rule or entry with no ids fails closed (an allow
// allows nothing, a deny denies everywhere, an entry lets nothing through).
func TestEnvironmentListRules(t *testing.T) {
	rows := &storage.PolicySet{
		Policy:  &storage.Policy{ID: "POL-T", TenantID: tenantA},
		Version: &storage.PolicyVersion{ID: "V-TEN", Number: 1},
		Rules: []*storage.Rule{
			{ID: "R-LIST", Effect: "allow", SubjectKind: "tenant", PackID: "glab", CommandPattern: "ci status", EnvironmentIDs: []string{envDev, envSit}},
			{ID: "R-ALL", Effect: "allow", SubjectKind: "tenant", PackID: "glab", CommandPattern: "mr *"},
			{ID: "R-UAT", Effect: "deny", SubjectKind: "tenant", PackID: "glab", CommandPattern: "mr *", EnvironmentIDs: []string{envUAT}},
			{ID: "R-EMPTY-ALLOW", Effect: "allow", SubjectKind: "tenant", PackID: "glab", CommandPattern: "issue list", EnvironmentIDs: []string{}},
			{ID: "R-REPO", Effect: "allow", SubjectKind: "tenant", PackID: "glab", CommandPattern: "repo view"},
			{ID: "R-EMPTY-DENY", Effect: "deny", SubjectKind: "tenant", PackID: "glab", CommandPattern: "repo view", EnvironmentIDs: []string{}},
		},
		Whitelist: []*storage.WhitelistEntry{
			{ID: "W-EMPTY", SubjectKind: "tenant", PackID: "glab", TargetKind: "repository", Pattern: "empty/*", EnvironmentIDs: []string{}},
			{ID: "W-LIST", SubjectKind: "tenant", PackID: "glab", TargetKind: "repository", Pattern: "lists/*", EnvironmentIDs: []string{envDev, envSit}},
			{ID: "W-ALL", SubjectKind: "tenant", PackID: "glab", TargetKind: "repository", Pattern: "group/*"},
		},
	}
	tenant := Compile(rows)
	// Compiling copies the lists: a later change to the rows changes nothing.
	rows.Rules[0].EnvironmentIDs[0] = envUAT
	if !slices.Equal(tenant.Rules[0].Environments, []string{envDev, envSit}) || tenant.Rules[1].Environments != nil ||
		tenant.Rules[3].Environments == nil || len(tenant.Rules[3].Environments) != 0 || tenant.Whitelist[0].Environments == nil {
		t.Fatalf("compiled lists %+v %+v", tenant.Rules, tenant.Whitelist)
	}
	l := Layers{Platform: set("", "V-PLAT", []Rule{allowRule("R-P", "*")}, nil), Tenant: tenant}
	in := func(cmd, repo, env string) *Request {
		r := req(cmd, repo)
		r.EnvironmentID = env
		return r
	}
	for _, c := range []struct {
		cmd, repo, env string
		allow          bool
		rule, entry    string
	}{
		{"ci status", "group/a", envDev, true, "R-LIST", "W-ALL"},
		{"ci status", "group/a", envSit, true, "R-LIST", "W-ALL"},
		{"ci status", "group/a", envUAT, false, "", ""},
		{"ci status", "group/a", "", false, "", ""},
		{"ci status", "group/a", hostileEnv, false, "", ""},
		{"ci status", "group/a", strings.ToLower(envDev), false, "", ""},
		// Deny for [uat] beats allow for every environment, in uat only.
		{"mr list", "group/a", envUAT, false, "R-UAT", ""},
		{"mr list", "group/a", envDev, true, "R-ALL", "W-ALL"},
		{"mr list", "group/a", "", true, "R-ALL", "W-ALL"},
		// A listed allow with no ids allows nothing, in any environment.
		{"issue list", "group/a", envDev, false, "", ""},
		{"issue list", "group/a", "", false, "", ""},
		// A listed deny with no ids denies everywhere, over an allow for all.
		{"repo view", "group/a", envDev, false, "R-EMPTY-DENY", ""},
		{"repo view", "group/a", "", false, "R-EMPTY-DENY", ""},
		// Entries: a listed entry with no ids lets nothing through; a
		// listed one only in its environments.
		{"mr list", "empty/a", envDev, false, "", ""},
		{"mr list", "empty/a", "", false, "", ""},
		{"mr list", "lists/a", envSit, true, "R-ALL", "W-LIST"},
		{"mr list", "lists/a", envUAT, false, "R-UAT", ""},
		{"mr list", "lists/a", "", false, "", ""},
	} {
		d := ev.Decide(l, in(c.cmd, c.repo, c.env))
		if d.Allow != c.allow || d.RuleID != c.rule || d.WhitelistEntryID != c.entry {
			t.Errorf("%s on %s in %q: allow %t, rule %q, entry %q (%s); want %t, %q, %q", c.cmd, c.repo, c.env, d.Allow, d.RuleID, d.WhitelistEntryID, d.Reason, c.allow, c.rule, c.entry)
		}
		if got := ev.AllowsCommand(l, in(c.cmd, c.repo, c.env)); c.allow && !got {
			t.Errorf("%s in %q: AllowsCommand disagrees with Decide", c.cmd, c.env)
		}
	}
	// The narrow-only checks of a scope's targets see the same lists.
	if why := WhitelistCovers(l, in("", "", envDev), "repository", "empty/a"); why == "" {
		t.Error("a listed entry with no ids covered a scope pattern")
	}
	if why := WhitelistCovers(l, in("", "", envSit), "repository", "lists/a"); why != "" {
		t.Errorf("lists/a in sit: %s", why)
	}
	if why := WhitelistCovers(l, in("", "", envUAT), "repository", "lists/a"); why == "" {
		t.Error("lists/a covered in uat")
	}
	// Entry.InEnvironment, as the core's target line uses it.
	if tenant.Whitelist[0].InEnvironment(envDev) || tenant.Whitelist[0].InEnvironment("") || !tenant.Whitelist[1].InEnvironment(envSit) ||
		tenant.Whitelist[1].InEnvironment(hostileEnv) || !tenant.Whitelist[2].InEnvironment("") {
		t.Error("InEnvironment")
	}
}

// TestCheckScopesEnvironmentLists: a scope that lists environments holds a
// request for a pack with environments to them, with a reason that names
// them; a pack without environments ignores the list; a listed scope with
// no ids allows nothing for any pack; in a chain each listing scope must
// hold the request (their intersection), and a chain whose lists share no
// environment allows nothing for any pack.
func TestCheckScopesEnvironmentLists(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	scope := func(id string, envs []string) *storage.Scope {
		return &storage.Scope{ID: id, Commands: []storage.ScopeCommand{{PackID: "glab", Pattern: "*"}}, EnvironmentIDs: envs, MaxCalls: 5, ExpiresAt: now.Add(time.Hour)}
	}
	in := func(env string) *Request {
		r := req("mr list", "group/a")
		r.EnvironmentID = env
		return r
	}
	two, none, empty := scope("S2", []string{envDev, envSit}), scope("S0", nil), scope("SE", []string{})
	for _, c := range []struct {
		chain   []*storage.Scope
		env     string
		hasEnvs bool
		allow   bool
		reason  string
	}{
		{[]*storage.Scope{two}, envDev, true, true, ""},
		{[]*storage.Scope{two}, envSit, true, true, ""},
		{[]*storage.Scope{two}, envUAT, true, false, "scope S2 allows only environments " + envDev + ", " + envSit},
		{[]*storage.Scope{two}, "", true, false, "scope S2 allows only environments"},
		{[]*storage.Scope{two}, hostileEnv, true, false, "allows only environments"},
		{[]*storage.Scope{two}, "", false, true, ""}, // a pack without environments ignores the list
		{[]*storage.Scope{scope("S1", []string{envDev})}, envSit, true, false, "scope S1 allows only environment " + envDev},
		{[]*storage.Scope{none}, envUAT, true, true, ""},
		{[]*storage.Scope{empty}, envDev, true, false, "scope SE lists no environment, so it allows nothing"},
		{[]*storage.Scope{empty}, "", false, false, "scope SE lists no environment, so it allows nothing"},
		// A chain: the child lists dev, the parent dev and sit; sit is
		// refused by the child, dev by neither. A parent listing sit only
		// leaves no environment in common.
		{[]*storage.Scope{scope("C", []string{envDev}), two}, envDev, true, true, ""},
		{[]*storage.Scope{scope("C", []string{envDev}), two}, envSit, true, false, "scope C allows only environment " + envDev},
		// No environment in common: nothing, for every pack, packs without
		// environments included.
		{[]*storage.Scope{scope("C", []string{envDev}), scope("P", []string{envSit})}, envDev, true, false, "scopes C, P share no environment, so they allow nothing"},
		{[]*storage.Scope{scope("C", []string{envDev}), scope("P", []string{envSit})}, "", false, false, "scopes C, P share no environment, so they allow nothing"},
		{[]*storage.Scope{scope("C", []string{envDev}), none, scope("P", []string{hostileEnv})}, "", false, false, "scopes C, P share no environment"},
		{[]*storage.Scope{scope("C", []string{envDev}), none, two}, "", false, true, ""}, // dev in common
		{[]*storage.Scope{none, empty}, envDev, true, false, "scope SE lists no environment"},
		{[]*storage.Scope{scope("C", []string{envDev}), empty}, "", false, false, "scope SE lists no environment"},
	} {
		d := CheckScopes(c.chain, in(c.env), c.hasEnvs, now)
		if d.Allow != c.allow || d.Limited || !strings.Contains(d.Reason, c.reason) {
			t.Errorf("%q (environments %t): %+v, want allow %t, reason %q", c.env, c.hasEnvs, d, c.allow, c.reason)
		}
	}
}

// TestCommandSwitchPrecedence: the precedence table of D142. The row for
// the request's environment wins over the every-environment row, which
// wins over none (disabled); a request with no environment sees only the
// every-environment row; a row for another environment, or an id that only
// looks like the request's, never decides.
func TestCommandSwitchPrecedence(t *testing.T) {
	type state int
	const (
		absent state = iota
		on
		off
	)
	name := map[state]string{absent: "none", on: "on", off: "off"}
	row := func(env string, s state) []*storage.CommandSetting {
		if s == absent {
			return nil
		}
		return []*storage.CommandSetting{{PackID: "glab", CommandPath: "mr list", EnvironmentID: env, Enabled: s == on}}
	}
	for _, general := range []state{absent, on, off} {
		for _, envRow := range []state{absent, on, off} {
			for _, reqEnv := range []string{envUAT, ""} {
				// The environment row comes first in one order and last in
				// the other: order never matters.
				for _, envFirst := range []bool{true, false} {
					var rows []*storage.CommandSetting
					if envFirst {
						rows = append(append(rows, row(envUAT, envRow)...), row("", general)...)
					} else {
						rows = append(append(rows, row("", general)...), row(envUAT, envRow)...)
					}
					// Noise: another environment's row, and a hostile id.
					rows = append(rows, row(envDev, on)...)
					rows = append(rows, row(envUAT+string(rune(0x202E)), on)...)
					wantOn, wantBy := false, SwitchNone
					switch {
					case reqEnv != "" && envRow != absent:
						wantOn, wantBy = envRow == on, SwitchEnvironment
					case general != absent:
						wantOn, wantBy = general == on, SwitchEvery
					}
					gotOn, gotBy := CommandSwitch(rows, reqEnv)
					if gotOn != wantOn || gotBy != wantBy {
						t.Errorf("general %s, uat row %s, request in %q (env row first %t): %t by %s, want %t by %s",
							name[general], name[envRow], reqEnv, envFirst, gotOn, gotBy, wantOn, wantBy)
					}
				}
			}
		}
	}
	if on, by := CommandSwitch(nil, envDev); on || by != SwitchNone {
		t.Errorf("no rows: %t %s", on, by)
	}
	if on, by := CommandSwitch([]*storage.CommandSetting{nil}, ""); on || by != SwitchNone {
		t.Errorf("a nil row: %t %s", on, by)
	}
}

// TestEnvironmentListHelpers checks the list operations the core's scope
// chains and the ceiling use. Ids compare exactly: case and hidden
// characters make another id.
func TestEnvironmentListHelpers(t *testing.T) {
	dev, devSit, empty := []string{envDev}, []string{envDev, envSit}, []string{}
	for _, c := range []struct {
		list []string
		env  string
		want bool
	}{
		{nil, "", true}, {nil, envDev, true}, {dev, envDev, true}, {dev, "", false}, {dev, envSit, false},
		{dev, hostileEnv, false}, {dev, strings.ToLower(envDev), false}, {empty, "", false}, {empty, envDev, false},
	} {
		if got := InEnvironments(c.list, c.env); got != c.want {
			t.Errorf("InEnvironments(%q, %q) = %t", c.list, c.env, got)
		}
	}
	for _, c := range []struct {
		a, b []string
		want bool
	}{
		{nil, nil, true}, {nil, dev, true}, {dev, nil, true}, {dev, devSit, true}, {[]string{envSit}, dev, false},
		{empty, nil, false}, {nil, empty, false}, {empty, empty, false}, {[]string{hostileEnv}, dev, false},
	} {
		if got := EnvironmentsMeet(c.a, c.b); got != c.want {
			t.Errorf("EnvironmentsMeet(%q, %q) = %t", c.a, c.b, got)
		}
	}
	for _, c := range []struct {
		outer, inner []string
		want         bool
	}{
		{nil, nil, true}, {nil, devSit, true}, {devSit, dev, true}, {dev, devSit, false}, {dev, nil, false},
		{dev, empty, true}, {empty, dev, false}, {dev, []string{hostileEnv}, false},
	} {
		if got := EnvironmentsCover(c.outer, c.inner); got != c.want {
			t.Errorf("EnvironmentsCover(%q, %q) = %t", c.outer, c.inner, got)
		}
	}
	for _, c := range []struct {
		lists [][]string
		want  []string // nil for no restriction
	}{
		{nil, nil},
		{[][]string{nil, nil}, nil},
		{[][]string{nil, devSit}, devSit},
		{[][]string{devSit, nil, []string{envSit, envUAT}}, []string{envSit}},
		{[][]string{[]string{envSit, envDev}, devSit}, []string{envSit, envDev}}, // the first listed one's order
		{[][]string{dev, []string{envSit}}, empty},
		{[][]string{nil, empty}, empty},
		{[][]string{dev, []string{hostileEnv}}, empty},
	} {
		got := IntersectEnvironments(c.lists...)
		if !slices.Equal(got, c.want) || (got == nil) != (c.want == nil) {
			t.Errorf("IntersectEnvironments(%q) = %#v, want %#v", c.lists, got, c.want)
		}
	}
	// The input is never changed.
	first := []string{envDev, envSit}
	IntersectEnvironments(first, dev)
	if !slices.Equal(first, devSit) {
		t.Errorf("IntersectEnvironments changed its input: %q", first)
	}
	if got := fmt.Sprint(EnvironmentsText(dev), "|", EnvironmentsText(devSit)); got != "environment "+envDev+"|environments "+envDev+", "+envSit {
		t.Errorf("EnvironmentsText: %s", got)
	}
}
