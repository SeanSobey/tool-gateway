package core

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/token"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

const exchangePath = admin.Base + "/auth/exchange"

// signInCode asks the core for a sign-in code with an Authorization header
// of the caller's choosing, as a person; it returns the status and the code.
func (e *env) signInCode(auth string, who *LocalUser) (int, string) {
	e.t.Helper()
	resp, data := e.request(http.MethodPost, wire.PathSignInCode, "{}", func(r *http.Request) {
		r.Header.Set("Authorization", auth)
		if who != nil {
			r.Header.Set(personHeader, who.ExternalID)
		}
	})
	var out wire.SignInCodeResponse
	if resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal(data, &out); err != nil || !token.IsCode(out.Code) {
			e.t.Fatalf("sign-in code: %s", data)
		}
		if d := out.ExpiresAt.Sub(e.core.now()); d > SignInCodeTTL || d <= 0 {
			e.t.Errorf("the code expires in %s", d)
		}
	}
	return resp.StatusCode, out.Code
}

// exchange posts a code as the UI does: no Authorization header.
func (e *env) exchange(code string, edit func(*http.Request)) (int, string, *admin.ExchangeResult) {
	e.t.Helper()
	body, _ := json.Marshal(map[string]string{"code": code})
	resp, data := e.request(http.MethodPost, exchangePath, string(body), func(r *http.Request) {
		r.Header.Del("Authorization")
		if edit != nil {
			edit(r)
		}
	})
	var eb struct {
		Error struct{ Code string } `json:"error"`
	}
	_ = json.Unmarshal(data, &eb)
	if resp.StatusCode != http.StatusOK {
		if resp.Header.Get("Cache-Control") != "no-store" {
			e.t.Errorf("exchange answer without Cache-Control: no-store")
		}
		return resp.StatusCode, eb.Error.Code, nil
	}
	var res admin.ExchangeResult
	if err := json.Unmarshal(data, &res); err != nil {
		e.t.Fatal(err)
	}
	for k := range resp.Header {
		if strings.EqualFold(k, "Set-Cookie") || strings.HasPrefix(strings.ToLower(k), "access-control-") {
			e.t.Errorf("exchange answer sets %s", k)
		}
	}
	return resp.StatusCode, "", &res
}

// meWith calls GET /me with a token.
func (e *env) meWith(tok string) (int, *admin.MeView) {
	e.t.Helper()
	status, _, data := e.apiAs(tok, http.MethodGet, "/me", nil)
	var me admin.MeView
	if status == http.StatusOK {
		if err := json.Unmarshal(data, &me); err != nil {
			e.t.Fatal(err)
		}
	}
	return status, &me
}

// TestSignInExchange walks the one-time link: a good code becomes an
// admin-ui session for the person who asked; a wrong, used or expired code
// gets the same 401 invalid_code; failed exchanges are limited per core;
// only the core's own token gets a code; and no code reaches a log, the
// database or an answer other than the one that issued it.
func TestSignInExchange(t *testing.T) {
	w := newWorld(t)
	e := w.e
	coreAuth := "Bearer " + e.core.Token()
	var clock time.Time
	now := func() time.Time { return clock }
	clock = time.Now()
	e.core.SetClock(now)

	// Who may ask for a code: the core's own token only.
	if status, _ := e.signInCode("", nil); status != http.StatusUnauthorized {
		t.Errorf("no token: %d", status)
	}
	if status, _ := e.signInCode("Bearer "+e.sessionToken(alex), nil); status != http.StatusUnauthorized {
		t.Errorf("a session token got a code: %d", status)
	}
	sc := e.newScope(e.sessionToken(alex), e.tenant, scopeBody([]string{"fake echo"}, nil))
	if status, _ := e.signInCode("Bearer "+sc.Token, nil); status != http.StatusUnauthorized {
		t.Errorf("a scope token got a code: %d", status)
	}
	stranger := &LocalUser{ExternalID: "uid-unknown", DisplayName: "nobody"}
	if status, _ := e.signInCode(coreAuth, stranger); status != http.StatusForbidden {
		t.Errorf("an unknown person got a code: %d", status)
	}

	// A good code, once.
	status, code := e.signInCode(coreAuth, casey)
	if status != http.StatusOK {
		t.Fatalf("code for casey: %d", status)
	}
	issued := []string{code}
	status, ecode, res := e.exchange(code, nil)
	if status != http.StatusOK || res == nil || token.Kind(res.Token) != token.KindSession {
		t.Fatalf("good code: %d %s", status, ecode)
	}
	if d := res.ExpiresAt.Sub(clock); d != SessionTTL {
		t.Errorf("session lives %s", d)
	}
	st, me := e.meWith(res.Token)
	if st != http.StatusOK || me.Person.ID != w.caseyP.ID || me.Session == nil || me.Session.ClientKind != storage.ClientAdminUI || me.Session.ProfileID != nil {
		t.Errorf("GET /me with the exchanged token: %d %+v", st, me.Session)
	}
	if status, ecode, _ := e.exchange(code, nil); status != http.StatusUnauthorized || ecode != "invalid_code" {
		t.Errorf("reused code: %d %s", status, ecode)
	}

	// Expired: one second past the minute.
	_, old := e.signInCode(coreAuth, nil)
	issued = append(issued, old)
	clock = clock.Add(SignInCodeTTL + time.Second)
	if status, ecode, _ := e.exchange(old, nil); status != http.StatusUnauthorized || ecode != "invalid_code" {
		t.Errorf("expired code: %d %s", status, ecode)
	}
	// Exactly at the minute it is already gone.
	_, edge := e.signInCode(coreAuth, nil)
	issued = append(issued, edge)
	clock = clock.Add(SignInCodeTTL)
	if status, _, _ := e.exchange(edge, nil); status != http.StatusUnauthorized {
		t.Errorf("code at its expiry: %d", status)
	}

	// The body: strict, and a code with a token is refused unread.
	_, good := e.signInCode(coreAuth, nil)
	issued = append(issued, good)
	if status, ecode, _ := e.exchange(good, func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+e.sessionToken(alex)) }); status != http.StatusBadRequest || ecode != "token_not_accepted" {
		t.Errorf("exchange with a session token: %d %s", status, ecode)
	}
	resp, _ := e.request(http.MethodPost, exchangePath, `{"code":"`+good+`","extra":1}`, func(r *http.Request) { r.Header.Del("Authorization") })
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("unknown field: %d", resp.StatusCode)
	}
	resp, _ = e.request(http.MethodPost, exchangePath, `code=`+good, func(r *http.Request) {
		r.Header.Del("Authorization")
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	})
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("form body: %d", resp.StatusCode)
	}
	resp, _ = e.request(http.MethodGet, exchangePath, "", func(r *http.Request) { r.Header.Del("Authorization") })
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("GET of the exchange without a token: %d, want 401 (only POST is public)", resp.StatusCode)
	}
	// Still good after those refusals: they never reached the code.
	if status, _, _ := e.exchange(good, nil); status != http.StatusOK {
		t.Errorf("the code after refused requests: %d", status)
	}

	// Wrong codes: every shape gets the same answer, until the limit.
	clock = clock.Add(2 * SignInFailureWindow) // a fresh window
	_, fresh := e.signInCode(coreAuth, nil)    // issued before the failures
	issued = append(issued, fresh)
	first := clock
	wrong := []string{"", "x", strings.Repeat("0", 64), token.PrefixCode + strings.Repeat("0", 64),
		token.PrefixCode + strings.Repeat("A", 64), good, "tg_sess_" + strings.Repeat("1", 64), token.PrefixCode + strings.Repeat("0", 63)}
	for i := 0; i < SignInFailureLimit; i++ {
		c := wrong[i%len(wrong)]
		if status, ecode, _ := e.exchange(c, nil); status != http.StatusUnauthorized || ecode != "invalid_code" {
			t.Errorf("wrong code %d (%q): %d %s", i, c, status, ecode)
		}
		clock = clock.Add(time.Second)
	}
	// Blocked: a good code is refused unread, and tg ui is told why
	// instead of getting a code.
	if status, ecode, _ := e.exchange(fresh, nil); status != http.StatusTooManyRequests || ecode != "too_many_attempts" {
		t.Errorf("a good code after %d failures: %d %s, want 429", SignInFailureLimit, status, ecode)
	}
	resp, data := e.request(http.MethodPost, wire.PathSignInCode, "{}", func(r *http.Request) { r.Header.Set("Authorization", coreAuth) })
	if resp.StatusCode != http.StatusTooManyRequests || !strings.Contains(string(data), "stays blocked while such failures continue") {
		t.Errorf("a code while blocked: %d %s", resp.StatusCode, data)
	}
	// The window slides: failures that keep coming keep sign-in blocked.
	// Just after the first failure leaves the window there is room for
	// one; one more failure blocks it again.
	clock = first.Add(SignInFailureWindow + 500*time.Millisecond)
	if status, ecode, _ := e.exchange(wrong[3], nil); status != http.StatusUnauthorized || ecode != "invalid_code" {
		t.Errorf("a failure with room in the window: %d %s", status, ecode)
	}
	if status, _ := e.signInCode(coreAuth, nil); status != http.StatusTooManyRequests {
		t.Errorf("still failing, sign-in should stay blocked: %d", status)
	}
	// Once the failures stop, the window empties and sign-in works.
	clock = clock.Add(SignInFailureWindow + time.Second)
	_, fresh2 := e.signInCode(coreAuth, nil)
	issued = append(issued, fresh2)
	if status, _, _ := e.exchange(fresh2, nil); status != http.StatusOK {
		t.Errorf("after the window: %d", status)
	}

	// A person who left every tenant after the code was issued gets no
	// session.
	_, forCasey := e.signInCode(coreAuth, casey)
	issued = append(issued, forCasey)
	e.write(func(tx storage.Tx) error {
		ms, err := tx.Platform().MembershipsOf(w.caseyP.ID)
		for _, m := range ms {
			if err := tx.Tenant(m.TenantID).EndMembership(w.caseyP.ID, time.Now()); err != nil {
				return err
			}
		}
		return err
	})
	if status, ecode, _ := e.exchange(forCasey, nil); status != http.StatusUnauthorized || ecode != "invalid_code" {
		t.Errorf("a person in no tenant: %d %s", status, ecode)
	}

	// No code anywhere but the answer that issued it.
	raw, _ := os.ReadFile(filepath.Join(e.dir, state.DBFile))
	wal, _ := os.ReadFile(filepath.Join(e.dir, state.DBFile+"-wal"))
	for _, c := range issued {
		if c == "" {
			continue
		}
		if strings.Contains(e.logs.String(), c) || strings.Contains(string(raw)+string(wal), c) {
			t.Errorf("a sign-in code was logged or stored")
		}
		if strings.Contains(string(raw)+string(wal), token.Hash(c)) {
			t.Errorf("a sign-in code's hash was stored")
		}
	}
}

// TestOnlyTheExchangeIsUnauthenticated sends every admin route with no
// Authorization header: each is refused 401 before its handler runs, except
// POST /auth/exchange, whose code is its credential.
func TestOnlyTheExchangeIsUnauthenticated(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	open := 0
	for _, rt := range e.core.admin.Routes() {
		path := strings.NewReplacer("{tenant_id}", e.tenant, "{execution_id}", "x", "{connection_id}", "x", "{person_id}", "x",
			"{pack_id}", "fake", "{command_path}", "echo", "{command_id}", "x", "{number}", "1", "{rule_id}", "x", "{entry_id}", "x",
			"{profile_id}", "x", "{scope_id}", "x", "{session_id}", "x").Replace(rt.Pattern)
		body := ""
		if rt.Method != http.MethodGet {
			body = `{"code":"x"}`
		}
		resp, data := e.request(rt.Method, admin.Base+path, body, func(r *http.Request) { r.Header.Del("Authorization") })
		key := rt.Method + " " + rt.Pattern
		if key == "POST /auth/exchange" {
			open++
			if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(data), "invalid_code") {
				t.Errorf("%s: %d %s", key, resp.StatusCode, data)
			}
			continue
		}
		if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(data), wire.CodeUnauthenticated) {
			t.Errorf("%s without a token: %d %s", key, resp.StatusCode, data)
		}
	}
	if open != 1 {
		t.Errorf("the exchange was found %d times", open)
	}
	// The core's own token does not open the admin API either, the
	// exchange included.
	resp, _ := e.request(http.MethodGet, admin.Base+"/me", "", func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+e.core.Token()) })
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("core token on the admin API: %d", resp.StatusCode)
	}
}

// TestOriginRules checks the guard's same-origin exception: the core's own
// origin, exactly, on the admin API and the UI's files; every other origin,
// and any Origin on the agent endpoints and health, refused.
func TestOriginRules(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	port := strconv.Itoa(e.core.Port())
	own := []string{"http://127.0.0.1:" + port, "http://localhost:" + port}
	hostile := []string{
		"http://127.0.0.1:1",                 // another port
		"http://127.0.0.1:" + port + "0",     // a longer port
		"https://127.0.0.1:" + port,          // another scheme
		"ws://127.0.0.1:" + port,             // another scheme
		"http://127.0.0.1.evil.test:" + port, // a longer host
		"http://evil.test:" + port,           // another host
		"http://127.0.0.1",                   // no port
		"http://[::1]:" + port,               // a loopback the guard does not name
		"HTTP://127.0.0.1:" + port,           // mixed case
		"http://LocalHost:" + port,           // mixed case
		"http://127.0.0.1:" + port + "/",     // a trailing slash
		"http://127.0.0.1:" + port + "/x",    // a path
		"http://user@127.0.0.1:" + port,      // a user
		"null", "", "*",
	}
	ui := []string{"/", "/index.html", "/some/route"}
	for _, o := range own {
		if resp, data := e.request(http.MethodGet, admin.Base+"/me", "", func(r *http.Request) { r.Header.Set("Origin", o) }); resp.StatusCode != 200 {
			t.Errorf("own origin %s on the admin API: %d %s", o, resp.StatusCode, data)
		}
		for _, p := range ui {
			if resp, _ := e.request(http.MethodGet, p, "", func(r *http.Request) { r.Header.Del("Authorization"); r.Header.Set("Origin", o) }); resp.StatusCode != 200 {
				t.Errorf("own origin %s on %s: %d", o, p, resp.StatusCode)
			}
		}
		// The agent endpoints and health refuse every Origin.
		for _, p := range []string{wire.PathExec, wire.PathHelp, wire.PathSession, wire.PathSignInCode, wire.PathHealth} {
			method := http.MethodPost
			if p == wire.PathHealth {
				method = http.MethodGet
			}
			if resp, _ := e.request(method, p, `{"args":["fake","echo","-R","a/b"]}`, func(r *http.Request) { r.Header.Set("Origin", o) }); resp.StatusCode != http.StatusForbidden {
				t.Errorf("own origin %s on %s: %d", o, p, resp.StatusCode)
			}
		}
	}
	for _, o := range hostile {
		for _, p := range append([]string{admin.Base + "/me", exchangePath}, ui...) {
			method := http.MethodGet
			if p == exchangePath {
				method = http.MethodPost
			}
			resp, data := e.request(method, p, `{"code":"x"}`, func(r *http.Request) {
				if !strings.HasPrefix(p, admin.Base+"/me") {
					r.Header.Del("Authorization")
				}
				r.Header["Origin"] = []string{o}
			})
			if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(data), "origin") {
				t.Errorf("origin %q on %s: %d", o, p, resp.StatusCode)
			}
		}
	}
	// Two Origin headers, even both the core's own, are refused.
	resp, _ := e.request(http.MethodGet, admin.Base+"/me", "", func(r *http.Request) { r.Header["Origin"] = []string{own[0], own[0]} })
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("two Origin headers: %d", resp.StatusCode)
	}
	// The Host check still applies with the core's own origin.
	resp, _ = e.request(http.MethodGet, admin.Base+"/me", "", func(r *http.Request) {
		r.Header.Set("Origin", own[0])
		r.Host = "evil.test:" + port
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("own origin with a foreign Host: %d", resp.StatusCode)
	}
}
