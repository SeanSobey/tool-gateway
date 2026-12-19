package core

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// call is who makes a request, in which tenant and profile, and everything
// the decision needs that is read from the database: the connection chosen
// for the pack, the backend version it pins, the compiled policy layers, the
// tenant's command settings and the review states of the pack's commands.
// All of it is read in one read transaction.
type call struct {
	person  *storage.Person
	tenant  *storage.Tenant
	profile *storage.Profile // the chosen profile, active; nil when none

	// The connection for the pack, chosen before the command is parsed.
	// connMsg says why none could be chosen.
	conn    *storage.Connection
	connMsg string
	// scopeEnvMsg is connMsg when no connection was chosen because the
	// scope allows several environments and the request named none (D143):
	// help answers it with exit 123 as exec does.
	scopeEnvMsg string
	version     *storage.BackendVersion
	// envID is the environment the request runs in (the connection's), and
	// envLabel its label, for messages. envProduction holds every
	// environment's production flag (is_production) by id, which an allow
	// rule for a write must respect (D144); policyRequest treats an id it
	// does not hold as production (fail closed).
	envID, envLabel string
	envProduction   map[string]bool
	// candidates, for a pack whose connection host is a target
	// (host-target routing), are the environment's active connections when
	// there are several, sorted by name; conn and version are then nil
	// until decide picks the one whose host the command names. versions
	// holds each candidate's pinned backend version by connection id.
	candidates []*storage.Connection
	versions   map[string]*storage.BackendVersion

	layers policy.Layers
	// settings holds each command's switch rows (D142): the row for every
	// environment and the rows for single environments, by command path;
	// policy.CommandSwitch decides from them for the request's environment.
	settings map[string][]*storage.CommandSetting
	review   map[string]string // command path to review state
	// operations is each command path's operation as the catalog row has
	// it (the operation review and the enable rules saw); commandUsable
	// refuses a request whose parsed operation differs (D146).
	operations map[string]string
	// switched is set once decide has checked the switch, so the
	// simulator shows the row that decided (command_setting).
	switched bool

	// The session the request is made in, and for a scope token the scope
	// followed by its ancestors. scopeErr says why the scope
	// cannot be used, when it cannot.
	session  *storage.Session
	chain    []*storage.Scope
	scopeErr string

	// ruleLayer is the layer of the rule the decision names (rec.RuleID),
	// as the evaluator matched it; the simulator shows it.
	ruleLayer string
}

// environmentID is the environment the request runs in: the chosen
// connection's, else the one the candidates are in (host-target routing),
// else none.
func (cl *call) environmentID() string {
	if cl.conn != nil {
		return cl.conn.EnvironmentID
	}
	if len(cl.candidates) > 0 {
		return cl.envID
	}
	return ""
}

// authInfo is what the token says about a request.
type authInfo struct {
	personID string
	session  *storage.Session
	// bound is set for a session token: the request's selection must
	// resolve to the session's tenant and profile, or the client is told to
	// get a new session (errSessionMismatch).
	bound bool
	// chain is the scope and its ancestors for a scope token. The tenant
	// and profile are the scope's session's.
	chain    []*storage.Scope
	scopeErr string
}

func authOf(pr *admin.Principal) *authInfo {
	if pr == nil {
		return nil
	}
	return &authInfo{personID: pr.PersonID, session: pr.Session, bound: pr.Scope == nil, chain: pr.ScopeChain(), scopeErr: pr.ScopeError}
}

// errSessionMismatch means a session token was bound to another tenant or
// profile than the request's selection resolves to: the client gets a new
// session and sends the request again. Nothing is logged or run.
var errSessionMismatch = errors.New("the session belongs to another tenant or profile")

// selection is what the request asked for: tenant, profile and environment.
// scopeEnvs, for a scope token whose chain lists two or more environments
// in common and a request that names none, are those environments: the
// connection is not guessed among them (chooseConnection).
type selection struct {
	tenant, profile, env, envVar string
	scopeEnvs                    []string
}

func selectionOf(req *wire.ExecRequest) selection {
	return selection{tenant: strings.TrimSpace(req.Tenant), profile: strings.TrimSpace(req.Profile),
		env: strings.TrimSpace(req.Env), envVar: strings.TrimSpace(req.EnvVar)}
}

// callRefusal is why a request was refused before its command was looked at.
// logTenant is the tenant the refusal is recorded in: the tenant asked for
// when it exists (so its administrators see the attempt), otherwise the
// caller's default tenant, otherwise none (the core log only).
type callRefusal struct {
	message   string // for the caller; never holds an operating-system identifier
	reason    string // for the execution record
	logTenant string
	personID  string
}

// lookupTenant finds a tenant by id, then by name.
func lookupTenant(p storage.PlatformScope, ref string) (*storage.Tenant, error) {
	if ids.Valid(ref) {
		t, err := p.GetTenant(ref)
		if err == nil || !errors.Is(err, storage.ErrNotFound) {
			return t, err
		}
	}
	return p.FindTenantByName(ref)
}

// notMember is the message for a tenant the caller may not use. It is the
// same whether the tenant exists or not.
func notMember(ref string) string {
	return fmt.Sprintf("denied: you are not a member of tenant %q", ref)
}

// resolveCall identifies the caller, chooses the tenant (sel.tenant if set,
// otherwise the caller's default), checks the caller's current membership,
// chooses the profile, and, when ps is not nil, chooses the connection for
// the pack and reads what the decision needs. Everything is read in one read
// transaction; compiled policy versions come from memory.
//
// The person is the token's (au). For a scope token the tenant and profile
// are the scope's session's, and a selection that names others is refused;
// for a session token a selection that resolves to another tenant or
// profile than the session's gives errSessionMismatch.
func (c *Core) resolveCall(ctx context.Context, sel selection, ps *packState, au *authInfo) (*call, *callRefusal, error) {
	if au == nil || au.personID == "" {
		return nil, &callRefusal{message: "denied: the caller could not be identified", reason: "unknown caller"}, nil
	}
	cl := &call{session: au.session, chain: au.chain, scopeErr: au.scopeErr}
	scoped := len(au.chain) > 0
	if scoped && au.session != nil {
		// A scope runs in its session's tenant and profile. A selection
		// may only repeat them.
		if sel.tenant == "" {
			sel.tenant = au.session.TenantID
		}
		if sel.profile == "" {
			sel.profile = au.session.ProfileID
		}
		if sel.env == "" && sel.envVar == "" {
			// The environments every listing scope of the chain holds
			// (D143): the one, when there is one, chooses the connection;
			// with several, none is guessed. With none in common the scope
			// check refuses the request.
			switch envs := chainEnvironments(au.chain); {
			case len(envs) == 1:
				sel.envVar = envs[0]
			case len(envs) > 1:
				sel.scopeEnvs = envs
			}
		}
	}
	var ref *callRefusal
	err := c.db.Read(ctx, func(tx storage.Tx) error {
		p := tx.Platform()
		person, err := p.GetPerson(au.personID)
		if errors.Is(err, storage.ErrNotFound) {
			ref = &callRefusal{message: "denied: you are not known to this gateway", reason: "unknown person"}
			return nil
		}
		if err != nil {
			return err
		}
		cl.person = person
		if person.Status != storage.StatusActive {
			ref = &callRefusal{message: "denied: your account is suspended", reason: "person suspended",
				logTenant: person.DefaultTenantID, personID: person.ID}
			return nil
		}
		shown := sel.tenant
		var tenant *storage.Tenant
		switch {
		case sel.tenant != "":
			tenant, err = lookupTenant(p, sel.tenant)
		case person.DefaultTenantID != "":
			tenant, err = p.GetTenant(person.DefaultTenantID)
			if err == nil {
				shown = tenant.Name
			}
		default:
			ref = &callRefusal{message: "denied: no tenant is selected; run tg use <tenant> or set TG_TENANT", reason: "no tenant selected", personID: person.ID}
			return nil
		}
		if errors.Is(err, storage.ErrNotFound) {
			ref = &callRefusal{message: notMember(shown), reason: "not a member of the tenant", logTenant: person.DefaultTenantID, personID: person.ID}
			return nil
		}
		if err != nil {
			return err
		}
		ts := tx.Tenant(tenant.ID)
		if _, err := ts.Membership(person.ID); errors.Is(err, storage.ErrNotFound) {
			ref = &callRefusal{message: notMember(shown), reason: "not a member of the tenant", logTenant: tenant.ID, personID: person.ID}
			return nil
		} else if err != nil {
			return err
		}
		if tenant.Status != storage.StatusActive {
			ref = &callRefusal{message: fmt.Sprintf("denied: tenant %q is suspended", tenant.Name), reason: "tenant suspended",
				logTenant: tenant.ID, personID: person.ID}
			return nil
		}
		cl.tenant = tenant

		// The profile: TG_PROFILE, else the one tg use --profile stored,
		// which applies only in the person's default tenant.
		profileRef, stored := sel.profile, false
		if profileRef == "" && person.DefaultProfileID != "" && tenant.ID == person.DefaultTenantID && !scoped {
			profileRef, stored = person.DefaultProfileID, true
		}
		if profileRef != "" {
			pr, err := admin.ProfileFor(p, ts, profileRef)
			if err != nil && !errors.Is(err, storage.ErrNotFound) {
				return err
			}
			refuse := func(msg, reason string) {
				ref = &callRefusal{message: msg, reason: reason, logTenant: tenant.ID, personID: person.ID}
			}
			switch {
			case pr == nil && stored:
				refuse("denied: the profile chosen with tg use --profile is no longer available; choose another, or run tg use --no-profile", "unknown profile")
			case pr == nil:
				refuse(fmt.Sprintf("denied: no profile %q is available in tenant %q", profileRef, tenant.Name), "unknown profile")
			case pr.Status != storage.StatusActive:
				refuse(fmt.Sprintf("denied: profile %q is disabled; choose another, or run tg use --no-profile", pr.Name), "profile disabled")
			}
			if ref != nil {
				return nil
			}
			cl.profile = pr
		}
		profileID := ""
		if cl.profile != nil {
			profileID = cl.profile.ID
		}
		if s := au.session; s != nil && (s.TenantID != tenant.ID || s.ProfileID != profileID) {
			if scoped {
				ref = &callRefusal{message: "denied: this scope token belongs to another tenant or profile; leave TG_TENANT and TG_PROFILE unset for the subagent",
					reason: "scope: another tenant or profile", logTenant: tenant.ID, personID: person.ID}
				return nil
			}
			if au.bound {
				return errSessionMismatch
			}
		}
		if cl.layers, err = c.layersFor(p, ts); err != nil {
			return err
		}
		if ps == nil {
			return nil
		}
		if err := c.chooseConnection(p, ts, ps, sel, cl); err != nil {
			return err
		}
		return loadSettings(p, ts, ps, cl)
	})
	if err != nil {
		return nil, nil, err
	}
	return cl, ref, nil
}

// chooseConnection picks the tenant's connection for the pack:
//
//   - The environment is the gateway option --env, else TG_ENV, else, for
//     a scope token, the one environment its chain allows, else none. A
//     scope that allows several, with neither option, chooses none: connMsg
//     asks for --env. A pack with no environments refuses the option and
//     ignores the variable and the scope's environments.
//   - With an environment, the tenant's active connection for the pack in
//     that environment; with none, its active connection with no
//     environment.
//   - No connection, or more than one: nothing is chosen, and connMsg names
//     the environments that exist. The gateway never guesses.
//   - But for a pack whose connection host is a target (sqlcmd's server,
//     host-target routing): more than one is allowed, each on its own host.
//     They become the candidates, with their pinned versions, and decide
//     picks the one whose host the command names.
func (c *Core) chooseConnection(p storage.PlatformScope, ts storage.TenantScope, ps *packState, sel selection, cl *call) error {
	id := ps.pack.ID
	envs, err := ts.AllEnvironments()
	if err != nil {
		return err
	}
	envName := admin.EnvironmentLabels(envs)
	cl.envProduction = map[string]bool{}
	for _, e := range envs {
		cl.envProduction[e.ID] = e.IsProduction
	}
	ref := ""
	if policy.HasEnvironments(ps.pack) {
		ref = sel.env
		if ref == "" {
			ref = sel.envVar
		}
		if ref == "" && len(sel.scopeEnvs) > 1 {
			// A scope that allows several environments chooses none of
			// them: the request names one (D143).
			labels := make([]string, 0, len(sel.scopeEnvs))
			for _, id := range sel.scopeEnvs {
				label := envName[id]
				if label == "" {
					label = id
				}
				labels = append(labels, label)
			}
			cl.connMsg = fmt.Sprintf("this scope allows environments %s: name one with --env", strings.Join(labels, ", "))
			cl.scopeEnvMsg = cl.connMsg
			return nil
		}
	} else if sel.env != "" {
		cl.connMsg = fmt.Sprintf("%s has no environments; leave out --env", id)
		return nil
	}
	envID := ""
	if ref != "" {
		e := admin.FindEnvironment(envs, ref)
		if e == nil {
			cl.connMsg = admin.UnknownEnvironmentMessage(envs, ref)
			return nil
		}
		envID = e.ID
	}
	conns, err := ts.ActiveConnections(id, envID)
	if err != nil {
		return err
	}
	cl.envID, cl.envLabel = envID, envName[envID]
	switch {
	case len(conns) > 1 && ps.pack.HostRouted():
		sort.Slice(conns, func(i, j int) bool { return conns[i].Name < conns[j].Name })
		cl.candidates = conns
		cl.versions = map[string]*storage.BackendVersion{}
		for _, cn := range conns {
			if cn.BackendVersionID == "" {
				continue
			}
			v, err := p.GetBackendVersion(cn.BackendVersionID)
			if err != nil && !errors.Is(err, storage.ErrNotFound) {
				return err
			}
			if v != nil {
				cl.versions[cn.ID] = v
			}
		}
		return nil
	case len(conns) > 1:
		cl.connMsg = fmt.Sprintf("tenant %q has %d active connections for %s; disable all but one with tg admin connection disable", cl.tenant.Name, len(conns), id)
		return nil
	case len(conns) == 1:
		cl.conn = conns[0]
	default:
		// A core in a container refuses every connection of a pack it
		// cannot run there, so the usual "create one with tg admin
		// connection add" would point at a command that is refused.
		if c.docker {
			if why := ps.pack.ContainerProblem(); why != "" {
				if ps.pack.ContainerRefusal() == "" {
					why += "; use a local core (mode 1) for " + id
				}
				cl.connMsg = fmt.Sprintf("tenant %q has no active connection for %s, and a core in a container (docker mode) cannot have one: %s",
					cl.tenant.Name, id, why)
				return nil
			}
		}
		all, err := ts.ListConnections(storage.Page{})
		if err != nil {
			return err
		}
		var withEnv []string
		for _, cn := range all {
			if cn.PackID == id && cn.Status == storage.StatusActive && cn.EnvironmentID != "" {
				withEnv = append(withEnv, envName[cn.EnvironmentID])
			}
		}
		sort.Strings(withEnv)
		switch {
		case ref == "" && len(withEnv) > 0:
			cl.connMsg = fmt.Sprintf("%s needs an environment: give tg --env <name> %s ... or set %s; tenant %q has %s connections in: %s",
				id, ps.pack.Command, wire.EnvEnvironment, cl.tenant.Name, id, strings.Join(withEnv, ", "))
		case ref != "":
			has := "none"
			if len(withEnv) > 0 {
				has = strings.Join(withEnv, ", ")
			}
			cl.connMsg = fmt.Sprintf("tenant %q has no active connection for %s in environment %s; it has %s connections in: %s",
				cl.tenant.Name, id, envName[envID], id, has)
		default:
			cl.connMsg = fmt.Sprintf("tenant %q has no active connection for %s; a tenant administrator creates one with: tg admin connection add --pack %s --name %s --host <host> --reason \"<why>\"",
				cl.tenant.Name, id, id, id)
		}
		return nil
	}
	if cl.conn.BackendVersionID != "" {
		v, err := p.GetBackendVersion(cl.conn.BackendVersionID)
		if err != nil && !errors.Is(err, storage.ErrNotFound) {
			return err
		}
		cl.version = v
	}
	return nil
}

// normalClient maps the client kind the caller sent to a known one.
func normalClient(kind string) string {
	for _, k := range storage.ClientKinds {
		if kind == k {
			return k
		}
	}
	return storage.ClientOther
}

// layersFor returns the compiled current versions of the platform's and the
// tenant's policies. A version is compiled the first time it is seen and
// kept: versions never change, so the cache is never stale, and a new
// current version is picked up on the next request.
func (c *Core) layersFor(p storage.PlatformScope, ts storage.TenantScope) (policy.Layers, error) {
	plat, err := c.compiled(p.PlatformPolicy())
	if err != nil {
		return policy.Layers{}, err
	}
	ten, err := c.compiled(ts)
	if err != nil {
		return policy.Layers{}, err
	}
	return policy.Layers{Platform: plat, Tenant: ten}, nil
}

func (c *Core) compiled(ps storage.PolicyStore) (*policy.Set, error) {
	pol, err := ps.GetPolicy()
	if errors.Is(err, storage.ErrNotFound) {
		return nil, nil
	}
	if err != nil || pol.CurrentVersionID == "" {
		return nil, err
	}
	c.cacheMu.Lock()
	s := c.compiledSets[pol.CurrentVersionID]
	c.cacheMu.Unlock()
	if s != nil {
		return s, nil
	}
	v, err := ps.GetPolicyVersion(pol.CurrentVersionID)
	if err != nil {
		return nil, err
	}
	set, err := storage.VersionSet(ps, pol, v)
	if err != nil {
		return nil, err
	}
	s = policy.Compile(set)
	c.cacheMu.Lock()
	c.compiledSets[pol.CurrentVersionID] = s
	c.cacheMu.Unlock()
	return s, nil
}
