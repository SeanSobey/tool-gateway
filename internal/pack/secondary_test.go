package pack_test

import (
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/packfixture"
)

// TestNestedFixtureLoads checks that the nest pack (nested target kinds,
// D56) loads and records each command's secondary target.
func TestNestedFixtureLoads(t *testing.T) {
	dir, err := packfixture.WriteNested(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := pack.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if p.ParentKind("project") != "site" || p.ParentKind("site") != "" || p.ParentKind("nothing") != "" {
		t.Errorf("parent kinds: %+v", p.Targets)
	}
	g, _ := p.Grammar()
	if k := g.FindCommand("issue query").SecondaryKind(); k != "project" {
		t.Errorf("issue query acts in %q", k)
	}
}

// TestSecondaryValidationErrors checks that every way a pack could leave a
// project or space level unchecked, or take it from an unchecked value, is
// refused when the pack loads.
func TestSecondaryValidationErrors(t *testing.T) {
	tests := []struct {
		name     string
		file     string
		old, new string
		want     []string
	}{
		{"a parent that is not a kind", "pack.yaml",
			"    parent: site\n  - kind: space", "    parent: org\n  - kind: space",
			[]string{"targets[1].parent", `"org" is not a target kind`}},
		{"three levels", "pack.yaml",
			"  - kind: space\n    parent: site\n", "  - kind: space\n    parent: project\n",
			[]string{"targets[2].parent", "two levels at most"}},
		{"a kind that is its own parent", "pack.yaml",
			"  - kind: space\n    parent: site\n", "  - kind: space\n    parent: space\n",
			[]string{"targets[2].parent", "its own parent"}},
		{"a secondary kind with environments", "pack.yaml",
			"  - kind: space\n    parent: site\n", "  - kind: space\n    parent: site\n    has_environments: true\n",
			[]string{"targets[2].has_environments", "parent's environment"}},
		{"a command on a site that leaves the level out", "grammar.yaml",
			"      secondary:\n        kind: project\n        from: []\n", "",
			[]string{"commands[1].target.secondary", "secondary kinds"}},
		{"a secondary kind that is primary", "grammar.yaml",
			"      secondary:\n        kind: project\n        from: []\n", "      secondary:\n        kind: site\n        from: []\n",
			[]string{"commands[1].target.secondary.kind", "primary kind"}},
		{"a secondary kind the pack lacks", "grammar.yaml",
			"      secondary:\n        kind: project\n        from: []\n", "      secondary:\n        kind: board\n        from: []\n",
			[]string{"commands[1].target.secondary.kind", "not a target kind"}},
		{"a secondary target from a hint", "grammar.yaml",
			"        from: [flag:project, argument:id]", "        from: [flag:project, argument:id, hint:git_branch]",
			[]string{"commands[0].target.secondary.from[2]", "never taken from a hint"}},
		{"a secondary source with no format", "grammar.yaml",
			"      - { long: --project, type: string, format: jira-project, target: project }",
			"      - { long: --project, type: string, target: project }",
			[]string{"commands[0].target.secondary.from[0]", "needs a format"}},
		{"a secondary source filled from a hint", "grammar.yaml",
			"      - { long: --project, type: string, format: jira-project, target: project }",
			"      - { long: --project, type: string, format: jira-project, target: project, default_from: \"hint:git_branch\" }",
			[]string{"commands[0].target.secondary.from[0]", "never filled from a hint"}},
		{"a secondary source of another kind", "grammar.yaml",
			"      - { long: --project, type: string, format: jira-project, target: project }",
			"      - { long: --project, type: string, format: jira-project, target: space }",
			[]string{"commands[0].target.secondary.from[0]", "does not name a project"}},
		{"a project flag not listed as a source", "grammar.yaml",
			"        from: [flag:project, argument:id]", "        from: [argument:id]",
			[]string{"flag --project names a target (project)"}},
		{"a secondary kind as a primary source", "grammar.yaml",
			"      from: [flag:site]\n      secondary:\n        kind: project\n        from: [flag:project, argument:id]",
			"      from: [flag:site, flag:project]\n      secondary:\n        kind: project\n        from: [argument:id]",
			[]string{"commands[0].target.from", "a secondary kind"}},
		{"a required secondary target with no source", "grammar.yaml",
			"      secondary:\n        kind: project\n        from: []\n", "      secondary:\n        kind: project\n        required: true\n        from: []\n",
			[]string{"commands[1].target.secondary.from", "at least one source"}},
		{"a secondary target with no primary one", "grammar.yaml",
			"      required: true\n      from: [flag:site]\n      secondary:\n        kind: project\n        from: []\n",
			"      required: false\n      secondary:\n        kind: project\n        from: []\n",
			[]string{"commands[1].target.secondary", "no primary target"}},
		{"a secondary source listed twice", "grammar.yaml",
			"        from: [flag:project, argument:id]", "        from: [flag:project, argument:id, flag:project]",
			[]string{"commands[0].target.secondary.from[2]", "listed twice"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			content, ok := packfixture.Replace(packfixture.NestedFiles()[tc.file], tc.old, tc.new)
			if !ok {
				t.Fatalf("fixture %s does not contain %q", tc.file, tc.old)
			}
			dir, err := packfixture.WriteNested(t.TempDir(), map[string]string{tc.file: content})
			if err != nil {
				t.Fatal(err)
			}
			_, err = pack.Load(dir)
			if err == nil {
				t.Fatal("expected an error, got none")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error does not mention %q:\n%v", w, err)
				}
			}
		})
	}
}

// TestIssueKeyIsNotAPrimaryTarget checks that a jira-issue or
// jira-issue-key value cannot carry a primary target: an issue key names a
// project only.
func TestIssueKeyIsNotAPrimaryTarget(t *testing.T) {
	for _, format := range []string{"jira-issue", "jira-issue-key"} {
		content, ok := packfixture.Replace(packfixture.GrammarYAML,
			"      - { name: repository, type: string, format: project-path, target: repository }",
			"      - { name: repository, type: string, format: "+format+", target: repository }")
		if !ok {
			t.Fatal("fixture changed")
		}
		dir, err := packfixture.Write(t.TempDir(), map[string]string{"grammar.yaml": content})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pack.Load(dir); err == nil || !strings.Contains(err.Error(), "only as a secondary target") {
			t.Fatalf("%s: got %v", format, err)
		}
	}
}

// TestTargetKindFormat (D153): a secondary kind may declare the format of
// its whitelist keys (twg's page: confluence-id); the wr fixture's page
// does and loads. The loader refuses the field on a primary kind, an
// unknown format, a format that names a key of another format (an issue
// key), and a source of the kind whose values are of another format.
func TestTargetKindFormat(t *testing.T) {
	p, err := loadWritesWith(t, packfixture.WritesGrammarYAML)
	if err != nil {
		t.Fatal(err)
	}
	if k := p.TargetKind("page"); k == nil || k.Parent != "site" || k.Format != "confluence-id" {
		t.Fatalf("page: %+v", k)
	}
	if k := p.TargetKind("project"); k == nil || k.Format != "" {
		t.Errorf("project: %+v", k)
	}
	const page = "  - kind: page\n    parent: site\n    format: confluence-id\n"
	for _, c := range []struct {
		name, file, old, new, want string
	}{
		{"on a primary kind", "pack.yaml", "  - kind: site\n", "  - kind: site\n    format: atlassian-site\n", "targets[1].format: is only for a secondary kind"},
		{"an unknown format", "pack.yaml", page, "  - kind: page\n    parent: site\n    format: confluence-page\n", `targets[3].format: "confluence-page" is not a format`},
		{"an issue key", "pack.yaml", "  - kind: project\n    parent: site\n", "  - kind: project\n    parent: site\n    format: jira-issue-key\n", `targets[2].format: "jira-issue-key" names a jira-project`},
		{"a source of another format", "grammar.yaml",
			"      - {name: id, type: string, required: true, format: confluence-id, target: page}",
			"      - {name: id, type: string, required: true, format: jira-project, target: page}",
			"names a page of format jira-project, but the pack says a page is a confluence-id"},
	} {
		files := packfixture.WritesFiles()
		content, ok := packfixture.Replace(files[c.file], c.old, c.new)
		if !ok {
			t.Fatalf("%s: the fixture's %s has no %q", c.name, c.file, c.old)
		}
		dir, err := packfixture.WriteWrites(t.TempDir(), map[string]string{c.file: content})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pack.Load(dir); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v", c.name, err)
		}
	}
	// The format matches through ValueFormat: an issue key source names a
	// jira-project key, so a project kind declaring jira-project loads.
	content, ok := packfixture.Replace(packfixture.WritesPackYAML, "  - kind: project\n    parent: site\n", "  - kind: project\n    parent: site\n    format: jira-project\n")
	if !ok {
		t.Fatal("fixture changed")
	}
	dir, err := packfixture.WriteWrites(t.TempDir(), map[string]string{"pack.yaml": content})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pack.Load(dir); err != nil {
		t.Errorf("project as jira-project: %v", err)
	}
	if pack.ValueFormat("jira-issue") != "jira-project" || pack.ValueFormat("jira-issue-key") != "jira-project" || pack.ValueFormat("confluence-id") != "confluence-id" {
		t.Error("ValueFormat")
	}
}

// TestShippedTwgPageKind (D153): the shipped twg pack declares page, a
// secondary kind of the site whose keys are confluence-id; no command of
// its grammar names one yet.
func TestShippedTwgPageKind(t *testing.T) {
	p, err := pack.Load("../../packs/twg")
	if err != nil {
		t.Fatal(err)
	}
	k := p.TargetKind("page")
	if k == nil || k.Parent != "site" || k.Format != "confluence-id" || k.HasEnvironments {
		t.Fatalf("page: %+v", k)
	}
	g, err := p.Grammar()
	if err != nil {
		t.Fatal(err)
	}
	for _, cmd := range g.Commands {
		if cmd.SecondaryKind() == "page" || cmd.Operation != "read" {
			t.Errorf("%s: acts in %q, operation %s (no twg write is secondary)", cmd.Path, cmd.SecondaryKind(), cmd.Operation)
		}
	}
}
