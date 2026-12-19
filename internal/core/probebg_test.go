package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Tests of the version probes that run in the background after the core
// starts (a cold sf took longer than the probe's limit
// and the client's 20 s start window), of a pack's own probe limit
// (executable.version.probe_seconds), and of the whitelisted targets a
// target_missing refusal names. A probe that must fail is held by the fake
// (FAKEBK_PROBE_HOLD: no answer while a file the test creates exists) under
// a short limit, so it fails whether the fake started within the limit or
// not. A probe that is held and then must succeed is held by a probeGate at
// the core's ProbeHook, before the fake starts and before the probe's limit
// counts, so no hold, however long the machine takes, eats into the limit.
// Every check is on order and state, never on how long anything took. No
// real backend is run.

// writeSecondFake writes a copy of the fake pack as pack fake2, command word
// fake2, whose probe is never held: the pack whose requests must not wait
// for the fake's probe.
func writeSecondFake(t *testing.T, packs string) {
	t.Helper()
	src := t.TempDir()
	if err := fakebackend.WritePack(src, fakebackend.PackOptions{}); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(packs, "fake2")
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	for file, repl := range map[string][][2]string{
		"pack.yaml":    {{"id: fake\n", "id: fake2\n"}, {"command: fake\n", "command: fake2\n"}},
		"grammar.yaml": {{"pack: fake\n", "pack: fake2\n"}},
		"tests.yaml":   {{"pack: fake\n", "pack: fake2\n"}},
	} {
		data, err := os.ReadFile(filepath.Join(src, "fake", file))
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		for _, r := range repl {
			if strings.Count(text, r[0]) != 1 {
				t.Fatalf("the fake %s does not hold %q once", file, r[0])
			}
			text = strings.Replace(text, r[0], r[1], 1)
		}
		if err := os.WriteFile(filepath.Join(dst, file), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// allowBothFakes allows echo on a/b in both fake packs.
const allowBothFakes = `schema: tg-policy/v0
allow:
  - name: fake-echo
    pack: fake
    commands: ["echo"]
    targets:
      repository: ["a/b"]
  - name: fake2-echo
    pack: fake2
    commands: ["echo"]
    targets:
      repository: ["a/b"]
`

// waitUntil waits until cond holds: a state a test must see before it goes
// on (a probe running, a request parked), never a duration. It gives up,
// failing, after two minutes, the longest the fake holds a probe.
func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("waited two minutes for: %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// probeGate holds the version probes of one pack at the core's ProbeHook
// (env.probeHook) until the test opens it: under the pack's probe lock, before
// the program starts and before the probe's limit counts. It records the
// limit of every probe that reaches the hook, of any pack.
type probeGate struct {
	pack    string
	entered chan time.Duration // one send per held probe: its limit
	release chan struct{}
	once    sync.Once
	mu      sync.Mutex
	limits  map[string][]time.Duration
}

func newProbeGate(packID string) *probeGate {
	return &probeGate{pack: packID, entered: make(chan time.Duration, 16), release: make(chan struct{}),
		limits: map[string][]time.Duration{}}
}

// hook is the core's ProbeHook. A held probe waits for open, or for the core
// to close (ctx).
func (g *probeGate) hook(ctx context.Context, packID string, limit time.Duration) {
	g.mu.Lock()
	g.limits[packID] = append(g.limits[packID], limit)
	g.mu.Unlock()
	if packID != g.pack {
		return
	}
	select {
	case g.entered <- limit:
	default:
	}
	select {
	case <-g.release:
	case <-ctx.Done():
	}
}

// reached waits until a probe of the gate's pack is held at the gate, and
// gives its limit. Like waitUntil, it gives up, failing, after two minutes.
func (g *probeGate) reached(t *testing.T) time.Duration {
	t.Helper()
	select {
	case limit := <-g.entered:
		return limit
	case <-time.After(2 * time.Minute):
		t.Fatalf("waited two minutes for a probe of %s to reach the gate", g.pack)
		return 0
	}
}

// open lets every held probe, and every later one, go on.
func (g *probeGate) open() { g.once.Do(func() { close(g.release) }) }

// limitsOf is the limit of each probe of a pack that reached the hook.
func (g *probeGate) limitsOf(packID string) []time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]time.Duration(nil), g.limits[packID]...)
}

// startGated restarts the env's core with its start probes in the
// background and gate as its ProbeHook. The gate is opened before the core
// stops at the end of the test, so a test that fails while a probe is held
// never leaves the core's stop waiting for it.
func (e *env) startGated(gate *probeGate) {
	e.t.Helper()
	e.stopCore()
	e.background = true
	e.probeHook = gate.hook
	e.start(nil)
	e.t.Cleanup(gate.open)
}

// pinnedConnection adds an active connection of a pack, pinned to a version
// row, written straight into the database.
func (e *env) pinnedConnection(packID, versionID string) *storage.Connection {
	e.t.Helper()
	conn := &storage.Connection{ID: ids.New(), PackID: packID, Name: packID + "-" + ids.New()[20:], UpstreamURL: fakebackend.Host,
		CredentialRefID: e.credRef(e.tenant, storage.ProviderHost, "host"), BackendVersionID: versionID, Status: storage.StatusActive,
		LastHealthStatus: storage.HealthNotChecked, CreatedAt: time.Now()}
	e.write(func(tx storage.Tx) error { return tx.Tenant(e.tenant).InsertConnection(conn) })
	return conn
}

// TestStartProbesRunInTheBackground: the core answers while a pack's start
// probe is held (slower than the client's start window): status at once, a
// command and help for another pack without waiting for it. A command for
// the pack and the pack list (tg admin pack list) wait for that probe, and
// it is the only probe that runs: the command runs on the version it read,
// and the list shows the host row it recorded. The pack's own limit
// (probe_seconds) applies to the probe it runs, not the core's default,
// which another pack's probe gets.
func TestStartProbesRunInTheBackground(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	packs := filepath.Join(dir, "packs")
	probed := filepath.Join(t.TempDir(), "probed")
	// The fake reports 1.2.4 this time, and sets its own probe limit, the
	// most a pack may set.
	writeFakePack(t, packs, fakebackend.PackOptions{Env: map[string]string{"FAKEBK_VERSION": "1.2.4",
		"FAKEBK_PROBED": filepath.ToSlash(probed)}},
		[][2]string{{"  version:\n", fmt.Sprintf("  version:\n    probe_seconds: %d\n", pack.MaxProbeSeconds)}})
	writeSecondFake(t, packs)
	if err := fakebackend.WriteConfig(dir, packs); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, dir: dir, packs: packs}
	e.start(nil)
	e.tenant = e.core.LocalPerson().DefaultTenantID
	if !e.core.byID["fake"].view().unprobed || probeCount(t, probed) != 0 {
		t.Fatal("the fake was probed at its first start, with no connection")
	}
	e.grant(e.tenant, allowBothFakes)
	// A host row for the version the start probe will read, not installed
	// yet, and a connection pinned to it; and a fake2 connection.
	row := &storage.BackendVersion{ID: ids.New(), PackID: "fake", Version: "1.2.4", Origin: storage.OriginHost,
		InstallPath: e.core.byID["fake"].view().exe, Status: storage.VersionRetired}
	e.write(func(tx storage.Tx) error { return tx.Platform().InsertBackendVersion(row) })
	e.pinnedConnection("fake", row.ID)
	e.pinnedConnection("fake2", e.hostVersion("fake2"))

	// Restart with the fake's probe held at the gate, and the core's default
	// limit, which the fake's own limit replaces.
	gate := newProbeGate("fake")
	e.startGated(gate)
	ps := e.core.byID["fake"]
	if !ps.pending.Load() || !ps.view().unprobed {
		t.Fatalf("start waited for the held probe: pending %t, view %+v", ps.pending.Load(), ps.view())
	}
	if got := e.core.probeLimitOf(ps); got != pack.MaxProbeSeconds*time.Second {
		t.Errorf("the fake's probe limit is %s, want its own %ds", got, pack.MaxProbeSeconds)
	}
	if got := e.core.probeLimitOf(e.core.byID["fake2"]); got != defaultProbeTimeout {
		t.Errorf("fake2's probe limit is %s, want the core's default %s", got, defaultProbeTimeout)
	}

	// Status answers at once, and fake2's command and the fake's help (one
	// grammar: no version needed) are not held up by the fake's probe.
	if resp, data := e.request(http.MethodGet, wire.PathHealth, "", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("health while a probe is held: %d %s", resp.StatusCode, data)
	}
	if r := e.exec("fake2", "echo", "-R", "a/b"); r.ExitCode != 0 {
		t.Fatalf("fake2 while the fake's probe is held: %s", brief(r))
	}
	if r := e.call(wire.PathHelp, []string{"fake"}, nil); r.ExitCode != 0 || !strings.Contains(string(r.Stdout), "echo") {
		t.Errorf("help for the fake while its probe is held: %s", brief(r))
	}
	if !ps.pending.Load() {
		t.Fatal("the fake's probe finished while it was held")
	}

	// A command for the fake and the pack list wait for its probe: once the
	// start probe runs (at the gate, holding the lock, the fake not started
	// yet), both are seen parked before the gate opens. The start probe runs
	// on the fake's own limit.
	if limit := gate.reached(t); limit != pack.MaxProbeSeconds*time.Second {
		t.Errorf("the fake's start probe runs on a limit of %s, want its own %ds", limit, pack.MaxProbeSeconds)
	}
	if n := probeCount(t, probed); n != 0 {
		t.Fatalf("%d probes of the fake started while its probe was held at the gate", n)
	}
	ran := make(chan string, 1)
	go func() {
		r := e.exec("fake", "echo", "-R", "a/b")
		if r.ExitCode != 0 {
			ran <- brief(r)
			return
		}
		ran <- ""
	}()
	listed := make(chan []byte, 1)
	go func() { listed <- e.apiOK(alex, 200, "GET", "/tenants/"+e.tenant+"/integrations", nil) }()
	waitUntil(t, "the command and the pack list wait for the probe", func() bool { return e.core.probeWaiters.Load() == 2 })
	select {
	case msg := <-ran:
		t.Fatalf("the fake's command answered while its probe was held (%q)", msg)
	case data := <-listed:
		t.Fatalf("the pack list answered while the fake's probe was held: %s", data)
	default:
	}
	gate.open()
	if msg := <-ran; msg != "" {
		t.Errorf("the fake's command after its probe: %s", msg)
	}
	var page struct {
		Items []admin.IntegrationView `json:"items"`
	}
	if err := json.Unmarshal(<-listed, &page); err != nil {
		t.Fatal(err)
	}
	installed := ""
	for _, it := range page.Items {
		if it.Pack.Pack == nil || it.Pack.ID != "fake" {
			continue
		}
		for _, v := range it.BackendVersions {
			if v.Origin == storage.OriginHost && v.Status == storage.VersionInstalled {
				installed += v.Version + " "
			}
		}
	}
	if installed != "1.2.4 " {
		t.Errorf("the pack list shows installed host versions %q, want the one the probe read, 1.2.4", installed)
	}
	<-e.core.probesDone
	if n := probeCount(t, probed); n != 1 {
		t.Errorf("%d probes of the fake, want 1: the command and the list waited for the start probe", n)
	}
	// The probes this core ran: the fake's on its own limit, fake2's on the
	// core's default.
	if got := gate.limitsOf("fake"); len(got) != 1 || got[0] != pack.MaxProbeSeconds*time.Second {
		t.Errorf("the fake's probes ran on limits %v, want one on its own %ds", got, pack.MaxProbeSeconds)
	}
	if got := gate.limitsOf("fake2"); len(got) != 1 || got[0] != defaultProbeTimeout {
		t.Errorf("fake2's probes ran on limits %v, want one on the core's default %s", got, defaultProbeTimeout)
	}
	if pv := ps.view(); ps.pending.Load() || pv.version != "1.2.4" || pv.hostVersionID != row.ID {
		t.Errorf("after the probe: pending %t, version %q, row %q", ps.pending.Load(), pv.version, pv.hostVersionID)
	}
	if e.logCount("pack fake: reading the version of ") != 0 || e.logCount("version 1.2.4, grammar grammar.yaml, verified true (") != 1 {
		t.Errorf("the log does not show one successful probe:\n%s", e.logs.String())
	}
}

// TestFailedBackgroundProbeNeverPins: a start probe that fails in the
// background (held past the limit) still never pins: a connection written
// while it runs waits for it, reads the version again, and is refused; no
// connection is pinned to the unknown version; the first command reads it
// again once and is refused naming the probe's error.
func TestFailedBackgroundProbeNeverPins(t *testing.T) {
	t.Parallel()
	held := filepath.Join(t.TempDir(), "hold")
	e := newEnvWith(t, envOptions{}, fakebackend.PackOptions{Env: map[string]string{"FAKEBK_PROBE_HOLD": filepath.ToSlash(held)}}, fakebackend.AllowAll)
	e.enable(e.tenant, "echo")
	first := e.conn.BackendVersionID
	if first == "" || e.version(first).Version != "1.2.3" {
		t.Fatalf("the first connection pins %q", first)
	}
	hold(t, held, true)
	e.stopCore()
	e.background = true
	e.probeTimeout = shortProbe
	e.start(nil)

	tp := "/tenants/" + e.tenant + "/connections"
	status, code, data := e.api(alex, "POST", tp, map[string]any{"pack_id": "fake", "name": "while-held", "upstream_url": fakebackend.Host,
		"reason": reason("a connection while the start probe is held")})
	if status != 422 || code != "backend_version_required" || !strings.Contains(string(data), "never pinned to an unknown version") {
		t.Fatalf("an add while the start probe is held: %d %s %s", status, code, data)
	}
	<-e.core.probesDone
	ps := e.core.byID["fake"]
	if pv := ps.view(); ps.pending.Load() || pv.version != admin.UnknownVersion || !strings.Contains(pv.probeErr, "timed out after "+shortProbe.String()) {
		t.Fatalf("after the held start probe: pending %t, version %q, error %q", ps.pending.Load(), pv.version, pv.probeErr)
	}
	unknown := rowOf(e.hostRows("fake"), admin.UnknownVersion)
	if unknown == nil {
		t.Fatal("no row records the unknown version")
	}
	err := e.core.DB().Read(context.Background(), func(tx storage.Tx) error {
		conns, err := tx.Tenant(e.tenant).ListConnections(storage.Page{})
		for _, c := range conns {
			if c.BackendVersionID == unknown.ID {
				t.Errorf("connection %s is pinned to the unknown version", c.Name)
			}
			if c.Name == "while-held" {
				t.Error("the connection written while the probe was held was stored")
			}
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.connPin(e.tenant, e.conn.ID); got != first {
		t.Errorf("the first connection's pin moved to %q", got)
	}
	// The first command reads it again once (held: it fails too) and is
	// refused; nothing runs on an unknown version.
	failed := e.logCount("pack fake: reading the version of ")
	r := e.exec("fake", "echo", "-R", "a/b")
	if r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "nothing runs on an unknown version") {
		t.Errorf("a command after the start probe failed: %s", brief(r))
	}
	if n := e.logCount("pack fake: reading the version of "); n != failed+1 {
		t.Errorf("%d probes by the first command, want 1 (the retry)", n-failed)
	}
}

// TestPackProbeLimitIsHonoured: a pack's executable.version.probe_seconds
// bounds its probe in place of the core's default: the probe runs on the
// pack's limit (the limit the core's ProbeHook is given), a held probe, which
// never answers, fails at it, and the error names it. Released, the next add
// reads the version again and pins it; that read runs with the pack's limit
// taken out (the core restarted on the default limit), so no step needs the
// fake to answer within the pack's 1 s.
func TestPackProbeLimitIsHonoured(t *testing.T) {
	t.Parallel()
	held := filepath.Join(t.TempDir(), "hold")
	dir := t.TempDir()
	packs := filepath.Join(dir, "packs")
	opts := fakebackend.PackOptions{Env: map[string]string{"FAKEBK_PROBE_HOLD": filepath.ToSlash(held)}}
	writeFakePack(t, packs, opts, [][2]string{{"  version:\n", "  version:\n    probe_seconds: 1\n"}})
	if err := fakebackend.WriteConfig(dir, packs); err != nil {
		t.Fatal(err)
	}
	// A gate for no pack: it holds nothing and records every probe's limit.
	gate := newProbeGate("")
	e := &env{t: t, dir: dir, packs: packs, probeTimeout: shortProbe, probeHook: gate.hook}
	e.start(nil)
	e.tenant = e.core.LocalPerson().DefaultTenantID
	ps := e.core.byID["fake"]
	if got := e.core.probeLimitOf(ps); got != time.Second {
		t.Fatalf("the probe limit is %s, want the pack's 1s", got)
	}
	hold(t, held, true)
	body := map[string]any{"pack_id": "fake", "name": "first", "upstream_url": fakebackend.Host, "reason": reason("a connection on a held probe")}
	if status, code, _ := e.api(alex, "POST", "/tenants/"+e.tenant+"/connections", body); status != 422 || code != "backend_version_required" {
		t.Fatalf("an add on a held probe: %d %s", status, code)
	}
	if pv := ps.view(); !strings.Contains(pv.probeErr, "timed out after 1s") {
		t.Errorf("the probe's error %q does not name the pack's limit", pv.probeErr)
	}
	if got := gate.limitsOf("fake"); len(got) != 1 || got[0] != time.Second {
		t.Errorf("the fake's probes ran on limits %v, want one on the pack's 1s (not the core's %s)", got, shortProbe)
	}

	// Released, with the pack's limit taken out and the core on its default.
	hold(t, held, false)
	e.stopCore()
	writeFakePack(t, packs, opts, nil)
	e.probeTimeout = 0
	e.start(nil)
	if got := e.core.probeLimitOf(e.core.byID["fake"]); got != defaultProbeTimeout {
		t.Fatalf("without probe_seconds the probe limit is %s, want the core's default %s", got, defaultProbeTimeout)
	}
	pin := connectionPin(t, e, e.apiOK(alex, 201, "POST", "/tenants/"+e.tenant+"/connections", body))
	if pin.Version != "1.2.3" {
		t.Errorf("pinned %+v after the hold", pin)
	}
	if got := gate.limitsOf("fake"); len(got) != 2 || got[1] != defaultProbeTimeout {
		t.Errorf("the fake's probes ran on limits %v, want the second on the core's default %s", got, defaultProbeTimeout)
	}
}

// TestTargetMissingNamesWhitelistedTargets: a command refused because its
// required target is missing names the targets of that kind the caller's
// whitelist allows in the request's environment, at most ten then how many
// more; under a scope token only the scope's own; never a target the
// platform's whitelist (which the caller does not read) keeps out, nor one
// of another environment. Every pack: the fake here.
func TestTargetMissingNamesWhitelistedTargets(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	line := func(r *wire.ExecResponse) string {
		t.Helper()
		if r.ExitCode != wire.ExitRefused || !strings.Contains(messages(r), "refused (target_missing)") {
			t.Fatalf("not a target_missing refusal: %s", brief(r))
		}
		for _, m := range r.Messages {
			if strings.HasPrefix(m, "give ") {
				return m
			}
		}
		return ""
	}
	want := "give -R (--repo), one of the repository targets your whitelist allows: a/b, g/*"
	if got := line(e.exec("fake", "echo")); got != want {
		t.Errorf("echo with no target: %q, want %q", got, want)
	}
	// A scope token: only the scope's own targets, an entry wider than the
	// scope shown as the scope's pattern.
	sess := e.sessionToken(alex)
	sc := e.newScope(sess, e.tenant, scopeBody([]string{"fake echo"}, []string{"fake repository g/x"}))
	if got := line(e.execAs(sc.Token, "fake", "echo")); got != "give -R (--repo), one of the repository targets your whitelist allows: g/x" {
		t.Errorf("under a scope: %q", got)
	}
	// Capped at ten.
	for i := 0; i < 12; i++ {
		e.whitelistIn(e.tenant, "fake", "repository", fmt.Sprintf("r/%02d", i), "")
	}
	if got := line(e.exec("fake", "echo")); !strings.HasSuffix(got, ": a/b, g/*, r/00, r/01, r/02, r/03, r/04, r/05, r/06, r/07 and 4 more") {
		t.Errorf("fourteen entries: %q", got)
	}
	// The platform's whitelist is a ceiling: what it keeps out is not
	// named, and its own entries are never shown.
	e.apiOK(alex, 201, "POST", "/platform/policy/whitelist", map[string]any{"pack_id": "fake", "target_kind": "repository", "pattern": "g/*",
		"reason": reason("platform ceiling")})
	if got := line(e.exec("fake", "echo")); got != "give -R (--repo), one of the repository targets your whitelist allows: g/*" {
		t.Errorf("under the platform's ceiling: %q", got)
	}
	e.apiOK(alex, 201, "POST", "/platform/policy/whitelist", map[string]any{"pack_id": "fake", "target_kind": "repository", "pattern": "p/only",
		"reason": reason("platform entry no tenant has")})
	if got := line(e.exec("fake", "echo")); strings.Contains(got, "p/only") {
		t.Errorf("a platform entry is named: %q", got)
	}

	// Environments: an entry of another environment is not named.
	v := newEnvWith(t, envOptions{noConnection: true}, fakebackend.PackOptions{HasEnvironments: true}, fakebackend.AllowAll)
	dev := v.envID(v.tenant, "dev")
	v.addEnvConnection(v.tenant, "dev.example.test", dev)
	v.whitelistIn(v.tenant, "fake", "repository", "d/*", dev)
	v.whitelistIn(v.tenant, "fake", "repository", "u/*", v.envID(v.tenant, "uat"))
	r := v.callAs(nil, wire.PathExec, wire.ExecRequest{Args: []string{"fake", "echo"}, Env: "dev"})
	if got := line(r); got != "give -R (--repo), one of the repository targets your whitelist allows in environment dev: a/b, d/*, g/*" {
		t.Errorf("in dev: %q", got)
	}
}

// TestUnknownPinMovesBeforeTheFirstCommand: a connection pinned to an
// unknown host version, whose pack's start probe is still running when the
// first command comes, runs that first command: the command waits for the
// probe before its connection is read, the probe moves the pin to the one
// verified installed version, and the command is decided on the moved pin.
func TestUnknownPinMovesBeforeTheFirstCommand(t *testing.T) {
	t.Parallel()
	probed := filepath.Join(t.TempDir(), "probed")
	e := newEnvWith(t, envOptions{noConnection: true}, fakebackend.PackOptions{Env: map[string]string{
		"FAKEBK_PROBED": filepath.ToSlash(probed)}}, fakebackend.AllowAll)
	e.enable(e.tenant, "echo")
	known := e.hostVersion("fake") // the 1.2.3 row, read once
	unknown := &storage.BackendVersion{ID: ids.New(), PackID: "fake", Version: admin.UnknownVersion, Origin: storage.OriginHost,
		InstallPath: e.core.byID["fake"].view().exe, Status: storage.VersionInstalled}
	e.write(func(tx storage.Tx) error { return tx.Platform().InsertBackendVersion(unknown) })
	conn := e.pinnedConnection("fake", unknown.ID)

	gate := newProbeGate("fake")
	e.startGated(gate)
	gate.reached(t) // the fake's start probe runs, holding the lock
	ran := make(chan string, 1)
	go func() {
		r := e.exec("fake", "echo", "-R", "a/b")
		if r.ExitCode != 0 {
			ran <- brief(r)
			return
		}
		ran <- ""
	}()
	waitUntil(t, "the command waits for the probe", func() bool { return e.core.probeWaiters.Load() == 1 })
	gate.open()
	if msg := <-ran; msg != "" {
		t.Errorf("the first command on a pin the start probe moved: %s", msg)
	}
	if n := probeCount(t, probed); n != 2 {
		t.Errorf("%d probes, want 2 (hostVersion's, then the start probe)", n)
	}
	if got := e.connPin(e.tenant, conn.ID); got != known {
		t.Errorf("the pin is %q, want the verified installed %q", got, known)
	}
	if e.logCount("pinned to an unknown version moved to the one verified installed version: "+conn.Name) != 1 {
		t.Errorf("the move is not logged once:\n%s", e.logs.String())
	}
}

// TestOnboardingWaitsForTheStartProbe: onboarding a connection while the
// pack's start probe is held waits for that probe (probeNow) and pins the
// version it read, with no second probe.
func TestOnboardingWaitsForTheStartProbe(t *testing.T) {
	t.Parallel()
	probed := filepath.Join(t.TempDir(), "probed")
	o := onboardPack(onboardOptions{})
	o.Env["FAKEBK_PROBED"] = filepath.ToSlash(probed)
	e := newEnvWith(t, envOptions{noConnection: true}, o, "")
	// A connection in uat, so the pack is in use and probed at start.
	e.addEnvConnection(e.tenant, "uat.example.test", e.envID(e.tenant, "uat"))
	gate := newProbeGate("fake")
	e.startGated(gate)
	gate.reached(t) // the fake's start probe runs, holding the lock
	type answer struct {
		status int
		res    admin.OnboardingResult
		data   []byte
	}
	done := make(chan answer, 1)
	go func() {
		var a answer
		a.status, _, a.data = e.onboard(alex, e.tenant, "apply", applyBody(map[string]any{"host": fakebackend.Host}), &a.res)
		done <- a
	}()
	waitUntil(t, "onboarding waits for the probe", func() bool { return e.core.probeWaiters.Load() == 1 })
	select {
	case a := <-done:
		t.Fatalf("onboarding answered while the probe was held: %d %s", a.status, scrub(a.data))
	default:
	}
	gate.open()
	a := <-done
	if a.status != 200 || a.res.ConnectionID == nil {
		t.Fatalf("onboarding after the probe: %d %s", a.status, scrub(a.data))
	}
	if v := e.version(e.connPin(e.tenant, *a.res.ConnectionID)); v.Version != "1.2.3" || v.Origin != storage.OriginHost {
		t.Errorf("onboarding pinned %+v", v)
	}
	if n := probeCount(t, probed); n != 2 {
		t.Errorf("%d probes, want 2 (the first connection's, then the start probe)", n)
	}
}

// TestGrammarNowWaitsForAPendingVersion: help, the catalog and describe
// (grammarNow) wait for a pending start probe only for a pack whose version
// picks its grammar (several grammars) and a request with no pin, and then
// use the grammar the probe picked; with a pin, or one grammar, they never
// wait. The loader still takes one grammar per pack, so the packs here are
// built in memory and the "probe" is the test holding the probe lock.
func TestGrammarNowWaitsForAPendingVersion(t *testing.T) {
	t.Parallel()
	c := &Core{}
	c.probeCtx, c.probeCancel = context.WithCancel(context.Background())
	defer c.probeCancel()
	unread, read := &pack.Grammar{}, &pack.Grammar{}
	pending := func(grammars int) *packState {
		ps := &packState{pack: &pack.Pack{ID: "multi", Grammars: make([]pack.GrammarRef, grammars)}}
		ps.pv.Store(&probeView{unprobed: true, grammar: unread, grammarFile: "a.yaml"})
		ps.pending.Store(true)
		ps.probeMu.Lock() // the start probe runs
		return ps
	}
	got := func(ps *packState, v *storage.BackendVersion) chan *pack.Grammar {
		ch := make(chan *pack.Grammar, 1)
		go func() {
			g, _, _ := c.grammarNow(ps, v)
			ch <- g
		}()
		return ch
	}

	// A pin, or one grammar: no wait while the probe runs.
	multi := pending(2)
	if g := <-got(multi, &storage.BackendVersion{Version: "1.0.0"}); g != unread {
		t.Error("with a pin: not the start grammar")
	}
	one := pending(1)
	if g := <-got(one, nil); g != unread {
		t.Error("one grammar: not the start grammar")
	}
	if n := c.probeWaiters.Load(); n != 0 {
		t.Fatalf("%d waiters without a version to wait for", n)
	}

	// No pin and several grammars: it waits, then uses the probe's grammar.
	ch := got(multi, nil)
	waitUntil(t, "grammarNow waits for the probe", func() bool { return c.probeWaiters.Load() == 1 })
	select {
	case <-ch:
		t.Fatal("grammarNow answered while the probe ran")
	default:
	}
	multi.pv.Store(&probeView{grammar: read, grammarFile: "b.yaml"})
	multi.pending.Store(false)
	multi.probeMu.Unlock()
	if g := <-ch; g != read {
		t.Error("after the probe: not the grammar the version picked")
	}
}

// TestFailedProbeMovesUnknownPinToStoreVersion: a host probe that keeps
// failing still moves a connection pinned to an unknown version to the
// pack's one verified installed tool store version, as the start-time move
// does.
func TestFailedProbeMovesUnknownPinToStoreVersion(t *testing.T) {
	t.Parallel()
	held := filepath.Join(t.TempDir(), "hold")
	e := newEnvWith(t, envOptions{noConnection: true}, fakebackend.PackOptions{Env: map[string]string{"FAKEBK_PROBE_HOLD": filepath.ToSlash(held)}}, fakebackend.AllowAll)
	now := time.Now()
	unknown := &storage.BackendVersion{ID: ids.New(), PackID: "fake", Version: admin.UnknownVersion, Origin: storage.OriginHost,
		InstallPath: e.core.byID["fake"].view().exe, Status: storage.VersionInstalled}
	store := &storage.BackendVersion{ID: ids.New(), PackID: "fake", Version: "1.2.3", Origin: storage.OriginStore,
		InstallPath: fakeExe, Status: storage.VersionInstalled, CheckedAt: &now}
	e.write(func(tx storage.Tx) error {
		if err := tx.Platform().InsertBackendVersion(unknown); err != nil {
			return err
		}
		return tx.Platform().InsertBackendVersion(store)
	})
	conn := e.pinnedConnection("fake", unknown.ID)
	hold(t, held, true)
	e.core.probeLimit.Store(int64(shortProbe))
	body := map[string]any{"pack_id": "fake", "name": "second", "upstream_url": fakebackend.Host, "reason": reason("a connection on a held probe")}
	if status, code, _ := e.api(alex, "POST", "/tenants/"+e.tenant+"/connections", body); status != 422 || code != "backend_version_required" {
		t.Fatalf("an add on a held probe: %d %s", status, code)
	}
	if pv := e.core.byID["fake"].view(); pv.probeErr == "" {
		t.Fatal("the held probe did not fail")
	}
	if got := e.connPin(e.tenant, conn.ID); got != store.ID {
		t.Errorf("the unknown pin is %q, want the store version %q", got, store.ID)
	}
	hold(t, held, false)
}
