package grammar_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/packfixture"
)

func demoGrammar(t testing.TB) *pack.Grammar {
	t.Helper()
	dir, err := packfixture.Write(t.TempDir(), nil)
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

type parseCase struct {
	name   string
	args   []string
	hints  map[string]string
	reason string   // empty means accept
	want   []string // backend args, for an accept
}

func runCases(t *testing.T, cases []parseCase) {
	t.Helper()
	g := demoGrammar(t)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := grammar.Parse(g, tc.args, tc.hints)
			if tc.reason != "" {
				var ref *grammar.Refusal
				if !errors.As(err, &ref) {
					t.Fatalf("want refusal %s, got accept %q", tc.reason, req.BackendArgs)
				}
				if ref.Reason != tc.reason {
					t.Fatalf("want refusal %s, got %v", tc.reason, ref)
				}
				return
			}
			if err != nil {
				t.Fatalf("want accept, got %v", err)
			}
			if strings.Join(req.BackendArgs, "\x00") != strings.Join(tc.want, "\x00") {
				t.Fatalf("backend args:\nwant %q\n got %q", tc.want, req.BackendArgs)
			}
		})
	}
}

func TestFlagStyles(t *testing.T) {
	runCases(t, []parseCase{
		{name: "long space value", args: []string{"item", "list", "--repo", "a/b"}, want: []string{"item", "list", "--repo", "a/b"}},
		{name: "long equals value", args: []string{"item", "list", "--repo=a/b"}, want: []string{"item", "list", "--repo", "a/b"}},
		{name: "short space value", args: []string{"item", "list", "-R", "a/b"}, want: []string{"item", "list", "--repo", "a/b"}},
		{name: "bool bare", args: []string{"item", "list", "-R", "a/b", "-A"}, want: []string{"item", "list", "--repo", "a/b", "--all"}},
		{name: "bool long bare", args: []string{"item", "list", "-R", "a/b", "--all"}, want: []string{"item", "list", "--repo", "a/b", "--all"}},
		{name: "bool =true", args: []string{"item", "list", "-R", "a/b", "--all=true"}, want: []string{"item", "list", "--repo", "a/b", "--all"}},
		{name: "bool =false is omitted", args: []string{"item", "list", "-R", "a/b", "--all=false"}, want: []string{"item", "list", "--repo", "a/b"}},
		{name: "bool =yes", args: []string{"item", "list", "-R", "a/b", "--all=yes"}, reason: grammar.BadFormat},
		{name: "bool does not take the next word", args: []string{"item", "list", "-R", "a/b", "--all", "true"}, reason: grammar.UnexpectedArgument},
		{name: "bundled short flags", args: []string{"item", "list", "-R", "a/b", "-Aw"}, reason: grammar.UnknownFlag},
		{name: "attached short value", args: []string{"item", "list", "-Ra/b"}, reason: grammar.UnknownFlag},
		{name: "short with equals", args: []string{"item", "list", "-R=a/b"}, reason: grammar.UnknownFlag},
		{name: "triple dash", args: []string{"item", "list", "---repo", "a/b"}, reason: grammar.UnknownFlag},
		{name: "flags before the command words", args: []string{"--repo", "a/b", "item", "list"}, reason: grammar.UnknownCommand},
		{name: "value that looks like a flag is kept as one element", args: []string{"item", "list", "-R", "a/b", "--label", "-x"}, want: []string{"item", "list", "--repo", "a/b", "--label=-x"}},
		{name: "value that is a double dash", args: []string{"item", "list", "-R", "a/b", "--label", "--"}, want: []string{"item", "list", "--repo", "a/b", "--label=--"}},
		{name: "double dash then positional", args: []string{"item", "list", "-R", "a/b", "--", "x"}, reason: grammar.UnexpectedArgument},
		{name: "double dash then flag-like positional", args: []string{"item", "show", "--", "-5"}, reason: grammar.BadFormat},
		{name: "double dash then a real positional", args: []string{"item", "show", "--", "5"}, want: []string{"item", "show", "5"}},
		{name: "single dash is positional", args: []string{"item", "show", "-"}, reason: grammar.BadFormat},
		{name: "short flag with equals among others", args: []string{"item", "list", "-l", "b", "-R", "a/b", "--label", "a", "-l=x"}, reason: grammar.UnknownFlag},
		{name: "repeatable flag", args: []string{"item", "list", "-l", "b", "-R", "a/b", "--label=a"}, want: []string{"item", "list", "--repo", "a/b", "--label", "b", "--label", "a"}},
		{name: "canonical order", args: []string{"item", "list", "--sort", "asc", "-n", "3", "-A", "--repo", "a/b"}, want: []string{"item", "list", "--repo", "a/b", "--all", "--count", "3", "--sort", "asc"}},
		{name: "flag missing its value", args: []string{"item", "list", "-R", "a/b", "--count"}, reason: grammar.MissingArgument},
	})
}

func TestReasonCodes(t *testing.T) {
	runCases(t, []parseCase{
		{name: "unknown_command", args: []string{"thing", "list"}, reason: grammar.UnknownCommand},
		{name: "unknown_command when empty", args: nil, reason: grammar.UnknownCommand},
		{name: "unknown_flag", args: []string{"item", "list", "-R", "a/b", "--hostname", "x"}, reason: grammar.UnknownFlag},
		{name: "forbidden_flag", args: []string{"item", "list", "-R", "a/b", "--web"}, reason: grammar.ForbiddenFlag},
		{name: "forbidden_flag short", args: []string{"item", "list", "-R", "a/b", "-w"}, reason: grammar.ForbiddenFlag},
		{name: "forbidden_flag even =false", args: []string{"item", "list", "-R", "a/b", "--web=false"}, reason: grammar.ForbiddenFlag},
		{name: "gateway_only flag", args: []string{"item", "list", "-R", "a/b", "--host", "x"}, reason: grammar.ForbiddenFlag},
		{name: "repeated_flag", args: []string{"item", "list", "-R", "a/b", "--count", "1", "-n", "1"}, reason: grammar.RepeatedFlag},
		{name: "repeated bool", args: []string{"item", "list", "-R", "a/b", "-A", "--all"}, reason: grammar.RepeatedFlag},
		{name: "unexpected_argument", args: []string{"item", "list", "-R", "a/b", "extra"}, reason: grammar.UnexpectedArgument},
		{name: "unexpected_argument on a bare command", args: []string{"item", "frob"}, reason: grammar.UnexpectedArgument},
		{name: "missing_argument", args: []string{"item", "show"}, reason: grammar.MissingArgument},
		{name: "bad_format int", args: []string{"item", "list", "-R", "a/b", "-n", "two"}, reason: grammar.BadFormat},
		{name: "bad_format int plus sign", args: []string{"item", "list", "-R", "a/b", "-n", "+2"}, reason: grammar.BadFormat},
		{name: "bad_format enum", args: []string{"item", "list", "-R", "a/b", "--sort", "ASC"}, reason: grammar.BadFormat},
		{name: "bad_format date", args: []string{"item", "list", "-R", "a/b", "--since", "28/11/2026"}, reason: grammar.BadFormat},
		{name: "bad_format empty", args: []string{"item", "list", "-R", "a/b", "--label", ""}, reason: grammar.BadFormat},
		{name: "bad_format control character", args: []string{"item", "list", "-R", "a/b", "--label", "a\nb"}, reason: grammar.BadFormat},
		{name: "bad_format positional", args: []string{"item", "show", "x"}, reason: grammar.BadFormat},
		{name: "out_of_range max", args: []string{"item", "list", "-R", "a/b", "-n", "11"}, reason: grammar.OutOfRange},
		{name: "out_of_range min", args: []string{"item", "list", "-R", "a/b", "-n", "0"}, reason: grammar.OutOfRange},
		{name: "out_of_range max_length", args: []string{"item", "list", "-R", "a/b", "--name", "abcdef"}, reason: grammar.OutOfRange},
		{name: "out_of_range overall length", args: []string{"item", "list", "-R", "a/b", "--label", strings.Repeat("x", grammar.MaxValueLength+1)}, reason: grammar.OutOfRange},
		{name: "out_of_range positional", args: []string{"item", "show", "0"}, reason: grammar.OutOfRange},
		{name: "target_missing", args: []string{"item", "list"}, reason: grammar.TargetMissing},
		{name: "two targets", args: []string{"item", "list", "-R", "a/b", "-g", "grp"}, reason: grammar.UnexpectedArgument},
	})
}

func TestValues(t *testing.T) {
	runCases(t, []parseCase{
		{name: "int canonical", args: []string{"item", "list", "-R", "a/b", "-n", "007"}, want: []string{"item", "list", "--repo", "a/b", "--count", "7"}},
		{name: "max_length counts characters", args: []string{"item", "list", "-R", "a/b", "--name", "ééééé"}, want: []string{"item", "list", "--repo", "a/b", "--name", "ééééé"}},
		{name: "date", args: []string{"item", "list", "-R", "a/b", "--since", "2026-11-28"}, want: []string{"item", "list", "--repo", "a/b", "--since", "2026-11-28"}},
		{name: "timestamp", args: []string{"item", "list", "-R", "a/b", "--since", "2026-11-28T10:00:00-05:00"}, want: []string{"item", "list", "--repo", "a/b", "--since", "2026-11-28T10:00:00-05:00"}},
		{name: "group target", args: []string{"item", "list", "-g", "grp/sub"}, want: []string{"item", "list", "--group", "grp/sub"}},
		{name: "longest command match", args: []string{"item"}, want: []string{"item"}},
		{name: "two arguments", args: []string{"item", "show", "5", "note"}, want: []string{"item", "show", "5", "note"}},
	})
}

func TestHints(t *testing.T) {
	remote := map[string]string{"git_remote": "a/b"}
	both := map[string]string{"git_remote": "a/b", "git_branch": "main"}
	runCases(t, []parseCase{
		{name: "target from hint is injected as a flag", args: []string{"item", "list"}, hints: remote, want: []string{"item", "list", "--repo", "a/b"}},
		{name: "flag beats hint", args: []string{"item", "list", "-R", "c/d"}, hints: remote, want: []string{"item", "list", "--repo", "c/d"}},
		{name: "group flag beats hint", args: []string{"item", "list", "-g", "grp"}, hints: remote, want: []string{"item", "list", "--group", "grp"}},
		{name: "hostile hint", args: []string{"item", "list"}, hints: map[string]string{"git_remote": "../x/y"}, reason: grammar.BadFormat},
		{name: "hint as URL", args: []string{"item", "list"}, hints: map[string]string{"git_remote": "https://h/a/b"}, reason: grammar.BadFormat},
		{name: "empty hint", args: []string{"item", "list"}, hints: map[string]string{"git_remote": ""}, reason: grammar.BadFormat},
		{name: "target from hint is injected as an argument", args: []string{"item", "view"}, hints: both, want: []string{"item", "view", "a/b", "--branch", "main"}},
		{name: "default from hint", args: []string{"item", "view", "c/d"}, hints: both, want: []string{"item", "view", "c/d", "--branch", "main"}},
		{name: "given value beats default hint", args: []string{"item", "view", "c/d", "--branch", "dev"}, hints: both, want: []string{"item", "view", "c/d", "--branch", "dev"}},
		{name: "missing default hint is refused", args: []string{"item", "view", "c/d"}, hints: remote, reason: grammar.MissingArgument},
		{name: "default hint with a control character", args: []string{"item", "view", "c/d"}, hints: map[string]string{"git_branch": "a\tb"}, reason: grammar.BadFormat},
		{name: "default hint that looks like a flag", args: []string{"item", "view", "c/d"}, hints: map[string]string{"git_branch": "--force"}, want: []string{"item", "view", "c/d", "--branch=--force"}},
		{name: "argument hint that looks like a flag", args: []string{"item", "view", "--branch", "x"}, hints: map[string]string{"git_remote": "-a/b"}, reason: grammar.BadFormat},
	})
}

func TestRequestShape(t *testing.T) {
	g := demoGrammar(t)
	req, err := grammar.Parse(g, []string{"item", "list", "-l", "x", "-l", "y", "-n", "4", "-A"}, map[string]string{"git_remote": "a/b"})
	if err != nil {
		t.Fatal(err)
	}
	if req.Command != "item list" || req.Operation != "read" || req.Risk != "low" {
		t.Errorf("command fields: %+v", req)
	}
	if req.Target == nil || req.Target.Kind != "repository" || req.Target.Value != "a/b" || req.Target.Source != "hint:git_remote" {
		t.Errorf("target: %+v", req.Target)
	}
	if req.Flags["--count"] != 4 || req.Flags["--all"] != true || req.Flags["--repo"] != "a/b" {
		t.Errorf("typed flags: %#v", req.Flags)
	}
	if labels, ok := req.Flags["--label"].([]any); !ok || len(labels) != 2 || labels[0] != "x" || labels[1] != "y" {
		t.Errorf("repeatable flag: %#v", req.Flags["--label"])
	}
}

func TestRefusalListsAcceptedFlags(t *testing.T) {
	g := demoGrammar(t)
	_, err := grammar.Parse(g, []string{"item", "list", "--nope"}, nil)
	var ref *grammar.Refusal
	if !errors.As(err, &ref) {
		t.Fatal("want a refusal")
	}
	all := strings.Join(ref.Accepts.Flags, "\n")
	if !strings.Contains(all, "--repo, -R <string>") || !strings.Contains(all, "--sort <asc|desc>") {
		t.Errorf("accepted flags missing:\n%s", all)
	}
	if strings.Contains(all, "--web") || strings.Contains(all, "--host") {
		t.Errorf("forbidden or gateway-only flag listed:\n%s", all)
	}
	_, err = grammar.Parse(g, []string{"nothing"}, nil)
	if !errors.As(err, &ref) || len(ref.Accepts.Commands) != 4 {
		t.Errorf("unknown command should list the commands: %v", ref)
	}
}

func TestFormatsHaveCheckers(t *testing.T) {
	for _, f := range pack.Formats {
		if !grammar.HasFormat(f) {
			t.Errorf("format %q has no checker", f)
		}
	}
}

func TestPathFormats(t *testing.T) {
	tests := []struct {
		v              string
		project, group bool
	}{
		{"group/project", true, true},
		{"group/sub/project", true, true},
		{"g_1/p.2-x", true, true},
		{"group", false, true},
		{"", false, false},
		{"/group/project", false, false},
		{"group/project/", false, false},
		{"group//project", false, false},
		{"../other/project", false, false},
		{"group/../project", false, false},
		{"group/./project", false, false},
		{"./group", false, false},
		{"-group/project", false, false},
		{"group/-project", false, false},
		{"https://other.example/group/project", false, false},
		{"git@host:group/project", false, false},
		{"group/pro ject", false, false},
		{`group\project`, false, false},
		{"group/proj%2e", false, false},
		{"grüp/project", false, false},
	}
	for _, tc := range tests {
		if got := grammar.CheckFormat("project-path", tc.v); got != tc.project {
			t.Errorf("project-path %q: got %v", tc.v, got)
		}
		if got := grammar.CheckFormat("group-path", tc.v); got != tc.group {
			t.Errorf("group-path %q: got %v", tc.v, got)
		}
	}
}

func TestDates(t *testing.T) {
	good := []string{"2026-11-28", "2024-02-29", "2026-11-28T10:00:00Z", "2026-11-28T10:00:00.5-05:00"}
	bad := []string{"2026-13-01", "2025-02-29", "2026-11-28T10:00:00", "2026-11-28 10:00:00Z", "26-11-28", "2026-11-28T25:00:00Z", "now", "2026-11-28Z"}
	for _, v := range good {
		if !grammar.IsDate(v) {
			t.Errorf("%q should be a date", v)
		}
	}
	for _, v := range bad {
		if grammar.IsDate(v) {
			t.Errorf("%q should not be a date", v)
		}
	}
}
