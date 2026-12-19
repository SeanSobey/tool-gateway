// Package discover reads the command listings that vendor CLIs print about
// themselves, writes a draft grammar from one for a person to curate, and
// compares two listings (two versions of a CLI) to show what was added,
// removed and changed. It reads files only; it never runs a backend. The
// listings are captured by a person (docs/pack-format.md section 9).
//
// Two listing formats are read:
//
//   - sf: the JSON array `sf commands --json` prints. It lists every command
//     with its flags and arguments, and has no read or write marker.
//   - twg: the JSON `twg help-map --all -o json` prints, which lists every
//     command and marks writes with "*" (and unknown access with "?"), plus,
//     optionally, a folder of `twg help describe "<path>" -o json` outputs,
//     which give a command's flags and arguments.
//   - mcp: an MCP server's tools/list result (mcp.go).
//   - gcx, rd and m365: gcx's own JSON command listing,
//     and the parsed help captures of rd and m365 (clis.go).
package discover

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Formats of listing.
const (
	FormatSF  = "sf"
	FormatTwg = "twg"
)

// Access values. A listing without a read or write marker gives AccessNone.
const (
	AccessRead    = "read"
	AccessWrite   = "write"
	AccessUnknown = "unknown"
	AccessNone    = ""
)

// Flag types a listing can show. Anything a listing does not type more
// precisely is a string.
const (
	TypeBool   = "bool"
	TypeString = "string"
	TypeEnum   = "enum"
)

// Listing is what one version of a CLI says about its commands.
type Listing struct {
	Format   string
	Commands map[string]*Command // by path
	// Globals are flags every command accepts (twg's help map lists them
	// once, not per command).
	Globals []*Flag
	// HasMarker is true when the listing marks reads and writes.
	HasMarker bool
}

// Command is one command of a listing.
type Command struct {
	Path    string
	Summary string
	Access  string
	// Described is true when the listing gave the command's flags and
	// arguments. twg's help map alone does not.
	Described bool
	Flags     []*Flag // sorted by long name
	Args      []*Arg
	// Tool is the MCP tool the command stands for (FormatMCP), and
	// ReadOnlyHint the tool's own readOnlyHint, when it gives one: a
	// suggestion to the reviewer, never proof.
	Tool         string
	ReadOnlyHint *bool
	// Description is the tool's whole description, which the discovery
	// diff compares (Summary is only its first sentence).
	Description string
	// Dropped names flags the listing gives that a grammar cannot hold
	// (rd's capture parsed "-I[=<components>...]" as "--component["); the
	// draft names them so a reviewer sees them.
	Dropped []string
}

// Flag is one flag of a listing.
type Flag struct {
	Long       string
	Short      string
	Type       string
	Values     []string
	Repeatable bool
	Required   bool

	// FormatMCP: the tool property the flag fills when it is not the
	// long name without dashes; whole-number bounds; a json value's
	// declared types as compact JSON; the property's description; and
	// whether the schema gave no type the generator understood.
	Property    string
	Min, Max    *int
	Schema      string
	Description string
	Untyped     bool
	// Number is true when the schema says number: drafted as an int.
	Number bool
	// Note is what the reader could not settle, such as a
	// type the help text does not give; the draft repeats it.
	Note string
}

// Arg is one positional argument of a listing.
type Arg struct {
	Name     string
	Required bool
	Variadic bool
}

// Paths returns the listing's command paths, sorted.
func (l *Listing) Paths() []string {
	out := make([]string, 0, len(l.Commands))
	for p := range l.Commands {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// Flag returns the command's flag with the given long name, or nil.
func (c *Command) Flag(long string) *Flag {
	for _, f := range c.Flags {
		if f.Long == long {
			return f
		}
	}
	return nil
}

var wordRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// validPath reports whether p is command words a grammar accepts.
func validPath(p string) bool {
	words := strings.Split(p, " ")
	for _, w := range words {
		if !wordRe.MatchString(w) {
			return false
		}
	}
	return len(words) > 0
}

// --- sf ---------------------------------------------------------------------

type sfCommand struct {
	ID      string            `json:"id"`
	Summary string            `json:"summary"`
	Hidden  bool              `json:"hidden"`
	Flags   map[string]sfFlag `json:"flags"`
	Args    map[string]sfArg  `json:"args"`
}

type sfFlag struct {
	Name       string          `json:"name"`
	Type       string          `json:"type"`
	Char       string          `json:"char"`
	Multiple   bool            `json:"multiple"`
	Required   bool            `json:"required"`
	Hidden     bool            `json:"hidden"`
	Options    []string        `json:"options"`
	Deprecated json.RawMessage `json:"deprecated"`
}

type sfArg struct {
	Name     string `json:"name"`
	Required bool   `json:"required"`
}

// ReadSF reads the output of `sf commands --json`. Hidden commands, and
// hidden or deprecated flags, are left out. A flag's aliases are left out
// too: the grammar accepts the canonical name only.
func ReadSF(data []byte) (*Listing, error) {
	var raw []sfCommand
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("not an sf command listing: %w", err)
	}
	if len(raw) == 0 {
		return nil, errors.New("the sf command listing is empty")
	}
	l := &Listing{Format: FormatSF, Commands: map[string]*Command{}}
	for _, rc := range raw {
		if rc.Hidden || rc.ID == "" {
			continue
		}
		path := strings.ReplaceAll(rc.ID, ":", " ")
		if !validPath(path) {
			return nil, fmt.Errorf("sf command %q does not make valid command words", rc.ID)
		}
		c := &Command{Path: path, Summary: firstLine(rc.Summary), Access: AccessNone, Described: true}
		for name, rf := range rc.Flags {
			if rf.Hidden || len(rf.Deprecated) > 0 && string(rf.Deprecated) != "false" && string(rf.Deprecated) != "null" {
				continue
			}
			if rf.Name == "" {
				rf.Name = name
			}
			f := &Flag{Long: "--" + rf.Name, Required: rf.Required, Repeatable: rf.Multiple}
			if rf.Char != "" {
				f.Short = "-" + rf.Char
			}
			switch {
			case rf.Type == "boolean":
				f.Type = TypeBool
			case len(rf.Options) > 0:
				f.Type, f.Values = TypeEnum, append([]string(nil), rf.Options...)
			default:
				f.Type = TypeString
			}
			c.Flags = append(c.Flags, f)
		}
		sortFlags(c.Flags)
		names := make([]string, 0, len(rc.Args))
		for n := range rc.Args {
			names = append(names, n)
		}
		sort.Strings(names) // oclif keeps the order in the object; JSON maps lose it
		for _, n := range names {
			c.Args = append(c.Args, &Arg{Name: n, Required: rc.Args[n].Required})
		}
		l.Commands[path] = c
	}
	return l, nil
}

// --- twg --------------------------------------------------------------------

type twgMap struct {
	Type     string `json:"type"`
	Legend   string `json:"legend"`
	Globals  string `json:"globals"`
	Sections []struct {
		Name    string `json:"name"`
		Entries []struct {
			Path     string   `json:"path"`
			Access   string   `json:"access"`
			Summary  string   `json:"summary"`
			Commands []string `json:"commands"`
		} `json:"entries"`
	} `json:"sections"`
}

type twgDescribe struct {
	Type    string `json:"type"`
	Results []struct {
		Target string `json:"target"`
		OK     bool   `json:"ok"`
		Record struct {
			Cmd  string   `json:"cmd"`
			Desc string   `json:"desc"`
			Args []string `json:"args"`
			Opts []string `json:"opts"`
		} `json:"record"`
	} `json:"results"`
}

// ReadTwg reads the output of `twg help-map --all -o json`, and, when
// describeDir is not empty, every *.json file in it as the output of `twg
// help describe "<path>" -o json`. A command name ending in "*" is a write
// and one ending in "?" has unknown access; any other is a read, as the
// map's legend says. Commands of the help map that no describe file covers
// have no flags or arguments (Described is false).
func ReadTwg(mapData []byte, describeDir string) (*Listing, error) {
	var m twgMap
	if err := json.Unmarshal(mapData, &m); err != nil {
		return nil, fmt.Errorf("not a twg help map: %w", err)
	}
	if m.Type != "command_map" || len(m.Sections) == 0 {
		return nil, errors.New("not a twg help map: no command_map sections")
	}
	l := &Listing{Format: FormatTwg, Commands: map[string]*Command{}, HasMarker: true}
	add := func(path, access, summary string) error {
		if !validPath(path) {
			return fmt.Errorf("twg command %q does not make valid command words", path)
		}
		if old, ok := l.Commands[path]; ok && old.Access != access {
			// Listed twice with different access: trust neither.
			old.Access = AccessUnknown
			return nil
		}
		l.Commands[path] = &Command{Path: path, Summary: summary, Access: access}
		return nil
	}
	for _, s := range m.Sections {
		for _, e := range s.Entries {
			if len(e.Commands) == 0 {
				access := AccessUnknown
				if e.Access == "read" {
					access = AccessRead
				} else if e.Access == "write" {
					access = AccessWrite
				}
				if err := add(e.Path, access, e.Summary); err != nil {
					return nil, err
				}
				continue
			}
			prefix := e.Path
			if prefix == "(top level)" {
				prefix = ""
			}
			for _, name := range e.Commands {
				access := AccessRead
				switch {
				case strings.HasSuffix(name, "*"):
					access, name = AccessWrite, strings.TrimSuffix(name, "*")
				case strings.HasSuffix(name, "?"):
					access, name = AccessUnknown, strings.TrimSuffix(name, "?")
				}
				path := strings.TrimSpace(prefix + " " + name)
				if err := add(path, access, ""); err != nil {
					return nil, err
				}
			}
		}
	}
	globals, err := parseTwgGlobals(m.Globals)
	if err != nil {
		return nil, err
	}
	l.Globals = globals
	if describeDir == "" {
		return l, nil
	}
	files, err := filepath.Glob(filepath.Join(describeDir, "*.json"))
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		var d twgDescribe
		if err := json.Unmarshal(data, &d); err != nil || d.Type != "describe_batch" {
			return nil, fmt.Errorf("%s: not a twg help describe output", filepath.Base(file))
		}
		for _, r := range d.Results {
			if !r.OK {
				continue
			}
			c, ok := l.Commands[r.Target]
			if !ok {
				return nil, fmt.Errorf("%s describes %q, which the help map does not list", filepath.Base(file), r.Target)
			}
			c.Described = true
			if c.Summary == "" {
				c.Summary = firstSentence(r.Record.Desc)
			}
			for _, o := range r.Record.Opts {
				f, err := parseTwgOpt(o)
				if err != nil {
					return nil, fmt.Errorf("%s: %s: %v", filepath.Base(file), r.Target, err)
				}
				c.Flags = append(c.Flags, f)
			}
			sortFlags(c.Flags)
			for _, a := range r.Record.Args {
				arg, err := parseTwgArg(a)
				if err != nil {
					return nil, fmt.Errorf("%s: %s: %v", filepath.Base(file), r.Target, err)
				}
				c.Args = append(c.Args, arg)
			}
		}
	}
	return l, nil
}

var (
	longNameRe = regexp.MustCompile(`^--[a-z0-9][a-z0-9-]*$`)
	argNameRe  = regexp.MustCompile(`[^a-z0-9_]+`)
)

// parseTwgOpt reads one entry of a describe record's opts, such as
// `--limit <limit> ="25" — Maximum number ...`, `--id <id> =[] — ...`,
// `--sort <sort> {asc|desc} — ...` or `--full — ...` (a bool).
func parseTwgOpt(s string) (*Flag, error) {
	spec, _, _ := strings.Cut(s, " — ")
	fields := strings.Fields(spec)
	if len(fields) == 0 || !longNameRe.MatchString(fields[0]) {
		return nil, fmt.Errorf("cannot read option %q", s)
	}
	f := &Flag{Long: fields[0], Type: TypeBool}
	for _, tok := range fields[1:] {
		switch {
		case strings.HasPrefix(tok, "<") && strings.HasSuffix(tok, ">"):
			if f.Type == TypeBool {
				f.Type = TypeString
			}
		case strings.HasPrefix(tok, "{") && strings.HasSuffix(tok, "}"):
			f.Type = TypeEnum
			f.Values = strings.Split(strings.Trim(tok, "{}"), "|")
		case tok == "=[]":
			f.Repeatable = true
		case tok == "(required)":
			f.Required = true
		case strings.HasPrefix(tok, "="):
			// A default value: not part of the grammar.
		default:
			return nil, fmt.Errorf("cannot read %q in option %q", tok, s)
		}
	}
	return f, nil
}

// parseTwgArg reads one entry of a describe record's args, such as
// `[id...]`, `<text...> (required)` or `[jql]`.
func parseTwgArg(s string) (*Arg, error) {
	s = strings.TrimSpace(s)
	a := &Arg{}
	if rest, ok := strings.CutSuffix(s, " (required)"); ok {
		a.Required, s = true, rest
	}
	switch {
	case strings.HasPrefix(s, "<") && strings.HasSuffix(s, ">"):
		a.Required = true
	case strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]"):
	default:
		return nil, fmt.Errorf("cannot read argument %q", s)
	}
	name := s[1 : len(s)-1]
	if n, ok := strings.CutSuffix(name, "..."); ok {
		a.Variadic, name = true, n
	}
	a.Name = strings.Trim(argNameRe.ReplaceAllString(strings.ToLower(name), "_"), "_")
	if a.Name == "" || a.Name[0] < 'a' || a.Name[0] > 'z' {
		return nil, fmt.Errorf("cannot name argument %q", s)
	}
	return a, nil
}

// parseTwgGlobals reads the help map's globals line, such as
// `-s/--site <site>, -o/--output text|json|jsonl, --select <paths>`.
func parseTwgGlobals(s string) ([]*Flag, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	var out []*Flag
	for _, item := range strings.Split(s, ", ") {
		fields := strings.Fields(item)
		if len(fields) == 0 {
			continue
		}
		f := &Flag{Type: TypeBool}
		names := strings.Split(fields[0], "/")
		for _, n := range names {
			switch {
			case longNameRe.MatchString(n):
				f.Long = n
			case len(n) == 2 && n[0] == '-':
				f.Short = n
			default:
				return nil, fmt.Errorf("cannot read global flag %q", item)
			}
		}
		if f.Long == "" {
			return nil, fmt.Errorf("global flag %q has no long name", item)
		}
		if len(fields) > 1 {
			v := strings.Join(fields[1:], " ")
			if strings.Contains(v, "<") {
				f.Type = TypeString
			} else {
				f.Type, f.Values = TypeEnum, strings.Split(v, "|")
			}
		}
		out = append(out, f)
	}
	sortFlags(out)
	return out, nil
}

func sortFlags(fs []*Flag) {
	sort.Slice(fs, func(i, j int) bool { return fs[i].Long < fs[j].Long })
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(s)
}

func firstSentence(s string) string {
	s = firstLine(s)
	if i := strings.Index(s, ". "); i > 0 {
		return s[:i+1]
	}
	return s
}
