package state

import (
	"fmt"
	"os"
	"path/filepath"
)

// inside reports whether target lies strictly inside one of roots. Both are
// made absolute and cleaned first.
func inside(target string, roots []string) (string, error) {
	abs, err := filepath.Abs(target)
	if err != nil {
		return "", err
	}
	for _, root := range roots {
		if root == "" {
			continue
		}
		r, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(r, abs)
		if err == nil && rel != "." && filepath.IsLocal(rel) {
			return abs, nil
		}
	}
	return "", fmt.Errorf("refusing to remove %s: it is not inside %v", abs, roots)
}

// RemoveFile removes one file, but only when it lies strictly inside one of
// roots. Callers pass the state folder, a folder they created, or the system
// temp folder.
func RemoveFile(target string, roots ...string) error {
	abs, err := inside(target, roots)
	if err != nil {
		return err
	}
	return os.Remove(abs)
}

// RemoveTree removes a folder and everything in it, but only when it lies
// strictly inside one of roots.
func RemoveTree(target string, roots ...string) error {
	abs, err := inside(target, roots)
	if err != nil {
		return err
	}
	return os.RemoveAll(abs)
}
