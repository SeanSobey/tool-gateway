package pack_test

import (
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/pack"
)

// glabGrammar is the file of the glab pack's grammar.
const glabGrammar = "grammar/1.x.yaml"

// Anchors in the glab grammar's templated commands (D138).
const (
	treeEndpoint   = "      endpoint: [projects, \"{repo}\", repository, tree]\n"
	treeArgs       = "      args: [api, --method, GET]\n      endpoint: [projects, \"{repo}\", repository, tree]\n"
	treeRecursive  = "        - { name: recursive, value: \"{recursive}\" }\n"
	treeFlags      = "      - { long: --recursive, type: bool }\n"
	searchEndpoint = "      endpoint: [projects, \"{repo}\", search]\n"
	searchScope    = "        - { name: scope, value: blobs }\n"
	searchTextFlag = "      - { long: --search, short: -s, type: string, required: true, max_length: 200 }\n"
)

// TestShippedTemplates: glab's ten templated commands (three of D138, seven
// of D156) load with the template the docs describe, and no other shipped
// command has one. Each is a GET through glab api and names none of the
// parameters a reviewer refuses (D156): from_project_id (another project),
// sudo, private_token and all.
func TestShippedTemplates(t *testing.T) {
	packs, err := pack.LoadDir("../../packs")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"glab repo tree":        "api --method GET projects/<repo>/repository/tree?ref=<ref>&path=<path>&recursive=<recursive>&page=<page>&per_page=<per_page>",
		"glab repo file":        "api --method GET projects/<repo>/repository/files/<path>/raw?ref=<ref>",
		"glab repo search-code": "api --method GET projects/<repo>/search?scope=blobs&search=<search>&ref=<ref>&page=<page>&per_page=<per_page>",
		"glab repo commits": "api --method GET projects/<repo>/repository/commits?ref_name=<ref>&path=<path>&author=<author>&since=<since>&until=<until>" +
			"&first_parent=<first-parent>&with_stats=<with-stats>&page=<page>&per_page=<per_page>",
		"glab repo commit":      "api --method GET projects/<repo>/repository/commits/<sha>",
		"glab repo commit-diff": "api --method GET projects/<repo>/repository/commits/<sha>/diff?unidiff=<unidiff>&page=<page>&per_page=<per_page>",
		"glab repo compare":     "api --method GET projects/<repo>/repository/compare?from=<from>&to=<to>&straight=<straight>",
		"glab repo commit-mrs":  "api --method GET projects/<repo>/repository/commits/<sha>/merge_requests?state=<state>&page=<page>&per_page=<per_page>",
		"glab ci test-summary":  "api --method GET projects/<repo>/pipelines/<pipeline_id>/test_report_summary",
		"glab ci test-report":   "api --method GET projects/<repo>/pipelines/<pipeline_id>/test_report?page=<page>&per_page=<per_page>",
	}
	for _, p := range packs {
		g, err := p.Grammar()
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range g.Commands {
			if c.Backend == nil {
				continue
			}
			if strings.Join(c.Backend.Args, " ") != "api --method GET" {
				t.Errorf("%s %s: fixed words %q, want api --method GET", p.ID, c.Path, c.Backend.Args)
			}
			for _, q := range c.Backend.Query {
				switch q.Name {
				case "from_project_id", "sudo", "private_token", "all":
					t.Errorf("%s %s: parameter %s", p.ID, c.Path, q.Name)
				}
			}
			for _, s := range c.Backend.Endpoint {
				if s == "from_project_id" || s == "sudo" {
					t.Errorf("%s %s: segment %s", p.ID, c.Path, s)
				}
			}
		}
	}
	seen := 0
	for _, p := range packs {
		g, err := p.Grammar()
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range g.Commands {
			key := p.ID + " " + c.Path
			w, ok := want[key]
			switch {
			case c.Backend == nil && ok:
				t.Errorf("%s: no backend template", key)
			case c.Backend != nil && !ok:
				t.Errorf("%s: an unexpected backend template", key)
			case c.Backend != nil:
				seen++
				if got := c.Backend.Text(); got != w {
					t.Errorf("%s: template %q, want %q", key, got, w)
				}
				if c.Operation != "read" || c.FreeForm || len(c.AddedFlags) > 0 {
					t.Errorf("%s: %+v", key, c)
				}
			}
		}
	}
	if seen != len(want) {
		t.Errorf("%d templated commands, want %d", seen, len(want))
	}
	// Not offered by default (D138): file content and search matches may
	// hold secrets, and the tree comes with them for review.
	for _, p := range packs {
		if p.ID == "glab" {
			for _, r := range p.Onboarding.DefaultReads {
				if strings.HasPrefix(r, "repo tree") || strings.HasPrefix(r, "repo file") || strings.HasPrefix(r, "repo search-code") {
					t.Errorf("default read %q", r)
				}
			}
		}
	}
}

// TestTemplateLoader: the loader's rules for a backend template (D138),
// each broken on a copy of the glab pack.
func TestTemplateLoader(t *testing.T) {
	for _, c := range []struct {
		name  string
		edits []edit
		want  string
	}{
		{"a placeholder that names nothing", []edit{{glabGrammar, treeRecursive, treeRecursive + "        - { name: other, value: \"{other}\" }\n"}},
			"placeholder {other} names no flag or argument"},
		{"a placeholder used twice", []edit{{glabGrammar, treeRecursive, treeRecursive + "        - { name: again, value: \"{ref}\" }\n"}},
			"placeholder {ref} is used twice"},
		{"a fixed word the caller could give", []edit{{glabGrammar, treeArgs, "      args: [api, --recursive, GET]\n      endpoint: [projects, \"{repo}\", repository, tree]\n"}},
			`"--recursive" is also a flag of the command`},
		{"a fixed word that is a short flag of the command", []edit{{glabGrammar, treeArgs, "      args: [api, -R, x]\n      endpoint: [projects, \"{repo}\", repository, tree]\n"}},
			`"-R" is also a flag of the command`},
		{"a fixed word holding a placeholder", []edit{{glabGrammar, treeArgs, "      args: [api, \"{ref}\"]\n      endpoint: [projects, \"{repo}\", repository, tree]\n"}},
			"must be a plain word or a flag name"},
		{"a first word that is a flag", []edit{{glabGrammar, treeArgs, "      args: [--method, GET]\n      endpoint: [projects, \"{repo}\", repository, tree]\n"}},
			"the first word is the backend's command word"},
		{"no fixed words", []edit{{glabGrammar, treeArgs, "      args: []\n      endpoint: [projects, \"{repo}\", repository, tree]\n"}},
			"lists 1 to 16 fixed words"},
		{"a free-form value", []edit{{glabGrammar, searchTextFlag, "      - { long: --search, short: -s, type: string, required: true, max_length: 200, free_form: true }\n"},
			{glabGrammar, "    summary: Search the code of a project", "    free_form: true\n    summary: Search the code of a project"}},
			"a templated command takes no free_form value"},
		{"an added flag", []edit{{glabGrammar, "    backend:\n" + treeArgs, "    added_flags: [{long: --paginate}]\n    backend:\n" + treeArgs}},
			"give fixed words in backend.args, not added_flags"},
		{"a flag left out of the template", []edit{{glabGrammar, treeRecursive, ""}},
			"flag --recursive is not in the template"},
		{"an argument left out of the template", []edit{{glabGrammar, "        - { name: ref, value: \"{ref}\" }\n        - { name: path, value: \"{path}\" }\n", "        - { name: ref, value: \"{ref}\" }\n"}},
			"argument path is not in the template"},
		{"the target not in the endpoint", []edit{{glabGrammar, treeEndpoint, "      endpoint: [projects, \"12\", repository, tree]\n"}},
			"must name the command's target (flag:repo) in a segment"},
		{"the target as a parameter", []edit{{glabGrammar, treeEndpoint, "      endpoint: [projects, repository, tree]\n"}, {glabGrammar, treeRecursive, treeRecursive + "        - { name: id, value: \"{repo}\" }\n"}},
			"must name the command's target (flag:repo) in a segment"},
		{"a placeholder as the first segment", []edit{{glabGrammar, treeEndpoint, "      endpoint: [\"{repo}\", repository, tree]\n"}},
			"the first segment is fixed text"},
		{"a fixed segment with a colon", []edit{{glabGrammar, treeEndpoint, "      endpoint: [projects, \"{repo}\", \":fullpath\", tree]\n"}},
			`":fullpath" must be fixed text`},
		{"a fixed segment holding a slash", []edit{{glabGrammar, treeEndpoint, "      endpoint: [\"projects/x\", \"{repo}\", repository, tree]\n"}},
			`"projects/x" must be fixed text`},
		{"a fixed segment that is a parent step", []edit{{glabGrammar, treeEndpoint, "      endpoint: [projects, \"{repo}\", \"..\", tree]\n"}},
			`".." must be fixed text`},
		{"a fixed parameter value with a separator", []edit{{glabGrammar, searchScope, "        - { name: scope, value: \"blobs&scope=projects\" }\n"}},
			"must be fixed text of letters, digits"},
		{"a fixed parameter value with a URL", []edit{{glabGrammar, searchScope, "        - { name: scope, value: \"https://other.example\" }\n"}},
			"must be fixed text of letters, digits"},
		{"a parameter name given twice", []edit{{glabGrammar, searchScope, searchScope + "        - { name: scope, value: projects }\n"}},
			`"scope" is listed twice`},
		{"a parameter name that is not a name", []edit{{glabGrammar, searchScope, "        - { name: \"scope=x&y\", value: blobs }\n"}},
			"must be lower-case letters, digits and _"},
		{"a bool in a segment", []edit{{glabGrammar, treeEndpoint, "      endpoint: [projects, \"{repo}\", repository, tree, \"{recursive}\"]\n"}, {glabGrammar, treeRecursive, ""}},
			"it can fill a query parameter (true, or left out), not a segment"},
		{"an optional value in a segment", []edit{{glabGrammar, treeEndpoint, "      endpoint: [projects, \"{repo}\", repository, tree, \"{ref}\"]\n"}, {glabGrammar, "        - { name: ref, value: \"{ref}\" }\n        - { name: path, value: \"{path}\" }\n", "        - { name: path, value: \"{path}\" }\n"}},
			"fills a segment of the endpoint, so it must be required"},
		{"a string without a format in a segment", []edit{{glabGrammar, searchEndpoint, "      endpoint: [projects, \"{repo}\", search, \"{search}\"]\n"}, {glabGrammar, "        - { name: search, value: \"{search}\" }\n", ""}},
			"a string there needs a format"},
		{"an unbounded string", []edit{{glabGrammar, searchTextFlag, "      - { long: --search, short: -s, type: string, required: true }\n"}},
			"a string needs a format or a max_length"},
		{"a repeatable flag", []edit{{glabGrammar, searchTextFlag, "      - { long: --search, short: -s, type: string, required: true, max_length: 200, repeatable: true }\n"}},
			"is repeatable; a placeholder takes one value"},
		{"a date", []edit{{glabGrammar, treeFlags, "      - { long: --recursive, type: date }\n"}},
			"flag --recursive is a date"},
		{"a second target source", []edit{{glabGrammar, "    use: [repo, page, per_page]\n    flags:\n      - { long: --ref, short: -r, type: string, format: git-ref }\n      - { long: --recursive, type: bool }\n",
			"    use: [repo, group, page, per_page]\n    flags:\n      - { long: --ref, short: -r, type: string, format: git-ref }\n      - { long: --recursive, type: bool }\n"},
			{glabGrammar, "      from: [flag:repo, hint:git_remote]\n    arguments:\n      # A folder inside", "      from: [flag:repo, flag:group, hint:git_remote]\n    arguments:\n      # A folder inside"},
			{glabGrammar, treeRecursive, treeRecursive + "        - { name: group, value: \"{group}\" }\n"}},
			"takes its target from one flag or argument"},
		{"an optional target", []edit{{glabGrammar, "    risk: low\n    target:\n      required: true\n      from: [flag:repo, hint:git_remote]\n    arguments:\n      # A folder inside",
			"    risk: low\n    target:\n      required: false\n      from: [flag:repo, hint:git_remote]\n    arguments:\n      # A folder inside"}},
			"needs a required target from a flag or argument"},
		{"a flags-only command", []edit{{glabGrammar, "  - path: repo tree\n", "  - path: repo tree\n    flags_only: true\n"}},
			"a templated command is typed with its command words"},
		{"an unknown field", []edit{{glabGrammar, treeArgs, "      args: [api, --method, GET]\n      method: POST\n      endpoint: [projects, \"{repo}\", repository, tree]\n"}},
			"method"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := pack.Load(copyPack(t, "glab", c.edits))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("got %v, want %q", err, c.want)
			}
		})
	}
	// The unchanged copy loads, so each failure above is its edit's.
	if _, err := pack.Load(copyPack(t, "glab", nil)); err != nil {
		t.Fatal(err)
	}
}

// TestGlabNeverVariables (D138): the glab pack's never list holds
// every variable that would move glab api to another repository or host,
// sign it in another way, or make it print what it sends, and that list is
// what refuses a copy of the pack that sets or passes one.
func TestGlabNeverVariables(t *testing.T) {
	added := []string{"GITLAB_REPO", "GLAB_DEBUG_HTTP", "GITLAB_URL", "GLAB_ENABLE_CI_AUTOLOGIN", "CI_JOB_TOKEN", "CI_SERVER_FQDN",
		"GITLAB_CI", "REMOTE_ALIAS", "GIT_REMOTE_URL_VAR", "GLAB_IS_OAUTH2", "GLAB_DEBUG"}
	p, err := pack.Load(copyPack(t, "glab", nil))
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range added {
		found := false
		for _, n := range p.Environment.Never {
			found = found || n == v
		}
		if !found {
			t.Errorf("%s is not in the glab pack's environment.never", v)
		}
	}
	const setAt = "  set:\n    GLAB_CHECK_UPDATE"
	for _, v := range added {
		for _, c := range []struct {
			how  string
			edit edit
			want string
		}{
			{"passed", edit{"", setAt, "  pass: [" + v + "]\n" + setAt}, v + " may not be passed through: it is in environment.never"},
			{"set", edit{"", setAt, "  set:\n    " + v + ": \"x\"\n    GLAB_CHECK_UPDATE"}, v + " may not be set by the pack: it is in environment.never"},
		} {
			_, err := pack.Load(copyPack(t, "glab", []edit{c.edit}))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s %s: %v, want %q", v, c.how, err, c.want)
			}
		}
	}
	// The never list is what refuses it: without the entry, passing loads.
	if _, err := pack.Load(copyPack(t, "glab", []edit{{"", "    - GITLAB_REPO\n", ""}, {"", setAt, "  pass: [GITLAB_REPO]\n" + setAt}})); err != nil {
		t.Errorf("without its never entry, passing GITLAB_REPO: %v", err)
	}
}

// TestTemplateFormats: git-ref and repo-path are names the loader knows.
func TestTemplateFormats(t *testing.T) {
	for _, f := range []string{"git-ref", "repo-path"} {
		found := false
		for _, k := range pack.Formats {
			found = found || k == f
		}
		if !found {
			t.Errorf("format %s is not in pack.Formats", f)
		}
	}
}
