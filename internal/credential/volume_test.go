package credential

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestVolumeStore: the volume store keeps one file per variable under
// its folder, 0600, reads it back, deletes it and the reference's empty
// folder, and refuses any name that is not tg/<reference id>/<variable>
// before a path is made from it.
func TestVolumeStore(t *testing.T) {
	root := filepath.Join(t.TempDir(), SecretsDir)
	v := &Volume{Root: root}
	const ref = "01JDZ8Q0000000000000000000"
	name := Target(ref, "GITLAB_TOKEN")
	if _, err := v.Get(name); !errors.Is(err, ErrNotFound) {
		t.Errorf("an unset secret: %v", err)
	}
	if err := v.Set(name, "glpat-"+"volume-1a2b3c"); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, ref, "GITLAB_TOKEN")
	if got, err := v.Get(name); err != nil || got != "glpat-"+"volume-1a2b3c" {
		t.Errorf("get: %v", err)
	}
	if st, err := os.Stat(file); err != nil {
		t.Fatal(err)
	} else if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode().Perm())
	}
	if err := v.Set(name, "glpat-"+"volume-rotated"); err != nil {
		t.Fatal(err)
	}
	if got, _ := v.Get(name); got != "glpat-"+"volume-rotated" {
		t.Error("the secret was not replaced")
	}
	entries, _ := os.ReadDir(filepath.Join(root, ref))
	if len(entries) != 1 {
		t.Errorf("the folder holds %d entries, want the one file", len(entries))
	}
	if err := v.Delete(name); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, ref)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the empty reference folder is left: %v", err)
	}
	if err := v.Delete(name); err != nil {
		t.Errorf("deleting what is not there: %v", err)
	}
	for _, bad := range []string{"GITLAB_TOKEN", "tg/../x/GITLAB_TOKEN", "tg/" + ref + "/../GITLAB_TOKEN", "tg/" + ref + "/lower",
		"tg/" + ref, "other/" + ref + "/GITLAB_TOKEN", `tg/a\b/GITLAB_TOKEN`} {
		if err := v.Set(bad, "x-secret"); err == nil || !strings.Contains(err.Error(), "only names of the form") {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if err := v.Set(name, "two\nlines"); err == nil || strings.Contains(err.Error(), "two") {
		t.Errorf("a secret with a control character: %v", err)
	}
}

// TestVolumeStoreRefusesLinks: a link planted in the volume store is never
// followed: an entry that links to another connection's secret
// or to a file outside the store, and a reference's folder that links to
// another reference's folder, are refused by Get, and Set and Delete do not
// write or remove through such a folder. Where symbolic links cannot be made
// (Windows without the right), the cases are skipped; junctions are covered
// on Windows by TestVolumeStoreRefusesJunction.
func TestVolumeStoreRefusesLinks(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, SecretsDir)
	v := &Volume{Root: root}
	const refA, refB, refC, refD = "01JDZ8Q000000000000000000A", "01JDZ8Q000000000000000000B", "01JDZ8Q000000000000000000C", "01JDZ8Q000000000000000000D"
	if err := v.Set(Target(refA, "GITLAB_TOKEN"), "glpat-"+"secret-of-a"); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "core.json")
	if err := os.WriteFile(outside, []byte(`{"token":"tg_sess_outside"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, refB), 0o700); err != nil {
		t.Fatal(err)
	}
	linkToA := filepath.Join(root, refB, "GITLAB_TOKEN")
	if err := os.Symlink(filepath.Join(root, refA, "GITLAB_TOKEN"), linkToA); err != nil {
		t.Skipf("symbolic links cannot be made here (%v); the link cases are not exercised", err)
	}
	if got, err := v.Get(Target(refB, "GITLAB_TOKEN")); err == nil || got != "" || !strings.Contains(err.Error(), "is not a regular file") {
		t.Errorf("an entry linking to another connection's secret: %q, %v", got, err)
	}
	if err := os.Symlink(outside, filepath.Join(root, refB, "OTHER")); err != nil {
		t.Fatal(err)
	}
	if got, err := v.Get(Target(refB, "OTHER")); err == nil || got != "" || !strings.Contains(err.Error(), "is not a regular file") {
		t.Errorf("an entry linking to a file outside the store: %q, %v", got, err)
	}
	// A relative link is refused the same way.
	if err := os.Symlink(filepath.Join("..", refA, "GITLAB_TOKEN"), filepath.Join(root, refB, "RELATIVE")); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Get(Target(refB, "RELATIVE")); err == nil || !strings.Contains(err.Error(), "is not a regular file") {
		t.Errorf("a relative link to another connection's secret: %v", err)
	}
	// Opened without the Lstat check, as if the link had been swapped in
	// after it, the entry is still refused.
	if f, err := openNoFollow(filepath.Join(root, refB), "GITLAB_TOKEN"); err == nil {
		f.Close()
		t.Error("openNoFollow followed a link to a file")
	} else if !errors.Is(err, errNotPlain) {
		t.Errorf("openNoFollow on a link to a file: %v", err)
	}

	// A reference's folder that links to another reference's folder.
	if err := os.Symlink(filepath.Join(root, refA), filepath.Join(root, refC)); err != nil {
		t.Fatal(err)
	}
	if got, err := v.Get(Target(refC, "GITLAB_TOKEN")); err == nil || got != "" || !strings.Contains(err.Error(), "not a plain folder") {
		t.Errorf("a folder linking to another reference's folder: %q, %v", got, err)
	}
	if f, err := openNoFollow(filepath.Join(root, refC), "GITLAB_TOKEN"); err == nil {
		f.Close()
		t.Error("openNoFollow followed a link to a folder")
	} else if !errors.Is(err, errNotPlain) {
		t.Errorf("openNoFollow through a link to a folder: %v", err)
	}
	if err := v.Set(Target(refC, "GITLAB_TOKEN"), "glpat-"+"overwritten"); err == nil || !strings.Contains(err.Error(), "not a plain folder") {
		t.Errorf("Set through a linked folder: %v", err)
	}
	if err := v.Delete(Target(refC, "GITLAB_TOKEN")); err == nil || !strings.Contains(err.Error(), "not a plain folder") {
		t.Errorf("Delete through a linked folder: %v", err)
	}
	// A folder linking outside the store.
	if err := os.Symlink(base, filepath.Join(root, refD)); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Get(Target(refD, "GITLAB_TOKEN")); err == nil || !strings.Contains(err.Error(), "not a plain folder") {
		t.Errorf("a folder linking outside the store: %v", err)
	}
	// Nothing reached through a link was changed, and the link targets are
	// still there.
	if got, err := v.Get(Target(refA, "GITLAB_TOKEN")); err != nil || got != "glpat-"+"secret-of-a" {
		t.Errorf("the other connection's secret: %q, %v", got, err)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Errorf("the file outside: %v", err)
	}
}

// TestVolumeCreateIsExclusive: Create writes a name only when the store
// holds nothing under it; of many writers racing, exactly one wins, every
// other gets ErrExists, the value is the winner's, and no temporary file is
// left behind.
func TestVolumeCreateIsExclusive(t *testing.T) {
	root := filepath.Join(t.TempDir(), SecretsDir)
	v := &Volume{Root: root}
	name := TargetPrefix + "export/HMAC_KEY"
	const writers = 8
	errs := make(chan error, writers)
	for i := 0; i < writers; i++ {
		go func() { errs <- v.Create(name, strings.Repeat(string(rune('a'+i)), 64)) }()
	}
	won := 0
	for i := 0; i < writers; i++ {
		switch err := <-errs; {
		case err == nil:
			won++
		case errors.Is(err, errors.ErrUnsupported):
			t.Skip("this file system has no hard links")
		case !errors.Is(err, ErrExists):
			t.Fatalf("a writer: %v", err)
		}
	}
	got, err := v.Get(name)
	if won != 1 || err != nil || len(got) != 64 || strings.Count(got, got[:1]) != 64 {
		t.Fatalf("%d writers won; the value %q (%v)", won, got, err)
	}
	if err := v.Create(name, strings.Repeat("z", 64)); !errors.Is(err, ErrExists) {
		t.Errorf("a create over an existing name: %v", err)
	}
	if again, _ := v.Get(name); again != got {
		t.Error("the value changed")
	}
	entries, err := os.ReadDir(filepath.Join(root, "export"))
	if err != nil || len(entries) != 1 {
		t.Errorf("left in the folder: %v %v", entries, err)
	}
}
