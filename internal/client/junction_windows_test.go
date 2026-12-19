package client

import (
	"encoding/binary"
	"os"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// makeDirLink makes link lead to the folder target: a junction (a mount
// point), which any user may make on Windows, unlike a symbolic link. The
// same helper as internal/core's makeJunction.
func makeDirLink(link, target string) error {
	if err := os.Mkdir(link, 0o755); err != nil {
		return err
	}
	p, err := windows.UTF16PtrFromString(link)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	sub := utf16.Encode([]rune(`\??\` + target))
	prn := utf16.Encode([]rune(target))
	path := append(append(append(append([]uint16{}, sub...), 0), prn...), 0)
	buf := make([]byte, 16+2*len(path))
	binary.LittleEndian.PutUint32(buf[0:], 0xA0000003) // IO_REPARSE_TAG_MOUNT_POINT
	binary.LittleEndian.PutUint16(buf[4:], uint16(8+2*len(path)))
	binary.LittleEndian.PutUint16(buf[8:], 0)
	binary.LittleEndian.PutUint16(buf[10:], uint16(2*len(sub)))
	binary.LittleEndian.PutUint16(buf[12:], uint16(2*(len(sub)+1)))
	binary.LittleEndian.PutUint16(buf[14:], uint16(2*len(prn)))
	for i, c := range path {
		binary.LittleEndian.PutUint16(buf[16+2*i:], c)
	}
	var n uint32
	return windows.DeviceIoControl(h, 0x000900A4, &buf[0], uint32(len(buf)), nil, 0, &n, nil) // FSCTL_SET_REPARSE_POINT
}
