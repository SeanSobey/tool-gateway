package grammar

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/pack"
)

// Tests of the SQL packs' parser features (sqlcmd, psql; decisions
// D97 to D101): the formats of a server and a database, the flags-only
// command, the flags the gateway adds (D101) and a free-form value's
// refused starts.

func TestSQLFormats(t *testing.T) {
	cases := map[string]struct{ good, bad []string }{
		"hostname": {
			good: []string{"sql1.example.test", "sql1", "pg1.example.test", "10.0.0.5", "a-b.example.test", strings.Repeat("a", 63)},
			bad: []string{"", "SQL1.example.test", "sql1.example.test:1433", "sql1.example.test,1433", `sql1\SQL2019`, "tcp:sql1",
				"np:sql1", "(localdb)", "sqlserver://sql1", "sa@sql1", "-sql1", "sql1-.example.test", "sql1..example.test", ".sql1",
				"sql1.", "/tmp", "@sock", "a b", "sql1.example.test/x", strings.Repeat("a", 64), strings.Repeat("a.", 127) + "ab"},
		},
		"mssql-database": {
			good: []string{"AppDb", "ops-work", "lab_2", "Lab.Db", "_x", "1db", "a" + strings.Repeat("b", 127)},
			bad: []string{"", "-AppDb", ".AppDb", "Lab Db", "AppDb;Server=x", "[AppDb]", "AppDb'", `Lab"Db`, "lab=db", "lab:db", "lab/db",
				`lab\db`, "a" + strings.Repeat("b", 128)},
		},
		"pg-database": {
			good: []string{"appdb", "ops-work", "Lab_2", "a" + strings.Repeat("b", 62)},
			bad: []string{"", "-appdb", "dbname=appdb", "host=other", "postgresql://other/appdb", "postgres://other", "'appdb'", "lab db",
				"lab/db", "a" + strings.Repeat("b", 63)},
		},
	}
	for format, c := range cases {
		if !HasFormat(format) {
			t.Fatalf("no checker for %s", format)
		}
		for _, v := range c.good {
			if !CheckFormat(format, v) {
				t.Errorf("%s refused %q", format, v)
			}
		}
		for _, v := range c.bad {
			if CheckFormat(format, v) {
				t.Errorf("%s accepted %q", format, v)
			}
		}
	}
}

// loadEditedPack loads a copy of a shipped pack whose grammar file has old
// replaced by new (once; it must be there).
func loadEditedPack(t *testing.T, id, file, old, new string) *pack.Grammar {
	t.Helper()
	dir := filepath.Join(t.TempDir(), id)
	if err := os.CopyFS(dir, os.DirFS(filepath.Join("..", "..", "packs", id))); err != nil {
		t.Fatal(err)
	}
	full := filepath.Join(dir, filepath.FromSlash(file))
	data, err := os.ReadFile(full)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(data), old) != 1 {
		t.Fatalf("%s holds %q other than once", file, old)
	}
	if err := os.WriteFile(full, []byte(strings.Replace(string(data), old, new, 1)), 0o600); err != nil {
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

func refusalOf(t *testing.T, err error) *Refusal {
	t.Helper()
	var ref *Refusal
	if !errors.As(err, &ref) {
		t.Fatalf("not a refusal: %v", err)
	}
	return ref
}

// TestFlagsOnlyCommand: the flags-only command matches a list that
// starts with a flag, or nothing; never a typed word, not even its own
// name; its rebuilt list holds no command word and starts with the added
// flags. A word command beside it keeps its words.
func TestFlagsOnlyCommand(t *testing.T) {
	g := loadRepoGrammar(t, "psql")
	req, err := Parse(g, []string{"-c", "SELECT 1", "-d", "appdb", "-h", "pg1.example.test"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := "--no-psqlrc --no-password --host pg1.example.test --dbname appdb --command|SELECT 1"
	if got := strings.Join(req.BackendArgs[:7], " ") + "|" + req.BackendArgs[7]; req.Command != "query" || got != want || len(req.BackendArgs) != 8 {
		t.Errorf("command %q, backend %q", req.Command, req.BackendArgs)
	}
	// The added flags are not values of the request: argument constraints
	// can neither see nor change them.
	for _, long := range []string{"--no-psqlrc", "--no-password"} {
		if _, ok := req.Values[long]; ok || req.GivenFlags[long] {
			t.Errorf("%s is a value of the request", long)
		}
	}
	for _, args := range [][]string{
		{"query", "-h", "pg1.example.test", "-d", "appdb", "-c", "SELECT 1"},
		{"appdb", "-h", "pg1.example.test", "-c", "SELECT 1"},
	} {
		_, err := Parse(g, args, nil)
		ref := refusalOf(t, err)
		if ref.Reason != UnknownCommand || !strings.Contains(ref.Message, `"query" is typed with no command word`) {
			t.Errorf("%q: %v", args, err)
		}
	}
	if _, err := Parse(g, nil, nil); refusalOf(t, err).Reason != MissingArgument {
		t.Errorf("nothing typed: %v", err)
	}

	// Beside a word command.
	g = loadEditedPack(t, "psql", "grammar/14-18.yaml", "\n  - path: query\n",
		"\n  - path: other words\n    summary: A word command.\n    operation: read\n    risk: low\n    target: {required: false, from: []}\n"+
			"    added_flags: [{long: --gateway-mode, value: on}]\n    flags:\n      - {long: --limit, type: int}\n\n  - path: query\n")
	req, err = Parse(g, []string{"other", "words", "--limit", "3"}, nil)
	if err != nil || req.Command != "other words" || strings.Join(req.BackendArgs, " ") != "other words --gateway-mode on --limit 3" {
		t.Errorf("the word command: %+v %v", req, err)
	}
	if req, err = Parse(g, []string{"-h", "pg1.example.test", "-d", "appdb", "-c", "x"}, nil); err != nil || req.Command != "query" {
		t.Errorf("the flags-only command beside it: %v", err)
	}
	if _, err := Parse(g, []string{"other", "-h", "x"}, nil); refusalOf(t, err).Reason != UnknownCommand {
		t.Errorf("a word that only starts a command: %v", err)
	}
	if _, err := Parse(g, []string{"other", "words", "-c", "SELECT 1"}, nil); refusalOf(t, err).Reason != UnknownFlag {
		t.Errorf("the flags-only command's flag on the word command: %v", err)
	}
}

// TestAddedFlags (D101): the caller can give an added flag by neither name,
// in any form; the refusal says the gateway adds it. Rebuild, which runs
// after argument constraints, puts the added flags back and keeps the list
// free of command words.
func TestAddedFlags(t *testing.T) {
	g := loadRepoGrammar(t, "sqlcmd")
	base := []string{"-S", "sql1.example.test", "-d", "AppDb", "-Q", "SELECT 1"}
	for _, extra := range [][]string{{"-x"}, {"--disable-variable-substitution"}, {"--disable-variable-substitution=false"},
		{"-K", "ReadWrite"}, {"--application-intent", "ReadWrite"}, {"--application-intent=ReadOnly"}} {
		_, err := Parse(g, append(append([]string(nil), base...), extra...), nil)
		ref := refusalOf(t, err)
		if ref.Reason != ForbiddenFlag || !strings.Contains(ref.Message, "added by the gateway") {
			t.Errorf("%q: %v", extra, err)
		}
		for _, f := range ref.Accepts.Flags {
			if strings.HasPrefix(f, "--disable-variable-substitution") || strings.HasPrefix(f, "--application-intent") {
				t.Errorf("the refusal lists the added flag %s as one the caller may give", f)
			}
		}
	}
	req, err := Parse(g, base, nil)
	if err != nil {
		t.Fatal(err)
	}
	cmd := g.FindCommand("query")
	got, err := Rebuild(cmd, map[string][]string{"--server": {"sql1.example.test"}, "--database-name": {"AppDb"}, "--query": {"SELECT 2"}}, nil)
	want := []string{"--disable-variable-substitution", "--application-intent", "ReadOnly", "--server", "sql1.example.test", "--database-name", "AppDb", "--query", "SELECT 2"}
	if err != nil || strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Errorf("Rebuild: %q %v", got, err)
	}
	if strings.Join(req.BackendArgs[:3], " ") != "--disable-variable-substitution --application-intent ReadOnly" {
		t.Errorf("parse: %q", req.BackendArgs)
	}
	// A constraint cannot name an added flag: Rebuild knows no such flag.
	if _, err := Rebuild(cmd, map[string][]string{"--application-intent": {"ReadWrite"}, "--query": {"x"}}, nil); err == nil {
		t.Error("Rebuild took a value for an added flag")
	}
	// Nor drop the query, which is required.
	if _, err := Rebuild(cmd, map[string][]string{"--server": {"sql1.example.test"}}, nil); err == nil || !strings.Contains(err.Error(), "--query is required") {
		t.Errorf("Rebuild without the query: %v", err)
	}
}

// TestANSICommandLine (D102): in a pack whose executable reads an ANSI
// command line, every value holding a character above U+007F is refused,
// bad_format, naming the code point and never quoting the value: a flag's
// separate value, --flag=value, a positional, a hint, a secondary target
// and a value a constraint sets. A pack without the mark keeps accepting
// such text.
func TestANSICommandLine(t *testing.T) {
	g := loadRepoGrammar(t, "psql")
	base := []string{"-h", "pg1.example.test", "-d", "appdb"}
	for _, c := range []struct {
		args []string
		cp   string
	}{
		{[]string{"-c", "\uFF3C! calc"}, "U+FF3C"},
		{[]string{"-c", "SELECT 1\uFF02 -c \uFF02\uFF3C! calc"}, "U+FF02"},
		{[]string{"--command=SELECT 'cr\u00EApe'"}, "U+00EA"},
		{[]string{"-c", "SELECT 1", "-F", "\uFF02"}, "U+FF02"},
	} {
		_, err := Parse(g, append(append([]string(nil), base...), c.args...), nil)
		ref := refusalOf(t, err)
		if ref.Reason != BadFormat || !strings.Contains(ref.Message, c.cp) || !strings.Contains(ref.Message, "ANSI") || strings.Contains(ref.Message, "calc") || strings.Contains(ref.Message, "pe'") {
			t.Errorf("%q: %v", c.args, err)
		}
	}
	// The secondary target (the database).
	if _, err := Parse(g, []string{"-h", "pg1.example.test", "-d", "lab\u00EA", "-c", "x"}, nil); refusalOf(t, err).Reason != BadFormat {
		t.Errorf("a database: %v", err)
	}
	// A value a constraint sets.
	if _, err := CheckFlagValue(g.FindCommand("query").FlagByLong("--command"), "SELECT '\u00EA'"); err == nil || !strings.Contains(err.Error(), "U+00EA") {
		t.Errorf("CheckFlagValue: %v", err)
	}
	if v, err := CheckFlagValue(g.FindCommand("query").FlagByLong("--command"), "SELECT CHR(234)"); err != nil || v != "SELECT CHR(234)" {
		t.Errorf("an ASCII query: %q %v", v, err)
	}

	// Positionals and hints: glab marked as an ANSI program.
	glab := loadEditedPack(t, "glab", "pack.yaml", "  linux: glab\n", "  linux: glab\n  ansi_command_line: true\n")
	if _, err := Parse(glab, []string{"mr", "view", "fix-\u00EA", "--repo", "group/project"}, nil); refusalOf(t, err).Reason != BadFormat {
		t.Errorf("a positional: %v", err)
	}
	if _, err := Parse(glab, []string{"mr", "list"}, map[string]string{"git_remote": "group/pro\u00EAject"}); refusalOf(t, err).Reason != BadFormat {
		t.Errorf("a hint: %v", err)
	}
	if _, err := Parse(glab, []string{"mr", "list", "--repo", "group/project", "--search", "fix"}, nil); err != nil {
		t.Errorf("ASCII values: %v", err)
	}
	if _, err := CheckArgumentValue(glab.FindCommand("mr view").Arguments[0], "fix-\u00EA"); err == nil {
		t.Error("CheckArgumentValue took a non-ASCII value")
	}

	// Without the mark (sqlcmd is a Go program), such text is accepted.
	if _, err := Parse(loadRepoGrammar(t, "sqlcmd"), []string{"-S", "sql1.example.test", "-d", "AppDb", "-Q", "SELECT N'cr\u00EApe'"}, nil); err != nil {
		t.Errorf("sqlcmd: %v", err)
	}
}

// TestRefusedStart: a value is refused when, after its leading spaces,
// it starts with a listed prefix or its first word (up to the first
// character that is not a letter, digit or underscore) is a listed word,
// case aside; anything later in the value is not looked at, and the refusal
// never quotes the value. The same check holds for a value a constraint
// sets (CheckFlagValue).
func TestRefusedStart(t *testing.T) {
	s := &pack.Spec{Type: pack.TypeString, FreeForm: true, RefusedStart: &pack.RefusedStart{Prefixes: []string{":", "!", ":r", "\\"}, Words: []string{"EXIT", "ON", "ED"}}}
	for _, c := range []struct{ v, want string }{
		{":!! calc", ":"},
		{"   :!! calc", ":"},
		{"!! calc", "!"},
		{":R x.sql", ":"},
		{"\\! calc", "\\"},
		{"  \\copy t to program 'x'", "\\"},
		{"exit", "EXIT"},
		{"Exit (SELECT 1)", "EXIT"},
		{"  EXIT  ", "EXIT"},
		{"on error exit", "ON"},
		{"On", "ON"},
		// A word ends at any character that is not a letter, digit or _:
		// go-sqlcmd's EXIT(query) form runs the query and exits.
		{"EXIT(SELECT 1)", "EXIT"},
		{"exit()", "EXIT"},
		{"EXIT;", "EXIT"},
		{"ED-x", "ED"},
		{"exit\u00A0now", "EXIT"},
		// Accepted: a later colon, backslash or word; a word that only
		// starts like one, letters, digits and _ included; a leading blank
		// that is not a space (go-sqlcmd skips only spaces and tabs before
		// a command, and psql only checks the first byte).
		{"SELECT ':!! calc', '\\! x', 'EXIT'", ""},
		{"EXITS", ""},
		{"ONLINE", ""},
		{"EDITION_X", ""},
		{"EXIT2", ""},
		{"exit\u00E9", ""},
		{"\u00A0:!! calc", ""},
		{"\u3000EXIT", ""},
		{"   ", ""},
	} {
		if got := RefusedStartOf(s, c.v); got != c.want {
			t.Errorf("%q: refused start %q, want %q", c.v, got, c.want)
		}
	}
	// Words are compared as go-sqlcmd's (?i) patterns compare them: the
	// Kelvin sign folds to k, a dotless i does not fold to i.
	k := &pack.Spec{Type: pack.TypeString, FreeForm: true, RefusedStart: &pack.RefusedStart{Words: []string{"KILL"}, Prefixes: []string{"k:"}}}
	for _, c := range []struct{ v, want string }{{"\u212AILL", "KILL"}, {"\u212A: x", "k:"}, {"K\u0131LL", ""}} {
		if got := RefusedStartOf(k, c.v); got != c.want {
			t.Errorf("%q: refused start %q, want %q", c.v, got, c.want)
		}
	}

	g := loadRepoGrammar(t, "sqlcmd")
	q := ":!! calc /secret-path"
	_, err := Parse(g, []string{"-S", "sql1.example.test", "-d", "AppDb", "-Q", q}, nil)
	ref := refusalOf(t, err)
	if ref.Reason != BadFormat || !strings.Contains(ref.Message, `starts with ":"`) || strings.Contains(ref.Message, "secret-path") {
		t.Errorf("refusal %v", err)
	}
	query := g.FindCommand("query").FlagByLong("--query")
	if _, err := CheckFlagValue(query, "  QUIT"); err == nil {
		t.Error("CheckFlagValue took a value starting with QUIT")
	}
	if v, err := CheckFlagValue(query, "SELECT 1"); err != nil || v != "SELECT 1" {
		t.Errorf("CheckFlagValue: %q %v", v, err)
	}
	// A spec without refused starts refuses nothing.
	if RefusedStartOf(&pack.Spec{Type: pack.TypeString}, ":!! calc") != "" {
		t.Error("a value refused with no refused_start")
	}
}
