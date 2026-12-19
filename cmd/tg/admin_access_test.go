package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
)

// TestE2EWhitelistSecondaryWrite (D153): with a copy of
// the shipped twg pack, tg admin whitelist add --access write takes a
// project key and a page id inside a site (--parent) at the tenant, a
// tenant profile and the platform's profile, and "*" only with --platform
// and no --profile; list shows them; remove by value finds each by kind,
// parent, pattern and access.
func TestE2EWhitelistSecondaryWrite(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	packs := filepath.Join(t.TempDir(), "packs")
	if err := fakebackend.WritePack(packs, fakebackend.PackOptions{}); err != nil {
		t.Fatal(err)
	}
	copyTrialPack(t, packs, "twg", [][2]string{
		{"windows: twg.exe", "windows: " + fakebackend.Name + ".exe"},
		{"linux: twg\n", "linux: " + fakebackend.Name + "\n"},
		{"    NO_COLOR: \"1\"\n", "    NO_COLOR: \"1\"\n    FAKEBK_VERSION: \"1.4.6\"\n"},
	})
	if err := fakebackend.WriteConfig(home, packs); err != nil {
		t.Fatal(err)
	}
	e := &e2e{t: t, home: home, cwd: t.TempDir()}
	t.Cleanup(e.stopCore)
	const site = "jira.example.test"
	why := []string{"--reason", "an end-to-end secondary write entry"}
	add := func(want int, args ...string) string {
		t.Helper()
		_, errOut := e.mustTG(want, append(append([]string{"admin", "whitelist", "add", "--pack", "twg", "--parent", site, "--access", "write"}, args...), why...)...)
		return errOut
	}
	e.mustTG(0, append([]string{"admin", "profile", "create", "--name", "bug"}, why...)...)
	e.mustTG(0, append([]string{"admin", "profile", "create", "--platform", "--name", "writers"}, why...)...)

	for _, kind := range []string{"project", "page"} {
		for _, where := range [][]string{nil, {"--profile", "bug"}, {"--platform", "--profile", "writers"}} {
			if errOut := add(exitFailed, append([]string{"--kind", kind, "--pattern", "*"}, where...)...); !strings.Contains(errOut, "invalid_pattern") {
				t.Errorf("%s * %v: %s", kind, where, errOut)
			}
		}
		add(0, "--platform", "--kind", kind, "--pattern", "*")
	}
	add(0, "--kind", "project", "--pattern", "ABC")
	add(0, "--kind", "page", "--pattern", "12345")
	add(0, "--profile", "bug", "--kind", "page", "--pattern", "12345")
	add(0, "--platform", "--profile", "writers", "--kind", "page", "--pattern", "12345")
	if errOut := add(exitFailed, "--kind", "page", "--pattern", "ENG"); !strings.Contains(errOut, "invalid_pattern") || !strings.Contains(errOut, "confluence-id") {
		t.Errorf("a page key that is not an id: %s", errOut)
	}
	if errOut := add(exitFailed, "--kind", "project", "--pattern", "ABC-1"); !strings.Contains(errOut, "invalid_pattern") {
		t.Errorf("an issue key as a project: %s", errOut)
	}

	list := func(platform bool) map[string]bool {
		t.Helper()
		args := []string{"admin", "whitelist", "list", "--json"}
		if platform {
			args = append(args, "--platform")
		}
		out, _ := e.mustTG(0, args...)
		got := map[string]bool{}
		for _, item := range jsonLines(t, out) {
			parent, _ := item["parent_target"].(string)
			got[item["subject_kind"].(string)+" "+item["target_kind"].(string)+" "+item["pattern"].(string)+" "+parent+" "+item["access"].(string)] = true
		}
		return got
	}
	tl, pl := list(false), list(true)
	for _, want := range []string{"tenant project ABC " + site + " write", "tenant page 12345 " + site + " write", "profile page 12345 " + site + " write"} {
		if !tl[want] {
			t.Errorf("no tenant entry %q in %v", want, tl)
		}
	}
	for _, want := range []string{"tenant project * " + site + " write", "tenant page * " + site + " write", "profile page 12345 " + site + " write"} {
		if !pl[want] {
			t.Errorf("no platform entry %q in %v", want, pl)
		}
	}

	// Remove by value: the parent and the access are part of the value.
	remove := func(want int, args ...string) string {
		t.Helper()
		_, errOut := e.mustTG(want, append(append([]string{"admin", "whitelist", "remove", "--pack", "twg"}, args...), why...)...)
		return errOut
	}
	if errOut := remove(exitFailed, "--kind", "page", "--pattern", "12345", "--parent", site); !strings.Contains(errOut, "entry_not_found") {
		t.Errorf("remove without --access write: %s", errOut)
	}
	remove(0, "--kind", "page", "--pattern", "12345", "--parent", site, "--access", "write")
	remove(0, "--platform", "--kind", "page", "--pattern", "*", "--parent", site, "--access", "write")
	if tl = list(false); tl["tenant page 12345 "+site+" write"] || !tl["profile page 12345 "+site+" write"] {
		t.Errorf("after removing the tenant's page entry: %v", tl)
	}
}

// TestE2EExportSkipsWriteSwitches (D146): with the fake
// pack's writes on and its write push enabled, tg admin policy export leaves
// the switch out and says so on standard error, and --json counts it.
func TestE2EExportSkipsWriteSwitches(t *testing.T) {
	t.Parallel()
	e := newE2E(t, fakebackend.PackOptions{}, fakebackend.AllowAll, "writes:\n  enabled: [fake]")
	why := []string{"--reason", "an end-to-end write switch"}
	e.mustTG(0, append([]string{"admin", "command", "review", "fake", "push"}, why...)...)
	e.mustTG(0, append([]string{"admin", "command", "enable", "fake", "push"}, why...)...)
	file := filepath.Join(t.TempDir(), "team.yaml")
	_, errOut := e.mustTG(0, "admin", "policy", "export", "--out", file)
	if !strings.Contains(errOut, "tg: 1 enabled write command(s) left out: a bundle never enables a write") {
		t.Errorf("export notes: %s", errOut)
	}
	out, _ := e.mustTG(0, "admin", "policy", "export", "--out", filepath.Join(t.TempDir(), "again.yaml"), "--json")
	if !strings.Contains(strings.ReplaceAll(out, " ", ""), `"write_switches_skipped":1`) {
		t.Errorf("export --json: %s", out)
	}
}

// TestE2EWhitelistAccess (D146 to D149): tg admin whitelist
// add --access write works at the tenant (with --env), the platform (with
// --subject-tenant and --profile) and refuses what D149 refuses; hostile
// access values are refused; list shows the access (table and --json); an
// export says it left write entries out; remove by value finds an entry by
// its access too (none given: the read entry), so a read and a write entry
// for one target are removed one at a time.
func TestE2EWhitelistAccess(t *testing.T) {
	t.Parallel()
	e := newE2E(t, fakebackend.PackOptions{HasEnvironments: true}, "")
	why := []string{"--reason", "an end-to-end write whitelist"}
	cmd := func(args ...string) []string { return append(args, why...) }
	add := func(want int, args ...string) (string, string) {
		t.Helper()
		return e.mustTG(want, cmd(append([]string{"admin", "whitelist", "add", "--pack", "fake", "--kind", "repository"}, args...)...)...)
	}
	remove := func(want int, args ...string) (string, string) {
		t.Helper()
		return e.mustTG(want, cmd(append([]string{"admin", "whitelist", "remove", "--pack", "fake", "--kind", "repository"}, args...)...)...)
	}
	// entries lists the current entries as "pattern access env" lines.
	entries := func(platform bool) map[string]string {
		t.Helper()
		args := []string{"admin", "whitelist", "list", "--json"}
		if platform {
			args = append(args, "--platform")
		}
		out, _ := e.mustTG(0, args...)
		got := map[string]string{}
		for _, item := range jsonLines(t, out) {
			env := ""
			if ref, ok := item["environment"].(map[string]any); ok {
				env, _ = ref["label"].(string)
			}
			subject := ""
			if s, ok := item["subject_kind"].(string); ok && s == "profile" {
				subject = "profile "
			}
			got[subject+item["pattern"].(string)+" "+item["access"].(string)+" "+env] = item["id"].(string)
		}
		return got
	}

	// The tenant: a write entry, a read entry for the same target, and a
	// write entry for one environment.
	add(0, "--pattern", "w/x", "--access", "write")
	add(0, "--pattern", "w/x")
	add(0, "--pattern", "w/y", "--access", "write", "--env", "uat")
	add(0, "--pattern", "w/z", "--access", "read")
	if _, errOut := add(exitFailed, "--pattern", "w/x", "--access", "write"); !strings.Contains(errOut, "duplicate_entry") {
		t.Errorf("the same write entry again: %s", errOut)
	}
	// D149: a tenant's write entry is one exact project.
	if _, errOut := add(exitFailed, "--pattern", "w/*", "--access", "write"); !strings.Contains(errOut, "invalid_pattern") {
		t.Errorf("a tenant write entry w/*: %s", errOut)
	}
	// Hostile access values.
	for _, bad := range []string{"Write", "WRITE", "rw", "", " write", "write\x1b[0m", "wr" + string(rune(0x131)) + "te", "write" + string(rune(0x202E))} {
		if _, errOut := add(exitFailed, "--pattern", "w/q", "--access", bad); !strings.Contains(errOut, "invalid_access") {
			t.Errorf("access %q: %s", bad, errOut)
		}
	}
	got := entries(false)
	for _, want := range []string{"w/x write ", "w/x read ", "w/y write uat", "w/z read "} {
		if got[want] == "" {
			t.Errorf("no entry %q in %v", want, got)
		}
	}
	if len(got) != 4 {
		t.Errorf("entries %v", got)
	}
	out, _ := e.mustTG(0, "admin", "whitelist", "list")
	if !strings.Contains(out, "ACCESS") || !strings.Contains(out, "write") {
		t.Errorf("whitelist list:\n%s", out)
	}
	var tenantID string
	out, _ = e.mustTG(0, "admin", "whitelist", "list", "--json")
	for _, item := range jsonLines(t, out) {
		tenantID, _ = item["subject_id"].(string) // a tenant entry's subject is its tenant
	}
	if tenantID == "" {
		t.Fatalf("no tenant id in %s", out)
	}

	// The platform: group/* for every tenant and for one, exact for a
	// profile.
	add(0, "--platform", "--pattern", "w/*", "--access", "write")
	add(0, "--platform", "--subject-tenant", tenantID, "--pattern", "v/*", "--access", "write")
	e.mustTG(0, cmd("admin", "profile", "create", "--platform", "--name", "writers")...)
	if _, errOut := add(exitFailed, "--platform", "--profile", "writers", "--pattern", "w/*", "--access", "write"); !strings.Contains(errOut, "invalid_pattern") {
		t.Errorf("a profile write entry w/*: %s", errOut)
	}
	add(0, "--platform", "--profile", "writers", "--pattern", "w/x", "--access", "write")
	pgot := entries(true)
	for _, want := range []string{"w/* write ", "v/* write ", "profile w/x write "} {
		if pgot[want] == "" {
			t.Errorf("no platform entry %q in %v", want, pgot)
		}
	}

	// The export leaves the two write entries out and says so.
	file := filepath.Join(t.TempDir(), "team.yaml")
	_, errOut := e.mustTG(0, "admin", "policy", "export", "--out", file)
	if !strings.Contains(errOut, "2 write whitelist entr") {
		t.Errorf("export notes: %s", errOut)
	}
	// Bundles do not manage write entries: the plan lists them as kept,
	// in text and in --json, and never as removed.
	out, _ = e.mustTG(0, "admin", "policy", "import", "--file", file, "--dry-run", "--reason", "an end-to-end write whitelist")
	removed := out
	if i := strings.Index(out, "\nRules:"); i > 0 {
		removed = out[:i]
	}
	if !strings.Contains(out, "Write whitelist entries: 2 kept (write entries are not managed by bundles)") ||
		strings.Count(out, "(kept: write entries are not managed by bundles)") != 2 || strings.Contains(removed, "access write") {
		t.Errorf("dry run:\n%s", out)
	}
	out, _ = e.mustTG(0, "admin", "policy", "import", "--file", file, "--dry-run", "--json", "--reason", "an end-to-end write whitelist")
	if strings.Count(out, `"kept: write entries are not managed by bundles"`) != 2 || !strings.Contains(out, `"write_kept"`) {
		t.Errorf("dry run --json:\n%s", out)
	}

	// Remove by value: no --access is the read entry, --access write the
	// write entry; an environment must match as before.
	if _, errOut := remove(exitUsage, "--pattern", "w/x", "--access", "Write"); !strings.Contains(errOut, "--access is read or write") {
		t.Errorf("remove with access Write: %s", errOut)
	}
	remove(0, "--pattern", "w/x")
	got = entries(false)
	if got["w/x read "] != "" || got["w/x write "] == "" {
		t.Errorf("after removing the read entry w/x: %v", got)
	}
	if _, errOut := remove(exitFailed, "--pattern", "w/x"); !strings.Contains(errOut, "entry_not_found") {
		t.Errorf("no read entry w/x is left: %s", errOut)
	}
	remove(0, "--pattern", "w/x", "--access", "write")
	if _, errOut := remove(exitFailed, "--pattern", "w/y", "--access", "write"); !strings.Contains(errOut, "entry_not_found") {
		t.Errorf("w/y without its environment: %s", errOut)
	}
	if _, errOut := remove(exitFailed, "--pattern", "w/y", "--env", "uat"); !strings.Contains(errOut, "entry_not_found") {
		t.Errorf("w/y as a read entry: %s", errOut)
	}
	remove(0, "--pattern", "w/y", "--access", "write", "--env", "uat")
	remove(0, "--pattern", "w/z", "--access", "read")
	if got = entries(false); len(got) != 0 {
		t.Errorf("entries left %v", got)
	}
	remove(0, "--platform", "--pattern", "w/*", "--access", "write")
	remove(0, "--platform", "--subject-tenant", tenantID, "--pattern", "v/*", "--access", "write")
	remove(0, "--platform", "--profile", "writers", "--pattern", "w/x", "--access", "write")
	if pgot = entries(true); len(pgot) != 0 {
		t.Errorf("platform entries left %v", pgot)
	}
}
