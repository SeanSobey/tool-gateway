//go:build !windows && !linux

package main

import "os"

// noEcho is not built for this platform: input is read as from a pipe.
func noEcho(*os.File) (func(), bool) { return func() {}, false }

// isTerminal is not built for this platform: tg connect's prompts refuse.
func isTerminal(*os.File) bool { return false }
