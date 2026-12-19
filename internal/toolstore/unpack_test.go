package toolstore

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

// The archive shapes review listed as #7 (threat model B1): each is
// refused, or unpacked safely inside the version's folder, and a refusal
// leaves nothing in the store.

// installArchive serves data at urlPath and installs it in a fresh store
// with fakebk as the executable.
func installArchive(t *testing.T, s *server, urlPath string, data []byte, kind string) (*Store, *Installed, error) {
	t.Helper()
	s.files[urlPath] = data
	st := s.store(t)
	got, err := st.Install(context.Background(), s.entry(urlPath, data, kind, exeName()))
	return st, got, err
}

// zipAndTar is the same plain files as a zip and as a tar.gz; files with a
// name tar cannot carry (a NUL) are left out of the tar.
func zipAndTar(t *testing.T, names ...string) map[string][]byte {
	t.Helper()
	var zf []zipFile
	var th []*tar.Header
	for _, n := range names {
		zf = append(zf, zipFile{name: n, body: "body of " + n})
		th = append(th, reg(n, "body of "+n))
	}
	out := map[string][]byte{UnpackZip: makeZip(t, zf...)}
	if !strings.ContainsRune(strings.Join(names, ""), 0) {
		out[UnpackTarGz] = makeTarGz(t, th...)
	}
	return out
}

// caseInsensitive reports whether the file system under dir folds case.
func caseInsensitive(t *testing.T, dir string) bool {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "CaseProbe"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := os.Lstat(filepath.Join(dir, "caseprobe"))
	return err == nil
}

// TestUnpackCaseCollision: two names that differ only in case. On a file
// system that folds case the second is the first again, and is refused as
// a name given twice (the file is created exclusively, never replaced); on
// one that does not, both are written, each with its own content.
func TestUnpackCaseCollision(t *testing.T) {
	s := newServer(t)
	folds := caseInsensitive(t, t.TempDir())
	for kind, data := range zipAndTar(t, exeName(), "Tool.exe", "tool.exe") {
		t.Run(kind, func(t *testing.T) {
			st, got, err := installArchive(t, s, "/case."+kind, data, kind)
			if folds {
				if err == nil || !strings.Contains(err.Error(), "given twice") {
					t.Fatalf("case-folding file system: %v", err)
				}
				assertNothingLeft(t, st)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, n := range []string{"Tool.exe", "tool.exe"} {
				if b, err := os.ReadFile(filepath.Join(got.Dir, n)); err != nil || string(b) != "body of "+n {
					t.Errorf("%s holds %q (%v)", n, b, err)
				}
			}
		})
	}
}

// TestUnpackReservedNamesAndStreams: Windows device names (any case, with
// and without an extension, in a subfolder) and alternate data streams.
// A stream name has a colon and is refused on every platform. A device
// name is refused where Go's filepath.IsLocal calls it one (Windows; with
// an extension only on Windows versions that still reserve it); elsewhere
// it is an ordinary name and is written as a plain file inside the
// version's folder. Either way nothing is written anywhere else.
func TestUnpackReservedNamesAndStreams(t *testing.T) {
	s := newServer(t)
	reserved := []string{"CON", "con", "Con.txt", "nul.txt", "NUL", "nul", "COM1", "com1.log", "LPT9", "aux", "AUX.h",
		"CONIN$", "CON ", "bin/CON", "bin/nul.txt", "PRN.tar.gz"}
	streams := []string{"file:stream", "file::$DATA", exeName() + ":hidden", "bin/x:y"}
	i := 0
	for _, name := range reserved {
		for kind, data := range zipAndTar(t, exeName(), name) {
			i++
			t.Run(kind+" "+name, func(t *testing.T) {
				st, got, err := installArchive(t, s, "/reserved-"+strconv.Itoa(i)+"."+kind, data, kind)
				if !filepath.IsLocal(filepath.FromSlash(name)) {
					if err == nil || !strings.Contains(err.Error(), "is not a plain name inside the folder") {
						t.Fatalf("reserved name refused by this platform: %v", err)
					}
					assertNothingLeft(t, st)
					t.Log("a device name here: refused")
					return
				}
				if err != nil {
					t.Fatalf("an ordinary name on this platform: %v", err)
				}
				t.Log("an ordinary name here: written as a plain file")
				p := filepath.Join(got.Dir, filepath.FromSlash(name))
				if fi, err := os.Lstat(p); err != nil || !fi.Mode().IsRegular() {
					t.Fatalf("%s is not a plain file in the version's folder: %v", name, err)
				}
				if b, _ := os.ReadFile(p); string(b) != "body of "+name {
					t.Errorf("%s holds %q", name, b)
				}
			})
		}
	}
	for _, name := range streams {
		for kind, data := range zipAndTar(t, exeName(), name) {
			i++
			t.Run(kind+" "+name, func(t *testing.T) {
				st, _, err := installArchive(t, s, "/stream-"+strconv.Itoa(i)+"."+kind, data, kind)
				if err == nil || !strings.Contains(err.Error(), "has an absolute path, a drive or a backslash") {
					t.Fatalf("stream name: %v", err)
				}
				assertNothingLeft(t, st)
			})
		}
	}
}

// TestUnpackControlCharacters: a NUL (zip only: tar cannot carry one) or
// any other control character in a name is refused on every platform, and
// the message shows the name without it.
func TestUnpackControlCharacters(t *testing.T) {
	s := newServer(t)
	names := []string{"a\x00b", "a\x01b", "esc\x1b[31mred", "line\nbreak", "car\rriage", "tab\tname", "del\x7f",
		"bin/\x1b]0;title\x07", "dir\x1b/file"}
	i := 0
	for _, name := range names {
		for kind, data := range zipAndTar(t, exeName(), name) {
			i++
			t.Run(kind+" "+printable(name), func(t *testing.T) {
				st, _, err := installArchive(t, s, "/control-"+strconv.Itoa(i)+"."+kind, data, kind)
				if err == nil || !strings.Contains(err.Error(), "has a control character in its name") {
					t.Fatalf("control character: %v", err)
				}
				if strings.IndexFunc(err.Error(), isControl) >= 0 {
					t.Errorf("the message carries a control character: %q", err)
				}
				assertNothingLeft(t, st)
			})
		}
	}
}

// TestUnpackPlantedSymlink: a link planted in the folder before unpacking
// (by anything running as the same user, A9) would carry the writes
// outside it. Unpack refuses a folder that is not empty, or is itself a
// link, before it writes anything. Install always unpacks into a folder it
// has just created, so this is Unpack's own check.
func TestUnpackPlantedSymlink(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(root, "outside")
	if err := os.Mkdir(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	archives := zipAndTar(t, "bin/evil.txt", exeName())
	paths := map[string]string{}
	for kind, data := range archives {
		paths[kind] = filepath.Join(root, "archive."+kind)
		if err := os.WriteFile(paths[kind], data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// The emptiness check itself, with a plain file: needs no privilege.
	for kind, archive := range paths {
		t.Run(kind+" file inside the folder", func(t *testing.T) {
			dest := filepath.Join(t.TempDir(), "dest")
			if err := os.Mkdir(dest, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dest, "planted"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			err := Unpack(kind, archive, dest, exeName(), 1<<20)
			if err == nil || !strings.Contains(err.Error(), "is not empty") {
				t.Fatalf("planted file: %v", err)
			}
			if _, err := os.Lstat(filepath.Join(dest, "bin")); err == nil {
				t.Error("unpacked into a folder that was not empty")
			}
		})
	}
	if err := os.Symlink(outside, filepath.Join(root, "probe")); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("creating a symbolic link needs a privilege or developer mode on Windows: %v", err)
		}
		t.Fatal(err)
	}
	for kind, archive := range paths {
		t.Run(kind+" link inside the folder", func(t *testing.T) {
			dest := filepath.Join(t.TempDir(), "dest")
			if err := os.Mkdir(dest, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, filepath.Join(dest, "bin")); err != nil {
				t.Fatal(err)
			}
			err := Unpack(kind, archive, dest, exeName(), 1<<20)
			if err == nil || !strings.Contains(err.Error(), "is not empty") {
				t.Fatalf("planted link: %v", err)
			}
			assertEmpty(t, outside)
		})
		t.Run(kind+" folder is a link", func(t *testing.T) {
			dest := filepath.Join(t.TempDir(), "dest")
			if err := os.Symlink(outside, dest); err != nil {
				t.Fatal(err)
			}
			err := Unpack(kind, archive, dest, exeName(), 1<<20)
			if err == nil || !strings.Contains(err.Error(), "is not a plain folder") {
				t.Fatalf("folder is a link: %v", err)
			}
			assertEmpty(t, outside)
		})
	}
}

func assertEmpty(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) > 0 {
		t.Errorf("%s holds %d entries: a write left the folder", dir, len(entries))
	}
}

// TestUnpackEntryBound: an archive with more than MaxEntries entries is
// refused. It is built cheaply: after the executable, entries naming the
// archive's own root folder ("./"), which count but write nothing.
func TestUnpackEntryBound(t *testing.T) {
	s := newServer(t)

	var zbuf bytes.Buffer
	zw := zip.NewWriter(&zbuf)
	w, err := zw.Create(exeName())
	if err == nil {
		_, err = w.Write([]byte("p"))
	}
	for i := 0; err == nil && i < MaxEntries; i++ {
		_, err = zw.CreateHeader(&zip.FileHeader{Name: "./", Method: zip.Store})
	}
	if err == nil {
		err = zw.Close()
	}
	if err != nil {
		t.Fatal(err)
	}

	var tbuf bytes.Buffer
	gz, _ := gzip.NewWriterLevel(&tbuf, gzip.BestSpeed)
	tw := tar.NewWriter(gz)
	err = tw.WriteHeader(&tar.Header{Name: exeName(), Typeflag: tar.TypeReg, Mode: 0o644, Size: 1})
	if err == nil {
		_, err = tw.Write([]byte("p"))
	}
	for i := 0; err == nil && i < MaxEntries; i++ {
		err = tw.WriteHeader(&tar.Header{Name: "./", Typeflag: tar.TypeDir, Mode: 0o755})
	}
	if err == nil {
		err = tw.Close()
	}
	if err == nil {
		err = gz.Close()
	}
	if err != nil {
		t.Fatal(err)
	}

	for kind, data := range map[string][]byte{UnpackZip: zbuf.Bytes(), UnpackTarGz: tbuf.Bytes()} {
		t.Run(kind, func(t *testing.T) {
			s.files["/many."+kind] = data
			st := s.store(t)
			st.MaxDownload = 64 << 20
			_, err := st.Install(context.Background(), s.entry("/many."+kind, data, kind, exeName()))
			if err == nil || !strings.Contains(err.Error(), "holds more than 200000 entries") {
				t.Fatalf("entry bound: %v", err)
			}
			assertNothingLeft(t, st)
		})
	}
}

// TestInstallRedirectToAnotherHost documents what an injected client does
// with a redirect to another host: it follows it, as long as it stays on
// https (fetch's httpsOnly). The internal-address guard (D92) is part of
// NewHTTPClient only, so this test's client reaches a second local server.
func TestInstallRedirectToAnotherHost(t *testing.T) {
	data := makeZip(t, zipFile{name: exeName(), body: "program"})
	var otherHits atomic.Int64
	other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		otherHits.Add(1)
		_, _ = w.Write(data)
	}))
	defer other.Close()
	first := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/fake.zip", http.StatusFound)
	}))
	defer first.Close()
	if first.URL == other.URL {
		t.Fatal("the two servers share an address")
	}
	s := &server{Server: first}
	st := s.store(t) // first.Client() trusts the certificate every httptest server shares
	got, err := st.Install(context.Background(), s.entry("/elsewhere", data, UnpackZip, exeName()))
	if err != nil {
		t.Fatalf("an https redirect to another host on an injected client: %v", err)
	}
	if otherHits.Load() != 1 || got.ExecutableSHA256 != hexSum([]byte("program")) {
		t.Errorf("served %d times, installed %+v", otherHits.Load(), got)
	}
}
