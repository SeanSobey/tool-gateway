// Package redact removes values that look like secrets from argument lists
// before they are written to the execution log.
//
// It is a safety net, not a guarantee: a secret in a shape it does not know
// passes through. Grammars should not accept secrets as arguments at all.
package redact

import (
	"encoding/json"
	"regexp"
	"strings"
)

// Mask replaces a redacted value.
const Mask = "[redacted]"

// A rule is a pattern and what a match is replaced with: Mask, or a
// template that keeps a key's name and masks only its value.
type rule struct {
	re   *regexp.Regexp
	repl string
}

// secretName is the part of a key's name that says its value is a secret, in
// key=value text and in a JSON object's key ("access_token", "apiKey").
const secretName = `[a-z0-9_-]*(?:token|password|passwd|pwd|secret|api[_-]?key|access[_-]?key|client[_-]?secret)`

// rules are applied in order. Shapes are anchored on a vendor's prefix and a
// length, so ordinary output is not masked wholesale: a secret with no prefix
// (a password, a Rundeck token) is masked only by
// its name (key=value, a JSON key, a flag in Args) or as the password part of
// a URL, or when it is 40 characters or longer.
var rules = []rule{
	// The gateway's own session and scope tokens and sign-in codes.
	{re: regexp.MustCompile(`tg_(sess|scope|code)_[0-9a-f]{16,}`)},
	// GitLab tokens (glpat-, gldt-, ...), with the dotted parts of a routable token.
	{re: regexp.MustCompile(`gl[a-z]{1,6}-[A-Za-z0-9_\-]{16,}(\.[A-Za-z0-9_\-]+)*`)},
	// Grafana service-account tokens (glsa_ and 32 characters, _ and 8 hex
	// digits) and Grafana Cloud tokens (glc_).
	{re: regexp.MustCompile(`gl(sa|c)_[A-Za-z0-9_+/=\-]{16,}`)},
	// Vendor API keys of a fixed shape: API- and 20 or more upper-case letters and digits.
	{re: regexp.MustCompile(`\bAPI-[A-Z0-9]{20,}\b`)},
	// Atlassian API tokens (twg's app token): ATATT and some 180 characters.
	{re: regexp.MustCompile(`ATATT[A-Za-z0-9_=\-]{20,}`)},
	// SFDX auth URLs, whole: client id, secret, refresh token and instance.
	{re: regexp.MustCompile(`force://[^\s"'<>]{8,}`)},
	// GitHub tokens, classic and fine-grained.
	{re: regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{20,}`)},
	{re: regexp.MustCompile(`github_pat_[A-Za-z0-9_]{20,}`)},
	// Slack tokens.
	{re: regexp.MustCompile(`xox[abprs]-[A-Za-z0-9-]{10,}`)},
	// AWS access key ids.
	{re: regexp.MustCompile(`AKIA[0-9A-Z]{16}`)},
	// JWTs.
	{re: regexp.MustCompile(`eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]+`)},
	// Authorisation headers.
	{re: regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]{8,}`)},
	// key=value, in a query string or an argument: the name is kept.
	{re: regexp.MustCompile(`(?i)\b(` + secretName + `)=[^&\s]+`), repl: "${1}=" + Mask},
	// "key": "value" in JSON text: the name is kept.
	{re: regexp.MustCompile(`(?i)("` + secretName + `")\s*:\s*"(?:\\.|[^"\\])*"`), repl: `${1}:"` + Mask + `"`},
	// Long unbroken strings: keys, hashes of secrets.
	{re: regexp.MustCompile(`[A-Za-z0-9+/_=-]{40,}`)},
	// user:password@ in a URL.
	{re: regexp.MustCompile(`://[^/@\s:]+:[^/@\s]+@`)},
}

// sensitiveFlag matches flag names whose value is a secret by name: anywhere
// in the name for the unambiguous words, and as a whole word of the name
// (between dashes or underscores) for short ones that are parts of ordinary
// words (--pass but not --bypass or --passthrough, --auth but not --author).
var sensitiveFlag = regexp.MustCompile(`(?i)(token|password|passwd|secret|api-?key|access-?key|private-?key|credential)|(^|[-_])(pass|pwd|passphrase|auth|authorization|cookie)([-_]|$)`)

// Value returns v with every secret-looking part replaced by Mask.
func Value(v string) string {
	for _, r := range rules {
		if r.repl == "" {
			v = r.re.ReplaceAllLiteralString(v, Mask)
		} else {
			v = r.re.ReplaceAllString(v, r.repl)
		}
	}
	return v
}

// sensitiveKey matches object keys whose value is a secret by name: the same
// words as sensitiveFlag, the short ones as a whole word of the key ("pwd",
// "basic_auth", but not "author").
var sensitiveKey = regexp.MustCompile(`(?i)(token|password|passwd|passphrase|secret|api[-_]?key|access[-_]?key|private[-_]?key|credential_value)|(^|[-_])(pass|pwd|auth|authorization|cookie)([-_]|$)`)

// JSON marshals v and masks secret-looking string values in the result, and
// every value under a key whose name suggests a secret. It is used for the
// before and after images in audit events. It returns nil for a nil v.
func JSON(v any) json.RawMessage {
	if v == nil {
		return nil
	}
	data, err := json.Marshal(v)
	if err != nil || string(data) == "null" {
		return nil
	}
	var tree any
	if err := json.Unmarshal(data, &tree); err != nil {
		return nil
	}
	out, err := json.Marshal(redactTree(tree))
	if err != nil {
		return nil
	}
	return out
}

func redactTree(v any) any {
	switch x := v.(type) {
	case string:
		return Value(x)
	case []any:
		for i := range x {
			x[i] = redactTree(x[i])
		}
		return x
	case map[string]any:
		for k, val := range x {
			if sensitiveKey.MatchString(k) {
				if val != nil {
					x[k] = Mask
				}
				continue
			}
			x[k] = redactTree(val)
		}
		return x
	}
	return v
}

// Args returns a copy of a rebuilt backend argument list with secret-looking
// values masked. A value given to a flag whose name suggests a secret is
// masked whatever it looks like. Every element that starts with a dash is a
// flag name (--name, or -name in a single-dash grammar, D125), with its
// value joined by = when the value itself starts with a dash: in a rebuilt
// list a separate value or a positional never starts with one.
func Args(args []string) []string {
	out := make([]string, len(args))
	maskNext := false
	for i, a := range args {
		switch {
		case maskNext && !strings.HasPrefix(a, "-"):
			// A rebuilt list writes a value that starts with a dash as
			// --flag=value, so a separate value never starts with one.
			out[i] = Mask
			maskNext = false
			continue
		case strings.HasPrefix(a, "-"):
			maskNext = false
			name, _, hasVal := strings.Cut(a, "=")
			if sensitiveFlag.MatchString(name) {
				if hasVal {
					out[i] = name + "=" + Mask
				} else {
					out[i] = a
					maskNext = true
				}
				continue
			}
		}
		out[i] = Value(a)
	}
	return out
}
