package policy

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// Scopes.
//
// A scope narrows what its session may do, and a child scope narrows its
// parent the same way. At decision time a request made with a scope token
// is checked, after policy and the whitelist, against the scope and every
// scope above it:
//
//   - none of them is revoked or past its expiry;
//   - the command matches one of each scope's command patterns for the
//     pack (the rules of MatchCommand);
//   - for a command with a target: when a scope lists target patterns for
//     the pack, the target must match one of its patterns for that target
//     kind (the rules of MatchTarget), and a kind it lists no pattern for
//     reaches nothing; a scope that lists no targets at all for the pack
//     does not narrow its targets, and the whitelists still apply in full;
//   - for a command with a secondary target (D56): when a scope lists
//     patterns of that kind for the request's target, the project or space
//     must match one ("*" also for a command that names none); a scope with
//     none for that target does not narrow that level;
//   - when a scope names environments (D143), a request for a pack that
//     has environments must be in one of them (packs without environments
//     ignore the list); a scope listed with no ids (only a hand-made row)
//     allows nothing, for any pack, and nor does a chain whose lists have
//     no environment in common (ChainEnvironmentRefusal);
//   - the scope's own budget has calls left. A child does not draw from
//     its parent's budget.
//
// The executor then counts the call against the budget atomically, right
// before the backend runs (storage.TenantScope.UseScopeCall).

// ScopeDecision is the outcome of the scope check.
type ScopeDecision struct {
	Allow bool
	// Limited is true when the only problem is a spent budget: decision
	// "limited", exit 122.
	Limited bool
	Reason  string
}

// ScopeUsable reports why a scope cannot be used at now, or "" when it can.
func ScopeUsable(s *storage.Scope, now time.Time) string {
	switch {
	case s.RevokedAt != nil:
		return fmt.Sprintf("scope %s was revoked", s.ID)
	case !now.Before(s.ExpiresAt):
		return fmt.Sprintf("scope %s expired at %s", s.ID, s.ExpiresAt.UTC().Format(time.RFC3339))
	}
	return ""
}

// ChainUsable checks a scope and its ancestors (scope first).
func ChainUsable(chain []*storage.Scope, now time.Time) string {
	for _, s := range chain {
		if why := ScopeUsable(s, now); why != "" {
			return why
		}
	}
	return ""
}

// ScopeAllowsCommand reports whether a scope's command patterns cover a
// command of a pack.
func ScopeAllowsCommand(s *storage.Scope, packID, path string) bool {
	for _, c := range s.Commands {
		if c.PackID == packID && MatchCommand(c.Pattern, path) {
			return true
		}
	}
	return false
}

// ScopeNarrowsTargets reports whether a scope lists any target pattern for
// a pack, and so limits every target kind of it.
func ScopeNarrowsTargets(s *storage.Scope, packID string) bool {
	for _, t := range s.Targets {
		if t.PackID == packID {
			return true
		}
	}
	return false
}

// ScopeTargets returns the primary target patterns a scope lists for a pack
// and target kind.
func ScopeTargets(s *storage.Scope, packID, kind string) []string {
	var out []string
	for _, t := range s.Targets {
		if t.PackID == packID && t.TargetKind == kind && t.ParentTarget == "" {
			out = append(out, t.Pattern)
		}
	}
	return out
}

// ScopeSecondaryTargets returns the secondary patterns (D56) a scope lists
// for a pack, a secondary kind and a parent target, and whether the scope
// narrows that level for that parent. A stored pattern of the kind with no
// parent (the wrong level, which the admin API never writes) narrows every
// parent and matches nothing, as a whitelist entry at the wrong level does.
// When the scope lists none, it does not narrow that level.
func ScopeSecondaryTargets(s *storage.Scope, packID, kind, parent string) (patterns []string, narrows bool) {
	for _, t := range s.Targets {
		if t.PackID != packID || t.TargetKind != kind {
			continue
		}
		switch t.ParentTarget {
		case "":
			narrows = true
		case parent:
			narrows = true
			patterns = append(patterns, t.Pattern)
		}
	}
	return patterns, narrows
}

// ScopeEnvironmentRefusal says why a scope's environment list refuses a
// request in environment envID ("" for none), or "" when it does not:
// "scope X allows only environments a, b" when the pack has environments
// and envID is not listed, "scope X lists no environment, so it allows
// nothing" for a listed scope with no ids (fail closed, whatever the
// pack). A scope with no list refuses nothing.
func ScopeEnvironmentRefusal(s *storage.Scope, envID string, hasEnvironments bool) string {
	switch {
	case s.EnvironmentIDs == nil:
		return ""
	case len(s.EnvironmentIDs) == 0:
		return fmt.Sprintf("scope %s lists no environment, so it allows nothing", s.ID)
	case hasEnvironments && !slices.Contains(s.EnvironmentIDs, envID):
		return fmt.Sprintf("scope %s allows only %s", s.ID, EnvironmentsText(s.EnvironmentIDs))
	}
	return ""
}

// ChainEnvironmentRefusal says why a scope chain allows nothing because of
// its environment lists, or "" when it does not: when two or more scopes of
// the chain list environments and their lists have none in common, the
// chain allows nothing, for every pack (packs without environments
// included): "scopes a, b share no environment, so they allow nothing". A
// scope listed with no ids is left to ScopeEnvironmentRefusal, which names
// that scope alone.
func ChainEnvironmentRefusal(chain []*storage.Scope) string {
	var listing []string
	var lists [][]string
	for _, s := range chain {
		if s.EnvironmentIDs == nil {
			continue
		}
		if len(s.EnvironmentIDs) == 0 {
			return ""
		}
		listing = append(listing, s.ID)
		lists = append(lists, s.EnvironmentIDs)
	}
	if len(listing) < 2 || len(IntersectEnvironments(lists...)) > 0 {
		return ""
	}
	return fmt.Sprintf("scopes %s share no environment, so they allow nothing", strings.Join(listing, ", "))
}

// EnvironmentsText names a list of environments (ids or labels) for a
// message: "environment a" for one, "environments a, b" for more.
func EnvironmentsText(list []string) string {
	if len(list) == 1 {
		return "environment " + list[0]
	}
	return "environments " + strings.Join(list, ", ")
}

// CheckScopes decides a request against a scope and its ancestors (scope
// first). hasEnvironments says whether the request's pack has environments.
func CheckScopes(chain []*storage.Scope, r *Request, hasEnvironments bool, now time.Time) ScopeDecision {
	if len(chain) == 0 {
		return ScopeDecision{Allow: true}
	}
	if why := ChainUsable(chain, now); why != "" {
		return ScopeDecision{Reason: why}
	}
	if why := ChainEnvironmentRefusal(chain); why != "" {
		return ScopeDecision{Reason: why}
	}
	what := r.Pack + " " + r.Command
	for _, s := range chain {
		if !ScopeAllowsCommand(s, r.Pack, r.Command) {
			return ScopeDecision{Reason: fmt.Sprintf("scope %s does not allow %s", s.ID, what)}
		}
		if why := ScopeEnvironmentRefusal(s, r.EnvironmentID, hasEnvironments); why != "" {
			return ScopeDecision{Reason: why}
		}
		if !r.HasTarget {
			continue
		}
		if r.Target == nil || r.Target.Value == "" {
			return ScopeDecision{Reason: fmt.Sprintf("the target of %s could not be worked out", what)}
		}
		if !ScopeNarrowsTargets(s, r.Pack) {
			continue
		}
		ok := false
		pats := ScopeTargets(s, r.Pack, r.Target.Kind)
		for _, p := range pats {
			if MatchTarget(r.Target.Kind, p, r.Target.Value) {
				ok = true
				break
			}
		}
		if !ok {
			return ScopeDecision{Reason: fmt.Sprintf("scope %s does not allow %s on %s %s", s.ID, what, r.Target.Kind, r.Target.Value)}
		}
		// The secondary level (D56): a scope that lists patterns of the
		// command's secondary kind for this target lets through only a
		// match ("*" for a command that names none).
		if r.SecondaryKind == "" {
			continue
		}
		sec, narrows := ScopeSecondaryTargets(s, r.Pack, r.SecondaryKind, r.Target.Value)
		if !narrows {
			continue
		}
		value := ""
		if r.Secondary != nil {
			value = r.Secondary.Value
		}
		ok = false
		for _, p := range sec {
			if MatchSecondary(p, value) {
				ok = true
				break
			}
		}
		if !ok {
			return ScopeDecision{Reason: fmt.Sprintf("scope %s does not allow %s on %s %s with %s", s.ID, what, r.Target.Kind, r.Target.Value, secondaryText(r))}
		}
	}
	if own := chain[0]; own.CallsUsed >= own.MaxCalls {
		return ScopeDecision{Limited: true, Reason: fmt.Sprintf("scope %s has used all %d of its calls", own.ID, own.MaxCalls)}
	}
	return ScopeDecision{Allow: true, Reason: fmt.Sprintf("scope %s allows it", chain[0].ID)}
}

// TargetPatternCovers reports whether every target that inner matches is
// also matched by outer. Both must be valid target patterns of kind. A
// suffix pattern (D150) covers an exact target in its domain and the same
// suffix pattern only; nothing else covers a suffix pattern.
func TargetPatternCovers(kind, outer, inner string) bool {
	if CheckTargetPattern(kind, outer) != nil || CheckTargetPattern(kind, inner) != nil {
		return false
	}
	_, oSuffix := suffixDomain(outer)
	_, iSuffix := suffixDomain(inner)
	switch {
	case iSuffix:
		return oSuffix && outer == inner
	case oSuffix:
		return !strings.HasSuffix(inner, "/*") && MatchTarget(kind, outer, inner)
	}
	op, oWild := strings.CutSuffix(outer, "/*")
	ip, iWild := strings.CutSuffix(inner, "/*")
	switch {
	case !oWild:
		return !iWild && outer == inner
	case !iWild:
		return MatchTarget(kind, outer, inner)
	default:
		return ip == op || strings.HasPrefix(ip, op+"/")
	}
}

// SecondaryWhitelistCovers is WhitelistCovers for a secondary pattern (D56)
// of a kind inside one parent target: in every layer that has entries for
// that kind on that parent (in any environment), an entry in the request's
// environment must cover the pattern ("*" covers everything; an exact
// entry covers only itself, never "*"). A layer with none does not narrow
// that level, but for a write it covers nothing (secondaryDecision). It
// returns "" when covered, or which whitelist does not.
func SecondaryWhitelistCovers(l Layers, r *Request, kind, parent, pattern string) string {
	for _, ly := range l.list(r) {
		if ly.set == nil {
			continue // WhitelistCovers refuses the parent itself in that case
		}
		has, covered := false, false
		for i := range ly.set.Whitelist {
			e := &ly.set.Whitelist[i]
			applies, usable := e.appliesSecondary(ly, r, kind, parent)
			if !applies {
				continue
			}
			has = true
			if usable && e.envMatches(r) && SecondaryPatternCovers(e.Pattern, pattern) {
				covered = true
				break
			}
		}
		if (has || strictWhitelist(r.Operation)) && !covered {
			return fmt.Sprintf("the %s whitelist does not allow %s %s in %s", ly.label, kind, pattern, parent)
		}
	}
	return ""
}

// WhitelistCovers reports whether every target that pattern matches, of a
// pack and target kind, is reachable through the whitelists of the layers
// for a request (subject, environment): the platform's when it has entries
// for that pack and kind, the tenant's, and the profile's when one is
// chosen. It is the narrow-only check of a scope's target patterns
// against its session. It returns "" when they are covered, or which
// whitelist does not cover them. Entries count only for r's operation
// (Entry.Grants: a scope's request is a read), and for a write the
// platform's whitelist with no write entry covers nothing, as in Decide.
func WhitelistCovers(l Layers, r *Request, kind, pattern string) string {
	for _, ly := range l.list(r) {
		if ly.set == nil {
			if ly.label == "platform" && !strictWhitelist(r.Operation) {
				continue
			}
			return fmt.Sprintf("the %s whitelist does not allow %s %s", ly.label, kind, pattern)
		}
		has, covered := false, false
		for i := range ly.set.Whitelist {
			e := &ly.set.Whitelist[i]
			if !e.applies(ly, r, kind) {
				continue
			}
			has = true
			if e.usable(ly, r.Operation) && e.envMatches(r) && TargetPatternCovers(kind, e.Pattern, pattern) {
				covered = true
				break
			}
		}
		if ly.label == "platform" && !has && !strictWhitelist(r.Operation) {
			continue
		}
		if !covered {
			return fmt.Sprintf("the %s whitelist does not allow %s %s", ly.label, kind, pattern)
		}
	}
	return ""
}
