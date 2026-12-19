package admin

import (
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// The caller's own reads (decision D58), under /me. They let an
// agent find out what it may do and why without a person opening the admin
// UI: who it is, the commands it could run, what the simulator would decide,
// its own history, the rules and whitelist entries that apply to it, and its
// scopes. Every one is read-only and may be called with a scope token.
//
// The core answers them (CallerReads) as the token's principal, in the
// tenant and profile of the token's session, exactly as a command or help
// is resolved: the selection headers (X-TG-Tenant, X-TG-Profile) may only
// repeat what the session is bound to, and a session token bound elsewhere
// gets 409 session_mismatch. Every answer is narrowed in the core:
//
//   - a session token sees what applies to its person in the session's
//     tenant and profile;
//   - a scope token sees, further, only what its scope and every scope
//     above it allow, and of the history and the scopes only its own scope
//     and the scopes created from it.
//
// Nothing here writes anything: no audit event, no execution row (the
// simulator spends neither a rate limit nor a scope's budget).

// CallerReads answers the caller's own reads. The core implements it.
type CallerReads interface {
	// Caller says who the caller is and what bounds it.
	Caller(r *http.Request) (*CallerView, error)
	// Catalog returns the commands the caller could run that match q,
	// ordered by pack and path, after q.After, at most q.Limit+1 of them.
	Catalog(r *http.Request, q CatalogQuery) ([]CatalogItem, error)
	// Describe returns one command the caller could run.
	Describe(r *http.Request, packRef, path, environment string) (*CommandDetail, error)
	// Simulate decides a command line as the caller's token would.
	Simulate(r *http.Request, in *CallerSimulateInput) (*SimulateResult, error)
	// Executions returns the caller's own executions, newest first.
	Executions(r *http.Request, f storage.ExecutionFilter) ([]*storage.Execution, error)
	// Policy returns the rules and whitelist entries that apply to the
	// caller, for one pack or ("") all of them.
	Policy(r *http.Request, packID string) (*CallerPolicyView, error)
	// Scopes returns the caller's own scopes, newest first.
	Scopes(r *http.Request, f storage.ScopeFilter) ([]*storage.Scope, error)
}

// CallerView is who the caller is (GET /me/caller).
type CallerView struct {
	Person  PersonName  `json:"person"`
	Tenant  NamedRef    `json:"tenant"`
	Profile *NamedRef   `json:"profile"`
	Session SessionView `json:"session"`
	// Scope is the scope of a scope token, null for a session token;
	// ScopeChain the ids of the scopes above it, its parent first.
	Scope      *ScopeView   `json:"scope"`
	ScopeChain []string     `json:"scope_chain"`
	Limits     CallerLimits `json:"limits"`
}

// NamedRef is an object's id and name.
type NamedRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// CallerLimits are the bounds on the caller as a whole: the earliest expiry
// of its session and every scope in its chain, the calls its own scope has
// left (null for a session token; a child does not draw from its parent),
// and the environment its scope chain is held to (null when none). Limits
// per command are in a command's description and in the simulator's
// effective_limits.
type CallerLimits struct {
	ExpiresAt   time.Time `json:"expires_at"`
	CallsLeft   *int      `json:"calls_left"`
	MaxCalls    *int      `json:"max_calls"`
	Environment *NamedRef `json:"environment"`
}

// CatalogQuery selects commands of the catalog. Text is matched, ignoring
// case, against the command word, the path and the summary.
type CatalogQuery struct {
	Text, PackID, Environment string
	// After is the cursor: the pack id and path of the last item seen,
	// separated by a line break.
	After string
	Limit int
}

// CatalogItem is one command the caller could run.
type CatalogItem struct {
	PackID    string `json:"pack_id"`
	Command   string `json:"command"`
	Path      string `json:"path"`
	Summary   string `json:"summary"`
	Operation string `json:"operation"`
	Risk      string `json:"risk"`
	// FreeForm marks a command whose value carries a whole query (D49):
	// enabling it allows any query the backend login can run against a
	// whitelisted target. ExposesCredentials marks a command that prints a
	// credential; such a command can never run, so it is never listed and
	// the field is always false here.
	FreeForm           bool    `json:"free_form"`
	ExposesCredentials bool    `json:"exposes_credentials"`
	TargetKind         *string `json:"target_kind"`
	SecondaryKind      *string `json:"secondary_target_kind"`
	// NeedsApproval (D153): policy grants the command to the caller only
	// with a person's approval of each run (tg approve).
	NeedsApproval bool `json:"needs_approval"`
}

// CommandDetail describes one command the caller could run (GET
// /me/catalog/{pack_id}/{command_path}), from the grammar of the
// connection the caller would use.
type CommandDetail struct {
	CatalogItem
	Usage           string         `json:"usage"`
	NeedsLocalFiles bool           `json:"needs_local_files"`
	CacheSeconds    int            `json:"cache_seconds"`
	Arguments       []ValueDetail  `json:"arguments"`
	Flags           []ValueDetail  `json:"flags"`
	Target          *TargetDetail  `json:"target"`
	Secondary       *TargetDetail  `json:"secondary_target"`
	Limits          PackLimitsView `json:"limits"`
	Help            string         `json:"help"`
}

// ValueDetail is one argument or flag a caller may give. Name is the
// argument's name or the flag's long form.
type ValueDetail struct {
	Name       string   `json:"name"`
	Short      *string  `json:"short"`
	Required   bool     `json:"required"`
	Repeatable bool     `json:"repeatable"`
	Type       string   `json:"type"`
	Format     *string  `json:"format"`
	Values     []string `json:"values"`
	Min        *int     `json:"min"`
	Max        *int     `json:"max"`
	MaxLength  *int     `json:"max_length"`
	// Target is the target kind the value names, null when none.
	Target   *string `json:"target"`
	FreeForm bool    `json:"free_form"`
}

// TargetDetail is where a command's target, or its secondary target (a
// Jira project or Confluence space inside a site, D56), comes from: flags
// (--repo), arguments (<issue>) and hints (hint:git_remote), in order.
// HasEnvironments says whether the target kind belongs to environments.
type TargetDetail struct {
	Kind            string   `json:"kind"`
	Required        bool     `json:"required"`
	From            []string `json:"from"`
	HasEnvironments bool     `json:"has_environments"`
}

// PackLimitsView is a pack's own limits; a rule may make them tighter.
type PackLimitsView struct {
	TimeoutSeconds int `json:"timeout_seconds"`
	MaxOutputBytes int `json:"max_output_bytes"`
	Concurrency    int `json:"concurrency"`
}

// CallerSimulateInput is the body of POST /me/simulate: a command line as
// the caller would type it after tg, the hints a client would send, the
// --env option and TG_ENV. The tenant and profile are the token's.
type CallerSimulateInput struct {
	Args           []string          `json:"args"`
	Hints          map[string]string `json:"hints"`
	Environment    string            `json:"environment"`
	EnvironmentVar string            `json:"environment_var"`
}

// CallerPolicyView is what applies to the caller (GET /me/policy): the
// rules and whitelist entries, layer by layer, whose subject is the caller
// and which the caller's scope chain can reach. Hidden names the layers
// that also apply but are not listed, because the caller's role may not
// read them (the platform's policy, and a platform profile's rules): the
// simulator still names a rule of theirs when it is the one that decides.
// Scopes lists the target patterns of the token's own scope only (D58): the chain can only narrow, so its own list is what applies, and
// the scopes above it may narrow further. Listing the ancestors would show a
// child its parent's wider patterns and other packs.
type CallerPolicyView struct {
	Layers []CallerPolicyLayer `json:"layers"`
	Hidden []string            `json:"hidden"`
	Scopes []ScopeTargetsView  `json:"scopes"`
}

// CallerPolicyLayer is one layer's part of CallerPolicyView. Version is
// null when the owner has no policy (which denies everything).
type CallerPolicyLayer struct {
	Layer     string               `json:"layer"`
	Version   *PolicyVersionRef    `json:"version"`
	Rules     []RuleView           `json:"rules"`
	Whitelist []WhitelistEntryView `json:"whitelist"`
}

// PolicyVersionRef names a policy version.
type PolicyVersionRef struct {
	ID     string `json:"id"`
	Number int    `json:"number"`
}

// ScopeTargetsView is one scope's own limits on targets.
type ScopeTargetsView struct {
	ScopeID       string            `json:"scope_id"`
	Targets       []ScopeTargetView `json:"allowed_targets"`
	EnvironmentID *string           `json:"environment_id"`
	// Environment is the environment EnvironmentID names, resolved from
	// every environment: a retired one keeps its label, with status
	// retired (D83). Null for none.
	Environment *EnvironmentRef `json:"environment"`
}

// ScopeTargetViews converts a scope's stored target patterns.
func ScopeTargetViews(ts []storage.ScopeTarget) []ScopeTargetView {
	out := []ScopeTargetView{}
	for _, t := range ts {
		out = append(out, ScopeTargetView{PackID: t.PackID, TargetKind: t.TargetKind, Pattern: t.Pattern, ParentTarget: nstr(t.ParentTarget)})
	}
	return out
}

// RuleViewOf and WhitelistViewOf expose the API's views to the core.
//
// An error for a row whose environment list the view cannot show
// (viewEnvironment).
func RuleViewOf(r *storage.Rule, envs EnvironmentIndex) (RuleView, error) { return ruleView(r, envs) }

// WhitelistViewOf is the API's view of a whitelist entry.
func WhitelistViewOf(e *storage.WhitelistEntry, envs EnvironmentIndex) (WhitelistEntryView, error) {
	return whitelistView(e, envs)
}

// SessionViewOf is the API's view of a session.
func SessionViewOf(s *storage.Session) *SessionView { return sessionView(s) }

// ScopeViewOf is the API's view of a scope at now.
func ScopeViewOf(s *storage.Scope, now time.Time, envs EnvironmentIndex) (*ScopeView, error) {
	return scopeView(s, now, envs)
}

// Bounds of the caller's reads.
const (
	// MaxQueryText caps catalog search text, in characters.
	MaxQueryText = 200
	// maxParam caps any other query parameter, in bytes.
	maxParam = 256
)

// params checks a request's query: only the named parameters, each at most
// once, each short and printable. Everything else is refused, so a
// misspelt filter never silently widens a read.
func params(req *request, allowed ...string) (url.Values, error) {
	q, err := url.ParseQuery(req.r.URL.RawQuery)
	if err != nil {
		return nil, errf(http.StatusBadRequest, "invalid_parameter", "the query string is not valid")
	}
	for name, vals := range q {
		if !contains(allowed, name) {
			if len(allowed) == 0 {
				return nil, errf(http.StatusBadRequest, "invalid_parameter", "this endpoint takes no query parameters")
			}
			return nil, errf(http.StatusBadRequest, "invalid_parameter", "unknown query parameter %q; this endpoint takes: %s", printable(name), strings.Join(allowed, ", "))
		}
		if len(vals) != 1 {
			return nil, errf(http.StatusBadRequest, "invalid_parameter", "%s given more than once", name)
		}
		v := vals[0]
		if len(v) > maxParam || !utf8.ValidString(v) || strings.ContainsFunc(v, func(c rune) bool { return c < 0x20 || c == 0x7f }) {
			return nil, errf(http.StatusBadRequest, "invalid_parameter", "%s is not a valid value", name)
		}
	}
	return q, nil
}

func (a *API) callerReads() (CallerReads, error) {
	if a.reads == nil {
		return nil, errf(http.StatusNotImplemented, "not_available", "the caller's reads are not available")
	}
	return a.reads, nil
}

func (a *API) getCaller(req *request) (int, any, error) {
	rd, err := a.callerReads()
	if err != nil {
		return 0, nil, err
	}
	if _, err := params(req); err != nil {
		return 0, nil, err
	}
	v, err := rd.Caller(req.r)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, v, nil
}

func (a *API) searchCatalog(req *request) (int, any, error) {
	rd, err := a.callerReads()
	if err != nil {
		return 0, nil, err
	}
	q, err := params(req, "q", "pack_id", "environment", "cursor", "limit")
	if err != nil {
		return 0, nil, err
	}
	n, err := limit(req)
	if err != nil {
		return 0, nil, err
	}
	after, err := cursor(req)
	if err != nil {
		return 0, nil, err
	}
	if after != "" && !strings.Contains(after, "\n") {
		return 0, nil, errf(http.StatusBadRequest, "invalid_cursor", "the cursor is not valid")
	}
	text := strings.TrimSpace(q.Get("q"))
	if utf8.RuneCountInString(text) > MaxQueryText {
		return 0, nil, errf(http.StatusBadRequest, "invalid_parameter", "q is at most %d characters", MaxQueryText)
	}
	items, err := rd.Catalog(req.r, CatalogQuery{Text: text, PackID: q.Get("pack_id"), Environment: q.Get("environment"), After: after, Limit: n})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, pageOf(items, n, func(c CatalogItem) CatalogItem { return c }, func(c CatalogItem) string { return c.PackID + "\n" + c.Path }), nil
}

func (a *API) describeCaller(req *request) (int, any, error) {
	rd, err := a.callerReads()
	if err != nil {
		return 0, nil, err
	}
	q, err := params(req, "environment")
	if err != nil {
		return 0, nil, err
	}
	path := req.params["command_path"]
	if len(path) > maxParam || strings.TrimSpace(path) != path || path == "" {
		return 0, nil, errf(http.StatusNotFound, "command_not_found", "no such command")
	}
	d, err := rd.Describe(req.r, req.params["pack_id"], path, q.Get("environment"))
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, d, nil
}

func (a *API) simulateCaller(req *request) (int, any, error) {
	rd, err := a.callerReads()
	if err != nil {
		return 0, nil, err
	}
	if _, err := params(req); err != nil {
		return 0, nil, err
	}
	var b CallerSimulateInput
	if err := decode(req, &b); err != nil {
		return 0, nil, err
	}
	if len(b.Args) == 0 {
		return 0, nil, errf(http.StatusUnprocessableEntity, "missing_field", "args holds the command line, starting with the pack's command word")
	}
	res, err := rd.Simulate(req.r, &b)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, res, nil
}

// Decisions and statuses a history filter may name.
var (
	decisions = []string{"allow", "deny", "refused", "limited", "approval"}
	statuses  = []string{"ok", "backend_error", "timeout", "output_limit", "canceled", "not_run"}
)

func (a *API) listCallerExecutions(req *request) (int, any, error) {
	rd, err := a.callerReads()
	if err != nil {
		return 0, nil, err
	}
	q, err := params(req, "pack_id", "command_path", "decision", "status", "cursor", "limit")
	if err != nil {
		return 0, nil, err
	}
	n, err := limit(req)
	if err != nil {
		return 0, nil, err
	}
	before, err := cursor(req)
	if err != nil {
		return 0, nil, err
	}
	f := storage.ExecutionFilter{PackID: q.Get("pack_id"), CommandPath: q.Get("command_path"), Decision: q.Get("decision"),
		Status: q.Get("status"), Before: before, Limit: n}
	if f.Decision != "" && !contains(decisions, f.Decision) {
		return 0, nil, errf(http.StatusBadRequest, "invalid_parameter", "decision must be one of %s", strings.Join(decisions, ", "))
	}
	if f.Status != "" && !contains(statuses, f.Status) {
		return 0, nil, errf(http.StatusBadRequest, "invalid_parameter", "status must be one of %s", strings.Join(statuses, ", "))
	}
	rows, err := rd.Executions(req.r, f)
	if err != nil {
		return 0, nil, err
	}
	envs, err := a.envIndex(req)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, pageOf(rows, n, func(e *storage.Execution) ExecutionView { return executionView(e, envs) }, func(e *storage.Execution) string { return e.ID }), nil
}

func (a *API) getCallerPolicy(req *request) (int, any, error) {
	rd, err := a.callerReads()
	if err != nil {
		return 0, nil, err
	}
	q, err := params(req, "pack_id")
	if err != nil {
		return 0, nil, err
	}
	v, err := rd.Policy(req.r, q.Get("pack_id"))
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, v, nil
}

func (a *API) listCallerScopes(req *request) (int, any, error) {
	rd, err := a.callerReads()
	if err != nil {
		return 0, nil, err
	}
	if _, err := params(req, "cursor", "limit"); err != nil {
		return 0, nil, err
	}
	n, err := limit(req)
	if err != nil {
		return 0, nil, err
	}
	before, err := cursor(req)
	if err != nil {
		return 0, nil, err
	}
	rows, err := rd.Scopes(req.r, storage.ScopeFilter{Before: before, Limit: n})
	if err != nil {
		return 0, nil, err
	}
	envs, err := a.envIndex(req)
	if err != nil {
		return 0, nil, err
	}
	p, err := pageOfErr(rows, n, func(s *storage.Scope) (*ScopeView, error) { return scopeView(s, req.now, envs) }, func(s *storage.Scope) string { return s.ID })
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, p, nil
}
