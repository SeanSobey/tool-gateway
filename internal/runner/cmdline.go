package runner

import (
	"strings"
	"unicode/utf16"
)

// MaxCommandLine is the longest command line Windows lets a process start
// with: 32,767 UTF-16 characters including the terminating null. The
// gateway holds every platform to it, so a request is decided the same way
// wherever the core runs.
const MaxCommandLine = 32766

// CommandLineLength is the length, in UTF-16 characters, of the command
// line Windows would build for path and args: each element quoted and
// escaped as Go's os/exec does (syscall.EscapeArg), joined by spaces.
func CommandLineLength(path string, args []string) int {
	n := escapedLength(path)
	for _, a := range args {
		n += 1 + escapedLength(a)
	}
	return n
}

// escapedLength follows syscall.EscapeArg: an element with no space, tab or
// double quote, and not empty, is left as it is; any other is put in double
// quotes, with each double quote escaped and backslashes before a quote, or
// before the closing quote, doubled.
func escapedLength(s string) int {
	plain := len(utf16.Encode([]rune(s)))
	if s != "" && !strings.ContainsAny(s, " \t\"") {
		return plain
	}
	n, slashes := 2, 0 // the two quotes
	for _, r := range s {
		switch r {
		case '\\':
			slashes++
		case '"':
			n += slashes + 1 // the backslashes doubled, and one for the quote
			slashes = 0
		default:
			slashes = 0
		}
	}
	return plain + n + slashes // trailing backslashes doubled before the closing quote
}
