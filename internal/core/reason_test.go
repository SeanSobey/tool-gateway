package core

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// optionalReasonRoutes are the routes that accept a change with no reason:
// choosing a default, scopes and session revocation (D46b), and command
// review and enable or disable (D54). The sign-in exchange changes nothing
// a person chose and takes no reason at all; it is left out.
var optionalReasonRoutes = map[string]bool{
	"PUT /me/default-tenant":                                             true,
	"PUT /me/default-profile":                                            true,
	"POST /tenants/{tenant_id}/scopes":                                   true,
	"POST /tenants/{tenant_id}/scopes/{scope_id}/revoke":                 true,
	"POST /tenants/{tenant_id}/sessions/{session_id}/revoke":             true,
	"PUT /tenants/{tenant_id}/command-settings/{pack_id}/{command_path}": true,
	"POST /commands/{command_id}/review":                                 true,
}

// TestOnlyTheseRoutesTakeNoReason sends every changing route, from the
// route table, a body that is valid but for its missing reason, as a
// platform administrator: every route refuses it with 422 reason_required,
// except the routes in optionalReasonRoutes. A new route that does not ask
// for a reason fails here.
func TestOnlyTheseRoutesTakeNoReason(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	e := w.e
	teamSet, platSet := e.current(w.team), e.current("")
	teamProfile := &storage.Profile{ID: ids.New(), Name: "team-profile", Status: storage.StatusActive, CreatedAt: time.Now()}
	platProfile := &storage.Profile{ID: ids.New(), Name: "platform-profile", Status: storage.StatusActive, CreatedAt: time.Now()}
	e.write(func(tx storage.Tx) error {
		if err := tx.Tenant(w.team).InsertProfile(teamProfile); err != nil {
			return err
		}
		return tx.Platform().PlatformPolicy().InsertProfile(platProfile)
	})
	var push *storage.Command
	_ = e.core.DB().Read(context.Background(), func(tx storage.Tx) (err error) {
		push, err = tx.Platform().FindCommand("fake", "push") // a write: never reviewed by the grant
		return err
	})
	alexTok := e.sessionToken(alex)
	// The scope and the session the revoke routes act on are another
	// session's, so revoking them leaves alexTok usable.
	_, other := e.sessionFor(alex.ExternalID, "", "", storage.ClientKiro)
	sc := e.newScope(other, e.tenant, scopeBody([]string{"fake echo"}, nil))
	for _, rt := range e.core.admin.Routes() {
		key := rt.Method + " " + rt.Pattern
		if rt.Method == http.MethodGet || rt.Rule == admin.RuleUnauthenticated {
			continue
		}
		tenant := w.team
		set, profile := teamSet, teamProfile
		if strings.HasPrefix(rt.Pattern, "/platform/") {
			set, profile = platSet, platProfile
		}
		if strings.Contains(rt.Pattern, "/scopes") || strings.Contains(rt.Pattern, "/sessions/") {
			tenant = e.tenant
		}
		path := strings.NewReplacer("{tenant_id}", tenant, "{connection_id}", w.teamConn.ID, "{person_id}", w.caseyP.ID,
			"{pack_id}", "fake", "{command_path}", "echo", "{command_id}", push.ID, "{rule_id}", set.Rules[0].ID,
			"{entry_id}", firstEntry(set), "{profile_id}", profile.ID, "{scope_id}", sc.Scope.ID, "{session_id}", sc.Scope.SessionID).Replace(rt.Pattern)
		var body map[string]any
		switch key {
		case "PUT /me/default-tenant":
			body = map[string]any{"tenant": e.tenant}
		case "PUT /me/default-profile":
			body = map[string]any{"profile": ""}
		case "POST /tenants":
			body = map[string]any{"kind": "team", "name": "no-reason"}
		case "POST /tenants/{tenant_id}/people":
			body = map[string]any{"external_id": "uid-no-reason", "display_name": "no reason"}
		case "PUT /tenants/{tenant_id}/people/{person_id}/role":
			body = map[string]any{"role": "admin"}
		case "POST /tenants/{tenant_id}/connections":
			body = map[string]any{"pack_id": "fake", "name": "c-no-reason", "upstream_url": "x.example.test"}
		case "PATCH /tenants/{tenant_id}/connections/{connection_id}":
			body = map[string]any{"name": "renamed-no-reason"}
		case "PUT /tenants/{tenant_id}/command-settings/{pack_id}/{command_path}":
			body = map[string]any{"enabled": false}
		case "POST /platform/policy/rules", "POST /tenants/{tenant_id}/policy/rules":
			body = map[string]any{"effect": "deny", "pack_id": "fake", "command_pattern": "push"}
		case "POST /platform/policy/whitelist", "POST /tenants/{tenant_id}/policy/whitelist":
			body = map[string]any{"pack_id": "fake", "target_kind": "repository", "pattern": "r/no-reason"}
		case "POST /platform/policy/rollback", "POST /tenants/{tenant_id}/policy/rollback":
			body = map[string]any{"version": 1}
		case "POST /platform/profiles", "POST /tenants/{tenant_id}/profiles":
			body = map[string]any{"name": "p-no-reason"}
		case "POST /tenants/{tenant_id}/policy-test", "POST /me/simulate":
			continue // the simulator changes nothing and takes no reason
		case "POST /tenants/{tenant_id}/onboarding/plan", "POST /tenants/{tenant_id}/onboarding/targets":
			continue // plan writes nothing, and a listing is a read as exec is; neither takes a reason
		case "POST /tenants/{tenant_id}/onboarding/verify":
			continue // its reason is optional, as D54's; TestOnboardingVerifyReason checks it
		case "POST /tenants/{tenant_id}/policy/import-plan":
			continue // the plan writes nothing and takes no reason
		case "POST /me/approvals/{approval_id}/approve":
			continue // D153: approving takes an optional reason; TestApprovalFlow approves with none (reject needs one, below)
		case "POST /tenants/{tenant_id}/scopes":
			body = scopeBody([]string{"fake echo"}, nil)
		default:
			body = map[string]any{}
		}
		status, code, data := e.apiAs(alexTok, rt.Method, path, body)
		refused := status == http.StatusUnprocessableEntity && code == "reason_required"
		if optionalReasonRoutes[key] {
			if refused || status >= 400 {
				t.Errorf("%s without a reason: %d %s %s, want it accepted", key, status, code, scrub(data))
			}
		} else if !refused {
			t.Errorf("%s without a reason: %d %s, want 422 reason_required", key, status, code)
		}
	}
}

// TestOptionalCommandReason: command enable, disable and review take a
// missing, empty, blank or short reason, recorded trimmed (empty when
// none), and refuse one with control characters or over the cap.
func TestOptionalCommandReason(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	e := w.e
	set := func(enabled bool, reason *string) (int, string) {
		body := map[string]any{"enabled": enabled}
		if reason != nil {
			body["reason"] = *reason
		}
		status, code, _ := e.api(blair, http.MethodPut, "/tenants/"+w.team+"/command-settings/fake/echo", body)
		return status, code
	}
	str := func(s string) *string { return &s }
	steps := []struct {
		enabled bool
		reason  *string
		want    string
	}{
		{false, nil, ""},
		{true, str(""), ""},
		{false, str("   "), ""},
		{true, str("ok"), "ok"},
		{false, str("  a short note  "), "a short note"},
		{true, str(strings.Repeat("é", admin.MaxOptionalReason)), strings.Repeat("é", admin.MaxOptionalReason)},
	}
	for i, s := range steps {
		if status, code := set(s.enabled, s.reason); status != http.StatusOK {
			t.Fatalf("step %d: %d %s", i, status, code)
		}
	}
	events := teamEvents(t, e, w.team, len(steps))
	for i, s := range steps {
		ev := events[len(steps)-1-i] // newest first
		want := storage.ActionCommandDisable
		if s.enabled {
			want = storage.ActionCommandEnable
		}
		if ev.Action != want || ev.Reason != s.want {
			t.Errorf("step %d: event %s with reason %q, want %s with %q", i, ev.Action, ev.Reason, want, s.want)
		}
	}
	for _, bad := range []string{"two\nlines", "a\ttab", "bell\x07", "del\x7f", "c1\u0085mid", strings.Repeat("x", admin.MaxOptionalReason+1)} {
		if status, code := set(false, &bad); status != http.StatusUnprocessableEntity || code != "invalid_reason" {
			t.Errorf("reason %.20q: %d %s, want 422 invalid_reason", bad, status, code)
		}
	}
	if n := len(teamEvents(t, e, w.team, 100)); n == 0 {
		t.Fatal("no events")
	}
	if ev := teamEvents(t, e, w.team, 1)[0]; ev.Action != storage.ActionCommandEnable {
		t.Errorf("a refused reason wrote an event: %s", ev.Action)
	}

	// Review, as the platform administrator: no reason, and a refused one.
	var push *storage.Command
	_ = e.core.DB().Read(context.Background(), func(tx storage.Tx) (err error) {
		push, err = tx.Platform().FindCommand("fake", "push")
		return err
	})
	if status, code, _ := e.api(alex, http.MethodPost, "/commands/"+push.ID+"/review", map[string]string{"reason": "x\ny"}); status != http.StatusUnprocessableEntity || code != "invalid_reason" {
		t.Errorf("review with a bad reason: %d %s", status, code)
	}
	if status, code, data := e.api(alex, http.MethodPost, "/commands/"+push.ID+"/review", map[string]string{}); status != http.StatusOK {
		t.Fatalf("review without a reason: %d %s %s", status, code, data)
	}
	status, _, data := e.api(alex, http.MethodGet, "/audit-events?limit=1", nil)
	var page struct{ Items []admin.AuditView }
	if status != http.StatusOK || json.Unmarshal(data, &page) != nil || len(page.Items) != 1 {
		t.Fatalf("audit: %d %s", status, data)
	}
	if ev := page.Items[0]; ev.Action != storage.ActionCommandReview || ev.Reason != "" || ev.ObjectID != push.ID {
		t.Errorf("review event %+v", ev)
	}
}

// teamEvents reads a tenant's newest audit events, newest first.
func teamEvents(t *testing.T, e *env, tenant string, n int) []admin.AuditView {
	t.Helper()
	status, _, data := e.api(alex, http.MethodGet, "/tenants/"+tenant+"/audit-events?limit="+strconv.Itoa(n), nil)
	var page struct{ Items []admin.AuditView }
	if status != http.StatusOK || json.Unmarshal(data, &page) != nil {
		t.Fatalf("audit: %d %s", status, data)
	}
	return page.Items
}
