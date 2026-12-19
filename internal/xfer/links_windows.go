package xfer

import (
	"io/fs"
	"os"
	"syscall"
)

// LinkCount is the number of hard links of an open file, from its handle.
func LinkCount(f *os.File) (uint64, error) {
	var info syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(syscall.Handle(f.Fd()), &info); err != nil {
		return 0, err
	}
	return uint64(info.NumberOfLinks), nil
}

// IsReparse reports whether what Lstat described is a reparse point of any
// kind (a symbolic link, a junction, a mount point, a cloud placeholder):
// such an entry can lead somewhere else, so a file path never crosses one.
func IsReparse(fi fs.FileInfo) bool {
	if d, ok := fi.Sys().(*syscall.Win32FileAttributeData); ok {
		return d.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0
	}
	return false
}
