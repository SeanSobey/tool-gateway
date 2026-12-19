package policy

import (
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// Secondary targets (decision D56): a Jira project or a Confluence
// space inside an Atlassian site, checked at every layer.

const site = "jira.example.test"

func twgAllow(id string) Rule {
	return Rule{ID: id, Effect: "allow", SubjectKind: "tenant", Pack: "twg", Pattern: "*"}
}

func siteEntry(id, pattern string) Entry {
	return Entry{ID: id, SubjectKind: "tenant", Pack: "twg", TargetKind: "site", Pattern: pattern}
}

func projectEntry(id, pattern, parent string) Entry {
	return Entry{ID: id, SubjectKind: "tenant", Pack: "twg", TargetKind: "project", Pattern: pattern, Parent: parent}
}

// twgReq is a request on site for a command acting in a project; project
// "" names none.
func twgReq(cmd, siteValue, project string) *Request {
	r := &Request{TenantID: tenantA, PersonID: personP, Pack: "twg", Command: cmd, HasTarget: true,
		Target: &grammar.Target{Kind: "site", Value: siteValue, Source: "flag:site"}, SecondaryKind: "project"}
	if project != "" {
		r.Secondary = &grammar.Target{Kind: "project", Value: project, Source: "argument:id"}
	}
	return r
}

// TestSecondaryWhitelistLevels checks the tenant layer: no project entries
// for a site means site only; any project entry means a command must name
// a matching project, and a command that names none needs "*"; an entry
// for another site, or a space entry, does not count.
func TestSecondaryWhitelistLevels(t *testing.T) {
	platform := set("", "V-PLAT", []Rule{twgAllow("R-P")}, nil)
	tenant := set(tenantA, "V-TEN", []Rule{twgAllow("R-T")}, []Entry{siteEntry("W-SITE", site), siteEntry("W-OTHER", "other.example.test")})
	l := Layers{Platform: platform, Tenant: tenant}

	// No project entries: as before secondary targets.
	for _, p := range []string{"ABC", ""} {
		if d := ev.Decide(l, twgReq("jira workitem get", site, p)); !d.Allow || d.WhitelistEntryID != "W-SITE" || d.SecondaryWhitelistEntryID != "" {
			t.Errorf("no project entries, project %q: %+v", p, d)
		}
	}

	// Project entries for the site.
	tenant.Whitelist = append(tenant.Whitelist, projectEntry("W-ABC", "ABC", site),
		projectEntry("W-ELSE", "XYZ", "other.example.test"),
		Entry{ID: "W-SPACE", SubjectKind: "tenant", Pack: "twg", TargetKind: "space", Pattern: "*", Parent: site})
	if d := ev.Decide(l, twgReq("jira workitem get", site, "ABC")); !d.Allow || d.SecondaryWhitelistEntryID != "W-ABC" || !strings.Contains(d.Reason, "project ABC") {
		t.Errorf("a listed project: %+v", d)
	}
	for _, c := range []struct{ project, want string }{
		{"XYZ", "does not allow"},    // listed for another site only
		{"abc", "does not allow"},    // exact in case
		{"ABC2", "does not allow"},   // not a prefix match
		{"", "names no project"},     // a query, an issue number
		{"~alex", "does not allow"},  // not a valid key: matches no exact entry
		{"AB/C", "does not allow"},   // never a valid key
		{"ABC/..", "does not allow"}, // never a valid key
	} {
		d := ev.Decide(l, twgReq("jira workitem query", site, c.project))
		if d.Allow || d.Source != SourceWhitelist || d.PolicyVersionID != "V-TEN" || !strings.Contains(d.Reason, c.want) {
			t.Errorf("project %q: %+v", c.project, d)
		}
	}
	// The other site has its own project entries: XYZ only.
	if d := ev.Decide(l, twgReq("jira workitem get", "other.example.test", "XYZ")); !d.Allow || d.SecondaryWhitelistEntryID != "W-ELSE" {
		t.Errorf("the other site's project: %+v", d)
	}
	if d := ev.Decide(l, twgReq("jira workitem get", "other.example.test", "ABC")); d.Allow {
		t.Errorf("a project listed only for another site: %+v", d)
	}

	// "*" lets through any project and a command that names none.
	tenant.Whitelist = append(tenant.Whitelist, projectEntry("W-ANY", "*", site))
	for _, p := range []string{"XYZ", "", "~alex"} {
		if d := ev.Decide(l, twgReq("jira workitem query", site, p)); !d.Allow || d.SecondaryWhitelistEntryID != "W-ANY" {
			t.Errorf("under *, project %q: %+v", p, d)
		}
	}
	// The first matching entry by position is named.
	if d := ev.Decide(l, twgReq("jira workitem get", site, "ABC")); d.SecondaryWhitelistEntryID != "W-ABC" {
		t.Errorf("first match: %+v", d)
	}
}

// TestSecondaryPlatformCeiling checks that the platform's project entries
// are a ceiling: a tenant cannot reach a project the platform excludes,
// even with "*", and the platform's "*" does not widen a tenant's list.
func TestSecondaryPlatformCeiling(t *testing.T) {
	platform := set("", "V-PLAT", []Rule{twgAllow("R-P")}, []Entry{projectEntry("W-P-ABC", "ABC", site)})
	tenant := set(tenantA, "V-TEN", []Rule{twgAllow("R-T")}, []Entry{siteEntry("W-SITE", site), projectEntry("W-T-ANY", "*", site)})
	l := Layers{Platform: platform, Tenant: tenant}
	// The platform has no site entries, so it sets no ceiling on sites.
	if d := ev.Decide(l, twgReq("jira workitem get", site, "ABC")); !d.Allow || d.WhitelistEntryID != "W-SITE" || d.SecondaryWhitelistEntryID != "W-T-ANY" {
		t.Errorf("a project the platform allows: %+v", d)
	}
	for _, p := range []string{"XYZ", ""} {
		d := ev.Decide(l, twgReq("jira workitem query", site, p))
		if d.Allow || d.Source != SourceWhitelist || d.PolicyVersionID != "V-PLAT" || !strings.Contains(d.Reason, "platform whitelist") {
			t.Errorf("project %q the platform excludes: %+v", p, d)
		}
	}
	// A tenant entry for a project the platform excludes adds nothing.
	tenant.Whitelist = []Entry{siteEntry("W-SITE", site), projectEntry("W-T-XYZ", "XYZ", site)}
	if d := ev.Decide(l, twgReq("jira workitem get", site, "XYZ")); d.Allow || d.PolicyVersionID != "V-PLAT" {
		t.Errorf("a tenant cannot add a project the platform excludes: %+v", d)
	}
	// The platform's "*" lifts nothing at the tenant's level.
	platform.Whitelist = []Entry{projectEntry("W-P-ANY", "*", site)}
	if d := ev.Decide(l, twgReq("jira workitem get", site, "ABC")); d.Allow || d.PolicyVersionID != "V-TEN" {
		t.Errorf("the platform's * over the tenant's XYZ: %+v", d)
	}
	if d := ev.Decide(l, twgReq("jira workitem get", site, "XYZ")); !d.Allow || d.SecondaryWhitelistEntryID != "W-T-XYZ" {
		t.Errorf("XYZ under both: %+v", d)
	}
}

// TestSecondaryProfileLayer checks that a profile's project entries narrow
// the tenant's.
func TestSecondaryProfileLayer(t *testing.T) {
	platform := set("", "V-PLAT", []Rule{twgAllow("R-P")}, nil)
	tenant := set(tenantA, "V-TEN", []Rule{twgAllow("R-T"),
		{ID: "R-PROF", Effect: "allow", SubjectKind: "profile", SubjectID: profTeam, Pack: "twg", Pattern: "*"}},
		[]Entry{siteEntry("W-SITE", site),
			{ID: "W-PSITE", SubjectKind: "profile", SubjectID: profTeam, Pack: "twg", TargetKind: "site", Pattern: site},
			{ID: "W-PABC", SubjectKind: "profile", SubjectID: profTeam, Pack: "twg", TargetKind: "project", Pattern: "ABC", Parent: site}})
	l := Layers{Platform: platform, Tenant: tenant}
	prof := &Profile{ID: profTeam, Name: "team", Owner: tenantA}
	r := twgReq("jira workitem get", site, "ABC")
	r.Profile = prof
	if d := ev.Decide(l, r); !d.Allow || d.SecondaryWhitelistEntryID != "W-PABC" {
		t.Errorf("the profile's project: %+v", d)
	}
	r = twgReq("jira workitem get", site, "XYZ")
	r.Profile = prof
	if d := ev.Decide(l, r); d.Allow || !strings.Contains(d.Reason, "profile team whitelist") {
		t.Errorf("a project outside the profile's: %+v", d)
	}
	// Without the profile the tenant has no project entries: site only.
	if d := ev.Decide(l, twgReq("jira workitem get", site, "XYZ")); !d.Allow {
		t.Errorf("without the profile: %+v", d)
	}
}

// TestMalformedEntriesFailClosed checks that an entry stored at the wrong
// level (which the admin API never writes) narrows rather than widens: a
// project entry without a parent counts for every site and matches
// nothing, and a site entry with a parent matches nothing.
func TestMalformedEntriesFailClosed(t *testing.T) {
	platform := set("", "V-PLAT", []Rule{twgAllow("R-P")}, nil)
	tenant := set(tenantA, "V-TEN", []Rule{twgAllow("R-T")}, []Entry{siteEntry("W-SITE", site), projectEntry("W-BAD", "*", "")})
	l := Layers{Platform: platform, Tenant: tenant}
	if d := ev.Decide(l, twgReq("jira workitem get", site, "ABC")); d.Allow {
		t.Errorf("a project entry with no parent: %+v", d)
	}
	tenant.Whitelist = []Entry{{ID: "W-BADSITE", SubjectKind: "tenant", Pack: "twg", TargetKind: "site", Pattern: site, Parent: "x"}}
	if d := ev.Decide(l, twgReq("jira workitem get", site, "ABC")); d.Allow {
		t.Errorf("a site entry with a parent: %+v", d)
	}
	// On the platform it still counts as a ceiling.
	tenant.Whitelist = []Entry{siteEntry("W-SITE", site)}
	platform.Whitelist = []Entry{{ID: "W-PBAD", SubjectKind: "tenant", Pack: "twg", TargetKind: "site", Pattern: site, Parent: "x"}}
	if d := ev.Decide(l, twgReq("jira workitem get", site, "ABC")); d.Allow {
		t.Errorf("a malformed platform site entry lifted the ceiling: %+v", d)
	}
}

// TestSecondaryPatterns checks the secondary pattern rules.
func TestSecondaryPatterns(t *testing.T) {
	for _, good := range []string{"*", "ABC", "A1_B", "eng", "x.y"} {
		if err := CheckSecondaryPattern(good); err != nil {
			t.Errorf("%q refused: %v", good, err)
		}
	}
	for _, bad := range []string{"", "AB/C", "ABC/*", "**", "A*", "-ABC", "..", "A B", "~alex", "https://x"} {
		if err := CheckSecondaryPattern(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	for _, c := range []struct {
		p, v string
		want bool
	}{
		{"*", "", true}, {"*", "ABC", true}, {"ABC", "ABC", true}, {"ABC", "", false}, {"ABC", "abc", false},
		{"ABC", "ABC/x", false}, {"AB", "ABC", false},
	} {
		if MatchSecondary(c.p, c.v) != c.want {
			t.Errorf("MatchSecondary(%q, %q)", c.p, c.v)
		}
	}
	for _, c := range []struct {
		outer, inner string
		want         bool
	}{
		{"*", "*", true}, {"*", "ABC", true}, {"ABC", "ABC", true}, {"ABC", "*", false}, {"ABC", "XYZ", false},
	} {
		if SecondaryPatternCovers(c.outer, c.inner) != c.want {
			t.Errorf("SecondaryPatternCovers(%q, %q)", c.outer, c.inner)
		}
	}
	for _, bad := range []string{"", "*", "a/*", "a//b", "-a"} {
		if CheckParentTarget(bad) == nil {
			t.Errorf("parent %q accepted", bad)
		}
	}
}

// TestSecondaryScopes checks scopes at the secondary level: a scope that
// lists projects for a site lets through only those ("*" for a command
// that names none), each scope of the chain applies, and a scope with no
// project patterns for the site does not narrow that level.
func TestSecondaryScopes(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	cmds := []storage.ScopeCommand{{PackID: "twg", Pattern: "*"}}
	parent := &storage.Scope{ID: "p", Commands: cmds, MaxCalls: 10, ExpiresAt: now.Add(time.Hour), Targets: []storage.ScopeTarget{
		{PackID: "twg", TargetKind: "site", Pattern: site},
		{PackID: "twg", TargetKind: "project", Pattern: "ABC", ParentTarget: site},
		{PackID: "twg", TargetKind: "project", Pattern: "XYZ", ParentTarget: site}}}
	child := &storage.Scope{ID: "c", ParentScopeID: "p", Commands: cmds, MaxCalls: 10, ExpiresAt: now.Add(time.Hour), Targets: []storage.ScopeTarget{
		{PackID: "twg", TargetKind: "site", Pattern: site}}}
	for _, c := range []struct {
		chain   []*storage.Scope
		project string
		allow   bool
	}{
		{[]*storage.Scope{parent}, "ABC", true},
		{[]*storage.Scope{parent}, "OPS", false},
		{[]*storage.Scope{parent}, "", false},
		{[]*storage.Scope{child, parent}, "XYZ", true}, // the child does not narrow projects; the parent does
		{[]*storage.Scope{child, parent}, "OPS", false},
		{[]*storage.Scope{child}, "OPS", true},
		{[]*storage.Scope{child}, "", true},
	} {
		d := CheckScopes(c.chain, twgReq("jira workitem get", site, c.project), false, now)
		if d.Allow != c.allow {
			t.Errorf("%d scopes, project %q: %+v", len(c.chain), c.project, d)
		}
	}
	child.Targets = append(child.Targets, storage.ScopeTarget{PackID: "twg", TargetKind: "project", Pattern: "*", ParentTarget: site})
	if d := CheckScopes([]*storage.Scope{child}, twgReq("jira workitem query", site, ""), false, now); !d.Allow {
		t.Errorf("a child with * and a query: %+v", d)
	}
	if d := CheckScopes([]*storage.Scope{child, parent}, twgReq("jira workitem query", site, ""), false, now); d.Allow {
		t.Errorf("a child's * under a parent that lists projects: %+v", d)
	}
}

// TestSecondaryWhitelistCovers checks the narrow-only check of a scope's
// project patterns against the session's whitelists.
func TestSecondaryWhitelistCovers(t *testing.T) {
	platform := set("", "V-PLAT", []Rule{twgAllow("R-P")}, []Entry{projectEntry("W-P", "ABC", site), projectEntry("W-P2", "XYZ", site)})
	tenant := set(tenantA, "V-TEN", []Rule{twgAllow("R-T")}, []Entry{siteEntry("W-SITE", site), projectEntry("W-ANY", "*", site)})
	l := Layers{Platform: platform, Tenant: tenant}
	r := &Request{TenantID: tenantA, PersonID: personP, Pack: "twg"}
	if why := SecondaryWhitelistCovers(l, r, "project", site, "ABC"); why != "" {
		t.Errorf("ABC: %s", why)
	}
	for _, p := range []string{"OPS", "*"} {
		if why := SecondaryWhitelistCovers(l, r, "project", site, p); !strings.Contains(why, "platform whitelist") {
			t.Errorf("%s: %q", p, why)
		}
	}
	// No entries for another site at any layer: not narrowed there.
	if why := SecondaryWhitelistCovers(l, r, "project", "other.example.test", "*"); why != "" {
		t.Errorf("another site: %s", why)
	}
}

// TestSecondaryScopeWrongLevel checks that a stored scope pattern of a
// secondary kind with no parent (the wrong level, which the admin API never
// writes) narrows that level and matches nothing, as a whitelist entry at
// the wrong level does.
func TestSecondaryScopeWrongLevel(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	s := &storage.Scope{ID: "w", Commands: []storage.ScopeCommand{{PackID: "twg", Pattern: "*"}}, MaxCalls: 10, ExpiresAt: now.Add(time.Hour),
		Targets: []storage.ScopeTarget{{PackID: "twg", TargetKind: "site", Pattern: site}, {PackID: "twg", TargetKind: "project", Pattern: "*"}}}
	for _, p := range []string{"ABC", ""} {
		if d := CheckScopes([]*storage.Scope{s}, twgReq("jira workitem get", site, p), false, now); d.Allow {
			t.Errorf("project %q under a wrong-level scope pattern: %+v", p, d)
		}
	}
	pats, narrows := ScopeSecondaryTargets(s, "twg", "project", site)
	if !narrows || len(pats) != 0 {
		t.Errorf("ScopeSecondaryTargets: %v %v", pats, narrows)
	}
	// A space command is not narrowed by a wrong-level project pattern.
	r := twgReq("confluence content list", site, "")
	r.SecondaryKind = "space"
	if d := CheckScopes([]*storage.Scope{s}, r, false, now); !d.Allow {
		t.Errorf("a space command: %+v", d)
	}
}

// TestSecondaryEnvironmentCounting checks that a layer's secondary entries
// count in any environment, while only an entry in the request's
// environment (or in none) can match: an entry for prod alone narrows a dev
// request to nothing at that level, "*" included.
func TestSecondaryEnvironmentCounting(t *testing.T) {
	platform := set("", "V-PLAT", []Rule{twgAllow("R-P")}, nil)
	prodABC := projectEntry("W-PROD", "ABC", site)
	prodABC.Environments = []string{"ENV-PROD"}
	prodAny := projectEntry("W-PROD-ANY", "*", site)
	prodAny.Environments = []string{"ENV-PROD"}
	tenant := set(tenantA, "V-TEN", []Rule{twgAllow("R-T")}, []Entry{siteEntry("W-SITE", site), prodABC, prodAny})
	l := Layers{Platform: platform, Tenant: tenant}
	in := func(env, project string) *Request {
		r := twgReq("jira workitem get", site, project)
		r.EnvironmentID = env
		return r
	}
	if d := ev.Decide(l, in("ENV-PROD", "ABC")); !d.Allow || d.SecondaryWhitelistEntryID != "W-PROD" {
		t.Errorf("ABC in prod: %+v", d)
	}
	for _, c := range []struct{ env, project string }{{"ENV-DEV", "ABC"}, {"ENV-DEV", ""}, {"", "ABC"}} {
		if d := ev.Decide(l, in(c.env, c.project)); d.Allow || !strings.Contains(d.Reason, "tenant whitelist") {
			t.Errorf("project %q in %q, where only prod entries exist: %+v", c.project, c.env, d)
		}
	}
	// An entry with no environment matches in every environment.
	tenant.Whitelist = append(tenant.Whitelist, projectEntry("W-ANYENV", "XYZ", site))
	if d := ev.Decide(l, in("ENV-DEV", "XYZ")); !d.Allow || d.SecondaryWhitelistEntryID != "W-ANYENV" {
		t.Errorf("XYZ in dev: %+v", d)
	}
	// The narrow-only check of a scope uses the same rule.
	r := &Request{TenantID: tenantA, PersonID: personP, Pack: "twg", EnvironmentID: "ENV-DEV"}
	if why := SecondaryWhitelistCovers(l, r, "project", site, "ABC"); why == "" {
		t.Error("a scope pattern for ABC in dev was covered by a prod entry")
	}
}
