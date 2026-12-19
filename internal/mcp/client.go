// Package mcp is the gateway's small client for MCP servers used as backends:
// JSON-RPC 2.0 over stdio or streamable HTTP, with the three calls the
// gateway makes (initialize, tools/list, tools/call), protocol version
// negotiation, a size cap on every message and a deadline on every call.
//
// It is written for the gateway, not as a general MCP library: it answers a
// server's ping, refuses every other request a server sends (sampling,
// elicitation, roots), and ignores notifications. Legacy HTTP with SSE is not
// supported. No MCP SDK is used.
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
)

// Protocol versions this client speaks, newest first. It asks for the first;
// a server may answer with any of them.
var Protocols = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

// httpProtocols are the versions that define streamable HTTP; 2024-11-05
// defined HTTP with SSE, which is not supported.
var httpProtocols = []string{"2025-11-25", "2025-06-18", "2025-03-26"}

// ErrClosed means the connection to the server ended: the server exited or
// closed its output, or the client was closed. A call that was waiting gets
// it.
var ErrClosed = errors.New("the server connection ended")

// ErrTooLarge means the server sent a message larger than the client's cap.
// The connection is no longer usable: the caller stops the server.
var ErrTooLarge = errors.New("the server sent a message larger than the limit")

// RPCError is a JSON-RPC error the server answered with.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string { return fmt.Sprintf("JSON-RPC error %d: %s", e.Code, e.Message) }

// message is any JSON-RPC message, as read.
type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// transport carries messages to and from a server.
type transport interface {
	// roundTrip sends a request and returns the response whose id is id.
	// A server request or notification that arrives meanwhile is passed to
	// onOther. It returns ErrClosed when the server goes away first.
	roundTrip(ctx context.Context, id int64, req []byte, onOther func(*message)) (*message, error)
	// notify sends a notification, or a response to a server's request.
	notify(ctx context.Context, msg []byte) error
	// setSession records what initialize negotiated (streamable HTTP sends
	// both on every later request).
	setSession(protocol string)
	close() error
}

// ServerInfo is what a server said about itself in initialize.
type ServerInfo struct {
	Name     string `json:"name"`
	Version  string `json:"version"`
	Protocol string `json:"-"`
}

// Client is one connection to one server.
type Client struct {
	t      transport
	nextID atomic.Int64
	info   ServerInfo
	once   sync.Once
	http   bool
}

// Initialize performs the handshake: it asks for the newest protocol
// version, accepts any version in Protocols (for HTTP, one that defines
// streamable HTTP), checks that the server offers tools and, when
// wantName is not empty, that the server reports that name; then it sends
// notifications/initialized. Any problem is an error and the caller stops
// the server.
func (c *Client) Initialize(ctx context.Context, clientVersion, wantName string) (*ServerInfo, error) {
	params := map[string]any{
		"protocolVersion": Protocols[0],
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]string{"name": "tg", "version": clientVersion},
	}
	raw, err := c.call(ctx, "initialize", params)
	if err != nil {
		return nil, fmt.Errorf("initialize: %w", err)
	}
	var res struct {
		ProtocolVersion string                     `json:"protocolVersion"`
		Capabilities    map[string]json.RawMessage `json:"capabilities"`
		ServerInfo      ServerInfo                 `json:"serverInfo"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, fmt.Errorf("initialize: the answer is not an initialize result: %v", err)
	}
	allowed := Protocols
	if c.http {
		allowed = httpProtocols
	}
	if !contains(allowed, res.ProtocolVersion) {
		return nil, fmt.Errorf("initialize: the server speaks protocol version %q, which the gateway does not (it speaks %s)",
			printable(res.ProtocolVersion), strings.Join(allowed, ", "))
	}
	if _, ok := res.Capabilities["tools"]; !ok {
		return nil, errors.New("initialize: the server offers no tools")
	}
	if wantName != "" && res.ServerInfo.Name != wantName {
		return nil, fmt.Errorf("initialize: the server calls itself %q, not %q as the pack says", printable(res.ServerInfo.Name), wantName)
	}
	c.t.setSession(res.ProtocolVersion)
	note, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	if err := c.t.notify(ctx, note); err != nil {
		return nil, fmt.Errorf("notifications/initialized: %w", err)
	}
	c.info = res.ServerInfo
	c.info.Protocol = res.ProtocolVersion
	return &c.info, nil
}

// Info is what the server said in initialize.
func (c *Client) Info() ServerInfo { return c.info }

// Tool is one entry of a tools/list result, as the gateway reads it.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema"`
	Annotations json.RawMessage `json:"annotations,omitempty"`
}

// ListTools returns the server's tools, following pagination cursors.
func (c *Client) ListTools(ctx context.Context) ([]Tool, error) {
	var out []Tool
	cursor := ""
	for page := 0; page < 100; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := c.call(ctx, "tools/list", params)
		if err != nil {
			return nil, err
		}
		var res struct {
			Tools      []Tool `json:"tools"`
			NextCursor string `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &res); err != nil {
			return nil, fmt.Errorf("tools/list: %v", err)
		}
		out = append(out, res.Tools...)
		if res.NextCursor == "" {
			return out, nil
		}
		cursor = res.NextCursor
	}
	return nil, errors.New("tools/list: more than 100 pages")
}

// CallTool calls one tool with an arguments object and returns the raw
// result. A JSON-RPC error is an *RPCError. When ctx ends first, the
// server is told the request is cancelled and ctx's error is returned.
func (c *Client) CallTool(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	return c.call(ctx, "tools/call", map[string]any{"name": name, "arguments": args})
}

// Close ends the connection. The server process itself is the caller's
// to stop.
func (c *Client) Close() error {
	var err error
	c.once.Do(func() { err = c.t.close() })
	return err
}

// call sends one request and waits for its response.
func (c *Client) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := c.nextID.Add(1)
	req, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	if err != nil {
		return nil, err
	}
	resp, err := c.t.roundTrip(ctx, id, req, c.other(ctx))
	if err != nil {
		if ctx.Err() != nil && !errors.Is(err, ErrClosed) && !errors.Is(err, ErrTooLarge) {
			// Tell the server; its answer, if it comes, is dropped.
			note, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "notifications/cancelled",
				"params": map[string]any{"requestId": id, "reason": "the gateway's caller stopped waiting"}})
			// Sent in the background: a server that has stopped reading
			// must not hold up the caller who already gave up.
			go func() {
				nctx, cancel := context.WithTimeout(context.Background(), notifyTimeout)
				defer cancel()
				_ = c.t.notify(nctx, note)
			}()
			return nil, ctx.Err()
		}
		return nil, err
	}
	if resp.Error != nil {
		return nil, resp.Error
	}
	if len(resp.Result) == 0 {
		return nil, errors.New("the server's answer has neither a result nor an error")
	}
	return resp.Result, nil
}

// other answers what a server sends between requests: a ping gets an empty
// result, any other request "method not found", and notifications nothing.
func (c *Client) other(ctx context.Context) func(*message) {
	return func(m *message) {
		if len(m.ID) == 0 || m.Method == "" {
			return // a notification, or a response nobody waits for
		}
		var reply any
		if m.Method == "ping" {
			reply = map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{}}
		} else {
			reply = map[string]any{"jsonrpc": "2.0", "id": m.ID, "error": map[string]any{"code": -32601, "message": "the gateway does not offer " + printable(m.Method)}}
		}
		data, _ := json.Marshal(reply)
		nctx, cancel := context.WithTimeout(context.Background(), notifyTimeout)
		_ = c.t.notify(nctx, data)
		cancel()
	}
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// printable cuts a server's text for a message and drops control
// characters.
func printable(s string) string {
	if len(s) > 80 {
		s = s[:80] + "..."
	}
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
}

// idOf reads a response id as the integer the client sent.
func idOf(raw json.RawMessage) (int64, bool) {
	var n int64
	if err := json.Unmarshal(raw, &n); err != nil {
		return 0, false
	}
	return n, true
}
