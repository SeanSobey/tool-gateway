package grammar_test

// Backend templates (decision D138): glab's repo tree, repo file and
// repo search-code run one fixed glab api GET endpoint each, filled from
// typed, checked values, each percent-encoded once.

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/pflag"

	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/pack"
)

// glabPlaceholderRE is glab v1.115.0's own placeholder pattern
// (internal/commands/api/api.go, placeholderRE): glab api replaces every
// match in the endpoint, the query string included, with a value from the
// git repository of its working folder.
var glabPlaceholderRE = regexp.MustCompile(`:(group/:namespace/:repo|namespace/:repo|fullpath|id|user|username|group|namespace|repo|branch)\b`)

// templateValue is the value a request gives a template placeholder, as
// the template places it: a flag's last value (a bool only when true) or an
// argument's.
func templateValue(cmd *pack.Command, req *grammar.Request, name string) (string, bool) {
	f, a := cmd.TemplateValue(name)
	switch {
	case f != nil:
		vals := req.Values[f.Long]
		if len(vals) == 0 || (f.Type == pack.TypeBool && vals[len(vals)-1] != "true") {
			return "", false
		}
		return vals[len(vals)-1], true
	case a != nil:
		v, ok := req.Arguments[a.Name]
		return v, ok
	}
	return "", false
}

// endpointProblem checks a templated command's rebuilt list against its
// template and the request's values, the way glab api v1.115.0 reads it
// (internal/commands/api/http.go, httpRequest): an endpoint holding "://"
// is used as the whole URL, anything else is put after the host's
// /api/v4/ and parsed with net/url. The list must be the fixed words and one
// endpoint; the endpoint must hold no "://" and nothing glab's placeholder
// pattern matches; parsed, it must stay on the host, its path must have
// exactly the template's segments, each, decoded once, the fixed text or
// the request's value, and its query exactly the parameters that have a
// value, in order, each decoded once to it. "" when all hold.
func endpointProblem(cmd *pack.Command, req *grammar.Request) string {
	t := cmd.Backend
	b := req.BackendArgs
	if len(b) != len(t.Args)+1 || !slices.Equal(b[:len(t.Args)], t.Args) {
		return fmt.Sprintf("rebuilt list %q is not the template's words and one endpoint", b)
	}
	endpoint := b[len(b)-1]
	switch {
	case strings.Contains(endpoint, "://"):
		return fmt.Sprintf("endpoint %q holds ://, which glab api takes as a whole URL", endpoint)
	case glabPlaceholderRE.MatchString(endpoint):
		return fmt.Sprintf("endpoint %q holds a glab api placeholder", endpoint)
	case endpoint == "graphql" || strings.HasPrefix(endpoint, "/") || strings.HasPrefix(endpoint, "-"):
		return fmt.Sprintf("endpoint %q is not a fixed path", endpoint)
	}
	for _, r := range endpoint {
		if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || strings.ContainsRune("-._~%/?&=", r)) {
			return fmt.Sprintf("endpoint %q holds %q", endpoint, r)
		}
	}
	const base = "https://gitlab.example.test/api/v4/"
	u, err := url.Parse(base + endpoint)
	if err != nil {
		return fmt.Sprintf("endpoint %q: %v", endpoint, err)
	}
	if u.Scheme != "https" || u.Host != "gitlab.example.test" || u.User != nil || u.Fragment != "" {
		return fmt.Sprintf("endpoint %q leaves the host: %s", endpoint, u)
	}
	raw := strings.TrimPrefix(u.EscapedPath(), "/api/v4/")
	segs := strings.Split(raw, "/")
	if len(segs) != len(t.Endpoint) {
		return fmt.Sprintf("endpoint %q has %d segments, the template %d", endpoint, len(segs), len(t.Endpoint))
	}
	for i, s := range t.Endpoint {
		got, err := url.PathUnescape(segs[i])
		if err != nil {
			return fmt.Sprintf("endpoint %q segment %d: %v", endpoint, i, err)
		}
		want := s
		if name, ok := pack.TemplatePlaceholder(s); ok {
			if want, ok = templateValue(cmd, req, name); !ok {
				return fmt.Sprintf("endpoint %q: segment %s has no value", endpoint, s)
			}
		}
		if got != want {
			return fmt.Sprintf("endpoint %q segment %d decodes to %q, want %q", endpoint, i, got, want)
		}
	}
	var wantNames, gotNames []string
	wantVals := map[string]string{}
	for _, q := range t.Query {
		v := q.Value
		if name, ok := pack.TemplatePlaceholder(v); ok {
			if v, ok = templateValue(cmd, req, name); !ok {
				continue
			}
		}
		wantNames = append(wantNames, q.Name)
		wantVals[q.Name] = v
	}
	if u.RawQuery != "" {
		for _, pair := range strings.Split(u.RawQuery, "&") {
			k, v, ok := strings.Cut(pair, "=")
			if !ok {
				return fmt.Sprintf("endpoint %q: parameter %q has no value", endpoint, pair)
			}
			got, err := url.QueryUnescape(v)
			if err != nil {
				return fmt.Sprintf("endpoint %q: %v", endpoint, err)
			}
			if got != wantVals[k] {
				return fmt.Sprintf("endpoint %q: %s decodes to %q, want %q", endpoint, k, got, wantVals[k])
			}
			gotNames = append(gotNames, k)
		}
	}
	if !slices.Equal(gotNames, wantNames) {
		return fmt.Sprintf("endpoint %q has parameters %q, want %q", endpoint, gotNames, wantNames)
	}
	// What Go's url package (glab's) reads back is the same.
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(q) != len(wantNames) {
		return fmt.Sprintf("endpoint %q: url.ParseQuery %v %v", endpoint, q, err)
	}
	for k, v := range wantVals {
		if len(q[k]) != 1 || q[k][0] != v {
			return fmt.Sprintf("endpoint %q: url.ParseQuery gives %s=%q, want %q", endpoint, k, q[k], v)
		}
	}
	return ""
}

// apiFlagSet is glab api's own flag set at v1.115.0 (NewCmdApi in
// internal/commands/api/api.go), for the pflag differential check of a
// templated command's rebuilt list.
func apiFlagSet() *pflag.FlagSet {
	fs := pflag.NewFlagSet("api", pflag.ContinueOnError)
	fs.SetOutput(discard{})
	fs.String("hostname", "", "")
	fs.StringP("method", "X", "GET", "")
	fs.StringArrayP("field", "F", nil, "")
	fs.StringArrayP("raw-field", "f", nil, "")
	fs.StringArray("form", nil, "")
	fs.StringArrayP("header", "H", nil, "")
	fs.BoolP("include", "i", false, "")
	fs.Bool("paginate", false, "")
	fs.String("input", "", "")
	fs.Bool("silent", false, "")
	fs.String("output", "json", "")
	// The hidden repository override glab's root adds to every command.
	fs.StringP("repo", "R", "", "")
	return fs
}

// compareTemplate is compare for a templated command (D138): pflag parses
// the list after its first word (the backend's command word, api) with glab
// api's flags and must see --method GET, no other flag, and the endpoint as
// the one positional; the endpoint must decode to the request's values.
func compareTemplate(t *testing.T, name string, cmd *pack.Command, req *grammar.Request) {
	t.Helper()
	if p := endpointProblem(cmd, req); p != "" {
		t.Errorf("%s: %s", name, p)
		return
	}
	fs := apiFlagSet()
	if err := fs.Parse(req.BackendArgs[1:]); err != nil {
		t.Errorf("DISAGREE %s: pflag refuses %q: %v", name, req.BackendArgs, err)
		return
	}
	var set []string
	fs.Visit(func(f *pflag.Flag) { set = append(set, f.Name+"="+f.Value.String()) })
	if !slices.Equal(set, []string{"method=GET"}) || !slices.Equal(fs.Args(), req.BackendArgs[len(req.BackendArgs)-1:]) {
		t.Errorf("DISAGREE %s: rebuilt %q, pflag sees flags %q and positionals %q", name, req.BackendArgs, set, fs.Args())
	}
}

// TestTemplateFormats: git-ref and repo-path, with their bounds and the
// hostile values of the glab reads map.
func TestTemplateFormats(t *testing.T) {
	for _, c := range []struct {
		format, v string
		ok        bool
	}{
		{"git-ref", "main", true},
		{"git-ref", "feature/x-1_2", true},
		{"git-ref", "v1.2.3", true},
		{"git-ref", "release/1.0+build", true},
		{"git-ref", "0123456789abcdef0123456789abcdef01234567", true},
		{"git-ref", "_private", true},
		{"git-ref", strings.Repeat("a", 255), true},
		{"git-ref", strings.Repeat("a", 256), false},
		{"git-ref", "..", false},
		{"git-ref", "a..b", false},
		{"git-ref", "a/../b", false},
		{"git-ref", "./a", false},
		{"git-ref", "a/.b", false},
		{"git-ref", ".a", false},
		{"git-ref", "a.", false},
		{"git-ref", "a/", false},
		{"git-ref", "/a", false},
		{"git-ref", "a//b", false},
		{"git-ref", "-a", false},
		{"git-ref", "a.lock", false},
		{"git-ref", "a.lock/b", false},
		{"git-ref", "%2e%2e", false},
		{"git-ref", "a%2Fb", false},
		{"git-ref", "a?b", false},
		{"git-ref", "a#b", false},
		{"git-ref", "a&b", false},
		{"git-ref", "a=b", false},
		{"git-ref", ":branch", false},
		{"git-ref", "a:b", false},
		{"git-ref", `a\b`, false},
		{"git-ref", "a b", false},
		{"git-ref", "a@b", false},
		{"git-ref", "a~1", false},
		{"git-ref", "a^", false},
		{"git-ref", "über", false},
		{"git-ref", "https://other.example/x", false},
		{"git-ref", "", false},
		{"repo-path", "README.md", true},
		{"repo-path", "src/lib/a.go", true},
		{"repo-path", "docs/read me/über.md", true},
		{"repo-path", ".gitlab-ci.yml", true},
		{"repo-path", "a/.hidden/b", true},
		{"repo-path", "a...b", true},
		{"repo-path", "a-b/-c", true},
		{"repo-path", "a+b=c,d(1)[2]{3}@~!$'*;", true},
		{"repo-path", strings.Repeat("a", 1024), true},
		{"repo-path", strings.Repeat("ü", 512), true},
		{"repo-path", strings.Repeat("ü", 513), false},
		{"repo-path", strings.Repeat("a", 1025), false},
		{"repo-path", "..", false},
		{"repo-path", ".", false},
		{"repo-path", "a/../b", false},
		{"repo-path", "a/./b", false},
		{"repo-path", "a/..", false},
		{"repo-path", "/a", false},
		{"repo-path", "a/", false},
		{"repo-path", "a//b", false},
		{"repo-path", "-a", false},
		{"repo-path", "%2e%2e", false},
		{"repo-path", "a%2Fb", false},
		{"repo-path", "a?b", false},
		{"repo-path", "a#b", false},
		{"repo-path", "a&b", false},
		{"repo-path", ":fullpath", false},
		{"repo-path", "a:b", false},
		{"repo-path", `a\b`, false},
		{"repo-path", "https://other.example/x", false},
		{"repo-path", "", false},
	} {
		if got := grammar.CheckFormat(c.format, c.v); got != c.ok {
			t.Errorf("%s %q: %t, want %t", c.format, c.v, got, c.ok)
		}
	}
}

// TestEncodeComponent: every byte but the unreserved characters becomes
// %XX, and one decode gives the value back, for every byte value.
func TestEncodeComponent(t *testing.T) {
	for v, want := range map[string]string{
		"group/project":    "group%2Fproject",
		"a b+c":            "a%20b%2Bc",
		":fullpath":        "%3Afullpath",
		"%2e%2e":           "%252e%252e",
		"a?b=c&d#e":        "a%3Fb%3Dc%26d%23e",
		"https://x.test/y": "https%3A%2F%2Fx.test%2Fy",
		"AZaz09-._~":       "AZaz09-._~",
		"ü":                "%C3%BC",
		`a\b`:              "a%5Cb",
	} {
		if got := grammar.EncodeComponent(v); got != want {
			t.Errorf("EncodeComponent(%q) = %q, want %q", v, got, want)
		}
	}
	var all strings.Builder
	for b := 0; b < 256; b++ {
		all.WriteByte(byte(b))
	}
	enc := grammar.EncodeComponent(all.String())
	for _, r := range enc {
		if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || strings.ContainsRune("-._~%", r)) {
			t.Fatalf("encoded text holds %q", r)
		}
	}
	for _, dec := range []func(string) (string, error){url.PathUnescape, url.QueryUnescape} {
		if got, err := dec(enc); err != nil || got != all.String() {
			t.Errorf("one decode does not give the bytes back: %v", err)
		}
	}
}

// TestTemplateRebuild: the exact list each templated glab command runs,
// checked against the template and glab api's reading of it; a list rebuilt
// after an argument constraint changed a value carries the new value,
// encoded once; and every hostile value a caller can get past the grammar
// stays inside one parameter.
func TestTemplateRebuild(t *testing.T) {
	_, g := loadPack(t, "glab")
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"repo", "tree", "-R", "group/sub/project"}, "projects/group%2Fsub%2Fproject/repository/tree"},
		{[]string{"repo", "tree", "a b/c", "-R", "group/project", "--ref", "feature/x", "--recursive", "-P", "100", "-p", "7"},
			"projects/group%2Fproject/repository/tree?ref=feature%2Fx&path=a%20b%2Fc&recursive=true&page=7&per_page=100"},
		{[]string{"repo", "tree", "-R", "group/project", "--recursive=false", "--per-page", "007"}, "projects/group%2Fproject/repository/tree?per_page=7"},
		{[]string{"repo", "file", "src/main.go", "-R", "group/project"}, "projects/group%2Fproject/repository/files/src%2Fmain.go/raw"},
		{[]string{"repo", "file", ".gitlab-ci.yml", "-R", "group/project", "-r", "v1"}, "projects/group%2Fproject/repository/files/.gitlab-ci.yml/raw?ref=v1"},
		{[]string{"repo", "search-code", "-R", "group/project", "-s", "a b"}, "projects/group%2Fproject/search?scope=blobs&search=a%20b"},
	} {
		req, err := grammar.Parse(g, c.args, nil)
		if err != nil {
			t.Errorf("%q: %v", c.args, err)
			continue
		}
		want := []string{"api", "--method", "GET", c.want}
		if !slices.Equal(req.BackendArgs, want) {
			t.Errorf("%q: rebuilt %q, want %q", c.args, req.BackendArgs, want)
		}
		if p := endpointProblem(g.FindCommand(req.Command), req); p != "" {
			t.Errorf("%q: %s", c.args, p)
		}
		if pos, err := grammar.FreeFormPositions(g.FindCommand(req.Command), req); err != nil || pos != nil {
			t.Errorf("%q: free-form positions %v %v", c.args, pos, err)
		}
	}

	// A constraint that fixes the ref and fills per_page: the rebuild
	// carries them, encoded once.
	req, err := grammar.Parse(g, []string{"repo", "search-code", "-R", "group/project", "-s", "x", "--ref", "main"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	cmd := g.FindCommand("repo search-code")
	vals := map[string][]string{}
	for k, v := range req.Values {
		vals[k] = v
	}
	vals["--ref"] = []string{"release/2"}
	vals["--per-page"] = []string{"10"}
	got, err := grammar.Rebuild(cmd, vals, req.Arguments)
	if want := "projects/group%2Fproject/search?scope=blobs&search=x&ref=release%2F2&per_page=10"; err != nil || len(got) != 4 || got[3] != want {
		t.Errorf("rebuild after a constraint: %q %v, want %q", got, err, want)
	}
	// A value a constraint sets is checked as the parser checks it.
	vals["--ref"] = []string{"../other"}
	if _, err := grammar.Rebuild(cmd, vals, req.Arguments); err == nil {
		t.Error("a constraint's ref ../other was rebuilt")
	}
	// The target placeholder can never be left empty, even past the parser.
	delete(vals, "--ref")
	delete(vals, "--repo")
	if _, err := grammar.Rebuild(cmd, vals, req.Arguments); err == nil {
		t.Error("a list with no project was rebuilt")
	}

	// Hostile search texts are accepted as one value and stay one value.
	for _, s := range []string{":fullpath", ":id/:branch", "x/../../users", "?private_token=x", "&scope=projects", "#frag", "%2F%2e%2e",
		"https://other.example/", "--method=POST", "-X", "a=b&c=d", "a+b", "\\..\\", "x" + string(rune(0x00A0)) + "y", string([]rune{0x05E9, 0x05DC, 0x05D5, 0x05DD}), strings.Repeat("é", 200)} {
		req, err := grammar.Parse(g, []string{"repo", "search-code", "-R", "group/project", "--search=" + s}, nil)
		if err != nil {
			t.Errorf("search %q refused: %v", s, err)
			continue
		}
		if p := endpointProblem(cmd, req); p != "" {
			t.Errorf("search %q: %s", s, p)
		}
	}
}

// TestTemplateHostile: values the grammar refuses before any template is
// filled: hostile refs and paths, projects outside the format, api flags,
// and over-long values.
func TestTemplateHostile(t *testing.T) {
	_, g := loadPack(t, "glab")
	bidi := []rune{0x061C, 0x200E, 0x200F, 0x202A, 0x202B, 0x202C, 0x202D, 0x202E, 0x2066, 0x2067, 0x2068, 0x2069}
	hostile := []string{"..", "a/../b", "%2e%2e", "a%2Fb", "a?b", "a#b", "a&b", ":fullpath", ":id", ":branch", "-a", "/a", `a\b`,
		"https://other.example/x", "a\x00b", "a\nb", "a\x1b[2Jb"}
	for _, r := range bidi {
		hostile = append(hostile, "a"+string(r)+"b")
	}
	for _, v := range hostile {
		for _, args := range [][]string{
			{"repo", "tree", "-R", "group/project", "--ref", v},
			{"repo", "tree", "-R", "group/project", "--ref=" + v},
			{"repo", "file", "README.md", "-R", "group/project", "--ref", v},
			{"repo", "search-code", "-R", "group/project", "-s", "x", "-r", v},
			{"repo", "file", "-R", "group/project", "--", v},
			{"repo", "tree", "-R", "group/project", "--", v},
			{"repo", "tree", "-R", v},
			{"repo", "file", "README.md", "-R", v},
			// D156's templates.
			{"repo", "commits", "-R", "group/project", "--ref", v},
			{"repo", "commits", "-R", "group/project", "--path=" + v},
			{"repo", "commit", "-R", "group/project", "--", v},
			{"repo", "commit-diff", "-R", "group/project", "--", v},
			{"repo", "commit-mrs", "-R", "group/project", "--", v},
			{"repo", "compare", "-R", "group/project", "--from", v, "--to", "main"},
			{"repo", "compare", "-R", "group/project", "--from", "main", "--to=" + v},
			{"repo", "commits", "-R", v},
			{"ci", "test-report", "12", "-R", v},
		} {
			_, err := grammar.Parse(g, args, nil)
			var ref *grammar.Refusal
			if !errors.As(err, &ref) || ref.Reason != grammar.BadFormat {
				t.Errorf("%q: %v, want bad_format", args, err)
			}
		}
		_, err := grammar.Parse(g, []string{"repo", "file", "README.md"}, map[string]string{"git_remote": v})
		var ref *grammar.Refusal
		if !errors.As(err, &ref) || ref.Reason != grammar.BadFormat {
			t.Errorf("git remote hint %q: %v", v, err)
		}
	}
	// D138: a path with a Unicode format character, or a character
	// that reads as a slash, a backslash or a dot, is refused; the same
	// characters elsewhere in a file name are what the format is about.
	for _, r := range []rune{0x00AD, 0x200B, 0x200C, 0x200D, 0x2060, 0x2061, 0x2064, 0xFEFF, 0x180E, 0xFFF9,
		0x2215, 0x2044, 0xFF0F, 0x29F8, 0x2571, 0xFF3C, 0x29F5, 0x29F9, 0xFE68, 0x2024, 0x2025, 0xFF0E, 0x3002, 0xFE52, 0xFF61} {
		for _, v := range []string{"src" + string(r) + "main.go", "a/" + string(r) + "/b", string(r) + string(r)} {
			for _, args := range [][]string{
				{"repo", "file", v, "-R", "group/project"},
				{"repo", "tree", v, "-R", "group/project"},
			} {
				_, err := grammar.Parse(g, args, nil)
				var ref *grammar.Refusal
				if !errors.As(err, &ref) || ref.Reason != grammar.BadFormat {
					t.Errorf("U+%04X in %q: %v, want bad_format", r, args, err)
				}
			}
		}
	}
	for _, c := range []struct {
		args   []string
		reason string
	}{
		{[]string{"repo", "tree", "-R", "group/project", "--ref", strings.Repeat("a", 256)}, grammar.BadFormat},
		{[]string{"repo", "file", strings.Repeat("a", 1025), "-R", "group/project"}, grammar.BadFormat},
		{[]string{"repo", "file", strings.Repeat(string(rune(0x00FC)), 513), "-R", "group/project"}, grammar.BadFormat},
		// Each value within its bound, the encoded endpoint above 4096 bytes.
		{[]string{"repo", "file", "a" + strings.Repeat(" ", 1022) + "b", "-R", "group/" + strings.Repeat("p", 1100), "--ref", strings.Repeat("a+", 127) + "a"}, grammar.OutOfRange},
		{[]string{"repo", "search-code", "-R", "group/project", "-s", strings.Repeat("a", 201)}, grammar.OutOfRange},
		{[]string{"repo", "search-code", "-R", "group/project", "-s", strings.Repeat("a", 5000)}, grammar.OutOfRange},
		{[]string{"repo", "tree", "-R", "group/project", "-P", "101"}, grammar.OutOfRange},
		{[]string{"api", "projects/group%2Fproject/repository/tree"}, grammar.UnknownCommand},
		{[]string{"repo", "api", "-R", "group/project"}, grammar.UnknownCommand},
	} {
		_, err := grammar.Parse(g, c.args, nil)
		var ref *grammar.Refusal
		if !errors.As(err, &ref) || ref.Reason != c.reason {
			t.Errorf("%.60q: %v, want %s", c.args, err, c.reason)
		}
	}
	// Every glab api flag, in every form, on every templated command, after
	// a list the command accepts (its required values, D156's seven too).
	required := map[string][]string{
		"repo file":        {"README.md"},
		"repo search-code": {"-s", "x"},
		"repo commit":      {"abc123"},
		"repo commit-diff": {"abc123"},
		"repo commit-mrs":  {"abc123"},
		"repo compare":     {"--from", "main", "--to", "feature/x"},
		"ci test-summary":  {"12"},
		"ci test-report":   {"12"},
	}
	api := apiFlagSet()
	for _, cmd := range g.Commands {
		if cmd.Backend == nil {
			continue
		}
		base := append(append(strings.Fields(cmd.Path), "-R", "group/project"), required[cmd.Path]...)
		if _, err := grammar.Parse(g, base, nil); err != nil {
			t.Errorf("%q: %v; the probes below need a list the command accepts", base, err)
			continue
		}
		api.VisitAll(func(f *pflag.Flag) {
			if f.Name == "repo" {
				return // the command's own --repo, the target
			}
			forms := [][]string{{"--" + f.Name, "x"}, {"--" + f.Name + "=x"}, {"--" + f.Name}}
			if f.Shorthand != "" {
				forms = append(forms, []string{"-" + f.Shorthand, "x"}, []string{"-" + f.Shorthand})
			}
			for _, form := range forms {
				args := append(append([]string(nil), base...), form...)
				_, err := grammar.Parse(g, args, nil)
				var ref *grammar.Refusal
				if !errors.As(err, &ref) || ref.Reason != grammar.UnknownFlag {
					t.Errorf("%q: %v, want unknown_flag", args, err)
				}
			}
		})
	}
}
