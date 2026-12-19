package export

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/config"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/storage/sqlite"
)

// Tests of the OpenTelemetry export (D103 to D110), against a fake OTLP
// receiver on the loopback address (receiver_test.go). No test reaches a
// network. The clock and the back-off's random part are the test's, so no
// test waits on wall-clock speed; the one timeout a test meets is the
// exporter's own, set short.

// Invented values. headerToken is the header's secret part.
const (
	headerToken = "otlp-hdr-7c2e91d4f0a6b358"
	headerValue = "Bearer " + headerToken
	requestHash = "sha256:5e0f7c4d2b1a99887766554433221100ffeeddccbbaa00998877665544332211"
	freeQuery   = "SELECT secret_col FROM payroll WHERE id = 7"
	displayName = "Robin Example-Tester"
	beforeMark  = "before-image-marker-41"
	afterMark   = "after-image-marker-42"
	testVersion = "0.0.0-test"
)

// syncBuffer is core.log in a test.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// fixture is a state folder with a database, a config.yaml whose export
// block points at a receiver, a header from an env file, and a clock.
type fixture struct {
	t    *testing.T
	dir  string
	db   *sqlite.DB
	rcv  *receiver
	cfg  *config.Config
	logs *syncBuffer

	mu  sync.Mutex
	now time.Time

	s *Shipper
	// tweak changes the options of the next shipper made.
	tweak func(*Options)
}

func newFixture(t *testing.T, batch int) *fixture {
	t.Helper()
	f := &fixture{t: t, dir: t.TempDir(), rcv: newReceiver(t), logs: &syncBuffer{}, now: time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)}
	envDir := filepath.Join(f.dir, "envs")
	if err := os.MkdirAll(envDir, 0o700); err != nil {
		t.Fatal(err)
	}
	envFile := filepath.Join(envDir, "otlp.env")
	if err := os.WriteFile(envFile, []byte("OTLP_TOKEN=\""+headerValue+"\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	text := fmt.Sprintf(`schema: tg-config/v0
packs_dir: packs
credentials:
  env_file_dirs: [%q]
export:
  otlp:
    endpoint: %s
    headers:
      Authorization: {env_file: %q, variable: OTLP_TOKEN}
    batch_size: %d
    interval: 10s
    timeout: 5s
    deployment_environment: test
`, filepath.ToSlash(envDir), f.rcv.url(), filepath.ToSlash(envFile), batch)
	cfg, err := config.Parse(filepath.Join(f.dir, "config.yaml"), []byte(text))
	if err != nil {
		t.Fatal(err)
	}
	f.cfg = cfg
	if f.db, err = sqlite.Open(filepath.Join(f.dir, "tg.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.db.Close() })
	f.s = f.shipper()
	return f
}

// shipper makes a shipper on the fixture's state folder, as a core start
// does.
func (f *fixture) shipper() *Shipper {
	f.t.Helper()
	o := Options{DB: f.db, Config: f.cfg.Export.OTLP, EnvFileDirs: f.cfg.Credentials.EnvFilePaths, StateDir: f.dir,
		Mode: config.ModeLocal, Version: testVersion, Logger: log.New(f.logs, "", 0), Now: f.clock, Jitter: func() float64 { return 0 }}
	if f.tweak != nil {
		f.tweak(&o)
	}
	s, err := New(o)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(s.Stop)
	return s
}

func (f *fixture) clock() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *fixture) advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
}

func (f *fixture) write(fn func(tx storage.Tx) error) {
	f.t.Helper()
	if err := f.db.Write(context.Background(), fn); err != nil {
		f.t.Fatal(err)
	}
}

// tenant adds a tenant with one person and one session of client kind
// kind; it returns their ids.
func (f *fixture) tenant(name, kind string) (tenantID, personID, sessionID string) {
	f.t.Helper()
	tenantID, personID, sessionID = ids.New(), ids.New(), ids.New()
	f.write(func(tx storage.Tx) error {
		p := tx.Platform()
		if err := p.InsertTenant(&storage.Tenant{ID: tenantID, Kind: storage.TenantTeam, Name: name, Status: storage.StatusActive, CreatedAt: f.clock()}); err != nil {
			return err
		}
		if err := p.InsertPerson(&storage.Person{ID: personID, DisplayName: displayName + " " + name, ExternalID: "ext-" + personID, Status: storage.StatusActive}); err != nil {
			return err
		}
		return tx.Tenant(tenantID).InsertSession(&storage.Session{ID: sessionID, PersonID: personID, ClientKind: kind, StartedAt: f.clock()})
	})
	return
}

// exec adds an execution: a psql-like query whose --command value is
// free-form, and a --filter value joined to its flag (it starts with a
// dash), also free-form.
func (f *fixture) exec(tenantID, personID, sessionID string) *storage.Execution {
	f.t.Helper()
	e := &storage.Execution{ID: ids.New(), TenantID: tenantID, PersonID: personID, SessionID: sessionID, TraceID: ids.New(),
		PackID: "psql", CommandPath: "query", TargetKind: "server", Target: "db01.example.test", SecondaryTargetKind: "database",
		SecondaryTarget: "appdb", Operation: "read", Risk: "low",
		Arguments:         []string{"--no-psqlrc", "--host", "db01.example.test", "--command", freeQuery, "--filter=-x 1", "--csv"},
		FreeFormPositions: []int{4, 5}, RequestHash: requestHash, Decision: "allow", DecisionSource: "policy",
		DecisionReason: "allowed by rule r1 (a reason long enough to be cut by any length limit)", Status: "ok", ExitCode: 0,
		StartedAt: f.clock().Add(-time.Second), GatewayMS: 3, BackendMS: 120, ResultBytes: 2048, Error: "an error text never shipped"}
	f.write(func(tx storage.Tx) error { return tx.Tenant(tenantID).InsertExecution(e) })
	return e
}

// audit appends an audit event with before and after images.
func (f *fixture) audit(tenantID, actor string) *storage.AuditEvent {
	f.t.Helper()
	e := &storage.AuditEvent{ID: ids.New(), ActorPersonID: actor, Action: "connection.update", ObjectKind: "connection", ObjectID: ids.New(),
		Before: json.RawMessage(`{"name":"` + beforeMark + `"}`), After: json.RawMessage(`{"name":"` + afterMark + `"}`),
		Reason: "moved to the new host", At: f.clock()}
	f.write(func(tx storage.Tx) error {
		if tenantID == "" {
			return tx.Platform().AppendAudit(e)
		}
		return tx.Tenant(tenantID).AppendAudit(e)
	})
	return e
}

func (f *fixture) tick() error {
	f.t.Helper()
	return f.s.Tick(context.Background())
}

// cursor reads a tenant's executions' cursor, or the audit chain's for "".
func (f *fixture) cursor(tenantID string) *storage.ExportCursor {
	f.t.Helper()
	var c *storage.ExportCursor
	err := f.db.Read(context.Background(), func(tx storage.Tx) error {
		var err error
		if tenantID == "" {
			c, err = tx.Platform().GetExportCursor()
		} else {
			c, err = tx.Tenant(tenantID).GetExportCursor()
		}
		return err
	})
	if err != nil {
		f.t.Fatalf("cursor of %q: %v", tenantID, err)
	}
	return c
}

// accepted returns the records of the requests the receiver accepted, in
// the order received.
func (f *fixture) accepted() []record {
	var out []record
	for _, g := range f.rcv.requests() {
		if g.answer == "ok" {
			out = append(out, g.records()...)
		}
	}
	return out
}

func seqsOf(recs []record, event string) []int64 {
	var out []int64
	for _, r := range recs {
		if r.event != event {
			continue
		}
		key := "tg.seq"
		if event == EventAudit {
			key = "tg.audit.seq"
		}
		out = append(out, r.attrs[key].(int64))
	}
	return out
}

// TestShipRecords: executions and audit events arrive as OpenTelemetry log
// records with the attributes D103 lists, under the resource config.yaml
// gives; free-form values arrive as a length and an HMAC; request_hash, the
// error text, before and after and display names never leave; the audit
// records carry seq, hash and prev_hash, continuous; the header comes from
// the env file; the body is gzip; the cursors move.
func TestShipRecords(t *testing.T) {
	f := newFixture(t, 100)
	a, pa, sa := f.tenant("team-a", "claude-code")
	b, pb, sb := f.tenant("team-b", "other")
	if err := f.tick(); err != nil { // first enable, nothing yet
		t.Fatal(err)
	}
	if n := len(f.rcv.requests()); n != 0 {
		t.Fatalf("%d requests with nothing to send", n)
	}
	e1, e2 := f.exec(a, pa, sa), f.exec(a, pa, sa)
	e3 := f.exec(b, pb, sb)
	ev := []*storage.AuditEvent{f.audit("", pa), f.audit(a, pa), f.audit(b, "")}
	if err := f.tick(); err != nil {
		t.Fatal(err)
	}
	recs := f.accepted()
	if len(recs) != 6 {
		t.Fatalf("%d records, want 6", len(recs))
	}
	wantRes := map[string]any{"service.name": ServiceName, "service.version": testVersion, "tg.mode": "local", "deployment.environment.name": "test"}
	for _, r := range recs {
		if fmt.Sprint(r.resource) != fmt.Sprint(wantRes) {
			t.Errorf("resource %v, want exactly %v", r.resource, wantRes)
		}
		if r.scope != ScopeName {
			t.Errorf("scope %q", r.scope)
		}
	}
	key := f.s.Key()
	byID := map[string]record{}
	for _, r := range recs {
		if r.event == EventExecution {
			byID[r.attrs["tg.execution.id"].(string)] = r
		}
	}
	for _, e := range []*storage.Execution{e1, e2, e3} {
		r, ok := byID[e.ID]
		if !ok {
			t.Fatalf("execution %s not shipped", e.ID)
		}
		want := map[string]any{"event.name": EventExecution, "tg.seq": e.Seq, "tg.tenant.id": e.TenantID, "tg.person.id": e.PersonID,
			"tg.session.id": e.SessionID, "tg.trace_id": e.TraceID, "tg.pack": "psql", "tg.command": "query", "tg.target.kind": "server",
			"tg.target": "db01.example.test", "tg.secondary_target.kind": "database", "tg.secondary_target": "appdb", "tg.operation": "read",
			"tg.risk": "low", "tg.decision": "allow", "tg.decision.source": "policy", "tg.decision.reason": e.DecisionReason, "tg.status": "ok",
			"tg.exit_code": int64(0), "tg.gateway_ms": int64(3), "tg.backend_ms": int64(120), "tg.result_bytes": int64(2048),
			"tg.truncated": false, "tg.cache_hit": false}
		for k, v := range want {
			if r.attrs[k] != v {
				t.Errorf("%s: %s = %v, want %v", e.ID, k, r.attrs[k], v)
			}
		}
		kind := "claude-code"
		if e.TenantID == b {
			kind = "other"
		}
		if r.attrs["tg.agent.kind"] != kind {
			t.Errorf("agent kind %v, want %s", r.attrs["tg.agent.kind"], kind)
		}
		if r.timeNano != uint64(e.StartedAt.UnixNano()) {
			t.Errorf("timestamp %d, want the start %d", r.timeNano, e.StartedAt.UnixNano())
		}
		args := fmt.Sprint(r.attrs["tg.arguments"])
		wantArgs := fmt.Sprint([]any{"--no-psqlrc", "--host", "db01.example.test", "--command",
			"len=43 hmac=" + FreeFormHMAC(key, e.TenantID, freeQuery), "--filter=len=4 hmac=" + FreeFormHMAC(key, e.TenantID, "-x 1"), "--csv"})
		if args != wantArgs {
			t.Errorf("arguments %s\nwant %s", args, wantArgs)
		}
		for _, k := range []string{"tg.request_hash", "request_hash", "tg.error", "error"} {
			if _, ok := r.attrs[k]; ok {
				t.Errorf("%s shipped", k)
			}
		}
	}
	// The same value in two tenants hashes differently.
	if FreeFormHMAC(key, a, freeQuery) == FreeFormHMAC(key, b, freeQuery) {
		t.Error("the HMAC does not depend on the tenant")
	}
	audits := map[int64]record{}
	for _, r := range recs {
		if r.event == EventAudit {
			audits[r.attrs["tg.audit.seq"].(int64)] = r
		}
	}
	prev := ""
	for _, e := range ev {
		r, ok := audits[e.Seq]
		if !ok {
			t.Fatalf("audit seq %d not shipped", e.Seq)
		}
		if r.attrs["tg.audit.hash"] != e.Hash || r.attrs["tg.audit.prev_hash"] != e.PrevHash || e.PrevHash != prev ||
			r.attrs["tg.audit.id"] != e.ID || r.attrs["tg.audit.action"] != e.Action || r.attrs["tg.audit.object.id"] != e.ObjectID ||
			r.attrs["tg.audit.reason"] != e.Reason || r.timeNano != uint64(e.At.UnixNano()) {
			t.Errorf("audit %d: %v", e.Seq, r.attrs)
		}
		if (e.TenantID == "") != (r.attrs["tg.tenant.id"] == nil) || (e.ActorPersonID == "") != (r.attrs["tg.person.id"] == nil) {
			t.Errorf("audit %d tenant or actor: %v", e.Seq, r.attrs)
		}
		prev = e.Hash
	}
	for _, g := range f.rcv.requests() {
		if !g.gzipped || g.header.Get("Authorization") != headerValue || g.header.Get("Content-Type") != "application/x-protobuf" {
			t.Errorf("request: gzip %t, authorization %t, type %q", g.gzipped, g.header.Get("Authorization") == headerValue, g.header.Get("Content-Type"))
		}
		for _, never := range []string{freeQuery, "-x 1", requestHash, "an error text never shipped", beforeMark, afterMark, displayName} {
			if bytes.Contains(g.raw, []byte(never)) {
				t.Errorf("a request holds %q", never)
			}
		}
	}
	if c := f.cursor(a); c.Position != e2.Seq || c.LastSuccessAt == nil || c.SkippedBatches != 0 {
		t.Errorf("tenant a's cursor %+v", c)
	}
	if c := f.cursor(""); c.Position != ev[2].Seq || c.LastHash != ev[2].Hash {
		t.Errorf("the audit cursor %+v", c)
	}
	// Nothing new: nothing sent.
	n := len(f.rcv.requests())
	if err := f.tick(); err != nil || len(f.rcv.requests()) != n {
		t.Errorf("an idle round sent %d requests: %v", len(f.rcv.requests())-n, err)
	}
}

// TestShipWriteRecord (D146, D106): a write's content values ship as a
// flag, a length and an HMAC over the row's digest, never the plain digest
// or the text; its result_ref ships, its result_url does not; a read ships
// neither attribute.
func TestShipWriteRecord(t *testing.T) {
	f := newFixture(t, 100)
	a, pa, sa := f.tenant("team-a", "claude-code")
	if err := f.tick(); err != nil {
		t.Fatal(err)
	}
	const digest = "sha256:5f2b51ca2fdc5baa31ec02e002f69aec"
	w := &storage.Execution{ID: ids.New(), TenantID: a, PersonID: pa, SessionID: sa, TraceID: ids.New(), PackID: "glab", CommandPath: "mr create",
		TargetKind: "repository", Target: "group/project", Operation: "write", Risk: "high",
		Arguments: []string{"mr", "create", "--repo", "group/project", "--description", "[content: 21 bytes]"}, FreeFormPositions: []int{5},
		Decision: "allow", DecisionSource: "policy", DecisionReason: "allowed", Status: "ok", StartedAt: f.clock(),
		ResultRef: "group/project!42", ResultURL: "https://gitlab.example.test/group/project/-/merge_requests/42",
		Content: []storage.ContentValue{{Flag: "--description", Bytes: 21, SHA256: digest}}}
	f.write(func(tx storage.Tx) error { return tx.Tenant(a).InsertExecution(w) })
	read := f.exec(a, pa, sa)
	if err := f.tick(); err != nil {
		t.Fatal(err)
	}
	key := f.s.Key()
	for _, r := range f.accepted() {
		if r.event != EventExecution {
			continue
		}
		switch r.attrs["tg.execution.id"] {
		case w.ID:
			want := fmt.Sprint([]any{"--description len=21 hmac=" + FreeFormHMAC(key, a, digest)})
			if got := fmt.Sprint(r.attrs["tg.content"]); got != want {
				t.Errorf("content %s, want %s", got, want)
			}
			if r.attrs["tg.result_ref"] != "group/project!42" {
				t.Errorf("result_ref %v", r.attrs["tg.result_ref"])
			}
			if _, ok := r.attrs["tg.result_url"]; ok {
				t.Error("result_url shipped")
			}
		case read.ID:
			for _, k := range []string{"tg.content", "tg.result_ref"} {
				if _, ok := r.attrs[k]; ok {
					t.Errorf("a read shipped %s", k)
				}
			}
		}
	}
	for _, g := range f.rcv.requests() {
		for _, never := range []string{digest, strings.TrimPrefix(digest, "sha256:"), "merge_requests/42"} {
			if bytes.Contains(g.raw, []byte(never)) {
				t.Errorf("a request holds %q", never)
			}
		}
	}
}

// TestShipApprovalRecord (D153): a run that used an approval ships its id
// as tg.approval_id, and a dry run tg.dry_run true; a run with neither
// ships neither attribute.
func TestShipApprovalRecord(t *testing.T) {
	f := newFixture(t, 100)
	a, pa, sa := f.tenant("team-a", "claude-code")
	if err := f.tick(); err != nil {
		t.Fatal(err)
	}
	approved := &storage.Execution{ID: ids.New(), TenantID: a, PersonID: pa, SessionID: sa, TraceID: ids.New(), PackID: "twg",
		CommandPath: "jira comment create", Operation: "write", Risk: "high", Decision: "allow", DecisionSource: "policy",
		DecisionReason: "allowed", Status: "ok", StartedAt: f.clock(), ApprovalID: "ap_01JFQ7Z3K4M5N6P7Q8R9S0T1V2"}
	dry := &storage.Execution{ID: ids.New(), TenantID: a, PersonID: pa, SessionID: sa, TraceID: ids.New(), PackID: "twg",
		CommandPath: "confluence content update", Operation: "write", Risk: "high", Decision: "allow", DecisionSource: "policy",
		DecisionReason: "allowed", Status: "ok", StartedAt: f.clock(), DryRun: true}
	for _, e := range []*storage.Execution{approved, dry} {
		f.write(func(tx storage.Tx) error { return tx.Tenant(a).InsertExecution(e) })
	}
	plain := f.exec(a, pa, sa)
	if err := f.tick(); err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, r := range f.accepted() {
		if r.event != EventExecution {
			continue
		}
		id, dryRun := r.attrs["tg.approval_id"], r.attrs["tg.dry_run"]
		switch r.attrs["tg.execution.id"] {
		case approved.ID:
			seen++
			if id != approved.ApprovalID || dryRun != nil {
				t.Errorf("approved: approval_id %v dry_run %v", id, dryRun)
			}
		case dry.ID:
			seen++
			if id != nil || dryRun != true {
				t.Errorf("dry run: approval_id %v dry_run %v", id, dryRun)
			}
		case plain.ID:
			seen++
			if id != nil || dryRun != nil {
				t.Errorf("plain: approval_id %v dry_run %v", id, dryRun)
			}
		}
	}
	if seen != 3 {
		t.Errorf("%d of 3 executions shipped", seen)
	}
}

// TestFirstEnableStartsAtNewest: rows written before export is first
// enabled are never sent (D108); rows after are, and a tenant made after
// export started ships from its first row.
func TestFirstEnableStartsAtNewest(t *testing.T) {
	f := newFixture(t, 100)
	a, pa, sa := f.tenant("team-a", "other")
	old := []*storage.Execution{f.exec(a, pa, sa), f.exec(a, pa, sa)}
	oldAudit := f.audit(a, pa)
	if err := f.tick(); err != nil {
		t.Fatal(err)
	}
	if n := len(f.rcv.requests()); n != 0 {
		t.Fatalf("first enable sent %d requests of history", n)
	}
	if c := f.cursor(a); c.Position != old[1].Seq || !c.EnabledAt.Equal(f.clock()) {
		t.Errorf("cursor %+v, want at seq %d", c, old[1].Seq)
	}
	if c := f.cursor(""); c.Position != oldAudit.Seq || c.LastHash != oldAudit.Hash {
		t.Errorf("audit cursor %+v", c)
	}
	if !strings.Contains(f.logs.String(), "enabled for the first time") {
		t.Errorf("core.log: %s", f.logs.String())
	}
	b, pb, sb := f.tenant("team-b", "other")
	nb := f.exec(b, pb, sb)
	na := f.exec(a, pa, sa)
	newAudit := f.audit("", "")
	if err := f.tick(); err != nil {
		t.Fatal(err)
	}
	recs := f.accepted()
	got := map[string]bool{}
	for _, r := range recs {
		if id, ok := r.attrs["tg.execution.id"].(string); ok {
			got[id] = true
		}
	}
	if len(recs) != 3 || !got[na.ID] || !got[nb.ID] || got[old[0].ID] || got[old[1].ID] || fmt.Sprint(seqsOf(recs, EventAudit)) != fmt.Sprint([]int64{newAudit.Seq}) {
		t.Errorf("shipped %d records: %v", len(recs), got)
	}
}

// TestDownThenUp: while the endpoint is down (no answer, then 503) the
// cursor stays, the error is recorded, and the shipper backs off, doubling,
// without sending in between; once it is up everything arrives, in order,
// once.
func TestDownThenUp(t *testing.T) {
	f := newFixture(t, 2)
	a, pa, sa := f.tenant("team-a", "other")
	if err := f.tick(); err != nil {
		t.Fatal(err)
	}
	var want []int64
	for i := 0; i < 5; i++ {
		want = append(want, f.exec(a, pa, sa).Seq)
	}
	f.rcv.answer("drop", "503")
	if err := f.tick(); err == nil {
		t.Fatal("a dropped connection was taken for success")
	}
	c := f.cursor(a)
	if c.Position != 0 || c.LastError == "" || c.LastErrorAt == nil || c.LastSuccessAt != nil {
		t.Errorf("after a drop: %+v", c)
	}
	// Jitter 0: half of the interval (10s), then half of twice it.
	if next := f.s.NextTry(); !next.Equal(f.clock().Add(5 * time.Second)) {
		t.Errorf("next try %s, want 5s after %s", next, f.clock())
	}
	n := len(f.rcv.requests())
	f.advance(4 * time.Second)
	if err := f.tick(); !errors.Is(err, ErrBackingOff) || len(f.rcv.requests()) != n {
		t.Errorf("a round during the back-off: %v, %d requests", err, len(f.rcv.requests())-n)
	}
	f.advance(2 * time.Second)
	if err := f.tick(); err == nil || !strings.Contains(f.cursor(a).LastError, "503") {
		t.Fatalf("503: %v, %+v", err, f.cursor(a))
	}
	if next := f.s.NextTry(); !next.Equal(f.clock().Add(10 * time.Second)) {
		t.Errorf("second back-off: next try %s, want 10s after %s", next, f.clock())
	}
	f.advance(10 * time.Second)
	if err := f.tick(); err != nil {
		t.Fatal(err)
	}
	if got := seqsOf(f.accepted(), EventExecution); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("accepted seqs %v, want %v", got, want)
	}
	if c := f.cursor(a); c.Position != want[4] || c.LastSuccessAt == nil {
		t.Errorf("cursor %+v", c)
	}
	if f.s.NextTry() != (time.Time{}) {
		t.Error("still backing off after a success")
	}
}

// TestRestartMidBacklog: a core stopped part-way through a backlog leaves
// the cursor at the last accepted batch; the next core's shipper, with the
// same HMAC key, sends the rest, each row once, in order.
func TestRestartMidBacklog(t *testing.T) {
	f := newFixture(t, 2)
	a, pa, sa := f.tenant("team-a", "other")
	if err := f.tick(); err != nil {
		t.Fatal(err)
	}
	var want []int64
	for i := 0; i < 5; i++ {
		want = append(want, f.exec(a, pa, sa).Seq)
	}
	f.rcv.answer("ok", "503")
	if err := f.tick(); err == nil {
		t.Fatal("the 503 was taken for success")
	}
	if c := f.cursor(a); c.Position != want[1] {
		t.Fatalf("after one batch: %+v", c)
	}
	key := f.s.Key()
	f.s.Stop()
	f.s = f.shipper()
	if !bytes.Equal(f.s.Key(), key) {
		t.Error("the HMAC key changed across a restart (D110)")
	}
	if err := f.tick(); err != nil {
		t.Fatal(err)
	}
	if got := seqsOf(f.accepted(), EventExecution); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("accepted seqs %v, want %v", got, want)
	}
}

// TestPermanentRefusalSkipped: a batch the endpoint refuses for good (400,
// or a partial success) is sent once, skipped, counted, recorded in
// core.log and in one export.batch_skipped audit event; later rows ship.
func TestPermanentRefusalSkipped(t *testing.T) {
	f := newFixture(t, 10)
	a, pa, sa := f.tenant("team-a", "other")
	if err := f.tick(); err != nil {
		t.Fatal(err)
	}
	refused := []*storage.Execution{f.exec(a, pa, sa), f.exec(a, pa, sa)}
	f.rcv.answer("400")
	if err := f.tick(); err != nil {
		t.Fatalf("a skip is not a failure: %v", err)
	}
	c := f.cursor(a)
	if c.Position != refused[1].Seq || c.SkippedBatches != 1 || !strings.Contains(c.LastError, "HTTP 400") || c.LastSuccessAt != nil {
		t.Errorf("cursor after the refusal: %+v", c)
	}
	if log := f.logs.String(); !strings.Contains(log, fmt.Sprintf("skipped seq %d to %d", refused[0].Seq, refused[1].Seq)) {
		t.Errorf("core.log: %s", log)
	}
	var events []*storage.AuditEvent
	err := f.db.Read(context.Background(), func(tx storage.Tx) error {
		var err error
		events, err = tx.Tenant(a).ListAudit(storage.AuditFilter{Limit: 10})
		return err
	})
	if err != nil || len(events) != 1 || events[0].Action != ActionSkipped || events[0].ObjectID != "execution/"+a ||
		events[0].ActorPersonID != "" || !strings.Contains(string(events[0].After), `"http_status":400`) {
		t.Fatalf("audit events %+v %v", events, err)
	}
	// Later rows ship; the refused ones are never sent again. The skip's
	// own audit event ships too.
	later := f.exec(a, pa, sa)
	if err := f.tick(); err != nil {
		t.Fatal(err)
	}
	sent := map[string]int{}
	for _, r := range f.rcv.records() {
		if id, ok := r.attrs["tg.execution.id"].(string); ok {
			sent[id]++
		}
	}
	if sent[refused[0].ID] != 1 || sent[refused[1].ID] != 1 || sent[later.ID] != 1 {
		t.Errorf("sent %v", sent)
	}
	if got := f.accepted(); len(got) != 2 || got[0].attrs["tg.audit.action"] != ActionSkipped {
		t.Errorf("accepted after the skip: %+v", got)
	}
	// A partial success (200 with rejected records) is skipped the same way.
	f.exec(a, pa, sa)
	f.rcv.answer("partial")
	if err := f.tick(); err != nil {
		t.Fatal(err)
	}
	if c := f.cursor(a); c.SkippedBatches != 2 {
		t.Errorf("after a partial success: %+v", c)
	}
}

// TestSkipEventOncePerEpisode: an endpoint that refuses every audit batch
// for good, the skip events' own included, gets each batch skipped, counted
// and logged, but only the first skip after a success writes an
// export.batch_skipped event: one per episode of refusals, however many
// rounds run. A new episode after an accepted batch writes one more.
func TestSkipEventOncePerEpisode(t *testing.T) {
	f := newFixture(t, 10)
	if err := f.tick(); err != nil {
		t.Fatal(err)
	}
	skipEvents := func() int {
		t.Helper()
		var n int
		err := f.db.Read(context.Background(), func(tx storage.Tx) error {
			var err error
			n, err = tx.Platform().CountAuditAction(ActionSkipped)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	rounds := func(n int) {
		t.Helper()
		for i := 0; i < n; i++ {
			if err := f.tick(); err != nil {
				t.Fatalf("round %d: %v", i, err)
			}
		}
	}
	f.rcv.answerAfter("400")
	f.audit("", "")
	rounds(6)
	c := f.cursor("")
	if n := skipEvents(); n != 1 || !c.Refusing || c.SkippedBatches != 2 || c.LastSuccessAt != nil {
		t.Fatalf("first episode: %d skip events, cursor %+v", n, c)
	}
	// Two skips within a minute: one core.log line; the exact count is the
	// cursor's.
	if got := strings.Count(f.logs.String(), "the endpoint refused them for good"); got != 1 {
		t.Errorf("core.log has %d skip lines in a minute, want 1:\n%s", got, f.logs.String())
	}
	// Another refused batch in the same episode: counted, no new event.
	f.audit("", "")
	rounds(3)
	if n, c := skipEvents(), f.cursor(""); n != 1 || c.SkippedBatches != 3 {
		t.Fatalf("same episode: %d skip events, cursor %+v", n, c)
	}
	// Accepted: the episode ends.
	f.rcv.answerAfter("ok")
	f.audit("", "")
	rounds(1)
	if c := f.cursor(""); c.Refusing || c.LastSuccessAt == nil {
		t.Fatalf("after a success: %+v", c)
	}
	// A new episode: one more event, however many rounds.
	f.rcv.answerAfter("400")
	f.audit("", "")
	rounds(6)
	if n, c := skipEvents(), f.cursor(""); n != 2 || !c.Refusing || c.SkippedBatches != 5 {
		t.Fatalf("second episode: %d skip events, cursor %+v", n, c)
	}
}

// TestHostileRefusalText: an endpoint's refusal text with a tag character
// above U+FFFF, a bidirectional override, a line separator, a NUL and a byte
// that is not UTF-8 reaches the cursor, core.log and the skip event only
// sanitised; the event's after image is valid JSON, and the audit lists
// still answer.
func TestHostileRefusalText(t *testing.T) {
	f := newFixture(t, 10)
	a, pa, sa := f.tenant("team-a", "other")
	if err := f.tick(); err != nil {
		t.Fatal(err)
	}
	f.exec(a, pa, sa)
	f.rcv.answer("400hostile")
	if err := f.tick(); err != nil {
		t.Fatal(err)
	}
	c := f.cursor(a)
	var events []*storage.AuditEvent
	err := f.db.Read(context.Background(), func(tx storage.Tx) error {
		var err error
		if events, err = tx.Tenant(a).ListAudit(storage.AuditFilter{Limit: 10}); err != nil {
			return err
		}
		_, err = tx.Platform().ListAudit(storage.AuditFilter{Limit: 10})
		return err
	})
	if err != nil || len(events) != 1 || events[0].Action != ActionSkipped {
		t.Fatalf("audit list: %+v %v", events, err)
	}
	if !json.Valid(events[0].After) {
		t.Fatalf("the after image is not valid JSON: %q", events[0].After)
	}
	var img struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(events[0].After, &img); err != nil || !strings.Contains(img.Error, "too old") {
		t.Errorf("after image %s: %v", events[0].After, err)
	}
	for where, text := range map[string]string{"last_error": c.LastError, "after": img.Error, "core.log": f.logs.String()} {
		for _, r := range text {
			if r == 0xE0001 || r == 0x202E || r == 0x2028 || r == 0 {
				t.Errorf("%s holds U+%04X: %q", where, r, text)
			}
		}
		if strings.Contains(text, "\xff") {
			t.Errorf("%s holds a byte that is not UTF-8", where)
		}
	}
	// The admin views marshal the image as it is stored.
	if _, err := json.Marshal(events[0]); err != nil {
		t.Errorf("the event does not marshal: %v", err)
	}
}

// TestOversizedRecordSkipped: a batch whose request body would be above
// the size cap is not sent; it is halved until a part fits, the parts that
// fit ship, and a single record that can never fit is skipped as a
// permanent refusal (counted, with a skip event), so shipping goes on.
func TestOversizedRecordSkipped(t *testing.T) {
	f := newFixture(t, 10)
	f.s.Stop()
	f.tweak = func(o *Options) { o.MaxRequestBytes = 4096 }
	f.s = f.shipper()
	a, pa, sa := f.tenant("team-a", "other")
	if err := f.tick(); err != nil {
		t.Fatal(err)
	}
	small1 := f.exec(a, pa, sa)
	// A long value that is not free-form (denied requests are logged too),
	// random, so it does not compress below the cap.
	noise := make([]byte, 8000)
	if _, err := rand.Read(noise); err != nil {
		t.Fatal(err)
	}
	big := &storage.Execution{ID: ids.New(), TenantID: a, PersonID: pa, SessionID: sa, TraceID: ids.New(), PackID: "psql", CommandPath: "query",
		Operation: "read", Risk: "low", Decision: "deny", DecisionSource: "policy", Status: "not_run", StartedAt: f.clock(),
		Arguments: []string{"--host", hex.EncodeToString(noise)}, DecisionReason: "denied by a rule"}
	f.write(func(tx storage.Tx) error { return tx.Tenant(a).InsertExecution(big) })
	small2 := f.exec(a, pa, sa)
	if err := f.tick(); err != nil {
		t.Fatal(err)
	}
	sent := map[string]bool{}
	for _, r := range f.accepted() {
		if id, ok := r.attrs["tg.execution.id"].(string); ok {
			sent[id] = true
		}
	}
	if !sent[small1.ID] || !sent[small2.ID] || sent[big.ID] {
		t.Errorf("shipped %v; want the two small ones only", sent)
	}
	for _, g := range f.rcv.requests() {
		if len(g.raw) > 0 && bytes.Contains(g.raw, []byte(big.ID)) {
			t.Error("the oversized record reached the endpoint")
		}
	}
	c := f.cursor(a)
	if c.Position != small2.Seq || c.SkippedBatches != 1 || !strings.Contains(c.LastError, "size cap") {
		t.Errorf("cursor %+v", c)
	}
	var n int
	err := f.db.Read(context.Background(), func(tx storage.Tx) error {
		var err error
		n, err = tx.Platform().CountAuditAction(ActionSkipped)
		return err
	})
	if err != nil || n != 1 {
		t.Errorf("%d skip events: %v", n, err)
	}
}

// TestFailingStreamDoesNotStopOthers: each stream backs off on its own: a
// tenant whose batches fail does not stop a later tenant, or the audit
// chain, in the same round.
func TestFailingStreamDoesNotStopOthers(t *testing.T) {
	f := newFixture(t, 10)
	a, pa, sa := f.tenant("team-a", "other")
	b, pb, sb := f.tenant("team-b", "other")
	if a > b {
		a, pa, sa, b, pb, sb = b, pb, sb, a, pa, sa // a is shipped first
	}
	if err := f.tick(); err != nil {
		t.Fatal(err)
	}
	f.rcv.answerBy(func(g *got) string {
		for _, r := range g.records() {
			if r.attrs["tg.tenant.id"] == a && r.event == EventExecution {
				return "503"
			}
		}
		return ""
	})
	ea := f.exec(a, pa, sa)
	eb := f.exec(b, pb, sb)
	ev := f.audit("", "")
	if err := f.tick(); err == nil {
		t.Fatal("tenant a's failure was not reported")
	}
	if c := f.cursor(a); c.Position != 0 || c.LastError == "" {
		t.Errorf("tenant a: %+v", c)
	}
	if c := f.cursor(b); c.Position != eb.Seq || c.LastSuccessAt == nil {
		t.Errorf("tenant b did not ship after tenant a failed: %+v", c)
	}
	if c := f.cursor(""); c.Position != ev.Seq {
		t.Errorf("the audit chain did not ship: %+v", c)
	}
	if f.s.NextTryOf(storage.ExportExecutions+"/"+a).IsZero() || !f.s.NextTryOf(storage.ExportExecutions+"/"+b).IsZero() {
		t.Error("the back-off is not per stream")
	}
	// While a backs off, b's new rows still ship.
	eb2 := f.exec(b, pb, sb)
	if err := f.tick(); !errors.Is(err, ErrBackingOff) {
		t.Errorf("a round with a stream backing off: %v", err)
	}
	if c := f.cursor(b); c.Position != eb2.Seq {
		t.Errorf("tenant b during a's back-off: %+v", c)
	}
	// Once a's endpoint answers, a ships.
	f.rcv.answerBy(nil)
	f.advance(time.Hour)
	if err := f.tick(); err != nil {
		t.Fatal(err)
	}
	if c := f.cursor(a); c.Position != ea.Seq {
		t.Errorf("tenant a after its back-off: %+v", c)
	}
}

// TestKeyMadeOnce: cores starting together on a fresh state folder end up
// with one HMAC key: it is created exclusively, and the losers read the
// winner's back.
func TestKeyMadeOnce(t *testing.T) {
	dir := t.TempDir()
	const cores = 8
	keys := make(chan []byte, cores)
	errs := make(chan error, cores)
	for i := 0; i < cores; i++ {
		go func() {
			k, err := loadKey(dir)
			keys <- k
			errs <- err
		}()
	}
	var first []byte
	for i := 0; i < cores; i++ {
		k, err := <-keys, <-errs
		if err != nil {
			t.Fatal(err)
		}
		if first == nil {
			first = k
		} else if !bytes.Equal(k, first) {
			t.Fatal("two cores got different keys")
		}
	}
	if again, err := loadKey(dir); err != nil || !bytes.Equal(again, first) || len(first) != KeyBytes {
		t.Errorf("the key changed on a later start: %v", err)
	}
}

// TestHangAndBusyKeepCursor: an endpoint that does not answer within the
// timeout, then one that answers 503, leave the cursor where it was; the
// shipper backs off and sends it once the endpoint answers.
func TestHangAndBusyKeepCursor(t *testing.T) {
	f := newFixture(t, 10)
	f.cfg.Export.OTLP.Wait = 300 * time.Millisecond // the one wait: the exporter's own timeout
	a, pa, sa := f.tenant("team-a", "other")
	if err := f.tick(); err != nil {
		t.Fatal(err)
	}
	e := f.exec(a, pa, sa)
	f.rcv.answer("hang", "503")
	if err := f.tick(); err == nil {
		t.Fatal("a hang was taken for success")
	}
	if c := f.cursor(a); c.Position != 0 || c.LastError == "" {
		t.Errorf("after a hang: %+v", c)
	}
	f.advance(time.Minute)
	if err := f.tick(); err == nil {
		t.Fatal("a 503 was taken for success")
	}
	f.advance(time.Minute)
	if err := f.tick(); err != nil {
		t.Fatal(err)
	}
	if got := seqsOf(f.accepted(), EventExecution); fmt.Sprint(got) != fmt.Sprint([]int64{e.Seq}) {
		t.Errorf("accepted %v", got)
	}
}

// TestOTELEnvironmentChangesNothing: OTEL_* variables in the core's
// environment change neither where records go, nor how (headers,
// compression, timeout, TLS), nor the resource or the records.
func TestOTELEnvironmentChangesNothing(t *testing.T) {
	other := newReceiver(t)
	for k, v := range map[string]string{
		"OTEL_EXPORTER_OTLP_ENDPOINT":                 other.srv.URL,
		"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT":            other.url(),
		"OTEL_EXPORTER_OTLP_HEADERS":                  "X-Leak=env-header-value,Authorization=env-auth",
		"OTEL_EXPORTER_OTLP_LOGS_HEADERS":             "X-Leak-Logs=env-header-value",
		"OTEL_EXPORTER_OTLP_TIMEOUT":                  "1",
		"OTEL_EXPORTER_OTLP_LOGS_TIMEOUT":             "1",
		"OTEL_EXPORTER_OTLP_COMPRESSION":              "none",
		"OTEL_EXPORTER_OTLP_LOGS_COMPRESSION":         "none",
		"OTEL_EXPORTER_OTLP_INSECURE":                 "false",
		"OTEL_EXPORTER_OTLP_CERTIFICATE":              filepath.Join(t.TempDir(), "no-such-ca.pem"),
		"OTEL_EXPORTER_OTLP_LOGS_CLIENT_CERTIFICATE":  filepath.Join(t.TempDir(), "no-such-cert.pem"),
		"OTEL_EXPORTER_OTLP_LOGS_CLIENT_KEY":          filepath.Join(t.TempDir(), "no-such-key.pem"),
		"OTEL_RESOURCE_ATTRIBUTES":                    "leak.attribute=from-env,service.namespace=leaky",
		"OTEL_SERVICE_NAME":                           "leaky-service",
		"OTEL_LOGRECORD_ATTRIBUTE_COUNT_LIMIT":        "1",
		"OTEL_LOGRECORD_ATTRIBUTE_VALUE_LENGTH_LIMIT": "2",
	} {
		t.Setenv(k, v)
	}
	f := newFixture(t, 10)
	a, pa, sa := f.tenant("team-a", "other")
	if err := f.tick(); err != nil {
		t.Fatal(err)
	}
	e := f.exec(a, pa, sa)
	f.audit(a, pa)
	if err := f.tick(); err != nil {
		t.Fatal(err)
	}
	if n := len(other.requests()); n != 0 {
		t.Errorf("the endpoint from the environment got %d requests", n)
	}
	reqs := f.rcv.requests()
	if len(reqs) != 2 {
		t.Fatalf("%d requests at the configured endpoint", len(reqs))
	}
	for _, g := range reqs {
		if !g.gzipped || g.header.Get("X-Leak") != "" || g.header.Get("X-Leak-Logs") != "" || g.header.Get("Authorization") != headerValue {
			t.Errorf("request headers: gzip %t, %v", g.gzipped, g.header)
		}
	}
	recs := f.accepted()
	for _, r := range recs {
		if len(r.resource) != 4 || r.resource["service.name"] != ServiceName || r.resource["leak.attribute"] != nil {
			t.Errorf("resource %v", r.resource)
		}
		if r.event == EventExecution && (r.attrs["tg.decision.reason"] != e.DecisionReason || len(r.attrs) < 25) {
			t.Errorf("execution record cut: %d attributes, reason %v", len(r.attrs), r.attrs["tg.decision.reason"])
		}
	}
	logs := f.logs.String()
	if strings.Contains(logs, "no-such") {
		t.Errorf("a certificate path from the environment was read: %s", logs)
	}
	// core.log names each resource variable it ignored, never its value.
	for _, name := range ResourceVariables {
		if !strings.Contains(logs, name+" was set in the core's environment and is ignored") {
			t.Errorf("core.log does not name %s:\n%s", name, logs)
		}
	}
	if strings.Contains(logs, "leak.attribute") || strings.Contains(logs, "leaky") {
		t.Errorf("core.log quotes a resource variable's value:\n%s", logs)
	}
}

// TestSecretsAppearNowhere: the header value is sent as the header and
// nowhere else: not in core.log (an endpoint that echoes it in an error is
// masked), the database, the status answer or any record; the HMAC key is
// in its file and nowhere else.
func TestSecretsAppearNowhere(t *testing.T) {
	f := newFixture(t, 10)
	a, pa, sa := f.tenant("team-a", "other")
	if err := f.tick(); err != nil {
		t.Fatal(err)
	}
	f.exec(a, pa, sa)
	f.audit("", pa)
	f.rcv.answer("echo503", "echo503", "400")
	_ = f.tick()
	f.advance(time.Hour)
	_ = f.tick()
	f.advance(time.Hour)
	f.exec(a, pa, sa)
	if err := f.tick(); err != nil {
		t.Fatal(err)
	}
	st, err := ReadStatus(context.Background(), f.db, f.cfg.Export.OTLP)
	if err != nil {
		t.Fatal(err)
	}
	status, _ := json.Marshal(st)
	if len(st.Streams) != 2 || st.Streams[0].SkippedBatches != 1 {
		t.Errorf("status %s", status)
	}
	// The endpoint's echo of the header reached core.log masked.
	if !strings.Contains(f.logs.String(), "[redacted]") {
		t.Errorf("core.log shows no masked echo:\n%s", f.logs.String())
	}
	keyHex := hex.EncodeToString(f.s.Key())
	keyFile, err := os.ReadFile(KeyPath(f.dir))
	if err != nil || string(keyFile) != keyHex || len(f.s.Key()) != KeyBytes {
		t.Fatalf("key file %q: %v", keyFile, err)
	}
	f.s.Stop()
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	secrets := []string{headerToken, keyHex, strings.ToUpper(keyHex)}
	places := map[string][]byte{"core.log": []byte(f.logs.String()), "status": status}
	for i, g := range f.rcv.requests() {
		places[fmt.Sprintf("request %d", i)] = g.raw
	}
	err = filepath.WalkDir(f.dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path == KeyPath(f.dir) || strings.HasSuffix(path, "otlp.env") {
			return err
		}
		data, err := os.ReadFile(path)
		places[path] = data
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for where, data := range places {
		for _, s := range secrets {
			if bytes.Contains(data, []byte(s)) {
				t.Errorf("%s holds a secret (%.6s...)", where, s)
			}
		}
	}
	if _, ok := places[filepath.Join(f.dir, "tg.db")]; !ok {
		t.Error("the database was not searched")
	}
}

// watchStore records every read of executions through a tenant's handle.
type watchStore struct {
	storage.Store
	mu    sync.Mutex
	reads map[string][]string // handle's tenant -> tenants of the rows it returned
}

func (w *watchStore) Read(ctx context.Context, fn func(storage.Tx) error) error {
	return w.Store.Read(ctx, func(tx storage.Tx) error { return fn(watchTx{tx, w}) })
}

func (w *watchStore) Write(ctx context.Context, fn func(storage.Tx) error) error {
	return w.Store.Write(ctx, func(tx storage.Tx) error { return fn(watchTx{tx, w}) })
}

type watchTx struct {
	storage.Tx
	w *watchStore
}

func (x watchTx) Tenant(id string) storage.TenantScope { return watchTenant{x.Tx.Tenant(id), id, x.w} }

type watchTenant struct {
	storage.TenantScope
	id string
	w  *watchStore
}

func (t watchTenant) ExecutionsAfter(seq int64, limit int) ([]*storage.Execution, error) {
	rows, err := t.TenantScope.ExecutionsAfter(seq, limit)
	t.w.mu.Lock()
	defer t.w.mu.Unlock()
	if t.w.reads == nil {
		t.w.reads = map[string][]string{}
	}
	for _, r := range rows {
		t.w.reads[t.id] = append(t.w.reads[t.id], r.TenantID)
	}
	return rows, err
}

// TestTenantHandles: the shipper reads each tenant's executions through that
// tenant's own handle, and each record names the tenant whose handle read
// it.
func TestTenantHandles(t *testing.T) {
	f := newFixture(t, 10)
	w := &watchStore{Store: f.db}
	f.s.Stop()
	s, err := New(Options{DB: w, Config: f.cfg.Export.OTLP, EnvFileDirs: f.cfg.Credentials.EnvFilePaths, StateDir: f.dir, Mode: "local",
		Version: testVersion, Logger: log.New(f.logs, "", 0), Now: f.clock, Jitter: func() float64 { return 0 }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Stop)
	f.s = s
	a, pa, sa := f.tenant("team-a", "other")
	b, pb, sb := f.tenant("team-b", "other")
	if err := f.tick(); err != nil {
		t.Fatal(err)
	}
	f.exec(a, pa, sa)
	f.exec(b, pb, sb)
	f.exec(a, pa, sa)
	if err := f.tick(); err != nil {
		t.Fatal(err)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.reads[a]) != 2 || len(w.reads[b]) != 1 {
		t.Errorf("rows read through each handle: %v", w.reads)
	}
	for handle, tenants := range w.reads {
		for _, got := range tenants {
			if got != handle {
				t.Errorf("tenant %s's handle returned a row of %s", handle, got)
			}
		}
	}
	perRequest := map[string]bool{}
	for _, g := range f.rcv.requests() {
		ts := map[string]bool{}
		for _, r := range g.records() {
			if id, ok := r.attrs["tg.tenant.id"].(string); ok && r.event == EventExecution {
				ts[id] = true
			}
		}
		if len(ts) > 1 {
			t.Errorf("one request mixes tenants: %v", ts)
		}
		for id := range ts {
			perRequest[id] = true
		}
	}
	if !perRequest[a] || !perRequest[b] {
		t.Errorf("tenants shipped: %v", perRequest)
	}
}

// TestBackoffBounded: the wait doubles from the interval, is capped at
// MaxBackoff, and is between half and all of the step.
func TestBackoffBounded(t *testing.T) {
	s := &Shipper{cfg: &config.OTLPConfig{Every: 10 * time.Second}}
	for _, j := range []float64{0, 0.5, 0.999} {
		s.jitter = func() float64 { return j }
		prev := time.Duration(0)
		for n := 1; n < 60; n++ {
			d := s.backoff(n)
			if d < 5*time.Second || d > MaxBackoff || d < prev {
				t.Fatalf("jitter %v, failure %d: %s after %s", j, n, d, prev)
			}
			prev = d
		}
		if prev < MaxBackoff/2 {
			t.Errorf("jitter %v: capped at %s", j, prev)
		}
	}
}

// TestErrorLogRedactsAndLimits: a line is written with header values, their
// parts and secret shapes masked, control characters dropped, and once a
// minute per kind, saying how many were held back.
func TestErrorLogRedactsAndLimits(t *testing.T) {
	buf := &syncBuffer{}
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	l := newErrorLog(log.New(buf, "", 0), func() time.Time { return now })
	l.setSecrets(headerValue)
	l.Printf("k", "the endpoint said %s and %s\nforged line", headerValue, headerToken)
	l.Printf("k", "again %s", headerToken)
	l.handle(errors.New("sdk failure 1 with " + headerToken))
	l.handle(errors.New("sdk failure 2 with " + headerToken))
	now = now.Add(61 * time.Second)
	l.Printf("k", "later")
	out := buf.String()
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if strings.Contains(out, headerToken) || strings.Contains(out, "\nforged") || len(lines) != 3 {
		t.Fatalf("log:\n%s", out)
	}
	if !strings.Contains(lines[2], "1 more like this") || !strings.Contains(lines[0], "[redacted]") {
		t.Errorf("log:\n%s", out)
	}
}

// TestStopIsBounded: stopping while a batch hangs gives it the grace
// period, then cancels it; the cursor has not moved.
func TestStopIsBounded(t *testing.T) {
	f := newFixture(t, 10)
	f.cfg.Export.OTLP.Wait = time.Hour // only the stop can end the hang
	a, pa, sa := f.tenant("team-a", "other")
	if err := f.tick(); err != nil {
		t.Fatal(err)
	}
	f.exec(a, pa, sa)
	f.s.Stop()
	// The grace period ends when the test says, not on a clock.
	graceAsked := make(chan time.Duration, 1)
	graceOver := make(chan time.Time)
	f.tweak = func(o *Options) {
		o.Grace = 5 * time.Second
		o.GraceTimer = func(d time.Duration) <-chan time.Time { graceAsked <- d; return graceOver }
	}
	s := f.shipper()
	arrived := make(chan struct{})
	f.rcv.answer("hang")
	f.rcv.onRequest(func() { close(arrived) })
	tick := make(chan time.Time, 1)
	s.StartTick(tick)
	tick <- f.clock()
	<-arrived
	stopped := make(chan struct{})
	go func() { s.Stop(); close(stopped) }()
	// Fail, never hang, if the stop does not wait for the grace period or
	// does not end once it is over.
	guard := time.Minute
	if dl, ok := t.Deadline(); ok {
		guard = time.Until(dl) - 10*time.Second
	}
	select {
	case d := <-graceAsked:
		if d != 5*time.Second {
			t.Errorf("grace %s", d)
		}
	case <-stopped:
		t.Fatal("Stop returned before the grace period, with a batch in flight")
	case <-time.After(guard):
		t.Fatal("Stop never started its grace period")
	}
	close(graceOver)
	select {
	case <-stopped:
	case <-time.After(guard):
		t.Fatal("Stop did not return after the grace period: the batch in flight was not cancelled")
	}
	if c := f.cursor(a); c.Position != 0 {
		t.Errorf("cursor moved: %+v", c)
	}
	if reqs := f.rcv.requests(); len(reqs) != 1 || !slices.ContainsFunc(reqs, func(g *got) bool { return g.answer == "hang" }) {
		t.Errorf("requests %d", len(reqs))
	}
}
