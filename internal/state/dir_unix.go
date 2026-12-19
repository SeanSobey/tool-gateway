//go:build unix

package state

import (
	"errors"
	"os"
	"path/filepath"
)

func defaultDir() (string, error) {
	if base := os.Getenv("XDG_STATE_HOME"); base != "" && filepath.IsAbs(base) {
		return filepath.Join(base, "tg"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", errors.New("cannot find the home folder; set TG_HOME to choose the state folder")
	}
	return filepath.Join(home, ".local", "state", "tg"), nil
}
