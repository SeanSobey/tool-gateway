package core

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/packfixture"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Tests of secondary targets (decision D56): Jira projects and
// Confluence spaces under an Atlassian site, with the real twg pack run by
// the fake backend.

const twgSite = "jira.example.test"

// secondaryEntry adds a whitelist entry of a secondary kind to the tenant's
// policy, or the platform's when base is "/platform", and returns its id.
func (e *env) secondaryEntry(base, kind, pattern, parent string) string {
	e.t.Helper()
	b := map[string]any{"pack_id": "twg", "target_kind": kind, "pattern": pattern, "parent_target": parent, "reason": reason("reach " + kind + " " + pattern)}
	var d admin.PolicyDetailView
	if err := json.Unmarshal(e.apiOK(alex, http.StatusCreated, "POST", base+"/policy/whitelist", b), &d); err != nil {
		e.t.Fatal(err)
	}
	for _, w := range d.Whitelist {
		if w.TargetKind == kind && w.Pattern == pattern && w.ParentTarget != nil && *w.ParentTarget == parent {
			if w.Level != admin.LevelSecondary {
				e.t.Errorf("entry %s has level %q", w.ID, w.Level)
			}
			return w.ID
		}
	}
	e.t.Fatalf("the new entry is not in the version: %+v", d.Whitelist)
	return ""
}

func newTwgEnv(t *testing.T) *env {
	t.Helper()
	e := newM4Env(t, false, "")
	e.packConnection("twg", twgSite, "")
	e.enablePack("twg")
	e.whitelist("twg", "site", twgSite, "")
	return e
}

type twgCase struct {
	args  []string
	allow bool
	kind  string // the secondary kind recorded
	value string // the secondary target recorded, "" for none
	entry string // the secondary entry recorded on an allow, as "<kind> <pattern>" in the current version, "" for none
}

// check runs each case through the executor and the simulator and checks
// that both decide the same, and what the execution row records.
func (e *env) checkTwg(cases []twgCase) {
	e.t.Helper()
	for _, c := range cases {
		args := append([]string{"twg"}, c.args...)
		r := e.run("", args...)
		rec := e.lastRecord()
		what := strings.Join(c.args, " ")
		if (r.ExitCode == 0) != c.allow {
			e.t.Errorf("%s: exit %d, want allow %t: %v %s", what, r.ExitCode, c.allow, r.Messages, rec.DecisionReason)
			continue
		}
		if !c.allow && (r.ExitCode != wire.ExitDenied || rec.DecisionSource != execlog.SourceWhitelist) {
			e.t.Errorf("%s: exit %d, source %s", what, r.ExitCode, rec.DecisionSource)
		}
		if rec.TargetKind != "site" || rec.Target != twgSite || rec.SecondaryTargetKind != c.kind || rec.SecondaryTarget != c.value {
			e.t.Errorf("%s: record targets %s %s / %s %q", what, rec.TargetKind, rec.Target, rec.SecondaryTargetKind, rec.SecondaryTarget)
		}
		if want := e.twgEntryID(c.entry); c.allow && rec.SecondaryWhitelistEntryID != want {
			e.t.Errorf("%s: secondary entry %q, want %q (%s)", what, rec.SecondaryWhitelistEntryID, want, c.entry)
		}
		if c.allow {
			echo := echoOf(e.t, r)
			if strings.Join(echo.Args, "\x00") != strings.Join(rec.Arguments, "\x00") {
				e.t.Errorf("%s: backend ran %q, record says %q", what, echo.Args, rec.Arguments)
			}
		}
		// The simulator calls the executor's decide: the same decision,
		// reason, targets and entries.
		s := e.simulate(alex, e.tenant, admin.SimulateInput{Args: args})
		if s.Decision != rec.Decision || s.DecisionSource != rec.DecisionSource || s.DecisionReason != rec.DecisionReason ||
			str(s.SecondaryTargetKind) != rec.SecondaryTargetKind || str(s.SecondaryTarget) != rec.SecondaryTarget ||
			str(s.SecondaryWhitelistEntryID) != rec.SecondaryWhitelistEntryID || str(s.WhitelistEntryID) != rec.WhitelistEntryID {
			e.t.Errorf("%s: simulator %+v\nexecutor %+v", what, s, rec)
		}
		if rec.SecondaryWhitelistEntryID != "" && (s.SecondaryWhitelistEntry == nil || s.SecondaryWhitelistEntry.ID != rec.SecondaryWhitelistEntryID) {
			e.t.Errorf("%s: the simulator does not show the secondary entry: %+v", what, s.SecondaryWhitelistEntry)
		}
	}
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// TestTwgProjectAndSpaceWhitelists checks the twg pack under project and
// space whitelists: an issue key whose project is outside the list is
// denied; a command that cannot name a project or space (a JQL or CQL
// query, a text search, an issue number, content by id) is denied unless
// the list holds "*"; with no project or space entries for the site,
// everything on the site runs as before; and each execution row records
// both targets and the entry that let the second through.
func TestTwgProjectAndSpaceWhitelists(t *testing.T) {
	t.Parallel()
	e := newTwgEnv(t)
	s := []string{"--site", twgSite}
	get := func(id string) []string { return append([]string{"jira", "workitem", "get", id}, s...) }
	query := append([]string{"jira", "workitem", "query", "project = ABC"}, s...)
	search := append([]string{"jira", "workitem", "search", "login fails"}, s...)
	content := append([]string{"confluence", "content", "get", "12345"}, s...)
	list := func(space string) []string {
		return append([]string{"confluence", "content", "list", "--space", space}, s...)
	}
	cql := append([]string{"confluence", "search", "query", "space = ENG"}, s...)
	text := append([]string{"confluence", "search", "text", "launch plan"}, s...)

	// No project or space entries: site only, as before D56.
	e.checkTwg([]twgCase{
		{get("ABC-1"), true, "project", "ABC", ""},
		{get("10042"), true, "project", "", ""},
		{query, true, "project", "", ""},
		{content, true, "space", "", ""},
		{list("OPS"), true, "space", "OPS", ""},
	})

	base := "/tenants/" + e.tenant
	e.secondaryEntry(base, "project", "ABC", twgSite)
	e.secondaryEntry(base, "space", "ENG", twgSite)
	e.checkTwg([]twgCase{
		{get("ABC-1"), true, "project", "ABC", "project ABC"},
		{get("XYZ-9"), false, "project", "XYZ", ""}, // an issue key whose project is outside the whitelist
		{get("10042"), false, "project", "", ""},    // an issue number names no project
		{query, false, "project", "", ""},           // JQL is never read (D49)
		{search, false, "project", "", ""},
		{content, false, "space", "", ""}, // a content id does not say its space
		{list("ENG"), true, "space", "ENG", "space ENG"},
		{list("OPS"), false, "space", "OPS", ""},
		{list("~alex"), false, "space", "~alex", ""}, // a personal space matches no exact entry
		{list("12345"), false, "space", "12345", ""}, // an all-digit space (maybe an id) matches no exact entry
		{cql, false, "space", "", ""},
		{text, false, "space", "", ""},
	})
	// A site outside the whitelist is still denied first.
	if r := e.run("", "twg", "jira", "workitem", "get", "ABC-1", "--site", "other.example.test"); r.ExitCode != wire.ExitDenied {
		t.Errorf("another site: %+v", r)
	}

	// "*" for the site lets through any project, and a command that names
	// none; the space level is unchanged.
	e.secondaryEntry(base, "project", "*", twgSite)
	e.checkTwg([]twgCase{
		{get("ABC-1"), true, "project", "ABC", "project ABC"}, // the first matching entry by position
		{get("XYZ-9"), true, "project", "XYZ", "project *"},
		{get("10042"), true, "project", "", "project *"},
		{query, true, "project", "", "project *"},
		{search, true, "project", "", "project *"},
		{content, false, "space", "", ""},
		{cql, false, "space", "", ""},
	})
	e.secondaryEntry(base, "space", "*", twgSite)
	e.checkTwg([]twgCase{
		{content, true, "space", "", "space *"},
		{cql, true, "space", "", "space *"},
		{list("OPS"), true, "space", "OPS", "space *"},
		{list("12345"), true, "space", "12345", "space *"},
		{list("ENG"), true, "space", "ENG", "space ENG"},
	})

	// The execution API shows both targets and, in detail, both entries.
	rec := e.lastRecord()
	var ex admin.ExecutionDetailView
	if err := json.Unmarshal(e.apiOK(alex, 200, "GET", base+"/executions/"+rec.ID, nil), &ex); err != nil {
		t.Fatal(err)
	}
	if str(ex.SecondaryTargetKind) != "space" || str(ex.SecondaryTarget) != "ENG" || ex.SecondaryWhitelistEntry == nil || ex.SecondaryWhitelistEntry.ID != e.twgEntryID("space ENG") ||
		ex.WhitelistEntry == nil || ex.WhitelistEntry.Level != admin.LevelPrimary {
		t.Errorf("execution detail: %+v", ex)
	}
}

// TestSecondaryPlatformCeilingAndAdminChecks checks the platform's project
// entries as a ceiling (a tenant cannot add a project the platform
// excludes), and the admin API's checks of an entry's level and parent.
func TestSecondaryPlatformCeilingAndAdminChecks(t *testing.T) {
	t.Parallel()
	e := newTwgEnv(t)
	base := "/tenants/" + e.tenant
	e.secondaryEntry("/platform", "project", "ABC", twgSite)
	e.secondaryEntry(base, "project", "*", twgSite)
	get := func(id string) []string { return []string{"jira", "workitem", "get", id, "--site", twgSite} }
	e.checkTwg([]twgCase{
		{get("ABC-1"), true, "project", "ABC", "project *"}, // the platform's entry is the ceiling; the tenant's is named
		{get("XYZ-9"), false, "project", "XYZ", ""},
		{[]string{"jira", "workitem", "query", "x", "--site", twgSite}, false, "project", "", ""},
	})
	rec := e.lastRecord()
	plat := e.current("")
	if rec.PolicyVersionID != plat.Version.ID || !strings.Contains(rec.DecisionReason, "platform whitelist") {
		t.Errorf("the denial names %s: %s", rec.PolicyVersionID, rec.DecisionReason)
	}
	// A tenant entry naming the excluded project adds nothing.
	e.secondaryEntry(base, "project", "XYZ", twgSite)
	e.checkTwg([]twgCase{{get("XYZ-9"), false, "project", "XYZ", ""}})

	// The admin API checks the level and the parent, and that an exact key
	// is one a request could name (the kind's own format), naming the
	// format, the personal-space rule or the space-id risk in the message.
	for _, c := range []struct {
		pattern, kind, want string
	}{
		{"abc", "project", "format jira-project"}, // jira-project keys are upper case
		{"A.B", "project", "format jira-project"},
		{"Abc", "project", "format jira-project"},
		{"a@b", "space", "format confluence-space"},
		{"A.B", "space", "format confluence-space"},
		{"~alex", "space", "personal spaces are reachable only through"},
		{"12345", "space", "all digits"},
	} {
		status, code, data := e.api(alex, "POST", base+"/policy/whitelist",
			map[string]any{"pack_id": "twg", "target_kind": c.kind, "pattern": c.pattern, "parent_target": twgSite, "reason": reason("a key no request names")})
		if status != 422 || code != "invalid_pattern" || !strings.Contains(string(data), c.want) {
			t.Errorf("%s %q: %d %s %s", c.kind, c.pattern, status, code, data)
		}
	}
	for _, c := range []struct {
		name string
		body map[string]any
		code string
	}{
		{"a project with no parent", map[string]any{"target_kind": "project", "pattern": "ABC"}, "invalid_parent_target"},
		{"a site with a parent", map[string]any{"target_kind": "site", "pattern": twgSite, "parent_target": twgSite}, "invalid_parent_target"},
		{"a parent pattern", map[string]any{"target_kind": "project", "pattern": "ABC", "parent_target": "*"}, "invalid_parent_target"},
		{"a parent in upper case", map[string]any{"target_kind": "project", "pattern": "ABC", "parent_target": "JIRA.EXAMPLE.TEST"}, "invalid_parent_target"},
		{"a parent URL", map[string]any{"target_kind": "project", "pattern": "ABC", "parent_target": "https://jira.example.test"}, "invalid_parent_target"},
		{"a project pattern with a slash", map[string]any{"target_kind": "project", "pattern": "ABC/*", "parent_target": twgSite}, "invalid_pattern"},
		{"a project prefix pattern", map[string]any{"target_kind": "project", "pattern": "AB*", "parent_target": twgSite}, "invalid_pattern"},
		{"a personal space", map[string]any{"target_kind": "space", "pattern": "~alex", "parent_target": twgSite}, "invalid_pattern"},
		{"an unknown kind", map[string]any{"target_kind": "board", "pattern": "ABC", "parent_target": twgSite}, "unknown_target_kind"},
	} {
		c.body["pack_id"], c.body["reason"] = "twg", reason(c.name)
		e.apiCode(alex, 422, c.code, "POST", base+"/policy/whitelist", c.body)
	}
	e.apiCode(alex, 409, "duplicate_entry", "POST", base+"/policy/whitelist",
		map[string]any{"pack_id": "twg", "target_kind": "project", "pattern": "XYZ", "parent_target": twgSite, "reason": reason("again")})
	// The same key under another site is another entry.
	e.secondaryEntry(base, "project", "XYZ", "other.example.test")

	// A single-target pack is unchanged: its entries are primary, with no
	// parent, and its execution rows name no secondary target.
	e.packConnection("sf", "dev.example.test", e.envID(e.tenant, "dev"))
	e.enablePack("sf")
	e.whitelist("sf", "org", "dev.user@example.test", "")
	var d admin.PolicyDetailView
	_ = json.Unmarshal(e.apiOK(alex, 200, "GET", base+"/policy", nil), &d)
	for _, w := range d.Whitelist {
		if w.PackID == "sf" && (w.Level != admin.LevelPrimary || w.ParentTarget != nil) {
			t.Errorf("sf entry %+v", w)
		}
	}
	if r := e.run("dev", "sf", "sobject", "list", "-o", "dev.user@example.test"); r.ExitCode != 0 {
		t.Fatalf("sf: %+v", r)
	}
	if rec := e.lastRecord(); rec.Target != "dev.user@example.test" || rec.SecondaryTargetKind != "" || rec.SecondaryTarget != "" || rec.SecondaryWhitelistEntryID != "" {
		t.Errorf("sf record %+v", rec)
	}
	var list struct {
		Items []map[string]any `json:"items"`
	}
	_ = json.Unmarshal(e.apiOK(alex, 200, "GET", base+"/executions?pack_id=sf", nil), &list)
	if len(list.Items) == 0 || list.Items[0]["secondary_target_kind"] != nil || list.Items[0]["secondary_target"] != nil {
		t.Errorf("sf execution in the API: %v", list.Items)
	}
}

// TestSecondaryScopeNarrowing checks scopes at the project level: a scope
// can list only projects the session's whitelists reach, must list the
// site they are in, and a child cannot add a project its parent lacks;
// requests under a scope are limited to its projects, and the simulator
// decides as the scope's token does.
func TestSecondaryScopeNarrowing(t *testing.T) {
	t.Parallel()
	e := newTwgEnv(t)
	base := "/tenants/" + e.tenant
	e.secondaryEntry(base, "project", "ABC", twgSite)
	e.secondaryEntry(base, "project", "XYZ", twgSite)
	sess := e.sessionToken(alex)
	target := func(kind, pattern, parent string) map[string]string {
		t := map[string]string{"pack": "twg", "target_kind": kind, "pattern": pattern}
		if parent != "" {
			t["parent_target"] = parent
		}
		return t
	}
	body := func(targets ...map[string]string) map[string]any {
		return map[string]any{"commands": []map[string]string{{"pack": "twg", "command_pattern": "jira *"}}, "targets": targets}
	}
	site := target("site", twgSite, "")
	for _, c := range []struct {
		name   string
		status int
		code   string
		body   map[string]any
	}{
		{"a project the whitelist lacks", 403, "wider_than_parent", body(site, target("project", "OPS", twgSite))},
		{"any project, which the whitelist does not allow", 403, "wider_than_parent", body(site, target("project", "*", twgSite))},
		{"a project without its site", 422, "invalid_parent_target", body(target("project", "ABC", twgSite))},
		{"a project with no parent", 422, "invalid_parent_target", body(site, target("project", "ABC", ""))},
		{"a site with a parent", 422, "invalid_parent_target", body(target("site", twgSite, twgSite))},
		{"a project key that is not one", 422, "invalid_pattern", body(site, target("project", "AB/C", twgSite))},
		{"a project key in lower case", 422, "invalid_pattern", body(site, target("project", "abc", twgSite))},
		{"an all-digit space", 422, "invalid_pattern", body(site, target("space", "12345", twgSite))},
		{"a personal space", 422, "invalid_pattern", body(site, target("space", "~alex", twgSite))},
	} {
		e.refuseScope(sess, e.tenant, c.status, c.code, c.body)
	}
	parent := e.newScope(sess, e.tenant, body(site, target("project", "ABC", twgSite)))
	var parentTarget *string
	for _, st := range parent.Scope.Targets {
		if st.TargetKind == "project" {
			parentTarget = st.ParentTarget
		}
	}
	if parentTarget == nil || *parentTarget != twgSite {
		t.Errorf("the scope view: %+v", parent.Scope.Targets)
	}
	run := func(tok string, id string) *wire.ExecResponse {
		return e.execAs(tok, "twg", "jira", "workitem", "get", id, "--site", twgSite)
	}
	if r := run(parent.Token, "ABC-1"); r.ExitCode != 0 {
		t.Errorf("ABC under the scope: %+v", r)
	}
	// XYZ is in the whitelist but not in the scope; an issue number names
	// no project, which the tenant's whitelist already refuses.
	for id, source := range map[string]string{"XYZ-1": execlog.SourceScope, "10042": execlog.SourceWhitelist} {
		r := run(parent.Token, id)
		if rec := e.lastRecord(); r.ExitCode != wire.ExitDenied || rec.DecisionSource != source || rec.ScopeID != parent.Scope.ID {
			t.Errorf("%s under the scope: %+v %+v", id, r, rec)
		}
	}
	// The simulator, as the scope's token.
	for id, want := range map[string]string{"ABC-1": execlog.Allow, "XYZ-1": execlog.Deny} {
		s := e.simulate(alex, e.tenant, admin.SimulateInput{Args: []string{"twg", "jira", "workitem", "get", id, "--site", twgSite}, Scope: parent.Scope.ID})
		if s.Decision != want || (want == execlog.Deny && s.DecisionSource != execlog.SourceScope) {
			t.Errorf("simulated %s under the scope: %+v", id, s)
		}
	}

	// A child cannot add a project its parent lacks, nor widen to "*".
	e.refuseScope(parent.Token, e.tenant, 403, "wider_than_parent", body(site, target("project", "XYZ", twgSite)))
	e.refuseScope(parent.Token, e.tenant, 403, "wider_than_parent", body(site, target("project", "*", twgSite)))
	child := e.newScope(parent.Token, e.tenant, body(site)) // narrows no project itself
	if r := run(child.Token, "ABC-1"); r.ExitCode != 0 {
		t.Errorf("ABC under the child: %+v", r)
	}
	if r := run(child.Token, "XYZ-1"); r.ExitCode != wire.ExitDenied {
		t.Errorf("XYZ under the child, which its parent lacks: %+v", r)
	}
}

// TestConstraintCannotMoveTheTarget checks the executor's last check: a
// stored rule constraint that fills or fixes a value naming a target (one
// written before that value became a target) cannot make the backend act
// on a target that was not checked.
func TestConstraintCannotMoveTheTarget(t *testing.T) {
	t.Parallel()
	dir, err := packfixture.WriteNested(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := pack.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	g, _ := p.Grammar()
	cmd := g.FindCommand("issue get")
	fill := func(raw string) []policy.RuleConstraints {
		c, err := policy.ParseConstraints([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		return []policy.RuleConstraints{{RuleID: "R-OLD", VersionID: "V-1", Layer: policy.LayerTenant, C: c}}
	}
	parse := func(args ...string) *grammar.Request {
		req, err := grammar.Parse(g, append(args, "--site", twgSite), nil)
		if err != nil {
			t.Fatal(err)
		}
		return req
	}
	// A fill that disagrees with the issue key the whitelist checked.
	req := parse("issue", "get", "ABC-1")
	if den := policy.ApplyConstraints(cmd, req, fill(`{"flags":{"--project":{"values":["XYZ"],"absent":{"fill":"XYZ"}}}}`)); den != nil {
		t.Fatalf("the fill itself was refused: %+v", den)
	}
	if why := targetsUnchanged(cmd, req); why == "" {
		t.Errorf("a filled project that moves the target was not caught: %q", req.BackendArgs)
	}
	// A fill that agrees changes nothing that was checked.
	req = parse("issue", "get", "ABC-1")
	_ = policy.ApplyConstraints(cmd, req, fill(`{"flags":{"--project":{"values":["ABC"],"absent":{"fill":"ABC"}}}}`))
	if why := targetsUnchanged(cmd, req); why != "" {
		t.Errorf("an agreeing fill: %s", why)
	}
	// A fill on a request that named no project (an issue number) still
	// names none, so the decision made for "none" stands.
	req = parse("issue", "get", "10042")
	_ = policy.ApplyConstraints(cmd, req, fill(`{"flags":{"--project":{"values":["XYZ"],"absent":{"fill":"XYZ"}}}}`))
	if why := targetsUnchanged(cmd, req); why != "" {
		t.Errorf("a fill beside an issue number: %s", why)
	}
	// The space of page list fixed to another one.
	list := g.FindCommand("page list")
	req = parse("page", "list", "--space", "ENG")
	req.Values["--space"] = []string{"OPS"}
	if why := targetsUnchanged(list, req); why == "" {
		t.Error("a changed space was not caught")
	}
	// A single-target command: unchanged.
	if why := targetsUnchanged(nil, req); why != "" {
		t.Errorf("no command: %s", why)
	}
}

// twgEntryID finds, in the tenant's current policy version, the twg entry
// described as "<kind> <pattern>" on twgSite; "" for "". Every change makes
// a new version whose entries have new ids, so tests name entries this way.
func (e *env) twgEntryID(desc string) string {
	e.t.Helper()
	if desc == "" {
		return ""
	}
	kind, pattern, _ := strings.Cut(desc, " ")
	set := e.current(e.tenant)
	for _, w := range set.Whitelist {
		if w.PackID == "twg" && w.TargetKind == kind && w.Pattern == pattern && w.ParentTarget == twgSite {
			return w.ID
		}
	}
	e.t.Fatalf("no entry %q in the tenant's current version", desc)
	return ""
}
