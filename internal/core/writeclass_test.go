package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/config"
	"github.com/SeanSobey/tool-gateway/internal/credential"
	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/packfixture"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// The core's write class (decisions D146 to D149, D144), on the wr fixture pack (internal/packfixture) run by the fake
// backend: its mr create prints a merge request's URL from GITLAB_HOST and
// the --repo it was given, or what the title names (fakebackend.MRByTitle).

// wrHost is the host of the wr test connections, which the fake prints in
// the URL.
const wrHost = "gitlab.example.test"

// wrOptions shape the wr test pack and its core.
type wrOptions struct {
	off     bool // config.yaml's writes.enabled leaves wr out
	envs    bool // the repository kind has environments
	timeout int  // the pack's timeout_seconds; 0 is 20
	policy  string
	// extraGrammar is appended to the fixture's grammar: more commands.
	extraGrammar string
}

// wrPackYAML is the wr pack run by the fake backend, with GITLAB_HOST from
// the connection, the merge request id 7, the mode from the title, and the
// file the fake records what it received in.
func wrPackYAML(o wrOptions, record string) string {
	timeout := o.timeout
	if timeout == 0 {
		timeout = 20
	}
	return fmt.Sprintf(`schema: tg-pack/v0
id: wr
title: Writes
adapter: cli
command: wr
executable:
  windows: fakebk.exe
  linux: fakebk
  version:
    args: ["--version"]
    pattern: 'fakebk (\d+\.\d+\.\d+)'
targets:
  - kind: repository
    has_environments: %[1]t
  - kind: site
    has_environments: %[1]t
  - kind: project
    parent: site
  - kind: page
    parent: site
    format: confluence-id
connection:
  host:
    env: GITLAB_HOST
  credential:
    host: {}
environment:
  set:
    FAKEBK_MR: %q
    FAKEBK_MR_IID: "7"
    FAKEBK_RECORD: %q
limits:
  timeout_seconds: %d
  max_output_bytes: 100000
  concurrency: 2
grammars:
  - file: grammar.yaml
    versions: ">=1.0.0 <2.0.0"
tests:
  - tests.yaml
`, o.envs, fakebackend.MRByTitle, filepath.ToSlash(record), timeout)
}

// newWrEnv starts a core with the fake pack and the wr pack, with wr's
// writes on unless o.off. No connection is added.
func newWrEnv(t *testing.T, o wrOptions) *env {
	t.Helper()
	dir := t.TempDir()
	packs := filepath.Join(dir, "packs")
	if err := fakebackend.WritePack(packs, fakebackend.PackOptions{HasEnvironments: o.envs}); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{"pack.yaml": wrPackYAML(o, filepath.Join(dir, "record.json"))}
	if o.extraGrammar != "" {
		files["grammar.yaml"] = packfixture.WritesGrammarYAML + o.extraGrammar
	}
	if _, err := packfixture.WriteWrites(packs, files); err != nil {
		t.Fatal(err)
	}
	var cfg []string
	if !o.off {
		cfg = append(cfg, "writes:\n  enabled: [wr]")
	}
	if err := fakebackend.WriteConfig(dir, packs, cfg...); err != nil {
		t.Fatal(err)
	}
	if o.policy != "" {
		if err := fakebackend.WritePolicy(dir, o.policy); err != nil {
			t.Fatal(err)
		}
	}
	e := &env{t: t, dir: dir, packs: packs}
	e.start(nil)
	e.tenant = e.core.LocalPerson().DefaultTenantID
	return e
}

// wrRecord is what the fake's mr create last received.
func (e *env) wrRecord() fakebackend.Echo {
	e.t.Helper()
	data, err := os.ReadFile(filepath.Join(e.dir, "record.json"))
	if err != nil {
		e.t.Fatal(err)
	}
	var echo fakebackend.Echo
	if err := json.Unmarshal(data, &echo); err != nil {
		e.t.Fatal(err)
	}
	return echo
}

// wrCommandID is the catalog id of a wr command.
func (e *env) wrCommandID(path string) string {
	e.t.Helper()
	var cmds struct {
		Items []struct{ ID, Path string } `json:"items"`
	}
	if err := json.Unmarshal(e.apiOK(alex, http.StatusOK, "GET", "/tenants/"+e.tenant+"/commands?pack_id=wr", nil), &cmds); err != nil {
		e.t.Fatal(err)
	}
	for _, c := range cmds.Items {
		if c.Path == path {
			return c.ID
		}
	}
	e.t.Fatalf("no wr command %q", path)
	return ""
}

// wrSwitch is the path of a wr command's switch in the tenant.
func (e *env) wrSwitch(path string) string {
	return "/tenants/" + e.tenant + "/command-settings/wr/" + strings.ReplaceAll(path, " ", "%20")
}

// wrReadyToWrite reviews and enables mr list and mr create, gives the
// tenant a read and a write entry for group/project and the platform a
// write ceiling group/*, and allows "wr *" at the tenant. The platform
// allows "wr *" from its first version. No rule names mr create.
func (e *env) wrReadyToWrite() {
	e.t.Helper()
	for _, path := range []string{"mr list", "mr create"} {
		e.apiOK(alex, http.StatusOK, "POST", "/commands/"+e.wrCommandID(path)+"/review", map[string]string{})
	}
	e.apiOK(alex, http.StatusOK, "PUT", e.wrSwitch("mr list"), map[string]any{"enabled": true})
	e.apiOK(alex, http.StatusOK, "PUT", e.wrSwitch("mr create"), map[string]any{"enabled": true, "reason": reason("open merge requests")})
	e.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+e.tenant+"/policy/whitelist", wrEntry("group/project", storage.AccessRead))
	e.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+e.tenant+"/policy/whitelist", wrEntry("group/project", storage.AccessWrite))
	e.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/whitelist", wrEntry("group/*", storage.AccessWrite))
	e.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+e.tenant+"/policy/rules", ruleBody("allow", "wr", "*"))
}

func wrEntry(pattern, access string) map[string]any {
	return map[string]any{"pack_id": "wr", "target_kind": "repository", "pattern": pattern, "access": access, "reason": reason("whitelist " + pattern)}
}

// wrCreate runs mr create on group/project with a title (the fake's mode)
// and a description.
func (e *env) wrCreate(title, description string) *wire.ExecResponse {
	e.t.Helper()
	args := []string{"wr", "mr", "create", "-R", "group/project", "-t", title, "-s", "feature/x"}
	if description != "" {
		args = append(args, "-d", description)
	}
	return e.exec(args...)
}

// helpLists reports whether wr's help lists a command.
func (e *env) helpLists(path string) bool {
	e.t.Helper()
	r := e.call(wire.PathHelp, []string{"wr"}, nil)
	return strings.Contains(string(r.Stdout), path)
}

// TestWriteClassRules (D146): with wr's writes on, mr create reviewed and
// enabled and write entries everywhere, a write runs only with an allow
// that names it exactly at every layer: "*", "mr *", or an exact allow at
// the platform only is denied (121, source policy); exact at both runs;
// "deny *" beats the exact allow. Help (D58) lists mr create exactly when
// exec would run it. The read beside it runs under "*" throughout until
// the deny.
func TestWriteClassRules(t *testing.T) {
	t.Parallel()
	e := newWrEnv(t, wrOptions{})
	e.packConnection("wr", wrHost, "")
	e.wrReadyToWrite()
	tp := "/tenants/" + e.tenant

	denied := func(step, layer string) {
		t.Helper()
		r := e.wrCreate("T", "")
		rec := e.lastRecord()
		if r.ExitCode != wire.ExitDenied || len(r.Stdout) != 0 || rec.DecisionSource != policy.SourcePolicy ||
			!strings.Contains(rec.DecisionReason, "the "+layer+" policy") || rec.ResultRef != "" {
			t.Errorf("%s: %s; %s %s %q", step, brief(r), rec.Decision, rec.DecisionSource, rec.DecisionReason)
		}
		if e.helpLists("mr create") {
			t.Errorf("%s: help lists mr create", step)
		}
	}
	read := func(step string) {
		t.Helper()
		if r := e.exec("wr", "mr", "list", "-R", "group/project"); r.ExitCode != 0 {
			t.Errorf("%s: the read: %s", step, brief(r))
		}
	}

	denied("star at both", "platform")
	read("star at both")
	e.apiOK(alex, http.StatusCreated, "POST", tp+"/policy/rules", ruleBody("allow", "wr", "mr *"))
	denied("mr star at the tenant", "platform")
	e.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/rules", ruleBody("allow", "wr", "mr create"))
	denied("exact at the platform only", "tenant")
	read("exact at the platform only")

	e.apiOK(alex, http.StatusCreated, "POST", tp+"/policy/rules", ruleBody("allow", "wr", "mr create"))
	r := e.wrCreate("T", "")
	rec := e.lastRecord()
	if r.ExitCode != 0 || rec.Decision != execlog.Allow || rec.ResultRef != "group/project!7" {
		t.Fatalf("exact at both: %s; %s %q ref %q", brief(r), rec.Decision, rec.DecisionReason, rec.ResultRef)
	}
	if !e.helpLists("mr create") {
		t.Error("exact at both: help does not list mr create")
	}

	e.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/rules", ruleBody("deny", "wr", "*"))
	r = e.wrCreate("T", "")
	rec = e.lastRecord()
	if r.ExitCode != wire.ExitDenied || !strings.Contains(rec.DecisionReason, "the platform policy denies wr mr create") {
		t.Errorf("deny star: %s; %q", brief(r), rec.DecisionReason)
	}
}

// TestWriteClassRuns: what a write that runs leaves (D146, D149): the
// backend gets the rebuilt list (--head from --repo, --yes, the description
// with its line feed and tab intact) on a closed standard input; the
// execution's arguments hold "[content: N bytes]" where the description
// was, its content column the flag, byte count and digest, and its
// result_ref and result_url what the one URL said; request_hash covers the
// text. A description that starts with a dash is logged joined to its flag.
func TestWriteClassRuns(t *testing.T) {
	t.Parallel()
	e := newWrEnv(t, wrOptions{})
	e.packConnection("wr", wrHost, "")
	e.wrReadyToWrite()
	e.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/rules", ruleBody("allow", "wr", "mr create"))
	e.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+e.tenant+"/policy/rules", ruleBody("allow", "wr", "mr create"))

	text := "First line.\n\n\t- an item\nSecond line."
	r := e.wrCreate("T", text)
	rec := e.lastRecord()
	url := "https://" + wrHost + "/group/project/-/merge_requests/7"
	if r.ExitCode != 0 || string(r.Stdout) != url+"\n" {
		t.Fatalf("%s", brief(r))
	}
	got := e.wrRecord()
	want := []string{"mr", "create", "--head", "group/project", "--yes", "--repo", "group/project", "--title", "T", "--description", text, "--source-branch", "feature/x"}
	if !slices.Equal(got.Args, want) {
		t.Errorf("the backend received %q\nwant %q", got.Args, want)
	}
	if got.Stdin != "eof" || got.Env["GITLAB_HOST"] != wrHost {
		t.Errorf("stdin %q, GITLAB_HOST %q", got.Stdin, got.Env["GITLAB_HOST"])
	}
	sum := sha256.Sum256([]byte(text))
	placeholder := fmt.Sprintf("[content: %d bytes]", len(text))
	if rec.ResultRef != "group/project!7" || rec.ResultURL != url || rec.Operation != "write" ||
		!slices.Equal(rec.Content, []storage.ContentValue{{Flag: "--description", Bytes: len(text), SHA256: "sha256:" + hex.EncodeToString(sum[:])}}) {
		t.Errorf("record: ref %q url %q content %+v", rec.ResultRef, rec.ResultURL, rec.Content)
	}
	if i := slices.Index(rec.Arguments, "--description"); i < 0 || i+1 >= len(rec.Arguments) || rec.Arguments[i+1] != placeholder {
		t.Errorf("arguments %q", rec.Arguments)
	}
	for _, a := range rec.Arguments {
		if strings.Contains(a, "line") || strings.Contains(a, "item") {
			t.Errorf("the description's text is in the arguments: %q", rec.Arguments)
		}
	}
	// request_hash covers the text: another description, another hash.
	hash := rec.RequestHash
	e.wrCreate("T", text+"!")
	if other := e.lastRecord(); other.RequestHash == hash || other.RequestHash == "" || !slices.Contains(other.Arguments, fmt.Sprintf("[content: %d bytes]", len(text)+1)) {
		t.Errorf("another description: hash %q (was %q), arguments %q", other.RequestHash, hash, other.Arguments)
	}

	// The same through the caller's own history (GET /me/executions).
	var page struct {
		Items []admin.ExecutionView `json:"items"`
	}
	e.meRead(e.sessionToken(alex), "GET", "/me/executions?limit=5", nil, &page)
	found := false
	for _, it := range page.Items {
		if it.ID == rec.ID {
			found = true
			if it.ResultRef == nil || *it.ResultRef != "group/project!7" || it.ResultURL == nil || *it.ResultURL != url || len(it.Content) != 1 {
				t.Errorf("the view %+v", it)
			}
		}
	}
	if !found {
		t.Error("the write is not in the caller's history")
	}

	// A description that starts with a dash is joined to its flag.
	e.wrCreate("T", "- an item")
	if rec := e.lastRecord(); !slices.Contains(rec.Arguments, "--description=[content: 9 bytes]") || len(rec.Content) != 1 {
		t.Errorf("a joined description: %q %+v", rec.Arguments, rec.Content)
	}
	// No description: no content.
	e.wrCreate("T", "")
	if rec := e.lastRecord(); rec.Content != nil || rec.ResultRef != "group/project!7" {
		t.Errorf("no description: %+v %q", rec.Content, rec.ResultRef)
	}
}

// TestWriteClassOperationDrift (D146, review): when the catalog
// row says a command is a read but the connection's grammar parses a write
// (a row from before the loader refused such drift), the command is denied
// (source command_setting) and told to be reviewed again; help, the catalog
// and the simulator say the same (D58).
func TestWriteClassOperationDrift(t *testing.T) {
	t.Parallel()
	e := newWrEnv(t, wrOptions{})
	e.packConnection("wr", wrHost, "")
	e.wrReadyToWrite()
	e.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/rules", ruleBody("allow", "wr", "mr create"))
	e.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+e.tenant+"/policy/rules", ruleBody("allow", "wr", "mr create"))
	if r := e.wrCreate("T", ""); r.ExitCode != 0 {
		t.Fatalf("before the drift: %s", brief(r))
	}
	e.rawExec(`UPDATE command SET operation = 'read' WHERE pack_id = 'wr' AND path = 'mr create'`)
	r := e.wrCreate("T", "")
	rec := e.lastRecord()
	if r.ExitCode != wire.ExitDenied || rec.DecisionSource != execlog.SourceCommandSetting ||
		rec.DecisionReason != "command_setting: wr mr create is a write here but a read in the catalog" ||
		!strings.Contains(messages(r), "denied: wr mr create is a write under this connection's grammar but a read in the catalog, which is what was reviewed and enabled; a platform administrator reviews it again with: tg admin command review wr mr create") {
		t.Errorf("drift: %s; %s %q", brief(r), rec.DecisionSource, rec.DecisionReason)
	}
	if e.helpLists("mr create") {
		t.Error("help lists the drifted command")
	}
	res := e.simulate(alex, e.tenant, admin.SimulateInput{Args: []string{"wr", "mr", "create", "-R", "group/project", "-t", "T", "-s", "feature/x"}})
	if res.WouldRun || res.DecisionSource != execlog.SourceCommandSetting {
		t.Errorf("the simulator: %+v", res)
	}
	// The read beside it is untouched.
	if r := e.exec("wr", "mr", "list", "-R", "group/project"); r.ExitCode != 0 {
		t.Errorf("the read: %s", brief(r))
	}
}

// TestWriteClassResults: the core takes result_ref and result_url only
// from exit 0 with standard output exactly the one URL the template
// expects; anything else leaves both empty and the output as it is.
func TestWriteClassResults(t *testing.T) {
	t.Parallel()
	e := newWrEnv(t, wrOptions{})
	e.packConnection("wr", wrHost, "")
	e.wrReadyToWrite()
	e.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/rules", ruleBody("allow", "wr", "mr create"))
	e.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+e.tenant+"/policy/rules", ruleBody("allow", "wr", "mr create"))
	for _, c := range []struct {
		mode string
		exit int
		ref  bool
	}{
		{"good", 0, true},
		{fakebackend.MROtherHost, 0, false},
		{fakebackend.MROtherProject, 0, false},
		{fakebackend.MRTwoLines, 0, false},
		{fakebackend.MRANSI, 0, false},
		{fakebackend.MRNoURL, 0, false},
		{fakebackend.MRQuery, 0, false},
		{fakebackend.MRUser, 0, false},
		{fakebackend.MRHTTP, 0, false},
		{fakebackend.MRBigID, 0, false},
		{fakebackend.MRFail, 1, false},
	} {
		r := e.wrCreate(c.mode, "")
		rec := e.lastRecord()
		if r.ExitCode != c.exit || (rec.ResultRef != "") != c.ref || (rec.ResultURL != "") != c.ref {
			t.Errorf("%s: %s; ref %q url %q", c.mode, brief(r), rec.ResultRef, rec.ResultURL)
		}
		if c.exit == 0 && len(r.Stdout) == 0 {
			t.Errorf("%s: the output was not returned", c.mode)
		}
		if c.mode == fakebackend.MRANSI && !strings.Contains(string(r.Stdout), "\x1b[32m") {
			t.Errorf("%s: the output was changed: %q", c.mode, r.Stdout)
		}
	}
}

// TestWriteClassTimeout: a write stopped by its time limit answers with the
// gateway's message that what it was making may exist, naming the read the
// pack's result block gives on the write's target; no result is taken.
func TestWriteClassTimeout(t *testing.T) {
	e := newWrEnv(t, wrOptions{timeout: 1})
	e.packConnection("wr", wrHost, "")
	e.wrReadyToWrite()
	e.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/rules", ruleBody("allow", "wr", "mr create"))
	e.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+e.tenant+"/policy/rules", ruleBody("allow", "wr", "mr create"))
	r := e.wrCreate(fakebackend.MRSlow, "")
	rec := e.lastRecord()
	want := "wr mr create was stopped before it finished, so what it was making may exist: check with tg wr mr list on repository group/project before running it again"
	if r.ExitCode != wire.ExitLimited || rec.Status != execlog.StatusTimeout || !strings.Contains(messages(r), want) || rec.ResultRef != "" {
		t.Errorf("%s; status %s", brief(r), rec.Status)
	}
}

// TestMayExistMessage: with no check_with the message names no command.
func TestMayExistMessage(t *testing.T) {
	t.Parallel()
	p := &pack.Pack{Command: "wr"}
	cmd := &pack.Command{Path: "mr create", Result: &pack.Result{StdoutURL: "/{repo}/{id}", Ref: "{repo}!{id}"}}
	if got := mayExistMessage(p, cmd, nil); got != "wr mr create was stopped before it finished, so what it was making may exist: check before running it again" {
		t.Errorf("%q", got)
	}
}

// TestWriteResultOf: resultOf's checks on standard output, on the wr
// fixture's template.
func TestWriteResultOf(t *testing.T) {
	t.Parallel()
	g, err := wrGrammar(t)
	if err != nil {
		t.Fatal(err)
	}
	cmd := g.FindCommand("mr create")
	parsed, err := grammar.ParseWith(g, []string{"mr", "create", "-R", "group/sub/project", "-t", "T", "-s", "a"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	const base = "https://gitlab.example.test/group/sub/project/-/merge_requests/"
	for _, c := range []struct {
		name, out, host, ref string
	}{
		{"good", base + "42\n", wrHost, "group/sub/project!42"},
		{"no line feed", base + "42", wrHost, "group/sub/project!42"},
		{"CRLF", base + "42\r\n", wrHost, "group/sub/project!42"},
		{"host case", "https://GitLab.Example.Test/group/sub/project/-/merge_requests/42\n", wrHost, "group/sub/project!42"},
		{"connection host in capitals", base + "42\n", "GITLAB.EXAMPLE.TEST", "group/sub/project!42"},
		{"ten digits", base + "1234567890\n", wrHost, "group/sub/project!1234567890"},
		{"eleven digits", base + "12345678901\n", wrHost, ""},
		{"no id", base + "\n", wrHost, ""},
		{"a letter in the id", base + "4a\n", wrHost, ""},
		{"a sign", base + "-1\n", wrHost, ""},
		{"another host", "https://gitlab.example.org/group/sub/project/-/merge_requests/42\n", wrHost, ""},
		{"a host that ends like it", "https://evilgitlab.example.test/group/sub/project/-/merge_requests/42\n", wrHost, ""},
		{"a port", "https://gitlab.example.test:8443/group/sub/project/-/merge_requests/42\n", wrHost, ""},
		{"another project", "https://gitlab.example.test/group/other/-/merge_requests/42\n", wrHost, ""},
		{"project in other case", "https://gitlab.example.test/Group/Sub/Project/-/merge_requests/42\n", wrHost, ""},
		{"a parent project", "https://gitlab.example.test/group/sub/-/merge_requests/42\n", wrHost, ""},
		{"a deeper path", base + "42/diffs\n", wrHost, ""},
		{"a trailing slash", base + "42/\n", wrHost, ""},
		{"two lines", base + "42\n" + base + "43\n", wrHost, ""},
		{"a leading empty line", "\n" + base + "42\n", wrHost, ""},
		{"two line feeds", base + "42\n\n", wrHost, ""},
		{"ANSI", "\x1b[32m" + base + "42\x1b[0m\n", wrHost, ""},
		{"a space", base + "42 \n", wrHost, ""},
		{"a tab", "\t" + base + "42\n", wrHost, ""},
		{"a query", base + "42?x=1\n", wrHost, ""},
		{"an empty query", base + "42?\n", wrHost, ""},
		{"a fragment", base + "42#note\n", wrHost, ""},
		{"a user", "https://user@gitlab.example.test/group/sub/project/-/merge_requests/42\n", wrHost, ""},
		{"http", "http://gitlab.example.test/group/sub/project/-/merge_requests/42\n", wrHost, ""},
		{"no scheme", "//gitlab.example.test/group/sub/project/-/merge_requests/42\n", wrHost, ""},
		{"encoded slash", "https://gitlab.example.test/group%2Fsub/project/-/merge_requests/42\n", wrHost, ""},
		{"dot segments", "https://gitlab.example.test/group/sub/x/../project/-/merge_requests/42\n", wrHost, ""},
		{"backslash", "https://gitlab.example.test\\@evil.example.test/group/sub/project/-/merge_requests/42\n", wrHost, ""},
		{"non-ASCII", "https://gitlab.example.test/group/sub/project/-/merge_requests/4" + string(rune(0x0663)) + "\n", wrHost, ""},
		{"a right-to-left override", base + "42" + string(rune(0x202E)) + "\n", wrHost, ""},
		{"empty", "", wrHost, ""},
		{"no connection host", base + "42\n", "", ""},
	} {
		ref, url := resultOf(cmd, parsed, c.host, []byte(c.out))
		if ref != c.ref || (ref == "") != (url == "") {
			t.Errorf("%s: ref %q url %q, want ref %q", c.name, ref, url, c.ref)
		}
		if ref != "" && url != strings.TrimRight(c.out, "\r\n") {
			t.Errorf("%s: url %q", c.name, url)
		}
	}
	if connectionHost(&storage.Connection{UpstreamURL: "https://gitlab.example.test/"}) != wrHost || connectionHost(&storage.Connection{UpstreamURL: wrHost}) != wrHost {
		t.Error("connectionHost")
	}
}

// wrGrammar loads the wr fixture's grammar.
func wrGrammar(t *testing.T) (*pack.Grammar, error) {
	t.Helper()
	dir, err := packfixture.WriteWrites(t.TempDir(), nil)
	if err != nil {
		return nil, err
	}
	p, err := pack.Load(dir)
	if err != nil {
		return nil, err
	}
	return p.Grammar()
}

// TestWriteClassSwitchAndEnable: with wr's writes off, a write is denied
// by the write class (121, source write_class) whatever the policy and the
// switch say, and enabling it is refused (409 operation_not_available);
// with them on, enabling needs the command reviewed (409 review_required)
// and a reason (422 reason_required), and the command.enable event says it
// is a write.
func TestWriteClassSwitchAndEnable(t *testing.T) {
	t.Parallel()
	off := newWrEnv(t, wrOptions{off: true})
	off.packConnection("wr", wrHost, "")
	off.apiOK(alex, http.StatusOK, "POST", "/commands/"+off.wrCommandID("mr create")+"/review", map[string]string{})
	off.apiCode(alex, http.StatusConflict, "operation_not_available", "PUT", off.wrSwitch("mr create"), map[string]any{"enabled": true, "reason": reason("open merge requests")})
	off.write(func(tx storage.Tx) error {
		now := time.Now()
		return tx.Tenant(off.tenant).PutCommandSetting(&storage.CommandSetting{PackID: "wr", CommandPath: "mr create", Enabled: true, ChangedAt: &now})
	})
	off.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/rules", ruleBody("allow", "wr", "mr create"))
	off.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+off.tenant+"/policy/rules", ruleBody("allow", "wr", "mr create"))
	r := off.wrCreate("T", "")
	rec := off.lastRecord()
	if r.ExitCode != wire.ExitDenied || rec.DecisionSource != execlog.SourceWriteClass || rec.DecisionReason != "write_class: writes of pack wr are off" ||
		messages(r) != "denied: wr mr create is a write, and writes of wr are off on this core; a platform administrator turns them on with writes: {enabled: [wr]} in config.yaml, then restarts the core" {
		t.Errorf("writes off: %s; %s %q", brief(r), rec.DecisionSource, rec.DecisionReason)
	}
	if off.helpLists("mr create") {
		t.Error("writes off: help lists mr create")
	}

	e := newWrEnv(t, wrOptions{})
	e.apiCode(alex, http.StatusConflict, "review_required", "PUT", e.wrSwitch("mr create"), map[string]any{"enabled": true, "reason": reason("open merge requests")})
	e.apiOK(alex, http.StatusOK, "POST", "/commands/"+e.wrCommandID("mr create")+"/review", map[string]string{})
	e.apiCode(alex, http.StatusUnprocessableEntity, "reason_required", "PUT", e.wrSwitch("mr create"), map[string]any{"enabled": true})
	e.apiCode(alex, http.StatusUnprocessableEntity, "reason_required", "PUT", e.wrSwitch("mr create"), map[string]any{"enabled": true, "reason": "   "})
	e.apiCode(alex, http.StatusUnprocessableEntity, "reason_required", "PUT", e.wrSwitch("mr create"), map[string]any{"enabled": true, "reason": "short"})
	e.apiOK(alex, http.StatusOK, "PUT", e.wrSwitch("mr create"), map[string]any{"enabled": true, "reason": reason("open merge requests")})
	// A read still needs no reason (D54).
	e.apiOK(alex, http.StatusOK, "POST", "/commands/"+e.wrCommandID("mr list")+"/review", map[string]string{})
	e.apiOK(alex, http.StatusOK, "PUT", e.wrSwitch("mr list"), map[string]any{"enabled": true})
	var image struct {
		Enabled   bool   `json:"enabled"`
		Operation string `json:"operation"`
	}
	seen := map[string]string{}
	for _, ev := range e.tenantAudit(e.tenant) {
		if ev.Action == storage.ActionCommandEnable {
			if err := json.Unmarshal(ev.After, &image); err != nil || !image.Enabled {
				t.Fatalf("command.enable %s: %v", ev.After, err)
			}
			seen[ev.ObjectID] = image.Operation
		}
	}
	if seen["wr mr create"] != "write" || seen["wr mr list"] != "read" {
		t.Errorf("command.enable operations %v", seen)
	}
	// Disabling a write needs no reason.
	e.apiOK(alex, http.StatusOK, "PUT", e.wrSwitch("mr create"), map[string]any{"enabled": false})
}

// TestWriteClassScopes: a scope never covers a write (D146): a write under
// a scope token is denied (121, source scope) even when its scope's
// wildcard covers it; a wildcard scope is created and covers the reads; a
// scope that names a write exactly, or a wildcard that covers only writes,
// is refused.
func TestWriteClassScopes(t *testing.T) {
	t.Parallel()
	// A second write, draft create, alone under "draft": "wr draft *"
	// covers only writes.
	e := newWrEnv(t, wrOptions{extraGrammar: `  - path: draft create
    summary: Open a draft.
    operation: write
    risk: high
    cache_seconds: 0
    target: {required: true, from: [flag:repo]}
    flags:
      - {long: --repo, short: -R, type: string, format: project-path-write, target: repository}
`})
	e.packConnection("wr", wrHost, "")
	e.wrReadyToWrite()
	// The fixture's other read (confluence page get, D153's output file),
	// which "wr *" covers too: a scope may only cover what is enabled.
	e.apiOK(alex, http.StatusOK, "POST", "/commands/"+e.wrCommandID("confluence page get")+"/review", map[string]string{})
	e.apiOK(alex, http.StatusOK, "PUT", e.wrSwitch("confluence page get"), map[string]any{"enabled": true})
	e.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/rules", ruleBody("allow", "wr", "mr create"))
	e.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+e.tenant+"/policy/rules", ruleBody("allow", "wr", "mr create"))
	if r := e.wrCreate("T", ""); r.ExitCode != 0 {
		t.Fatalf("under the session: %s", brief(r))
	}
	sess := e.sessionToken(alex)
	for _, pattern := range []string{"wr *", "wr mr *"} {
		sc := e.newScope(sess, e.tenant, scopeBody([]string{pattern}, nil))
		r := e.execAs(sc.Token, "wr", "mr", "create", "-R", "group/project", "-t", "T", "-s", "feature/x")
		rec := e.lastRecord()
		if r.ExitCode != wire.ExitDenied || rec.DecisionSource != execlog.SourceScope || rec.DecisionReason != "scope: a scope never covers a write" || len(r.Stdout) != 0 {
			t.Errorf("%s: %s; %s %q", pattern, brief(r), rec.DecisionSource, rec.DecisionReason)
		}
		if r := e.execAs(sc.Token, "wr", "mr", "list", "-R", "group/project"); r.ExitCode != 0 {
			t.Errorf("%s: the read: %s", pattern, brief(r))
		}
		if _, _, body := e.apiAs(sc.Token, "GET", "/me/catalog?pack_id=wr", nil); strings.Contains(string(body), "mr create") {
			t.Errorf("%s: the scope's catalog lists the write", pattern)
		}
	}
	e.refuseScope(sess, e.tenant, http.StatusForbidden, "wider_than_parent", scopeBody([]string{"wr mr create"}, nil))
	e.refuseScope(sess, e.tenant, http.StatusForbidden, "wider_than_parent", scopeBody([]string{"wr mr list", "wr mr create"}, nil))
	// A wildcard whose matches are all writes.
	status, code, data := e.apiAs(sess, "POST", "/tenants/"+e.tenant+"/scopes", scopeBody([]string{"wr draft *"}, nil))
	if status != http.StatusForbidden || code != "wider_than_parent" || !strings.Contains(string(data), `wr \"draft *\" covers only writes, and a scope never covers a write`) {
		t.Errorf("a wildcard of writes only: %d %s %s", status, code, scrub(data))
	}
}

// TestWriteClassProduction (D144): in an environment marked production a
// write runs only with an allow that names the environment at every layer;
// an allow with no environment list covers it everywhere else.
func TestWriteClassProduction(t *testing.T) {
	t.Parallel()
	e := newWrEnv(t, wrOptions{envs: true})
	uat, prod := e.envID(e.tenant, "uat"), e.envID(e.tenant, "prod")
	e.packConnection("wr", wrHost, uat)
	e.packConnection("wr", wrHost, prod)
	e.wrReadyToWrite()
	e.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/rules", ruleBody("allow", "wr", "mr create"))
	e.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+e.tenant+"/policy/rules", ruleBody("allow", "wr", "mr create"))
	create := func(env string) (*wire.ExecResponse, *execlog.Record) {
		r := e.run(env, "wr", "mr", "create", "-R", "group/project", "-t", "T", "-s", "feature/x")
		return r, e.lastRecord()
	}
	if r, _ := create("uat"); r.ExitCode != 0 {
		t.Errorf("uat, unlisted: %s", brief(r))
	}
	r, rec := create("prod")
	if r.ExitCode != wire.ExitDenied || rec.DecisionSource != policy.SourcePolicy || !strings.Contains(rec.DecisionReason, "the platform policy does not allow wr mr create") {
		t.Errorf("prod, unlisted: %s; %q", brief(r), rec.DecisionReason)
	}
	// The read beside it is not production-bound.
	if r := e.run("prod", "wr", "mr", "list", "-R", "group/project"); r.ExitCode != 0 {
		t.Errorf("prod, the read: %s", brief(r))
	}
	e.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/rules", ruleBody("allow", "wr", "mr create", "environment_id", prod))
	r, rec = create("prod")
	if r.ExitCode != wire.ExitDenied || !strings.Contains(rec.DecisionReason, "the tenant policy does not allow wr mr create") {
		t.Errorf("prod, listed at the platform only: %s; %q", brief(r), rec.DecisionReason)
	}
	e.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+e.tenant+"/policy/rules", ruleBody("allow", "wr", "mr create", "environment_id", prod))
	if r, _ := create("prod"); r.ExitCode != 0 {
		t.Errorf("prod, listed at both: %s", brief(r))
	}
	// The simulator decides the same (D58).
	res := e.simulate(alex, e.tenant, admin.SimulateInput{Args: []string{"wr", "mr", "create", "-R", "group/project", "-t", "T", "-s", "feature/x"}, Environment: "prod"})
	if !res.WouldRun {
		t.Errorf("the simulator: %+v", res)
	}
}

// TestProductionFlagFailsClosed (D144, review): the request's
// production flag is looked up by its own environment id; an id the call
// does not know counts as production, and no environment as none.
func TestProductionFlagFailsClosed(t *testing.T) {
	t.Parallel()
	c := &Core{}
	ps := &packState{pack: &pack.Pack{ID: "wr"}}
	for _, tc := range []struct {
		name  string
		env   string
		flags map[string]bool
		want  bool
	}{
		{"production", "e-prod", map[string]bool{"e-prod": true, "e-uat": false}, true},
		{"not production", "e-uat", map[string]bool{"e-prod": true, "e-uat": false}, false},
		{"unknown id", "e-gone", map[string]bool{"e-prod": true, "e-uat": false}, true},
		{"no flags read", "e-uat", nil, true},
		{"no environment", "", nil, false},
	} {
		cl := &call{tenant: &storage.Tenant{ID: "t"}, person: &storage.Person{ID: "p"}, conn: &storage.Connection{EnvironmentID: tc.env}, envProduction: tc.flags}
		if got := c.policyRequest(cl, ps, nil, nil).EnvironmentProduction; got != tc.want {
			t.Errorf("%s: production %t, want %t", tc.name, got, tc.want)
		}
	}
}

// TestWriteClassNeverImported: a bundle, the one-time policy.yaml import
// and an export never enable or carry a write switch, with wr's writes on.
func TestWriteClassNeverImported(t *testing.T) {
	t.Parallel()
	const pol = `schema: tg-policy/v0
allow:
  - name: wr-all
    pack: wr
    commands: ["mr list", "mr create"]
    targets:
      repository: ["group/project"]
`
	e := newWrEnv(t, wrOptions{policy: pol})
	set := e.tenantState(e.tenant)
	if slices.Contains(set.enabled, "wr mr create") {
		t.Errorf("policy.yaml enabled a write: %v", set.enabled)
	}
	for _, path := range []string{"mr list", "mr create"} {
		// The import reviewed the reads it enabled.
		if status, code, data := e.api(alex, "POST", "/commands/"+e.wrCommandID(path)+"/review", map[string]string{}); status != http.StatusOK && code != "already_reviewed" {
			t.Fatalf("review %s: %d %s", path, status, data)
		}
	}
	e.apiOK(alex, http.StatusOK, "PUT", e.wrSwitch("mr list"), map[string]any{"enabled": true})
	e.apiOK(alex, http.StatusOK, "PUT", e.wrSwitch("mr create"), map[string]any{"enabled": true, "reason": reason("open merge requests")})
	if set := e.tenantState(e.tenant); !slices.Contains(set.enabled, "wr mr create") {
		t.Fatalf("the write was not enabled: %v", set.enabled)
	}
	// The export carries the rules (a rule is not a switch) and the read's
	// switch, never the write's.
	exp := e.exportBundle(alex, e.tenant, "")
	b, err := policy.ParseBundle([]byte(exp.Bundle))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(b.Commands.Enabled, []policy.BundleCommand{{Pack: "wr", Path: "mr list"}}) || exp.WriteSwitchesSkipped != 1 {
		t.Errorf("the export's switches %+v, %d write switches skipped:\n%s", b.Commands.Enabled, exp.WriteSwitchesSkipped, exp.Bundle)
	}
	b.Commands.Enabled = append(b.Commands.Enabled, policy.BundleCommand{Pack: "wr", Path: "mr create"})
	text, err := policy.MarshalBundle(b)
	if err != nil {
		t.Fatal(err)
	}
	plan := e.planBundle(alex, e.tenant, string(text))
	found := false
	for _, c := range plan.Commands {
		if c.PackID == "wr" && c.Path == "mr create" {
			found = true
			if c.Action != "refused" || c.Code == nil || *c.Code != "operation_not_available" {
				t.Errorf("the plan for the write: %+v", c)
			}
		}
	}
	if !found {
		t.Errorf("the plan does not name the write: %+v", plan.Commands)
	}
	// Into a tenant where the write is off: the import refuses it too.
	e.apiOK(alex, http.StatusOK, "PUT", e.wrSwitch("mr create"), map[string]any{"enabled": false})
	if off := e.exportBundle(alex, e.tenant, ""); off.WriteSwitchesSkipped != 0 {
		t.Errorf("with the write off, %d write switches skipped", off.WriteSwitchesSkipped)
	}
	plan = e.planBundle(alex, e.tenant, string(text))
	imp := e.importBundle(alex, e.tenant, string(text), plan)
	if slices.Contains(e.tenantState(e.tenant).enabled, "wr mr create") {
		t.Errorf("the import enabled a write: %+v", imp)
	}
}

// TestBadTextNeverReachesAnExport (D151, follow-up): a
// profile description with an invisible format character is refused when
// written; one stored before that rule makes the export fail naming the
// profile and the field, as does an environment's description.
func TestBadTextNeverReachesAnExport(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	zwsp := "zero" + string(rune(0x200B)) + "width"
	e.apiCode(alex, http.StatusUnprocessableEntity, "invalid_description", "POST", "/tenants/"+e.tenant+"/profiles",
		map[string]any{"name": "bug", "description": zwsp, "reason": reason("a profile")})
	e.apiCode(alex, http.StatusUnprocessableEntity, "invalid_description", "POST", "/tenants/"+e.tenant+"/profiles",
		map[string]any{"name": "bug", "description": "bidi" + string(rune(0x202E)), "reason": reason("a profile")})
	e.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+e.tenant+"/profiles", map[string]any{"name": "bug", "description": "Plain text.", "reason": reason("a profile")})
	e.exportBundle(alex, e.tenant, "")

	e.write(func(tx storage.Tx) error {
		return tx.Tenant(e.tenant).InsertProfile(&storage.Profile{ID: ids.New(), Name: "old", Description: zwsp, Status: storage.StatusActive, CreatedAt: time.Now()})
	})
	status, code, data := e.api(alex, "GET", "/tenants/"+e.tenant+"/policy/export", nil)
	if status != http.StatusUnprocessableEntity || code != "invalid_bundle" || !strings.Contains(string(data), "profile old: its description holds the invisible format character U+200B") {
		t.Errorf("export with an old profile description: %d %s %s", status, code, data)
	}
}

// TestWriteClassDocker: a write in docker mode is refused (123), the
// writes being mode 1 only for now (D149).
func TestWriteClassDocker(t *testing.T) {
	t.Parallel()
	e := newDockerEnv(t, dockerOptions{extra: "writes:\n  enabled: [fake]"})
	e.addConnection(e.tenant, fakebackend.Host, "")
	r := e.exec("fake", "push", "-R", "a/b")
	rec := e.lastRecord()
	if r.ExitCode != wire.ExitGatewayError || rec.Decision != execlog.Deny || rec.DecisionSource != execlog.SourceGateway ||
		!strings.Contains(messages(r), "runs only on a local core (mode 1)") {
		t.Errorf("%s; %s %s %q", brief(r), rec.Decision, rec.DecisionSource, rec.DecisionReason)
	}
}

// TestWritesConfigChecked: config.yaml's writes.enabled must name loaded
// packs that have a write, or the core does not start; core.log lists the
// packs with writes on; config.writes is audited when the set changes.
func TestWritesConfigChecked(t *testing.T) {
	t.Parallel()
	packs := map[string]*pack.Pack{
		"wr":   {ID: "wr", Adapter: pack.AdapterCLI, Grammars: []pack.GrammarRef{{Grammar: &pack.Grammar{Commands: []*pack.Command{{Path: "mr list", Operation: "read"}, {Path: "mr create", Operation: "write"}}}}}},
		"read": {ID: "read", Adapter: pack.AdapterCLI, Grammars: []pack.GrammarRef{{Grammar: &pack.Grammar{Commands: []*pack.Command{{Path: "list", Operation: "read"}}}}}},
		"mcpw": {ID: "mcpw", Adapter: pack.AdapterMCP, Grammars: []pack.GrammarRef{{Grammar: &pack.Grammar{Commands: []*pack.Command{{Path: "write-thing", Operation: "write"}}}}}},
	}
	if set, err := checkWrites([]string{"wr"}, packs); err != nil || !set["wr"] || len(set) != 1 {
		t.Errorf("wr: %v %v", set, err)
	}
	if set, err := checkWrites(nil, packs); err != nil || len(set) != 0 {
		t.Errorf("none: %v %v", set, err)
	}
	for _, c := range []struct {
		list []string
		want string
	}{
		{[]string{"nosuch"}, `writes.enabled names pack "nosuch", which is not loaded`},
		{[]string{"read"}, `writes.enabled names pack "read", which has no write command`},
		{[]string{"wr", "read"}, `"read", which has no write command`},
		{[]string{"mcpw"}, `writes.enabled names pack "mcpw", an mcp pack; only command-line (cli) packs may have writes on`},
	} {
		if _, err := checkWrites(c.list, packs); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: %v", c.list, err)
		}
	}

	// Through the core: an unknown pack stops it.
	e := newWrEnv(t, wrOptions{})
	if err := fakebackend.WriteConfig(e.dir, e.packs, "writes:\n  enabled: [wr, nosuch]"); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(filepath.Join(e.dir, state.ConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	if c, err := New(Options{StateDir: t.TempDir(), Config: cfg, LocalUser: alex, Logger: log.New(&syncBuffer{}, "", 0), CredentialStore: credential.NewMemory()}); err == nil {
		c.Close()
		t.Error("a core started with writes.enabled naming a pack that is not loaded")
	} else if !strings.Contains(err.Error(), `"nosuch", which is not loaded`) {
		t.Errorf("start: %v", err)
	}
	// An MCP pack, even one with a write tool, stops it too: MCP writes are
	// not designed, and the result block is for CLI packs only.
	mdir := t.TempDir()
	mpacks := filepath.Join(mdir, "packs")
	if err := fakebackend.WritePack(mpacks, fakebackend.PackOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := fakebackend.WriteMCPPack(mpacks, fakebackend.MCPPackOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := fakebackend.WriteConfig(mdir, mpacks, "writes:\n  enabled: ["+fakebackend.MCPPackID+"]"); err != nil {
		t.Fatal(err)
	}
	if cfg, err = config.Load(filepath.Join(mdir, state.ConfigFile)); err != nil {
		t.Fatal(err)
	}
	if c, err := New(Options{StateDir: t.TempDir(), Config: cfg, LocalUser: alex, Logger: log.New(&syncBuffer{}, "", 0), CredentialStore: credential.NewMemory()}); err == nil {
		c.Close()
		t.Error("a core started with writes on for an MCP pack")
	} else if !strings.Contains(err.Error(), `writes.enabled names pack "fakemcp", an mcp pack; only command-line (cli) packs may have writes on`) {
		t.Errorf("start with an MCP pack: %v", err)
	}

	// The audit trail: one event for the first set, none for the same set
	// again, one when it changes.
	if !strings.Contains(e.logs.String(), "writes: on for packs wr (config.yaml writes.enabled)") {
		t.Errorf("core.log:\n%s", e.logs.String())
	}
	events := func() []string {
		var out []string
		for _, ev := range e.platformAudit(storage.ActionConfigWrites) {
			out = append(out, string(ev.Before)+" -> "+string(ev.After))
		}
		return out
	}
	if got := events(); !slices.Equal(got, []string{`{"enabled":[]} -> {"enabled":["wr"]}`}) {
		t.Errorf("after the first start: %v", got)
	}
	restart := func(extra ...string) {
		e.stopCore()
		if err := fakebackend.WriteConfig(e.dir, e.packs, extra...); err != nil {
			t.Fatal(err)
		}
		e.start(nil)
	}
	restart("writes:\n  enabled: [wr]")
	if got := events(); len(got) != 1 {
		t.Errorf("the same set again: %v", got)
	}
	restart()
	if got := events(); len(got) != 2 || got[1] != `{"enabled":["wr"]} -> {"enabled":[]}` {
		t.Errorf("writes off: %v", got)
	}
	if !strings.Contains(e.logs.String(), "writes: off for every pack") {
		t.Errorf("core.log does not say writes are off")
	}
	restart()
	if got := events(); len(got) != 2 {
		t.Errorf("off again: %v", got)
	}
	e.verifyAudit()
}
