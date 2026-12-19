package grammar_test

// A differential check of tg's single-dash parser (D125) against Go's
// standard flag package, the parser consul and other Go CLIs use. It needs
// no dependency: flag is in the standard library.
//
// For every command of a single-dash grammar (the dash test pack, and any
// pack in packs/ whose grammar has the header), a
// flag.FlagSet is built from the grammar's flags and added flags. Every
// argument list tg accepts and rebuilds, from the pack's own test cases and
// from generated ones, is parsed by flag the way the backend would: flag
// must accept it, see the same values tg's parse result says, and leave no
// argument over. Then the forms tg refuses on purpose are checked to be
// refused, and what flag would have done with them is logged.

import (
	"errors"
	"flag"
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/packtest"
)

// singleDashGrammars are the single-dash grammars the check runs on: those
// loadGrammars gives, the dash test pack's among them.
func singleDashGrammars(t *testing.T) []fuzzGrammar {
	t.Helper()
	var out []fuzzGrammar
	for _, fg := range loadGrammars(t) {
		if fg.g.SingleDash() {
			out = append(out, fg)
		}
	}
	if len(out) == 0 {
		t.Fatal("no single-dash grammar was loaded")
	}
	return out
}

// collect is a repeatable flag: every value, in order.
type collect []string

func (c *collect) String() string     { return strings.Join(*c, "\x00") }
func (c *collect) Set(v string) error { *c = append(*c, v); return nil }

// goFlagSet builds the FlagSet a Go backend would have for a command: every
// flag of the grammar, forbidden ones included (they exist in the CLI), and
// the flags the gateway adds. A bool is a bool, a repeatable flag collects
// its values, and everything else is a string, so flag never refuses a
// value tg's grammar typed more strictly.
func goFlagSet(cmd *pack.Command) *flag.FlagSet {
	fs := flag.NewFlagSet(cmd.Path, flag.ContinueOnError)
	fs.SetOutput(discard{})
	for _, f := range cmd.AllFlags {
		name := strings.TrimPrefix(f.Long, "-")
		switch {
		case f.Type == pack.TypeBool:
			fs.Bool(name, false, "")
		case f.Repeatable:
			fs.Var(&collect{}, name, "")
		default:
			fs.String(name, "", "")
		}
	}
	for _, a := range cmd.AddedFlags {
		name := strings.TrimPrefix(a.Long, "-")
		if a.Value == "" {
			fs.Bool(name, false, "")
		} else {
			fs.String(name, "", "")
		}
	}
	return fs
}

// goFlagView is what flag saw: every flag that was set, as text (a
// repeatable flag's values in order), and what was left over.
type goFlagView struct {
	Flags map[string][]string
	Args  []string
}

func parseWithGoFlag(cmd *pack.Command, args []string) (*goFlagView, error) {
	fs := goFlagSet(cmd)
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	v := &goFlagView{Flags: map[string][]string{}, Args: append([]string{}, fs.Args()...)}
	fs.Visit(func(f *flag.Flag) {
		if c, ok := f.Value.(*collect); ok {
			v.Flags["-"+f.Name] = append([]string(nil), *c...)
			return
		}
		v.Flags["-"+f.Name] = []string{f.Value.String()}
	})
	return v, nil
}

// goTgView is what tg's parse result says the backend receives: the
// request's values (a false bool is left out of the rebuilt list) and the
// added flags.
func goTgView(cmd *pack.Command, req *grammar.Request) *goFlagView {
	v := &goFlagView{Flags: map[string][]string{}, Args: []string{}}
	for long, vals := range req.Values {
		f := cmd.FlagByLong(long)
		if f.Type == pack.TypeBool {
			if vals[len(vals)-1] == "true" {
				v.Flags[long] = []string{"true"}
			}
			continue
		}
		v.Flags[long] = vals
	}
	for _, a := range cmd.AddedFlags {
		val := a.Value
		if val == "" {
			val = "true"
		}
		v.Flags[a.Long] = []string{val}
	}
	return v
}

// goCompare parses one accepted argument list with tg, then the rebuilt list
// with flag, and reports any difference.
func goCompare(t *testing.T, g *pack.Grammar, name string, args []string) bool {
	t.Helper()
	req, err := grammar.Parse(g, args, nil)
	if err != nil {
		t.Errorf("%s: tg refused a case meant to be accepted: %v", name, err)
		return false
	}
	cmd := g.FindCommand(req.Command)
	words := len(strings.Fields(cmd.Path))
	if !reflect.DeepEqual(req.BackendArgs[:words], strings.Fields(cmd.Path)) {
		t.Errorf("%s: rebuilt list does not start with the command words: %q", name, req.BackendArgs)
		return false
	}
	got, err := parseWithGoFlag(cmd, req.BackendArgs[words:])
	if err != nil {
		t.Errorf("DISAGREE %s: flag refuses tg's rebuilt list %q: %v", name, req.BackendArgs, err)
		return false
	}
	if want := goTgView(cmd, req); !reflect.DeepEqual(got, want) {
		t.Errorf("DISAGREE %s: rebuilt %q\n flag sees %+v\n tg says   %+v", name, req.BackendArgs, got, want)
		return false
	}
	return true
}

func TestGoFlagAgreesOnAcceptedCases(t *testing.T) {
	for _, fg := range singleDashGrammars(t) {
		n := 0
		for _, rel := range fg.pack.Tests {
			s, err := packtest.Load(fg.pack, rel)
			if err != nil {
				t.Fatal(err)
			}
			if s.Grammar != fg.file {
				continue
			}
			for _, c := range s.Cases {
				if c.Expect != "accept" {
					continue
				}
				goCompare(t, fg.g, fg.pack.ID+" "+rel+": "+c.Name, c.Args)
				n++
			}
		}
		if n == 0 {
			t.Errorf("%s %s: no accepted cases", fg.pack.ID, fg.file)
		}
	}
}

// goTarget returns arguments that give a command a valid target, and a
// secondary one when the command must name one (consul's datacenter under
// its server).
func goTarget(cmd *pack.Command) []string {
	var out []string
	for _, src := range cmd.Target.From {
		kind, name, _ := strings.Cut(src, ":")
		if kind == "flag" {
			out = append(out, cmd.FlagByName(name).Long, "dc1")
			break
		}
	}
	if s := cmd.Target.Secondary; s != nil && s.Required {
		for _, src := range s.From {
			kind, name, _ := strings.Cut(src, ":")
			if kind == "flag" {
				out = append(out, cmd.FlagByName(name).Long, "dc1")
				break
			}
		}
	}
	return out
}

// goValues returns values a flag of this spec accepts, chosen to probe the
// boundaries: values that look like flags, "--", "=" inside, spaces.
func goValues(s *pack.Spec) []string {
	switch s.Type {
	case pack.TypeEnum:
		return s.Values
	case pack.TypeInt:
		lo, hi := -5, 5
		if s.Min != nil {
			lo = *s.Min
		}
		if s.Max != nil {
			hi = *s.Max
		}
		return []string{strconv.Itoa(lo), strconv.Itoa(hi), "007"}
	case pack.TypeDate:
		return []string{"2026-11-28"}
	}
	if s.Format != "" {
		return []string{"dc1", "dc_2"}
	}
	return []string{"plain", "-x", "--x", "--", "-", "-stale", "--stale", "-zone=dc9", "a=b", "with space", "=", "'quoted'", `back\slash`}
}

// TestGoFlagAgreesOnGeneratedCases: every non-target flag of every command,
// in each form a caller may type it (-name v, -name=v, --name v, --name=v;
// a bool bare, =true, =false), with values that probe the edges.
func TestGoFlagAgreesOnGeneratedCases(t *testing.T) {
	for _, fg := range singleDashGrammars(t) {
		n := 0
		for _, cmd := range fg.g.Commands {
			base := append(strings.Fields(cmd.Path), goTarget(cmd)...)
			run := func(what string, extra ...string) {
				args := append(append([]string{}, base...), extra...)
				if _, err := grammar.Parse(fg.g, args, nil); err != nil {
					return // only forms tg accepts are compared here
				}
				if goCompare(t, fg.g, fmt.Sprintf("%s %s: %s %q", fg.pack.ID, cmd.Path, what, extra), args) {
					n++
				}
			}
			run("target only")
			run("end of flags", "--")
			for _, f := range cmd.AllFlags {
				if f.Forbidden != "" || f.GatewayOnly || f.Target != "" {
					continue
				}
				two := "-" + f.Long
				if f.Type == pack.TypeBool {
					for _, form := range []string{f.Long, f.Long + "=true", f.Long + "=false", two, two + "=true", two + "=false"} {
						run("bool", form)
					}
					continue
				}
				for _, v := range goValues(&f.Spec) {
					run("value", f.Long, v)
					run("=value", f.Long+"="+v)
					run("two dashes value", two, v)
					run("two dashes =value", two+"="+v)
				}
				if f.Repeatable {
					run("repeated", f.Long, "a", two, "-b", f.Long+"=c,d")
				}
			}
		}
		if n < 100 {
			t.Errorf("%s: only %d generated cases were compared", fg.pack.ID, n)
		}
		t.Logf("%s: %d generated cases compared", fg.pack.ID, n)
	}
}

// goStricterForms are inputs tg refuses on purpose although Go's flag
// would read them (or reads them its own way). Each must be refused by tg;
// what flag does is logged.
var goStricterForms = []struct {
	why  string
	args []string
}{
	{"a non-repeatable flag twice (flag keeps the last)", []string{"node", "list", "-zone", "dc1", "-limit", "5", "-limit", "6"}},
	{"a target twice (flag keeps the last)", []string{"node", "list", "-zone", "dc1", "-zone", "dc2"}},
	{"a bool given 1", []string{"node", "list", "-zone", "dc1", "-stale=1"}},
	{"a bool given T", []string{"node", "list", "-zone", "dc1", "-stale=T"}},
	{"a bool twice", []string{"node", "list", "-zone", "dc1", "-stale", "-stale"}},
	{"three dashes", []string{"node", "list", "-zone", "dc1", "---stale"}},
	{"a positional", []string{"node", "list", "-zone", "dc1", "extra"}},
	{"a flag after a positional", []string{"node", "list", "extra", "-zone", "dc1"}},
	{"a flag after the end of flags", []string{"node", "list", "-zone", "dc1", "--", "-stale"}},
	{"a forbidden flag", []string{"node", "list", "-zone", "dc1", "-http-addr", "http://other.example.test:8500"}},
	{"a forbidden bool set to false", []string{"node", "list", "-zone", "dc1", "-wide=false"}},
	{"the added flag typed", []string{"node", "list", "-zone", "dc1", "-no-color"}},
	{"an empty value after =", []string{"node", "list", "-zone", "dc1", "-near="}},
	{"help", []string{"node", "list", "-zone", "dc1", "-h"}},
	{"a name in another case", []string{"node", "list", "-Zone", "dc1"}},
	{"a file as the filter", []string{"node", "list", "-zone", "dc1", "-filter", "@f"}},
	{"standard input as the filter", []string{"node", "list", "-zone", "dc1", "-filter", "-"}},
}

func TestTgIsStricterThanGoFlag(t *testing.T) {
	_, g := loadDash(t)
	var lines []string
	for _, f := range goStricterForms {
		_, err := grammar.Parse(g, f.args, nil)
		var r *grammar.Refusal
		if !errors.As(err, &r) {
			t.Errorf("%s: tg accepted %q", f.why, f.args)
			continue
		}
		flagDid := "no command matched"
		if cmd, n := findCommand(g, f.args); cmd != nil {
			v, perr := parseWithGoFlag(cmd, f.args[n:])
			if perr != nil {
				flagDid = "refused: " + perr.Error()
			} else {
				keys := make([]string, 0, len(v.Flags))
				for k := range v.Flags {
					keys = append(keys, fmt.Sprintf("%s=%q", k, v.Flags[k]))
				}
				sort.Strings(keys)
				flagDid = fmt.Sprintf("accepted: flags %s, left over %q", strings.Join(keys, " "), v.Args)
			}
		}
		lines = append(lines, fmt.Sprintf("%-52s tg: %-20s flag: %s", f.why, r.Reason, flagDid))
	}
	t.Log("forms tg refuses, and what Go's flag package does with them:\n" + strings.Join(lines, "\n"))
}
