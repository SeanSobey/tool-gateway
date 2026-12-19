package main

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/client"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// tg scope: a parent agent creates a narrower scope and hands its
// token to a subagent through TG_SCOPE.

const scopeUsage = `Usage: tg scope <verb> [flags]

  create --allow "<word> <command pattern>" [--allow ...] [--target "<word> <kind> <pattern> [<parent>]"]...
         [--env E] [--ttl 30m] [--max-calls N] [--reason R] [--json]
         prints the scope's token once, and the line that sets it for a subagent
  list [--json]                  your scopes in the session's tenant (all of them for an administrator)
  show [<scope-id>] [--json]     with no id, your own scopes: under TG_SCOPE the scope
                                 and every scope created from it
  revoke <scope-id> [--reason R] revokes the scope and every scope created from it

A scope can only narrow what its creator may do: every command, target,
environment, expiry and call budget is checked against the session (and,
for a scope created under TG_SCOPE, against that scope) and refused when it
is wider. Without --ttl a scope lives an hour, and without --max-calls it has
100 calls, each cut to what the parent has left.

A target of a kind inside another (a Jira project or Confluence space) names
the target it is in as a fourth word, and the scope must list that target
too: --target "twg site jira.example.test" --target "twg project ABC
jira.example.test". Its pattern is one key or "*".

With TG_SCOPE set, tg sends only that token. A scope token can run the
commands its scope allows, use the read-only commands (tg whoami, tg catalog,
tg simulate, tg history, tg policy show, tg whitelist show, tg scope show,
tg admin whoami, and tg mcp), and create a narrower scope; nothing else.
`

type scopeJSON struct {
	ID            string      `json:"id"`
	TenantID      string      `json:"tenant_id"`
	SessionID     string      `json:"session_id"`
	ParentScopeID *string     `json:"parent_scope_id"`
	PersonID      string      `json:"person_id"`
	Commands      []scopeCmd  `json:"allowed_commands"`
	Targets       []scopeTgt  `json:"allowed_targets"`
	EnvironmentID *string     `json:"environment_id"`
	Environment   *envRefJSON `json:"environment"`
	MaxCalls      int         `json:"max_calls"`
	CallsUsed     int         `json:"calls_used"`
	CallsLeft     int         `json:"calls_left"`
	CreatedAt     time.Time   `json:"created_at"`
	ExpiresAt     time.Time   `json:"expires_at"`
	RevokedAt     *time.Time  `json:"revoked_at"`
	Status        string      `json:"status"`
}

type scopeCmd struct {
	PackID  string `json:"pack_id"`
	Pattern string `json:"command_pattern"`
}

type scopeTgt struct {
	PackID     string `json:"pack_id"`
	TargetKind string `json:"target_kind"`
	Pattern    string `json:"pattern"`
	// ParentTarget is the target a project or space pattern is in (D56).
	ParentTarget *string `json:"parent_target"`
}

type sessionMeJSON struct {
	Session *struct {
		ID       string `json:"id"`
		TenantID string `json:"tenant_id"`
	} `json:"session"`
	Scope *scopeJSON `json:"scope"`
}

// scopeArgs reads the flags of tg scope; --allow and --target may repeat.
func scopeArgs(args []string) (*opts, []string, []string, error) {
	o := &opts{vals: map[string]string{}}
	var allows, targets []string
	takes := map[string]bool{"allow": true, "target": true, "env": true, "ttl": true, "max-calls": true, "reason": true, "json": false, "output": true}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "--") {
			o.pos = append(o.pos, a)
			continue
		}
		name, val, hasVal := strings.Cut(a[2:], "=")
		tv, known := takes[name]
		if !known {
			return nil, nil, nil, fmt.Errorf("unknown flag --%s", name)
		}
		switch {
		case tv && !hasVal:
			if i+1 >= len(args) {
				return nil, nil, nil, fmt.Errorf("--%s needs a value", name)
			}
			i++
			val = args[i]
		case !tv && !hasVal:
			val = "true"
		case !tv && val != "true" && val != "false":
			return nil, nil, nil, fmt.Errorf("--%s takes true or false", name)
		}
		switch name {
		case "allow":
			allows = append(allows, val)
		case "target":
			targets = append(targets, val)
		default:
			if _, dup := o.vals[name]; dup {
				return nil, nil, nil, fmt.Errorf("--%s given twice", name)
			}
			o.vals[name] = val
		}
	}
	return o, allows, targets, nil
}

func runScope(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprint(stdout, scopeUsage)
		if len(args) == 0 {
			return exitUsage
		}
		return exitOK
	}
	verb := args[0]
	o, allows, targets, err := scopeArgs(args[1:])
	if err != nil {
		fmt.Fprintf(stderr, "tg: %v\n", err)
		return exitUsage
	}
	switch o.get("output") {
	case "", "text":
	case "json":
		o.vals["json"] = "true"
	default:
		fmt.Fprintln(stderr, "tg: --output takes text or json")
		return exitUsage
	}
	if verb != "create" && (len(allows) > 0 || len(targets) > 0 || o.has("env") || o.has("ttl") || o.has("max-calls")) {
		fmt.Fprintf(stderr, "tg: --allow, --target, --env, --ttl and --max-calls belong to tg scope create\n")
		return exitUsage
	}
	c, err := client.New()
	if err != nil {
		fmt.Fprintf(stderr, "tg: %v\n", err)
		return wire.ExitUnavailable
	}
	x := &adminCtx{c: c, o: o, stdout: stdout, stderr: stderr}
	switch verb {
	case "create":
		return x.scopeCreate(allows, targets)
	case "list":
		return x.scopeList()
	case "show":
		return x.scopeShow()
	case "revoke":
		return x.scopeRevoke()
	}
	fmt.Fprintf(stderr, "tg: unknown scope command %q\n", verb)
	fmt.Fprint(stderr, scopeUsage)
	return exitUsage
}

// sessionTenant is the tenant of the session (or scope) this shell's token
// names: scopes live there.
func (x *adminCtx) sessionTenant() (string, error) {
	var me sessionMeJSON
	if err := x.c.API("GET", "/me", nil, &me); err != nil {
		return "", err
	}
	if me.Session == nil {
		return "", errors.New("the core did not say which session this is")
	}
	return me.Session.TenantID, nil
}

func (x *adminCtx) scopeCreate(allows, targets []string) int {
	if len(x.o.pos) > 0 {
		return x.scopeUsage("scope create takes no arguments; give --allow and --target")
	}
	if len(allows) == 0 {
		return x.scopeUsage(`scope create needs at least one --allow "<word> <command pattern>", for example --allow "glab mr view"`)
	}
	body := map[string]any{}
	var cmds []map[string]string
	for _, a := range allows {
		word, pattern, ok := strings.Cut(strings.TrimSpace(a), " ")
		if !ok || strings.TrimSpace(pattern) == "" {
			return x.scopeUsage(fmt.Sprintf("--allow %q: give the command word and a command pattern, for example \"glab mr view\" or \"glab mr *\"", a))
		}
		cmds = append(cmds, map[string]string{"pack": word, "command_pattern": strings.TrimSpace(pattern)})
	}
	body["commands"] = cmds
	var tgts []map[string]string
	for _, t := range targets {
		f := strings.Fields(t)
		if len(f) != 3 && len(f) != 4 {
			return x.scopeUsage(fmt.Sprintf("--target %q: give the command word, the target kind and a pattern, for example \"glab repository group/*\", and for a project or space the target it is in, for example \"twg project ABC jira.example.test\"", t))
		}
		tgt := map[string]string{"pack": f[0], "target_kind": f[1], "pattern": f[2]}
		if len(f) == 4 {
			tgt["parent_target"] = f[3]
		}
		tgts = append(tgts, tgt)
	}
	if len(tgts) > 0 {
		body["targets"] = tgts
	}
	if v := x.o.get("env"); v != "" {
		body["environment"] = v
	}
	if v := x.o.get("ttl"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < time.Second {
			return x.scopeUsage("--ttl takes a duration such as 30m or 2h")
		}
		body["ttl_seconds"] = int64(d / time.Second)
	}
	if v := x.o.get("max-calls"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return x.scopeUsage("--max-calls takes a whole number above 0")
		}
		body["max_calls"] = n
	}
	if v := strings.TrimSpace(x.o.get("reason")); v != "" {
		body["reason"] = v
	}
	tenant, err := x.sessionTenant()
	if err != nil {
		return x.fail(err)
	}
	var out struct {
		Scope *scopeJSON `json:"scope"`
		Token string     `json:"token"`
	}
	if err := x.c.API("POST", "/tenants/"+url.PathEscape(tenant)+"/scopes", body, &out); err != nil {
		return x.fail(err)
	}
	if x.json() {
		return x.printJSON(out)
	}
	if out.Scope == nil || out.Token == "" {
		return x.fail(errors.New("unexpected answer from the core"))
	}
	x.printScope(out.Scope)
	fmt.Fprintf(x.stdout, "\ntoken (shown once): %s\n", out.Token)
	fmt.Fprintln(x.stdout, "set it for the subagent, and only for the subagent:")
	if runtime.GOOS == "windows" {
		fmt.Fprintf(x.stdout, "  $env:%s = '%s'\n", wire.EnvScope, out.Token)
	} else {
		fmt.Fprintf(x.stdout, "  export %s='%s'\n", wire.EnvScope, out.Token)
	}
	return exitOK
}

func (x *adminCtx) scopeUsage(msg string) int {
	fmt.Fprintf(x.stderr, "tg: %s\n", msg)
	fmt.Fprint(x.stderr, scopeUsage)
	return exitUsage
}

func (x *adminCtx) printScope(s *scopeJSON) {
	var cmds, tgts []string
	for _, c := range s.Commands {
		cmds = append(cmds, c.PackID+" "+c.Pattern)
	}
	for _, t := range s.Targets {
		text := t.PackID + " " + t.TargetKind + " " + t.Pattern
		if t.ParentTarget != nil {
			text += " in " + *t.ParentTarget
		}
		tgts = append(tgts, text)
	}
	if len(tgts) == 0 {
		tgts = []string{"(no narrower than the parent's whitelists)"}
	}
	fmt.Fprintf(x.stdout, "scope:       %s (%s)\ncommands:    %s\ntargets:     %s\nenvironment: %s\ncalls:       %d of %d used\nexpires:     %s\nparent:      %s\nsession:     %s\n",
		s.ID, s.Status, strings.Join(cmds, ", "), strings.Join(tgts, ", "), envRefText(s.Environment, s.EnvironmentID), s.CallsUsed, s.MaxCalls,
		localTime(s.ExpiresAt), dash(s.ParentScopeID), s.SessionID)
}

func (x *adminCtx) scopeList() int {
	if len(x.o.pos) > 0 {
		return x.scopeUsage("scope list takes no arguments")
	}
	tenant, err := x.sessionTenant()
	if err != nil {
		return x.fail(err)
	}
	items, err := listAll[scopeJSON](x.c, "/tenants/"+url.PathEscape(tenant)+"/scopes", url.Values{}, 0)
	if err != nil {
		return x.fail(err)
	}
	if x.json() {
		return printLines(x.stdout, items)
	}
	var rows [][]string
	for _, s := range items {
		var cmds []string
		for _, c := range s.Commands {
			cmds = append(cmds, c.PackID+" "+c.Pattern)
		}
		rows = append(rows, []string{s.ID, s.Status, strconv.Itoa(s.CallsUsed) + "/" + strconv.Itoa(s.MaxCalls), localTime(s.ExpiresAt),
			dash(s.ParentScopeID), strings.Join(cmds, ", ")})
	}
	table(x.stdout, "SCOPE\tSTATUS\tCALLS\tEXPIRES\tPARENT\tCOMMANDS", rows)
	return exitOK
}

// ownScopes reads the caller's own scopes (D58): the person's in the
// session's tenant, or under TG_SCOPE the scope and the scopes created from
// it. The core narrows the list.
func (x *adminCtx) ownScopes() ([]scopeJSON, error) {
	return listAll[scopeJSON](x.c, "/me/scopes", url.Values{}, 0)
}

func (x *adminCtx) scopeShow() int {
	if len(x.o.pos) > 1 {
		return x.scopeUsage("scope show takes one scope id, or none for your own scopes")
	}
	if len(x.o.pos) == 0 {
		items, err := x.ownScopes()
		if err != nil {
			return x.fail(err)
		}
		if x.json() {
			return printLines(x.stdout, items)
		}
		if len(items) == 0 {
			fmt.Fprintln(x.stdout, "no scopes")
			return exitOK
		}
		for i := range items {
			if i > 0 {
				fmt.Fprintln(x.stdout)
			}
			x.printScope(&items[i])
		}
		return exitOK
	}
	if strings.TrimSpace(os.Getenv(wire.EnvScope)) != "" {
		// A scope token may read only its own subtree, which the core
		// lists; one scope of it is picked from that list.
		items, err := x.ownScopes()
		if err != nil {
			return x.fail(err)
		}
		for i := range items {
			if items[i].ID == x.o.pos[0] {
				if x.json() {
					return x.printJSON(items[i])
				}
				x.printScope(&items[i])
				return exitOK
			}
		}
		return x.fail(&client.APIError{Status: 404, Code: "scope_not_found", Message: "no scope with that id under this scope"})
	}
	tenant, err := x.sessionTenant()
	if err != nil {
		return x.fail(err)
	}
	var s scopeJSON
	if err := x.c.API("GET", "/tenants/"+url.PathEscape(tenant)+"/scopes/"+url.PathEscape(x.o.pos[0]), nil, &s); err != nil {
		return x.fail(err)
	}
	if x.json() {
		return x.printJSON(s)
	}
	x.printScope(&s)
	return exitOK
}

func (x *adminCtx) scopeRevoke() int {
	if len(x.o.pos) != 1 {
		return x.scopeUsage("scope revoke takes one scope id")
	}
	tenant, err := x.sessionTenant()
	if err != nil {
		return x.fail(err)
	}
	body := map[string]string{}
	if v := strings.TrimSpace(x.o.get("reason")); v != "" {
		body["reason"] = v
	}
	var out struct {
		ScopeID string   `json:"scope_id"`
		Revoked []string `json:"revoked"`
	}
	if err := x.c.API("POST", "/tenants/"+url.PathEscape(tenant)+"/scopes/"+url.PathEscape(x.o.pos[0])+"/revoke", body, &out); err != nil {
		return x.fail(err)
	}
	if x.json() {
		return x.printJSON(out)
	}
	fmt.Fprintf(x.stdout, "revoked %d scope(s): %s\n", len(out.Revoked), strings.Join(out.Revoked, ", "))
	return exitOK
}
