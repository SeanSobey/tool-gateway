//go:build !unix

package main

// logOpenFlags: Windows has no O_NOFOLLOW or FIFO in os.OpenFile; the
// checks after the open (a regular file, the same one Lstat names) refuse
// a link, a folder or a device instead.
const logOpenFlags = 0
