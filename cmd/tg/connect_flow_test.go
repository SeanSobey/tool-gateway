package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/webui"
)

// Tests of the connect fixes: connect.yaml's
// answers (choice, names, skip), tg connect --log, tg --env before catalog,
// and the client's help. The "add more?" question is in
// TestConnectWizard.

// useConnectYAML writes connect.yaml into a new folder and points
// TG_CONNECT_CONFIG at it.
func useConnectYAML(t *testing.T, text string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), ConnectConfigFile)
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvConnectConfig, p)
	return p
}

func connectYAMLHead(envFile string) string {
	return fmt.Sprintf("schema: tg-connect/v0\nenv_files:\n  a: {path: %q}\npacks:\n", filepath.ToSlash(envFile))
}

const answersYAML = `  notes:
    "*":
      choice: 1
      names: [SVC, EXTRA]
      DEMO_SVC_USERNAME: {file: a, key: SVC_USER}
    dev: {choice: 2}
  consul:
    "*": {CONSUL_HTTP_TOKEN: skip}
    sit: {CONSUL_HTTP_TOKEN: {file: a, key: CONSUL_SIT}}
`

// TestConnectYAMLAnswersShape: connect.yaml's choice, names and skip are
// read per environment, the environment's own entry first, then "*"; a
// skipped variable is never read from a file; every wrong shape is refused
// when the file is read.
func TestConnectYAMLAnswersShape(t *testing.T) {
	t.Setenv(state.EnvHome, t.TempDir())
	good := connectYAMLHead(filepath.Join(t.TempDir(), "a.env")) + answersYAML
	useConnectYAML(t, good)
	cfg, err := loadConnectConfig()
	if err != nil {
		t.Fatal(err)
	}
	a := cfg.answers("notes", "", "uat")
	if a.choice == nil || *a.choice != 1 || strings.Join(a.names, ",") != "SVC,EXTRA" || !a.mapped["DEMO_SVC_USERNAME"] {
		t.Errorf("notes uat: %+v", a)
	}
	// The environment's own entry wins, its label's case aside (D83); what
	// it does not say comes from "*".
	if a := cfg.answers("notes", "", "DEV"); a.choice == nil || *a.choice != 2 || strings.Join(a.names, ",") != "SVC,EXTRA" {
		t.Errorf("notes DEV: %+v", a)
	}
	if a := cfg.answers("consul", "", "dev"); !a.skip["CONSUL_HTTP_TOKEN"] || a.mapped["CONSUL_HTTP_TOKEN"] {
		t.Errorf("consul dev: %+v", a)
	}
	if a := cfg.answers("consul", "", "sit"); a.skip["CONSUL_HTTP_TOKEN"] || !a.mapped["CONSUL_HTTP_TOKEN"] {
		t.Errorf("consul sit: %+v", a)
	}
	if src := cfg.sources("consul", "dev", []string{"CONSUL_HTTP_TOKEN"}); len(src) != 0 {
		t.Errorf("a skipped variable has a source: %+v", src)
	}
	if src := cfg.sources("consul", "sit", []string{"CONSUL_HTTP_TOKEN"}); len(src) != 1 || src[0].Key != "CONSUL_SIT" {
		t.Errorf("consul sit sources: %+v", src)
	}
	if !cfg.has("notes") || !cfg.has("consul") || cfg.has("glab") {
		t.Error("has")
	}
	var none *connectConfig
	if a := none.answers("consul", "", "dev"); a.choice != nil || len(a.skip) != 0 || none.has("consul") {
		t.Errorf("no connect.yaml: %+v", a)
	}

	for name, text := range map[string]string{
		"choice 0":        strings.Replace(good, "choice: 1", "choice: 0", 1),
		"choice negative": strings.Replace(good, "choice: 1", "choice: -1", 1),
		"choice text":     strings.Replace(good, "choice: 1", "choice: one", 1),
		"choice quoted":   strings.Replace(good, "choice: 1", `choice: "1"`, 1),
		"choice list":     strings.Replace(good, "choice: 1", "choice: [1]", 1),
		"names empty":     strings.Replace(good, "names: [SVC, EXTRA]", "names: []", 1),
		"names shape":     strings.Replace(good, "names: [SVC, EXTRA]", "names: [SVC, bad-name]", 1),
		"names twice":     strings.Replace(good, "names: [SVC, EXTRA]", "names: [SVC, SVC]", 1),
		"names scalar":    strings.Replace(good, "names: [SVC, EXTRA]", "names: SVC", 1),
		"names nested":    strings.Replace(good, "names: [SVC, EXTRA]", "names: [[SVC]]", 1),
		"skip misspelt":   strings.Replace(good, "CONSUL_HTTP_TOKEN: skip", "CONSUL_HTTP_TOKEN: skp", 1),
		"skip as a bool":  strings.Replace(good, "CONSUL_HTTP_TOKEN: skip", "CONSUL_HTTP_TOKEN: true", 1),
		"extra field":     strings.Replace(good, "{file: a, key: SVC_USER}", "{file: a, key: SVC_USER, extra: x}", 1),
		"unknown word":    strings.Replace(good, "dev: {choice: 2}", "dev: {login: 2}", 1),
		"twice":           strings.Replace(good, "      choice: 1\n", "      choice: 1\n      choice: 2\n", 1),
		"skip unnamed":    strings.Replace(good, "CONSUL_HTTP_TOKEN: skip", "consul_http_token: skip", 1),
	} {
		if text == good {
			t.Fatalf("%s: the replacement did not apply", name)
		}
		useConnectYAML(t, text)
		if _, err := loadConnectConfig(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// svcPlan is a plan of a pack with two logins, each named per instance
// (Notes's), and two places to keep the secret.
const svcPlan = `{"choices": [
    {"index": 0, "label": "User name and password, per instance", "variables": ["DEMO_<NAME>_USERNAME", "DEMO_<NAME>_PASSWORD"]},
    {"index": 1, "label": "API key, per instance", "variables": ["DEMO_<NAME>_API_KEY"]}],
  "providers": [{"provider": "volume_store", "default": true}, {"provider": "env_file", "default": false}]}`

// TestConnectYAMLAnswersGatherInputs: with connect.yaml's choice and names,
// a new connection's login and instance NAMEs are not asked; a choice the
// pack does not have, NAMEs for a login not named per instance, a choice for
// a pack with one login and skip for a required variable are refused before
// anything is asked.
func TestConnectYAMLAnswersGatherInputs(t *testing.T) {
	t.Setenv(state.EnvHome, t.TempDir())
	head := connectYAMLHead(filepath.Join(t.TempDir(), "a.env"))
	load := func(text string) *connectConfig {
		t.Helper()
		useConnectYAML(t, head+text)
		cfg, err := loadConnectConfig()
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	plan := func(text string) *obPlan {
		t.Helper()
		var p obPlan
		if err := json.Unmarshal([]byte(text), &p); err != nil {
			t.Fatal(err)
		}
		return &p
	}
	gather := func(cfg *connectConfig, p *obPlan, packID, env string, script []qa) (*connectRun, string, error) {
		t.Helper()
		sp := &scriptPrompter{t: t, script: script}
		var out bytes.Buffer
		r := &connectRun{deps: connectDeps{prompt: sp, now: time.Now}, out: &out, errOut: io.Discard, packID: packID, env: env, host: "svc.example.test", cfg: cfg}
		err := r.gatherInputs(p)
		if len(sp.script) > 0 {
			t.Errorf("not asked: %+v", sp.script)
		}
		return r, out.String(), err
	}

	cfg := load(answersYAML)
	r, out, err := gather(cfg, plan(svcPlan), "notes", "uat", []qa{{want: "Enter for the default", answer: ""}})
	if err != nil || r.choice == nil || *r.choice != 0 || r.provider != "volume_store" ||
		strings.Join(r.variables, " ") != "DEMO_SVC_USERNAME DEMO_SVC_PASSWORD DEMO_EXTRA_USERNAME DEMO_EXTRA_PASSWORD" ||
		!strings.Contains(out, "login: 1. User name and password, per instance (DEMO_<NAME>_USERNAME, DEMO_<NAME>_PASSWORD), as connect.yaml says") ||
		!strings.Contains(out, "instances: SVC, EXTRA, as connect.yaml says") {
		t.Errorf("uat: %v %+v %v\n%s", err, r, r.variables, out)
	}
	r, _, err = gather(cfg, plan(svcPlan), "notes", "dev", []qa{{want: "Enter for the default", answer: ""}})
	if err != nil || r.choice == nil || *r.choice != 1 || strings.Join(r.variables, " ") != "DEMO_SVC_API_KEY DEMO_EXTRA_API_KEY" {
		t.Errorf("dev: %v %+v %v", err, r, r.variables)
	}

	for _, c := range []struct {
		name, yaml, plan, pack, want string
	}{
		{"choice out of range", "  notes:\n    \"*\": {choice: 3}\n", svcPlan, "notes", "choice 3 is not one of the pack's logins (1 to 2"},
		{"choice, one login", "  planner:\n    \"*\": {choice: 1}\n", `{"variables": [{"name": "SVC_TOKEN", "required": true, "prompt": "key"}]}`, "planner",
			"choice 1, but the pack planner has one login"},
		{"names, no NAME", "  gcx:\n    \"*\": {names: [SVC]}\n",
			`{"choices": [{"index": 0, "label": "user", "variables": ["GRAFANA_USER", "GRAFANA_PASSWORD"]}, {"index": 1, "label": "token", "variables": ["GRAFANA_TOKEN"]}]}`,
			"gcx", "names, but the pack's login is not named per instance"},
		{"skip, required", "  planner:\n    \"*\": {SVC_TOKEN: skip}\n", `{"variables": [{"name": "SVC_TOKEN", "required": true, "prompt": "key"}]}`, "planner",
			"SVC_TOKEN: skip, but SVC_TOKEN is not an optional variable"},
		{"skip, unknown", "  consul:\n    \"*\": {CONSUL_TOKEN: skip}\n", `{"variables": [{"name": "CONSUL_HTTP_TOKEN", "required": false, "prompt": "token"}]}`, "consul",
			"CONSUL_TOKEN is not an optional variable"},
	} {
		_, _, err := gather(load(c.yaml), plan(c.plan), c.pack, "dev", nil)
		if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), ConnectConfigFile) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	// NAMEs with a choice of a login that has none: refused too.
	mixed := `{"choices": [{"index": 0, "label": "per instance", "variables": ["DEMO_<NAME>_API_KEY"]}, {"index": 1, "label": "one", "variables": ["SVC_KEY"]}],
	  "providers": [{"provider": "volume_store", "default": true}]}`
	if _, _, err := gather(load("  notes:\n    \"*\": {choice: 2, names: [SVC]}\n"), plan(mixed), "notes", "dev", nil); err == nil ||
		!strings.Contains(err.Error(), "not named per instance") {
		t.Errorf("names with a login without NAMEs: %v", err)
	}
	// Without connect.yaml, both are asked as before.
	r, _, err = gather(nil, plan(svcPlan), "notes", "dev", []qa{
		{want: "number: ", answer: "1"},
		{want: "Enter for the default", answer: ""},
		{want: "the NAME of each instance", answer: "SVC"},
	})
	if err != nil || strings.Join(r.variables, " ") != "DEMO_SVC_USERNAME DEMO_SVC_PASSWORD" {
		t.Errorf("no connect.yaml: %v %v", err, r.variables)
	}
}

// TestConnectYAMLSkipAndLog, on the fake pack with an optional token in a
// docker-mode core:
//
//   - dev: connect.yaml says skip, so the optional question is not asked and
//     the connection goes without the token; with --log, the steps are in the
//     file, and a refused answer's reason is on the terminal only.
//   - sit: connect.yaml maps the token, so it is given without the y question
//     and read from the env file on the person's yes.
//   - uat: a choice for a pack with one login is refused before anything
//     changes, and the tg: line is in the log.
//   - --all: the same refusal before the first entry runs ("Nothing was
//     run."), nothing asked or set up.
//   - --log naming a folder is refused.
//
// No secret is in any output, the log or a file.
func TestConnectYAMLSkipAndLog(t *testing.T) {
	e := newConnectEnvWith(t, true)
	envFile := filepath.Join(t.TempDir(), "team.env")
	if err := os.WriteFile(envFile, []byte("FAKE_SIT="+connectToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	useConnectYAML(t, connectYAMLHead(envFile)+"  fake:\n    \"*\": {FAKE_TOKEN: skip}\n    sit: {FAKE_TOKEN: {file: a, key: FAKE_SIT}}\n    uat: {choice: 1}\n")
	logFile := filepath.Join(t.TempDir(), "connect.log")
	var texts []string

	code, out, errOut, p := e.connect([]qa{
		{want: "upstream host", answer: fakebackend.Host},
		{want: "whitelist which repository?", answer: "*"},
		{want: "whitelist which repository?", answer: "2"},
		{want: "whitelist which group?", answer: ""},
	}, "fake", "--env", "dev", "--log", logFile)
	texts = append(texts, out, errOut, strings.Join(p.asked, "\n"))
	if code != 0 || !strings.Contains(out, "FAKE_TOKEN (optional): gone without, as connect.yaml says (skip)") ||
		!strings.Contains(flat(out), "credential not_needed") || !strings.Contains(flat(out), "fake dev connected") {
		t.Fatalf("dev: %d\n%s\n%s\n%s", code, out, errOut, e.logs.String())
	}
	log := string(mustRead(t, logFile))
	for _, want := range []string{"== plan", "gone without, as connect.yaml says", "== apply with the picks", "== verify", "healthy on g/repo-2"} {
		if !strings.Contains(log, want) {
			t.Errorf("the log lacks %q:\n%s", want, log)
		}
	}
	// Every line printed is in the log, but a refused answer's reason, which
	// may quote the answer, is on the terminal only.
	for _, line := range strings.Split(out+errOut, "\n") {
		if line != "" && !strings.Contains(line, "a bare * is not allowed") && !strings.Contains(log, line) {
			t.Errorf("the log lacks the line %q", line)
		}
	}
	if !strings.Contains(errOut, "a bare * is not allowed") || strings.Contains(log, "a bare * is not allowed") {
		t.Errorf("the log against the terminal:\nlog:\n%s\nout:\n%s\nerr:\n%s", log, out, errOut)
	}

	code, out, errOut, p = e.connect([]qa{
		{want: "upstream host", answer: fakebackend.Host},
		{want: "Enter for " + day(30), answer: ""},
		{want: "read FAKE_TOKEN from FAKE_SIT in env file a", answer: "y"},
		{want: "whitelist which repository?", answer: "2"},
		{want: "whitelist which group?", answer: ""},
	}, "fake", "--env", "sit", "--log", logFile)
	texts = append(texts, out, errOut, strings.Join(p.asked, "\n"))
	if code != 0 || !strings.Contains(out, "FAKE_TOKEN (optional): given, from the env file connect.yaml maps") ||
		!strings.Contains(out, "FAKE_TOKEN: set") || !strings.Contains(flat(out), "fake sit connected") || strings.Contains(strings.Join(p.asked, "\n"), "y to give it") {
		t.Errorf("sit: %d\n%s\n%s", code, out, errOut)
	}

	code, out, errOut, p = e.connect(nil, "fake", "--env", "uat", "--log", logFile)
	texts = append(texts, out, errOut)
	const refusal = "packs.fake: choice 1, but the pack fake has one login, not several to choose from"
	if code != exitFailed || !strings.Contains(errOut, "tg: ") || !strings.Contains(errOut, refusal) || strings.Contains(out, "== apply") {
		t.Errorf("uat: %d\n%s\n%s", code, out, errOut)
	}
	log = string(mustRead(t, logFile))
	if !strings.Contains(log, refusal) || !strings.Contains(flat(log), "fake dev connected") || !strings.Contains(flat(log), "fake sit connected") {
		t.Errorf("the log after three runs:\n%s", log)
	}

	hosts := writeHosts(t, "schema: tg-hosts/v0\nconnections:\n  - {pack: fake, env: prod, host: "+fakebackend.Host+"}\n  - {pack: fake, env: uat, host: "+fakebackend.Host+"}\n")
	code, out, errOut, _ = e.connect(nil, "--all", "--hosts", hosts, "--log", logFile)
	texts = append(texts, out, errOut)
	if code != exitFailed || out != "" || !strings.Contains(errOut, "fake in uat on "+fakebackend.Host+": ") || !strings.Contains(errOut, refusal) ||
		!strings.Contains(errOut, "Nothing was run.") {
		t.Errorf("--all: %d\n%s\n%s", code, out, errOut)
	}
	noTerm := connectDeps{terminal: func() bool { return false }, prompt: &scriptPrompter{t: t}, now: time.Now}
	var sOut, sErr bytes.Buffer
	// One line per connection: dev and sit only.
	if code := connectMain([]string{"--status", "fake"}, &sOut, &sErr, noTerm); code != 0 || !strings.Contains(flat(sOut.String()), "fake sit connected") ||
		strings.Contains(sOut.String(), "uat") || strings.Contains(sOut.String(), "prod") {
		t.Errorf("uat and prod were changed: %d\n%s\n%s", code, sOut.String(), sErr.String())
	}
	log = string(mustRead(t, logFile))
	if !strings.Contains(log, "Nothing was run.") {
		t.Errorf("the log lacks the --all refusal:\n%s", log)
	}
	texts = append(texts, log)

	if code, out, errOut, _ := e.connect(nil, "fake", "--env", "dev", "--log", t.TempDir()); code != exitFailed || out != "" ||
		!strings.Contains(errOut, "--log: ") || !strings.Contains(errOut, "not a regular file") {
		t.Errorf("--log on a folder: %d\n%s\n%s", code, out, errOut)
	}
	if code, _, errOut, _ := e.connect(nil, "fake", "--env", "dev", "--log", ""); code != exitUsage || !strings.Contains(errOut, "--log needs a value") {
		t.Errorf("--log empty: %d %s", code, errOut)
	}
	e.noSecrets([]string{connectToken}, texts...)
}

// TestConnectLogFile: --log opens its file first and then checks it, so
// a folder, a link (to a file or to nothing) and a device are refused, and
// what a link points at is never written; a regular file is appended to.
func TestConnectLogFile(t *testing.T) {
	dir := t.TempDir()
	refused := func(what, path string) {
		t.Helper()
		if lf, err := openConnectLog(path, io.Discard); err == nil {
			lf.close()
			t.Errorf("%s: opened", what)
		} else if !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("%s: %v", what, err)
		}
	}
	refused("a folder", dir)
	if runtime.GOOS == "windows" {
		refused("the null device", "NUL")
	} else {
		refused("the null device", "/dev/null")
	}

	target := filepath.Join(dir, "target.log")
	if err := os.WriteFile(target, []byte("kept\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.log")
	if err := os.Symlink(target, link); err != nil {
		t.Logf("no symbolic link here (%v): the link cases are not run", err)
	} else {
		refused("a link to a file", link)
		if got := string(mustRead(t, target)); got != "kept\n" {
			t.Errorf("the link's target was written: %q", got)
		}
		dangling := filepath.Join(dir, "dangling.log")
		if err := os.Symlink(filepath.Join(dir, "nowhere.log"), dangling); err != nil {
			t.Fatal(err)
		}
		refused("a link to nothing", dangling)
	}

	// A regular file: created, then appended to.
	path := filepath.Join(dir, "connect.log")
	for _, line := range []string{"one\n", "two\n"} {
		lf, err := openConnectLog(path, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		teeWriter{w: io.Discard, log: lf}.Write([]byte(line))
		lf.close()
	}
	if got := string(mustRead(t, path)); got != "one\ntwo\n" {
		t.Errorf("the log holds %q", got)
	}
}

// TestGlobalEnvBeforeCatalog: tg --env E catalog ... is tg
// catalog ... --env E, for describe and search; given both ways it is
// refused as given twice; tg's other own words refuse --env before them
// with a message of tg's own, not the core's "no pack has the command
// word".
func TestGlobalEnvBeforeCatalog(t *testing.T) {
	newConnectEnv(t)
	tg := func(args ...string) (int, string, string) {
		var out, errOut bytes.Buffer
		code := run(args, &out, &errOut)
		return code, out.String(), errOut.String()
	}
	results := map[string]string{}
	for _, env := range []string{"dev", "nosuch"} {
		for _, words := range [][]string{{"describe", "fake", "echo"}, {"search"}} {
			c1, o1, e1 := tg(append([]string{"--env", env, "catalog"}, words...)...)
			c2, o2, e2 := tg(append(append([]string{"catalog"}, words...), "--env", env)...)
			if c1 != c2 || o1 != o2 || e1 != e2 || strings.Contains(e1, "no pack has the command word") {
				t.Errorf("--env %s before and after catalog %v:\n%d %s %s\n%d %s %s", env, words, c1, o1, e1, c2, o2, e2)
			}
			results[env+" "+words[0]] = fmt.Sprint(c1, o1, e1)
		}
	}
	// The environment reached the core: dev and an unknown one differ.
	if results["dev describe"] == results["nosuch describe"] {
		t.Errorf("describe answers the same for dev and an unknown environment: %s", results["dev describe"])
	}
	if code, _, errOut := tg("--env", "dev", "catalog", "describe", "fake", "echo", "--env", "dev"); code != exitUsage || !strings.Contains(errOut, "--env given twice") {
		t.Errorf("--env both ways: %d %s", code, errOut)
	}
	if code, out, _ := tg("--env", "dev", "catalog", "--help"); code != 0 || !strings.Contains(out, "tg catalog describe") {
		t.Errorf("--env dev catalog --help: %d %s", code, out)
	}
	for _, word := range []string{"connect", "simulate", "whoami"} {
		if code, _, errOut := tg("--env", "dev", word); code != exitUsage || !strings.Contains(errOut, word+" is tg's own command, not a pack's") ||
			strings.Contains(errOut, "no pack has") {
			t.Errorf("--env dev %s: %d %s", word, code, errOut)
		}
	}
}

// TestClientHelp: tg core --help prints a line for each
// of start, stop and status; tg ui --help says whether this binary has the
// admin UI; tg connect, catalog and tools print their usage on --help.
func TestClientHelp(t *testing.T) {
	// Nothing here reaches a core; a throwaway state folder all the same.
	t.Setenv(state.EnvHome, t.TempDir())
	tg := func(args ...string) (int, string, string) {
		var out, errOut bytes.Buffer
		code := run(args, &out, &errOut)
		return code, out.String(), errOut.String()
	}
	for _, h := range []string{"--help", "-h", "help"} {
		code, out, errOut := tg("core", h)
		if code != 0 || errOut != "" || !strings.Contains(out, "usage: tg core start|stop|status") {
			t.Errorf("core %s: %d %s %s", h, code, out, errOut)
		}
		for _, line := range []string{"\n  start ", "\n  stop ", "\n  status "} {
			if !strings.Contains(out, line) {
				t.Errorf("core %s lacks %q:\n%s", h, line, out)
			}
		}
	}
	for _, args := range [][]string{{"core"}, {"core", "restart"}, {"core", "start", "now"}} {
		if code, out, errOut := tg(args...); code != exitUsage || out != "" || !strings.Contains(errOut, "tg: usage: tg core start|stop|status") || !strings.Contains(errOut, "  status ") {
			t.Errorf("%v: %d %s %s", args, code, out, errOut)
		}
	}
	want := "built without the admin UI"
	if _, built := webui.Embedded(); built {
		want = "built with the admin UI"
	}
	for _, h := range []string{"--help", "-h", "help"} {
		if code, out, _ := tg("ui", h); code != 0 || !strings.Contains(out, "usage: tg ui [--no-browser]") || !strings.Contains(out, want) {
			t.Errorf("ui %s: %d %s", h, code, out)
		}
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"connect", "--help"}, "--log FILE"},
		{[]string{"catalog", "--help"}, "tg catalog search"},
		{[]string{"tools", "--help"}, "Usage: tg tools sync"},
	} {
		if code, out, _ := tg(c.args...); code != 0 || !strings.Contains(out, c.want) {
			t.Errorf("%v: %d %s", c.args, code, out)
		}
	}
}
