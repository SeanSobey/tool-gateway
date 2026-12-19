package pack_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/packfixture"
)

func TestLoadFixture(t *testing.T) {
	dir, err := packfixture.Write(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := pack.Load(dir)
	if err != nil {
		t.Fatalf("fixture does not load: %v", err)
	}
	g, err := p.Grammar()
	if err != nil {
		t.Fatal(err)
	}
	cmd := g.FindCommand("item list")
	if cmd == nil {
		t.Fatal("item list not found")
	}
	var order []string
	for _, f := range cmd.AllFlags {
		order = append(order, f.Long)
	}
	if got := strings.Join(order[:3], " "); got != "--repo --group --all" {
		t.Errorf("flag order: got %q", got)
	}
	if cmd.FlagByName("repo") == nil || cmd.FlagByName("count") == nil {
		t.Error("flag names not set")
	}
}

func TestLoadRealPacks(t *testing.T) {
	packs, err := pack.LoadDir(filepath.Join("..", "..", "packs"))
	if err != nil {
		t.Fatal(err)
	}
	if len(packs) == 0 {
		t.Fatal("no packs found")
	}
	// Teams is left out of a core in a container (D63, D67), and so
	// are the SQL packs for now (D100); every other pack is available there.
	for _, p := range packs {
		if got := p.ContainerRefusal() != ""; got != (p.ID == "m365" || p.ID == "sqlcmd" || p.ID == "psql") {
			t.Errorf("pack %s: refused in a container is %t", p.ID, got)
		}
	}
}

// TestValidationErrors changes one thing in one file of the fixture and checks
// that loading fails with the file and the field path in the message.
func TestValidationErrors(t *testing.T) {
	tests := []struct {
		name string
		file string
		old  string
		new  string
		want []string // substrings of the error
	}{
		{"unknown field in a flag", "grammar.yaml",
			"{ long: --all, short: -A, type: bool }", "{ long: --all, short: -A, type: bool, colour: red }",
			[]string{"grammar.yaml", "commands[0].flags[0].colour", "unknown field"}},
		{"unknown top-level field in pack", "pack.yaml",
			"title: Demo\n", "title: Demo\nowner: me\n",
			[]string{"pack.yaml", "owner", "unknown field"}},
		{"unknown field in a shared flag", "grammar.yaml",
			"    format: group-path\n", "    format: group-path\n    hidden: true\n",
			[]string{"shared_flags.group.hidden", "unknown field"}},
		{"wrong pack schema", "pack.yaml",
			"schema: tg-pack/v0", "schema: tg-pack/v1",
			[]string{"pack.yaml", "schema", "tg-pack/v0"}},
		{"wrong grammar schema", "grammar.yaml",
			"schema: tg-grammar/v0", "schema: tg-grammar/v9",
			[]string{"grammar.yaml", "schema"}},
		{"grammar for another pack", "grammar.yaml",
			"pack: demo", "pack: other",
			[]string{"grammar.yaml", "pack"}},
		{"versions differ from pack.yaml", "grammar.yaml",
			"versions: \">=1.0.0 <2.0.0\"", "versions: \">=1.0.0\"",
			[]string{"grammar.yaml", "versions"}},
		{"use names a missing shared flag", "grammar.yaml",
			"use: [repo, group]", "use: [repo, group, nope]",
			[]string{"commands[0].use[2]", "not in shared_flags"}},
		{"target from a missing flag", "grammar.yaml",
			"from: [flag:repo, flag:group, hint:git_remote]", "from: [flag:repo, flag:nope, hint:git_remote]",
			[]string{"commands[0].target.from[1]", "no flag named"}},
		{"target from a flag that names no target", "grammar.yaml",
			"from: [flag:repo, flag:group, hint:git_remote]", "from: [flag:repo, flag:group, flag:all, hint:git_remote]",
			[]string{"commands[0].target.from[2]", "does not name a target"}},
		{"target from an unknown hint", "grammar.yaml",
			"from: [flag:repo, flag:group, hint:git_remote]", "from: [flag:repo, flag:group, hint:cwd]",
			[]string{"commands[0].target.from[2]", "unknown hint"}},
		{"target from a missing argument", "grammar.yaml",
			"from: [argument:repository, hint:git_remote]", "from: [argument:repo, hint:git_remote]",
			[]string{"commands[2].target.from[0]", "no argument named"}},
		{"hint before a flag source", "grammar.yaml",
			"from: [flag:repo, flag:group, hint:git_remote]", "from: [hint:git_remote, flag:repo, flag:group]",
			[]string{"commands[0].target.from", "before hints"}},
		{"bad source form", "grammar.yaml",
			"from: [flag:repo, flag:group, hint:git_remote]", "from: [flag:repo, flag:group, env:X]",
			[]string{"commands[0].target.from[2]", "must be flag:"}},
		{"target flag not listed as a source", "grammar.yaml",
			"from: [flag:repo, flag:group, hint:git_remote]", "from: [flag:repo, hint:git_remote]",
			[]string{"commands[0].target.from", "flag --group names a target"}},
		{"duplicate long flag", "grammar.yaml",
			"{ long: --count, short: -n,", "{ long: --all, short: -n,",
			[]string{"commands[0]", "flag --all is defined twice"}},
		{"duplicate short flag", "grammar.yaml",
			"{ long: --count, short: -n,", "{ long: --count, short: -A,",
			[]string{"commands[0]", "short flag -A"}},
		{"short flag clashes with a shared flag", "grammar.yaml",
			"{ long: --count, short: -n,", "{ long: --count, short: -R,",
			[]string{"commands[0]", "short flag -R"}},
		{"enum without values", "grammar.yaml",
			"{ long: --sort, type: enum, values: [asc, desc] }", "{ long: --sort, type: enum }",
			[]string{"commands[0].flags[4].values", "at least one value"}},
		{"values on a non-enum", "grammar.yaml",
			"{ long: --name, type: string, max_length: 5 }", "{ long: --name, type: string, values: [a] }",
			[]string{"commands[0].flags[5].values", "only an enum"}},
		{"unknown type", "grammar.yaml",
			"{ long: --since, type: date }", "{ long: --since, type: time }",
			[]string{"commands[0].flags[3].type"}},
		{"unknown format", "grammar.yaml",
			"    format: group-path\n", "    format: url\n",
			[]string{"shared_flags.group.format"}},
		{"unknown target kind", "grammar.yaml",
			"    target: group\n", "    target: org\n",
			[]string{"shared_flags.group.target", "not a target kind"}},
		{"bad long name", "grammar.yaml",
			"{ long: --all,", "{ long: -all,",
			[]string{"commands[0].flags[0].long"}},
		{"bundled short name", "grammar.yaml",
			"short: -A,", "short: -Ab,",
			[]string{"commands[0].flags[0].short"}},
		{"bad operation", "grammar.yaml",
			"operation: read\n    risk: low\n    target:\n      required: true", "operation: browse\n    risk: low\n    target:\n      required: true",
			[]string{"commands[0].operation"}},
		{"duplicate command", "grammar.yaml",
			"path: item show", "path: item view",
			[]string{"commands[3].path", "listed twice"}},
		{"optional argument before another", "grammar.yaml",
			"{ name: id, type: int, required: true, min: 1 }", "{ name: id, type: int, min: 1 }",
			[]string{"commands[3].arguments[0].required"}},
		{"default from a non-hint", "grammar.yaml",
			"default_from: \"hint:git_branch\"", "default_from: \"env:BRANCH\"",
			[]string{"commands[2].flags[0].default_from"}},
		{"forbidden and gateway_only", "grammar.yaml",
			"gateway_only: true }", "gateway_only: true, forbidden: no }",
			[]string{"commands[0].flags[6]", "both forbidden and gateway_only"}},
		{"grammar outside the pack", "pack.yaml",
			"file: grammar.yaml", "file: ../grammar.yaml",
			[]string{"pack.yaml", "grammars[0].file"}},
		{"missing grammar file", "pack.yaml",
			"file: grammar.yaml", "file: nope.yaml",
			[]string{"pack.yaml", "grammars[0].file"}},
		{"reserved command word", "pack.yaml",
			"command: demo", "command: parse",
			[]string{"pack.yaml", "command", "reserved"}},
		{"id differs from folder", "pack.yaml",
			"id: demo", "id: other",
			[]string{"pack.yaml", "id"}},
		{"cli pack without executable", "pack.yaml",
			"executable:\n  windows: demo.exe\n  linux: demo\n  version:\n    args: [\"--version\"]\n    pattern: 'demo (\\d+\\.\\d+\\.\\d+)'\n", "",
			[]string{"pack.yaml", "executable", "required"}},
		{"bad version range", "pack.yaml",
			"versions: \">=1.0.0 <2.0.0\"", "versions: \"latest\"",
			[]string{"pack.yaml", "grammars[0].versions"}},
		{"duplicate key", "pack.yaml",
			"title: Demo\n", "title: Demo\ntitle: Again\n",
			[]string{"pack.yaml", "already defined"}},
		{"second document", "pack.yaml",
			"tests:\n  - tests.yaml\n", "tests:\n  - tests.yaml\n---\nid: x\n",
			[]string{"pack.yaml", "more than one YAML document"}},
		{"wrong value type", "grammar.yaml",
			"{ long: --count, short: -n, type: int, min: 1, max: 10 }", "{ long: --count, short: -n, type: int, min: one, max: 10 }",
			[]string{"grammar.yaml", "commands[0].flags[1].min"}},
		// Free-form values and the backend's environment.
		{"free_form value on a command not marked", "grammar.yaml",
			"{ long: --name, type: string, max_length: 5 }", "{ long: --name, type: string, free_form: true }",
			[]string{"commands[0].free_form", "must be marked free_form"}},
		{"command marked free_form with no free_form value", "grammar.yaml",
			"    summary: List items.\n", "    summary: List items.\n    free_form: true\n",
			[]string{"commands[0].free_form", "none of its flags"}},
		{"free_form on an int", "grammar.yaml",
			"{ long: --count, short: -n, type: int, min: 1, max: 10 }", "{ long: --count, short: -n, type: int, min: 1, max: 10, free_form: true }",
			[]string{"commands[0].flags[1].free_form", "only a string"}},
		{"free_form on a forbidden flag", "grammar.yaml",
			"{ long: --web, short: -w, type: bool, forbidden: Opens a browser. }", "{ long: --web, short: -w, type: string, free_form: true, forbidden: Opens a browser. }",
			[]string{"commands[0].flags[7].free_form", "forbidden"}},
		{"free_form on a target", "grammar.yaml",
			"    format: group-path\n    target: group\n", "    format: group-path\n    target: group\n    free_form: true\n",
			[]string{"shared_flags.group.free_form", "cannot name a target"}},
		{"PATH set by a pack", "pack.yaml",
			"limits:\n", "environment:\n  set:\n    Path: x\nlimits:\n",
			[]string{"environment.set.Path", "PATH is not set here"}},
		{"PATH passed through", "pack.yaml",
			"limits:\n", "environment:\n  pass: [PATH]\nlimits:\n",
			[]string{"environment.pass[0]", "never passed through"}},
		{"a variable both set and passed", "pack.yaml",
			"limits:\n", "environment:\n  set:\n    NO_COLOR: \"1\"\n  pass: [NO_COLOR]\nlimits:\n",
			[]string{"environment.pass[0]", "also in environment.set"}},
		{"a program with a folder", "pack.yaml",
			"limits:\n", "environment:\n  path: [\"bin/node\"]\nlimits:\n",
			[]string{"environment.path[0]", "program name"}},
		{"a variable the pack declares never set", "pack.yaml",
			"limits:\n", "environment:\n  set:\n    SF_TARGET_ORG: prod.user@example.test\n  never: [SF_TARGET_ORG]\nlimits:\n",
			[]string{"environment.set.SF_TARGET_ORG", "environment.never"}},
		{"a variable the pack declares never passed, in another case", "pack.yaml",
			"limits:\n", "environment:\n  pass: [twg_site]\n  never: [TWG_SITE]\nlimits:\n",
			[]string{"environment.pass[0]", "may not be passed through"}},
		{"the connection's host variable passed through", "pack.yaml",
			"limits:\n", "connection:\n  host:\n    env: DEMO_HOST\nenvironment:\n  pass: [DEMO_HOST]\nlimits:\n",
			[]string{"environment.pass[0]", "connection.host.env"}},
		{"the isolated secret set by the pack", "pack.yaml",
			"limits:\n", "connection:\n  credential:\n    isolated:\n      secret_env: DEMO_TOKEN\nenvironment:\n  set:\n    DEMO_TOKEN: x\nlimits:\n",
			[]string{"environment.set.DEMO_TOKEN", "secret_env"}},
		{"an entry script outside the wrapper's folder", "pack.yaml",
			"  linux: demo\n", "  linux: demo\n  script:\n    windows: {interpreter: node, path: ../evil.js}\n",
			[]string{"executable.script.windows.path", "inside the wrapper's folder"}},
		{"an interpreter with a folder", "pack.yaml",
			"  linux: demo\n", "  linux: demo\n  script:\n    linux: {interpreter: /usr/bin/node, path: run.js}\n",
			[]string{"executable.script.linux.interpreter"}},
		{"never listed twice", "pack.yaml",
			"limits:\n", "environment:\n  never: [A_B, a_b]\nlimits:\n",
			[]string{"environment.never[1]"}},
		{"a program twice", "pack.yaml",
			"limits:\n", "environment:\n  path: [node, Node]\nlimits:\n",
			[]string{"environment.path[1]", "listed twice"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			content, ok := packfixture.Replace(packfixture.Files()[tc.file], tc.old, tc.new)
			if !ok {
				t.Fatalf("fixture %s does not contain %q", tc.file, tc.old)
			}
			dir, err := packfixture.Write(t.TempDir(), map[string]string{tc.file: content})
			if err != nil {
				t.Fatal(err)
			}
			_, err = pack.Load(dir)
			if err == nil {
				t.Fatal("expected an error, got none")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error does not mention %q:\n%v", w, err)
				}
			}
		})
	}
}

func TestEmptyFile(t *testing.T) {
	dir, err := packfixture.Write(t.TempDir(), map[string]string{"grammar.yaml": "# nothing\n"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pack.Load(dir); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("want an empty-file error, got %v", err)
	}
}

func TestLoadDirDuplicateCommand(t *testing.T) {
	root := t.TempDir()
	if _, err := packfixture.Write(root, nil); err != nil {
		t.Fatal(err)
	}
	// A second pack, "demo2", that claims the same command word.
	other := filepath.Join(root, "demo2")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range packfixture.Files() {
		content = strings.ReplaceAll(content, "id: demo", "id: demo2")
		content = strings.ReplaceAll(content, "pack: demo", "pack: demo2")
		if err := os.WriteFile(filepath.Join(other, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	packs, err := pack.LoadDir(root)
	if err == nil || !strings.Contains(err.Error(), `command "demo" is also used`) {
		t.Fatalf("want a duplicate command error, got %v", err)
	}
	if len(packs) != 1 {
		t.Errorf("want the first pack still loaded, got %d", len(packs))
	}
}

func TestLoadDirMissingPackFile(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := pack.LoadDir(root); err == nil || !strings.Contains(err.Error(), "empty/pack.yaml") {
		t.Fatalf("want a missing pack.yaml error, got %v", err)
	}
}

func TestCheckVersionRange(t *testing.T) {
	for _, good := range []string{">=1.115.0 <2.0.0", "1.2.3", "=1.0.0", ">0.1.0", ">=1.0.0-rc.1", "<2.0.0+build.5", ">=1.0.0-rc.1 <2.0.0"} {
		if err := pack.CheckVersionRange(good); err != nil {
			t.Errorf("%q refused: %v", good, err)
		}
	}
	// VersionInRange("0.0.0", r) stops at the first comparator that fails,
	// so the second comparator here is never read by it.
	for _, bad := range []string{"", " ", ">=1.0.0 garbage", "soon", ">=1.0", "<2.0.0 >=x.y.z", ">=", "1.2.3 ~1.2",
		">=1.0.0,<2.0.0", ">=1.0.0;<2.0.0", ">=1.2.3abc", "<2.0.0x", ">=1.0.0-", ">=1.0.0-rc_1", "=>1.0.0", "v1.0.0", ">=01.0.0+"} {
		if err := pack.CheckVersionRange(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestCompareVersions(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{{"1.115.0", "1.9.1", 1}, {"1.9.1", "1.115.0", -1}, {"v2.0.0", "2.0.0", 0}, {"1.2.3-rc.1", "1.2.3", 0}, {"0.0.4", "0.0.10", -1},
		// SQL packs: two parts read as MAJOR.MINOR.0 (psql's 17.12).
		{"17.12", "17.12.0", 0}, {"17.12", "17.11.9", 1}, {"v17.2", "17.10.0", -1}} {
		if got, err := pack.CompareVersions(c.a, c.b); err != nil || got != c.want {
			t.Errorf("%s against %s: %d %v, want %d", c.a, c.b, got, err, c.want)
		}
	}
	// Only digits make a two-part version: no suffix after the minor
	// number, no single part, no empty part.
	for _, bad := range []string{"", "unknown", "1", "1.", "1.2.", ".2", "1.2rc1", "1.2-beta", "1.x", "17.12 ", "a.b.c"} {
		if _, err := pack.CompareVersions(bad, "1.0.0"); err == nil {
			t.Errorf("%q read as a version", bad)
		}
	}
}

// TestInterpreterArgsAreRefused checks that an entry script's interpreter
// takes no switches: a pack that gives any, even an empty list, does not
// load, and says why.
func TestInterpreterArgsAreRefused(t *testing.T) {
	load := func(script string) error {
		content, ok := packfixture.Replace(packfixture.PackYAML, "  linux: demo\n", "  linux: demo\n  script:\n    linux: "+script+"\n")
		if !ok {
			t.Fatal("the fixture changed")
		}
		dir, err := packfixture.Write(t.TempDir(), map[string]string{"pack.yaml": content})
		if err != nil {
			t.Fatal(err)
		}
		_, err = pack.Load(dir)
		return err
	}
	if err := load("{interpreter: node, path: run.js}"); err != nil {
		t.Fatalf("a script with no interpreter args: %v", err)
	}
	for _, args := range []string{"[--no-deprecation]", "[-e, x]", "[--require=x]", "[]"} {
		err := load("{interpreter: node, args: " + args + ", path: run.js}")
		if err == nil || !strings.Contains(err.Error(), "executable.script.linux.args") || !strings.Contains(err.Error(), "no switches") {
			t.Errorf("args %s: %v", args, err)
		}
	}
}
