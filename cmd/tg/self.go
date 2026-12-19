package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/client"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// The caller's own reads (decision D58): tg whoami, tg catalog
// search|describe, tg simulate, tg history, tg policy show and tg whitelist
// show (and tg scope show with no id, in scope.go). Each is one or a few
// calls to the admin API's routes under /me, which the core answers as this
// shell's token: TG_SCOPE when it is set, otherwise the session for the
// shell's selection. The core narrows every answer; nothing here filters.
// None of them changes anything.

const selfUsage = `The caller's own reads, all read-only. They work the same with TG_SCOPE
set (the core then answers only for that scope) and without it (for your
session's tenant and profile):

  tg whoami                         who you are to the gateway: person, tenant, profile,
                                    scope, calls left, expiry and environment
  tg catalog search [<text>] [--pack P] [--env E] [--limit N]
                                    the commands you may run
  tg catalog describe <pack> <command path> [--env E]
                                    one command: usage, arguments, flags, targets, limits
  tg simulate [--env E] [--] <pack> <args...>
                                    what the gateway would decide for a command line,
                                    and why; runs nothing and spends nothing
  tg history [--last N] [--pack P] [--command C] [--decision D] [--status S]
                                    your own executions (under TG_SCOPE: the scope's and
                                    its children's)
  tg policy show [--pack P]         the policy rules that apply to you
  tg whitelist show [--pack P]      the whitelist entries that apply to you
  tg scope show                     your scopes (under TG_SCOPE: the scope and its children)

Every command takes --output text|json (text is the default).
`

// selfCtx parses a read command's flags; spec names the flags beside
// --output. It returns nil and prints the usage on a mistake.
func selfCtx(name string, args []string, spec map[string]bool, stdout, stderr io.Writer) (*adminCtx, int) {
	all := map[string]bool{"output": true}
	for k, v := range spec {
		all[k] = v
	}
	o, err := parseOpts(args, all)
	if err == nil && o.has("output") && o.get("output") != "text" && o.get("output") != "json" {
		err = fmt.Errorf("--output takes text or json")
	}
	if err != nil {
		fmt.Fprintf(stderr, "tg %s: %v\n", name, err)
		fmt.Fprint(stderr, selfUsage)
		return nil, exitUsage
	}
	if o.get("output") == "json" {
		o.vals["json"] = "true"
	}
	c, err := client.New()
	if err != nil {
		fmt.Fprintf(stderr, "tg: %v\n", err)
		return nil, wire.ExitUnavailable
	}
	return &adminCtx{c: c, o: o, stdout: stdout, stderr: stderr}, 0
}

func (x *adminCtx) selfUsage(msg string) int {
	fmt.Fprintf(x.stderr, "tg: %s\n", msg)
	fmt.Fprint(x.stderr, selfUsage)
	return exitUsage
}

// envOf is --env, else TG_ENV, as a command would use them.
func (x *adminCtx) envOf() string {
	if v := x.o.get("env"); v != "" {
		return v
	}
	return strings.TrimSpace(os.Getenv(wire.EnvEnvironment))
}

type namedJSON struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type callerJSON struct {
	Person struct {
		ID          string `json:"id"`
		DisplayName string `json:"display_name"`
	} `json:"person"`
	Tenant  namedJSON  `json:"tenant"`
	Profile *namedJSON `json:"profile"`
	Session struct {
		ID         string     `json:"id"`
		ClientKind string     `json:"client_kind"`
		ExpiresAt  *time.Time `json:"expires_at"`
	} `json:"session"`
	Scope      *scopeJSON `json:"scope"`
	ScopeChain []string   `json:"scope_chain"`
	Limits     struct {
		ExpiresAt   time.Time  `json:"expires_at"`
		CallsLeft   *int       `json:"calls_left"`
		MaxCalls    *int       `json:"max_calls"`
		Environment *namedJSON `json:"environment"`
	} `json:"limits"`
}

func named(n *namedJSON) string {
	if n == nil {
		return "-"
	}
	return n.Name + " (" + n.ID + ")"
}

func runWhoami(args []string, stdout, stderr io.Writer) int {
	x, code := selfCtx("whoami", args, nil, stdout, stderr)
	if x == nil {
		return code
	}
	if len(x.o.pos) > 0 {
		return x.selfUsage("whoami takes no arguments")
	}
	var raw json.RawMessage
	if err := x.c.API("GET", "/me/caller", nil, &raw); err != nil {
		return x.fail(err)
	}
	if x.json() {
		return x.printJSON(raw)
	}
	var v callerJSON
	if err := json.Unmarshal(raw, &v); err != nil {
		return x.fail(err)
	}
	scope, calls := "-", "-"
	if v.Scope != nil {
		scope = v.Scope.ID + " (" + v.Scope.Status + ")"
		if len(v.ScopeChain) > 0 {
			scope += ", under " + strings.Join(v.ScopeChain, ", ")
		}
	}
	if v.Limits.CallsLeft != nil && v.Limits.MaxCalls != nil {
		calls = fmt.Sprintf("%d of %d", *v.Limits.CallsLeft, *v.Limits.MaxCalls)
	}
	fmt.Fprintf(x.stdout, "person:      %s (%s)\ntenant:      %s\nprofile:     %s\nsession:     %s (%s)\nscope:       %s\ncalls left:  %s\nexpires:     %s\nenvironment: %s\n",
		v.Person.DisplayName, v.Person.ID, named(&v.Tenant), named(v.Profile), v.Session.ID, v.Session.ClientKind, scope, calls,
		localTime(v.Limits.ExpiresAt), named(v.Limits.Environment))
	return exitOK
}

type catalogItemJSON struct {
	PackID        string  `json:"pack_id"`
	Command       string  `json:"command"`
	Path          string  `json:"path"`
	Summary       string  `json:"summary"`
	FreeForm      bool    `json:"free_form"`
	TargetKind    *string `json:"target_kind"`
	SecondaryKind *string `json:"secondary_target_kind"`
}

func runCatalog(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || (args[0] != "search" && args[0] != "describe") {
		if len(args) > 0 && (args[0] == "help" || args[0] == "--help" || args[0] == "-h") {
			fmt.Fprint(stdout, selfUsage)
			return exitOK
		}
		fmt.Fprintln(stderr, "tg: usage: tg catalog search [<text>] [--pack P] [--env E] [--limit N] | describe <pack> <command path> [--env E]")
		return exitUsage
	}
	if args[0] == "describe" {
		return catalogDescribe(args[1:], stdout, stderr)
	}
	x, code := selfCtx("catalog search", args[1:], map[string]bool{"pack": true, "env": true, "limit": true}, stdout, stderr)
	if x == nil {
		return code
	}
	limit := 50
	if v := x.o.get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return x.selfUsage("--limit must be a positive number")
		}
		limit = n
	}
	q := url.Values{}
	if text := strings.Join(x.o.pos, " "); text != "" {
		q.Set("q", text)
	}
	if v := x.o.get("pack"); v != "" {
		q.Set("pack_id", v)
	}
	if v := x.envOf(); v != "" {
		q.Set("environment", v)
	}
	raw, err := listAll[json.RawMessage](x.c, "/me/catalog", q, limit)
	if err != nil {
		return x.fail(err)
	}
	if x.json() {
		return printLines(x.stdout, raw)
	}
	if len(raw) == 0 {
		fmt.Fprintln(x.stdout, "no command you may run matches")
		return exitOK
	}
	var rows [][]string
	for _, r := range raw {
		var it catalogItemJSON
		if err := json.Unmarshal(r, &it); err != nil {
			return x.fail(err)
		}
		var marks []string
		if it.TargetKind != nil {
			marks = append(marks, "target "+*it.TargetKind)
		}
		if it.SecondaryKind != nil {
			marks = append(marks, "in "+*it.SecondaryKind)
		}
		if it.FreeForm {
			marks = append(marks, "free-form")
		}
		rows = append(rows, []string{it.Command + " " + it.Path, it.Summary, strings.Join(marks, ", ")})
	}
	table(x.stdout, "COMMAND\tSUMMARY\tMARKS", rows)
	return exitOK
}

func catalogDescribe(args []string, stdout, stderr io.Writer) int {
	x, code := selfCtx("catalog describe", args, map[string]bool{"env": true}, stdout, stderr)
	if x == nil {
		return code
	}
	if len(x.o.pos) < 2 {
		return x.selfUsage("catalog describe takes a pack and a command path, for example: tg catalog describe glab mr list")
	}
	path := "/me/catalog/" + url.PathEscape(x.o.pos[0]) + "/" + url.PathEscape(strings.Join(x.o.pos[1:], " "))
	if v := x.envOf(); v != "" {
		path += "?" + url.Values{"environment": {v}}.Encode()
	}
	var raw json.RawMessage
	if err := x.c.API("GET", path, nil, &raw); err != nil {
		return x.fail(err)
	}
	if x.json() {
		return x.printJSON(raw)
	}
	var d struct {
		Help     string `json:"help"`
		FreeForm bool   `json:"free_form"`
		Limits   struct {
			TimeoutSeconds int `json:"timeout_seconds"`
			MaxOutputBytes int `json:"max_output_bytes"`
		} `json:"limits"`
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		return x.fail(err)
	}
	fmt.Fprint(x.stdout, d.Help)
	if d.FreeForm {
		fmt.Fprintln(x.stdout, "\nFree-form: one value carries a whole query, which the gateway does not inspect (D49).")
	}
	fmt.Fprintf(x.stdout, "\nLimits: %d seconds, %d bytes of output (a rule may set tighter ones; tg simulate shows them)\n",
		d.Limits.TimeoutSeconds, d.Limits.MaxOutputBytes)
	return exitOK
}

// runSimulate handles tg simulate [--env E] [--output F] [--] <pack> <args...>.
// Its own options come before the command word, so the command line after
// them is sent as it is, flags included.
func runSimulate(args []string, stdout, stderr io.Writer) int {
	var own []string
	i := 0
	for ; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			i++
			break
		}
		name, _, hasVal := strings.Cut(a, "=")
		if name != "--env" && name != "--output" {
			break
		}
		own = append(own, a)
		if !hasVal && i+1 < len(args) {
			i++
			own = append(own, args[i])
		}
	}
	line := args[i:]
	x, code := selfCtx("simulate", own, map[string]bool{"env": true}, stdout, stderr)
	if x == nil {
		return code
	}
	if len(line) == 0 {
		return x.selfUsage("simulate needs a command line, for example: tg simulate glab mr list --repo group/project")
	}
	body := map[string]any{"args": line, "hints": client.Hints(context.Background()), "environment": x.o.get("env"),
		"environment_var": strings.TrimSpace(os.Getenv(wire.EnvEnvironment))}
	var raw json.RawMessage
	if err := x.c.API("POST", "/me/simulate", body, &raw); err != nil {
		return x.fail(err)
	}
	if x.json() {
		return x.printJSON(raw)
	}
	return x.printSimulation(raw)
}

func runHistory(args []string, stdout, stderr io.Writer) int {
	x, code := selfCtx("history", args, map[string]bool{"last": true, "pack": true, "command": true, "decision": true, "status": true}, stdout, stderr)
	if x == nil {
		return code
	}
	if len(x.o.pos) > 0 {
		return x.selfUsage("history takes no arguments")
	}
	last := 20
	if v := x.o.get("last"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return x.selfUsage("--last must be a positive number")
		}
		last = n
	}
	q := url.Values{}
	for flag, param := range map[string]string{"pack": "pack_id", "command": "command_path", "decision": "decision", "status": "status"} {
		if v := x.o.get(flag); v != "" {
			q.Set(param, v)
		}
	}
	raw, err := listAll[json.RawMessage](x.c, "/me/executions", q, last)
	if err != nil {
		return x.fail(err)
	}
	return x.printExecutions(raw)
}

type callerPolicyJSON struct {
	Layers []struct {
		Layer   string `json:"layer"`
		Version *struct {
			Number int `json:"number"`
		} `json:"version"`
		Rules     []ruleJSON  `json:"rules"`
		Whitelist []entryJSON `json:"whitelist"`
	} `json:"layers"`
	Hidden []string `json:"hidden"`
	Scopes []struct {
		ScopeID       string      `json:"scope_id"`
		Targets       []scopeTgt  `json:"allowed_targets"`
		EnvironmentID *string     `json:"environment_id"`
		Environment   *envRefJSON `json:"environment"`
	} `json:"scopes"`
}

// runPolicyRead handles tg policy show and tg whitelist show: what
// applies to the caller, from GET /me/policy.
func runPolicyRead(word string, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "show" {
		if len(args) > 0 && (args[0] == "help" || args[0] == "--help" || args[0] == "-h") {
			fmt.Fprint(stdout, selfUsage)
			return exitOK
		}
		fmt.Fprintf(stderr, "tg: usage: tg %s show [--pack P] [--output text|json] (to change it: tg admin %s)\n", word, word)
		return exitUsage
	}
	x, code := selfCtx(word+" show", args[1:], map[string]bool{"pack": true}, stdout, stderr)
	if x == nil {
		return code
	}
	if len(x.o.pos) > 0 {
		return x.selfUsage(word + " show takes no arguments")
	}
	path := "/me/policy"
	if v := x.o.get("pack"); v != "" {
		path += "?" + url.Values{"pack_id": {v}}.Encode()
	}
	var raw json.RawMessage
	if err := x.c.API("GET", path, nil, &raw); err != nil {
		return x.fail(err)
	}
	var v callerPolicyJSON
	if err := json.Unmarshal(raw, &v); err != nil {
		return x.fail(err)
	}
	if x.json() {
		out := map[string]any{"hidden": v.Hidden}
		layers := []map[string]any{}
		for _, l := range v.Layers {
			m := map[string]any{"layer": l.Layer, "version": l.Version}
			if word == "policy" {
				m["rules"] = l.Rules
			} else {
				m["whitelist"] = l.Whitelist
			}
			layers = append(layers, m)
		}
		out["layers"] = layers
		if word == "whitelist" {
			out["scopes"] = v.Scopes
		}
		return x.printJSON(out)
	}
	for _, l := range v.Layers {
		version := "no policy, so nothing is allowed"
		if l.Version != nil {
			version = "version " + strconv.Itoa(l.Version.Number)
		}
		fmt.Fprintf(x.stdout, "%s layer (%s):\n", l.Layer, version)
		var rows [][]string
		if word == "policy" {
			for _, r := range l.Rules {
				rows = append(rows, []string{strconv.Itoa(r.Position), r.ID, r.Effect, subjectText(r.SubjectKind, r.SubjectID), r.PackID, r.CommandPattern,
					dash(r.VersionRange), envRefText(r.Environment, r.EnvironmentID)})
			}
			table(x.stdout, "POS\tID\tEFFECT\tSUBJECT\tPACK\tCOMMAND\tVERSIONS\tENV", rows)
		} else {
			x.printEntries(l.Whitelist)
		}
		fmt.Fprintln(x.stdout)
	}
	if word == "whitelist" {
		for _, s := range v.Scopes {
			var tgts []string
			for _, t := range s.Targets {
				text := t.PackID + " " + t.TargetKind + " " + t.Pattern
				if t.ParentTarget != nil {
					text += " in " + *t.ParentTarget
				}
				tgts = append(tgts, text)
			}
			if len(tgts) == 0 {
				tgts = []string{"(no narrower than the whitelists)"}
			}
			fmt.Fprintf(x.stdout, "scope %s: targets %s; environment %s\n", s.ScopeID, strings.Join(tgts, ", "), envRefText(s.Environment, s.EnvironmentID))
		}
	}
	if len(v.Hidden) > 0 {
		fmt.Fprintf(x.stdout, "also applies, not shown to you: %s (tg simulate names a rule of theirs when it decides)\n", strings.Join(v.Hidden, ", "))
	}
	return exitOK
}
