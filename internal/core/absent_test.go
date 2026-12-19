package core

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Fixes review: absent values under a bounded constraint
// (decision D46(a)), and calls whose backend never starts.

// TestAbsentRefuseAndFill checks what a bounded constraint does when the
// flag is left out: refuse by default, fill when the rule says so, across
// two layers, and that conflicting fills are refused or denied.
func TestAbsentRefuseAndFill(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	tp := "/tenants/" + e.tenant + "/policy/rules"
	codeRule := func(path string, c map[string]any) string {
		b := ruleBody("allow", "fake", "echo")
		b["argument_constraints"] = flags(map[string]any{"--code": c})
		d := detail(t, e.apiOK(alex, 201, "POST", path, b))
		return d.Rules[len(d.Rules)-1].ID
	}
	// Refuse, the default: no --code is denied, naming the flag and bound.
	refuseRule := codeRule(tp, map[string]any{"max": 5})
	r := e.exec("fake", "echo", "-R", "a/b")
	rec := e.lastRecord()
	if r.ExitCode != wire.ExitDenied || rec.DecisionSource != execlog.SourcePolicy || rec.RuleID != refuseRule ||
		!strings.Contains(rec.DecisionReason, "policy requires --code, at most 5") {
		t.Errorf("absent under refuse: %v %+v", r.Messages, rec)
	}
	if sim := e.simulate(alex, e.tenant, admin.SimulateInput{Args: []string{"fake", "echo", "-R", "a/b"}}); sim.DecisionReason != rec.DecisionReason {
		t.Errorf("simulator %q, executor %q", sim.DecisionReason, rec.DecisionReason)
	}
	if r := e.exec("fake", "echo", "-R", "a/b", "--code", "3"); r.ExitCode != 3 {
		t.Errorf("given within the bound: %+v", r)
	}
	// Fill instead: the gateway adds --code 4, in the rebuilt list.
	e.apiOK(alex, 201, "POST", tp+"/"+refuseRule+"/remove", map[string]string{"reason": reason("swap refuse for fill")})
	codeRule(tp, map[string]any{"max": 5, "absent": map[string]any{"fill": 4}})
	r = e.exec("fake", "echo", "-R", "a/b")
	var echo fakebackend.Echo
	if r.ExitCode != 4 || json.Unmarshal(r.Stdout, &echo) != nil || strings.Join(echo.Args, " ") != "echo --repo a/b --code 4" {
		t.Errorf("fill: exit %d, args %q", r.ExitCode, echo.Args)
	}
	if got := strings.Join(e.lastRecord().Arguments, " "); got != "echo --repo a/b --code 4" {
		t.Errorf("recorded %q", got)
	}
	// A disagreeing fill in the same policy is refused when written.
	b := ruleBody("allow", "fake", "echo", "subject_kind", "person", "subject_id", e.core.LocalPerson().ID)
	b["argument_constraints"] = flags(map[string]any{"--code": map[string]any{"max": 5, "absent": map[string]any{"fill": 3}}})
	e.apiCode(alex, 422, "invalid_argument_constraints", "POST", tp, b)
	// Across layers: an agreeing platform fill fills, and its stricter
	// bound still applies to what is given.
	platRule := codeRule("/platform/policy/rules", map[string]any{"max": 4, "absent": map[string]any{"fill": 4}})
	if r := e.exec("fake", "echo", "-R", "a/b"); r.ExitCode != 4 {
		t.Errorf("two agreeing fills: %+v", r)
	}
	if r := e.exec("fake", "echo", "-R", "a/b", "--code", "5"); r.ExitCode != wire.ExitDenied {
		t.Errorf("the platform's stricter max: %+v", r)
	}
	// A platform fill that disagrees denies the call (different layers).
	e.apiOK(alex, 201, "POST", "/platform/policy/rules/"+platRule+"/remove", map[string]string{"reason": reason("swap the platform fill")})
	platRule = codeRule("/platform/policy/rules", map[string]any{"max": 9, "absent": map[string]any{"fill": 2}})
	if r := e.exec("fake", "echo", "-R", "a/b"); r.ExitCode != wire.ExitDenied || !strings.Contains(messages(r), "rules fill --code with different values") {
		t.Errorf("two disagreeing fills: %+v", r)
	}
	if r := e.exec("fake", "echo", "-R", "a/b", "--code", "1"); r.ExitCode != 1 {
		t.Errorf("given, with disagreeing fills: %+v", r)
	}
	// A layer that refuses wins over another layer's fill.
	e.apiOK(alex, 201, "POST", "/platform/policy/rules/"+platRule+"/remove", map[string]string{"reason": reason("the platform refuses")})
	codeRule("/platform/policy/rules", map[string]any{"max": 9})
	if r := e.exec("fake", "echo", "-R", "a/b"); r.ExitCode != wire.ExitDenied || !strings.Contains(messages(r), "policy requires --code, at most 9") {
		t.Errorf("one layer refuses: %+v", r)
	}
}

// TestBackendThatDoesNotStartSpendsNothing pins a backend whose program is
// missing: the call fails to start (exit 123), and neither the scope's
// budget nor a rate limit is spent.
func TestBackendThatDoesNotStartSpendsNothing(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, envOptions{noConnection: true}, fakebackend.PackOptions{}, fakebackend.AllowAll)
	missing := &storage.BackendVersion{ID: ids.New(), PackID: "fake", Version: "1.2.3", Origin: storage.OriginStore,
		InstallPath: filepath.Join(t.TempDir(), "no-such-backend.exe"), Status: storage.VersionInstalled}
	e.write(func(tx storage.Tx) error { return tx.Platform().InsertBackendVersion(missing) })
	e.addConnection(e.tenant, fakebackend.Host, missing.ID)
	b := ruleBody("allow", "fake", "echo")
	b["limits"] = map[string]any{"rate": map[string]any{"calls": 1, "window_seconds": 3600}}
	e.apiOK(alex, 201, "POST", "/tenants/"+e.tenant+"/policy/rules", b)
	sc := e.newScope(e.sessionToken(alex), e.tenant, scopeBody([]string{"fake echo"}, nil, "max_calls", 1))
	for i := 0; i < 3; i++ {
		r := e.execAs(sc.Token, "fake", "echo", "-R", "a/b")
		if r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "could not start") {
			t.Fatalf("call %d: %+v", i, r)
		}
	}
	if s := e.scopeRow(e.tenant, sc.Scope.ID); s.CallsUsed != 0 {
		t.Errorf("calls_used %d after backends that never started", s.CallsUsed)
	}
	e.core.limits.mu.Lock()
	defer e.core.limits.mu.Unlock()
	if len(e.core.limits.calls) != 0 || len(e.core.limits.running) != 0 {
		t.Errorf("limits still hold %v and %v", e.core.limits.calls, e.core.limits.running)
	}
}
