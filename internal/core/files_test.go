package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/export"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
	"github.com/SeanSobey/tool-gateway/internal/xfer"
)

// File transfer through the core (decisions D148, D153), on the wr fixture's confluence page put (a write with
// --body-file, --edits-file and --output-file) and confluence page get (a
// read with --output-file), run by the fake backend, which reads the files
// it is given and writes the output. The client's side is in
// internal/client; here the requests carry their files as a client would,
// and hostile ones as a client never would.

// Characters a test file must not hold raw (AGENTS.md), built from code
// points.
var (
	fileRLO = string(rune(0x202E))
	fileESC = string(rune(0x1b))
	fileNUL = string(rune(0x00))
)

// The page body and edits the tests send; the log must never hold them.
const (
	fileBody  = "<h1>Release notes</h1>\n<p>The quarterly figures stay private.</p>\n"
	fileEdits = `{"replace":[{"find":"draft","with":"final"}]}`
)

// newFilesEnv starts a core with the wr pack and its connection, and makes
// confluence page put and confluence page get ready to run: reviewed and
// enabled, the put allowed (or, with approval, an approval rule at the
// platform) and the get allowed at both layers, the site for writing and
// reading, and page 12345 for writing.
func newFilesEnv(t *testing.T, approval bool) *env {
	t.Helper()
	e := newWrEnv(t, wrOptions{})
	e.packConnection("wr", wrHost, "")
	platform := "allow"
	if approval {
		platform = "approval"
	}
	for _, path := range []string{"confluence page put", "confluence page get"} {
		e.apiOK(alex, http.StatusOK, "POST", "/commands/"+e.wrCommandID(path)+"/review", map[string]string{})
		e.apiOK(alex, http.StatusOK, "PUT", e.wrSwitch(path), map[string]any{"enabled": true, "reason": reason("files")})
	}
	e.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/rules", ruleBody(platform, "wr", "confluence page put"))
	e.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+e.tenant+"/policy/rules", ruleBody("allow", "wr", "confluence page put"))
	e.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+e.tenant+"/policy/rules", ruleBody("allow", "wr", "confluence page get"))
	for _, access := range []string{storage.AccessWrite, storage.AccessRead} {
		site := map[string]any{"pack_id": "wr", "target_kind": "site", "pattern": twgSite, "access": access, "reason": reason("the site")}
		e.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/whitelist", site)
		e.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+e.tenant+"/policy/whitelist", site)
	}
	e.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/whitelist", secondaryWriteBody("wr", "page", "*", twgSite))
	e.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+e.tenant+"/policy/whitelist", secondaryWriteBody("wr", "page", "12345", twgSite))
	return e
}

// inFile is a file going in, as a client sends it.
func inFile(index int, flag, name, text string) wire.File {
	sum := sha256.Sum256([]byte(text))
	return wire.File{Index: index, Flag: flag, Direction: xfer.DirIn, Name: name, Bytes: int64(len(text)),
		SHA256: "sha256:" + hex.EncodeToString(sum[:]), Data: []byte(text)}
}

// outFile is a file coming out, as a client sends it.
func outFile(index int, flag, name string) wire.File {
	return wire.File{Index: index, Flag: flag, Direction: xfer.DirOut, Name: name}
}

// putArgs is confluence page put on page 12345, with more arguments.
func putArgs(more ...string) []string {
	return append([]string{"wr", "confluence", "page", "put", "12345", "--site", twgSite}, more...)
}

// execFiles runs a command with files as alex.
func (e *env) execFiles(args []string, files ...wire.File) *wire.ExecResponse {
	e.t.Helper()
	return e.callAs(nil, wire.PathExec, wire.ExecRequest{Args: args, Files: files})
}

// TestFilesRun (D153): a write with a body file, an edits file and an
// output file runs; the fake reads each file the core put in the run's
// folder (in-<n>.<ext>, the bytes the client sent) and writes the output,
// which comes back as bytes; the run's folder is gone after. The log keeps
// [file: N bytes] and [file: output] in the arguments and each file's flag,
// size, SHA-256, name and direction in the content column; the request hash
// covers the files; neither the execution row, the core log nor the export's
// shipped content holds the file's text.
func TestFilesRun(t *testing.T) {
	t.Parallel()
	e := newFilesEnv(t, false)
	r := e.execFiles(putArgs("--body-file", "tg-file:0", "--edits-file=tg-file:1", "--output-file", "tg-out:2"),
		inFile(0, "--body-file", "notes/page.html", fileBody), inFile(1, "--edits-file", "edits.json", fileEdits),
		outFile(2, "--output-file", "out/result.json"))
	if r.ExitCode != 0 {
		t.Fatalf("exit %d: %s", r.ExitCode, brief(r))
	}
	seen := e.wrRecord()
	if len(seen.Files) != 3 {
		t.Fatalf("the fake saw %+v", seen.Files)
	}
	sum := func(s string) string { h := sha256.Sum256([]byte(s)); return "sha256:" + hex.EncodeToString(h[:]) }
	body, edits, out := seen.Files[0], seen.Files[1], seen.Files[2]
	if body.Flag != "--body-file" || body.SHA256 != sum(fileBody) || body.Bytes != len(fileBody) || filepath.Base(body.Path) != "in-0.html" ||
		edits.Flag != "--edits-file" || edits.SHA256 != sum(fileEdits) || filepath.Base(edits.Path) != "in-1.json" ||
		out.Flag != "--output-file" || filepath.Base(out.Path) != "out-2.json" {
		t.Errorf("the fake saw %+v", seen.Files)
	}
	if dir := filepath.Dir(body.Path); filepath.Dir(dir) != filepath.Join(e.dir, state.WorkDir) || !strings.HasPrefix(filepath.Base(dir), "run-") {
		t.Errorf("the file was not in a run folder: %s", body.Path)
	}
	if _, err := os.Stat(filepath.Dir(body.Path)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the run folder is still there: %v", err)
	}
	if len(r.Files) != 1 || r.Files[0].Index != 2 || string(r.Files[0].Data) != fakebackend.OutputJSON ||
		r.Files[0].Bytes != int64(len(fakebackend.OutputJSON)) || r.Files[0].SHA256 != sum(fakebackend.OutputJSON) {
		t.Errorf("returned files %+v", r.Files)
	}

	rec := e.lastRecord()
	args := strings.Join(rec.Arguments, " ")
	if !strings.Contains(args, fmt.Sprintf("--body-file [file: %d bytes]", len(fileBody))) || !strings.Contains(args, fmt.Sprintf("--edits-file [file: %d bytes]", len(fileEdits))) ||
		!strings.Contains(args, "--output-file [file: output]") || strings.Contains(args, "tg-file:") || strings.Contains(args, "tg-out:") {
		t.Errorf("logged arguments %q", rec.Arguments)
	}
	want := []storage.ContentValue{
		{Flag: "--body-file", Bytes: len(fileBody), SHA256: sum(fileBody), File: true, Name: "notes/page.html", Direction: "in"},
		{Flag: "--edits-file", Bytes: len(fileEdits), SHA256: sum(fileEdits), File: true, Name: "edits.json", Direction: "in"},
		{Flag: "--output-file", Bytes: len(fakebackend.OutputJSON), SHA256: sum(fakebackend.OutputJSON), File: true, Name: "out/result.json", Direction: "out"},
	}
	if !slices.Equal(rec.Content, want) {
		t.Errorf("content %+v\nwant %+v", rec.Content, want)
	}
	cmd := e.core.packs["wr"].view().grammar.FindCommand("confluence page put")
	parsed, err := grammar.Parse(e.core.packs["wr"].view().grammar, putArgs("--body-file", "tg-file:0", "--edits-file=tg-file:1", "--output-file", "tg-out:2")[1:], nil)
	if err != nil {
		t.Fatal(err)
	}
	files, why := checkFiles(cmd, parsed, []wire.File{inFile(0, "--body-file", "notes/page.html", fileBody), inFile(1, "--edits-file", "edits.json", fileEdits), outFile(2, "--output-file", "out/result.json")})
	if why != "" || rec.RequestHash != requestHash("wr", parsed, hashedFiles(files)) || rec.RequestHash == requestHash("wr", parsed, nil) {
		t.Errorf("request hash %s (%s)", rec.RequestHash, why)
	}

	// The text is nowhere it should not be.
	row, _ := json.Marshal(rec)
	shipped := strings.Join(export.ShippedContent([]byte("k"), &storage.Execution{TenantID: e.tenant, Content: rec.Content}), "\n")
	for what, text := range map[string]string{"the execution row": string(row), "the core log": e.logs.String(), "the shipped content": shipped} {
		if strings.Contains(text, "quarterly") || strings.Contains(text, "final") {
			t.Errorf("%s holds the file's text", what)
		}
	}
	if !strings.Contains(shipped, "--body-file len=") || !strings.Contains(shipped, " file=in") || !strings.Contains(shipped, " file=out") || strings.Contains(shipped, "page.html") {
		t.Errorf("shipped content %q", shipped)
	}
}

// TestFilesRefused (D153): what the core refuses before anything runs, each
// exit 120 with decision refused and a message naming the file and the
// rule, never its content; nothing reaches the fake.
func TestFilesRefused(t *testing.T) {
	t.Parallel()
	e := newFilesEnv(t, false)
	body := inFile(0, "--body-file", "page.html", fileBody)
	withData := func(f wire.File, data string) wire.File {
		g := inFile(f.Index, f.Flag, f.Name, data)
		return g
	}
	bad := func(f wire.File, edit func(*wire.File)) wire.File { edit(&f); return f }
	deep := strings.Repeat("[", 33) + strings.Repeat("]", 33)
	many := make([]wire.File, xfer.MaxFiles+1)
	for i := range many {
		many[i] = inFile(i, "--body-file", "page.html", "x")
	}
	for _, c := range []struct {
		name  string
		args  []string
		files []wire.File
		want  string
	}{
		{"a placeholder with no file", putArgs("--body-file", "tg-file:0"), nil, "the placeholder of --body-file (file 0) has no file attached"},
		{"a file with no placeholder", putArgs(), []wire.File{body}, "file 0 has no placeholder in the arguments"},
		{"a file at another index", putArgs("--body-file", "tg-file:1"), []wire.File{body}, "file 0 has no placeholder"},
		{"an index past the last", putArgs("--body-file", "tg-file:0"), []wire.File{body, bad(body, func(f *wire.File) { f.Index = 8 })}, "the index is not 0 to 7"},
		{"a negative index", putArgs("--body-file", "tg-file:0"), []wire.File{bad(body, func(f *wire.File) { f.Index = -1 })}, "the index is not 0 to 7"},
		{"an index twice", putArgs("--body-file", "tg-file:0"), []wire.File{body, body}, "file 0 is attached twice"},
		{"too many files", putArgs("--body-file", "tg-file:0"), many, "at most 8 are taken"},
		{"a hash that does not match", putArgs("--body-file", "tg-file:0"), []wire.File{bad(body, func(f *wire.File) { f.Data = []byte(strings.ToUpper(fileBody)) })}, "its data does not match its SHA-256"},
		{"a size that does not match", putArgs("--body-file", "tg-file:0"), []wire.File{bad(body, func(f *wire.File) { f.Bytes++ })}, "and the request says"},
		{"another flag", putArgs("--body-file", "tg-file:0"), []wire.File{bad(body, func(f *wire.File) { f.Flag = "--edits-file" })}, "is attached for another flag"},
		{"the other direction", putArgs("--body-file", "tg-file:0"), []wire.File{bad(body, func(f *wire.File) { f.Direction = xfer.DirOut })}, `is attached going "out"`},
		{"a name with a dot folder", putArgs("--body-file", "tg-file:0"), []wire.File{bad(body, func(f *wire.File) { f.Name = ".git/page.html" })}, "starts with a dot"},
		{"the env file", putArgs("--body-file", "tg-file:0"), []wire.File{bad(body, func(f *wire.File) { f.Name = ".env" })}, "starts with a dot"},
		{"a name that climbs out", putArgs("--body-file", "tg-file:0"), []wire.File{bad(body, func(f *wire.File) { f.Name = "../page.html" })}, "starts with a dot"},
		{"an alternate data stream", putArgs("--body-file", "tg-file:0"), []wire.File{bad(body, func(f *wire.File) { f.Name = "page.html:hidden.txt" })}, "colon"},
		{"a device name", putArgs("--body-file", "tg-file:0"), []wire.File{bad(body, func(f *wire.File) { f.Name = "CON.html" })}, "device name"},
		{"an extension outside the list", putArgs("--body-file", "tg-file:0"), []wire.File{bad(body, func(f *wire.File) { f.Name = "page.exe" })}, "extension is not one of"},
		{"json for a text flag", putArgs("--body-file", "tg-file:0"), []wire.File{bad(body, func(f *wire.File) { f.Name = "page.json" })}, "a json file, and the flag takes [text]"},
		{"not UTF-8", putArgs("--body-file", "tg-file:0"), []wire.File{withData(body, "ok"+string([]byte{0xc3, 0x28}))}, "not valid UTF-8 text"},
		{"a NUL", putArgs("--body-file", "tg-file:0"), []wire.File{withData(body, "a"+fileNUL+"b")}, "NUL byte"},
		{"an escape", putArgs("--body-file", "tg-file:0"), []wire.File{withData(body, "a"+fileESC+"[2Jb")}, "control character U+001B"},
		{"a bidi control", putArgs("--body-file", "tg-file:0"), []wire.File{withData(body, "total: 100"+fileRLO+"00")}, "bidirectional formatting character U+202E"},
		{"deep JSON", putArgs("-e", "tg-file:0"), []wire.File{inFile(0, "--edits-file", "edits.json", deep)}, "nested more than 32 deep"},
		{"JSON that does not parse", putArgs("-e", "tg-file:0"), []wire.File{inFile(0, "--edits-file", "edits.json", `{"a":`)}, "not valid JSON"},
		{"a file over the limit", putArgs("--body-file", "tg-file:0"), []wire.File{withData(body, strings.Repeat("a", xfer.MaxFileBytes+1))}, "more than the 2097152 the flag takes"},
		{"data for an output", putArgs("--output-file", "tg-out:0"), []wire.File{bad(outFile(0, "--output-file", "r.json"), func(f *wire.File) { f.Data = []byte("x"); f.Bytes = 1 })}, "carries data for it"},
		{"an output named .htm", putArgs("--output-file", "tg-out:0"), []wire.File{outFile(0, "--output-file", "r.htm")}, "extension is not one of"},
		{"a markdown output where json or html is taken", putArgs("--output-file", "tg-out:0"), []wire.File{outFile(0, "--output-file", "r.md")}, "a text file, and the flag takes [json html]"},
	} {
		before := len(e.records())
		r := e.execFiles(c.args, c.files...)
		rec := e.lastRecord()
		if r.ExitCode != wire.ExitRefused || len(e.records()) != before+1 || rec.Decision != execlog.Refused || rec.DecisionReason != "refused: file" ||
			rec.Status != execlog.StatusNotRun || !strings.Contains(messages(r), "refused (file): ") || !strings.Contains(messages(r), c.want) {
			t.Errorf("%s: exit %d %q; record %s %q", c.name, r.ExitCode, r.Messages, rec.Decision, rec.DecisionReason)
		}
		if strings.Contains(messages(r), "quarterly") || strings.Contains(messages(r), "aaaa") {
			t.Errorf("%s: the message quotes the file", c.name)
		}
	}
	// The grammar refuses a path at a file flag (a client that does not know
	// the flag, or none), and a placeholder anywhere but a file flag.
	for _, c := range []struct {
		name  string
		args  []string
		files []wire.File
	}{
		{"a path at a file flag", putArgs("--body-file", "page.html"), nil},
		{"a path with the file attached", putArgs("--body-file", "page.html"), []wire.File{body}},
		{"a placeholder at a flag that is not a file", putArgs("--title", "tg-file:0"), []wire.File{body}},
		{"a placeholder as the page", []string{"wr", "confluence", "page", "put", "tg-file:0", "--site", twgSite}, []wire.File{body}},
	} {
		r := e.execFiles(c.args, c.files...)
		if r.ExitCode != wire.ExitRefused || !strings.Contains(messages(r), "refused (bad_format)") || e.lastRecord().DecisionReason != "refused: bad_format" {
			t.Errorf("%s: exit %d %q", c.name, r.ExitCode, r.Messages)
		}
	}
	if _, err := os.Stat(filepath.Join(e.dir, "record.json")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the fake ran: %v", err)
	}
}

// TestFilesBodyLimit (D153): an exec body without files is refused above
// 1 MiB after it is decoded; with files it may be up to 8 MiB (a 2 MiB file
// in base64 fits); help takes no files.
func TestFilesBodyLimit(t *testing.T) {
	t.Parallel()
	e := newFilesEnv(t, false)
	post := func(path string, req wire.ExecRequest) (int, string) {
		t.Helper()
		body, _ := json.Marshal(req)
		resp, data := e.request(http.MethodPost, path, string(body), nil)
		return resp.StatusCode, string(data)
	}
	big := strings.Repeat("a", wire.MaxBodyBytes)
	if code, data := post(wire.PathExec, wire.ExecRequest{Args: []string{"fake", "echo", big}}); code != http.StatusBadRequest || !strings.Contains(data, "larger than 1048576 bytes") {
		t.Errorf("no files, over 1 MiB: %d %s", code, data)
	}
	// Over 1 MiB only because of a file that is no placeholder's: decoded,
	// then refused by the file check, not the size.
	text := strings.Repeat("b", xfer.MaxFileBytes)
	code, data := post(wire.PathExec, wire.ExecRequest{Args: putArgs("--body-file", "tg-file:0"), Files: []wire.File{inFile(0, "--body-file", "page.txt", text)}})
	if code != http.StatusOK {
		t.Fatalf("a 2 MiB file: %d %.300s", code, data)
	}
	var r wire.ExecResponse
	if err := json.Unmarshal([]byte(data), &r); err != nil || r.ExitCode != 0 || e.wrRecord().Files[0].Bytes != xfer.MaxFileBytes {
		t.Errorf("a 2 MiB file: %v %s", err, brief(&r))
	}
	huge := strings.Repeat("c", 7<<20)
	if code, data := post(wire.PathExec, wire.ExecRequest{Args: putArgs("--body-file", "tg-file:0"), Files: []wire.File{inFile(0, "--body-file", "page.txt", huge)}}); code != http.StatusBadRequest || !strings.Contains(data, "too large") {
		t.Errorf("over 8 MiB with files: %d %.300s", code, data)
	}
	if code, data := post(wire.PathHelp, wire.ExecRequest{Args: []string{"wr"}, Files: []wire.File{inFile(0, "--body-file", "page.txt", "x")}}); code != http.StatusBadRequest || !strings.Contains(data, "only exec takes files") {
		t.Errorf("help with files: %d %s", code, data)
	}
}

// TestFilesOutputs (D153): what the backend writes comes back only when it
// is a plain file within the limit (the flag's max_bytes and the pack's
// max_output_bytes): a huge file, a hard link, a folder, a symbolic link
// (where one can be made) and no file at all each come back as a message,
// not a file. A read with an output file never shares a run or a cached
// result.
func TestFilesOutputs(t *testing.T) {
	t.Parallel()
	e := newFilesEnv(t, false)
	body := inFile(0, "--body-file", "page.html", fileBody)
	for _, c := range []struct{ mode, want string }{
		{fakebackend.OutHuge, "the file the backend wrote was not returned: the file is"},
		{fakebackend.OutHardLink, "more than one hard link"},
		{fakebackend.OutFolder, "not a plain file"},
		{fakebackend.OutLink, "not a plain file"},
		{fakebackend.OutNone, "the backend wrote no file, so none was returned"},
	} {
		r := e.execFiles(putArgs("--title", c.mode, "--body-file", "tg-file:0", "--output-file", "tg-out:1"), body, outFile(1, "--output-file", "r.json"))
		if c.mode == fakebackend.OutLink && r.ExitCode == 4 {
			t.Logf("no symbolic link here: %s", r.Stderr)
			continue
		}
		if r.ExitCode != 0 || len(r.Files) != 0 || !strings.Contains(messages(r), "--output-file: ") || !strings.Contains(messages(r), c.want) {
			t.Errorf("%s: exit %d files %d %q %s", c.mode, r.ExitCode, len(r.Files), r.Messages, r.Stderr)
		}
	}
	// A read into a file, twice: each runs (a request with files is never
	// cached or shared) and gets its own output.
	get := []string{"wr", "confluence", "page", "get", "12345", "--site", twgSite, "-O", "tg-out:0"}
	for i := 0; i < 2; i++ {
		r := e.execFiles(get, outFile(0, "--output-file", "page.html"))
		rec := e.lastRecord()
		if r.ExitCode != 0 || len(r.Files) != 1 || string(r.Files[0].Data) != fakebackend.OutputHTML || rec.CacheHit || rec.Status != execlog.StatusOK {
			t.Errorf("read %d: exit %d files %+v cache %v %s", i, r.ExitCode, r.Files, rec.CacheHit, brief(r))
		}
	}
}

// TestFilesApproval (D153): the approval binds the files. A write whose
// file changes is a new request; the same file is the same request; the
// pending request keeps the file's bytes under TG_HOME/approvals/<id>/ for
// the person (shown with its flag, name, size, SHA-256 and text) and
// removes them when it is decided; approved, the same command with the same
// file runs once.
func TestFilesApproval(t *testing.T) {
	t.Parallel()
	e := newFilesEnv(t, true)
	args := putArgs("--body-file", "tg-file:0", "--output-file", "tg-out:1")
	run := func(text string) *wire.ExecResponse {
		return e.execFiles(args, inFile(0, "--body-file", "page.html", text), outFile(1, "--output-file", "r.json"))
	}
	id := pendingID(t, "first", run(fileBody))
	if again := pendingID(t, "the same file", run(fileBody)); again != id {
		t.Errorf("the same file made a new request %s", again)
	}
	other := pendingID(t, "a changed file", run(fileBody+"<p>One more line.</p>\n"))
	if other == id {
		t.Error("a changed file reused the request")
	}
	// The same file under another name is another request too: the name is
	// what the person reads.
	renamed := pendingID(t, "a renamed file", e.execFiles(args, inFile(0, "--body-file", "other.html", fileBody), outFile(1, "--output-file", "r.json")))
	if renamed == id || renamed == other {
		t.Error("a renamed file reused a request")
	}
	a := e.approvalRow(id)
	sum := sha256.Sum256([]byte(fileBody))
	if len(a.Content) != 1 || !a.Content[0].File || a.Content[0].Name != "page.html" || a.Content[0].Flag != "--body-file" ||
		a.Content[0].Bytes != len(fileBody) || a.Content[0].SHA256 != "sha256:"+hex.EncodeToString(sum[:]) || strings.Contains(strings.Join(a.Arguments, " "), "quarterly") {
		t.Errorf("request content %+v arguments %q", a.Content, a.Arguments)
	}
	kept := filepath.Join(e.dir, "approvals", id, "content-0.txt")
	if data, err := os.ReadFile(kept); err != nil || string(data) != fileBody {
		t.Errorf("kept file %q %v", data, err)
	}
	v := approvalView(t, e.apiOK(alex, http.StatusOK, "GET", "/me/approvals/"+id, nil))
	if len(v.Content) != 1 || !v.Content[0].File || v.Content[0].Name == nil || *v.Content[0].Name != "page.html" || v.Content[0].Text == nil || *v.Content[0].Text != fileBody ||
		!slices.Contains(v.RequestArguments, "tg-file:0") || !slices.Contains(v.RequestArguments, "tg-out:1") {
		t.Errorf("view %+v", v)
	}
	// A kept file changed on disk cannot be approved.
	if err := os.WriteFile(filepath.Join(e.dir, "approvals", other, "content-0.txt"), []byte("<p>Something else.</p>"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.apiCode(alex, http.StatusConflict, "approval_content_changed", "POST", "/me/approvals/"+other+"/approve", map[string]string{})

	e.apiOK(alex, http.StatusOK, "POST", "/me/approvals/"+id+"/approve", map[string]string{})
	if _, err := os.Stat(filepath.Join(e.dir, "approvals", id)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the kept file is still there after the decision: %v", err)
	}
	// A changed file still does not run on the approval.
	if r := run(fileBody + " "); r.ExitCode != wire.ExitApprovalPending {
		t.Errorf("a changed file ran on another file's approval: exit %d", r.ExitCode)
	}
	r := run(fileBody)
	rec := e.lastRecord()
	if r.ExitCode != 0 || rec.ApprovalID != id || len(r.Files) != 1 || e.wrRecord().Files[0].SHA256 != "sha256:"+hex.EncodeToString(sum[:]) {
		t.Fatalf("the approved run: exit %d approval %q %s", r.ExitCode, rec.ApprovalID, brief(r))
	}
	if r := run(fileBody); r.ExitCode != wire.ExitApprovalPending {
		t.Errorf("the approval ran twice: exit %d", r.ExitCode)
	}
	if strings.Contains(e.logs.String(), "quarterly") {
		t.Error("the core log holds the file's text")
	}
}

// TestRequestHashWithoutFiles (D153): a request without files hashes as it
// did before files existed (the files element is left out), so approvals
// and logs made before stay comparable. The hash is pinned.
func TestRequestHashWithoutFiles(t *testing.T) {
	t.Parallel()
	r := &grammar.Request{Command: "mr list", Target: &grammar.Target{Kind: "repository", Value: "group/project", Source: "flag:repo"},
		BackendArgs: []string{"mr", "list", "--repo", "group/project"}}
	// The hash of this request as the core made it before file transfer
	// (D148; the document below, as hashed).
	const pinned = "sha256:8e596b63d357ccb56b594701d05c03d8e95d4cee56f8ce62291a8df29dad59ca"
	doc := `{"pack":"glab","command":"mr list","target":{"kind":"repository","value":"group/project","source":"flag:repo"},"args":["mr","list","--repo","group/project"]}`
	if got := string(requestDoc("glab", r, nil)); got != doc {
		t.Fatalf("the hashed document changed:\n%s\nwant\n%s", got, doc)
	}
	if got := requestHash("glab", r, nil); got != pinned {
		t.Errorf("hash %s, want the pinned %s", got, pinned)
	}
	if requestHash("glab", r, []hashedFile{}) != requestHash("glab", r, nil) {
		t.Error("an empty file list changed the hash")
	}
	withFile := requestHash("glab", r, []hashedFile{{Index: 0, Flag: "--body-file", SHA256: "sha256:00", Bytes: 1, Name: "a.md"}})
	if withFile == requestHash("glab", r, nil) || !bytes.Contains(requestDoc("glab", r, []hashedFile{{Name: "a.md"}}), []byte(`"files":[{"index":0,"flag":"","sha256":"","bytes":0,"name":"a.md"}]`)) {
		t.Error("the files are not in the hash")
	}
}
