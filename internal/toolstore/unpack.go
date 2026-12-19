package toolstore

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// MaxEntries bounds the files and folders one archive may hold.
const MaxEntries = 200000

// unpacker writes an archive's entries under one folder, holding them to
// the unpack rules and the size bound.
type unpacker struct {
	dest    string
	max     int64 // the most bytes the files may add up to
	written int64
	entries int
}

// Unpack unpacks the archive file of the given kind (zip, tar.gz, or file:
// the archive is the program itself, written as name) into dest, which must
// exist and be empty: a dest that is a link or holds anything (a link
// planted there would carry the writes outside) is refused before anything
// is written. It refuses absolute paths, ".." and any other name that would
// leave dest, a control character in a name, symbolic and hard links,
// device files, pipes and anything else that is not a plain file or folder,
// a name given twice, and an archive whose files add up to more than max
// bytes or hold more than MaxEntries entries. Files are written readable and
// writable and readable by others; no mode from the archive is
// kept. The caller removes dest when this fails.
func Unpack(kind, archive, dest, name string, max int64) error {
	if err := emptyFolder(dest); err != nil {
		return err
	}
	u := &unpacker{dest: dest, max: max}
	switch kind {
	case UnpackZip:
		return u.zip(archive)
	case UnpackTarGz:
		return u.tarGz(archive)
	case UnpackFile:
		f, err := os.Open(archive)
		if err != nil {
			return err
		}
		defer f.Close()
		return u.file(name, f)
	}
	return fmt.Errorf("unknown unpack kind %q", kind)
}

// emptyFolder refuses a dest that is not a folder of its own (a link
// included) or that holds any entry.
func emptyFolder(dest string) error {
	st, err := os.Lstat(dest)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return fmt.Errorf("the folder to unpack into, %s, is not a plain folder; nothing was unpacked", dest)
	}
	d, err := os.Open(dest)
	if err != nil {
		return err
	}
	names, err := d.Readdirnames(1)
	d.Close()
	if len(names) > 0 {
		return fmt.Errorf("the folder to unpack into, %s, is not empty; nothing was unpacked", dest)
	}
	if err != nil && err != io.EOF {
		return err
	}
	return nil
}

// target turns an archive name into a path under dest, or says why it is
// refused. Forward slashes separate names; a leading "./" is allowed.
func (u *unpacker) target(name string) (string, error) {
	if name == "" {
		return "", errors.New("an entry has an empty name")
	}
	// A control character is refused on every platform: Windows refuses it
	// only when the file is created, with an error that repeats the raw
	// name, and Unix would write it.
	if strings.IndexFunc(name, isControl) >= 0 {
		return "", fmt.Errorf("entry %q has a control character in its name", printable(name))
	}
	if strings.HasPrefix(name, "/") || strings.Contains(name, `\`) || strings.Contains(name, ":") {
		return "", fmt.Errorf("entry %q has an absolute path, a drive or a backslash", printable(name))
	}
	var segs []string
	for _, s := range strings.Split(strings.TrimSuffix(name, "/"), "/") {
		switch s {
		case "", ".":
			continue
		case "..":
			return "", fmt.Errorf("entry %q leaves the folder (\"..\")", printable(name))
		}
		segs = append(segs, s)
	}
	if len(segs) == 0 {
		return "", nil // the archive's own root folder
	}
	rel := filepath.Join(segs...)
	if !filepath.IsLocal(rel) {
		return "", fmt.Errorf("entry %q is not a plain name inside the folder", printable(name))
	}
	return filepath.Join(u.dest, rel), nil
}

func (u *unpacker) count() error {
	u.entries++
	if u.entries > MaxEntries {
		return fmt.Errorf("the archive holds more than %d entries", MaxEntries)
	}
	return nil
}

func (u *unpacker) dir(name string) error {
	if err := u.count(); err != nil {
		return err
	}
	p, err := u.target(name)
	if err != nil || p == "" {
		return err
	}
	if st, err := os.Lstat(p); err == nil && !st.IsDir() {
		return fmt.Errorf("entry %q is given twice", printable(name))
	}
	return os.MkdirAll(p, 0o755)
}

// file writes one regular file, counting its bytes against the bound.
func (u *unpacker) file(name string, r io.Reader) error {
	if err := u.count(); err != nil {
		return err
	}
	p, err := u.target(name)
	if err != nil {
		return err
	}
	if p == "" {
		return fmt.Errorf("entry %q is a file with no name", printable(name))
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("entry %q is given twice", printable(name))
	}
	if err != nil {
		return err
	}
	left := u.max - u.written
	n, err := io.Copy(f, io.LimitReader(r, left+1))
	u.written += n
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("unpacking %q: %v", printable(name), err)
	}
	if u.written > u.max {
		return fmt.Errorf("the archive unpacks to more than %d bytes (tools.max_unpacked_mib)", u.max)
	}
	return nil
}

func (u *unpacker) zip(archive string) error {
	zr, err := zip.OpenReader(archive)
	// An insecure name (GODEBUG zipinsecurepath=0) still gives a reader:
	// the names are checked below, more strictly, with a clearer message.
	if err != nil && !(errors.Is(err, zip.ErrInsecurePath) && zr != nil) {
		return fmt.Errorf("the archive is not a zip file: %v", err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		mode := f.Mode()
		switch {
		case mode&fs.ModeSymlink != 0:
			return fmt.Errorf("entry %q is a symbolic link, which is refused", printable(f.Name))
		case mode.IsDir():
			if err := u.dir(f.Name); err != nil {
				return err
			}
		case mode.IsRegular():
			rc, err := f.Open()
			if err != nil {
				return fmt.Errorf("entry %q: %v", printable(f.Name), err)
			}
			err = u.file(f.Name, rc)
			rc.Close()
			if err != nil {
				return err
			}
		default:
			return fmt.Errorf("entry %q is not a plain file or folder (%v), which is refused", printable(f.Name), mode.Type())
		}
	}
	return nil
}

func (u *unpacker) tarGz(archive string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("the archive is not gzip-compressed: %v", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		// An insecure name (GODEBUG tarinsecurepath=0) still gives the
		// header: the name is checked below.
		if err != nil && !(errors.Is(err, tar.ErrInsecurePath) && h != nil) {
			return fmt.Errorf("the archive cannot be read: %v", err)
		}
		switch h.Typeflag {
		case tar.TypeReg, tar.TypeRegA:
			if err := u.file(h.Name, tr); err != nil {
				return err
			}
		case tar.TypeDir:
			// A folder carries no content; one that claims some is refused,
			// so no byte is decompressed outside the size bound.
			if h.Size != 0 {
				return fmt.Errorf("entry %q is a folder with %d bytes of content, which is refused", printable(h.Name), h.Size)
			}
			if err := u.dir(h.Name); err != nil {
				return err
			}
		case tar.TypeXGlobalHeader:
			// Metadata only (a pax global header).
		case tar.TypeSymlink:
			return fmt.Errorf("entry %q is a symbolic link, which is refused", printable(h.Name))
		case tar.TypeLink:
			return fmt.Errorf("entry %q is a hard link, which is refused", printable(h.Name))
		case tar.TypeChar, tar.TypeBlock, tar.TypeFifo:
			return fmt.Errorf("entry %q is a device file or pipe, which is refused", printable(h.Name))
		default:
			return fmt.Errorf("entry %q has tar type %q, which is refused", printable(h.Name), h.Typeflag)
		}
	}
}

// printable keeps a name from an archive safe to show: control characters
// are dropped and it is cut at 200 bytes.
func printable(s string) string {
	s = strings.Map(func(r rune) rune {
		if isControl(r) {
			return -1
		}
		return r
	}, s)
	if len(s) > 200 {
		s = s[:200] + "..."
	}
	return s
}

// isControl is an ASCII control character: C0 or DEL.
func isControl(r rune) bool {
	return r < 0x20 || r == 0x7f
}
