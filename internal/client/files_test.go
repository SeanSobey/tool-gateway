package client

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/wire"
	"github.com/SeanSobey/tool-gateway/internal/xfer"
)

// The client's file rules (decisions D148, D153; threat model A25,
// A26, C14), on the wr fixture's rows: what it reads and sends, what it
// refuses before anything is sent, and where it writes what comes back.
// Hostile characters are built from code points.

var (
	tRLO = string(rune(0x202E))
	tNUL = string(rune(0x00))
	tESC = string(rune(0x1b))
)

// wrRows are the wr fixture's file flags (internal/packfixture), as a test
// table: confluence page put's --body-file, --edits-file (-e) and
// --output-file, and confluence page get's --output-file (-O).
var wrRows = []FileRow{
	{Pack: "wr", Command: "confluence page put", Long: "--body-file", Direction: xfer.DirIn, Kinds: []string{xfer.KindText}, MaxBytes: xfer.MaxFileBytes},
	{Pack: "wr", Command: "confluence page put", Long: "--edits-file", Short: "-e", Direction: xfer.DirIn, Kinds: []string{xfer.KindJSON}, MaxBytes: xfer.MaxFileBytes},
	{Pack: "wr", Command: "confluence page put", Long: "--output-file", Direction: xfer.DirOut, Kinds: []string{xfer.KindJSON, xfer.KindHTML}, MaxBytes: xfer.MaxFileBytes},
	{Pack: "wr", Command: "confluence page get", Long: "--output-file", Short: "-O", Direction: xfer.DirOut, Kinds: []string{xfer.KindJSON, xfer.KindHTML}, MaxBytes: xfer.MaxFileBytes},
}

// fileWorld is a machine for the file rules: a working folder, a temp
// folder with tg-files, TG_HOME, tg's own folder and a profile, all under
// one test folder, and a folder outside every root.
type fileWorld struct {
	t                                          *testing.T
	base, wd, tmp, tgFiles, home, bin, outside string
}

func newFileWorld(t *testing.T) *fileWorld {
	t.Helper()
	base := t.TempDir()
	w := &fileWorld{t: t, base: base, wd: filepath.Join(base, "work"), tmp: filepath.Join(base, "temp"), home: filepath.Join(base, "home"),
		bin: filepath.Join(base, "bin"), outside: filepath.Join(base, "outside")}
	w.tgFiles = filepath.Join(w.tmp, TempRootName)
	for _, d := range []string{w.wd, w.tgFiles, w.home, w.bin, w.outside, filepath.Join(base, "profile")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return w
}

// env is the file rules of the world, with the wr rows.
func (w *fileWorld) env() *fileEnv {
	return &fileEnv{rows: wrRows, wd: w.wd, tempDir: w.tmp, home: w.home, clientDir: w.bin, profile: filepath.Join(w.base, "profile")}
}

// write writes a file under the world's base folder.
func (w *fileWorld) write(rel, text string) string {
	w.t.Helper()
	p := filepath.Join(w.base, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		w.t.Fatal(err)
	}
	return p
}

func put(more ...string) []string {
	return append([]string{"wr", "confluence", "page", "put", "12345", "--site", "jira.example.test"}, more...)
}

func sha(text string) string {
	sum := sha256.Sum256([]byte(text))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// TestAttachFiles (D153): the files of a command in the table are read and
// sent, each argument replaced by its placeholder in the form it was given
// (separate or joined, long or short), the name relative to its root with
// forward slashes; an output is noted, not read; a command or flag the
// table does not name is sent as it is.
func TestAttachFiles(t *testing.T) {
	t.Parallel()
	w := newFileWorld(t)
	w.write("work/docs/page.html", "<p>Hello</p>\n")
	w.write("temp/tg-files/edits.json", `{"a":1}`)
	at, err := w.env().attach(put("--body-file", "docs/page.html", "-e", filepath.Join(w.tgFiles, "edits.json"), "--output-file=out.json", "--title", "T"))
	if err != nil {
		t.Fatal(err)
	}
	if want := put("--body-file", "tg-file:0", "-e", "tg-file:1", "--output-file=tg-out:2", "--title", "T"); !slices.Equal(at.args, want) {
		t.Errorf("args %q\nwant %q", at.args, want)
	}
	if len(at.files) != 3 {
		t.Fatalf("files %+v", at.files)
	}
	f0, f1, f2 := at.files[0], at.files[1], at.files[2]
	if f0.Index != 0 || f0.Flag != "--body-file" || f0.Direction != "in" || f0.Name != "docs/page.html" || string(f0.Data) != "<p>Hello</p>\n" ||
		f0.Bytes != int64(len(f0.Data)) || f0.SHA256 != sha("<p>Hello</p>\n") {
		t.Errorf("file 0 %+v", f0)
	}
	if f1.Index != 1 || f1.Flag != "--edits-file" || f1.Name != "edits.json" || string(f1.Data) != `{"a":1}` {
		t.Errorf("file 1 %+v", f1)
	}
	if f2.Index != 2 || f2.Direction != "out" || f2.Name != "out.json" || f2.Data != nil || f2.Bytes != 0 || f2.SHA256 != "" {
		t.Errorf("file 2 %+v", f2)
	}
	if len(at.outs) != 1 || at.outs[0].index != 2 || at.outs[0].root.given != w.wd || at.outs[0].rel != "out.json" {
		t.Errorf("outs %+v", at.outs[0])
	}
	// The read's short form.
	if at, err := w.env().attach([]string{"wr", "confluence", "page", "get", "12345", "-O", "page.html"}); err != nil || !slices.Equal(at.args[5:], []string{"-O", "tg-out:0"}) {
		t.Errorf("get -O: %v %v", at, err)
	}
	// Not in the table: sent as it is (the core refuses a path at a file
	// flag, and an unknown flag).
	for _, args := range [][]string{
		{"wr", "jira", "comment", "create", "ABC-1", "--body-file", "docs/page.html"},
		{"twg", "confluence", "page", "put", "--body-file", "docs/page.html"},
		put("--", "--body-file", "docs/page.html"),
		put("--body-file"),
	} {
		at, err := w.env().attach(args)
		if err != nil || !slices.Equal(at.args, args) || len(at.files) != 0 {
			t.Errorf("%q: %v %v", args, at, err)
		}
	}
}

// TestAttachRefused (D153, threat model A26): every hostile path and file is
// refused before anything is sent, naming the flag and the rule, never the
// content.
func TestAttachRefused(t *testing.T) {
	t.Parallel()
	w := newFileWorld(t)
	w.write("work/page.html", "<p>ok</p>")
	w.write("work/sub/page.html", "<p>ok</p>")
	w.write("outside/page.html", "<p>outside</p>")
	w.write("work/.hidden/page.html", "<p>hidden</p>")
	w.write("work/.env", "SECRET=1")
	w.write("work/page.exe", "MZ")
	w.write("work/page.json", `{}`)
	w.write("work/latin1.txt", "caf"+string([]byte{0xe9}))
	w.write("work/zero.txt", "a"+tNUL+"b")
	w.write("work/linked.html", "<p>two names</p>")
	w.write("work/esc.txt", "a"+tESC+"[2Jb")
	w.write("work/bidi.md", "total 100"+tRLO+"00")
	w.write("work/deep.json", strings.Repeat("[", 40)+strings.Repeat("]", 40))
	w.write("work/huge.txt", strings.Repeat("a", xfer.MaxFileBytes+1))
	w.write("home/page.html", "<p>state</p>")
	if err := os.Link(filepath.Join(w.wd, "linked.html"), filepath.Join(w.wd, "hard.html")); err != nil {
		t.Fatal(err)
	}
	if err := makeDirLink(filepath.Join(w.wd, "jump"), w.outside); err != nil {
		t.Fatalf("a junction or link: %v", err)
	}
	if err := os.Mkdir(filepath.Join(w.wd, "folder.html"), 0o700); err != nil {
		t.Fatal(err)
	}
	sep := string(filepath.Separator)
	cases := []attachCase{
		{"climbing out", put("--body-file", "sub/../page.html"), "starts with a dot"},
		{"climbing out of the root", put("--body-file", "../outside/page.html"), "starts with a dot"},
		{"outside the roots", put("--body-file", filepath.Join(w.outside, "page.html")), "the path is outside the working folder"},
		{"a UNC path", put("--body-file", `\\server.example.test\share\page.html`), "network or device path"},
		{"a UNC path with slashes", put("--body-file", "//server.example.test/share/page.html"), "network or device path"},
		{"a long path", put("--body-file", `\\?\`+filepath.Join(w.wd, "page.html")), "network or device path"},
		{"a device path", put("--body-file", `\\.\pipe\page.html`), "network or device path"},
		{"CON", put("--body-file", "CON"), "device name"},
		{"con with an extension", put("--body-file", "con.html"), "device name"},
		{"NUL in a folder", put("--body-file", "sub/NUL.txt"), "device name"},
		{"an alternate data stream", put("--body-file", "page.html:hidden"), "colon"},
		{"a junction or link", put("--body-file", "jump/page.html"), "link, a junction"},
		{"a hard link", put("--body-file", "hard.html"), "more than one hard link"},
		{"a folder", put("--body-file", "folder.html"), "not a plain file"},
		{"a missing file", put("--body-file", "gone.html"), "does not exist"},
		{"a dot folder", put("--body-file", ".hidden/page.html"), "starts with a dot"},
		{"the env file", put("--body-file", ".env"), "starts with a dot"},
		{"git hooks", put("--body-file", ".git/hooks/pre-commit"), "starts with a dot"},
		{"an extension outside the list", put("--body-file", "page.exe"), "extension is not one this flag takes (.html .htm .md .txt)"},
		{"json for a text flag", put("--body-file", "page.json"), "extension is not one this flag takes"},
		{"text for a json flag", put("-e", "page.html"), "extension is not one this flag takes (.json)"},
		{"not UTF-8", put("--body-file", "latin1.txt"), "not valid UTF-8 text"},
		{"a NUL", put("--body-file", "zero.txt"), "NUL byte"},
		{"an escape", put("--body-file", "esc.txt"), "control character U+001B"},
		{"a bidi control", put("--body-file", "bidi.md"), "bidirectional formatting character U+202E"},
		{"deep JSON", put("--edits-file", "deep.json"), "nested more than 32 deep"},
		{"a huge file", put("--body-file", "huge.txt"), "more than the 2097152 allowed"},
		{"under TG_HOME", put("--body-file", filepath.Join(w.home, "page.html")), "under TG_HOME"},
		{"in tg's own folder", put("--body-file", filepath.Join(w.bin, "page.html")), "folder tg itself is in"},
		{"a bidi control in the path", put("--body-file", "page"+tRLO+"lmth.md"), "control, bidirectional or other invisible character"},
		{"an empty path", put("--body-file="), "the path is empty"},
		{"a doubled separator", put("--body-file", "sub"+sep+sep+"page.html"), "empty part"},
		{"a trailing dot", put("--body-file", "page.html."), "ends with a dot"},
		{"given twice", put("--body-file", "page.html", "--body-file", "page.html"), "given more than once"},
		{"a typed placeholder", put("--title", "tg-file:0"), "only tg itself puts in a request"},
		{"a typed output placeholder", put("tg-out:0"), "only tg itself puts in a request"},
		{"a typed placeholder joined", put("--body-file=tg-file:0"), "only tg itself puts in a request"},
		{"a typed placeholder elsewhere", []string{"glab", "mr", "list", "--search=tg-out:1"}, "only tg itself puts in a request"},
		{"an output to a junction or link", put("--output-file", "jump/out.json"), "link, a junction"},
		{"an output to a folder", put("--output-file", "folder.html"), "is a folder, a link"},
		{"an output to git hooks", put("--output-file", ".git/hooks/post-commit.json"), "starts with a dot"},
		{"an output under TG_HOME", put("--output-file", filepath.Join(w.home, "out.json")), "under TG_HOME"},
		{"an output with an extension outside the list", put("--output-file", "out.ps1"), "extension is not one this flag takes (.json .html)"},
		{"an output in a missing folder", put("--output-file", "nowhere/out.json"), "a folder on the path does not exist"},
		{"two outputs to one path", []string{"wr", "confluence", "page", "get", "1", "-O", "a.json", "--output-file", "A.json"}, "given more than once"},
	}
	if runtime.GOOS == "windows" {
		cases = append(cases,
			attachCase{"a drive-relative path", put("--body-file", filepath.VolumeName(w.wd)+"page.html"), "drive-relative path"},
			attachCase{"from the root of the drive", put("--body-file", `\page.html`), "root of the current drive"},
		)
	}
	for _, c := range cases {
		_, err := w.env().attach(c.args)
		var fe *FileError
		if !errors.As(err, &fe) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
			continue
		}
		if strings.Contains(err.Error(), "SECRET") || strings.Contains(err.Error(), "hidden</p>") {
			t.Errorf("%s: the message quotes the content: %v", c.name, err)
		}
	}

	// Swapped after it was looked at, and grown while it was read. The old
	// file is renamed aside, not removed, so the new one cannot get its
	// freed inode (Linux reuses one at once).
	env := w.env()
	env.hooks.AfterLstat = func() {
		if err := os.Rename(filepath.Join(w.wd, "sub", "page.html"), filepath.Join(w.wd, "sub", "page-old.html")); err != nil {
			t.Error(err)
		}
		w.write("work/sub/page.html", "<p>swapped in</p>")
	}
	if _, err := env.attach(put("--body-file", "sub/page.html")); err == nil || !strings.Contains(err.Error(), "changed between looking at it and opening it") {
		t.Errorf("a swapped file: %v", err)
	}
	w.write("work/grow.md", "short")
	env = w.env()
	env.hooks.AfterOpen = func() {
		f, err := os.OpenFile(filepath.Join(w.wd, "grow.md"), os.O_APPEND|os.O_WRONLY, 0)
		if err == nil {
			_, _ = f.WriteString(" and longer")
			f.Close()
		}
	}
	if _, err := env.attach(put("--body-file", "grow.md")); err == nil || !strings.Contains(err.Error(), "changed size while it was read") {
		t.Errorf("a growing file: %v", err)
	}
}

// attachCase is a refused command and what the refusal says.
type attachCase struct {
	name string
	args []string
	want string
}

// TestWorkRoot (D153): the working folder is a root only when it is not a
// drive root, the profile folder or above it, TG_HOME or above it, or tg's
// own folder; then only the temp folder's tg-files is one.
func TestWorkRoot(t *testing.T) {
	t.Parallel()
	w := newFileWorld(t)
	w.write("work/page.html", "<p>ok</p>")
	w.write("temp/tg-files/page.html", "<p>ok</p>")
	profile := filepath.Join(w.base, "profile")
	for _, c := range []struct {
		name, wd, want string
	}{
		{"the profile", profile, "it is the profile folder"},
		{"above the profile", w.base, "it is the profile folder or a folder above it"},
		{"TG_HOME", w.home, "it is TG_HOME"},
		{"tg's own folder", w.bin, "it is the folder tg itself is in"},
		{"a drive root", filepath.VolumeName(w.base) + string(filepath.Separator), "it is a drive root"},
	} {
		env := w.env()
		env.wd = c.wd
		_, err := env.attach(put("--body-file", filepath.Join(w.wd, "page.html")))
		if err == nil || !strings.Contains(err.Error(), "the working folder is not one here: "+c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
		// The temp root still serves.
		if _, err := env.attach(put("--body-file", filepath.Join(w.tgFiles, "page.html"))); err != nil {
			t.Errorf("%s: the temp root: %v", c.name, err)
		}
	}
	// A tg-files that is a link or junction is no root.
	w2 := newFileWorld(t)
	w2.write("outside/page.html", "<p>x</p>")
	if err := os.Remove(w2.tgFiles); err != nil {
		t.Fatal(err)
	}
	if err := makeDirLink(w2.tgFiles, w2.outside); err != nil {
		t.Fatal(err)
	}
	if _, err := w2.env().attach(put("--body-file", filepath.Join(w2.tgFiles, "page.html"))); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Errorf("tg-files as a link: %v", err)
	}
}

// TestWorkRootThroughJunction (D153): a working folder reached
// through a junction (C:\Documents and Settings\<user> on Windows, a
// symbolic link elsewhere) is judged by its real path: a junction above the
// working folder that lands on the profile, or above TG_HOME, still makes
// it no root.
func TestWorkRootThroughJunction(t *testing.T) {
	t.Parallel()
	w := newFileWorld(t)
	profile := filepath.Join(w.base, "users", "me")
	home := filepath.Join(w.base, "state", "home")
	for _, d := range []string{profile, home} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	w.write("users/me/page.html", "<p>in the profile</p>")
	w.write("state/page.html", "<p>above TG_HOME</p>")
	if err := makeDirLink(filepath.Join(w.base, "legacy"), filepath.Join(w.base, "users")); err != nil {
		t.Fatal(err)
	}
	if err := makeDirLink(filepath.Join(w.base, "old-state"), filepath.Join(w.base, "state")); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, wd, want string }{
		{"the profile through a junction above it", filepath.Join(w.base, "legacy", "me"), "it is the profile folder or a folder above it"},
		{"above TG_HOME through a junction", filepath.Join(w.base, "old-state"), "it is TG_HOME (the state folder) or a folder above it"},
	} {
		env := w.env()
		env.wd, env.profile, env.home = c.wd, profile, home
		_, err := env.attach(put("--body-file", "page.html"))
		if err == nil || !strings.Contains(err.Error(), "the working folder is not one here: "+c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	// The other way round: the profile given through the junction, the
	// working folder by its real path.
	env := w.env()
	env.wd, env.profile, env.home = profile, filepath.Join(w.base, "legacy", "me"), home
	if _, err := env.attach(put("--body-file", "page.html")); err == nil || !strings.Contains(err.Error(), "it is the profile folder") {
		t.Errorf("the profile given through a junction: %v", err)
	}
	// TG_HOME given through a junction: a file under its real path is
	// still under TG_HOME.
	w.write("work/state-link-target/page.html", "<p>x</p>")
	env = w.env()
	env.home = filepath.Join(w.base, "work-home")
	if err := makeDirLink(env.home, filepath.Join(w.wd, "state-link-target")); err != nil {
		t.Fatal(err)
	}
	if _, err := env.attach(put("--body-file", "state-link-target/page.html")); err == nil || !strings.Contains(err.Error(), "under TG_HOME") {
		t.Errorf("TG_HOME given through a junction: %v", err)
	}
}

// swapToLink renames the folder dir to dir-old and puts in its place a
// junction (Windows) or a relative symbolic link (elsewhere) to target,
// inside the same root.
func swapToLink(t *testing.T, dir, target string) {
	t.Helper()
	if err := os.Rename(dir, dir+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := makeDirLink(dir, target); err != nil {
		t.Skipf("this system gives no way to make a folder link here (%v), so the swap cannot be made", err)
	}
}

// TestSwapToJunctionBeforeOpen (D153): a folder on the path swapped
// for a link to a dot folder inside the same root, after the parts were
// looked at and before the file is opened, is never read. Elsewhere than
// Windows os.Root follows the relative link inside the root, the open
// succeeds only through it, and the open file's real path (checkReal)
// refuses it. On Windows os.Root does not cross the junction at all (the
// file cannot be looked at through it), so the real-path check is shown on
// its own: on a handle opened through the junction, as TestShortNames does
// through a short name.
func TestSwapToJunctionBeforeOpen(t *testing.T) {
	t.Parallel()
	w := newFileWorld(t)
	w.write("work/sub/page.html", "<p>checked</p>")
	w.write("work/.hidden/page.html", "SECRET=1")
	env := w.env()
	env.afterWalk = func() { swapToLink(t, filepath.Join(w.wd, "sub"), filepath.Join(w.wd, ".hidden")) }
	at, err := env.attach(put("--body-file", "sub/page.html"))
	if err == nil {
		t.Fatalf("a swap to an in-root link was read: %+v", at)
	}
	if strings.Contains(err.Error(), "SECRET") {
		t.Errorf("the message quotes the content: %v", err)
	}
	if runtime.GOOS != "windows" {
		if !strings.Contains(err.Error(), "its real path, read from the open file, is not a plain path inside its root") {
			t.Errorf("a swap to an in-root link: %v, want the real-path refusal", err)
		}
		return
	}
	if !strings.Contains(err.Error(), "the file cannot be looked at") {
		t.Errorf("a swap to an in-root junction: %v, want os.Root's refusal", err)
	}
	roots := env.roots()
	if len(roots) == 0 {
		t.Fatal("no root")
	}
	f, err := os.Open(filepath.Join(w.wd, "sub", "page.html"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := env.checkReal(roots[0], f, false); !errors.Is(err, errRealPath) {
		t.Errorf("the real-path check through the junction: %v", err)
	}
}

// TestSwapOutputFolder (D153): the output's folder swapped for a link
// to a dot folder inside the same root after writeOut looked at the path
// again (before the temporary file is made), or after the temporary file
// was written (before the rename), is never written to: writeOut's
// real-path checks of the temporary file and of the folder refuse it, and
// nothing lands in the dot folder. On Windows os.Root does not make the
// temporary file through the junction at all, so the folder check is also
// shown on its own on a handle opened through the junction.
func TestSwapOutputFolder(t *testing.T) {
	t.Parallel()
	body := `{"id":"12345"}`
	ok := wire.OutFile{Index: 0, SHA256: sha(body), Bytes: int64(len(body)), Data: []byte(body)}
	for _, when := range []string{"after the walk", "before the rename"} {
		w := newFileWorld(t)
		if err := os.MkdirAll(filepath.Join(w.wd, "sub"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(w.wd, ".hidden"), 0o700); err != nil {
			t.Fatal(err)
		}
		env := w.env()
		at, err := env.attach(put("--output-file", "sub/out.json"))
		if err != nil {
			t.Fatal(err)
		}
		swap := func() { swapToLink(t, filepath.Join(w.wd, "sub"), filepath.Join(w.wd, ".hidden")) }
		if when == "after the walk" {
			env.afterOutWalk = swap
		} else {
			env.beforeRename = swap
		}
		errs := env.save(at, []wire.OutFile{ok})
		want := "its real path, read from the open file, is not a plain path inside its root"
		if runtime.GOOS == "windows" && when == "after the walk" {
			want = "a temporary file cannot be made beside the output"
		}
		if len(errs) != 1 || !strings.Contains(errs[0].Error(), want) {
			t.Errorf("%s: %v, want %q", when, errs, want)
		}
		if entries, err := os.ReadDir(filepath.Join(w.wd, ".hidden")); err != nil || len(entries) != 0 {
			t.Errorf("%s: written into the dot folder: %v %v", when, entries, err)
		}
		if runtime.GOOS == "windows" && when == "after the walk" {
			dir, err := os.Open(filepath.Join(w.wd, "sub"))
			if err != nil {
				t.Fatal(err)
			}
			if err := env.checkReal(at.outs[0].root, dir, true); !errors.Is(err, errRealPath) {
				t.Errorf("the folder's real-path check through the junction: %v", err)
			}
			dir.Close()
		}
	}
}

// TestWorkRootProfileDots (D153): a working folder inside a dot
// folder of the profile (.docker, a dot folder further down, reached
// through a junction or link) is no root, nor is a tg-files there; a dot
// part outside the profile (a worktree under a repository's
// .claude\worktrees) is no reason. When the profile cannot be had, the
// working folder is no root, and tg-files serves only if no part of its real
// path is a dot part or a short name.
func TestWorkRootProfileDots(t *testing.T) {
	t.Parallel()
	w := newFileWorld(t)
	profile := filepath.Join(w.base, "profile")
	w.write("profile/.docker/config.json", `{"auths":{}}`)
	w.write("profile/sub/.hidden/config.json", `{}`)
	w.write("outside/repo/.claude/worktrees/wt/page.html", "<p>a worktree</p>")
	w.write("temp/tg-files/page.html", "<p>ok</p>")
	if err := makeDirLink(filepath.Join(w.base, "dockerlink"), filepath.Join(profile, ".docker")); err != nil {
		t.Fatal(err)
	}
	refusal := "the working folder is not one here: it is inside a dot folder of the profile"
	for _, c := range []struct{ name, wd string }{
		{"the profile's .docker", filepath.Join(profile, ".docker")},
		{"a dot folder further down the profile", filepath.Join(profile, "sub", ".hidden")},
		{"the profile's .docker through a junction", filepath.Join(w.base, "dockerlink")},
	} {
		env := w.env()
		env.wd = c.wd
		_, err := env.attach(put("--edits-file", "config.json"))
		if err == nil || !strings.Contains(err.Error(), refusal) {
			t.Errorf("%s: %v", c.name, err)
		}
		if strings.Contains(errText(err), "auths") {
			t.Errorf("%s: the message quotes the content: %v", c.name, err)
		}
	}
	// A dot part outside the profile: a worktree folder serves.
	env := w.env()
	env.wd = filepath.Join(w.outside, "repo", ".claude", "worktrees", "wt")
	if at, err := env.attach(put("--body-file", "page.html")); err != nil || len(at.files) != 1 {
		t.Errorf("a worktree outside the profile: %v", err)
	}
	// The profile cannot be had: the working folder is no root, tg-files
	// still serves when its real path has no dot part.
	env = w.env()
	env.profile = ""
	if _, err := env.attach(put("--body-file", "page.html")); err == nil || !strings.Contains(err.Error(), "the working folder is not one here: the profile folder cannot be had from the system") {
		t.Errorf("no profile: %v", err)
	}
	if _, err := env.attach(put("--body-file", filepath.Join(w.tgFiles, "page.html"))); err != nil {
		t.Errorf("no profile: the temp root: %v", err)
	}
	// A tg-files inside a dot folder: no root when the profile cannot be
	// had, nor when the dot folder is the profile's.
	w.write("outside/.cache/tg-files/page.html", "<p>x</p>")
	w.write("profile/.cache/tg-files/page.html", "<p>x</p>")
	for _, c := range []struct{ name, profile, tmp, want string }{
		{"no profile", "", filepath.Join(w.outside, ".cache"), "a part of its real path starts with a dot"},
		{"the profile's own", profile, filepath.Join(profile, ".cache"), "it is inside a dot folder of the profile"},
	} {
		env := w.env()
		env.profile, env.tempDir = c.profile, c.tmp
		// A typed path through the dot folder is refused by its parts
		// already; the root itself must not be one either.
		for _, r := range env.roots() {
			if strings.Contains(r.real, ".cache") {
				t.Errorf("tg-files, %s: a root %+v", c.name, r)
			}
		}
		if text := env.rootsText(); !strings.Contains(text, "the temp folder's tg-files is not one here: ") || !strings.Contains(text, c.want) {
			t.Errorf("tg-files, %s: %s", c.name, text)
		}
	}
}

// errText is an error's text, "" for none.
func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// TestSaveOutputs (D153): an output is written only to the path the
// caller's argument gave for its index, after its size and SHA-256 are
// checked, by a temporary file and a rename (replacing a plain file); a
// file for any other index (a path the core would name) is never written,
// nor one over the limit, nor over a folder put there meanwhile.
func TestSaveOutputs(t *testing.T) {
	t.Parallel()
	w := newFileWorld(t)
	w.write("work/out/old.json", "old")
	env := w.env()
	at, err := env.attach(put("--output-file", "out/old.json"))
	if err != nil {
		t.Fatal(err)
	}
	body := `{"id":"12345"}`
	ok := wire.OutFile{Index: 0, SHA256: sha(body), Bytes: int64(len(body)), Data: []byte(body)}
	if errs := env.save(at, []wire.OutFile{ok}); len(errs) != 0 {
		t.Fatalf("save: %v", errs)
	}
	if data, err := os.ReadFile(filepath.Join(w.wd, "out", "old.json")); err != nil || string(data) != body {
		t.Errorf("written %q %v", data, err)
	}
	if entries, _ := os.ReadDir(filepath.Join(w.wd, "out")); len(entries) != 1 {
		t.Errorf("a temporary file was left: %v", entries)
	}
	for _, c := range []struct {
		name string
		file wire.OutFile
		want []string
	}{
		// Another index: refused, and the output asked for did not come.
		{"another index", wire.OutFile{Index: 3, SHA256: sha(body), Bytes: int64(len(body)), Data: []byte(body)},
			[]string{"which no output flag of this command asked for", "--output-file: no file came back from the backend"}},
		{"a hash that does not match", wire.OutFile{Index: 0, SHA256: sha("x"), Bytes: int64(len(body)), Data: []byte(body)}, []string{"does not match its size and SHA-256"}},
		{"a size that does not match", wire.OutFile{Index: 0, SHA256: sha(body), Bytes: 1, Data: []byte(body)}, []string{"does not match its size and SHA-256"}},
	} {
		errs := env.save(at, []wire.OutFile{c.file})
		if len(errs) != len(c.want) {
			t.Errorf("%s: %v", c.name, errs)
			continue
		}
		for i, want := range c.want {
			if !strings.Contains(errs[i].Error(), want) {
				t.Errorf("%s: %v, want %q", c.name, errs[i], want)
			}
		}
	}
	// An output that never came back (D153): an error, never a
	// silent success over the file already there.
	if errs := env.save(at, nil); len(errs) != 1 || !strings.Contains(errs[0].Error(), "--output-file: no file came back from the backend, so nothing was written; a file already at that path is not this run's output") {
		t.Errorf("a missing output: %v", errs)
	}
	big := strings.Repeat("x", xfer.MaxFileBytes+1)
	if errs := env.save(at, []wire.OutFile{{Index: 0, SHA256: sha(big), Bytes: int64(len(big)), Data: []byte(big)}}); len(errs) != 1 || !strings.Contains(errs[0].Error(), "more than the 2097152 allowed") {
		t.Errorf("over the limit: %v", errs)
	}
	if data, _ := os.ReadFile(filepath.Join(w.wd, "out", "old.json")); string(data) != body {
		t.Errorf("a refused file changed the output: %q", data)
	}
	// A folder, or a junction, put in the output's place after the command
	// was sent is never replaced or written through.
	at2, err := env.attach(put("--output-file", "out/new.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(w.wd, "out", "new.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if errs := env.save(at2, []wire.OutFile{ok}); len(errs) != 1 || !strings.Contains(errs[0].Error(), "is a folder, a link") {
		t.Errorf("a folder in its place: %v", errs)
	}
	at3, err := env.attach(put("--output-file", "later/new.json"))
	if err == nil {
		t.Fatalf("a missing folder was taken: %+v", at3)
	}
	if err := os.Mkdir(filepath.Join(w.wd, "moved"), 0o700); err != nil {
		t.Fatal(err)
	}
	at4, err := env.attach(put("--output-file", "moved/new.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(w.wd, "moved")); err != nil {
		t.Fatal(err)
	}
	if err := makeDirLink(filepath.Join(w.wd, "moved"), w.outside); err != nil {
		t.Fatal(err)
	}
	if errs := env.save(at4, []wire.OutFile{ok}); len(errs) != 1 || !strings.Contains(errs[0].Error(), "link, a junction") {
		t.Errorf("a junction in its place: %v", errs)
	}
	if _, err := os.Stat(filepath.Join(w.outside, "new.json")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("written through the junction: %v", err)
	}
}

// TestShippedFileRows: the compiled table names only twg's Confluence file
// flags (D153), each within the limits and with kinds its direction takes.
// TestShippedFileRowsMatchTwg (cmd/tg) checks them against the shipped twg
// grammar.
func TestShippedFileRows(t *testing.T) {
	t.Parallel()
	for _, r := range ShippedFileRows {
		kinds := xfer.KindsFor(r.Direction)
		if r.Pack != "twg" || !strings.HasPrefix(r.Command, "confluence content ") || !strings.HasPrefix(r.Long, "--") || kinds == nil ||
			r.MaxBytes < 1 || r.MaxBytes > xfer.MaxFileBytes || len(r.Kinds) == 0 {
			t.Errorf("row %+v", r)
		}
		for _, k := range r.Kinds {
			if !slices.Contains(kinds, k) {
				t.Errorf("row %+v: kind %s", r, k)
			}
		}
	}
}
