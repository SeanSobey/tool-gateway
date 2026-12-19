package core

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Tests of the SQL packs (decisions D97 to D101): copies of the
// sqlcmd and psql packs run by the fake backend, with their logins from a
// memory credential store. No real backend, database or network is used;
// hosts, databases and secrets are invented.

const (
	sqlUser = "lab-reader"
	sqlPass = "sql-pass-3f9e2a71"
	pgUser  = "lab_reader"
	pgPass  = "pg-pass-c41d07b8"
)

// sqlcmdCopy makes the fake the sqlcmd executable and lets it report a
// version the grammar takes.
func sqlcmdCopy() [][2]string {
	return [][2]string{
		{"windows: sqlcmd.exe", "windows: " + fakebackend.Name + ".exe"},
		{"linux: sqlcmd\n", "linux: " + fakebackend.Name + "\n"},
		{"'Version:?\\s+v?(", "'" + fakebackend.Name + " ("},
		{"    NO_COLOR: \"1\"", "    NO_COLOR: \"1\"\n    FAKEBK_VERSION: \"1.11.0\""},
	}
}

// psqlCopy does the same for psql, whose version has two parts.
func psqlCopy() [][2]string {
	return [][2]string{
		{"windows: psql.exe", "windows: " + fakebackend.Name + ".exe"},
		{"linux: psql\n", "linux: " + fakebackend.Name + "\n"},
		{"'psql \\(PostgreSQL\\) (", "'" + fakebackend.Name + " ("},
		{"    PGPORT: \"5432\"\n", "    PGPORT: \"5432\"\n    FAKEBK_VERSION: \"17.12\"\n"},
	}
}

// newSQLPacksEnv starts a core with the fake pack and copies of the sqlcmd
// and psql packs.
func newSQLPacksEnv(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()
	packs := filepath.Join(dir, "packs")
	if err := fakebackend.WritePack(packs, fakebackend.PackOptions{}); err != nil {
		t.Fatal(err)
	}
	copyRepoPack(t, packs, "sqlcmd", sqlcmdCopy())
	copyRepoPack(t, packs, "psql", psqlCopy())
	if err := fakebackend.WriteConfig(dir, packs); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, dir: dir, packs: packs}
	e.start(nil)
	e.tenant = e.core.LocalPerson().DefaultTenantID
	for _, id := range []string{"sqlcmd", "psql"} {
		if ps := e.core.byID[id]; ps == nil || ps.view().exeErr != nil || e.hostVersion(id) == "" {
			t.Fatalf("the %s copy did not load: %+v\n%s", id, ps, e.logs.String())
		}
	}
	return e
}

// TestSQLPacksOnTheFake: each pack's query reaches the backend as a list
// that starts with the flags the gateway adds and holds no command word,
// with the server from the connection, the login from its credential
// reference and the pack's settings, and nothing from the core's own
// environment; psql's two-part version is read and verified; a server that
// is not the connection's, or a backend's own command in the query, never
// runs.
func TestSQLPacksOnTheFake(t *testing.T) {
	// Variables of the core's own environment that would choose a
	// database, a startup file or a password file never reach a backend.
	for k, v := range map[string]string{"PGDATABASE": "other", "PSQLRC": "x.psqlrc", "PGPASSFILE": "x.pgpass", "SQLCMDINI": "x.sql", "SQLCMDDBNAME": "other"} {
		t.Setenv(k, v)
	}
	e := newSQLPacksEnv(t)
	for id, v := range map[string]string{"sqlcmd": "1.11.0", "psql": "17.12"} {
		if pv := e.core.byID[id].view(); pv.version != v || !pv.verified {
			t.Errorf("%s: version %q, verified %t", id, pv.version, pv.verified)
		}
	}
	uat := e.envID(e.tenant, "uat")
	e.mcpConnection(e.tenant, "sqlcmd", "sql1.example.test", uat, e.storeRef(map[string]string{"SQLCMDUSER": sqlUser, "SQLCMDPASSWORD": sqlPass}))
	e.mcpConnection(e.tenant, "psql", "pg1.example.test", uat, e.storeRef(map[string]string{"PGUSER": pgUser, "PGPASSWORD": pgPass}))
	e.enableMCP(e.tenant, "sqlcmd")
	e.enableMCP(e.tenant, "psql")
	e.whitelistIn(e.tenant, "sqlcmd", "server", "sql1.example.test", uat)
	e.whitelistIn(e.tenant, "sqlcmd", "server", "sql4.example.test", uat)
	e.whitelistIn(e.tenant, "psql", "server", "pg1.example.test", uat)

	echo := echoOf(t, e.run("uat", "sqlcmd", "-S", "sql1.example.test", "-d", "AppDb", "-Q", "SELECT TOP 5 * FROM dbo.T"))
	want := "--disable-variable-substitution|--application-intent|ReadOnly|--server|sql1.example.test|--database-name|AppDb|--query|SELECT TOP 5 * FROM dbo.T"
	if strings.Join(echo.Args, "|") != want || len(echo.Lead) != 0 {
		t.Errorf("sqlcmd args %q, lead %q", echo.Args, echo.Lead)
	}
	if echo.Env["SQLCMDSERVER"] != "sql1.example.test" || echo.Env["SQLCMDUSER"] != sqlUser || echo.Env["SQLCMDPASSWORD"] != sqlPass {
		t.Errorf("sqlcmd: server %q; the login reached it: %t", echo.Env["SQLCMDSERVER"], echo.Env["SQLCMDPASSWORD"] == sqlPass)
	}
	rec := e.lastRecord()
	if rec.CommandPath != "query" || rec.Target != "sql1.example.test" || rec.SecondaryTarget != "AppDb" || rec.Status != execlog.StatusOK ||
		strings.Join(rec.Arguments, "|") != want {
		t.Errorf("sqlcmd record: %s %s %s %s %q", rec.CommandPath, rec.Target, rec.SecondaryTarget, rec.Status, rec.Arguments)
	}

	echo = echoOf(t, e.run("uat", "psql", "-h", "pg1.example.test", "-d", "appdb", "-c", "SELECT 1", "--csv"))
	want = "--no-psqlrc|--no-password|--host|pg1.example.test|--dbname|appdb|--command|SELECT 1|--csv"
	if strings.Join(echo.Args, "|") != want || len(echo.Lead) != 0 {
		t.Errorf("psql args %q, lead %q", echo.Args, echo.Lead)
	}
	for k, v := range map[string]string{"PGHOST": "pg1.example.test", "PGPORT": "5432", "PGSSLMODE": "disable", "PGGSSENCMODE": "disable",
		"PGCONNECT_TIMEOUT": "15", "PGUSER": pgUser} {
		if echo.Env[k] != v {
			t.Errorf("psql: %s is %q, want %q", k, echo.Env[k], v)
		}
	}
	if echo.Env["PGPASSWORD"] != pgPass {
		t.Error("psql: the password did not reach it")
	}
	for _, k := range []string{"PGDATABASE", "PSQLRC", "PGPASSFILE", "SQLCMDINI", "SQLCMDDBNAME", "SQLCMDUSER", "PATH"} {
		if _, ok := echo.Env[k]; ok {
			t.Errorf("%s reached psql", k)
		}
	}

	// A whitelisted server that is not the connection's host is denied
	// after the whitelist (connection.host.target); one off the whitelist
	// by the whitelist. Nothing runs.
	for _, c := range []struct{ server, source string }{{"sql4.example.test", execlog.SourceGateway}, {"other.example.test", execlog.SourceWhitelist}} {
		r := e.run("uat", "sqlcmd", "-S", c.server, "-d", "AppDb", "-Q", "SELECT 1")
		if rec := e.lastRecord(); r.ExitCode != wire.ExitDenied || len(r.Stdout) != 0 || rec.Status != execlog.StatusNotRun || rec.DecisionSource != c.source {
			t.Errorf("server %s: %s; record %s %s %q", c.server, brief(r), rec.Status, rec.DecisionSource, rec.DecisionReason)
		}
	}
	// A backend's own command in the query, an added flag, a word: refused
	// by the grammar, before anything runs.
	for _, args := range [][]string{
		{"sqlcmd", "-S", "sql1.example.test", "-d", "AppDb", "-Q", ":!! calc"},
		{"sqlcmd", "-S", "sql1.example.test", "-d", "AppDb", "-Q", "  EXIT"},
		{"sqlcmd", "-S", "sql1.example.test", "-d", "AppDb", "-Q", "SELECT 1", "-K", "ReadWrite"},
		{"sqlcmd", "query", "-S", "sql1.example.test", "-d", "AppDb", "-Q", "SELECT 1"},
		{"psql", "-h", "pg1.example.test", "-d", "appdb", "-c", "\\! calc"},
		{"psql", "-h", "pg1.example.test", "-d", "appdb", "-c", "SELECT 1", "-W"},
		{"psql", "-h", "pg1.example.test", "-d", "host=other.example.test", "-c", "SELECT 1"},
	} {
		r := e.run("uat", args...)
		if rec := e.lastRecord(); r.ExitCode != wire.ExitRefused || len(r.Stdout) != 0 || rec.Status != execlog.StatusNotRun {
			t.Errorf("%q: %s; record %s", args, brief(r), rec.Status)
		}
	}

	// The help says how the command is typed and what the gateway adds.
	help := e.callAs(nil, wire.PathHelp, wire.ExecRequest{Args: []string{"sqlcmd", "query"}, Env: "uat"})
	text := string(help.Stdout)
	for _, w := range []string{"Usage: tg sqlcmd [flags]", "Typed with no command word; policy and the log name it sqlcmd query",
		"Added by the gateway to every run (never give them): --disable-variable-substitution, --application-intent ReadOnly",
		`may not start with ":", "!", the word ED, EXIT, QUIT, RESET, ON`} {
		if !strings.Contains(text, w) {
			t.Errorf("help lacks %q:\n%s\n%v", w, text, help.Messages)
		}
	}
	if strings.Contains(text, "-K") || strings.Contains(text, "--password") {
		t.Errorf("help lists a flag the caller may not give:\n%s", text)
	}
	list := string(e.callAs(nil, wire.PathHelp, wire.ExecRequest{Args: []string{"psql"}, Env: "uat"}).Stdout)
	if !strings.Contains(list, "typed with no command word: tg psql <flags>") {
		t.Errorf("the command list:\n%s", list)
	}

	// The login appears in no record or log.
	var all []string
	for _, rec := range e.records() {
		all = append(all, strings.Join(rec.Arguments, " "), rec.DecisionReason, rec.Error)
	}
	all = append(all, e.logs.String())
	for _, s := range all {
		if strings.Contains(s, sqlPass) || strings.Contains(s, pgPass) {
			t.Error("a record or the log holds a password") // the text itself is not printed
		}
	}
}

// TestSQLCommandHash: the catalog hash of a command covers the flags the
// gateway adds, the flags-only mark and a free-form value's refused starts,
// so changing any of them sends the command back to review; the stored
// schema shows the refused starts.
func TestSQLCommandHash(t *testing.T) {
	t.Parallel()
	p, err := pack.Load(filepath.Join("..", "..", "packs", "sqlcmd"))
	if err != nil {
		t.Fatal(err)
	}
	g, err := p.Grammar()
	if err != nil {
		t.Fatal(err)
	}
	cmd := g.FindCommand("query")
	base := commandRow(cmd)
	if !strings.Contains(string(base.Schema), `"refused_start":{"prefixes":[":","!"],"words":["ED","EXIT","QUIT","RESET","ON"]}`) {
		t.Errorf("stored schema %s", base.Schema)
	}
	c := *cmd
	c.AddedFlags = c.AddedFlags[:1]
	if commandRow(&c).SchemaHash == base.SchemaHash {
		t.Error("dropping an added flag kept the hash")
	}
	c = *cmd
	c.FlagsOnly = false
	if commandRow(&c).SchemaHash == base.SchemaHash {
		t.Error("the flags-only mark is not in the hash")
	}
	query := cmd.FlagByLong("--query")
	saved := query.RefusedStart
	query.RefusedStart = nil
	changed := commandRow(cmd).SchemaHash
	query.RefusedStart = saved
	if changed == base.SchemaHash {
		t.Error("the refused starts are not in the hash")
	}
}
