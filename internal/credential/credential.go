// Package credential reads the secrets a connection's credential reference
// names (decision D52), for the environment of that connection's
// MCP server process and nothing else.
//
// Two providers hold secrets:
//
//   - os_store: the operating system's credential store, the Windows
//     Credential Manager, behind the Store interface. Each variable of a
//     reference is one generic credential whose name the gateway derives from
//     the reference's id (Target), so a reference can never name another
//     program's entry. Tests use NewMemory and never touch the real store.
//   - env_file: an env file the reference names (NAME=value lines), from which
//     only the reference's variables are read.
//
// A reference with the host provider holds nothing. Secrets are returned to
// the caller only; this package never logs or stores them.
package credential

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"
)

// ErrNotFound means the store holds no secret under the name.
var ErrNotFound = errors.New("no such credential")

// ErrUnsupported means the operating system's credential store is not
// available on this platform.
var ErrUnsupported = errors.New("the operating system's credential store is available on Windows only for now")

// Store is an operating system credential store. Get returns ErrNotFound for
// a name it does not hold; Delete of such a name is not an error.
type Store interface {
	Get(target string) (string, error)
	Set(target, secret string) error
	Delete(target string) error
}

// TargetPrefix starts the name of every entry the gateway writes.
const TargetPrefix = "tg/"

// Target is the name under which an os_store reference keeps one variable:
// tg/<reference id>/<variable>. The reference id is the gateway's own, so
// the name is the gateway's alone.
func Target(refID, variable string) string {
	return TargetPrefix + refID + "/" + variable
}

// VariableRe is what a credential variable's name must look like.
var VariableRe = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)

// MaxSecret caps a secret's length, in bytes.
const MaxSecret = 8192

// MaxVariables caps how many variables one reference supplies.
const MaxVariables = 32

// CheckSecret refuses a secret that could not be passed in an environment
// variable as given: empty or only white space (decision D134: a
// value of spaces or tabs is a mistake, never a secret, and is refused with
// the same message), longer than MaxSecret, not UTF-8, or holding a control
// character. The error never quotes the secret.
func CheckSecret(s string) error {
	switch {
	case strings.TrimSpace(s) == "":
		return errors.New("the secret is empty")
	case len(s) > MaxSecret:
		return fmt.Errorf("the secret is longer than %d bytes", MaxSecret)
	case !utf8.ValidString(s):
		return errors.New("the secret is not valid UTF-8")
	case strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f }):
		return errors.New("the secret holds a control character")
	}
	return nil
}

// Memory is a Store held in memory, for tests. After FailWrites(true), Set
// and Delete fail, as a store that refuses would.
type Memory struct {
	mu   sync.Mutex
	m    map[string]string
	fail bool
}

// FailWrites makes Set and Delete fail (true) or work again (false).
func (s *Memory) FailWrites(fail bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fail = fail
}

// errRefused is what a Memory store with FailWrites returns.
var errRefused = errors.New("the store refused (test)")

// NewMemory returns an empty Memory store.
func NewMemory() *Memory { return &Memory{m: map[string]string{}} }

// Get returns the secret under target.
func (s *Memory) Get(target string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.m[target]
	if !ok {
		return "", ErrNotFound
	}
	return v, nil
}

// Set stores secret under target.
func (s *Memory) Set(target, secret string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail {
		return errRefused
	}
	s.m[target] = secret
	return nil
}

// Delete removes target.
func (s *Memory) Delete(target string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail {
		return errRefused
	}
	delete(s.m, target)
	return nil
}

// Names lists the names held, sorted (tests).
func (s *Memory) Names() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.m))
	for k := range s.m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// MaxEnvFile caps the size of an env file, in bytes.
const MaxEnvFile = 1 << 20

// normalizePath checks a path, of an env file or of a folder env files may
// be in, and returns it in this platform's form: forward slashes become the
// platform's separator (C:/envs/x.env and C:\envs\x.env are the same path,
// as config.yaml writes them). Before anything is converted it refuses an
// empty or too long path, a control character, and a network or device
// path (\host\share, //host/share, \?\, \.\, \??\ and mixed forms);
// after, a relative path (C:file and \file included on Windows), and a path
// that is not clean, saying which rule it broke: a . or .. part, a doubled
// separator, or a trailing separator.
func normalizePath(p, what string) (string, error) {
	switch {
	case p == "" || len(p) > 1024:
		return "", fmt.Errorf("the %s's path is empty or longer than 1024 characters", what)
	case strings.ContainsFunc(p, func(r rune) bool { return r < 0x20 || r == 0x7f }):
		return "", fmt.Errorf("the %s's path holds a control character", what)
	case strings.HasPrefix(p, `\`) || strings.HasPrefix(p, "//") || strings.HasPrefix(p, `\??\`) || strings.HasPrefix(p, `/\`) || strings.HasPrefix(p, `\/`):
		return "", fmt.Errorf("the %s's path is a network or device path; only a local path is allowed", what)
	}
	q := filepath.FromSlash(p)
	if !filepath.IsAbs(q) {
		return "", fmt.Errorf("the %s's path must be absolute", what)
	}
	sep := string(filepath.Separator)
	rest := strings.TrimPrefix(q[len(filepath.VolumeName(q)):], sep)
	if rest != "" {
		parts := strings.Split(rest, sep)
		for i, part := range parts {
			switch {
			case part == "." || part == "..":
				return "", fmt.Errorf("the %s's path holds a %q part; give the path without it", what, part)
			case part == "" && i == len(parts)-1:
				return "", fmt.Errorf("the %s's path ends with a separator; leave it out", what)
			case part == "":
				return "", fmt.Errorf("the %s's path holds a doubled separator", what)
			}
		}
	}
	if filepath.Clean(q) != q {
		return "", fmt.Errorf("the %s's path is not in its plain form (%s)", what, filepath.Clean(q))
	}
	return q, nil
}

// CheckEnvFileDir checks a folder config.yaml allows env files in
// (credentials.env_file_dirs, D60) by the same rules as a file's path, and
// returns it in this platform's form.
func CheckEnvFileDir(p string) (string, error) { return normalizePath(p, "env file folder") }

// openEnvFile opens an env file an env_file reference names and checks that
// it may be read (decision D60): the path is a plain local absolute
// path, and the file, opened, is a regular file whose real path (every
// symbolic link, junction and mount point resolved, from the open handle)
// lies inside the real path of one of dirs. The check is made on the handle
// the file is then read from, so the file cannot be swapped between the
// check and the read. dirs are the folders config.yaml lists; with none, no
// env file may be read.
func openEnvFile(p string, dirs []string) (*os.File, error) {
	p, err := normalizePath(p, "env file")
	if err != nil {
		return nil, err
	}
	if len(dirs) == 0 {
		return nil, errors.New("no folder is allowed for env files: list one under credentials.env_file_dirs in config.yaml")
	}
	// Lexically first, before anything is opened: a path outside every
	// folder is refused without touching it, so a link on that path (to a
	// network share, say) is never followed. The real path is checked
	// again on the open handle below.
	lexical := false
	for _, d := range dirs {
		lexical = lexical || lexicallyInside(p, d)
	}
	if !lexical {
		return nil, errNotInside
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, fmt.Errorf("the env file cannot be read: %w", errors.Unwrap(err))
	}
	fail := func(err error) (*os.File, error) { f.Close(); return nil, err }
	st, err := f.Stat()
	if err != nil {
		return fail(fmt.Errorf("the env file cannot be read: %w", errors.Unwrap(err)))
	}
	if !st.Mode().IsRegular() {
		return fail(errors.New("the env file is not a regular file"))
	}
	real, err := finalPath(f)
	if err != nil {
		return fail(fmt.Errorf("the env file's real path cannot be worked out: %v", err))
	}
	for _, d := range dirs {
		if inside(real, d) {
			return f, nil
		}
	}
	return fail(errNotInside)
}

// errNotInside refuses an env file outside every allowed folder.
var errNotInside = errors.New("the env file is not inside a folder credentials.env_file_dirs in config.yaml lists (checked on the path as given, then on its real path with links and junctions resolved)")

// lexicallyInside reports whether the clean path p names something below
// the folder d, by the paths alone: whole path elements, so C:envs never
// admits C:envs-other, and without regard to case on Windows.
func lexicallyInside(p, d string) bool {
	d, err := normalizePath(d, "folder")
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(d, p)
	return err == nil && rel != "." && rel != ".." && !filepath.IsAbs(rel) && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// inside reports whether real, a resolved path, lies below the folder d once
// d too is resolved.
func inside(real, d string) bool {
	d, err := normalizePath(d, "folder")
	if err != nil {
		return false
	}
	df, err := os.Open(d)
	if err != nil {
		return false
	}
	defer df.Close()
	if st, err := df.Stat(); err != nil || !st.IsDir() {
		return false
	}
	rd, err := finalPath(df)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(rd, real)
	return err == nil && rel != "." && rel != ".." && !filepath.IsAbs(rel) && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// CheckEnvFile checks that an env_file reference may name p (D60): the
// checks of openEnvFile, made when the reference is created. It returns
// the path in this platform's form, which the reference stores.
func CheckEnvFile(p string, dirs []string) (string, error) {
	f, err := openEnvFile(p, dirs)
	if err != nil {
		return "", err
	}
	f.Close()
	return normalizePath(p, "env file")
}

// EnvFileStamp is the size and modification time of an env file that passes
// CheckEnvFile, for a server's fingerprint; "" when it does not pass, so a
// path outside the allowed folders is never even looked at.
func EnvFileStamp(p string, dirs []string) string {
	f, err := openEnvFile(p, dirs)
	if err != nil {
		return ""
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return ""
	}
	return st.ModTime().UTC().Format("2006-01-02T15:04:05.000000000Z") + " " + fmt.Sprint(st.Size())
}

// ReadEnvFile reads the named variables from an env file and returns them.
// The file is read as NAME=value lines: blank lines and lines starting with
// # are skipped, an optional "export " before the name is allowed, a value in
// double quotes may use \" \\ and \n, a value in single quotes is taken as it
// is, and an unquoted value ends at " #" and has its ends trimmed. Only the
// named variables are kept. A named variable that is missing, given twice or
// empty, or a line naming one that cannot be read, is an error naming the
// variable and the line, never the value. The file must be a regular file
// of at most MaxEnvFile bytes, inside a folder of dirs (openEnvFile), and
// is checked again on every read.
func ReadEnvFile(path string, dirs, names []string) (map[string]string, error) {
	f, err := openEnvFile(path, dirs)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxEnvFile+1))
	if err != nil {
		return nil, errors.New("the env file cannot be read")
	}
	if len(data) > MaxEnvFile {
		return nil, fmt.Errorf("the env file is larger than %d bytes", MaxEnvFile)
	}
	want := map[string]bool{}
	for _, n := range names {
		want[n] = true
	}
	out := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64*1024), MaxEnvFile)
	line := 0
	for sc.Scan() {
		line++
		text := strings.TrimSpace(strings.TrimSuffix(sc.Text(), "\r"))
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		text = strings.TrimPrefix(text, "export ")
		name, raw, ok := strings.Cut(text, "=")
		name = strings.TrimSpace(name)
		if !ok || !want[name] {
			continue
		}
		if _, dup := out[name]; dup {
			return nil, fmt.Errorf("the env file gives %s twice (line %d)", name, line)
		}
		val, err := envValue(strings.TrimSpace(raw))
		if err != nil {
			return nil, fmt.Errorf("the env file's line %d, for %s: %v", line, name, err)
		}
		if err := CheckSecret(val); err != nil {
			return nil, fmt.Errorf("the env file's line %d, for %s: %v", line, name, err)
		}
		out[name] = val
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("the env file cannot be read: %v", err)
	}
	var missing []string
	for _, n := range names {
		if _, ok := out[n]; !ok {
			missing = append(missing, n)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return nil, fmt.Errorf("the env file does not give %s", strings.Join(missing, ", "))
	}
	return out, nil
}

// envValue reads one value as ReadEnvFile describes.
func envValue(raw string) (string, error) {
	switch {
	case strings.HasPrefix(raw, `"`):
		var b strings.Builder
		for i := 1; i < len(raw); i++ {
			c := raw[i]
			switch {
			case c == '\\' && i+1 < len(raw):
				i++
				switch raw[i] {
				case '"', '\\':
					b.WriteByte(raw[i])
				case 'n':
					b.WriteByte('\n')
				default:
					b.WriteByte('\\')
					b.WriteByte(raw[i])
				}
			case c == '"':
				rest := strings.TrimSpace(raw[i+1:])
				if rest != "" && !strings.HasPrefix(rest, "#") {
					return "", errors.New("text after the closing quote")
				}
				return b.String(), nil
			default:
				b.WriteByte(c)
			}
		}
		return "", errors.New("no closing double quote")
	case strings.HasPrefix(raw, `'`):
		end := strings.Index(raw[1:], `'`)
		if end < 0 {
			return "", errors.New("no closing single quote")
		}
		rest := strings.TrimSpace(raw[end+2:])
		if rest != "" && !strings.HasPrefix(rest, "#") {
			return "", errors.New("text after the closing quote")
		}
		return raw[1 : end+1], nil
	}
	if i := strings.Index(raw, " #"); i >= 0 {
		raw = raw[:i]
	}
	return strings.TrimSpace(raw), nil
}

// CheckLocalPath checks a program's path config.yaml names (runtimes.java,
// D61) by the same rules as D60's paths: a plain, local, absolute path, with
// forward slashes or the platform's separator, and returns it in this
// platform's form. what names the path in errors.
func CheckLocalPath(p, what string) (string, error) { return normalizePath(p, what) }

// NoStore is a Store that refuses every call with err: a docker-mode core's
// stand-in for the operating system's store, which it never uses.
func NoStore(err error) Store { return noStore{err} }

type noStore struct{ err error }

func (s noStore) Get(string) (string, error) { return "", s.err }
func (s noStore) Set(string, string) error   { return s.err }
func (s noStore) Delete(string) error        { return s.err }
