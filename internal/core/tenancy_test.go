package core

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/config"
	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/storage/sqlite"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

func TestNoConnectionIsRefused(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, envOptions{noConnection: true}, fakebackend.PackOptions{}, fakebackend.AllowAll)
	r := e.exec("fake", "echo", "-R", "a/b")
	if r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "tg admin connection add --pack fake") || len(r.Stdout) > 0 {
		t.Fatalf("%+v", r)
	}
	rec := e.lastRecord()
	if rec.Status != execlog.StatusNotRun || rec.ConnectionID != "" || !strings.Contains(rec.Error, "no active connection") {
		t.Errorf("record %+v", rec)
	}
	// A disabled connection is no connection.
	conn := e.addConnection(e.tenant, fakebackend.Host, "")
	if r := e.exec("fake", "echo", "-R", "a/b"); r.ExitCode != 0 {
		t.Fatalf("with a connection: %+v", r)
	}
	conn.Status = storage.StatusDisabled
	e.write(func(tx storage.Tx) error { return tx.Tenant(e.tenant).UpdateConnection(conn) })
	if r := e.exec("fake", "echo", "-R", "a/b"); r.ExitCode != wire.ExitGatewayError {
		t.Fatalf("with a disabled connection: %+v", r)
	}
}

func TestTenantSelection(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	me := e.core.LocalPerson()
	team := e.addTenant("team-one", map[string]string{me.ID: storage.RoleMember})
	e.grant(team, fakebackend.AllowAll)
	teamConn := e.addConnection(team, "team.example.test", "")

	echoHost := func(r *wire.ExecResponse) string {
		t.Helper()
		var echo fakebackend.Echo
		if err := json.Unmarshal(r.Stdout, &echo); err != nil {
			t.Fatalf("exit %d, stdout %q, %v", r.ExitCode, r.Stdout, r.Messages)
		}
		return echo.Env[fakebackend.HostEnv]
	}
	// The default tenant, then the team by name and by id.
	r := e.callAs(nil, wire.PathExec, wire.ExecRequest{Args: []string{"fake", "echo", "-R", "a/b"}})
	if echoHost(r) != fakebackend.Host {
		t.Errorf("default tenant used host %q", echoHost(r))
	}
	for _, ref := range []string{"team-one", team} {
		r = e.callAs(nil, wire.PathExec, wire.ExecRequest{Args: []string{"fake", "echo", "-R", "a/b"}, Tenant: ref})
		if echoHost(r) != "team.example.test" {
			t.Errorf("tenant %s used host %q", ref, echoHost(r))
		}
	}
	recs := e.recordsOf(team)
	if len(recs) != 2 || recs[0].ConnectionID != teamConn.ID || recs[0].TenantID != team {
		t.Fatalf("team records %+v", recs)
	}
	if len(e.records()) != 1 {
		t.Errorf("the default tenant has %d records", len(e.records()))
	}
}

func TestNonMemberIsRefusedAndLogged(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	other, otherTenant := e.addPerson(blair)
	e.addConnection(otherTenant, "blair.example.test", "")
	e.grant(otherTenant, fakebackend.AllowAll)

	// alex names blair's tenant: refused, exit 121, recorded in that tenant.
	for _, ref := range []string{otherTenant, "blair.tester"} {
		r := e.callAs(nil, wire.PathExec, wire.ExecRequest{Args: []string{"fake", "echo", "-R", "a/b"}, Tenant: ref})
		if r.ExitCode != wire.ExitDenied || r.Decision != execlog.Deny || !strings.Contains(messages(r), "not a member of tenant") || len(r.Stdout) > 0 {
			t.Fatalf("%s: %+v", ref, r)
		}
	}
	recs := e.recordsOf(otherTenant)
	if len(recs) != 2 {
		t.Fatalf("refusals recorded in the tenant asked for: %d", len(recs))
	}
	for _, rec := range recs {
		if rec.PersonID != e.core.LocalPerson().ID || rec.DecisionSource != execlog.SourceGateway || rec.ExitCode != wire.ExitDenied ||
			rec.SessionID != "" || rec.PackID != "" {
			t.Errorf("record %+v", rec)
		}
	}
	// A tenant that does not exist gets the same message, recorded in the
	// caller's default tenant.
	r := e.callAs(nil, wire.PathExec, wire.ExecRequest{Args: []string{"fake", "echo", "-R", "a/b"}, Tenant: "no-such-tenant"})
	if r.ExitCode != wire.ExitDenied || !strings.Contains(messages(r), `not a member of tenant "no-such-tenant"`) {
		t.Fatalf("unknown tenant: %+v", r)
	}
	if rec := e.lastRecord(); rec.Decision != execlog.Deny || rec.DecisionReason != "not a member of the tenant" {
		t.Errorf("unknown tenant record %+v", rec)
	}
	// Help is refused the same way.
	h := e.callAs(nil, wire.PathHelp, wire.ExecRequest{Args: []string{"fake"}, Tenant: otherTenant})
	if h.ExitCode != wire.ExitDenied || len(h.Stdout) > 0 {
		t.Errorf("help in another tenant: %+v", h)
	}
	// Blair runs in their own tenant; an unknown person runs nowhere.
	if r := e.callAs(blair, wire.PathExec, wire.ExecRequest{Args: []string{"fake", "echo", "-R", "a/b"}}); r.ExitCode != 0 {
		t.Errorf("blair: %+v", r)
	}
	if got := e.recordsOf(otherTenant); got[len(got)-1].PersonID != other.ID {
		t.Errorf("blair's record %+v", got[len(got)-1])
	}
	// An unknown person gets no session, so nothing it sends is
	// authenticated, and nothing runs or is recorded.
	stranger := &LocalUser{ExternalID: "S-1-5-21-9-9-9-9999", DisplayName: "nobody"}
	resp, data := e.request(http.MethodPost, wire.PathSession, `{}`, func(r *http.Request) { r.Header.Set(personHeader, stranger.ExternalID) })
	if resp.StatusCode != http.StatusForbidden || strings.Contains(string(data), "tg_sess_") {
		t.Errorf("a session for a stranger: %d %s", resp.StatusCode, data)
	}
	before := len(e.records())
	resp, _ = e.request(http.MethodPost, wire.PathExec, `{"args":["fake","echo","-R","a/b"]}`, func(r *http.Request) { r.Header.Set(personHeader, stranger.ExternalID) })
	if resp.StatusCode != http.StatusUnauthorized || len(e.records()) != before {
		t.Errorf("stranger: %d, %d new records", resp.StatusCode, len(e.records())-before)
	}
	// No message to the client holds an external id.
	for _, ref := range []string{otherTenant, "no-such-tenant"} {
		r := e.callAs(nil, wire.PathExec, wire.ExecRequest{Args: []string{"fake", "echo"}, Tenant: ref})
		if strings.Contains(messages(r), alex.ExternalID) || strings.Contains(messages(r), blair.ExternalID) {
			t.Errorf("a message holds an external id: %v", r.Messages)
		}
	}
}

func TestTwoTenantsTwoHostsTwoVersionsAtOnce(t *testing.T) {
	// 16 slots for the 16 requests, so none waits in the queue: isolation is tested here, the limit in TestConcurrencyLimit.
	e := newEnv(t, fakebackend.PackOptions{Concurrency: 16}, fakebackend.AllowAll)
	_, blairTenant := e.addPerson(blair)
	e.grant(blairTenant, fakebackend.AllowAll)

	// A second copy of the fake, recorded as an installed store version.
	storeDir := t.TempDir()
	storeExe, err := fakebackend.Install(fakeExe, storeDir, fakebackend.Name)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	sv := &storage.BackendVersion{ID: ids.New(), PackID: "fake", Version: "1.5.0", Origin: storage.OriginStore,
		InstallPath: storeExe, Status: storage.VersionInstalled, CheckedAt: &now}
	e.write(func(tx storage.Tx) error { return tx.Platform().InsertBackendVersion(sv) })
	blairConn := e.addConnection(blairTenant, "blair.example.test", sv.ID)

	type result struct {
		host, exe string
		code      int
	}
	run := func(who *LocalUser) result {
		r := e.callAs(who, wire.PathExec, wire.ExecRequest{Args: []string{"fake", "echo", "-R", "a/b"}})
		var echo fakebackend.Echo
		_ = json.Unmarshal(r.Stdout, &echo)
		return result{echo.Env[fakebackend.HostEnv], echo.Exe, r.ExitCode}
	}
	var wg sync.WaitGroup
	results := make([]result, 16)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			who := alex
			if i%2 == 1 {
				who = blair
			}
			results[i] = run(who)
		}()
	}
	wg.Wait()
	for i, r := range results {
		wantHost, wantDir := fakebackend.Host, binDir
		if i%2 == 1 {
			wantHost, wantDir = "blair.example.test", storeDir
		}
		if r.code != 0 || r.host != wantHost || normal(filepath.Dir(r.exe)) != normal(wantDir) {
			t.Errorf("request %d: %+v, want host %s from %s", i, r, wantHost, wantDir)
		}
	}
	for _, rec := range e.recordsOf(blairTenant) {
		if rec.ConnectionID != blairConn.ID || rec.BackendVersionID != sv.ID {
			t.Errorf("blair's record %+v", rec)
		}
	}
	for _, rec := range e.records() {
		if rec.ConnectionID != e.conn.ID || rec.BackendVersionID != e.conn.BackendVersionID {
			t.Errorf("alex's record %+v", rec)
		}
	}
	if len(e.records()) != 8 || len(e.recordsOf(blairTenant)) != 8 {
		t.Errorf("records: %d and %d", len(e.records()), len(e.recordsOf(blairTenant)))
	}
}

func TestPinsAreHonoured(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	// A pin to a host version the host no longer has.
	old := &storage.BackendVersion{ID: ids.New(), PackID: "fake", Version: "1.1.0", Origin: storage.OriginHost,
		InstallPath: "unused", Status: storage.VersionRetired}
	e.write(func(tx storage.Tx) error { return tx.Platform().InsertBackendVersion(old) })
	e.conn.BackendVersionID = old.ID
	e.write(func(tx storage.Tx) error { return tx.Tenant(e.tenant).UpdateConnection(e.conn) })
	r := e.exec("fake", "echo", "-R", "a/b")
	if r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "pins fake 1.1.0, but the host has fake 1.2.3") {
		t.Fatalf("stale pin: %+v", r)
	}
	// A store version that is not installed.
	decl := &storage.BackendVersion{ID: ids.New(), PackID: "fake", Version: "1.9.0", Origin: storage.OriginStore,
		InstallPath: "", Status: storage.VersionDeclared}
	e.write(func(tx storage.Tx) error { return tx.Platform().InsertBackendVersion(decl) })
	e.conn.BackendVersionID = decl.ID
	e.write(func(tx storage.Tx) error { return tx.Tenant(e.tenant).UpdateConnection(e.conn) })
	if r := e.exec("fake", "echo", "-R", "a/b"); r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "not installed") {
		t.Fatalf("declared pin: %+v", r)
	}
	// No pin at all.
	e.conn.BackendVersionID = ""
	e.write(func(tx storage.Tx) error { return tx.Tenant(e.tenant).UpdateConnection(e.conn) })
	if r := e.exec("fake", "echo", "-R", "a/b"); r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "pins no backend version") {
		t.Fatalf("no pin: %+v", r)
	}
}

func TestRequireExactGrammar(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{Versions: ">=2.0.0 <3.0.0"}, fakebackend.AllowAll)
	e.conn.RequireExactGrammar = true
	e.write(func(tx storage.Tx) error { return tx.Tenant(e.tenant).UpdateConnection(e.conn) })
	r := e.exec("fake", "echo", "-R", "a/b")
	if r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "requires a grammar") {
		t.Fatalf("%+v", r)
	}
	if rec := e.lastRecord(); !rec.Unverified {
		t.Errorf("record %+v", rec)
	}
}

func TestSessionsAreReusedPerClient(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	for _, client := range []string{"claude-code", "claude-code", "kiro", "", "something-else"} {
		e.callAs(nil, wire.PathExec, wire.ExecRequest{Args: []string{"fake", "echo", "-R", "a/b"}, Client: client})
	}
	recs := e.records()
	if recs[0].SessionID != recs[1].SessionID || recs[1].SessionID == recs[2].SessionID ||
		recs[3].SessionID != recs[4].SessionID || recs[3].SessionID == recs[0].SessionID {
		t.Errorf("sessions %s %s %s %s %s", recs[0].SessionID, recs[1].SessionID, recs[2].SessionID, recs[3].SessionID, recs[4].SessionID)
	}
}

func TestConcurrentExecutionsAreAllRecorded(t *testing.T) {
	e := newEnv(t, fakebackend.PackOptions{Concurrency: 64}, fakebackend.AllowAll)
	const n = 60
	var wg sync.WaitGroup
	idsSeen := make([]string, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			args := []string{"fake", "echo", "-R", "a/b"}
			if i%3 == 0 {
				args = []string{"fake", "nope"} // refused; recorded too
			}
			r := e.exec(args...)
			idsSeen[i] = r.ID
		}()
	}
	wg.Wait()
	recs := e.records()
	if len(recs) != n {
		t.Fatalf("%d records for %d requests", len(recs), n)
	}
	have := map[string]bool{}
	for _, r := range recs {
		have[r.ID] = true
	}
	for _, id := range idsSeen {
		if !have[id] {
			t.Errorf("request %s has no record", id)
		}
	}
}

// openDB opens a state folder's database beside a core, for checks.
func openDB(t *testing.T, dir string) *sqlite.DB {
	t.Helper()
	db, err := sqlite.Open(filepath.Join(dir, state.DBFile))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func reviewStates(t *testing.T, db storage.Store) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := db.Read(context.Background(), func(tx storage.Tx) error {
		cmds, err := tx.Platform().ListCommands(storage.CommandFilter{PackID: "fake"})
		for _, c := range cmds {
			out[c.Path] = c.ReviewState
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPackMirrorReviewStates(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	packs := filepath.Join(dir, "packs")
	if err := fakebackend.WritePack(packs, fakebackend.PackOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := fakebackend.WriteConfig(dir, packs); err != nil {
		t.Fatal(err)
	}
	startStop := func() {
		t.Helper()
		cfg, err := config.Load(filepath.Join(dir, state.ConfigFile))
		if err != nil {
			t.Fatal(err)
		}
		c, err := New(Options{StateDir: dir, Config: cfg, LocalUser: alex})
		if err != nil {
			t.Fatal(err)
		}
		c.Close()
	}
	grammarFile := filepath.Join(packs, "fake", "grammar.yaml")
	edit := func(old, new string) {
		t.Helper()
		data, err := os.ReadFile(grammarFile)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), old) {
			t.Fatalf("grammar has no %q", old)
		}
		if err := os.WriteFile(grammarFile, []byte(strings.Replace(string(data), old, new, 1)), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	startStop()
	db := openDB(t, dir)
	got := reviewStates(t, db)
	for _, p := range []string{"echo", "show", "sleep", "flood", "spawn", "push"} {
		if got[p] != storage.ReviewNew {
			t.Errorf("first start: %s is %q", p, got[p])
		}
	}
	// Mark one reviewed by hand, as a review flow later will.
	setState := func(path, st string) {
		err := db.Write(context.Background(), func(tx storage.Tx) error {
			cmds, err := tx.Platform().ListCommands(storage.CommandFilter{PackID: "fake"})
			if err != nil {
				return err
			}
			for _, c := range cmds {
				if c.Path == path {
					c.ReviewState = st
					return tx.Platform().UpdateCommand(c)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	setState("show", storage.ReviewReviewed)
	setState("sleep", storage.ReviewReviewed)

	// A restart with nothing changed changes nothing.
	startStop()
	if got := reviewStates(t, db); got["show"] != storage.ReviewReviewed || got["echo"] != storage.ReviewNew {
		t.Errorf("unchanged restart: %v", got)
	}

	// Change a command's schema, change a shared flag only show and sleep
	// use... (the repo flag is shared by all), and remove one command.
	edit("    summary: Show one item.\n", "    summary: Show one item, changed.\n")
	flood := "  - path: flood\n    summary: Write output without end.\n    operation: read\n    risk: low\n    target: {required: true, from: [flag:repo, hint:git_remote]}\n    use: [repo]\n"
	edit(flood, "")
	startStop()
	got = reviewStates(t, db)
	if got["show"] != storage.ReviewChanged || got["sleep"] != storage.ReviewReviewed || got["flood"] != storage.ReviewRemoved || got["echo"] != storage.ReviewNew {
		t.Errorf("after edits: %v", got)
	}
	// A change to a shared flag changes every command that uses it.
	edit("repo: {long: --repo, short: -R, type: string, format: project-path, target: repository}",
		"repo: {long: --repo, short: -R, type: string, format: project-path, target: repository, max_length: 200}")
	startStop()
	if got := reviewStates(t, db); got["sleep"] != storage.ReviewChanged {
		t.Errorf("after a shared flag change: %v", got)
	}
	// A removed command that comes back is changed.
	edit("  - path: spawn\n", flood+"  - path: spawn\n")
	startStop()
	if got := reviewStates(t, db); got["flood"] != storage.ReviewChanged {
		t.Errorf("after flood came back: %v", got)
	}
	// The schema is the grammar entry as JSON.
	err := db.Read(context.Background(), func(tx storage.Tx) error {
		cmds, err := tx.Platform().ListCommands(storage.CommandFilter{PackID: "fake"})
		for _, c := range cmds {
			if c.Path != "echo" {
				continue
			}
			var s struct {
				Arguments []json.RawMessage `json:"arguments"`
				Flags     []struct {
					Long      string `json:"long"`
					Forbidden string `json:"forbidden"`
				} `json:"flags"`
			}
			if err := json.Unmarshal(c.Schema, &s); err != nil || s.Arguments == nil || len(s.Flags) != 8 || s.Flags[0].Long != "--repo" {
				t.Errorf("echo schema %s: %v", c.Schema, err)
			}
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func countRows(t *testing.T, db storage.Store) (people, tenants, envs, audits int) {
	t.Helper()
	err := db.Read(context.Background(), func(tx storage.Tx) error {
		p := tx.Platform()
		ts, err := p.ListTenants(storage.Page{})
		if err != nil {
			return err
		}
		tenants = len(ts)
		for _, ext := range []string{alex.ExternalID} {
			if _, err := p.FindPersonByExternalID(ext); err == nil {
				people++
			}
		}
		es, err := p.PlatformEnvironments()
		if err != nil {
			return err
		}
		envs = len(es)
		return p.WalkAudit(func(*storage.AuditEvent) error { audits++; return nil })
	})
	if err != nil {
		t.Fatal(err)
	}
	return
}

func TestBootstrapHappensOnceEvenWhenCoresStartTogether(t *testing.T) {
	path := filepath.Join(t.TempDir(), state.DBFile)
	const n = 4
	var wg sync.WaitGroup
	errs := make([]error, n)
	persons := make([]*storage.Person, n)
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			db, err := sqlite.Open(path)
			if err != nil {
				errs[i] = err
				return
			}
			defer db.Close()
			persons[i], errs[i] = Bootstrap(context.Background(), db, alex, time.Now())
		}()
	}
	close(start)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("core %d: %v", i, err)
		}
		if persons[i].ID != persons[0].ID {
			t.Errorf("core %d got another person", i)
		}
	}
	db, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	people, tenants, envs, audits := countRows(t, db)
	// person, tenant, membership, default tenant; no environment (D83).
	if people != 1 || tenants != 1 || envs != 0 || audits != 4 {
		t.Fatalf("people %d, tenants %d, environments %d, audit events %d", people, tenants, envs, audits)
	}
	p := persons[0]
	if !p.IsPlatformAdmin || p.DefaultTenantID == "" || p.DisplayName != alex.DisplayName {
		t.Errorf("person %+v", p)
	}
	// Again: nothing new.
	if _, err := Bootstrap(context.Background(), db, alex, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, _, _, again := countRows(t, db); again != audits {
		t.Errorf("a second bootstrap wrote %d audit events", again-audits)
	}
	// A second person on the same database is not platform administrator.
	q, err := Bootstrap(context.Background(), db, blair, time.Now())
	if err != nil || q.IsPlatformAdmin || q.DefaultTenantID == p.DefaultTenantID {
		t.Errorf("second person %+v %v", q, err)
	}
	err = db.Read(context.Background(), func(tx storage.Tx) error {
		res, err := storage.VerifyAudit(tx.Platform())
		if err == nil && !res.OK {
			t.Errorf("chain: %+v", res)
		}
		envs, err := tx.Platform().PlatformEnvironments()
		if len(envs) != 0 {
			t.Errorf("bootstrap created environments: %+v", envs)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestImportOfOldConfigConnections(t *testing.T) {
	t.Parallel()
	legacy := []config.Connection{{Pack: "fake", Host: "legacy.example.test"}}
	e := newEnvWith(t, envOptions{noConnection: true, legacy: legacy}, fakebackend.PackOptions{}, fakebackend.AllowAll)
	r := e.exec("fake", "echo", "-R", "a/b")
	if r.ExitCode != 0 || !strings.Contains(messages(r), "imported 1 connection(s) from config.yaml into tenant alex.tester") {
		t.Fatalf("first request: %+v", r)
	}
	var echo fakebackend.Echo
	if err := json.Unmarshal(r.Stdout, &echo); err != nil || echo.Env[fakebackend.HostEnv] != "legacy.example.test" {
		t.Fatalf("host: %v %v", echo.Env, err)
	}
	if r := e.exec("fake", "echo", "-R", "a/b"); strings.Contains(messages(r), "imported") {
		t.Errorf("the notice was shown twice: %v", r.Messages)
	}
	var conns []*storage.Connection
	var imports int
	err := e.core.DB().Read(context.Background(), func(tx storage.Tx) error {
		var err error
		if conns, err = tx.Tenant(e.tenant).ListConnections(storage.Page{}); err != nil {
			return err
		}
		imports, err = tx.Platform().CountAuditAction(storage.ActionConnectionImport)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(conns) != 1 || conns[0].PackID != "fake" || conns[0].BackendVersionID != e.hostVersion("fake") || imports != 1 {
		t.Fatalf("connections %+v, import events %d", conns, imports)
	}
	// A later start with the connections still in the file is refused.
	cfg, err := config.Load(filepath.Join(e.dir, state.ConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	_, err = New(Options{StateDir: e.dir, Config: cfg, LocalUser: alex, DB: e.core.DB(), LegacyConnections: legacy,
		LegacyError: os.ErrInvalid})
	if err == nil || !strings.Contains(err.Error(), "remove the connections field") {
		t.Fatalf("second import: %v", err)
	}
}
