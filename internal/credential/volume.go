package credential

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/SeanSobey/tool-gateway/internal/state"
)

// Volume is the volume_store provider (docker mode): secrets set through
// the core's API, kept as files under one folder of the state folder
// (<state>/secrets/<reference id>/<variable>, files 0600 in folders 0700).
// In a container the state folder is the developer's own Docker volume, so
// this is a guard-rail store, as the Windows Credential Manager is in local
// mode: it keeps secrets out of the database, the API, the logs and the
// agent's working folder, and anyone who can open a shell in the container
// can read them (threat model section 3, mode 2). It is not encrypted.
//
// Names are the same as os_store's, tg/<reference id>/<variable>; a name of
// any other shape is refused before a path is made from it, so no name can
// reach outside the folder.
type Volume struct {
	// Root is the folder the secrets are kept in. It is created, 0700, on
	// the first Set.
	Root string
}

// SecretsDir is the volume store's folder inside the state folder.
const SecretsDir = "secrets"

// refIDRe is what a reference id must look like to name a folder: the
// gateway's own ids (26 characters of Crockford base 32), with room for
// other plain ids.
var refIDRe = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z_-]{0,63}$`)

// path turns a name into the file that holds it, or refuses it.
func (v *Volume) path(target string) (string, string, error) {
	rest, ok := strings.CutPrefix(target, TargetPrefix)
	ref, variable, ok2 := strings.Cut(rest, "/")
	if !ok || !ok2 || !refIDRe.MatchString(ref) || !VariableRe.MatchString(variable) || len(variable) > 128 {
		return "", "", errors.New("the volume store takes only names of the form tg/<reference id>/<variable>")
	}
	if v.Root == "" {
		return "", "", errors.New("the volume store has no folder")
	}
	dir := filepath.Join(v.Root, ref)
	return dir, filepath.Join(dir, variable), nil
}

// errNotPlain is openNoFollow's refusal of a link, a junction or any other
// entry that is not a plain folder or a regular file.
var errNotPlain = errors.New("not a plain folder or regular file")

// refDir checks a reference's folder before anything in it is read, written
// or removed: it must be a plain folder, not a symbolic link or a
// junction, so a planted secrets/<ref> link to another reference's folder
// is never used. An error for a folder that does not exist wraps
// os.ErrNotExist.
func refDir(dir, target string) error {
	st, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("the volume store cannot read %s: %w", target, errors.Unwrap(err))
	}
	if st.Mode().Type() != fs.ModeDir {
		return fmt.Errorf("the volume store's folder for %s is not a plain folder (a link is refused)", target)
	}
	return nil
}

// Get returns the secret kept under target, or ErrNotFound. Links are
// refused: the reference's folder and the entry are checked with
// Lstat before anything is opened, then opened in a way that cannot follow a
// link swapped in between (openNoFollow), and the opened file must be a
// regular file. A link to another connection's secret, or to any file
// outside, is never read as this one.
func (v *Volume) Get(target string) (string, error) {
	dir, file, err := v.path(target)
	if err != nil {
		return "", err
	}
	if err := refDir(dir, target); errors.Is(err, os.ErrNotExist) {
		return "", ErrNotFound
	} else if err != nil {
		return "", err
	}
	notRegular := fmt.Errorf("the volume store's entry for %s is not a regular file", target)
	st, err := os.Lstat(file)
	if errors.Is(err, os.ErrNotExist) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("the volume store cannot read %s: %w", target, errors.Unwrap(err))
	}
	if !st.Mode().IsRegular() {
		return "", notRegular
	}
	f, err := openNoFollow(dir, filepath.Base(file))
	if errors.Is(err, os.ErrNotExist) {
		return "", ErrNotFound
	}
	if errors.Is(err, errNotPlain) {
		return "", notRegular
	}
	if err != nil {
		return "", fmt.Errorf("the volume store cannot read %s: %w", target, errors.Unwrap(err))
	}
	defer f.Close()
	st, err = f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return "", notRegular
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxSecret+1))
	if err != nil {
		return "", fmt.Errorf("the volume store cannot read %s", target)
	}
	if len(data) > MaxSecret {
		return "", fmt.Errorf("the volume store's entry for %s is longer than %d bytes", target, MaxSecret)
	}
	return string(data), nil
}

// Set keeps secret under target: written to a temporary file, 0600, then
// renamed into place, so a reader never sees half a secret.
func (v *Volume) Set(target, secret string) error {
	file, name, err := v.writeTemp(target, secret)
	if err != nil {
		return err
	}
	if err := state.Rename(name, file); err != nil {
		_ = state.RemoveFile(name, v.Root)
		return fmt.Errorf("the volume store cannot write %s", target)
	}
	return nil
}

// ErrExists is what Create returns when the store already holds the name.
var ErrExists = errors.New("the volume store already holds it")

// Create keeps secret under target only when the store holds nothing under
// it yet: the secret is written whole to a temporary file, 0600, which is
// then hard-linked into place, which fails when the name exists (an
// exclusive create, so of two writers racing exactly one wins and a reader
// never sees half a secret). It returns ErrExists when the name is taken,
// and errors.ErrUnsupported when the file system has no hard links.
func (v *Volume) Create(target, secret string) error {
	file, name, err := v.writeTemp(target, secret)
	if err != nil {
		return err
	}
	defer func() { _ = state.RemoveFile(name, v.Root) }()
	lerr := os.Link(name, file)
	switch {
	case lerr == nil:
		return nil
	case errors.Is(lerr, fs.ErrExist):
		return ErrExists
	}
	// The name may have appeared while the link failed for another reason.
	if _, err := os.Lstat(file); err == nil {
		return ErrExists
	}
	return fmt.Errorf("the volume store cannot create %s exclusively: %w", target, errors.ErrUnsupported)
}

// writeTemp checks the name and the secret, makes the reference's folder
// (refusing a link) and writes the secret to a temporary file in it. It
// returns the entry's file and the temporary file's name.
func (v *Volume) writeTemp(target, secret string) (string, string, error) {
	dir, file, err := v.path(target)
	if err != nil {
		return "", "", err
	}
	if err := CheckSecret(secret); err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", fmt.Errorf("the volume store cannot create its folder for %s: %w", target, errors.Unwrap(err))
	}
	// MkdirAll accepts a link to a folder: refused, so a secret is never
	// written into another reference's folder through one.
	if err := refDir(dir, target); err != nil {
		return "", "", err
	}
	tmp, err := os.CreateTemp(dir, ".set-*")
	if err != nil {
		return "", "", fmt.Errorf("the volume store cannot write %s: %w", target, errors.Unwrap(err))
	}
	name := tmp.Name()
	_ = tmp.Chmod(0o600)
	_, werr := tmp.WriteString(secret)
	cerr := tmp.Close()
	if werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = state.RemoveFile(name, v.Root)
		return "", "", fmt.Errorf("the volume store cannot write %s", target)
	}
	return file, name, nil
}

// Delete removes the secret kept under target, and its reference's folder
// once that is empty. A name it does not hold is not an error. Removal goes
// through the state package's guarded helper, inside Root only.
func (v *Volume) Delete(target string) error {
	dir, file, err := v.path(target)
	if err != nil {
		return err
	}
	// Never through a link: another reference's secret would be removed.
	if err := refDir(dir, target); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if err := state.RemoveFile(file, v.Root); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("the volume store cannot remove %s", target)
	}
	if entries, err := os.ReadDir(dir); err == nil && len(entries) == 0 {
		_ = state.RemoveFile(dir, v.Root)
	}
	return nil
}
