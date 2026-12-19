package toolstore

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// zipFile is one entry of a test zip.
type zipFile struct {
	name string
	body string
	mode fs.FileMode // 0 means a plain file
}

func makeZip(t *testing.T, files ...zipFile) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range files {
		h := &zip.FileHeader{Name: f.name, Method: zip.Deflate}
		if f.mode != 0 {
			h.SetMode(f.mode)
		}
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(f.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeTarGz(t *testing.T, headers ...*tar.Header) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, h := range headers {
		body := h.Linkname
		if h.Typeflag == tar.TypeReg {
			h.Size = int64(len(body))
			h.Linkname = ""
		}
		if h.Mode == 0 {
			h.Mode = 0o644
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			if _, err := tw.Write([]byte(body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// dirWithPayload is a tar.gz whose second entry is a folder header that
// claims size bytes of content, followed by them. archive/tar will not
// write one, so the header of a plain file is turned into a folder header.
func dirWithPayload(t *testing.T, size int) []byte {
	t.Helper()
	var raw bytes.Buffer
	tw := tar.NewWriter(&raw)
	for _, h := range []*tar.Header{{Name: exeName(), Typeflag: tar.TypeReg, Mode: 0o644, Size: 1}, {Name: "d", Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(size)}} {
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(bytes.Repeat([]byte("x"), int(h.Size))); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	data := raw.Bytes()
	hdr := data[1024 : 1024+512] // the second header: after one header and one 512-byte block
	hdr[156] = tar.TypeDir
	copy(hdr[148:156], "        ")
	sum := 0
	for _, b := range hdr {
		sum += int(b)
	}
	copy(hdr[148:156], fmt.Sprintf("%06o\x00 ", sum))
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// reg is a tar header for a plain file; its body is carried in Linkname
// until makeTarGz writes it.
func reg(name, body string) *tar.Header {
	return &tar.Header{Name: name, Typeflag: tar.TypeReg, Linkname: body}
}

func hexSum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// server serves files by path over TLS; no test reaches a real network.
type server struct {
	*httptest.Server
	files map[string][]byte
	hits  atomic.Int64
}

func newServer(t *testing.T) *server {
	s := &server{files: map[string][]byte{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		s.hits.Add(1)
		data, ok := s.files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	})
	mux.HandleFunc("/truncated", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100000")
		_, _ = w.Write([]byte("only a little"))
	})
	mux.HandleFunc("/to-http", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://"+r.Host+"/fake.zip", http.StatusFound)
	})
	mux.HandleFunc("/to-https", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/fake.zip", http.StatusFound)
	})
	mux.HandleFunc("/loop", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/loop", http.StatusFound)
	})
	s.Server = httptest.NewTLSServer(mux)
	t.Cleanup(s.Close)
	return s
}

func exeName() string {
	if runtime.GOOS == "windows" {
		return "fakebk.exe"
	}
	return "fakebk"
}

func (s *server) store(t *testing.T) *Store {
	return &Store{Root: filepath.Join(t.TempDir(), "tools"), Client: s.Client(), Timeout: time.Minute,
		MaxDownload: 1 << 20, MaxUnpacked: 1 << 20}
}

func (s *server) entry(path string, data []byte, unpack, exe string) *Entry {
	return &Entry{Pack: "fake", Version: "1.5.0", Platform: CurrentPlatform(), URL: s.URL + path, SHA256: hexSum(data),
		Unpack: unpack, Executable: exe}
}

// assertNothingLeft checks that a failed install left no folder: no
// version folder, no pack folder and no temporary folder.
func assertNothingLeft(t *testing.T, st *Store) {
	t.Helper()
	entries, err := os.ReadDir(st.Root)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if len(names) > 0 {
		t.Errorf("the store holds %v after a failed install", names)
	}
}

func TestInstallZip(t *testing.T) {
	s := newServer(t)
	data := makeZip(t, zipFile{name: "bin/"}, zipFile{name: "bin/" + exeName(), body: "program"}, zipFile{name: "README.txt", body: "read me"})
	s.files["/fake.zip"] = data
	st := s.store(t)
	e := s.entry("/fake.zip", data, UnpackZip, "bin/"+exeName())
	got, err := st.Install(context.Background(), e)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(st.Root, "fake", "1.5.0", CurrentPlatform())
	if got.Dir != want || got.Executable != filepath.Join(want, "bin", exeName()) || got.ExecutableSHA256 != hexSum([]byte("program")) {
		t.Errorf("installed %+v", got)
	}
	if b, err := os.ReadFile(filepath.Join(want, "README.txt")); err != nil || string(b) != "read me" {
		t.Errorf("README: %q %v", b, err)
	}
	// Installing again never overwrites, and downloads nothing.
	hits := s.hits.Load()
	if _, err := st.Install(context.Background(), e); !errors.Is(err, ErrPresent) {
		t.Errorf("second install: %v", err)
	}
	if s.hits.Load() != hits {
		t.Error("a second install downloaded again")
	}
	if entries, _ := os.ReadDir(st.Root); len(entries) != 1 {
		t.Errorf("store root holds %d entries", len(entries))
	}
}

func TestInstallTarGzAndFile(t *testing.T) {
	s := newServer(t)
	tgz := makeTarGz(t, &tar.Header{Name: "./", Typeflag: tar.TypeDir, Mode: 0o755}, reg("./"+exeName(), "tarred"))
	s.files["/fake.tar.gz"] = tgz
	st := s.store(t)
	got, err := st.Install(context.Background(), s.entry("/fake.tar.gz", tgz, UnpackTarGz, exeName()))
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(got.Executable); string(b) != "tarred" {
		t.Errorf("executable holds %q", b)
	}
	bare := []byte("a bare program")
	s.files["/fakebk"] = bare
	e := s.entry("/fakebk", bare, UnpackFile, exeName())
	e.Version = "1.6.0"
	got, err = st.Install(context.Background(), e)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(got.Executable); string(b) != string(bare) || got.ExecutableSHA256 != hexSum(bare) {
		t.Errorf("bare file %q %+v", b, got)
	}
}

// TestInstallSetsExecutableBit checks, on Linux, that the named executable
// and nothing else is made executable.
func TestInstallSetsExecutableBit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no executable bit")
	}
	s := newServer(t)
	data := makeTarGz(t, reg("fakebk", "#!/not/run\n"), reg("lib/data.txt", "data"))
	s.files["/fake.tar.gz"] = data
	st := s.store(t)
	got, err := st.Install(context.Background(), s.entry("/fake.tar.gz", data, UnpackTarGz, "fakebk"))
	if err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(got.Executable); fi.Mode().Perm()&0o111 == 0 {
		t.Errorf("executable mode %v", fi.Mode())
	}
	if fi, _ := os.Stat(filepath.Join(got.Dir, "lib", "data.txt")); fi.Mode().Perm()&0o111 != 0 {
		t.Errorf("data file mode %v", fi.Mode())
	}
}

// TestInstallRefusals covers every refusal of a download or an archive:
// each fails with its reason and leaves no folder in the store.
func TestInstallRefusals(t *testing.T) {
	s := newServer(t)
	good := makeZip(t, zipFile{name: exeName(), body: "program"})
	s.files["/fake.zip"] = good
	big := makeZip(t, zipFile{name: exeName(), body: "program"}, zipFile{name: "zeros.bin", body: strings.Repeat("\x00", 2<<20)})
	s.files["/big.zip"] = big
	huge := bytes.Repeat([]byte("x"), 2<<20)
	s.files["/huge.bin"] = huge

	archives := map[string][]byte{
		"/slip.zip":           makeZip(t, zipFile{name: exeName(), body: "p"}, zipFile{name: "../evil.txt", body: "out"}),
		"/slip-deep.zip":      makeZip(t, zipFile{name: exeName(), body: "p"}, zipFile{name: "a/../../evil.txt", body: "out"}),
		"/abs.zip":            makeZip(t, zipFile{name: exeName(), body: "p"}, zipFile{name: "/evil.txt", body: "out"}),
		"/drive.zip":          makeZip(t, zipFile{name: exeName(), body: "p"}, zipFile{name: "C:/evil.txt", body: "out"}),
		"/backslash.zip":      makeZip(t, zipFile{name: exeName(), body: "p"}, zipFile{name: `..\evil.txt`, body: "out"}),
		"/symlink.zip":        makeZip(t, zipFile{name: exeName(), body: "p"}, zipFile{name: "link", body: "../../outside", mode: fs.ModeSymlink | 0o777}),
		"/twice.zip":          makeZip(t, zipFile{name: exeName(), body: "p"}, zipFile{name: exeName(), body: "q"}),
		"/no-exe.zip":         makeZip(t, zipFile{name: "other.txt", body: "p"}),
		"/exe-dir.zip":        makeZip(t, zipFile{name: exeName() + "/"}),
		"/slip.tar.gz":        makeTarGz(t, reg(exeName(), "p"), reg("../evil.txt", "out")),
		"/symlink.tar.gz":     makeTarGz(t, reg(exeName(), "p"), &tar.Header{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}),
		"/hardlink.tar.gz":    makeTarGz(t, reg(exeName(), "p"), &tar.Header{Name: "hard", Typeflag: tar.TypeLink, Linkname: exeName()}),
		"/device.tar.gz":      makeTarGz(t, reg(exeName(), "p"), &tar.Header{Name: "dev", Typeflag: tar.TypeChar, Devmajor: 1, Devminor: 3}),
		"/fifo.tar.gz":        makeTarGz(t, reg(exeName(), "p"), &tar.Header{Name: "pipe", Typeflag: tar.TypeFifo}),
		"/dir-payload.tar.gz": dirWithPayload(t, 2<<20),
		"/not-a-zip.zip":      []byte("this is not an archive"),
	}
	for p, data := range archives {
		s.files[p] = data
	}
	cases := []struct {
		name  string
		entry func() *Entry
		want  string
	}{
		{"wrong checksum", func() *Entry {
			e := s.entry("/fake.zip", good, UnpackZip, exeName())
			e.SHA256 = hexSum([]byte("something else"))
			return e
		}, "checksum mismatch"},
		{"truncated download", func() *Entry { return s.entry("/truncated", good, UnpackZip, exeName()) }, "cut short"},
		{"redirect to http", func() *Entry { return s.entry("/to-http", good, UnpackZip, exeName()) }, "redirect to a http URL"},
		{"redirect loop", func() *Entry { return s.entry("/loop", good, UnpackZip, exeName()) }, "redirects"},
		{"not found", func() *Entry { return s.entry("/none.zip", good, UnpackZip, exeName()) }, "404"},
		{"download above the limit", func() *Entry { return s.entry("/huge.bin", huge, UnpackFile, exeName()) }, "above the limit"},
		{"unpacked above the limit", func() *Entry { return s.entry("/big.zip", big, UnpackZip, exeName()) }, "unpacks to more than"},
		{"zip slip", func() *Entry { return s.entry("/slip.zip", archives["/slip.zip"], UnpackZip, exeName()) }, "leaves the folder"},
		{"zip slip, deeper", func() *Entry { return s.entry("/slip-deep.zip", archives["/slip-deep.zip"], UnpackZip, exeName()) }, "leaves the folder"},
		{"absolute name", func() *Entry { return s.entry("/abs.zip", archives["/abs.zip"], UnpackZip, exeName()) }, "has an absolute path, a drive or a backslash"},
		{"drive name", func() *Entry { return s.entry("/drive.zip", archives["/drive.zip"], UnpackZip, exeName()) }, "has an absolute path, a drive or a backslash"},
		{"backslash name", func() *Entry { return s.entry("/backslash.zip", archives["/backslash.zip"], UnpackZip, exeName()) }, "has an absolute path, a drive or a backslash"},
		{"zip symlink", func() *Entry { return s.entry("/symlink.zip", archives["/symlink.zip"], UnpackZip, exeName()) }, "symbolic link"},
		{"name twice", func() *Entry { return s.entry("/twice.zip", archives["/twice.zip"], UnpackZip, exeName()) }, "given twice"},
		{"no executable", func() *Entry { return s.entry("/no-exe.zip", archives["/no-exe.zip"], UnpackZip, exeName()) }, "holds no file"},
		{"executable is a folder", func() *Entry { return s.entry("/exe-dir.zip", archives["/exe-dir.zip"], UnpackZip, exeName()) }, "holds no file"},
		{"tar slip", func() *Entry { return s.entry("/slip.tar.gz", archives["/slip.tar.gz"], UnpackTarGz, exeName()) }, "leaves the folder"},
		{"tar symlink", func() *Entry { return s.entry("/symlink.tar.gz", archives["/symlink.tar.gz"], UnpackTarGz, exeName()) }, "symbolic link"},
		{"tar hard link", func() *Entry {
			return s.entry("/hardlink.tar.gz", archives["/hardlink.tar.gz"], UnpackTarGz, exeName())
		}, "hard link"},
		{"tar device", func() *Entry { return s.entry("/device.tar.gz", archives["/device.tar.gz"], UnpackTarGz, exeName()) }, "device file"},
		{"tar fifo", func() *Entry { return s.entry("/fifo.tar.gz", archives["/fifo.tar.gz"], UnpackTarGz, exeName()) }, "device file or pipe"},
		{"tar folder with content", func() *Entry {
			return s.entry("/dir-payload.tar.gz", archives["/dir-payload.tar.gz"], UnpackTarGz, exeName())
		}, "a folder with"},
		{"not an archive", func() *Entry { return s.entry("/not-a-zip.zip", archives["/not-a-zip.zip"], UnpackZip, exeName()) }, "not a zip"},
		{"other platform", func() *Entry {
			e := s.entry("/fake.zip", good, UnpackZip, exeName())
			e.Platform = "plan9-amd64"
			return e
		}, "this machine is"},
	}
	outside := filepath.Join(filepath.Dir(s.store(t).Root), "evil.txt")
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := s.store(t)
			_, err := st.Install(context.Background(), tc.entry())
			if err == nil {
				t.Fatal("installed")
			}
			if tc.want != "" && !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q, want %q", err, tc.want)
			}
			assertNothingLeft(t, st)
			for _, p := range []string{filepath.Join(filepath.Dir(st.Root), "evil.txt"), outside} {
				if _, err := os.Lstat(p); err == nil {
					t.Errorf("%s was written outside the store", p)
				}
			}
		})
	}
}

func TestInstallFollowsHTTPSRedirect(t *testing.T) {
	s := newServer(t)
	data := makeZip(t, zipFile{name: exeName(), body: "program"})
	s.files["/fake.zip"] = data
	if _, err := s.store(t).Install(context.Background(), s.entry("/to-https", data, UnpackZip, exeName())); err != nil {
		t.Fatal(err)
	}
}

func TestFetchRefusesHTTP(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("x")) }))
	defer plain.Close()
	dir := t.TempDir()
	if _, err := fetch(context.Background(), plain.Client(), plain.URL+"/x", filepath.Join(dir, "x"), 10); err == nil || !strings.Contains(err.Error(), "https only") {
		t.Errorf("http fetch: %v", err)
	}
}

func TestCleanPartial(t *testing.T) {
	st := &Store{Root: filepath.Join(t.TempDir(), "tools")}
	keep := filepath.Join(st.Root, "fake", "1.5.0", CurrentPlatform())
	left := filepath.Join(st.Root, partialPrefix+"123", "unpacked")
	for _, d := range []string{keep, left} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.CleanPartial(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("an installed version was removed: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(left)); err == nil {
		t.Error("the partial folder is still there")
	}
}
