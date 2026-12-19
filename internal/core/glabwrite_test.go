package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// TestGlabMrCreate (D146 to D149): glab mr create from the
// real glab pack, run by the fake backend standing in for glab. With every
// gate open (glab in writes.enabled, the command reviewed and enabled with a
// reason, an exact allow at the platform and the tenant, a write entry for
// the project at both), it runs: the fake receives exactly the rebuilt list
// (--head a copy of --repo, --yes, the description with its line feeds and
// tab intact) in a fresh run-* folder of its own, on a closed standard
// input, with none of the variables of the pack's never list (GITLAB_HOST
// aside, which is the connection's) although the core's own environment has
// every one; the execution's result_ref is group/project!1 and its arguments hold
// "[content: N bytes]" in place of the description. Then the refusals: a
// project with a read entry only (121, whitelist), a description line that
// starts with /merge (120), --push (120, never reaching the fake, whose
// trip-wire would answer it), and the same write with glab's writes off
// (121, write_class).
func TestGlabMrCreate(t *testing.T) {
	// What glab would read from its environment, set in the core's own: the
	// backend's environment is built from an allow list (runner.BaseEnv, the
	// pack's set and pass, and what the gateway fills), so none of the
	// core's own variables reaches glab; the pack's never list is what stops
	// the pack from setting or passing one (TestGlabNeverList).
	for _, name := range glabNever {
		t.Setenv(name, "from-the-core-environment")
	}
	e, record := newGlabWriteEnv(t, "gitlab.example.test")
	dir, packs := e.dir, e.packs

	text := "First line.\n\n\t- an item\nSecond line, see a/b."
	r := e.exec("glab", "mr", "create", "-R", "group/project", "-t", "Fix the parser", "-d", text, "-s", "feature/x", "-b", "main",
		"-l", "bug", "-a", "jane.doe", "--draft")
	rec := e.lastRecord()
	url := "https://gitlab.example.test/group/project/-/merge_requests/1"
	if r.ExitCode != 0 || string(r.Stdout) != url+"\n" || rec.Decision != execlog.Allow || rec.Operation != "write" {
		t.Fatalf("every gate open: %s; %s %s %q", brief(r), rec.Decision, rec.DecisionSource, rec.DecisionReason)
	}
	if !strings.Contains(string(r.Stderr), "Creating draft merge request for feature/x into main in group/project") {
		t.Errorf("standard error %q", r.Stderr)
	}
	got := readEcho(t, record)
	want := []string{"mr", "create", "--head", "group/project", "--yes", "--repo", "group/project", "--title", "Fix the parser",
		"--description", text, "--source-branch", "feature/x", "--target-branch", "main", "--label", "bug", "--assignee", "jane.doe", "--draft"}
	if !slices.Equal(got.Args, want) {
		t.Errorf("the backend received %q\nwant %q", got.Args, want)
	}
	if got.Stdin != "eof" {
		t.Errorf("standard input %q", got.Stdin)
	}
	for _, name := range glabNever {
		if v, ok := got.Env[name]; ok && name != "GITLAB_HOST" {
			t.Errorf("the backend's environment has %s=%q", name, v)
		}
	}
	if got.Env["GITLAB_HOST"] != "gitlab.example.test" {
		t.Errorf("GITLAB_HOST %q", got.Env["GITLAB_HOST"])
	}
	work := filepath.Join(dir, state.WorkDir)
	if filepath.Dir(got.Dir) != work || !strings.HasPrefix(filepath.Base(got.Dir), "run-") {
		t.Errorf("the backend ran in %s, not a run-* folder of %s", got.Dir, work)
	} else if _, err := os.Stat(got.Dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the run folder %s is still there: %v", got.Dir, err)
	}
	sum := sha256.Sum256([]byte(text))
	placeholder := fmt.Sprintf("[content: %d bytes]", len(text))
	logged := slices.Clone(want)
	logged[slices.Index(logged, "--description")+1] = placeholder
	if rec.ResultRef != "group/project!1" || rec.ResultURL != url || !slices.Equal(rec.Arguments, logged) ||
		!slices.Equal(rec.Content, []storage.ContentValue{{Flag: "--description", Bytes: len(text), SHA256: "sha256:" + hex.EncodeToString(sum[:])}}) {
		t.Errorf("record: ref %q url %q arguments %q content %+v", rec.ResultRef, rec.ResultURL, rec.Arguments, rec.Content)
	}

	// A second run gets a run folder of its own.
	first := got.Dir
	if r := e.exec("glab", "mr", "create", "-R", "group/project", "-t", "Again", "-s", "feature/y"); r.ExitCode != 0 {
		t.Fatalf("second run: %s", brief(r))
	}
	if again := readEcho(t, record); again.Dir == first || filepath.Dir(again.Dir) != work {
		t.Errorf("second run folder %s (first %s)", again.Dir, first)
	}

	refused := func(step string, exit int, source string, args ...string) {
		t.Helper()
		if err := os.Remove(record); err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		r := e.exec(append([]string{"glab", "mr", "create"}, args...)...)
		rec := e.lastRecord()
		if r.ExitCode != exit || rec.DecisionSource != source || rec.Status != execlog.StatusNotRun || len(r.Stdout) != 0 || rec.ResultRef != "" {
			t.Errorf("%s: %s; %s %s %q", step, brief(r), rec.Decision, rec.DecisionSource, rec.DecisionReason)
		}
		if _, err := os.Stat(record); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: the backend ran", step)
		}
	}
	// group/readonly is in the tenant's read entry group/* and the
	// platform's write ceiling, but the tenant has no write entry for it.
	refused("a project with a read entry only", wire.ExitDenied, execlog.SourceWhitelist,
		"-R", "group/readonly", "-t", "T", "-s", "feature/x")
	refused("a quick action line", wire.ExitRefused, execlog.SourceGrammar,
		"-R", "group/project", "-t", "T", "-s", "feature/x", "-d", "Fix.\n  /merge")
	refused("push", wire.ExitRefused, execlog.SourceGrammar,
		"-R", "group/project", "-t", "T", "-s", "feature/x", "--push")
	// The read beside it still runs on the read entry.
	if r := e.exec("glab", "mr", "list", "-R", "group/readonly"); r.ExitCode != 0 {
		t.Errorf("the read: %s", brief(r))
	}

	// glab's writes off: the same write is denied by the write class, the
	// tenant's switch, rules and entries notwithstanding.
	e.stopCore()
	if err := fakebackend.WriteConfig(dir, packs); err != nil {
		t.Fatal(err)
	}
	e.start(nil)
	refused("writes off", wire.ExitDenied, execlog.SourceWriteClass,
		"-R", "group/project", "-t", "T", "-s", "feature/x")
}

// newGlabWriteEnv starts a core with the fake pack and a copy of the real
// glab pack run by the fake (which records what mr create received in the
// returned file), glab's writes on, and every gate of mr create open for
// group/project on a connection to host: the reads set up as setupGlab does,
// mr create enabled with a reason, an exact allow at the platform and the
// tenant, a platform write ceiling group/* and a tenant write entry
// group/project.
func newGlabWriteEnv(t *testing.T, host string) (*env, string) {
	t.Helper()
	dir := t.TempDir()
	packs := filepath.Join(dir, "packs")
	if err := fakebackend.WritePack(packs, fakebackend.PackOptions{}); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(dir, "record.json")
	copyRepoPack(t, packs, "glab", [][2]string{
		{"windows: glab.exe", "windows: " + fakebackend.Name + ".exe"},
		{"linux: glab\n", "linux: " + fakebackend.Name + "\n"},
		{"'glab (", "'" + fakebackend.Name + " ("},
		{"    NO_COLOR: \"1\"\n", fmt.Sprintf("    NO_COLOR: \"1\"\n    FAKEBK_RECORD: %q\n", filepath.ToSlash(record))},
	})
	if err := fakebackend.WriteConfig(dir, packs, "writes:\n  enabled: [glab]"); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, dir: dir, packs: packs}
	e.start(nil)
	e.tenant = e.core.LocalPerson().DefaultTenantID
	setupGlabOn(t, e, host)
	tp := "/tenants/" + e.tenant
	e.apiOK(alex, 200, "PUT", tp+"/command-settings/glab/mr%20create", map[string]any{"enabled": true, "reason": reason("open merge requests in group/project")})
	e.apiOK(alex, 201, "POST", "/platform/policy/rules", ruleBody("allow", "glab", "mr create"))
	e.apiOK(alex, 201, "POST", tp+"/policy/rules", ruleBody("allow", "glab", "mr create"))
	e.apiOK(alex, 201, "POST", "/platform/policy/whitelist", map[string]any{"pack_id": "glab", "target_kind": "repository", "pattern": "group/*",
		"access": storage.AccessWrite, "reason": reason("platform write ceiling")})
	e.apiOK(alex, 201, "POST", tp+"/policy/whitelist", map[string]any{"pack_id": "glab", "target_kind": "repository", "pattern": "group/project",
		"access": storage.AccessWrite, "reason": reason("tenant write entry")})
	return e, record
}

// glabNever is what the glab pack's environment.never must hold: every variable glab v1.115.0 reads that can change the
// host, the protocol, TLS, the credentials, the user, the git remote or the
// repository, makes glab print what it sends, or names or starts another
// program (the editor, the browser, the Duo and Orbit helpers; the
// derivation is in the pack's comment).
var glabNever = []string{
	"GITLAB_HOST", "GL_HOST", "GITLAB_URI", "GITLAB_URL", "GITLAB_API_HOST", "GITLAB_SUBFOLDER", "GITLAB_SSH_HOST",
	"API_PROTOCOL", "GIT_PROTOCOL",
	"SKIP_TLS_VERIFY", "CA_CERT", "CLIENT_CERT", "CLIENT_KEY", "PROXY",
	"GITLAB_TOKEN", "GITLAB_ACCESS_TOKEN", "OAUTH_TOKEN", "JOB_TOKEN", "GITLAB_CLIENT_ID", "USE_KEYRING", "GLAB_IS_OAUTH2",
	"OAUTH2_REFRESH_TOKEN", "OAUTH2_EXPIRY_DATE", "REFRESH_TOKEN", "CUSTOM_HEADERS", "CONTAINER_REGISTRY_DOMAINS",
	"ARTIFACT_REGISTRY_DOMAINS", "GLAB_CONFIG_DIR",
	"GLAB_USER",
	"GIT_REMOTE_URL_VAR", "GIT_REMOTE_ALIAS", "REMOTE_ALIAS", "REMOTE_NICKNAME", "GIT_REMOTE_NICKNAME", "GITLAB_REPO", "GITLAB_HEAD_REPO",
	"GLAB_ENABLE_CI_AUTOLOGIN", "GITLAB_CI", "CI_JOB_TOKEN", "CI_SERVER_FQDN", "CI_SERVER_URL", "CI_SERVER_PROTOCOL",
	"CI_SERVER_SHELL_SSH_HOST", "CI_SERVER_SHELL_SSH_PORT", "CI_SERVER_TLS_CA_FILE", "CI_SERVER_TLS_CERT_FILE", "CI_SERVER_TLS_KEY_FILE",
	"GLAB_DEBUG_HTTP", "GLAB_DEBUG",
	"GLAB_EDITOR", "VISUAL", "EDITOR", "BROWSER", "GLAB_DUO_CLI_BINARY_PATH", "DUO_CLI_AUTO_RUN", "DUO_CLI_AUTO_DOWNLOAD",
	"GLAB_ORBIT_LOCAL_BINARY_PATH", "ORBIT_LOCAL_AUTO_RUN", "ORBIT_LOCAL_AUTO_DOWNLOAD",
	"DUO_CLI_BINARY_VERSION", "DUO_CLI_BINARY_CHECKSUM", "DUO_CLI_LAST_UPDATE_CHECK",
	"ORBIT_LOCAL_BINARY_VERSION", "ORBIT_LOCAL_BINARY_CHECKSUM", "ORBIT_LOCAL_LAST_UPDATE_CHECK",
}

// TestGlabNeverList: the shipped glab pack's environment.never holds every
// name of glabNever, so removing one fails here; the pack neither sets nor
// passes any of them (the loader refuses that too, which a copy with one
// added to set or pass shows); and the host variable is the one the
// gateway fills from the connection.
func TestGlabNeverList(t *testing.T) {
	t.Parallel()
	p, err := pack.Load(filepath.Join("..", "..", "packs", "glab"))
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, n := range p.Environment.Never {
		have[strings.ToUpper(n)] = true
	}
	for _, name := range glabNever {
		if !have[name] {
			t.Errorf("environment.never of glab does not hold %s", name)
		}
		for k := range p.Environment.Set {
			if strings.EqualFold(k, name) {
				t.Errorf("glab sets %s", k)
			}
		}
		for _, k := range p.Environment.Pass {
			if strings.EqualFold(k, name) {
				t.Errorf("glab passes %s", k)
			}
		}
	}
	if p.Connection.Host.Env != "GITLAB_HOST" {
		t.Errorf("glab's host variable is %q", p.Connection.Host.Env)
	}
	// The loader refuses a pack that sets or passes one.
	for _, c := range []struct{ name, old, repl string }{
		{"set", "    NO_COLOR: \"1\"\n", "    NO_COLOR: \"1\"\n    CA_CERT: /tmp/ca.pem\n"},
		{"pass", "  isolated_config:\n", "  pass: [GITLAB_API_HOST]\n  isolated_config:\n"},
	} {
		packs := t.TempDir()
		copyRepoPack(t, packs, "glab", [][2]string{{c.old, c.repl}})
		if _, err := pack.Load(filepath.Join(packs, "glab")); err == nil || !strings.Contains(err.Error(), "it is in environment.never") {
			t.Errorf("a glab pack that %s a never variable: %v", c.name, err)
		}
	}
}

// TestGlabWriteHostSegment: on a connection to a
// host with no dot (gitlab), a write whose project starts with the host's
// name, in any case, is denied before anything runs (121, source gateway),
// since glab reads gitlab/group/project as the project group/project on
// host gitlab; the same project without the host runs. A read is not
// affected.
func TestGlabWriteHostSegment(t *testing.T) {
	t.Parallel()
	e, record := newGlabWriteEnv(t, "gitlab")
	for _, repo := range []string{"gitlab/group/project", "GitLab/group/project", "gitlab/project"} {
		if err := os.Remove(record); err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		r := e.exec("glab", "mr", "create", "-R", repo, "-t", "T", "-s", "feature/x")
		rec := e.lastRecord()
		if r.ExitCode != wire.ExitDenied || rec.DecisionSource != execlog.SourceGateway || rec.Status != execlog.StatusNotRun ||
			!strings.HasPrefix(rec.DecisionReason, "connection_host:") || !strings.Contains(messages(r), "is the connection's host") {
			t.Errorf("%s: %s; %s %q", repo, brief(r), rec.DecisionSource, rec.DecisionReason)
		}
		if _, err := os.Stat(record); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: the backend ran", repo)
		}
	}
	if r := e.exec("glab", "mr", "create", "-R", "group/project", "-t", "T", "-s", "feature/x"); r.ExitCode != 0 {
		t.Errorf("group/project: %s", brief(r))
	}
	// A read on such a path is the read whitelist's business only.
	e.apiOK(alex, 201, "POST", "/tenants/"+e.tenant+"/policy/whitelist", map[string]any{"pack_id": "glab", "target_kind": "repository", "pattern": "gitlab/*",
		"reason": reason("a group named like the host")})
	if r := e.exec("glab", "mr", "list", "-R", "gitlab/project"); r.ExitCode != 0 {
		t.Errorf("the read: %s", brief(r))
	}
}

// TestFakeMrCreateTripWire: the fake's mr create refuses every flag that
// must never reach glab mr create from tg (fakebackend.MRForbiddenFlags),
// alone or joined to a value, with exit 2 and "fakebk: forbidden <flag>",
// before it records or prints anything; the glab grammar refuses each of
// them first (unknown_flag), so a core test that reached it would fail.
func TestFakeMrCreateTripWire(t *testing.T) {
	t.Parallel()
	// Every flag glab v1.115.0's mr create declares (mr_create.go and
	// cmdutils' description_file.go), with its short form: each is passed
	// by tg in its long form (a flag or an added flag of the grammar) or is
	// on the trip-wire, in both forms.
	glabFlags := [][2]string{
		{"--fill", "-f"}, {"--fill-commit-body", ""}, {"--draft", ""}, {"--wip", ""}, {"--push", ""}, {"--title", "-t"},
		{"--description", "-d"}, {"--label", "-l"}, {"--assignee", "-a"}, {"--reviewer", ""}, {"--source-branch", "-s"},
		{"--target-branch", "-b"}, {"--create-source-branch", ""}, {"--milestone", "-m"}, {"--allow-collaboration", ""},
		{"--remove-source-branch", ""}, {"--squash-before-merge", ""}, {"--auto-merge", ""}, {"--no-editor", ""},
		{"--head", "-H"}, {"--yes", "-y"}, {"--web", "-w"}, {"--copy-issue-labels", ""}, {"--related-issue", "-i"},
		{"--recover", ""}, {"--signoff", ""}, {"--target-project", ""}, {"--template", ""}, {"--description-file", ""},
		{"--repo", "-R"},
	}
	g, err := pack.Load(filepath.Join("..", "..", "packs", "glab"))
	if err != nil {
		t.Fatal(err)
	}
	gr, err := g.Grammar()
	if err != nil {
		t.Fatal(err)
	}
	create := gr.FindCommand("mr create")
	for _, f := range glabFlags {
		if create.FlagByLong(f[0]) != nil || create.AddedFlag(f[0]) != nil {
			continue
		}
		for _, form := range f {
			if form != "" && !slices.Contains(fakebackend.MRForbiddenFlags, form) {
				t.Errorf("%s is neither passed by tg nor on the fake's trip-wire", form)
			}
		}
	}
	dir := t.TempDir()
	record := filepath.Join(dir, "record.json")
	for _, flag := range fakebackend.MRForbiddenFlags {
		for _, form := range [][]string{{flag}, {flag + "=x"}} {
			args := append([]string{"mr", "create", "--head", "group/project", "--yes", "--repo", "group/project", "--title", "T", "--source-branch", "a"}, form...)
			code, stdout, stderr := runFake(t, []string{"FAKEBK_RECORD=" + record}, args...)
			if code != 2 || stdout != "" || strings.TrimSpace(stderr) != "fakebk: forbidden "+flag {
				t.Errorf("%q: exit %d, stdout %q, stderr %q", form, code, stdout, stderr)
			}
			if _, err := os.Stat(record); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("%q: the fake recorded the run", form)
			}
		}
	}
	// A value that only looks like one (the description's text) is not a
	// flag, and with none the fake answers as glab does.
	code, stdout, stderr := runFake(t, []string{"FAKEBK_RECORD=" + record, "GITLAB_HOST=gitlab.example.test"},
		"mr", "create", "--head", "group/project", "--yes", "--repo", "group/project", "--title", "T", "--description=--push", "--source-branch", "a", "--draft")
	if code != 0 || stdout != "https://gitlab.example.test/group/project/-/merge_requests/1\n" ||
		stderr != "\nCreating draft merge request for a into main in group/project\n\n" {
		t.Errorf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}

// runFake runs the fake backend the tests built (fakeExe) with an argument
// list, the test's environment plus extra, and standard input closed, and
// returns its exit code and output.
func runFake(t *testing.T, extra []string, args ...string) (int, string, string) {
	t.Helper()
	cmd := exec.Command(fakeExe, args...)
	cmd.Env = append(os.Environ(), extra...)
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0, stdout.String(), stderr.String()
	case errors.As(err, &exit):
		return exit.ExitCode(), stdout.String(), stderr.String()
	}
	t.Fatal(err)
	return 0, "", ""
}

// readEcho reads what the fake's mr create recorded.
func readEcho(t *testing.T, file string) fakebackend.Echo {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var echo fakebackend.Echo
	if err := json.Unmarshal(data, &echo); err != nil {
		t.Fatal(err)
	}
	return echo
}
