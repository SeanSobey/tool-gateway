package policy

import (
	"fmt"
	"strings"
	"testing"
)

// TestBadTextFormatChars (D151): BadText refuses every invisible format
// character (Unicode category Cf) as it refuses bidirectional controls,
// naming the code point and never the text; bidirectional controls keep
// their own message; printable text, accents and right-to-left letters
// included, passes. A bundle holding one, in a value or a comment, is
// refused.
func TestBadTextFormatChars(t *testing.T) {
	const secret = "hiddenword"
	for _, r := range []rune{
		0x00AD,  // soft hyphen
		0x180E,  // Mongolian vowel separator
		0x200B,  // zero-width space
		0x200C,  // zero-width non-joiner
		0x200D,  // zero-width joiner
		0x2060,  // word joiner
		0x2064,  // invisible plus
		0xFEFF,  // byte order mark, also at the start
		0xE0001, // language tag
		0xE0041, // tag latin capital A
		0xE007F, // cancel tag
	} {
		for _, s := range []string{secret + string(r), string(r) + secret, "a" + string(r) + "b"} {
			why := BadText(s)
			want := fmt.Sprintf("U+%04X (Unicode category Cf)", r)
			if !strings.Contains(why, want) || strings.Contains(why, secret) || strings.ContainsRune(why, r) {
				t.Errorf("U+%04X in %q: %q", r, s, why)
			}
		}
	}
	for _, r := range []rune{0x061C, 0x200E, 0x200F, 0x202A, 0x202E, 0x2066, 0x2069} {
		if why := BadText("a" + string(r)); !strings.Contains(why, fmt.Sprintf("bidirectional formatting character U+%04X", r)) {
			t.Errorf("bidi U+%04X: %q", r, why)
		}
	}
	for _, ok := range []string{"plain text", "caf" + string(rune(0xE9)), string([]rune{0x5E9, 0x5DC, 0x5D5, 0x5DD}), "a" + string(rune(0xA0)) + "b", "check " + string(rune(0x2713))} {
		if why := BadText(ok); why != "" {
			t.Errorf("%q refused: %s", ok, why)
		}
	}

	// In a bundle: a value and a comment.
	zwsp, bom := string(rune(0x200B)), string(rune(0xFEFF))
	for _, text := range []string{
		strings.Replace(goldenBundleText, "note: narrow mr reads to dev", "note: narrow mr"+zwsp+" reads to dev", 1),
		"# team" + zwsp + "\n" + goldenBundleText,
		bom + bom + goldenBundleText,
		"\n" + bom + goldenBundleText,
		strings.Replace(goldenBundleText, "name: platform-team", "name: platform"+bom+"-team", 1),
		strings.Replace(goldenBundleText, "\nrules:", "\n# a comment"+bom+"\nrules:", 1),
	} {
		if _, err := ParseBundle([]byte(text)); err == nil || !strings.Contains(err.Error(), "(Unicode category Cf)") {
			t.Errorf("a bundle with a format character: %v", err)
		}
	}
}

// TestBundleByteOrderMark (D151): one byte order mark at the very start of a
// bundle or a personal file is an encoding mark: it parses to the same
// bundle, and its hash stays over the raw bytes as before D151 (so it is
// not the hash of the text without the mark).
func TestBundleByteOrderMark(t *testing.T) {
	bom := string(rune(0xFEFF))
	plain, err := ParseBundle([]byte(goldenBundleText))
	if err != nil {
		t.Fatal(err)
	}
	marked, err := ParseBundle([]byte(bom + goldenBundleText))
	if err != nil {
		t.Fatalf("a leading byte order mark: %v", err)
	}
	a, _ := MarshalBundle(plain)
	b, _ := MarshalBundle(marked)
	if string(a) != string(b) {
		t.Errorf("the marked file parsed to another bundle:\n%s", b)
	}
	if _, err := ParseLocalBundle([]byte(bom+goldenBundleText), plain); err != nil {
		t.Errorf("a personal file with a leading byte order mark: %v", err)
	}
	if h := BundleHash([]byte(bom + goldenBundleText)); h == BundleHash([]byte(goldenBundleText)) || !strings.HasPrefix(h, "sha256:") {
		t.Errorf("the hash of the marked file is %s", h)
	}
}
