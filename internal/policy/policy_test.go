package policy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/grammar"
)

const sample = `schema: tg-policy/v0
allow:
  - name: reads
    pack: glab
    commands: ["mr *", "ci status"]
    targets:
      repository: ["group/project", "group/sub/*"]
      group: ["group"]
`

func TestMatchCommand(t *testing.T) {
	cases := []struct {
		pattern, path string
		want          bool
	}{
		{"mr list", "mr list", true},
		{"mr list", "mr list x", false},
		{"mr list", "mr", false},
		{"mr *", "mr list", true},
		{"mr *", "mr note list", true},
		{"mr *", "mr", false},
		{"mr *", "mrx list", false},
		{"mr *", "mr-x list", false},
		{"mr note *", "mr note list", true},
		{"mr note *", "mr list", false},
		{"ci status", "ci", false},
		{"*", "mr list", true},
		{"*", "version", true},
		{"*", "", false},
	}
	for _, c := range cases {
		if got := MatchCommand(c.pattern, c.path); got != c.want {
			t.Errorf("MatchCommand(%q, %q) = %t", c.pattern, c.path, got)
		}
	}
	for _, good := range []string{"mr list", "mr *", "*", "ci status", "issue-board list"} {
		if err := CheckCommandPattern(good); err != nil {
			t.Errorf("%q refused: %v", good, err)
		}
	}
	for _, bad := range []string{"", " ", "mr  list", "mr list ", " mr", "* mr", "mr * list", "mr li*", "MR list", "mr\tlist", "mr/list", "-mr", "mr **"} {
		if err := CheckCommandPattern(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestMatchTarget(t *testing.T) {
	cases := []struct {
		pattern, value string
		want           bool
	}{
		{"group/project", "group/project", true},
		{"group/project", "Group/project", false},
		{"group/project", "GROUP/PROJECT", false},
		{"group/project", "group/project2", false},
		{"group/project", "group/project/", false},
		{"group/*", "group/a", true},
		{"group/*", "group/a/b", true},
		{"group/*", "group/a/b/c/d", true},
		{"group/*", "group", false},
		{"group/*", "group/", false},
		{"group/*", "groupx/a", false},
		{"group/*", "group-evil/x", false},
		{"group/*", "Group/a", false},
		{"group/*", "group/../other", false},
		{"group/*", "group/./a", false},
		{"group/*", "group//a", false},
		{"group/*", "group/a/", false},
		{"group/*", "/group/a", false},
		{"group/*", "group%2Fa", false},
		{"group/*", "group/a%2F..%2Fother", false},
		{"group/*", `group\a`, false},
		{"group/*", "group/a b", false},
		{"group/*", "group/-a", false},
		{"group/*", "https://gitlab.example.test/group/a", false},
		{"group/sub/*", "group/sub", false},
		{"group/sub/*", "group/subx/a", false},
		{"group/sub/*", "group/sub/a", true},
		{"group", "group", true},
		{"group", "group/a", false},
	}
	// Exact and "/*" patterns mean the same for kind org (D150 only adds
	// the suffix form there).
	for _, kind := range []string{"repository", SuffixKind} {
		for _, c := range cases {
			if got := MatchTarget(kind, c.pattern, c.value); got != c.want {
				t.Errorf("MatchTarget(%s, %q, %q) = %t", kind, c.pattern, c.value, got)
			}
		}
		for _, bad := range []string{"", "*", "/*", "group/", "group//x", "group/../x", "group/pro*", "group/*/x", "a b", "group%2Fx", "-x"} {
			if err := CheckTargetPattern(kind, bad); err == nil {
				t.Errorf("%s pattern %q accepted", kind, bad)
			}
		}
	}
}

func TestParseIsStrict(t *testing.T) {
	if f, err := Parse("policy.yaml", []byte(sample)); err != nil || len(f.Allow) != 1 {
		t.Fatalf("sample: %+v %v", f, err)
	}
	bad := map[string]string{
		"unknown field":     strings.Replace(sample, "    pack: glab", "    pack: glab\n    effect: allow", 1),
		"wrong schema":      strings.Replace(sample, "tg-policy/v0", "tg-policy/v1", 1),
		"bare star":         strings.Replace(sample, `"ci status"`, `"*"`, 1),
		"star in middle":    strings.Replace(sample, `"ci status"`, `"ci * x"`, 1),
		"target dot dot":    strings.Replace(sample, `"group/project"`, `"group/../x"`, 1),
		"target glob":       strings.Replace(sample, `"group/project"`, `"group/pro*"`, 1),
		"no commands":       strings.Replace(sample, `    commands: ["mr *", "ci status"]`+"\n", "", 1),
		"empty target list": strings.Replace(sample, `      group: ["group"]`, `      group: []`, 1),
		"duplicate key":     sample + "allow: []\n",
		"empty":             "",
	}
	for name, content := range bad {
		if _, err := Parse("policy.yaml", []byte(content)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// Ids of the test fixture.
const (
	tenantA  = "T-A"
	tenantB  = "T-B"
	personP  = "P-1"
	personQ  = "P-2"
	envUAT   = "E-UAT"
	envProd  = "E-PROD"
	profBug  = "PR-BUG"
	profTeam = "PR-TEAM"
)

func set(owner, version string, rules []Rule, wl []Entry) *Set {
	return &Set{Owner: owner, PolicyID: "POL-" + owner, VersionID: version, Number: 1, Rules: rules, Whitelist: wl}
}

func allowRule(id, pattern string) Rule {
	return Rule{ID: id, Effect: "allow", SubjectKind: "tenant", Pack: "glab", Pattern: pattern}
}

func denyRule(id, pattern string) Rule {
	return Rule{ID: id, Effect: "deny", SubjectKind: "tenant", Pack: "glab", Pattern: pattern}
}

func repoEntry(id, pattern string) Entry {
	return Entry{ID: id, SubjectKind: "tenant", Pack: "glab", TargetKind: "repository", Pattern: pattern}
}

func req(cmd, repo string) *Request {
	r := &Request{TenantID: tenantA, PersonID: personP, Pack: "glab", Command: cmd, BackendVersion: "1.115.0", HasTarget: true}
	if repo != "" {
		r.Target = &grammar.Target{Kind: "repository", Value: repo, Source: "flag:repo"}
	}
	return r
}

var ev Default

func TestLayersEachMustAllow(t *testing.T) {
	platform := set("", "V-PLAT", []Rule{allowRule("R-P1", "mr *")}, nil)
	tenant := set(tenantA, "V-TEN", []Rule{allowRule("R-T1", "*")}, []Entry{repoEntry("W-T1", "group/*")})
	l := Layers{Platform: platform, Tenant: tenant}

	d := ev.Decide(l, req("mr list", "group/project"))
	if !d.Allow || d.Source != SourcePolicy || d.RuleID != "R-T1" || d.PolicyVersionID != "V-TEN" || d.WhitelistEntryID != "W-T1" {
		t.Errorf("allowed by both: %+v", d)
	}
	// The tenant allows everything, but the platform only mr: the tenant
	// cannot loosen the platform.
	d = ev.Decide(l, req("ci status", "group/project"))
	if d.Allow || d.Source != SourcePolicy || d.RuleID != "" || d.PolicyVersionID != "V-PLAT" || !strings.Contains(d.Reason, "the platform policy does not allow glab ci status") {
		t.Errorf("tenant loosening the platform: %+v", d)
	}
	// A platform deny beats a tenant allow, and names the deny rule.
	platform.Rules = append(platform.Rules, denyRule("R-P2", "mr view"))
	d = ev.Decide(l, req("mr view", "group/project"))
	if d.Allow || d.RuleID != "R-P2" || !strings.Contains(d.Reason, "denies") {
		t.Errorf("platform deny: %+v", d)
	}
	// No platform policy, or no tenant policy: everything is denied.
	if d := ev.Decide(Layers{Tenant: tenant}, req("mr list", "group/project")); d.Allow || !strings.Contains(d.Reason, "platform has no policy") {
		t.Errorf("no platform policy: %+v", d)
	}
	if d := ev.Decide(Layers{Platform: platform}, req("mr list", "group/project")); d.Allow || !strings.Contains(d.Reason, "tenant has no policy") {
		t.Errorf("no tenant policy: %+v", d)
	}
}

func TestWithinALayerDenyBeatsAllowAndOrderIsStable(t *testing.T) {
	platform := set("", "V-PLAT", []Rule{allowRule("R-P1", "*")}, nil)
	// The allow comes first by position, the deny later: the deny wins.
	tenant := set(tenantA, "V-TEN", []Rule{allowRule("R-T1", "mr *"), allowRule("R-T2", "mr list"), denyRule("R-T3", "mr list"), denyRule("R-T4", "mr *")},
		[]Entry{repoEntry("W-1", "group/*"), repoEntry("W-2", "group/project")})
	l := Layers{Platform: platform, Tenant: tenant}
	for i := 0; i < 50; i++ {
		d := ev.Decide(l, req("mr list", "group/project"))
		if d.Allow || d.RuleID != "R-T3" {
			t.Fatalf("run %d: %+v", i, d)
		}
		d = ev.Decide(l, req("mr view", "group/project"))
		if d.Allow || d.RuleID != "R-T4" {
			t.Fatalf("run %d: %+v", i, d)
		}
	}
	tenant.Rules = tenant.Rules[:2]
	for i := 0; i < 50; i++ {
		d := ev.Decide(l, req("mr list", "group/project"))
		if !d.Allow || d.RuleID != "R-T1" || d.WhitelistEntryID != "W-1" {
			t.Fatalf("run %d: first allow and first entry by position: %+v", i, d)
		}
	}
	// No matching allow: deny, with no rule named.
	if d := ev.Decide(l, req("ci status", "group/project")); d.Allow || d.RuleID != "" || !strings.Contains(d.Reason, "the tenant policy does not allow glab ci status") {
		t.Errorf("no allow: %+v", d)
	}
}

func TestSubjectsVersionRangeAndEnvironment(t *testing.T) {
	platform := set("", "V-PLAT", []Rule{
		allowRule("R-P1", "*"),
		// Only for tenant B: does not apply to A.
		{ID: "R-P2", Effect: "deny", SubjectKind: "tenant", SubjectID: tenantB, Pack: "glab", Pattern: "*"},
	}, nil)
	tenant := set(tenantA, "V-TEN", []Rule{
		{ID: "R-T1", Effect: "allow", SubjectKind: "person", SubjectID: personP, Pack: "glab", Pattern: "mr list"},
		{ID: "R-T2", Effect: "allow", SubjectKind: "tenant", SubjectID: tenantA, Pack: "glab", Pattern: "ci status", VersionRange: ">=1.115.0 <2.0.0"},
		{ID: "R-T3", Effect: "allow", SubjectKind: "tenant", SubjectID: tenantA, Pack: "glab", Pattern: "repo view", Environments: []string{envUAT}},
	}, []Entry{repoEntry("W-1", "group/*")})
	l := Layers{Platform: platform, Tenant: tenant}

	if d := ev.Decide(l, req("mr list", "group/a")); !d.Allow || d.RuleID != "R-T1" {
		t.Errorf("person rule for P: %+v", d)
	}
	q := req("mr list", "group/a")
	q.PersonID = personQ
	if d := ev.Decide(l, q); d.Allow {
		t.Errorf("person rule applied to Q: %+v", d)
	}
	b := req("mr list", "group/a")
	b.TenantID = tenantB
	if d := ev.Decide(Layers{Platform: platform, Tenant: set(tenantB, "V-B", []Rule{allowRule("R-B", "*")}, []Entry{repoEntry("W-B", "group/*")})}, b); d.Allow || d.RuleID != "R-P2" {
		t.Errorf("platform rule for tenant B: %+v", d)
	}
	if d := ev.Decide(l, req("ci status", "group/a")); !d.Allow {
		t.Errorf("version in range: %+v", d)
	}
	old := req("ci status", "group/a")
	old.BackendVersion = "1.100.0"
	if d := ev.Decide(l, old); d.Allow {
		t.Errorf("version out of range: %+v", d)
	}
	old.BackendVersion = ""
	if d := ev.Decide(l, old); d.Allow {
		t.Errorf("unknown version matched a range: %+v", d)
	}
	if d := ev.Decide(l, req("repo view", "group/a")); d.Allow {
		t.Errorf("environment rule without an environment: %+v", d)
	}
	uat := req("repo view", "group/a")
	uat.EnvironmentID = envUAT
	if d := ev.Decide(l, uat); !d.Allow {
		t.Errorf("environment rule in its environment: %+v", d)
	}
	uat.EnvironmentID = envProd
	if d := ev.Decide(l, uat); d.Allow {
		t.Errorf("environment rule in another environment: %+v", d)
	}
}

func TestWhitelists(t *testing.T) {
	platform := set("", "V-PLAT", []Rule{allowRule("R-P1", "*")}, nil)
	tenant := set(tenantA, "V-TEN", []Rule{allowRule("R-T1", "*")}, []Entry{repoEntry("W-T1", "group/*"), repoEntry("W-T2", "other/project")})
	l := Layers{Platform: platform, Tenant: tenant}

	// With no platform entries, the platform sets no ceiling.
	if d := ev.Decide(l, req("mr list", "other/project")); !d.Allow || d.WhitelistEntryID != "W-T2" {
		t.Errorf("no ceiling: %+v", d)
	}
	// A platform entry for the pack and kind is a ceiling.
	platform.Whitelist = []Entry{repoEntry("W-P1", "group/*")}
	d := ev.Decide(l, req("mr list", "other/project"))
	if d.Allow || d.Source != SourceWhitelist || d.RuleID != "" || d.PolicyVersionID != "V-PLAT" ||
		!strings.Contains(d.Reason, "the platform whitelist does not allow glab mr list on repository other/project") {
		t.Errorf("ceiling: %+v", d)
	}
	if strings.Contains(d.Reason, "group") {
		t.Errorf("a denial hints at what is allowed: %s", d.Reason)
	}
	// A platform entry for another kind is no ceiling for repositories.
	platform.Whitelist = []Entry{{ID: "W-P2", SubjectKind: "tenant", Pack: "glab", TargetKind: "group", Pattern: "group"}}
	if d := ev.Decide(l, req("mr list", "other/project")); !d.Allow {
		t.Errorf("ceiling of another kind: %+v", d)
	}
	// Hostile values never match.
	for _, v := range []string{"group-evil/x", "group/../other", "group%2Fa", "Group/a", "group/a/", "group", "GROUP/A"} {
		if d := ev.Decide(l, req("mr list", v)); d.Allow || d.Source != SourceWhitelist {
			t.Errorf("%q: %+v", v, d)
		}
	}
	// An empty tenant whitelist reaches nothing.
	tenant.Whitelist = nil
	if d := ev.Decide(l, req("mr list", "group/a")); d.Allow || d.Source != SourceWhitelist {
		t.Errorf("empty whitelist: %+v", d)
	}
	// No target: denied, never left to the backend's default.
	tenant.Whitelist = []Entry{repoEntry("W-T1", "group/*")}
	d = ev.Decide(l, req("mr list", ""))
	if d.Allow || d.Source != SourceWhitelist || !strings.Contains(d.Reason, "could not be worked out") {
		t.Errorf("no target: %+v", d)
	}
	// A command with no target is not checked against the whitelist.
	nt := req("version", "")
	nt.HasTarget = false
	if d := ev.Decide(l, nt); !d.Allow || d.WhitelistEntryID != "" {
		t.Errorf("no-target command: %+v", d)
	}
	// Entries with an environment.
	tenant.Whitelist = []Entry{{ID: "W-E", SubjectKind: "tenant", Pack: "glab", TargetKind: "repository", Pattern: "group/*", Environments: []string{envUAT}}}
	if d := ev.Decide(l, req("mr list", "group/a")); d.Allow {
		t.Errorf("an entry for uat matched no environment: %+v", d)
	}
	r := req("mr list", "group/a")
	r.EnvironmentID = envUAT
	if d := ev.Decide(l, r); !d.Allow || d.WhitelistEntryID != "W-E" {
		t.Errorf("an entry for uat in uat: %+v", d)
	}
}

func TestProfiles(t *testing.T) {
	platform := set("", "V-PLAT", []Rule{
		allowRule("R-P1", "*"),
		{ID: "R-BUG", Effect: "allow", SubjectKind: "profile", SubjectID: profBug, Pack: "glab", Pattern: "mr *"},
	}, []Entry{{ID: "W-BUG", SubjectKind: "profile", SubjectID: profBug, Pack: "glab", TargetKind: "repository", Pattern: "group/app"}})
	tenant := set(tenantA, "V-TEN", []Rule{
		allowRule("R-T1", "*"),
		{ID: "R-TEAM", Effect: "allow", SubjectKind: "profile", SubjectID: profTeam, Pack: "glab", Pattern: "ci status"},
	}, []Entry{repoEntry("W-T1", "group/*")})
	l := Layers{Platform: platform, Tenant: tenant}
	bug := &Profile{ID: profBug, Name: "bug-analysis"}

	// Without a profile, profile rules and entries do not apply, and the
	// profile's whitelist is no platform ceiling.
	if d := ev.Decide(l, req("ci status", "group/other")); !d.Allow || d.RuleID != "R-T1" {
		t.Errorf("no profile: %+v", d)
	}
	r := req("mr list", "group/app")
	r.Profile = bug
	if d := ev.Decide(l, r); !d.Allow || d.RuleID != "R-BUG" || d.PolicyVersionID != "V-PLAT" || d.WhitelistEntryID != "W-BUG" {
		t.Errorf("profile allows: %+v", d)
	}
	r = req("ci status", "group/app")
	r.Profile = bug
	if d := ev.Decide(l, r); d.Allow || !strings.Contains(d.Reason, "profile bug-analysis policy does not allow") {
		t.Errorf("profile narrows the command: %+v", d)
	}
	r = req("mr list", "group/other")
	r.Profile = bug
	if d := ev.Decide(l, r); d.Allow || d.Source != SourceWhitelist || !strings.Contains(d.Reason, "profile bug-analysis whitelist") {
		t.Errorf("profile narrows the target: %+v", d)
	}
	// A tenant profile's rules come from the tenant's policy.
	r = req("ci status", "group/x")
	r.Profile = &Profile{ID: profTeam, Name: "team", Owner: tenantA}
	if d := ev.Decide(l, r); d.Allow || d.Source != SourceWhitelist {
		t.Errorf("tenant profile without a whitelist: %+v", d)
	}
	tenant.Whitelist = append(tenant.Whitelist, Entry{ID: "W-TEAM", SubjectKind: "profile", SubjectID: profTeam, Pack: "glab", TargetKind: "repository", Pattern: "group/x"})
	if d := ev.Decide(l, r); !d.Allow || d.RuleID != "R-TEAM" || d.WhitelistEntryID != "W-TEAM" {
		t.Errorf("tenant profile: %+v", d)
	}
	if ev.AllowsCommand(l, r) != true {
		t.Error("AllowsCommand")
	}
	r.Command = "mr list"
	if ev.AllowsCommand(l, r) {
		t.Error("AllowsCommand allowed what the profile does not")
	}
}

// TestExamplePolicyFileLoads keeps examples/policy.yaml importable.
func TestExamplePolicyFileLoads(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "examples", "policy.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if f, err := Parse("examples/policy.yaml", data); err != nil || len(f.Allow) == 0 {
		t.Fatalf("%+v %v", f, err)
	}
}

// TestVersionRangeFailsClosed checks that a range that cannot be evaluated
// makes a deny match and an allow not match, so a broken range never opens
// anything. The API refuses such ranges; this covers rows written before,
// or by hand.
func TestVersionRangeFailsClosed(t *testing.T) {
	platform := set("", "V-PLAT", []Rule{allowRule("R-P1", "*")}, nil)
	tenant := set(tenantA, "V-TEN", []Rule{
		allowRule("R-T1", "*"),
		{ID: "R-BAD", Effect: "deny", SubjectKind: "tenant", Pack: "glab", Pattern: "mr *", VersionRange: ">=1.0.0 garbage"},
	}, []Entry{repoEntry("W-1", "group/*")})
	l := Layers{Platform: platform, Tenant: tenant}
	r := req("mr list", "group/a")
	r.BackendVersion = "1.5.0"
	if d := ev.Decide(l, r); d.Allow || d.RuleID != "R-BAD" {
		t.Errorf("a deny with a broken range must apply: %+v", d)
	}
	r.BackendVersion = ""
	if d := ev.Decide(l, r); d.Allow || d.RuleID != "R-BAD" {
		t.Errorf("a deny with a range and an unknown version must apply: %+v", d)
	}
	// The same broken range on an allow allows nothing.
	tenant.Rules = []Rule{{ID: "R-BADALLOW", Effect: "allow", SubjectKind: "tenant", Pack: "glab", Pattern: "*", VersionRange: ">=1.0.0 garbage"}}
	r.BackendVersion = "1.5.0"
	if d := ev.Decide(l, r); d.Allow {
		t.Errorf("an allow with a broken range allowed: %+v", d)
	}
	// A valid deny range that does not cover the version does not apply.
	tenant.Rules = []Rule{allowRule("R-T1", "*"), {ID: "R-OLD", Effect: "deny", SubjectKind: "tenant", Pack: "glab", Pattern: "*", VersionRange: "<1.0.0"}}
	if d := ev.Decide(l, r); !d.Allow {
		t.Errorf("a deny for older versions applied: %+v", d)
	}
}
