package core

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/credential"
	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/packtest"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/token"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Tests of what the threat model claims about non-read commands in every
// pack, the token each route takes, the HTTP size and shape limits, and the
// modes of the files a core writes. No real backend, store or network is
// used.

// flagged reports whether a command can never be enabled or run: it is not
// a read, or its normal output holds a credential.
func flagged(c *pack.Command) bool { return c.Operation != "read" || c.ExposesCredentials }

// TestNonReadCommandsEveryPack (threat model B5, C17) loads every
// pack in the repository's packs folder, unchanged, into one core, with the
// fake pack beside them. For every command in the catalog, a command that
// is not a read or prints a credential cannot be enabled (409
// operation_not_available, as architecture.md and api/openapi.yaml give it);
// every other command can. Then, with each pack allowed whole by the
// tenant's policy, the tenant's switch for the command set on in the
// database and a connection in place, an exec of each such command, built
// from an accepted case in its pack's own tests, is denied before anything
// runs: a write by the write class (D146: no pack's writes are on in this
// core), execute and deploy by the read-only rule, or as a command that
// prints a credential.
// The packs and their commands come from the packs folder, so a new pack,
// or a new command in one, is covered without editing this test; a flagged
// command with no accepted case in its pack's tests fails it.
//
// No executable of a repository pack is on PATH (PATH is the test's own
// folder, which holds only the fake), so no real backend can start.
func TestNonReadCommandsEveryPack(t *testing.T) {
	repo, err := pack.LoadDir(filepath.Join("..", "..", "packs"))
	if err != nil {
		t.Fatal(err)
	}
	if len(repo) == 0 {
		t.Fatal("no packs in the repository")
	}
	t.Setenv("PATH", binDir)
	dir := t.TempDir()
	packs := filepath.Join(dir, "packs")
	if err := fakebackend.WritePack(packs, fakebackend.PackOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, p := range repo {
		copyRepoPack(t, packs, p.ID, nil)
	}
	if err := fakebackend.WriteConfig(dir, packs); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, dir: dir, packs: packs}
	e.start(nil)
	e.tenant = e.core.LocalPerson().DefaultTenantID
	e.conn = e.addConnection(e.tenant, fakebackend.Host, "")
	tp := "/tenants/" + e.tenant

	// The twg pack's grammar holds reads only: no write
	// can be enabled, whatever its review, because none is in it.
	t.Run("twg reads only", func(t *testing.T) {
		var twg *pack.Pack
		for _, p := range repo {
			if p.ID == "twg" {
				twg = p
			}
		}
		if twg == nil {
			t.Fatal("no twg pack in the repository")
		}
		for _, g := range twg.Grammars {
			for _, c := range g.Grammar.Commands {
				if c.Operation != "read" {
					t.Errorf("twg %s (%s) is a %s operation", c.Path, g.File, c.Operation)
				}
			}
		}
	})

	// Every pack the core loaded, the repository's and the fake.
	packIDs := make([]string, 0, len(e.core.byID))
	for id := range e.core.byID {
		packIDs = append(packIDs, id)
	}
	sort.Strings(packIDs)
	for _, p := range repo {
		if e.core.byID[p.ID] == nil {
			t.Errorf("pack %s from the repository did not load:\n%s", p.ID, e.logs.String())
		}
	}

	// Enabling, through the admin API, as the platform administrator.
	nFlagged := 0
	for _, id := range packIDs {
		var cmds struct {
			Items []struct {
				ID, Path, Operation string
				ExposesCredentials  bool   `json:"exposes_credentials"`
				ReviewState         string `json:"review_state"`
			} `json:"items"`
		}
		_ = json.Unmarshal(e.apiOK(alex, 200, "GET", tp+"/commands?pack_id="+id+"&limit=200", nil), &cmds)
		listed := map[string]bool{}
		reads := 0
		for _, c := range cmds.Items {
			listed[c.Path] = true
			if c.ReviewState != storage.ReviewReviewed {
				e.apiOK(alex, 200, "POST", "/commands/"+c.ID+"/review", map[string]string{})
			}
			path := tp + "/command-settings/" + id + "/" + strings.ReplaceAll(c.Path, " ", "%20")
			if c.Operation != "read" || c.ExposesCredentials {
				nFlagged++
				e.apiCode(alex, 409, "operation_not_available", "PUT", path, map[string]any{"enabled": true, "reason": reason("try to enable " + c.Path)})
				continue
			}
			reads++
			e.apiOK(alex, 200, "PUT", path, map[string]any{"enabled": true})
		}
		if reads == 0 {
			t.Errorf("pack %s: no read could be enabled, so the refusals above prove nothing", id)
		}
		// Every command of every grammar of the pack is in the catalog.
		for _, g := range e.core.byID[id].pack.Grammars {
			for _, c := range g.Grammar.Commands {
				if !listed[c.Path] {
					t.Errorf("pack %s: %s (%s) is not in the catalog", id, c.Path, g.File)
				}
			}
		}
	}
	if nFlagged == 0 {
		t.Fatal("no command in any pack is flagged, so nothing was refused")
	}

	// Running, under a policy that allows every command of every pack.
	var deniedRuns []string
	for _, id := range packIDs {
		ps := e.core.byID[id]
		e.apiOK(alex, 201, "POST", tp+"/policy/rules", ruleBody("allow", id, "*"))
		if id != "fake" {
			// A connection with no pinned version: decide uses the grammar
			// the pack loaded with. The fake's connection exists already.
			e.write(func(tx storage.Tx) error {
				ts := tx.Tenant(e.tenant)
				cred := &storage.CredentialRef{ID: ids.New(), Provider: storage.ProviderHost, Locator: "host"}
				if err := ts.InsertCredentialRef(cred); err != nil {
					return err
				}
				return ts.InsertConnection(&storage.Connection{ID: ids.New(), PackID: id, Name: id + "-m8", UpstreamURL: id + ".example.test",
					CredentialRefID: cred.ID, Status: storage.StatusActive, LastHealthStatus: storage.HealthNotChecked, CreatedAt: time.Now()})
			})
		}
		pv := ps.view()
		if pv.grammar == nil {
			t.Errorf("pack %s has no grammar loaded", id)
			continue
		}
		cases := acceptedCases(t, ps.pack, pv.grammarFile)
		if id == "fake" {
			// The fake pack's tests hold no case for its write; this is it.
			cases = append(cases, packtest.Case{Name: "push", Args: []string{"push", "-R", "a/b"}})
		}
		for _, c := range pv.grammar.Commands {
			if !flagged(c) {
				continue
			}
			args, hints, ok := caseFor(pv.grammar, cases, c.Path)
			if !ok {
				t.Errorf("pack %s: %s is flagged and its tests hold no accepted case for it, so it cannot be run here; add one to the pack's tests", id, c.Path)
				continue
			}
			// The tenant's switch says enabled, as a database edit could.
			e.write(func(tx storage.Tx) error {
				now := time.Now()
				return tx.Tenant(e.tenant).PutCommandSetting(&storage.CommandSetting{PackID: id, CommandPath: c.Path, Enabled: true, ChangedAt: &now})
			})
			r := e.call(wire.PathExec, append([]string{ps.pack.Command}, args...), hints)
			rec := e.lastRecord()
			what := id + " " + c.Path
			if r.ExitCode != wire.ExitDenied || len(r.Stdout) != 0 || rec.Decision != execlog.Deny || rec.Status != execlog.StatusNotRun || rec.CommandPath != c.Path {
				t.Errorf("%s: %s; record %s %s %s %q", what, brief(r), rec.Decision, rec.Status, rec.DecisionSource, rec.DecisionReason)
				continue
			}
			switch {
			case c.Operation == "write":
				// The write class (D146): no pack's writes are on here.
				if rec.DecisionSource != execlog.SourceWriteClass {
					t.Errorf("%s (a write): decided by %s, want the write class", what, rec.DecisionSource)
				}
			case c.Operation != "read":
				if rec.DecisionSource != execlog.SourceReadOnly {
					t.Errorf("%s (a %s): decided by %s, want the read-only rule", what, c.Operation, rec.DecisionSource)
				}
			default:
				if rec.DecisionSource != execlog.SourceCommandSetting || !strings.Contains(rec.DecisionReason, "exposes credentials") {
					t.Errorf("%s (prints a credential): decided by %s, %q", what, rec.DecisionSource, rec.DecisionReason)
				}
			}
			deniedRuns = append(deniedRuns, what)
		}
	}
	if len(deniedRuns) == 0 {
		t.Error("no flagged command was run")
	}
	t.Logf("denied: %s", strings.Join(deniedRuns, ", "))
}

// acceptedCases are the accepted cases of a pack's tests that run against
// the grammar file the core uses.
func acceptedCases(t *testing.T, p *pack.Pack, grammarFile string) []packtest.Case {
	t.Helper()
	var out []packtest.Case
	for _, rel := range p.Tests {
		s, err := packtest.Load(p, rel)
		if err != nil {
			t.Fatal(err)
		}
		if s.Grammar != grammarFile {
			continue
		}
		for _, c := range s.Cases {
			if c.Expect == "accept" {
				out = append(out, c)
			}
		}
	}
	return out
}

// caseFor finds a case that parses, against g, to the command path.
func caseFor(g *pack.Grammar, cases []packtest.Case, path string) ([]string, map[string]string, bool) {
	for _, c := range cases {
		req, err := grammar.Parse(g, c.Args, c.Hints)
		if err == nil && req.Command == path {
			return c.Args, c.Hints, true
		}
	}
	return nil, nil, false
}

// tokenKind is one kind of bearer token the matrix below sends.
type tokenKind struct {
	name string
	tok  string // "" sends no Authorization header
}

// TestTokenKindMatrix (threat model A13 and token rules)
// sends each kind of token to every route: the core's own token, a session,
// a scope, an expired session, a revoked session, a revoked scope, another
// tenant's session (a person who belongs only to another tenant), and none.
// The admin routes come from the route table, and each outcome is derived
// from the route's rule and scope rule, not copied by hand; a route whose
// rule is not one of those below fails the test. The agent endpoints are not
// in a table the test can read (the core's mux and its guard's switch name
// them), so they are listed here: health, session, sign-in code, stop, exec
// and help. Stop is never sent the core's own token, which would stop the
// core under the test (cmd/tg's end-to-end tests stop cores with it, through
// tg core stop, for example TestE2ECoreCommands).
//
// Sign-in code replay, lockout and expiry are covered by TestSignInExchange.
func TestTokenKindMatrix(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	drewP, _ := e.addPerson(drew)
	sess := e.sessionToken(alex)
	sc := e.newScope(sess, e.tenant, scopeBody([]string{"fake echo"}, nil))
	gone := e.newScope(sess, e.tenant, scopeBody([]string{"fake echo"}, nil))
	e.apiOK(alex, 200, "POST", "/tenants/"+e.tenant+"/scopes/"+gone.Scope.ID+"/revoke", map[string]string{})
	// A revoked session: issued as the client gets one, revoked through the
	// admin API.
	body, _ := json.Marshal(wire.SessionRequest{Client: storage.ClientClaudeCode})
	resp, data := e.request(http.MethodPost, wire.PathSession, string(body), nil)
	var revoked wire.SessionResponse
	if resp.StatusCode != 200 || json.Unmarshal(data, &revoked) != nil || revoked.Token == "" {
		t.Fatalf("a second session: %d %s", resp.StatusCode, data)
	}
	e.apiOK(alex, 200, "POST", "/tenants/"+e.tenant+"/sessions/"+revoked.SessionID+"/revoke", map[string]string{})
	// An expired session: a row whose expiry has passed.
	expiredTok, hash := token.New(token.KindSession)
	e.write(func(tx storage.Tx) error {
		start, end := time.Now().Add(-2*SessionTTL), time.Now().Add(-SessionTTL)
		return tx.Tenant(e.tenant).InsertSession(&storage.Session{ID: ids.New(), TenantID: e.tenant, PersonID: e.core.LocalPerson().ID,
			ClientKind: storage.ClientOther, TokenHash: hash, StartedAt: start, ExpiresAt: &end})
	})
	other := e.sessionToken(drew)
	if drewP.DefaultTenantID == e.tenant {
		t.Fatal("drew belongs to alex's tenant")
	}
	kinds := []tokenKind{{"core", e.core.Token()}, {"session", sess}, {"scope", sc.Token}, {"expired session", expiredTok},
		{"revoked session", revoked.Token}, {"revoked scope", gone.Token}, {"other tenant's session", other}, {"none", ""}}

	// want is the documented outcome of a token kind on an admin route: a
	// status and code, or status 0 for "past authorisation" (the handler
	// ran: any answer but 401, 403 and 404 tenant_not_found).
	type want struct {
		status int
		code   string
	}
	past := want{}
	expect := func(k string, rt admin.RouteInfo) want {
		if rt.Rule == admin.RuleUnauthenticated {
			if k == "none" {
				return want{401, "invalid_code"} // the handler read the empty code
			}
			return want{400, "token_not_accepted"}
		}
		switch k {
		case "core", "none":
			return want{401, wire.CodeUnauthenticated}
		case "expired session":
			return want{401, wire.CodeSessionExpired}
		case "revoked session":
			return want{401, wire.CodeSessionRevoked}
		case "revoked scope":
			return want{401, "scope_unusable"}
		case "scope":
			if rt.Scope != admin.ScopeAllowed {
				return want{403, "scope_forbidden"}
			}
			return past // alex's own scope, in alex's tenant
		case "session":
			return past // alex is a platform administrator
		case "other tenant's session":
			switch rt.Rule {
			case admin.RuleAuthenticated:
				return past
			case admin.RuleTenantMember, admin.RuleTenantAdmin:
				return want{404, "tenant_not_found"}
			case admin.RulePlatformAdmin:
				return want{403, "forbidden"}
			}
		}
		t.Fatalf("no expected outcome for %s on rule %s", k, rt.Rule)
		return want{}
	}
	routes := e.core.admin.Routes()
	if len(routes) == 0 {
		t.Fatal("the route table is empty")
	}
	auditBefore := auditActions(t, e)
	for _, k := range kinds {
		for _, rt := range routes {
			key := rt.Method + " " + rt.Pattern
			// The tenant in the path is alex's; every other parameter names
			// nothing, so a handler that runs finds nothing to change.
			path := rt.Pattern
			for {
				i := strings.Index(path, "{")
				if i < 0 {
					break
				}
				j := strings.Index(path[i:], "}") + i
				val := "nosuch"
				if path[i+1:j] == "tenant_id" {
					val = e.tenant
				}
				path = path[:i] + val + path[j+1:]
			}
			text := ""
			if rt.Method != http.MethodGet {
				text = "{}"
			}
			resp, data := e.request(rt.Method, admin.Base+path, text, func(r *http.Request) {
				r.Header.Del("Authorization")
				if k.tok != "" {
					r.Header.Set("Authorization", "Bearer "+k.tok)
				}
				if text == "" {
					r.Header.Del("Content-Type")
				}
			})
			var eb struct {
				Error struct{ Code string } `json:"error"`
			}
			_ = json.Unmarshal(data, &eb)
			w := expect(k.name, rt)
			if w == past {
				// 404 tenant_not_found is the rule's answer only on a route
				// with a tenant in its path; elsewhere a handler gave it
				// (PUT /me/default-tenant, for the empty tenant sent).
				st, code := resp.StatusCode, eb.Error.Code
				if st == 401 || (st == 403 && (code == "forbidden" || code == "scope_forbidden")) ||
					(st == 404 && code == "tenant_not_found" && strings.Contains(rt.Pattern, "{tenant_id}")) {
					t.Errorf("%s on %s (%s, scope %s): %d %s, want past authorisation", k.name, key, rt.Rule, rt.Scope, resp.StatusCode, eb.Error.Code)
				}
				continue
			}
			if resp.StatusCode != w.status || eb.Error.Code != w.code {
				t.Errorf("%s on %s (%s, scope %s): %d %s, want %d %s", k.name, key, rt.Rule, rt.Scope, resp.StatusCode, eb.Error.Code, w.status, w.code)
			}
		}
	}

	// The handlers that ran found nothing to change: no audit event was
	// written.
	for action, n := range auditActions(t, e) {
		if n != auditBefore[action] {
			t.Errorf("%s events went from %d to %d during the matrix", action, auditBefore[action], n)
		}
	}

	// The agent endpoints.
	execBody := `{"args":["fake","echo","-R","a/b"]}`
	helpBody := `{"args":["fake"]}`
	// Drew's session names alex's tenant in the selection: drew is not a
	// member, which is decided before the session's own tenant is compared,
	// so the request is denied (121) and, for exec, recorded in the tenant
	// asked for, as data-model.md section 12 says; nothing runs.
	otherExec := `{"args":["fake","echo","-R","a/b"],"tenant":"` + e.tenant + `"}`
	otherHelp := `{"args":["fake"],"tenant":"` + e.tenant + `"}`
	before := len(e.records())
	for _, k := range kinds {
		for _, ep := range []struct{ method, path, body string }{
			{http.MethodGet, wire.PathHealth, ""}, {http.MethodPost, wire.PathSession, "{}"}, {http.MethodPost, wire.PathSignInCode, "{}"},
			{http.MethodPost, wire.PathStop, "{}"}, {http.MethodPost, wire.PathExec, execBody}, {http.MethodPost, wire.PathHelp, helpBody},
		} {
			if ep.path == wire.PathStop && k.name == "core" {
				continue
			}
			body := ep.body
			if k.name == "other tenant's session" {
				body = strings.NewReplacer(execBody, otherExec, helpBody, otherHelp).Replace(body)
			}
			resp, data := e.request(ep.method, ep.path, body, func(r *http.Request) {
				r.Header.Del("Authorization")
				if k.tok != "" {
					r.Header.Set("Authorization", "Bearer "+k.tok)
				}
			})
			var out struct {
				Code     string `json:"code"`
				ExitCode int    `json:"exit_code"`
			}
			_ = json.Unmarshal(data, &out)
			got := fmt.Sprintf("%d %s", resp.StatusCode, out.Code)
			ownToken := ep.path == wire.PathHealth || ep.path == wire.PathSession || ep.path == wire.PathSignInCode || ep.path == wire.PathStop
			var ok bool
			switch {
			case ownToken && k.name == "core":
				ok = resp.StatusCode == 200
			case k.name == "expired session":
				ok = resp.StatusCode == 401 && out.Code == wire.CodeSessionExpired
			case k.name == "revoked session":
				ok = resp.StatusCode == 401 && out.Code == wire.CodeSessionRevoked
			case k.name == "none":
				ok = resp.StatusCode == 401 && out.Code == wire.CodeUnauthenticated
			case ownToken, k.name == "core":
				// The wrong kind of token: 401 unauthenticated, with the
				// code, as a missing token gets.
				ok = resp.StatusCode == 401 && out.Code == wire.CodeUnauthenticated
			case k.name == "other tenant's session":
				ok = resp.StatusCode == 200 && out.ExitCode == wire.ExitDenied
			case k.name == "revoked scope":
				// Authenticated as the scope, then denied by it (121).
				ok = resp.StatusCode == 200 && out.ExitCode == wire.ExitDenied
			default: // session, scope
				ok = resp.StatusCode == 200 && out.ExitCode == 0
			}
			if !ok {
				t.Errorf("%s on %s %s: %s (exit %d)", k.name, ep.method, ep.path, got, out.ExitCode)
			}
		}
	}
	// Recorded in alex's tenant: the session's and the scope's runs, the
	// revoked scope's denial and drew's denial; nothing for the refused
	// tokens, and help is never recorded.
	recs := e.records()
	if n := len(recs) - before; n != 4 {
		t.Errorf("%d executions recorded in alex's tenant, want 4", n)
	}
	drews := 0
	for _, rec := range recs[before:] {
		if rec.PersonID == drewP.ID {
			drews++
		}
		if rec.PersonID == drewP.ID && (rec.Decision != execlog.Deny || rec.DecisionSource != execlog.SourceGateway ||
			rec.Status != execlog.StatusNotRun || rec.ExitCode != wire.ExitDenied || rec.PackID != "") {
			t.Errorf("drew's request in alex's tenant: %s %s %s exit %d pack %q", rec.Decision, rec.DecisionSource, rec.Status, rec.ExitCode, rec.PackID)
		}
	}
	if drews != 1 {
		t.Errorf("%d of drew's requests recorded in alex's tenant, want 1", drews)
	}
}

// TestHTTPSizeAndShapeLimits (threat model C3 and the agent and
// admin endpoints) sends an oversized body, deeply nested JSON and a request
// with very many arguments to the agent endpoint, the admin API and the
// sign-in exchange (which takes no token). Each is refused, and the core then
// answers health and runs a command. The limits are the ones the code has:
// wire.MaxBodyBytes and admin.MaxBody (1 MiB, http.MaxBytesReader),
// encoding/json's nesting limit (the decoder refuses a value nested more
// than 10000 deep), and MaxArgs (256). Too many arguments is a refusal of
// the agent protocol, exit 120 in a 200 answer (TestRefusalsExit120), not an
// HTTP error: that is how every refusal of a command is answered.
func TestHTTPSizeAndShapeLimits(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	tp := "/tenants/" + e.tenant
	stillUp := func(after string) {
		t.Helper()
		resp, data := e.request(http.MethodGet, wire.PathHealth, "", nil)
		if resp.StatusCode != 200 {
			t.Fatalf("after %s: health %d %s", after, resp.StatusCode, data)
		}
		if r := e.exec("fake", "echo", "-R", "a/b"); r.ExitCode != 0 {
			t.Fatalf("after %s: a command: %s", after, brief(r))
		}
	}
	noToken := func(r *http.Request) { r.Header.Del("Authorization") }
	big := strings.Repeat("a", wire.MaxBodyBytes)
	const depth = 100000 // 200 KB, well under the body limit
	deep := strings.Repeat("[", depth) + strings.Repeat("]", depth)
	if admin.MaxBody != wire.MaxBodyBytes || len(deep) >= wire.MaxBodyBytes {
		t.Fatalf("the limits changed: admin %d, agent %d, nested body %d", admin.MaxBody, wire.MaxBodyBytes, len(deep))
	}
	for _, c := range []struct {
		name, method, path, body string
		edit                     func(*http.Request)
		code                     string // the admin API's error code
	}{
		{"oversized exec", http.MethodPost, wire.PathExec, `{"args":["fake","echo","` + big + `"]}`, nil, ""},
		{"oversized help", http.MethodPost, wire.PathHelp, `{"args":["fake","` + big + `"]}`, nil, ""},
		{"oversized admin change", http.MethodPost, admin.Base + tp + "/policy/rules", `{"reason":"` + big + `"}`, nil, "invalid_body"},
		{"oversized exchange", http.MethodPost, admin.Base + "/auth/exchange", `{"code":"` + big + `"}`, noToken, "invalid_body"},
		{"nested exec", http.MethodPost, wire.PathExec, `{"args":` + deep + `}`, nil, ""},
		{"nested exec, unknown field", http.MethodPost, wire.PathExec, `{"x":` + deep + `,"args":["fake"]}`, nil, ""},
		{"nested admin change", http.MethodPost, admin.Base + tp + "/policy/rules", `{"reason":` + deep + `}`, nil, "invalid_body"},
		{"nested exchange", http.MethodPost, admin.Base + "/auth/exchange", `{"code":` + deep + `}`, noToken, "invalid_body"},
	} {
		resp, data := e.request(c.method, c.path, c.body, c.edit)
		if resp.StatusCode != http.StatusBadRequest || (c.code != "" && !strings.Contains(string(data), `"`+c.code+`"`)) {
			t.Errorf("%s: %d %.200s", c.name, resp.StatusCode, data)
		}
		stillUp(c.name)
	}
	// Very many arguments: refused before the pack is looked at, and nothing
	// runs.
	for _, n := range []int{MaxArgs + 1, 100000} {
		args := make([]string, n)
		args[0], args[1] = "fake", "echo"
		for i := 2; i < n; i++ {
			args[i] = "-R"
		}
		r := e.exec(args...)
		rec := e.lastRecord()
		if r.ExitCode != wire.ExitRefused || len(r.Stdout) != 0 || !strings.Contains(messages(r), fmt.Sprintf("more than %d arguments", MaxArgs)) ||
			rec.Decision != execlog.Refused || rec.Status != execlog.StatusNotRun || rec.Arguments != nil {
			t.Errorf("%d arguments: %s; record %s %s %v", n, brief(r), rec.Decision, rec.Status, rec.Arguments)
		}
		stillUp(fmt.Sprintf("%d arguments", n))
	}
	// Exactly the limit is parsed (and here refused by the grammar, which
	// takes -R once).
	args := make([]string, MaxArgs)
	args[0], args[1] = "fake", "echo"
	for i := 2; i < MaxArgs; i++ {
		args[i] = "-R"
	}
	if r := e.exec(args...); r.ExitCode != wire.ExitRefused || strings.Contains(messages(r), "more than") {
		t.Errorf("%d arguments: %s", MaxArgs, brief(r))
	}
}

// TestStateFolderModes (threat model A9) runs a docker-mode core with
// two connections, one on the volume store and one on an env file, and
// checks every folder and file the core wrote in its state folder: folders
// 0700 and files 0600. That covers the database with tg.db-wal and
// tg.db-shm, secrets/ (the volume store), connections/ (each connection's
// home and temp folder), tls/ (the core's key), the client folder (its token)
// and work/. What the test wrote itself (packs, env files, config.yaml,
// policy.yaml) is not checked, nor what a backend writes inside its own home,
// temp or run folder, nor the tool store's installed versions (0755 by
// design, so their programs can run; there are none here). Unix only; the
// Linux container run exercises it.
func TestStateFolderModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes are Unix permissions; on Windows the state folder inherits the profile's per-user ACL")
	}
	e := newDockerEnv(t, dockerOptions{})
	_, _, _, _ = dockerTwoConnections(t, e)
	fixtures := map[string]bool{"packs": true, "envfiles": true, state.ConfigFile: true, state.PolicyFile: true}
	// Folders whose contents belong to a backend or to the tool store:
	// the folder itself is checked, not what is in it.
	ownedBelow := func(rel string) bool {
		parts := strings.Split(filepath.ToSlash(rel), "/")
		switch {
		case len(parts) == 2 && parts[0] == state.WorkDir:
			return true // a run folder
		case len(parts) == 3 && parts[0] == ConnectionsDir && (parts[2] == "home" || parts[2] == "tmp"):
			return true
		case len(parts) == 1 && parts[0] == state.ToolsDir:
			return true
		}
		return false
	}
	seen := map[string]bool{}
	err := filepath.WalkDir(e.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(e.dir, p)
		if rel == "." {
			return nil
		}
		if fixtures[filepath.ToSlash(rel)] {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		st, err := os.Lstat(p)
		if err != nil {
			return err
		}
		seen[strings.Split(filepath.ToSlash(rel), "/")[0]] = true
		want := os.FileMode(0o600)
		if st.IsDir() {
			want = 0o700
		} else if !st.Mode().IsRegular() {
			t.Errorf("%s is a %v, not a file or folder", rel, st.Mode().Type())
			return nil
		}
		if st.Mode().Perm() != want {
			t.Errorf("%s has mode %v, want %v", rel, st.Mode().Perm(), want)
		}
		if st.IsDir() && ownedBelow(rel) {
			return filepath.SkipDir
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{state.DBFile, state.DBFile + "-wal", state.DBFile + "-shm", credential.SecretsDir, ConnectionsDir, TLSDir, "client"} {
		if !seen[name] {
			t.Errorf("the core wrote no %s, so its mode was not checked", name)
		}
	}
}
