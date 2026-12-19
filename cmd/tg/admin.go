package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/client"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

const adminUsage = `Usage: tg admin <noun> <verb> [flags]

  tenant list | show [<tenant>] | create --name N --kind team|department|individual --reason R
  member list | add <external-id> [--name N] [--role member|admin] --reason R | remove <person-id> --reason R
  member role <person-id> --role admin|member --reason R
  connection list | show <connection>
  connection add --pack P --host H [--name N] [--env E] [--backend-version V] [--require-exact-grammar] [--settings JSON]
                 [--credential C] --reason R
  connection update <connection> [--name N] [--host H] [--env E] [--backend-version V]
                    [--require-exact-grammar=true|false] [--settings JSON] [--credential C] [--enable] --reason R
  credential list | add --provider os_store|env_file|volume_store [--file PATH] --vars NAME[,NAME...] --reason R
  credential set <credential> <VARIABLE> --reason R      (the secret is read from standard input)
  credential remove <credential> --reason R
  connection disable <connection> --reason R
  pack list
  environment list [--all] | add --label L [--description D] [--production] --reason R
  environment label <env> --label NEW --reason R | describe <env> --description D --reason R
  environment production <env> --on|--off --reason R | move <env> --to N --reason R | retire <env> --reason R
  command list [--pack P] [--review-state new|changed|reviewed|removed]
  command enable|disable <pack> <path...> [--reason R]    (tenant administrators)
  command review <pack> <path...> [--reason R]            (platform administrators)
  policy list | show [--version N] | history
  policy rule add --effect allow|deny|approval --pack P --command PATTERN [--profile NAME | --subject tenant|person
                  --subject-id ID] [--env E] [--version-range R] [--argument-constraints JSON]
                  [--limits JSON] --reason R
  policy rule remove <rule-id> --reason R
  policy rule remove --effect allow|deny|approval --pack P --command PATTERN [--profile NAME | --subject tenant|person
                     --subject-id ID] [--env E] [--version-range R] --reason R
  policy rollback <version> --reason R
  policy export [--out FILE [--force]] [--name NAME] [--note TEXT]
  policy import --file FILE [--local MINE] --reason R [--dry-run] [--sha256 HEX] [--local-sha256 HEX] [--yes]
  policy test [--profile P] [--env E] [--scope ID] [--hint name=value]... [--] <command line>
  whitelist list | add --pack P --kind K --pattern PAT [--parent TARGET] [--profile NAME | --subject-tenant T] [--env E]
                 [--access read|write] --reason R
  whitelist remove <entry-id> --reason R
  whitelist remove --pack P --kind K --pattern PAT [--parent TARGET] [--profile NAME | --subject-tenant T] [--env E]
                   [--access read|write] --reason R
  profile list | show <profile> | create --name N [--description D] --reason R | disable <profile> --reason R
  execution list [--last N] [--pack P] [--command C] [--decision D] [--status S] [--person ID]
                 [--target T] [--since TIME|DURATION] [--until TIME]
  execution show <id>
  audit list [--all] [--last N]
  audit verify
  export status                                            (platform administrators)
  whoami

Every command takes --json, and --tenant <tenant> to act in a tenant other than
the selected one (TG_TENANT, else the default set by tg use). Every change needs
--reason with at least 8 characters, except command enable, disable and review,
where it is optional and any length up to 500 characters (D54). A <connection>
is its id or name. An <env> is an environment's id or its current label;
environment changes are for platform administrators.
A whitelist entry or scope target of a kind inside another (a Jira project,
Confluence space or page, in a site) names that site with --parent, or as the
fourth word of tg scope create --target; its pattern is one key or "*", which
also lets through a command that names no project or space. A write entry
(--access write) is accepted for any secondary kind (for example a Jira
project key or a Confluence page id) and names one key exactly; "*" only with
--platform and no --profile. It takes effect only when a write names that
kind. A write inside a site also needs a write entry for the site.
policy, whitelist and profile commands take --platform to work on the
platform's policy and profiles (platform administrators only); without it they
work on the selected tenant's. A policy change makes a new version; rollback
makes an earlier version current again. Every version gives its rules and
entries new ids, so to remove several from one list, remove each by value
(the flags it was added with; a flag left out matches only a rule or entry
without it, and two that match are refused) rather than by an id listed
before the last change.
A pack loaded after the core's first start has no rule in the platform's
policy, so all its commands are refused ("the platform policy does not
allow"); a platform administrator adds one with
tg admin policy rule add --platform --effect allow --pack P --command "*" --reason R.
A rule with --effect approval (D153) grants a write it names exactly, on the
condition that a person approves each run with tg approve; it never matches a
read or a wildcard (the answer warns "inert" when it names no write). Deny
beats approval, approval beats allow, and an approval at any layer makes the
run need approval. A team policy bundle never carries one.
tg admin <noun> --help prints the lines for that noun.
policy export writes the tenant's policy as a team policy bundle (to --out,
else standard output) and prints its sha256 on standard error. policy import
replaces the tenant's policy with a bundle's: it prints the plan (removals
first) and asks before it imports; --dry-run only prints the plan, --yes
imports without asking (for a script that has read it). --local adds your
own personal policy file to the team's: it can only add.
`

// Exit codes of admin commands.
const exitDeniedTenant = wire.ExitDenied // the tenant is not one the caller may use

// opts is a parsed command line: positional arguments and flag values.
type opts struct {
	pos  []string
	vals map[string]string
}

func (o *opts) has(name string) bool { _, ok := o.vals[name]; return ok }
func (o *opts) get(name string) string {
	return o.vals[name]
}

// parseOpts reads flags anywhere on the line. spec maps each flag name
// (without dashes) to true when it takes a value. A flag that takes no value
// may still be given as --name=false.
func parseOpts(args []string, spec map[string]bool) (*opts, error) {
	o := &opts{vals: map[string]string{}}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			o.pos = append(o.pos, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(a, "--") {
			o.pos = append(o.pos, a)
			continue
		}
		name, val, hasVal := strings.Cut(a[2:], "=")
		takesValue, known := spec[name]
		if !known {
			return nil, fmt.Errorf("unknown flag --%s", name)
		}
		if _, dup := o.vals[name]; dup {
			return nil, fmt.Errorf("--%s given twice", name)
		}
		switch {
		case takesValue && !hasVal:
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--%s needs a value", name)
			}
			i++
			val = args[i]
		case !takesValue && !hasVal:
			val = "true"
		case !takesValue && val != "true" && val != "false":
			return nil, fmt.Errorf("--%s takes true or false", name)
		}
		o.vals[name] = val
	}
	return o, nil
}

// adminCtx is one admin command being run.
type adminCtx struct {
	c      *client.Client
	o      *opts
	stdout io.Writer
	stderr io.Writer
	// deps are the terminal check and the prompter, as tg connect's; only
	// tg admin policy import asks a question. A test replaces them.
	deps connectDeps
}

func (x *adminCtx) json() bool { return x.o.get("json") == "true" }

// fail prints an error and returns the exit code for it.
func (x *adminCtx) fail(err error) int {
	fmt.Fprintf(x.stderr, "tg: %v\n", err)
	return adminExit(err)
}

// adminExit is the exit code for an admin command's error.
func adminExit(err error) int {
	var ae *client.APIError
	var sr *client.ScopeRefused
	switch {
	case errors.As(err, &sr):
		return wire.ExitDenied
	case errors.As(err, &ae) && (ae.Code == "tenant_not_found" || ae.Code == "forbidden" || ae.Code == "scope_forbidden" ||
		ae.Code == "command_not_allowed" || ae.Code == "caller_refused"):
		return exitDeniedTenant
	case errors.As(err, &ae):
		return exitFailed
	case client.IsUnavailable(err):
		return wire.ExitUnavailable
	}
	return exitFailed
}

func (x *adminCtx) usage(msg string) int {
	fmt.Fprintf(x.stderr, "tg: %s\n", msg)
	fmt.Fprint(x.stderr, adminUsage)
	return exitUsage
}

func (x *adminCtx) printJSON(v any) int {
	enc := json.NewEncoder(x.stdout)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return exitFailed
	}
	return exitOK
}

// printLines prints list items as JSON Lines, one object per line.
func printLines[T any](w io.Writer, items []T) int {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	for _, it := range items {
		if err := enc.Encode(it); err != nil {
			return exitFailed
		}
	}
	return exitOK
}

func (x *adminCtx) requireReason() (string, error) {
	r := strings.TrimSpace(x.o.get("reason"))
	if len(r) < 8 {
		return "", errors.New("--reason is required, with at least 8 characters")
	}
	return r, nil
}

// API shapes the CLI reads. Only the fields it prints are listed.
type tenantJSON struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Name      string    `json:"name"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

type meJSON struct {
	Person struct {
		ID              string `json:"id"`
		DisplayName     string `json:"display_name"`
		IsPlatformAdmin bool   `json:"is_platform_admin"`
		Status          string `json:"status"`
	} `json:"person"`
	Memberships []struct {
		Tenant tenantJSON `json:"tenant"`
		Role   string     `json:"role"`
		Since  time.Time  `json:"since"`
	} `json:"memberships"`
	DefaultTenantID  *string     `json:"default_tenant_id"`
	DefaultProfileID *string     `json:"default_profile_id"`
	SelectedTenant   *tenantJSON `json:"selected_tenant"`
	SelectedBy       *string     `json:"selected_by"`
	SelectedError    *string     `json:"selected_error"`
}

type pageJSON[T any] struct {
	Items      []T     `json:"items"`
	NextCursor *string `json:"next_cursor"`
}

// listAll fetches every page of a list (or up to max items when max > 0).
func listAll[T any](c *client.Client, path string, query url.Values, max int) ([]T, error) {
	var out []T
	for {
		q := url.Values{}
		for k, v := range query {
			q[k] = v
		}
		n := 200
		if max > 0 && max-len(out) < n {
			n = max - len(out)
		}
		q.Set("limit", strconv.Itoa(n))
		var p pageJSON[T]
		if err := c.API("GET", path+"?"+q.Encode(), nil, &p); err != nil {
			return nil, err
		}
		out = append(out, p.Items...)
		if p.NextCursor == nil || (max > 0 && len(out) >= max) {
			return out, nil
		}
		query = cloneWith(query, "cursor", *p.NextCursor)
	}
}

func cloneWith(v url.Values, key, val string) url.Values {
	out := url.Values{}
	for k, vs := range v {
		out[k] = vs
	}
	out.Set(key, val)
	return out
}

func (x *adminCtx) me() (*meJSON, error) {
	var me meJSON
	if err := x.c.API("GET", "/me", nil, &me); err != nil {
		return nil, err
	}
	return &me, nil
}

// tenant returns the selected tenant: --tenant, else TG_TENANT, else the
// person's default.
func (x *adminCtx) tenant() (*tenantJSON, error) {
	me, err := x.me()
	if err != nil {
		return nil, err
	}
	if me.SelectedTenant == nil {
		msg := "no tenant is selected"
		if me.SelectedError != nil {
			msg = *me.SelectedError
		}
		return nil, &client.APIError{Status: 404, Code: "tenant_not_found", Message: msg}
	}
	return me.SelectedTenant, nil
}

func tpath(t *tenantJSON, rest string) string { return "/tenants/" + url.PathEscape(t.ID) + rest }

func runAdmin(args []string, stdout, stderr io.Writer) int {
	return adminMain(args, stdout, stderr, realConnectDeps(stderr))
}

// adminMain is tg admin with the machine's terminal and prompter in deps.
func adminMain(args []string, stdout, stderr io.Writer, deps connectDeps) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprint(stdout, adminUsage)
		if len(args) == 0 {
			return exitUsage
		}
		return exitOK
	}
	noun, verb := args[0], ""
	rest := args[1:]
	// tg admin <noun> --help (or help, or --help after the verb): that
	// noun's lines of the usage, on standard output; nothing is sent to a
	// core.
	scan := rest
	if noun == "policy" && len(rest) > 1 && rest[0] == "test" {
		// The command line being tested may hold its own --help.
		scan = rest[:2]
	}
	for i, a := range scan {
		if a == "--" {
			break
		}
		if a == "--help" || a == "-h" || (i == 0 && a == "help") {
			if lines := nounUsage(noun); lines != "" {
				fmt.Fprint(stdout, lines)
				return exitOK
			}
			fmt.Fprintf(stderr, "tg: no admin command starts with %q\n", noun)
			fmt.Fprint(stderr, adminUsage)
			return exitUsage
		}
	}
	if noun != "whoami" {
		if len(rest) == 0 {
			fmt.Fprintf(stderr, "tg: admin %s needs a verb\n", noun)
			fmt.Fprint(stderr, adminUsage)
			return exitUsage
		}
		verb, rest = rest[0], rest[1:]
	}
	spec := map[string]bool{"json": false, "tenant": true, "reason": true}
	for k, v := range adminFlags[noun+" "+verb] {
		spec[k] = v
	}
	var o *opts
	var err error
	if noun+" "+verb == "policy test" {
		// The command line being tested has flags of its own.
		o, err = parseTestOpts(rest)
	} else {
		o, err = parseOpts(rest, spec)
	}
	if err != nil {
		fmt.Fprintf(stderr, "tg: %v\n", err)
		return exitUsage
	}
	if t := o.get("tenant"); t != "" {
		// The client sends TG_TENANT with every request; --tenant
		// replaces it for this command only.
		os.Setenv(wire.EnvTenant, t)
	}
	c, err := client.New()
	if err != nil {
		fmt.Fprintf(stderr, "tg: %v\n", err)
		return wire.ExitUnavailable
	}
	x := &adminCtx{c: c, o: o, stdout: stdout, stderr: stderr, deps: deps}
	h := adminCommands[noun+" "+verb]
	if noun == "whoami" {
		h = (*adminCtx).whoami
	}
	if h == nil {
		return x.usage(fmt.Sprintf("unknown admin command %q", strings.TrimSpace(noun+" "+verb)))
	}
	return h(x)
}

// nounUsage is the lines of adminUsage for one noun: each line that starts
// with the noun, and the more deeply indented lines that continue it, then
// the line on --json, --tenant and --reason. "" when no line starts with it.
func nounUsage(noun string) string {
	var out []string
	in := false
	for _, line := range strings.Split(adminUsage, "\n") {
		switch {
		case strings.HasPrefix(line, "  "+noun+" ") || line == "  "+noun:
			in = true
			out = append(out, line)
		case in && strings.HasPrefix(line, "    "):
			out = append(out, line)
		default:
			in = false
		}
	}
	if len(out) == 0 {
		return ""
	}
	return "Usage: tg admin " + noun + " <verb> [flags]\n\n" + strings.Join(out, "\n") +
		"\n\nEvery command takes --json, and --tenant <tenant> to act in a tenant other than the\nselected one. Every change needs --reason (tg admin --help says more).\n"
}

// adminFlags lists the flags of each command beyond --json, --tenant and
// --reason: true when the flag takes a value.
var adminFlags = map[string]map[string]bool{
	"tenant create":     {"name": true, "kind": true},
	"member add":        {"name": true, "role": true},
	"member role":       {"role": true},
	"connection add":    {"pack": true, "name": true, "host": true, "env": true, "backend-version": true, "require-exact-grammar": false, "settings": true, "credential": true},
	"connection update": {"name": true, "host": true, "env": true, "backend-version": true, "require-exact-grammar": false, "settings": true, "enable": false, "credential": true},
	"credential list":   {},
	"credential add":    {"provider": true, "file": true, "vars": true},
	"credential set":    {},
	"credential remove": {},
	"command list":      {"pack": true, "review-state": true},
	"execution list":    {"last": true, "pack": true, "command": true, "decision": true, "status": true, "person": true, "target": true, "since": true, "until": true},
	"audit list":        {"all": false, "last": true},

	"policy list":      {},
	"policy show":      {"platform": false, "version": true},
	"policy history":   {"platform": false},
	"policy rule":      {"platform": false, "effect": true, "pack": true, "command": true, "subject": true, "subject-id": true, "profile": true, "env": true, "version-range": true, "argument-constraints": true, "limits": true},
	"policy rollback":  {"platform": false},
	"policy export":    {"out": true, "force": false, "name": true, "note": true},
	"policy import":    {"file": true, "local": true, "dry-run": false, "sha256": true, "local-sha256": true, "yes": false},
	"whitelist list":   {"platform": false},
	"whitelist add":    {"platform": false, "pack": true, "kind": true, "pattern": true, "parent": true, "profile": true, "subject-tenant": true, "env": true, "access": true},
	"whitelist remove": {"platform": false, "pack": true, "kind": true, "pattern": true, "parent": true, "profile": true, "subject-tenant": true, "env": true, "access": true},
	"profile list":     {"platform": false},
	"profile show":     {"platform": false},
	"profile create":   {"platform": false, "name": true, "description": true},
	"profile disable":  {"platform": false},
	"command enable":   {},
	"command disable":  {},
	"command review":   {},

	"environment list":       {"all": false},
	"environment add":        {"label": true, "description": true, "production": false},
	"environment label":      {"label": true},
	"environment describe":   {"description": true},
	"environment production": {"on": false, "off": false},
	"environment move":       {"to": true},
	"environment retire":     {},
}

var adminCommands = map[string]func(*adminCtx) int{
	"tenant list":        (*adminCtx).tenantList,
	"tenant show":        (*adminCtx).tenantShow,
	"tenant create":      (*adminCtx).tenantCreate,
	"member list":        (*adminCtx).memberList,
	"member add":         (*adminCtx).memberAdd,
	"member remove":      (*adminCtx).memberRemove,
	"member role":        (*adminCtx).memberRole,
	"connection list":    (*adminCtx).connectionList,
	"connection show":    (*adminCtx).connectionShow,
	"connection add":     (*adminCtx).connectionAdd,
	"connection update":  (*adminCtx).connectionUpdate,
	"connection disable": (*adminCtx).connectionDisable,
	"credential list":    (*adminCtx).credentialList,
	"credential add":     (*adminCtx).credentialAdd,
	"credential set":     (*adminCtx).credentialSet,
	"credential remove":  (*adminCtx).credentialRemove,
	"pack list":          (*adminCtx).packList,
	"command list":       (*adminCtx).commandList,
	"execution list":     (*adminCtx).executionList,
	"execution show":     (*adminCtx).executionShow,
	"audit list":         (*adminCtx).auditList,
	"audit verify":       (*adminCtx).auditVerify,
	"export status":      (*adminCtx).exportStatus,
	"policy list":        (*adminCtx).policyList,
	"policy show":        (*adminCtx).policyShow,
	"policy history":     (*adminCtx).policyHistory,
	"policy rule":        (*adminCtx).policyRule,
	"policy rollback":    (*adminCtx).policyRollback,
	"policy export":      (*adminCtx).policyExport,
	"policy import":      (*adminCtx).policyImport,
	"policy test":        (*adminCtx).policyTest,
	"whitelist list":     (*adminCtx).whitelistList,
	"whitelist add":      (*adminCtx).whitelistAdd,
	"whitelist remove":   (*adminCtx).whitelistRemove,
	"profile list":       (*adminCtx).profileList,
	"profile show":       (*adminCtx).profileShow,
	"profile create":     (*adminCtx).profileCreate,
	"profile disable":    (*adminCtx).profileDisable,
	"command enable":     (*adminCtx).commandEnable,
	"command disable":    (*adminCtx).commandDisable,
	"command review":     (*adminCtx).commandReview,

	"environment list":       (*adminCtx).environmentList,
	"environment add":        (*adminCtx).environmentAdd,
	"environment label":      (*adminCtx).environmentLabel,
	"environment describe":   (*adminCtx).environmentDescribe,
	"environment production": (*adminCtx).environmentProduction,
	"environment move":       (*adminCtx).environmentMove,
	"environment retire":     (*adminCtx).environmentRetire,
}

func (x *adminCtx) noArgs(n int) bool { return len(x.o.pos) <= n }

func table(w io.Writer, header string, rows [][]string) {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, header)
	for _, r := range rows {
		fmt.Fprintln(tw, strings.Join(r, "\t"))
	}
	tw.Flush()
}

func dash(s *string) string {
	if s == nil || *s == "" {
		return "-"
	}
	return *s
}

func localTime(t time.Time) string { return t.Local().Format(time.DateTime) }

// ---- whoami and use ----

func (x *adminCtx) whoami() int {
	if !x.noArgs(0) {
		return x.usage("whoami takes no arguments")
	}
	me, err := x.me()
	if err != nil {
		return x.fail(err)
	}
	if x.json() {
		return x.printJSON(me)
	}
	role := "person"
	if me.Person.IsPlatformAdmin {
		role = "platform administrator"
	}
	fmt.Fprintf(x.stdout, "person:   %s (%s), %s\n", me.Person.DisplayName, me.Person.ID, role)
	switch {
	case me.SelectedTenant != nil:
		fmt.Fprintf(x.stdout, "selected: %s (%s), by %s\n", me.SelectedTenant.Name, me.SelectedTenant.ID, dash(me.SelectedBy))
	case me.SelectedError != nil:
		fmt.Fprintf(x.stdout, "selected: none: %s\n", *me.SelectedError)
	}
	var rows [][]string
	for _, m := range me.Memberships {
		def := ""
		if me.DefaultTenantID != nil && *me.DefaultTenantID == m.Tenant.ID {
			def = "default"
		}
		rows = append(rows, []string{m.Tenant.Name, m.Tenant.ID, m.Tenant.Kind, m.Role, def})
	}
	fmt.Fprintln(x.stdout)
	table(x.stdout, "TENANT\tID\tKIND\tROLE\t", rows)
	return exitOK
}

// runUse handles `tg use [<tenant>] [--profile <name> | --no-profile]`. A new
// default tenant clears the stored profile; --profile then sets one for it.
func runUse(args []string, stdout, stderr io.Writer) int {
	o, err := parseOpts(args, map[string]bool{"json": false, "reason": true, "profile": true, "no-profile": false})
	if err != nil || len(o.pos) > 1 || (o.has("profile") && o.get("no-profile") == "true") {
		fmt.Fprintln(stderr, "tg: usage: tg use [<tenant>] [--profile <name> | --no-profile] [--json]")
		return exitUsage
	}
	c, err := client.New()
	if err != nil {
		fmt.Fprintf(stderr, "tg: %v\n", err)
		return wire.ExitUnavailable
	}
	x := &adminCtx{c: c, o: o, stdout: stdout, stderr: stderr}
	changed := false
	if len(o.pos) == 1 {
		var t tenantJSON
		body := map[string]string{"tenant": o.pos[0], "reason": o.get("reason")}
		if err := c.API("PUT", "/me/default-tenant", body, &t); err != nil {
			return x.fail(err)
		}
		changed = true
		if v := os.Getenv(wire.EnvTenant); v != "" {
			fmt.Fprintf(stderr, "tg: %s=%s is set in this shell and overrides the default\n", wire.EnvTenant, v)
		}
	}
	if o.has("profile") || o.get("no-profile") == "true" {
		body := map[string]string{"profile": o.get("profile"), "reason": o.get("reason")}
		if err := c.API("PUT", "/me/default-profile", body, nil); err != nil {
			return x.fail(err)
		}
		changed = true
		if v := os.Getenv(wire.EnvProfile); v != "" {
			fmt.Fprintf(stderr, "tg: %s=%s is set in this shell and overrides the stored profile\n", wire.EnvProfile, v)
		}
	}
	me, err := x.me()
	if err != nil {
		return x.fail(err)
	}
	var def *tenantJSON
	for _, m := range me.Memberships {
		if me.DefaultTenantID != nil && *me.DefaultTenantID == m.Tenant.ID {
			t := m.Tenant
			def = &t
		}
	}
	var prof *profileJSON
	if me.DefaultProfileID != nil && def != nil {
		if p, err := x.profileByRef(tpath(def, ""), *me.DefaultProfileID); err == nil {
			prof = p
		}
	}
	if x.json() {
		return x.printJSON(map[string]any{"default_tenant": def, "default_profile": prof, "selected_tenant": me.SelectedTenant, "selected_by": me.SelectedBy})
	}
	if def == nil {
		fmt.Fprintln(stdout, "no default tenant; choose one with tg use <tenant>")
	} else {
		fmt.Fprintf(stdout, "default tenant: %s (%s)\n", def.Name, def.ID)
	}
	switch {
	case prof != nil:
		fmt.Fprintf(stdout, "profile: %s (%s), in the default tenant when %s is not set\n", prof.Name, prof.ID, wire.EnvProfile)
	case me.DefaultProfileID != nil:
		fmt.Fprintf(stdout, "profile: %s (no longer available; run tg use --no-profile)\n", *me.DefaultProfileID)
	default:
		fmt.Fprintln(stdout, "profile: none")
	}
	if !changed {
		if me.SelectedBy != nil && *me.SelectedBy == "header" && me.SelectedTenant != nil {
			fmt.Fprintf(stdout, "%s overrides it in this shell: %s (%s)\n", wire.EnvTenant, me.SelectedTenant.Name, me.SelectedTenant.ID)
		} else if me.SelectedError != nil {
			fmt.Fprintf(stdout, "%s\n", *me.SelectedError)
		}
	}
	return exitOK
}

// ---- tenants ----

func (x *adminCtx) tenantList() int {
	if !x.noArgs(0) {
		return x.usage("tenant list takes no arguments")
	}
	items, err := listAll[tenantJSON](x.c, "/tenants", url.Values{}, 0)
	if err != nil {
		return x.fail(err)
	}
	if x.json() {
		return printLines(x.stdout, items)
	}
	var rows [][]string
	for _, t := range items {
		rows = append(rows, []string{t.ID, t.Name, t.Kind, t.Status, localTime(t.CreatedAt)})
	}
	table(x.stdout, "ID\tNAME\tKIND\tSTATUS\tCREATED", rows)
	return exitOK
}

func (x *adminCtx) tenantShow() int {
	if !x.noArgs(1) {
		return x.usage("tenant show takes at most one tenant")
	}
	if len(x.o.pos) == 1 {
		os.Setenv(wire.EnvTenant, x.o.pos[0])
	}
	t, err := x.tenant()
	if err != nil {
		return x.fail(err)
	}
	var full tenantJSON
	if err := x.c.API("GET", tpath(t, ""), nil, &full); err != nil {
		return x.fail(err)
	}
	if x.json() {
		return x.printJSON(full)
	}
	fmt.Fprintf(x.stdout, "id:      %s\nname:    %s\nkind:    %s\nstatus:  %s\ncreated: %s\n", full.ID, full.Name, full.Kind, full.Status, localTime(full.CreatedAt))
	return exitOK
}

func (x *adminCtx) tenantCreate() int {
	if !x.noArgs(0) {
		return x.usage("tenant create takes flags only")
	}
	reason, err := x.requireReason()
	if err != nil {
		return x.usage(err.Error())
	}
	var t tenantJSON
	body := map[string]string{"name": x.o.get("name"), "kind": x.o.get("kind"), "reason": reason}
	if err := x.c.API("POST", "/tenants", body, &t); err != nil {
		return x.fail(err)
	}
	if x.json() {
		return x.printJSON(t)
	}
	fmt.Fprintf(x.stdout, "created tenant %s (%s)\n", t.Name, t.ID)
	return exitOK
}

// ---- members ----

type memberJSON struct {
	ID              string     `json:"id"`
	DisplayName     string     `json:"display_name"`
	ExternalID      string     `json:"external_id"`
	IsPlatformAdmin bool       `json:"is_platform_admin"`
	Status          string     `json:"status"`
	Role            string     `json:"role"`
	Since           time.Time  `json:"since"`
	Until           *time.Time `json:"until"`
}

func (x *adminCtx) memberList() int {
	if !x.noArgs(0) {
		return x.usage("member list takes no arguments")
	}
	t, err := x.tenant()
	if err != nil {
		return x.fail(err)
	}
	items, err := listAll[memberJSON](x.c, tpath(t, "/people"), url.Values{}, 0)
	if err != nil {
		return x.fail(err)
	}
	if x.json() {
		return printLines(x.stdout, items)
	}
	var rows [][]string
	for _, m := range items {
		rows = append(rows, []string{m.ID, m.DisplayName, m.Role, m.Status, localTime(m.Since)})
	}
	table(x.stdout, "PERSON_ID\tNAME\tROLE\tSTATUS\tSINCE", rows)
	return exitOK
}

func (x *adminCtx) memberAdd() int {
	if len(x.o.pos) != 1 {
		return x.usage("member add takes one external id")
	}
	reason, err := x.requireReason()
	if err != nil {
		return x.usage(err.Error())
	}
	t, err := x.tenant()
	if err != nil {
		return x.fail(err)
	}
	var m memberJSON
	body := map[string]string{"external_id": x.o.pos[0], "display_name": x.o.get("name"), "role": x.o.get("role"), "reason": reason}
	if err := x.c.API("POST", tpath(t, "/people"), body, &m); err != nil {
		return x.fail(err)
	}
	if x.json() {
		return x.printJSON(m)
	}
	fmt.Fprintf(x.stdout, "added %s (%s) to %s as %s\n", m.DisplayName, m.ID, t.Name, m.Role)
	return exitOK
}

func (x *adminCtx) memberRemove() int {
	if len(x.o.pos) != 1 {
		return x.usage("member remove takes one person id")
	}
	reason, err := x.requireReason()
	if err != nil {
		return x.usage(err.Error())
	}
	t, err := x.tenant()
	if err != nil {
		return x.fail(err)
	}
	var m memberJSON
	if err := x.c.API("POST", tpath(t, "/people/"+url.PathEscape(x.o.pos[0])+"/remove"), map[string]string{"reason": reason}, &m); err != nil {
		return x.memberFail(err)
	}
	if x.json() {
		return x.printJSON(m)
	}
	fmt.Fprintf(x.stdout, "removed %s (%s) from %s\n", m.DisplayName, m.ID, t.Name)
	return exitOK
}

// memberRole makes a current member an administrator, or an administrator a
// member (D78), through the same route as the admin UI's People page.
func (x *adminCtx) memberRole() int {
	if len(x.o.pos) != 1 {
		return x.usage("member role takes one person id")
	}
	role := x.o.get("role")
	if role != "admin" && role != "member" {
		return x.usage("member role needs --role admin or --role member")
	}
	reason, err := x.requireReason()
	if err != nil {
		return x.usage(err.Error())
	}
	t, err := x.tenant()
	if err != nil {
		return x.fail(err)
	}
	var m memberJSON
	body := map[string]string{"role": role, "reason": reason}
	if err := x.c.API("PUT", tpath(t, "/people/"+url.PathEscape(x.o.pos[0])+"/role"), body, &m); err != nil {
		return x.memberFail(err)
	}
	if x.json() {
		return x.printJSON(m)
	}
	fmt.Fprintf(x.stdout, "%s (%s) is now %s of %s\n", m.DisplayName, m.ID, roleWords(m.Role), t.Name)
	return exitOK
}

func roleWords(role string) string {
	if role == "admin" {
		return "an administrator"
	}
	return "a member"
}

// memberFail is fail with a next step for the refusals a member change
// meets: the core keeps at least one administrator in every tenant.
func (x *adminCtx) memberFail(err error) int {
	code := x.fail(err)
	var ae *client.APIError
	if errors.As(err, &ae) && ae.Code == "last_admin" {
		fmt.Fprintln(x.stderr, "tg: a tenant always keeps one administrator: make someone else an administrator first (tg admin member role <person-id> --role admin)")
	}
	return code
}

// ---- connections ----

type connectionJSON struct {
	ID                  string          `json:"id"`
	TenantID            string          `json:"tenant_id"`
	PackID              string          `json:"pack_id"`
	EnvironmentID       *string         `json:"environment_id"`
	Environment         *envRefJSON     `json:"environment"`
	Name                string          `json:"name"`
	UpstreamURL         string          `json:"upstream_url"`
	CredentialRefID     string          `json:"credential_ref_id"`
	BackendVersionID    *string         `json:"backend_version_id"`
	RequireExactGrammar bool            `json:"require_exact_grammar"`
	Settings            json.RawMessage `json:"settings"`
	Status              string          `json:"status"`
	LastHealthStatus    string          `json:"last_health_status"`
	CreatedAt           time.Time       `json:"created_at"`
}

func (x *adminCtx) connections(t *tenantJSON) ([]connectionJSON, error) {
	return listAll[connectionJSON](x.c, tpath(t, "/connections"), url.Values{}, 0)
}

// envName is how a connection's environment is printed: its label (D83),
// " (retired)" after a retired one's, from the reference the core sends
// beside the id; "-" for none. --json output keeps the id and the reference.
func envName(c *connectionJSON) string {
	return envRefText(c.Environment, c.EnvironmentID)
}

// connectionID resolves a connection's id or name.
func (x *adminCtx) connectionID(t *tenantJSON, ref string) (string, error) {
	conns, err := x.connections(t)
	if err != nil {
		return "", err
	}
	for _, c := range conns {
		if c.ID == ref {
			return c.ID, nil
		}
	}
	for _, c := range conns {
		if c.Name == ref {
			return c.ID, nil
		}
	}
	return "", &client.APIError{Status: 404, Code: "connection_not_found", Message: fmt.Sprintf("tenant %s has no connection %q", t.Name, ref)}
}

func (x *adminCtx) connectionList() int {
	if !x.noArgs(0) {
		return x.usage("connection list takes no arguments")
	}
	t, err := x.tenant()
	if err != nil {
		return x.fail(err)
	}
	items, err := x.connections(t)
	if err != nil {
		return x.fail(err)
	}
	if x.json() {
		return printLines(x.stdout, items)
	}
	var rows [][]string
	for _, c := range items {
		rows = append(rows, []string{c.ID, c.Name, c.PackID, envName(&c), c.UpstreamURL, dash(c.BackendVersionID), c.Status})
	}
	table(x.stdout, "ID\tNAME\tPACK\tENV\tHOST\tBACKEND_VERSION\tSTATUS", rows)
	return exitOK
}

func (x *adminCtx) printConnection(t *tenantJSON, c *connectionJSON) int {
	if x.json() {
		return x.printJSON(c)
	}
	fmt.Fprintf(x.stdout, "id:                    %s\nname:                  %s\npack:                  %s\nenvironment:           %s\nhost:                  %s\nbackend version:       %s\nrequire exact grammar: %t\nsettings:              %s\nstatus:                %s\nhealth:                %s\ncreated:               %s\n",
		c.ID, c.Name, c.PackID, envName(c), c.UpstreamURL, dash(c.BackendVersionID), c.RequireExactGrammar, string(c.Settings),
		c.Status, c.LastHealthStatus, localTime(c.CreatedAt))
	return exitOK
}

func (x *adminCtx) connectionShow() int {
	if len(x.o.pos) != 1 {
		return x.usage("connection show takes one connection")
	}
	t, err := x.tenant()
	if err != nil {
		return x.fail(err)
	}
	id, err := x.connectionID(t, x.o.pos[0])
	if err != nil {
		return x.fail(err)
	}
	var c connectionJSON
	if err := x.c.API("GET", tpath(t, "/connections/"+url.PathEscape(id)), nil, &c); err != nil {
		return x.fail(err)
	}
	return x.printConnection(t, &c)
}

// connectionBody builds the JSON body from the flags that were given.
func (x *adminCtx) connectionBody(reason string) (map[string]any, error) {
	body := map[string]any{"reason": reason}
	for flag, field := range map[string]string{"name": "name", "host": "upstream_url", "env": "environment_id", "backend-version": "backend_version_id", "pack": "pack_id", "credential": "credential_ref_id"} {
		if x.o.has(flag) {
			body[field] = x.o.get(flag)
		}
	}
	if x.o.has("require-exact-grammar") {
		body["require_exact_grammar"] = x.o.get("require-exact-grammar") == "true"
	}
	if x.o.has("settings") {
		raw := json.RawMessage(x.o.get("settings"))
		if !json.Valid(raw) {
			return nil, errors.New("--settings must be a JSON object")
		}
		body["settings"] = raw
	}
	return body, nil
}

func (x *adminCtx) connectionAdd() int {
	if !x.noArgs(0) {
		return x.usage("connection add takes flags only")
	}
	reason, err := x.requireReason()
	if err != nil {
		return x.usage(err.Error())
	}
	if x.o.get("pack") == "" || x.o.get("host") == "" {
		return x.usage("connection add needs --pack and --host")
	}
	if !x.o.has("name") {
		x.o.vals["name"] = x.o.get("pack")
	}
	body, err := x.connectionBody(reason)
	if err != nil {
		return x.usage(err.Error())
	}
	t, err := x.tenant()
	if err != nil {
		return x.fail(err)
	}
	var c connectionJSON
	if err := x.c.API("POST", tpath(t, "/connections"), body, &c); err != nil {
		return x.fail(err)
	}
	code := x.printConnection(t, &c)
	if !x.o.has("backend-version") && !x.json() {
		x.printPickedVersion(t, &c)
	}
	return code
}

// printPickedVersion says which backend version the core pinned when
// connection add named none: the host's, or, when the core has no copy of
// its own, the newest installed tool store version the grammar accepts.
// Nothing is printed when the version cannot be read.
func (x *adminCtx) printPickedVersion(t *tenantJSON, c *connectionJSON) {
	if c.BackendVersionID == nil || *c.BackendVersionID == "" {
		return
	}
	items, err := listAll[integrationJSON](x.c, tpath(t, "/integrations"), url.Values{}, 0)
	if err != nil {
		return
	}
	for _, it := range items {
		if it.Pack.ID != c.PackID {
			continue
		}
		for _, v := range it.BackendVersions {
			if v.ID != *c.BackendVersionID {
				continue
			}
			switch v.Origin {
			case "store":
				fmt.Fprintf(x.stdout, "picked: %s %s from the tool store, the newest installed version its grammar accepts (no --backend-version given, and the core has no host copy of %s)\n",
					c.PackID, v.Version, c.PackID)
			default:
				fmt.Fprintf(x.stdout, "picked: %s %s, the core's host copy (no --backend-version given)\n", c.PackID, v.Version)
			}
			return
		}
	}
}

func (x *adminCtx) connectionUpdate() int {
	if len(x.o.pos) != 1 {
		return x.usage("connection update takes one connection")
	}
	reason, err := x.requireReason()
	if err != nil {
		return x.usage(err.Error())
	}
	body, err := x.connectionBody(reason)
	if err != nil {
		return x.usage(err.Error())
	}
	if x.o.get("enable") == "true" {
		body["status"] = "active"
	}
	t, err := x.tenant()
	if err != nil {
		return x.fail(err)
	}
	id, err := x.connectionID(t, x.o.pos[0])
	if err != nil {
		return x.fail(err)
	}
	var c connectionJSON
	if err := x.c.API("PATCH", tpath(t, "/connections/"+url.PathEscape(id)), body, &c); err != nil {
		return x.fail(err)
	}
	return x.printConnection(t, &c)
}

func (x *adminCtx) connectionDisable() int {
	if len(x.o.pos) != 1 {
		return x.usage("connection disable takes one connection")
	}
	reason, err := x.requireReason()
	if err != nil {
		return x.usage(err.Error())
	}
	t, err := x.tenant()
	if err != nil {
		return x.fail(err)
	}
	id, err := x.connectionID(t, x.o.pos[0])
	if err != nil {
		return x.fail(err)
	}
	var c connectionJSON
	if err := x.c.API("POST", tpath(t, "/connections/"+url.PathEscape(id)+"/disable"), map[string]string{"reason": reason}, &c); err != nil {
		return x.fail(err)
	}
	return x.printConnection(t, &c)
}

// ---- catalog ----

type integrationJSON struct {
	Pack struct {
		ID          string   `json:"id"`
		AdapterKind string   `json:"adapter_kind"`
		Title       string   `json:"title"`
		TargetKinds []string `json:"target_kinds"`
		// HostTarget is set for a pack whose connection host is a target:
		// it may have several connections in one environment, one per
		// host (host-target routing).
		HostTarget *string `json:"host_target"`
	} `json:"pack"`
	BackendVersions []struct {
		ID      string `json:"id"`
		Version string `json:"version"`
		Origin  string `json:"origin"`
		Status  string `json:"status"`
	} `json:"backend_versions"`
	Connections  []connectionJSON `json:"connections"`
	CommandCount int              `json:"command_count"`
}

func (x *adminCtx) packList() int {
	if !x.noArgs(0) {
		return x.usage("pack list takes no arguments")
	}
	t, err := x.tenant()
	if err != nil {
		return x.fail(err)
	}
	var raw []json.RawMessage
	if raw, err = listAll[json.RawMessage](x.c, tpath(t, "/integrations"), url.Values{}, 0); err != nil {
		return x.fail(err)
	}
	if x.json() {
		return printLines(x.stdout, raw)
	}
	for i, r := range raw {
		var it integrationJSON
		if err := json.Unmarshal(r, &it); err != nil {
			return x.fail(err)
		}
		if i > 0 {
			fmt.Fprintln(x.stdout)
		}
		fmt.Fprintf(x.stdout, "%s  %s  adapter=%s  commands=%d  connections in %s=%d\n", it.Pack.ID, it.Pack.Title, it.Pack.AdapterKind,
			it.CommandCount, t.Name, len(it.Connections))
		var rows [][]string
		for _, v := range it.BackendVersions {
			rows = append(rows, []string{"  " + v.ID, v.Version, v.Origin, v.Status})
		}
		if len(rows) > 0 {
			table(x.stdout, "  BACKEND_VERSION\tVERSION\tORIGIN\tSTATUS", rows)
		}
	}
	return exitOK
}

type commandJSON struct {
	ID          string `json:"id"`
	PackID      string `json:"pack_id"`
	Path        string `json:"path"`
	Operation   string `json:"operation"`
	Risk        string `json:"risk"`
	ReviewState string `json:"review_state"`
	Description string `json:"description"`
}

func (x *adminCtx) commandList() int {
	if !x.noArgs(0) {
		return x.usage("command list takes no arguments")
	}
	t, err := x.tenant()
	if err != nil {
		return x.fail(err)
	}
	q := url.Values{}
	if v := x.o.get("pack"); v != "" {
		q.Set("pack_id", v)
	}
	if v := x.o.get("review-state"); v != "" {
		q.Set("review_state", v)
	}
	if x.json() {
		raw, err := listAll[json.RawMessage](x.c, tpath(t, "/commands"), q, 0)
		if err != nil {
			return x.fail(err)
		}
		return printLines(x.stdout, raw)
	}
	items, err := listAll[commandJSON](x.c, tpath(t, "/commands"), q, 0)
	if err != nil {
		return x.fail(err)
	}
	var rows [][]string
	for _, c := range items {
		rows = append(rows, []string{c.PackID, c.Path, c.Operation, c.Risk, c.ReviewState, c.Description})
	}
	table(x.stdout, "PACK\tPATH\tOPERATION\tRISK\tREVIEW\tDESCRIPTION", rows)
	return exitOK
}

// ---- executions ----

type executionJSON struct {
	ID          string  `json:"id"`
	PersonID    *string `json:"person_id"`
	PackID      *string `json:"pack_id"`
	CommandPath *string `json:"command_path"`
	Target      *string `json:"target"`
	// The secondary target (D56): a project or space inside the target.
	SecondaryKind   *string   `json:"secondary_target_kind"`
	SecondaryTarget *string   `json:"secondary_target"`
	Decision        string    `json:"decision"`
	DecisionSource  string    `json:"decision_source"`
	DecisionReason  string    `json:"decision_reason"`
	Status          string    `json:"status"`
	ExitCode        int       `json:"exit_code"`
	StartedAt       time.Time `json:"started_at"`
	GatewayMS       int64     `json:"gateway_ms"`
	BackendMS       int64     `json:"backend_ms"`
	Truncated       bool      `json:"truncated"`
	Error           *string   `json:"error"`
	// ResultRef is what a write made (D146), such as group/project!42.
	ResultRef *string `json:"result_ref"`
}

// timeFlag reads an ISO 8601 time, or a duration meaning that long ago.
func timeFlag(v string) (string, error) {
	if d, err := time.ParseDuration(v); err == nil {
		return time.Now().Add(-d).UTC().Format(time.RFC3339Nano), nil
	}
	if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
		return t.UTC().Format(time.RFC3339Nano), nil
	}
	return "", fmt.Errorf("%q is not a time such as 2025-01-28T10:00:00Z or a duration such as 2h", v)
}

func (x *adminCtx) executionList() int {
	if !x.noArgs(0) {
		return x.usage("execution list takes no arguments")
	}
	last := 20
	if v := x.o.get("last"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return x.usage("--last must be a positive number")
		}
		last = n
	}
	q := url.Values{}
	for flag, param := range map[string]string{"pack": "pack_id", "command": "command_path", "decision": "decision", "status": "status", "person": "person_id", "target": "target"} {
		if v := x.o.get(flag); v != "" {
			q.Set(param, v)
		}
	}
	for flag, param := range map[string]string{"since": "started_after", "until": "started_before"} {
		if v := x.o.get(flag); v != "" {
			t, err := timeFlag(v)
			if err != nil {
				return x.usage(err.Error())
			}
			q.Set(param, t)
		}
	}
	t, err := x.tenant()
	if err != nil {
		return x.fail(err)
	}
	raw, err := listAll[json.RawMessage](x.c, tpath(t, "/executions"), q, last)
	if err != nil {
		return x.fail(err)
	}
	return x.printExecutions(raw)
}

// printExecutions prints executions as the API lists them, newest first:
// oldest first, like a log, or as JSON Lines.
func (x *adminCtx) printExecutions(raw []json.RawMessage) int {
	// Newest first from the API; printed oldest first, like a log.
	for i, j := 0, len(raw)-1; i < j; i, j = i+1, j-1 {
		raw[i], raw[j] = raw[j], raw[i]
	}
	if x.json() {
		return printLines(x.stdout, raw)
	}
	if len(raw) == 0 {
		fmt.Fprintln(x.stdout, "no executions recorded")
		return exitOK
	}
	var rows [][]string
	for _, r := range raw {
		var e executionJSON
		if err := json.Unmarshal(r, &e); err != nil {
			return x.fail(err)
		}
		cmd := strings.TrimSpace(dash(e.PackID) + " " + dash(e.CommandPath))
		reason := e.DecisionReason
		if e.Error != nil && *e.Error != "" {
			reason += " (" + *e.Error + ")"
		}
		if e.Truncated {
			reason += " [truncated]"
		}
		if e.ResultRef != nil && *e.ResultRef != "" {
			// What a write made (D146).
			reason += " [made " + *e.ResultRef + "]"
		}
		target := dash(e.Target)
		if e.SecondaryKind != nil && e.SecondaryTarget != nil {
			target += " " + *e.SecondaryKind + " " + *e.SecondaryTarget
		}
		rows = append(rows, []string{localTime(e.StartedAt), e.Decision, strconv.Itoa(e.ExitCode), e.Status, cmd, target,
			strconv.FormatInt(e.GatewayMS, 10), strconv.FormatInt(e.BackendMS, 10), e.ID, reason})
	}
	table(x.stdout, "TIME\tDECISION\tEXIT\tSTATUS\tCOMMAND\tTARGET\tGATEWAY_MS\tBACKEND_MS\tID\tREASON", rows)
	return exitOK
}

func (x *adminCtx) executionShow() int {
	if len(x.o.pos) != 1 {
		return x.usage("execution show takes one id")
	}
	t, err := x.tenant()
	if err != nil {
		return x.fail(err)
	}
	var raw json.RawMessage
	if err := x.c.API("GET", tpath(t, "/executions/"+url.PathEscape(x.o.pos[0])), nil, &raw); err != nil {
		return x.fail(err)
	}
	if x.json() {
		return x.printJSON(raw)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		return x.fail(err)
	}
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	tw := tabwriter.NewWriter(x.stdout, 0, 4, 2, ' ', 0)
	for _, k := range keys {
		v := fields[k]
		switch v.(type) {
		case map[string]any, []any:
			data, _ := json.Marshal(v)
			v = string(data)
		case nil:
			v = "-"
		}
		fmt.Fprintf(tw, "%s:\t%v\n", k, v)
	}
	tw.Flush()
	return exitOK
}

// ---- audit ----

type auditJSON struct {
	Seq           int64     `json:"seq"`
	TenantID      *string   `json:"tenant_id"`
	ActorPersonID *string   `json:"actor_person_id"`
	Action        string    `json:"action"`
	ObjectKind    string    `json:"object_kind"`
	ObjectID      string    `json:"object_id"`
	Reason        string    `json:"reason"`
	At            time.Time `json:"at"`
}

func (x *adminCtx) auditList() int {
	if !x.noArgs(0) {
		return x.usage("audit list takes no arguments")
	}
	last := 50
	if v := x.o.get("last"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return x.usage("--last must be a positive number")
		}
		last = n
	}
	path := "/audit-events"
	if x.o.get("all") != "true" {
		t, err := x.tenant()
		if err != nil {
			return x.fail(err)
		}
		path = tpath(t, "/audit-events")
	}
	raw, err := listAll[json.RawMessage](x.c, path, url.Values{}, last)
	if err != nil {
		return x.fail(err)
	}
	if x.json() {
		return printLines(x.stdout, raw)
	}
	var rows [][]string
	for _, r := range raw {
		var e auditJSON
		if err := json.Unmarshal(r, &e); err != nil {
			return x.fail(err)
		}
		rows = append(rows, []string{strconv.FormatInt(e.Seq, 10), localTime(e.At), e.Action, e.ObjectKind + " " + e.ObjectID,
			dash(e.ActorPersonID), dash(e.TenantID), e.Reason})
	}
	table(x.stdout, "SEQ\tTIME\tACTION\tOBJECT\tACTOR\tTENANT\tREASON", rows)
	return exitOK
}

func (x *adminCtx) auditVerify() int {
	if !x.noArgs(0) {
		return x.usage("audit verify takes no arguments")
	}
	var res struct {
		Checked  int64  `json:"checked"`
		OK       bool   `json:"ok"`
		BreakSeq int64  `json:"break_seq"`
		Problem  string `json:"problem"`
		LastSeq  int64  `json:"last_seq"`
		LastHash string `json:"last_hash"`
	}
	if err := x.c.API("GET", "/audit-events/verify", nil, &res); err != nil {
		return x.fail(err)
	}
	code := exitOK
	if !res.OK {
		code = exitFailed
	}
	if x.json() {
		x.printJSON(res)
		return code
	}
	if res.OK {
		fmt.Fprintf(x.stdout, "audit chain intact: %d events, last seq %d, last hash %s\n", res.Checked, res.LastSeq, res.LastHash)
	} else {
		fmt.Fprintf(x.stdout, "audit chain broken at seq %d: %s (%d events read)\n", res.BreakSeq, res.Problem, res.Checked)
	}
	return code
}

// exportStatus prints where the OpenTelemetry export stands (D107): GET
// /platform/export/status, platform administrators only.
func (x *adminCtx) exportStatus() int {
	if !x.noArgs(0) {
		return x.usage("export status takes no arguments")
	}
	var res struct {
		Configured bool    `json:"configured"`
		Endpoint   *string `json:"endpoint"`
		Streams    []struct {
			Stream         string     `json:"stream"`
			TenantID       *string    `json:"tenant_id"`
			TenantName     *string    `json:"tenant_name"`
			EnabledAt      time.Time  `json:"enabled_at"`
			Position       int64      `json:"position"`
			Waiting        int64      `json:"waiting"`
			LastSuccessAt  *time.Time `json:"last_success_at"`
			LastError      *string    `json:"last_error"`
			LastErrorAt    *time.Time `json:"last_error_at"`
			SkippedBatches int64      `json:"skipped_batches"`
		} `json:"streams"`
	}
	if err := x.c.API("GET", "/platform/export/status", nil, &res); err != nil {
		return x.fail(err)
	}
	if x.json() {
		return x.printJSON(res)
	}
	if res.Configured {
		fmt.Fprintf(x.stdout, "export: on, to %s\n", printable(dash(res.Endpoint)))
	} else {
		fmt.Fprintln(x.stdout, "export: off (config.yaml has no export.otlp)")
	}
	if len(res.Streams) == 0 {
		fmt.Fprintln(x.stdout, "no stream has been exported yet")
		return exitOK
	}
	when := func(t *time.Time) string {
		if t == nil {
			return "-"
		}
		return localTime(*t)
	}
	rows := make([][]string, 0, len(res.Streams))
	for _, s := range res.Streams {
		name := "audit chain"
		if s.TenantName != nil {
			name = "executions of " + printable(*s.TenantName)
		}
		lastErr := "-"
		if s.LastError != nil {
			lastErr = when(s.LastErrorAt) + " " + printable(*s.LastError)
		}
		rows = append(rows, []string{name, localTime(s.EnabledAt), strconv.FormatInt(s.Position, 10), strconv.FormatInt(s.Waiting, 10),
			when(s.LastSuccessAt), strconv.FormatInt(s.SkippedBatches, 10), lastErr})
	}
	table(x.stdout, "STREAM\tSINCE\tPOSITION\tWAITING\tLAST SUCCESS\tSKIPPED\tLAST ERROR", rows)
	return exitOK
}
