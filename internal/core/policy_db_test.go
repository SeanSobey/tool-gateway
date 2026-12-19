package core

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/config"
	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/storage/sqlite"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Tests of policy, profiles, command settings and whitelists in
// the database, versions and rollback, environment selection and the
// simulator.

// apiOK sends an admin request and fails the test unless the status is want.
func (e *env) apiOK(who *LocalUser, want int, method, path string, body any) []byte {
	e.t.Helper()
	status, code, data := e.api(who, method, path, body)
	if status != want {
		e.t.Fatalf("%s %s as %s: %d %s, want %d: %s", method, path, who.DisplayName, status, code, want, data)
	}
	return data
}

// apiCode sends an admin request and fails unless status and code match.
func (e *env) apiCode(who *LocalUser, wantStatus int, wantCode, method, path string, body any) {
	e.t.Helper()
	status, code, data := e.api(who, method, path, body)
	if status != wantStatus || code != wantCode {
		e.t.Errorf("%s %s as %s: %d %s, want %d %s: %s", method, path, who.DisplayName, status, code, wantStatus, wantCode, data)
	}
}

// simulate asks the simulator, as who, in a tenant.
func (e *env) simulate(who *LocalUser, tenantID string, in admin.SimulateInput) admin.SimulateResult {
	e.t.Helper()
	var res admin.SimulateResult
	data := e.apiOK(who, http.StatusOK, "POST", "/tenants/"+tenantID+"/policy-test", in)
	if err := json.Unmarshal(data, &res); err != nil {
		e.t.Fatal(err)
	}
	return res
}

func (e *env) envID(tenantID, name string) string {
	e.t.Helper()
	id := ""
	err := e.core.DB().Read(context.Background(), func(tx storage.Tx) error {
		envs, err := tx.Tenant(tenantID).Environments()
		for _, en := range envs {
			if en.Label == name {
				id = en.ID
			}
		}
		return err
	})
	if err != nil || id == "" {
		e.t.Fatalf("environment %s: %v", name, err)
	}
	return id
}

// addEnvConnection adds an active fake connection in an environment.
func (e *env) addEnvConnection(tenantID, host, envID string) *storage.Connection {
	e.t.Helper()
	conn := &storage.Connection{ID: ids.New(), PackID: "fake", EnvironmentID: envID, Name: "fake-" + ids.New()[20:], UpstreamURL: host,
		BackendVersionID: e.hostVersion("fake"), Status: storage.StatusActive, LastHealthStatus: storage.HealthNotChecked, CreatedAt: time.Now()}
	e.write(func(tx storage.Tx) error {
		ts := tx.Tenant(tenantID)
		cred := &storage.CredentialRef{ID: ids.New(), Provider: storage.ProviderHost, Locator: "host"}
		if err := ts.InsertCredentialRef(cred); err != nil {
			return err
		}
		conn.CredentialRefID = cred.ID
		return ts.InsertConnection(conn)
	})
	return conn
}

func reason(what string) string { return "test: " + what }

// ruleBody is an admin request body for a new rule.
func ruleBody(effect, packID, pattern string, extra ...string) map[string]any {
	b := map[string]any{"effect": effect, "pack_id": packID, "command_pattern": pattern, "reason": reason("add a rule for " + pattern)}
	for i := 0; i+1 < len(extra); i += 2 {
		b[extra[i]] = extra[i+1]
	}
	return b
}

func detail(t *testing.T, data []byte) admin.PolicyDetailView {
	t.Helper()
	var d admin.PolicyDetailView
	if err := json.Unmarshal(data, &d); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestTenantCannotLoosenPlatform(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	plat := e.current("")
	if plat == nil || len(plat.Rules) != 1 || plat.Rules[0].CommandPattern != "*" || plat.Rules[0].SubjectID != "" {
		t.Fatalf("the platform's first version: %+v", plat)
	}
	if r := e.exec("fake", "show", "1", "-R", "a/b"); r.ExitCode != 0 {
		t.Fatalf("before narrowing: %+v", r)
	}
	// The platform narrows to echo only.
	// Every version holds its own copy of the rules, so a rule's id is
	// taken from the current version.
	added := detail(t, e.apiOK(alex, 201, "POST", "/platform/policy/rules", ruleBody("allow", "fake", "echo")))
	if added.Rules[0].CommandPattern != "*" || added.Rules[0].ID == plat.Rules[0].ID {
		t.Fatalf("version 2 %+v", added.Rules)
	}
	d := detail(t, e.apiOK(alex, 201, "POST", "/platform/policy/rules/"+added.Rules[0].ID+"/remove", map[string]string{"reason": reason("platform allows echo only")}))
	r := e.exec("fake", "show", "1", "-R", "a/b")
	if r.ExitCode != wire.ExitDenied || !strings.Contains(messages(r), "the platform policy does not allow fake show") {
		t.Fatalf("show after the platform narrowed: %+v", r)
	}
	if rec := e.lastRecord(); rec.DecisionSource != execlog.SourcePolicy || rec.PolicyVersionID != d.Version.ID || rec.RuleID != "" {
		t.Errorf("record %+v", rec)
	}
	// The tenant cannot loosen it: its policy allows show by name (from the
	// import) and now every command.
	e.apiOK(alex, 201, "POST", "/tenants/"+e.tenant+"/policy/rules", ruleBody("allow", "fake", "*"))
	if r := e.exec("fake", "show", "1", "-R", "a/b"); r.ExitCode != wire.ExitDenied {
		t.Fatalf("tenant rule loosened the platform: %+v", r)
	}
	if r := e.exec("fake", "echo", "-R", "a/b"); r.ExitCode != 0 {
		t.Fatalf("echo: %+v", r)
	}
	// A platform deny beats a tenant allow, and is named.
	d = detail(t, e.apiOK(alex, 201, "POST", "/platform/policy/rules", ruleBody("deny", "fake", "echo", "subject_id", e.tenant)))
	r = e.exec("fake", "echo", "-R", "a/b")
	denyID := d.Rules[len(d.Rules)-1].ID
	if rec := e.lastRecord(); r.ExitCode != wire.ExitDenied || rec.RuleID != denyID || !strings.Contains(rec.DecisionReason, "the platform policy denies") {
		t.Fatalf("platform deny: %+v %+v", r, rec)
	}
	e.apiOK(alex, 201, "POST", "/platform/policy/rules/"+denyID+"/remove", map[string]string{"reason": reason("lift the deny again")})
	// A platform whitelist entry is a ceiling over the tenant's whitelist.
	e.apiOK(alex, 201, "POST", "/platform/policy/whitelist", map[string]any{"pack_id": "fake", "target_kind": "repository", "pattern": "g/*", "reason": reason("platform ceiling")})
	r = e.exec("fake", "echo", "-R", "a/b")
	if r.ExitCode != wire.ExitDenied || !strings.Contains(messages(r), "the platform whitelist does not allow fake echo on repository a/b") {
		t.Fatalf("platform ceiling: %+v", r)
	}
	if r := e.exec("fake", "echo", "-R", "g/x"); r.ExitCode != 0 {
		t.Fatalf("inside both whitelists: %+v", r)
	}
}

func TestPoliciesProfilesAndWhitelistsAreTenantBound(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	e := w.e
	B, A := w.drewTenant, w.team
	// Drew, administrator of B, makes a profile and a rule for it.
	var drewProfile admin.ProfileView
	_ = json.Unmarshal(e.apiOK(drew, 201, "POST", "/tenants/"+B+"/profiles", map[string]string{"name": "drew-only", "reason": reason("drew's profile")}), &drewProfile)
	d := detail(t, e.apiOK(drew, 201, "POST", "/tenants/"+B+"/policy/rules", ruleBody("allow", "fake", "echo", "subject_kind", "profile", "subject_id", "drew-only")))
	drewRule := d.Rules[len(d.Rules)-1].ID
	drewEntry := d.Whitelist[0].ID

	for _, c := range []struct {
		who          *LocalUser
		method, path string
		body         any
		status       int
		code         string
	}{
		{casey, "GET", "/tenants/" + B + "/policy", nil, 404, "tenant_not_found"},
		{casey, "GET", "/tenants/" + B + "/policy/versions", nil, 404, "tenant_not_found"},
		{casey, "GET", "/tenants/" + B + "/profiles", nil, 404, "tenant_not_found"},
		{casey, "GET", "/tenants/" + A + "/profiles/" + drewProfile.ID, nil, 404, "profile_not_found"},
		{blair, "POST", "/tenants/" + A + "/profiles/" + drewProfile.ID + "/disable", map[string]string{"reason": reason("isolation")}, 404, "profile_not_found"},
		{blair, "POST", "/tenants/" + A + "/policy/rules/" + drewRule + "/remove", map[string]string{"reason": reason("isolation")}, 404, "rule_not_found"},
		{blair, "POST", "/tenants/" + A + "/policy/whitelist/" + drewEntry + "/remove", map[string]string{"reason": reason("isolation")}, 404, "entry_not_found"},
		{blair, "POST", "/tenants/" + A + "/policy/rules", ruleBody("allow", "fake", "echo", "subject_kind", "profile", "subject_id", drewProfile.ID), 422, "unknown_profile"},
		{blair, "POST", "/tenants/" + A + "/policy/whitelist", map[string]any{"pack_id": "fake", "target_kind": "repository", "pattern": "z/*", "subject_kind": "profile", "subject_id": drewProfile.ID, "reason": reason("isolation")}, 422, "unknown_profile"},
		{blair, "POST", "/tenants/" + A + "/policy/rules", ruleBody("allow", "fake", "echo", "subject_kind", "person", "subject_id", w.drewP.ID), 422, "unknown_person"},
		{blair, "POST", "/tenants/" + A + "/policy/rules", ruleBody("allow", "fake", "echo", "subject_id", B), 422, "invalid_subject"},
		{blair, "POST", "/tenants/" + B + "/policy/rollback", map[string]any{"version": 1, "reason": reason("isolation")}, 404, "tenant_not_found"},
		{casey, "POST", "/tenants/" + B + "/policy-test", map[string]any{"args": []string{"fake", "echo", "-R", "a/b"}}, 404, "tenant_not_found"},
		{blair, "GET", "/platform/policy", nil, 403, "forbidden"},
		{blair, "POST", "/platform/profiles", map[string]string{"name": "sneaky", "reason": reason("isolation")}, 403, "forbidden"},
		{casey, "PUT", "/me/default-profile", map[string]string{"profile": drewProfile.ID}, 404, "profile_not_found"},
	} {
		status, code, data := e.api(c.who, c.method, c.path, c.body)
		if status != c.status || code != c.code {
			t.Errorf("%s %s %s: %d %s, want %d %s: %s", c.who.DisplayName, c.method, c.path, status, code, c.status, c.code, data)
		}
		for _, secret := range []string{drewRule, drewEntry, "drew-only"} {
			if strings.Contains(string(data), secret) && !strings.Contains(c.path, secret) {
				t.Errorf("%s %s: the answer names %q", c.method, c.path, secret)
			}
		}
	}
	// Listings of A hold none of B's rows.
	for _, path := range []string{"/tenants/" + A + "/policy", "/tenants/" + A + "/profiles", "/tenants/" + A + "/policy/versions"} {
		data := e.apiOK(casey, 200, "GET", path, nil)
		if strings.Contains(string(data), drewProfile.ID) || strings.Contains(string(data), drewRule) || strings.Contains(string(data), B) {
			t.Errorf("casey GET %s holds B's rows: %s", path, data)
		}
	}
	// Casey cannot run with B's profile, by id or by name: refused and logged in A.
	for _, ref := range []string{drewProfile.ID, "drew-only"} {
		r := e.callAs(casey, wire.PathExec, wire.ExecRequest{Args: []string{"fake", "echo", "-R", "a/b"}, Tenant: A, Profile: ref})
		if r.ExitCode != wire.ExitDenied || !strings.Contains(messages(r), "no profile") || strings.Contains(messages(r), "drew") && ref == drewProfile.ID {
			t.Errorf("foreign profile %s: %+v", ref, r)
		}
		recs := e.recordsOf(A)
		if rec := recs[len(recs)-1]; rec.DecisionSource != execlog.SourceGateway || rec.DecisionReason != "unknown profile" || rec.ExitCode != wire.ExitDenied {
			t.Errorf("foreign profile record %+v", rec)
		}
	}
}

func TestTargetsOutsideTheWhitelist(t *testing.T) {
	t.Parallel()
	const pol = `schema: tg-policy/v0
allow:
  - pack: fake
    commands: ["echo", "list"]
    targets:
      repository: ["a/b", "g/*"]
      group: ["g"]
`
	e := newEnv(t, fakebackend.PackOptions{OptionalTarget: true}, pol)
	cases := []struct {
		name  string
		args  []string
		hints map[string]string
		exit  int
		src   string
	}{
		{"flag inside", []string{"fake", "echo", "-R", "a/b"}, nil, 0, execlog.SourcePolicy},
		{"flag under a prefix", []string{"fake", "echo", "-R", "g/x/y"}, nil, 0, execlog.SourcePolicy},
		{"flag outside", []string{"fake", "echo", "-R", "x/y"}, nil, wire.ExitDenied, execlog.SourceWhitelist},
		{"look-alike group", []string{"fake", "echo", "-R", "g-evil/x"}, nil, wire.ExitDenied, execlog.SourceWhitelist},
		{"case variant", []string{"fake", "echo", "-R", "G/x"}, nil, wire.ExitDenied, execlog.SourceWhitelist},
		{"below an exact entry", []string{"fake", "echo", "-R", "a/b/c"}, nil, wire.ExitDenied, execlog.SourceWhitelist},
		{"dot-dot", []string{"fake", "echo", "-R", "g/../x"}, nil, wire.ExitRefused, execlog.SourceGrammar},
		{"encoded separator", []string{"fake", "echo", "-R", "g%2Fx"}, nil, wire.ExitRefused, execlog.SourceGrammar},
		{"trailing slash", []string{"fake", "echo", "-R", "g/x/"}, nil, wire.ExitRefused, execlog.SourceGrammar},
		{"hint outside", []string{"fake", "echo"}, map[string]string{"git_remote": "x/y"}, wire.ExitDenied, execlog.SourceWhitelist},
		{"hint inside", []string{"fake", "echo"}, map[string]string{"git_remote": "g/p"}, 0, execlog.SourcePolicy},
		{"flag wins over hint", []string{"fake", "echo", "-R", "x/y"}, map[string]string{"git_remote": "g/p"}, wire.ExitDenied, execlog.SourceWhitelist},
		{"group inside", []string{"fake", "echo", "-g", "g"}, nil, 0, execlog.SourcePolicy},
		{"group outside", []string{"fake", "echo", "-g", "other"}, nil, wire.ExitDenied, execlog.SourceWhitelist},
		// An optional target that is not given: the backend's own default
		// is never used.
		{"no target, no default", []string{"fake", "list"}, nil, wire.ExitDenied, execlog.SourceWhitelist},
		{"optional target given", []string{"fake", "list", "-R", "a/b"}, nil, 0, execlog.SourcePolicy},
	}
	for _, c := range cases {
		r := e.call(wire.PathExec, c.args, c.hints)
		rec := e.lastRecord()
		if r.ExitCode != c.exit || rec.DecisionSource != c.src {
			t.Errorf("%s: exit %d source %s, want %d %s: %v", c.name, r.ExitCode, rec.DecisionSource, c.exit, c.src, r.Messages)
		}
		if c.exit != 0 && (len(r.Stdout) > 0 || rec.Status != execlog.StatusNotRun) {
			t.Errorf("%s: the backend ran", c.name)
		}
		if c.name == "no target, no default" && !strings.Contains(messages(r), "never lets a backend use its own default") {
			t.Errorf("%s: %v", c.name, r.Messages)
		}
	}
}

func TestPolicyChangeAppliesWithoutRestart(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, "")
	tp := "/tenants/" + e.tenant
	var echo *storage.Command
	_ = e.core.DB().Read(context.Background(), func(tx storage.Tx) (err error) {
		echo, err = tx.Platform().FindCommand("fake", "echo")
		return err
	})
	run := func() *wire.ExecResponse { return e.exec("fake", "echo", "-R", "a/b") }

	// New commands must be reviewed before a tenant can enable them.
	e.apiCode(alex, 409, "review_required", "PUT", tp+"/command-settings/fake/echo", map[string]any{"enabled": true, "reason": reason("enable echo")})
	e.apiOK(alex, 200, "POST", "/commands/"+echo.ID+"/review", map[string]string{"reason": reason("echo reviewed")})
	e.apiOK(alex, 200, "PUT", tp+"/command-settings/fake/echo", map[string]any{"enabled": true, "reason": reason("enable echo")})
	if r := run(); r.ExitCode != wire.ExitDenied || !strings.Contains(messages(r), "the tenant has no policy") {
		t.Fatalf("enabled, no policy: %+v", r)
	}
	v1 := detail(t, e.apiOK(alex, 201, "POST", tp+"/policy/rules", ruleBody("allow", "fake", "echo")))
	if r := run(); r.ExitCode != wire.ExitDenied || !strings.Contains(messages(r), "the tenant whitelist does not allow") {
		t.Fatalf("a rule but an empty whitelist: %+v", r)
	}
	v2 := detail(t, e.apiOK(alex, 201, "POST", tp+"/policy/whitelist", map[string]any{"pack_id": "fake", "target_kind": "repository", "pattern": "a/b", "reason": reason("reach a/b")}))
	if r := run(); r.ExitCode != 0 {
		t.Fatalf("allowed: %+v", r)
	}
	if rec := e.lastRecord(); rec.PolicyVersionID != v2.Version.ID || rec.RuleID != v2.Rules[0].ID || rec.WhitelistEntryID != v2.Whitelist[0].ID {
		t.Errorf("record %+v, version 2 %+v", rec, v2)
	}
	v3 := detail(t, e.apiOK(alex, 201, "POST", tp+"/policy/rules/"+v2.Rules[0].ID+"/remove", map[string]string{"reason": reason("echo no longer")}))
	if r := run(); r.ExitCode != wire.ExitDenied {
		t.Fatalf("after removing the rule: %+v", r)
	}
	if v1.Version.Number != 1 || v2.Version.Number != 2 || v3.Version.Number != 3 || len(v3.Rules) != 0 || len(v3.Whitelist) != 1 {
		t.Errorf("versions %d %d %d, version 3 %+v", v1.Version.Number, v2.Version.Number, v3.Version.Number, v3)
	}
	// Rollback makes version 2 current again, at once.
	e.apiOK(alex, 200, "POST", tp+"/policy/rollback", map[string]any{"version": 2, "reason": reason("echo was needed after all")})
	if r := run(); r.ExitCode != 0 {
		t.Fatalf("after rollback: %+v", r)
	}
	if rec := e.lastRecord(); rec.PolicyVersionID != v2.Version.ID {
		t.Errorf("after rollback the record names %s, want version 2", rec.PolicyVersionID)
	}
	e.apiCode(alex, 409, "already_current", "POST", tp+"/policy/rollback", map[string]any{"version": 2, "reason": reason("again")})
	e.apiCode(alex, 404, "version_not_found", "POST", tp+"/policy/rollback", map[string]any{"version": 9, "reason": reason("no such version")})
	// The next change starts from the rolled-back version and gets a new number.
	v4 := detail(t, e.apiOK(alex, 201, "POST", tp+"/policy/whitelist", map[string]any{"pack_id": "fake", "target_kind": "repository", "pattern": "g/*", "reason": reason("reach g")}))
	if v4.Version.Number != 4 || len(v4.Rules) != 1 || len(v4.Whitelist) != 2 {
		t.Errorf("version 4 %+v", v4)
	}
	var page struct {
		Items []admin.PolicyVersionView `json:"items"`
	}
	_ = json.Unmarshal(e.apiOK(casey2(e), 200, "GET", tp+"/policy/versions", nil), &page)
	if len(page.Items) != 4 || page.Items[0].Number != 4 || !page.Items[0].Current || page.Items[3].Number != 1 {
		t.Errorf("history %+v", page.Items)
	}
	// An older version is still readable, unchanged.
	old := detail(t, e.apiOK(alex, 200, "GET", tp+"/policy/versions/1", nil))
	if len(old.Rules) != 1 || len(old.Whitelist) != 0 || old.Version.Current {
		t.Errorf("version 1 %+v", old)
	}
	actions := auditActions(t, e)
	if actions[storage.ActionPolicyRollback] != 1 || actions[storage.ActionPolicyVersionCreate] < 4 || actions[storage.ActionCommandReview] != 1 || actions[storage.ActionCommandEnable] != 1 {
		t.Errorf("audit actions %v", actions)
	}
	// policy.yaml is not read while the core runs.
	if err := fakebackend.WritePolicy(e.dir, strings.Replace(fakebackend.AllowAll, "a/b", "x/y", 1)); err != nil {
		t.Fatal(err)
	}
	if r := e.exec("fake", "echo", "-R", "x/y"); r.ExitCode != wire.ExitDenied {
		t.Errorf("a policy.yaml written while running was used: %+v", r)
	}
}

// casey2 is alex for reads in alex's own tenant (the reader needs only to
// be a member).
func casey2(e *env) *LocalUser { return alex }

func TestSameRequestSameDecisionAndRule(t *testing.T) {
	e := newEnv(t, fakebackend.PackOptions{Concurrency: 16}, fakebackend.AllowAll)
	// More rules that match, so the order matters.
	e.apiOK(alex, 201, "POST", "/tenants/"+e.tenant+"/policy/rules", ruleBody("allow", "fake", "*"))
	e.apiOK(alex, 201, "POST", "/tenants/"+e.tenant+"/policy/rules", ruleBody("deny", "fake", "show"))
	e.apiOK(alex, 201, "POST", "/tenants/"+e.tenant+"/policy/whitelist", map[string]any{"pack_id": "fake", "target_kind": "repository", "pattern": "a/*", "reason": reason("a second entry")})
	type key struct{ decision, source, rule, version, entry, reason string }
	for _, args := range [][]string{{"fake", "echo", "-R", "a/b"}, {"fake", "show", "1", "-R", "a/b"}, {"fake", "echo", "-R", "x/y"}} {
		var mu sync.Mutex
		seen := map[key]int{}
		var wg sync.WaitGroup
		for i := 0; i < 12; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r := e.exec(args...)
				var rec *execlog.Record
				for _, x := range e.records() {
					if x.ID == r.ID {
						rec = x
					}
				}
				mu.Lock()
				defer mu.Unlock()
				if rec != nil {
					seen[key{rec.Decision, rec.DecisionSource, rec.RuleID, rec.PolicyVersionID, rec.WhitelistEntryID, rec.DecisionReason}]++
				}
			}()
		}
		wg.Wait()
		if len(seen) != 1 {
			t.Errorf("%q gave %d different decisions: %v", args, len(seen), seen)
		}
		for k := range seen {
			if args[1] == "echo" && args[3] == "a/b" && (k.decision != "allow" || k.rule == "" || k.entry == "") {
				t.Errorf("allowed request %+v", k)
			}
			if args[1] == "show" && (k.decision != "deny" || k.rule == "") {
				t.Errorf("show must be denied by the deny rule: %+v", k)
			}
		}
	}
}

// TestEffectAndConstraintsAreRefused: an unknown effect and constraints or
// limits that are not valid are refused, and make no version. The approval
// effect is no longer refused (D153): TestApprovalRuleWritten covers it.
func TestEffectAndConstraintsAreRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	tp := "/tenants/" + e.tenant + "/policy/rules"
	before := e.current(e.tenant).Version.Number
	e.apiCode(alex, 422, "invalid_effect", "POST", tp, ruleBody("maybe", "fake", "echo"))
	e.apiCode(alex, 422, "invalid_effect", "POST", tp, ruleBody("Approval", "fake", "echo"))
	// Constraints and limits are enforced, so they are
	// validated in full when written; these are not valid.
	for _, c := range []struct {
		body map[string]any
		code string
	}{
		{map[string]any{"argument_constraints": map[string]any{"--repo": map[string]any{"pattern": "a/*"}}}, "invalid_argument_constraints"},
		{map[string]any{"limits": map[string]any{"rate": "10/m"}}, "invalid_limits"},
		{map[string]any{"argument_constraints": []any{}}, "invalid_argument_constraints"},
		{map[string]any{"limits": "none"}, "invalid_limits"},
	} {
		b := ruleBody("allow", "fake", "show")
		for k, v := range c.body {
			b[k] = v
		}
		e.apiCode(alex, 422, c.code, "POST", tp, b)
	}
	if n := e.current(e.tenant).Version.Number; n != before {
		t.Errorf("a refused rule made version %d", n)
	}
	// Empty constraints and limits are accepted.
	b := ruleBody("allow", "fake", "echo *")
	b["argument_constraints"], b["limits"] = map[string]any{}, map[string]any{}
	d := detail(t, e.apiOK(alex, 201, "POST", tp, b))
	if r := d.Rules[len(d.Rules)-1]; string(r.ArgumentConstraints) != "{}" || string(r.Limits) != "{}" {
		t.Errorf("rule %+v", r)
	}
	// Bad patterns, packs, kinds and environments.
	e.apiCode(alex, 422, "invalid_command_pattern", "POST", tp, ruleBody("allow", "fake", "ec*"))
	e.apiCode(alex, 422, "unknown_pack", "POST", tp, ruleBody("allow", "faek", "echo"))
	e.apiCode(alex, 422, "environment_not_applicable", "POST", tp, ruleBody("allow", "fake", "echo", "environment_id", "uat"))
	e.apiCode(alex, 422, "invalid_version_range", "POST", tp, ruleBody("allow", "fake", "echo", "version_range", "soon"))
	e.apiCode(alex, 422, "invalid_version_range", "POST", tp, ruleBody("deny", "fake", "echo", "version_range", ">=1.0.0 garbage"))
	e.apiCode(alex, 422, "invalid_version_range", "POST", "/platform/policy/rules", ruleBody("deny", "fake", "echo", "version_range", "<2.0.0 >=x"))
	for _, rng := range []string{">=1.0.0,<2.0.0", ">=1.0.0;<2.0.0", ">=1.2.3abc", "<2.0.0x"} {
		e.apiCode(alex, 422, "invalid_version_range", "POST", tp, ruleBody("allow", "fake", "echo", "version_range", rng))
	}
	e.apiOK(alex, 201, "POST", tp, ruleBody("allow", "fake", "echo", "version_range", ">=1.0.0-rc.1 <2.0.0+build.5"))
	e.apiCode(alex, 409, "duplicate_rule", "POST", tp, ruleBody("allow", "fake", "echo *"))
	wl := "/tenants/" + e.tenant + "/policy/whitelist"
	e.apiCode(alex, 422, "invalid_pattern", "POST", wl, map[string]any{"pack_id": "fake", "target_kind": "repository", "pattern": "g/../x", "reason": reason("bad")})
	e.apiCode(alex, 422, "invalid_pattern", "POST", wl, map[string]any{"pack_id": "fake", "target_kind": "repository", "pattern": "*", "reason": reason("bad")})
	e.apiCode(alex, 422, "unknown_target_kind", "POST", wl, map[string]any{"pack_id": "fake", "target_kind": "org", "pattern": "x", "reason": reason("bad")})
	e.apiCode(alex, 409, "duplicate_entry", "POST", wl, map[string]any{"pack_id": "fake", "target_kind": "repository", "pattern": "a/b", "reason": reason("again")})
	e.apiCode(alex, 422, "reason_required", "POST", wl, map[string]any{"pack_id": "fake", "target_kind": "repository", "pattern": "q/r", "reason": "short"})
}

func TestPolicyFileIsImportedOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	r := e.exec("fake", "echo", "-R", "a/b")
	if r.ExitCode != 0 || strings.Count(messages(r), "imported policy.yaml into tenant alex.tester as its policy version 1") != 1 ||
		!strings.Contains(messages(r), "ignored from now on") {
		t.Fatalf("first run: %+v", r)
	}
	if r := e.exec("fake", "echo", "-R", "a/b"); strings.Contains(messages(r), "imported") {
		t.Errorf("the notice came twice: %v", r.Messages)
	}
	set := e.current(e.tenant)
	if set.Version.Number != 1 || set.Version.Reason != policyImportReason || len(set.Rules) != 6 || len(set.Whitelist) != 3 {
		t.Fatalf("imported version %+v, %d rules, %d entries", set.Version, len(set.Rules), len(set.Whitelist))
	}
	countImports := func() (imports, reviews, enables int) {
		err := e.core.DB().Read(context.Background(), func(tx storage.Tx) error {
			return tx.Platform().WalkAudit(func(a *storage.AuditEvent) error {
				switch a.Action {
				case storage.ActionPolicyImport:
					imports++
				case storage.ActionCommandReview, storage.ActionCommandEnable:
					if !strings.Contains(a.Reason, "imported from policy.yaml") {
						t.Errorf("%s event without the import's reason: %q", a.Action, a.Reason)
					}
					if a.Action == storage.ActionCommandReview {
						reviews++
					} else {
						enables++
					}
				}
				return nil
			})
		})
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	if i, rv, en := countImports(); i != 1 || rv != 5 || en != 5 {
		t.Errorf("events: %d imports, %d reviews, %d enables", i, rv, en)
	}
	// A second start, with the file changed: nothing is imported again.
	if err := fakebackend.WritePolicy(e.dir, echoOnAB); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(filepath.Join(e.dir, state.ConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	var logBuf bytes.Buffer
	c2, err := New(Options{StateDir: e.dir, Config: cfg, LocalUser: alex, Logger: log.New(&logBuf, "", 0)})
	if err != nil {
		t.Fatal(err)
	}
	notices := c2.takeNotices()
	c2.Close()
	if len(notices) != 0 || !strings.Contains(logBuf.String(), "policy.yaml is ignored") {
		t.Errorf("second start: notices %v, log %s", notices, logBuf.String())
	}
	if i, _, _ := countImports(); i != 1 {
		t.Errorf("%d import events after a second start", i)
	}
	if s := e.current(e.tenant); s.Version.ID != set.Version.ID {
		t.Errorf("the second start changed the policy: %+v", s.Version)
	}
}

func TestBrokenPolicyFileStopsTheFirstStart(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	packs := filepath.Join(dir, "packs")
	if err := fakebackend.WritePack(packs, fakebackend.PackOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := fakebackend.WriteConfig(dir, packs); err != nil {
		t.Fatal(err)
	}
	if err := fakebackend.WritePolicy(dir, fakebackend.AllowAll+"    surprise: true\n"); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(filepath.Join(dir, state.ConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	c, err := New(Options{StateDir: dir, Config: cfg, LocalUser: alex})
	if err == nil {
		c.Close()
		t.Fatal("a core started with a policy.yaml that does not load")
	}
	if !strings.Contains(err.Error(), "fix it or remove it") {
		t.Errorf("error: %v", err)
	}
	// A pack that is not loaded is the same.
	if err := fakebackend.WritePolicy(dir, strings.Replace(fakebackend.AllowAll, "pack: fake", "pack: faek", 1)); err != nil {
		t.Fatal(err)
	}
	if c, err := New(Options{StateDir: dir, Config: cfg, LocalUser: alex}); err == nil || !strings.Contains(err.Error(), "faek") {
		if c != nil {
			c.Close()
		}
		t.Errorf("unknown pack: %v", err)
	}
}

func TestReviewAndEnableRules(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	e := w.e
	tp := "/tenants/" + w.team
	var push, echo *storage.Command
	_ = e.core.DB().Read(context.Background(), func(tx storage.Tx) (err error) {
		if push, err = tx.Platform().FindCommand("fake", "push"); err != nil {
			return err
		}
		echo, err = tx.Platform().FindCommand("fake", "echo")
		return err
	})
	// A write cannot be enabled; review is for platform administrators.
	e.apiCode(blair, 409, "operation_not_available", "PUT", tp+"/command-settings/fake/push", map[string]any{"enabled": true, "reason": reason("enable a write")})
	e.apiCode(blair, 403, "forbidden", "POST", "/commands/"+push.ID+"/review", map[string]string{"reason": reason("review as a tenant admin")})
	e.apiCode(blair, 404, "command_not_found", "PUT", tp+"/command-settings/fake/nope", map[string]any{"enabled": true, "reason": reason("enable nothing")})
	e.apiCode(blair, 422, "missing_field", "PUT", tp+"/command-settings/fake/echo", map[string]any{"reason": reason("no value")})
	e.apiCode(alex, 409, "already_reviewed", "POST", "/commands/"+echo.ID+"/review", map[string]string{"reason": reason("again")})
	// Disabling is always allowed, and the executor checks it.
	var s admin.CommandSettingView
	_ = json.Unmarshal(e.apiOK(blair, 200, "PUT", tp+"/command-settings/fake/echo", map[string]any{"enabled": false, "reason": reason("switch echo off")}), &s)
	if s.Enabled || s.ChangedBy == nil || *s.ChangedBy != w.blairP.ID {
		t.Errorf("setting %+v", s)
	}
	r := e.callAs(casey, wire.PathExec, wire.ExecRequest{Args: []string{"fake", "echo", "-R", "a/b"}, Tenant: w.team})
	recs := e.recordsOf(w.team)
	if r.ExitCode != wire.ExitDenied || recs[len(recs)-1].DecisionSource != execlog.SourceCommandSetting || !strings.Contains(messages(r), "tg admin command enable fake echo") {
		t.Fatalf("disabled: %+v", r)
	}
	// Other tenants are not affected.
	if r := e.callAs(drew, wire.PathExec, wire.ExecRequest{Args: []string{"fake", "echo", "-R", "a/b"}}); r.ExitCode != 0 {
		t.Errorf("drew after the team disabled echo: %+v", r)
	}
	// The same value again changes nothing and writes no event.
	before := auditActions(t, e)
	e.apiOK(blair, 200, "PUT", tp+"/command-settings/fake/echo", map[string]any{"enabled": false, "reason": reason("off again")})
	e.apiOK(blair, 200, "PUT", tp+"/command-settings/fake/echo", map[string]any{"enabled": true, "reason": reason("echo back on")})
	after := auditActions(t, e)
	if after[storage.ActionCommandEnable]-before[storage.ActionCommandEnable] != 1 || after[storage.ActionCommandDisable] != before[storage.ActionCommandDisable] {
		t.Errorf("events: %v then %v", before, after)
	}
	// A command whose grammar entry changed is refused until reviewed again.
	echo.ReviewState = storage.ReviewChanged
	e.write(func(tx storage.Tx) error { return tx.Platform().UpdateCommand(echo) })
	r = e.callAs(casey, wire.PathExec, wire.ExecRequest{Args: []string{"fake", "echo", "-R", "a/b"}, Tenant: w.team})
	if r.ExitCode != wire.ExitDenied || !strings.Contains(messages(r), "must be reviewed again") {
		t.Errorf("changed command: %+v", r)
	}
	e.apiOK(drew, 200, "PUT", "/tenants/"+w.drewTenant+"/command-settings/fake/echo", map[string]any{"enabled": false, "reason": reason("echo off in drew's tenant")})
	e.apiCode(drew, 409, "review_required", "PUT", "/tenants/"+w.drewTenant+"/command-settings/fake/echo", map[string]any{"enabled": true, "reason": reason("enable a changed command")})
	e.apiOK(alex, 200, "POST", "/commands/"+echo.ID+"/review", map[string]string{"reason": reason("the change is reviewed")})
	if r := e.callAs(casey, wire.PathExec, wire.ExecRequest{Args: []string{"fake", "echo", "-R", "a/b"}, Tenant: w.team}); r.ExitCode != 0 {
		t.Errorf("after review: %+v", r)
	}
	// The catalog shows each tenant its own setting.
	data := e.apiOK(casey, 200, "GET", tp+"/commands?pack_id=fake", nil)
	if !strings.Contains(string(data), `"command_path":"echo","enabled":true`) {
		t.Errorf("catalog: %s", data)
	}
}

func TestEnvironmentSelection(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, envOptions{noConnection: true}, fakebackend.PackOptions{HasEnvironments: true}, fakebackend.AllowAll)
	uat, dev := e.envID(e.tenant, "uat"), e.envID(e.tenant, "dev")
	e.addEnvConnection(e.tenant, "uat.example.test", uat)
	e.addEnvConnection(e.tenant, "dev.example.test", dev)
	host := func(r *wire.ExecResponse) string {
		var echo fakebackend.Echo
		_ = json.Unmarshal(r.Stdout, &echo)
		return echo.Env[fakebackend.HostEnv]
	}
	run := func(env, envVar string) *wire.ExecResponse {
		return e.callAs(nil, wire.PathExec, wire.ExecRequest{Args: []string{"fake", "echo", "-R", "a/b"}, Env: env, EnvVar: envVar})
	}
	// No environment and no environment-less connection: never guess.
	r := run("", "")
	if r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "needs an environment") || !strings.Contains(messages(r), "dev, uat") {
		t.Fatalf("no environment: %+v", r)
	}
	if rec := e.lastRecord(); rec.DecisionSource != execlog.SourceGateway || rec.ConnectionID != "" {
		t.Errorf("record %+v", rec)
	}
	if r := run("uat", ""); r.ExitCode != 0 || host(r) != "uat.example.test" {
		t.Errorf("--env uat: %+v", r)
	} else if rec := e.lastRecord(); rec.EnvironmentID != uat {
		t.Errorf("record environment %s, want uat", rec.EnvironmentID)
	}
	if r := run("", "dev"); r.ExitCode != 0 || host(r) != "dev.example.test" {
		t.Errorf("TG_ENV=dev: %+v", r)
	}
	if r := run("uat", "dev"); host(r) != "uat.example.test" {
		t.Errorf("--env must win over TG_ENV: %+v", r)
	}
	if r := run(uat, ""); host(r) != "uat.example.test" {
		t.Errorf("--env by id: %+v", r)
	}
	if r := run("prod", ""); r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "no active connection for fake in environment prod") {
		t.Errorf("--env prod: %+v", r)
	}
	// The one unknown-environment message (D83): labels and ids, in order.
	want := `no environment "nowhere" on this core; this core has: dev (` + dev + `), sit (` + e.envID(e.tenant, "sit") + `), uat (` + uat + `), prod (` + e.envID(e.tenant, "prod") + `)`
	if r := run("nowhere", ""); r.ExitCode != wire.ExitGatewayError || messages(r) != want {
		t.Errorf("unknown environment: %+v", r)
	}
	// A label is matched case aside; an id exactly.
	if r := run("UAT", ""); host(r) != "uat.example.test" {
		t.Errorf("--env UAT: %+v", r)
	}
	if r := run("", "Dev"); host(r) != "dev.example.test" {
		t.Errorf("TG_ENV=Dev: %+v", r)
	}
	if r := run(strings.ToUpper(uat), ""); r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "on this core") {
		t.Errorf("an id in another case: %+v", r)
	}
	// Two connections for one environment: refused, not guessed.
	e.addEnvConnection(e.tenant, "qa2.example.test", uat)
	if r := run("uat", ""); r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "has 2 active connections") {
		t.Errorf("two in uat: %+v", r)
	}
	// An environment-less connection serves requests that name none.
	e.addConnection(e.tenant, "plain.example.test", "")
	if r := run("", ""); r.ExitCode != 0 || host(r) != "plain.example.test" {
		t.Errorf("no environment with a plain connection: %+v", r)
	}
	// A rule can be limited to one environment.
	e.apiOK(alex, 201, "POST", "/tenants/"+e.tenant+"/policy/rules", ruleBody("deny", "fake", "echo", "environment_id", "dev"))
	if r := run("dev", ""); r.ExitCode != wire.ExitDenied {
		t.Errorf("echo in dev after a dev-only deny: %+v", r)
	}
	if r := run("", ""); r.ExitCode != 0 {
		t.Errorf("echo with no environment after a dev-only deny: %+v", r)
	}
}

func TestEnvironmentOptionOnAPackWithout(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	r := e.callAs(nil, wire.PathExec, wire.ExecRequest{Args: []string{"fake", "echo", "-R", "a/b"}, Env: "uat"})
	if r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "fake has no environments; leave out --env") {
		t.Errorf("--env on a pack without environments: %+v", r)
	}
	// TG_ENV is ignored by a pack without environments.
	if r := e.callAs(nil, wire.PathExec, wire.ExecRequest{Args: []string{"fake", "echo", "-R", "a/b"}, EnvVar: "uat"}); r.ExitCode != 0 {
		t.Errorf("TG_ENV on a pack without environments: %+v", r)
	}
}

func TestSimulatorEqualsExecutor(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	tp := "/tenants/" + e.tenant
	e.apiOK(alex, 200, "PUT", tp+"/command-settings/fake/sleep", map[string]any{"enabled": false, "reason": reason("sleep is off")})
	e.apiOK(alex, 201, "POST", tp+"/policy/rules", ruleBody("deny", "fake", "spawn"))
	var prof admin.ProfileView
	_ = json.Unmarshal(e.apiOK(alex, 201, "POST", "/platform/profiles", map[string]string{"name": "echo-only", "reason": reason("a profile")}), &prof)
	e.apiOK(alex, 201, "POST", "/platform/policy/rules", ruleBody("allow", "fake", "echo", "subject_kind", "profile", "subject_id", "echo-only"))
	e.apiOK(alex, 201, "POST", "/platform/policy/whitelist", map[string]any{"pack_id": "fake", "target_kind": "repository", "pattern": "a/b", "subject_kind": "profile", "subject_id": prof.ID, "reason": reason("profile reach")})
	cases := []struct {
		args    []string
		hints   map[string]string
		profile string
		env     string
	}{
		{args: []string{"fake", "echo", "-R", "a/b"}},
		{args: []string{"fake", "echo", "-R", "x/y"}},
		{args: []string{"fake", "echo"}, hints: map[string]string{"git_remote": "g/p"}},
		{args: []string{"fake", "echo", "-R", "a/b", "--nope"}},
		{args: []string{"fake", "nope"}},
		{args: []string{"fake", "push", "-R", "a/b"}},
		{args: []string{"fake", "sleep", "-R", "a/b"}},
		{args: []string{"fake", "spawn", "-R", "a/b"}},
		{args: []string{"nosuch", "x"}},
		{args: []string{"fake", "echo", "-R", "a/b"}, profile: "echo-only"},
		{args: []string{"fake", "echo", "-R", "g/x"}, profile: "echo-only"},
		{args: []string{"fake", "show", "1", "-R", "a/b"}, profile: "echo-only"},
		{args: []string{"fake", "echo", "-R", "a/b"}, profile: "no-such-profile"},
		{args: []string{"fake", "echo", "-R", "a/b"}, env: "uat"},
	}
	for _, c := range cases {
		n := len(e.records())
		sim := e.simulate(alex, e.tenant, admin.SimulateInput{Args: c.args, Hints: c.hints, Profile: c.profile, Environment: c.env})
		if len(e.records()) != n {
			t.Fatalf("%q: the simulator wrote an execution row", c.args)
		}
		r := e.callAs(nil, wire.PathExec, wire.ExecRequest{Args: c.args, Hints: c.hints, Profile: c.profile, Env: c.env})
		rec := e.lastRecord()
		got := []string{sim.Decision, sim.DecisionSource, sim.DecisionReason, deref(sim.RuleID), deref(sim.PolicyVersionID),
			deref(sim.WhitelistEntryID), deref(sim.CommandPath), deref(sim.Target), deref(sim.ConnectionID)}
		want := []string{rec.Decision, rec.DecisionSource, rec.DecisionReason, rec.RuleID, rec.PolicyVersionID,
			rec.WhitelistEntryID, rec.CommandPath, rec.Target, rec.ConnectionID}
		if strings.Join(got, "|") != strings.Join(want, "|") || sim.ExitCode != r.ExitCode || sim.WouldRun != (rec.Decision == execlog.Allow) {
			t.Errorf("%q profile %q env %q:\n simulator %q exit %d\n executor  %q exit %d", c.args, c.profile, c.env, got, sim.ExitCode, want, r.ExitCode)
		}
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func TestProfilesChosenStoredAndRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	me := e.core.LocalPerson()
	var prof admin.ProfileView
	_ = json.Unmarshal(e.apiOK(alex, 201, "POST", "/platform/profiles", map[string]string{"name": "echo-only", "description": "echo on a/b", "reason": reason("a profile")}), &prof)
	e.apiOK(alex, 201, "POST", "/platform/policy/rules", ruleBody("allow", "fake", "echo", "subject_kind", "profile", "subject_id", prof.ID))
	d := detail(t, e.apiOK(alex, 201, "POST", "/platform/policy/whitelist", map[string]any{"pack_id": "fake", "target_kind": "repository", "pattern": "a/b", "subject_kind": "profile", "subject_id": "echo-only", "reason": reason("profile reach")}))
	profRule := d.Rules[len(d.Rules)-1].ID
	exec := func(profile, tenant string, args ...string) *wire.ExecResponse {
		return e.callAs(nil, wire.PathExec, wire.ExecRequest{Args: args, Profile: profile, Tenant: tenant})
	}
	// TG_PROFILE by name and by id.
	for _, ref := range []string{"echo-only", prof.ID} {
		if r := exec(ref, "", "fake", "echo", "-R", "a/b"); r.ExitCode != 0 {
			t.Fatalf("profile %s: %+v", ref, r)
		}
		if rec := e.lastRecord(); rec.RuleID != profRule || rec.PolicyVersionID != d.Version.ID {
			t.Errorf("profile rule not named: %+v", rec)
		}
	}
	noProfileSession := exec("", "", "fake", "echo", "-R", "a/b")
	if e.lastRecord().SessionID == "" || e.lastRecord().SessionID == e.records()[len(e.records())-2].SessionID {
		t.Errorf("a request without a profile shares the profile's session: %+v", noProfileSession)
	}
	if r := exec("echo-only", "", "fake", "show", "1", "-R", "a/b"); r.ExitCode != wire.ExitDenied || !strings.Contains(messages(r), "profile echo-only policy does not allow") {
		t.Errorf("profile narrows commands: %+v", r)
	}
	if r := exec("echo-only", "", "fake", "echo", "-R", "g/x"); r.ExitCode != wire.ExitDenied || !strings.Contains(messages(r), "profile echo-only whitelist") {
		t.Errorf("profile narrows targets: %+v", r)
	}
	// Unknown: refused, exit 121, logged.
	r := exec("no-such", "", "fake", "echo", "-R", "a/b")
	if rec := e.lastRecord(); r.ExitCode != wire.ExitDenied || rec.DecisionSource != execlog.SourceGateway || rec.DecisionReason != "unknown profile" {
		t.Errorf("unknown profile: %+v %+v", r, rec)
	}
	// Stored with tg use --profile: used in the default tenant only.
	e.apiOK(alex, 200, "PUT", "/me/default-profile", map[string]string{"profile": "echo-only"})
	if r := exec("", "", "fake", "show", "1", "-R", "a/b"); r.ExitCode != wire.ExitDenied {
		t.Errorf("stored profile not used: %+v", r)
	}
	team := e.addTenant("team-p", map[string]string{me.ID: storage.RoleAdmin})
	e.addConnection(team, "team.example.test", "")
	e.grant(team, fakebackend.AllowAll)
	if r := exec("", team, "fake", "show", "1", "-R", "a/b"); r.ExitCode != 0 {
		t.Errorf("stored profile used in another tenant: %+v", r)
	}
	// Disabled: refused.
	e.apiOK(alex, 200, "POST", "/platform/profiles/"+prof.ID+"/disable", map[string]string{"reason": reason("retire the profile")})
	if r := exec("", "", "fake", "echo", "-R", "a/b"); r.ExitCode != wire.ExitDenied || !strings.Contains(messages(r), "is disabled") {
		t.Errorf("disabled stored profile: %+v", r)
	}
	e.apiCode(alex, 409, "profile_disabled", "PUT", "/me/default-profile", map[string]string{"profile": "echo-only"})
	// A new default tenant clears the stored profile.
	e.apiOK(alex, 200, "PUT", "/me/default-tenant", map[string]string{"tenant": team})
	var meView admin.MeView
	_ = json.Unmarshal(e.apiOK(alex, 200, "GET", "/me", nil), &meView)
	if meView.DefaultProfileID != nil {
		t.Errorf("the stored profile survived a change of default tenant: %v", *meView.DefaultProfileID)
	}
	if n := auditActions(t, e)[storage.ActionPersonProfile]; n != 2 {
		t.Errorf("%d person.default_profile.set events, want 2 (set, cleared)", n)
	}
}

// TestBugAnalysisProfile writes's bug-analysis profile for GitLab as
// rules, with the real glab grammar, and shows what it allows and refuses.
// The calls are the API calls behind these commands (docs/guide.md, "The
// bug-analysis profile"):
//
//	tg admin profile create --platform --name bug-analysis --description "..." --reason "..."
//	tg admin policy rule add --platform --profile bug-analysis --effect allow --pack glab --command "mr *" --reason "..."
//	tg admin policy rule add --platform --profile bug-analysis --effect allow --pack glab --command "issue *" --reason "..."
//	tg admin policy rule add --platform --profile bug-analysis --effect allow --pack glab --command "ci *" --reason "..."
//	tg admin policy rule add --platform --profile bug-analysis --effect allow --pack glab --command "repo view" --reason "..."
//	tg admin whitelist add --platform --profile bug-analysis --pack glab --kind repository --pattern "group/*" --reason "..."
//	tg admin whitelist add --platform --profile bug-analysis --pack glab --kind group --pattern group --reason "..."
func TestBugAnalysisProfile(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, envOptions{noConnection: true, glab: true}, fakebackend.PackOptions{}, "")
	setupGlab(t, e)
	setupBugAnalysis(e)
	tp := "/tenants/" + e.tenant

	cases := []struct {
		args     []string
		hints    map[string]string
		decision string
		source   string
	}{
		{[]string{"glab", "mr", "list", "--repo", "group/project"}, nil, "allow", "policy"},
		{[]string{"glab", "mr", "view", "12", "--repo", "group/sub/project", "--comments"}, nil, "allow", "policy"},
		{[]string{"glab", "ci", "status", "--repo", "group/project", "--branch", "main"}, nil, "allow", "policy"},
		{[]string{"glab", "repo", "view", "group/project"}, nil, "allow", "policy"},
		{[]string{"glab", "mr", "list", "--group", "group"}, nil, "allow", "policy"},
		{[]string{"glab", "mr", "list"}, map[string]string{"git_remote": "group/project"}, "allow", "policy"},
		// Outside the one group: refused, by flag, hint and look-alike.
		{[]string{"glab", "mr", "list", "--repo", "other/project"}, nil, "deny", "whitelist"},
		{[]string{"glab", "mr", "list", "--group", "other"}, nil, "deny", "whitelist"},
		{[]string{"glab", "mr", "list"}, map[string]string{"git_remote": "other/project"}, "deny", "whitelist"},
		{[]string{"glab", "mr", "list", "--repo", "group-evil/project"}, nil, "deny", "whitelist"},
		{[]string{"glab", "mr", "list", "--repo", "Group/project"}, nil, "deny", "whitelist"},
		// No target, a URL, and glab api: refused by the grammar.
		{[]string{"glab", "mr", "list"}, nil, "refused", "grammar"},
		{[]string{"glab", "mr", "list", "--repo", "https://gitlab.example.test/other/project"}, nil, "refused", "grammar"},
		{[]string{"glab", "api", "projects/other%2Fproject/merge_requests"}, nil, "refused", "grammar"},
		{[]string{"glab", "api", "--hostname", "gitlab.example.test", "projects"}, nil, "refused", "grammar"},
	}
	for _, c := range cases {
		res := e.simulate(alex, e.tenant, admin.SimulateInput{Args: c.args, Hints: c.hints, Profile: "bug-analysis"})
		if res.Decision != c.decision || res.DecisionSource != c.source {
			t.Errorf("%q %v: %s %s (%s), want %s %s", c.args, c.hints, res.Decision, res.DecisionSource, res.DecisionReason, c.decision, c.source)
		}
		if c.decision == "allow" && (!res.WouldRun || res.ProfileID == nil || res.WhitelistEntryID == nil) {
			t.Errorf("%q: %+v", c.args, res)
		}
	}
	// Without the profile the tenant's wider whitelist applies: the
	// profile is what narrows it to one group.
	if res := e.simulate(alex, e.tenant, admin.SimulateInput{Args: []string{"glab", "mr", "list", "--repo", "other/project"}}); res.Decision != "allow" {
		t.Errorf("without the profile: %+v", res)
	}
	// What the profile shows its readers.
	var view admin.ProfileView
	var list struct {
		Items []admin.ProfileView `json:"items"`
	}
	_ = json.Unmarshal(e.apiOK(alex, 200, "GET", tp+"/profiles", nil), &list)
	for _, p := range list.Items {
		if p.Name == "bug-analysis" {
			_ = json.Unmarshal(e.apiOK(alex, 200, "GET", "/platform/profiles/"+p.ID, nil), &view)
		}
	}
	if len(view.Rules) != 4 || len(view.Whitelist) != 2 {
		t.Errorf("profile view %+v", view)
	}
}

// TestPolicyFileImportNeverWidens checks that a pack whose entries list
// different targets is not imported at all, because merging them into one
// tenant whitelist would let each entry's commands reach the other's
// targets, while a pack whose entries agree is imported as before.
func TestPolicyFileImportNeverWidens(t *testing.T) {
	t.Parallel()
	const pol = `schema: tg-policy/v0
allow:
  - pack: fake
    commands: ["echo"]
    targets: {repository: ["a/b", "g/*"]}
  - pack: fake
    commands: ["show"]
    targets: {repository: ["g/*", "a/b", "a/b"]}
  - pack: glab
    commands: ["mr list"]
    targets: {repository: ["group/one"]}
  - pack: glab
    commands: ["ci status"]
    targets: {repository: ["group/two"]}
`
	e := newEnvWith(t, envOptions{glab: true}, fakebackend.PackOptions{}, pol)
	r := e.exec("fake", "echo", "-R", "a/b")
	if r.ExitCode != 0 || !strings.Contains(messages(r), "nothing was imported for pack glab, whose entries list different targets") ||
		!strings.Contains(messages(r), "tg admin policy") {
		t.Fatalf("notice: %+v", r)
	}
	set := e.current(e.tenant)
	for _, ru := range set.Rules {
		if ru.PackID == "glab" {
			t.Errorf("a glab rule was imported: %+v", ru)
		}
	}
	for _, w := range set.Whitelist {
		if w.PackID == "glab" {
			t.Errorf("a glab whitelist entry was imported: %+v", w)
		}
	}
	if len(set.Rules) != 2 || len(set.Whitelist) != 2 {
		t.Errorf("fake's rules and whitelist: %d rules, %d entries", len(set.Rules), len(set.Whitelist))
	}
	err := e.core.DB().Read(context.Background(), func(tx storage.Tx) error {
		cmds, err := tx.Platform().ListCommands(storage.CommandFilter{PackID: "glab"})
		for _, c := range cmds {
			if c.ReviewState == storage.ReviewReviewed {
				t.Errorf("glab %s was marked reviewed", c.Path)
			}
		}
		if err != nil {
			return err
		}
		ss, err := tx.Tenant(e.tenant).ListCommandSettings("glab")
		if len(ss) != 0 {
			t.Errorf("glab commands were enabled: %+v", ss)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestPolicyFileImportOfNothing(t *testing.T) {
	t.Parallel()
	// An entry with no targets differs from one with targets.
	const pol = `schema: tg-policy/v0
allow:
  - pack: fake
    commands: ["echo"]
    targets: {repository: ["a/b"]}
  - pack: fake
    commands: ["show"]
`
	e := newEnv(t, fakebackend.PackOptions{}, pol)
	r := e.exec("fake", "echo", "-R", "a/b")
	if r.ExitCode != wire.ExitDenied || !strings.Contains(messages(r), "policy.yaml was not imported into tenant alex.tester; nothing was imported for pack fake") {
		t.Fatalf("%+v", r)
	}
	if set := e.current(e.tenant); set != nil {
		t.Errorf("a policy was created: %+v", set.Version)
	}
	if n := auditActions(t, e)[storage.ActionPolicyImport]; n != 1 {
		t.Errorf("%d policy.import events, want 1 (marking the file handled)", n)
	}
}

// TestUpgradeFromPolicyFile builds a database as the core left it before
// the policy tables (schema
// version 1, a person, their individual tenant, environments, an execution
// and a chained audit trail), puts a policy.yaml beside it, and
// starts a core on it: the migration applies, the platform's first
// policy is created once, the file is imported once, old rows are kept and
// the audit chain still verifies. A second start changes none of it.
func TestUpgradeFromPolicyFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	packs := filepath.Join(dir, "packs")
	if err := fakebackend.WritePack(packs, fakebackend.PackOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := fakebackend.WriteConfig(dir, packs); err != nil {
		t.Fatal(err)
	}
	if err := fakebackend.WritePolicy(dir, fakebackend.AllowAll); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dir, state.DBFile)
	old, err := sqlite.OpenUpTo(dbPath, 1)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := old.SchemaVersion(context.Background()); v != 1 {
		t.Fatalf("schema version %d, want 1", v)
	}
	old.Close()
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	at := storage.FormatTime(now)
	personID, tenantID, execID := ids.New(), ids.New(), ids.New()
	stmts := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO tenant (id, kind, name, status, created_at) VALUES (?, 'individual', ?, 'active', ?)`, []any{tenantID, alex.DisplayName, at}},
		{`INSERT INTO person (id, display_name, external_id, is_platform_admin, status, default_tenant_id) VALUES (?, ?, ?, 1, 'active', ?)`,
			[]any{personID, alex.DisplayName, alex.ExternalID, tenantID}},
		{`INSERT INTO membership (person_id, tenant_id, role, since) VALUES (?, ?, 'admin', ?)`, []any{personID, tenantID, at}},
		{`INSERT INTO execution (id, tenant_id, person_id, trace_id, pack_id, decision, decision_source, policy_version_id, rule_id, decision_reason, status, started_at, gateway_ms)
VALUES (?, ?, ?, 't', 'fake', 'allow', 'policy', 'sha256:0123456789ab', 'fake-all', 'allowed by fake-all', 'ok', ?, 3)`, []any{execID, tenantID, personID, at}},
	}
	for _, name := range []string{"dev", "sit", "uat", "prod"} {
		stmts = append(stmts, struct {
			q    string
			args []any
		}{`INSERT INTO environment (id, name, is_production) VALUES (?, ?, ?)`, []any{ids.New(), name, name == "prod"}})
	}
	var last *storage.AuditEvent
	for _, action := range []string{storage.ActionPersonCreate, storage.ActionTenantCreate} {
		ev := &storage.AuditEvent{ID: ids.New(), ActorPersonID: personID, Action: action, ObjectKind: "x", ObjectID: "x",
			After: json.RawMessage(`{"stage":3}`), Reason: "first start of the local core", At: now}
		storage.ChainAudit(ev, last)
		last = ev
		stmts = append(stmts, struct {
			q    string
			args []any
		}{`INSERT INTO audit_event (seq, id, tenant_id, actor_person_id, action, object_kind, object_id, before, after, reason, at, prev_hash, hash)
VALUES (?, ?, NULL, ?, ?, ?, ?, NULL, ?, ?, ?, ?, ?)`, []any{ev.Seq, ev.ID, personID, ev.Action, ev.ObjectKind, ev.ObjectID, string(ev.After), ev.Reason,
			storage.FormatTime(ev.At), ev.PrevHash, ev.Hash}})
	}
	for _, s := range stmts {
		if _, err := raw.Exec(s.q, s.args...); err != nil {
			raw.Close()
			t.Fatalf("%s: %v", s.q, err)
		}
	}
	raw.Close()

	e := &env{t: t, dir: dir, packs: packs}
	e.start(nil)
	e.tenant = tenantID
	if e.core.LocalPerson().ID != personID {
		t.Fatalf("a new person was created: %s", e.core.LocalPerson().ID)
	}
	e.conn = e.addConnection(tenantID, fakebackend.Host, "")
	r := e.exec("fake", "echo", "-R", "a/b")
	if r.ExitCode != 0 || !strings.Contains(messages(r), "imported policy.yaml into tenant alex.tester as its policy version 1") {
		t.Fatalf("first command after the import: %+v", r)
	}
	if v, _ := e.core.DB().SchemaVersion(context.Background()); v != sqlite.Latest() {
		t.Errorf("schema version %d after the upgrade", v)
	}
	plat := e.current("")
	if plat == nil || plat.Version.Number != 1 || len(plat.Rules) != 1 || plat.Rules[0].CommandPattern != "*" || plat.Rules[0].PackID != "fake" {
		t.Fatalf("platform policy after the upgrade: %+v", plat)
	}
	if ten := e.current(tenantID); ten == nil || ten.Version.Number != 1 {
		t.Fatalf("tenant policy after the upgrade: %+v", ten)
	}
	recs := e.records()
	if len(recs) != 2 || recs[0].ID != execID || recs[0].RuleID != "fake-all" {
		t.Errorf("executions after the upgrade: %+v", recs)
	}
	verify := func() {
		t.Helper()
		err := e.core.DB().Read(context.Background(), func(tx storage.Tx) error {
			res, err := storage.VerifyAudit(tx.Platform())
			if err == nil && !res.OK {
				t.Errorf("audit chain after the upgrade: %+v", res)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	verify()
	creates := auditActions(t, e)[storage.ActionPolicyCreate]
	if creates != 2 { // the platform's and the tenant's
		t.Errorf("%d policy.create events, want 2", creates)
	}
	// A second start: no second platform policy, no second import.
	cfg, err := config.Load(filepath.Join(dir, state.ConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	c2, err := New(Options{StateDir: dir, Config: cfg, LocalUser: alex})
	if err != nil {
		t.Fatal(err)
	}
	c2.Close()
	if p := e.current(""); p.Version.ID != plat.Version.ID {
		t.Errorf("the second start made a new platform version: %+v", p.Version)
	}
	a := auditActions(t, e)
	if a[storage.ActionPolicyCreate] != creates || a[storage.ActionPolicyImport] != 1 {
		t.Errorf("events after a second start: %v", a)
	}
	verify()
}

// TestProfileNamesCannotShadow checks that a tenant profile cannot take a
// platform profile's name, which would replace it for the tenant's members
// (names resolve among the tenant's own first), nor the reverse.
func TestProfileNamesCannotShadow(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	e := w.e
	e.apiOK(alex, 201, "POST", "/platform/profiles", map[string]string{"name": "bug-analysis", "reason": reason("the platform profile")})
	e.apiCode(blair, 409, "name_taken", "POST", "/tenants/"+w.team+"/profiles", map[string]string{"name": "bug-analysis", "reason": reason("shadow it")})
	e.apiOK(drew, 201, "POST", "/tenants/"+w.drewTenant+"/profiles", map[string]string{"name": "drew-tools", "reason": reason("a tenant profile")})
	e.apiCode(alex, 409, "name_taken", "POST", "/platform/profiles", map[string]string{"name": "drew-tools", "reason": reason("take a tenant's name")})
	// Two tenants may use the same name; each sees only its own.
	e.apiOK(blair, 201, "POST", "/tenants/"+w.team+"/profiles", map[string]string{"name": "drew-tools", "reason": reason("the same name in another tenant")})
	// The member's TG_PROFILE still reaches the platform profile.
	r := e.callAs(casey, wire.PathExec, wire.ExecRequest{Args: []string{"fake", "echo", "-R", "a/b"}, Tenant: w.team, Profile: "bug-analysis"})
	recs := e.recordsOf(w.team)
	if rec := recs[len(recs)-1]; rec.DecisionSource == execlog.SourceGateway {
		t.Errorf("the platform profile was not found: %+v %+v", r, rec)
	}
}

// setupGlab gives alex's tenant a glab connection on the copied pack (the
// fake backend underneath), reviews and enables its read commands
// (twenty-four, with D137's four, D138's three templated ones and D156's
// six reads and seven templated ones; mr create is the one write), and
// writes a tenant policy that allows every glab command on group/* and
// other/* and the group "group".
func setupGlab(t *testing.T, e *env) {
	t.Helper()
	setupGlabOn(t, e, "gitlab.example.test")
}

// setupGlabOn is setupGlab with the connection on the given host.
func setupGlabOn(t *testing.T, e *env, host string) {
	t.Helper()
	ps := e.core.byID["glab"]
	if ps == nil || ps.view().grammar == nil || e.hostVersion("glab") == "" {
		t.Fatalf("the glab copy did not load: %+v", ps)
	}
	tp := "/tenants/" + e.tenant
	conn := &storage.Connection{ID: ids.New(), PackID: "glab", Name: "glab", UpstreamURL: host, BackendVersionID: e.hostVersion("glab"),
		Status: storage.StatusActive, LastHealthStatus: storage.HealthNotChecked, CreatedAt: time.Now()}
	e.write(func(tx storage.Tx) error {
		ts := tx.Tenant(e.tenant)
		cred := &storage.CredentialRef{ID: ids.New(), Provider: storage.ProviderHost, Locator: "host"}
		if err := ts.InsertCredentialRef(cred); err != nil {
			return err
		}
		conn.CredentialRefID = cred.ID
		return ts.InsertConnection(conn)
	})
	var cmds struct {
		Items []struct{ ID, Path string } `json:"items"`
	}
	_ = json.Unmarshal(e.apiOK(alex, 200, "GET", tp+"/commands?pack_id=glab&limit=100", nil), &cmds)
	if len(cmds.Items) != 25 {
		t.Fatalf("glab commands: %+v", cmds.Items)
	}
	for _, c := range cmds.Items {
		e.apiOK(alex, 200, "POST", "/commands/"+c.ID+"/review", map[string]string{"reason": reason("glab read reviewed")})
		if c.Path == "mr create" {
			// The one write: enabled only by a test that
			// turns glab's writes on (TestGlabMrCreate).
			continue
		}
		e.apiOK(alex, 200, "PUT", tp+"/command-settings/glab/"+strings.ReplaceAll(c.Path, " ", "%20"), map[string]any{"enabled": true, "reason": reason("enable glab read")})
	}
	e.apiOK(alex, 201, "POST", tp+"/policy/rules", ruleBody("allow", "glab", "*"))
	for _, p := range []string{"group/*", "other/*"} {
		e.apiOK(alex, 201, "POST", tp+"/policy/whitelist", map[string]any{"pack_id": "glab", "target_kind": "repository", "pattern": p, "reason": reason("tenant reach")})
	}
	e.apiOK(alex, 201, "POST", tp+"/policy/whitelist", map[string]any{"pack_id": "glab", "target_kind": "group", "pattern": "group", "reason": reason("tenant reach")})
}

// setupBugAnalysis writes's bug-analysis profile for GitLab, owned by
// the platform: merge requests, issues, pipelines and repo view, in one
// group.
func setupBugAnalysis(e *env) {
	e.apiOK(alex, 201, "POST", "/platform/profiles", map[string]string{"name": "bug-analysis",
		"description": "Read merge requests, issues, pipelines and files in one group", "reason": reason("the bug-analysis profile")})
	for _, pat := range []string{"mr *", "issue *", "ci *", "repo view"} {
		e.apiOK(alex, 201, "POST", "/platform/policy/rules", ruleBody("allow", "glab", pat, "subject_kind", "profile", "subject_id", "bug-analysis"))
	}
	e.apiOK(alex, 201, "POST", "/platform/policy/whitelist", map[string]any{"pack_id": "glab", "target_kind": "repository", "pattern": "group/*", "subject_kind": "profile", "subject_id": "bug-analysis", "reason": reason("one group")})
	e.apiOK(alex, 201, "POST", "/platform/policy/whitelist", map[string]any{"pack_id": "glab", "target_kind": "group", "pattern": "group", "subject_kind": "profile", "subject_id": "bug-analysis", "reason": reason("one group")})
}
