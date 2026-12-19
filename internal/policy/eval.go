// Package policy decides whether a parsed request may run, from rules and
// whitelists held in the database, and reads the policy.yaml file
// of earlier stages for its one-time import.
//
// The rules are compiled into a Set per policy version. Versions never
// change once written, so a compiled Set is valid for as long as its version
// exists, and the core keeps them in memory keyed by version id: a decision
// reads nothing from the database, and a change (a new current version) is
// used on the next request.
//
// # Evaluation
//
// A request is checked against layers, in this order: the platform, the
// tenant, and the profile when one is chosen. Every layer must allow; each
// can only narrow what the one before it allowed, so a tenant can never
// allow what the platform does not.
//
// Within one layer the rules that match the request are found (pack, command
// pattern, subject, and the optional version range and environment). For a
// write (anything but a read) an allow rule matches only when its pattern is
// the command exactly ("*" and "mr *" never do), and an allow rule with no
// environment list does not match in an environment marked production
// (D144); deny rules match by pattern as for a read (MatchRule). An
// approval rule (D153) matches like an allow on a write and never matches a
// read. If any matching rule is a deny, the layer denies, naming the first
// deny rule by position. Otherwise, if any matching rule is an approval,
// the layer grants with approval, naming the first approval rule;
// otherwise, if any is an allow, the layer allows, naming the first allow
// rule by position. Otherwise the layer denies and names no rule. A layer
// with no policy denies.
//
// When every layer grants, the decision names the deciding rule of the
// last layer (the profile's when one is chosen, otherwise the tenant's),
// and that rule's policy version; when any layer's deciding rule is an
// approval, the decision is an approval (Decision.Approval, naming that
// rule), so a later layer's allow never removes an earlier layer's
// approval. A denial names the first layer that denied, its
// rule (if a deny rule decided) and its version. Rules are stored with a
// position and versions never change, so the same request against the same
// versions always gives the same decision and names the same rule.
//
// Then the whitelist, for a command that has a target (its grammar names
// where the target comes from). A command whose target could not be worked
// out is denied: the gateway never lets a backend fall back to its own
// default. The target must match the platform's whitelist when the platform
// has entries for that pack and target kind (otherwise the platform sets no
// ceiling), the tenant's whitelist, and the chosen profile's whitelist. An
// empty tenant or profile whitelist reaches nothing. The decision names the
// matching entry of the last whitelist checked (profile, else tenant). A
// whitelist denial has source "whitelist", names no rule, and names the
// version whose whitelist denied; an allow keeps source "policy".
//
// An entry has an access (D146, migration 0011): a read counts only read
// entries and a write only write entries, so a write entry never changes a
// read decision. For a write every layer must let the target through, the
// platform's included: a layer with no write entry for the pack and kind
// denies it (Entry.Grants, strictWhitelist).
//
// Then the secondary target (decision D56), for a command that acts
// in one (a Jira project or Confluence space inside the site): every layer
// that has entries of that kind for the request's target lets the request
// through only with a matching entry, "*" (which also matches a command
// that names none) or the exact key; a layer with none does not narrow that
// level. A write (D153) needs a write entry of the kind at every layer and
// must name the project or page: a tenant's and a profile's write entries
// are exact keys, "*" only in the platform's ceiling. See secondaryDecision.
//
// # Subjects
//
// Platform and tenant layers use their policy's rules whose subject is
// `tenant` (subject id empty for every tenant, or the request's tenant) or
// `person` (the request's person). The profile layer uses the rules, in the
// profile owner's policy, whose subject is that profile. Whitelist entries
// follow the same rule with subjects `tenant` and `profile`.
//
// # Optional matchers
//
// A rule's version range, when set, matches only a request whose connection
// pins a backend version inside the range. A range that cannot be evaluated
// (an unknown version, or a range that does not parse) fails closed: it
// matches for a deny rule and not for an allow rule. A rule's or entry's
// environment list (D143), when it has one, matches only requests in one
// of its environments; with none it matches any environment, or none. A
// listed rule or entry with no ids (only a hand-made row) fails closed the
// same way: a deny rule matches, an allow rule and an entry do not
// (envlists.go).
//
// # Constraints, limits and scopes
//
// On an allow, the Decision carries the argument constraints and limits of
// every matching allow rule in every layer; all of them apply
// (constraints.go, limits.go). The scope of a scope token is checked after
// the whitelist (scope.go).
package policy

import (
	"fmt"
	"strings"

	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// Decision sources this package produces. They are the execution log's
// decision_source values.
const (
	SourcePolicy    = "policy"
	SourceWhitelist = "whitelist"
)

// Rule is a compiled rule.
type Rule struct {
	ID, Effect, SubjectKind, SubjectID, Pack, Pattern, VersionRange string
	// Environments is the rule's environment list (D143): nil for every
	// environment, else the ids it holds; a non-nil empty list fails
	// closed (envlists.go).
	Environments []string

	// The rule's argument constraints and limits, decoded when
	// the version is compiled. An error makes every request the rule
	// allows deny.
	Constraints    *Constraints
	ConstraintsErr error
	Limits         *Limits
	LimitsErr      error
}

// Entry is a compiled whitelist entry.
type Entry struct {
	ID, SubjectKind, SubjectID, Pack, TargetKind, Pattern string
	// Environments is the entry's environment list, as Rule.Environments.
	Environments []string
	// Parent is the primary target a secondary entry belongs to (D56): the
	// site of a project, space or page entry. "" for a primary entry.
	Parent string
	// Access is storage.AccessRead or storage.AccessWrite (D146, migration
	// 0011); "" is read. A write request counts only write entries and a
	// read only read entries (Grants).
	Access string
}

// Grants reports whether the entry counts for a request of operation op
// (pack.Command.Operation): a read entry for a read (a request built with
// no operation is a read), a write entry for a write, and nothing for any
// other operation (execute and deploy, refused before policy anyway), so
// such a request is denied by the whitelist too.
func (e *Entry) Grants(op string) bool {
	access := e.Access
	if access == "" {
		access = storage.AccessRead
	}
	switch op {
	case "", OperationRead:
		return access == storage.AccessRead
	case OperationWrite:
		return access == storage.AccessWrite
	}
	return false
}

// The operations whose whitelist entries differ (pack.Operations).
const (
	OperationRead  = "read"
	OperationWrite = "write"
)

// strictWhitelist reports whether every layer's whitelist must let a
// request of operation op through, the platform's included: for anything
// but a read. For a read, a platform with no entries for the pack and kind
// sets no ceiling; for a write, a layer with no write entry denies (D146).
func strictWhitelist(op string) bool { return op != "" && op != OperationRead }

// Set is one policy version, compiled.
type Set struct {
	// Owner is the tenant id, or "" for the platform.
	Owner     string
	PolicyID  string
	VersionID string
	Number    int
	Rules     []Rule
	Whitelist []Entry
}

// Compile builds a Set from a version's rows, which are already in position
// order.
func Compile(ps *storage.PolicySet) *Set {
	s := &Set{Owner: ps.Policy.TenantID, PolicyID: ps.Policy.ID}
	if ps.Version != nil {
		s.VersionID, s.Number = ps.Version.ID, ps.Version.Number
	}
	for _, r := range ps.Rules {
		ru := Rule{ID: r.ID, Effect: r.Effect, SubjectKind: r.SubjectKind, SubjectID: r.SubjectID,
			Pack: r.PackID, Pattern: r.CommandPattern, VersionRange: r.VersionRange, Environments: copyEnvironments(r.EnvironmentIDs)}
		ru.Constraints, ru.ConstraintsErr = ParseConstraints(r.ArgumentConstraints)
		ru.Limits, ru.LimitsErr = ParseLimits(r.Limits)
		s.Rules = append(s.Rules, ru)
	}
	for _, e := range ps.Whitelist {
		s.Whitelist = append(s.Whitelist, Entry{ID: e.ID, SubjectKind: e.SubjectKind, SubjectID: e.SubjectID, Pack: e.PackID,
			TargetKind: e.TargetKind, Pattern: e.Pattern, Environments: copyEnvironments(e.EnvironmentIDs), Parent: e.ParentTarget,
			Access: storage.AccessOf(e)})
	}
	return s
}

// Profile is the profile chosen for a request.
type Profile struct {
	ID, Name string
	// Owner is the tenant that owns it, or "" for a platform profile.
	Owner string
}

// Layers are the compiled current versions that apply to a request. A nil
// Set is an owner with no policy, or no current version.
type Layers struct {
	Platform *Set
	Tenant   *Set
}

// Request is what is decided.
type Request struct {
	TenantID, PersonID string
	Profile            *Profile
	Pack, Command      string
	// Operation is the command's operation (pack.Command.Operation; "" is
	// a read). The whitelist counts write entries for a write and read
	// entries for a read (Entry.Grants, D146).
	Operation string
	// BackendVersion is the version the connection pins; "" if unknown.
	BackendVersion string
	EnvironmentID  string
	// EnvironmentProduction says the request's environment is marked
	// production (is_production). An allow rule with no environment list
	// does not match a write there (D144): a production write needs a rule
	// whose list names the environment.
	EnvironmentProduction bool
	// HasTarget is true when the command's grammar names target sources.
	HasTarget bool
	Target    *grammar.Target
	// SecondaryKind is the secondary target kind the command acts in
	// inside its target (D56; from the grammar, "" for none), and
	// Secondary the one the request names, nil when it names none.
	SecondaryKind string
	Secondary     *grammar.Target
}

// Decision is the outcome of the policy and whitelist checks.
type Decision struct {
	Allow            bool
	Source           string
	Reason           string
	PolicyVersionID  string
	RuleID           string
	WhitelistEntryID string
	// SecondaryWhitelistEntryID is the entry that let the secondary target
	// through (D56): the matching entry of the last whitelist that has
	// entries for the command's secondary kind on its target (profile,
	// else tenant). "" when none of them has any.
	SecondaryWhitelistEntryID string
	// RuleLayer is the layer RuleID belongs to as the evaluator used it:
	// LayerPlatform, LayerTenant or LayerProfile (for the simulator).
	// A platform profile's rules sit in the platform's policy but are the
	// profile layer. "" when no rule is named.
	RuleLayer string

	// Approval (D153) is set on an allow when the deciding rule of some
	// layer is an approval rule: the request runs only with a person's
	// approval. ApprovalRuleID names the first such rule (platform first),
	// with its version and layer.
	Approval                bool
	ApprovalRuleID          string
	ApprovalPolicyVersionID string
	ApprovalRuleLayer       string

	// On an allow: the constraints and limits of every matching allow and
	// approval rule in every layer (D153). All of them apply.
	Constraints []RuleConstraints
	Limits      []RuleLimits
}

// Evaluator decides requests. The executor, help and the simulator all call
// the same one.
type Evaluator interface {
	// Decide checks a request against policy, then the whitelist.
	Decide(l Layers, r *Request) Decision
	// AllowsCommand reports whether policy (not the whitelist) grants the
	// request's command, an approval counting as a grant. Help uses it to
	// list what a caller may use.
	AllowsCommand(l Layers, r *Request) bool
	// NeedsApproval reports whether policy grants the command only with a
	// person's approval (D153). Help and the catalog say so.
	NeedsApproval(l Layers, r *Request) bool
}

// Layer names, as Decision.RuleLayer gives them.
const (
	LayerPlatform = "platform"
	LayerTenant   = "tenant"
	LayerProfile  = "profile"
)

// kind is the layer's name without the profile's.
func (ly layer) kind() string {
	if ly.profile != nil {
		return LayerProfile
	}
	return ly.label
}

// Default is the gateway's own evaluator.
type Default struct{}

var _ Evaluator = Default{}

type layer struct {
	label   string
	set     *Set
	profile *Profile // set for the profile layer
}

func (l Layers) list(r *Request) []layer {
	out := []layer{{label: "platform", set: l.Platform}, {label: "tenant", set: l.Tenant}}
	if r.Profile != nil {
		set := l.Platform
		if r.Profile.Owner != "" {
			set = l.Tenant
		}
		out = append(out, layer{label: "profile " + r.Profile.Name, set: set, profile: r.Profile})
	}
	return out
}

// subjectMatches reports whether a rule or entry applies to the request in
// the given layer.
func subjectMatches(kind, id string, ly layer, r *Request) bool {
	if ly.profile != nil {
		return kind == storage.SubjectProfile && id == ly.profile.ID
	}
	switch kind {
	case storage.SubjectTenant:
		return id == "" || id == r.TenantID
	case storage.SubjectPerson:
		return id != "" && id == r.PersonID
	}
	return false
}

// AppliesTo reports whether a rule's or a whitelist entry's subject is the
// caller of r in a layer (LayerPlatform, LayerTenant or LayerProfile), as
// the evaluator matches it: in the profile layer, the rules and entries
// whose subject is r's profile; in the platform and tenant layers, those
// whose subject is every tenant, r's tenant, or r's person. The caller's
// own reads use it to show only what applies to the caller (D58).
func AppliesTo(layerKind, subjectKind, subjectID string, r *Request) bool {
	ly := layer{label: layerKind}
	if layerKind == LayerProfile {
		if r.Profile == nil {
			return false
		}
		ly.profile = r.Profile
	}
	return subjectMatches(subjectKind, subjectID, ly, r)
}

// matches reports whether a rule applies to a request and may decide it.
func (ru *Rule) matches(ly layer, r *Request) bool {
	return ru.matchesFor(ly, r, true)
}

// demandsApproval reports whether an approval rule applies to a request as
// a condition (D153): as matches, but D144's production rule does not hold
// it back. D144 limits what a rule with no environment list grants, never
// what it demands, so an approval rule with no list still makes a write in
// production need approval when another rule of its layer grants it.
func (ru *Rule) demandsApproval(ly layer, r *Request) bool {
	return ru.Effect == storage.EffectApproval && ru.matchesFor(ly, r, false)
}

// matchesFor is matches; production says whether D144's production rule
// applies.
func (ru *Rule) matchesFor(ly layer, r *Request, production bool) bool {
	if ru.Pack != r.Pack || !MatchRule(ru.Effect, ru.Pattern, r.Command, r.Operation) || !subjectMatches(ru.SubjectKind, ru.SubjectID, ly, r) {
		return false
	}
	if production && GrantEffect(ru.Effect) && strictWhitelist(r.Operation) && ru.Environments == nil && r.EnvironmentProduction {
		// D144: an allow (or an approval, D153) with no environment list
		// never grants a write in an environment marked production; only a
		// rule that names it does.
		return false
	}
	if ru.Environments != nil && len(ru.Environments) == 0 {
		// A listed rule with no ids fails closed, as a range that cannot
		// be evaluated does: a deny matches, an allow or approval does not.
		return ru.Effect == storage.EffectDeny
	}
	if !InEnvironments(ru.Environments, r.EnvironmentID) {
		return false
	}
	if ru.VersionRange != "" {
		// A range that cannot be evaluated (an unknown backend version, or
		// a range that does not parse) fails closed: a deny matches, an
		// allow does not.
		ok, err := pack.VersionInRange(r.BackendVersion, ru.VersionRange)
		if err == nil {
			err = pack.CheckVersionRange(ru.VersionRange)
		}
		if err != nil {
			return ru.Effect == storage.EffectDeny
		}
		if !ok {
			return false
		}
	}
	return true
}

// layerDecision evaluates one layer: deny beats approval, approval beats
// allow (D153). On a grant, allows lists every matching allow and approval
// rule in position order (their constraints and limits all apply), and rule
// is the one named: the first approval rule when one matches, else the
// first allow rule; approval says an approval rule decided. An approval rule
// that D144 holds back from granting in production (no environment list)
// still demands approval when another rule of the layer grants: it is then
// the rule named.
func layerDecision(ly layer, r *Request) (allow bool, rule *Rule, allows []*Rule, approval bool) {
	if ly.set == nil {
		return false, nil, nil, false
	}
	var firstApproval *Rule
	var demanding []*Rule // approval rules that demand but do not grant
	for i := range ly.set.Rules {
		ru := &ly.set.Rules[i]
		if !ru.matches(ly, r) {
			if ru.demandsApproval(ly, r) {
				demanding = append(demanding, ru)
				if firstApproval == nil {
					firstApproval = ru
				}
			}
			continue
		}
		switch ru.Effect {
		case storage.EffectDeny:
			return false, ru, nil, false
		case storage.EffectApproval:
			if firstApproval == nil {
				firstApproval = ru
			}
			allows = append(allows, ru)
		case storage.EffectAllow:
			allows = append(allows, ru)
		}
	}
	switch {
	case len(allows) == 0:
		// Nothing grants: an approval that only demands is no grant.
		return false, nil, nil, false
	case firstApproval != nil:
		// A demanding approval rule is in force: its constraints and
		// limits apply as a granting one's do.
		return true, firstApproval, append(allows, demanding...), true
	}
	return true, allows[0], allows, false
}

func versionOf(s *Set) string {
	if s == nil {
		return ""
	}
	return s.VersionID
}

// policyDecision runs the rule layers.
func policyDecision(l Layers, r *Request) Decision {
	what := r.Pack + " " + r.Command
	var allowed []string
	d := Decision{Source: SourcePolicy}
	for _, ly := range l.list(r) {
		allow, ru, allows, approval := layerDecision(ly, r)
		if !allow {
			d.PolicyVersionID, d.RuleID = versionOf(ly.set), ""
			// A denial is no approval, whatever an earlier layer granted.
			d.Approval, d.ApprovalRuleID, d.ApprovalPolicyVersionID, d.ApprovalRuleLayer = false, "", "", ""
			switch {
			case ly.set == nil && ly.label == "platform":
				d.Reason = "the platform has no policy, so everything is denied"
			case ly.set == nil:
				d.Reason = "the tenant has no policy, so everything is denied"
			case ru != nil:
				d.RuleID, d.RuleLayer = ru.ID, ly.kind()
				d.Reason = fmt.Sprintf("the %s policy denies %s (rule %s)", ly.label, what, ru.ID)
			default:
				d.Reason = fmt.Sprintf("the %s policy does not allow %s", ly.label, what)
			}
			return d
		}
		d.RuleID, d.PolicyVersionID, d.RuleLayer = ru.ID, ly.set.VersionID, ly.kind()
		if approval {
			// Any layer whose deciding rule is an approval makes the result
			// approval (D153), so a later layer's allow never removes it;
			// the first such rule is the one the approval names.
			allowed = append(allowed, fmt.Sprintf("%s rule %s (approval)", ly.label, ru.ID))
			if !d.Approval {
				d.Approval, d.ApprovalRuleID, d.ApprovalPolicyVersionID, d.ApprovalRuleLayer = true, ru.ID, ly.set.VersionID, ly.kind()
			}
		} else {
			allowed = append(allowed, fmt.Sprintf("%s rule %s", ly.label, ru.ID))
		}
		for _, a := range allows {
			d.Constraints = append(d.Constraints, RuleConstraints{RuleID: a.ID, VersionID: ly.set.VersionID, Layer: ly.kind(), C: a.Constraints, Err: a.ConstraintsErr})
			d.Limits = append(d.Limits, RuleLimits{RuleID: a.ID, L: a.Limits, Err: a.LimitsErr})
		}
	}
	d.Allow = true
	d.Reason = "allowed by " + strings.Join(allowed, ", ")
	if d.Approval {
		d.Reason += "; each run needs a person's approval"
	}
	return d
}

// AllowsCommand reports whether every rule layer grants the command: an
// approval counts as a grant (D153).
func (Default) AllowsCommand(l Layers, r *Request) bool {
	return policyDecision(l, r).Allow
}

// NeedsApproval reports whether every rule layer grants the command and
// some layer's deciding rule is an approval (D153): help and the catalog
// say "needs approval".
func (Default) NeedsApproval(l Layers, r *Request) bool {
	d := policyDecision(l, r)
	return d.Allow && d.Approval
}

// applies reports whether a primary-level entry is one of the layer's
// entries for the request's pack, its operation (Grants: an entry of the
// other access is not there at all for the request) and a target kind, and
// usable whether it can match: an entry of that kind that carries a parent
// is malformed (the admin API never writes one), so it counts as an entry
// but matches nothing, and can never lift a ceiling by being left out.
func (e *Entry) applies(ly layer, r *Request, kind string) bool {
	return e.Pack == r.Pack && e.TargetKind == kind && e.Grants(r.Operation) && subjectMatches(e.SubjectKind, e.SubjectID, ly, r)
}

// usable reports whether a primary-level entry that applies in layer ly can
// match a request of operation op: never one that carries a parent (see
// applies); and for a write, only an entry D149 allows there
// (CheckWriteEntry): one exact target, except that the platform's own
// entries whose subject is a tenant (every tenant or one, writeCeiling) may
// also be a "group/*" ceiling; never a suffix pattern. The admin API never writes any other write entry; one that
// reached the database some other way still counts as an entry of its
// layer but lets nothing through (fail closed, defence in depth).
func (e *Entry) usable(ly layer, op string) bool {
	if e.Parent != "" {
		return false
	}
	if !strictWhitelist(op) {
		return true
	}
	return CheckWriteEntry(e.TargetKind, "", e.Pattern, e.writeCeiling(ly)) == nil
}

// writeCeiling reports whether a write entry of layer ly is part of the
// platform's ceiling, where D149 and D153 allow a wider pattern (group/*,
// or "*" for a secondary kind): the platform's own entries for tenants
// only, as the admin API writes them. A platform entry for a profile is
// one exact target, like a tenant's.
func (e *Entry) writeCeiling(ly layer) bool {
	return ly.label == LayerPlatform && ly.profile == nil && e.SubjectKind == storage.SubjectTenant
}

// appliesSecondary reports whether an entry is one of the layer's entries
// for a secondary kind inside the parent target, and usable whether it can
// match. An entry of the kind with no parent is malformed: it counts for
// every parent and matches nothing (fail closed). For a write, an entry
// counts only if D153 allows it there (CheckWriteEntry: one exact key, "*"
// only in the platform's ceiling); any other stored write entry still
// counts as an entry of its layer but lets nothing through (fail closed,
// as Entry.usable at the primary level).
func (e *Entry) appliesSecondary(ly layer, r *Request, kind, parent string) (applies, usable bool) {
	if !e.applies(ly, r, kind) {
		return false, false
	}
	switch e.Parent {
	case "":
		return true, false
	case parent:
		if strictWhitelist(r.Operation) {
			return true, CheckWriteEntry(e.TargetKind, e.Parent, e.Pattern, e.writeCeiling(ly)) == nil
		}
		return true, true
	}
	return false, false
}

func (e *Entry) envMatches(r *Request) bool { return e.InEnvironment(r.EnvironmentID) }

// InEnvironment reports whether the entry holds a request in environment
// envID: every request when it has no list, else one in a listed
// environment; a listed entry with no ids holds none.
func (e *Entry) InEnvironment(envID string) bool { return InEnvironments(e.Environments, envID) }

// copyEnvironments copies a list, keeping nil nil and empty empty, so a
// compiled Set shares nothing with the rows it was built from.
func copyEnvironments(ids []string) []string {
	if ids == nil {
		return nil
	}
	return append([]string{}, ids...)
}

// Decide checks policy, then the whitelist.
func (Default) Decide(l Layers, r *Request) Decision {
	d := policyDecision(l, r)
	what := r.Pack + " " + r.Command
	// A whitelist denial names no rule: the whitelist decided. It names the
	// version whose whitelist denied, when one did.
	deny := func(version, reason string) Decision {
		return Decision{Source: SourceWhitelist, Reason: reason, PolicyVersionID: version}
	}
	if d.Allow && !r.HasTarget && strictWhitelist(r.Operation) {
		// A write names its target (the loader requires it); one that does
		// not could be checked against no write entry, so it fails closed.
		return deny("", fmt.Sprintf("%s is a %s with no target, which no write whitelist entry can let through", what, r.Operation))
	}
	if !d.Allow || !r.HasTarget {
		return d
	}
	t := r.Target
	if t == nil || t.Value == "" {
		return deny("", fmt.Sprintf("the target of %s could not be worked out, and the gateway never lets a backend use its own default; name the target", what))
	}
	if !ValidTarget(t.Value) {
		return deny("", fmt.Sprintf("%s %q is not a valid target", t.Kind, t.Value))
	}
	on := fmt.Sprintf("%s on %s %s", what, t.Kind, t.Value)
	var entryID string
	for _, ly := range l.list(r) {
		if ly.set == nil {
			if ly.label == "platform" && !strictWhitelist(r.Operation) {
				continue // no platform policy: no ceiling (policy already denied in that case)
			}
			return deny(versionOf(ly.set), whitelistRefusal(ly.label, r.Operation, false, on))
		}
		has, matched := false, ""
		for i := range ly.set.Whitelist {
			e := &ly.set.Whitelist[i]
			if !e.applies(ly, r, t.Kind) {
				continue
			}
			has = true
			if e.usable(ly, r.Operation) && e.envMatches(r) && MatchTarget(t.Kind, e.Pattern, t.Value) {
				matched = e.ID
				break
			}
		}
		if ly.label == "platform" && !has && !strictWhitelist(r.Operation) {
			continue // the platform sets no ceiling on reads for this pack and kind
		}
		if matched == "" {
			return deny(versionOf(ly.set), whitelistRefusal(ly.label, r.Operation, has, on))
		}
		if ly.label != "platform" {
			entryID = matched
		}
	}
	// An allow keeps source "policy": the rule allowed it, the entry let it through.
	d.WhitelistEntryID = entryID
	d.Reason += fmt.Sprintf("; %s %s is in the whitelist (entry %s)", t.Kind, t.Value, entryID)

	if r.SecondaryKind == "" {
		return d
	}
	secID, version, why := secondaryDecision(l, r, what)
	if why != "" {
		return deny(version, why)
	}
	if secID != "" {
		d.SecondaryWhitelistEntryID = secID
		d.Reason += fmt.Sprintf("; %s is in the whitelist (entry %s)", secondaryText(r), secID)
	}
	return d
}

// whitelistRefusal says why a layer's whitelist denies a request on its
// target (on): for a write, whether the layer has no write entry for the
// pack and kind at all or none that matches. A read's message is as it was
// before writes.
func whitelistRefusal(label, op string, has bool, on string) string {
	if op != OperationWrite {
		return fmt.Sprintf("the %s whitelist does not allow %s", label, on)
	}
	if !has {
		return fmt.Sprintf("the %s whitelist has no write entry for this pack and target kind, so it does not allow %s; a write needs an entry with access write at every layer", label, on)
	}
	return fmt.Sprintf("the %s whitelist has no write entry that allows %s", label, on)
}

// secondaryText names the request's secondary target for a message.
func secondaryText(r *Request) string {
	if r.Secondary == nil || r.Secondary.Value == "" {
		return "no " + r.SecondaryKind
	}
	return fmt.Sprintf("%s %s", r.SecondaryKind, r.Secondary.Value)
}

// secondaryDecision checks the secondary target (D56) against every layer.
// A layer with no entries for the command's secondary kind on the request's
// target does not narrow that level (behaviour is as before secondary
// targets). A layer with any, in any environment, lets the request through
// only with an entry in the request's environment that matches: "*", which
// matches any secondary target and none, or the exact one the request
// names. So a command that names none (a free-form query, content by id) is
// refused unless the layer holds "*". This applies to the platform's
// whitelist (the ceiling), the tenant's and the profile's alike. It returns
// the entry of the last whitelist with entries that matched, or the version
// and reason of a denial.
//
// Entries count only for their access (Entry.Grants). For a write, a layer
// with no write entry of the kind on the target denies, as at the primary
// level (D146): a write never passes a level by its being left unnarrowed.
// A write that names no secondary target is denied before any layer (the
// parser refuses one first, missing_secondary, D153): only the platform's
// ceiling may hold "*", so no tenant entry could match it, and the request
// is denied here rather than by whichever layer would say so.
func secondaryDecision(l Layers, r *Request, what string) (entryID, version, reason string) {
	kind, parent := r.SecondaryKind, r.Target.Value
	value := ""
	if r.Secondary != nil {
		value = r.Secondary.Value
	}
	if value == "" && strictWhitelist(r.Operation) {
		return "", "", fmt.Sprintf("%s is a %s that names no %s (missing_secondary); a write acts only in a %s it names, which a write entry lets through",
			what, r.Operation, kind, kind)
	}
	for _, ly := range l.list(r) {
		if ly.set == nil {
			continue // a tenant or profile with no policy was denied at the first level
		}
		has, matched := false, ""
		for i := range ly.set.Whitelist {
			e := &ly.set.Whitelist[i]
			applies, usable := e.appliesSecondary(ly, r, kind, parent)
			if !applies {
				continue
			}
			has = true
			if usable && e.envMatches(r) && MatchSecondary(e.Pattern, value) {
				matched = e.ID
				break
			}
		}
		if !has {
			if strictWhitelist(r.Operation) {
				return "", ly.set.VersionID, fmt.Sprintf("the %s whitelist has no write entry for %ss in %s %s, so it does not allow %s there; a write needs an entry with access write at every layer",
					ly.label, kind, r.Target.Kind, parent, what)
			}
			continue
		}
		if matched == "" {
			if value == "" {
				return "", ly.set.VersionID, fmt.Sprintf("the %s whitelist lists %ss for %s %s, and %s names no %s; only an entry \"*\" for %s allows a command that names none",
					ly.label, kind, r.Target.Kind, parent, what, kind, parent)
			}
			return "", ly.set.VersionID, fmt.Sprintf("the %s whitelist does not allow %s on %s %s, %s %s", ly.label, what, r.Target.Kind, parent, kind, value)
		}
		if ly.label != "platform" {
			entryID = matched
		}
	}
	return entryID, "", ""
}
