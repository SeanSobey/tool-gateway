package core

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/token"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Sign-in to the admin UI by one-time link (decision D45).
//
// `tg ui` asks the core for a code with the core's own token
// (POST /agent/v1/sign-in-code), the same way the client asks for a
// session. The core makes a random code (token.NewCode: 256 bits), keeps
// only its hash, in memory, with the person it identified, for at most
// SignInCodeTTL, and returns it. `tg ui` opens the browser at
// http://127.0.0.1:<port>/#/sign-in?code=<code>; the fragment never reaches
// the server. The UI posts the code to POST /api/v1/auth/exchange, the one
// admin route that takes no token, and receives a session token of client
// kind admin-ui for that person.
//
// A code works once: it is removed when it is presented, whether the
// exchange then succeeds or not. A wrong, used or expired code gets the
// same 401 invalid_code. Failed exchanges are counted per core in a
// sliding window; after SignInFailureLimit failures in SignInFailureWindow
// every exchange, good codes included, is refused with 429
// too_many_attempts until the window has room, so a code cannot be
// guessed. Because the window slides, something that keeps failing at more
// than SignInFailureLimit a minute keeps sign-in blocked for as long as it
// runs; while it is blocked, the code endpoint refuses too, so tg ui says
// why. Codes are bound to the core that issued them (they live in its
// memory) and to the person it identified. No code appears in a log, an
// error or an audit event.

// SignInBlockedMessage is what tg ui prints while sign-in is blocked.
const SignInBlockedMessage = "sign-in to the admin UI is blocked: 10 or more sign-in attempts with a wrong code failed in the last minute, " +
	"so something on this machine may be guessing codes. Sign-in stays blocked while such failures continue; " +
	"find what is sending them (core.log does not record codes), then run tg ui again"

// CodeSignInBlocked is the error code of a refused sign-in code request.
const CodeSignInBlocked = "too_many_attempts"

// Sign-in limits.
const (
	SignInCodeTTL       = 60 * time.Second
	SignInFailureLimit  = 10
	SignInFailureWindow = time.Minute
	// maxSignInCodes bounds the codes outstanding at once; the oldest is
	// dropped when a new one would pass it.
	maxSignInCodes = 16
)

// signInCodes is the core's outstanding sign-in codes and recent failed
// exchanges.
type signInCodes struct {
	mu       sync.Mutex
	codes    map[string]signInCode // by hash
	failures []time.Time           // oldest first
}

type signInCode struct {
	personID string
	issued   time.Time
	expires  time.Time
}

// prune drops expired codes and failures outside the window. Called with mu
// held.
func (s *signInCodes) prune(now time.Time) {
	for h, c := range s.codes {
		if !now.Before(c.expires) {
			delete(s.codes, h)
		}
	}
	cut := 0
	for cut < len(s.failures) && !s.failures[cut].After(now.Add(-SignInFailureWindow)) {
		cut++
	}
	s.failures = s.failures[cut:]
}

// add records a new code for a person.
func (s *signInCodes) add(hash, personID string, now time.Time) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.codes == nil {
		s.codes = map[string]signInCode{}
	}
	s.prune(now)
	for len(s.codes) >= maxSignInCodes {
		oldest := ""
		for h, c := range s.codes {
			if oldest == "" || c.issued.Before(s.codes[oldest].issued) {
				oldest = h
			}
		}
		delete(s.codes, oldest)
	}
	exp := now.Add(SignInCodeTTL)
	s.codes[hash] = signInCode{personID: personID, issued: now, expires: exp}
	return exp
}

// blocked reports whether exchanges are refused now: at least
// SignInFailureLimit failures within the last SignInFailureWindow.
func (s *signInCodes) blocked(now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prune(now)
	return len(s.failures) >= SignInFailureLimit
}

// take removes a code and returns its person. limited is true when too
// many exchanges failed recently, in which case the code is not looked at.
// A code that is unknown, used or expired gives "" and counts as a
// failure.
func (s *signInCodes) take(code string, now time.Time) (personID string, limited bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prune(now)
	if len(s.failures) >= SignInFailureLimit {
		return "", true
	}
	if token.IsCode(code) {
		h := token.Hash(code)
		if c, ok := s.codes[h]; ok {
			delete(s.codes, h)
			if now.Before(c.expires) {
				return c.personID, false
			}
		}
	}
	s.failures = append(s.failures, now)
	return "", false
}

// fail counts a failed exchange that passed take (the person can no
// longer be given a session).
func (s *signInCodes) fail(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures = append(s.failures, now)
}

// handleSignInCode issues a sign-in code for the admin UI to the person the
// core identifies, who must be known, active and in a tenant. The caller
// authenticated with the core's own token.
func (c *Core) handleSignInCode(w http.ResponseWriter, r *http.Request, _ *wire.SignInCodeRequest) {
	ext, err := c.identify(r)
	if err != nil {
		writeJSON(w, http.StatusForbidden, wire.ErrorBody{Error: "the caller could not be identified"})
		return
	}
	refusal := ""
	var person *storage.Person
	err = c.db.Read(r.Context(), func(tx storage.Tx) error {
		p := tx.Platform()
		var err error
		person, err = p.FindPersonByExternalID(ext)
		if errors.Is(err, storage.ErrNotFound) {
			refusal = "you are not known to this gateway"
			return nil
		}
		if err != nil {
			return err
		}
		if person.Status != storage.StatusActive {
			refusal = "your account is suspended"
			return nil
		}
		ms, err := p.MembershipsOf(person.ID)
		if err != nil {
			return err
		}
		if len(ms) == 0 {
			refusal = "you belong to no tenant; ask an administrator to add you to one"
		}
		return nil
	})
	if err != nil {
		c.logger.Printf("issuing a sign-in code: %v", err)
		writeJSON(w, http.StatusInternalServerError, wire.ErrorBody{Error: "the gateway could not issue a sign-in code; see core.log"})
		return
	}
	if refusal != "" {
		writeJSON(w, http.StatusForbidden, wire.ErrorBody{Error: refusal})
		return
	}
	// While exchanges are refused, a code would be refused too: say why
	// instead of handing one out.
	if c.signIn.blocked(c.now()) {
		writeJSON(w, http.StatusTooManyRequests, wire.ErrorBody{Error: SignInBlockedMessage, Code: CodeSignInBlocked})
		return
	}
	code, hash := token.NewCode()
	exp := c.signIn.add(hash, person.ID, c.now())
	writeJSON(w, http.StatusOK, wire.SignInCodeResponse{Code: code, ExpiresAt: exp})
}

// exchangeSignInCode is the admin API's Exchange: it trades a code for a
// session token of client kind admin-ui, bound to the person's default
// tenant (else their first membership) and no profile, as a session with
// no selection is. On the admin API a session acts as its person in any
// tenant they may reach.
func (c *Core) exchangeSignInCode(ctx context.Context, code string) (*admin.ExchangeResult, error) {
	now := c.now()
	invalid := &admin.Refusal{Status: http.StatusUnauthorized, Code: "invalid_code",
		Message: "this sign-in link was already used, has expired or is not valid; run tg ui for a new one"}
	personID, limited := c.signIn.take(code, now)
	if limited {
		return nil, &admin.Refusal{Status: http.StatusTooManyRequests, Code: "too_many_attempts",
			Message: "too many sign-in attempts failed in the last minute; sign-in stays blocked while failures continue at that rate. Run tg ui again: it says what to do"}
	}
	if personID == "" {
		return nil, invalid
	}
	tok, hash := token.New(token.KindSession)
	exp := now.Add(SessionTTL)
	sess := &storage.Session{ID: ids.New(), PersonID: personID, ClientKind: storage.ClientAdminUI, TokenHash: hash, StartedAt: now, ExpiresAt: &exp}
	usable := false
	err := c.db.Write(ctx, func(tx storage.Tx) error {
		p := tx.Platform()
		person, err := p.GetPerson(personID)
		if errors.Is(err, storage.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if person.Status != storage.StatusActive {
			return nil
		}
		if ms, err := p.MembershipsOf(person.ID); err != nil || len(ms) == 0 {
			return err
		}
		tenantID, _, err := bindSelection(p, tx, person, "", "")
		if err != nil || tenantID == "" {
			return err
		}
		sess.TenantID = tenantID
		usable = true
		return tx.Tenant(tenantID).InsertSession(sess)
	})
	if err != nil {
		c.logger.Printf("exchanging a sign-in code: %v", err)
		return nil, errors.New("the gateway could not issue a session")
	}
	if !usable {
		// The person was suspended or left every tenant after the code
		// was issued.
		c.signIn.fail(now)
		return nil, invalid
	}
	return &admin.ExchangeResult{Token: tok, ExpiresAt: exp}, nil
}
