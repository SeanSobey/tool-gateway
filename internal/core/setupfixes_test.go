package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Tests of set-up fixes, core and admin side: a version probe that fails is
// never a connection's pin, a CLI installed after the core started is
// found by reading PATH again, a refusal by a platform policy with no
// rule for the pack names the fix, and a command allowed only per
// environment says which. The probe that is held and the late CLI are
// the fake backend; no real backend, registry PATH or network is used.

// shortProbe is the probe limit while a test holds the probe (the fake's
// FAKEBK_PROBE_HOLD): a held probe never answers, so it fails whether the
// fake started within the limit or not, and how short the limit is never
// decides a result. Every probe that must succeed runs under the default
// limit, as in every other test.
const shortProbe = 300 * time.Millisecond

// hostRows reads the pack's host backend_version rows.
func (e *env) hostRows(packID string) []*storage.BackendVersion {
	e.t.Helper()
	var out []*storage.BackendVersion
	err := e.core.DB().Read(context.Background(), func(tx storage.Tx) error {
		rows, err := tx.Platform().ListBackendVersions(packID)
		for _, v := range rows {
			if v.Origin == storage.OriginHost {
				out = append(out, v)
			}
		}
		return err
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return out
}

func rowOf(rows []*storage.BackendVersion, version string) *storage.BackendVersion {
	for _, v := range rows {
		if v.Version == version {
			return v
		}
	}
	return nil
}

// connPin reads a connection's pinned version id.
func (e *env) connPin(tenantID, connID string) string {
	e.t.Helper()
	var id string
	err := e.core.DB().Read(context.Background(), func(tx storage.Tx) error {
		c, err := tx.Tenant(tenantID).GetConnection(connID)
		if err == nil {
			id = c.BackendVersionID
		}
		return err
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return id
}

// logCount counts a text in the core's log (every core the env started).
func (e *env) logCount(text string) int { return strings.Count(e.logs.String(), text) }

// hold creates or removes the file the fake's probe waits on.
func hold(t *testing.T, file string, on bool) {
	t.Helper()
	var err error
	if on {
		err = os.WriteFile(file, []byte("held\n"), 0o600)
	} else {
		err = os.Remove(file)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// TestUnknownProbeIsNeverPinned: a probe that times out makes the
// version unknown, and a connection is never pinned to it: the add is
// refused, and the next add reads the version again and pins it. A
// connection pinned to the unknown version before this rule moves, at the
// next start, to the pack's one verified installed version (logged and
// audited). A probe that fails at a cold start is read again by the first
// command, once: a second command does not wait for another probe, and an
// update reads it again. Every check is on the core's own state and log.
func TestUnknownProbeIsNeverPinned(t *testing.T) {
	held := filepath.Join(t.TempDir(), "hold")
	e := newEnvWith(t, envOptions{noConnection: true}, fakebackend.PackOptions{Env: map[string]string{
		"FAKEBK_PROBE_HOLD": filepath.ToSlash(held)}}, "")
	ps := e.core.byID["fake"]
	if !ps.view().unprobed {
		t.Fatal("the fake pack was probed at start, with no connection")
	}
	failed := func() int { return e.logCount("pack fake: reading the version of ") }
	readAgain := func() int {
		return e.logCount("version 1.2.3, grammar grammar.yaml, verified true (read again after the last probe failed)")
	}
	tp := "/tenants/" + e.tenant + "/connections"
	body := func(name string) map[string]any {
		return map[string]any{"pack_id": "fake", "name": name, "upstream_url": fakebackend.Host, "reason": reason("a connection while the probe is held")}
	}

	// (a) The probe is held: refused, never pinned unknown.
	hold(t, held, true)
	e.core.probeLimit.Store(int64(shortProbe))
	status, code, data := e.api(alex, "POST", tp, body("first"))
	if status != 422 || code != "backend_version_required" || !strings.Contains(string(data), "could not be read") ||
		!strings.Contains(string(data), "never pinned to an unknown version") {
		t.Fatalf("an add on a held probe: %d %s %s", status, code, data)
	}
	if pv := ps.view(); pv.version != admin.UnknownVersion || !strings.Contains(pv.probeErr, "timed out") || failed() != 1 {
		t.Errorf("after the held probe: version %q, error %q, %d failed probes logged", pv.version, pv.probeErr, failed())
	}
	unknown := rowOf(e.hostRows("fake"), admin.UnknownVersion)
	if unknown == nil {
		t.Fatal("no row records the unknown version")
	}
	// Pinning it by name is refused too; the add read the version again,
	// once, and it failed again.
	b := body("by-name")
	b["backend_version_id"] = admin.UnknownVersion
	if status, code, _ := e.api(alex, "POST", tp, b); status != 422 || code != "backend_version_required" {
		t.Errorf("an explicit pin on the unknown version: %d %s", status, code)
	}
	if n := failed(); n != 2 {
		t.Errorf("%d failed probes logged after the second add, want 2 (one per add)", n)
	}
	// Released: the next add reads it again and pins it.
	hold(t, held, false)
	e.core.probeLimit.Store(int64(defaultProbeTimeout))
	created := e.apiOK(alex, 201, "POST", tp, body("first"))
	pin := connectionPin(t, e, created)
	if pin.Version != "1.2.3" || pin.Origin != storage.OriginHost {
		t.Fatalf("pinned %+v, want the host's 1.2.3", pin)
	}
	var first struct{ ID string }
	_ = json.Unmarshal(created, &first)
	if v := e.version(unknown.ID); v.Status != storage.VersionRetired {
		t.Errorf("the unknown row is %s once the version is read", v.Status)
	}
	if n := failed(); n != 2 {
		t.Errorf("%d failed probes logged, want still 2", n)
	}

	// (b) A connection pinned to the unknown row before the rule (written
	// straight into the database): the next start moves it, logged and
	// audited.
	cred := e.credRef(e.tenant, storage.ProviderHost, "host")
	old := &storage.Connection{ID: ids.New(), PackID: "fake", Name: "pinned-unknown", UpstreamURL: fakebackend.Host, CredentialRefID: cred,
		BackendVersionID: unknown.ID, Status: storage.StatusDisabled, LastHealthStatus: storage.HealthNotChecked, CreatedAt: time.Now()}
	e.write(func(tx storage.Tx) error { return tx.Tenant(e.tenant).InsertConnection(old) })
	e.stopCore()
	e.start(nil)
	if got := e.connPin(e.tenant, old.ID); got != pin.ID {
		t.Errorf("the unknown pin moved to %q, want %q", got, pin.ID)
	}
	if e.logCount("pack fake: 1 connection(s) pinned to an unknown version moved to the one verified installed version: pinned-unknown") != 1 {
		t.Errorf("the move is not logged once:\n%s", e.logs.String())
	}
	var moved int
	_ = e.core.DB().Read(context.Background(), func(tx storage.Tx) error {
		events, err := tx.Tenant(e.tenant).ListAudit(storage.AuditFilter{Limit: 1000})
		for _, ev := range events {
			if ev.Action == storage.ActionConnectionUpdate && ev.ObjectID == old.ID && ev.Reason == unknownPinReason {
				moved++
			}
		}
		return err
	})
	if moved != 1 {
		t.Errorf("%d connection.update events for the move, want 1", moved)
	}

	// (c) A cold start whose probe is held: the first command reads it
	// again once and runs.
	e.grant(e.tenant, fakebackend.AllowAll)
	e.enable(e.tenant, "echo")
	hold(t, held, true)
	e.stopCore()
	e.probeTimeout = shortProbe
	before := failed()
	e.start(nil)
	if pv := e.core.byID["fake"].view(); pv.probeErr == "" || failed() != before+1 {
		t.Fatalf("the start probe did not fail: %+v", pv)
	}
	if e.logCount("version unknown (version probe timed out") != 1 {
		t.Errorf("the start log does not say the version is unknown:\n%s", e.logs.String())
	}
	hold(t, held, false)
	e.core.probeLimit.Store(int64(defaultProbeTimeout))
	read := readAgain()
	if r := e.exec("fake", "echo", "--repo", "a/b"); r.ExitCode != 0 {
		t.Fatalf("the first command after a cold start: %s", brief(r))
	}
	if readAgain() != read+1 {
		t.Errorf("the log does not say the version was read again:\n%s", e.logs.String())
	}

	// Once only: the start probe and the first command's retry both fail;
	// the second command does not probe again, and an update does.
	hold(t, held, true)
	e.stopCore()
	e.start(nil) // probeTimeout is still short, and the probe is held
	before = failed()
	for i := 0; i < 2; i++ {
		r := e.exec("fake", "echo", "--repo", "a/b")
		if r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "could not be read") || !strings.Contains(messages(r), "nothing runs on an unknown version") {
			t.Fatalf("command %d on a probe that failed twice: %s", i+1, brief(r))
		}
	}
	if n := failed(); n != before+1 {
		t.Errorf("%d failed probes by two commands, want 1 (the retry, once)", n-before)
	}
	// Moving the pin reads it again (whatever the update then says: here
	// nothing changes).
	hold(t, held, false)
	e.core.probeLimit.Store(int64(defaultProbeTimeout))
	read = readAgain()
	e.api(alex, "PATCH", tp+"/"+first.ID, map[string]any{"backend_version_id": pin.ID, "reason": reason("read the version again")})
	if n := failed(); n != before+1 {
		t.Errorf("%d failed probes after the update, want still 1", n-before)
	}
	if readAgain() != read+1 {
		t.Errorf("the update did not read the version again:\n%s", e.logs.String())
	}
	if r := e.exec("fake", "echo", "--repo", "a/b"); r.ExitCode != 0 {
		t.Errorf("after an update read the version: %s", brief(r))
	}
}

// writeFakePack writes the fake pack and applies text replacements to its
// pack.yaml, each of which must apply once.
func writeFakePack(t *testing.T, packs string, o fakebackend.PackOptions, repl [][2]string) {
	t.Helper()
	if err := fakebackend.WritePack(packs, o); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(packs, "fake", "pack.yaml")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, r := range repl {
		if strings.Count(text, r[0]) != 1 {
			t.Fatalf("the fake pack.yaml does not hold %q once", r[0])
		}
		text = strings.Replace(text, r[0], r[1], 1)
	}
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// lateProgram is the fake pack's program renamed fakelate, which is on no
// PATH the test process has.
var lateProgram = [][2]string{{"windows: fakebk.exe", "windows: fakelate.exe"}, {"linux: fakebk\n", "linux: fakelate\n"}}

// pathEnv is an env whose core reads PATH again from a source the test
// sets, on a clock the test moves (PATH is read at most every
// pathReadEvery per pack).
type pathEnv struct {
	*env
	path  atomic.Pointer[string]
	ahead atomic.Int64
}

func newPathEnv(t *testing.T, repl [][2]string, o fakebackend.PackOptions) *pathEnv {
	t.Helper()
	dir := t.TempDir()
	packs := filepath.Join(dir, "packs")
	writeFakePack(t, packs, o, repl)
	if err := fakebackend.WriteConfig(dir, packs); err != nil {
		t.Fatal(err)
	}
	p := &pathEnv{}
	p.setPath("")
	p.env = &env{t: t, dir: dir, packs: packs, pathSource: func() (string, string, error) { return *p.path.Load(), "the test's PATH source", nil }}
	p.restart(false)
	p.tenant = p.core.LocalPerson().DefaultTenantID
	return p
}

func (p *pathEnv) setPath(dirs ...string) {
	v := strings.Join(dirs, string(os.PathListSeparator))
	p.path.Store(&v)
}

// restart starts the core (stopping the running one when stop is set), on
// the test's clock.
func (p *pathEnv) restart(stop bool) {
	if stop {
		p.stopCore()
	}
	p.start(nil)
	p.core.SetClock(func() time.Time { return time.Now().Add(time.Duration(p.ahead.Load())) })
}

// later moves the core's clock past the PATH read interval.
func (p *pathEnv) later() { p.ahead.Add(int64(pathReadEvery + time.Second)) }

// TestPathReadAgain: a CLI installed after the core started (its
// folder added to PATH since) is found when a connection is added, after
// the core reads PATH again, and is logged; PATH is read at most every
// pathReadEvery per pack. A core that started without it finds it again when
// a command needs it and runs on the pinned version; found with another
// version than the pin, the command is refused. The backend still gets no
// PATH. PATH is read from the test's source, never the registry.
func TestPathReadAgain(t *testing.T) {
	p := newPathEnv(t, lateProgram, fakebackend.PackOptions{})
	ps := p.core.byID["fake"]
	exeName := "fakelate" + filepath.Ext(fakebackend.ExeName())
	if pv := ps.view(); pv.exeErr == nil || !pv.pathMiss || !strings.Contains(pv.exeErr.Error(), exeName+" was not found on PATH when the core started") {
		t.Fatalf("at start: %+v", pv)
	}
	tp := "/tenants/" + p.tenant + "/connections"
	body := map[string]any{"pack_id": "fake", "name": "late", "upstream_url": fakebackend.Host, "reason": reason("a CLI installed after the core started")}
	add := func(want int, what string) []byte {
		t.Helper()
		status, code, data := p.api(alex, "POST", tp, body)
		if status != want || (want == 422 && code != "backend_version_required") {
			t.Fatalf("%s: %d %s %s", what, status, code, data)
		}
		return data
	}
	reads := func() int { return p.logCount("pack fake: read PATH again (the test's PATH source)") }
	add(422, "an add before the CLI is installed")
	if reads() != 1 || p.logCount("pack fake: read PATH again (the test's PATH source): "+exeName+" was not found on PATH when the core read it again") != 1 {
		t.Errorf("the log does not say PATH was read again:\n%s", p.logs.String())
	}
	// Installed, and its folder added to PATH, after the core started; but
	// PATH was read moments ago, so it is not read again yet.
	lateDir := t.TempDir()
	if _, err := fakebackend.Install(fakeExe, lateDir, "fakelate"); err != nil {
		t.Fatal(err)
	}
	p.setPath(lateDir)
	add(422, "an add inside the PATH read interval")
	if reads() != 1 {
		t.Errorf("PATH read %d times inside the interval, want 1", reads())
	}
	p.later()
	pin := connectionPin(t, p.env, add(201, "an add after the interval"))
	if pin.Version != "1.2.3" || pin.Origin != storage.OriginHost || normal(filepath.Dir(pin.InstallPath)) != normal(lateDir) {
		t.Fatalf("pinned %+v", pin)
	}
	if p.logCount("found after reading PATH again (the test's PATH source)") != 1 {
		t.Errorf("the log does not say the CLI was found:\n%s", p.logs.String())
	}
	p.grant(p.tenant, fakebackend.AllowAll)
	p.enable(p.tenant, "echo")
	echo := echoOf(t, p.exec("fake", "echo", "--repo", "a/b"))
	for k := range echo.Env {
		if strings.EqualFold(k, "PATH") {
			t.Errorf("the backend got PATH %q", echo.Env[k])
		}
	}

	// A core that starts with the old PATH again: the first command reads
	// PATH again and runs on the pinned version.
	p.setPath()
	p.restart(true)
	if p.core.byID["fake"].view().exeErr == nil {
		t.Fatal("the restarted core found the CLI on the PATH it started with")
	}
	p.setPath(lateDir)
	if r := p.exec("fake", "echo", "--repo", "a/b"); r.ExitCode != 0 {
		t.Fatalf("a command after the restart: %s", brief(r))
	}
	if got := rowOf(p.hostRows("fake"), "1.2.3"); got == nil || got.ID != pin.ID || got.Status != storage.VersionInstalled {
		t.Errorf("the pinned row after the command: %+v", got)
	}

	// The CLI found on the PATH read again is another version than the
	// pin: refused, naming both.
	p.stopCore()
	writeFakePack(t, p.packs, fakebackend.PackOptions{Env: map[string]string{"FAKEBK_VERSION": "1.3.0"}}, lateProgram)
	p.setPath()
	p.restart(false)
	p.setPath(lateDir)
	r := p.exec("fake", "echo", "--repo", "a/b")
	if r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "pins fake 1.2.3, but the host has fake 1.3.0") {
		t.Errorf("another version found: %s", brief(r))
	}
}

// TestPathReadAgainFindsEnvironmentPath: a program the pack's
// environment.path names, found only on the PATH read again, puts exactly
// its own folder on the backend's PATH: no other folder of that PATH, and
// not the CLI's.
func TestPathReadAgainFindsEnvironmentPath(t *testing.T) {
	p := newPathEnv(t, [][2]string{{"environment:\n  set:\n", "environment:\n  path: [fakehelper]\n  set:\n"}}, fakebackend.PackOptions{})
	ps := p.core.byID["fake"]
	if pv := ps.view(); pv.exeErr == nil || !pv.pathMiss || !strings.Contains(pv.exeErr.Error(), "fakehelper, which the backend needs on its PATH, was not found on PATH when the core started") {
		t.Fatalf("at start: %+v", pv)
	}
	helperDir, otherDir := t.TempDir(), t.TempDir()
	if _, err := fakebackend.Install(fakeExe, helperDir, "fakehelper"); err != nil {
		t.Fatal(err)
	}
	if _, err := fakebackend.Install(fakeExe, otherDir, "unrelated"); err != nil {
		t.Fatal(err)
	}
	p.setPath(otherDir, helperDir, binDir)
	p.apiOK(alex, 201, "POST", "/tenants/"+p.tenant+"/connections", map[string]any{"pack_id": "fake", "name": "helper", "upstream_url": fakebackend.Host,
		"reason": reason("a program on the PATH read again")})
	p.grant(p.tenant, fakebackend.AllowAll)
	p.enable(p.tenant, "echo")
	echo := echoOf(t, p.exec("fake", "echo", "--repo", "a/b"))
	got := ""
	for k, v := range echo.Env {
		if strings.EqualFold(k, "PATH") {
			got = v
		}
	}
	if normal(got) != normal(helperDir) {
		t.Errorf("the backend's PATH is %q, want only %s", got, helperDir)
	}
}

// removePlatformRule removes the platform policy's rule for a pack, as a
// platform administrator would, so the pack is like one loaded after the
// core's first start.
func (e *env) removePlatformRule(packID string) {
	e.t.Helper()
	set := e.current("")
	for _, r := range set.Rules {
		if r.PackID == packID {
			e.apiOK(alex, 201, "POST", "/platform/policy/rules/"+r.ID+"/remove", map[string]string{"reason": reason("a pack loaded after the first start")})
			return
		}
	}
	e.t.Fatalf("the platform policy has no rule for %s", packID)
}

// TestPlatformRuleHint: a pack the platform policy has no rule for
// is refused with the command that adds one, by a run, by help and by the
// catalog; the onboarding status's next step names it too. Nothing is
// widened.
func TestPlatformRuleHint(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	e.enable(e.tenant, "echo")
	if r := e.exec("fake", "echo", "--repo", "a/b"); r.ExitCode != 0 {
		t.Fatalf("before: %s", brief(r))
	}
	e.removePlatformRule("fake")
	fix := `tg admin policy rule add --platform --effect allow --pack fake --command "*" --reason`
	r := e.exec("fake", "echo", "--repo", "a/b")
	if r.ExitCode != wire.ExitDenied || !strings.Contains(messages(r), "the platform policy does not allow fake echo") ||
		!strings.Contains(messages(r), "the platform policy has no rule for pack fake") || !strings.Contains(messages(r), fix) {
		t.Errorf("a run: %s", brief(r))
	}
	if h := e.call(wire.PathHelp, []string{"fake", "echo"}, nil); h.ExitCode != wire.ExitDenied || !strings.Contains(messages(h), fix) {
		t.Errorf("help: %s", brief(h))
	}
	status, code, data := e.apiAs(e.sessionToken(alex), "GET", "/me/catalog/fake/echo", nil)
	if status != 403 || code != "command_not_allowed" || !strings.Contains(string(data), "--pack fake --command") {
		t.Errorf("describe: %d %s %s", status, code, data)
	}
	// Nothing widened the policy: still no platform rule for fake.
	for _, ru := range e.current("").Rules {
		if ru.PackID == "fake" {
			t.Error("a platform rule for fake came back")
		}
	}

	// The onboarding status says it too.
	o := newOnboardEnv(t, onboardOptions{})
	o.removePlatformRule("fake")
	var list admin.OnboardingStatusList
	o.onboardOK(alex, o.tenant, "?pack_id=fake", nil, &list)
	if len(list.Items) != 1 || !strings.Contains(list.Items[0].NextStep, "Not set up yet") || !strings.Contains(list.Items[0].NextStep, fix) {
		t.Errorf("status: %+v", list.Items)
	}
}

// TestDescribeNamesTheEnvironments: a command allowed only per
// environment, described with none, is refused with the environments it is
// allowed in; with one, it is described.
func TestDescribeNamesTheEnvironments(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, envOptions{noConnection: true}, fakebackend.PackOptions{HasEnvironments: true}, "")
	e.enable(e.tenant, "echo")
	// A connection in dev, sit and uat (an environment's rules apply to
	// its connection); allow rules in dev and uat only.
	for _, env := range []string{"dev", "sit", "uat"} {
		e.apiOK(alex, 201, "POST", "/tenants/"+e.tenant+"/connections", map[string]any{"pack_id": "fake", "name": "fake-" + env, "upstream_url": fakebackend.Host,
			"environment_id": env, "reason": reason("a fake connection in " + env)})
	}
	for _, env := range []string{"dev", "uat"} {
		e.apiOK(alex, 201, "POST", "/tenants/"+e.tenant+"/policy/rules", map[string]any{"effect": "allow", "pack_id": "fake", "command_pattern": "*",
			"environment_id": env, "reason": reason("allow fake in " + env)})
	}
	tok := e.sessionToken(alex)
	status, code, data := e.apiAs(tok, "GET", "/me/catalog/fake/echo", nil)
	var eb struct {
		Error struct{ Message string } `json:"error"`
	}
	_ = json.Unmarshal(data, &eb)
	if status != 403 || code != "command_not_allowed" || !strings.Contains(eb.Error.Message, "without an environment") ||
		!strings.Contains(eb.Error.Message, "allowed with --env dev, uat") {
		t.Errorf("no environment: %d %s %s", status, code, data)
	}
	if status, _, data := e.apiAs(tok, "GET", "/me/catalog/fake/echo?environment=dev", nil); status != 200 {
		t.Errorf("with --env dev: %d %s", status, data)
	}
	// Allowed nowhere: the plain refusal.
	if status, _, data := e.apiAs(tok, "GET", "/me/catalog/fake/show", nil); status != 403 || strings.Contains(string(data), "allowed with --env") {
		t.Errorf("a command not enabled: %d %s", status, data)
	}
}
