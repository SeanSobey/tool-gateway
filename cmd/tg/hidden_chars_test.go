package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// hiddenReason says why a character must not appear raw in a text
// file, or "" if it may. Every character here is an escape on purpose: this
// file must never hold one raw.
func hiddenReason(r rune, offset int) string {
	switch {
	case r == '\t' || r == '\n' || r == '\r':
		return ""
	case r < 0x20:
		return "C0 control"
	case r == 0x7F:
		return "DEL"
	case r >= 0x80 && r <= 0x9F:
		return "C1 control"
	case r == '\u2028' || r == '\u2029':
		return "line or paragraph separator"
	case r == '\u200E' || r == '\u200F' || r == '\u061C',
		r >= '\u202A' && r <= '\u202E',
		r >= '\u2066' && r <= '\u2069':
		return "bidirectional control"
	case r == '\uFEFF' && offset != 0:
		return "byte order mark inside the file"
	}
	return ""
}

// TestNoHiddenCharacters fails for any invisible or direction-changing
// character written raw in a text file. Test inputs that need one
// write it as an escape (\u202E, \x1b) so a reader and a diff can see it.
// Tracked files and untracked, not-ignored files are both checked, so a new
// file is covered before it is added.
func TestNoHiddenCharacters(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not available, so tracked files cannot be listed")
	}
	cmd := exec.Command("git", "-C", root, "ls-files", "-z")
	out, err := cmd.Output()
	if err != nil {
		t.Skipf("git ls-files failed (not a git checkout?): %v", err)
	}
	untracked, err := exec.Command("git", "-C", root, "ls-files", "-z", "--others", "--exclude-standard").Output()
	if err != nil {
		t.Skipf("git ls-files --others failed (not a git checkout?): %v", err)
	}
	checked := 0
	seen := map[string]bool{}
	for _, name := range strings.Split(string(out)+"\x00"+string(untracked), "\x00") {
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			continue // listed but deleted in the working tree
		}
		head := data
		if len(head) > 8192 {
			head = head[:8192]
		}
		if bytes.IndexByte(head, 0) >= 0 {
			continue // binary
		}
		checked++
		line := 1
		for i := 0; i < len(data); {
			r, size := utf8.DecodeRune(data[i:])
			if r == utf8.RuneError && size == 1 {
				i++
				continue
			}
			if r == '\n' {
				line++
			}
			if why := hiddenReason(r, i); why != "" {
				t.Errorf("%s:%d: raw U+%04X (%s); write it as an escape", name, line, r, why)
			}
			i += size
		}
	}
	if checked < 50 {
		t.Fatalf("only %d text files checked; git ls-files is looking in the wrong place", checked)
	}
}
