// Package token makes and hashes the gateway's bearer tokens for sessions
// and scopes.
//
// A token is a kind prefix and 32 random bytes in hex: "tg_sess_<64 hex>"
// for a session, "tg_scope_<64 hex>" for a scope. The prefix lets the
// client and the redaction patterns recognise a token, and says which table
// holds its hash. Only the hash is ever stored: the hex SHA-256 of the whole
// token. A token is shown once, when it is issued.
package token

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"regexp"
	"strings"
)

// Kinds of token.
const (
	KindSession = "session"
	KindScope   = "scope"
)

// Prefixes of each kind.
const (
	PrefixSession = "tg_sess_"
	PrefixScope   = "tg_scope_"
)

var shapeRe = regexp.MustCompile(`^tg_(sess|scope)_[0-9a-f]{64}$`)

// New returns a new token of a kind and its hash.
func New(kind string) (tok, hash string) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("token: no randomness: " + err.Error())
	}
	prefix := PrefixSession
	if kind == KindScope {
		prefix = PrefixScope
	}
	tok = prefix + hex.EncodeToString(b)
	return tok, Hash(tok)
}

// Hash is the hex SHA-256 of a token, the only form that is stored.
func Hash(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}

// Kind returns the kind of a well-formed token, or "" for anything else.
func Kind(tok string) string {
	if !shapeRe.MatchString(tok) {
		return ""
	}
	if strings.HasPrefix(tok, PrefixScope) {
		return KindScope
	}
	return KindSession
}

// Equal compares two hashes in constant time.
func Equal(a, b string) bool {
	return len(a) == len(b) && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// Sign-in codes. `tg ui` gets one from the core and puts it in the
// address it opens; the admin UI exchanges it once for a session token. A
// code is "tg_code_" and 32 random bytes in hex. The core keeps only its
// hash, in memory, for at most a minute.

// PrefixCode is the prefix of a sign-in code.
const PrefixCode = "tg_code_"

var codeRe = regexp.MustCompile(`^tg_code_[0-9a-f]{64}$`)

// NewCode returns a new sign-in code and its hash.
func NewCode() (code, hash string) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("token: no randomness: " + err.Error())
	}
	code = PrefixCode + hex.EncodeToString(b)
	return code, Hash(code)
}

// IsCode reports whether s has the shape of a sign-in code.
func IsCode(s string) bool { return codeRe.MatchString(s) }
