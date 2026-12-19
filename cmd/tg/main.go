// Command tg is the AI tool gateway. `tg <command-word> <args...>` is the thin
// client: it sends the arguments to the local core, starting it on first use,
// and prints what comes back. `tg serve` is the core. The other commands work
// on packs and the execution log without a core.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/SeanSobey/tool-gateway/internal/client"
	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/packtest"
	"github.com/SeanSobey/tool-gateway/internal/version"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Exit codes of tg's own commands. Gateway outcomes of a pack command use the
// reserved codes in package wire (120 to 125).
const (
	exitOK      = 0
	exitFailed  = 1 // a refusal, a failed check or a pack that does not load
	exitUsage   = 2 // a usage error
	defaultDir  = "packs"
	usageString = `tg is the AI tool gateway.

Usage:
  tg [--env <name>] <command-word> <args...>
                                     run a pack command through the local core
  tg <command-word> [words] --help   help from the grammar, for allowed commands only
  tg core start|stop|status          manage the local core
  tg use [<tenant>] [--profile <name> | --no-profile]
                                     show or set your default tenant and profile
  tg admin <noun> <verb> [flags]     tenants, members, connections, packs, commands,
                                     policies, whitelists, profiles, executions and
                                     the audit trail (tg admin help)
  tg scope create|list|show|revoke   hand a subagent a narrower scope (tg scope help)
  tg whoami                          who you are to the gateway, and what bounds you
  tg catalog search|describe         the commands you may run, and one in detail
                                     (--env before catalog or after the words)
  tg simulate [--env E] <command line>
                                     what the gateway would decide, and why; runs nothing
  tg history                         your own executions
  tg policy show | tg whitelist show the rules and whitelist entries that apply to you
                                     (these read commands take --output text|json and work
                                     under TG_SCOPE too: tg catalog help)
  tg mcp                             the read commands as MCP tools over stdio, for an
                                     agent's MCP client; needs TG_SCOPE (tg mcp --help)
  tg ui [--no-browser]               open the admin UI in your browser, signed in
  tg connect <pack> [--env E] [--host H] [--plan | --rotate] | --status [--json]
                                     set a backend up, guided, in an interactive terminal; its
                                     plan, a new secret, or each pack's state (tg connect help)
  tg tools sync --reason R | list    install the backend versions the lock file lists into the
                                     tool store, or show their state (tg tools help)
  tg approvals                       the requests waiting for your approval (exit 125 gave their ids)
  tg approve <id> [--reject --reason R]
                                     read a request (its arguments and text, paged) and approve
                                     or reject it, yourself, in an interactive terminal; never
                                     with TG_SCOPE (tg approve help)
  tg log show [--last N] [--json]    recent executions (tg admin execution list)
  tg serve                           run the core in the foreground
  tg version
  tg packs list  [--dir <path>]
  tg packs check [--dir <path>]
  tg packs generate --from sf|twg|mcp|gcx|rd|m365 --listing <file> [--describe <folder>] --pack <id>
                    --versions <range> --command <path>... [--read <path>]...
                    [--forbid <--flag>=<reason>]... [--target <--flag>=<kind>]... [--out <file>]
                                     write a draft grammar from a captured CLI listing
  tg packs diff --from sf|twg|mcp|gcx|rd|m365 --old <file> --new <file> [--old-describe <folder>]
                [--new-describe <folder>] [--json]
                                     commands added, removed and changed between two listings
  tg parse [--dir <path>] [--hint name=value]... <pack-command> <args...>

Exit codes of a pack command: the backend's own exit code when it ran;
120 refused by the grammar, 121 denied (policy, the whitelist, a command not
enabled, the read-only rule, a tenant you do not belong to, or a profile you
may not use), 122 limit reached or timed out, 123 gateway error (for example
no connection, or no single connection for the environment), 124 core
unavailable, 125 approval pending (a person runs tg approve <id>, then the
same command is run again exactly as it was).

TG_TENANT chooses the tenant (id or name) for one shell; TG_PROFILE the profile
(id or name; otherwise the one tg use --profile stored applies, in the default
tenant only); TG_ENV the environment when --env is not given (packs without
environments, such as glab, ignore it); TG_CLIENT names the agent (claude-code,
kiro or other); TG_SCOPE holds a scope token a parent handed to this subagent,
and when it is set tg sends only that token.

TG_CORE_URL (https://<name>:<port>) and TG_CORE_DIR (the core's client folder)
point tg at a core running in a container (local Docker mode): tg then talks
to it over HTTPS, trusts only the certificate in that folder, and never
starts a core.

The default pack folder for packs and parse is "packs" in the working directory.
`
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run executes tg with args and returns the exit code.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usageString)
		return exitUsage
	}
	switch args[0] {
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usageString)
		return exitOK
	case "version":
		if len(args) > 1 {
			fmt.Fprintln(stderr, "tg: version takes no arguments")
			return exitUsage
		}
		fmt.Fprint(stdout, version.String())
		return exitOK
	case "packs":
		return runPacks(args[1:], stdout, stderr)
	case "parse":
		return runParse(args[1:], stdout, stderr)
	case "serve":
		return runServe(args[1:], stderr)
	case "core":
		return runCore(args[1:], stdout, stderr)
	case "log":
		return runLog(args[1:], stdout, stderr)
	case "admin":
		return runAdmin(args[1:], stdout, stderr)
	case "use":
		return runUse(args[1:], stdout, stderr)
	case "scope":
		return runScope(args[1:], stdout, stderr)
	case "ui":
		return runUI(args[1:], stdout, stderr)
	case "connect":
		return runConnect(args[1:], stdout, stderr)
	case "whoami":
		return runWhoami(args[1:], stdout, stderr)
	case "catalog":
		return runCatalog(args[1:], stdout, stderr)
	case "simulate":
		return runSimulate(args[1:], stdout, stderr)
	case "history":
		return runHistory(args[1:], stdout, stderr)
	case "policy", "whitelist":
		return runPolicyRead(args[0], args[1:], stdout, stderr)
	case "mcp":
		return runMCP(args[1:], os.Stdin, stdout, stderr)
	case "tools":
		return runTools(args[1:], stdout, stderr)
	case "approve":
		return runApprove(args[1:], stdout, stderr)
	case "approvals":
		return runApprovals(args[1:], stdout, stderr)
	}
	// Gateway options come before the pack's command word. The only one is
	// --env; everything after the command word goes to the core untouched.
	env, args, err := gatewayOptions(args)
	if err != nil {
		fmt.Fprintf(stderr, "tg: %v\n", err)
		return exitUsage
	}
	// tg --env E catalog ... is tg catalog ... --env E, so the
	// one form the instructions teach (tg --env <label> <pack>) works for
	// the catalog too. Given both ways, the catalog refuses it as given
	// twice.
	if args[0] == "catalog" {
		if len(args) > 1 && (args[1] == "search" || args[1] == "describe") {
			return runCatalog(append([]string{args[1], "--env", env}, args[2:]...), stdout, stderr)
		}
		return runCatalog(args[1:], stdout, stderr)
	}
	// tg's other own words take no --env before them; say so here rather
	// than let the core answer that no pack has the word.
	if contains(pack.Reserved, args[0]) {
		fmt.Fprintf(stderr, "tg: %s is tg's own command, not a pack's: --env before the command word is taken only for a pack's command and for tg catalog (tg help)\n", args[0])
		return exitUsage
	}
	c, err := client.New()
	if err != nil {
		fmt.Fprintf(stderr, "tg: %v\n", err)
		return wire.ExitUnavailable
	}
	if last := args[len(args)-1]; len(args) == 1 || last == "--help" || last == "-h" {
		help := args
		if len(args) > 1 {
			help = args[:len(args)-1]
		}
		return c.Help(help, env, stdout, stderr)
	}
	c.FileRows = fileRows
	return c.Exec(args, env, stdout, stderr)
}

// fileRows is the client's file table (D153): nil is the one compiled into
// tg (client.ShippedFileRows). Only this package's TestMain sets it, adding
// the wr fixture's rows in the test binary that runs as tg; nothing a core,
// plan or pack sends ever reaches it.
var fileRows []client.FileRow

// gatewayOptions takes the gateway's own options off the front of a pack
// command: --env <name> or --env=<name>, given at most once, before the
// command word.
func gatewayOptions(args []string) (string, []string, error) {
	env, seen := "", false
	for len(args) > 0 && strings.HasPrefix(args[0], "--env") {
		name, val, hasVal := strings.Cut(args[0], "=")
		if name != "--env" {
			return "", nil, fmt.Errorf("unknown gateway option %s; the only gateway option is --env <name>, before the command word", name)
		}
		if seen {
			return "", nil, fmt.Errorf("--env given twice")
		}
		seen = true
		args = args[1:]
		if !hasVal {
			if len(args) == 0 {
				return "", nil, fmt.Errorf("--env needs an environment name")
			}
			val, args = args[0], args[1:]
		}
		if strings.TrimSpace(val) == "" {
			return "", nil, fmt.Errorf("--env needs an environment name")
		}
		env = val
	}
	if len(args) == 0 {
		return "", nil, fmt.Errorf("no command word after --env; usage: tg --env <name> <command-word> <args...>")
	}
	return env, args, nil
}

const coreUsage = `usage: tg core start|stop|status

  start   start the local core if none is running (in local mode any command
          that needs it also starts it), then print its status
  stop    ask the local core to stop and wait until it has
  status  whether the core answers: its pid, port, version, start time and
          state folder; exit 0 when it answers, 1 when it does not
`

func runCore(args []string, stdout, stderr io.Writer) int {
	if len(args) == 1 && (args[0] == "help" || args[0] == "--help" || args[0] == "-h") {
		fmt.Fprint(stdout, coreUsage)
		return exitOK
	}
	if len(args) != 1 || (args[0] != "start" && args[0] != "stop" && args[0] != "status") {
		fmt.Fprint(stderr, "tg: "+coreUsage)
		return exitUsage
	}
	c, err := client.New()
	if err != nil {
		fmt.Fprintf(stderr, "tg: %v\n", err)
		return wire.ExitUnavailable
	}
	switch args[0] {
	case "start":
		return c.Start(stdout, stderr)
	case "stop":
		return c.Stop(stdout, stderr)
	case "status":
		return c.Status(stdout, stderr)
	}
	fmt.Fprint(stderr, "tg: "+coreUsage)
	return exitUsage
}

func runPacks(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "generate" {
		return runPacksGenerate(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "diff" {
		return runPacksDiff(args[1:], stdout, stderr)
	}
	if len(args) == 0 || (args[0] != "list" && args[0] != "check") {
		fmt.Fprintln(stderr, "tg: usage: tg packs list|check [--dir <path>] | generate ... | diff ...")
		return exitUsage
	}
	fs := flag.NewFlagSet("tg packs "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", defaultDir, "folder that holds the packs")
	if err := fs.Parse(args[1:]); err != nil {
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "tg: unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	}
	if args[0] == "list" {
		return packsList(*dir, stdout, stderr)
	}
	return packsCheck(*dir, stdout, stderr)
}

func printErrors(stderr io.Writer, err error) {
	for _, line := range strings.Split(err.Error(), "\n") {
		fmt.Fprintf(stderr, "tg: %s\n", line)
	}
}

func packsList(dir string, stdout, stderr io.Writer) int {
	packs, err := pack.LoadDir(dir)
	for _, p := range packs {
		fmt.Fprintf(stdout, "%s  adapter=%s  command=%s\n", p.ID, p.Adapter, p.Command)
		for _, g := range p.Grammars {
			fmt.Fprintf(stdout, "  %s (%s): %d commands\n", g.File, g.Versions, len(g.Grammar.Commands))
		}
	}
	if err != nil {
		printErrors(stderr, err)
		return exitFailed
	}
	if len(packs) == 0 {
		fmt.Fprintf(stderr, "tg: no packs found in %s\n", dir)
		return exitFailed
	}
	return exitOK
}

func packsCheck(dir string, stdout, stderr io.Writer) int {
	packs, err := pack.LoadDir(dir)
	loadErrors := 0
	if err != nil {
		printErrors(stderr, err)
		loadErrors = len(strings.Split(err.Error(), "\n"))
	}
	passed, failed := 0, 0
	for _, p := range packs {
		fmt.Fprintf(stdout, "pack %s: loaded\n", p.ID)
		for _, rel := range p.Tests {
			s, err := packtest.Load(p, rel)
			if err != nil {
				printErrors(stderr, err)
				loadErrors += len(strings.Split(err.Error(), "\n"))
				continue
			}
			for _, r := range packtest.Run(p, s) {
				if r.OK {
					passed++
					fmt.Fprintf(stdout, "PASS %s %s: %s\n", p.ID, rel, r.Case)
				} else {
					failed++
					fmt.Fprintf(stdout, "FAIL %s %s: %s: %s\n", p.ID, rel, r.Case, r.Problem)
				}
			}
		}
	}
	fmt.Fprintf(stdout, "%d packs, %d cases: %d passed, %d failed; %d load errors\n", len(packs), passed+failed, passed, failed, loadErrors)
	if failed > 0 || loadErrors > 0 || len(packs) == 0 {
		return exitFailed
	}
	return exitOK
}

// parseOutput is what tg parse prints.
type parseOutput struct {
	Result  string            `json:"result"`
	Pack    string            `json:"pack"`
	Request *grammar.Request  `json:"request,omitempty"`
	Refusal *grammar.Refusal  `json:"refusal,omitempty"`
	Hints   map[string]string `json:"hints,omitempty"`
}

func runParse(args []string, stdout, stderr io.Writer) int {
	dir := defaultDir
	hints := map[string]string{}
	i := 0
options:
	for ; i < len(args); i++ {
		name, val, hasVal := strings.Cut(args[i], "=")
		if name != "--dir" && name != "--hint" {
			break options
		}
		if !hasVal {
			if i+1 >= len(args) {
				fmt.Fprintf(stderr, "tg: %s needs a value\n", name)
				return exitUsage
			}
			i++
			val = args[i]
		}
		if name == "--dir" {
			dir = val
			continue
		}
		hn, hv, ok := strings.Cut(val, "=")
		if !ok {
			fmt.Fprintf(stderr, "tg: --hint must be name=value, found %q\n", val)
			return exitUsage
		}
		if !contains(pack.Hints, hn) {
			fmt.Fprintf(stderr, "tg: unknown hint %q; known hints are %s\n", hn, strings.Join(pack.Hints, ", "))
			return exitUsage
		}
		if _, dup := hints[hn]; dup {
			fmt.Fprintf(stderr, "tg: hint %q given twice\n", hn)
			return exitUsage
		}
		hints[hn] = hv
	}
	if i >= len(args) {
		fmt.Fprintln(stderr, "tg: usage: tg parse [--dir <path>] [--hint name=value]... <pack-command> <args...>")
		return exitUsage
	}
	word, rest := args[i], args[i+1:]

	packs, err := pack.LoadDir(dir)
	var p *pack.Pack
	for _, candidate := range packs {
		if candidate.Command == word {
			p = candidate
		}
	}
	if p == nil {
		if err != nil {
			printErrors(stderr, err)
		}
		fmt.Fprintf(stderr, "tg: no pack in %s has the command word %q\n", dir, word)
		return exitFailed
	}
	g, err := p.Grammar()
	if err != nil {
		printErrors(stderr, err)
		return exitFailed
	}

	out := parseOutput{Pack: p.ID}
	if len(hints) > 0 {
		out.Hints = hints
	}
	req, err := grammar.Parse(g, rest, hints)
	code := exitOK
	var ref *grammar.Refusal
	switch {
	case err == nil:
		out.Result, out.Request = "accept", req
	case errors.As(err, &ref):
		out.Result, out.Refusal = "refuse", ref
		code = exitFailed
	default:
		fmt.Fprintf(stderr, "tg: %v\n", err)
		return exitFailed
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(out); err != nil {
		fmt.Fprintf(stderr, "tg: %v\n", err)
		return exitFailed
	}
	return code
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}
