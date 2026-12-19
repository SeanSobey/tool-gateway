package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/client"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// tg admin policy, whitelist, profile and command commands. Each
// is one or a few calls to the admin API; --platform works on the
// platform's policy and profiles (platform administrators only), otherwise
// the selected tenant's.

type ruleJSON struct {
	ID             string      `json:"id"`
	Position       int         `json:"position"`
	Effect         string      `json:"effect"`
	SubjectKind    string      `json:"subject_kind"`
	SubjectID      *string     `json:"subject_id"`
	PackID         string      `json:"pack_id"`
	CommandPattern string      `json:"command_pattern"`
	VersionRange   *string     `json:"version_range"`
	EnvironmentID  *string     `json:"environment_id"`
	Environment    *envRefJSON `json:"environment"`
}

type entryJSON struct {
	ID            string      `json:"id"`
	Position      int         `json:"position"`
	SubjectKind   string      `json:"subject_kind"`
	SubjectID     *string     `json:"subject_id"`
	PackID        string      `json:"pack_id"`
	TargetKind    string      `json:"target_kind"`
	Pattern       string      `json:"pattern"`
	EnvironmentID *string     `json:"environment_id"`
	Environment   *envRefJSON `json:"environment"`
	ParentTarget  *string     `json:"parent_target"`
	// Access is read or write (D146); "" from a core before writes, read.
	Access string `json:"access"`
}

// entryAccess is an entry's access, read for one from a core that does not
// send it.
func entryAccess(e entryJSON) string {
	if e.Access == "" {
		return "read"
	}
	return e.Access
}

type versionJSON struct {
	ID             string    `json:"id"`
	Number         int       `json:"number"`
	AuthorPersonID *string   `json:"author_person_id"`
	Reason         string    `json:"reason"`
	CreatedAt      time.Time `json:"created_at"`
	Current        bool      `json:"current"`
}

type policyJSON struct {
	ID                   string      `json:"id"`
	TenantID             *string     `json:"tenant_id"`
	Name                 string      `json:"name"`
	CurrentVersionID     *string     `json:"current_version_id"`
	CurrentVersionNumber *int        `json:"current_version_number"`
	Tenant               *tenantJSON `json:"tenant"`
}

type policyDetailJSON struct {
	Policy    *policyJSON  `json:"policy"`
	Version   *versionJSON `json:"version"`
	Rules     []ruleJSON   `json:"rules"`
	Whitelist []entryJSON  `json:"whitelist"`
	// Warnings about the change just made (D153: inert).
	Warnings []struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"warnings"`
}

type profileJSON struct {
	ID          string      `json:"id"`
	TenantID    *string     `json:"tenant_id"`
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Status      string      `json:"status"`
	CreatedAt   time.Time   `json:"created_at"`
	Rules       []ruleJSON  `json:"rules"`
	Whitelist   []entryJSON `json:"whitelist"`
}

func (x *adminCtx) platform() bool { return x.o.get("platform") == "true" }

// owner returns the API path of the owner a command works on ("/platform"
// or "/tenants/<id>") and a name for messages.
func (x *adminCtx) owner() (string, string, error) {
	if x.platform() {
		return "/platform", "the platform", nil
	}
	t, err := x.tenant()
	if err != nil {
		return "", "", err
	}
	return tpath(t, ""), "tenant " + t.Name, nil
}

func (x *adminCtx) policyBase() (string, string, error) {
	base, name, err := x.owner()
	return base + "/policy", name, err
}

func subjectText(kind string, id *string) string {
	if id == nil {
		if kind == "tenant" {
			return "every tenant"
		}
		return kind
	}
	return kind + " " + *id
}

func (x *adminCtx) printDetail(d *policyDetailJSON, owner string) {
	if d.Policy == nil {
		fmt.Fprintf(x.stdout, "%s has no policy yet, so it allows nothing\n", owner)
		return
	}
	if d.Version != nil {
		cur := ""
		if d.Version.Current {
			cur = ", current"
		}
		fmt.Fprintf(x.stdout, "policy of %s: version %d%s, by %s at %s\nreason: %s\n", owner, d.Version.Number, cur,
			dash(d.Version.AuthorPersonID), localTime(d.Version.CreatedAt), d.Version.Reason)
	}
	fmt.Fprintln(x.stdout, "\nRules:")
	var rows [][]string
	for _, r := range d.Rules {
		rows = append(rows, []string{strconv.Itoa(r.Position), r.ID, r.Effect, subjectText(r.SubjectKind, r.SubjectID), r.PackID, r.CommandPattern,
			dash(r.VersionRange), envRefText(r.Environment, r.EnvironmentID)})
	}
	table(x.stdout, "POS\tID\tEFFECT\tSUBJECT\tPACK\tCOMMAND\tVERSIONS\tENV", rows)
	fmt.Fprintln(x.stdout, "\nWhitelist:")
	x.printEntries(d.Whitelist)
}

func (x *adminCtx) printEntries(items []entryJSON) {
	var rows [][]string
	for _, e := range items {
		rows = append(rows, []string{strconv.Itoa(e.Position), e.ID, subjectText(e.SubjectKind, e.SubjectID), e.PackID, e.TargetKind, e.Pattern, dash(e.ParentTarget), envRefText(e.Environment, e.EnvironmentID), entryAccess(e)})
	}
	table(x.stdout, "POS\tID\tSUBJECT\tPACK\tKIND\tPATTERN\tIN\tENV\tACCESS", rows)
}

// ---- policy ----

func (x *adminCtx) policyList() int {
	if !x.noArgs(0) {
		return x.usage("policy list takes no arguments")
	}
	me, err := x.me()
	if err != nil {
		return x.fail(err)
	}
	var items []policyJSON
	if me.Person.IsPlatformAdmin && !x.o.has("tenant") {
		if items, err = listAll[policyJSON](x.c, "/policies", url.Values{}, 0); err != nil {
			return x.fail(err)
		}
	} else {
		base, _, err := x.policyBase()
		if err != nil {
			return x.fail(err)
		}
		var d policyDetailJSON
		if err := x.c.API("GET", base, nil, &d); err != nil {
			return x.fail(err)
		}
		if d.Policy != nil {
			items = append(items, *d.Policy)
		}
	}
	if x.json() {
		return printLines(x.stdout, items)
	}
	var rows [][]string
	for _, p := range items {
		owner := "platform"
		if p.Tenant != nil {
			owner = "tenant " + p.Tenant.Name
		} else if p.TenantID != nil {
			owner = "tenant " + *p.TenantID
		}
		ver := "-"
		if p.CurrentVersionNumber != nil {
			ver = strconv.Itoa(*p.CurrentVersionNumber)
		}
		rows = append(rows, []string{p.ID, owner, ver})
	}
	table(x.stdout, "ID\tOWNER\tCURRENT VERSION", rows)
	return exitOK
}

func (x *adminCtx) policyShow() int {
	if !x.noArgs(0) {
		return x.usage("policy show takes no arguments")
	}
	base, owner, err := x.policyBase()
	if err != nil {
		return x.fail(err)
	}
	path := base
	if v := x.o.get("version"); v != "" {
		if n, err := strconv.Atoi(v); err != nil || n < 1 {
			return x.usage("--version is a version number")
		}
		path = base + "/versions/" + url.PathEscape(v)
	}
	var raw json.RawMessage
	if err := x.c.API("GET", path, nil, &raw); err != nil {
		return x.fail(err)
	}
	if x.json() {
		return x.printJSON(raw)
	}
	var d policyDetailJSON
	if err := json.Unmarshal(raw, &d); err != nil {
		return x.fail(err)
	}
	x.printDetail(&d, owner)
	return exitOK
}

func (x *adminCtx) policyHistory() int {
	if !x.noArgs(0) {
		return x.usage("policy history takes no arguments")
	}
	base, _, err := x.policyBase()
	if err != nil {
		return x.fail(err)
	}
	items, err := listAll[versionJSON](x.c, base+"/versions", url.Values{}, 0)
	if err != nil {
		return x.fail(err)
	}
	if x.json() {
		return printLines(x.stdout, items)
	}
	var rows [][]string
	for _, v := range items {
		cur := ""
		if v.Current {
			cur = "current"
		}
		rows = append(rows, []string{strconv.Itoa(v.Number), v.ID, localTime(v.CreatedAt), dash(v.AuthorPersonID), cur, v.Reason})
	}
	table(x.stdout, "VERSION\tID\tCREATED\tAUTHOR\t\tREASON", rows)
	return exitOK
}

// policyChanged prints the version a change made.
func (x *adminCtx) policyChanged(raw json.RawMessage, what string) int {
	if x.json() {
		return x.printJSON(raw)
	}
	var d policyDetailJSON
	if err := json.Unmarshal(raw, &d); err != nil || d.Version == nil {
		return x.fail(fmt.Errorf("unexpected answer: %s", raw))
	}
	fmt.Fprintf(x.stdout, "%s; the policy is now at version %d\n", what, d.Version.Number)
	for _, w := range d.Warnings {
		fmt.Fprintf(x.stderr, "tg: warning (%s): %s\n", w.Code, w.Message)
	}
	return exitOK
}

func (x *adminCtx) policyRule() int {
	if len(x.o.pos) == 0 {
		return x.usage("policy rule needs add or remove")
	}
	reason, err := x.requireReason()
	if err != nil {
		return x.usage(err.Error())
	}
	base, _, err := x.policyBase()
	if err != nil {
		return x.fail(err)
	}
	switch x.o.pos[0] {
	case "add":
		if len(x.o.pos) != 1 {
			return x.usage("policy rule add takes no arguments")
		}
		if x.o.get("pack") == "" || x.o.get("command") == "" || x.o.get("effect") == "" {
			return x.usage("policy rule add needs --effect, --pack and --command")
		}
		body := map[string]any{"effect": x.o.get("effect"), "pack_id": x.o.get("pack"), "command_pattern": x.o.get("command"), "reason": reason}
		if v := x.o.get("subject"); v != "" {
			body["subject_kind"] = v
		}
		if v := x.o.get("subject-id"); v != "" {
			body["subject_id"] = v
		}
		if v := x.o.get("profile"); v != "" {
			if x.o.has("subject") && x.o.get("subject") != "profile" {
				return x.usage("--profile sets the subject to that profile; leave out --subject")
			}
			body["subject_kind"], body["subject_id"] = "profile", v
		}
		if v := x.o.get("env"); v != "" {
			body["environment_id"] = v
		}
		if v := x.o.get("version-range"); v != "" {
			body["version_range"] = v
		}
		for flag, field := range map[string]string{"argument-constraints": "argument_constraints", "limits": "limits"} {
			if v := x.o.get(flag); v != "" {
				if !json.Valid([]byte(v)) {
					return x.usage("--" + flag + " must be JSON")
				}
				body[field] = json.RawMessage(v)
			}
		}
		var raw json.RawMessage
		if err := x.c.API("POST", base+"/rules", body, &raw); err != nil {
			return x.fail(err)
		}
		return x.policyChanged(raw, "rule added")
	case "remove":
		// By id, or by value: a rule's id changes with every policy
		// version, so a second removal from one list by id fails
		// (entry_not_found); --pack, --command and --effect find it in the
		// current version instead.
		id := ""
		switch {
		case x.byValue("pack", "command", "effect", "subject", "subject-id", "profile", "env", "version-range"):
			if len(x.o.pos) != 1 {
				return x.usage("policy rule remove takes one rule id, or --pack, --command and --effect, not both")
			}
			if x.o.has("argument-constraints") || x.o.has("limits") {
				return x.usage("policy rule remove finds a rule by --pack, --command, --effect, --env, --version-range and its subject; constraints and limits are not compared")
			}
			if x.o.get("pack") == "" || x.o.get("command") == "" || x.o.get("effect") == "" {
				return x.usage("policy rule remove by value needs --effect, --pack and --command")
			}
			if id, err = x.findRule(base); err != nil {
				return x.fail(err)
			}
		case len(x.o.pos) != 2:
			return x.usage("policy rule remove takes one rule id, or --pack, --command and --effect")
		default:
			id = x.o.pos[1]
		}
		var raw json.RawMessage
		if err := x.c.API("POST", base+"/rules/"+url.PathEscape(id)+"/remove", map[string]string{"reason": reason}, &raw); err != nil {
			return x.fail(err)
		}
		return x.policyChanged(raw, "rule "+id+" removed")
	}
	return x.usage("policy rule needs add or remove")
}

func (x *adminCtx) policyRollback() int {
	if len(x.o.pos) != 1 {
		return x.usage("policy rollback takes one version number")
	}
	n, err := strconv.Atoi(x.o.pos[0])
	if err != nil || n < 1 {
		return x.usage("policy rollback takes one version number")
	}
	reason, err := x.requireReason()
	if err != nil {
		return x.usage(err.Error())
	}
	base, _, err := x.policyBase()
	if err != nil {
		return x.fail(err)
	}
	var raw json.RawMessage
	if err := x.c.API("POST", base+"/rollback", map[string]any{"version": n, "reason": reason}, &raw); err != nil {
		var ae *client.APIError
		if errors.As(err, &ae) && ae.Code == "environment_retired" {
			// D83: an older version may name an environment retired since.
			fmt.Fprintf(x.stderr, "tg: version %d names an environment this core has retired, so it cannot be made current again (environment_retired): %s\n", n, printable(ae.Message))
			return adminExit(err)
		}
		return x.fail(err)
	}
	if x.json() {
		return x.printJSON(raw)
	}
	fmt.Fprintf(x.stdout, "version %d is current again\n", n)
	return exitOK
}

// simulateJSON is the simulator's answer.
type simulateJSON struct {
	Decision         string   `json:"decision"`
	DecisionSource   string   `json:"decision_source"`
	DecisionReason   string   `json:"decision_reason"`
	ExitCode         int      `json:"exit_code"`
	WouldRun         bool     `json:"would_run"`
	Messages         []string `json:"messages"`
	CommandPath      *string  `json:"command_path"`
	Target           *string  `json:"target"`
	TargetKind       *string  `json:"target_kind"`
	ConnectionID     *string  `json:"connection_id"`
	EnvironmentID    *string  `json:"environment_id"`
	ProfileID        *string  `json:"profile_id"`
	PolicyVersionID  *string  `json:"policy_version_id"`
	RuleID           *string  `json:"rule_id"`
	WhitelistEntryID *string  `json:"whitelist_entry_id"`
	ScopeID          *string  `json:"scope_id"`
	// The secondary target (D56).
	SecondaryTargetKind       *string `json:"secondary_target_kind"`
	SecondaryTarget           *string `json:"secondary_target"`
	SecondaryWhitelistEntryID *string `json:"secondary_whitelist_entry_id"`
	// The switch row that decided (D142), and the deciding rule's
	// environment list (D143).
	CommandSetting *struct {
		EnvironmentID *string `json:"environment_id"`
		Enabled       bool    `json:"enabled"`
		Row           string  `json:"row"`
	} `json:"command_setting"`
	RuleEnvironments []envRefJSON `json:"rule_environments"`
}

// parseTestOpts reads the options of policy test, which come before the
// command line; the command line itself (after them, or after --) is taken
// as it is, flags included.
func parseTestOpts(args []string) (*opts, error) {
	o := &opts{vals: map[string]string{}}
	takes := map[string]bool{"json": false, "tenant": true, "profile": true, "env": true, "hint": true, "scope": true}
	var hints []string
	i := 0
	for ; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			i++
			break
		}
		name, val, hasVal := strings.Cut(strings.TrimPrefix(a, "--"), "=")
		tv, known := takes[name]
		if !strings.HasPrefix(a, "--") || !known {
			break
		}
		if tv && !hasVal {
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--%s needs a value", name)
			}
			i++
			val = args[i]
		}
		if !tv {
			val = "true"
		}
		if name == "hint" {
			hints = append(hints, val)
			continue
		}
		if _, dup := o.vals[name]; dup {
			return nil, fmt.Errorf("--%s given twice", name)
		}
		o.vals[name] = val
	}
	o.pos = append(o.pos, args[i:]...)
	o.vals["hint"] = strings.Join(hints, "\x00")
	return o, nil
}

func (x *adminCtx) policyTest() int {
	if len(x.o.pos) == 0 {
		return x.usage("policy test needs a command line, for example: tg admin policy test glab mr list --repo group/project")
	}
	t, err := x.tenant()
	if err != nil {
		return x.fail(err)
	}
	hints := map[string]string{}
	if h := x.o.get("hint"); h != "" {
		for _, kv := range strings.Split(h, "\x00") {
			name, val, ok := strings.Cut(kv, "=")
			if !ok || !contains(pack.Hints, name) {
				return x.usage(fmt.Sprintf("--hint must be name=value with a known hint (%s)", strings.Join(pack.Hints, ", ")))
			}
			hints[name] = val
		}
	}
	// The same selections a real command would carry in this shell: the
	// flags take the place of TG_PROFILE and of the --env option; TG_ENV is
	// sent as itself, so a pack without environments ignores it as the
	// executor does.
	profile := x.o.get("profile")
	if !x.o.has("profile") {
		profile = strings.TrimSpace(os.Getenv(wire.EnvProfile))
	}
	body := map[string]any{"args": x.o.pos, "hints": hints, "profile": profile, "environment": x.o.get("env"),
		"environment_var": strings.TrimSpace(os.Getenv(wire.EnvEnvironment)), "scope": x.o.get("scope")}
	var raw json.RawMessage
	if err := x.c.API("POST", tpath(t, "/policy-test"), body, &raw); err != nil {
		return x.fail(err)
	}
	if x.json() {
		return x.printJSON(raw)
	}
	return x.printSimulation(raw)
}

// simulatedEnvironment prints the environment a simulation chose. The result
// carries only the id, so the label is looked up in the core's list (all
// statuses, so a retired one keeps its label). A failed lookup or an unknown
// id prints the id: a label never fails the command.
func (x *adminCtx) simulatedEnvironment(id *string) string {
	if id == nil || *id == "" {
		return "-"
	}
	if _, envs, err := x.environments(""); err == nil {
		for _, e := range envs {
			if e.ID == *id {
				return envRefText(&envRefJSON{ID: e.ID, Label: e.Label, Status: e.Status}, id)
			}
		}
	}
	return envRefText(nil, id)
}

// printSimulation prints the simulator's answer (tg admin policy test, and
// the caller's own tg simulate).
func (x *adminCtx) printSimulation(raw json.RawMessage) int {
	var r simulateJSON
	if err := json.Unmarshal(raw, &r); err != nil {
		return x.fail(err)
	}
	rule := dash(r.RuleID)
	if r.RuleID != nil && r.RuleEnvironments != nil {
		// The deciding rule's environments (D143): "(environments dev, sit)".
		var names []string
		for i := range r.RuleEnvironments {
			names = append(names, envRefText(&r.RuleEnvironments[i], &r.RuleEnvironments[i].ID))
		}
		switch len(names) {
		case 0:
			rule += " (no environment: it matches nothing)"
		case 1:
			rule += " (environment " + names[0] + ")"
		default:
			rule += " (environments " + strings.Join(names, ", ") + ")"
		}
	}
	fmt.Fprintf(x.stdout, "decision:        %s (exit %d)\nsource:          %s\nreason:          %s\nwould run:       %t\ncommand:         %s\ntarget:          %s %s\nconnection:      %s\nenvironment:     %s\nprofile:         %s\npolicy version:  %s\nrule:            %s\nwhitelist entry: %s\nscope:           %s\n",
		r.Decision, r.ExitCode, r.DecisionSource, r.DecisionReason, r.WouldRun, dash(r.CommandPath), dash(r.TargetKind), dash(r.Target),
		dash(r.ConnectionID), x.simulatedEnvironment(r.EnvironmentID), dash(r.ProfileID), dash(r.PolicyVersionID), rule, dash(r.WhitelistEntryID), dash(r.ScopeID))
	if s := r.CommandSetting; s != nil {
		// The switch row that decided (D142): "enabled (row for uat)".
		state := "disabled"
		if s.Enabled {
			state = "enabled"
		}
		row := "no row"
		switch s.Row {
		case "environment":
			row = "row for " + x.simulatedEnvironment(s.EnvironmentID)
		case "every":
			row = "row for every environment"
		}
		fmt.Fprintf(x.stdout, "command setting: %s (%s)\n", state, row)
	}
	if r.SecondaryTargetKind != nil {
		named := "none named"
		if r.SecondaryTarget != nil {
			named = *r.SecondaryTarget
		}
		fmt.Fprintf(x.stdout, "in:              %s %s\nin entry:        %s\n", *r.SecondaryTargetKind, named, dash(r.SecondaryWhitelistEntryID))
	}
	for _, m := range r.Messages {
		fmt.Fprintf(x.stdout, "message:         %s\n", m)
	}
	return exitOK
}

// ---- whitelist ----

func (x *adminCtx) whitelistList() int {
	if !x.noArgs(0) {
		return x.usage("whitelist list takes no arguments")
	}
	base, owner, err := x.policyBase()
	if err != nil {
		return x.fail(err)
	}
	var d policyDetailJSON
	if err := x.c.API("GET", base, nil, &d); err != nil {
		return x.fail(err)
	}
	if x.json() {
		return printLines(x.stdout, d.Whitelist)
	}
	if d.Policy == nil {
		fmt.Fprintf(x.stdout, "%s has no policy yet, so its whitelist is empty\n", owner)
		return exitOK
	}
	x.printEntries(d.Whitelist)
	return exitOK
}

func (x *adminCtx) whitelistAdd() int {
	if !x.noArgs(0) {
		return x.usage("whitelist add takes no arguments")
	}
	reason, err := x.requireReason()
	if err != nil {
		return x.usage(err.Error())
	}
	if x.o.get("pack") == "" || x.o.get("kind") == "" || x.o.get("pattern") == "" {
		return x.usage("whitelist add needs --pack, --kind and --pattern")
	}
	base, _, err := x.policyBase()
	if err != nil {
		return x.fail(err)
	}
	body := map[string]any{"pack_id": x.o.get("pack"), "target_kind": x.o.get("kind"), "pattern": x.o.get("pattern"), "reason": reason}
	switch {
	case x.o.get("profile") != "" && x.o.get("subject-tenant") != "":
		return x.usage("give --profile or --subject-tenant, not both")
	case x.o.get("profile") != "":
		body["subject_kind"], body["subject_id"] = "profile", x.o.get("profile")
	case x.o.get("subject-tenant") != "":
		body["subject_kind"], body["subject_id"] = "tenant", x.o.get("subject-tenant")
	}
	if v := x.o.get("parent"); v != "" {
		body["parent_target"] = v
	}
	if v := x.o.get("env"); v != "" {
		body["environment_id"] = v
	}
	if x.o.has("access") {
		// Sent as given: the core refuses anything but read and write
		// (invalid_access), an empty value included.
		body["access"] = x.o.get("access")
	}
	var raw json.RawMessage
	if err := x.c.API("POST", base+"/whitelist", body, &raw); err != nil {
		return x.fail(err)
	}
	return x.policyChanged(raw, "whitelist entry added")
}

func (x *adminCtx) whitelistRemove() int {
	// By id, or by value: an entry's id changes with every policy version,
	// so a second removal from one list by id fails (entry_not_found);
	// --pack, --kind and --pattern find it in the current version instead.
	byValue := x.byValue("pack", "kind", "pattern", "parent", "env", "profile", "subject-tenant", "access")
	switch {
	case byValue && len(x.o.pos) != 0:
		return x.usage("whitelist remove takes one entry id, or --pack, --kind and --pattern, not both")
	case byValue && (x.o.get("pack") == "" || x.o.get("kind") == "" || x.o.get("pattern") == ""):
		return x.usage("whitelist remove by value needs --pack, --kind and --pattern")
	case byValue && x.o.get("profile") != "" && x.o.get("subject-tenant") != "":
		return x.usage("give --profile or --subject-tenant, not both")
	case x.o.has("access") && x.o.get("access") != "read" && x.o.get("access") != "write":
		return x.usage(fmt.Sprintf("--access is read or write, in lower case, not %q", x.o.get("access")))
	case !byValue && len(x.o.pos) != 1:
		return x.usage("whitelist remove takes one entry id, or --pack, --kind and --pattern")
	}
	reason, err := x.requireReason()
	if err != nil {
		return x.usage(err.Error())
	}
	base, _, err := x.policyBase()
	if err != nil {
		return x.fail(err)
	}
	id := ""
	if byValue {
		if id, err = x.findEntry(base); err != nil {
			return x.fail(err)
		}
	} else {
		id = x.o.pos[0]
	}
	var raw json.RawMessage
	if err := x.c.API("POST", base+"/whitelist/"+url.PathEscape(id)+"/remove", map[string]string{"reason": reason}, &raw); err != nil {
		return x.fail(err)
	}
	return x.policyChanged(raw, "whitelist entry "+id+" removed")
}

// byValue reports whether any of the flags that find a rule or entry by
// value was given.
func (x *adminCtx) byValue(flags ...string) bool {
	for _, f := range flags {
		if x.o.has(f) {
			return true
		}
	}
	return false
}

// errNoMatch and errAmbiguous are the by-value lookups' refusals.
func errNoMatch(what string) error {
	return &client.APIError{Status: 404, Code: "entry_not_found", Message: "the current policy version has no " + what + " that matches exactly; tg admin policy show lists them"}
}

func errAmbiguous(what string, ids []string) error {
	return &client.APIError{Status: 409, Code: "ambiguous_match", Message: fmt.Sprintf("%d %ss match exactly (%s); remove one by id", len(ids), what, strings.Join(ids, ", "))}
}

// currentPolicy reads the owner's current policy version.
func (x *adminCtx) currentPolicy(base string) (*policyDetailJSON, error) {
	var d policyDetailJSON
	if err := x.c.API("GET", base, nil, &d); err != nil {
		return nil, err
	}
	return &d, nil
}

// envMatches compares a row's environment with --env, exactly: no --env
// matches only a row for every environment; --env matches the id or the
// current label (case aside, as labels are compared).
func (x *adminCtx) envMatches(id *string, ref *envRefJSON) bool {
	want := x.o.get("env")
	if want == "" {
		return id == nil || *id == ""
	}
	if id == nil {
		return false
	}
	return *id == want || (ref != nil && strings.EqualFold(ref.Label, want))
}

// optMatches compares an optional text column with a flag, exactly: no
// flag matches only an empty column.
func optMatches(v *string, want string) bool {
	if v == nil {
		return want == ""
	}
	return *v == want
}

// subjectMatcher is the subject a by-value lookup asks for, exactly as an
// add with the same flags would write it: --profile is that profile (by id
// or name); a tenant subject is the given tenant (by id or name) or, with
// none given, the tenant itself in a tenant's policy and every tenant in
// the platform's; a rule's --subject person is that person.
func (x *adminCtx) subjectMatcher(base, profile, kind, ref string) (func(string, *string) bool, error) {
	if profile != "" {
		p, err := x.profileByRef(strings.TrimSuffix(base, "/policy"), profile)
		if err != nil {
			return nil, err
		}
		return func(k string, id *string) bool { return k == "profile" && id != nil && *id == p.ID }, nil
	}
	if kind == "" {
		kind = "tenant"
	}
	if kind == "tenant" && ref == "" {
		platform := x.platform()
		return func(k string, id *string) bool { return k == "tenant" && (!platform || id == nil || *id == "") }, nil
	}
	ids := []string{ref}
	if kind == "tenant" {
		// A tenant may be named by id or name.
		items, err := listAll[tenantJSON](x.c, "/tenants", url.Values{}, 0)
		if err != nil {
			return nil, err
		}
		for _, t := range items {
			if t.Name == ref {
				ids = append(ids, t.ID)
			}
		}
	}
	return func(k string, id *string) bool { return k == kind && id != nil && contains(ids, *id) }, nil
}

// findEntry finds the one whitelist entry of the current version that
// matches the flags exactly: pack, kind and pattern as given (case
// matters), --parent and --env (none given: none on the entry), --access
// (none given: a read entry, D146), and the subject (subjectMatcher). None
// or more than one is refused.
func (x *adminCtx) findEntry(base string) (string, error) {
	d, err := x.currentPolicy(base)
	if err != nil {
		return "", err
	}
	subject, err := x.subjectMatcher(base, x.o.get("profile"), "", x.o.get("subject-tenant"))
	if err != nil {
		return "", err
	}
	access := "read"
	if x.o.has("access") {
		access = x.o.get("access")
	}
	var ids []string
	for _, e := range d.Whitelist {
		if e.PackID == x.o.get("pack") && e.TargetKind == x.o.get("kind") && e.Pattern == x.o.get("pattern") &&
			optMatches(e.ParentTarget, x.o.get("parent")) && x.envMatches(e.EnvironmentID, e.Environment) && subject(e.SubjectKind, e.SubjectID) &&
			entryAccess(e) == access {
			ids = append(ids, e.ID)
		}
	}
	switch len(ids) {
	case 0:
		return "", errNoMatch("whitelist entry")
	case 1:
		return ids[0], nil
	}
	return "", errAmbiguous("whitelist entry", ids)
}

// findRule finds the one rule of the current version that matches the
// flags exactly: effect, pack and command pattern as given, --env and
// --version-range (none given: none on the rule), and the subject
// (--profile, or --subject with --subject-id; subjectMatcher). Argument
// constraints and limits are not compared; two rules that differ only
// there are refused as ambiguous.
func (x *adminCtx) findRule(base string) (string, error) {
	d, err := x.currentPolicy(base)
	if err != nil {
		return "", err
	}
	if x.o.get("profile") != "" && x.o.has("subject") && x.o.get("subject") != "profile" {
		return "", errors.New("--profile sets the subject to that profile; leave out --subject")
	}
	kind := x.o.get("subject")
	if kind == "profile" && x.o.get("profile") == "" {
		return "", errors.New("--subject profile needs --profile")
	}
	subject, err := x.subjectMatcher(base, x.o.get("profile"), kind, x.o.get("subject-id"))
	if err != nil {
		return "", err
	}
	var ids []string
	for _, r := range d.Rules {
		if r.Effect == x.o.get("effect") && r.PackID == x.o.get("pack") && r.CommandPattern == x.o.get("command") &&
			optMatches(r.VersionRange, x.o.get("version-range")) && x.envMatches(r.EnvironmentID, r.Environment) && subject(r.SubjectKind, r.SubjectID) {
			ids = append(ids, r.ID)
		}
	}
	switch len(ids) {
	case 0:
		return "", errNoMatch("rule")
	case 1:
		return ids[0], nil
	}
	return "", errAmbiguous("rule", ids)
}

// ---- profiles ----

// profileByRef finds a profile by id or name among those listed under base
// ("/platform" or "/tenants/<id>", which also lists platform profiles).
func (x *adminCtx) profileByRef(base, ref string) (*profileJSON, error) {
	items, err := listAll[profileJSON](x.c, base+"/profiles", url.Values{}, 0)
	if err != nil {
		return nil, err
	}
	for _, p := range items {
		if p.ID == ref {
			return &p, nil
		}
	}
	for _, p := range items {
		if p.Name == ref {
			return &p, nil
		}
	}
	return nil, &client.APIError{Status: 404, Code: "profile_not_found", Message: fmt.Sprintf("no profile %q", ref)}
}

func (x *adminCtx) profileList() int {
	if !x.noArgs(0) {
		return x.usage("profile list takes no arguments")
	}
	base, _, err := x.owner()
	if err != nil {
		return x.fail(err)
	}
	items, err := listAll[profileJSON](x.c, base+"/profiles", url.Values{}, 0)
	if err != nil {
		return x.fail(err)
	}
	if x.json() {
		return printLines(x.stdout, items)
	}
	var rows [][]string
	for _, p := range items {
		owner := "platform"
		if p.TenantID != nil {
			owner = "tenant"
		}
		rows = append(rows, []string{p.ID, p.Name, owner, p.Status, p.Description})
	}
	table(x.stdout, "ID\tNAME\tOWNER\tSTATUS\tDESCRIPTION", rows)
	return exitOK
}

func (x *adminCtx) profileShow() int {
	if len(x.o.pos) != 1 {
		return x.usage("profile show takes one profile")
	}
	base, _, err := x.owner()
	if err != nil {
		return x.fail(err)
	}
	p, err := x.profileByRef(base, x.o.pos[0])
	if err != nil {
		return x.fail(err)
	}
	var raw json.RawMessage
	// A tenant route shows the platform's profiles too.
	if err := x.c.API("GET", base+"/profiles/"+url.PathEscape(p.ID), nil, &raw); err != nil {
		return x.fail(err)
	}
	if x.json() {
		return x.printJSON(raw)
	}
	var d profileJSON
	if err := json.Unmarshal(raw, &d); err != nil {
		return x.fail(err)
	}
	owner := "platform"
	if d.TenantID != nil {
		owner = "tenant " + *d.TenantID
	}
	fmt.Fprintf(x.stdout, "id:          %s\nname:        %s\nowner:       %s\nstatus:      %s\ndescription: %s\ncreated:     %s\n",
		d.ID, d.Name, owner, d.Status, d.Description, localTime(d.CreatedAt))
	if d.Rules == nil {
		fmt.Fprintln(x.stdout, "\nIts rules are in the platform policy, which only platform administrators read.")
		return exitOK
	}
	fmt.Fprintln(x.stdout, "\nRules:")
	var rows [][]string
	for _, r := range d.Rules {
		rows = append(rows, []string{strconv.Itoa(r.Position), r.ID, r.Effect, r.PackID, r.CommandPattern, dash(r.VersionRange), envRefText(r.Environment, r.EnvironmentID)})
	}
	table(x.stdout, "POS\tID\tEFFECT\tPACK\tCOMMAND\tVERSIONS\tENV", rows)
	fmt.Fprintln(x.stdout, "\nWhitelist:")
	x.printEntries(d.Whitelist)
	return exitOK
}

func (x *adminCtx) profileCreate() int {
	if !x.noArgs(0) {
		return x.usage("profile create takes no arguments")
	}
	reason, err := x.requireReason()
	if err != nil {
		return x.usage(err.Error())
	}
	if x.o.get("name") == "" {
		return x.usage("profile create needs --name")
	}
	base, owner, err := x.owner()
	if err != nil {
		return x.fail(err)
	}
	var p profileJSON
	body := map[string]string{"name": x.o.get("name"), "description": x.o.get("description"), "reason": reason}
	if err := x.c.API("POST", base+"/profiles", body, &p); err != nil {
		return x.fail(err)
	}
	if x.json() {
		return x.printJSON(p)
	}
	fmt.Fprintf(x.stdout, "created profile %s (%s) for %s\n", p.Name, p.ID, owner)
	return exitOK
}

func (x *adminCtx) profileDisable() int {
	if len(x.o.pos) != 1 {
		return x.usage("profile disable takes one profile")
	}
	reason, err := x.requireReason()
	if err != nil {
		return x.usage(err.Error())
	}
	base, _, err := x.owner()
	if err != nil {
		return x.fail(err)
	}
	p, err := x.profileByRef(base, x.o.pos[0])
	if err != nil {
		return x.fail(err)
	}
	var out profileJSON
	if err := x.c.API("POST", base+"/profiles/"+url.PathEscape(p.ID)+"/disable", map[string]string{"reason": reason}, &out); err != nil {
		return x.fail(err)
	}
	if x.json() {
		return x.printJSON(out)
	}
	fmt.Fprintf(x.stdout, "disabled profile %s (%s)\n", out.Name, out.ID)
	return exitOK
}

// ---- commands ----

// withReason adds --reason to a request body when it was given. It is
// optional for command enable, disable and review (D54); the core checks
// what is given.
func (x *adminCtx) withReason(body map[string]any) map[string]any {
	if r := strings.TrimSpace(x.o.get("reason")); r != "" {
		body["reason"] = r
	}
	return body
}

// commandRef reads <pack> <path words...>.
func (x *adminCtx) commandRef(verb string) (string, string, error) {
	if len(x.o.pos) < 2 {
		return "", "", fmt.Errorf("command %s takes a pack and a command path, for example: tg admin command %s glab mr list", verb, verb)
	}
	return x.o.pos[0], strings.Join(x.o.pos[1:], " "), nil
}

func (x *adminCtx) commandSet(enable bool) int {
	verb := "disable"
	if enable {
		verb = "enable"
	}
	packID, path, err := x.commandRef(verb)
	if err != nil {
		return x.usage(err.Error())
	}
	t, err := x.tenant()
	if err != nil {
		return x.fail(err)
	}
	var s struct {
		Enabled bool `json:"enabled"`
	}
	var raw json.RawMessage
	err = x.c.API("PUT", tpath(t, "/command-settings/"+url.PathEscape(packID)+"/"+url.PathEscape(path)),
		x.withReason(map[string]any{"enabled": enable}), &raw)
	if err != nil {
		return x.fail(err)
	}
	if x.json() {
		return x.printJSON(raw)
	}
	_ = json.Unmarshal(raw, &s)
	state := "disabled"
	if s.Enabled {
		state = "enabled"
	}
	fmt.Fprintf(x.stdout, "%s %s is %s in tenant %s\n", packID, path, state, t.Name)
	return exitOK
}

func (x *adminCtx) commandEnable() int  { return x.commandSet(true) }
func (x *adminCtx) commandDisable() int { return x.commandSet(false) }

func (x *adminCtx) commandReview() int {
	packID, path, err := x.commandRef("review")
	if err != nil {
		return x.usage(err.Error())
	}
	t, err := x.tenant()
	if err != nil {
		return x.fail(err)
	}
	items, err := listAll[commandJSON](x.c, tpath(t, "/commands"), url.Values{"pack_id": {packID}}, 0)
	if err != nil {
		return x.fail(err)
	}
	id := ""
	for _, c := range items {
		if c.Path == path {
			id = c.ID
		}
	}
	if id == "" {
		return x.fail(&client.APIError{Status: 404, Code: "command_not_found", Message: fmt.Sprintf("no command %q in pack %q", path, packID)})
	}
	var raw json.RawMessage
	if err := x.c.API("POST", "/commands/"+url.PathEscape(id)+"/review", x.withReason(map[string]any{}), &raw); err != nil {
		return x.fail(err)
	}
	if x.json() {
		return x.printJSON(raw)
	}
	fmt.Fprintf(x.stdout, "%s %s is reviewed; each tenant enables it with tg admin command enable\n", packID, path)
	return exitOK
}
