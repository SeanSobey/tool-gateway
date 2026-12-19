package credential

import (
	"errors"
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

// finalPath is the path an open file or folder really has: every symbolic
// link, junction and mount point resolved, as Windows reports it for the
// handle. A file on a network share (\?\UNC\...) is refused.
func finalPath(f *os.File) (string, error) {
	const fileNameNormalized, volumeNameDOS = 0x0, 0x0
	buf := make([]uint16, 512)
	for {
		n, err := windows.GetFinalPathNameByHandle(windows.Handle(f.Fd()), &buf[0], uint32(len(buf)), fileNameNormalized|volumeNameDOS)
		if err != nil {
			return "", err
		}
		if int(n) < len(buf) {
			p := windows.UTF16ToString(buf[:n])
			if strings.HasPrefix(strings.ToUpper(p), `\?\UNC\`) {
				return "", errors.New("it is on a network share")
			}
			return strings.TrimPrefix(p, `\?\`), nil
		}
		buf = make([]uint16, n+1)
	}
}
