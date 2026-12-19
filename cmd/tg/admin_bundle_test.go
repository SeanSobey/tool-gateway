package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Tests of tg admin policy export and import (team policy bundle, D77 and
// D79), against the fake-backend core: the default tenant stands
// in for the team lead's, a second tenant for a member's.

const bundleWhy = "--reason=a team policy bundle test"

// bundleSetup is a core whose default tenant (the lead's) has a tenant
// profile with a rule and an entry, and a second tenant, team-member, whose
// policy holds one entry the lead's has not.
func bundleSetup(t *testing.T) (*e2e, string) {
	t.Helper()
	e := newE2E(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	e.mustTG(0, "admin", "profile", "create", "--name", "bug-analysis", "--description", "Reads for bug analysis", bundleWhy)
	e.mustTG(0, "admin", "policy", "rule", "add", "--profile", "bug-analysis", "--effect", "allow", "--pack", "fake", "--command", "echo", bundleWhy)
	e.mustTG(0, "admin", "whitelist", "add", "--profile", "bug-analysis", "--pack", "fake", "--kind", "repository", "--pattern", "a/b", bundleWhy)
	e.mustTG(0, "admin", "tenant", "create", "--name", "team-member", "--kind", "team", bundleWhy)
	e.mustTG(0, "admin", "whitelist", "add", "--tenant", "team-member", "--pack", "fake", "--kind", "repository", "--pattern", "m/n", bundleWhy)
	return e, t.TempDir()
}

// versions counts the policy versions of a tenant.
func (e *e2e) versions(tenant string) int {
	e.t.Helper()
	out, _ := e.mustTG(0, "admin", "policy", "history", "--tenant", tenant, "--json")
	return len(jsonLines(e.t, out))
}

func readBundle(t *testing.T, path string) *policy.Bundle {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	b, err := policy.ParseBundle(data)
	if err != nil {
		t.Fatalf("%s does not load: %v\n%s", path, err, data)
	}
	return b
}

// TestE2EPolicyBundleExport: export writes the core's text byte for byte,
// to --out or standard output, prints the hash on standard error, never
// prints the bundle when --out is given, and refuses to overwrite a file
// without --force.
func TestE2EPolicyBundleExport(t *testing.T) {
	t.Parallel()
	e, dir := bundleSetup(t)
	file := filepath.Join(dir, "team.yaml")

	out, errOut := e.mustTG(0, "admin", "policy", "export", "--out", file, "--note", "first cut")
	if out != "" {
		t.Errorf("export --out printed on standard output:\n%s", out)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	sum := policy.BundleHash(data)
	if !strings.Contains(errOut, "\n"+sum+"\n") || !strings.Contains(errOut, "written to "+file) {
		t.Errorf("export notes, want the hash %s on a line of its own:\n%s", sum, errOut)
	}
	b := readBundle(t, file)
	if b.Note != "first cut" || len(b.Profiles) != 1 || b.Profiles[0].Name != "bug-analysis" || len(b.Rules) == 0 || len(b.Whitelist) == 0 || len(b.Commands.Enabled) == 0 {
		t.Errorf("bundle: %+v", b)
	}

	// The same policy gives the same text on standard output.
	out, errOut = e.mustTG(0, "admin", "policy", "export", "--note", "first cut")
	if out != string(data) {
		t.Errorf("standard output is not the file's text:\n%s\nfile:\n%s", out, data)
	}
	if !strings.Contains(errOut, sum) {
		t.Errorf("stderr: %s", errOut)
	}

	// No overwrite without --force; nothing is changed.
	if err := os.WriteFile(file, []byte("kept\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, errOut = e.mustTG(exitFailed, "admin", "policy", "export", "--out", file)
	if !strings.Contains(errOut, "exists; give --force") {
		t.Errorf("overwrite: %s", errOut)
	}
	if got, _ := os.ReadFile(file); string(got) != "kept\n" {
		t.Errorf("the file changed: %q", got)
	}
	e.mustTG(0, "admin", "policy", "export", "--out", file, "--force", "--note", "first cut")
	if got, _ := os.ReadFile(file); !bytes.Equal(got, data) {
		t.Errorf("--force wrote:\n%s", got)
	}

	// --json: with --out, the facts and no text; without, the core's answer.
	out, _ = e.mustTG(0, "admin", "policy", "export", "--out", filepath.Join(dir, "two.yaml"), "--name", "platform-team", "--json")
	var facts map[string]any
	if err := json.Unmarshal([]byte(out), &facts); err != nil {
		t.Fatalf("export --out --json: %s", out)
	}
	if _, has := facts["bundle"]; has || facts["name"] != "platform-team" || !strings.HasPrefix(facts["sha256"].(string), "sha256:") ||
		facts["file"] != filepath.Join(dir, "two.yaml") || facts["version"] == nil || facts["person_rules_skipped"] != float64(0) {
		t.Errorf("export --out --json: %s", out)
	}
	out, _ = e.mustTG(0, "admin", "policy", "export", "--json")
	var exp bundleExportJSON
	if err := json.Unmarshal([]byte(out), &exp); err != nil || exp.SHA256 != policy.BundleHash([]byte(exp.Bundle)) {
		t.Errorf("export --json: %s %v", out, err)
	}

	// Flags first, then the core's refusals in plain words.
	for _, args := range [][]string{
		{"admin", "policy", "export", "--force"},
		{"admin", "policy", "export", "--out", ""},
		{"admin", "policy", "export", "extra"},
	} {
		e.mustTG(exitUsage, args...)
	}
	_, errOut = e.mustTG(exitFailed, "admin", "policy", "export", "--name", "Not A Name")
	if !strings.Contains(errOut, "invalid_bundle") {
		t.Errorf("bad name: %s", errOut)
	}
	_, errOut = e.mustTG(exitFailed, "admin", "policy", "export", "--note", "bell \a here")
	if !strings.Contains(errOut, "invalid_bundle") || strings.Contains(errOut, "\a") {
		t.Errorf("control character in the note: %q", errOut)
	}
}

// TestE2EPolicyBundleImport: a member dry-runs the lead's bundle (nothing
// written; the entry the import would drop is printed), is refused a wrong
// --sha256, imports it with --yes, and ends with the lead's policy.
func TestE2EPolicyBundleImport(t *testing.T) {
	t.Parallel()
	e, dir := bundleSetup(t)
	file := filepath.Join(dir, "team.yaml")
	_, errOut := e.mustTG(0, "admin", "policy", "export", "--out", file, "--name", "platform-team", "--note", "first cut")
	sum := policy.BundleHash(mustRead(t, file))
	if !strings.Contains(errOut, sum) {
		t.Fatalf("export: %s", errOut)
	}
	member := []string{"--tenant", "team-member", "--file", file}
	imp := func(extra ...string) []string {
		return append(append([]string{"admin", "policy", "import"}, member...), extra...)
	}

	// The dry run: the plan, removals first, and nothing written. It takes
	// no reason.
	before := e.versions("team-member")
	out, _ := e.mustTG(0, imp("--dry-run")...)
	for _, want := range []string{
		"Import of team policy platform-team version ", "into tenant team-member",
		"note:     first cut", "sha256:   " + sum, "replaces: version 1 of the tenant's policy",
		"REMOVED: the import replaces the tenant's policy and DROPS 0 rules and 1 whitelist entry",
		"repository  m/n",
		"create  bug-analysis (active): Reads for bug analysis",
		"Commands to enable:", "  fake echo",
		"Connections the bundle wants", "add it with: tg connect fake --name fake",
		"Dry run: nothing was imported.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run: no %q in\n%s", want, out)
		}
	}
	if i, j := strings.Index(out, "REMOVED"), strings.Index(out, "Rules: "); i < 0 || j < i {
		t.Errorf("removals are not printed first:\n%s", out)
	}
	if n := e.versions("team-member"); n != before {
		t.Errorf("the dry run wrote a version: %d, was %d", n, before)
	}

	// --dry-run --json is the core's plan.
	out, _ = e.mustTG(0, imp("--dry-run", "--json", "--sha256", strings.TrimPrefix(sum, "sha256:"))...)
	var plan map[string]any
	if err := json.Unmarshal([]byte(out), &plan); err != nil {
		t.Fatalf("dry run --json: %s", out)
	}
	for _, k := range []string{"tenant", "bundle", "sha256", "base_version", "rules", "whitelist", "profiles", "commands", "commands_left_enabled", "connections_wanted", "packs", "warnings"} {
		if _, ok := plan[k]; !ok {
			t.Errorf("dry run --json has no %q: %s", k, out)
		}
	}
	if plan["sha256"] != sum || plan["base_version"] != float64(1) {
		t.Errorf("dry run --json: %s", out)
	}

	// Flags are checked before anything is sent.
	for _, args := range [][]string{
		{"admin", "policy", "import", "--tenant", "team-member", "--file", file, "--yes"},                      // no reason
		{"admin", "policy", "import", "--tenant", "team-member", "--file", file, "--yes", "--reason", "short"}, // too short
		{"admin", "policy", "import", "--tenant", "team-member", "--yes", bundleWhy},                           // no file
		{"admin", "policy", "import", "--tenant", "team-member", "--file", "", "--yes", bundleWhy},
		imp("--yes", bundleWhy, "--sha256", "abc"), // not a hash
		imp("--yes", bundleWhy, "--sha256", "md5:"+strings.Repeat("0", 64)),
		imp(bundleWhy, "--json"), // --json asks no question
		imp(bundleWhy),           // standard input is a pipe: no question can be asked
		imp("--dry-run", "extra"),
	} {
		e.mustTG(exitUsage, args...)
	}
	if _, errOut := e.mustTG(exitUsage, imp(bundleWhy)...); !strings.Contains(errOut, "must both be an interactive terminal") || !strings.Contains(errOut, "--yes") {
		t.Errorf("no terminal: %s", errOut)
	}

	// A wrong --sha256: refused in plain words, nothing written.
	wrong := "sha256:" + strings.Repeat("0", 64)
	_, errOut = e.mustTG(exitFailed, imp("--yes", bundleWhy, "--sha256", wrong)...)
	if !strings.Contains(errOut, "the file's hash is "+sum+", not the "+wrong+" given with --sha256 (sha256_mismatch)") {
		t.Errorf("wrong --sha256: %s", errOut)
	}
	if n := e.versions("team-member"); n != before {
		t.Errorf("a refused import wrote a version")
	}

	// The import.
	out, _ = e.mustTG(0, imp("--yes", bundleWhy, "--sha256", strings.ToUpper(strings.TrimPrefix(sum, "sha256:")))...)
	for _, want := range []string{
		"REMOVED:", "m/n",
		"Imported team policy platform-team version ", "into tenant team-member: its policy is now at version 2.",
		"profiles created: bug-analysis", "commands enabled: fake echo", "commands refused: none",
		"Connections still to add", "tg connect fake --name fake",
		"tg admin policy rollback 1",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("import: no %q in\n%s", want, out)
		}
	}
	// The member's policy is the lead's: the same rules, entries, profiles
	// and commands.
	lead, mine := filepath.Join(dir, "lead.yaml"), filepath.Join(dir, "member.yaml")
	e.mustTG(0, "admin", "policy", "export", "--out", lead, "--name", "same")
	e.mustTG(0, "admin", "policy", "export", "--tenant", "team-member", "--out", mine, "--name", "same")
	lb, mb := readBundle(t, lead), readBundle(t, mine)
	if !reflect.DeepEqual(lb.Rules, mb.Rules) || !reflect.DeepEqual(lb.Whitelist, mb.Whitelist) ||
		!reflect.DeepEqual(lb.Profiles, mb.Profiles) || !reflect.DeepEqual(lb.Commands, mb.Commands) {
		t.Errorf("the member's policy is not the lead's:\nlead:\n%s\nmember:\n%s", mustRead(t, lead), mustRead(t, mine))
	}
	if len(mb.ConnectionsWanted) != 0 {
		t.Errorf("an import created a connection: %+v", mb.ConnectionsWanted)
	}

	// Again, with --json: the core's answer; nothing is dropped now.
	out, _ = e.mustTG(0, imp("--yes", "--json", bundleWhy)...)
	var res struct {
		Plan struct {
			BaseVersion int `json:"base_version"`
			Rules       struct {
				Removed []any `json:"removed"`
			} `json:"rules"`
			Whitelist struct {
				Removed []any `json:"removed"`
			} `json:"whitelist"`
		} `json:"plan"`
		Policy struct {
			Version struct {
				Number int    `json:"number"`
				Reason string `json:"reason"`
			} `json:"version"`
		} `json:"policy"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil || res.Plan.BaseVersion != 2 || len(res.Plan.Rules.Removed)+len(res.Plan.Whitelist.Removed) != 0 ||
		res.Policy.Version.Number != 3 || !strings.Contains(res.Policy.Version.Reason, "import team policy platform-team") {
		t.Errorf("import --json: %s %v", out, err)
	}
	out, _ = e.mustTG(0, "admin", "audit", "list", "--tenant", "team-member", "--json")
	if n := strings.Count(out, `"policy.bundle.import"`); n != 2 {
		t.Errorf("%d policy.bundle.import events", n)
	}
}

// TestE2EPolicyBundleHostileFiles: the file is read by the client, capped
// before it is read in full, and must be UTF-8; the core refuses control
// and bidirectional characters, a rule it would refuse, and a command it
// cannot enable, and the client never prints a refused character raw.
func TestE2EPolicyBundleHostileFiles(t *testing.T) {
	t.Parallel()
	e, dir := bundleSetup(t)
	write := func(name string, data []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	before := e.versions("team-member")
	head := "schema: tg-team-policy/v1\nname: hostile\nversion: 1\n"
	refused := func(file string, wants ...string) string {
		t.Helper()
		_, errOut := e.mustTG(exitFailed, "admin", "policy", "import", "--tenant", "team-member", "--file", file, "--yes", bundleWhy)
		for _, w := range wants {
			if !strings.Contains(errOut, w) {
				t.Errorf("%s: no %q in %q", filepath.Base(file), w, errOut)
			}
		}
		return errOut
	}

	refused(filepath.Join(dir, "missing.yaml"), "missing.yaml")
	refused(dir, "is not a file")
	refused(write("empty.yaml", nil), "is empty")
	big := append([]byte(head+"note: x\n"), bytes.Repeat([]byte("# padding\n"), policy.MaxBundleBytes/10)...)
	refused(write("big.yaml", big), "a team policy bundle is at most 262144")
	refused(write("latin1.yaml", []byte(head+"note: caf\xe9\n")), "is not UTF-8 text")

	for name, text := range map[string]string{
		"bidi.yaml":    head + "note: \"admin \u202eslf\"\n",
		"comment.yaml": head + "# looks harmless \u2066\nnote: x\n",
		"escape.yaml":  head + "note: \"red \x1b[31m\"\n",
		"bell.yaml":    head + "# \a\n",
	} {
		errOut := refused(write(name, []byte(text)), "invalid_bundle", "nothing was imported")
		for _, c := range []string{"\u202e", "\u2066", "\x1b", "\a"} {
			if strings.Contains(errOut, c) {
				t.Errorf("%s: the refusal prints %q raw: %q", name, c, errOut)
			}
		}
	}
	errOut := refused(write("problems.yaml", []byte("schema: tg-team-policy/v1\nname: Bad Name\nversion: 0\n")), "invalid_bundle")
	if !strings.Contains(errOut, "\n  bundle: name:") || !strings.Contains(errOut, "\n  bundle: version:") {
		t.Errorf("each problem on a line of its own: %s", errOut)
	}
	refused(write("alias.yaml", []byte(head+"note: &a x\nprofiles: [{name: *a}]\n")), "invalid_bundle", "anchors")
	refused(write("host.yaml", []byte(head+"connections_wanted: [{name: x, pack: fake, upstream_url: https://gitlab.example.test}]\n")), "invalid_bundle")
	refused(write("rule.yaml", []byte(head+"rules:\n  - {effect: allow, subject: {kind: tenant}, pack: nosuch, command: echo}\n")), "rules[0]:")
	refused(write("approval.yaml", []byte(head+"rules:\n  - {effect: approval, subject: {kind: tenant}, pack: fake, command: echo}\n")), "invalid_bundle")
	if n := e.versions("team-member"); n != before {
		t.Errorf("a refused import wrote a version")
	}

	// A write in the list: refused per command, the rest goes ahead; every
	// current rule and entry is dropped, which the plan says.
	small := write("small.yaml", []byte(head+"commands:\n  enabled:\n    - {pack: fake, path: echo}\n    - {pack: fake, path: push}\n"))
	out, _ := e.mustTG(0, "admin", "policy", "import", "--tenant", "team-member", "--file", small, "--dry-run")
	for _, want := range []string{"Commands REFUSED", "fake push: ", "(operation_not_available)", "DROPS 0 rules and 1 whitelist entry", "Rules: 0 added, 0 kept"} {
		if !strings.Contains(out, want) {
			t.Errorf("small bundle: no %q in\n%s", want, out)
		}
	}
}

// hookPrompter answers tg admin policy import's question with fn.
type hookPrompter struct {
	t     *testing.T
	asked []string
	fn    func(q string) (string, error)
}

func (h *hookPrompter) line(q string) (string, error) {
	h.asked = append(h.asked, q)
	return h.fn(q)
}

func (h *hookPrompter) secret(q string) (string, error) {
	h.t.Errorf("a secret was asked: %q", q)
	return "", errNoAnswer
}

// TestPolicyBundleImportAsks: at a terminal, the import asks before it
// applies, and a no or the end of input imports nothing; when the policy
// changes between the plan and the answer, the import is refused in plain
// words and nothing is written. The import runs in this process, with the
// terminal and the answers injected, against a core started by tg.
func TestPolicyBundleImportAsks(t *testing.T) {
	e, dir := bundleSetup(t)
	file := filepath.Join(dir, "team.yaml")
	e.mustTG(0, "admin", "policy", "export", "--out", file)
	e.mustTG(0, "core", "start")
	t.Setenv(state.EnvHome, e.home)
	t.Setenv(wire.EnvCoreURL, "")
	t.Setenv(wire.EnvScope, "")
	t.Setenv(wire.EnvProfile, "")
	t.Setenv(wire.EnvTenant, "")

	run := func(fn func(string) (string, error)) (int, string, string, *hookPrompter) {
		t.Helper()
		p := &hookPrompter{t: t, fn: fn}
		var out, errOut bytes.Buffer
		code := adminMain([]string{"policy", "import", "--tenant", "team-member", "--file", file, bundleWhy}, &out, &errOut,
			connectDeps{terminal: func() bool { return true }, prompt: p, now: time.Now})
		// --tenant sets TG_TENANT in this process, as it does in tg's.
		os.Setenv(wire.EnvTenant, "")
		return code, out.String(), errOut.String(), p
	}
	answer := func(a string, err error) func(string) (string, error) {
		return func(string) (string, error) { return a, err }
	}

	before := e.versions("team-member")
	for _, fn := range []func(string) (string, error){answer("", nil), answer("n", nil), answer("yes please", nil), answer("", errNoAnswer)} {
		code, out, errOut, p := run(fn)
		if code != exitFailed || !strings.Contains(errOut, "nothing was imported") || !strings.Contains(out, "REMOVED") {
			t.Errorf("declined: exit %d\n%s\n%s", code, out, errOut)
		}
		if len(p.asked) != 1 || !strings.Contains(p.asked[0], "Import this into team-member? [y/N]") {
			t.Errorf("questions: %q", p.asked)
		}
	}
	if n := e.versions("team-member"); n != before {
		t.Fatalf("a declined import wrote a version")
	}

	// The policy moves on while the person reads the plan.
	code, _, errOut, _ := run(func(string) (string, error) {
		e.mustTG(0, "admin", "whitelist", "add", "--tenant", "team-member", "--pack", "fake", "--kind", "repository", "--pattern", "p/q", bundleWhy)
		return "y", nil
	})
	if code != exitFailed || !strings.Contains(errOut, "changed after the plan was made (version_conflict)") ||
		!strings.Contains(errOut, "Run the import again to see the new plan") {
		t.Errorf("conflict: exit %d\n%s", code, errOut)
	}
	if n := e.versions("team-member"); n != before+1 {
		t.Errorf("versions after the conflict: %d, want %d (the change only)", n, before+1)
	}

	// Planned again, and accepted.
	code, out, errOut, _ := run(answer("Y", nil))
	if code != 0 || !strings.Contains(out, "p/q") || !strings.Contains(out, "its policy is now at version 3.") {
		t.Errorf("import: exit %d\n%s\n%s", code, out, errOut)
	}
}

// TestPrintable: control characters, the line and paragraph separators and
// every bidirectional-formatting character become "?"; other text,
// right-to-left letters included, is kept.
func TestPrintable(t *testing.T) {
	for in, want := range map[string]string{
		"plain group/project":                 "plain group/project",
		"tab\there\nnew\rcr":                  "tab?here?new?cr",
		"esc \x1b[31m red \x7f":               "esc ?[31m red ?",
		"c1 \u0085 \u009b":                    "c1 ? ?",
		"ls \u2028 ps \u2029":                 "ls ? ps ?",
		"\u202aa\u202bb\u202cc\u202dd\u202ee": "?a?b?c?d?e",
		"\u2066f\u2067g\u2068h\u2069":         "?f?g?h?",
		"\u200em\u200fn\u061co":               "?m?n?o",
		"\u05e9\u05dc\u05d5\u05dd \u0645\u0631\u062d\u0628\u0627 caf\u00e9 \u2713": "\u05e9\u05dc\u05d5\u05dd \u0645\u0631\u062d\u0628\u0627 caf\u00e9 \u2713",
		"zero width \u200b joiner \u200d":                                          "zero width \u200b joiner \u200d",
	} {
		if got := printable(in); got != want {
			t.Errorf("printable(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestE2EPolicyBundleCRLF: a CRLF copy of an exported file (a Windows
// checkout with core.autocrlf) has the export's hash: the dry run shows it,
// and --sha256 with the lead's hash imports it. A copy changed in anything
// but its line endings is refused.
func TestE2EPolicyBundleCRLF(t *testing.T) {
	t.Parallel()
	e, dir := bundleSetup(t)
	file := filepath.Join(dir, "team.yaml")
	e.mustTG(0, "admin", "policy", "export", "--out", file)
	data := mustRead(t, file)
	sum := policy.BundleHash(data)
	if bytes.Contains(data, []byte("\r")) {
		t.Fatalf("an export holds a CR")
	}
	crlf := filepath.Join(dir, "team-crlf.yaml")
	if err := os.WriteFile(crlf, bytes.ReplaceAll(data, []byte("\n"), []byte("\r\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	args := []string{"admin", "policy", "import", "--tenant", "team-member", "--file", crlf, "--sha256", sum}
	out, _ := e.mustTG(0, append(args, "--dry-run")...)
	if !strings.Contains(out, "sha256:   "+sum+"\n") {
		t.Errorf("CRLF dry run:\n%s", out)
	}
	out, _ = e.mustTG(0, append(args, "--yes", bundleWhy)...)
	if !strings.Contains(out, "its policy is now at version 2.") {
		t.Errorf("CRLF import:\n%s", out)
	}
	changed := filepath.Join(dir, "team-changed.yaml")
	if err := os.WriteFile(changed, bytes.Replace(bytes.ReplaceAll(data, []byte("\n"), []byte("\r\n")), []byte("\r\n"), []byte(" \r\n"), 1), 0o644); err != nil {
		t.Fatal(err)
	}
	_, errOut := e.mustTG(exitFailed, "admin", "policy", "import", "--tenant", "team-member", "--file", changed, "--sha256", sum, "--yes", bundleWhy)
	if !strings.Contains(errOut, "(sha256_mismatch)") {
		t.Errorf("changed copy: %s", errOut)
	}
}

// TestE2EPolicyBundlePlanPrintsStoredValues: values the plan prints from the
// tenant's stored policy (a removed rule's constraints) go through printable.
// The whitelist route refuses a pattern with a bidirectional character, and
// since D95 the rule route refuses a constraint value with one (the parser's
// value check), so none can be stored through either, and neither refusal
// prints it raw. A constraint value can hold a line separator, and is printed
// JSON-escaped, as Go writes it.
func TestE2EPolicyBundlePlanPrintsStoredValues(t *testing.T) {
	t.Parallel()
	e, dir := bundleSetup(t)
	file := filepath.Join(dir, "team.yaml")
	e.mustTG(0, "admin", "policy", "export", "--out", file)
	for _, args := range [][]string{
		{"admin", "whitelist", "add", "--tenant", "team-member", "--pack", "fake", "--kind", "repository", "--pattern", "x/\u202ey", bundleWhy},
		{"admin", "policy", "rule", "add", "--tenant", "team-member", "--effect", "allow", "--pack", "fake", "--command", "echo",
			"--argument-constraints", `{"flags":{"--label":{"values":["left` + "\u202e" + `right"]}}}`, bundleWhy},
	} {
		_, errOut := e.mustTG(exitFailed, args...)
		if strings.Contains(errOut, "\u202e") {
			t.Errorf("the refusal of %s %s prints the character raw: %q", args[1], args[2], errOut)
		}
	}
	e.mustTG(0, "admin", "policy", "rule", "add", "--tenant", "team-member", "--effect", "allow", "--pack", "fake", "--command", "echo",
		"--argument-constraints", `{"flags":{"--label":{"values":["left right","line`+"\u2028"+`break"]}}}`, bundleWhy)
	out, _ := e.mustTG(0, "admin", "policy", "import", "--tenant", "team-member", "--file", file, "--dry-run")
	for _, c := range []string{"\u202e", "\u2028"} {
		if strings.Contains(out, c) {
			t.Errorf("the plan prints %q raw:\n%s", c, out)
		}
	}
	if !strings.Contains(out, "left right") || !strings.Contains(out, `line\u2028break`) || !strings.Contains(out, "DROPS 1 rule and 1 whitelist entry") {
		t.Errorf("the removed rule:\n%s", out)
	}
}
