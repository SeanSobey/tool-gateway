package xfer

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Characters a test file must not hold raw (AGENTS.md), built from code
// points.
var (
	nul  = string(rune(0x00))
	esc  = string(rune(0x1b))
	rlo  = string(rune(0x202E))
	lri  = string(rune(0x2066))
	zwj  = string(rune(0x200D))
	bom  = string(rune(0xFEFF))
	del  = string(rune(0x7f))
	sup1 = string(rune(0xb9))
)

// TestParsePlaceholder (D153): only tg-file:<n> and tg-out:<n>, n from 0 to
// MaxFiles-1 in decimal with no leading zero.
func TestParsePlaceholder(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		v   string
		dir string
		n   int
		ok  bool
	}{
		{"tg-file:0", DirIn, 0, true},
		{"tg-file:7", DirIn, 7, true},
		{"tg-out:3", DirOut, 3, true},
		{"tg-file:8", "", 0, false},
		{"tg-file:10", "", 0, false},
		{"tg-file:00", "", 0, false},
		{"tg-file:01", "", 0, false},
		{"tg-file:-1", "", 0, false},
		{"tg-file:+1", "", 0, false},
		{"tg-file:", "", 0, false},
		{"tg-file:1 ", "", 0, false},
		{"tg-file:1" + rlo, "", 0, false},
		{"tg-file:0/x", "", 0, false},
		{"TG-FILE:0", "", 0, false},
		{"tg-files:0", "", 0, false},
		{"page.html", "", 0, false},
	} {
		dir, n, ok := ParsePlaceholder(c.v)
		if ok != c.ok || dir != c.dir || n != c.n {
			t.Errorf("%q: %q %d %v", c.v, dir, n, ok)
		}
		if c.ok && Placeholder(dir, n) != c.v {
			t.Errorf("%q: Placeholder gives %q", c.v, Placeholder(dir, n))
		}
	}
	for _, v := range []string{"tg-file:x", "tg-out:", "tg-file:0"} {
		if !HasPlaceholderPrefix(v) {
			t.Errorf("%q has the prefix", v)
		}
	}
	if HasPlaceholderPrefix("x-tg-file:0") || HasPlaceholderPrefix("TG-OUT:0") {
		t.Error("only the exact prefixes count")
	}
}

// TestSegments: the parts of a file's path tg never uses.
func TestSegments(t *testing.T) {
	t.Parallel()
	for _, seg := range []string{"page.html", "docs", "a.b.c", "CONTENT.md", "console.txt", "com10.txt", "lpt.md", "a~b.md", "x~.md", "~1x.md", "v1~draft.html"} {
		if err := CheckSegment(seg); err != nil {
			t.Errorf("%q: %v", seg, err)
		}
	}
	for seg, want := range map[string]string{
		"":              "empty part",
		".":             "starts with a dot",
		"..":            "starts with a dot",
		".env":          "starts with a dot",
		".git":          "starts with a dot",
		".ssh":          "starts with a dot",
		"x:stream":      "colon",
		"page.html::$D": "colon",
		`a\b`:           "backslash",
		"CON":           "device name",
		"con.html":      "device name",
		"NUL.txt":       "device name",
		"Aux":           "device name",
		"COM1.md":       "device name",
		"lpt9":          "device name",
		"com" + sup1:    "device name",
		"CONIN$":        "device name",
		"page.html.":    "ends with a dot",
		"page.html ":    "ends with a dot or a space",
		// Short (8.3) names, refused on every platform on purpose: .claude's
		// is CLAUDE~1, which has no dot.
		"CLAUDE~1":      "short (8.3) name",
		"claude~1":      "short (8.3) name",
		"PROGRA~2.TXT":  "short (8.3) name",
		"page~12.html":  "short (8.3) name",
		"SETTIN~1.JSON": "short (8.3) name",
	} {
		err := CheckSegment(seg)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", seg, err, want)
		}
	}
}

// TestCheckName: the name the client sends, as the core checks it.
func TestCheckName(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, dir, kind string }{
		{"page.html", DirIn, KindText},
		{"docs/Page.HTM", DirIn, KindText},
		{"notes.md", DirIn, KindText},
		{"a/b/c.txt", DirIn, KindText},
		{"edits.json", DirIn, KindJSON},
		{"out/result.json", DirOut, KindJSON},
		{"page.html", DirOut, KindHTML},
		{"page.md", DirOut, KindText},
	} {
		kind, err := CheckName(c.name, c.dir)
		if err != nil || kind != c.kind {
			t.Errorf("%q %s: %q %v", c.name, c.dir, kind, err)
		}
	}
	for _, c := range []struct{ name, dir string }{
		{"", DirIn}, {"page.exe", DirIn}, {"page", DirIn}, {"page.htm", DirOut}, {"page.ps1", DirOut},
		{"../page.html", DirIn}, {".git/hooks/x.md", DirOut}, {"a//b.md", DirIn}, {"/abs.md", DirIn},
		{"a\\b.md", DirIn}, {"C:x.md", DirIn}, {"x" + rlo + "lmth.md", DirIn}, {"x" + esc + ".md", DirIn},
		{strings.Repeat("a", MaxNameBytes) + ".md", DirIn}, {"page.html", "sideways"},
	} {
		if _, err := CheckName(c.name, c.dir); err == nil {
			t.Errorf("%q %s: accepted", c.name, c.dir)
		}
	}
}

// TestCheckContent (D153): text is valid UTF-8 with no NUL and no C0
// control but TAB, LF and CR; a bidirectional control is refused, other
// invisible format characters are allowed; JSON parses and nests at most 32
// deep. The error names the rule, never the content.
func TestCheckContent(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ kind, text string }{
		{KindText, "<p>Hello</p>\r\n\tIndented.\n"},
		{KindText, "A family emoji joined" + zwj + "here, and a mark " + bom},
		{KindText, ""},
		{KindText, "a" + del + "b"},
		{KindJSON, `{"a":[1,2,{"b":null}]}`},
		{KindJSON, strings.Repeat("[", MaxJSONDepth) + strings.Repeat("]", MaxJSONDepth)},
		{KindHTML, "<p>x</p>"},
	} {
		if err := CheckContent(c.kind, []byte(c.text)); err != nil {
			t.Errorf("%s %q: %v", c.kind, c.text, err)
		}
	}
	for _, c := range []struct{ kind, text, want string }{
		{KindText, "ok\n" + string([]byte{0xff, 0xfe}), "not valid UTF-8 text (line 2)"},
		{KindText, "a" + nul + "b", "NUL byte"},
		{KindText, "a" + esc + "[31mred", "control character U+001B"},
		{KindText, "abc\n\ndef" + rlo + "cba", "bidirectional formatting character U+202E (line 3)"},
		{KindText, lri + "x", "bidirectional formatting character U+2066"},
		{KindJSON, `{"a":`, "not valid JSON"},
		{KindJSON, `{"a":1} {"b":2}`, "not valid JSON"},
		{KindJSON, strings.Repeat("[", MaxJSONDepth+1) + strings.Repeat("]", MaxJSONDepth+1), "nested more than 32 deep"},
		{KindJSON, `{"a":"` + rlo + `"}`, "bidirectional"},
		{"video", "x", "not one tg knows"},
	} {
		err := CheckContent(c.kind, []byte(c.text))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s %q: %v, want %q", c.kind, c.text, err, c.want)
			continue
		}
		if strings.Contains(err.Error(), "red") || strings.Contains(err.Error(), "cba") {
			t.Errorf("the message quotes the content: %v", err)
		}
	}
}

// TestReadFile: a file is read once inside an os.Root, by its open handle:
// a link, a folder, a hard-linked file, one swapped after it was looked at,
// one that grows while it is read and one over the limit are refused.
func TestReadFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("page.html", "<p>one</p>")
	write("other.html", "<p>other</p>")
	write("linked.html", "<p>linked</p>")
	if err := os.Link(filepath.Join(dir, "linked.html"), filepath.Join(dir, "second-name.html")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "folder.html"), 0o700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	if data, err := ReadFile(root, "page.html", 100, Hooks{}); err != nil || string(data) != "<p>one</p>" {
		t.Fatalf("a plain file: %q %v", data, err)
	}
	refuse := func(name string, max int64, h Hooks, want string) {
		t.Helper()
		_, err := ReadFile(root, name, max, h)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", name, err, want)
		}
	}
	refuse("missing.html", 100, Hooks{}, "does not exist")
	refuse("folder.html", 100, Hooks{}, "not a plain file")
	refuse("linked.html", 100, Hooks{}, "more than one hard link")
	refuse("page.html", 5, Hooks{}, "more than the 5 allowed")
	refuse("../outside.html", 100, Hooks{}, "cannot be looked at")
	// Swapped for another file after it was looked at. The old file is
	// renamed aside, not removed, so it stays alive and the new file cannot
	// get its freed inode (Linux reuses one at once; SameFile would then
	// see the same file).
	write("swap.html", "<p>checked</p>")
	refuse("swap.html", 100, Hooks{AfterLstat: func() {
		if err := os.Rename(filepath.Join(dir, "swap.html"), filepath.Join(dir, "swap-old.html")); err != nil {
			t.Error(err)
		}
		write("swap.html", "<p>swapped in</p>")
	}}, "changed between looking at it and opening it")
	// Grows while it is read.
	write("grow.html", "<p>short</p>")
	refuse("grow.html", 1000, Hooks{AfterOpen: func() {
		f, err := os.OpenFile(filepath.Join(dir, "grow.html"), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Error(err)
			return
		}
		_, _ = f.WriteString("<p>and more</p>")
		f.Close()
	}}, "changed size while it was read")
	// A file swapped after it was opened: what was opened is read.
	write("late.html", "<p>opened</p>")
	data, err := ReadFile(root, "late.html", 1000, Hooks{AfterOpen: func() {
		_ = os.Rename(filepath.Join(dir, "other.html"), filepath.Join(dir, "late.html"))
	}})
	if runtime.GOOS == "windows" && err != nil {
		// Windows refuses to replace a file another handle holds open.
	} else if err != nil || string(data) != "<p>opened</p>" {
		t.Errorf("swapped after open: %q %v", data, err)
	}
	// A symbolic link, where one can be made.
	if err := os.Symlink(filepath.Join(dir, "page.html"), filepath.Join(dir, "sym.html")); err == nil {
		refuse("sym.html", 100, Hooks{}, "not a plain file")
	} else {
		t.Logf("no symbolic link here (%v); the junction cases are in internal/client", err)
	}
	if _, err := ReadFile(root, "missing.html", 100, Hooks{}); !errors.Is(err, ErrNotFound) {
		t.Errorf("a missing file: %v, want ErrNotFound", err)
	}
}
