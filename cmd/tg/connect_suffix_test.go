package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Suffix patterns for sf's org (D150) through tg admin, a team bundle, tg
// connect and the gateway, on the fake standing in for sf.

const (
	suffixDomain  = "sandbox.example.test"
	suffixPattern = "*@" + suffixDomain
	suffixUser    = "dev.user@" + suffixDomain
	suffixWhy     = "--reason=suffix pattern check on the fake backend"
)

// admin runs tg admin against the connect test's core, with no terminal.
func (e *connectEnv) admin(args ...string) (int, string, string) {
	e.t.Helper()
	var out, errOut bytes.Buffer
	code := adminMain(args, &out, &errOut, connectDeps{terminal: func() bool { return false }, prompt: &scriptPrompter{t: e.t}, now: time.Now})
	return code, out.String(), errOut.String()
}

// gateway runs tg [--env E] <pack> ... against the connect test's core.
func (e *connectEnv) gateway(args ...string) (int, string, string) {
	e.t.Helper()
	var out, errOut bytes.Buffer
	code := run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

// TestConnectSuffixEntry: with only a suffix entry for sf's org in dev (a
// team bundle's), tg connect sf asks for the person's own username for the
// host import, refuses one outside the domain, runs sf org display on it
// (the compiled-in host import, nothing else), offers no org pick beyond
// "add more?", and verifies on that username without whitelisting it. A
// rerun, with no host import, asks for the username at verify and refuses
// one outside the domain. The gateway then lets the domain's usernames
// through and refuses look-alikes; tg admin refuses malformed suffixes and
// the suffix form for any other kind.
func TestConnectSuffixEntry(t *testing.T) {
	e := newConnectEnv(t)
	if err := os.WriteFile(filepath.Join(e.userHome, fakebackend.OrgAuthFile), []byte(importAuthURL+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// tg admin: the suffix is written for org only, and only well formed.
	for _, bad := range [][]string{
		{"--kind", "org", "--pattern", "*@Sandbox.example.test"},
		{"--kind", "org", "--pattern", "*@"},
		{"--kind", "org", "--pattern", "*"},
		{"--kind", "org", "--pattern", "*@sandbox.*.test"},
		{"--kind", "org", "--pattern", "*@@" + suffixDomain},
		{"--kind", "org", "--pattern", "*@sandbox" + string(rune(0x202E)) + ".example.test"},
		{"--kind", "org", "--pattern", "*" + string(rune(0xFF20)) + suffixDomain},
	} {
		args := append([]string{"whitelist", "add", "--pack", "sf", "--env", "dev", suffixWhy}, bad...)
		if code, out, errOut := e.admin(args...); code == 0 || !strings.Contains(errOut, "invalid_pattern") {
			t.Errorf("whitelist add %q: %d\n%s\n%s", bad, code, out, errOut)
		}
	}
	if code, out, errOut := e.admin("whitelist", "add", "--pack", "fake", "--kind", "repository", "--pattern", suffixPattern, "--env", "dev", suffixWhy); code == 0 ||
		!strings.Contains(errOut, "only target kind org") {
		t.Errorf("a repository suffix: %d\n%s\n%s", code, out, errOut)
	}
	if code, out, errOut := e.admin("whitelist", "add", "--pack", "sf", "--kind", "org", "--pattern", suffixPattern, "--env", "dev", suffixWhy); code != 0 {
		t.Fatalf("whitelist add %s: %d\n%s\n%s", suffixPattern, code, out, errOut)
	}

	// A team bundle carries it: export, then import the file back.
	file := filepath.Join(t.TempDir(), "team.yaml")
	if code, out, errOut := e.admin("policy", "export", "--out", file, "--name", "suffix-team"); code != 0 {
		t.Fatalf("export: %d\n%s\n%s", code, out, errOut)
	}
	b := readBundle(t, file)
	found := false
	for _, w := range b.Whitelist {
		found = found || (w.Pack == "sf" && w.TargetKind == "org" && w.Pattern == suffixPattern && envLabel(w.Environment) == "dev")
	}
	if !found {
		t.Fatalf("the bundle lacks the suffix entry: %s", mustRead(t, file))
	}
	if code, out, errOut := e.admin("policy", "import", "--file", file, "--yes", suffixWhy); code != 0 {
		t.Fatalf("import: %d\n%s\n%s", code, out, errOut)
	}
	entries := func() string {
		code, out, errOut := e.admin("whitelist", "list", "--json")
		if code != 0 || !json.Valid([]byte(strings.TrimSpace(strings.SplitN(out, "\n", 2)[0]))) {
			t.Fatalf("whitelist list --json: %d\n%s\n%s", code, out, errOut)
		}
		return out
	}
	if got := entries(); strings.Count(got, `"pattern":"*@`+suffixDomain+`"`) != 1 || strings.Contains(got, `"pattern":"`+suffixUser+`"`) {
		t.Fatalf("whitelist after the import: %s", got)
	}

	// tg connect sf: the username for the host import must be in the domain.
	code, out, errOut, p := e.connect([]qa{
		{want: "Enter for none", answer: ""},
		{want: "the org to read it from, your own, matching " + suffixPattern, answer: "dev.user@evil." + suffixDomain},
		{want: "the org to read it from, your own, matching " + suffixPattern, answer: "dev.user@" + suffixDomain + ".evil"},
		{want: "the org to read it from, your own, matching " + suffixPattern, answer: suffixUser},
		{want: "run sf org display --verbose --json --target-org " + suffixUser + " on this machine", answer: "y"},
		{want: "add more org to the whitelist? [y/N]", answer: ""},
	}, "sf", "--env", "dev", "--host", "login.example.test")
	texts := []string{out, errOut, strings.Join(p.asked, "\n")}
	if code != 0 {
		t.Fatalf("tg connect sf: %d\n%s\n%s\n%s", code, out, errOut, e.logs.String())
	}
	for _, want := range []string{"SFDX_AUTH_URL: set", "target org: already whitelisted: " + suffixPattern,
		"verify on your own org " + suffixUser + ", as given for the host import", "healthy on " + suffixUser} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(errOut, "is not allowed by the whitelist, which takes "+suffixPattern) {
		t.Errorf("no refusal of a username outside the domain:\n%s", errOut)
	}
	data, err := os.ReadFile(filepath.Join(e.userHome, fakebackend.DisplaysFile))
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(strings.TrimSpace(string(data)), "\n"); len(lines) != 1 || !strings.Contains(lines[0], `"--target-org","`+suffixUser+`"`) {
		t.Errorf("org display runs: %s", data)
	}
	// Verify ran on the username without whitelisting it.
	if got := entries(); strings.Contains(got, `"pattern":"`+suffixUser+`"`) {
		t.Errorf("the username was whitelisted: %s", got)
	}

	// The gateway: the domain's usernames, case aside; nothing else.
	for _, c := range []struct {
		org  string
		want int
	}{
		{suffixUser, 0},
		{"Other.User@SANDBOX.example.test", 0},
		{"dev.user@evil." + suffixDomain, wire.ExitDenied},
		{"dev.user@" + suffixDomain + ".evil", wire.ExitDenied},
		{"dev.user@other.example.test", wire.ExitDenied},
	} {
		if code, out, errOut := e.gateway("--env", "dev", "sf", "sobject", "list", "--target-org", c.org); code != c.want {
			t.Errorf("sobject list on %s: %d, want %d\n%s\n%s", c.org, code, c.want, out, errOut)
		}
	}
	// In sit, where the entry does not apply, the same username is refused.
	if code, _, errOut := e.gateway("--env", "sit", "sf", "sobject", "list", "--target-org", suffixUser); code == 0 {
		t.Errorf("sit let %s through: %s", suffixUser, errOut)
	}

	// A rerun: no host import (the secret is set), so verify asks.
	code, out, errOut, p = e.connect([]qa{
		{want: "add more org to the whitelist? [y/N]", answer: ""},
		{want: "verify on which org? your own in dev, matching " + suffixPattern, answer: suffixDomain},
		{want: "verify on which org? your own in dev, matching " + suffixPattern, answer: "dev.user@" + suffixDomain + ".evil"},
		{want: "verify on which org? your own in dev, matching " + suffixPattern, answer: suffixUser},
	}, "sf", "--env", "dev")
	texts = append(texts, out, errOut, strings.Join(p.asked, "\n"))
	if code != 0 || !strings.Contains(out, "healthy on "+suffixUser) || !strings.Contains(flat(out), "sf dev connected") ||
		!strings.Contains(errOut, "not shaped like a username") || !strings.Contains(errOut, "is not allowed by the whitelist") {
		t.Errorf("rerun: %d\n%s\n%s", code, out, errOut)
	}
	// Enter skips the check: verify then says what it needs, exit 1.
	code, out, errOut, p = e.connect([]qa{
		{want: "add more org to the whitelist? [y/N]", answer: ""},
		{want: "verify on which org?", answer: ""},
	}, "sf", "--env", "dev")
	texts = append(texts, out, errOut, strings.Join(p.asked, "\n"))
	if code != exitFailed || !strings.Contains(out, "needs_targets") {
		t.Errorf("rerun with Enter: %d\n%s\n%s", code, out, errOut)
	}
	e.noSecrets([]string{importAuthURL, "5Aep" + "861-import-secret-9d2c"}, texts...)
}

// TestConnectAllSuffixEntry: tg connect --all with a suffix entry from the
// team (no picks asked: the whitelist exists), the host import's username
// checked against it, and verify on that username.
func TestConnectAllSuffixEntry(t *testing.T) {
	e := newConnectEnv(t)
	if err := os.WriteFile(filepath.Join(e.userHome, fakebackend.OrgAuthFile), []byte(importAuthURL+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := e.admin("whitelist", "add", "--pack", "sf", "--kind", "org", "--pattern", suffixPattern, "--env", "dev", suffixWhy); code != 0 {
		t.Fatalf("whitelist add: %d\n%s\n%s", code, out, errOut)
	}
	hosts := writeHosts(t, "schema: tg-hosts/v0\nconnections:\n  - {pack: sf, env: dev, host: login.example.test}\n")
	code, out, errOut, p := e.connect([]qa{
		{want: "Enter for none", answer: ""},
		{want: "matching " + suffixPattern, answer: "dev.user@other.example.test"},
		{want: "matching " + suffixPattern, answer: suffixUser},
		{want: "run sf org display --verbose --json --target-org " + suffixUser, answer: "y"},
	}, "--all", "--hosts", hosts)
	if code != 0 || !strings.Contains(out, "whitelist exists") || !strings.Contains(out, "healthy on "+suffixUser) ||
		!strings.Contains(flat(out), "sf dev connected") || !strings.Contains(errOut, "is not allowed by the whitelist") {
		t.Errorf("tg connect --all: %d\n%s\n%s", code, out, errOut)
	}
	e.noSecrets([]string{importAuthURL, "5Aep" + "861-import-secret-9d2c"}, out, errOut, strings.Join(p.asked, "\n"))
}

// TestOwnTargetCheck: the person's own org is checked against the kind's
// entries only where they hold a suffix pattern; with exact entries alone
// any valid value passes, as before.
func TestOwnTargetCheck(t *testing.T) {
	suffix := &obTargetKind{Kind: "org", WhitelistEntries: []string{suffixPattern, "pinned.user@other.example.test"}}
	exact := &obTargetKind{Kind: "org", WhitelistEntries: []string{"pinned.user@other.example.test"}}
	for _, c := range []struct {
		k    *obTargetKind
		v    string
		want bool
	}{
		{suffix, suffixUser, true},
		{suffix, "Dev.User@SANDBOX.EXAMPLE.TEST", true},
		{suffix, "pinned.user@other.example.test", true},
		// Not a username the grammar takes (sf-username: one "@").
		{suffix, "first@second@" + suffixDomain, false},
		{suffix, "dev.user@sandbox", false},
		{suffix, "dev.user@evil." + suffixDomain, false},
		{suffix, "dev.user@" + suffixDomain + ".evil", false},
		{suffix, "dev.user@" + suffixDomain + ".", false},
		{suffix, "dev.user" + string(rune(0x202E)) + "@" + suffixDomain, false},
		{suffix, "-dev.user@" + suffixDomain, false},
		{suffix, "@" + suffixDomain, false},
		{exact, "anyone@anywhere.example.test", true},
		{exact, "-rf", false},
		{nil, "anyone@anywhere.example.test", true},
	} {
		if got := ownTargetCheck("org", c.k, c.v) == nil; got != c.want {
			t.Errorf("ownTargetCheck(%q) = %t, want %t", c.v, got, c.want)
		}
	}
	// ownFormat is the format the shipped sf grammar gives its org flag.
	data, err := os.ReadFile(filepath.Join("..", "..", "packs", "sf", "grammar", "2.x.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.ReplaceAll(string(data), "\r\n", "\n"), "    format: "+ownFormat["org"]+"\n    target: org\n") {
		t.Errorf("the sf grammar's org flag is no longer format %s", ownFormat["org"])
	}
}

// TestConnectSuffixPickedSameRun: in docker mode the host import reads the
// secret from one login before any org entry exists; a suffix entry picked
// later in the same run must allow that login. One it allows is the verify
// target without a second question; one outside it is refused before
// verify, saying why.
func TestConnectSuffixPickedSameRun(t *testing.T) {
	for _, c := range []struct {
		name, user string
		ok         bool
	}{
		{"inside", suffixUser, true},
		{"outside", "dev.user@other.example.test", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newConnectEnv(t)
			if err := os.WriteFile(filepath.Join(e.userHome, fakebackend.OrgAuthFile), []byte(importAuthURL+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			code, out, errOut, p := e.connect([]qa{
				{want: "Enter for none", answer: ""},
				{want: "the org to read it from (Enter", answer: c.user},
				{want: "run sf org display --verbose --json --target-org " + c.user, answer: "y"},
				{want: "whitelist which org? numbers", answer: suffixPattern},
			}, "sf", "--env", "dev", "--host", "login.example.test")
			texts := []string{out, errOut, strings.Join(p.asked, "\n")}
			if c.ok {
				if code != 0 || !strings.Contains(out, "verify on your own org "+suffixUser+", as given for the host import") || !strings.Contains(out, "healthy on "+suffixUser) {
					t.Errorf("tg connect sf: %d\n%s\n%s", code, out, errOut)
				}
			} else if code != exitFailed || !strings.Contains(errOut, "the org the secret was read from does not fit the whitelist") ||
				!strings.Contains(errOut, "which takes "+suffixPattern) || strings.Contains(out, "== verify") {
				t.Errorf("tg connect sf: %d\n%s\n%s", code, out, errOut)
			}
			e.noSecrets([]string{importAuthURL, "5Aep" + "861-import-secret-9d2c"}, texts...)
		})
	}
}
