package grammar_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/packfixture"
	"github.com/SeanSobey/tool-gateway/internal/packtest"
)

// loadWrites loads the wr test pack (packfixture): a write command shaped
// like glab mr create, with a content flag and an added flag from a value
// of the command (D146 to D149).
func loadWrites(tb testing.TB) (*pack.Pack, *pack.Grammar) {
	tb.Helper()
	dir, err := packfixture.WriteWrites(tb.TempDir(), nil)
	if err != nil {
		tb.Fatal(err)
	}
	p, err := pack.Load(dir)
	if err != nil {
		tb.Fatal(err)
	}
	g, err := p.Grammar()
	if err != nil {
		tb.Fatal(err)
	}
	return p, g
}

// Characters a test file must not hold raw (AGENTS.md), built from code
// points.
var (
	cr   = string(rune(0x0d))
	nul  = string(rune(0x00))
	esc  = string(rune(0x1b))
	rlo  = string(rune(0x202E))
	nbsp = string(rune(0x00A0))
	ideo = string(rune(0x3000)) // ideographic space
	zwsp = string(rune(0x200B)) // zero-width space
	bom  = string(rune(0xFEFF))
	fwsl = string(rune(0xFF0F)) // full-width solidus
	// Letters, not hidden, written as code points to keep the file ASCII:
	// e with an acute accent (two bytes in UTF-8), a with a diaeresis, and
	// a Hebrew word.
	eAcute = string(rune(0x00E9))
	aUml   = string(rune(0x00E4))
	hebrew = string([]rune{0x05E9, 0x05DC, 0x05D5, 0x05DD})
)

// createArgs is an accepted mr create with the description given as desc
// (separate), followed by more.
func createArgs(desc string, more ...string) []string {
	return append([]string{"mr", "create", "-R", "group/project", "-t", "T", "-s", "a", "-d", desc}, more...)
}

// refused parses args and fails unless it is refused for reason, with a
// message that does not hold the value quiet (when given).
func refused(t *testing.T, g *pack.Grammar, args []string, reason, quiet string) *grammar.Refusal {
	t.Helper()
	_, err := grammar.Parse(g, args, nil)
	var ref *grammar.Refusal
	if !errors.As(err, &ref) || ref.Reason != reason {
		t.Errorf("%q: %v, want %s", args, err, reason)
		return nil
	}
	if quiet != "" && strings.Contains(ref.Message, quiet) {
		t.Errorf("%q: the message quotes the value: %s", args, ref.Message)
	}
	return ref
}

// TestWritesCases (D146 to D149, threats A2 and A24): every case of the wr
// test pack, accepted and hostile, gives the result its test file says.
func TestWritesCases(t *testing.T) {
	p, _ := loadWrites(t)
	n := 0
	for _, rel := range p.Tests {
		s, err := packtest.Load(p, rel)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range packtest.Run(p, s) {
			n++
			if !r.OK {
				t.Errorf("%s: %s", r.Case, r.Problem)
			}
		}
	}
	if n < 40 {
		t.Errorf("only %d cases ran", n)
	}
}

// TestContentValue (D149): a content value accepts line feeds and tabs,
// turns CRLF into LF, and refuses a lone CR, every other control character
// and the bidirectional formatting characters, whatever its form (separate
// or joined to the flag); a value that is not content still refuses a line
// feed and a tab. Messages never quote the value.
func TestContentValue(t *testing.T) {
	_, g := loadWrites(t)

	req, err := grammar.Parse(g, createArgs("one"+cr+"\ntwo"+cr+"\n"+cr+"\n\tthree"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := "one\ntwo\n\n\tthree"; req.Values["--description"][0] != want || !slices.Contains(req.BackendArgs, want) {
		t.Errorf("CRLF not turned into LF: %q, %q", req.Values["--description"], req.BackendArgs)
	}

	for _, v := range []string{"a" + cr + "b", "a" + cr, cr + "a", "a" + cr + cr + "\nb", "a\n" + cr + "b"} {
		ref := refused(t, g, createArgs(v), grammar.BadFormat, v)
		if ref != nil && !strings.Contains(ref.Message, "carriage return") {
			t.Errorf("lone CR in %q: %s", v, ref.Message)
		}
		refused(t, g, []string{"mr", "create", "-R", "group/project", "-t", "T", "-s", "a", "--description=" + v}, grammar.BadFormat, v)
	}
	controls := []rune{0x00, 0x01, 0x07, 0x08, 0x0b, 0x0c, 0x1b, 0x1f, 0x7f, 0x80, 0x85, 0x9b, 0x9f}
	for _, c := range controls {
		v := "line" + string(c) + "x"
		refused(t, g, createArgs(v), grammar.BadFormat, v)
		refused(t, g, []string{"mr", "create", "-R", "group/project", "-s", "a", "-t", v}, grammar.BadFormat, v)
	}
	for _, c := range []rune{0x061C, 0x200E, 0x200F, 0x202A, 0x202B, 0x202C, 0x202D, 0x202E, 0x2066, 0x2067, 0x2068, 0x2069} {
		v := "fix\nthe" + string(c) + "parser"
		ref := refused(t, g, createArgs(v), grammar.BadFormat, v)
		if ref != nil && !strings.Contains(ref.Message, "bidirectional formatting character") {
			t.Errorf("%U: %s", c, ref.Message)
		}
	}
	// Not content: a line feed, a tab and a CRLF stay refused.
	for _, v := range []string{"a\nb", "a\tb", "a" + cr + "\nb", "a" + esc + "[2Jb", "a" + nul + "b"} {
		refused(t, g, []string{"mr", "create", "-R", "group/project", "-s", "a", "-t", v}, grammar.BadFormat, v)
		refused(t, g, []string{"mr", "create", "-R", "group/project", "-s", "a", "-t", "T", "-l", v}, grammar.BadFormat, v)
	}
	// Right-to-left letters and other scripts are text.
	if _, err := grammar.Parse(g, createArgs(hebrew+"\ncaf"+eAcute+" "+aUml), nil); err != nil {
		t.Errorf("letters of other scripts: %v", err)
	}
}

// TestContentSize (D149): a content value is bounded by its max_bytes,
// counted in bytes of UTF-8 after CRLF becomes LF; it is the one value
// that may be longer than MaxValueLength, and every other value keeps that
// limit.
func TestContentSize(t *testing.T) {
	_, g := loadWrites(t)
	if pack.MaxContentBytes != 8192 || grammar.MaxValueLength != 4096 {
		t.Fatalf("limits %d and %d", pack.MaxContentBytes, grammar.MaxValueLength)
	}
	accept := func(v string) {
		t.Helper()
		if _, err := grammar.Parse(g, createArgs(v), nil); err != nil {
			t.Errorf("%d bytes: %v", len(v), err)
		}
	}
	accept(strings.Repeat("a", 8192))
	accept(strings.Repeat(eAcute, 4096))              // 8,192 bytes, 4,096 characters
	accept(strings.Repeat("ab"+cr+"\n", 2730) + "ab") // 10,922 bytes typed, 8,192 once CRLF is LF
	accept(strings.Repeat("a\n", 4096))               // 8,192 with line feeds
	for _, v := range []string{
		strings.Repeat("a", 8193),
		strings.Repeat(eAcute, 4096) + "a",
		strings.Repeat("ab"+cr+"\n", 2731),  // 8,193 once CRLF is LF
		strings.Repeat(cr+"\n", 8192) + "a", // more than twice the limit, typed
		strings.Repeat("a\n", 4096) + "a",   // 8,193 with line feeds
	} {
		ref := refused(t, g, createArgs(v), grammar.OutOfRange, "")
		if ref != nil && !strings.Contains(ref.Message, "8192 bytes") {
			t.Errorf("%d bytes: %s", len(v), ref.Message)
		}
	}
	// Every other value keeps MaxValueLength.
	refused(t, g, []string{"mr", "create", "-R", "group/project", "-s", "a", "-t", "T", "-l", strings.Repeat("a", 4097)}, grammar.OutOfRange, "")
}

// TestContentRefusedStarts (D149, D147): a line that starts with "/" after
// its leading white space or invisible format characters is refused (a
// GitLab quick action), on any line, in any case; "-" alone is refused (an
// editor). A slash elsewhere, a look-alike slash and a dash that begins
// text are accepted.
func TestContentRefusedStarts(t *testing.T) {
	_, g := loadWrites(t)
	for _, v := range []string{
		"/merge", "  /merge", "\t/merge", " \t /approve now", "Fix.\n/merge", "Fix.\n\n   /close",
		"Fix." + cr + "\n/merge", "Fix.\n" + nbsp + "/merge", "Fix.\n" + ideo + "/merge",
		"/MERGE", "/", "a\n/",
	} {
		ref := refused(t, g, createArgs(v), grammar.BadFormat, "")
		if ref != nil && !strings.Contains(ref.Message, `starts with "/"`) {
			t.Errorf("%q: %s", v, ref.Message)
		}
	}
	// An invisible format character before the slash is refused for itself
	// (D151), before any line is compared.
	for _, v := range []string{"Fix.\n" + zwsp + "/merge", bom + "/merge"} {
		ref := refused(t, g, createArgs(v), grammar.BadFormat, "")
		if ref != nil && !strings.Contains(ref.Message, "invisible format character") {
			t.Errorf("%q: %s", v, ref.Message)
		}
	}
	for _, args := range [][]string{createArgs("-"), {"mr", "create", "-R", "group/project", "-t", "T", "-s", "a", "--description=-"}} {
		ref := refused(t, g, args, grammar.BadFormat, "")
		if ref != nil && !strings.Contains(ref.Message, `"-"`) {
			t.Errorf("%q: %s", args, ref.Message)
		}
	}
	for _, v := range []string{"a/b", "Fix a /merge in the middle", fwsl + "merge", "- item", "-\n- item", " -", "--", "- "} {
		if _, err := grammar.Parse(g, createArgs(v), nil); err != nil {
			t.Errorf("%q: %v", v, err)
		}
	}
}

// TestContentMarked (D149): the request names its content flags, and
// ContentPositions gives where their values are in the rebuilt list (the
// value, or the --flag=value element of one that starts with a dash);
// those positions are free-form positions too, so the export never ships
// the text (D106).
func TestContentMarked(t *testing.T) {
	_, g := loadWrites(t)
	cmd := g.FindCommand("mr create")
	for _, tc := range []struct {
		desc string
		el   string
	}{
		{"two\nlines", "two\nlines"},
		{"- an item", "--description=- an item"},
	} {
		req, err := grammar.Parse(g, createArgs(tc.desc), nil)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(req.Content, []string{"--description"}) {
			t.Errorf("content flags %v", req.Content)
		}
		pos, err := grammar.ContentPositions(cmd, req)
		if err != nil || len(pos) != 1 || req.BackendArgs[pos[0]] != tc.el {
			t.Errorf("content positions %v in %q (%v)", pos, req.BackendArgs, err)
		}
		free, err := grammar.FreeFormPositions(cmd, req)
		if err != nil || !slices.Equal(free, pos) {
			t.Errorf("free-form positions %v, content %v (%v)", free, pos, err)
		}
	}
	req, err := grammar.Parse(g, []string{"mr", "create", "-R", "group/project", "-t", "T", "-s", "a"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	pos, err := grammar.ContentPositions(cmd, req)
	if req.Content != nil || pos != nil || err != nil {
		t.Errorf("no description: content %v at %v (%v)", req.Content, pos, err)
	}
	// A list that is not the one the values give is refused.
	req.BackendArgs = append(req.BackendArgs, "--description", "x")
	if _, err := grammar.ContentPositions(cmd, req); err == nil {
		t.Error("a list the values do not give was accepted")
	}
}

// TestAddedFromValue (D146): an added flag from a value of the command
// carries the checked value, right after the command words, and the caller
// can never give it, in any form: long, joined, short, short and attached,
// short and joined, after the end of flags, as a hint. Rebuild adds it the
// same way, and refuses a list without the value it is from.
func TestAddedFromValue(t *testing.T) {
	_, g := loadWrites(t)
	cmd := g.FindCommand("mr create")
	for _, repo := range []string{"group/project", "a/b/c", "g_1/p-2.x"} {
		req, err := grammar.Parse(g, []string{"mr", "create", "-t", "T", "--repo=" + repo, "-s", "a"}, nil)
		if err != nil {
			t.Fatalf("%s: %v", repo, err)
		}
		if want := []string{"mr", "create", "--head", repo, "--yes", "--repo", repo}; !slices.Equal(req.BackendArgs[:7], want) {
			t.Errorf("%s: %q", repo, req.BackendArgs)
		}
		if req.Target == nil || req.Target.Value != repo {
			t.Errorf("%s: target %+v", repo, req.Target)
		}
	}
	base := []string{"mr", "create", "-R", "group/project", "-t", "T", "-s", "a"}
	for _, tail := range [][]string{
		{"--head", "other/project"}, {"--head=other/project"}, {"-H", "other/project"},
		{"--head", "group/project"}, {"--head"}, {"-H"}, {"--head="}, {"--yes"}, {"-y"}, {"--yes=true"}, {"--yes=false"},
	} {
		refused(t, g, append(append([]string(nil), base...), tail...), grammar.ForbiddenFlag, "")
	}
	for _, tail := range [][]string{{"-Hother/project"}, {"-H=other/project"}, {"-yH"}, {"--Head", "x/y"}, {"---head", "x/y"}} {
		refused(t, g, append(append([]string(nil), base...), tail...), grammar.UnknownFlag, "")
	}
	refused(t, g, append(append([]string(nil), base...), "--", "--head", "x/y"), grammar.UnexpectedArgument, "")
	// No hint fills the head or the repo of a write.
	refused(t, g, []string{"mr", "create", "-t", "T", "-s", "a"}, grammar.TargetMissing, "")
	if _, err := grammar.Parse(g, []string{"mr", "create", "-t", "T", "-s", "a"}, map[string]string{"git_remote": "group/project", "head": "x/y"}); err == nil {
		t.Error("a write took its target from a hint")
	}

	got, err := grammar.Rebuild(cmd, map[string][]string{"--repo": {"group/project"}, "--title": {"T"}, "--source-branch": {"a"}}, nil)
	if err != nil || !slices.Equal(got[:5], []string{"mr", "create", "--head", "group/project", "--yes"}) {
		t.Errorf("rebuild: %q (%v)", got, err)
	}
	if _, err := grammar.Rebuild(cmd, map[string][]string{"--title": {"T"}, "--source-branch": {"a"}}, nil); err == nil || !strings.Contains(err.Error(), "--head") {
		t.Errorf("rebuild without the repo: %v", err)
	}
	if _, err := grammar.Rebuild(cmd, map[string][]string{"--repo": {"gitlab.example.test/group/project"}, "--title": {"T"}, "--source-branch": {"a"}}, nil); err == nil {
		t.Error("rebuild with a repo that names a host was accepted")
	}
	if a := cmd.AddedFlag("--head"); a == nil || a.Text() != "--head <repo>" {
		t.Errorf("added flag text: %+v", a)
	}
}

// TestWriteFormats (D146, D149): project-path-write, gitlab-label and
// gitlab-username, with hostile values. Control and bidirectional
// characters are refused by the parser before any format (TestContentValue
// and TestBidiControlsRefused); the formats refuse the rest.
func TestWriteFormats(t *testing.T) {
	for _, tc := range []struct {
		format, v string
		ok        bool
	}{
		{"project-path-write", "group/project", true},
		{"project-path-write", "group/sub/project", true},
		{"project-path-write", "g_1/p-2.x", true},
		{"project-path-write", "group/sub.group/project", true},
		{"project-path-write", "gitlab.com/group/project", false},
		{"project-path-write", "gitlab.example.test/group/project", false},
		{"project-path-write", "my.group/project", false},
		{"project-path-write", ".group/project", false},
		{"project-path-write", "group", false},
		{"project-path-write", "-x/project", false},
		{"project-path-write", "group/../project", false},
		{"project-path-write", "https://gitlab.example.test/group/project", false},
		{"project-path-write", "group/project/", false},
		{"project-path-write", "/group/project", false},
		{"project-path-write", "group//project", false},
		{"project-path-write", "group" + string(rune(0xFF0E)) + "x/project", false}, // full-width full stop
		{"project-path-write", "localhost:8080/group/project", false},
		{"project-path-write", "", false},

		{"gitlab-label", "bug", true},
		{"gitlab-label", "needs review", true},
		{"gitlab-label", "scope::value", true},
		{"gitlab-label", "-x", true},
		{"gitlab-label", eAcute + "tiquette", true},
		{"gitlab-label", strings.Repeat("a", 255), true},
		{"gitlab-label", strings.Repeat(eAcute, 255), true},
		{"gitlab-label", strings.Repeat(eAcute, 256), false},
		{"gitlab-label", strings.Repeat("a", 256), false},
		{"gitlab-label", "a,b", false},
		{"gitlab-label", ",", false},
		{"gitlab-label", `say "hi"`, false},
		{"gitlab-label", `"`, false},
		{"gitlab-label", "", false},

		{"gitlab-username", "jane", true},
		{"gitlab-username", "jane.doe", true},
		{"gitlab-username", "j_smith-2", true},
		{"gitlab-username", "_jane", true},
		{"gitlab-username", "J4ne", true},
		{"gitlab-username", strings.Repeat("a", 255), true},
		{"gitlab-username", strings.Repeat("a", 256), false},
		{"gitlab-username", "-jane", false},
		{"gitlab-username", ".jane", false},
		{"gitlab-username", "@jane", false},
		{"gitlab-username", "jane.", false},
		{"gitlab-username", "jane.git", false},
		{"gitlab-username", "jane.GIT", false},
		{"gitlab-username", "jane.atom", false},
		{"gitlab-username", "jane,joe", false},
		{"gitlab-username", "jane joe", false},
		{"gitlab-username", "jane@example.test", false},
		{"gitlab-username", "jane/doe", false},
		{"gitlab-username", "j" + aUml + "ne", false},
		{"gitlab-username", "jane" + string(rune(0xFF0C)) + "joe", false}, // full-width comma
		{"gitlab-username", "$(id)", false},
		{"gitlab-username", "", false},
	} {
		if got := grammar.CheckFormat(tc.format, tc.v); got != tc.ok {
			t.Errorf("%s %q: %t, want %t", tc.format, tc.v, got, tc.ok)
		}
	}
	for _, f := range []string{"project-path-write", "gitlab-label", "gitlab-username"} {
		if !slices.Contains(pack.Formats, f) || !grammar.HasFormat(f) {
			t.Errorf("format %s is not in pack.Formats or has no checker", f)
		}
	}
	// Through the parser: a bidirectional control in a label or a username
	// is refused before the format is checked.
	_, g := loadWrites(t)
	for _, args := range [][]string{
		{"mr", "create", "-R", "group/project", "-t", "T", "-s", "a", "-l", "bug" + rlo + "x"},
		{"mr", "create", "-R", "group/project", "-t", "T", "-s", "a", "-a", "jane" + rlo},
		{"mr", "create", "-R", "group" + rlo + "/project", "-t", "T", "-s", "a"},
		{"mr", "create", "-R", "group/project", "-t", "T" + rlo, "-s", "a"},
	} {
		refused(t, g, args, grammar.BadFormat, "")
	}
}

// TestJiraIssueKeyFormat (D153): jira-issue-key takes a Jira issue key and
// nothing else: the project key (jira-project), a dash and 1 to 10 ASCII
// digits with no leading zero. An issue number, an ARI, a URL, lower case,
// a missing part, Unicode and full-width digits and letters, and invisible
// characters are refused.
func TestJiraIssueKeyFormat(t *testing.T) {
	for _, v := range []string{"ABC-1", "A-1", "AB_1-7", "PROJ-1234567890", "ABC-10", "ABC-100"} {
		if !grammar.CheckFormat("jira-issue-key", v) {
			t.Errorf("refused %q", v)
		}
	}
	arabicThree := string(rune(0x0663))   // Arabic-Indic digit three
	devanagariOne := string(rune(0x0967)) // Devanagari digit one
	fwOne := string(rune(0xFF11))         // full-width digit one
	fwA := string(rune(0xFF21))           // full-width capital A
	fwHyphen := string(rune(0xFF0D))      // full-width hyphen-minus
	enDash := string(rune(0x2013))
	minus := string(rune(0x2212))
	for _, v := range []string{
		"10001", "0", "1",
		"abc-1", "Abc-1", "aBC-1",
		"-ABC-1", "-123", "ABC-", "-", "", "ABC",
		"ABC-0", "ABC-01", "ABC-0001", "ABC-12345678901", "ABC-99999999999",
		"ABC--1", "ABC-1-2", "ABC-1.5", "ABC-+1", "ABC- 1", " ABC-1", "ABC-1 ", "ABC 1",
		"1ABC-1", "_ABC-1", "AB-C-1", "AB.C-1", "AB/C-1", "ABC-1/..",
		"ari:cloud:jira::issue/10001", "ari:cloud:jira:abc:issue/ABC-1",
		"https://jira.example.test/browse/ABC-1", "jira.example.test/browse/ABC-1", "ABC-1?x=1", "ABC-1#c",
		"ABC-" + arabicThree, "ABC-1" + devanagariOne, "ABC-" + fwOne, fwA + "BC-1", "ABC" + fwHyphen + "1",
		"ABC" + enDash + "1", "ABC" + minus + "1",
		"ABC-1" + zwsp, zwsp + "ABC-1", "ABC" + zwsp + "-1", "ABC-1" + rlo, "ABC-1" + bom, "ABC-1" + nul, "ABC-1" + esc,
		"ABC-1" + string(rune(0x00AD)), "ABC-1" + string(rune(0xE0041)),
		strings.Repeat("A", 101) + "-1",
	} {
		if grammar.CheckFormat("jira-issue-key", v) {
			t.Errorf("accepted %q", v)
		}
	}
	if !slices.Contains(pack.Formats, "jira-issue-key") || !grammar.HasFormat("jira-issue-key") {
		t.Error("jira-issue-key is not in pack.Formats or has no checker")
	}
	// A key names its project; the value format is jira-project.
	key := &pack.Spec{Type: pack.TypeString, Format: "jira-issue-key"}
	if p, ok := grammar.SecondaryValue(key, "AB_1-42"); !ok || p != "AB_1" {
		t.Errorf("SecondaryValue: %q %t", p, ok)
	}
	if f := grammar.SecondaryValueFormat("jira-issue-key"); f != "jira-project" {
		t.Errorf("SecondaryValueFormat: %q", f)
	}

	// Through the parser, on the wr fixture's jira comment create: every one
	// of them is bad_format, never a write that names no project.
	_, g := loadWrites(t)
	for _, v := range []string{"10001", "abc-1", "ABC-", "ABC-12345678901", "ABC-01", "ari:cloud:jira::issue/10001",
		"https://jira.example.test/browse/ABC-1", "ABC-" + arabicThree, "ABC-" + fwOne, fwA + "BC-1", "ABC" + fwHyphen + "1"} {
		refused(t, g, []string{"jira", "comment", "create", v, "--site", "jira.example.test"}, grammar.BadFormat, "")
	}
	// Invisible characters are refused before the format (D95, D151).
	for _, v := range []string{"ABC-1" + zwsp, "ABC-1" + rlo, "ABC-1" + bom, "ABC" + string(rune(0x2060)) + "-1"} {
		refused(t, g, []string{"jira", "comment", "create", v, "--site", "jira.example.test"}, grammar.BadFormat, "")
	}
}

// TestWriteMissingSecondary (D153): a write whose command acts in a
// secondary target is refused missing_secondary when it names none: an
// issue number under a format that takes one, or a command whose grammar
// gives no source. A read that names none is accepted as before.
func TestWriteMissingSecondary(t *testing.T) {
	_, g := loadWrites(t)
	ref := refused(t, g, []string{"jira", "comment", "note", "10001", "--site", "jira.example.test"}, grammar.MissingSecondary, "")
	if ref != nil && !strings.Contains(ref.Message, "argument issue names none") {
		t.Errorf("message: %s", ref.Message)
	}
	req, err := grammar.Parse(g, []string{"jira", "comment", "note", "ABC-7", "--site", "jira.example.test"}, nil)
	if err != nil || req.Secondary == nil || req.Secondary.Value != "ABC" || req.SecondaryKind != "project" {
		t.Fatalf("a note on a key: %+v %v", req, err)
	}
	// Targets, as the executor calls it after constraints, refuses the same.
	cmd := g.FindCommand("jira comment note")
	if _, _, err := grammar.Targets(cmd, map[string][]string{"--site": {"jira.example.test"}}, map[string]string{"issue": "10001"}); err == nil ||
		!strings.HasPrefix(err.Error(), grammar.MissingSecondary+":") {
		t.Errorf("Targets: %v", err)
	}

	// A write whose secondary has no source: always missing_secondary.
	none := strings.Replace(packfixture.WritesGrammarYAML,
		"      secondary: {kind: page, required: true, from: [argument:id]}\n    arguments:\n      - {name: id, type: string, required: true, format: confluence-id, target: page}\n",
		"      secondary: {kind: page, from: []}\n    arguments:\n      - {name: id, type: string, required: true, format: confluence-id}\n", 1)
	if none == packfixture.WritesGrammarYAML {
		t.Fatal("the fixture's page update has changed; update the replacement")
	}
	dir, err := packfixture.WriteWrites(t.TempDir(), map[string]string{"grammar.yaml": none})
	if err != nil {
		t.Fatal(err)
	}
	p, err := pack.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	g2, err := p.Grammar()
	if err != nil {
		t.Fatal(err)
	}
	ref = refused(t, g2, []string{"confluence", "page", "update", "12345", "--site", "jira.example.test"}, grammar.MissingSecondary, "")
	if ref != nil && !strings.Contains(ref.Message, "gives it no way to name one") {
		t.Errorf("message: %s", ref.Message)
	}
	// The same command as a read names no page and is accepted (D56).
	read := strings.Replace(none, "    summary: Update one Confluence page, named by its id.\n    operation: write\n    risk: high\n    cache_seconds: 0\n",
		"    summary: Update one Confluence page, named by its id.\n    operation: read\n    risk: low\n", 1)
	if read == none {
		t.Fatal("the fixture's page update has changed; update the replacement")
	}
	if dir, err = packfixture.WriteWrites(t.TempDir(), map[string]string{"grammar.yaml": read}); err != nil {
		t.Fatal(err)
	}
	if p, err = pack.Load(dir); err != nil {
		t.Fatal(err)
	}
	if g2, err = p.Grammar(); err != nil {
		t.Fatal(err)
	}
	if req, err := grammar.Parse(g2, []string{"confluence", "page", "update", "12345", "--site", "jira.example.test"}, nil); err != nil || req.Secondary != nil {
		t.Errorf("the read: %+v %v", req, err)
	}
}
