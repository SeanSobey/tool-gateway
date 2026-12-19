package policy

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Environments (decisions D81 to D83). An environment has an id that
// never changes and is never reused, and a label a platform administrator
// may change. Everything that refers to an environment holds its id; a
// person may type the id or the current label.
//
// An id is EnvironmentIDLength characters of [a-z0-9]: drawn from
// crypto/rand for a new environment, and derived from the old id
// (DerivedEnvironmentID) when a core gives its older environments short ids
// at start-up (D85, internal/core/rekey.go). No other form is an id.

// EnvironmentIDLength is the length of an environment id.
const EnvironmentIDLength = 10

// Caps of an environment's label, in characters, and description, in bytes.
const (
	MaxEnvironmentLabel       = 64
	MaxEnvironmentDescription = 200
)

// environmentIDRe is the form of an environment id.
var environmentIDRe = regexp.MustCompile(`^[a-z0-9]{10}$`)

// oldEnvironmentIDRe is the sortable id environments had before D85.
var oldEnvironmentIDRe = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)

// IsEnvironmentID reports whether s has the form of an environment id.
func IsEnvironmentID(s string) bool { return environmentIDRe.MatchString(s) }

// IsOldEnvironmentID reports whether s has the form environment ids had
// before D85, which a core replaces at start-up and no longer accepts.
func IsOldEnvironmentID(s string) bool { return oldEnvironmentIDRe.MatchString(s) }

// DerivedEnvironmentID is the short id an environment with an older id gets
// (D85): the first ten characters of the lower-case base-36 form of the
// SHA-256 of the old id. It is the same on every core, so cores that share
// an environment through a team's bundle still share it afterwards.
func DerivedEnvironmentID(old string) string {
	sum := sha256.Sum256([]byte(old))
	t := new(big.Int).SetBytes(sum[:]).Text(36)
	for len(t) < EnvironmentIDLength {
		t = "0" + t
	}
	return t[:EnvironmentIDLength]
}

// envIDAlphabet is the alphabet of new environment ids.
const envIDAlphabet = "abcdefghijklmnopqrstuvwxyz0123456789"

// NewEnvironmentID returns a new random environment id. The caller refuses
// it when it equals an id or a label that exists (newEnvironmentID in
// internal/admin draws again).
func NewEnvironmentID() (string, error) {
	out := make([]byte, 0, EnvironmentIDLength)
	var buf [32]byte
	for len(out) < EnvironmentIDLength {
		if _, err := rand.Read(buf[:]); err != nil {
			return "", err
		}
		for _, b := range buf {
			// 252 is the largest multiple of 36 below 256: rejecting the
			// bytes above it keeps every character equally likely.
			if b < 252 && len(out) < EnvironmentIDLength {
				out = append(out, envIDAlphabet[int(b)%len(envIDAlphabet)])
			}
		}
	}
	return string(out), nil
}

// badEnvironmentText says why s cannot be an environment's label or
// description, or "" when it can: BadText's characters (controls, line
// and paragraph separators, bidirectional formatting) and anything else
// that does not print.
func badEnvironmentText(s string) string {
	if why := BadText(s); why != "" {
		return why
	}
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return fmt.Sprintf("holds the character U+%04X, which does not print", r)
		}
	}
	return ""
}

// CheckEnvironmentLabel trims a label and checks it: 1 to 64 characters,
// each printable, with no control, line-separator or bidirectional
// character. It returns the trimmed label.
func CheckEnvironmentLabel(label string) (string, error) {
	l := strings.TrimSpace(label)
	switch {
	case l == "":
		return "", errors.New("a label is 1 to 64 characters")
	case utf8.RuneCountInString(l) > MaxEnvironmentLabel:
		return "", fmt.Errorf("a label is at most %d characters", MaxEnvironmentLabel)
	}
	if why := badEnvironmentText(l); why != "" {
		return "", fmt.Errorf("the label %s", why)
	}
	return l, nil
}

// CheckEnvironmentDescription trims a description and checks it: at most
// 200 bytes, the label's characters. It returns the trimmed description.
func CheckEnvironmentDescription(description string) (string, error) {
	d := strings.TrimSpace(description)
	if len(d) > MaxEnvironmentDescription {
		return "", fmt.Errorf("a description is at most %d bytes", MaxEnvironmentDescription)
	}
	if why := badEnvironmentText(d); why != "" {
		return "", fmt.Errorf("the description %s", why)
	}
	return d, nil
}

// SameEnvironmentLabel reports whether two labels are the same label:
// labels are unique among active environments, case-insensitively.
func SameEnvironmentLabel(a, b string) bool { return strings.EqualFold(a, b) }
