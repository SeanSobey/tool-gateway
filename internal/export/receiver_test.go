package export

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	collogpb "go.opentelemetry.io/proto/slim/otlp/collector/logs/v1"
	cpb "go.opentelemetry.io/proto/slim/otlp/common/v1"
	"google.golang.org/protobuf/proto"
)

// receiver is a fake OTLP/HTTP endpoint on the loopback address: it decodes
// each request (gzip, then the OTLP protobuf) and answers what the test
// queued: "ok" (200), "400", "503", "hang" (no answer until the client gives
// up or the test releases it), "drop" (the connection is closed with no
// answer), "partial" (200 with a partial success that rejects records), or
// "echo503" (503 whose body repeats the request's headers). Nothing leaves
// the machine.
type receiver struct {
	t   *testing.T
	srv *httptest.Server

	mu      sync.Mutex
	queue   []string
	reqs    []*got
	release chan struct{}
	hook    func()
	// then is the answer once the queue is empty ("" means "ok").
	then string
	// decide, when set, chooses the answer from the decoded request,
	// before the queue is looked at ("" falls through to it).
	decide func(*got) string
}

// answerBy sets decide.
func (r *receiver) answerBy(fn func(*got) string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.decide = fn
}

// hostileBody is an endpoint's refusal text holding a tag character above
// U+FFFF (which %q would write as an escape JSON does not accept), a
// right-to-left override, a line separator, a NUL and a byte that is not
// UTF-8.
var hostileBody = "too old" + string(rune(0xE0001)) + string(rune(0x202E)) + "gnirts" + string(rune(0x2028)) + "x\x00y\xff"

// answerAfter sets the answer given once the queued ones are used up.
func (r *receiver) answerAfter(mode string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.then = mode
}

// onRequest calls fn once, when the next request has been decoded.
func (r *receiver) onRequest(fn func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hook = fn
}

// got is one request the receiver decoded.
type got struct {
	header  http.Header
	gzipped bool
	raw     []byte // the decoded body
	req     *collogpb.ExportLogsServiceRequest
	answer  string
}

func newReceiver(t *testing.T) *receiver {
	t.Helper()
	r := &receiver{t: t, release: make(chan struct{})}
	r.srv = httptest.NewServer(http.HandlerFunc(r.serve))
	t.Cleanup(func() {
		r.mu.Lock()
		select {
		case <-r.release:
		default:
			close(r.release)
		}
		r.mu.Unlock()
		r.srv.Close()
	})
	return r
}

// url is the endpoint for config.yaml.
func (r *receiver) url() string { return r.srv.URL + "/v1/logs" }

// answer queues answers for the next requests; after them every request is
// answered "ok".
func (r *receiver) answer(modes ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.queue = append(r.queue, modes...)
}

// requests returns the requests received so far.
func (r *receiver) requests() []*got {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]*got(nil), r.reqs...)
}

func (r *receiver) serve(w http.ResponseWriter, req *http.Request) {
	data, err := io.ReadAll(req.Body)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	g := &got{header: req.Header.Clone(), gzipped: req.Header.Get("Content-Encoding") == "gzip"}
	if g.gzipped {
		zr, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			r.t.Errorf("receiver: not gzip: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if data, err = io.ReadAll(zr); err != nil {
			r.t.Errorf("receiver: gzip: %v", err)
		}
	}
	g.raw = data
	g.req = &collogpb.ExportLogsServiceRequest{}
	if err := proto.Unmarshal(data, g.req); err != nil {
		r.t.Errorf("receiver: not an OTLP request: %v", err)
	}
	r.mu.Lock()
	mode := "ok"
	if r.then != "" {
		mode = r.then
	}
	if len(r.queue) > 0 {
		mode, r.queue = r.queue[0], r.queue[1:]
	}
	if r.decide != nil {
		if m := r.decide(g); m != "" {
			mode = m
		}
	}
	g.answer = mode
	r.reqs = append(r.reqs, g)
	release := r.release
	hook := r.hook
	r.hook = nil
	r.mu.Unlock()
	if hook != nil {
		hook()
	}

	switch mode {
	case "ok":
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
	case "400":
		http.Error(w, "the records are too old", http.StatusBadRequest)
	case "400hostile":
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, hostileBody)
	case "503":
		http.Error(w, "busy", http.StatusServiceUnavailable)
	case "echo503":
		http.Error(w, fmt.Sprintf("busy; you sent %v", req.Header), http.StatusServiceUnavailable)
	case "partial":
		body, _ := proto.Marshal(&collogpb.ExportLogsServiceResponse{PartialSuccess: &collogpb.ExportLogsPartialSuccess{
			RejectedLogRecords: 1, ErrorMessage: "one record is too old"}})
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	case "hang":
		select {
		case <-req.Context().Done():
		case <-release:
		}
	case "drop":
		hj, ok := w.(http.Hijacker)
		if !ok {
			r.t.Error("receiver: cannot drop the connection")
			return
		}
		conn, _, err := hj.Hijack()
		if err == nil {
			_ = conn.Close()
		}
	default:
		r.t.Errorf("receiver: unknown mode %q", mode)
	}
}

// record is one log record as received, with its resource.
type record struct {
	resource map[string]any
	scope    string
	event    string
	timeNano uint64
	attrs    map[string]any
	body     string
}

// records flattens every request's records, in the order received.
func (r *receiver) records() []record {
	var out []record
	for _, g := range r.requests() {
		out = append(out, g.records()...)
	}
	return out
}

func (g *got) records() []record {
	var out []record
	for _, rl := range g.req.GetResourceLogs() {
		res := kvs(rl.GetResource().GetAttributes())
		for _, sl := range rl.GetScopeLogs() {
			for _, lr := range sl.GetLogRecords() {
				out = append(out, record{resource: res, scope: sl.GetScope().GetName(), event: lr.GetEventName(),
					timeNano: lr.GetTimeUnixNano(), attrs: kvs(lr.GetAttributes()), body: lr.GetBody().GetStringValue()})
			}
		}
	}
	return out
}

func kvs(list []*cpb.KeyValue) map[string]any {
	out := map[string]any{}
	for _, kv := range list {
		out[kv.GetKey()] = anyValue(kv.GetValue())
	}
	return out
}

func anyValue(v *cpb.AnyValue) any {
	switch x := v.GetValue().(type) {
	case *cpb.AnyValue_StringValue:
		return x.StringValue
	case *cpb.AnyValue_IntValue:
		return x.IntValue
	case *cpb.AnyValue_BoolValue:
		return x.BoolValue
	case *cpb.AnyValue_DoubleValue:
		return x.DoubleValue
	case *cpb.AnyValue_ArrayValue:
		var out []any
		for _, e := range x.ArrayValue.GetValues() {
			out = append(out, anyValue(e))
		}
		return out
	}
	return nil
}
