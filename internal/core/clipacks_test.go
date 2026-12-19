package core

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/credential"
	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/hostexec"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/runner"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Tests of the CLI packs: copies of the gcx, rd and m365 packs run by
// the fake backend, CLI credential variables (D52's case for rd and gcx)
// from a memory credential store and an env file, and the targets of each
// pack. No real backend, store or network is used; hosts, ids and secrets
// are invented.

const (
	grafanaUser = "grafana-reader"
	grafanaPass = "grafana-pass-5e0c1d2b"
	rdToken     = "rd-token-8c71f4aa"
	rdToken2    = "rd-token-2-19b3e6d0"
	teamA       = "0b3f2c4e-1111-4222-8333-444455556666"
	teamB       = "9a8b7c6d-5555-4666-8777-888899990000"
	channelA    = "19:a1b2c3d4e5f6@thread.tacv2"
	channelB    = "19:f6e5d4c3b2a1@thread.tacv2"
)

func gcxCopy() [][2]string {
	return [][2]string{
		{"windows: gcx.exe", "windows: " + fakebackend.Name + ".exe"},
		{"linux: gcx\n", "linux: " + fakebackend.Name + "\n"},
		{"'gcx version (", "'" + fakebackend.Name + " ("},
		{"    NO_COLOR: \"1\"\n", "    NO_COLOR: \"1\"\n    FAKEBK_VERSION: \"1.9.1\"\n    FAKEBK_READ: GCX_CONFIG\n"},
	}
}

// rdCopy keeps the real pack's Java launch form (D61): the launcher found
// on PATH is the one rdInstall writes, which is never run, and java (from
// config.yaml's runtimes.java) is the fake.
func rdCopy() [][2]string {
	return [][2]string{
		{"    NO_COLOR: \"1\"\n", "    NO_COLOR: \"1\"\n    FAKEBK_VERSION: \"2.2.1\"\n"},
	}
}

// rdInstall lays out what the rd zip unpacks to, in a folder of the test's
// own: bin/ with the launcher (a batch file, or a #!/bin/sh script, which
// records in a file beside it if it is ever run) and lib/ with jars (empty
// files: the fake stands in for java), plus a file and a folder that must
// not be put on the class path. bin goes first on PATH for the test. It
// returns the install folder.
func rdInstall(t *testing.T) string {
	t.Helper()
	install := filepath.Join(t.TempDir(), "rd-2.2.1")
	bin, lib := filepath.Join(install, "bin"), filepath.Join(install, "lib")
	for _, d := range []string{bin, lib, filepath.Join(lib, "folder.jar")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	name, content := "rd", "#!/bin/sh\necho started >> \"$0.ran\"\n"
	if runtime.GOOS == "windows" {
		name, content = "rd.bat", "@echo started >> %~f0.ran\r\n"
	}
	for file, text := range map[string]string{filepath.Join(bin, name): content, filepath.Join(lib, "rd-cli-2.2.1.jar"): "",
		filepath.Join(lib, "a-dep-1.0.jar"): "", filepath.Join(lib, "README.txt"): "not a jar"} {
		if err := os.WriteFile(file, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return install
}

// m365Copy makes the fake the executable itself (no entry script) and lets
// it answer the version probe; environment.path still needs node, which
// installNode provides as another copy of the fake.
func m365Copy() [][2]string {
	return [][2]string{
		{"  script:\n    windows:\n      interpreter: node\n      path: node_modules/@pnp/cli-microsoft365/dist/index.js\n", ""},
		{"windows: m365.cmd", "windows: " + fakebackend.Name + ".exe"},
		{"linux: m365\n", "linux: " + fakebackend.Name + "\n"},
		{`args: ["version"]`, `args: ["--version"]`},
		{"    NO_COLOR: \"1\"\n", "    NO_COLOR: \"1\"\n    FAKEBK_VERSION: \"12.0.0\"\n"},
	}
}

// newCLIPacksEnv starts a core with the fake pack and copies of the gcx, rd
// and m365 packs, with an env file folder allowed in config.yaml (D60).
func newCLIPacksEnv(t *testing.T) *env {
	t.Helper()
	installNode(t)
	dir := t.TempDir()
	packs := filepath.Join(dir, "packs")
	if err := fakebackend.WritePack(packs, fakebackend.PackOptions{}); err != nil {
		t.Fatal(err)
	}
	copyRepoPack(t, packs, "gcx", gcxCopy())
	copyRepoPack(t, packs, "rd", rdCopy())
	copyRepoPack(t, packs, "m365", m365Copy())
	install := rdInstall(t)
	envDir := filepath.Join(dir, "envfiles")
	if err := os.MkdirAll(envDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := fakebackend.WriteConfig(dir, packs, fmt.Sprintf("credentials:\n  env_file_dirs: [%q]\nruntimes:\n  java: %q",
		filepath.ToSlash(envDir), filepath.ToSlash(filepath.Join(binDir, fakebackend.ExeName())))); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, dir: dir, packs: packs, envDir: envDir, rdInstall: install}
	e.start(nil)
	e.tenant = e.core.LocalPerson().DefaultTenantID
	for _, id := range []string{"gcx", "rd", "m365"} {
		if ps := e.core.byID[id]; ps == nil || ps.view().exeErr != nil || e.hostVersion(id) == "" {
			t.Fatalf("the %s copy did not load: %+v\n%s", id, ps, e.logs.String())
		}
	}
	return e
}

// storeRef adds an os_store credential reference with its secrets set in
// the memory store, and returns its id.
func (e *env) storeRef(vals map[string]string) string {
	e.t.Helper()
	var names []string
	for k := range vals {
		names = append(names, k)
	}
	id := e.credRef(e.tenant, storage.ProviderOSStore, "", names...)
	for k, v := range vals {
		if err := e.creds.Set(credential.Target(id, k), v); err != nil {
			e.t.Fatal(err)
		}
	}
	return id
}

// TestGcxPackOnTheFake: the Grafana server comes from the connection, the
// basic-auth login from its credential reference, and a query reaches only
// a whitelisted datasource of the request's environment.
func TestGcxPackOnTheFake(t *testing.T) {
	e := newCLIPacksEnv(t)
	uat, prod := e.envID(e.tenant, "uat"), e.envID(e.tenant, "prod")
	e.mcpConnection(e.tenant, "gcx", "grafana-uat.example.test", uat, e.storeRef(map[string]string{"GRAFANA_USER": grafanaUser, "GRAFANA_PASSWORD": grafanaPass}))
	e.mcpConnection(e.tenant, "gcx", "grafana-prod.example.test", prod, e.storeRef(map[string]string{"GRAFANA_USER": grafanaUser, "GRAFANA_PASSWORD": "other-pass-77aa"}))
	e.enableMCP(e.tenant, "gcx")
	e.whitelistIn(e.tenant, "gcx", "datasource", "prom-uid1", uat)
	e.whitelistIn(e.tenant, "gcx", "datasource", "loki_uid", uat)

	echo := echoOf(t, e.run("uat", "gcx", "metrics", "query", "rate(x[5m])", "-d", "prom-uid1", "--since", "1h"))
	if strings.Join(echo.Args, " ") != "metrics query rate(x[5m]) --datasource prom-uid1 --since 1h" {
		t.Errorf("args %q", echo.Args)
	}
	if echo.Env["GRAFANA_SERVER"] != "https://grafana-uat.example.test" || echo.Env["GRAFANA_USER"] != grafanaUser || echo.Env["GRAFANA_PASSWORD"] != grafanaPass {
		t.Errorf("the connection's server and login did not reach gcx: server %q", echo.Env["GRAFANA_SERVER"])
	}
	if echo.Env["GCX_TELEMETRY"] != "disabled" || echo.Env["GRAFANA_ORG_ID"] != "1" {
		t.Errorf("pack settings: %q %q", echo.Env["GCX_TELEMETRY"], echo.Env["GRAFANA_ORG_ID"])
	}
	for _, k := range []string{"GCX_CONTEXT", "GRAFANA_TOKEN", "PATH"} {
		if _, ok := echo.Env[k]; ok {
			t.Errorf("%s reached gcx", k)
		}
	}
	// GCX_CONFIG names the empty config the gateway wrote into this run's
	// own working folder, so no config of the developer's is read.
	cfg := echo.Env["GCX_CONFIG"]
	if !sameDir(filepath.Dir(cfg), echo.Dir) || filepath.Base(cfg) != "tg-gcx_config.yaml" || echo.Read != "{}\n" {
		t.Errorf("GCX_CONFIG %q in folder %q holds %q; want the gateway's empty config in the run's folder", cfg, echo.Dir, echo.Read)
	}
	if _, err := os.Stat(cfg); err == nil {
		t.Error("the run's config file was left behind")
	}
	if r := e.run("uat", "gcx", "logs", "query", `{app="api"}`, "-d", "loki_uid", "--limit", "20"); r.ExitCode != 0 {
		t.Errorf("logs query: %s", brief(r))
	}

	// A datasource outside the whitelist, or whitelisted only in another
	// environment, is denied; nothing runs.
	for _, c := range []struct{ env, uid string }{{"uat", "other-uid"}, {"prod", "prom-uid1"}} {
		r := e.run(c.env, "gcx", "metrics", "query", "up", "-d", c.uid)
		if r.ExitCode != wire.ExitDenied || e.lastRecord().DecisionSource != execlog.SourceWhitelist {
			t.Errorf("%s %s: %s", c.env, c.uid, brief(r))
		}
	}
	// No datasource, a server switch, a write: refused by the grammar.
	for _, args := range [][]string{
		{"metrics", "query", "up"},
		{"metrics", "query", "up", "-d", "prom-uid1", "--context", "prod"},
		{"datasources", "list", "--config", "x.yaml"},
		{"datasources", "delete", "prom-uid1"},
		{"api", "/api/health"},
	} {
		if r := e.run("uat", append([]string{"gcx"}, args...)...); r.ExitCode != wire.ExitRefused {
			t.Errorf("%v: %s", args, brief(r))
		}
	}
	// The datasource list names no target: not limited by the whitelist.
	if r := e.run("uat", "gcx", "datasources", "list"); r.ExitCode != 0 {
		t.Errorf("datasources list: %s", brief(r))
	}
}

// TestRdPackOnTheFake: RD_URL from the connection, RD_TOKEN from an env file
// reference, the project checked against the whitelist; a value naming an
// argument file never reaches rd.
func TestRdPackOnTheFake(t *testing.T) {
	e := newCLIPacksEnv(t)
	uat := e.envID(e.tenant, "uat")
	envFile := filepath.Join(e.envDir, "rundeck.env")
	if err := os.WriteFile(envFile, []byte("# invented\nRD_URL=https://elsewhere.example.test\nRD_TOKEN="+rdToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tp := "/tenants/" + e.tenant
	var ref struct{ ID string }
	_ = json.Unmarshal(e.apiOK(alex, 201, "POST", tp+"/credentials", map[string]any{"provider": "env_file", "file": envFile,
		"variables": []string{"RD_TOKEN"}, "reason": reason("the rd token")}), &ref)
	e.apiOK(alex, 201, "POST", tp+"/connections", map[string]any{"pack_id": "rd", "name": "rd-uat", "upstream_url": "rundeck-uat.example.test",
		"environment_id": uat, "credential_ref_id": ref.ID, "reason": reason("an rd connection")})
	e.enableMCP(e.tenant, "rd")
	e.whitelistIn(e.tenant, "rd", "project", "billing-uat", uat)

	echo := echoOf(t, e.run("uat", "rd", "jobs", "list", "-p", "billing-uat", "--group", "nightly"))
	if strings.Join(echo.Args, " ") != "jobs list --project billing-uat --group nightly" {
		t.Errorf("args %q", echo.Args)
	}
	if echo.Env["RD_URL"] != "https://rundeck-uat.example.test" || echo.Env["RD_TOKEN"] != rdToken || echo.Env["RD_FORMAT"] != "json" {
		t.Errorf("server %q, format %q; the token reached rd: %t", echo.Env["RD_URL"], echo.Env["RD_FORMAT"], echo.Env["RD_TOKEN"] == rdToken)
	}
	if r := e.run("uat", "rd", "jobs", "list", "-p", "billing-prod"); r.ExitCode != wire.ExitDenied {
		t.Errorf("a project outside the whitelist: %s", brief(r))
	}
	for _, args := range [][]string{
		{"jobs", "list"},
		{"jobs", "list", "-p", "billing-uat", "--job", "@args.txt"},
		{"jobs", "list", "-p", "billing-uat", "--allow-cross-origin-redirect"},
		{"run", "-j", "nightly", "-p", "billing-uat"},
		{"executions", "info", "-e", "12"},
	} {
		if r := e.run("uat", append([]string{"rd"}, args...)...); r.ExitCode != wire.ExitRefused {
			t.Errorf("%v: %s", args, brief(r))
		}
	}
	// The file loses the token: refused before anything runs, naming the
	// variable and never a value.
	if err := os.WriteFile(envFile, []byte("OTHER=x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := len(e.records())
	r := e.run("uat", "rd", "jobs", "list", "-p", "billing-uat")
	if r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "RD_TOKEN") || strings.Contains(messages(r), rdToken) || len(r.Stdout) > 0 {
		t.Errorf("a missing token: %s", brief(r))
	}
	if recs := e.records(); len(recs) != before+1 || recs[len(recs)-1].Status == execlog.StatusOK {
		t.Errorf("records after a missing token: %d", len(recs)-before)
	}
}

// TestM365PackOnTheFake: m365 keeps the developer's own sign-in (nothing is
// set for it, and the home folder variables of the fixed base list reach
// it); the forced limits; the team and channel whitelists.
func TestM365PackOnTheFake(t *testing.T) {
	e := newCLIPacksEnv(t)
	e.mcpConnection(e.tenant, "m365", "graph.example.test", "", "")
	e.enableMCP(e.tenant, "m365")
	e.whitelistIn(e.tenant, "m365", "team", teamA, "")

	echo := echoOf(t, e.run("", "m365", "teams", "team", "list", "--joined"))
	if strings.Join(echo.Args, " ") != "teams team list --joined" {
		t.Errorf("args %q", echo.Args)
	}
	home := "HOME"
	if runtime.GOOS == "windows" {
		home = "USERPROFILE"
	}
	if want, ok := os.LookupEnv(home); ok && echo.Env[home] != want {
		t.Errorf("%s did not reach m365, so it could not find its sign-in", home)
	}
	for k := range echo.Env {
		if strings.HasPrefix(strings.ToUpper(k), "CLIMICROSOFT365_") && k != "CLIMICROSOFT365_NOUPDATE" {
			t.Errorf("%s reached m365", k)
		}
	}
	for _, args := range [][]string{
		{"teams", "team", "list"},
		{"teams", "team", "list", "--joined=false"},
		{"teams", "message", "list", "-i", teamA, "-c", channelA},
		{"teams", "chat", "list"},
		{"teams", "channel", "list", "--teamName", "Finance"},
		{"teams", "message", "send", "-t", teamA, "-c", channelA, "-m", "hi"},
	} {
		if r := e.run("", append([]string{"m365"}, args...)...); r.ExitCode != wire.ExitRefused {
			t.Errorf("%v: %s", args, brief(r))
		}
	}
	if r := e.run("", "m365", "teams", "channel", "list", "-i", teamA); r.ExitCode != 0 {
		t.Errorf("a whitelisted team: %s", brief(r))
	}
	if r := e.run("", "m365", "teams", "channel", "list", "-i", teamB); r.ExitCode != wire.ExitDenied {
		t.Errorf("a team outside the whitelist: %s", brief(r))
	}
	// A channel entry under the team narrows it to that channel (D56): a
	// command in another channel, or naming none, is then denied.
	e.apiOK(alex, 201, "POST", "/tenants/"+e.tenant+"/policy/whitelist", map[string]any{"pack_id": "m365", "target_kind": "channel",
		"pattern": channelA, "parent_target": teamA, "reason": reason("one channel")})
	msg := func(ch string) *wire.ExecResponse {
		return e.run("", "m365", "teams", "message", "list", "-i", teamA, "-c", ch, "--since", "2025-01-28")
	}
	if r := msg(channelA); r.ExitCode != 0 || e.lastRecord().SecondaryTarget != channelA {
		t.Errorf("the whitelisted channel: %s", brief(r))
	}
	if r := msg(channelB); r.ExitCode != wire.ExitDenied {
		t.Errorf("another channel: %s", brief(r))
	}
	if r := e.run("", "m365", "teams", "channel", "list", "-i", teamA); r.ExitCode != wire.ExitDenied {
		t.Errorf("a command naming no channel under a channel list: %s", brief(r))
	}
	// An entry that is not a channel id, or with no team, is refused.
	tp := "/tenants/" + e.tenant + "/policy/whitelist"
	e.apiCode(alex, 422, "invalid_pattern", "POST", tp, map[string]any{"pack_id": "m365", "target_kind": "channel", "pattern": "General",
		"parent_target": teamA, "reason": reason("a name")})
	e.apiCode(alex, 422, "invalid_parent_target", "POST", tp, map[string]any{"pack_id": "m365", "target_kind": "channel", "pattern": channelA,
		"reason": reason("no team")})
	// m365 takes no credential reference: the developer's own sign-in.
	store := e.storeRef(map[string]string{"FAKE_API_KEY": "x-1"})
	e.apiCode(alex, 422, "credential_not_applicable", "POST", "/tenants/"+e.tenant+"/connections", map[string]any{"pack_id": "m365", "name": "m365-store",
		"upstream_url": "graph.example.test", "credential_ref_id": store, "reason": reason("a store reference")})
}

// TestCLIConnectionNeedsItsCredential: a connection of a CLI pack with
// credential variables is refused without a reference that supplies them,
// or with one that supplies another; one that bypassed the API (or lost its
// secret) is refused at run time, before anything runs.
func TestCLIConnectionNeedsItsCredential(t *testing.T) {
	e := newCLIPacksEnv(t)
	tp := "/tenants/" + e.tenant
	uat := e.envID(e.tenant, "uat")
	conn := func(name string, extra map[string]any) map[string]any {
		b := map[string]any{"pack_id": "gcx", "name": name, "upstream_url": "grafana.example.test", "environment_id": uat, "reason": reason(name)}
		for k, v := range extra {
			b[k] = v
		}
		return b
	}
	e.apiCode(alex, 422, "credential_required", "POST", tp+"/connections", conn("no-cred", nil))
	host := e.credRef(e.tenant, storage.ProviderHost, "host")
	e.apiCode(alex, 422, "credential_not_applicable", "POST", tp+"/connections", conn("host-cred", map[string]any{"credential_ref_id": host}))
	half := e.storeRef(map[string]string{"GRAFANA_USER": grafanaUser})
	e.apiCode(alex, 422, "credential_not_applicable", "POST", tp+"/connections", conn("half", map[string]any{"credential_ref_id": half}))
	stray := e.storeRef(map[string]string{"GRAFANA_USER": grafanaUser, "GRAFANA_PASSWORD": grafanaPass, "GRAFANA_TOKEN": "tok-1"})
	e.apiCode(alex, 422, "credential_not_applicable", "POST", tp+"/connections", conn("stray", map[string]any{"credential_ref_id": stray}))
	// A connection written past the API, with the host provider: the run
	// is refused, naming what is missing.
	e.mcpConnection(e.tenant, "gcx", "grafana.example.test", uat, host)
	e.enableMCP(e.tenant, "gcx")
	e.whitelistIn(e.tenant, "gcx", "datasource", "prom-uid1", uat)
	r := e.run("uat", "gcx", "metrics", "query", "up", "-d", "prom-uid1")
	if r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "GRAFANA_USER") || len(r.Stdout) > 0 {
		t.Errorf("a connection without its credential: %s", brief(r))
	}
	// A CLI pack without credential variables (the fake, like glab) still
	// takes only the host provider and runs with the developer's login.
	full := e.storeRef(map[string]string{"FAKE_API_KEY": "k-2"})
	e.apiCode(alex, 422, "credential_not_applicable", "POST", tp+"/connections", map[string]any{"pack_id": "fake", "name": "fake-store",
		"upstream_url": "fake.example.test", "credential_ref_id": full, "reason": reason("a store reference")})
}

// TestCLISecretsAppearNowhere: after calls through both providers, a
// failed call and a rotation, no CLI secret is in an API answer, an
// execution row, an audit event, the core log or the database file.
func TestCLISecretsAppearNowhere(t *testing.T) {
	e := newCLIPacksEnv(t)
	tp := "/tenants/" + e.tenant
	uat := e.envID(e.tenant, "uat")
	var ref struct{ ID string }
	_ = json.Unmarshal(e.apiOK(alex, 201, "POST", tp+"/credentials", map[string]any{"provider": "os_store", "variables": []string{"RD_TOKEN"},
		"reason": reason("store")}), &ref)
	e.apiOK(alex, 200, "PUT", tp+"/credentials/"+ref.ID+"/secrets/RD_TOKEN", map[string]string{"value": rdToken, "reason": reason("set the token")})
	var conn struct{ ID string }
	_ = json.Unmarshal(e.apiOK(alex, 201, "POST", tp+"/connections", map[string]any{"pack_id": "rd", "name": "rd", "upstream_url": "rundeck.example.test",
		"environment_id": uat, "credential_ref_id": ref.ID, "reason": reason("connection")}), &conn)
	envFile := filepath.Join(e.envDir, "grafana.env")
	if err := os.WriteFile(envFile, []byte("GRAFANA_USER="+grafanaUser+"\nGRAFANA_PASSWORD='"+grafanaPass+"'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var gref struct{ ID string }
	_ = json.Unmarshal(e.apiOK(alex, 201, "POST", tp+"/credentials", map[string]any{"provider": "env_file", "file": envFile,
		"variables": []string{"GRAFANA_USER", "GRAFANA_PASSWORD"}, "reason": reason("env file")}), &gref)
	e.apiOK(alex, 201, "POST", tp+"/connections", map[string]any{"pack_id": "gcx", "name": "gcx", "upstream_url": "grafana.example.test",
		"environment_id": uat, "credential_ref_id": gref.ID, "reason": reason("connection")})
	e.enableMCP(e.tenant, "rd")
	e.enableMCP(e.tenant, "gcx")
	e.whitelistIn(e.tenant, "rd", "project", "billing-uat", uat)
	e.whitelistIn(e.tenant, "gcx", "datasource", "prom-uid1", uat)
	if r := e.run("uat", "rd", "jobs", "list", "-p", "billing-uat"); r.ExitCode != 0 {
		t.Fatalf("rd: %s", brief(r))
	}
	if r := e.run("uat", "gcx", "metrics", "query", "up", "-d", "prom-uid1"); r.ExitCode != 0 {
		t.Fatalf("gcx: %s", brief(r))
	}
	// A denied call and a refused one are logged too.
	e.run("uat", "gcx", "metrics", "query", "up", "-d", "other-uid")
	e.run("uat", "rd", "jobs", "list", "-p", "billing-uat", "--job", "@args.txt")
	e.apiOK(alex, 200, "PUT", tp+"/credentials/"+ref.ID+"/secrets/RD_TOKEN", map[string]string{"value": rdToken2, "reason": reason("rotate")})
	if echo := echoOf(t, e.run("uat", "rd", "projects", "list")); echo.Env["RD_TOKEN"] != rdToken2 {
		t.Error("the rotated token did not reach the next run")
	}

	var answers []string
	for _, p := range []string{tp + "/credentials", tp + "/connections", tp + "/connections/" + conn.ID, tp + "/integrations?limit=200",
		tp + "/executions?limit=200", tp + "/audit-events?limit=200", "/audit-events?limit=200", tp + "/dashboard"} {
		answers = append(answers, string(e.apiOK(alex, 200, "GET", p, nil)))
	}
	for _, rec := range e.records() {
		data, _ := json.Marshal(rec)
		answers = append(answers, string(data))
	}
	answers = append(answers, e.logs.String())
	for _, name := range []string{"tg.db", "tg.db-wal"} {
		if data, err := os.ReadFile(filepath.Join(e.dir, name)); err == nil {
			answers = append(answers, string(data))
		}
	}
	for i, a := range answers {
		for _, s := range []string{grafanaPass, rdToken, rdToken2} {
			if strings.Contains(a, s) {
				t.Errorf("answer %d holds a secret", i) // the text itself is not printed
			}
		}
	}
}

// TestRdJavaLaunch: rd starts through the Java launch form (D61). The
// launcher found on PATH is never run; java (the fake, from runtimes.java)
// gets exactly -cp <the jars of lib, sorted, joined with the platform's
// separator> <main class>, then the rebuilt arguments; a file that is not a
// jar and a folder named like one are left off; the variables that would
// add JVM switches or pick another JDK never reach java.
func TestRdJavaLaunch(t *testing.T) {
	for _, k := range pack.JavaEnvironment {
		t.Setenv(k, "-Dinjected=1")
	}
	e := newCLIPacksEnv(t)
	uat := e.envID(e.tenant, "uat")
	e.mcpConnection(e.tenant, "rd", "rundeck-uat.example.test", uat, e.storeRef(map[string]string{"RD_TOKEN": rdToken}))
	e.enableMCP(e.tenant, "rd")
	e.whitelistIn(e.tenant, "rd", "project", "billing-uat", uat)
	echo := echoOf(t, e.run("uat", "rd", "jobs", "list", "-p", "billing-uat", "--job", "x"))
	lib := filepath.Join(e.rdInstall, "lib")
	wantCP := filepath.Join(lib, "a-dep-1.0.jar") + string(os.PathListSeparator) + filepath.Join(lib, "rd-cli-2.2.1.jar")
	if len(echo.Lead) != 3 || echo.Lead[0] != "-cp" || echo.Lead[1] != wantCP || echo.Lead[2] != "org.rundeck.client.tool.Main" {
		t.Errorf("java's leading arguments %q, want -cp %q org.rundeck.client.tool.Main", echo.Lead, wantCP)
	}
	if strings.Join(echo.Args, " ") != "jobs list --project billing-uat --job x" {
		t.Errorf("rd's arguments %q", echo.Args)
	}
	if !sameDir(filepath.Dir(echo.Exe), binDir) {
		t.Errorf("java was %s, not runtimes.java", echo.Exe)
	}
	for k := range echo.Env {
		for _, j := range pack.JavaEnvironment {
			if strings.EqualFold(k, j) {
				t.Errorf("%s reached java", k)
			}
		}
	}
	launcher := filepath.Join(e.rdInstall, "bin", "rd")
	if runtime.GOOS == "windows" {
		launcher += ".bat"
	}
	if _, err := os.Stat(launcher + ".ran"); err == nil {
		t.Error("the launcher was run")
	}
}

// TestJavaLaunchRefusals: the Java launch form refuses what would start
// something other than the JDK's own java with the CLI's own jars: no
// runtimes.java, a missing file, a shim or a script as java, a launcher
// outside its bin folder, a class path folder with no jar.
func TestJavaLaunchRefusals(t *testing.T) {
	j := &pack.JavaLaunch{WrapperDir: "bin", ClassPath: "lib", MainClass: "org.example.Main"}
	install := filepath.Join(t.TempDir(), "cli")
	bin, lib := filepath.Join(install, "bin"), filepath.Join(install, "lib")
	_ = os.MkdirAll(bin, 0o755)
	_ = os.MkdirAll(lib, 0o755)
	wrapper := filepath.Join(bin, "cli.bat")
	_ = os.WriteFile(wrapper, []byte("@echo off\r\n"), 0o755)
	java := filepath.Join(binDir, fakebackend.ExeName())
	write := func(name, content string) string {
		p := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(p, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if _, _, err := javaLaunch(j, wrapper, java); err == nil || !strings.Contains(err.Error(), "holds no .jar") {
		t.Errorf("an empty lib: %v", err)
	}
	_ = os.WriteFile(filepath.Join(lib, "cli.jar"), nil, 0o644)
	exe, args, err := javaLaunch(j, wrapper, java)
	if err != nil || exe != java || strings.Join(args, " ") != "-cp "+filepath.Join(lib, "cli.jar")+" org.example.Main" {
		t.Fatalf("a good layout: %s %q %v", exe, args, err)
	}
	shimWant := "is a script"
	if runtime.GOOS == "windows" {
		shimWant = "is not an .exe"
	}
	for _, c := range []struct{ java, want string }{
		{"", "names no java program"},
		{filepath.Join(t.TempDir(), "missing"), "is not a file"},
		{write("java", "#!/usr/bin/env bash\n"), shimWant},
	} {
		if _, _, err := javaLaunch(j, wrapper, c.java); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("java %q: %v, want %q", c.java, err, c.want)
		}
	}
	if runtime.GOOS == "windows" {
		if _, _, err := javaLaunch(j, wrapper, write("java.cmd", "@echo off\r\n")); err == nil || !strings.Contains(err.Error(), "is not an .exe") {
			t.Errorf("a java.cmd shim: %v", err)
		}
	}
	// What resolve also checks on whatever javaLaunch returns.
	if hostexec.ShellWrapper(write("java.cmd", "x")) == "" || hostexec.ShellWrapper(write("javash", "#!/bin/sh\n")) == "" {
		t.Error("a shim passed the shell guard")
	}
	other := filepath.Join(install, "tools")
	_ = os.MkdirAll(other, 0o755)
	if _, _, err := javaLaunch(j, filepath.Join(other, "cli.bat"), java); err == nil || !strings.Contains(err.Error(), "not in a folder named bin") {
		t.Errorf("a launcher outside bin: %v", err)
	}
}

// TestJavaLaunchWithARealJDK runs the Java launch form with a real JDK when
// one is on this machine: a tiny class, compiled and put in a jar here,
// prints its arguments and JAVA_TOOL_OPTIONS; java must run it with exactly
// the arguments given after the main class and without that variable. With
// no JDK (TG_TEST_JDK naming a JDK folder, or javac on PATH) it is skipped,
// saying so. No backend is run.
func TestJavaLaunchWithARealJDK(t *testing.T) {
	jdkBin := ""
	if home := os.Getenv("TG_TEST_JDK"); home != "" {
		jdkBin = filepath.Join(home, "bin")
	} else if javac, err := exec.LookPath("javac"); err == nil {
		jdkBin = filepath.Dir(javac)
	}
	exe := func(name string) string {
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		return filepath.Join(jdkBin, name)
	}
	for _, tool := range []string{"javac", "jar", "java"} {
		if st, err := os.Stat(exe(tool)); jdkBin == "" || err != nil || !st.Mode().IsRegular() {
			t.Skipf("no JDK found (set TG_TEST_JDK to a JDK folder, or put javac on PATH): %s is missing; the Java launch form is still tested with the fake in TestRdJavaLaunch", tool)
		}
	}
	work := t.TempDir()
	src := filepath.Join(work, "src", "tgtest")
	install := filepath.Join(work, "cli")
	bin, lib, classes := filepath.Join(install, "bin"), filepath.Join(install, "lib"), filepath.Join(work, "classes")
	for _, d := range []string{src, bin, lib, classes} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	code := "package tgtest;\npublic class Echo {\n  public static void main(String[] a) {\n" +
		"    System.out.println(\"args=\" + String.join(\"|\", a));\n" +
		"    System.out.println(\"opts=\" + System.getenv(\"JAVA_TOOL_OPTIONS\"));\n  }\n}\n"
	if err := os.WriteFile(filepath.Join(src, "Echo.java"), []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}
	env := withoutJavaEnvironment(runner.BuildEnv(append(append([]string(nil), runner.BaseEnv...), pack.JavaEnvironment...), nil))
	run := func(path string, args ...string) *runner.Result {
		t.Helper()
		res, err := runner.Run(context.Background(), runner.Spec{Path: path, Args: args, Env: env, Dir: work, Timeout: 2 * time.Minute, MaxOutput: 1 << 20})
		if err != nil || res.ExitCode != 0 {
			t.Fatalf("%s: %v %+v %s", filepath.Base(path), err, res, res.Stderr)
		}
		return res
	}
	t.Setenv("JAVA_TOOL_OPTIONS", "-Dinjected=1")
	run(exe("javac"), "-d", classes, filepath.Join(src, "Echo.java"))
	run(exe("jar"), "--create", "--file", filepath.Join(lib, "echo.jar"), "-C", classes, ".")
	wrapper := filepath.Join(bin, "cli")
	_ = os.WriteFile(wrapper, []byte("#!/bin/sh\n"), 0o755)
	java, lead, err := javaLaunch(&pack.JavaLaunch{WrapperDir: "bin", ClassPath: "lib", MainClass: "tgtest.Echo"}, wrapper, exe("java"))
	if err != nil {
		t.Fatal(err)
	}
	res := run(java, append(lead, "jobs", "list", "--name=@not-a-file", "%x%")...)
	out := strings.ReplaceAll(string(res.Stdout), "\r\n", "\n")
	if !strings.Contains(out, "args=jobs|list|--name=@not-a-file|%x%\n") || !strings.Contains(out, "opts=null\n") {
		t.Errorf("java printed %q", out)
	}
}

// TestShimsOnPathAreRefused: an interpreter or a program a backend needs on
// its PATH that resolves to a shim (a node.cmd ahead of node.exe on Windows,
// a #!/usr/bin/env bash script on Linux) is refused (D55).
func TestShimsOnPathAreRefused(t *testing.T) {
	shim, real := t.TempDir(), t.TempDir()
	if runtime.GOOS == "windows" {
		_ = os.WriteFile(filepath.Join(shim, "node.cmd"), []byte("@node.exe %*\r\n"), 0o755)
	} else {
		_ = os.WriteFile(filepath.Join(shim, "node"), []byte("#!/usr/bin/env bash\nexec /opt/node \"$@\"\n"), 0o755)
	}
	if _, err := fakebackend.Install(fakeExe, real, "node"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", shim+string(os.PathListSeparator)+real)
	p := &pack.Pack{Environment: pack.Environment{Path: []string{"node"}}}
	if _, _, err := findPathDirs(p, exec.LookPath, "when the core started"); err == nil || !strings.Contains(err.Error(), "D55") {
		t.Errorf("environment.path through a shim: %v", err)
	}
	// An entry script's interpreter that is not beside the wrapper comes
	// from PATH: here the shim, which resolve refuses (shellWrapper).
	wdir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(wdir, "dist"), 0o755)
	_ = os.WriteFile(filepath.Join(wdir, "dist", "index.js"), []byte("//\n"), 0o644)
	sc := &pack.Script{Interpreter: "node", Path: "dist/index.js"}
	sp := &pack.Pack{Executable: &pack.Executable{Script: pack.ScriptByPlatform{Windows: sc, Linux: sc}}}
	interp, _, err := hostexec.EntryScript(sp, filepath.Join(wdir, "cli"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(strings.ToLower(interp), strings.ToLower(shim)) || hostexec.ShellWrapper(interp) == "" {
		t.Errorf("the interpreter %s passed the shell guard", interp)
	}
	// With the real program first, both pass.
	t.Setenv("PATH", real+string(os.PathListSeparator)+shim)
	if _, _, err := findPathDirs(p, exec.LookPath, "when the core started"); err != nil {
		t.Errorf("the real node first: %v", err)
	}
}

// TestResultKeyHoldsTheCredential: the read cache's key changes with the
// connection's credential reference and with the time its secret was last
// set, so a changed credential never serves an old result.
func TestResultKeyHoldsTheCredential(t *testing.T) {
	t.Parallel()
	pl := &plan{ps: &packState{pack: &pack.Pack{ID: "fake"}}, cl: &call{tenant: &storage.Tenant{ID: "t"}, person: &storage.Person{ID: "p"}},
		parsed: &grammar.Request{Command: "cached"}, conn: &storage.Connection{ID: "c", CredentialRefID: "ref-1"}, limits: &policy.Effective{}}
	base := resultKey(pl, "")
	if resultKey(pl, "") != base {
		t.Fatal("the key is not stable")
	}
	if resultKey(pl, "2025-02-01T10:00:00Z") == base {
		t.Error("a rotated secret kept the key")
	}
	pl.conn.CredentialRefID = "ref-2"
	if resultKey(pl, "") == base {
		t.Error("another credential reference kept the key")
	}
}

// TestShellWrapperRefused: the core never starts a batch file or a script
// whose #! line names a shell (D55); rd's own launchers are both. A #! line
// naming node (npm's links on Linux) is not a shell.
func TestShellWrapperRefused(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for _, c := range []struct {
		name, content string
		shell         bool
	}{
		{"rd.bat", "@echo off\r\n", true},
		{"m365.CMD", "@node x.js %*\r\n", true},
		{"rd", "#!/bin/sh\nexec java -cp lib/* x \"$@\"\n", true},
		{"rd2", "#!/usr/bin/env bash\n", true},
		{"rd3", "#! /usr/bin/env -S dash -e\n", true},
		{"rd4", "#!/bin/busybox sh\n", true},
		{"csh", "#!/bin/csh -f\n", true},
		{"tcsh", "#!/usr/bin/tcsh\n", true},
		{"fish", "#!/usr/bin/env fish\n", true},
		{"mksh", "#!/bin/mksh\n", true},
		{"pwsh", "#!/usr/bin/env pwsh -NoProfile\n", true},
		{"powershell", "#!/usr/bin/powershell\n", true},
		{"env-S", "#!/usr/bin/env -S bash -e\n", true},
		{"env-Sjoined", "#!/usr/bin/env -Sbash\n", true},
		{"env-assign", "#!/usr/bin/env FOO=1 sh\n", true},
		{"env-i-u", "#!/usr/bin/env -i -u HOME BAR=2 zsh\n", true},
		{"crlf", "#!/bin/bash\r\n", true},
		{"x.ps1", "Write-Host hi\r\n", true},
		{"env-node", "#!/usr/bin/env FOO=1 node\n", false},
		{"python", "#!/usr/bin/python3\n", false},
		{"m365", "#!/usr/bin/env node\n", false},
		{"sf", "#!/usr/bin/env -S node --no-warnings\n", false},
		{"gcx", "\x7fELF\x02\x01\x01", false},
		{"empty", "", false},
	} {
		got := hostexec.ShellWrapper(write(c.name, c.content)) != ""
		if got != c.shell {
			t.Errorf("%s: refused %t, want %t", c.name, got, c.shell)
		}
	}
}
