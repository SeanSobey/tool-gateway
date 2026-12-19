package discover

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/pack"
)

// The listings captured from sf 2.126.4 and twg 1.4.6 live in the packs
// they were written for; the later versions in testdata are made by hand
// for these tests (see testdata/README.md).
var (
	sfOld       = filepath.Join("..", "..", "packs", "sf", "listing", "sf-2.126.4-commands.json")
	sfNew       = filepath.Join("testdata", "sf-2.130.0-commands.json")
	twgOldMap   = filepath.Join("..", "..", "packs", "twg", "listing", "twg-1.4.6-help-map.json")
	twgOldDesc  = filepath.Join("..", "..", "packs", "twg", "listing", "twg-1.4.6-describe")
	twgNewMap   = filepath.Join("testdata", "twg-1.5.0-help-map.json")
	twgNewDesc  = filepath.Join("testdata", "twg-1.5.0-describe")
	sfForbidden = map[string]string{
		"--file": "Reads a local file.", "--flags-dir": "Reads local files.", "--output-file": "Writes a local file.",
		"--output-dir": "Writes local files.",
	}
)

func readSF(t *testing.T, path string) *Listing {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	l, err := ReadSF(data)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func readTwg(t *testing.T, mapPath, desc string) *Listing {
	t.Helper()
	data, err := os.ReadFile(mapPath)
	if err != nil {
		t.Fatal(err)
	}
	l, err := ReadTwg(data, desc)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestReadSF(t *testing.T) {
	l := readSF(t, sfOld)
	if len(l.Commands) != 9 || l.HasMarker {
		t.Fatalf("%d commands, marker %t", len(l.Commands), l.HasMarker)
	}
	q := l.Commands["data query"]
	if q == nil || q.Access != AccessNone || !q.Described {
		t.Fatalf("data query: %+v", q)
	}
	want := map[string]Flag{
		"--query":           {Long: "--query", Short: "-q", Type: TypeString},
		"--target-org":      {Long: "--target-org", Short: "-o", Type: TypeString, Required: true},
		"--use-tooling-api": {Long: "--use-tooling-api", Short: "-t", Type: TypeBool},
		"--result-format":   {Long: "--result-format", Short: "-r", Type: TypeEnum, Values: []string{"human", "csv", "json"}},
	}
	for long, w := range want {
		f := q.Flag(long)
		if f == nil || !reflect.DeepEqual(*f, w) {
			t.Errorf("%s: got %+v, want %+v", long, f, w)
		}
	}
	for _, hidden := range []string{"--loglevel", "--perflog"} {
		if q.Flag(hidden) != nil {
			t.Errorf("hidden or deprecated flag %s was read", hidden)
		}
	}
	if l.Commands["apex get log"] == nil || l.Commands["apex run"] == nil {
		t.Error("apex commands missing")
	}
}

func TestReadSFRefusesJunk(t *testing.T) {
	for _, in := range []string{``, `{}`, `[]`, `[{"id":"Data:Query"}]`, `[{"id":"data:../x"}]`} {
		if _, err := ReadSF([]byte(in)); err == nil {
			t.Errorf("%q: accepted", in)
		}
	}
}

func TestReadTwg(t *testing.T) {
	l := readTwg(t, twgOldMap, twgOldDesc)
	if !l.HasMarker {
		t.Fatal("the help map marks writes")
	}
	for path, access := range map[string]string{
		"jira workitem get": AccessRead, "jira workitem query": AccessRead, "jira workitem create": AccessWrite,
		"confluence content get": AccessRead, "confluence content trash": AccessWrite, "insights query sql": AccessUnknown,
		"rovo search": AccessRead, "login": AccessWrite, "whoami": AccessRead,
	} {
		c := l.Commands[path]
		if c == nil || c.Access != access {
			t.Errorf("%s: got %+v, want access %s", path, c, access)
		}
	}
	q := l.Commands["jira workitem query"]
	if !q.Described || len(q.Args) != 1 || q.Args[0].Name != "jql" || q.Args[0].Required {
		t.Fatalf("jira workitem query: %+v %+v", q, q.Args)
	}
	if f := q.Flag("--jql"); f == nil || f.Type != TypeString {
		t.Errorf("--jql: %+v", f)
	}
	if f := l.Commands["jira workitem get"].Flag("--id"); f == nil || !f.Repeatable {
		t.Errorf("--id should repeat: %+v", f)
	}
	if f := l.Commands["confluence content list"].Flag("--status"); f == nil || f.Type != TypeEnum || strings.Join(f.Values, "|") != "current|archived" {
		t.Errorf("--status: %+v", f)
	}
	if l.Commands["jira workitem create"].Described {
		t.Error("a command with no describe file has no flags")
	}
	var site *Flag
	for _, g := range l.Globals {
		if g.Long == "--site" {
			site = g
		}
	}
	if site == nil || site.Short != "-s" || site.Type != TypeString {
		t.Errorf("--site: %+v", site)
	}
}

// writePack writes a pack around a generated grammar and loads it, so the
// draft is shown to be in the pack format.
func writePack(t *testing.T, id string, targets []string, grammar []byte) *pack.Pack {
	t.Helper()
	dir := filepath.Join(t.TempDir(), id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var kinds strings.Builder
	for _, k := range targets {
		kinds.WriteString("  - kind: " + k + "\n")
	}
	py := "schema: tg-pack/v0\nid: " + id + "\ntitle: Draft\nadapter: cli\ncommand: " + id + "\nexecutable:\n  windows: x.exe\n  linux: x\n  version:\n    args: [--version]\n    pattern: '(\\d+\\.\\d+\\.\\d+)'\ntargets:\n" +
		kinds.String() + "limits:\n  timeout_seconds: 10\n  max_output_bytes: 1000\n  concurrency: 1\ngrammars:\n  - file: grammar.yaml\n    versions: \">=1.0.0 <2.0.0\"\ntests:\n  - tests.yaml\n"
	for name, content := range map[string][]byte{"pack.yaml": []byte(py), "grammar.yaml": grammar, "tests.yaml": []byte("schema: tg-pack-tests/v0\n")} {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	p, err := pack.Load(dir)
	if err != nil {
		t.Fatalf("the draft does not load: %v\n%s", err, grammar)
	}
	return p
}

func TestGenerateSF(t *testing.T) {
	l := readSF(t, sfOld)
	out, err := Generate(l, Options{Pack: "sfdraft", Versions: ">=1.0.0 <2.0.0",
		Commands: []string{"data query", "sobject describe", "apex run", "org list"},
		Reads:    []string{"data query", "sobject describe"},
		Forbid:   sfForbidden, Targets: map[string]string{"--target-org": "org"}})
	if err != nil {
		t.Fatal(err)
	}
	g, err := writePack(t, "sfdraft", []string{"org"}, out).Grammar()
	if err != nil {
		t.Fatal(err)
	}
	ops := map[string]string{}
	for _, c := range g.Commands {
		ops[c.Path] = c.Operation
	}
	// D146: org list is a write with no target flag, so it is left out,
	// and named in a comment; apex run keeps the write contract.
	want := map[string]string{"data query": "read", "sobject describe": "read", "apex run": "write"}
	if !reflect.DeepEqual(ops, want) {
		t.Fatalf("operations %v, want %v", ops, want)
	}
	if a := g.FindCommand("apex run"); a.Risk != "high" || !a.Target.Required || strings.Join(a.Target.From, ",") != "flag:target-org" || a.CacheSeconds != 0 {
		t.Errorf("apex run: risk %s, target %+v, cache %d", a.Risk, a.Target, a.CacheSeconds)
	}
	for _, r := range []string{"data query", "sobject describe"} {
		if c := g.FindCommand(r); c.Risk != "medium" {
			t.Errorf("%s: risk %s, want medium", r, c.Risk)
		}
	}
	if !bytes.Contains(out, []byte("# Left out: org list: a write needs a required target: add it by hand (the listing shows no target flag for it).\ncommands:")) ||
		bytes.Contains(out, []byte("path: org list")) {
		t.Errorf("org list should be left out and named:\n%s", out)
	}
	q := g.FindCommand("data query")
	if !q.Target.Required || strings.Join(q.Target.From, ",") != "flag:target-org" {
		t.Errorf("target %+v", q.Target)
	}
	for _, long := range []string{"--file", "--flags-dir", "--output-file"} {
		if f := q.FlagByLong(long); f == nil || f.Forbidden == "" {
			t.Errorf("%s should be forbidden: %+v", long, f)
		}
	}
	if f := q.FlagByLong("--target-org"); f == nil || f.Target != "org" || f.Short != "-o" {
		t.Errorf("--target-org: %+v", f)
	}
	if !bytes.Contains(out, []byte("risk: high # review: a write is high or critical")) || !bytes.Contains(out, []byte("no read or write marker")) {
		t.Errorf("the draft should say what to review:\n%s", out)
	}
}

func TestGenerateNeverInventsARead(t *testing.T) {
	sf := readSF(t, sfOld)
	out, err := Generate(sf, Options{Pack: "sfdraft", Versions: ">=1.0.0 <2.0.0", Commands: []string{"data query"}, Targets: map[string]string{"--target-org": "org"}})
	if err != nil {
		t.Fatal(err)
	}
	if g, _ := writePack(t, "sfdraft", []string{"org"}, out).Grammar(); len(g.Commands) != 1 || g.Commands[0].Operation != "write" || g.Commands[0].Risk != "high" {
		t.Errorf("an sf command not stated a read: %+v", g.Commands[0])
	}
	// With no target flag it is a write that cannot keep the write contract
	// (D146): left out, and with nothing else named there is no draft.
	if _, err := Generate(sf, Options{Pack: "sfdraft", Versions: ">=1.0.0 <2.0.0", Commands: []string{"data query"}}); err == nil ||
		err.Error() != "every command named is a write with no target flag (data query); a write needs a required target: add it by hand" {
		t.Errorf("a write with no target flag, alone: %v", err)
	}
	twg := readTwg(t, twgOldMap, twgOldDesc)
	for _, path := range []string{"jira workitem create", "insights query sql"} {
		if _, err := Generate(twg, Options{Pack: "twgdraft", Versions: ">=1.0.0 <2.0.0", Commands: []string{path}, Reads: []string{path}}); err == nil {
			t.Errorf("%s: a --read overruled the listing's marker", path)
		}
	}
	if _, err := Generate(sf, Options{Pack: "x", Versions: "1.0.0", Commands: []string{"data nosuch"}}); err == nil {
		t.Error("a command not in the listing was accepted")
	}
}

func TestGenerateTwg(t *testing.T) {
	l := readTwg(t, twgOldMap, twgOldDesc)
	out, err := Generate(l, Options{Pack: "twgdraft", Versions: ">=1.0.0 <2.0.0",
		Commands: []string{"jira workitem get", "jira workitem query", "confluence content list", "jira workitem create"},
		Forbid:   map[string]string{"--output-file": "Writes a local file."},
		Targets:  map[string]string{"--site": "site"}})
	if err != nil {
		t.Fatal(err)
	}
	g, err := writePack(t, "twgdraft", []string{"site"}, out).Grammar()
	if err != nil {
		t.Fatal(err)
	}
	for path, op := range map[string]string{"jira workitem get": "read", "jira workitem query": "read", "confluence content list": "read", "jira workitem create": "write"} {
		c := g.FindCommand(path)
		if c == nil || c.Operation != op {
			t.Errorf("%s: %+v", path, c)
			continue
		}
		if strings.Join(c.Target.From, ",") != "flag:site" || !c.Target.Required {
			t.Errorf("%s: target %+v", path, c.Target)
		}
		// D146: a write is high risk; a read stays medium for review.
		if wantRisk := map[string]string{"read": "medium", "write": "high"}[op]; c.Risk != wantRisk {
			t.Errorf("%s: risk %s, want %s", path, c.Risk, wantRisk)
		}
	}
	if bytes.Contains(out, []byte("Left out:")) {
		t.Errorf("no command should be left out:\n%s", out)
	}
	if f := g.SharedFlags["output_file"]; f == nil || f.Forbidden == "" {
		t.Errorf("--output-file should be a forbidden shared flag: %+v", f)
	}
	if f := g.FindCommand("confluence content list").FlagByLong("--content-type"); f == nil || f.Type != "enum" {
		t.Errorf("--content-type: %+v", f)
	}
}

func TestDiffSF(t *testing.T) {
	d := Diff(readSF(t, sfOld), readSF(t, sfNew))
	if !reflect.DeepEqual(d.Added, []string{"data export tree"}) || !reflect.DeepEqual(d.Removed, []string{"apex list log"}) {
		t.Fatalf("added %v, removed %v", d.Added, d.Removed)
	}
	byPath := map[string]Change{}
	for _, c := range d.Changed {
		byPath[c.Path] = c
	}
	if len(byPath) != 2 {
		t.Fatalf("changed: %+v", d.Changed)
	}
	q := byPath["data query"]
	if !reflect.DeepEqual(q.FlagsAdded, []string{"--bulk"}) || !reflect.DeepEqual(q.FlagsRemoved, []string{"--all-rows"}) ||
		!reflect.DeepEqual(q.FlagsChanged, []string{"--result-format: values human|csv|json -> human|csv|json|csv-bom", "--use-tooling-api: type bool -> string"}) {
		t.Errorf("data query: %+v", q)
	}
	if s := byPath["sobject describe"]; !reflect.DeepEqual(s.FlagsChanged, []string{`--sobject: short "-s" -> "-o"`}) {
		t.Errorf("sobject describe: %+v", s)
	}
	var buf bytes.Buffer
	d.Write(&buf)
	for _, line := range []string{"+ data export tree", "- apex list log", "~ data query", "    flag removed: --all-rows", "1 added, 1 removed, 2 changed"} {
		if !strings.Contains(buf.String(), line+"\n") {
			t.Errorf("missing %q in:\n%s", line, buf.String())
		}
	}
	if same := Diff(readSF(t, sfOld), readSF(t, sfOld)); len(same.Added)+len(same.Removed)+len(same.Changed) != 0 {
		t.Errorf("a listing differs from itself: %+v", same)
	}
}

func TestDiffTwg(t *testing.T) {
	d := Diff(readTwg(t, twgOldMap, twgOldDesc), readTwg(t, twgNewMap, twgNewDesc))
	if !reflect.DeepEqual(d.Added, []string{"jira workitem summarize"}) || !reflect.DeepEqual(d.Removed, []string{"confluence search text"}) {
		t.Fatalf("added %v, removed %v", d.Added, d.Removed)
	}
	byPath := map[string]Change{}
	for _, c := range d.Changed {
		byPath[c.Path] = c
	}
	if c := byPath["jira workitem search"]; c.Access != "read -> write" {
		t.Errorf("jira workitem search: %+v", c)
	}
	if c := byPath["jira workitem query"]; !reflect.DeepEqual(c.FlagsAdded, []string{"--order-by"}) || !reflect.DeepEqual(c.FlagsRemoved, []string{"--last"}) {
		t.Errorf("jira workitem query: %+v", c)
	}
	if c := byPath["confluence content list"]; len(c.FlagsChanged) != 1 || !strings.Contains(c.FlagsChanged[0], "current|archived -> current|archived|draft") {
		t.Errorf("confluence content list: %+v", c)
	}
	if d.GlobalsChanged == nil || !reflect.DeepEqual(d.GlobalsChanged.FlagsAdded, []string{"--profile"}) {
		t.Errorf("globals: %+v", d.GlobalsChanged)
	}
	if len(byPath) != 3 {
		t.Errorf("changed: %+v", d.Changed)
	}
}
