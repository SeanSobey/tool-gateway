package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/client"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// tg admin environment: the platform's list of environments (decisions
// D81 to D83). Each has an id that never changes and a label
// people type and see. Anyone signed in lists them; a platform
// administrator adds, relabels, describes, marks production, moves and
// retires them, each with a reason. NAME is an environment's id or its
// current label (the label with case ignored, active ones only), resolved
// as the core resolves --env (admin.FindEnvironment), and one that does not
// resolve is refused with the core's own message
// (admin.UnknownEnvironmentMessage). The routes take the id alone.
//
// Every value from the core is printed through printable.

// environmentJSON is an environment as GET /environments lists it.
type environmentJSON struct {
	ID           string     `json:"id"`
	Label        string     `json:"label"`
	Description  string     `json:"description"`
	IsProduction bool       `json:"is_production"`
	Position     int        `json:"position"`
	Status       string     `json:"status"`
	RetiredAt    *time.Time `json:"retired_at"`
}

// envRefJSON is the environment a stored row names (EnvironmentRef): its
// label, with status retired for a retired one.
type envRefJSON struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Status string `json:"status"`
}

// envRefText is how a row's environment is printed: its label, " (retired)"
// after a retired one's; the id when the core sent no label; "-" for none.
func envRefText(ref *envRefJSON, id *string) string {
	switch {
	case ref != nil && ref.Label != "":
		s := printable(ref.Label)
		if ref.Status == storage.EnvironmentRetired {
			s += " (retired)"
		}
		return s
	case id != nil && *id != "":
		return printable(*id)
	}
	return "-"
}

func (x *adminCtx) environments(status string) ([]json.RawMessage, []environmentJSON, error) {
	path := "/environments"
	if status != "" {
		path += "?" + url.Values{"status": {status}}.Encode()
	}
	var page struct {
		Items []json.RawMessage `json:"items"`
	}
	if err := x.c.API("GET", path, nil, &page); err != nil {
		return nil, nil, err
	}
	envs := make([]environmentJSON, len(page.Items))
	for i, raw := range page.Items {
		if err := json.Unmarshal(raw, &envs[i]); err != nil {
			return nil, nil, fmt.Errorf("unexpected answer from the core: %v", err)
		}
	}
	return page.Items, envs, nil
}

// resolveEnvironment finds the environment NAME names: an active one by id,
// else by its label with case ignored, as the core finds --env. The error
// is the core's own message for an environment it does not have.
func (x *adminCtx) resolveEnvironment(name string) (*environmentJSON, error) {
	_, envs, err := x.environments("")
	if err != nil {
		return nil, err
	}
	all := make([]*storage.Environment, len(envs))
	for i := range envs {
		e := envs[i]
		all[i] = &storage.Environment{ID: e.ID, Label: e.Label, Description: e.Description, IsProduction: e.IsProduction,
			Position: e.Position, Status: e.Status, RetiredAt: e.RetiredAt}
	}
	found := admin.FindEnvironment(all, name)
	if found == nil {
		return nil, &client.APIError{Status: 404, Code: "unknown_environment", Message: admin.UnknownEnvironmentMessage(all, name)}
	}
	for i := range envs {
		if envs[i].ID == found.ID {
			return &envs[i], nil
		}
	}
	return nil, errors.New("the environment list changed while it was read; run the command again")
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func (x *adminCtx) environmentList() int {
	if !x.noArgs(0) {
		return x.usage("environment list takes no arguments")
	}
	status := "active"
	if x.o.get("all") == "true" {
		status = ""
	}
	raw, envs, err := x.environments(status)
	if err != nil {
		return x.envFail(err, nil)
	}
	if x.json() {
		return printLines(x.stdout, raw)
	}
	if len(envs) == 0 {
		if status == "" {
			fmt.Fprintf(x.stdout, "this core has no environments yet: %s\n", admin.NoEnvironmentsHint)
		} else {
			fmt.Fprintf(x.stdout, "this core has no active environments (tg admin environment list --all shows retired ones): %s\n", admin.NoEnvironmentsHint)
		}
		return exitOK
	}
	var rows [][]string
	for _, e := range envs {
		pos := strconv.Itoa(e.Position)
		if e.Status != storage.EnvironmentActive {
			pos = "-"
		}
		rows = append(rows, []string{pos, printable(e.Label), printable(e.ID), yesNo(e.IsProduction), printable(e.Status), printable(e.Description)})
	}
	table(x.stdout, "POSITION\tLABEL\tID\tPRODUCTION\tSTATUS\tDESCRIPTION", rows)
	return exitOK
}

// printEnvironment prints one environment as the core returned it.
func (x *adminCtx) printEnvironment(raw json.RawMessage) int {
	if x.json() {
		return x.printJSON(raw)
	}
	var e environmentJSON
	if err := json.Unmarshal(raw, &e); err != nil {
		return x.fail(fmt.Errorf("unexpected answer from the core: %v", err))
	}
	retired := "-"
	if e.RetiredAt != nil {
		retired = localTime(*e.RetiredAt)
	}
	desc := e.Description
	if desc == "" {
		desc = "-"
	}
	fmt.Fprintf(x.stdout, "id:          %s\nlabel:       %s\ndescription: %s\nproduction:  %s\nposition:    %d\nstatus:      %s\nretired:     %s\n",
		printable(e.ID), printable(e.Label), printable(desc), yesNo(e.IsProduction), e.Position, printable(e.Status), retired)
	return exitOK
}

func (x *adminCtx) environmentAdd() int {
	if !x.noArgs(0) {
		return x.usage("environment add takes flags only")
	}
	if strings.TrimSpace(x.o.get("label")) == "" {
		return x.usage("environment add needs --label, the name people type and see (1 to 64 characters)")
	}
	reason, err := x.requireReason()
	if err != nil {
		return x.usage(err.Error())
	}
	body := map[string]any{"label": x.o.get("label"), "is_production": x.o.get("production") == "true", "reason": reason}
	if x.o.has("description") {
		body["description"] = x.o.get("description")
	}
	var raw json.RawMessage
	if err := x.c.API("POST", "/environments", body, &raw); err != nil {
		return x.envFail(err, nil)
	}
	if x.json() {
		return x.printJSON(raw)
	}
	var e environmentJSON
	if err := json.Unmarshal(raw, &e); err != nil {
		return x.fail(fmt.Errorf("unexpected answer from the core: %v", err))
	}
	fmt.Fprintf(x.stdout, "added environment %s with the id %s\n", printable(e.Label), printable(e.ID))
	fmt.Fprintf(x.stdout, "Scripts and files (TG_ENV, --env in a script, connect.yaml, a team policy bundle) should name it by its id, %s:\n"+
		"the id never changes, while the label can be changed and then no longer matches.\n", printable(e.ID))
	return exitOK
}

// environmentChange runs one change route on the environment the first
// argument names, with body (the reason is added) and prints the result.
func (x *adminCtx) environmentChange(verb, route string, body map[string]any) int {
	if len(x.o.pos) != 1 {
		return x.usage(fmt.Sprintf("environment %s takes one environment, by its id or label", verb))
	}
	reason, err := x.requireReason()
	if err != nil {
		return x.usage(err.Error())
	}
	env, err := x.resolveEnvironment(x.o.pos[0])
	if err != nil {
		return x.envFail(err, nil)
	}
	body["reason"] = reason
	var raw json.RawMessage
	if err := x.c.API("POST", "/environments/"+url.PathEscape(env.ID)+"/"+route, body, &raw); err != nil {
		return x.envFail(err, env)
	}
	if !x.json() {
		fmt.Fprintf(x.stdout, "changed environment %s (%s):\n", printable(env.Label), printable(env.ID))
	}
	return x.printEnvironment(raw)
}

func (x *adminCtx) environmentLabel() int {
	if strings.TrimSpace(x.o.get("label")) == "" {
		return x.usage("environment label needs --label, the new label (1 to 64 characters)")
	}
	return x.environmentChange("label", "label", map[string]any{"label": x.o.get("label")})
}

func (x *adminCtx) environmentDescribe() int {
	if !x.o.has("description") {
		return x.usage(`environment describe needs --description (--description "" clears it)`)
	}
	return x.environmentChange("describe", "describe", map[string]any{"description": x.o.get("description")})
}

func (x *adminCtx) environmentProduction() int {
	on, off := x.o.get("on") == "true", x.o.get("off") == "true"
	if on == off {
		return x.usage("environment production needs --on or --off")
	}
	return x.environmentChange("production", "production", map[string]any{"is_production": on})
}

func (x *adminCtx) environmentMove() int {
	to, err := strconv.Atoi(strings.TrimSpace(x.o.get("to")))
	if err != nil || to < 1 {
		return x.usage("environment move needs --to N, the 1-based place among the active environments")
	}
	return x.environmentChange("move", "move", map[string]any{"position": to})
}

func (x *adminCtx) environmentRetire() int {
	return x.environmentChange("retire", "retire", map[string]any{})
}

// envFail prints a refused environment command in plain words: what the
// code means, then the core's own message, which names the environment and,
// for one in use, how many of each kind use it and in which tenants.
func (x *adminCtx) envFail(err error, env *environmentJSON) int {
	var ae *client.APIError
	if !errors.As(err, &ae) {
		return x.fail(err)
	}
	what := "the environment"
	if env != nil {
		what = "environment " + printable(env.Label) + " (" + printable(env.ID) + ")"
	}
	msg := printable(ae.Message)
	var line string
	switch ae.Code {
	case "unknown_environment":
		line = msg
	case "forbidden":
		line = "only a platform administrator can add or change environments (forbidden)"
	case "scope_forbidden":
		line = "a scope token cannot list or change environments (scope_forbidden)"
	case "reason_required":
		line = "a change needs --reason with at least 8 characters (reason_required)"
	case "missing_field":
		line = "the core is missing a value: " + msg + " (missing_field)"
	case "invalid_label":
		line = "the label was refused: " + msg + " (invalid_label)"
	case "invalid_description":
		line = "the description was refused: " + msg + " (invalid_description)"
	case "invalid_position":
		line = "the place was refused: " + msg + " (invalid_position)"
	case "label_taken":
		line = "another active environment has that label: " + msg + " (label_taken)"
	case "unchanged":
		line = what + " already is as asked; nothing was changed (unchanged)"
	case "environment_retired":
		line = what + " is retired, and a retired environment is never changed (environment_retired)"
	case "environment_not_found":
		line = what + " no longer exists on this core (environment_not_found)"
	case "environment_in_use":
		line = what + " is still in use, so it was not retired (environment_in_use): " + msg +
			"\ntg: move or disable what uses it first (connections, rules and whitelist entries in current policy versions, scopes that are still live)"
	case "invalid_parameter", "invalid_body":
		line = "the core could not read the request: " + msg + " (" + printable(ae.Code) + ")"
	default:
		line = msg + " (" + printable(ae.Code) + ")"
	}
	fmt.Fprintf(x.stderr, "tg: %s\n", line)
	return adminExit(err)
}
