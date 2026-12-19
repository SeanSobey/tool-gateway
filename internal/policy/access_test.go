package policy

import (
	"fmt"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// The write whitelist (D146 to D149): a read counts only read entries, a
// write only write entries, and a layer with no write entry denies a write,
// the platform's included.

func accessEntry(id, subjectKind, subjectID, pattern, access string) Entry {
	return Entry{ID: id, SubjectKind: subjectKind, SubjectID: subjectID, Pack: "glab", TargetKind: "repository", Pattern: pattern, Access: access}
}

// opReq is a request for a read (mr list) or a write (mr create) on repo,
// with the profile bug chosen when profile is true.
func opReq(op, repo string, profile bool) *Request {
	cmd := "mr list"
	if op == OperationWrite {
		cmd = "mr create"
	}
	r := req(cmd, repo)
	r.Operation = op
	if profile {
		r.Profile = &Profile{ID: profBug, Name: "bug", Owner: tenantA}
	}
	return r
}

// accessLayers allows both commands exactly at the platform, the tenant and
// the tenant's profile bug, with the given entries.
func accessLayers(platform, tenant []Entry) Layers {
	rules := func(subject, id string) []Rule {
		var out []Rule
		for _, cmd := range []string{"mr list", "mr create"} {
			out = append(out, Rule{ID: "R-" + strings.ReplaceAll(cmd, " ", "-") + "-" + subject, Effect: "allow", SubjectKind: subject, SubjectID: id, Pack: "glab", Pattern: cmd})
		}
		return out
	}
	tenantRules := append(rules("tenant", ""), rules("profile", profBug)...)
	return Layers{
		Platform: set("", "V-PLAT", rules("tenant", ""), platform),
		Tenant:   set(tenantA, "V-TEN", tenantRules, tenant),
	}
}

func sameDecision(a, b Decision) bool {
	return a.Allow == b.Allow && a.Source == b.Source && a.Reason == b.Reason && a.PolicyVersionID == b.PolicyVersionID &&
		a.RuleID == b.RuleID && a.WhitelistEntryID == b.WhitelistEntryID && a.SecondaryWhitelistEntryID == b.SecondaryWhitelistEntryID
}

// TestEntryAccessNeverCrosses: over every operation (read, write), the
// access of an added entry (read, write) and the layer it is added to
// (platform, tenant, profile), and from several starting whitelists, an
// entry of the other access never changes a decision: a write entry never
// changes a read decision and a read entry never changes a write decision.
// WhitelistCovers likewise.
func TestEntryAccessNeverCrosses(t *testing.T) {
	type start struct {
		name             string
		platform, tenant []Entry
	}
	starts := []start{
		{"empty", nil, nil},
		{"tenant read", nil, []Entry{accessEntry("W-TR", "tenant", tenantA, "group/proj", storage.AccessRead)}},
		{"tenant write", nil, []Entry{accessEntry("W-TW", "tenant", tenantA, "group/proj", storage.AccessWrite)}},
		{"both everywhere", []Entry{
			accessEntry("W-PR", "tenant", "", "group/*", storage.AccessRead),
			accessEntry("W-PW", "tenant", "", "group/*", storage.AccessWrite),
		}, []Entry{
			accessEntry("W-TR", "tenant", tenantA, "group/proj", storage.AccessRead),
			accessEntry("W-TW", "tenant", tenantA, "group/proj", storage.AccessWrite),
			accessEntry("W-BR", "profile", profBug, "group/proj", storage.AccessRead),
			accessEntry("W-BW", "profile", profBug, "group/proj", storage.AccessWrite),
		}},
		{"platform ceiling elsewhere", []Entry{
			accessEntry("W-PR", "tenant", "", "other/*", storage.AccessRead),
			accessEntry("W-PW", "tenant", "", "other/*", storage.AccessWrite),
		}, []Entry{
			accessEntry("W-TR", "tenant", tenantA, "group/proj", storage.AccessRead),
			accessEntry("W-TW", "tenant", tenantA, "group/proj", storage.AccessWrite),
		}},
	}
	other := map[string]string{OperationRead: storage.AccessWrite, OperationWrite: storage.AccessRead}
	n := 0
	for _, s := range starts {
		for _, op := range []string{OperationRead, OperationWrite} {
			for _, layer := range []string{LayerPlatform, LayerTenant, LayerProfile} {
				// The added entry matches the target (group/proj, group/*)
				// or does not (other/proj, other/*): neither changes a
				// decision of the other access.
				for _, pattern := range []string{"group/proj", "group/*", "other/proj", "other/*"} {
					for _, profile := range []bool{false, true} {
						base := accessLayers(s.platform, s.tenant)
						r := opReq(op, "group/proj", profile)
						before := ev.Decide(base, r)
						coverBefore := WhitelistCovers(base, r, "repository", "group/proj")

						platform, tenant := append([]Entry{}, s.platform...), append([]Entry{}, s.tenant...)
						added := accessEntry("W-ADDED", "tenant", "", pattern, other[op])
						switch layer {
						case LayerPlatform:
							platform = append([]Entry{added}, platform...)
						case LayerTenant:
							added.SubjectID = tenantA
							tenant = append([]Entry{added}, tenant...)
						case LayerProfile:
							added.SubjectKind, added.SubjectID = "profile", profBug
							tenant = append([]Entry{added}, tenant...)
						}
						after := accessLayers(platform, tenant)
						got := ev.Decide(after, r)
						where := fmt.Sprintf("%s: %s with an added %s entry %s at the %s (profile %t)", s.name, op, other[op], pattern, layer, profile)
						if !sameDecision(before, got) {
							t.Errorf("%s: decision changed\nbefore %+v\nafter  %+v", where, before, got)
						}
						if c := WhitelistCovers(after, r, "repository", "group/proj"); c != coverBefore {
							t.Errorf("%s: coverage changed from %q to %q", where, coverBefore, c)
						}
						n++
					}
				}
			}
		}
	}
	if n != len(starts)*2*3*4*2 {
		t.Fatalf("ran %d cases", n)
	}
}

// TestWriteEntriesDecide: a write needs a write entry at every layer, the
// platform's included (an empty platform whitelist sets no ceiling on a
// read, and denies a write), and the decision names the last layer's
// entry; a read entry, or an entry with no access (read), never lets a
// write through; an operation that is neither read nor write counts no
// entry; a write with no target is denied.
func TestWriteEntriesDecide(t *testing.T) {
	tw := accessEntry("W-TW", "tenant", tenantA, "group/proj", storage.AccessWrite)
	tr := accessEntry("W-TR", "tenant", tenantA, "group/proj", storage.AccessRead)
	pw := accessEntry("W-PW", "tenant", "", "group/*", storage.AccessWrite)
	pr := accessEntry("W-PR", "tenant", "", "group/*", storage.AccessRead)
	bw := accessEntry("W-BW", "profile", profBug, "group/proj", storage.AccessWrite)
	plain := accessEntry("W-PLAIN", "tenant", tenantA, "group/proj", "")
	for _, c := range []struct {
		name             string
		op               string
		profile          bool
		platform, tenant []Entry
		repo             string
		allow            bool
		entry, version   string
		reason           string // part of the reason on a denial
	}{
		{"write, write entries at platform and tenant", OperationWrite, false, []Entry{pw}, []Entry{tw}, "group/proj", true, "W-TW", "V-TEN", ""},
		{"write, platform with no entries", OperationWrite, false, nil, []Entry{tw}, "group/proj", false, "", "V-PLAT", "platform whitelist has no write entry"},
		{"write, platform with a read entry only", OperationWrite, false, []Entry{pr}, []Entry{tw}, "group/proj", false, "", "V-PLAT", "platform whitelist has no write entry"},
		{"write, platform write entry elsewhere", OperationWrite, false, []Entry{accessEntry("W-PX", "tenant", "", "other/*", storage.AccessWrite)}, []Entry{tw}, "group/proj", false, "", "V-PLAT", "no write entry that allows"},
		{"write, platform write entry for another tenant", OperationWrite, false, []Entry{accessEntry("W-PB", "tenant", tenantB, "group/*", storage.AccessWrite)}, []Entry{tw}, "group/proj", false, "", "V-PLAT", "platform whitelist has no write entry"},
		{"write, tenant read entry only", OperationWrite, false, []Entry{pw}, []Entry{tr}, "group/proj", false, "", "V-TEN", "tenant whitelist has no write entry"},
		{"write, tenant entry with no access is read", OperationWrite, false, []Entry{pw}, []Entry{plain}, "group/proj", false, "", "V-TEN", "tenant whitelist has no write entry"},
		{"write, tenant write entry for another target", OperationWrite, false, []Entry{pw}, []Entry{tw}, "group/other", false, "", "V-TEN", "no write entry that allows"},
		{"write, profile without a write entry", OperationWrite, true, []Entry{pw}, []Entry{tw}, "group/proj", false, "", "V-TEN", "profile bug whitelist has no write entry"},
		{"write, profile with a write entry", OperationWrite, true, []Entry{pw}, []Entry{tw, bw}, "group/proj", true, "W-BW", "V-TEN", ""},
		{"read, platform with write entries only sets no ceiling", OperationRead, false, []Entry{pw}, []Entry{tr}, "group/proj", true, "W-TR", "V-TEN", ""},
		{"read, platform with no entries", OperationRead, false, nil, []Entry{tr}, "group/proj", true, "W-TR", "V-TEN", ""},
		{"read, tenant write entry only", OperationRead, false, nil, []Entry{tw}, "group/proj", false, "", "V-TEN", "tenant whitelist does not allow"},
		{"read, entry with no access", OperationRead, false, nil, []Entry{plain}, "group/proj", true, "W-PLAIN", "V-TEN", ""},
		{"read with no operation is a read", "", false, []Entry{pw}, []Entry{tr, tw}, "group/proj", true, "W-TR", "V-TEN", ""},
		{"execute counts no entry", "execute", false, []Entry{pw, pr}, []Entry{tw, tr}, "group/proj", false, "", "V-PLAT", "platform whitelist does not allow"},
		{"a hostile operation counts no entry", "Write", false, []Entry{pw, pr}, []Entry{tw, tr}, "group/proj", false, "", "V-PLAT", "platform whitelist does not allow"},
	} {
		r := opReq(c.op, c.repo, c.profile)
		if c.op != OperationRead && c.op != OperationWrite {
			r.Command = "mr create" // allowed by the layers' rules
		}
		d := ev.Decide(accessLayers(c.platform, c.tenant), r)
		if d.Allow != c.allow || d.WhitelistEntryID != c.entry || d.PolicyVersionID != c.version ||
			(!c.allow && (d.Source != SourceWhitelist || d.RuleID != "" || !strings.Contains(d.Reason, c.reason))) {
			t.Errorf("%s: %+v", c.name, d)
		}
	}

	// A write that names no target: no write entry can let it through.
	r := opReq(OperationWrite, "", false)
	r.HasTarget = false
	if d := ev.Decide(accessLayers([]Entry{pw}, []Entry{tw}), r); d.Allow || d.Source != SourceWhitelist {
		t.Errorf("a write with no target: %+v", d)
	}
	// A write whose command names a target the request left out: denied
	// as for a read.
	r = opReq(OperationWrite, "", false)
	if d := ev.Decide(accessLayers([]Entry{pw}, []Entry{tw}), r); d.Allow || d.Source != SourceWhitelist || !strings.Contains(d.Reason, "could not be worked out") {
		t.Errorf("a write with its target missing: %+v", d)
	}
	// With no platform policy at all, a read's coverage has no ceiling and a
	// write's has nothing at the platform.
	noPlatform := accessLayers(nil, []Entry{tw, tr})
	noPlatform.Platform = nil
	if why := WhitelistCovers(noPlatform, opReq(OperationRead, "group/proj", false), "repository", "group/proj"); why != "" {
		t.Errorf("a read with no platform policy: %s", why)
	}
	if why := WhitelistCovers(noPlatform, opReq(OperationWrite, "group/proj", false), "repository", "group/proj"); !strings.Contains(why, "platform") {
		t.Errorf("a write with no platform policy: %q", why)
	}
	// Compiled from stored rows, the access is kept and "" is read.
	c := Compile(&storage.PolicySet{Policy: &storage.Policy{ID: "POL", TenantID: tenantA}, Whitelist: []*storage.WhitelistEntry{
		{ID: "A", Pattern: "a/b", Access: storage.AccessWrite}, {ID: "B", Pattern: "a/b"}}})
	if c.Whitelist[0].Access != storage.AccessWrite || c.Whitelist[1].Access != storage.AccessRead {
		t.Errorf("compiled %+v", c.Whitelist)
	}
}

// TestWriteEntriesSuffixKind: the D150 suffix matching is kept for reads,
// and a read suffix entry never lets a write through on kind org.
func TestWriteEntriesSuffixKind(t *testing.T) {
	org := func(id, subjectID, pattern, access string) Entry {
		return Entry{ID: id, SubjectKind: "tenant", SubjectID: subjectID, Pack: "sf", TargetKind: "org", Pattern: pattern, Access: access}
	}
	allow := func(id string) Rule {
		return Rule{ID: id, Effect: "allow", SubjectKind: "tenant", Pack: "sf", Pattern: "data query"}
	}
	l := Layers{
		Platform: set("", "V-PLAT", []Rule{allow("R-P")}, nil),
		Tenant:   set(tenantA, "V-TEN", []Rule{allow("R-T")}, []Entry{org("W-SUF", tenantA, "*@sandbox.example.test", storage.AccessRead)}),
	}
	sf := func(op string) *Request {
		return &Request{TenantID: tenantA, PersonID: personP, Pack: "sf", Command: "data query", Operation: op, HasTarget: true,
			Target: &grammar.Target{Kind: "org", Value: "dev.user@Sandbox.example.test", Source: "flag:target-org"}}
	}
	if d := ev.Decide(l, sf(OperationRead)); !d.Allow || d.WhitelistEntryID != "W-SUF" {
		t.Errorf("read on a suffix entry: %+v", d)
	}
	if d := ev.Decide(l, sf(OperationWrite)); d.Allow {
		t.Errorf("a read suffix entry let a write through: %+v", d)
	}
}

// TestWriteSecondaryFailsClosed: at the secondary level (D56) an entry
// counts only for its access too: a write entry of a project kind does not
// narrow a read, and a write with a secondary kind is denied by a layer
// with no write entry of that kind for the site.
func TestWriteSecondaryFailsClosed(t *testing.T) {
	siteW := siteEntry("W-SITE-W", site)
	siteW.Access = storage.AccessWrite
	projW := projectEntry("W-ABC-W", "XYZ", site)
	projW.Access = storage.AccessWrite
	// A write needs an allow that names it exactly at every layer (D146):
	// "*" allows the reads only.
	create := func(id string) Rule {
		return Rule{ID: id, Effect: "allow", SubjectKind: "tenant", Pack: "twg", Pattern: "jira workitem create"}
	}
	platform := set("", "V-PLAT", []Rule{twgAllow("R-P"), create("R-PW")}, []Entry{siteW})
	tenant := set(tenantA, "V-TEN", []Rule{twgAllow("R-T"), create("R-TW")}, []Entry{siteEntry("W-SITE", site), siteW, projW})
	l := Layers{Platform: platform, Tenant: tenant}
	// A read: the project write entry XYZ does not narrow the site, so ABC
	// and none pass as with no project entries.
	for _, p := range []string{"ABC", ""} {
		if d := ev.Decide(l, twgReq("jira workitem get", site, p)); !d.Allow || d.WhitelistEntryID != "W-SITE" || d.SecondaryWhitelistEntryID != "" {
			t.Errorf("read, project %q: %+v", p, d)
		}
	}
	// A write: the platform has no project write entry for the site.
	w := twgReq("jira workitem create", site, "XYZ")
	w.Operation = OperationWrite
	if d := ev.Decide(l, w); d.Allow || d.Source != SourceWhitelist || !strings.Contains(d.Reason, "platform whitelist has no write entry for projects") {
		t.Errorf("write, no platform project write entry: %+v", d)
	}
	if why := SecondaryWhitelistCovers(l, w, "project", site, "XYZ"); why == "" {
		t.Error("a write's secondary coverage passed a layer with no write entry")
	}
	// With one at the platform too, the write passes, naming the tenant's.
	platform.Whitelist = append(platform.Whitelist, projW)
	if d := ev.Decide(l, w); !d.Allow || d.WhitelistEntryID != "W-SITE-W" || d.SecondaryWhitelistEntryID != "W-ABC-W" {
		t.Errorf("write with project write entries: %+v", d)
	}
}

// TestBundleEntryAccess (D146, threat model C16 and C29): a bundle never
// carries a write entry: a parse refuses access write (and any value but
// read), in the team file and the personal file alike; read, or the field
// left out, parses; and an entry with no access marshals without the field,
// so the golden text and hash are those of before writes.
func TestBundleEntryAccess(t *testing.T) {
	const anchor = "    target_kind: repository\n    pattern: group/*\n"
	if !strings.Contains(goldenBundleText, anchor) {
		t.Fatal("the golden text has changed; update the anchor")
	}
	with := func(value string) string {
		return strings.Replace(goldenBundleText, anchor, anchor+"    access: "+value+"\n", 1)
	}
	team, err := ParseBundle([]byte(goldenBundleText))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		value, want string
	}{
		{"write", "whitelist[0].access: write entries do not travel in a bundle"},
		{"Write", `whitelist[0].access: must be read (or left out), found "Write"`},
		{"WRITE", `found "WRITE"`},
		{"rw", `found "rw"`},
		{"'write '", `found "write "`},
		{"\"write\\t\"", "access"},
		{"[write]", "access"},
	} {
		for name, parse := range map[string]func([]byte) (*Bundle, error){
			"team":     ParseBundle,
			"personal": func(b []byte) (*Bundle, error) { return ParseLocalBundle(b, team) },
		} {
			_, err := parse([]byte(with(c.value)))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s file, access %s: %v", name, c.value, err)
			}
		}
	}
	for _, value := range []string{"read", "''"} {
		b, err := ParseBundle([]byte(with(value)))
		if err != nil {
			t.Errorf("access %s: %v", value, err)
			continue
		}
		if a := b.Whitelist[0].Access; a != "" && a != storage.AccessRead {
			t.Errorf("access %s read as %q", value, a)
		}
	}
	text, err := MarshalBundle(goldenBundle())
	if err != nil || string(text) != goldenBundleText || strings.Contains(string(text), "access") {
		t.Errorf("an entry with no access changed the text: %v\n%s", err, text)
	}
}

// TestCheckAccess: only "read" and "write", exactly.
func TestCheckAccess(t *testing.T) {
	for _, ok := range []string{storage.AccessRead, storage.AccessWrite} {
		if err := CheckAccess(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "Write", "WRITE", "Read", "rw", "r", "w", "readwrite", " write", "write ", "write\x00", "write\x1b[0m",
		"wr" + string(rune(0x131)) + "te", "write" + string(rune(0x202E)), string(rune(0xFF57)) + "rite", "write\n", "execute"} {
		if err := CheckAccess(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// TestCheckWriteEntry (D149, D153): a tenant's or a profile's write entry
// is one exact target, or one exact key inside its parent; the platform's
// ceiling may name group/*, or "*" inside a parent; a suffix pattern is
// never a write entry, and a key that is not one never is.
func TestCheckWriteEntry(t *testing.T) {
	for _, c := range []struct {
		kind, parent, pattern string
		ceiling, ok           bool
	}{
		{"repository", "", "group/project", false, true},
		{"repository", "", "group/sub/project", false, true},
		{"repository", "", "group/project", true, true},
		{"repository", "", "group/*", true, true},
		{"repository", "", "group/sub/*", true, true},
		{"repository", "", "group/*", false, false},
		{"repository", "", "group/sub/*", false, false},
		{"org", "", "dev.user@sandbox.example.test", false, true},
		{"org", "", "*@sandbox.example.test", false, false},
		{"org", "", "*@sandbox.example.test", true, false},
		// Inside a parent (D153): one key, "*" only in the ceiling.
		{"project", site, "ABC", false, true},
		{"project", site, "ABC", true, true},
		{"project", site, "*", true, true},
		{"project", site, "*", false, false},
		{"page", site, "12345", false, true},
		{"page", site, "*", true, true},
		{"page", site, "*", false, false},
		{"project", site, "AB*", false, false},
		{"project", site, "AB*", true, false},
		{"project", site, "**", true, false},
		{"project", site, "", true, false},
		{"project", site, "", false, false},
		{"project", site, "-ABC", false, false},
		{"project", site, "AB/C", true, false},
		{"project", site, "..", true, false},
		{"page", site, "123 45", false, false},
		{"page", site, "12345" + string(rune(0x200B)), false, false},
		{"page", site, "12345" + string(rune(0x202E)), true, false},
		{"project", site, "AB" + string(rune(0xFF23)), false, false},
	} {
		err := CheckWriteEntry(c.kind, c.parent, c.pattern, c.ceiling)
		if (err == nil) != c.ok {
			t.Errorf("%s %q in %q, ceiling %t: %v", c.kind, c.pattern, c.parent, c.ceiling, err)
		}
	}
}
