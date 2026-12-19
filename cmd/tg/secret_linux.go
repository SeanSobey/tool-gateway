package main

import (
	"os"

	"golang.org/x/sys/unix"
)

// noEcho turns echo off on a terminal while a secret is typed. It reports
// false, and changes nothing, when f is not a terminal.
func noEcho(f *os.File) (func(), bool) {
	fd := int(f.Fd())
	old, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return func() {}, false
	}
	t := *old
	t.Lflag &^= unix.ECHO
	t.Lflag |= unix.ICANON
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, &t); err != nil {
		return func() {}, false
	}
	return func() { _ = unix.IoctlSetTermios(fd, unix.TCSETS, old) }, true
}

// isTerminal reports whether f is a terminal (tg connect): the same
// call noEcho starts with, changing nothing.
func isTerminal(f *os.File) bool {
	_, err := unix.IoctlGetTermios(int(f.Fd()), unix.TCGETS)
	return err == nil
}
