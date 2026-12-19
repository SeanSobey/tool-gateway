// Package xfer holds the file-transfer rules the tg client and the core
// share (decisions D148 and D153; architecture.md section 10.1,
// "Twg writes", "File transfer"; threat model A25, A26). A file never
// travels as a path: the client reads a file the caller names, under its own
// compiled table and roots, and sends its bytes; the argument carries a
// placeholder (tg-file:<n> for a file sent to the backend, tg-out:<n> for a
// file the backend writes and the client saves); the core writes the bytes
// into the run's own folder and puts that path in place of the placeholder
// only when it runs the backend.
//
// The package needs only the standard library and, on Windows,
// golang.org/x/sys/windows (FinalPath): the client loads no pack and parses
// nothing, and uses only these rules.
package xfer

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The placeholders a file flag's value carries between the client and the
// core: InPrefix for a file sent to the backend, OutPrefix for one the
// backend writes. The number is the file's index in the request, 0 to
// MaxFiles-1, in decimal with no leading zero.
const (
	InPrefix  = "tg-file:"
	OutPrefix = "tg-out:"
)

// Directions of a file flag (pack-format.md section 16, `file.direction`).
const (
	DirIn  = "in"
	DirOut = "out"
)

// Kinds of file a file flag takes (`file.kinds`): text and json for a file
// sent to the backend; text, json and html for one it writes.
const (
	KindText = "text"
	KindJSON = "json"
	KindHTML = "html"
)

// Limits (D153).
const (
	// MaxFileBytes caps one file, either way: 2 MiB.
	MaxFileBytes = 2 << 20
	// MaxFiles caps the files of one request.
	MaxFiles = 8
	// MaxJSONDepth caps how deeply a JSON file may nest.
	MaxJSONDepth = 32
	// MaxNameBytes caps a file's display name (its path inside its root).
	MaxNameBytes = 512
)

// KindsFor lists the kinds a direction may take.
func KindsFor(dir string) []string {
	switch dir {
	case DirIn:
		return []string{KindText, KindJSON}
	case DirOut:
		return []string{KindText, KindJSON, KindHTML}
	}
	return nil
}

// KindOf is the kind of a file of a direction by its extension (with its
// dot, any case), or "" when the direction takes no such extension. A file
// sent to the backend: .html.htm.md and .txt are text.json is json.
// A file the backend writes: .json is json.html is html.md and .txt are
// text.
func KindOf(dir, ext string) string {
	switch dir {
	case DirIn:
		switch strings.ToLower(ext) {
		case ".html", ".htm", ".md", ".txt":
			return KindText
		case ".json":
			return KindJSON
		}
	case DirOut:
		switch strings.ToLower(ext) {
		case ".json":
			return KindJSON
		case ".html":
			return KindHTML
		case ".md", ".txt":
			return KindText
		}
	}
	return ""
}

// Placeholder is the placeholder of file n of a direction.
func Placeholder(dir string, n int) string {
	if dir == DirOut {
		return OutPrefix + strconv.Itoa(n)
	}
	return InPrefix + strconv.Itoa(n)
}

// HasPlaceholderPrefix reports whether v starts as a placeholder does
// (tg-file: or tg-out:), well formed or not. The client refuses such a value
// from the caller, and the core takes one only at a file flag.
func HasPlaceholderPrefix(v string) bool {
	return strings.HasPrefix(v, InPrefix) || strings.HasPrefix(v, OutPrefix)
}

// ParsePlaceholder reads a placeholder: its direction and index. ok is false
// for anything else, a malformed one included (a leading zero, a sign, an
// index of MaxFiles or more).
func ParsePlaceholder(v string) (dir string, n int, ok bool) {
	var num string
	switch {
	case strings.HasPrefix(v, InPrefix):
		dir, num = DirIn, v[len(InPrefix):]
	case strings.HasPrefix(v, OutPrefix):
		dir, num = DirOut, v[len(OutPrefix):]
	default:
		return "", 0, false
	}
	if num == "" || len(num) > 2 || (len(num) > 1 && num[0] == '0') {
		return "", 0, false
	}
	for _, c := range num {
		if c < '0' || c > '9' {
			return "", 0, false
		}
	}
	n, _ = strconv.Atoi(num)
	if n >= MaxFiles {
		return "", 0, false
	}
	return dir, n, true
}

// IsBidiControl reports whether r is an invisible bidirectional formatting
// character (U+061C, U+200E, U+200F, U+202A to U+202E, U+2066 to U+2069), as
// grammar.IsBidiControl does.
func IsBidiControl(r rune) bool {
	return r == 0x061c || r == 0x200e || r == 0x200f || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069)
}

// reservedNames are Windows device names: a path segment that is one of
// them, with any extension and in any case, names a device, not a file.
var reservedNames = map[string]bool{
	"con": true, "prn": true, "aux": true, "nul": true, "conin$": true, "conout$": true, "clock$": true,
}

// ReservedName reports whether a path segment is a Windows device name
// (CON, PRN, AUX, NUL, COM0 to COM9, LPT0 to LPT9, CONIN$, CONOUT$, CLOCK$,
// and the superscript-digit forms), whatever follows its first dot and
// whatever the case. The client refuses one on every platform, so a command
// that works on one works on the other.
func ReservedName(seg string) bool {
	base := seg
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	base = strings.ToLower(strings.TrimRight(base, " "))
	if reservedNames[base] {
		return true
	}
	if len(base) >= 4 && (strings.HasPrefix(base, "com") || strings.HasPrefix(base, "lpt")) {
		rest := base[3:]
		if len(rest) == 1 && rest[0] >= '0' && rest[0] <= '9' {
			return true
		}
		// The superscript digits one, two and three, which Windows also
		// reads as a port number.
		for _, r := range []rune{0xb9, 0xb2, 0xb3} {
			if rest == string(r) {
				return true
			}
		}
	}
	return false
}

// unsafeNameRune is a character no path or name may hold: a control
// character, a bidirectional control or any other invisible format
// character (Cf), each of which can make a name read as another.
func unsafeNameRune(r rune) bool {
	return unicode.IsControl(r) || IsBidiControl(r) || unicode.Is(unicode.Cf, r) || r == 0x2028 || r == 0x2029
}

// UnsafePathText reports why a path or name as typed may not be used, or ""
// when its characters are fine: not UTF-8, or a control or invisible
// character.
func UnsafePathText(p string) string {
	if !utf8.ValidString(p) {
		return "the path is not valid UTF-8"
	}
	if strings.ContainsFunc(p, unsafeNameRune) {
		return "the path holds a control, bidirectional or other invisible character"
	}
	return ""
}

// CheckSegment checks one segment of a file's path: not empty, not starting
// with a dot (".", "..", ".env", ".git", ".ssh"), no ":" (an alternate data
// stream, or a drive), no backslash, not a device name, not a short (8.3)
// name (ShortName), not ending in a dot or a space (Windows drops them, so
// the name would mean another file).
func CheckSegment(seg string) error {
	switch {
	case seg == "":
		return errors.New("the path has an empty part (a doubled separator)")
	case strings.HasPrefix(seg, "."):
		return errors.New("a part of the path starts with a dot (., .., .env, .git, .ssh): such files and folders are never read or written")
	case strings.ContainsRune(seg, ':'):
		return errors.New("a part of the path holds a colon (an alternate data stream or a drive)")
	case strings.ContainsRune(seg, '\\'):
		return errors.New("a part of the path holds a backslash")
	case ReservedName(seg):
		return errors.New("a part of the path is a device name (CON, NUL, COM1, LPT1 and the like)")
	case ShortName(seg):
		return errors.New("a part of the path looks like a Windows short (8.3) name (a ~ and digits before the extension), which can stand for a dot folder such as .claude; give the long name")
	case strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " "):
		return errors.New("a part of the path ends with a dot or a space, which Windows drops")
	}
	return nil
}

// CheckName checks a file's display name as the client sends it: its path
// inside its root, with forward slashes, every segment as CheckSegment
// wants, at most MaxNameBytes bytes, with an extension the direction takes.
// It returns the name's kind.
func CheckName(name, dir string) (string, error) {
	if name == "" || len(name) > MaxNameBytes {
		return "", fmt.Errorf("the file's name is empty or longer than %d bytes", MaxNameBytes)
	}
	if why := UnsafePathText(name); why != "" {
		return "", errors.New("the file's name holds a control, bidirectional or other invisible character")
	}
	for _, seg := range strings.Split(name, "/") {
		if err := CheckSegment(seg); err != nil {
			return "", err
		}
	}
	kind := KindOf(dir, path.Ext(name))
	if kind == "" {
		return "", fmt.Errorf("the file's extension is not one of %s", strings.Join(Extensions(dir), " "))
	}
	return kind, nil
}

// Extensions lists the extensions a direction takes.
func Extensions(dir string) []string {
	if dir == DirOut {
		return []string{".json", ".html", ".md", ".txt"}
	}
	return []string{".html", ".htm", ".md", ".txt", ".json"}
}

// CheckContent checks a file's bytes for its kind. Every kind is text:
// valid UTF-8, no NUL and no C0 control character but TAB, LF and CR, no
// bidirectional formatting character (D153; other invisible format
// characters, such as the zero-width joiners in emoji, are allowed and
// shown escaped by tg approve). A json file must also be one JSON value,
// nested at most MaxJSONDepth deep. The error names the rule and the line,
// never the content.
func CheckContent(kind string, data []byte) error {
	line := 1
	for i := 0; i < len(data); {
		r, size := utf8.DecodeRune(data[i:])
		switch {
		case r == utf8.RuneError && size <= 1:
			return fmt.Errorf("the file is not valid UTF-8 text (line %d)", line)
		case r == 0:
			return fmt.Errorf("the file holds a NUL byte (line %d)", line)
		case r == '\n':
			line++
		case r == '\t' || r == '\r':
		case r < 0x20:
			return fmt.Errorf("the file holds a control character U+%04X other than a tab, line feed or carriage return (line %d)", r, line)
		case IsBidiControl(r):
			return fmt.Errorf("the file holds a bidirectional formatting character U+%04X (line %d)", r, line)
		}
		i += size
	}
	switch kind {
	case KindJSON:
		return checkJSON(data)
	case KindText, KindHTML:
		return nil
	}
	return fmt.Errorf("the kind %q is not one tg knows", kind)
}

// checkJSON checks that data is one JSON value nested at most MaxJSONDepth
// deep.
func checkJSON(data []byte) error {
	if !json.Valid(data) {
		return errors.New("the file is not valid JSON")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	depth := 0
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return errors.New("the file is not valid JSON")
		}
		if d, ok := tok.(json.Delim); ok {
			switch d {
			case '{', '[':
				depth++
				if depth > MaxJSONDepth {
					return fmt.Errorf("the file's JSON is nested more than %d deep", MaxJSONDepth)
				}
			default:
				depth--
			}
		}
	}
}
