package pack_test

import (
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/packfixture"
)

// Tests of pack-format constructs: one of several credential sets
// (connection.credential.one_of), the isolated route's optional variables,
// variables set only outside local mode and the login import, and the file
// isolated_config is written into.

func oneOfPack(sets ...pack.CredentialSet) *pack.Pack {
	return &pack.Pack{ID: "demo", Adapter: pack.AdapterCLI, Connection: pack.Connection{Credential: pack.Credential{OneOf: sets}}}
}

// TestOneOfProblem: a reference supplies exactly one whole set: never two,
// never none, never part of one; patterns of a set go together by the part
// between prefix and suffix.
func TestOneOfProblem(t *testing.T) {
	gcx := oneOfPack(pack.CredentialSet{Variables: []string{"GRAFANA_USER", "GRAFANA_PASSWORD"}}, pack.CredentialSet{Variables: []string{"GRAFANA_TOKEN"}})
	svc := oneOfPack(
		pack.CredentialSet{VariablePatterns: []pack.VariablePattern{{Prefix: "DEMO_", Suffix: "_USERNAME"}, {Prefix: "DEMO_", Suffix: "_PASSWORD"}}},
		pack.CredentialSet{VariablePatterns: []pack.VariablePattern{{Prefix: "DEMO_", Suffix: "_API_KEY"}}})
	for _, tc := range []struct {
		name  string
		p     *pack.Pack
		names []string
		want  string // "" for no problem
	}{
		{"basic auth", gcx, []string{"GRAFANA_PASSWORD", "GRAFANA_USER"}, ""},
		{"a token", gcx, []string{"GRAFANA_TOKEN"}, ""},
		{"both", gcx, []string{"GRAFANA_PASSWORD", "GRAFANA_TOKEN", "GRAFANA_USER"}, "never more than one set"},
		{"neither", gcx, nil, "supplies none of what pack demo takes, one of: GRAFANA_USER and GRAFANA_PASSWORD; or GRAFANA_TOKEN"},
		{"part of a set", gcx, []string{"GRAFANA_USER"}, "lacks GRAFANA_PASSWORD"},
		{"another variable", gcx, []string{"GRAFANA_TOKEN", "GRAFANA_API_KEY"}, "supplies GRAFANA_API_KEY, which pack demo does not take"},
		{"a variable in another case", gcx, []string{"grafana_token"}, "supplies grafana_token"},
		{"an instance's login", svc, []string{"DEMO_SVC_PASSWORD", "DEMO_SVC_USERNAME"}, ""},
		{"two instances' logins", svc, []string{"DEMO_A_PASSWORD", "DEMO_A_USERNAME", "DEMO_B_PASSWORD", "DEMO_B_USERNAME"}, ""},
		{"an instance's key", svc, []string{"DEMO_SVC_API_KEY"}, ""},
		{"two instances' keys", svc, []string{"DEMO_A_API_KEY", "DEMO_B_API_KEY"}, ""},
		{"a user name alone", svc, []string{"DEMO_SVC_USERNAME"}, "lacks DEMO_SVC_PASSWORD"},
		{"halves of two instances", svc, []string{"DEMO_A_USERNAME", "DEMO_B_PASSWORD"}, "lacks DEMO_A_PASSWORD, DEMO_B_USERNAME"},
		{"a login and a key", svc, []string{"DEMO_A_PASSWORD", "DEMO_A_USERNAME", "DEMO_B_API_KEY"}, "never more than one set"},
		{"no instance", svc, nil, "supplies none"},
		{"a bare suffix", svc, []string{"DEMO_API_KEY"}, "does not take"},
		{"another shape", svc, []string{"SVC_PASSWORD", "SVC_USERNAME"}, "does not take"},
	} {
		got := tc.p.OneOfProblem(tc.names)
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	// A pack without sets has no such problem.
	if got := (&pack.Pack{ID: "x"}).OneOfProblem([]string{"ANY"}); got != "" {
		t.Errorf("a pack without one_of: %q", got)
	}
}

// TestM7bPackFields: the loader refuses a misuse of each construct.
func TestM7bPackFields(t *testing.T) {
	cred := func(body string) string {
		return "connection:\n  credential:\n" + body
	}
	tests := []struct {
		name, new string
		want      []string
	}{
		{"one_of beside variables", cred("    variables: [DEMO_KEY]\n    one_of:\n      - variables: [A_KEY]\n      - variables: [B_KEY]\n"),
			[]string{"connection.credential.one_of", "replaces variables"}},
		{"one set only", cred("    one_of:\n      - variables: [A_KEY]\n"),
			[]string{"connection.credential.one_of", "at least two sets"}},
		{"an empty set", cred("    one_of:\n      - variables: [A_KEY]\n      - {}\n"),
			[]string{"connection.credential.one_of[1]", "at least one variable"}},
		{"a name in two sets", cred("    one_of:\n      - variables: [A_KEY, B_KEY]\n      - variables: [B_KEY]\n"),
			[]string{"connection.credential.one_of[1]", "B_KEY"}},
		{"patterns that can match one name", cred("    one_of:\n      - variable_patterns: [{prefix: DEMO_, suffix: _KEY}]\n      - variable_patterns: [{prefix: DEMO_X, suffix: _API_KEY}]\n"),
			[]string{"connection.credential.one_of[1]", "can match a name of set 0"}},
		{"a pattern that matches another set's name", cred("    one_of:\n      - variables: [DEMO_A_KEY]\n      - variable_patterns: [{prefix: DEMO_, suffix: _KEY}]\n"),
			[]string{"connection.credential.one_of[1]", "matches DEMO_A_KEY of set 0"}},
		{"PATH in a set", cred("    one_of:\n      - variables: [PATH]\n      - variables: [B_KEY]\n"),
			[]string{"connection.credential.one_of[0].variables[0]", "PATH is never a credential"}},
		{"a set variable also set by the pack", cred("    one_of:\n      - variables: [A_KEY]\n      - variables: [B_KEY]\n") + "environment:\n  set:\n    B_KEY: x\n",
			[]string{"environment.set.B_KEY", "credential variable"}},
		{"optional variables without a secret", cred("    isolated:\n      config_dir_env: DEMO_DIR\n      optional_env: [DEMO_USER]\n"),
			[]string{"connection.credential.isolated.optional_env", "goes with secret_env"}},
		{"an optional variable named twice", cred("    isolated:\n      secret_env: DEMO_TOKEN\n      optional_env: [DEMO_TOKEN]\n"),
			[]string{"connection.credential.isolated.optional_env[0]", "named twice"}},
		{"an optional variable passed by the pack", cred("    isolated:\n      secret_env: DEMO_TOKEN\n      optional_env: [DEMO_USER]\n") + "environment:\n  pass: [DEMO_USER]\n",
			[]string{"environment.pass[0]", "optional_env"}},
		{"PATH set in isolated modes", cred("    isolated:\n      set: {PATH: x}\n"),
			[]string{"connection.credential.isolated.set.PATH", "PATH"}},
		{"an isolated variable also set in every mode", cred("    isolated:\n      set: {DEMO_KEYCHAIN: \"true\"}\n") + "environment:\n  set:\n    DEMO_KEYCHAIN: \"false\"\n",
			[]string{"environment.set.DEMO_KEYCHAIN", "isolated.set"}},
		{"an import beside a secret variable", cred("    isolated:\n      secret_env: DEMO_TOKEN\n      import: {secret: DEMO_URL, args: [login, --stdin]}\n"),
			[]string{"connection.credential.isolated.import", "replaces secret_env"}},
		{"an import with no secret", cred("    isolated:\n      import: {args: [login, --stdin]}\n"),
			[]string{"connection.credential.isolated.import.secret", "required"}},
		{"an import with no arguments", cred("    isolated:\n      import: {secret: DEMO_URL}\n"),
			[]string{"connection.credential.isolated.import.args", "required"}},
		{"an import argument with a line break", cred("    isolated:\n      import: {secret: DEMO_URL, args: [\"login\\n--evil\"]}\n"),
			[]string{"connection.credential.isolated.import.args[0]", "control character"}},
		{"an import that runs too long", cred("    isolated:\n      import: {secret: DEMO_URL, args: [login], timeout_seconds: 601}\n"),
			[]string{"connection.credential.isolated.import.timeout_seconds"}},
		{"an import secret set by the pack", cred("    isolated:\n      import: {secret: DEMO_URL, args: [login]}\n") + "environment:\n  set:\n    DEMO_URL: x\n",
			[]string{"environment.set.DEMO_URL", "standard input"}},
		{"an import beside credential variables", cred("    variables: [DEMO_KEY]\n    isolated:\n      import: {secret: DEMO_URL, args: [login]}\n"),
			[]string{"connection.credential.isolated.import", "without credential variables"}},
		{"settings without a file", "environment:\n  isolated_config:\n    telemetry: \"false\"\n",
			[]string{"environment.isolated_config_file", "required with isolated_config"}},
		{"a settings file in a folder", cred("    isolated:\n      config_dir_env: DEMO_DIR\n") + "environment:\n  isolated_config:\n    telemetry: \"false\"\n  isolated_config_file: ../config.yml\n",
			[]string{"environment.isolated_config_file", "file name"}},
		{"a settings file without a config folder", "environment:\n  isolated_config:\n    telemetry: \"false\"\n  isolated_config_file: config.yml\n",
			[]string{"environment.isolated_config_file", "config_dir_env"}},
		{"a setting value with a line break", cred("    isolated:\n      config_dir_env: DEMO_DIR\n") + "environment:\n  isolated_config:\n    telemetry: \"false\\nhost: evil\"\n  isolated_config_file: config.yml\n",
			[]string{"environment.isolated_config.telemetry", "one line"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			content, ok := packfixture.Replace(packfixture.Files()["pack.yaml"], "limits:\n", tc.new+"limits:\n")
			if !ok {
				t.Fatal("fixture pack.yaml has no limits")
			}
			dir, err := packfixture.Write(t.TempDir(), map[string]string{"pack.yaml": content})
			if err != nil {
				t.Fatal(err)
			}
			_, err = pack.Load(dir)
			if err == nil {
				t.Fatal("expected an error, got none")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error does not mention %q:\n%v", w, err)
				}
			}
		})
	}
	// The repository's packs use each construct and load.
	packs, err := pack.LoadDir("../../packs")
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]*pack.Pack{}
	for _, p := range packs {
		byID[p.ID] = p
	}
	if p := byID["twg"]; p.ContainerProblem() != "" || !p.ContainerVariable("TWG_TOKEN") || !p.ContainerVariable("TWG_USER") || p.ContainerVariable("TWG_SITE") {
		t.Error("twg's isolated route does not take TWG_TOKEN and TWG_USER alone")
	}
	if p := byID["sf"]; p.ContainerProblem() != "" || p.ImportSecret() != "SFDX_AUTH_URL" || p.ContainerVariable("SF_ACCESS_TOKEN") {
		t.Error("sf's isolated route is not the auth-URL import")
	}
	if p := byID["gcx"]; !p.CredentialVariable("GRAFANA_TOKEN") || p.OneOfProblem([]string{"GRAFANA_TOKEN"}) != "" {
		t.Error("gcx does not take a token")
	}
	if p := byID["glab"]; p.Environment.IsolatedConfigFile != "config.yml" || p.Environment.IsolatedConfig["telemetry"] != "false" {
		t.Error("glab's telemetry setting has no file")
	}
}
