package core

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/storage/sqlite"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// The write whitelist through the core (D146 to D149):
// the stored access, the admin API, the bundle, and that no write entry
// changes a read. Writes that run (the write class) are tested in
// writeclass_test.go.

// entryBody is an admin request body for a whitelist entry of the fake
// pack's repository kind.
func entryBody(pattern string, extra ...string) map[string]any {
	b := map[string]any{"pack_id": "fake", "target_kind": "repository", "pattern": pattern, "reason": reason("whitelist " + pattern)}
	for i := 0; i+1 < len(extra); i += 2 {
		b[extra[i]] = extra[i+1]
	}
	return b
}

// readOutcome is what a read decided, for comparing before and after.
func (e *env) readOutcome(repo string) string {
	e.t.Helper()
	r := e.exec("fake", "echo", "-R", repo)
	rec := e.lastRecord()
	return fmt.Sprintf("exit %d; %s; %s; %s; entry %s", r.ExitCode, rec.Decision, rec.DecisionSource, rec.DecisionReason, rec.WhitelistEntryID)
}

// TestWritesUpgrade (migration 0011): a core started on a database as
// schema 10 left it, with tenant whitelist entries, reads them as read
// entries and decides every read as before; a write entry added afterwards
// changes none of those decisions.
func TestWritesUpgrade(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	packs := filepath.Join(dir, "packs")
	if err := fakebackend.WritePack(packs, fakebackend.PackOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := fakebackend.WriteConfig(dir, packs); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dir, state.DBFile)
	old, err := sqlite.OpenUpTo(dbPath, 10)
	if err != nil {
		t.Fatal(err)
	}
	old.Close()
	at := storage.FormatTime(time.Now().UTC())
	tenant, person, pol, ver, ppol, pver := ids.New(), ids.New(), ids.New(), ids.New(), ids.New(), ids.New()
	allowAll, platformAll, entryAB, entryG := ids.New(), ids.New(), ids.New(), ids.New()
	raw, err := sql.Open("sqlite", dbPath+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []struct {
		q    string
		args []any
	}{
		{`INSERT INTO tenant (id, kind, name, status, created_at) VALUES (?, 'individual', ?, 'active', ?)`, []any{tenant, alex.DisplayName, at}},
		{`INSERT INTO person (id, display_name, external_id, is_platform_admin, status, default_tenant_id) VALUES (?, ?, ?, 1, 'active', ?)`,
			[]any{person, alex.DisplayName, alex.ExternalID, tenant}},
		{`INSERT INTO membership (person_id, tenant_id, role, since) VALUES (?, ?, 'admin', ?)`, []any{person, tenant, at}},
		{`INSERT INTO pack (id, adapter_kind, title, target_kinds, content_hash, loaded_at) VALUES ('fake', 'cli', 'Fake', '[]', 'h', ?)`, []any{at}},
		{`INSERT INTO policy (id, tenant_id, name, current_version_id, created_at) VALUES (?, NULL, 'platform', NULL, ?)`, []any{ppol, at}},
		{`INSERT INTO policy_version (id, policy_id, tenant_id, number, author_person_id, reason, created_at) VALUES (?, ?, NULL, 1, ?, 'before 0011', ?)`, []any{pver, ppol, person, at}},
		{`UPDATE policy SET current_version_id = ? WHERE id = ?`, []any{pver, ppol}},
		{`INSERT INTO rule (id, policy_version_id, tenant_id, position, effect, subject_kind, subject_id, pack_id, command_pattern)
VALUES (?, ?, NULL, 1, 'allow', 'tenant', NULL, 'fake', '*')`, []any{platformAll, pver}},
		{`INSERT INTO policy (id, tenant_id, name, current_version_id, created_at) VALUES (?, ?, 'tenant', NULL, ?)`, []any{pol, tenant, at}},
		{`INSERT INTO policy_version (id, policy_id, tenant_id, number, author_person_id, reason, created_at) VALUES (?, ?, ?, 1, ?, 'before 0011', ?)`, []any{ver, pol, tenant, person, at}},
		{`UPDATE policy SET current_version_id = ? WHERE id = ?`, []any{ver, pol}},
		{`INSERT INTO rule (id, policy_version_id, tenant_id, position, effect, subject_kind, subject_id, pack_id, command_pattern)
VALUES (?, ?, ?, 1, 'allow', 'tenant', ?, 'fake', 'echo')`, []any{allowAll, ver, tenant, tenant}},
		{`INSERT INTO whitelist_entry (id, policy_version_id, tenant_id, position, subject_kind, subject_id, pack_id, target_kind, pattern)
VALUES (?, ?, ?, 1, 'tenant', ?, 'fake', 'repository', 'a/b')`, []any{entryAB, ver, tenant, tenant}},
		{`INSERT INTO whitelist_entry (id, policy_version_id, tenant_id, position, subject_kind, subject_id, pack_id, target_kind, pattern)
VALUES (?, ?, ?, 2, 'tenant', ?, 'fake', 'repository', 'g/*')`, []any{entryG, ver, tenant, tenant}},
	} {
		if _, err := raw.Exec(s.q, s.args...); err != nil {
			raw.Close()
			t.Fatalf("%s: %v", s.q, err)
		}
	}
	raw.Close()

	e := &env{t: t, dir: dir, packs: packs, noEnvironments: true}
	e.start(nil)
	e.tenant = tenant
	if e.core.LocalPerson().ID != person {
		t.Fatalf("a new person was created: %s", e.core.LocalPerson().ID)
	}
	set := e.current(tenant)
	if set == nil || len(set.Whitelist) != 2 {
		t.Fatalf("current set %+v", set)
	}
	for _, en := range set.Whitelist {
		if en.Access != storage.AccessRead {
			t.Errorf("entry %s reads access %q after the upgrade", en.Pattern, en.Access)
		}
	}
	e.conn = e.addConnection(tenant, fakebackend.Host, "")
	e.enable(tenant, "echo")

	repos := []string{"a/b", "g/x", "g/x/y", "w/x", "a/c"}
	want := map[string]bool{"a/b": true, "g/x": true, "g/x/y": true}
	before := map[string]string{}
	for _, repo := range repos {
		before[repo] = e.readOutcome(repo)
		if allowed := strings.HasPrefix(before[repo], "exit 0;"); allowed != want[repo] {
			t.Errorf("after the upgrade, echo on %s: %s", repo, before[repo])
		}
	}
	if !strings.Contains(before["a/b"], "entry "+entryAB) || !strings.Contains(before["g/x"], "entry "+entryG) {
		t.Errorf("the decisions name other entries: %v", before)
	}

	// Write entries at the tenant (exact) and the platform (a ceiling):
	// every read decides as before, the platform's empty read whitelist
	// still sets no ceiling, and the tenant's write entry lets no read of
	// w/x through.
	e.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+tenant+"/policy/whitelist", entryBody("w/x", "access", "write"))
	e.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/whitelist", entryBody("w/*", "access", "write"))
	for _, repo := range repos {
		got := e.readOutcome(repo)
		// A new version gives its rules and entries new ids, so compare
		// what the decision says, not the ids.
		if !sameButVersion(got, before[repo]) {
			t.Errorf("echo on %s changed with write entries:\nbefore %s\nafter  %s", repo, before[repo], got)
		}
		if allowed := strings.HasPrefix(got, "exit 0;"); allowed != want[repo] {
			t.Errorf("echo on %s with write entries: %s", repo, got)
		}
	}
}

// sameButVersion reports whether two outcomes differ only in the ids of
// the rules and entries they name, which a new policy version renews.
func sameButVersion(a, b string) bool {
	norm := func(s string) string {
		var out []string
		for _, w := range strings.Fields(s) {
			if len(w) >= 20 && strings.Trim(w, "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz();,") == "" {
				w = "<id>"
			}
			out = append(out, w)
		}
		return strings.Join(out, " ")
	}
	return norm(a) == norm(b)
}

// TestWriteEntriesAdminAPI: the admin API takes access write (D146) on a
// tenant's, a profile's and the platform's whitelist, refuses every other
// access value and a pattern D149 refuses, shows the access on every view,
// keeps a read and a write entry for one target apart, carries the access
// through a rollback, and a write entry changes no read: not at the tenant,
// and not at the platform, whose empty read whitelist stays no ceiling.
func TestWriteEntriesAdminAPI(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	e.enable(e.tenant, "echo")
	tpath := "/tenants/" + e.tenant + "/policy/whitelist"
	repos := []string{"a/b", "g/x", "w/x", "w/y"}
	before := map[string]string{}
	for _, repo := range repos {
		before[repo] = e.readOutcome(repo)
	}
	start := e.current(e.tenant).Version.Number

	// Hostile access values, at the tenant and the platform.
	for _, bad := range []string{"Write", "WRITE", "rw", "", " write", "write ", "admin", "write\x1b[0m", "write\x00",
		"wr" + string(rune(0x131)) + "te", "write" + string(rune(0x202E)), string(rune(0xFF57)) + "rite"} {
		e.apiCode(alex, 422, "invalid_access", "POST", tpath, entryBody("w/x", "access", bad))
		e.apiCode(alex, 422, "invalid_access", "POST", "/platform/policy/whitelist", entryBody("w/*", "access", bad))
	}
	// A JSON value that is not a string is refused by the decoder.
	b := entryBody("w/x")
	b["access"] = true
	if status, _, _ := e.api(alex, "POST", tpath, b); status == http.StatusCreated {
		t.Error("access true was taken")
	}
	// D149: a tenant's write entry is exact; group/* only at the platform
	// for tenants; a platform profile's entry is exact too.
	e.apiCode(alex, 422, "invalid_pattern", "POST", tpath, entryBody("w/*", "access", "write"))
	e.apiOK(alex, http.StatusCreated, "POST", "/platform/profiles", map[string]string{"name": "writers", "reason": reason("a platform profile")})
	e.apiCode(alex, 422, "invalid_pattern", "POST", "/platform/policy/whitelist", entryBody("w/*", "access", "write", "subject_kind", "profile", "subject_id", "writers"))
	e.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/whitelist", entryBody("w/x", "access", "write", "subject_kind", "profile", "subject_id", "writers"))
	if n := e.current(e.tenant).Version.Number; n != start {
		t.Fatalf("a refused entry made tenant version %d", n)
	}

	d := detail(t, e.apiOK(alex, http.StatusCreated, "POST", tpath, entryBody("w/x", "access", "write")))
	writeVersion := d.Version.Number
	var write *admin.WhitelistEntryView
	for i := range d.Whitelist {
		if d.Whitelist[i].Pattern == "w/x" {
			write = &d.Whitelist[i]
		} else if d.Whitelist[i].Access != storage.AccessRead {
			t.Errorf("entry %s shows access %q", d.Whitelist[i].Pattern, d.Whitelist[i].Access)
		}
	}
	if write == nil || write.Access != storage.AccessWrite {
		t.Fatalf("the write entry %+v", d.Whitelist)
	}
	e.apiCode(alex, 409, "duplicate_entry", "POST", tpath, entryBody("w/x", "access", "write"))
	// "read" given is the default, and a read entry for the same target is
	// another entry.
	d = detail(t, e.apiOK(alex, http.StatusCreated, "POST", tpath, entryBody("w/y", "access", "read")))
	if last := d.Whitelist[len(d.Whitelist)-1]; last.Pattern != "w/y" || last.Access != storage.AccessRead {
		t.Errorf("an explicit read entry %+v", last)
	}
	before["w/y"] = "" // a read entry for w/y now lets echo through: it is not a write entry
	pd := detail(t, e.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/whitelist", entryBody("w/*", "access", "write")))
	if last := pd.Whitelist[len(pd.Whitelist)-1]; last.Pattern != "w/*" || last.Access != storage.AccessWrite || last.TenantID != nil {
		t.Errorf("the platform's write entry %+v", last)
	}

	// No read changed: the platform's write entries set no read ceiling, and
	// the tenant's write entry for w/x lets no read of w/x through.
	for _, repo := range repos {
		if before[repo] == "" {
			continue
		}
		if got := e.readOutcome(repo); !sameButVersion(got, before[repo]) {
			t.Errorf("echo on %s changed:\nbefore %s\nafter  %s", repo, before[repo], got)
		}
	}
	if got := e.readOutcome("w/y"); !strings.HasPrefix(got, "exit 0;") {
		t.Errorf("echo on w/y with a read entry: %s", got)
	}

	// Every view shows the access: the policy, the caller's own view.
	var view admin.PolicyDetailView
	_ = json.Unmarshal(e.apiOK(alex, http.StatusOK, "GET", "/tenants/"+e.tenant+"/policy", nil), &view)
	seen := map[string]string{}
	for _, en := range view.Whitelist {
		seen[en.Pattern+" "+en.Access] = en.ID
	}
	if seen["w/x write"] == "" || seen["w/y read"] == "" || seen["a/b read"] == "" {
		t.Errorf("policy view %v", seen)
	}

	// Remove the write entry by id, then roll back: the write entry is
	// back, still a write entry.
	d = detail(t, e.apiOK(alex, http.StatusCreated, "POST", tpath+"/"+seen["w/x write"]+"/remove", map[string]string{"reason": reason("drop the write entry")}))
	for _, en := range d.Whitelist {
		if en.Access == storage.AccessWrite {
			t.Errorf("a write entry is left: %+v", en)
		}
	}
	d = detail(t, e.apiOK(alex, http.StatusOK, "POST", "/tenants/"+e.tenant+"/policy/rollback", map[string]any{"version": writeVersion, "reason": reason("back to the write entry")}))
	found := false
	for _, en := range d.Whitelist {
		found = found || (en.Pattern == "w/x" && en.Access == storage.AccessWrite)
	}
	if !found {
		t.Errorf("after the rollback %+v", d.Whitelist)
	}
	if got := e.readOutcome("w/x"); !sameButVersion(got, before["w/x"]) {
		t.Errorf("echo on w/x after the rollback:\nbefore %s\nafter  %s", before["w/x"], got)
	}
	if r := e.exec("fake", "echo", "-R", "w/x"); r.ExitCode != wire.ExitDenied {
		t.Errorf("a write entry let a read through: %+v", r)
	}
}

// TestWriteEntriesBundle: an export leaves write entries out and counts
// them, so its text is the text of the same policy without them (the
// version number aside); an import plan shows a current write entry it
// drops with its access; a bundle that carries access write is refused.
func TestWriteEntriesBundle(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	tpath := "/tenants/" + e.tenant + "/policy/whitelist"
	plain := e.exportBundle(alex, e.tenant, "")
	if plain.WriteEntriesSkipped != 0 || strings.Contains(plain.Bundle, "access") {
		t.Fatalf("export with no write entries %+v", plain)
	}
	n := e.current(e.tenant).Version.Number
	e.apiOK(alex, http.StatusCreated, "POST", tpath, entryBody("w/x", "access", "write"))
	e.apiOK(alex, http.StatusCreated, "POST", tpath, entryBody("a/b", "access", "write"))
	with := e.exportBundle(alex, e.tenant, "")
	if with.WriteEntriesSkipped != 2 || with.Version != n+2 {
		t.Fatalf("export with two write entries: skipped %d, version %d", with.WriteEntriesSkipped, with.Version)
	}
	versionLine := func(v int) string { return fmt.Sprintf("\nversion: %d\n", v) }
	if !strings.Contains(with.Bundle, versionLine(n+2)) ||
		strings.Replace(with.Bundle, versionLine(n+2), versionLine(n), 1) != plain.Bundle {
		t.Errorf("the export changed beyond its version:\n%s\nwas\n%s", with.Bundle, plain.Bundle)
	}

	// Bundles do not manage write entries: planning the plain bundle against
	// a version with write entries lists them as kept, never removed, and
	// the import carries them into the new version unchanged, with a
	// platform write entry and a read entry the file does not hold (which
	// the import drops, as before).
	e.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/whitelist", entryBody("w/*", "access", "write"))
	e.apiOK(alex, http.StatusCreated, "POST", tpath, entryBody("r/s"))
	platformBefore := e.current("")
	writes := func(set *storage.PolicySet) []string {
		var out []string
		for _, en := range set.Whitelist {
			if en.Access == storage.AccessWrite {
				out = append(out, fmt.Sprintf("%s %s %s %s %v %s", en.SubjectKind, en.SubjectID, en.TargetKind, en.Pattern, en.EnvironmentIDs, en.ParentTarget))
			}
		}
		return out
	}
	wantWrites := writes(e.current(e.tenant))
	if len(wantWrites) != 2 {
		t.Fatalf("tenant write entries %v", wantWrites)
	}
	plan := e.planBundle(alex, e.tenant, plain.Bundle)
	for _, r := range plan.Whitelist.Removed {
		if r.Access == storage.AccessWrite {
			t.Errorf("the plan removes a write entry: %+v", r)
		}
	}
	if len(plan.Whitelist.Removed) != 1 || plan.Whitelist.Removed[0].Pattern != "r/s" || len(plan.Whitelist.WriteKept) != 2 ||
		plan.Whitelist.Kept != len(e.current(e.tenant).Whitelist)-3 {
		t.Errorf("plan removed %+v, write kept %+v, kept %d", plan.Whitelist.Removed, plan.Whitelist.WriteKept, plan.Whitelist.Kept)
	}
	for _, k := range plan.Whitelist.WriteKept {
		if k.Access != storage.AccessWrite || k.ID == nil || k.Source != nil || k.Message == nil || *k.Message != "kept: write entries are not managed by bundles" {
			t.Errorf("a kept write entry %+v", k)
		}
	}
	imp := e.importBundle(alex, e.tenant, plain.Bundle, plan)
	if len(imp.Plan.Whitelist.WriteKept) != 2 {
		t.Errorf("import plan %+v", imp.Plan.Whitelist)
	}
	after := e.current(e.tenant)
	if got := writes(after); !slices.Equal(got, wantWrites) {
		t.Errorf("write entries after the import %v, want %v", got, wantWrites)
	}
	for _, en := range after.Whitelist {
		if en.Pattern == "r/s" {
			t.Errorf("the read entry the file does not hold was kept: %+v", en)
		}
	}
	if p := e.current(""); p.Version.ID != platformBefore.Version.ID || len(writes(p)) != 1 {
		t.Errorf("the platform's policy changed: %+v", p.Version)
	}
	// A personal file's import keeps them too, and a file with a leading
	// byte order mark (D151) plans as the file without it.
	local := "schema: tg-team-policy/v1\nname: mine\nversion: 1\nwhitelist:\n  - subject:\n      kind: tenant\n    pack: fake\n    target_kind: repository\n    pattern: p/q\n"
	var lp admin.BundlePlanView
	_ = json.Unmarshal(e.apiOK(alex, http.StatusOK, "POST", "/tenants/"+e.tenant+"/policy/import-plan",
		map[string]string{"bundle": string(rune(0xFEFF)) + plain.Bundle, "local": string(rune(0xFEFF)) + local}), &lp)
	if len(lp.Whitelist.WriteKept) != 2 || len(lp.Whitelist.Removed) != 0 || len(lp.Whitelist.Added) != 1 || lp.LocalSHA256 == nil {
		t.Fatalf("a plan with a personal file: %+v", lp.Whitelist)
	}
	bomPlan := e.planBundle(alex, e.tenant, string(rune(0xFEFF))+plain.Bundle)
	noBom := e.planBundle(alex, e.tenant, plain.Bundle)
	if bomPlan.SHA256 == noBom.SHA256 || len(bomPlan.Whitelist.Added) != len(noBom.Whitelist.Added) ||
		bomPlan.Whitelist.Kept != noBom.Whitelist.Kept || len(bomPlan.Whitelist.WriteKept) != 2 || bomPlan.Rules.Kept != noBom.Rules.Kept {
		t.Errorf("with a byte order mark %+v\nwithout %+v", bomPlan, noBom)
	}
	body := importBody(string(rune(0xFEFF))+plain.Bundle, bomPlan)
	body["local"], body["local_sha256"] = string(rune(0xFEFF))+local, *lp.LocalSHA256
	body["sha256"], body["expect_version"] = lp.SHA256, lp.BaseVersion
	e.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+e.tenant+"/policy/import", body)
	if got := writes(e.current(e.tenant)); !slices.Equal(got, wantWrites) {
		t.Errorf("write entries after the personal import %v, want %v", got, wantWrites)
	}
	// A byte order mark anywhere else is refused.
	e.apiCode(alex, 422, "invalid_bundle", "POST", "/tenants/"+e.tenant+"/policy/import-plan",
		map[string]string{"bundle": strings.Replace(plain.Bundle, "\nwhitelist:", "\n"+string(rune(0xFEFF))+"whitelist:", 1)})

	// A bundle carrying a write entry is refused, as a team file and as a
	// personal file.
	anchor := "    pattern: a/b\n"
	if !strings.Contains(plain.Bundle, anchor) {
		t.Fatalf("the export has no entry a/b:\n%s", plain.Bundle)
	}
	for _, value := range []string{"write", "Write", "rw"} {
		text := strings.Replace(plain.Bundle, anchor, anchor+"    access: "+value+"\n", 1)
		e.apiCode(alex, 422, "invalid_bundle", "POST", "/tenants/"+e.tenant+"/policy/import-plan", map[string]string{"bundle": text})
		e.apiCode(alex, 422, "invalid_bundle", "POST", "/tenants/"+e.tenant+"/policy/import-plan", map[string]string{"bundle": plain.Bundle, "local": text})
	}
}
