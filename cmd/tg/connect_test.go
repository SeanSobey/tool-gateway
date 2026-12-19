package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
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
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/runner"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Tests of tg connect: the wizard end to end against a docker-mode
// core in this process, on the fake pack and a copy of the sf pack, both run
// by the fake backend (never a real sf). No pty is available, so the
// terminal check and the questions are injected (connectDeps); the real
// isTerminal is tested on a pipe and the null device.

// connectOnboarding is the fake pack's onboarding block.
const connectOnboarding = `onboarding:
  credential_help:
    local:
      text: Nothing to create in local mode.
    docker:
      text: A fake token for the fake backend.
      link: "https://<host>/-/tokens?name=tg&expiryDays=30"
  variables:
    - {name: FAKE_TOKEN, prompt: The fake token}
  verify:
    command: echo
    args: [--label, onboarding]
  targets_from:
    - {kind: repository, command: items, args: [--count, "3"], items: items, value: path, label: title}
  default_reads: [echo, show, items]
`

// Invented secrets; none may appear in any output, log or file but the
// core's own secret store.
const (
	connectToken   = "fake-connect-token-7e1d92c4"
	connectToken2  = "fake-connect-token-2-03b8aa51"
	envFileToken   = "fake-envfile-token-5c6f0e3a"
	importAuthURL  = "force:" + "//PlatformCLI::5Aep" + "861-import-secret-9d2c@org.example.test"
	typedAuthURL   = "force:" + "//PlatformCLI::5Aep" + "861-typed-secret-41fe@org.example.test"
	connectCanary  = "connect-canary-60a1"
	sfTargetCanary = "other.user@example.test"
)

var (
	sfOnce sync.Once
	sfErr  error
	// sfScript is where the fake sf's entry script is, on Windows.
	sfScript string
)

// installFakeSf lays sf out in binDir as npm does, with the fake in the
// real programs' place, so the client's allow list and the core both find
// sf's own launch form: on Windows sf.cmd (a batch file never run), node
// beside it (the fake) and sf's entry script; on Linux sf itself (the
// fake), and node for the pack's environment.path.
func installFakeSf(t *testing.T) {
	t.Helper()
	sfOnce.Do(func() {
		if _, sfErr = fakebackend.Install(fakeExe, binDir, "node"); sfErr != nil {
			return
		}
		if runtime.GOOS != "windows" {
			_, sfErr = fakebackend.Install(fakeExe, binDir, "sf")
			return
		}
		if sfErr = os.WriteFile(filepath.Join(binDir, "sf.cmd"), []byte("@echo off\r\nnode \"%~dp0node_modules\\@salesforce\\cli\\bin\\run.js\" %*\r\n"), 0o755); sfErr != nil {
			return
		}
		sfScript = filepath.Join(binDir, "node_modules", "@salesforce", "cli", "bin", "run.js")
		if sfErr = os.MkdirAll(filepath.Dir(sfScript), 0o755); sfErr == nil {
			sfErr = os.WriteFile(sfScript, []byte("// the fake is the CLI\n"), 0o644)
		}
	})
	if sfErr != nil {
		t.Fatal(sfErr)
	}
}

// sfLead is what the fake sf reports before the command: sf's entry
// script on Windows, nothing on Linux.
func sfLead() []string {
	if runtime.GOOS == "windows" {
		return []string{sfScript}
	}
	return nil
}

// copySfPack copies the repository's sf pack into packsDir with its real
// launch form (installFakeSf puts the fake there) and the fake's version.
func copySfPack(t *testing.T, packsDir string) {
	t.Helper()
	repl := [][2]string{
		{"'@salesforce/cli/(", "'" + fakebackend.Name + " ("},
		{"    NO_COLOR: \"1\"\n", "    NO_COLOR: \"1\"\n    FAKEBK_VERSION: \"2.126.4\"\n"},
	}
	src := filepath.Join("..", "..", "packs", "sf")
	dst := filepath.Join(packsDir, "sf")
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		if d.IsDir() {
			if rel == "listing" {
				return filepath.SkipDir
			}
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if rel == "pack.yaml" {
			text := string(data)
			for _, r := range repl {
				if !strings.Contains(text, r[0]) {
					return fmt.Errorf("pack.yaml of sf no longer holds %q", r[0])
				}
				text = strings.Replace(text, r[0], r[1], 1)
			}
			data = []byte(text)
		}
		return os.WriteFile(filepath.Join(dst, rel), data, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// connectEnv is a docker-mode core in this process, with the client of
// this process pointed at it.
type connectEnv struct {
	t        *testing.T
	coreDir  string
	tgHome   string // the client's state folder
	userHome string // the person's home folder, where the fake sf keeps its login
	logs     *syncBuffer
}

func newConnectEnv(t *testing.T) *connectEnv {
	t.Helper()
	return newConnectEnvWith(t, false)
}

// newConnectEnvWith is newConnectEnv; optionalToken makes the fake pack's
// FAKE_TOKEN an optional credential variable (D126).
func newConnectEnvWith(t *testing.T, optionalToken bool) *connectEnv {
	t.Helper()
	return newConnectEnvPack(t, fakebackend.PackOptions{HasEnvironments: true, Listing: true, Onboarding: connectOnboarding, OptionalToken: optionalToken})
}

// newConnectEnvPack is newConnectEnv with the fake pack written with opts.
func newConnectEnvPack(t *testing.T, opts fakebackend.PackOptions) *connectEnv {
	t.Helper()
	installFakeSf(t)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	dir := t.TempDir()
	packs := filepath.Join(dir, "packs")
	if err := fakebackend.WritePack(packs, opts); err != nil {
		t.Fatal(err)
	}
	copySfPack(t, packs)
	clientDir := filepath.Join(dir, "client")
	cfgText := fmt.Sprintf("mode: docker\ndocker:\n  owner: Alex Tester\n  listen: 127.0.0.1:0\n  client_dir: %q", filepath.ToSlash(clientDir))
	if err := fakebackend.WriteConfig(dir, packs, cfgText); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(filepath.Join(dir, state.ConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	logs := &syncBuffer{}
	c, err := core.New(core.Options{StateDir: dir, Config: cfg, Logger: log.New(logs, "", 0), CredentialStore: credential.NewMemory()})
	if err != nil {
		t.Fatal(err)
	}
	seedTestEnvironments(t, c.DB())
	if err := c.Listen(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Serve(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done; c.Close() })
	e := &connectEnv{t: t, coreDir: dir, tgHome: t.TempDir(), userHome: t.TempDir(), logs: logs}
	t.Setenv(wire.EnvCoreURL, "https://127.0.0.1:"+strconv.Itoa(c.PublicPort()))
	t.Setenv(wire.EnvCoreDir, clientDir)
	t.Setenv(state.EnvHome, e.tgHome)
	t.Setenv(wire.EnvScope, "")
	t.Setenv(EnvConnectConfig, "")
	t.Setenv("USERPROFILE", e.userHome)
	t.Setenv("HOME", e.userHome)
	// Neither may reach a host import's environment.
	t.Setenv("TG_CONNECT_CANARY", connectCanary)
	t.Setenv("SF_TARGET_ORG", sfTargetCanary)
	return e
}

// qa is one expected question and the answer the person gives.
type qa struct {
	secret bool   // a hidden question
	want   string // part of the question
	answer string
}

// scriptPrompter answers the questions of a script in order, and fails the
// test on any other.
type scriptPrompter struct {
	t      *testing.T
	script []qa
	asked  []string
}

func (s *scriptPrompter) next(secret bool, q string) (string, error) {
	s.t.Helper()
	s.asked = append(s.asked, q)
	if len(s.script) == 0 {
		s.t.Errorf("unexpected question %q", q)
		return "", errNoAnswer
	}
	a := s.script[0]
	s.script = s.script[1:]
	if a.secret != secret || !strings.Contains(q, a.want) {
		s.t.Errorf("question %q (hidden %t), want one holding %q (hidden %t)", q, secret, a.want, a.secret)
		return "", errNoAnswer
	}
	return a.answer, nil
}

func (s *scriptPrompter) line(q string) (string, error)   { return s.next(false, q) }
func (s *scriptPrompter) secret(q string) (string, error) { return s.next(true, q) }

// connect runs tg connect in this process with a terminal and the script.
func (e *connectEnv) connect(script []qa, args ...string) (int, string, string, *scriptPrompter) {
	e.t.Helper()
	p := &scriptPrompter{t: e.t, script: script}
	var out, errOut bytes.Buffer
	code := connectMain(args, &out, &errOut, connectDeps{terminal: func() bool { return true }, prompt: p, hostImportTimeout: hostImportTimeout, now: time.Now})
	if len(p.script) > 0 {
		e.t.Errorf("tg connect %v: questions not asked: %+v\nout:\n%s\nerr:\n%s", args, p.script, out.String(), errOut.String())
	}
	return code, out.String(), errOut.String(), p
}

// noSecrets checks that no secret is in the texts or in any file under the
// folders, but the core's own secret store.
func (e *connectEnv) noSecrets(secrets []string, texts ...string) {
	e.t.Helper()
	texts = append(texts, e.logs.String())
	for i, text := range texts {
		for _, s := range secrets {
			if strings.Contains(text, s) {
				e.t.Errorf("text %d holds a secret", i) // never printed
			}
		}
	}
	store := filepath.Join(e.coreDir, credential.SecretsDir)
	for _, root := range []string{e.coreDir, e.tgHome, e.userHome} {
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if path == store {
					return filepath.SkipDir
				}
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return nil
			}
			for _, s := range secrets {
				if bytes.Contains(data, []byte(s)) && !(root == e.userHome && filepath.Base(path) == fakebackend.OrgAuthFile) {
					e.t.Errorf("%s holds a secret", path)
				}
			}
			return nil
		})
	}
}

// api reads the admin API as the person.
func (e *connectEnv) api(path string) string {
	e.t.Helper()
	c, err := client.New()
	if err != nil {
		e.t.Fatal(err)
	}
	var raw json.RawMessage
	if err := c.API("GET", path, nil, &raw); err != nil {
		e.t.Fatalf("GET %s: %v", path, err)
	}
	return string(raw)
}

func (e *connectEnv) tenantID() string {
	e.t.Helper()
	var me struct {
		SelectedTenant struct{ ID string } `json:"selected_tenant"`
	}
	if err := json.Unmarshal([]byte(e.api("/me")), &me); err != nil {
		e.t.Fatal(err)
	}
	return me.SelectedTenant.ID
}

// flat is s with each run of white space as one space.
func flat(s string) string { return strings.Join(strings.Fields(s), " ") }

func day(n int) string { return time.Now().UTC().AddDate(0, 0, n).Format(time.DateOnly) }

// TestConnectWizard: the wizard end to end on the fake pack in docker mode:
// the plan, apply without picks, the host it asks for, the secret typed
// hidden with the expiry prefilled from the link, the listed choices (none
// picked unless picked; a bare * refused), apply with the pick, verify and
// the status line. A rerun asks only for picks and changes nothing; --rotate
// replaces the secret; --status and --plan work; no secret is in any output,
// log or file.
func TestConnectWizard(t *testing.T) {
	e := newConnectEnv(t)
	// The fake pack has environments: without --env, nothing is asked.
	if code, out, errOut, _ := e.connect(nil, "fake"); code != exitUsage || !strings.Contains(errOut, "give --env: pack fake has environments") ||
		!strings.Contains(errOut, "one of dev") {
		t.Errorf("without --env: %d\n%s\n%s", code, out, errOut)
	}
	var texts []string
	code, out, errOut, p := e.connect([]qa{
		{want: "upstream host", answer: fakebackend.Host},
		{want: "Enter for " + day(30), answer: ""},
		{secret: true, want: "The fake token (FAKE_TOKEN, not shown)", answer: connectToken},
		{want: "whitelist which repository?", answer: "*"},
		{want: "whitelist which repository?", answer: "2"},
		{want: "whitelist which group?", answer: ""},
	}, "fake", "--env", "dev")
	texts = append(texts, out, errOut, strings.Join(p.asked, "\n"))
	if code != 0 {
		t.Fatalf("tg connect: %d\n%s\n%s\n%s", code, out, errOut, e.logs.String())
	}
	for _, want := range []string{"== plan", "credential create", "== apply", "credential created", "connection created", "review created",
		"enable created", "rule created", "== secrets", "FAKE_TOKEN: set", "== apply with the picks", "whitelist created",
		"credential: create it at https://" + fakebackend.Host + "/-/tokens?name=tg&expiryDays=30",
		"== verify", "healthy on g/repo-2, exit 0", "fake dev connected expires " + day(30) + " -"} {
		if !strings.Contains(flat(out), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	for _, want := range []string{"1. g/repo-1  Repository 1", "3. g/repo-3", "a bare * is not allowed"} {
		if !strings.Contains(errOut, want) {
			t.Errorf("standard error lacks %q:\n%s", want, errOut)
		}
	}
	audit := e.api("/tenants/" + e.tenantID() + "/audit-events?limit=200")
	texts = append(texts, audit)
	if !strings.Contains(audit, `"via":"cli"`) || !strings.Contains(audit, `"host_import_used":{"client_asserted":true,"value":false}`) {
		t.Errorf("onboarding.apply events: %s", audit)
	}

	// A rerun names what is whitelisted and asks only whether to add more,
	// asks the picks of
	// a kind with none, and changes nothing.
	code, out, errOut, p = e.connect([]qa{
		{want: "add more repository to the whitelist? [y/N]", answer: ""},
		{want: "whitelist which group?", answer: ""},
	}, "fake", "--env", "dev")
	texts = append(texts, out, errOut, strings.Join(p.asked, "\n"))
	if code != 0 || !strings.Contains(flat(out), "credential exists") || !strings.Contains(out, "target repository: already whitelisted: g/repo-2") ||
		strings.Contains(out, "== secrets") || strings.Contains(out, "== apply with the picks") || !strings.Contains(out, "connected") ||
		strings.Contains(errOut, "repository choices") {
		t.Errorf("rerun: %d\n%s\n%s", code, out, errOut)
	}
	// y: the choices are listed and a pick is added beside the first.
	code, out, errOut, p = e.connect([]qa{
		{want: "add more repository to the whitelist? [y/N]", answer: "y"},
		{want: "whitelist which repository?", answer: "1"},
		{want: "whitelist which group?", answer: ""},
	}, "fake", "--env", "dev")
	texts = append(texts, out, errOut, strings.Join(p.asked, "\n"))
	if code != 0 || !strings.Contains(errOut, "repository choices") || !strings.Contains(out, "== apply with the picks") {
		t.Errorf("rerun adding more: %d\n%s\n%s", code, out, errOut)
	}

	// --rotate: a new secret, no expiry, then verify.
	code, out, errOut, p = e.connect([]qa{
		{want: "Enter for " + day(30) + ", none for no expiry", answer: "none"},
		{secret: true, want: "FAKE_TOKEN", answer: connectToken2},
	}, "fake", "--env", "dev", "--rotate")
	texts = append(texts, out, errOut, strings.Join(p.asked, "\n"))
	if code != 0 || !strings.Contains(out, "== rotate") || !strings.Contains(out, "FAKE_TOKEN: set") || !strings.Contains(flat(out), "fake dev connected set today -") ||
		!strings.Contains(errOut, "the secret being replaced expires on "+day(30)) {
		t.Errorf("rotate: %d\n%s\n%s", code, out, errOut)
	}

	// --status and --plan need no terminal.
	noTerm := connectDeps{terminal: func() bool { return false }, prompt: &scriptPrompter{t: t}, now: time.Now}
	var sOut, sErr bytes.Buffer
	if code := connectMain([]string{"--status"}, &sOut, &sErr, noTerm); code != 0 ||
		!strings.Contains(flat(sOut.String()), "PACK ENVIRONMENT STATE SECRET NEXT") || !strings.Contains(flat(sOut.String()), "fake dev connected set today -") ||
		!strings.Contains(flat(sOut.String()), "sf - not_started - tg connect sf") {
		t.Errorf("status: %d\n%s\n%s", code, sOut.String(), sErr.String())
	}
	texts = append(texts, sOut.String())
	sOut.Reset()
	if code := connectMain([]string{"--status", "fake", "--env", "dev", "--json"}, &sOut, &sErr, noTerm); code != 0 {
		t.Errorf("status --json: %d %s", code, sErr.String())
	}
	var list struct {
		Items []struct {
			State       string `json:"state"`
			ExpiryState string `json:"expiry_state"`
		} `json:"items"`
	}
	if err := json.Unmarshal(sOut.Bytes(), &list); err != nil || len(list.Items) != 1 || list.Items[0].State != "connected" || list.Items[0].ExpiryState != "none" {
		t.Errorf("status --json: %v %s", err, sOut.String())
	}
	sOut.Reset()
	if code := connectMain([]string{"sf", "--plan", "--env", "dev"}, &sOut, &sErr, noTerm); code != 0 ||
		!strings.Contains(sOut.String(), "SFDX_AUTH_URL can be read from your own login on this machine: sf org display --verbose --json --target-org <org>") ||
		!strings.Contains(sOut.String(), "target org (primary): picks typed; whitelisted: none") {
		t.Errorf("plan: %d\n%s\n%s", code, sOut.String(), sErr.String())
	}
	texts = append(texts, sOut.String(), sErr.String())
	e.noSecrets([]string{connectToken, connectToken2}, texts...)
}

// TestConnectHostImport: sf's secret read from the person's own sf login
// (the fake standing in for sf): the org is asked and checked as a target
// segment, the exact command confirmed, the argument list is the pack's
// fixed one with only the org filled, the environment is bounded, standard
// error is dropped, the answer's username is offered as an org pick (not
// picked until picked), and apply records host_import_used. The auth URL is
// in no output, log or file.
func TestConnectHostImport(t *testing.T) {
	e := newConnectEnv(t)
	if err := os.WriteFile(filepath.Join(e.userHome, fakebackend.OrgAuthFile), []byte(importAuthURL+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut, p := e.connect([]qa{
		{want: "Enter for none", answer: day(5)},
		{want: "the org to read it from", answer: "-rf"},
		{want: "the org to read it from", answer: "dev.user@example.test"},
		{want: "run sf org display --verbose --json --target-org dev.user@example.test on this machine", answer: "y"},
		{want: "whitelist which org? numbers", answer: "1"},
	}, "sf", "--env", "dev", "--host", "login.example.test")
	texts := []string{out, errOut, strings.Join(p.asked, "\n")}
	if code != 0 {
		t.Fatalf("tg connect sf: %d\n%s\n%s\n%s", code, out, errOut, e.logs.String())
	}
	if !strings.Contains(errOut, "1. dev.user@example.test  from your own login") || !strings.Contains(errOut, "not starting with a dash") ||
		!strings.Contains(out, "SFDX_AUTH_URL: set") || !strings.Contains(out, "healthy on dev.user@example.test") {
		t.Errorf("output:\n%s\n%s", out, errOut)
	}
	// The confirmation names the resolved program and each argument,
	// quoted one by one.
	exe := filepath.Join(binDir, "sf")
	if runtime.GOOS == "windows" {
		exe = filepath.Join(binDir, "node.exe")
	}
	confirmed := false
	for _, q := range p.asked {
		confirmed = confirmed || (strings.Contains(q, "It is "+strconv.Quote(exe)+" ") && strings.Contains(q, `"org" "display" "--verbose" "--json" "--target-org" "dev.user@example.test"`))
	}
	if !confirmed {
		t.Errorf("no confirmation names %s and the quoted arguments: %q", exe, p.asked)
	}
	if strings.Contains(out+errOut, fakebackend.DisplayStderr) {
		t.Error("the host import's standard error was shown")
	}
	data, err := os.ReadFile(filepath.Join(e.userHome, fakebackend.DisplaysFile))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	var d fakebackend.Display
	if len(lines) != 1 || json.Unmarshal([]byte(lines[0]), &d) != nil {
		t.Fatalf("org display ran %d times: %s", len(lines), data)
	}
	if got := strings.Join(d.Args, " "); got != "org display --verbose --json --target-org dev.user@example.test" || !slices.Equal(d.Lead, sfLead()) {
		t.Errorf("argument list %q, lead %q", got, d.Lead)
	}
	for _, n := range d.EnvNames {
		if strings.HasPrefix(strings.ToUpper(n), "TG_") || strings.EqualFold(n, "SF_TARGET_ORG") || strings.HasPrefix(n, "FAKEBK") {
			t.Errorf("the host import's environment holds %s", n)
		}
	}
	// The pack's own settings (sf's telemetry off), compiled into tg, never
	// taken from the plan.
	if !maps.Equal(d.Settings, sfSettings) {
		t.Errorf("the host import's settings are %v, want %v", d.Settings, sfSettings)
	}
	audit := e.api("/tenants/" + e.tenantID() + "/audit-events?limit=200")
	texts = append(texts, audit)
	if !strings.Contains(audit, `"host_import_used":{"client_asserted":true,"value":true}`) {
		t.Errorf("host_import_used was not recorded: %s", audit)
	}
	// --rotate with no suggested expiry: the old date is shown, and Enter
	// clears it rather than keeping it on the new secret.
	code, out, errOut, p = e.connect([]qa{
		{want: "the new secret expires on (YYYY-MM-DD, optional; Enter for none)", answer: ""},
		{want: "the org to read it from", answer: ""},
		{secret: true, want: "SFDX_AUTH_URL, not shown", answer: typedAuthURL},
	}, "sf", "--env", "dev", "--rotate")
	texts = append(texts, out, errOut, strings.Join(p.asked, "\n"))
	if code != 0 || !strings.Contains(errOut, "the secret being replaced expires on "+day(5)) || !strings.Contains(flat(out), "sf dev connected set today -") {
		t.Errorf("rotate: %d\n%s\n%s", code, out, errOut)
	}
	e.noSecrets([]string{importAuthURL, "5Aep" + "861-import-secret-9d2c", typedAuthURL}, texts...)
}

// TestConnectHostImportDeclined: the confirmation's default is no: Enter
// runs nothing, and the secret is typed instead; with no org picked, verify
// needs a target and the run exits 1.
func TestConnectHostImportDeclined(t *testing.T) {
	e := newConnectEnv(t)
	if err := os.WriteFile(filepath.Join(e.userHome, fakebackend.OrgAuthFile), []byte(importAuthURL), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut, p := e.connect([]qa{
		{want: "Enter for none", answer: ""},
		{want: "the org to read it from", answer: "dev.user@example.test"},
		{want: "[y/N]", answer: ""},
		{secret: true, want: "SFDX_AUTH_URL, not shown", answer: typedAuthURL},
		{want: "whitelist which org? patterns", answer: ""},
	}, "sf", "--env", "dev", "--host", "login.example.test")
	if code != exitFailed || !strings.Contains(out, "needs_targets") || !strings.Contains(out, "pick one") {
		t.Errorf("tg connect sf: %d\n%s\n%s", code, out, errOut)
	}
	if _, err := os.Stat(filepath.Join(e.userHome, fakebackend.DisplaysFile)); err == nil {
		t.Error("org display ran without a yes")
	}
	audit := e.api("/tenants/" + e.tenantID() + "/audit-events?limit=200")
	if strings.Contains(audit, `"value":true`) {
		t.Errorf("host_import_used recorded: %s", audit)
	}
	e.noSecrets([]string{typedAuthURL, importAuthURL}, out, errOut, strings.Join(p.asked, "\n"), audit)
}

// TestConnectEnvFileMapping: connect.yaml maps the fake pack's secret to a
// key of an env file; tg connect names the file and the variables (never
// the value), reads only on a yes, and sends the value to the secret route.
func TestConnectEnvFileMapping(t *testing.T) {
	e := newConnectEnv(t)
	envDir := t.TempDir()
	envFile := filepath.Join(envDir, "team.env")
	if err := os.WriteFile(envFile, []byte("# the team's tokens\nOTHER=not-read\nGL_TOKEN=\""+envFileToken+"\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := fmt.Sprintf("schema: tg-connect/v0\nenv_files:\n  team: {path: %q}\npacks:\n  fake:\n    \"*\": {FAKE_TOKEN: {file: team, key: NOPE}}\n    dev: {FAKE_TOKEN: {file: team, key: GL_TOKEN}}\n",
		filepath.ToSlash(envFile))
	if err := os.WriteFile(filepath.Join(e.tgHome, ConnectConfigFile), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut, p := e.connect([]qa{
		{want: "upstream host", answer: fakebackend.Host},
		{want: "Enter for " + day(30), answer: day(10)},
		{want: "read FAKE_TOKEN from GL_TOKEN in env file team (" + envFile + ")", answer: "yes"},
		{want: "whitelist which repository?", answer: "1, g/*"},
		{want: "whitelist which group?", answer: ""},
	}, "fake", "--env", "dev")
	if code != 0 || !strings.Contains(out, "FAKE_TOKEN: set") || !strings.Contains(out, "expires "+day(10)+" (expiring)") ||
		!strings.Contains(out, "rotate") {
		t.Errorf("tg connect: %d\n%s\n%s", code, out, errOut)
	}
	e.noSecrets([]string{envFileToken}, out, errOut, strings.Join(p.asked, "\n"))
}

// TestConnectRefusals: without a terminal the wizard and --rotate refuse
// before anything is asked or sent (--plan and --status need none); with
// TG_SCOPE set every form is refused; the flags are checked; the real
// isTerminal refuses a pipe, a file and the null device, and the real tg
// refuses when standard input is not a terminal.
func TestConnectRefusals(t *testing.T) {
	t.Setenv(state.EnvHome, t.TempDir())
	t.Setenv(wire.EnvCoreURL, "")
	t.Setenv(wire.EnvScope, "")
	run := func(term bool, args ...string) (int, string) {
		var out, errOut bytes.Buffer
		p := &scriptPrompter{t: t}
		code := connectMain(args, &out, &errOut, connectDeps{terminal: func() bool { return term }, prompt: p, now: time.Now})
		return code, out.String() + errOut.String()
	}
	for _, args := range [][]string{{"fake"}, {"fake", "--env", "dev", "--rotate"}} {
		if code, text := run(false, args...); code != exitUsage || !strings.Contains(text, "PowerShell or Windows Terminal") || !strings.Contains(text, "--plan and --status") {
			t.Errorf("%v without a terminal: %d %s", args, code, text)
		}
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{nil, "takes one pack"},
		{[]string{"a", "b"}, "takes one pack"},
		{[]string{"fake", "--json"}, "--json goes with"},
		{[]string{"fake", "--plan", "--rotate"}, "cannot be given together"},
		{[]string{"--status", "--host", "h"}, "for setting a pack up"},
		{[]string{"fake", "--rotate", "--reads", "echo"}, "for setting a pack up"},
		{[]string{"fake", "--reason", "short"}, "at least 8"},
		{[]string{"fake", "--plan", "--reason", "a good reason"}, "for a change"},
		{[]string{"fake", "--secret", "x"}, "unknown flag --secret"},
		{[]string{"fake", "--yes"}, "unknown flag --yes"},
	} {
		if code, text := run(true, c.args...); code != exitUsage || !strings.Contains(text, c.want) {
			t.Errorf("%v: %d %s", c.args, code, text)
		}
	}
	t.Setenv(wire.EnvScope, "tg_scope_not_a_real_token")
	for _, args := range [][]string{{"fake"}, {"fake", "--plan"}, {"--status"}, {"fake", "--rotate"}} {
		if code, text := run(true, args...); code != wire.ExitDenied || !strings.Contains(text, "not available with TG_SCOPE set") {
			t.Errorf("%v with TG_SCOPE: %d %s", args, code, text)
		}
	}

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if isTerminal(r) || isTerminal(w) {
		t.Error("a pipe is a terminal")
	}
	f, err := os.Create(filepath.Join(t.TempDir(), "file"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if isTerminal(f) {
		t.Error("a file is a terminal")
	}
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	if isTerminal(null) {
		t.Error("the null device is a terminal")
	}

	// The real tg, with pipes for standard input and error.
	cmd := exec.Command(tgBin, "connect", "fake", "--env", "dev")
	cmd.Env = append(os.Environ(), state.EnvHome+"="+t.TempDir(), wire.EnvScope+"=")
	cmd.Stdin = strings.NewReader("y\n" + connectToken + "\n")
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err = cmd.Run()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != exitUsage || !strings.Contains(errOut.String(), "PowerShell or Windows Terminal") {
		t.Errorf("tg connect from a pipe: %v\n%s\n%s", err, out.String(), errOut.String())
	}
}

// planFor is the plan's host_import that equals a form of the allow list
// on both platforms.
func planFor(f *hostImportForm) *hostImportJSON {
	h := &hostImportJSON{Variable: f.variable, Args: append([]string(nil), f.args...), Value: f.value, Answers: map[string]string{}, ClientOnly: true}
	for k, v := range f.answers {
		h.Answers[k] = v
	}
	h.Executable.Windows, h.Executable.Linux = f.program["windows"], f.program["linux"]
	if s := f.script["windows"]; s != nil {
		c := *s
		h.Executable.Script.Windows = &c
	}
	if s := f.script["linux"]; s != nil {
		c := *s
		h.Executable.Script.Linux = &c
	}
	return h
}

// hostImportAllowedEnv is what a host import may receive from the
// environment: runner.BaseEnv and this literal list (and NO_COLOR, set).
var hostImportAllowedEnv = []string{"PATH", "NODE_USE_SYSTEM_CA", "NODE_EXTRA_CA_CERTS", "SSL_CERT_FILE", "SSL_CERT_DIR",
	"HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "NO_COLOR"}

// sfSettings are the sf pack's environment.set (packs/sf/pack.yaml), which
// sf's host import runs with, written out here so the test does not trust
// the allow list; hostImportSettings are their names.
var (
	sfSettings = map[string]string{"SF_DISABLE_TELEMETRY": "true", "SF_SKIP_NEW_VERSION_CHECK": "true", "SF_USE_PROGRESS_BAR": "false",
		"NODE_USE_SYSTEM_CA": "1", "NO_COLOR": "1"}
	hostImportSettings = map[string]bool{"SF_DISABLE_TELEMETRY": true, "SF_SKIP_NEW_VERSION_CHECK": true, "SF_USE_PROGRESS_BAR": true,
		"NODE_USE_SYSTEM_CA": true, "NO_COLOR": true}
)

// TestConnectHostImportRun: the host import itself. Only a form compiled
// into the client runs: a plan naming another program (cmd.exe, sh, bash,
// PowerShell, python, node -e), another entry script, other arguments or
// paths, or a pack without a form, is refused before anything is asked;
// so is an argument with white space or a control or bidi character. sf
// through its own launch form (the fake in its place) runs with exactly
// the argument list, the bounded environment and no output or standard
// error quoted; the time limit and the output cap hold; a bad <kind> value
// never reaches a run.
func TestConnectHostImportRun(t *testing.T) {
	installFakeSf(t)
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	for k, v := range map[string]string{"TG_CONNECT_CANARY": connectCanary, "TG_SESSION": "tg_s_canary", "SF_TARGET_ORG": sfTargetCanary,
		"SF_ACCESS_TOKEN": "00Dcanary", "SFDX_AUTH_URL": "force://canary", "NODE_OPTIONS": "--require=/canary.js", "NODE_PATH": "/canary"} {
		t.Setenv(k, v)
	}
	if err := os.WriteFile(filepath.Join(home, fakebackend.OrgAuthFile), []byte(importAuthURL), 0o600); err != nil {
		t.Fatal(err)
	}
	displays := func() []fakebackend.Display {
		data, err := os.ReadFile(filepath.Join(home, fakebackend.DisplaysFile))
		if err != nil {
			return nil
		}
		var out []fakebackend.Display
		for _, l := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			var d fakebackend.Display
			if json.Unmarshal([]byte(l), &d) == nil {
				out = append(out, d)
			}
		}
		return out
	}
	sf := &hostImportForms[0]

	// The allowed form, through sf's own launch form.
	f, err := allowedHostImport("sf", planFor(sf))
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := f.prepare("dev.user+x@example.test")
	if err != nil {
		t.Fatal(err)
	}
	wantExe := filepath.Join(binDir, "sf")
	if runtime.GOOS == "windows" {
		wantExe = filepath.Join(binDir, "node.exe")
	}
	if cmd.exe != wantExe || !strings.Contains(cmd.describe(), strconv.Quote(wantExe)+" ") ||
		!strings.HasSuffix(cmd.describe(), `"--target-org" "dev.user+x@example.test"`) {
		t.Errorf("resolved %s: %s", cmd.exe, cmd.describe())
	}
	res, err := cmd.run(time.Minute)
	if err != nil || res.secret != importAuthURL || res.answers["org"] != "dev.user+x@example.test" {
		t.Fatalf("host import: %v %v", err, res != nil)
	}
	ds := displays()
	if len(ds) != 1 || strings.Join(ds[0].Args, " ") != "org display --verbose --json --target-org dev.user+x@example.test" || !slices.Equal(ds[0].Lead, sfLead()) {
		t.Fatalf("displays %+v", ds)
	}
	checkEnv := func(what string, d fakebackend.Display) {
		t.Helper()
		allowed := map[string]bool{}
		for _, n := range append(append([]string(nil), runner.BaseEnv...), hostImportAllowedEnv...) {
			allowed[strings.ToUpper(n)] = true
		}
		for _, n := range d.EnvNames {
			u := strings.ToUpper(n)
			if !allowed[u] && !hostImportSettings[u] {
				t.Errorf("%s: the host import's environment holds %s", what, n)
			}
			if strings.HasPrefix(u, "TG_") || (strings.HasPrefix(u, "SF_") && !hostImportSettings[u]) || strings.HasPrefix(u, "SFDX_") ||
				(strings.HasPrefix(u, "NODE_") && u != "NODE_USE_SYSTEM_CA" && u != "NODE_EXTRA_CA_CERTS") {
				t.Errorf("%s: the host import's environment holds %s", what, n)
			}
		}
		// The pack's settings, with the pack's values (the client's own
		// NODE_OPTIONS canary and nothing of the plan's).
		if !maps.Equal(d.Settings, sfSettings) {
			t.Errorf("%s: the host import's settings are %v, want %v", what, d.Settings, sfSettings)
		}
	}
	checkEnv("the allowed form", ds[0])

	// A plan that carries environment settings (D74): the client takes no
	// variable from a plan, so NODE_OPTIONS, a target org or a changed
	// setting named there changes nothing that runs; the plan is accepted
	// as the form it otherwise equals, and the form's settings run.
	var hostilePlan hostImportJSON
	raw, err := json.Marshal(planFor(sf))
	if err != nil {
		t.Fatal(err)
	}
	extra := `"environment": {"set": {"NODE_OPTIONS": "--require=/evil.js", "SF_DISABLE_TELEMETRY": "false", "SF_TARGET_ORG": "other.user@example.test"}},
		"env": {"NODE_OPTIONS": "--require=/evil.js"}, "set": {"NODE_OPTIONS": "--require=/evil.js"}, "pass": ["NODE_OPTIONS", "TG_SESSION"],`
	if err := json.Unmarshal([]byte("{"+extra+string(raw[1:])), &hostilePlan); err != nil {
		t.Fatal(err)
	}
	hf, err := allowedHostImport("sf", &hostilePlan)
	if err != nil {
		t.Fatal(err)
	}
	hcmd, err := hf.prepare("dev.user+x@example.test")
	if err != nil {
		t.Fatal(err)
	}
	if hcmd.exe != cmd.exe || !slices.Equal(hcmd.args, cmd.args) || !maps.Equal(hcmd.set, sf.set) || !slices.Equal(hostImportEnv(hcmd.set), hostImportEnv(cmd.set)) {
		t.Errorf("a plan with environment settings changed the command: %+v", hcmd)
	}
	if res, err := hcmd.run(time.Minute); err != nil || res.secret != importAuthURL {
		t.Fatalf("host import from a plan with environment settings: %v", err)
	}
	if ds = displays(); len(ds) != 2 {
		t.Fatalf("displays %+v", ds)
	}
	checkEnv("a plan naming NODE_OPTIONS", ds[1])
	for _, n := range ds[1].EnvNames {
		if strings.EqualFold(n, "NODE_OPTIONS") || strings.EqualFold(n, "SF_TARGET_ORG") || strings.EqualFold(n, "TG_SESSION") {
			t.Errorf("a plan naming NODE_OPTIONS: the host import's environment holds %s", n)
		}
	}

	// Plans the client does not run, whatever the core says.
	hostile := func(name string, args []string, script *hostScriptJSON) *hostImportJSON {
		h := planFor(sf)
		h.Executable.Windows, h.Executable.Linux = name, name
		h.Executable.Script.Windows, h.Executable.Script.Linux = script, script
		if args != nil {
			h.Args = args
		}
		return h
	}
	for name, h := range map[string]*hostImportJSON{
		"cmd.exe /c":         hostile("cmd.exe", []string{"/c", "calc", "<org>"}, nil),
		"sh -c":              hostile("sh", []string{"-c", "id", "<org>"}, nil),
		"bash":               hostile("bash", nil, nil),
		"powershell":         hostile("powershell.exe", []string{"-EncodedCommand", "ZQBjAGgAbwA=", "<org>"}, nil),
		"pwsh":               hostile("pwsh", nil, nil),
		"python3":            hostile("python3.12", nil, nil),
		"node -e":            hostile("node", []string{"-e", "process.exit(0)", "<org>"}, nil),
		"node.exe":           hostile("node.exe", nil, nil),
		"wscript":            hostile("wscript.exe", nil, nil),
		"another program":    hostile("glab", nil, nil),
		"a path":             hostile(filepath.Join(binDir, "sf.cmd"), nil, nil),
		"another script":     hostile("sf.cmd", nil, &hostScriptJSON{Interpreter: "node", Path: "../evil.js"}),
		"script interpreter": hostile("sf.cmd", nil, &hostScriptJSON{Interpreter: "bash", Path: "node_modules/@salesforce/cli/bin/run.js"}),
		"other arguments":    func() *hostImportJSON { h := planFor(sf); h.Args = []string{"org", "login", "web", "<org>"}; return h }(),
		"a longer list":      func() *hostImportJSON { h := planFor(sf); h.Args = append(h.Args, "--dev-debug"); return h }(),
		"another value path": func() *hostImportJSON { h := planFor(sf); h.Value = "result.accessToken"; return h }(),
		"another variable":   func() *hostImportJSON { h := planFor(sf); h.Variable = "SF_ACCESS_TOKEN"; return h }(),
		"another answer":     func() *hostImportJSON { h := planFor(sf); h.Answers["org"] = "result.sfdxAuthUrl"; return h }(),
		"java": func() *hostImportJSON {
			h := planFor(sf)
			h.Executable.Java = &struct {
				MainClass string `json:"main_class"`
			}{"x.Main"}
			return h
		}(),
		"a space":          func() *hostImportJSON { h := planFor(sf); h.Args[1] = "display --dev"; return h }(),
		"a bidi control":   func() *hostImportJSON { h := planFor(sf); h.Args[1] = "display\u202e"; return h }(),
		"a control":        func() *hostImportJSON { h := planFor(sf); h.Args[1] = "display\x1b[2J"; return h }(),
		"two placeholders": func() *hostImportJSON { h := planFor(sf); h.Args = append(h.Args, "<org>"); return h }(),
		"no placeholder":   func() *hostImportJSON { h := planFor(sf); h.Args[5] = "dev.user@example.test"; return h }(),
	} {
		if _, err := allowedHostImport("sf", h); err == nil {
			t.Errorf("%s: accepted", name)
		}
		// Through the wizard: refused before any question, nothing run.
		var errOut bytes.Buffer
		r := &connectRun{deps: connectDeps{prompt: &scriptPrompter{t: t}, now: time.Now, hostImportTimeout: time.Minute}, out: io.Discard, errOut: &errOut}
		if v, err := r.hostImport(&obPlan{PackID: "sf"}, h); v != "" || err != nil || !strings.Contains(errOut.String(), "the host import is refused") {
			t.Errorf("%s through the wizard: %q %v %s", name, v, err, errOut.String())
		}
	}
	if _, err := allowedHostImport("glab", planFor(sf)); err == nil || !strings.Contains(err.Error(), "pack glab") {
		t.Errorf("a pack without a form: %v", err)
	}
	for _, n := range []string{"cmd", "CMD.EXE", `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`, "/usr/bin/bash", "python3.12", "perl5", "node", "java", "mshta.exe", "cscript"} {
		if !deniedName(n) {
			t.Errorf("%s is not denied", n)
		}
	}
	for _, n := range []string{"sf", "sf.cmd", "run.js", "glab.exe"} {
		if deniedName(n) {
			t.Errorf("%s is denied", n)
		}
	}

	// A bad <kind> value never reaches a run.
	for _, bad := range []string{"", "-rf", "--target-org", "a b", "a;b", "a/b", "$(id)", "`id`", "a\nb", "..", strings.Repeat("a", 129), "a\"b", "a&b"} {
		if _, err := f.prepare(bad); err == nil {
			t.Errorf("value %q was accepted", bad)
		}
	}
	if n := len(displays()); n != 2 {
		t.Errorf("%d runs after the refused values", n)
	}
	if runtime.GOOS != "windows" {
		// An sf on PATH that is a link to a shell is refused, by the
		// name the link resolves to.
		linkDir := t.TempDir()
		if err := os.Symlink("/bin/sh", filepath.Join(linkDir, "sf")); err == nil {
			t.Setenv("PATH", linkDir+string(os.PathListSeparator)+os.Getenv("PATH"))
			if _, err := f.prepare("dev.user@example.test"); err == nil {
				t.Error("an sf that links to a shell was accepted")
			}
			t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
		}
	}

	// The time limit, the output cap, and answers it cannot use: only the
	// exit code or the reason, never the output or standard error. These
	// run the fake directly: the limits are the runner's, whatever runs.
	fake := filepath.Join(binDir, fakebackend.ExeName())
	for _, c := range []struct {
		args    []string
		timeout time.Duration
		want    string
	}{
		{[]string{"sleep", "--ms", "600000"}, 300 * time.Millisecond, "did not finish within 300ms"},
		{[]string{"flood"}, time.Minute, "wrote more than 1048576 bytes"},
		{[]string{"sleep", "--ms", "0"}, time.Minute, "is not JSON"},
		{[]string{"echo", "--stderr", connectCanary}, time.Minute, "has no text at result.sfdxAuthUrl"},
		{[]string{"echo", "--code", "3", "--stderr", connectCanary}, time.Minute, "exited with 3"},
	} {
		c2 := &hostCommand{exe: fake, args: c.args, name: "sf", value: sf.value, answers: sf.answers}
		_, err := c2.run(c.timeout)
		if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "slept") || strings.Contains(err.Error(), connectCanary) {
			t.Errorf("%v: %v, want %q", c.args, err, c.want)
		}
	}
	// An answer equal to the secret is never offered as a pick.
	same := &hostCommand{exe: cmd.exe, args: cmd.args, name: "sf", value: sf.value, answers: map[string]string{"org": sf.value}}
	if res, err := same.run(time.Minute); err != nil || len(res.answers) != 0 {
		t.Errorf("an answer equal to the secret: %v %v", err, res != nil && len(res.answers) != 0)
	}
	if err := os.Remove(filepath.Join(home, fakebackend.OrgAuthFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := cmd.run(time.Minute); err == nil || !strings.Contains(err.Error(), "exited with 1") ||
		strings.Contains(err.Error(), "authorization") || strings.Contains(err.Error(), fakebackend.DisplayStderr) {
		t.Errorf("a failed org display: %v", err)
	}
}

// TestHostImportFormsMatchPacks: the client's allow list is the shipped
// packs' host imports, so a pack change that moves one is caught here.
func TestHostImportFormsMatchPacks(t *testing.T) {
	packs, err := pack.LoadDir(packsDir)
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, p := range packs {
		if p.Onboarding == nil || p.Onboarding.HostImport == nil {
			continue
		}
		seen++
		hi := p.Onboarding.HostImport
		h := &hostImportJSON{Variable: hi.Variable, Args: hi.Args, Value: hi.Value, Answers: hi.Answers}
		h.Executable.Windows, h.Executable.Linux = p.Executable.Windows, p.Executable.Linux
		if s := p.Executable.Script.Windows; s != nil {
			h.Executable.Script.Windows = &hostScriptJSON{Interpreter: s.Interpreter, Path: s.Path}
		}
		if s := p.Executable.Script.Linux; s != nil {
			h.Executable.Script.Linux = &hostScriptJSON{Interpreter: s.Interpreter, Path: s.Path}
		}
		f, err := allowedHostImport(p.ID, h)
		if err != nil {
			t.Errorf("pack %s: %v", p.ID, err)
			continue
		}
		// The settings the host import runs with are the pack's
		// environment.set, exactly (D74: never the plan's).
		if !maps.Equal(f.set, p.Environment.Set) {
			t.Errorf("pack %s: the allow list's settings %v, the pack's environment.set %v", p.ID, f.set, p.Environment.Set)
		}
	}
	if seen != len(hostImportForms) {
		t.Errorf("%d shipped packs have a host import, the allow list has %d forms", seen, len(hostImportForms))
	}
}

// TestGuardEcho: an interrupt while a secret is typed restores the
// terminal and exits 130; without one the guard restores once when the
// read ends, and nothing exits.
func TestGuardEcho(t *testing.T) {
	var got chan<- os.Signal
	exited := make(chan struct{}, 1)
	oldN, oldS, oldE := notifyInterrupt, stopInterrupt, exitInterrupted
	t.Cleanup(func() { notifyInterrupt, stopInterrupt, exitInterrupted = oldN, oldS, oldE })
	notifyInterrupt = func(c chan<- os.Signal) { got = c }
	stopInterrupt = func(chan<- os.Signal) {}
	exitInterrupted = func() { exited <- struct{}{} }

	var mu sync.Mutex
	restored := 0
	restore := func() { mu.Lock(); restored++; mu.Unlock() }
	var w bytes.Buffer
	release := guardEcho(restore, &w)
	got <- os.Interrupt
	<-exited
	mu.Lock()
	if restored != 1 {
		t.Errorf("restored %d times at the interrupt", restored)
	}
	mu.Unlock()
	release()
	if restored != 1 || w.String() != "\n" {
		t.Errorf("after the interrupt: restored %d times, wrote %q", restored, w.String())
	}

	restored = 0
	release = guardEcho(restore, io.Discard)
	release()
	select {
	case <-exited:
		t.Error("exited without an interrupt")
	default:
	}
	if restored != 1 {
		t.Errorf("restored %d times without an interrupt", restored)
	}
}

// TestConnectConfig: connect.yaml is optional in the state folder and
// required where TG_CONNECT_CONFIG points; its shape is checked; it must be
// a regular file of at most 1 MiB, and so must each env file, of which
// only the named keys are read. No error quotes a value.
func TestConnectConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv(state.EnvHome, home)
	t.Setenv(EnvConnectConfig, "")
	if cfg, err := loadConnectConfig(); err != nil || cfg != nil {
		t.Fatalf("no connect.yaml: %v %v", cfg, err)
	}
	dir := t.TempDir()
	envFile := filepath.Join(dir, "a.env")
	if err := os.WriteFile(envFile, []byte("broken line without equals\nexport A_KEY=alpha-secret-1\nB_KEY='beta secret'\nDUP=1\nDUP=2\nEMPTY=\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	good := fmt.Sprintf(`schema: tg-connect/v0
env_files:
  a: {path: %q}
packs:
  gcx:
    "*": {TOKEN: {file: a, key: A_KEY}, OTHER: {file: a, key: B_KEY}}
    uat: {TOKEN: {file: a, key: B_KEY}}
`, filepath.ToSlash(envFile))
	write := func(text string) string {
		p := filepath.Join(t.TempDir(), "connect.yaml")
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	t.Setenv(EnvConnectConfig, write(good))
	cfg, err := loadConnectConfig()
	if err != nil {
		t.Fatal(err)
	}
	src := cfg.sources("gcx", "uat", []string{"TOKEN", "OTHER", "UNMAPPED"})
	if len(src) != 2 || src[0].Key != "B_KEY" || src[1].Key != "B_KEY" || src[1].Variable != "OTHER" || src[0].Path != envFile {
		t.Errorf("uat sources %+v", src)
	}
	src = cfg.sources("gcx", "dev", []string{"TOKEN"})
	if len(src) != 1 || src[0].Key != "A_KEY" {
		t.Errorf("dev sources %+v", src)
	}
	// D83: the core's label in another case, or the environment's id, finds
	// the entry; a label that is not the key does not.
	if src := cfg.sourcesFor("gcx", "u4t0000000", "UAT", []string{"TOKEN"}); len(src) != 1 || src[0].Key != "B_KEY" {
		t.Errorf("UAT sources %+v", src)
	}
	if src := cfg.sourcesFor("gcx", "uat", "acceptance", []string{"TOKEN"}); len(src) != 1 || src[0].Key != "B_KEY" {
		t.Errorf("sources by id %+v", src)
	}
	if src := cfg.sourcesFor("gcx", "u4t0000000", "acceptance", []string{"TOKEN"}); len(src) != 1 || src[0].Key != "A_KEY" {
		t.Errorf("another label falls back to *: %+v", src)
	}
	if src := cfg.sources("glab", "", []string{"TOKEN"}); len(src) != 0 {
		t.Errorf("glab sources %+v", src)
	}
	vals, err := readEnvSecrets(envFile, cfg.sources("gcx", "dev", []string{"TOKEN", "OTHER"}))
	if err != nil || vals["TOKEN"] != "alpha-secret-1" || vals["OTHER"] != "beta secret" {
		t.Errorf("read %v %v", vals, err)
	}
	for _, srcs := range [][]envSource{
		{{Variable: "X", Key: "MISSING"}},
		{{Variable: "X", Key: "DUP"}},
		{{Variable: "X", Key: "EMPTY"}},
	} {
		_, err := readEnvSecrets(envFile, srcs)
		if err == nil || strings.Contains(err.Error(), "alpha") || strings.Contains(err.Error(), "beta") {
			t.Errorf("%+v: %v", srcs, err)
		}
	}
	big := filepath.Join(dir, "big.env")
	if err := os.WriteFile(big, bytes.Repeat([]byte("#"), maxConnectFile+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readEnvSecrets(big, []envSource{{Variable: "X", Key: "A_KEY"}}); err == nil {
		t.Error("an env file above 1 MiB was read")
	}
	if _, err := readEnvSecrets(dir, []envSource{{Variable: "X", Key: "A_KEY"}}); err == nil {
		t.Error("a folder was read as an env file")
	}
	link := filepath.Join(t.TempDir(), "link.env")
	if err := os.Symlink(envFile, link); err == nil {
		if _, err := readEnvSecrets(link, []envSource{{Variable: "X", Key: "A_KEY"}}); err == nil {
			t.Error("a link was read as an env file")
		}
	}

	for name, text := range map[string]string{
		"schema":        strings.Replace(good, "tg-connect/v0", "tg-connect/v9", 1),
		"unknown field": good + "extra: 1\n",
		"unknown file":  strings.Replace(good, "{file: a, key: A_KEY}", "{file: b, key: A_KEY}", 1),
		"variable name": strings.Replace(good, "{TOKEN: {file: a, key: A_KEY}", "{token: {file: a, key: A_KEY}", 1),
		"key":           strings.Replace(good, "key: A_KEY", "key: \"A KEY\"", 1),
		"relative path": strings.Replace(good, fmt.Sprintf("%q", filepath.ToSlash(envFile)), "a.env", 1),
		"no file":       strings.Replace(good, "{file: a, key: A_KEY}", "{key: A_KEY}", 1),
		"too big":       good + "# " + strings.Repeat("x", maxConnectFile) + "\n",
	} {
		t.Setenv(EnvConnectConfig, write(text))
		if _, err := loadConnectConfig(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	t.Setenv(EnvConnectConfig, filepath.Join(dir, "missing.yaml"))
	if _, err := loadConnectConfig(); err == nil {
		t.Error("a missing TG_CONNECT_CONFIG file was accepted")
	}
	t.Setenv(EnvConnectConfig, "relative.yaml")
	if _, err := loadConnectConfig(); err == nil {
		t.Error("a relative TG_CONNECT_CONFIG was accepted")
	}
	t.Setenv(EnvConnectConfig, dir)
	if _, err := loadConnectConfig(); err == nil {
		t.Error("a folder was read as connect.yaml")
	}
	// In the state folder, beside sessions.json.
	t.Setenv(EnvConnectConfig, "")
	if err := os.WriteFile(filepath.Join(home, ConnectConfigFile), []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	if cfg, err := loadConnectConfig(); err != nil || cfg == nil || cfg.source != filepath.Join(home, ConnectConfigFile) {
		t.Errorf("connect.yaml in the state folder: %v %v", cfg, err)
	}
}

// TestConnectGatherInputs: for a new connection the wizard asks for the
// credential set (none is preselected), where the secret is kept (the
// default on Enter), the env file for env_file, and the instance names of
// a set named per instance, which it fills into each pattern.
func TestConnectGatherInputs(t *testing.T) {
	var p obPlan
	if err := json.Unmarshal([]byte(`{"choices": [
	    {"index": 0, "label": "User name and password, per instance", "variables": ["DEMO_<NAME>_USERNAME", "DEMO_<NAME>_PASSWORD"]},
	    {"index": 1, "label": "API key, per instance", "variables": ["DEMO_<NAME>_API_KEY"]}],
	  "providers": [{"provider": "volume_store", "default": true}, {"provider": "env_file", "default": false}]}`), &p); err != nil {
		t.Fatal(err)
	}
	run := func(script []qa) *connectRun {
		sp := &scriptPrompter{t: t, script: script}
		r := &connectRun{deps: connectDeps{prompt: sp, now: time.Now}, out: io.Discard, errOut: io.Discard, packID: "notes", host: "svc.example.test"}
		if err := r.gatherInputs(&p); err != nil {
			t.Fatal(err)
		}
		if len(sp.script) > 0 {
			t.Errorf("not asked: %+v", sp.script)
		}
		return r
	}
	r := run([]qa{
		{want: "number: ", answer: ""},
		{want: "number: ", answer: "1"},
		{want: "Enter for the default", answer: ""},
		{want: "the NAME of each instance in DEMO_<NAME>_USERNAME and DEMO_<NAME>_PASSWORD", answer: "svc, bad-name"},
		{want: "the NAME of each instance", answer: "SVC, EXTRA"},
	})
	if r.choice == nil || *r.choice != 0 || r.provider != "volume_store" || r.file != "" ||
		strings.Join(r.variables, " ") != "DEMO_SVC_USERNAME DEMO_SVC_PASSWORD DEMO_EXTRA_USERNAME DEMO_EXTRA_PASSWORD" {
		t.Errorf("inputs %+v %v", r, r.variables)
	}
	r = run([]qa{
		{want: "number: ", answer: "2"},
		{want: "Enter for the default", answer: "2"},
		{want: "env file's absolute path", answer: "/srv/envs/svc.env"},
		{want: "DEMO_<NAME>_API_KEY", answer: "SVC"},
	})
	if *r.choice != 1 || r.provider != "env_file" || r.file != "/srv/envs/svc.env" || strings.Join(r.variables, " ") != "DEMO_SVC_API_KEY" {
		t.Errorf("inputs %+v", r)
	}
	if got := promptFor(&obPlan{Variables: []obVariable{{Pattern: ptr("DEMO_<NAME>_API_KEY"), Prompt: "The instance's API key"}}}, "DEMO_SVC_API_KEY"); got != "The instance's API key for SVC" {
		t.Errorf("prompt %q", got)
	}

	// The host question shows the pack's own example (the plan's
	// host_example, as the admin UI's placeholder), and a plain one without.
	for _, c := range []struct {
		example *string
		want    string
	}{
		{ptr("rundeck.example.test"), "the connection's upstream host (for example rundeck.example.test): "},
		{nil, "the connection's upstream host (a host name, no https:// and no path): "},
		{ptr("evil\x1b[2J.example.test"), "(for example evil?[2J.example.test)"},
	} {
		sp := &scriptPrompter{t: t, script: []qa{{want: c.want, answer: "rundeck.example.test"}}}
		r := &connectRun{deps: connectDeps{prompt: sp, now: time.Now}, out: io.Discard, errOut: io.Discard, packID: "rd"}
		if err := r.gatherInputs(&obPlan{HostExample: c.example}); err != nil || r.host != "rundeck.example.test" {
			t.Errorf("host %q: %v", r.host, err)
		}
		if strings.Contains(strings.Join(sp.asked, ""), "gitlab") {
			t.Errorf("asked %q", sp.asked)
		}
	}
}

func ptr[T any](v T) *T { return &v }

// TestConnectReadLine: the terminal reader takes one line, drops a CR,
// refuses a line above its cap after reading it to its end, and fails at
// the end of input.
func TestConnectReadLine(t *testing.T) {
	r := bufio.NewReader(strings.NewReader("first\r\n" + strings.Repeat("x", 20) + "\nlast"))
	if s, err := readLine(r, 10); err != nil || s != "first" {
		t.Errorf("first: %q %v", s, err)
	}
	if _, err := readLine(r, 10); err == nil || !strings.Contains(err.Error(), "longer than 10") {
		t.Errorf("long: %v", err)
	}
	if s, err := readLine(r, 10); err != nil || s != "last" {
		t.Errorf("last: %q %v", s, err)
	}
	if _, err := readLine(r, 10); err != errNoAnswer {
		t.Errorf("end: %v", err)
	}
}

// TestConnectStatusText: the secret column and the next step of a status
// line, for each state.
func TestConnectStatusText(t *testing.T) {
	s := func(v string) *string { return &v }
	n := func(v int) *int { return &v }
	exp := time.Date(2027, 1, 31, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		st           obStatus
		secret, next string
	}{
		{obStatus{PackID: "twg", State: "not_started"}, "-", "tg connect twg"},
		{obStatus{PackID: "glab", State: "secret_missing", Provider: s("volume_store")}, "not set", "tg connect glab"},
		{obStatus{PackID: "sf", Environment: s("dev"), State: "needs_review", Provider: s("host")}, "your own login", "a platform administrator runs tg connect sf --env dev"},
		{obStatus{PackID: "sf", Environment: s("dev"), State: "needs_targets", Provider: s("volume_store"), SecretAgeDays: n(1)}, "set 1 day ago", "tg connect sf --env dev"},
		{obStatus{PackID: "gcx", Environment: s("uat"), State: "connected", Provider: s("os_store"), SecretAgeDays: n(40), ExpiresAt: &exp, ExpiryState: "expiring"},
			"expires 2027-01-31 (expiring)", "tg connect gcx --env uat --rotate"},
		{obStatus{PackID: "gcx", Environment: s("uat"), State: "verify_failed", Provider: s("os_store"), SecretAgeDays: n(5), ExpiresAt: &exp, ExpiryState: "expired"},
			"expires 2027-01-31 (expired)", "tg connect gcx --env uat --rotate"},
		{obStatus{PackID: "gcx", Environment: s("uat"), State: "verify_failed", Provider: s("os_store"), SecretAgeDays: n(5), ExpiryState: "none"},
			"set 5 days ago", "tg connect gcx --env uat --rotate (a new secret), or tg connect gcx --env uat (verify again)"},
		{obStatus{PackID: "gcx", Environment: s("uat"), State: "connected", Provider: s("env_file")}, "in an env file", "-"},
		{obStatus{PackID: "glab", State: "connected", Provider: s("volume_store"), SecretAgeDays: n(0), ExpiresAt: &exp, ExpiryState: "ok"}, "expires 2027-01-31", "-"},
	} {
		if got := secretText(&c.st); got != c.secret {
			t.Errorf("%+v: secret %q, want %q", c.st, got, c.secret)
		}
		if got := nextText(&c.st); got != c.next {
			t.Errorf("%+v: next %q, want %q", c.st, got, c.next)
		}
	}
}
