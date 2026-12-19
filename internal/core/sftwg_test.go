package core

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/runner"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Tests of the sf and twg packs on the fake backend, Salesforce org
// whitelists per environment, the backend's environment, wrapper scripts,
// the read cache and in-flight sharing.

var nodeOnce sync.Once

// installNode puts the fake on PATH as "node" too, so a pack whose
// environment.path names node finds it (no real node is ever started).
func installNode(t *testing.T) {
	t.Helper()
	var err error
	nodeOnce.Do(func() { _, err = fakebackend.Install(fakeExe, binDir, "node") })
	if err != nil {
		t.Fatal(err)
	}
}

// copyRepoPack copies packs/<id> from the repository into packsDir with the
// given replacements in pack.yaml (each must apply), so its executable is
// the fake. The grammar and tests are the real ones.
func copyRepoPack(t *testing.T, packsDir, id string, repl [][2]string) {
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
			text := string(data)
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

// sfScript is the real pack's entry-script block.
const sfScript = "  script:\n    windows:\n      interpreter: node\n      path: node_modules/@salesforce/cli/bin/run.js\n"

// sfCopy is the replacements that point the sf pack at the fake. With
// wrapper, the executable is a wrapper named sfwrap that is never run, and
// the fake is started as the interpreter of an entry script beside it, the
// way the real pack starts node with sf's run.js; otherwise the fake is the
// executable itself.
func sfCopy(wrapper bool, extraEnv string) [][2]string {
	win, lin, script := fakebackend.Name+".exe", fakebackend.Name, ""
	if wrapper {
		win, lin = "sfwrap.cmd", "sfwrap"
		block := "      interpreter: " + fakebackend.Name + "\n      path: node_modules/@salesforce/cli/bin/run.js\n"
		script = "  script:\n    windows:\n" + block + "    linux:\n" + block
	}
	return [][2]string{
		{sfScript, script},
		{"windows: sf.cmd", "windows: " + win},
		{"linux: sf\n", "linux: " + lin + "\n"},
		{"'@salesforce/cli/(", "'" + fakebackend.Name + " ("},
		{"    NO_COLOR: \"1\"\n", "    NO_COLOR: \"1\"\n    FAKEBK_VERSION: \"2.126.4\"\n" + extraEnv},
	}
}

func twgCopy() [][2]string {
	return [][2]string{
		{"windows: twg.exe", "windows: " + fakebackend.Name + ".exe"},
		{"linux: twg\n", "linux: " + fakebackend.Name + "\n"},
		{"    NO_COLOR: \"1\"\n", "    NO_COLOR: \"1\"\n    FAKEBK_VERSION: \"1.4.6\"\n"},
	}
}

// newM4Env starts a core with the fake pack and copies of the sf and twg
// packs, both run by the fake.
func newM4Env(t *testing.T, wrapper bool, sfEnv string) *env {
	t.Helper()
	installNode(t)
	dir := t.TempDir()
	packs := filepath.Join(dir, "packs")
	if err := fakebackend.WritePack(packs, fakebackend.PackOptions{}); err != nil {
		t.Fatal(err)
	}
	copyRepoPack(t, packs, "sf", sfCopy(wrapper, sfEnv))
	copyRepoPack(t, packs, "twg", twgCopy())
	if err := fakebackend.WriteConfig(dir, packs); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, dir: dir, packs: packs}
	e.start(nil)
	e.tenant = e.core.LocalPerson().DefaultTenantID
	for _, id := range []string{"sf", "twg"} {
		if ps := e.core.byID[id]; ps == nil || ps.view().exeErr != nil || e.hostVersion(id) == "" {
			t.Fatalf("the %s copy did not load: %+v\n%s", id, ps, e.logs.String())
		}
	}
	return e
}

// packConnection adds an active connection for a pack, in an environment
// when envID is not empty.
func (e *env) packConnection(packID, host, envID string) *storage.Connection {
	e.t.Helper()
	conn := &storage.Connection{ID: ids.New(), PackID: packID, EnvironmentID: envID, Name: packID + "-" + ids.New()[20:], UpstreamURL: host,
		BackendVersionID: e.hostVersion(packID), Status: storage.StatusActive, LastHealthStatus: storage.HealthNotChecked, CreatedAt: time.Now()}
	e.write(func(tx storage.Tx) error {
		ts := tx.Tenant(e.tenant)
		cred := &storage.CredentialRef{ID: ids.New(), Provider: storage.ProviderHost, Locator: "host"}
		if err := ts.InsertCredentialRef(cred); err != nil {
			return err
		}
		conn.CredentialRefID = cred.ID
		return ts.InsertConnection(conn)
	})
	return conn
}

// enablePack reviews and enables every read command of a pack that does
// not expose credentials, and allows the pack in the tenant's policy.
func (e *env) enablePack(packID string) {
	e.t.Helper()
	tp := "/tenants/" + e.tenant
	var cmds struct {
		Items []struct {
			ID, Path, Operation string
			ExposesCredentials  bool `json:"exposes_credentials"`
			FreeForm            bool `json:"free_form"`
		} `json:"items"`
	}
	_ = json.Unmarshal(e.apiOK(alex, 200, "GET", tp+"/commands?pack_id="+packID, nil), &cmds)
	if len(cmds.Items) == 0 {
		e.t.Fatalf("no %s commands", packID)
	}
	for _, c := range cmds.Items {
		e.apiOK(alex, 200, "POST", "/commands/"+c.ID+"/review", map[string]string{})
		if c.ExposesCredentials {
			e.apiCode(alex, 409, "operation_not_available", "PUT", tp+"/command-settings/"+packID+"/"+strings.ReplaceAll(c.Path, " ", "%20"), map[string]any{"enabled": true})
			continue
		}
		e.apiOK(alex, 200, "PUT", tp+"/command-settings/"+packID+"/"+strings.ReplaceAll(c.Path, " ", "%20"), map[string]any{"enabled": true})
	}
	e.apiOK(alex, 201, "POST", tp+"/policy/rules", ruleBody("allow", packID, "*"))
}

func (e *env) whitelist(packID, kind, pattern, envID string) {
	e.t.Helper()
	b := map[string]any{"pack_id": packID, "target_kind": kind, "pattern": pattern, "reason": reason("reach " + pattern)}
	if envID != "" {
		b["environment_id"] = envID
	}
	e.apiOK(alex, 201, "POST", "/tenants/"+e.tenant+"/policy/whitelist", b)
}

func echoOf(t *testing.T, r *wire.ExecResponse) fakebackend.Echo {
	t.Helper()
	var echo fakebackend.Echo
	line, _, _ := strings.Cut(string(r.Stdout), "\n")
	if err := json.Unmarshal([]byte(line), &echo); err != nil {
		t.Fatalf("exit %d, stdout %q, messages %v", r.ExitCode, r.Stdout, r.Messages)
	}
	return echo
}

func (e *env) run(env string, args ...string) *wire.ExecResponse {
	e.t.Helper()
	return e.callAs(nil, wire.PathExec, wire.ExecRequest{Args: args, Env: env})
}

// TestSalesforceOrgWhitelistPerEnvironment checks that an org outside the
// whitelist of the request's environment cannot be reached: not by the
// flag, not by sf's own default org, not by an alias, not by naming it
// twice, and not from another environment's connection.
func TestSalesforceOrgWhitelistPerEnvironment(t *testing.T) {
	// A default org in the core's own environment must never reach sf.
	t.Setenv("SF_TARGET_ORG", "prod.user@example.test")
	t.Setenv("SFDX_DEFAULTUSERNAME", "prod.user@example.test")
	e := newM4Env(t, false, "")
	dev, prod := e.envID(e.tenant, "dev"), e.envID(e.tenant, "prod")
	e.packConnection("sf", "dev.example.test", dev)
	e.packConnection("sf", "prod.example.test", prod)
	e.enablePack("sf")
	e.whitelist("sf", "org", "dev.user@example.test", dev)
	e.whitelist("sf", "org", "prod.user@example.test", prod)
	// An alias written into the whitelist matches nothing the grammar lets through.
	e.whitelist("sf", "org", "example-dev-org", dev)

	query := func(env, org string) *wire.ExecResponse {
		return e.run(env, "sf", "data", "query", "--target-org", org, "--query", "SELECT Id FROM Account")
	}
	r := query("dev", "dev.user@example.test")
	if r.ExitCode != 0 {
		t.Fatalf("dev org in dev: %+v", r)
	}
	echo := echoOf(t, r)
	if strings.Join(echo.Args, " ") != "data query --target-org dev.user@example.test --query SELECT Id FROM Account" {
		t.Errorf("backend args %q", echo.Args)
	}
	for _, name := range []string{"SF_TARGET_ORG", "SFDX_DEFAULTUSERNAME"} {
		if _, ok := echo.Env[name]; ok {
			t.Errorf("%s reached the backend", name)
		}
	}
	rec := e.lastRecord()
	if rec.TargetKind != "org" || rec.Target != "dev.user@example.test" || rec.EnvironmentID != dev || rec.WhitelistEntryID == "" {
		t.Errorf("record %+v", rec)
	}

	for _, c := range []struct{ env, org string }{
		{"dev", "prod.user@example.test"}, // another environment's org
		{"prod", "dev.user@example.test"}, // the dev org through the prod connection
		{"dev", "other.user@example.test"},
		{"dev", "Dev.User@example.test"}, // matching is exact in case
	} {
		r := query(c.env, c.org)
		rec := e.lastRecord()
		if r.ExitCode != wire.ExitDenied || rec.DecisionSource != execlog.SourceWhitelist {
			t.Errorf("%s in %s: %+v %+v", c.org, c.env, r, rec)
		}
	}
	if r := query("prod", "prod.user@example.test"); r.ExitCode != 0 {
		t.Errorf("prod org in prod: %+v", r)
	}

	// Refused by the grammar, before policy: no org, an alias (even a
	// whitelisted one), the org twice, a deprecated alias of the flag.
	for _, args := range [][]string{
		{"sf", "data", "query", "--query", "SELECT Id FROM Account"},
		{"sf", "data", "query", "-o", "example-dev-org", "--query", "SELECT Id FROM Account"},
		{"sf", "sobject", "list", "-o", "dev.user@example.test", "--target-org", "prod.user@example.test"},
		{"sf", "sobject", "list", "-u", "prod.user@example.test"},
		{"sf", "apex", "run", "-o", "dev.user@example.test"},
		{"sf", "data", "query", "-o", "dev.user@example.test", "--file", "q.soql"},
	} {
		if r := e.run("dev", args...); r.ExitCode != wire.ExitRefused {
			t.Errorf("%q: %+v", args, r)
		}
	}
	// org display parses, but prints an access token, so it stays off.
	r = e.run("dev", "sf", "org", "display", "-o", "dev.user@example.test")
	if rec := e.lastRecord(); r.ExitCode != wire.ExitDenied || rec.DecisionSource != execlog.SourceCommandSetting || !strings.Contains(rec.DecisionReason, "exposes credentials") {
		t.Errorf("org display: %+v %+v", r, rec)
	}

	// --use-tooling-api and --all-rows stay in the grammar, so a rule can
	// forbid them (D51).
	b := ruleBody("allow", "sf", "data query")
	b["argument_constraints"] = flags(map[string]any{"--use-tooling-api": map[string]any{"forbidden": true}, "--all-rows": map[string]any{"forbidden": true}})
	e.apiOK(alex, 201, "POST", "/tenants/"+e.tenant+"/policy/rules", b)
	for _, flag := range []string{"--use-tooling-api", "--all-rows"} {
		r := e.run("dev", "sf", "data", "query", "-o", "dev.user@example.test", "-q", "SELECT Id FROM ApexClass", flag)
		if rec := e.lastRecord(); r.ExitCode != wire.ExitDenied || rec.DecisionSource != execlog.SourcePolicy || !strings.Contains(rec.DecisionReason, flag) {
			t.Errorf("%s under a rule that forbids it: %+v %+v", flag, r, rec)
		}
	}
	if r := query("dev", "dev.user@example.test"); r.ExitCode != 0 {
		t.Errorf("a query without them: %+v", r)
	}
}

// TestTwgSiteWhitelist checks the twg pack: the site is the target, given
// with --site, and a site outside the whitelist is denied.
func TestTwgSiteWhitelist(t *testing.T) {
	t.Setenv("TWG_SITE", "other.example.test")
	t.Setenv("TWG_PROFILE", "other")
	e := newM4Env(t, false, "")
	e.packConnection("twg", "jira.example.test", "")
	e.enablePack("twg")
	e.whitelist("twg", "site", "jira.example.test", "")
	r := e.run("", "twg", "jira", "workitem", "query", "project = PROJ", "--site", "jira.example.test")
	if r.ExitCode != 0 {
		t.Fatalf("query: %+v", r)
	}
	echo := echoOf(t, r)
	if strings.Join(echo.Args, "|") != "jira|workitem|query|project = PROJ|--site|jira.example.test" {
		t.Errorf("args %q", echo.Args)
	}
	// The core's own TWG_SITE and TWG_PROFILE never reach twg; TWG_SITE is
	// the connection's host.
	if echo.Env["TWG_SITE"] != "jira.example.test" {
		t.Errorf("TWG_SITE is %q, want the connection's host", echo.Env["TWG_SITE"])
	}
	if _, ok := echo.Env["TWG_PROFILE"]; ok {
		t.Error("TWG_PROFILE reached the backend")
	}
	if r := e.run("", "twg", "jira", "workitem", "get", "PROJ-1", "--site", "other.example.test"); r.ExitCode != wire.ExitDenied {
		t.Errorf("a site outside the whitelist: %+v", r)
	}
	if r := e.run("", "twg", "jira", "workitem", "get", "PROJ-1"); r.ExitCode != wire.ExitRefused {
		t.Errorf("no site: %+v", r)
	}
	// The catalog says which commands are free-form.
	var cmds struct {
		Items []struct {
			Path     string
			FreeForm bool `json:"free_form"`
		} `json:"items"`
	}
	_ = json.Unmarshal(e.apiOK(alex, 200, "GET", "/tenants/"+e.tenant+"/commands?pack_id=twg", nil), &cmds)
	free := map[string]bool{}
	for _, c := range cmds.Items {
		free[c.Path] = c.FreeForm
	}
	if !free["jira workitem query"] || !free["confluence search query"] || free["jira workitem get"] || free["confluence search text"] {
		t.Errorf("free_form in the catalog: %v", free)
	}
}

// TestBackendEnvironmentIsDeclared checks that only the fixed base list and
// what the pack declares reach the backend, that PATH holds only the folder
// of the programs the pack names, and that local mode redirects nothing:
// the developer's own profile folders pass unchanged and no config-folder
// or secret variable is set.
func TestBackendEnvironmentIsDeclared(t *testing.T) {
	for _, name := range []string{"TG_M4_CANARY", "SF_ACCESS_TOKEN", "TWG_CONFIG_DIR", "HTTPS_PROXY", "NODE_OPTIONS", "SF_TARGET_ORG"} {
		t.Setenv(name, "from-the-core")
	}
	t.Setenv("TG_M4_PASSED", "passed-value")
	e := newM4Env(t, false, "  pass: [TG_M4_PASSED, TG_M4_UNSET]\n")
	e.packConnection("sf", "dev.example.test", "")
	e.packConnection("twg", "jira.example.test", "")
	e.enablePack("sf")
	e.enablePack("twg")
	e.whitelist("sf", "org", "dev.user@example.test", "")
	e.whitelist("twg", "site", "jira.example.test", "")

	allowed := map[string]bool{}
	for _, n := range runner.BaseEnv {
		allowed[strings.ToUpper(n)] = true
	}
	check := func(packID string, r *wire.ExecResponse, extra ...string) map[string]string {
		t.Helper()
		if r.ExitCode != 0 {
			t.Fatalf("%s: %+v", packID, r)
		}
		echo := echoOf(t, r)
		ok := map[string]bool{}
		for k := range allowed {
			ok[k] = true
		}
		for k := range e.core.byID[packID].pack.Environment.Set {
			ok[strings.ToUpper(k)] = true
		}
		// The connection's host variable is declared too (twg's TWG_SITE);
		// its value is checked below.
		if h := e.core.byID[packID].pack.Connection.Host.Env; h != "" {
			ok[strings.ToUpper(h)] = true
		}
		for _, k := range extra {
			ok[strings.ToUpper(k)] = true
		}
		for k := range echo.Env {
			if !ok[strings.ToUpper(k)] {
				t.Errorf("%s: %s reached the backend", packID, k)
			}
		}
		// Local mode: the developer's own folders, unchanged.
		for _, k := range runner.BaseEnv {
			want, set := os.LookupEnv(k)
			if got, has := envValue(echo.Env, k); set && (!has || got != want) {
				t.Errorf("%s: %s is %q, the core has %q", packID, k, got, want)
			}
		}
		return echo.Env
	}

	sfEnv := check("sf", e.run("", "sf", "sobject", "list", "-o", "dev.user@example.test"), "PATH", "TG_M4_PASSED")
	if sfEnv["TG_M4_PASSED"] != "passed-value" {
		t.Errorf("a variable the pack passes through: %q", sfEnv["TG_M4_PASSED"])
	}
	if _, ok := sfEnv["TG_M4_UNSET"]; ok {
		t.Error("an unset variable was passed")
	}
	path := pathOf(sfEnv)
	if !sameDir(path, binDir) {
		t.Errorf("sf PATH is %q, want only the folder holding node, %q", path, binDir)
	}
	for k, want := range map[string]string{"SF_DISABLE_TELEMETRY": "true", "SF_SKIP_NEW_VERSION_CHECK": "true", "NODE_USE_SYSTEM_CA": "1"} {
		if sfEnv[k] != want {
			t.Errorf("sf %s = %q, want %q", k, sfEnv[k], want)
		}
	}
	twgEnv := check("twg", e.run("", "twg", "confluence", "content", "get", "12345", "-s", "jira.example.test"))
	if p := pathOf(twgEnv); p != "" {
		t.Errorf("twg needs no PATH, got %q", p)
	}
	if twgEnv["TWG_SITE"] != "jira.example.test" {
		t.Errorf("twg TWG_SITE = %q, want the connection's host", twgEnv["TWG_SITE"])
	}
	// sf's config folder moves with USERPROFILE on Windows and HOME on
	// Linux; twg's with TWG_CONFIG_DIR. Local mode moves none of them.
	for _, k := range []string{"HOME", "USERPROFILE", "APPDATA"} {
		want, ok := os.LookupEnv(k)
		got, has := envValue(sfEnv, k)
		if ok && has && got != want {
			t.Errorf("local mode redirected %s: %q, the core has %q", k, got, want)
		}
	}
	for _, env := range []map[string]string{sfEnv, twgEnv} {
		for _, k := range []string{"TWG_CONFIG_DIR", "SF_ACCESS_TOKEN"} {
			if _, has := envValue(env, k); has {
				t.Errorf("local mode set %s", k)
			}
		}
	}
}

// envValue looks a variable up as the operating system would: without
// regard to case on Windows.
func envValue(env map[string]string, name string) (string, bool) {
	for k, v := range env {
		if k == name || (runtime.GOOS == "windows" && strings.EqualFold(k, name)) {
			return v, true
		}
	}
	return "", false
}

func pathOf(env map[string]string) string {
	for k, v := range env {
		if strings.EqualFold(k, "PATH") {
			return v
		}
	}
	return ""
}

func sameDir(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

// writeEntryLayout lays out, in binDir (on PATH), what an npm install of sf
// looks like to the core: a wrapper it finds and never runs, and the entry
// script beside it under node_modules. The interpreter is the fake, beside
// the wrapper as npm's node.exe is.
func writeEntryLayout(t *testing.T) string {
	t.Helper()
	wrapper := filepath.Join(binDir, "sfwrap")
	if runtime.GOOS == "windows" {
		wrapper += ".cmd"
	}
	// If the core ever ran the wrapper, this would fail the test: it exits 99.
	if err := os.WriteFile(wrapper, []byte("@exit 99\r\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(binDir, "node_modules", "@salesforce", "cli", "bin", "run.js")
	if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, []byte("// entry script stand-in\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return script
}

// TestSalesforceStartsItsEntryScript checks decision D55: sf is
// started as the interpreter with sf's own entry script, as an argument
// list, never through its batch wrapper. A query with %, double quotes and
// characters a shell would act on reaches the program unchanged.
func TestSalesforceStartsItsEntryScript(t *testing.T) {
	script := writeEntryLayout(t)
	e := newM4Env(t, true, "")
	ps := e.core.byID["sf"].view()
	if !sameDir(filepath.Dir(ps.exe), binDir) || !strings.HasPrefix(strings.ToLower(filepath.Base(ps.exe)), fakebackend.Name) ||
		len(ps.exeArgs) != 1 || !sameDir(ps.exeArgs[0], script) {
		t.Fatalf("sf starts %s %q", ps.exe, ps.exeArgs)
	}
	e.packConnection("sf", "dev.example.test", "")
	e.enablePack("sf")
	e.whitelist("sf", "org", "dev.user@example.test", "")
	marker := filepath.Join(t.TempDir(), "ran")
	q := `SELECT Id, (SELECT Id FROM Contacts) FROM Account WHERE Name LIKE '%x%' AND Name != "a&b|c" AND Id <> '^%PATH%!' & type nul > ` + marker
	r := e.run("", "sf", "data", "query", "-o", "dev.user@example.test", "-q", q, "--json")
	if r.ExitCode != 0 {
		t.Fatalf("query: %+v", r)
	}
	echo := echoOf(t, r)
	want := []string{"data", "query", "--target-org", "dev.user@example.test", "--json", "--query", q}
	if strings.Join(echo.Args, "\x00") != strings.Join(want, "\x00") {
		t.Errorf("args:\n got %q\nwant %q", echo.Args, want)
	}
	// Exactly [node, run.js, <rebuilt arguments>]: nothing before the script.
	if len(echo.Lead) != 1 || !sameDir(echo.Lead[0], script) {
		t.Errorf("the interpreter was started with %q before the command, want only the entry script", echo.Lead)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("a command inside the query ran")
	}
}

// TestEntryScriptMissingIsRefused checks that a wrapper without the entry
// script the pack names (another installer's layout) makes the pack
// unusable, with a message that says so, rather than running the wrapper.
func TestEntryScriptMissingIsRefused(t *testing.T) {
	writeEntryLayout(t)
	if err := os.RemoveAll(filepath.Join(binDir, "node_modules")); err != nil {
		t.Fatal(err)
	}
	installNode(t)
	dir := t.TempDir()
	packs := filepath.Join(dir, "packs")
	if err := fakebackend.WritePack(packs, fakebackend.PackOptions{}); err != nil {
		t.Fatal(err)
	}
	copyRepoPack(t, packs, "sf", sfCopy(true, ""))
	if err := fakebackend.WriteConfig(dir, packs); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, dir: dir, packs: packs}
	e.start(nil)
	ps := e.core.byID["sf"]
	if ps == nil || ps.view().exeErr == nil || !strings.Contains(ps.view().exeErr.Error(), "entry script") || !strings.Contains(ps.view().exeErr.Error(), "refused") {
		t.Fatalf("a wrapper without its entry script: %+v", ps)
	}
}

// TestCommandLineTooLong checks that a request whose command line would
// pass Windows' limit is refused before anything is counted.
func TestCommandLineTooLong(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	b := ruleBody("allow", "fake", "echo")
	b["limits"] = map[string]any{"rate": map[string]any{"calls": 1, "window_seconds": 3600}}
	e.apiOK(alex, 201, "POST", "/tenants/"+e.tenant+"/policy/rules", b)
	args := []string{"fake", "echo", "-R", "a/b"}
	for i := 0; i < 9; i++ {
		args = append(args, "--label", strings.Repeat("x", 4000))
	}
	r := e.exec(args...)
	rec := e.lastRecord()
	if r.ExitCode != wire.ExitGatewayError || rec.Status != execlog.StatusNotRun || !strings.Contains(rec.Error, "command line would be") {
		t.Fatalf("a command line of 36,000 characters: %+v %+v", r, rec)
	}
	// Nothing was counted: the rate limit of one call still has room.
	if r := e.exec("fake", "echo", "-R", "a/b", "--label", strings.Repeat("x", 4000)); r.ExitCode != 0 {
		t.Errorf("after the refusal: %+v", r)
	}
}

// cachePolicy allows the fake's cached and echo commands.
const cachePolicy = `schema: tg-policy/v0
allow:
  - name: fake-cached
    pack: fake
    commands: ["cached", "echo"]
    targets:
      repository: ["a/b", "g/*"]
`

func runDir(t *testing.T, r *wire.ExecResponse) string {
	t.Helper()
	if r.ExitCode != 0 {
		t.Fatalf("exit %d: %v %s", r.ExitCode, r.Messages, r.Stderr)
	}
	return echoOf(t, r).Dir
}

// TestReadCacheIsolation checks that a cached result is reused only by the
// same tenant, person, connection, scope and argument list; that every hit
// is logged with cache_hit and counted against the caller's own limits and
// scope budget; that entries expire; and that a failed run is not stored.
func TestReadCacheIsolation(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, envOptions{noConnection: true}, fakebackend.PackOptions{CacheSeconds: 60, HasEnvironments: true}, cachePolicy)
	fc := e.clock()
	dev, uat := e.envID(e.tenant, "dev"), e.envID(e.tenant, "uat")
	e.addEnvConnection(e.tenant, "dev.example.test", dev)
	e.addEnvConnection(e.tenant, "uat.example.test", uat)
	cached := func(env string, extra ...string) *wire.ExecResponse {
		return e.run(env, append([]string{"fake", "cached", "-R", "a/b"}, extra...)...)
	}

	first := runDir(t, cached("dev"))
	if rec := e.lastRecord(); rec.CacheHit || rec.Status != execlog.StatusOK {
		t.Errorf("first run %+v", rec)
	}
	if again := runDir(t, cached("dev")); again != first {
		t.Errorf("the same request ran again: %s, %s", first, again)
	}
	if rec := e.lastRecord(); !rec.CacheHit || rec.Status != execlog.StatusOK || rec.Decision != execlog.Allow || rec.BackendMS != 0 {
		t.Errorf("a hit: %+v", rec)
	}
	// Other arguments, another connection: their own runs.
	if d := runDir(t, cached("dev", "--label", "x")); d == first {
		t.Error("a result crossed argument lists")
	}
	if d := runDir(t, cached("uat")); d == first {
		t.Error("a result crossed connections")
	}
	if d := runDir(t, cached("dev", "--label", "x")); d == first {
		t.Error("a result crossed argument lists")
	}

	// Another person in a team, and the same person in another tenant.
	blairP, _ := e.addPerson(blair)
	team := e.addTenant("team-cache", map[string]string{e.core.LocalPerson().ID: storage.RoleMember, blairP.ID: storage.RoleMember})
	e.grant(team, cachePolicy)
	e.addConnection(team, "team.example.test", "")
	inTeam := func(who *LocalUser) string {
		return runDir(t, e.callAs(who, wire.PathExec, wire.ExecRequest{Args: []string{"fake", "cached", "-R", "a/b"}, Tenant: team}))
	}
	alexTeam := inTeam(alex)
	if alexTeam == first {
		t.Error("a result crossed tenants")
	}
	if d := inTeam(blair); d == alexTeam {
		t.Error("a result crossed people")
	}
	if d := inTeam(alex); d != alexTeam {
		t.Error("the same person in the same tenant should hit")
	}

	// Scopes: a scope's results are its own, and a hit spends its budget.
	sess := e.sessionToken(alex)
	sc := e.newScope(sess, e.tenant, scopeBody([]string{"fake cached"}, []string{"fake repository a/b"}, "max_calls", 2, "environment", "dev"))
	scopedArgs := []string{"fake", "cached", "-R", "a/b"}
	status, r := e.as(sc.Token, wire.PathExec, wire.ExecRequest{Args: scopedArgs, Env: "dev"})
	scoped := runDir(t, r)
	if status != 200 || scoped == first {
		t.Error("a result crossed from no scope to a scope")
	}
	sc2 := e.newScope(sess, e.tenant, scopeBody([]string{"fake cached"}, []string{"fake repository a/b"}, "environment", "dev"))
	if _, r := e.as(sc2.Token, wire.PathExec, wire.ExecRequest{Args: scopedArgs, Env: "dev"}); runDir(t, r) == scoped {
		t.Error("a result crossed scopes")
	}
	if _, r := e.as(sc.Token, wire.PathExec, wire.ExecRequest{Args: scopedArgs, Env: "dev"}); runDir(t, r) != scoped {
		t.Error("the same scope should hit")
	}
	if rec := e.lastRecord(); !rec.CacheHit || rec.ScopeID != sc.Scope.ID {
		t.Errorf("scoped hit record %+v", rec)
	}
	if row := e.scopeRow(e.tenant, sc.Scope.ID); row.CallsUsed != 2 {
		t.Errorf("the hit was not counted against the scope: %d calls used", row.CallsUsed)
	}
	if _, r := e.as(sc.Token, wire.PathExec, wire.ExecRequest{Args: scopedArgs, Env: "dev"}); r.ExitCode != wire.ExitLimited {
		t.Errorf("a hit past the scope's budget: %+v", r)
	}

	// A rate limit counts hits too.
	b := ruleBody("allow", "fake", "cached")
	b["limits"] = map[string]any{"rate": map[string]any{"calls": 1, "window_seconds": 3600}}
	e.apiOK(alex, 201, "POST", "/tenants/"+e.tenant+"/policy/rules", b)
	if d := runDir(t, cached("dev")); d != first {
		t.Error("the entry should still be fresh")
	}
	if r := cached("dev"); r.ExitCode != wire.ExitLimited {
		t.Errorf("a hit past the rate limit: %+v", r)
	}
	if rec := e.lastRecord(); rec.Decision != execlog.Limited || rec.CacheHit {
		t.Errorf("limited record %+v", rec)
	}

	// Entries expire (the clock passes both cache_seconds and the rate
	// window): the same request runs again.
	fc.add(2 * time.Hour)
	if d := runDir(t, cached("dev")); d == first {
		t.Error("an expired entry was served")
	}
	if rec := e.lastRecord(); rec.CacheHit {
		t.Errorf("record after expiry %+v", rec)
	}
}

// TestFailedRunsAreNotCached checks that only a run ending with exit code 0
// is stored.
func TestFailedRunsAreNotCached(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{CacheSeconds: 60, MaxOutputBytes: 2000}, cachePolicy)
	// A run ending with another exit code runs again.
	a := e.exec("fake", "cached", "-R", "a/b", "--code", "3")
	b := e.exec("fake", "cached", "-R", "a/b", "--code", "3")
	if a.ExitCode != 3 || b.ExitCode != 3 || echoOf(t, a).Dir == echoOf(t, b).Dir {
		t.Errorf("a failed run was reused: %+v %+v", a, b)
	}
	// A run cut at the output limit runs again.
	c := e.exec("fake", "cached", "-R", "a/b", "--size", "5000")
	d := e.exec("fake", "cached", "-R", "a/b", "--size", "5000")
	if c.ExitCode != wire.ExitLimited || d.ExitCode != wire.ExitLimited {
		t.Fatalf("output limit: %+v %+v", c, d)
	}
	if rec := e.lastRecord(); rec.CacheHit || rec.Status != execlog.StatusOutputLimit {
		t.Errorf("a cut run was reused: %+v", rec)
	}
	if n, _ := e.core.share.stored(); n != 0 {
		t.Errorf("%d entries stored for failed runs", n)
	}
	// An ok run is reused.
	first := runDir(t, e.exec("fake", "cached", "-R", "a/b", "--size", "10"))
	if again := runDir(t, e.exec("fake", "cached", "-R", "a/b", "--size", "10")); again != first {
		t.Error("an ok run should be reused")
	}
}

// TestInFlightSharing sends twenty identical requests at once. The backend
// is held until all twenty wait on one run, so the test does not depend on
// timing: one backend run serves all, and each request is logged as its own
// execution, nineteen of them as cache hits.
func TestInFlightSharing(t *testing.T) {
	const callers = 20
	e := newEnv(t, fakebackend.PackOptions{CacheSeconds: 60, Concurrency: 2}, cachePolicy)
	gate := filepath.Join(t.TempDir(), "gate")
	before := len(e.records())
	results := make([]*wire.ExecResponse, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i] = e.exec("fake", "cached", "-R", "a/b", "--gate", gate)
		}(i)
	}
	deadline := time.Now().Add(time.Minute) // a guard against a hang, not a timing assumption
	for e.core.share.waiting() < callers {
		if time.Now().After(deadline) {
			t.Fatalf("only %d of %d callers joined the run", e.core.share.waiting(), callers)
		}
		time.Sleep(2 * time.Millisecond)
	}
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	dirs := map[string]int{}
	for _, r := range results {
		dirs[runDir(t, r)]++
	}
	if len(dirs) != 1 {
		t.Errorf("%d backend runs for %d identical requests: %v", len(dirs), callers, dirs)
	}
	recs := e.records()[before:]
	if len(recs) != callers {
		t.Fatalf("%d records for %d callers", len(recs), callers)
	}
	hits, idsSeen := 0, map[string]bool{}
	for _, rec := range recs {
		if rec.Status != execlog.StatusOK || rec.Decision != execlog.Allow {
			t.Errorf("record %+v", rec)
		}
		if rec.CacheHit {
			hits++
		}
		idsSeen[rec.ID] = true
	}
	if hits != callers-1 || len(idsSeen) != callers {
		t.Errorf("%d hits, %d distinct records", hits, len(idsSeen))
	}
	// Afterwards the result is in the cache.
	if d := runDir(t, e.exec("fake", "cached", "-R", "a/b", "--gate", gate)); dirs[d] != callers {
		t.Error("the shared result was not stored")
	}
}

// TestShareGroup checks the cache's bounds and the shared run's lifetime
// directly.
func TestShareGroup(t *testing.T) {
	t.Parallel()
	now := time.Now()
	g := newShareGroup(1000, 3)
	put := func(key string, size int) {
		_, f, leader := g.join(key, now)
		if !leader {
			t.Fatalf("%s: not the leader", key)
		}
		g.finish(f, &flightResult{res: &runner.Result{Stdout: make([]byte, size)}}, time.Minute, now)
	}
	put("a", 300)
	put("b", 300)
	put("c", 300)
	if n, bytes := g.stored(); n != 3 || bytes != 903 {
		t.Fatalf("stored %d, %d bytes", n, bytes)
	}
	if hit, _, _ := g.join("a", now); hit == nil {
		t.Fatal("a should be stored")
	}
	put("d", 300) // over the size: the least recently used (b) goes
	if hit, f, _ := g.join("b", now); hit != nil {
		t.Error("b should have been evicted")
	} else {
		g.finish(f, &flightResult{}, time.Minute, now)
	}
	put("big", 2000) // larger than the whole cache: not stored
	if hit, f, _ := g.join("big", now); hit != nil {
		t.Error("an entry larger than the cache was stored")
	} else {
		g.finish(f, &flightResult{}, time.Minute, now)
	}
	if hit, _, _ := g.join("a", now.Add(2*time.Minute)); hit != nil {
		t.Error("an expired entry was served")
	}
	// A failed run is not stored.
	_, f, _ := g.join("fail", now)
	g.finish(f, &flightResult{res: &runner.Result{ExitCode: 1}}, time.Minute, now)
	if hit, f, _ := g.join("fail", now); hit != nil {
		t.Error("a failed run was stored")
	} else {
		g.finish(f, &flightResult{}, time.Minute, now)
	}

	// The run goes on while one caller waits, and stops when the last leaves.
	_, f, _ = g.join("run", now)
	_, f2, leader := g.join("run", now)
	if f2 != f || leader {
		t.Fatal("the second caller should join the first's run")
	}
	ctx1, cancel1 := context.WithCancel(context.Background())
	cancel1()
	if _, ok := g.wait(ctx1, f); ok {
		t.Fatal("a caller that left got a result")
	}
	if f.ctx.Err() != nil {
		t.Fatal("the run stopped while another caller waits")
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	cancel2()
	g.wait(ctx2, f)
	if f.ctx.Err() == nil {
		t.Error("the run goes on with nobody waiting")
	}
	// A request arriving now starts its own run, not the cancelled one.
	_, f3, leader := g.join("run", now)
	if !leader || f3 == f {
		t.Fatal("a new request joined a cancelled run")
	}
	// The cancelled run ending, even well, neither removes the new run nor
	// fills the cache.
	g.finish(f, &flightResult{res: &runner.Result{}}, time.Minute, now)
	if _, f4, again := g.join("run", now); f4 != f3 || again {
		t.Error("the cancelled run's end removed the new run")
	}
	g.finish(f3, &flightResult{}, 0, now)
	if hit, f5, _ := g.join("run", now); hit != nil {
		t.Error("a cancelled run's result was stored")
	} else {
		g.finish(f5, &flightResult{}, 0, now)
	}
}
