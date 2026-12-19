// Package toolstore is the tool store: backend versions installed from
// a reviewed lock file, tools.lock.yaml, into the state folder as
// tools/<pack>/<version>/<platform>/. It parses the lock file strictly,
// downloads an entry's archive over https, checks its SHA-256 before
// anything is unpacked, unpacks it under fixed rules (no absolute paths, no
// "..", no links, no device files, a size bound) and moves the result into
// place with one rename. An installed version is never overwritten or
// removed here.
//
// The package installs only what a lock entry names. It runs no installer,
// no package manager and no program it unpacked. The format is in
// docs/pack-format.md section 7; the reasoning in docs/architecture.md
// section 10.1.
package toolstore

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"path"
	"regexp"
	"runtime"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/SeanSobey/tool-gateway/internal/pack"
)

// Schema is the accepted value of the lock file's `schema`.
const Schema = "tg-lock/v0"

// Unpack kinds.
const (
	UnpackZip   = "zip"
	UnpackTarGz = "tar.gz"
	// UnpackFile is a bare single file: the download is the executable.
	UnpackFile = "file"
)

// Platforms the lock file may name. Others are added when a lock file
// needs them.
var Platforms = []string{"windows-amd64", "linux-amd64"}

// CurrentPlatform is the platform this binary runs on, in the lock file's
// spelling (GOOS-GOARCH).
func CurrentPlatform() string { return runtime.GOOS + "-" + runtime.GOARCH }

// Supported reports whether a platform is one a lock file may name, so the
// tool store can install for it.
func Supported(platform string) bool { return contains(Platforms, platform) }

// Entry is one backend version for one platform.
type Entry struct {
	Pack       string
	Version    string
	Platform   string
	URL        string
	SHA256     string // 64 lower-case hex characters
	Unpack     string
	Executable string // a relative path with forward slashes
	// Line is the entry's line in the lock file.
	Line int
}

// Key names an entry: pack, version and platform.
func (e *Entry) Key() string { return e.Pack + "/" + e.Version + "/" + e.Platform }

// Lock is a parsed lock file.
type Lock struct {
	// File is the path it was read from; SHA256 the hash of its content.
	File    string
	SHA256  string
	Entries []*Entry
}

// ForPlatform returns the entries for one platform, in file order.
func (l *Lock) ForPlatform(platform string) []*Entry {
	if l == nil {
		return nil
	}
	var out []*Entry
	for _, e := range l.Entries {
		if e.Platform == platform {
			out = append(out, e)
		}
	}
	return out
}

// LoadLock reads and checks the lock file at file against the loaded packs.
// An empty file name means no lock file: an empty lock.
func LoadLock(file string, packs map[string]*pack.Pack) (*Lock, error) {
	if file == "" {
		return &Lock{}, nil
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("reading the lock file (tools.lock_file in config.yaml): %v", err)
	}
	return ParseLock(file, data, packs)
}

var (
	versionRe = regexp.MustCompile(`^\d{1,9}\.\d{1,9}\.\d{1,9}$`)
	sha256Re  = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
	segmentRe = regexp.MustCompile(`^[A-Za-z0-9._+-]+$`)
)

// lockError collects the problems of one lock file, each with its line.
type lockError struct {
	file     string
	problems []string
}

func (e *lockError) add(line int, field, format string, a ...any) {
	msg := fmt.Sprintf(format, a...)
	if field != "" {
		msg = field + ": " + msg
	}
	e.problems = append(e.problems, fmt.Sprintf("%s:%d: %s", e.file, line, msg))
}

func (e *lockError) Error() string { return strings.Join(e.problems, "\n") }

// entryFields are the fields of an entry; every one is required.
var entryFields = []string{"pack", "version", "platform", "url", "sha256", "unpack", "executable"}

// ParseLock checks a lock file's content. Every problem names the line it is
// on: an unknown or repeated field, a field missing, a pack that is not
// loaded or cannot be installed from the store, a version that is not
// MAJOR.MINOR.PATCH or that no grammar of the pack covers, a platform not
// in Platforms, a URL that is not https (or carries a user name), a sha256
// that is not 64 hex characters, an unpack kind not known, an executable
// path that is absolute, holds ".." or does not name the program the pack
// starts, and a second entry for the same pack, version and platform. A
// lock file with any problem is refused whole.
func ParseLock(file string, data []byte, packs map[string]*pack.Pack) (*Lock, error) {
	sum := sha256.Sum256(data)
	lock := &Lock{File: file, SHA256: hex.EncodeToString(sum[:])}
	le := &lockError{file: file}
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, fmt.Errorf("%s: %v", file, err)
	}
	if root.Kind != yaml.DocumentNode || len(root.Content) == 0 {
		return nil, fmt.Errorf("%s: the file is empty", file)
	}
	doc := root.Content[0]
	if doc.Kind != yaml.MappingNode {
		le.add(doc.Line, "", "the file must be a mapping with schema and tools")
		return nil, le
	}
	fields := mapping(le, doc, "", []string{"schema", "tools"})
	if n := fields["schema"]; n == nil {
		le.add(doc.Line, "schema", "is required")
	} else if n.Kind != yaml.ScalarNode || n.Value != Schema {
		le.add(n.Line, "schema", "must be %q", Schema)
	}
	tools := fields["tools"]
	switch {
	case tools == nil:
		le.add(doc.Line, "tools", "is required (an empty list is [])")
	case tools.Kind != yaml.SequenceNode:
		le.add(tools.Line, "tools", "must be a list")
	default:
		seen := map[string]int{}
		for i, item := range tools.Content {
			where := fmt.Sprintf("tools[%d]", i)
			if item.Kind != yaml.MappingNode {
				le.add(item.Line, where, "must be a mapping")
				continue
			}
			e := entry(le, item, where, packs)
			if e == nil {
				continue
			}
			if first, dup := seen[e.Key()]; dup {
				le.add(item.Line, where, "%s %s for %s is listed twice (first at line %d)", e.Pack, e.Version, e.Platform, first)
				continue
			}
			seen[e.Key()] = item.Line
			lock.Entries = append(lock.Entries, e)
		}
	}
	if len(le.problems) > 0 {
		return nil, le
	}
	return lock, nil
}

// mapping reads a mapping's keys, refusing unknown and repeated ones, and
// returns the value nodes by key.
func mapping(le *lockError, n *yaml.Node, where string, known []string) map[string]*yaml.Node {
	out := map[string]*yaml.Node{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		name := k.Value
		field := name
		if where != "" {
			field = where + "." + name
		}
		switch {
		case k.Kind != yaml.ScalarNode:
			le.add(k.Line, where, "a key must be a plain name")
		case !contains(known, name):
			le.add(k.Line, field, "unknown field")
		case out[name] != nil:
			le.add(k.Line, field, "given twice")
		default:
			out[name] = v
		}
	}
	return out
}

// entry checks one entry. It returns nil when the entry has a problem.
func entry(le *lockError, n *yaml.Node, where string, packs map[string]*pack.Pack) *Entry {
	before := len(le.problems)
	f := mapping(le, n, where, entryFields)
	val := map[string]string{}
	line := map[string]int{}
	for _, name := range entryFields {
		v := f[name]
		switch {
		case v == nil:
			le.add(n.Line, where+"."+name, "is required")
		case v.Kind != yaml.ScalarNode || v.Tag == "!!null" || strings.TrimSpace(v.Value) == "":
			le.add(v.Line, where+"."+name, "must be a non-empty text")
		default:
			val[name], line[name] = v.Value, v.Line
		}
	}
	if len(le.problems) > before {
		return nil
	}
	e := &Entry{Pack: val["pack"], Version: val["version"], Platform: val["platform"], URL: val["url"],
		SHA256: strings.ToLower(val["sha256"]), Unpack: val["unpack"], Executable: val["executable"], Line: n.Line}
	bad := func(name, format string, a ...any) { le.add(line[name], where+"."+name, format, a...) }

	p := packs[e.Pack]
	if p == nil {
		bad("pack", "no pack %q is loaded", e.Pack)
	}
	if !versionRe.MatchString(e.Version) {
		bad("version", "%q is not a version such as 1.2.3", e.Version)
	} else if p != nil && !coveredByGrammar(p, e.Version) {
		var ranges []string
		for _, g := range p.Grammars {
			ranges = append(ranges, g.Versions)
		}
		bad("version", "%s %s is outside every grammar range of the pack (%s)", e.Pack, e.Version, strings.Join(ranges, "; "))
	}
	if !contains(Platforms, e.Platform) {
		bad("platform", "%q is not one of %s", e.Platform, strings.Join(Platforms, ", "))
	}
	if msg := checkURL(e.URL); msg != "" {
		bad("url", "%s", msg)
	}
	if !sha256Re.MatchString(e.SHA256) {
		bad("sha256", "must be 64 hex characters")
	}
	switch e.Unpack {
	case UnpackZip, UnpackTarGz, UnpackFile:
	default:
		bad("unpack", "%q is not zip, tar.gz or file", e.Unpack)
	}
	if msg := checkRelPath(e.Executable); msg != "" {
		bad("executable", "%s", msg)
	} else if e.Unpack == UnpackFile && strings.Contains(e.Executable, "/") {
		bad("executable", "a bare file (unpack: file) is installed under its own name: give a file name, not a path")
	} else if p != nil && contains(Platforms, e.Platform) {
		if msg := checkProgram(p, e); msg != "" {
			bad("executable", "%s", msg)
		}
	}
	if p != nil && p.Adapter == pack.AdapterCLI && p.Executable != nil && (p.Executable.Java != nil || p.Executable.Script.Windows != nil || p.Executable.Script.Linux != nil) {
		bad("pack", "pack %s starts through an entry script or a Java launch form, which the tool store does not install (yet); use the host install", e.Pack)
	}
	if len(le.problems) > before {
		return nil
	}
	return e
}

// coveredByGrammar reports whether some grammar range of the pack covers
// version.
func coveredByGrammar(p *pack.Pack, version string) bool {
	for _, g := range p.Grammars {
		if ok, err := pack.VersionInRange(version, g.Versions); err == nil && ok {
			return true
		}
	}
	return false
}

// checkURL returns why a download URL is refused, or "".
func checkURL(raw string) string {
	u, err := url.Parse(raw)
	switch {
	case err != nil:
		return "is not a URL"
	case u.Scheme != "https":
		return "must be an https URL"
	case u.Host == "" || u.Hostname() == "":
		return "has no host"
	case u.User != nil:
		return "may not carry a user name or password"
	case u.Fragment != "":
		return "may not have a fragment"
	}
	return ""
}

// checkRelPath returns why an executable path is refused, or "": it must be
// relative, with forward slashes, and every segment a plain name (letters,
// digits, dot, dash, underscore, plus), never "." or "..".
func checkRelPath(p string) string {
	if strings.HasPrefix(p, "/") || strings.Contains(p, `\`) || strings.Contains(p, ":") {
		return fmt.Sprintf("%q must be a relative path with forward slashes", p)
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Sprintf("%q may not hold empty, \".\" or \"..\" segments", p)
		}
		if !segmentRe.MatchString(seg) {
			return fmt.Sprintf("%q holds a character other than letters, digits, '.', '-', '_' and '+'", p)
		}
	}
	return ""
}

// checkProgram returns why the executable does not name what the pack
// starts on the entry's platform, or "". A CLI's executable is the program
// pack.yaml names for that platform (executable.windows or .linux); an MCP
// pack's is the file its server starts from: server.script when the pack
// has one, else server.command (with .exe on Windows). Batch files and
// PowerShell scripts are never started (D55).
func checkProgram(p *pack.Pack, e *Entry) string {
	windows := strings.HasPrefix(e.Platform, "windows-")
	switch strings.ToLower(path.Ext(e.Executable)) {
	case ".bat", ".cmd", ".ps1":
		return fmt.Sprintf("%q is a batch file or script, which the gateway never starts (D55)", e.Executable)
	}
	base := path.Base(e.Executable)
	switch p.Adapter {
	case pack.AdapterCLI:
		if p.Executable == nil {
			return "the pack names no executable"
		}
		want := p.Executable.Linux
		if windows {
			want = p.Executable.Windows
		}
		if !strings.EqualFold(base, want) || (!windows && base != want) {
			return fmt.Sprintf("%q is not %s, the program pack %s starts on %s", e.Executable, want, p.ID, e.Platform)
		}
	case pack.AdapterMCP:
		if p.Server == nil {
			return "the pack names no server"
		}
		if p.Server.Script != "" {
			if e.Executable != p.Server.Script {
				return fmt.Sprintf("%q is not %s, the server.script pack %s starts", e.Executable, p.Server.Script, p.ID)
			}
			return ""
		}
		want := p.Server.Command
		if windows {
			want += ".exe"
		}
		if e.Executable != want {
			return fmt.Sprintf("%q is not %s, the server.command pack %s starts from its install folder on %s", e.Executable, want, p.ID, e.Platform)
		}
	default:
		return fmt.Sprintf("pack %s has adapter %q, which the tool store does not install", p.ID, p.Adapter)
	}
	return ""
}

// Packs lists the pack ids an entry list names, sorted.
func Packs(entries []*Entry) []string {
	seen := map[string]bool{}
	var out []string
	for _, e := range entries {
		if !seen[e.Pack] {
			seen[e.Pack] = true
			out = append(out, e.Pack)
		}
	}
	sort.Strings(out)
	return out
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}
