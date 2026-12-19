package grammar_test

// A differential check of tg's parser against spf13/pflag, the flag parser
// that cobra, and so glab, uses (decision D57). pflag is a test-only
// dependency, pinned to the version glab 1.x pins (v1.0.10); it never
// reaches the tg binary (TestPflagIsTestOnly in cmd/tg).
//
// For every command of a cobra pack's grammar, a pflag.FlagSet is built from
// the grammar's flags. Every argument list tg accepts and rebuilds, from the
// pack's own test cases and from generated ones, is parsed by pflag the way
// the backend would parse it: pflag must accept it and see the same flag
// values and positionals that tg's parse result says. Then the forms tg
// refuses on purpose are checked to be refused, and what pflag would have
// done with them is logged, as the record of why tg is stricter.
//
// A command with a backend template (D138: glab's repo tree, repo file and
// repo search-code) is adapted, not left out: its rebuilt list is glab api's,
// so pflag parses it with glab api's own flags (apiFlagSet, template_test.go)
// and must see --method GET and nothing else set, and the endpoint as the
// one positional, which must decode once to the request's values.
//
// A write (D146: glab mr create) is compared like any command, with the
// flags the gateway adds (added_flags: --head from --repo, --yes) in the
// FlagSet as glab declares them, and in tg's view with the values the
// gateway gives them; and with the flags glab declares as string slices
// (mr create's --label, --assignee and --reviewer, which pflag splits at
// commas) as slices, so a comma tg let through would show as a
// disagreement.

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/pflag"

	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/packtest"
)

// cobraPacks are the packs whose backend parses its flags with cobra and
// pflag: glab, and gcx (its listing types every flag the
// cobra way). sf (oclif), twg, rd (picocli) and m365 are not.
var cobraPacks = []string{"glab", "gcx"}

func loadPack(t *testing.T, id string) (*pack.Pack, *pack.Grammar) {
	t.Helper()
	p, err := pack.Load(filepath.Join("..", "..", "packs", id))
	if err != nil {
		t.Fatal(err)
	}
	g, err := p.Grammar()
	if err != nil {
		t.Fatal(err)
	}
	return p, g
}

// flagSet builds the FlagSet a cobra backend would have for a command: every
// flag of the grammar, forbidden and gateway-only ones included (they exist
// in the CLI), and the flags the gateway adds (a bare one a bool, one with a
// value a string). Repeatable flags are string arrays, which keep each value
// whole, except those glab is known to declare as string slices
// (sliceFlag); an int is an int, and everything else a string.
func flagSet(cmd *pack.Command) *pflag.FlagSet {
	fs := pflag.NewFlagSet(cmd.Path, pflag.ContinueOnError)
	fs.SetOutput(discard{})
	for _, f := range cmd.AllFlags {
		name, short := strings.TrimPrefix(f.Long, "--"), strings.TrimPrefix(f.Short, "-")
		switch {
		case f.Type == pack.TypeBool:
			fs.BoolP(name, short, false, "")
		case f.Repeatable && sliceFlag(cmd, f):
			fs.StringSliceP(name, short, nil, "")
		case f.Repeatable:
			fs.StringArrayP(name, short, nil, "")
		case f.Type == pack.TypeInt:
			fs.IntP(name, short, 0, "")
		default:
			fs.StringP(name, short, "", "")
		}
	}
	for _, a := range cmd.AddedFlags {
		name, short := strings.TrimPrefix(a.Long, "--"), strings.TrimPrefix(a.Short, "-")
		if a.Value == "" && a.From == "" && a.Setting == "" {
			fs.BoolP(name, short, false, "")
		} else {
			fs.StringP(name, short, "", "")
		}
	}
	return fs
}

// sliceFlag reports whether glab declares a repeatable flag as a string
// slice, which pflag splits at commas (TestPflagSliceSplitsCommas): read
// from glab v1.115.0's mr_create.go for mr create's --label, --assignee and
// --reviewer, which the grammar checks with formats that refuse a comma.
func sliceFlag(cmd *pack.Command, f *pack.Flag) bool {
	return cmd.Path == "mr create" && (f.Format == "gitlab-label" || f.Format == "gitlab-username")
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

// pflagView is what pflag saw: every flag that was set, as text, and the
// positionals.
type pflagView struct {
	Flags map[string][]string
	Args  []string
}

func parseWithPflag(cmd *pack.Command, args []string) (*pflagView, error) {
	fs := flagSet(cmd)
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	v := &pflagView{Flags: map[string][]string{}, Args: fs.Args()}
	fs.Visit(func(f *pflag.Flag) {
		if sv, ok := f.Value.(pflag.SliceValue); ok {
			v.Flags["--"+f.Name] = sv.GetSlice()
			return
		}
		v.Flags["--"+f.Name] = []string{f.Value.String()}
	})
	if v.Args == nil {
		v.Args = []string{}
	}
	return v, nil
}

// tgView is what tg's parse result says the backend receives.
func tgView(cmd *pack.Command, req *grammar.Request) *pflagView {
	v := &pflagView{Flags: map[string][]string{}, Args: []string{}}
	for long, vals := range req.Values {
		f := cmd.FlagByLong(long)
		if f.Type == pack.TypeBool {
			// A false bool is left out of the rebuilt list.
			if vals[0] == "true" {
				v.Flags[long] = []string{"true"}
			}
			continue
		}
		v.Flags[long] = vals
	}
	for _, a := range cmd.Arguments {
		if val, ok := req.Arguments[a.Name]; ok {
			v.Args = append(v.Args, val)
		}
	}
	// The flags the gateway adds: a bare one is a true bool, one with a
	// value has it, and one from a value of the command a copy of that
	// value as tg checked it (--head from --repo).
	for _, a := range cmd.AddedFlags {
		switch {
		case a.From != "":
			if f := cmd.FlagByName(a.From); f != nil {
				v.Flags[a.Long] = req.Values[f.Long]
			} else {
				v.Flags[a.Long] = []string{req.Arguments[a.From]}
			}
		case a.Value != "":
			v.Flags[a.Long] = []string{a.Value}
		case a.Setting == "":
			v.Flags[a.Long] = []string{"true"}
		}
	}
	return v
}

// compare parses one accepted argument list with tg, then the rebuilt list
// with pflag, and reports any difference.
func compare(t *testing.T, g *pack.Grammar, name string, args []string, hints map[string]string) {
	t.Helper()
	req, err := grammar.Parse(g, args, hints)
	if err != nil {
		t.Errorf("%s: tg refused a case meant to be accepted: %v", name, err)
		return
	}
	cmd := g.FindCommand(req.Command)
	if cmd.Backend != nil {
		// A templated command (D138) runs glab api, not its own words:
		// its list is checked against glab api's flags instead.
		compareTemplate(t, name, cmd, req)
		return
	}
	words := len(strings.Fields(cmd.Path))
	if !reflect.DeepEqual(req.BackendArgs[:words], strings.Fields(cmd.Path)) {
		t.Errorf("%s: rebuilt list does not start with the command words: %q", name, req.BackendArgs)
		return
	}
	got, err := parseWithPflag(cmd, req.BackendArgs[words:])
	if err != nil {
		t.Errorf("DISAGREE %s: pflag refuses tg's rebuilt list %q: %v", name, req.BackendArgs, err)
		return
	}
	if want := tgView(cmd, req); !reflect.DeepEqual(got, want) {
		t.Errorf("DISAGREE %s: rebuilt %q\n pflag sees %+v\n tg says    %+v", name, req.BackendArgs, got, want)
	}
}

func TestPflagAgreesOnAcceptedCases(t *testing.T) {
	for _, id := range cobraPacks {
		p, g := loadPack(t, id)
		for _, rel := range p.Tests {
			s, err := packtest.Load(p, rel)
			if err != nil {
				t.Fatal(err)
			}
			n := 0
			for _, c := range s.Cases {
				if c.Expect != "accept" {
					continue
				}
				compare(t, g, id+" "+rel+": "+c.Name, c.Args, c.Hints)
				n++
			}
			if n == 0 {
				t.Errorf("%s %s: no accepted cases", id, rel)
			}
		}
	}
}

// targetArgs returns caller arguments that give a command a valid target,
// and the hints for values that default to one.
func targetArgs(cmd *pack.Command) ([]string, map[string]string) {
	hints := map[string]string{"git_branch": "feature/x"}
	for _, src := range cmd.Target.From {
		kind, name, _ := strings.Cut(src, ":")
		switch kind {
		case "flag":
			f := cmd.FlagByName(name)
			v := "group/project"
			switch f.Format {
			case "group-path":
				v = "group"
			case "grafana-uid":
				v = "prom-uid1"
			}
			return []string{f.Long, v}, hints
		case "argument":
			return nil, map[string]string{"git_remote": "group/project", "git_branch": "feature/x"}
		}
	}
	return nil, hints
}

// valuesFor returns values a flag of this spec accepts, chosen to probe the
// boundaries: a value that looks like a flag, "--", "=" inside, spaces,
// commas, the bounds of an int.
func valuesFor(s *pack.Spec) []string {
	switch s.Type {
	case pack.TypeEnum:
		return s.Values
	case pack.TypeInt:
		var out []string
		lo, hi := -5, 5
		if s.Min != nil {
			lo = *s.Min
		}
		if s.Max != nil {
			hi = *s.Max
		}
		for _, n := range []int{lo, hi} {
			out = append(out, strconv.Itoa(n))
		}
		return append(out, "007")
	case pack.TypeDate:
		return []string{"2026-11-28", "2026-11-28T10:00:00-05:00"}
	}
	switch s.Format {
	case "":
	case "gitlab-username":
		return []string{"jane.doe", "j_smith-2", "a,b"}
	case "gitlab-label":
		return []string{"bug", "needs review", "a.b_c-d/e", "über", "-x", "a,b"}
	case "utc-timestamp":
		// D156: the one form it takes, and a near miss of each kind.
		return []string{"2026-12-01T08:00:00Z", "2026-12-01", "2026-12-01T08:00:00-05:00", "2026-12-01T08:00:00.5Z"}
	default:
		return []string{"group/sub/project", "a.b_c-d/e"}
	}
	out := []string{"plain", "-x", "--", "--web", "-", "a=b", "--repo=other/project", "with space", "a,b", "über", "=", "'quoted'", `back\slash`}
	if s.Content != nil {
		// A description (D149): lines and tabs, a list item, a dash line.
		out = append(out, "two\nlines\n\tand a tab", "- an item\n- another", "-\n--web", "a\r\nb")
	}
	return out
}

func TestPflagAgreesOnGeneratedCases(t *testing.T) {
	for _, id := range cobraPacks {
		_, g := loadPack(t, id)
		n := 0
		probed := map[string]int{} // compared probes by command and flag
		for _, cmd := range g.Commands {
			base, hints := targetArgs(cmd)
			words := strings.Fields(cmd.Path)
			pos := []string{}
			for _, a := range cmd.Arguments {
				if a.Required || a.DefaultFrom == "" {
					if a.Format == "project-path" {
						pos = append(pos, "group/project")
					} else {
						pos = append(pos, "12")
					}
				}
			}
			// The command's required flags (repo search-code's --search, D138), each with a value its spec accepts, so a probe of
			// another flag is not refused for lacking them; left out while
			// the flag itself is probed.
			required := func(probe *pack.Flag) []string {
				var out []string
				for _, f := range cmd.AllFlags {
					if !f.Required || f == probe || f.Target != "" {
						continue
					}
					if f.Type == pack.TypeBool {
						out = append(out, f.Long)
					} else {
						out = append(out, f.Long, valuesFor(&f.Spec)[0])
					}
				}
				return out
			}
			run := func(name string, probe *pack.Flag, extra ...string) {
				args := append(append(append(append(append([]string{}, words...), pos...), base...), required(probe)...), extra...)
				if _, err := grammar.Parse(g, args, hints); err != nil {
					return // only forms tg accepts are compared here
				}
				compare(t, g, fmt.Sprintf("%s %s: %s %q", id, cmd.Path, name, extra), args, hints)
				n++
				if probe != nil {
					probed[cmd.Path+" "+probe.Long]++
				}
			}
			run("target only", nil)
			for _, f := range cmd.AllFlags {
				if f.Forbidden != "" || f.GatewayOnly || f.Target != "" {
					continue
				}
				if f.Type == pack.TypeBool {
					run("bool", f, f.Long)
					run("bool =true", f, f.Long+"=true")
					run("bool =false", f, f.Long+"=false")
					if f.Short != "" {
						run("bool short", f, f.Short)
					}
					continue
				}
				for _, v := range valuesFor(&f.Spec) {
					run("value", f, f.Long, v)
					run("=value", f, f.Long+"="+v)
					if f.Short != "" {
						run("short value", f, f.Short, v)
					}
				}
				if f.Repeatable {
					run("repeated", f, f.Long, "a", f.Long, "-b", f.Long, "c,d")
				}
			}
			// Flags before positionals, and a value after the end of options.
			if len(pos) > 0 {
				args := append(append(append(append([]string{}, words...), base...), required(nil)...), "--")
				args = append(args, pos...)
				if _, err := grammar.Parse(g, args, hints); err == nil {
					compare(t, g, fmt.Sprintf("%s %s: positional after --", id, cmd.Path), args, hints)
					n++
				}
			}
		}
		if n < 100 {
			t.Errorf("%s: only %d generated cases were compared", id, n)
		}
		// Every flag a templated command (D138) or a write (D146) takes
		// reaches the comparison, not only those of commands with no
		// required flag.
		for _, cmd := range g.Commands {
			if cmd.Backend == nil && cmd.Operation != "write" {
				continue
			}
			for _, f := range cmd.AllFlags {
				if f.Target == "" && f.Forbidden == "" && probed[cmd.Path+" "+f.Long] == 0 {
					t.Errorf("%s %s: no generated case of %s was compared", id, cmd.Path, f.Long)
				}
			}
		}
		t.Logf("%s: %d generated cases compared", id, n)
	}
}

// stricterForms are inputs tg refuses on purpose although pflag would read
// them. Each must be refused by tg; what pflag does is logged.
var stricterForms = []struct {
	why  string
	args []string
}{
	{"bundled short bools", []string{"mr", "list", "-R", "group/project", "-Ac"}},
	{"bundled short with a value", []string{"mr", "list", "-AR", "group/project"}},
	{"attached short value", []string{"mr", "list", "-Rgroup/project"}},
	{"short with =", []string{"mr", "list", "-R=group/project"}},
	{"attached short number", []string{"mr", "list", "-R", "group/project", "-P50"}},
	{"forbidden flag set to false", []string{"mr", "view", "12", "--repo", "group/project", "--web=false"}},
	{"forbidden short flag", []string{"mr", "view", "12", "--repo", "group/project", "-w"}},
	{"bool given a word value", []string{"mr", "list", "-R", "group/project", "--all=yes"}},
	{"bool given 1", []string{"mr", "list", "-R", "group/project", "--all=1"}},
	{"non-repeatable flag twice", []string{"mr", "list", "-R", "group/project", "--per-page", "5", "--per-page", "6"}},
	{"bool flag twice", []string{"mr", "list", "-R", "group/project", "--all", "--all"}},
	{"empty value after =", []string{"mr", "list", "-R", "group/project", "--search="}},
	{"negative number below min", []string{"mr", "list", "-R", "group/project", "--per-page", "-1"}},
	{"negative number below min, =", []string{"mr", "list", "-R", "group/project", "--per-page=-1"}},
	{"a positional that looks like a flag after --", []string{"mr", "view", "--repo", "group/project", "--", "--web"}},
	{"a second positional", []string{"mr", "view", "12", "13", "--repo", "group/project"}},
	{"flags before the command words", []string{"-R", "group/project", "mr", "list"}},
	{"a flag abbreviation", []string{"mr", "list", "-R", "group/project", "--per", "5"}},
	{"a flag in another case", []string{"mr", "list", "--Repo", "group/project"}},
	{"a write's added flag from the caller", []string{"mr", "create", "-R", "group/project", "-t", "T", "-s", "a", "--head", "other/project"}},
	{"two labels in one slice value", []string{"mr", "create", "-R", "group/project", "-t", "T", "-s", "a", "-l", "bug,urgent"}},
	{"the editor as a description", []string{"mr", "create", "-R", "group/project", "-t", "T", "-s", "a", "-d", "-"}},
	// D156.
	{"a diff's colour", []string{"mr", "diff", "12", "--repo", "group/project", "--color=never"}},
	{"a moment with an offset", []string{"ci", "list", "-R", "group/project", "--updated-after", "2026-12-01T08:00:00-05:00"}},
	{"a merge request URL", []string{"mr", "note", "list", "https://gitlab.example.test/o/p/-/merge_requests/1", "-R", "group/project"}},
	{"a deprecated release tag filter", []string{"release", "list", "-R", "group/project", "-t", "v1"}},
}

func TestTgIsStricterThanPflag(t *testing.T) {
	_, g := loadPack(t, "glab")
	var lines []string
	for _, f := range stricterForms {
		_, err := grammar.Parse(g, f.args, nil)
		var r *grammar.Refusal
		if !errors.As(err, &r) {
			t.Errorf("%s: tg accepted %q", f.why, f.args)
			continue
		}
		pflagDid := "no command matched"
		if cmd, n := findCommand(g, f.args); cmd != nil {
			v, perr := parseWithPflag(cmd, f.args[n:])
			if perr != nil {
				pflagDid = "refused: " + perr.Error()
			} else {
				keys := make([]string, 0, len(v.Flags))
				for k := range v.Flags {
					keys = append(keys, fmt.Sprintf("%s=%q", k, v.Flags[k]))
				}
				sort.Strings(keys)
				pflagDid = fmt.Sprintf("accepted: flags %s, positionals %q", strings.Join(keys, " "), v.Args)
			}
		}
		lines = append(lines, fmt.Sprintf("%-46s tg: %-20s pflag: %s", f.why, r.Reason, pflagDid))
	}
	t.Log("forms tg refuses, and what pflag v1.0.10 does with them:\n" + strings.Join(lines, "\n"))
}

// findCommand is the longest leading run of words that is a command.
func findCommand(g *pack.Grammar, args []string) (*pack.Command, int) {
	for n := len(args); n > 0; n-- {
		if c := g.FindCommand(strings.Join(args[:n], " ")); c != nil {
			return c, n
		}
	}
	return nil, 0
}

// TestPflagSliceSplitsCommas records a difference the grammar cannot see:
// tg passes `--label a,b` as one value, and pflag keeps it whole for a
// string-array flag but splits it into two for a string-slice flag. Which
// of the two glab declares for each repeatable flag is not known from here
// (glab's source was not read); a constraint's allow-list on such a flag
// still compares the whole value, so a comma can only make a value fail
// the list, never widen it.
func TestPflagSliceSplitsCommas(t *testing.T) {
	fs := pflag.NewFlagSet("x", pflag.ContinueOnError)
	arr := fs.StringArray("array", nil, "")
	sl := fs.StringSlice("slice", nil, "")
	if err := fs.Parse([]string{"--array", "a,b", "--slice", "a,b"}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(*arr, []string{"a,b"}) || !reflect.DeepEqual(*sl, []string{"a", "b"}) {
		t.Fatalf("array %q, slice %q", *arr, *sl)
	}
}
