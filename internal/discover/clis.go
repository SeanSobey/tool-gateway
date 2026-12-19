package discover

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Readers: gcx's own JSON command listing, and the
// parsed help captures of rd and m365, which have no machine-readable
// listing of their own (the person who captured them parsed the help text
// into JSON). None of the three marks reads and writes, so a draft says
// read only for a command named with --read. rd and m365 give no flag
// types: a flag with a value is drafted as a string with a note, and the
// reviewer infers the type from the help text.

// Formats of the CLI packs.
const (
	FormatGcx  = "gcx"
	FormatRd   = "rd"
	FormatM365 = "m365"
)

// longFlagRe is a long flag name a grammar accepts: lower-case first, then
// letters (m365 names options in camel case), digits and dashes.
var longFlagRe = regexp.MustCompile(`^--[a-z0-9][A-Za-z0-9-]*$`)

// shortFlagRe is a short flag a grammar accepts.
var shortFlagRe = regexp.MustCompile(`^-[A-Za-z0-9]$`)

// --- gcx --------------------------------------------------------------------

type gcxListing struct {
	CLI      string       `json:"cli"`
	RootHelp string       `json:"root_help"`
	Commands []gcxCommand `json:"commands"`
}

type gcxCommand struct {
	FullPath     string    `json:"full_path"`
	Description  string    `json:"description"`
	Args         string    `json:"args"`
	Flags        []gcxFlag `json:"flags"`
	Availability string    `json:"availability"`
	HelpText     string    `json:"help_text"`
}

type gcxFlag struct {
	Name      string `json:"name"`
	Shorthand string `json:"shorthand"`
	Type      string `json:"type"`
}

// ReadGcx reads a gcx help capture: the commands `gcx commands -o json
// --flat` lists (full_path, description, args, local flags typed by cobra),
// with the root help and some commands' --help text. The global flags come
// from the "Global Flags:" sections of the commands' help texts, together
// (a group that defines one of them itself leaves it out there), else from
// the root help's "Flags:" section; --help and --version are left out. A
// command Grafana Cloud alone offers says so in its summary.
func ReadGcx(data []byte) (*Listing, error) {
	var raw gcxListing
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("not a gcx help capture: %w", err)
	}
	if raw.CLI != "gcx" || len(raw.Commands) == 0 {
		return nil, errors.New("not a gcx help capture: no gcx commands")
	}
	l := &Listing{Format: FormatGcx, Commands: map[string]*Command{}}
	globals := map[string]*Flag{}
	for _, rc := range raw.Commands {
		if _, g, ok := strings.Cut(rc.HelpText, "Global Flags:"); ok {
			for _, f := range cobraFlagLines(g) {
				globals[f.Long] = f
			}
		}
		path := strings.TrimSpace(strings.TrimPrefix(rc.FullPath, "gcx"))
		if path == "" {
			continue // the root command
		}
		if !validPath(path) {
			return nil, fmt.Errorf("gcx command %q does not make valid command words", rc.FullPath)
		}
		summary := firstLine(rc.Description)
		if rc.Availability == "grafana-cloud-only" {
			summary = "(Grafana Cloud only) " + summary
		}
		c := &Command{Path: path, Summary: summary, Access: AccessNone, Described: true}
		for _, rf := range rc.Flags {
			if rf.Name == "help" {
				continue
			}
			f := &Flag{Long: "--" + rf.Name}
			if !longFlagRe.MatchString(f.Long) {
				c.Dropped = append(c.Dropped, f.Long)
				continue
			}
			if rf.Shorthand != "" {
				if s := "-" + rf.Shorthand; shortFlagRe.MatchString(s) {
					f.Short = s
				}
			}
			cobraType(f, rf.Type)
			c.Flags = append(c.Flags, f)
		}
		sortFlags(c.Flags)
		c.Args = usageArgs(rc.Args)
		l.Commands[path] = c
	}
	if len(globals) == 0 {
		_, root, _ := strings.Cut(raw.RootHelp, "\nFlags:")
		for _, f := range cobraFlagLines(root) {
			globals[f.Long] = f
		}
	}
	for _, f := range globals {
		l.Globals = append(l.Globals, f)
	}
	sortFlags(l.Globals)
	return l, nil
}

// cobraType sets a flag's draft type from cobra's (pflag's) type name.
func cobraType(f *Flag, t string) {
	switch t {
	case "bool":
		f.Type = TypeBool
	case "string":
		f.Type = TypeString
	case "int", "int64", "int32", "uint", "uint64":
		f.Type = TypeInt
	case "stringArray", "stringSlice":
		f.Type, f.Repeatable = TypeString, true
		if t == "stringSlice" {
			f.Note = "pflag splits a stringSlice value on commas"
		}
	case "count":
		f.Type, f.Note = TypeBool, "a count (-v -v); drafted as bool"
	default:
		f.Type, f.Note = TypeString, "the CLI types it "+t+"; drafted as a string: review"
	}
}

// cobraLineRe reads one flag line of cobra's help: an optional short name,
// the long name, an optional type word, then the description after two or
// more spaces.
var cobraLineRe = regexp.MustCompile(`^\s+(?:-([A-Za-z0-9]), )?--([a-z0-9][A-Za-z0-9-]*)(?: ([A-Za-z0-9]+))?(?:\s{2,}|$)`)

// cobraFlagLines reads the flag lines of a cobra help section until the
// first blank line after them.
func cobraFlagLines(text string) []*Flag {
	var out []*Flag
	started := false
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			if started {
				break
			}
			continue
		}
		m := cobraLineRe.FindStringSubmatch(line)
		if m == nil {
			if started {
				break
			}
			continue
		}
		started = true
		if m[2] == "help" || m[2] == "version" {
			continue
		}
		f := &Flag{Long: "--" + m[2]}
		if m[1] != "" {
			f.Short = "-" + m[1]
		}
		if m[3] == "" {
			f.Type = TypeBool
		} else {
			cobraType(f, m[3])
		}
		out = append(out, f)
	}
	sortFlags(out)
	return out
}

// usageArgs reads the positional arguments of a usage fragment such as
// "[EXPR]", "UID...", "DATASOURCE_UID [EXPR]" or "<name> [name...]". An
// argument inside brackets is optional; flags written into the fragment
// ("--provider <id>", "[--namespace ns]") are skipped with their value.
func usageArgs(s string) []*Arg {
	var out []*Arg
	depth := 0
	toks := strings.Fields(s)
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		optional := depth > 0 || strings.HasPrefix(t, "[")
		depth += strings.Count(t, "[") - strings.Count(t, "]")
		bare := strings.TrimLeft(t, "[")
		if strings.HasPrefix(bare, "-") {
			if i+1 < len(toks) && !strings.HasPrefix(toks[i+1], "-") && !strings.HasPrefix(toks[i+1], "[") {
				i++
				depth += strings.Count(toks[i], "[") - strings.Count(toks[i], "]")
			}
			continue
		}
		a := &Arg{Required: !optional}
		name := strings.Trim(t, "[]<>")
		if n, ok := strings.CutSuffix(strings.TrimRight(t, "]"), "..."); ok {
			a.Variadic = true
			name = strings.Trim(n, "[]<>")
		}
		if n, ok := strings.CutSuffix(name, "..."); ok {
			a.Variadic, name = true, n
		}
		a.Name = strings.Trim(argNameRe.ReplaceAllString(strings.ToLower(name), "_"), "_")
		if a.Name == "" || a.Name[0] < 'a' || a.Name[0] > 'z' {
			continue
		}
		out = append(out, a)
	}
	return out
}

// --- rd ---------------------------------------------------------------------

type rdListing struct {
	CLI         string      `json:"cli"`
	GlobalFlags []rdFlag    `json:"global_flags"`
	Commands    []rdCommand `json:"commands"`
}

type rdCommand struct {
	Command     string   `json:"command"`
	Description string   `json:"description"`
	IsGroup     bool     `json:"is_group"`
	Flags       []rdFlag `json:"flags"`
	Positional  []struct {
		Spec string `json:"spec"`
	} `json:"positional"`
}

type rdFlag struct {
	Short    string `json:"short"`
	Long     string `json:"long"`
	Type     string `json:"type"`
	Required bool   `json:"required"`
}

// ReadRd reads an rd help capture: picocli's --help text of every command,
// parsed into JSON (rd has no listing of its own). Groups are left out. A
// flag whose long name a grammar cannot hold (the capture's parser wart
// "--component[") is left out and named in the draft; a short name a
// grammar cannot hold ("-%") is dropped. The capture's "required" is a
// heuristic from the usage line, kept as a note. Types are boolean, string
// or list (a repeatable string); the reviewer infers int and enum from the
// help text.
func ReadRd(data []byte) (*Listing, error) {
	var raw rdListing
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("not an rd help capture: %w", err)
	}
	if raw.CLI != "rd" || len(raw.Commands) == 0 {
		return nil, errors.New("not an rd help capture: no rd commands")
	}
	l := &Listing{Format: FormatRd, Commands: map[string]*Command{}}
	for _, rc := range raw.Commands {
		path := strings.TrimSpace(rc.Command)
		if rc.IsGroup || path == "" {
			continue
		}
		if !validPath(path) {
			return nil, fmt.Errorf("rd command %q does not make valid command words", rc.Command)
		}
		c := &Command{Path: path, Summary: firstSentence(rc.Description), Access: AccessNone, Described: true}
		for _, rf := range rc.Flags {
			if f, ok := rdFlagOf(rf); ok {
				c.Flags = append(c.Flags, f)
			} else {
				c.Dropped = append(c.Dropped, rf.Long)
			}
		}
		sortFlags(c.Flags)
		for _, p := range rc.Positional {
			c.Args = append(c.Args, usageArgs(strings.ReplaceAll(p.Spec, " ", "_"))...)
		}
		l.Commands[path] = c
	}
	for _, rf := range raw.GlobalFlags {
		if rf.Long == "--help" || rf.Long == "--version" {
			continue
		}
		if f, ok := rdFlagOf(rf); ok {
			l.Globals = append(l.Globals, f)
		}
	}
	sortFlags(l.Globals)
	return l, nil
}

func rdFlagOf(rf rdFlag) (*Flag, bool) {
	if !longFlagRe.MatchString(rf.Long) {
		return nil, false
	}
	f := &Flag{Long: rf.Long, Required: rf.Required}
	if shortFlagRe.MatchString(rf.Short) {
		f.Short = rf.Short
	}
	switch rf.Type {
	case "boolean":
		f.Type = TypeBool
	case "list":
		f.Type, f.Repeatable = TypeString, true
		f.Note = "no type in the help; a list (picocli may take several values after one flag): review"
	default:
		f.Type, f.Note = TypeString, "no type in the help; drafted as a string: review"
	}
	return f, true
}

// --- m365 -------------------------------------------------------------------

type m365Listing struct {
	Tool          string        `json:"tool"`
	GlobalOptions []m365Option  `json:"globalOptions"`
	TopLevel      []m365Command `json:"topLevelCommands"`
	Commands      []m365Command `json:"commands"`
}

type m365Command struct {
	Command     string       `json:"command"`
	Name        string       `json:"name"`
	Description string       `json:"description"`
	Options     []m365Option `json:"options"`
}

type m365Option struct {
	Spec string `json:"spec"`
}

// m365SpecRe reads an option spec of m365's help: "-j, --joined", "--userId
// [userId]" (optional value), "-i, --teamId <teamId>" (required option).
var m365SpecRe = regexp.MustCompile(`^(?:(-[A-Za-z0-9]), )?(--[A-Za-z0-9][A-Za-z0-9-]*)(?: ([<\[])[^>\]]*[>\]])?$`)

// ReadM365 reads an m365 help capture: the group help (command and
// description) of every group, and each option's spec where per-command
// help was captured (the teams group, login and status). A command with no
// captured options is not described. An option shown with no value is
// drafted as a bool; "<x>" marks an option the CLI requires. Option names
// keep m365's camel case.
func ReadM365(data []byte) (*Listing, error) {
	var raw m365Listing
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("not an m365 help capture: %w", err)
	}
	if raw.Tool != "m365" || len(raw.Commands) == 0 {
		return nil, errors.New("not an m365 help capture: no m365 commands")
	}
	l := &Listing{Format: FormatM365, Commands: map[string]*Command{}}
	globals := map[string]bool{}
	for _, o := range raw.GlobalOptions {
		f, ok := m365Flag(o.Spec)
		if !ok || f.Long == "--help" {
			continue
		}
		globals[f.Long] = true
		l.Globals = append(l.Globals, f)
	}
	sortFlags(l.Globals)
	all := append(append([]m365Command(nil), raw.Commands...), raw.TopLevel...)
	for _, rc := range all {
		path := rc.Command
		if path == "" {
			path = rc.Name
		}
		path = strings.TrimSpace(path)
		if !validPath(path) {
			return nil, fmt.Errorf("m365 command %q does not make valid command words", path)
		}
		if _, dup := l.Commands[path]; dup {
			continue // a top-level command that is also a group (search)
		}
		c := &Command{Path: path, Summary: firstSentence(rc.Description), Access: AccessNone, Described: len(rc.Options) > 0}
		for _, o := range rc.Options {
			f, ok := m365Flag(o.Spec)
			switch {
			case !ok:
				c.Dropped = append(c.Dropped, o.Spec)
			case f.Long == "--help" || globals[f.Long]:
			default:
				c.Flags = append(c.Flags, f)
			}
		}
		sortFlags(c.Flags)
		l.Commands[path] = c
	}
	return l, nil
}

func m365Flag(spec string) (*Flag, bool) {
	m := m365SpecRe.FindStringSubmatch(strings.TrimSpace(spec))
	if m == nil || !longFlagRe.MatchString(m[2]) {
		return nil, false
	}
	f := &Flag{Long: m[2], Short: m[1]}
	switch m[3] {
	case "":
		f.Type, f.Note = TypeBool, "no value in the help: drafted as a bool; check the help text"
	case "<":
		f.Type, f.Required = TypeString, true
		f.Note = "no type in the help; drafted as a string: review"
	default:
		f.Type, f.Note = TypeString, "no type in the help; drafted as a string: review"
	}
	return f, true
}
