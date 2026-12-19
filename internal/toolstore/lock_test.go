package toolstore

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/pack"
)

func testPacks() map[string]*pack.Pack {
	return map[string]*pack.Pack{
		"fake": {ID: "fake", Adapter: pack.AdapterCLI, Executable: &pack.Executable{Windows: "fakebk.exe", Linux: "fakebk"},
			Grammars: []pack.GrammarRef{{File: "grammar.yaml", Versions: ">=1.0.0 <2.0.0"}}},
		"fakemcp": {ID: "fakemcp", Adapter: pack.AdapterMCP, Server: &pack.Server{Command: "fakebk"},
			Grammars: []pack.GrammarRef{{File: "grammar.yaml", Versions: ">=1.0.0 <2.0.0"}}},
		"nodemcp": {ID: "nodemcp", Adapter: pack.AdapterMCP, Server: &pack.Server{Command: "node", Script: "dist/index.js"},
			Grammars: []pack.GrammarRef{{File: "grammar.yaml", Versions: ">=0.1.0 <1.0.0"}}},
		"scripted": {ID: "scripted", Adapter: pack.AdapterCLI, Executable: &pack.Executable{Windows: "sf.cmd", Linux: "sf",
			Script: pack.ScriptByPlatform{Windows: &pack.Script{Interpreter: "node", Path: "run.js"}}},
			Grammars: []pack.GrammarRef{{File: "grammar.yaml", Versions: ">=1.0.0 <2.0.0"}}},
	}
}

const sum64 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

const goodLock = `schema: tg-lock/v0
tools:
  - pack: fake
    version: 1.5.0
    platform: windows-amd64
    url: https://downloads.example.test/fake/1.5.0/fakebk_windows_amd64.zip
    sha256: ` + sum64 + `
    unpack: zip
    executable: bin/fakebk.exe
  - pack: fake
    version: 1.5.0
    platform: linux-amd64
    url: https://downloads.example.test/fake/1.5.0/fakebk_linux_amd64.tar.gz
    sha256: ` + "0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF" + `
    unpack: tar.gz
    executable: fakebk
  - pack: fakemcp
    version: 1.1.0
    platform: windows-amd64
    url: https://downloads.example.test/fakemcp-1.1.0.zip
    sha256: ` + sum64 + `
    unpack: zip
    executable: fakebk.exe
  - pack: nodemcp
    version: 0.2.0
    platform: linux-amd64
    url: https://downloads.example.test/nodemcp-0.2.0.tar.gz
    sha256: ` + sum64 + `
    unpack: tar.gz
    executable: dist/index.js
`

func TestLockParses(t *testing.T) {
	l, err := ParseLock("tools.lock.yaml", []byte(goodLock), testPacks())
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Entries) != 4 || l.SHA256 == "" {
		t.Fatalf("%+v", l)
	}
	if e := l.Entries[1]; e.SHA256 != strings.ToLower(e.SHA256) || e.Line != 10 {
		t.Errorf("entry %+v", e)
	}
	if got := l.ForPlatform("linux-amd64"); len(got) != 2 || got[0].Pack != "fake" || got[1].Pack != "nodemcp" {
		t.Errorf("linux entries %+v", got)
	}
	if empty, err := ParseLock("x", []byte("schema: tg-lock/v0\ntools: []\n"), testPacks()); err != nil || len(empty.Entries) != 0 {
		t.Errorf("empty lock: %v %+v", err, empty)
	}
}

// TestLockErrorsNameTheLine changes one line of a good entry at a time and
// checks the refusal names that line and the field.
func TestLockErrorsNameTheLine(t *testing.T) {
	entry := `schema: tg-lock/v0
tools:
  - pack: fake
    version: 1.5.0
    platform: windows-amd64
    url: https://downloads.example.test/fakebk.zip
    sha256: ` + sum64 + `
    unpack: zip
    executable: fakebk.exe
`
	cases := []struct {
		name, from, to, want string
	}{
		{"unknown field", "    unpack: zip\n", "    unpack: zip\n    signature: abc\n", "tools.lock.yaml:9: tools[0].signature: unknown field"},
		{"field given twice", "    unpack: zip\n", "    unpack: zip\n    unpack: zip\n", "tools.lock.yaml:9: tools[0].unpack: given twice"},
		{"http url", "https://downloads", "http://downloads", "tools.lock.yaml:6: tools[0].url: must be an https URL"},
		{"user in url", "https://downloads", "https://user:pw@downloads", "tools.lock.yaml:6: tools[0].url: may not carry a user name"},
		{"short sha256", sum64, sum64[:63], "tools.lock.yaml:7: tools[0].sha256: must be 64 hex characters"},
		{"non-hex sha256", sum64, "g" + sum64[1:], "tools.lock.yaml:7: tools[0].sha256: must be 64 hex characters"},
		{"absolute executable", "executable: fakebk.exe", "executable: /bin/fakebk.exe", "tools.lock.yaml:9: tools[0].executable:"},
		{"drive executable", "executable: fakebk.exe", "executable: 'C:/fakebk.exe'", "tools.lock.yaml:9: tools[0].executable:"},
		{"dot-dot executable", "executable: fakebk.exe", "executable: bin/../../fakebk.exe", "tools.lock.yaml:9: tools[0].executable:"},
		{"backslash executable", "executable: fakebk.exe", `executable: 'bin\fakebk.exe'`, "tools.lock.yaml:9: tools[0].executable:"},
		{"other program", "executable: fakebk.exe", "executable: other.exe", "tools.lock.yaml:9: tools[0].executable: \"other.exe\" is not fakebk.exe"},
		{"batch file", "executable: fakebk.exe", "executable: fakebk.cmd", "tools.lock.yaml:9: tools[0].executable: \"fakebk.cmd\" is a batch file"},
		{"version outside grammars", "version: 1.5.0", "version: 2.0.0", "tools.lock.yaml:4: tools[0].version: fake 2.0.0 is outside every grammar range"},
		{"version shape", "version: 1.5.0", "version: 1.5.0-rc.1", "tools.lock.yaml:4: tools[0].version:"},
		{"version path", "version: 1.5.0", "version: ../1.5.0", "tools.lock.yaml:4: tools[0].version:"},
		{"unknown pack", "pack: fake", "pack: nosuch", "tools.lock.yaml:3: tools[0].pack: no pack \"nosuch\" is loaded"},
		{"unknown platform", "windows-amd64", "darwin-arm64", "tools.lock.yaml:5: tools[0].platform:"},
		{"unknown unpack", "unpack: zip", "unpack: rar", "tools.lock.yaml:8: tools[0].unpack:"},
		{"missing field", "    unpack: zip\n", "", "tools.lock.yaml:3: tools[0].unpack: is required"},
		{"empty field", "unpack: zip", "unpack: ''", "tools.lock.yaml:8: tools[0].unpack: must be a non-empty text"},
		{"bare file in a folder", "unpack: zip\n    executable: fakebk.exe", "unpack: file\n    executable: bin/fakebk.exe", "tools.lock.yaml:9: tools[0].executable: a bare file"},
		{"duplicate entry", "    executable: fakebk.exe\n", "    executable: fakebk.exe\n  - pack: fake\n    version: 1.5.0\n    platform: windows-amd64\n    url: https://downloads.example.test/again.zip\n    sha256: " + sum64 + "\n    unpack: zip\n    executable: fakebk.exe\n",
			"tools.lock.yaml:10: tools[1]: fake 1.5.0 for windows-amd64 is listed twice (first at line 3)"},
		{"wrong schema", "schema: tg-lock/v0", "schema: tg-lock/v1", "tools.lock.yaml:1: schema: must be"},
		{"unknown top field", "tools:\n", "mirror: x\ntools:\n", "tools.lock.yaml:2: mirror: unknown field"},
		{"script pack", "pack: fake", "pack: scripted", "tools.lock.yaml:3: tools[0].pack: pack scripted starts through an entry script"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(entry, tc.from) {
				t.Fatalf("the case does not apply: %q", tc.from)
			}
			data := strings.Replace(entry, tc.from, tc.to, 1)
			_, err := ParseLock("tools.lock.yaml", []byte(data), testPacks())
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestLockMCPExecutable(t *testing.T) {
	base := `schema: tg-lock/v0
tools:
  - pack: nodemcp
    version: 0.2.0
    platform: linux-amd64
    url: https://downloads.example.test/nodemcp.tar.gz
    sha256: ` + sum64 + `
    unpack: tar.gz
    executable: EXE
`
	for exe, ok := range map[string]bool{"dist/index.js": true, "node": false, "dist/other.js": false} {
		_, err := ParseLock("l", []byte(strings.Replace(base, "EXE", exe, 1)), testPacks())
		if (err == nil) != ok {
			t.Errorf("%s: %v", exe, err)
		}
	}
	cmd := strings.NewReplacer("nodemcp", "fakemcp", "0.2.0", "1.1.0", "linux-amd64", "windows-amd64")
	for exe, ok := range map[string]bool{"fakebk.exe": true, "fakebk": false, "bin/fakebk.exe": false} {
		_, err := ParseLock("l", []byte(cmd.Replace(strings.Replace(base, "EXE", exe, 1))), testPacks())
		if (err == nil) != ok {
			t.Errorf("%s: %v", exe, err)
		}
	}
}

func TestLockFileMissing(t *testing.T) {
	l, err := LoadLock("", testPacks())
	if err != nil || len(l.Entries) != 0 {
		t.Errorf("no lock file: %v %+v", err, l)
	}
	if _, err := LoadLock(t.TempDir()+"/none.yaml", testPacks()); err == nil {
		t.Error("a missing lock file was accepted")
	}
}

// TestExampleLockFile checks that examples/tools.lock.yaml parses against
// the repository's packs, and that its URLs are invented ones.
func TestExampleLockFile(t *testing.T) {
	packs, err := pack.LoadDir(filepath.Join("..", "..", "packs"))
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]*pack.Pack{}
	for _, p := range packs {
		byID[p.ID] = p
	}
	l, err := LoadLock(filepath.Join("..", "..", "examples", "tools.lock.yaml"), byID)
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Entries) == 0 {
		t.Fatal("the example lists nothing")
	}
	for _, e := range l.Entries {
		if !strings.HasPrefix(e.URL, "https://downloads.example.test/") {
			t.Errorf("line %d: %s is not an invented URL", e.Line, e.URL)
		}
	}
}
