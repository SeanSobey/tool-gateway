package core

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// TestGlabMrViewRefusesURL: glab v1.115.0 reads mr view's argument first
// as a merge request URL, with or without a scheme, and the URL's project
// and host replace --repo (mrutils.go, resolveMRTarget). The argument's
// format, mr-ref, refuses every such form, typed or from the branch hint,
// in the grammar: the request is refused (120) and logged as not run, and
// the fake backend standing in for glab never runs, although --repo is a
// whitelisted project. An iid and a branch still run, with --repo's project.
func TestGlabMrViewRefusesURL(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, envOptions{noConnection: true, glab: true}, fakebackend.PackOptions{}, "")
	setupGlab(t, e)

	for _, c := range []struct {
		name  string
		args  []string
		hints map[string]string
		want  []string
	}{
		{"an iid", []string{"glab", "mr", "view", "42", "-R", "group/project"}, nil,
			[]string{"mr", "view", "42", "--repo", "group/project"}},
		{"an iid with a bang", []string{"glab", "mr", "view", "!42", "-R", "group/project"}, nil,
			[]string{"mr", "view", "!42", "--repo", "group/project"}},
		{"a branch from the hint", []string{"glab", "mr", "view", "-R", "group/project"}, map[string]string{"git_branch": "feature/x"},
			[]string{"mr", "view", "feature/x", "--repo", "group/project"}},
	} {
		r := e.callAs(nil, wire.PathExec, wire.ExecRequest{Args: c.args, Hints: c.hints})
		var echo fakebackend.Echo
		if err := json.Unmarshal(r.Stdout, &echo); err != nil || r.ExitCode != 0 || !slices.Equal(echo.Args, c.want) {
			t.Errorf("%s: %+v %q %v, want %q", c.name, r, echo.Args, err, c.want)
		}
	}

	urls := []string{
		"https://gitlab.example.test/other/project/-/merge_requests/1",
		"http://other.example.test/other/project/merge_requests/1",
		"//other.example.test/a/b/-/merge_requests/1",
		"/other/project/-/merge_requests/1",
		"gitlab.example.test/other/project/-/merge_requests/1",
		"other.example.test:8443/a/b/-/merge_requests/1",
		"other:branch",
	}
	for _, u := range urls {
		for _, req := range []wire.ExecRequest{
			{Args: []string{"glab", "mr", "view", u, "-R", "group/project"}},
			{Args: []string{"glab", "mr", "view", "-R", "group/project"}, Hints: map[string]string{"git_branch": u}},
		} {
			before := len(e.records())
			r := e.callAs(nil, wire.PathExec, req)
			rec := e.lastRecord()
			if r.ExitCode != wire.ExitRefused || len(e.records()) != before+1 || rec.DecisionSource != execlog.SourceGrammar ||
				rec.Status != execlog.StatusNotRun || rec.Decision == "allow" {
				t.Errorf("%q (hints %v): exit %d, decision %s by %s, status %s", req.Args, req.Hints, r.ExitCode, rec.Decision, rec.DecisionSource, rec.Status)
			}
			var echo fakebackend.Echo
			if json.Unmarshal(r.Stdout, &echo) == nil && len(echo.Args) > 0 {
				t.Errorf("%q (hints %v): the fake backend ran with %q", req.Args, req.Hints, echo.Args)
			}
		}
	}
}
