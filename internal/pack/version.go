package pack

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// parseVersion reads MAJOR.MINOR.PATCH, ignoring anything after the patch
// number that is not a digit (a pre-release or build suffix). A version of
// two parts, MAJOR.MINOR in digits only, reads as MAJOR.MINOR.0 (SQL packs:
// psql reports 17.12); with nothing after the minor number, so 17.12rc1 or
// 17 is still not a version.
func parseVersion(v string) ([3]int, error) {
	var out [3]int
	parts := strings.SplitN(strings.TrimPrefix(v, "v"), ".", 3)
	if len(parts) == 2 && twoPartRe.MatchString(strings.TrimPrefix(v, "v")) {
		parts = append(parts, "0")
	}
	if len(parts) != 3 {
		return out, fmt.Errorf("%q is not a version such as 1.2.3", v)
	}
	for i, p := range parts {
		end := 0
		for end < len(p) && p[end] >= '0' && p[end] <= '9' {
			end++
		}
		if end == 0 || (i < 2 && end != len(p)) {
			return out, fmt.Errorf("%q is not a version such as 1.2.3", v)
		}
		n, err := strconv.Atoi(p[:end])
		if err != nil {
			return out, fmt.Errorf("%q is not a version such as 1.2.3", v)
		}
		out[i] = n
	}
	return out, nil
}

// twoPartRe is a two-part version, MAJOR.MINOR in digits only.
var twoPartRe = regexp.MustCompile(`^\d{1,9}\.\d{1,9}$`)

func compareVersions(a, b [3]int) int {
	for i := 0; i < 3; i++ {
		switch {
		case a[i] < b[i]:
			return -1
		case a[i] > b[i]:
			return 1
		}
	}
	return 0
}

// CompareVersions compares two versions such as 1.2.3 by MAJOR.MINOR.PATCH
// (a suffix after the patch number is ignored): -1, 0 or 1. A version that
// cannot be read is an error.
func CompareVersions(a, b string) (int, error) {
	va, err := parseVersion(a)
	if err != nil {
		return 0, err
	}
	vb, err := parseVersion(b)
	if err != nil {
		return 0, err
	}
	return compareVersions(va, vb), nil
}

// VersionInRange reports whether version satisfies every comparator of a
// range such as ">=1.115.0 <2.0.0". A bare version means equal.
func VersionInRange(version, rng string) (bool, error) {
	v, err := parseVersion(version)
	if err != nil {
		return false, err
	}
	for _, c := range strings.Fields(rng) {
		op := ""
		for _, candidate := range []string{">=", "<=", ">", "<", "="} {
			if strings.HasPrefix(c, candidate) {
				op = candidate
				break
			}
		}
		bound, err := parseVersion(strings.TrimPrefix(c, op))
		if err != nil {
			return false, err
		}
		cmp := compareVersions(v, bound)
		ok := false
		switch op {
		case ">=":
			ok = cmp >= 0
		case "<=":
			ok = cmp <= 0
		case ">":
			ok = cmp > 0
		case "<":
			ok = cmp < 0
		default:
			ok = cmp == 0
		}
		if !ok {
			return false, nil
		}
	}
	return true, nil
}

// GrammarFor returns the grammar whose range covers version and true. When
// none covers it (or the version is unknown) it returns the pack's grammar
// and false, so the caller can mark the execution as an unverified version.
// A pack still needs exactly one grammar for now.
func (p *Pack) GrammarFor(version string) (*GrammarRef, bool, error) {
	if _, err := p.Grammar(); err != nil {
		return nil, false, err
	}
	for i := range p.Grammars {
		ref := &p.Grammars[i]
		if ok, err := VersionInRange(version, ref.Versions); err == nil && ok {
			return ref, true, nil
		}
	}
	return &p.Grammars[0], false, nil
}

// comparatorRe is one comparator of a range written into a rule: an optional
// operator, MAJOR.MINOR.PATCH in digits, and an optional pre-release or
// build suffix starting with - or +.
var comparatorRe = regexp.MustCompile(`^(?:>=|<=|>|<|=)?\d+\.\d+\.\d+(?:[-+][0-9A-Za-z.-]+)?$`)

// CheckVersionRange reports whether a range such as ">=1.115.0 <2.0.0" is
// strict enough to store in a rule: comparators separated by spaces, each
// matching comparatorRe. It is stricter than VersionInRange, whose lenient
// parse (kept for reading backend versions) stops at the first failing
// comparator and lets the patch number carry trailing characters, so
// ">=1.0.0,<2.0.0" would silently lose its upper bound. Grammar files are
// held to the same digits-only shape by validate.go's rangeRe.
func CheckVersionRange(rng string) error {
	fields := strings.Fields(rng)
	if len(fields) == 0 {
		return fmt.Errorf("%q has no comparators", rng)
	}
	for _, c := range fields {
		if !comparatorRe.MatchString(c) {
			return fmt.Errorf("%q is not a comparator such as >=1.2.0 or <2.0.0-rc.1", c)
		}
		v := strings.TrimLeft(c, "<>=")
		if _, err := parseVersion(v); err != nil {
			return err
		}
	}
	return nil
}
