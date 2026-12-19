package grammar_test

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/packtest"
)

// Separators of FuzzParse's encoded inputs: the arguments are one string
// split on argSep, the hints one string of key hintKV value entries split on
// argSep. Both are control characters, which a value can never hold, so a
// value can carry a NUL or a newline to the parser.
const (
	argSep = "\x1e"
	hintKV = "\x1f"
)

// fuzzGrammar is one grammar of a pack in packs/.
type fuzzGrammar struct {
	pack *pack.Pack
	file string
	g    *pack.Grammar
}

// loadGrammars loads every pack in the repository's packs folder and returns
// each of its grammars, in the order of pack id and file, so a new pack is
// covered without changing this test. The dash test pack (packfixture) is
// added: the one single-dash grammar (D125) until a shipped pack has one;
// and the wr test pack: a write with a content flag and an added flag from
// a value of the command (D146 to D149) until a shipped pack has one.
func loadGrammars(tb testing.TB) []fuzzGrammar {
	tb.Helper()
	packs, err := pack.LoadDir(filepath.Join("..", "..", "packs"))
	if err != nil {
		tb.Fatal(err)
	}
	dash, _ := loadDash(tb)
	wr, _ := loadWrites(tb)
	packs = append(packs, dash, wr)
	var out []fuzzGrammar
	for _, p := range packs {
		for _, ref := range p.Grammars {
			out = append(out, fuzzGrammar{pack: p, file: ref.File, g: ref.Grammar})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].pack.ID != out[j].pack.ID {
			return out[i].pack.ID < out[j].pack.ID
		}
		return out[i].file < out[j].file
	})
	if len(out) < 8 {
		tb.Fatalf("%d grammars loaded from packs/, want one per pack at least", len(out))
	}
	return out
}

func encodeHints(h map[string]string) string {
	var keys []string
	for k := range h {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		parts = append(parts, k+hintKV+h[k])
	}
	return strings.Join(parts, argSep)
}

func decodeHints(s string) map[string]string {
	h := map[string]string{}
	if s == "" {
		return h
	}
	for _, kv := range strings.Split(s, argSep) {
		k, v, _ := strings.Cut(kv, hintKV)
		h[k] = v
	}
	return h
}

// hostileTails are arguments added to a command's words, or to an accepted
// case of a pack's tests, to try to smuggle an option or a raw value past
// the parser: a flag of another program, a flag's value that is itself a
// flag, a positional that starts with a dash, the end-of-options marker,
// NUL, a newline, an escape, a right-to-left override and other invisible
// format characters (D151).
func hostileTails(cmd *pack.Command) [][]string {
	tails := [][]string{
		{"a" + string(rune(0x200B)) + "b"},
		{"a" + string(rune(0x00AD)) + "b"},
		{string(rune(0xFEFF)) + "a"},
		{"a" + string(rune(0xE0041)) + "b"},
		{"--x=--token"},
		{"--token", "secret"},
		{"-rf"},
		{"--", "-rf"},
		{"--", "--token"},
		{"a\x00b"},
		{"a\nb"},
		{"\x1b[2J"},
		{"\u202Eb"},
		{"-"},
		{"a\u2067b"},
		{"a\u200Fb"},
		{"\u05E9\u05DC\u05D5\u05DD"},
	}
	for _, f := range cmd.AllFlags {
		if f.Type == pack.TypeBool {
			tails = append(tails, []string{f.Long + "=--token"}, []string{f.Long + "=true", f.Long})
			continue
		}
		tails = append(tails,
			[]string{f.Long + "=--token"},
			[]string{f.Long, "--token"},
			[]string{f.Long + "=-1"},
			[]string{f.Long, "a\x00b"},
			[]string{f.Long, "a\nb"},
			[]string{f.Long + "=a\u202Eb"},
			[]string{f.Long, "a" + string(rune(0x200D)) + "b"},
			[]string{f.Long + "=a" + string(rune(0x2060)) + "b"},
			[]string{f.Long},
		)
		if f.Short != "" {
			tails = append(tails, []string{f.Short + "--token"}, []string{f.Short, "-x"})
		}
		// One dash more and one less than the grammar writes the name (D125:
		// --name is a single-dash grammar's name too; -name a short form, or
		// a name, in another).
		tails = append(tails, []string{"-" + f.Long, "--token"}, []string{"-" + f.Long + "=-x"}, []string{f.Long[1:], "x"}, []string{f.Long[1:] + "=--token"})
		break // one flag per command keeps the seed corpus small
	}
	return tails
}

// FuzzParse feeds random argument lists and hints to the parser, on every
// grammar of every pack in packs/, and checks the invariants that keep the
// backend safe (threat A2): every element of the rebuilt backend argument
// list is a literal of the grammar (a command word or a flag's long name) or
// a typed value the grammar accepted, placed where the grammar puts it; no
// element is a raw argument of the caller's. The seed corpus is every case
// of every pack's tests/commands.yaml and hostile variants of each command
// and accepted case; go test runs it, go test -fuzz explores from it.
func FuzzParse(f *testing.F) {
	gs := loadGrammars(f)
	for i, fg := range gs {
		which := uint8(i)
		for _, rel := range fg.pack.Tests {
			s, err := packtest.Load(fg.pack, rel)
			if err != nil {
				f.Fatal(err)
			}
			if s.Grammar != fg.file {
				continue
			}
			for _, c := range s.Cases {
				f.Add(which, strings.Join(c.Args, argSep), encodeHints(c.Hints))
				if len(c.Settings) > 0 {
					// The same with a connection's settings (D140).
					f.Add(which|0x80, strings.Join(c.Args, argSep), encodeHints(c.Hints))
				}
				if c.Expect != "accept" {
					continue
				}
				cmd := fg.g.FindCommand(c.Command)
				if cmd == nil {
					req, err := grammar.Parse(fg.g, c.Args, c.Hints)
					if err != nil {
						continue
					}
					cmd = fg.g.FindCommand(req.Command)
				}
				tails := hostileTails(cmd)
				// A flag the case does not give, with a value that starts
				// with a dash or holds a raw character, so the parser can
				// accept it and the rebuilt list is checked.
				long := false
				for _, fl := range cmd.AllFlags {
					if fl.Type == pack.TypeBool || fl.Forbidden != "" || fl.GatewayOnly || slices.ContainsFunc(c.Args, func(a string) bool {
						return a == fl.Long || strings.HasPrefix(a, fl.Long+"=") || (fl.Short != "" && a == fl.Short)
					}) {
						continue
					}
					tails = append(tails, []string{fl.Long + "=--token"}, []string{fl.Long, "a\u202Eb"}, []string{fl.Long + "=-1"}, []string{fl.Long, "--x=--token"},
						[]string{fl.Long, "a" + string(rune(0x200B)) + "b"})
					// One value one byte over MaxValueLength, separate and
					// joined, for the first string flag that has no other
					// bound, so the length invariant has a seed to bite on.
					if !long && fl.Type == pack.TypeString && fl.Content == nil && fl.Format == "" && fl.MaxLength == nil {
						over := strings.Repeat("a", grammar.MaxValueLength+1)
						tails = append(tails, []string{fl.Long, over}, []string{fl.Long + "=-" + over[1:]})
						long = true
					}
				}
				for _, tail := range tails {
					f.Add(which, strings.Join(append(append([]string(nil), c.Args...), tail...), argSep), encodeHints(c.Hints))
				}
			}
		}
		for _, cmd := range fg.g.Commands {
			for _, tail := range hostileTails(cmd) {
				f.Add(which, strings.Join(append(typedWords(cmd), tail...), argSep), "")
			}
			// D149: line feeds, carriage returns, NUL, escape, tabs and
			// quick actions in a content value and in another string value
			// of a command that has one, after one of its accepted cases.
			if tails := contentTails(cmd); tails != nil {
				accepted := acceptedArgs(fg, cmd)
				if accepted == nil {
					f.Fatalf("%s: command %q has a content flag and no accepted case to seed from", fg.pack.ID, cmd.Path)
				}
				for _, tail := range tails {
					f.Add(which, strings.Join(append(append([]string(nil), accepted...), tail...), argSep), "")
				}
			}
			// D156: a utc-timestamp, and near misses of it (a bare date,
			// an offset, a fraction, a day that does not exist, a second
			// parameter, a hidden character, a flag), on every flag that
			// takes one, separate and joined, with a target from the hint.
			for _, fl := range cmd.AllFlags {
				if fl.Format != "utc-timestamp" {
					continue
				}
				for _, v := range []string{"2026-12-01T08:00:00Z", "2026-12-01", "2026-12-01T08:00:00-05:00", "2026-12-01T08:00:00.5Z",
					"2026-02-30T08:00:00Z", "2026-12-01T08:00:00Z&all=true", "2026-12-01T08:00:00Z" + string(rune(0x200B)), "--token"} {
					for _, tail := range [][]string{{fl.Long, v}, {fl.Long + "=" + v}} {
						f.Add(which, strings.Join(append(typedWords(cmd), tail...), argSep), "git_remote"+hintKV+"group/project")
					}
				}
			}
			// The added flags typed by the caller, and a flags-only
			// command's name typed as a word: both refused. One with a
			// value from the command (D146) is given a value too, alone and
			// after an accepted case, in the long, joined and short forms.
			for _, a := range cmd.AddedFlags {
				f.Add(which, strings.Join(append(typedWords(cmd), a.Long), argSep), "")
				if a.Short != "" {
					f.Add(which, strings.Join(append(typedWords(cmd), a.Short), argSep), "")
				}
				if a.From == "" {
					continue
				}
				base := append([]string(nil), typedWords(cmd)...)
				if accepted := acceptedArgs(fg, cmd); accepted != nil {
					base = accepted
				}
				tails := [][]string{{a.Long, "other/project"}, {a.Long + "=other/project"}}
				if a.Short != "" {
					tails = append(tails, []string{a.Short, "other/project"}, []string{a.Short + "other/project"}, []string{a.Short + "=other/project"})
				}
				for _, tail := range tails {
					f.Add(which, strings.Join(append(append([]string(nil), base...), tail...), argSep), "")
				}
			}
			if cmd.FlagsOnly {
				f.Add(which, strings.Join(append(strings.Fields(cmd.Path), "--x=--token"), argSep), "")
			}
		}
	}
	// Hints that try to become flags or carry raw characters.
	f.Add(uint8(0), "", "git_remote"+hintKV+"--token")
	f.Add(uint8(0), "mr"+argSep+"list", "git_remote"+hintKV+"-x"+argSep+"git_branch"+hintKV+"a\x00b")

	f.Fuzz(func(t *testing.T, which uint8, joined, hintText string) {
		fg := gs[int(which&0x7f)%len(gs)]
		var args []string
		if joined != "" {
			args = strings.Split(joined, argSep)
		}
		hints := decodeHints(hintText)
		// With the high bit of which, the input is parsed once per value of
		// the pack's connection settings (D140), each one's flag checked.
		for _, settings := range fuzzSettings(fg.g, which) {
			req, err := grammar.ParseWith(fg.g, args, hints, settings)
			if err != nil {
				var ref *grammar.Refusal
				if !errors.As(err, &ref) {
					t.Fatalf("%s: error is not a refusal: %v", fg.pack.ID, err)
				}
				if !contains(grammar.Reasons, ref.Reason) {
					t.Fatalf("%s: unknown reason %q", fg.pack.ID, ref.Reason)
				}
				continue
			}
			checkInvariants(t, fg.g, req)

			// The rebuilt list, without the flags the gateway adds (D101),
			// which a caller may never type, must parse again, with no
			// hints, to itself. A templated command's list (D138) is the
			// backend's, not one a caller types: checkInvariants checks it.
			cmd := fg.g.FindCommand(req.Command)
			if cmd.Backend != nil {
				continue
			}
			words := typedWords(cmd)
			retyped := append(append([]string(nil), req.BackendArgs[:len(words)]...), req.BackendArgs[len(words)+addedLen(cmd, req):]...)
			again, err := grammar.ParseWith(fg.g, retyped, nil, settings)
			if err != nil {
				t.Fatalf("%s: rebuilt list %q is refused: %v", fg.pack.ID, req.BackendArgs, err)
			}
			if strings.Join(again.BackendArgs, "\x00") != strings.Join(req.BackendArgs, "\x00") {
				t.Fatalf("%s: rebuild is not stable:\n first %q\nsecond %q", fg.pack.ID, req.BackendArgs, again.BackendArgs)
			}
		}
	})
}

// checkInvariants checks an accepted request's backend argument list
// element by element against the grammar and the request's typed values.
func checkInvariants(t *testing.T, g *pack.Grammar, req *grammar.Request) {
	t.Helper()
	cmd := g.FindCommand(req.Command)
	if cmd == nil {
		t.Fatalf("accepted command %q is not in the grammar", req.Command)
	}
	b := req.BackendArgs
	// D151: no element holds an invisible format character (category Cf,
	// the bidirectional controls included), content values included.
	for _, el := range b {
		for _, r := range el {
			if grammar.IsFormatChar(r) {
				t.Fatalf("rebuilt list %q has an element holding the invisible format character %U", b, r)
			}
		}
	}
	// D149: every content value keeps its flag's rules: within its
	// max_bytes, none of its refused_values, no line starting with one of
	// its refused_line_start.
	for _, f := range cmd.AllFlags {
		if f.Content == nil {
			continue
		}
		for _, v := range req.Values[f.Long] {
			if len(v) > f.Content.MaxBytes || len(v) > pack.MaxContentBytes {
				t.Fatalf("content value of %s is %d bytes, over its max_bytes %d", f.Long, len(v), f.Content.MaxBytes)
			}
			if slices.ContainsFunc(f.Content.RefusedValues, func(rv string) bool { return strings.EqualFold(v, rv) }) {
				t.Fatalf("content value of %s is one of its refused_values: %q", f.Long, v)
			}
			if start, line := grammar.RefusedLineStartOf(&f.Spec, v); start != "" {
				t.Fatalf("content value of %s: line %d starts with the refused %q", f.Long, line, start)
			}
		}
	}
	if cmd.Backend != nil {
		// D138: the template's words and one endpoint, which decodes once
		// to the request's values and holds nothing glab api reads itself.
		if p := endpointProblem(cmd, req); p != "" {
			t.Fatalf("%s", p)
		}
		for _, el := range b {
			if len(el) > grammar.MaxValueLength {
				t.Fatalf("templated list %q has an element of %d bytes, over %d", b, len(el), grammar.MaxValueLength)
			}
		}
		if cmd.Target.Required && (req.Target == nil || req.Target.Value == "") {
			t.Fatalf("command %q needs a target and was accepted without one: %q", cmd.Path, b)
		}
		again, err := grammar.RebuildWith(cmd, req.Values, req.Arguments, req.Settings)
		if err != nil || strings.Join(again, "\x00") != strings.Join(b, "\x00") {
			t.Fatalf("Rebuild from the typed values gives %q (%v), the parse %q", again, err, b)
		}
		return
	}
	words := typedWords(cmd)
	if len(b) < len(words) || strings.Join(b[:len(words)], " ") != strings.Join(words, " ") {
		t.Fatalf("rebuilt list %q does not start with the command words", b)
	}
	// A flags-only command's list starts with a flag: its backend would read
	// a first word as a subcommand or a database name.
	if cmd.FlagsOnly && (len(b) == 0 || !strings.HasPrefix(b[0], g.FlagPrefix())) {
		t.Fatalf("flags-only command %q: rebuilt list %q does not start with a flag", cmd.Path, b)
	}
	if cmd.Target.Required && (req.Target == nil || req.Target.Value == "") {
		t.Fatalf("command %q needs a target and was accepted without one: %q", cmd.Path, b)
	}

	// No element carries a raw control character (NUL, newline, escape), a
	// bidirectional formatting character (D95) or text that is not UTF-8,
	// except a line feed or a tab in a content flag's value (D149): the
	// element after the content flag's long name, or --long=value. The
	// positions that rule gives are the ones ContentPositions reports.
	var contentAt []int
	flagsFrom := len(words) + addedLen(cmd, req) // the flags and positionals start here
	isContent := func(name string) bool { fl := cmd.FlagByLong(name); return fl != nil && fl.Content != nil }
	for j, el := range b {
		if !utf8.ValidString(el) {
			t.Fatalf("rebuilt list %q has an element that is not UTF-8", b)
		}
		name, _, joined := strings.Cut(el, "=")
		content := j >= flagsFrom && strings.HasPrefix(el, "-") && joined && isContent(name) ||
			j-1 >= flagsFrom && !strings.HasPrefix(el, "-") && isContent(b[j-1])
		if content {
			contentAt = append(contentAt, j)
		} else {
			// Every other element is at most MaxValueLength: a value, or a
			// --long=value element's value (only a joined flag starts with
			// a dash and holds "="), or a word or name of the grammar.
			n := len(el)
			if _, val, ok := strings.Cut(el, "="); ok && strings.HasPrefix(el, "-") {
				n = len(val)
			}
			if n > grammar.MaxValueLength {
				t.Fatalf("rebuilt list %q: element %d holds a value of %d bytes, over %d", b, j, n, grammar.MaxValueLength)
			}
		}
		for _, r := range el {
			if (r == '\n' || r == '\t') && content {
				continue
			}
			if unicode.IsControl(r) || grammar.IsBidiControl(r) {
				t.Fatalf("rebuilt list %q has an element %q holding the character %U", b, el, r)
			}
		}
	}
	if pos, err := grammar.ContentPositions(cmd, req); err != nil || !slices.Equal(pos, contentAt) {
		t.Fatalf("rebuilt list %q: content at %v, ContentPositions says %v (%v)", b, contentAt, pos, err)
	}
	if free, err := grammar.FreeFormPositions(cmd, req); err != nil || slices.ContainsFunc(contentAt, func(j int) bool { return !slices.Contains(free, j) }) {
		t.Fatalf("rebuilt list %q: content at %v is not all in the free-form positions %v (%v)", b, contentAt, free, err)
	}
	if len(contentAt) != len(req.Content) {
		t.Fatalf("rebuilt list %q: %d content values placed, the request marks %v", b, len(contentAt), req.Content)
	}

	// Then the flags the gateway adds (D101), exactly as the grammar lists
	// them; one from a connection setting (D140) only when the request's
	// settings give it a value that is not the default, joined to it.
	i := len(words)
	for _, a := range cmd.AddedFlags {
		if a.From != "" {
			// D146: the value is the request's checked value, never
			// another; a request without it is refused, never accepted.
			f, arg := cmd.TemplateValue(a.From)
			if (f != nil && len(req.Values[f.Long]) != 1) || (arg != nil && req.Arguments[arg.Name] == "") {
				t.Fatalf("rebuilt list %q: added flag %s is from %s, which the request holds no single value for", b, a.Long, a.From)
			}
		}
		want := addedWant(cmd, a, req)
		if len(want) == 0 {
			continue
		}
		if len(b) < i+len(want) || strings.Join(b[i:i+len(want)], "\x00") != strings.Join(want, "\x00") {
			t.Fatalf("rebuilt list %q does not carry the added flag %q at %d", b, a.Text(), i)
		}
		i += len(want)
	}

	// The positional values, in the grammar's order: each one the request's
	// accepted value for that argument, never starting with a dash.
	placed := 0
	for _, a := range cmd.Arguments {
		v, ok := req.Arguments[a.Name]
		if !ok {
			continue
		}
		if i >= len(b) || b[i] != v {
			t.Fatalf("rebuilt list %q does not carry argument %s's value %q at %d", b, a.Name, v, i)
		}
		if canon, err := grammar.CheckArgumentValue(a, v); err != nil || canon != v {
			t.Fatalf("rebuilt list %q: positional %q is not a value argument %s accepts (%v)", b, v, a.Name, err)
		}
		i++
		placed++
	}
	if placed != len(req.Arguments) {
		t.Fatalf("request holds %d arguments, the rebuilt list %q places %d", len(req.Arguments), b, placed)
	}

	// Then flags only: a long name of the command (never forbidden or set
	// by the gateway alone), written as the grammar writes it (--name, or
	// -name in a single-dash grammar, D125), followed by one of the values
	// the request holds for it, or joined to it by = when the value starts
	// with a dash.
	seen := map[string][]string{}
	for i < len(b) {
		el := b[i]
		if !strings.HasPrefix(el, g.FlagPrefix()) || (g.SingleDash() && strings.HasPrefix(el, "--")) {
			t.Fatalf("rebuilt list %q: element %q is neither a flag of %q nor a flag's value", b, el, cmd.Path)
		}
		name, val, joined := strings.Cut(el, "=")
		fl := cmd.FlagByLong(name)
		if fl == nil {
			t.Fatalf("rebuilt list %q names %q, which is not a flag of %q", b, name, cmd.Path)
		}
		if fl.Forbidden != "" || fl.GatewayOnly {
			t.Fatalf("rebuilt list %q holds the refused flag %s", b, name)
		}
		switch {
		case joined:
			if fl.Type == pack.TypeBool || !strings.HasPrefix(val, "-") {
				t.Fatalf("rebuilt list %q joins %q to %s; only a value that starts with a dash is joined", b, val, name)
			}
			i++
		case fl.Type == pack.TypeBool:
			val = "true"
			i++
		default:
			if i+1 >= len(b) {
				t.Fatalf("rebuilt list %q ends with %s and no value", b, name)
			}
			val = b[i+1]
			if strings.HasPrefix(val, "-") {
				t.Fatalf("rebuilt list %q gives %s the separate value %q, which starts with a dash", b, name, val)
			}
			i += 2
		}
		if canon, err := grammar.CheckFlagValue(fl, val); err != nil || canon != val {
			t.Fatalf("rebuilt list %q: %q is not a value %s accepts (%v)", b, val, name, err)
		}
		seen[name] = append(seen[name], val)
	}
	// Every value placed is one of the request's, in its order, and every
	// value of the request is placed (a bool flag's false places nothing).
	for long, vals := range req.Values {
		fl := cmd.FlagByLong(long)
		if fl == nil {
			t.Fatalf("request holds a value for %s, which is not a flag of %q", long, cmd.Path)
		}
		want := vals
		if fl.Type == pack.TypeBool {
			want = nil
			for _, v := range vals {
				if v == "true" {
					want = append(want, v)
				}
			}
		}
		if strings.Join(seen[long], "\x00") != strings.Join(want, "\x00") {
			t.Fatalf("rebuilt list %q places %s as %q, the request holds %q", b, long, seen[long], vals)
		}
		delete(seen, long)
	}
	if len(seen) != 0 {
		t.Fatalf("rebuilt list %q places flags the request holds no value for: %v", b, seen)
	}

	// Rebuilding from the typed values (and the connection's settings,
	// D140) gives the same list, and an MCP tool's arguments object is
	// built from those values alone.
	again, err := grammar.RebuildWith(cmd, req.Values, req.Arguments, req.Settings)
	if err != nil || strings.Join(again, "\x00") != strings.Join(b, "\x00") {
		t.Fatalf("Rebuild from the typed values gives %q (%v), the parse %q", again, err, b)
	}
	if cmd.Tool != "" {
		raw, err := grammar.ToolArguments(cmd, req.Values)
		if err != nil || !json.Valid(raw) {
			t.Fatalf("tool %s: arguments from an accepted request: %v", cmd.Tool, err)
		}
	}
}

// TestBidiControlsRefused (D95, threat A2): every invisible bidirectional
// formatting character is refused in a free-form value, a positional value
// and a hint, as bad_format with a message that names the character and
// does not quote the value; right-to-left letters are accepted.
func TestBidiControlsRefused(t *testing.T) {
	p, err := pack.Load(filepath.Join("..", "..", "packs", "glab"))
	if err != nil {
		t.Fatal(err)
	}
	g, err := p.Grammar()
	if err != nil {
		t.Fatal(err)
	}
	controls := []rune{0x061C, 0x200E, 0x200F, 0x202A, 0x202B, 0x202C, 0x202D, 0x202E, 0x2066, 0x2067, 0x2068, 0x2069}
	for r := rune(0x0590); r <= 0x2100; r++ {
		if grammar.IsBidiControl(r) != slices.Contains(controls, r) {
			t.Errorf("IsBidiControl(%U) is %t", r, grammar.IsBidiControl(r))
		}
	}
	for _, c := range controls {
		v := "fix" + string(c) + "nil"
		for _, args := range [][]string{
			{"mr", "list", "--repo", "group/project", "--search", v},
			{"mr", "list", "--repo", "group/project", "--search=" + v},
			{"mr", "view", v, "--repo", "group/project"},
		} {
			_, err := grammar.Parse(g, args, nil)
			var ref *grammar.Refusal
			if !errors.As(err, &ref) || ref.Reason != grammar.BadFormat || !strings.Contains(ref.Message, "bidirectional formatting character") || strings.Contains(ref.Message, v) {
				t.Errorf("%U in %q: %v", c, args, err)
			}
		}
		_, err := grammar.Parse(g, []string{"mr", "list"}, map[string]string{"git_remote": "group/pro" + string(c) + "ject"})
		var ref *grammar.Refusal
		if !errors.As(err, &ref) || ref.Reason != grammar.BadFormat {
			t.Errorf("%U in a hint: %v", c, err)
		}
	}
	req, err := grammar.Parse(g, []string{"mr", "list", "--repo", "group/project", "--search", "\u05E9\u05DC\u05D5\u05DD fix"}, nil)
	if err != nil || !slices.Contains(req.BackendArgs, "\u05E9\u05DC\u05D5\u05DD fix") {
		t.Errorf("right-to-left letters in a search: %v", err)
	}
}

// contentValues are the values contentTails gives (D149): line feeds and
// tabs, which a content value accepts; a CRLF, which it turns into LF; a
// lone CR, NUL, escape, a right-to-left override and other invisible format
// characters, which every value refuses; quick actions at a line start,
// after spaces or a tab; the editor's "-"; and values at and over the
// largest max_bytes.
var contentValues = []string{"a\nb", "a\tb", "a\r\nb", "a\rb", "a\r", "a\x00b", "a\x1b[2Jb", "a" + string(rune(0x202E)) + "b",
	"x\n  /merge", "x\n\t/approve", "/close", "-", "- item\n- item",
	// D151: invisible format characters, alone and before a quick action.
	"a" + string(rune(0x200B)) + "b", "x\n" + string(rune(0xFEFF)) + "/merge", "a" + string(rune(0xE0041)) + "b", "a" + string(rune(0x00AD)) + "b",
	// One byte over the largest max_bytes, and exactly at it.
	strings.Repeat("a", pack.MaxContentBytes+1), strings.Repeat("a", pack.MaxContentBytes)}

// contentTails are arguments added to an accepted case of a command with a
// content flag (D149): each of contentValues given to every content flag
// and to the first other string flag the caller may give, separate and
// joined. Nil for a command with no content flag.
func contentTails(cmd *pack.Command) [][]string {
	var flags []*pack.Flag
	other := false
	for _, f := range cmd.AllFlags {
		switch {
		case f.Content != nil:
			flags = append(flags, f)
		case !other && f.Type == pack.TypeString && f.Forbidden == "" && !f.GatewayOnly:
			flags = append(flags, f)
			other = true
		}
	}
	if !slices.ContainsFunc(flags, func(f *pack.Flag) bool { return f.Content != nil }) {
		return nil
	}
	var tails [][]string
	for _, f := range flags {
		for _, v := range contentValues {
			tails = append(tails, []string{f.Long, v}, []string{f.Long + "=" + v})
		}
	}
	return tails
}

// acceptedArgs are the arguments of the first accepted case, with no hints
// or settings, of the grammar's tests that parses to cmd, or nil.
func acceptedArgs(fg fuzzGrammar, cmd *pack.Command) []string {
	for _, rel := range fg.pack.Tests {
		s, err := packtest.Load(fg.pack, rel)
		if err != nil || s.Grammar != fg.file {
			continue
		}
		for _, c := range s.Cases {
			if c.Expect != "accept" || len(c.Hints) > 0 || len(c.Settings) > 0 {
				continue
			}
			if req, err := grammar.Parse(fg.g, c.Args, nil); err == nil && req.Command == cmd.Path {
				return c.Args
			}
		}
	}
	return nil
}

// typedWords are the command words a caller types and the rebuilt list
// starts with: none for a flags-only command.
func typedWords(cmd *pack.Command) []string {
	if cmd.FlagsOnly {
		return nil
	}
	return strings.Fields(cmd.Path)
}

// addedLen is the number of elements the command's added flags (D101) take
// in the request's rebuilt list.
func addedLen(cmd *pack.Command, req *grammar.Request) int {
	n := 0
	for _, a := range cmd.AddedFlags {
		n += len(addedWant(cmd, a, req))
	}
	return n
}

// addedWant is what an added flag puts into the request's rebuilt list:
// the long name and its fixed value, if any (D101); --long=<value> for a
// connection setting whose value is not the default, else nothing (D140);
// the long name and the value of the flag or argument it is from, joined
// when that value starts with a dash (D146).
func addedWant(cmd *pack.Command, a *pack.AddedFlag, req *grammar.Request) []string {
	switch {
	case a.Setting != "":
		if v := req.Settings[a.Setting]; v != "" {
			return []string{a.Long + "=" + v}
		}
		return nil
	case a.From != "":
		var v string
		if f, _ := cmd.TemplateValue(a.From); f != nil {
			v = req.Values[f.Long][0]
		} else {
			v = req.Arguments[a.From]
		}
		if strings.HasPrefix(v, "-") {
			return []string{a.Long + "=" + v}
		}
		return []string{a.Long, v}
	case a.Value != "":
		return []string{a.Long, a.Value}
	}
	return []string{a.Long}
}

// fuzzSettings is the connection settings an input is parsed with: none,
// or, with the high bit of which, one set per value of the grammar's pack's
// settings (D140): the i-th set gives each setting its i-th value (cycling
// through a shorter list), so every declared value, the default included,
// is tried.
func fuzzSettings(g *pack.Grammar, which uint8) []map[string]string {
	if which&0x80 == 0 || len(g.Settings) == 0 {
		return []map[string]string{nil}
	}
	n := 0
	for _, s := range g.Settings {
		n = max(n, len(s.Values))
	}
	out := make([]map[string]string, n)
	for i := range out {
		out[i] = map[string]string{}
		for _, s := range g.Settings {
			out[i][s.Name] = s.Values[i%len(s.Values)]
		}
	}
	return out
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}
