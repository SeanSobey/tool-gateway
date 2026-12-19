package admin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/storage/sqlite"
)

// TestDefaultDeny checks that a route without a rule, or with a tenant rule
// but no tenant in its path, is refused even to a platform administrator,
// and that its handler never runs.
func TestDefaultDeny(t *testing.T) {
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "tg.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	p := &storage.Person{ID: ids.New(), DisplayName: "alex.tester", ExternalID: "uid-1", IsPlatformAdmin: true, Status: storage.StatusActive}
	if err := db.Write(context.Background(), func(tx storage.Tx) error { return tx.Platform().InsertPerson(p) }); err != nil {
		t.Fatal(err)
	}
	a := New(Options{DB: db})
	ran := false
	h := func(*request) (int, any, error) { ran = true; return 200, map[string]bool{"ran": true}, nil }
	a.routes = append(a.routes,
		route{"GET", "/no-rule", RuleNone, h, ScopeRefused},
		route{"GET", "/tenant-rule-without-tenant", RuleTenantMember, h, ScopeRefused},
		route{"GET", "/platform", RulePlatformAdmin, h, ScopeRefused},
	)
	for path, want := range map[string]int{"/no-rule": 403, "/tenant-rule-without-tenant": 403, "/platform": 200} {
		ran = false
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", Base+path, nil)
		a.ServeHTTP(w, r.WithContext(WithPrincipal(r.Context(), &Principal{PersonID: p.ID})))
		if w.Code != want || ran != (want == 200) {
			t.Errorf("%s: status %d, handler ran %t", path, w.Code, ran)
		}
	}
	for _, rt := range New(Options{DB: db}).Routes() {
		if rt.Rule == RuleNone {
			t.Errorf("route %s %s has no rule", rt.Method, rt.Pattern)
		}
	}
	// No principal in the context (the guard did not authenticate): refused,
	// even on a route open to everyone.
	ran = false
	w := httptest.NewRecorder()
	a.ServeHTTP(w, httptest.NewRequest("GET", Base+"/platform", nil))
	if w.Code != http.StatusUnauthorized || ran {
		t.Errorf("no principal: status %d, handler ran %t", w.Code, ran)
	}
	// A scope caller: refused on a route whose scope rule is unset or
	// refused, even as a platform administrator, before the handler runs.
	a.routes = append(a.routes, route{"GET", "/scope-unset", RulePlatformAdmin, h, ScopeUnset},
		route{"GET", "/scope-allowed", RulePlatformAdmin, h, ScopeAllowed})
	scoped := &Principal{PersonID: p.ID, Session: &storage.Session{ID: "s"}, Scope: &storage.Scope{ID: "x"}}
	for path, want := range map[string]int{"/platform": 403, "/scope-unset": 403, "/scope-allowed": 200} {
		ran = false
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", Base+path, nil)
		a.ServeHTTP(w, r.WithContext(WithPrincipal(r.Context(), scoped)))
		if w.Code != want || ran != (want == 200) {
			t.Errorf("scope caller %s: status %d, handler ran %t", path, w.Code, ran)
		}
	}
	// An unusable scope is refused even where scopes are allowed.
	scoped.ScopeError = "scope x was revoked"
	ran = false
	w = httptest.NewRecorder()
	r := httptest.NewRequest("GET", Base+"/scope-allowed", nil)
	a.ServeHTTP(w, r.WithContext(WithPrincipal(r.Context(), scoped)))
	if w.Code != http.StatusUnauthorized || ran {
		t.Errorf("revoked scope: status %d, handler ran %t", w.Code, ran)
	}
}

// TestEveryRouteHasAScopeRule checks that the route table names, for every
// route, whether a scope token may call it, and that exactly GET /me,
// creating a narrower scope and the caller's own reads under /me
// (D58) allow it. A new route added without a scope rule fails here.
func TestEveryRouteHasAScopeRule(t *testing.T) {
	allowed := map[string]bool{}
	for _, rt := range New(Options{}).Routes() {
		key := rt.Method + " " + rt.Pattern
		switch rt.Scope {
		case ScopeUnset:
			t.Errorf("route %s has no rule for scope callers", key)
		case ScopeAllowed:
			allowed[key] = true
		}
	}
	want := map[string]bool{"GET /me": true, "POST /tenants/{tenant_id}/scopes": true,
		"GET /me/caller": true, "GET /me/catalog": true, "GET /me/catalog/{pack_id}/{command_path}": true, "POST /me/simulate": true,
		"GET /me/executions": true, "GET /me/policy": true, "GET /me/scopes": true}
	if len(allowed) != len(want) {
		t.Errorf("scope callers may call %v, want exactly %v", allowed, want)
	}
	for k := range want {
		if !allowed[k] {
			t.Errorf("scope callers may not call %s", k)
		}
	}
}

// TestOnlyTheExchangeIsUnauthenticated checks that exactly one route takes
// no token, the sign-in exchange, and that Unauthenticated, which the
// core's guard asks, names it and nothing else.
func TestOnlyTheExchangeIsUnauthenticated(t *testing.T) {
	a := New(Options{})
	var open []string
	for _, rt := range a.Routes() {
		if rt.Rule == RuleUnauthenticated {
			open = append(open, rt.Method+" "+rt.Pattern)
		}
	}
	if len(open) != 1 || open[0] != "POST /auth/exchange" {
		t.Errorf("routes that take no token: %v", open)
	}
	for _, c := range []struct {
		method, path string
		want         bool
	}{
		{"POST", Base + "/auth/exchange", true},
		{"GET", Base + "/auth/exchange", false},
		{"POST", Base + "/auth/exchange/x", false},
		{"POST", "/auth/exchange", false},
		{"POST", Base + "/auth", false},
		{"GET", Base + "/me", false},
		{"POST", Base + "/tenants", false},
	} {
		if got := a.Unauthenticated(c.method, c.path); got != c.want {
			t.Errorf("Unauthenticated(%s %s) = %t", c.method, c.path, got)
		}
	}
}
