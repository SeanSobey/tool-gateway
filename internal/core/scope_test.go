package core

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/redact"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/token"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Tests of session tokens, subagent scopes, limits and argument
// constraints.

// fakeClock is a clock a test moves by hand, safe for the core's
// goroutines.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (f *fakeClock) now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.t
}

func (f *fakeClock) add(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.t = f.t.Add(d)
}

func (e *env) clock() *fakeClock {
	fc := &fakeClock{t: time.Now().UTC().Truncate(time.Second)}
	e.core.SetClock(fc.now)
	return fc
}

func bearer(tok string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+tok) }
}

// as sends an agent request with a given token.
func (e *env) as(tok, path string, req wire.ExecRequest) (int, *wire.ExecResponse) {
	e.t.Helper()
	body, _ := json.Marshal(req)
	resp, data := e.request(http.MethodPost, path, string(body), bearer(tok))
	out := &wire.ExecResponse{}
	if resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal(data, out); err != nil {
			e.t.Fatal(err)
		}
	}
	return resp.StatusCode, out
}

// execAs runs a command with a token and fails unless the core answered.
func (e *env) execAs(tok string, args ...string) *wire.ExecResponse {
	e.t.Helper()
	status, r := e.as(tok, wire.PathExec, wire.ExecRequest{Args: args})
	if status != http.StatusOK {
		e.t.Fatalf("%q: status %d", args, status)
	}
	return r
}

// apiAs sends an admin request with a given token.
func (e *env) apiAs(tok, method, path string, body any) (int, string, []byte) {
	e.t.Helper()
	text := ""
	if body != nil {
		data, _ := json.Marshal(body)
		text = string(data)
	}
	resp, data := e.request(method, admin.Base+path, text, func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+tok)
		if body == nil {
			r.Header.Del("Content-Type")
		}
	})
	var eb struct {
		Error struct{ Code string } `json:"error"`
	}
	_ = json.Unmarshal(data, &eb)
	return resp.StatusCode, eb.Error.Code, data
}

// scopeBody is a request body for a new scope.
func scopeBody(commands []string, targets []string, extra ...any) map[string]any {
	b := map[string]any{}
	var cs []map[string]string
	for _, c := range commands {
		word, pat, _ := strings.Cut(c, " ")
		cs = append(cs, map[string]string{"pack": word, "command_pattern": pat})
	}
	b["commands"] = cs
	var ts []map[string]string
	for _, t := range targets {
		f := strings.Fields(t)
		ts = append(ts, map[string]string{"pack": f[0], "target_kind": f[1], "pattern": f[2]})
	}
	if len(ts) > 0 {
		b["targets"] = ts
	}
	for i := 0; i+1 < len(extra); i += 2 {
		b[extra[i].(string)] = extra[i+1]
	}
	return b
}

// newScope creates a scope with a parent token and fails unless it was
// created.
func (e *env) newScope(parent, tenant string, body map[string]any) admin.ScopeCreated {
	e.t.Helper()
	status, code, data := e.apiAs(parent, "POST", "/tenants/"+tenant+"/scopes", body)
	if status != http.StatusCreated {
		e.t.Fatalf("creating a scope: %d %s: %s", status, code, scrub(data))
	}
	var out admin.ScopeCreated
	if err := json.Unmarshal(data, &out); err != nil || out.Token == "" || out.Scope == nil {
		e.t.Fatalf("scope answer %s: %v", scrub(data), err)
	}
	return out
}

// refuseScope checks that creating a scope is refused with a status and code.
func (e *env) refuseScope(parent, tenant string, status int, code string, body map[string]any) {
	e.t.Helper()
	got, gotCode, data := e.apiAs(parent, "POST", "/tenants/"+tenant+"/scopes", body)
	if got != status || gotCode != code {
		e.t.Errorf("scope %v: %d %s, want %d %s: %s", body, got, gotCode, status, code, scrub(data))
	}
}

func (e *env) scopeRow(tenant, id string) *storage.Scope {
	e.t.Helper()
	var s *storage.Scope
	err := e.core.DB().Read(context.Background(), func(tx storage.Tx) (err error) {
		s, err = tx.Tenant(tenant).GetScope(id)
		return err
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return s
}

// TestScopeCannotExceedItsParent checks every part of a new scope against
// its parent, for a scope created from a session and a child created from a
// scope: commands, targets, environment, expiry and budget.
func TestScopeCannotExceedItsParent(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	fc := e.clock()
	tp := "/tenants/" + e.tenant
	// The tenant turns sleep off and denies spawn.
	e.apiOK(alex, 200, "PUT", tp+"/command-settings/fake/sleep", map[string]any{"enabled": false, "reason": reason("sleep is off")})
	e.apiOK(alex, 201, "POST", tp+"/policy/rules", ruleBody("deny", "fake", "spawn"))
	sess := e.sessionToken(alex)

	// From the session. The tenant allows echo, show, flood (and others) on
	// a/b, g/* and the group g.
	e.newScope(sess, e.tenant, scopeBody([]string{"fake echo", "fake show"}, []string{"fake repository g/*", "fake repository a/b", "fake group g"}))
	for _, c := range []struct {
		name   string
		status int
		code   string
		body   map[string]any
	}{
		{"a write", 403, "wider_than_parent", scopeBody([]string{"fake push"}, nil)},
		{"every command, which includes a write", 403, "wider_than_parent", scopeBody([]string{"fake *"}, nil)},
		{"a command the tenant switched off", 403, "wider_than_parent", scopeBody([]string{"fake sleep"}, nil)},
		{"a command the tenant denies", 403, "wider_than_parent", scopeBody([]string{"fake spawn"}, nil)},
		{"a pattern that covers nothing", 422, "no_command", scopeBody([]string{"fake nope"}, nil)},
		{"an unknown pack", 422, "unknown_pack", scopeBody([]string{"faek echo"}, nil)},
		{"a target outside the whitelist", 403, "wider_than_parent", scopeBody([]string{"fake echo"}, []string{"fake repository x/*"})},
		{"a pattern wider than an exact entry", 403, "wider_than_parent", scopeBody([]string{"fake echo"}, []string{"fake repository a/*"})},
		{"a look-alike prefix", 403, "wider_than_parent", scopeBody([]string{"fake echo"}, []string{"fake repository g-evil/*"})},
		{"another group", 403, "wider_than_parent", scopeBody([]string{"fake echo"}, []string{"fake group h"})},
		{"a target pattern that is not one", 422, "invalid_pattern", scopeBody([]string{"fake echo"}, []string{"fake repository g/../x"})},
		{"an unknown environment", 422, "unknown_environment", scopeBody([]string{"fake echo"}, nil, "environment", "nowhere")},
		{"a longer life than the session", 403, "wider_than_parent", scopeBody([]string{"fake echo"}, nil, "ttl_seconds", int64((SessionTTL+time.Minute)/time.Second))},
		{"no budget", 422, "invalid_max_calls", scopeBody([]string{"fake echo"}, nil, "max_calls", 0)},
		{"no commands", 422, "missing_field", scopeBody(nil, nil)},
	} {
		got, code, data := e.apiAs(sess, "POST", tp+"/scopes", c.body)
		if got != c.status || code != c.code {
			t.Errorf("%s: %d %s, want %d %s: %s", c.name, got, code, c.status, c.code, scrub(data))
		}
	}

	// A parent scope: echo and show, under g/*, in uat, for 30 minutes,
	// with 10 calls.
	parent := e.newScope(sess, e.tenant, scopeBody([]string{"fake echo", "fake show"}, []string{"fake repository g/*"},
		"environment", "uat", "ttl_seconds", 1800, "max_calls", 10))
	for i := 0; i < 3; i++ {
		if r := e.execAs(parent.Token, "fake", "echo", "-R", "g/p"); r.ExitCode != 0 {
			t.Fatalf("parent run %d: %+v", i, r)
		}
	}
	pt := parent.Token
	// Narrower in every part: accepted.
	child := e.newScope(pt, e.tenant, scopeBody([]string{"fake echo"}, []string{"fake repository g/sub/*"}, "ttl_seconds", 600, "max_calls", 7))
	if child.Scope.ParentScopeID == nil || *child.Scope.ParentScopeID != parent.Scope.ID || child.Scope.EnvironmentID == nil ||
		*child.Scope.EnvironmentID != *parent.Scope.EnvironmentID || child.Scope.SessionID != parent.Scope.SessionID {
		t.Errorf("child %+v", child.Scope)
	}
	// Wider than the parent scope, though the session allows it.
	e.refuseScope(pt, e.tenant, 403, "wider_than_parent", scopeBody([]string{"fake flood"}, nil))
	e.refuseScope(pt, e.tenant, 403, "wider_than_parent", scopeBody([]string{"fake echo"}, []string{"fake repository a/b"}))
	e.refuseScope(pt, e.tenant, 403, "wider_than_parent", scopeBody([]string{"fake echo"}, []string{"fake repository g2/*"}))
	e.refuseScope(pt, e.tenant, 403, "wider_than_parent", scopeBody([]string{"fake echo"}, nil, "environment", "dev"))
	e.refuseScope(pt, e.tenant, 403, "wider_than_parent", scopeBody([]string{"fake echo"}, nil, "ttl_seconds", 1801))
	e.refuseScope(pt, e.tenant, 403, "wider_than_parent", scopeBody([]string{"fake echo"}, nil, "max_calls", 8))
	// Defaults are cut to what the parent has left.
	def := e.newScope(pt, e.tenant, scopeBody([]string{"fake show"}, nil))
	if def.Scope.MaxCalls != 7 || !def.Scope.ExpiresAt.Equal(parent.Scope.ExpiresAt) {
		t.Errorf("defaults under the parent: %d calls, expires %v (parent %v)", def.Scope.MaxCalls, def.Scope.ExpiresAt, parent.Scope.ExpiresAt)
	}
	// A grandchild is held to its parent and grandparent alike.
	e.refuseScope(child.Token, e.tenant, 403, "wider_than_parent", scopeBody([]string{"fake show"}, nil))
	e.refuseScope(child.Token, e.tenant, 403, "wider_than_parent", scopeBody([]string{"fake echo"}, []string{"fake repository g/*"}))
	e.newScope(child.Token, e.tenant, scopeBody([]string{"fake echo"}, []string{"fake repository g/sub/x"}, "max_calls", 7))
	// A child scope does not draw from its parent's budget.
	if s := e.scopeRow(e.tenant, parent.Scope.ID); s.CallsUsed != 3 {
		t.Errorf("the parent's budget moved to %d", s.CallsUsed)
	}
	// A parent with no calls left can give none.
	spent := e.newScope(sess, e.tenant, scopeBody([]string{"fake echo"}, nil, "max_calls", 1))
	e.execAs(spent.Token, "fake", "echo", "-R", "a/b")
	e.refuseScope(spent.Token, e.tenant, 403, "wider_than_parent", scopeBody([]string{"fake echo"}, nil))

	// The session's expiry caps a default: half an hour before the
	// session ends, a new scope lives half an hour.
	fc.add(SessionTTL - 30*time.Minute)
	late := e.newScope(sess, e.tenant, scopeBody([]string{"fake echo"}, nil))
	if d := late.Scope.ExpiresAt.Sub(fc.now()); d != 30*time.Minute {
		t.Errorf("a default scope near the session's end lives %v", d)
	}
	e.refuseScope(sess, e.tenant, 403, "wider_than_parent", scopeBody([]string{"fake echo"}, nil, "ttl_seconds", 1801))

	// Another tenant's path: refused, whoever the caller.
	team := e.addTenant("team-s", map[string]string{e.core.LocalPerson().ID: storage.RoleAdmin})
	e.refuseScope(sess, team, 409, "scope_tenant", scopeBody([]string{"fake echo"}, nil))
}

// TestScopeEnvironmentFromTheSessionsPolicy checks that a scope's
// environment must be one the session's policy allows its commands in.
func TestScopeEnvironmentFromTheSessionsPolicy(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, envOptions{noConnection: true}, fakebackend.PackOptions{HasEnvironments: true}, fakebackend.AllowAll)
	tp := "/tenants/" + e.tenant
	e.apiOK(alex, 201, "POST", tp+"/policy/rules", ruleBody("deny", "fake", "echo", "environment_id", "prod"))
	uat := e.envID(e.tenant, "uat")
	e.addEnvConnection(e.tenant, "uat.example.test", uat)
	sess := e.sessionToken(alex)
	e.refuseScope(sess, e.tenant, 403, "wider_than_parent", scopeBody([]string{"fake echo"}, nil, "environment", "prod"))
	sc := e.newScope(sess, e.tenant, scopeBody([]string{"fake echo"}, nil, "environment", "uat"))
	// The scope's environment chooses the connection when the request
	// names none, and no other environment can be used under it.
	if r := e.execAs(sc.Token, "fake", "echo", "-R", "a/b"); r.ExitCode != 0 || echoHost(r) != "uat.example.test" {
		t.Errorf("under the scope's environment: %+v", r)
	}
	status, r := e.as(sc.Token, wire.PathExec, wire.ExecRequest{Args: []string{"fake", "echo", "-R", "a/b"}, Env: "dev"})
	if status != 200 || r.ExitCode == 0 {
		t.Errorf("another environment under the scope: %d %+v", status, r)
	}
}

// TestScopeExpiry checks that a scope stops working when it expires, for
// commands, help and the admin API, and that the attempt is logged.
func TestScopeExpiry(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	fc := e.clock()
	sc := e.newScope(e.sessionToken(alex), e.tenant, scopeBody([]string{"fake echo"}, nil, "ttl_seconds", 600))
	if r := e.execAs(sc.Token, "fake", "echo", "-R", "a/b"); r.ExitCode != 0 {
		t.Fatalf("before expiry: %+v", r)
	}
	if rec := e.lastRecord(); rec.ScopeID != sc.Scope.ID || rec.SessionID != sc.Scope.SessionID || rec.PersonID != sc.Scope.PersonID {
		t.Errorf("the record does not name person, session and scope: %+v", rec)
	}
	fc.add(10 * time.Minute)
	r := e.execAs(sc.Token, "fake", "echo", "-R", "a/b")
	rec := e.lastRecord()
	if r.ExitCode != wire.ExitDenied || !strings.Contains(messages(r), "expired") || rec.DecisionSource != execlog.SourceScope ||
		rec.ScopeID != sc.Scope.ID || rec.Status != execlog.StatusNotRun {
		t.Errorf("after expiry: %+v %+v", r, rec)
	}
	if _, h := e.as(sc.Token, wire.PathHelp, wire.ExecRequest{Args: []string{"fake"}}); h.ExitCode != wire.ExitDenied || len(h.Stdout) > 0 {
		t.Errorf("help after expiry: %+v", h)
	}
	if status, code, _ := e.apiAs(sc.Token, "GET", "/me", nil); status != 401 || code != "scope_unusable" {
		t.Errorf("GET /me after expiry: %d %s", status, code)
	}
	e.refuseScope(sc.Token, e.tenant, 401, "scope_unusable", scopeBody([]string{"fake echo"}, nil))
}

// TestScopeBudgetUnderConcurrentCalls fires many calls at once under a
// scope with a small budget: exactly the budget runs, no more.
func TestScopeBudgetUnderConcurrentCalls(t *testing.T) {
	e := newEnv(t, fakebackend.PackOptions{Concurrency: 64}, fakebackend.AllowAll)
	const budget, calls = 5, 30
	sc := e.newScope(e.sessionToken(alex), e.tenant, scopeBody([]string{"fake echo"}, nil, "max_calls", budget))
	var wg sync.WaitGroup
	codes := make([]int, calls)
	for i := 0; i < calls; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			body, _ := json.Marshal(wire.ExecRequest{Args: []string{"fake", "echo", "-R", "a/b"}})
			req, _ := http.NewRequest(http.MethodPost, e.base+wire.PathExec, strings.NewReader(string(body)))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+sc.Token)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				codes[i] = -1
				return
			}
			defer resp.Body.Close()
			var r wire.ExecResponse
			_ = json.NewDecoder(resp.Body).Decode(&r)
			codes[i] = r.ExitCode
		}()
	}
	wg.Wait()
	ran, limited := 0, 0
	for _, c := range codes {
		switch c {
		case 0:
			ran++
		case wire.ExitLimited:
			limited++
		default:
			t.Errorf("exit %d", c)
		}
	}
	if ran != budget || limited != calls-budget {
		t.Errorf("%d ran and %d were limited, want %d and %d", ran, limited, budget, calls-budget)
	}
	if s := e.scopeRow(e.tenant, sc.Scope.ID); s.CallsUsed != budget {
		t.Errorf("calls_used %d, want %d", s.CallsUsed, budget)
	}
	allowed := 0
	for _, rec := range e.records() {
		if rec.ScopeID != sc.Scope.ID {
			continue
		}
		switch {
		case rec.Decision == execlog.Allow && rec.Status == execlog.StatusOK:
			allowed++
		case rec.Decision == execlog.Limited && rec.DecisionSource == execlog.SourceScope && rec.Status == execlog.StatusNotRun:
		default:
			t.Errorf("record %+v", rec)
		}
	}
	if allowed != budget {
		t.Errorf("%d records ran, want %d", allowed, budget)
	}
}

// TestRevokingAScopeRevokesItsChildren revokes a scope with a child and a
// grandchild, and a session with a scope.
func TestRevokingAScopeRevokesItsChildren(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	sess := e.sessionToken(alex)
	parent := e.newScope(sess, e.tenant, scopeBody([]string{"fake echo", "fake show"}, nil))
	child := e.newScope(parent.Token, e.tenant, scopeBody([]string{"fake echo"}, nil))
	grand := e.newScope(child.Token, e.tenant, scopeBody([]string{"fake echo"}, nil))
	sibling := e.newScope(sess, e.tenant, scopeBody([]string{"fake echo"}, nil))
	for _, tok := range []string{parent.Token, child.Token, grand.Token} {
		if r := e.execAs(tok, "fake", "echo", "-R", "a/b"); r.ExitCode != 0 {
			t.Fatalf("before revoking: %+v", r)
		}
	}
	// A scope token cannot revoke anything, not even itself.
	if status, code, _ := e.apiAs(grand.Token, "POST", "/tenants/"+e.tenant+"/scopes/"+grand.Scope.ID+"/revoke", map[string]string{}); status != 403 || code != "scope_forbidden" {
		t.Errorf("a scope revoking itself: %d %s", status, code)
	}
	// Another member may not revoke alex's scope.
	bp, _ := e.addPerson(blair)
	e.write(func(tx storage.Tx) error {
		return tx.Tenant(e.tenant).AddMembership(&storage.Membership{PersonID: bp.ID, Role: storage.RoleMember, Since: time.Now()})
	})
	e.apiCode(blair, 404, "scope_not_found", "POST", "/tenants/"+e.tenant+"/scopes/"+parent.Scope.ID+"/revoke", map[string]string{})
	var out struct {
		Revoked []string `json:"revoked"`
	}
	_ = json.Unmarshal(e.apiOK(alex, 200, "POST", "/tenants/"+e.tenant+"/scopes/"+parent.Scope.ID+"/revoke", map[string]string{"reason": reason("the subagent is done")}), &out)
	if len(out.Revoked) != 3 {
		t.Errorf("revoked %v, want the scope, its child and its grandchild", out.Revoked)
	}
	for _, tok := range []string{parent.Token, child.Token, grand.Token} {
		r := e.execAs(tok, "fake", "echo", "-R", "a/b")
		if rec := e.lastRecord(); r.ExitCode != wire.ExitDenied || rec.DecisionSource != execlog.SourceScope || !strings.Contains(rec.DecisionReason, "revoked") {
			t.Errorf("after revoking: %+v %+v", r, rec)
		}
		if status, _, _ := e.apiAs(tok, "GET", "/me", nil); status != 401 {
			t.Errorf("GET /me with a revoked scope: %d", status)
		}
	}
	if r := e.execAs(sibling.Token, "fake", "echo", "-R", "a/b"); r.ExitCode != 0 {
		t.Errorf("a sibling was revoked too: %+v", r)
	}
	e.apiCode(alex, 409, "already_revoked", "POST", "/tenants/"+e.tenant+"/scopes/"+child.Scope.ID+"/revoke", map[string]string{})
	if n := auditActions(t, e)[storage.ActionScopeRevoke]; n != 1 {
		t.Errorf("%d scope.revoke events", n)
	}

	// Revoking a session revokes its scopes, and the session token stops
	// working at once.
	_, s2 := e.sessionFor(alex.ExternalID, "", "", "kiro")
	under := e.newScope(s2, e.tenant, scopeBody([]string{"fake echo"}, nil))
	var me admin.MeView
	_, _, data := e.apiAs(s2, "GET", "/me", nil)
	_ = json.Unmarshal(data, &me)
	if me.Session == nil {
		t.Fatalf("GET /me shows no session: %s", scrub(data))
	}
	e.apiOK(alex, 200, "POST", "/tenants/"+e.tenant+"/sessions/"+me.Session.ID+"/revoke", map[string]string{})
	if status, code, _ := e.apiAs(s2, "GET", "/me", nil); status != 401 || code != wire.CodeSessionRevoked {
		t.Errorf("a revoked session: %d %s", status, code)
	}
	if r := e.execAs(under.Token, "fake", "echo", "-R", "a/b"); r.ExitCode != wire.ExitDenied {
		t.Errorf("a scope of a revoked session: %+v", r)
	}
}

// TestScopeTokenOnAdminRoutes sends a scope token to every admin route: it
// may read GET /me, use the caller's own reads under /me (D58, which write
// nothing) and create a narrower scope, and nothing else, changing or
// reading. The routes come from the route table, so a new route is
// covered without editing this test.
func TestScopeTokenOnAdminRoutes(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	e := w.e
	sc := e.newScope(e.sessionToken(alex), e.tenant, scopeBody([]string{"fake echo"}, nil))
	before := auditActions(t, e)
	set := e.current(e.tenant)
	routes := e.core.admin.Routes()
	for _, rt := range routes {
		key := rt.Method + " " + rt.Pattern
		path := strings.NewReplacer("{tenant_id}", e.tenant, "{execution_id}", w.drewExec, "{connection_id}", w.teamConn.ID,
			"{person_id}", w.caseyP.ID, "{pack_id}", "fake", "{command_path}", "echo", "{command_id}", ids.New(), "{number}", "1",
			"{rule_id}", set.Rules[0].ID, "{entry_id}", firstEntry(set), "{profile_id}", ids.New(), "{scope_id}", sc.Scope.ID,
			"{session_id}", sc.Scope.SessionID).Replace(rt.Pattern)
		var body any
		if rt.Method != "GET" {
			body = map[string]any{"reason": "a scope token tries " + key}
		}
		if key == "POST /tenants/{tenant_id}/scopes" {
			body = scopeBody([]string{"fake echo"}, nil)
		}
		if key == "POST /me/simulate" {
			body = map[string]any{"args": []string{"fake", "echo", "-R", "a/b"}}
		}
		status, code, data := e.apiAs(sc.Token, rt.Method, path, body)
		switch key {
		case "GET /me":
			var me admin.MeView
			if status != 200 || json.Unmarshal(data, &me) != nil || me.Scope == nil || me.Scope.ID != sc.Scope.ID {
				t.Errorf("%s: %d %s", key, status, scrub(data))
			}
		case "POST /tenants/{tenant_id}/scopes":
			if status != 201 {
				t.Errorf("%s: %d %s", key, status, scrub(data))
			}
		case "GET /me/caller", "GET /me/catalog", "GET /me/catalog/{pack_id}/{command_path}", "POST /me/simulate",
			"GET /me/executions", "GET /me/policy", "GET /me/scopes":
			if status != 200 {
				t.Errorf("%s with a scope token: %d %s %s", key, status, code, scrub(data))
			}
		case "POST /auth/exchange":
			// The one route that takes no token refuses a request
			// that sends one, without reading it.
			if status != 400 || code != "token_not_accepted" {
				t.Errorf("%s with a scope token: %d %s, want 400 token_not_accepted", key, status, code)
			}
		default:
			if status != 403 || code != "scope_forbidden" {
				t.Errorf("%s with a scope token: %d %s, want 403 scope_forbidden", key, status, code)
			}
		}
	}
	after := auditActions(t, e)
	for action, n := range after {
		want := before[action]
		if action == storage.ActionScopeCreate {
			want++
		}
		if n != want {
			t.Errorf("%s events went from %d to %d", action, before[action], n)
		}
	}
	// The scope still runs its own command.
	if r := e.execAs(sc.Token, "fake", "echo", "-R", "a/b"); r.ExitCode != 0 {
		t.Errorf("the scope's own command: %+v", r)
	}
}

// TestTokensAreHashedAndOldOnesRefused checks that only hashes of session
// and scope tokens are stored, that no token reaches a log, a record, an
// audit event or a message, and that an expired, revoked or unknown token
// is refused.
func TestTokensAreHashedAndOldOnesRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	fc := e.clock()
	sess := e.sessionToken(alex)
	sc := e.newScope(sess, e.tenant, scopeBody([]string{"fake echo"}, nil))
	child := e.newScope(sc.Token, e.tenant, scopeBody([]string{"fake echo"}, nil))
	for _, tok := range []string{sess, sc.Token, child.Token} {
		e.execAs(tok, "fake", "echo", "-R", "a/b")
		e.execAs(tok, "fake", "echo", "-R", "x/y")
		e.execAs(tok, "fake", "nope")
	}
	e.apiAs(sc.Token, "GET", "/tenants", nil)
	e.apiOK(alex, 200, "POST", "/tenants/"+e.tenant+"/scopes/"+child.Scope.ID+"/revoke", map[string]string{})
	if token.Kind(sess) != token.KindSession || token.Kind(sc.Token) != token.KindScope {
		t.Fatalf("token shapes %q %q", sess[:8], sc.Token[:9])
	}
	// The rows hold the hash, never the token.
	e.write(func(tx storage.Tx) error {
		s, err := tx.Tenant(e.tenant).GetScope(sc.Scope.ID)
		if err != nil {
			return err
		}
		if s.TokenHash != token.Hash(sc.Token) || s.TokenHash == sc.Token {
			t.Errorf("scope token_hash %q", s.TokenHash)
		}
		kind, _, id, err := tx.Platform().FindToken(token.Hash(sess))
		if err != nil || kind != token.KindSession {
			t.Errorf("session by hash: %s %s %v", kind, id, err)
		}
		return nil
	})
	// Nowhere in the database file, the core log, the records or the audit
	// trail.
	raw, _ := os.ReadFile(filepath.Join(e.dir, state.DBFile))
	wal, _ := os.ReadFile(filepath.Join(e.dir, state.DBFile+"-wal"))
	var everything strings.Builder
	everything.Write(raw)
	everything.Write(wal)
	everything.WriteString(e.logs.String())
	for _, rec := range e.records() {
		data, _ := json.Marshal(rec)
		everything.Write(data)
	}
	for _, path := range []string{"/tenants/" + e.tenant + "/audit-events?limit=200", "/audit-events?limit=200"} {
		everything.Write(e.apiOK(alex, 200, "GET", path, nil))
	}
	all := everything.String()
	for _, tok := range []string{sess, sc.Token, child.Token} {
		if strings.Contains(all, tok) || strings.Contains(all, tok[len(tok)-64:]) {
			t.Errorf("a token appears in the database, the log, a record or an audit event")
		}
	}
	// A wrong token is refused without echoing it.
	for _, bad := range []string{badToken, "tg_scope_" + strings.Repeat("a", 64), sess + "x", strings.ToUpper(sess), "not-a-token"} {
		resp, data := e.request(http.MethodPost, wire.PathExec, `{"args":["fake","echo","-R","a/b"]}`, bearer(bad))
		if resp.StatusCode != 401 || strings.Contains(string(data), bad) {
			t.Errorf("token %.12s...: %d %s", bad, resp.StatusCode, scrub(data))
		}
	}
	// The core's own token only obtains a session.
	resp, _ := e.request(http.MethodPost, wire.PathExec, `{"args":["fake","echo","-R","a/b"]}`, bearer(e.core.Token()))
	if resp.StatusCode != 401 {
		t.Errorf("the core's token on exec: %d", resp.StatusCode)
	}
	if status, _, _ := e.apiAs(e.core.Token(), "GET", "/me", nil); status != 401 {
		t.Errorf("the core's token on the admin API: %d", status)
	}
	// A session token cannot get a session or stop the core.
	for _, p := range []string{wire.PathSession, wire.PathStop} {
		if resp, _ := e.request(http.MethodPost, p, `{}`, bearer(sess)); resp.StatusCode != 401 {
			t.Errorf("a session token on %s: %d", p, resp.StatusCode)
		}
	}
	// Expired: the session and every scope under it.
	fc.add(SessionTTL)
	if status, code, _ := e.apiAs(sess, "GET", "/me", nil); status != 401 || code != wire.CodeSessionExpired {
		t.Errorf("an expired session: %d %s", status, code)
	}
	resp, data := e.request(http.MethodPost, wire.PathExec, `{"args":["fake","echo","-R","a/b"]}`, bearer(sess))
	if resp.StatusCode != 401 || !strings.Contains(string(data), wire.CodeSessionExpired) {
		t.Errorf("exec with an expired session: %d %s", resp.StatusCode, scrub(data))
	}
	if r := e.execAs(sc.Token, "fake", "echo", "-R", "a/b"); r.ExitCode != wire.ExitDenied {
		t.Errorf("a scope of an expired session: %+v", r)
	}
}

// TestLimitsTakeTheStrictestValue writes limits in the platform's and the
// tenant's policies and checks that the strictest of them and the pack's
// applies, through the runner's limits and the concurrency limiter.
func TestLimitsTakeTheStrictestValue(t *testing.T) {
	e := newEnv(t, fakebackend.PackOptions{Concurrency: 8}, fakebackend.AllowAll, "queue_wait: 0s")
	tp := "/tenants/" + e.tenant
	lim := func(effect, layer, pattern string, limits map[string]any) {
		b := ruleBody(effect, "fake", pattern)
		b["limits"] = limits
		path := "/platform/policy/rules"
		if layer == "tenant" {
			path = tp + "/policy/rules"
		}
		e.apiOK(alex, 201, "POST", path, b)
	}
	lim("allow", "platform", "flood", map[string]any{"max_output_bytes": 3000, "timeout_seconds": 15})
	lim("allow", "tenant", "flood", map[string]any{"max_output_bytes": 1500, "timeout_seconds": 50})
	r := e.exec("fake", "flood", "-R", "a/b")
	rec := e.lastRecord()
	if r.ExitCode != wire.ExitLimited || !strings.Contains(messages(r), "output cut at 1500 bytes") || rec.Status != execlog.StatusOutputLimit || rec.ResultBytes > 1500 {
		t.Errorf("flood: %+v %+v", r.Messages, rec)
	}
	var eff struct {
		Timeout int `json:"timeout_seconds"`
		Output  int `json:"max_output_bytes"`
	}
	if json.Unmarshal(rec.EffectiveLimits, &eff) != nil || eff.Timeout != 15 || eff.Output != 1500 {
		t.Errorf("effective limits recorded: %s", rec.EffectiveLimits)
	}
	// A request under the pack's own limits records none.
	e.exec("fake", "echo", "-R", "a/b")
	if rec := e.lastRecord(); len(rec.EffectiveLimits) != 0 {
		t.Errorf("limits recorded for a request without any: %s", rec.EffectiveLimits)
	}
	// Concurrency: a tenant rule allows one sleep at a time, below the
	// pack's eight.
	lim("allow", "tenant", "sleep", map[string]any{"concurrency": 1})
	var wg sync.WaitGroup
	wg.Add(1)
	started := make(chan struct{})
	go func() {
		defer wg.Done()
		close(started)
		e.exec("fake", "sleep", "-R", "a/b", "--ms", "1500")
	}()
	<-started
	deadline := time.Now().Add(10 * time.Second)
	for e.core.inFlight.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	// Wait until the first sleep holds the rule's slot.
	for time.Now().Before(deadline) {
		e.core.limits.mu.Lock()
		n := len(e.core.limits.running)
		e.core.limits.mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	r = e.exec("fake", "sleep", "-R", "a/b", "--ms", "1")
	if rec := e.lastRecord(); r.ExitCode != wire.ExitLimited || rec.Decision != execlog.Limited || rec.DecisionSource != execlog.SourceLimit {
		t.Errorf("a second sleep under a concurrency limit of 1: %+v %+v", r, rec)
	}
	wg.Wait()
	if r := e.exec("fake", "sleep", "-R", "a/b", "--ms", "1"); r.ExitCode != 0 {
		t.Errorf("a sleep after the first finished: %+v", r)
	}
}

// TestRateLimit checks a rule's rate limit, by the core's clock, and that
// the simulator sees it without spending it.
func TestRateLimit(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	fc := e.clock()
	b := ruleBody("allow", "fake", "echo")
	b["limits"] = map[string]any{"rate": map[string]any{"calls": 2, "window_seconds": 60}}
	e.apiOK(alex, 201, "POST", "/tenants/"+e.tenant+"/policy/rules", b)
	for i := 0; i < 2; i++ {
		if sim := e.simulate(alex, e.tenant, admin.SimulateInput{Args: []string{"fake", "echo", "-R", "a/b"}}); !sim.WouldRun {
			t.Fatalf("simulator before the limit: %+v", sim)
		}
		if r := e.exec("fake", "echo", "-R", "a/b"); r.ExitCode != 0 {
			t.Fatalf("call %d: %+v", i, r)
		}
		fc.add(time.Second)
	}
	sim := e.simulate(alex, e.tenant, admin.SimulateInput{Args: []string{"fake", "echo", "-R", "a/b"}})
	r := e.exec("fake", "echo", "-R", "a/b")
	rec := e.lastRecord()
	if r.ExitCode != wire.ExitLimited || rec.Decision != execlog.Limited || rec.DecisionSource != execlog.SourceLimit || !strings.Contains(rec.DecisionReason, "rate limit of 2 calls in 60s") {
		t.Errorf("third call: %+v %+v", r, rec)
	}
	if sim.Decision != rec.Decision || sim.DecisionReason != rec.DecisionReason || sim.WouldRun {
		t.Errorf("simulator %+v, executor %+v", sim, rec)
	}
	// Show is not under the rule: not limited.
	if r := e.exec("fake", "show", "1", "-R", "a/b"); r.ExitCode != 0 {
		t.Errorf("another command: %+v", r)
	}
	fc.add(59 * time.Second)
	if r := e.exec("fake", "echo", "-R", "a/b"); r.ExitCode != 0 {
		t.Errorf("after the window: %+v", r)
	}
}

// constraintRule adds a tenant rule allowing a glab pattern with argument
// constraints.
func constraintRule(e *env, owner, pattern string, constraints map[string]any) {
	e.t.Helper()
	b := ruleBody("allow", "glab", pattern)
	b["argument_constraints"] = constraints
	path := "/platform/policy/rules"
	if owner != "" {
		path = "/tenants/" + owner + "/policy/rules"
	}
	e.apiOK(alex, 201, "POST", path, b)
}

func flags(m map[string]any) map[string]any { return map[string]any{"flags": m} }

// TestArgumentConstraints checks each kind of constraint against the real
// glab grammar, with hostile forms of input, and that the argument list
// the backend receives is the one that was checked.
func TestArgumentConstraints(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, envOptions{noConnection: true, glab: true}, fakebackend.PackOptions{}, "")
	setupGlab(t, e)
	constraintRule(e, e.tenant, "mr list", flags(map[string]any{
		// Each bounded flag says what happens when it is left out: here the
		// gateway fills it (D46(a)); TestAbsentRefuseAndFill covers refuse.
		"--per-page": map[string]any{"max": 20, "absent": map[string]any{"fill": 10}},
		"--page":     map[string]any{"min": 2, "absent": map[string]any{"fill": 2}},
		"--author":   map[string]any{"values": []string{"alice", "bob"}, "absent": map[string]any{"fill": "alice"}},
		"--label":    map[string]any{"values": []string{"bug", "p1"}, "absent": map[string]any{"fill": "bug"}},
		"--search":   map[string]any{"max_length": 5},
		"--output":   map[string]any{"fixed": "json"},
	}))
	// The platform allows at most 50 per page: the tenant's 20 is stricter.
	constraintRule(e, "", "mr list", flags(map[string]any{"--per-page": map[string]any{"max": 50, "absent": map[string]any{"fill": 10}}}))
	constraintRule(e, e.tenant, "mr view", map[string]any{
		"flags":     map[string]any{"--comments": map[string]any{"forbidden": true}},
		"arguments": map[string]any{"id_or_branch": map[string]any{"max_length": 10}},
	})
	ml := func(extra ...string) []string {
		return append([]string{"glab", "mr", "list", "--repo", "group/project"}, extra...)
	}
	mv := func(extra ...string) []string {
		return append([]string{"glab", "mr", "view", "--repo", "group/project"}, extra...)
	}
	cases := []struct {
		name     string
		args     []string
		hints    map[string]string
		decision string
	}{
		{"within every constraint", ml("--per-page", "20", "--author", "alice", "-l", "bug", "-l", "p1", "--search", "abcde", "--page", "2"), nil, "allow"},
		{"a leading zero is the same number", ml("--per-page", "020"), nil, "allow"},
		{"above max, --flag=value", ml("--per-page=21"), nil, "deny"},
		{"above max, short flag", ml("-P", "50"), nil, "deny"},
		{"within the platform's but not the tenant's", ml("--per-page", "30"), nil, "deny"},
		{"below min", ml("--page", "1"), nil, "deny"},
		{"not in values", ml("--author", "mallory"), nil, "deny"},
		{"values are case-exact", ml("--author", "Alice"), nil, "deny"},
		{"a full-width look-alike", ml("--author", "ａlice"), nil, "deny"},
		// D151: an invisible format character is refused by the grammar,
		// before any constraint is read.
		{"a zero-width space", ml("--author", "alice\u200b"), nil, "refused"},
		{"a combining accent", ml("--author", "alice\u0301"), nil, "deny"},
		{"a repeatable flag with one bad value", ml("-l", "bug", "-l", "evil"), nil, "deny"},
		{"a repeatable flag in = form", ml("--label=bug", "--label=evil"), nil, "deny"},
		{"a constrained flag given twice", ml("--author", "alice", "--author", "bob"), nil, "refused"},
		{"max_length counts characters", ml("--search", "ééééé"), nil, "allow"},
		{"one character too long", ml("--search", "éééééé"), nil, "deny"},
		{"a fixed flag the caller sets to another value", ml("--output", "text"), nil, "deny"},
		{"a fixed flag the caller sets to the same value", ml("--output", "json"), nil, "deny"},
		{"a fixed flag by short name", ml("-F", "json"), nil, "deny"},
		{"a fixed flag in = form", ml("--output=json"), nil, "deny"},
		{"a forbidden flag", mv("12", "--comments"), nil, "deny"},
		{"a forbidden flag by short name", mv("12", "-c"), nil, "deny"},
		{"a forbidden flag set to false", mv("12", "--comments=false"), nil, "deny"},
		{"an argument within max_length", mv("12"), nil, "allow"},
		{"an argument too long", mv("feature/very-long-branch"), nil, "deny"},
		{"an argument from a hint, too long", mv(), map[string]string{"git_branch": "feature/very-long-branch"}, "deny"},
		{"an argument from a hint, within", mv(), map[string]string{"git_branch": "main"}, "allow"},
		{"another command is not constrained", []string{"glab", "ci", "status", "--repo", "group/project", "--branch", "main"}, nil, "allow"},
	}
	for _, c := range cases {
		sim := e.simulate(alex, e.tenant, admin.SimulateInput{Args: c.args, Hints: c.hints})
		r := e.callAs(nil, wire.PathExec, wire.ExecRequest{Args: c.args, Hints: c.hints})
		rec := e.lastRecord()
		if rec.Decision != c.decision || sim.Decision != rec.Decision || sim.DecisionReason != rec.DecisionReason {
			t.Errorf("%s: executor %s (%s), simulator %s, want %s", c.name, rec.Decision, rec.DecisionReason, sim.Decision, c.decision)
			continue
		}
		if c.decision == "deny" && (rec.DecisionSource != execlog.SourcePolicy || !strings.HasPrefix(rec.DecisionReason, "argument_constraint:") || rec.RuleID == "" ||
			r.ExitCode != wire.ExitDenied || rec.Status != execlog.StatusNotRun) {
			t.Errorf("%s: %+v", c.name, rec)
		}
		for _, v := range c.args {
			if c.decision == "deny" && len(v) > 3 && strings.Contains(rec.DecisionReason, v) && !strings.HasPrefix(v, "-") && v != "glab" {
				t.Errorf("%s: the reason quotes the caller's value %q", c.name, v)
			}
		}
	}
	// The fixed value reaches the backend, in the rebuilt list, and the
	// record holds what ran.
	r := e.callAs(nil, wire.PathExec, wire.ExecRequest{Args: ml("--per-page", "5")})
	var echo fakebackend.Echo
	if err := json.Unmarshal(r.Stdout, &echo); err != nil || r.ExitCode != 0 {
		t.Fatalf("run: %+v %v", r, err)
	}
	want := "mr list --repo group/project --output json --page 2 --per-page 5 --author alice --label bug"
	if got := strings.Join(echo.Args, " "); got != want {
		t.Errorf("backend args %q, want %q", got, want)
	}
	if got := strings.Join(e.lastRecord().Arguments, " "); got != want {
		t.Errorf("recorded args %q, want %q", got, want)
	}
	// Two rules that fix a flag to different values deny.
	constraintRule(e, "", "mr list", flags(map[string]any{"--output": map[string]any{"fixed": "text"}}))
	if r := e.callAs(nil, wire.PathExec, wire.ExecRequest{Args: ml()}); r.ExitCode != wire.ExitDenied || !strings.Contains(messages(r), "different values") {
		t.Errorf("conflicting fixed values: %+v", r)
	}
}

// TestConstraintsAndLimitsAreValidatedWhenWritten writes bad constraints
// and limits; each is refused whole and makes no version.
func TestConstraintsAndLimitsAreValidatedWhenWritten(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, envOptions{noConnection: true, glab: true}, fakebackend.PackOptions{}, "")
	setupGlab(t, e)
	tp := "/tenants/" + e.tenant + "/policy/rules"
	before := e.current(e.tenant).Version.Number
	f := func(name string, c map[string]any) map[string]any { return flags(map[string]any{name: c}) }
	bad := []struct {
		name    string
		pattern string
		c       any
	}{
		{"an unknown flag", "mr list", f("--nope", map[string]any{"max": 1})},
		{"a short flag name", "mr list", f("-P", map[string]any{"max": 1})},
		{"the target flag", "mr list", f("--repo", map[string]any{"values": []string{"group/project"}})},
		{"a flag the grammar forbids", "mr view", f("--web", map[string]any{"forbidden": true})},
		{"max on a string", "mr list", f("--author", map[string]any{"max": 3})},
		{"max_length on an int", "mr list", f("--per-page", map[string]any{"max_length": 3})},
		{"values on a bool", "mr view", f("--comments", map[string]any{"values": []string{"true"}})},
		{"a value outside the enum", "mr list", f("--order", map[string]any{"values": []string{"nonsense"}})},
		{"a value that is not a number", "mr list", f("--per-page", map[string]any{"values": []string{"abc"}})},
		{"a value above the grammar's max", "mr list", f("--per-page", map[string]any{"values": []int{500}})},
		{"min above max", "mr list", f("--per-page", map[string]any{"min": 5, "max": 2})},
		{"a fraction", "mr list", f("--per-page", map[string]any{"max": 1.5})},
		{"a fixed value the grammar refuses", "mr list", f("--output", map[string]any{"fixed": "xml"})},
		{"fixed with values", "mr list", f("--output", map[string]any{"fixed": "json", "values": []string{"json"}})},
		{"forbidden with max", "mr list", f("--per-page", map[string]any{"forbidden": true, "max": 3})},
		{"forbidden: false", "mr view", f("--comments", map[string]any{"forbidden": false})},
		{"an empty constraint", "mr list", f("--per-page", map[string]any{})},
		{"an empty values list", "mr list", f("--author", map[string]any{"values": []string{}})},
		{"a repeated value", "mr list", f("--author", map[string]any{"values": []string{"a", "a"}})},
		{"an unknown kind", "mr list", f("--per-page", map[string]any{"pattern": "^1$"})},
		{"an unknown key", "mr list", map[string]any{"flagz": map[string]any{}}},
		{"not an object", "mr list", []string{"--per-page"}},
		{"the target argument", "repo view", map[string]any{"arguments": map[string]any{"repository": map[string]any{"max_length": 3}}}},
		{"an unknown argument", "mr view", map[string]any{"arguments": map[string]any{"nope": map[string]any{"max_length": 3}}}},
		{"a flag one covered command lacks", "mr *", f("--comments", map[string]any{"forbidden": true})},
		{"a pattern that covers no command", "issue *", f("--per-page", map[string]any{"max": 3})},
		{"forbidding a flag always filled from a hint", "ci status", f("--branch", map[string]any{"forbidden": true})},
		{"forbidding a flag of a command it does not have", "ci status", f("--per-page", map[string]any{"max": 3})},
		// Item 1 of review: a value for a positional argument is
		// checked as the parser checks a positional, so it can never become
		// a flag, and a flag value as that flag allows.
		{"a fixed argument that is a flag", "mr view", map[string]any{"arguments": map[string]any{"id_or_branch": map[string]any{"fixed": "--web"}}}},
		{"a fixed argument that is a short flag", "mr view", map[string]any{"arguments": map[string]any{"id_or_branch": map[string]any{"fixed": "-w"}}}},
		{"a fixed argument with a flag and value", "mr view", map[string]any{"arguments": map[string]any{"id_or_branch": map[string]any{"fixed": "--repo=other/project"}}}},
		{"a fixed argument that is a negative number", "mr view", map[string]any{"arguments": map[string]any{"id_or_branch": map[string]any{"fixed": "-1"}}}},
		{"an argument value that is a flag", "mr view", map[string]any{"arguments": map[string]any{"id_or_branch": map[string]any{"values": []string{"12", "--web"}}}}},
		{"an argument fill that is a flag", "mr view", map[string]any{"arguments": map[string]any{"id_or_branch": map[string]any{"values": []string{"12"}, "absent": map[string]any{"fill": "--web"}}}}},
		{"a fixed flag value its own spec refuses", "mr list", f("--per-page", map[string]any{"fixed": 500})},
		{"a fixed flag value of the wrong type", "mr list", f("--per-page", map[string]any{"fixed": "many"})},
		{"a fixed flag value with a control character", "mr list", f("--author", map[string]any{"fixed": "alice\n--web"})},
		// Absent (D46(a)).
		{"a fill above max", "mr list", f("--per-page", map[string]any{"max": 20, "absent": map[string]any{"fill": 50}})},
		{"a fill outside values", "mr list", f("--author", map[string]any{"values": []string{"alice"}, "absent": map[string]any{"fill": "mallory"}})},
		{"a fill the grammar refuses", "mr list", f("--per-page", map[string]any{"max": 200, "absent": map[string]any{"fill": 150}})},
		{"a fill that is not a number", "mr list", f("--per-page", map[string]any{"max": 20, "absent": map[string]any{"fill": "ten"}})},
		{"absent with fixed", "mr list", f("--output", map[string]any{"fixed": "json", "absent": "refuse"})},
		{"absent with forbidden", "mr view", f("--comments", map[string]any{"forbidden": true, "absent": "refuse"})},
		{"absent with max_length alone", "mr list", f("--search", map[string]any{"max_length": 5, "absent": map[string]any{"fill": "x"}})},
		{"absent neither refuse nor fill", "mr list", f("--per-page", map[string]any{"max": 20, "absent": "allow"})},
		{"an empty fill", "mr list", f("--per-page", map[string]any{"max": 20, "absent": map[string]any{}})},
		{"a fill with another key", "mr list", f("--per-page", map[string]any{"max": 20, "absent": map[string]any{"fill": 5, "or": 6}})},
	}
	for _, c := range bad {
		b := ruleBody("allow", "glab", c.pattern)
		b["argument_constraints"] = c.c
		e.apiCode(alex, 422, "invalid_argument_constraints", "POST", tp, b)
		if t.Failed() {
			t.Logf("case: %s", c.name)
		}
	}
	for _, l := range []any{
		map[string]any{"rate": map[string]any{"calls": 0, "window_seconds": 60}},
		map[string]any{"rate": map[string]any{"calls": 5}},
		map[string]any{"rate": map[string]any{"calls": 5, "window_seconds": 60, "burst": 2}},
		map[string]any{"concurrency": 0},
		map[string]any{"concurrency": 1000},
		map[string]any{"timeout_seconds": 99999},
		map[string]any{"max_output_bytes": -1},
		map[string]any{"timeout_seconds": "30"},
		map[string]any{"burst": 1},
		"none",
	} {
		b := ruleBody("allow", "glab", "mr list")
		b["limits"] = l
		e.apiCode(alex, 422, "invalid_limits", "POST", tp, b)
	}
	// A deny rule takes neither.
	b := ruleBody("deny", "glab", "mr list")
	b["limits"] = map[string]any{"concurrency": 1}
	e.apiCode(alex, 422, "not_on_deny", "POST", tp, b)
	if n := e.current(e.tenant).Version.Number; n != before {
		t.Errorf("a refused rule made version %d", n)
	}
	// Valid ones are stored normalised: values in the grammar's canonical
	// form, numbers as numbers. (mr list, not "mr *": since D156 mr diff has
	// no --output, and mr diff, mr note list and mr approvers no --per-page,
	// so "mr *" with these constraints is refused.)
	b = ruleBody("allow", "glab", "mr list")
	b["argument_constraints"] = flags(map[string]any{"--per-page": map[string]any{"values": []any{"020", 30}}, "--output": map[string]any{"fixed": "json"}})
	b["limits"] = map[string]any{"rate": map[string]any{"calls": 10, "window_seconds": 60}, "timeout_seconds": 30}
	d := detail(t, e.apiOK(alex, 201, "POST", tp, b))
	r := d.Rules[len(d.Rules)-1]
	if string(r.ArgumentConstraints) != `{"flags":{"--output":{"fixed":"json"},"--per-page":{"values":["20","30"],"absent":"refuse"}}}` ||
		string(r.Limits) != `{"rate":{"calls":10,"window_seconds":60},"timeout_seconds":30}` {
		t.Errorf("stored %s and %s", r.ArgumentConstraints, r.Limits)
	}
}

// TestSimulatorEqualsExecutorWithScopes runs command lines under a scope,
// through the simulator (by the scope's id) and with the scope's token,
// and compares what each decided.
func TestSimulatorEqualsExecutorWithScopes(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	b := ruleBody("allow", "fake", "show")
	b["argument_constraints"] = map[string]any{"arguments": map[string]any{"id": map[string]any{"max": 9}}}
	e.apiOK(alex, 201, "POST", "/tenants/"+e.tenant+"/policy/rules", b)
	sc := e.newScope(e.sessionToken(alex), e.tenant, scopeBody([]string{"fake echo", "fake show"}, []string{"fake repository g/*"}, "max_calls", 4))
	cases := [][]string{
		{"fake", "echo", "-R", "g/p"},
		{"fake", "echo", "-R", "a/b"}, // in the tenant's whitelist, not the scope's
		{"fake", "echo", "-R", "x/y"}, // in neither
		{"fake", "flood", "-R", "g/p"},
		{"fake", "show", "3", "-R", "g/p"},
		{"fake", "show", "12", "-R", "g/p"}, // a constraint
		{"fake", "push", "-R", "g/p"},
		{"fake", "nope"},
		{"fake", "echo", "-R", "g/q"},
		{"fake", "echo", "-R", "g/r"}, // the budget is spent by now
	}
	for _, args := range cases {
		n := len(e.records())
		sim := e.simulate(alex, e.tenant, admin.SimulateInput{Args: args, Scope: sc.Scope.ID})
		if len(e.records()) != n {
			t.Fatalf("%q: the simulator wrote a record", args)
		}
		if s := e.scopeRow(e.tenant, sc.Scope.ID); sim.ScopeID == nil || *sim.ScopeID != s.ID {
			t.Errorf("%q: the simulator names scope %v", args, sim.ScopeID)
		}
		r := e.execAs(sc.Token, args...)
		rec := e.lastRecord()
		got := []string{sim.Decision, sim.DecisionSource, sim.DecisionReason, deref(sim.RuleID), deref(sim.PolicyVersionID), deref(sim.Target)}
		want := []string{rec.Decision, rec.DecisionSource, rec.DecisionReason, rec.RuleID, rec.PolicyVersionID, rec.Target}
		if strings.Join(got, "|") != strings.Join(want, "|") || sim.ExitCode != r.ExitCode && rec.Decision != execlog.Allow || sim.WouldRun != (rec.Decision == execlog.Allow) {
			t.Errorf("%q:\n simulator %q exit %d\n executor  %q exit %d", args, got, sim.ExitCode, want, r.ExitCode)
		}
	}
	if s := e.scopeRow(e.tenant, sc.Scope.ID); s.CallsUsed != 4 {
		t.Errorf("calls_used %d after the simulator and the executor, want 4", s.CallsUsed)
	}
	// Another member may not simulate alex's scope.
	bp, _ := e.addPerson(blair)
	e.write(func(tx storage.Tx) error {
		return tx.Tenant(e.tenant).AddMembership(&storage.Membership{PersonID: bp.ID, Role: storage.RoleMember, Since: time.Now()})
	})
	e.apiCode(blair, 404, "scope_not_found", "POST", "/tenants/"+e.tenant+"/policy-test", admin.SimulateInput{Args: cases[0], Scope: sc.Scope.ID})
}

// TestBugAnalysisProfileAcceptance is an acceptance test: the bug-analysis profile
// for GitLab is expressed in rules, and a subagent scope limited to two
// commands can run those two and nothing else, against the fake backend.
func TestBugAnalysisProfileAcceptance(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, envOptions{noConnection: true, glab: true}, fakebackend.PackOptions{}, "")
	setupGlab(t, e)
	setupBugAnalysis(e)
	// The parent agent's session runs with the profile (TG_PROFILE).
	_, parent := e.sessionFor(alex.ExternalID, "", "bug-analysis", "claude-code")
	var me admin.MeView
	_, _, data := e.apiAs(parent, "GET", "/me", nil)
	if json.Unmarshal(data, &me) != nil || me.Session == nil || me.Session.ProfileID == nil {
		t.Fatalf("the parent's session has no profile: %s", scrub(data))
	}
	// It hands a subagent a scope limited to two commands.
	sc := e.newScope(parent, e.tenant, scopeBody([]string{"glab mr list", "glab mr view"}, []string{"glab repository group/*"},
		"ttl_seconds", 1800, "max_calls", 50, "reason", "subagent reads merge requests"))
	sub := sc.Token

	// Those two run, through the profile, the whitelists and the scope.
	for _, args := range [][]string{
		{"glab", "mr", "list", "--repo", "group/project"},
		{"glab", "mr", "view", "12", "--repo", "group/sub/project", "--comments"},
	} {
		r := e.execAs(sub, args...)
		rec := e.lastRecord()
		var echo fakebackend.Echo
		if r.ExitCode != 0 || json.Unmarshal(r.Stdout, &echo) != nil || rec.Decision != execlog.Allow || rec.Status != execlog.StatusOK ||
			rec.ScopeID != sc.Scope.ID || rec.SessionID != me.Session.ID || rec.PersonID != e.core.LocalPerson().ID {
			t.Errorf("%q: %+v %+v", args, r, rec)
		}
		if strings.Join(echo.Args, " ") != strings.Join(args[1:], " ") {
			t.Errorf("%q: the backend got %q", args, echo.Args)
		}
	}
	// Nothing else: other commands the profile allows, other targets, other
	// packs, writes, help for other commands, a wider child scope, and every
	// admin change.
	for _, c := range []struct {
		args   []string
		source string
	}{
		{[]string{"glab", "ci", "status", "--repo", "group/project", "--branch", "main"}, execlog.SourceScope},
		{[]string{"glab", "repo", "view", "group/project"}, execlog.SourceScope},
		{[]string{"glab", "mr", "list", "--repo", "other/project"}, execlog.SourceWhitelist},
		{[]string{"glab", "mr", "list", "--group", "group"}, execlog.SourceScope},
		{[]string{"glab", "api", "projects"}, execlog.SourceGrammar},
		{[]string{"fake", "echo", "-R", "a/b"}, execlog.SourceGateway},
	} {
		r := e.execAs(sub, c.args...)
		rec := e.lastRecord()
		if r.ExitCode == 0 || rec.Decision == execlog.Allow || rec.DecisionSource != c.source || rec.Status != execlog.StatusNotRun {
			t.Errorf("%q: exit %d, %s %s (%s)", c.args, r.ExitCode, rec.Decision, rec.DecisionSource, rec.DecisionReason)
		}
	}
	_, h := e.as(sub, wire.PathHelp, wire.ExecRequest{Args: []string{"glab"}})
	if out := string(h.Stdout); !strings.Contains(out, "mr list") || !strings.Contains(out, "mr view") || strings.Contains(out, "ci status") || strings.Contains(out, "repo view") {
		t.Errorf("help under the scope lists:\n%s", out)
	}
	e.refuseScope(sub, e.tenant, 403, "wider_than_parent", scopeBody([]string{"glab ci status"}, nil))
	if status, code, _ := e.apiAs(sub, "POST", "/tenants/"+e.tenant+"/policy/rules", ruleBody("allow", "glab", "*")); status != 403 || code != "scope_forbidden" {
		t.Errorf("a policy change with the scope token: %d %s", status, code)
	}
	// The parent itself, whose client sends TG_PROFILE with every request,
	// keeps what the profile gives it.
	status, r := e.as(parent, wire.PathExec, wire.ExecRequest{Args: []string{"glab", "ci", "status", "--repo", "group/project", "--branch", "main"}, Profile: "bug-analysis"})
	if status != 200 || r.ExitCode != 0 {
		t.Errorf("the parent's own ci status: %d %+v", status, r)
	}
	// Without TG_PROFILE the parent's session no longer matches its
	// selection: the core tells the client to get another session.
	if status, _ := e.as(parent, wire.PathExec, wire.ExecRequest{Args: []string{"glab", "mr", "list", "--repo", "group/project"}}); status != http.StatusConflict {
		t.Errorf("a session used with another selection: %d", status)
	}
}

// echoHost is the upstream host the fake backend was given, or "".
func echoHost(r *wire.ExecResponse) string {
	var echo fakebackend.Echo
	if err := json.Unmarshal(r.Stdout, &echo); err != nil {
		return ""
	}
	return echo.Env[fakebackend.HostEnv]
}

// scrub masks tokens in a response body before a test prints it, so no
// token reaches the test output even when a test fails.
func scrub(data []byte) string { return redact.Value(string(data)) }
