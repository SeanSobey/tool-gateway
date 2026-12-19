package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/client"
	"github.com/SeanSobey/tool-gateway/internal/webui"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

const uiUsage = `usage: tg ui [--no-browser]

Opens the admin UI in your browser, signed in as you. tg ui starts the core
if it is not running, asks it for a sign-in link that works once, within a
minute, and opens it. With --no-browser, or when no browser can be opened,
it prints the address instead: open it yourself, in a browser on this
machine. The UI keeps its session for the browser tab only.
`

// uiBuilt says whether this binary embeds the admin UI: a
// local core runs from this same binary, so it serves what is embedded.
func uiBuilt() string {
	if _, built := webui.Embedded(); built {
		return "This tg was built with the admin UI: a local core started from it serves the UI.\n"
	}
	return "This tg was built without the admin UI: a local core started from it serves only a\n" +
		"page saying so (docs/guide.md, \"Building with the admin UI\"). A core in a container\n" +
		"serves what its own image was built with.\n"
}

// runUI is tg ui.
func runUI(args []string, stdout, stderr io.Writer) int {
	if len(args) == 1 && (args[0] == "help" || args[0] == "--help" || args[0] == "-h") {
		fmt.Fprint(stdout, uiUsage+"\n"+uiBuilt())
		return exitOK
	}
	fs := flag.NewFlagSet("tg ui", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, uiUsage+"\n"+uiBuilt()) }
	noBrowser := fs.Bool("no-browser", false, "print the address instead of opening a browser")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "tg: unexpected argument %q\n%s", fs.Arg(0), uiUsage)
		return exitUsage
	}
	// A subagent's shell holds a scope; it never reaches for the person's
	// own powers, and the admin UI is all of them.
	if strings.TrimSpace(os.Getenv(wire.EnvScope)) != "" {
		fmt.Fprintf(stderr, "tg: tg ui is not available with %s set: a scope cannot sign in to the admin UI\n", wire.EnvScope)
		return wire.ExitDenied
	}
	c, err := client.New()
	if err != nil {
		fmt.Fprintf(stderr, "tg: %v\n", err)
		return wire.ExitUnavailable
	}
	link, expires, err := c.SignInLink()
	if err != nil {
		var ae *client.APIError
		if errors.As(err, &ae) && ae.Status == http.StatusForbidden {
			fmt.Fprintf(stderr, "tg: %s\n", ae.Message)
			return wire.ExitDenied
		}
		if errors.As(err, &ae) && ae.Status == http.StatusTooManyRequests {
			// Sign-in is blocked by failed exchanges; the core says why.
			fmt.Fprintf(stderr, "tg: %s\n", ae.Message)
			return wire.ExitLimited
		}
		if errors.As(err, &ae) {
			fmt.Fprintf(stderr, "tg: the core refused a sign-in link: %v\n", err)
			return wire.ExitGatewayError
		}
		fmt.Fprintf(stderr, "tg: %v\n", err)
		return wire.ExitUnavailable
	}
	until := expires.Local().Format(time.TimeOnly)
	if !*noBrowser {
		err := c.OpenBrowser(link)
		if err == nil {
			fmt.Fprintf(stdout, "Opened the admin UI in your browser. The sign-in link works once, until %s; run tg ui again for a new one.\n", until)
			return exitOK
		}
		fmt.Fprintf(stderr, "tg: could not open a browser: %v\n", err)
	}
	fmt.Fprintf(stdout, "Open this address in a browser on this machine to sign in to the admin UI.\nIt works once, until %s:\n%s\n", until, link)
	return exitOK
}
