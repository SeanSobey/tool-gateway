// Package fakebackend is a stand-in CLI backend for tests. Its program is
// cmd/fakebk, a small binary that only runs Main: a test package's TestMain
// builds it once into a temp folder (Build), runs it once (Warm) and links
// it under the names its packs run (Install), so each start costs what a
// small program costs, not what a copy of the whole test binary does (D84).
// Test packs point at it, so no test ever runs a real backend.
//
// Commands (the first argument, after any interpreter options and entry
// script, or after -cp <path> <class> when it is started as java through a
// Java launch form; echo reports these as lead; with FAKEBK_READ naming a
// variable, echo also reports the content of the file that variable names):
//
//	--version         print "fakebk <version>": the content of fakebk.version
//	                  beside the program when there is one (a tool store
//	                  archive), else FAKEBK_VERSION, else 1.2.3; echo
//	                  reports the same version; with FAKEBK_PROBED naming a
//	                  file, append a line to it; with FAKEBK_PROBE_HOLD
//	                  naming a file, give no answer while it exists (a
//	                  probe the test holds until it times out)
//	echo, list, show  print the arguments, environment, working folder and what
//	                  standard input gave, as JSON; --code N exits with N,
//	                  --stderr TEXT writes TEXT to standard error; with file
//	                  flags (D153: --body-file, --edits-file read, their size
//	                  and SHA-256 reported; --output-file written, or what the
//	                  --title value's output mode says: a huge file, a link,
//	                  a hard link, a folder, nothing), also recorded in
//	                  FAKEBK_RECORD when it is set
//	mr, ci, repo      the same as echo, so a copy of the glab pack runs on the fake
//	mr create         a write shaped like glab mr create (mrCreateMain): print
//	                  glab's standard error line and the merge request's URL,
//	                  record what it received in FAKEBK_RECORD; exit 2 with
//	                  "fakebk: forbidden <flag>" for a flag that must never
//	                  reach it (MRForbiddenFlags)
//	api               the same as echo: the list glab's templated commands
//	                  rebuild (D138), api --method GET <endpoint>, so a test
//	                  sees the exact arguments
//	data, sobject, apex, org, jira, confluence
//	                  the same as echo, for copies of the sf and twg packs
//	datasources, metrics, logs, projects, jobs, executions, nodes, teams, files
//	                  the same as echo, for copies of the gcx, rd and m365 packs
//	catalog, members  the same as echo, for copies of the consul pack (its
//	                  rebuilt -http-addr shows the host a command was routed
//	                  to); FAKEBK_VERSION makes --version report a version the
//	                  copy's grammar takes
//	--disable-variable-substitution ..., --no-psqlrc ...
//	                  a flags-only list starting with the flag the sqlcmd or
//	                  psql pack adds first (D101): the same as echo, with no
//	                  lead; FAKEBK_VERSION makes --version report what the
//	                  copy's grammar takes (1.11.0 for sqlcmd; 17.12, two
//	                  parts, for psql)
//	cached [--gate F] the same as echo, after waiting until the file F exists
//	                  (at most two minutes), so a test can hold a run open
//	                  until every caller has joined it
//	items [--count N] [--width W] [--hostile]
//	                  print {"items": [...]}: N repositories (3 by default)
//	                  with path and title, and the values of FAKE_TOKEN and
//	                  FAKEBK_SECRET from its environment, which a target
//	                  listing must never pass on; --width pads each
//	                  path to W characters, --hostile adds items a listing
//	                  must skip
//	sleep --ms N      sleep, then print "slept"
//	flood             write output without end
//	spawn [--exit]    start a child that sleeps, print {"child": <pid>}, then
//	                  sleep (or exit at once with --exit); the child keeps
//	                  standard output open
//	child             sleep for a minute
//	push              print "pushed" (a write command that must never run)
//	org login sfdx-url read standard input as sf's login import does:
//	                  record the attempt (never the input) in
//	                  ImportAttemptsFile in the home folder, then record the
//	                  import in ImportsFile there, or fail on input holding
//	                  "refuse" (quoting it) or "partial" (quoting its refresh
//	                  token), or on input holding "hang" quote it and never
//	                  finish, or on "flood" print it without end
//	org display       answer as sf's org display --verbose --json does, for
//	                  the host import tg connect runs: the username
//	                  --target-org names and the auth URL in OrgAuthFile in
//	                  the home folder (exit 1, quoting nothing, without it);
//	                  record the lead, the arguments and the environment's
//	                  names (never a value) in DisplaysFile there, and write
//	                  a line holding DisplayStderr to standard error
//	mcp, mcp-http     run as a fake MCP server over stdio or streamable HTTP
//	                  (mcp.go says what it answers)
//
// Only tests import this package.
package fakebackend

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Name is the file name, without extension, the fake runs under.
const Name = "fakebk"

// ExeName is the fake's file name on this platform.
func ExeName() string {
	if runtime.GOOS == "windows" {
		return Name + ".exe"
	}
	return Name
}

// Invoked returns the name, without extension and in lower case, the current
// process was started under.
func Invoked() string {
	return strings.TrimSuffix(strings.ToLower(filepath.Base(os.Args[0])), ".exe")
}

// Active reports whether this process was started as the fake. The
// internal/core test binary still acts as the fake when started as fakebk:
// the tool-store tests zip it as the fake their syncs install, because a
// fresh copy of it starts faster on Windows than a fresh copy of the small
// fake (D84), and scripts/demo-core.ps1 builds it as its fake.
func Active() bool { return Invoked() == Name }

// Package is the import path of the fake's program.
const Package = "github.com/SeanSobey/tool-gateway/cmd/fakebk"

// Build compiles the fake's program (Package) into dir as ExeName with the
// Go toolchain that runs the tests, CGO_ENABLED=0, and returns its path. It
// needs nothing beyond the standard library and the module itself, so it
// downloads nothing. dir must be a folder the caller owns.
func Build(dir string) (string, error) {
	goExe, err := goCommand()
	if err != nil {
		return "", err
	}
	out := filepath.Join(dir, ExeName())
	cmd := exec.Command(goExe, "build", "-o", out, Package)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+runtime.GOOS, "GOARCH="+runtime.GOARCH)
	if msg, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("fakebackend: %s build -o %s %s: %v\n%s", goExe, out, Package, err, msg)
	}
	return out, nil
}

// Warm runs the fake at exe once (--version), so the slow first start of a
// freshly written program on Windows (3-11 s, D84) falls in TestMain, never
// inside a test's time limit or the core's version probe.
func Warm(exe string) error {
	if msg, err := exec.Command(exe, "--version").CombinedOutput(); err != nil {
		return fmt.Errorf("fakebackend: %s --version: %v\n%s", exe, err, msg)
	}
	return nil
}

// goCommand finds the go command: under GOROOT from the environment, then
// under the GOROOT this binary was built with, then on PATH. Go is often not
// on PATH in a fresh Windows shell, so PATH comes last.
func goCommand() (string, error) {
	name := "go"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	envRoot, builtRoot := os.Getenv("GOROOT"), runtime.GOROOT()
	for _, root := range []string{envRoot, builtRoot} {
		if root == "" {
			continue
		}
		p := filepath.Join(root, "bin", name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	if p, err := exec.LookPath("go"); err == nil {
		return p, nil
	}
	return "", fmt.Errorf("fakebackend: no go command to build the fake backend with: none under GOROOT %q, none under the built-in GOROOT %q, none on PATH", envRoot, builtRoot)
}

// Install puts the program at src (the fake Build made, or for cmd/tg's tg
// copy the test binary itself) into dir as name (an extension is added on
// Windows) and returns its path. dir must be a folder the caller owns. It
// hard-links src there, because on Windows a freshly written copy is slow
// to start the first time (D84), and copies src only when a link cannot be
// made (another volume, a file system without links). The result shares
// its bytes with src, so no caller may write to or truncate an installed
// file. dst must not exist yet unless it already is src: the copy never
// opens an existing file, which might be a link sharing another file's bytes.
func Install(src, dir, name string) (string, error) {
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	dst := filepath.Join(dir, name)
	if err := os.Link(src, dst); err == nil {
		return dst, nil
	}
	// Already linked there by an earlier call: copying would truncate src.
	if si, err := os.Stat(src); err == nil {
		if di, err := os.Stat(dst); err == nil && os.SameFile(si, di) {
			return dst, nil
		}
	}
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return "", err
	}
	return dst, out.Close()
}

// VersionFile is the file beside the fake that holds its version, so two
// copies of one binary in the tool store answer as two versions.
const VersionFile = "fakebk.version"

// OwnVersion is the version the fake reports: VersionFile beside its own
// executable, else FAKEBK_VERSION, else 1.2.3.
func OwnVersion() string {
	if exe, err := os.Executable(); err == nil {
		if b, err := os.ReadFile(filepath.Join(filepath.Dir(exe), VersionFile)); err == nil {
			if v := strings.TrimSpace(string(b)); v != "" {
				return v
			}
		}
	}
	if v := os.Getenv("FAKEBK_VERSION"); v != "" {
		return v
	}
	return "1.2.3"
}

// Echo is what the echo command prints.
type Echo struct {
	Args  []string          `json:"args"`
	Env   map[string]string `json:"env"`
	Dir   string            `json:"dir"`
	Stdin string            `json:"stdin"`
	Exe   string            `json:"exe"`
	// Lead is what came before the command word when the fake was started
	// as an interpreter with an entry script: options, then a .js path.
	Lead []string `json:"lead,omitempty"`
	// Read is the content of the file named by the variable FAKEBK_READ
	// names, when it is set (a config file the gateway wrote).
	Read string `json:"read,omitempty"`
	// Version is the version the fake reports (OwnVersion).
	Version string `json:"version,omitempty"`
	// Files are the file flags it was given (D153, file transfer): for a
	// file it read (--body-file, --edits-file), its path, size and SHA-256;
	// for a file it wrote (--output-file), its path and what it wrote.
	Files []FileSeen `json:"files,omitempty"`
}

// FileSeen is one file flag the fake was given.
type FileSeen struct {
	Flag   string `json:"flag"`
	Path   string `json:"path"`
	Bytes  int    `json:"bytes"`
	SHA256 string `json:"sha256,omitempty"`
}

// Output modes (D153): what the fake does with an --output-file path, taken
// from the command's --title value (so one pack serves every mode); any
// other title, or none, writes OutputJSON (or OutputHTML for an .html path).
const (
	OutHuge     = "huge-output-file" // 3 MiB, over every limit
	OutLink     = "output-link"      // a symbolic link to the file it read (exit 4 when no link can be made)
	OutHardLink = "output-hardlink"  // a hard link to the file it read
	OutFolder   = "output-folder"    // a folder in the file's place
	OutNone     = "no-output-file"   // nothing written
)

// The output the fake writes by default.
const (
	OutputJSON = `{"id":"12345","version":{"number":2}}`
	OutputHTML = "<p>Page 12345, version 2.</p>\n"
)

// InFileFlags and OutFileFlags are the file flags the fake knows.
var (
	InFileFlags  = []string{"--body-file", "--edits-file"}
	OutFileFlags = []string{"--output-file"}
)

// fileSide reads every in file flag's file and writes every out file flag's
// file, as twg would, and says what it saw. A code other than 0 stops the
// fake with it.
func fileSide(args []string) ([]FileSeen, int) {
	var seen []FileSeen
	var firstIn string
	for _, flag := range InFileFlags {
		p, ok := flagValue(args, flag)
		if !ok {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			fmt.Fprintf(os.Stderr, "fakebk: cannot read %s: %v\n", flag, err)
			return nil, 3
		}
		sum := sha256.Sum256(data)
		seen = append(seen, FileSeen{Flag: flag, Path: p, Bytes: len(data), SHA256: "sha256:" + hex.EncodeToString(sum[:])})
		if firstIn == "" {
			firstIn = p
		}
	}
	mode, _ := flagValue(args, "--title")
	for _, flag := range OutFileFlags {
		p, ok := flagValue(args, flag)
		if !ok {
			continue
		}
		var err error
		data := []byte(OutputJSON)
		if strings.EqualFold(filepath.Ext(p), ".html") {
			data = []byte(OutputHTML)
		}
		switch mode {
		case OutNone:
			data = nil
		case OutHuge:
			data = []byte(strings.Repeat("x", 3<<20))
			err = os.WriteFile(p, data, 0o600)
		case OutFolder:
			data = nil
			err = os.Mkdir(p, 0o700)
		case OutLink, OutHardLink:
			target := firstIn
			if target == "" {
				target, _ = os.Executable()
			}
			data = nil
			if mode == OutLink {
				if err = os.Symlink(target, p); err != nil {
					fmt.Fprintf(os.Stderr, "fakebk: no symbolic link can be made here: %v\n", err)
					return nil, 4
				}
			} else {
				err = os.Link(target, p)
			}
		default:
			err = os.WriteFile(p, data, 0o600)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "fakebk: cannot write %s: %v\n", flag, err)
			return nil, 3
		}
		fs := FileSeen{Flag: flag, Path: p, Bytes: len(data)}
		if data != nil {
			sum := sha256.Sum256(data)
			fs.SHA256 = "sha256:" + hex.EncodeToString(sum[:])
		}
		seen = append(seen, fs)
	}
	return seen, 0
}

// Child is what the spawn command prints.
type Child struct {
	Child int `json:"child"`
}

func flagValue(args []string, name string) (string, bool) {
	for i, a := range args {
		if a == name && i+1 < len(args) {
			return args[i+1], true
		}
		if v, ok := strings.CutPrefix(a, name+"="); ok {
			return v, true
		}
	}
	return "", false
}

func hasFlag(args []string, name string) bool {
	for _, a := range args {
		if a == name {
			return true
		}
	}
	return false
}

// stdinState reports what reading standard input gives: "eof" when it is
// closed or the null device, "data" when it yields bytes, "open" when a read
// blocks.
func stdinState() string {
	ch := make(chan string, 1)
	go func() {
		buf := make([]byte, 1)
		n, err := os.Stdin.Read(buf)
		switch {
		case n > 0:
			ch <- "data"
		case err == io.EOF:
			ch <- "eof"
		case err != nil:
			ch <- "error: " + err.Error()
		default:
			ch <- "empty"
		}
	}()
	select {
	case s := <-ch:
		return s
	case <-time.After(time.Second):
		return "open"
	}
}

// echoMain prints the arguments, environment, working folder and what
// standard input gave as JSON (Echo), then honours --size, --stderr and
// --code.
func echoMain(args, lead []string) int {
	env := map[string]string{}
	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		if k != "" {
			env[k] = v
		}
	}
	dir, _ := os.Getwd()
	exe, _ := os.Executable()
	read := ""
	if v := os.Getenv("FAKEBK_READ"); v != "" {
		if b, err := os.ReadFile(os.Getenv(v)); err == nil {
			read = string(b)
		}
	}
	files, code := fileSide(args)
	if code != 0 {
		return code
	}
	data, _ := json.Marshal(Echo{Args: args, Env: env, Dir: dir, Stdin: stdinState(), Exe: exe, Lead: lead, Read: read, Version: OwnVersion(), Files: files})
	// With file flags (D153) and FAKEBK_RECORD naming a file, what it saw is
	// recorded there too, as mr create records what it received.
	if f := os.Getenv("FAKEBK_RECORD"); f != "" && len(files) > 0 {
		if err := os.WriteFile(f, data, 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 3
		}
	}
	os.Stdout.Write(append(data, '\n'))
	if v, ok := flagValue(args, "--size"); ok {
		n, _ := strconv.Atoi(v)
		os.Stdout.Write([]byte(strings.Repeat("x", n)))
	}
	if v, ok := flagValue(args, "--stderr"); ok {
		fmt.Fprintln(os.Stderr, v)
	}
	if v, ok := flagValue(args, "--code"); ok {
		n, _ := strconv.Atoi(v)
		return n
	}
	return 0
}

// Main runs the fake and returns its exit code.
func Main() int {
	args := os.Args[1:]
	// A flags-only list (the sqlcmd and psql packs, D101) starts with the
	// flag the gateway adds first, not with a command word: the same as
	// echo. Checked before interpreter options, which --no-psqlrc looks like.
	if len(args) > 0 && (args[0] == "--disable-variable-substitution" || args[0] == "--no-psqlrc") {
		return echoMain(args, nil)
	}
	// Started as an interpreter (a pack's executable.script): leading
	// options, then the entry script, then the command.
	var lead []string
	for len(args) > 0 && (strings.HasPrefix(args[0], "--no-") || strings.HasSuffix(args[0], ".js")) {
		lead, args = append(lead, args[0]), args[1:]
	}
	// Started as java through a Java launch form (D61): -cp <path> <class>.
	if len(args) >= 3 && args[0] == "-cp" {
		lead, args = append(lead, args[:3]...), args[3:]
	}
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "fakebk: no command")
		return 2
	}
	if len(args) >= 3 && args[0] == "org" && args[1] == "login" && args[2] == "sfdx-url" {
		return importMain(args)
	}
	if len(args) >= 2 && args[0] == "org" && args[1] == "display" {
		return displayMain(args, lead)
	}
	if len(args) >= 2 && args[0] == "mr" && args[1] == "create" {
		return mrCreateMain(args, lead)
	}
	switch args[0] {
	case "mcp":
		return mcpMain(false)
	case "mcp-http":
		return mcpMain(true)
	case "--version":
		// With FAKEBK_PROBED naming a file, each version probe appends a
		// line to it, so a test can tell whether the core probed.
		if f := os.Getenv("FAKEBK_PROBED"); f != "" {
			if pf, err := os.OpenFile(f, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
				fmt.Fprintln(pf, "probed")
				pf.Close()
			}
		}
		// With FAKEBK_PROBE_HOLD naming a file, the probe gives no answer
		// while that file exists (a cold start slower than the probe's
		// limit), at most two minutes. The test creates and removes it, so
		// whether a probe fails never depends on how fast the fake starts:
		// held, it fails whether it started or not.
		if f := os.Getenv("FAKEBK_PROBE_HOLD"); f != "" {
			deadline := time.Now().Add(2 * time.Minute)
			for time.Now().Before(deadline) {
				if _, err := os.Stat(f); err != nil {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
		}
		v := os.Getenv("FAKEBK_VERSION")
		if v == "" {
			v = "1.2.3"
		}
		fmt.Printf("fakebk %s (test backend)\n", v)
		return 0
	case "cached":
		if gate, ok := flagValue(args, "--gate"); ok {
			deadline := time.Now().Add(2 * time.Minute)
			for {
				if _, err := os.Stat(gate); err == nil {
					break
				}
				if time.Now().After(deadline) {
					fmt.Fprintln(os.Stderr, "fakebk: the gate never opened")
					return 3
				}
				time.Sleep(5 * time.Millisecond)
			}
		}
		return echoMain(args, lead)
	case "echo", "list", "show", "mr", "ci", "repo", "api", "release", "label", "data", "sobject", "apex", "org", "jira", "confluence",
		"datasources", "metrics", "logs", "projects", "jobs", "executions", "nodes", "teams", "files",
		"catalog", "members":
		return echoMain(args, lead)
	case "items":
		return itemsMain(args)
	case "sleep":
		ms := 0
		if v, ok := flagValue(args, "--ms"); ok {
			ms, _ = strconv.Atoi(v)
		}
		time.Sleep(time.Duration(ms) * time.Millisecond)
		fmt.Println("slept")
		return 0
	case "flood":
		line := []byte(strings.Repeat("x", 1023) + "\n")
		for {
			if _, err := os.Stdout.Write(line); err != nil {
				return 1
			}
		}
	case "spawn":
		// With FAKEBK_PIDFILE set, its own pid and then its child's are
		// appended to that file as soon as each exists, so a test can check
		// that every process of the tree was stopped, however far the run
		// got before its time limit.
		notePID := func(what string, pid int) {
			if f := os.Getenv("FAKEBK_PIDFILE"); f != "" {
				if pf, err := os.OpenFile(f, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
					fmt.Fprintf(pf, "%s %d\n", what, pid)
					pf.Close()
				}
			}
		}
		notePID("self", os.Getpid())
		self, err := os.Executable()
		if err != nil {
			return 3
		}
		cmd := exec.Command(self, "child")
		cmd.Stdout = os.Stdout // the child holds the pipe open
		if err := cmd.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 3
		}
		notePID("child", cmd.Process.Pid)
		data, _ := json.Marshal(Child{Child: cmd.Process.Pid})
		os.Stdout.Write(append(data, '\n'))
		if hasFlag(args, "--exit") {
			return 0
		}
		time.Sleep(time.Minute)
		return 0
	case "child":
		time.Sleep(time.Minute)
		return 0
	case "push":
		fmt.Println("pushed")
		return 0
	}
	fmt.Fprintf(os.Stderr, "fakebk: unknown command %q\n", args[0])
	return 2
}

// MR modes (FAKEBK_MR), for the core's reading of a write's output (D146):
// what mr create prints instead of the one URL.
const (
	MRFail         = "fail"          // exit 1, an error on standard error
	MROtherHost    = "other-host"    // the URL names another host
	MROtherProject = "other-project" // the URL names another project
	MRTwoLines     = "two-lines"     // the URL twice, on two lines
	MRANSI         = "ansi"          // the URL inside colour escapes
	MRNoURL        = "no-url"        // a line with no URL
	MRQuery        = "query"         // the URL with a query
	MRUser         = "user"          // the URL with a user name
	MRHTTP         = "http"          // the URL over http
	MRBigID        = "big-id"        // an id of 11 digits
	MRSlow         = "slow"          // no answer for a minute
	// MRByTitle takes the mode from the --title value, so one pack serves
	// every mode; any other title prints the URL.
	MRByTitle = "by-title"
)

// MRForbiddenFlags are the flags of glab mr create (v1.115.0,
// internal/commands/mr/create/mr_create.go and
// internal/cmdutils/description_file.go) that tg never passes, in their
// long and short forms (the glab grammar leaves them out): each pushes, fills from or reads the working folder,
// opens a browser or an editor, replays a recovery file, merges or changes
// what a merge does, works from an issue, names another project or makes a
// second write. Every flag of glab mr create is here but the twelve tg passes
// (--head, --yes, --repo, --title, --description, --source-branch,
// --target-branch, --label, --milestone, --assignee, --reviewer and
// --draft; tg always passes their long forms). The fake's mr create
// answers any of them, alone or as flag=value, with exit 2 and "fakebk:
// forbidden <flag>", as push does for a write that must never run.
var MRForbiddenFlags = []string{
	"--push", "--fill", "-f", "--fill-commit-body", "--web", "-w", "--recover", "--description-file", "--template",
	"--auto-merge", "--related-issue", "-i", "--copy-issue-labels", "--create-source-branch", "--target-project",
	"--remove-source-branch", "--squash-before-merge", "--allow-collaboration", "--signoff", "--wip", "--no-editor",
}

// mrForbidden is the first forbidden flag in args, or "".
func mrForbidden(args []string) string {
	for _, a := range args {
		if a == "--" {
			return ""
		}
		name, _, _ := strings.Cut(a, "=")
		for _, f := range MRForbiddenFlags {
			if name == f {
				return f
			}
		}
	}
	return ""
}

// mrCreateMain is a write shaped like glab mr create (v1.115.0), for the
// core's write class: a forbidden flag (MRForbiddenFlags) stops it at once
// (exit 2, nothing recorded or printed on standard output). Otherwise, with
// FAKEBK_RECORD naming a file, it writes there what echo would print (the
// arguments, environment, folder and standard input), then prints glab's
// standard error line with no terminal ("\nCreating [draft ]merge request
// for <source> into <target> in <project>\n\n", the target "main" when
// --target-branch is not given, as a project's default branch would be)
// and, on standard output, only the merge request's URL
// https://<GITLAB_HOST>/<--repo>/-/merge_requests/<id> (id FAKEBK_MR_IID,
// else 1), or what FAKEBK_MR's mode says instead (with MRByTitle, the mode
// the --title value names). It never creates anything.
func mrCreateMain(args, lead []string) int {
	if f := mrForbidden(args); f != "" {
		fmt.Fprintf(os.Stderr, "fakebk: forbidden %s\n", f)
		return 2
	}
	if f := os.Getenv("FAKEBK_RECORD"); f != "" {
		env := map[string]string{}
		for _, kv := range os.Environ() {
			k, v, _ := strings.Cut(kv, "=")
			if k != "" {
				env[k] = v
			}
		}
		dir, _ := os.Getwd()
		exe, _ := os.Executable()
		data, _ := json.Marshal(Echo{Args: args, Env: env, Dir: dir, Stdin: stdinState(), Exe: exe, Lead: lead, Version: OwnVersion()})
		if err := os.WriteFile(f, data, 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 3
		}
	}
	host := os.Getenv("GITLAB_HOST")
	repo, _ := flagValue(args, "--repo")
	src, _ := flagValue(args, "--source-branch")
	tgt, ok := flagValue(args, "--target-branch")
	if !ok {
		tgt = "main"
	}
	id := os.Getenv("FAKEBK_MR_IID")
	if id == "" {
		id = "1"
	}
	draft := ""
	if hasFlag(args, "--draft") {
		draft = "draft "
	}
	fmt.Fprintf(os.Stderr, "\nCreating %smerge request for %s into %s in %s\n\n", draft, src, tgt, repo)
	url := func(scheme, host, repo string) string {
		return scheme + "://" + host + "/" + repo + "/-/merge_requests/" + id
	}
	mode := os.Getenv("FAKEBK_MR")
	if mode == MRByTitle {
		// One core serves every mode: the caller's title names it.
		mode, _ = flagValue(args, "--title")
	}
	switch mode {
	case MRFail:
		fmt.Fprintln(os.Stderr, "fakebk: failed to create merge request")
		return 1
	case MROtherHost:
		fmt.Println(url("https", "other.example.test", repo))
	case MROtherProject:
		fmt.Println(url("https", host, "other/project"))
	case MRTwoLines:
		fmt.Println(url("https", host, repo))
		fmt.Println(url("https", host, repo))
	case MRANSI:
		fmt.Println("\x1b[32m" + url("https", host, repo) + "\x1b[0m")
	case MRNoURL:
		fmt.Println("created")
	case MRQuery:
		fmt.Println(url("https", host, repo) + "?x=1")
	case MRUser:
		fmt.Println(url("https", "user@"+host, repo))
	case MRHTTP:
		fmt.Println(url("http", host, repo))
	case MRBigID:
		id = "12345678901"
		fmt.Println(url("https", host, repo))
	case MRSlow:
		time.Sleep(time.Minute)
		fmt.Println(url("https", host, repo))
	default:
		fmt.Println(url("https", host, repo))
	}
	return 0
}

// Item is one entry of the items command's answer.
type Item struct {
	Path   any    `json:"path,omitempty"`
	Title  any    `json:"title,omitempty"`
	Token  string `json:"token,omitempty"`
	Secret string `json:"secret,omitempty"`
}

// itemsMain prints the items command's answer.
func itemsMain(args []string) int {
	count, width := 3, 0
	if v, ok := flagValue(args, "--count"); ok {
		count, _ = strconv.Atoi(v)
	}
	if v, ok := flagValue(args, "--width"); ok {
		width, _ = strconv.Atoi(v)
	}
	token, secret := os.Getenv("FAKE_TOKEN"), os.Getenv("FAKEBK_SECRET")
	items := []Item{}
	for i := 1; i <= count; i++ {
		path := fmt.Sprintf("g/repo-%d", i)
		if len(path) < width {
			path += strings.Repeat("x", width-len(path))
		}
		items = append(items, Item{Path: path, Title: fmt.Sprintf("Repository %d", i), Token: token, Secret: secret})
	}
	if hasFlag(args, "--hostile") {
		items = append(items,
			Item{Path: 42, Title: "a number"},
			Item{Path: map[string]any{"x": 1}, Title: "an object"},
			Item{Path: "g/two\nlines", Title: "two lines"},
			Item{Path: "g/repo-1", Title: "again"},
			Item{Title: "no path"},
			Item{Path: "g/long-label", Title: strings.Repeat("L", 300) + "\u0007"},
			Item{Path: "g/" + strings.Repeat("y", 250), Title: "too long"},
		)
	}
	data, _ := json.Marshal(map[string]any{"items": items, "token": token, "secret": secret})
	os.Stdout.Write(append(data, '\n'))
	return 0
}

// ImportsFile is the file, under the home folder, where the fake's login
// import (org login sfdx-url) records each import as one JSON line.
const ImportsFile = "fake-imports.jsonl"

// Import is one line of ImportsFile: the arguments, the SHA-256 of what
// standard input gave (never the input itself), and the environment's
// names and values, so a test can check that no secret reached them.
type Import struct {
	Args        []string          `json:"args"`
	StdinSHA256 string            `json:"stdin_sha256"`
	Env         map[string]string `json:"env"`
}

// ImportAttemptsFile is the file, under the home folder, where the fake's
// login import records every attempt as one JSON line of Import, before it
// decides how the attempt ends, so a test can check the arguments and
// environment of an import that fails.
const ImportAttemptsFile = "fake-import-attempts.jsonl"

// importMain stands in for sf's org login sfdx-url --sfdx-url-stdin: it
// reads standard input to its end and records the attempt in
// ImportAttemptsFile. Input holding "refuse" fails, quoting the input on
// standard error as a careless CLI might (so a test can check that the
// gateway masks it); input holding "hang" quotes it on standard error and
// never finishes (the gateway's time limit stops it); input holding "flood"
// prints it on standard output without end (the gateway's output limit
// stops it); otherwise the import is recorded in ImportsFile in the home
// folder (USERPROFILE on Windows, HOME elsewhere).
func importMain(args []string) int {
	in, err := io.ReadAll(os.Stdin)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakebk: reading standard input:", err)
		return 3
	}
	url := strings.TrimSpace(string(in))
	if home, err := os.UserHomeDir(); err == nil {
		env := map[string]string{}
		for _, kv := range os.Environ() {
			if k, v, _ := strings.Cut(kv, "="); k != "" {
				env[k] = v
			}
		}
		sum := sha256.Sum256([]byte(url))
		line, _ := json.Marshal(Import{Args: args, StdinSHA256: hex.EncodeToString(sum[:]), Env: env})
		if f, err := os.OpenFile(filepath.Join(home, ImportAttemptsFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			f.Write(append(line, '\n'))
			f.Close()
		}
	}
	switch {
	case strings.Contains(url, "hang"):
		fmt.Fprintf(os.Stderr, "Error (1): Waiting for the org of %s\n", url)
		time.Sleep(time.Minute)
		return 1
	case strings.Contains(url, "flood"):
		line := []byte("Authorizing with " + url + "\n")
		for {
			if _, err := os.Stdout.Write(line); err != nil {
				return 1
			}
		}
	}
	if strings.Contains(url, "partial") {
		// Quote only the part between "::" and "@" (an auth URL's refresh
		// token), as a CLI naming the token it could not use might.
		_, rest, _ := strings.Cut(url, "::")
		token, _, _ := strings.Cut(rest, "@")
		fmt.Fprintf(os.Stderr, "Error (1): The refresh token %s was refused by the org\n", token)
		return 1
	}
	if url == "" || strings.Contains(url, "refuse") {
		fmt.Fprintf(os.Stderr, "Error (1): Invalid SFDX authorization URL: %s\n", url)
		return 1
	}
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakebk: no home folder:", err)
		return 3
	}
	env := map[string]string{}
	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		if k != "" {
			env[k] = v
		}
	}
	sum := sha256.Sum256([]byte(url))
	line, _ := json.Marshal(Import{Args: args, StdinSHA256: hex.EncodeToString(sum[:]), Env: env})
	f, err := os.OpenFile(filepath.Join(home, ImportsFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakebk:", err)
		return 3
	}
	defer f.Close()
	if _, err := f.Write(append(line, '\n')); err != nil {
		fmt.Fprintln(os.Stderr, "fakebk:", err)
		return 3
	}
	fmt.Println("Successfully authorized dev.user@example.test with org ID 00D000000000001")
	return 0
}

// OrgAuthFile is the file, under the home folder, that holds the auth URL
// the fake's org display prints: the person's own sf login, which the host
// import of tg connect reads.
const OrgAuthFile = "fake-org-auth.txt"

// DisplaysFile is the file, under the home folder, where the fake's org
// display records each run as one JSON line.
const DisplaysFile = "fake-displays.jsonl"

// DisplayStderr is in the line org display writes to standard error, which
// the host import must never show.
const DisplayStderr = "fake-display-stderr-4b7e"

// Display is one line of DisplaysFile: what came before the command (an
// entry script), the arguments, the names of the environment's variables,
// and the values of the settings named in DisplaySettings only (never any
// other value).
type Display struct {
	Lead     []string          `json:"lead"`
	Args     []string          `json:"args"`
	EnvNames []string          `json:"env_names"`
	Settings map[string]string `json:"settings"`
}

// DisplaySettings are the variables whose values org display records: sf's
// settings a host import must carry, and NODE_OPTIONS, which it must not.
// None holds a secret.
var DisplaySettings = []string{"SF_DISABLE_TELEMETRY", "SF_SKIP_NEW_VERSION_CHECK", "SF_USE_PROGRESS_BAR", "NODE_USE_SYSTEM_CA", "NO_COLOR", "NODE_OPTIONS"}

// displayMain stands in for sf org display --verbose --json, which prints
// the org's access token and auth URL (threat B5).
func displayMain(args, lead []string) int {
	fmt.Fprintf(os.Stderr, "Warning: %s (the host import never shows this)\n", DisplayStderr)
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakebk: no home folder:", err)
		return 3
	}
	var names []string
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); k != "" {
			names = append(names, k)
		}
	}
	settings := map[string]string{}
	for _, k := range DisplaySettings {
		if v, ok := os.LookupEnv(k); ok {
			settings[k] = v
		}
	}
	line, _ := json.Marshal(Display{Lead: lead, Args: args, EnvNames: names, Settings: settings})
	if f, err := os.OpenFile(filepath.Join(home, DisplaysFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		_, _ = f.Write(append(line, '\n'))
		f.Close()
	}
	auth, err := os.ReadFile(filepath.Join(home, OrgAuthFile))
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error (1): No authorization information found.")
		return 1
	}
	user, _ := flagValue(args, "--target-org")
	data, _ := json.Marshal(map[string]any{"status": 0, "result": map[string]any{
		"username": user, "sfdxAuthUrl": strings.TrimSpace(string(auth)), "accessToken": "00Dfake!access", "connectedStatus": "Connected"}})
	os.Stdout.Write(append(data, '\n'))
	return 0
}
