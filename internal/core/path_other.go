//go:build !windows

package core

import "os"

// systemPath is the core's own PATH on Linux and other systems: there is no
// machine-wide value to read again, so a program installed since the core
// started is found only in a folder already on that PATH.
func systemPath() (string, string, error) {
	return os.Getenv("PATH"), "the core's own environment", nil
}
