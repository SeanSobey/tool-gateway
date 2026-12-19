package core

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/agentmcp"
	"github.com/SeanSobey/tool-gateway/internal/client"
)

// Tests of tg mcp's server loop (D58) against a real core in this process,
// so the clock can be faked: a fake MCP client speaks JSON-RPC over pipes
// to agentmcp's server, whose tools call the core with one scope token.
// cmd/tg's end-to-end test runs the real tg mcp binary.

// coreAPI is agentmcp.API over the test core with one token, mapping
// refusals as internal/client does.
type coreAPI struct{ base, tok string }

func (a coreAPI) API(method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		data, _ := json.Marshal(body)
		rd = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, a.base+admin.Base+path, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+a.tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		var eb struct {
			Error struct{ Code, Message string } `json:"error"`
		}
		_ = json.Unmarshal(data, &eb)
		if resp.StatusCode == http.StatusUnauthorized {
			return &client.ScopeRefused{Message: eb.Error.Message, Status: resp.StatusCode, Code: eb.Error.Code}
		}
		return &client.APIError{Status: resp.StatusCode, Code: eb.Error.Code, Message: eb.Error.Message}
	}
	return json.Unmarshal(data, out)
}

// fakeMCP is an MCP client on pipes to a server loop.
type fakeMCP struct {
	t    *testing.T
	w    io.WriteCloser
	r    *bufio.Reader
	id   int
	seen bytes.Buffer // every line the server wrote
}

func startMCP(t *testing.T, api agentmcp.API) *fakeMCP {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	srv := agentmcp.NewServer(api, "test")
	done := make(chan struct{})
	go func() {
		_ = srv.Serve(context.Background(), inR, outW)
		outW.Close()
		close(done)
	}()
	c := &fakeMCP{t: t, w: inW, r: bufio.NewReader(outR)}
	t.Cleanup(func() {
		inW.Close()
		<-done
	})
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]string{"name": "fake", "version": "1"}})
	c.notify("notifications/initialized")
	return c
}

func (c *fakeMCP) notify(method string) {
	data, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method})
	if _, err := c.w.Write(append(data, '\n')); err != nil {
		c.t.Fatal(err)
	}
}

// call sends one request and reads its answer.
func (c *fakeMCP) call(method string, params any) map[string]json.RawMessage {
	c.t.Helper()
	c.id++
	data, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": c.id, "method": method, "params": params})
	if _, err := c.w.Write(append(data, '\n')); err != nil {
		c.t.Fatal(err)
	}
	line, err := c.r.ReadBytes('\n')
	if err != nil {
		c.t.Fatalf("%s: %v", method, err)
	}
	c.seen.Write(line)
	var m map[string]json.RawMessage
	if err := json.Unmarshal(line, &m); err != nil {
		c.t.Fatalf("%s: %s", method, line)
	}
	var id int
	if json.Unmarshal(m["id"], &id) != nil || id != c.id {
		c.t.Fatalf("%s: answer to id %s, want %d", method, m["id"], c.id)
	}
	if m["error"] != nil {
		c.t.Fatalf("%s: %s", method, m["error"])
	}
	return m
}

// tool calls a tool and returns its structured content and text.
func (c *fakeMCP) tool(name string, args any) (bool, map[string]json.RawMessage, string) {
	c.t.Helper()
	m := c.call("tools/call", map[string]any{"name": name, "arguments": args})
	var r struct {
		Content []struct {
			Type, Text string
		} `json:"content"`
		StructuredContent map[string]json.RawMessage `json:"structuredContent"`
		IsError           bool                       `json:"isError"`
	}
	if err := json.Unmarshal(m["result"], &r); err != nil || len(r.Content) != 1 {
		c.t.Fatalf("%s: %s", name, m["result"])
	}
	return r.IsError, r.StructuredContent, r.Content[0].Text
}

// toolOK calls a tool that must succeed and decodes its result into out.
func (c *fakeMCP) toolOK(name string, args, out any) string {
	c.t.Helper()
	isErr, data, text := c.tool(name, args)
	if isErr {
		c.t.Fatalf("%s %v: %s", name, args, text)
	}
	raw, _ := json.Marshal(data)
	if err := json.Unmarshal(raw, out); err != nil {
		c.t.Fatalf("%s: %v", name, err)
	}
	return text
}

// toolErr calls a tool that must fail and returns its error code.
func (c *fakeMCP) toolErr(name string, args any) string {
	c.t.Helper()
	isErr, data, text := c.tool(name, args)
	if !isErr {
		c.t.Fatalf("%s %v succeeded: %s", name, args, text)
	}
	var e struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(data["error"], &e)
	return e.Code
}

// agentTools is the fixed tool list, in order.
var agentTools = []string{"whoami", "catalog_search", "catalog_describe", "simulate", "history", "policy_show", "whitelist_show", "scope_show"}

func TestAgentMCPToolsUnderAScope(t *testing.T) {
	t.Parallel()
	f := newScopeFamily(t)
	e := f.e
	c := startMCP(t, coreAPI{e.base, f.child.Token})

	// tools/list: the fixed list, the same every time, and small.
	first := c.call("tools/list", map[string]any{})
	second := c.call("tools/list", nil)
	if string(first["result"]) != string(second["result"]) {
		t.Error("tools/list changed between calls")
	}
	var list struct {
		Tools []struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			InputSchema json.RawMessage `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(first["result"], &list); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tl := range list.Tools {
		names = append(names, tl.Name)
		if len(tl.Description) > 160 || !strings.Contains(string(tl.InputSchema), `"additionalProperties":false`) {
			t.Errorf("tool %s: description of %d characters, schema %s", tl.Name, len(tl.Description), tl.InputSchema)
		}
	}
	if !same(names, agentTools) {
		t.Errorf("tools %v, want %v", names, agentTools)
	}
	if n := len(first["result"]); n > 6000 {
		t.Errorf("tools/list is %d bytes", n)
	}

	var who admin.CallerView
	if text := c.toolOK("whoami", map[string]any{}, &who); who.Scope == nil || who.Scope.ID != f.child.Scope.ID ||
		!strings.HasPrefix(text, "scope "+f.child.Scope.ID+", 1 calls left") {
		t.Errorf("whoami: %+v %q", who, text)
	}
	var p idPage
	c.toolOK("catalog_search", map[string]any{}, &p)
	if got := p.ids("path"); !same(got, []string{"echo"}) {
		t.Errorf("catalog_search: %v", got)
	}
	parent := startMCP(t, coreAPI{e.base, f.parent.Token})
	p = idPage{}
	parent.toolOK("catalog_search", map[string]any{"limit": 50}, &p)
	if got := p.ids("path"); !same(got, sorted("echo", "show")) {
		t.Errorf("the parent's catalog_search: %v", got)
	}
	var d admin.CommandDetail
	c.toolOK("catalog_describe", map[string]any{"pack": "fake", "command": "echo"}, &d)
	if d.Path != "echo" || d.Target == nil || d.Help != "" {
		t.Errorf("catalog_describe: %+v", d)
	}
	if code := c.toolErr("catalog_describe", map[string]any{"pack": "fake", "command": "show"}); code != "command_not_allowed" {
		t.Errorf("describing a command the child may not run: %s", code)
	}

	// simulate equals the core's simulator for the same scope.
	for _, args := range [][]string{{"fake", "echo", "-R", "g/p"}, {"fake", "echo", "-R", "g/x"}, {"fake", "show", "1", "-R", "g/p"}, {"fake", "nope"}} {
		var sim admin.SimulateResult
		c.toolOK("simulate", map[string]any{"args": args}, &sim)
		core := e.simulate(alex, e.tenant, admin.SimulateInput{Args: args, Scope: f.child.Scope.ID})
		got := []string{sim.Decision, sim.DecisionSource, sim.DecisionReason, deref(sim.RuleID), deref(sim.Target), deref(sim.ScopeID)}
		want := []string{core.Decision, core.DecisionSource, core.DecisionReason, deref(core.RuleID), deref(core.Target), deref(core.ScopeID)}
		if !same(got, want) || sim.WouldRun != core.WouldRun || sim.ExitCode != core.ExitCode {
			t.Errorf("%q:\n mcp  %q\n core %q", args, got, want)
		}
	}
	// MCP simulate sends no hints: a command that would take its target
	// from the git remote is refused, and the answer says to name it.
	var noTarget struct {
		Decision       string   `json:"decision"`
		DecisionReason string   `json:"decision_reason"`
		Messages       []string `json:"messages"`
	}
	text := c.toolOK("simulate", map[string]any{"args": []string{"fake", "echo"}}, &noTarget)
	if noTarget.Decision != "refused" || noTarget.DecisionReason != "refused: target_missing" ||
		!strings.Contains(strings.Join(noTarget.Messages, "\n"), agentmcp.NoHints) || !strings.Contains(text, "sends no hints") {
		t.Errorf("simulate without a target: %+v %q", noTarget, text)
	}
	if s := e.scopeRow(e.tenant, f.child.Scope.ID); s.CallsUsed != 1 {
		t.Errorf("simulate spent calls: %d used", s.CallsUsed)
	}

	// history: the child's own run only; fields select what comes back.
	p = idPage{}
	c.toolOK("history", map[string]any{}, &p)
	if got := p.ids(""); !same(got, []string{f.runs["child"]}) {
		t.Errorf("history: %v", got)
	}
	var raw struct {
		Items []map[string]json.RawMessage `json:"items"`
	}
	c.toolOK("history", map[string]any{"fields": []string{"decision"}}, &raw)
	if len(raw.Items) != 1 || len(raw.Items[0]) != 2 || raw.Items[0]["decision"] == nil {
		t.Errorf("history with fields: %v", raw.Items)
	}
	sister := startMCP(t, coreAPI{e.base, f.sister.Token})
	p = idPage{}
	sister.toolOK("history", map[string]any{"limit": 50}, &p)
	if got := p.ids(""); !same(got, []string{f.runs["sister"]}) {
		t.Errorf("the sister's history: %v", got)
	}

	var pol struct {
		Layers []map[string]json.RawMessage `json:"layers"`
		Hidden []string                     `json:"hidden"`
	}
	c.toolOK("policy_show", map[string]any{"pack": "fake"}, &pol)
	if len(pol.Layers) != 1 || pol.Layers[0]["rules"] == nil || pol.Layers[0]["whitelist"] != nil || !same(pol.Hidden, []string{"platform"}) {
		t.Errorf("policy_show: %+v", pol)
	}
	var wl admin.CallerPolicyView
	c.toolOK("whitelist_show", map[string]any{}, &wl)
	if len(wl.Layers) != 1 || len(wl.Layers[0].Whitelist) != 1 || wl.Layers[0].Whitelist[0].Pattern != "g/*" || len(wl.Layers[0].Rules) != 0 || len(wl.Scopes) != 1 || wl.Scopes[0].ScopeID != f.child.Scope.ID {
		t.Errorf("whitelist_show: %+v", wl)
	}
	p = idPage{}
	c.toolOK("scope_show", map[string]any{}, &p)
	if got := p.ids(""); !same(got, []string{f.child.Scope.ID}) {
		t.Errorf("scope_show: %v", got)
	}

	// Strict arguments: unknown properties, wrong types, a token as a
	// parameter.
	for name, args := range map[string]any{
		"whoami":           map[string]any{"token": f.child.Token},
		"catalog_search":   map[string]any{"q": "echo"},
		"catalog_describe": map[string]any{"pack": "fake"},
		"simulate":         map[string]any{"args": "fake echo"},
		"history":          map[string]any{"limit": 500},
		"policy_show":      map[string]any{"pack": 7},
		"scope_show":       map[string]any{"scope": f.parent.Scope.ID},
	} {
		if code := c.toolErr(name, args); code != "invalid_arguments" {
			t.Errorf("%s %v: %s", name, args, code)
		}
	}
	for _, args := range []map[string]any{{"pack": "fake", "command": "../echo"}, {"pack": "fake", "command": "echo "},
		{"pack": "Fake", "command": "echo"}, {"pack": "fake", "command": "echo", "environment": 3}} {
		if code := c.toolErr("catalog_describe", args); code != "invalid_arguments" {
			t.Errorf("catalog_describe %v: %s", args, code)
		}
	}
	// The token is in no answer and no log line.
	all := c.seen.String() + parent.seen.String() + sister.seen.String() + e.logs.String()
	for _, tok := range []string{f.child.Token, f.parent.Token, f.sister.Token} {
		if strings.Contains(all, tok) || strings.Contains(all, tok[len(tok)-64:]) {
			t.Error("a scope token appears in a tool result or the core log")
		}
	}
}

// TestAgentMCPScopeEndsMidSession: once the scope expires, or its parent
// is revoked, every tool answers with the tool error scope_unusable, and
// the server keeps running.
func TestAgentMCPScopeEndsMidSession(t *testing.T) {
	t.Parallel()
	f := newScopeFamily(t)
	e := f.e
	fc := e.clock()
	short := e.newScope(f.sess, e.tenant, scopeBody([]string{"fake echo"}, nil, "ttl_seconds", 600))
	c := startMCP(t, coreAPI{e.base, short.Token})
	var who admin.CallerView
	c.toolOK("whoami", map[string]any{}, &who)
	fc.add(11 * time.Minute)
	for _, name := range agentTools {
		args := map[string]any{}
		switch name {
		case "catalog_describe":
			args = map[string]any{"pack": "fake", "command": "echo"}
		case "simulate":
			args = map[string]any{"args": []string{"fake", "echo", "-R", "a/b"}}
		}
		if code := c.toolErr(name, args); code != "scope_unusable" {
			t.Errorf("%s after expiry: %s", name, code)
		}
	}
	child := startMCP(t, coreAPI{e.base, f.child.Token})
	child.toolOK("whoami", map[string]any{}, &who)
	e.apiOK(alex, 200, "POST", "/tenants/"+e.tenant+"/scopes/"+f.parent.Scope.ID+"/revoke", map[string]any{})
	if code := child.toolErr("whoami", map[string]any{}); code != "scope_unusable" {
		t.Errorf("after the parent was revoked: %s", code)
	}
	c.call("ping", map[string]any{}) // still serving
}
