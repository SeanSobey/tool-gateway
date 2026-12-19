//go:build !windows

package client

import (
	"os"
	"path/filepath"
)

// makeDirLink makes link a symbolic link to the folder target, relative to
// the link's own folder (sub -> .hidden), so that os.Root follows it when
// both lie inside the same root and the open reaches the real-path check;
// an absolute link os.Root refuses on its own, which would prove nothing.
func makeDirLink(link, target string) error {
	if rel, err := filepath.Rel(filepath.Dir(link), target); err == nil {
		target = rel
	}
	return os.Symlink(target, link)
}
