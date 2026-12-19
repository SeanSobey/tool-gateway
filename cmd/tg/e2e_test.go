package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/core"
	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/storage/sqlite"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// binDir holds this test binary, linked as tg, and the fake backend
// (cmd/fakebk, built once) as fakebk; fakeExe is that fake, the program
// every other copy of the fake is made from. Started as tg, the test binary
// is the real tg command (client and core).
var binDir, tgBin, fakeExe string

func TestMain(m *testing.M) {
	// Every core this binary starts, in this process (connect, team flow
	// and docker tests) or as a child started as tg serve, reads its own
	// PATH when it reads PATH again, never the machine's registry PATH, where
	// the developer's real backends are.
	core.UseProcessPath()
	if fakebackend.Invoked() == "tg" {
		os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
	}
	tmp := os.TempDir()
	dir, err := os.MkdirTemp(tmp, "tg-e2e-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	binDir = dir
	self, err := os.Executable()
	if err == nil {
		tgBin, err = fakebackend.Install(self, dir, "tg")
	}
	if err == nil {
		fakeExe, err = fakebackend.Build(dir)
	}
	if err == nil {
		err = fakebackend.Warm(fakeExe) // its slow first start falls here, not in a test
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		_ = state.RemoveTree(dir, tmp)
		os.Exit(1)
	}
	// Anything in this process that resolves the state folder gets a
	// throwaway one, never the real one.
	os.Setenv(state.EnvHome, filepath.Join(dir, "unused-home"))
	code := m.Run()
	_ = state.RemoveTree(dir, tmp)
	os.Exit(code)
}

// e2e is one state folder with the fake pack, used through real tg
// processes. A test that uses only an e2e (its own state folder, packs and
// working folder, and tg processes given their own environment) runs in
// parallel with the others (t.Parallel): nothing it reads or writes is
// another test's. A test that sets this process's environment (t.Setenv),
// or runs the client in this process (run, connectMain), stays sequential;
// Go runs every sequential test before the parallel ones start, so none of
// them overlaps a parallel test.
type e2e struct {
	t     *testing.T
	home  string
	cwd   string
	extra []string // extra environment for the client, and so the core
}

func newE2E(t *testing.T, opts fakebackend.PackOptions, policy string, cfgExtra ...string) *e2e {
	t.Helper()
	home := t.TempDir()
	packs := filepath.Join(t.TempDir(), "packs")
	if err := fakebackend.WritePack(packs, opts); err != nil {
		t.Fatal(err)
	}
	if err := fakebackend.WriteConfig(home, packs, cfgExtra...); err != nil {
		t.Fatal(err)
	}
	if policy != "" {
		if err := fakebackend.WritePolicy(home, policy); err != nil {
			t.Fatal(err)
		}
	}
	e := &e2e{t: t, home: home, cwd: t.TempDir()}
	t.Cleanup(e.stopCore)
	// Connections are in the database: add the fake pack's, as an
	// administrator would, then stop the core so each test starts cold.
	if code, out, errOut := e.tg("admin", "connection", "add", "--pack", "fake", "--host", fakebackend.Host, "--reason", "e2e test setup"); code != 0 {
		t.Fatalf("adding the connection: exit %d\n%s%s\ncore log:\n%s", code, out, errOut, e.coreLog())
	}
	if code, _, errOut := e.tg("core", "stop"); code != 0 {
		t.Fatalf("stopping the core: %s", errOut)
	}
	// A fresh core has no environment (D83): add the four the tests name,
	// as a platform administrator would.
	db, err := sqlite.Open(filepath.Join(home, state.DBFile))
	if err != nil {
		t.Fatal(err)
	}
	seedTestEnvironments(t, db)
	db.Close()
	return e
}

// seedTestEnvironments adds dev, sit, uat and prod (prod production) to a
// core's database when it has no environment.
func seedTestEnvironments(t *testing.T, db storage.Store) {
	t.Helper()
	err := db.Write(context.Background(), func(tx storage.Tx) error {
		p := tx.Platform()
		have, err := p.PlatformEnvironments()
		if err != nil || len(have) > 0 {
			return err
		}
		for i, label := range []string{"dev", "sit", "uat", "prod"} {
			id, err := policy.NewEnvironmentID()
			if err != nil {
				return err
			}
			if err := p.InsertEnvironment(&storage.Environment{ID: id, Label: label, IsProduction: label == "prod", Position: i + 1}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// db opens the state folder's database beside the core, for checks.
func (e *e2e) db() *sqlite.DB {
	e.t.Helper()
	db, err := sqlite.Open(filepath.Join(e.home, state.DBFile))
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { db.Close() })
	return db
}

// lastExecution reads the newest execution in any tenant of the database.
func lastExecution(t *testing.T, db storage.Store) *execlog.Record {
	t.Helper()
	var rec *execlog.Record
	err := db.Read(context.Background(), func(tx storage.Tx) error {
		tenants, err := tx.Platform().ListTenants(storage.Page{})
		if err != nil {
			return err
		}
		for _, tn := range tenants {
			recs, err := tx.Tenant(tn.ID).ListExecutions(storage.ExecutionFilter{Limit: 1})
			if err != nil {
				return err
			}
			if len(recs) > 0 && (rec == nil || recs[0].ID > rec.ID) {
				rec = recs[0]
			}
		}
		return nil
	})
	if err != nil || rec == nil {
		t.Fatalf("no execution: %v", err)
	}
	return rec
}

// stopCore stops any core this test left running.
func (e *e2e) stopCore() {
	e.tg("core", "stop")
	if s, err := state.ReadState(e.home); err == nil {
		if id, _ := state.StopCore(s); id == state.Core {
			e.t.Errorf("core %d had to be killed", s.PID)
		}
	}
}

func (e *e2e) command(args ...string) *exec.Cmd {
	cmd := exec.Command(tgBin, args...)
	cmd.Dir = e.cwd
	cmd.Env = append(os.Environ(),
		state.EnvHome+"="+e.home,
		"PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"TG_E2E_CANARY=canary-e2e-5150",
	)
	cmd.Env = append(cmd.Env, e.extra...)
	return cmd
}

func (e *e2e) tg(args ...string) (int, string, string) {
	e.t.Helper()
	cmd := e.command(args...)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	if err != nil && cmd.ProcessState == nil {
		e.t.Fatal(err)
	}
	return cmd.ProcessState.ExitCode(), out.String(), errOut.String()
}

func (e *e2e) coreLog() string {
	data, _ := os.ReadFile(filepath.Join(e.home, state.CoreLog))
	return string(data)
}

func TestE2EHappyPath(t *testing.T) {
	t.Parallel()
	e := newE2E(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	code, out, errOut := e.tg("fake", "echo", "--repo", "a/b", "--code", "7", "--stderr", "careful")
	if code != 7 {
		t.Fatalf("exit %d\nstdout %s\nstderr %s\ncore log:\n%s", code, out, errOut, e.coreLog())
	}
	var echo fakebackend.Echo
	if err := json.Unmarshal([]byte(out), &echo); err != nil {
		t.Fatalf("stdout %q: %v", out, err)
	}
	if strings.Join(echo.Args, " ") != "echo --repo a/b --code 7 --stderr careful" {
		t.Errorf("backend args %q", echo.Args)
	}
	if strings.TrimSpace(errOut) != "careful" {
		t.Errorf("stderr %q", errOut)
	}
	for k, v := range echo.Env {
		if strings.Contains(k, "CANARY") || strings.Contains(v, "canary-e2e-5150") || k == state.EnvHome {
			t.Errorf("the backend saw %s", k)
		}
	}
	if code, out, _ := e.tg("core", "status"); code != 0 || !strings.Contains(out, "running") {
		t.Errorf("status: %d %s", code, out)
	}
	code, out, _ = e.tg("log", "show", "--last", "5")
	if code != 0 || !strings.Contains(out, "fake echo") || !strings.Contains(out, "allow") {
		t.Errorf("log show: %d\n%s", code, out)
	}
	code, out, _ = e.tg("log", "show", "--json")
	var rec execlog.Record
	if code != 0 || json.Unmarshal([]byte(strings.TrimSpace(out)), &rec) != nil || rec.ExitCode != 7 {
		t.Errorf("log show --json: %d\n%s", code, out)
	}
	// The token never reaches the client's output or the logs.
	s, err := state.ReadState(e.home)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(e.home, state.DBFile))
	wal, _ := os.ReadFile(filepath.Join(e.home, state.DBFile+"-wal"))
	if strings.Contains(out+errOut+e.coreLog()+string(raw)+string(wal), s.Token) {
		t.Error("the token was printed or logged")
	}
}

func TestE2EGatewayExitCodes(t *testing.T) {
	t.Parallel()
	e := newE2E(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	cases := []struct {
		args []string
		code int
		text string
	}{
		{[]string{"fake", "echo", "--repo", "a/b", "--nope"}, wire.ExitRefused, "tg: refused (unknown_flag)"},
		{[]string{"fake", "echo", "--repo", "x/y"}, wire.ExitDenied, "tg: denied: the tenant whitelist does not allow fake echo on repository x/y"},
		{[]string{"fake", "push", "--repo", "a/b"}, wire.ExitDenied, "tg: denied: fake push is a write, and writes of fake are off on this core"},
		{[]string{"nosuch", "thing"}, wire.ExitRefused, "no pack has the command word"},
	}
	for _, c := range cases {
		code, out, errOut := e.tg(c.args...)
		if code != c.code || !strings.Contains(errOut, c.text) || out != "" {
			t.Errorf("%q: exit %d\nstdout %q\nstderr %q", c.args, code, out, errOut)
		}
	}
	code, out, _ := e.tg("fake", "--help")
	if code != 0 || !strings.Contains(out, "echo") || strings.Contains(out, "push") {
		t.Errorf("fake --help: %d\n%s", code, out)
	}
	code, out, _ = e.tg("fake", "echo", "--help")
	if code != 0 || !strings.Contains(out, "--repo") {
		t.Errorf("fake echo --help: %d\n%s", code, out)
	}
	code, out, _ = e.tg("fake")
	if code != 0 || !strings.Contains(out, "Commands you may use") {
		t.Errorf("fake: %d\n%s", code, out)
	}
}

func TestE2EHintsFromGit(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	e := newE2E(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	for _, args := range [][]string{
		{"init", "-q"},
		{"remote", "add", "origin", "https://gitlab.example.test/g/p.git"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = e.cwd
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Skipf("git %v: %v %s", args, err, out)
		}
	}
	code, out, errOut := e.tg("fake", "echo")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	var echo fakebackend.Echo
	if err := json.Unmarshal([]byte(out), &echo); err != nil {
		t.Fatal(err)
	}
	if strings.Join(echo.Args, " ") != "echo --repo g/p" {
		t.Errorf("backend args %q", echo.Args)
	}
}

func TestE2ETwoClientsStartOneCore(t *testing.T) {
	t.Parallel()
	e := newE2E(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	startedBefore := strings.Count(e.coreLog(), "core started")
	var wg sync.WaitGroup
	codes := make([]int, 3)
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cmd := e.command("fake", "echo", "--repo", "a/b")
			_ = cmd.Run()
			codes[i] = cmd.ProcessState.ExitCode()
		}()
	}
	wg.Wait()
	for i, c := range codes {
		if c != 0 {
			t.Errorf("client %d: exit %d", i, c)
		}
	}
	if n := strings.Count(e.coreLog(), "core started") - startedBefore; n != 1 {
		t.Errorf("%d cores started:\n%s", n, e.coreLog())
	}
}

func TestE2EStaleStateFile(t *testing.T) {
	t.Parallel()
	e := newE2E(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	// A pid that has exited.
	dead := exec.Command(filepath.Join(binDir, fakebackend.ExeName()), "--version")
	if err := dead.Run(); err != nil {
		t.Fatal(err)
	}
	// A live pid that is not a tg core: this test process.
	for _, pid := range []int{dead.Process.Pid, os.Getpid()} {
		stale := &state.CoreState{PID: pid, Port: 1, Token: "stale", Exe: tgBin, StartID: "1", StartedAt: time.Now()}
		if err := state.WriteState(e.home, stale); err != nil {
			t.Fatal(err)
		}
		code, _, errOut := e.tg("fake", "echo", "--repo", "a/b")
		if code != 0 {
			t.Fatalf("pid %d: exit %d: %s", pid, code, errOut)
		}
		s, err := state.ReadState(e.home)
		if err != nil || s.PID == pid || s.Token == "stale" {
			t.Fatalf("state not replaced: %+v %v", s, err)
		}
		e.stopCore()
	}
	if !state.ProcessAlive(os.Getpid()) {
		t.Fatal("unreachable")
	}
}

// TestE2EIdleStop: a core with nothing to do stops cleanly when its idle
// timeout passes: it exits 0, says why in core.log, removes its state file,
// and tg core status then says no core is running. The test starts tg serve
// itself, as the client does (its output into core.log), and waits for that
// process to exit: the only thing that must happen within the 1 s idle
// timeout is the stop itself, so no tg command has to land inside it. (Before
// the core was started with tg core start, which needs the
// client's first health check inside the 1 s, and a second start had to be
// stopped by tg core stop inside it; that half is TestE2ECoreCommands.)
func TestE2EIdleStop(t *testing.T) {
	t.Parallel()
	e := newE2E(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	// The short idle timeout from here on: the set-up's own core ran on the
	// default.
	cfg, err := os.OpenFile(filepath.Join(e.home, state.ConfigFile), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = cfg.WriteString("idle_timeout: 1s\n")
	if cerr := cfg.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		t.Fatal(err)
	}
	logf, err := os.OpenFile(filepath.Join(e.home, state.CoreLog), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer logf.Close()
	cmd := e.command("serve")
	cmd.Stdout, cmd.Stderr = logf, logf
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	// A guard against a hang, not a timing assumption: the test goes on as
	// soon as the core exits.
	select {
	case err := <-exited:
		if err != nil {
			t.Errorf("tg serve: %v\ncore log:\n%s", err, e.coreLog())
		}
	case <-time.After(2 * time.Minute):
		_ = cmd.Process.Kill()
		<-exited
		t.Fatalf("the core did not stop when idle (waited two minutes)\ncore log:\n%s", e.coreLog())
	}
	pid := cmd.Process.Pid
	log := e.coreLog()
	if !strings.Contains(log, fmt.Sprintf("core started: pid %d, ", pid)) || !strings.Contains(log, "idle timeout 1s") ||
		!strings.Contains(log, fmt.Sprintf("core stopped: pid %d, idle for 1s", pid)) {
		t.Errorf("core log does not show core %d starting on, and stopping after, a 1s idle timeout:\n%s", pid, log)
	}
	if _, err := state.ReadState(e.home); !os.IsNotExist(err) {
		t.Errorf("the state file remains after a clean stop: %v", err)
	}
	if code, out, _ := e.tg("core", "status"); code != 1 || !strings.Contains(out, "not running") {
		t.Errorf("status after idle stop: %d %s", code, out)
	}
}

// TestE2ECoreCommands: tg core start starts a core and says it is running,
// tg core stop stops it, and a second stop says none is running. The core
// runs on the default idle timeout, so it never stops by itself here.
func TestE2ECoreCommands(t *testing.T) {
	t.Parallel()
	e := newE2E(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	code, out, errOut := e.tg("core", "start")
	if code != 0 || !strings.Contains(out, "running") {
		t.Fatalf("start: %d %s %s", code, out, errOut)
	}
	code, out, _ = e.tg("core", "stop")
	if code != 0 || !strings.Contains(out, "stopped core") {
		t.Errorf("stop: %d %s", code, out)
	}
	if code, out, _ := e.tg("core", "stop"); code != 0 || !strings.Contains(out, "not running") {
		t.Errorf("second stop: %d %s", code, out)
	}
}

func TestE2ENoConfig(t *testing.T) {
	t.Parallel()
	e := newE2E(t, fakebackend.PackOptions{}, "")
	if err := os.Remove(filepath.Join(e.home, state.ConfigFile)); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := e.tg("fake", "echo", "--repo", "a/b")
	if code != wire.ExitUnavailable || !strings.Contains(errOut, "config.yaml") {
		t.Errorf("exit %d: %s", code, errOut)
	}
}

// TestMeasureOverhead reports the gateway's own time per request against the
// 50 ms budget. It runs only when TG_MEASURE is set, for example
// TG_MEASURE=200 go test ./cmd/tg -run Measure -v.
func TestMeasureOverhead(t *testing.T) {
	nText := os.Getenv("TG_MEASURE")
	if nText == "" {
		t.Skip("set TG_MEASURE=<requests> to measure")
	}
	n := 100
	fmt.Sscanf(nText, "%d", &n)
	e := newE2E(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	if code, _, errOut := e.tg("core", "start"); code != 0 {
		t.Fatal(errOut)
	}
	e.tg("fake", "echo", "--repo", "a/b") // warm up
	db := e.db()
	var gateway, backend, client, clientMinusBackend []float64
	for i := 0; i < n; i++ {
		start := time.Now()
		code, _, errOut := e.tg("fake", "echo", "--repo", "a/b")
		wall := float64(time.Since(start).Microseconds()) / 1000
		if code != 0 {
			t.Fatalf("exit %d: %s", code, errOut)
		}
		r := lastExecution(t, db)
		gateway = append(gateway, float64(r.GatewayMS))
		backend = append(backend, float64(r.BackendMS))
		client = append(client, wall)
		clientMinusBackend = append(clientMinusBackend, wall-float64(r.BackendMS))
	}
	report := func(name string, v []float64) {
		sort.Float64s(v)
		t.Logf("%-40s median %7.1f ms   p95 %7.1f ms", name, v[len(v)/2], v[(len(v)*95)/100])
	}
	t.Logf("%d requests through the tg client to a warm core, fake backend", n)
	report("gateway time in core, whole ms (log)", gateway)
	report("backend time (fake backend process)", backend)
	report("client start to finish", client)
	report("client start to finish - backend", clientMinusBackend)

	// The same requests straight to the core, for gateway time to the
	// microsecond as the core reports it in the response: with a session
	// token, then with a scope token, which adds the scope chain
	// to the read and a write for the budget.
	s, err := state.ReadState(e.home)
	if err != nil {
		t.Fatal(err)
	}
	call := func(path, tok string, body []byte, out any) int {
		req, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d%s", s.Port, path), bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode
	}
	var sess wire.SessionResponse
	if code := call(wire.PathSession, s.Token, []byte(`{}`), &sess); code != 200 {
		t.Fatalf("session: %d", code)
	}
	var created struct {
		Token string `json:"token"`
	}
	scopeBody := fmt.Sprintf(`{"commands":[{"pack":"fake","command_pattern":"echo"}],"targets":[{"pack":"fake","target_kind":"repository","pattern":"a/b"}],"max_calls":%d}`, n+10)
	if code := call("/api/v1/tenants/"+sess.TenantID+"/scopes", sess.Token, []byte(scopeBody), &created); code != 201 {
		t.Fatalf("scope: %d", code)
	}
	body := []byte(`{"args":["fake","echo","--repo","a/b"]}`)
	for _, run := range []struct{ name, tok string }{
		{"gateway time in core, session token", sess.Token},
		{"gateway time in core, scope token", created.Token},
	} {
		var precise []float64
		for i := 0; i < n; i++ {
			r := wire.ExecResponse{}
			if code := call(wire.PathExec, run.tok, body, &r); code != 200 || r.ExitCode != 0 {
				t.Fatalf("%s: %d %+v", run.name, code, r)
			}
			precise = append(precise, r.GatewayMS)
		}
		report(run.name, precise)
	}
}
