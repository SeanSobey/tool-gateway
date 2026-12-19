package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/client"
	"github.com/SeanSobey/tool-gateway/internal/config"
	"github.com/SeanSobey/tool-gateway/internal/credential"
	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// binDir holds the fake backend the test pack runs; fakeExe is the fake
// itself there, the program every other copy of the fake is made from.
var binDir, fakeExe string

// TestMain builds the fake backend (cmd/fakebk) once into a temp folder at
// the front of PATH, so the core finds it as the test pack's executable,
// runs it once so its slow first start falls here, and runs the tests.
// Started as fakebk, this test binary is the fake instead: the tool-store
// tests zip it as the fake their syncs install (fakeArchive), and
// scripts/demo-core.ps1 builds it as its fake.
func TestMain(m *testing.M) {
	if fakebackend.Active() {
		os.Exit(fakebackend.Main())
	}
	// No core of these tests reads the registry's PATH; a test that reads
	// PATH again gives its own source (env.pathSource).
	UseProcessPath()
	tmp := os.TempDir()
	bin, err := os.MkdirTemp(tmp, "tg-core-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	binDir = bin
	if fakeExe, err = fakebackend.Build(bin); err == nil {
		err = fakebackend.Warm(fakeExe)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		_ = state.RemoveTree(bin, tmp)
		os.Exit(1)
	}
	os.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	os.Setenv(state.EnvHome, filepath.Join(bin, "home")) // never the real state folder
	code := m.Run()
	_ = state.RemoveTree(bin, tmp)
	os.Exit(code)
}

// Invented people. Tests never use the account running them.
var (
	alex  = &LocalUser{ExternalID: "S-1-5-21-1111111111-2222222222-3333333333-1001", DisplayName: "alex.tester"}
	blair = &LocalUser{ExternalID: "S-1-5-21-1111111111-2222222222-3333333333-1002", DisplayName: "blair.tester"}
)

// personHeader names the invented person a test request comes from.
const personHeader = "X-Test-Person"

// env is one core on its own state folder (t.TempDir), packs, database,
// credential store and log. A test that uses only its own envs runs in
// parallel with the others (t.Parallel). A test stays sequential when it
// sets the process environment (t.Setenv), changes a package variable
// (withOSStore, rekeyRandom), writes into the shared binDir (the m4 entry
// script layout), installs fresh executables through the tool store, or
// needs something done within a short wall-clock window (an idle timeout, a
// queue wait, a 1 s probe or run limit, many concurrent runs against a
// pack's concurrency): those keep the machine they were written for. Go runs
// every sequential test before the parallel ones start.
type env struct {
	t     *testing.T
	dir   string
	packs string
	core  *Core
	base  string
	// tenant is alex's individual tenant; conn its fake connection.
	tenant string
	conn   *storage.Connection

	logs    *syncBuffer // the core's own log
	ui      fs.FS
	uiBuilt bool

	// creds is the credential store the core uses: always a
	// memory store, so no test ever reaches the real Credential Manager.
	creds *credential.Memory
	// envDir is the folder config.yaml allows env files in (tests).
	envDir string
	// rdInstall is the rd install folder rdInstall laid out (CLI packs tests).
	rdInstall string
	// toolsClient downloads the tool store's archives (tests): the
	// client of an httptest TLS server. stopCore stops the running core
	// (tests that restart one).
	toolsClient *http.Client
	stopCore    func()

	sessMu   sync.Mutex
	sessions map[string]string // person|tenant|profile|client to session token

	// hc is the HTTP client requests use: nil for http.DefaultClient; for
	// a docker-mode core, one that trusts only that core's
	// certificate. noUser starts the core without alex and identifyTest,
	// so it finds its person itself (docker mode's owner).
	hc     *http.Client
	noUser bool
	// noEnvironments starts the core as a fresh core is (D83), with no
	// environment; otherwise start adds dev, sit, uat and prod to a
	// database that has none.
	noEnvironments bool
	// exportTick, when set, drives the OpenTelemetry export's rounds in
	// place of its ticker (a channel no one sends on: the test calls Tick).
	exportTick chan time.Time
	// probeTimeout, when set, bounds the version probes of the next start
	// (Options.ProbeTimeout); pathSource is what the core reads when it
	// reads PATH again (Options.PathSource), so no test reads the registry.
	probeTimeout time.Duration
	pathSource   func() (string, string, error)
	// probeHook is Options.ProbeHook of the next start (a probeGate's hook:
	// tests that hold a probe until they release it).
	probeHook func(ctx context.Context, packID string, limit time.Duration)
	// background leaves the core's start probes running when start returns
	// (tests of the background probes). Otherwise start waits for them, so
	// a test reads the versions the core read at start, as before the
	// probes moved to the background, whatever the order they finish in.
	background bool
}

// httpClient is the client the env's requests use.
func (e *env) httpClient() *http.Client {
	if e.hc != nil {
		return e.hc
	}
	return http.DefaultClient
}

type envOptions struct {
	noConnection bool
	legacy       []config.Connection
	// glab adds a copy of the repository's glab pack whose executable is
	// the fake backend, so its real grammar can be used with no real glab.
	glab bool
	// ui replaces the embedded admin UI files; uiBuilt marks them as
	// the built UI.
	ui      fs.FS
	uiBuilt bool
	// noEnvironments leaves the core as a fresh core is (D83): with no
	// environment. Otherwise the env adds dev, sit, uat and prod.
	noEnvironments bool
}

// testEnvironments are the environments a test core gets (D83: a fresh core
// has none), as the core created them before D83: prod is production.
var testEnvironments = []struct {
	label      string
	production bool
}{{"dev", false}, {"sit", false}, {"uat", false}, {"prod", true}}

// seedEnvironments adds dev, sit, uat and prod to a core's database, in
// that order, when it has no environment, as a platform administrator would.
func seedEnvironments(t testing.TB, db storage.Store) {
	t.Helper()
	err := db.Write(context.Background(), func(tx storage.Tx) error {
		p := tx.Platform()
		have, err := p.PlatformEnvironments()
		if err != nil || len(have) > 0 {
			return err
		}
		for i, te := range testEnvironments {
			id, err := policy.NewEnvironmentID()
			if err != nil {
				return err
			}
			if err := p.InsertEnvironment(&storage.Environment{ID: id, Label: te.label, IsProduction: te.production, Position: i + 1}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func newEnv(t *testing.T, opts fakebackend.PackOptions, policy string, cfgExtra ...string) *env {
	t.Helper()
	return newEnvWith(t, envOptions{}, opts, policy, cfgExtra...)
}

func newEnvWith(t *testing.T, eo envOptions, opts fakebackend.PackOptions, policy string, cfgExtra ...string) *env {
	t.Helper()
	dir := t.TempDir()
	packs := filepath.Join(dir, "packs")
	if err := fakebackend.WritePack(packs, opts); err != nil {
		t.Fatal(err)
	}
	if eo.glab {
		copyGlabPack(t, packs)
	}
	if err := fakebackend.WriteConfig(dir, packs, cfgExtra...); err != nil {
		t.Fatal(err)
	}
	if policy != "" {
		if err := fakebackend.WritePolicy(dir, policy); err != nil {
			t.Fatal(err)
		}
	}
	e := &env{t: t, dir: dir, packs: packs, ui: eo.ui, uiBuilt: eo.uiBuilt, noEnvironments: eo.noEnvironments}
	e.start(eo.legacy)
	e.tenant = e.core.LocalPerson().DefaultTenantID
	if !eo.noConnection {
		e.conn = e.addConnection(e.tenant, fakebackend.Host, "")
	}
	return e
}

// identifyTest takes the person from the test header, and is alex when the
// header is missing, as local mode would be.
func identifyTest(r *http.Request) (string, error) {
	if v := r.Header.Get(personHeader); v != "" {
		return v, nil
	}
	return alex.ExternalID, nil
}

// start starts a core on the env's state folder.
func (e *env) start(legacy []config.Connection) {
	e.t.Helper()
	cfg, err := config.Load(filepath.Join(e.dir, state.ConfigFile))
	if err != nil {
		e.t.Fatal(err)
	}
	if e.logs == nil {
		e.logs = &syncBuffer{}
	}
	if e.creds == nil {
		e.creds = credential.NewMemory()
	}
	user, identify := alex, identifyTest
	if e.noUser {
		user, identify = nil, nil
	}
	c, err := New(Options{StateDir: e.dir, Config: cfg, LocalUser: user, Identify: identify, LegacyConnections: legacy, Logger: log.New(e.logs, "", 0),
		UI: e.ui, UIBuilt: e.uiBuilt, CredentialStore: e.creds, ToolsHTTPClient: e.toolsClient,
		LegacyError: fmt.Errorf("config.yaml: field connections not found"), ExportTick: e.exportTick,
		ProbeTimeout: e.probeTimeout, PathSource: e.pathSource, ProbeHook: e.probeHook})
	if err != nil {
		e.t.Fatal(err)
	}
	if err := c.Listen(); err != nil {
		e.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Serve(ctx); close(done) }()
	var once sync.Once
	e.stopCore = func() {
		once.Do(func() {
			cancel()
			<-done
			c.Close()
		})
	}
	e.t.Cleanup(e.stopCore)
	e.core = c
	if !e.background {
		<-c.probesDone
	}
	if !e.noEnvironments {
		seedEnvironments(e.t, c.DB())
	}
	e.base = "http://127.0.0.1:" + strconv.Itoa(c.Port())
	if c.Docker() {
		e.base = "https://127.0.0.1:" + strconv.Itoa(c.Port())
		r, err := client.NewRemote(e.base, ClientDir(cfg, e.dir))
		if err != nil {
			e.t.Fatal(err)
		}
		e.hc = r.HTTP
	}
}

// write runs fn in a write transaction on the core's database.
func (e *env) write(fn func(tx storage.Tx) error) {
	e.t.Helper()
	if err := e.core.DB().Write(context.Background(), fn); err != nil {
		e.t.Fatal(err)
	}
}

// version reads a backend version row.
func (e *env) version(id string) *storage.BackendVersion {
	e.t.Helper()
	var v *storage.BackendVersion
	err := e.core.DB().Read(context.Background(), func(tx storage.Tx) error {
		var err error
		v, err = tx.Platform().GetBackendVersion(id)
		return err
	})
	if err != nil {
		e.t.Fatalf("backend version %q: %v", id, err)
	}
	return v
}

// hostVersion is the backend_version row of a pack's host CLI. A pack no
// connection used when the core started is probed only when first needed;
// this reads its version now, as adding a connection through the
// admin API does.
func (e *env) hostVersion(packID string) string {
	e.t.Helper()
	ps := e.core.byID[packID]
	if ps == nil {
		e.t.Fatalf("pack %s is not loaded", packID)
	}
	e.core.probeLate(context.Background(), ps)
	return ps.view().hostVersionID
}

// addConnection adds an active fake connection to a tenant, pinned to
// versionID or, when empty, to the host CLI's version.
func (e *env) addConnection(tenantID, host, versionID string) *storage.Connection {
	e.t.Helper()
	if versionID == "" {
		versionID = e.hostVersion("fake")
	}
	conn := &storage.Connection{ID: ids.New(), PackID: "fake", Name: "fake-" + ids.New()[20:], UpstreamURL: host,
		BackendVersionID: versionID, Status: storage.StatusActive, LastHealthStatus: storage.HealthNotChecked, CreatedAt: time.Now()}
	e.write(func(tx storage.Tx) error {
		ts := tx.Tenant(tenantID)
		cred := &storage.CredentialRef{ID: ids.New(), Provider: storage.ProviderHost, Locator: "host"}
		if err := ts.InsertCredentialRef(cred); err != nil {
			return err
		}
		conn.CredentialRefID = cred.ID
		return ts.InsertConnection(conn)
	})
	return conn
}

// addTenant creates a team tenant with the given members (person id to
// role).
func (e *env) addTenant(name string, members map[string]string) string {
	e.t.Helper()
	t := &storage.Tenant{ID: ids.New(), Kind: storage.TenantTeam, Name: name, Status: storage.StatusActive, CreatedAt: time.Now()}
	e.write(func(tx storage.Tx) error {
		if err := tx.Platform().InsertTenant(t); err != nil {
			return err
		}
		for pid, role := range members {
			if err := tx.Tenant(t.ID).AddMembership(&storage.Membership{PersonID: pid, Role: role, Since: time.Now()}); err != nil {
				return err
			}
		}
		return nil
	})
	return t.ID
}

// addPerson creates a person with their own individual tenant.
func (e *env) addPerson(u *LocalUser) (*storage.Person, string) {
	e.t.Helper()
	p := &storage.Person{ID: ids.New(), DisplayName: u.DisplayName, ExternalID: u.ExternalID, Status: storage.StatusActive}
	e.write(func(tx storage.Tx) error { return tx.Platform().InsertPerson(p) })
	tid := e.addTenant(u.DisplayName, map[string]string{p.ID: storage.RoleAdmin})
	e.write(func(tx storage.Tx) error { return tx.Platform().SetDefaultTenant(p.ID, tid) })
	p.DefaultTenantID = tid
	return p, tid
}

// autoToken in an Authorization header stands for "a session token as the
// client would send": request replaces it after edit has run.
const autoToken = "Bearer @session"

// badToken is well formed and names nothing.
var badToken = "tg_sess_" + strings.Repeat("0", 64)

// sessionFor returns a session token for a person and selection, as the
// client keeps one per selection: from the cache, or a new one from the
// session endpoint with the core's own token. A selection the core refuses
// a session for gets badToken, so the request is refused as unauthenticated.
func (e *env) sessionFor(personExt, tenant, profile, client string) (string, string) {
	e.t.Helper()
	key := personExt + "|" + tenant + "|" + profile + "|" + client
	e.sessMu.Lock()
	defer e.sessMu.Unlock()
	if tok, ok := e.sessions[key]; ok {
		return key, tok
	}
	body, _ := json.Marshal(wire.SessionRequest{Tenant: tenant, Profile: profile, Client: client})
	req, _ := http.NewRequest(http.MethodPost, e.base+wire.PathSession, strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+e.core.Token())
	req.Header.Set(personHeader, personExt)
	resp, err := e.httpClient().Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	var sr wire.SessionResponse
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&sr) != nil || sr.Token == "" {
		return key, badToken
	}
	if e.sessions == nil {
		e.sessions = map[string]string{}
	}
	e.sessions[key] = sr.Token
	return key, sr.Token
}

func (e *env) dropSession(key string) {
	e.sessMu.Lock()
	defer e.sessMu.Unlock()
	delete(e.sessions, key)
}

// sessionToken is a session token for a person with no selection: their
// default tenant and profile, client kind other.
func (e *env) sessionToken(who *LocalUser) string {
	e.t.Helper()
	_, tok := e.sessionFor(who.ExternalID, "", "", storage.ClientOther)
	return tok
}

// request sends a raw request; edit may change it before it is sent. Like
// the client, it carries a session token for the person (the test header,
// else alex) and the request's selection (TG_TENANT, TG_PROFILE and
// TG_CLIENT from an agent request's body, X-TG-Tenant and X-TG-Client on
// the admin API), and when the core refuses that session (expired, revoked,
// or bound to another selection) it gets a new one and sends the request
// again, once. Health and stop carry the core's own token. edit may set
// Authorization itself, which is then sent as it is.
func (e *env) request(method, path, body string, edit func(*http.Request)) (*http.Response, []byte) {
	e.t.Helper()
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequest(method, e.base+path, strings.NewReader(body))
		if err != nil {
			e.t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		if path == wire.PathHealth || path == wire.PathStop || path == wire.PathSession {
			req.Header.Set("Authorization", "Bearer "+e.core.Token())
		} else {
			req.Header.Set("Authorization", autoToken)
		}
		if edit != nil {
			edit(req)
		}
		key := ""
		if req.Header.Get("Authorization") == autoToken {
			person := req.Header.Get(personHeader)
			if person == "" {
				person = alex.ExternalID
			}
			var sel wire.ExecRequest
			if strings.HasPrefix(path, "/agent/") {
				_ = json.Unmarshal([]byte(body), &sel)
			} else {
				sel.Tenant, sel.Client = req.Header.Get(wire.HeaderTenant), req.Header.Get(wire.HeaderClient)
			}
			var tok string
			key, tok = e.sessionFor(person, strings.TrimSpace(sel.Tenant), strings.TrimSpace(sel.Profile), normalClient(strings.TrimSpace(sel.Client)))
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := e.httpClient().Do(req)
		if err != nil {
			e.t.Fatal(err)
		}
		data, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if key != "" && attempt == 0 && (resp.StatusCode == http.StatusUnauthorized ||
			(resp.StatusCode == http.StatusConflict && strings.Contains(string(data), wire.CodeSessionMismatch))) {
			e.dropSession(key)
			continue
		}
		return resp, data
	}
}

func (e *env) callAs(person *LocalUser, path string, req wire.ExecRequest) *wire.ExecResponse {
	e.t.Helper()
	body, _ := json.Marshal(req)
	resp, data := e.request(http.MethodPost, path, string(body), func(r *http.Request) {
		if person != nil {
			r.Header.Set(personHeader, person.ExternalID)
		}
	})
	if resp.StatusCode != http.StatusOK {
		e.t.Fatalf("%s: status %d: %s", path, resp.StatusCode, data)
	}
	out := &wire.ExecResponse{}
	if err := json.Unmarshal(data, out); err != nil {
		e.t.Fatal(err)
	}
	return out
}

func (e *env) call(path string, args []string, hints map[string]string) *wire.ExecResponse {
	e.t.Helper()
	return e.callAs(nil, path, wire.ExecRequest{Args: args, Hints: hints})
}

func (e *env) exec(args ...string) *wire.ExecResponse {
	e.t.Helper()
	return e.call(wire.PathExec, args, nil)
}

// recordsOf returns a tenant's execution records, oldest first.
func (e *env) recordsOf(tenantID string) []*execlog.Record {
	e.t.Helper()
	var recs []*execlog.Record
	err := e.core.DB().Read(context.Background(), func(tx storage.Tx) error {
		var err error
		recs, err = tx.Tenant(tenantID).ListExecutions(storage.ExecutionFilter{Limit: 1000})
		return err
	})
	if err != nil {
		e.t.Fatal(err)
	}
	for i, j := 0, len(recs)-1; i < j; i, j = i+1, j-1 {
		recs[i], recs[j] = recs[j], recs[i]
	}
	return recs
}

func (e *env) records() []*execlog.Record {
	e.t.Helper()
	return e.recordsOf(e.tenant)
}

func (e *env) lastRecord() *execlog.Record {
	e.t.Helper()
	recs := e.records()
	if len(recs) == 0 {
		e.t.Fatal("no execution record")
	}
	return recs[len(recs)-1]
}

func messages(r *wire.ExecResponse) string { return strings.Join(r.Messages, "\n") }

// grant gives a tenant a policy from policy file content, the way the
// one-time import of policy.yaml does: allow rules, whitelist entries, and
// the read commands the patterns cover reviewed and enabled.
func (e *env) grant(tenantID, content string) {
	e.t.Helper()
	f, err := policy.Parse("grant.yaml", []byte(content))
	if err != nil {
		e.t.Fatal(err)
	}
	e.write(func(tx storage.Tx) error {
		return applyFilePolicy(tx, tenantID, f, e.core.LocalPerson().ID, "test grant for a tenant", storage.ActionPolicyVersionCreate, "", time.Now()).err
	})
}

// current reads the current policy set of a tenant, or of the platform when
// tenantID is "". It is nil when the owner has no policy.
func (e *env) current(tenantID string) *storage.PolicySet {
	e.t.Helper()
	var set *storage.PolicySet
	err := e.core.DB().Read(context.Background(), func(tx storage.Tx) error {
		var ps storage.PolicyStore = tx.Platform().PlatformPolicy()
		if tenantID != "" {
			ps = tx.Tenant(tenantID)
		}
		var err error
		set, err = storage.CurrentSet(ps)
		if errors.Is(err, storage.ErrNotFound) {
			set, err = nil, nil
		}
		return err
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return set
}

// enable marks a fake command reviewed and switches it on for a tenant.
func (e *env) enable(tenantID, path string) {
	e.t.Helper()
	e.write(func(tx storage.Tx) error {
		p := tx.Platform()
		cmd, err := p.FindCommand("fake", path)
		if err != nil {
			return err
		}
		cmd.ReviewState = storage.ReviewReviewed
		if err := p.UpdateCommand(cmd); err != nil {
			return err
		}
		now := time.Now()
		return tx.Tenant(tenantID).PutCommandSetting(&storage.CommandSetting{PackID: "fake", CommandPath: path, Enabled: true, ChangedAt: &now})
	})
}

func ruleByID(set *storage.PolicySet, id string) *storage.Rule {
	for _, r := range set.Rules {
		if r.ID == id {
			return r
		}
	}
	return nil
}

func entryByID(set *storage.PolicySet, id string) *storage.WhitelistEntry {
	for _, w := range set.Whitelist {
		if w.ID == id {
			return w
		}
	}
	return nil
}

// copyGlabPack copies packs/glab from the repository into packsDir, with
// its executable and version pattern changed to the fake backend's, so the
// core never looks for, or starts, a real glab. The grammar is the real one.
func copyGlabPack(t *testing.T, packsDir string) {
	t.Helper()
	src := filepath.Join("..", "..", "packs", "glab")
	dst := filepath.Join(packsDir, "glab")
	err := filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if rel == "pack.yaml" {
			text := string(data)
			for old, repl := range map[string]string{
				"windows: glab.exe": "windows: " + fakebackend.Name + ".exe",
				"linux: glab\n":     "linux: " + fakebackend.Name + "\n",
				"'glab (":           "'" + fakebackend.Name + " (",
			} {
				if !strings.Contains(text, old) {
					return fmt.Errorf("pack.yaml of glab no longer holds %q", old)
				}
				text = strings.Replace(text, old, repl, 1)
			}
			data = []byte(text)
		}
		return os.WriteFile(filepath.Join(dst, rel), data, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// syncBuffer is a bytes.Buffer safe for the core's goroutines.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
