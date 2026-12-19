package core

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/config"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/toolstore"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Tests of the tool store. Archives of the fake backend are built in
// the test and served by an httptest TLS server; no test reaches a real
// network or runs a real backend.

var (
	fakeBinOnce sync.Once
	fakeBin     []byte
)

// fakeArchive is a zip holding a copy of the fake backend and the version
// it reports. The copy is this test binary, which TestMain makes the fake
// when started as fakebk, not cmd/fakebk: a sync writes a fresh copy, and
// on Windows a fresh copy of this binary starts in about a second the first
// time, one of the small fake in 3-11 s (D84).
func fakeArchive(t *testing.T, version string) []byte {
	t.Helper()
	fakeBinOnce.Do(func() {
		self, err := os.Executable()
		if err == nil {
			fakeBin, err = os.ReadFile(self)
		}
		if err != nil {
			t.Fatal(err)
		}
	})
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range map[string][]byte{fakebackend.ExeName(): fakeBin, fakebackend.VersionFile: []byte(version + "\n")} {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sha(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// archiveServer serves archives by path over TLS.
type archiveServer struct {
	*httptest.Server
	mu    sync.Mutex
	files map[string][]byte
}

func newArchiveServer(t *testing.T) *archiveServer {
	s := &archiveServer{files: map[string][]byte{}}
	s.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/to-http" {
			http.Redirect(w, r, "http://"+r.Host+"/fake-1.5.0.zip", http.StatusFound)
			return
		}
		s.mu.Lock()
		data, ok := s.files[r.URL.Path]
		s.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	}))
	t.Cleanup(s.Close)
	return s
}

// lockEntry is one entry of a test lock file.
type lockEntry struct {
	pack, version, path, sum string
}

// lockFile writes a lock file of entries for this platform.
func lockFile(t *testing.T, file string, srv *archiveServer, entries ...lockEntry) {
	t.Helper()
	var b strings.Builder
	b.WriteString("schema: tg-lock/v0\ntools:\n")
	if len(entries) == 0 {
		b.Reset()
		b.WriteString("schema: tg-lock/v0\ntools: []\n")
	}
	for _, e := range entries {
		fmt.Fprintf(&b, "  - pack: %s\n    version: %s\n    platform: %s\n    url: %s%s\n    sha256: %s\n    unpack: zip\n    executable: %s\n",
			e.pack, e.version, toolstore.CurrentPlatform(), srv.URL, e.path, e.sum, fakebackend.ExeName())
	}
	if err := os.WriteFile(file, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

// storeEnv is a core with the fake CLI and MCP packs, a lock file and an
// archive server.
type storeEnv struct {
	*env
	srv  *archiveServer
	lock string
}

// serve makes an archive of the fake for a version and returns its entry.
func (s *storeEnv) serve(t *testing.T, pack, version string) lockEntry {
	return s.srv.serve(t, pack, version)
}

// serve makes an archive of the fake for a version, serves it and returns
// its lock entry.
func (s *archiveServer) serve(t *testing.T, pack, version string) lockEntry {
	data := fakeArchive(t, version)
	path := "/" + pack + "-" + version + ".zip"
	s.mu.Lock()
	s.files[path] = data
	s.mu.Unlock()
	return lockEntry{pack: pack, version: version, path: path, sum: sha(data)}
}

func newStoreEnv(t *testing.T, entries func(s *storeEnv) []lockEntry) *storeEnv {
	t.Helper()
	dir := t.TempDir()
	packs := filepath.Join(dir, "packs")
	// A slot for each of TestStoreTwoVersionsAtOnce's 16 requests, so none
	// waits in the queue: the first start of a freshly written program can
	// be slow (a virus scan on Windows), and the test is about two versions
	// running at once, not about the queue.
	if err := fakebackend.WritePack(packs, fakebackend.PackOptions{Concurrency: 16}); err != nil {
		t.Fatal(err)
	}
	if err := fakebackend.WriteMCPPack(packs, fakebackend.MCPPackOptions{}); err != nil {
		t.Fatal(err)
	}
	host := filepath.Join(dir, "mcp-host")
	if err := os.MkdirAll(host, 0o755); err != nil {
		t.Fatal(err)
	}
	s := &storeEnv{srv: newArchiveServer(t), lock: filepath.Join(dir, "tools.lock.yaml")}
	lockFile(t, s.lock, s.srv, entries(s)...)
	cfg := fakebackend.MCPServerConfig(fakebackend.MCPPackID, host) + "\ntools:\n  lock_file: tools.lock.yaml"
	if err := fakebackend.WriteConfig(dir, packs, cfg); err != nil {
		t.Fatal(err)
	}
	if err := fakebackend.WritePolicy(dir, fakebackend.AllowAll); err != nil {
		t.Fatal(err)
	}
	s.env = &env{t: t, dir: dir, packs: packs, toolsClient: s.srv.Client()}
	s.start(nil)
	s.tenant = s.core.LocalPerson().DefaultTenantID
	return s
}

// sync calls POST /platform/tools/sync as alex and decodes the answer.
func (s *storeEnv) sync(dry bool) admin.ToolsSyncResult {
	s.t.Helper()
	body := map[string]any{"dry_run": dry}
	if !dry {
		body["reason"] = reason("install the reviewed versions")
	}
	var res admin.ToolsSyncResult
	if err := json.Unmarshal(s.apiOK(alex, 200, "POST", "/platform/tools/sync", body), &res); err != nil {
		s.t.Fatal(err)
	}
	return res
}

func entryOf(t *testing.T, res admin.ToolsSyncResult, pack, version string) admin.ToolEntry {
	t.Helper()
	for _, e := range res.Entries {
		if e.Pack == pack && e.Version == version {
			return e
		}
	}
	t.Fatalf("no entry %s %s in %+v", pack, version, res.Entries)
	return admin.ToolEntry{}
}

// pin moves a connection's pin through the admin API, as tg admin
// connection update --backend-version does.
func (s *storeEnv) pin(tenantID string, conn *storage.Connection, version string) {
	s.t.Helper()
	s.apiOK(alex, 200, "PATCH", "/tenants/"+tenantID+"/connections/"+conn.ID,
		map[string]any{"backend_version_id": version, "reason": reason("move the pin to " + version)})
}

func (s *storeEnv) echoAs(who *LocalUser) fakebackend.Echo {
	s.t.Helper()
	r := s.callAs(who, wire.PathExec, wire.ExecRequest{Args: []string{"fake", "echo", "-R", "a/b"}})
	var echo fakebackend.Echo
	if r.ExitCode != 0 || json.Unmarshal(r.Stdout, &echo) != nil {
		s.t.Fatalf("echo as %s: %+v", who.DisplayName, r)
	}
	return echo
}

func (s *storeEnv) versionFolder(pack, version string) string {
	return filepath.Join(s.dir, state.ToolsDir, pack, version, toolstore.CurrentPlatform())
}

// TestStoreTwoVersionsAtOnce installs two versions of the fake from the
// lock file, pins them on two connections in two tenants, and runs both at
// the same moment: each answers with its own version, from its own folder.
func TestStoreTwoVersionsAtOnce(t *testing.T) {
	s := newStoreEnv(t, func(s *storeEnv) []lockEntry {
		return []lockEntry{s.serve(t, "fake", "1.5.0"), s.serve(t, "fake", "1.6.0")}
	})
	// Before a sync, both are declared and nothing is in the store.
	for _, v := range []string{"1.5.0", "1.6.0"} {
		if e := entryOf(t, s.sync(true), "fake", v); e.State != storage.VersionDeclared || e.Action != "none" {
			t.Errorf("before sync: %+v", e)
		}
	}
	if _, err := os.Stat(filepath.Join(s.dir, state.ToolsDir, "fake")); !os.IsNotExist(err) {
		t.Fatal("a dry run installed something")
	}
	res := s.sync(false)
	for _, v := range []string{"1.5.0", "1.6.0"} {
		e := entryOf(t, res, "fake", v)
		want := filepath.Join(s.versionFolder("fake", v), fakebackend.ExeName())
		if e.State != storage.VersionInstalled || e.Action != "installed" || e.InstallPath == nil || *e.InstallPath != want {
			t.Errorf("%s: %+v", v, e)
		}
		row := s.version(*e.BackendVersionID)
		if row.Origin != storage.OriginStore || row.Checksum != "sha256:"+e.SHA256 || row.ExecutableChecksum != "sha256:"+sha(fakeBin) || row.SourceURL != e.URL {
			t.Errorf("%s row: %+v", v, row)
		}
	}
	if n := auditActions(t, s.env)[storage.ActionToolsSync]; n != 1 {
		t.Errorf("%d tools.sync events", n)
	}
	// A second sync installs nothing again.
	for _, e := range s.sync(false).Entries {
		if e.Action != "none" || e.State != storage.VersionInstalled {
			t.Errorf("second sync: %+v", e)
		}
	}

	_, blairTenant := s.addPerson(blair)
	s.grant(blairTenant, fakebackend.AllowAll)
	s.pin(s.tenant, s.conn(), "1.5.0")
	blairConn := s.addConnection(blairTenant, "blair.example.test", s.hostVersion("fake"))
	s.pin(blairTenant, blairConn, "1.6.0")

	results := make([]fakebackend.Echo, 16)
	msgs := make([]string, 16)
	var wg sync.WaitGroup
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			who := alex
			if i%2 == 1 {
				who = blair
			}
			r := s.callAs(who, wire.PathExec, wire.ExecRequest{Args: []string{"fake", "echo", "-R", "a/b"}})
			_ = json.Unmarshal(r.Stdout, &results[i])
			msgs[i] = fmt.Sprintf("exit %d: %s", r.ExitCode, messages(r))
		}()
	}
	wg.Wait()
	for i, echo := range results {
		want := "1.5.0"
		if i%2 == 1 {
			want = "1.6.0"
		}
		if echo.Version != want || normal(filepath.Dir(echo.Exe)) != normal(s.versionFolder("fake", want)) {
			t.Errorf("request %d answered %q from %s, want %s (%s)", i, echo.Version, echo.Exe, want, msgs[i])
		}
	}
}

// conn returns alex's fake connection, adding it on first use.
func (s *storeEnv) conn() *storage.Connection {
	if s.env.conn == nil {
		s.env.conn = s.addConnection(s.tenant, fakebackend.Host, "")
	}
	return s.env.conn
}

// TestStorePinMovesForwardAndBack is the upgrade and rollback flow: move a
// connection from the host version to a store version, on to a newer one,
// and back; each move changes what answers, and the record names the
// version.
func TestStorePinMovesForwardAndBack(t *testing.T) {
	s := newStoreEnv(t, func(s *storeEnv) []lockEntry {
		return []lockEntry{s.serve(t, "fake", "1.5.0"), s.serve(t, "fake", "1.6.0")}
	})
	s.sync(false)
	conn := s.conn()
	if v := s.echoAs(alex).Version; v != "1.2.3" {
		t.Fatalf("host version answered %q", v)
	}
	for _, step := range []string{"1.5.0", "1.6.0", "1.5.0"} {
		s.pin(s.tenant, conn, step)
		if v := s.echoAs(alex).Version; v != step {
			t.Errorf("pinned to %s, answered %s", step, v)
		}
		if rec := s.lastRecord(); s.version(rec.BackendVersionID).Version != step {
			t.Errorf("record names version %s, want %s", s.version(rec.BackendVersionID).Version, step)
		}
	}
	// Back to the host: the old behaviour returns.
	s.pin(s.tenant, conn, s.hostVersion("fake"))
	if v := s.echoAs(alex).Version; v != "1.2.3" {
		t.Errorf("rolled back to the host, answered %s", v)
	}
}

// TestStoreFailedEntries: a wrong checksum and a redirect to http each
// fail with their reason, leave no folder, and cannot be pinned; the
// entries that are right still install.
func TestStoreFailedEntries(t *testing.T) {
	s := newStoreEnv(t, func(s *storeEnv) []lockEntry {
		good := s.serve(t, "fake", "1.5.0")
		wrong := s.serve(t, "fake", "1.6.0")
		wrong.sum = sha([]byte("another archive"))
		redirected := lockEntry{pack: "fake", version: "1.7.0", path: "/to-http", sum: good.sum}
		return []lockEntry{good, wrong, redirected}
	})
	res := s.sync(false)
	if e := entryOf(t, res, "fake", "1.5.0"); e.State != storage.VersionInstalled {
		t.Errorf("the good entry: %+v", e)
	}
	for v, want := range map[string]string{"1.6.0": "checksum mismatch", "1.7.0": "redirect to a http URL"} {
		e := entryOf(t, res, "fake", v)
		if e.State != storage.VersionFailed || e.Action != "failed" || e.Reason == nil || !strings.Contains(*e.Reason, want) || e.InstallPath != nil {
			t.Errorf("%s: %+v", v, e)
		}
		if _, err := os.Stat(filepath.Join(s.dir, state.ToolsDir, "fake", v)); !os.IsNotExist(err) {
			t.Errorf("%s left a folder: %v", v, err)
		}
		s.apiCode(alex, 422, "backend_version_not_installed", "PATCH", "/tenants/"+s.tenant+"/connections/"+s.conn().ID,
			map[string]any{"backend_version_id": v, "reason": reason("pin a failed version")})
	}
	entries, _ := os.ReadDir(filepath.Join(s.dir, state.ToolsDir))
	for _, d := range entries {
		if d.Name() != "fake" {
			t.Errorf("the store holds %s", d.Name())
		}
	}
	// The failure stays recorded across a restart, with its reason.
	s.stopCore()
	s.start(nil)
	if e := entryOf(t, s.sync(true), "fake", "1.6.0"); e.State != storage.VersionFailed || e.Reason == nil || !strings.Contains(*e.Reason, "checksum mismatch") {
		t.Errorf("after restart: %+v", e)
	}
}

// TestStoreTamperedExecutableCaughtAtStart alters an installed executable:
// the next start marks the version failed, and its connection is refused
// with a message that says why. A folder the gateway has no record of is
// never used either.
func TestStoreTamperedExecutableCaughtAtStart(t *testing.T) {
	s := newStoreEnv(t, func(s *storeEnv) []lockEntry {
		return []lockEntry{s.serve(t, "fake", "1.5.0")}
	})
	if e := entryOf(t, s.sync(false), "fake", "1.5.0"); e.State != storage.VersionInstalled {
		t.Fatalf("%+v", e)
	}
	s.pin(s.tenant, s.conn(), "1.5.0")
	// The program is altered before it ever runs: Windows keeps a program
	// that just ran locked for a moment, and TestStorePinMovesForwardAndBack
	// already shows an installed version runs.
	s.stopCore()
	exe := filepath.Join(s.versionFolder("fake", "1.5.0"), fakebackend.ExeName())
	f, err := os.OpenFile(exe, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.Write([]byte("tampered"))
	f.Close()
	s.start(nil)
	r := s.exec("fake", "echo", "-R", "a/b")
	if r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "is failed") || !strings.Contains(messages(r), "changed since it was installed") {
		t.Errorf("a tampered executable ran: %+v", r)
	}
	if strings.Contains(string(r.Stdout), "1.5.0") {
		t.Error("the tampered program ran")
	}

	// A folder put in the store by hand, with no install record.
	s.stopCore()
	planted := s.serve(t, "fake", "1.8.0")
	lockFile(t, s.lock, s.srv, s.serve(t, "fake", "1.5.0"), planted)
	dir := s.versionFolder("fake", "1.8.0")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := fakebackend.Install(fakeExe, dir, fakebackend.Name); err != nil {
		t.Fatal(err)
	}
	s.start(nil)
	e := entryOf(t, s.sync(false), "fake", "1.8.0")
	if e.State != storage.VersionFailed || e.Reason == nil || !strings.Contains(*e.Reason, "no record of installing it") {
		t.Errorf("a planted folder: %+v", e)
	}
	if _, err := os.Stat(filepath.Join(dir, fakebackend.ExeName())); err != nil {
		t.Errorf("sync touched a folder it did not install: %v", err)
	}
}

// TestStoreLockChanges: an entry removed from the lock file is retired
// (its folder stays), a lock file with a mistake is refused whole with the
// line named, and a core does not start on one.
func TestStoreLockChanges(t *testing.T) {
	var keep, drop lockEntry
	s := newStoreEnv(t, func(s *storeEnv) []lockEntry {
		keep, drop = s.serve(t, "fake", "1.5.0"), s.serve(t, "fake", "1.6.0")
		return []lockEntry{keep, drop}
	})
	res := s.sync(false)
	dropID := *entryOf(t, res, "fake", "1.6.0").BackendVersionID
	lockFile(t, s.lock, s.srv, keep)
	// A dry run lists what the next sync will retire, as pending.
	res = s.sync(true)
	if len(res.Retired) != 1 || res.Retired[0].BackendVersionID != dropID || !res.Retired[0].Pending {
		t.Errorf("dry run before the sync: retired %+v", res.Retired)
	}
	res = s.sync(false)
	if len(res.Retired) != 1 || res.Retired[0].BackendVersionID != dropID || res.Retired[0].Pending {
		t.Errorf("retired %+v", res.Retired)
	}
	if v := s.version(dropID); v.Status != storage.VersionRetired {
		t.Errorf("row %+v", v)
	}
	// A later dry run still lists it, retired earlier, not pending; a sync
	// that retires nothing new lists nothing.
	res = s.sync(true)
	if len(res.Retired) != 1 || res.Retired[0].BackendVersionID != dropID || res.Retired[0].Pending {
		t.Errorf("dry run after the sync: retired %+v", res.Retired)
	}
	if res = s.sync(false); len(res.Retired) != 0 {
		t.Errorf("a sync that retired nothing: %+v", res.Retired)
	}
	// The integrations view gives the retired version's reason.
	var integ struct {
		Items []struct {
			BackendVersions []struct {
				ID           string  `json:"id"`
				StatusReason *string `json:"status_reason"`
			} `json:"backend_versions"`
		}
	}
	_ = json.Unmarshal(s.apiOK(alex, 200, "GET", "/tenants/"+s.tenant+"/integrations?limit=200", nil), &integ)
	found := false
	for _, it := range integ.Items {
		for _, bv := range it.BackendVersions {
			if bv.ID == dropID {
				found = bv.StatusReason != nil && strings.Contains(*bv.StatusReason, "no longer in the lock file")
			}
		}
	}
	if !found {
		t.Error("the integrations view does not give the retired version's status_reason")
	}
	if _, err := os.Stat(s.versionFolder("fake", "1.6.0")); err != nil {
		t.Errorf("a retired version's folder was removed: %v", err)
	}
	s.apiCode(alex, 422, "backend_version_not_installed", "PATCH", "/tenants/"+s.tenant+"/connections/"+s.conn().ID,
		map[string]any{"backend_version_id": dropID, "reason": reason("pin a retired version")})

	// A mistake in the lock file: refused whole, with its line.
	good, _ := os.ReadFile(s.lock)
	bad := strings.Replace(string(good), "url: https://", "url: http://", 1)
	if err := os.WriteFile(s.lock, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	status, code, body := s.api(alex, "POST", "/platform/tools/sync", map[string]any{"reason": reason("sync a bad lock")})
	if status != 422 || code != "lock_file_invalid" || !strings.Contains(string(body), "tools.lock.yaml:6: tools[0].url: must be an https URL") {
		t.Errorf("%d %s %s", status, code, body)
	}
	s.stopCore()
	cfg, err := config.Load(filepath.Join(s.dir, state.ConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := New(Options{StateDir: s.dir, Config: cfg, LocalUser: alex}); err == nil || !strings.Contains(err.Error(), "tools.lock.yaml:6:") {
		t.Errorf("a core started on a bad lock file: %v", err)
	}
}

// TestStoreSyncIsForPlatformAdminsOnly: a scope token and a person who is
// not a platform administrator cannot sync or list; the body takes nothing
// but a reason and dry_run, so no request can name what to install.
func TestStoreSyncIsForPlatformAdminsOnly(t *testing.T) {
	s := newStoreEnv(t, func(s *storeEnv) []lockEntry { return []lockEntry{s.serve(t, "fake", "1.5.0")} })
	s.addPerson(blair)
	for _, dry := range []bool{false, true} {
		s.apiCode(blair, 403, "forbidden", "POST", "/platform/tools/sync", map[string]any{"dry_run": dry, "reason": reason("blair syncs")})
	}
	s.grant(s.tenant, fakebackend.AllowAll)
	sc := s.newScope(s.sessionToken(alex), s.tenant, scopeBody([]string{"fake echo"}, nil))
	if status, code, _ := s.apiAs(sc.Token, "POST", "/platform/tools/sync", map[string]any{"reason": reason("a scope syncs")}); status != 403 || code != "scope_forbidden" {
		t.Errorf("scope token: %d %s", status, code)
	}
	for _, body := range []map[string]any{
		{"reason": reason("install from here"), "url": s.srv.URL + "/fake-1.5.0.zip"},
		{"reason": reason("install this"), "pack": "fake", "version": "1.9.0"},
		{"reason": reason("install this"), "entries": []any{}},
	} {
		s.apiCode(alex, 400, "invalid_body", "POST", "/platform/tools/sync", body)
	}
	s.apiCode(alex, 422, "reason_required", "POST", "/platform/tools/sync", map[string]any{})
	if _, err := os.Stat(filepath.Join(s.dir, state.ToolsDir, "fake")); !os.IsNotExist(err) {
		t.Error("a refused request installed something")
	}
	// The one route that installs, and nothing else names the store.
	var found []string
	for _, rt := range s.core.admin.Routes() {
		low := strings.ToLower(rt.Pattern)
		if strings.Contains(low, "tool") || strings.Contains(low, "install") || strings.Contains(low, "lock") || strings.Contains(low, "download") {
			found = append(found, rt.Method+" "+rt.Pattern)
			if rt.Rule != admin.RulePlatformAdmin || rt.Scope != admin.ScopeRefused {
				t.Errorf("%s %s: rule %s, scope %s", rt.Method, rt.Pattern, rt.Rule, rt.Scope)
			}
		}
	}
	if len(found) != 1 || found[0] != "POST /platform/tools/sync" {
		t.Errorf("tool store routes: %v", found)
	}
}

// TestStoreMCPServer installs a stand-in MCP server from the lock file and
// starts it from its install_path for a connection pinned to it, while a
// second connection runs the host install: two processes, two versions.
func TestStoreMCPServer(t *testing.T) {
	s := newStoreEnv(t, func(s *storeEnv) []lockEntry {
		return []lockEntry{s.serve(t, fakebackend.MCPPackID, "1.5.0")}
	})
	e := entryOf(t, s.sync(false), fakebackend.MCPPackID, "1.5.0")
	folder := s.versionFolder(fakebackend.MCPPackID, "1.5.0")
	if e.State != storage.VersionInstalled || e.InstallPath == nil || *e.InstallPath != folder {
		t.Fatalf("%+v", e)
	}
	_, blairTenant := s.addPerson(blair)
	storeConn := s.mcpConnection(s.tenant, fakebackend.MCPPackID, "a.example.test", "", "")
	s.pin(s.tenant, storeConn, *e.BackendVersionID)
	hostConn := s.mcpConnection(blairTenant, fakebackend.MCPPackID, "b.example.test", "", "")
	for _, tid := range []string{s.tenant, blairTenant} {
		s.enableMCP(tid, fakebackend.MCPPackID)
		s.whitelistIn(tid, fakebackend.MCPPackID, "repository", "a/b", "")
	}
	var a, b fakebackend.MCPEcho
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); a = mcpEcho(t, s.exec("fakemcp", "echo", "--repo", "a/b")) }()
	go func() {
		defer wg.Done()
		b = mcpEcho(t, s.callAs(blair, wire.PathExec, wire.ExecRequest{Args: []string{"fakemcp", "echo", "--repo", "a/b"}}))
	}()
	wg.Wait()
	if a.Version != "1.5.0" || normal(filepath.Dir(a.Exe)) != normal(folder) {
		t.Errorf("the store connection's server: version %q from %s", a.Version, a.Exe)
	}
	if b.Version != "1.2.3" || normal(filepath.Dir(b.Exe)) == normal(folder) {
		t.Errorf("the host connection's server: version %q from %s", b.Version, b.Exe)
	}
	if a.Pid == b.Pid {
		t.Error("two versions share one server process")
	}
	running := s.core.servers.running()
	if running[storeConn.ID] != a.Pid || running[hostConn.ID] != b.Pid {
		t.Errorf("running %v", running)
	}
}

// TestStoreSyncCallerLeavesAfterAnInstall: the caller goes away just after
// a version was moved into place. That version is recorded installed (not
// left as a folder with no record), the entries not reached stay declared,
// and the next sync installs them.
func TestStoreSyncCallerLeavesAfterAnInstall(t *testing.T) {
	s := newStoreEnv(t, func(s *storeEnv) []lockEntry {
		return []lockEntry{s.serve(t, "fake", "1.5.0"), s.serve(t, "fake", "1.6.0")}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.core.afterInstall = func(*toolstore.Entry) { cancel() }
	got, err := s.core.syncTools(ctx, &admin.ToolsSyncInput{Reason: reason("a caller that leaves"), PersonID: s.core.LocalPerson().ID})
	s.core.afterInstall = nil
	if err != nil {
		t.Fatal(err)
	}
	res := *got
	first, second := entryOf(t, res, "fake", "1.5.0"), entryOf(t, res, "fake", "1.6.0")
	if first.State != storage.VersionInstalled || first.Action != "installed" {
		t.Errorf("the version moved into place: %+v", first)
	}
	if row := s.version(*first.BackendVersionID); row.Status != storage.VersionInstalled || row.ExecutableChecksum == "" {
		t.Errorf("its row: %+v", row)
	}
	if second.State != storage.VersionDeclared || second.Action != "none" {
		t.Errorf("the entry not reached: %+v", second)
	}
	// A later start keeps it installed, and the next sync installs the rest.
	s.stopCore()
	s.start(nil)
	res = s.sync(false)
	if e := entryOf(t, res, "fake", "1.5.0"); e.State != storage.VersionInstalled || e.Action != "none" {
		t.Errorf("after restart: %+v", e)
	}
	if e := entryOf(t, res, "fake", "1.6.0"); e.State != storage.VersionInstalled || e.Action != "installed" {
		t.Errorf("the next sync: %+v", e)
	}
}

// TestStorePinByVersionTextIsNotAmbiguous: a host version and a tool store
// version share a version number. Pinning by that number is refused,
// naming both ids; pinning by id works.
func TestStorePinByVersionTextIsNotAmbiguous(t *testing.T) {
	s := newStoreEnv(t, func(s *storeEnv) []lockEntry { return []lockEntry{s.serve(t, "fake", "1.2.3")} })
	e := entryOf(t, s.sync(false), "fake", "1.2.3")
	if e.State != storage.VersionInstalled {
		t.Fatalf("%+v", e)
	}
	host := s.hostVersion("fake")
	path := "/tenants/" + s.tenant + "/connections/" + s.conn().ID
	status, code, body := s.api(alex, "PATCH", path, map[string]any{"backend_version_id": "1.2.3", "reason": reason("pin by number")})
	if status != 422 || code != "ambiguous_backend_version" || !strings.Contains(string(body), host) || !strings.Contains(string(body), *e.BackendVersionID) {
		t.Errorf("%d %s %s", status, code, body)
	}
	s.pin(s.tenant, s.conn(), *e.BackendVersionID)
	if v := s.echoAs(alex); normal(filepath.Dir(v.Exe)) != normal(s.versionFolder("fake", "1.2.3")) {
		t.Errorf("pinned by id, ran %s", v.Exe)
	}
	s.pin(s.tenant, s.conn(), host)
	if v := s.echoAs(alex); normal(filepath.Dir(v.Exe)) != normal(binDir) {
		t.Errorf("pinned to the host by id, ran %s", v.Exe)
	}
}

// TestStoreServerCommandIsMadeExecutable: on Linux, an MCP version whose
// folder holds the pack's server.command gets it made executable; a CLI
// pack, or a command that is not in the folder, is left alone.
func TestStoreServerCommandIsMadeExecutable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no executable bit")
	}
	dir := t.TempDir()
	for _, name := range []string{"node", "dist.js"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mode := func(name string) os.FileMode {
		st, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return st.Mode().Perm()
	}
	cli := &pack.Pack{Adapter: pack.AdapterCLI, Server: &pack.Server{Command: "node"}}
	markServerExecutable(cli, dir, t.Logf)
	if mode("node")&0o111 != 0 {
		t.Error("a CLI pack's file was made executable")
	}
	mcpPack := &pack.Pack{Adapter: pack.AdapterMCP, Server: &pack.Server{Command: "node", Script: "dist.js"}}
	markServerExecutable(mcpPack, dir, t.Logf)
	if mode("node")&0o111 == 0 {
		t.Errorf("server.command mode %v", mode("node"))
	}
	if mode("dist.js")&0o111 != 0 {
		t.Error("the script was made executable")
	}
	markServerExecutable(&pack.Pack{Adapter: pack.AdapterMCP, Server: &pack.Server{Command: "missing"}}, dir, t.Logf)
}

// TestStoreOtherPlatform: on a platform no lock file can name, the
// sync route refuses plainly, for a dry run too, instead of answering a
// platform outside the contract's enum.
func TestStoreOtherPlatform(t *testing.T) {
	s := newStoreEnv(t, func(s *storeEnv) []lockEntry { return []lockEntry{s.serve(t, "fake", "1.5.0")} })
	s.core.platformOverride = "linux-arm64"
	for _, body := range []map[string]any{{"dry_run": true}, {"reason": reason("sync on arm")}} {
		status, code, data := s.api(alex, "POST", "/platform/tools/sync", body)
		if status != 409 || code != "platform_not_supported" || !strings.Contains(string(data), "linux-arm64") || !strings.Contains(string(data), "windows-amd64, linux-amd64") {
			t.Errorf("%v: %d %s %s", body, status, code, data)
		}
	}
}
