package client

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/wire"
	"github.com/SeanSobey/tool-gateway/internal/xfer"
)

// File transfer on the client (decisions D148 and D153;
// architecture.md section 10.1, "Twg writes", "File transfer"; threat model
// A25, A26, C14). The client reads a file only for a flag its own compiled
// table names (FileRow), never one a core, a plan or a pack names; only
// inside its roots (the working folder, unless it is a folder that must not
// be one, such as a dot folder of the profile, and the temp folder's
// tg-files); never through a link, a junction
// or a hard link, never a dot file or folder, never anything under TG_HOME
// or the client's own folder, and only with an extension the flag's kinds
// take. The file is opened once, its size taken from the open handle, read
// through a limit and refused if it changed. The argument goes to the core
// as a placeholder (tg-file:<n>), the bytes beside it. A file the backend
// writes (tg-out:<n>) comes back as bytes, and the client writes it only to
// the path the caller's own argument named, by a temporary file and a
// rename in the same folder.

// FileRow is one row of the client's file table: a flag of a command whose
// value is a file the client reads (direction in) or writes (out).
type FileRow struct {
	// Pack is the pack's command word, as the caller types it (twg).
	Pack string
	// Command is the command's path (confluence content update).
	Command string
	// Long and Short are the flag's names with their dashes; Short may be
	// empty. The client knows the --long=value form too.
	Long, Short string
	// Direction is xfer.DirIn or xfer.DirOut.
	Direction string
	// Kinds are the kinds of file the flag takes (xfer.KindText...).
	Kinds []string
	// MaxBytes caps the file; at most xfer.MaxFileBytes.
	MaxBytes int64
}

// ShippedFileRows is the table compiled into tg: twg's Confluence body and
// edit files and its output file (D153). TestShippedFileRowsMatchTwg checks
// it against the shipped twg grammar once that grammar has the flags.
var ShippedFileRows = []FileRow{
	{Pack: "twg", Command: "confluence content update", Long: "--body-file", Direction: xfer.DirIn, Kinds: []string{xfer.KindText}, MaxBytes: xfer.MaxFileBytes},
	{Pack: "twg", Command: "confluence content update", Long: "--edits-file", Direction: xfer.DirIn, Kinds: []string{xfer.KindJSON}, MaxBytes: xfer.MaxFileBytes},
	{Pack: "twg", Command: "confluence content create", Long: "--body-file", Direction: xfer.DirIn, Kinds: []string{xfer.KindText}, MaxBytes: xfer.MaxFileBytes},
	{Pack: "twg", Command: "confluence content get", Long: "--output-file", Direction: xfer.DirOut, Kinds: []string{xfer.KindJSON, xfer.KindHTML}, MaxBytes: xfer.MaxFileBytes},
	{Pack: "twg", Command: "confluence content update", Long: "--output-file", Direction: xfer.DirOut, Kinds: []string{xfer.KindJSON, xfer.KindHTML}, MaxBytes: xfer.MaxFileBytes},
	{Pack: "twg", Command: "confluence content create", Long: "--output-file", Direction: xfer.DirOut, Kinds: []string{xfer.KindJSON, xfer.KindHTML}, MaxBytes: xfer.MaxFileBytes},
}

// TempRootName is the folder under the temp folder that is a root for files
// (%TEMP%\tg-files on Windows, $TMPDIR/tg-files on Linux). tg never makes
// it: the caller (or the publish tools) does.
const TempRootName = "tg-files"

// FileError refuses a file argument before anything is sent: exit 120. The
// message names the flag and the rule, never the file's content.
type FileError struct {
	Flag string
	Msg  string
}

func (e *FileError) Error() string {
	if e.Flag == "" {
		return "refused (file): " + e.Msg
	}
	return "refused (file): " + e.Flag + ": " + e.Msg
}

// fileEnv is what the client's file rules read from the machine. The client
// fills it (Client.fileEnv); a test builds its own.
type fileEnv struct {
	rows []FileRow
	// wd is the working folder.
	wd string
	// tempDir is the temp folder; its tg-files is a root.
	tempDir string
	// home is TG_HOME, the state folder; clientDir the folder tg is in;
	// profile the person's profile folder, from the system (osProfile), ""
	// when it could not be had. A test sets it directly.
	home, clientDir, profile string
	hooks                    xfer.Hooks
	// afterWalk is a test hook: called after a path's parts were looked at
	// and before the file is opened. afterOutWalk and beforeRename are test
	// hooks in writeOut: after the output's path was looked at again, and
	// after the temporary file was written, before the output folder's
	// real path is checked and the file renamed.
	afterWalk, afterOutWalk, beforeRename func()
	// computed by roots
	rootList         []fileRoot
	workWhy, tempWhy string
	done             bool
}

// fileRoot is a root folder: the path as the client found it, and its real
// path (every junction, link and short name resolved, xfer.RealDir), which
// every check is made on and which is opened as the os.Root.
type fileRoot struct {
	given, real string
}

// forms are the forms of a folder every comparison is made with: its path
// as given, cleaned, and its real path when it exists. A folder reached
// through a junction is therefore known by both names.
func forms(p string) []string {
	if p == "" {
		return nil
	}
	out := []string{filepath.Clean(p)}
	if r, err := xfer.RealDir(p); err == nil && r != out[0] {
		out = append(out, r)
	}
	return out
}

// anySameOrAbove reports whether any form of a is any form of b or a
// folder above it.
func anySameOrAbove(as, bs []string) bool {
	for _, a := range as {
		for _, b := range bs {
			if sameOrAbove(a, b) {
				return true
			}
		}
	}
	return false
}

// underAny reports whether p lies inside any form of a folder.
func underAny(p string, dirs []string) bool {
	for _, d := range dirs {
		if under(p, d) {
			return true
		}
	}
	return false
}

// fileEnv is the client's file rules on this machine.
func (c *Client) fileEnv() *fileEnv {
	rows := c.FileRows
	if rows == nil {
		rows = ShippedFileRows
	}
	wd, _ := os.Getwd()
	// The profile from the system, never from USERPROFILE or HOME, which
	// the caller sets; "" when it cannot be had, and then the working
	// folder is no root.
	profile, err := osProfile()
	if err != nil {
		profile = ""
	}
	clientDir := ""
	if c.Exe != "" {
		clientDir = filepath.Dir(c.Exe)
	}
	return &fileEnv{rows: rows, wd: wd, tempDir: os.TempDir(), home: c.Dir, clientDir: clientDir, profile: profile}
}

// outTarget is where an output file goes: a path inside a root, from the
// caller's own argument.
type outTarget struct {
	index    int
	flag     string
	root     fileRoot
	rel      string
	maxBytes int64
}

// attached is a command with its files: the arguments with placeholders, the
// files to send, and where each output goes.
type attached struct {
	args  []string
	files []wire.File
	outs  []*outTarget
}

// sameOrAbove reports whether folder a is folder b or a folder above it.
func sameOrAbove(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(a), filepath.Clean(b))
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

// under reports whether p lies inside folder dir (or is it).
func under(p, dir string) bool { return sameOrAbove(dir, p) }

// hiddenPart reports whether a part of p, from below folder base down to p
// itself, is a dot part (.docker.ssh) or a Windows short name
// (CLAUDE~1). base "" means every part of p.
func hiddenPart(p, base string) bool {
	rel := p
	if base != "" {
		x, err := filepath.Rel(base, p)
		if err != nil || !filepath.IsLocal(x) {
			return false
		}
		rel = x
	} else {
		rel = p[len(filepath.VolumeName(p)):]
	}
	for _, seg := range strings.FieldsFunc(rel, func(r rune) bool { return r < 0x80 && isSep(byte(r)) }) {
		if strings.HasPrefix(seg, ".") || xfer.ShortName(seg) {
			return true
		}
	}
	return false
}

// inProfileDot reports whether any form of a folder lies under any form of
// the profile with a dot part or a short name between the profile and it:
// the profile's own .docker.ssh.aws.claude.vscode (or CLAUDE~1),
// where tools keep credentials and settings. A dot part above or outside
// the profile (a worktree under a repository's .claude\worktrees) is not
// one.
func inProfileDot(dirs, profiles []string) bool {
	for _, d := range dirs {
		for _, p := range profiles {
			if hiddenPart(d, p) {
				return true
			}
		}
	}
	return false
}

// whyInProfileDot is the refusal for a root in a dot folder of the profile.
const whyInProfileDot = "it is inside a dot folder of the profile (a part between the profile folder and it starts with a dot or is a short (8.3) name, such as .docker, .ssh or .claude), where tools keep credentials and settings"

// workRootRefusal says why the working folder may not be a root, or "": its
// real path cannot be had, the profile folder cannot be had from the
// system, or it is a drive or file system root, the profile folder or a
// folder above it, inside a dot folder of the profile, TG_HOME or a folder
// above it, or the folder tg itself is in. Each is judged on the working
// folder's path as given and its real path, against the other folder's
// path as given and its real path, so a junction on either side
// (C:\Documents and Settings, a short name) changes nothing.
func (fe *fileEnv) workRootRefusal(wd string) (string, string) {
	wd = filepath.Clean(wd)
	if !filepath.IsAbs(wd) {
		return "it is not an absolute path", ""
	}
	real, err := xfer.RealDir(wd)
	if err != nil {
		return "its real path cannot be had", ""
	}
	wds := []string{wd, real}
	profiles := forms(fe.profile)
	switch {
	case filepath.Dir(wd) == wd || filepath.Dir(real) == real:
		return "it is a drive root", ""
	case fe.profile == "":
		return "the profile folder cannot be had from the system, so it cannot be told whether the working folder is the profile, above it or in one of its dot folders", ""
	case anySameOrAbove(wds, profiles):
		return "it is the profile folder or a folder above it", ""
	case inProfileDot(wds, profiles):
		return whyInProfileDot, ""
	case anySameOrAbove(wds, forms(fe.home)):
		return "it is TG_HOME (the state folder) or a folder above it", ""
	case fe.clientDir != "" && anySameOrAbove(wds, forms(fe.clientDir)) && anySameOrAbove(forms(fe.clientDir), wds):
		return "it is the folder tg itself is in", ""
	}
	return "", real
}

// roots are the folders files may be in: the working folder when it may be
// one, and the temp folder's tg-files when it is a plain folder, not
// TG_HOME or above it, and not inside a dot folder of the profile, each
// with its real path. When the profile cannot be had, tg-files is a root
// only if no part of its real path is a dot part or a short name, since it
// cannot be told where the profile is.
func (fe *fileEnv) roots() []fileRoot {
	if fe.done {
		return fe.rootList
	}
	fe.done = true
	if fe.wd != "" {
		if why, real := fe.workRootRefusal(fe.wd); why == "" {
			fe.rootList = append(fe.rootList, fileRoot{given: filepath.Clean(fe.wd), real: real})
		} else {
			fe.workWhy = why
		}
	}
	if fe.tempDir != "" {
		tmp := filepath.Join(fe.tempDir, TempRootName)
		if fi, err := os.Lstat(tmp); err == nil && fi.Mode().Type() == fs.ModeDir && !xfer.IsReparse(fi) {
			real, err := xfer.RealDir(tmp)
			switch {
			case err != nil:
				fe.tempWhy = "its real path cannot be had"
			case anySameOrAbove([]string{tmp, real}, forms(fe.home)):
				fe.tempWhy = "it is TG_HOME (the state folder) or a folder above it"
			case fe.profile == "" && hiddenPart(real, ""):
				fe.tempWhy = "the profile folder cannot be had from the system, and a part of its real path starts with a dot or is a short (8.3) name"
			case fe.profile != "" && inProfileDot([]string{tmp, real}, forms(fe.profile)):
				fe.tempWhy = whyInProfileDot
			default:
				fe.rootList = append(fe.rootList, fileRoot{given: tmp, real: real})
			}
		}
	}
	return fe.rootList
}

// rootsText names the roots for a refusal.
func (fe *fileEnv) rootsText() string {
	s := "the working folder and the temp folder's " + TempRootName
	if fe.workWhy != "" {
		s += " (the working folder is not one here: " + fe.workWhy + ")"
	}
	if fe.tempWhy != "" {
		s += " (the temp folder's " + TempRootName + " is not one here: " + fe.tempWhy + ")"
	}
	return s
}

// leadingWords are the arguments before the first that starts with a dash.
func leadingWords(args []string) []string {
	for i, a := range args {
		if strings.HasPrefix(a, "-") {
			return args[:i]
		}
	}
	return args
}

// attach finds the file flags of the command args names (args[0] is the
// pack's command word), reads each file going in and checks each path an
// output goes to, and returns the arguments with each file's value replaced
// by its placeholder. Any argument the caller typed that already starts
// like a placeholder is refused. A command with no row in the table is sent
// as it is.
func (fe *fileEnv) attach(args []string) (*attached, error) {
	for _, a := range args {
		v := a
		if strings.HasPrefix(a, "-") {
			if _, after, ok := strings.Cut(a, "="); ok {
				v = after
			}
		}
		if xfer.HasPlaceholderPrefix(v) {
			return nil, &FileError{Msg: "an argument starts with " + xfer.InPrefix + " or " + xfer.OutPrefix + ", which only tg itself puts in a request"}
		}
	}
	at := &attached{args: args}
	if len(args) == 0 {
		return at, nil
	}
	words := leadingWords(args[1:])
	var rows []FileRow
	n := 0
	for _, r := range fe.rows {
		path := strings.Fields(r.Command)
		if r.Pack != args[0] || len(path) > len(words) || !slices.Equal(words[:len(path)], path) {
			continue
		}
		if len(path) > n {
			n, rows = len(path), nil
		}
		if len(path) == n {
			rows = append(rows, r)
		}
	}
	if len(rows) == 0 {
		return at, nil
	}
	out := append([]string(nil), args[:1+n]...)
	rest := args[1+n:]
	given := map[string]bool{}
	outPaths := map[string]bool{}
	index := 0
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if a == "--" {
			out = append(out, rest[i:]...)
			break
		}
		row, val, joined := matchRow(rows, a)
		if row == nil {
			out = append(out, a)
			continue
		}
		if !joined {
			if i+1 >= len(rest) {
				out = append(out, a) // the core says the value is missing
				continue
			}
			i++
			val = rest[i]
		}
		if given[row.Long] {
			return nil, &FileError{Flag: row.Long, Msg: "is given more than once"}
		}
		given[row.Long] = true
		if index >= xfer.MaxFiles {
			return nil, &FileError{Flag: row.Long, Msg: fmt.Sprintf("a command takes at most %d files", xfer.MaxFiles)}
		}
		root, rel, err := fe.resolve(row, val)
		if err != nil {
			return nil, &FileError{Flag: row.Long, Msg: err.Error()}
		}
		name := filepath.ToSlash(rel)
		if _, err := xfer.CheckName(name, row.Direction); err != nil {
			return nil, &FileError{Flag: row.Long, Msg: err.Error()}
		}
		wf := wire.File{Index: index, Flag: row.Long, Direction: row.Direction, Name: name}
		if fe.afterWalk != nil {
			fe.afterWalk()
		}
		if row.Direction == xfer.DirIn {
			data, err := fe.readIn(row, root, rel)
			if err != nil {
				return nil, &FileError{Flag: row.Long, Msg: err.Error()}
			}
			sum := sha256.Sum256(data)
			wf.Data, wf.Bytes, wf.SHA256 = data, int64(len(data)), "sha256:"+hex.EncodeToString(sum[:])
		} else {
			key := strings.ToLower(filepath.Join(root.real, rel))
			if outPaths[key] {
				return nil, &FileError{Flag: row.Long, Msg: "two output files name the same path"}
			}
			outPaths[key] = true
			at.outs = append(at.outs, &outTarget{index: index, flag: row.Long, root: root, rel: rel, maxBytes: rowMax(row)})
		}
		at.files = append(at.files, wf)
		ph := xfer.Placeholder(row.Direction, index)
		if joined {
			out = append(out, a[:strings.IndexByte(a, '=')+1]+ph)
		} else {
			out = append(out, a, ph)
		}
		index++
	}
	at.args = out
	return at, nil
}

// matchRow finds the row whose flag a is: --long, --long=value or -s. joined
// is true for --long=value, with its value.
func matchRow(rows []FileRow, a string) (*FileRow, string, bool) {
	for i := range rows {
		r := &rows[i]
		switch {
		case a == r.Long:
			return r, "", false
		case strings.HasPrefix(a, r.Long+"="):
			return r, a[len(r.Long)+1:], true
		case r.Short != "" && a == r.Short:
			return r, "", false
		}
	}
	return nil, "", false
}

// rowMax is a row's size limit, never above xfer.MaxFileBytes.
func rowMax(r *FileRow) int64 {
	if r.MaxBytes <= 0 || r.MaxBytes > xfer.MaxFileBytes {
		return xfer.MaxFileBytes
	}
	return r.MaxBytes
}

// isSep reports whether c separates path parts here: / everywhere, and \ on
// Windows.
func isSep(c byte) bool { return c == '/' || (runtime.GOOS == "windows" && c == '\\') }

// resolve checks a path as the caller typed it and finds its root: it
// returns the root and the path inside it. Refused: an empty path; a
// control, bidirectional or invisible character; a network or device path
// (\\host\share, \\?\, \\.\, \??\); a drive-relative path (C:name) or one
// from the root of the current drive (\name); any part that CheckSegment
// refuses (.., a dot file or folder, a colon, a device name); a path
// outside every root; one under TG_HOME or tg's own folder; an extension
// the flag's kinds do not take; and a path that crosses a link, a junction
// or anything but a plain folder. A file going in must be a plain file; an
// output's path may not exist yet, or be a plain file it replaces. Roots,
// TG_HOME, tg's folder and the profile are compared both as given and by
// their real paths; the parts are looked at under the root's real path.
func (fe *fileEnv) resolve(row *FileRow, p string) (fileRoot, string, error) {
	if p == "" {
		return fileRoot{}, "", errors.New("the path is empty")
	}
	if why := xfer.UnsafePathText(p); why != "" {
		return fileRoot{}, "", errors.New(why)
	}
	if strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, "//") || strings.HasPrefix(p, `\??\`) || strings.HasPrefix(p, `/\`) || strings.HasPrefix(p, `\/`) {
		return fileRoot{}, "", errors.New("a network or device path (\\\\host\\share, \\\\?\\, \\\\.\\) is never used")
	}
	rest := p
	if runtime.GOOS == "windows" {
		vol := filepath.VolumeName(p)
		switch {
		case vol != "" && (len(p) == len(vol) || !isSep(p[len(vol)])):
			return fileRoot{}, "", errors.New("a drive-relative path (a drive letter with no separator after it) is never used")
		case vol == "" && isSep(p[0]):
			return fileRoot{}, "", errors.New("a path from the root of the current drive, with no drive letter, is never used")
		}
		rest = p[len(vol):]
	}
	// Every part as typed, before anything is cleaned away (..).
	if rest == "" {
		return fileRoot{}, "", errors.New("the path names no file")
	}
	// A relative path is all below the working folder: every part is
	// checked. An absolute one names the root's own folders too, which may
	// be short names (a temp folder often is): there only what cleaning
	// would hide (".", "..", an empty part) is refused here, and the parts
	// below the root are checked in full once it is found.
	absTyped := filepath.IsAbs(p)
	for i, seg := range splitParts(rest) {
		if seg == "" && i == 0 && isSep(rest[0]) {
			continue // the leading separator of an absolute path
		}
		if absTyped && seg != "" && !strings.HasPrefix(seg, ".") {
			continue
		}
		if err := xfer.CheckSegment(seg); err != nil {
			return fileRoot{}, "", err
		}
	}
	abs := filepath.Clean(p)
	if !absTyped {
		if fe.wd == "" {
			return fileRoot{}, "", errors.New("the working folder cannot be read")
		}
		abs = filepath.Join(fe.wd, p)
	}
	if err := fe.notProtected(abs); err != nil {
		return fileRoot{}, "", err
	}
	var root fileRoot
	rel := ""
	for _, r := range fe.roots() {
		for _, base := range []string{r.real, r.given} {
			if x, err := filepath.Rel(base, abs); err == nil && x != "." && filepath.IsLocal(x) {
				root, rel = r, x
				break
			}
		}
		if rel != "" {
			break
		}
	}
	if rel == "" {
		return fileRoot{}, "", errors.New("the path is outside " + fe.rootsText())
	}
	for _, seg := range strings.Split(rel, string(filepath.Separator)) {
		if err := xfer.CheckSegment(seg); err != nil {
			return fileRoot{}, "", err
		}
	}
	kind := xfer.KindOf(row.Direction, filepath.Ext(rel))
	if kind == "" || !slices.Contains(row.Kinds, kind) {
		var exts []string
		for _, e := range xfer.Extensions(row.Direction) {
			if slices.Contains(row.Kinds, xfer.KindOf(row.Direction, e)) {
				exts = append(exts, e)
			}
		}
		return fileRoot{}, "", fmt.Errorf("the extension is not one this flag takes (%s)", strings.Join(exts, " "))
	}
	if err := walk(root.real, rel, row.Direction); err != nil {
		return fileRoot{}, "", err
	}
	return root, rel, nil
}

// notProtected refuses a path under TG_HOME or tg's own folder, by either
// folder's path as given or its real path.
func (fe *fileEnv) notProtected(p string) error {
	if underAny(p, forms(fe.home)) {
		return errors.New("the path is under TG_HOME, the gateway's state folder")
	}
	if underAny(p, forms(fe.clientDir)) {
		return errors.New("the path is in the folder tg itself is in")
	}
	return nil
}

// errRealPath refuses a file or folder whose real path, from its open
// handle, is not where the checks said: a junction, link or short name put
// in its path, or a path that cannot be had at all (fail closed).
var errRealPath = errors.New("its real path, read from the open file, is not a plain path inside its root (a junction, link or short name in its way, or a path that cannot be read); it is never used")

// checkReal checks the real path of an open file or folder, from its
// handle (xfer.FinalPath): inside the root's real path (the root itself
// only when folderOK), every part below the root passing CheckSegment (no
// dot or short-name part), and not under TG_HOME or tg's own folder.
func (fe *fileEnv) checkReal(root fileRoot, f *os.File, folderOK bool) error {
	real, err := xfer.FinalPath(f)
	if err != nil {
		return errRealPath
	}
	rel, err := filepath.Rel(root.real, filepath.Clean(real))
	if err != nil || !filepath.IsLocal(rel) && rel != "." {
		return errRealPath
	}
	if rel == "." {
		if !folderOK {
			return errRealPath
		}
		return nil
	}
	for _, seg := range strings.Split(rel, string(filepath.Separator)) {
		if xfer.CheckSegment(seg) != nil {
			return errRealPath
		}
	}
	if fe.notProtected(real) != nil {
		return errRealPath
	}
	return nil
}

// splitParts splits a path at its separators, keeping empty parts.
func splitParts(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if isSep(s[i]) {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}

// walk looks at every part of rel below root without following anything:
// each folder must be a plain folder (not a link, junction or other reparse
// point); the last part, for a file going in, a plain file; for an output,
// absent or a plain file.
func walk(root, rel, dir string) error {
	segs := strings.Split(rel, string(filepath.Separator))
	cur := root
	for i, seg := range segs {
		cur = filepath.Join(cur, seg)
		fi, err := os.Lstat(cur)
		last := i == len(segs)-1
		switch {
		case last && dir == xfer.DirOut && errors.Is(err, fs.ErrNotExist):
			return nil
		case errors.Is(err, fs.ErrNotExist):
			if last {
				return errors.New("the file does not exist")
			}
			return errors.New("a folder on the path does not exist")
		case err != nil:
			return errors.New("the path cannot be looked at")
		case !last && (fi.Mode().Type() != fs.ModeDir || xfer.IsReparse(fi)):
			return errors.New("a part of the path is a link, a junction or not a plain folder")
		case last && (!fi.Mode().IsRegular() || xfer.IsReparse(fi)):
			if dir == xfer.DirOut {
				return errors.New("the output path is a folder, a link, a junction or a device, which is never written")
			}
			return errors.New("the path is not a plain file (a link, junction, folder or device)")
		}
	}
	return nil
}

// readIn reads a file going in, once, inside its root, and checks its text.
// The os.Root is opened on the root's real path, and the open file's real
// path is checked before it is read (checkReal).
func (fe *fileEnv) readIn(row *FileRow, root fileRoot, rel string) ([]byte, error) {
	r, err := os.OpenRoot(root.real)
	if err != nil {
		return nil, errors.New("the folder the file is in cannot be opened")
	}
	defer r.Close()
	h := fe.hooks
	h.Check = func(f *os.File) error { return fe.checkReal(root, f, false) }
	data, err := xfer.ReadFile(r, rel, rowMax(row), h)
	if err != nil {
		return nil, err
	}
	kind := xfer.KindOf(row.Direction, filepath.Ext(rel))
	if err := xfer.CheckContent(kind, data); err != nil {
		return nil, err
	}
	return data, nil
}

// save writes the output files the core returned, each only to the path the
// caller's own argument gave for its index (a file for any other index is
// refused, whatever the core says), after checking its size and SHA-256 and
// the path again: through a temporary file in the same folder and a rename,
// replacing a plain file there, never a folder, link, junction or device.
// It returns an error for each file it did not write, and for each output
// the command asked for that did not come back.
func (fe *fileEnv) save(at *attached, files []wire.OutFile) []error {
	var errs []error
	done := map[int]bool{}
	for _, f := range files {
		var t *outTarget
		for _, o := range at.outs {
			if o.index == f.Index {
				t = o
			}
		}
		switch {
		case t == nil:
			errs = append(errs, &FileError{Msg: fmt.Sprintf("the core returned file %d, which no output flag of this command asked for; nothing was written for it", f.Index)})
			continue
		case done[f.Index]:
			errs = append(errs, &FileError{Flag: t.flag, Msg: "the core returned the file twice; it was written once"})
			continue
		}
		done[f.Index] = true
		sum := sha256.Sum256(f.Data)
		switch {
		case int64(len(f.Data)) != f.Bytes || "sha256:"+hex.EncodeToString(sum[:]) != f.SHA256:
			errs = append(errs, &FileError{Flag: t.flag, Msg: "the returned file does not match its size and SHA-256; it was not written"})
			continue
		case int64(len(f.Data)) > t.maxBytes:
			errs = append(errs, &FileError{Flag: t.flag, Msg: fmt.Sprintf("the returned file is %d bytes, more than the %d allowed; it was not written", len(f.Data), t.maxBytes)})
			continue
		}
		if err := fe.writeOut(t, f.Data); err != nil {
			errs = append(errs, &FileError{Flag: t.flag, Msg: err.Error() + "; it was not written"})
		}
	}
	// An output the command asked for that did not come back: never
	// reported as done, so a file already at that path is not taken for
	// this run's result.
	for _, t := range at.outs {
		if !done[t.index] {
			errs = append(errs, &FileError{Flag: t.flag, Msg: "no file came back from the backend, so nothing was written; a file already at that path is not this run's output"})
		}
	}
	return errs
}

// writeOut writes data to an output's path inside its root: the path is
// looked at again, the data goes to a new temporary file in the same folder,
// and the temporary file is renamed over the path.
//
// The os.Root is the root's real path. The temporary file's real path is
// checked from its handle before anything is written to it, and the output
// folder's real path from its own handle right before the rename
// (checkReal): a junction or link put in the path after the first look is
// never written through.
func (fe *fileEnv) writeOut(t *outTarget, data []byte) error {
	if err := walk(t.root.real, t.rel, xfer.DirOut); err != nil {
		return err
	}
	r, err := os.OpenRoot(t.root.real)
	if err != nil {
		return errors.New("the folder the file goes in cannot be opened")
	}
	defer r.Close()
	if fe.afterOutWalk != nil {
		fe.afterOutWalk()
	}
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	tmpRel := filepath.Join(filepath.Dir(t.rel), "tg-"+hex.EncodeToString(b)+".tmp")
	f, err := r.OpenFile(tmpRel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return errors.New("a temporary file cannot be made beside the output")
	}
	removeTmp := func() {
		_ = state.RemoveFile(filepath.Join(t.root.real, tmpRel), filepath.Join(t.root.real, filepath.Dir(t.rel)))
	}
	werr := fe.checkReal(t.root, f, false)
	if werr == nil {
		_, werr = f.Write(data)
	}
	if cerr := f.Close(); werr == nil && cerr != nil {
		werr = errors.New("the temporary file cannot be written")
	}
	if werr != nil {
		removeTmp()
		return werr
	}
	if fe.beforeRename != nil {
		fe.beforeRename()
	}
	// The path once more, right before the rename: a folder, link or
	// device put there in the meantime is never replaced, and the folder
	// the rename goes into is where the checks said. Between this check
	// and the rename itself os.Root still follows a link inside the root
	// (threat model A26, residual).
	if fi, err := r.Lstat(t.rel); err == nil && (!fi.Mode().IsRegular() || xfer.IsReparse(fi)) {
		removeTmp()
		return errors.New("the output path is a folder, a link, a junction or a device, which is never written")
	}
	dir, err := r.Open(filepath.Dir(t.rel))
	if err != nil {
		removeTmp()
		return errRealPath
	}
	derr := fe.checkReal(t.root, dir, true)
	dir.Close()
	if derr != nil {
		removeTmp()
		return derr
	}
	if err := r.Rename(tmpRel, t.rel); err != nil {
		removeTmp()
		return errors.New("the file cannot be put in place")
	}
	return nil
}
