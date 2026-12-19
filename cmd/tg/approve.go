package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/SeanSobey/tool-gateway/internal/client"
	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/wire"
	"github.com/SeanSobey/tool-gateway/internal/xfer"
)

// tg approve and tg approvals (decision D153; architecture.md
// section 9, "Approvals"). A write that needs a person's approval does not
// run the first time: the agent gets exit 125 with an approval id. The
// person reads the request here, in their own terminal, and approves it by
// typing the id's last four characters, or rejects it with a reason; the
// agent then runs the same command again.
//
// tg approve refuses unless standard input and standard error are both an
// interactive terminal, and with TG_SCOPE set, so an agent cannot approve
// through a pipe or under a scope (the core refuses a scope token too). In
// modes 1 and 2 the agent runs as the person, so this is a guard-rail, not
// a boundary (threat model C30): the harness's deny rule for tg approve is
// part of it.

const approveUsage = `usage: tg approve <id>
       tg approve <id> --reject --reason R
       tg approvals [--all] [--output text|json]

tg approve shows a request that is waiting for your approval: the tenant,
environment, connection and site, the command, its target and second target,
each content value and file sent (flag, file name, size, SHA-256), the risk,
the rule that asked for approval, the client and the times. Then it pages
through what goes out, 40 lines at a time: the arguments the backend would
receive, one per line and quoted, and the text of each content value and
file (Enter goes on, q stops and approves nothing). Control, bidirectional and other invisible characters are
shown escaped (\xNN, \u and four hex digits). After the last page, type the
last four characters of the id to approve it; anything else leaves it
pending. tg approve --reject --reason R rejects it without paging.

The core checks what it kept against the request's hashes before it shows
it; a request whose kept text changed cannot be approved, only rejected.

tg approve works only in an interactive terminal (standard input and
standard error), never with TG_SCOPE set. An approved request must be run
again, exactly as it was, within 15 minutes, and allows one run; a pending
one expires after 60 minutes.

tg approvals lists the requests waiting (pending) that you may decide; --all
lists every state.
`

// contentPage is how many lines tg approve shows before it asks to go on.
const contentPage = 40

type approvalJSON struct {
	ID     string    `json:"id"`
	Tenant namedJSON `json:"tenant"`
	Person struct {
		ID          string `json:"id"`
		DisplayName string `json:"display_name"`
	} `json:"person"`
	Profile             *namedJSON `json:"profile"`
	State               string     `json:"state"`
	PackID              string     `json:"pack_id"`
	Command             string     `json:"command"`
	CommandPath         string     `json:"command_path"`
	Risk                *string    `json:"risk"`
	Client              *string    `json:"client"`
	RuleID              *string    `json:"rule_id"`
	RequestHash         string     `json:"request_hash"`
	TargetKind          *string    `json:"target_kind"`
	Target              *string    `json:"target"`
	SecondaryTargetKind *string    `json:"secondary_target_kind"`
	SecondaryTarget     *string    `json:"secondary_target"`
	Arguments           []string   `json:"arguments"`
	// RequestArguments are the clear rebuilt arguments of a pending
	// request, checked by the core against the request's hash.
	RequestArguments []string `json:"request_arguments"`
	Content          []struct {
		Flag   string  `json:"flag"`
		Bytes  int     `json:"bytes"`
		SHA256 string  `json:"sha256"`
		File   bool    `json:"file"`
		Name   *string `json:"name"`
		Text   *string `json:"text"`
	} `json:"content"`
	Environment *struct {
		ID    string `json:"id"`
		Label string `json:"label"`
	} `json:"environment"`
	Connection struct {
		ID   string  `json:"id"`
		Name *string `json:"name"`
		Host *string `json:"host"`
	} `json:"connection"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt time.Time  `json:"expires_at"`
	DecidedAt *time.Time `json:"decided_at"`
	DecidedBy *string    `json:"decided_by"`
	Reason    *string    `json:"reason"`
}

func runApprove(args []string, stdout, stderr io.Writer) int {
	return approveMain(args, stdout, stderr, realConnectDeps(stderr))
}

// approveMain is tg approve; deps are the terminal check and the prompter,
// as tg connect's, which a test replaces.
func approveMain(args []string, stdout, stderr io.Writer, deps connectDeps) int {
	if len(args) > 0 && (args[0] == "help" || args[0] == "--help" || args[0] == "-h") {
		fmt.Fprint(stdout, approveUsage)
		return exitOK
	}
	usage := func(msg string) int {
		fmt.Fprintf(stderr, "tg: %s\n%s", msg, approveUsage)
		return exitUsage
	}
	o, err := parseOpts(args, map[string]bool{"reject": false, "reason": true})
	if err != nil {
		return usage(err.Error())
	}
	reject := o.get("reject") == "true"
	switch {
	case len(o.pos) != 1:
		return usage("tg approve takes one approval id")
	case reject && strings.TrimSpace(o.get("reason")) == "":
		return usage("--reject needs --reason")
	case !reject && o.has("reason"):
		return usage("--reason goes with --reject")
	}
	id := strings.TrimSpace(o.pos[0])
	// Never under a scope: a scope is a subagent's, and a subagent never
	// approves (the core refuses a scope token as well).
	if strings.TrimSpace(os.Getenv(wire.EnvScope)) != "" {
		fmt.Fprintf(stderr, "tg: tg approve is not available with %s set: a scope never approves\n", wire.EnvScope)
		return wire.ExitDenied
	}
	if !deps.terminal() {
		fmt.Fprint(stderr, "tg: tg approve needs a person at an interactive terminal: standard input and standard error must both be one,\n"+
			"and here they are not (a pipe, a script, or Git Bash's window). Run it yourself in PowerShell or Windows Terminal.\n")
		return exitUsage
	}
	c, err := client.New()
	if err != nil {
		fmt.Fprintf(stderr, "tg: %v\n", err)
		return wire.ExitUnavailable
	}
	x := &adminCtx{c: c, o: o, stdout: stdout, stderr: stderr, deps: deps}
	var a approvalJSON
	if err := c.API("GET", "/me/approvals/"+url.PathEscape(id), nil, &a); err != nil {
		return x.fail(err)
	}
	showApproval(stderr, &a)
	if a.State != "pending" {
		fmt.Fprintf(stderr, "tg: %s is %s, so there is nothing to decide\n", a.ID, a.State)
		return exitFailed
	}
	if reject {
		var after approvalJSON
		if err := c.API("POST", "/me/approvals/"+url.PathEscape(a.ID)+"/reject", map[string]string{"reason": o.get("reason")}, &after); err != nil {
			return x.fail(err)
		}
		fmt.Fprintf(stdout, "rejected %s\n", after.ID)
		return exitOK
	}
	// What goes out, read in full before the question: the arguments, then
	// each content value's text.
	if !pageReview(stderr, deps.prompt, &a) {
		fmt.Fprintf(stderr, "tg: %s not approved; it stays pending\n", a.ID)
		return exitFailed
	}
	last := a.ID
	if len(last) > 4 {
		last = last[len(last)-4:]
	}
	answer, err := deps.prompt.line(fmt.Sprintf("To approve, type the last four characters of %s; anything else leaves it pending: ", a.ID))
	if err != nil || !strings.EqualFold(strings.TrimSpace(answer), last) {
		fmt.Fprintf(stderr, "tg: %s not approved; it stays pending\n", a.ID)
		return exitFailed
	}
	var after approvalJSON
	if err := c.API("POST", "/me/approvals/"+url.PathEscape(a.ID)+"/approve", map[string]string{}, &after); err != nil {
		return x.fail(err)
	}
	fmt.Fprintf(stdout, "approved %s: the same command may now run once, until %s\n", after.ID, localTime(after.ExpiresAt))
	return exitOK
}

// showApproval writes what a person reads before deciding. Every value is
// shown escaped.
func showApproval(w io.Writer, a *approvalJSON) {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	line := func(name, value string) { fmt.Fprintf(tw, "%s\t%s\n", name, value) }
	opt := func(s *string) string {
		if s == nil || *s == "" {
			return "-"
		}
		return shown(*s)
	}
	line("request:", shown(a.ID)+" ("+shown(a.State)+")")
	line("tenant:", shown(a.Tenant.Name)+" ("+shown(a.Tenant.ID)+")")
	line("person:", shown(a.Person.DisplayName)+" ("+shown(a.Person.ID)+")")
	if a.Profile != nil {
		line("profile:", shown(a.Profile.Name))
	}
	env := "-"
	if a.Environment != nil {
		env = shown(a.Environment.Label)
	}
	line("environment:", env)
	line("connection:", opt(a.Connection.Name)+" on "+opt(a.Connection.Host))
	line("command:", "tg "+shown(a.Command)+" "+shown(a.CommandPath))
	target := "-"
	if a.Target != nil {
		target = opt(a.TargetKind) + " " + shown(*a.Target)
	}
	line("target:", target)
	if a.SecondaryTargetKind != nil {
		second := "names none"
		if a.SecondaryTarget != nil {
			second = shown(*a.SecondaryTarget)
		}
		line("in "+shown(*a.SecondaryTargetKind)+":", second)
	}
	for _, cv := range a.Content {
		what := fmt.Sprintf("%d bytes, %s", cv.Bytes, shown(cv.SHA256))
		if cv.File && cv.Name != nil {
			what = "file " + shown(*cv.Name) + ", " + what
		}
		if cv.Text == nil {
			what += " (text not kept)"
		}
		line("content "+shown(cv.Flag)+":", what)
	}
	line("risk:", opt(a.Risk))
	line("rule:", opt(a.RuleID))
	line("client:", opt(a.Client))
	line("requested:", localTime(a.CreatedAt))
	switch a.State {
	case "pending", "approved":
		line("expires:", localTime(a.ExpiresAt))
	}
	if a.DecidedAt != nil {
		line("decided:", localTime(*a.DecidedAt)+" by "+opt(a.DecidedBy)+", "+opt(a.Reason))
	}
	tw.Flush()
}

// reviewLines are the lines tg approve pages through before it asks: the
// clear arguments, one per line and quoted (a content value, shown in full
// below, named instead), then each content value's text, numbered, with
// every value escaped. ok is false when something the person must read is
// missing, so nothing is approved unread.
func reviewLines(a *approvalJSON) (lines []string, ok bool) {
	if a.RequestArguments == nil {
		return []string{"tg: the request's arguments were not sent, so it cannot be read here"}, false
	}
	lines = append(lines, fmt.Sprintf("---- the arguments the backend receives (%d) ----", len(a.RequestArguments)))
	for i, arg := range a.RequestArguments {
		q := quotedArg(arg, a)
		// D153: a file's placeholder; the file's text follows in full.
		if dir, _, ok := xfer.ParsePlaceholder(arg); ok && i > 0 {
			if dir == xfer.DirOut {
				q += " <a file the backend writes, which tg saves where the command asked>"
			} else {
				q += " <the file given to " + shown(a.RequestArguments[i-1]) + ", shown below>"
			}
		}
		lines = append(lines, fmt.Sprintf("%5d  %s", i+1, q))
	}
	for _, cv := range a.Content {
		if cv.Text == nil {
			return append(lines, fmt.Sprintf("tg: the text of %s is not kept, so it cannot be read here", shown(cv.Flag))), false
		}
		what := shown(cv.Flag)
		if cv.File && cv.Name != nil {
			what += " file " + shown(*cv.Name)
		}
		lines = append(lines, fmt.Sprintf("---- %s (%d bytes) ----", what, cv.Bytes))
		for i, l := range strings.Split(*cv.Text, "\n") {
			lines = append(lines, fmt.Sprintf("%5d  %s", i+1, shownLine(l)))
		}
		lines = append(lines, fmt.Sprintf("---- end of %s ----", shown(cv.Flag)))
	}
	return lines, true
}

// quotedArg shows one argument: Go-quoted (strconv.Quote, so a space, a
// control or invisible character can never make one argument read as two),
// or, for a content value whose text follows in full, its name in its place.
func quotedArg(arg string, a *approvalJSON) string {
	for _, cv := range a.Content {
		if cv.Text == nil {
			continue
		}
		switch arg {
		case *cv.Text:
			return "<the text of " + shown(cv.Flag) + ", shown below>"
		case cv.Flag + "=" + *cv.Text:
			return strconv.Quote(cv.Flag+"=") + " <the text of " + shown(cv.Flag) + ", shown below>"
		}
	}
	return strconv.Quote(arg)
}

// pageReview writes the review lines contentPage at a time, asking between
// pages. It reports false when the person stopped it (q, or the end of
// input) or something is missing.
func pageReview(w io.Writer, p connectPrompter, a *approvalJSON) bool {
	lines, ok := reviewLines(a)
	for i, l := range lines {
		fmt.Fprintln(w, l)
		if (i+1)%contentPage == 0 && i+1 < len(lines) {
			ans, err := p.line("-- more: Enter to go on, q to stop -- ")
			if err != nil || strings.EqualFold(strings.TrimSpace(ans), "q") {
				return false
			}
		}
	}
	return ok
}

// shown escapes a value for a terminal: control characters (C0, DEL, C1),
// the line and paragraph separators, bidirectional controls and every other
// invisible format character (Unicode Cf), a backslash, and bytes that are
// not UTF-8, so what is printed is what is held and cannot move the cursor
// or read in another order.
func shown(s string) string { return escapeShown(s, false) }

// shownLine is shown for one line of content text: a tab stays a tab.
func shownLine(s string) string { return escapeShown(s, true) }

func escapeShown(s string, keepTab bool) string {
	var b strings.Builder
	bs := string('\\')
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			b.WriteString(bs + fmt.Sprintf("x%02X", s[i]))
		case r == '\\':
			b.WriteString(bs + bs)
		case r == '\t' && keepTab:
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f:
			b.WriteString(bs + fmt.Sprintf("x%02X", r))
		case (r >= 0x80 && r <= 0x9f) || r == 0x2028 || r == 0x2029 || grammar.IsBidiControl(r) || unicode.Is(unicode.Cf, r):
			b.WriteString(bs + fmt.Sprintf("u%04X", r))
		default:
			b.WriteRune(r)
		}
		i += size
	}
	return b.String()
}

// runApprovals is tg approvals: the requests waiting for the caller's
// decision (pending), or every state with --all.
func runApprovals(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && (args[0] == "help" || args[0] == "--help" || args[0] == "-h") {
		fmt.Fprint(stdout, approveUsage)
		return exitOK
	}
	o, err := parseOpts(args, map[string]bool{"all": false, "output": true})
	if err == nil && o.has("output") && o.get("output") != "text" && o.get("output") != "json" {
		err = fmt.Errorf("--output takes text or json")
	}
	if err == nil && len(o.pos) > 0 {
		err = fmt.Errorf("tg approvals takes no arguments")
	}
	if err != nil {
		fmt.Fprintf(stderr, "tg: %v\n%s", err, approveUsage)
		return exitUsage
	}
	if strings.TrimSpace(os.Getenv(wire.EnvScope)) != "" {
		fmt.Fprintf(stderr, "tg: tg approvals is not available with %s set: a scope never approves\n", wire.EnvScope)
		return wire.ExitDenied
	}
	c, err := client.New()
	if err != nil {
		fmt.Fprintf(stderr, "tg: %v\n", err)
		return wire.ExitUnavailable
	}
	x := &adminCtx{c: c, o: o, stdout: stdout, stderr: stderr}
	q := url.Values{}
	if o.get("all") != "true" {
		q.Set("state", "pending")
	}
	rows, err := listAll[json.RawMessage](c, "/me/approvals", q, 0)
	if err != nil {
		return x.fail(err)
	}
	if o.get("output") == "json" {
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		for _, r := range rows {
			if err := enc.Encode(r); err != nil {
				return x.fail(err)
			}
		}
		return exitOK
	}
	if len(rows) == 0 {
		fmt.Fprintln(stdout, "no requests are waiting for approval")
		return exitOK
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSTATE\tCOMMAND\tON\tPERSON\tLEFT")
	for _, raw := range rows {
		var a approvalJSON
		if err := json.Unmarshal(raw, &a); err != nil {
			return x.fail(err)
		}
		on := "-"
		switch {
		case a.SecondaryTarget != nil && a.SecondaryTargetKind != nil:
			on = shown(*a.SecondaryTargetKind) + " " + shown(*a.SecondaryTarget)
		case a.Target != nil && a.TargetKind != nil:
			on = shown(*a.TargetKind) + " " + shown(*a.Target)
		}
		left := "-"
		if a.State == "pending" || a.State == "approved" {
			left = time.Until(a.ExpiresAt).Round(time.Minute).String()
		}
		fmt.Fprintf(tw, "%s\t%s\t%s %s\t%s\t%s\t%s\n", shown(a.ID), shown(a.State), shown(a.Command), shown(a.CommandPath), on, shown(a.Person.DisplayName), left)
	}
	tw.Flush()
	return exitOK
}
