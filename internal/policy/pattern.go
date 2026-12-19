package policy

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// Command patterns.
//
// A command pattern is command words separated by single spaces, each word
// lower-case letters, digits and dashes, starting with a letter or digit.
// The last word may be "*", which matches one or more further whole words:
// "mr *" covers "mr list" and "mr note list" but not "mr" itself, nor
// "mrx list". "*" alone covers every command of the pack. "*" anywhere else,
// or inside a word ("mr li*"), is refused when the pattern is written. Any
// other pattern matches exactly one command path.
//
// Target patterns.
//
// A target value, and a target pattern, is one or more segments separated by
// single slashes. A segment is letters, digits, underscores, dots, dashes,
// "@" and "+"; it is not "." or "..", and does not start with a dash. Nothing
// else is a valid target: no percent-encoding, backslash, whitespace,
// leading, trailing or doubled slash, scheme or host. A pattern is either
// exact ("group/project", which matches only that value) or a prefix of
// whole segments ending in "/*" ("group/*", which matches every value with
// at least one more segment below group, at any depth: "group/a",
// "group/a/b"; not "group", "group-evil/x" or "groupx/a"). Matching is exact
// in case: "Group/project" is a different target from "group/project" and
// is not matched by a pattern written in lower case. A value that is not a
// valid target matches nothing, so "group/../other" and "group/a/" are
// refused even under "group/*".

// A segment may also hold "@" and "+", so a Salesforce org can be
// named by its username (dev.user@example.test). Neither character is a
// separator or has a meaning in a pattern, and the grammar's own format for
// each kind is checked first.
var (
	wordRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	segmentRe = regexp.MustCompile(`^[A-Za-z0-9_.@+-]+$`)
)

var errCommandPattern = errors.New(`must be command words separated by single spaces, optionally ending in " *", or "*" alone`)

// CheckCommandPattern reports whether p is a valid command pattern.
func CheckCommandPattern(p string) error {
	if p == "*" {
		return nil
	}
	words := strings.Split(strings.TrimSuffix(p, " *"), " ")
	for _, w := range words {
		if !wordRe.MatchString(w) {
			return errCommandPattern
		}
	}
	return nil
}

// MatchRule reports whether a rule of the given effect covers a command
// path for a request of operation op (D146): an allow rule covers anything
// but a read (a write) only when its pattern is the command exactly, so "*"
// and "mr *" never allow one; a deny rule, and an allow rule on a read,
// cover by pattern as MatchCommand does ("deny glab *" blocks writes). An
// approval rule (D153) matches like an allow on a write, exactly, and never
// matches a read: it is a grant with a condition, for writes only.
func MatchRule(effect, pattern, path, op string) bool {
	switch {
	case effect == storage.EffectApproval:
		return strictWhitelist(op) && path != "" && pattern == path
	case effect == storage.EffectAllow && strictWhitelist(op):
		return path != "" && pattern == path
	}
	return MatchCommand(pattern, path)
}

// GrantEffect reports whether an effect grants a request when its rule
// decides a layer: allow, or approval (a grant on the condition that a
// person approves the run, D153).
func GrantEffect(effect string) bool {
	return effect == storage.EffectAllow || effect == storage.EffectApproval
}

// MatchCommand reports whether a command pattern covers a command path.
func MatchCommand(pattern, path string) bool {
	if path == "" {
		return false
	}
	if pattern == "*" {
		return true
	}
	if prefix, ok := strings.CutSuffix(pattern, " *"); ok {
		return strings.HasPrefix(path, prefix+" ")
	}
	return pattern == path
}

func validSegments(v string) bool {
	if v == "" {
		return false
	}
	for _, s := range strings.Split(v, "/") {
		if !segmentRe.MatchString(s) || s == "." || s == ".." || strings.HasPrefix(s, "-") {
			return false
		}
	}
	return true
}

// ValidTarget reports whether v is a valid target value.
func ValidTarget(v string) bool { return validSegments(v) }

// Suffix patterns (D150).
//
// A pattern of target kind "org" (sf's org, named by the username of the
// login used on it) may also be a suffix pattern "*@<domain>": a leading
// "*", a literal ASCII "@", then a domain of lower-case ASCII letters,
// digits, "." and "-", not starting or ending with "." or "-", with no "..",
// at most 253 characters. It matches a target that is one segment (no "/")
// with something before its last "@", exactly when the part after that last
// "@" equals the domain, case aside (ASCII): "*@sandbox.example.test" matches
// "dev.user@sandbox.example.test" and "Dev.User@SANDBOX.example.test", not
// "user@evil.sandbox.example.test", "user@sandbox.example.test.evil",
// "user@sandbox.example.test." or "@sandbox.example.test". There is no other
// wildcard: a bare "*", "*@" with no domain, a second "@", "*" anywhere else,
// and any other character (white space, a control, a bidi control, a
// look-alike "@") are refused when the pattern is written, and a suffix
// pattern of any other kind is refused too. The kind is the entry's or the
// scope pattern's own target kind, so every check and match takes it.
//
// Coverage (a scope inside a whitelist, an entry inside the platform's): a
// suffix pattern covers an exact target in its domain and the same suffix
// pattern; an exact target or a "/*" prefix never covers a suffix pattern,
// and a suffix pattern never covers a "/*" prefix (no target has both forms).

// SuffixKind is the one target kind whose patterns may be suffix patterns.
const SuffixKind = "org"

// maxSuffixDomain is the longest domain of a suffix pattern.
const maxSuffixDomain = 253

// suffixDomain returns the domain of p when p is a well-formed suffix
// pattern "*@<domain>" (whatever the kind).
func suffixDomain(p string) (string, bool) {
	d, ok := strings.CutPrefix(p, "*@")
	if !ok || d == "" || len(d) > maxSuffixDomain || strings.Contains(d, "..") {
		return "", false
	}
	for i := 0; i < len(d); i++ {
		c := d[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '.' || c == '-') {
			return "", false
		}
	}
	if first, last := d[0], d[len(d)-1]; first == '.' || first == '-' || last == '.' || last == '-' {
		return "", false
	}
	return d, true
}

// IsSuffixPattern reports whether p is a valid pattern of kind that is a
// suffix pattern.
func IsSuffixPattern(kind, p string) bool {
	_, ok := suffixDomain(p)
	return ok && kind == SuffixKind
}

// matchSuffix reports whether a valid target value is one segment whose
// part after its last "@" is domain, case aside (ASCII), with something
// before that "@".
func matchSuffix(domain, value string) bool {
	if strings.Contains(value, "/") {
		return false
	}
	i := strings.LastIndexByte(value, '@')
	if i <= 0 {
		return false
	}
	host := value[i+1:]
	if len(host) != len(domain) {
		return false
	}
	for j := 0; j < len(host); j++ {
		c := host[j]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != domain[j] {
			return false
		}
	}
	return true
}

var (
	errTargetPattern    = errors.New(`must be path segments separated by single slashes, optionally ending in "/*"`)
	errOrgTargetPattern = errors.New(`must be path segments separated by single slashes, optionally ending in "/*", or "*@" and a domain (lower-case letters, digits, "." and "-", not starting or ending with "." or "-", no "..", at most 253 characters)`)
)

// CheckTargetPattern reports whether p is a valid target pattern of a
// target kind: exact, a "/*" prefix, or, for kind org only, a suffix
// pattern.
func CheckTargetPattern(kind, p string) error {
	if kind == SuffixKind {
		if strings.HasPrefix(p, "*") {
			if _, ok := suffixDomain(p); !ok {
				return errOrgTargetPattern
			}
			return nil
		}
		if !validSegments(strings.TrimSuffix(p, "/*")) {
			return errOrgTargetPattern
		}
		return nil
	}
	if _, ok := suffixDomain(p); ok {
		return fmt.Errorf(`is a suffix pattern ("*@" and a domain), which only target kind %s takes; a %s pattern must be path segments separated by single slashes, optionally ending in "/*"`, SuffixKind, kind)
	}
	if !validSegments(strings.TrimSuffix(p, "/*")) {
		return errTargetPattern
	}
	return nil
}

// MatchTarget reports whether a target pattern of a kind covers a target
// value.
func MatchTarget(kind, pattern, value string) bool {
	if !ValidTarget(value) || CheckTargetPattern(kind, pattern) != nil {
		return false
	}
	if d, ok := suffixDomain(pattern); ok {
		return matchSuffix(d, value)
	}
	if prefix, ok := strings.CutSuffix(pattern, "/*"); ok {
		return strings.HasPrefix(value, prefix+"/")
	}
	return pattern == value
}

// Secondary target patterns (D56).
//
// A secondary entry (a Jira project or a Confluence space inside a site)
// belongs to one primary target, its parent, named exactly: a valid target
// with no "/*". Its pattern is "*", which matches any secondary target of
// its kind in that parent and also a command that names none, or one exact
// segment (a project key, a space key), which matches only that value,
// exact in case. A value that is not a single valid segment (a personal
// space "~alex") matches no exact entry, only "*".

// AnySecondary is the pattern of an entry that allows any secondary target
// of its kind in its parent, and a command that names none.
const AnySecondary = "*"

// A secondary key may also hold ":", so a Teams
// channel can be named by its id (19:abc@thread.tacv2). A secondary key is
// only ever compared whole and exactly, so ":" has no meaning in it; primary
// targets and their prefix patterns keep the segment rule above.
var secondaryKeyRe = regexp.MustCompile(`^[A-Za-z0-9_.@+:-]+$`)

// validSecondaryKey reports whether v is one secondary key: not "." or
// "..", not starting with a dash, no slash.
func validSecondaryKey(v string) bool {
	return secondaryKeyRe.MatchString(v) && v != "." && v != ".." && !strings.HasPrefix(v, "-")
}

// CheckSecondaryPattern reports whether p is a valid secondary pattern.
func CheckSecondaryPattern(p string) error {
	if p == AnySecondary {
		return nil
	}
	if !validSecondaryKey(p) {
		return errors.New(`must be "*" or one key: letters, digits, "_", ".", "-", "@", "+" and ":", not starting with a dash`)
	}
	return nil
}

// CheckParentTarget reports whether v can be the parent of a secondary
// entry: one exact primary target.
func CheckParentTarget(v string) error {
	if !ValidTarget(v) {
		return errors.New("must be one exact target: path segments separated by single slashes, with no pattern")
	}
	return nil
}

// MatchSecondary reports whether a secondary pattern covers a secondary
// value; value is "" when the request names none.
func MatchSecondary(pattern, value string) bool {
	if pattern == AnySecondary {
		return true
	}
	if CheckSecondaryPattern(pattern) != nil || value == "" || !validSecondaryKey(value) {
		return false
	}
	return pattern == value
}

// SecondaryPatternCovers reports whether every secondary target inner
// matches (a command naming none included, for "*") is matched by outer.
func SecondaryPatternCovers(outer, inner string) bool {
	if CheckSecondaryPattern(outer) != nil || CheckSecondaryPattern(inner) != nil {
		return false
	}
	return outer == AnySecondary || outer == inner
}
