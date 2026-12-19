package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// pipeServer is an in-process stdio server for client tests: handle gets
// each message and returns the lines to write back.
type pipeServer struct {
	toServer   *io.PipeWriter
	fromServer *io.PipeReader
	mu         sync.Mutex
	seen       []string
}

func newPipeServer(t *testing.T, handle func(m map[string]any) []string) (*Client, *pipeServer) {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	s := &pipeServer{toServer: inW, fromServer: outR}
	go func() {
		sc := bufio.NewScanner(inR)
		sc.Buffer(make([]byte, 1<<20), 1<<22)
		for sc.Scan() {
			line := sc.Text()
			s.mu.Lock()
			s.seen = append(s.seen, line)
			s.mu.Unlock()
			var m map[string]any
			if json.Unmarshal([]byte(line), &m) != nil {
				continue
			}
			if _, hasID := m["id"]; !hasID {
				continue // a notification: a server never answers one
			}
			for _, reply := range handle(m) {
				if _, err := io.WriteString(outW, reply+"\n"); err != nil {
					return
				}
			}
		}
		outW.Close()
	}()
	c := NewStdio(inW, outR, 64*1024)
	t.Cleanup(func() { c.Close(); inW.Close(); outR.Close() })
	return c, s
}

func (s *pipeServer) lines() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.seen...)
}

func reply(m map[string]any, result string) string {
	id, _ := json.Marshal(m["id"])
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, id, result)
}

func initResult(proto, name string, tools bool) string {
	caps := `{}`
	if tools {
		caps = `{"tools":{}}`
	}
	return fmt.Sprintf(`{"protocolVersion":%q,"capabilities":%s,"serverInfo":{"name":%q,"version":"9.9.9"}}`, proto, caps, name)
}

func TestInitializeNegotiation(t *testing.T) {
	for _, c := range []struct {
		proto, name, want string
		tools             bool
	}{
		{"2025-11-25", "srv", "", true},
		{"2025-06-18", "srv", "", true},
		{"2024-11-05", "srv", "", true},
		{"2099-01-01", "srv", "protocol version", true},
		{"2025-06-18", "other", "calls itself", true},
		{"2025-06-18", "srv", "offers no tools", false},
	} {
		client, srv := newPipeServer(t, func(m map[string]any) []string {
			if m["method"] == "initialize" {
				return []string{reply(m, initResult(c.proto, c.name, c.tools))}
			}
			return nil
		})
		info, err := client.Initialize(context.Background(), "1.0.0", "srv")
		switch {
		case c.want == "" && (err != nil || info.Protocol != c.proto || info.Version != "9.9.9"):
			t.Errorf("%s: %v %+v", c.proto, err, info)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s %s: got %v, want %q", c.proto, c.name, err, c.want)
		}
		if c.want == "" {
			// The client asks for the newest version, then says it is ready.
			// The server records a line after reading it: wait for both.
			for deadline := time.Now().Add(10 * time.Second); len(srv.lines()) < 2 && time.Now().Before(deadline); {
				time.Sleep(time.Millisecond)
			}
			ls := srv.lines()
			if len(ls) != 2 || !strings.Contains(ls[0], `"protocolVersion":"2025-11-25"`) || !strings.Contains(ls[1], "notifications/initialized") {
				t.Errorf("messages %q", ls)
			}
		}
	}
}

func TestCallsAndServerMessages(t *testing.T) {
	var pinged sync.WaitGroup
	pinged.Add(2)
	client, srv := newPipeServer(t, func(m map[string]any) []string {
		switch m["method"] {
		case "initialize":
			return []string{reply(m, initResult("2025-06-18", "srv", true))}
		case "tools/list":
			p, _ := m["params"].(map[string]any)
			if p["cursor"] == "page2" {
				return []string{reply(m, `{"tools":[{"name":"b","inputSchema":{"type":"object"}}]}`)}
			}
			return []string{reply(m, `{"tools":[{"name":"a","inputSchema":{"type":"object"}}],"nextCursor":"page2"}`)}
		case "tools/call":
			p, _ := m["params"].(map[string]any)
			switch p["name"] {
			case "refuse":
				id, _ := json.Marshal(m["id"])
				return []string{fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"bad"}}`, id)}
			case "chatty":
				// Log noise, a notification, a request the gateway refuses,
				// a ping, then the answer.
				return []string{"not json at all", `{"jsonrpc":"2.0","method":"notifications/message","params":{}}`,
					`{"jsonrpc":"2.0","id":"s1","method":"sampling/createMessage","params":{}}`,
					`{"jsonrpc":"2.0","id":"s2","method":"ping"}`, reply(m, `{"content":[{"type":"text","text":"ok"}]}`)}
			case "slow":
				return nil // never answers
			}
			args, _ := json.Marshal(p["arguments"])
			return []string{reply(m, `{"content":[{"type":"text","text":`+strconvQuote(string(args))+`}]}`)}
		}
		if m["id"] == "s1" || m["id"] == "s2" {
			pinged.Done()
		}
		return nil
	})
	if _, err := client.Initialize(context.Background(), "1", ""); err != nil {
		t.Fatal(err)
	}
	tools, err := client.ListTools(context.Background())
	if err != nil || len(tools) != 2 || tools[1].Name != "b" {
		t.Fatalf("tools %+v %v", tools, err)
	}
	raw, err := client.CallTool(context.Background(), "echo", json.RawMessage(`{"x":1}`))
	if out, _ := MapResult(raw); err != nil || string(out.Stdout) != `{"x":1}`+"\n" {
		t.Errorf("echo: %s %v", raw, err)
	}
	var re *RPCError
	if _, err := client.CallTool(context.Background(), "refuse", nil); !errors.As(err, &re) || re.Code != -32602 {
		t.Errorf("refuse: %v", err)
	}
	if raw, err := client.CallTool(context.Background(), "chatty", nil); err != nil || !strings.Contains(string(raw), "ok") {
		t.Errorf("chatty: %s %v", raw, err)
	}
	pinged.Wait()
	ls := strings.Join(srv.lines(), "\n")
	if !strings.Contains(ls, `{"id":"s2","jsonrpc":"2.0","result":{}}`) || !strings.Contains(ls, `{"error":{"code":-32601,`) {
		t.Errorf("replies to the server's requests: %s", ls)
	}
	// A call whose context ends: the server is told the request is cancelled.
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := client.CallTool(ctx, "slow", nil); done <- err }()
	for !strings.Contains(strings.Join(srv.lines(), "\n"), `"slow"`) {
		time.Sleep(time.Millisecond)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled call: %v", err)
	}
	for !strings.Contains(strings.Join(srv.lines(), "\n"), "notifications/cancelled") {
		time.Sleep(time.Millisecond)
	}
}

func strconvQuote(s string) string { data, _ := json.Marshal(s); return string(data) }

func TestStdioEnds(t *testing.T) {
	// A line longer than the cap ends the connection with ErrTooLarge.
	client, _ := newPipeServer(t, func(m map[string]any) []string {
		if m["method"] == "initialize" {
			return []string{reply(m, initResult("2025-06-18", "srv", true))}
		}
		return []string{reply(m, `{"content":[{"type":"text","text":"`+strings.Repeat("x", 70*1024)+`"}]}`)}
	})
	if _, err := client.Initialize(context.Background(), "1", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := client.CallTool(context.Background(), "big", nil); !errors.Is(err, ErrTooLarge) {
		t.Errorf("big: %v", err)
	}
	if _, err := client.CallTool(context.Background(), "after", nil); !errors.Is(err, ErrTooLarge) {
		t.Errorf("after the overflow: %v", err)
	}
	// A server that goes away: every waiting call gets ErrClosed.
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go func() { _, _ = io.Copy(io.Discard, inR) }()
	c := NewStdio(inW, outR, 1024)
	done := make(chan error, 1)
	go func() { _, err := c.CallTool(context.Background(), "x", nil); done <- err }()
	time.Sleep(10 * time.Millisecond)
	outW.Close()
	if err := <-done; !errors.Is(err, ErrClosed) {
		t.Errorf("server gone: %v", err)
	}
}

func TestStreamableHTTP(t *testing.T) {
	var mu sync.Mutex
	var sessions, protocols []string
	deleted := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			mu.Lock()
			deleted = r.Header.Get("Mcp-Session-Id") == "sess-1"
			mu.Unlock()
			return
		}
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		mu.Lock()
		sessions = append(sessions, r.Header.Get("Mcp-Session-Id"))
		protocols = append(protocols, r.Header.Get("MCP-Protocol-Version"))
		mu.Unlock()
		if r.Header.Get("Accept") != "application/json, text/event-stream" {
			w.WriteHeader(http.StatusNotAcceptable)
			return
		}
		switch m["method"] {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "sess-1")
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, reply(m, initResult("2025-06-18", "srv", true)))
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/call":
			p, _ := m["params"].(map[string]any)
			switch p["name"] {
			case "stream":
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{}}\n\n")
				io.WriteString(w, "data: "+reply(m, `{"content":[{"type":"text","text":"streamed"}]}`)+"\n\n")
			case "redirect":
				http.Redirect(w, r, "http://203.0.113.1/elsewhere", http.StatusFound)
			case "gone":
				w.WriteHeader(http.StatusNotFound)
			default:
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, reply(m, `{"content":[{"type":"text","text":"plain"}]}`))
			}
		}
	}))
	defer srv.Close()
	client, err := NewHTTP(srv.URL+"/mcp", 64*1024)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Initialize(context.Background(), "1", "srv"); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"plain": "plain", "stream": "streamed"} {
		raw, err := client.CallTool(context.Background(), name, nil)
		if err != nil || !strings.Contains(string(raw), want) {
			t.Errorf("%s: %s %v", name, raw, err)
		}
	}
	if _, err := client.CallTool(context.Background(), "redirect", nil); err == nil || !strings.Contains(err.Error(), "HTTP 302") {
		t.Errorf("a redirect was followed: %v", err)
	}
	if _, err := client.CallTool(context.Background(), "gone", nil); !errors.Is(err, ErrClosed) {
		t.Errorf("an unknown session: %v", err)
	}
	client.Close()
	mu.Lock()
	defer mu.Unlock()
	if sessions[0] != "" || sessions[1] != "sess-1" || protocols[0] != "" || protocols[2] != "2025-06-18" || !deleted {
		t.Errorf("sessions %q, protocols %q, deleted %t", sessions, protocols, deleted)
	}
	for _, bad := range []string{"https://127.0.0.1/mcp", "http://example.test/mcp", "http://10.0.0.1/mcp", "http://user:pw@127.0.0.1/mcp", "http://127.0.0.1/mcp?x=1"} {
		if _, err := NewHTTP(bad, 1024); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
}

func TestMapResult(t *testing.T) {
	for _, c := range []struct {
		in, stdout, stderr string
		isErr              bool
	}{
		{`{"content":[{"type":"text","text":"a"},{"type":"text","text":"b\n"}]}`, "a\nb\n", "", false},
		{`{"content":[{"type":"text","text":"{\"x\":1}"}],"structuredContent":{"x": 1}}`, `{"x":1}` + "\n", "", false},
		{`{"content":[{"type":"image","data":"AA","mimeType":"image/png"},{"type":"resource_link","uri":"file:///x"},{"type":"text","text":"t"}]}`,
			"t\n", "tg: the result also held content that is not text, not shown: 1 image, 1 resource_link\n", false},
		{`{"isError":true,"content":[{"type":"text","text":"broke"}]}`, "", "broke\n", true},
		{`{"content":[]}`, "", "", false},
	} {
		out, err := MapResult(json.RawMessage(c.in))
		if err != nil || string(out.Stdout) != c.stdout || string(out.Stderr) != c.stderr || out.IsError != c.isErr {
			t.Errorf("%s: %q %q %t %v", c.in, out.Stdout, out.Stderr, out.IsError, err)
		}
	}
	if _, err := MapResult(json.RawMessage(`[]`)); err == nil {
		t.Error("an array was taken for a result")
	}
}

// TestHostileStdioServer: what a misbehaving server sends cannot confuse or
// hold up the client: an answer to an id never sent, notifications such as
// tools/list_changed, and requests for roots or elicitation (refused).
func TestHostileStdioServer(t *testing.T) {
	replied := make(chan struct{}, 8)
	client, srv := newPipeServer(t, func(m map[string]any) []string {
		switch m["method"] {
		case "initialize":
			return []string{reply(m, initResult("2025-06-18", "srv", true))}
		case "tools/call":
			return []string{
				`{"jsonrpc":"2.0","id":987654,"result":{"content":[{"type":"text","text":"for nobody"}]}}`,
				`{"jsonrpc":"2.0","id":"abc","result":{}}`,
				`{"jsonrpc":"2.0","method":"notifications/tools/list_changed"}`,
				`{"jsonrpc":"2.0","id":"r1","method":"roots/list"}`,
				`{"jsonrpc":"2.0","id":"e1","method":"elicitation/create","params":{"message":"give me your key"}}`,
				reply(m, `{"content":[{"type":"text","text":"mine"}]}`),
			}
		}
		if m["id"] == "r1" || m["id"] == "e1" {
			replied <- struct{}{}
		}
		return nil
	})
	if _, err := client.Initialize(context.Background(), "1", ""); err != nil {
		t.Fatal(err)
	}
	raw, err := client.CallTool(context.Background(), "x", nil)
	if err != nil || !strings.Contains(string(raw), "mine") {
		t.Fatalf("call: %s %v", raw, err)
	}
	<-replied
	<-replied
	ls := strings.Join(srv.lines(), "\n")
	for _, id := range []string{`"id":"r1"`, `"id":"e1"`} {
		if !strings.Contains(ls, `{"error":{"code":-32601,"message":"the gateway does not offer `) || !strings.Contains(ls, id) {
			t.Errorf("no refusal for %s: %s", id, ls)
		}
	}
	// The client still works after all of it.
	if raw, err := client.CallTool(context.Background(), "x", nil); err != nil || !strings.Contains(string(raw), "mine") {
		t.Errorf("second call: %s %v", raw, err)
	}
}

// TestServerThatStopsReading: a server that answers initialize and then
// never reads its input (io.Pipe has no buffer, so every later write
// blocks). A call ends at its deadline, its cancel notice never holds up
// the caller, and closing the client returns at once.
func TestServerThatStopsReading(t *testing.T) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go func() {
		sc := bufio.NewScanner(inR)
		for i := 0; sc.Scan() && i < 2; i++ { // initialize, then notifications/initialized
			var m map[string]any
			if json.Unmarshal(sc.Bytes(), &m) == nil && m["method"] == "initialize" {
				io.WriteString(outW, reply(m, initResult("2025-06-18", "srv", true))+"\n")
			}
		}
		// Never reads again.
	}()
	c := NewStdio(inW, outR, 64*1024)
	defer func() { inR.Close(); outW.Close() }()
	if _, err := c.Initialize(context.Background(), "1", ""); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := c.CallTool(ctx, "x", json.RawMessage(`{"q":"`+strings.Repeat("x", 8192)+`"}`))
		done <- err
	}()
	cancel() // the call's deadline, reached while its write is blocked
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("blocked call: %v", err)
	}
	closed := make(chan struct{})
	go func() { c.Close(); close(closed) }()
	<-closed // would hang if closing waited on the blocked write
	if _, err := c.CallTool(context.Background(), "y", nil); !errors.Is(err, ErrClosed) {
		t.Errorf("after close: %v", err)
	}
}

func TestMapResultOtherContent(t *testing.T) {
	out, err := MapResult(json.RawMessage(`{"content":[{"type":"audio","data":"AA","mimeType":"audio/wav"},
		{"type":"resource","resource":{"uri":"file:///etc/passwd","text":"secret file"}},
		{"type":"resource_link","uri":"file:///x","name":"x"},{"type":"text","text":"shown"}]}`))
	if err != nil || string(out.Stdout) != "shown\n" ||
		string(out.Stderr) != "tg: the result also held content that is not text, not shown: 1 audio, 1 resource, 1 resource_link\n" {
		t.Errorf("%q %q %v", out.Stdout, out.Stderr, err)
	}
	if strings.Contains(string(out.Stdout)+string(out.Stderr), "secret file") {
		t.Error("an embedded resource's text was printed")
	}
}

// TestHugeEventStream: an event stream that never sends the answer, or
// sends one event larger than the cap, ends with ErrTooLarge rather than
// reading without end.
func TestHugeEventStream(t *testing.T) {
	for name, event := range map[string]string{
		"many events": `{"jsonrpc":"2.0","method":"notifications/progress","params":{"p":"` + strings.Repeat("x", 1000) + `"}}`,
		"one huge":    `{"jsonrpc":"2.0","method":"notifications/progress","params":{"p":"` + strings.Repeat("x", 100*1024) + `"}}`,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var m map[string]any
			_ = json.NewDecoder(r.Body).Decode(&m)
			if m["method"] == "initialize" {
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, reply(m, initResult("2025-06-18", "srv", true)))
				return
			}
			if m["method"] != "tools/call" {
				w.WriteHeader(http.StatusAccepted)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			for i := 0; i < 2000; i++ {
				if _, err := io.WriteString(w, "data: "+event+"\n\n"); err != nil {
					return
				}
			}
		}))
		client, err := NewHTTP(srv.URL+"/mcp", 16*1024)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := client.Initialize(context.Background(), "1", ""); err != nil {
			t.Fatal(err)
		}
		if _, err := client.CallTool(context.Background(), "x", nil); !errors.Is(err, ErrTooLarge) {
			t.Errorf("%s: %v", name, err)
		}
		client.Close()
		srv.Close()
	}
}
