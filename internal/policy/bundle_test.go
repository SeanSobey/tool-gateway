package policy

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// Tests of the team policy bundle format (D77 and D79).

// goldenBundleText is goldenBundle as MarshalBundle writes it. Changing the
// form changes every exported bundle's hash: do it deliberately.
const goldenBundleText = `schema: tg-team-policy/v1
name: platform-team
version: 3
note: narrow mr reads to dev
packs:
  fake: sha256:ffff
  glab: sha256:0123abcd
environments:
  - id: e7k2q9m4xa
    label: dev
    production: false
    description: Development
  - id: s1t0000000
    label: sit
    production: false
  - id: pr0dpr0d00
    label: Production
    production: true
profiles:
  - name: bug-analysis
    description: Reads for bug analysis
    status: active
  - name: old
    status: disabled
rules:
  - effect: allow
    subject:
      kind: tenant
    pack: glab
    command: mr *
  - effect: allow
    subject:
      kind: profile
      name: bug-analysis
    pack: glab
    command: mr list
    environment:
      id: e7k2q9m4xa
      label: dev
    version_range: '>=1.0.0 <2.0.0'
    constraints:
      flags:
        --output:
          fixed: json
        --per-page:
          absent:
            fill: "20"
          max: 20
    limits:
      concurrency: 2
      rate:
        calls: 30
        window_seconds: 60
  - effect: deny
    subject:
      kind: tenant
    pack: glab
    command: '*'
    environment:
      id: pr0dpr0d00
      label: Production
whitelist:
  - subject:
      kind: tenant
    pack: glab
    target_kind: repository
    pattern: group/*
  - subject:
      kind: profile
      name: bug-analysis
    pack: twg
    target_kind: jira-project
    pattern: ABC
    environment:
      id: e7k2q9m4xa
      label: dev
    parent_target: site.example.test
commands:
  enabled:
    - pack: glab
      path: mr list
    - pack: glab
      path: mr view
connections_wanted:
  - name: glab-main
    pack: glab
    note: the team's GitLab
  - name: twg-dev
    pack: twg
    environment:
      id: e7k2q9m4xa
      label: dev
`

func goldenBundle() *Bundle {
	dev := &BundleEnvRef{ID: "e7k2q9m4xa", Label: "dev"}
	return &Bundle{
		Schema: BundleSchema, Name: "platform-team", Version: 3, Note: "narrow mr reads to dev",
		Packs: map[string]string{"glab": "sha256:0123abcd", "fake": "sha256:ffff"},
		// sit is named by nothing: an export lists every active environment.
		Environments: []BundleEnvironment{{ID: "e7k2q9m4xa", Label: "dev", Description: "Development"}, {ID: "s1t0000000", Label: "sit"},
			{ID: "pr0dpr0d00", Label: "Production", Production: true}},
		Profiles: []BundleProfile{{Name: "bug-analysis", Description: "Reads for bug analysis", Status: "active"}, {Name: "old", Status: "disabled"}},
		Rules: []BundleRule{
			{Effect: "allow", Subject: BundleSubject{Kind: "tenant"}, Pack: "glab", Command: "mr *"},
			{Effect: "allow", Subject: BundleSubject{Kind: "profile", Name: "bug-analysis"}, Pack: "glab", Command: "mr list", Environment: dev, VersionRange: ">=1.0.0 <2.0.0",
				Constraints: map[string]any{"flags": map[string]any{"--per-page": map[string]any{"max": int64(20), "absent": map[string]any{"fill": "20"}}, "--output": map[string]any{"fixed": "json"}}},
				Limits:      map[string]any{"rate": map[string]any{"calls": int64(30), "window_seconds": int64(60)}, "concurrency": int64(2)}},
			{Effect: "deny", Subject: BundleSubject{Kind: "tenant"}, Pack: "glab", Command: "*", Environment: &BundleEnvRef{ID: "pr0dpr0d00", Label: "Production"}},
		},
		Whitelist: []BundleEntry{{Subject: BundleSubject{Kind: "tenant"}, Pack: "glab", TargetKind: "repository", Pattern: "group/*"},
			{Subject: BundleSubject{Kind: "profile", Name: "bug-analysis"}, Pack: "twg", TargetKind: "jira-project", Pattern: "ABC", ParentTarget: "site.example.test", Environment: dev}},
		Commands:          BundleCommands{Enabled: []BundleCommand{{Pack: "glab", Path: "mr list"}, {Pack: "glab", Path: "mr view"}}},
		ConnectionsWanted: []BundleConnection{{Name: "glab-main", Pack: "glab", Note: "the team's GitLab"}, {Name: "twg-dev", Pack: "twg", Environment: dev}},
	}
}

// TestBundleGoldenRoundTrip: the same bundle gives the same text, and the
// text read back gives the same text and hash again.
func TestBundleGoldenRoundTrip(t *testing.T) {
	text, err := MarshalBundle(goldenBundle())
	if err != nil {
		t.Fatal(err)
	}
	if string(text) != goldenBundleText {
		t.Fatalf("marshalled form changed:\n%s", text)
	}
	b, err := ParseBundle(text)
	if err != nil {
		t.Fatal(err)
	}
	again, err := MarshalBundle(b)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != goldenBundleText {
		t.Fatalf("marshal(parse(text)) differs:\n%s", again)
	}
	// A file checked out with CRLF line endings reads the same.
	crlf, err := ParseBundle([]byte(strings.ReplaceAll(goldenBundleText, "\n", "\r\n")))
	if err != nil {
		t.Fatalf("CRLF text: %v", err)
	}
	if out, _ := MarshalBundle(crlf); string(out) != goldenBundleText {
		t.Errorf("CRLF text reads differently:\n%s", out)
	}
	if BundleHash(text) != BundleHash(again) {
		t.Error("the hash changed across parse and marshal")
	}
	if !regexp.MustCompile(`^sha256:[0-9a-f]{64}$`).MatchString(BundleHash(text)) {
		t.Errorf("hash form: %s", BundleHash(text))
	}
	if BundleHash(text) == BundleHash(append([]byte(nil), append(text, ' ')...)) {
		t.Error("a changed text kept its hash")
	}
	// The hash is over the text with CRLF line endings written as LF: a
	// CRLF checkout of the same file has the same hash; nothing else does.
	crlfText := []byte(strings.ReplaceAll(goldenBundleText, "\n", "\r\n"))
	if BundleHash(crlfText) != BundleHash(text) {
		t.Error("a CRLF copy has another hash")
	}
	mixed := []byte(strings.Replace(goldenBundleText, "\n", "\r\n", 3))
	if BundleHash(mixed) != BundleHash(text) {
		t.Error("a copy with some CRLF line endings has another hash")
	}
	for name, other := range map[string]string{
		"a space before a CRLF": strings.Replace(string(crlfText), "\r\n", " \r\n", 1),
		"a lone CR":             strings.Replace(goldenBundleText, "\n", "\r", 1),
		"a doubled line end":    strings.Replace(string(crlfText), "\r\n", "\r\n\r\n", 1),
		"CR before CRLF":        strings.Replace(string(crlfText), "\r\n", "\r\r\n", 1),
	} {
		if BundleHash([]byte(other)) == BundleHash(text) {
			t.Errorf("%s keeps the hash", name)
		}
	}
	// The limits a bundle holds are what the admin API stores.
	lim, err := BundleObjectJSON(b.Rules[1].Limits)
	if err != nil {
		t.Fatal(err)
	}
	norm, err := ValidateLimits(lim)
	if err != nil || string(norm) != `{"rate":{"calls":30,"window_seconds":60},"concurrency":2}` {
		t.Errorf("limits: %s %v", norm, err)
	}
	// And a stored rule's JSON comes back as it went in.
	obj, err := BundleObject(norm)
	if err != nil {
		t.Fatal(err)
	}
	back, _ := BundleObjectJSON(obj)
	if n2, err := ValidateLimits(back); err != nil || string(n2) != string(norm) {
		t.Errorf("stored limits round trip: %s %v", n2, err)
	}
	if o, err := BundleObject(json.RawMessage(`{}`)); err != nil || o != nil {
		t.Errorf("empty object: %v %v", o, err)
	}
}

// TestBundleRefused checks every refusal of the format.
func TestBundleRefused(t *testing.T) {
	head := "schema: tg-team-policy/v1\nname: team\nversion: 1\n"
	manyRules := func(n int) string {
		var sb strings.Builder
		sb.WriteString(head + "rules:\n")
		for i := 0; i < n; i++ {
			fmt.Fprintf(&sb, "  - {effect: allow, subject: {kind: tenant}, pack: glab, command: \"mr c%d\"}\n", i)
		}
		return sb.String()
	}
	envs := "environments:\n  - {id: e7k2q9m4xa, label: dev}\n  - {id: p0rd5x8m2k, label: prod, production: true}\n"
	manyEnvs := func(n int) string {
		var sb strings.Builder
		sb.WriteString(head + "environments:\n")
		for i := 0; i < n; i++ {
			fmt.Fprintf(&sb, "  - {id: env%07d, label: e%d}\n", i, i)
		}
		return sb.String()
	}
	deep := head + "rules:\n  - effect: allow\n    subject: {kind: tenant}\n    pack: glab\n    command: mr list\n    constraints:\n" +
		strings.Repeat("      ", 0) + "      a: " + strings.Repeat("[", 20) + strings.Repeat("]", 20) + "\n"
	cases := []struct {
		name, text, want string
	}{
		{"empty", "", "empty"},
		{"unknown field", head + "owner: someone\n", "unknown field"},
		{"a host on a connection", head + "connections_wanted:\n  - {name: glab-main, pack: glab, host: gitlab.example.test}\n", "unknown field"},
		{"an upstream_url on a connection", head + "connections_wanted:\n  - {name: glab-main, pack: glab, upstream_url: https://gitlab.example.test}\n", "unknown field"},
		{"a secret on a profile", head + "profiles:\n  - {name: p, secret: x}\n", "unknown field"},
		{"a tenant named", head + "tenant: other-team\n", "unknown field"},
		{"a rule id", head + "rules:\n  - {id: r1, effect: allow, subject: {kind: tenant}, pack: glab, command: mr list}\n", "unknown field"},
		{"duplicate key", head + "name: other\n", "already defined"},
		{"second document", head + "---\n" + head, "more than one YAML document"},
		{"alias", head + "profiles:\n  - &p {name: p}\n  - *p\n", "anchors and aliases"},
		{"anchor only", head + "note: &n hello\n", "anchors and aliases"},
		{"alias bomb", head + "a: &a [x, x]\nb: &b [*a, *a]\nc: [*b, *b]\n", "anchors and aliases"},
		{"merge key", head + "commands:\n  <<: {enabled: []}\n", "merge keys"},
		{"explicit tag", head + "note: !!str hello\n", "explicit YAML tags"},
		{"custom tag", head + "note: !evil hello\n", "explicit YAML tags"},
		{"oversized", head + "note: " + strings.Repeat("a", MaxBundleBytes) + "\n", "a bundle is at most"},
		{"too deep", deep, "nested deeper"},
		{"too many rules", manyRules(MaxBundleRules + 1), "at most 1000"},
		{"wrong schema", "schema: tg-policy/v0\nname: team\nversion: 1\n", "schema"},
		{"no version", "schema: tg-team-policy/v1\nname: team\n", "version"},
		{"negative version", "schema: tg-team-policy/v1\nname: team\nversion: -1\n", "version"},
		{"upper-case name", "schema: tg-team-policy/v1\nname: Platform Team\nversion: 1\n", "name"},
		{"name with ../", "schema: tg-team-policy/v1\nname: ../etc\nversion: 1\n", "name"},
		{"name with a slash", "schema: tg-team-policy/v1\nname: a/b\nversion: 1\n", "name"},
		{"long name", "schema: tg-team-policy/v1\nname: " + strings.Repeat("a", 65) + "\nversion: 1\n", "name"},
		{"profile ../", head + "profiles:\n  - {name: ../p}\n", "profiles[0].name"},
		{"profile twice", head + "profiles:\n  - {name: p}\n  - {name: p}\n", "listed twice"},
		{"profile status", head + "profiles:\n  - {name: p, status: deleted}\n", "status"},
		{"connection ../", head + "connections_wanted:\n  - {name: ../c, pack: glab}\n", "connections_wanted[0].name"},
		{"environment by name only", head + "rules:\n  - {effect: allow, subject: {kind: tenant}, pack: glab, command: mr list, environment: dev}\n", "environment"},
		{"environment ../", head + envs + "rules:\n  - {effect: allow, subject: {kind: tenant}, pack: glab, command: mr list, environment: {id: ../dev, label: dev}}\n", "not one of the bundle's environments"},
		{"environment id not listed", head + envs + "rules:\n  - {effect: allow, subject: {kind: tenant}, pack: glab, command: mr list, environment: {id: zzzzzzzzzz, label: dev}}\n", "rules[0].environment.id: \"zzzzzzzzzz\" is not one of the bundle's environments"},
		{"environment label spoofed", head + envs + "rules:\n  - {effect: allow, subject: {kind: tenant}, pack: glab, command: mr list, environment: {id: p0rd5x8m2k, label: dev}}\n", "rules[0].environment.label: \"dev\" is not the label the bundle's environments give p0rd5x8m2k (\"prod\")"},
		{"environment label in another case", head + envs + "whitelist:\n  - {subject: {kind: tenant}, pack: twg, target_kind: jira-project, pattern: A, environment: {id: e7k2q9m4xa, label: DEV}}\n", "whitelist[0].environment.label"},
		{"connection environment spoofed", head + envs + "connections_wanted:\n  - {name: c, pack: twg, environment: {id: e7k2q9m4xa, label: prod}}\n", "connections_wanted[0].environment.label"},
		{"environment ref without a label", head + envs + "rules:\n  - {effect: allow, subject: {kind: tenant}, pack: glab, command: mr list, environment: {id: e7k2q9m4xa}}\n", "not the label"},
		{"environment ref with a host", head + envs + "rules:\n  - {effect: allow, subject: {kind: tenant}, pack: glab, command: mr list, environment: {id: e7k2q9m4xa, label: dev, host: x.example.test}}\n", "unknown field"},
		{"environment with a host", head + "environments:\n  - {id: e7k2q9m4xa, label: dev, host: x.example.test}\n", "unknown field"},
		{"environment id ../", head + "environments:\n  - {id: ../dev, label: dev}\n", "environments[0].id: \"../dev\" is not an environment id"},
		{"environment id upper case", head + "environments:\n  - {id: E7K2Q9M4XA, label: dev}\n", "is not an environment id"},
		{"environment id too short", head + "environments:\n  - {id: e7k2q9m4x, label: dev}\n", "is not an environment id"},
		{"environment id with a star", head + "environments:\n  - {id: \"*\", label: dev}\n", "is not an environment id"},
		{"environment listed twice", head + "environments:\n  - {id: e7k2q9m4xa, label: dev}\n  - {id: e7k2q9m4xa, label: dev2}\n", "listed twice"},
		{"environment labels the same but for case", head + "environments:\n  - {id: e7k2q9m4xa, label: UAT}\n  - {id: u4t0000000, label: uat}\n", "labels are unique"},
		{"environment without a label", head + "environments:\n  - {id: e7k2q9m4xa}\n", "environments[0].label: a label is 1 to 64 characters"},
		{"environment label 65 characters", head + "environments:\n  - {id: e7k2q9m4xa, label: " + strings.Repeat("a", 65) + "}\n", "at most 64 characters"},
		{"environment label with spaces at its ends", head + "environments:\n  - {id: e7k2q9m4xa, label: \" dev\"}\n", "spaces at its ends"},
		{"environment label with a control character", head + "environments:\n  - {id: e7k2q9m4xa, label: \"de\\tv\"}\n", "control character"},
		{"environment label with bidi", head + "environments:\n  - {id: e7k2q9m4xa, label: \"d\u202eev\"}\n", "bidirectional"},
		{"environment label that does not print", head + "environments:\n  - {id: e7k2q9m4xa, label: \"de\u200bv\"}\n", "invisible format character U+200B"}, // D151: refused as Cf by checkRawText
		{"environment description over 200 bytes", head + "environments:\n  - {id: e7k2q9m4xa, label: dev, description: " + strings.Repeat("a", 201) + "}\n", "at most 200 bytes"},
		{"environment production not a flag", head + "environments:\n  - {id: e7k2q9m4xa, label: dev, production: maybe}\n", "production"},
		{"too many environments", manyEnvs(MaxBundleEnvironments + 1), "at most 100"},
		{"an id from before short ids", head + "environments:\n  - {id: 01HZX0000000000000000000AB, label: dev}\n", "environments[0].id: \"01HZX0000000000000000000AB\" is an environment id from before short ids (D85), which cores no longer use: re-export from an upgraded core"},
		{"a label that is an id", head + "environments:\n  - {id: e7k2q9m4xa, label: dev}\n  - {id: p0rd5x8m2k, label: E7K2Q9M4XA}\n", "environments[1].label: \"E7K2Q9M4XA\" is the id of environments[0]"},
		{"a label that is its own id", head + "environments:\n  - {id: e7k2q9m4xa, label: e7k2q9m4xa}\n", "is the id of environments[0]"},
		{"command path ../", head + "commands:\n  enabled:\n    - {pack: glab, path: ../mr}\n", "command path"},
		{"pack id ../", head + "commands:\n  enabled:\n    - {pack: ../glab, path: mr list}\n", "pack id"},
		{"command twice", head + "commands:\n  enabled:\n    - {pack: glab, path: mr list}\n    - {pack: glab, path: mr list}\n", "listed twice"},
		{"bidi in the note", head + "note: \"safe \u202eevil\"\n", "bidirectional"},
		{"bidi isolate in a description", head + "profiles:\n  - {name: p, description: \"a\u2066b\"}\n", "bidirectional"},
		{"control character", head + "note: \"a\\tb\"\n", "control character"},
		{"escape character", head + "note: \"a\\x1b[31mred\"\n", "control character"},
		{"multi-line note", head + "note: |\n  one\n  two\n", "control character"},
		{"line separator", head + "note: \"a\u2028b\"\n", "line separator"},
		{"control in a key", head + "\"no\\tte\": x\n", "control character"},
		{"long note", head + "note: " + strings.Repeat("a", MaxBundleText+1) + "\n", "longer than"},
		{"description over the profile route's byte cap", head + "profiles:\n  - {name: p, description: \"" + strings.Repeat("é", MaxBundleText/2+1) + "\"}\n", "longer than 500 bytes"},
		// Comments are text a reviewer reads: YAML breaks a line at a lone
		// CR, NEL, LS and PS, so a comment holding one hides YAML that is
		// read (the reviewer's case: a disabled rule that is not disabled).
		{"line separator in a comment", head + "# disabled for now:\u2028rules:\u2028  - {effect: allow, subject: {kind: tenant}, pack: glab, command: \"*\"}\n", "line separator"},
		{"paragraph separator in a comment", head + "# off\u2029note: x\n", "line separator"},
		{"NEL in a comment", head + "# disabled for now:\u0085rules:\u0085  - {effect: allow, subject: {kind: tenant}, pack: glab, command: \"*\"}\n", "control character U+0085"},
		{"lone CR in a comment", head + "# disabled for now:\rrules:\r  - {effect: allow, subject: {kind: tenant}, pack: glab, command: \"*\"}\n", "carriage return"},
		{"lone CR at the end", head + "note: x\r", "carriage return"},
		{"bidi in a comment", head + "# allow only \u202etsil rm\u202c\n", "bidirectional"},
		{"bidi isolate in a comment", head + "# \u2067x\u2069\n", "bidirectional"},
		{"tab in a comment", head + "#\tcomment\n", "control character U+0009"},
		{"escape in a comment", head + "# \x1b[8mhidden\n", "control character U+001B"},
		{"approval rule", head + "rules:\n  - {effect: approval, subject: {kind: tenant}, pack: glab, command: mr list}\n", "never carries an approval rule"},
		{"unknown effect", head + "rules:\n  - {effect: maybe, subject: {kind: tenant}, pack: glab, command: mr list}\n", "allow or deny"},
		{"person subject", head + "rules:\n  - {effect: allow, subject: {kind: person, name: someone}, pack: glab, command: mr list}\n", "does not travel"},
		{"person entry", head + "whitelist:\n  - {subject: {kind: person, name: someone}, pack: glab, target_kind: repository, pattern: a/b}\n", "does not travel"},
		{"named tenant subject", head + "rules:\n  - {effect: allow, subject: {kind: tenant, name: other}, pack: glab, command: mr list}\n", "takes no name"},
		{"unlisted profile subject", head + "rules:\n  - {effect: allow, subject: {kind: profile, name: ghost}, pack: glab, command: mr list}\n", "not one of the bundle's profiles"},
		{"bad command pattern", head + "rules:\n  - {effect: allow, subject: {kind: tenant}, pack: glab, command: \"mr li*\"}\n", "command words"},
		{"bad version range", head + "rules:\n  - {effect: allow, subject: {kind: tenant}, pack: glab, command: mr list, version_range: \"latest\"}\n", "comparators"},
		{"bad limits", head + "rules:\n  - {effect: allow, subject: {kind: tenant}, pack: glab, command: mr list, limits: {concurrency: 0}}\n", "concurrency"},
		{"unknown limit", head + "rules:\n  - {effect: allow, subject: {kind: tenant}, pack: glab, command: mr list, limits: {forever: 1}}\n", "limits"},
		{"deny with limits", head + "rules:\n  - {effect: deny, subject: {kind: tenant}, pack: glab, command: mr list, limits: {concurrency: 1}}\n", "a deny rule takes neither"},
		{"empty pattern", head + "whitelist:\n  - {subject: {kind: tenant}, pack: glab, target_kind: repository, pattern: \"\"}\n", "pattern"},
		{"bad target kind", head + "whitelist:\n  - {subject: {kind: tenant}, pack: glab, target_kind: ../x, pattern: a/b}\n", "target kind"},
		{"bad pack hash", head + "packs: {glab: \"a b\"}\n", "pack version or hash"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := ParseBundle([]byte(c.text))
			if err == nil {
				t.Fatalf("accepted")
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("error %q does not say %q", err, c.want)
			}
		})
	}
	// At the caps exactly, a bundle loads.
	if _, err := ParseBundle([]byte(manyRules(MaxBundleRules))); err != nil {
		t.Errorf("%d rules: %v", MaxBundleRules, err)
	}
	if _, err := ParseBundle([]byte(manyEnvs(MaxBundleEnvironments))); err != nil {
		t.Errorf("%d environments: %v", MaxBundleEnvironments, err)
	}
	// An environment's label and description take any printable text, a
	// label up to 64 characters (not bytes).
	fine := head + "environments:\n  - {id: e7k2q9m4xa, label: \"Système d'intégration\", description: \"Tests d'intégration (SIT)\"}\n" +
		"  - {id: h1h1h1h1h1, label: " + strings.Repeat("é", 64) + "}\n"
	if _, err := ParseBundle([]byte(fine)); err != nil {
		t.Errorf("printable labels: %v", err)
	}
	// A long list of problems is cut.
	var sb strings.Builder
	sb.WriteString(head + "profiles:\n")
	for i := 0; i < 60; i++ {
		fmt.Fprintf(&sb, "  - {name: \"Bad%d\"}\n", i)
	}
	if _, err := ParseBundle([]byte(sb.String())); err == nil || strings.Count(err.Error(), "\n") > maxBundleProblems || !strings.Contains(err.Error(), "more problems") {
		t.Errorf("problems not cut: %v", err)
	}
}

// TestBundleHoldsNoHostOrSecret (threat C18) walks the bundle's decoded
// type: no field may hold a host, an address, a credential, a secret, an id
// or a person, and any key the type does not have is refused (above).
func TestBundleHoldsNoHostOrSecret(t *testing.T) {
	// parent_target is a whitelist entry's site (data, as on the entry
	// itself), not a target the core observed.
	bad := regexp.MustCompile(`(?i)host|url|uri|address|secret|token|password|credential|ref|person|people|member|tenant|^id$|_id$`)
	seen := map[reflect.Type]bool{}
	var walk func(tp reflect.Type, path string)
	walk = func(tp reflect.Type, path string) {
		for tp.Kind() == reflect.Slice || tp.Kind() == reflect.Pointer {
			tp = tp.Elem()
		}
		if tp.Kind() != reflect.Struct || seen[tp] {
			return
		}
		seen[tp] = true
		for i := 0; i < tp.NumField(); i++ {
			f := tp.Field(i)
			name, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
			if name == "" {
				t.Errorf("%s.%s has no yaml name", path, f.Name)
			}
			// An environment is named by its id (D83): the one id a bundle
			// holds, never a row id of the exporting core's own.
			envID := name == "id" && (tp == reflect.TypeOf(BundleEnvironment{}) || tp == reflect.TypeOf(BundleEnvRef{}))
			if bad.MatchString(name) && !envID {
				t.Errorf("%s.%s (%s) looks like a host, secret, id or person", path, f.Name, name)
			}
			walk(f.Type, path+"."+name)
		}
	}
	walk(reflect.TypeOf(Bundle{}), "bundle")
	if len(seen) < 8 {
		t.Fatalf("walked only %d types", len(seen))
	}
}

// TestCeilingAllows checks the inert-by-ceiling test the import's plan
// warns with.
func TestCeilingAllows(t *testing.T) {
	plat := &Set{Rules: []Rule{
		{Effect: storage.EffectAllow, SubjectKind: storage.SubjectTenant, Pack: "glab", Pattern: "mr *"},
		{Effect: storage.EffectDeny, SubjectKind: storage.SubjectTenant, Pack: "glab", Pattern: "mr delete"},
		{Effect: storage.EffectAllow, SubjectKind: storage.SubjectTenant, SubjectID: "other", Pack: "glab", Pattern: "issue *"},
		{Effect: storage.EffectAllow, SubjectKind: storage.SubjectPerson, SubjectID: "p1", Pack: "glab", Pattern: "repo *"},
		{Effect: storage.EffectDeny, SubjectKind: storage.SubjectTenant, Pack: "glab", Pattern: "repo delete"},
		{Effect: storage.EffectDeny, SubjectKind: storage.SubjectPerson, SubjectID: "p2", Pack: "glab", Pattern: "mr list"},
		{Effect: storage.EffectAllow, SubjectKind: storage.SubjectTenant, Pack: "twg", Pattern: "*", Environments: []string{"dev"}},
		{Effect: storage.EffectDeny, SubjectKind: storage.SubjectTenant, Pack: "twg", Pattern: "jira *", Environments: []string{"prod"}},
		{Effect: storage.EffectAllow, SubjectKind: storage.SubjectTenant, Pack: "gcx", Pattern: "*"},
		{Effect: storage.EffectDeny, SubjectKind: storage.SubjectTenant, Pack: "gcx", Pattern: "logs query", VersionRange: ">=1.0.0"},
		// Lists (D143): sf is allowed in dev and sit and denied in uat and
		// prod; planner is allowed by a listed rule with no ids (matches
		// nothing), and rd denied by one (matches everything).
		{Effect: storage.EffectAllow, SubjectKind: storage.SubjectTenant, Pack: "sf", Pattern: "data *", Environments: []string{"dev", "sit"}},
		{Effect: storage.EffectDeny, SubjectKind: storage.SubjectTenant, Pack: "sf", Pattern: "data *", Environments: []string{"uat", "prod"}},
		{Effect: storage.EffectAllow, SubjectKind: storage.SubjectTenant, Pack: "planner", Pattern: "*", Environments: []string{}},
		{Effect: storage.EffectAllow, SubjectKind: storage.SubjectTenant, Pack: "rd", Pattern: "*"},
		{Effect: storage.EffectDeny, SubjectKind: storage.SubjectTenant, Pack: "rd", Pattern: "*", Environments: []string{}, VersionRange: ">=1.0.0"},
	}}
	cases := []struct {
		pack string
		envs []string
		cmds []string
		want bool
	}{
		{"glab", nil, []string{"mr list", "mr view"}, true},
		{"glab", nil, []string{"mr list"}, true},      // a deny for one person does not hold for the tenant
		{"glab", nil, []string{"mr delete"}, false},   // denied
		{"glab", nil, []string{"issue list"}, false},  // allowed for another tenant only
		{"glab", nil, []string{"repo view"}, true},    // allowed for one person: the rule could decide for them
		{"glab", nil, []string{"repo delete"}, false}, // that person allow is denied for the whole tenant
		{"twg", nil, []string{"jira search"}, true},   // any environment: dev allows it
		{"twg", []string{"dev"}, []string{"jira search"}, true},
		{"twg", []string{"prod"}, []string{"jira search"}, false}, // denied in prod, and allowed only in dev
		{"twg", []string{"uat"}, []string{"jira search"}, false},  // allowed only in dev
		{"gcx", nil, []string{"logs query"}, true},                // a deny with a version range may not hold
		{"jira", nil, []string{"org list"}, false},                // nothing for the pack
		{"glab", nil, []string{"mr delete", "mr list"}, true},     // one of them is enough
		{"glab", nil, nil, false},                                 // nothing covered
		// Lists: an allow counts when the lists meet (or either has none);
		// a deny only when its list covers every environment of the rule's.
		{"twg", []string{"uat", "dev"}, []string{"jira search"}, true}, // dev is in both
		{"twg", []string{"uat", "sit"}, []string{"jira search"}, false},
		{"twg", []string{"dev", "prod"}, []string{"jira search"}, true}, // the prod deny does not cover dev
		{"sf", nil, []string{"data query"}, true},                       // every environment: dev allows, the deny does not cover all
		{"sf", []string{"sit"}, []string{"data query"}, true},
		{"sf", []string{"sit", "uat"}, []string{"data query"}, true}, // sit is allowed, uat's deny does not cover sit
		{"sf", []string{"uat"}, []string{"data query"}, false},       // denied, and not allowed there
		{"sf", []string{"prod", "uat"}, []string{"data query"}, false},
		{"planner", nil, []string{"project list"}, false}, // a listed allow with no ids allows nothing
		{"planner", []string{"dev"}, []string{"project list"}, false},
		{"rd", nil, []string{"job list"}, false}, // a listed deny with no ids denies everything, version range or not
		{"rd", []string{"dev"}, []string{"job list"}, false},
	}
	for _, c := range cases {
		if got := CeilingAllows(plat, "t1", c.pack, c.cmds, nil, c.envs); got != c.want {
			t.Errorf("%s %v in %q: %t, want %t", c.pack, c.cmds, c.envs, got, c.want)
		}
	}
	if CeilingAllows(nil, "t1", "glab", []string{"mr list"}, nil, nil) {
		t.Error("no platform policy allows nothing")
	}

	// Writes (D146): a platform "*" or "mr *" allow does not count as
	// covering a write; an exact allow does; a deny by pattern still holds.
	writes := map[string]string{"mr create": OperationWrite, "mr list": OperationRead}
	for _, c := range []struct {
		name  string
		rules []Rule
		cmds  []string
		want  bool
	}{
		{"star", []Rule{{Effect: storage.EffectAllow, SubjectKind: storage.SubjectTenant, Pack: "glab", Pattern: "*"}}, []string{"mr create"}, false},
		{"mr star", []Rule{{Effect: storage.EffectAllow, SubjectKind: storage.SubjectTenant, Pack: "glab", Pattern: "mr *"}}, []string{"mr create"}, false},
		{"star with a read beside", []Rule{{Effect: storage.EffectAllow, SubjectKind: storage.SubjectTenant, Pack: "glab", Pattern: "*"}}, []string{"mr create", "mr list"}, true},
		{"exact", []Rule{{Effect: storage.EffectAllow, SubjectKind: storage.SubjectTenant, Pack: "glab", Pattern: "mr create"}}, []string{"mr create"}, true},
		{"exact, deny star", []Rule{
			{Effect: storage.EffectAllow, SubjectKind: storage.SubjectTenant, Pack: "glab", Pattern: "mr create"},
			{Effect: storage.EffectDeny, SubjectKind: storage.SubjectTenant, Pack: "glab", Pattern: "*"},
		}, []string{"mr create"}, false},
	} {
		if got := CeilingAllows(&Set{Rules: c.rules}, "t1", "glab", c.cmds, writes, nil); got != c.want {
			t.Errorf("write, %s: %t, want %t", c.name, got, c.want)
		}
	}
}

// TestParseLocalBundle: a personal file's subjects may name the team
// file's profiles without listing them (D83); a plain bundle may not, nor
// may a personal file name a profile neither file has.
func TestParseLocalBundle(t *testing.T) {
	team, err := ParseBundle([]byte(goldenBundleText))
	if err != nil {
		t.Fatal(err)
	}
	local := "schema: tg-team-policy/v1\nname: mine\nversion: 1\nrules:\n  - {effect: deny, subject: {kind: profile, name: bug-analysis}, pack: glab, command: mr merge}\n" +
		"whitelist:\n  - {subject: {kind: profile, name: bug-analysis}, pack: glab, target_kind: repository, pattern: mine/*}\n"
	if _, err := ParseLocalBundle([]byte(local), team); err != nil {
		t.Errorf("a team profile named in a personal file: %v", err)
	}
	if _, err := ParseBundle([]byte(local)); err == nil || !strings.Contains(err.Error(), "not one of the bundle's profiles") {
		t.Errorf("the same file as a bundle: %v", err)
	}
	ghost := strings.ReplaceAll(local, "bug-analysis", "ghost")
	if _, err := ParseLocalBundle([]byte(ghost), team); err == nil || !strings.Contains(err.Error(), "not one of the bundle's profiles") {
		t.Errorf("a profile neither file has: %v", err)
	}
}
