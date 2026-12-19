package main

import (
	"bytes"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/packfixture"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// tg approve and tg approvals (D153).

// approvePrompter answers tg approve's questions from a list, and records
// them.
type approvePrompter struct {
	answers []string
	asked   []string
}

func (p *approvePrompter) line(q string) (string, error) {
	p.asked = append(p.asked, q)
	if len(p.answers) == 0 {
		return "", errNoAnswer
	}
	a := p.answers[0]
	p.answers = p.answers[1:]
	return a, nil
}

func (p *approvePrompter) secret(q string) (string, error) {
	p.asked = append(p.asked, q)
	return "", errNoAnswer
}

// approveIn runs tg approve in this process with a terminal or not.
func approveIn(term bool, p *approvePrompter, args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := approveMain(args, &out, &errOut, connectDeps{terminal: func() bool { return term }, prompt: p})
	return code, out.String(), errOut.String()
}

// TestApproveRefusals: tg approve refuses, before it reaches a core, a
// missing or second id, --reason without --reject, --reject without a
// reason, TG_SCOPE (121), and a shell whose standard input and standard
// error are not both a terminal (the deps hook).
func TestApproveRefusals(t *testing.T) {
	t.Setenv(state.EnvHome, t.TempDir())
	t.Setenv(wire.EnvCoreURL, "")
	t.Setenv(wire.EnvScope, "")
	id := "ap_01JFQ7Z3K4M5N6P7Q8R9S0T1V2"
	for _, c := range []struct {
		args []string
		want string
	}{
		{nil, "takes one approval id"},
		{[]string{id, id}, "takes one approval id"},
		{[]string{id, "--reason", "because it is right"}, "--reason goes with --reject"},
		{[]string{id, "--reject"}, "--reject needs --reason"},
		{[]string{id, "--show-content"}, "unknown flag --show-content"},
		{[]string{id, "--yes"}, "unknown flag --yes"},
	} {
		code, _, errOut := approveIn(true, &approvePrompter{}, c.args...)
		if code != exitUsage || !strings.Contains(errOut, c.want) {
			t.Errorf("%q: exit %d %s", c.args, code, errOut)
		}
	}
	p := &approvePrompter{answers: []string{"1V2"}}
	code, _, errOut := approveIn(false, p, id)
	if code != exitUsage || !strings.Contains(errOut, "needs a person at an interactive terminal") || len(p.asked) != 0 {
		t.Errorf("no terminal: exit %d %s, asked %q", code, errOut, p.asked)
	}
	t.Setenv(wire.EnvScope, "tg_scope_"+strings.Repeat("0", 64))
	if code, _, errOut := approveIn(true, p, id); code != wire.ExitDenied || !strings.Contains(errOut, "not available with TG_SCOPE set") {
		t.Errorf("TG_SCOPE: exit %d %s", code, errOut)
	}
	var out, errBuf bytes.Buffer
	if code := runApprovals(nil, &out, &errBuf); code != wire.ExitDenied || !strings.Contains(errBuf.String(), "not available with TG_SCOPE set") {
		t.Errorf("tg approvals under TG_SCOPE: exit %d %s", code, errBuf.String())
	}
}

// TestShownEscapes: tg approve shows every value escaped: control
// characters, bidirectional and other invisible format characters, line
// separators, bytes that are not UTF-8 and the backslash itself; a tab
// stays a tab only in a line of content text.
func TestShownEscapes(t *testing.T) {
	bs := string('\\')
	for _, c := range []struct{ in, want string }{
		{"plain text", "plain text"},
		{"a" + string(rune(0x202E)) + "b", "a" + bs + "u202Eb"},
		{"a" + string(rune(0x200B)) + "b", "a" + bs + "u200Bb"},
		{"a" + string(rune(0x2028)) + "b", "a" + bs + "u2028b"},
		{"a" + string(rune(0x85)) + "b", "a" + bs + "u0085b"},
		{"a\x1b[31mb", "a" + bs + "x1B[31mb"},
		{"a\rb\nc\x00", "a" + bs + "x0Db" + bs + "x0Ac" + bs + "x00"},
		{"a\x7fb", "a" + bs + "x7Fb"},
		{"a\xffb", "a" + bs + "xFFb"},
		{"a" + bs + "u202E", "a" + bs + bs + "u202E"},
		{"a\tb", "a" + bs + "x09b"},
		{"Grüße 世界", "Grüße 世界"},
	} {
		if got := shown(c.in); got != c.want {
			t.Errorf("shown(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	if got := shownLine("a\tb" + string(rune(0x2066))); got != "a\tb"+bs+"u2066" {
		t.Errorf("shownLine %q", got)
	}
}

// TestApproveReview: tg approve pages through the arguments and every
// content value before it asks, 40 lines at a time; q (or the end of input)
// at a page stops and approves nothing; an argument that holds a space and
// a flag reads as one quoted argument; hidden characters are escaped; a
// pending request without its arguments or a content text cannot be
// reviewed.
func TestApproveReview(t *testing.T) {
	text := strings.Repeat("line\n", 60) + "last " + string(rune(0x202E)) + "x"
	a := &approvalJSON{ID: "ap_01JFQ7Z3K4M5N6P7Q8R9S0T1V2", State: "pending",
		RequestArguments: []string{"jira", "comment", "create", "ABC-1 --site other.example.test", "--body", text, "--body=" + text}}
	a.Content = append(a.Content, struct {
		Flag   string  `json:"flag"`
		Bytes  int     `json:"bytes"`
		SHA256 string  `json:"sha256"`
		File   bool    `json:"file"`
		Name   *string `json:"name"`
		Text   *string `json:"text"`
	}{Flag: "--body", Bytes: len(text), SHA256: "sha256:00", Text: &text})
	lines, ok := reviewLines(a)
	all := strings.Join(lines, "\n")
	bs := string('\\')
	if !ok || !strings.Contains(all, `    4  "ABC-1 --site other.example.test"`) || !strings.Contains(all, "    6  <the text of --body, shown below>") ||
		!strings.Contains(all, `    7  "--body=" <the text of --body, shown below>`) || !strings.Contains(all, "   61  last "+bs+"u202Ex") ||
		strings.Contains(all, string(rune(0x202E))) {
		t.Fatalf("review lines:\n%s", all)
	}
	// q at the first page: nothing approved, one question asked.
	var w bytes.Buffer
	p := &approvePrompter{answers: []string{"q"}}
	if pageReview(&w, p, a) || len(p.asked) != 1 || strings.Count(w.String(), "\n") != contentPage {
		t.Errorf("q at the first page: asked %q, %d lines", p.asked, strings.Count(w.String(), "\n"))
	}
	// Enter at every page: every line, then true.
	w.Reset()
	p = &approvePrompter{answers: []string{"", ""}}
	if !pageReview(&w, p, a) || len(p.asked) != (len(lines)-1)/contentPage || strings.Count(w.String(), "\n") != len(lines) {
		t.Errorf("every page: asked %d for %d lines", len(p.asked), len(lines))
	}
	// The end of input at a page stops it too.
	w.Reset()
	if pageReview(&w, &approvePrompter{}, a) {
		t.Error("the end of input approved a request unread")
	}
	// Missing arguments or text: never reviewable.
	if _, ok := reviewLines(&approvalJSON{ID: a.ID, State: "pending"}); ok {
		t.Error("a request with no arguments was reviewable")
	}
	b := *a
	b.Content = append(b.Content[:0:0], b.Content...)
	b.Content[0].Text = nil
	if _, ok := reviewLines(&b); ok {
		t.Error("a request with a content text missing was reviewable")
	}
}

// approveWrPack is the wr fixture pack run by the fake backend.
func approveWrPack() string {
	return fmt.Sprintf(`schema: tg-pack/v0
id: wr
title: Writes
adapter: cli
command: wr
executable:
  windows: %[1]s.exe
  linux: %[1]s
  version:
    args: ["--version"]
    pattern: '%[1]s (\d+\.\d+\.\d+)'
targets:
  - kind: repository
  - kind: site
  - kind: project
    parent: site
  - kind: page
    parent: site
    format: confluence-id
connection:
  host:
    env: GITLAB_HOST
  credential:
    host: {}
limits:
  timeout_seconds: 20
  max_output_bytes: 100000
  concurrency: 2
grammars:
  - file: grammar.yaml
    versions: ">=1.0.0 <2.0.0"
tests:
  - tests.yaml
`, fakebackend.Name)
}

var approvalIDText = regexp.MustCompile(`ap_[0-9A-HJKMNP-TV-Z]{26}`)

// TestE2EApprove (D153): a jira comment create of the wr fixture, with an
// approval rule at the platform and an allow at the tenant, exits 125 with
// an id; tg approvals lists it; tg approve shows it (the content's size and
// hash, and with --show-content its text) and approves only when the id's
// last four characters are typed; the same command then runs once; tg
// approve --reject rejects the next request.
func TestE2EApprove(t *testing.T) {
	home := t.TempDir()
	packs := filepath.Join(t.TempDir(), "packs")
	if err := fakebackend.WritePack(packs, fakebackend.PackOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := packfixture.WriteWrites(packs, map[string]string{"pack.yaml": approveWrPack()}); err != nil {
		t.Fatal(err)
	}
	if err := fakebackend.WriteConfig(home, packs, "writes:\n  enabled: [wr]"); err != nil {
		t.Fatal(err)
	}
	e := &e2e{t: t, home: home, cwd: t.TempDir()}
	t.Cleanup(e.stopCore)
	const site = "jira.example.test"
	why := []string{"--reason", "an end-to-end approval test"}
	tg := func(want int, args ...string) (string, string) {
		t.Helper()
		return e.mustTG(want, append(args, why...)...)
	}
	tg(0, "admin", "connection", "add", "--pack", "wr", "--host", "gitlab.example.test")
	tg(0, "admin", "command", "review", "wr", "jira", "comment", "create")
	tg(0, "admin", "command", "enable", "wr", "jira", "comment", "create")
	tg(0, "admin", "policy", "rule", "add", "--platform", "--effect", "approval", "--pack", "wr", "--command", "jira comment create")
	tg(0, "admin", "policy", "rule", "add", "--effect", "allow", "--pack", "wr", "--command", "jira comment create")
	for _, scope := range [][]string{{"--platform"}, nil} {
		tg(0, append([]string{"admin", "whitelist", "add", "--pack", "wr", "--kind", "site", "--pattern", site, "--access", "write"}, scope...)...)
	}
	tg(0, "admin", "whitelist", "add", "--platform", "--pack", "wr", "--kind", "project", "--parent", site, "--pattern", "*", "--access", "write")
	tg(0, "admin", "whitelist", "add", "--pack", "wr", "--kind", "project", "--parent", site, "--pattern", "ABC", "--access", "write")

	comment := []string{"wr", "jira", "comment", "create", "ABC-1", "--site", site, "--body", "Line one.\n\tLine two."}
	code, out, errOut := e.tg(comment...)
	id := approvalIDText.FindString(errOut)
	if code != wire.ExitApprovalPending || out != "" || id == "" || !strings.Contains(errOut, "tg: approval pending "+id+": wr jira comment create on project ABC needs a person's approval; ask them to run tg approve "+id) {
		t.Fatalf("first run: exit %d\nstdout %q\nstderr %s", code, out, errOut)
	}
	listed, _ := e.mustTG(0, "approvals")
	if !strings.Contains(listed, id) || !strings.Contains(listed, "jira comment create") || !strings.Contains(listed, "project ABC") {
		t.Errorf("tg approvals: %s", listed)
	}

	// In this process, as the person at a terminal, against the core the
	// subprocess started.
	t.Setenv(state.EnvHome, home)
	t.Setenv(wire.EnvCoreURL, "")
	t.Setenv(wire.EnvScope, "")
	last := id[len(id)-4:]
	// The arguments and the content are shown by default, before the
	// question: each argument quoted, the content's text in full.
	p := &approvePrompter{answers: []string{"nope"}}
	code, _, errOut = approveIn(true, p, id)
	if code != exitFailed || !strings.Contains(errOut, id+" not approved; it stays pending") || !strings.Contains(errOut, "content --body:") ||
		!strings.Contains(errOut, "    1  Line one.") || !strings.Contains(errOut, "    2  \tLine two.") || !strings.Contains(errOut, "rule:") ||
		!strings.Contains(errOut, `"--site"`) || !strings.Contains(errOut, `"`+site+`"`) || !strings.Contains(errOut, `"ABC-1"`) ||
		!strings.Contains(errOut, "<the text of --body, shown below>") || strings.Contains(errOut, "[content:") {
		t.Errorf("a wrong answer: exit %d\n%s", code, errOut)
	}
	if len(p.asked) != 1 || !strings.Contains(p.asked[0], "type the last four characters of "+id) {
		t.Errorf("asked %q", p.asked)
	}
	if code, _, _ := e.tg(comment...); code != wire.ExitApprovalPending {
		t.Errorf("ran before it was approved: exit %d", code)
	}
	p = &approvePrompter{answers: []string{strings.ToLower(last)}}
	code, out, errOut = approveIn(true, p, id)
	if code != 0 || !strings.Contains(out, "approved "+id) || !strings.Contains(errOut, "    1  Line one.") {
		t.Fatalf("approve: exit %d\nstdout %s\nstderr %s", code, out, errOut)
	}
	code, out, errOut = e.tg(comment...)
	if code != 0 || !strings.Contains(out, "jira") {
		t.Fatalf("the rerun: exit %d\nstdout %s\nstderr %s", code, out, errOut)
	}
	if code, _, errOut := approveIn(true, &approvePrompter{}, id); code != exitFailed || !strings.Contains(errOut, id+" is used") {
		t.Errorf("a used request: exit %d %s", code, errOut)
	}

	// The next run is a new request; rejected with a reason, it stays so.
	code, _, errOut = e.tg(comment...)
	next := approvalIDText.FindString(errOut)
	if code != wire.ExitApprovalPending || next == "" || next == id {
		t.Fatalf("after the run: exit %d %s", code, errOut)
	}
	if code, out, errOut := approveIn(true, &approvePrompter{}, next, "--reject", "--reason", "not this comment, thank you"); code != 0 || !strings.Contains(out, "rejected "+next) {
		t.Errorf("reject: exit %d\n%s%s", code, out, errOut)
	}
	if all, _ := e.mustTG(0, "approvals", "--all"); !strings.Contains(all, id) || !strings.Contains(all, "used") || !strings.Contains(all, "rejected") {
		t.Errorf("tg approvals --all: %s", all)
	}
	if pending, _ := e.mustTG(0, "approvals"); !strings.Contains(pending, "no requests are waiting") {
		t.Errorf("tg approvals: %s", pending)
	}
}
