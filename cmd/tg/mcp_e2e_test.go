package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/state"
)

// End-to-end tests of through real tg processes: an MCP pack whose server
// is the fake, and tg admin credential. The core in these tests uses the
// operating system's credential store, so they never set or remove an
// os_store secret: only env_file references are used here (the os_store
// path is tested in internal/core with a memory store).

const mcpPolicy = fakebackend.AllowAll + `  - name: mcp-all
    pack: fakemcp
    commands: ["echo", "crash", "write-thing"]
    targets:
      repository: ["a/b"]
`

// newMCPE2E is newE2E with the fake MCP pack beside the fake pack, its
// server's install folder in config.yaml, and a connection for it.
func newMCPE2E(t *testing.T) *e2e {
	t.Helper()
	home := t.TempDir()
	packs := filepath.Join(t.TempDir(), "packs")
	if err := fakebackend.WritePack(packs, fakebackend.PackOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := fakebackend.WriteMCPPack(packs, fakebackend.MCPPackOptions{}); err != nil {
		t.Fatal(err)
	}
	envDir := filepath.Join(home, "envfiles") // the one folder env files may be in (D60)
	if err := os.MkdirAll(envDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := fakebackend.WriteConfig(home, packs, fakebackend.MCPServerConfig(fakebackend.MCPPackID, t.TempDir()),
		fmt.Sprintf("credentials:\n  env_file_dirs: [%q]", envDir)); err != nil {
		t.Fatal(err)
	}
	if err := fakebackend.WritePolicy(home, mcpPolicy); err != nil {
		t.Fatal(err)
	}
	e := &e2e{t: t, home: home, cwd: t.TempDir()}
	t.Cleanup(e.stopCore)
	e.mustTG(0, "admin", "connection", "add", "--pack", fakebackend.MCPPackID, "--host", "api.example.test", "--reason", "e2e test setup")
	e.mustTG(0, "core", "stop")
	return e
}

// tgIn runs tg with the given standard input.
func (e *e2e) tgIn(stdin string, args ...string) (int, string, string) {
	e.t.Helper()
	cmd := e.command(args...)
	cmd.Stdin = strings.NewReader(stdin)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	if err != nil && cmd.ProcessState == nil {
		e.t.Fatal(err)
	}
	return cmd.ProcessState.ExitCode(), out.String(), errOut.String()
}

func TestE2EMCPCall(t *testing.T) {
	t.Parallel()
	e := newMCPE2E(t)
	code, out, errOut := e.tg("fakemcp", "echo", "--repo", "a/b", "--count", "3", "--filter", `{"size": 2}`)
	if code != 0 {
		t.Fatalf("echo: exit %d\n%s\n%s\ncore log:\n%s", code, out, errOut, e.coreLog())
	}
	var echo fakebackend.MCPEcho
	if err := json.Unmarshal([]byte(out), &echo); err != nil {
		t.Fatalf("stdout %q: %v", out, err)
	}
	if echo.Tool != "echo" || echo.Arguments["count"] != float64(3) || fmt.Sprint(echo.Arguments["filter"]) != "map[size:2]" {
		t.Errorf("arguments %v", echo.Arguments)
	}
	if echo.Env[fakebackend.MCPHostEnv] != "https://api.example.test" {
		t.Errorf("%s = %q", fakebackend.MCPHostEnv, echo.Env[fakebackend.MCPHostEnv])
	}
	for k, v := range echo.Env {
		if strings.Contains(v, "canary-e2e-5150") || k == state.EnvHome {
			t.Errorf("the server saw %s", k)
		}
	}
	// The same server answers the next call.
	_, out2, _ := e.tg("fakemcp", "echo", "--repo", "a/b")
	var echo2 fakebackend.MCPEcho
	if err := json.Unmarshal([]byte(out2), &echo2); err != nil || echo2.Pid != echo.Pid {
		t.Errorf("second call: pid %d, first %d (%v)", echo2.Pid, echo.Pid, err)
	}
	for _, c := range []struct {
		args []string
		want int
	}{
		{[]string{"fakemcp", "write-thing", "--repo", "a/b"}, 121},                 // a write tool never runs
		{[]string{"fakemcp", "echo", "--repo", "x/y"}, 121},                        // outside the whitelist
		{[]string{"fakemcp", "echo"}, 120},                                         // no target
		{[]string{"fakemcp", "echo", "--repo", "a/b", "--output-dir", "C:/"}, 120}, // the gateway's own flag
		{[]string{"fakemcp", "crash", "--repo", "a/b"}, 123},                       // the server dies during the call
	} {
		if code, out, errOut := e.tg(c.args...); code != c.want {
			t.Errorf("%v: exit %d, want %d\n%s%s", c.args, code, c.want, out, errOut)
		}
	}
	if !strings.Contains(e.coreLog(), "stopped during crash") {
		t.Errorf("the crash is not in the core log:\n%s", e.coreLog())
	}
	e.mustTG(0, "core", "stop")
	if s, err := os.ReadDir(filepath.Join(e.home, state.WorkDir)); err == nil && len(s) > 0 {
		t.Errorf("the core left %d entries in its work folder", len(s))
	}
}

func TestE2ECredentialCommands(t *testing.T) {
	t.Parallel()
	e := newMCPE2E(t)
	const secret = "e2e-instance-pass-8a7b6c"
	envFile := filepath.Join(e.home, "envfiles", "servers.env")
	if err := os.WriteFile(envFile, []byte("DEMO_NODE_PASSWORD="+secret+"\nOTHER=x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _ := e.mustTG(0, "admin", "credential", "add", "--provider", "env_file", "--file", envFile, "--vars", "DEMO_NODE_PASSWORD", "--reason", "e2e env file", "--json")
	var ref struct {
		ID        string
		Variables []string
	}
	if err := json.Unmarshal([]byte(out), &ref); err != nil || ref.ID == "" || strings.Join(ref.Variables, ",") != "DEMO_NODE_PASSWORD" {
		t.Fatalf("add: %s %v", out, err)
	}
	out, _ = e.mustTG(0, "admin", "credential", "list")
	if !strings.Contains(out, ref.ID) || !strings.Contains(out, "env_file") || !strings.Contains(out, "DEMO_NODE_PASSWORD") {
		t.Errorf("list: %s", out)
	}
	// set reads the secret from standard input; an env_file reference keeps
	// no secret in the store, so the core refuses it, and nothing echoes it.
	code, so, se := e.tgIn(secret+"\n", "admin", "credential", "set", ref.ID, "DEMO_NODE_PASSWORD", "--reason", "e2e set a secret")
	if code != exitFailed || !strings.Contains(se, "provider_has_no_store") && !strings.Contains(se, "only an os_store reference") {
		t.Errorf("set on env_file: exit %d\n%s%s", code, so, se)
	}
	if strings.Contains(so+se, secret) {
		t.Error("set printed the secret")
	}
	if code, _, se := e.tgIn("", "admin", "credential", "set", ref.ID, "DEMO_NODE_PASSWORD", "--reason", "e2e set a secret"); code != exitUsage || !strings.Contains(se, "no secret on standard input") {
		t.Errorf("set with no input: %d %s", code, se)
	}
	if code, _, _ := e.tgIn(secret, "admin", "credential", "set", ref.ID, "DEMO_NODE_PASSWORD"); code != exitUsage {
		t.Errorf("set with no reason: %d", code)
	}
	if code, _, _ := e.tgIn(secret, "admin", "credential", "set", ref.ID, "DEMO_NODE_PASSWORD", secret, "--reason", "e2e set a secret"); code != exitUsage {
		t.Errorf("set with the secret as an argument: %d", code)
	}
	// The connection uses the reference: the server gets the variable.
	e.mustTG(0, "admin", "connection", "update", fakebackend.MCPPackID, "--credential", ref.ID, "--reason", "e2e use the env file")
	// The echo holds the server's environment, secret included: on a
	// failure only the exit code and standard error are shown.
	code, out, se = e.tg("fakemcp", "echo", "--repo", "a/b")
	if code != 0 {
		t.Fatalf("echo with the credential: exit %d, %d bytes of output\n%s", code, len(out), se)
	}
	var echo fakebackend.MCPEcho
	if err := json.Unmarshal([]byte(out), &echo); err != nil || echo.Env["DEMO_NODE_PASSWORD"] != secret {
		t.Errorf("the env file's variable did not reach the server (%v)", err)
	}
	if _, ok := echo.Env["OTHER"]; ok {
		t.Error("a variable the reference does not name reached the server")
	}
	// A reference in use cannot be removed.
	if code, _, se := e.tg("admin", "credential", "remove", ref.ID, "--reason", "e2e remove it"); code != exitFailed || !strings.Contains(se, "credential_in_use") && !strings.Contains(se, "uses it") {
		t.Errorf("remove in use: %d %s", code, se)
	}
	e.mustTG(0, "admin", "connection", "disable", fakebackend.MCPPackID, "--reason", "e2e disable it")
	out, _ = e.mustTG(0, "admin", "credential", "remove", ref.ID, "--reason", "e2e remove it")
	if !strings.Contains(out, "removed:") || strings.Contains(out, "removed:    -") {
		t.Errorf("remove: %s", out)
	}
	e.mustTG(0, "core", "stop")
	for _, name := range []string{state.CoreLog, state.DBFile} {
		data, _ := os.ReadFile(filepath.Join(e.home, name))
		if bytes.Contains(data, []byte(secret)) {
			t.Errorf("%s holds the secret", name)
		}
	}
}

func TestReadSecret(t *testing.T) {
	var prompt bytes.Buffer
	for in, want := range map[string]string{"abc\n": "abc", "abc\r\n": "abc", "abc": "abc", "a b\n": "a b"} {
		got, err := readSecret(strings.NewReader(in), &prompt, "X")
		if err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, in := range []string{"", "\n", strings.Repeat("x", maxSecretInput+1)} {
		if _, err := readSecret(strings.NewReader(in), &prompt, "X"); err == nil {
			t.Errorf("%.20q was taken", in)
		}
	}
	if prompt.Len() != 0 {
		t.Errorf("a pipe was prompted: %q", prompt.String())
	}
}
