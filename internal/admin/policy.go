package admin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// Policies, profiles, whitelists, command settings and the simulator.
//
// Each owner (the platform, or one tenant) has one policy. Routes under
// /platform/... work on the platform's (platform administrators only);
// routes under /tenants/{tenant_id}/... on that tenant's (administrators
// change, members read). Every change makes a new version holding the whole
// rule and whitelist set, with the author, the time and the reason, and an
// audit event in the same transaction. A rollback moves the current-version
// pointer back to an earlier version, with its own audit event.

// ---- views ----

// PolicyView is a policy.
type PolicyView struct {
	ID                   string    `json:"id"`
	TenantID             *string   `json:"tenant_id"`
	Name                 string    `json:"name"`
	CurrentVersionID     *string   `json:"current_version_id"`
	CurrentVersionNumber *int      `json:"current_version_number"`
	CreatedAt            time.Time `json:"created_at"`
}

// PolicyVersionView is a policy version.
type PolicyVersionView struct {
	ID             string  `json:"id"`
	PolicyID       string  `json:"policy_id"`
	TenantID       *string `json:"tenant_id"`
	Number         int     `json:"number"`
	AuthorPersonID *string `json:"author_person_id"`
	// Author names the author, also when they are no longer a member of
	// any tenant the reader can see.
	Author    *PersonName `json:"author"`
	Reason    string      `json:"reason"`
	CreatedAt time.Time   `json:"created_at"`
	Current   bool        `json:"current"`
}

// RuleView is a rule.
type RuleView struct {
	ID              string  `json:"id"`
	PolicyVersionID string  `json:"policy_version_id"`
	TenantID        *string `json:"tenant_id"`
	Position        int     `json:"position"`
	Effect          string  `json:"effect"`
	SubjectKind     string  `json:"subject_kind"`
	SubjectID       *string `json:"subject_id"`
	PackID          string  `json:"pack_id"`
	CommandPattern  string  `json:"command_pattern"`
	VersionRange    *string `json:"version_range"`
	EnvironmentID   *string `json:"environment_id"`
	// Environment is the environment EnvironmentID names, resolved from
	// every environment: a retired one keeps its label, with status
	// retired (D83). Null for none.
	Environment         *EnvironmentRef `json:"environment"`
	ArgumentConstraints json.RawMessage `json:"argument_constraints"`
	Limits              json.RawMessage `json:"limits"`
}

func ruleView(r *storage.Rule, envs EnvironmentIndex) (RuleView, error) {
	ac, lim := r.ArgumentConstraints, r.Limits
	if len(ac) == 0 {
		ac = json.RawMessage("{}")
	}
	if len(lim) == 0 {
		lim = json.RawMessage("{}")
	}
	// The view keeps one environment until it shows lists.
	env, err := viewEnvironment("rule", r.ID, r.EnvironmentIDs)
	if err != nil {
		return RuleView{}, err
	}
	return RuleView{ID: r.ID, PolicyVersionID: r.PolicyVersionID, TenantID: nstr(r.TenantID), Position: r.Position, Effect: r.Effect,
		SubjectKind: r.SubjectKind, SubjectID: nstr(r.SubjectID), PackID: r.PackID, CommandPattern: r.CommandPattern,
		VersionRange: nstr(r.VersionRange), EnvironmentID: nstr(env), Environment: envs.Ref(env), ArgumentConstraints: ac, Limits: lim}, nil
}

// WhitelistEntryView is a whitelist entry.
type WhitelistEntryView struct {
	ID              string  `json:"id"`
	PolicyVersionID string  `json:"policy_version_id"`
	TenantID        *string `json:"tenant_id"`
	Position        int     `json:"position"`
	SubjectKind     string  `json:"subject_kind"`
	SubjectID       *string `json:"subject_id"`
	PackID          string  `json:"pack_id"`
	TargetKind      string  `json:"target_kind"`
	Pattern         string  `json:"pattern"`
	EnvironmentID   *string `json:"environment_id"`
	// Environment is the environment EnvironmentID names, resolved from
	// every environment: a retired one keeps its label, with status
	// retired (D83). Null for none.
	Environment *EnvironmentRef `json:"environment"`
	// Level is "primary" for an entry of a primary target kind (a site, a
	// repository, an org) and "secondary" for one inside a parent target
	// (a Jira project or a Confluence space in a site, D56). ParentTarget
	// is that parent, null for a primary entry.
	Level        string  `json:"level"`
	ParentTarget *string `json:"parent_target"`
	// Access is read or write (D146, migration 0011): a read counts only
	// read entries and a write only write entries.
	Access string `json:"access"`
}

// Whitelist entry levels.
const (
	LevelPrimary   = "primary"
	LevelSecondary = "secondary"
)

func whitelistView(e *storage.WhitelistEntry, envs EnvironmentIndex) (WhitelistEntryView, error) {
	level := LevelPrimary
	if e.ParentTarget != "" {
		level = LevelSecondary
	}
	// The view keeps one environment until it shows lists.
	env, err := viewEnvironment("whitelist entry", e.ID, e.EnvironmentIDs)
	if err != nil {
		return WhitelistEntryView{}, err
	}
	return WhitelistEntryView{ID: e.ID, PolicyVersionID: e.PolicyVersionID, TenantID: nstr(e.TenantID), Position: e.Position,
		SubjectKind: e.SubjectKind, SubjectID: nstr(e.SubjectID), PackID: e.PackID, TargetKind: e.TargetKind, Pattern: e.Pattern,
		EnvironmentID: nstr(env), Environment: envs.Ref(env), Level: level, ParentTarget: nstr(e.ParentTarget), Access: storage.AccessOf(e)}, nil
}

// PolicyDetailView is one version of a policy with its rules and whitelist.
// Policy and Version are null for an owner that has no policy yet.
type PolicyDetailView struct {
	Policy    *PolicyView          `json:"policy"`
	Version   *PolicyVersionView   `json:"version"`
	Rules     []RuleView           `json:"rules"`
	Whitelist []WhitelistEntryView `json:"whitelist"`
	// Warnings are about the change just made (D153: an approval rule
	// whose pattern names no write, code inert); left out when none.
	Warnings []PolicyWarning `json:"warnings,omitempty"`
}

// PolicyWarning is one warning about a policy change: the change was made,
// but it may not do what was meant.
type PolicyWarning struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// inertApproval says why an approval rule matches nothing, or "" when it
// can match a request: an approval rule matches a write it names exactly
// and never a read (D153), so a pattern that names no write of any of the
// pack's grammars, such as "*" or a read, is inert.
func inertApproval(pk *pack.Pack, pattern string) string {
	for _, ref := range pk.Grammars {
		if ref.Grammar == nil {
			continue
		}
		for _, cmd := range ref.Grammar.Commands {
			if cmd != nil && policy.MatchRule(storage.EffectApproval, pattern, cmd.Path, cmd.Operation) {
				return ""
			}
		}
	}
	return fmt.Sprintf("the approval rule's command %q names no write of pack %s, so it matches nothing: an approval rule matches only a write it names exactly, never a read or a wildcard", pattern, pk.ID)
}

func policyView(p *storage.Policy, current *storage.PolicyVersion) *PolicyView {
	v := &PolicyView{ID: p.ID, TenantID: nstr(p.TenantID), Name: p.Name, CurrentVersionID: nstr(p.CurrentVersionID), CreatedAt: p.CreatedAt}
	if current != nil {
		n := current.Number
		v.CurrentVersionNumber = &n
	}
	return v
}

func versionView(v *storage.PolicyVersion, currentID string, author *PersonName) *PolicyVersionView {
	return &PolicyVersionView{ID: v.ID, PolicyID: v.PolicyID, TenantID: nstr(v.TenantID), Number: v.Number,
		AuthorPersonID: nstr(v.AuthorPersonID), Author: author, Reason: v.Reason, CreatedAt: v.CreatedAt, Current: v.ID == currentID}
}

// detailOf builds the view of one version; current is the policy's current
// version (for current_version_number).
func detailOf(names *personNames, set *storage.PolicySet, current *storage.PolicyVersion) (PolicyDetailView, error) {
	d := PolicyDetailView{Rules: []RuleView{}, Whitelist: []WhitelistEntryView{}}
	if set == nil || set.Policy == nil {
		return d, nil
	}
	d.Policy = policyView(set.Policy, current)
	if set.Version != nil {
		author, err := names.of(set.Version.AuthorPersonID)
		if err != nil {
			return d, err
		}
		d.Version = versionView(set.Version, set.Policy.CurrentVersionID, author)
	}
	envs, err := names.environments()
	if err != nil {
		return d, err
	}
	for _, r := range set.Rules {
		v, err := ruleView(r, envs)
		if err != nil {
			return d, err
		}
		d.Rules = append(d.Rules, v)
	}
	for _, e := range set.Whitelist {
		v, err := whitelistView(e, envs)
		if err != nil {
			return d, err
		}
		d.Whitelist = append(d.Whitelist, v)
	}
	return d, nil
}

// ProfileView is a profile. Rules and Whitelist hold the profile's rules
// and entries in its owner's current policy version; they are null when the
// caller may not read that policy (a platform profile, read by someone who
// is not a platform administrator).
type ProfileView struct {
	ID          string               `json:"id"`
	TenantID    *string              `json:"tenant_id"`
	Name        string               `json:"name"`
	Description string               `json:"description"`
	Status      string               `json:"status"`
	CreatedAt   time.Time            `json:"created_at"`
	Rules       []RuleView           `json:"rules"`
	Whitelist   []WhitelistEntryView `json:"whitelist"`
}

func profileView(p *storage.Profile) ProfileView {
	return ProfileView{ID: p.ID, TenantID: nstr(p.TenantID), Name: p.Name, Description: p.Description, Status: p.Status, CreatedAt: p.CreatedAt}
}

// CommandSettingView is a tenant's setting for a command.
type CommandSettingView struct {
	TenantID    string     `json:"tenant_id"`
	PackID      string     `json:"pack_id"`
	CommandPath string     `json:"command_path"`
	Enabled     bool       `json:"enabled"`
	ChangedBy   *string    `json:"changed_by"`
	ChangedAt   *time.Time `json:"changed_at"`
}

func settingView(s *storage.CommandSetting) *CommandSettingView {
	if s == nil {
		return nil
	}
	return &CommandSettingView{TenantID: s.TenantID, PackID: s.PackID, CommandPath: s.CommandPath, Enabled: s.Enabled,
		ChangedBy: nstr(s.ChangedBy), ChangedAt: s.ChangedAt}
}

// SimulateInput is the body of the simulator: a command line as an agent
// would type it after tg, the hints a client would send, and the profile and
// environment (as TG_PROFILE, the --env option and TG_ENV).
type SimulateInput struct {
	Args        []string          `json:"args"`
	Hints       map[string]string `json:"hints"`
	Profile     string            `json:"profile"`
	Environment string            `json:"environment"`
	// EnvironmentVar is TG_ENV, which a pack without environments ignores,
	// where Environment (the --env option) is refused by such a pack.
	EnvironmentVar string `json:"environment_var"`
	// Scope is the id of a scope in the tenant to evaluate the command
	// under, as its token would. The caller must own it or
	// administer the tenant.
	Scope string `json:"scope"`
}

// SimulateResult is what the executor would decide, without running
// anything: the same fields the execution log would hold.
type SimulateResult struct {
	Decision         string   `json:"decision"`
	DecisionSource   string   `json:"decision_source"`
	DecisionReason   string   `json:"decision_reason"`
	ExitCode         int      `json:"exit_code"`
	WouldRun         bool     `json:"would_run"`
	Messages         []string `json:"messages"`
	PackID           *string  `json:"pack_id"`
	CommandPath      *string  `json:"command_path"`
	TargetKind       *string  `json:"target_kind"`
	Target           *string  `json:"target"`
	ConnectionID     *string  `json:"connection_id"`
	EnvironmentID    *string  `json:"environment_id"`
	ProfileID        *string  `json:"profile_id"`
	PolicyVersionID  *string  `json:"policy_version_id"`
	RuleID           *string  `json:"rule_id"`
	WhitelistEntryID *string  `json:"whitelist_entry_id"`
	ScopeID          *string  `json:"scope_id"`
	EffectiveLimits  any      `json:"effective_limits"`
	Error            *string  `json:"error"`
	// The secondary target (D56): the kind the command acts in inside its
	// target, the one it names (null when none), and the entry that let it
	// through, as the execution log would hold them.
	SecondaryTargetKind       *string `json:"secondary_target_kind"`
	SecondaryTarget           *string `json:"secondary_target"`
	SecondaryWhitelistEntryID *string `json:"secondary_whitelist_entry_id"`
	// Rule is the rule rule_id names, with its layer, and WhitelistEntry
	// the entry whitelist_entry_id names. They are shown to every
	// caller of the simulator, the platform's included: see DecidingRule.
	Rule           *DecidingRule       `json:"rule"`
	WhitelistEntry *WhitelistEntryView `json:"whitelist_entry"`
	// SecondaryWhitelistEntry is the entry secondary_whitelist_entry_id
	// names.
	SecondaryWhitelistEntry *WhitelistEntryView `json:"secondary_whitelist_entry"`
	// CommandSetting is the tenant's switch for the command as the request
	// reached it (D142): null when the request was refused before the
	// switch was checked.
	CommandSetting *SimulatedSetting `json:"command_setting"`
	// RuleEnvironments is the environment list of the rule rule_id names
	// (D143): null when the rule has none (every environment) or no rule
	// is named; an empty array for a listed rule with no ids.
	RuleEnvironments []EnvironmentRef `json:"rule_environments"`
}

// SimulatedSetting is the switch row that decided a simulated request:
// Row is "environment" (the row for the request's environment, named by
// EnvironmentID), "every" (the row for every environment) or "none" (no
// row, so the command is disabled).
type SimulatedSetting struct {
	EnvironmentID *string `json:"environment_id"`
	Enabled       bool    `json:"enabled"`
	Row           string  `json:"row"`
}

// ---- owner ----

// store is the policy handle of the owner a route works on: the tenant in
// the path, or the platform for /platform routes.
func store(tx storage.Tx, req *request) storage.PolicyStore {
	if req.tenant == nil {
		return tx.Platform().PlatformPolicy()
	}
	return tx.Tenant(req.tenant.ID)
}

func policyName(req *request) string {
	if req.tenant == nil {
		return storage.PlatformPolicyName
	}
	return storage.TenantPolicyName
}

// environments the owner may name, retired ones included (FindEnvironment
// never matches those; the message names them): the tenant's and the
// platform's, or the platform's.
func environments(tx storage.Tx, req *request) ([]*storage.Environment, error) {
	if req.tenant == nil {
		return tx.Platform().PlatformEnvironments()
	}
	return tx.Tenant(req.tenant.ID).AllEnvironments()
}

// ---- reading ----

func (a *API) getPolicy(req *request) (int, any, error) {
	var d PolicyDetailView
	err := a.db.Read(req.ctx, func(tx storage.Tx) error {
		set, err := storage.CurrentSet(store(tx, req))
		if errors.Is(err, storage.ErrNotFound) {
			d, _ = detailOf(nil, nil, nil)
			return nil
		}
		if err != nil {
			return err
		}
		d, err = detailOf(newNames(tx.Platform()), set, set.Version)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, d, nil
}

func (a *API) listPolicyVersions(req *request) (int, any, error) {
	n, err := limit(req)
	if err != nil {
		return 0, nil, err
	}
	after, err := cursor(req)
	if err != nil {
		return 0, nil, err
	}
	below := 0
	if after != "" {
		if below, err = strconv.Atoi(after); err != nil || below <= 0 {
			return 0, nil, errf(http.StatusBadRequest, "invalid_cursor", "the cursor is not valid")
		}
	}
	var rows []*storage.PolicyVersion
	current := ""
	authors := map[string]*PersonName{}
	err = a.db.Read(req.ctx, func(tx storage.Tx) error {
		ps := store(tx, req)
		pol, err := ps.GetPolicy()
		if errors.Is(err, storage.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		current = pol.CurrentVersionID
		all, err := ps.ListPolicyVersions(pol.ID)
		if err != nil {
			return err
		}
		names := newNames(tx.Platform())
		for _, v := range all {
			if below == 0 || v.Number < below {
				rows = append(rows, v)
				if len(rows) > n { // one more than the page: it shows another follows
					break
				}
				if authors[v.ID], err = names.of(v.AuthorPersonID); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, pageOf(rows, n, func(v *storage.PolicyVersion) *PolicyVersionView { return versionView(v, current, authors[v.ID]) },
		func(v *storage.PolicyVersion) string { return strconv.Itoa(v.Number) }), nil
}

func (a *API) getPolicyVersion(req *request) (int, any, error) {
	number, err := strconv.Atoi(req.params["number"])
	if err != nil || number < 1 {
		return 0, nil, errf(http.StatusNotFound, "version_not_found", "no such policy version")
	}
	var d PolicyDetailView
	err = a.db.Read(req.ctx, func(tx storage.Tx) error {
		ps := store(tx, req)
		pol, err := ps.GetPolicy()
		if err != nil {
			return err
		}
		v, err := ps.PolicyVersionByNumber(pol.ID, number)
		if err != nil {
			return err
		}
		set, err := storage.VersionSet(ps, pol, v)
		if err != nil {
			return err
		}
		var cur *storage.PolicyVersion
		if pol.CurrentVersionID != "" {
			if cur, err = ps.GetPolicyVersion(pol.CurrentVersionID); err != nil {
				return err
			}
		}
		d, err = detailOf(newNames(tx.Platform()), set, cur)
		return err
	})
	if errors.Is(err, storage.ErrNotFound) {
		return 0, nil, errf(http.StatusNotFound, "version_not_found", "no such policy version")
	}
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, d, nil
}

// PolicyListItem is one policy in GET /policies.
type PolicyListItem struct {
	PolicyView
	Tenant *storage.Tenant `json:"tenant"`
	pos    int
}

// listPolicies lists every policy: the platform's, then each tenant's.
func (a *API) listPolicies(req *request) (int, any, error) {
	n, err := limit(req)
	if err != nil {
		return 0, nil, err
	}
	after, err := cursor(req)
	if err != nil {
		return 0, nil, err
	}
	var items []PolicyListItem
	err = a.db.Read(req.ctx, func(tx storage.Tx) error {
		p := tx.Platform()
		pols, err := p.ListPolicies()
		if err != nil {
			return err
		}
		// The cursor is the position in this fixed order.
		start := 0
		if after != "" {
			if start, err = strconv.Atoi(after); err != nil || start < 0 || start > len(pols) {
				return errf(http.StatusBadRequest, "invalid_cursor", "the cursor is not valid")
			}
		}
		for i, pol := range pols {
			if i < start {
				continue
			}
			var ps storage.PolicyStore = p.PlatformPolicy()
			item := PolicyListItem{pos: i + 1}
			if pol.TenantID != "" {
				t, err := p.GetTenant(pol.TenantID)
				if err != nil {
					return err
				}
				item.Tenant = t
				ps = tx.Tenant(pol.TenantID)
			}
			var cur *storage.PolicyVersion
			if pol.CurrentVersionID != "" {
				if cur, err = ps.GetPolicyVersion(pol.CurrentVersionID); err != nil {
					return err
				}
			}
			item.PolicyView = *policyView(pol, cur)
			items = append(items, item)
		}
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, pageOf(items, n, func(i PolicyListItem) PolicyListItem { return i }, func(i PolicyListItem) string { return strconv.Itoa(i.pos) }), nil
}

// ---- changing ----

// changePolicy makes a new version of the owner's policy from the current
// one, changed by mutate, with its audit events, in one transaction.
func (a *API) changePolicy(req *request, reason, change string,
	mutate func(tx storage.Tx, rules []*storage.Rule, wl []*storage.WhitelistEntry) ([]*storage.Rule, []*storage.WhitelistEntry, error)) (int, any, error) {
	if err := checkReason(reason); err != nil {
		return 0, nil, err
	}
	var d PolicyDetailView
	err := a.db.Write(req.ctx, func(tx storage.Tx) error {
		var err error
		d, err = writePolicyVersion(tx, req, reason, change, mutate)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, d, nil
}

// errNoChange, returned by a mutate function, makes writePolicyVersion
// write nothing and return a zero view (onboarding, when every rule and
// entry it would add is already there).
var errNoChange = errors.New("no change")

// writePolicyVersion is changePolicy inside the caller's write
// transaction: a new version of the owner's policy from the current one,
// changed by mutate, with its audit events. The admin routes and
// onboarding both change policy through it.
func writePolicyVersion(tx storage.Tx, req *request, reason, change string,
	mutate func(tx storage.Tx, rules []*storage.Rule, wl []*storage.WhitelistEntry) ([]*storage.Rule, []*storage.WhitelistEntry, error)) (PolicyDetailView, error) {
	ps := store(tx, req)
	var rules []*storage.Rule
	var wl []*storage.WhitelistEntry
	var before any
	cur, err := storage.CurrentSet(ps)
	switch {
	case errors.Is(err, storage.ErrNotFound):
	case err != nil:
		return PolicyDetailView{}, err
	default:
		rules, wl = cur.Rules, cur.Whitelist
		if cur.Version != nil {
			before = versionSummary(cur.Version, len(rules), len(wl), "")
		}
	}
	rules, wl, err = mutate(tx, rules, wl)
	if err != nil {
		return PolicyDetailView{}, err
	}
	pol, v, created, err := storage.WriteVersion(ps, policyName(req), req.person.ID, strings.TrimSpace(reason), req.now, rules, wl)
	if err != nil {
		return PolicyDetailView{}, err
	}
	if created {
		if err := ps.AppendAudit(audit(req, storage.ActionPolicyCreate, "policy", pol.ID, nil, pol, reason)); err != nil {
			return PolicyDetailView{}, err
		}
	}
	if err := ps.AppendAudit(audit(req, storage.ActionPolicyVersionCreate, "policy_version", v.ID, before,
		versionSummary(v, len(rules), len(wl), change), reason)); err != nil {
		return PolicyDetailView{}, err
	}
	set, err := storage.VersionSet(ps, pol, v)
	if err != nil {
		return PolicyDetailView{}, err
	}
	return detailOf(newNames(tx.Platform()), set, v)
}

func versionSummary(v *storage.PolicyVersion, rules, entries int, change string) map[string]any {
	m := map[string]any{"policy_id": v.PolicyID, "version_id": v.ID, "number": v.Number, "rules": rules, "whitelist_entries": entries}
	if change != "" {
		m["change"] = change
	}
	return m
}

type ruleBody struct {
	Effect              string          `json:"effect"`
	SubjectKind         string          `json:"subject_kind"`
	SubjectID           string          `json:"subject_id"`
	PackID              string          `json:"pack_id"`
	CommandPattern      string          `json:"command_pattern"`
	VersionRange        string          `json:"version_range"`
	EnvironmentID       string          `json:"environment_id"`
	ArgumentConstraints json.RawMessage `json:"argument_constraints"`
	Limits              json.RawMessage `json:"limits"`
	Reason              string          `json:"reason"`
}

// jsonText is a stored JSON column as text, "{}" when empty.
func jsonText(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return "{}"
	}
	return string(raw)
}

// resolveSubject checks a rule's or entry's subject for the owner and
// returns the id to store.
func (a *API) resolveSubject(tx storage.Tx, req *request, kind, ref string, allowPerson bool) (string, error) {
	p := tx.Platform()
	ps := store(tx, req)
	switch kind {
	case storage.SubjectTenant:
		if req.tenant != nil {
			if ref != "" && ref != req.tenant.ID && ref != req.tenant.Name {
				return "", errf(http.StatusUnprocessableEntity, "invalid_subject", "a tenant's rule or entry applies to that tenant only; leave subject_id out")
			}
			return req.tenant.ID, nil
		}
		if ref == "" {
			return "", nil // every tenant
		}
		t, err := lookupTenant(p, ref)
		if errors.Is(err, storage.ErrNotFound) {
			return "", errf(http.StatusUnprocessableEntity, "unknown_tenant", "no tenant %q", ref)
		}
		if err != nil {
			return "", err
		}
		return t.ID, nil
	case storage.SubjectProfile:
		if ref == "" {
			return "", errf(http.StatusUnprocessableEntity, "missing_field", "subject_id names the profile")
		}
		pr, err := ps.GetProfile(ref)
		if errors.Is(err, storage.ErrNotFound) {
			pr, err = ps.FindProfileByName(ref)
		}
		if errors.Is(err, storage.ErrNotFound) {
			return "", errf(http.StatusUnprocessableEntity, "unknown_profile", "no profile %q belongs to this policy's owner", ref)
		}
		if err != nil {
			return "", err
		}
		return pr.ID, nil
	case storage.SubjectPerson:
		if !allowPerson {
			break
		}
		if ref == "" {
			return "", errf(http.StatusUnprocessableEntity, "missing_field", "subject_id names the person")
		}
		unknown := errf(http.StatusUnprocessableEntity, "unknown_person", "no person %q here", ref)
		if _, err := p.GetPerson(ref); errors.Is(err, storage.ErrNotFound) {
			return "", unknown
		} else if err != nil {
			return "", err
		}
		if req.tenant != nil {
			if _, err := tx.Tenant(req.tenant.ID).Membership(ref); errors.Is(err, storage.ErrNotFound) {
				return "", unknown
			} else if err != nil {
				return "", err
			}
		}
		return ref, nil
	}
	if allowPerson {
		return "", errf(http.StatusUnprocessableEntity, "invalid_subject", "subject_kind must be tenant, profile or person")
	}
	return "", errf(http.StatusUnprocessableEntity, "invalid_subject", "subject_kind must be tenant or profile")
}

func (a *API) checkPack(id string) (*pack.Pack, error) {
	pk := a.packs[id]
	if pk == nil {
		return nil, errf(http.StatusUnprocessableEntity, "unknown_pack", "no pack %q is loaded", id)
	}
	return pk, nil
}

func (a *API) checkEnvironment(tx storage.Tx, req *request, pk *pack.Pack, ref string) (string, error) {
	if ref == "" {
		return "", nil
	}
	if !policy.HasEnvironments(pk) {
		return "", errf(http.StatusUnprocessableEntity, "environment_not_applicable", "pack %s has no environments", pk.ID)
	}
	envs, err := environments(tx, req)
	if err != nil {
		return "", err
	}
	e := FindEnvironment(envs, ref)
	if e == nil {
		return "", unknownEnvironment(envs, ref)
	}
	return e.ID, nil
}

// ruleInput is a rule as an administrator (addRule) or a team policy
// bundle (the import) writes it, before its subject and environment are
// resolved.
type ruleInput struct {
	Effect, PackID, CommandPattern, VersionRange string
	ArgumentConstraints, Limits                  json.RawMessage
}

// checkedRule is a rule that passed checkRule: its pack, and its
// constraints and limits normalised as they are stored.
type checkedRule struct {
	pk                  *pack.Pack
	constraints, limits json.RawMessage
}

// checkRule runs the write-time checks of a rule that need no policy
// version: the effect (allow, deny or approval, D153; a team bundle never
// gets this far with approval, its parse refuses it), the pack, the command
// pattern, the argument constraints against every command the pattern
// covers, the limits, a deny rule taking neither, and the version range.
// Then, once the subject and environment are resolved, fits checks the
// rule against the version it joins. addRule and the bundle import both
// check rules through this pair, in this order, so the two cannot drift.
func (a *API) checkRule(in ruleInput) (*checkedRule, error) {
	switch in.Effect {
	case storage.EffectAllow, storage.EffectDeny, storage.EffectApproval:
	default:
		return nil, errf(http.StatusUnprocessableEntity, "invalid_effect", "effect must be allow, deny or approval")
	}
	pk, err := a.checkPack(in.PackID)
	if err != nil {
		return nil, err
	}
	if err := policy.CheckCommandPattern(in.CommandPattern); err != nil {
		return nil, errf(http.StatusUnprocessableEntity, "invalid_command_pattern", "command_pattern %q %v", in.CommandPattern, err)
	}
	// Argument constraints and limits are checked completely now, against
	// every command the pattern covers, and stored normalised.
	constraints, err := policy.ValidateConstraints(in.ArgumentConstraints, pk, in.CommandPattern)
	if err != nil {
		return nil, errf(http.StatusUnprocessableEntity, "invalid_argument_constraints", "%v", err)
	}
	limits, err := policy.ValidateLimits(in.Limits)
	if err != nil {
		return nil, errf(http.StatusUnprocessableEntity, "invalid_limits", "%v", err)
	}
	if in.Effect == storage.EffectDeny && (string(constraints) != "{}" || string(limits) != "{}") {
		return nil, errf(http.StatusUnprocessableEntity, "not_on_deny",
			"argument_constraints and limits narrow what an allow rule allows; a deny rule takes neither")
	}
	if in.VersionRange != "" {
		if err := pack.CheckVersionRange(in.VersionRange); err != nil || strings.TrimSpace(in.VersionRange) != in.VersionRange {
			return nil, errf(http.StatusUnprocessableEntity, "invalid_version_range", "version_range must be comparators such as \">=1.115.0 <2.0.0\"")
		}
	}
	return &checkedRule{pk: pk, constraints: constraints, limits: limits}, nil
}

// fits checks a resolved rule (nr, built from c) against the rules of the
// version it joins: a policy never holds a rule twice, and two allow rules
// covering a common command may not fill one name differently.
func (c *checkedRule) fits(rules []*storage.Rule, nr *storage.Rule) error {
	for _, r := range rules {
		if sameRule(r, nr) {
			return errf(http.StatusConflict, "duplicate_rule", "the policy already has this rule (%s)", r.ID)
		}
		if policy.GrantEffect(r.Effect) && r.PackID == nr.PackID {
			if name := policy.ConflictingFills(c.pk, r.CommandPattern, r.ArgumentConstraints, nr.CommandPattern, c.constraints); name != "" {
				return errf(http.StatusUnprocessableEntity, "invalid_argument_constraints",
					"rule %s of this policy fills %s with another value when it is absent, for a command both rules cover", r.ID, name)
			}
		}
	}
	return nil
}

func (a *API) addRule(req *request) (int, any, error) {
	var b ruleBody
	if err := decode(req, &b); err != nil {
		return 0, nil, err
	}
	if err := checkReason(b.Reason); err != nil {
		return 0, nil, err
	}
	cr, err := a.checkRule(ruleInput{Effect: b.Effect, PackID: b.PackID, CommandPattern: b.CommandPattern, VersionRange: b.VersionRange,
		ArgumentConstraints: b.ArgumentConstraints, Limits: b.Limits})
	if err != nil {
		return 0, nil, err
	}
	if b.SubjectKind == "" {
		b.SubjectKind = storage.SubjectTenant
	}
	status, out, err := a.changePolicy(req, b.Reason, "rule added", func(tx storage.Tx, rules []*storage.Rule, wl []*storage.WhitelistEntry) ([]*storage.Rule, []*storage.WhitelistEntry, error) {
		subject, err := a.resolveSubject(tx, req, b.SubjectKind, b.SubjectID, true)
		if err != nil {
			return nil, nil, err
		}
		env, err := a.checkEnvironment(tx, req, cr.pk, b.EnvironmentID)
		if err != nil {
			return nil, nil, err
		}
		// One environment from the request until it takes a list.
		nr := &storage.Rule{Effect: b.Effect, SubjectKind: b.SubjectKind, SubjectID: subject, PackID: b.PackID, CommandPattern: b.CommandPattern,
			VersionRange: b.VersionRange, EnvironmentIDs: storage.EnvironmentList(env), ArgumentConstraints: cr.constraints, Limits: cr.limits}
		if err := cr.fits(rules, nr); err != nil {
			return nil, nil, err
		}
		return append(rules, nr), wl, nil
	})
	if err != nil || b.Effect != storage.EffectApproval {
		return status, out, err
	}
	// D153: an approval rule that can match nothing is written, with a
	// warning, as a rule for a command a later grammar adds is.
	if why := inertApproval(cr.pk, b.CommandPattern); why != "" {
		if d, ok := out.(PolicyDetailView); ok {
			d.Warnings = append(d.Warnings, PolicyWarning{Code: "inert", Message: why})
			out = d
		}
	}
	return status, out, nil
}

func (a *API) removeRule(req *request) (int, any, error) {
	var b reasonBody
	if err := decode(req, &b); err != nil {
		return 0, nil, err
	}
	id := req.params["rule_id"]
	return a.changePolicy(req, b.Reason, "rule removed: "+id, func(_ storage.Tx, rules []*storage.Rule, wl []*storage.WhitelistEntry) ([]*storage.Rule, []*storage.WhitelistEntry, error) {
		var out []*storage.Rule
		for _, r := range rules {
			if r.ID != id {
				out = append(out, r)
			}
		}
		if len(out) == len(rules) {
			return nil, nil, errf(http.StatusNotFound, "rule_not_found", "no rule with that id in the current version")
		}
		return out, wl, nil
	})
}

type whitelistBody struct {
	SubjectKind   string `json:"subject_kind"`
	SubjectID     string `json:"subject_id"`
	PackID        string `json:"pack_id"`
	TargetKind    string `json:"target_kind"`
	Pattern       string `json:"pattern"`
	EnvironmentID string `json:"environment_id"`
	ParentTarget  string `json:"parent_target"`
	// Access is read or write (D146); left out, read. Given, it must be one
	// of the two exactly: "" and "Write" are refused.
	Access *string `json:"access"`
	Reason string  `json:"reason"`
}

func (a *API) addWhitelistEntry(req *request) (int, any, error) {
	var b whitelistBody
	if err := decode(req, &b); err != nil {
		return 0, nil, err
	}
	if err := checkReason(b.Reason); err != nil {
		return 0, nil, err
	}
	access := storage.AccessRead
	if b.Access != nil {
		if err := policy.CheckAccess(*b.Access); err != nil {
			return 0, nil, errf(http.StatusUnprocessableEntity, "invalid_access", "access %q: %v", *b.Access, err)
		}
		access = *b.Access
	}
	pk, err := a.checkPack(b.PackID)
	if err != nil {
		return 0, nil, err
	}
	if !policy.HasTargetKind(pk, b.TargetKind) {
		return 0, nil, errf(http.StatusUnprocessableEntity, "unknown_target_kind", "pack %s has no target kind %q", pk.ID, b.TargetKind)
	}
	if err := checkTargetLevel(pk, b.TargetKind, b.ParentTarget, b.Pattern); err != nil {
		return 0, nil, err
	}
	if b.SubjectKind == "" {
		b.SubjectKind = storage.SubjectTenant
	}
	if access == storage.AccessWrite {
		// D149, D153: a tenant's or a profile's write entry is one exact
		// target, or one exact key inside its parent; only the platform's
		// ceiling (its entries for tenants) may name group/*, or "*" for a
		// secondary kind.
		ceiling := req.tenant == nil && b.SubjectKind == storage.SubjectTenant
		if err := policy.CheckWriteEntry(b.TargetKind, b.ParentTarget, b.Pattern, ceiling); err != nil {
			if b.ParentTarget != "" {
				return 0, nil, errf(http.StatusUnprocessableEntity, "invalid_pattern", "a write entry for %s %q in %s: it %v", b.TargetKind, b.Pattern, b.ParentTarget, err)
			}
			return 0, nil, errf(http.StatusUnprocessableEntity, "invalid_pattern", "pattern %q %v", b.Pattern, err)
		}
	}
	return a.changePolicy(req, b.Reason, "whitelist entry added", func(tx storage.Tx, rules []*storage.Rule, wl []*storage.WhitelistEntry) ([]*storage.Rule, []*storage.WhitelistEntry, error) {
		subject, err := a.resolveSubject(tx, req, b.SubjectKind, b.SubjectID, false)
		if err != nil {
			return nil, nil, err
		}
		env, err := a.checkEnvironment(tx, req, pk, b.EnvironmentID)
		if err != nil {
			return nil, nil, err
		}
		// One environment from the request until it takes a list.
		ne := &storage.WhitelistEntry{SubjectKind: b.SubjectKind, SubjectID: subject, PackID: b.PackID, TargetKind: b.TargetKind,
			Pattern: b.Pattern, EnvironmentIDs: storage.EnvironmentList(env), ParentTarget: b.ParentTarget, Access: access}
		for _, e := range wl {
			if sameEntry(e, ne) {
				return nil, nil, errf(http.StatusConflict, "duplicate_entry", "the whitelist already has this entry (%s)", e.ID)
			}
		}
		return rules, append(wl, ne), nil
	})
}

// sameRule reports whether two rules are the same rule: every field but
// the row id, version and position. A policy never holds a rule twice.
func sameRule(r, nr *storage.Rule) bool {
	return r.Effect == nr.Effect && r.SubjectKind == nr.SubjectKind && r.SubjectID == nr.SubjectID && r.PackID == nr.PackID &&
		r.CommandPattern == nr.CommandPattern && r.VersionRange == nr.VersionRange && storage.SameEnvironments(r.EnvironmentIDs, nr.EnvironmentIDs) &&
		jsonText(r.ArgumentConstraints) == jsonText(nr.ArgumentConstraints) && jsonText(r.Limits) == jsonText(nr.Limits)
}

// sameEntry reports whether two whitelist entries are the same entry. A
// read entry and a write entry for the same target are two entries.
func sameEntry(e, ne *storage.WhitelistEntry) bool {
	return e.SubjectKind == ne.SubjectKind && e.SubjectID == ne.SubjectID && e.PackID == ne.PackID && e.TargetKind == ne.TargetKind &&
		e.Pattern == ne.Pattern && storage.SameEnvironments(e.EnvironmentIDs, ne.EnvironmentIDs) && e.ParentTarget == ne.ParentTarget &&
		storage.AccessOf(e) == storage.AccessOf(ne)
}

// checkTargetLevel checks a whitelist entry's or a scope's pattern at the
// level its kind has in the pack (D56). A primary kind takes a target
// pattern (exact, or ending in "/*"; for kind org also a suffix pattern
// "*@<domain>", D150) and no parent. A secondary kind (a
// Jira project, a Confluence space) needs its parent, one exact target of
// the parent kind that the grammar's own formats for that kind accept (a
// value the grammar refuses could never be a request's target, so an entry
// naming it would silently narrow nothing), and takes "*" or one exact key.
func checkTargetLevel(pk *pack.Pack, kind, parent, pattern string) error {
	parentKind := pk.ParentKind(kind)
	if parentKind == "" {
		if parent != "" {
			return errf(http.StatusUnprocessableEntity, "invalid_parent_target", "%s is a primary target kind of pack %s, so the entry takes no parent_target", kind, pk.ID)
		}
		if err := policy.CheckTargetPattern(kind, pattern); err != nil {
			return errf(http.StatusUnprocessableEntity, "invalid_pattern", "pattern %q %v", pattern, err)
		}
		return nil
	}
	if parent == "" {
		return errf(http.StatusUnprocessableEntity, "invalid_parent_target", "%s is inside a %s in pack %s: name the %s in parent_target", kind, parentKind, pk.ID, parentKind)
	}
	if err := policy.CheckParentTarget(parent); err != nil {
		return errf(http.StatusUnprocessableEntity, "invalid_parent_target", "parent_target %q %v", parent, err)
	}
	for _, f := range policy.KindFormats(pk, parentKind) {
		if !grammar.CheckFormat(f, parent) {
			return errf(http.StatusUnprocessableEntity, "invalid_parent_target", "parent_target %q is not a valid %s (%s), so no request could name it", parent, parentKind, f)
		}
	}
	if pattern == policy.AnySecondary {
		return nil
	}
	if strings.HasPrefix(pattern, "~") {
		return errf(http.StatusUnprocessableEntity, "invalid_pattern", "pattern %q is a personal space key, which an entry cannot name; personal spaces are reachable only through \"*\"", pattern)
	}
	if err := policy.CheckSecondaryPattern(pattern); err != nil {
		return errf(http.StatusUnprocessableEntity, "invalid_pattern", "pattern %q %v", pattern, err)
	}
	// An exact key must be one a request could name: the format of the
	// value every source of the kind names (a jira-issue argument names a
	// jira-project key). An entry no request can match would still count
	// as narrowing the site, and say something it does not do.
	formats := policy.KindFormats(pk, kind)
	if len(formats) == 0 {
		return errf(http.StatusUnprocessableEntity, "invalid_pattern", "no command of pack %s names a %s, so only \"*\" can match", pk.ID, kind)
	}
	for _, f := range formats {
		vf := grammar.SecondaryValueFormat(f)
		if !grammar.CheckFormat(vf, pattern) {
			return errf(http.StatusUnprocessableEntity, "invalid_pattern", "pattern %q is not a valid %s (format %s), so no request could name it", pattern, kind, vf)
		}
		// twg's --space also takes a space id (its listing: "space ID, key,
		// ... or exact name"), so an all-digit key could reach the space
		// whose id it is. A request may still give one; only "*" matches it.
		if vf == "confluence-space" && allDigits(pattern) {
			return errf(http.StatusUnprocessableEntity, "invalid_pattern", "pattern %q is all digits, which the backend may read as a space id and so reach another space; use the space's key, or \"*\"", pattern)
		}
	}
	return nil
}

// allDigits reports whether s is one or more ASCII digits.
func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func (a *API) removeWhitelistEntry(req *request) (int, any, error) {
	var b reasonBody
	if err := decode(req, &b); err != nil {
		return 0, nil, err
	}
	id := req.params["entry_id"]
	return a.changePolicy(req, b.Reason, "whitelist entry removed: "+id, func(_ storage.Tx, rules []*storage.Rule, wl []*storage.WhitelistEntry) ([]*storage.Rule, []*storage.WhitelistEntry, error) {
		var out []*storage.WhitelistEntry
		for _, e := range wl {
			if e.ID != id {
				out = append(out, e)
			}
		}
		if len(out) == len(wl) {
			return nil, nil, errf(http.StatusNotFound, "entry_not_found", "no whitelist entry with that id in the current version")
		}
		return rules, out, nil
	})
}

type rollbackBody struct {
	Version int    `json:"version"`
	Reason  string `json:"reason"`
}

// rollback makes an earlier version current again by moving the pointer.
// No version is written; the next change makes a new version from it.
func (a *API) rollback(req *request) (int, any, error) {
	var b rollbackBody
	if err := decode(req, &b); err != nil {
		return 0, nil, err
	}
	if err := checkReason(b.Reason); err != nil {
		return 0, nil, err
	}
	var d PolicyDetailView
	err := a.db.Write(req.ctx, func(tx storage.Tx) error {
		ps := store(tx, req)
		pol, err := ps.GetPolicy()
		if errors.Is(err, storage.ErrNotFound) {
			return errf(http.StatusNotFound, "version_not_found", "there is no policy to roll back")
		}
		if err != nil {
			return err
		}
		target, err := ps.PolicyVersionByNumber(pol.ID, b.Version)
		if errors.Is(err, storage.ErrNotFound) {
			return errf(http.StatusNotFound, "version_not_found", "no version %d of this policy", b.Version)
		}
		if err != nil {
			return err
		}
		if target.ID == pol.CurrentVersionID {
			return errf(http.StatusConflict, "already_current", "version %d is already current", b.Version)
		}
		// A retired environment is never used again (D83): a version whose
		// rules or entries name one does not become current.
		if names, err := retiredIn(tx, ps, target.ID); err != nil {
			return err
		} else if len(names) > 0 {
			return errf(http.StatusConflict, "environment_retired",
				"version %d names the retired environments %s, and a retired environment is never used again: roll back to another version, or change the current one", b.Version, strings.Join(names, ", "))
		}
		var before any
		if pol.CurrentVersionID != "" {
			cur, err := ps.GetPolicyVersion(pol.CurrentVersionID)
			if err != nil {
				return err
			}
			before = map[string]any{"policy_id": pol.ID, "current_version_id": cur.ID, "number": cur.Number}
		}
		if err := ps.SetCurrentVersion(pol.ID, target.ID); err != nil {
			return err
		}
		pol.CurrentVersionID = target.ID
		if err := ps.AppendAudit(audit(req, storage.ActionPolicyRollback, "policy", pol.ID, before,
			map[string]any{"policy_id": pol.ID, "current_version_id": target.ID, "number": target.Number}, b.Reason)); err != nil {
			return err
		}
		set, err := storage.VersionSet(ps, pol, target)
		if err != nil {
			return err
		}
		d, err = detailOf(newNames(tx.Platform()), set, target)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, d, nil
}

// retiredIn names, by label and id, the retired environments a version's
// rules and whitelist entries name.
func retiredIn(tx storage.Tx, ps storage.PolicyStore, versionID string) ([]string, error) {
	all, err := tx.Platform().PlatformEnvironments()
	if err != nil {
		return nil, err
	}
	idx := EnvironmentIndexOf(all)
	rules, err := ps.ListRules(versionID)
	if err != nil {
		return nil, err
	}
	entries, err := ps.ListWhitelist(versionID)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, r := range rules {
		ids = append(ids, r.EnvironmentIDs...)
	}
	for _, e := range entries {
		ids = append(ids, e.EnvironmentIDs...)
	}
	seen := map[string]bool{}
	var out []string
	for _, id := range ids {
		if e := idx[id]; e != nil && e.Status != storage.EnvironmentActive && !seen[id] {
			seen[id] = true
			out = append(out, EnvironmentText(e))
		}
	}
	return out, nil
}

// ---- profiles ----

var profileNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// profileRules fills a profile view with its rules and entries from its
// owner's current version.
func profileRules(ps storage.PolicyStore, v *ProfileView, envs EnvironmentIndex) error {
	v.Rules, v.Whitelist = []RuleView{}, []WhitelistEntryView{}
	set, err := storage.CurrentSet(ps)
	if errors.Is(err, storage.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, r := range set.Rules {
		if r.SubjectKind == storage.SubjectProfile && r.SubjectID == v.ID {
			rv, err := ruleView(r, envs)
			if err != nil {
				return err
			}
			v.Rules = append(v.Rules, rv)
		}
	}
	for _, e := range set.Whitelist {
		if e.SubjectKind == storage.SubjectProfile && e.SubjectID == v.ID {
			wv, err := whitelistView(e, envs)
			if err != nil {
				return err
			}
			v.Whitelist = append(v.Whitelist, wv)
		}
	}
	return nil
}

// listProfiles lists the owner's profiles; for a tenant, its own and then
// the platform's, which it may also use.
func (a *API) listProfiles(req *request) (int, any, error) {
	n, err := limit(req)
	if err != nil {
		return 0, nil, err
	}
	after, err := cursor(req)
	if err != nil {
		return 0, nil, err
	}
	var rows []*storage.Profile
	err = a.db.Read(req.ctx, func(tx storage.Tx) error {
		own, err := store(tx, req).ListProfiles()
		if err != nil {
			return err
		}
		rows = own
		if req.tenant != nil {
			plat, err := tx.Platform().PlatformPolicy().ListProfiles()
			if err != nil {
				return err
			}
			rows = append(rows, plat...)
		}
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	// The cursor is the position in this fixed order.
	start := 0
	if after != "" {
		if start, err = strconv.Atoi(after); err != nil || start < 0 || start > len(rows) {
			return 0, nil, errf(http.StatusBadRequest, "invalid_cursor", "the cursor is not valid")
		}
	}
	type indexed struct {
		i int
		p *storage.Profile
	}
	var page []indexed
	for i := start; i < len(rows); i++ {
		page = append(page, indexed{i + 1, rows[i]})
	}
	return http.StatusOK, pageOf(page, n, func(x indexed) ProfileView { return profileView(x.p) }, func(x indexed) string { return strconv.Itoa(x.i) }), nil
}

type profileBody struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Reason      string `json:"reason"`
}

func (a *API) createProfile(req *request) (int, any, error) {
	var b profileBody
	if err := decode(req, &b); err != nil {
		return 0, nil, err
	}
	if err := checkReason(b.Reason); err != nil {
		return 0, nil, err
	}
	if !profileNameRe.MatchString(b.Name) {
		return 0, nil, errf(http.StatusUnprocessableEntity, "invalid_name", "a profile name is 1 to 64 lower-case letters, digits, dots, dashes or underscores")
	}
	if len(b.Description) > 500 || strings.ContainsAny(b.Description, "\x00\r\n") {
		return 0, nil, errf(http.StatusUnprocessableEntity, "invalid_description", "description is one line of at most 500 characters")
	}
	// D151: what a bundle refuses (controls, bidirectional and other
	// invisible format characters) is refused here, so an export never
	// meets it.
	if why := policy.BadText(b.Description); why != "" {
		return 0, nil, errf(http.StatusUnprocessableEntity, "invalid_description", "the description %s", why)
	}
	pr := &storage.Profile{ID: ids.New(), Name: b.Name, Description: b.Description, Status: storage.StatusActive, CreatedAt: req.now}
	err := a.db.Write(req.ctx, func(tx storage.Tx) error {
		ps := store(tx, req)
		if err := profileNameFree(tx, req, b.Name); err != nil {
			return err
		}
		if err := ps.InsertProfile(pr); err != nil {
			return err
		}
		return ps.AppendAudit(audit(req, storage.ActionProfileCreate, "profile", pr.ID, nil, pr, b.Reason))
	})
	if errors.Is(err, storage.ErrConflict) {
		return 0, nil, errf(http.StatusConflict, "name_taken", "a profile with that name exists")
	}
	if err != nil {
		return 0, nil, err
	}
	v := profileView(pr)
	v.Rules, v.Whitelist = []RuleView{}, []WhitelistEntryView{}
	return http.StatusCreated, v, nil
}

// profileNameFree refuses a name a new profile of the route's owner may not
// take. Names are looked up among the tenant's profiles before the
// platform's, so a tenant profile may not take a platform profile's name (it
// would silently replace it for the tenant's members), and a platform
// profile may not take a name any tenant already uses. createProfile and
// the bundle import both check through it.
func profileNameFree(tx storage.Tx, req *request, name string) error {
	if req.tenant != nil {
		if _, err := tx.Platform().PlatformPolicy().FindProfileByName(name); err == nil {
			return errf(http.StatusConflict, "name_taken", "a platform profile is named %q; a tenant profile cannot take its name", name)
		} else if !errors.Is(err, storage.ErrNotFound) {
			return err
		}
		return nil
	}
	if n, err := tx.Platform().CountTenantProfilesNamed(name); err != nil {
		return err
	} else if n > 0 {
		return errf(http.StatusConflict, "name_taken", "a tenant profile is named %q; a platform profile cannot take its name", name)
	}
	return nil
}

// findProfile finds a profile the route may show: the owner's own, or for a
// tenant route also a platform profile. ownStore is the store it was found
// in.
func findProfile(tx storage.Tx, req *request, id string) (*storage.Profile, storage.PolicyStore, error) {
	ps := store(tx, req)
	pr, err := ps.GetProfile(id)
	if err == nil {
		return pr, ps, nil
	}
	if !errors.Is(err, storage.ErrNotFound) || req.tenant == nil {
		return nil, nil, err
	}
	pp := tx.Platform().PlatformPolicy()
	pr, err = pp.GetProfile(id)
	return pr, pp, err
}

func (a *API) getProfile(req *request) (int, any, error) {
	var v ProfileView
	err := a.db.Read(req.ctx, func(tx storage.Tx) error {
		pr, ps, err := findProfile(tx, req, req.params["profile_id"])
		if err != nil {
			return err
		}
		v = profileView(pr)
		if pr.TenantID == "" && !req.person.IsPlatformAdmin {
			return nil // the platform policy is for platform administrators to read
		}
		envs, err := envIndexTx(tx)
		if err != nil {
			return err
		}
		return profileRules(ps, &v, envs)
	})
	if errors.Is(err, storage.ErrNotFound) {
		return 0, nil, errf(http.StatusNotFound, "profile_not_found", "no profile with that id here")
	}
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, v, nil
}

func (a *API) disableProfile(req *request) (int, any, error) {
	var b reasonBody
	if err := decode(req, &b); err != nil {
		return 0, nil, err
	}
	if err := checkReason(b.Reason); err != nil {
		return 0, nil, err
	}
	var v ProfileView
	err := a.db.Write(req.ctx, func(tx storage.Tx) error {
		ps := store(tx, req)
		pr, err := ps.GetProfile(req.params["profile_id"])
		if errors.Is(err, storage.ErrNotFound) {
			return errf(http.StatusNotFound, "profile_not_found", "no profile with that id here")
		}
		if err != nil {
			return err
		}
		if pr.Status == storage.StatusDisabled {
			return errf(http.StatusConflict, "already_disabled", "the profile is already disabled")
		}
		before := *pr
		pr.Status = storage.StatusDisabled
		if err := ps.SetProfileStatus(pr.ID, pr.Status); err != nil {
			return err
		}
		if err := ps.AppendAudit(audit(req, storage.ActionProfileDisable, "profile", pr.ID, before, pr, b.Reason)); err != nil {
			return err
		}
		v = profileView(pr)
		envs, err := envIndexTx(tx)
		if err != nil {
			return err
		}
		return profileRules(ps, &v, envs)
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, v, nil
}

type defaultProfileBody struct {
	Profile string `json:"profile"`
	Reason  string `json:"reason"`
}

// setDefaultProfile is what `tg use --profile` calls: the profile used for
// requests in the person's default tenant when TG_PROFILE is not set. An
// empty profile clears it. The profile must be one the default tenant may
// use (its own or a platform profile) and active. The reason is optional.
func (a *API) setDefaultProfile(req *request) (int, any, error) {
	var b defaultProfileBody
	if err := decode(req, &b); err != nil {
		return 0, nil, err
	}
	reason := strings.TrimSpace(b.Reason)
	if reason == "" {
		reason = "chosen with tg use --profile"
	}
	ref := strings.TrimSpace(b.Profile)
	var out *ProfileView
	err := a.db.Write(req.ctx, func(tx storage.Tx) error {
		p := tx.Platform()
		person, err := p.GetPerson(req.person.ID)
		if err != nil {
			return err
		}
		newID := ""
		if ref != "" {
			if person.DefaultTenantID == "" {
				return errf(http.StatusConflict, "no_default_tenant", "choose a default tenant first with tg use <tenant>")
			}
			ts := tx.Tenant(person.DefaultTenantID)
			pr, err := ProfileFor(p, ts, ref)
			if errors.Is(err, storage.ErrNotFound) {
				return errf(http.StatusNotFound, "profile_not_found", "no profile %q is available in your default tenant", ref)
			}
			if err != nil {
				return err
			}
			if pr.Status != storage.StatusActive {
				return errf(http.StatusConflict, "profile_disabled", "profile %q is disabled", pr.Name)
			}
			newID = pr.ID
			v := profileView(pr)
			out = &v
		}
		if newID == person.DefaultProfileID {
			return nil
		}
		if err := p.SetDefaultProfile(person.ID, newID); err != nil {
			return err
		}
		return p.AppendAudit(audit(req, storage.ActionPersonProfile, "person", person.ID,
			map[string]any{"default_profile_id": nstr(person.DefaultProfileID), "default_tenant_id": nstr(person.DefaultTenantID)},
			map[string]any{"default_profile_id": nstr(newID), "default_tenant_id": nstr(person.DefaultTenantID)}, reason))
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, map[string]any{"default_profile": out}, nil
}

// ProfileFor finds a profile a tenant may use: by id (its own or the
// platform's), then by name among its own, then among the platform's. The
// core's request path uses the same order.
func ProfileFor(p storage.PlatformScope, ts storage.TenantScope, ref string) (*storage.Profile, error) {
	stores := []storage.PolicyStore{ts, p.PlatformPolicy()}
	if ids.Valid(ref) {
		for _, s := range stores {
			pr, err := s.GetProfile(ref)
			if err == nil || !errors.Is(err, storage.ErrNotFound) {
				return pr, err
			}
		}
	}
	for _, s := range stores {
		pr, err := s.FindProfileByName(ref)
		if err == nil || !errors.Is(err, storage.ErrNotFound) {
			return pr, err
		}
	}
	return nil, storage.ErrNotFound
}

// ---- command settings and review ----

type commandSettingBody struct {
	Enabled *bool  `json:"enabled"`
	Reason  string `json:"reason"`
}

// setCommandEnabled switches a command on or off for the tenant. Enabling
// is refused for a command that is not a read, or that is new, changed or
// removed in the catalog. Disabling is always allowed. Setting what is
// already set changes nothing and writes no event.
func (a *API) setCommandEnabled(req *request) (int, any, error) {
	var b commandSettingBody
	if err := decode(req, &b); err != nil {
		return 0, nil, err
	}
	// The reason is optional here (D54).
	reason, err := optionalReason(b.Reason)
	if err != nil {
		return 0, nil, err
	}
	b.Reason = reason
	if b.Enabled == nil {
		return 0, nil, errf(http.StatusUnprocessableEntity, "missing_field", "enabled is required")
	}
	packID, path := req.params["pack_id"], req.params["command_path"]
	var out *CommandSettingView
	err = a.db.Write(req.ctx, func(tx storage.Tx) error {
		var err error
		out, _, err = switchCommand(tx, req, packID, path, *b.Enabled, b.Reason, a.writes)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}

// switchCommand is setCommandEnabled inside the caller's write
// transaction: it refuses to enable a command that prints a credential, is
// new, changed or removed in the catalog, or is not a read, except a write
// of a pack in writes (config.yaml's writes.enabled, D146), which also needs
// a reason (D149); and it reports whether the setting changed (an unchanged
// one writes no event). The admin route, onboarding and the bundle
// import switch commands through it; only the admin route passes writes, so
// onboarding and an import never enable a write.
func switchCommand(tx storage.Tx, req *request, packID, path string, enabled bool, reason string, writes map[string]bool) (*CommandSettingView, bool, error) {
	p, ts := tx.Platform(), tx.Tenant(req.tenant.ID)
	cmd, err := p.FindCommand(packID, path)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, false, errf(http.StatusNotFound, "command_not_found", "no command %q in pack %q", path, packID)
	}
	if err != nil {
		return nil, false, err
	}
	if enabled {
		if err := enableRefusal(cmd, packID, path, writes); err != nil {
			return nil, false, err
		}
		if cmd.Operation == policy.OperationWrite && len(strings.TrimSpace(reason)) < MinReason {
			// D149: enabling a write needs a reason, as every other change
			// that requires one does (D54 makes it optional for every other
			// command).
			return nil, false, errf(http.StatusUnprocessableEntity, "reason_required", "%s %s is a write: enabling it needs a reason of at least %d characters (--reason \"<why>\")", packID, path, MinReason)
		}
	}
	// The every-environment row, until the switch's API takes an
	// environment (D142).
	cur, err := ts.GetCommandSetting(packID, path, "")
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		return nil, false, err
	}
	if (cur == nil && !enabled) || (cur != nil && cur.Enabled == enabled) {
		if cur == nil {
			cur = &storage.CommandSetting{TenantID: req.tenant.ID, PackID: packID, CommandPath: path}
		}
		return settingView(cur), false, nil
	}
	at := req.now
	s := &storage.CommandSetting{PackID: packID, CommandPath: path, Enabled: enabled, ChangedBy: req.person.ID, ChangedAt: &at}
	if err := ts.PutCommandSetting(s); err != nil {
		return nil, false, err
	}
	action := storage.ActionCommandDisable
	if s.Enabled {
		action = storage.ActionCommandEnable
	}
	out := settingView(s)
	var after any = out
	if s.Enabled {
		// D146: an enable's image says what kind of command was switched
		// on, so a write's enable stands out in the audit trail.
		after = struct {
			*CommandSettingView
			Operation string `json:"operation"`
		}{out, cmd.Operation}
	}
	return out, true, ts.AppendAudit(audit(req, action, "command_setting", packID+" "+path, settingView(cur), after, reason))
}

// enableRefusal is why a catalog command cannot be enabled, or nil: it
// prints a credential, is new, changed or removed in the catalog, or is not
// a read, unless it is a write of a pack in writes (config.yaml's
// writes.enabled, D146). switchCommand refuses with it, and the bundle
// import's plan reports it without writing (with no writes: a bundle never
// enables a write).
func enableRefusal(cmd *storage.Command, packID, path string, writes map[string]bool) *apiError {
	switch {
	case cmd.Operation == policy.OperationWrite && !writes[packID]:
		return errf(http.StatusConflict, "operation_not_available", "%s %s is a write, and writes of %s are off on this core (config.yaml writes.enabled); a write is never enabled by a bundle, onboarding or a policy file", packID, path, packID)
	case cmd.Operation != policy.OperationRead && cmd.Operation != policy.OperationWrite:
		return errf(http.StatusConflict, "operation_not_available", "%s %s is a %s operation; only reads and writes can be enabled in this release", packID, path, cmd.Operation)
	case cmd.ExposesCredentials:
		return errf(http.StatusConflict, "operation_not_available", "%s %s prints a credential in its normal output; such commands stay disabled", packID, path)
	case cmd.ReviewState == storage.ReviewNew || cmd.ReviewState == storage.ReviewChanged:
		return errf(http.StatusConflict, "review_required", "%s %s is %s in the catalog; a platform administrator must review it first", packID, path, cmd.ReviewState)
	case cmd.ReviewState == storage.ReviewRemoved:
		return errf(http.StatusConflict, "command_removed", "%s %s is no longer in any grammar", packID, path)
	}
	return nil
}

// markCommandReviewed sets a new or changed command to reviewed. It enables
// it for no tenant.
func (a *API) markCommandReviewed(req *request) (int, any, error) {
	var b reasonBody
	if err := decode(req, &b); err != nil {
		return 0, nil, err
	}
	// The reason is optional here (D54).
	reason, err := optionalReason(b.Reason)
	if err != nil {
		return 0, nil, err
	}
	b.Reason = reason
	var cmd *storage.Command
	err = a.db.Write(req.ctx, func(tx storage.Tx) error {
		p := tx.Platform()
		var err error
		cmd, err = p.GetCommand(req.params["command_id"])
		if errors.Is(err, storage.ErrNotFound) {
			return errf(http.StatusNotFound, "command_not_found", "no command with that id")
		}
		if err != nil {
			return err
		}
		return reviewCommand(tx, req, cmd, b.Reason)
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, cmd, nil
}

// reviewCommand is markCommandReviewed inside the caller's write
// transaction, for a caller the route table (or onboarding) has
// already found to be a platform administrator: it sets a new or changed
// command to reviewed, with its platform audit event.
func reviewCommand(tx storage.Tx, req *request, cmd *storage.Command, reason string) error {
	if !req.person.IsPlatformAdmin {
		return errf(http.StatusForbidden, "forbidden", "only a platform administrator may do this")
	}
	p := tx.Platform()
	switch cmd.ReviewState {
	case storage.ReviewReviewed:
		return errf(http.StatusConflict, "already_reviewed", "the command is already reviewed")
	case storage.ReviewRemoved:
		return errf(http.StatusConflict, "command_removed", "the command is no longer in any grammar")
	}
	before := map[string]any{"pack_id": cmd.PackID, "path": cmd.Path, "review_state": cmd.ReviewState, "schema_hash": cmd.SchemaHash}
	cmd.ReviewState = storage.ReviewReviewed
	if err := p.UpdateCommand(cmd); err != nil {
		return err
	}
	after := map[string]any{"pack_id": cmd.PackID, "path": cmd.Path, "review_state": cmd.ReviewState, "schema_hash": cmd.SchemaHash}
	return p.AppendAudit(audit(req, storage.ActionCommandReview, "command", cmd.ID, before, after, reason))
}

// ---- simulator ----

// policyTest asks the core what it would decide for a command line, as the
// caller in the tenant, without running anything.
func (a *API) policyTest(req *request) (int, any, error) {
	var b SimulateInput
	if err := decode(req, &b); err != nil {
		return 0, nil, err
	}
	if len(b.Args) == 0 {
		return 0, nil, errf(http.StatusUnprocessableEntity, "missing_field", "args holds the command line, starting with the pack's command word")
	}
	if a.simulate == nil {
		return 0, nil, errf(http.StatusNotImplemented, "not_available", "the simulator is not available")
	}
	res, err := a.simulate(req.r, req.tenant.ID, &b)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, res, nil
}
