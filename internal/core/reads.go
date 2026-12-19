package core

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// The caller's own reads (decision D58): the admin API's routes
// under /me that an agent calls, through the CLI (tg whoami, tg catalog,
// tg simulate, tg history, tg policy show, tg whitelist show, tg scope
// show) or through tg mcp, to find out what it may do and why.
//
// Every read resolves the caller exactly as a command or help is resolved
// (resolveCall): the token's person, the tenant and profile its session is
// bound to, and for a scope token the scope and every scope above it. The
// selection headers may only repeat the session's tenant and profile. Then
// every answer is narrowed here, in the core:
//
//   - the catalog lists only the commands allowedCommand passes, the test
//     help uses: reads the tenant enabled, reviewed, that do not print a
//     credential, allowed by every policy layer, and by every scope of the
//     chain (commands and environment);
//   - a description is given only for such a command;
//   - the simulator is decide, as the token would be decided;
//   - the history is the person's own executions in the session's tenant,
//     or, for a scope token, only those made under the scope or a scope
//     created from it, never a sibling's or a parent's;
//   - the policy is the rules and whitelist entries, of the tenant layer
//     and a tenant profile's layer, whose subject is the caller, and for a
//     scope token only those its chain can reach; the platform's policy and
//     a platform profile's rules are never listed (only platform
//     administrators read them through the admin API) and are named as
//     hidden;
//   - the scopes are the person's own in the session's tenant, or, for a
//     scope token, its own scope and the scopes created from it.
//
// Nothing is written: no audit event, no execution row, no budget or rate
// count. That matches the admin API, whose reads are not recorded either,
// and help, which is not written to the execution log (architecture.md
// section 10.1).
type callerReads struct{ c *Core }

var _ admin.CallerReads = callerReads{}

// refused builds the API's error for a read.
func refused(status int, code, msg string) error {
	return &admin.Refusal{Status: status, Code: code, Message: msg}
}

// meCall resolves the caller of a read, for one pack (ps) or none. env is
// the environment asked for, read as TG_ENV is (a pack without
// environments ignores it); "" means the scope's, or none.
func (c *Core) meCall(r *http.Request, ps *packState, env string) (*call, error) {
	pr := admin.PrincipalFrom(r.Context())
	if pr == nil || pr.PersonID == "" {
		return nil, refused(http.StatusUnauthorized, wire.CodeUnauthenticated, "the caller could not be identified")
	}
	sel := selection{tenant: strings.TrimSpace(r.Header.Get(wire.HeaderTenant)), profile: strings.TrimSpace(r.Header.Get(wire.HeaderProfile)),
		envVar: strings.TrimSpace(env)}
	cl, refusal, err := c.resolveCall(r.Context(), sel, ps, authOf(pr))
	switch {
	case errors.Is(err, errSessionMismatch):
		return nil, refused(http.StatusConflict, wire.CodeSessionMismatch, err.Error())
	case err != nil:
		return nil, err
	case refusal != nil:
		return nil, refused(http.StatusForbidden, "caller_refused", strings.TrimPrefix(refusal.message, "denied: "))
	}
	if len(cl.chain) > 0 {
		why := cl.scopeErr
		if why == "" {
			why = policy.ChainUsable(cl.chain, c.now())
		}
		if why != "" {
			return nil, refused(http.StatusUnauthorized, "scope_unusable", "the scope token cannot be used: "+why)
		}
	}
	return cl, nil
}

// envIndex reads every environment, retired ones included, for the views
// that show the environment a stored row names (D83).
func (c *Core) envIndex(ctx context.Context) (admin.EnvironmentIndex, error) {
	var all []*storage.Environment
	err := c.db.Read(ctx, func(tx storage.Tx) error {
		var err error
		all, err = tx.Platform().PlatformEnvironments()
		return err
	})
	return admin.EnvironmentIndexOf(all), err
}

// checkEnvironment refuses an environment the caller's tenant does not
// have, so a misspelt name never reads as "no environment".
func (c *Core) checkEnvironment(r *http.Request, cl *call, ref string) error {
	if ref == "" {
		return nil
	}
	var envs []*storage.Environment
	err := c.db.Read(r.Context(), func(tx storage.Tx) error {
		var err error
		envs, err = tx.Tenant(cl.tenant.ID).AllEnvironments()
		return err
	})
	if err != nil {
		return err
	}
	if admin.FindEnvironment(envs, ref) == nil {
		return refused(http.StatusUnprocessableEntity, "unknown_environment", admin.UnknownEnvironmentMessage(envs, ref))
	}
	return nil
}

// Caller says who the caller is and what bounds it.
func (rd callerReads) Caller(r *http.Request) (*admin.CallerView, error) {
	c := rd.c
	cl, err := c.meCall(r, nil, "")
	if err != nil {
		return nil, err
	}
	if cl.session == nil || cl.session.ExpiresAt == nil {
		return nil, refused(http.StatusUnauthorized, wire.CodeUnauthenticated, "the caller's session could not be read")
	}
	now := c.now()
	v := &admin.CallerView{Person: admin.PersonName{ID: cl.person.ID, DisplayName: cl.person.DisplayName},
		Tenant: admin.NamedRef{ID: cl.tenant.ID, Name: cl.tenant.Name}, Session: *admin.SessionViewOf(cl.session), ScopeChain: []string{}}
	if cl.profile != nil {
		v.Profile = &admin.NamedRef{ID: cl.profile.ID, Name: cl.profile.Name}
	}
	v.Limits.ExpiresAt = *cl.session.ExpiresAt
	envs, err := c.envIndex(r.Context())
	if err != nil {
		return nil, err
	}
	for i, s := range cl.chain {
		if i == 0 {
			if v.Scope, err = admin.ScopeViewOf(s, now, envs); err != nil {
				return nil, err
			}
			left, max := s.MaxCalls-s.CallsUsed, s.MaxCalls
			v.Limits.CallsLeft, v.Limits.MaxCalls = &left, &max
		} else {
			v.ScopeChain = append(v.ScopeChain, s.ID)
		}
		if s.ExpiresAt.Before(v.Limits.ExpiresAt) {
			v.Limits.ExpiresAt = s.ExpiresAt
		}
	}
	// The environments the whole chain allows (D143). The view
	// carries one environment until it shows lists, so a chain that allows
	// several, or none, is refused rather than shown as every environment.
	envID := ""
	if len(cl.chain) > 0 {
		var ok bool
		if envID, ok = storage.OneEnvironment(chainEnvironments(cl.chain)); !ok {
			return nil, fmt.Errorf("scope %s: its chain allows the environments %q, which this view cannot show yet", cl.chain[0].ID, chainEnvironments(cl.chain))
		}
	}
	if envID != "" {
		err := c.db.Read(r.Context(), func(tx storage.Tx) error {
			envs, err := tx.Tenant(cl.tenant.ID).AllEnvironments()
			if err != nil {
				return err
			}
			v.Limits.Environment = &admin.NamedRef{ID: envID, Name: envID}
			for _, e := range envs {
				if e.ID == envID {
					v.Limits.Environment.Name = e.Label
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return v, nil
}

// sortedPacks returns the loaded packs ordered by id.
func (c *Core) sortedPacks() []*packState {
	ids := make([]string, 0, len(c.byID))
	for id := range c.byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]*packState, 0, len(ids))
	for _, id := range ids {
		out = append(out, c.byID[id])
	}
	return out
}

// sortedCommands returns a grammar's commands ordered by path.
func sortedCommands(g *pack.Grammar) []*pack.Command {
	out := append([]*pack.Command{}, g.Commands...)
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// targetKindOf is the target kind a command's first target source names.
func targetKindOf(cmd *pack.Command) string {
	for _, src := range cmd.Target.From {
		kind, name, _ := strings.Cut(src, ":")
		switch kind {
		case "flag":
			if f := cmd.FlagByName(name); f != nil && f.Target != "" {
				return f.Target
			}
		case "argument":
			if a := cmd.ArgumentByName(name); a != nil && a.Target != "" {
				return a.Target
			}
		}
	}
	return ""
}

func catalogItem(ps *packState, cmd *pack.Command) admin.CatalogItem {
	return admin.CatalogItem{PackID: ps.pack.ID, Command: ps.pack.Command, Path: cmd.Path, Summary: cmd.Summary, Operation: cmd.Operation,
		Risk: cmd.Risk, FreeForm: cmd.FreeForm, ExposesCredentials: cmd.ExposesCredentials, TargetKind: nstr(targetKindOf(cmd)),
		SecondaryKind: nstr(cmd.SecondaryKind())}
}

// Catalog returns the commands the caller could run that match the query.
func (rd callerReads) Catalog(r *http.Request, q admin.CatalogQuery) ([]admin.CatalogItem, error) {
	c := rd.c
	// The caller first, whatever the packs and the cursor: a refused
	// caller never gets an empty page.
	who, err := c.meCall(r, nil, q.Environment)
	if err != nil {
		return nil, err
	}
	if err := c.checkEnvironment(r, who, q.Environment); err != nil {
		return nil, err
	}
	if q.PackID != "" && c.byID[q.PackID] == nil {
		return nil, refused(http.StatusNotFound, "pack_not_found", "no pack has that id")
	}
	afterPack, afterPath, _ := strings.Cut(q.After, "\n")
	text := strings.ToLower(q.Text)
	out := []admin.CatalogItem{}
	for _, ps := range c.sortedPacks() {
		id := ps.pack.ID
		if (q.PackID != "" && id != q.PackID) || id < afterPack {
			continue
		}
		cl, err := c.meCall(r, ps, q.Environment)
		if err != nil {
			return nil, err
		}
		if ps.view().grammar == nil {
			continue
		}
		g, _, _ := c.grammarNow(ps, cl.version)
		for _, cmd := range sortedCommands(g) {
			if id == afterPack && cmd.Path <= afterPath {
				continue
			}
			if !c.allowedCommand(cl, ps, cmd) {
				continue
			}
			if text != "" && !strings.Contains(strings.ToLower(ps.pack.Command+" "+cmd.Path), text) && !strings.Contains(strings.ToLower(cmd.Summary), text) {
				continue
			}
			item := catalogItem(ps, cmd)
			item.NeedsApproval = c.needsApproval(cl, ps, cmd)
			out = append(out, item)
			if len(out) > q.Limit {
				return out, nil
			}
		}
	}
	return out, nil
}

// sources turns a target's sources into what a caller types.
func sources(cmd *pack.Command, from []string) []string {
	out := []string{}
	for _, src := range from {
		kind, name, _ := strings.Cut(src, ":")
		switch kind {
		case "flag":
			if f := cmd.FlagByName(name); f != nil {
				out = append(out, f.Long)
			}
		case "argument":
			out = append(out, "<"+name+">")
		case "hint":
			out = append(out, "hint:"+name)
		}
	}
	return out
}

func valueDetail(name string, required bool, s *pack.Spec) admin.ValueDetail {
	v := admin.ValueDetail{Name: name, Required: required, Type: s.Type, Format: nstr(s.Format), Values: s.Values, Min: s.Min, Max: s.Max,
		MaxLength: s.MaxLength, Target: nstr(s.Target), FreeForm: s.FreeForm}
	if v.Values == nil {
		v.Values = []string{}
	}
	return v
}

// Describe returns one command the caller could run.
func (rd callerReads) Describe(r *http.Request, packRef, path, env string) (*admin.CommandDetail, error) {
	c := rd.c
	if _, err := c.meCall(r, nil, env); err != nil {
		return nil, err
	}
	ps := c.byID[packRef]
	if ps == nil {
		ps = c.packs[packRef]
	}
	if ps == nil {
		return nil, refused(http.StatusNotFound, "pack_not_found", "no pack has that id or command word")
	}
	cl, err := c.meCall(r, ps, env)
	if err != nil {
		return nil, err
	}
	if err := c.checkEnvironment(r, cl, env); err != nil {
		return nil, err
	}
	if ps.view().grammar == nil {
		return nil, refused(http.StatusNotFound, "command_not_found", "the pack has no usable grammar on this core")
	}
	g, _, _ := c.grammarNow(ps, cl.version)
	cmd := g.FindCommand(path)
	if cmd == nil {
		return nil, refused(http.StatusNotFound, "command_not_found", "no command with that path in the pack's grammar")
	}
	if !c.allowedCommand(cl, ps, cmd) {
		msg := "policy does not allow " + ps.pack.Command + " " + cmd.Path + " for this caller"
		if strings.TrimSpace(env) == "" && cl.environmentID() == "" {
			// Asked with no environment: allow rules are often per
			// environment, so say where it is allowed rather than read
			// as a denial.
			labels, err := c.environmentsAllowing(r, ps, cmd, cl.tenant.ID)
			if err != nil {
				return nil, err
			}
			if len(labels) > 0 {
				msg = allowedWith(ps.pack.Command, cmd.Path, labels)
			}
		}
		if hint := platformRuleHint(cl, ps.pack.ID); hint != "" {
			msg += "; " + hint
		}
		return nil, refused(http.StatusForbidden, "command_not_allowed", msg)
	}
	approval := c.needsApproval(cl, ps, cmd)
	d := &admin.CommandDetail{CatalogItem: catalogItem(ps, cmd), NeedsLocalFiles: cmd.NeedsLocalFiles, CacheSeconds: cmd.CacheSeconds,
		Arguments: []admin.ValueDetail{}, Flags: []admin.ValueDetail{}, Help: describeCommand(ps.pack.Command, cmd, approval),
		Limits: admin.PackLimitsView{TimeoutSeconds: ps.pack.Limits.TimeoutSeconds, MaxOutputBytes: ps.pack.Limits.MaxOutputBytes, Concurrency: ps.pack.Limits.Concurrency}}
	d.NeedsApproval = approval
	usage := "tg " + ps.pack.Command + " " + cmd.Path
	for _, a := range cmd.Arguments {
		if a.Required {
			usage += " <" + a.Name + ">"
		} else {
			usage += " [" + a.Name + "]"
		}
		d.Arguments = append(d.Arguments, valueDetail(a.Name, a.Required, &a.Spec))
	}
	d.Usage = usage + " [flags]"
	for _, f := range cmd.AllFlags {
		if f.Forbidden != "" || f.GatewayOnly || f.GatewayValue != "" {
			continue
		}
		v := valueDetail(f.Long, f.Required, &f.Spec)
		v.Short, v.Repeatable = nstr(f.Short), f.Repeatable
		d.Flags = append(d.Flags, v)
	}
	if kind := targetKindOf(cmd); len(cmd.Target.From) > 0 {
		tk := ps.pack.TargetKind(kind)
		d.Target = &admin.TargetDetail{Kind: kind, Required: cmd.Target.Required, From: sources(cmd, cmd.Target.From), HasEnvironments: tk != nil && tk.HasEnvironments}
	}
	if s := cmd.Target.Secondary; s != nil {
		d.Secondary = &admin.TargetDetail{Kind: s.Kind, Required: s.Required, From: sources(cmd, s.From)}
	}
	return d, nil
}

// Simulate decides a command line as the caller's token would.
func (rd callerReads) Simulate(r *http.Request, in *admin.CallerSimulateInput) (*admin.SimulateResult, error) {
	c := rd.c
	pr := admin.PrincipalFrom(r.Context())
	if pr == nil {
		return nil, refused(http.StatusUnauthorized, wire.CodeUnauthenticated, "the caller could not be identified")
	}
	// The caller is refused here as on every other read (403
	// caller_refused, 409 session_mismatch), not answered with a denial.
	if _, err := c.meCall(r, nil, ""); err != nil {
		return nil, err
	}
	req := &wire.ExecRequest{Args: in.Args, Hints: in.Hints, Tenant: strings.TrimSpace(r.Header.Get(wire.HeaderTenant)),
		Profile: strings.TrimSpace(r.Header.Get(wire.HeaderProfile)), Env: strings.TrimSpace(in.Environment), EnvVar: strings.TrimSpace(in.EnvironmentVar)}
	return c.simulateAs(r, req, authOf(pr))
}

// Executions returns the caller's own executions.
func (rd callerReads) Executions(r *http.Request, f storage.ExecutionFilter) ([]*storage.Execution, error) {
	c := rd.c
	cl, err := c.meCall(r, nil, "")
	if err != nil {
		return nil, err
	}
	f.PersonID, f.ScopeSubtree = cl.person.ID, ""
	if len(cl.chain) > 0 {
		f.ScopeSubtree = cl.chain[0].ID
	}
	var rows []*storage.Execution
	err = c.db.Read(r.Context(), func(tx storage.Tx) error {
		rows, err = tx.Tenant(cl.tenant.ID).ListExecutions(f)
		return err
	})
	return rows, err
}

// Scopes returns the caller's own scopes.
func (rd callerReads) Scopes(r *http.Request, f storage.ScopeFilter) ([]*storage.Scope, error) {
	c := rd.c
	cl, err := c.meCall(r, nil, "")
	if err != nil {
		return nil, err
	}
	f.PersonID, f.Subtree = cl.person.ID, ""
	if len(cl.chain) > 0 {
		f.Subtree = cl.chain[0].ID
	}
	var rows []*storage.Scope
	err = c.db.Read(r.Context(), func(tx storage.Tx) error {
		rows, err = tx.Tenant(cl.tenant.ID).ListScopes(f)
		return err
	})
	return rows, err
}

// Policy returns the rules and whitelist entries that apply to the caller.
func (rd callerReads) Policy(r *http.Request, packID string) (*admin.CallerPolicyView, error) {
	c := rd.c
	cl, err := c.meCall(r, nil, "")
	if err != nil {
		return nil, err
	}
	if packID != "" && c.byID[packID] == nil {
		return nil, refused(http.StatusNotFound, "pack_not_found", "no pack has that id")
	}
	v := &admin.CallerPolicyView{Layers: []admin.CallerPolicyLayer{}, Hidden: []string{policy.LayerPlatform}, Scopes: []admin.ScopeTargetsView{}}
	// Only the token's own scope: the chain can only narrow, so its own
	// targets are the ones that apply (with the entries chainReachesEntry
	// lets through); listing the ancestors' would show a child its
	// parent's wider patterns and other packs.
	envs, err := c.envIndex(r.Context())
	if err != nil {
		return nil, err
	}
	if len(cl.chain) > 0 {
		s := cl.chain[0]
		// The view keeps one environment until it shows lists; a
		// scope it cannot show is refused, never shown as every environment.
		env, ok := storage.OneEnvironment(s.EnvironmentIDs)
		if !ok {
			return nil, fmt.Errorf("scope %s lists the environments %q, which this view cannot show yet", s.ID, s.EnvironmentIDs)
		}
		v.Scopes = append(v.Scopes, admin.ScopeTargetsView{ScopeID: s.ID, Targets: admin.ScopeTargetViews(s.Targets), EnvironmentID: nstr(env), Environment: envs.Ref(env)})
	}
	req := &policy.Request{TenantID: cl.tenant.ID, PersonID: cl.person.ID}
	if cl.profile != nil {
		req.Profile = &policy.Profile{ID: cl.profile.ID, Name: cl.profile.Name, Owner: cl.profile.TenantID}
	}
	var set *storage.PolicySet
	err = c.db.Read(r.Context(), func(tx storage.Tx) error {
		set, err = storage.CurrentSet(tx.Tenant(cl.tenant.ID))
		if errors.Is(err, storage.ErrNotFound) {
			set, err = nil, nil
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	layers := []string{policy.LayerTenant}
	if cl.profile != nil {
		if cl.profile.TenantID == cl.tenant.ID {
			layers = append(layers, policy.LayerProfile)
		} else {
			// A platform profile's rules sit in the platform's policy,
			// which only platform administrators read.
			v.Hidden = append(v.Hidden, policy.LayerProfile)
		}
	}
	for _, layer := range layers {
		l := admin.CallerPolicyLayer{Layer: layer, Rules: []admin.RuleView{}, Whitelist: []admin.WhitelistEntryView{}}
		if set != nil && set.Version != nil {
			l.Version = &admin.PolicyVersionRef{ID: set.Version.ID, Number: set.Version.Number}
			for _, ru := range set.Rules {
				if (packID == "" || ru.PackID == packID) && policy.AppliesTo(layer, ru.SubjectKind, ru.SubjectID, req) && c.chainReachesRule(cl.chain, ru) {
					rv, err := admin.RuleViewOf(ru, envs)
					if err != nil {
						return nil, err
					}
					l.Rules = append(l.Rules, rv)
				}
			}
			for _, e := range set.Whitelist {
				if (packID == "" || e.PackID == packID) && policy.AppliesTo(layer, e.SubjectKind, e.SubjectID, req) && c.chainReachesEntry(cl.chain, e) {
					wv, err := admin.WhitelistViewOf(e, envs)
					if err != nil {
						return nil, err
					}
					l.Whitelist = append(l.Whitelist, wv)
				}
			}
		}
		v.Layers = append(v.Layers, l)
	}
	return v, nil
}

// chainEnvironments is the environments a scope chain holds requests to
// (D143): nil when no scope of it lists any (no restriction), else the
// intersection of every listing scope's list, in the first one's order. A
// non-nil empty result (lists with nothing in common, or a listed scope
// with no ids) allows nothing.
func chainEnvironments(chain []*storage.Scope) []string {
	lists := make([][]string, 0, len(chain))
	for _, s := range chain {
		lists = append(lists, s.EnvironmentIDs)
	}
	return policy.IntersectEnvironments(lists...)
}

// chainEnvironmentsMeet reports whether a request under a chain could be in
// one of a rule's or entry's environments (list, nil for every one): never
// under a listed scope with no ids, or for a listed row with no ids (it
// matches nothing), or under a chain whose lists share no environment
// (policy.ChainEnvironmentRefusal), whatever the pack; for a pack without
// environments, whose requests have none, the lists do not narrow
// further (as CheckScopes ignores them); otherwise the chain's
// intersection and the list must share an environment.
func chainEnvironmentsMeet(chain []*storage.Scope, list []string, ps *packState) bool {
	for _, s := range chain {
		if s.EnvironmentIDs != nil && len(s.EnvironmentIDs) == 0 {
			return false
		}
	}
	if policy.ChainEnvironmentRefusal(chain) != "" {
		return false
	}
	if list != nil && len(list) == 0 {
		return false
	}
	if !policy.HasEnvironments(ps.pack) {
		return true
	}
	return policy.EnvironmentsMeet(chainEnvironments(chain), list)
}

// chainAllowsCommand reports whether every scope of a chain covers a
// command.
func chainAllowsCommand(chain []*storage.Scope, packID, path string) bool {
	for _, s := range chain {
		if !policy.ScopeAllowsCommand(s, packID, path) {
			return false
		}
	}
	return true
}

// chainReachesRule reports whether a request under a scope chain could
// ever match a rule: a command of the rule's pack that the rule's pattern
// covers and every scope allows, in the chain's environment. With no chain
// every rule is reachable.
func (c *Core) chainReachesRule(chain []*storage.Scope, ru *storage.Rule) bool {
	if len(chain) == 0 {
		return true
	}
	ps := c.byID[ru.PackID]
	g := (*pack.Grammar)(nil)
	if ps != nil {
		g = ps.view().grammar
	}
	if g == nil {
		return false
	}
	// The rule's environments against the chain's: they must meet. A
	// listed deny rule with no ids matches everywhere (fail closed), so it
	// counts as one for every environment.
	renvs := ru.EnvironmentIDs
	if renvs != nil && len(renvs) == 0 && ru.Effect == storage.EffectDeny {
		renvs = nil
	}
	if !chainEnvironmentsMeet(chain, renvs, ps) {
		return false
	}
	for _, cmd := range g.Commands {
		if policy.MatchCommand(ru.CommandPattern, cmd.Path) && chainAllowsCommand(chain, ru.PackID, cmd.Path) {
			return true
		}
	}
	return false
}

// overlaps reports whether two target patterns of a kind can match a
// common target. Patterns are subtrees (a/*), single targets or, for kind
// org, a domain's usernames (*@domain, D150), so two of them meet only when
// one covers the other.
func overlaps(kind, a, b string) bool {
	return policy.TargetPatternCovers(kind, a, b) || policy.TargetPatternCovers(kind, b, a)
}

// chainReachesEntry reports whether a request under a scope chain could
// ever be let through by a whitelist entry: its pack has a command every
// scope allows, it is in the chain's environment, and every scope that
// lists targets for the pack lists a pattern that meets it (for a secondary
// entry, one that matches its site, and, where the scope lists that kind
// for the site, a pattern that meets its key).
func (c *Core) chainReachesEntry(chain []*storage.Scope, e *storage.WhitelistEntry) bool {
	if len(chain) == 0 {
		return true
	}
	ps := c.byID[e.PackID]
	g := (*pack.Grammar)(nil)
	if ps != nil {
		g = ps.view().grammar
	}
	if g == nil {
		return false
	}
	reachable := false
	for _, cmd := range g.Commands {
		if chainAllowsCommand(chain, e.PackID, cmd.Path) {
			reachable = true
			break
		}
	}
	if !reachable {
		return false
	}
	if !chainEnvironmentsMeet(chain, e.EnvironmentIDs, ps) {
		return false
	}
	for _, s := range chain {
		if !policy.ScopeNarrowsTargets(s, e.PackID) {
			continue
		}
		if e.ParentTarget == "" {
			ok := false
			for _, p := range policy.ScopeTargets(s, e.PackID, e.TargetKind) {
				if overlaps(e.TargetKind, p, e.Pattern) {
					ok = true
					break
				}
			}
			if !ok {
				return false
			}
			continue
		}
		ok := false
		parentKind := ps.pack.ParentKind(e.TargetKind)
		for _, p := range policy.ScopeTargets(s, e.PackID, parentKind) {
			if policy.MatchTarget(parentKind, p, e.ParentTarget) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
		if pats, narrows := policy.ScopeSecondaryTargets(s, e.PackID, e.TargetKind, e.ParentTarget); narrows {
			ok = false
			for _, p := range pats {
				if p == "*" || e.Pattern == "*" || p == e.Pattern {
					ok = true
					break
				}
			}
			if !ok {
				return false
			}
		}
	}
	return true
}
