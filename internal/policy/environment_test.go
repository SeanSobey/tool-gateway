package policy

import (
	"regexp"
	"strings"
	"testing"
)

// Tests of environment ids, labels and descriptions (D81 to D83).

func TestNewEnvironmentID(t *testing.T) {
	form := regexp.MustCompile(`^[a-z0-9]{10}$`)
	seen := map[string]bool{}
	for i := 0; i < 2000; i++ {
		id, err := NewEnvironmentID()
		if err != nil {
			t.Fatal(err)
		}
		if !form.MatchString(id) || !IsEnvironmentID(id) {
			t.Fatalf("id %q is not ten characters of [a-z0-9]", id)
		}
		if seen[id] {
			t.Fatalf("id %q drawn twice", id)
		}
		seen[id] = true
	}
	if !IsEnvironmentID("e7k2q9m4xa") {
		t.Error("e7k2q9m4xa is an id")
	}
	// The sortable ids of before D85 are no longer ids.
	if IsEnvironmentID("01HZX0000000000000000000AB") || !IsOldEnvironmentID("01HZX0000000000000000000AB") || IsOldEnvironmentID("e7k2q9m4xa") {
		t.Error("an old-form id")
	}
	for _, id := range []string{"", "dev", "E7K2Q9M4XA", "e7k2q9m4x", "e7k2q9m4xab", "../e7k2q9m", "e7k2q9m4x*", "01HZX0000000000000000000ab", "01HZX000000000000000000IL0"} {
		if IsEnvironmentID(id) {
			t.Errorf("%q is not an id", id)
		}
	}
}

func TestCheckEnvironmentLabel(t *testing.T) {
	good := map[string]string{
		"dev":                      "dev",
		"  UAT  ":                  "UAT",
		"System integration test":  "System integration test",
		strings.Repeat("é", 64):    strings.Repeat("é", 64),
		"prod (eu-west)":           "prod (eu-west)",
		"Système d'intégration #2": "Système d'intégration #2",
	}
	for in, want := range good {
		got, err := CheckEnvironmentLabel(in)
		if err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	bad := map[string]string{
		"":                      "1 to 64",
		"   ":                   "1 to 64",
		strings.Repeat("a", 65): "at most 64",
		"de\tv":                 "control character",
		"de\nv":                 "control character",
		"de\x1bv":               "control character",
		"d\u202eev":             "bidirectional",
		"d\u2066ev":             "bidirectional",
		"d\u2028ev":             "line separator",
		"de\u200bv":             "invisible format character U+200B", // D151: Cf, named by BadText
		"de\u00a0v":             "does not print",
		"de\xffv":               "UTF-8",
	}
	for in, want := range bad {
		if _, err := CheckEnvironmentLabel(in); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", in, err, want)
		}
	}
	if d, err := CheckEnvironmentDescription(" User acceptance test "); err != nil || d != "User acceptance test" {
		t.Errorf("description: %q %v", d, err)
	}
	if d, err := CheckEnvironmentDescription(""); err != nil || d != "" {
		t.Errorf("empty description: %q %v", d, err)
	}
	for in, want := range map[string]string{strings.Repeat("a", 201): "at most 200 bytes", strings.Repeat("é", 101): "at most 200 bytes", "a\tb": "control character", "a\u202eb": "bidirectional"} {
		if _, err := CheckEnvironmentDescription(in); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("description %q: %v, want %q", in, err, want)
		}
	}
	if !SameEnvironmentLabel("UAT", "uat") || SameEnvironmentLabel("uat", "qa2") {
		t.Error("labels compare case aside")
	}
}

// TestDerivedEnvironmentID: the short id an old id gets (D85) is a short id,
// the same every time and on every core, and differs between old ids.
func TestDerivedEnvironmentID(t *testing.T) {
	seen := map[string]string{}
	for _, old := range []string{"01HZX0000000000000000000AB", "01HZX0000000000000000000AC", "01J0000000000000000000PR0D", "01M9642ZFP98MG3RBWHN967R71"} {
		id := DerivedEnvironmentID(old)
		if !IsEnvironmentID(id) || id != DerivedEnvironmentID(old) {
			t.Errorf("%s: %q", old, id)
		}
		if prev, ok := seen[id]; ok {
			t.Errorf("%s and %s both give %s", prev, old, id)
		}
		seen[id] = old
	}
	// Pinned: a change to the derivation would give a shared environment
	// another id on an upgraded core than on one upgraded before.
	if got := DerivedEnvironmentID("01HZX0000000000000000000AB"); got != pinnedDerived {
		t.Errorf("derivation changed: %q", got)
	}
}

// pinnedDerived is DerivedEnvironmentID("01HZX0000000000000000000AB").
const pinnedDerived = "48kv15fcxa"
