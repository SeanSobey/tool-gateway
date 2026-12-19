package runner

import (
	"syscall"
	"testing"
	"unicode/utf16"
)

// TestCommandLineLengthMatchesWindows compares the count with the command
// line Go itself builds on Windows.
func TestCommandLineLengthMatchesWindows(t *testing.T) {
	args := []string{"", "a", "a b", `say "hi"`, `a\`, `a\ b\`, `a\\"b c`, "tab\there", "€uro", `\\server\share x\`}
	for _, a := range args {
		want := len(utf16.Encode([]rune(syscall.EscapeArg(`C:\Program Files\nodejs\node.exe`) + " " + syscall.EscapeArg(a))))
		if got := CommandLineLength(`C:\Program Files\nodejs\node.exe`, []string{a}); got != want {
			t.Errorf("%q: got %d, want %d", a, got, want)
		}
	}
}
