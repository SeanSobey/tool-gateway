package fakebackend

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// A fake MCP server, run by the fake backend as "fakebk mcp" (stdio) or
// "fakebk mcp-http" (streamable HTTP on 127.0.0.1, at the port in the
// variable FAKEMCP_PORT_ENV names, else FAKE_MCP_PORT, path /mcp). It speaks
// just enough of the protocol for the gateway's client: initialize,
// notifications/initialized, tools/list and tools/call, and answers ping.
//
// Settings, from its environment:
//
//	FAKEMCP_NAME      serverInfo.name (default fake-mcp)
//	FAKEMCP_VERSION   serverInfo.version (default 1.2.3)
//	FAKEMCP_PROTOCOL  the protocol version it answers with (default: the one
//	                  asked for)
//	FAKEMCP_NO_TOOLS  when set, initialize offers no tools capability
//	FAKEMCP_LOG       a file it appends "start <pid>" to when it starts
//	FAKEMCP_FAIL_FILE when this file exists, it exits at once (status 4)
//	FAKEMCP_SSE       when set, the HTTP server answers with an event stream
//	FAKEMCP_INIT_ERROR_FROM  a variable name: initialize answers a JSON-RPC
//	                  error quoting that variable's value (a secret)
//	FAKEMCP_STOP_READING_AFTER  n: on stdio, after reading n lines it never
//	                  reads its input again (a wedged server: once the pipe
//	                  is full, the gateway's writes block); it exits only
//	                  when stopped
//
// Tools (tools/call name): every name not listed below behaves like echo, so
// any MCP pack's tools run on it.
//
//	echo        a text item holding JSON: the tool, its arguments, the
//	            environment, the working folder, the pid and how many calls
//	            this process has answered
//	structured  structured content {"tool":..,"arguments":..} and a text copy
//	sleep       waits arguments.ms milliseconds, then answers "slept"
//	crash       writes the value of FAKEMCP_SECRET_NAME's variable to standard
//	            error, then exits (status 3) without answering
//	big         a text item of arguments.bytes characters
//	fail        a result with isError true
//	rpcerror    a JSON-RPC error
//	image       an image item and a text item
//	write_file  writes a file under arguments.output_folder and answers its path
//	ping_first  sends the client a ping and answers after its reply
//	write_thing a tool that writes, for packs that list it; never called
//	            when the gateway works (it answers "wrote")

// FakeTool is the tools/list entry of one fake tool.
type FakeTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// FakeTools is the fake server's tools/list.
var FakeTools = []FakeTool{
	{Name: "echo", Description: "Echo the arguments and environment.", InputSchema: map[string]any{"type": "object", "properties": map[string]any{
		"repo": map[string]any{"type": "string"}, "label": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		"count": map[string]any{"type": "integer", "minimum": 1, "maximum": 10}, "ratio": map[string]any{"type": "number"},
		"verbose": map[string]any{"type": "boolean"}, "mode": map[string]any{"type": "string", "enum": []string{"a", "b"}},
		"filter":        map[string]any{"type": "object", "additionalProperties": map[string]any{}},
		"output_folder": map[string]any{"type": "string"}}, "required": []string{"repo"}}},
	{Name: "write_thing", Description: "Change something.", InputSchema: map[string]any{"type": "object", "properties": map[string]any{
		"repo": map[string]any{"type": "string"}}}},
}

// mcpServer is one fake server process.
type mcpServer struct {
	calls atomic.Int64
	out   func([]byte) error
	// pings are the replies to pings this server sent, by id.
	mu    sync.Mutex
	pings map[string]chan struct{}
}

type rpc struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   json.RawMessage `json:"error,omitempty"`
}

// mcpMain runs the fake server and returns its exit code.
func mcpMain(httpMode bool) int {
	if f := os.Getenv("FAKEMCP_FAIL_FILE"); f != "" {
		if _, err := os.Stat(f); err == nil {
			fmt.Fprintln(os.Stderr, "fakemcp: told to fail at start")
			return 4
		}
	}
	if f := os.Getenv("FAKEMCP_LOG"); f != "" {
		if lf, err := os.OpenFile(f, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			fmt.Fprintf(lf, "start %d\n", os.Getpid())
			lf.Close()
		}
	}
	s := &mcpServer{pings: map[string]chan struct{}{}}
	if httpMode {
		return s.serveHTTP()
	}
	var wmu sync.Mutex
	s.out = func(b []byte) error {
		wmu.Lock()
		defer wmu.Unlock()
		_, err := os.Stdout.Write(append(b, '\n'))
		return err
	}
	stopAfter, _ := strconv.Atoi(os.Getenv("FAKEMCP_STOP_READING_AFTER"))
	br := bufio.NewReaderSize(os.Stdin, 4096)
	var wg sync.WaitGroup
	for read := 0; ; read++ {
		if stopAfter > 0 && read >= stopAfter {
			for {
				time.Sleep(time.Hour) // never read again; stopped from outside
			}
		}
		line, err := br.ReadBytes('\n')
		if len(strings.TrimSpace(string(line))) > 0 {
			var m rpc
			if json.Unmarshal(line, &m) == nil {
				wg.Add(1)
				go func() {
					defer wg.Done()
					if reply := s.handle(&m); reply != nil {
						_ = s.out(reply)
					}
				}()
			}
		}
		if err != nil {
			wg.Wait()
			return 0 // standard input closed: exit, as an MCP server on stdio does
		}
	}
}

// handle answers one message; nil means no answer.
func (s *mcpServer) handle(m *rpc) []byte {
	if m.Method == "" {
		// A reply to one of our pings.
		s.mu.Lock()
		ch := s.pings[string(m.ID)]
		delete(s.pings, string(m.ID))
		s.mu.Unlock()
		if ch != nil {
			close(ch)
		}
		return nil
	}
	if len(m.ID) == 0 {
		return nil // a notification
	}
	switch m.Method {
	case "initialize":
		if name := os.Getenv("FAKEMCP_INIT_ERROR_FROM"); name != "" {
			return rpcError(m.ID, -32000, "refused: the key "+os.Getenv(name)+" is not valid")
		}
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(m.Params, &p)
		proto := os.Getenv("FAKEMCP_PROTOCOL")
		if proto == "" {
			proto = p.ProtocolVersion
		}
		caps := map[string]any{"tools": map[string]any{}}
		if os.Getenv("FAKEMCP_NO_TOOLS") != "" {
			caps = map[string]any{}
		}
		return result(m.ID, map[string]any{"protocolVersion": proto, "capabilities": caps,
			"serverInfo": map[string]string{"name": envOr("FAKEMCP_NAME", "fake-mcp"), "version": envOr("FAKEMCP_VERSION", "1.2.3")}})
	case "ping":
		return result(m.ID, map[string]any{})
	case "tools/list":
		return result(m.ID, map[string]any{"tools": FakeTools})
	case "tools/call":
		return s.call(m)
	}
	return rpcError(m.ID, -32601, "no such method")
}

func (s *mcpServer) call(m *rpc) []byte {
	n := s.calls.Add(1)
	var p struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.Unmarshal(m.Params, &p); err != nil {
		return rpcError(m.ID, -32602, "bad params")
	}
	text := func(t string) []byte {
		return result(m.ID, map[string]any{"content": []any{map[string]any{"type": "text", "text": t}}})
	}
	switch p.Name {
	case "sleep":
		ms, _ := p.Arguments["ms"].(float64)
		time.Sleep(time.Duration(ms) * time.Millisecond)
		return text("slept")
	case "crash":
		if name := os.Getenv("FAKEMCP_SECRET_NAME"); name != "" {
			fmt.Fprintf(os.Stderr, "fakemcp: about to crash; %s is %s\n", name, os.Getenv(name))
		}
		os.Exit(3)
	case "big":
		size, _ := p.Arguments["bytes"].(float64)
		return text(strings.Repeat("x", int(size)))
	case "fail":
		return result(m.ID, map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": "the tool failed"}}})
	case "rpcerror":
		return rpcError(m.ID, -32000, "the server refused")
	case "image":
		return result(m.ID, map[string]any{"content": []any{
			map[string]any{"type": "image", "data": "AAAA", "mimeType": "image/png"},
			map[string]any{"type": "text", "text": "a picture"}}})
	case "structured":
		v := map[string]any{"tool": p.Name, "arguments": p.Arguments}
		data, _ := json.Marshal(v)
		return result(m.ID, map[string]any{"structuredContent": v, "content": []any{map[string]any{"type": "text", "text": string(data)}}})
	case "write_file":
		dir, _ := p.Arguments["output_folder"].(string)
		if dir == "" {
			return result(m.ID, map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": "no output_folder"}}})
		}
		path := filepath.Join(dir, ".reports", "result.json")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return rpcError(m.ID, -32000, err.Error())
		}
		if err := os.WriteFile(path, []byte(`{"hits":[]}`), 0o600); err != nil {
			return rpcError(m.ID, -32000, err.Error())
		}
		return text(path)
	case "ping_first":
		id := fmt.Sprintf(`"ping-%d"`, n)
		ch := make(chan struct{})
		s.mu.Lock()
		s.pings[id] = ch
		s.mu.Unlock()
		if s.out != nil {
			_ = s.out([]byte(`{"jsonrpc":"2.0","id":` + id + `,"method":"ping"}`))
			select {
			case <-ch:
			case <-time.After(10 * time.Second):
				return rpcError(m.ID, -32000, "no reply to ping")
			}
		}
		return text("pong")
	case "write_thing":
		return text("wrote")
	}
	env := map[string]string{}
	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		if k != "" {
			env[k] = v
		}
	}
	dir, _ := os.Getwd()
	exe, _ := os.Executable()
	data, _ := json.Marshal(MCPEcho{Tool: p.Name, Arguments: p.Arguments, Env: env, Dir: dir, Pid: os.Getpid(), Calls: n, Exe: exe, Version: OwnVersion()})
	return text(string(data))
}

// MCPEcho is what the fake server's echo tool answers.
type MCPEcho struct {
	Tool      string            `json:"tool"`
	Arguments map[string]any    `json:"arguments"`
	Env       map[string]string `json:"env"`
	Dir       string            `json:"dir"`
	Pid       int               `json:"pid"`
	Calls     int64             `json:"calls"`
	// Exe is the server program's own path, and Version the version it
	// reports (OwnVersion), so a test can tell two store versions apart.
	Exe     string `json:"exe,omitempty"`
	Version string `json:"version,omitempty"`
}

func result(id json.RawMessage, v any) []byte {
	data, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": v})
	return data
}

func rpcError(id json.RawMessage, code int, msg string) []byte {
	data, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": msg}})
	return data
}

func envOr(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

// serveHTTP serves streamable HTTP until the process is stopped.
func (s *mcpServer) serveHTTP() int {
	portVar := envOr("FAKEMCP_PORT_ENV", "FAKE_MCP_PORT")
	port, err := strconv.Atoi(os.Getenv(portVar))
	if err != nil || port <= 0 {
		fmt.Fprintln(os.Stderr, "fakemcp: no port")
		return 2
	}
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakemcp:", err)
		return 2
	}
	const session = "fake-session-1"
	sse := os.Getenv("FAKEMCP_SSE") != ""
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodDelete:
			w.WriteHeader(http.StatusOK)
			go func() { time.Sleep(50 * time.Millisecond); os.Exit(0) }()
			return
		case http.MethodPost:
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		var m rpc
		if json.Unmarshal(body, &m) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if m.Method != "initialize" && r.Header.Get("Mcp-Session-Id") != session {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		reply := s.handle(&m)
		if reply == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		if m.Method == "initialize" {
			w.Header().Set("Mcp-Session-Id", session)
		}
		if sse {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			// A notification first, which the client must skip.
			fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/message\",\"params\":{\"level\":\"info\",\"data\":\"working\"}}\n\n")
			fmt.Fprintf(w, "event: message\ndata: %s\n\n", reply)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(reply)
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		// Exit when standard input closes, as the stdio server does, so
		// the gateway's stop is the same for both.
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}()
	_ = srv.Serve(l)
	return 0
}

// SortedEnvNames lists the names in an echoed environment (tests).
func SortedEnvNames(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for k := range env {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
