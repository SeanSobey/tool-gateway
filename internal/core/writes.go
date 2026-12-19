package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/redact"
	"github.com/SeanSobey/tool-gateway/internal/runner"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// The write class (decisions D146 to D149; architecture.md section
// 10.1, "Writes"): the config switch, the check that replaces the read-only
// rule, how a write's content values are logged, and what the core reads
// from a write's output.

// writesReason is the reason of the config.writes audit event.
const writesReason = "config.yaml writes.enabled at core start"

// checkWrites checks config.yaml's writes.enabled against the loaded packs
// (D146): each must name a loaded command-line pack (adapter cli: MCP writes
// are not designed, and the result block is for CLI packs only) that has a
// write command in one of its grammars, or the core does not start. It
// returns the set.
func checkWrites(enabled []string, packs map[string]*pack.Pack) (map[string]bool, error) {
	out := map[string]bool{}
	var problems []string
	for _, id := range enabled {
		p := packs[id]
		switch {
		case p == nil:
			problems = append(problems, fmt.Sprintf("writes.enabled names pack %q, which is not loaded", id))
		case p.Adapter != pack.AdapterCLI:
			// Writes of other adapters (MCP) are not designed, and the
			// result block a write is read by is for CLI packs only.
			problems = append(problems, fmt.Sprintf("writes.enabled names pack %q, an %s pack; only command-line (cli) packs may have writes on", id, p.Adapter))
		case !hasWrite(p):
			problems = append(problems, fmt.Sprintf("writes.enabled names pack %q, which has no write command (operation: write)", id))
		}
		out[id] = true
	}
	if len(problems) > 0 {
		return nil, errors.New("config.yaml: " + strings.Join(problems, "; "))
	}
	return out, nil
}

// hasWrite reports whether any loaded grammar of a pack has a write.
func hasWrite(p *pack.Pack) bool {
	for _, ref := range p.Grammars {
		if ref.Grammar == nil {
			continue
		}
		for _, cmd := range ref.Grammar.Commands {
			if cmd != nil && cmd.Operation == policy.OperationWrite {
				return true
			}
		}
	}
	return false
}

// sortedWrites is the set as a sorted list, never nil.
func sortedWrites(set map[string]bool) []string {
	out := []string{}
	for id := range set {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// writesImage is the before and after image of a config.writes event.
type writesImage struct {
	Enabled []string `json:"enabled"`
}

// recordWrites logs which packs have writes on, and writes the audit event
// config.writes (platform-level) when the set differs from the one the last
// such event recorded; with no event yet, only when the set is not empty.
func (c *Core) recordWrites(ctx context.Context, now time.Time) error {
	list := sortedWrites(c.writes)
	if len(list) == 0 {
		c.logger.Printf("writes: off for every pack (config.yaml writes.enabled lists none)")
	} else {
		c.logger.Printf("writes: on for packs %s (config.yaml writes.enabled); each write still needs its rules, its whitelist entries and the tenant's enable", strings.Join(list, ", "))
	}
	return c.db.Write(ctx, func(tx storage.Tx) error {
		p := tx.Platform()
		before := writesImage{Enabled: []string{}}
		last, err := p.LastPlatformAudit(storage.ActionConfigWrites)
		switch {
		case errors.Is(err, storage.ErrNotFound):
			if len(list) == 0 {
				return nil
			}
		case err != nil:
			return err
		default:
			if err := json.Unmarshal(last.After, &before); err != nil {
				// An image this code did not write: record the set again.
				before = writesImage{Enabled: []string{}}
			} else if strings.Join(before.Enabled, "\x00") == strings.Join(list, "\x00") {
				return nil
			}
		}
		b, _ := json.Marshal(before)
		a, _ := json.Marshal(writesImage{Enabled: list})
		return p.AppendAudit(&storage.AuditEvent{ID: ids.New(), ActorPersonID: c.local.ID, Action: storage.ActionConfigWrites,
			ObjectKind: "config", ObjectID: "writes", Before: b, After: a, Reason: writesReason, At: now})
	})
}

// writeClass is the check that replaces the read-only rule (D146), at the
// same place in decide: a read passes; a write passes only when its pack's
// writes are on (else deny, source write_class), the token is not a scope
// token (a scope never covers a write: deny, source scope) and the core is
// not in a container (writes are mode 1 only for now, D149: 123);
// execute and deploy keep the read-only refusal. It reports whether the
// request was refused, with its outcome set.
func (c *Core) writeClass(ps *packState, cl *call, parsed *grammar.Request, rec *execlog.Record, resp *wire.ExecResponse, what string) bool {
	switch parsed.Operation {
	case policy.OperationRead:
		return false
	case policy.OperationWrite:
		switch why := c.writeRefusal(ps, cl); {
		case why == "":
			return false
		case why == writeOff:
			outcome(rec, resp, execlog.Deny, execlog.SourceWriteClass, "write_class: writes of pack "+ps.pack.ID+" are off", wire.ExitDenied,
				fmt.Sprintf("denied: %s is a write, and writes of %s are off on this core; a platform administrator turns them on with writes: {enabled: [%s]} in config.yaml, then restarts the core", what, ps.pack.ID, ps.pack.ID))
		case why == writeScoped:
			outcome(rec, resp, execlog.Deny, execlog.SourceScope, "scope: a scope never covers a write", wire.ExitDenied,
				fmt.Sprintf("denied: %s is a write, and a scope never covers a write; it runs only under your own session", what))
		default:
			msg := fmt.Sprintf("%s is a write, which runs only on a local core (mode 1) for now; a core in a container (docker mode) refuses it", what)
			outcome(rec, resp, execlog.Deny, execlog.SourceGateway, "write_class: docker mode", wire.ExitGatewayError, msg)
			rec.Error = msg
		}
		return true
	}
	outcome(rec, resp, execlog.Deny, execlog.SourceReadOnly, "read_only: operation "+parsed.Operation, wire.ExitDenied,
		fmt.Sprintf("denied: %s is a %s operation; %s", what, parsed.Operation, ReadOnlyMessage))
	return true
}

// Why a write is refused by the write class.
const (
	writeOff    = "off"
	writeScoped = "scoped"
	writeDocker = "docker"
)

// writeRefusal says why the write class refuses a write of pack ps for the
// caller cl, or "": writeOff, writeScoped or writeDocker, in that order.
// decide and allowedCommand (help, the catalog: D58) share it.
func (c *Core) writeRefusal(ps *packState, cl *call) string {
	switch {
	case !c.writes[ps.pack.ID]:
		return writeOff
	case len(cl.chain) > 0:
		return writeScoped
	case c.docker:
		return writeDocker
	}
	return ""
}

// writeHostSegment says why a write is refused because a project path it
// names starts with the connection's own host name, or "". glab reads a path of three or more segments whose first segment
// is its default host (GITLAB_HOST, the connection's host) as
// HOST/GROUP/PROJECT (glrepo/repo.go at v1.115.0), so on a connection to a
// host with no dot (gitlab) the value gitlab/group/project, which the
// whitelist checked as that path, would make the merge request in
// group/project. project-path-write refuses a dotted first segment, which
// covers gitlab.com and any other host with a dot; this covers the rest.
// It refuses a two-segment path whose group is the host's name too (glab
// reads that one as a group), so whether glab reads a path as a host never
// depends on how many segments it has. The comparison is without regard to
// case and leaves out the connection's port (a path segment never holds a
// colon). It applies to every value of a flag of the command whose format
// is project-path-write.
func writeHostSegment(cmd *pack.Command, conn *storage.Connection, parsed *grammar.Request, what string) string {
	if cmd == nil || parsed == nil {
		return ""
	}
	host := connectionHost(conn)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if host == "" {
		return ""
	}
	for _, f := range cmd.AllFlags {
		if f.Format != "project-path-write" {
			continue
		}
		for _, v := range parsed.Values[f.Long] {
			first, _, _ := strings.Cut(v, "/")
			if strings.EqualFold(first, host) {
				return fmt.Sprintf("%s %s %s: its first segment, %s, is the connection's host, which glab can read as the host rather than a group, so the project written to would not be the one checked; a write's project may not start with the connection's host", what, f.Long, v, first)
			}
		}
	}
	return ""
}

// logArguments sets what the execution log keeps of a request's arguments:
// the rebuilt list after redaction, the free-form positions the export
// ships as a length and an HMAC (D106), and for each content value (D149)
// the placeholder "[content: N bytes]" in its place (or
// "--flag=[content: N bytes]" for a value joined to its flag) and an
// element of the row's content column. request_hash, set apart, still
// covers the full text. The executor calls it at both places that log
// arguments, so the text of a content value never reaches the row.
func (c *Core) logArguments(g *pack.Grammar, parsed *grammar.Request, rec *execlog.Record) {
	rec.Arguments = redact.Args(parsed.BackendArgs)
	rec.FreeFormPositions = c.freeFormPositions(g, parsed)
	rec.Content = nil
	if len(parsed.Content) == 0 {
		return
	}
	for _, long := range parsed.Content {
		vals := parsed.Values[long]
		if len(vals) == 0 {
			continue
		}
		sum := sha256.Sum256([]byte(vals[0]))
		rec.Content = append(rec.Content, storage.ContentValue{Flag: long, Bytes: len(vals[0]), SHA256: "sha256:" + hex.EncodeToString(sum[:])})
	}
	pos, err := grammar.ContentPositions(g.FindCommand(parsed.Command), parsed)
	placed := 0
	if err == nil {
		for _, i := range pos {
			if i < 0 || i >= len(rec.Arguments) {
				continue
			}
			for _, cv := range rec.Content {
				v := parsed.Values[cv.Flag][0]
				switch parsed.BackendArgs[i] {
				case v:
					rec.Arguments[i] = contentPlaceholder(cv.Bytes)
				case cv.Flag + "=" + v:
					rec.Arguments[i] = cv.Flag + "=" + contentPlaceholder(cv.Bytes)
				default:
					continue
				}
				placed++
				break
			}
		}
	}
	if err != nil || placed != len(pos) || placed != len(rec.Content) {
		// Never met by a request that parsed. The text must not reach the
		// row, so no argument is kept.
		c.logger.Printf("the content values of %s cannot be placed in the logged arguments (%v); no argument is logged", parsed.Command, err)
		rec.Arguments, rec.FreeFormPositions = []string{"[arguments withheld: content]"}, []int{0}
	}
}

// contentPlaceholder is what the log keeps of a content value.
func contentPlaceholder(n int) string { return fmt.Sprintf("[content: %d bytes]", n) }

// writeAfterRun reads what a write's run left (D146, pack-format.md section
// 16): for a run stopped before it finished (a timeout, the output limit, or
// the caller gone), the gateway's message that the object may exist; for a
// run that succeeded, the execution's result_ref and result_url, when the
// output is the one URL the pack's result template expects. Anything else
// leaves both empty, and the output is returned as it is.
func (c *Core) writeAfterRun(pl *plan, res *runner.Result, rec *execlog.Record, resp *wire.ExecResponse) {
	if pl.cmd == nil || pl.cmd.Operation != policy.OperationWrite {
		return
	}
	if res.TimedOut || res.Canceled || res.Overflow {
		resp.Messages = append(resp.Messages, mayExistMessage(pl.ps.pack, pl.cmd, pl.parsed))
		return
	}
	if rec.Status != execlog.StatusOK || res.ExitCode != 0 || pl.cmd.Result == nil {
		return
	}
	rec.ResultRef, rec.ResultURL = resultOf(pl.cmd, pl.parsed, connectionHost(pl.conn), res.Stdout)
}

// mayExistMessage is the gateway's message for a write stopped before it
// finished: the object may exist, so check before running it again; naming
// the read the pack's result block gives (check_with), on the write's
// target, when it gives one.
func mayExistMessage(p *pack.Pack, cmd *pack.Command, parsed *grammar.Request) string {
	what := p.Command + " " + cmd.Path
	if cmd.Result != nil && cmd.Result.CheckWith != "" {
		on := ""
		if parsed != nil && parsed.Target != nil {
			on = fmt.Sprintf(" on %s %s", parsed.Target.Kind, parsed.Target.Value)
		}
		return fmt.Sprintf("%s was stopped before it finished, so what it was making may exist: check with tg %s %s%s before running it again", what, p.Command, cmd.Result.CheckWith, on)
	}
	return fmt.Sprintf("%s was stopped before it finished, so what it was making may exist: check before running it again", what)
}

// connectionHost is the host of a connection's upstream: the value itself
// (a host, with its port if it has one), or the host of a URL.
func connectionHost(conn *storage.Connection) string {
	if conn == nil {
		return ""
	}
	h := conn.UpstreamURL
	if strings.Contains(h, "://") {
		if u, err := url.Parse(h); err == nil {
			return u.Host
		}
		return ""
	}
	return strings.TrimSuffix(h, "/")
}

// resultOf reads a write's standard output against its result block and
// returns the reference and the URL, or "", "". It accepts only standard
// output that is exactly one line (one line feed at its end, or none) of
// printable ASCII with no space, an https URL with no user, query, fragment
// or percent-encoding, a host equal to the connection's (case aside), and a
// path equal to stdout_url with {id} 1 to 10 digits and every other
// placeholder the command's own checked value.
func resultOf(cmd *pack.Command, parsed *grammar.Request, host string, stdout []byte) (string, string) {
	r := cmd.Result
	if r == nil || host == "" {
		return "", ""
	}
	s := string(stdout)
	s = strings.TrimSuffix(s, "\n")
	s = strings.TrimSuffix(s, "\r")
	if s == "" || len(s) > 2048 {
		return "", ""
	}
	for i := 0; i < len(s); i++ {
		if b := s[i]; b <= 0x20 || b >= 0x7f || b == '%' || b == '#' || b == '?' || b == '\\' {
			return "", ""
		}
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery ||
		u.Fragment != "" || u.RawPath != "" || !strings.EqualFold(u.Host, host) {
		return "", ""
	}
	pathRe, ok := resultPattern(cmd, parsed, r.StdoutURL)
	if !ok {
		return "", ""
	}
	m := pathRe.FindStringSubmatch(u.Path)
	if m == nil {
		return "", ""
	}
	id := m[1]
	ref, ok := fillResult(cmd, parsed, r.Ref, id)
	if !ok {
		return "", ""
	}
	return ref, s
}

// resultPattern is the regular expression of a stdout_url template with the
// command's values filled in and {id} as a group of 1 to 10 digits.
func resultPattern(cmd *pack.Command, parsed *grammar.Request, tmpl string) (*regexp.Regexp, bool) {
	parts, ok := pack.ResultParts(tmpl)
	if !ok {
		return nil, false
	}
	var b strings.Builder
	b.WriteString("^")
	for _, p := range parts {
		switch {
		case p.Name == pack.ResultIDName:
			b.WriteString("([0-9]{1,10})")
		case p.Name != "":
			v, ok := resultValue(cmd, parsed, p.Name)
			if !ok {
				return nil, false
			}
			b.WriteString(regexp.QuoteMeta(v))
		default:
			b.WriteString(regexp.QuoteMeta(p.Text))
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	return re, err == nil
}

// fillResult fills a ref template with the command's values and the id.
func fillResult(cmd *pack.Command, parsed *grammar.Request, tmpl, id string) (string, bool) {
	parts, ok := pack.ResultParts(tmpl)
	if !ok {
		return "", false
	}
	var b strings.Builder
	for _, p := range parts {
		switch {
		case p.Name == pack.ResultIDName:
			b.WriteString(id)
		case p.Name != "":
			v, ok := resultValue(cmd, parsed, p.Name)
			if !ok {
				return "", false
			}
			b.WriteString(v)
		default:
			b.WriteString(p.Text)
		}
	}
	return b.String(), true
}

// resultValue is the checked value of the command's flag (by reference
// name) or argument a result placeholder names.
func resultValue(cmd *pack.Command, parsed *grammar.Request, name string) (string, bool) {
	f, a := cmd.TemplateValue(name)
	switch {
	case f != nil:
		if vals := parsed.Values[f.Long]; len(vals) == 1 && vals[0] != "" {
			return vals[0], true
		}
	case a != nil:
		if v, ok := parsed.Arguments[a.Name]; ok && v != "" {
			return v, true
		}
	}
	return "", false
}
