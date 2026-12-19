package discover

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Tests of the CLI packs readers, on the captures each pack keeps in
// its listing folder (gcx's own JSON listing; rd's and m365's help parsed
// into JSON). Nothing here runs a CLI.

func readCapture(t *testing.T, pack, file string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "packs", pack, "listing", file))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestReadGcx(t *testing.T) {
	l, err := ReadGcx(readCapture(t, "gcx", "gcx-1.9.1-help.json"))
	if err != nil {
		t.Fatal(err)
	}
	if l.HasMarker || len(l.Commands) != 929 {
		t.Fatalf("marker %t, %d commands (930 less the root)", l.HasMarker, len(l.Commands))
	}
	q := l.Commands["metrics query"]
	if q == nil || q.Access != AccessNone || !q.Described {
		t.Fatalf("metrics query: %+v", q)
	}
	if f := q.Flag("--datasource"); f == nil || f.Short != "-d" || f.Type != TypeString {
		t.Errorf("--datasource: %+v", f)
	}
	if len(q.Args) != 1 || q.Args[0].Name != "expr" || q.Args[0].Required {
		t.Errorf("args %+v", q.Args)
	}
	if f := l.Commands["logs query"].Flag("--limit"); f == nil || f.Type != TypeInt {
		t.Errorf("logs query --limit: %+v", f)
	}
	if f := l.Commands["metrics labels"].Flag("--match"); f == nil || !f.Repeatable || f.Type != TypeString {
		t.Errorf("--match: %+v", f)
	}
	if a := l.Commands["datasources query"].Args; len(a) != 2 || a[0].Name != "datasource_uid" || !a[0].Required || a[1].Required {
		t.Errorf("datasources query args %+v", a)
	}
	globals := map[string]*Flag{}
	for _, f := range l.Globals {
		globals[f.Long] = f
	}
	for _, want := range []string{"--config", "--context", "--insecure-log-http-payload", "--agent", "--no-color"} {
		if globals[want] == nil {
			t.Errorf("global %s missing from %v", want, l.Globals)
		}
	}
	if v := globals["--verbose"]; v == nil || v.Short != "-v" || v.Type != TypeBool || !strings.Contains(v.Note, "count") {
		t.Errorf("--verbose: %+v", v)
	}
	if globals["--help"] != nil || globals["--version"] != nil {
		t.Error("help or version kept as a global")
	}
	cloud := 0
	for _, c := range l.Commands {
		if strings.HasPrefix(c.Summary, "(Grafana Cloud only)") {
			cloud++
		}
	}
	if cloud != 621 {
		t.Errorf("%d commands marked Grafana Cloud only, the capture says 621", cloud)
	}
}

func TestReadRd(t *testing.T) {
	l, err := ReadRd(readCapture(t, "rd", "rd-2.2.1-help.json"))
	if err != nil {
		t.Fatal(err)
	}
	if l.HasMarker || len(l.Commands) != 101 {
		t.Fatalf("marker %t, %d commands (101 leaves)", l.HasMarker, len(l.Commands))
	}
	if l.Commands["projects"] != nil || l.Commands["jobs files"] != nil {
		t.Error("a group was read as a command")
	}
	q := l.Commands["executions query"]
	if f := q.Flag("--outformat"); f == nil || f.Short != "" || f.Type != TypeString {
		t.Errorf("--outformat (short -%% dropped): %+v", f)
	}
	if f := q.Flag("--jobids"); f == nil || f.Short != "-i" || !f.Repeatable {
		t.Errorf("--jobids: %+v", f)
	}
	if f := q.Flag("--adhoconly"); f == nil || f.Type != TypeBool {
		t.Errorf("--adhoconly: %+v", f)
	}
	if f := l.Commands["projects acls get"].Flag("--project"); f == nil || !f.Required {
		t.Errorf("acls get --project required: %+v", f)
	}
	if d := strings.Join(l.Commands["projects archives import"].Dropped, " "); !strings.Contains(d, "--component[") {
		t.Errorf("dropped %v", d)
	}
	if a := l.Commands["nodes list"].Args; len(a) != 1 || a[0].Name != "node_filter" || a[0].Required || !a[0].Variadic {
		t.Errorf("nodes list args %+v", a)
	}
	if len(l.Globals) != 1 || l.Globals[0].Long != "--allow-cross-origin-redirect" {
		t.Errorf("globals %+v", l.Globals)
	}
}

func TestReadM365(t *testing.T) {
	l, err := ReadM365(readCapture(t, "m365", "m365-12.0.0-help.json"))
	if err != nil {
		t.Fatal(err)
	}
	tl := l.Commands["teams team list"]
	if tl == nil || !tl.Described {
		t.Fatalf("teams team list: %+v", tl)
	}
	if f := tl.Flag("--joined"); f == nil || f.Short != "-j" || f.Type != TypeBool {
		t.Errorf("--joined: %+v", f)
	}
	if f := tl.Flag("--userId"); f == nil || f.Type != TypeString || f.Required {
		t.Errorf("--userId: %+v", f)
	}
	if f := l.Commands["teams message list"].Flag("--teamId"); f == nil || !f.Required || f.Short != "-i" {
		t.Errorf("message list --teamId: %+v", f)
	}
	if tl.Flag("--query") != nil || tl.Flag("--help") != nil {
		t.Error("a global option was kept on the command")
	}
	var names []string
	for _, f := range l.Globals {
		names = append(names, f.Long)
	}
	if strings.Join(names, " ") != "--debug --output --query --verbose" {
		t.Errorf("globals %v", names)
	}
	if c := l.Commands["spo site list"]; c == nil || c.Described {
		t.Errorf("a command without captured options: %+v", c)
	}
	if c := l.Commands["login"]; c == nil || c.Flag("--password") == nil {
		t.Errorf("login: %+v", c)
	}
}

func TestCLIReadersRefuseOtherListings(t *testing.T) {
	gcx := readCapture(t, "gcx", "gcx-1.9.1-help.json")
	rd := readCapture(t, "rd", "rd-2.2.1-help.json")
	m365 := readCapture(t, "m365", "m365-12.0.0-help.json")
	if _, err := ReadGcx(rd); err == nil {
		t.Error("ReadGcx read rd's capture")
	}
	if _, err := ReadRd(m365); err == nil {
		t.Error("ReadRd read m365's capture")
	}
	if _, err := ReadM365(gcx); err == nil {
		t.Error("ReadM365 read gcx's capture")
	}
	for _, junk := range []string{"", "[]", "{}", `{"cli":"gcx","commands":[{"full_path":"gcx Bad Word"}]}`} {
		if _, err := ReadGcx([]byte(junk)); err == nil {
			t.Errorf("ReadGcx(%q) passed", junk)
		}
	}
}

// TestGenerateFromCLICaptures: a draft says read only for a command named
// with --read; a target flag makes the target required; notes say where a
// type was not given; rd's dropped flag is named.
func TestGenerateFromCLICaptures(t *testing.T) {
	l, err := ReadRd(readCapture(t, "rd", "rd-2.2.1-help.json"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := Generate(l, Options{Pack: "rd", Versions: ">=2.2.1 <3.0.0", Commands: []string{"jobs list", "projects archives import"},
		Reads: []string{"jobs list"}, Forbid: map[string]string{"--file": "Writes a local file."}, Targets: map[string]string{"--project": "project"}})
	if err != nil {
		t.Fatal(err)
	}
	text := string(out)
	for _, want := range []string{
		"path: jobs list", "operation: read # stated a read", "target: {required: true, from: ['flag:project']}",
		"forbidden: Writes a local file.", "no type in the help; drafted as a string: review",
		"path: projects archives import", "operation: write", "left out: --component[",
		"long: --allow-cross-origin-redirect",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("draft lacks %q:\n%s", want, text)
		}
	}
	if _, err := Generate(l, Options{Pack: "rd", Versions: ">=2.2.1 <3.0.0", Commands: []string{"run"}, Targets: map[string]string{"--project": "project"}}); err != nil {
		t.Fatal(err)
	}
	// D146: a write with no target flag is left out; with nothing else
	// named, there is no draft.
	if _, err := Generate(l, Options{Pack: "rd", Versions: ">=2.2.1 <3.0.0", Commands: []string{"run"}}); err == nil ||
		!strings.Contains(err.Error(), "(run); a write needs a required target: add it by hand") {
		t.Errorf("a write with no target flag, alone: %v", err)
	}
}

// TestDiffGcx: a flag removed and a command added between two gcx listings.
func TestDiffGcx(t *testing.T) {
	data := readCapture(t, "gcx", "gcx-1.9.1-help.json")
	old, err := ReadGcx(data)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	cmds := raw["commands"].([]any)
	for _, c := range cmds {
		m := c.(map[string]any)
		if m["full_path"] == "gcx logs query" {
			var kept []any
			for _, f := range m["flags"].([]any) {
				if f.(map[string]any)["name"] != "force" {
					kept = append(kept, f)
				}
			}
			m["flags"] = kept
		}
	}
	raw["commands"] = append(cmds, map[string]any{"full_path": "gcx logs tail", "description": "Tail logs"})
	newer, _ := json.Marshal(raw)
	cur, err := ReadGcx(newer)
	if err != nil {
		t.Fatal(err)
	}
	d := Diff(old, cur)
	if len(d.Added) != 1 || d.Added[0] != "logs tail" || len(d.Changed) != 1 || d.Changed[0].Path != "logs query" ||
		strings.Join(d.Changed[0].FlagsRemoved, ",") != "--force" {
		t.Errorf("diff %+v", d)
	}
}
