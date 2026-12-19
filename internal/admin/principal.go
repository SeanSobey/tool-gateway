package admin

import (
	"context"

	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// Principal is who a request is authenticated as: a session, or
// a scope with the session it descends from. The core's guard checks the
// bearer token and puts the principal in the request's context; the admin
// API reads it from there and refuses a request without one.
type Principal struct {
	// PersonID is the session's person.
	PersonID string
	// Session is the session the token names, or the scope's session.
	Session *storage.Session
	// Scope is set when the token is a scope token; Chain holds the
	// scope's ancestors, its parent first.
	Scope *storage.Scope
	Chain []*storage.Scope
	// ScopeError says why a scope token cannot be used (revoked, expired);
	// "" when it can. The admin API refuses such a token; the agent
	// endpoints log the attempt and deny it.
	ScopeError string
}

// ScopeChain is the scope followed by its ancestors, or nil for a session.
func (p *Principal) ScopeChain() []*storage.Scope {
	if p == nil || p.Scope == nil {
		return nil
	}
	return append([]*storage.Scope{p.Scope}, p.Chain...)
}

type principalKey struct{}

// WithPrincipal returns a context that carries p.
func WithPrincipal(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// PrincipalFrom returns the principal a context carries, or nil.
func PrincipalFrom(ctx context.Context) *Principal {
	p, _ := ctx.Value(principalKey{}).(*Principal)
	return p
}
