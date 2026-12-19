package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/client"
	"github.com/SeanSobey/tool-gateway/internal/config"
	"github.com/SeanSobey/tool-gateway/internal/core"
	"github.com/SeanSobey/tool-gateway/internal/credential"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// dockerCore starts a docker-mode core in this test process, on the
// fake pack, listening with TLS on 127.0.0.1 at a port the system picks, as
// a container's core would on its own address. It returns its address,
// its state folder and its client folder.
func dockerCore(t *testing.T) (string, string, string) {
	t.Helper()
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH")) // the core finds the fake here
	dir := t.TempDir()
	packs := filepath.Join(t.TempDir(), "packs")
	if err := fakebackend.WritePack(packs, fakebackend.PackOptions{}); err != nil {
		t.Fatal(err)
	}
	clientDir := filepath.Join(dir, "client")
	cfgText := fmt.Sprintf("mode: docker\ndocker:\n  owner: Alex Tester\n  listen: 127.0.0.1:0\n  client_dir: %q", filepath.ToSlash(clientDir))
	if err := fakebackend.WriteConfig(dir, packs, cfgText); err != nil {
		t.Fatal(err)
	}
	if err := fakebackend.WritePolicy(dir, fakebackend.AllowAll); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(filepath.Join(dir, state.ConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	// A memory store: no test touches the real Credential Manager.
	c, err := core.New(core.Options{StateDir: dir, Config: cfg, Logger: log.New(io.Discard, "", 0), CredentialStore: credential.NewMemory()})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Listen(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Serve(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done; c.Close() })
	return "https://127.0.0.1:" + strconv.Itoa(c.PublicPort()), dir, clientDir
}

// TestDockerModeClient: the client on the host reaches a docker-mode core
// only over HTTPS, trusting only the certificate in the core's client
// folder and sending the token from it, and never starts a core: admin
// commands, a pack command on a volume_store credential, tg ui's https
// sign-in link and tg core status work; a wrong certificate, an http
// address and a missing token are refused with exit 124 and the same tg:
// line by every command that talks to the core; a core that does not
// answer is exit 124 for all of them but core status (1) and core stop
// (123).
func TestDockerModeClient(t *testing.T) {
	base, coreDir, clientDir := dockerCore(t)
	e := &e2e{t: t, home: t.TempDir(), cwd: t.TempDir(), extra: []string{wire.EnvCoreURL + "=" + base, wire.EnvCoreDir + "=" + clientDir}}
	code, out, errOut := e.tg("core", "status")
	if code != 0 || !strings.Contains(out, "running: the core at "+base) {
		t.Fatalf("status: %d %s %s", code, out, errOut)
	}
	code, out, errOut = e.tg("admin", "credential", "add", "--provider", "volume_store", "--vars", "FAKE_TOKEN", "--reason", "the developer's own token")
	if code != 0 {
		t.Fatalf("credential add: %d %s %s", code, out, errOut)
	}
	id := ""
	for _, line := range strings.Split(out, "\n") {
		if v, ok := strings.CutPrefix(line, "id:"); ok {
			id = strings.TrimSpace(v)
		}
	}
	const token = "glpat-" + "e2e-docker-6c1d2b"
	if code, out, errOut := e.tgIn(token+"\n", "admin", "credential", "set", id, "FAKE_TOKEN", "--reason", "set the token"); code != 0 || strings.Contains(out+errOut, token) {
		t.Fatalf("credential set: %d %s %s", code, out, errOut)
	}
	if code, out, errOut := e.tg("admin", "connection", "add", "--pack", "fake", "--host", fakebackend.Host, "--credential", id, "--reason", "e2e docker connection"); code != 0 {
		t.Fatalf("connection add: %d %s %s", code, out, errOut)
	}
	code, out, errOut = e.tg("fake", "echo", "--repo", "a/b")
	if code != 0 {
		t.Fatalf("echo: %d %s %s", code, out, errOut)
	}
	var echo fakebackend.Echo
	if err := json.Unmarshal([]byte(out), &echo); err != nil {
		t.Fatal(err)
	}
	if echo.Env["FAKE_TOKEN"] != token || !strings.HasPrefix(echo.Env["FAKE_CONFIG_DIR"], filepath.Join(coreDir, core.ConnectionsDir)) {
		t.Errorf("the backend's credential and config folder: %q", echo.Env["FAKE_CONFIG_DIR"])
	}
	code, out, errOut = e.tg("ui", "--no-browser")
	if code != 0 || !strings.Contains(out, base+"/#/sign-in?code=tg_code_") {
		t.Errorf("tg ui: %d %s %s", code, out, errOut)
	}
	// The client never started a core: its state folder has no state file
	// and no core log.
	for _, f := range []string{state.StateFile, state.CoreLog} {
		if _, err := os.Stat(filepath.Join(e.home, f)); err == nil {
			t.Errorf("the client wrote %s: it started a core", f)
		}
	}

	// Every client command that talks to the core refuses each of the three
	// with exit 124 and the same tg: line: a pack command, whoami, core
	// status, start and stop, an admin command, use, tools list, scope list,
	// an agent's read and tg ui.
	commands := [][]string{
		{"fake", "echo", "--repo", "a/b"},
		{"whoami"},
		{"core", "status"},
		{"core", "start"},
		{"core", "stop"},
		{"admin", "tenant", "list"},
		{"use"},
		{"tools", "list"},
		{"scope", "list"},
		{"catalog", "search"},
		{"ui", "--no-browser"},
	}
	refused := func(name, wantText string, extra ...string) {
		t.Helper()
		first := ""
		for _, args := range commands {
			r := &e2e{t: t, home: t.TempDir(), cwd: e.cwd, extra: append(append([]string(nil), e.extra...), extra...)}
			code, out, errOut := r.tg(args...)
			if code != wire.ExitUnavailable || out != "" || !strings.HasPrefix(errOut, "tg: the core is not available: ") || !strings.Contains(errOut, wantText) {
				t.Errorf("%s, tg %s: exit %d\nstdout %q\nstderr %q", name, strings.Join(args, " "), code, out, errOut)
			}
			if first == "" {
				first = errOut
			} else if errOut != first {
				t.Errorf("%s, tg %s: a different message from tg %s:\n%q\n%q", name, strings.Join(args, " "), strings.Join(commands[0], " "), errOut, first)
			}
			if _, err := os.Stat(filepath.Join(r.home, state.StateFile)); err == nil {
				t.Errorf("%s, tg %s: the client started a core", name, strings.Join(args, " "))
			}
		}
		t.Logf("%s: %s", name, strings.TrimSpace(first))
	}
	// Another certificate for the same names, with the right token.
	other := t.TempDir()
	cc, err := core.EnsureCertificate(filepath.Join(other, "tls"), []string{"localhost", "127.0.0.1"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	tok, _ := os.ReadFile(filepath.Join(clientDir, wire.ClientTokenFile))
	wrongDir := filepath.Join(other, "client")
	_ = os.MkdirAll(wrongDir, 0o700)
	_ = os.WriteFile(filepath.Join(wrongDir, wire.ClientCertFile), cc.PEM, 0o600)
	_ = os.WriteFile(filepath.Join(wrongDir, wire.ClientTokenFile), tok, 0o600)
	refused("a wrong certificate", "certificate", wire.EnvCoreDir+"="+wrongDir)
	// Plain http.
	refused("an http address", "https", wire.EnvCoreURL+"="+strings.Replace(base, "https://", "http://", 1))
	// No token in the folder.
	noTok := filepath.Join(other, "no-token")
	_ = os.MkdirAll(noTok, 0o700)
	_ = os.WriteFile(filepath.Join(noTok, wire.ClientCertFile), mustRead(t, filepath.Join(clientDir, wire.ClientCertFile)), 0o600)
	refused("no token", "token", wire.EnvCoreDir+"="+noTok)
	// A port where nothing answers: 124 with a message saying tg never
	// starts the core, except tg core status, which says the core is not
	// answering and exits 1, as it does when no local core runs, and tg core
	// stop, which could not deliver the stop (123).
	down := wire.EnvCoreURL + "=https://127.0.0.1:1"
	for _, args := range commands {
		r := &e2e{t: t, home: t.TempDir(), cwd: e.cwd, extra: append(append([]string(nil), e.extra...), down)}
		code, out, errOut := r.tg(args...)
		switch line := strings.Join(args, " "); line {
		case "core status":
			if code != exitFailed || !strings.HasPrefix(out, "not answering: the core at https://127.0.0.1:1") {
				t.Errorf("a core that does not answer, tg %s: exit %d\nstdout %q\nstderr %q", line, code, out, errOut)
			}
		case "core stop":
			if code != wire.ExitGatewayError || out != "" || !strings.Contains(errOut, "did not take the stop") {
				t.Errorf("a core that does not answer, tg %s: exit %d\nstdout %q\nstderr %q", line, code, out, errOut)
			}
		default:
			if code != wire.ExitUnavailable || out != "" || !strings.Contains(errOut, "never starts") {
				t.Errorf("a core that does not answer, tg %s: exit %d\nstdout %q\nstderr %q", line, code, out, errOut)
			}
		}
		if _, err := os.Stat(filepath.Join(r.home, state.StateFile)); err == nil {
			t.Errorf("a core that does not answer, tg %s: the client started a core", strings.Join(args, " "))
		}
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// lockedBuffer is a log the core writes while the test reads it.
type lockedBuffer struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// TestServeDocker runs tg serve's own path in docker mode (serve, then
// serveDocker) in this process on a throwaway TG_HOME: it writes the
// client folder and no core.json, logs where it listens, answers the
// pinned client, and stops when asked (tg core stop through the client),
// returning cleanly.
func TestServeDocker(t *testing.T) {
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	home := t.TempDir()
	t.Setenv(state.EnvHome, home)
	packs := filepath.Join(t.TempDir(), "packs")
	if err := fakebackend.WritePack(packs, fakebackend.PackOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := fakebackend.WriteConfig(home, packs, "mode: docker\ndocker:\n  owner: Alex Tester\n  listen: 127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	logs := &lockedBuffer{}
	done := make(chan error, 1)
	go func() { done <- serve(context.Background(), logs) }()
	re := regexp.MustCompile(`core started in docker mode: .* for localhost, 127\.0\.0\.1 on port (\d+);`)
	var port string
	deadline := time.Now().Add(2 * time.Minute)
	for port == "" {
		if m := re.FindStringSubmatch(logs.String()); m != nil {
			port = m[1]
			break
		}
		select {
		case err := <-done:
			t.Fatalf("serve returned before listening: %v\n%s", err, logs.String())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("serve did not start:\n%s", logs.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := os.Stat(filepath.Join(home, state.StateFile)); err == nil {
		t.Error("a docker-mode core wrote core.json")
	}
	r, err := client.NewRemote("https://127.0.0.1:"+port, filepath.Join(home, "client"))
	if err != nil {
		t.Fatal(err)
	}
	c := &client.Client{Dir: t.TempDir(), Remote: r}
	var out, errOut strings.Builder
	if code := c.Status(&out, &errOut); code != 0 {
		t.Fatalf("status: %s %s", out.String(), errOut.String())
	}
	if code := c.Stop(&out, &errOut); code != 0 {
		t.Fatalf("stop: %s %s", out.String(), errOut.String())
	}
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("serve: %v", err)
		}
	case <-time.After(2 * time.Minute):
		t.Fatal("serve did not return after the stop")
	}
	if !strings.Contains(logs.String(), "core stopped") {
		t.Errorf("log:\n%s", logs.String())
	}
}
