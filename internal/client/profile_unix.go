//go:build !windows

package client

import (
	"errors"
	"os"
	"os/user"
	"strconv"
)

// osProfile is the person's home folder from the user database (the passwd
// entry of the process's user id), never from a variable the caller can set
// (HOME): the file rules judge the working folder against it (D153).
// user.LookupId is used, not user.Current, which falls back to $HOME when
// the entry cannot be read.
func osProfile() (string, error) {
	u, err := user.LookupId(strconv.Itoa(os.Getuid()))
	if err != nil {
		return "", err
	}
	if u.HomeDir == "" {
		return "", errors.New("the user entry names no home folder")
	}
	return u.HomeDir, nil
}
