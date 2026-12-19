package grammar

import (
	"slices"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/pack"
)

// TestMRRefFormat: mr-ref takes a merge request's iid or a branch name and
// nothing glab v1.115.0 reads as a merge request URL (with or without a
// scheme), a host, OWNER:branch, or a number other than an iid.
func TestMRRefFormat(t *testing.T) {
	if !slices.Contains(pack.Formats, "mr-ref") || !HasFormat("mr-ref") {
		t.Fatal("mr-ref is not a known format")
	}
	for _, c := range []struct {
		v  string
		ok bool
	}{
		{"42", true},
		{"!42", true},
		{"1", true},
		{"9999999999", true},
		{"feature/x", true},
		{"release/1.2", true},
		{"release-1.2", true},
		{"v1.2.3", true},
		{"main", true},
		{"fix_42+a", true},
		{"12a", true}, // not a number to glab (Atoi fails): a branch

		{"https://gitlab.example.test/o/p/-/merge_requests/1", false},
		{"http://gitlab.example.test/o/p/merge_requests/1", false},
		{"HTTPS://gitlab.example.test/o/p/-/merge_requests/1", false},
		{"ftp://gitlab.example.test/o/p", false},
		{"//other.example.test/a/b/-/merge_requests/1", false},
		{"/o/p/-/merge_requests/1", false},
		{"/main", false},
		{"gitlab.example.test/o/p/-/merge_requests/1", false},
		{"gitlab.example.test/o/p/merge_requests/1", false},
		{"other.example.test/main", false},
		{"gitlab.example.test:8443/o/p/-/merge_requests/1", false},
		{"o:branch", false},
		{":branch", false},
		{"user@feature", false},
		{"@feature", false},
		{"feature x", false},
		{"feature\tx", false},
		{"feature" + string(rune(0x00A0)) + "x", false}, // no-break space
		{"feature" + string(rune(0x3000)) + "x", false}, // ideographic space
		{"!0", false},
		{"0", false},
		{"00", false},
		{"042", false},
		{"!042", false},
		{"12345678901", false},
		{"!12345678901", false},
		{"+5", false},
		{"-5", false},
		{"!+5", false},
		{"!-5", false},
		{"!", false},
		{"!!5", false},
		{"!feature", false},
		{"feature" + string(rune(0x200B)) + "/x", false}, // zero-width space
		{"feature/../x", false},
		{"feature//x", false},
		{"feature/", false},
		{".feature", false},
		{"feature.lock", false},
		{"a\\b", false},
		{"a?b", false},
		{"a#b", false},
		{"a%2Fb", false},
		{"", false},
		{strings.Repeat("a", 256), false},
	} {
		if got := CheckFormat("mr-ref", c.v); got != c.ok {
			t.Errorf("mr-ref %q: %v, want %v", c.v, got, c.ok)
		}
	}
}
