package core

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
	"github.com/SeanSobey/tool-gateway/internal/xfer"
)

// File transfer (decisions D148, D153; architecture.md section
// 10.1, "Twg writes", "File transfer"; threat model A25, A26). The client
// reads a file the caller names, under its own compiled table, and sends
// its bytes with the request; the argument carries a placeholder. The core
// takes a placeholder only at a flag whose grammar type is file with the
// same direction (the parser refuses one anywhere else), matches every
// placeholder to exactly one attached file and back, checks each file
// against its flag (kind, size, hash, the text rules), and only when it
// runs the backend writes the file into the run's own folder and puts that
// path in the placeholder's place. A file the backend writes is read back
// from the run's folder and returned as bytes; the client saves it only
// where the caller asked. The file's text never reaches a log, the
// execution row or the audit chain: they keep its size and SHA-256.

// runFile is an attached file, checked against its flag.
type runFile struct {
	wire.File
	flag *pack.Flag
	kind string
}

// placeholder is the file's placeholder.
func (f *runFile) placeholder() string { return xfer.Placeholder(f.Direction, f.Index) }

// runName is the file's name in the run's folder: in-<n> or out-<n> and
// the extension of the name the client gave (lower case).
func (f *runFile) runName() string {
	return fmt.Sprintf("%s-%d%s", f.Direction, f.Index, strings.ToLower(path.Ext(f.Name)))
}

// sha256Of is "sha256:" and the hex SHA-256 of data.
func sha256Of(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// checkFiles matches the request's attached files to the placeholders the
// parsed command holds and checks each against its flag. It refuses more
// than xfer.MaxFiles files, a placeholder with no file, a file with no
// placeholder, an index given twice, a file whose flag or direction is not
// the placeholder's, a name the client would not send, a kind the flag does
// not take, a file over the flag's max_bytes, data whose size or SHA-256 is
// not what the file says, text that breaks the rules (xfer.CheckContent),
// and data for a file the backend writes. The message names the file's
// index and flag and the rule, never the content. The files come back in
// index order.
func checkFiles(cmd *pack.Command, parsed *grammar.Request, files []wire.File) ([]*runFile, string) {
	if len(files) > xfer.MaxFiles {
		return nil, fmt.Sprintf("the request carries %d files; at most %d are taken", len(files), xfer.MaxFiles)
	}
	// The placeholders the command holds, by index.
	at := map[int]*pack.Flag{}
	for _, long := range parsed.Files {
		f := cmd.FlagByLong(long)
		vals := parsed.Values[long]
		if f == nil || f.File == nil || len(vals) != 1 {
			return nil, fmt.Sprintf("%s is not a file flag the command can take once", long)
		}
		dir, n, ok := xfer.ParsePlaceholder(vals[0])
		if !ok || dir != f.File.Direction {
			return nil, fmt.Sprintf("%s does not hold a placeholder for a file going %s", long, f.File.Direction)
		}
		if other := at[n]; other != nil {
			return nil, fmt.Sprintf("file %d is named by both %s and %s", n, other.Long, long)
		}
		at[n] = f
	}
	seen := map[int]bool{}
	var out []*runFile
	for i := range files {
		wf := files[i]
		what := fmt.Sprintf("file %d", wf.Index)
		if wf.Index < 0 || wf.Index >= xfer.MaxFiles {
			return nil, fmt.Sprintf("%s: the index is not 0 to %d", what, xfer.MaxFiles-1)
		}
		if seen[wf.Index] {
			return nil, fmt.Sprintf("%s is attached twice", what)
		}
		seen[wf.Index] = true
		f := at[wf.Index]
		if f == nil {
			return nil, fmt.Sprintf("%s has no placeholder in the arguments", what)
		}
		what += " (" + f.Long + ")"
		if wf.Flag != f.Long {
			return nil, fmt.Sprintf("%s is attached for another flag", what)
		}
		if wf.Direction != f.File.Direction {
			return nil, fmt.Sprintf("%s is attached going %q, and the flag takes a file going %s", what, wf.Direction, f.File.Direction)
		}
		kind, err := xfer.CheckName(wf.Name, wf.Direction)
		if err != nil {
			return nil, fmt.Sprintf("%s: %v", what, err)
		}
		if !slices.Contains(f.File.Kinds, kind) {
			return nil, fmt.Sprintf("%s: a %s file, and the flag takes %v", what, kind, f.File.Kinds)
		}
		rf := &runFile{File: wf, flag: f, kind: kind}
		if wf.Direction == xfer.DirOut {
			if len(wf.Data) > 0 || wf.Bytes != 0 || wf.SHA256 != "" {
				return nil, fmt.Sprintf("%s is a file the backend writes, and the request carries data for it", what)
			}
			out = append(out, rf)
			continue
		}
		limit := int64(f.File.MaxBytes)
		if limit <= 0 || limit > xfer.MaxFileBytes {
			limit = xfer.MaxFileBytes
		}
		switch {
		case int64(len(wf.Data)) > limit:
			return nil, fmt.Sprintf("%s is %d bytes, more than the %d the flag takes", what, len(wf.Data), limit)
		case int64(len(wf.Data)) != wf.Bytes:
			return nil, fmt.Sprintf("%s: its data is %d bytes, and the request says %d", what, len(wf.Data), wf.Bytes)
		case sha256Of(wf.Data) != wf.SHA256:
			return nil, fmt.Sprintf("%s: its data does not match its SHA-256", what)
		}
		if err := xfer.CheckContent(kind, wf.Data); err != nil {
			return nil, fmt.Sprintf("%s: %v", what, err)
		}
		out = append(out, rf)
	}
	for n, f := range at {
		if !seen[n] {
			return nil, fmt.Sprintf("the placeholder of %s (file %d) has no file attached", f.Long, n)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Index < out[j].Index })
	return out, ""
}

// hashedFiles is what requestHash covers of the files: each file's index,
// flag, SHA-256, size and name (an output file's SHA-256 and size are empty),
// never its path. nil when there are none, so a request without files hashes
// as it did before files existed.
func hashedFiles(files []*runFile) []hashedFile {
	var out []hashedFile
	for _, f := range files {
		out = append(out, hashedFile{Index: f.Index, Flag: f.Flag, SHA256: f.SHA256, Bytes: f.Bytes, Name: f.Name})
	}
	return out
}

// fileArgPlaceholder is what the log keeps of a file argument: its size,
// or, for a file the backend writes, that it is one.
func fileArgPlaceholder(f *runFile) string {
	if f.Direction == xfer.DirOut {
		return "[file: output]"
	}
	return fmt.Sprintf("[file: %d bytes]", f.Bytes)
}

// logFiles puts each file's log placeholder in the logged arguments, in
// place of its tg-file:/tg-out: placeholder, and adds each file to the
// row's content column (flag, size, SHA-256, file, name, direction). Called
// after logArguments.
func (c *Core) logFiles(g *pack.Grammar, parsed *grammar.Request, files []*runFile, rec *execlog.Record) {
	if len(files) == 0 {
		return
	}
	pos, err := grammar.FilePositions(g.FindCommand(parsed.Command), parsed)
	placed := 0
	if err == nil {
		for _, i := range pos {
			if i < 0 || i >= len(rec.Arguments) {
				continue
			}
			for _, f := range files {
				if parsed.BackendArgs[i] == f.placeholder() {
					rec.Arguments[i] = fileArgPlaceholder(f)
					placed++
					break
				}
			}
		}
	}
	if err != nil || placed != len(files) {
		c.logger.Printf("the files of %s cannot be placed in the logged arguments (%v)", parsed.Command, err)
	}
	for _, f := range files {
		rec.Content = append(rec.Content, storage.ContentValue{Flag: f.Flag, Bytes: int(f.Bytes), SHA256: f.SHA256, File: true, Name: f.Name, Direction: f.Direction})
	}
}

// placeFiles writes each file the backend reads into the run's folder as
// in-<n>.<ext> and returns the argument list with each placeholder replaced
// by its file's path in that folder (an output's path is out-<n>.<ext>,
// which the backend writes). Only the arguments after the program's own
// leading ones (lead) are looked at, and each placeholder must be there
// exactly once.
func placeFiles(dir string, argv []string, lead int, files []*runFile) ([]string, error) {
	out := append([]string(nil), argv...)
	for _, f := range files {
		p := filepath.Join(dir, f.runName())
		if f.Direction == xfer.DirIn {
			fh, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			if err != nil {
				return nil, err
			}
			_, werr := fh.Write(f.Data)
			if cerr := fh.Close(); werr == nil {
				werr = cerr
			}
			if werr != nil {
				return nil, werr
			}
		}
		n := 0
		for i := lead; i < len(out); i++ {
			if out[i] == f.placeholder() {
				out[i] = p
				n++
			}
		}
		if n != 1 {
			return nil, fmt.Errorf("file %d's placeholder is %d times in the arguments", f.Index, n)
		}
	}
	return out, nil
}

// readOutputs reads back each file the backend was to write, from the run's
// folder through an os.Root: a plain regular file (not a link or a folder),
// with one hard link, at most the flag's max_bytes and the pack's
// max_output_bytes, whichever is less. A file that is missing or breaks a
// rule is not returned; each such file gets a message for the caller. The
// row's content column gets what came back.
func readOutputs(dir string, files []*runFile, maxOutput int, rec *execlog.Record, resp *wire.ExecResponse) {
	var outs []*runFile
	for _, f := range files {
		if f.Direction == xfer.DirOut {
			outs = append(outs, f)
		}
	}
	if len(outs) == 0 {
		return
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		resp.Messages = append(resp.Messages, "the output files could not be read back from the run's folder")
		return
	}
	defer root.Close()
	for _, f := range outs {
		limit := int64(f.flag.File.MaxBytes)
		if limit <= 0 || limit > xfer.MaxFileBytes {
			limit = xfer.MaxFileBytes
		}
		if maxOutput > 0 && int64(maxOutput) < limit {
			limit = int64(maxOutput)
		}
		data, err := xfer.ReadFile(root, f.runName(), limit, xfer.Hooks{})
		if errors.Is(err, xfer.ErrNotFound) {
			resp.Messages = append(resp.Messages, fmt.Sprintf("%s: the backend wrote no file, so none was returned", f.Flag))
			continue
		}
		if err != nil {
			resp.Messages = append(resp.Messages, fmt.Sprintf("%s: the file the backend wrote was not returned: %v", f.Flag, err))
			rec.Error = joinError(rec.Error, f.Flag+": output file not returned")
			continue
		}
		sum := sha256Of(data)
		resp.Files = append(resp.Files, wire.OutFile{Index: f.Index, SHA256: sum, Bytes: int64(len(data)), Data: data})
		for i := range rec.Content {
			cv := &rec.Content[i]
			if cv.File && cv.Direction == xfer.DirOut && cv.Flag == f.Flag {
				cv.Bytes, cv.SHA256 = len(data), sum
			}
		}
	}
}

// joinError adds a note to a record's error text.
func joinError(have, add string) string {
	if have == "" {
		return add
	}
	return have + "; " + add
}

// approvalFiles are the files an approval keeps and shows: the ones the
// backend reads, in index order (an output carries nothing to approve).
func approvalFiles(files []*runFile) []*runFile {
	var out []*runFile
	for _, f := range files {
		if f.Direction == xfer.DirIn {
			out = append(out, f)
		}
	}
	return out
}
