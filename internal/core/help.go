package core

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/wire"
	"github.com/SeanSobey/tool-gateway/internal/xfer"
)

// handleHelp answers `tg <word> [command words] --help` from the grammar,
// listing only the commands the caller may use: reads that the tenant
// enabled, that are reviewed, and that every policy layer allows (with the
// chosen profile). It never starts the backend and writes no execution
// record.
func (c *Core) handleHelp(w http.ResponseWriter, r *http.Request, req *wire.ExecRequest) {
	resp := &wire.ExecResponse{Messages: c.takeNotices()}
	var ps *packState
	if len(req.Args) > 0 {
		ps = c.packs[req.Args[0]]
	}
	// Help is given only in a tenant the caller belongs to. A refusal is
	// written to the core log; help is never written to the execution log.
	cl, refusal, err := c.resolveCall(r.Context(), selectionOf(req), ps, authOf(admin.PrincipalFrom(r.Context())))
	switch {
	case errors.Is(err, errSessionMismatch):
		writeJSON(w, http.StatusConflict, wire.ErrorBody{Error: err.Error(), Code: wire.CodeSessionMismatch})
		return
	case err != nil:
		c.logger.Printf("resolving the caller: %v", err)
		resp.ExitCode = wire.ExitGatewayError
		resp.Messages = append(resp.Messages, "the gateway could not read its database; see core.log")
	case refusal != nil:
		c.logger.Printf("help refused: person %s, tenant %s: %s", orDash(refusal.personID), orDash(refusal.logTenant), refusal.reason)
		resp.ExitCode = wire.ExitDenied
		resp.Messages = append(resp.Messages, refusal.message)
	case len(cl.chain) > 0 && (cl.scopeErr != "" || policy.ChainUsable(cl.chain, c.now()) != ""):
		why := cl.scopeErr
		if why == "" {
			why = policy.ChainUsable(cl.chain, c.now())
		}
		resp.ExitCode = wire.ExitDenied
		resp.Messages = append(resp.Messages, "denied: "+why)
	default:
		c.help(req.Args, cl, resp)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (c *Core) help(args []string, cl *call, resp *wire.ExecResponse) {
	if len(args) == 0 {
		resp.ExitCode = wire.ExitRefused
		resp.Messages = []string{"no command word given; the command words are: " + strings.Join(c.commandWords(), ", ")}
		return
	}
	ps := c.packs[args[0]]
	if ps == nil {
		resp.ExitCode = wire.ExitRefused
		resp.Messages = []string{fmt.Sprintf("no pack has the command word %q; the command words are: %s", args[0], strings.Join(c.commandWords(), ", "))}
		return
	}
	if pv := ps.view(); pv.grammar == nil {
		resp.ExitCode = wire.ExitGatewayError
		resp.Messages = []string{errText(pv.exeErr)}
		return
	}
	// A scope that allows several environments, with none named: exec
	// chooses no connection and says so (123); help says the same rather
	// than "policy does not allow" (D143).
	if cl.scopeEnvMsg != "" {
		resp.ExitCode = wire.ExitGatewayError
		resp.Messages = []string{cl.scopeEnvMsg}
		return
	}
	// The grammar of the chosen connection's pinned version; with no
	// connection, or several that the command's host would choose between
	// (host-target routing), the one chosen at start.
	g, _, _ := c.grammarNow(ps, cl.version)
	var words []string
	for _, a := range args[1:] {
		if strings.HasPrefix(a, "-") {
			break
		}
		words = append(words, a)
	}
	id, word := ps.pack.ID, ps.pack.Command
	path := strings.Join(words, " ")

	// A whole command: describe it.
	if cmd := g.FindCommand(path); cmd != nil && path != "" {
		if !c.allowedCommand(cl, ps, cmd) {
			resp.ExitCode = wire.ExitDenied
			resp.Messages = []string{fmt.Sprintf("denied: policy does not allow %s %s", id, path)}
			if hint := platformRuleHint(cl, id); hint != "" {
				resp.Messages = append(resp.Messages, hint)
			}
			return
		}
		resp.Stdout = []byte(describeCommand(word, cmd, c.needsApproval(cl, ps, cmd)))
		return
	}

	// A prefix, or nothing: list the allowed commands under it.
	var listed []*pack.Command
	approvals := map[string]bool{}
	inGrammar := false
	for _, cmd := range g.Commands {
		if path != "" && !strings.HasPrefix(cmd.Path, path+" ") {
			continue
		}
		inGrammar = true
		if c.allowedCommand(cl, ps, cmd) {
			listed = append(listed, cmd)
			approvals[cmd.Path] = c.needsApproval(cl, ps, cmd)
		}
	}
	switch {
	case len(listed) > 0:
		resp.Stdout = []byte(listCommands(ps, path, listed, approvals))
	case !inGrammar:
		resp.ExitCode = wire.ExitRefused
		resp.Messages = []string{fmt.Sprintf("refused (unknown_command): no command in the grammar matches %q", path)}
		resp.Messages = append(resp.Messages, c.allowedLine(ps, g, cl))
	case path == "":
		resp.ExitCode = wire.ExitDenied
		resp.Messages = []string{fmt.Sprintf("denied: policy allows no %s commands", word)}
	default:
		resp.ExitCode = wire.ExitDenied
		resp.Messages = []string{fmt.Sprintf("denied: policy allows no %s commands under %q", word, path)}
	}
}

// needsApproval reports whether policy grants a write to the caller only
// with a person's approval of each run (D153): help and the catalog say
// "needs approval".
func (c *Core) needsApproval(cl *call, ps *packState, cmd *pack.Command) bool {
	return cmd.Operation == policy.OperationWrite && c.eval.NeedsApproval(cl.layers, c.policyRequest(cl, ps, cmd, nil))
}

// listCommands lists the commands the caller may use; approvals marks, by
// path, those that need a person's approval of each run (D153).
func listCommands(ps *packState, path string, cmds []*pack.Command, approvals map[string]bool) string {
	var b strings.Builder
	title := ps.pack.Title
	if title == "" {
		title = ps.pack.ID
	}
	if path == "" {
		fmt.Fprintf(&b, "tg %s: %s, through the gateway. Commands you may use:\n\n", ps.pack.Command, title)
	} else {
		fmt.Fprintf(&b, "tg %s %s: commands you may use:\n\n", ps.pack.Command, path)
	}
	tw := tabwriter.NewWriter(&b, 0, 4, 3, ' ', 0)
	for _, cmd := range cmds {
		summary := cmd.Summary
		if cmd.FlagsOnly {
			summary += fmt.Sprintf(" (typed with no command word: tg %s <flags>)", ps.pack.Command)
		}
		if approvals[cmd.Path] {
			summary += " (needs approval)"
		}
		fmt.Fprintf(tw, "  %s\t%s\n", cmd.Path, summary)
	}
	tw.Flush()
	fmt.Fprintf(&b, "\nRun tg %s <command> --help for a command's arguments and flags.\n", ps.pack.Command)
	return b.String()
}

// describeCommand writes the help for one command: its summary, usage,
// target and the flags the caller may give; approval says the caller's
// policy grants it only with a person's approval of each run (D153).
func describeCommand(word string, cmd *pack.Command, approval bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "tg %s %s: %s\n\n", word, cmd.Path, cmd.Summary)
	usage := "tg " + word + " " + cmd.Path
	if cmd.FlagsOnly {
		// Typed with no command words; the path only names it (SQL packs).
		usage = "tg " + word
	}
	for _, a := range cmd.Arguments {
		if a.Required {
			usage += " <" + a.Name + ">"
		} else {
			usage += " [" + a.Name + "]"
		}
	}
	fmt.Fprintf(&b, "Usage: %s [flags]\n", usage)
	if cmd.FlagsOnly {
		fmt.Fprintf(&b, "Typed with no command word; policy and the log name it %s %s\n", word, cmd.Path)
	}
	fmt.Fprintf(&b, "Operation: %s, risk %s\n", cmd.Operation, cmd.Risk)
	for _, f := range cmd.AllFlags {
		// D153: a file flag takes a file's name; tg reads or writes it.
		if f.File == nil || f.Forbidden != "" || f.GatewayOnly {
			continue
		}
		how := "a file tg reads and sends (" + strings.Join(f.File.Kinds, " or ") + ")"
		if f.File.Direction == xfer.DirOut {
			how = "a file tg writes with what the backend returns (" + strings.Join(f.File.Kinds, " or ") + ")"
		}
		fmt.Fprintf(&b, "File: %s takes %s, at most %d bytes, inside the working folder or the temp folder's tg-files (%s), no dot folder or file, no link\n",
			f.Long, how, f.File.MaxBytes, strings.Join(xfer.Extensions(f.File.Direction), " "))
	}
	if approval {
		// D153: exit 125 with an id; a person runs tg approve <id> in their
		// own terminal; then the same command again.
		var dry []string
		for _, f := range cmd.AllFlags {
			if f.SideEffectFree {
				dry = append(dry, f.Long)
			}
		}
		fmt.Fprintf(&b, "Needs approval: each run waits for a person's approval (exit 125 with an id; they run tg approve <id> in their own terminal, then you run the same command again)")
		if len(dry) > 0 {
			fmt.Fprintf(&b, ", except a dry run with %s", strings.Join(dry, " or "))
		}
		b.WriteString("\n")
	}
	if cmd.Backend != nil {
		// D138: the backend runs the template, filled with the values.
		fmt.Fprintf(&b, "Runs: %s %s\n(each value percent-encoded once; a parameter with no value is left out)\n", word, cmd.Backend.Text())
	}
	if len(cmd.AddedFlags) > 0 {
		// D101: always passed, and never given by the caller; D140: from
		// the connection's settings, when they are not the default.
		var added, fromSettings []string
		for _, a := range cmd.AddedFlags {
			if a.Setting != "" {
				fromSettings = append(fromSettings, a.Long+" (the connection's "+a.Setting+" setting)")
				continue
			}
			added = append(added, a.Text())
		}
		if len(added) > 0 {
			fmt.Fprintf(&b, "Added by the gateway to every run (never give them): %s\n", strings.Join(added, ", "))
		}
		if len(fromSettings) > 0 {
			fmt.Fprintf(&b, "Added by the gateway from the connection's settings (never give them): %s\n", strings.Join(fromSettings, ", "))
		}
	}
	if len(cmd.Target.From) > 0 {
		var srcs []string
		for _, src := range cmd.Target.From {
			kind, name, _ := strings.Cut(src, ":")
			switch kind {
			case "flag":
				if f := cmd.FlagByName(name); f != nil {
					srcs = append(srcs, f.Long)
				}
			case "argument":
				srcs = append(srcs, "<"+name+">")
			case "hint":
				switch name {
				case "git_remote":
					srcs = append(srcs, "the current folder's git remote")
				case "git_branch":
					srcs = append(srcs, "the current folder's git branch")
				default:
					srcs = append(srcs, name)
				}
			}
		}
		need := "optional"
		if cmd.Target.Required {
			need = "required"
		}
		fmt.Fprintf(&b, "Target: %s, from %s, in that order\n", need, strings.Join(srcs, ", "))
	}
	if s := cmd.Target.Secondary; s != nil {
		// The secondary target (D56): a project or space inside the target.
		var srcs []string
		for _, src := range s.From {
			kind, name, _ := strings.Cut(src, ":")
			switch kind {
			case "flag":
				if f := cmd.FlagByName(name); f != nil {
					srcs = append(srcs, f.Long)
				}
			case "argument":
				srcs = append(srcs, "<"+name+">")
			}
		}
		switch {
		case len(srcs) == 0:
			fmt.Fprintf(&b, "Acts in a %s it does not name: refused where the whitelist lists %ss for the target without \"*\"\n", s.Kind, s.Kind)
		case s.Required:
			fmt.Fprintf(&b, "In %s: required, from %s\n", s.Kind, strings.Join(srcs, ", "))
		default:
			fmt.Fprintf(&b, "In %s: from %s, when it names one\n", s.Kind, strings.Join(srcs, ", "))
		}
	}
	if len(cmd.Arguments) > 0 {
		b.WriteString("\nArguments:\n")
		tw := tabwriter.NewWriter(&b, 0, 4, 3, ' ', 0)
		for _, a := range cmd.Arguments {
			fmt.Fprintf(tw, "  %s\t%s\n", a.Name, specText(&a.Spec))
		}
		tw.Flush()
	}
	var flags []*pack.Flag
	for _, f := range cmd.AllFlags {
		if f.Forbidden == "" && !f.GatewayOnly {
			flags = append(flags, f)
		}
	}
	if len(flags) > 0 {
		b.WriteString("\nFlags:\n")
		tw := tabwriter.NewWriter(&b, 0, 4, 3, ' ', 0)
		for _, f := range flags {
			name := f.Long
			if f.Short != "" {
				name += ", " + f.Short
			}
			text := specText(&f.Spec)
			if f.Repeatable {
				text += "; repeatable"
			}
			if f.Required {
				text += "; required"
			}
			fmt.Fprintf(tw, "  %s\t%s\n", name, text)
		}
		tw.Flush()
	}
	return b.String()
}

func specText(s *pack.Spec) string {
	t := s.Type
	switch {
	case s.Type == pack.TypeEnum:
		t = "one of " + strings.Join(s.Values, ", ")
	case s.Format != "":
		t = s.Format
	}
	var extra []string
	if s.Min != nil {
		extra = append(extra, fmt.Sprintf("min %d", *s.Min))
	}
	if s.Max != nil {
		extra = append(extra, fmt.Sprintf("max %d", *s.Max))
	}
	if s.MaxLength != nil {
		extra = append(extra, fmt.Sprintf("up to %d characters", *s.MaxLength))
	}
	if s.Target != "" {
		extra = append(extra, "names the "+s.Target)
	}
	if s.DefaultFrom != "" {
		extra = append(extra, "defaults to the "+strings.TrimPrefix(s.DefaultFrom, "hint:")+" hint")
	}
	if rs := s.RefusedStart; rs != nil {
		// The backend's own commands, refused at the start of a query.
		var starts []string
		for _, p := range rs.Prefixes {
			starts = append(starts, strconv.Quote(p))
		}
		if len(rs.Words) > 0 {
			starts = append(starts, "the word "+strings.Join(rs.Words, ", "))
		}
		extra = append(extra, "may not start with "+strings.Join(starts, ", "))
	}
	if len(extra) > 0 {
		t += " (" + strings.Join(extra, ", ") + ")"
	}
	return t
}
