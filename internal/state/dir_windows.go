package state

import (
	"errors"
	"os"
	"path/filepath"
)

func defaultDir() (string, error) {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		return "", errors.New("LOCALAPPDATA is not set; set TG_HOME to choose the state folder")
	}
	return filepath.Join(base, "tg"), nil
}
