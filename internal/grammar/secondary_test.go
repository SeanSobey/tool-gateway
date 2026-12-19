package grammar_test

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/packfixture"
)

// Secondary targets (decision D56): a Jira project or a Confluence
// space inside the site, named only by a typed flag or argument.

func nestGrammar(t *testing.T) *pack.Grammar {
	t.Helper()
	dir, err := packfixture.WriteNested(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := pack.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	g, err := p.Grammar()
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// TestSecondaryTargetResolution checks how the nest pack's commands name
// their project or space: an issue key names its project, a --project flag
// names one, the two must agree, an issue number names none (and then the
// request names none even with --project, because the backend would act on
// that issue too), and a required space must be given.
func TestSecondaryTargetResolution(t *testing.T) {
	g := nestGrammar(t)
	site := []string{"--site", "jira.example.test"}
	cases := []struct {
		name   string
		args   []string
		reason string
		kind   string
		value  string // "" names none
	}{
		{"an issue key names its project", []string{"issue", "get", "ABC-1"}, "", "project", "ABC"},
		{"the flag and the key agree", []string{"issue", "get", "ABC-1", "--project", "ABC"}, "", "project", "ABC"},
		{"the flag and the key disagree", []string{"issue", "get", "ABC-1", "--project", "XYZ"}, grammar.UnexpectedArgument, "", ""},
		{"the flag and the key differ in case", []string{"issue", "get", "ABC-1", "--project", "abc"}, grammar.BadFormat, "", ""},
		{"an issue number names no project", []string{"issue", "get", "10042"}, "", "project", ""},
		{"an issue number with a project flag names none", []string{"issue", "get", "10042", "--project", "ABC"}, "", "project", ""},
		{"a query names no project", []string{"issue", "query", "project = ABC"}, "", "project", ""},
		{"a space flag names the space", []string{"page", "list", "--space", "ENG"}, "", "space", "ENG"},
		{"a required space left out", []string{"page", "list"}, grammar.TargetMissing, "", ""},
		{"a project flag that is not a key", []string{"issue", "get", "ABC-1", "--project", "ABC/../X"}, grammar.BadFormat, "", ""},
		{"a project flag given twice", []string{"issue", "get", "ABC-1", "--project", "ABC", "--project", "ABC"}, grammar.RepeatedFlag, "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := grammar.Parse(g, append(append([]string{}, tc.args...), site...), nil)
			if tc.reason != "" {
				var r *grammar.Refusal
				if !errors.As(err, &r) || r.Reason != tc.reason {
					t.Fatalf("want %s, got %+v %v", tc.reason, req, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if req.Target == nil || req.Target.Kind != "site" || req.Target.Value != "jira.example.test" {
				t.Errorf("primary target %+v", req.Target)
			}
			if req.SecondaryKind != tc.kind {
				t.Errorf("secondary kind %q, want %q", req.SecondaryKind, tc.kind)
			}
			switch {
			case tc.value == "" && req.Secondary != nil:
				t.Errorf("names %+v, want none", req.Secondary)
			case tc.value != "" && (req.Secondary == nil || req.Secondary.Value != tc.value || req.Secondary.Kind != tc.kind):
				t.Errorf("names %+v, want %s %s", req.Secondary, tc.kind, tc.value)
			}
			// Worked out again from the canonical values, the targets are
			// the same.
			p, s, err := grammar.Targets(g.FindCommand(req.Command), req.Values, req.Arguments)
			if err != nil || p == nil || p.Value != req.Target.Value || (s == nil) != (req.Secondary == nil) || (s != nil && s.Value != req.Secondary.Value) {
				t.Errorf("Targets: %+v %+v %v", p, s, err)
			}
		})
	}
}

// TestTargetsSeesAChangedValue checks that Targets notices a value that
// was set after the parse (as a stored constraint could), so the executor
// can refuse to run a target that was not checked.
func TestTargetsSeesAChangedValue(t *testing.T) {
	g := nestGrammar(t)
	req, err := grammar.Parse(g, []string{"page", "list", "--space", "ENG", "-s", "jira.example.test"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	cmd := g.FindCommand("page list")
	req.Values["--space"] = []string{"OPS"}
	if _, s, err := grammar.Targets(cmd, req.Values, req.Arguments); err != nil || s == nil || s.Value != "OPS" {
		t.Fatalf("a changed space: %+v %v", s, err)
	}
	delete(req.Values, "--space")
	if _, _, err := grammar.Targets(cmd, req.Values, req.Arguments); err == nil {
		t.Fatal("a required space removed: no error")
	}
	get := g.FindCommand("issue get")
	if _, _, err := grammar.Targets(get, map[string][]string{"--site": {"jira.example.test"}, "--project": {"XYZ"}}, map[string]string{"id": "ABC-1"}); err == nil {
		t.Fatal("a filled project that disagrees with the key: no error")
	}
}

// TestSecondaryValue checks what a source's value names.
func TestSecondaryValue(t *testing.T) {
	issue := &pack.Spec{Type: pack.TypeString, Format: "jira-issue"}
	space := &pack.Spec{Type: pack.TypeString, Format: "confluence-space"}
	for _, c := range []struct {
		spec  *pack.Spec
		in    string
		want  string
		names bool
	}{
		{issue, "ABC-123", "ABC", true},
		{issue, "A1_B-7", "A1_B", true},
		{issue, "123", "", false},
		{issue, "abc-1", "", false},
		{space, "ENG", "ENG", true},
		{space, "~alex", "~alex", true},
	} {
		got, ok := grammar.SecondaryValue(c.spec, c.in)
		if got != c.want || ok != c.names {
			t.Errorf("%s %q: %q %v", c.spec.Format, c.in, got, ok)
		}
	}
}

// TestSingleTargetPacksHaveNoSecondary checks that glab and sf requests
// carry no secondary target: their packs declare no nested kinds.
func TestSingleTargetPacksHaveNoSecondary(t *testing.T) {
	for id, args := range map[string][]string{
		"glab": {"mr", "list", "--repo", "group/project"},
		"sf":   {"sobject", "list", "-o", "dev.user@example.test"},
	} {
		p, err := pack.Load(filepath.Join("..", "..", "packs", id))
		if err != nil {
			t.Fatal(err)
		}
		g, err := p.Grammar()
		if err != nil {
			t.Fatal(err)
		}
		for _, cmd := range g.Commands {
			if cmd.Target.Secondary != nil {
				t.Errorf("%s %s declares a secondary target", id, cmd.Path)
			}
		}
		req, err := grammar.Parse(g, args, nil)
		if err != nil || req.SecondaryKind != "" || req.Secondary != nil || req.Target == nil {
			t.Errorf("%s: %+v %v", id, req, err)
		}
	}
}
