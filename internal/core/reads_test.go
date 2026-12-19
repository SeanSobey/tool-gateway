package core

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Tests of the caller's own reads (D58): GET /me/caller, /me/catalog,
// /me/catalog/{pack}/{path}, POST /me/simulate, GET /me/executions,
// /me/policy and /me/scopes, as a session and as scope tokens.

// meRead calls a /me route with a token and decodes a 200 answer into out.
func (e *env) meRead(tok, method, path string, body, out any) {
	e.t.Helper()
	status, code, data := e.apiAs(tok, method, path, body)
	if status != http.StatusOK {
		e.t.Fatalf("%s %s: %d %s: %s", method, path, status, code, scrub(data))
	}
	if err := json.Unmarshal(data, out); err != nil {
		e.t.Fatalf("%s %s: %v", method, path, err)
	}
}

type idPage struct {
	Items []struct {
		ID          string `json:"id"`
		ScopeID     string `json:"scope_id"`
		PackID      string `json:"pack_id"`
		Path        string `json:"path"`
		CommandPath string `json:"command_path"`
	} `json:"items"`
	NextCursor *string `json:"next_cursor"`
}

func (p idPage) ids(field string) []string {
	var out []string
	for _, it := range p.Items {
		switch field {
		case "path":
			out = append(out, it.Path)
		case "scope":
			out = append(out, it.ScopeID)
		default:
			out = append(out, it.ID)
		}
	}
	sort.Strings(out)
	return out
}

func sorted(v ...string) []string {
	sort.Strings(v)
	return v
}

func same(a, b []string) bool { return strings.Join(a, ",") == strings.Join(b, ",") }

// scopeFamily is a parent scope, its child and a sibling of the parent,
// all from alex's session, each having run one command, and the session
// itself having run one.
type scopeFamily struct {
	e                     *env
	sess                  string
	parent, child, sister admin.ScopeCreated
	runs                  map[string]string // who to execution id
}

func newScopeFamily(t *testing.T) *scopeFamily {
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	f := &scopeFamily{e: e, sess: e.sessionToken(alex), runs: map[string]string{}}
	f.parent = e.newScope(f.sess, e.tenant, scopeBody([]string{"fake echo", "fake show"}, []string{"fake repository g/*"}, "max_calls", 5))
	f.child = e.newScope(f.parent.Token, e.tenant, scopeBody([]string{"fake echo"}, []string{"fake repository g/p"}, "max_calls", 2))
	f.sister = e.newScope(f.sess, e.tenant, scopeBody([]string{"fake show"}, []string{"fake repository a/b"}, "max_calls", 3))
	for who, run := range map[string]func() *wire.ExecResponse{
		"parent":  func() *wire.ExecResponse { return e.execAs(f.parent.Token, "fake", "echo", "-R", "g/x") },
		"child":   func() *wire.ExecResponse { return e.execAs(f.child.Token, "fake", "echo", "-R", "g/p") },
		"sister":  func() *wire.ExecResponse { return e.execAs(f.sister.Token, "fake", "show", "1", "-R", "a/b") },
		"session": func() *wire.ExecResponse { return e.execAs(f.sess, "fake", "echo", "-R", "a/b") },
	} {
		r := run()
		if r.ExitCode != 0 {
			t.Fatalf("seed run as %s: %+v", who, r)
		}
		f.runs[who] = r.ID
	}
	return f
}

func TestCallerWhoami(t *testing.T) {
	t.Parallel()
	f := newScopeFamily(t)
	e := f.e
	var v admin.CallerView
	e.meRead(f.child.Token, "GET", "/me/caller", nil, &v)
	if v.Scope == nil || v.Scope.ID != f.child.Scope.ID || !same(v.ScopeChain, []string{f.parent.Scope.ID}) || v.Tenant.ID != e.tenant {
		t.Errorf("child: %+v", v)
	}
	if v.Limits.CallsLeft == nil || *v.Limits.CallsLeft != 1 || v.Limits.MaxCalls == nil || *v.Limits.MaxCalls != 2 {
		t.Errorf("child's calls: %+v", v.Limits)
	}
	if v.Limits.ExpiresAt.After(f.parent.Scope.ExpiresAt) || v.Limits.ExpiresAt.After(f.child.Scope.ExpiresAt) {
		t.Errorf("the limit's expiry %s is later than a scope's", v.Limits.ExpiresAt)
	}
	e.meRead(f.sess, "GET", "/me/caller", nil, &v)
	if v.Scope != nil || len(v.ScopeChain) != 0 || v.Limits.CallsLeft != nil || v.Person.ID != e.core.LocalPerson().ID {
		t.Errorf("session: %+v", v)
	}
	// A query parameter is refused, and a selection header that names
	// another profile is refused for a scope.
	if status, code, _ := e.apiAs(f.child.Token, "GET", "/me/caller?x=1", nil); status != 400 || code != "invalid_parameter" {
		t.Errorf("a query parameter: %d %s", status, code)
	}
	status, code, _ := e.apiAsWith(f.child.Token, "GET", "/me/caller", wire.HeaderProfile, "someone-elses")
	if status != 403 || code != "caller_refused" {
		t.Errorf("another profile under a scope: %d %s", status, code)
	}
}

// apiAsWith is apiAs with one more header.
func (e *env) apiAsWith(tok, method, path, header, value string) (int, string, []byte) {
	e.t.Helper()
	resp, data := e.request(method, admin.Base+path, "", func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+tok)
		r.Header.Set(header, value)
		r.Header.Del("Content-Type")
	})
	var eb struct {
		Error struct{ Code string } `json:"error"`
	}
	_ = json.Unmarshal(data, &eb)
	return resp.StatusCode, eb.Error.Code, data
}

// TestCallerCatalogNarrows: a child scope sees less than its parent, the
// parent less than the session, and a description is given only for a
// command the caller could run.
func TestCallerCatalogNarrows(t *testing.T) {
	t.Parallel()
	f := newScopeFamily(t)
	e := f.e
	paths := func(tok, query string) []string {
		var p idPage
		e.meRead(tok, "GET", "/me/catalog"+query, nil, &p)
		return p.ids("path")
	}
	if got := paths(f.sess, ""); !same(got, sorted("echo", "show", "sleep", "flood", "spawn")) {
		t.Errorf("session: %v (push is a write and never listed)", got)
	}
	if got := paths(f.parent.Token, ""); !same(got, sorted("echo", "show")) {
		t.Errorf("parent: %v", got)
	}
	if got := paths(f.child.Token, ""); !same(got, []string{"echo"}) {
		t.Errorf("child: %v", got)
	}
	if got := paths(f.sister.Token, ""); !same(got, []string{"show"}) {
		t.Errorf("sister: %v", got)
	}
	if got := paths(f.sess, "?q=ECH"); !same(got, []string{"echo"}) {
		t.Errorf("search: %v", got)
	}
	// Paging walks the whole list once.
	var p idPage
	e.meRead(f.sess, "GET", "/me/catalog?limit=2", nil, &p)
	seen := p.ids("path")
	for p.NextCursor != nil {
		cur := *p.NextCursor
		p = idPage{}
		e.meRead(f.sess, "GET", "/me/catalog?limit=2&cursor="+cur, nil, &p)
		seen = append(seen, p.ids("path")...)
	}
	if sort.Strings(seen); !same(seen, sorted("echo", "show", "sleep", "flood", "spawn")) {
		t.Errorf("paged: %v", seen)
	}
	for _, c := range []struct {
		tok, path string
		status    int
		code      string
	}{
		{f.child.Token, "/me/catalog/fake/echo", 200, ""},
		{f.child.Token, "/me/catalog/fake/show", 403, "command_not_allowed"},
		{f.child.Token, "/me/catalog/fake/push", 403, "command_not_allowed"},
		{f.child.Token, "/me/catalog/fake/nosuch", 404, "command_not_found"},
		{f.child.Token, "/me/catalog/nosuch/echo", 404, "pack_not_found"},
		{f.child.Token, "/me/catalog?pack_id=nosuch", 404, "pack_not_found"},
		{f.child.Token, "/me/catalog?environment=nowhere", 422, "unknown_environment"},
		{f.child.Token, "/me/catalog?q=a&q=b", 400, "invalid_parameter"},
		{f.child.Token, "/me/catalog?person_id=x", 400, "invalid_parameter"},
		{f.child.Token, "/me/catalog?q=" + strings.Repeat("x", 201), 400, "invalid_parameter"},
	} {
		if status, code, data := e.apiAs(c.tok, "GET", c.path, nil); status != c.status || code != c.code {
			t.Errorf("%s: %d %s, want %d %s: %s", c.path, status, code, c.status, c.code, scrub(data))
		}
	}
	var d admin.CommandDetail
	e.meRead(f.child.Token, "GET", "/me/catalog/fake/echo", nil, &d)
	if d.Target == nil || d.Target.Kind != "repository" || !same(d.Target.From, []string{"--repo", "--group", "hint:git_remote"}) || d.Help == "" {
		t.Errorf("echo described as %+v", d)
	}
}

// TestCallerHistory: a scope sees its own executions and its children's,
// never a sibling's, a parent's or the session's own; the session sees all
// of its person's.
func TestCallerHistory(t *testing.T) {
	t.Parallel()
	f := newScopeFamily(t)
	e := f.e
	hist := func(tok string) []string {
		var p idPage
		e.meRead(tok, "GET", "/me/executions", nil, &p)
		return p.ids("")
	}
	r := f.runs
	for who, want := range map[string][]string{
		f.parent.Token: sorted(r["parent"], r["child"]),
		f.child.Token:  {r["child"]},
		f.sister.Token: {r["sister"]},
		f.sess:         sorted(r["parent"], r["child"], r["sister"], r["session"]),
	} {
		if got := hist(who); !same(got, want) {
			t.Errorf("history: %v, want %v", got, want)
		}
	}
	// Another person in the tenant sees none of alex's, even as an
	// administrator.
	bp, _ := e.addPerson(blair)
	e.write(func(tx storage.Tx) error {
		return tx.Tenant(e.tenant).AddMembership(&storage.Membership{PersonID: bp.ID, Role: storage.RoleAdmin, Since: time.Now()})
	})
	_, blairTok := e.sessionFor(blair.ExternalID, e.tenant, "", storage.ClientOther)
	status, code, data := e.apiAsWith(blairTok, "GET", "/me/executions", wire.HeaderTenant, e.tenant)
	var p idPage
	if status != 200 || json.Unmarshal(data, &p) != nil || len(p.Items) != 0 {
		t.Errorf("blair: %d %s %s", status, code, scrub(data))
	}
	// Without the header, blair's selection is another tenant than the
	// session's: the client is told to get a new session.
	if status, code, _ := e.apiAs(blairTok, "GET", "/me/executions", nil); status != 409 || code != wire.CodeSessionMismatch {
		t.Errorf("a session bound elsewhere: %d %s", status, code)
	}
	// A filter that would widen the read is refused, not ignored.
	if status, code, _ := e.apiAs(f.child.Token, "GET", "/me/executions?person_id="+e.core.LocalPerson().ID, nil); status != 400 || code != "invalid_parameter" {
		t.Errorf("person_id: %d %s", status, code)
	}
	if status, code, _ := e.apiAs(f.child.Token, "GET", "/me/executions?decision=maybe", nil); status != 400 || code != "invalid_parameter" {
		t.Errorf("decision: %d %s", status, code)
	}
	// The tenant-wide admin read stays refused to a scope token.
	if status, code, _ := e.apiAs(f.child.Token, "GET", "/tenants/"+e.tenant+"/executions", nil); status != 403 || code != "scope_forbidden" {
		t.Errorf("tenant executions under a scope: %d %s", status, code)
	}
}

func TestCallerScopes(t *testing.T) {
	t.Parallel()
	f := newScopeFamily(t)
	e := f.e
	list := func(tok string) []string {
		var p idPage
		e.meRead(tok, "GET", "/me/scopes", nil, &p)
		return p.ids("")
	}
	for who, want := range map[string][]string{
		f.parent.Token: sorted(f.parent.Scope.ID, f.child.Scope.ID),
		f.child.Token:  {f.child.Scope.ID},
		f.sister.Token: {f.sister.Scope.ID},
		f.sess:         sorted(f.parent.Scope.ID, f.child.Scope.ID, f.sister.Scope.ID),
	} {
		if got := list(who); !same(got, want) {
			t.Errorf("scopes: %v, want %v", got, want)
		}
	}
}

// TestCallerPolicy: only the rules and entries that apply to the caller,
// narrowed by the scope chain; the platform's are hidden.
func TestCallerPolicy(t *testing.T) {
	t.Parallel()
	f := newScopeFamily(t)
	e := f.e
	// A rule about another person must not show to alex.
	other, _ := e.addPerson(blair)
	b := ruleBody("deny", "fake", "flood")
	b["subject_kind"], b["subject_id"] = "person", other.ID
	e.write(func(tx storage.Tx) error {
		return tx.Tenant(e.tenant).AddMembership(&storage.Membership{PersonID: other.ID, Role: storage.RoleMember, Since: time.Now()})
	})
	e.apiOK(alex, 201, "POST", "/tenants/"+e.tenant+"/policy/rules", b)
	view := func(tok string) admin.CallerPolicyView {
		var v admin.CallerPolicyView
		e.meRead(tok, "GET", "/me/policy", nil, &v)
		return v
	}
	patterns := func(v admin.CallerPolicyView) ([]string, []string) {
		var rules, entries []string
		for _, l := range v.Layers {
			for _, r := range l.Rules {
				rules = append(rules, r.Effect+" "+r.CommandPattern)
			}
			for _, w := range l.Whitelist {
				entries = append(entries, w.TargetKind+" "+w.Pattern)
			}
		}
		sort.Strings(rules)
		sort.Strings(entries)
		return rules, entries
	}
	sess := view(f.sess)
	if len(sess.Layers) != 1 || sess.Layers[0].Layer != "tenant" || !same(sess.Hidden, []string{"platform"}) || len(sess.Scopes) != 0 {
		t.Fatalf("session: %+v", sess)
	}
	rules, entries := patterns(sess)
	for _, r := range rules {
		if r == "deny flood" {
			t.Errorf("another person's rule is shown: %v", rules)
		}
	}
	if !same(entries, sorted("group g", "repository a/b", "repository g/*")) {
		t.Errorf("session entries: %v", entries)
	}
	child := view(f.child.Token)
	rules, entries = patterns(child)
	if len(rules) == 0 {
		t.Fatal("the child sees no rule")
	}
	for _, r := range rules {
		if !strings.HasSuffix(r, " echo") && !strings.HasSuffix(r, " *") {
			t.Errorf("the child sees a rule it can never match: %v", rules)
		}
	}
	if !same(entries, []string{"repository g/*"}) {
		t.Errorf("child entries: %v", entries)
	}
	// Only the child's own targets: never its parent's wider ones.
	if len(child.Scopes) != 1 || child.Scopes[0].ScopeID != f.child.Scope.ID || len(child.Scopes[0].Targets) != 1 || child.Scopes[0].Targets[0].Pattern != "g/p" {
		t.Errorf("child's scopes: %+v", child.Scopes)
	}
	_, entries = patterns(view(f.sister.Token))
	if !same(entries, []string{"repository a/b"}) {
		t.Errorf("sister entries: %v", entries)
	}
	if status, code, _ := e.apiAs(f.child.Token, "GET", "/me/policy?pack_id=nosuch", nil); status != 404 || code != "pack_not_found" {
		t.Errorf("unknown pack: %d %s", status, code)
	}
}

// TestCallerSimulateEqualsExecutor: the caller's own simulator decides as
// the token, exactly as the executor then does, and spends nothing.
func TestCallerSimulateEqualsExecutor(t *testing.T) {
	t.Parallel()
	f := newScopeFamily(t)
	e := f.e
	cases := [][]string{
		{"fake", "echo", "-R", "g/p"},
		{"fake", "echo", "-R", "g/x"}, // in the parent's targets, not the child's
		{"fake", "show", "1", "-R", "g/p"},
		{"fake", "push", "-R", "g/p"},
		{"fake", "nope"},
		{"fake", "echo", "-R", "g/p"}, // the budget is spent by now
	}
	for _, args := range cases {
		before, used := len(e.records()), e.scopeRow(e.tenant, f.child.Scope.ID).CallsUsed
		var sim admin.SimulateResult
		e.meRead(f.child.Token, "POST", "/me/simulate", map[string]any{"args": args}, &sim)
		if len(e.records()) != before || e.scopeRow(e.tenant, f.child.Scope.ID).CallsUsed != used {
			t.Fatalf("%q: the simulator wrote a record or spent a call", args)
		}
		// The admin simulator for the same scope agrees.
		adm := e.simulate(alex, e.tenant, admin.SimulateInput{Args: args, Scope: f.child.Scope.ID})
		r := e.execAs(f.child.Token, args...)
		rec := e.lastRecord()
		got := []string{sim.Decision, sim.DecisionSource, sim.DecisionReason, deref(sim.RuleID), deref(sim.Target), deref(sim.ScopeID)}
		want := []string{rec.Decision, rec.DecisionSource, rec.DecisionReason, rec.RuleID, rec.Target, rec.ScopeID}
		alt := []string{adm.Decision, adm.DecisionSource, adm.DecisionReason, deref(adm.RuleID), deref(adm.Target), deref(adm.ScopeID)}
		if !same(got, want) || !same(got, alt) || sim.WouldRun != (rec.Decision == execlog.Allow) || (rec.Decision != execlog.Allow && sim.ExitCode != r.ExitCode) {
			t.Errorf("%q:\n caller's simulator %q\n executor           %q\n admin simulator    %q", args, got, want, alt)
		}
	}
	if status, code, _ := e.apiAs(f.child.Token, "POST", "/me/simulate", map[string]any{"args": []string{"fake"}, "scope": f.parent.Scope.ID}); status != 400 || code != "invalid_body" {
		t.Errorf("a scope field in the body: %d %s", status, code)
	}
}

// TestCallerReadsRefuseAnUnusableScope: an expired or revoked scope (or
// one under a revoked parent) gets 401 scope_unusable on every read.
func TestCallerReadsRefuseAnUnusableScope(t *testing.T) {
	t.Parallel()
	f := newScopeFamily(t)
	e := f.e
	fc := e.clock()
	short := e.newScope(f.sess, e.tenant, scopeBody([]string{"fake echo"}, nil, "ttl_seconds", 600))
	routes := []struct{ method, path string }{{"GET", "/me/caller"}, {"GET", "/me/catalog"}, {"GET", "/me/catalog/fake/{cmd}"},
		{"POST", "/me/simulate"}, {"GET", "/me/executions"}, {"GET", "/me/policy"}, {"GET", "/me/scopes"}}
	call := func(tok, cmd string, want int) {
		t.Helper()
		for _, rt := range routes {
			path := strings.Replace(rt.path, "{cmd}", cmd, 1)
			var body any
			if rt.method == "POST" {
				body = map[string]any{"args": []string{"fake", "echo", "-R", "a/b"}}
			}
			status, code, data := e.apiAs(tok, rt.method, path, body)
			if want == 200 && status != 200 || want == 401 && (status != 401 || code != "scope_unusable") {
				t.Errorf("%s %s: %d %s: %s", rt.method, path, status, code, scrub(data))
			}
		}
	}
	call(short.Token, "echo", 200)
	fc.add(11 * time.Minute)
	call(short.Token, "echo", 401)
	call(f.child.Token, "echo", 200)
	e.apiOK(alex, 200, "POST", "/tenants/"+e.tenant+"/scopes/"+f.parent.Scope.ID+"/revoke", map[string]any{})
	call(f.child.Token, "echo", 401)
	call(f.sister.Token, "show", 200)
}

// TestCallerPolicyShowsOnlyOwnScope is the review's case: the parent allows
// two packs and wider patterns, the child one glab repository; the child's
// policy view lists only its own targets, and nothing of the other pack.
func TestCallerPolicyShowsOnlyOwnScope(t *testing.T) {
	t.Parallel()
	pol := fakebackend.AllowAll + `  - name: glab-mr
    pack: glab
    commands: ["mr list"]
    targets: {repository: ["group/*"]}
`
	e := newEnvWith(t, envOptions{glab: true}, fakebackend.PackOptions{}, pol)
	parent := e.newScope(e.sessionToken(alex), e.tenant, scopeBody([]string{"glab mr list", "fake echo"},
		[]string{"glab repository group/*", "fake repository g/*"}))
	child := e.newScope(parent.Token, e.tenant, scopeBody([]string{"glab mr list"}, []string{"glab repository group/a"}))
	status, code, data := e.apiAs(child.Token, "GET", "/me/policy", nil)
	if status != 200 {
		t.Fatalf("%d %s: %s", status, code, scrub(data))
	}
	var v admin.CallerPolicyView
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Scopes) != 1 || v.Scopes[0].ScopeID != child.Scope.ID || len(v.Scopes[0].Targets) != 1 ||
		v.Scopes[0].Targets[0].PackID != "glab" || v.Scopes[0].Targets[0].Pattern != "group/a" {
		t.Errorf("the child's scopes: %+v", v.Scopes)
	}
	if strings.Contains(string(data), `"fake"`) || strings.Contains(string(data), `"g/*"`) {
		t.Errorf("the child sees the parent's other pack or wider pattern: %s", data)
	}
	for _, l := range v.Layers {
		for _, w := range l.Whitelist {
			if w.PackID != "glab" || w.Pattern != "group/*" {
				t.Errorf("the child sees entry %s %s %s", w.PackID, w.TargetKind, w.Pattern)
			}
		}
	}
}

// TestCallerRefusedBeforeAnyRead: a caller the core refuses (membership
// ended, profile disabled) gets 403 caller_refused on every read, also
// where a crafted cursor or filter would leave nothing to look at.
func TestCallerRefusedBeforeAnyRead(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	bp, _ := e.addPerson(blair)
	e.write(func(tx storage.Tx) error {
		return tx.Tenant(e.tenant).AddMembership(&storage.Membership{PersonID: bp.ID, Role: storage.RoleMember, Since: time.Now()})
	})
	_, tok := e.sessionFor(blair.ExternalID, e.tenant, "", storage.ClientOther)
	sc := e.newScope(e.sessionToken(alex), e.tenant, scopeBody([]string{"fake echo"}, nil))
	afterAll := base64.RawURLEncoding.EncodeToString([]byte("zzzz\nzzzz"))
	paths := []struct{ method, path string }{{"GET", "/me/caller"}, {"GET", "/me/catalog?cursor=" + afterAll},
		{"GET", "/me/catalog?pack_id=nosuch"}, {"GET", "/me/catalog/nosuch/echo"}, {"POST", "/me/simulate"},
		{"GET", "/me/executions"}, {"GET", "/me/policy?pack_id=nosuch"}, {"GET", "/me/scopes"}}
	check := func(who, tok, header, value string) {
		t.Helper()
		for _, p := range paths {
			var body any
			if p.method == "POST" {
				body = map[string]any{"args": []string{"fake", "echo", "-R", "a/b"}}
			}
			text := ""
			if body != nil {
				raw, _ := json.Marshal(body)
				text = string(raw)
			}
			resp, data := e.request(p.method, admin.Base+p.path, text, func(r *http.Request) {
				r.Header.Set("Authorization", "Bearer "+tok)
				r.Header.Set(header, value)
				if body == nil {
					r.Header.Del("Content-Type")
				}
			})
			if resp.StatusCode != 403 || !strings.Contains(string(data), "caller_refused") {
				t.Errorf("%s: %s %s: %d %s", who, p.method, p.path, resp.StatusCode, scrub(data))
			}
		}
	}
	e.write(func(tx storage.Tx) error { return tx.Tenant(e.tenant).EndMembership(bp.ID, time.Now()) })
	check("a person no longer a member", tok, wire.HeaderTenant, e.tenant)
	// A scope token sent with a profile other than its session's.
	check("a scope with another profile", sc.Token, wire.HeaderProfile, "someone-elses")
}
