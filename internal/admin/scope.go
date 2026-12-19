package admin

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/token"
)

// Scopes and sessions.
//
// A scope is created from a session, or from another scope (a child), in
// the session's tenant. The core checks every part of it against what the
// parent may do and refuses anything wider (Options.CheckScope). The token
// is returned once, in the creation response, and only its hash is stored.
// A scope token may call only GET /me and POST .../scopes (a narrower
// child); every other route refuses it.

// Bounds of a new scope.
const (
	MaxScopeCommands = 50
	MaxScopeTargets  = 100
	MaxScopeCalls    = 1000000
	MaxScopeTTL      = 7 * 24 * time.Hour
)

type scopeCommandBody struct {
	Pack           string `json:"pack"`
	CommandPattern string `json:"command_pattern"`
}

type scopeTargetBody struct {
	Pack       string `json:"pack"`
	TargetKind string `json:"target_kind"`
	Pattern    string `json:"pattern"`
	// ParentTarget is required for a secondary kind (D56) and refused for
	// a primary one, as on a whitelist entry.
	ParentTarget string `json:"parent_target"`
}

// scopeTargetText names a scope's target pattern for a message.
func scopeTargetText(pattern, parent string) string {
	if parent == "" {
		return pattern
	}
	return pattern + " in " + parent
}

type scopeBody struct {
	Commands    []scopeCommandBody `json:"commands"`
	Targets     []scopeTargetBody  `json:"targets"`
	Environment string             `json:"environment"`
	TTLSeconds  *int64             `json:"ttl_seconds"`
	MaxCalls    *int64             `json:"max_calls"`
	Reason      string             `json:"reason"`
}

// ScopeCreated is the answer to creating a scope: the scope, and its token,
// shown this once.
type ScopeCreated struct {
	Scope *ScopeView `json:"scope"`
	Token string     `json:"token"`
}

// packFor finds a loaded pack by id, then by command word.
func (a *API) packFor(ref string) *pack.Pack {
	if pk := a.packs[ref]; pk != nil {
		return pk
	}
	for _, pk := range a.packs {
		if pk.Command == ref {
			return pk
		}
	}
	return nil
}

func unprocessable(code, format string, args ...any) error {
	return errf(http.StatusUnprocessableEntity, code, format, args...)
}

// isAdmin reports whether the caller administers the tenant in the path.
func isAdmin(req *request) bool {
	return req.person.IsPlatformAdmin || (req.membership != nil && req.membership.Role == storage.RoleAdmin)
}

func (a *API) createScope(req *request) (int, any, error) {
	var b scopeBody
	if err := decode(req, &b); err != nil {
		return 0, nil, err
	}
	pr := req.principal
	if pr.Session == nil || pr.Session.TenantID != req.tenant.ID {
		return 0, nil, errf(http.StatusConflict, "scope_tenant", "a scope is created in the tenant of your session; this session belongs to another tenant")
	}
	reason := strings.TrimSpace(b.Reason)
	if reason == "" {
		reason = "created with tg scope create"
	}
	if len(b.Commands) == 0 {
		return 0, nil, unprocessable("missing_field", "commands lists at least one command pattern the scope allows")
	}
	if len(b.Commands) > MaxScopeCommands || len(b.Targets) > MaxScopeTargets {
		return 0, nil, unprocessable("too_many", "a scope lists at most %d command patterns and %d target patterns", MaxScopeCommands, MaxScopeTargets)
	}
	in := &ScopeInput{EnvironmentID: strings.TrimSpace(b.Environment)}
	seen := map[string]bool{}
	for _, c := range b.Commands {
		pk := a.packFor(c.Pack)
		if pk == nil {
			return 0, nil, unprocessable("unknown_pack", "no pack %q is loaded", c.Pack)
		}
		if err := policy.CheckCommandPattern(c.CommandPattern); err != nil {
			return 0, nil, unprocessable("invalid_command_pattern", "command_pattern %q %v", c.CommandPattern, err)
		}
		key := pk.ID + "\x00" + c.CommandPattern
		if seen[key] {
			return 0, nil, unprocessable("duplicate", "command %s %s is listed twice", pk.ID, c.CommandPattern)
		}
		seen[key] = true
		in.Commands = append(in.Commands, storage.ScopeCommand{PackID: pk.ID, Pattern: c.CommandPattern})
	}
	for _, t := range b.Targets {
		pk := a.packFor(t.Pack)
		if pk == nil {
			return 0, nil, unprocessable("unknown_pack", "no pack %q is loaded", t.Pack)
		}
		if !policy.HasTargetKind(pk, t.TargetKind) {
			return 0, nil, unprocessable("unknown_target_kind", "pack %s has no target kind %q", pk.ID, t.TargetKind)
		}
		if err := checkTargetLevel(pk, t.TargetKind, t.ParentTarget, t.Pattern); err != nil {
			return 0, nil, err
		}
		key := pk.ID + "\x00" + t.TargetKind + "\x00" + t.Pattern + "\x00" + t.ParentTarget
		if seen[key] {
			return 0, nil, unprocessable("duplicate", "target %s %s %s is listed twice", pk.ID, t.TargetKind, scopeTargetText(t.Pattern, t.ParentTarget))
		}
		seen[key] = true
		in.Targets = append(in.Targets, storage.ScopeTarget{PackID: pk.ID, TargetKind: t.TargetKind, Pattern: t.Pattern, ParentTarget: t.ParentTarget})
	}
	// A secondary pattern (D56) narrows its parent target, so the scope
	// must also list a pattern that reaches the parent: a scope that lists
	// targets for a pack reaches no target it lists no pattern for, and a
	// project of a site the scope cannot reach would only mislead.
	for _, t := range in.Targets {
		if t.ParentTarget == "" {
			continue
		}
		pk := a.packs[t.PackID]
		parentKind := pk.ParentKind(t.TargetKind)
		reached := false
		for _, p := range in.Targets {
			if p.PackID == t.PackID && p.TargetKind == parentKind && p.ParentTarget == "" && policy.MatchTarget(parentKind, p.Pattern, t.ParentTarget) {
				reached = true
			}
		}
		if !reached {
			return 0, nil, unprocessable("invalid_parent_target", "target %s %s %s needs the scope to list %s %s too", t.PackID, t.TargetKind,
				scopeTargetText(t.Pattern, t.ParentTarget), parentKind, t.ParentTarget)
		}
	}
	if b.TTLSeconds != nil {
		if *b.TTLSeconds < 1 || time.Duration(*b.TTLSeconds)*time.Second > MaxScopeTTL {
			return 0, nil, unprocessable("invalid_ttl", "ttl_seconds must be from 1 to %d", int64(MaxScopeTTL/time.Second))
		}
		in.TTL, in.TTLGiven = time.Duration(*b.TTLSeconds)*time.Second, true
	}
	if b.MaxCalls != nil {
		if *b.MaxCalls < 1 || *b.MaxCalls > MaxScopeCalls {
			return 0, nil, unprocessable("invalid_max_calls", "max_calls must be from 1 to %d", MaxScopeCalls)
		}
		in.MaxCalls, in.MaxGiven = int(*b.MaxCalls), true
	}
	if a.checkScope == nil {
		return 0, nil, errf(http.StatusNotImplemented, "not_available", "scopes are not available")
	}
	var out ScopeCreated
	err := a.db.Write(req.ctx, func(tx storage.Tx) error {
		s, err := a.checkScope(tx, pr, req.tenant, in, req.now)
		if err != nil {
			return err
		}
		tok, hash := token.New(token.KindScope)
		s.ID, s.TokenHash, s.CreatedAt, s.CallsUsed, s.RevokedAt = ids.New(), hash, req.now, 0, nil
		s.TenantID, s.PersonID, s.SessionID = req.tenant.ID, pr.Session.PersonID, pr.Session.ID
		ts := tx.Tenant(req.tenant.ID)
		if err := ts.InsertScope(s); err != nil {
			return err
		}
		// The audit image holds the environment's id only.
		if err := ts.AppendAudit(audit(req, storage.ActionScopeCreate, "scope", s.ID, nil, scopeAuditImage(s, req.now), reason)); err != nil {
			return err
		}
		envs, err := envIndexTx(tx)
		if err != nil {
			return err
		}
		// A scope the view cannot show (a child that took two
		// environments from a hand-made parent) is refused, and so not
		// created.
		view, err := scopeView(s, req.now, envs)
		if err != nil {
			return err
		}
		out = ScopeCreated{Scope: view, Token: tok}
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, out, nil
}

func (a *API) listScopes(req *request) (int, any, error) {
	n, err := limit(req)
	if err != nil {
		return 0, nil, err
	}
	before, err := cursor(req)
	if err != nil {
		return 0, nil, err
	}
	f := storage.ScopeFilter{Before: before, Limit: n}
	if !isAdmin(req) {
		f.PersonID = req.person.ID // members see their own
	}
	var rows []*storage.Scope
	err = a.db.Read(req.ctx, func(tx storage.Tx) error {
		rows, err = tx.Tenant(req.tenant.ID).ListScopes(f)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	envs, err := a.envIndex(req)
	if err != nil {
		return 0, nil, err
	}
	p, err := pageOfErr(rows, n, func(s *storage.Scope) (*ScopeView, error) { return scopeView(s, req.now, envs) },
		func(s *storage.Scope) string { return s.ID })
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, p, nil
}

// scopeAuditImage is a scope's audit image: its view with the environment's
// id only, or, for a scope whose environment list the single field cannot
// show, that view with the field empty and the whole list beside
// it, so revoking such a scope is never refused for want of an image.
func scopeAuditImage(s *storage.Scope, now time.Time) any {
	if v, err := scopeView(s, now, nil); err == nil {
		return v
	}
	c := *s
	c.EnvironmentIDs = nil
	v, _ := scopeView(&c, now, nil)
	return struct {
		*ScopeView
		EnvironmentIDs []string `json:"environment_ids"`
	}{v, s.EnvironmentIDs}
}

// visibleScope reads a scope the caller may see: their own, or any for an
// administrator.
func visibleScope(tx storage.Tx, req *request) (*storage.Scope, error) {
	s, err := tx.Tenant(req.tenant.ID).GetScope(req.params["scope_id"])
	if errors.Is(err, storage.ErrNotFound) || (err == nil && s.PersonID != req.person.ID && !isAdmin(req)) {
		return nil, errf(http.StatusNotFound, "scope_not_found", "no scope with that id that you may see")
	}
	return s, err
}

func (a *API) getScope(req *request) (int, any, error) {
	var v *ScopeView
	err := a.db.Read(req.ctx, func(tx storage.Tx) error {
		s, err := visibleScope(tx, req)
		if err != nil {
			return err
		}
		envs, err := envIndexTx(tx)
		if err != nil {
			return err
		}
		v, err = scopeView(s, req.now, envs)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, v, nil
}

// revokeScope revokes a scope and every scope below it, in one statement.
// The reason is optional.
func (a *API) revokeScope(req *request) (int, any, error) {
	var b reasonBody
	if err := decode(req, &b); err != nil {
		return 0, nil, err
	}
	reason := strings.TrimSpace(b.Reason)
	if reason == "" {
		reason = "revoked with tg scope revoke"
	}
	var out map[string]any
	err := a.db.Write(req.ctx, func(tx storage.Tx) error {
		s, err := visibleScope(tx, req)
		if err != nil {
			return err
		}
		revoked, err := tx.Tenant(req.tenant.ID).RevokeScope(s.ID, req.now)
		if err != nil {
			return err
		}
		if len(revoked) == 0 {
			return errf(http.StatusConflict, "already_revoked", "the scope and every scope below it are already revoked")
		}
		out = map[string]any{"scope_id": s.ID, "revoked": revoked}
		return tx.Tenant(req.tenant.ID).AppendAudit(audit(req, storage.ActionScopeRevoke, "scope", s.ID,
			scopeAuditImage(s, req.now), out, reason))
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}

// revokeSession revokes a session and every scope descended from it. A
// member may revoke their own sessions; an administrator any in the tenant.
func (a *API) revokeSession(req *request) (int, any, error) {
	var b reasonBody
	if err := decode(req, &b); err != nil {
		return 0, nil, err
	}
	reason := strings.TrimSpace(b.Reason)
	if reason == "" {
		reason = "session revoked"
	}
	var out map[string]any
	err := a.db.Write(req.ctx, func(tx storage.Tx) error {
		ts := tx.Tenant(req.tenant.ID)
		s, err := ts.GetSession(req.params["session_id"])
		if errors.Is(err, storage.ErrNotFound) || (err == nil && s.PersonID != req.person.ID && !isAdmin(req)) {
			return errf(http.StatusNotFound, "session_not_found", "no session with that id that you may see")
		}
		if err != nil {
			return err
		}
		if s.RevokedAt != nil {
			return errf(http.StatusConflict, "already_revoked", "the session is already revoked")
		}
		scopes, err := ts.RevokeSession(s.ID, req.now)
		if err != nil {
			return err
		}
		out = map[string]any{"session_id": s.ID, "revoked_scopes": scopes}
		return ts.AppendAudit(audit(req, storage.ActionSessionRevoke, "session", s.ID, sessionView(s), out, reason))
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}
