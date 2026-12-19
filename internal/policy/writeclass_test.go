package policy

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/packfixture"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// The rules of the write class (D146, D144): an allow rule
// matches a write only when its pattern is the command exactly, every layer
// must allow, a deny still matches by pattern, and an allow with no
// environment list does not match a write in a production environment.

// writeLayers builds platform and tenant layers with the given rules (a
// profile's rules carry the profile subject), write entries for group/proj
// at the platform, the tenant and the profile bug, and read entries too.
func writeLayers(platform, tenant []Rule) Layers {
	entries := []Entry{
		accessEntry("W-TW", "tenant", tenantA, "group/proj", storage.AccessWrite),
		accessEntry("W-TR", "tenant", tenantA, "group/proj", storage.AccessRead),
		accessEntry("W-BW", "profile", profBug, "group/proj", storage.AccessWrite),
		accessEntry("W-BR", "profile", profBug, "group/proj", storage.AccessRead),
	}
	return Layers{
		Platform: set("", "V-PLAT", platform, []Entry{accessEntry("W-PW", "tenant", "", "group/*", storage.AccessWrite)}),
		Tenant:   set(tenantA, "V-TEN", tenant, entries),
	}
}

func ruleFor(id, effect, subject, subjectID, pattern string, envs []string) Rule {
	return Rule{ID: id, Effect: effect, SubjectKind: subject, SubjectID: subjectID, Pack: "glab", Pattern: pattern, Environments: envs}
}

// TestWriteNeedsExactAllowAtEveryLayer: "*", "mr *", or an exact allow at
// only one layer denies a write (121 at the core); an exact allow at every
// layer allows it; "deny *" beats an exact allow; and AllowsCommand (help
// and the catalog) says the same as Decide.
func TestWriteNeedsExactAllowAtEveryLayer(t *testing.T) {
	exact := func(id, subject, subjectID string) Rule {
		return ruleFor(id, "allow", subject, subjectID, "mr create", nil)
	}
	star := func(id, pattern, subject, subjectID string) Rule {
		return ruleFor(id, "allow", subject, subjectID, pattern, nil)
	}
	for _, c := range []struct {
		name             string
		platform, tenant []Rule
		profile          bool
		allow            bool
		reason           string
	}{
		{"star everywhere", []Rule{star("R-P", "*", "tenant", "")}, []Rule{star("R-T", "*", "tenant", "")}, false, false, "platform policy does not allow"},
		{"mr star everywhere", []Rule{star("R-P", "mr *", "tenant", "")}, []Rule{star("R-T", "mr *", "tenant", "")}, false, false, "platform policy does not allow"},
		{"exact at the platform only", []Rule{exact("R-P", "tenant", "")}, []Rule{star("R-T", "*", "tenant", "")}, false, false, "tenant policy does not allow"},
		{"exact at the tenant only", []Rule{star("R-P", "*", "tenant", "")}, []Rule{exact("R-T", "tenant", "")}, false, false, "platform policy does not allow"},
		{"exact at both", []Rule{exact("R-P", "tenant", "")}, []Rule{exact("R-T", "tenant", "")}, false, true, ""},
		{"exact for the person at the tenant", []Rule{exact("R-P", "tenant", "")}, []Rule{exact("R-T", "person", personP)}, false, true, ""},
		{"exact for another tenant at the platform", []Rule{exact("R-P", "tenant", tenantB)}, []Rule{exact("R-T", "tenant", "")}, false, false, "platform policy does not allow"},
		{"exact at both, a profile with a star", []Rule{exact("R-P", "tenant", "")}, []Rule{exact("R-T", "tenant", ""), star("R-B", "*", "profile", profBug)}, true, false, "profile bug policy does not allow"},
		{"exact at every layer with a profile", []Rule{exact("R-P", "tenant", "")}, []Rule{exact("R-T", "tenant", ""), exact("R-B", "profile", profBug)}, true, true, ""},
		{"deny star beats exact at the platform", []Rule{exact("R-P", "tenant", ""), ruleFor("R-D", "deny", "tenant", "", "*", nil)}, []Rule{exact("R-T", "tenant", "")}, false, false, "platform policy denies glab mr create (rule R-D)"},
		{"deny mr star beats exact at the tenant", []Rule{exact("R-P", "tenant", "")}, []Rule{ruleFor("R-D", "deny", "tenant", "", "mr *", nil), exact("R-T", "tenant", "")}, false, false, "tenant policy denies glab mr create (rule R-D)"},
		{"a longer command is not the command", []Rule{exact("R-P", "tenant", "")}, []Rule{star("R-T", "mr create extra", "tenant", "")}, false, false, "tenant policy does not allow"},
	} {
		l := writeLayers(c.platform, c.tenant)
		r := opReq(OperationWrite, "group/proj", c.profile)
		d := ev.Decide(l, r)
		if d.Allow != c.allow || (!c.allow && (d.Source != SourcePolicy || !strings.Contains(d.Reason, c.reason))) {
			t.Errorf("%s: %+v", c.name, d)
		}
		if got := ev.AllowsCommand(l, r); got != c.allow {
			t.Errorf("%s: AllowsCommand %t, Decide %t", c.name, got, c.allow)
		}
		// The same rules allow the read mr list wherever "*" or "mr *"
		// stands at every layer: a read is matched by pattern as before.
		rr := opReq(OperationRead, "group/proj", c.profile)
		if strings.HasPrefix(c.name, "star everywhere") || strings.HasPrefix(c.name, "mr star everywhere") {
			if d := ev.Decide(l, rr); !d.Allow {
				t.Errorf("%s: the read mr list: %+v", c.name, d)
			}
		}
	}
}

// TestWriteProductionNeedsListedRule (D144): an allow rule with no
// environment list does not match a write in an environment marked
// production; one whose list names it does; reads, and writes outside
// production, are unchanged.
func TestWriteProductionNeedsListedRule(t *testing.T) {
	unlisted := []Rule{ruleFor("R-P", "allow", "tenant", "", "mr create", nil)}
	listed := []Rule{ruleFor("R-P", "allow", "tenant", "", "mr create", []string{envProd})}
	tenantUnlisted := []Rule{ruleFor("R-T", "allow", "tenant", "", "mr create", nil), ruleFor("R-TR", "allow", "tenant", "", "*", nil)}
	tenantListed := []Rule{ruleFor("R-T", "allow", "tenant", "", "mr create", []string{envProd}), ruleFor("R-TR", "allow", "tenant", "", "*", nil)}
	for _, c := range []struct {
		name             string
		platform, tenant []Rule
		op               string
		env              string
		production       bool
		allow            bool
		reason           string
	}{
		{"production, unlisted everywhere", unlisted, tenantUnlisted, OperationWrite, envProd, true, false, "platform policy does not allow"},
		{"production, listed at the platform only", listed, tenantUnlisted, OperationWrite, envProd, true, false, "tenant policy does not allow"},
		{"production, listed everywhere", listed, tenantListed, OperationWrite, envProd, true, true, ""},
		{"not production, unlisted", unlisted, tenantUnlisted, OperationWrite, envUAT, false, true, ""},
		{"no environment, unlisted", unlisted, tenantUnlisted, OperationWrite, "", false, true, ""},
		{"production, a read under unlisted rules", []Rule{ruleFor("R-P", "allow", "tenant", "", "*", nil)}, tenantUnlisted, OperationRead, envProd, true, true, ""},
	} {
		l := writeLayers(c.platform, c.tenant)
		r := opReq(c.op, "group/proj", false)
		r.EnvironmentID, r.EnvironmentProduction = c.env, c.production
		d := ev.Decide(l, r)
		if d.Allow != c.allow || (!c.allow && !strings.Contains(d.Reason, c.reason)) {
			t.Errorf("%s: %+v", c.name, d)
		}
		if got := ev.AllowsCommand(l, r); got != c.allow {
			t.Errorf("%s: AllowsCommand %t, Decide %t", c.name, got, c.allow)
		}
	}
}

// TestWriteEntryNotExactFailsClosed: a tenant's or a profile's write entry
// that is not one exact target (group/*, a suffix pattern), which the admin
// API never writes (D149), lets no write through: it counts as an entry of
// its layer and matches nothing. The platform's own group/* ceiling works.
// A read entry of the same shape still lets a read through.
func TestWriteEntryNotExactFailsClosed(t *testing.T) {
	rules := []Rule{ruleFor("R", "allow", "tenant", "", "mr create", nil), ruleFor("R-R", "allow", "tenant", "", "mr list", nil)}
	platformCeiling := []Entry{accessEntry("W-PW", "tenant", "", "group/*", storage.AccessWrite), accessEntry("W-PR", "tenant", "", "group/*", storage.AccessRead)}
	for _, c := range []struct {
		name    string
		tenant  []Entry
		profile bool
		allow   bool
	}{
		{"tenant exact", []Entry{accessEntry("W-T", "tenant", tenantA, "group/proj", storage.AccessWrite)}, false, true},
		{"tenant group star", []Entry{accessEntry("W-T", "tenant", tenantA, "group/*", storage.AccessWrite)}, false, false},
		{"tenant group star beside nothing else matching", []Entry{accessEntry("W-T", "tenant", tenantA, "group/*", storage.AccessWrite), accessEntry("W-X", "tenant", tenantA, "other/proj", storage.AccessWrite)}, false, false},
		{"profile group star", []Entry{accessEntry("W-T", "tenant", tenantA, "group/proj", storage.AccessWrite), accessEntry("W-B", "profile", profBug, "group/*", storage.AccessWrite)}, true, false},
		{"profile exact", []Entry{accessEntry("W-T", "tenant", tenantA, "group/proj", storage.AccessWrite), accessEntry("W-B", "profile", profBug, "group/proj", storage.AccessWrite)}, true, true},
	} {
		l := Layers{
			Platform: set("", "V-PLAT", rules, platformCeiling),
			Tenant:   set(tenantA, "V-TEN", append(append([]Rule{}, rules...), ruleFor("R-B", "allow", "profile", profBug, "mr create", nil), ruleFor("R-BR", "allow", "profile", profBug, "mr list", nil)), c.tenant),
		}
		d := ev.Decide(l, opReq(OperationWrite, "group/proj", c.profile))
		if d.Allow != c.allow || (!c.allow && d.Source != SourceWhitelist) {
			t.Errorf("%s: %+v", c.name, d)
		}
		if why := WhitelistCovers(l, opReq(OperationWrite, "group/proj", c.profile), "repository", "group/proj"); (why == "") != c.allow {
			t.Errorf("%s: WhitelistCovers %q", c.name, why)
		}
	}
	// A platform write entry that is a ceiling for a platform profile is a
	// profile entry: exact only.
	l := Layers{
		Platform: set("", "V-PLAT", []Rule{ruleFor("R", "allow", "tenant", "", "mr create", nil), ruleFor("R-B", "allow", "profile", "PR-PLAT", "mr create", nil)},
			[]Entry{accessEntry("W-PW", "tenant", "", "group/*", storage.AccessWrite), accessEntry("W-PB", "profile", "PR-PLAT", "group/*", storage.AccessWrite)}),
		Tenant: set(tenantA, "V-TEN", []Rule{ruleFor("R-T", "allow", "tenant", "", "mr create", nil)}, []Entry{accessEntry("W-T", "tenant", tenantA, "group/proj", storage.AccessWrite)}),
	}
	r := opReq(OperationWrite, "group/proj", false)
	r.Profile = &Profile{ID: "PR-PLAT", Name: "plat"}
	if d := ev.Decide(l, r); d.Allow || d.Source != SourceWhitelist || !strings.Contains(d.Reason, "profile plat whitelist") {
		t.Errorf("a platform profile's group/* write entry: %+v", d)
	}
	// At the platform layer the ceiling exception is for entries whose
	// subject is a tenant: one for a person must be exact too. With only
	// such an entry at the platform, a group/* one denies and an exact one
	// lets the write through.
	for _, c := range []struct {
		pattern string
		allow   bool
	}{{"group/*", false}, {"group/proj", true}} {
		l := Layers{
			Platform: set("", "V-PLAT", []Rule{ruleFor("R", "allow", "tenant", "", "mr create", nil)},
				[]Entry{accessEntry("W-PP", "person", personP, c.pattern, storage.AccessWrite)}),
			Tenant: set(tenantA, "V-TEN", []Rule{ruleFor("R-T", "allow", "tenant", "", "mr create", nil)}, []Entry{accessEntry("W-T", "tenant", tenantA, "group/proj", storage.AccessWrite)}),
		}
		if d := ev.Decide(l, opReq(OperationWrite, "group/proj", false)); d.Allow != c.allow || (!c.allow && d.Source != SourceWhitelist) {
			t.Errorf("a platform write entry %s for one person: %+v", c.pattern, d)
		}
	}
	// Read entries of the same shapes still let reads through.
	l = Layers{
		Platform: set("", "V-PLAT", rules, nil),
		Tenant:   set(tenantA, "V-TEN", rules, []Entry{accessEntry("W-T", "tenant", tenantA, "group/*", storage.AccessRead)}),
	}
	if d := ev.Decide(l, opReq(OperationRead, "group/proj", false)); !d.Allow {
		t.Errorf("a read on a group/* read entry: %+v", d)
	}
}

// TestMatchRule: the matcher Decide, AllowsCommand and CeilingAllows share.
// TestWildcardConstraintsSkipWrites (D146): an allow rule's
// argument constraints are checked against the commands the rule can
// match, so a wildcard over mr commands that constrains --output (a flag
// mr create does not have) stays valid beside mr create, as the rule never
// matches the write; a wildcard that also covers a read without the flag is
// refused; a constraint on mr create itself is still checked against it,
// and two rules' fills conflict on the write only when both name it
// exactly. On the wr fixture, its mr list given --output and --per-page as
// glab's has, and a read repo view with neither: glab's own mr reads no
// longer share a flag but --repo since mr diff (GitLab reads, D156), so the
// shipped pack cannot show the first case.
func TestWildcardConstraintsSkipWrites(t *testing.T) {
	grammar := packfixture.WritesGrammarYAML
	for _, e := range [][2]string{
		{"      - {long: --repo, short: -R, type: string, format: project-path, target: repository}\n  - path: mr create\n",
			"      - {long: --repo, short: -R, type: string, format: project-path, target: repository}\n" +
				"      - {long: --output, short: -F, type: enum, values: [text, json]}\n" +
				"      - {long: --per-page, short: -P, type: int, min: 1, max: 100}\n" +
				"  - path: repo view\n    summary: Show a repository.\n    operation: read\n    risk: low\n" +
				"    target: {required: true, from: [flag:repo, hint:git_remote]}\n    flags:\n" +
				"      - {long: --repo, short: -R, type: string, format: project-path, target: repository}\n  - path: mr create\n"},
	} {
		var ok bool
		if grammar, ok = packfixture.Replace(grammar, e[0], e[1]); !ok {
			t.Fatalf("the wr fixture grammar has no %q", e[0])
		}
	}
	dir, err := packfixture.WriteWrites(t.TempDir(), map[string]string{"grammar.yaml": grammar})
	if err != nil {
		t.Fatal(err)
	}
	pk, err := pack.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateConstraints(json.RawMessage(`{"flags": {"--output": {"fixed": "json"}, "--per-page": {"max": 20}}}`), pk, "mr *"); err != nil {
		t.Errorf("mr * with --output: %v", err)
	}
	if _, err := ValidateConstraints(json.RawMessage(`{"flags": {"--output": {"fixed": "json"}}}`), pk, "*"); err == nil ||
		!strings.Contains(err.Error(), "--output is not a flag of wr repo view") {
		t.Errorf("* with --output, though repo view's flags are checked too: %v", err)
	}
	if _, err := ValidateConstraints(json.RawMessage(`{"flags": {"--label": {"values": ["bug"]}}}`), pk, "mr create"); err != nil {
		t.Errorf("mr create with --label: %v", err)
	}
	if _, err := ValidateConstraints(json.RawMessage(`{"flags": {"--output": {"fixed": "json"}}}`), pk, "mr create"); err == nil ||
		!strings.Contains(err.Error(), "--output is not a flag of wr mr create") {
		t.Errorf("mr create with --output: %v", err)
	}
	fill := func(v string) json.RawMessage {
		return json.RawMessage(`{"flags": {"--repo": {"values": ["group/a", "group/b"], "absent": {"fill": "` + v + `"}}}}`)
	}
	if got := ConflictingFills(pk, "mr create", fill("group/a"), "mr *", fill("group/b")); got != "" {
		t.Errorf("mr create and mr * share no command, yet conflict on %s", got)
	}
	if got := ConflictingFills(pk, "mr create", fill("group/a"), "mr create", fill("group/b")); got != "--repo" {
		t.Errorf("two exact rules: %q", got)
	}
}

func TestMatchRule(t *testing.T) {
	for _, c := range []struct {
		effect, pattern, path, op string
		want                      bool
	}{
		{"allow", "*", "mr list", OperationRead, true},
		{"allow", "*", "mr list", "", true},
		{"allow", "mr *", "mr list", OperationRead, true},
		{"allow", "*", "mr create", OperationWrite, false},
		{"allow", "mr *", "mr create", OperationWrite, false},
		{"allow", "mr create", "mr create", OperationWrite, true},
		{"allow", "mr create", "mr create", "execute", true},
		{"allow", "*", "mr create", "execute", false},
		{"allow", "mr create", "", OperationWrite, false},
		{"deny", "*", "mr create", OperationWrite, true},
		{"deny", "mr *", "mr create", OperationWrite, true},
		{"deny", "mr list", "mr create", OperationWrite, false},
	} {
		if got := MatchRule(c.effect, c.pattern, c.path, c.op); got != c.want {
			t.Errorf("%s %q on %q (%s): %t", c.effect, c.pattern, c.path, c.op, got)
		}
	}
}
