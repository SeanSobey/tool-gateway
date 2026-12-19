package pack_test

import (
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/pack"
)

// Tests of the pack-format features the SQL packs (sqlcmd, psql;
// decisions D97 to D101) need: a flags-only command, flags the gateway
// adds (D101), refused starts of a free-form value and two-part
// versions, each with what the loader refuses.

// TestSQLPacksShipped: the two shipped packs load with each feature, are
// refused in a container (D100), take their login from the connection
// (D99) and read their versions, psql's two-part one included.
func TestSQLPacksShipped(t *testing.T) {
	for _, c := range []struct {
		id, hostEnv, version, outside string
		creds, added                  []string
		prefixes, words               []string
	}{
		{"sqlcmd", "SQLCMDSERVER", "1.11.0", "2.0.0", []string{"SQLCMDUSER", "SQLCMDPASSWORD"},
			[]string{"--disable-variable-substitution", "--application-intent ReadOnly", "--encrypt-connection=<encrypt>"}, []string{":", "!"}, []string{"ED", "EXIT", "QUIT", "RESET", "ON"}},
		{"psql", "PGHOST", "17.12", "13.9", []string{"PGUSER", "PGPASSWORD"},
			[]string{"--no-psqlrc", "--no-password"}, []string{`\`}, nil},
	} {
		t.Run(c.id, func(t *testing.T) {
			p, err := pack.Load("../../packs/" + c.id)
			if err != nil {
				t.Fatal(err)
			}
			g, err := p.Grammar()
			if err != nil {
				t.Fatal(err)
			}
			cmd := g.FlagsOnlyCommand()
			if cmd == nil || cmd.Path != "query" || len(g.Commands) != 1 || len(cmd.Arguments) != 0 {
				t.Fatalf("the flags-only command: %+v", cmd)
			}
			if cmd.Operation != "read" || cmd.Risk != "high" || !cmd.FreeForm || cmd.SecondaryKind() != "database" || !cmd.Target.Secondary.Required {
				t.Errorf("query: %s, %s, free-form %t, secondary %+v", cmd.Operation, cmd.Risk, cmd.FreeForm, cmd.Target.Secondary)
			}
			var added []string
			for _, a := range cmd.AddedFlags {
				added = append(added, a.Text())
			}
			if strings.Join(added, ",") != strings.Join(c.added, ",") {
				t.Errorf("added flags %q, want %q", added, c.added)
			}
			var query *pack.Flag
			for _, f := range cmd.AllFlags {
				if f.FreeForm {
					query = f
				}
			}
			if query == nil || !query.Required || query.Repeatable || query.MaxLength == nil || *query.MaxLength != 4000 || query.RefusedStart == nil ||
				strings.Join(query.RefusedStart.Prefixes, " ") != strings.Join(c.prefixes, " ") || strings.Join(query.RefusedStart.Words, " ") != strings.Join(c.words, " ") {
				t.Errorf("the query flag: %+v", query)
			}
			if p.Connection.Host.Env != c.hostEnv || p.Connection.Host.Target != "server" || p.ParentKind("database") != "server" || !p.TargetKind("server").HasEnvironments {
				t.Errorf("connection host %+v, targets %+v", p.Connection.Host, p.Targets)
			}
			if strings.Join(p.Connection.Credential.Variables, ",") != strings.Join(c.creds, ",") || !p.NeedsCredential() {
				t.Errorf("credential variables %v", p.Connection.Credential.Variables)
			}
			if r := p.ContainerProblem(); !strings.Contains(r, "D100") || !strings.Contains(r, "local core") {
				t.Errorf("container refusal %q", r)
			}
			if p.Onboarding != nil {
				t.Error("an onboarding block")
			}
			if ref, ok, err := p.GrammarFor(c.version); err != nil || !ok || ref.Grammar != g {
				t.Errorf("version %s: verified %t, %v", c.version, ok, err)
			}
			if _, ok, _ := p.GrammarFor(c.outside); ok {
				t.Errorf("version %s is inside the grammar's range", c.outside)
			}
		})
	}
	// A two-part version is MAJOR.MINOR.0 for ranges too.
	for _, c := range []struct {
		v, rng string
		in     bool
	}{{"17.12", ">=14.0.0 <19.0.0", true}, {"18.0", "<18.0.0", false}, {"18.0", "=18.0.0", true}, {"14.0", ">14.0.0", false}} {
		if in, err := pack.VersionInRange(c.v, c.rng); err != nil || in != c.in {
			t.Errorf("%s in %s: %t %v, want %t", c.v, c.rng, in, err, c.in)
		}
	}
	for _, rng := range []string{">=17.12 <18.0.0", ">=17.12"} {
		if err := pack.CheckVersionRange(rng); err == nil {
			t.Errorf("the range %q with a two-part bound was accepted", rng)
		}
	}
}

// sqlEdit loads a copy of a shipped SQL pack with edits and returns the
// error.
func sqlEdit(t *testing.T, id string, edits ...edit) error {
	t.Helper()
	_, err := pack.Load(copyPack(t, id, edits))
	return err
}

// psqlGrammar is the file of the psql pack's grammar.
const psqlGrammar = "grammar/14-18.yaml"

// a word command for the psql grammar, beside its flags-only query.
const psqlWordCommand = "\n  - path: other\n    summary: A word command.\n    operation: read\n    risk: low\n    target: {required: false, from: []}\n"

// TestFlagsOnlyLoader: one flags-only command per grammar, in a CLI pack,
// with no positional arguments and with an added or required flag; a word
// command beside it loads.
func TestFlagsOnlyLoader(t *testing.T) {
	queryAt := "commands:\n  - path: query\n"
	for _, c := range []struct {
		name  string
		edits []edit
		want  string
	}{
		{"two flags-only commands", []edit{{psqlGrammar, queryAt, "commands:\n  - path: other\n    summary: Another.\n    operation: read\n    risk: low\n    flags_only: true\n    target: {required: false, from: []}\n    added_flags: [{long: --no-psqlrc}]\n  - path: query\n"}},
			`"other" and "query" are both flags-only`},
		{"a positional argument", []edit{{psqlGrammar, "    added_flags:\n", "    arguments:\n      - {name: db, type: string, required: true}\n    added_flags:\n"}},
			"takes no positional arguments"},
		{"no added and no required flag", []edit{
			{psqlGrammar, "    added_flags:\n      - { long: --no-psqlrc, short: -X }\n      - { long: --no-password, short: -w }\n", ""},
			{psqlGrammar, "        required: true\n        max_length: 4000\n", "        max_length: 4000\n"}},
			"needs an added flag (added_flags) or a required flag"},
		{"flags_only is a bool", []edit{{psqlGrammar, "    flags_only: true\n", "    flags_only: maybe\n"}}, "flags_only"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := sqlEdit(t, "psql", c.edits...); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("got %v, want %q", err, c.want)
			}
		})
	}
	// A word command beside the flags-only one: a typed word is never an
	// argument of the flags-only command, so the two cannot be confused.
	p, err := pack.Load(copyPack(t, "psql", []edit{{psqlGrammar, "\n  - path: query\n", psqlWordCommand + "\n  - path: query\n"}}))
	if err != nil {
		t.Fatal(err)
	}
	g, _ := p.Grammar()
	if fo := g.FlagsOnlyCommand(); fo == nil || fo.Path != "query" || g.FindCommand("other").FlagsOnly {
		t.Errorf("flags-only command %+v", fo)
	}
}

// TestAddedFlagsLoader (D101): an added flag never shares a name with a flag
// of the command, is named once, and has a plain value that cannot be read
// as a flag or a file; only in CLI packs.
func TestAddedFlagsLoader(t *testing.T) {
	added := "      - { long: --no-password, short: -w }\n"
	for _, c := range []struct{ name, new, want string }{
		{"a long name of the command's flags", "      - { long: --csv }\n", "--csv is also a flag of the command"},
		{"a short name of the command's flags", "      - { long: --no-password, short: -A }\n", "-A is also a flag of the command"},
		{"a forbidden flag", "      - { long: --password }\n", "--password is also a flag of the command"},
		{"a long name twice", "      - { long: --no-psqlrc }\n", "--no-psqlrc is named twice"},
		{"a short name twice", "      - { long: --no-password, short: -X }\n", "-X is named twice"},
		{"a bad long name", "      - { long: -no-password }\n", "added_flags[1].long"},
		{"a bad short name", "      - { long: --no-password, short: -ww }\n", "added_flags[1].short"},
		{"a value like a flag", "      - { long: --no-password, value: -x }\n", "may not start with - or @"},
		{"a value naming a file", "      - { long: --no-password, value: \"@args\" }\n", "may not start with - or @"},
		{"a value with a tab", "      - { long: --no-password, value: \"a\\tb\" }\n", "added_flags[1].value"},
		{"a value with a line break", "      - { long: --no-password, value: \"a\\nb\" }\n", "added_flags[1].value"},
		{"a value with a bidi control", "      - { long: --no-password, value: \"a\\u202Eb\" }\n", "added_flags[1].value"},
		{"a value with a space at the end", "      - { long: --no-password, value: \"a \" }\n", "added_flags[1].value"},
		{"an unknown field", "      - { long: --no-password, fixed: true }\n", "fixed"},
		{"an empty entry", "      -\n", "added_flags[1]"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := sqlEdit(t, "psql", edit{psqlGrammar, added, c.new}); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("got %v, want %q", err, c.want)
			}
		})
	}
	// A value with spaces inside, and added flags on a word command, load.
	p, err := pack.Load(copyPack(t, "psql", []edit{
		{psqlGrammar, added, "      - { long: --no-password, value: \"read only\" }\n"},
		{psqlGrammar, "\n  - path: query\n", psqlWordCommand + "    added_flags: [{long: --quiet-mode}]\n\n  - path: query\n"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	g, _ := p.Grammar()
	if a := g.FindCommand("query").AddedFlag("--no-password"); a == nil || a.Text() != "--no-password read only" {
		t.Errorf("added flag %+v", a)
	}
	if a := g.FindCommand("query").AddedFlag("-X"); a == nil || a.Long != "--no-psqlrc" {
		t.Errorf("added flag by short name %+v", a)
	}
	if g.FindCommand("query").AddedFlag("") != nil {
		t.Error("an empty name found an added flag")
	}
}

// TestANSICommandLineLoader (D102): psql and rd are marked as programs that
// read an ANSI command line, and every flag and argument of their grammars
// is then ASCII only; Go and Node packs are not marked. In a marked pack the
// values the pack itself gives the program (added flag values, enum
// values, the version probe's arguments) must be ASCII.
func TestANSICommandLineLoader(t *testing.T) {
	packs, err := pack.LoadDir("../../packs")
	if err != nil {
		t.Fatal(err)
	}
	marked := 0
	for _, p := range packs {
		want := p.ID == "psql" || p.ID == "rd"
		if got := p.Executable != nil && p.Executable.ANSICommandLine; got != want {
			t.Errorf("%s: ansi_command_line %t", p.ID, got)
		}
		for _, ref := range p.Grammars {
			for _, cmd := range ref.Grammar.Commands {
				for _, f := range cmd.AllFlags {
					if f.ASCIIOnly != want {
						t.Errorf("%s %s %s: ASCII only %t", p.ID, cmd.Path, f.Long, f.ASCIIOnly)
					}
				}
				for _, a := range cmd.Arguments {
					if a.ASCIIOnly != want {
						t.Errorf("%s %s argument %s: ASCII only %t", p.ID, cmd.Path, a.Name, a.ASCIIOnly)
					}
				}
				if want {
					marked++
				}
			}
		}
	}
	if marked < 2 {
		t.Errorf("%d marked commands", marked)
	}
	for _, c := range []struct {
		name  string
		edits []edit
		want  string
	}{
		{"an added flag value", []edit{{psqlGrammar, "      - { long: --no-password, short: -w }\n", "      - { long: --no-password, short: -w, value: \"caf\\u00E9\" }\n"}},
			"added_flags[1].value: holds U+00E9"},
		{"an enum value", []edit{{psqlGrammar, "      - { long: --csv, type: bool }\n", "      - { long: --csv, type: bool }\n      - { long: --mode, type: enum, values: [a, \"\\u00EA\"] }\n"}},
			"values[1]: holds U+00EA"},
		{"a version argument", []edit{{"", "    args: [\"--version\"]\n", "    args: [\"--version\", \"\\uFF3C\"]\n"}},
			"executable.version.args[1]: holds U+FF3C"},
		{"the mark is a bool", []edit{{"", "  ansi_command_line: true\n", "  ansi_command_line: maybe\n"}}, "ansi_command_line"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := sqlEdit(t, "psql", c.edits...); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("got %v, want %q", err, c.want)
			}
		})
	}
	// Without the mark the same added flag value loads.
	if err := sqlEdit(t, "psql", edit{"", "  ansi_command_line: true\n", ""},
		edit{psqlGrammar, "      - { long: --no-password, short: -w }\n", "      - { long: --no-password, short: -w, value: \"caf\\u00E9\" }\n"}); err != nil {
		t.Errorf("an unmarked pack: %v", err)
	}
}

// TestRefusedStartLoader: only on a free-form string, at least one
// entry, each plain and given once (case aside); a prefix does not start
// with a space and a word holds only letters, digits and _.
func TestRefusedStartLoader(t *testing.T) {
	const sqlcmdGrammar = "grammar/1.x.yaml"
	start := "        refused_start:\n          prefixes: [\":\", \"!\"]\n          words: [ED, EXIT, QUIT, RESET, \"ON\"]\n"
	for _, c := range []struct{ name, new, want string }{
		{"empty", "        refused_start: {}\n", "lists at least one prefix or word"},
		{"an empty prefix", "        refused_start: {prefixes: [\"\"]}\n", "refused_start.prefixes[0]"},
		{"a prefix starting with a space", "        refused_start: {prefixes: [\" :\"]}\n", "starts with a space"},
		{"a prefix with a control character", "        refused_start: {prefixes: [\":\\x1b\"]}\n", "refused_start.prefixes[0]"},
		{"a prefix with a bidi control", "        refused_start: {prefixes: [\"\\u202E:\"]}\n", "refused_start.prefixes[0]"},
		{"a word with a space", "        refused_start: {words: [\"ON ERROR\"]}\n", "is not a letter, digit or _"},
		{"a word with a bracket", "        refused_start: {words: [\"EXIT(\"]}\n", "is not a letter, digit or _"},
		{"a word with a colon", "        refused_start: {words: [\":r\"]}\n", "is not a letter, digit or _"},
		{"a word twice, case aside", "        refused_start: {words: [EXIT, exit]}\n", `"exit" is listed twice`},
		{"a prefix twice", "        refused_start: {prefixes: [\":\", \":\"]}\n", `":" is listed twice`},
		{"an unknown field", "        refused_start: {prefixes: [\":\"], suffixes: [x]}\n", "suffixes"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := sqlEdit(t, "sqlcmd", edit{sqlcmdGrammar, start, c.new}); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("got %v, want %q", err, c.want)
			}
		})
	}
	// Not on a value that is not free-form, nor on a json value.
	err := sqlEdit(t, "sqlcmd", edit{sqlcmdGrammar, "{ long: --column-separator, short: -s, type: string, max_length: 1 }",
		"{ long: --column-separator, short: -s, type: string, max_length: 1, refused_start: {prefixes: [x]} }"})
	if err == nil || !strings.Contains(err.Error(), "refused_start: is for a free_form string value") {
		t.Errorf("refused_start on a value that is not free-form: %v", err)
	}
}
