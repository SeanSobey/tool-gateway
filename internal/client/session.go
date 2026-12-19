package client

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Tokens on the client side.
//
// A client sends one of two tokens with every exec, help and admin request:
//
//   - TG_SCOPE, when it is set: a scope token a parent agent handed to this
//     subagent. The client sends it and nothing else. If the core refuses
//     it, the client stops; it never falls back to a session token or the
//     core's own token.
//   - Otherwise a session token for the shell's selection (TG_TENANT,
//     TG_PROFILE, TG_CLIENT), kept in sessions.json in the state folder. The
//     first command for a selection asks the core for one with the core's
//     own token from core.json; later commands reuse it. A session the core
//     refuses (expired, revoked, or bound to another tenant or profile than
//     the selection now resolves to) is replaced once and the request sent
//     again. One that has less than an hour left is replaced before use, so
//     a scope created from it can live its default hour.
//
// The client reads core.json for the core's port in every case, and uses
// the core's own token only to obtain a session, check health and stop the
// core.

// sessionRefresh is how long a cached session must still have to be used.
const sessionRefresh = time.Hour

type cachedSession struct {
	Token     string    `json:"token"`
	SessionID string    `json:"session_id"`
	TenantID  string    `json:"tenant_id"`
	ExpiresAt time.Time `json:"expires_at"`
}

// selectionKey names the shell's selection in the cache. For a remote core
// its address is part of the key, so a session of one core is never
// sent to another; a local core's key is as before.
func (c *Client) selectionKey() string {
	key := envTenant() + "\x00" + strings.TrimSpace(os.Getenv(wire.EnvProfile)) + "\x00" + envClient()
	if c.Remote != nil {
		key += "\x00" + c.Remote.Base
	}
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:16])
}

func (c *Client) readSessions() map[string]cachedSession {
	out := map[string]cachedSession{}
	data, err := os.ReadFile(filepath.Join(c.Dir, state.SessionsFile))
	if err == nil {
		_ = json.Unmarshal(data, &out)
	}
	return out
}

// saveSession stores a session for the selection and drops expired ones.
// The cache is best effort: two clients writing at once may lose one entry,
// which only costs a new session later.
func (c *Client) saveSession(key string, s cachedSession) {
	all := c.readSessions()
	now := time.Now()
	for k, v := range all {
		if !now.Before(v.ExpiresAt) {
			delete(all, k)
		}
	}
	all[key] = s
	data, err := json.Marshal(all)
	if err != nil {
		return
	}
	_ = state.WriteFileAtomic(c.Dir, state.SessionsFile, data)
}

func (c *Client) dropSession(key string) {
	all := c.readSessions()
	if _, ok := all[key]; !ok {
		return
	}
	delete(all, key)
	data, err := json.Marshal(all)
	if err != nil {
		return
	}
	_ = state.WriteFileAtomic(c.Dir, state.SessionsFile, data)
}

// credential returns the token to send: TG_SCOPE when set (scoped is true),
// otherwise a session token for the selection, a new one when fresh is set
// or none usable is cached.
func (c *Client) credential(s *state.CoreState, fresh bool) (tok string, scoped bool, err error) {
	if v := strings.TrimSpace(os.Getenv(wire.EnvScope)); v != "" {
		return v, true, nil
	}
	key := c.selectionKey()
	if fresh {
		c.dropSession(key)
	} else if cs, ok := c.readSessions()[key]; ok && time.Until(cs.ExpiresAt) > sessionRefresh && cs.Token != "" {
		return cs.Token, false, nil
	}
	resp := &wire.SessionResponse{}
	req := wire.SessionRequest{Tenant: envTenant(), Profile: strings.TrimSpace(os.Getenv(wire.EnvProfile)), Client: envClient()}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := post(ctx, s, wire.PathSession, s.Token, req, resp); err != nil {
		return "", false, err
	}
	c.saveSession(key, cachedSession{Token: resp.Token, SessionID: resp.SessionID, TenantID: resp.TenantID, ExpiresAt: resp.ExpiresAt})
	return resp.Token, false, nil
}

// refreshable reports whether a refusal means the session token should be
// replaced and the request sent again.
func refreshable(status int, code string) bool {
	return status == 401 || (status == 409 && code == wire.CodeSessionMismatch)
}
