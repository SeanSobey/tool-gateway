package pack_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/pack"
)

// TestCLIPackFields checks what added to the format:
// required flags, at_files, camel-case long names and CLI credential
// variables, each with what the loader refuses.
func TestCLIPackFields(t *testing.T) {
	base := t.TempDir()
	if err := fakebackend.WritePack(base, fakebackend.PackOptions{}); err != nil {
		t.Fatal(err)
	}
	edit := func(t *testing.T, file string, pairs ...string) (*pack.Pack, error) {
		t.Helper()
		dir := filepath.Join(t.TempDir(), "fake")
		_ = os.MkdirAll(dir, 0o755)
		for _, f := range []string{"pack.yaml", "grammar.yaml", "tests.yaml"} {
			data, _ := os.ReadFile(filepath.Join(base, "fake", f))
			text := string(data)
			for i := 0; f == file && i+1 < len(pairs); i += 2 {
				if !strings.Contains(text, pairs[i]) {
					t.Fatalf("%s does not hold %q", f, pairs[i])
				}
				text = strings.Replace(text, pairs[i], pairs[i+1], 1)
			}
			_ = os.WriteFile(filepath.Join(dir, f), []byte(text), 0o644)
		}
		return pack.Load(dir)
	}
	for _, c := range []struct{ name, file, old, new, want string }{
		{"a required forbidden flag", "grammar.yaml", "{long: --web, short: -w, type: bool, forbidden: Opens a browser.}",
			"{long: --web, short: -w, type: bool, forbidden: Opens a browser., required: true}", "cannot be required"},
		{"a required gateway flag", "grammar.yaml", "{long: --host, type: string, gateway_only: true}",
			"{long: --host, type: string, gateway_only: true, required: true}", "cannot be required"},
		{"a long name starting with a capital", "grammar.yaml", "{long: --stderr, type: string}", "{long: --Stderr, type: string}", "must be -- followed by"},
		{"a long name with an underscore", "grammar.yaml", "{long: --stderr, type: string}", "{long: --std_err, type: string}", "must be -- followed by"},
		{"at_files is a bool", "grammar.yaml", "pack: fake\n", "pack: fake\nat_files: maybe\n", "at_files"},
		// The Java launch form (D61).
		{"a main class with a slash", "pack.yaml", "  linux: fakebk\n", "  linux: fakebk\n  java: {wrapper_dir: bin, class_path: lib, main_class: org/x/Main}\n", "not a Java class name"},
		{"a main class that is a switch", "pack.yaml", "  linux: fakebk\n", "  linux: fakebk\n  java: {wrapper_dir: bin, class_path: lib, main_class: -jar}\n", "not a Java class name"},
		{"a class path with a wildcard", "pack.yaml", "  linux: fakebk\n", "  linux: fakebk\n  java: {wrapper_dir: bin, class_path: 'lib/*', main_class: x.Main}\n", "no wildcard"},
		{"a class path outside the install", "pack.yaml", "  linux: fakebk\n", "  linux: fakebk\n  java: {wrapper_dir: bin, class_path: ../lib, main_class: x.Main}\n", "relative folder inside"},
		{"a wrapper folder with a slash", "pack.yaml", "  linux: fakebk\n", "  linux: fakebk\n  java: {wrapper_dir: a/bin, class_path: lib, main_class: x.Main}\n", "one folder name"},
		{"java and a script", "pack.yaml", "  linux: fakebk\n", "  linux: fakebk\n  java: {wrapper_dir: bin, class_path: lib, main_class: x.Main}\n  script: {linux: {interpreter: node, path: a.js}}\n", "not both"},
		// environment.gateway.
		{"an unknown gateway value", "pack.yaml", "environment:\n", "environment:\n  gateway: {FAKE_CONFIG: work_folder}\n", "is not empty_config"},
		{"a gateway value also never", "pack.yaml", "environment:\n", "environment:\n  gateway: {FAKE_TOKEN: empty_config}\n", "may not be set by the gateway"},
		{"a gateway value also set", "pack.yaml", "environment:\n", "environment:\n  gateway: {PAGER: empty_config}\n", "PAGER may not be set by the pack"},
		// container: a refusal needs its reason, on one line.
		{"a container block without a reason", "pack.yaml", "environment:\n", "container: {}\nenvironment:\n", "container.refused"},
		{"a blank container reason", "pack.yaml", "environment:\n", "container: {refused: \"  \"}\nenvironment:\n", "container.refused"},
		{"a container reason on two lines", "pack.yaml", "environment:\n", "container: {refused: \"a\\nb\"}\nenvironment:\n", "one line"},
		{"an unknown container field", "pack.yaml", "environment:\n", "container: {refused: x, allowed: true}\nenvironment:\n", "allowed"},
		// The pack's own probe limit (executable.version.probe_seconds).
		{"a negative probe limit", "pack.yaml", "  version:\n", "  version:\n    probe_seconds: -1\n", "executable.version.probe_seconds: -1 is out of range"},
		{"a probe limit above the maximum", "pack.yaml", "  version:\n", "  version:\n    probe_seconds: 121\n", "executable.version.probe_seconds: 121 is out of range"},
		{"a probe limit that is not a number", "pack.yaml", "  version:\n", "  version:\n    probe_seconds: slow\n", "probe_seconds"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if _, err := edit(t, c.file, c.old, c.new); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("got %v, want %q", err, c.want)
			}
		})
	}
	// What loads: a camel-case long name, a required flag, at_files (set on
	// every flag and argument), and credential variables in a CLI pack.
	p, err := edit(t, "grammar.yaml", "{long: --stderr, type: string}", "{long: --stdErr, type: string, required: true}")
	if err != nil {
		t.Fatal(err)
	}
	g, _ := p.Grammar()
	if f := g.FindCommand("echo").FlagByLong("--stdErr"); f == nil || !f.Required {
		t.Errorf("the camel-case required flag: %+v", f)
	}
	p, err = edit(t, "grammar.yaml", "pack: fake\n", "pack: fake\nat_files: true\n")
	if err != nil {
		t.Fatal(err)
	}
	g, _ = p.Grammar()
	for _, cmd := range g.Commands {
		for _, f := range cmd.AllFlags {
			if !f.NoAtPrefix {
				t.Errorf("%s %s: at_files not set", cmd.Path, f.Long)
			}
		}
		for _, a := range cmd.Arguments {
			if !a.NoAtPrefix {
				t.Errorf("%s argument %s: at_files not set", cmd.Path, a.Name)
			}
		}
	}
	p, err = edit(t, "pack.yaml", "    host: {}\n    isolated:", "    variables: [FAKE_KEY]\n    variable_patterns: [{prefix: FAKE_, suffix: _PASS}]\n    isolated:")
	if err != nil {
		t.Fatal(err)
	}
	if !p.HasCredentialVariables() || !p.CredentialVariable("FAKE_KEY") || !p.CredentialVariable("FAKE_DB_PASS") || p.CredentialVariable("FAKE_TOKEN") {
		t.Errorf("CLI credential variables: %+v", p.Connection.Credential)
	}
	plain, err := edit(t, "pack.yaml", "  credential:\n", "  credential:\n")
	if err != nil {
		t.Fatal(err)
	}
	if plain.HasCredentialVariables() {
		t.Error("a CLI pack without variables takes credentials")
	}
	// A Java pack may not set or pass what would add JVM switches, class
	// path entries or pick another JDK (D61); a good Java form loads.
	javaBlock := "  linux: fakebk\n  java: {wrapper_dir: bin, class_path: lib, main_class: org.example.cli.Main}\n"
	for _, k := range pack.JavaEnvironment {
		if _, err := edit(t, "pack.yaml", "  linux: fakebk\n", javaBlock, "    PAGER: \"cat\"\n", "    PAGER: \"cat\"\n    "+k+": x\n"); err == nil || !strings.Contains(err.Error(), "D61") {
			t.Errorf("a Java pack setting %s: %v", k, err)
		}
	}
	jp, err := edit(t, "pack.yaml", "  linux: fakebk\n", javaBlock)
	if err != nil || jp.Executable.Java == nil || jp.Executable.Java.MainClass != "org.example.cli.Main" {
		t.Errorf("a Java form: %v", err)
	}
	// A CLI pack whose connections take secrets is never cached: a cached result could outlive its credential.
	if _, err := edit(t, "pack.yaml", "    host: {}\n    isolated:", "    variables: [FAKE_KEY]\n    isolated:"); err != nil {
		t.Fatal(err)
	}
	base2 := t.TempDir()
	if err := fakebackend.WritePack(base2, fakebackend.PackOptions{CacheSeconds: 30}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(base2, "fake", "pack.yaml"))
	_ = os.WriteFile(filepath.Join(base2, "fake", "pack.yaml"), []byte(strings.Replace(string(data), "    host: {}\n    isolated:", "    variables: [FAKE_KEY]\n    isolated:", 1)), 0o644)
	if _, err := pack.Load(filepath.Join(base2, "fake")); err == nil || !strings.Contains(err.Error(), "is not cached") {
		t.Errorf("a cached command in a pack with credential variables: %v", err)
	}
	// A probe limit inside the bounds loads; none is the default.
	for _, c := range []struct {
		text string
		want time.Duration
	}{{"", 7 * time.Second}, {"    probe_seconds: 1\n", time.Second}, {"    probe_seconds: 60\n", time.Minute}, {"    probe_seconds: 120\n", 2 * time.Minute}} {
		lp, err := edit(t, "pack.yaml", "  version:\n", "  version:\n"+c.text)
		if err != nil {
			t.Fatalf("%q: %v", c.text, err)
		}
		if got := lp.Executable.Version.Limit(7 * time.Second); got != c.want {
			t.Errorf("%q: limit %s, want %s", c.text, got, c.want)
		}
	}
	// environment.gateway loads for a CLI pack.
	gp, err := edit(t, "pack.yaml", "environment:\n", "environment:\n  gateway: {FAKE_CONFIG: empty_config}\n")
	if err != nil || gp.Environment.Gateway["FAKE_CONFIG"] != pack.GatewayEnvEmptyConfig {
		t.Errorf("environment.gateway: %v", err)
	}
}
