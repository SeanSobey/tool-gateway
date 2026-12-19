package main

import (
	"fmt"
	"io"
)

// runLog handles `tg log show [--last N] [--json]`, which is
// an alias for `tg admin execution list`: it asks the core for the selected
// tenant's executions, starting the core if needed.
func runLog(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "show" {
		fmt.Fprintln(stderr, "tg: usage: tg log show [--last N] [--json] (an alias for tg admin execution list)")
		return exitUsage
	}
	return runAdmin(append([]string{"execution", "list"}, args[1:]...), stdout, stderr)
}
