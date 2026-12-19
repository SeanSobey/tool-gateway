package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/mcp"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// runMCP runs a command of an MCP pack: the same slots, counting and
// budget as a CLI run (run), then one tools/call on the connection's server,
// started when needed. The tool's arguments are built from the values the
// backend argument list was rebuilt from, after argument constraints, plus
// what the gateway sets itself (a gateway_value), each checked as the
// parser checks a value in that place, so what the server receives is what
// was checked.
func (c *Core) runMCP(ctx context.Context, pl *plan, rec *execlog.Record, resp *wire.ExecResponse) time.Duration {
	ps, limits := pl.ps, pl.limits
	if !c.takeSlot(ctx, ps) {
		outcome(rec, resp, execlog.Limited, execlog.SourceLimit, fmt.Sprintf("concurrency limit of %d reached", ps.pack.Limits.Concurrency), wire.ExitLimited,
			fmt.Sprintf("limit reached: %d %s commands are already running; try again shortly", ps.pack.Limits.Concurrency, ps.pack.Command))
		return 0
	}
	defer func() { <-ps.slots }()

	// The call's own work folder: a tool that writes files is told to
	// write here (gateway_value work_folder), and it is removed after.
	dir, err := os.MkdirTemp(c.workDir, "run-")
	if err != nil {
		gatewayError(rec, resp, "could not create a working folder: "+err.Error())
		return 0
	}
	defer func() {
		if err := state.RemoveTree(dir, c.workDir); err != nil {
			c.logger.Printf("removing %s: %v", dir, err)
		}
	}()

	values := map[string][]string{}
	for k, v := range pl.parsed.Values {
		values[k] = append([]string(nil), v...)
	}
	for _, f := range pl.cmd.AllFlags {
		if f.GatewayValue != pack.GatewayValueWorkFolder {
			continue
		}
		v, err := grammar.CheckFlagValue(f, dir)
		if err != nil {
			gatewayError(rec, resp, fmt.Sprintf("the gateway's work folder does not fit %s (%v), so the call is not made", f.Long, err))
			return 0
		}
		values[f.Long] = []string{v}
	}
	args, err := grammar.ToolArguments(pl.cmd, values)
	if err != nil {
		gatewayError(rec, resp, "the tool's arguments could not be built: "+err.Error())
		return 0
	}

	// Count the call, as run does.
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
	notRun := func(msg string) time.Duration {
		// Nothing reached a server: nothing is spent.
		c.limits.giveBack(limits, pl.cl.tenant.ID, pl.cl.person.ID, at)
		if scoped {
			c.returnScopeCall(pl.cl)
		}
		gatewayError(rec, resp, msg)
		return 0
	}

	srv, err := c.servers.serverFor(ctx, ps, pl.conn, pl.cl.version)
	if err != nil {
		msg := err.Error()
		if errors.Is(err, errServerUnavailable) {
			msg = trimPrefix(msg, errServerUnavailable.Error()+": ")
		}
		c.logger.Printf("mcp: %s %s for connection %s not run: %s", ps.pack.ID, pl.parsed.Command, pl.conn.Name, msg)
		return notRun(msg)
	}

	start := time.Now()
	cctx, cancel := context.WithTimeout(ctx, time.Duration(limits.TimeoutSeconds)*time.Second)
	raw, callErr := srv.client.CallTool(cctx, pl.cmd.Tool, args)
	cancel()
	took := time.Since(start)

	result := outcomeNone
	switch {
	case callErr == nil:
		result = outcomeOK
		out, err := mcp.MapResult(raw)
		if err != nil {
			rec.Status, rec.Error = execlog.StatusBackendError, err.Error()
			resp.ExitCode = wire.ExitGatewayError
			resp.Messages = append(resp.Messages, fmt.Sprintf("the %s server answered with something that is not a tool result", ps.pack.Command))
			break
		}
		c.applyMCPOutput(out, limits.MaxOutputBytes, ps, rec, resp)
	case errors.Is(callErr, mcp.ErrTooLarge):
		result = outcomeBroken
		rec.Status, rec.Truncated = execlog.StatusOutputLimit, true
		resp.ExitCode = wire.ExitLimited
		resp.Messages = append(resp.Messages, fmt.Sprintf("the %s server's answer was larger than the limit for %s; the server was stopped", ps.pack.Command, ps.pack.Command))
	case ctx.Err() != nil:
		rec.Status, rec.Truncated = execlog.StatusCanceled, true
		rec.Error = "the client went away"
		resp.ExitCode = wire.ExitGatewayError
	case errors.Is(callErr, context.DeadlineExceeded):
		// A server that did not answer in time may be wedged (stuck, or
		// no longer reading its input): it is stopped, and the next call
		// starts it again after back-off, so a stuck server is never
		// reused and cannot hold off its own idle stop.
		result = outcomeTimedOut
		rec.Status, rec.Truncated = execlog.StatusTimeout, true
		resp.ExitCode = wire.ExitLimited
		resp.Messages = append(resp.Messages, fmt.Sprintf("%s did not answer within %ds; the call was cancelled and the server stopped (it starts again, with back-off, on a later call)",
			ps.pack.Command, limits.TimeoutSeconds))
	case isRPCError(callErr):
		// The server refused the call: it ran, and said no.
		result = outcomeOK
		var re *mcp.RPCError
		errors.As(callErr, &re)
		rec.Status = execlog.StatusBackendError
		resp.ExitCode = 1
		resp.Stderr = []byte(fmt.Sprintf("%s: the server refused the call (%d): %s\n", ps.pack.Command, re.Code, printableName(re.Message)))
		rec.ResultBytes = int64(len(resp.Stderr))
	default:
		// The connection ended during the call: the server crashed or
		// exited. The caller gets a gateway error; the next call starts
		// the server again, after back-off.
		// Stop what is left of it and wait until it has been collected
		// and its standard error read to the end (or the caller leaves),
		// so the log has everything it wrote.
		srv.proc.Kill()
		select {
		case <-srv.proc.Done():
		case <-ctx.Done():
		}
		result = outcomeCrashed
		rec.Status = execlog.StatusBackendError
		rec.Error = fmt.Sprintf("the server stopped during the call (%v)", callErr)
		resp.ExitCode = wire.ExitGatewayError
		resp.Messages = append(resp.Messages, fmt.Sprintf("the %s server for connection %s stopped during the call; it is started again, with back-off, on a later call",
			ps.pack.Command, pl.conn.Name))
		status := -1
		if !srv.alive() {
			status = srv.proc.ExitCode()
		}
		c.logger.Printf("mcp: the %s server for connection %s stopped during %s (status %d)%s", ps.pack.ID, pl.conn.Name, pl.parsed.Command, status, srv.stderrNote())
	}
	c.servers.release(srv, result)
	return took
}

// applyMCPOutput fills the record and response from a tool result, cut at
// the output limit as a CLI's output is.
func (c *Core) applyMCPOutput(out *mcp.Output, limit int, ps *packState, rec *execlog.Record, resp *wire.ExecResponse) {
	stdout, stderr := out.Stdout, out.Stderr
	cut := false
	if len(stdout) > limit {
		stdout, stderr, cut = stdout[:limit], nil, true
	} else if len(stdout)+len(stderr) > limit {
		stderr, cut = stderr[:limit-len(stdout)], true
	}
	resp.Stdout, resp.Stderr = stdout, stderr
	rec.ResultBytes = int64(len(stdout) + len(stderr))
	switch {
	case cut:
		rec.Status, rec.Truncated = execlog.StatusOutputLimit, true
		resp.ExitCode = wire.ExitLimited
		resp.Messages = append(resp.Messages, fmt.Sprintf("output cut at %d bytes, the limit for %s", limit, ps.pack.Command))
	case out.IsError:
		rec.Status = execlog.StatusBackendError
		resp.ExitCode = 1
	default:
		rec.Status = execlog.StatusOK
		resp.ExitCode = 0
	}
}

func isRPCError(err error) bool {
	var re *mcp.RPCError
	return errors.As(err, &re)
}

func trimPrefix(s, prefix string) string {
	if len(s) >= len(prefix) && s[:len(prefix)] == prefix {
		return s[len(prefix):]
	}
	return s
}
