package grammar_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/packfixture"
	"github.com/SeanSobey/tool-gateway/internal/packtest"
)

// loadDash writes the dash test pack (flag_style single_dash, D125) into a
// temporary folder and loads it.
func loadDash(tb testing.TB) (*pack.Pack, *pack.Grammar) {
	tb.Helper()
	dir, err := packfixture.WriteDash(tb.TempDir(), nil)
	if err != nil {
		tb.Fatal(err)
	}
	p, err := pack.Load(dir)
	if err != nil {
		tb.Fatal(err)
	}
	g, err := p.Grammar()
	if err != nil {
		tb.Fatal(err)
	}
	return p, g
}

// TestSingleDashCases (D125, threat A2): every case of the dash test pack,
// accepted and hostile, gives the result its test file says.
func TestSingleDashCases(t *testing.T) {
	p, _ := loadDash(t)
	n := 0
	for _, rel := range p.Tests {
		s, err := packtest.Load(p, rel)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range packtest.Run(p, s) {
			n++
			if !r.OK {
				t.Errorf("%s: %s", r.Case, r.Problem)
			}
		}
	}
	if n < 40 {
		t.Errorf("only %d cases ran", n)
	}
}

// TestSingleDashHostile (D125, threat A2): forms built from code points that
// a test file should not hold raw. A unicode dash (en dash, em dash, minus
// sign, non-breaking hyphen, small and full-width hyphen-minus) is not a
// dash: a token starting with one is a positional, which a single-dash
// grammar never takes, and after an ASCII dash it is part of a name no flag
// has. As a flag's value it is a value, passed as typed. A refusal never
// quotes a value given after =.
func TestSingleDashHostile(t *testing.T) {
	_, g := loadDash(t)
	dashes := []rune{0x2010, 0x2011, 0x2012, 0x2013, 0x2014, 0x2212, 0xFE63, 0xFF0D}
	refuse := func(args []string, reason string) {
		t.Helper()
		_, err := grammar.Parse(g, args, nil)
		var ref *grammar.Refusal
		if !errors.As(err, &ref) || ref.Reason != reason {
			t.Errorf("%q: %v, want %s", args, err, reason)
		}
	}
	for _, d := range dashes {
		ds := string(d)
		refuse([]string{"node", "list", ds + "zone", "dc1"}, grammar.UnexpectedArgument)
		refuse([]string{"node", "list", ds + ds + "zone", "dc1"}, grammar.UnexpectedArgument)
		refuse([]string{"node", "list", "-" + ds + "zone", "dc1"}, grammar.UnknownFlag)
		refuse([]string{"node", "list", "-zone" + ds, "dc1"}, grammar.UnknownFlag)
		refuse([]string{"node", "list", "-zone", "dc1", ds + "stale"}, grammar.UnexpectedArgument)
		refuse([]string{"node", "list", "-zone", ds + "x"}, grammar.BadFormat)
		req, err := grammar.Parse(g, []string{"node", "list", "-zone", "dc1", "-near", ds + "x"}, nil)
		if err != nil {
			t.Errorf("%U as the start of a value: %v", d, err)
			continue
		}
		if want := []string{"node", "list", "-no-color", "-zone", "dc1", "-near", ds + "x"}; !slices.Equal(req.BackendArgs, want) {
			t.Errorf("%U as the start of a value: %q", d, req.BackendArgs)
		}
	}
	// Invisible and control characters in a name or a value.
	for _, r := range []rune{0x202E, 0x200B, 0x00AD, 0x0000, 0x001B} {
		rs := string(r)
		refuse([]string{"node", "list", "-zone" + rs, "dc1"}, grammar.UnknownFlag)
		refuse([]string{"node", "list", "-" + rs + "zone", "dc1"}, grammar.UnknownFlag)
	}
	refuse([]string{"node", "list", "-zone", "dc1", "-near", "a" + string(rune(0x202E)) + "b"}, grammar.BadFormat)
	refuse([]string{"node", "list", "-zone", "dc1", "-near=a" + string(rune(0x2067)) + "b"}, grammar.BadFormat)

	// The message names the flag, never a value given after =.
	for _, args := range [][]string{
		{"node", "list", "-zone", "dc1", "-tokenx=secret-value-1"},
		{"node", "list", "-zone", "dc1", "---token=secret-value-1"},
		{"zone", "list", "-token=secret-value-1"},
		{"zone", "list", "--token=secret-value-1"},
	} {
		_, err := grammar.Parse(g, args, nil)
		if err == nil || strings.Contains(err.Error(), "secret-value-1") {
			t.Errorf("%q: %v", args, err)
		}
	}

	// What a refusal lists: one-dash names, no short forms, nothing the
	// caller may not give.
	_, err := grammar.Parse(g, []string{"node", "list", "-zone", "dc1", "-x"}, nil)
	var ref *grammar.Refusal
	if !errors.As(err, &ref) || ref.Accepts == nil {
		t.Fatalf("an unknown flag: %v", err)
	}
	for _, f := range ref.Accepts.Flags {
		if !strings.HasPrefix(f, "-") || strings.HasPrefix(f, "--") || strings.Contains(f, ", ") || strings.Contains(f, "-token") || strings.Contains(f, "-no-color") {
			t.Errorf("accepts lists %q", f)
		}
	}
	if !slices.Contains(ref.Accepts.Flags, "-zone <string>") || !slices.Contains(ref.Accepts.Flags, "-node-meta <string> (repeatable)") {
		t.Errorf("accepts %q", ref.Accepts.Flags)
	}
}

// TestSingleDashRebuild (D125): Rebuild and FreeFormPositions read the
// one-dash names, and a value that starts with a dash is joined to its flag
// as -name=value, so the positions point at the element that holds it.
func TestSingleDashRebuild(t *testing.T) {
	_, g := loadDash(t)
	req, err := grammar.Parse(g, []string{"node", "list", "-zone", "dc1", "-filter", `Meta.rack == "a"`, "-near", "-x"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"node", "list", "-no-color", "-zone", "dc1", "-near=-x", "-filter", `Meta.rack == "a"`}
	if !slices.Equal(req.BackendArgs, want) {
		t.Fatalf("rebuilt %q, want %q", req.BackendArgs, want)
	}
	cmd := g.FindCommand("node list")
	again, err := grammar.Rebuild(cmd, req.Values, req.Arguments)
	if err != nil || !slices.Equal(again, want) {
		t.Errorf("Rebuild: %q, %v", again, err)
	}
	pos, err := grammar.FreeFormPositions(cmd, req)
	if err != nil || !slices.Equal(pos, []int{7}) {
		t.Errorf("free-form positions %v, %v", pos, err)
	}
	if _, err := grammar.Rebuild(cmd, map[string][]string{"--zone": {"dc1"}}, nil); err == nil {
		t.Error("Rebuild took a double-dash name in a single-dash grammar")
	}
}
