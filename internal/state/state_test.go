package state

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestDirHonoursTGHome(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(EnvHome, dir)
	got, err := Dir()
	if err != nil || got != dir {
		t.Fatalf("Dir() = %q, %v; want %q", got, err, dir)
	}
}

// TestEnsureMakesAPrivateFolder (threat model A9): the state folder,
// and any parent Ensure has to create for it, is created 0700. Unix only;
// the Linux container run exercises it.
func TestEnsureMakesAPrivateFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes are Unix permissions; on Windows the state folder inherits the profile's per-user ACL")
	}
	parent := filepath.Join(t.TempDir(), "state-parent")
	dir := filepath.Join(parent, "tg")
	if err := Ensure(dir); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{parent, dir} {
		st, err := os.Stat(d)
		if err != nil || !st.IsDir() {
			t.Fatalf("%s: %v", d, err)
		}
		if st.Mode().Perm() != 0o700 {
			t.Errorf("%s has mode %v, want 0700", d, st.Mode().Perm())
		}
	}
}

func TestStateFileRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s := &CoreState{PID: 42, Port: 4242, Token: "t", Exe: "x", StartedAt: time.Now().UTC()}
	if err := WriteState(dir, s); err != nil {
		t.Fatal(err)
	}
	got, err := ReadState(dir)
	if err != nil || got.PID != 42 || got.Port != 4242 {
		t.Fatalf("%+v %v", got, err)
	}
	if runtime.GOOS != "windows" {
		st, _ := os.Stat(filepath.Join(dir, StateFile))
		if st.Mode().Perm() != 0o600 {
			t.Errorf("mode %v", st.Mode().Perm())
		}
	}
	// Another core's file is left alone.
	if err := RemoveStateIf(dir, 43, "t"); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadState(dir); err != nil {
		t.Fatal("removed another core's state file")
	}
	if err := RemoveStateIf(dir, 42, "t"); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadState(dir); !os.IsNotExist(err) {
		t.Fatalf("not removed: %v", err)
	}
}

func TestRemoveRefusesOutsideRoots(t *testing.T) {
	root := t.TempDir()
	other := t.TempDir()
	victim := filepath.Join(other, "keep.txt")
	if err := os.WriteFile(victim, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{victim, other, root, filepath.Join(root, "..", filepath.Base(other), "keep.txt")} {
		if err := RemoveFile(target, root); err == nil {
			t.Errorf("RemoveFile(%q) inside %q succeeded", target, root)
		}
		if err := RemoveTree(target, root); err == nil {
			t.Errorf("RemoveTree(%q) inside %q succeeded", target, root)
		}
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatal("the file outside the root was removed")
	}
	inside := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(inside, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := RemoveTree(filepath.Join(root, "a"), root); err != nil {
		t.Fatal(err)
	}
}

func TestLockIsExclusive(t *testing.T) {
	path := filepath.Join(t.TempDir(), LockFile)
	l1, err := Lock(path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Lock(path, 100*time.Millisecond); err != ErrLockTimeout {
		t.Fatalf("second lock: %v", err)
	}
	if err := l1.Unlock(); err != nil {
		t.Fatal(err)
	}
	l2, err := Lock(path, time.Second)
	if err != nil {
		t.Fatalf("after unlock: %v", err)
	}
	l2.Unlock()
}

func TestIdentify(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// A process that has exited.
	cmd := exec.Command(exe, "-test.run=^$")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if id := Identify(&CoreState{PID: cmd.Process.Pid, Exe: exe}); id != Gone {
		t.Errorf("exited process: %s", id)
	}
	// This test process, recorded with another executable.
	if id := Identify(&CoreState{PID: os.Getpid(), Exe: filepath.Join(t.TempDir(), "tg.exe"), StartID: SelfStartID()}); id != Other {
		t.Errorf("other executable: %s", id)
	}
	// This process with the wrong start time.
	if id := Identify(&CoreState{PID: os.Getpid(), Exe: exe, StartID: "1"}); id != Other {
		t.Errorf("other start time: %s", id)
	}
	if runtime.GOOS == "windows" {
		// Same executable and start time: confirmed (Windows reads no
		// arguments; on Linux the missing "serve" argument makes it Other).
		if id := Identify(&CoreState{PID: os.Getpid(), Exe: exe, StartID: SelfStartID()}); id != Core {
			t.Errorf("self: %s", id)
		}
	}
}

// TestWriteFileAtomicConcurrent: writers of one file in one process each use
// a temporary file of their own, so every write succeeds, the file
// holds one whole write, and no temporary file is left.
func TestWriteFileAtomicConcurrent(t *testing.T) {
	dir := t.TempDir()
	const n = 8
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		go func(i int) { errs <- WriteFileAtomic(dir, "config.yml", []byte(fmt.Sprintf("writer: %d\n", i))) }(i)
	}
	for i := 0; i < n; i++ {
		if err := <-errs; err != nil {
			t.Errorf("a writer failed: %v", err)
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, "config.yml"))
	if err != nil || !strings.HasPrefix(string(data), "writer: ") {
		t.Errorf("the file holds %q (%v)", data, err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("%d entries in the folder, want only the file", len(entries))
	}
	if st, err := os.Stat(filepath.Join(dir, "config.yml")); err == nil && runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode().Perm())
	}
}
