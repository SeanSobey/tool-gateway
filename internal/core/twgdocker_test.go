package core

import (
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Tests of twg runs in docker mode on the
// TWG app token alone, with TWG_SITE set from the connection's host and
// twg's telemetry switched off (packs/twg/pack.yaml).

// twgSwitches are the variables the twg pack sets on every run, in every
// mode, to stop telemetry and the update check.
var twgSwitches = map[string]string{"DO_NOT_TRACK": "1", "TWG_BACKGROUND_UPDATE_CHECK": "0", "TWG_DISABLE_3P_DATA_TELEMETRY": "1"}

// TestDockerTwgSiteFromConnection: in docker mode a twg run gets TWG_SITE
// from the connection's host (never from the core's environment or the
// credential reference), the telemetry switches, TWG_TOKEN from the
// reference and no TWG_USER when the reference does not supply one.
func TestDockerTwgSiteFromConnection(t *testing.T) {
	// The core's own environment must not choose the site, the user or
	// the token mode.
	t.Setenv("TWG_SITE", "other.example.test")
	t.Setenv("TWG_DOMAIN", "other.example.test")
	t.Setenv("TWG_USER", "core.user@example.test")
	t.Setenv("TWG_TOKEN_MODE", "classic")
	t.Setenv("DO_NOT_TRACK", "0")
	e := newM7bEnv(t, true, "")
	// The reference cannot supply the site either.
	e.refusedConn("twg", "", e.volumeRef(e.tenant, map[string]string{"TWG_TOKEN": twgToken, "TWG_SITE": "other.example.test"}, "TWG_TOKEN", "TWG_SITE"),
		"credential_not_applicable", "TWG_SITE")
	e.packConn("twg", "atlassian", "jira.example.test", "", e.volumeRef(e.tenant, map[string]string{"TWG_TOKEN": twgToken}, "TWG_TOKEN"))
	e.enableMCP(e.tenant, "twg")
	e.whitelistIn(e.tenant, "twg", "site", "jira.example.test", "")
	e.whitelistIn(e.tenant, "twg", "site", "other.example.test", "")

	for _, args := range [][]string{
		{"twg", "jira", "workitem", "get", "PROJ-123", "--site", "jira.example.test"},
		{"twg", "confluence", "content", "get", "12345", "-s", "jira.example.test"},
	} {
		r := e.run("", args...)
		if r.ExitCode != 0 {
			t.Fatalf("%v: %s", args, brief(r))
		}
		echo := echoOf(t, r)
		if echo.Env["TWG_SITE"] != "jira.example.test" {
			t.Errorf("%v: TWG_SITE is %q, want the connection's host", args[1:3], echo.Env["TWG_SITE"])
		}
		for k, want := range twgSwitches {
			if echo.Env[k] != want {
				t.Errorf("%v: %s = %q, want %q", args[1:3], k, echo.Env[k], want)
			}
		}
		if echo.Env["TWG_TOKEN"] != twgToken {
			t.Errorf("%v: TWG_TOKEN is not the reference's token", args[1:3])
		}
		for _, k := range []string{"TWG_USER", "TWG_TOKEN_MODE", "TWG_PROFILE", "TWG_DOMAIN"} {
			if _, ok := envValue(echo.Env, k); ok {
				t.Errorf("%v: %s reached twg", args[1:3], k)
			}
		}
	}

	// A whitelisted site that is not the connection's host is denied by
	// the gateway, and twg does not run.
	r := e.run("", "twg", "jira", "workitem", "get", "PROJ-1", "--site", "other.example.test")
	if r.ExitCode != wire.ExitDenied || len(r.Stdout) != 0 || !strings.Contains(messages(r), "not the site of connection atlassian (jira.example.test)") {
		t.Errorf("another whitelisted site: %s", brief(r))
	}
	rec := e.lastRecord()
	if rec.Decision != execlog.Deny || rec.DecisionSource != execlog.SourceGateway || !strings.HasPrefix(rec.DecisionReason, "connection_host: ") {
		t.Errorf("record: %s %s %q", rec.Decision, rec.DecisionSource, rec.DecisionReason)
	}
	// A site outside the whitelist is still denied by the whitelist first.
	if r := e.run("", "twg", "jira", "workitem", "get", "PROJ-1", "--site", "third.example.test"); r.ExitCode != wire.ExitDenied ||
		e.lastRecord().DecisionSource == execlog.SourceGateway {
		t.Errorf("a site outside the whitelist: %s, source %s", brief(r), e.lastRecord().DecisionSource)
	}
}

// TestTwgSiteBypasses (threat A4): for a connection whose
// host is a target (connection.host.target, twg's site), every way of
// naming another host is refused by the grammar or denied by the connection
// host check, and twg never runs: a trailing dot, upper case, a port, a
// scheme, a user name, a path, a control or bidirectional character,
// --site=other and -s other (whitelisted; the whitelist takes no wildcard
// for a site), the connection's host as a prefix of another, the flag
// twice, and the site after --. TWG_SITE and TWG_DOMAIN set in the
// core's environment never reach twg; the one site twg is given, by
// variable and by flag, is the connection's host. A connection whose host
// carries a port can never run twg, since no --site equals it. (A pack that
// passes or sets TWG_SITE does not load: TestConnectionHostNeverFromEnvironment
// in internal/pack.)
func TestTwgSiteBypasses(t *testing.T) {
	t.Setenv("TWG_SITE", "other.example.test")
	t.Setenv("TWG_DOMAIN", "other.example.test")
	e := newM7bEnv(t, true, "")
	e.packConn("twg", "atlassian", "jira.example.test", "", e.volumeRef(e.tenant, map[string]string{"TWG_TOKEN": twgToken}, "TWG_TOKEN"))
	e.enableMCP(e.tenant, "twg")
	for _, site := range []string{"jira.example.test", "other.example.test", "jira.example.test.other.example.test"} {
		e.whitelistIn(e.tenant, "twg", "site", site, "")
	}
	get := []string{"twg", "jira", "workitem", "get", "PROJ-1"}
	with := func(extra ...string) []string { return append(append([]string(nil), get...), extra...) }

	for _, c := range []struct {
		name string
		args []string
		want int
	}{
		{"a trailing dot", with("--site", "jira.example.test."), wire.ExitRefused},
		{"a trailing dot, joined", with("--site=jira.example.test."), wire.ExitRefused},
		{"upper case", with("--site", "JIRA.EXAMPLE.TEST"), wire.ExitRefused},
		{"mixed case, short flag", with("-s", "Jira.example.test"), wire.ExitRefused},
		{"a port", with("--site", "jira.example.test:443"), wire.ExitRefused},
		{"another port", with("--site", "jira.example.test:8443"), wire.ExitRefused},
		{"a scheme", with("--site", "https://jira.example.test"), wire.ExitRefused},
		{"a scheme and another host", with("--site", "https://other.example.test"), wire.ExitRefused},
		{"a user name", with("--site", "jira.example.test@other.example.test"), wire.ExitRefused},
		{"a path", with("--site", "jira.example.test/other.example.test"), wire.ExitRefused},
		{"a backslash", with("--site", "jira.example.test\\other.example.test"), wire.ExitRefused},
		{"a NUL", with("--site", "jira.example.test\x00other.example.test"), wire.ExitRefused},
		{"a newline", with("--site", "jira.example.test\nother.example.test"), wire.ExitRefused},
		{"a right-to-left override", with("--site", "\u202Etset.elpmaxe.arij"), wire.ExitRefused},
		{"a full stop look-alike", with("--site", "jira\u3002example.test"), wire.ExitRefused},
		{"empty", with("--site="), wire.ExitRefused},
		{"--site=other", with("--site=other.example.test"), wire.ExitDenied},
		{"-s other", with("-s", "other.example.test"), wire.ExitDenied},
		{"the connection's host as a suffix", with("--site", "jira.example.test.other.example.test"), wire.ExitDenied},
		{"the flag twice, the connection's host first", with("--site", "jira.example.test", "--site", "other.example.test"), wire.ExitRefused},
		{"the flag twice, the connection's host last", with("-s", "other.example.test", "--site", "jira.example.test"), wire.ExitRefused},
		{"the same host twice", with("--site", "jira.example.test", "-s", "jira.example.test"), wire.ExitRefused},
		{"the site after --", with("--", "--site", "other.example.test"), wire.ExitRefused},
		{"the site joined to a short flag", with("-sother.example.test"), wire.ExitRefused},
		{"another site by cloud id", with("--site", "jira.example.test", "--cloud-id", "0000"), wire.ExitRefused},
		{"no site at all", get, wire.ExitRefused},
	} {
		r := e.run("", c.args...)
		if r.ExitCode != c.want || len(r.Stdout) != 0 {
			t.Errorf("%s: exit %d, want %d; twg ran: %t", c.name, r.ExitCode, c.want, len(r.Stdout) != 0)
		}
		if c.want == wire.ExitDenied {
			if rec := e.lastRecord(); rec.DecisionSource != execlog.SourceGateway || !strings.HasPrefix(rec.DecisionReason, "connection_host: ") {
				t.Errorf("%s: denied by %s %q, want the connection host check", c.name, rec.DecisionSource, rec.DecisionReason)
			}
		}
	}

	// The connection's own host, by either flag form: twg is given that site
	// alone, by flag and by variable, whatever the core's environment holds.
	for _, args := range [][]string{with("--site", "jira.example.test"), with("--site=jira.example.test"), with("-s", "jira.example.test")} {
		r := e.run("", args...)
		if r.ExitCode != 0 {
			t.Fatalf("%q: %s", args, brief(r))
		}
		echo := echoOf(t, r)
		if echo.Env["TWG_SITE"] != "jira.example.test" {
			t.Errorf("%q: TWG_SITE is %q, want the connection's host", args, echo.Env["TWG_SITE"])
		}
		if _, ok := envValue(echo.Env, "TWG_DOMAIN"); ok {
			t.Errorf("%q: TWG_DOMAIN reached twg", args)
		}
		sites := 0
		for i, a := range echo.Args {
			if strings.Contains(a, "other.example.test") {
				t.Errorf("%q: twg's arguments name another site: %q", args, echo.Args)
			}
			if a == "--site" {
				sites++
				if i+1 >= len(echo.Args) || echo.Args[i+1] != "jira.example.test" {
					t.Errorf("%q: twg's --site is not the connection's host: %q", args, echo.Args)
				}
			}
			if a == "-s" || strings.HasPrefix(a, "--site=") {
				t.Errorf("%q: twg got the site in a form other than --site <host>: %q", args, echo.Args)
			}
		}
		if sites != 1 {
			t.Errorf("%q: twg got --site %d times: %q", args, sites, echo.Args)
		}
	}

	// A connection whose host carries a port: written, but no --site can
	// equal it, so twg never runs on it.
	_, bt := e.addPerson(blair)
	e.enableMCP(bt, "twg")
	e.whitelistIn(bt, "twg", "site", "jira.example.test", "")
	e.apiOK(alex, 201, "POST", "/tenants/"+bt+"/connections", map[string]any{"pack_id": "twg", "name": "ported", "upstream_url": "jira.example.test:8443",
		"credential_ref_id": e.volumeRef(bt, map[string]string{"TWG_TOKEN": "ATATT" + "-blair-ported-41d2"}, "TWG_TOKEN"), "reason": reason("a site with a port")})
	r := e.callAs(blair, wire.PathExec, wire.ExecRequest{Args: with("--site", "jira.example.test")})
	if r.ExitCode != wire.ExitDenied || len(r.Stdout) != 0 || !strings.Contains(messages(r), "not the site of connection ported (jira.example.test:8443)") {
		t.Errorf("a connection whose host has a port: %s", brief(r))
	}
}

// TestTwgSiteIsConnectionHost: in local mode (mode 1) too, TWG_SITE is the
// connection's host and the switches are set, no token or config folder
// is, and a --site that is not the connection's host is denied. Host names
// compare without regard to case, and a mixed-case connection host reaches
// twg lower-cased.
func TestTwgSiteIsConnectionHost(t *testing.T) {
	t.Setenv("TWG_SITE", "other.example.test")
	l := newM7bEnv(t, false, "")
	l.packConn("twg", "atlassian", "Jira.Example.test", "", l.credRef(l.tenant, storage.ProviderHost, "host"))
	l.enableMCP(l.tenant, "twg")
	// Every site below is whitelisted, so each one reaches the connection
	// host check rather than being denied by the whitelist.
	others := []string{"other.example.test", "jira.example.test.other.example.test", "example.test"}
	for _, site := range append([]string{"jira.example.test"}, others...) {
		l.whitelistIn(l.tenant, "twg", "site", site, "")
	}
	echo := echoOf(t, l.run("", "twg", "jira", "workitem", "get", "PROJ-123", "--site", "jira.example.test"))
	if echo.Env["TWG_SITE"] != "jira.example.test" {
		t.Errorf("local mode: TWG_SITE is %q, want the connection's host in lower case", echo.Env["TWG_SITE"])
	}
	for k, want := range twgSwitches {
		if echo.Env[k] != want {
			t.Errorf("local mode: %s = %q, want %q", k, echo.Env[k], want)
		}
	}
	for _, k := range []string{"TWG_TOKEN", "TWG_USER", "TWG_CONFIG_DIR"} {
		if _, ok := envValue(echo.Env, k); ok {
			t.Errorf("local mode set %s", k)
		}
	}
	for _, site := range others {
		if r := l.run("", "twg", "jira", "workitem", "get", "PROJ-1", "--site", site); r.ExitCode != wire.ExitDenied || len(r.Stdout) != 0 {
			t.Errorf("local mode, site %s: %s", site, brief(r))
		}
		if rec := l.lastRecord(); rec.DecisionSource != execlog.SourceGateway || !strings.HasPrefix(rec.DecisionReason, "connection_host: ") {
			t.Errorf("local mode, site %s: %s %q, want the connection host check", site, rec.DecisionSource, rec.DecisionReason)
		}
	}
	// The policy simulator decides the same way.
	sim := l.simulate(alex, l.tenant, admin.SimulateInput{Args: []string{"twg", "confluence", "content", "list", "--site", "other.example.test", "--space", "ENG"}})
	if sim.WouldRun || sim.ExitCode != wire.ExitDenied || sim.DecisionSource != execlog.SourceGateway || !strings.HasPrefix(sim.DecisionReason, "connection_host: ") {
		t.Errorf("simulator, another site: %+v", sim)
	}
}
