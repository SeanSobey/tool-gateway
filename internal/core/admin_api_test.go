package core

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

var (
	casey = &LocalUser{ExternalID: "uid-3003", DisplayName: "casey.tester"}
	drew  = &LocalUser{ExternalID: "uid-3004", DisplayName: "drew.tester"}
)

// api sends an admin API request as a person and returns the status, the
// error code (if any) and the body.
func (e *env) api(who *LocalUser, method, path string, body any) (int, string, []byte) {
	e.t.Helper()
	text := ""
	if body != nil {
		data, _ := json.Marshal(body)
		text = string(data)
	}
	resp, data := e.request(method, admin.Base+path, text, func(r *http.Request) {
		r.Header.Set(personHeader, who.ExternalID)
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

func denied(status int, code string) bool {
	return status == http.StatusUnauthorized || status == http.StatusForbidden || (status == http.StatusNotFound && code == "tenant_not_found")
}

// world is a set of people and tenants for the admin tests: alex is
// platform administrator; team is administered by blair with casey as a
// member; drew has only an individual tenant, with its own connection and
// execution.
type world struct {
	e                  *env
	team, drewTenant   string
	blairP, caseyP     *storage.Person
	drewP              *storage.Person
	teamConn, drewConn *storage.Connection
	teamExec, drewExec string
}

func newWorld(t *testing.T) *world {
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	w := &world{e: e}
	w.blairP, _ = e.addPerson(blair)
	w.caseyP, _ = e.addPerson(casey)
	w.drewP, w.drewTenant = e.addPerson(drew)
	w.team = e.addTenant("team-t", map[string]string{w.blairP.ID: storage.RoleAdmin, w.caseyP.ID: storage.RoleMember})
	w.teamConn = e.addConnection(w.team, "team.example.test", "")
	w.drewConn = e.addConnection(w.drewTenant, "drew.example.test", "")
	e.grant(w.team, fakebackend.AllowAll)
	e.grant(w.drewTenant, fakebackend.AllowAll)
	r := e.callAs(casey, wire.PathExec, wire.ExecRequest{Args: []string{"fake", "echo", "-R", "a/b"}, Tenant: w.team})
	if r.ExitCode != 0 {
		t.Fatalf("seed run in team: %+v", r)
	}
	w.teamExec = r.ID
	r = e.callAs(drew, wire.PathExec, wire.ExecRequest{Args: []string{"fake", "echo", "-R", "a/b"}})
	if r.ExitCode != 0 {
		t.Fatalf("seed run for drew: %+v", r)
	}
	w.drewExec = r.ID
	return w
}

// TestAdminRoleTable checks every admin route against every role. The
// expectations are one table; a route the API serves that is missing from
// it fails the test, so a new endpoint cannot ship without a decided rule.
func TestAdminRoleTable(t *testing.T) {
	w := newWorld(t)
	e := w.e
	type roleCase struct {
		who  *LocalUser
		name string
	}
	roles := []roleCase{{drew, "outsider"}, {casey, "member"}, {blair, "tenant-admin"}, {alex, "platform-admin"}}
	// The member the remove route ends: not casey, who must stay a member.
	leaver, _ := e.addPerson(&LocalUser{ExternalID: "uid-3009", DisplayName: "leaver.tester"})
	e.write(func(tx storage.Tx) error {
		return tx.Tenant(w.team).AddMembership(&storage.Membership{PersonID: leaver.ID, Role: storage.RoleMember, Since: time.Now()})
	})
	// allowed[i] follows roles: outsider, member, tenant admin, platform admin.
	expect := map[string][4]bool{
		"GET /tenants":                                                  {true, true, true, true},
		"GET /tenants/{tenant_id}/people":                               {false, true, true, true},
		"GET /tenants/{tenant_id}/commands":                             {false, true, true, true},
		"GET /tenants/{tenant_id}/executions":                           {false, true, true, true},
		"GET /tenants/{tenant_id}/executions/{execution_id}":            {false, true, true, true},
		"GET /tenants/{tenant_id}/integrations":                         {false, true, true, true},
		"GET /me":                                                       {true, true, true, true},
		"PUT /me/default-tenant":                                        {true, true, true, true},
		"POST /tenants":                                                 {false, false, false, true},
		"GET /tenants/{tenant_id}":                                      {false, true, true, true},
		"POST /tenants/{tenant_id}/people":                              {false, false, true, true},
		"POST /tenants/{tenant_id}/people/{person_id}/remove":           {false, false, true, true},
		"GET /tenants/{tenant_id}/connections":                          {false, true, true, true},
		"POST /tenants/{tenant_id}/connections":                         {false, false, true, true},
		"GET /tenants/{tenant_id}/connections/{connection_id}":          {false, true, true, true},
		"PATCH /tenants/{tenant_id}/connections/{connection_id}":        {false, false, true, true},
		"POST /tenants/{tenant_id}/connections/{connection_id}/disable": {false, false, true, true},
		"GET /tenants/{tenant_id}/audit-events":                         {false, true, true, true},
		"GET /audit-events":                                             {false, false, false, true},
		"GET /audit-events/verify":                                      {false, false, false, true},

		"PUT /tenants/{tenant_id}/command-settings/{pack_id}/{command_path}": {false, false, true, true},
		"POST /commands/{command_id}/review":                                 {false, false, false, true},
		"GET /policies":                                                      {false, false, false, true},
		"GET /platform/policy":                                               {false, false, false, true},
		"GET /platform/policy/versions":                                      {false, false, false, true},
		"GET /platform/policy/versions/{number}":                             {false, false, false, true},
		"POST /platform/policy/rules":                                        {false, false, false, true},
		"POST /platform/policy/rules/{rule_id}/remove":                       {false, false, false, true},
		"POST /platform/policy/whitelist":                                    {false, false, false, true},
		"POST /platform/policy/whitelist/{entry_id}/remove":                  {false, false, false, true},
		"POST /platform/policy/rollback":                                     {false, false, false, true},
		"GET /platform/profiles":                                             {false, false, false, true},
		"POST /platform/profiles":                                            {false, false, false, true},
		"GET /platform/profiles/{profile_id}":                                {false, false, false, true},
		"POST /platform/profiles/{profile_id}/disable":                       {false, false, false, true},
		"GET /tenants/{tenant_id}/policy":                                    {false, true, true, true},
		"GET /tenants/{tenant_id}/policy/versions":                           {false, true, true, true},
		"GET /tenants/{tenant_id}/policy/versions/{number}":                  {false, true, true, true},
		"POST /tenants/{tenant_id}/policy/rules":                             {false, false, true, true},
		"POST /tenants/{tenant_id}/policy/rules/{rule_id}/remove":            {false, false, true, true},
		"POST /tenants/{tenant_id}/policy/whitelist":                         {false, false, true, true},
		"POST /tenants/{tenant_id}/policy/whitelist/{entry_id}/remove":       {false, false, true, true},
		"POST /tenants/{tenant_id}/policy/rollback":                          {false, false, true, true},
		"GET /tenants/{tenant_id}/profiles":                                  {false, true, true, true},
		"POST /tenants/{tenant_id}/profiles":                                 {false, false, true, true},
		"GET /tenants/{tenant_id}/profiles/{profile_id}":                     {false, true, true, true},
		"POST /tenants/{tenant_id}/profiles/{profile_id}/disable":            {false, false, true, true},
		"POST /tenants/{tenant_id}/policy-test":                              {false, true, true, true},
		"PUT /me/default-profile":                                            {true, true, true, true},

		"POST /tenants/{tenant_id}/scopes":                       {false, true, true, true},
		"GET /tenants/{tenant_id}/scopes":                        {false, true, true, true},
		"GET /tenants/{tenant_id}/scopes/{scope_id}":             {false, true, true, true},
		"POST /tenants/{tenant_id}/scopes/{scope_id}/revoke":     {false, true, true, true},
		"POST /tenants/{tenant_id}/sessions/{session_id}/revoke": {false, true, true, true},

		// The exchange takes no token: with one, every role is refused
		// (400 token_not_accepted, checked below).
		"POST /auth/exchange":                              {false, false, false, false},
		"GET /tenants/{tenant_id}/dashboard":               {false, true, true, true},
		"PUT /tenants/{tenant_id}/people/{person_id}/role": {false, false, true, true},

		// Credential references. Members list them; administrators
		// change them. No route returns a secret.
		"GET /tenants/{tenant_id}/credentials":                                    {false, true, true, true},
		"POST /tenants/{tenant_id}/credentials":                                   {false, false, true, true},
		"PUT /tenants/{tenant_id}/credentials/{credential_id}/secrets/{variable}": {false, false, true, true},
		"POST /tenants/{tenant_id}/credentials/{credential_id}/remove":            {false, false, true, true},

		// D58: the caller's own reads. Every person may call them; each
		// answers only for the caller, in the caller's default tenant here:
		// the member's and the tenant administrator's own tenants have no
		// policy, so describing fake echo is refused to them
		// (command_not_allowed), which is the narrowing, not the route rule.
		"GET /me/caller":  {true, true, true, true},
		"GET /me/catalog": {true, true, true, true},
		"GET /me/catalog/{pack_id}/{command_path}": {true, false, false, true},
		"POST /me/simulate":                        {true, true, true, true},
		"GET /me/executions":                       {true, true, true, true},
		"GET /me/policy":                           {true, true, true, true},
		"GET /me/scopes":                           {true, true, true, true},

		// D153: approvals. Every person may call them; each answers only
		// for requests the caller made or administers (an unknown id here:
		// 404 approval_not_found, past the rule).
		"GET /me/approvals":                        {true, true, true, true},
		"GET /me/approvals/{approval_id}":          {true, true, true, true},
		"POST /me/approvals/{approval_id}/approve": {true, true, true, true},
		"POST /me/approvals/{approval_id}/reject":  {true, true, true, true},

		// The tool store's one route. This core has no lock file, so
		// the platform administrator gets 409 no_lock_file, past the rule.
		"POST /platform/tools/sync": {false, false, false, true},

		// D103 to D110: the export's status, platform administrators only.
		"GET /platform/export/status": {false, false, false, true},

		// Onboarding. Members read the status; administrators plan,
		// apply, rotate, list targets and verify. The fake pack here has
		// no onboarding block, so past the rule the answer is 422.
		"GET /tenants/{tenant_id}/onboarding":          {false, true, true, true},
		"POST /tenants/{tenant_id}/onboarding/plan":    {false, false, true, true},
		"POST /tenants/{tenant_id}/onboarding/apply":   {false, false, true, true},
		"POST /tenants/{tenant_id}/onboarding/rotate":  {false, false, true, true},
		"POST /tenants/{tenant_id}/onboarding/targets": {false, false, true, true},
		"POST /tenants/{tenant_id}/onboarding/verify":  {false, false, true, true},

		// Team policy bundles, tenant administrators only (D79). Past
		// the rule the plan and the import refuse this body's bundle (422).
		"GET /tenants/{tenant_id}/policy/export":       {false, false, true, true},
		"POST /tenants/{tenant_id}/policy/import-plan": {false, false, true, true},
		"POST /tenants/{tenant_id}/policy/import":      {false, false, true, true},

		// D81 to D83: anyone signed in lists the environments; only a
		// platform administrator changes them (here the sit environment,
		// which nothing uses, so the platform administrator's retire goes
		// through and the routes after it answer 409 environment_retired).
		"GET /environments":                              {true, true, true, true},
		"POST /environments":                             {false, false, false, true},
		"POST /environments/{environment_id}/label":      {false, false, false, true},
		"POST /environments/{environment_id}/describe":   {false, false, false, true},
		"POST /environments/{environment_id}/production": {false, false, false, true},
		"POST /environments/{environment_id}/move":       {false, false, false, true},
		"POST /environments/{environment_id}/retire":     {false, false, false, true},
	}
	sit := e.envID(e.tenant, "sit")
	// Objects the new routes name: the team's and the platform's.
	teamSet, platSet := e.current(w.team), e.current("")
	teamProfile := &storage.Profile{ID: ids.New(), Name: "team-profile", Status: storage.StatusActive, CreatedAt: time.Now()}
	platProfile := &storage.Profile{ID: ids.New(), Name: "platform-profile", Status: storage.StatusActive, CreatedAt: time.Now()}
	e.write(func(tx storage.Tx) error {
		if err := tx.Tenant(w.team).InsertProfile(teamProfile); err != nil {
			return err
		}
		return tx.Platform().PlatformPolicy().InsertProfile(platProfile)
	})
	var echoCmd *storage.Command
	_ = e.core.DB().Read(context.Background(), func(tx storage.Tx) (err error) {
		echoCmd, err = tx.Platform().FindCommand("fake", "echo")
		return err
	})
	noSuchID := ids.New()
	ownTenant := map[string]string{"outsider": w.drewTenant, "member": w.team, "tenant-admin": w.team, "platform-admin": e.tenant}
	routes := e.core.admin.Routes()
	if len(routes) != len(expect) {
		t.Errorf("the API serves %d routes and the table has %d", len(routes), len(expect))
	}
	for _, rt := range routes {
		key := rt.Method + " " + rt.Pattern
		want, ok := expect[key]
		if !ok {
			t.Errorf("route %s has no entry in the role table", key)
			continue
		}
		if rt.Rule == admin.RuleNone {
			t.Errorf("route %s has no rule", key)
		}
		for i, rc := range roles {
			set, profile := teamSet, teamProfile
			if strings.HasPrefix(rt.Pattern, "/platform/") {
				set, profile = platSet, platProfile
			}
			path := strings.NewReplacer("{tenant_id}", w.team, "{execution_id}", w.teamExec, "{connection_id}", w.teamConn.ID,
				"{person_id}", leaver.ID, "{pack_id}", "fake", "{command_path}", "echo", "{command_id}", echoCmd.ID, "{number}", "1",
				"{rule_id}", set.Rules[0].ID, "{entry_id}", firstEntry(set), "{profile_id}", profile.ID,
				"{scope_id}", noSuchID, "{session_id}", noSuchID, "{credential_id}", noSuchID, "{variable}", "API_KEY", "{environment_id}", sit).Replace(rt.Pattern)
			var body any
			reason := "role table test for " + rc.name
			switch key {
			case "PUT /me/default-tenant":
				body = map[string]string{"tenant": ownTenant[rc.name]}
			case "POST /tenants":
				body = map[string]string{"kind": "team", "name": "new-" + rc.name, "reason": reason}
			case "POST /tenants/{tenant_id}/people":
				body = map[string]string{"external_id": "uid-new-" + rc.name, "display_name": "new person", "reason": reason}
			case "POST /tenants/{tenant_id}/connections":
				body = map[string]string{"pack_id": "fake", "name": "c-" + rc.name, "upstream_url": "x.example.test", "reason": reason}
			case "PATCH /tenants/{tenant_id}/connections/{connection_id}":
				body = map[string]string{"name": "renamed-" + rc.name, "reason": reason}
			case "PUT /tenants/{tenant_id}/command-settings/{pack_id}/{command_path}":
				body = map[string]any{"enabled": false, "reason": reason}
			case "POST /platform/policy/rules", "POST /tenants/{tenant_id}/policy/rules":
				body = map[string]string{"effect": "deny", "pack_id": "fake", "command_pattern": "push", "reason": reason}
			case "POST /platform/policy/whitelist", "POST /tenants/{tenant_id}/policy/whitelist":
				body = map[string]string{"pack_id": "fake", "target_kind": "repository", "pattern": "r/" + rc.name, "reason": reason}
			case "POST /platform/policy/rollback", "POST /tenants/{tenant_id}/policy/rollback":
				body = map[string]any{"version": 1, "reason": reason}
			case "POST /platform/profiles", "POST /tenants/{tenant_id}/profiles":
				body = map[string]string{"name": "p-" + rc.name, "reason": reason}
			case "POST /tenants/{tenant_id}/policy-test", "POST /me/simulate":
				body = map[string]any{"args": []string{"fake", "echo", "-R", "a/b"}}
			case "POST /tenants/{tenant_id}/scopes":
				body = map[string]any{"commands": []map[string]string{{"pack": "fake", "command_pattern": "echo"}}}
			case "PUT /me/default-profile":
				body = map[string]string{"profile": ""}
			case "PUT /tenants/{tenant_id}/people/{person_id}/role":
				body = map[string]string{"role": "admin", "reason": reason}
			case "POST /auth/exchange":
				body = map[string]string{"code": "tg_code_" + strings.Repeat("0", 64)}
			case "POST /tenants/{tenant_id}/credentials":
				body = map[string]any{"provider": "env_file", "file": filepath.Join(e.dir, "role-test.env"), "variables": []string{"API_KEY"}, "reason": reason}
			case "PUT /tenants/{tenant_id}/credentials/{credential_id}/secrets/{variable}":
				body = map[string]string{"value": "role-table-value", "reason": reason}
			case "POST /tenants/{tenant_id}/onboarding/plan", "POST /tenants/{tenant_id}/onboarding/verify":
				body = map[string]string{"pack_id": "fake"}
			case "POST /tenants/{tenant_id}/onboarding/apply":
				body = map[string]string{"pack_id": "fake", "host": "x.example.test", "via": "cli", "reason": reason}
			case "POST /tenants/{tenant_id}/onboarding/rotate":
				body = map[string]string{"pack_id": "fake", "reason": reason}
			case "POST /tenants/{tenant_id}/onboarding/targets":
				body = map[string]string{"pack_id": "fake", "kind": "repository"}
			case "POST /tenants/{tenant_id}/policy/import-plan", "POST /tenants/{tenant_id}/policy/import":
				body = map[string]string{"bundle": "schema: tg-team-policy/v1\n"}
			case "POST /environments":
				body = map[string]string{"label": "env-" + rc.name, "reason": reason}
			case "POST /environments/{environment_id}/label":
				body = map[string]string{"label": "sit-" + rc.name, "reason": reason}
			case "POST /environments/{environment_id}/describe":
				body = map[string]string{"description": "described by " + rc.name, "reason": reason}
			case "POST /environments/{environment_id}/production":
				body = map[string]any{"is_production": true, "reason": reason}
			case "POST /environments/{environment_id}/move":
				body = map[string]any{"position": 1, "reason": reason}
			default:
				if rt.Method != "GET" {
					body = map[string]string{"reason": reason}
				}
			}
			status, code, data := e.api(rc.who, rt.Method, path, body)
			if key == "POST /auth/exchange" {
				if status != http.StatusBadRequest || code != "token_not_accepted" {
					t.Errorf("%s as %s with a session token: %d %s", key, rc.name, status, code)
				}
				continue
			}
			if got := !denied(status, code); got != want[i] {
				t.Errorf("%s as %s: status %d %s, allowed %t, want %t: %s", key, rc.name, status, code, got, want[i], data)
			}
			if status >= 500 {
				t.Errorf("%s as %s: status %d: %s", key, rc.name, status, data)
			}
		}
	}
	// Unknown paths and methods.
	if status, _, _ := e.api(alex, "GET", "/nothing", nil); status != http.StatusNotFound {
		t.Errorf("unknown path: %d", status)
	}
	if status, _, _ := e.api(alex, "DELETE", "/tenants/"+w.team, nil); status != http.StatusMethodNotAllowed {
		t.Errorf("unknown method: %d", status)
	}
	// An unknown person is refused everywhere.
	stranger := &LocalUser{ExternalID: "uid-unknown", DisplayName: "nobody"}
	if status, _, _ := e.api(stranger, "GET", "/me", nil); status != http.StatusUnauthorized {
		t.Errorf("stranger: %d", status)
	}
}

// TestAdminTenantIsolation checks that a member, and an administrator, of
// one tenant cannot list, read or change another tenant's connections,
// executions or members, by id or by listing.
func TestAdminTenantIsolation(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	e := w.e
	B := w.drewTenant
	A := w.team
	cases := []struct {
		who          *LocalUser
		method, path string
		body         any
		status       int
		code         string
	}{
		{casey, "GET", "/tenants/" + B, nil, 404, "tenant_not_found"},
		{casey, "GET", "/tenants/" + B + "/connections", nil, 404, "tenant_not_found"},
		{casey, "GET", "/tenants/" + B + "/connections/" + w.drewConn.ID, nil, 404, "tenant_not_found"},
		{casey, "GET", "/tenants/" + A + "/connections/" + w.drewConn.ID, nil, 404, "connection_not_found"},
		{casey, "GET", "/tenants/" + B + "/executions", nil, 404, "tenant_not_found"},
		{casey, "GET", "/tenants/" + A + "/executions/" + w.drewExec, nil, 404, "execution_not_found"},
		{casey, "GET", "/tenants/" + B + "/people", nil, 404, "tenant_not_found"},
		{casey, "GET", "/tenants/" + B + "/audit-events", nil, 404, "tenant_not_found"},
		{casey, "GET", "/tenants/" + B + "/integrations", nil, 404, "tenant_not_found"},
		{blair, "PATCH", "/tenants/" + B + "/connections/" + w.drewConn.ID, map[string]string{"upstream_url": "evil.example.test", "reason": "isolation test"}, 404, "tenant_not_found"},
		{blair, "PATCH", "/tenants/" + A + "/connections/" + w.drewConn.ID, map[string]string{"upstream_url": "evil.example.test", "reason": "isolation test"}, 404, "connection_not_found"},
		{blair, "POST", "/tenants/" + A + "/connections/" + w.drewConn.ID + "/disable", map[string]string{"reason": "isolation test"}, 404, "connection_not_found"},
		{blair, "POST", "/tenants/" + B + "/connections", map[string]string{"pack_id": "fake", "name": "x", "upstream_url": "x.example.test", "reason": "isolation test"}, 404, "tenant_not_found"},
		{blair, "POST", "/tenants/" + A + "/people/" + w.drewP.ID + "/remove", map[string]string{"reason": "isolation test"}, 404, "member_not_found"},
		{blair, "POST", "/tenants/" + B + "/people/" + w.drewP.ID + "/remove", map[string]string{"reason": "isolation test"}, 404, "tenant_not_found"},
		{blair, "POST", "/tenants/" + B + "/people", map[string]string{"external_id": "uid-x", "display_name": "x", "reason": "isolation test"}, 404, "tenant_not_found"},
		{blair, "GET", "/audit-events", nil, 403, "forbidden"},
		{casey, "PUT", "/me/default-tenant", map[string]string{"tenant": B}, 404, "tenant_not_found"},
	}
	for _, c := range cases {
		status, code, data := e.api(c.who, c.method, c.path, c.body)
		if status != c.status || code != c.code {
			t.Errorf("%s %s %s: %d %s, want %d %s: %s", c.who.DisplayName, c.method, c.path, status, code, c.status, c.code, data)
		}
		for _, secret := range []string{"drew.example.test", w.drewExec, drew.ExternalID} {
			if strings.Contains(string(data), secret) {
				t.Errorf("%s %s: the answer names %q", c.method, c.path, secret)
			}
		}
	}
	// Listings hold only the caller's tenant's rows.
	lists := map[string]string{
		"/tenants/" + A + "/connections":  w.drewConn.ID,
		"/tenants/" + A + "/executions":   w.drewExec,
		"/tenants/" + A + "/people":       w.drewP.ID,
		"/tenants/" + A + "/audit-events": B,
		"/tenants/" + A + "/integrations": w.drewConn.ID,
		"/tenants":                        B,
	}
	for path, other := range lists {
		status, _, data := e.api(casey, "GET", path, nil)
		if status != 200 || strings.Contains(string(data), other) {
			t.Errorf("casey GET %s: %d, holds another tenant's row: %t", path, status, strings.Contains(string(data), other))
		}
	}
	// Nothing of B changed.
	err := e.core.DB().Read(context.Background(), func(tx storage.Tx) error {
		c, err := tx.Tenant(B).GetConnection(w.drewConn.ID)
		if err != nil || c.UpstreamURL != "drew.example.test" || c.Status != storage.StatusActive {
			t.Errorf("drew's connection: %+v %v", c, err)
		}
		if _, err := tx.Tenant(B).Membership(w.drewP.ID); err != nil {
			t.Errorf("drew's membership: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func auditActions(t *testing.T, e *env) map[string]int {
	t.Helper()
	out := map[string]int{}
	err := e.core.DB().Read(context.Background(), func(tx storage.Tx) error {
		return tx.Platform().WalkAudit(func(a *storage.AuditEvent) error {
			out[a.Action]++
			if strings.TrimSpace(a.Reason) == "" {
				t.Errorf("audit event %d has no reason", a.Seq)
			}
			return nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestAdminChangesAreAudited makes every kind of change through the API
// and checks each wrote its audit event, in its tenant, and that the chain
// verifies.
func TestAdminChangesAreAudited(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	e := w.e
	before := auditActions(t, e)
	do := func(method, path string, body any, want int) []byte {
		t.Helper()
		status, code, data := e.api(alex, method, path, body)
		if status != want {
			t.Fatalf("%s %s: %d %s: %s", method, path, status, code, data)
		}
		return data
	}
	// A short reason is refused, and nothing is written.
	if status, code, _ := e.api(alex, "POST", "/tenants", map[string]string{"kind": "team", "name": "x", "reason": "short"}); status != 422 || code != "reason_required" {
		t.Errorf("short reason: %d %s", status, code)
	}
	var tenant storage.Tenant
	_ = json.Unmarshal(do("POST", "/tenants", map[string]string{"kind": "department", "name": "dept-one", "reason": "a department for the test"}, 201), &tenant)
	do("POST", "/tenants/"+tenant.ID+"/people", map[string]string{"external_id": "uid-5005", "display_name": "erin.tester", "role": "admin", "reason": "first admin of the department"}, 201)
	do("POST", "/tenants/"+tenant.ID+"/people", map[string]string{"external_id": casey.ExternalID, "reason": "casey joins the department"}, 201)
	do("POST", "/tenants/"+tenant.ID+"/people/"+w.caseyP.ID+"/remove", map[string]string{"reason": "casey leaves the department"}, 200)
	var conn struct{ ID string }
	_ = json.Unmarshal(do("POST", "/tenants/"+tenant.ID+"/connections", map[string]string{"pack_id": "fake", "name": "dept-fake", "upstream_url": "dept.example.test", "reason": "the department's connection"}, 201), &conn)
	do("PATCH", "/tenants/"+tenant.ID+"/connections/"+conn.ID, map[string]any{"upstream_url": "dept2.example.test", "require_exact_grammar": true, "reason": "moved to the new host"}, 200)
	do("POST", "/tenants/"+tenant.ID+"/connections/"+conn.ID+"/disable", map[string]string{"reason": "no longer needed"}, 200)
	do("PATCH", "/tenants/"+tenant.ID+"/connections/"+conn.ID, map[string]any{"status": "active", "reason": "needed again after all"}, 200)
	do("PUT", "/me/default-tenant", map[string]string{"tenant": w.team}, 404)   // alex is not a member of the team
	do("PUT", "/me/default-tenant", map[string]string{"tenant": e.tenant}, 200) // already the default: no change, no event

	after := auditActions(t, e)
	want := map[string]int{
		storage.ActionTenantCreate:      1,
		storage.ActionPersonCreate:      1,
		storage.ActionMembershipCreate:  2,
		storage.ActionMembershipEnd:     1,
		storage.ActionCredentialCreate:  1,
		storage.ActionConnectionCreate:  1,
		storage.ActionConnectionUpdate:  2,
		storage.ActionConnectionDisable: 1,
	}
	for action, n := range want {
		if after[action]-before[action] != n {
			t.Errorf("%s: %d new events, want %d", action, after[action]-before[action], n)
		}
	}
	total := 0
	for a, n := range after {
		total += n - before[a]
	}
	if total != 10 {
		t.Errorf("%d new audit events, want 10", total)
	}
	// The events are in the department's trail, with before and after.
	status, _, data := e.api(alex, "GET", "/tenants/"+tenant.ID+"/audit-events?limit=200", nil)
	var page struct {
		Items []struct {
			Action, Reason string
			Before, After  json.RawMessage
			TenantID       *string `json:"tenant_id"`
		}
	}
	if err := json.Unmarshal(data, &page); err != nil || status != 200 || len(page.Items) != 10 {
		t.Fatalf("department trail: %d %v %s", status, err, data)
	}
	for _, it := range page.Items {
		if it.TenantID == nil || *it.TenantID != tenant.ID {
			t.Errorf("event %s in tenant %v", it.Action, it.TenantID)
		}
		if it.Action == storage.ActionConnectionUpdate && (len(it.Before) == 0 || len(it.After) == 0) {
			t.Errorf("update without before and after: %+v", it)
		}
	}
	// The chain verifies through the API.
	status, _, data = e.api(alex, "GET", "/audit-events/verify", nil)
	var res storage.VerifyResult
	if err := json.Unmarshal(data, &res); err != nil || status != 200 || !res.OK {
		t.Errorf("verify: %d %s", status, data)
	}
	// Removing the last administrator is refused.
	var members struct {
		Items []struct{ ID, Role string }
	}
	_, _, data = e.api(alex, "GET", "/tenants/"+tenant.ID+"/people", nil)
	_ = json.Unmarshal(data, &members)
	for _, m := range members.Items {
		if m.Role == "admin" {
			if status, code, _ := e.api(alex, "POST", "/tenants/"+tenant.ID+"/people/"+m.ID+"/remove", map[string]string{"reason": "remove the last admin"}); status != 409 || code != "last_admin" {
				t.Errorf("last admin: %d %s", status, code)
			}
		}
	}
}

func TestAdminPagingAndFilters(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	for i := 0; i < 7; i++ {
		e.exec("fake", "echo", "-R", "a/b")
	}
	e.exec("fake", "nope")
	seen := map[string]bool{}
	path := "/tenants/" + e.tenant + "/executions?limit=3"
	pages := 0
	for {
		status, _, data := e.api(alex, "GET", path, nil)
		var p struct {
			Items      []struct{ ID string }
			NextCursor *string `json:"next_cursor"`
		}
		if err := json.Unmarshal(data, &p); err != nil || status != 200 {
			t.Fatalf("%d %s", status, data)
		}
		pages++
		for _, it := range p.Items {
			if seen[it.ID] {
				t.Errorf("%s seen twice", it.ID)
			}
			seen[it.ID] = true
		}
		if p.NextCursor == nil {
			break
		}
		path = "/tenants/" + e.tenant + "/executions?limit=3&cursor=" + *p.NextCursor
	}
	if len(seen) != 8 || pages != 3 {
		t.Errorf("%d executions over %d pages", len(seen), pages)
	}
	_, _, data := e.api(alex, "GET", "/tenants/"+e.tenant+"/executions?decision=refused", nil)
	if strings.Count(string(data), `"decision":"refused"`) != 1 || strings.Contains(string(data), `"decision":"allow"`) {
		t.Errorf("decision filter: %s", data)
	}
	if status, code, _ := e.api(alex, "GET", "/tenants/"+e.tenant+"/executions?cursor=!!", nil); status != 400 || code != "invalid_cursor" {
		t.Errorf("bad cursor: %d %s", status, code)
	}
	if status, _, _ := e.api(alex, "GET", "/tenants/"+e.tenant+"/executions?limit=500", nil); status != 400 {
		t.Errorf("big limit: %d", status)
	}
	// The import of policy.yaml reviewed and enabled the five reads it
	// allowed; the write stays new and has no setting.
	_, _, data = e.api(alex, "GET", "/tenants/"+e.tenant+"/commands?review_state=new&pack_id=fake&limit=200", nil)
	if strings.Count(string(data), `"review_state":"new"`) != 1 || !strings.Contains(string(data), `"setting":null`) || !strings.Contains(string(data), `"path":"push"`) {
		t.Errorf("new commands: %s", data)
	}
	_, _, data = e.api(alex, "GET", "/tenants/"+e.tenant+"/commands?review_state=reviewed&pack_id=fake&limit=200", nil)
	if strings.Count(string(data), `"review_state":"reviewed"`) != 5 || strings.Count(string(data), `"enabled":true`) != 5 {
		t.Errorf("reviewed commands: %s", data)
	}
}

// firstEntry is the id of a version's first whitelist entry, or a made-up
// id when it has none.
func firstEntry(set *storage.PolicySet) string {
	if len(set.Whitelist) == 0 {
		return ids.New()
	}
	return set.Whitelist[0].ID
}
