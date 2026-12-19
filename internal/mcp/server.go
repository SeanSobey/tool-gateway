package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sync"
)

// The server side (D58): tg mcp serves the gateway's own read-only tools to
// an agent's MCP client over stdio. It shares the client's framing (one
// JSON-RPC message per line, read by readLines with a size cap), its
// message and error types and its list of protocol versions, and treats a
// hostile client the way the client treats a hostile server:
//
//   - a line longer than the cap ends the session (ErrTooLarge), since the
//     rest of the stream can no longer be trusted;
//   - a line that is not JSON gets a parse error, a batch or a message that
//     is not JSON-RPC 2.0 an invalid-request error, both with a null id;
//   - responses (the server never sends a request, so every id is unknown)
//     and notifications are ignored;
//   - a method it does not offer gets "method not found", and every method
//     but initialize and ping is refused until initialize has been
//     answered;
//   - tools/call checks its arguments against the tool's input schema
//     before the tool runs: unknown properties, repeated properties, wrong
//     types and values out of bounds are refused (schema.go).
//
// Requests are handled one at a time, in the order they arrive.

// JSON-RPC error codes the server answers with.
const (
	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeInternal       = -32603
)

// ToolError is a tool's failure, returned to the agent as a tool result
// with isError set: Code is one of the gateway's stable codes (the admin
// API's, or invalid_arguments, result_too_large, unavailable, internal).
type ToolError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *ToolError) Error() string { return e.Code + ": " + e.Message }

// ToolResult is what a tool returns: Data, a JSON object, as the result's
// structured content, and Summary, a short line the gateway writes from
// counts, ids and fixed words only (never text from packs, policies or
// history), or Err.
type ToolResult struct {
	Summary string
	Data    any
	Err     *ToolError
}

// ServerTool is one tool the server offers. Call gets the arguments after
// they passed Schema, as one JSON object.
type ServerTool struct {
	Name        string
	Description string
	Schema      *Schema
	Call        func(ctx context.Context, args json.RawMessage) ToolResult
}

// Server is a stdio MCP server with a fixed list of tools.
type Server struct {
	Name, Version string
	Tools         []ServerTool
	// MaxMessage caps a message read from the client, in bytes.
	MaxMessage int
	// MaxResult caps a tool's structured content, in bytes; a larger
	// result becomes the tool error result_too_large.
	MaxResult int

	wmu         sync.Mutex
	w           io.Writer
	werr        error
	initialized bool
	protocol    string
}

// Serve reads requests from r and writes answers to w until r ends
// (ErrClosed), a line is too long (ErrTooLarge) or ctx ends.
func (s *Server) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	s.w = w
	done := make(chan error, 1)
	go func() { done <- readLines(r, s.MaxMessage, func(line []byte) { s.handle(ctx, line) }) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Protocol is the protocol version initialize agreed, "" before it.
func (s *Server) Protocol() string { return s.protocol }

func (s *Server) write(v any) {
	data, err := json.Marshal(v)
	if err != nil {
		data, _ = json.Marshal(map[string]any{"jsonrpc": "2.0", "id": nil,
			"error": map[string]any{"code": codeInternal, "message": "the answer could not be encoded"}})
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	if s.werr != nil {
		return
	}
	_, s.werr = s.w.Write(append(data, '\n'))
}

func (s *Server) reply(id json.RawMessage, result any) {
	s.write(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func (s *Server) fail(id json.RawMessage, code int, msg string) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	s.write(map[string]any{"jsonrpc": "2.0", "id": id, "error": RPCError{Code: code, Message: msg}})
}

// validID accepts a JSON-RPC request id: a string or an integer.
func validID(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return false
	}
	if raw[0] == '"' {
		var s string
		return json.Unmarshal(raw, &s) == nil
	}
	_, ok := idOf(raw)
	return ok
}

func (s *Server) handle(ctx context.Context, line []byte) {
	if len(line) == 0 {
		return
	}
	if line[0] == '[' {
		s.fail(nil, codeInvalidRequest, "batches are not accepted")
		return
	}
	if !json.Valid(line) {
		s.fail(nil, codeParseError, "the message is not JSON")
		return
	}
	var m message
	if err := json.Unmarshal(line, &m); err != nil {
		// Valid JSON that is not an object ("x", 1, null).
		s.fail(nil, codeInvalidRequest, "a message must be a JSON object")
		return
	}
	if m.JSONRPC != "2.0" {
		s.fail(nil, codeInvalidRequest, "not a JSON-RPC 2.0 message")
		return
	}
	if m.Method == "" {
		return // a response: the server sends no requests, so its id is unknown
	}
	if len(m.ID) == 0 {
		return // a notification (initialized, cancelled): nothing to answer
	}
	if !validID(m.ID) {
		s.fail(nil, codeInvalidRequest, "the id must be a string or an integer")
		return
	}
	switch {
	case m.Method == "ping":
		s.reply(m.ID, map[string]any{})
		return
	case m.Method == "initialize":
		s.initialize(m.ID, m.Params)
		return
	case !s.initialized:
		s.fail(m.ID, codeInvalidRequest, "the session is not initialized")
		return
	}
	switch m.Method {
	case "tools/list":
		s.listTools(m.ID, m.Params)
	case "tools/call":
		s.callTool(ctx, m.ID, m.Params)
	default:
		s.fail(m.ID, codeMethodNotFound, "the gateway does not offer "+printable(m.Method))
	}
}

// initialize agrees a protocol version the way the client asks for one: the
// client's own when the server speaks it, otherwise the newest the server
// speaks, which the client may refuse.
func (s *Server) initialize(id, params json.RawMessage) {
	if s.initialized {
		s.fail(id, codeInvalidRequest, "the session is already initialized")
		return
	}
	var p struct {
		ProtocolVersion json.RawMessage `json:"protocolVersion"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		s.fail(id, codeInvalidParams, "initialize takes an object with protocolVersion")
		return
	}
	var asked string
	if err := json.Unmarshal(p.ProtocolVersion, &asked); err != nil {
		s.fail(id, codeInvalidParams, "protocolVersion must be a string")
		return
	}
	s.protocol = Protocols[0]
	if contains(Protocols, asked) {
		s.protocol = asked
	}
	s.initialized = true
	s.reply(id, map[string]any{
		"protocolVersion": s.protocol,
		"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
		"serverInfo":      map[string]string{"name": s.Name, "version": s.Version},
	})
}

// toolDef is a tool as tools/list shows it.
type toolDef struct {
	Name        string  `json:"name"`
	Description string  `json:"description"`
	InputSchema *Schema `json:"inputSchema"`
}

// ToolList is what tools/list answers: the fixed list, in order.
func (s *Server) ToolList() []toolDef {
	out := make([]toolDef, 0, len(s.Tools))
	for _, t := range s.Tools {
		out = append(out, toolDef{Name: t.Name, Description: t.Description, InputSchema: t.Schema})
	}
	return out
}

func (s *Server) listTools(id, params json.RawMessage) {
	var p struct {
		Cursor *string `json:"cursor"`
	}
	if len(bytes.TrimSpace(params)) > 0 && string(bytes.TrimSpace(params)) != "null" {
		if err := json.Unmarshal(params, &p); err != nil {
			s.fail(id, codeInvalidParams, "tools/list takes an object")
			return
		}
	}
	if p.Cursor != nil {
		s.fail(id, codeInvalidParams, "the tool list has one page; there is no cursor")
		return
	}
	s.reply(id, map[string]any{"tools": s.ToolList()})
}

func (s *Server) callTool(ctx context.Context, id, params json.RawMessage) {
	var p struct {
		Name      json.RawMessage `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		s.fail(id, codeInvalidParams, "tools/call takes an object with name and arguments")
		return
	}
	var name string
	if err := json.Unmarshal(p.Name, &name); err != nil {
		s.fail(id, codeInvalidParams, "name must be a string")
		return
	}
	var tool *ServerTool
	for i := range s.Tools {
		if s.Tools[i].Name == name {
			tool = &s.Tools[i]
		}
	}
	if tool == nil {
		s.fail(id, codeInvalidParams, "unknown tool "+printable(name))
		return
	}
	args := bytes.TrimSpace(p.Arguments)
	if len(args) == 0 {
		args = []byte("{}")
	}
	var res ToolResult
	if err := tool.Schema.Validate(args); err != nil {
		res = ToolResult{Err: &ToolError{Code: "invalid_arguments", Message: err.Error()}}
	} else {
		res = s.run(ctx, tool, args)
	}
	s.reply(id, s.render(res))
}

// run calls a tool; a panic is a tool error, never a crash.
func (s *Server) run(ctx context.Context, tool *ServerTool, args json.RawMessage) (res ToolResult) {
	defer func() {
		if r := recover(); r != nil {
			res = ToolResult{Err: &ToolError{Code: "internal", Message: "the tool failed"}}
		}
	}()
	return tool.Call(ctx, args)
}

// render builds a CallToolResult. Data is the structured content; the text
// item holds the summary and, for clients that do not read structured
// content, the same JSON, as the specification recommends.
func (s *Server) render(res ToolResult) map[string]any {
	if res.Err == nil {
		data, err := json.Marshal(res.Data)
		switch {
		case err != nil || len(data) == 0 || data[0] != '{':
			res = ToolResult{Err: &ToolError{Code: "internal", Message: "the tool's result is not a JSON object"}}
		case s.MaxResult > 0 && len(data) > s.MaxResult:
			res = ToolResult{Err: &ToolError{Code: "result_too_large", Message: fmt.Sprintf(
				"the result is %d bytes, above the limit of %d; ask for fewer items (limit) or narrow the request", len(data), s.MaxResult)}}
		default:
			return map[string]any{
				"content":           []map[string]string{{"type": "text", "text": res.Summary + "\n" + string(data)}},
				"structuredContent": json.RawMessage(data),
				"isError":           false,
			}
		}
	}
	body := map[string]*ToolError{"error": res.Err}
	data, _ := json.Marshal(body)
	return map[string]any{
		"content":           []map[string]string{{"type": "text", "text": "error " + res.Err.Code + ": " + res.Err.Message + "\n" + string(data)}},
		"structuredContent": json.RawMessage(data),
		"isError":           true,
	}
}
