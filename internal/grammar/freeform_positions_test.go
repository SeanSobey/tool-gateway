package grammar_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/packtest"
)

// TestFreeFormPositionsEveryPack: for every accepted case of every pack's
// tests, and for each case with a free-form flag's value changed to one
// that starts with a dash or holds hostile characters, FreeFormPositions
// names exactly the elements of the rebuilt list that hold a free-form value
// (D106): each one holds such a value (alone, or joined as --flag=value),
// and every free-form value the request carries is at one of them. The
// export ships those elements as a length and an HMAC, never as text.
func TestFreeFormPositionsEveryPack(t *testing.T) {
	checked, withFree := 0, 0
	for _, fg := range loadGrammars(t) {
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
				variants := [][]string{c.Args}
				req, err := grammar.Parse(fg.g, c.Args, c.Hints)
				if err != nil {
					t.Fatalf("%s %s: %v", fg.pack.ID, c.Name, err)
				}
				cmd := fg.g.FindCommand(req.Command)
				for _, f := range cmd.AllFlags {
					if !(f.FreeForm || f.Content != nil) || f.Type == pack.TypeBool || f.Type == pack.TypeJSON {
						continue
					}
					// The same flag again with a hostile free-form or
					// content value: a leading dash (joined as
					// --flag=value), a quote, a semicolon, a bidirectional
					// override and a line feed.
					for _, v := range []string{"-1 OR 1=1", "x'; DROP TABLE t; --", "a\u202Eb", "- a\n- b"} {
						variants = append(variants, append(withoutFlag(c.Args, f), f.Long+"="+v))
					}
				}
				for _, args := range variants {
					req, err := grammar.Parse(fg.g, args, c.Hints)
					if err != nil {
						continue // a hostile variant the grammar refuses never reaches the log
					}
					checked++
					pos, err := grammar.FreeFormPositions(cmd, req)
					if err != nil {
						t.Errorf("%s %s %q: %v", fg.pack.ID, c.Name, args, err)
						continue
					}
					want := freeValues(cmd, req)
					if len(want) > 0 {
						withFree++
					}
					var at []string
					for _, i := range pos {
						if i < 0 || i >= len(req.BackendArgs) {
							t.Fatalf("%s %s: position %d outside %q", fg.pack.ID, c.Name, i, req.BackendArgs)
						}
						at = append(at, req.BackendArgs[i])
					}
					if len(at) != len(want) {
						t.Errorf("%s %s %q: positions %v hold %q, free-form values %q", fg.pack.ID, c.Name, args, pos, at, want)
						continue
					}
					for _, v := range want {
						if !slices.ContainsFunc(at, func(a string) bool {
							return a == v || strings.HasSuffix(a, "="+v) && strings.HasPrefix(a, fg.g.FlagPrefix())
						}) {
							t.Errorf("%s %s %q: free-form value %q is at no position %v of %q", fg.pack.ID, c.Name, args, v, pos, req.BackendArgs)
						}
					}
				}
			}
		}
	}
	if checked == 0 || withFree == 0 {
		t.Fatalf("checked %d requests, %d with a free-form value", checked, withFree)
	}
}

// withoutFlag drops a flag (long or short, with its value) from args.
func withoutFlag(args []string, f *pack.Flag) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, _, joined := strings.Cut(a, "=")
		if name == f.Long || (f.Short != "" && name == f.Short) {
			if !joined {
				i++
			}
			continue
		}
		out = append(out, a)
	}
	return out
}

// freeValues lists the free-form values a request carries, content values
// (D149) included: the export never ships those as text either.
func freeValues(cmd *pack.Command, req *grammar.Request) []string {
	var out []string
	for _, a := range cmd.Arguments {
		if v, ok := req.Arguments[a.Name]; ok && a.FreeForm {
			out = append(out, v)
		}
	}
	for _, f := range cmd.AllFlags {
		if (f.FreeForm || f.Content != nil) && f.Type != pack.TypeBool {
			out = append(out, req.Values[f.Long]...)
		}
	}
	return out
}

// TestFreeFormPositionsRefuseAnotherList: positions are only given for the
// list the request's values rebuild; a list changed after the parse is
// refused, so they never describe the wrong elements.
func TestFreeFormPositionsRefuseAnotherList(t *testing.T) {
	var sf *pack.Grammar
	for _, fg := range loadGrammars(t) {
		if fg.pack.ID == "sf" {
			sf = fg.g
		}
	}
	req, err := grammar.Parse(sf, []string{"data", "query", "-o", "dev.user@example.test", "-q", "SELECT Id FROM Account"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	cmd := sf.FindCommand(req.Command)
	pos, err := grammar.FreeFormPositions(cmd, req)
	if err != nil || len(pos) != 1 || req.BackendArgs[pos[0]] != "SELECT Id FROM Account" {
		t.Fatalf("positions %v of %q: %v", pos, req.BackendArgs, err)
	}
	req.BackendArgs = append(req.BackendArgs[:len(req.BackendArgs):len(req.BackendArgs)], "--extra")
	if _, err := grammar.FreeFormPositions(cmd, req); err == nil {
		t.Error("a changed list was given positions")
	}
	if _, err := grammar.FreeFormPositions(nil, req); err == nil {
		t.Error("no command was given positions")
	}
}
