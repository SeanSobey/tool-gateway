package core

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// Defaults of a new scope, when its creator gives none. Each is cut down to
// what the parent has left (its expiry, its remaining calls), so a default
// never asks for more than the parent may give.
const (
	DefaultScopeTTL   = time.Hour
	DefaultScopeCalls = 100
)

// checkScope builds a new scope from what its creator asked for and refuses
// it when any part is wider than what the creator may do (the narrow-only
// check). It runs inside the write transaction that stores the
// scope, so the parent it reads (its budget, its revocation) is the one the
// new scope is checked against.
//
// The parent is the creator's session, and for a child also the creator's
// scope and every scope above it. Each part must be within all of them:
//
//   - commands: every command a pattern covers in the pack's grammars must
//     be a read the tenant has enabled and that is reviewed, that every
//     policy layer of the session (platform, tenant, the session's profile)
//     allows in the scope's environment, and that every scope above allows;
//     a pattern that covers no command is refused. A scope never covers a
//     write (D146): a wildcard pattern skips writes (and is refused when it
//     covers nothing else), and a pattern that names a write exactly is
//     refused;
//   - targets: every target a pattern matches must be reachable through
//     the session's whitelists (in the scope's environment), and through
//     the patterns of every scope above that lists targets for that pack
//     (such a scope reaches no kind it lists no pattern for); a secondary
//     pattern (a Jira project or Confluence space in a site, D56) must be
//     within every whitelist and every scope above that lists that kind for
//     the same site, and its site must be one of the scope's own patterns
//     (checked by the admin API);
//   - environments (D143): each one of the tenant's, and under scopes
//     that list environments, within every one of their lists (a subset of
//     their intersection); a child that names none takes the intersection.
//     The command, switch and whitelist checks above run once per listed
//     environment, and every one must pass;
//   - expiry: no later than the session's and every scope above;
//   - budget: no more than the parent scope's remaining calls. A child
//     does not draw from its parent's budget.
func (c *Core) checkScope(tx storage.Tx, pr *admin.Principal, tenant *storage.Tenant, in *admin.ScopeInput, now time.Time) (*storage.Scope, error) {
	wider := func(format string, a ...any) error {
		return &admin.Refusal{Status: http.StatusForbidden, Code: "wider_than_parent", Message: fmt.Sprintf(format, a...)}
	}
	bad := func(code, format string, a ...any) error {
		return &admin.Refusal{Status: http.StatusUnprocessableEntity, Code: code, Message: fmt.Sprintf(format, a...)}
	}
	p, ts := tx.Platform(), tx.Tenant(tenant.ID)

	// The parent, read again in this transaction.
	sess, err := ts.GetSession(pr.Session.ID)
	if err != nil {
		return nil, err
	}
	if f := sessionUnusable(sess, now); f != nil {
		return nil, &admin.Refusal{Status: http.StatusConflict, Code: "parent_unusable", Message: f.msg}
	}
	var ancestors []*storage.Scope // the parent scope first
	if pr.Scope != nil {
		parent, err := ts.GetScope(pr.Scope.ID)
		if err != nil {
			return nil, err
		}
		sp, err := c.scopePrincipal(ts, parent, now)
		if err != nil {
			return nil, err
		}
		if sp.ScopeError != "" {
			return nil, &admin.Refusal{Status: http.StatusConflict, Code: "parent_unusable", Message: "the parent scope cannot be used: " + sp.ScopeError}
		}
		ancestors = sp.ScopeChain()
		if len(ancestors)+1 > MaxScopeDepth {
			return nil, bad("too_deep", "scopes may stand at most %d deep", MaxScopeDepth)
		}
	}

	// The creator's standing in the tenant, as a request would check it.
	person, err := p.GetPerson(sess.PersonID)
	if err != nil {
		return nil, err
	}
	if person.Status != storage.StatusActive || tenant.Status != storage.StatusActive {
		return nil, &admin.Refusal{Status: http.StatusForbidden, Code: "forbidden", Message: "the person or the tenant is suspended"}
	}
	if _, err := ts.Membership(person.ID); errors.Is(err, storage.ErrNotFound) {
		return nil, &admin.Refusal{Status: http.StatusForbidden, Code: "forbidden", Message: "you are no longer a member of this tenant"}
	} else if err != nil {
		return nil, err
	}
	cl := &call{person: person, tenant: tenant, session: sess}
	if sess.ProfileID != "" {
		prof, err := admin.ProfileFor(p, ts, sess.ProfileID)
		if errors.Is(err, storage.ErrNotFound) || (err == nil && prof.Status != storage.StatusActive) {
			return nil, &admin.Refusal{Status: http.StatusConflict, Code: "parent_unusable", Message: "the session's profile is no longer available"}
		}
		if err != nil {
			return nil, err
		}
		cl.profile = prof
	}
	if cl.layers, err = c.layersFor(p, ts); err != nil {
		return nil, err
	}

	// The environments (D143): the ones the creator names, which must all
	// be within every scope above (a subset of their intersection), or,
	// when it names none, the intersection itself; nil when neither names
	// any. The input names at most one until the API takes a list.
	var envList []string
	envs, err := ts.AllEnvironments()
	if err != nil {
		return nil, err
	}
	labels := admin.EnvironmentLabels(envs)
	if in.EnvironmentID != "" {
		e := admin.FindEnvironment(envs, in.EnvironmentID)
		if e == nil {
			return nil, bad("unknown_environment", "%s", admin.UnknownEnvironmentMessage(envs, in.EnvironmentID))
		}
		envList = []string{e.ID}
	}
	if ceiling := chainEnvironments(ancestors); ceiling != nil {
		if envList == nil {
			if len(ceiling) == 0 {
				return nil, wider("the parent scopes %s allow no environment in common", ancestors[0].ID)
			}
			envList = ceiling
		}
		for _, id := range envList {
			for _, a := range ancestors {
				switch {
				case policy.InEnvironments(a.EnvironmentIDs, id):
				case len(a.EnvironmentIDs) == 0:
					return nil, wider("the parent scope %s allows no environment", a.ID)
				default:
					return nil, wider("the parent scope %s allows only %s", a.ID, policy.EnvironmentsText(a.EnvironmentIDs))
				}
			}
		}
	}
	// The checks below run once per listed environment, and all of them
	// must pass; with no list, once with no environment.
	checkEnvs := envList
	if checkEnvs == nil {
		checkEnvs = []string{""}
	}
	// inEnv names the environment in a refusal when the scope lists several.
	inEnv := func(envID string) string {
		if len(checkEnvs) < 2 {
			return ""
		}
		label := labels[envID]
		if label == "" {
			label = envID
		}
		return " in environment " + label
	}
	request := func(ps *packState, path, envID string) *policy.Request {
		r := &policy.Request{TenantID: tenant.ID, PersonID: person.ID, Pack: ps.pack.ID, Command: path}
		if cl.profile != nil {
			r.Profile = &policy.Profile{ID: cl.profile.ID, Name: cl.profile.Name, Owner: cl.profile.TenantID}
		}
		if policy.HasEnvironments(ps.pack) {
			r.EnvironmentID = envID
		}
		return r
	}

	// Commands.
	perPack := map[string]*call{} // settings and review states are per pack
	for _, sc := range in.Commands {
		ps := c.byID[sc.PackID]
		if ps == nil {
			return nil, bad("unknown_pack", "no pack %q is loaded", sc.PackID)
		}
		pc := perPack[ps.pack.ID]
		if pc == nil {
			copied := *cl
			pc = &copied
			pc.settings, pc.review, pc.operations = nil, nil, nil
			if err := loadSettings(p, ts, ps, pc); err != nil {
				return nil, err
			}
			perPack[ps.pack.ID] = pc
		}
		cmds := coveredCommands(ps.pack, sc.Pattern)
		if len(cmds) == 0 {
			return nil, bad("no_command", "%s %q covers no command of the pack's grammar", ps.pack.ID, sc.Pattern)
		}
		reads := 0
		for _, cmd := range cmds {
			what := ps.pack.ID + " " + cmd.Path
			if cmd.Operation == policy.OperationWrite {
				// A scope never covers a write (D146): a pattern that names
				// one exactly is refused; a wildcard ("glab mr *") skips
				// writes and covers the reads, and the executor denies a
				// write under any scope token.
				if sc.Pattern == cmd.Path {
					return nil, wider("%q is %s, a write, and a scope never covers a write; it runs only under your own session", sc.Pattern, what)
				}
				continue
			}
			if cmd.Operation != policy.OperationRead {
				return nil, wider("%q covers %s, a %s operation, which no session may run", sc.Pattern, what, cmd.Operation)
			}
			reads++
			for _, envID := range checkEnvs {
				r := request(ps, cmd.Path, envID)
				if ok, _, _ := commandUsable(pc, ps, cmd.Path, cmd.Operation, r.EnvironmentID); !ok {
					return nil, wider("%q covers %s, which is not enabled and reviewed in this tenant%s", sc.Pattern, what, inEnv(envID))
				}
				if !c.eval.AllowsCommand(cl.layers, r) {
					return nil, wider("%q covers %s, which your session's policy does not allow%s", sc.Pattern, what, inEnv(envID))
				}
			}
			for _, a := range ancestors {
				if !policy.ScopeAllowsCommand(a, ps.pack.ID, cmd.Path) {
					return nil, wider("%q covers %s, which the parent scope %s does not allow", sc.Pattern, what, a.ID)
				}
			}
		}
		if reads == 0 {
			return nil, wider("%s %q covers only writes, and a scope never covers a write", ps.pack.ID, sc.Pattern)
		}
	}

	// Targets.
	for _, st := range in.Targets {
		ps := c.byID[st.PackID]
		if ps == nil {
			return nil, bad("unknown_pack", "no pack %q is loaded", st.PackID)
		}
		if st.ParentTarget != "" {
			// A secondary pattern (D56): within the session's whitelists at
			// that level, and within every scope above that lists patterns
			// of the kind for the same parent. Its parent is one of this
			// scope's own primary patterns (checked by the admin API), so
			// the parent is checked by the primary branch below.
			what := fmt.Sprintf("target %s %s %s in %s", st.PackID, st.TargetKind, st.Pattern, st.ParentTarget)
			for _, envID := range checkEnvs {
				if why := policy.SecondaryWhitelistCovers(cl.layers, request(ps, "", envID), st.TargetKind, st.ParentTarget, st.Pattern); why != "" {
					return nil, wider("%s is wider than your session may reach%s: %s", what, inEnv(envID), why)
				}
			}
			for _, a := range ancestors {
				if !policy.ScopeNarrowsTargets(a, st.PackID) {
					continue
				}
				pats, narrows := policy.ScopeSecondaryTargets(a, st.PackID, st.TargetKind, st.ParentTarget)
				if !narrows {
					continue // the parent does not narrow this level for that target
				}
				ok := false
				for _, pat := range pats {
					if policy.SecondaryPatternCovers(pat, st.Pattern) {
						ok = true
						break
					}
				}
				if !ok {
					return nil, wider("%s is wider than the parent scope %s allows", what, a.ID)
				}
			}
			continue
		}
		for _, envID := range checkEnvs {
			if why := policy.WhitelistCovers(cl.layers, request(ps, "", envID), st.TargetKind, st.Pattern); why != "" {
				return nil, wider("target %s %s %s is wider than your session may reach%s: %s", st.PackID, st.TargetKind, st.Pattern, inEnv(envID), why)
			}
		}
		for _, a := range ancestors {
			if !policy.ScopeNarrowsTargets(a, st.PackID) {
				continue // the parent does not narrow this pack's targets
			}
			pats := policy.ScopeTargets(a, st.PackID, st.TargetKind)
			ok := false
			for _, pat := range pats {
				if policy.TargetPatternCovers(st.TargetKind, pat, st.Pattern) {
					ok = true
					break
				}
			}
			if !ok {
				return nil, wider("target %s %s %s is wider than the parent scope %s allows", st.PackID, st.TargetKind, st.Pattern, a.ID)
			}
		}
	}

	// Expiry: never after the session or any scope above.
	limit, limitOf := *sess.ExpiresAt, "your session"
	for _, a := range ancestors {
		if a.ExpiresAt.Before(limit) {
			limit, limitOf = a.ExpiresAt, "the parent scope "+a.ID
		}
	}
	exp := now.Add(DefaultScopeTTL)
	if in.TTLGiven {
		exp = now.Add(in.TTL)
		if exp.After(limit) {
			return nil, wider("the scope would outlive %s, which expires at %s", limitOf, limit.UTC().Format(time.RFC3339))
		}
	} else if exp.After(limit) {
		exp = limit
	}

	// Budget: never more than the parent scope has left.
	calls := DefaultScopeCalls
	if in.MaxGiven {
		calls = in.MaxCalls
	}
	if len(ancestors) > 0 {
		parent := ancestors[0]
		left := parent.MaxCalls - parent.CallsUsed
		switch {
		case left <= 0:
			return nil, wider("the parent scope %s has no calls left", parent.ID)
		case in.MaxGiven && calls > left:
			return nil, wider("max_calls %d is more than the %d calls the parent scope %s has left", calls, left, parent.ID)
		case calls > left:
			calls = left
		}
	}
	s := &storage.Scope{Commands: in.Commands, Targets: in.Targets, EnvironmentIDs: envList, MaxCalls: calls, ExpiresAt: exp}
	if len(ancestors) > 0 {
		s.ParentScopeID = ancestors[0].ID
	}
	return s, nil
}

// loadSettings reads a tenant's command settings (every row: the row for
// every environment and the rows for single environments, D142) and the
// review states of a pack's commands into cl, for resolveCall and scope
// creation.
func loadSettings(p storage.PlatformScope, ts storage.TenantScope, ps *packState, cl *call) error {
	settings, err := ts.ListCommandSettings(ps.pack.ID)
	if err != nil {
		return err
	}
	if cl.settings == nil {
		cl.settings, cl.review = map[string][]*storage.CommandSetting{}, map[string]string{}
	}
	if cl.operations == nil {
		cl.operations = map[string]string{}
	}
	for _, s := range settings {
		cl.settings[s.CommandPath] = append(cl.settings[s.CommandPath], s)
	}
	cmds, err := p.ListCommands(storage.CommandFilter{PackID: ps.pack.ID})
	if err != nil {
		return err
	}
	for _, cmd := range cmds {
		cl.review[cmd.Path] = cmd.ReviewState
		cl.operations[cmd.Path] = cmd.Operation
	}
	return nil
}

// coveredCommands lists the commands of every grammar of a pack that a
// pattern covers.
func coveredCommands(pk *pack.Pack, pattern string) []*pack.Command {
	var out []*pack.Command
	for _, ref := range pk.Grammars {
		if ref.Grammar == nil {
			continue
		}
		for _, cmd := range ref.Grammar.Commands {
			if policy.MatchCommand(pattern, cmd.Path) {
				out = append(out, cmd)
			}
		}
	}
	return out
}
