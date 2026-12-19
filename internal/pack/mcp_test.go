package pack_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/pack"
)

// TestMCPPackValidation changes one thing in the fake MCP pack and
// checks that loading fails with a message naming the field: everything an
// MCP pack adds is checked, and a CLI pack cannot use it.
func TestMCPPackValidation(t *testing.T) {
	base := t.TempDir()
	if err := fakebackend.WriteMCPPack(base, fakebackend.MCPPackOptions{RequireKey: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := pack.Load(filepath.Join(base, fakebackend.MCPPackID)); err != nil {
		t.Fatalf("the fake MCP pack does not load: %v", err)
	}
	tests := []struct {
		name, file, old, new, want string
	}{
		{"no tool", "grammar.yaml", "    tool: echo\n", "", "tool: is required in an MCP pack"},
		{"bad tool name", "grammar.yaml", "tool: echo\n", "tool: \"e cho\"\n", "is not an MCP tool name"},
		{"tool twice", "grammar.yaml", "tool: structured\n", "tool: echo\n", "one command per tool"},
		{"an argument", "grammar.yaml", "    use: [repo]\n    flags:\n      - {long: --label",
			"    use: [repo]\n    arguments:\n      - {name: x, type: string}\n    flags:\n      - {long: --label", "takes flags only"},
		{"cached", "grammar.yaml", "    tool: structured\n", "    tool: structured\n    cache_seconds: 30\n", "not cached"},
		{"two flags one property", "grammar.yaml", "{long: --count, type: int", "{long: --count, property: mode, type: int", "fill the same property"},
		{"bad property", "grammar.yaml", "property: output_folder", "property: \"9x\"", "not a property name"},
		{"gateway flag with no value", "grammar.yaml", "gateway_only: true, gateway_value: work_folder}\n  - path: structured", "gateway_only: true}\n  - path: structured", "says what the gateway sets it to"},
		{"unknown gateway value", "grammar.yaml", "gateway_value: work_folder}\n  - path: structured", "gateway_value: home}\n  - path: structured", "is not work_folder"},
		{"gateway value without gateway_only", "grammar.yaml", "type: string, gateway_only: true, gateway_value: work_folder}\n  - path: structured", "type: string, gateway_value: work_folder}\n  - path: structured", "only a gateway_only flag"},
		{"json without schema", "grammar.yaml", ", json_schema: {type: object}", "", "needs json_schema"},
		{"json not free-form", "grammar.yaml", "json_schema: {type: object}, free_form: true}", "json_schema: {type: object}}", "must be free_form"},
		{"json bad type name", "grammar.yaml", "json_schema: {type: object}", "json_schema: {type: int}", "is not one of object"},
		{"json repeatable", "grammar.yaml", "{long: --filter, type: json", "{long: --filter, repeatable: true, type: json", "cannot be repeatable"},
		{"schema on a string", "grammar.yaml", "{long: --mode, type: enum, values: [a, b]}", "{long: --mode, type: string, json_schema: {type: string}}", "only for type json"},
		{"nested schema", "grammar.yaml", "json_schema: {type: object}", "json_schema: {type: object, properties: {a: {type: string}}}", "unknown field"},
		{"number type", "grammar.yaml", "{long: --count, type: int", "{long: --count, type: number", "is not one of"},
		{"required flag", "grammar.yaml", "{long: --verbose, type: bool}", "{long: --verbose, type: bool, required: true}", "not repeated in the grammar"},
		{"unknown transport", "pack.yaml", "transport: stdio", "transport: sse", "legacy HTTP with SSE is not supported"},
		{"http without block", "pack.yaml", "transport: stdio", "transport: http", "is required for transport http"},
		{"program with a folder", "pack.yaml", "command: fakebk", "command: ../fakebk", "must be a program name"},
		{"script outside", "pack.yaml", "  args: [mcp]\n", "  script: ../evil.js\n  args: [mcp]\n", "inside the server's install folder"},
		{"empty argument", "pack.yaml", "args: [mcp]", "args: [mcp, \"\"]", "holds no control character"},
		{"long start", "pack.yaml", "start_seconds: 30", "start_seconds: 9999", "start_seconds"},
		{"bad scheme", "pack.yaml", "scheme: https", "scheme: ftp", "is not https or http"},
		{"credential set by the pack", "pack.yaml", "    NO_COLOR: \"1\"\n", "    NO_COLOR: \"1\"\n    FAKE_API_KEY: x\n", "only the connection's credential reference fills it"},
		{"pattern credential passed", "pack.yaml", "  never:\n", "  pass: [DEMO_DB_PASSWORD]\n  never:\n", "only the connection's credential reference fills it"},
		{"never names a credential", "pack.yaml", "    - FAKE_TARGET\n", "    - FAKE_TARGET\n    - DEMO_X_PASSWORD\n", "a variable is one or the other"},
		{"host env is a credential", "pack.yaml", "env: FAKE_MCP_URL", "env: FAKE_API_KEY", "also a credential variable"},
		{"pattern without suffix", "pack.yaml", "suffix: \"_PASSWORD\"", "suffix: \"\"", "must be the end of a variable name"},
		{"PATH as a credential", "pack.yaml", "variables: [FAKE_API_KEY]", "variables: [FAKE_API_KEY, PATH]", "PATH is never a credential"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), fakebackend.MCPPackID)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			for _, f := range []string{"pack.yaml", "grammar.yaml", "tests.yaml"} {
				data, err := os.ReadFile(filepath.Join(base, fakebackend.MCPPackID, f))
				if err != nil {
					t.Fatal(err)
				}
				text := string(data)
				if f == tc.file {
					if !strings.Contains(text, tc.old) {
						t.Fatalf("%s does not hold %q", f, tc.old)
					}
					text = strings.Replace(text, tc.old, tc.new, 1)
				}
				if err := os.WriteFile(filepath.Join(dir, f), []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			_, err := pack.Load(dir)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want %q", err, tc.want)
			}
		})
	}
}

// TestMCPFieldsRefusedInCLIPacks: tool, property and gateway_value belong to
// MCP packs; a CLI pack's credential variables follow the MCP rules.
func TestMCPFieldsRefusedInCLIPacks(t *testing.T) {
	base := t.TempDir()
	if err := fakebackend.WritePack(base, fakebackend.PackOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ file, old, new, want string }{
		{"grammar.yaml", "  - path: show\n", "  - path: show\n    tool: show\n", "is only for MCP packs"},
		{"grammar.yaml", "{long: --stderr, type: string}", "{long: --stderr, property: err, type: string}", "only for MCP packs"},
		// A CLI pack may declare credential variables,
		// with the MCP rules: never the variable the gateway fills itself
		// in Docker mode, and nothing else set in local mode.
		{"pack.yaml", "      secret_env: FAKE_TOKEN\n", "      secret_env: FAKE_TOKEN\n    variables: [FAKE_TOKEN]\n", "is also a credential variable"},
		{"pack.yaml", "    host: {}\n    isolated:", "    host: {GH_X: \"1\"}\n    variables: [FAKE_KEY]\n    isolated:", "sets nothing in local mode beyond them"},
		{"pack.yaml", "      secret_env: FAKE_TOKEN\nenvironment:\n  set:\n", "      secret_env: FAKE_TOKEN\n    variables: [FAKE_KEY]\nenvironment:\n  set:\n    FAKE_KEY: x\n",
			"only the connection's credential reference fills it"},
	} {
		dir := filepath.Join(t.TempDir(), "fake")
		_ = os.MkdirAll(dir, 0o755)
		for _, f := range []string{"pack.yaml", "grammar.yaml", "tests.yaml"} {
			data, _ := os.ReadFile(filepath.Join(base, "fake", f))
			text := string(data)
			if f == c.file {
				if !strings.Contains(text, c.old) {
					t.Fatalf("%s does not hold %q", f, c.old)
				}
				text = strings.Replace(text, c.old, c.new, 1)
			}
			_ = os.WriteFile(filepath.Join(dir, f), []byte(text), 0o644)
		}
		if _, err := pack.Load(dir); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %q", c.new, err, c.want)
		}
	}
}

func TestCredentialVariable(t *testing.T) {
	p := &pack.Pack{Connection: pack.Connection{Credential: pack.Credential{Variables: []string{"SVC_TOKEN"},
		VariablePatterns: []pack.VariablePattern{{Prefix: "DEMO_", Suffix: "_PASSWORD"}}}}}
	for name, want := range map[string]bool{"SVC_TOKEN": true, "DEMO_SVC_PASSWORD": true, "DEMO_PASSWORD": false, "DEMO_X_PASSWORDS": false,
		"SVC_URL": false, "_SVC_PASSWORD": false, "PATH": false} {
		if got := p.CredentialVariable(name); got != want {
			t.Errorf("%s: %t, want %t", name, got, want)
		}
	}
}
