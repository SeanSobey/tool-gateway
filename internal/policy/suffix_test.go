package policy

import (
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// Suffix patterns for sf's org (D150): "*@<domain>" names every username in
// a sandbox's domain. Hostile characters are built from their code points.

const orgDomain = "sandbox.example.test"

var orgSuffix = "*@" + orgDomain

func TestSuffixPatternAccepted(t *testing.T) {
	for _, p := range []string{
		orgSuffix,
		"*@example",
		"*@a",
		"*@1-2.example-test.x9",
		"*@" + strings.Repeat("a", 253),
	} {
		if err := CheckTargetPattern(SuffixKind, p); err != nil {
			t.Errorf("%q refused: %v", p, err)
		}
		if !IsSuffixPattern(SuffixKind, p) {
			t.Errorf("IsSuffixPattern(org, %q) = false", p)
		}
	}
	// The forms of before stay valid for org: an exact username and a prefix.
	for _, p := range []string{"dev.user@" + orgDomain, "dev.user+x@" + orgDomain, "a/*"} {
		if err := CheckTargetPattern(SuffixKind, p); err != nil || IsSuffixPattern(SuffixKind, p) {
			t.Errorf("%q: %v, suffix %t", p, err, IsSuffixPattern(SuffixKind, p))
		}
	}
}

func TestSuffixPatternRefused(t *testing.T) {
	rlo := string(rune(0x202E))  // right-to-left override
	lri := string(rune(0x2066))  // left-to-right isolate
	zwsp := string(rune(0x200B)) // zero-width space
	fullAt := string(rune(0xFF20))
	smallAt := string(rune(0xFE6B))
	for _, p := range []string{
		"*",
		"*@",
		"**@" + orgDomain,
		"*@*",
		"*@*." + orgDomain,
		"*@" + orgDomain + "*",
		"*@sandbox.*.test",
		"user*@" + orgDomain,
		"*user@" + orgDomain,
		"*@@" + orgDomain,
		"*@user@" + orgDomain,
		"*@" + orgDomain + "/*",
		"*@" + orgDomain + "/x",
		"*" + fullAt + orgDomain,
		"*" + smallAt + orgDomain,
		"*@Sandbox.example.test",
		"*@SANDBOX.EXAMPLE.TEST",
		"*@." + orgDomain,
		"*@" + orgDomain + ".",
		"*@-" + orgDomain,
		"*@" + orgDomain + "-",
		"*@sandbox..example.test",
		"*@sandbox example.test",
		"*@ " + orgDomain,
		"*@" + orgDomain + " ",
		" *@" + orgDomain,
		"*@sandbox\texample.test",
		"*@" + orgDomain + "\n",
		"*@sandbox\x00example.test",
		"*@sandbox\x1bexample.test",
		"*@sandbox" + rlo + "example.test",
		"*@" + rlo + orgDomain,
		"*@sandbox" + lri + ".example.test",
		"*@sandbox" + zwsp + ".example.test",
		"*@sandbox_example.test",
		"*@sandbox.example.test%2e",
		"*@sandbox.example.test:443",
		"*@" + strings.Repeat("a", 254),
		"*@sandbox.ex" + string(rune(0x0430)) + "mple.test", // Cyrillic a
	} {
		if err := CheckTargetPattern(SuffixKind, p); err == nil {
			t.Errorf("%q accepted", p)
		}
		if IsSuffixPattern(SuffixKind, p) {
			t.Errorf("IsSuffixPattern(org, %q)", p)
		}
		if MatchTarget(SuffixKind, p, "dev.user@"+orgDomain) {
			t.Errorf("%q matched", p)
		}
	}
}

// TestSuffixOnlyForOrg: every other kind refuses the suffix form when it is
// written, and a stored one (a hand-made row) matches and covers nothing.
func TestSuffixOnlyForOrg(t *testing.T) {
	for _, kind := range []string{"repository", "site", "datasource", "server", "cluster", "project", "environment", "orgs", "Org", "org "} {
		err := CheckTargetPattern(kind, orgSuffix)
		if err == nil {
			t.Errorf("kind %q took a suffix pattern", kind)
			continue
		}
		if kind == "repository" && !strings.Contains(err.Error(), "only target kind org") {
			t.Errorf("kind %q: %v", kind, err)
		}
		if IsSuffixPattern(kind, orgSuffix) || MatchTarget(kind, orgSuffix, "dev.user@"+orgDomain) ||
			TargetPatternCovers(kind, orgSuffix, "dev.user@"+orgDomain) || TargetPatternCovers(kind, orgSuffix, orgSuffix) {
			t.Errorf("kind %q: a suffix pattern matched or covered", kind)
		}
	}
	// The policy.yaml import file checks each pattern under its kind.
	if _, err := Parse("policy.yaml", []byte("schema: tg-policy/v0\nallow:\n  - pack: sf\n    commands: [\"sobject list\"]\n    targets:\n      org: [\"*@"+orgDomain+"\"]\n")); err != nil {
		t.Errorf("policy.yaml with an org suffix: %v", err)
	}
	if _, err := Parse("policy.yaml", []byte("schema: tg-policy/v0\nallow:\n  - pack: glab\n    commands: [\"mr list\"]\n    targets:\n      repository: [\"*@"+orgDomain+"\"]\n")); err == nil {
		t.Error("policy.yaml took a repository suffix")
	}
}

func TestSuffixMatch(t *testing.T) {
	for _, c := range []struct {
		value string
		want  bool
	}{
		{"dev.user@" + orgDomain, true},
		{"dev.user+x@" + orgDomain, true},
		{"Dev.User@" + orgDomain, true},
		{"dev.user@SANDBOX.Example.TEST", true},
		{"a@" + orgDomain, true},
		// The last "@" decides: an "@" inside the local part is part of it.
		{"first@second@" + orgDomain, true},
		{"dev.user@" + orgDomain + "@evil.example.test", false},
		{"dev.user@evil." + orgDomain, false},
		{"dev.user@" + orgDomain + ".evil", false},
		{"dev.user@" + orgDomain + ".", false},
		{"dev.user@x" + orgDomain, false},
		{"dev.user@sandbox.example", false},
		{"dev.user@sandbox-example.test", false},
		{"dev.user." + orgDomain, false},
		{"@" + orgDomain, false},
		{orgDomain, false},
		{"dev.user@", false},
		{"group/dev.user@" + orgDomain, false},
		{"dev.user@" + orgDomain + "/x", false},
		{"dev user@" + orgDomain, false},
		{"dev.user@" + orgDomain + "\n", false},
		{"dev.user" + string(rune(0x202E)) + "@" + orgDomain, false},
		{"dev.user" + string(rune(0xFF20)) + orgDomain, false},
		{"dev.user@sandbox.example.te" + string(rune(0x212A)), false}, // Kelvin sign, folds to k in Unicode
		{"-dev.user@" + orgDomain, false},
		{"", false},
	} {
		if got := MatchTarget(SuffixKind, orgSuffix, c.value); got != c.want {
			t.Errorf("MatchTarget(org, %q, %q) = %t", orgSuffix, c.value, got)
		}
	}
	// An exact entry stays exact and case-sensitive.
	if MatchTarget(SuffixKind, "dev.user@"+orgDomain, "Dev.user@"+orgDomain) || !MatchTarget(SuffixKind, "dev.user@"+orgDomain, "dev.user@"+orgDomain) {
		t.Error("exact org entry")
	}
}

func TestSuffixCovers(t *testing.T) {
	other := "*@other.example.test"
	for _, c := range []struct {
		outer, inner string
		want         bool
	}{
		{orgSuffix, orgSuffix, true},
		{orgSuffix, "dev.user@" + orgDomain, true},
		{orgSuffix, "Dev.User@SANDBOX.example.test", true},
		{orgSuffix, "dev.user@evil." + orgDomain, false},
		{orgSuffix, other, false},
		{other, orgSuffix, false},
		{orgSuffix, "a/*", false},
		{orgSuffix, "dev.user@" + orgDomain + "/*", false},
		{"dev.user@" + orgDomain, orgSuffix, false},
		{"a/*", orgSuffix, false},
		{"dev.user@" + orgDomain, "dev.user@" + orgDomain, true},
		{orgSuffix, "*", false},
		{"*", orgSuffix, false},
		{orgSuffix, "*@", false},
	} {
		if got := TargetPatternCovers(SuffixKind, c.outer, c.inner); got != c.want {
			t.Errorf("TargetPatternCovers(org, %q, %q) = %t, want %t", c.outer, c.inner, got, c.want)
		}
	}
}

func orgEntry(id, pattern string) Entry {
	return Entry{ID: id, SubjectKind: "tenant", Pack: "sf", TargetKind: SuffixKind, Pattern: pattern}
}

func orgReq(org string) *Request {
	r := &Request{TenantID: tenantA, PersonID: personP, Pack: "sf", Command: "sobject list", BackendVersion: "2.126.4", HasTarget: true}
	if org != "" {
		r.Target = &grammar.Target{Kind: SuffixKind, Value: org, Source: "flag:target-org"}
	}
	return r
}

// TestSuffixDecide: a tenant suffix entry lets its domain's usernames
// through and nothing else, under the platform's ceiling: a platform suffix
// entry for the same domain lets them through, one for another domain or an
// exact platform entry for another username does not.
func TestSuffixDecide(t *testing.T) {
	sfAllow := Rule{ID: "R-SF", Effect: "allow", SubjectKind: "tenant", Pack: "sf", Pattern: "*"}
	tenant := set(tenantA, "V-TEN", []Rule{sfAllow}, []Entry{orgEntry("W-SUF", orgSuffix)})
	for _, c := range []struct {
		name     string
		platform []Entry
		org      string
		allow    bool
	}{
		{"no ceiling", nil, "dev.user@" + orgDomain, true},
		{"no ceiling, case", nil, "DEV.USER@Sandbox.Example.Test", true},
		{"no ceiling, sub-domain", nil, "dev.user@evil." + orgDomain, false},
		{"no ceiling, longer", nil, "dev.user@" + orgDomain + ".evil", false},
		{"no ceiling, trailing dot", nil, "dev.user@" + orgDomain + ".", false},
		{"same suffix ceiling", []Entry{orgEntry("W-P", orgSuffix)}, "dev.user@" + orgDomain, true},
		{"other suffix ceiling", []Entry{orgEntry("W-P", "*@other.example.test")}, "dev.user@" + orgDomain, false},
		{"exact ceiling, same user", []Entry{orgEntry("W-P", "dev.user@"+orgDomain)}, "dev.user@" + orgDomain, true},
		{"exact ceiling, other user", []Entry{orgEntry("W-P", "dev.user@"+orgDomain)}, "other.user@" + orgDomain, false},
	} {
		l := Layers{Platform: set("", "V-PLAT", []Rule{sfAllow}, c.platform), Tenant: tenant}
		d := ev.Decide(l, orgReq(c.org))
		if d.Allow != c.allow {
			t.Errorf("%s: %s allow %t (%s), want %t", c.name, c.org, d.Allow, d.Reason, c.allow)
		}
		if d.Allow && d.WhitelistEntryID != "W-SUF" {
			t.Errorf("%s: entry %q", c.name, d.WhitelistEntryID)
		}
	}
	// A suffix entry of another kind (a hand-made row) lets nothing through:
	// policy allows, and the whitelist itself denies.
	bad := set(tenantA, "V-TEN", []Rule{sfAllow}, []Entry{{ID: "W-BAD", SubjectKind: "tenant", Pack: "sf", TargetKind: "repository", Pattern: orgSuffix}})
	r := orgReq("dev.user@" + orgDomain)
	r.Target.Kind = "repository"
	d := ev.Decide(Layers{Platform: set("", "V-PLAT", []Rule{sfAllow}, nil), Tenant: bad}, r)
	if d.Allow || d.Source != SourceWhitelist || !strings.Contains(d.Reason, "the tenant whitelist does not allow sf sobject list on repository dev.user@"+orgDomain) {
		t.Errorf("a repository suffix row: allow %t, source %q, reason %q", d.Allow, d.Source, d.Reason)
	}
	// The same row of kind org lets it through: the denial above is the kind's.
	good := set(tenantA, "V-TEN", []Rule{sfAllow}, []Entry{{ID: "W-GOOD", SubjectKind: "tenant", Pack: "sf", TargetKind: SuffixKind, Pattern: orgSuffix}})
	if d := ev.Decide(Layers{Platform: set("", "V-PLAT", []Rule{sfAllow}, nil), Tenant: good}, orgReq("dev.user@"+orgDomain)); !d.Allow || d.WhitelistEntryID != "W-GOOD" {
		t.Errorf("an org suffix row: allow %t, %s", d.Allow, d.Reason)
	}
}

// TestSuffixScopes: a scope's org patterns narrow by the same rules, and a
// scope's suffix pattern must be inside the session's whitelists
// (WhitelistCovers): a suffix covers the same suffix and its domain's
// usernames; an exact entry never covers a suffix.
func TestSuffixScopes(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	scope := func(pattern string) *storage.Scope {
		return &storage.Scope{ID: "S-1", Commands: []storage.ScopeCommand{{PackID: "sf", Pattern: "*"}},
			Targets: []storage.ScopeTarget{{PackID: "sf", TargetKind: SuffixKind, Pattern: pattern}}, MaxCalls: 10, ExpiresAt: now.Add(time.Hour)}
	}
	for _, c := range []struct {
		pattern, org string
		allow        bool
	}{
		{orgSuffix, "dev.user@" + orgDomain, true},
		{orgSuffix, "Dev.User@SANDBOX.EXAMPLE.TEST", true},
		{orgSuffix, "dev.user@evil." + orgDomain, false},
		{orgSuffix, "dev.user@" + orgDomain + ".evil", false},
		{"dev.user@" + orgDomain, "dev.user@" + orgDomain, true},
		{"dev.user@" + orgDomain, "other.user@" + orgDomain, false},
	} {
		if d := CheckScopes([]*storage.Scope{scope(c.pattern)}, orgReq(c.org), true, now); d.Allow != c.allow {
			t.Errorf("scope %s on %s: allow %t (%s), want %t", c.pattern, c.org, d.Allow, d.Reason, c.allow)
		}
	}

	sfAllow := Rule{ID: "R-SF", Effect: "allow", SubjectKind: "tenant", Pack: "sf", Pattern: "*"}
	in := orgReq("")
	for _, c := range []struct {
		name          string
		platform, ten []Entry
		pattern       string
		covered       bool
	}{
		{"suffix in suffix", nil, []Entry{orgEntry("W", orgSuffix)}, orgSuffix, true},
		{"user in suffix", nil, []Entry{orgEntry("W", orgSuffix)}, "dev.user@" + orgDomain, true},
		{"other user's domain", nil, []Entry{orgEntry("W", orgSuffix)}, "dev.user@other.example.test", false},
		{"suffix in exact", nil, []Entry{orgEntry("W", "dev.user@"+orgDomain)}, orgSuffix, false},
		{"suffix in other suffix", nil, []Entry{orgEntry("W", "*@other.example.test")}, orgSuffix, false},
		{"suffix under an exact ceiling", []Entry{orgEntry("P", "dev.user@"+orgDomain)}, []Entry{orgEntry("W", orgSuffix)}, orgSuffix, false},
		{"suffix under the same ceiling", []Entry{orgEntry("P", orgSuffix)}, []Entry{orgEntry("W", orgSuffix)}, orgSuffix, true},
		{"user under a suffix ceiling", []Entry{orgEntry("P", orgSuffix)}, []Entry{orgEntry("W", orgSuffix)}, "dev.user@" + orgDomain, true},
	} {
		l := Layers{Platform: set("", "V-PLAT", []Rule{sfAllow}, c.platform), Tenant: set(tenantA, "V-TEN", []Rule{sfAllow}, c.ten)}
		why := WhitelistCovers(l, in, SuffixKind, c.pattern)
		if (why == "") != c.covered {
			t.Errorf("%s: covered %t (%s), want %t", c.name, why == "", why, c.covered)
		}
	}
}
