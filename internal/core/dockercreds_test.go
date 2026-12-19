package core

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/credential"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Tests of the credential routes of local Docker mode for twg (its
// token), gcx (one of several credential sets) and sf
// (the auth-URL import); glab's isolated config and a temp folder per
// connection; and the core probing only the packs it needs at start. The
// packs are copies of the repository's, run by the fake backend; no real
// backend, Docker or network is used.

// Invented secrets of tests.
const (
	twgToken      = "ATATT" + "-fake-twg-token-3c9d1e7a"
	grafanaToken  = "glsa_" + "fake_grafana_token_5b2e"
	sfAuthURL     = "force:" + "//PlatformCLI::5Aep" + "861FakeRefreshTokenAbc0123456789@dev-org.my.salesforce.example.test"
	sfAuthURLNext = "force:" + "//PlatformCLI::5Aep" + "861FakeRefreshTokenXyz9876543210@dev-org.my.salesforce.example.test"
	sfAuthURLBad  = "force:" + "//PlatformCLI::refuse5Aep" + "861FakeRefreshTokenBad42@dev-org.my.salesforce.example.test"
)

// newM7bEnv starts a core (in docker mode when docker is true) with the
// fake pack and copies of the twg, gcx, sf and glab packs,
// all run by the fake, and an env file folder allowed in config.yaml.
func newM7bEnv(t *testing.T, docker bool, extraEnv string) *env {
	t.Helper()
	installNode(t)
	dir := t.TempDir()
	packs := filepath.Join(dir, "packs")
	if err := fakebackend.WritePack(packs, fakebackend.PackOptions{}); err != nil {
		t.Fatal(err)
	}
	copyRepoPack(t, packs, "twg", append(twgCopy(), [2]string{"    NO_COLOR: \"1\"\n", "    NO_COLOR: \"1\"\n" + extraEnv}))
	copyRepoPack(t, packs, "gcx", gcxCopy())
	copyRepoPack(t, packs, "sf", sfCopy(false, ""))
	copyGlabPack(t, packs)
	envDir := filepath.Join(dir, "envfiles")
	if err := os.MkdirAll(envDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := fmt.Sprintf("credentials:\n  env_file_dirs: [%q]", filepath.ToSlash(envDir))
	if docker {
		cfg += fmt.Sprintf("\nmode: docker\ndocker:\n  owner: Alex Tester\n  listen: 127.0.0.1:0\n  names: [localhost, 127.0.0.1]\n  client_dir: %q",
			filepath.ToSlash(filepath.Join(dir, "client")))
	}
	if err := fakebackend.WriteConfig(dir, packs, cfg); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, dir: dir, packs: packs, envDir: envDir, creds: credential.NewMemory()}
	e.start(nil)
	if e.core.Docker() != docker {
		t.Fatalf("docker mode is %t", e.core.Docker())
	}
	e.tenant = e.core.LocalPerson().DefaultTenantID
	return e
}

// packConn adds a connection of a pack through the admin API and returns
// its id.
func (e *env) packConn(packID, name, host, envName, credID string) string {
	e.t.Helper()
	b := map[string]any{"pack_id": packID, "name": name, "upstream_url": host, "credential_ref_id": credID, "reason": reason("a " + packID + " connection")}
	if envName != "" {
		b["environment_id"] = envName
	}
	var conn struct{ ID string }
	_ = json.Unmarshal(e.apiOK(alex, 201, "POST", "/tenants/"+e.tenant+"/connections", b), &conn)
	return conn.ID
}

// refusedConn checks that a connection naming the reference is refused when
// written, with the code and a message holding want.
func (e *env) refusedConn(packID, envName, credID, code, want string) {
	e.t.Helper()
	b := map[string]any{"pack_id": packID, "name": "refused-" + ids.New()[20:], "upstream_url": "x.example.test", "credential_ref_id": credID,
		"reason": reason("a connection that must be refused")}
	if envName != "" {
		b["environment_id"] = envName
	}
	status, got, body := e.api(alex, "POST", "/tenants/"+e.tenant+"/connections", b)
	if status != 422 || got != code || !strings.Contains(string(body), want) {
		e.t.Errorf("%s connection on %s: %d %s %s; want 422 %s with %q", packID, credID, status, got, body, code, want)
	}
}

// dbConn adds an active connection straight into the database, as one
// written before a rule existed would be, so the check at start is what
// refuses it.
func (e *env) dbConn(packID, host, envID, credID string) {
	e.t.Helper()
	conn := &storage.Connection{ID: ids.New(), PackID: packID, EnvironmentID: envID, Name: packID + "-db-" + ids.New()[20:], UpstreamURL: host,
		CredentialRefID: credID, BackendVersionID: e.hostVersion(packID), Status: storage.StatusActive,
		LastHealthStatus: storage.HealthNotChecked, CreatedAt: time.Now()}
	e.write(func(tx storage.Tx) error { return tx.Tenant(e.tenant).InsertConnection(conn) })
}

// TestDockerTwgToken: in docker mode a twg connection runs on the
// developer's own token (TWG_TOKEN, with TWG_USER for a classic token) from
// its credential reference, in its own config folder; a reference without
// the token, or with another variable, is refused; local mode still uses
// the developer's own login and passes no token from the core's
// environment.
func TestDockerTwgToken(t *testing.T) {
	e := newM7bEnv(t, true, "")
	e.refusedConn("twg", "", e.volumeRef(e.tenant, nil, "TWG_USER"), "credential_not_applicable", "needs TWG_TOKEN")
	e.refusedConn("twg", "", e.volumeRef(e.tenant, nil, "TWG_TOKEN", "GITLAB_TOKEN"), "credential_not_applicable", "GITLAB_TOKEN")
	e.refusedConn("twg", "", e.volumeRef(e.tenant, nil, "TWG_TOKEN", "TWG_AUTH_STORAGE_KEY"), "credential_not_applicable", "TWG_AUTH_STORAGE_KEY")
	conn := e.packConn("twg", "jira", "jira.example.test", "", e.volumeRef(e.tenant,
		map[string]string{"TWG_TOKEN": twgToken, "TWG_USER": "dev.user@example.test"}, "TWG_TOKEN", "TWG_USER"))
	e.enableMCP(e.tenant, "twg")
	e.whitelistIn(e.tenant, "twg", "site", "jira.example.test", "")
	echo := echoOf(t, e.run("", "twg", "jira", "workitem", "get", "PROJ-123", "--site", "jira.example.test"))
	home := filepath.Join(e.dir, ConnectionsDir, conn, "home")
	if echo.Env["TWG_TOKEN"] != twgToken || echo.Env["TWG_USER"] != "dev.user@example.test" || echo.Env["TWG_CONFIG_DIR"] != home {
		t.Errorf("twg ran with user %q, config %q (want %q); token given: %t", echo.Env["TWG_USER"], echo.Env["TWG_CONFIG_DIR"], home, echo.Env["TWG_TOKEN"] == twgToken)
	}
	for _, a := range echo.Args {
		if strings.Contains(a, twgToken) {
			t.Error("the token reached twg's arguments")
		}
	}
	// A scoped token alone, without TWG_USER, is enough.
	_, bt := e.addPerson(blair)
	e.enableMCP(bt, "twg")
	e.whitelistIn(bt, "twg", "site", "jira.example.test", "")
	var conn2 struct{ ID string }
	_ = json.Unmarshal(e.apiOK(alex, 201, "POST", "/tenants/"+bt+"/connections", map[string]any{"pack_id": "twg", "name": "jira-b", "upstream_url": "jira.example.test",
		"credential_ref_id": e.volumeRef(bt, map[string]string{"TWG_TOKEN": "ATATT" + "-blair-only-77e1"}, "TWG_TOKEN"), "reason": reason("blair's twg")}), &conn2)
	eb := echoOf(t, e.callAs(blair, wire.PathExec, wire.ExecRequest{Args: []string{"twg", "jira", "workitem", "get", "PROJ-1", "--site", "jira.example.test"}}))
	if eb.Env["TWG_TOKEN"] != "ATATT"+"-blair-only-77e1" || eb.Env["TWG_USER"] != "" || eb.Env["TWG_CONFIG_DIR"] == home {
		t.Errorf("blair's twg: user %q, config %q", eb.Env["TWG_USER"], eb.Env["TWG_CONFIG_DIR"])
	}

	// Mode 1: the developer's own login; the core's TWG_TOKEN never passes.
	t.Setenv("TWG_TOKEN", "core-env-token-must-not-pass")
	l := newM7bEnv(t, false, "")
	l.packConn("twg", "jira", "jira.example.test", "", l.credRef(l.tenant, storage.ProviderHost, "host"))
	l.refusedConn("twg", "", l.storeRefIn(l.tenant, map[string]string{"TWG_TOKEN": twgToken}), "credential_not_applicable", "developer's own login")
	l.enableMCP(l.tenant, "twg")
	l.whitelistIn(l.tenant, "twg", "site", "jira.example.test", "")
	le := echoOf(t, l.run("", "twg", "jira", "workitem", "get", "PROJ-123", "--site", "jira.example.test"))
	for _, k := range []string{"TWG_TOKEN", "TWG_USER", "TWG_CONFIG_DIR"} {
		if _, ok := le.Env[k]; ok {
			t.Errorf("local mode set %s", k)
		}
	}
}

// storeRefIn adds an os_store reference holding vals (the memory store
// tests use) to a tenant.
func (e *env) storeRefIn(tenantID string, vals map[string]string) string {
	e.t.Helper()
	var names []string
	for k := range vals {
		names = append(names, k)
	}
	id := e.credRef(tenantID, storage.ProviderOSStore, "", names...)
	for k, v := range vals {
		if err := e.creds.Set(credential.Target(id, k), v); err != nil {
			e.t.Fatal(err)
		}
	}
	return id
}

// TestOneOfCredentialSets: gcx takes basic auth or a token; a
// reference supplies exactly one whole set. Both sets, neither, and part of
// one are refused when a connection is written and again when the backend
// starts, in docker mode and in local mode, and each backend gets only its
// own set.
func TestOneOfCredentialSets(t *testing.T) {
	t.Parallel()
	e := newM7bEnv(t, true, "")
	uat, prod, sit := e.envID(e.tenant, "uat"), e.envID(e.tenant, "prod"), e.envID(e.tenant, "sit")

	// gcx, written through the API.
	both := e.volumeRef(e.tenant, nil, "GRAFANA_USER", "GRAFANA_PASSWORD", "GRAFANA_TOKEN")
	partial := e.volumeRef(e.tenant, nil, "GRAFANA_USER")
	e.refusedConn("gcx", "uat", both, "credential_not_applicable", "never more than one set")
	e.refusedConn("gcx", "uat", partial, "credential_not_applicable", "lacks GRAFANA_PASSWORD")
	e.refusedConn("gcx", "uat", e.volumeRef(e.tenant, nil, "GRAFANA_TOKEN", "TWG_TOKEN"), "credential_not_applicable", "TWG_TOKEN")
	e.apiCode(alex, 422, "credential_required", "POST", "/tenants/"+e.tenant+"/connections", map[string]any{"pack_id": "gcx", "name": "none",
		"upstream_url": "grafana.example.test", "environment_id": "uat", "reason": reason("no reference")})
	e.packConn("gcx", "grafana-uat", "grafana-uat.example.test", "uat",
		e.volumeRef(e.tenant, map[string]string{"GRAFANA_USER": grafanaUser, "GRAFANA_PASSWORD": grafanaPass}, "GRAFANA_USER", "GRAFANA_PASSWORD"))
	e.packConn("gcx", "grafana-prod", "grafana-prod.example.test", "prod", e.volumeRef(e.tenant, map[string]string{"GRAFANA_TOKEN": grafanaToken}, "GRAFANA_TOKEN"))
	e.enableMCP(e.tenant, "gcx")
	for _, env := range []string{uat, prod, sit} {
		e.whitelistIn(e.tenant, "gcx", "datasource", "prom-uid1", env)
	}
	basic := echoOf(t, e.run("uat", "gcx", "metrics", "query", "up", "-d", "prom-uid1"))
	if basic.Env["GRAFANA_USER"] != grafanaUser || basic.Env["GRAFANA_PASSWORD"] != grafanaPass {
		t.Error("the basic-auth set did not reach gcx")
	}
	token := echoOf(t, e.run("prod", "gcx", "metrics", "query", "up", "-d", "prom-uid1"))
	if token.Env["GRAFANA_TOKEN"] != grafanaToken {
		t.Error("the token did not reach gcx")
	}
	for k := range basic.Env {
		if k == "GRAFANA_TOKEN" || strings.HasPrefix(k, "TWG_") {
			t.Errorf("the basic-auth connection's gcx got %s", k)
		}
	}
	for k := range token.Env {
		if k == "GRAFANA_USER" || k == "GRAFANA_PASSWORD" || strings.HasPrefix(k, "TWG_") {
			t.Errorf("the token connection's gcx got %s", k)
		}
	}
	// At start: a connection that bypassed the API on both sets, then on
	// part of one, is refused before gcx runs, naming variables only.
	e.dbConn("gcx", "grafana-sit.example.test", sit, both)
	r := e.run("sit", "gcx", "metrics", "query", "up", "-d", "prom-uid1")
	if r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "never more than one set") || len(r.Stdout) != 0 {
		t.Errorf("both sets at start: %s", brief(r))
	}
	e.write(func(tx storage.Tx) error {
		conns, err := tx.Tenant(e.tenant).ActiveConnections("gcx", sit)
		if err != nil || len(conns) != 1 {
			return fmt.Errorf("sit connections %d: %v", len(conns), err)
		}
		conns[0].CredentialRefID = partial
		return tx.Tenant(e.tenant).UpdateConnection(conns[0])
	})
	if r := e.run("sit", "gcx", "metrics", "query", "up", "-d", "prom-uid1"); r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "lacks GRAFANA_PASSWORD") {
		t.Errorf("part of a set at start: %s", brief(r))
	}

	// Local mode: the same sets; a reference that supplies none (the host
	// provider) is refused when written and at start.
	l := newM7bEnv(t, false, "")
	luat := l.envID(l.tenant, "uat")
	host := l.credRef(l.tenant, storage.ProviderHost, "host")
	l.refusedConn("gcx", "uat", host, "credential_not_applicable", "supplies none of what pack gcx takes")
	l.refusedConn("gcx", "uat", l.storeRefIn(l.tenant, map[string]string{"GRAFANA_PASSWORD": grafanaPass}), "credential_not_applicable", "lacks GRAFANA_USER")
	l.dbConn("gcx", "grafana-uat.example.test", luat, host)
	l.enableMCP(l.tenant, "gcx")
	l.whitelistIn(l.tenant, "gcx", "datasource", "prom-uid1", luat)
	if r := l.run("uat", "gcx", "metrics", "query", "up", "-d", "prom-uid1"); r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "supplies none") {
		t.Errorf("no set at start, local mode: %s", brief(r))
	}
	lp := l.envID(l.tenant, "prod")
	l.packConn("gcx", "grafana-prod", "grafana-prod.example.test", "prod", l.storeRefIn(l.tenant, map[string]string{"GRAFANA_TOKEN": grafanaToken}))
	l.whitelistIn(l.tenant, "gcx", "datasource", "prom-uid1", lp)
	if echo := echoOf(t, l.run("prod", "gcx", "metrics", "query", "up", "-d", "prom-uid1")); echo.Env["GRAFANA_TOKEN"] != grafanaToken {
		t.Error("local mode: the token did not reach gcx")
	}
}

// importsOf reads the fake's record of login imports in a connection's
// home folder.
func importsOf(t *testing.T, home string) []fakebackend.Import {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, fakebackend.ImportsFile))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []fakebackend.Import
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var im fakebackend.Import
		if err := json.Unmarshal([]byte(line), &im); err != nil {
			t.Fatal(err)
		}
		out = append(out, im)
	}
	return out
}

// TestSfLoginImport: in docker mode an sf connection's login is imported
// from its SFDX auth URL once, before its first run, with the URL written
// to sf's standard input only; it is not imported again while the secret's
// stamp is unchanged, and is imported again when the secret is set anew; a
// failed import refuses the run with sf's error text masked; the URL
// appears in no argument, environment, file of the core's, log, execution
// row, audit event or API answer.
func TestSfLoginImport(t *testing.T) {
	t.Parallel()
	e := newM7bEnv(t, true, "")
	tp := "/tenants/" + e.tenant
	e.refusedConn("sf", "uat", e.volumeRef(e.tenant, nil, "SF_ACCESS_TOKEN"), "credential_not_applicable", "SF_ACCESS_TOKEN")
	e.refusedConn("sf", "uat", e.volumeRef(e.tenant, nil, "SFDX_AUTH_URL", "SF_ORG_INSTANCE_URL"), "credential_not_applicable", "SF_ORG_INSTANCE_URL")
	ref := e.volumeRef(e.tenant, map[string]string{"SFDX_AUTH_URL": sfAuthURL}, "SFDX_AUTH_URL")
	conn := e.packConn("sf", "org-uat", "dev-org.example.test", "uat", ref)
	home := filepath.Join(e.dir, ConnectionsDir, conn, "home")
	e.enableMCP(e.tenant, "sf")
	e.whitelistIn(e.tenant, "sf", "org", "dev.user@example.test", e.envID(e.tenant, "uat"))
	query := []string{"sf", "data", "query", "-o", "dev.user@example.test", "-q", "SELECT Id FROM Account"}

	// The first run imports the login, then runs.
	echo := echoOf(t, e.run("uat", query...))
	imps := importsOf(t, home)
	if len(imps) != 1 {
		t.Fatalf("%d imports after the first run\n%s", len(imps), e.logs.String())
	}
	im := imps[0]
	if strings.Join(im.Args, " ") != "org login sfdx-url --sfdx-url-stdin -" || im.StdinSHA256 != sha([]byte(sfAuthURL)) {
		t.Errorf("import args %q; stdin was the auth URL: %t", im.Args, im.StdinSHA256 == sha([]byte(sfAuthURL)))
	}
	if im.Env[homeVar()] != home || im.Env["SF_USE_GENERIC_UNIX_KEYCHAIN"] != "true" {
		t.Errorf("import ran with home %q, keychain %q", im.Env[homeVar()], im.Env["SF_USE_GENERIC_UNIX_KEYCHAIN"])
	}
	if echo.Env[homeVar()] != home || echo.Env["SF_USE_GENERIC_UNIX_KEYCHAIN"] != "true" {
		t.Errorf("the run's home %q, keychain %q", echo.Env[homeVar()], echo.Env["SF_USE_GENERIC_UNIX_KEYCHAIN"])
	}
	if _, ok := echo.Env["SFDX_AUTH_URL"]; ok {
		t.Error("the auth URL is in the run's environment")
	}
	if !strings.Contains(e.logs.String(), "sf: imported the login of connection org-uat from credential reference "+ref) {
		t.Errorf("the import is not logged:\n%s", e.logs.String())
	}

	// The same secret: no import again.
	if r := e.run("uat", query...); r.ExitCode != 0 {
		t.Fatalf("second run: %s", brief(r))
	}
	if n := len(importsOf(t, home)); n != 1 {
		t.Errorf("%d imports after a second run with the same secret", n)
	}
	// The secret set again: imported again before the next run.
	e.apiOK(alex, 200, "PUT", tp+"/credentials/"+ref+"/secrets/SFDX_AUTH_URL", map[string]string{"value": sfAuthURLNext, "reason": reason("a new auth URL")})
	if r := e.run("uat", query...); r.ExitCode != 0 {
		t.Fatalf("run after the new secret: %s", brief(r))
	}
	imps = importsOf(t, home)
	if len(imps) != 2 || imps[1].StdinSHA256 != sha([]byte(sfAuthURLNext)) {
		t.Errorf("%d imports after the secret changed", len(imps))
	}
	// A failed import refuses the run; sf's text is masked.
	e.apiOK(alex, 200, "PUT", tp+"/credentials/"+ref+"/secrets/SFDX_AUTH_URL", map[string]string{"value": sfAuthURLBad, "reason": reason("a bad auth URL")})
	r := e.run("uat", query...)
	if r.ExitCode != wire.ExitGatewayError || len(r.Stdout) != 0 || !strings.Contains(messages(r), "login import of connection org-uat failed (exit 1)") ||
		!strings.Contains(messages(r), "Invalid SFDX authorization URL") || !strings.Contains(messages(r), "[redacted]") {
		t.Errorf("a failed import: %s", brief(r))
	}
	if n := len(importsOf(t, home)); n != 2 {
		t.Errorf("%d imports recorded after a failed one", n)
	}
	// It is tried again on the next run, as the stamp was not recorded.
	if r := e.run("uat", query...); r.ExitCode != wire.ExitGatewayError {
		t.Errorf("the run after a failed import: %s", brief(r))
	}

	// The auth URLs appear nowhere: argument lists and environments the
	// fake saw, API answers, execution rows, audit events, the core's log,
	// the database, and every file in the state folder but the volume
	// store's own.
	secrets := []string{sfAuthURL, sfAuthURLNext, sfAuthURLBad}
	for _, s := range []string{sfAuthURL, sfAuthURLNext, sfAuthURLBad} {
		secrets = append(secrets, secretPieces(s)[1:]...)
	}
	var texts []string
	data, _ := json.Marshal(echo)
	texts = append(texts, string(data))
	for _, im := range importsOf(t, home) {
		data, _ := json.Marshal(im)
		texts = append(texts, string(data))
	}
	for _, p := range []string{tp + "/credentials", tp + "/connections", tp + "/integrations?limit=200", tp + "/executions?limit=200",
		tp + "/audit-events?limit=200", "/audit-events?limit=200", tp + "/dashboard"} {
		texts = append(texts, string(e.apiOK(alex, 200, "GET", p, nil)))
	}
	for _, rec := range e.recordsOf(e.tenant) {
		data, _ := json.Marshal(rec)
		texts = append(texts, string(data))
	}
	texts = append(texts, e.logs.String())
	e.stopCore()
	secretsDir := filepath.Join(e.dir, credential.SecretsDir)
	_ = filepath.WalkDir(e.dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if rel, rerr := filepath.Rel(secretsDir, path); rerr == nil && !strings.HasPrefix(rel, "..") {
			return nil // the volume store's own file for the secret
		}
		if data, err := os.ReadFile(path); err == nil {
			texts = append(texts, path+"\n"+string(data))
		}
		return nil
	})
	for i, text := range texts {
		for _, s := range secrets {
			if strings.Contains(text, s) {
				name, _, _ := strings.Cut(text, "\n")
				t.Errorf("text %d (%s) holds the auth URL or a part of it", i, filepath.Base(name)) // the text itself is not printed
				break
			}
		}
	}
}

// newSfImportEnv starts a docker-mode core with the fake pack and a copy of
// the sf pack, run by the fake: under its own name exe in a folder of the
// test's (first on PATH), so the test can remove it, when exe is given; and
// with the login import's time limit set to timeout seconds, when given.
func newSfImportEnv(t *testing.T, exe, timeout string) *env {
	t.Helper()
	installNode(t)
	dir := t.TempDir()
	packs := filepath.Join(dir, "packs")
	if err := fakebackend.WritePack(packs, fakebackend.PackOptions{}); err != nil {
		t.Fatal(err)
	}
	repl := sfCopy(false, "")
	if exe != "" {
		own := t.TempDir()
		if _, err := fakebackend.Install(fakeExe, own, exe); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", own+string(os.PathListSeparator)+os.Getenv("PATH"))
		repl = append(repl, [2]string{"windows: " + fakebackend.Name + ".exe", "windows: " + exe + ".exe"}, [2]string{"linux: " + fakebackend.Name + "\n", "linux: " + exe + "\n"})
	}
	if timeout != "" {
		repl = append(repl, [2]string{"        timeout_seconds: 120\n", "        timeout_seconds: " + timeout + "\n"})
	}
	copyRepoPack(t, packs, "sf", repl)
	cfg := fmt.Sprintf("mode: docker\ndocker:\n  owner: Alex Tester\n  listen: 127.0.0.1:0\n  names: [localhost, 127.0.0.1]\n  client_dir: %q",
		filepath.ToSlash(filepath.Join(dir, "client")))
	if err := fakebackend.WriteConfig(dir, packs, cfg); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, dir: dir, packs: packs, creds: credential.NewMemory()}
	e.start(nil)
	e.tenant = e.core.LocalPerson().DefaultTenantID
	return e
}

// attemptsOf reads the fake's record of every login import attempt in a
// connection's home folder, failed ones included.
func attemptsOf(t *testing.T, home string) []fakebackend.Import {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, fakebackend.ImportAttemptsFile))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []fakebackend.Import
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var im fakebackend.Import
		if err := json.Unmarshal([]byte(line), &im); err != nil {
			t.Fatal(err)
		}
		out = append(out, im)
	}
	return out
}

// sfImportLeaks reports each place, of an sf docker core's, that holds one
// of the auth URLs or a part of one that the import masks: the arguments
// and environment of every import attempt the fake recorded, API answers,
// execution rows, audit events, the core's log, the database, and every
// file in the state folder but the volume store's own (the connections'
// homes and the stamps included); and any import working folder left
// behind. It stops the core. The texts themselves are never printed.
func sfImportLeaks(t *testing.T, e *env, home string, urls ...string) []string {
	t.Helper()
	var secrets []string
	for _, u := range urls {
		secrets = append(secrets, secretPieces(u)...)
	}
	type text struct{ where, body string }
	var texts []text
	for i, im := range attemptsOf(t, home) {
		data, _ := json.Marshal(im)
		texts = append(texts, text{fmt.Sprintf("import attempt %d's arguments and environment", i+1), string(data)})
	}
	tp := "/tenants/" + e.tenant
	for _, p := range []string{tp + "/credentials", tp + "/connections", tp + "/executions?limit=200", tp + "/audit-events?limit=200", "/audit-events?limit=200", tp + "/dashboard"} {
		texts = append(texts, text{"GET " + p, string(e.apiOK(alex, 200, "GET", p, nil))})
	}
	for _, rec := range e.recordsOf(e.tenant) {
		data, _ := json.Marshal(rec)
		texts = append(texts, text{"execution " + rec.ID, string(data)})
	}
	texts = append(texts, text{"the core log", e.logs.String()})
	e.stopCore()
	var left []string
	secretsDir := filepath.Join(e.dir, credential.SecretsDir)
	_ = filepath.WalkDir(e.dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), "import-") {
				left = append(left, "an import working folder was left: "+path)
			}
			return nil
		}
		if rel, rerr := filepath.Rel(secretsDir, path); rerr == nil && !strings.HasPrefix(rel, "..") {
			return nil // the volume store's own file for the secret
		}
		if data, err := os.ReadFile(path); err == nil {
			texts = append(texts, text{path, string(data)})
		}
		return nil
	})
	for _, tx := range texts {
		for _, s := range secrets {
			if strings.Contains(tx.body, s) {
				left = append(left, tx.where+" holds an auth URL or a part of one")
				break
			}
		}
	}
	return left
}

// TestSfLoginImportFailures (threat C11): on every failure
// path of sf's login import in docker mode (the import fails with sf's error
// text, prints more than the gateway reads, does not finish in its time, or
// cannot start), and when its stamp cannot be recorded, the run is refused
// before sf's command runs, and the auth URL is in no argument or
// environment of any import attempt, no file left in the state folder (the
// run's home and the stamp included), no answer, execution row, audit event
// or the core log, and no working folder is left. A forged stamp (contents
// changed) and a deleted one each lead to a fresh import of the current
// secret before the next run, so the run never uses a login the stamp
// vouched for wrongly. (D88: the stamp is writable by the backend's user;
// nothing here tests isolation from the backend.)
func TestSfLoginImportFailures(t *testing.T) {
	const (
		floodURL = "force:" + "//PlatformCLI::5Aep" + "861floodRefreshTokenQ4w8e2r6t0@dev-org.my.salesforce.example.test"
		hangURL  = "force:" + "//PlatformCLI::5Aep" + "861hangRefreshTokenZ1x3c5v7b9@dev-org.my.salesforce.example.test"
	)
	query := []string{"sf", "data", "query", "-o", "dev.user@example.test", "-q", "SELECT Id FROM Account"}
	setup := func(e *env) (ref, home, stamp string) {
		ref = e.volumeRef(e.tenant, map[string]string{"SFDX_AUTH_URL": sfAuthURL}, "SFDX_AUTH_URL")
		conn := e.packConn("sf", "org-uat", "dev-org.example.test", "uat", ref)
		e.enableMCP(e.tenant, "sf")
		e.whitelistIn(e.tenant, "sf", "org", "dev.user@example.test", e.envID(e.tenant, "uat"))
		dir := filepath.Join(e.dir, ConnectionsDir, conn)
		return ref, filepath.Join(dir, "home"), filepath.Join(dir, importStampFile)
	}
	setSecret := func(e *env, ref, url, why string) {
		e.apiOK(alex, 200, "PUT", "/tenants/"+e.tenant+"/credentials/"+ref+"/secrets/SFDX_AUTH_URL", map[string]string{"value": url, "reason": reason(why)})
	}
	refused := func(e *env, what, want string) {
		t.Helper()
		r := e.run("uat", query...)
		if r.ExitCode != wire.ExitGatewayError || len(r.Stdout) != 0 || !strings.Contains(messages(r), want) {
			t.Errorf("%s: %s, want exit %d with %q", what, brief(r), wire.ExitGatewayError, want)
		}
	}
	ran := func(e *env, what string) {
		t.Helper()
		if r := e.run("uat", query...); r.ExitCode != 0 {
			t.Fatalf("%s: %s", what, brief(r))
		}
	}

	e := newSfImportEnv(t, "", "")
	ref, home, stamp := setup(e)
	ran(e, "the first run")
	if n := len(importsOf(t, home)); n != 1 {
		t.Fatalf("%d imports after the first run", n)
	}

	// The stamp forged (its contents changed), then deleted: each time the
	// current secret is imported again before the run.
	for i, tamper := range []struct {
		what string
		do   func() error
	}{
		{"a forged stamp", func() error { return os.WriteFile(stamp, []byte(strings.Repeat("0", 64)+"\n"), 0o600) }},
		{"a deleted stamp", func() error { return os.Remove(stamp) }},
	} {
		if err := tamper.do(); err != nil {
			t.Fatal(err)
		}
		ran(e, tamper.what)
		imps := importsOf(t, home)
		if len(imps) != i+2 || imps[len(imps)-1].StdinSHA256 != sha([]byte(sfAuthURL)) {
			t.Errorf("%s: %d imports, the last of the current secret: %t", tamper.what, len(imps), len(imps) > 0 && imps[len(imps)-1].StdinSHA256 == sha([]byte(sfAuthURL)))
		}
	}

	// Failure paths: sf's error text, and output without end.
	setSecret(e, ref, floodURL, "an import that prints without end")
	refused(e, "an import that floods", "login import of connection org-uat printed more than the gateway reads")
	setSecret(e, ref, sfAuthURLBad, "an import sf refuses")
	refused(e, "an import sf refuses", "login import of connection org-uat failed (exit 1)")
	// A stamp the core cannot record (a folder in its place): the import
	// runs, the run is refused; once the stamp can be written, the next run
	// imports again.
	setSecret(e, ref, sfAuthURLNext, "a good auth URL again")
	if err := os.Remove(stamp); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(stamp, 0o700); err != nil {
		t.Fatal(err)
	}
	refused(e, "a stamp that cannot be recorded", "recording the login import of connection org-uat")
	if err := os.Remove(stamp); err != nil {
		t.Fatal(err)
	}
	ran(e, "the run after the stamp can be recorded")
	imps := importsOf(t, home)
	if len(imps) != 5 || imps[4].StdinSHA256 != sha([]byte(sfAuthURLNext)) {
		t.Errorf("%d imports; the last of the new secret: %t", len(imps), len(imps) > 0 && imps[len(imps)-1].StdinSHA256 == sha([]byte(sfAuthURLNext)))
	}
	// Every attempt, failed or not, ran exactly the import's arguments.
	attempts := attemptsOf(t, home)
	if len(attempts) != 7 {
		t.Errorf("%d import attempts, want 7", len(attempts))
	}
	for i, a := range attempts {
		if strings.Join(a.Args, " ") != "org login sfdx-url --sfdx-url-stdin -" {
			t.Errorf("attempt %d ran %q", i+1, a.Args)
		}
		if _, ok := a.Env["SFDX_AUTH_URL"]; ok {
			t.Errorf("attempt %d had SFDX_AUTH_URL in its environment", i+1)
		}
	}
	for _, leak := range sfImportLeaks(t, e, home, sfAuthURL, sfAuthURLNext, sfAuthURLBad, floodURL) {
		t.Error(leak)
	}

	// An import that does not finish in its time (one second here), then
	// one whose program cannot start (removed after the core found it).
	h := newSfImportEnv(t, "sfimport", "1")
	href, hhome, _ := setup(h)
	setSecret(h, href, hangURL, "an import that never finishes")
	refused(h, "an import that never finishes", "login import of connection org-uat did not finish within 1s")
	// The fake records an attempt only once it has started and read its
	// input; under load the time limit may stop it before that, so at most
	// one attempt is recorded (never a retry). One recorded is checked as
	// above; the attempts of the run with no time limit cover every check.
	hung := attemptsOf(t, hhome)
	if len(hung) > 1 {
		t.Errorf("%d attempts of the import that never finishes", len(hung))
	}
	for _, a := range hung {
		if strings.Join(a.Args, " ") != "org login sfdx-url --sfdx-url-stdin -" {
			t.Errorf("the import that never finishes ran %q", a.Args)
		}
		if _, ok := a.Env["SFDX_AUTH_URL"]; ok {
			t.Error("the import that never finishes had SFDX_AUTH_URL in its environment")
		}
	}
	exe := h.core.byID["sf"].view().exe
	if filepath.Base(exe) != "sfimport"+filepath.Ext(exe) {
		t.Fatalf("the sf copy runs %s", exe)
	}
	if err := os.Remove(exe); err != nil {
		t.Fatal(err)
	}
	setSecret(h, href, sfAuthURL, "an import that cannot start")
	refused(h, "an import that cannot start", "login import of connection org-uat could not start")
	if n := len(attemptsOf(t, hhome)); n != len(hung) {
		t.Errorf("%d attempts after the program was removed, %d before", n, len(hung))
	}
	for _, leak := range sfImportLeaks(t, h, hhome, sfAuthURL, hangURL) {
		t.Error(leak)
	}
}

// TestDockerIsolatedConfigAndTemp: in docker mode glab's isolated_config
// (telemetry "false") holds in config.yml in the connection's config folder
// before every run: written when missing, set again when the file says
// otherwise, with the file's other settings kept; a file that is not a
// YAML mapping refuses the run. Each connection has its own temp folder.
func TestDockerIsolatedConfigAndTemp(t *testing.T) {
	t.Parallel()
	e := newM7bEnv(t, true, "")
	conn := e.packConn("glab", "gitlab", "gitlab.example.test", "", e.volumeRef(e.tenant, map[string]string{"GITLAB_TOKEN": dockerTokenA}, "GITLAB_TOKEN"))
	e.enableMCP(e.tenant, "glab")
	e.whitelistIn(e.tenant, "glab", "repository", "group/project", "")
	list := []string{"glab", "mr", "list", "--repo", "group/project"}
	echo := echoOf(t, e.run("", list...))
	dir := filepath.Join(e.dir, ConnectionsDir, conn)
	home := filepath.Join(dir, "home")
	cfgFile := filepath.Join(home, "config.yml")
	data, err := os.ReadFile(cfgFile)
	if err != nil || strings.TrimSpace(string(data)) != `telemetry: "false"` {
		t.Errorf("config.yml: %q, %v", data, err)
	}
	if echo.Env["GLAB_CONFIG_DIR"] != home {
		t.Errorf("GLAB_CONFIG_DIR %q", echo.Env["GLAB_CONFIG_DIR"])
	}
	// glab wrote its own settings and turned telemetry on: the next run
	// sets it off again and keeps the rest.
	if err := os.WriteFile(cfgFile, []byte("# glab's own file\ngit_protocol: ssh\ntelemetry: true\nhosts:\n  gitlab.example.test:\n    api_protocol: https\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if r := e.run("", list...); r.ExitCode != 0 {
		t.Fatalf("second run: %s", brief(r))
	}
	data, _ = os.ReadFile(cfgFile)
	for _, want := range []string{`telemetry: "false"`, "git_protocol: ssh", "api_protocol: https"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("config.yml lacks %q:\n%s", want, data)
		}
	}
	if strings.Contains(string(data), "telemetry: true") {
		t.Errorf("telemetry is still on:\n%s", data)
	}
	// A file that is not a mapping: the setting cannot be made to hold.
	if err := os.WriteFile(cfgFile, []byte("- a list\n- not a mapping\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if r := e.run("", list...); r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "config.yml is not a YAML mapping") || len(r.Stdout) != 0 {
		t.Errorf("a config.yml that is not a mapping: %s", brief(r))
	}
	if err := os.Remove(cfgFile); err != nil {
		t.Fatal(err)
	}

	// Temp folders: one per connection, inside its own folder.
	tmp := filepath.Join(dir, "tmp")
	for _, k := range []string{"TMPDIR", "TEMP", "TMP"} {
		if echo.Env[k] != tmp {
			t.Errorf("%s is %q, want %q", k, echo.Env[k], tmp)
		}
	}
	if st, err := os.Stat(tmp); err != nil || !st.IsDir() {
		t.Errorf("the temp folder: %v", err)
	}
	e.enableMCP(e.tenant, "fake")
	e.whitelistIn(e.tenant, "fake", "repository", "a/b", "")
	_, connB, _, eb := dockerTwoConnections(t, e)
	if eb.Env["TEMP"] != filepath.Join(e.dir, ConnectionsDir, connB, "tmp") || eb.Env["TEMP"] == tmp {
		t.Errorf("blair's connection's temp folder %q", eb.Env["TEMP"])
	}
	// Local mode writes no config and moves no temp folder.
	l := newM7bEnv(t, false, "")
	l.packConn("glab", "gitlab", "gitlab.example.test", "", l.credRef(l.tenant, storage.ProviderHost, "host"))
	l.enableMCP(l.tenant, "glab")
	l.whitelistIn(l.tenant, "glab", "repository", "group/project", "")
	le := echoOf(t, l.run("", list...))
	if want, ok := os.LookupEnv("TEMP"); ok && le.Env["TEMP"] != want {
		t.Errorf("local mode moved TEMP to %q", le.Env["TEMP"])
	}
	if _, err := os.Stat(filepath.Join(l.dir, ConnectionsDir)); err == nil {
		t.Error("local mode made a connections folder")
	}
}

// TestUnusedPackIsNotProbed: at start the core probes only the packs a
// connection uses; a pack whose program is merely on PATH is not run until
// a connection is first added for it, which reads its version then; once a
// connection uses it, the next start probes it.
func TestUnusedPackIsNotProbed(t *testing.T) {
	t.Parallel()
	probed := filepath.Join(t.TempDir(), "probed")
	e := newM7bEnv(t, false, fmt.Sprintf("    FAKEBK_PROBED: %q\n", filepath.ToSlash(probed)))
	ps := e.core.byID["twg"]
	if !ps.view().unprobed || ps.view().exeErr != nil || ps.view().hostVersionID != "" {
		t.Fatalf("twg at start: unprobed %t, error %v, version row %q", ps.view().unprobed, ps.view().exeErr, ps.view().hostVersionID)
	}
	if _, err := os.Stat(probed); err == nil {
		t.Fatal("the core probed twg at start, which no connection uses")
	}
	if !strings.Contains(e.logs.String(), "pack twg: "+ps.view().exe+" found; no connection uses it") {
		t.Errorf("the log does not say twg was not probed:\n%s", e.logs.String())
	}
	// Adding the first connection reads the version and pins it.
	id := e.packConn("twg", "jira", "jira.example.test", "", e.credRef(e.tenant, storage.ProviderHost, "host"))
	if n := probeCount(t, probed); n != 1 || ps.view().version != "1.4.6" || ps.view().hostVersionID == "" {
		t.Fatalf("after the first connection: %d probes, version %q, row %q", n, ps.view().version, ps.view().hostVersionID)
	}
	var conn struct {
		BackendVersionID string `json:"backend_version_id"`
	}
	_ = json.Unmarshal(e.apiOK(alex, 200, "GET", "/tenants/"+e.tenant+"/connections/"+id, nil), &conn)
	if conn.BackendVersionID != ps.view().hostVersionID || e.version(conn.BackendVersionID).Version != "1.4.6" {
		t.Errorf("the connection pins %q", conn.BackendVersionID)
	}
	// A run on it does not probe again.
	e.enableMCP(e.tenant, "twg")
	e.whitelistIn(e.tenant, "twg", "site", "jira.example.test", "")
	if r := e.run("", "twg", "jira", "workitem", "get", "PROJ-1", "--site", "jira.example.test"); r.ExitCode != 0 {
		t.Fatalf("twg run: %s", brief(r))
	}
	if n := probeCount(t, probed); n != 1 {
		t.Errorf("%d probes after a run", n)
	}
	// A connection uses it now: the next start probes it at once.
	e.stopCore()
	e.start(nil)
	if n := probeCount(t, probed); n != 2 || e.core.byID["twg"].view().unprobed {
		t.Errorf("after a restart: %d probes, unprobed %t", n, e.core.byID["twg"].view().unprobed)
	}
}

func probeCount(t *testing.T, file string) int {
	t.Helper()
	data, err := os.ReadFile(file)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(data), "probed\n")
}

// TestLateProbeWhileServing: a late probe publishes the pack's
// version, grammar and host row as one view while help, the catalog, the
// pack summary and runs read it. Every reader sees the old view or the
// complete new one: runs on the pinned version all succeed, help and the
// catalog answer the same each time, and the summary's version is never
// anything but "" or the probed one. (The race detector needs cgo, which is
// off; this exercises the paths.)
func TestLateProbeWhileServing(t *testing.T) {
	e := newM7bEnv(t, false, "")
	ps := e.core.byID["twg"]
	if !ps.view().unprobed {
		t.Fatal("twg was probed at start")
	}
	// A host row for the version the late probe will find, and a connection
	// pinned to it, written straight into the database.
	row := &storage.BackendVersion{ID: ids.New(), PackID: "twg", Version: "1.4.6", Origin: storage.OriginHost, InstallPath: ps.view().exe,
		Status: storage.VersionInstalled}
	e.write(func(tx storage.Tx) error { return tx.Platform().InsertBackendVersion(row) })
	conn := &storage.Connection{ID: ids.New(), PackID: "twg", Name: "jira", UpstreamURL: "jira.example.test", CredentialRefID: e.credRef(e.tenant, storage.ProviderHost, "host"),
		BackendVersionID: row.ID, Status: storage.StatusActive, LastHealthStatus: storage.HealthNotChecked, CreatedAt: time.Now()}
	e.write(func(tx storage.Tx) error { return tx.Tenant(e.tenant).InsertConnection(conn) })
	e.enableMCP(e.tenant, "twg")
	e.whitelistIn(e.tenant, "twg", "site", "jira.example.test", "")
	tok := e.sessionToken(alex)
	helpWant := string(e.call(wire.PathHelp, []string{"twg"}, nil).Stdout)

	const n = 6
	errs := make(chan string, 8*n)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); e.core.probeLate(context.Background(), ps) }()
	for i := 0; i < n; i++ {
		wg.Add(4)
		go func() {
			defer wg.Done()
			if r := e.run("", "twg", "jira", "workitem", "get", "PROJ-1", "--site", "jira.example.test"); r.ExitCode != 0 {
				errs <- "run: " + brief(r)
			}
		}()
		go func() {
			defer wg.Done()
			if r := e.call(wire.PathHelp, []string{"twg"}, nil); string(r.Stdout) != helpWant {
				errs <- "help changed"
			}
		}()
		go func() {
			defer wg.Done()
			status, _, data := e.apiAs(tok, "GET", "/me/catalog?limit=50", nil)
			if status != 200 || !strings.Contains(string(data), `"pack_id":"twg"`) {
				errs <- fmt.Sprintf("catalog: %d", status)
			}
		}()
		go func() {
			defer wg.Done()
			for _, s := range e.core.Packs() {
				if s.ID == "twg" && s.Version != "" && s.Version != "1.4.6" {
					errs <- "summary version " + s.Version
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Error(msg)
	}
	if pv := ps.view(); pv.unprobed || pv.version != "1.4.6" || pv.hostVersionID != row.ID || pv.grammar == nil {
		t.Errorf("after the probe: %+v", pv)
	}
}

// TestDockerParallelFirstRuns: several first runs of a fresh connection at
// once all succeed: glab's config file is written once without a clash,
// and sf's login is imported once. An sf login from an env file is imported
// again when the file changes, and an import error that quotes only a part
// of the auth URL (its refresh token) is masked too.
func TestDockerParallelFirstRuns(t *testing.T) {
	e := newM7bEnv(t, true, "")
	glabConn := e.packConn("glab", "gitlab", "gitlab.example.test", "", e.volumeRef(e.tenant, map[string]string{"GITLAB_TOKEN": dockerTokenA}, "GITLAB_TOKEN"))
	e.enableMCP(e.tenant, "glab")
	e.whitelistIn(e.tenant, "glab", "repository", "group/project", "")
	sfFile := filepath.Join(e.envDir, "sf.env")
	ref := e.envFileRef(e.tenant, "sf.env", "SFDX_AUTH_URL='"+sfAuthURL+"'\n", "SFDX_AUTH_URL")
	sfConn := e.packConn("sf", "org-uat", "dev-org.example.test", "uat", ref)
	e.enableMCP(e.tenant, "sf")
	e.whitelistIn(e.tenant, "sf", "org", "dev.user@example.test", e.envID(e.tenant, "uat"))
	query := []string{"sf", "data", "query", "-o", "dev.user@example.test", "-q", "SELECT Id FROM Account"}

	const n = 4
	errs := make(chan string, 2*n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if r := e.run("", "glab", "mr", "list", "--repo", "group/project"); r.ExitCode != 0 {
				errs <- "glab: " + brief(r)
			}
		}()
		go func() {
			defer wg.Done()
			if r := e.run("uat", query...); r.ExitCode != 0 {
				errs <- "sf: " + brief(r)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Error(msg)
	}
	data, err := os.ReadFile(filepath.Join(e.dir, ConnectionsDir, glabConn, "home", "config.yml"))
	if err != nil || strings.TrimSpace(string(data)) != `telemetry: "false"` {
		t.Errorf("config.yml after parallel first runs: %q, %v", data, err)
	}
	home := filepath.Join(e.dir, ConnectionsDir, sfConn, "home")
	if imps := importsOf(t, home); len(imps) != 1 {
		t.Fatalf("%d imports after %d parallel first runs", len(imps), n)
	}

	// The env file changes: imported again.
	const fromFile = "force:" + "//PlatformCLI::5Aep" + "861FakeRefreshTokenEnvFile000111222333@dev-org.my.salesforce.example.test"
	if err := os.WriteFile(sfFile, []byte("SFDX_AUTH_URL='"+fromFile+"'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if r := e.run("uat", query...); r.ExitCode != 0 {
		t.Fatalf("run after the env file changed: %s", brief(r))
	}
	if imps := importsOf(t, home); len(imps) != 2 || imps[1].StdinSHA256 != sha([]byte(fromFile)) {
		t.Errorf("%d imports after the env file changed", len(imps))
	}
	// sf quotes only the refresh token: masked all the same.
	const token = "5Aep" + "861partialRefreshToken777"
	if err := os.WriteFile(sfFile, []byte("SFDX_AUTH_URL='force:"+"//PlatformCLI::"+token+"@dev-org.my.salesforce.example.test'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := e.run("uat", query...)
	if r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "The refresh token [redacted] was refused") || strings.Contains(messages(r), token) {
		t.Errorf("a part of the URL in sf's error: %s", brief(r))
	}
	if strings.Contains(e.logs.String(), token) {
		t.Error("the core log holds the refresh token")
	}
}
