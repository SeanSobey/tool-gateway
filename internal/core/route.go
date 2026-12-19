package core

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Host-target routing. A pack whose connection host is a target
// (connection.host.target: sqlcmd's and psql's server, consul's later) may
// have several active connections in one environment, each on its own host
// (the admin API refuses two on one host, case aside). chooseConnection
// leaves them as the call's candidates; routeByHost picks the one whose host
// the command names, before policy, the whitelist and the scope, which are
// decided under that connection's pinned version.
//
// The grammar question: the grammar depends on the connection's pinned
// version, and the connection is not known until the command is parsed. So
// the command is first parsed only to find its host, with each distinct
// grammar of the candidates in turn (candidates in name order) until one
// accepts it; then, once the connection is picked, it is parsed again with
// that connection's own grammar, and only that parse is used. The second
// parse must name the same host, or the request is denied (routeDisagrees):
// a command is never parsed with one grammar and run under another
// version's unchecked. With one candidate nothing changes: the connection is
// chosen before the parse, as before.

// routeByHost picks the candidate whose host the command names and sets it,
// with its pinned version, on cl. It returns the host it routed by, or
// false when it filled the outcome instead: the command is refused by every
// candidate grammar (120, the first grammar's refusal), names no host or a
// host no candidate is on (121, source gateway, reason connection_host:,
// naming the hosts the environment has connections on), or two candidates
// share the host (123: data the admin API refuses).
func (c *Core) routeByHost(ps *packState, cl *call, req *wire.ExecRequest, rec *execlog.Record, resp *wire.ExecResponse) (string, bool) {
	kind := ps.pack.Connection.Host.Target
	var grams []*pack.Grammar
	seen := map[*pack.Grammar]bool{}
	for _, cn := range cl.candidates {
		g, _, _ := ps.grammarFor(cl.versions[cn.ID])
		if g != nil && !seen[g] {
			seen[g] = true
			grams = append(grams, g)
		}
	}
	var parsed *grammar.Request
	var firstRef *grammar.Refusal
	var firstG *pack.Grammar
	for _, g := range grams {
		r, err := grammar.Parse(g, req.Args[1:], req.Hints)
		if err == nil {
			parsed = r
			break
		}
		var ref *grammar.Refusal
		if !errors.As(err, &ref) {
			outcome(rec, resp, execlog.Refused, execlog.SourceGateway, "refused: parser error", wire.ExitGatewayError, "the parser failed: "+err.Error())
			rec.Error = err.Error()
			return "", false
		}
		if firstRef == nil {
			firstRef, firstG = ref, g
		}
	}
	if parsed == nil {
		if firstRef == nil {
			exeErr := ps.view().exeErr
			outcome(rec, resp, execlog.Refused, execlog.SourceGateway, "refused: no grammar", wire.ExitGatewayError, errText(exeErr))
			rec.Error = errText(exeErr)
			return "", false
		}
		rec.CommandPath = firstRef.Command
		outcome(rec, resp, execlog.Refused, execlog.SourceGrammar, "refused: "+firstRef.Reason, wire.ExitRefused, c.refusalMessages(ps, firstG, cl, firstRef)...)
		return "", false
	}
	rec.CommandPath = parsed.Command
	rec.Operation, rec.Risk = parsed.Operation, parsed.Risk
	if parsed.Target != nil {
		rec.TargetKind, rec.Target = parsed.Target.Kind, parsed.Target.Value
	}

	var hosts []string
	for _, cn := range cl.candidates {
		hosts = append(hosts, strings.ToLower(cn.UpstreamURL))
	}
	sort.Strings(hosts)
	inEnv := envPhrase(cl.envLabel)
	where := fmt.Sprintf("tenant %q has %d %s connections %s, one per %s, on: %s",
		cl.tenant.Name, len(cl.candidates), ps.pack.ID, inEnv, kind, cappedList(hosts))
	deny := func(why string) (string, bool) {
		outcome(rec, resp, execlog.Deny, execlog.SourceGateway, "connection_host: "+why, wire.ExitDenied, "denied: "+why)
		return "", false
	}
	if parsed.Target == nil || parsed.Target.Kind != kind {
		return deny(fmt.Sprintf("%s %s names no %s, and %s; name the %s the command runs on", ps.pack.Command, parsed.Command, kind, where, kind))
	}
	host := parsed.Target.Value
	var match []*storage.Connection
	for _, cn := range cl.candidates {
		if strings.EqualFold(cn.UpstreamURL, host) {
			match = append(match, cn)
		}
	}
	switch len(match) {
	case 0:
		return deny(fmt.Sprintf("%s %s has no %s connection: %s", kind, host, ps.pack.ID, where))
	case 1:
	default:
		var names []string
		for _, cn := range match {
			names = append(names, cn.Name)
		}
		msg := fmt.Sprintf("tenant %q has %d active %s connections on %s %s %s (%s); disable all but one with tg admin connection disable",
			cl.tenant.Name, len(match), ps.pack.ID, kind, host, inEnv, strings.Join(names, ", "))
		outcome(rec, resp, execlog.Deny, execlog.SourceGateway, "no connection", wire.ExitGatewayError, msg)
		rec.Error = msg
		return "", false
	}
	cl.conn, cl.version = match[0], cl.versions[match[0].ID]
	return host, true
}

// maxListed caps the values a message lists (the hosts a routing denial
// names, the whitelisted targets a target_missing refusal names): an
// environment with many connections or entries still gets a message of a
// few lines.
const maxListed = 10

// cappedList joins the values a message lists: the first maxListed, then
// how many more there are.
func cappedList(values []string) string {
	if len(values) <= maxListed {
		return strings.Join(values, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(values[:maxListed], ", "), len(values)-maxListed)
}

// envPhrase is where the candidates are, for a message: in an environment,
// or with none for a pack without environments (twg).
func envPhrase(label string) string {
	if label == "" {
		return "with no environment"
	}
	return "in environment " + label
}

// routeDisagrees reports why a routed command does not name, under the
// chosen connection's own grammar, the host it was routed by, or "" when it
// does (case aside, as host names are).
func routeDisagrees(p *pack.Pack, conn *storage.Connection, parsed *grammar.Request, host string) string {
	kind := p.Connection.Host.Target
	if parsed.Target != nil && parsed.Target.Kind == kind && strings.EqualFold(parsed.Target.Value, host) {
		return ""
	}
	got := "no " + kind
	if parsed.Target != nil && parsed.Target.Kind == kind {
		got = kind + " " + parsed.Target.Value
	}
	return fmt.Sprintf("the command was routed to connection %s by %s %s, but the grammar of that connection's backend version reads %s from it; nothing runs",
		conn.Name, kind, host, got)
}
