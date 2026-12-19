package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// End-to-end tests of D58 through real tg processes: the caller's read
// commands under a scope token, and tg mcp spoken to over stdio by a fake
// MCP client. Expiry needs a faked clock, which a real core does not take:
// it is tested in internal/core (TestAgentMCPScopeEndsMidSession,
// TestCallerReadsRefuseAnUnusableScope); here a scope ends by revocation.

// scopeFixture is a parent scope and its child, made through tg scope
// create, each having run one command.
type scopeFixture struct {
	e                   *e2e
	parentEnv           []string
	parentTok, parentID string
	childTok, childID   string
	outputs             bytes.Buffer // everything the read commands printed
}

func newScopeFixture(t *testing.T) *scopeFixture {
	e := newE2E(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	f := &scopeFixture{e: e, parentEnv: e.extra}
	out, _ := e.mustTG(0, "scope", "create", "--allow", "fake echo", "--allow", "fake show", "--target", "fake repository g/*", "--max-calls", "5")
	f.parentTok, f.parentID = scopeTokenRe.FindStringSubmatch(out)[1], scopeIDRe.FindStringSubmatch(out)[1]
	f.as(f.parentTok)
	out, _ = e.mustTG(0, "scope", "create", "--allow", "fake echo", "--target", "fake repository g/p", "--max-calls", "2")
	f.childTok, f.childID = scopeTokenRe.FindStringSubmatch(out)[1], scopeIDRe.FindStringSubmatch(out)[1]
	e.mustTG(0, "fake", "echo", "--repo", "g/x")
	f.as(f.childTok)
	e.mustTG(0, "fake", "echo", "--repo", "g/p")
	return f
}

// as sets TG_SCOPE for the next commands; "" unsets it.
func (f *scopeFixture) as(tok string) {
	f.e.extra = append([]string{}, f.parentEnv...)
	if tok != "" {
		f.e.extra = append(f.e.extra, wire.EnvScope+"="+tok)
	}
}

// read runs a read command and keeps what it printed.
func (f *scopeFixture) read(want int, args ...string) string {
	f.e.t.Helper()
	out, errOut := f.e.mustTG(want, args...)
	f.outputs.WriteString(out + errOut)
	return out
}

// field reads one string field of each JSON line.
func field(t *testing.T, out, name string) []string {
	t.Helper()
	var vals []string
	for _, item := range jsonLines(t, out) {
		v, _ := item[name].(string)
		vals = append(vals, v)
	}
	sort.Strings(vals)
	return vals
}

// noTokens checks that no scope token was printed or written to the core
// log or the database.
func (f *scopeFixture) noTokens(extra string) {
	f.e.t.Helper()
	raw, _ := os.ReadFile(filepath.Join(f.e.home, state.DBFile))
	wal, _ := os.ReadFile(filepath.Join(f.e.home, state.DBFile+"-wal"))
	all := f.outputs.String() + extra + f.e.coreLog() + string(raw) + string(wal)
	for _, tok := range []string{f.parentTok, f.childTok} {
		if strings.Contains(all, tok) || strings.Contains(all, tok[len(tok)-64:]) {
			f.e.t.Error("a scope token was printed, logged or stored")
		}
	}
}

func TestE2EReadCommandsUnderAScope(t *testing.T) {
	t.Parallel()
	f := newScopeFixture(t)
	e := f.e

	// Without TG_SCOPE the same commands answer for the session: every
	// read the tenant enabled, and every execution and scope of the person.
	f.as("")
	if out := f.read(0, "whoami"); !strings.Contains(out, "scope:       -") {
		t.Errorf("whoami as the session:\n%s", out)
	}
	if got := field(t, f.read(0, "catalog", "search", "--output", "json"), "path"); strings.Join(got, ",") != "echo,flood,show,sleep,spawn" {
		t.Errorf("the session's catalog: %v", got)
	}
	if got := field(t, f.read(0, "history", "--output", "json"), "scope_id"); strings.Join(got, ",") != strings.Join(sortedStrings(f.parentID, f.childID), ",") {
		t.Errorf("the session's history: %v", got)
	}
	if got := field(t, f.read(0, "scope", "show", "--output", "json"), "id"); len(got) != 2 {
		t.Errorf("the session's scopes: %v", got)
	}

	f.as(f.childTok)
	var who struct {
		Scope *struct {
			ID string `json:"id"`
		} `json:"scope"`
		ScopeChain []string `json:"scope_chain"`
	}
	if err := json.Unmarshal([]byte(f.read(0, "whoami", "--output", "json")), &who); err != nil || who.Scope == nil || who.Scope.ID != f.childID ||
		len(who.ScopeChain) != 1 || who.ScopeChain[0] != f.parentID {
		t.Errorf("whoami: %+v %v", who, err)
	}
	if out := f.read(0, "whoami"); !strings.Contains(out, "calls left:  1 of 2") || !strings.Contains(out, f.childID) {
		t.Errorf("whoami text:\n%s", out)
	}

	// The child sees less than its parent.
	if got := field(t, f.read(0, "catalog", "search", "--output", "json"), "path"); strings.Join(got, ",") != "echo" {
		t.Errorf("the child's catalog: %v", got)
	}
	if out := f.read(0, "catalog", "describe", "fake", "echo"); !strings.Contains(out, "Usage: tg fake echo") || !strings.Contains(out, "Limits:") {
		t.Errorf("describe:\n%s", out)
	}
	f.read(wire.ExitDenied, "catalog", "describe", "fake", "show")
	f.as(f.parentTok)
	if got := field(t, f.read(0, "catalog", "search", "--output", "json"), "path"); strings.Join(got, ",") != "echo,show" {
		t.Errorf("the parent's catalog: %v", got)
	}
	if out := f.read(0, "catalog", "search", "sho"); !strings.Contains(out, "fake show") || strings.Contains(out, "fake echo") {
		t.Errorf("search text:\n%s", out)
	}

	// History: the parent sees its run and its child's; the child only its
	// own.
	parentHist := field(t, f.read(0, "history", "--output", "json"), "scope_id")
	f.as(f.childTok)
	childHist := field(t, f.read(0, "history", "--output", "json"), "scope_id")
	if strings.Join(parentHist, ",") != strings.Join(sortedStrings(f.parentID, f.childID), ",") || strings.Join(childHist, ",") != f.childID {
		t.Errorf("history: parent %v, child %v", parentHist, childHist)
	}

	// Simulate agrees with the admin simulator for the same scope, and
	// spends nothing.
	sim := f.read(0, "simulate", "--output", "json", "fake", "echo", "--repo", "g/p")
	f.as("")
	adm, _ := e.mustTG(0, "admin", "policy", "test", "--json", "--scope", f.childID, "fake", "echo", "--repo", "g/p")
	pick := func(s string) string {
		var r map[string]any
		if err := json.Unmarshal([]byte(s), &r); err != nil {
			t.Fatalf("%v: %s", err, s)
		}
		return strings.Join([]string{r["decision"].(string), r["decision_source"].(string), r["decision_reason"].(string)}, "|")
	}
	if pick(sim) != pick(adm) || !strings.HasPrefix(pick(sim), "allow|") {
		t.Errorf("tg simulate %q, tg admin policy test %q", pick(sim), pick(adm))
	}
	f.as(f.childTok)
	if out := f.read(0, "whoami"); !strings.Contains(out, "calls left:  1 of 2") {
		t.Errorf("simulate spent a call:\n%s", out)
	}

	// Policy and whitelist: what applies to the child only.
	if out := f.read(0, "whitelist", "show"); !strings.Contains(out, "g/*") || strings.Contains(out, "a/b") || !strings.Contains(out, "scope "+f.childID) || strings.Contains(out, "scope "+f.parentID) {
		t.Errorf("whitelist show:\n%s", out)
	}
	if out := f.read(0, "policy", "show", "--output", "json"); !strings.Contains(out, `"rules"`) || strings.Contains(out, `"whitelist"`) {
		t.Errorf("policy show:\n%s", out)
	}

	// Scopes: the child sees itself; the parent itself and the child.
	if got := field(t, f.read(0, "scope", "show", "--output", "json"), "id"); strings.Join(got, ",") != f.childID {
		t.Errorf("the child's scopes: %v", got)
	}
	f.read(exitFailed, "scope", "show", f.parentID)
	f.as(f.parentTok)
	if got := field(t, f.read(0, "scope", "show", "--output", "json"), "id"); strings.Join(got, ",") != strings.Join(sortedStrings(f.parentID, f.childID), ",") {
		t.Errorf("the parent's scopes: %v", got)
	}
	if out := f.read(0, "scope", "show", f.childID); !strings.Contains(out, f.childID) {
		t.Errorf("scope show <child> under the parent:\n%s", out)
	}
	// Writes stay refused.
	f.read(wire.ExitDenied, "admin", "execution", "list")
	f.noTokens("")
}

func sortedStrings(v ...string) []string {
	sort.Strings(v)
	return v
}

// mcpProc is a real tg mcp process with a fake MCP client on its pipes.
type mcpProc struct {
	t      *testing.T
	in     io.WriteCloser
	out    *bufio.Reader
	errOut bytes.Buffer
	seen   bytes.Buffer
	wait   func() int
	id     int
}

func (f *scopeFixture) startMCP(tok string) *mcpProc {
	f.e.t.Helper()
	f.as(tok)
	cmd := f.e.command("mcp")
	p := &mcpProc{t: f.e.t}
	var err error
	if p.in, err = cmd.StdinPipe(); err != nil {
		f.e.t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		f.e.t.Fatal(err)
	}
	cmd.Stderr = &p.errOut
	if err := cmd.Start(); err != nil {
		f.e.t.Fatal(err)
	}
	p.out = bufio.NewReader(stdout)
	done := false
	p.wait = func() int {
		if !done {
			done = true
			_ = cmd.Wait()
		}
		return cmd.ProcessState.ExitCode()
	}
	f.e.t.Cleanup(func() {
		p.in.Close()
		p.wait()
	})
	return p
}

func (p *mcpProc) call(method string, params any) map[string]json.RawMessage {
	p.t.Helper()
	p.id++
	data, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": p.id, "method": method, "params": params})
	if _, err := p.in.Write(append(data, '\n')); err != nil {
		p.t.Fatalf("%s: %v; stderr %s", method, err, p.errOut.String())
	}
	line, err := p.out.ReadBytes('\n')
	if err != nil {
		p.t.Fatalf("%s: %v; stderr %s", method, err, p.errOut.String())
	}
	p.seen.Write(line)
	var m map[string]json.RawMessage
	if err := json.Unmarshal(line, &m); err != nil || m["error"] != nil {
		p.t.Fatalf("%s: %s", method, line)
	}
	return m
}

// tool returns whether the call failed, its structured content and its
// error code when it failed.
func (p *mcpProc) tool(name string, args any) (bool, map[string]json.RawMessage, string) {
	p.t.Helper()
	m := p.call("tools/call", map[string]any{"name": name, "arguments": args})
	var r struct {
		StructuredContent map[string]json.RawMessage `json:"structuredContent"`
		IsError           bool                       `json:"isError"`
	}
	if err := json.Unmarshal(m["result"], &r); err != nil {
		p.t.Fatalf("%s: %s", name, m["result"])
	}
	var e struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(r.StructuredContent["error"], &e)
	return r.IsError, r.StructuredContent, e.Code
}

func TestE2EMCPServer(t *testing.T) {
	t.Parallel()
	f := newScopeFixture(t)
	e := f.e

	// Refused at start: no token, not a scope token, an unknown one, and
	// any argument (which is never echoed).
	f.as("")
	if _, errOut := e.mustTG(wire.ExitDenied, "mcp"); !strings.Contains(errOut, "needs a scope token in TG_SCOPE") {
		t.Errorf("no token: %s", errOut)
	}
	for _, tok := range []string{"not-a-token", "tg_sess_" + strings.Repeat("0", 64)} {
		f.as(tok)
		if _, errOut := e.mustTG(wire.ExitDenied, "mcp"); !strings.Contains(errOut, "does not hold a scope token") {
			t.Errorf("%q: %s", tok[:8], errOut)
		}
	}
	f.as("tg_scope_" + strings.Repeat("0", 64))
	if _, errOut := e.mustTG(wire.ExitDenied, "mcp"); !strings.Contains(errOut, "TG_SCOPE was refused") {
		t.Errorf("an unknown token: %s", errOut)
	}
	f.as("")
	if out, errOut := e.mustTG(exitUsage, "mcp", f.childTok); strings.Contains(out+errOut, f.childTok) || !strings.Contains(errOut, "takes no arguments") {
		t.Errorf("a token as an argument: %s", errOut)
	}

	p := f.startMCP(f.childTok)
	ini := p.call("initialize", map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{}, "clientInfo": map[string]string{"name": "fake", "version": "1"}})
	if !strings.Contains(string(ini["result"]), `"protocolVersion":"2025-11-25"`) {
		t.Errorf("initialize: %s", ini["result"])
	}
	data, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	if _, err := p.in.Write(append(data, '\n')); err != nil {
		t.Fatal(err)
	}
	var list struct {
		Tools []struct{ Name string } `json:"tools"`
	}
	l1, l2 := p.call("tools/list", map[string]any{}), p.call("tools/list", map[string]any{})
	if err := json.Unmarshal(l1["result"], &list); err != nil || string(l1["result"]) != string(l2["result"]) {
		t.Fatalf("tools/list: %s", l1["result"])
	}
	var names []string
	for _, tl := range list.Tools {
		names = append(names, tl.Name)
	}
	if strings.Join(names, ",") != "whoami,catalog_search,catalog_describe,simulate,history,policy_show,whitelist_show,scope_show" {
		t.Errorf("tools: %v", names)
	}

	if isErr, res, _ := p.tool("whoami", map[string]any{}); isErr || !strings.Contains(string(res["scope"]), f.childID) {
		t.Errorf("whoami: %v", res)
	}
	if isErr, res, _ := p.tool("catalog_search", map[string]any{}); isErr || !strings.Contains(string(res["items"]), `"path":"echo"`) || strings.Contains(string(res["items"]), `"path":"show"`) {
		t.Errorf("catalog_search: %v", res)
	}
	isErr, res, _ := p.tool("simulate", map[string]any{"args": []string{"fake", "echo", "--repo", "g/p"}})
	f.as("") // the parent's shell
	adm, _ := e.mustTG(0, "admin", "policy", "test", "--json", "--scope", f.childID, "fake", "echo", "--repo", "g/p")
	var a struct {
		Decision       string `json:"decision"`
		DecisionReason string `json:"decision_reason"`
	}
	_ = json.Unmarshal([]byte(adm), &a)
	if isErr || string(res["decision"]) != `"`+a.Decision+`"` || string(res["decision_reason"]) != `"`+a.DecisionReason+`"` {
		t.Errorf("simulate through MCP %s %s, the simulator %s %s", res["decision"], res["decision_reason"], a.Decision, a.DecisionReason)
	}
	if isErr, res, _ := p.tool("history", map[string]any{"limit": 10, "fields": []string{"scope_id", "target"}}); isErr || !strings.Contains(string(res["items"]), f.childID) || strings.Contains(string(res["items"]), `"scope_id":"`+f.parentID) {
		t.Errorf("history: %v", res)
	}
	if isErr, _, code := p.tool("catalog_search", map[string]any{"text": "echo"}); !isErr || code != "invalid_arguments" {
		t.Errorf("an unknown property: %t %s", isErr, code)
	}

	// The parent's person revokes the parent scope: the child's token is
	// refused on the next call, and the server keeps running.
	f.as("")
	e.mustTG(0, "scope", "revoke", f.parentID)
	if isErr, _, code := p.tool("whoami", map[string]any{}); !isErr || code != "scope_unusable" {
		t.Errorf("after revocation: %t %s", isErr, code)
	}
	p.call("ping", map[string]any{})
	p.in.Close()
	if code := p.wait(); code != 0 {
		t.Errorf("tg mcp exit %d after its input closed; stderr %s", code, p.errOut.String())
	}

	// A revoked token is refused at start.
	f.as(f.childTok)
	if _, errOut := e.mustTG(wire.ExitDenied, "mcp"); !strings.Contains(errOut, "TG_SCOPE was refused") {
		t.Errorf("a revoked token at start: %s", errOut)
	}
	f.noTokens(p.seen.String() + p.errOut.String())
}
