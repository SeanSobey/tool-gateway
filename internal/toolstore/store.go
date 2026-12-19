package toolstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/state"
)

// partialPrefix starts the name of a download's temporary folder inside the
// store. Such a folder is never a version: a core that stopped during a
// sync leaves one, and the next start removes it.
const partialPrefix = ".sync-"

// ErrPresent is returned by Install when the version's folder exists: an
// installed version is never overwritten.
var ErrPresent = errors.New("the version's folder already exists; an installed version is never overwritten")

// Store is the tool store under one folder (the state folder's tools).
type Store struct {
	// Root is the store's folder, <state folder>/tools.
	Root string
	// Client downloads; nil uses NewHTTPClient, which refuses internal
	// addresses (D92). A client given here is held to https and the
	// redirect rules (fetch) but is NOT given the internal-address guard:
	// tests pass the client of an httptest TLS server on 127.0.0.1 this
	// way. The core sets it only from its own Options, never from a
	// request or a file.
	Client *http.Client
	// Timeout bounds one download; MaxDownload one archive's size and
	// MaxUnpacked what it unpacks to.
	Timeout     time.Duration
	MaxDownload int64
	MaxUnpacked int64
}

// Dir is the folder a version is installed in:
// <root>/<pack>/<version>/<platform>.
func (s *Store) Dir(e *Entry) string {
	return filepath.Join(s.Root, e.Pack, e.Version, e.Platform)
}

// ExecutablePath is the entry's executable inside its folder.
func (s *Store) ExecutablePath(e *Entry) string {
	return filepath.Join(s.Dir(e), filepath.FromSlash(e.Executable))
}

// Present reports whether the version's folder exists. A link or a file in
// its place counts as present, so it is never replaced either.
func (s *Store) Present(e *Entry) bool {
	_, err := os.Lstat(s.Dir(e))
	return err == nil
}

// CleanPartial removes the temporary folders a sync left behind when its
// core stopped in the middle. It touches nothing else.
func (s *Store) CleanPartial() error {
	entries, err := os.ReadDir(s.Root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	for _, d := range entries {
		if d.IsDir() && strings.HasPrefix(d.Name(), partialPrefix) {
			errs = append(errs, state.RemoveTree(filepath.Join(s.Root, d.Name()), s.Root))
		}
	}
	return errors.Join(errs...)
}

// Installed is what Install put in place.
type Installed struct {
	Entry *Entry
	// Dir is the version's folder and Executable the program in it.
	Dir        string
	Executable string
	// ExecutableSHA256 is the hash of the executable as installed, in hex:
	// the core checks it again at every start.
	ExecutableSHA256 string
}

// Install installs one entry for this platform. It downloads the archive
// into a temporary folder inside the store, checks its SHA-256 against the
// lock entry before anything is unpacked, unpacks it there, checks that
// the executable is a plain file (and, on Linux, makes it executable), and
// then moves the unpacked folder into place with one rename. On any failure
// the temporary folder is removed and nothing is left under the version's
// name. A version whose folder exists is not touched (ErrPresent).
func (s *Store) Install(ctx context.Context, e *Entry) (*Installed, error) {
	if e.Platform != CurrentPlatform() {
		return nil, fmt.Errorf("%s is for %s, and this machine is %s", e.Key(), e.Platform, CurrentPlatform())
	}
	dest := s.Dir(e)
	if s.Present(e) {
		return nil, ErrPresent
	}
	if err := os.MkdirAll(s.Root, 0o700); err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp(s.Root, partialPrefix)
	if err != nil {
		return nil, err
	}
	defer func() { _ = state.RemoveTree(tmp, s.Root) }()

	timeout := s.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	dctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	archive := filepath.Join(tmp, "download")
	sum, err := fetch(dctx, s.Client, e.URL, archive, s.MaxDownload)
	if err != nil {
		if dctx.Err() != nil && ctx.Err() == nil {
			return nil, fmt.Errorf("the download did not finish within %s (tools.download_timeout)", timeout)
		}
		return nil, err
	}
	if sum != e.SHA256 {
		return nil, fmt.Errorf("checksum mismatch: the lock file says sha256 %s, the download is %s; nothing was unpacked", e.SHA256, sum)
	}
	tree := filepath.Join(tmp, "unpacked")
	if err := os.Mkdir(tree, 0o755); err != nil {
		return nil, err
	}
	if err := Unpack(e.Unpack, archive, tree, path.Base(e.Executable), s.MaxUnpacked); err != nil {
		return nil, err
	}
	exe := filepath.Join(tree, filepath.FromSlash(e.Executable))
	st, err := os.Lstat(exe)
	if err != nil || !st.Mode().IsRegular() {
		return nil, fmt.Errorf("the archive holds no file %s (executable in the lock file)", e.Executable)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(exe, 0o755); err != nil {
			return nil, err
		}
	}
	exeSum, err := HashFile(exe)
	if err != nil {
		return nil, err
	}

	// Into place. The parent folders are made now, so a failure before
	// this point leaves no folder named after the version.
	made, err := mkdirs(s.Root, filepath.Dir(dest))
	if err != nil {
		return nil, err
	}
	if s.Present(e) {
		removeEmpty(made, s.Root)
		return nil, ErrPresent
	}
	if err := state.Rename(tree, dest); err != nil {
		removeEmpty(made, s.Root)
		return nil, fmt.Errorf("moving the version into place: %v", err)
	}
	return &Installed{Entry: e, Dir: dest, Executable: s.ExecutablePath(e), ExecutableSHA256: exeSum}, nil
}

// mkdirs creates dir and any missing parents below root, and returns the
// folders it created, deepest last.
func mkdirs(root, dir string) ([]string, error) {
	var missing []string
	for d := dir; d != root && len(d) > len(root); d = filepath.Dir(d) {
		if _, err := os.Lstat(d); err == nil {
			break
		}
		missing = append([]string{d}, missing...)
	}
	for _, d := range missing {
		if err := os.Mkdir(d, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
			removeEmpty(missing, root)
			return nil, err
		}
	}
	return missing, nil
}

// removeEmpty removes folders mkdirs created, deepest first, while they are
// empty (os.Remove refuses a folder that is not).
func removeEmpty(dirs []string, root string) {
	for i := len(dirs) - 1; i >= 0; i-- {
		if state.RemoveFile(dirs[i], root) != nil {
			return
		}
	}
}

// HashFile is the SHA-256 of a file's content, in hex.
func HashFile(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
