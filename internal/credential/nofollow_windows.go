package credential

import (
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

// openNoFollow opens the regular file name in the folder dir for reading
// without following a link at either step. The folder is opened as itself
// (FILE_FLAG_OPEN_REPARSE_POINT) and must be a plain folder, not a reparse
// point (a symbolic link or a junction); the file is then opened relative to
// that folder handle (NtCreateFile with RootDirectory, the Windows form of
// openat), as itself too, and must be a plain file, not a reparse point and
// not a folder. The file is therefore looked up in the very folder that was
// checked, whatever happens to the folder's path in between. A link found at
// either step is refused with errNotPlain.
func openNoFollow(dir, name string) (*os.File, error) {
	dh, err := openRefDirHandle(dir)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(dh)
	p := filepath.Join(dir, name)
	u, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: p, Err: err}
	}
	oa := windows.OBJECT_ATTRIBUTES{RootDirectory: dh, ObjectName: u, Attributes: windows.OBJ_CASE_INSENSITIVE}
	oa.Length = uint32(unsafe.Sizeof(oa))
	var fh windows.Handle
	var iosb windows.IO_STATUS_BLOCK
	// The file may be shared for deletion: Set replaces it by a rename, and
	// this handle keeps reading the secret it opened.
	if err := windows.NtCreateFile(&fh, windows.GENERIC_READ|windows.SYNCHRONIZE, &oa, &iosb, nil, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, windows.FILE_OPEN,
		windows.FILE_NON_DIRECTORY_FILE|windows.FILE_OPEN_REPARSE_POINT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0); err != nil {
		if st, ok := err.(windows.NTStatus); ok {
			err = st.Errno()
		}
		return nil, &os.PathError{Op: "open", Path: p, Err: err}
	}
	if err := checkPlain(fh, false); err != nil {
		windows.CloseHandle(fh)
		return nil, err
	}
	return os.NewFile(uintptr(fh), p), nil
}

// openRefDirHandle opens a reference's folder as itself and refuses it with
// errNotPlain unless it is a plain folder. The handle asks for
// FILE_LIST_DIRECTORY, a data access, so the sharing mode applies to it (NTFS
// checks sharing only against handles that ask for data or delete access),
// and it does not share deletion: while it is held the folder cannot be
// renamed or removed, so no link can take its place (TestRefDirHandleHoldsFolder).
func openRefDirHandle(dir string) (windows.Handle, error) {
	u, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, &os.PathError{Op: "open", Path: dir, Err: err}
	}
	h, err := windows.CreateFile(u, windows.FILE_LIST_DIRECTORY|windows.FILE_TRAVERSE|windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0) // BACKUP_SEMANTICS opens a folder
	if err != nil {
		return 0, &os.PathError{Op: "open", Path: dir, Err: err}
	}
	if err := checkPlain(h, true); err != nil {
		windows.CloseHandle(h)
		return 0, err
	}
	return h, nil
}

// checkPlain refuses an opened handle with errNotPlain unless it is a plain
// folder (dir) or a plain file (not dir): never a reparse point.
func checkPlain(h windows.Handle, dir bool) error {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return &os.PathError{Op: "stat", Path: "", Err: err}
	}
	isDir := info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || isDir != dir {
		return errNotPlain
	}
	return nil
}
