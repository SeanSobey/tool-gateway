package policy

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/pack"
)

// TestArgumentValuesCannotBecomeFlags is review's blocker: a
// value for a positional argument is checked as a positional (it may not
// start with a dash) when the rule is written, and again when the backend
// arguments are rebuilt.
func TestArgumentValuesCannotBecomeFlags(t *testing.T) {
	view := &pack.Command{Path: "mr view", Operation: "read",
		Arguments: []*pack.Argument{{Name: "id_or_branch", Spec: pack.Spec{Type: pack.TypeString}}},
		AllFlags: []*pack.Flag{{Long: "--web", Spec: pack.Spec{Type: pack.TypeBool}, Forbidden: "Opens a browser."},
			{Long: "--repo", Spec: pack.Spec{Type: pack.TypeString, Target: "repository"}}}}
	pk := &pack.Pack{ID: "glab", Grammars: []pack.GrammarRef{{Grammar: &pack.Grammar{Commands: []*pack.Command{view}}}}}
	for _, v := range []string{"--web", "-w", "--repo=other/project", "-1", "-"} {
		q, _ := json.Marshal(v)
		for _, form := range []string{`{"fixed":%s}`, `{"values":[%s]}`, `{"values":["12"],"absent":{"fill":%s}}`} {
			raw := json.RawMessage(`{"arguments":{"id_or_branch":` + strings.Replace(form, "%s", string(q), 1) + `}}`)
			if out, err := ValidateConstraints(raw, pk, "mr view"); err == nil {
				t.Errorf("%s accepted: %s", raw, out)
			}
		}
	}
	// A stored value that skipped the write-time check (an edited
	// database) is refused when the arguments are rebuilt.
	bad := "--web"
	rc := RuleConstraints{RuleID: "r", C: &Constraints{Arguments: map[string]*Constraint{"id_or_branch": {Fixed: &bad}}}}
	req := &grammar.Request{Command: "mr view", Values: map[string][]string{"--repo": {"group/project"}}, Arguments: map[string]string{}}
	if d := ApplyConstraints(view, req, []RuleConstraints{rc}); d == nil {
		t.Errorf("a stored fixed --web was rebuilt into %q", req.BackendArgs)
	}
}
