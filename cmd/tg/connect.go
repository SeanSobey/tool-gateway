package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/client"
	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// tg connect (decisions D71, D72 and D73): the guided set-up
// of one pack in one environment on the core's onboarding API
// (api/openapi.yaml, tag onboarding): plan, apply without picks, the
// secrets, the whitelist picks, apply with them, verify. Every step is the
// API's, which finds what is done and keeps it, so a rerun is safe.

const connectUsage = `usage: tg connect <pack> [--env E] [--host H] [--name N] [--reads a,b] [--reason R] [--log FILE]
       tg connect <pack> --plan [--env E] [--host H] [--name N] [--reads a,b] [--json] [--log FILE]
       tg connect <pack> --rotate [--env E] [--host H] [--reason R] [--log FILE]
       tg connect --status [<pack>] [--env E] [--json] [--log FILE]
       tg connect --all --hosts FILE [--plan] [--reason R] [--log FILE]

Sets a backend up in the selected tenant in one guided run (tenant
administrators): the credential reference and the connection, the review
of the pack's default reads (by a platform administrator only) and their
enabling, the tenant's allow rule for the environment, the secrets, your
whitelist picks, and a verify read. What is already done is kept, so
running it again is safe; each step's state is printed.

The questions need an interactive terminal: standard input and standard
error must both be one. Git Bash's window gives programs pipes, not a
console: use PowerShell or Windows Terminal. A secret is typed hidden, read
from an env file your connect.yaml maps (after you confirm the file and the
variable names), or, for sf, read from your own sf login on this machine
(after you confirm the command); it goes only to the core's secret route
and is never shown, logged or kept. There is no --yes, and a secret is never
taken from a flag or a pipe.

  --env E      the environment; required for a pack with environments
  --host H     the upstream host of a new connection (asked when needed);
               for a pack whose host is a target (sqlcmd's server), which
               has a connection per host in an environment, the host picks
               one (with --rotate too), and a new host adds a connection
  --name N     a new connection's name (default <pack> or <pack>-<env>)
  --reads a,b  the default reads to review and enable (default: all)
  --reason R   the reason the audit trail records (at least 8 characters;
               default "set up with tg connect", or "secret replaced with
               tg connect --rotate")
  --plan       show what would be done and what is needed; changes nothing
               and needs no terminal
  --rotate     replace the secrets of the pack's connection (an expired or
               expiring secret), then verify
  --status     one line per pack and environment (per host, for a pack with
               several connections in one): its state, the secret's expiry
               or age, and the next step; needs no terminal
  --json       with --plan or --status: the core's answer as it is
  --all        connect every pack and environment the hosts file lists, in
               its order, in this one terminal (with --plan: show each plan);
               a pack already connected is reported exists and asks nothing,
               the picks are skipped where the whitelist already has entries,
               and a secret typed for a pack and host can be used again for
               the next environment on the same host. One line per entry at
               the end; exit 0 only when every entry is connected
  --hosts FILE the hosts file for --all (schema tg-hosts/v0: connections, each
               a pack, an optional env and name, and a host; a pack and
               environment once, or once per host with its own name for a
               pack whose host is a target)
  --log FILE   also append to FILE every line tg connect prints on standard
               output and standard error, its tg: failure lines included;
               never a question, a refused answer's reason or a secret
               typed at a hidden prompt, but the names, hosts and picks you
               typed appear in the steps they took part in; the terminal
               still shows everything

connect.yaml, in tg's state folder or where TG_CONNECT_CONFIG points, maps a
pack's secret to a variable of an env file on this machine, and can answer
the login (choice), the instance NAMEs (names) and an optional secret to go
without (skip) for a new connection (docs/guide.md, "Connect a backend").
tg connect is not available with TG_SCOPE set.
`

// connectPrompter asks the person. line is a visible answer, trimmed;
// secret a hidden one. Both fail at the end of input.
type connectPrompter interface {
	line(question string) (string, error)
	secret(question string) (string, error)
}

// connectDeps are what tg connect takes from the machine; a test replaces
// them (no pty is available to tests).
type connectDeps struct {
	// terminal reports whether standard input and standard error are both
	// an interactive terminal.
	terminal func() bool
	prompt   connectPrompter
	// hostImportTimeout bounds a host import.
	hostImportTimeout time.Duration
	now               func() time.Time
}

func realConnectDeps(stderr io.Writer) connectDeps {
	return connectDeps{
		terminal:          func() bool { return isTerminal(os.Stdin) && isTerminal(os.Stderr) },
		prompt:            &termPrompter{in: os.Stdin, r: bufio.NewReaderSize(os.Stdin, maxSecretInput+2), w: stderr},
		hostImportTimeout: hostImportTimeout,
		now:               time.Now,
	}
}

// errNoAnswer is the end of input at a question.
var errNoAnswer = errors.New("no answer (end of input)")

// termPrompter asks on standard error and reads standard input, a
// terminal: one shared buffer, so a line typed ahead is not lost, and echo
// off while a secret is typed (noEcho, as tg admin credential set).
type termPrompter struct {
	in *os.File
	r  *bufio.Reader
	w  io.Writer
}

// readLine reads one line of at most max bytes; a longer one is read to
// its end and refused.
func readLine(r *bufio.Reader, max int) (string, error) {
	var b []byte
	long := false
	for {
		c, err := r.ReadByte()
		if err != nil {
			if len(b) == 0 || !errors.Is(err, io.EOF) {
				return "", errNoAnswer
			}
			break
		}
		if c == '\n' {
			break
		}
		if len(b) >= max {
			long = true
			continue
		}
		b = append(b, c)
	}
	if long {
		return "", fmt.Errorf("the answer is longer than %d bytes", max)
	}
	return strings.TrimSuffix(string(b), "\r"), nil
}

func (p *termPrompter) line(q string) (string, error) {
	fmt.Fprint(p.w, q)
	s, err := readLine(p.r, 4096)
	return strings.TrimSpace(s), err
}

func (p *termPrompter) secret(q string) (string, error) {
	restore, ok := noEcho(p.in)
	if !ok {
		return "", errors.New("standard input is not a terminal, so a secret cannot be typed hidden")
	}
	defer guardEcho(restore, p.w)()
	fmt.Fprint(p.w, q)
	s, err := readLine(p.r, maxSecretInput)
	fmt.Fprintln(p.w)
	return s, err
}

// runConnect is tg connect.
func runConnect(args []string, stdout, stderr io.Writer) int {
	return connectMain(args, stdout, stderr, realConnectDeps(stderr))
}

func connectMain(args []string, stdout, stderr io.Writer, deps connectDeps) int {
	if len(args) > 0 && (args[0] == "help" || args[0] == "--help" || args[0] == "-h") {
		fmt.Fprint(stdout, connectUsage)
		return exitOK
	}
	usage := func(msg string) int {
		fmt.Fprintf(stderr, "tg: %s\n%s", msg, connectUsage)
		return exitUsage
	}
	o, err := parseOpts(args, map[string]bool{"env": true, "host": true, "name": true, "reads": true, "reason": true,
		"plan": false, "rotate": false, "status": false, "json": false, "all": false, "hosts": true, "log": true})
	if err != nil {
		return usage(err.Error())
	}
	on := func(name string) bool { return o.get(name) == "true" }
	mode := ""
	for _, m := range []string{"plan", "rotate", "status"} {
		if on(m) {
			if mode != "" {
				return usage("--" + mode + " and --" + m + " cannot be given together")
			}
			mode = m
		}
	}
	all := on("all")
	switch {
	case all != o.has("hosts"):
		return usage("--all and --hosts go together")
	case all && (mode == "rotate" || mode == "status"):
		return usage("--all goes alone or with --plan")
	case all && len(o.pos) > 0:
		return usage("--all takes no pack: the hosts file names them")
	case all && (o.has("env") || o.has("host") || o.has("name") || o.has("reads")):
		return usage("with --all, the environment, host and name come from the hosts file (and --reads is not taken)")
	case all && on("json"):
		return usage("--json does not go with --all")
	case all && strings.TrimSpace(o.get("hosts")) == "":
		return usage("--hosts needs a value")
	case all && mode == "plan" && o.has("reason"):
		return usage("--reason is for a change")
	case all:
	case mode == "status" && len(o.pos) > 1:
		return usage("--status takes at most one pack")
	case mode != "status" && len(o.pos) != 1:
		return usage("tg connect takes one pack")
	case on("json") && mode != "plan" && mode != "status":
		return usage("--json goes with --plan or --status")
	case mode == "status" && (o.has("host") || o.has("name") || o.has("reads")):
		return usage("--host, --name and --reads are for setting a pack up")
	case mode == "rotate" && (o.has("name") || o.has("reads")):
		// --host picks the connection when the environment has several of
		// a pack whose host is a target (host-target routing).
		return usage("--name and --reads are for setting a pack up")
	case mode == "status" && o.has("reason"), mode == "plan" && o.has("reason"):
		return usage("--reason is for a change")
	}
	for _, f := range []string{"env", "host", "name", "reads", "reason", "log"} {
		if o.has(f) && strings.TrimSpace(o.get(f)) == "" {
			return usage("--" + f + " needs a value")
		}
	}
	// --log: what tg prints from here on is also appended to
	// the file. The questions and a refused answer's reason are not (they
	// go to the terminal only, through the prompter and r.asked), and no
	// secret is ever printed; a visible answer (a host, a NAME, a pick)
	// reaches the file in the step lines it took part in.
	asked := stderr
	if o.has("log") {
		lf, err := openConnectLog(strings.TrimSpace(o.get("log")), stderr)
		if err != nil {
			fmt.Fprintf(stderr, "tg: --log: %v\n", err)
			return exitFailed
		}
		defer lf.close()
		stdout, stderr = teeWriter{w: stdout, log: lf}, teeWriter{w: stderr, log: lf}
	}
	// A subagent's shell holds a scope; onboarding is the person's own
	// administration, as the admin UI is (tg ui).
	if strings.TrimSpace(os.Getenv(wire.EnvScope)) != "" {
		fmt.Fprintf(stderr, "tg: tg connect is not available with %s set: a scope cannot set a backend up\n", wire.EnvScope)
		return wire.ExitDenied
	}
	interactive := mode == "" || mode == "rotate"
	if interactive && !deps.terminal() {
		fmt.Fprint(stderr, "tg: tg connect asks questions and reads secrets hidden, so standard input and standard error must both be an\n"+
			"interactive terminal, and here they are not (Git Bash's window, a pipe or a script gives programs no console).\n"+
			"Use PowerShell or Windows Terminal. A secret is never read from a pipe. tg connect --plan and --status need no\n"+
			"terminal.\n")
		return exitUsage
	}
	r := &connectRun{deps: deps, out: stdout, errOut: stderr, asked: asked, env: strings.TrimSpace(o.get("env")),
		host: strings.TrimSpace(o.get("host")), name: strings.TrimSpace(o.get("name")), reason: strings.TrimSpace(o.get("reason")), json: on("json")}
	if len(o.pos) == 1 {
		r.packID = o.pos[0]
	}
	if o.has("reads") {
		for _, p := range strings.Split(o.get("reads"), ",") {
			if p = strings.Join(strings.Fields(p), " "); p != "" {
				r.reads = append(r.reads, p)
			}
		}
	}
	if r.reason != "" && len(r.reason) < 8 {
		return usage("--reason needs at least 8 characters")
	}
	// The hosts file is read and checked whole before anything is asked or
	// sent, so a wrong one stops the run at once.
	var hosts *hostsFile
	if all {
		if hosts, err = loadHostsFile(strings.TrimSpace(o.get("hosts"))); err != nil {
			fmt.Fprintf(stderr, "tg: %s\nNothing was run.\n", printable(err.Error()))
			return exitFailed
		}
	}
	if interactive {
		// connect.yaml is read before anything changes, so a wrong one
		// stops the run at once.
		if r.cfg, err = loadConnectConfig(); err != nil {
			fmt.Fprintf(stderr, "tg: %v\n", err)
			return exitFailed
		}
	}
	c, err := client.New()
	if err != nil {
		fmt.Fprintf(stderr, "tg: %v\n", err)
		return wire.ExitUnavailable
	}
	r.c = c
	r.x = &adminCtx{c: c, o: &opts{vals: map[string]string{}}, stdout: stdout, stderr: stderr}
	if r.t, err = r.x.tenant(); err != nil {
		return r.x.fail(err)
	}
	if all {
		// A pack and environment listed more than once: only for a pack the
		// core routes by host, checked before any entry runs.
		if len(hosts.repeats()) > 0 {
			routed, err := r.hostRoutedPacks()
			if err != nil {
				return r.x.fail(err)
			}
			if err := hosts.checkRepeats(routed); err != nil {
				fmt.Fprintf(stderr, "tg: the hosts file %s: %s\nNothing was run.\n", printable(strings.TrimSpace(o.get("hosts"))), printable(err.Error()))
				return exitFailed
			}
		}
		return r.all(hosts, mode == "plan")
	}
	switch mode {
	case "status":
		return r.status()
	case "plan":
		return r.planOnly()
	case "rotate":
		return r.rotate()
	}
	return r.wizard()
}

// connectRun is one tg connect.
type connectRun struct {
	c      *client.Client
	x      *adminCtx
	t      *tenantJSON
	deps   connectDeps
	out    io.Writer
	errOut io.Writer
	// asked is where a refused answer's reason is printed: standard error,
	// never the --log file, as the reason may quote the answer.
	asked io.Writer
	cfg   *connectConfig

	packID, env, host, name, reason string
	reads                           []string
	json                            bool

	// What the person chose for a new reference.
	choice    *int
	provider  string
	file      string
	variables []string
	// hostImportUsed: a secret came from the host import.
	hostImportUsed bool
	// answers are the host import's non-secret answers, by target kind,
	// offered as whitelist choices (never preselected).
	answers map[string]string
	// own is the person's own target by kind (their username), given for
	// the host import in this run: where the kind's whitelist holds a
	// suffix pattern (D150), it must match one (checked when given, and
	// again after the picks), and verify runs on it. Never offered as a
	// pick.
	own map[string]string

	// batch is the run of tg connect --all this entry is part of; nil for
	// a single tg connect.
	batch *connectBatch
	// manyHosts: the hosts file lists this entry's pack and environment
	// once per host (host-target routing), so its commands name the host.
	manyHosts bool
	// noAnswer: the run stopped at the end of input.
	noAnswer bool
	// connID is the connection apply made or found.
	connID string
	// held are the secrets typed for this entry's reference with tg
	// connect --all; handed to batch only when the entry verifies.
	held *batchSecret
}

// ---- the API's shapes (api/openapi.yaml); only what tg connect reads ----

type obStep struct {
	ID        string  `json:"id"`
	State     string  `json:"state"`
	Detail    string  `json:"detail"`
	ErrorCode *string `json:"error_code"`
}

type obVariable struct {
	Name     *string `json:"name"`
	Pattern  *string `json:"pattern"`
	Prompt   string  `json:"prompt"`
	Required bool    `json:"required"`
	Choice   *int    `json:"choice"`
}

type obTargetKind struct {
	Kind             string   `json:"kind"`
	Level            string   `json:"level"`
	ParentKind       *string  `json:"parent_kind"`
	ConnectionHost   bool     `json:"connection_host"`
	Listable         bool     `json:"listable"`
	WhitelistEntries []string `json:"whitelist_entries"`
}

type obPlan struct {
	PackID            string  `json:"pack_id"`
	Mode              string  `json:"mode"`
	Environment       *string `json:"environment"`
	EnvironmentID     *string `json:"environment_id"`
	Available         bool    `json:"available"`
	UnavailableReason *string `json:"unavailable_reason"`
	Setup             *string `json:"setup"`
	HostExample       *string `json:"host_example"`
	Help              *struct {
		Text          string  `json:"text"`
		Link          *string `json:"link"`
		LinkNeedsHost bool    `json:"link_needs_host"`
	} `json:"help"`
	Providers []struct {
		Provider string `json:"provider"`
		Default  bool   `json:"default"`
	} `json:"providers"`
	Variables []obVariable `json:"variables"`
	Choices   []struct {
		Index     int      `json:"index"`
		Label     string   `json:"label"`
		Variables []string `json:"variables"`
	} `json:"choices"`
	Choice              *int            `json:"choice"`
	SuggestedExpiryDays *int            `json:"suggested_expiry_days"`
	HostImport          *hostImportJSON `json:"host_import"`
	ConnectionID        *string         `json:"connection_id"`
	Steps               []obStep        `json:"steps"`
	Reads               []struct {
		Path     string `json:"path"`
		State    string `json:"state"`
		FreeForm bool   `json:"free_form"`
	} `json:"reads"`
	TargetKinds []obTargetKind `json:"target_kinds"`
}

type obResult struct {
	RunID           string   `json:"run_id"`
	Outcome         string   `json:"outcome"`
	Steps           []obStep `json:"steps"`
	CredentialRefID *string  `json:"credential_ref_id"`
	ConnectionID    *string  `json:"connection_id"`
	SecretsNeeded   []string `json:"secrets_needed"`
}

type obRotation struct {
	CredentialRefID     string     `json:"credential_ref_id"`
	Provider            string     `json:"provider"`
	Variables           []string   `json:"variables"`
	RotatedAt           *time.Time `json:"rotated_at"`
	ExpiresAt           *time.Time `json:"expires_at"`
	SuggestedExpiryDays *int       `json:"suggested_expiry_days"`
}

type obRun struct {
	Decision       *string  `json:"decision"`
	DecisionSource *string  `json:"decision_source"`
	ExitCode       *int     `json:"exit_code"`
	GatewayMS      *float64 `json:"gateway_ms"`
	BackendMS      *float64 `json:"backend_ms"`
	Messages       []string `json:"messages"`
}

type obTargets struct {
	obRun
	Outcome   string  `json:"outcome"`
	NeedsKind *string `json:"needs_kind"`
	Choices   []struct {
		Value string `json:"value"`
		Label string `json:"label"`
	} `json:"choices"`
	Truncated bool `json:"truncated"`
	Skipped   int  `json:"skipped"`
}

type obVerify struct {
	obRun
	Outcome   string  `json:"outcome"`
	NeedsKind *string `json:"needs_kind"`
	Target    *string `json:"target"`
	Health    string  `json:"health"`
}

type obStatus struct {
	PackID        string     `json:"pack_id"`
	Environment   *string    `json:"environment"`
	Host          *string    `json:"host"`
	State         string     `json:"state"`
	Provider      *string    `json:"provider"`
	ExpiresAt     *time.Time `json:"expires_at"`
	ExpiryState   string     `json:"expiry_state"`
	SecretAgeDays *int       `json:"secret_age_days"`
}

type obPick struct {
	Kind         string `json:"kind"`
	Pattern      string `json:"pattern"`
	ParentTarget string `json:"parent_target,omitempty"`
}

// ---- requests ----

func (r *connectRun) path(rest string) string { return tpath(r.t, "/onboarding"+rest) }

// input is the body plan and apply share.
func (r *connectRun) input() map[string]any {
	b := map[string]any{"pack_id": r.packID}
	for k, v := range map[string]string{"environment": r.env, "host": r.host, "name": r.name, "provider": r.provider, "file": r.file} {
		if v != "" {
			b[k] = v
		}
	}
	if r.choice != nil {
		b["choice"] = *r.choice
	}
	if len(r.variables) > 0 {
		b["variables"] = r.variables
	}
	if len(r.reads) > 0 {
		b["reads"] = r.reads
	}
	return b
}

func (r *connectRun) plan() (*obPlan, error) {
	var p obPlan
	if err := r.c.API("POST", r.path("/plan"), r.input(), &p); err != nil {
		return nil, err
	}
	return &p, nil
}

func (r *connectRun) apply(picks []obPick) (*obResult, error) {
	b := r.input()
	b["via"] = "cli"
	b["reason"] = r.reasonOr("set up with tg connect")
	if len(picks) > 0 {
		b["targets"] = picks
	}
	if r.hostImportUsed {
		b["host_import_used"] = true
	}
	var res obResult
	if err := r.c.API("POST", r.path("/apply"), b, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (r *connectRun) reasonOr(def string) string {
	if r.reason != "" {
		return r.reason
	}
	return def
}

// envBody is the pack and environment, for rotate, targets and verify, and
// the host, which picks the connection when the environment has several
// of a pack whose host is a target (host-target routing).
func (r *connectRun) envBody() map[string]any {
	b := map[string]any{"pack_id": r.packID}
	if r.env != "" {
		b["environment"] = r.env
	}
	if r.host != "" {
		b["host"] = r.host
	}
	return b
}

// ---- printing ----

// printable replaces control characters, so text from a backend (a
// listing's labels) or the core (a bundle plan's values) cannot move the
// cursor or change the terminal; and the line and paragraph separators and
// the bidirectional-formatting characters (the set policy.BadText refuses in
// a bundle), so a printed value cannot break a line or read in another
// order than it is held.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r < 0x20 || (r >= 0x7f && r <= 0x9f):
		case r == 0x2028 || r == 0x2029:
		case r == 0x061c || r == 0x200e || r == 0x200f || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069):
		default:
			return r
		}
		return '?'
	}, s)
}

func (r *connectRun) printSteps(steps []obStep) {
	tw := tabwriter.NewWriter(r.out, 0, 4, 2, ' ', 0)
	for _, s := range steps {
		detail := s.Detail
		if s.ErrorCode != nil && *s.ErrorCode != "" {
			detail += " (" + *s.ErrorCode + ")"
		}
		fmt.Fprintf(tw, "  %s\t%s\t%s\n", printable(s.ID), printable(s.State), printable(detail))
	}
	tw.Flush()
}

func envText(env *string) string {
	if env == nil || *env == "" {
		return "-"
	}
	return *env
}

func (r *connectRun) printPlan(p *obPlan, full bool) {
	fmt.Fprintf(r.out, "%s in environment %s (%s mode)\n", printable(p.PackID), printable(envText(p.Environment)), printable(p.Mode))
	if !p.Available {
		fmt.Fprintf(r.out, "not available here: %s\n", printable(deref(p.UnavailableReason)))
		if p.Setup != nil {
			fmt.Fprintf(r.out, "to make it available: %s\n", printable(*p.Setup))
		}
		return
	}
	if p.Help != nil {
		fmt.Fprintf(r.out, "credential: %s\n", printable(p.Help.Text))
		switch {
		case p.Help.Link != nil:
			fmt.Fprintf(r.out, "  create it at %s\n", printable(*p.Help.Link))
		case p.Help.LinkNeedsHost:
			fmt.Fprintln(r.out, "  (give --host to see the link where it is created)")
		}
	}
	if full {
		for _, ch := range p.Choices {
			fmt.Fprintf(r.out, "choice %d: %s (%s)\n", ch.Index+1, printable(ch.Label), printable(strings.Join(ch.Variables, ", ")))
		}
		for _, v := range p.Variables {
			name := deref(v.Name)
			if name == "" {
				name = deref(v.Pattern)
			}
			opt := ""
			if !v.Required && v.Name != nil {
				opt = " (optional)"
			}
			fmt.Fprintf(r.out, "secret %s%s: %s\n", printable(name), opt, printable(v.Prompt))
		}
		if h := p.HostImport; h != nil {
			if f, err := allowedHostImport(p.PackID, h); err != nil {
				fmt.Fprintf(r.out, "  host import refused: %s\n", printable(err.Error()))
			} else {
				fmt.Fprintf(r.out, "  %s can be read from your own login on this machine: %s (asked, never run without your yes)\n", f.variable, f.displayArgs("<"+f.kind()+">"))
			}
		}
	}
	fmt.Fprintln(r.out, "steps:")
	r.printSteps(p.Steps)
	if full {
		if len(p.Reads) > 0 {
			fmt.Fprintln(r.out, "reads:")
			tw := tabwriter.NewWriter(r.out, 0, 4, 2, ' ', 0)
			for _, rd := range p.Reads {
				extra := ""
				if rd.FreeForm {
					extra = "free-form"
				}
				fmt.Fprintf(tw, "  %s\t%s\t%s\n", printable(rd.Path), printable(rd.State), extra)
			}
			tw.Flush()
		}
		for _, k := range p.TargetKinds {
			how := "typed"
			switch {
			case k.ConnectionHost:
				how = "the connection's host"
			case k.Listable:
				how = "listed, or typed"
			}
			entries := "none"
			if len(k.WhitelistEntries) > 0 {
				entries = strings.Join(k.WhitelistEntries, ", ")
			}
			fmt.Fprintf(r.out, "target %s (%s): picks %s; whitelisted: %s\n", printable(k.Kind), printable(k.Level), how, printable(entries))
		}
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// ---- --plan ----

func (r *connectRun) planOnly() int {
	if r.json {
		var raw json.RawMessage
		if err := r.c.API("POST", r.path("/plan"), r.input(), &raw); err != nil {
			return r.x.fail(err)
		}
		return r.x.printJSON(raw)
	}
	p, err := r.plan()
	if err != nil {
		return r.x.fail(err)
	}
	r.printPlan(p, true)
	if !p.Available {
		return exitFailed
	}
	return exitOK
}

// ---- --status ----

func (r *connectRun) status() int {
	q := url.Values{}
	if r.packID != "" {
		q.Set("pack_id", r.packID)
	}
	if r.env != "" {
		q.Set("environment", r.env)
	}
	p := r.path("")
	if len(q) > 0 {
		p += "?" + q.Encode()
	}
	if r.json {
		var raw json.RawMessage
		if err := r.c.API("GET", p, nil, &raw); err != nil {
			return r.x.fail(err)
		}
		return r.x.printJSON(raw)
	}
	var list struct {
		Items []obStatus `json:"items"`
	}
	if err := r.c.API("GET", p, nil, &list); err != nil {
		return r.x.fail(err)
	}
	// A pack whose host is a target may have several connections in one
	// environment (host-target routing): then each line names its host,
	// and its next step the --host that picks it.
	several := map[string]int{}
	for _, st := range list.Items {
		several[st.PackID+" "+envText(st.Environment)]++
	}
	hosts := false
	for _, n := range several {
		hosts = hosts || n > 1
	}
	var rows [][]string
	for _, st := range list.Items {
		if several[st.PackID+" "+envText(st.Environment)] < 2 {
			st.Host = nil
		}
		row := []string{st.PackID, envText(st.Environment)}
		if hosts {
			row = append(row, envText(st.Host))
		}
		rows = append(rows, append(row, st.State, secretText(&st), nextText(&st)))
	}
	if hosts {
		table(r.out, "PACK\tENVIRONMENT\tHOST\tSTATE\tSECRET\tNEXT", rows)
		return exitOK
	}
	table(r.out, "PACK\tENVIRONMENT\tSTATE\tSECRET\tNEXT", rows)
	return exitOK
}

// secretText is the secret's expiry when the person gave one, else its
// age.
func secretText(st *obStatus) string {
	switch {
	case st.Provider != nil && *st.Provider == "host":
		return "your own login"
	case st.Provider != nil && *st.Provider == "env_file":
		return "in an env file"
	case st.ExpiresAt != nil:
		s := "expires " + st.ExpiresAt.UTC().Format(time.DateOnly)
		if st.ExpiryState == "expiring" || st.ExpiryState == "expired" {
			s += " (" + st.ExpiryState + ")"
		}
		return s
	case st.SecretAgeDays != nil && *st.SecretAgeDays == 0:
		return "set today"
	case st.SecretAgeDays != nil && *st.SecretAgeDays == 1:
		return "set 1 day ago"
	case st.SecretAgeDays != nil:
		return fmt.Sprintf("set %d days ago", *st.SecretAgeDays)
	case st.Provider != nil:
		return "not set"
	}
	return "-"
}

// nextText is the command that takes a pack and environment on.
func nextText(st *obStatus) string {
	cmd := "tg connect " + st.PackID
	if st.Environment != nil && *st.Environment != "" {
		cmd += " --env " + *st.Environment
	}
	if st.Host != nil && *st.Host != "" {
		// One of several connections in the environment.
		cmd += " --host " + *st.Host
	}
	stored := st.Provider != nil && (*st.Provider == "os_store" || *st.Provider == "volume_store")
	if stored && (st.ExpiryState == "expiring" || st.ExpiryState == "expired") {
		return cmd + " --rotate"
	}
	switch st.State {
	case "connected":
		return "-"
	case "needs_review":
		return "a platform administrator runs " + cmd
	case "verify_failed":
		if stored {
			return cmd + " --rotate (a new secret), or " + cmd + " (verify again)"
		}
		return cmd + " (after checking the login and the host)"
	}
	return cmd
}

// ---- the questions ----

// ask asks until the answer passes check, three times at most.
func (r *connectRun) ask(question string, check func(string) error) (string, error) {
	for i := 0; ; i++ {
		a, err := r.deps.prompt.line(question)
		if err != nil {
			return "", err
		}
		if err = check(a); err == nil {
			return a, nil
		}
		w := r.asked
		if w == nil {
			w = r.errOut
		}
		fmt.Fprintf(w, "  %v\n", err)
		if i == 2 {
			return "", errors.New("no usable answer")
		}
	}
}

// confirm asks a yes-or-no question whose answer is no unless the person
// types y or yes.
func (r *connectRun) confirm(question string) (bool, error) {
	a, err := r.deps.prompt.line(question + " [y/N]: ")
	if err != nil {
		return false, err
	}
	a = strings.ToLower(a)
	return a == "y" || a == "yes", nil
}

// pickNumber asks for one of n numbered options, 1 to n; def (1-based) is
// taken on Enter when above 0.
func (r *connectRun) pickNumber(question string, n, def int) (int, error) {
	a, err := r.ask(question, func(a string) error {
		if a == "" && def > 0 {
			return nil
		}
		if k, err := strconv.Atoi(a); err != nil || k < 1 || k > n {
			return fmt.Errorf("give a number from 1 to %d", n)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	if a == "" {
		return def, nil
	}
	k, _ := strconv.Atoi(a)
	return k, nil
}

// askHost asks for the connection's upstream host. With several
// connections of the pack in the environment (host-target routing), the
// plan's connection step has named their hosts: the host of one picks it,
// another makes a new connection beside them.
func (r *connectRun) askHost(p *obPlan) error {
	// The pack's own example host (onboarding.host_example), as the
	// admin UI's placeholder shows it.
	q := "the connection's upstream host (a host name, no https:// and no path): "
	if ex := deref(p.HostExample); ex != "" {
		q = "the connection's upstream host (for example " + printable(ex) + "): "
	}
	h, err := r.ask(q, func(a string) error {
		if a == "" || strings.ContainsAny(a, " \t") {
			return errors.New("give the host, with no spaces")
		}
		return nil
	})
	if err != nil {
		return err
	}
	r.host = h
	return nil
}

// gatherInputs asks for what a new connection and reference need and was
// not given: the host, the credential set, where the secret is kept, and
// the names of a per-instance set.
func (r *connectRun) gatherInputs(p *obPlan) error {
	if p.ConnectionID != nil {
		return nil
	}
	if r.host == "" {
		if err := r.askHost(p); err != nil {
			return err
		}
	}
	// connect.yaml may answer the login, the instance NAMEs and the
	// optional variables; checked against the plan first.
	if err := r.checkAnswers(p); err != nil {
		return err
	}
	ans := r.cfg.answers(r.packID, planEnvID(p), r.envName(p))
	if len(p.Choices) > 1 && p.Choice == nil && ans.choice != nil {
		ch := p.Choices[*ans.choice-1]
		fmt.Fprintf(r.out, "login: %d. %s (%s), as connect.yaml says\n", *ans.choice, printable(ch.Label), printable(strings.Join(ch.Variables, ", ")))
		idx := ch.Index
		r.choice = &idx
	} else if len(p.Choices) > 1 && p.Choice == nil {
		fmt.Fprintln(r.errOut, "which login:")
		for i, ch := range p.Choices {
			fmt.Fprintf(r.errOut, "  %d. %s (%s)\n", i+1, printable(ch.Label), strings.Join(ch.Variables, ", "))
		}
		k, err := r.pickNumber("number: ", len(p.Choices), 0)
		if err != nil {
			return err
		}
		idx := p.Choices[k-1].Index
		r.choice = &idx
	}
	// D126: a pack whose credential variables are all optional (consul's
	// token): each is offered, Enter skips it. With none given, no
	// reference is made (no provider is asked) and the backend gets none.
	if opt := optionalOnly(p); len(opt) > 0 {
		if len(p.Providers) == 0 {
			fmt.Fprintf(r.errOut, "no secret: this core has nowhere to keep %s, so the connection goes without it\n", printable(strings.Join(opt, ", ")))
			return nil
		}
		for _, name := range opt {
			switch {
			case ans.skip[name]:
				fmt.Fprintf(r.out, "%s (optional): gone without, as connect.yaml says (%s)\n", printable(name), skipValue)
				continue
			case ans.mapped[name]:
				// Mapped to an env file: given, read from there (on the
				// person's yes, as any mapped secret).
				fmt.Fprintf(r.out, "%s (optional): given, from the env file connect.yaml maps\n", printable(name))
				r.variables = append(r.variables, name)
				continue
			}
			q := fmt.Sprintf("%s (%s, optional): y to give it, Enter to skip", printable(promptFor(p, name)), printable(name))
			ok, err := r.confirm(q)
			if err != nil {
				return err
			}
			if ok {
				r.variables = append(r.variables, name)
			}
		}
		if len(r.variables) == 0 {
			fmt.Fprintf(r.errOut, "no secret: the connection goes without %s\n", printable(strings.Join(opt, ", ")))
			return nil
		}
	}
	if len(p.Providers) > 1 {
		def := 1
		fmt.Fprintln(r.errOut, "where the core keeps the secret:")
		for i, pr := range p.Providers {
			mark := ""
			if pr.Default {
				def, mark = i+1, " (default)"
			}
			fmt.Fprintf(r.errOut, "  %d. %s%s\n", i+1, printable(pr.Provider), mark)
		}
		k, err := r.pickNumber("number, or Enter for the default: ", len(p.Providers), def)
		if err != nil {
			return err
		}
		r.provider = p.Providers[k-1].Provider
	} else if len(p.Providers) == 1 {
		r.provider = p.Providers[0].Provider
	}
	if r.provider == "env_file" {
		f, err := r.ask("the env file's absolute path, in a folder the core's config.yaml lists (credentials.env_file_dirs): ", func(a string) error {
			if a == "" {
				return errors.New("give the path")
			}
			return nil
		})
		if err != nil {
			return err
		}
		r.file = f
	}
	// A set named per instance (DEMO_<NAME>_USERNAME and
	// DEMO_<NAME>_PASSWORD): the names of the instances.
	var patterns []string
	chosen := r.choice
	if chosen == nil {
		chosen = p.Choice
	}
	if chosen == nil && len(p.Choices) == 1 {
		zero := 0
		chosen = &zero
	}
	if chosen != nil {
		for _, ch := range p.Choices {
			if ch.Index != *chosen {
				continue
			}
			for _, v := range ch.Variables {
				if strings.Contains(v, "<NAME>") {
					patterns = append(patterns, v)
				}
			}
		}
	}
	if len(patterns) == 0 && ans.names != nil && chosen != nil {
		return fmt.Errorf("%s: packs.%s: names, but the login chosen is not named per instance (no <NAME> in its variables)", r.cfg.source, r.packID)
	}
	if len(patterns) > 0 && r.provider != "" && ans.names != nil {
		fmt.Fprintf(r.out, "instances: %s, as connect.yaml says\n", strings.Join(ans.names, ", "))
		for _, n := range ans.names {
			for _, pat := range patterns {
				r.variables = append(r.variables, strings.Replace(pat, "<NAME>", n, 1))
			}
		}
	} else if len(patterns) > 0 && r.provider != "" {
		a, err := r.ask(fmt.Sprintf("the NAME of each instance in %s, separated by commas (capitals, digits and _): ", strings.Join(patterns, " and ")), func(a string) error {
			for _, n := range splitList(a) {
				if !secretVarRe.MatchString(n) {
					return fmt.Errorf("%q is not a name of capitals, digits and _", printable(n))
				}
			}
			if len(splitList(a)) == 0 {
				return errors.New("give at least one name")
			}
			return nil
		})
		if err != nil {
			return err
		}
		for _, n := range splitList(a) {
			for _, pat := range patterns {
				r.variables = append(r.variables, strings.Replace(pat, "<NAME>", n, 1))
			}
		}
	}
	return nil
}

// optionalOnly lists a plan's optional variables by name when the pack
// requires none and has no credential sets (D126): every credential
// variable is one the person may give or not. Otherwise nil: a pack that
// requires a secret is asked for it as before, and its optional companions
// (twg's TWG_USER in docker mode) are not asked.
func optionalOnly(p *obPlan) []string {
	if len(p.Choices) > 0 {
		return nil
	}
	var out []string
	for _, v := range p.Variables {
		switch {
		case v.Required || v.Pattern != nil:
			return nil
		case v.Name != nil:
			out = append(out, *v.Name)
		}
	}
	return out
}

func splitList(s string) []string {
	var out []string
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
		out = append(out, f)
	}
	return out
}

// askExpiry asks when the new secret expires (D72): optional, prefilled
// from the pack link's expiryDays. nil leaves the reference's expiry as it
// is; "" clears it. When a secret is replaced (rotate), the reference's
// current expiry is shown and Enter without a suggestion clears it, so an
// old (perhaps past) date never stays on the new secret.
func (r *connectRun) askExpiry(suggested *int, rotating bool, current *time.Time) (*string, error) {
	today := r.deps.now().UTC()
	def := ""
	q := "the secret expires on (YYYY-MM-DD, optional; Enter for none): "
	if rotating {
		if current != nil {
			fmt.Fprintf(r.errOut, "the secret being replaced expires on %s; the new one gets its own date, or none\n", current.UTC().Format(time.DateOnly))
		}
		q = "the new secret expires on (YYYY-MM-DD, optional; Enter for none): "
	}
	if suggested != nil && *suggested > 0 {
		def = today.AddDate(0, 0, *suggested).Format(time.DateOnly)
		q = fmt.Sprintf("the secret expires on (YYYY-MM-DD, optional; Enter for %s, none for no expiry): ", def)
	}
	a, err := r.ask(q, func(a string) error {
		if a == "" || strings.EqualFold(a, "none") {
			return nil
		}
		d, err := time.Parse(time.DateOnly, a)
		if err != nil {
			return errors.New("give a date as YYYY-MM-DD, or none")
		}
		if !d.After(today) {
			return errors.New("give a day after today")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	switch {
	case strings.EqualFold(a, "none"):
		s := ""
		return &s, nil
	case a == "" && def == "" && rotating:
		s := ""
		return &s, nil
	case a == "" && def == "":
		return nil, nil
	case a == "":
		return &def, nil
	}
	return &a, nil
}

// promptFor is the plan's prompt for a variable, by its name or by the
// pattern it is an instance of.
func promptFor(p *obPlan, variable string) string {
	for _, v := range p.Variables {
		if v.Name != nil && *v.Name == variable {
			return v.Prompt
		}
	}
	for _, v := range p.Variables {
		if v.Pattern == nil {
			continue
		}
		pre, suf, _ := strings.Cut(*v.Pattern, "<NAME>")
		if len(variable) > len(pre)+len(suf) && strings.HasPrefix(variable, pre) && strings.HasSuffix(variable, suf) {
			return v.Prompt + " for " + strings.TrimSuffix(strings.TrimPrefix(variable, pre), suf)
		}
	}
	return "the secret"
}

// setSecrets sets each variable's secret through the secret route, from
// the env-file mapping, the host import or a hidden prompt, with one
// expiry for the reference. Every value is read before the first is sent.
// A value is never printed, logged or kept: it is held only until the
// reference's requests are sent, except that tg connect --all holds the
// typed ones for the rest of its run once the entry verifies (r.held).
func (r *connectRun) setSecrets(p *obPlan, refID string, vars []string, suggested *int, rotating bool, current *time.Time) error {
	if len(vars) == 0 {
		return nil
	}
	sv, err := r.readSecrets(p, vars, suggested, rotating, current, nil)
	if err != nil {
		return err
	}
	return r.putSecrets(refID, vars, sv)
}

// secretValues are the values read for a reference's variables, before any
// is sent: values by variable, the typed ones among them, the expiry, and
// whether the host import or an earlier entry's (reused) supplied them.
type secretValues struct {
	values, typed map[string]string
	expiry        *string
	hostImported  bool
	reused        bool
	rotating      bool
}

// putSecrets sends the values read for vars to the reference's secret
// route, in order, then records what tg connect --all may hold.
func (r *connectRun) putSecrets(refID string, vars []string, sv *secretValues) error {
	fmt.Fprintf(r.out, "secrets for reference %s: %s\n", printable(refID), printable(strings.Join(vars, ", ")))
	for _, v := range vars {
		value, ok := sv.values[v]
		if !ok {
			return fmt.Errorf("no secret was read for %s", v)
		}
		body := map[string]any{"value": value, "reason": r.reasonOr("set up with tg connect")}
		if sv.expiry != nil {
			body["expires_at"] = *sv.expiry
		}
		var cred credentialJSON
		if err := r.c.API("PUT", tpath(r.t, "/credentials/"+url.PathEscape(refID)+"/secrets/"+url.PathEscape(v)), body, &cred); err != nil {
			return fmt.Errorf("the secret for %s was not set: %w", v, err)
		}
		fmt.Fprintf(r.out, "  %s: set\n", printable(v))
	}
	if sv.reused {
		return nil
	}
	if sv.hostImported {
		r.hostImportUsed = true
	}
	if r.batch != nil && !sv.rotating && len(sv.typed) == len(vars) {
		r.held = &batchSecret{vars: sortedCopy(vars), values: sv.typed, expiry: sv.expiry}
	}
	return nil
}

// readSecrets reads each variable's value, from an earlier entry of tg
// connect --all (on the person's yes), the env-file mapping, the host import
// or a hidden prompt, with one expiry for the reference, and sends nothing.
// A variable in optional (D126) may be skipped: Enter at its hidden prompt
// leaves it out of the values. Any other variable left empty (or only white
// space, D134) stops the run.
func (r *connectRun) readSecrets(p *obPlan, vars []string, suggested *int, rotating bool, current *time.Time, optional map[string]bool) (*secretValues, error) {
	sv := &secretValues{values: map[string]string{}, typed: map[string]string{}, rotating: rotating}
	// tg connect --all: the same secrets as an earlier entry of this run,
	// for the same pack and host, on the person's yes (D119).
	if prev := r.batch.reusable(r, p, vars, rotating); prev != nil {
		ok, err := r.confirmYes(fmt.Sprintf("Use the same %s as %s?", printable(strings.Join(vars, ", ")), printable(prev.conn)))
		if err != nil {
			return nil, err
		}
		if ok {
			sv.expiry, sv.reused = prev.expiry, true
			for _, v := range vars {
				sv.values[v] = prev.values[v]
			}
			return sv, nil
		}
	}
	var err error
	if sv.expiry, err = r.askExpiry(suggested, rotating, current); err != nil {
		return nil, err
	}
	// Every value of the reference is read before the first is sent, so a
	// run that stops at a question (the end of input, Ctrl-C) leaves the
	// reference as it was, never half set.
	values := sv.values
	// typed are the values typed at the hidden prompt: with tg connect
	// --all, they are held for the later entries once this entry verifies
	// (r.held, connectEntry).
	typed := sv.typed

	// The env-file mapping: one confirmation per file, naming it and the
	// variables, never a value.
	byFile := map[string][]envSource{}
	var files []string
	envID := ""
	if p != nil && p.EnvironmentID != nil {
		envID = *p.EnvironmentID
	}
	for _, s := range r.cfg.sourcesFor(r.packID, envID, r.envName(p), vars) {
		if _, ok := byFile[s.Path]; !ok {
			files = append(files, s.Path)
		}
		byFile[s.Path] = append(byFile[s.Path], s)
	}
	sort.Strings(files)
	for _, f := range files {
		srcs := byFile[f]
		var names []string
		for _, s := range srcs {
			names = append(names, s.Variable+" from "+s.Key)
		}
		ok, err := r.confirm(fmt.Sprintf("read %s in env file %s (%s), as connect.yaml maps them, and send them to the core", strings.Join(names, ", "), srcs[0].FileName, f))
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		vals, err := readEnvSecrets(f, srcs)
		if err != nil {
			return nil, err
		}
		for _, s := range srcs {
			values[s.Variable] = vals[s.Variable]
		}
	}

	for _, v := range vars {
		if _, ok := values[v]; ok {
			continue
		}
		if h := p.HostImport; h != nil && h.ClientOnly && h.Variable == v {
			value, err := r.hostImport(p, h)
			if err != nil {
				return nil, err
			}
			if value != "" {
				values[v] = value
				sv.hostImported = true
				continue
			}
		}
		q := fmt.Sprintf("%s (%s, not shown): ", printable(promptFor(p, v)), printable(v))
		if optional[v] {
			q = fmt.Sprintf("%s (%s, not shown; Enter to go without it): ", printable(promptFor(p, v)), printable(v))
		}
		value, err := r.deps.prompt.secret(q)
		if err != nil {
			return nil, err
		}
		// D134: only white space is no secret, as an empty answer is.
		if strings.TrimSpace(value) == "" {
			if optional[v] {
				fmt.Fprintf(r.errOut, "no secret typed for %s: the connection goes without it\n", printable(v))
				continue
			}
			return nil, fmt.Errorf("no secret was typed for %s", v)
		}
		values[v] = value
		typed[v] = value
	}
	return sv, nil
}

// hostImport offers the host import for its variable. The plan's
// host_import must be one the client knows (allowedHostImport), checked
// before anything is asked; the person names the <kind> (their own org's
// username); the program is resolved once, and the person confirms the
// resolved program and each argument, each time, default no; exactly that
// runs. It returns "" when the person declines, or when the host import is
// refused or fails (the secret is then typed instead). Where the kind's
// whitelist entries hold a suffix pattern (D150), the <kind> must be one of
// the entries or match a suffix one, and it is kept as the person's own
// target for the verify read.
func (r *connectRun) hostImport(p *obPlan, h *hostImportJSON) (string, error) {
	f, err := allowedHostImport(p.PackID, h)
	if err != nil {
		fmt.Fprintf(r.errOut, "tg: the host import is refused: %s\n", printable(err.Error()))
		return "", nil
	}
	kind := f.kind()
	tk := planKind(p, kind)
	fmt.Fprintf(r.errOut, "%s can be read from your own login on this machine with %s.\n", f.variable, f.displayArgs("<"+kind+">"))
	q := fmt.Sprintf("the %s to read it from (Enter to type the secret instead): ", kind)
	if tk != nil {
		if suf := suffixEntries(*tk); len(suf) > 0 {
			q = fmt.Sprintf("the %s to read it from, your own, matching %s (Enter to type the secret instead): ", kind, printable(strings.Join(suf, " or ")))
		}
	}
	value, err := r.ask(q, func(a string) error {
		if a == "" {
			return nil
		}
		return ownTargetCheck(kind, tk, a)
	})
	if err != nil || value == "" {
		return "", err
	}
	cmd, err := f.prepare(value)
	if err != nil {
		fmt.Fprintf(r.errOut, "tg: the host import cannot run: %s\n", printable(err.Error()))
		return "", nil
	}
	ok, err := r.confirm(fmt.Sprintf("run %s on this machine? It is %s; its answer holds your login's secret, which goes to the core as %s and is never shown",
		f.displayArgs(value), cmd.describe(), f.variable))
	if err != nil || !ok {
		return "", err
	}
	res, err := cmd.run(r.deps.hostImportTimeout)
	if err != nil {
		fmt.Fprintf(r.errOut, "tg: the host import failed: %s\n", printable(err.Error()))
		return "", nil
	}
	if r.answers == nil {
		r.answers = map[string]string{}
	}
	for k, v := range res.answers {
		r.answers[k] = v
	}
	// The login the secret came from is the person's own target, whatever
	// the whitelist holds now: picks later in this run may add a suffix
	// entry it must then match (checkOwn), and verify runs on it.
	if r.own == nil {
		r.own = map[string]string{}
	}
	r.own[kind] = value
	return res.secret, nil
}

// planKind is the plan's target kind named kind, or nil.
func planKind(p *obPlan, kind string) *obTargetKind {
	if p == nil {
		return nil
	}
	for i := range p.TargetKinds {
		if p.TargetKinds[i].Kind == kind && p.TargetKinds[i].Level != "secondary" {
			return &p.TargetKinds[i]
		}
	}
	return nil
}

// suffixEntries are the suffix patterns (D150, "*@<domain>") among a
// kind's whitelist entries in the plan's environment.
func suffixEntries(k obTargetKind) []string {
	var out []string
	for _, e := range k.WhitelistEntries {
		if policy.IsSuffixPattern(k.Kind, e) {
			out = append(out, e)
		}
	}
	return out
}

// ownFormat is the grammar's format of the value that names a kind which
// takes suffix patterns: sf's --target-org is an sf-username (one "@", a
// dotted domain; packs/sf/grammar, checked by TestOwnTargetCheck). The
// client loads no pack (D72), so it is compiled in, as the host import is.
var ownFormat = map[string]string{policy.SuffixKind: "sf-username"}

// ownTargetCheck checks the person's own target of a kind (for sf, the
// username of their own login): a valid value (checkTargetValue) and, where
// the kind's whitelist entries hold a suffix pattern (D150), a value the
// grammar would take (ownFormat: a second "@" is refused) that the entries
// allow: an exact entry, or the domain of a suffix entry. With no suffix
// entry (or no such kind in the plan) any valid value passes, as before
// suffix patterns.
func ownTargetCheck(kind string, k *obTargetKind, v string) error {
	if err := checkTargetValue(v); err != nil {
		return err
	}
	if k == nil {
		return nil
	}
	suf := suffixEntries(*k)
	if len(suf) == 0 {
		return nil
	}
	if f := ownFormat[kind]; f != "" && !grammar.CheckFormat(f, v) {
		return fmt.Errorf("%s is not shaped like a username (one @, then a domain): give your own %s in this environment", printable(v), kind)
	}
	for _, e := range k.WhitelistEntries {
		if policy.MatchTarget(kind, e, v) {
			return nil
		}
	}
	return fmt.Errorf("%s is not allowed by the whitelist, which takes %s: give your own %s in this environment", printable(v), printable(strings.Join(suf, " or ")), kind)
}

// checkOwn refuses, after the picks, a host import's login (r.own) that a
// suffix entry of its kind now in the whitelist (D150) does not allow: the
// secret came from that login, so verify could only run on another one. It
// says why, and "" when there is nothing to refuse.
func (r *connectRun) checkOwn() (string, error) {
	if len(r.own) == 0 {
		return "", nil
	}
	p, err := r.plan()
	if err != nil {
		return "", err
	}
	for kind, v := range r.own {
		if err := ownTargetCheck(kind, planKind(p, kind), v); err != nil {
			return fmt.Sprintf("the %s the secret was read from does not fit the whitelist: %s. Run tg connect %s --rotate with a login it allows, or change the whitelist",
				kind, err.Error(), r.packID), nil
		}
	}
	return "", nil
}

// ownTarget is the person's own target of kind for the verify read, when
// the kind's whitelist entries in the environment hold a suffix pattern
// (D150): the one they gave the host import in this run (refused, not
// asked again, when the entries do not allow it), else asked for and
// checked against the entries (ownTargetCheck). "" when the kind has no
// suffix entry, or the person gives none (Enter): verify then says what it
// needs.
func (r *connectRun) ownTarget(kind string) (string, error) {
	p, err := r.plan()
	if err != nil {
		return "", err
	}
	k := planKind(p, kind)
	if k == nil {
		return "", nil
	}
	suf := suffixEntries(*k)
	if len(suf) == 0 {
		return "", nil
	}
	if v := r.own[kind]; v != "" {
		if err := ownTargetCheck(kind, k, v); err != nil {
			return "", fmt.Errorf("the %s the secret was read from does not fit the whitelist: %v", kind, err)
		}
		fmt.Fprintf(r.out, "  verify on your own %s %s, as given for the host import\n", kind, printable(v))
		return v, nil
	}
	where := ""
	if env := r.envName(p); env != "" {
		where = " in " + env
	}
	return r.ask(fmt.Sprintf("verify on which %s? your own%s, matching %s (Enter to skip the check): ", kind, printable(where), printable(strings.Join(suf, " or "))), func(a string) error {
		if a == "" {
			return nil
		}
		return ownTargetCheck(kind, k, a)
	})
}

// envName is the environment's name, as the plan resolved it.
func (r *connectRun) envName(p *obPlan) string {
	if p != nil && p.Environment != nil {
		return *p.Environment
	}
	return r.env
}

// pickTargets offers each target kind's choices, numbered, none
// preselected (D71): the pack's listing, and the host import's answer.
// The person picks numbers or types patterns; the API checks them (no
// bare * for a primary kind).
func (r *connectRun) pickTargets(p *obPlan) ([]obPick, error) {
	var picks []obPick
	exact := map[string][]string{} // kind -> exact values picked or whitelisted
	for _, k := range p.TargetKinds {
		for _, e := range k.WhitelistEntries {
			if !strings.Contains(e, "*") {
				exact[k.Kind] = append(exact[k.Kind], e)
			}
		}
	}
	for _, secondary := range []bool{false, true} {
		for _, k := range p.TargetKinds {
			if k.ConnectionHost || (k.Level == "secondary") != secondary {
				continue
			}
			parents := []string{""}
			if secondary {
				parents = exact[deref(k.ParentKind)]
				if len(parents) == 0 {
					fmt.Fprintf(r.out, "target %s: none can be picked before a %s is whitelisted; pick one, then run tg connect again\n", printable(k.Kind), printable(deref(k.ParentKind)))
					continue
				}
			}
			for _, parent := range parents {
				got, err := r.pickKind(p, k, parent)
				if err != nil {
					return nil, err
				}
				for _, g := range got {
					picks = append(picks, obPick{Kind: k.Kind, Pattern: g, ParentTarget: parent})
					if !strings.Contains(g, "*") && !secondary {
						exact[k.Kind] = append(exact[k.Kind], g)
					}
				}
			}
		}
	}
	return picks, nil
}

func (r *connectRun) pickKind(p *obPlan, k obTargetKind, parent string) ([]string, error) {
	what := printable(k.Kind)
	if parent != "" {
		what += " in " + printable(parent)
	}
	// where the kind already has entries (a team import, an
	// earlier run), they are named and the only question is whether to add
	// more, default no; the choices are listed only on yes.
	if have := entriesFor(k, parent); len(have) > 0 {
		fmt.Fprintf(r.out, "target %s: already whitelisted: %s\n", what, printable(strings.Join(have, ", ")))
		more, err := r.confirm(fmt.Sprintf("add more %s to the whitelist?", what))
		if err != nil || !more {
			return nil, err
		}
	}
	type option struct{ value, label string }
	var options []option
	if k.Listable {
		b := r.envBody()
		b["kind"] = k.Kind
		if parent != "" {
			b["target"] = parent
		}
		var tl obTargets
		if err := r.c.API("POST", r.path("/targets"), b, &tl); err != nil {
			fmt.Fprintf(r.out, "target %s: the choices could not be listed: %v\n", what, printable(err.Error()))
		} else {
			switch tl.Outcome {
			case "listed":
				for _, c := range tl.Choices {
					options = append(options, option{c.Value, c.Label})
				}
				if tl.Truncated {
					fmt.Fprintf(r.out, "target %s: only the first %d choices are shown; type a pattern for others\n", what, len(tl.Choices))
				}
			case "needs_targets":
				fmt.Fprintf(r.out, "target %s: listing them needs a %s first\n", what, printable(deref(tl.NeedsKind)))
			default:
				fmt.Fprintf(r.out, "target %s: the choices could not be listed (%s)\n", what, printable(tl.Outcome))
				for _, m := range tl.Messages {
					fmt.Fprintf(r.out, "  %s\n", printable(m))
				}
			}
		}
	}
	if v, ok := r.answers[k.Kind]; ok && parent == "" {
		dup := false
		for _, o := range options {
			dup = dup || o.value == v
		}
		if !dup {
			options = append(options, option{v, "from your own login (the host import)"})
		}
	}
	if len(options) > 0 {
		fmt.Fprintf(r.errOut, "%s choices (none is picked unless you pick it):\n", what)
		for i, o := range options {
			label := ""
			if o.label != "" && o.label != o.value {
				label = "  " + o.label
			}
			fmt.Fprintf(r.errOut, "  %d. %s%s\n", i+1, printable(o.value), printable(label))
		}
	}
	q := fmt.Sprintf("whitelist which %s? numbers such as 1,3, patterns such as group/*, or Enter for none: ", what)
	if len(options) == 0 {
		q = fmt.Sprintf("whitelist which %s? patterns such as group/project or group/*, or Enter for none: ", what)
	}
	if k.Kind == policy.SuffixKind && parent == "" {
		// D150: an org is a username, so a domain's usernames are *@domain.
		q = fmt.Sprintf("whitelist which %s? numbers such as 1,3, patterns such as dev.user@example.test or *@ and a sandbox's domain, or Enter for none: ", what)
		if len(options) == 0 {
			q = fmt.Sprintf("whitelist which %s? patterns such as dev.user@example.test or *@ and a sandbox's domain, or Enter for none: ", what)
		}
	}
	var out []string
	_, err := r.ask(q, func(a string) error {
		out = nil
		for _, tok := range splitList(a) {
			if n, err := strconv.Atoi(tok); err == nil {
				if n < 1 || n > len(options) {
					return fmt.Errorf("%d is not one of the numbers shown", n)
				}
				tok = options[n-1].value
			} else if tok == "*" && parent == "" {
				return fmt.Errorf("a bare * is not allowed for a %s: pick values, or type a pattern such as group/*", k.Kind)
			} else if tok != "*" {
				if err := policy.CheckTargetPattern(k.Kind, tok); err != nil {
					return fmt.Errorf("%q %v", printable(tok), err)
				}
			}
			if !contains(out, tok) {
				out = append(out, tok)
			}
		}
		return nil
	})
	return out, err
}

// entriesFor is a kind's whitelist entries, as the plan names them: for a
// kind inside another, only those in parent (the plan writes them
// "<pattern> in <parent>").
func entriesFor(k obTargetKind, parent string) []string {
	if parent == "" {
		return k.WhitelistEntries
	}
	var out []string
	for _, e := range k.WhitelistEntries {
		if strings.HasSuffix(e, " in "+parent) {
			out = append(out, e)
		}
	}
	return out
}

// ---- the wizard ----

// stop ends a run that met an error: the steps done are kept.
func (r *connectRun) stop(err error) int {
	if errors.Is(err, errNoAnswer) {
		r.noAnswer = true
		fmt.Fprintf(r.errOut, "tg: stopped: %v; what was done is kept, and tg connect %s can be run again\n", err, r.packID)
		return exitFailed
	}
	var ae *client.APIError
	if errors.As(err, &ae) || client.IsUnavailable(err) {
		return r.x.fail(err)
	}
	fmt.Fprintf(r.errOut, "tg: %v\n", err)
	return exitFailed
}

func (r *connectRun) wizard() int {
	p, err := r.plan()
	if err != nil {
		return r.x.fail(err)
	}
	fmt.Fprintln(r.out, "== plan")
	r.printPlan(p, false)
	if !p.Available {
		return exitFailed
	}
	// connect.yaml's answers must fit the pack before anything is asked.
	if err := r.checkAnswers(p); err != nil {
		return r.stop(err)
	}
	// A pack with environments is set up in one: the plan says so on the
	// rule step, which needs nothing else.
	for _, s := range p.Steps {
		if s.ID == "rule" && s.State == "needs_input" && r.env == "" {
			if r.batch != nil {
				fmt.Fprintf(r.errOut, "tg: add env to the %s entry in the hosts file: %s\n", printable(r.packID), printable(s.Detail))
				return exitUsage
			}
			fmt.Fprintf(r.errOut, "tg: give --env: %s\n", printable(s.Detail))
			return exitUsage
		}
	}
	if p.ConnectionID == nil && r.host == "" {
		// The host first, then the plan again for it: with several
		// connections in the environment (host-target routing) the host
		// may be one of theirs, and the plan then has that connection; and
		// the link where the credential is made may hold the host.
		needLink := p.Help != nil && p.Help.LinkNeedsHost
		if err := r.askHost(p); err != nil {
			return r.stop(err)
		}
		if p, err = r.plan(); err != nil {
			return r.x.fail(err)
		}
		if needLink && p.Help != nil && p.Help.Link != nil {
			fmt.Fprintf(r.out, "credential: create it at %s\n", printable(*p.Help.Link))
		}
	}
	// A second connection of a pack whose host is a target, in an
	// environment where the default name is taken: stop before anything
	// is asked or written.
	for _, s := range p.Steps {
		if s.ID == "connection" && s.State == "needs_input" && strings.HasPrefix(s.Detail, "give name:") {
			if r.batch != nil {
				fmt.Fprintf(r.errOut, "tg: add name to the %s entry in the hosts file: %s\n", printable(r.packID), printable(s.Detail))
				return exitUsage
			}
			fmt.Fprintf(r.errOut, "tg: give --name: %s\n", printable(s.Detail))
			return exitUsage
		}
	}
	if err := r.gatherInputs(p); err != nil {
		return r.stop(err)
	}

	// D126: the optional variables the person chose are read before apply,
	// as the admin UI does, so Enter at one's hidden prompt leaves it out of
	// the reference; with none left, no reference is made at all.
	var pre *secretValues
	if opt := optionalOnly(p); len(opt) > 0 && len(r.variables) > 0 && r.provider != "env_file" {
		fmt.Fprintln(r.out, "== secrets")
		optional := map[string]bool{}
		for _, v := range opt {
			optional[v] = true
		}
		if pre, err = r.readSecrets(p, r.variables, p.SuggestedExpiryDays, false, nil, optional); err != nil {
			return r.stop(err)
		}
		var kept []string
		for _, v := range r.variables {
			if _, ok := pre.values[v]; ok {
				kept = append(kept, v)
			}
		}
		r.variables = kept
		if len(kept) == 0 {
			r.provider, r.file, pre = "", "", nil
		}
	}

	fmt.Fprintln(r.out, "== apply")
	res, err := r.apply(nil)
	if err != nil {
		return r.x.fail(err)
	}
	r.printSteps(res.Steps)
	if res.Outcome == "failed" {
		fmt.Fprintf(r.errOut, "tg: a step failed; fix what it says and run tg connect %s again (the steps done are kept)\n", r.packID)
		return exitFailed
	}
	if res.ConnectionID != nil {
		r.connID = *res.ConnectionID
	}

	if len(res.SecretsNeeded) > 0 && res.CredentialRefID != nil {
		if pre != nil {
			if err := r.putSecrets(*res.CredentialRefID, res.SecretsNeeded, pre); err != nil {
				return r.stop(err)
			}
		} else {
			fmt.Fprintln(r.out, "== secrets")
			if err := r.setSecrets(p, *res.CredentialRefID, res.SecretsNeeded, p.SuggestedExpiryDays, false, nil); err != nil {
				return r.stop(err)
			}
		}
	}

	// The plan again: the environment is resolved and the whitelist is
	// as it is now.
	if p, err = r.plan(); err != nil {
		return r.x.fail(err)
	}
	fmt.Fprintln(r.out, "== targets")
	var picks []obPick
	if r.batch != nil && whitelisted(p) {
		// tg connect --all after a team import: the team's picks stand, and
		// the person adds their own with a single tg connect.
		fmt.Fprintf(r.out, "  whitelist exists: the whitelist already has entries for %s; no picks asked (add more with %s)\n",
			printable(r.entryText(p)), printable(r.command(p)))
	} else if picks, err = r.pickTargets(p); err != nil {
		return r.stop(err)
	}
	if len(picks) > 0 || r.hostImportUsed {
		fmt.Fprintln(r.out, "== apply with the picks")
		if res, err = r.apply(picks); err != nil {
			return r.x.fail(err)
		}
		r.printSteps(res.Steps)
		if res.Outcome == "failed" {
			fmt.Fprintf(r.errOut, "tg: a step failed; fix what it says and run tg connect %s again (the steps done are kept)\n", r.packID)
			return exitFailed
		}
	}
	// D150: a suffix entry picked in this run must allow the login the
	// host import read the secret from.
	why, err := r.checkOwn()
	if err != nil {
		return r.x.fail(err)
	}
	if why != "" {
		fmt.Fprintf(r.errOut, "tg: %s (the steps done are kept)\n", printable(why))
		return exitFailed
	}
	return r.verifyAndStatus()
}

// verifyAndStatus runs the verify read and prints the pack's status line.
// It exits 0 only when the connection works.
func (r *connectRun) verifyAndStatus() int {
	fmt.Fprintln(r.out, "== verify")
	var v obVerify
	code := exitFailed
	err := r.c.API("POST", r.path("/verify"), r.envBody(), &v)
	// D150: with only a suffix pattern for the verify read's kind there is no
	// exact target to run on, so the read runs on the person's own (their
	// username in that domain), checked here against the entries and again
	// by the core as any request is.
	if err == nil && v.Outcome == "needs_targets" && v.NeedsKind != nil {
		own, oerr := r.ownTarget(*v.NeedsKind)
		var ae *client.APIError
		switch {
		case oerr != nil && (errors.As(oerr, &ae) || client.IsUnavailable(oerr)):
			err = oerr
		case oerr != nil:
			return r.stop(oerr)
		case own != "":
			b := r.envBody()
			b["target"] = own
			v = obVerify{}
			err = r.c.API("POST", r.path("/verify"), b, &v)
		}
	}
	if err != nil {
		var ae *client.APIError
		if !errors.As(err, &ae) {
			return r.x.fail(err)
		}
		fmt.Fprintf(r.out, "  not run: %v\n", err)
	} else {
		line := "  " + v.Outcome
		if v.Target != nil {
			line += " on " + printable(*v.Target)
		}
		if v.ExitCode != nil {
			line += fmt.Sprintf(", exit %d", *v.ExitCode)
		}
		if v.GatewayMS != nil {
			line += fmt.Sprintf(", gateway %.0f ms", *v.GatewayMS)
		}
		if v.BackendMS != nil {
			line += fmt.Sprintf(", backend %.0f ms", *v.BackendMS)
		}
		if v.Decision != nil && *v.Decision != "allow" {
			line += ", " + *v.Decision + " by " + deref(v.DecisionSource)
		}
		fmt.Fprintln(r.out, line)
		for _, m := range v.Messages {
			fmt.Fprintf(r.out, "  %s\n", printable(m))
		}
		if v.Outcome == "needs_targets" {
			fmt.Fprintf(r.out, "  verify needs one exact %s in the whitelist: run tg connect %s again and pick one\n", printable(deref(v.NeedsKind)), printable(r.packID))
		}
		if v.Outcome == "healthy" {
			code = exitOK
		}
	}
	fmt.Fprintln(r.out, "== status")
	q := url.Values{"pack_id": {r.packID}}
	if r.env != "" {
		q.Set("environment", r.env)
	}
	var list struct {
		Items []obStatus `json:"items"`
	}
	if err := r.c.API("GET", r.path("?"+q.Encode()), nil, &list); err != nil {
		return r.x.fail(err)
	}
	var rows [][]string
	for _, st := range r.ownStatus(list.Items) {
		rows = append(rows, []string{st.PackID, envText(st.Environment), st.State, secretText(&st), nextText(&st)})
	}
	table(r.out, "PACK\tENVIRONMENT\tSTATE\tSECRET\tNEXT", rows)
	return code
}

// ownStatus is the run's own line of a pack and environment's status: the
// one line, or, with several connections in the environment (host-target
// routing), the line of the run's host, its next step naming it. With one
// line its host is left out, as before.
func (r *connectRun) ownStatus(items []obStatus) []obStatus {
	if len(items) < 2 {
		for i := range items {
			items[i].Host = nil
		}
		return items
	}
	var out []obStatus
	for _, st := range items {
		if st.Host != nil && r.host != "" && strings.EqualFold(*st.Host, r.host) {
			out = append(out, st)
		}
	}
	return out
}

// ---- --rotate ----

func (r *connectRun) rotate() int {
	p, err := r.plan()
	if err != nil {
		return r.x.fail(err)
	}
	b := r.envBody()
	if r.reason == "" {
		r.reason = "secret replaced with tg connect --rotate"
	}
	b["reason"] = r.reason
	var rot obRotation
	if err := r.c.API("POST", r.path("/rotate"), b, &rot); err != nil {
		return r.x.fail(err)
	}
	fmt.Fprintf(r.out, "== rotate\n  reference %s (%s)", printable(rot.CredentialRefID), printable(rot.Provider))
	if rot.RotatedAt != nil {
		fmt.Fprintf(r.out, ", secret set %s", localTime(*rot.RotatedAt))
	}
	if rot.ExpiresAt != nil {
		fmt.Fprintf(r.out, ", expires %s", rot.ExpiresAt.UTC().Format(time.DateOnly))
	}
	fmt.Fprintln(r.out)
	if err := r.setSecrets(p, rot.CredentialRefID, rot.Variables, rot.SuggestedExpiryDays, true, rot.ExpiresAt); err != nil {
		return r.stop(err)
	}
	return r.verifyAndStatus()
}
