package core

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/token"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Tokens.
//
// Three kinds of bearer token reach the core:
//
//   - The core's own token, from core.json. It is accepted only to obtain
//     a session token (POST /agent/v1/session), a sign-in code for the
//     admin UI (POST /agent/v1/sign-in-code, signin.go), and on
//     /health and the stop endpoint, which act on the core itself.
//   - A session token, for one person, tenant, profile and client kind. It
//     authenticates exec, help and the admin API. It expires after
//     SessionTTL and can be revoked.
//   - A scope token, handed by a parent to a subagent. It authenticates exec
//     and help under the scope, and on the admin API only GET /me and the
//     creation of a narrower scope.
//
// Only the SHA-256 of a session or scope token is stored. A token is looked
// up by its hash and the stored hash is compared again in constant time;
// validity (revoked, expired) is read from the row on every request, so a
// revocation applies to the next request.

// SessionTTL is how long a session token lives.
const SessionTTL = 12 * time.Hour

// MaxScopeDepth bounds how many scopes can stand above one another.
const MaxScopeDepth = 8

type authKind int

const (
	authNone authKind = iota
	authCore
	authSession
	authScope
)

// tokenRef is where a token hash points. Hashes never move, so this is
// cached; the row's validity is read every time.
type tokenRef struct {
	kind, tenantID, id string
}

// authFailure is why a token was refused.
type authFailure struct {
	code, msg string
}

// authenticate reads the bearer token and works out who it names.
func (c *Core) authenticate(r *http.Request) (authKind, *admin.Principal, *authFailure) {
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || got == "" {
		return authNone, nil, &authFailure{wire.CodeUnauthenticated, "missing or wrong token"}
	}
	a := sha256.Sum256([]byte(got))
	b := sha256.Sum256([]byte(c.token))
	if subtle.ConstantTimeCompare(a[:], b[:]) == 1 {
		return authCore, nil, nil
	}
	kind := token.Kind(got)
	if kind == "" {
		return authNone, nil, &authFailure{wire.CodeUnauthenticated, "missing or wrong token"}
	}
	hash := token.Hash(got)
	pr, fail, err := c.principalFor(r.Context(), hash)
	if err != nil {
		c.logger.Printf("checking a token: %v", err)
		return authNone, nil, &authFailure{wire.CodeUnauthenticated, "the token could not be checked; see core.log"}
	}
	if fail != nil {
		return authNone, nil, fail
	}
	if pr.Scope != nil {
		return authScope, pr, nil
	}
	return authSession, pr, nil
}

// principalFor reads the session or scope a token hash names.
func (c *Core) principalFor(ctx context.Context, hash string) (*admin.Principal, *authFailure, error) {
	wrong := &authFailure{wire.CodeUnauthenticated, "missing or wrong token"}
	var ref tokenRef
	if v, ok := c.tokenRefs.Load(hash); ok {
		ref = v.(tokenRef)
	}
	now := c.now()
	var pr *admin.Principal
	var fail *authFailure
	err := c.db.Read(ctx, func(tx storage.Tx) error {
		if ref.id == "" {
			kind, tenantID, id, err := tx.Platform().FindToken(hash)
			if errors.Is(err, storage.ErrNotFound) {
				fail = wrong
				return nil
			}
			if err != nil {
				return err
			}
			ref = tokenRef{kind, tenantID, id}
		}
		ts := tx.Tenant(ref.tenantID)
		if ref.kind == token.KindSession {
			s, err := ts.GetSession(ref.id)
			if err != nil {
				return err
			}
			if !token.Equal(s.TokenHash, hash) {
				fail = wrong
				return nil
			}
			if why := sessionUnusable(s, now); why != nil {
				fail = why
				return nil
			}
			pr = &admin.Principal{PersonID: s.PersonID, Session: s}
			return nil
		}
		sc, err := ts.GetScope(ref.id)
		if err != nil {
			return err
		}
		if !token.Equal(sc.TokenHash, hash) {
			fail = wrong
			return nil
		}
		pr, err = c.scopePrincipal(ts, sc, now)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	if fail == nil && ref.id != "" {
		c.tokenRefs.Store(hash, ref)
	}
	return pr, fail, nil
}

// sessionUnusable says why a session cannot authenticate at now, or nil.
func sessionUnusable(s *storage.Session, now time.Time) *authFailure {
	switch {
	case s.RevokedAt != nil:
		return &authFailure{wire.CodeSessionRevoked, "the session was revoked"}
	case s.ExpiresAt == nil || !now.Before(*s.ExpiresAt):
		return &authFailure{wire.CodeSessionExpired, "the session has expired"}
	}
	return nil
}

// scopePrincipal reads a scope's session and ancestors and says whether the
// scope can be used.
func (c *Core) scopePrincipal(ts storage.TenantScope, sc *storage.Scope, now time.Time) (*admin.Principal, error) {
	s, err := ts.GetSession(sc.SessionID)
	if err != nil {
		return nil, err
	}
	pr := &admin.Principal{PersonID: s.PersonID, Session: s, Scope: sc}
	seen := map[string]bool{sc.ID: true}
	for parent := sc.ParentScopeID; parent != ""; {
		if seen[parent] || len(pr.Chain) >= MaxScopeDepth {
			return nil, fmt.Errorf("scope %s has a broken chain of parents", sc.ID)
		}
		seen[parent] = true
		p, err := ts.GetScope(parent)
		if err != nil {
			return nil, err
		}
		pr.Chain = append(pr.Chain, p)
		parent = p.ParentScopeID
	}
	if why := policy.ChainUsable(pr.ScopeChain(), now); why != "" {
		pr.ScopeError = why
	} else if f := sessionUnusable(s, now); f != nil {
		pr.ScopeError = "its session cannot be used: " + f.msg
	}
	return pr, nil
}

// handleSession issues a session token to the caller, who authenticated
// with the core's own token. The person is the one the core identifies (in
// local mode, the operating-system user). The session is bound to the
// tenant and profile the selection resolves to; when the selection does not
// resolve (a tenant the person is not a member of, an unknown or disabled
// profile), it is bound to the person's default tenant, else their first
// membership, and no profile, so that the request that follows is refused
// and logged by the executor as before. A person with no tenant at all gets
// no session.
func (c *Core) handleSession(w http.ResponseWriter, r *http.Request, req *wire.SessionRequest) {
	ext, err := c.identify(r)
	if err != nil {
		writeJSON(w, http.StatusForbidden, wire.ErrorBody{Error: "the caller could not be identified"})
		return
	}
	now := c.now()
	tok, hash := token.New(token.KindSession)
	exp := now.Add(SessionTTL)
	sess := &storage.Session{ID: ids.New(), ClientKind: normalClient(strings.TrimSpace(req.Client)), TokenHash: hash, StartedAt: now, ExpiresAt: &exp}
	refusal := ""
	err = c.db.Write(r.Context(), func(tx storage.Tx) error {
		p := tx.Platform()
		person, err := p.FindPersonByExternalID(ext)
		if errors.Is(err, storage.ErrNotFound) {
			refusal = "you are not known to this gateway"
			return nil
		}
		if err != nil {
			return err
		}
		sess.PersonID = person.ID
		tenantID, profileID, err := bindSelection(p, tx, person, strings.TrimSpace(req.Tenant), strings.TrimSpace(req.Profile))
		if err != nil {
			return err
		}
		if tenantID == "" {
			refusal = "you belong to no tenant; ask an administrator to add you to one"
			return nil
		}
		sess.TenantID, sess.ProfileID = tenantID, profileID
		return tx.Tenant(tenantID).InsertSession(sess)
	})
	if err != nil {
		c.logger.Printf("issuing a session: %v", err)
		writeJSON(w, http.StatusInternalServerError, wire.ErrorBody{Error: "the gateway could not issue a session; see core.log"})
		return
	}
	if refusal != "" {
		writeJSON(w, http.StatusForbidden, wire.ErrorBody{Error: refusal})
		return
	}
	writeJSON(w, http.StatusOK, wire.SessionResponse{Token: tok, SessionID: sess.ID, TenantID: sess.TenantID, ProfileID: sess.ProfileID, ExpiresAt: exp})
}

// bindSelection resolves the tenant and profile a new session is bound to.
func bindSelection(p storage.PlatformScope, tx storage.Tx, person *storage.Person, tenantRef, profileRef string) (string, string, error) {
	member := func(id string) (bool, error) {
		_, err := tx.Tenant(id).Membership(person.ID)
		if errors.Is(err, storage.ErrNotFound) {
			return false, nil
		}
		return err == nil, err
	}
	tenantID, selected := "", false
	switch {
	case tenantRef != "":
		t, err := lookupTenant(p, tenantRef)
		if err != nil && !errors.Is(err, storage.ErrNotFound) {
			return "", "", err
		}
		if t != nil {
			ok, err := member(t.ID)
			if err != nil {
				return "", "", err
			}
			if ok {
				tenantID, selected = t.ID, true
			}
		}
	case person.DefaultTenantID != "":
		ok, err := member(person.DefaultTenantID)
		if err != nil {
			return "", "", err
		}
		if ok {
			tenantID, selected = person.DefaultTenantID, true
		}
	}
	if tenantID == "" {
		// The selection did not resolve: bind to the default tenant, else
		// the first membership. The executor refuses and logs the request.
		if person.DefaultTenantID != "" {
			tenantID = person.DefaultTenantID
		} else {
			ms, err := p.MembershipsOf(person.ID)
			if err != nil {
				return "", "", err
			}
			if len(ms) == 0 {
				return "", "", nil
			}
			tenantID = ms[0].TenantID
		}
	}
	if !selected {
		return tenantID, "", nil
	}
	ref := profileRef
	if ref == "" && person.DefaultProfileID != "" && tenantID == person.DefaultTenantID {
		ref = person.DefaultProfileID
	}
	if ref == "" {
		return tenantID, "", nil
	}
	pr, err := admin.ProfileFor(p, tx.Tenant(tenantID), ref)
	if errors.Is(err, storage.ErrNotFound) || (err == nil && pr.Status != storage.StatusActive) {
		return tenantID, "", nil
	}
	if err != nil {
		return "", "", err
	}
	return tenantID, pr.ID, nil
}
