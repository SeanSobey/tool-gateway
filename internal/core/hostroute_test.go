package core

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Tests of host-target routing (D133 and a SQL request): a pack
// whose connection host is a target (sqlcmd's server) may have several
// active connections in one environment, each on its own host, and a command
// runs on the one whose host it names; and of D140, the sqlcmd connection's
// encrypt setting. The sqlcmd copy runs the fake backend, which echoes the
// arguments and environment it got, so the server and login that ran are
// seen. Hosts, logins and secrets are invented.

const (
	routeUserA = "reader-a"
	routePassA = "route-pass-a-5d1e"
	routeUserB = "reader-b"
	routePassB = "route-pass-b-9c3f"
)

// sqlQuery is a sqlcmd query on a server.
func sqlQuery(server string, extra ...string) []string {
	return append([]string{"sqlcmd", "-S", server, "-d", "AppDb", "-Q", "SELECT 1"}, extra...)
}

// TestHostRouting: two sqlcmd connections in one environment, on two hosts
// with two logins, each run with its own host and login, whichever is asked
// first and in any case; the record names the connection that ran; a host
// with no connection is denied before the whitelist, naming the hosts that
// have one; a command that names no host cannot be routed; the whitelist
// still decides for a host that has a connection.
func TestHostRouting(t *testing.T) {
	t.Parallel()
	e := newSQLPacksEnv(t)
	uat := e.envID(e.tenant, "uat")
	connA := e.mcpConnection(e.tenant, "sqlcmd", "sql1.example.test", uat, e.storeRef(map[string]string{"SQLCMDUSER": routeUserA, "SQLCMDPASSWORD": routePassA}))
	// Stored in other case: host names are compared with case ignored.
	connB := e.mcpConnection(e.tenant, "sqlcmd", "SQL4.Example.Test", uat, e.storeRef(map[string]string{"SQLCMDUSER": routeUserB, "SQLCMDPASSWORD": routePassB}))
	e.enableMCP(e.tenant, "sqlcmd")
	for _, h := range []string{"sql1.example.test", "sql4.example.test", "sql9.example.test"} {
		e.whitelistIn(e.tenant, "sqlcmd", "server", h, uat)
	}

	for _, c := range []struct {
		server, user, pass, host string
		conn                     *storage.Connection
	}{
		{"sql4.example.test", routeUserB, routePassB, "sql4.example.test", connB},
		{"sql1.example.test", routeUserA, routePassA, "sql1.example.test", connA},
		{"sql4.example.test", routeUserB, routePassB, "sql4.example.test", connB},
	} {
		r := e.run("uat", sqlQuery(c.server)...)
		echo := echoOf(t, r)
		if r.ExitCode != 0 || echo.Env["SQLCMDSERVER"] != c.host || echo.Env["SQLCMDUSER"] != c.user || echo.Env["SQLCMDPASSWORD"] != c.pass {
			t.Errorf("-S %s: %s; server %q, user %q, its password: %t", c.server, brief(r), echo.Env["SQLCMDSERVER"], echo.Env["SQLCMDUSER"], echo.Env["SQLCMDPASSWORD"] == c.pass)
		}
		rec := e.lastRecord()
		if rec.ConnectionID != c.conn.ID || rec.EnvironmentID != uat || rec.Target != c.server || rec.Status != execlog.StatusOK || rec.BackendVersionID != c.conn.BackendVersionID {
			t.Errorf("-S %s record: connection %s (want %s), env %s, target %s, %s", c.server, rec.ConnectionID, c.conn.ID, rec.EnvironmentID, rec.Target, rec.Status)
		}
	}

	// A host with no connection: denied (121, source gateway) before the
	// whitelist, whitelisted or not, naming the hosts that have one; nothing
	// runs and no connection is recorded.
	for _, server := range []string{"sql9.example.test", "other.example.test"} {
		r := e.run("uat", sqlQuery(server)...)
		rec := e.lastRecord()
		msg := messages(r)
		if r.ExitCode != wire.ExitDenied || len(r.Stdout) != 0 || rec.Status != execlog.StatusNotRun || rec.DecisionSource != execlog.SourceGateway ||
			!strings.HasPrefix(rec.DecisionReason, "connection_host: ") || rec.ConnectionID != "" || rec.EnvironmentID != uat || rec.Target != server {
			t.Errorf("-S %s: %s; record %s %s %q connection %q", server, brief(r), rec.Status, rec.DecisionSource, rec.DecisionReason, rec.ConnectionID)
		}
		if !strings.Contains(msg, "server "+server+" has no sqlcmd connection") || !strings.Contains(msg, "on: sql1.example.test, sql4.example.test") {
			t.Errorf("-S %s: message %q", server, msg)
		}
	}

	// The grammar still decides first: a refused command is refused (120)
	// whatever its host.
	r := e.run("uat", "sqlcmd", "-S", "sql1.example.test", "-d", "AppDb", "-Q", ":!! calc")
	if rec := e.lastRecord(); r.ExitCode != wire.ExitRefused || rec.Status != execlog.StatusNotRun || rec.DecisionSource != execlog.SourceGrammar {
		t.Errorf("a refused query: %s; record %s %s", brief(r), rec.Status, rec.DecisionSource)
	}

	// The whitelist decides for a host that has a connection: removed from
	// the whitelist, its connection is denied by the whitelist.
	e.write(func(tx storage.Tx) error {
		ts := tx.Tenant(e.tenant)
		c, err := ts.GetConnection(connB.ID)
		if err != nil {
			return err
		}
		c.UpstreamURL = "acorn16.example.test"
		return ts.UpdateConnection(c)
	})
	r = e.run("uat", sqlQuery("acorn16.example.test")...)
	if rec := e.lastRecord(); r.ExitCode != wire.ExitDenied || rec.DecisionSource != execlog.SourceWhitelist || rec.ConnectionID != connB.ID {
		t.Errorf("a connection's host off the whitelist: %s; record %s %q %s", brief(r), rec.DecisionSource, rec.DecisionReason, rec.ConnectionID)
	}

	// One connection in another environment: unchanged, the old path (the
	// connection is chosen before the parse, and a host that is not its own
	// is denied after the whitelist).
	dev := e.envID(e.tenant, "dev")
	e.mcpConnection(e.tenant, "sqlcmd", "devd01.example.test", dev, e.storeRef(map[string]string{"SQLCMDUSER": routeUserA, "SQLCMDPASSWORD": routePassA}))
	e.whitelistIn(e.tenant, "sqlcmd", "server", "devd02.example.test", dev)
	r = e.run("dev", sqlQuery("devd02.example.test")...)
	if rec := e.lastRecord(); r.ExitCode != wire.ExitDenied || rec.DecisionSource != execlog.SourceGateway || !strings.Contains(messages(r), "is not the server of connection") {
		t.Errorf("one connection, another host: %s; record %s %q", brief(r), rec.DecisionSource, rec.DecisionReason)
	}

	// No password reached a record or the log.
	var all []string
	for _, rec := range e.records() {
		all = append(all, strings.Join(rec.Arguments, " "), rec.DecisionReason, rec.Error)
	}
	all = append(all, e.logs.String())
	for _, s := range all {
		if strings.Contains(s, routePassA) || strings.Contains(s, routePassB) {
			t.Error("a record or the log holds a password")
		}
	}
}

// TestHostRoutingConnectionRules: through the admin API, a second active
// sqlcmd connection in an environment is accepted on another host and
// refused on the same host, case aside (connection_exists), also when a
// connection is moved or enabled onto a taken host; a pack whose host is
// not a target (the fake) still refuses a second; each connection keeps its
// own credential reference.
func TestHostRoutingConnectionRules(t *testing.T) {
	t.Parallel()
	e := newSQLPacksEnv(t)
	tp := "/tenants/" + e.tenant
	add := func(pack, name, host, env, cred string) (int, string, []byte) {
		b := map[string]any{"pack_id": pack, "name": name, "upstream_url": host, "reason": reason("a lab server")}
		if env != "" {
			b["environment_id"] = env
		}
		if cred != "" {
			b["credential_ref_id"] = cred
		}
		return e.api(alex, "POST", tp+"/connections", b)
	}
	login := func() string {
		return e.storeRef(map[string]string{"SQLCMDUSER": routeUserA, "SQLCMDPASSWORD": routePassA})
	}
	idOf := func(data []byte) string {
		var c struct{ ID string }
		_ = json.Unmarshal(data, &c)
		return c.ID
	}
	if st, code, data := add("sqlcmd", "sql-sql1", "sql1.example.test", "uat", login()); st != http.StatusCreated {
		t.Fatalf("first: %d %s %s", st, code, data)
	}
	st, code, data := add("sqlcmd", "sql-sql4", "sql4.example.test", "uat", login())
	if st != http.StatusCreated {
		t.Fatalf("a second host: %d %s %s", st, code, data)
	}
	second := idOf(data)
	for _, host := range []string{"sql1.example.test", "SQL1.example.test", "sql4.Example.Test"} {
		if st, code, data := add("sqlcmd", "sql-again-"+ids.New()[20:], host, "uat", login()); st != http.StatusConflict || code != "connection_exists" || !strings.Contains(string(data), "on host") {
			t.Errorf("host %s again: %d %s %s", host, st, code, data)
		}
	}
	// Another environment, the same host: its own.
	if st, code, data := add("sqlcmd", "sql-dev-sql1", "sql1.example.test", "dev", login()); st != http.StatusCreated {
		t.Errorf("the same host in another environment: %d %s %s", st, code, data)
	}
	// Moving the second onto the first's host is refused; disabled, it may
	// move, and enabling it there again is refused.
	e.apiCode(alex, http.StatusConflict, "connection_exists", "PATCH", tp+"/connections/"+second, map[string]any{"upstream_url": "Sql1.example.test", "reason": reason("move")})
	e.apiOK(alex, http.StatusOK, "POST", tp+"/connections/"+second+"/disable", map[string]any{"reason": reason("off")})
	e.apiOK(alex, http.StatusOK, "PATCH", tp+"/connections/"+second, map[string]any{"upstream_url": "sql1.example.test", "reason": reason("move")})
	e.apiCode(alex, http.StatusConflict, "connection_exists", "PATCH", tp+"/connections/"+second, map[string]any{"status": "active", "reason": reason("on")})
	// One reference per connection still (data-model.md, "One connection
	// per reference").
	shared := login()
	if st, _, _ := add("sqlcmd", "sql-acorn21", "acorn21.example.test", "uat", shared); st != http.StatusCreated {
		t.Fatalf("acorn21: %d", st)
	}
	if st, code, _ := add("sqlcmd", "sql-acorn22", "acorn22.example.test", "uat", shared); st != http.StatusConflict || code != "credential_shared" {
		t.Errorf("a shared reference: %d %s", st, code)
	}

	// The fake pack's host is not a target: one connection per environment.
	if st, code, data := add("fake", "fake-1", "one.example.test", "", ""); st != http.StatusCreated {
		t.Fatalf("fake: %d %s %s", st, code, data)
	}
	if st, code, _ := add("fake", "fake-2", "two.example.test", "", ""); st != http.StatusConflict || code != "connection_exists" {
		t.Errorf("a second fake connection on another host: %d %s", st, code)
	}
}

// TestHostRoutingPackWithoutHostTarget: two active connections of a pack
// whose host is not a target (written past the admin API) are refused at
// run time, as before (123, disable all but one).
func TestHostRoutingPackWithoutHostTarget(t *testing.T) {
	t.Parallel()
	e := newSQLPacksEnv(t)
	e.addConnection(e.tenant, "one.example.test", "")
	e.addConnection(e.tenant, "two.example.test", "")
	e.grant(e.tenant, fakebackend.AllowAll)
	r := e.exec("fake", "echo", "-R", "a/b")
	if r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "has 2 active connections for fake; disable all but one") {
		t.Errorf("two fake connections: %s", brief(r))
	}
}

// TestHostRoutingVersions: two connections in one environment pinning
// different versions each run their own executable and record their own
// version, and a version outside the grammar's range is recorded as
// unverified on its own connection only. (A pack has one grammar until
// version selection is built, so two grammars cannot be loaded yet;
// TestRouteDisagrees covers the check that a routed command is parsed
// again under the chosen connection's grammar.)
func TestHostRoutingVersions(t *testing.T) {
	e := newSQLPacksEnv(t)

	// Store versions 1.12.0 (in the grammar's range) and 2.0.0 (outside
	// it), each its own copy of the fake.
	storeVersion := func(version string) (*storage.BackendVersion, string) {
		d := t.TempDir()
		exe, err := fakebackend.Install(fakeExe, d, fakebackend.Name)
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now()
		v := &storage.BackendVersion{ID: ids.New(), PackID: "sqlcmd", Version: version, Origin: storage.OriginStore, InstallPath: exe, Status: storage.VersionInstalled, CheckedAt: &now}
		e.write(func(tx storage.Tx) error { return tx.Platform().InsertBackendVersion(v) })
		return v, d
	}
	v112, dir112 := storeVersion("1.12.0")
	v200, dir200 := storeVersion("2.0.0")
	uat := e.envID(e.tenant, "uat")
	pin := func(name, host, versionID string) *storage.Connection {
		c := e.mcpConnection(e.tenant, "sqlcmd", host, uat, e.storeRef(map[string]string{"SQLCMDUSER": routeUserA, "SQLCMDPASSWORD": routePassA}))
		e.write(func(tx storage.Tx) error {
			ts := tx.Tenant(e.tenant)
			c.Name, c.BackendVersionID = name, versionID
			return ts.UpdateConnection(c)
		})
		return c
	}
	e.enableMCP(e.tenant, "sqlcmd")
	for _, h := range []string{"a.example.test", "b.example.test", "c.example.test"} {
		e.whitelistIn(e.tenant, "sqlcmd", "server", h, uat)
	}

	// One grammar, two versions: c1 on the host's 1.11.0, c2 on 1.12.0.
	c1 := pin("c1", "a.example.test", e.hostVersion("sqlcmd"))
	c2 := pin("c2", "b.example.test", v112.ID)
	for _, c := range []struct {
		server, dir string
		conn        *storage.Connection
	}{{"a.example.test", binDir, c1}, {"b.example.test", dir112, c2}} {
		r := e.run("uat", sqlQuery(c.server)...)
		echo := echoOf(t, r)
		rec := e.lastRecord()
		if r.ExitCode != 0 || normal(filepath.Dir(echo.Exe)) != normal(c.dir) || rec.ConnectionID != c.conn.ID || rec.BackendVersionID != c.conn.BackendVersionID {
			t.Errorf("-S %s: %s; exe %s, record connection %s version %s", c.server, brief(r), echo.Exe, rec.ConnectionID, rec.BackendVersionID)
		}
	}

	// c2 now pins 2.0.0, outside the grammar's range: it runs (no
	// connection requires an exact grammar) and is recorded unverified,
	// and c1 is not.
	e.write(func(tx storage.Tx) error {
		ts := tx.Tenant(e.tenant)
		c2.BackendVersionID = v200.ID
		return ts.UpdateConnection(c2)
	})
	r := e.run("uat", sqlQuery("b.example.test")...)
	echo := echoOf(t, r)
	rec := e.lastRecord()
	if r.ExitCode != 0 || normal(filepath.Dir(echo.Exe)) != normal(dir200) || rec.ConnectionID != c2.ID || rec.BackendVersionID != v200.ID || !rec.Unverified {
		t.Errorf("2.0.0: %s; exe %s, record %s %s unverified %t", brief(r), echo.Exe, rec.ConnectionID, rec.BackendVersionID, rec.Unverified)
	}
	r = e.run("uat", sqlQuery("a.example.test")...)
	if rec := e.lastRecord(); r.ExitCode != 0 || rec.ConnectionID != c1.ID || rec.Unverified {
		t.Errorf("1.11.0 beside it: %s; record %s unverified %t", brief(r), rec.ConnectionID, rec.Unverified)
	}
	// Refused by the grammar: 120, before any connection is picked.
	r = e.run("uat", "sqlcmd", "-S", "a.example.test", "-d", "AppDb", "-Q", "SELECT 1", "-U", "sa")
	if rec := e.lastRecord(); r.ExitCode != wire.ExitRefused || rec.DecisionSource != execlog.SourceGrammar || rec.DecisionReason != "refused: forbidden_flag" || rec.ConnectionID != "" {
		t.Errorf("a refused command: %s; record %s %q %s", brief(r), rec.DecisionSource, rec.DecisionReason, rec.ConnectionID)
	}
}

// TestRouteDisagrees: a routed command whose parse under the chosen
// connection's own grammar names another host than the one it was routed
// by, or none, is denied; the same host in another case is not.
func TestRouteDisagrees(t *testing.T) {
	t.Parallel()
	p, err := pack.Load(filepath.Join("..", "..", "packs", "sqlcmd"))
	if err != nil {
		t.Fatal(err)
	}
	conn := &storage.Connection{Name: "c2", UpstreamURL: "b.example.test"}
	for _, c := range []struct {
		target *grammar.Target
		want   string
	}{
		{&grammar.Target{Kind: "server", Value: "b.example.test"}, ""},
		{&grammar.Target{Kind: "server", Value: "B.Example.Test"}, ""},
		{&grammar.Target{Kind: "server", Value: "a.example.test"}, "routed to connection c2 by server b.example.test, but the grammar of that connection's backend version reads server a.example.test from it; nothing runs"},
		{&grammar.Target{Kind: "database", Value: "b.example.test"}, "reads no server from it"},
		{nil, "reads no server from it"},
	} {
		got := routeDisagrees(p, conn, &grammar.Request{Target: c.target}, "b.example.test")
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%+v: %q, want %q", c.target, got, c.want)
		}
	}
}

// TestOnboardingVerifyHostTarget: with two twg connections (one per site),
// onboarding verify for the connection on one site with an explicit target
// of the other site is refused (422 invalid_target) and writes no health
// and no audit event on either connection, and runs nothing; with the
// connection's own site (in any case) or no target, it runs on that site
// and sets that connection's health only. (The targets route makes the
// same check; no pack lists a kind under its connection's host yet.)
func TestOnboardingVerifyHostTarget(t *testing.T) {
	t.Parallel()
	e := newM4Env(t, false, "")
	a := e.packConnection("twg", "a.example.test", "")
	b := e.packConnection("twg", "b.example.test", "")
	e.enableMCP(e.tenant, "twg")
	e.whitelistIn(e.tenant, "twg", "site", "a.example.test", "")
	e.whitelistIn(e.tenant, "twg", "site", "b.example.test", "")
	tp := "/tenants/" + e.tenant + "/onboarding"
	health := func(c *storage.Connection) string {
		var h string
		e.write(func(tx storage.Tx) error {
			got, err := tx.Tenant(e.tenant).GetConnection(c.ID)
			if err == nil {
				h = got.LastHealthStatus
			}
			return err
		})
		return h
	}
	verifies := func() int {
		n := 0
		for _, ev := range e.tenantAudit(e.tenant) {
			if ev.Action == storage.ActionOnboardingVerify {
				n++
			}
		}
		return n
	}
	runs := len(e.records())
	for _, target := range []string{"b.example.test", "B.example.test"} {
		e.apiCode(alex, http.StatusUnprocessableEntity, "invalid_target", "POST", tp+"/verify", map[string]any{"pack_id": "twg", "host": "a.example.test", "target": target})
	}
	if health(a) != storage.HealthNotChecked || health(b) != storage.HealthNotChecked || verifies() != 0 || len(e.records()) != runs {
		t.Fatalf("a refused verify wrote something: health %s %s, %d verify events, %d runs", health(a), health(b), verifies(), len(e.records())-runs)
	}
	// Without host, with two connections: host_required.
	e.apiCode(alex, http.StatusUnprocessableEntity, "host_required", "POST", tp+"/verify", map[string]any{"pack_id": "twg"})

	// The connection's own site, in another case, and no target: that
	// connection's health only.
	var res struct {
		Outcome      string  `json:"outcome"`
		Target       *string `json:"target"`
		ConnectionID string  `json:"connection_id"`
	}
	data := e.apiOK(alex, http.StatusOK, "POST", tp+"/verify", map[string]any{"pack_id": "twg", "host": "a.example.test", "target": "A.Example.Test"})
	if err := json.Unmarshal(data, &res); err != nil || res.Outcome != "healthy" || res.Target == nil || *res.Target != "a.example.test" || res.ConnectionID != a.ID {
		t.Errorf("verify on a's own site: %s", data)
	}
	if rec := e.lastRecord(); rec.ConnectionID != a.ID || health(a) != storage.HealthHealthy || health(b) != storage.HealthNotChecked {
		t.Errorf("after verify on a: record %s, health %s %s", rec.ConnectionID, health(a), health(b))
	}
	data = e.apiOK(alex, http.StatusOK, "POST", tp+"/verify", map[string]any{"pack_id": "twg", "host": "b.example.test"})
	if err := json.Unmarshal(data, &res); err != nil || res.Outcome != "healthy" || res.ConnectionID != b.ID || e.lastRecord().ConnectionID != b.ID || health(b) != storage.HealthHealthy {
		t.Errorf("verify on b: %s", data)
	}
	if verifies() != 2 {
		t.Errorf("%d verify events, want 2", verifies())
	}

	// A site with no connection: twg has no environments, and the denial
	// says so rather than naming an empty one.
	r := e.run("", "twg", "jira", "workitem", "get", "PROJ-1", "--site", "c.example.test")
	if msg := messages(r); r.ExitCode != wire.ExitDenied || !strings.Contains(msg, "has 2 twg connections with no environment, one per site, on: a.example.test, b.example.test") ||
		strings.Contains(msg, "in environment") {
		t.Errorf("a site with no connection: %s", brief(r))
	}
}

// TestRouteHostList: a routing denial names at most ten hosts, then how
// many more; and where the candidates are.
func TestRouteHostList(t *testing.T) {
	t.Parallel()
	var hosts []string
	for i := 0; i < 12; i++ {
		hosts = append(hosts, fmt.Sprintf("h%02d.example.test", i))
	}
	if got := cappedList(hosts[:2]); got != "h00.example.test, h01.example.test" {
		t.Errorf("two: %q", got)
	}
	if got := cappedList(hosts[:10]); strings.Contains(got, "more") || strings.Count(got, ", ") != 9 {
		t.Errorf("ten: %q", got)
	}
	if got := cappedList(hosts); !strings.HasSuffix(got, "h09.example.test and 2 more") || strings.Contains(got, "h10") {
		t.Errorf("twelve: %q", got)
	}
	if envPhrase("") != "with no environment" || envPhrase("dev") != "in environment dev" {
		t.Errorf("envPhrase: %q %q", envPhrase(""), envPhrase("dev"))
	}
}

// TestEncryptSetting (D140): a tenant administrator sets a sqlcmd
// connection's encrypt setting; disable, optional, mandatory or strict
// reaches the rebuilt arguments of that connection's runs as
// --encrypt-connection=<value>, and default or no setting adds nothing
// (go-sqlcmd's own default applies); the other connection in
// the environment is untouched; hostile or unknown settings are refused
// when written (422 invalid_settings) and nothing is stored; the caller
// can never give the flag.
func TestEncryptSetting(t *testing.T) {
	t.Parallel()
	e := newSQLPacksEnv(t)
	uat := e.envID(e.tenant, "uat")
	connA := e.mcpConnection(e.tenant, "sqlcmd", "sql1.example.test", uat, e.storeRef(map[string]string{"SQLCMDUSER": routeUserA, "SQLCMDPASSWORD": routePassA}))
	e.mcpConnection(e.tenant, "sqlcmd", "sql4.example.test", uat, e.storeRef(map[string]string{"SQLCMDUSER": routeUserB, "SQLCMDPASSWORD": routePassB}))
	e.enableMCP(e.tenant, "sqlcmd")
	e.whitelistIn(e.tenant, "sqlcmd", "server", "sql1.example.test", uat)
	e.whitelistIn(e.tenant, "sqlcmd", "server", "sql4.example.test", uat)
	path := "/tenants/" + e.tenant + "/connections/" + connA.ID
	base := "--disable-variable-substitution|--application-intent|ReadOnly|"
	rest := "--server|sql1.example.test|--database-name|AppDb|--query|SELECT 1"
	args := func(server string) string {
		r := e.run("uat", sqlQuery(server)...)
		if r.ExitCode != 0 {
			t.Fatalf("-S %s: %s", server, brief(r))
		}
		got := strings.Join(echoOf(t, r).Args, "|")
		if rec := strings.Join(e.lastRecord().Arguments, "|"); rec != got {
			t.Errorf("the record's arguments %q are not what ran, %q", rec, got)
		}
		return got
	}
	if got := args("sql1.example.test"); got != base+rest {
		t.Errorf("no setting: %q", got)
	}
	for _, c := range []struct{ value, want string }{
		{"disable", base + "--encrypt-connection=disable|" + rest},
		{"optional", base + "--encrypt-connection=optional|" + rest},
		{"mandatory", base + "--encrypt-connection=mandatory|" + rest},
		{"strict", base + "--encrypt-connection=strict|" + rest},
		{"default", base + rest},
	} {
		data := e.apiOK(alex, http.StatusOK, "PATCH", path, map[string]any{"settings": map[string]string{"encrypt": c.value}, "reason": reason("lab TLS")})
		var view struct{ Settings map[string]string }
		if err := json.Unmarshal(data, &view); err != nil || view.Settings["encrypt"] != c.value {
			t.Errorf("encrypt %s: stored %s", c.value, data)
		}
		if got := args("sql1.example.test"); got != c.want {
			t.Errorf("encrypt %s: %q, want %q", c.value, got, c.want)
		}
		// The other connection in the environment keeps no flag.
		if got := args("sql4.example.test"); strings.Contains(got, "encrypt") {
			t.Errorf("encrypt %s on sql1 reached sql4: %q", c.value, got)
		}
	}
	e.apiOK(alex, http.StatusOK, "PATCH", path, map[string]any{"settings": map[string]string{"encrypt": "disable"}, "reason": reason("lab TLS")})

	// Refused when written; the stored value stays disable.
	for _, s := range []any{
		map[string]any{"encrypt": "Disable"},
		map[string]any{"encrypt": "disable "},
		map[string]any{"encrypt": "disable" + string(rune(0))},
		map[string]any{"encrypt": "disable" + string(rune(0x202E))},
		map[string]any{"encrypt": "--trust-server-certificate"},
		map[string]any{"encrypt": "disable --trust-server-certificate"},
		map[string]any{"encrypt": "@file"},
		map[string]any{"encrypt": true},
		map[string]any{"encrypt": 0},
		map[string]any{"encrypt": []string{"disable"}},
		map[string]any{"encrypt": nil},
		map[string]any{"tls": "off"},
		map[string]any{"encrypt": "disable", "trust_server_certificate": "true"},
		[]string{"encrypt"},
		"disable",
	} {
		e.apiCode(alex, http.StatusUnprocessableEntity, "invalid_settings", "PATCH", path, map[string]any{"settings": s, "reason": reason("bad")})
	}
	if got := args("sql1.example.test"); !strings.Contains(got, "|--encrypt-connection=disable|") {
		t.Errorf("after refused writes: %q", got)
	}
	// A pack with no settings takes none.
	fake := e.addConnection(e.tenant, "one.example.test", "")
	e.apiCode(alex, http.StatusUnprocessableEntity, "invalid_settings", "PATCH", "/tenants/"+e.tenant+"/connections/"+fake.ID,
		map[string]any{"settings": map[string]string{"encrypt": "disable"}, "reason": reason("bad")})

	// The caller can never give the flag.
	for _, extra := range [][]string{{"-N", "strict"}, {"--encrypt-connection", "strict"}, {"--encrypt-connection=mandatory"}, {"-N"}} {
		r := e.run("uat", sqlQuery("sql1.example.test", extra...)...)
		if rec := e.lastRecord(); r.ExitCode != wire.ExitRefused || rec.DecisionReason != "refused: forbidden_flag" || len(r.Stdout) != 0 {
			t.Errorf("%q: %s; record %q", extra, brief(r), rec.DecisionReason)
		}
	}

	// A stored value the pack does not take (written past the API): the
	// connection does not run (123), and says how to fix it.
	e.write(func(tx storage.Tx) error {
		ts := tx.Tenant(e.tenant)
		c, err := ts.GetConnection(connA.ID)
		if err != nil {
			return err
		}
		c.Settings = json.RawMessage(`{"encrypt":"--x"}`)
		return ts.UpdateConnection(c)
	})
	r := e.run("uat", sqlQuery("sql1.example.test")...)
	if rec := e.lastRecord(); r.ExitCode != wire.ExitGatewayError || len(r.Stdout) != 0 || rec.Status != execlog.StatusNotRun || !strings.Contains(messages(r), "tg admin connection update") {
		t.Errorf("a bad stored setting: %s; record %s", brief(r), rec.Status)
	}

	// The help names the flag and where it comes from.
	help := string(e.callAs(nil, wire.PathHelp, wire.ExecRequest{Args: []string{"sqlcmd", "query"}, Env: "uat"}).Stdout)
	if !strings.Contains(help, "Added by the gateway from the connection's settings (never give them): --encrypt-connection (the connection's encrypt setting)") {
		t.Errorf("help:\n%s", help)
	}
}
