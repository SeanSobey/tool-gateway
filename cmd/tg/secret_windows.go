package main

import (
	"os"

	"golang.org/x/sys/windows"
)

// noEcho turns echo off on a console's input while a secret is typed. It
// reports false, and changes nothing, when f is not a console.
func noEcho(f *os.File) (func(), bool) {
	h := windows.Handle(f.Fd())
	var mode uint32
	if err := windows.GetConsoleMode(h, &mode); err != nil {
		return func() {}, false
	}
	if err := windows.SetConsoleMode(h, (mode&^windows.ENABLE_ECHO_INPUT)|windows.ENABLE_LINE_INPUT); err != nil {
		return func() {}, false
	}
	return func() { _ = windows.SetConsoleMode(h, mode) }, true
}

// isTerminal reports whether f is a console (tg connect): the same
// call noEcho starts with, changing nothing. Git Bash's mintty gives a
// program pipes, not a console, so this is false there.
func isTerminal(f *os.File) bool {
	var mode uint32
	return windows.GetConsoleMode(windows.Handle(f.Fd()), &mode) == nil
}
