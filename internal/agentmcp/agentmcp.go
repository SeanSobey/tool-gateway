// Package agentmcp is the gateway's own MCP server for agents (decision
// D58): tg mcp serves, over stdio, a small fixed set of read-only
// tools that mirror the CLI's read commands (tg whoami, tg catalog, tg
// simulate, tg history, tg policy show, tg whitelist show, tg scope show).
//
// Each tool is one call to the caller's own reads under /api/v1/me, made
// with the scope token in TG_SCOPE. The core narrows every answer to that
// scope; this package only checks the tool's arguments (strictly, against
// the schema tools/list shows), builds the request, cuts the answer to the
// fields the tool returns and writes a short summary from counts, ids and
// fixed words. No tool changes anything and no tool runs a backend command.
//
// The list is fixed: it does not grow with the packs or commands the core
// holds (D41, dynamic discovery). A later "run" tool is one more entry.
package agentmcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/SeanSobey/tool-gateway/internal/client"
	"github.com/SeanSobey/tool-gateway/internal/mcp"
)

// API is how the tools reach the core: one admin API request (a path
// under /api/v1, with any query), its answer decoded into out.
// *client.Client is one.
type API interface {
	API(method, path string, body, out any) error
}

// Bounds of the server.
const (
	// MaxMessage caps a message from the MCP client.
	MaxMessage = 1 << 20
	// MaxResult caps a tool's structured result.
	MaxResult = 64 << 10
	// DefaultLimit and MaxLimit are the page sizes of the list tools.
	DefaultLimit = 20
	MaxLimit     = 50
)

// NoHints is said when a simulated command misses its target: MCP
// simulate sends no hints (such as the current folder's git remote).
const NoHints = "tg mcp sends no hints, such as the current folder's git remote: name the target explicitly (for example --repo group/project)"

// ServerName is the name the server gives in initialize.
const ServerName = "tg"

// NewServer returns the MCP server with the gateway's tools, calling api.
func NewServer(api API, version string) *mcp.Server {
	return &mcp.Server{Name: ServerName, Version: version, Tools: Tools(api), MaxMessage: MaxMessage, MaxResult: MaxResult}
}

// Property schemas shared by the tools.
var (
	packProp   = withPattern(mcp.String("A pack id, for example glab.", 64), `^[a-z][a-z0-9-]*$`)
	envProp    = mcp.String("An environment name or id; defaults to the scope's.", 64)
	limitProp  = mcp.Integer("Items per page, 1 to 50; default 20.", 1, MaxLimit)
	cursorProp = mcp.String("next_cursor from the previous page.", 512)
	// commandProp is a command path: words of lower-case letters, digits
	// and dashes, separated by single spaces, as grammars write them.
	commandProp = withPattern(mcp.String("A command path, for example \"mr list\".", 256), `^[a-z0-9][a-z0-9-]*( [a-z0-9][a-z0-9-]*)*$`)
)

func withPattern(s *mcp.Schema, pattern string) *mcp.Schema {
	s.Pattern = pattern
	return s
}

// historyFields are the execution fields history may return.
var historyFields = []string{"started_at", "pack_id", "command_path", "target_kind", "target", "secondary_target_kind",
	"secondary_target", "decision", "decision_source", "decision_reason", "status", "exit_code", "scope_id", "arguments",
	"gateway_ms", "backend_ms", "result_bytes", "truncated", "cache_hit", "error"}

// defaultHistoryFields are returned when fields is not given.
var defaultHistoryFields = []string{"started_at", "pack_id", "command_path", "target", "decision", "decision_source", "status", "exit_code"}

// Tools returns the fixed list of tools, in the order tools/list shows them.
func Tools(api API) []mcp.ServerTool {
	t := &tools{api: api}
	return []mcp.ServerTool{
		{Name: "whoami", Description: "Who this agent is to the gateway: person, tenant, profile, scope, calls left, expiry.",
			Schema: mcp.Object(nil), Call: t.whoami},
		{Name: "catalog_search", Description: "Commands this agent may run, with summaries. Filter by text or pack; paged.",
			Schema: mcp.Object(map[string]*mcp.Schema{"query": mcp.String("Text to find in the command or its summary.", 200),
				"pack": packProp, "environment": envProp, "limit": limitProp, "cursor": cursorProp}), Call: t.catalogSearch},
		{Name: "catalog_describe", Description: "One command this agent may run: arguments, flags, targets, limits.",
			Schema: mcp.Object(map[string]*mcp.Schema{"pack": packProp, "command": commandProp,
				"environment": envProp}, "pack", "command"), Call: t.catalogDescribe},
		{Name: "simulate", Description: "What the gateway would decide for a command line, and why. Runs and spends nothing. Sends no hints: name the target explicitly.",
			Schema: mcp.Object(map[string]*mcp.Schema{"args": mcp.Array("The command line after tg, one item per argument, for example [\"glab\",\"mr\",\"list\",\"--repo\",\"group/project\"].",
				&mcp.Schema{Type: "string", MaxLength: intp(4096)}, 64), "environment": envProp}, "args"), Call: t.simulate},
		{Name: "history", Description: "This agent's own recent executions, newest first; paged.",
			Schema: mcp.Object(map[string]*mcp.Schema{"limit": limitProp, "cursor": cursorProp, "pack": packProp,
				"command":  commandProp,
				"decision": mcp.Enum("Only this decision.", "allow", "deny", "refused", "limited"),
				"status":   mcp.Enum("Only this status.", "ok", "backend_error", "timeout", "output_limit", "canceled", "not_run"),
				"fields":   mcp.Array("Fields to return; default: "+strings.Join(defaultHistoryFields, ", ")+".", mcp.Enum("", historyFields...), len(historyFields))}),
			Call: t.history},
		{Name: "policy_show", Description: "The policy rules that apply to this agent, by layer.",
			Schema: mcp.Object(map[string]*mcp.Schema{"pack": packProp}), Call: t.policyShow},
		{Name: "whitelist_show", Description: "The whitelist entries (targets, and projects or spaces inside them) that apply to this agent, and its own scope's target limits.",
			Schema: mcp.Object(map[string]*mcp.Schema{"pack": packProp}), Call: t.whitelistShow},
		{Name: "scope_show", Description: "This agent's scope and the scopes created from it; paged.",
			Schema: mcp.Object(map[string]*mcp.Schema{"limit": limitProp, "cursor": cursorProp}), Call: t.scopeShow},
	}
}

func intp(n int) *int { return &n }

type tools struct{ api API }

// decode reads arguments that already passed the schema.
func decode(args json.RawMessage, v any) *mcp.ToolError {
	dec := json.NewDecoder(strings.NewReader(string(args)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return &mcp.ToolError{Code: "invalid_arguments", Message: "the arguments could not be read"}
	}
	return nil
}

// toolError turns a failed request into a tool error with the gateway's
// stable code. No message ever holds a token: the client never puts one in
// an error.
func toolError(err error) *mcp.ToolError {
	var ae *client.APIError
	var sr *client.ScopeRefused
	switch {
	case errors.As(err, &sr):
		code := sr.Code
		if code == "" {
			code = "scope_refused"
		}
		return &mcp.ToolError{Code: code, Message: "the scope token in TG_SCOPE was refused: " + sr.Message}
	case errors.As(err, &ae):
		code := ae.Code
		if code == "" {
			code = "refused"
		}
		return &mcp.ToolError{Code: code, Message: ae.Message}
	}
	return &mcp.ToolError{Code: "unavailable", Message: "the gateway's core could not be reached"}
}

func fail(err error) mcp.ToolResult { return mcp.ToolResult{Err: toolError(err)} }

// query builds a query string from the values that are set.
func query(pairs ...string) string {
	q := url.Values{}
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i+1] != "" {
			q.Set(pairs[i], pairs[i+1])
		}
	}
	if len(q) == 0 {
		return ""
	}
	return "?" + q.Encode()
}

func limitText(n int) string {
	if n == 0 {
		n = DefaultLimit
	}
	return strconv.Itoa(n)
}

// page is a list answer of the admin API.
type page struct {
	Items      []map[string]json.RawMessage `json:"items"`
	NextCursor *string                      `json:"next_cursor"`
}

func pageSummary(what string, p *page) string {
	s := fmt.Sprintf("%d %s", len(p.Items), what)
	if p.NextCursor != nil {
		s += "; more: pass next_cursor as cursor"
	}
	return s
}

func (t *tools) whoami(_ context.Context, _ json.RawMessage) mcp.ToolResult {
	var v struct {
		Scope *struct {
			ID string `json:"id"`
		} `json:"scope"`
		Limits struct {
			ExpiresAt string `json:"expires_at"`
			CallsLeft *int   `json:"calls_left"`
		} `json:"limits"`
	}
	var raw map[string]json.RawMessage
	if err := t.api.API("GET", "/me/caller", nil, &raw); err != nil {
		return fail(err)
	}
	data, _ := json.Marshal(raw)
	_ = json.Unmarshal(data, &v)
	summary := "session token"
	if v.Scope != nil {
		summary = "scope " + v.Scope.ID
	}
	if v.Limits.CallsLeft != nil {
		summary += fmt.Sprintf(", %d calls left", *v.Limits.CallsLeft)
	}
	summary += ", expires " + v.Limits.ExpiresAt
	return mcp.ToolResult{Summary: summary, Data: raw}
}

func (t *tools) catalogSearch(_ context.Context, args json.RawMessage) mcp.ToolResult {
	var in struct {
		Query, Pack, Environment, Cursor string
		Limit                            int
	}
	if e := decode(args, &in); e != nil {
		return mcp.ToolResult{Err: e}
	}
	var p page
	if err := t.api.API("GET", "/me/catalog"+query("q", in.Query, "pack_id", in.Pack, "environment", in.Environment,
		"cursor", in.Cursor, "limit", limitText(in.Limit)), nil, &p); err != nil {
		return fail(err)
	}
	return mcp.ToolResult{Summary: pageSummary("commands", &p), Data: p}
}

func (t *tools) catalogDescribe(_ context.Context, args json.RawMessage) mcp.ToolResult {
	var in struct{ Pack, Command, Environment string }
	if e := decode(args, &in); e != nil {
		return mcp.ToolResult{Err: e}
	}
	var d map[string]json.RawMessage
	path := "/me/catalog/" + url.PathEscape(in.Pack) + "/" + url.PathEscape(in.Command) + query("environment", in.Environment)
	if err := t.api.API("GET", path, nil, &d); err != nil {
		return fail(err)
	}
	// The help text repeats the structured fields; leaving it out keeps
	// the result small.
	delete(d, "help")
	return mcp.ToolResult{Summary: "command found", Data: d}
}

func (t *tools) simulate(_ context.Context, args json.RawMessage) mcp.ToolResult {
	var in struct {
		Args        []string
		Environment string
	}
	if e := decode(args, &in); e != nil {
		return mcp.ToolResult{Err: e}
	}
	var res map[string]json.RawMessage
	body := map[string]any{"args": in.Args}
	if in.Environment != "" {
		body["environment"] = in.Environment
	}
	if err := t.api.API("POST", "/me/simulate", body, &res); err != nil {
		return fail(err)
	}
	var head struct {
		Decision       string   `json:"decision"`
		DecisionSource string   `json:"decision_source"`
		DecisionReason string   `json:"decision_reason"`
		WouldRun       bool     `json:"would_run"`
		ExitCode       int      `json:"exit_code"`
		Messages       []string `json:"messages"`
	}
	data, _ := json.Marshal(res)
	_ = json.Unmarshal(data, &head)
	summary := fmt.Sprintf("decision %s, source %s, exit code %d", head.Decision, head.DecisionSource, head.ExitCode)
	if head.WouldRun {
		summary += ", would run"
	}
	// tg mcp sends no hints: its working folder is the MCP client's, not
	// the folder the agent's command would run in. A target left to a hint
	// is therefore missing here, and the answer says why.
	if head.DecisionReason == "refused: target_missing" {
		summary += "; " + NoHints
		msgs, _ := json.Marshal(append(head.Messages, NoHints))
		res["messages"] = msgs
	}
	return mcp.ToolResult{Summary: summary, Data: res}
}

func (t *tools) history(_ context.Context, args json.RawMessage) mcp.ToolResult {
	var in struct {
		Limit                                   int
		Cursor, Pack, Command, Decision, Status string
		Fields                                  []string
	}
	if e := decode(args, &in); e != nil {
		return mcp.ToolResult{Err: e}
	}
	var p page
	if err := t.api.API("GET", "/me/executions"+query("cursor", in.Cursor, "limit", limitText(in.Limit), "pack_id", in.Pack,
		"command_path", in.Command, "decision", in.Decision, "status", in.Status), nil, &p); err != nil {
		return fail(err)
	}
	fields := in.Fields
	if len(fields) == 0 {
		fields = defaultHistoryFields
	}
	keep := map[string]bool{"id": true}
	for _, f := range fields {
		keep[f] = true
	}
	for _, item := range p.Items {
		for k := range item {
			if !keep[k] {
				delete(item, k)
			}
		}
	}
	return mcp.ToolResult{Summary: pageSummary("executions", &p), Data: p}
}

// policyView is the core's answer to GET /me/policy.
type policyView struct {
	Layers []map[string]json.RawMessage `json:"layers"`
	Hidden []string                     `json:"hidden"`
	Scopes json.RawMessage              `json:"scopes"`
}

func (t *tools) policy(args json.RawMessage) (*policyView, *mcp.ToolError) {
	var in struct{ Pack string }
	if e := decode(args, &in); e != nil {
		return nil, e
	}
	var v policyView
	if err := t.api.API("GET", "/me/policy"+query("pack_id", in.Pack), nil, &v); err != nil {
		return nil, toolError(err)
	}
	return &v, nil
}

func count(layers []map[string]json.RawMessage, key string) int {
	n := 0
	for _, l := range layers {
		var items []json.RawMessage
		_ = json.Unmarshal(l[key], &items)
		n += len(items)
	}
	return n
}

func (t *tools) policyShow(_ context.Context, args json.RawMessage) mcp.ToolResult {
	v, e := t.policy(args)
	if e != nil {
		return mcp.ToolResult{Err: e}
	}
	for _, l := range v.Layers {
		delete(l, "whitelist")
	}
	return mcp.ToolResult{Summary: fmt.Sprintf("%d rules in %d layers; hidden layers: %s", count(v.Layers, "rules"), len(v.Layers), strings.Join(v.Hidden, ", ")),
		Data: map[string]any{"layers": v.Layers, "hidden": v.Hidden}}
}

func (t *tools) whitelistShow(_ context.Context, args json.RawMessage) mcp.ToolResult {
	v, e := t.policy(args)
	if e != nil {
		return mcp.ToolResult{Err: e}
	}
	for _, l := range v.Layers {
		delete(l, "rules")
	}
	return mcp.ToolResult{Summary: fmt.Sprintf("%d whitelist entries in %d layers; hidden layers: %s", count(v.Layers, "whitelist"), len(v.Layers), strings.Join(v.Hidden, ", ")),
		Data: map[string]any{"layers": v.Layers, "hidden": v.Hidden, "scopes": v.Scopes}}
}

func (t *tools) scopeShow(_ context.Context, args json.RawMessage) mcp.ToolResult {
	var in struct {
		Limit  int
		Cursor string
	}
	if e := decode(args, &in); e != nil {
		return mcp.ToolResult{Err: e}
	}
	var p page
	if err := t.api.API("GET", "/me/scopes"+query("cursor", in.Cursor, "limit", limitText(in.Limit)), nil, &p); err != nil {
		return fail(err)
	}
	return mcp.ToolResult{Summary: pageSummary("scopes", &p), Data: p}
}
