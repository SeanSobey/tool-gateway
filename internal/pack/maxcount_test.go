package pack_test

import (
	"strings"
	"testing"
)

// TestMaxCountRules (D152): max_count loads on a repeatable flag the caller
// gives, 2 to 100; it is refused on a flag that is not repeatable, on a
// forbidden one, and outside that range.
func TestMaxCountRules(t *testing.T) {
	const label = "{long: --label, short: -l, type: string, repeatable: true, format: gitlab-label}"
	const title = "{long: --title, short: -t, type: string, required: true, max_length: 255}"
	const push = "{long: --push, type: bool, forbidden: Pushes from the working folder.}"
	for _, c := range []struct {
		name, old, repl, want string
	}{
		{"a cap of 2", label, "{long: --label, short: -l, type: string, repeatable: true, max_count: 2, format: gitlab-label}", ""},
		{"a cap of 100", label, "{long: --label, short: -l, type: string, repeatable: true, max_count: 100, format: gitlab-label}", ""},
		{"a cap of 1", label, "{long: --label, short: -l, type: string, repeatable: true, max_count: 1, format: gitlab-label}", "must be 2 to 100"},
		{"a cap of 101", label, "{long: --label, short: -l, type: string, repeatable: true, max_count: 101, format: gitlab-label}", "must be 2 to 100"},
		{"a negative cap", label, "{long: --label, short: -l, type: string, repeatable: true, max_count: -1, format: gitlab-label}", "must be 2 to 100"},
		{"a flag that is not repeatable", title, "{long: --title, short: -t, type: string, required: true, max_length: 255, max_count: 3}", "this flag is not one"},
		{"a forbidden flag", push, "{long: --push, type: string, repeatable: true, max_count: 3, forbidden: Pushes from the working folder.}", "this flag is not one"},
	} {
		_, err := loadWritesWith(t, writesGrammar(t, [2]string{c.old, c.repl}))
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), "max_count") || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: %v", c.name, err)
		}
	}
}
