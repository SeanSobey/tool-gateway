package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/SeanSobey/tool-gateway/internal/client"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

const toolsUsage = `Usage: tg tools sync --reason R [--json] | tg tools list [--json]

  sync   install every version the lock file (tools.lock_file in config.yaml) lists for
         this machine that is not installed yet: download, check the sha256, unpack, and
         move it into the tool store. An installed version is never overwritten or removed.
         Platform administrators only.
  list   the lock file's entries and the state of each (declared, installed, failed, or
         other_platform); installs nothing.

Move a connection to an installed version with
  tg admin connection update <connection> --backend-version <id or version> --reason R
and back the same way to roll back. tg packs diff shows what changed between two
captured listings.
`

// toolsResult is the answer of POST /platform/tools/sync, as far as the CLI
// prints it.
type toolsResult struct {
	LockFile   string `json:"lock_file"`
	LockSHA256 string `json:"lock_sha256"`
	Platform   string `json:"platform"`
	DryRun     bool   `json:"dry_run"`
	Entries    []struct {
		Pack             string  `json:"pack"`
		Version          string  `json:"version"`
		Platform         string  `json:"platform"`
		State            string  `json:"state"`
		Action           string  `json:"action"`
		Reason           *string `json:"reason"`
		BackendVersionID *string `json:"backend_version_id"`
		InstallPath      *string `json:"install_path"`
	} `json:"entries"`
	Retired []struct {
		Pack             string `json:"pack"`
		Version          string `json:"version"`
		BackendVersionID string `json:"backend_version_id"`
	} `json:"retired"`
}

func runTools(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprint(stdout, toolsUsage)
		if len(args) == 0 {
			return exitUsage
		}
		return exitOK
	}
	verb := args[0]
	spec := map[string]bool{"json": false}
	if verb == "sync" {
		spec["reason"] = true
	}
	if verb != "sync" && verb != "list" {
		fmt.Fprintf(stderr, "tg: unknown tools command %q\n", verb)
		fmt.Fprint(stderr, toolsUsage)
		return exitUsage
	}
	o, err := parseOpts(args[1:], spec)
	if err != nil {
		fmt.Fprintf(stderr, "tg: %v\n", err)
		return exitUsage
	}
	if len(o.pos) > 0 {
		fmt.Fprintf(stderr, "tg: tools %s takes no arguments\n", verb)
		return exitUsage
	}
	c, err := client.New()
	if err != nil {
		fmt.Fprintf(stderr, "tg: %v\n", err)
		return wire.ExitUnavailable
	}
	x := &adminCtx{c: c, o: o, stdout: stdout, stderr: stderr}
	body := map[string]any{"dry_run": verb == "list"}
	if verb == "sync" {
		reason, err := x.requireReason()
		if err != nil {
			fmt.Fprintf(stderr, "tg: %v\n", err)
			return exitUsage
		}
		body["reason"] = reason
	}
	var res toolsResult
	if err := c.API("POST", "/platform/tools/sync", body, &res); err != nil {
		return x.fail(err)
	}
	failed := false
	for _, e := range res.Entries {
		if e.State == "failed" {
			failed = true
		}
	}
	if x.json() {
		x.printJSON(res)
	} else {
		fmt.Fprintf(x.stdout, "lock file %s (sha256 %s), this machine %s\n", res.LockFile, res.LockSHA256, res.Platform)
		var rows [][]string
		for _, e := range res.Entries {
			id, note := dash(e.BackendVersionID), ""
			switch {
			case e.Reason != nil:
				note = *e.Reason
			case e.InstallPath != nil:
				note = *e.InstallPath
			}
			action := ""
			if e.Action != "none" {
				action = e.Action
			}
			rows = append(rows, []string{e.Pack, e.Version, e.Platform, e.State, action, id, oneLine(note)})
		}
		if len(rows) > 0 {
			table(x.stdout, "PACK\tVERSION\tPLATFORM\tSTATE\tTHIS RUN\tBACKEND_VERSION\tDETAIL", rows)
		} else {
			fmt.Fprintln(x.stdout, "the lock file lists no versions")
		}
		for _, r := range res.Retired {
			fmt.Fprintf(x.stdout, "retired %s %s (%s): no longer in the lock file; its folder stays\n", r.Pack, r.Version, r.BackendVersionID)
		}
	}
	if failed && verb == "sync" {
		return exitFailed
	}
	return exitOK
}

func oneLine(s string) string { return strings.ReplaceAll(s, "\n", "; ") }
