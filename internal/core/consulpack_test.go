package core

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Tests of the consul pack (D125, D126, D131, D133): a copy of the shipped
// pack run by the fake backend, which echoes the arguments and environment
// it got, so the server a command was routed to (its rebuilt -http-addr)
// and the token, if any, are seen. No real Consul or network is used;
// hosts, datacenters and tokens are invented.

const (
	consulA     = "consul-a.example.test"
	consulB     = "consul-b.example.test"
	consulToken = "consul-token-7e21c9d4"
)

// consulCopy makes the fake the consul executable and lets it report a
// version the grammar takes.
func consulCopy() [][2]string {
	return [][2]string{
		{"windows: consul.exe", "windows: " + fakebackend.Name + ".exe"},
		{"linux: consul\n", "linux: " + fakebackend.Name + "\n"},
		{"'Consul v(", "'" + fakebackend.Name + " ("},
		{"    CHECKPOINT_DISABLE: \"1\"", "    FAKEBK_VERSION: \"2.1.1\"\n    CHECKPOINT_DISABLE: \"1\""},
	}
}

// newConsulEnv starts a local core with the fake pack and a copy of the
// consul pack.
func newConsulEnv(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()
	packs := filepath.Join(dir, "packs")
	if err := fakebackend.WritePack(packs, fakebackend.PackOptions{}); err != nil {
		t.Fatal(err)
	}
	copyRepoPack(t, packs, "consul", consulCopy())
	if err := fakebackend.WriteConfig(dir, packs); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, dir: dir, packs: packs}
	e.start(nil)
	e.tenant = e.core.LocalPerson().DefaultTenantID
	if ps := e.core.byID["consul"]; ps == nil || ps.view().exeErr != nil || e.hostVersion("consul") == "" {
		t.Fatalf("the consul copy did not load: %+v\n%s", ps, e.logs.String())
	}
	return e
}

// TestConsulPackOnTheFake: each of the four reads reaches consul as its
// command words, then -http-addr with the connection's host (no scheme, no
// port) and the caller's flags in grammar order; no CONSUL_ variable of the
// core's own environment reaches it, and the gateway sets none (the address
// is the flag, never CONSUL_HTTP_ADDR as well); a connection with no
// credential gives consul no token; a server that is not the connection's
// never runs.
func TestConsulPackOnTheFake(t *testing.T) {
	for k, v := range map[string]string{"CONSUL_HTTP_ADDR": "https://other.example.test:8501", "CONSUL_HTTP_TOKEN": "core-token-1b2c",
		"CONSUL_HTTP_SSL": "true", "CONSUL_HTTP_TOKEN_FILE": "t.txt", "CONSUL_CACERT": "ca.pem", "CONSUL_PARTITION": "other"} {
		t.Setenv(k, v)
	}
	e := newConsulEnv(t)
	if pv := e.core.byID["consul"].view(); pv.version != "2.1.1" || !pv.verified {
		t.Errorf("consul: version %q, verified %t", pv.version, pv.verified)
	}
	dev := e.envID(e.tenant, "dev")
	conn := e.mcpConnection(e.tenant, "consul", consulA, dev, "")
	e.enableMCP(e.tenant, "consul")
	e.whitelistIn(e.tenant, "consul", "server", consulA, dev)
	e.whitelistIn(e.tenant, "consul", "server", consulB, dev)

	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"catalog", "datacenters", "--http-addr=" + consulA}, "catalog|datacenters|-http-addr|" + consulA},
		{[]string{"catalog", "nodes", "-datacenter", "dc1", "-service", "web", "-http-addr", consulA, "-filter", `Meta.rack == "a"`},
			"catalog|nodes|-http-addr|" + consulA + "|-datacenter|dc1|-filter|Meta.rack == \"a\"|-service|web"},
		{[]string{"catalog", "services", "-http-addr", consulA, "-datacenter=dc1", "-tags"}, "catalog|services|-http-addr|" + consulA + "|-datacenter|dc1|-tags"},
		{[]string{"members", "-http-addr", consulA, "-status", "-x"}, "members|-http-addr|" + consulA + "|-status=-x"},
	} {
		r := e.run("dev", append([]string{"consul"}, c.args...)...)
		echo := echoOf(t, r)
		if r.ExitCode != 0 || strings.Join(echo.Args, "|") != c.want || len(echo.Lead) != 0 {
			t.Errorf("%v: %s; args %q", c.args, brief(r), echo.Args)
		}
		for k := range echo.Env {
			if strings.HasPrefix(strings.ToUpper(k), "CONSUL_") {
				t.Errorf("%v: %s reached consul", c.args, k)
			}
		}
		if _, ok := echo.Env["PATH"]; ok {
			t.Errorf("%v: PATH reached consul", c.args)
		}
		if echo.Env["CHECKPOINT_DISABLE"] != "1" || echo.Env["NO_COLOR"] != "1" {
			t.Errorf("%v: the pack's settings: %q %q", c.args, echo.Env["CHECKPOINT_DISABLE"], echo.Env["NO_COLOR"])
		}
		rec := e.lastRecord()
		if rec.ConnectionID != conn.ID || rec.Target != consulA || rec.Status != execlog.StatusOK || strings.Join(rec.Arguments, "|") != c.want {
			t.Errorf("%v record: connection %s, target %s, %s, %q", c.args, rec.ConnectionID, rec.Target, rec.Status, rec.Arguments)
		}
	}
	if rec := e.lastRecord(); rec.SecondaryTarget != "" {
		t.Errorf("members names a datacenter: %q", rec.SecondaryTarget)
	}

	// One connection: a whitelisted server that is not its host is denied
	// after the whitelist; one off the whitelist by the whitelist. Nothing
	// runs.
	for _, c := range []struct{ server, source string }{{consulB, execlog.SourceGateway}, {"other.example.test", execlog.SourceWhitelist}} {
		r := e.run("dev", "consul", "members", "-http-addr", c.server)
		if rec := e.lastRecord(); r.ExitCode != wire.ExitDenied || len(r.Stdout) != 0 || rec.Status != execlog.StatusNotRun || rec.DecisionSource != c.source {
			t.Errorf("-http-addr %s: %s; record %s %s %q", c.server, brief(r), rec.Status, rec.DecisionSource, rec.DecisionReason)
		}
	}
	// The grammar refuses a URL, a port, a forbidden flag and a file
	// before anything else (120).
	for _, args := range [][]string{
		{"members", "-http-addr", "http://" + consulA},
		{"members", "-http-addr", consulA + ":8500"},
		{"members", "-http-addr", consulA, "-token", "x"},
		{"members", "-http-addr", consulA, "--wan"},
		{"catalog", "nodes", "-http-addr", consulA, "-datacenter", "dc1", "-filter", "@f"},
		{"catalog", "nodes", "-http-addr", consulA},
	} {
		r := e.run("dev", append([]string{"consul"}, args...)...)
		if rec := e.lastRecord(); r.ExitCode != wire.ExitRefused || rec.Status != execlog.StatusNotRun || rec.DecisionSource != execlog.SourceGrammar {
			t.Errorf("%v: %s; record %s %s", args, brief(r), rec.Status, rec.DecisionSource)
		}
	}
}

// TestConsulHostRouting (D133): two consul connections in one environment,
// one per lab's Consul, the second with an optional token (D126): a command
// runs on the connection whose host its -http-addr names, in any case, and
// consul gets that host and that connection's token (or none); a host with
// no connection, or an IP address, is denied by routing, naming the hosts
// that have one; a command that names no server is refused by the grammar.
func TestConsulHostRouting(t *testing.T) {
	t.Parallel()
	e := newConsulEnv(t)
	dev := e.envID(e.tenant, "dev")
	connA := e.mcpConnection(e.tenant, "consul", consulA, dev, "")
	connB := e.mcpConnection(e.tenant, "consul", strings.ToUpper(consulB), dev, e.storeRef(map[string]string{"CONSUL_HTTP_TOKEN": consulToken}))
	e.enableMCP(e.tenant, "consul")
	for _, h := range []string{consulA, consulB, "consul-c.example.test", "10.0.0.5"} {
		e.whitelistIn(e.tenant, "consul", "server", h, dev)
	}

	for _, c := range []struct {
		server, host, token string
		conn                string
	}{
		{consulB, consulB, consulToken, connB.ID},
		{consulA, consulA, "", connA.ID},
		{consulB, consulB, consulToken, connB.ID},
	} {
		r := e.run("dev", "consul", "catalog", "services", "-http-addr", c.server, "-datacenter", "dc1")
		echo := echoOf(t, r)
		want := "catalog|services|-http-addr|" + c.host + "|-datacenter|dc1"
		if r.ExitCode != 0 || strings.Join(echo.Args, "|") != want || echo.Env["CONSUL_HTTP_TOKEN"] != c.token {
			t.Errorf("-http-addr %s: %s; args %q; the token as wanted: %t", c.server, brief(r), echo.Args, echo.Env["CONSUL_HTTP_TOKEN"] == c.token)
		}
		if c.token == "" {
			if _, ok := echo.Env["CONSUL_HTTP_TOKEN"]; ok {
				t.Errorf("-http-addr %s: a token reached consul on a connection with none", c.server)
			}
		}
		if rec := e.lastRecord(); rec.ConnectionID != c.conn || rec.EnvironmentID != dev || rec.Target != c.server || rec.SecondaryTarget != "dc1" || rec.Status != execlog.StatusOK {
			t.Errorf("-http-addr %s record: connection %s (want %s), env %s, target %s/%s, %s", c.server, rec.ConnectionID, c.conn, rec.EnvironmentID, rec.Target, rec.SecondaryTarget, rec.Status)
		}
	}

	// A host with no connection, whitelisted or not, and an IP address:
	// denied by routing (121, source gateway), naming the hosts that have
	// one; nothing runs and no connection is recorded.
	for _, server := range []string{"consul-c.example.test", "consul-z.example.test", "10.0.0.5"} {
		r := e.run("dev", "consul", "members", "-http-addr", server)
		rec := e.lastRecord()
		if r.ExitCode != wire.ExitDenied || len(r.Stdout) != 0 || rec.Status != execlog.StatusNotRun || rec.DecisionSource != execlog.SourceGateway ||
			!strings.HasPrefix(rec.DecisionReason, "connection_host: ") || rec.ConnectionID != "" || rec.Target != server {
			t.Errorf("-http-addr %s: %s; record %s %s %q connection %q", server, brief(r), rec.Status, rec.DecisionSource, rec.DecisionReason, rec.ConnectionID)
		}
		if msg := messages(r); !strings.Contains(msg, "server "+server+" has no consul connection") || !strings.Contains(msg, "on: "+consulA+", "+consulB) {
			t.Errorf("-http-addr %s: message %q", server, msg)
		}
	}
	// With several connections, a command must name its server: the
	// grammar refuses one that does not (it is required on every command).
	r := e.run("dev", "consul", "members")
	if rec := e.lastRecord(); r.ExitCode != wire.ExitRefused || rec.DecisionSource != execlog.SourceGrammar || rec.ConnectionID != "" {
		t.Errorf("no server: %s; record %s %s", brief(r), rec.DecisionSource, rec.ConnectionID)
	}

	// A datacenter whitelist under one server (D56): with an exact entry,
	// that datacenter passes and another is denied, and a read that names
	// none (members, catalog datacenters) is denied too; catalog datacenters
	// cannot name one to pass the entry (it would list every datacenter
	// anyway), so -datacenter there is refused by the grammar (120); "*"
	// lets every one through.
	e.apiOK(alex, 201, "POST", "/tenants/"+e.tenant+"/policy/whitelist", map[string]any{"pack_id": "consul", "target_kind": "datacenter",
		"pattern": "dc1", "parent_target": consulA, "environment_id": dev, "reason": reason("one datacenter")})
	for _, c := range []struct {
		args []string
		code int
	}{
		{[]string{"catalog", "nodes", "-http-addr", consulA, "-datacenter", "dc1"}, 0},
		{[]string{"catalog", "nodes", "-http-addr", consulA, "-datacenter", "dc2"}, wire.ExitDenied},
		{[]string{"members", "-http-addr", consulA}, wire.ExitDenied},
		{[]string{"catalog", "datacenters", "-http-addr", consulA}, wire.ExitDenied},
		{[]string{"catalog", "datacenters", "-http-addr", consulA, "-datacenter", "dc1"}, wire.ExitRefused},
		// The entry is under consul-a only: consul-b's datacenters are not
		// narrowed.
		{[]string{"catalog", "nodes", "-http-addr", consulB, "-datacenter", "dc2"}, 0},
	} {
		r := e.run("dev", append([]string{"consul"}, c.args...)...)
		rec := e.lastRecord()
		if r.ExitCode != c.code || (c.code == wire.ExitDenied && rec.DecisionSource != execlog.SourceWhitelist) ||
			(c.code == wire.ExitRefused && rec.DecisionSource != execlog.SourceGrammar) {
			t.Errorf("%v with a datacenter entry: %s; record %s %q", c.args, brief(r), rec.DecisionSource, rec.DecisionReason)
		}
	}
	e.apiOK(alex, 201, "POST", "/tenants/"+e.tenant+"/policy/whitelist", map[string]any{"pack_id": "consul", "target_kind": "datacenter",
		"pattern": "*", "parent_target": consulA, "environment_id": dev, "reason": reason("every datacenter")})
	for _, args := range [][]string{{"members", "-http-addr", consulA}, {"catalog", "datacenters", "-http-addr", consulA}, {"catalog", "nodes", "-http-addr", consulA, "-datacenter", "dc2"}} {
		if r := e.run("dev", append([]string{"consul"}, args...)...); r.ExitCode != 0 {
			t.Errorf("%v under *: %s", args, brief(r))
		}
	}

	// The token never reached a record or the log.
	var all []string
	for _, rec := range e.records() {
		all = append(all, strings.Join(rec.Arguments, " "), rec.DecisionReason, rec.Error)
	}
	all = append(all, e.logs.String())
	for _, s := range all {
		if strings.Contains(s, consulToken) {
			t.Error("a record or the log holds the token")
		}
	}
}

// TestConsulOnboarding (D126, D131, D133): guided set-up of a lab's Consul
// in local mode offers the token as optional; with none, no reference is
// made, the connection is created on the host the person gave, verify runs
// catalog datacenters on that host and is healthy; a second lab's Consul in
// the same environment is another connection beside it (host-target
// routing), verified on its own host.
func TestConsulOnboarding(t *testing.T) {
	t.Parallel()
	e := newConsulEnv(t)
	tid := e.tenant
	body := func(host, name string) map[string]any {
		// The server is whitelisted as the person's pick (the team policy
		// carries it); no datacenter is picked.
		b := map[string]any{"pack_id": "consul", "environment": "dev", "host": host, "via": "cli", "reason": "set up a lab's consul",
			"targets": []map[string]string{{"kind": "server", "pattern": host}}}
		if name != "" {
			b["name"] = name
		}
		return b
	}
	var plan admin.OnboardingPlan
	e.onboardOK(alex, tid, "plan", map[string]any{"pack_id": "consul", "environment": "dev", "host": consulA}, &plan)
	if !plan.Available || len(plan.Variables) != 1 || *plan.Variables[0].Name != "CONSUL_HTTP_TOKEN" || plan.Variables[0].Required {
		t.Errorf("plan %+v", plan)
	}
	if deref(plan.HostExample) != "consul.example.test" {
		t.Errorf("consul's example host %v", plan.HostExample)
	}
	if s := stepOf(t, plan.Steps, "credential"); s.State != "not_needed" {
		t.Errorf("plan's credential step %+v", s)
	}
	for _, c := range []struct{ host, name string }{{consulA, ""}, {consulB, "consul-dev-b"}} {
		var res admin.OnboardingResult
		e.onboardOK(alex, tid, "apply", body(c.host, c.name), &res)
		if s := stepOf(t, res.Steps, "credential"); s.State != "not_needed" || len(res.SecretsNeeded) != 0 || stepOf(t, res.Steps, "connection").State != "created" {
			t.Fatalf("apply on %s: %+v", c.host, res)
		}
		var v admin.OnboardingVerifyResult
		e.onboardOK(alex, tid, "verify", map[string]any{"pack_id": "consul", "environment": "dev", "host": c.host}, &v)
		if v.Outcome != "healthy" {
			t.Errorf("verify on %s: %+v\n%s", c.host, v, e.logs.String())
		}
		rec := e.lastRecord()
		if rec.CommandPath != "catalog datacenters" || rec.Target != c.host || strings.Join(rec.Arguments, "|") != "catalog|datacenters|-http-addr|"+c.host {
			t.Errorf("verify on %s ran %s on %s: %q", c.host, rec.CommandPath, rec.Target, rec.Arguments)
		}
	}
	// Both connections now route.
	for _, h := range []string{consulA, consulB} {
		r := e.run("dev", "consul", "members", "-http-addr", h)
		if echo := echoOf(t, r); r.ExitCode != 0 || strings.Join(echo.Args, "|") != "members|-http-addr|"+h {
			t.Errorf("members on %s after onboarding: %s; args %q", h, brief(r), echo.Args)
		}
	}
}
