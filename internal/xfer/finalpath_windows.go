package xfer

import (
	"errors"
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

// FinalPath is the path an open file or folder really has, as Windows
// reports it for the handle: every symbolic link, junction and mount point
// resolved, and every short (8.3) name in its long form. A file on a
// network share is refused. It never guesses: an error means the real path
// cannot be had, and the caller refuses.
func FinalPath(f *os.File) (string, error) {
	const fileNameNormalized, volumeNameDOS = 0x0, 0x0
	buf := make([]uint16, 512)
	for {
		n, err := windows.GetFinalPathNameByHandle(windows.Handle(f.Fd()), &buf[0], uint32(len(buf)), fileNameNormalized|volumeNameDOS)
		if err != nil {
			return "", err
		}
		if int(n) < len(buf) {
			p := windows.UTF16ToString(buf[:n])
			long := string([]byte{'\\', '\\', '?', '\\'})
			if strings.HasPrefix(strings.ToUpper(p), long+"UNC") {
				return "", errors.New("the path is on a network share")
			}
			p = strings.TrimPrefix(p, long)
			if len(p) < 3 || p[1] != ':' || p[2] != '\\' {
				return "", errors.New("the real path is not a local drive path")
			}
			return p, nil
		}
		buf = make([]uint16, n+1)
	}
}
