package client

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// shortNameOf is the short (8.3) name the volume gave a path's last part,
// or "" when it gave none (8.3 names off on the volume).
func shortNameOf(t *testing.T, p string) string {
	t.Helper()
	long, err := windows.UTF16PtrFromString(p)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, 1024)
	n, err := windows.GetShortPathName(long, &buf[0], uint32(len(buf)))
	if err != nil || n == 0 {
		return ""
	}
	short := filepath.Base(windows.UTF16ToString(buf[:n]))
	if strings.EqualFold(short, filepath.Base(p)) || !strings.Contains(short, "~") {
		return ""
	}
	return short
}

// TestShortNames (D153): a dot folder's short name has no dot
// (.claude is CLAUDE~1), so it would pass the dot rule and os.Root would
// open it. A short name is refused by its shape, reading and writing; and
// the real-path check from the open handle refuses the file on its own.
func TestShortNames(t *testing.T) {
	t.Parallel()
	w := newFileWorld(t)
	w.write("work/.secretstuff/settings.html", "<p>local settings</p>")
	short := shortNameOf(t, filepath.Join(w.wd, ".secretstuff"))
	if short == "" {
		t.Skip("this volume gives no short (8.3) names (8.3 creation is off), so the short-name cases cannot be made here; TestSegments covers the shape refusal")
	}
	if _, err := w.env().attach(put("--body-file", short+`\settings.html`)); err == nil || !strings.Contains(err.Error(), "short (8.3) name") {
		t.Errorf("reading through %s: %v", short, err)
	}
	if _, err := w.env().attach(put("--output-file", short+`\out.json`)); err == nil || !strings.Contains(err.Error(), "short (8.3) name") {
		t.Errorf("writing through %s: %v", short, err)
	}
	// The real-path check alone: the file opened through its short name
	// has .secretstuff in its real path.
	env := w.env()
	roots := env.roots()
	if len(roots) == 0 {
		t.Fatal("no root")
	}
	f, err := os.Open(filepath.Join(w.wd, short, "settings.html"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := env.checkReal(roots[0], f, false); !errors.Is(err, errRealPath) {
		t.Errorf("the real-path check through %s: %v", short, err)
	}
	// A working folder that is the profile's dot folder by its short name
	// (CLAUDE~1 for .claude) is no root.
	w.write("profile/.dockerish/config.json", `{}`)
	profileShort := shortNameOf(t, filepath.Join(w.base, "profile", ".dockerish"))
	if profileShort == "" {
		t.Fatal("the volume gave the first dot folder a short name but not the second")
	}
	env = w.env()
	env.wd = filepath.Join(w.base, "profile", profileShort)
	if _, err := env.attach(put("--edits-file", "config.json")); err == nil || !strings.Contains(err.Error(), "the working folder is not one here: it is inside a dot folder of the profile") {
		t.Errorf("the working folder %s in the profile: %v", profileShort, err)
	}
}
