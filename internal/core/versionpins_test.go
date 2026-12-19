package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Tests of version pins and related fixes:
// a connection added with no version pins the newest installed tool store
// version when the core has no host copy, the start log says the
// store serves such a pack, and docker mode's "no connection"
// message for a pack a container cannot run.

// withoutFakeOnPath takes the fake backend's folder off PATH for this test,
// so the core finds no host copy of the fake pack's program, as a core in a
// container finds no glab.
func withoutFakeOnPath(t *testing.T) {
	t.Helper()
	var keep []string
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir != "" && normal(dir) != normal(binDir) {
			keep = append(keep, dir)
		}
	}
	t.Setenv("PATH", strings.Join(keep, string(os.PathListSeparator)))
}

// connectionPin is the version row a connection the admin API answered
// with pins.
func connectionPin(t *testing.T, e *env, data []byte) *storage.BackendVersion {
	t.Helper()
	var conn struct {
		ID               string  `json:"id"`
		BackendVersionID *string `json:"backend_version_id"`
	}
	if err := json.Unmarshal(data, &conn); err != nil || conn.BackendVersionID == nil {
		t.Fatalf("connection %s: %v", data, err)
	}
	return e.version(*conn.BackendVersionID)
}

// outOfRangeStoreRow records an installed store version the fake's grammar
// (>=1.0.0 <2.0.0) does not accept: newer than every other, and never the
// default.
func outOfRangeStoreRow(t *testing.T, e *env) {
	t.Helper()
	now := time.Now()
	v := &storage.BackendVersion{ID: ids.New(), PackID: "fake", Version: "2.1.0", Origin: storage.OriginStore,
		InstallPath: filepath.Join(t.TempDir(), fakebackend.ExeName()), Status: storage.VersionInstalled, CheckedAt: &now}
	e.write(func(tx storage.Tx) error { return tx.Platform().InsertBackendVersion(v) })
}

// TestDefaultPinFromToolStore (mode 1): with no host copy of the backend, a
// connection added with no version pins the newest installed store version
// its grammar accepts; an explicit version wins; with none installed the
// refusal names the tool store and tg tools sync. The start log says the
// store serves the pack, and keeps the PATH line while nothing does.
func TestDefaultPinFromToolStore(t *testing.T) {
	withoutFakeOnPath(t)
	s := newStoreEnv(t, func(s *storeEnv) []lockEntry {
		return []lockEntry{s.serve(t, "fake", "1.5.0"), s.serve(t, "fake", "1.6.0")}
	})
	notOnPath := fakebackend.ExeName() + " was not found on PATH"
	if log := s.logs.String(); !strings.Contains(log, "pack fake: "+notOnPath) || strings.Contains(log, "served from the tool store") {
		t.Errorf("start log before any install:\n%s", log)
	}
	tp := "/tenants/" + s.tenant + "/connections"
	body := func(name, version string) map[string]any {
		b := map[string]any{"pack_id": "fake", "name": name, "upstream_url": fakebackend.Host, "reason": reason("a store connection")}
		if version != "" {
			b["backend_version_id"] = version
		}
		return b
	}
	status, code, data := s.api(alex, "POST", tp, body("none-yet", ""))
	if status != 422 || code != "backend_version_required" || !strings.Contains(string(data), "this core has no host copy of fake") ||
		!strings.Contains(string(data), "the tool store has no installed version") || !strings.Contains(string(data), "tg tools sync") {
		t.Fatalf("nothing installed: %d %s %s", status, code, data)
	}

	s.sync(false)
	outOfRangeStoreRow(t, s.env)
	data = s.apiOK(alex, 201, "POST", tp, body("newest", ""))
	if v := connectionPin(t, s.env, data); v.Origin != storage.OriginStore || v.Version != "1.6.0" {
		t.Fatalf("default pin %+v, want the store's 1.6.0", v)
	}
	if echo := s.echoAs(alex); echo.Version != "1.6.0" || normal(filepath.Dir(echo.Exe)) != normal(s.versionFolder("fake", "1.6.0")) {
		t.Errorf("ran %s from %s", echo.Version, echo.Exe)
	}
	// An explicit version wins over the default.
	var first struct{ ID string }
	_ = json.Unmarshal(data, &first)
	s.apiOK(alex, 200, "POST", tp+"/"+first.ID+"/disable", map[string]string{"reason": reason("make room for another")})
	data = s.apiOK(alex, 201, "POST", tp, body("explicit", "1.5.0"))
	if v := connectionPin(t, s.env, data); v.Origin != storage.OriginStore || v.Version != "1.5.0" {
		t.Fatalf("explicit pin %+v, want 1.5.0", v)
	}

	// The next start: the store serves the pack, so no PATH line.
	s.stopCore()
	before := len(s.logs.String())
	s.start(nil)
	log := s.logs.String()[before:]
	if !strings.Contains(log, "pack fake: served from the tool store: fake 1.5.0, 1.6.0\n") || strings.Contains(log, notOnPath) {
		t.Errorf("start log with store versions:\n%s", log)
	}
}

// TestDockerDefaultPinFromToolStore: the same rule in docker mode, where the
// container has no host copy of glab, gcx or twg.
func TestDockerDefaultPinFromToolStore(t *testing.T) {
	withoutFakeOnPath(t)
	srv := newArchiveServer(t)
	e := newDockerEnv(t, dockerOptions{tools: srv, lock: []lockEntry{srv.serve(t, "fake", "1.5.0"), srv.serve(t, "fake", "1.6.0")}})
	tp := "/tenants/" + e.tenant + "/connections"
	body := func(name, version string) map[string]any {
		b := map[string]any{"pack_id": "fake", "name": name, "upstream_url": fakebackend.Host,
			"credential_ref_id": e.volumeRef(e.tenant, map[string]string{"FAKE_TOKEN": dockerTokenA}, "FAKE_TOKEN"), "reason": reason("a store connection")}
		if version != "" {
			b["backend_version_id"] = version
		}
		return b
	}
	status, code, data := e.api(alex, "POST", tp, body("none-yet", ""))
	if status != 422 || code != "backend_version_required" || !strings.Contains(string(data), "this core's container has no host copy of fake") ||
		!strings.Contains(string(data), "tg tools sync") {
		t.Fatalf("nothing installed: %d %s %s", status, code, data)
	}
	if err := json.Unmarshal(e.apiOK(alex, 200, "POST", "/platform/tools/sync", map[string]any{"reason": reason("install the store")}), &struct{}{}); err != nil {
		t.Fatal(err)
	}
	outOfRangeStoreRow(t, e)
	data = e.apiOK(alex, 201, "POST", tp, body("newest", ""))
	if v := connectionPin(t, e, data); v.Origin != storage.OriginStore || v.Version != "1.6.0" {
		t.Fatalf("default pin %+v, want the store's 1.6.0", v)
	}
	r := e.exec("fake", "echo", "--repo", "a/b")
	if echo := echoOf(t, r); r.ExitCode != 0 || echo.Version != "1.6.0" {
		t.Errorf("ran %+v: %s", echo, brief(r))
	}
	var first struct{ ID string }
	_ = json.Unmarshal(data, &first)
	e.apiOK(alex, 200, "POST", tp+"/"+first.ID+"/disable", map[string]string{"reason": reason("make room for another")})
	data = e.apiOK(alex, 201, "POST", tp, body("explicit", "1.5.0"))
	if v := connectionPin(t, e, data); v.Version != "1.5.0" {
		t.Fatalf("explicit pin %+v, want 1.5.0", v)
	}

	e.stopCore()
	before := len(e.logs.String())
	e.start(nil)
	log := e.logs.String()[before:]
	if !strings.Contains(log, "pack fake: served from the tool store: fake 1.5.0, 1.6.0\n") || strings.Contains(log, "was not found on PATH") {
		t.Errorf("start log with store versions:\n%s", log)
	}
}

// TestDockerNoConnectionForRefusedPack: in docker mode a pack a container
// cannot run gets a "no connection" message that says so and points at a
// local core, not at tg admin connection add, which would be refused.
func TestDockerNoConnectionForRefusedPack(t *testing.T) {
	t.Parallel()
	const why = "Fake is left out of a core in a container; use a local core (mode 1) for it"
	e := newDockerEnv(t, dockerOptions{pack: fakebackend.PackOptions{ContainerRefused: why}})
	r := e.exec("fake", "echo", "--repo", "a/b")
	msg := messages(r)
	if r.ExitCode != wire.ExitGatewayError || !strings.Contains(msg, "no active connection for fake, and a core in a container (docker mode) cannot have one: "+why) ||
		strings.Contains(msg, "tg admin connection add") {
		t.Errorf("exit %d: %s", r.ExitCode, msg)
	}
}
