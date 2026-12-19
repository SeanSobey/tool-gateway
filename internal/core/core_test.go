package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/config"
	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/runner"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

func TestHappyPath(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	r := e.exec("fake", "echo", "-R", "a/b", "--code", "3", "--stderr", "careful")
	if r.ExitCode != 3 || r.Decision != execlog.Allow {
		t.Fatalf("exit %d, decision %s, messages %v", r.ExitCode, r.Decision, r.Messages)
	}
	var echo fakebackend.Echo
	if err := json.Unmarshal(r.Stdout, &echo); err != nil {
		t.Fatalf("stdout %q: %v", r.Stdout, err)
	}
	want := "echo --repo a/b --code 3 --stderr careful"
	if strings.Join(echo.Args, " ") != want {
		t.Errorf("backend args %q, want %q", echo.Args, want)
	}
	if strings.TrimSpace(string(r.Stderr)) != "careful" {
		t.Errorf("stderr %q", r.Stderr)
	}
	rec := e.lastRecord()
	if rec.Decision != execlog.Allow || rec.Status != execlog.StatusBackendError || rec.ExitCode != 3 ||
		rec.CommandPath != "echo" || rec.PackID != "fake" || rec.Target != "a/b" || rec.TargetKind != "repository" ||
		rec.Operation != "read" || rec.Unverified || rec.ID != r.ID ||
		!strings.HasPrefix(rec.RequestHash, "sha256:") ||
		rec.BackendVersionID != e.conn.BackendVersionID || rec.ConnectionID != e.conn.ID || rec.TenantID != e.tenant ||
		rec.PersonID != e.core.LocalPerson().ID || rec.SessionID == "" || rec.DecisionSource != execlog.SourcePolicy ||
		rec.GrammarID != e.core.byID["fake"].grammarIDs["grammar.yaml"] || rec.GrammarID == "" {
		t.Errorf("record %+v", rec)
	}
	if v := e.version(rec.BackendVersionID); v.Version != "1.2.3" || v.Origin != "host" {
		t.Errorf("backend version %+v", v)
	}
	// The rule, version and whitelist entry are rows of the tenant's
	// current policy, imported from policy.yaml.
	set := e.current(e.tenant)
	if set == nil || set.Version.Number != 1 || rec.PolicyVersionID != set.Version.ID {
		t.Fatalf("policy version %q, current %+v", rec.PolicyVersionID, set)
	}
	if r := ruleByID(set, rec.RuleID); r == nil || r.CommandPattern != "echo" || r.Effect != "allow" {
		t.Errorf("rule %q: %+v", rec.RuleID, r)
	}
	if w := entryByID(set, rec.WhitelistEntryID); w == nil || w.Pattern != "a/b" || w.TargetKind != "repository" {
		t.Errorf("whitelist entry %q: %+v", rec.WhitelistEntryID, w)
	}
	if strings.Join(rec.Arguments, " ") != want {
		t.Errorf("logged arguments %q", rec.Arguments)
	}
	if rec.ResultBytes != int64(len(r.Stdout)+len(r.Stderr)) {
		t.Errorf("result bytes %d", rec.ResultBytes)
	}
}

func TestRefusalsExit120(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	cases := []struct {
		reason string
		args   []string
	}{
		{"unknown_command", []string{"fake", "nope"}},
		{"unknown_flag", []string{"fake", "echo", "-R", "a/b", "--nope"}},
		{"forbidden_flag", []string{"fake", "echo", "-R", "a/b", "--web"}},
		{"forbidden_flag", []string{"fake", "echo", "-R", "a/b", "--host", "evil.example.test"}},
		{"repeated_flag", []string{"fake", "echo", "-R", "a/b", "--code", "1", "--code", "2"}},
		{"unexpected_argument", []string{"fake", "echo", "-R", "a/b", "extra"}},
		{"missing_argument", []string{"fake", "echo", "-R", "a/b", "--code"}},
		{"bad_format", []string{"fake", "echo", "-R", "https://evil.example.test/a/b"}},
		{"out_of_range", []string{"fake", "echo", "-R", "a/b", "--code", "999"}},
		{"target_missing", []string{"fake", "echo"}},
	}
	for _, c := range cases {
		r := e.exec(c.args...)
		if r.ExitCode != wire.ExitRefused || r.Decision != execlog.Refused || !strings.Contains(messages(r), c.reason) {
			t.Errorf("%q: exit %d, decision %s, messages %v", c.args, r.ExitCode, r.Decision, r.Messages)
			continue
		}
		rec := e.lastRecord()
		if rec.Decision != execlog.Refused || rec.DecisionReason != "refused: "+c.reason || rec.Status != execlog.StatusNotRun ||
			rec.ExitCode != wire.ExitRefused || rec.DecisionSource != execlog.SourceGrammar {
			t.Errorf("%q: record %+v", c.args, rec)
		}
		if len(r.Stdout) > 0 {
			t.Errorf("%q: the backend ran", c.args)
		}
	}
	r := e.exec("nosuchpack", "x")
	if r.ExitCode != wire.ExitRefused || !strings.Contains(messages(r), "fake") {
		t.Errorf("unknown pack: %+v", r)
	}
	r = e.call(wire.PathExec, []string{"fake", "echo", "-R", "a/b"}, map[string]string{"cwd": "x"})
	if r.ExitCode != wire.ExitRefused {
		t.Errorf("unknown hint: %+v", r)
	}
}

const echoOnAB = `schema: tg-policy/v0
allow:
  - pack: fake
    commands: ["echo"]
    targets:
      repository: ["a/b"]
`

func TestDeniedCommandAndTarget(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, echoOnAB)
	// The import enabled only echo; show is enabled here so that policy,
	// not the command setting, decides.
	e.enable(e.tenant, "show")
	r := e.exec("fake", "show", "1", "-R", "a/b")
	if r.ExitCode != wire.ExitDenied || r.Decision != execlog.Deny || !strings.Contains(messages(r), "policy does not allow fake show") {
		t.Fatalf("denied command: %+v", r)
	}
	if rec := e.lastRecord(); rec.DecisionSource != execlog.SourcePolicy || rec.RuleID != "" || rec.PolicyVersionID != e.current(e.tenant).Version.ID {
		t.Errorf("denied command record %+v", rec)
	}
	r = e.exec("fake", "echo", "-R", "x/y")
	if r.ExitCode != wire.ExitDenied || !strings.Contains(messages(r), "on repository x/y") {
		t.Fatalf("denied target: %+v", r)
	}
	if strings.Contains(messages(r), "a/b") {
		t.Errorf("a denial hints at what is allowed: %v", r.Messages)
	}
	rec := e.lastRecord()
	if rec.Decision != execlog.Deny || rec.Status != execlog.StatusNotRun || rec.Target != "x/y" || rec.RuleID != "" ||
		rec.WhitelistEntryID != "" || rec.DecisionSource != execlog.SourceWhitelist {
		t.Errorf("record %+v", rec)
	}
	// A target from a hint is checked the same way.
	r = e.call(wire.PathExec, []string{"fake", "echo"}, map[string]string{"git_remote": "x/y"})
	if r.ExitCode != wire.ExitDenied {
		t.Errorf("denied hint target: %+v", r)
	}
	r = e.call(wire.PathExec, []string{"fake", "echo"}, map[string]string{"git_remote": "a/b"})
	if r.ExitCode != 0 {
		t.Errorf("allowed hint target: %+v", r)
	}
	set := e.current(e.tenant)
	if rec := e.lastRecord(); ruleByID(set, rec.RuleID) == nil || entryByID(set, rec.WhitelistEntryID) == nil {
		t.Errorf("rule %q and entry %q do not join to the current version", rec.RuleID, rec.WhitelistEntryID)
	}
}

// TestWriteRefusedWhateverThePolicy: with the pack's writes off (config.yaml
// writes.enabled does not list it), a write is denied by the write class
// (D146) whatever the policy says.
func TestWriteRefusedWhateverThePolicy(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	r := e.exec("fake", "push", "-R", "a/b")
	if r.ExitCode != wire.ExitDenied || !strings.Contains(messages(r), "writes of fake are off on this core") || len(r.Stdout) > 0 {
		t.Fatalf("%+v", r)
	}
	if rec := e.lastRecord(); rec.Decision != execlog.Deny || rec.Operation != "write" || !strings.HasPrefix(rec.DecisionReason, "write_class") ||
		rec.DecisionSource != execlog.SourceWriteClass {
		t.Errorf("record %+v", rec)
	}
}

func TestDefaultDenyWithoutPolicy(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, "")
	// Commands are disabled per tenant by default.
	r := e.exec("fake", "echo", "-R", "a/b")
	if r.ExitCode != wire.ExitDenied || !strings.Contains(messages(r), "fake echo is not enabled") {
		t.Fatalf("%+v", r)
	}
	if rec := e.lastRecord(); rec.DecisionSource != execlog.SourceCommandSetting {
		t.Errorf("record %+v", rec)
	}
	// Enabled, but the tenant has no policy: denied by policy.
	e.enable(e.tenant, "echo")
	r = e.exec("fake", "echo", "-R", "a/b")
	if r.ExitCode != wire.ExitDenied || !strings.Contains(messages(r), "the tenant has no policy") {
		t.Fatalf("%+v", r)
	}
	if rec := e.lastRecord(); rec.DecisionSource != execlog.SourcePolicy || rec.RuleID != "" {
		t.Errorf("record %+v", rec)
	}
}

func TestGuard(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	body := `{"args":["fake","echo","-R","a/b"]}`
	port := strconv.Itoa(e.core.Port())
	cases := []struct {
		name   string
		method string
		path   string
		body   string
		edit   func(*http.Request)
		status int
	}{
		{"no token", "POST", wire.PathExec, body, func(r *http.Request) { r.Header.Del("Authorization") }, 401},
		{"wrong token", "POST", wire.PathExec, body, func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+strings.Repeat("0", 64)) }, 401},
		{"basic auth", "POST", wire.PathExec, body, func(r *http.Request) { r.SetBasicAuth("x", e.core.Token()) }, 401},
		{"wrong host", "POST", wire.PathExec, body, func(r *http.Request) { r.Host = "evil.example.test:" + port }, 403},
		{"wrong port in host", "POST", wire.PathExec, body, func(r *http.Request) { r.Host = "127.0.0.1:1" }, 403},
		{"origin", "POST", wire.PathExec, body, func(r *http.Request) { r.Header.Set("Origin", "http://127.0.0.1:"+port) }, 403},
		{"empty origin", "POST", wire.PathExec, body, func(r *http.Request) { r.Header["Origin"] = []string{""} }, 403},
		{"get exec", "GET", wire.PathExec, "", nil, 405},
		{"options exec", "OPTIONS", wire.PathExec, "", nil, 405},
		{"text body", "POST", wire.PathExec, body, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }, 415},
		{"form body", "POST", wire.PathExec, "args=x", func(r *http.Request) { r.Header.Set("Content-Type", "application/x-www-form-urlencoded") }, 415},
		{"unknown field", "POST", wire.PathExec, `{"args":["fake"],"shell":"x"}`, nil, 400},
		{"two values", "POST", wire.PathExec, body + body, nil, 400},
		{"health without token", "GET", wire.PathHealth, "", func(r *http.Request) { r.Header.Del("Authorization") }, 401},
		{"post health", "POST", wire.PathHealth, "{}", nil, 405},
		{"unknown path", "GET", "/api/v1/anything", "", nil, 404},
		{"admin without token", "GET", "/api/v1/me", "", func(r *http.Request) { r.Header.Del("Authorization") }, 401},
		// The core's own origin is accepted on the admin API (the
		// browser UI), still refused on the agent endpoints (above).
		{"admin with own origin", "GET", "/api/v1/me", "", func(r *http.Request) { r.Header.Set("Origin", "http://127.0.0.1:"+port) }, 200},
		{"admin with another origin", "GET", "/api/v1/me", "", func(r *http.Request) { r.Header.Set("Origin", "http://127.0.0.1:1") }, 403},
		{"admin wrong host", "GET", "/api/v1/me", "", func(r *http.Request) { r.Host = "evil.example.test:" + port }, 403},
		{"admin", "GET", "/api/v1/me", "", nil, 200},
		{"health", "GET", wire.PathHealth, "", nil, 200},
		{"localhost host", "GET", wire.PathHealth, "", func(r *http.Request) { r.Host = "localhost:" + port }, 200},
	}
	for _, c := range cases {
		resp, data := e.request(c.method, c.path, c.body, c.edit)
		if resp.StatusCode != c.status {
			t.Errorf("%s: status %d, want %d: %s", c.name, resp.StatusCode, c.status, data)
		}
		for k := range resp.Header {
			if strings.HasPrefix(strings.ToLower(k), "access-control-") {
				t.Errorf("%s: CORS header %s", c.name, k)
			}
		}
		if strings.Contains(string(data), e.core.Token()) {
			t.Errorf("%s: the token appears in a response", c.name)
		}
	}
	// Nothing rejected by the guard ran or was logged as run.
	for _, rec := range e.records() {
		if rec.Status != execlog.StatusNotRun {
			t.Errorf("a rejected request ran: %+v", rec)
		}
	}
}

func TestBackendEnvironmentDirAndStdin(t *testing.T) {
	t.Setenv("TG_TEST_CANARY", "canary-7d1f")
	t.Setenv("FAKE_TOKEN", "should-not-pass")
	t.Setenv("FAKE_CONFIG_DIR", "should-not-pass")
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	r := e.exec("fake", "echo", "-R", "a/b")
	if r.ExitCode != 0 {
		t.Fatalf("%+v", r)
	}
	var echo fakebackend.Echo
	if err := json.Unmarshal(r.Stdout, &echo); err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{"PAGER": true, "NO_COLOR": true, fakebackend.HostEnv: true}
	for _, n := range runner.BaseEnv {
		allowed[strings.ToUpper(n)] = true
	}
	if runtime.GOOS == "windows" {
		allowed["SYSTEMROOT"] = true // Go adds it if missing
	}
	for k, v := range echo.Env {
		if !allowed[strings.ToUpper(k)] {
			t.Errorf("the backend saw %s", k)
		}
		if strings.Contains(v, "canary-7d1f") || v == "should-not-pass" {
			t.Errorf("the backend saw a planted value in %s", k)
		}
	}
	if echo.Env["PAGER"] != fakebackend.PackPager || echo.Env["NO_COLOR"] != fakebackend.PackNoColor || echo.Env[fakebackend.HostEnv] != "fake.example.test" {
		t.Errorf("pack settings missing: %v", echo.Env)
	}
	if _, ok := echo.Env["PATH"]; ok {
		t.Errorf("PATH reached the backend")
	}
	work := filepath.Join(e.dir, state.WorkDir)
	rel, err := filepath.Rel(normal(work), normal(echo.Dir))
	if err != nil || !filepath.IsLocal(rel) || rel == "." {
		t.Errorf("working folder %s is not inside %s", echo.Dir, work)
	}
	if cwd, _ := os.Getwd(); normal(cwd) == normal(echo.Dir) {
		t.Errorf("the backend ran in the caller's folder")
	}
	if _, err := os.Stat(echo.Dir); !os.IsNotExist(err) {
		t.Errorf("the run folder was not removed: %v", err)
	}
	if echo.Stdin != "eof" {
		t.Errorf("standard input gave %q, want eof", echo.Stdin)
	}
}

func normal(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	if runtime.GOOS == "windows" {
		return strings.ToLower(p)
	}
	return p
}

func childPID(t *testing.T, stdout []byte) int {
	t.Helper()
	line, _, _ := bytes.Cut(stdout, []byte("\n"))
	var c fakebackend.Child
	if err := json.Unmarshal(line, &c); err != nil || c.Child <= 0 {
		t.Fatalf("no child pid in %q", stdout)
	}
	return c.Child
}

func waitGone(t *testing.T, pid int) {
	t.Helper()
	for i := 0; i < 150; i++ {
		if !state.ProcessAlive(pid) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Errorf("process %d is still running", pid)
}

// TestTimeoutStopsTree: the time limit stops the backend and everything it
// started. The fake notes each pid in a file as soon as the process exists,
// so the check does not depend on how far the run got in its one second (on
// a loaded machine the child may not have started, or printed its pid,
// before the limit): every process that existed is gone. The child's own
// clean-up, once started, is TestLeftoverChildIsStopped's. A run that the
// limit did not stop would sleep a minute and exit 0, which the exit code
// check refuses, so no wall-clock bound is needed.
func TestTimeoutStopsTree(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pids")
	e := newEnv(t, fakebackend.PackOptions{TimeoutSeconds: 1, Env: map[string]string{"FAKEBK_PIDFILE": pidFile}}, fakebackend.AllowAll)
	r := e.exec("fake", "spawn", "-R", "a/b")
	if r.ExitCode != wire.ExitLimited || !strings.Contains(messages(r), "did not finish within 1s") {
		t.Fatalf("%+v", r)
	}
	data, _ := os.ReadFile(pidFile)
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var what string
		var pid int
		if _, err := fmt.Sscanf(line, "%s %d", &what, &pid); err == nil && pid > 0 {
			waitGone(t, pid)
		}
	}
	rec := e.lastRecord()
	if rec.Status != execlog.StatusTimeout || !rec.Truncated || rec.ExitCode != wire.ExitLimited {
		t.Errorf("record %+v", rec)
	}
}

func TestLeftoverChildIsStopped(t *testing.T) {
	e := newEnv(t, fakebackend.PackOptions{TimeoutSeconds: 20}, fakebackend.AllowAll)
	start := time.Now()
	r := e.exec("fake", "spawn", "-R", "a/b", "--exit")
	if took := time.Since(start); took > 8*time.Second {
		t.Fatalf("waited %s for a child that holds the output pipe", took)
	}
	if r.ExitCode != 0 {
		t.Fatalf("%+v", r)
	}
	waitGone(t, childPID(t, r.Stdout))
}

func TestOutputCap(t *testing.T) {
	t.Parallel()
	const limit = 100000
	e := newEnv(t, fakebackend.PackOptions{MaxOutputBytes: limit}, fakebackend.AllowAll)
	r := e.exec("fake", "flood", "-R", "a/b")
	if r.ExitCode != wire.ExitLimited || !strings.Contains(messages(r), "output cut at 100000 bytes") {
		t.Fatalf("exit %d, %v", r.ExitCode, r.Messages)
	}
	if len(r.Stdout)+len(r.Stderr) != limit {
		t.Errorf("returned %d bytes, want %d", len(r.Stdout)+len(r.Stderr), limit)
	}
	rec := e.lastRecord()
	if rec.Status != execlog.StatusOutputLimit || !rec.Truncated || rec.ResultBytes != limit {
		t.Errorf("record %+v", rec)
	}
}

func TestConcurrencyLimit(t *testing.T) {
	e := newEnv(t, fakebackend.PackOptions{Concurrency: 1}, fakebackend.AllowAll, "queue_wait: 200ms")
	var wg sync.WaitGroup
	wg.Add(1)
	var first *wire.ExecResponse
	go func() {
		defer wg.Done()
		body, _ := json.Marshal(wire.ExecRequest{Args: []string{"fake", "sleep", "-R", "a/b", "--ms", "2000"}})
		req, _ := http.NewRequest(http.MethodPost, e.base+wire.PathExec, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+e.sessionToken(alex))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return
		}
		defer resp.Body.Close()
		first = &wire.ExecResponse{}
		_ = json.NewDecoder(resp.Body).Decode(first)
	}()
	// Wait until the first request holds the slot.
	ps := e.core.packs["fake"]
	for i := 0; i < 250 && len(ps.slots) == 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	r := e.exec("fake", "echo", "-R", "a/b")
	if r.ExitCode != wire.ExitLimited || r.Decision != execlog.Limited {
		t.Fatalf("second request: %+v", r)
	}
	if rec := e.lastRecord(); rec.Decision != execlog.Limited || rec.Status != execlog.StatusNotRun || rec.DecisionSource != execlog.SourceLimit {
		t.Errorf("record %+v", rec)
	}
	wg.Wait()
	if first == nil || first.ExitCode != 0 || strings.TrimSpace(string(first.Stdout)) != "slept" {
		t.Fatalf("first request: %+v", first)
	}
	if r := e.exec("fake", "echo", "-R", "a/b"); r.ExitCode != 0 {
		t.Errorf("after the slot was freed: %+v", r)
	}
}

func TestHelpFilteredByPolicy(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, echoOnAB)
	r := e.call(wire.PathHelp, []string{"fake"}, nil)
	out := string(r.Stdout)
	if r.ExitCode != 0 || !strings.Contains(out, "echo") || strings.Contains(out, "show") || strings.Contains(out, "push") || strings.Contains(out, "sleep") {
		t.Fatalf("pack help: exit %d\n%s%v", r.ExitCode, out, r.Messages)
	}
	r = e.call(wire.PathHelp, []string{"fake", "echo"}, nil)
	out = string(r.Stdout)
	if r.ExitCode != 0 || !strings.Contains(out, "--repo, -R") || !strings.Contains(out, "--code") || strings.Contains(out, "--web") || strings.Contains(out, "--host") {
		t.Fatalf("command help: exit %d\n%s", r.ExitCode, out)
	}
	if r = e.call(wire.PathHelp, []string{"fake", "show"}, nil); r.ExitCode != wire.ExitDenied {
		t.Errorf("help for a denied command: %+v", r)
	}
	if r = e.call(wire.PathHelp, []string{"fake", "nope"}, nil); r.ExitCode != wire.ExitRefused || strings.Contains(messages(r), "show") {
		t.Errorf("help for an unknown command: %+v", r)
	}
	// A refusal lists only allowed commands too.
	if r = e.exec("fake", "nope"); strings.Contains(messages(r), "show") || !strings.Contains(messages(r), "echo") {
		t.Errorf("refusal lists denied commands: %v", r.Messages)
	}
	before := len(e.records())
	if err := fakebackend.WritePolicy(e.dir, fakebackend.AllowAll); err != nil {
		t.Fatal(err)
	}
	r = e.call(wire.PathHelp, []string{"fake"}, nil)
	if strings.Contains(string(r.Stdout), "push") {
		t.Errorf("help lists a write command:\n%s", r.Stdout)
	}
	if len(e.records()) != before {
		t.Errorf("help wrote execution records")
	}
}

func TestHelpWithoutPolicy(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, "")
	if r := e.call(wire.PathHelp, []string{"fake"}, nil); r.ExitCode != wire.ExitDenied || len(r.Stdout) > 0 {
		t.Fatalf("%+v", r)
	}
}

func TestLogHasNoSecretsOrOutput(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	secret := "glpat-" + "Zq8vT3kLm9" + "Xw2RbN5cYd"
	r := e.exec("fake", "echo", "-R", "a/b", "--secret", secret)
	if r.ExitCode != 0 {
		t.Fatalf("%+v", r)
	}
	e.exec("fake", "echo", "-R", "a/b", "--nope="+secret)
	e.exec("fake", "show", "1", "-R", "a/b", "--secret", secret)
	// Every record as JSON, and the database files' raw bytes.
	recJSON, _ := json.Marshal(e.records())
	log := string(recJSON)
	for _, name := range []string{state.DBFile, state.DBFile + "-wal"} {
		raw, err := os.ReadFile(filepath.Join(e.dir, name))
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		log += string(raw)
	}
	// The echo output holds "env", "dir" and "stdin" keys; none may be logged.
	for _, bad := range []string{secret, "Zq8vT3kLm9", `"env"`, `"stdin"`, "run-", e.core.Token()} {
		if strings.Contains(log, bad) {
			t.Errorf("the log holds %q", bad)
		}
	}
	if !strings.Contains(log, "[redacted]") {
		t.Errorf("no redaction marker in the log:\n%s", log)
	}
	recs := e.records()
	if len(recs) != 3 || recs[1].Decision != execlog.Refused || recs[1].Arguments != nil {
		t.Errorf("records %+v", recs)
	}
}

func TestUnverifiedVersion(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{Versions: ">=2.0.0 <3.0.0"}, fakebackend.AllowAll)
	if r := e.exec("fake", "echo", "-R", "a/b"); r.ExitCode != 0 {
		t.Fatalf("%+v", r)
	}
	if rec := e.lastRecord(); !rec.Unverified || rec.BackendVersionID != e.conn.BackendVersionID || e.version(rec.BackendVersionID).Version != "1.2.3" {
		t.Errorf("record %+v", rec)
	}
}

func TestIdleStop(t *testing.T) {
	dir := t.TempDir()
	packs := filepath.Join(dir, "packs")
	if err := fakebackend.WritePack(packs, fakebackend.PackOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := fakebackend.WriteConfig(dir, packs, "idle_timeout: 300ms"); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(filepath.Join(dir, state.ConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	c, err := New(Options{StateDir: dir, Config: cfg, LocalUser: alex})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Listen(); err != nil {
		t.Fatal(err)
	}
	done := make(chan string, 1)
	go func() { done <- c.Serve(context.Background()) }()
	select {
	case reason := <-done:
		if !strings.HasPrefix(reason, "idle") {
			t.Errorf("stopped because %q", reason)
		}
	case <-time.After(10 * time.Second):
		c.Stop("test")
		t.Fatal("the core did not stop when idle")
	}
}

// TestIdleCountsFromServe checks that the idle period starts when the core
// starts serving, not when New began: a slow start-up must not make a core
// stop before its first request can arrive. The core is held between New
// and Serve for longer than its idle timeout; after Serve starts it must
// stay up for at least the idle timeout (it cannot return earlier, however
// slow the machine).
func TestIdleCountsFromServe(t *testing.T) {
	dir := t.TempDir()
	packs := filepath.Join(dir, "packs")
	if err := fakebackend.WritePack(packs, fakebackend.PackOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := fakebackend.WriteConfig(dir, packs, "idle_timeout: 2s"); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(filepath.Join(dir, state.ConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	c, err := New(Options{StateDir: dir, Config: cfg, LocalUser: alex})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Listen(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2500 * time.Millisecond) // a start-up slower than the idle timeout
	done := make(chan string, 1)
	go func() { done <- c.Serve(context.Background()) }()
	select {
	case reason := <-done:
		t.Fatalf("the core stopped at once after a slow start: %s", reason)
	case <-time.After(time.Second):
	}
	select {
	case reason := <-done:
		if !strings.HasPrefix(reason, "idle") {
			t.Errorf("stopped because %q", reason)
		}
	case <-time.After(10 * time.Second):
		c.Stop("test")
		t.Fatal("the core did not stop when idle")
	}
}
