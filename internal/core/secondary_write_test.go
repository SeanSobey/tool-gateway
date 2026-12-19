package core

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Secondary write entries through the core (D153): the
// admin API takes a write entry for a Jira project or a Confluence page
// inside a site, exact at the tenant and its profiles, "*" only in the
// platform's whitelist for tenants; and a write inside a site runs only
// with a site write entry and a project or page write entry at every
// layer, on the wr fixture pack run by the fake backend.

// secondaryWriteBody is an admin request body for a twg write entry of a
// secondary kind on the test site.
func secondaryWriteBody(packID, kind, pattern, site string, extra ...string) map[string]any {
	b := map[string]any{"pack_id": packID, "target_kind": kind, "pattern": pattern, "parent_target": site, "access": storage.AccessWrite,
		"reason": reason("write in " + kind + " " + pattern)}
	for i := 0; i+1 < len(extra); i += 2 {
		b[extra[i]] = extra[i+1]
	}
	return b
}

// TestSecondaryWriteEntriesAdmin: with the shipped twg pack (its page kind,
// format confluence-id), the admin API refuses a tenant's, a tenant
// profile's and a platform profile's "*" write entry for a project or a
// page (422 invalid_pattern), takes the platform's "*" for every tenant or
// one, takes exact keys and page ids everywhere, refuses keys the formats
// refuse, and a person subject; a refused entry makes no version. A read
// entry "*" for pages is taken at the tenant as before.
func TestSecondaryWriteEntriesAdmin(t *testing.T) {
	t.Parallel()
	e := newM4Env(t, false, "")
	tp := "/tenants/" + e.tenant + "/policy/whitelist"
	pp := "/platform/policy/whitelist"
	e.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+e.tenant+"/profiles", map[string]string{"name": "bug", "reason": reason("a tenant profile")})
	e.apiOK(alex, http.StatusCreated, "POST", "/platform/profiles", map[string]string{"name": "writers", "reason": reason("a platform profile")})
	number := func(owner string) int {
		if s := e.current(owner); s != nil && s.Version != nil {
			return s.Version.Number
		}
		return 0
	}
	tenantStart, platformStart := number(e.tenant), number("")

	for _, kind := range []string{"project", "page"} {
		// "*" outside the ceiling.
		e.apiCode(alex, 422, "invalid_pattern", "POST", tp, secondaryWriteBody("twg", kind, "*", twgSite))
		e.apiCode(alex, 422, "invalid_pattern", "POST", tp, secondaryWriteBody("twg", kind, "*", twgSite, "subject_kind", "profile", "subject_id", "bug"))
		e.apiCode(alex, 422, "invalid_pattern", "POST", pp, secondaryWriteBody("twg", kind, "*", twgSite, "subject_kind", "profile", "subject_id", "writers"))
		// A person is no subject of a whitelist entry: "*" is refused as
		// outside the ceiling, an exact key for the subject.
		e.apiCode(alex, 422, "invalid_pattern", "POST", pp, secondaryWriteBody("twg", kind, "*", twgSite, "subject_kind", "person", "subject_id", e.core.LocalPerson().ID))
		e.apiCode(alex, 422, "invalid_subject", "POST", pp, secondaryWriteBody("twg", kind, map[string]string{"project": "ABC", "page": "12345"}[kind], twgSite, "subject_kind", "person", "subject_id", e.core.LocalPerson().ID))
		// No parent, or a parent the grammar refuses.
		e.apiCode(alex, 422, "invalid_parent_target", "POST", tp, secondaryWriteBody("twg", kind, "*", ""))
		e.apiCode(alex, 422, "invalid_parent_target", "POST", tp, secondaryWriteBody("twg", kind, "*", "https://"+twgSite))
	}
	// Keys the formats refuse: a project is a jira-project key, a page a
	// confluence-id.
	for _, bad := range []struct{ kind, pattern string }{
		{"project", "abc"}, {"project", "ABC-1"}, {"project", "10001"}, {"project", "AB*"}, {"project", "ABC" + string(rune(0x200B))},
		{"page", "0"}, {"page", "012"}, {"page", "abc"}, {"page", "12a"}, {"page", "-1"}, {"page", "12*"}, {"page", "ENG"},
		{"page", "1" + string(rune(0xFF12))},
	} {
		e.apiCode(alex, 422, "invalid_pattern", "POST", tp, secondaryWriteBody("twg", bad.kind, bad.pattern, twgSite))
		e.apiCode(alex, 422, "invalid_pattern", "POST", pp, secondaryWriteBody("twg", bad.kind, bad.pattern, twgSite))
	}
	if n := number(e.tenant); n != tenantStart {
		t.Errorf("a refused entry made tenant version %d", n)
	}
	if n := number(""); n != platformStart {
		t.Errorf("a refused entry made platform version %d", n)
	}

	// Taken: the platform's ceiling for every tenant and for one, exact keys
	// and page ids at the tenant, its profile and a platform profile.
	for _, kind := range []string{"project", "page"} {
		e.apiOK(alex, http.StatusCreated, "POST", pp, secondaryWriteBody("twg", kind, "*", twgSite))
		e.apiOK(alex, http.StatusCreated, "POST", pp, secondaryWriteBody("twg", kind, "*", twgSite, "subject_id", e.tenant))
	}
	for _, ok := range []struct{ kind, pattern string }{{"project", "ABC"}, {"project", "AB_1"}, {"page", "12345"}, {"page", "1234567890123456789"}} {
		e.apiOK(alex, http.StatusCreated, "POST", tp, secondaryWriteBody("twg", ok.kind, ok.pattern, twgSite))
		e.apiOK(alex, http.StatusCreated, "POST", tp, secondaryWriteBody("twg", ok.kind, ok.pattern, twgSite, "subject_kind", "profile", "subject_id", "bug"))
		e.apiOK(alex, http.StatusCreated, "POST", pp, secondaryWriteBody("twg", ok.kind, ok.pattern, twgSite, "subject_kind", "profile", "subject_id", "writers"))
	}
	e.apiCode(alex, 409, "duplicate_entry", "POST", tp, secondaryWriteBody("twg", "page", "12345", twgSite))
	// Reads are as before: "*" and exact read entries for pages.
	read := secondaryWriteBody("twg", "page", "*", twgSite)
	delete(read, "access")
	e.apiOK(alex, http.StatusCreated, "POST", tp, read)
	read["access"] = storage.AccessRead
	read["pattern"] = "777"
	e.apiOK(alex, http.StatusCreated, "POST", tp, read)

	// What the tenant's version holds.
	got := map[string]bool{}
	for _, en := range e.current(e.tenant).Whitelist {
		if en.ParentTarget == twgSite {
			got[en.SubjectKind+" "+en.TargetKind+" "+en.Pattern+" "+storage.AccessOf(en)] = true
		}
	}
	for _, want := range []string{"tenant project ABC write", "tenant page 12345 write", "profile page 12345 write", "tenant page * read", "tenant page 777 read"} {
		if !got[want] {
			t.Errorf("no entry %q in %v", want, got)
		}
	}
}

// wrSecondaryReady makes the wr fixture's three writes on a site ready to
// run: reviewed and enabled, allowed by name at the platform and the
// tenant, and the site written to at both; the project and page entries
// are the test's.
func (e *env) wrSecondaryReady() {
	e.t.Helper()
	for _, path := range []string{"jira comment create", "jira comment note", "confluence page update"} {
		e.apiOK(alex, http.StatusOK, "POST", "/commands/"+e.wrCommandID(path)+"/review", map[string]string{})
		e.apiOK(alex, http.StatusOK, "PUT", e.wrSwitch(path), map[string]any{"enabled": true, "reason": reason("write in jira and confluence")})
		e.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/rules", ruleBody("allow", "wr", path))
		e.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+e.tenant+"/policy/rules", ruleBody("allow", "wr", path))
	}
	site := map[string]any{"pack_id": "wr", "target_kind": "site", "pattern": twgSite, "access": storage.AccessWrite, "reason": reason("write on the site")}
	e.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/whitelist", site)
	e.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+e.tenant+"/policy/whitelist", site)
}

// TestSecondaryWriteRuns (D153): on the wr fixture, a comment on an issue
// key and a page update run only in a project or page the tenant's write
// entries name, under the platform's "*" ceiling; the execution records the
// secondary target and entry; the simulator agrees. An issue number is
// refused (120 missing_secondary) before policy; a read entry for a page
// lets no write through; without the tenant's site write entry nothing
// runs; and a tenant "*" write entry stored some other way lets nothing
// through.
func TestSecondaryWriteRuns(t *testing.T) {
	t.Parallel()
	e := newWrEnv(t, wrOptions{})
	e.packConnection("wr", wrHost, "")
	e.wrSecondaryReady()
	tp := "/tenants/" + e.tenant + "/policy/whitelist"
	for _, kind := range []string{"project", "page"} {
		e.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/whitelist", secondaryWriteBody("wr", kind, "*", twgSite))
	}
	e.apiOK(alex, http.StatusCreated, "POST", tp, secondaryWriteBody("wr", "project", "ABC", twgSite))
	e.apiOK(alex, http.StatusCreated, "POST", tp, secondaryWriteBody("wr", "page", "12345", twgSite))
	// Ids of the current version (every version renews them).
	abc, page := e.secondaryEntryID("project", "ABC"), e.secondaryEntryID("page", "12345")

	comment := func(issue string) []string {
		return []string{"wr", "jira", "comment", "create", issue, "--site", twgSite}
	}
	update := func(id string) []string {
		return []string{"wr", "confluence", "page", "update", id, "--site", twgSite}
	}
	ran := func(step string, args []string, kind, value, entry string) {
		t.Helper()
		r := e.exec(args...)
		rec := e.lastRecord()
		if r.ExitCode != 0 || rec.Decision != execlog.Allow || rec.SecondaryTargetKind != kind || rec.SecondaryTarget != value ||
			rec.SecondaryWhitelistEntryID != entry || rec.Operation != policy.OperationWrite {
			t.Errorf("%s: %s; %s %q; %s %q entry %q", step, brief(r), rec.Decision, rec.DecisionReason, rec.SecondaryTargetKind, rec.SecondaryTarget, rec.SecondaryWhitelistEntryID)
		}
	}
	denied := func(step string, args []string, want string) {
		t.Helper()
		r := e.exec(args...)
		rec := e.lastRecord()
		if r.ExitCode != wire.ExitDenied || rec.DecisionSource != policy.SourceWhitelist || !strings.Contains(rec.DecisionReason, want) || len(r.Stdout) != 0 {
			t.Errorf("%s: %s; %s %q, want %q", step, brief(r), rec.DecisionSource, rec.DecisionReason, want)
		}
	}

	ran("a comment in ABC", comment("ABC-1"), "project", "ABC", abc)
	ran("a page update", update("12345"), "page", "12345", page)
	denied("a comment in XYZ", comment("XYZ-1"), "the tenant whitelist does not allow wr jira comment create on site "+twgSite+", project XYZ")
	denied("another page", update("123456"), "the tenant whitelist does not allow")
	// The simulator decides the same (D58).
	if res := e.simulate(alex, e.tenant, admin.SimulateInput{Args: comment("ABC-1")}); !res.WouldRun {
		t.Errorf("the simulator on ABC: %+v", res)
	}
	if res := e.simulate(alex, e.tenant, admin.SimulateInput{Args: comment("XYZ-1")}); res.WouldRun {
		t.Errorf("the simulator on XYZ: %+v", res)
	}

	// An issue number names no project: refused before policy.
	r := e.exec("wr", "jira", "comment", "note", "10001", "--site", twgSite)
	rec := e.lastRecord()
	if r.ExitCode != wire.ExitRefused || rec.DecisionReason != "refused: missing_secondary" || !strings.Contains(messages(r), "names none") {
		t.Errorf("an issue number: %s; %q", brief(r), rec.DecisionReason)
	}
	ran("a note on a key", []string{"wr", "jira", "comment", "note", "ABC-9", "--site", twgSite}, "project", "ABC", e.secondaryEntryID("project", "ABC"))
	// An issue key the format refuses.
	if r := e.exec(comment("10001")...); r.ExitCode != wire.ExitRefused || e.lastRecord().DecisionReason != "refused: bad_format" {
		t.Errorf("an issue number as a key: %s", brief(r))
	}

	// A read entry for pages lets no write through.
	read := secondaryWriteBody("wr", "page", "*", twgSite)
	read["access"] = storage.AccessRead
	e.apiOK(alex, http.StatusCreated, "POST", tp, read)
	denied("another page beside a read star", update("123456"), "the tenant whitelist does not allow")

	// A tenant "*" write entry stored some other way (the admin API refuses
	// one): it counts as the tenant's entry and lets nothing through.
	// The row goes into the current version beside ABC; removing ABC
	// through the API makes a new version that carries the stored row and
	// is compiled afresh (a compiled version is kept in memory).
	e.rawExec(`INSERT INTO whitelist_entry (id, policy_version_id, tenant_id, position, subject_kind, subject_id, pack_id, target_kind, pattern, parent_target, access)
SELECT 'STOREDSTAR' || id, policy_version_id, tenant_id, (SELECT MAX(position) + 1 FROM whitelist_entry w2 WHERE w2.policy_version_id = w.policy_version_id),
  subject_kind, subject_id, pack_id, target_kind, '*', parent_target, access
FROM whitelist_entry w WHERE target_kind = 'project' AND pattern = 'ABC' AND access = 'write'
  AND policy_version_id = (SELECT current_version_id FROM policy WHERE tenant_id IS NOT NULL)`)
	e.apiOK(alex, http.StatusCreated, "POST", tp+"/"+e.secondaryEntryID("project", "ABC")+"/remove", map[string]string{"reason": reason("leave only the stored star")})
	if got := e.current(e.tenant).Whitelist; !slices.ContainsFunc(got, func(en *storage.WhitelistEntry) bool {
		return en.TargetKind == "project" && en.Pattern == "*" && storage.AccessOf(en) == storage.AccessWrite
	}) || slices.ContainsFunc(got, func(en *storage.WhitelistEntry) bool { return en.TargetKind == "project" && en.Pattern == "ABC" }) {
		t.Fatalf("the new version does not hold the stored star alone: %+v", got)
	}
	denied("a stored tenant star, ABC", comment("ABC-1"), "the tenant whitelist does not allow")
	denied("a stored tenant star, XYZ", comment("XYZ-1"), "the tenant whitelist does not allow")
	ran("the page beside it", update("12345"), "page", "12345", e.secondaryEntryID("page", "12345"))

	// Without the tenant's site write entry, nothing on the site runs.
	var siteID string
	for _, en := range e.current(e.tenant).Whitelist {
		if en.TargetKind == "site" && storage.AccessOf(en) == storage.AccessWrite {
			siteID = en.ID
		}
	}
	e.apiOK(alex, http.StatusCreated, "POST", tp+"/"+siteID+"/remove", map[string]string{"reason": reason("no more site writes")})
	denied("no tenant site write entry", update("12345"), "the tenant whitelist has no write entry for this pack and target kind")
}

// secondaryEntryID is the id, in the tenant's current version, of its write
// entry of a secondary kind on the test site.
func (e *env) secondaryEntryID(kind, pattern string) string {
	e.t.Helper()
	for _, en := range e.current(e.tenant).Whitelist {
		if en.TargetKind == kind && en.Pattern == pattern && en.ParentTarget == twgSite && storage.AccessOf(en) == storage.AccessWrite {
			return en.ID
		}
	}
	e.t.Fatalf("no write entry %s %s", kind, pattern)
	return ""
}
