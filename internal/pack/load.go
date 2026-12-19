package pack

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

// FileName is the name of the file that marks a folder as a pack.
const FileName = "pack.yaml"

// Reserved lists the command words a pack may not take, because tg uses them
// itself or will.
var Reserved = []string{"version", "packs", "parse", "help", "serve", "search", "tools", "core", "log", "admin", "use",
	"scope", "ui", "whoami", "catalog", "simulate", "history", "policy", "whitelist", "mcp", "connect", "approve", "approvals"}

// LoadDir loads every pack in dir. Each sub-folder of dir must hold a
// pack.yaml. It returns the packs that loaded cleanly, sorted by id, and an
// error joining every problem found, including ids or command words used by
// more than one pack.
func LoadDir(dir string) ([]*Pack, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("reading pack folder: %w", err)
	}
	var packs []*Pack
	var errs []error
	ids := map[string]string{}
	commands := map[string]string{}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		p, err := Load(filepath.Join(dir, e.Name()))
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if other, ok := ids[p.ID]; ok {
			errs = append(errs, &Error{File: p.File, Path: "id", Msg: fmt.Sprintf("id %q is also used by %s", p.ID, other)})
			continue
		}
		if other, ok := commands[p.Command]; ok {
			errs = append(errs, &Error{File: p.File, Path: "command", Msg: fmt.Sprintf("command %q is also used by %s", p.Command, other)})
			continue
		}
		ids[p.ID] = p.File
		commands[p.Command] = p.File
		packs = append(packs, p)
	}
	sort.Slice(packs, func(i, j int) bool { return packs[i].ID < packs[j].ID })
	return packs, errors.Join(errs...)
}

// Load loads and validates the pack in dir and every grammar file it names.
func Load(dir string) (*Pack, error) {
	file := displayPath(filepath.Join(dir, FileName))
	data, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		return nil, &Error{File: file, Msg: "cannot read: " + errText(err)}
	}
	p := &Pack{}
	if err := DecodeStrict(file, data, p); err != nil {
		return nil, err
	}
	p.Dir = dir
	p.File = file

	c := &checker{file: file}
	c.pack(p)
	for i := range p.Grammars {
		ref := &p.Grammars[i]
		if !filepath.IsLocal(filepath.FromSlash(ref.File)) {
			continue // reported by the pack check
		}
		g, err := loadGrammar(p, ref)
		if err != nil {
			c.errs = append(c.errs, err)
			continue
		}
		ref.Grammar = g
	}
	// The onboarding block names commands, so it is checked against the
	// grammars once they are loaded (D71).
	c.onboarding(p)
	// A connection setting no grammar turns into a flag would do nothing
	// (D140).
	c.settingsUsed(p)
	// A write command must keep the write contract (D146).
	c.writeContract(p)
	// One command path has one operation in every grammar: the catalog,
	// review and the enable rules see one row per path (D146).
	c.operationsAgree(p)
	if len(c.errs) > 0 {
		return nil, errors.Join(c.errs...)
	}
	return p, nil
}

func loadGrammar(p *Pack, ref *GrammarRef) (*Grammar, error) {
	full := filepath.Join(p.Dir, filepath.FromSlash(ref.File))
	file := displayPath(full)
	data, err := os.ReadFile(full)
	if err != nil {
		return nil, &Error{File: file, Msg: "cannot read: " + errText(err)}
	}
	g := &Grammar{}
	if err := DecodeStrict(file, data, g); err != nil {
		return nil, err
	}
	g.File = file
	g.Targets = p.Targets
	g.Adapter = p.Adapter
	g.ASCIIOnly = p.Executable != nil && p.Executable.ANSICommandLine
	g.Settings = p.Connection.Settings
	c := &checker{file: file}
	c.grammar(p, ref, g)
	if len(c.errs) > 0 {
		return nil, errors.Join(c.errs...)
	}
	return g, nil
}

// displayPath gives a path with forward slashes, for messages that read the
// same on Windows and Linux.
func displayPath(p string) string {
	return filepath.ToSlash(filepath.Clean(p))
}

// errText strips the path from a file system error, which the caller already
// names.
func errText(err error) string {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}
