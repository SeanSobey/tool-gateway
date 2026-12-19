package grammar_test

// D156: more GitLab reads. mr diff, mr note list and mr approvers
// (dedicated glab commands, mr-ref arguments), release list and view, label
// list, ci list's --updated-after and --updated-before (format
// utc-timestamp), and seven backend templates (repo commits, commit,
// commit-diff, compare, commit-mrs; ci test-summary, test-report).

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/pack"
)

// TestUTCTimestampFormat: exactly YYYY-MM-DDTHH:MM:SSZ, a moment that
// exists, ASCII digits only.
func TestUTCTimestampFormat(t *testing.T) {
	if !slices.Contains(pack.Formats, "utc-timestamp") || !grammar.HasFormat("utc-timestamp") {
		t.Fatal("utc-timestamp is not a known format")
	}
	for _, c := range []struct {
		v  string
		ok bool
	}{
		{"2026-12-01T08:00:00Z", true},
		{"2019-03-15T08:00:00Z", true},
		{"2024-02-29T23:59:59Z", true}, // a leap day
		{"0001-01-01T00:00:00Z", true},
		{"9999-12-31T23:59:59Z", true},

		{"", false},
		{"2026-12-01", false},
		{"2026-12-01T08:00:00", false},
		{"2026-12-01T08:00Z", false},
		{"2026-12-01T08:00:00+00:00", false},
		{"2026-12-01T08:00:00-05:00", false},
		{"2026-12-01T08:00:00-0500", false},
		{"2026-12-01T08:00:00.5Z", false},
		{"2026-12-01T08:00:00.000Z", false},
		{"2026-12-01t08:00:00z", false},
		{"2026-12-01T08:00:00z", false},
		{"2026-12-01 08:00:00Z", false},
		{" 2026-12-01T08:00:00Z", false},
		{"2026-12-01T08:00:00Z ", false},
		{"2026-12-01T08:00:00Z\n", false},
		{"2026-12-01T08:00:00ZZ", false},
		{"+2026-12-01T08:00:00Z", false},
		{"12026-12-01T08:00:00Z", false},
		{"2026-1-01T08:00:00Z", false},
		{"2026-13-01T00:00:00Z", false},
		{"2026-00-01T00:00:00Z", false},
		{"2026-02-30T00:00:00Z", false},
		{"2025-02-29T00:00:00Z", false}, // not a leap year
		{"2026-12-00T00:00:00Z", false},
		{"2026-12-01T24:00:00Z", false},
		{"2026-12-01T23:60:00Z", false},
		{"2026-06-30T23:59:60Z", false}, // a leap second
		{"2026-12-01T08:00:00Z&all=true", false},
		{"2026-12-01T08:00:00Z" + string(rune(0x200B)), false},
		{"2026-12-01T08:00:00Z" + string(rune(0x202E)), false},
		{"2026" + string(rune(0x2011)) + "12-01T08:00:00Z", false}, // a non-breaking hyphen
		{"202" + string(rune(0x0666)) + "-12-01T08:00:00Z", false}, // an Arabic-Indic digit
		{"2026-12-01T08" + string(rune(0xFF1A)) + "00:00Z", false}, // a full-width colon
		{"2 weeks ago", false},
		{"now", false},
		{"1764576000", false},
		{"--token", false},
	} {
		if got := grammar.CheckFormat("utc-timestamp", c.v); got != c.ok {
			t.Errorf("utc-timestamp %q: %v, want %v", c.v, got, c.ok)
		}
	}
}

// mrRefHostile are values glab v1.115.0 would read as another project or
// host (a merge request URL, with or without a scheme, a host and a path,
// OWNER:branch), or as a number that is no iid, or that hide a character.
var mrRefHostile = []string{
	"https://gitlab.example.test/o/p/-/merge_requests/1",
	"http://other.example.test/o/p/merge_requests/1",
	"//other.example.test/a/b/-/merge_requests/1",
	"/o/p/-/merge_requests/1",
	"gitlab.example.test/o/p/-/merge_requests/1",
	"other.example.test:8443/a/b/-/merge_requests/1",
	"o:branch",
	"user@feature",
	"!0",
	"0",
	"042",
	"12345678901",
	"+5",
	"!feature",
	"feature x",
	"feature" + string(rune(0x200B)) + "/x",
	"feature" + string(rune(0x202E)) + "x",
}

// TestEveryMRArgumentIsMRRef: every glab merge request command that takes a
// merge request (mr view and D156's mr diff, mr note list and mr approvers)
// checks it as an mr-ref, typed or from the branch hint, which
// fills it when none is typed; and refuses every hostile value both ways
// (bad_format), while an iid and a branch pass.
func TestEveryMRArgumentIsMRRef(t *testing.T) {
	_, g := loadPack(t, "glab")
	var seen []string
	for _, cmd := range g.Commands {
		if !strings.HasPrefix(cmd.Path, "mr ") || len(cmd.Arguments) == 0 {
			continue
		}
		seen = append(seen, cmd.Path)
		for _, a := range cmd.Arguments {
			if a.Format != "mr-ref" || a.DefaultFrom != "hint:git_branch" || a.Name != "id_or_branch" {
				t.Errorf("%s: argument %s has format %q, default_from %q", cmd.Path, a.Name, a.Format, a.DefaultFrom)
			}
		}
		words := strings.Fields(cmd.Path)
		for _, ok := range []string{"42", "!42", "feature/x", "release/1.2"} {
			typed := append(append(append([]string(nil), words...), ok), "-R", "group/project")
			if _, err := grammar.Parse(g, typed, nil); err != nil {
				t.Errorf("%q: %v", typed, err)
			}
			hinted := append(append([]string(nil), words...), "-R", "group/project")
			req, err := grammar.Parse(g, hinted, map[string]string{"git_branch": ok})
			if err != nil || req.Arguments["id_or_branch"] != ok {
				t.Errorf("%q with branch hint %q: %v %v", hinted, ok, req, err)
			}
		}
		for _, v := range mrRefHostile {
			typed := append(append(append([]string(nil), words...), v), "-R", "group/project")
			hinted := append(append([]string(nil), words...), "-R", "group/project")
			for _, c := range []struct {
				args  []string
				hints map[string]string
			}{{typed, nil}, {hinted, map[string]string{"git_branch": v}}} {
				_, err := grammar.Parse(g, c.args, c.hints)
				var ref *grammar.Refusal
				if !errors.As(err, &ref) || ref.Reason != grammar.BadFormat {
					t.Errorf("%q hints %q: %v, want bad_format", c.args, c.hints, err)
				}
			}
		}
	}
	for _, want := range []string{"mr view", "mr diff", "mr note list", "mr approvers"} {
		if !slices.Contains(seen, want) {
			t.Errorf("%s: not checked (no argument?)", want)
		}
	}
}

// glabRepoAndCICommands are the subcommands and aliases of glab's repo and
// ci at v1.115.0 (internal/commands/project/repo.go and ci/ci.go, each
// subcommand's Use and Aliases), read from gitlab.com.
var glabRepoAndCICommands = []string{
	"repo archive", "repo clone", "repo contributors", "repo users", "repo list", "repo ls", "repo members",
	"repo create", "repo delete", "repo fork", "repo search", "repo find", "repo lookup", "repo transfer",
	"repo update", "repo view", "repo mirror", "repo prune", "repo publish", "repo remote",
	"ci trace", "ci view", "ci lint", "ci cancel", "ci delete", "ci list", "ci status", "ci stats", "ci retry",
	"ci run", "ci create", "ci trigger", "ci run-trig", "ci artifact", "ci push", "ci get", "ci config",
}

// TestTemplatePathsAreNotGlabCommands: a templated command's path names no
// glab command or alias at v1.115.0, so tg never shows a path that means
// something else to glab, and a glab command added later under the same
// name would be seen when the grammar is checked against it.
func TestTemplatePathsAreNotGlabCommands(t *testing.T) {
	_, g := loadPack(t, "glab")
	n := 0
	for _, cmd := range g.Commands {
		if cmd.Backend == nil {
			continue
		}
		n++
		if slices.Contains(glabRepoAndCICommands, cmd.Path) {
			t.Errorf("%s: a glab command at v1.115.0", cmd.Path)
		}
	}
	if n != 10 {
		t.Errorf("%d templated commands, want 10", n)
	}
}
