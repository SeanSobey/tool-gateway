package main

import (
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
)

// TestE2ERemoveByValue: a rule's and an entry's id
// change with every policy version, so tg admin whitelist remove and policy
// rule remove also find one by value in the current version: two removals
// from one list both work; a value no row has, or two rows have, is
// refused; an id and flags together are a usage error; removal by id still
// works.
func TestE2ERemoveByValue(t *testing.T) {
	t.Parallel()
	e := newE2E(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	why := []string{"--reason", "an end-to-end removal by value"}
	cmd := func(args ...string) []string { return append(args, why...) }

	for _, p := range []string{"x/1", "x/2"} {
		e.mustTG(0, cmd("admin", "whitelist", "add", "--pack", "fake", "--kind", "repository", "--pattern", p)...)
	}
	for _, p := range []string{"x/1", "x/2"} {
		out, _ := e.mustTG(0, cmd("admin", "whitelist", "remove", "--pack", "fake", "--kind", "repository", "--pattern", p)...)
		if !strings.Contains(out, "whitelist entry ") || !strings.Contains(out, " removed") {
			t.Errorf("remove %s: %s", p, out)
		}
	}
	out, _ := e.mustTG(0, "admin", "whitelist", "list")
	if strings.Contains(out, "x/1") || strings.Contains(out, "x/2") || !strings.Contains(out, "a/b") {
		t.Errorf("after two removals by value: %s", out)
	}
	// Exact: the case of the pattern, an environment the entry does not
	// have, and a missing value are no match.
	if _, errOut := e.mustTG(exitFailed, cmd("admin", "whitelist", "remove", "--pack", "fake", "--kind", "repository", "--pattern", "A/B")...); !strings.Contains(errOut, "entry_not_found") {
		t.Errorf("a pattern in another case: %s", errOut)
	}
	if _, errOut := e.mustTG(exitFailed, cmd("admin", "whitelist", "remove", "--pack", "fake", "--kind", "repository", "--pattern", "a/b", "--env", "dev")...); !strings.Contains(errOut, "entry_not_found") {
		t.Errorf("an environment the entry does not have: %s", errOut)
	}
	if _, errOut := e.mustTG(exitUsage, cmd("admin", "whitelist", "remove", "--pack", "fake", "--kind", "repository")...); !strings.Contains(errOut, "needs --pack, --kind and --pattern") {
		t.Errorf("no pattern: %s", errOut)
	}
	if _, errOut := e.mustTG(exitUsage, cmd("admin", "whitelist", "remove", "some-id", "--pack", "fake", "--kind", "repository", "--pattern", "a/b")...); !strings.Contains(errOut, "not both") {
		t.Errorf("an id and flags: %s", errOut)
	}

	// Rules: rules that differ only in their limits (with the imported
	// policy's rule for show, three) are ambiguous; one that matches is
	// removed, and the next one too.
	for _, l := range []string{`{"timeout_seconds":10}`, `{"timeout_seconds":11}`} {
		e.mustTG(0, cmd("admin", "policy", "rule", "add", "--effect", "allow", "--pack", "fake", "--command", "show", "--limits", l)...)
	}
	_, errOut := e.mustTG(exitFailed, cmd("admin", "policy", "rule", "remove", "--effect", "allow", "--pack", "fake", "--command", "show")...)
	if !strings.Contains(errOut, "ambiguous_match") || !strings.Contains(errOut, "3 rules match exactly") {
		t.Errorf("two matching rules: %s", errOut)
	}
	for _, c := range []string{"sleep", "flood"} {
		e.mustTG(0, cmd("admin", "policy", "rule", "add", "--effect", "deny", "--pack", "fake", "--command", c)...)
	}
	for _, c := range []string{"sleep", "flood"} {
		out, _ := e.mustTG(0, cmd("admin", "policy", "rule", "remove", "--effect", "deny", "--pack", "fake", "--command", c)...)
		if !strings.Contains(out, " removed") {
			t.Errorf("remove the deny on %s: %s", c, out)
		}
	}
	out, _ = e.mustTG(0, "admin", "policy", "show")
	if strings.Contains(out, "deny") {
		t.Errorf("a deny rule is left: %s", out)
	}

	// By id, as before.
	out, _ = e.mustTG(0, "admin", "whitelist", "list", "--json")
	var id string
	for _, item := range jsonLines(t, out) {
		if item["pattern"] == "a/b" {
			id, _ = item["id"].(string)
		}
	}
	if id == "" {
		t.Fatalf("no a/b entry: %s", out)
	}
	e.mustTG(0, cmd("admin", "whitelist", "remove", id)...)
}

// TestAdminNounHelp: tg admin <noun> --help, help, or
// --help after the verb prints that noun's lines, needing no core; an
// unknown noun is a usage error.
func TestAdminNounHelp(t *testing.T) {
	for _, args := range [][]string{{"whitelist", "--help"}, {"whitelist", "help"}, {"whitelist", "remove", "--help"}, {"whitelist", "-h"}} {
		var out, errOut strings.Builder
		if code := adminMain(args, &out, &errOut, connectDeps{}); code != exitOK {
			t.Errorf("%v: exit %d, stderr %s", args, code, errOut.String())
		}
		text := out.String()
		if !strings.Contains(text, "Usage: tg admin whitelist") || !strings.Contains(text, "whitelist remove --pack P --kind K --pattern PAT") ||
			strings.Contains(text, "tenant list") || strings.Contains(text, "unknown admin command") {
			t.Errorf("%v printed:\n%s", args, text)
		}
	}
	var out, errOut strings.Builder
	if code := adminMain([]string{"connection", "--help"}, &out, &errOut, connectDeps{}); code != exitOK ||
		!strings.Contains(out.String(), "connection add --pack P") || !strings.Contains(out.String(), "[--credential C] --reason R") ||
		!strings.Contains(out.String(), "connection disable") || strings.Contains(out.String(), "credential set") {
		t.Errorf("connection --help: %d\n%s", code, out.String())
	}
	out.Reset()
	errOut.Reset()
	if code := adminMain([]string{"nosuch", "--help"}, &out, &errOut, connectDeps{}); code != exitUsage || !strings.Contains(errOut.String(), `no admin command starts with "nosuch"`) {
		t.Errorf("an unknown noun: %d %s", code, errOut.String())
	}
}
