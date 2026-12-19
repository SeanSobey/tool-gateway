package credential

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// makeJunction makes link a junction (a mount point) to target, which any
// user may do, unlike a symbolic link.
func makeJunction(link, target string) error {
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

// TestEnvFileJunctionEscape: a junction inside the allowed folder that
// leads to another folder cannot be used to read an env file there (D60):
// the check is made on the opened file's real path.
func TestEnvFileJunctionEscape(t *testing.T) {
	allowed, outside := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "other.env"), []byte("A=someone-elses-key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	j := filepath.Join(allowed, "junction")
	if err := makeJunction(j, outside); err != nil {
		t.Fatalf("making a junction: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(j) }) // the junction, not its target
	through := filepath.Join(j, "other.env")
	if data, err := os.ReadFile(through); err != nil || !strings.Contains(string(data), "someone-elses-key") {
		t.Fatalf("the junction does not lead out (%v)", err)
	}
	if _, err := ReadEnvFile(through, []string{allowed}, []string{"A"}); err == nil || !strings.Contains(err.Error(), "not inside") {
		t.Errorf("a file through a junction out of the folder: %v", err)
	}
	if _, err := CheckEnvFile(through, []string{allowed}); err == nil {
		t.Error("CheckEnvFile let the junction through")
	}
	if EnvFileStamp(through, []string{allowed}) != "" {
		t.Error("the file through the junction was stamped")
	}
	// The allowed folder reached through a junction from outside is
	// refused too: the path as given must lie inside a folder before it is
	// opened, whatever it would resolve to.
	j2 := filepath.Join(outside, "to-allowed")
	if err := makeJunction(j2, allowed); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(j2) })
	if err := os.WriteFile(filepath.Join(allowed, "ok.env"), []byte("A=v\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadEnvFile(filepath.Join(j2, "ok.env"), []string{allowed}, []string{"A"}); err == nil || !strings.Contains(err.Error(), "not inside") {
		t.Errorf("an allowed file reached through a junction from outside: %v", err)
	}
}

// TestVolumeStoreRefusesJunction: a reference's folder in the volume store
// that is a junction to another reference's folder (which any Windows user
// may make, unlike a symbolic link) is refused by Get, Set and Delete, and
// openNoFollow refuses it without the Lstat check before it.
func TestVolumeStoreRefusesJunction(t *testing.T) {
	root := filepath.Join(t.TempDir(), SecretsDir)
	v := &Volume{Root: root}
	const refA, refB = "01JDZ8Q000000000000000000A", "01JDZ8Q000000000000000000B"
	if err := v.Set(Target(refA, "GITLAB_TOKEN"), "glpat-"+"secret-of-a"); err != nil {
		t.Fatal(err)
	}
	j := filepath.Join(root, refB)
	if err := makeJunction(j, filepath.Join(root, refA)); err != nil {
		t.Fatalf("making a junction: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(j) }) // the junction, not its target
	if data, err := os.ReadFile(filepath.Join(j, "GITLAB_TOKEN")); err != nil || string(data) != "glpat-"+"secret-of-a" {
		t.Fatalf("the junction does not lead to the other folder (%v)", err)
	}
	if got, err := v.Get(Target(refB, "GITLAB_TOKEN")); err == nil || got != "" || !strings.Contains(err.Error(), "not a plain folder") {
		t.Errorf("Get through a junction: %q, %v", got, err)
	}
	if f, err := openNoFollow(j, "GITLAB_TOKEN"); err == nil {
		f.Close()
		t.Error("openNoFollow went through a junction")
	} else if !errors.Is(err, errNotPlain) {
		t.Errorf("openNoFollow through a junction: %v", err)
	}
	if err := v.Set(Target(refB, "GITLAB_TOKEN"), "glpat-"+"overwritten"); err == nil || !strings.Contains(err.Error(), "not a plain folder") {
		t.Errorf("Set through a junction: %v", err)
	}
	if err := v.Delete(Target(refB, "GITLAB_TOKEN")); err == nil || !strings.Contains(err.Error(), "not a plain folder") {
		t.Errorf("Delete through a junction: %v", err)
	}
	if got, err := v.Get(Target(refA, "GITLAB_TOKEN")); err != nil || got != "glpat-"+"secret-of-a" {
		t.Errorf("the other connection's secret: %q, %v", got, err)
	}
}

// TestRefDirHandleHoldsFolder: while the volume store holds a reference's
// folder to open a secret in it, the folder cannot be renamed (and so cannot
// be replaced by a link); once the handle is closed it can. The handle must
// ask for a data access for its sharing mode to apply.
func TestRefDirHandleHoldsFolder(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "01JDZ8Q000000000000000000A")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	h, err := openRefDirHandle(dir)
	if err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(base, "moved")
	if err := os.Rename(dir, moved); err == nil {
		windows.CloseHandle(h)
		t.Fatal("the folder was renamed while its handle was held")
	} else if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) && !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Errorf("renaming a held folder: %v", err)
	}
	windows.CloseHandle(h)
	if err := os.Rename(dir, moved); err != nil {
		t.Errorf("the folder cannot be renamed once the handle is closed: %v", err)
	}
}
