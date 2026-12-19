package packtest_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/packfixture"
	"github.com/SeanSobey/tool-gateway/internal/packtest"
)

// TestPackCases runs every case of every pack in the repository's packs
// folder as its own subtest, so adding a case to a pack adds a test.
func TestPackCases(t *testing.T) {
	packs, err := pack.LoadDir(filepath.Join("..", "..", "packs"))
	if err != nil {
		t.Fatal(err)
	}
	if len(packs) == 0 {
		t.Fatal("no packs found")
	}
	for _, p := range packs {
		for _, rel := range p.Tests {
			s, err := packtest.Load(p, rel)
			if err != nil {
				t.Fatal(err)
			}
			g, err := p.Grammar()
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range s.Cases {
				t.Run(p.ID+"/"+c.Name, func(t *testing.T) {
					if problem := packtest.Check(g, c); problem != "" {
						t.Error(problem)
					}
				})
			}
		}
	}
}

func TestRunFixture(t *testing.T) {
	dir, err := packfixture.Write(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := pack.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := packtest.Load(p, "tests.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range packtest.Run(p, s) {
		if !r.OK {
			t.Errorf("%s: %s", r.Case, r.Problem)
		}
	}
}

func TestCheckReportsDifferences(t *testing.T) {
	dir, err := packfixture.Write(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := pack.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	g, _ := p.Grammar()
	tests := []struct {
		c    packtest.Case
		want string
	}{
		{packtest.Case{Args: []string{"item", "list", "-R", "a/b"}, Expect: "accept", BackendArgs: []string{"item", "list"}}, "backend_args"},
		{packtest.Case{Args: []string{"item", "list", "-R", "a/b"}, Expect: "accept", Command: "item view", BackendArgs: []string{"item", "list", "--repo", "a/b"}}, "command"},
		{packtest.Case{Args: []string{"item", "list", "-R", "a/b"}, Expect: "accept", Target: &packtest.TargetWant{Kind: "group", Value: "a/b"}, BackendArgs: []string{"item", "list", "--repo", "a/b"}}, "target"},
		{packtest.Case{Args: []string{"item", "list"}, Expect: "accept", BackendArgs: []string{"item", "list"}}, "expected accept"},
		{packtest.Case{Args: []string{"item", "list", "-R", "a/b"}, Expect: "refuse", Reason: "unknown_flag"}, "expected refusal"},
		{packtest.Case{Args: []string{"item", "list"}, Expect: "refuse", Reason: "unknown_flag"}, "got target_missing"},
	}
	for _, tc := range tests {
		if got := packtest.Check(g, tc.c); !strings.Contains(got, tc.want) {
			t.Errorf("want a problem mentioning %q, got %q", tc.want, got)
		}
	}
}

func TestLoadRejectsBadSuites(t *testing.T) {
	tests := []struct {
		name, old, new, want string
	}{
		{"unknown field", "    expect: refuse\n", "    expect: refuse\n    note: x\n", "cases[1].note"},
		{"unknown reason", "reason: target_missing", "reason: nope", "cases[1].reason"},
		{"accept without backend args", "    backend_args: [item, list, --repo, a/b]\n", "", "cases[0].backend_args"},
		{"wrong schema", "schema: tg-pack-tests/v0", "schema: tg-pack-tests/v1", "schema"},
		{"unknown grammar", "grammar: grammar.yaml", "grammar: other.yaml", "grammar"},
		{"unknown hint", "    args: [item, list]\n", "    args: [item, list]\n    hints: { cwd: x }\n", "cases[1].hints.cwd"},
		{"bad expect", "expect: refuse", "expect: maybe", "cases[1].expect"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			content, ok := packfixture.Replace(packfixture.TestsYAML, tc.old, tc.new)
			if !ok {
				t.Fatalf("fixture does not contain %q", tc.old)
			}
			dir, err := packfixture.Write(t.TempDir(), map[string]string{"tests.yaml": content})
			if err != nil {
				t.Fatal(err)
			}
			p, err := pack.Load(dir)
			if err != nil {
				t.Fatal(err)
			}
			_, err = packtest.Load(p, "tests.yaml")
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "tests.yaml") {
				t.Fatalf("want an error mentioning tests.yaml and %q, got %v", tc.want, err)
			}
		})
	}
}
