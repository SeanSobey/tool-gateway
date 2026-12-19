package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/SeanSobey/tool-gateway/internal/credential"
	"github.com/SeanSobey/tool-gateway/internal/hostexec"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/runner"
)

// The host import of tg connect (decisions D71 and D72;
// threat model C14): with the person's confirmation, each time, the client
// runs the pack's own program on the person's machine, with the pack's
// fixed read (sf org display --verbose --json --target-org <org>), to read a
// secret from the person's own login. The core never runs it (B5) and the
// client loads no pack.
//
// What runs is decided by the client, not by the plan (tightening D72): the plan's host_import
// must equal one of the forms compiled in below (today only sf's), and the
// client runs that form; a plan that differs in any way (another program,
// interpreter, entry script, argument, variable or JSON path) is refused,
// naming the pack. Shells and general interpreters are refused by name
// whatever the list says (node only as sf's own entry script's
// interpreter). The program is found on PATH and started as the core
// starts a backend (internal/hostexec, D55): an argument list, never a
// shell or a batch file, resolved once and run exactly as confirmed. Its
// environment is bounded, its time and output are limited, its standard
// error is dropped, and only its exit code is ever shown. Its settings are
// the form's (the pack's environment.set, compiled in), never the plan's:
// the client takes no environment variable from a plan (D74). The value
// goes straight to the secret route; it is never printed, logged or kept.

const (
	// hostImportTimeout is how long a host import may run; its process
	// tree is stopped then.
	hostImportTimeout = 60 * time.Second
	// maxHostImportOutput caps what a host import may write, standard
	// output and error together.
	maxHostImportOutput = 1 << 20
	// maxTargetValue is the longest <kind> value the person may give.
	maxTargetValue = 128
)

// hostImportJSON is the plan's host_import (api/openapi.yaml,
// OnboardingHostImport).
type hostImportJSON struct {
	Variable   string            `json:"variable"`
	Args       []string          `json:"args"`
	Value      string            `json:"value"`
	Answers    map[string]string `json:"answers"`
	Executable struct {
		Windows string `json:"windows"`
		Linux   string `json:"linux"`
		Script  struct {
			Windows *hostScriptJSON `json:"windows"`
			Linux   *hostScriptJSON `json:"linux"`
		} `json:"script"`
		Java *struct {
			MainClass string `json:"main_class"`
		} `json:"java"`
	} `json:"executable"`
	ClientOnly bool `json:"client_only"`
}

type hostScriptJSON struct {
	Interpreter string `json:"interpreter"`
	Path        string `json:"path"`
}

// hostImportForm is a host import the client runs: the pack, its program
// on PATH per platform, the entry script that program wraps (nil: the
// program itself is run), the fixed arguments with one <kind>
// placeholder, the variable it fills and the JSON paths of the answer.
type hostImportForm struct {
	pack     string
	display  string // the program as the person knows it
	program  map[string]string
	script   map[string]*hostScriptJSON
	args     []string
	variable string
	value    string
	answers  map[string]string
	// set is the pack's environment.set, compiled in with the rest: the
	// host import runs with the settings the core runs the pack with
	// (sf's telemetry off). The client takes no variable from the plan
	// (decision D74): a hostile plan could otherwise pass
	// NODE_OPTIONS or the like and run code on the person's machine.
	set map[string]string
}

// hostImportForms is the client's allow list. It must match the shipped
// pack's onboarding.host_import, executable and environment.set
// (packs/sf/pack.yaml); TestHostImportFormsMatchPacks checks it does.
var hostImportForms = []hostImportForm{{
	pack:    "sf",
	display: "sf",
	// npm installs sf on Windows as sf.cmd, a batch file that is never
	// run: node starts sf's own entry script beside it (D55). On Linux
	// npm links sf to that script, which starts through its #! line.
	program:  map[string]string{"windows": "sf.cmd", "linux": "sf"},
	script:   map[string]*hostScriptJSON{"windows": {Interpreter: "node", Path: "node_modules/@salesforce/cli/bin/run.js"}},
	args:     []string{"org", "display", "--verbose", "--json", "--target-org", "<org>"},
	variable: "SFDX_AUTH_URL",
	value:    "result.sfdxAuthUrl",
	answers:  map[string]string{"org": "result.username"},
	set: map[string]string{"SF_DISABLE_TELEMETRY": "true", "SF_SKIP_NEW_VERSION_CHECK": "true", "SF_USE_PROGRESS_BAR": "false",
		"NODE_USE_SYSTEM_CA": "1", "NO_COLOR": "1"},
}}

// deniedPrograms are shells and general interpreters, refused as a host
// import's program by their name whatever the plan or the list says (node
// is allowed only as the interpreter of sf's own entry script).
var deniedPrograms = map[string]bool{
	"cmd": true, "command": true, "powershell": true, "powershell_ise": true, "pwsh": true,
	"sh": true, "bash": true, "zsh": true, "dash": true, "ash": true, "ksh": true, "mksh": true, "csh": true, "tcsh": true, "fish": true,
	"busybox": true, "env": true, "wsl": true, "wscript": true, "cscript": true, "mshta": true, "rundll32": true, "regsvr32": true,
	"python": true, "pythonw": true, "py": true, "pyw": true, "perl": true, "ruby": true, "php": true, "lua": true, "tclsh": true, "wish": true,
	"node": true, "nodejs": true, "deno": true, "bun": true, "java": true, "javaw": true, "jshell": true, "osascript": true,
}

// deniedName reports whether a program path or name is a shell or a
// general interpreter, by its base name without an executable extension
// and any version (python3.12, perl5).
func deniedName(p string) bool {
	base := strings.ToLower(filepath.Base(filepath.FromSlash(p)))
	if i := strings.LastIndexAny(base, `/\`); i >= 0 {
		base = base[i+1:]
	}
	for _, ext := range []string{".exe", ".com", ".bat", ".cmd", ".ps1", ".vbs", ".js", ".sh"} {
		base = strings.TrimSuffix(base, ext)
	}
	base = strings.TrimRightFunc(base, func(r rune) bool { return unicode.IsDigit(r) || r == '.' || r == '-' })
	return deniedPrograms[base]
}

var placeholderRe = regexp.MustCompile(`^<([a-z][a-z0-9_-]*)>$`)

// unsafeRune is white space, a control character (C0, C1) or a bidi
// control, none of which a fixed argument may hold.
func unsafeRune(r rune) bool {
	switch {
	case unicode.IsSpace(r), r < 0x20, r >= 0x7f && r <= 0x9f:
		return true
	case r == 0x061c, r == 0x200e, r == 0x200f, r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069:
		return true
	}
	return !unicode.IsPrint(r)
}

// kind is the target kind the person names, from the one <kind>
// placeholder in the arguments; every other argument must be a fixed word.
func (h *hostImportJSON) kind() (string, error) {
	kind := ""
	for _, a := range h.Args {
		if m := placeholderRe.FindStringSubmatch(a); m != nil {
			if kind != "" {
				return "", errors.New("the host import's arguments hold more than one placeholder")
			}
			kind = m[1]
			continue
		}
		if a == "" || strings.ContainsAny(a, "<>") || strings.ContainsFunc(a, unsafeRune) || !utf8.ValidString(a) {
			return "", fmt.Errorf("the host import's argument %s is not a fixed word (no space, control or bidi character)", strconv.Quote(printable(a)))
		}
	}
	if kind == "" {
		return "", errors.New("the host import's arguments name no <kind> for the person to give")
	}
	return kind, nil
}

func goos() string {
	if runtime.GOOS == "windows" {
		return "windows"
	}
	return runtime.GOOS
}

// allowedHostImport checks a plan's host import against the allow list
// and returns the form the client runs. Anything that is not exactly a
// form compiled into the client is refused, naming the pack: the plan
// alone never chooses what runs.
func allowedHostImport(packID string, h *hostImportJSON) (*hostImportForm, error) {
	if _, err := h.kind(); err != nil {
		return nil, err
	}
	name := h.Executable.Linux
	if goos() == "windows" {
		name = h.Executable.Windows
	}
	var sc *hostScriptJSON
	if goos() == "windows" {
		sc = h.Executable.Script.Windows
	} else {
		sc = h.Executable.Script.Linux
	}
	if deniedName(name) || (sc != nil && deniedName(sc.Interpreter) && !strings.EqualFold(sc.Interpreter, "node")) {
		return nil, fmt.Errorf("pack %s's host import names a shell or a general interpreter (%s), which tg connect never runs", packID, printable(name))
	}
	refuse := func(what string) (*hostImportForm, error) {
		return nil, fmt.Errorf("pack %s's host import is not one this tg knows (%s differs): tg connect runs only the host imports compiled into it (sf org display), never what a plan alone names; type the secret instead", packID, what)
	}
	for i := range hostImportForms {
		f := &hostImportForms[i]
		if f.pack != packID {
			continue
		}
		want := f.script[goos()]
		switch {
		case f.program[goos()] == "" || name != f.program[goos()]:
			return refuse("the program")
		case h.Executable.Java != nil:
			return refuse("the launch form")
		case (want == nil) != (sc == nil) || (want != nil && *want != *sc):
			return refuse("the entry script")
		case !slices.Equal(h.Args, f.args):
			return refuse("the arguments")
		case h.Variable != f.variable || h.Value != f.value:
			return refuse("the variable or the secret's path")
		case !maps.Equal(h.Answers, f.answers):
			return refuse("the answers")
		}
		return f, nil
	}
	return nil, fmt.Errorf("pack %s has a host import, and tg connect runs none for it: only the host imports compiled into tg (sf org display) are run; type the secret instead", packID)
}

// displayArgs is the command as the person knows it, with value in place
// of the placeholder.
func (f *hostImportForm) displayArgs(value string) string {
	return strings.Join(append([]string{f.display}, fillArgs(f.args, value)...), " ")
}

// kind is the form's one placeholder's kind.
func (f *hostImportForm) kind() string {
	for _, a := range f.args {
		if m := placeholderRe.FindStringSubmatch(a); m != nil {
			return m[1]
		}
	}
	return ""
}

func fillArgs(args []string, value string) []string {
	out := make([]string, len(args))
	for i, a := range args {
		if placeholderRe.MatchString(a) {
			a = value
		}
		out[i] = a
	}
	return out
}

// checkTargetValue checks the person's <kind> value as one target segment
// (internal/policy): letters, digits and _ . @ + -, not starting with a
// dash, at most 128 characters. Nothing else reaches the argument list.
func checkTargetValue(v string) error {
	if len(v) > maxTargetValue || strings.Contains(v, "/") || !policy.ValidTarget(v) {
		return fmt.Errorf("give one name of at most %d characters: letters, digits and _ . @ + -, not starting with a dash", maxTargetValue)
	}
	return nil
}

// hostCommand is a host import resolved once: exactly this program with
// exactly these arguments is shown to the person and, on their yes, run.
type hostCommand struct {
	exe     string
	args    []string
	name    string // for messages: the program as the person knows it
	value   string // the secret's JSON path
	answers map[string]string
	set     map[string]string // the form's environment.set, never the plan's
}

// prepare resolves an allowed form with the person's value: the program on
// PATH, its entry script when the form names one (hostexec.EntryScript, as
// the core does), never a shell wrapper (hostexec.ShellWrapper), and never
// a shell or a general interpreter by name, also through a link (node only
// as the form's entry script's interpreter).
func (f *hostImportForm) prepare(value string) (*hostCommand, error) {
	if err := checkTargetValue(value); err != nil {
		return nil, err
	}
	name := f.program[goos()]
	if name == "" {
		return nil, fmt.Errorf("pack %s's host import does not run on %s", f.pack, runtime.GOOS)
	}
	found, err := exec.LookPath(name)
	if err != nil {
		return nil, fmt.Errorf("%s was not found on PATH", name)
	}
	if abs, err := filepath.Abs(found); err == nil {
		found = abs
	}
	ex := &pack.Executable{Windows: f.program["windows"], Linux: f.program["linux"]}
	if s := f.script["windows"]; s != nil {
		ex.Script.Windows = &pack.Script{Interpreter: s.Interpreter, Path: s.Path}
	}
	if s := f.script["linux"]; s != nil {
		ex.Script.Linux = &pack.Script{Interpreter: s.Interpreter, Path: s.Path}
	}
	exe, lead, err := hostexec.EntryScript(&pack.Pack{Executable: ex}, found)
	if err != nil {
		return nil, err
	}
	if what := hostexec.ShellWrapper(exe); what != "" {
		return nil, fmt.Errorf("%s is %s, which tg never starts (no shell, D55)", exe, what)
	}
	viaScript := f.script[goos()] != nil && len(lead) == 1
	for _, p := range []string{exe, evalLinks(exe)} {
		if deniedName(p) && !(viaScript && strings.EqualFold(strings.TrimSuffix(strings.ToLower(filepath.Base(p)), ".exe"), f.script[goos()].Interpreter)) {
			return nil, fmt.Errorf("%s is a shell or a general interpreter, which tg connect never runs as a host import", p)
		}
	}
	return &hostCommand{exe: exe, args: append(lead, fillArgs(f.args, value)...), name: f.display, value: f.value, answers: f.answers, set: f.set}, nil
}

func evalLinks(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

// describe is the resolved program and each argument, quoted one by one,
// for the person's confirmation.
func (c *hostCommand) describe() string {
	parts := []string{strconv.Quote(printable(c.exe))}
	for _, a := range c.args {
		parts = append(parts, strconv.Quote(printable(a)))
	}
	return strings.Join(parts, " ")
}

// hostImportEnv is the bounded environment of a host import: the fixed
// list a backend gets from the core (runner.BaseEnv: the profile, the
// application data and temp folders), PATH (on Linux sf's #! line finds
// node through it), the variables that make Node trust the network's
// certificates and reach it through a proxy, NO_COLOR, and the form's own
// settings (set: the shipped pack's environment.set, compiled in; they win
// over the client's environment). Nothing else of the client's
// environment passes, and nothing of the plan's: no TG_ variable, no
// token, nothing that would pick another org (SF_TARGET_ORG) or carry a
// credential, no NODE_OPTIONS.
func hostImportEnv(set map[string]string) []string {
	vars := map[string]string{"NO_COLOR": "1"}
	for k, v := range set {
		vars[k] = v
	}
	return runner.BuildEnv(append(append([]string(nil), runner.BaseEnv...), hostImportPassed...), vars)
}

// hostImportPassed are the variables a host import gets beyond
// runner.BaseEnv.
var hostImportPassed = []string{"PATH", "NODE_USE_SYSTEM_CA", "NODE_EXTRA_CA_CERTS", "SSL_CERT_FILE", "SSL_CERT_DIR",
	"HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "https_proxy", "http_proxy", "no_proxy"}

// hostImportResult is what a host import gives: the secret and the
// non-secret answers by target kind. The secret is only ever sent to the
// secret route.
type hostImportResult struct {
	secret  string
	answers map[string]string
}

// run runs the resolved command, already confirmed. An error never quotes
// the program's output: only its exit code, or why its answer could not
// be used.
func (c *hostCommand) run(timeout time.Duration) (*hostImportResult, error) {
	dir, err := os.UserHomeDir()
	if err != nil {
		dir = os.TempDir()
	}
	res, err := runner.Run(context.Background(), runner.Spec{Path: c.exe, Args: c.args, Env: hostImportEnv(c.set), Dir: dir,
		Timeout: timeout, MaxOutput: maxHostImportOutput})
	if err != nil {
		return nil, fmt.Errorf("%s could not be started: %v", filepath.Base(c.exe), err)
	}
	switch {
	case res.TimedOut:
		return nil, fmt.Errorf("%s did not finish within %s and was stopped", c.name, timeout)
	case res.Overflow:
		return nil, fmt.Errorf("%s wrote more than %d bytes and was stopped", c.name, maxHostImportOutput)
	case res.ExitCode != 0:
		return nil, fmt.Errorf("%s exited with %d (its messages are not shown: they may hold a secret)", c.name, res.ExitCode)
	}
	var doc any
	dec := json.NewDecoder(bytes.NewReader(res.Stdout))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("%s's answer is not JSON (it is not shown)", c.name)
	}
	secret, ok := jsonAtPath(doc, c.value).(string)
	if !ok || secret == "" {
		return nil, fmt.Errorf("%s's answer has no text at %s (it is not shown)", c.name, c.value)
	}
	if err := credential.CheckSecret(secret); err != nil {
		return nil, fmt.Errorf("the value at %s cannot be a secret: %v", c.value, err)
	}
	out := &hostImportResult{secret: secret, answers: map[string]string{}}
	for kind, path := range c.answers {
		// An answer is offered as a whitelist pick, so it is shown: never
		// the secret itself.
		if v, ok := jsonAtPath(doc, path).(string); ok && v != secret && checkTargetValue(v) == nil {
			out.answers[kind] = v
		}
	}
	return out, nil
}

// jsonAtPath follows a JSON path: "$", or keys separated by dots
// (pack-format.md section 12).
func jsonAtPath(v any, path string) any {
	if path == "$" {
		return v
	}
	for _, key := range strings.Split(path, ".") {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[key]
	}
	return v
}
