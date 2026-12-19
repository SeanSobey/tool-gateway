package policy

import (
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// Secondary write entries (D153): a write inside a site (a Jira project, a
// Confluence page) needs a write entry for its site and one for its
// project or page at every layer. A tenant's and a profile's (and a
// platform profile's) secondary write entry names one key; "*" counts only
// in the platform's ceiling, its entries for tenants. A stored write entry
// that breaks that rule still counts as an entry of its layer and lets
// nothing through. A read entry never lets a write through, and a write
// that names no project or page is denied.

// profPlat is a platform profile (its rules and entries are in the
// platform's policy).
const profPlat = "PR-PLAT"

const otherSite = "other.example.test"

func swEntry(id, subjectKind, subjectID, kind, pattern, parent, access string) Entry {
	return Entry{ID: id, SubjectKind: subjectKind, SubjectID: subjectID, Pack: "twg", TargetKind: kind, Pattern: pattern, Parent: parent, Access: access}
}

// swRules allows every twg read ("*") and the two writes by name for a
// subject (D146: "*" never covers a write).
func swRules(prefix, subjectKind, subjectID string) []Rule {
	var out []Rule
	for _, p := range []string{"*", "jira workitem create", "confluence content update"} {
		out = append(out, Rule{ID: prefix + "-" + strings.ReplaceAll(p, " ", "-"), Effect: "allow", SubjectKind: subjectKind, SubjectID: subjectID, Pack: "twg", Pattern: p})
	}
	return out
}

// swLayers holds the given entries, with rules that allow the writes for
// every tenant at the platform, for the tenant, for the tenant's profile
// bug and for the platform profile.
func swLayers(platform, tenant []Entry) Layers {
	pr := append(swRules("R-P", "tenant", ""), swRules("R-PP", "profile", profPlat)...)
	tr := append(swRules("R-T", "tenant", ""), swRules("R-B", "profile", profBug)...)
	return Layers{
		Platform: set("", "V-PLAT", pr, platform),
		Tenant:   set(tenantA, "V-TEN", tr, tenant),
	}
}

// swReq is a request of operation op on site s in a project or a page
// (kind), naming value ("" for none), with profile chosen when not nil.
func swReq(op, s, kind, value string, profile *Profile) *Request {
	cmd := map[string]string{"project": "jira workitem create", "page": "confluence content update"}[kind]
	if op == OperationRead {
		cmd = map[string]string{"project": "jira workitem get", "page": "confluence content get"}[kind]
	}
	r := &Request{TenantID: tenantA, PersonID: personP, Pack: "twg", Command: cmd, Operation: op, HasTarget: true,
		Target: &grammar.Target{Kind: "site", Value: s, Source: "flag:site"}, SecondaryKind: kind, Profile: profile}
	if value != "" {
		r.Secondary = &grammar.Target{Kind: kind, Value: value, Source: "argument:id"}
	}
	return r
}

// TestSecondaryWriteEntries decides writes in a project and a page over the
// layers' site and secondary entries.
func TestSecondaryWriteEntries(t *testing.T) {
	w, rd := storage.AccessWrite, storage.AccessRead
	// The site entries every case starts from: write at the platform (its
	// ceiling) and the tenant, read at the tenant.
	siteP := swEntry("W-SITE-P", "tenant", "", "site", site, "", w)
	siteT := swEntry("W-SITE-T", "tenant", tenantA, "site", site, "", w)
	siteR := swEntry("W-SITE-R", "tenant", tenantA, "site", site, "", rd)
	sites := func(platform, tenant []Entry) ([]Entry, []Entry) {
		return append([]Entry{siteP}, platform...), append([]Entry{siteT, siteR}, tenant...)
	}
	starP := swEntry("W-STAR-P", "tenant", "", "project", "*", site, w)
	abcT := swEntry("W-ABC-T", "tenant", tenantA, "project", "ABC", site, w)
	bug := &Profile{ID: profBug, Name: "bug", Owner: tenantA}
	plat := &Profile{ID: profPlat, Name: "plat"}

	for _, c := range []struct {
		name             string
		platform, tenant []Entry
		bare             bool // the site entries are left out: only these
		profile          *Profile
		kind, value      string
		allow            bool
		entry            string // the secondary entry on an allow
		reason           string // part of the reason on a denial
	}{
		{name: "exact at the tenant, star in the ceiling", platform: []Entry{starP}, tenant: []Entry{abcT},
			kind: "project", value: "ABC", allow: true, entry: "W-ABC-T"},
		{name: "another project", platform: []Entry{starP}, tenant: []Entry{abcT},
			kind: "project", value: "XYZ", reason: "the tenant whitelist does not allow"},
		{name: "a ceiling for this tenant", platform: []Entry{swEntry("W-STAR-PA", "tenant", tenantA, "project", "*", site, w)}, tenant: []Entry{abcT},
			kind: "project", value: "ABC", allow: true, entry: "W-ABC-T"},
		{name: "a ceiling for another tenant only", platform: []Entry{swEntry("W-STAR-PB", "tenant", tenantB, "project", "*", site, w)}, tenant: []Entry{abcT},
			kind: "project", value: "ABC", reason: "the platform whitelist has no write entry for projects"},
		{name: "exact at both", platform: []Entry{swEntry("W-ABC-P", "tenant", "", "project", "ABC", site, w)}, tenant: []Entry{abcT},
			kind: "project", value: "ABC", allow: true, entry: "W-ABC-T"},
		{name: "the platform names another project", platform: []Entry{swEntry("W-XYZ-P", "tenant", "", "project", "XYZ", site, w)}, tenant: []Entry{abcT},
			kind: "project", value: "ABC", reason: "the platform whitelist does not allow"},
		{name: "the ceiling is for another site", platform: []Entry{swEntry("W-STAR-PO", "tenant", "", "project", "*", otherSite, w)}, tenant: []Entry{abcT},
			kind: "project", value: "ABC", reason: "the platform whitelist has no write entry for projects"},
		{name: "no project write entry at the platform", tenant: []Entry{abcT},
			kind: "project", value: "ABC", reason: "the platform whitelist has no write entry for projects"},
		{name: "no project write entry at the tenant", platform: []Entry{starP},
			kind: "project", value: "ABC", reason: "the tenant whitelist has no write entry for projects"},

		// A tenant's "*" (D153 refuses it when written; one stored some
		// other way): it counts as an entry and matches nothing.
		{name: "a stored tenant star", platform: []Entry{starP}, tenant: []Entry{swEntry("W-STAR-T", "tenant", tenantA, "project", "*", site, w)},
			kind: "project", value: "ABC", reason: "the tenant whitelist does not allow"},
		{name: "a stored tenant star beside an exact entry", platform: []Entry{starP}, tenant: []Entry{swEntry("W-STAR-T", "tenant", tenantA, "project", "*", site, w), abcT},
			kind: "project", value: "ABC", allow: true, entry: "W-ABC-T"},
		// Other malformed stored write entries.
		{name: "a secondary write entry with no parent", platform: []Entry{starP}, tenant: []Entry{swEntry("W-NOPARENT", "tenant", tenantA, "project", "ABC", "", w)},
			kind: "project", value: "ABC", reason: "the tenant whitelist does not allow"},
		{name: "a wildcard key", platform: []Entry{starP}, tenant: []Entry{swEntry("W-ABSTAR", "tenant", tenantA, "project", "AB*", site, w)},
			kind: "project", value: "ABC", reason: "the tenant whitelist does not allow"},
		{name: "a key with a zero-width space", platform: []Entry{starP}, tenant: []Entry{swEntry("W-ZW", "tenant", tenantA, "project", "ABC"+string(rune(0x200B)), site, w)},
			kind: "project", value: "ABC", reason: "the tenant whitelist does not allow"},
		{name: "a wildcard key in the ceiling", platform: []Entry{swEntry("W-ABSTAR-P", "tenant", "", "project", "AB*", site, w)}, tenant: []Entry{abcT},
			kind: "project", value: "ABC", reason: "the platform whitelist does not allow"},

		// A read entry never lets a write through.
		{name: "read entries only at the tenant", platform: []Entry{starP}, tenant: []Entry{swEntry("W-ABC-TR", "tenant", tenantA, "project", "ABC", site, rd), swEntry("W-STAR-TR", "tenant", tenantA, "project", "*", site, rd)},
			kind: "project", value: "ABC", reason: "the tenant whitelist has no write entry for projects"},
		{name: "read entries only at the platform", platform: []Entry{swEntry("W-STAR-PR", "tenant", "", "project", "*", site, rd)}, tenant: []Entry{abcT},
			kind: "project", value: "ABC", reason: "the platform whitelist has no write entry for projects"},

		// The site write entry is needed at every layer.
		{name: "no site write entry at the platform", bare: true, platform: []Entry{starP, swEntry("W-SITE-PR", "tenant", "", "site", site, "", rd)}, tenant: []Entry{siteT, abcT},
			kind: "project", value: "ABC", reason: "the platform whitelist has no write entry for this pack and target kind"},
		{name: "no site write entry at the tenant", bare: true, platform: []Entry{siteP, starP}, tenant: []Entry{siteR, abcT},
			kind: "project", value: "ABC", reason: "the tenant whitelist has no write entry for this pack and target kind"},
		{name: "the tenant's site write entry is for another site", bare: true, platform: []Entry{siteP, starP}, tenant: []Entry{swEntry("W-SITE-TO", "tenant", tenantA, "site", otherSite, "", w), siteR, abcT},
			kind: "project", value: "ABC", reason: "the tenant whitelist has no write entry that allows"},

		// A profile of the tenant: its own site and project write entries.
		{name: "a profile with its own entries", platform: []Entry{starP},
			tenant:  []Entry{abcT, swEntry("W-SITE-B", "profile", profBug, "site", site, "", w), swEntry("W-ABC-B", "profile", profBug, "project", "ABC", site, w)},
			profile: bug, kind: "project", value: "ABC", allow: true, entry: "W-ABC-B"},
		{name: "a profile with no project write entry", platform: []Entry{starP},
			tenant:  []Entry{abcT, swEntry("W-SITE-B", "profile", profBug, "site", site, "", w)},
			profile: bug, kind: "project", value: "ABC", reason: "the profile bug whitelist has no write entry for projects"},
		{name: "a profile's star", platform: []Entry{starP},
			tenant:  []Entry{abcT, swEntry("W-SITE-B", "profile", profBug, "site", site, "", w), swEntry("W-STAR-B", "profile", profBug, "project", "*", site, w)},
			profile: bug, kind: "project", value: "ABC", reason: "the profile bug whitelist does not allow"},
		{name: "a profile with no site write entry", platform: []Entry{starP},
			tenant:  []Entry{abcT, swEntry("W-ABC-B", "profile", profBug, "project", "ABC", site, w)},
			profile: bug, kind: "project", value: "ABC", reason: "the profile bug whitelist has no write entry for this pack and target kind"},
		// A platform profile is not the ceiling: its "*" matches nothing.
		{name: "a platform profile's exact entry", platform: []Entry{starP, swEntry("W-SITE-PP", "profile", profPlat, "site", site, "", w), swEntry("W-ABC-PP", "profile", profPlat, "project", "ABC", site, w)},
			tenant: []Entry{abcT}, profile: plat, kind: "project", value: "ABC", allow: true, entry: "W-ABC-PP"},
		{name: "a platform profile's star", platform: []Entry{starP, swEntry("W-SITE-PP", "profile", profPlat, "site", site, "", w), swEntry("W-STAR-PP", "profile", profPlat, "project", "*", site, w)},
			tenant: []Entry{abcT}, profile: plat, kind: "project", value: "ABC", reason: "the profile plat whitelist does not allow"},

		// A write that names no project: denied, whatever the entries.
		{name: "no project named", platform: []Entry{starP}, tenant: []Entry{abcT, swEntry("W-STAR-T", "tenant", tenantA, "project", "*", site, w)},
			kind: "project", reason: "names no project (missing_secondary)"},
		{name: "no page named", platform: []Entry{swEntry("W-PSTAR-P", "tenant", "", "page", "*", site, w)}, tenant: []Entry{swEntry("W-PG-T", "tenant", tenantA, "page", "12345", site, w)},
			kind: "page", reason: "names no page (missing_secondary)"},

		// Pages, as projects.
		{name: "a page", platform: []Entry{swEntry("W-PSTAR-P", "tenant", "", "page", "*", site, w)}, tenant: []Entry{swEntry("W-PG-T", "tenant", tenantA, "page", "12345", site, w)},
			kind: "page", value: "12345", allow: true, entry: "W-PG-T"},
		{name: "another page", platform: []Entry{swEntry("W-PSTAR-P", "tenant", "", "page", "*", site, w)}, tenant: []Entry{swEntry("W-PG-T", "tenant", tenantA, "page", "12345", site, w)},
			kind: "page", value: "123456", reason: "the tenant whitelist does not allow"},
		{name: "a project entry does not reach a page", platform: []Entry{swEntry("W-PSTAR-P", "tenant", "", "page", "*", site, w), starP}, tenant: []Entry{swEntry("W-NUM-T", "tenant", tenantA, "project", "12345", site, w)},
			kind: "page", value: "12345", reason: "the tenant whitelist has no write entry for pages"},
		{name: "a stored tenant page star", platform: []Entry{swEntry("W-PSTAR-P", "tenant", "", "page", "*", site, w)}, tenant: []Entry{swEntry("W-PSTAR-T", "tenant", tenantA, "page", "*", site, w)},
			kind: "page", value: "12345", reason: "the tenant whitelist does not allow"},
	} {
		platform, tenant := c.platform, c.tenant
		if !c.bare {
			platform, tenant = sites(c.platform, c.tenant)
		}
		l := swLayers(platform, tenant)
		r := swReq(OperationWrite, site, c.kind, c.value, c.profile)
		d := ev.Decide(l, r)
		if d.Allow != c.allow {
			t.Errorf("%s: allow %t, want %t: %s", c.name, d.Allow, c.allow, d.Reason)
			continue
		}
		if c.allow && d.SecondaryWhitelistEntryID != c.entry {
			t.Errorf("%s: secondary entry %q, want %q", c.name, d.SecondaryWhitelistEntryID, c.entry)
		}
		if !c.allow && (d.Source != SourceWhitelist || d.RuleID != "" || !strings.Contains(d.Reason, c.reason)) {
			t.Errorf("%s: %+v, want a whitelist denial with %q", c.name, d, c.reason)
		}
		// A scope's secondary coverage counts the same entries: what the
		// write is denied by, a scope pattern for the key is not covered by.
		if c.value != "" && c.profile == nil && !c.bare {
			covered := SecondaryWhitelistCovers(l, r, c.kind, site, c.value) == ""
			if covered != c.allow {
				t.Errorf("%s: secondary coverage %t, want %t", c.name, covered, c.allow)
			}
		}
	}
}

// TestSecondaryWriteEntriesLeaveReads: secondary write entries, the
// ceiling's "*" and malformed ones included, change no read decision at any
// layer, with or without read entries of the kind.
func TestSecondaryWriteEntriesLeaveReads(t *testing.T) {
	w, rd := storage.AccessWrite, storage.AccessRead
	writes := []Entry{
		swEntry("W-STAR-P", "tenant", "", "project", "*", site, w),
		swEntry("W-ABC-T", "tenant", tenantA, "project", "ABC", site, w),
		swEntry("W-STAR-T", "tenant", tenantA, "project", "*", site, w),
		swEntry("W-XYZ-B", "profile", profBug, "project", "XYZ", site, w),
		swEntry("W-NOPARENT", "tenant", tenantA, "project", "ABC", "", w),
		swEntry("W-PG-T", "tenant", tenantA, "page", "12345", site, w),
	}
	starts := []struct {
		name             string
		platform, tenant []Entry
	}{
		{"site only", nil, []Entry{swEntry("W-SITE-R", "tenant", tenantA, "site", site, "", rd)}},
		{"project read entries", []Entry{swEntry("W-STAR-PR", "tenant", "", "project", "*", site, rd)},
			[]Entry{swEntry("W-SITE-R", "tenant", tenantA, "site", site, "", rd), swEntry("W-ABC-R", "tenant", tenantA, "project", "ABC", site, rd)}},
	}
	n := 0
	for _, s := range starts {
		for _, profile := range []*Profile{nil, {ID: profBug, Name: "bug", Owner: tenantA}} {
			for _, value := range []string{"ABC", "XYZ", ""} {
				r := swReq(OperationRead, site, "project", value, profile)
				before := ev.Decide(swLayers(s.platform, s.tenant), r)
				for i, add := range writes {
					platform, tenant := append([]Entry{}, s.platform...), append([]Entry{}, s.tenant...)
					if add.SubjectID == "" {
						platform = append([]Entry{add}, platform...)
					} else {
						tenant = append([]Entry{add}, tenant...)
					}
					got := ev.Decide(swLayers(platform, tenant), r)
					if !sameDecision(before, got) {
						t.Errorf("%s, profile %v, project %q, with write entry %d: decision changed\nbefore %+v\nafter  %+v", s.name, profile != nil, value, i, before, got)
					}
					n++
				}
			}
		}
	}
	if n != len(starts)*2*3*len(writes) {
		t.Fatalf("ran %d cases", n)
	}
}

// TestSecondaryWriteStarSubjectsNeverAllow: a stored platform entry with
// subject person or profile, a secondary kind and pattern "*" (access write)
// is not the ceiling (writeCeiling: subject tenant only), so it never lets a
// write through, whatever else the layers hold.
func TestSecondaryWriteStarSubjectsNeverAllow(t *testing.T) {
	w := storage.AccessWrite
	siteP := swEntry("W-SITE-P", "tenant", "", "site", site, "", w)
	siteT := swEntry("W-SITE-T", "tenant", tenantA, "site", site, "", w)
	abcT := swEntry("W-ABC-T", "tenant", tenantA, "project", "ABC", site, w)
	bug := &Profile{ID: profBug, Name: "bug", Owner: tenantA}
	plat := &Profile{ID: profPlat, Name: "plat"}
	for _, c := range []struct {
		name    string
		entry   Entry
		profile *Profile
		extra   []Entry // more platform entries
		tenant  []Entry // more tenant entries
	}{
		{"person", swEntry("W-STAR-PERSON", "person", personP, "project", "*", site, w), nil, nil, []Entry{abcT}},
		{"person, with a profile", swEntry("W-STAR-PERSON", "person", personP, "project", "*", site, w), bug, nil, []Entry{abcT}},
		{"profile", swEntry("W-STAR-PROF", "profile", profPlat, "project", "*", site, w), plat, []Entry{swEntry("W-SITE-PP", "profile", profPlat, "site", site, "", w)}, []Entry{abcT}},
		{"profile, no profile chosen", swEntry("W-STAR-PROF", "profile", profPlat, "project", "*", site, w), nil, nil, []Entry{abcT}},
		{"profile of the tenant", swEntry("W-STAR-PROF", "profile", profBug, "project", "*", site, w), bug, nil, []Entry{abcT}},
		{"person, page", swEntry("W-STAR-PERSON", "person", personP, "page", "*", site, w), nil, nil, []Entry{swEntry("W-PG-T", "tenant", tenantA, "page", "12345", site, w)}},
	} {
		kind, value := c.entry.TargetKind, "ABC"
		if kind == "page" {
			value = "12345"
		}
		platform := append([]Entry{siteP, c.entry}, c.extra...)
		tenant := append([]Entry{siteT}, c.tenant...)
		d := ev.Decide(swLayers(platform, tenant), swReq(OperationWrite, site, kind, value, c.profile))
		if d.Allow {
			t.Errorf("%s: a platform star for this subject let a write through: %+v", c.name, d)
		}
		// Whatever it applies to, it is never usable in the platform layer.
		r := swReq(OperationWrite, site, kind, value, c.profile)
		ly := layer{label: LayerPlatform}
		if c.profile != nil && c.entry.SubjectKind == "profile" {
			ly.profile = c.profile
		}
		if _, usable := c.entry.appliesSecondary(ly, r, kind, site); usable {
			t.Errorf("%s: the entry is usable", c.name)
		}
	}
}

// TestSecondaryWriteUsable: Entry.appliesSecondary for a write runs
// CheckWriteEntry with the layer's ceiling, so the same stored entry is
// usable in the platform's ceiling and not in a tenant's or a profile's.
func TestSecondaryWriteUsable(t *testing.T) {
	star := swEntry("W", "tenant", "", "project", "*", site, storage.AccessWrite)
	r := swReq(OperationWrite, site, "project", "ABC", nil)
	for _, c := range []struct {
		ly      layer
		subject string
		usable  bool
	}{
		{layer{label: LayerPlatform}, "tenant", true},
		{layer{label: LayerTenant}, "tenant", false},
		{layer{label: "profile bug", profile: &Profile{ID: profBug, Name: "bug", Owner: tenantA}}, "profile", false},
		{layer{label: "profile plat", profile: &Profile{ID: profPlat, Name: "plat"}}, "profile", false},
	} {
		e := star
		e.SubjectKind = c.subject
		if c.subject == "profile" {
			e.SubjectID = c.ly.profile.ID
		}
		applies, usable := e.appliesSecondary(c.ly, r, "project", site)
		if !applies || usable != c.usable {
			t.Errorf("%s: applies %t usable %t, want usable %t", c.ly.label, applies, usable, c.usable)
		}
		// For a read the same entry (were it a read entry) is usable
		// everywhere: the write rule changes reads nothing.
		e.Access = storage.AccessRead
		rr := swReq(OperationRead, site, "project", "ABC", nil)
		if applies, usable := e.appliesSecondary(c.ly, rr, "project", site); !applies || !usable {
			t.Errorf("%s: a read entry: applies %t usable %t", c.ly.label, applies, usable)
		}
	}
	// A platform entry for one tenant is the ceiling too.
	one := star
	one.SubjectID = tenantA
	if applies, usable := one.appliesSecondary(layer{label: LayerPlatform}, r, "project", site); !applies || !usable {
		t.Errorf("the ceiling for one tenant: applies %t usable %t", applies, usable)
	}
}
