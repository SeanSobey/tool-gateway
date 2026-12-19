package pack_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/packfixture"
)

// TestDashFixtureLoads (D125, D126): the dash test pack loads; its grammar is
// single-dash, its flags keep their one-dash names and are referred to
// without the dash; its one credential variable is optional, so a
// connection may supply none in either mode and the pack is still not
// cached and runs in a container.
func TestDashFixtureLoads(t *testing.T) {
	dir, err := packfixture.WriteDash(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := pack.Load(dir)
	if err != nil {
		t.Fatalf("the dash fixture does not load: %v", err)
	}
	g, err := p.Grammar()
	if err != nil {
		t.Fatal(err)
	}
	if !g.SingleDash() || g.FlagPrefix() != "-" {
		t.Errorf("flag style %q, prefix %q", g.FlagStyle, g.FlagPrefix())
	}
	cmd := g.FindCommand("node list")
	if f := cmd.FlagByName("node-meta"); f == nil || f.Long != "-node-meta" {
		t.Errorf("flag node-meta: %+v", f)
	}
	if f := cmd.FlagByName("zone"); f == nil || f.Long != "-zone" {
		t.Errorf("shared flag zone: %+v", f)
	}

	if !p.HasCredentialVariables() || p.NeedsCredential() || !p.RequiresNoCredential() {
		t.Errorf("credential: has %t, needs %t, requires none %t", p.HasCredentialVariables(), p.NeedsCredential(), p.RequiresNoCredential())
	}
	if !p.CredentialVariable("DASH_TOKEN") || p.CredentialVariable("DASH_TOKEN_FILE") {
		t.Error("CredentialVariable")
	}
	if !slices.Contains(p.CredentialNames(), "DASH_TOKEN") {
		t.Errorf("CredentialNames %q", p.CredentialNames())
	}
	if p.ContainerProblem() != "" || len(p.ContainerRequired()) != 0 || !p.ContainerVariable("DASH_TOKEN") {
		t.Errorf("container: problem %q, required %q", p.ContainerProblem(), p.ContainerRequired())
	}
	for _, mode := range []string{pack.ModeLocal, pack.ModeDocker} {
		req, opt, pats := p.CredentialTakes(mode)
		if len(req) != 0 || !slices.Equal(opt, []string{"DASH_TOKEN"}) || len(pats) != 0 {
			t.Errorf("%s mode takes required %q, optional %q, patterns %v", mode, req, opt, pats)
		}
	}
	if got := p.CredentialNeeds(); got != "DASH_TOKEN (optional)" {
		t.Errorf("CredentialNeeds %q", got)
	}
}

// TestSingleDashGrammarRules (D125): what a single-dash grammar may not
// hold, and that flag_style is for CLI grammars only, with one value.
func TestSingleDashGrammarRules(t *testing.T) {
	tests := []struct {
		name, old, new, want string
	}{
		{"a short flag", "{long: -detailed, type: bool}", "{long: -detailed, short: -d, type: bool}", "has no short flags"},
		{"a double-dash long name", "{long: -near, type: string", "{long: --near, type: string", "must be - followed by a lower-case letter"},
		{"a capital first", "{long: -near, type: string", "{long: -Near, type: string", "must be - followed by a lower-case letter"},
		{"three dashes", "{long: -near, type: string", "{long: ---near, type: string", "must be - followed by a lower-case letter"},
		{"a double-dash shared flag", "{long: -stale, type: bool}", "{long: --stale, type: bool}", "must be - followed by a lower-case letter"},
		{"a double-dash added flag", "- {long: -no-color}", "- {long: --no-color}", "must be - followed by a lower-case letter"},
		{"a short added flag", "- {long: -no-color}", "- {long: -no-color, short: -n}", "has no short flags"},
		{"a positional argument", "    use: [addr, token]\n    flags:\n      - {long: -detailed, type: bool}\n      - {long: -status",
			"    use: [addr, token]\n    arguments:\n      - {name: name, type: string}\n    flags:\n      - {long: -detailed, type: bool}\n      - {long: -status", "takes no positional arguments"},
		{"an unknown style", "flag_style: single_dash", "flag_style: go", "is not single_dash"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			g, ok := packfixture.Replace(packfixture.DashGrammarYAML, tc.old, tc.new)
			if !ok {
				t.Fatalf("the fixture grammar does not hold %q", tc.old)
			}
			dir, err := packfixture.WriteDash(t.TempDir(), map[string]string{"grammar.yaml": g})
			if err != nil {
				t.Fatal(err)
			}
			_, err = pack.Load(dir)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want an error holding %q", err, tc.want)
			}
		})
	}

	// A grammar without the header is unchanged: a one-dash long name is
	// still refused there.
	g, ok := packfixture.Replace(packfixture.GrammarYAML, "{ long: --since, type: date }", "{ long: -since, type: date }")
	if !ok {
		t.Fatal("the demo grammar has no --since")
	}
	dir, err := packfixture.Write(t.TempDir(), map[string]string{"grammar.yaml": g})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pack.Load(dir); err == nil || !strings.Contains(err.Error(), "must be -- followed by") {
		t.Errorf("a one-dash name in a grammar without flag_style: %v", err)
	}

	// flag_style is for CLI packs.
	base := t.TempDir()
	if err := fakebackend.WriteMCPPack(base, fakebackend.MCPPackOptions{}); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(base, fakebackend.MCPPackID, "grammar.yaml")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	text, ok := packfixture.Replace(string(data), "schema: tg-grammar/v0\n", "schema: tg-grammar/v0\nflag_style: single_dash\n")
	if !ok {
		t.Fatal("the MCP grammar has no schema line")
	}
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := pack.Load(filepath.Join(base, fakebackend.MCPPackID)); err == nil || !strings.Contains(err.Error(), "flag_style: is for CLI packs") {
		t.Errorf("flag_style in an MCP grammar: %v", err)
	}
}

// TestSingleDashOnboardingArgs (D125): an onboarding read's fixed arguments
// name a single-dash grammar's flags as it writes them, -name.
func TestSingleDashOnboardingArgs(t *testing.T) {
	ok := func(old, new string) string {
		t.Helper()
		s, found := packfixture.Replace(packfixture.DashPackYAML, old, new)
		if !found {
			t.Fatalf("the fixture pack does not hold %q", old)
		}
		return s
	}
	good := ok("    command: zone list\n", "    command: member list\n    args: [-status, alive, -detailed]\n")
	dir, err := packfixture.WriteDash(t.TempDir(), map[string]string{"pack.yaml": good})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pack.Load(dir); err != nil {
		t.Errorf("verify with -status alive -detailed: %v", err)
	}
	for _, tc := range []struct{ args, want string }{
		{"[--status, alive]", `"--status" is not a flag of "member list"`},
		{"[-s, alive]", `"-s" is not a flag of "member list"`},
		{"[-token, x]", "is forbidden"},
	} {
		bad := ok("    command: zone list\n", "    command: member list\n    args: "+tc.args+"\n")
		dir, err := packfixture.WriteDash(t.TempDir(), map[string]string{"pack.yaml": bad})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pack.Load(dir); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("verify args %s: %v, want %q", tc.args, err, tc.want)
		}
	}
}

// TestOptionalVariablesRules (D126): optional variables are credential
// variables for every other rule, are named once, and go beside required
// variables only: never with patterns, one_of sets or the isolated route's
// secret (which a pack with credential variables would never fill).
func TestOptionalVariablesRules(t *testing.T) {
	tests := []struct {
		name, old, new, want string
	}{
		{"a bad name", "optional_variables: [DASH_TOKEN]", "optional_variables: [dash-token]", "not a valid environment variable name"},
		{"PATH", "optional_variables: [DASH_TOKEN]", "optional_variables: [PATH]", "PATH is never a credential"},
		{"twice", "optional_variables: [DASH_TOKEN]", "optional_variables: [DASH_TOKEN, DASH_TOKEN]", "is listed twice"},
		{"also required", "optional_variables: [DASH_TOKEN]", "variables: [DASH_TOKEN]\n    optional_variables: [DASH_TOKEN]", "a variable is required or optional"},
		{"matched by a pattern", "optional_variables: [DASH_TOKEN]", "optional_variables: [DASH_TOKEN]\n    variable_patterns: [{prefix: DASH_, suffix: _TOKEN}, {prefix: DASH, suffix: TOKEN}]", "is matched by the pattern"},
		{"with one_of", "optional_variables: [DASH_TOKEN]", "optional_variables: [DASH_TOKEN]\n    one_of:\n      - variables: [DASH_USER]\n      - variables: [DASH_KEY]", "not one_of"},
		{"with a pattern that does not match it", "optional_variables: [DASH_TOKEN]", "optional_variables: [DASH_TOKEN]\n    variable_patterns: [{prefix: DASH_, suffix: _KEY}]", "not variable_patterns"},
		{"beside the isolated secret", "optional_variables: [DASH_TOKEN]", "optional_variables: [DASH_TOKEN]\n    isolated:\n      config_dir_env: DASH_CONFIG_DIR\n      secret_env: DASH_KEY", "cannot go beside connection.credential.isolated.secret_env"},
		{"beside the isolated optional companion", "optional_variables: [DASH_TOKEN]", "optional_variables: [DASH_TOKEN]\n    isolated:\n      config_dir_env: DASH_CONFIG_DIR\n      secret_env: DASH_KEY\n      optional_env: [DASH_USER]", "or optional_env"},
		{"in environment.never", "never: [DASH_TOKEN_FILE, DASH_CACERT]", "never: [DASH_TOKEN_FILE, DASH_CACERT, DASH_TOKEN]", "a variable is one or the other"},
		{"in environment.set", "never: [DASH_TOKEN_FILE, DASH_CACERT]", "never: [DASH_TOKEN_FILE, DASH_CACERT]\n  set:\n    DASH_TOKEN: x", "only the connection's credential reference fills it"},
		{"in environment.pass", "never: [DASH_TOKEN_FILE, DASH_CACERT]", "never: [DASH_TOKEN_FILE, DASH_CACERT]\n  pass: [DASH_TOKEN]", "only the connection's credential reference fills it"},
		{"the host variable", "optional_variables: [DASH_TOKEN]", "optional_variables: [DASH_ADDR]", "is also a credential variable"},
		{"a prompt for a variable the pack does not take", "{name: DASH_TOKEN, prompt", "{name: DASH_KEY, prompt", "does not take DASH_KEY"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p, ok := packfixture.Replace(packfixture.DashPackYAML, tc.old, tc.new)
			if !ok {
				t.Fatalf("the fixture pack does not hold %q", tc.old)
			}
			dir, err := packfixture.WriteDash(t.TempDir(), map[string]string{"pack.yaml": p})
			if err != nil {
				t.Fatal(err)
			}
			_, err = pack.Load(dir)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want an error holding %q", err, tc.want)
			}
		})
	}

	// The prompt for an optional variable may be left out: nothing
	// requires it.
	p, ok := packfixture.Replace(packfixture.DashPackYAML, "  variables:\n    - {name: DASH_TOKEN, prompt: A read token for the server}\n", "")
	if !ok {
		t.Fatal("the fixture pack has no variables block")
	}
	dir, err := packfixture.WriteDash(t.TempDir(), map[string]string{"pack.yaml": p})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pack.Load(dir); err != nil {
		t.Errorf("no prompt for the optional variable: %v", err)
	}

	// A required variable beside an optional one: a connection must name a
	// reference again.
	p, ok = packfixture.Replace(packfixture.DashPackYAML, "optional_variables: [DASH_TOKEN]", "variables: [DASH_USER]\n    optional_variables: [DASH_TOKEN]")
	if !ok {
		t.Fatal("the fixture pack has no optional_variables")
	}
	p, _ = packfixture.Replace(p, "  variables:\n    - {name: DASH_TOKEN", "  variables:\n    - {name: DASH_USER, prompt: The user}\n    - {name: DASH_TOKEN")
	dir, err = packfixture.WriteDash(t.TempDir(), map[string]string{"pack.yaml": p})
	if err != nil {
		t.Fatal(err)
	}
	pk, err := pack.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if pk.RequiresNoCredential() || !pk.NeedsCredential() {
		t.Errorf("with a required variable: requires none %t, needs %t", pk.RequiresNoCredential(), pk.NeedsCredential())
	}
	if req, opt, _ := pk.CredentialTakes(pack.ModeDocker); !slices.Equal(req, []string{"DASH_USER"}) || !slices.Equal(opt, []string{"DASH_TOKEN"}) {
		t.Errorf("docker mode takes %q and optionally %q", req, opt)
	}
}

// TestNoShippedPackRequiresNoCredential (D126): of the shipped packs only
// consul declares an optional variable (its token, D131) and a single-dash
// grammar (D125), so the docker-mode rule that every connection names a
// reference still holds for every other pack.
func TestNoShippedPackRequiresNoCredential(t *testing.T) {
	packs, err := pack.LoadDir(filepath.Join("..", "..", "packs"))
	if err != nil {
		t.Fatal(err)
	}
	may := map[string]bool{"consul": true}
	seen := false
	for _, p := range packs {
		if p.ID == "consul" {
			seen = true
			if !p.RequiresNoCredential() || !slices.Equal(p.Connection.Credential.OptionalVariables, []string{"CONSUL_HTTP_TOKEN"}) {
				t.Errorf("consul: requires no credential %t, optional %v", p.RequiresNoCredential(), p.Connection.Credential.OptionalVariables)
			}
		}
		if !may[p.ID] && (p.RequiresNoCredential() || len(p.Connection.Credential.OptionalVariables) > 0) {
			t.Errorf("pack %s declares optional variables; this test lists the packs that may", p.ID)
		}
		for _, ref := range p.Grammars {
			if ref.Grammar.SingleDash() != may[p.ID] {
				t.Errorf("pack %s's %s: single-dash %t; this test lists the packs that are", p.ID, ref.File, ref.Grammar.SingleDash())
			}
		}
	}
	if !seen {
		t.Error("the consul pack was not loaded")
	}
}
