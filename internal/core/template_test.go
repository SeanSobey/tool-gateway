package core

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// TestGlabTemplates (D138): glab's repo tree, repo file and repo
// search-code run on the copied glab pack, with the fake backend standing in
// for glab, which echoes what it was given. Each runs exactly
// api --method GET <endpoint>, every value encoded once, and the record
// holds that list; the project is still checked against the whitelist
// before anything runs; an argument constraint's value reaches the
// endpoint; help says what runs; glab api itself stays refused.
func TestGlabTemplates(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, envOptions{noConnection: true, glab: true}, fakebackend.PackOptions{}, "")
	setupGlab(t, e)
	for _, c := range []struct {
		name  string
		args  []string
		hints map[string]string
		want  []string
	}{
		{"repo tree with every value", []string{"glab", "repo", "tree", "src/lib", "--repo", "group/project", "--ref", "feature/x", "--recursive", "-P", "100", "-p", "2"}, nil,
			[]string{"api", "--method", "GET", "projects/group%2Fproject/repository/tree?ref=feature%2Fx&path=src%2Flib&recursive=true&page=2&per_page=100"}},
		{"repo tree from the git remote hint", []string{"glab", "repo", "tree"}, map[string]string{"git_remote": "group/sub/project"},
			[]string{"api", "--method", "GET", "projects/group%2Fsub%2Fproject/repository/tree"}},
		{"repo file", []string{"glab", "repo", "file", "docs/read me.md", "-R", "group/project", "-r", "v1.2.3"}, nil,
			[]string{"api", "--method", "GET", "projects/group%2Fproject/repository/files/docs%2Fread%20me.md/raw?ref=v1.2.3"}},
		{"repo search-code with a hostile text", []string{"glab", "repo", "search-code", "-R", "other/project", "--search=:fullpath ?x&y#z --method=POST https://other.example/"}, nil,
			[]string{"api", "--method", "GET", "projects/other%2Fproject/search?scope=blobs&search=%3Afullpath%20%3Fx%26y%23z%20--method%3DPOST%20https%3A%2F%2Fother.example%2F"}},
	} {
		r := e.callAs(nil, wire.PathExec, wire.ExecRequest{Args: c.args, Hints: c.hints})
		var echo fakebackend.Echo
		if err := json.Unmarshal(r.Stdout, &echo); err != nil || r.ExitCode != 0 {
			t.Errorf("%s: %+v %v", c.name, r, err)
			continue
		}
		if !slices.Equal(echo.Args, c.want) {
			t.Errorf("%s: backend args %q, want %q", c.name, echo.Args, c.want)
		}
		rec := e.lastRecord()
		if !slices.Equal(rec.Arguments, c.want) || rec.Decision != "allow" || rec.CommandPath != strings.Join(c.args[1:3], " ") {
			t.Errorf("%s: record %+v", c.name, rec)
		}
	}

	// A project outside the whitelist is denied before anything runs, and a
	// project the grammar refuses never reaches the whitelist.
	before := len(e.records())
	r := e.callAs(nil, wire.PathExec, wire.ExecRequest{Args: []string{"glab", "repo", "file", "README.md", "-R", "secret/project"}})
	rec := e.lastRecord()
	if r.ExitCode != wire.ExitDenied || rec.DecisionSource != execlog.SourceWhitelist || rec.Status != execlog.StatusNotRun || len(e.records()) != before+1 {
		t.Errorf("project outside the whitelist: %+v %+v", r, rec)
	}
	for _, args := range [][]string{
		{"glab", "repo", "file", "README.md", "-R", "group%2Fproject"},
		{"glab", "repo", "tree", "-R", "group/project", "--ref", ":branch"},
		{"glab", "repo", "tree", "-R", "group/project", "--method", "POST"},
		{"glab", "api", "--method", "GET", "projects/group%2Fproject/repository/tree"},
	} {
		r := e.callAs(nil, wire.PathExec, wire.ExecRequest{Args: args})
		if rec := e.lastRecord(); r.ExitCode != wire.ExitRefused || rec.DecisionSource != execlog.SourceGrammar || rec.Status != execlog.StatusNotRun {
			t.Errorf("%q: %+v %+v", args, r, rec)
		}
	}

	// An argument constraint's fixed ref and filled page size reach the
	// endpoint, encoded once.
	constraintRule(e, e.tenant, "repo search-code", flags(map[string]any{
		"--ref":      map[string]any{"values": []string{"release/2"}, "absent": map[string]any{"fill": "release/2"}},
		"--per-page": map[string]any{"max": 20, "absent": map[string]any{"fill": 10}},
	}))
	r = e.callAs(nil, wire.PathExec, wire.ExecRequest{Args: []string{"glab", "repo", "search-code", "-R", "group/project", "-s", "needle"}})
	var echo fakebackend.Echo
	want := []string{"api", "--method", "GET", "projects/group%2Fproject/search?scope=blobs&search=needle&ref=release%2F2&per_page=10"}
	if err := json.Unmarshal(r.Stdout, &echo); err != nil || r.ExitCode != 0 || !slices.Equal(echo.Args, want) || !slices.Equal(e.lastRecord().Arguments, want) {
		t.Errorf("after a constraint: %+v %q, want %q", r, echo.Args, want)
	}
	if r := e.callAs(nil, wire.PathExec, wire.ExecRequest{Args: []string{"glab", "repo", "search-code", "-R", "group/project", "-s", "needle", "-r", "main"}}); r.ExitCode != wire.ExitDenied {
		t.Errorf("a ref outside the constraint: %+v", r)
	}

	// Help says what runs.
	h := e.call(wire.PathHelp, []string{"glab", "repo", "file"}, nil)
	if out := string(h.Stdout); h.ExitCode != 0 || !strings.Contains(out, "Runs: glab api --method GET projects/<repo>/repository/files/<path>/raw?ref=<ref>") {
		t.Errorf("help: %d\n%s", h.ExitCode, out)
	}
}
