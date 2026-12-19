//go:build unix

package main

import "golang.org/x/sys/unix"

// logOpenFlags: tg connect --log never follows a link to open its file
// (O_NOFOLLOW fails on one) and never waits on a FIFO (O_NONBLOCK); the
// checks after the open then refuse anything but a regular file.
const logOpenFlags = unix.O_NOFOLLOW | unix.O_NONBLOCK
