package core

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/runner"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// MaxArgs caps the number of arguments in one request.
const MaxArgs = 256

// ReadOnlyMessage is what a caller is told when a command is not a read.
const ReadOnlyMessage = "write operations are not available yet"

func newTraceID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// handleExec runs the pipeline for one request and always writes one log
// record, whatever the outcome. The record is written synchronously, before
// the response, in the tenant the request was made in.
func (c *Core) handleExec(w http.ResponseWriter, r *http.Request, req *wire.ExecRequest) {
	start := time.Now()
	rec := &execlog.Record{ID: execlog.NewID(), TraceID: newTraceID(), StartedAt: start.UTC(), Status: execlog.StatusNotRun}
	resp := &wire.ExecResponse{ID: rec.ID}
	backend, mismatch := c.execute(r.Context(), r, req, rec, resp)
	if mismatch {
		// The session token belongs to another tenant or profile than this
		// request's selection: the client gets a new session and sends the
		// request again. Nothing ran and nothing is logged.
		writeJSON(w, http.StatusConflict, wire.ErrorBody{Error: errSessionMismatch.Error(), Code: wire.CodeSessionMismatch})
		return
	}
	resp.Messages = append(c.takeNotices(), resp.Messages...)

	rec.BackendMS = backend.Milliseconds()
	rec.GatewayMS = (time.Since(start) - backend).Milliseconds()
	rec.ExitCode = resp.ExitCode
	if rec.TenantID == "" {
		// No tenant to record it in: the caller is unknown or has none.
		c.logger.Printf("execution %s not recorded in the database (no tenant): person %s, %s: %s",
			rec.ID, orDash(rec.PersonID), rec.Decision, rec.DecisionReason)
	} else if err := c.store.Append(rec); err != nil {
		c.logger.Printf("writing the execution log: %v", err)
		resp.Messages = append(resp.Messages, "could not write the execution log; see core.log")
	}
	resp.Decision = rec.Decision
	resp.BackendMS = float64(backend.Microseconds()) / 1000
	resp.GatewayMS = float64((time.Since(start) - backend).Microseconds()) / 1000
	writeJSON(w, http.StatusOK, resp)
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// outcome sets the decision, its source, reason, exit code and messages of a
// request that did not run.
func outcome(rec *execlog.Record, resp *wire.ExecResponse, decision, source, reason string, exit int, msgs ...string) {
	rec.Decision, rec.DecisionSource, rec.DecisionReason = decision, source, reason
	resp.ExitCode = exit
	resp.Messages = append(resp.Messages, msgs...)
}

// gatewayError records a failure of the gateway's own preconditions, after
// the decision is made.
func gatewayError(rec *execlog.Record, resp *wire.ExecResponse, msg string) {
	rec.Error = msg
	resp.ExitCode = wire.ExitGatewayError
	resp.Messages = append(resp.Messages, msg)
}

// plan is a request that may run: what decide found.
type plan struct {
	ps     *packState
	cl     *call
	parsed *grammar.Request
	conn   *storage.Connection
	exe    string
	// argv is what the program receives: any leading arguments of the
	// pack's entry script, then the rebuilt backend arguments.
	argv   []string
	limits *policy.Effective
	// cmd is the grammar entry; its cache_seconds decides whether the
	// result may be reused and the run shared (cache.go).
	cmd *pack.Command
	// approval (D153) is set when policy grants the request only with a
	// person's approval (and it is not a dry run): it never runs until
	// execute finds an approved request with its binding (approvalID), which
	// run then uses.
	approval   *approvalNeed
	approvalID string
	// files are the request's attached files (D153), checked against their
	// flags, in index order: run writes them into its folder.
	files []*runFile
}

// execute runs the pipeline and returns the time spent in the backend. It
// reports a session token bound to another selection instead of deciding.
func (c *Core) execute(ctx context.Context, r *http.Request, req *wire.ExecRequest, rec *execlog.Record, resp *wire.ExecResponse) (time.Duration, bool) {
	pl, cl, err := c.decide(ctx, req, rec, resp, authOf(admin.PrincipalFrom(r.Context())))
	if errors.Is(err, errSessionMismatch) {
		return 0, true
	}
	if cl != nil && cl.session != nil {
		// The caller, tenant and profile were accepted: record the session
		// and the scope, so the chain person, session, scope is logged.
		rec.SessionID = cl.session.ID
		if len(cl.chain) > 0 {
			rec.ScopeID = cl.chain[0].ID
		}
	}
	if pl == nil {
		return 0, false
	}
	// The approval step (D153): an approved request with the same binding
	// lets the plan run; otherwise a pending one is made or reused and
	// nothing runs (exit 125).
	if pl.approval != nil {
		if pl.approvalID = c.approvalStep(ctx, pl, rec, resp, true); pl.approvalID == "" {
			return 0, false
		}
	}
	return c.run(ctx, pl, rec, resp), false
}

// decide runs every check of the pipeline, in order, and fills the record
// and response. It returns a plan when the request may run, and nil when it
// was refused. It runs no backend and writes nothing: the executor and the
// simulator (tg admin policy test) both call it, so they cannot disagree.
//
// The order: the caller, tenant and profile (121); the pack by command word
// (120); the tenant's connection for the pack and environment (123), or,
// with several of a pack whose connection host is a target, the one whose
// host the command names (route.go: 120 for a refused command, 121 for a
// host with no connection); the grammar for the backend version the
// connection pins, with the connection's settings (D140); the parse (120),
// which for a routed command must name the host it was routed by (121); the
// write class (D146, which replaced the read-only rule: 121 with source
// write_class for a write of a pack whose writes are off, 121 with source
// scope for a write under a scope token, 123 for a write in a container,
// 121 with source read_only for execute and deploy); the tenant's command
// setting (121); policy, then the
// whitelist (121); the scope, when the token is a scope token (121, or 122
// for a spent budget); the argument constraints of the matching rules (121,
// source policy), applied to the parsed command before the backend
// arguments are rebuilt; rate limits (122); the approval need (D153: a
// grant by an approval rule, unless the request is a dry run, which the
// plan carries for execute); the gateway's own preconditions on the pin
// (123). A scope that is revoked or expired is refused right after the
// caller (121, source scope).
//
// It returns errSessionMismatch, and decides nothing, when a session token
// belongs to another tenant or profile than the selection.
func (c *Core) decide(ctx context.Context, req *wire.ExecRequest, rec *execlog.Record, resp *wire.ExecResponse, au *authInfo) (*plan, *call, error) {
	var ps *packState
	if len(req.Args) > 0 {
		ps = c.packs[req.Args[0]]
	}
	// The pack's version first, before its connection and pin are read: a
	// start probe still running in the background, or the one re-read of a
	// failed probe, may move a pin on an unknown version (moveUnknownPins),
	// and the request must be decided on the moved pin, not refused for
	// the old one.
	if ps != nil {
		c.versionBeforeCall(ps)
	}
	now := c.now()

	// Who is asking, in which tenant and profile. A tenant the caller does
	// not belong to is refused before anything else is looked at.
	cl, refusal, err := c.resolveCall(ctx, selectionOf(req), ps, au)
	if errors.Is(err, errSessionMismatch) {
		return nil, nil, err
	}
	if err != nil {
		c.logger.Printf("resolving the caller: %v", err)
		outcome(rec, resp, execlog.Deny, execlog.SourceGateway, "gateway error", wire.ExitGatewayError, "the gateway could not read its database; see core.log")
		rec.Error = errText(err)
		return nil, nil, nil
	}
	if refusal != nil {
		rec.TenantID, rec.PersonID = refusal.logTenant, refusal.personID
		c.logger.Printf("request refused: person %s, tenant %s: %s", orDash(refusal.personID), orDash(refusal.logTenant), refusal.reason)
		outcome(rec, resp, execlog.Deny, execlog.SourceGateway, refusal.reason, wire.ExitDenied, refusal.message)
		return nil, nil, nil
	}
	rec.TenantID, rec.PersonID = cl.tenant.ID, cl.person.ID

	// A scope that can no longer be used is refused before its command is
	// looked at.
	if len(cl.chain) > 0 {
		why := cl.scopeErr
		if why == "" {
			why = policy.ChainUsable(cl.chain, now)
		}
		if why != "" {
			outcome(rec, resp, execlog.Deny, execlog.SourceScope, "scope: "+why, wire.ExitDenied, "denied: "+why)
			return nil, cl, nil
		}
	}

	// Find the pack by command word.
	if len(req.Args) == 0 {
		outcome(rec, resp, execlog.Refused, execlog.SourceGrammar, "refused: no command", wire.ExitRefused, "no command given")
		return nil, cl, nil
	}
	if len(req.Args) > MaxArgs {
		outcome(rec, resp, execlog.Refused, execlog.SourceGrammar, "refused: too many arguments", wire.ExitRefused, fmt.Sprintf("more than %d arguments", MaxArgs))
		return nil, cl, nil
	}
	for name := range req.Hints {
		if !contains(pack.Hints, name) {
			outcome(rec, resp, execlog.Refused, execlog.SourceGrammar, "refused: unknown hint", wire.ExitRefused, fmt.Sprintf("unknown hint %q", name))
			return nil, cl, nil
		}
	}
	if ps == nil {
		outcome(rec, resp, execlog.Refused, execlog.SourceGrammar, "refused: unknown pack", wire.ExitRefused,
			fmt.Sprintf("no pack has the command word %q; the command words are: %s", req.Args[0], strings.Join(c.commandWords(), ", ")))
		return nil, cl, nil
	}
	rec.PackID = ps.pack.ID
	pv := ps.view()
	rec.GrammarID = ps.grammarIDs[pv.grammarFile]
	rec.Unverified = !pv.verified

	// The connection, before the command is parsed: it decides which
	// grammar applies.
	if cl.conn == nil && len(cl.candidates) == 0 {
		outcome(rec, resp, execlog.Deny, execlog.SourceGateway, "no connection", wire.ExitGatewayError, cl.connMsg)
		rec.Error = cl.connMsg
		return nil, cl, nil
	}
	rec.EnvironmentID = cl.environmentID()
	if cl.conn != nil {
		rec.ConnectionID = cl.conn.ID
	}
	if pv.grammar == nil {
		outcome(rec, resp, execlog.Refused, execlog.SourceGateway, "refused: no grammar", wire.ExitGatewayError, errText(pv.exeErr))
		rec.Error = errText(pv.exeErr)
		return nil, cl, nil
	}
	// Several connections in the environment, each on its own host
	// (host-target routing): the command's host picks one, before policy
	// and the whitelist, which are decided under that connection's pinned
	// version. routedHost is the host it was picked by.
	routedHost := ""
	if len(cl.candidates) > 0 {
		host, ok := c.routeByHost(ps, cl, req, rec, resp)
		if !ok {
			return nil, cl, nil
		}
		routedHost = host
	}
	rec.ConnectionID = cl.conn.ID
	g, file, verified := ps.grammarFor(cl.version)
	if cl.version != nil {
		rec.BackendVersionID = cl.version.ID
		rec.GrammarID, rec.Unverified = ps.grammarIDs[file], !verified
	}
	// The connection's settings that add flags (D140), checked against the
	// pack's declarations: a value the pack does not take was stored some
	// other way than the admin API, and nothing runs with it.
	settings, err := ps.pack.SettingFlags(cl.conn.Settings)
	if err != nil {
		msg := fmt.Sprintf("connection %s has settings pack %s does not take (%v); fix them with tg admin connection update %s --settings", cl.conn.Name, ps.pack.ID, err, cl.conn.Name)
		outcome(rec, resp, execlog.Refused, execlog.SourceGateway, "refused: connection settings", wire.ExitGatewayError, msg)
		rec.Error = msg
		return nil, cl, nil
	}

	// Parse, with the chosen connection's grammar. The backend will receive
	// only the rebuilt argument list.
	parsed, err := grammar.ParseWith(g, req.Args[1:], req.Hints, settings)
	if err != nil {
		var ref *grammar.Refusal
		if !errors.As(err, &ref) {
			outcome(rec, resp, execlog.Refused, execlog.SourceGateway, "refused: parser error", wire.ExitGatewayError, "the parser failed: "+err.Error())
			rec.Error = err.Error()
			return nil, cl, nil
		}
		rec.CommandPath = ref.Command
		// The raw input is never logged: only the reason code.
		outcome(rec, resp, execlog.Refused, execlog.SourceGrammar, "refused: "+ref.Reason, wire.ExitRefused, c.refusalMessages(ps, g, cl, ref)...)
		return nil, cl, nil
	}
	rec.CommandPath = parsed.Command
	rec.Operation, rec.Risk = parsed.Operation, parsed.Risk
	if parsed.Target != nil {
		rec.TargetKind, rec.Target = parsed.Target.Kind, parsed.Target.Value
	}
	rec.SecondaryTargetKind = parsed.SecondaryKind
	if parsed.Secondary != nil {
		rec.SecondaryTarget = parsed.Secondary.Value
	}
	c.logArguments(g, parsed, rec)
	// The attached files (D153): each placeholder matched to one file and
	// back, each file checked against its flag; refused like the grammar.
	files, why := checkFiles(g.FindCommand(parsed.Command), parsed, req.Files)
	if why != "" {
		outcome(rec, resp, execlog.Refused, execlog.SourceGrammar, "refused: file", wire.ExitRefused, "refused (file): "+why)
		return nil, cl, nil
	}
	c.logFiles(g, parsed, files, rec)
	rec.RequestHash = requestHash(ps.pack.ID, parsed, hashedFiles(files))
	what := ps.pack.Command + " " + parsed.Command

	// A routed command must name, under the chosen connection's own
	// grammar, the host it was routed by: a command is never parsed with
	// one grammar and run under another version's unchecked.
	if routedHost != "" {
		if why := routeDisagrees(ps.pack, cl.conn, parsed, routedHost); why != "" {
			outcome(rec, resp, execlog.Deny, execlog.SourceGateway, "connection_host: "+why, wire.ExitDenied, "denied: "+why)
			return nil, cl, nil
		}
	}

	// The write class (D146), whatever the policy says: a read passes; a
	// write only with its pack's writes on, under no scope token and not in
	// a container; execute and deploy are refused by the read-only rule.
	if c.writeClass(ps, cl, parsed, rec, resp, what) {
		return nil, cl, nil
	}
	// A write's project path may not start with the connection's own host
	// name, which glab reads as the host.
	if parsed.Operation == policy.OperationWrite {
		if why := writeHostSegment(g.FindCommand(parsed.Command), cl.conn, parsed, what); why != "" {
			outcome(rec, resp, execlog.Deny, execlog.SourceGateway, "connection_host: a write's project starts with the connection's host", wire.ExitDenied, "denied: "+why)
			return nil, cl, nil
		}
	}

	// A command whose normal output holds a credential stays disabled,
	// whatever the tenant's switch says (threat model B5).
	if cmd := g.FindCommand(parsed.Command); cmd != nil && cmd.ExposesCredentials {
		outcome(rec, resp, execlog.Deny, execlog.SourceCommandSetting, "command_setting: "+ps.pack.ID+" "+parsed.Command+" exposes credentials", wire.ExitDenied,
			fmt.Sprintf("denied: %s prints a credential in its normal output, so it cannot be enabled", what))
		return nil, cl, nil
	}

	// The tenant's switch for the command in the request's environment
	// (D142).
	cl.switched = true
	if ok, reason, msg := commandUsable(cl, ps, parsed.Command, parsed.Operation, cl.environmentID()); !ok {
		outcome(rec, resp, execlog.Deny, execlog.SourceCommandSetting, reason, wire.ExitDenied, msg)
		return nil, cl, nil
	}

	// Policy, then the whitelist, with the resolved target.
	cmd := g.FindCommand(parsed.Command)
	pr := c.policyRequest(cl, ps, cmd, parsed)
	d := c.eval.Decide(cl.layers, pr)
	rec.PolicyVersionID, rec.RuleID, rec.WhitelistEntryID = d.PolicyVersionID, d.RuleID, d.WhitelistEntryID
	rec.SecondaryWhitelistEntryID = d.SecondaryWhitelistEntryID
	cl.ruleLayer = d.RuleLayer
	if !d.Allow {
		msgs := []string{"denied: " + d.Reason}
		if d.Source == policy.SourcePolicy && d.RuleID == "" && cl.layers.Platform != nil && d.PolicyVersionID == cl.layers.Platform.VersionID {
			if hint := platformRuleHint(cl, ps.pack.ID); hint != "" {
				msgs = append(msgs, hint)
			}
		}
		outcome(rec, resp, execlog.Deny, d.Source, d.Reason, wire.ExitDenied, msgs...)
		return nil, cl, nil
	}
	// A pack whose connection's host is a target (twg's site):
	// the backend is pointed at the connection's host (TWG_SITE), so a
	// command on another target of that kind, even a whitelisted one, is
	// denied rather than sent with a host it was not checked against.
	if why := hostTargetMismatch(ps.pack, cl.conn, parsed); why != "" {
		outcome(rec, resp, execlog.Deny, execlog.SourceGateway, "connection_host: "+why, wire.ExitDenied, "denied: "+why)
		return nil, cl, nil
	}

	// The scope, and the scopes above it: commands, targets, environment
	// and the budget.
	reason := d.Reason
	if len(cl.chain) > 0 {
		sd := policy.CheckScopes(cl.chain, pr, policy.HasEnvironments(ps.pack), now)
		switch {
		case sd.Limited:
			outcome(rec, resp, execlog.Limited, execlog.SourceScope, "scope: "+sd.Reason, wire.ExitLimited, "limit reached: "+sd.Reason)
			return nil, cl, nil
		case !sd.Allow:
			outcome(rec, resp, execlog.Deny, execlog.SourceScope, "scope: "+sd.Reason, wire.ExitDenied, "denied: "+sd.Reason)
			return nil, cl, nil
		}
		reason += "; " + sd.Reason
	}

	// The argument constraints of every matching allow rule, applied to the
	// parsed command; the backend arguments are rebuilt from the result, so
	// what runs is what was checked.
	if den := policy.ApplyConstraints(cmd, parsed, d.Constraints); den != nil {
		rec.RuleID, rec.PolicyVersionID = den.RuleID, den.VersionID
		cl.ruleLayer = den.Layer
		outcome(rec, resp, execlog.Deny, execlog.SourcePolicy, den.Reason, wire.ExitDenied, "denied: "+den.Reason)
		return nil, cl, nil
	}
	// The backend must act on the targets that were checked. A rule may not
	// constrain a value that names a target (refused when it is written),
	// but one stored before that value became a target (a --space limit
	// written before D56) could still fix or fill it: that denies.
	if why := targetsUnchanged(cmd, parsed); why != "" {
		reason := "argument_constraint: " + why
		outcome(rec, resp, execlog.Deny, execlog.SourcePolicy, reason, wire.ExitDenied, "denied: "+reason)
		return nil, cl, nil
	}
	c.logArguments(g, parsed, rec)
	// The files again, against the values the arguments were rebuilt from
	// (a rule may forbid a file flag, never set one).
	if files, why = checkFiles(cmd, parsed, req.Files); why != "" {
		outcome(rec, resp, execlog.Refused, execlog.SourceGrammar, "refused: file", wire.ExitRefused, "refused (file): "+why)
		return nil, cl, nil
	}
	c.logFiles(g, parsed, files, rec)
	rec.RequestHash = requestHash(ps.pack.ID, parsed, hashedFiles(files))

	// Limits: the strictest of the pack's and every matching rule's. Rate
	// limits are checked here without counting; the executor counts.
	eff, err := policy.EffectiveLimits(ps.pack.Limits, d.Limits)
	if err != nil {
		outcome(rec, resp, execlog.Deny, execlog.SourcePolicy, "limits: "+err.Error(), wire.ExitDenied, "denied: "+err.Error())
		return nil, cl, nil
	}
	if eff.Tighter {
		rec.EffectiveLimits, _ = json.Marshal(eff)
	}
	if why := c.limits.rateExceeded(eff.Rates, cl.tenant.ID, cl.person.ID, now); why != "" {
		outcome(rec, resp, execlog.Limited, execlog.SourceLimit, why, wire.ExitLimited, "limit reached: "+why+"; try again later")
		return nil, cl, nil
	}
	rec.Decision, rec.DecisionSource, rec.DecisionReason = execlog.Allow, d.Source, reason

	// Approval (D153): policy granted the write only with a person's
	// approval. A dry run (a flag the pack marks side_effect_free) is exempt
	// and logged as one. decide writes nothing: the plan carries the need,
	// and execute looks for an approved request or makes a pending one.
	var need *approvalNeed
	rec.DryRun = sideEffectFree(cmd, parsed)
	if d.Approval && !rec.DryRun {
		need = &approvalNeed{ruleID: d.ApprovalRuleID, versionID: d.ApprovalPolicyVersionID}
	}

	// Things the gateway itself needs before it can run anything: in docker
	// mode a pack and command a core in a container can run, then the
	// backend version the connection pins.
	if why := c.containerRefusal(ps.pack, cmd); why != "" {
		gatewayError(rec, resp, why)
		return nil, cl, nil
	}
	exe, lead, msg := c.backendFor(ps, cl)
	if msg != "" {
		gatewayError(rec, resp, msg)
		return nil, cl, nil
	}
	if ps.pack.Adapter == pack.AdapterMCP {
		// An MCP server is started from the install folder config.yaml
		// names (a host pin) or from its tool store version's folder.
		// A pack that takes the connection's address never starts without
		// one.
		if _, err := upstreamValue(ps.pack, cl.conn); err != nil {
			gatewayError(rec, resp, err.Error())
			return nil, cl, nil
		}
		return &plan{ps: ps, cl: cl, parsed: parsed, conn: cl.conn, exe: exe, argv: parsed.BackendArgs, limits: eff, cmd: cmd, approval: need, files: files}, cl, nil
	}
	// A CLI pack that takes the connection's address (gcx's GRAFANA_SERVER,
	// rd's RD_URL) never runs without a valid one: the backend would fall
	// back to its own configuration or stop with a less clear message.
	if _, err := upstreamValue(ps.pack, cl.conn); err != nil {
		gatewayError(rec, resp, err.Error())
		return nil, cl, nil
	}
	// The program's own leading arguments (an entry script, D55), then the
	// rebuilt arguments. A command line longer than Windows allows is
	// refused here, before anything is counted.
	argv := append(append([]string(nil), lead...), parsed.BackendArgs...)
	if n := runner.CommandLineLength(exe, argv); n > runner.MaxCommandLine {
		gatewayError(rec, resp, fmt.Sprintf("the command line would be %d characters, above the limit of %d; shorten the values", n, runner.MaxCommandLine))
		return nil, cl, nil
	}
	return &plan{ps: ps, cl: cl, parsed: parsed, conn: cl.conn, exe: exe, argv: argv, limits: eff, cmd: cmd, approval: need, files: files}, cl, nil
}

// commandUsable checks the tenant's command switch for a request in
// environment envID ("" for none) and the command's review state. A command
// is usable only when the switch is on there (policy.CommandSwitch: the
// environment's row, else the row for every environment, else off; D142)
// and it has not changed since it was reviewed. Review is checked after the
// switch whichever row decided: an environment row never skips it.
//
// The reason names the deciding row by id; the person's message names the
// environment by label and the command that enables it there.
//
// op is the operation of the command as it will run (the parsed request's,
// or the grammar's for help and the catalog). When the catalog row says
// otherwise (one grammar of the pack has the path as a read, another as a
// write: the loader refuses that but a row may date
// from before), the command is refused: review, the write's reason and the
// enable rules saw the row's operation, not this one (D146).
func commandUsable(cl *call, ps *packState, path, op, envID string) (bool, string, string) {
	what := ps.pack.Command + " " + path
	if on, by := policy.CommandSwitch(cl.settings[path], envID); !on {
		row := "no setting"
		switch by {
		case policy.SwitchEnvironment:
			row = "setting for environment " + envID
		case policy.SwitchEvery:
			row = "setting for every environment"
		}
		reason := "command_setting: " + ps.pack.ID + " " + path + " is not enabled (" + row + ")"
		if envID == "" {
			return false, reason, fmt.Sprintf("denied: %s is not enabled in tenant %q; a tenant administrator enables it with: tg admin command enable %s %s --reason \"<why>\"",
				what, cl.tenant.Name, ps.pack.ID, path)
		}
		label := envID
		if envID == cl.envID && cl.envLabel != "" {
			label = cl.envLabel
		}
		return false, reason, fmt.Sprintf("denied: %s is not enabled in tenant %q in environment %s; a tenant administrator enables it there with: tg admin command enable %s %s --env %s --reason \"<why>\"",
			what, cl.tenant.Name, label, ps.pack.ID, path, label)
	}
	if st := cl.review[path]; st != storage.ReviewReviewed {
		if st == "" {
			st = storage.ReviewNew
		}
		return false, "command_setting: " + ps.pack.ID + " " + path + " is " + st + ", not reviewed",
			fmt.Sprintf("denied: %s is %s in the catalog and must be reviewed again before it runs; a platform administrator reviews it with: tg admin command review %s %s --reason \"<why>\"",
				what, st, ps.pack.ID, path)
	}
	if rowOp, ok := cl.operations[path]; ok && rowOp != op {
		return false, "command_setting: " + ps.pack.ID + " " + path + " is a " + op + " here but a " + rowOp + " in the catalog",
			fmt.Sprintf("denied: %s is a %s under this connection's grammar but a %s in the catalog, which is what was reviewed and enabled; a platform administrator reviews it again with: tg admin command review %s %s --reason \"<why>\"",
				what, op, rowOp, ps.pack.ID, path)
	}
	return true, "", ""
}

// policyRequest builds what the evaluator decides.
func (c *Core) policyRequest(cl *call, ps *packState, cmd *pack.Command, parsed *grammar.Request) *policy.Request {
	pr := &policy.Request{TenantID: cl.tenant.ID, PersonID: cl.person.ID, Pack: ps.pack.ID}
	if cl.profile != nil {
		pr.Profile = &policy.Profile{ID: cl.profile.ID, Name: cl.profile.Name, Owner: cl.profile.TenantID}
	}
	if cl.version != nil {
		pr.BackendVersion = cl.version.Version
	}
	pr.EnvironmentID = cl.environmentID()
	// D144: a write in a production environment needs an allow rule that
	// names it. The flag is looked up by the request's environment; one the
	// call does not know counts as production (fail closed).
	if pr.EnvironmentID != "" {
		prod, known := cl.envProduction[pr.EnvironmentID]
		pr.EnvironmentProduction = prod || !known
	}
	if cmd != nil {
		pr.Command, pr.Operation = cmd.Path, cmd.Operation
		pr.HasTarget = len(cmd.Target.From) > 0
		pr.SecondaryKind = cmd.SecondaryKind()
	}
	if parsed != nil {
		// The operation picks the whitelist entries that count (D146).
		pr.Operation = parsed.Operation
		pr.Command, pr.Target = parsed.Command, parsed.Target
		pr.SecondaryKind, pr.Secondary = parsed.SecondaryKind, parsed.Secondary
	}
	return pr
}

// hostTargetMismatch reports why a request's target is not its
// connection's host, for a pack whose connection.host.target names the
// target's kind (twg's site), or "" when it is (case aside, as host names
// are) or the pack or command has no such target. The pack sets its host
// variable from the connection (TWG_SITE), so the site the whitelist
// checked must be the one the backend is pointed at.
func hostTargetMismatch(p *pack.Pack, conn *storage.Connection, parsed *grammar.Request) string {
	kind := p.Connection.Host.Target
	if kind == "" || conn == nil || parsed.Target == nil || parsed.Target.Kind != kind {
		return ""
	}
	if strings.EqualFold(parsed.Target.Value, conn.UpstreamURL) {
		return ""
	}
	return fmt.Sprintf("%s %s is not the %s of connection %s (%s); %s runs only on its connection's %s",
		kind, parsed.Target.Value, kind, conn.Name, conn.UpstreamURL, p.Command, kind)
}

// targetsUnchanged works out the request's targets again from the values
// the backend arguments were rebuilt from, and reports why they differ from
// the ones policy, the whitelists and the scope checked, or "" when they
// are the same.
func targetsUnchanged(cmd *pack.Command, parsed *grammar.Request) string {
	if cmd == nil {
		return ""
	}
	p, s, err := grammar.Targets(cmd, parsed.Values, parsed.Arguments)
	if err != nil {
		return "after the rules' constraints the targets cannot be worked out (" + err.Error() + "), so the request is denied"
	}
	same := func(a, b *grammar.Target) bool {
		if a == nil || b == nil {
			return a == nil && b == nil
		}
		return a.Kind == b.Kind && a.Value == b.Value
	}
	if !same(p, parsed.Target) || !same(s, parsed.Secondary) {
		return "a rule's constraint sets a value that names a target, so the backend would act on a target that was not checked; the request is denied"
	}
	return ""
}

// grammarFor chooses the grammar for the backend version a connection pins.
// Today a pack has exactly one grammar, so this returns it; version
// selection fills in the choice without changing the order of the
// pipeline. With no pin it returns the grammar chosen at start.
func (ps *packState) grammarFor(v *storage.BackendVersion) (*pack.Grammar, string, bool) {
	pv := ps.view()
	if v == nil {
		return pv.grammar, pv.grammarFile, pv.verified
	}
	ref, verified, err := ps.pack.GrammarFor(v.Version)
	if err != nil || ref.Grammar == nil {
		return pv.grammar, pv.grammarFile, pv.verified
	}
	return ref.Grammar, ref.File, verified
}

// versionBeforeCall reads a CLI pack's host version, before decide reads
// the caller's connection, when a probe is due anyway: the pack's start
// probe is still pending (waited for, or run now if no worker has started
// it), or its last probe failed and the one re-read is not spent (probeLate). Either may move connections pinned to an unknown version, so
// the call is resolved on the moved pin. A pack nobody uses (unprobed, not
// pending) is not probed here: only a run on a host pin does that
// (backendFor).
func (c *Core) versionBeforeCall(ps *packState) {
	if ps.pack.Adapter != pack.AdapterCLI {
		return
	}
	v := ps.view()
	if ps.pending.Load() || (v.probeErr != "" && v.exeErr == nil && !ps.retried.Load()) {
		c.probeLate(context.Background(), ps)
	}
}

// grammarNow is grammarFor for help, the catalog and describe: with no pin,
// a pack whose host version picks its grammar (several grammars) first
// waits for its start probe (awaitVersion), so the grammar shown is the
// one the version picks, not the one chosen before it was read. A pin, or
// a pack with one grammar, needs no version and never waits.
func (c *Core) grammarNow(ps *packState, v *storage.BackendVersion) (*pack.Grammar, string, bool) {
	if v == nil && len(ps.pack.Grammars) > 1 {
		c.awaitVersion(ps)
	}
	return ps.grammarFor(v)
}

// run takes a slot under the pack's concurrency limit and runs the backend.
//
// Before the backend starts: the pack's own slot (waiting up to the queue
// wait), the working folder, then the call is counted, all or nothing,
// against every rule rate and concurrency limit, then, for a scope token,
// against the scope's budget in one atomic statement, so concurrent calls
// never overspend it. A call stopped at a limit is decision limited (exit
// 122), or deny for a scope revoked or expired in the meantime. Only calls
// whose backend starts stay counted: one stopped at the budget gives its rate
// hits back, and one whose backend cannot start gives back both.
func (c *Core) run(ctx context.Context, pl *plan, rec *execlog.Record, resp *wire.ExecResponse) time.Duration {
	// A plan that needs approval runs only here, with the approval execute
	// found (D153); never through an MCP server or the shared runs (a write
	// is neither), and never without one (onboarding, any other caller).
	if pl.approval != nil && (pl.approvalID == "" || pl.ps.pack.Adapter == pack.AdapterMCP || (pl.cmd != nil && pl.cmd.CacheSeconds > 0)) {
		gatewayError(rec, resp, "the request needs a person's approval, and this run has none to use")
		return 0
	}
	if pl.ps.pack.Adapter == pack.AdapterMCP {
		return c.runMCP(ctx, pl, rec, resp)
	}
	// A request with files (D153) never shares a run or a cached result:
	// its files exist only in its own run's folder.
	if pl.cmd != nil && pl.cmd.CacheSeconds > 0 && len(pl.files) == 0 {
		return c.runShared(ctx, pl, rec, resp)
	}
	ps := pl.ps
	limits := pl.limits
	if !c.takeSlot(ctx, ps) {
		outcome(rec, resp, execlog.Limited, execlog.SourceLimit, fmt.Sprintf("concurrency limit of %d reached", ps.pack.Limits.Concurrency), wire.ExitLimited,
			fmt.Sprintf("limit reached: %d %s commands are already running; try again shortly", ps.pack.Limits.Concurrency, ps.pack.Command))
		return 0
	}
	defer func() { <-ps.slots }()

	// Run in an empty folder of its own.
	dir, err := os.MkdirTemp(c.workDir, "run-")
	if err != nil {
		rec.Error = err.Error()
		resp.ExitCode = wire.ExitGatewayError
		resp.Messages = append(resp.Messages, "could not create a working folder: "+err.Error())
		return 0
	}
	defer func() {
		if err := state.RemoveTree(dir, c.workDir); err != nil {
			c.logger.Printf("removing %s: %v", dir, err)
		}
	}()
	// The files (D153): each one the backend reads written into the run's
	// folder, and every placeholder replaced by its file's path there.
	argv := pl.argv
	if len(pl.files) > 0 {
		lead := len(pl.argv) - len(pl.parsed.BackendArgs)
		if lead < 0 {
			lead = 0
		}
		placed, err := placeFiles(dir, pl.argv, lead, pl.files)
		if err != nil {
			c.logger.Printf("placing the files of %s: %v", rec.ID, err)
			gatewayError(rec, resp, "the gateway could not put the request's files in the run's folder; see core.log")
			return 0
		}
		if n := runner.CommandLineLength(pl.exe, placed); n > runner.MaxCommandLine {
			gatewayError(rec, resp, fmt.Sprintf("the command line would be %d characters with the files' paths, above the limit of %d; shorten the values", n, runner.MaxCommandLine))
			return 0
		}
		argv = placed
	}
	// The environment, with the connection's secrets for a pack that takes
	// them: read before anything is counted, so a missing secret spends
	// nothing.
	runEnv, err := c.runEnv(ctx, ps, pl.conn, dir, pl.exe)
	if err != nil {
		gatewayError(rec, resp, errText(err))
		return 0
	}

	// Count the call: every rule rate and concurrency limit, all or
	// nothing, then the scope's budget. A call stopped at the budget, or
	// whose backend does not start, is given back to both.
	at := c.now()
	release, why := c.limits.take(limits, pl.cl.tenant.ID, pl.cl.person.ID, at)
	if why != "" {
		outcome(rec, resp, execlog.Limited, execlog.SourceLimit, why, wire.ExitLimited, "limit reached: "+why+"; try again later")
		return 0
	}
	defer release()
	scoped := len(pl.cl.chain) > 0
	if scoped && !c.useScopeCall(ctx, pl.cl, rec, resp) {
		c.limits.giveBack(limits, pl.cl.tenant.ID, pl.cl.person.ID, at)
		return 0
	}
	// Use the approval (D153): one atomic UPDATE, approved to used before
	// its deadline, so one approval allows one run. One used or expired in
	// the meantime makes this a new pending request (exit 125).
	if pl.approval != nil {
		ok, err := c.useApproval(ctx, pl, rec)
		if err != nil || !ok {
			c.limits.giveBack(limits, pl.cl.tenant.ID, pl.cl.person.ID, at)
			if scoped {
				c.returnScopeCall(pl.cl)
			}
			if err != nil {
				c.logger.Printf("using approval %s: %v", pl.approvalID, err)
				gatewayError(rec, resp, "the gateway could not use the approval; see core.log")
				return 0
			}
			c.approvalStep(ctx, pl, rec, resp, false)
			return 0
		}
		rec.ApprovalID = pl.approvalID
	}
	res, err := runner.Run(ctx, runner.Spec{
		Path:      pl.exe,
		Args:      argv,
		Env:       runEnv,
		Dir:       dir,
		Timeout:   time.Duration(limits.TimeoutSeconds) * time.Second,
		MaxOutput: limits.MaxOutputBytes,
	})
	if err != nil {
		// The backend never started: nothing ran, so nothing is spent.
		c.limits.giveBack(limits, pl.cl.tenant.ID, pl.cl.person.ID, at)
		if scoped {
			c.returnScopeCall(pl.cl)
		}
		if rec.ApprovalID != "" {
			// Nothing ran: the approval goes back to approved for a rerun.
			c.returnApproval(pl, rec)
			rec.ApprovalID = ""
		}
		rec.Error = err.Error()
		resp.ExitCode = wire.ExitGatewayError
		resp.Messages = append(resp.Messages, fmt.Sprintf("could not start %s: %v", ps.pack.Command, err))
		return 0
	}
	c.applyResult(res, limits, ps, rec, resp)
	// The files the backend wrote, read back before the run's folder goes.
	readOutputs(dir, pl.files, limits.MaxOutputBytes, rec, resp)
	c.writeAfterRun(pl, res, rec, resp)
	return res.Duration
}

// applyResult fills the record and response from a backend run that
// started: its output, status and exit code.
func (c *Core) applyResult(res *runner.Result, limits *policy.Effective, ps *packState, rec *execlog.Record, resp *wire.ExecResponse) {
	resp.Stdout, resp.Stderr = res.Stdout, res.Stderr
	rec.ResultBytes = int64(len(res.Stdout) + len(res.Stderr))
	switch {
	case res.Overflow:
		rec.Status, rec.Truncated = execlog.StatusOutputLimit, true
		resp.ExitCode = wire.ExitLimited
		resp.Messages = append(resp.Messages, fmt.Sprintf("output cut at %d bytes, the limit for %s; the backend was stopped", limits.MaxOutputBytes, ps.pack.Command))
	case res.TimedOut:
		rec.Status, rec.Truncated = execlog.StatusTimeout, true
		resp.ExitCode = wire.ExitLimited
		resp.Messages = append(resp.Messages, fmt.Sprintf("%s did not finish within %ds and was stopped; the output so far is shown", ps.pack.Command, limits.TimeoutSeconds))
	case res.Canceled:
		rec.Status, rec.Truncated = execlog.StatusCanceled, true
		rec.Error = "the client went away"
		resp.ExitCode = wire.ExitGatewayError
	case res.ExitCode < 0:
		rec.Status = execlog.StatusBackendError
		rec.Error = "the backend ended without an exit code"
		resp.ExitCode = wire.ExitGatewayError
		resp.Messages = append(resp.Messages, rec.Error)
	case res.ExitCode != 0:
		rec.Status = execlog.StatusBackendError
		resp.ExitCode = res.ExitCode
	default:
		rec.Status = execlog.StatusOK
		resp.ExitCode = 0
	}
}

// backendFor returns the program to run for the backend version the chosen
// connection pins, and the arguments that go before the rebuilt ones (the
// host CLI's entry script, D55). When the request cannot run it returns a
// message for the caller instead, which says what to do.
func (c *Core) backendFor(ps *packState, cl *call) (string, []string, string) {
	word := ps.pack.Command
	conn := cl.conn
	v := cl.version
	if v == nil {
		return "", nil, fmt.Sprintf("connection %s pins no backend version; pin one with: tg admin connection update %s --backend-version <id> --reason \"<why>\" (tg admin pack list shows the versions)", conn.Name, conn.ID)
	}
	exe := ""
	var lead []string
	switch v.Origin {
	case storage.OriginHost:
		ctx := context.Background()
		if ps.view().exeErr != nil {
			// A CLI installed after the core started: PATH is read again
			// before refusing (at most every pathReadEvery per pack).
			c.pathAgain(ctx, ps)
		}
		if pv := ps.view(); pv.exeErr != nil {
			return "", nil, fmt.Sprintf("cannot run %s: %s", word, errText(pv.exeErr))
		}
		// A CLI whose start probe still runs in the background (waited
		// for, or run now if no worker has started it), one not probed at
		// start (no connection used it then), or one whose probe
		// failed (read again once).
		c.probeLate(ctx, ps)
		pv := ps.view()
		if pv.probeErr != "" {
			return "", nil, fmt.Sprintf("connection %s pins %s %s, but the version of %s on this machine could not be read (%s), and nothing runs on an unknown version; check that %s %s answers, then add or update a connection of %s (which reads it again) or restart the core with tg core stop",
				conn.Name, word, v.Version, pv.exe, pv.probeErr, filepath.Base(pv.exe), strings.Join(ps.pack.Executable.Version.Args, " "), ps.pack.ID)
		}
		if v.Version != pv.version || v.ID != pv.hostVersionID {
			return "", nil, fmt.Sprintf("connection %s pins %s %s, but the host has %s %s; move the pin with: tg admin connection update %s --backend-version <id> --reason \"<why>\" (tg admin pack list shows the versions)",
				conn.Name, word, v.Version, word, pv.version, conn.ID)
		}
		exe, lead = pv.exe, pv.exeArgs
	default:
		// A tool store version: installed, its executable checked
		// against the hash taken at install when the core started.
		if v.Status != storage.VersionInstalled || v.InstallPath == "" {
			why := ""
			if v.StatusReason != "" {
				why = " (" + v.StatusReason + ")"
			}
			return "", nil, fmt.Sprintf("connection %s pins %s %s, which is %s%s, not installed; run tg tools sync, or move the pin with: tg admin connection update %s --backend-version <id> --reason \"<why>\" (tg tools list shows the versions)",
				conn.Name, word, v.Version, v.Status, why, conn.ID)
		}
		if ps.storeErr != nil {
			return "", nil, fmt.Sprintf("cannot run %s %s: %s", word, v.Version, errText(ps.storeErr))
		}
		exe = v.InstallPath
	}
	if conn.RequireExactGrammar {
		if _, verified, err := ps.pack.GrammarFor(v.Version); err != nil || !verified {
			return "", nil, fmt.Sprintf("connection %s requires a grammar that covers %s %s, and the pack has none", conn.Name, word, v.Version)
		}
	}
	return exe, lead, ""
}

// takeSlot waits up to the configured queue wait for a free slot.
func (c *Core) takeSlot(ctx context.Context, ps *packState) bool {
	select {
	case ps.slots <- struct{}{}:
		return true
	default:
	}
	if c.cfg.Wait <= 0 {
		return false
	}
	t := time.NewTimer(c.cfg.Wait)
	defer t.Stop()
	select {
	case ps.slots <- struct{}{}:
		return true
	case <-t.C:
		return false
	case <-ctx.Done():
		return false
	}
}

// freeFormPositions are the positions of the free-form values in the
// rebuilt argument list, which the execution record keeps so the
// OpenTelemetry export can ship them as a length and an HMAC, never as text
// (D106). When the grammar cannot say (which a request that parsed should
// never meet), every position counts as free-form, so nothing is shipped as
// text by mistake.
func (c *Core) freeFormPositions(g *pack.Grammar, parsed *grammar.Request) []int {
	pos, err := grammar.FreeFormPositions(g.FindCommand(parsed.Command), parsed)
	if err == nil {
		return pos
	}
	c.logger.Printf("the free-form arguments of %s cannot be worked out (%v); every argument counts as free-form", parsed.Command, err)
	all := make([]int, len(parsed.BackendArgs))
	for i := range all {
		all[i] = i
	}
	return all
}

// hashedFile is a file attached to a request, as requestHash covers it
// (D153): its index, flag, SHA-256, size and display name, never its path
// (a file's path is a random run folder). An output file has no SHA-256 or
// size here (hashedFiles).
type hashedFile struct {
	Index  int    `json:"index"`
	Flag   string `json:"flag"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
	Name   string `json:"name"`
}

// requestHash is a hash of the typed request: pack, command, target and the
// rebuilt argument list (content values in full), and the attached files
// when there are any. An approval binds it (D153). With no files the hash
// is what it was before files existed.
func requestHash(packID string, r *grammar.Request, files []hashedFile) string {
	return hashOf(requestDoc(packID, r, files))
}

// hashedRequest is the document requestHash hashes. An approval keeps it, as
// hashed, so the person reads the very arguments the binding covers (D153).
type hashedRequest struct {
	Pack    string          `json:"pack"`
	Command string          `json:"command"`
	Target  *grammar.Target `json:"target"`
	Args    []string        `json:"args"`
	Files   []hashedFile    `json:"files,omitempty"`
}

// requestDoc is the JSON requestHash hashes.
func requestDoc(packID string, r *grammar.Request, files []hashedFile) []byte {
	data, _ := json.Marshal(hashedRequest{packID, r.Command, r.Target, r.BackendArgs, files})
	return data
}

// hashOf is "sha256:" and the hex SHA-256 of data.
func hashOf(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// allowedCommand reports whether the caller may use a command: it is a read,
// or a write the write class lets through (its pack's writes on, no scope
// token, not in a container: writeRefusal, as decide checks it), the
// tenant enabled it, it is reviewed, and every policy layer allows it for
// some target, a write by exact allow rules (D58: help and the catalog say
// what exec would).
func (c *Core) allowedCommand(cl *call, ps *packState, cmd *pack.Command) bool {
	switch {
	case cmd.ExposesCredentials:
		return false
	case cmd.Operation == policy.OperationRead:
	case cmd.Operation == policy.OperationWrite:
		if c.writeRefusal(ps, cl) != "" {
			return false
		}
	default:
		return false
	}
	envID := cl.environmentID()
	if ok, _, _ := commandUsable(cl, ps, cmd.Path, cmd.Operation, envID); !ok {
		return false
	}
	// Under a scope, every scope of the chain must allow it too.
	if len(cl.chain) > 0 {
		if cl.scopeErr != "" || policy.ChainUsable(cl.chain, c.now()) != "" || policy.ChainEnvironmentRefusal(cl.chain) != "" {
			return false
		}
		for _, s := range cl.chain {
			if !policy.ScopeAllowsCommand(s, ps.pack.ID, cmd.Path) {
				return false
			}
			// The scope's environments, as CheckScopes holds a request
			// to them (D58: the caller's catalog lists only what would run).
			if policy.ScopeEnvironmentRefusal(s, envID, policy.HasEnvironments(ps.pack)) != "" {
				return false
			}
		}
	}
	return c.eval.AllowsCommand(cl.layers, c.policyRequest(cl, ps, cmd, nil))
}

// refusalMessages turns a grammar refusal into lines for the caller. What a
// command accepts is listed only for commands the caller may use, and an
// unknown command lists only the commands the caller may use.
func (c *Core) refusalMessages(ps *packState, g *pack.Grammar, cl *call, ref *grammar.Refusal) []string {
	msgs := []string{fmt.Sprintf("refused (%s): %s", ref.Reason, ref.Message)}
	if ref.Command == "" {
		msgs = append(msgs, c.allowedLine(ps, g, cl))
		return msgs
	}
	cmd := g.FindCommand(ref.Command)
	if cmd == nil || !c.allowedCommand(cl, ps, cmd) || ref.Accepts == nil {
		return msgs
	}
	if ref.PrimaryMissing {
		if line := c.whitelistedTargetsLine(ps, cmd, cl); line != "" {
			msgs = append(msgs, line)
		}
	}
	if len(ref.Accepts.Arguments) > 0 {
		msgs = append(msgs, fmt.Sprintf("%s takes arguments: %s", ref.Command, strings.Join(ref.Accepts.Arguments, " ")))
	}
	if len(ref.Accepts.Flags) > 0 {
		msgs = append(msgs, fmt.Sprintf("%s accepts flags: %s", ref.Command, strings.Join(ref.Accepts.Flags, "; ")))
	}
	return msgs
}

// whitelistedTargetsLine names, for a command refused because its required
// target is missing (target_missing), the targets of that kind the caller
// could give in the request's environment: "give -o (--target-org)...,
// one of: a@b.c, d@e.f", at most maxListed of them, then how many more.
// Every pack, not only sf. It lists only what the caller may read and use:
// the tenant whitelist's entries that apply to the caller (the tenant
// layer, and the profile layer for a profile of the tenant; never the
// platform's, which only platform administrators read), in the request's
// environment, kept only when every layer's whitelist covers them
// (WhitelistCovers: the platform's ceiling and a platform profile narrow
// the list without being shown), and, for a scope token, narrowed to the
// scope's own target patterns (an entry wider than the scope is shown as
// the scope's pattern). "" when there is none to name.
func (c *Core) whitelistedTargetsLine(ps *packState, cmd *pack.Command, cl *call) string {
	kind := ""
	for _, src := range cmd.Target.From {
		if kind = sourceKind(cmd, src); kind != "" {
			break
		}
	}
	tenant := cl.layers.Tenant
	if kind == "" || tenant == nil {
		return ""
	}
	pr := c.policyRequest(cl, ps, cmd, nil)
	if policy.ChainEnvironmentRefusal(cl.chain) != "" {
		return ""
	}
	for _, s := range cl.chain {
		if policy.ScopeEnvironmentRefusal(s, pr.EnvironmentID, policy.HasEnvironments(ps.pack)) != "" {
			return ""
		}
	}
	layers := []string{policy.LayerTenant}
	if cl.profile != nil && cl.profile.TenantID == cl.tenant.ID {
		layers = append(layers, policy.LayerProfile)
	}
	seen := map[string]bool{}
	var pats []string
	for _, e := range tenant.Whitelist {
		if e.Pack != ps.pack.ID || e.TargetKind != kind || e.Parent != "" || seen[e.Pattern] || !e.InEnvironment(pr.EnvironmentID) || !e.Grants(pr.Operation) {
			continue
		}
		applies := false
		for _, layer := range layers {
			applies = applies || policy.AppliesTo(layer, e.SubjectKind, e.SubjectID, pr)
		}
		if !applies || policy.WhitelistCovers(cl.layers, pr, kind, e.Pattern) != "" {
			continue
		}
		seen[e.Pattern] = true
		pats = append(pats, e.Pattern)
	}
	for _, s := range cl.chain {
		if !policy.ScopeNarrowsTargets(s, ps.pack.ID) {
			continue
		}
		in := map[string]bool{}
		var narrowed []string
		for _, p := range pats {
			for _, q := range policy.ScopeTargets(s, ps.pack.ID, kind) {
				keep := ""
				switch {
				case policy.TargetPatternCovers(kind, q, p):
					keep = p
				case policy.TargetPatternCovers(kind, p, q):
					keep = q
				}
				if keep != "" && !in[keep] {
					in[keep] = true
					narrowed = append(narrowed, keep)
				}
			}
		}
		pats = narrowed
	}
	if len(pats) == 0 {
		return ""
	}
	sort.Strings(pats)
	where := ""
	if cl.envLabel != "" {
		where = " in environment " + cl.envLabel
	}
	return fmt.Sprintf("give %s, one of the %s targets your whitelist allows%s: %s", targetHow(cmd, kind), kind, where, cappedList(pats))
}

// targetHow says how a command is given a target of a kind, for
// whitelistedTargetsLine: its first flag source of that kind ("-o
// (--target-org)"), else its first argument source ("argument name"),
// else the kind.
func targetHow(cmd *pack.Command, kind string) string {
	for _, src := range cmd.Target.From {
		k, name, _ := strings.Cut(src, ":")
		if sourceKind(cmd, src) != kind {
			continue
		}
		if f := cmd.FlagByName(name); k == "flag" && f != nil {
			if f.Short != "" {
				return f.Short + " (" + f.Long + ")"
			}
			return f.Long
		}
		if k == "argument" {
			return "argument " + name
		}
	}
	return "the " + kind
}

// allowedLine lists the commands the caller may use.
func (c *Core) allowedLine(ps *packState, g *pack.Grammar, cl *call) string {
	var names []string
	for _, cmd := range g.Commands {
		if c.allowedCommand(cl, ps, cmd) {
			names = append(names, cmd.Path)
		}
	}
	if len(names) == 0 {
		return fmt.Sprintf("policy allows no %s commands", ps.pack.Command)
	}
	return "commands you may use: " + strings.Join(names, ", ")
}

func (c *Core) commandWords() []string {
	var out []string
	for w := range c.packs {
		out = append(out, w)
	}
	sort.Strings(out)
	return out
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// useScopeCall counts one call against the scope's budget, atomically, and
// reports whether the request may run. When it may not, it sets the outcome:
// limited for a spent budget, deny for a scope revoked or expired since the
// decision.
func (c *Core) useScopeCall(ctx context.Context, cl *call, rec *execlog.Record, resp *wire.ExecResponse) bool {
	sc := cl.chain[0]
	now := c.now()
	var ok bool
	var after *storage.Scope
	err := c.db.Write(ctx, func(tx storage.Tx) error {
		ts := tx.Tenant(sc.TenantID)
		var err error
		if ok, err = ts.UseScopeCall(sc.ID, now); err != nil || ok {
			return err
		}
		after, err = ts.GetScope(sc.ID)
		return err
	})
	switch {
	case err != nil:
		c.logger.Printf("counting a call against scope %s: %v", sc.ID, err)
		gatewayError(rec, resp, "the gateway could not count the call against the scope; see core.log")
		return false
	case ok:
		return true
	}
	if why := policy.ScopeUsable(after, now); why != "" {
		outcome(rec, resp, execlog.Deny, execlog.SourceScope, "scope: "+why, wire.ExitDenied, "denied: "+why)
		return false
	}
	why := fmt.Sprintf("scope %s has used all %d of its calls", sc.ID, after.MaxCalls)
	outcome(rec, resp, execlog.Limited, execlog.SourceScope, "scope: "+why, wire.ExitLimited, "limit reached: "+why)
	return false
}

// returnScopeCall gives back a call counted against the scope's budget for
// a backend that never started.
func (c *Core) returnScopeCall(cl *call) {
	sc := cl.chain[0]
	err := c.db.Write(context.Background(), func(tx storage.Tx) error {
		return tx.Tenant(sc.TenantID).ReturnScopeCall(sc.ID)
	})
	if err != nil {
		c.logger.Printf("giving back a call to scope %s: %v", sc.ID, err)
	}
}
