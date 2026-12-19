package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Tests of tg connect --all --hosts (D119, D120): the hosts file's strict
// loading and the refusals.

const trialGrafanaSit = "grafana-sit.example.test"

// writeHosts writes a hosts file into a new folder and returns its path.
func writeHosts(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tg-hosts.yaml")
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

const validHosts = `schema: tg-hosts/v0
connections:            # in the order tg connect --all runs them
  - pack: glab
    host: gitlab.example.test
  - {pack: gcx, env: dev, host: grafana-dev.example.test}
  - {pack: planner, env: dev, host: "planner.example.test:8443", name: plan-dev}
setup:
  npm_registry: https://npm.example.test
  server_version: 1.1.0
  nested: {list: [1, two], deeper: {x: y}}
`

func TestConnectHostsFile(t *testing.T) {
	h, err := loadHostsFile(writeHosts(t, validHosts))
	if err != nil {
		t.Fatal(err)
	}
	want := []hostsEntry{{Pack: "glab", Host: "gitlab.example.test"}, {Pack: "gcx", Env: "dev", Host: "grafana-dev.example.test"},
		{Pack: "planner", Env: "dev", Host: "planner.example.test:8443", Name: "plan-dev"}}
	if !slices.Equal(h.Connections, want) || h.Setup["npm_registry"] != "https://npm.example.test" {
		t.Errorf("loaded %+v", h)
	}
	// Without setup, and with CRLF line ends.
	if _, err := loadHostsFile(writeHosts(t, "schema: tg-hosts/v0\r\nconnections:\r\n  - {pack: glab, host: gitlab.example.test}\r\n")); err != nil {
		t.Errorf("CRLF: %v", err)
	}

	esc, rlo, lsep, nel := string(rune(0x1b)), string(rune(0x202E)), string(rune(0x2028)), string(rune(0x85))
	head := "schema: tg-hosts/v0\nconnections:\n"
	glab := "  - {pack: glab, host: gitlab.example.test}\n"
	for _, c := range []struct{ name, text, want string }{
		{"empty", "", "file is empty"},
		{"no schema", "connections:\n" + glab, "schema must be tg-hosts/v0"},
		{"other schema", "schema: tg-hosts/v1\nconnections:\n" + glab, "schema must be tg-hosts/v0"},
		{"no connections", "schema: tg-hosts/v0\n", "at least one pack"},
		{"empty connections", head, "at least one pack"},
		{"unknown top-level field", head + glab + "secrets: {GITLAB_TOKEN: x}\n", "secrets"},
		{"unknown entry field", head + "  - {pack: glab, host: gitlab.example.test, token: x}\n", "token"},
		{"duplicate key", head + "  - {pack: glab, host: gitlab.example.test, host: other.example.test}\n", "already defined"},
		{"second document", head + glab + "---\nschema: tg-hosts/v0\n", "more than one YAML document"},
		{"anchor and alias", head + "  - &a {pack: glab, host: gitlab.example.test}\n  - *a\n", "anchors and aliases"},
		{"merge key", head + "  - {<<: {pack: glab}, host: gitlab.example.test}\n", "merge keys"},
		{"tag", head + "  - {pack: !!str glab, host: gitlab.example.test}\n", "tags"},
		{"setup not a mapping", head + glab + "setup: [a, b]\n", "setup"},
		{"connections not a list", "schema: tg-hosts/v0\nconnections: {pack: glab}\n", "connections"},
		{"no pack", head + "  - {host: gitlab.example.test}\n", "pack is required"},
		{"pack not an id", head + "  - {pack: Glab, host: gitlab.example.test}\n", "not a pack id"},
		{"pack a path", head + "  - {pack: ../glab, host: gitlab.example.test}\n", "not a pack id"},
		{"no host", head + "  - {pack: glab}\n", "host is required"},
		{"host with a scheme", head + "  - {pack: glab, host: \"https://gitlab.example.test\"}\n", "host name with an optional port"},
		{"host with a path", head + "  - {pack: glab, host: gitlab.example.test/api}\n", "host name with an optional port"},
		{"host with a space", head + "  - {pack: glab, host: \"gitlab.example.test x\"}\n", "host name with an optional port"},
		{"host with a leading dash", head + "  - {pack: glab, host: -gitlab.example.test}\n", "host name with an optional port"},
		{"host with user info", head + "  - {pack: glab, host: \"me@gitlab.example.test\"}\n", "host name with an optional port"},
		{"bad name", head + "  - {pack: glab, host: gitlab.example.test, name: \"my glab\"}\n", "not a connection name"},
		{"env with spaces", head + "  - {pack: gcx, env: \" dev\", host: grafana.example.test}\n", "spaces around it"},
		// A pack and environment again: never on the same host (case
		// aside); on another, with a name of its own, the loader passes it
		// and checkRepeats asks whether the pack routes by host.
		{"duplicate pack on the same host", head + glab + "  - {pack: glab, host: gitlab.example.test, name: glab2}\n", "repeats connections[0] on the same host"},
		{"duplicate pack and env on the same host, case aside", head + "  - {pack: gcx, env: dev, host: a.example.test}\n  - {pack: gcx, env: DEV, host: A.Example.Test, name: gcx2}\n", "repeats connections[0] on the same host"},
		{"duplicate pack on another host with the default name", head + glab + "  - {pack: glab, host: other.example.test}\n", `its connection name "glab" is also connections[0]'s`},
		{"duplicate pack and env on another host with the default name", head + "  - {pack: gcx, env: dev, host: a.example.test}\n  - {pack: gcx, env: DEV, host: b.example.test}\n", `its connection name "gcx-DEV" is also connections[0]'s`},
		{"duplicate name", head + "  - {pack: gcx, env: dev, host: a.example.test, name: x}\n  - {pack: gcx, env: sit, host: a.example.test, name: x}\n", "also connections[0]'s"},
		{"duplicate name, case aside", head + "  - {pack: gcx, env: dev, host: a.example.test, name: Octo}\n  - {pack: gcx, env: sit, host: a.example.test, name: octo}\n", "also connections[0]'s"},
		{"a name that is another's default", head + glab + "  - {pack: gcx, env: dev, host: a.example.test, name: GLAB}\n", `its connection name "GLAB" is also connections[0]'s`},
		{"a name that is a later default", head + "  - {pack: gcx, env: sit, host: a.example.test, name: gcx-dev}\n  - {pack: gcx, env: dev, host: a.example.test}\n", `connections[1] (gcx in dev): its connection name "gcx-dev" is also connections[0]'s`},
		{"bidi in a host", head + "  - {pack: glab, host: \"gitlab" + rlo + ".example.test\"}\n", "U+202E"},
		{"bidi in setup", head + glab + "setup: {npm_registry: \"https://npm" + rlo + ".example.test\"}\n", "U+202E"},
		{"escape in a comment", head + glab + "# hidden " + esc + "[2K\n", "U+001B"},
		{"line separator in an env", head + "  - {pack: gcx, env: \"d" + lsep + "ev\", host: a.example.test}\n", "U+2028"},
		{"next line in a comment", head + glab + "# a" + nel + "b\n", "U+0085"},
		{"tab", head + "  - {pack: glab,\thost: gitlab.example.test}\n", "U+0009"},
		{"lone carriage return", head + glab + "# a\rconnections: []\n", "U+000D"},
		{"not UTF-8", head + "  - {pack: glab, host: \"gitlab\xff.example.test\"}\n", "UTF-8"},
	} {
		_, err := loadHostsFile(writeHosts(t, c.text))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}

	dir := t.TempDir()
	if _, err := loadHostsFile(dir); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("a folder: %v", err)
	}
	if _, err := loadHostsFile(filepath.Join(dir, "missing.yaml")); err == nil {
		t.Error("a missing file loaded")
	}
	big := head + glab + "# " + strings.Repeat("x", maxConnectFile) + "\n"
	if _, err := loadHostsFile(writeHosts(t, big)); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("a file over 1 MiB: %v", err)
	}
}

// TestConnectHostsFileRepeats (host-target routing): a pack and environment
// listed once per host, each entry with its own name, loads; checkRepeats
// then lets it through only for a pack the core routes by host, and refuses
// it for any other pack and for one the core has not loaded.
func TestConnectHostsFileRepeats(t *testing.T) {
	text := "schema: tg-hosts/v0\nconnections:\n" +
		"  - {pack: sqlcmd, env: dev, host: sql1.example.test, name: sql-acorn}\n" +
		"  - {pack: glab, host: gitlab.example.test}\n" +
		"  - {pack: sqlcmd, env: DEV, host: sql2.example.test, name: sql-birch}\n" +
		"  - {pack: sqlcmd, env: sit, host: sql5.example.test}\n" +
		"  - {pack: sqlcmd, env: dev, host: sql3.example.test, name: sql-grove}\n"
	h, err := loadHostsFile(writeHosts(t, text))
	if err != nil {
		t.Fatal(err)
	}
	if rep := h.repeats(); len(rep) != 2 || rep[2] != 0 || rep[4] != 0 {
		t.Errorf("repeats %v", rep)
	}
	if err := h.checkRepeats(map[string]bool{"sqlcmd": true, "glab": false}); err != nil {
		t.Errorf("a pack routed by host: %v", err)
	}
	for _, c := range []struct {
		routed map[string]bool
		want   string
	}{
		{map[string]bool{"sqlcmd": false, "glab": false}, "connections[2] (sqlcmd in DEV) repeats connections[0]: pack sqlcmd takes one connection per environment"},
		{map[string]bool{"glab": false}, "connections[2] (sqlcmd in DEV) repeats connections[0]: pack sqlcmd is not loaded on this core"},
	} {
		if err := h.checkRepeats(c.routed); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: %v, want %q", c.routed, err, c.want)
		}
	}
	// No repeats: nothing to ask the core.
	one, err := loadHostsFile(writeHosts(t, validHosts))
	if err != nil {
		t.Fatal(err)
	}
	if len(one.repeats()) != 0 || one.checkRepeats(nil) != nil {
		t.Errorf("a file without repeats: %v", one.repeats())
	}
}

// TestConnectAllRefusals: the usage errors, TG_SCOPE, no terminal and a
// hostile hosts file stop tg connect --all before it asks or sends anything
// (no core runs here: each refusal comes before the client is made).
func TestConnectAllRefusals(t *testing.T) {
	t.Setenv(state.EnvHome, t.TempDir())
	t.Setenv(wire.EnvCoreURL, "")
	t.Setenv(wire.EnvScope, "")
	t.Setenv(EnvConnectConfig, "")
	good := writeHosts(t, validHosts)
	run := func(term bool, args ...string) (int, string, string, *allPrompter) {
		var out, errOut bytes.Buffer
		p := &allPrompter{t: t}
		code := connectMain(args, &out, &errOut, connectDeps{terminal: func() bool { return term }, prompt: p, now: time.Now})
		return code, out.String(), errOut.String(), p
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--all"}, "--all and --hosts go together"},
		{[]string{"--hosts", good}, "--all and --hosts go together"},
		{[]string{"--all", "--hosts", good, "glab"}, "takes no pack"},
		{[]string{"--all", "--hosts", good, "--env", "dev"}, "come from the hosts file"},
		{[]string{"--all", "--hosts", good, "--host", "gitlab.example.test"}, "come from the hosts file"},
		{[]string{"--all", "--hosts", good, "--name", "x"}, "come from the hosts file"},
		{[]string{"--all", "--hosts", good, "--reads", "mr list"}, "come from the hosts file"},
		{[]string{"--all", "--hosts", good, "--rotate"}, "alone or with --plan"},
		{[]string{"--all", "--hosts", good, "--status"}, "alone or with --plan"},
		{[]string{"--all", "--hosts", good, "--plan", "--json"}, "--json does not go with --all"},
		{[]string{"--all", "--hosts", good, "--plan", "--reason", "a good reason"}, "for a change"},
		{[]string{"--all", "--hosts", good, "--reason", "short"}, "at least 8"},
		{[]string{"--all", "--hosts", ""}, "--hosts needs a value"},
		{[]string{"--all", "--hosts", good, "--yes"}, "unknown flag --yes"},
	} {
		code, out, errOut, p := run(true, c.args...)
		if code != exitUsage || !strings.Contains(errOut, c.want) || out != "" || len(p.asked) > 0 {
			t.Errorf("%v: %d %q %s", c.args, code, out, errOut)
		}
	}
	// No terminal: refused before the hosts file is read (exit 2); --plan
	// needs none, and gets as far as the core (none here).
	if code, _, errOut, _ := run(false, "--all", "--hosts", good); code != exitUsage || !strings.Contains(errOut, "PowerShell or Windows Terminal") {
		t.Errorf("--all without a terminal: %d %s", code, errOut)
	}
	// A hostile hosts file: refused whole, before anything is asked or sent
	// (exit 1, "Nothing was run."), with or without --plan.
	bad := writeHosts(t, "schema: tg-hosts/v0\nconnections:\n  - {pack: glab, host: \"gitlab"+string(rune(0x202E))+".example.test\"}\n")
	for _, args := range [][]string{{"--all", "--hosts", bad}, {"--all", "--hosts", bad, "--plan"}} {
		code, out, errOut, p := run(true, args...)
		if code != exitFailed || !strings.Contains(errOut, "U+202E") || !strings.Contains(errOut, "Nothing was run.") || out != "" || len(p.asked) > 0 {
			t.Errorf("%v: %d %q %s", args, code, out, errOut)
		}
		if strings.ContainsRune(errOut, rune(0x202E)) {
			t.Errorf("%v: the message holds the raw character", args)
		}
	}
	t.Setenv(wire.EnvScope, "tg_scope_not_a_real_token")
	for _, args := range [][]string{{"--all", "--hosts", good}, {"--all", "--hosts", good, "--plan"}} {
		if code, _, errOut, _ := run(true, args...); code != wire.ExitDenied || !strings.Contains(errOut, "not available with TG_SCOPE set") {
			t.Errorf("%v with TG_SCOPE: %d %s", args, code, errOut)
		}
	}
}

// allPrompter answers tg connect --all as a person would: Enter for each
// expiry, login 2 (gcx's token), reuse as set, the picks per kind (Enter,
// none, when the kind has no pick), and the invented secret.
type allPrompter struct {
	t       *testing.T
	reuse   string
	picks   map[string]string
	asked   []string
	secrets int
	// choice is the login to pick (default 2, gcx's token).
	choice string
	// stopAt: the end of input at this secret (1-based); 0 for never.
	stopAt int
	// onExpiry runs at each expiry question, with how many were asked.
	onExpiry func(n int)
}

func (p *allPrompter) line(q string) (string, error) {
	p.asked = append(p.asked, q)
	switch {
	case strings.Contains(q, "expires on"):
		if p.onExpiry != nil {
			p.onExpiry(p.count("the secret expires on"))
		}
		return "", nil
	case strings.HasPrefix(q, "number"):
		if p.choice != "" {
			return p.choice, nil
		}
		return "2", nil
	case strings.HasPrefix(q, "Use the same "):
		return p.reuse, nil
	case strings.HasPrefix(q, "whitelist which "):
		kind, _, _ := strings.Cut(strings.TrimPrefix(q, "whitelist which "), "?")
		return p.picks[kind], nil
	}
	p.t.Errorf("unexpected question %q", q)
	return "", errNoAnswer
}

func (p *allPrompter) secret(q string) (string, error) {
	p.asked = append(p.asked, q)
	p.secrets++
	if p.secrets == p.stopAt {
		return "", errNoAnswer
	}
	return trialSecret, nil
}

func (p *allPrompter) count(prefix string) int {
	n := 0
	for _, q := range p.asked {
		if strings.HasPrefix(q, prefix) {
			n++
		}
	}
	return n
}

// connectAll runs tg connect with a terminal or none and p's answers.
func (c *trialCore) connectAll(p *allPrompter, term bool, args ...string) (int, string, string) {
	c.t.Helper()
	c.use()
	p.t = c.t
	var out, errOut bytes.Buffer
	code := connectMain(args, &out, &errOut, connectDeps{terminal: func() bool { return term }, prompt: p, hostImportTimeout: hostImportTimeout, now: time.Now})
	c.texts = append(c.texts, out.String(), errOut.String(), strings.Join(p.asked, "\n"))
	return code, out.String(), errOut.String()
}
