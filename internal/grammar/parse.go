// Package grammar parses a caller's arguments against a pack's grammar into a
// typed request, and rebuilds the argument list the backend will receive.
//
// The rules are those of docs/pack-format.md section 4. The caller's raw
// arguments are never passed on: the backend list is built only from the
// parsed form. Nothing in this package runs a program.
package grammar

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/xfer"
)

// Reason codes a refusal can carry (pack format version 0).
const (
	UnknownCommand     = "unknown_command"
	UnknownFlag        = "unknown_flag"
	ForbiddenFlag      = "forbidden_flag"
	RepeatedFlag       = "repeated_flag"
	UnexpectedArgument = "unexpected_argument"
	MissingArgument    = "missing_argument"
	BadFormat          = "bad_format"
	OutOfRange         = "out_of_range"
	TargetMissing      = "target_missing"
	// MissingSecondary is a write whose command acts in a secondary target
	// (a Jira project, a Confluence page) that names none (D153).
	MissingSecondary = "missing_secondary"
)

// Reasons lists every reason code.
var Reasons = []string{UnknownCommand, UnknownFlag, ForbiddenFlag, RepeatedFlag,
	UnexpectedArgument, MissingArgument, BadFormat, OutOfRange, TargetMissing, MissingSecondary}

// IsBidiControl reports whether r is an invisible bidirectional formatting
// character (U+061C, U+200E, U+200F, U+202A to U+202E, U+2066 to U+2069),
// which makes text display in another order than it holds. The parser
// refuses one in every value (D95), as policy bundles and environment
// labels do (policy.BadText). Right-to-left letters are not among them.
func IsBidiControl(r rune) bool {
	return r == 0x061c || r == 0x200e || r == 0x200f || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069)
}

// IsFormatChar reports whether r is an invisible format character, Unicode
// category Cf: zero-width spaces and joiners, the word joiner, a byte order
// mark, a soft hyphen, the tag characters U+E0001 to U+E007F, and the
// bidirectional controls (IsBidiControl, which a refusal names as such).
// Such a character hides text from a person who reads the value, or changes
// how it reads, so the parser refuses one in every value (D151), content
// included.
func IsFormatChar(r rune) bool {
	return unicode.Is(unicode.Cf, r)
}

// MaxValueLength caps every value, flag, argument or hint, whatever the
// grammar says. A grammar's max_length can only lower it.
const MaxValueLength = 4096

var intRe = regexp.MustCompile(`^-?[0-9]{1,18}$`)

// Request is a command that the grammar accepts, in typed form.
type Request struct {
	Command   string  `json:"command"`
	Operation string  `json:"operation"`
	Risk      string  `json:"risk"`
	Target    *Target `json:"target"`
	// SecondaryKind is the secondary target kind the command acts in (a
	// Jira project inside the site, D56), from the grammar; "" for a
	// command with none. Secondary is the secondary target the request
	// names, or nil when it names none (no source has a value, or a value
	// names none, such as an issue number).
	SecondaryKind string            `json:"secondary_kind,omitempty"`
	Secondary     *Target           `json:"secondary_target,omitempty"`
	Flags         map[string]any    `json:"flags"`
	Arguments     map[string]string `json:"arguments"`
	BackendArgs   []string          `json:"backend_args"`

	// Values holds the canonical text of every flag value the request
	// carries, by long name, in the order given (a bool flag as "true" or
	// "false"), whether the caller typed it, a hint filled it or the target
	// was injected into it. GivenFlags and GivenArgs name the flags (by
	// long name) and arguments the caller typed. Argument constraints
	// are checked against these, and BackendArgs is rebuilt from
	// them with Rebuild.
	Values     map[string][]string `json:"-"`
	GivenFlags map[string]bool     `json:"-"`
	GivenArgs  map[string]bool     `json:"-"`
	// Settings are the connection setting values the request was parsed
	// with (D140), by setting name: each added flag that names a setting
	// whose value here is not the setting's default is in BackendArgs as
	// --long=<value>. Rebuilds after the parse use them too.
	Settings map[string]string `json:"-"`
	// Content names the flags, by long name in grammar order, whose values
	// in Values are content (D149, the grammar's content mark): text that
	// may hold line feeds and tabs, which the log keeps as a placeholder
	// and a digest, never as text. ContentPositions says where they are in
	// BackendArgs.
	Content []string `json:"-"`
	// Files names the file flags (D153), by long name in grammar order,
	// that the request gives: each value in Values is a placeholder
	// (tg-file:<n> or tg-out:<n>), never a path. FilePositions says where
	// they are in BackendArgs.
	Files []string `json:"-"`
}

// Target is the resolved target of a request and the source it came from.
type Target struct {
	Kind   string `json:"kind"`
	Value  string `json:"value"`
	Source string `json:"source"`
}

// Refusal says why a command was refused and what the command accepts.
type Refusal struct {
	Reason  string   `json:"reason"`
	Message string   `json:"message"`
	Command string   `json:"command,omitempty"`
	Accepts *Accepts `json:"accepts"`
	// PrimaryMissing marks a target_missing refusal of the command's
	// primary target (not its secondary one): the core then names the
	// targets of that kind the caller's whitelist allows. Not serialised.
	PrimaryMissing bool `json:"-"`
}

// Accepts lists what a command accepts, or, when no command matched, the
// commands the grammar accepts.
type Accepts struct {
	Commands  []string `json:"commands,omitempty"`
	Flags     []string `json:"flags,omitempty"`
	Arguments []string `json:"arguments,omitempty"`
}

// Error returns the reason and message.
func (r *Refusal) Error() string {
	return r.Reason + ": " + r.Message
}

// parser holds the state of one parse.
type parser struct {
	g          *pack.Grammar
	cmd        *pack.Command
	flags      map[*pack.Flag][]string // canonical values, in the order given
	typed      map[*pack.Flag][]any
	args       map[string]string
	givenFlags map[string]bool // by long name: flags the caller typed
	givenArgs  map[string]bool // arguments the caller typed
	// freeForm is set by rebuild: the positions in the list it built that
	// hold a free-form value (a free_form flag's or argument's, or a
	// content flag's, D149). content is set by rebuild too: the positions
	// that hold a content flag's value.
	freeForm []int
	content  []int
	// files is set by rebuild: the positions that hold a file flag's
	// placeholder (D153).
	files []int
	// settings are the connection's setting values (D140), checked.
	settings map[string]string
}

// Parse parses args (what the caller typed after the pack's command word)
// against g. hints are the client's context hints; they are untrusted and are
// checked exactly like flag values. On refusal the error is a *Refusal.
func Parse(g *pack.Grammar, args []string, hints map[string]string) (*Request, error) {
	return ParseWith(g, args, hints, nil)
}

// ParseWith is Parse for a connection with settings (D140): settings are
// the connection's values by setting name, and an added flag that names a
// setting whose value is not its default is added to the rebuilt list as
// --long=<value>. A setting the pack does not declare, or a value that is
// not one of its values, is an error that is not a *Refusal: the gateway's
// own data is wrong, not the caller's command.
func ParseWith(g *pack.Grammar, args []string, hints map[string]string, settings map[string]string) (*Request, error) {
	checked, err := checkSettings(g.Settings, settings)
	if err != nil {
		return nil, err
	}
	cmd, n := findCommand(g, args)
	if cmd == nil {
		typed := strings.Join(leadingWords(args), " ")
		msg := "no command in the grammar matches"
		if typed != "" {
			msg = fmt.Sprintf("no command in the grammar matches %q", typed)
		}
		if fo := g.FlagsOnlyCommand(); fo != nil {
			msg += fmt.Sprintf("; %q is typed with no command word: give its flags directly", fo.Path)
		}
		acc := &Accepts{}
		for _, c := range g.Commands {
			acc.Commands = append(acc.Commands, c.Path)
		}
		return nil, &Refusal{Reason: UnknownCommand, Message: msg, Accepts: acc}
	}
	p := &parser{g: g, cmd: cmd, flags: map[*pack.Flag][]string{}, typed: map[*pack.Flag][]any{}, args: map[string]string{},
		givenFlags: map[string]bool{}, givenArgs: map[string]bool{}, settings: checked}
	return p.parse(args[n:], hints)
}

// checkSettings checks connection setting values against the pack's
// declared settings and keeps those that add a flag (not the default).
func checkSettings(decl []*pack.ConnectionSetting, settings map[string]string) (map[string]string, error) {
	if len(settings) == 0 {
		return nil, nil
	}
	out := map[string]string{}
	for name, v := range settings {
		var s *pack.ConnectionSetting
		for _, d := range decl {
			if d != nil && d.Name == name {
				s = d
			}
		}
		switch {
		case s == nil:
			return nil, fmt.Errorf("the pack has no connection setting %q", name)
		case !containsValue(s.Values, v):
			return nil, fmt.Errorf("connection setting %s takes one of %s", name, strings.Join(s.Values, ", "))
		case v != s.Default:
			out[name] = v
		}
	}
	return out, nil
}

func containsValue(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// addedFlagRefusal is the refusal for a caller who gives a flag the gateway
// adds (D101), or adds from a connection setting (D140).
func (p *parser) addedFlagRefusal(name string, af *pack.AddedFlag) *Refusal {
	if af.Setting != "" {
		return p.refuse(ForbiddenFlag, "%s is set by the gateway from the connection's %s setting and may not be given", name, af.Setting)
	}
	if af.From != "" {
		return p.refuse(ForbiddenFlag, "%s is set by the gateway to the command's checked %s value and may not be given", name, af.From)
	}
	return p.refuse(ForbiddenFlag, "%s is added by the gateway (always %s) and may not be given", name, af.Text())
}

// leadingWords returns the leading arguments that do not start with a dash.
func leadingWords(args []string) []string {
	for i, a := range args {
		if strings.HasPrefix(a, "-") {
			return args[:i]
		}
	}
	return args
}

// findCommand returns the command whose path is the longest leading run of
// words in args, and the number of words it took. A flags-only command is
// never matched by words: it is the command when nothing was typed or the
// first argument starts with a dash, and takes no words.
func findCommand(g *pack.Grammar, args []string) (*pack.Command, int) {
	for n := len(args); n > 0; n-- {
		if c := g.FindCommand(strings.Join(args[:n], " ")); c != nil && !c.FlagsOnly {
			return c, n
		}
	}
	if fo := g.FlagsOnlyCommand(); fo != nil && (len(args) == 0 || strings.HasPrefix(args[0], "-")) {
		return fo, 0
	}
	return nil, 0
}

func (p *parser) refuse(reason, format string, a ...any) *Refusal {
	return &Refusal{Reason: reason, Message: fmt.Sprintf(format, a...), Command: p.cmd.Path, Accepts: describe(p.cmd)}
}

func (p *parser) parse(rest []string, hints map[string]string) (*Request, error) {
	var positionals []string
	endOfFlags := false
	for i := 0; i < len(rest); i++ {
		tok := rest[i]
		if endOfFlags || tok == "-" || !strings.HasPrefix(tok, "-") {
			positionals = append(positionals, tok)
			continue
		}
		if tok == "--" {
			endOfFlags = true
			continue
		}

		var f *pack.Flag
		var val string
		hasVal := false
		if p.g.SingleDash() {
			// Go flag package style (D125): every name is long, written
			// -name; --name is the same flag. No short names, so no
			// bundles: -abc is the name abc. The name is exact, case
			// included, and ends at the first =.
			name, v, ok := strings.Cut(tok, "=")
			long := name
			if strings.HasPrefix(name, "--") {
				// ---x and --=x name nothing (Go's flag refuses them as bad
				// syntax).
				if len(name) < 3 || !isNameStart(name[2]) {
					return nil, p.refuse(UnknownFlag, "%s is not a flag of %q", quoteArg(name), p.cmd.Path)
				}
				long = name[1:]
			}
			f, val, hasVal = p.cmd.FlagByLong(long), v, ok
			if f == nil {
				if af := p.cmd.AddedFlag(long); af != nil {
					return nil, p.addedFlagRefusal(af.Long, af)
				}
				return nil, p.refuse(UnknownFlag, "%s is not a flag of %q", quoteArg(name), p.cmd.Path)
			}
		} else if strings.HasPrefix(tok, "--") {
			name, v, ok := strings.Cut(tok, "=")
			f, val, hasVal = p.cmd.FlagByLong(name), v, ok
			if f == nil {
				if af := p.cmd.AddedFlag(name); af != nil {
					return nil, p.addedFlagRefusal(af.Long, af)
				}
				return nil, p.refuse(UnknownFlag, "%s is not a flag of %q", quoteArg(name), p.cmd.Path)
			}
		} else {
			if len(tok) != 2 {
				return nil, p.refuse(UnknownFlag, "%s: give each short flag separately, with its value as the next argument", quoteArg(tok))
			}
			f = p.cmd.FlagByShort(tok)
			if f == nil {
				if af := p.cmd.AddedFlag(tok); af != nil {
					return nil, p.addedFlagRefusal(tok, af)
				}
				return nil, p.refuse(UnknownFlag, "%s is not a flag of %q", quoteArg(tok), p.cmd.Path)
			}
		}
		if f.Forbidden != "" {
			return nil, p.refuse(ForbiddenFlag, "%s is refused: %s", f.Long, f.Forbidden)
		}
		if f.GatewayOnly {
			return nil, p.refuse(ForbiddenFlag, "%s is set by the gateway and may not be given", f.Long)
		}
		if _, given := p.flags[f]; given && !f.Repeatable {
			return nil, p.refuse(RepeatedFlag, "%s may be given only once", f.Long)
		}
		// D152: a repeatable flag's cap.
		if f.MaxCount > 0 && len(p.flags[f]) >= f.MaxCount {
			return nil, p.refuse(RepeatedFlag, "%s may be given at most %d times", f.Long, f.MaxCount)
		}

		if f.Type == pack.TypeBool {
			b := true
			if hasVal {
				switch val {
				case "true":
				case "false":
					b = false
				default:
					return nil, p.refuse(BadFormat, "%s takes no value, or =true or =false", f.Long)
				}
			}
			p.flags[f] = append(p.flags[f], strconv.FormatBool(b))
			p.givenFlags[f.Long] = true
			p.typed[f] = append(p.typed[f], b)
			continue
		}
		if !hasVal {
			if i+1 >= len(rest) {
				return nil, p.refuse(MissingArgument, "%s needs a value", f.Long)
			}
			i++
			val = rest[i]
		}
		canon, typed, r := p.check(&f.Spec, val, f.Long)
		if r != nil {
			return nil, r
		}
		p.flags[f] = append(p.flags[f], canon)
		p.givenFlags[f.Long] = true
		p.typed[f] = append(p.typed[f], typed)
	}

	// Positional arguments.
	if len(positionals) > len(p.cmd.Arguments) {
		extra := positionals[len(p.cmd.Arguments)]
		return nil, p.refuse(UnexpectedArgument, "unexpected argument %s; %q takes %d", quoteArg(extra), p.cmd.Path, len(p.cmd.Arguments))
	}
	for i, v := range positionals {
		a := p.cmd.Arguments[i]
		canon, r := p.checkArgument(a, v, "argument "+a.Name)
		if r != nil {
			return nil, r
		}
		p.args[a.Name] = canon
		p.givenArgs[a.Name] = true
	}

	// Values that default to a hint.
	for _, f := range p.cmd.AllFlags {
		if f.DefaultFrom == "" || len(p.flags[f]) > 0 {
			continue
		}
		hint := strings.TrimPrefix(f.DefaultFrom, "hint:")
		v, ok := hints[hint]
		if !ok {
			return nil, p.refuse(MissingArgument, "%s was not given and the client sent no %s hint; the backend may not choose its own default", f.Long, hint)
		}
		canon, typed, r := p.check(&f.Spec, v, "hint "+hint+" (for "+f.Long+")")
		if r != nil {
			return nil, r
		}
		p.flags[f] = []string{canon}
		p.typed[f] = []any{typed}
	}
	for _, a := range p.cmd.Arguments {
		if _, ok := p.args[a.Name]; ok {
			continue
		}
		if a.DefaultFrom != "" {
			hint := strings.TrimPrefix(a.DefaultFrom, "hint:")
			v, ok := hints[hint]
			if !ok {
				return nil, p.refuse(MissingArgument, "argument %s was not given and the client sent no %s hint; the backend may not choose its own default", a.Name, hint)
			}
			canon, r := p.checkArgument(a, v, "hint "+hint+" (for argument "+a.Name+")")
			if r != nil {
				return nil, r
			}
			p.args[a.Name] = canon
		} else if a.Required {
			return nil, p.refuse(MissingArgument, "argument %s is required", a.Name)
		}
	}

	if r := p.checkRequiredFlags(); r != nil {
		return nil, r
	}

	target, r := p.resolveTarget(hints)
	if r != nil {
		return nil, r
	}
	secondary, reason, msg := resolveSecondary(p.cmd, p.flagValues(), p.args)
	if reason != "" {
		return nil, p.refuse(reason, "%s", msg)
	}

	backend, r := p.rebuild()
	if r != nil {
		return nil, r
	}
	req := &Request{
		Command:       p.cmd.Path,
		Operation:     p.cmd.Operation,
		Risk:          p.cmd.Risk,
		Target:        target,
		SecondaryKind: p.cmd.SecondaryKind(),
		Secondary:     secondary,
		Flags:         map[string]any{},
		Arguments:     p.args,
		BackendArgs:   backend,
		Values:        map[string][]string{},
		GivenFlags:    p.givenFlags,
		GivenArgs:     p.givenArgs,
		Settings:      p.settings,
	}
	for _, f := range p.cmd.AllFlags {
		if len(p.flags[f]) > 0 {
			req.Values[f.Long] = append([]string(nil), p.flags[f]...)
			if f.Content != nil {
				req.Content = append(req.Content, f.Long)
			}
			if f.Type == pack.TypeFile {
				req.Files = append(req.Files, f.Long)
			}
		}
		vals := p.typed[f]
		switch {
		case len(vals) == 0:
		case f.Repeatable:
			req.Flags[f.Long] = vals
		default:
			req.Flags[f.Long] = vals[0]
		}
	}
	return req, nil
}

// Rebuild builds a command's backend argument list from canonical flag
// values (by long name) and argument values, the same way Parse does. It is
// used after argument constraints have been applied to a parsed request, so
// the list the backend receives is the one that was checked. Every value is
// checked again exactly as Parse checks it (a positional value may not start
// with a dash, a flag value must fit its flag), so nothing set after the
// parse, such as a constraint's fixed or fill value, can become a flag. A
// name the command does not have is an error.
func Rebuild(cmd *pack.Command, flags map[string][]string, args map[string]string) ([]string, error) {
	return RebuildWith(cmd, flags, args, nil)
}

// RebuildWith is Rebuild for a request parsed with connection settings
// (D140): settings are its Settings, the values that add a flag, which
// were checked when it was parsed.
func RebuildWith(cmd *pack.Command, flags map[string][]string, args map[string]string, settings map[string]string) ([]string, error) {
	p := &parser{cmd: cmd, flags: map[*pack.Flag][]string{}, args: map[string]string{}, settings: settings}
	for long, vals := range flags {
		f := cmd.FlagByLong(long)
		if f == nil {
			return nil, fmt.Errorf("%s is not a flag of %q", long, cmd.Path)
		}
		for _, v := range vals {
			if _, err := CheckFlagValue(f, v); err != nil {
				return nil, fmt.Errorf("%s: %v", long, err)
			}
		}
		p.flags[f] = vals
	}
	for name, v := range args {
		a := cmd.ArgumentByName(name)
		if a == nil {
			return nil, fmt.Errorf("%s is not an argument of %q", name, cmd.Path)
		}
		if _, err := CheckArgumentValue(a, v); err != nil {
			return nil, fmt.Errorf("argument %s: %v", name, err)
		}
		p.args[name] = v
	}
	if r := p.checkRequiredFlags(); r != nil {
		return nil, errors.New(r.Message)
	}
	out, r := p.rebuild()
	if r != nil {
		return nil, r
	}
	return out, nil
}

// checkRequiredFlags refuses a parse, or a rebuild after argument
// constraints, that lacks a required flag, or has a required bool flag that
// is not true: the bounding option it forces would be missing from what
// runs.
func (p *parser) checkRequiredFlags() *Refusal {
	for _, f := range p.cmd.AllFlags {
		if !f.Required {
			continue
		}
		vals := p.flags[f]
		switch {
		case len(vals) == 0:
			return p.refuse(MissingArgument, "%s is required", f.Long)
		case f.Type == pack.TypeBool && vals[len(vals)-1] != "true":
			return p.refuse(MissingArgument, "%s is required and must be true", f.Long)
		}
	}
	return nil
}

// CheckFlagValue checks one value for a flag exactly as Parse checks what a
// caller gives it, and returns its canonical text. A bool flag takes "true"
// or "false". Rules use it for the values an argument constraint names.
func CheckFlagValue(f *pack.Flag, v string) (string, error) {
	if f.Type == pack.TypeBool {
		if v != "true" && v != "false" {
			return "", fmt.Errorf("%q is not true or false", v)
		}
		return v, nil
	}
	p := &parser{cmd: &pack.Command{}}
	canon, _, r := p.check(&f.Spec, v, "the value")
	if r != nil {
		return "", errors.New(r.Message)
	}
	return canon, nil
}

// CheckArgumentValue checks one value for a positional argument exactly as
// Parse checks one: it may not start with a dash (the rebuilt list could
// not tell it from a flag) and must fit the argument's spec.
func CheckArgumentValue(a *pack.Argument, v string) (string, error) {
	p := &parser{cmd: &pack.Command{}}
	canon, r := p.checkArgument(a, v, "the value")
	if r != nil {
		return "", errors.New(r.Message)
	}
	return canon, nil
}

// resolveTarget follows target.from in order. A target taken from a hint is
// checked like a flag value and injected through the first flag or argument
// source, so the backend is always told the target explicitly.
func (p *parser) resolveTarget(hints map[string]string) (*Target, *Refusal) {
	var target *Target
	for _, src := range p.cmd.Target.From {
		kind, name, _ := strings.Cut(src, ":")
		switch kind {
		case "flag":
			f := p.cmd.FlagByName(name)
			if f != nil && len(p.flags[f]) > 0 {
				target = &Target{Kind: f.Target, Value: p.flags[f][0], Source: src}
			}
		case "argument":
			a := p.cmd.ArgumentByName(name)
			if v, ok := p.args[name]; ok && a != nil {
				target = &Target{Kind: a.Target, Value: v, Source: src}
			}
		case "hint":
			v, ok := hints[name]
			if !ok {
				continue
			}
			inj := p.injectionSource()
			if inj == "" {
				continue // the loader refuses such a grammar
			}
			ik, in, _ := strings.Cut(inj, ":")
			what := "hint " + name
			if ik == "flag" {
				f := p.cmd.FlagByName(in)
				canon, typed, r := p.check(&f.Spec, v, what)
				if r != nil {
					return nil, r
				}
				p.flags[f] = []string{canon}
				p.typed[f] = []any{typed}
				target = &Target{Kind: f.Target, Value: canon, Source: src}
			} else {
				a := p.cmd.ArgumentByName(in)
				canon, r := p.checkArgument(a, v, what)
				if r != nil {
					return nil, r
				}
				p.args[a.Name] = canon
				target = &Target{Kind: a.Target, Value: canon, Source: src}
			}
		}
		if target != nil {
			break
		}
	}
	if target == nil {
		if p.cmd.Target.Required {
			r := p.refuse(TargetMissing, "%q needs a target; give one of: %s", p.cmd.Path, strings.Join(p.cmd.Target.From, ", "))
			r.PrimaryMissing = true
			return nil, r
		}
		return nil, nil
	}

	// Only one primary target per request: another value that names one
	// would reach the backend without being the one policy checks. The
	// secondary target's sources are checked by resolveSecondary.
	primary := func(src string) bool {
		for _, s := range p.cmd.Target.From {
			if s == src {
				return true
			}
		}
		return false
	}
	for _, f := range p.cmd.AllFlags {
		src := "flag:" + f.Name
		if f.Target != "" && primary(src) && len(p.flags[f]) > 0 && target.Source != src && !injectedInto(target, src, p) {
			return nil, p.refuse(UnexpectedArgument, "%s names a second target; give only one target", f.Long)
		}
	}
	for _, a := range p.cmd.Arguments {
		src := "argument:" + a.Name
		if _, ok := p.args[a.Name]; ok && a.Target != "" && primary(src) && target.Source != src && !injectedInto(target, src, p) {
			return nil, p.refuse(UnexpectedArgument, "argument %s names a second target; give only one target", a.Name)
		}
	}
	return target, nil
}

// flagValues returns the canonical values of the parse by long name.
func (p *parser) flagValues() map[string][]string {
	out := map[string][]string{}
	for f, v := range p.flags {
		if len(v) > 0 {
			out[f.Long] = v
		}
	}
	return out
}

// SecondaryValue is the secondary target a source's value names (D56): for
// a value of format jira-issue or jira-issue-key, the project key of an
// issue key (PROJ-123 names PROJ) and nothing for an issue number, whose
// project cannot be known without asking Jira (jira-issue-key refuses one
// before this); for any other format, the value itself.
func SecondaryValue(s *pack.Spec, v string) (string, bool) {
	if s.Format == "jira-issue" || s.Format == "jira-issue-key" {
		key, _, ok := strings.Cut(v, "-")
		if !ok || !jiraProjectRe.MatchString(key) {
			return "", false
		}
		return key, true
	}
	return v, v != ""
}

// SecondaryValueFormat is the format of the value a secondary source of
// the given format names (D56): a jira-issue or jira-issue-key source names
// a jira-project key; a source of any other format names a value of that
// format (pack.ValueFormat).
func SecondaryValueFormat(format string) string {
	return pack.ValueFormat(format)
}

// resolveSecondary works out the secondary target of a command (D56) from
// canonical flag values (by long name) and argument values. Every source
// with a value must name the same target: two that disagree are refused
// (unexpected_argument), and a value that names none (an issue number)
// leaves the request naming none, even when another source names one,
// because the backend would act on that value too. A required secondary
// target that is not named is target_missing. A write (D153) acts only in
// a secondary target it names: one that names none, required or not (an
// issue number, a source left out), is missing_secondary. On refusal it
// returns the reason code and a message.
func resolveSecondary(cmd *pack.Command, flags map[string][]string, args map[string]string) (*Target, string, string) {
	sec := cmd.Target.Secondary
	if sec == nil {
		return nil, "", ""
	}
	var found *Target
	var foundWhat string
	unknown := ""
	for _, src := range sec.From {
		kind, name, _ := strings.Cut(src, ":")
		var spec *pack.Spec
		var v, what string
		switch kind {
		case "flag":
			f := cmd.FlagByName(name)
			if f == nil || len(flags[f.Long]) == 0 {
				continue
			}
			spec, v, what = &f.Spec, flags[f.Long][0], f.Long
		case "argument":
			a := cmd.ArgumentByName(name)
			val, ok := args[name]
			if a == nil || !ok {
				continue
			}
			spec, v, what = &a.Spec, val, "argument "+name
		default:
			continue // the loader refuses any other source
		}
		named, ok := SecondaryValue(spec, v)
		if !ok {
			if unknown == "" {
				unknown = what
			}
			continue
		}
		if found != nil && found.Value != named {
			return nil, UnexpectedArgument, fmt.Sprintf("%s names %s %s but %s names %s %s; give one %s", foundWhat, sec.Kind, quoteArg(found.Value), what, sec.Kind, quoteArg(named), sec.Kind)
		}
		if found == nil {
			found, foundWhat = &Target{Kind: sec.Kind, Value: named, Source: src}, what
		}
	}
	if unknown != "" {
		found = nil
	}
	if found == nil && cmd.Operation == "write" {
		msg := fmt.Sprintf("%q is a write, which acts only in a %s it names; give one of: %s", cmd.Path, sec.Kind, strings.Join(sec.From, ", "))
		switch {
		case unknown != "":
			msg = fmt.Sprintf("%q is a write, which acts only in a %s it names, and %s names none; give one of: %s", cmd.Path, sec.Kind, unknown, strings.Join(sec.From, ", "))
		case len(sec.From) == 0:
			msg = fmt.Sprintf("%q is a write, which acts only in a %s it names, and the grammar gives it no way to name one", cmd.Path, sec.Kind)
		}
		return nil, MissingSecondary, msg
	}
	if found == nil && sec.Required {
		msg := fmt.Sprintf("%q needs a %s; give one of: %s", cmd.Path, sec.Kind, strings.Join(sec.From, ", "))
		if unknown != "" {
			msg = fmt.Sprintf("%q needs a %s, and %s names none; give one of: %s", cmd.Path, sec.Kind, unknown, strings.Join(sec.From, ", "))
		}
		return nil, TargetMissing, msg
	}
	return found, "", ""
}

// Targets works out the primary and secondary targets of a command again
// from canonical flag values (by long name) and argument values, the way
// Parse does, but with no hints: a hint's value was already put into its
// flag or argument. The executor uses it after argument constraints have
// set or filled values, to make sure the backend acts on the targets that
// were checked. Only Kind and Value are meaningful in the result.
func Targets(cmd *pack.Command, flags map[string][]string, args map[string]string) (*Target, *Target, error) {
	var primary *Target
	for _, src := range cmd.Target.From {
		kind, name, _ := strings.Cut(src, ":")
		switch kind {
		case "flag":
			if f := cmd.FlagByName(name); f != nil && len(flags[f.Long]) > 0 {
				primary = &Target{Kind: f.Target, Value: flags[f.Long][0], Source: src}
			}
		case "argument":
			if a := cmd.ArgumentByName(name); a != nil {
				if v, ok := args[name]; ok {
					primary = &Target{Kind: a.Target, Value: v, Source: src}
				}
			}
		}
		if primary != nil {
			break
		}
	}
	secondary, reason, msg := resolveSecondary(cmd, flags, args)
	if reason != "" {
		return nil, nil, errors.New(reason + ": " + msg)
	}
	return primary, secondary, nil
}

// injectedInto reports whether target came from a hint carried by src.
func injectedInto(target *Target, src string, p *parser) bool {
	return strings.HasPrefix(target.Source, "hint:") && p.injectionSource() == src
}

// injectionSource is the first flag or argument source in target.from.
func (p *parser) injectionSource() string {
	for _, src := range p.cmd.Target.From {
		if strings.HasPrefix(src, "flag:") || strings.HasPrefix(src, "argument:") {
			return src
		}
	}
	return ""
}

// rebuild builds the backend argument list from the parsed form: the command
// words (none for a flags-only command), the flags the gateway adds (D101)
// in the order listed, the positional arguments in declared order, then the
// flags in grammar order by long name. A command with a backend template
// (D138) gets the template instead (rebuildTemplate).
func (p *parser) rebuild() ([]string, *Refusal) {
	var out []string
	p.freeForm, p.content, p.files = nil, nil, nil
	if p.cmd.Backend != nil {
		return p.rebuildTemplate()
	}
	if !p.cmd.FlagsOnly {
		out = strings.Fields(p.cmd.Path)
	}
	for _, af := range p.cmd.AddedFlags {
		if af.From != "" {
			// D146: the value is one of the command's own, as checked
			// (the loader allows one value of a checked shape). Joined to
			// the flag when it starts with a dash, as a flag's value is.
			name := af.From
			v, ok := p.fromValue(name)
			if !ok {
				return nil, p.refuse(MissingArgument, "%s is needed: the gateway adds %s from it", name, af.Long)
			}
			if strings.HasPrefix(v, "-") {
				out = append(out, af.Long+"="+v)
			} else {
				out = append(out, af.Long, v)
			}
			continue
		}
		if af.Setting != "" {
			// From the connection's setting (D140), only when its value is
			// not the default; joined, so a backend whose flag takes an
			// optional value (go-sqlcmd's -N) never reads past it.
			if v := p.settings[af.Setting]; v != "" {
				out = append(out, af.Long+"="+v)
			}
			continue
		}
		out = append(out, af.Long)
		if af.Value != "" {
			out = append(out, af.Value)
		}
	}
	gap := ""
	for _, a := range p.cmd.Arguments {
		v, ok := p.args[a.Name]
		if !ok {
			if gap == "" {
				gap = a.Name
			}
			continue
		}
		if gap != "" {
			return nil, p.refuse(MissingArgument, "argument %s is needed before argument %s", gap, a.Name)
		}
		if a.FreeForm {
			p.freeForm = append(p.freeForm, len(out))
		}
		out = append(out, v)
	}
	for _, f := range p.cmd.AllFlags {
		for _, v := range p.flags[f] {
			switch {
			case f.Type == pack.TypeBool:
				if v == "true" {
					out = append(out, f.Long)
				}
			case strings.HasPrefix(v, "-"):
				// The value is joined to its flag: the position holds both.
				p.mark(f, len(out))
				out = append(out, f.Long+"="+v)
			default:
				p.mark(f, len(out)+1)
				out = append(out, f.Long, v)
			}
		}
	}
	return out, nil
}

// mark records position i of the list being rebuilt as holding f's value
// when f is free-form or content (D149): a content value counts as
// free-form too, so the export never ships its text (D106).
func (p *parser) mark(f *pack.Flag, i int) {
	if f.FreeForm || f.Content != nil {
		p.freeForm = append(p.freeForm, i)
	}
	if f.Content != nil {
		p.content = append(p.content, i)
	}
	if f.Type == pack.TypeFile {
		p.files = append(p.files, i)
	}
}

// fromValue is the value of the command's flag (by reference name) or
// argument that an added flag's from names (D146): the flag's one value,
// or the argument's.
func (p *parser) fromValue(name string) (string, bool) {
	f, a := p.cmd.TemplateValue(name)
	switch {
	case f != nil:
		if vals := p.flags[f]; len(vals) > 0 {
			return vals[0], true
		}
	case a != nil:
		v, ok := p.args[a.Name]
		return v, ok
	}
	return "", false
}

// rebuildTemplate builds a templated command's list (D138): the template's
// fixed words, then one endpoint of its fixed segments and the command's
// values, each percent-encoded once (EncodeComponent), so a value is always
// one segment or one parameter value and never holds a character the
// backend reads itself (glab api's ":" placeholders, "://", "/", "?", "&",
// "#", "%"). A parameter with no value, or a false bool, is left out. The
// caller's flags and arguments appear nowhere else.
func (p *parser) rebuildTemplate() ([]string, *Refusal) {
	t := p.cmd.Backend
	value := func(name string) (string, bool) {
		f, a := p.cmd.TemplateValue(name)
		switch {
		case f != nil:
			if vals := p.flags[f]; len(vals) > 0 {
				v := vals[len(vals)-1]
				if f.Type == pack.TypeBool && v != "true" {
					return "", false
				}
				return v, true
			}
		case a != nil:
			v, ok := p.args[a.Name]
			return v, ok
		}
		return "", false
	}
	segs := make([]string, 0, len(t.Endpoint))
	for _, s := range t.Endpoint {
		name, ok := pack.TemplatePlaceholder(s)
		if !ok {
			segs = append(segs, s)
			continue
		}
		v, ok := value(name)
		if !ok {
			return nil, p.refuse(MissingArgument, "%s is needed: it is part of the backend's endpoint", name)
		}
		if v == "." || v == ".." {
			// The loader asks for a format here; this holds whatever the
			// format says.
			return nil, p.refuse(BadFormat, "%s: %s cannot be a segment of the endpoint", name, quoteArg(v))
		}
		segs = append(segs, EncodeComponent(v))
	}
	endpoint := strings.Join(segs, "/")
	var params []string
	for _, q := range t.Query {
		v := q.Value
		if name, ok := pack.TemplatePlaceholder(v); ok {
			if v, ok = value(name); !ok {
				continue
			}
			v = EncodeComponent(v)
		}
		params = append(params, q.Name+"="+v)
	}
	if len(params) > 0 {
		endpoint += "?" + strings.Join(params, "&")
	}
	if len(endpoint) > MaxValueLength {
		// D138: the request line stays near 4 KB whatever the
		// values (each is bounded, but encoding can triple a value).
		return nil, p.refuse(OutOfRange, "the backend's endpoint would be longer than %d bytes once its values are encoded; give shorter values", MaxValueLength)
	}
	return append(append([]string(nil), t.Args...), endpoint), nil
}

// EncodeComponent percent-encodes every byte of v except the unreserved
// characters of RFC 3986 (A-Z, a-z, 0-9, "-", ".", "_", "~"), as %XX in
// upper case: a template's value (D138), encoded once. "/" becomes %2F, so
// a path is one segment (GitLab's URL-encoded project path and file path),
// and ":", "?", "#", "&", "=", "+", "%", spaces and every non-ASCII byte
// are encoded too, so the value can add no segment, parameter or
// placeholder.
func EncodeComponent(v string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(v); i++ {
		c := v[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '.' || c == '_' || c == '~' {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&15])
	}
	return b.String()
}

// FreeFormPositions returns the positions in r.BackendArgs that hold a
// free-form value (a flag or argument marked free_form, D49, D50, or a flag
// marked content, D149): the value itself, or, for a value that starts with
// a dash, the one --flag=value element that holds it. It rebuilds the list
// from r's values as Rebuild does and refuses a request whose BackendArgs
// that rebuild does not give, so the positions always describe the list the
// backend received. Nil when there are none. The execution log records them
// (D106).
func FreeFormPositions(cmd *pack.Command, r *Request) ([]int, error) {
	p, err := rebuildRequest(cmd, r)
	if err != nil {
		return nil, err
	}
	return p.freeForm, nil
}

// ContentPositions returns the positions in r.BackendArgs that hold a
// content value (a flag marked content, D149), as FreeFormPositions does
// for free-form ones: the value itself, or the one --flag=value element
// that holds a value starting with a dash. Nil when there are none. The
// execution log keeps a placeholder and a digest at these positions.
func ContentPositions(cmd *pack.Command, r *Request) ([]int, error) {
	p, err := rebuildRequest(cmd, r)
	if err != nil {
		return nil, err
	}
	return p.content, nil
}

// FilePositions returns the positions in r.BackendArgs that hold a file
// flag's placeholder (D153), as ContentPositions does for content values.
// A placeholder never starts with a dash, so each is an element of its own.
// Nil when there are none. The core puts the run's file path there, and the
// log a placeholder.
func FilePositions(cmd *pack.Command, r *Request) ([]int, error) {
	p, err := rebuildRequest(cmd, r)
	if err != nil {
		return nil, err
	}
	return p.files, nil
}

// rebuildRequest rebuilds r's list from its values and checks that it is
// r.BackendArgs; the parser it returns holds the free-form and content
// positions of that list.
func rebuildRequest(cmd *pack.Command, r *Request) (*parser, error) {
	if cmd == nil || r == nil {
		return nil, errors.New("no command")
	}
	p := &parser{cmd: cmd, flags: map[*pack.Flag][]string{}, args: map[string]string{}, settings: r.Settings}
	for long, vals := range r.Values {
		f := cmd.FlagByLong(long)
		if f == nil {
			return nil, fmt.Errorf("%s is not a flag of %q", long, cmd.Path)
		}
		p.flags[f] = vals
	}
	for name, v := range r.Arguments {
		p.args[name] = v
	}
	out, ref := p.rebuild()
	if ref != nil {
		return nil, ref
	}
	if len(out) != len(r.BackendArgs) {
		return nil, errors.New("the backend arguments are not the ones the request's values give")
	}
	for i := range out {
		if out[i] != r.BackendArgs[i] {
			return nil, errors.New("the backend arguments are not the ones the request's values give")
		}
	}
	return p, nil
}

// checkArgument checks a positional value. A positional value may not start
// with a dash, because the rebuilt list could not tell it from a flag.
func (p *parser) checkArgument(a *pack.Argument, v, what string) (string, *Refusal) {
	if strings.HasPrefix(v, "-") {
		return "", p.refuse(BadFormat, "%s: %s starts with a dash, which a positional value may not", what, quoteArg(v))
	}
	canon, _, r := p.check(&a.Spec, v, what)
	return canon, r
}

// check validates one value against its spec and returns its canonical text
// and typed value.
func (p *parser) check(s *pack.Spec, v, what string) (string, any, *Refusal) {
	if v == "" {
		return "", nil, p.refuse(BadFormat, "%s: the value is empty", what)
	}
	if !utf8.ValidString(v) {
		return "", nil, p.refuse(BadFormat, "%s: the value is not valid UTF-8", what)
	}
	// D153: a file's placeholder is the tg client's, and only a file flag
	// takes one; anywhere else it is refused, so no file can be put in
	// place of a value the grammar checked.
	if s.Type == pack.TypeFile {
		return p.checkFile(s, v, what)
	}
	if xfer.HasPlaceholderPrefix(v) {
		return "", nil, p.refuse(BadFormat, "%s: a value starting with %s or %s is the tg client's placeholder for a file, which only a file flag takes", what, xfer.InPrefix, xfer.OutPrefix)
	}
	if s.Content != nil {
		return p.checkContent(s, v, what)
	}
	for _, r := range v {
		if unicode.IsControl(r) {
			return "", nil, p.refuse(BadFormat, "%s: the value holds a control character", what)
		}
		if IsBidiControl(r) {
			return "", nil, p.refuse(BadFormat, "%s: the value holds a bidirectional formatting character (U+%04X)", what, r)
		}
		if IsFormatChar(r) {
			return "", nil, p.refuse(BadFormat, "%s: the value holds an invisible format character (U+%04X)", what, r)
		}
		if s.ASCIIOnly && r > 0x7f {
			// D102: Windows hands an ANSI program its command line in the
			// code page, with best-fit mapping (a full-width backslash
			// becomes \, a full-width quote "). The message names the
			// character, never the value.
			return "", nil, p.refuse(BadFormat, "%s: the value holds U+%04X; this backend reads an ANSI command line, which could turn it into another character, so values are ASCII only", what, r)
		}
	}
	if len(v) > MaxValueLength {
		return "", nil, p.refuse(OutOfRange, "%s: the value is longer than %d bytes", what, MaxValueLength)
	}
	if s.NoAtPrefix && strings.HasPrefix(v, "@") {
		// The backend reads such an argument as a local file's name (the
		// grammar's at_files): refused whatever the type, free-form
		// values included. The message does not quote the value.
		return "", nil, p.refuse(BadFormat, "%s: the value starts with @, which this backend reads as the name of a local file", what)
	}
	switch s.Type {
	case pack.TypeString:
		if s.MaxLength != nil && utf8.RuneCountInString(v) > *s.MaxLength {
			return "", nil, p.refuse(OutOfRange, "%s: longer than %d characters", what, *s.MaxLength)
		}
		if s.Format != "" {
			ok, known := formatCheckers[s.Format]
			if !known || !ok(v) {
				return "", nil, p.refuse(BadFormat, "%s: %s is not a valid %s", what, quoteArg(v), s.Format)
			}
		}
		if start := RefusedStartOf(s, v); start != "" {
			// The message names the grammar's entry, never the value: it
			// is a query.
			return "", nil, p.refuse(BadFormat, "%s: the value starts with %q, which the backend reads as one of its own commands, not as a query", what, start)
		}
		return v, v, nil
	case pack.TypeInt:
		if !intRe.MatchString(v) {
			return "", nil, p.refuse(BadFormat, "%s: %s is not a whole number", what, quoteArg(v))
		}
		n, err := strconv.Atoi(v)
		if err != nil {
			return "", nil, p.refuse(BadFormat, "%s: %s is not a whole number", what, quoteArg(v))
		}
		if s.Min != nil && n < *s.Min {
			return "", nil, p.refuse(OutOfRange, "%s: %d is below the minimum %d", what, n, *s.Min)
		}
		if s.Max != nil && n > *s.Max {
			return "", nil, p.refuse(OutOfRange, "%s: %d is above the maximum %d", what, n, *s.Max)
		}
		return strconv.Itoa(n), n, nil
	case pack.TypeEnum:
		for _, allowed := range s.Values {
			if v == allowed {
				return v, v, nil
			}
		}
		return "", nil, p.refuse(BadFormat, "%s: %s is not one of %s", what, quoteArg(v), strings.Join(s.Values, ", "))
	case pack.TypeDate:
		if !isDate(v) {
			return "", nil, p.refuse(BadFormat, "%s: %s is not a date (YYYY-MM-DD) or an ISO 8601 timestamp", what, quoteArg(v))
		}
		return v, v, nil
	case pack.TypeJSON:
		// One JSON value, checked against its declared types only (D50).
		// The message never quotes the value: it is a query.
		canon, err := checkJSON(s.JSONSchema, v)
		if err != nil {
			return "", nil, p.refuse(BadFormat, "%s: the JSON value %v", what, err)
		}
		return canon, json.RawMessage(canon), nil
	}
	return "", nil, p.refuse(BadFormat, "%s: the grammar gives an unknown type %q", what, s.Type)
}

// checkFile checks a file flag's value (D148, D153): only the placeholder
// the tg client puts in place of the file the caller named, tg-file:<n> for
// a flag whose file goes in, tg-out:<n> for one whose file comes out. A
// path, or the placeholder of the other direction, is refused: the core
// never takes a path for a file, and the client sends a placeholder only
// for a flag in its own compiled table (threat model C14).
func (p *parser) checkFile(s *pack.Spec, v, what string) (string, any, *Refusal) {
	dir, _, ok := xfer.ParsePlaceholder(v)
	if s.File == nil {
		return "", nil, p.refuse(BadFormat, "%s: the grammar gives a file with no file rules", what)
	}
	if !ok {
		return "", nil, p.refuse(BadFormat, "%s takes a file, which the tg client reads or writes itself and sends in the request; this value is not the client's placeholder for one (a tg that does not know this flag sends the path, which is never taken)", what)
	}
	if dir != s.File.Direction {
		return "", nil, p.refuse(BadFormat, "%s takes a file going %s, and the placeholder is for a file going %s", what, s.File.Direction, dir)
	}
	return v, v, nil
}

// checkContent checks a content value (D149) and returns its canonical
// text: every CRLF becomes LF; LF and TAB are accepted, and a lone CR, every
// other control character, every bidirectional formatting character (D95)
// and every other invisible format character (D151) are refused; the result
// is at most the spec's max_bytes (never more than pack.MaxContentBytes)
// bytes and max_length characters; it is none of refused_values, and no line
// starts with an entry of refused_line_start after its leading white space
// (both compared without regard to case). The value is the one place the
// parser allows more than MaxValueLength bytes. Messages never quote the
// value.
func (p *parser) checkContent(s *pack.Spec, v, what string) (string, any, *Refusal) {
	limit := s.Content.MaxBytes
	if limit <= 0 || limit > pack.MaxContentBytes {
		limit = pack.MaxContentBytes
	}
	// A value of more than twice the limit is too long whatever it holds:
	// CRLF to LF at most halves it. This bounds the work below.
	if len(v) > 2*limit {
		return "", nil, p.refuse(OutOfRange, "%s: the value is longer than %d bytes", what, limit)
	}
	v = strings.ReplaceAll(v, "\r\n", "\n")
	for _, r := range v {
		switch {
		case r == '\n' || r == '\t':
		case r == '\r':
			return "", nil, p.refuse(BadFormat, "%s: the value holds a carriage return that does not end a line (CR LF); give lines ending in LF", what)
		case unicode.IsControl(r):
			return "", nil, p.refuse(BadFormat, "%s: the value holds a control character other than a line feed or a tab", what)
		case IsBidiControl(r):
			return "", nil, p.refuse(BadFormat, "%s: the value holds a bidirectional formatting character (U+%04X)", what, r)
		case IsFormatChar(r):
			return "", nil, p.refuse(BadFormat, "%s: the value holds an invisible format character (U+%04X)", what, r)
		case s.ASCIIOnly && r > 0x7f:
			return "", nil, p.refuse(BadFormat, "%s: the value holds U+%04X; this backend reads an ANSI command line, which could turn it into another character, so values are ASCII only", what, r)
		}
	}
	if len(v) > limit {
		return "", nil, p.refuse(OutOfRange, "%s: the value is longer than %d bytes", what, limit)
	}
	if s.MaxLength != nil && utf8.RuneCountInString(v) > *s.MaxLength {
		return "", nil, p.refuse(OutOfRange, "%s: longer than %d characters", what, *s.MaxLength)
	}
	if s.NoAtPrefix && strings.HasPrefix(v, "@") {
		return "", nil, p.refuse(BadFormat, "%s: the value starts with @, which this backend reads as the name of a local file", what)
	}
	for _, rv := range s.Content.RefusedValues {
		if strings.EqualFold(v, rv) {
			return "", nil, p.refuse(BadFormat, "%s: the value is %q, which the backend does not read as text", what, rv)
		}
	}
	if start, line := RefusedLineStartOf(s, v); start != "" {
		return "", nil, p.refuse(BadFormat, "%s: line %d starts with %q, which the backend's server could read as a command", what, line, start)
	}
	return v, v, nil
}

// RefusedLineStartOf returns the entry of a content value's
// refused_line_start (D149) that a line of v starts with, and that line's
// number from 1, or "" and 0. v's lines end in LF; each is compared after
// its leading white space (spaces, tabs and other Unicode spaces) and
// invisible format characters (Unicode category Cf), without regard to
// case. The parser refuses a Cf character in every value before this
// (D151), so skipping them changes nothing there; it keeps the function
// right for any text it is given (the fuzz invariants call it).
func RefusedLineStartOf(s *pack.Spec, v string) (string, int) {
	if s.Content == nil || len(s.Content.RefusedLineStart) == 0 {
		return "", 0
	}
	for n, line := range strings.Split(v, "\n") {
		t := strings.TrimLeftFunc(line, func(r rune) bool { return unicode.IsSpace(r) || unicode.Is(unicode.Cf, r) })
		for _, pre := range s.Content.RefusedLineStart {
			if hasPrefixFold(t, pre) {
				return pre, n + 1
			}
		}
	}
	return "", 0
}

// RefusedStartOf returns the entry of the spec's refused_start that v starts
// with, or "": v's leading spaces are skipped (only spaces: a tab is a
// control character, refused before this), then each prefix is compared
// with v's start and each word with v's first word (up to the first
// character that is not a letter, digit or underscore, so EXIT(SELECT 1)
// and ON ERROR start with the words EXIT and ON), without regard to case.
// Case folding is Go's simple folding, the one go-sqlcmd's (?i) command
// patterns use.
func RefusedStartOf(s *pack.Spec, v string) string {
	rs := s.RefusedStart
	if rs == nil {
		return ""
	}
	t := strings.TrimLeft(v, " ")
	for _, pre := range rs.Prefixes {
		if hasPrefixFold(t, pre) {
			return pre
		}
	}
	first := t
	if end := strings.IndexFunc(t, func(r rune) bool { return !IsWordRune(r) }); end >= 0 {
		first = t[:end]
	}
	for _, w := range rs.Words {
		if strings.EqualFold(first, w) {
			return w
		}
	}
	return ""
}

// IsWordRune reports whether r belongs to a word of refused_start: a letter,
// a digit or an underscore.
func IsWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

// hasPrefixFold reports whether s starts with prefix, rune by rune without
// regard to case.
func hasPrefixFold(s, prefix string) bool {
	for _, pr := range prefix {
		r, size := utf8.DecodeRuneInString(s)
		if size == 0 || !strings.EqualFold(string(r), string(pr)) {
			return false
		}
		s = s[size:]
	}
	return true
}

// isNameStart reports whether b can start a long flag's name after its
// dashes: a letter or digit (pack.longRe; capitals for a name the backend
// writes that way, which then simply does not match).
func isNameStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

// quoteArg quotes a caller's value for a message, cut to a readable length.
func quoteArg(v string) string {
	const max = 80
	if len(v) > max {
		v = v[:max] + "..."
	}
	return strconv.Quote(v)
}

// describe lists what a command accepts, leaving out flags the caller may not
// give.
func describe(c *pack.Command) *Accepts {
	acc := &Accepts{}
	for _, a := range c.Arguments {
		if a.Required {
			acc.Arguments = append(acc.Arguments, "<"+a.Name+">")
		} else {
			acc.Arguments = append(acc.Arguments, "["+a.Name+"]")
		}
	}
	for _, f := range c.AllFlags {
		if f.Forbidden != "" || f.GatewayOnly {
			continue
		}
		s := f.Long
		if f.Short != "" {
			s += ", " + f.Short
		}
		switch f.Type {
		case pack.TypeBool:
		case pack.TypeEnum:
			s += " <" + strings.Join(f.Values, "|") + ">"
		default:
			s += " <" + f.Type + ">"
		}
		if f.Repeatable {
			s += " (repeatable)"
		}
		if f.Required {
			s += " (required)"
		}
		acc.Flags = append(acc.Flags, s)
	}
	return acc
}
