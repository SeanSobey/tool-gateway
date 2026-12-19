package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/SeanSobey/tool-gateway/internal/agentmcp"
	"github.com/SeanSobey/tool-gateway/internal/client"
	"github.com/SeanSobey/tool-gateway/internal/mcp"
	"github.com/SeanSobey/tool-gateway/internal/token"
	"github.com/SeanSobey/tool-gateway/internal/version"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// tg mcp (decision D58): the gateway's own read-only tools, served
// to an agent's MCP client over stdio. The client starts tg mcp with a
// scope token in TG_SCOPE, never as an argument (process lists show
// arguments) and never as a tool parameter. Without a usable scope token it
// refuses to start. The token is never logged, echoed, put in a tool result
// or written to a file; tg mcp writes only JSON-RPC to standard output, and
// one line to standard error when it starts.

const mcpUsage = `Usage: tg mcp

Serves the gateway's own read-only tools (whoami, catalog_search,
catalog_describe, simulate, history, policy_show, whitelist_show,
scope_show) to an MCP client over standard input and output. The client
starts it with a scope token in the TG_SCOPE environment variable (create
one with tg scope create); it takes no arguments, and never a token as an
argument. Every answer is narrowed to that scope.
`

func runMCP(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		if args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
			fmt.Fprint(stdout, mcpUsage)
			return exitOK
		}
		// The argument is not echoed: it may be a token pasted in the
		// wrong place.
		fmt.Fprintln(stderr, "tg: tg mcp takes no arguments; the scope token comes from TG_SCOPE only")
		return exitUsage
	}
	tok := strings.TrimSpace(os.Getenv(wire.EnvScope))
	if tok == "" {
		fmt.Fprintln(stderr, "tg: tg mcp needs a scope token in TG_SCOPE: create one with tg scope create, and set TG_SCOPE in the MCP client's configuration for this server")
		return wire.ExitDenied
	}
	if token.Kind(tok) != token.KindScope {
		fmt.Fprintln(stderr, "tg: TG_SCOPE does not hold a scope token; tg mcp takes only a scope token (tg scope create prints one)")
		return wire.ExitDenied
	}
	c, err := client.New()
	if err != nil {
		fmt.Fprintf(stderr, "tg: %v\n", err)
		return wire.ExitUnavailable
	}
	// The token is checked before anything is served: a revoked, expired
	// or unknown token refuses the start.
	var who callerJSON
	if err := c.API("GET", "/me/caller", nil, &who); err != nil {
		var sr *client.ScopeRefused
		var ae *client.APIError
		switch {
		case errors.As(err, &sr):
			fmt.Fprintf(stderr, "tg: the scope token in TG_SCOPE was refused: %s\n", sr.Message)
			return wire.ExitDenied
		case errors.As(err, &ae) && ae.Status == 403:
			fmt.Fprintf(stderr, "tg: the scope token in TG_SCOPE may not be used: %s\n", ae.Message)
			return wire.ExitDenied
		case errors.As(err, &ae):
			fmt.Fprintf(stderr, "tg: %v\n", err)
			return wire.ExitGatewayError
		}
		fmt.Fprintf(stderr, "tg: %v\n", err)
		return wire.ExitUnavailable
	}
	scope := "-"
	if who.Scope != nil {
		scope = who.Scope.ID
	}
	fmt.Fprintf(stderr, "tg: mcp server for scope %s in tenant %s, on standard input and output\n", scope, who.Tenant.ID)
	srv := agentmcp.NewServer(c, version.Version)
	err = srv.Serve(context.Background(), stdin, stdout)
	switch {
	case errors.Is(err, mcp.ErrClosed):
		return exitOK
	case errors.Is(err, mcp.ErrTooLarge):
		fmt.Fprintf(stderr, "tg: the MCP client sent a message larger than %d bytes; stopping\n", agentmcp.MaxMessage)
		return exitFailed
	case err != nil:
		fmt.Fprintf(stderr, "tg: %v\n", err)
		return exitFailed
	}
	return exitOK
}
