package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/client"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/packfixture"
	"github.com/SeanSobey/tool-gateway/internal/wire"
	"github.com/SeanSobey/tool-gateway/internal/xfer"
)

// File transfer end to end (decisions D148, D153): tg, the client, reads the
// file the caller names, the core puts it in the run's folder, the fake backend reads it and writes the output, and
// tg writes the output where the caller asked.

// wrFileRows are the wr fixture's file flags (internal/packfixture: confluence
// page put's --body-file, --edits-file and --output-file, confluence page
// get's --output-file), added to the client's table in this test binary
// only, through the fileRows hook. The tg the tests run is this binary.
var wrFileRows = []client.FileRow{
	{Pack: "wr", Command: "confluence page put", Long: "--body-file", Direction: xfer.DirIn, Kinds: []string{xfer.KindText}, MaxBytes: xfer.MaxFileBytes},
	{Pack: "wr", Command: "confluence page put", Long: "--edits-file", Short: "-e", Direction: xfer.DirIn, Kinds: []string{xfer.KindJSON}, MaxBytes: xfer.MaxFileBytes},
	{Pack: "wr", Command: "confluence page put", Long: "--output-file", Direction: xfer.DirOut, Kinds: []string{xfer.KindJSON, xfer.KindHTML}, MaxBytes: xfer.MaxFileBytes},
	{Pack: "wr", Command: "confluence page get", Long: "--output-file", Short: "-O", Direction: xfer.DirOut, Kinds: []string{xfer.KindJSON, xfer.KindHTML}, MaxBytes: xfer.MaxFileBytes},
}

func init() {
	fileRows = append(append([]client.FileRow(nil), client.ShippedFileRows...), wrFileRows...)
}

// TestE2EFiles (D153): a write with a body file and an output file through
// tg runs; the backend read the very bytes of the caller's file and the
// output is written where the caller asked; a read writes its output too.
// A dot file, a typed placeholder and a path outside the roots are refused
// by tg (exit 120) before the core sees them.
func TestE2EFiles(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	packs := filepath.Join(t.TempDir(), "packs")
	if err := fakebackend.WritePack(packs, fakebackend.PackOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := packfixture.WriteWrites(packs, map[string]string{"pack.yaml": approveWrPack()}); err != nil {
		t.Fatal(err)
	}
	if err := fakebackend.WriteConfig(home, packs, "writes:\n  enabled: [wr]"); err != nil {
		t.Fatal(err)
	}
	e := &e2e{t: t, home: home, cwd: t.TempDir()}
	t.Cleanup(e.stopCore)
	const site = "jira.example.test"
	why := []string{"--reason", "an end-to-end file test"}
	tg := func(args ...string) { t.Helper(); e.mustTG(0, append(args, why...)...) }
	tg("admin", "connection", "add", "--pack", "wr", "--host", "gitlab.example.test")
	for _, path := range [][]string{{"confluence", "page", "put"}, {"confluence", "page", "get"}} {
		tg(append([]string{"admin", "command", "review", "wr"}, path...)...)
		tg(append([]string{"admin", "command", "enable", "wr"}, path...)...)
	}
	tg("admin", "policy", "rule", "add", "--platform", "--effect", "allow", "--pack", "wr", "--command", "confluence page put")
	tg("admin", "policy", "rule", "add", "--effect", "allow", "--pack", "wr", "--command", "confluence page put")
	tg("admin", "policy", "rule", "add", "--effect", "allow", "--pack", "wr", "--command", "confluence page get")
	for _, access := range []string{"write", "read"} {
		for _, scope := range [][]string{{"--platform"}, nil} {
			tg(append([]string{"admin", "whitelist", "add", "--pack", "wr", "--kind", "site", "--pattern", site, "--access", access}, scope...)...)
		}
	}
	tg("admin", "whitelist", "add", "--platform", "--pack", "wr", "--kind", "page", "--parent", site, "--pattern", "*", "--access", "write")
	tg("admin", "whitelist", "add", "--pack", "wr", "--kind", "page", "--parent", site, "--pattern", "12345", "--access", "write")

	const body = "<h1>Notes</h1>\n<p>Not for the log.</p>\n"
	if err := os.WriteFile(filepath.Join(e.cwd, "page.html"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.cwd, ".env"), []byte("TOKEN=x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(e.cwd, "out"), 0o700); err != nil {
		t.Fatal(err)
	}
	put := []string{"wr", "confluence", "page", "put", "12345", "--site", site}
	code, out, errOut := e.tg(append(put, "--body-file", "page.html", "--output-file", "out/result.json")...)
	if code != 0 {
		t.Fatalf("put: exit %d\n%s\n%s\ncore log:\n%s", code, out, errOut, e.coreLog())
	}
	var echo fakebackend.Echo
	if err := json.Unmarshal([]byte(out), &echo); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	sum := sha256.Sum256([]byte(body))
	if len(echo.Files) != 2 || echo.Files[0].SHA256 != "sha256:"+hex.EncodeToString(sum[:]) || echo.Files[0].Bytes != len(body) ||
		slices.Contains(echo.Args, "page.html") || slices.Contains(echo.Args, "out/result.json") {
		t.Errorf("the backend saw %+v, arguments %q", echo.Files, echo.Args)
	}
	if data, err := os.ReadFile(filepath.Join(e.cwd, "out", "result.json")); err != nil || string(data) != fakebackend.OutputJSON {
		t.Errorf("the output %q %v", data, err)
	}
	code, _, errOut = e.tg("wr", "confluence", "page", "get", "12345", "--site", site, "-O", "copy.html")
	if data, err := os.ReadFile(filepath.Join(e.cwd, "copy.html")); code != 0 || err != nil || string(data) != fakebackend.OutputHTML {
		t.Errorf("get: exit %d %q %v\n%s", code, data, err, errOut)
	}
	// An output that never comes back (the backend wrote none) exits 123,
	// never 0, and says the file already there is not this run's.
	code, _, errOut = e.tg(append(put, "--title", fakebackend.OutNone, "--body-file", "page.html", "--output-file", "out/result.json")...)
	if code != wire.ExitGatewayError || !strings.Contains(errOut, "tg: refused (file): --output-file: no file came back from the backend, so nothing was written; a file already at that path is not this run's output") {
		t.Errorf("a missing output: exit %d\n%s", code, errOut)
	}
	// A command the core refuses (a page the whitelist does not name) ran
	// nothing: it ends with the refusal's own exit, and no word about the
	// output that could not come.
	refused := []string{"wr", "confluence", "page", "put", "99999", "--site", site}
	code, _, errOut = e.tg(append(refused, "--body-file", "page.html", "--output-file", "out/result.json")...)
	if code != wire.ExitDenied || strings.Contains(errOut, "no file came back") {
		t.Errorf("a refused command with an output: exit %d\n%s", code, errOut)
	}
	if strings.Contains(e.coreLog(), "Not for the log") {
		t.Error("the core log holds the file's text")
	}

	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"the env file", append(put, "--body-file", ".env"), "tg: refused (file): --body-file: a part of the path starts with a dot"},
		{"a typed placeholder", append(put, "--body-file", "tg-file:0"), "tg: refused (file): an argument starts with tg-file: or tg-out:"},
		{"outside the roots", append(put, "--body-file", filepath.Join(home, "core.log")), "tg: refused (file): --body-file: the path is under TG_HOME"},
		{"an output into git hooks", append(put, "--output-file", ".git/hooks/post-commit.json"), "a part of the path starts with a dot"},
	} {
		code, out, errOut := e.tg(c.args...)
		if code != wire.ExitRefused || out != "" || !strings.Contains(errOut, c.want) {
			t.Errorf("%s: exit %d\n%s%s", c.name, code, out, errOut)
		}
	}
}

// TestShippedFileRowsMatchTwg (D153): each row of the client's compiled
// file table names a file flag of the shipped twg grammar, with the same
// direction, kinds and short name, within the flag's size limit, and every
// file flag of the twg grammar has its row. Adds
// the Confluence write grammar with its file flags, the shipped twg pack has
// none, and the test says so and stops.
func TestShippedFileRowsMatchTwg(t *testing.T) {
	packs, err := pack.LoadDir(packsDir)
	if err != nil {
		t.Fatal(err)
	}
	var twg *pack.Pack
	for _, p := range packs {
		if p.ID == "twg" {
			twg = p
		}
	}
	if twg == nil {
		t.Fatal("no shipped twg pack")
	}
	var grammars []*pack.Grammar
	files := 0
	for _, ref := range twg.Grammars {
		if ref.Grammar == nil {
			continue
		}
		grammars = append(grammars, ref.Grammar)
		for _, c := range ref.Grammar.Commands {
			for _, f := range c.AllFlags {
				if f.File != nil {
					files++
				}
			}
		}
	}
	if files == 0 {
		t.Skip("the shipped twg grammar has no file flag yet: a later twg grammar adds confluence content create and update with --body-file, --edits-file and --output-file, and content get's --output-file; this test then checks client.ShippedFileRows against them")
	}
	for _, g := range grammars {
		for _, r := range client.ShippedFileRows {
			if r.Pack != twg.Command {
				continue
			}
			c := g.FindCommand(r.Command)
			if c == nil {
				t.Errorf("%s: the twg grammar has no command %q", r.Long, r.Command)
				continue
			}
			f := c.FlagByLong(r.Long)
			if f == nil || f.File == nil || f.File.Direction != r.Direction || !slices.Equal(f.File.Kinds, r.Kinds) || f.Short != r.Short || int64(f.File.MaxBytes) < r.MaxBytes {
				t.Errorf("%s %s: the grammar's flag %+v does not match the row %+v", r.Command, r.Long, f, r)
			}
		}
		for _, c := range g.Commands {
			for _, f := range c.AllFlags {
				if f.File == nil {
					continue
				}
				if !slices.ContainsFunc(client.ShippedFileRows, func(r client.FileRow) bool {
					return r.Pack == twg.Command && r.Command == c.Path && r.Long == f.Long
				}) {
					t.Errorf("%s %s is a file flag with no row in the client's table", c.Path, f.Long)
				}
			}
		}
	}
}

// TestApproveShowsFiles (D153): tg approve shows a file's placeholder
// argument with what it stands for, and the file under its flag and name.
func TestApproveShowsFiles(t *testing.T) {
	t.Parallel()
	name, text := "docs/page.html", "<p>One</p>\n<p>Two</p>"
	a := &approvalJSON{RequestArguments: []string{"confluence", "page", "put", "12345", "--body-file", "tg-file:0", "--output-file", "tg-out:1"}}
	a.Content = append(a.Content, struct {
		Flag   string  `json:"flag"`
		Bytes  int     `json:"bytes"`
		SHA256 string  `json:"sha256"`
		File   bool    `json:"file"`
		Name   *string `json:"name"`
		Text   *string `json:"text"`
	}{Flag: "--body-file", Bytes: len(text), SHA256: "sha256:00", File: true, Name: &name, Text: &text})
	lines, ok := reviewLines(a)
	all := strings.Join(lines, "\n")
	if !ok || !strings.Contains(all, `"tg-file:0" <the file given to --body-file, shown below>`) ||
		!strings.Contains(all, `"tg-out:1" <a file the backend writes, which tg saves where the command asked>`) ||
		!strings.Contains(all, "---- --body-file file docs/page.html (21 bytes) ----") || !strings.Contains(all, "    2  <p>Two</p>") {
		t.Errorf("review lines:\n%s", all)
	}
}
