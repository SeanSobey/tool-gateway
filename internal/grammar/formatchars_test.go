package grammar_test

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"unicode"

	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/pack"
)

// formatChars lists every invisible format character (Unicode category Cf),
// from Go's tables, so the test follows the Unicode version Go ships.
func formatChars() []rune {
	var out []rune
	for _, r16 := range unicode.Cf.R16 {
		for r := rune(r16.Lo); r <= rune(r16.Hi); r += rune(r16.Stride) {
			out = append(out, r)
		}
	}
	for _, r32 := range unicode.Cf.R32 {
		for r := rune(r32.Lo); r <= rune(r32.Hi); r += rune(r32.Stride) {
			out = append(out, r)
		}
	}
	return out
}

// TestFormatCharactersRefused (D151, threat A2): every invisible format
// character (category Cf: zero-width space and joiners, word joiner, byte
// order mark, soft hyphen, the tag characters U+E0001 to U+E007F, and the
// bidirectional controls of D95) is refused as bad_format in every value
// the parser reads: a flag's value, separate and joined; a positional; a
// hint; a value a backend template percent-encodes (D138); a single-dash
// grammar's value (D125); and a content value (D149), which accepts only a
// line feed and a tab among the other characters a person cannot see. The
// message names the code point and never quotes the value.
func TestFormatCharactersRefused(t *testing.T) {
	glabPack, err := pack.Load(filepath.Join("..", "..", "packs", "glab"))
	if err != nil {
		t.Fatal(err)
	}
	glab, err := glabPack.Grammar()
	if err != nil {
		t.Fatal(err)
	}
	_, dash := loadDash(t)
	_, wr := loadWrites(t)

	chars := formatChars()
	for _, want := range []rune{0x00AD, 0x200B, 0x200C, 0x200D, 0x2060, 0xFEFF, 0xE0001, 0xE0041, 0xE007F, 0x202E} {
		found := false
		for _, r := range chars {
			found = found || r == want
		}
		if !found {
			t.Fatalf("U+%04X is not among the Cf characters", want)
		}
	}
	if len(chars) < 150 {
		t.Fatalf("only %d Cf characters", len(chars))
	}
	for _, c := range chars {
		v := "fix" + string(c) + "nil"
		code := fmt.Sprintf("U+%04X", c)
		check := func(g *pack.Grammar, args []string, hints map[string]string) {
			t.Helper()
			_, err := grammar.Parse(g, args, hints)
			var ref *grammar.Refusal
			switch {
			case !errors.As(err, &ref) || ref.Reason != grammar.BadFormat:
				t.Errorf("%s in %q %v: %v", code, args, hints, err)
			case !strings.Contains(ref.Message, code) || strings.Contains(ref.Message, v):
				t.Errorf("%s in %q: the message should name the code point, never the value: %s", code, args, ref.Message)
			}
		}
		check(glab, []string{"mr", "list", "--repo", "group/project", "--search", v}, nil)
		check(glab, []string{"mr", "list", "--repo", "group/project", "--search=" + v}, nil)
		check(glab, []string{"mr", "view", v, "--repo", "group/project"}, nil)
		check(glab, []string{"mr", "list"}, map[string]string{"git_remote": "group/pro" + string(c) + "ject"})
		check(glab, []string{"repo", "search-code", "--repo", "group/project", "--search", v}, nil)
		check(dash, []string{"node", "list", "-zone", "dc1", "-near", v}, nil)
		check(wr, createArgs("line one\n"+v), nil)
		check(wr, []string{"mr", "create", "-R", "group/project", "-t", "T", "-s", "a", "--description=" + v}, nil)
	}
	// Visible text of other scripts, and the content value's line feeds
	// and tabs, are still accepted.
	if _, err := grammar.Parse(wr, createArgs(hebrew+"\n\tcaf"+eAcute), nil); err != nil {
		t.Errorf("visible text: %v", err)
	}
}
