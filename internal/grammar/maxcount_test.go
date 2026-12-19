package grammar_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/grammar"
)

// TestMaxCount (D152): glab mr create takes at most 5 assignees, 5
// reviewers and 20 labels; one more, in any form, is refused
// (repeated_flag) with a message that names the flag and the cap, and
// never a value. Each cap counts its own flag only.
func TestMaxCount(t *testing.T) {
	_, g := loadPack(t, "glab")
	base := []string{"mr", "create", "-R", "group/project", "-t", "T", "-s", "a"}
	for _, c := range []struct {
		long, short string
		max         int
	}{{"--assignee", "-a", 5}, {"--reviewer", "", 5}, {"--label", "-l", 20}} {
		for _, form := range []string{"long", "short", "joined"} {
			if form == "short" && c.short == "" {
				continue
			}
			args := func(n int) []string {
				out := append([]string{}, base...)
				for i := 1; i <= n; i++ {
					v := fmt.Sprintf("secret%d", i)
					switch form {
					case "long":
						out = append(out, c.long, v)
					case "short":
						out = append(out, c.short, v)
					default:
						out = append(out, c.long+"="+v)
					}
				}
				return out
			}
			req, err := grammar.Parse(g, args(c.max), nil)
			if err != nil || len(req.Values[c.long]) != c.max {
				t.Errorf("%s %s at the cap: %v", c.long, form, err)
			}
			_, err = grammar.Parse(g, args(c.max+1), nil)
			var ref *grammar.Refusal
			want := fmt.Sprintf("%s may be given at most %d times", c.long, c.max)
			if !errors.As(err, &ref) || ref.Reason != grammar.RepeatedFlag || !strings.Contains(ref.Message, want) || strings.Contains(ref.Message, "secret") {
				t.Errorf("%s %s over the cap: %v", c.long, form, err)
			}
		}
	}
	// Five assignees and five reviewers together: each under its own cap.
	args := append([]string{}, base...)
	for i := 1; i <= 5; i++ {
		args = append(args, "-a", fmt.Sprintf("u%d", i), "--reviewer", fmt.Sprintf("u%d", i))
	}
	if _, err := grammar.Parse(g, args, nil); err != nil {
		t.Errorf("5 and 5: %v", err)
	}
}
