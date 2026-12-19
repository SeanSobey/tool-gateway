package core

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"io/fs"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/client"
	"github.com/SeanSobey/tool-gateway/internal/credential"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Tests of docker mode (mode 2). The core listens with TLS only on
// 127.0.0.1:0 here (the container's listener), its client trusts only the
// certificate it wrote into its client folder, and every connection runs on
// a credential the developer supplied, in a config folder of its own. No
// real backend, Docker or network is used.

// Invented secrets of docker-mode tests.
const (
	dockerTokenA = "glpat-" + "docker-a-5e1f0c7d"
	dockerTokenB = "glpat-" + "docker-b-93ab61e4"
)

// dockerPolicy allows the fake pack's echo and files on a/b.
const dockerPolicy = `schema: tg-policy/v0
allow:
  - name: fake-docker
    pack: fake
    commands: ["echo", "files"]
    targets:
      repository: ["a/b"]
`

type dockerOptions struct {
	pack fakebackend.PackOptions
	// m365 adds a copy of the repository's m365 pack, run by the fake.
	m365 bool
	// owner starts the core without a test person: it finds its own, the
	// owner docker.owner names.
	owner bool
	// extra is added to config.yaml.
	extra string
	// tools, when set, serves the tool store's archives, and lock is the
	// lock file config.yaml names.
	tools *archiveServer
	lock  []lockEntry
}

// newDockerEnv starts a core in docker mode on the fake pack, with the
// dockerPolicy imported into alex's tenant and an env file folder allowed.
func newDockerEnv(t *testing.T, o dockerOptions) *env {
	t.Helper()
	dir := t.TempDir()
	packs := filepath.Join(dir, "packs")
	if err := fakebackend.WritePack(packs, o.pack); err != nil {
		t.Fatal(err)
	}
	if o.m365 {
		installNode(t)
		copyRepoPack(t, packs, "m365", m365Copy())
	}
	envDir := filepath.Join(dir, "envfiles")
	if err := os.MkdirAll(envDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := fmt.Sprintf("mode: docker\ndocker:\n  owner: Alex Tester\n  listen: 127.0.0.1:0\n  names: [localhost, 127.0.0.1]\n  client_dir: %q\ncredentials:\n  env_file_dirs: [%q]",
		filepath.ToSlash(filepath.Join(dir, "client")), filepath.ToSlash(envDir))
	if o.extra != "" {
		cfg += "\n" + o.extra
	}
	if o.tools != nil {
		lockFile(t, filepath.Join(dir, "tools.lock.yaml"), o.tools, o.lock...)
		cfg += "\ntools:\n  lock_file: tools.lock.yaml"
	}
	if err := fakebackend.WriteConfig(dir, packs, cfg); err != nil {
		t.Fatal(err)
	}
	if err := fakebackend.WritePolicy(dir, dockerPolicy); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, dir: dir, packs: packs, envDir: envDir, noUser: o.owner}
	if o.tools != nil {
		e.toolsClient = o.tools.Client()
	}
	e.start(nil)
	if !e.core.Docker() {
		t.Fatal("the core is not in docker mode")
	}
	e.tenant = e.core.LocalPerson().DefaultTenantID
	return e
}

// volumeRef adds a volume_store reference supplying vars to a tenant
// through the admin API, sets each value given, and returns its id.
func (e *env) volumeRef(tenantID string, vals map[string]string, vars ...string) string {
	e.t.Helper()
	tp := "/tenants/" + tenantID
	var ref struct{ ID, Locator string }
	_ = json.Unmarshal(e.apiOK(alex, 201, "POST", tp+"/credentials", map[string]any{"provider": "volume_store", "variables": vars,
		"reason": reason("a volume reference")}), &ref)
	for k, v := range vals {
		e.apiOK(alex, 200, "PUT", tp+"/credentials/"+ref.ID+"/secrets/"+k, map[string]string{"value": v, "reason": reason("set " + k)})
	}
	return ref.ID
}

// envFileRef writes an env file into the allowed folder and adds an
// env_file reference to it, supplying vars.
func (e *env) envFileRef(tenantID, name, content string, vars ...string) string {
	e.t.Helper()
	file := filepath.Join(e.envDir, name)
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		e.t.Fatal(err)
	}
	var ref struct{ ID string }
	_ = json.Unmarshal(e.apiOK(alex, 201, "POST", "/tenants/"+tenantID+"/credentials", map[string]any{"provider": "env_file", "file": file,
		"variables": vars, "reason": reason("an env file reference")}), &ref)
	return ref.ID
}

// apiConnection adds a fake connection through the admin API.
func (e *env) apiConnection(tenantID, name, credID string) string {
	e.t.Helper()
	var conn struct{ ID string }
	_ = json.Unmarshal(e.apiOK(alex, 201, "POST", "/tenants/"+tenantID+"/connections", map[string]any{"pack_id": "fake", "name": name,
		"upstream_url": fakebackend.Host, "credential_ref_id": credID, "reason": reason("a connection")}), &conn)
	return conn.ID
}

// homeVar is the variable of the runner's base list that names the home
// folder on this platform.
func homeVar() string {
	if runtime.GOOS == "windows" {
		return "USERPROFILE"
	}
	return "HOME"
}

// dockerTwoConnections sets up two connections of the fake pack in two
// tenants: alex's on a volume_store reference, blair's on an env_file
// reference, and runs echo on each.
func dockerTwoConnections(t *testing.T, e *env) (connA, connB string, echoA, echoB fakebackend.Echo) {
	t.Helper()
	_, bt := e.addPerson(blair)
	e.enableMCP(bt, "fake")
	e.whitelistIn(bt, "fake", "repository", "a/b", "")
	connA = e.apiConnection(e.tenant, "gitlab-a", e.volumeRef(e.tenant, map[string]string{"FAKE_TOKEN": dockerTokenA}, "FAKE_TOKEN"))
	connB = e.apiConnection(bt, "gitlab-b", e.envFileRef(bt, "b.env", "# blair's token\nFAKE_TOKEN='"+dockerTokenB+"'\n", "FAKE_TOKEN"))
	ra := e.exec("fake", "echo", "--repo", "a/b")
	rb := e.callAs(blair, wire.PathExec, wire.ExecRequest{Args: []string{"fake", "echo", "--repo", "a/b"}})
	if ra.ExitCode != 0 || rb.ExitCode != 0 {
		t.Fatalf("alex: %s\nblair: %s\n%s", brief(ra), brief(rb), e.logs.String())
	}
	return connA, connB, echoOf(t, ra), echoOf(t, rb)
}

// TestDockerConnectionsAreIsolated: in docker mode each connection's
// backend gets its own config folder (the pack's isolated config variable
// and the home folder, <state>/connections/<id>/home, created on first
// use) and its own credential in the isolated secret variable; two
// connections of one pack share neither.
func TestDockerConnectionsAreIsolated(t *testing.T) {
	t.Parallel()
	e := newDockerEnv(t, dockerOptions{})
	connA, connB, ea, eb := dockerTwoConnections(t, e)
	homeA := filepath.Join(e.dir, ConnectionsDir, connA, "home")
	homeB := filepath.Join(e.dir, ConnectionsDir, connB, "home")
	if ea.Env["FAKE_CONFIG_DIR"] != homeA || ea.Env[homeVar()] != homeA {
		t.Errorf("alex's connection ran with config %q and home %q, want %q", ea.Env["FAKE_CONFIG_DIR"], ea.Env[homeVar()], homeA)
	}
	if eb.Env["FAKE_CONFIG_DIR"] != homeB || eb.Env[homeVar()] != homeB {
		t.Errorf("blair's connection ran with config %q and home %q, want %q", eb.Env["FAKE_CONFIG_DIR"], eb.Env[homeVar()], homeB)
	}
	for _, h := range []string{homeA, homeB} {
		if st, err := os.Stat(h); err != nil || !st.IsDir() {
			t.Errorf("%s was not created: %v", h, err)
		} else if runtime.GOOS != "windows" && st.Mode().Perm() != 0o700 {
			t.Errorf("%s has mode %v", h, st.Mode().Perm())
		}
	}
	if ea.Env["FAKE_TOKEN"] != dockerTokenA || eb.Env["FAKE_TOKEN"] != dockerTokenB {
		t.Error("a connection did not get its own token")
	}
	for k, v := range ea.Env {
		if strings.Contains(v, dockerTokenB) || strings.Contains(v, homeB) {
			t.Errorf("alex's backend saw blair's %s", k)
		}
	}
	for k, v := range eb.Env {
		if strings.Contains(v, dockerTokenA) || strings.Contains(v, homeA) {
			t.Errorf("blair's backend saw alex's %s", k)
		}
	}
	// The connection's host comes from the connection, as in local mode.
	if ea.Env[fakebackend.HostEnv] != fakebackend.Host {
		t.Errorf("host %q", ea.Env[fakebackend.HostEnv])
	}
	// A reference serves one connection, in docker mode as before.
	var refs struct {
		Items []struct{ ID, Provider string }
	}
	_ = json.Unmarshal(e.apiOK(alex, 200, "GET", "/tenants/"+e.tenant+"/credentials", nil), &refs)
	for _, r := range refs.Items {
		if r.Provider == storage.ProviderVolumeStore {
			e.apiCode(alex, 409, "credential_shared", "POST", "/tenants/"+e.tenant+"/connections", map[string]any{"pack_id": "fake", "name": "again",
				"upstream_url": fakebackend.Host, "credential_ref_id": r.ID, "reason": reason("share it")})
		}
	}
}

// TestDockerSecretsAppearNowhere: a volume_store secret lives only in its
// file under secrets/ (0600), and neither it nor an env file's secret
// appears in an API answer, the core's log, an execution row, an audit
// event or the database file.
func TestDockerSecretsAppearNowhere(t *testing.T) {
	t.Parallel()
	e := newDockerEnv(t, dockerOptions{})
	_, _, _, _ = dockerTwoConnections(t, e)
	// A refused and a denied command are logged too.
	e.exec("fake", "echo", "--repo", "x/y")
	e.exec("fake", "echo", "--repo", "a/b", "--nope")

	var refs struct {
		Items []struct{ ID, Provider string }
	}
	tp := "/tenants/" + e.tenant
	_ = json.Unmarshal(e.apiOK(alex, 200, "GET", tp+"/credentials", nil), &refs)
	found := false
	for _, r := range refs.Items {
		if r.Provider != storage.ProviderVolumeStore {
			continue
		}
		file := filepath.Join(e.dir, credential.SecretsDir, r.ID, "FAKE_TOKEN")
		data, err := os.ReadFile(file)
		if err != nil || string(data) != dockerTokenA {
			t.Errorf("the volume store's file for %s: %v", r.ID, err)
		}
		if st, err := os.Stat(file); err == nil && runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
			t.Errorf("the secret's file has mode %v", st.Mode().Perm())
		}
		found = true
	}
	if !found {
		t.Fatal("no volume_store reference")
	}
	var answers []string
	for _, p := range []string{tp + "/credentials", tp + "/connections", tp + "/integrations?limit=200", tp + "/executions?limit=200",
		tp + "/audit-events?limit=200", "/audit-events?limit=200", tp + "/dashboard"} {
		answers = append(answers, string(e.apiOK(alex, 200, "GET", p, nil)))
	}
	for _, tid := range []string{e.tenant} {
		for _, rec := range e.recordsOf(tid) {
			data, _ := json.Marshal(rec)
			answers = append(answers, string(data))
		}
	}
	answers = append(answers, e.logs.String())
	e.stopCore() // the database and its log are complete once the core has closed
	for _, name := range []string{"tg.db", "tg.db-wal"} {
		if data, err := os.ReadFile(filepath.Join(e.dir, name)); err == nil {
			answers = append(answers, string(data))
		}
	}
	// The client folder holds the token and the certificate, never a key
	// or a backend secret.
	cd := filepath.Join(e.dir, "client")
	entries, _ := os.ReadDir(cd)
	for _, en := range entries {
		data, _ := os.ReadFile(filepath.Join(cd, en.Name()))
		answers = append(answers, string(data))
		if strings.Contains(string(data), "PRIVATE KEY") {
			t.Errorf("the client folder holds a private key in %s", en.Name())
		}
	}
	for i, a := range answers {
		for _, s := range []string{dockerTokenA, dockerTokenB} {
			if strings.Contains(a, s) {
				t.Errorf("answer %d holds a backend secret", i) // the text itself is not printed
			}
		}
	}
}

// tlsAPI is agentmcp.API over a docker-mode core's TLS client with one
// token, mapping refusals as internal/client does (coreAPI's, for TLS).
type tlsAPI struct {
	base, tok string
	hc        *http.Client
}

func (a tlsAPI) API(method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		data, _ := json.Marshal(body)
		rd = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, a.base+admin.Base+path, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+a.tok)
	resp, err := a.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		var eb struct {
			Error struct{ Code, Message string } `json:"error"`
		}
		_ = json.Unmarshal(data, &eb)
		if resp.StatusCode == http.StatusUnauthorized {
			return &client.ScopeRefused{Message: eb.Error.Message, Status: resp.StatusCode, Code: eb.Error.Code}
		}
		return &client.APIError{Status: resp.StatusCode, Code: eb.Error.Code, Message: eb.Error.Message}
	}
	return json.Unmarshal(data, out)
}

// TestDockerTokensAppearNowhere (threats A13 and A14):
// a docker-mode core is driven through the core token's session route, a
// sign-in code and its exchange (used once, then replayed), an admin-UI
// session, an agent session, a scope and a child scope, agent runs that
// succeed, fail, are denied and are refused (some carrying a token as an
// argument value or in the backend's standard error), a revoked scope's
// run, a wrong token, help, and tg mcp's tools under the scope. Afterwards
// no token, code or the random part of one is in the core's log, tg mcp's
// output, any text column of any table of the database (audit events and
// execution rows included), or any file under the state folder but the
// volume store's secrets/ and the client folder's own core.token.
func TestDockerTokensAppearNowhere(t *testing.T) {
	t.Parallel()
	e := newDockerEnv(t, dockerOptions{})
	e.apiConnection(e.tenant, "gitlab", e.volumeRef(e.tenant, map[string]string{"FAKE_TOKEN": dockerTokenA}, "FAKE_TOKEN"))
	coreTok := e.core.Token()

	// The admin UI's way in: a sign-in code for the core's token, its
	// exchange, the replay of the used code, and the session it gave.
	status, code := e.signInCode("Bearer "+coreTok, alex)
	if status != http.StatusOK {
		t.Fatalf("sign-in code: %d", status)
	}
	status, ecode, res := e.exchange(code, nil)
	if status != http.StatusOK || res == nil {
		t.Fatalf("exchange: %d %s", status, ecode)
	}
	uiTok := res.Token
	if status, ecode, _ := e.exchange(code, nil); status != http.StatusUnauthorized || ecode != "invalid_code" {
		t.Errorf("the used code again: %d %s", status, ecode)
	}
	if status, _ := e.meWith(uiTok); status != http.StatusOK {
		t.Errorf("the UI session: %d", status)
	}
	// A second code, never exchanged.
	_, unused := e.signInCode("Bearer "+coreTok, alex)

	// An agent's session, a scope and its child, and their runs.
	sessTok := e.sessionToken(alex)
	scope := e.newScope(sessTok, e.tenant, scopeBody([]string{"fake echo"}, []string{"fake repository a/b"}, "reason", "a subagent's scope"))
	child := e.newScope(scope.Token, e.tenant, scopeBody([]string{"fake echo"}, []string{"fake repository a/b"}))
	toks := map[string]string{"core token": coreTok, "sign-in code": code, "unused sign-in code": unused, "UI session": uiTok,
		"agent session": sessTok, "scope": scope.Token, "child scope": child.Token}
	for name, tok := range toks {
		if len(tok) < 64 {
			t.Fatalf("%s is %d characters", name, len(tok))
		}
	}
	for _, c := range []struct {
		tok  string
		args []string
		want int
	}{
		{sessTok, []string{"fake", "echo", "--repo", "a/b"}, 0},
		{scope.Token, []string{"fake", "echo", "--repo", "a/b"}, 0},
		{child.Token, []string{"fake", "echo", "--repo", "a/b"}, 0},
		{sessTok, []string{"fake", "echo", "--repo", "a/b", "--stderr", scope.Token, "--code", "3"}, 3},
		{scope.Token, []string{"fake", "echo", "--repo", "a/b", "--stderr", "token " + sessTok}, 0},
		{child.Token, []string{"fake", "echo", "--repo", "x/y"}, wire.ExitDenied},
		{sessTok, []string{"fake", "echo", "--repo", "a/b", "--nope", child.Token}, wire.ExitRefused},
		{sessTok, []string{"fake", "echo", "--repo", uiTok}, wire.ExitRefused},
		{scope.Token, []string{"fake", "echo", "--repo", "a/b", "--stderr=" + coreTok}, 0},
	} {
		if r := e.execAs(c.tok, c.args...); r.ExitCode != c.want {
			t.Errorf("%d args: exit %d, want %d: %v", len(c.args), r.ExitCode, c.want, r.Messages)
		}
	}
	if r := e.call(wire.PathHelp, []string{"fake"}, nil); r.ExitCode != 0 {
		t.Errorf("help: %s", brief(r))
	}

	// tg mcp under the child scope, with each of its tools.
	c := startMCP(t, tlsAPI{base: e.base, tok: child.Token, hc: e.hc})
	c.call("tools/list", map[string]any{})
	for _, tool := range []struct {
		name string
		args map[string]any
	}{
		{"whoami", map[string]any{}}, {"catalog_search", map[string]any{}}, {"catalog_describe", map[string]any{"pack": "fake", "command": "echo"}},
		{"simulate", map[string]any{"args": []string{"fake", "echo", "--repo", "a/b"}}}, {"history", map[string]any{}},
		{"policy_show", map[string]any{"pack": "fake"}}, {"whitelist_show", map[string]any{}}, {"scope_show", map[string]any{}},
	} {
		c.tool(tool.name, tool.args)
	}

	// A revoked scope, and a token the core never issued.
	e.apiOK(alex, 200, "POST", "/tenants/"+e.tenant+"/scopes/"+child.Scope.ID+"/revoke", map[string]string{"reason": reason("the subagent is done")})
	if r := e.execAs(child.Token, "fake", "echo", "--repo", "a/b"); r.ExitCode != wire.ExitDenied {
		t.Errorf("a revoked scope's run: exit %d", r.ExitCode)
	}
	c.tool("whoami", map[string]any{})
	if status, _ := e.as("tg_sess_"+strings.Repeat("7", 64), wire.PathExec, wire.ExecRequest{Args: []string{"fake", "echo", "--repo", "a/b"}}); status != http.StatusUnauthorized {
		t.Errorf("an unknown session token: %d", status)
	}

	texts := map[string]string{"the core log": e.logs.String(), "tg mcp's output": c.seen.String()}
	e.stopCore()

	// Every text column of every table.
	db, err := sql.Open("sqlite", filepath.Join(e.dir, "tg.db")+"?_pragma=query_only(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tables := map[string]int{}
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'table'`)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		names = append(names, n)
	}
	rows.Close()
	for _, table := range names {
		cols, err := db.Query(`SELECT name FROM pragma_table_info(?)`, table)
		if err != nil {
			t.Fatal(err)
		}
		var exprs []string
		for cols.Next() {
			var col string
			if err := cols.Scan(&col); err != nil {
				t.Fatal(err)
			}
			exprs = append(exprs, `COALESCE(CAST("`+strings.ReplaceAll(col, `"`, `""`)+`" AS TEXT), '')`)
		}
		cols.Close()
		if len(exprs) == 0 {
			continue
		}
		rs, err := db.Query(`SELECT ` + strings.Join(exprs, ` || char(31) || `) + ` FROM "` + strings.ReplaceAll(table, `"`, `""`) + `"`)
		if err != nil {
			t.Fatalf("reading table %s: %v", table, err)
		}
		var b strings.Builder
		for rs.Next() {
			var row string
			if err := rs.Scan(&row); err != nil {
				t.Fatal(err)
			}
			b.WriteString(row + "\n")
			tables[table]++
		}
		rs.Close()
		texts["table "+table] = b.String()
	}
	if tables["audit_event"] == 0 || tables["execution"] == 0 || tables["session"] == 0 || tables["scope"] == 0 {
		t.Errorf("rows read per table: %v; the audit, execution, session and scope tables must have some", tables)
	}

	// Every file under the state folder but the secrets and the client's
	// own copy of the core's token (the database files included, as bytes).
	tokenFile := filepath.Join(ClientDir(e.core.cfg, e.dir), wire.ClientTokenFile)
	secretsDir := filepath.Join(e.dir, credential.SecretsDir)
	files := 0
	_ = filepath.WalkDir(e.dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path == secretsDir {
				return filepath.SkipDir
			}
			return nil
		}
		if path == tokenFile {
			return nil
		}
		if data, err := os.ReadFile(path); err == nil {
			texts[path] = string(data)
			files++
		}
		return nil
	})
	if data, err := os.ReadFile(tokenFile); err != nil || strings.TrimSpace(string(data)) != coreTok {
		t.Errorf("the client folder's core.token does not hold the core's token: %v", err)
	}
	for where, text := range texts {
		for name, tok := range toks {
			if strings.Contains(text, tok) || strings.Contains(text, tok[len(tok)-64:]) {
				t.Errorf("%s holds the %s or its random part", where, name) // the text itself is not printed
			}
		}
	}
	t.Logf("searched %d tables and %d files", len(tables), files)
}

// TestDockerMissingCredential: a credential that is missing refuses the run
// (exit 123) and names the variable, never a value: a volume_store
// reference whose secret was never set, and an env file that does not give
// the variable.
func TestDockerMissingCredential(t *testing.T) {
	t.Parallel()
	e := newDockerEnv(t, dockerOptions{})
	ref := e.volumeRef(e.tenant, nil, "FAKE_TOKEN")
	e.apiConnection(e.tenant, "gitlab", ref)
	r := e.exec("fake", "echo", "--repo", "a/b")
	if r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "holds no secret for FAKE_TOKEN") ||
		!strings.Contains(messages(r), "tg admin credential set") || len(r.Stdout) != 0 {
		t.Errorf("no secret set: %s", brief(r))
	}
	// An env file that gives another variable, not this one.
	_, bt := e.addPerson(blair)
	e.enableMCP(bt, "fake")
	e.whitelistIn(bt, "fake", "repository", "a/b", "")
	file := e.envFileRef(bt, "b.env", "FAKE_TOKEN="+dockerTokenB+"\n", "FAKE_TOKEN")
	e.apiConnection(bt, "gitlab-b", file)
	if err := os.WriteFile(filepath.Join(e.envDir, "b.env"), []byte("OTHER_TOKEN="+dockerTokenB+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r = e.callAs(blair, wire.PathExec, wire.ExecRequest{Args: []string{"fake", "echo", "--repo", "a/b"}})
	if r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "FAKE_TOKEN") || strings.Contains(messages(r), dockerTokenB) || len(r.Stdout) != 0 {
		t.Errorf("an env file without the variable: %s", brief(r))
	}
}

// TestDockerRefusals: in docker mode the host provider and os_store are
// refused when a reference or connection is written and at run time, with
// a message naming mode 2's ways; a pack a container cannot run (m365) is
// refused likewise; a command that reads the caller's working folder is
// refused with a message saying why; a local core refuses volume_store.
func TestDockerRefusals(t *testing.T) {
	t.Parallel()
	e := newDockerEnv(t, dockerOptions{pack: fakebackend.PackOptions{LocalFiles: true}, m365: true})
	tp := "/tenants/" + e.tenant
	e.apiCode(alex, 422, "invalid_provider", "POST", tp+"/credentials", map[string]any{"provider": "os_store", "variables": []string{"FAKE_TOKEN"},
		"reason": reason("the Windows store")})
	e.apiCode(alex, 422, "credential_required", "POST", tp+"/connections", map[string]any{"pack_id": "fake", "name": "bare",
		"upstream_url": fakebackend.Host, "reason": reason("no reference")})
	host := e.credRef(e.tenant, storage.ProviderHost, "host")
	e.apiCode(alex, 422, "credential_not_applicable", "POST", tp+"/connections", map[string]any{"pack_id": "fake", "name": "host",
		"upstream_url": fakebackend.Host, "credential_ref_id": host, "reason": reason("the host provider")})
	osref := e.credRef(e.tenant, storage.ProviderOSStore, "", "FAKE_TOKEN")
	e.apiCode(alex, 422, "credential_not_applicable", "POST", tp+"/connections", map[string]any{"pack_id": "fake", "name": "os",
		"upstream_url": fakebackend.Host, "credential_ref_id": osref, "reason": reason("the os store")})
	wrong := e.volumeRef(e.tenant, nil, "OTHER_TOKEN")
	e.apiCode(alex, 422, "credential_not_applicable", "POST", tp+"/connections", map[string]any{"pack_id": "fake", "name": "other",
		"upstream_url": fakebackend.Host, "credential_ref_id": wrong, "reason": reason("another variable")})
	e.apiCode(alex, 409, "provider_not_available", "PUT", tp+"/credentials/"+osref+"/secrets/FAKE_TOKEN", map[string]string{"value": "x-secret-1",
		"reason": reason("set it")})
	m365ref := e.volumeRef(e.tenant, nil, "HOME_TOKEN")
	e.apiCode(alex, 422, "not_in_container", "POST", tp+"/connections", map[string]any{"pack_id": "m365", "name": "teams",
		"upstream_url": "graph.example.test", "credential_ref_id": m365ref, "reason": reason("teams")})

	// At run time: a connection that bypassed the API on the host
	// provider, then on os_store, is refused before anything runs.
	conn := e.addConnection(e.tenant, fakebackend.Host, "")
	r := e.exec("fake", "echo", "--repo", "a/b")
	if r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "volume_store") || !strings.Contains(messages(r), "env_file") || len(r.Stdout) != 0 {
		t.Errorf("a host connection at run time: %s", brief(r))
	}
	e.write(func(tx storage.Tx) error {
		conn.CredentialRefID = osref
		return tx.Tenant(e.tenant).UpdateConnection(conn)
	})
	if r := e.exec("fake", "echo", "--repo", "a/b"); r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "os_store") || len(r.Stdout) != 0 {
		t.Errorf("an os_store connection at run time: %s", brief(r))
	}
	// The working folder: refused with the reason, before the backend.
	good := e.volumeRef(e.tenant, map[string]string{"FAKE_TOKEN": dockerTokenA}, "FAKE_TOKEN")
	e.write(func(tx storage.Tx) error {
		conn.CredentialRefID = good
		return tx.Tenant(e.tenant).UpdateConnection(conn)
	})
	if r := e.exec("fake", "echo", "--repo", "a/b"); r.ExitCode != 0 {
		t.Fatalf("echo: %s", brief(r))
	}
	r = e.exec("fake", "files", "--repo", "a/b")
	if r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "reads files in your working folder") || len(r.Stdout) != 0 {
		t.Errorf("a command that needs the working folder: %s", brief(r))
	}
	// m365 at run time, on a connection that bypassed the API.
	e.mcpConnection(e.tenant, "m365", "graph.example.test", "", m365ref)
	e.enableMCP(e.tenant, "m365")
	e.whitelistIn(e.tenant, "m365", "team", teamA, "")
	r = e.run("", "m365", "teams", "channel", "list", "-i", teamA)
	if r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "not available in a core in a container") || len(r.Stdout) != 0 {
		t.Errorf("m365 at run time: %s", brief(r))
	}

	// Mode 1 refuses volume_store and still runs the working-folder command.
	l := newEnv(t, fakebackend.PackOptions{LocalFiles: true}, dockerPolicy)
	l.apiCode(alex, 422, "invalid_provider", "POST", "/tenants/"+l.tenant+"/credentials", map[string]any{"provider": "volume_store",
		"variables": []string{"FAKE_TOKEN"}, "reason": reason("a volume")})
	if r := l.exec("fake", "files", "--repo", "a/b"); r.ExitCode != 0 {
		t.Errorf("files in local mode: %s", brief(r))
	}
	echo := echoOf(t, l.exec("fake", "echo", "--repo", "a/b"))
	if _, ok := echo.Env["FAKE_CONFIG_DIR"]; ok {
		t.Error("local mode set the isolated config folder")
	}
	if want, ok := os.LookupEnv(homeVar()); ok && echo.Env[homeVar()] != want {
		t.Error("local mode moved the home folder")
	}
}

// TestDockerGuard: a docker-mode core serves a peer that is not on the
// loopback address only over TLS and with the token, on its public names
// and port; a local core still serves only loopback peers.
func TestDockerGuard(t *testing.T) {
	t.Parallel()
	e := newDockerEnv(t, dockerOptions{})
	port := strconv.Itoa(e.core.PublicPort())
	h := e.core.Handler()
	send := func(host, origin string, withTLS bool, tok string) (int, string) {
		r := httptest.NewRequest(http.MethodGet, "/health", nil)
		if strings.HasPrefix(origin, "api:") {
			r = httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
			origin = strings.TrimPrefix(origin, "api:")
		}
		r.RemoteAddr = "192.0.2.10:40000" // not loopback: Docker's port mapping
		r.Host = host
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if withTLS {
			r.TLS = &tls.ConnectionState{}
		}
		if tok != "" {
			r.Header.Set("Authorization", "Bearer "+tok)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	tok := e.core.Token()
	for _, c := range []struct {
		name, host, origin string
		tls                bool
		tok                string
		want               int
		text               string
	}{
		{"TLS and the token", "localhost:" + port, "", true, tok, 200, `"status":"ok"`},
		{"the other name", "127.0.0.1:" + port, "", true, tok, 200, `"status":"ok"`},
		{"no TLS", "localhost:" + port, "", false, tok, 403, "HTTPS only"},
		{"no token", "localhost:" + port, "", true, "", 401, ""},
		{"a wrong token", "localhost:" + port, "", true, strings.Repeat("0", 64), 401, ""},
		{"another name", "gateway.example.test:" + port, "", true, tok, 403, "host not allowed"},
		{"another port", "localhost:1", "", true, tok, 403, "host not allowed"},
		{"an origin on health", "localhost:" + port, "https://localhost:" + port, true, tok, 403, "another origin"},
		{"the core's origin on the API", "localhost:" + port, "api:https://localhost:" + port, true, "", 401, ""},
		{"an http origin on the API", "localhost:" + port, "api:http://localhost:" + port, true, "", 403, "origin_not_allowed"},
	} {
		if code, body := send(c.host, c.origin, c.tls, c.tok); code != c.want || !strings.Contains(body, c.text) {
			t.Errorf("%s: %d %s", c.name, code, body)
		}
	}
	// The paths that take no token need TLS too, and the API's Origin
	// exception takes only the core's own https origin.
	wrongCode := `{"code":"tg_code_` + strings.Repeat("0", 64) + `"}`
	for _, c := range []struct {
		name, method, path, origin, body string
		tls                              bool
		want                             int
		text                             string
	}{
		{"a UI file without TLS", http.MethodGet, "/", "", "", false, 403, "HTTPS only"},
		{"a UI file with TLS", http.MethodGet, "/", "", "", true, 200, ""},
		{"the sign-in exchange without TLS", http.MethodPost, "/api/v1/auth/exchange", "", wrongCode, false, 403, "tls_required"},
		{"the sign-in exchange with TLS", http.MethodPost, "/api/v1/auth/exchange", "", wrongCode, true, 401, "invalid_code"},
		{"Origin null on the API", http.MethodGet, "/api/v1/me", "null", "", true, 403, "origin_not_allowed"},
		{"a wrong-port origin on the API", http.MethodGet, "/api/v1/me", "https://localhost:1", "", true, 403, "origin_not_allowed"},
		{"another name's origin on the API", http.MethodGet, "/api/v1/me", "https://gateway.example.test:" + port, "", true, 403, "origin_not_allowed"},
		{"no Origin and no token on the API", http.MethodGet, "/api/v1/me", "", "", true, 401, ""},
	} {
		r := httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
		r.RemoteAddr, r.Host = "192.0.2.10:40000", "localhost:"+port
		if c.body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		if c.tls {
			r.TLS = &tls.ConnectionState{}
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.want || !strings.Contains(w.Body.String(), c.text) {
			t.Errorf("%s: %d %s", c.name, w.Code, w.Body.String())
		}
	}
	// Mode 1: the same request from a peer off the loopback address is
	// refused, TLS or not.
	l := newEnv(t, fakebackend.PackOptions{}, "")
	r := httptest.NewRequest(http.MethodGet, "/health", nil)
	r.RemoteAddr, r.Host, r.TLS = "192.0.2.10:40000", "127.0.0.1:"+strconv.Itoa(l.core.Port()), &tls.ConnectionState{}
	r.Header.Set("Authorization", "Bearer "+l.core.Token())
	w := httptest.NewRecorder()
	l.core.Handler().ServeHTTP(w, r)
	if w.Code != 403 || !strings.Contains(w.Body.String(), "loopback") {
		t.Errorf("local mode, a peer off loopback: %d %s", w.Code, w.Body.String())
	}
}

// TestDockerTransport: over the network a docker-mode core answers only
// over TLS: plain HTTP is refused; a client pinned to another certificate
// refuses the core; a request without the token is refused.
func TestDockerTransport(t *testing.T) {
	e := newDockerEnv(t, dockerOptions{})
	port := strconv.Itoa(e.core.Port())
	// Plain HTTP to the TLS port.
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Get("http://127.0.0.1:" + port + "/health")
	if err == nil {
		resp.Body.Close()
		if resp.StatusCode == 200 {
			t.Error("plain HTTP was served")
		}
	}
	// The pinned client, without the token.
	resp, err = e.hc.Get(e.base + "/health")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Errorf("no token: %d", resp.StatusCode)
	}
	// With the token, over the pinned client: the client package's own
	// health check.
	r, err := client.NewRemote(e.base, ClientDir(e.core.cfg, e.dir))
	if err != nil {
		t.Fatal(err)
	}
	c := &client.Client{Dir: t.TempDir(), Remote: r}
	if code := c.Status(&strings.Builder{}, &strings.Builder{}); code != 0 {
		t.Error("the pinned client could not reach the core")
	}
	// Another certificate for the same names, with the right token: the
	// client refuses the core.
	other := t.TempDir()
	cc, err := EnsureCertificate(filepath.Join(other, "tls"), []string{"localhost", "127.0.0.1"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := writeClientMaterial(filepath.Join(other, "client"), e.core.Token(), cc.PEM); err != nil {
		t.Fatal(err)
	}
	wrong, err := client.NewRemote(e.base, filepath.Join(other, "client"))
	if err != nil {
		t.Fatal(err)
	}
	if resp, err := wrong.HTTP.Get(e.base + "/health"); err == nil {
		resp.Body.Close()
		t.Error("a client pinned to another certificate reached the core")
	}
	var out strings.Builder
	if code := (&client.Client{Dir: t.TempDir(), Remote: wrong}).Status(&out, &strings.Builder{}); code == 0 {
		t.Errorf("status with another certificate: %s", out.String())
	}
	// An http address is refused before anything is sent.
	if _, err := client.NewRemote("http://127.0.0.1:"+port, ClientDir(e.core.cfg, e.dir)); err == nil || !strings.Contains(err.Error(), "https") {
		t.Errorf("an http address: %v", err)
	}
}

// TestDockerCertificate: the certificate is made at first start, reused
// while it has 30 days or more, and made again when fewer are left or the
// names change (the clock is injected); its key file is 0600.
func TestDockerCertificate(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "tls")
	names := []string{"localhost", "127.0.0.1"}
	start := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	first, err := EnsureCertificate(dir, names, start)
	if err != nil || !first.Made {
		t.Fatalf("first start: %v %+v", err, first)
	}
	leaf := first.TLS.Leaf
	if leaf.NotAfter.Sub(start) != certLifetime || len(leaf.DNSNames) != 1 || leaf.DNSNames[0] != "localhost" ||
		len(leaf.IPAddresses) != 1 || leaf.IPAddresses[0].String() != "127.0.0.1" {
		t.Errorf("certificate %v %v %v", leaf.NotAfter, leaf.DNSNames, leaf.IPAddresses)
	}
	// A plain server leaf, never a CA: its key is readable by anything with
	// Docker access, so it must not be able to vouch for other names.
	if leaf.IsCA || leaf.KeyUsage&x509.KeyUsageCertSign != 0 || leaf.KeyUsage != x509.KeyUsageDigitalSignature ||
		len(leaf.ExtKeyUsage) != 1 || leaf.ExtKeyUsage[0] != x509.ExtKeyUsageServerAuth || !leaf.BasicConstraintsValid {
		t.Errorf("not a plain server leaf: CA %t, key usage %v, extended %v", leaf.IsCA, leaf.KeyUsage, leaf.ExtKeyUsage)
	}
	// A pool holding only the leaf verifies it for its names, as the
	// pinned client does, and for no other name.
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: "localhost", CurrentTime: start}); err != nil {
		t.Errorf("the leaf alone in a pool does not verify: %v", err)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: "gateway.example.test", CurrentTime: start}); err == nil {
		t.Error("the leaf verified for a name it does not hold")
	}
	if runtime.GOOS != "windows" {
		if st, err := os.Stat(filepath.Join(dir, KeyFile)); err != nil || st.Mode().Perm() != 0o600 {
			t.Errorf("key file: %v %v", err, st)
		}
	}
	again, err := EnsureCertificate(dir, names, start.Add(300*24*time.Hour))
	if err != nil || again.Made || string(again.PEM) != string(first.PEM) {
		t.Errorf("a later start with 65 days left made a new certificate: %v", err)
	}
	renewed, err := EnsureCertificate(dir, names, start.Add(340*24*time.Hour))
	if err != nil || !renewed.Made || string(renewed.PEM) == string(first.PEM) {
		t.Fatalf("25 days left: not renewed: %v", err)
	}
	if renewed.NotAfter.Sub(start.Add(340*24*time.Hour)) != certLifetime {
		t.Errorf("renewed until %v", renewed.NotAfter)
	}
	other, err := EnsureCertificate(dir, []string{"localhost", "127.0.0.1", "tg.example.test"}, start.Add(341*24*time.Hour))
	if err != nil || !other.Made || len(other.TLS.Leaf.DNSNames) != 2 {
		t.Errorf("new names: not made again: %v", err)
	}
	// A CA certificate left by an earlier build, otherwise fine (names,
	// dates), is replaced by a leaf.
	caDir := filepath.Join(t.TempDir(), "tls")
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ca := &x509.Certificate{SerialNumber: big.NewInt(7), Subject: pkix.Name{CommonName: "localhost"}, NotBefore: start.Add(-time.Hour),
		NotAfter: start.Add(certLifetime), DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, BasicConstraintsValid: true, IsCA: true}
	der, err := x509.CreateCertificate(rand.Reader, ca, ca, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, _ := x509.MarshalPKCS8PrivateKey(key)
	_ = os.MkdirAll(caDir, 0o700)
	_ = os.WriteFile(filepath.Join(caDir, CertFile), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600)
	_ = os.WriteFile(filepath.Join(caDir, KeyFile), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600)
	replaced, err := EnsureCertificate(caDir, names, start.Add(24*time.Hour))
	if err != nil || !replaced.Made || replaced.TLS.Leaf.IsCA {
		t.Errorf("a CA certificate was reused: %v", err)
	}
	// A core reuses the certificate it finds and writes the same into the
	// client folder.
	e := newDockerEnv(t, dockerOptions{})
	written, _ := os.ReadFile(filepath.Join(ClientDir(e.core.cfg, e.dir), wire.ClientCertFile))
	e.stopCore()
	e.start(nil)
	rewritten, _ := os.ReadFile(filepath.Join(ClientDir(e.core.cfg, e.dir), wire.ClientCertFile))
	if len(written) == 0 || string(written) != string(rewritten) {
		t.Error("a restarted core did not reuse its certificate")
	}
	if !strings.Contains(e.logs.String(), "made a certificate") {
		t.Error("the first start did not log the new certificate")
	}
}

// TestDockerOwner: the one developer docker.owner names becomes the
// platform administrator of their own tenant at first start, and the core
// does not stop when idle.
func TestDockerOwner(t *testing.T) {
	e := newDockerEnv(t, dockerOptions{owner: true, extra: "idle_timeout: 20ms"})
	p := e.core.LocalPerson()
	if p.DisplayName != "Alex Tester" || p.ExternalID != dockerOwnerID || !p.IsPlatformAdmin || p.DefaultTenantID == "" {
		t.Fatalf("owner %+v", p)
	}
	var tn struct{ Name string }
	_ = json.Unmarshal(e.apiOK(&LocalUser{ExternalID: dockerOwnerID, DisplayName: "Alex Tester"}, 200, "GET", "/tenants/"+p.DefaultTenantID, nil), &tn)
	if tn.Name != "Alex Tester" {
		t.Errorf("tenant %q", tn.Name)
	}
	// The serve loop's idle decision, asked for a moment a day past the
	// idle time: a docker core never stops; a local core with the same
	// configured idle time does.
	if e.core.idleStop(time.Now().Add(24 * time.Hour)) {
		t.Error("a docker-mode core would stop idle")
	}
	l := newEnv(t, fakebackend.PackOptions{}, "", "idle_timeout: 20ms")
	if !l.core.idleStop(time.Now().Add(24 * time.Hour)) {
		t.Error("a local core would not stop idle")
	}
}
