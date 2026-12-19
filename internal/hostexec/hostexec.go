// Package hostexec works out how a pack's own CLI program is started on a
// machine, as an argument list and never through a shell (decision
// D55): the core uses it for the backends it runs, and the client (decision D71) for the host import it runs on the person's machine,
// so the two start a program the same way. It moved here from the core
// unchanged.
package hostexec

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/SeanSobey/tool-gateway/internal/pack"
)

// EntryScript returns the program to start and the arguments that come
// first, for a pack whose executable on this platform is a wrapper around an
// entry script (decision D55: no shell, so a Windows batch file is
// never run). The interpreter is the one in the wrapper's folder, as npm's
// wrapper itself prefers, else the one on PATH; the script must be a regular
// file inside the wrapper's folder. Anything else is an error that names what
// was expected, and the pack cannot run.
func EntryScript(p *pack.Pack, wrapper string) (string, []string, error) {
	sc := p.Executable.Script.Linux
	if runtime.GOOS == "windows" {
		sc = p.Executable.Script.Windows
	}
	if sc == nil {
		return wrapper, nil, nil
	}
	dir := filepath.Dir(wrapper)
	script := filepath.Join(dir, filepath.FromSlash(sc.Path))
	if st, err := os.Stat(script); err != nil || !st.Mode().IsRegular() {
		return "", nil, fmt.Errorf("%s is not the wrapper this pack knows: its entry script %s was not found beside it (only npm's layout is supported; another installer's is refused)", wrapper, script)
	}
	interp := ""
	for _, name := range []string{sc.Interpreter, sc.Interpreter + ".exe"} {
		cand := filepath.Join(dir, name)
		if st, err := os.Stat(cand); err == nil && st.Mode().IsRegular() && (runtime.GOOS != "windows" || strings.HasSuffix(strings.ToLower(name), ".exe")) {
			interp = cand
			break
		}
	}
	if interp == "" {
		found, err := exec.LookPath(sc.Interpreter)
		if err != nil {
			return "", nil, fmt.Errorf("%s, which starts %s, was found neither beside %s nor on PATH", sc.Interpreter, script, wrapper)
		}
		if interp, err = filepath.Abs(found); err != nil {
			return "", nil, err
		}
	}
	return interp, []string{script}, nil
}

// FirstLine returns the first line of a file, at most 256 bytes, or "".
func FirstLine(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	buf := make([]byte, 256)
	n, _ := io.ReadFull(f, buf)
	line, _, _ := strings.Cut(string(buf[:n]), "\n")
	return strings.TrimSuffix(line, "\r")
}

// shells are the program names a #! line may not name (D55).
var shells = map[string]bool{"sh": true, "bash": true, "dash": true, "ash": true, "ksh": true, "mksh": true, "zsh": true,
	"csh": true, "tcsh": true, "fish": true, "busybox": true, "pwsh": true, "powershell": true}

// ShellWrapper says what a program is when it may not be started directly,
// or "": a Windows batch file (.bat.cmd), a PowerShell script, or a script
// whose #! line names a shell, directly or through env, with or without
// env's options and assignments (rd's bin/rd, a version manager's shim).
// Only the first line is read. It is checked for every program the core
// starts and every program a backend finds on its PATH.
func ShellWrapper(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".bat", ".cmd":
		return "a Windows batch file"
	case ".ps1":
		return "a PowerShell script"
	}
	rest, ok := strings.CutPrefix(FirstLine(path), "#!")
	if !ok {
		return ""
	}
	fields := strings.Fields(rest)
	for len(fields) > 0 {
		prog := fields[0]
		if i := strings.LastIndexAny(prog, `/\`); i >= 0 {
			prog = prog[i+1:]
		}
		prog = strings.TrimSuffix(strings.ToLower(prog), ".exe")
		if prog != "env" {
			if shells[prog] {
				return "a shell script (" + prog + ")"
			}
			return ""
		}
		// env [-i] [-u NAME] [-S 'prog args'] [NAME=value]... prog
		fields = fields[1:]
	scan:
		for len(fields) > 0 {
			f := fields[0]
			switch {
			case f == "-S" || f == "--split-string" || f == "--":
				fields = fields[1:]
			case strings.HasPrefix(f, "-S"):
				fields[0] = strings.TrimPrefix(f, "-S")
			case strings.HasPrefix(f, "--split-string="):
				fields[0] = strings.TrimPrefix(f, "--split-string=")
			case f == "-u" || f == "--unset" || f == "-C" || f == "--chdir":
				fields = fields[min(2, len(fields)):]
			case strings.HasPrefix(f, "-"):
				fields = fields[1:]
			case strings.Contains(f, "="):
				fields = fields[1:]
			default:
				break scan
			}
		}
	}
	return ""
}
