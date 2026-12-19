package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/credential"
	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Tests of MCP servers as backends (the fake MCP server over stdio and
// streamable HTTP), their supervision and the credential providers, on the
// fake. No real server, store or network is used: the core's credential store is a credential.Memory.

// Invented secrets. Tests check they reach only the server's environment.
const (
	secretKey   = "fake-api-key-7f3a9c2e"
	secretOther = "other-api-key-41d8b0aa"
	secretPass  = "instance-pass-90c1e5f7"
)

type m5Options struct {
	mcp fakebackend.MCPPackOptions
}

// newM5Env starts a core with the fake CLI pack and the fake MCP pack.
func newM5Env(t *testing.T, o m5Options) *env {
	t.Helper()
	dir := t.TempDir()
	packs := filepath.Join(dir, "packs")
	if err := fakebackend.WritePack(packs, fakebackend.PackOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := fakebackend.WriteMCPPack(packs, o.mcp); err != nil {
		t.Fatal(err)
	}
	install := func(name, script string) string {
		d := filepath.Join(dir, "servers", name)
		if err := os.MkdirAll(filepath.Join(d, filepath.Dir(script)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, script), []byte("// never run: the fake stands in for node\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return d
	}
	cfg := "mcp_servers:\n" + fmt.Sprintf("  fakemcp: {dir: %q, version: \"1.2.3\"}\n", filepath.ToSlash(install("fakemcp", "README")))
	envDir := filepath.Join(dir, "envfiles")
	if err := os.MkdirAll(envDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg += fmt.Sprintf("credentials:\n  env_file_dirs: [%q]\n", filepath.ToSlash(envDir)) // forward slashes, as config.yaml writes them
	if err := fakebackend.WriteConfig(dir, packs, strings.TrimRight(cfg, "\n")); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, dir: dir, packs: packs, envDir: envDir}
	e.start(nil)
	e.tenant = e.core.LocalPerson().DefaultTenantID
	ids := []string{fakebackend.MCPPackID}
	for _, id := range ids {
		if ps := e.core.byID[id]; ps == nil || ps.view().exeErr != nil || e.hostVersion(id) == "" {
			t.Fatalf("the %s pack did not load: %+v\n%s", id, ps, e.logs.String())
		}
	}
	return e
}

// credRef adds a credential reference to a tenant, as the admin API would,
// and returns its id.
func (e *env) credRef(tenantID, provider, locator string, vars ...string) string {
	e.t.Helper()
	c := &storage.CredentialRef{ID: ids.New(), Provider: provider, Locator: locator, Variables: vars}
	if provider == storage.ProviderOSStore {
		c.Locator = credential.Target(c.ID, "")
	}
	e.write(func(tx storage.Tx) error { return tx.Tenant(tenantID).InsertCredentialRef(c) })
	return c.ID
}

// mcpConnection adds an active connection of an MCP pack, pinned to the
// version config.yaml names.
func (e *env) mcpConnection(tenantID, packID, host, envID, credID string) *storage.Connection {
	e.t.Helper()
	if credID == "" {
		credID = e.credRef(tenantID, storage.ProviderHost, "host")
	}
	conn := &storage.Connection{ID: ids.New(), PackID: packID, EnvironmentID: envID, Name: packID + "-" + ids.New()[20:], UpstreamURL: host,
		CredentialRefID: credID, BackendVersionID: e.hostVersion(packID), Status: storage.StatusActive,
		LastHealthStatus: storage.HealthNotChecked, CreatedAt: time.Now()}
	e.write(func(tx storage.Tx) error { return tx.Tenant(tenantID).InsertConnection(conn) })
	return conn
}

// enableMCP reviews every command of a pack, enables the reads in the
// tenant (a write or a command that prints a credential is refused, 409),
// and allows the whole pack in the tenant's policy.
func (e *env) enableMCP(tenantID, packID string) {
	e.t.Helper()
	tp := "/tenants/" + tenantID
	var cmds struct {
		Items []struct {
			ID, Path, Operation string
			ExposesCredentials  bool   `json:"exposes_credentials"`
			ReviewState         string `json:"review_state"`
		} `json:"items"`
	}
	_ = json.Unmarshal(e.apiOK(alex, 200, "GET", tp+"/commands?pack_id="+packID+"&limit=200", nil), &cmds)
	if len(cmds.Items) == 0 {
		e.t.Fatalf("no %s commands", packID)
	}
	for _, c := range cmds.Items {
		if c.ReviewState != storage.ReviewReviewed {
			e.apiOK(alex, 200, "POST", "/commands/"+c.ID+"/review", map[string]string{})
		}
		path := tp + "/command-settings/" + packID + "/" + strings.ReplaceAll(c.Path, " ", "%20")
		if c.Operation != "read" || c.ExposesCredentials {
			e.apiCode(alex, 409, "operation_not_available", "PUT", path, map[string]any{"enabled": true})
			continue
		}
		e.apiOK(alex, 200, "PUT", path, map[string]any{"enabled": true})
	}
	e.apiOK(alex, 201, "POST", tp+"/policy/rules", ruleBody("allow", packID, "*"))
}

func (e *env) whitelistIn(tenantID, packID, kind, pattern, envID string) {
	e.t.Helper()
	b := map[string]any{"pack_id": packID, "target_kind": kind, "pattern": pattern, "reason": reason("reach " + pattern)}
	if envID != "" {
		b["environment_id"] = envID
	}
	e.apiOK(alex, 201, "POST", "/tenants/"+tenantID+"/policy/whitelist", b)
}

func mcpEcho(t *testing.T, r *wire.ExecResponse) fakebackend.MCPEcho {
	t.Helper()
	var echo fakebackend.MCPEcho
	if err := json.Unmarshal(r.Stdout, &echo); err != nil {
		t.Fatalf("not an echo: %s", brief(r))
	}
	return echo
}

// starts counts the "start" lines the fake server wrote to its log file.
func starts(t *testing.T, file string) int {
	t.Helper()
	data, err := os.ReadFile(file)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(data), "start ")
}

// noServer reports whether a connection has no running server.
func (e *env) noServer(connID string) bool {
	_, ok := e.core.servers.running()[connID]
	return !ok
}

// TestMCPCallOverStdioAndHTTP runs the fake server's echo tool through the
// gateway over both transports: one process per connection, kept between
// calls; arguments typed as the grammar says; the environment only what
// the pack declares plus the connection's address and credential; the
// call's own work folder in output_folder, removed after the call.
func TestMCPCallOverStdioAndHTTP(t *testing.T) {
	for _, c := range []struct {
		name string
		o    fakebackend.MCPPackOptions
	}{
		{"stdio", fakebackend.MCPPackOptions{}},
		{"http", fakebackend.MCPPackOptions{HTTP: true}},
		{"http-sse", fakebackend.MCPPackOptions{HTTP: true, Env: map[string]string{"FAKEMCP_SSE": "1"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("TG_CANARY_SECRET", "canary-m5-5150")
			t.Setenv("FAKE_TARGET", "prod/repo")
			c.o.RequireKey = true
			e := newM5Env(t, m5Options{mcp: c.o})
			cred := e.credRef(e.tenant, storage.ProviderOSStore, "", "FAKE_API_KEY", "DEMO_NODE_PASSWORD")
			_ = e.creds.Set(credential.Target(cred, "FAKE_API_KEY"), secretKey)
			_ = e.creds.Set(credential.Target(cred, "DEMO_NODE_PASSWORD"), secretPass)
			conn := e.mcpConnection(e.tenant, fakebackend.MCPPackID, "api.example.test:8443", "", cred)
			e.enableMCP(e.tenant, fakebackend.MCPPackID)
			e.whitelistIn(e.tenant, fakebackend.MCPPackID, "repository", "a/*", "")

			r := e.exec("fakemcp", "echo", "--repo", "a/b", "--label", "x", "--label", "y", "--count", "007",
				"--verbose", "--mode", "b", "--filter", `{"size": 3, "q": {"x": [1, "two"]}}`)
			if r.ExitCode != 0 {
				t.Fatalf("echo: %s\n%s", brief(r), e.logs.String())
			}
			echo := mcpEcho(t, r)
			args, _ := json.Marshal(echo.Arguments)
			want := `{"count":7,"filter":{"q":{"x":[1,"two"]},"size":3},"label":["x","y"],"mode":"b","output_folder":"` +
				strings.ReplaceAll(echo.Arguments["output_folder"].(string), `\`, `\\`) + `","repo":"a/b","verbose":true}`
			if string(args) != want {
				t.Errorf("arguments %s\nwant %s", args, want)
			}
			if echo.Tool != "echo" {
				t.Errorf("tool %q", echo.Tool)
			}
			// The work folder: inside the core's work folder, gone after the call.
			out := echo.Arguments["output_folder"].(string)
			if rel, err := filepath.Rel(e.core.workDir, out); err != nil || strings.HasPrefix(rel, "..") || filepath.Dir(rel) != "." {
				t.Errorf("output_folder %s is not a folder of its own in %s", out, e.core.workDir)
			}
			if _, err := os.Stat(out); !os.IsNotExist(err) {
				t.Errorf("the call's work folder is still there: %v", err)
			}
			// The environment: the pack's, the address as a URL, the credential.
			if echo.Env[fakebackend.MCPHostEnv] != "https://api.example.test:8443" {
				t.Errorf("%s = %q", fakebackend.MCPHostEnv, echo.Env[fakebackend.MCPHostEnv])
			}
			if echo.Env["FAKE_API_KEY"] != secretKey || echo.Env["DEMO_NODE_PASSWORD"] != secretPass || echo.Env["NO_COLOR"] != "1" {
				t.Error("the server did not get its credential and the pack's settings")
			}
			for k, v := range echo.Env {
				if k == "TG_CANARY_SECRET" || strings.Contains(v, "canary-m5-5150") || k == "FAKE_TARGET" || strings.EqualFold(k, "PATH") {
					t.Errorf("the server saw %s", k)
				}
			}
			// One process, kept: the second call is answered by the same pid.
			r2 := e.exec("fakemcp", "echo", "--repo", "a/b")
			echo2 := mcpEcho(t, r2)
			if echo2.Pid != echo.Pid || echo2.Calls != 2 {
				t.Errorf("second call: pid %d (first %d), calls %d", echo2.Pid, echo.Pid, echo2.Calls)
			}
			if got := e.core.servers.running(); len(got) != 1 || got[conn.ID] != echo.Pid {
				t.Errorf("running servers %v", got)
			}
			rec := e.lastRecord()
			if rec.Decision != execlog.Allow || rec.Status != execlog.StatusOK || rec.Target != "a/b" || rec.CommandPath != "echo" {
				t.Errorf("record %+v", rec)
			}
			if strings.Join(rec.Arguments, " ") != "echo --repo a/b" {
				t.Errorf("logged arguments %q", rec.Arguments)
			}
			// A server's ping during a call is answered.
			if r := e.exec("fakemcp", "ping-first", "--repo", "a/b"); r.ExitCode != 0 || strings.TrimSpace(string(r.Stdout)) != "pong" {
				t.Errorf("ping-first: %s", brief(r))
			}
		})
	}
}

// TestMCPResultMapping: structured content as JSON, text as text, other
// content counted on standard error, a tool error and a JSON-RPC error as
// exit 1, output cut at the limit, and a message beyond the client's cap
// stops the server.
func TestMCPResultMapping(t *testing.T) {
	t.Parallel()
	e := newM5Env(t, m5Options{mcp: fakebackend.MCPPackOptions{MaxOutputBytes: 4096}})
	e.mcpConnection(e.tenant, fakebackend.MCPPackID, "api.example.test", "", "")
	e.enableMCP(e.tenant, fakebackend.MCPPackID)
	e.whitelistIn(e.tenant, fakebackend.MCPPackID, "repository", "a/b", "")

	r := e.exec("fakemcp", "structured", "--repo", "a/b")
	if r.ExitCode != 0 || strings.TrimSpace(string(r.Stdout)) != `{"arguments":{"repo":"a/b"},"tool":"structured"}` || len(r.Stderr) != 0 {
		t.Errorf("structured: %s", brief(r))
	}
	r = e.exec("fakemcp", "image", "--repo", "a/b")
	if r.ExitCode != 0 || string(r.Stdout) != "a picture\n" || !strings.Contains(string(r.Stderr), "1 image") {
		t.Errorf("image: %s", brief(r))
	}
	r = e.exec("fakemcp", "fail", "--repo", "a/b")
	if r.ExitCode != 1 || !strings.Contains(string(r.Stderr), "the tool failed") || e.lastRecord().Status != execlog.StatusBackendError {
		t.Errorf("fail: %s", brief(r))
	}
	r = e.exec("fakemcp", "rpcerror", "--repo", "a/b")
	if r.ExitCode != 1 || !strings.Contains(string(r.Stderr), "the server refused") {
		t.Errorf("rpcerror: %s", brief(r))
	}
	r = e.exec("fakemcp", "big", "--repo", "a/b", "--bytes", "10000")
	rec := e.lastRecord()
	if r.ExitCode != wire.ExitLimited || len(r.Stdout) != 4096 || rec.Status != execlog.StatusOutputLimit || !rec.Truncated {
		t.Errorf("big: exit %d, %d bytes, record %s", r.ExitCode, len(r.Stdout), rec.Status)
	}
	pid := mcpEcho(t, e.exec("fakemcp", "echo", "--repo", "a/b")).Pid
	// Larger than the output limit plus the slack for one message: the
	// stream cannot be trusted after it, so the server is stopped.
	r = e.exec("fakemcp", "big", "--repo", "a/b", "--bytes", fmt.Sprint(4096+messageSlack+10))
	if r.ExitCode != wire.ExitLimited || e.lastRecord().Status != execlog.StatusOutputLimit {
		t.Errorf("too large: %+v", r.Messages)
	}
	if pid2 := mcpEcho(t, e.exec("fakemcp", "echo", "--repo", "a/b")).Pid; pid2 == pid {
		t.Errorf("the server that sent too much was kept (pid %d)", pid)
	}
}

// TestMCPCrashMidCallAndBackoff: a server that dies during a call gives the
// caller a gateway error and is logged; the next start waits out a back-off
// that doubles with each failure in a row, on the core's clock.
func TestMCPCrashMidCallAndBackoff(t *testing.T) {
	t.Parallel()
	logFile := filepath.Join(t.TempDir(), "starts.log")
	e := newM5Env(t, m5Options{mcp: fakebackend.MCPPackOptions{RequireKey: true,
		Env: map[string]string{"FAKEMCP_LOG": logFile, "FAKEMCP_SECRET_NAME": "FAKE_API_KEY"}}})
	cred := e.credRef(e.tenant, storage.ProviderOSStore, "", "FAKE_API_KEY")
	_ = e.creds.Set(credential.Target(cred, "FAKE_API_KEY"), secretKey)
	e.mcpConnection(e.tenant, fakebackend.MCPPackID, "api.example.test", "", cred)
	e.enableMCP(e.tenant, fakebackend.MCPPackID)
	e.whitelistIn(e.tenant, fakebackend.MCPPackID, "repository", "a/b", "")
	now := time.Now()
	e.core.SetClock(func() time.Time { return now })

	if r := e.exec("fakemcp", "echo", "--repo", "a/b"); r.ExitCode != 0 {
		t.Fatalf("echo: %s", brief(r))
	}
	r := e.exec("fakemcp", "crash", "--repo", "a/b")
	rec := e.lastRecord()
	if r.ExitCode != wire.ExitGatewayError || rec.Status != execlog.StatusBackendError || !strings.Contains(messages(r), "stopped during the call") {
		t.Fatalf("crash: %s, record %+v", brief(r), rec)
	}
	logs := e.logs.String()
	if !strings.Contains(logs, "stopped during crash") || !strings.Contains(logs, "about to crash") {
		t.Errorf("the crash was not logged with the server's own words:\n%s", logs)
	}
	if strings.Contains(logs, secretKey) || !strings.Contains(logs, "FAKE_API_KEY is [redacted]") {
		t.Error("the secret the server printed was not masked in the core log")
	}
	if n := starts(t, logFile); n != 1 {
		t.Fatalf("%d starts before the back-off", n)
	}
	// Within the back-off (one second after the first failure): refused,
	// nothing started, nothing counted against the call.
	r = e.exec("fakemcp", "echo", "--repo", "a/b")
	if r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "back-off") || starts(t, logFile) != 1 {
		t.Fatalf("within the back-off: %s, %d starts", brief(r), starts(t, logFile))
	}
	if rec := e.lastRecord(); rec.Status != execlog.StatusNotRun {
		t.Errorf("within the back-off: status %s", rec.Status)
	}
	now = now.Add(backoffBase)
	if r := e.exec("fakemcp", "echo", "--repo", "a/b"); r.ExitCode != 0 || starts(t, logFile) != 2 {
		t.Fatalf("after the back-off: %s, %d starts", brief(r), starts(t, logFile))
	}
	// A success resets the count: one crash again waits one second.
	e.exec("fakemcp", "crash", "--repo", "a/b")
	if r := e.exec("fakemcp", "echo", "--repo", "a/b"); r.ExitCode != wire.ExitGatewayError {
		t.Errorf("no back-off after the second crash: %s", brief(r))
	}
	now = now.Add(backoffBase)
	// Two crashes in a row: the wait doubles.
	if r := e.exec("fakemcp", "crash", "--repo", "a/b"); r.ExitCode != wire.ExitGatewayError {
		t.Fatalf("third crash: %s", brief(r))
	}
	now = now.Add(backoffBase)
	if r := e.exec("fakemcp", "echo", "--repo", "a/b"); r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "back-off") {
		t.Errorf("the back-off did not double: %s", brief(r))
	}
	now = now.Add(backoffBase)
	if r := e.exec("fakemcp", "echo", "--repo", "a/b"); r.ExitCode != 0 {
		t.Errorf("after the doubled back-off: %s", brief(r))
	}
	if n := starts(t, logFile); n != 4 {
		t.Errorf("%d starts in all, want 4", n)
	}
	if backoff(1) != time.Second || backoff(2) != 2*time.Second || backoff(3) != 4*time.Second || backoff(20) != backoffMax {
		t.Errorf("back-off steps %v %v %v %v", backoff(1), backoff(2), backoff(3), backoff(20))
	}
}

// TestMCPStartFailureBacksOff: a server that will not start is a failure
// too, and a server that answers with the wrong name, an unknown protocol
// or no tools is stopped and refused.
func TestMCPStartFailureBacksOff(t *testing.T) {
	t.Parallel()
	failFile := filepath.Join(t.TempDir(), "fail-now")
	logFile := filepath.Join(t.TempDir(), "starts.log")
	e := newM5Env(t, m5Options{mcp: fakebackend.MCPPackOptions{Env: map[string]string{"FAKEMCP_FAIL_FILE": failFile, "FAKEMCP_LOG": logFile}}})
	e.mcpConnection(e.tenant, fakebackend.MCPPackID, "api.example.test", "", "")
	e.enableMCP(e.tenant, fakebackend.MCPPackID)
	e.whitelistIn(e.tenant, fakebackend.MCPPackID, "repository", "a/b", "")
	now := time.Now()
	e.core.SetClock(func() time.Time { return now })
	if err := os.WriteFile(failFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r := e.exec("fakemcp", "echo", "--repo", "a/b")
	if r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "failed to start") {
		t.Fatalf("a server that exits at start: %s", brief(r))
	}
	_ = os.Remove(failFile)
	if r := e.exec("fakemcp", "echo", "--repo", "a/b"); r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "back-off") {
		t.Errorf("within the back-off: %s", brief(r))
	}
	now = now.Add(backoffBase)
	if r := e.exec("fakemcp", "echo", "--repo", "a/b"); r.ExitCode != 0 {
		t.Errorf("after the back-off: %s", brief(r))
	}

	for _, c := range []struct {
		name string
		env  map[string]string
		want string
	}{
		{"wrong name", map[string]string{"FAKEMCP_NAME": "another-server"}, "calls itself"},
		{"old protocol", map[string]string{"FAKEMCP_PROTOCOL": "2023-01-01"}, "protocol version"},
		{"no tools", map[string]string{"FAKEMCP_NO_TOOLS": "1"}, "offers no tools"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newM5Env(t, m5Options{mcp: fakebackend.MCPPackOptions{Env: c.env}})
			e.mcpConnection(e.tenant, fakebackend.MCPPackID, "api.example.test", "", "")
			e.enableMCP(e.tenant, fakebackend.MCPPackID)
			e.whitelistIn(e.tenant, fakebackend.MCPPackID, "repository", "a/b", "")
			r := e.exec("fakemcp", "echo", "--repo", "a/b")
			if r.ExitCode != wire.ExitGatewayError || !strings.Contains(e.logs.String(), c.want) || len(e.core.servers.running()) != 0 {
				t.Errorf("%s\n%s", brief(r), e.logs.String())
			}
		})
	}
	// Over HTTP, legacy 2024-11-05 is not streamable HTTP.
	h := newM5Env(t, m5Options{mcp: fakebackend.MCPPackOptions{HTTP: true, Env: map[string]string{"FAKEMCP_PROTOCOL": "2024-11-05"}}})
	h.mcpConnection(h.tenant, fakebackend.MCPPackID, "api.example.test", "", "")
	h.enableMCP(h.tenant, fakebackend.MCPPackID)
	h.whitelistIn(h.tenant, fakebackend.MCPPackID, "repository", "a/b", "")
	if r := h.exec("fakemcp", "echo", "--repo", "a/b"); r.ExitCode != wire.ExitGatewayError || !strings.Contains(h.logs.String(), "protocol version") {
		t.Errorf("2024-11-05 over HTTP: %s", brief(r))
	}
}

// TestMCPIdleStopAndRestart: a server unused for its idle time is stopped
// by the sweep (on a clock the test moves), and the next call starts a new
// one.
func TestMCPIdleStopAndRestart(t *testing.T) {
	t.Parallel()
	for _, httpMode := range []bool{false, true} {
		t.Run(fmt.Sprintf("http=%t", httpMode), func(t *testing.T) {
			e := newM5Env(t, m5Options{mcp: fakebackend.MCPPackOptions{HTTP: httpMode, IdleSeconds: 300}})
			conn := e.mcpConnection(e.tenant, fakebackend.MCPPackID, "api.example.test", "", "")
			e.enableMCP(e.tenant, fakebackend.MCPPackID)
			e.whitelistIn(e.tenant, fakebackend.MCPPackID, "repository", "a/b", "")
			now := time.Now()
			e.core.SetClock(func() time.Time { return now })
			pid := mcpEcho(t, e.exec("fakemcp", "echo", "--repo", "a/b")).Pid
			e.core.servers.sweep(now.Add(299 * time.Second))
			if e.noServer(conn.ID) {
				t.Fatal("stopped before its idle time")
			}
			e.core.servers.sweep(now.Add(300 * time.Second))
			if !e.noServer(conn.ID) {
				t.Fatal("not stopped after its idle time")
			}
			entries, _ := os.ReadDir(e.core.workDir)
			for _, en := range entries {
				if strings.HasPrefix(en.Name(), "mcp-") {
					t.Errorf("the stopped server's folder %s is left", en.Name())
				}
			}
			if !strings.Contains(e.logs.String(), "(idle)") {
				t.Errorf("the idle stop was not logged:\n%s", e.logs.String())
			}
			now = now.Add(400 * time.Second)
			if pid2 := mcpEcho(t, e.exec("fakemcp", "echo", "--repo", "a/b")).Pid; pid2 == pid {
				t.Error("no new server after the idle stop")
			}
		})
	}
}

// TestMCPTwoConnectionsStaySeparate: two tenants' connections to the same
// server kind never share a process or a credential.
func TestMCPTwoConnectionsStaySeparate(t *testing.T) {
	t.Parallel()
	e := newM5Env(t, m5Options{mcp: fakebackend.MCPPackOptions{RequireKey: true}})
	b, bt := e.addPerson(blair)
	_ = b
	credA := e.credRef(e.tenant, storage.ProviderOSStore, "", "FAKE_API_KEY")
	credB := e.credRef(bt, storage.ProviderOSStore, "", "FAKE_API_KEY")
	_ = e.creds.Set(credential.Target(credA, "FAKE_API_KEY"), secretKey)
	_ = e.creds.Set(credential.Target(credB, "FAKE_API_KEY"), secretOther)
	connA := e.mcpConnection(e.tenant, fakebackend.MCPPackID, "a.example.test", "", credA)
	connB := e.mcpConnection(bt, fakebackend.MCPPackID, "b.example.test", "", credB)
	for _, tid := range []string{e.tenant, bt} {
		e.enableMCP(tid, fakebackend.MCPPackID)
		e.whitelistIn(tid, fakebackend.MCPPackID, "repository", "a/b", "")
	}
	ra := e.exec("fakemcp", "echo", "--repo", "a/b")
	rb := e.callAs(blair, wire.PathExec, wire.ExecRequest{Args: []string{"fakemcp", "echo", "--repo", "a/b"}})
	ea, eb := mcpEcho(t, ra), mcpEcho(t, rb)
	if ea.Pid == eb.Pid {
		t.Fatal("two connections share one server process")
	}
	if ea.Env["FAKE_API_KEY"] != secretKey || eb.Env["FAKE_API_KEY"] != secretOther {
		t.Error("a connection's server got another's credential")
	}
	if ea.Env[fakebackend.MCPHostEnv] != "https://a.example.test" || eb.Env[fakebackend.MCPHostEnv] != "https://b.example.test" {
		t.Error("a connection's server got another's address")
	}
	for _, v := range eb.Env {
		if strings.Contains(v, secretKey) {
			t.Error("blair's server saw alex's secret")
		}
	}
	running := e.core.servers.running()
	if running[connA.ID] != ea.Pid || running[connB.ID] != eb.Pid {
		t.Errorf("running %v", running)
	}
	// Setting the secret again replaces only that connection's server.
	e.apiOK(alex, 200, "PUT", "/tenants/"+e.tenant+"/credentials/"+credA+"/secrets/FAKE_API_KEY",
		map[string]string{"value": "rotated-key-0b1c2d3e", "reason": reason("rotate the key")})
	ea2 := mcpEcho(t, e.exec("fakemcp", "echo", "--repo", "a/b"))
	eb2 := mcpEcho(t, e.callAs(blair, wire.PathExec, wire.ExecRequest{Args: []string{"fakemcp", "echo", "--repo", "a/b"}}))
	if ea2.Pid == ea.Pid || ea2.Env["FAKE_API_KEY"] != "rotated-key-0b1c2d3e" {
		t.Error("the rotated secret did not start a new server")
	}
	if eb2.Pid != eb.Pid {
		t.Error("rotating alex's secret restarted blair's server")
	}
}

// TestMCPWriteToolCannotRun: a write tool is in the catalog, cannot be
// enabled, and is refused by the executor even when a setting says enabled.
func TestMCPWriteToolCannotRun(t *testing.T) {
	t.Parallel()
	logFile := filepath.Join(t.TempDir(), "starts.log")
	e := newM5Env(t, m5Options{mcp: fakebackend.MCPPackOptions{Env: map[string]string{"FAKEMCP_LOG": logFile}}})
	e.mcpConnection(e.tenant, fakebackend.MCPPackID, "api.example.test", "", "")
	e.enableMCP(e.tenant, fakebackend.MCPPackID) // checks the 409 for write-thing
	e.whitelistIn(e.tenant, fakebackend.MCPPackID, "repository", "a/b", "")
	e.write(func(tx storage.Tx) error {
		now := time.Now()
		return tx.Tenant(e.tenant).PutCommandSetting(&storage.CommandSetting{PackID: fakebackend.MCPPackID, CommandPath: "write-thing", Enabled: true, ChangedAt: &now})
	})
	r := e.exec("fakemcp", "write-thing", "--repo", "a/b")
	rec := e.lastRecord()
	if r.ExitCode != wire.ExitDenied || rec.DecisionSource != execlog.SourceWriteClass || len(r.Stdout) != 0 {
		t.Errorf("write tool: %s %+v", brief(r), rec)
	}
	if n := starts(t, logFile); n != 0 {
		t.Errorf("a refused write started the server %d times", n)
	}
}

// TestMCPConnectionWithoutURL: a pack that takes the connection's address
// never starts its server without one (it would fall back to its own),
// in the executor and in the simulator alike.
func TestMCPConnectionWithoutURL(t *testing.T) {
	t.Parallel()
	logFile := filepath.Join(t.TempDir(), "starts.log")
	e := newM5Env(t, m5Options{mcp: fakebackend.MCPPackOptions{Env: map[string]string{"FAKEMCP_LOG": logFile}}})
	e.mcpConnection(e.tenant, fakebackend.MCPPackID, "", "", "")
	e.enableMCP(e.tenant, fakebackend.MCPPackID)
	e.whitelistIn(e.tenant, fakebackend.MCPPackID, "repository", "a/b", "")
	r := e.exec("fakemcp", "echo", "--repo", "a/b")
	if r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "no valid upstream address") {
		t.Errorf("no URL: %s", brief(r))
	}
	var sim struct {
		WouldRun bool `json:"would_run"`
		ExitCode int  `json:"exit_code"`
	}
	_ = json.Unmarshal(e.apiOK(alex, 200, "POST", "/tenants/"+e.tenant+"/policy-test", map[string]any{"args": []string{"fakemcp", "echo", "--repo", "a/b"}}), &sim)
	if sim.WouldRun || sim.ExitCode != wire.ExitGatewayError {
		t.Errorf("simulator: %+v", sim)
	}
	if n := starts(t, logFile); n != 0 {
		t.Errorf("the server was started %d times without a URL", n)
	}
}

// TestMCPSimulatorEqualsExecutor: for MCP commands the simulator decides
// exactly what the executor decides.
func TestMCPSimulatorEqualsExecutor(t *testing.T) {
	t.Parallel()
	e := newM5Env(t, m5Options{mcp: fakebackend.MCPPackOptions{}})
	e.mcpConnection(e.tenant, fakebackend.MCPPackID, "api.example.test", "", "")
	e.enableMCP(e.tenant, fakebackend.MCPPackID)
	e.whitelistIn(e.tenant, fakebackend.MCPPackID, "repository", "a/b", "")
	for _, args := range [][]string{
		{"fakemcp", "echo", "--repo", "a/b", "--count", "3"},
		{"fakemcp", "echo", "--repo", "a/c"},
		{"fakemcp", "echo"},
		{"fakemcp", "echo", "--repo", "a/b", "--output-dir", "C:/"},
		{"fakemcp", "echo", "--repo", "a/b", "--filter", "[1]"},
		{"fakemcp", "write-thing", "--repo", "a/b"},
		{"fakemcp", "structured", "--repo", "a/b"},
		{"fakemcp", "nothing"},
	} {
		var sim struct {
			Decision         string  `json:"decision"`
			DecisionSource   string  `json:"decision_source"`
			DecisionReason   string  `json:"decision_reason"`
			WouldRun         bool    `json:"would_run"`
			Target           *string `json:"target"`
			RuleID           *string `json:"rule_id"`
			WhitelistEntryID *string `json:"whitelist_entry_id"`
		}
		_ = json.Unmarshal(e.apiOK(alex, 200, "POST", "/tenants/"+e.tenant+"/policy-test", map[string]any{"args": args}), &sim)
		e.exec(args...)
		rec := e.lastRecord()
		if sim.Decision != rec.Decision || sim.DecisionSource != rec.DecisionSource || sim.DecisionReason != rec.DecisionReason ||
			deref(sim.Target) != rec.Target || deref(sim.RuleID) != rec.RuleID || deref(sim.WhitelistEntryID) != rec.WhitelistEntryID {
			t.Errorf("%v: simulator %+v, executor %s/%s/%s target %q rule %q entry %q", args, sim, rec.Decision, rec.DecisionSource, rec.DecisionReason, rec.Target, rec.RuleID, rec.WhitelistEntryID)
		}
		if sim.WouldRun != (rec.Decision == execlog.Allow) {
			t.Errorf("%v: would_run %t, decision %s", args, sim.WouldRun, rec.Decision)
		}
	}
}

// TestCredentialProviders: an os_store reference reads the credential
// store, an env_file reference reads only its variables from its file,
// and every problem is named by variable, never by value.
func TestCredentialProviders(t *testing.T) {
	t.Parallel()
	e := newM5Env(t, m5Options{mcp: fakebackend.MCPPackOptions{RequireKey: true}})
	e.enableMCP(e.tenant, fakebackend.MCPPackID)
	e.whitelistIn(e.tenant, fakebackend.MCPPackID, "repository", "a/b", "")
	tp := "/tenants/" + e.tenant

	// env_file: only the named variables, quoted or not; the rest of the
	// file never reaches the server.
	envFile := filepath.Join(e.envDir, "kiro.env")
	content := "# invented values\nOTHER_TOKEN=do-not-pass-3c4d\nexport FAKE_API_KEY=\"" + secretKey + "\"\nDEMO_NODE_PASSWORD='" + secretPass + "' # trailing\n"
	if err := os.WriteFile(envFile, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	var created struct {
		ID, Locator string
		Variables   []string
	}
	_ = json.Unmarshal(e.apiOK(alex, 201, "POST", tp+"/credentials", map[string]any{"provider": "env_file", "file": envFile,
		"variables": []string{"FAKE_API_KEY", "DEMO_NODE_PASSWORD"}, "reason": reason("use the env file")}), &created)
	if created.Locator != envFile || strings.Join(created.Variables, ",") != "DEMO_NODE_PASSWORD,FAKE_API_KEY" {
		t.Fatalf("created %+v", created)
	}
	var conn struct{ ID, Name string }
	_ = json.Unmarshal(e.apiOK(alex, 201, "POST", tp+"/connections", map[string]any{"pack_id": "fakemcp", "name": "mcp-env", "upstream_url": "api.example.test",
		"credential_ref_id": created.ID, "reason": reason("an MCP connection")}), &conn)
	echo := mcpEcho(t, e.exec("fakemcp", "echo", "--repo", "a/b"))
	if echo.Env["FAKE_API_KEY"] != secretKey || echo.Env["DEMO_NODE_PASSWORD"] != secretPass {
		t.Error("the env file's variables did not reach the server")
	}
	if _, ok := echo.Env["OTHER_TOKEN"]; ok {
		t.Error("a variable the reference does not name reached the server")
	}
	// The file loses a variable: refused, named, nothing started.
	if err := os.WriteFile(envFile, []byte("FAKE_API_KEY="+secretKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := e.exec("fakemcp", "echo", "--repo", "a/b")
	if r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "does not give DEMO_NODE_PASSWORD") || strings.Contains(messages(r), secretKey) {
		t.Errorf("missing variable: %s", brief(r))
	}

	// os_store: set through the API, into the store under the
	// reference's own name; never returned.
	var osRef struct{ ID, Locator string }
	_ = json.Unmarshal(e.apiOK(alex, 201, "POST", tp+"/credentials", map[string]any{"provider": "os_store", "variables": []string{"FAKE_API_KEY"},
		"reason": reason("use the store")}), &osRef)
	if osRef.Locator != "tg/"+osRef.ID+"/" {
		t.Errorf("os_store locator %q", osRef.Locator)
	}
	e.apiOK(alex, 200, "PATCH", tp+"/connections/"+conn.ID, map[string]any{"credential_ref_id": osRef.ID, "reason": reason("use the store")})
	r = e.exec("fakemcp", "echo", "--repo", "a/b")
	if r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "holds no secret for FAKE_API_KEY") {
		t.Errorf("no secret yet: %s", brief(r))
	}
	body := e.apiOK(alex, 200, "PUT", tp+"/credentials/"+osRef.ID+"/secrets/FAKE_API_KEY", map[string]string{"value": secretOther, "reason": reason("set the key")})
	if strings.Contains(string(body), secretOther) {
		t.Error("the API returned the secret")
	}
	if names := e.creds.Names(); len(names) != 1 || names[0] != "tg/"+osRef.ID+"/FAKE_API_KEY" {
		t.Errorf("store names %v", names)
	}
	if echo := mcpEcho(t, e.exec("fakemcp", "echo", "--repo", "a/b")); echo.Env["FAKE_API_KEY"] != secretOther {
		t.Error("the stored secret did not reach the server")
	}
	// Refusals: a variable the reference does not supply, an env_file
	// reference has no store, a bad secret, a relative env file path, a
	// variable the pack does not take, a missing required variable.
	e.apiCode(alex, 422, "unknown_variable", "PUT", tp+"/credentials/"+osRef.ID+"/secrets/OTHER", map[string]string{"value": "x", "reason": reason("set")})
	e.apiCode(alex, 409, "provider_has_no_store", "PUT", tp+"/credentials/"+created.ID+"/secrets/FAKE_API_KEY", map[string]string{"value": "x", "reason": reason("set")})
	e.apiCode(alex, 422, "invalid_secret", "PUT", tp+"/credentials/"+osRef.ID+"/secrets/FAKE_API_KEY", map[string]string{"value": "a\nb", "reason": reason("set")})
	e.apiCode(alex, 422, "invalid_file", "POST", tp+"/credentials", map[string]any{"provider": "env_file", "file": "kiro.env", "variables": []string{"FAKE_API_KEY"}, "reason": reason("relative")})
	// D60: only inside credentials.env_file_dirs, by the real path.
	strayFile := filepath.Join(t.TempDir(), "someone-else.env")
	_ = os.WriteFile(strayFile, []byte("FAKE_API_KEY=not-yours-1a2b\n"), 0o600)
	for _, p := range []string{strayFile, e.envDir + string(filepath.Separator) + ".." + string(filepath.Separator) + "x.env",
		`\\server\share\keys.env`, `\\?\C:\keys.env`, filepath.Join(e.envDir, "missing.env")} {
		e.apiCode(alex, 422, "invalid_file", "POST", tp+"/credentials", map[string]any{"provider": "env_file", "file": p, "variables": []string{"FAKE_API_KEY"}, "reason": reason("outside")})
	}
	e.apiCode(alex, 422, "invalid_field", "POST", tp+"/credentials", map[string]any{"provider": "os_store", "file": envFile, "variables": []string{"FAKE_API_KEY"}, "reason": reason("file")})
	e.apiCode(alex, 422, "invalid_variables", "POST", tp+"/credentials", map[string]any{"provider": "os_store", "variables": []string{"PATH"}, "reason": reason("path")})
	e.apiCode(alex, 422, "invalid_provider", "POST", tp+"/credentials", map[string]any{"provider": "host", "variables": []string{"X"}, "reason": reason("host")})
	stray := e.credRef(e.tenant, storage.ProviderOSStore, "", "FAKE_API_KEY", "STRAY_TOKEN")
	e.apiCode(alex, 422, "credential_not_applicable", "PATCH", tp+"/connections/"+conn.ID, map[string]any{"credential_ref_id": stray, "reason": reason("stray")})
	partial := e.credRef(e.tenant, storage.ProviderOSStore, "", "DEMO_NODE_PASSWORD")
	e.apiCode(alex, 422, "credential_not_applicable", "PATCH", tp+"/connections/"+conn.ID, map[string]any{"credential_ref_id": partial, "reason": reason("partial")})
	e.apiCode(alex, 422, "credential_required", "POST", tp+"/connections", map[string]any{"pack_id": "fakemcp", "name": "no-cred", "upstream_url": "x.example.test", "reason": reason("none")})
	e.apiCode(alex, 422, "credential_not_applicable", "POST", tp+"/connections", map[string]any{"pack_id": "fake", "name": "cli", "upstream_url": "x.example.test", "credential_ref_id": osRef.ID, "reason": reason("a CLI pack")})
	// Remove: refused while in use; then the store's entries go.
	e.apiCode(alex, 409, "credential_in_use", "POST", tp+"/credentials/"+osRef.ID+"/remove", map[string]string{"reason": reason("remove")})
	e.apiOK(alex, 200, "POST", tp+"/connections/"+conn.ID+"/disable", map[string]string{"reason": reason("disable")})
	e.apiOK(alex, 200, "POST", tp+"/credentials/"+osRef.ID+"/remove", map[string]string{"reason": reason("remove")})
	if names := e.creds.Names(); len(names) != 0 {
		t.Errorf("store names after removal %v", names)
	}
	e.apiCode(alex, 409, "credential_removed", "PATCH", tp+"/connections/"+conn.ID, map[string]any{"credential_ref_id": osRef.ID, "status": "active", "reason": reason("again")})
	// A member who is not an administrator may list, not change.
	if status, _, _ := e.api(blair, "GET", tp+"/credentials", nil); !denied(status, "tenant_not_found") {
		t.Errorf("an outsider listed credentials: %d", status)
	}
}

// TestSecretsAppearNowhere: after calls, a crash, setting and removing a
// secret, no secret is in the core log, the database file, an execution
// row, an audit event or any API answer a UI view is built from.
func TestSecretsAppearNowhere(t *testing.T) {
	t.Parallel()
	e := newM5Env(t, m5Options{mcp: fakebackend.MCPPackOptions{RequireKey: true, Env: map[string]string{"FAKEMCP_SECRET_NAME": "FAKE_API_KEY"}}})
	tp := "/tenants/" + e.tenant
	var ref struct{ ID string }
	_ = json.Unmarshal(e.apiOK(alex, 201, "POST", tp+"/credentials", map[string]any{"provider": "os_store", "variables": []string{"FAKE_API_KEY"}, "reason": reason("store")}), &ref)
	e.apiOK(alex, 200, "PUT", tp+"/credentials/"+ref.ID+"/secrets/FAKE_API_KEY", map[string]string{"value": secretKey, "reason": reason("set the key")})
	var conn struct{ ID string }
	_ = json.Unmarshal(e.apiOK(alex, 201, "POST", tp+"/connections", map[string]any{"pack_id": "fakemcp", "name": "mcp", "upstream_url": "api.example.test",
		"credential_ref_id": ref.ID, "reason": reason("connection")}), &conn)
	e.enableMCP(e.tenant, fakebackend.MCPPackID)
	e.whitelistIn(e.tenant, fakebackend.MCPPackID, "repository", "a/b", "")
	if r := e.exec("fakemcp", "echo", "--repo", "a/b"); r.ExitCode != 0 {
		t.Fatalf("echo: %s", brief(r))
	}
	e.exec("fakemcp", "crash", "--repo", "a/b")
	e.apiOK(alex, 200, "PUT", tp+"/credentials/"+ref.ID+"/secrets/FAKE_API_KEY", map[string]string{"value": secretOther, "reason": reason("rotate the key")})

	var answers []string
	for _, p := range []string{tp + "/credentials", tp + "/connections", tp + "/connections/" + conn.ID, tp + "/integrations?limit=200",
		tp + "/executions?limit=200", tp + "/audit-events?limit=200", "/audit-events?limit=200", tp + "/dashboard"} {
		answers = append(answers, string(e.apiOK(alex, 200, "GET", p, nil)))
	}
	for _, rec := range e.records() {
		data, _ := json.Marshal(rec)
		answers = append(answers, string(data))
	}
	answers = append(answers, e.logs.String())
	e.core.servers.stopAll()
	for _, name := range []string{"tg.db", "tg.db-wal"} {
		if data, err := os.ReadFile(filepath.Join(e.dir, name)); err == nil {
			answers = append(answers, string(data))
		}
	}
	for i, a := range answers {
		for _, s := range []string{secretKey, secretOther} {
			if strings.Contains(a, s) {
				t.Errorf("answer %d holds a secret", i) // the text itself is not printed
			}
		}
	}
	if !strings.Contains(e.logs.String(), "[redacted]") {
		t.Error("the crash's standard error was not logged masked")
	}
}

// TestMCPPackRefusedWithoutInstall: an MCP pack whose install folder
// config.yaml does not name loads, and every command of it is refused with
// a message that says what to add.
func TestMCPPackRefusedWithoutInstall(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	packs := filepath.Join(dir, "packs")
	if err := fakebackend.WritePack(packs, fakebackend.PackOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := fakebackend.WriteMCPPack(packs, fakebackend.MCPPackOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := fakebackend.WriteConfig(dir, packs); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, dir: dir, packs: packs}
	e.start(nil)
	e.tenant = e.core.LocalPerson().DefaultTenantID
	ps := e.core.byID[fakebackend.MCPPackID]
	if ps == nil || ps.view().exeErr == nil || !strings.Contains(ps.view().exeErr.Error(), "mcp_servers.fakemcp") {
		t.Fatalf("pack state %+v", ps)
	}
}

// brief shows a response for a failure message without its standard output,
// which for the fake server's echo holds its environment, secrets included.
func brief(r *wire.ExecResponse) string {
	return fmt.Sprintf("exit %d, %d bytes of output, stderr %q, messages %q", r.ExitCode, len(r.Stdout), r.Stderr, r.Messages)
}

// TestMCPRuleConstraints: argument constraints apply to an MCP command's
// tool arguments (what the server receives is what was checked), and a
// json value can only be forbidden.
func TestMCPRuleConstraints(t *testing.T) {
	t.Parallel()
	e := newM5Env(t, m5Options{})
	e.mcpConnection(e.tenant, fakebackend.MCPPackID, "api.example.test", "", "")
	e.enableMCP(e.tenant, fakebackend.MCPPackID)
	e.whitelistIn(e.tenant, fakebackend.MCPPackID, "repository", "a/b", "")
	tp := "/tenants/" + e.tenant
	bad := ruleBody("allow", fakebackend.MCPPackID, "echo")
	bad["argument_constraints"] = flags(map[string]any{"--filter": map[string]any{"values": []string{"{}"}}})
	e.apiCode(alex, 422, "invalid_argument_constraints", "POST", tp+"/policy/rules", bad)
	good := ruleBody("allow", fakebackend.MCPPackID, "echo")
	good["argument_constraints"] = flags(map[string]any{"--filter": map[string]any{"forbidden": true}, "--count": map[string]any{"fixed": 3},
		"--mode": map[string]any{"values": []string{"a"}, "absent": map[string]any{"fill": "a"}}})
	e.apiOK(alex, 201, "POST", tp+"/policy/rules", good)
	echo := mcpEcho(t, e.exec("fakemcp", "echo", "--repo", "a/b"))
	if echo.Arguments["count"] != float64(3) || echo.Arguments["mode"] != "a" {
		t.Errorf("fixed and filled values did not reach the tool: %v", echo.Arguments)
	}
	r := e.exec("fakemcp", "echo", "--repo", "a/b", "--filter", "{}")
	if rec := e.lastRecord(); r.ExitCode != wire.ExitDenied || rec.DecisionSource != execlog.SourcePolicy {
		t.Errorf("a forbidden json value: %s", brief(r))
	}
	if r := e.exec("fakemcp", "echo", "--repo", "a/b", "--mode", "b"); r.ExitCode != wire.ExitDenied {
		t.Errorf("a value outside the rule: %s", brief(r))
	}
}

// labels is enough repeated --label values to fill a pipe the server does
// not read (each value stays under the parser's 4096-byte cap).
func labels() []string {
	var out []string
	for i := 0; i < 4; i++ {
		out = append(out, "--label", strings.Repeat(string(rune('a'+i)), 3000))
	}
	return out
}

// TestMCPServerThatStopsReading: a server that answers initialize and then
// never reads its input. A call that cannot even be written ends at its
// time limit (one second, the smallest), the server is stopped at once and
// restarted on a later call after back-off; an idle stop and the core's
// shutdown never wait on the blocked write.
func TestMCPServerThatStopsReading(t *testing.T) {
	logFile := filepath.Join(t.TempDir(), "starts.log")
	e := newM5Env(t, m5Options{mcp: fakebackend.MCPPackOptions{TimeoutSeconds: 1,
		Env: map[string]string{"FAKEMCP_STOP_READING_AFTER": "2", "FAKEMCP_LOG": logFile}}})
	conn := e.mcpConnection(e.tenant, fakebackend.MCPPackID, "api.example.test", "", "")
	e.enableMCP(e.tenant, fakebackend.MCPPackID)
	e.whitelistIn(e.tenant, fakebackend.MCPPackID, "repository", "a/b", "")
	e.core.servers.grace = 0 // a wedged server never exits by itself: no grace to wait out
	now := time.Now()
	e.core.SetClock(func() time.Time { return now })

	// The call: its write blocks; it ends at its time limit, never later
	// than the test's own timeout would show.
	r := e.exec(append([]string{"fakemcp", "echo", "--repo", "a/b"}, labels()...)...)
	rec := e.lastRecord()
	if r.ExitCode != wire.ExitLimited || rec.Status != execlog.StatusTimeout || !strings.Contains(messages(r), "server stopped") {
		t.Fatalf("blocked call: %s, status %s", brief(r), rec.Status)
	}
	e.core.servers.stops.Wait()
	if !e.noServer(conn.ID) {
		t.Fatal("the wedged server was kept")
	}
	// Within the back-off: refused; after it, a new server.
	if r := e.exec("fakemcp", "echo", "--repo", "a/b"); r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "back-off") {
		t.Errorf("within the back-off: %s", brief(r))
	}
	now = now.Add(backoffBase)
	// A small call fits in the pipe; the server never answers it: a
	// timeout again, which stops this server too.
	if r := e.exec("fakemcp", "echo", "--repo", "a/b"); r.ExitCode != wire.ExitLimited {
		t.Errorf("small call: %s", brief(r))
	}
	e.core.servers.stops.Wait()
	if n := starts(t, logFile); n != 2 {
		t.Errorf("%d starts, want 2", n)
	}

	// Shutdown while a call's write is blocked: stopAll returns, and so
	// does the call.
	now = now.Add(time.Hour)
	callDone := make(chan *wire.ExecResponse, 1)
	go func() {
		callDone <- e.exec(append([]string{"fakemcp", "echo", "--repo", "a/b"}, labels()...)...)
	}()
	for e.noServer(conn.ID) {
		time.Sleep(5 * time.Millisecond) // until the call has started its server
	}
	e.core.servers.stopAll()
	if r := <-callDone; r.ExitCode == 0 {
		t.Errorf("the call through a stopped server succeeded: %s", brief(r))
	}
}

// TestMCPIdleStopOfAWedgedServer: the idle sweep stops a server that no
// longer reads its input, without waiting on it.
func TestMCPIdleStopOfAWedgedServer(t *testing.T) {
	e := newM5Env(t, m5Options{mcp: fakebackend.MCPPackOptions{IdleSeconds: 60,
		Env: map[string]string{"FAKEMCP_STOP_READING_AFTER": "3"}}}) // initialize, initialized, one call
	conn := e.mcpConnection(e.tenant, fakebackend.MCPPackID, "api.example.test", "", "")
	e.enableMCP(e.tenant, fakebackend.MCPPackID)
	e.whitelistIn(e.tenant, fakebackend.MCPPackID, "repository", "a/b", "")
	// A grace, so the stop first closes the input (on its own goroutine)
	// and then stops the tree: neither waits on the server.
	e.core.servers.grace = 20 * time.Millisecond
	now := time.Now()
	e.core.SetClock(func() time.Time { return now })
	if r := e.exec("fakemcp", "echo", "--repo", "a/b"); r.ExitCode != 0 {
		t.Fatalf("first call: %s", brief(r))
	}
	e.core.servers.sweep(now.Add(time.Minute))
	if !e.noServer(conn.ID) {
		t.Error("the idle wedged server was not stopped")
	}
}

// TestMaskedTail: a secret is masked whole, including where the kept tail
// of standard error starts in the middle of it, before anything is cut.
func TestMaskedTail(t *testing.T) {
	t.Parallel()
	secret := "s3cret-value-0123456789"
	cases := map[string]string{
		"x " + secret + " y":                  secret,
		secret[7:] + " and then more":         secret[7:], // the tail starts inside the secret
		strings.Repeat("z", 5000) + secret:    secret,     // the secret near the end of a long text
		secret[1:] + strings.Repeat("q", 900): secret[1:],
	}
	for in, gone := range cases {
		got := maskedTail([]byte(in), []string{secret})
		if strings.Contains(got, gone) || strings.Contains(got, secret[len(secret)-6:]) {
			t.Errorf("%.30q: %q", in, got)
		}
	}
	// Three characters of a secret's end are not a fragment worth masking.
	if got := maskText("789 rest", []string{secret}); got != "789 rest" {
		t.Errorf("short fragment: %q", got)
	}
}

// TestMCPInitializeErrorIsMasked: an initialize refusal that quotes the
// connection's secret is logged and returned masked.
func TestMCPInitializeErrorIsMasked(t *testing.T) {
	t.Parallel()
	e := newM5Env(t, m5Options{mcp: fakebackend.MCPPackOptions{RequireKey: true, Env: map[string]string{"FAKEMCP_INIT_ERROR_FROM": "FAKE_API_KEY"}}})
	cred := e.credRef(e.tenant, storage.ProviderOSStore, "", "FAKE_API_KEY")
	_ = e.creds.Set(credential.Target(cred, "FAKE_API_KEY"), secretKey)
	e.mcpConnection(e.tenant, fakebackend.MCPPackID, "api.example.test", "", cred)
	e.enableMCP(e.tenant, fakebackend.MCPPackID)
	e.whitelistIn(e.tenant, fakebackend.MCPPackID, "repository", "a/b", "")
	r := e.exec("fakemcp", "echo", "--repo", "a/b")
	if r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "failed to start") {
		t.Fatalf("%s", brief(r))
	}
	if strings.Contains(messages(r), secretKey) || strings.Contains(e.logs.String(), secretKey) {
		t.Error("the initialize error leaked the secret")
	}
	if !strings.Contains(e.logs.String(), "the key [redacted] is not valid") {
		t.Errorf("the error was not logged masked:\n%s", e.logs.String())
	}
}

// TestCredentialNotShared: a credential reference serves one connection
// only, active or disabled, so two connections never share secrets.
func TestCredentialNotShared(t *testing.T) {
	t.Parallel()
	e := newM5Env(t, m5Options{mcp: fakebackend.MCPPackOptions{RequireKey: true}})
	tp := "/tenants/" + e.tenant
	var ref struct{ ID string }
	_ = json.Unmarshal(e.apiOK(alex, 201, "POST", tp+"/credentials", map[string]any{"provider": "os_store", "variables": []string{"FAKE_API_KEY"}, "reason": reason("store")}), &ref)
	var a struct{ ID string }
	_ = json.Unmarshal(e.apiOK(alex, 201, "POST", tp+"/connections", map[string]any{"pack_id": "fakemcp", "name": "first", "upstream_url": "a.example.test",
		"credential_ref_id": ref.ID, "reason": reason("first connection")}), &a)
	e.apiOK(alex, 200, "POST", tp+"/connections/"+a.ID+"/disable", map[string]string{"reason": reason("disable it")})
	e.apiCode(alex, 409, "credential_shared", "POST", tp+"/connections", map[string]any{"pack_id": "fakemcp", "name": "second", "upstream_url": "b.example.test",
		"credential_ref_id": ref.ID, "reason": reason("second connection")})
	other := e.credRef(e.tenant, storage.ProviderOSStore, "", "FAKE_API_KEY")
	var b struct{ ID string }
	_ = json.Unmarshal(e.apiOK(alex, 201, "POST", tp+"/connections", map[string]any{"pack_id": "fakemcp", "name": "second", "upstream_url": "b.example.test",
		"credential_ref_id": other, "reason": reason("second connection")}), &b)
	e.apiCode(alex, 409, "credential_shared", "PATCH", tp+"/connections/"+b.ID, map[string]any{"credential_ref_id": ref.ID, "reason": reason("take the first's")})
	// Naming its own reference again is not sharing.
	e.apiCode(alex, 422, "no_change", "PATCH", tp+"/connections/"+b.ID, map[string]any{"credential_ref_id": other, "reason": reason("same reference")})
}

// rawExec runs one statement on the core's database file through a
// connection of its own (a test's way to add a trigger that forces a
// commit to fail).
func (e *env) rawExec(q string) {
	e.t.Helper()
	raw, err := sql.Open("sqlite", filepath.Join(e.dir, "tg.db")+"?_pragma=busy_timeout(15000)")
	if err != nil {
		e.t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec(q); err != nil {
		e.t.Fatal(err)
	}
}

// TestCredentialStoreAndDatabaseAgree: the record is committed before the
// store is written or emptied (data-model.md section 18). A commit that
// fails leaves the store untouched; a store that refuses leaves a record
// that says so, never a secret without its record or an entry deleted
// behind a reference that still looks active.
func TestCredentialStoreAndDatabaseAgree(t *testing.T) {
	e := newM5Env(t, m5Options{mcp: fakebackend.MCPPackOptions{RequireKey: true}})
	tp := "/tenants/" + e.tenant
	var ref struct{ ID string }
	_ = json.Unmarshal(e.apiOK(alex, 201, "POST", tp+"/credentials", map[string]any{"provider": "os_store", "variables": []string{"FAKE_API_KEY"}, "reason": reason("store")}), &ref)
	target := credential.Target(ref.ID, "FAKE_API_KEY")
	set := func(v string) (int, string) {
		status, code, _ := e.api(alex, "PUT", tp+"/credentials/"+ref.ID+"/secrets/FAKE_API_KEY", map[string]string{"value": v, "reason": reason("set the key")})
		return status, code
	}
	refOf := func() *storage.CredentialRef {
		var c *storage.CredentialRef
		_ = e.core.DB().Read(context.Background(), func(tx storage.Tx) error {
			var err error
			c, err = tx.Tenant(e.tenant).GetCredentialRef(ref.ID)
			return err
		})
		return c
	}

	// A commit that fails: no secret is written.
	e.rawExec(`CREATE TRIGGER test_fail_set BEFORE INSERT ON audit_event WHEN NEW.action = 'credential_ref.secret.set' BEGIN SELECT RAISE(ABORT, 'forced'); END`)
	if status, _ := set(secretKey); status < 500 {
		t.Errorf("a failed commit answered %d", status)
	}
	if names := e.creds.Names(); len(names) != 0 || refOf().RotatedAt != nil {
		t.Errorf("a failed commit wrote the store %v or the record", names)
	}
	e.rawExec(`DROP TRIGGER test_fail_set`)

	// A store that refuses after the commit: the record says so.
	e.creds.FailWrites(true)
	if status, code := set(secretKey); status != http.StatusBadGateway || code != "store_failed" {
		t.Errorf("a refusing store: %d %s", status, code)
	}
	e.creds.FailWrites(false)
	if _, err := e.creds.Get(target); err == nil {
		t.Error("the refusing store holds the secret")
	}
	var events struct {
		Items []struct{ Action string } `json:"items"`
	}
	_ = json.Unmarshal(e.apiOK(alex, 200, "GET", tp+"/audit-events?limit=200", nil), &events)
	actions := ""
	for _, ev := range events.Items {
		actions += ev.Action + " "
	}
	if !strings.Contains(actions, "credential_ref.secret.set_failed") {
		t.Errorf("no record of the refusal: %s", actions)
	}
	// Now set it for real.
	if status, _ := set(secretKey); status != http.StatusOK {
		t.Fatalf("set: %d", status)
	}

	// A removal whose commit fails deletes nothing, and the reference stays.
	e.rawExec(`CREATE TRIGGER test_fail_remove BEFORE INSERT ON audit_event WHEN NEW.action = 'credential_ref.remove' BEGIN SELECT RAISE(ABORT, 'forced'); END`)
	if status, _, _ := e.api(alex, "POST", tp+"/credentials/"+ref.ID+"/remove", map[string]string{"reason": reason("remove it")}); status < 500 {
		t.Errorf("a failed removal answered %d", status)
	}
	if v, err := e.creds.Get(target); err != nil || v != secretKey || refOf().RemovedAt != nil {
		t.Error("a failed removal deleted the entry or marked the reference")
	}
	e.rawExec(`DROP TRIGGER test_fail_remove`)

	// A store that will not delete: the reference is removed (never used
	// again) and the answer names the entry left behind.
	e.creds.FailWrites(true)
	status, code, body := e.api(alex, "POST", tp+"/credentials/"+ref.ID+"/remove", map[string]string{"reason": reason("remove it")})
	e.creds.FailWrites(false)
	if status != http.StatusBadGateway || code != "store_failed" || !strings.Contains(string(body), target) || refOf().RemovedAt == nil {
		t.Errorf("a store that will not delete: %d %s %s", status, code, body)
	}
}

// TestEnvFileForwardSlashes: an env_file reference given a path with
// forward slashes, under a folder config.yaml also wrote with forward
// slashes (newM5Env), is stored in this platform's form and read.
func TestEnvFileForwardSlashes(t *testing.T) {
	t.Parallel()
	e := newM5Env(t, m5Options{mcp: fakebackend.MCPPackOptions{RequireKey: true}})
	e.enableMCP(e.tenant, fakebackend.MCPPackID)
	e.whitelistIn(e.tenant, fakebackend.MCPPackID, "repository", "a/b", "")
	tp := "/tenants/" + e.tenant
	file := filepath.Join(e.envDir, "planner.env")
	if err := os.WriteFile(file, []byte("FAKE_API_KEY="+secretKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var ref struct{ ID, Locator string }
	_ = json.Unmarshal(e.apiOK(alex, 201, "POST", tp+"/credentials", map[string]any{"provider": "env_file", "file": filepath.ToSlash(file),
		"variables": []string{"FAKE_API_KEY"}, "reason": reason("forward slashes")}), &ref)
	if ref.Locator != file {
		t.Errorf("stored locator %q, want %q", ref.Locator, file)
	}
	e.apiOK(alex, 201, "POST", tp+"/connections", map[string]any{"pack_id": "fakemcp", "name": "mcp", "upstream_url": "api.example.test",
		"credential_ref_id": ref.ID, "reason": reason("connection")})
	if echo := mcpEcho(t, e.exec("fakemcp", "echo", "--repo", "a/b")); echo.Env["FAKE_API_KEY"] != secretKey {
		t.Error("the env file named with forward slashes was not read")
	}
	e.apiCode(alex, 422, "invalid_file", "POST", tp+"/credentials", map[string]any{"provider": "env_file", "file": "//host/share/planner.env",
		"variables": []string{"FAKE_API_KEY"}, "reason": reason("a share")})
}
