package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/config"
	"github.com/SeanSobey/tool-gateway/internal/core"
	"github.com/SeanSobey/tool-gateway/internal/credential"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Helpers for tests that run a docker-mode core in this process with a
// memory credential store (never os_store), in its own temp state folder,
// with tg connect and tg admin run in this process and the terminal and the
// answers injected: tg connect needs a terminal, and no pty is available.

const trialSecret = "trial-fake-secret-3b9e1f70"

// copyTrialPack copies packs/<id> into packsDir with the replacements in
// pack.yaml (each must apply once).
func copyTrialPack(t *testing.T, packsDir, id string, repl [][2]string) {
	t.Helper()
	src := filepath.Join("..", "..", "packs", id)
	dst := filepath.Join(packsDir, id)
	err := filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		if d.IsDir() {
			if rel == "listing" {
				return filepath.SkipDir // generator test data; the core never reads it
			}
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if rel == "pack.yaml" {
			text := strings.ReplaceAll(string(data), "\r\n", "\n")
			for _, r := range repl {
				if !strings.Contains(text, r[0]) {
					return fmt.Errorf("pack.yaml of %s no longer holds %q", id, r[0])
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

// trialCore is one person's docker-mode core in this process.
type trialCore struct {
	t         *testing.T
	name      string
	clientDir string
	tgHome    string
	url       string
	logs      *syncBuffer
	texts     []string // every output of tg connect and tg admin, for the secret check
}

// newTrialCore starts a fresh core: no environments, connections or policy.
func newTrialCore(t *testing.T, name, owner, packs, cfgExtra string) *trialCore {
	t.Helper()
	dir := t.TempDir()
	clientDir := filepath.Join(dir, "client")
	cfgText := fmt.Sprintf("mode: docker\ndocker:\n  owner: %s\n  listen: 127.0.0.1:0\n  client_dir: %q\n%s", owner, filepath.ToSlash(clientDir), cfgExtra)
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
	if err := c.Listen(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Serve(ctx); close(done) }()
	pc := &trialCore{t: t, name: name, clientDir: clientDir, tgHome: t.TempDir(), url: "https://127.0.0.1:" + strconv.Itoa(c.PublicPort()), logs: logs}
	t.Cleanup(func() {
		cancel()
		<-done
		c.Close()
		// No secret in any output of tg connect or tg admin, or in the
		// core's log. (Gateway runs are left out: the fake echoes its
		// environment, the secret included, by design.)
		for _, text := range append(pc.texts, logs.String()) {
			if strings.Contains(text, trialSecret) {
				t.Errorf("%s: an output or the core log holds the secret", name)
			}
		}
	})
	return pc
}

// use points this process's client at the core.
func (c *trialCore) use() {
	c.t.Helper()
	c.t.Setenv(wire.EnvCoreURL, c.url)
	c.t.Setenv(wire.EnvCoreDir, c.clientDir)
	c.t.Setenv(state.EnvHome, c.tgHome)
	c.t.Setenv(wire.EnvScope, "")
	c.t.Setenv(wire.EnvTenant, "")
	c.t.Setenv(wire.EnvProfile, "")
	c.t.Setenv(EnvConnectConfig, "")
}

// adminCode runs tg admin against the core, with no terminal.
func (c *trialCore) adminCode(args ...string) (int, string, string) {
	c.t.Helper()
	c.use()
	var out, errOut bytes.Buffer
	code := adminMain(args, &out, &errOut, connectDeps{terminal: func() bool { return false }, prompt: &trialPrompter{t: c.t}, now: time.Now})
	c.texts = append(c.texts, out.String(), errOut.String())
	return code, out.String(), errOut.String()
}

// admin runs tg admin and fails the test unless it exits with want.
func (c *trialCore) admin(want int, args ...string) (string, string) {
	c.t.Helper()
	code, out, errOut := c.adminCode(args...)
	if code != want {
		c.t.Fatalf("%s: tg admin %s: exit %d, want %d\n%s\n%s\ncore log:\n%s", c.name, strings.Join(args, " "), code, want, out, errOut, c.logs.String())
	}
	return out, errOut
}

// gateway runs a pack command (tg [--env E] <pack> ...) against the core.
func (c *trialCore) gateway(args ...string) (int, string, string) {
	c.t.Helper()
	c.use()
	var out, errOut bytes.Buffer
	code := run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

// mustRun runs a pack command and checks its exit code and, for a refusal,
// the words of the refusal.
func (c *trialCore) mustRun(want int, why string, args ...string) {
	c.t.Helper()
	code, out, errOut := c.gateway(args...)
	if code != want || (why != "" && !strings.Contains(errOut, why)) {
		c.t.Errorf("%s: tg %s: exit %d, want %d with %q\n%s\n%s", c.name, strings.Join(args, " "), code, want, why, out, errOut)
	}
}

// connect runs tg connect against the core with a terminal and p's answers.
func (c *trialCore) connect(p *trialPrompter, args ...string) (int, string, string) {
	c.t.Helper()
	c.use()
	p.t = c.t
	var out, errOut bytes.Buffer
	code := connectMain(args, &out, &errOut, connectDeps{terminal: func() bool { return true }, prompt: p, hostImportTimeout: hostImportTimeout, now: time.Now})
	c.texts = append(c.texts, out.String(), errOut.String(), strings.Join(p.asked, "\n"))
	return code, out.String(), errOut.String()
}

// mustConnect runs tg connect and fails the test unless it exits 0.
func (c *trialCore) mustConnect(p *trialPrompter, args ...string) string {
	c.t.Helper()
	code, out, errOut := c.connect(p, args...)
	if code != 0 {
		c.t.Fatalf("%s: tg connect %s: exit %d\n%s\n%s\ncore log:\n%s", c.name, strings.Join(args, " "), code, out, errOut, c.logs.String())
	}
	return out
}

// snapshot is the tenant's policy as a bundle (tg admin policy export
// --json): environments, rules, whitelist, enabled commands, connections.
func (c *trialCore) snapshot() *policy.Bundle {
	c.t.Helper()
	out, _ := c.admin(0, "policy", "export", "--json", "--name", "snapshot")
	var exp bundleExportJSON
	if err := json.Unmarshal([]byte(out), &exp); err != nil {
		c.t.Fatalf("export --json: %v\n%s", err, out)
	}
	b, err := policy.ParseBundle([]byte(exp.Bundle))
	if err != nil {
		c.t.Fatalf("the snapshot does not load: %v\n%s", err, exp.Bundle)
	}
	return b
}

// trialPrompter answers tg connect's questions as a person would: Enter
// for the expiry, the login choice, the invented secret, and the picks per
// target kind (Enter, none, for a kind without one).
type trialPrompter struct {
	t       *testing.T
	choice  string
	picks   map[string]string
	asked   []string
	secrets int
}

func (p *trialPrompter) line(q string) (string, error) {
	p.asked = append(p.asked, q)
	switch {
	case strings.Contains(q, "expires on"):
		return "", nil
	case strings.HasPrefix(q, "number"):
		return p.choice, nil
	case strings.HasPrefix(q, "whitelist which "):
		kind, _, _ := strings.Cut(strings.TrimPrefix(q, "whitelist which "), "?")
		return p.picks[kind], nil
	case strings.HasPrefix(q, "add more "):
		// A kind already whitelisted: more only when the person has picks
		// for it.
		kind, _, _ := strings.Cut(strings.TrimPrefix(q, "add more "), " to the whitelist?")
		if p.picks[kind] != "" {
			return "y", nil
		}
		return "", nil
	}
	p.t.Errorf("unexpected question %q", q)
	return "", errNoAnswer
}

func (p *trialPrompter) secret(q string) (string, error) {
	p.asked = append(p.asked, q)
	p.secrets++
	return trialSecret, nil
}

// trialHas checks that text holds each of wants.
func trialHas(t *testing.T, what, text string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(text, w) {
			t.Errorf("%s: no %q in\n%s", what, w, text)
		}
	}
}

// trialLacks checks that text holds none of the strings.
func trialLacks(t *testing.T, what, text string, nots ...string) {
	t.Helper()
	for _, n := range nots {
		if strings.Contains(text, n) {
			t.Errorf("%s: %q in\n%s", what, n, text)
		}
	}
}

func envLabel(e *policy.BundleEnvRef) string {
	if e == nil {
		return "-"
	}
	return e.Label
}

// ruleKeys, entryKeys and connKeys are a bundle's rules, whitelist entries
// and wanted connections in a few words each, sorted.
func ruleKeys(b *policy.Bundle) []string {
	var out []string
	for _, r := range b.Rules {
		out = append(out, fmt.Sprintf("%s %s %q %s", r.Effect, r.Pack, r.Command, envLabel(r.Environment)))
	}
	slices.Sort(out)
	return out
}

func entryKeys(b *policy.Bundle) []string {
	var out []string
	for _, e := range b.Whitelist {
		out = append(out, fmt.Sprintf("%s %s %s %s", e.Pack, e.TargetKind, e.Pattern, envLabel(e.Environment)))
	}
	slices.Sort(out)
	return out
}

func connKeys(b *policy.Bundle) []string {
	var out []string
	for _, c := range b.ConnectionsWanted {
		out = append(out, fmt.Sprintf("%s %s %s", c.Name, c.Pack, envLabel(c.Environment)))
	}
	slices.Sort(out)
	return out
}
