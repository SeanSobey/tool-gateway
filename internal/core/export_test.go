package core

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	collogpb "go.opentelemetry.io/proto/slim/otlp/collector/logs/v1"
	"google.golang.org/protobuf/proto"

	"github.com/SeanSobey/tool-gateway/internal/export"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// Tests of the OpenTelemetry export in a running core (D103 to D110). The
// endpoint is a fake OTLP receiver on the loopback address; the export's
// rounds are driven by the test (Options.ExportTick never fires; the test
// calls Tick), so nothing depends on a ticker.

const exportHeader = "Bearer " + "core-otlp-9d8c7b6a5f4e3d2c"

// otlpSink is a fake OTLP/HTTP endpoint that keeps every request it
// decodes and answers 200.
type otlpSink struct {
	srv  *httptest.Server
	mu   sync.Mutex
	reqs []*collogpb.ExportLogsServiceRequest
	raw  [][]byte
	auth []string
}

func newOTLPSink(t *testing.T) *otlpSink {
	t.Helper()
	s := &otlpSink{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Header.Get("Content-Encoding") == "gzip" {
			zr, err := gzip.NewReader(bytes.NewReader(body))
			if err == nil {
				body, _ = io.ReadAll(zr)
			}
		}
		req := &collogpb.ExportLogsServiceRequest{}
		if err := proto.Unmarshal(body, req); err != nil {
			t.Errorf("sink: %v", err)
		}
		s.mu.Lock()
		s.reqs = append(s.reqs, req)
		s.raw = append(s.raw, body)
		s.auth = append(s.auth, r.Header.Get("Authorization"))
		s.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

// attrs returns each record's attributes, strings and string lists only,
// for records of an event.
func (s *otlpSink) attrs(event string) []map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []map[string]string
	for _, req := range s.reqs {
		for _, rl := range req.GetResourceLogs() {
			for _, sl := range rl.GetScopeLogs() {
				for _, lr := range sl.GetLogRecords() {
					if lr.GetEventName() != event {
						continue
					}
					m := map[string]string{}
					for _, kv := range lr.GetAttributes() {
						v := kv.GetValue()
						if arr := v.GetArrayValue(); arr != nil {
							var parts []string
							for _, e := range arr.GetValues() {
								parts = append(parts, e.GetStringValue())
							}
							m[kv.GetKey()] = strings.Join(parts, "|")
							continue
						}
						m[kv.GetKey()] = v.GetStringValue()
					}
					out = append(out, m)
				}
			}
		}
	}
	return out
}

// newExportEnv starts a core with the fake pack and a copy of the psql pack,
// and an export block pointing at sink, its header from an env file.
func newExportEnv(t *testing.T, sink *otlpSink) *env {
	t.Helper()
	dir := t.TempDir()
	packs := filepath.Join(dir, "packs")
	if err := fakebackend.WritePack(packs, fakebackend.PackOptions{}); err != nil {
		t.Fatal(err)
	}
	copyRepoPack(t, packs, "psql", psqlCopy())
	envDir := filepath.Join(dir, "envs")
	if err := os.MkdirAll(envDir, 0o700); err != nil {
		t.Fatal(err)
	}
	envFile := filepath.Join(envDir, "otlp.env")
	if err := os.WriteFile(envFile, []byte("OTLP_TOKEN=\""+exportHeader+"\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	extra := fmt.Sprintf("credentials:\n  env_file_dirs: [%q]\nexport:\n  otlp:\n    endpoint: %s/v1/logs\n    headers:\n      Authorization: {env_file: %q, variable: OTLP_TOKEN}\n",
		filepath.ToSlash(envDir), sink.srv.URL, filepath.ToSlash(envFile))
	if err := fakebackend.WriteConfig(dir, packs, extra); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, dir: dir, packs: packs, exportTick: make(chan time.Time)}
	e.start(nil)
	e.tenant = e.core.LocalPerson().DefaultTenantID
	if e.core.shipper == nil {
		t.Fatal("export is configured and the core has no shipper")
	}
	return e
}

// TestExportFromCore: a psql query run through the core is recorded with
// the position of its free-form value, and shipped with that value as a
// length and an HMAC, the session's client kind as the agent kind, and no
// request_hash; the status route shows the cursors to a platform
// administrator only, never to a scope token, and holds no header value.
func TestExportFromCore(t *testing.T) {
	t.Parallel()
	sink := newOTLPSink(t)
	e := newExportEnv(t, sink)
	ctx := context.Background()
	if err := e.core.shipper.Tick(ctx); err != nil { // first enable
		t.Fatal(err)
	}
	uat := e.envID(e.tenant, "uat")
	e.mcpConnection(e.tenant, "psql", "pg1.example.test", uat, e.storeRef(map[string]string{"PGUSER": pgUser, "PGPASSWORD": pgPass}))
	e.enableMCP(e.tenant, "psql")
	e.whitelistIn(e.tenant, "psql", "server", "pg1.example.test", uat)
	const query = "SELECT salary FROM staff WHERE id = 42"
	echoOf(t, e.run("uat", "psql", "-h", "pg1.example.test", "-d", "appdb", "-c", query, "--csv"))
	rec := e.lastRecord()
	if fmt.Sprint(rec.FreeFormPositions) != "[7]" || rec.Arguments[7] != query || rec.Seq == 0 {
		t.Fatalf("record: positions %v of %q, seq %d", rec.FreeFormPositions, rec.Arguments, rec.Seq)
	}
	if err := e.core.shipper.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	var shipped map[string]string
	for _, a := range sink.attrs(export.EventExecution) {
		if a["tg.execution.id"] == rec.ID {
			shipped = a
		}
	}
	if shipped == nil {
		t.Fatalf("execution %s not shipped; core.log:\n%s", rec.ID, e.logs.String())
	}
	key := e.core.shipper.Key()
	wantArgs := strings.Join(rec.Arguments[:7], "|") + "|len=" + fmt.Sprint(len(query)) + " hmac=" + export.FreeFormHMAC(key, e.tenant, query) + "|--csv"
	if shipped["tg.arguments"] != wantArgs || shipped["tg.agent.kind"] != storage.ClientOther || shipped["tg.target"] != "pg1.example.test" ||
		shipped["tg.tenant.id"] != e.tenant {
		t.Errorf("shipped %v\nwant arguments %s", shipped, wantArgs)
	}
	sink.mu.Lock()
	for i, raw := range sink.raw {
		if bytes.Contains(raw, []byte(query)) || bytes.Contains(raw, []byte(rec.RequestHash)) || bytes.Contains(raw, []byte(pgPass)) {
			t.Errorf("request %d holds the query, the request hash or the password", i)
		}
		if sink.auth[i] != exportHeader {
			t.Errorf("request %d: authorization %t", i, sink.auth[i] == exportHeader)
		}
	}
	sink.mu.Unlock()

	// The status route: a platform administrator sees the cursors.
	status, code, data := e.api(alex, "GET", "/platform/export/status", nil)
	if status != http.StatusOK {
		t.Fatalf("status: %d %s", status, code)
	}
	var st export.Status
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatal(err)
	}
	var mine *export.StreamStatus
	for i := range st.Streams {
		if s := st.Streams[i]; s.TenantID != nil && *s.TenantID == e.tenant {
			mine = &st.Streams[i]
		}
	}
	if !st.Configured || st.Endpoint == nil || len(st.Streams) < 2 || st.Streams[0].Stream != storage.ExportAudit || mine == nil ||
		mine.Position < rec.Seq || mine.LastSuccessAt == nil {
		t.Errorf("status %s", data)
	}
	if bytes.Contains(data, []byte("core-otlp-9d8c7b6a5f4e3d2c")) || bytes.Contains(data, []byte(fmt.Sprintf("%x", key))) {
		t.Error("the status answer holds the header value or the key")
	}
	// Anyone else is refused, and so is a scope token, even alex's.
	e.addPerson(blair)
	if status, code, _ := e.api(blair, "GET", "/platform/export/status", nil); status != http.StatusForbidden || code != "forbidden" {
		t.Errorf("a person who is not a platform administrator: %d %s", status, code)
	}
	sc := e.newScope(e.sessionToken(alex), e.tenant, scopeBody([]string{"psql query"}, nil))
	if status, code, _ := e.apiAs(sc.Token, "GET", "/platform/export/status", nil); status != http.StatusForbidden || code != "scope_forbidden" {
		t.Errorf("a scope token: %d %s", status, code)
	}
	if strings.Contains(e.logs.String(), "core-otlp-9d8c7b6a5f4e3d2c") {
		t.Error("core.log holds the header value")
	}
}

// TestExportStatusWhenOff: with no export block the route still answers,
// configured false, and the core has no shipper.
func TestExportStatusWhenOff(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, "")
	if e.core.shipper != nil {
		t.Fatal("a shipper with no export block")
	}
	status, code, data := e.api(alex, "GET", "/platform/export/status", nil)
	var st export.Status
	if status != http.StatusOK || json.Unmarshal(data, &st) != nil || st.Configured || st.Endpoint != nil || st.Streams == nil || len(st.Streams) != 0 {
		t.Errorf("status %d %s: %s", status, code, data)
	}
}
