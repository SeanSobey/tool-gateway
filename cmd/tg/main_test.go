package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

var packsDir = filepath.Join("..", "..", "packs")

func runTG(args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestVersion(t *testing.T) {
	code, out, _ := runTG("version")
	if code != 0 || !strings.HasPrefix(out, "tg ") {
		t.Fatalf("code %d, output %q", code, out)
	}
}

func TestPacksCheckAndList(t *testing.T) {
	code, out, errOut := runTG("packs", "check", "--dir", packsDir)
	if code != 0 || !strings.Contains(out, "0 failed; 0 load errors") {
		t.Fatalf("check: code %d\n%s\n%s", code, out, errOut)
	}
	code, out, _ = runTG("packs", "list", "--dir", packsDir)
	if code != 0 || !strings.Contains(out, "glab  adapter=cli  command=glab") || !strings.Contains(out, "grammar/1.x.yaml (>=1.115.0 <2.0.0): 25 commands") {
		t.Fatalf("list: code %d\n%s", code, out)
	}
}

func TestPacksCheckEmptyDir(t *testing.T) {
	code, _, _ := runTG("packs", "check", "--dir", t.TempDir())
	if code != exitFailed {
		t.Fatalf("an empty pack folder should fail, got %d", code)
	}
}

func TestParseAccept(t *testing.T) {
	code, out, errOut := runTG("parse", "--dir", packsDir, "--hint", "git_remote=group/project", "glab", "mr", "list", "-F", "json")
	if code != 0 {
		t.Fatalf("code %d: %s", code, errOut)
	}
	var got struct {
		Result  string
		Request struct {
			Command     string
			BackendArgs []string `json:"backend_args"`
		}
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	want := "mr list --repo group/project --output json"
	if got.Result != "accept" || strings.Join(got.Request.BackendArgs, " ") != want {
		t.Fatalf("got %+v", got)
	}
}

func TestParseRefuse(t *testing.T) {
	code, out, _ := runTG("parse", "--dir", packsDir, "glab", "mr", "view", "1", "-R", "g/p", "--web")
	if code != exitFailed || !strings.Contains(out, `"reason": "forbidden_flag"`) {
		t.Fatalf("code %d\n%s", code, out)
	}
}

func TestParseUsageErrors(t *testing.T) {
	tests := [][]string{
		{"parse"},
		{"parse", "--hint", "cwd=x", "glab", "mr", "list"},
		{"parse", "--hint", "git_remote", "glab", "mr", "list"},
		{"parse", "--hint", "git_remote=a/b", "--hint", "git_remote=c/d", "glab", "mr", "list"},
	}
	for _, args := range tests {
		if code, _, _ := runTG(args...); code != exitUsage {
			t.Errorf("%q: want exit %d, got %d", args, exitUsage, code)
		}
	}
	if code, _, _ := runTG("parse", "--dir", packsDir, "nosuch", "x"); code != exitFailed {
		t.Errorf("unknown pack: want exit %d, got %d", exitFailed, code)
	}
}

func TestUsageErrorsForOwnCommands(t *testing.T) {
	for _, args := range [][]string{{"core"}, {"core", "restart"}, {"log"}, {"log", "show", "--last", "0"}, {"serve", "x"}} {
		if code, _, _ := runTG(args...); code != exitUsage {
			t.Errorf("%q: want exit %d, got %d", args, exitUsage, code)
		}
	}
}

func TestPacksGenerateAndDiff(t *testing.T) {
	listing := filepath.Join(packsDir, "sf", "listing", "sf-2.126.4-commands.json")
	code, out, errOut := runTG("packs", "generate", "--from", "sf", "--listing", listing, "--pack", "sf", "--versions", ">=2.0.0 <3.0.0",
		"--command", "data query", "--command", "apex run", "--read", "data query",
		"--forbid", "--file=Reads a local file.", "--target", "--target-org=org")
	if code != exitOK || !strings.Contains(out, "path: data query") || !strings.Contains(out, "operation: read") ||
		!strings.Contains(out, "path: apex run") || !strings.Contains(out, "forbidden: Reads a local file.") {
		t.Fatalf("generate: code %d\n%s\n%s", code, out, errOut)
	}
	for _, args := range [][]string{
		{"packs", "generate", "--from", "sf", "--listing", listing, "--pack", "sf", "--versions", "1.0.0"},
		{"packs", "generate", "--from", "nosuch", "--listing", listing, "--pack", "sf", "--versions", "1.0.0", "--command", "data query"},
		{"packs", "diff", "--from", "sf", "--old", listing},
	} {
		if code, _, _ := runTG(args...); code == exitOK {
			t.Errorf("%q: accepted", args)
		}
	}
	// The CLI packs' readers, from the captures the packs keep.
	for _, c := range []struct{ from, file, cmd, target string }{
		{"gcx", filepath.Join(packsDir, "gcx", "listing", "gcx-1.9.1-help.json"), "metrics query", "--datasource=datasource"},
		{"rd", filepath.Join(packsDir, "rd", "listing", "rd-2.2.1-help.json"), "jobs list", "--project=project"},
		{"m365", filepath.Join(packsDir, "m365", "listing", "m365-12.0.0-help.json"), "teams channel list", "--teamId=team"},
	} {
		code, out, errOut := runTG("packs", "generate", "--from", c.from, "--listing", c.file, "--pack", c.from, "--versions", ">=1.0.0 <99.0.0",
			"--command", c.cmd, "--read", c.cmd, "--target", c.target)
		if code != exitOK || !strings.Contains(out, "path: "+c.cmd) || !strings.Contains(out, "operation: read") || !strings.Contains(out, "required: true") {
			t.Errorf("generate --from %s: code %d\n%s\n%s", c.from, code, out, errOut)
		}
		if code, _, _ := runTG("packs", "diff", "--from", c.from, "--old", c.file, "--new", c.file); code != exitOK {
			t.Errorf("diff --from %s: code %d", c.from, code)
		}
	}
	code, out, errOut = runTG("packs", "diff", "--from", "sf", "--old", listing, "--new", filepath.Join("..", "..", "internal", "discover", "testdata", "sf-2.130.0-commands.json"))
	if code != exitOK || !strings.Contains(out, "+ data export tree\n") || !strings.Contains(out, "1 added, 1 removed, 2 changed\n") {
		t.Fatalf("diff: code %d\n%s\n%s", code, out, errOut)
	}
}

// TestToolsUsage checks tg tools' usage errors, which never reach a core.
func TestToolsUsage(t *testing.T) {
	for _, args := range [][]string{{"tools"}, {"tools", "install"}, {"tools", "sync"}, {"tools", "sync", "--reason", "short"},
		{"tools", "list", "--url", "https://downloads.example.test/x.zip"}, {"tools", "list", "extra"}} {
		if code, _, _ := runTG(args...); code != exitUsage {
			t.Errorf("%v: exit %d, want %d", args, code, exitUsage)
		}
	}
	if code, out, _ := runTG("tools", "help"); code != 0 || !strings.Contains(out, "tg tools sync --reason R") {
		t.Errorf("help: %d %q", code, out)
	}
}
