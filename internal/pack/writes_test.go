package pack_test

import (
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/packfixture"
)

// writesGrammar returns the wr fixture grammar with each old text replaced
// by its new text once; the test fails when an old text is missing, so it
// never tests the unchanged fixture by mistake.
func writesGrammar(t *testing.T, edits ...[2]string) string {
	t.Helper()
	g := packfixture.WritesGrammarYAML
	for _, e := range edits {
		var ok bool
		if g, ok = packfixture.Replace(g, e[0], e[1]); !ok {
			t.Fatalf("the fixture grammar has no %q", e[0])
		}
	}
	return g
}

// loadWritesWith loads the wr fixture with its grammar replaced.
func loadWritesWith(t *testing.T, grammarYAML string) (*pack.Pack, error) {
	t.Helper()
	dir, err := packfixture.WriteWrites(t.TempDir(), map[string]string{"grammar.yaml": grammarYAML})
	if err != nil {
		t.Fatal(err)
	}
	return pack.Load(dir)
}

// The fixture's write command and its description flag, as the edits below
// find them.
const (
	wrCreate      = "  - path: mr create\n    summary: Open a merge request.\n    operation: write\n    risk: high\n    cache_seconds: 0\n    target: {required: true, from: [flag:repo]}\n"
	wrDescription = "{long: --description, short: -d, type: string, content: {max_bytes: 8192, refused_line_start: [\"/\"], refused_values: [\"-\"]}}"
	wrHead        = "{long: --head, short: -H, from: repo}"
	wrResult      = "    result: {stdout_url: \"/{repo}/-/merge_requests/{id}\", ref: \"{repo}!{id}\", check_with: mr list}\n"
)

// TestWritesFixtureLoads (D146 to D149): the wr test pack loads; its write
// command keeps the write contract, its description is content with its
// rules, and its head is added from the repo.
func TestWritesFixtureLoads(t *testing.T) {
	p, err := loadWritesWith(t, packfixture.WritesGrammarYAML)
	if err != nil {
		t.Fatalf("the wr fixture does not load: %v", err)
	}
	g, err := p.Grammar()
	if err != nil {
		t.Fatal(err)
	}
	cmd := g.FindCommand("mr create")
	if cmd == nil || cmd.Operation != "write" || cmd.Risk != "high" || !cmd.Target.Required {
		t.Fatalf("mr create: %+v", cmd)
	}
	d := cmd.FlagByLong("--description")
	if d == nil || d.Content == nil || d.Content.MaxBytes != 8192 || strings.Join(d.Content.RefusedLineStart, ",") != "/" || strings.Join(d.Content.RefusedValues, ",") != "-" {
		t.Errorf("--description: %+v", d)
	}
	if a := cmd.AddedFlag("-H"); a == nil || a.Long != "--head" || a.From != "repo" || a.Text() != "--head <repo>" {
		t.Errorf("--head: %+v", a)
	}
	if f := cmd.FlagByLong("--repo"); f == nil || f.Format != "project-path-write" {
		t.Errorf("--repo: %+v", f)
	}
}

// TestWriteContract (D146): a write loads only with a required target that
// is never taken from a hint, no value defaulted from a hint, no cache and
// risk high or critical. Reads keep their hints; execute and deploy are not
// checked by the loader (the core refuses them).
func TestWriteContract(t *testing.T) {
	tests := []struct {
		name  string
		edits [][2]string
		want  string
	}{
		{"a cache", [][2]string{{"    cache_seconds: 0\n    target: {required: true, from: [flag:repo]}", "    cache_seconds: 30\n    target: {required: true, from: [flag:repo]}"}},
			"commands[1].cache_seconds: a write is never cached"},
		{"a hint source", [][2]string{{"target: {required: true, from: [flag:repo]}", "target: {required: true, from: [flag:repo, hint:git_remote]}"}},
			`commands[1].target.from[1]: "hint:git_remote": a write's target is typed by the caller`},
		{"no required target", [][2]string{{"target: {required: true, from: [flag:repo]}", "target: {required: false, from: [flag:repo]}"}},
			"commands[1].target.required: a write must have a required target"},
		{"no target at all", [][2]string{{"target: {required: true, from: [flag:repo]}", "target: {required: false, from: []}"},
			{"{long: --repo, short: -R, type: string, format: project-path-write, target: repository}", "{long: --repo, short: -R, type: string, format: project-path-write}"},
			{"      - " + wrHead + "\n", ""}},
			"commands[1].target.required: a write must have a required target"},
		{"low risk", [][2]string{{"operation: write\n    risk: high", "operation: write\n    risk: low"}},
			`commands[1].risk: "low": a write is high or critical risk`},
		{"medium risk", [][2]string{{"operation: write\n    risk: high", "operation: write\n    risk: medium"}},
			`commands[1].risk: "medium": a write is high or critical risk`},
		{"a default from a hint", [][2]string{{"{long: --source-branch, short: -s, type: string, required: true, format: git-ref}", "{long: --source-branch, short: -s, type: string, format: git-ref, default_from: \"hint:git_branch\"}"}},
			`flag --source-branch of a write has default_from "hint:git_branch"`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadWritesWith(t, writesGrammar(t, tc.edits...))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
	for _, tc := range []struct {
		name  string
		edits [][2]string
	}{
		{"critical risk", [][2]string{{"operation: write\n    risk: high", "operation: write\n    risk: critical"}}},
		{"no cache_seconds line", [][2]string{{"    cache_seconds: 0\n", ""}}},
		// The description is content and the result block is a write's,
		// which only a write may have, so these two make the description a
		// plain string and leave the result out.
		{"execute is not the loader's", [][2]string{{"operation: write\n    risk: high\n    cache_seconds: 0\n    target: {required: true, from: [flag:repo]}", "operation: execute\n    risk: low\n    cache_seconds: 0\n    target: {required: true, from: [flag:repo, hint:git_remote]}"},
			{wrDescription, "{long: --description, short: -d, type: string}"}, {wrResult, ""}}},
		{"deploy is not the loader's", [][2]string{{"operation: write\n    risk: high\n    cache_seconds: 0\n    target: {required: true, from: [flag:repo]}", "operation: deploy\n    risk: medium\n    cache_seconds: 30\n    target: {required: false, from: [flag:repo]}"},
			{wrDescription, "{long: --description, short: -d, type: string}"}, {wrResult, ""}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := loadWritesWith(t, writesGrammar(t, tc.edits...)); err != nil {
				t.Fatalf("does not load: %v", err)
			}
		})
	}
}

// TestContentRules (D149): what a content value may be: a string flag,
// given once by the caller, with nothing else that shapes it, max_bytes 1
// to 8192, and refused entries that are plain text given once.
func TestContentRules(t *testing.T) {
	// YAML escapes, so the grammar file holds no raw hidden character: an
	// escape, and a right-to-left override built so that no Go or YAML
	// escape of it appears in this file.
	ctl := `\x1b`
	bidi := `\` + "u202E"
	tests := []struct {
		name, new, want string
	}{
		{"no max_bytes", `{long: --description, short: -d, type: string, content: {refused_values: ["-"]}}`, "content.max_bytes: is required, 1 to 8192"},
		{"an empty content block", `{long: --description, short: -d, type: string, content: {}}`, "content.max_bytes: is required"},
		{"max_bytes too large", `{long: --description, short: -d, type: string, content: {max_bytes: 8193}}`, "content.max_bytes: is required, 1 to 8192"},
		{"max_bytes negative", `{long: --description, short: -d, type: string, content: {max_bytes: -1}}`, "content.max_bytes"},
		{"content as a bool", `{long: --description, short: -d, type: string, content: true}`, "content"},
		{"an unknown content field", `{long: --description, short: -d, type: string, content: {max_bytes: 10, max_lines: 3}}`, "unknown field"},
		{"content on an int", `{long: --description, short: -d, type: int, content: {max_bytes: 10}}`, "content: is for a string value"},
		{"content with a format", `{long: --description, short: -d, type: string, format: git-ref, content: {max_bytes: 10}}`, "a content value cannot name a target, have a format"},
		{"content as a target", `{long: --description, short: -d, type: string, target: repository, content: {max_bytes: 10}}`, "a content value cannot name a target"},
		{"content and free_form", `{long: --description, short: -d, type: string, free_form: true, content: {max_bytes: 10}}`, "a content value cannot name a target"},
		{"content and refused_start", `{long: --description, short: -d, type: string, content: {max_bytes: 10}, refused_start: {prefixes: ["/"]}}`, "a content value cannot name a target"},
		{"content with a default", `{long: --description, short: -d, type: string, default_from: "hint:git_branch", content: {max_bytes: 10}}`, "a content value cannot name a target"},
		{"repeatable content", `{long: --description, short: -d, type: string, repeatable: true, content: {max_bytes: 10}}`, "a content flag is given once by the caller"},
		{"forbidden content", `{long: --description, short: -d, type: string, forbidden: No., content: {max_bytes: 10}}`, "a content flag is given once by the caller"},
		{"a line start after a space", `{long: --description, short: -d, type: string, content: {max_bytes: 10, refused_line_start: [" /"]}}`, "starts with white space"},
		{"a line start after a tab", `{long: --description, short: -d, type: string, content: {max_bytes: 10, refused_line_start: ["\t/"]}}`, "one line of 1 to 100 characters"},
		{"an empty line start", `{long: --description, short: -d, type: string, content: {max_bytes: 10, refused_line_start: [""]}}`, "one line of 1 to 100 characters"},
		{"a line start with an escape", `{long: --description, short: -d, type: string, content: {max_bytes: 10, refused_line_start: ["` + ctl + `"]}}`, "one line of 1 to 100 characters"},
		{"a line start with a bidi control", `{long: --description, short: -d, type: string, content: {max_bytes: 10, refused_line_start: ["/` + bidi + `"]}}`, "one line of 1 to 100 characters"},
		{"a line start with a zero-width space", `{long: --description, short: -d, type: string, content: {max_bytes: 10, refused_line_start: ["/` + `\` + "u200B" + `"]}}`, "one line of 1 to 100 characters"},
		{"a refused value with a soft hyphen", `{long: --description, short: -d, type: string, content: {max_bytes: 10, refused_values: ["a` + `\` + "u00AD" + `b"]}}`, "one line of 1 to 100 characters"},
		{"a line start twice", `{long: --description, short: -d, type: string, content: {max_bytes: 10, refused_line_start: ["/m", "/M"]}}`, "is listed twice"},
		{"a refused value twice", `{long: --description, short: -d, type: string, content: {max_bytes: 10, refused_values: ["-", "-"]}}`, "is listed twice"},
		{"an empty refused value", `{long: --description, short: -d, type: string, content: {max_bytes: 10, refused_values: [""]}}`, "one line of 1 to 100 characters"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadWritesWith(t, writesGrammar(t, [2]string{wrDescription, tc.new}))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
	t.Run("content on an argument", func(t *testing.T) {
		g := writesGrammar(t, [2]string{"    flags:\n      - {long: --repo, short: -R, type: string, format: project-path, target: repository}\n",
			"    arguments:\n      - {name: note, type: string, content: {max_bytes: 10}}\n    flags:\n      - {long: --repo, short: -R, type: string, format: project-path, target: repository}\n"})
		_, err := loadWritesWith(t, g)
		if err == nil || !strings.Contains(err.Error(), "arguments[0].content: is for a flag") {
			t.Fatalf("got %v", err)
		}
	})
	// Only a write logs a content value as a placeholder and a digest: on a
	// read, or an execute, its text would be logged in clear.
	for _, op := range []string{"read", "execute"} {
		t.Run("content on a command that is "+op, func(t *testing.T) {
			g := writesGrammar(t,
				[2]string{"    operation: read\n    risk: low\n    target: {required: true, from: [flag:repo, hint:git_remote]}\n    flags:\n      - {long: --repo, short: -R, type: string, format: project-path, target: repository}\n",
					"    operation: " + op + "\n    risk: low\n    target: {required: true, from: [flag:repo, hint:git_remote]}\n    flags:\n      - {long: --repo, short: -R, type: string, format: project-path, target: repository}\n      - {long: --note, type: string, content: {max_bytes: 100}}\n"})
			_, err := loadWritesWith(t, g)
			if err == nil || !strings.Contains(err.Error(), "commands[0]: flag --note is content, which only a write's flag may be") {
				t.Fatalf("got %v", err)
			}
		})
	}
	t.Run("a shared content flag used by a read", func(t *testing.T) {
		g := writesGrammar(t,
			[2]string{"commands:\n", "shared_flags:\n  note: {long: --note, type: string, content: {max_bytes: 100}}\ncommands:\n"},
			[2]string{"    target: {required: true, from: [flag:repo, hint:git_remote]}\n", "    target: {required: true, from: [flag:repo, hint:git_remote]}\n    use: [note]\n"})
		_, err := loadWritesWith(t, g)
		if err == nil || !strings.Contains(err.Error(), "commands[0]: flag --note is content, which only a write's flag may be") {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("a small content value without refused entries loads", func(t *testing.T) {
		if _, err := loadWritesWith(t, writesGrammar(t, [2]string{wrDescription, `{long: --description, short: -d, type: string, max_length: 100, content: {max_bytes: 1}}`})); err != nil {
			t.Fatal(err)
		}
	})
}

// TestAddedFromRules (D146): an added flag from a value of the command
// names one flag (by reference name) or argument of the command, has no
// value or setting of its own, and copies one value of a checked shape.
func TestAddedFromRules(t *testing.T) {
	tests := []struct {
		name  string
		edits [][2]string
		want  string
	}{
		{"an unknown name", [][2]string{{wrHead, "{long: --head, short: -H, from: project}"}}, `"project" names no flag or argument of the command`},
		{"a placeholder", [][2]string{{wrHead, `{long: --head, short: -H, from: "{repo}"}`}}, `"{repo}" names no flag or argument`},
		{"a long name", [][2]string{{wrHead, "{long: --head, short: -H, from: --repo}"}}, `"--repo" names no flag or argument`},
		{"a value too", [][2]string{{wrHead, "{long: --head, short: -H, from: repo, value: x}"}}, "takes one of value, setting and from"},
		{"a bool", [][2]string{{wrHead, "{long: --head, short: -H, from: draft}"}}, "flag --draft is a bool"},
		{"a repeatable flag", [][2]string{{wrHead, "{long: --head, short: -H, from: label}"}}, "flag --label is repeatable"},
		{"a forbidden flag", [][2]string{{wrHead, "{long: --head, short: -H, from: push}"}}, "flag --push is forbidden or gateway_only"},
		{"a string with no format", [][2]string{{wrHead, "{long: --head, short: -H, from: title}"}}, "flag --title is a string with no format"},
		{"a content flag", [][2]string{{wrHead, "{long: --head, short: -H, from: description}"}}, "flag --description is free_form or content"},
		{"its own name", [][2]string{{wrHead, "{long: --repo, short: -H, from: repo}"}}, "--repo is also a flag of the command"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadWritesWith(t, writesGrammar(t, tc.edits...))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
	t.Run("from a branch with a format loads", func(t *testing.T) {
		if _, err := loadWritesWith(t, writesGrammar(t, [2]string{wrHead, "{long: --head, short: -H, from: source-branch}"})); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("a setting too", func(t *testing.T) {
		_, err := loadWritesWith(t, writesGrammar(t, [2]string{wrHead, "{long: --head, short: -H, from: repo, setting: mode}"}))
		if err == nil || !strings.Contains(err.Error(), "takes one of value, setting and from") {
			t.Fatalf("got %v", err)
		}
	})
}

// TestResultBlock (D146, D149): a write's result block loads with a
// stdout_url path template that starts with one "/" and holds {id} once, a
// ref with {id} once, placeholders that name one checked value of the
// command, and check_with a read of the grammar; anything else is refused.
func TestResultBlock(t *testing.T) {
	with := func(block string) [][2]string {
		return [][2]string{{wrResult, block}}
	}
	p, err := loadWritesWith(t, packfixture.WritesGrammarYAML)
	if err != nil {
		t.Fatal(err)
	}
	g, _ := p.Grammar()
	if r := g.FindCommand("mr create").Result; r == nil || r.StdoutURL != "/{repo}/-/merge_requests/{id}" || r.Ref != "{repo}!{id}" || r.CheckWith != "mr list" {
		t.Fatalf("result %+v", r)
	}
	for _, tc := range []struct{ name, block, want string }{
		{"no stdout_url", "    result: {ref: \"{repo}!{id}\"}\n", "result.stdout_url: is required"},
		{"no ref", "    result: {stdout_url: \"/{repo}/-/merge_requests/{id}\"}\n", "result.ref: is required"},
		{"no id", "    result: {stdout_url: \"/{repo}/-/merge_requests\", ref: \"{repo}!{id}\"}\n", "{id}, the new object's number, must stand exactly once"},
		{"two ids", "    result: {stdout_url: \"/{repo}/{id}/{id}\", ref: \"{repo}!{id}\"}\n", "must stand exactly once"},
		{"no id in ref", "    result: {stdout_url: \"/{repo}/-/merge_requests/{id}\", ref: \"{repo}\"}\n", "result.ref"},
		{"no leading slash", "    result: {stdout_url: \"{repo}/-/merge_requests/{id}\", ref: \"{repo}!{id}\"}\n", "a URL path starts with one /"},
		{"a double slash", "    result: {stdout_url: \"//{repo}/-/merge_requests/{id}\", ref: \"{repo}!{id}\"}\n", "a URL path starts with one /"},
		{"a host", "    result: {stdout_url: \"https://gitlab.example.test/{repo}/-/merge_requests/{id}\", ref: \"{repo}!{id}\"}\n", "a URL path starts with one /"},
		{"a query", "    result: {stdout_url: \"/{repo}/-/merge_requests/{id}?x=1\", ref: \"{repo}!{id}\"}\n", "holds a character a result template does not take"},
		{"a percent", "    result: {stdout_url: \"/{repo}/-/merge%2Frequests/{id}\", ref: \"{repo}!{id}\"}\n", "holds a character"},
		{"a space in ref", "    result: {stdout_url: \"/{repo}/-/merge_requests/{id}\", ref: \"{repo} !{id}\"}\n", "holds a character"},
		{"an open brace", "    result: {stdout_url: \"/{repo/-/merge_requests/{id}\", ref: \"{repo}!{id}\"}\n", "a brace must be part of a placeholder"},
		{"a stray close brace", "    result: {stdout_url: \"/repo}/-/merge_requests/{id}\", ref: \"{repo}!{id}\"}\n", "a brace must be part of a placeholder"},
		{"side by side", "    result: {stdout_url: \"/{repo}{id}\", ref: \"{repo}!{id}\"}\n", "two placeholders stand side by side"},
		{"an unknown value", "    result: {stdout_url: \"/{group}/-/merge_requests/{id}\", ref: \"{repo}!{id}\"}\n", "{group} names no flag or argument"},
		{"a value with no format", "    result: {stdout_url: \"/{repo}/-/merge_requests/{id}\", ref: \"{title}!{id}\"}\n", "{title}: flag --title is a string with no format"},
		{"a repeatable value", "    result: {stdout_url: \"/{repo}/-/merge_requests/{id}\", ref: \"{label}!{id}\"}\n", "{label}: flag --label is repeatable"},
		{"a content value", "    result: {stdout_url: \"/{repo}/-/merge_requests/{id}\", ref: \"{description}!{id}\"}\n", "free_form or content"},
		{"a bool value", "    result: {stdout_url: \"/{repo}/-/merge_requests/{id}\", ref: \"{draft}!{id}\"}\n", "is a bool"},
		{"a ref value the URL does not show", "    result: {stdout_url: \"/{repo}/-/merge_requests/{id}\", ref: \"{repo}:{source-branch}!{id}\"}\n", "{source-branch} is not in stdout_url"},
		{"check with a write", "    result: {stdout_url: \"/{repo}/-/merge_requests/{id}\", ref: \"{repo}!{id}\", check_with: mr create}\n", `"mr create" is a write`},
		{"check with nothing", "    result: {stdout_url: \"/{repo}/-/merge_requests/{id}\", ref: \"{repo}!{id}\", check_with: mr gone}\n", `"mr gone" is not a command`},
		{"an unknown field", "    result: {stdout_url: \"/{repo}/-/merge_requests/{id}\", ref: \"{repo}!{id}\", stderr_url: x}\n", "stderr_url"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadWritesWith(t, writesGrammar(t, with(tc.block)...))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
	// On a read the block is refused; without check_with it loads.
	_, err = loadWritesWith(t, writesGrammar(t, [2]string{"    target: {required: true, from: [flag:repo, hint:git_remote]}\n", "    target: {required: true, from: [flag:repo, hint:git_remote]}\n" + wrResult}))
	if err == nil || !strings.Contains(err.Error(), "result: is for write commands") {
		t.Errorf("a result on a read: %v", err)
	}
	if _, err := loadWritesWith(t, writesGrammar(t, with("    result: {stdout_url: \"/{repo}/-/merge_requests/{id}\", ref: \"{repo}!{id}\"}\n")...)); err != nil {
		t.Errorf("no check_with: %v", err)
	}
}

// TestOperationsAgreeAcrossGrammars (D146, review): a pack whose
// command path is a read in one grammar and a write in another does not
// load, the error naming the path, both grammars and both operations; the
// same path with the same operation in both loads.
func TestOperationsAgreeAcrossGrammars(t *testing.T) {
	two := strings.Replace(packfixture.WritesPackYAML, "grammars:\n  - file: grammar.yaml\n    versions: \">=1.0.0 <2.0.0\"\n",
		"grammars:\n  - file: grammar.yaml\n    versions: \">=1.0.0 <2.0.0\"\n  - file: grammar2.yaml\n    versions: \">=2.0.0 <3.0.0\"\n", 1)
	if two == packfixture.WritesPackYAML {
		t.Fatal("the fixture's grammars list has changed; update the test")
	}
	second := func(operation, risk string) string {
		return `schema: tg-grammar/v0
pack: wr
versions: ">=2.0.0 <3.0.0"
commands:
  - path: mr list
    summary: List merge requests.
    operation: ` + operation + `
    risk: ` + risk + `
    target: {required: true, from: [flag:repo]}
    flags:
      - {long: --repo, short: -R, type: string, format: project-path, target: repository}
`
	}
	load := func(grammar2 string) error {
		t.Helper()
		dir, err := packfixture.WriteWrites(t.TempDir(), map[string]string{"pack.yaml": two, "grammar2.yaml": grammar2})
		if err != nil {
			t.Fatal(err)
		}
		_, err = pack.Load(dir)
		return err
	}
	err := load(second("write", "high"))
	if err == nil || !strings.Contains(err.Error(), "grammar2.yaml") || !strings.Contains(err.Error(), `"mr list" is write here and read in grammar.yaml`) {
		t.Errorf("a read that is a write in another grammar: %v", err)
	}
	if err := load(second("read", "low")); err != nil {
		t.Errorf("the same operation in both grammars: %v", err)
	}
}
