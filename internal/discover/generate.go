package discover

import (
	"bytes"
	"errors"
	"fmt"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Options say what to generate.
type Options struct {
	Pack     string
	Versions string
	// Commands are the paths to put in the draft, in this order.
	Commands []string
	// Reads are paths a person states are reads, for a listing that marks
	// neither reads nor writes (sf). Every other command of such a listing
	// is written as a write.
	Reads []string
	// Forbid maps a flag's long name to the reason it is always refused.
	// It applies to every generated command that has the flag.
	Forbid map[string]string
	// Targets maps a flag's long name to the target kind it names.
	Targets map[string]string
	// Source says where the listing came from, for the header comment.
	Source string
}

// Generate writes a draft grammar (tg-grammar/v0) for the chosen commands.
// It is a starting point for a person to curate, never a finished grammar:
//
//   - operation is read only when the listing marks the command as a read
//     (twg), or, for a listing without a marker (sf), when the command is in
//     opts.Reads. A command marked as a write, of unknown access, or not
//     classified is written as a write, which can never be enabled. A Reads
//     entry for a command the listing marks as a write or unknown is an
//     error: the generator never overrules a marker towards read.
//   - every flag that names a target, from opts.Targets, makes the target
//     required (the gateway never lets a backend fall back to a default).
//   - a write keeps the write contract (D146), so the draft loads: risk
//     high, and a required target. A write with no target flag is left out
//     of the draft, named in a comment above the commands ("a write needs a
//     required target: add it by hand"); when every command named is such a
//     write, Generate fails.
//   - flags are typed bool, enum or string, as the listing shows them; a
//     reviewer narrows strings (int, formats, max_length) and adds free_form
//     where a value is a query.
//
// Comments in the draft say what a reviewer must check.
func Generate(l *Listing, o Options) ([]byte, error) {
	if len(o.Commands) == 0 {
		return nil, errors.New("name at least one command")
	}
	reads := map[string]bool{}
	for _, r := range o.Reads {
		reads[r] = true
	}
	var missing []string
	for _, p := range o.Commands {
		if l.Commands[p] == nil {
			missing = append(missing, p)
		}
	}
	for r := range reads {
		if l.Commands[r] == nil {
			missing = append(missing, r)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return nil, fmt.Errorf("not in the listing: %s", strings.Join(missing, ", "))
	}
	for r := range reads {
		if l.HasMarker && l.Commands[r].Access != AccessRead {
			return nil, fmt.Errorf("%s: the listing marks it as %s; the generator never makes it a read", r, l.Commands[r].Access)
		}
	}

	doc := mapping()
	doc.HeadComment = fmt.Sprintf("Draft grammar written by tg packs generate from %s.\n"+
		"Curate every entry before use: summary, operation, risk, types, formats, free_form,\n"+
		"forbidden flags and the target. Format: docs/pack-format.md (tg-grammar/v0).", orDefault(o.Source, "a "+l.Format+" listing"))
	add(doc, "schema", str("tg-grammar/v0"))
	add(doc, "pack", str(o.Pack))
	add(doc, "versions", str(o.Versions))

	shared := map[string]string{} // long name to shared key
	if len(l.Globals) > 0 {
		sf := mapping()
		for _, f := range l.Globals {
			key := strings.ReplaceAll(strings.TrimPrefix(f.Long, "--"), "-", "_")
			shared[f.Long] = key
			n := flagNode(f, o, false)
			// A block mapping's line comment would land after its last
			// line; put the notes on the key instead.
			k := str(key)
			k.LineComment, n.LineComment = n.LineComment, ""
			sf.Content = append(sf.Content, k, n)
		}
		k := str("shared_flags")
		k.HeadComment = "Flags every command of the CLI accepts."
		sf.Style = 0
		doc.Content = append(doc.Content, k, sf)
	}

	cmds := &yaml.Node{Kind: yaml.SequenceNode}
	var leftOut []string
	for _, p := range o.Commands {
		c := l.Commands[p]
		// A write needs a required target (D146): one with no target flag
		// would make the draft fail to load, so it is left out and named.
		if op, _ := operationOf(l, c, reads[p]); op == AccessWrite {
			if from, _ := targetSources(l, c, o, shared); len(from) == 0 {
				leftOut = append(leftOut, p)
				continue
			}
		}
		cmds.Content = append(cmds.Content, commandNode(l, c, o, reads[p], shared))
	}
	if len(cmds.Content) == 0 {
		return nil, fmt.Errorf("every command named is a write with no target flag (%s); a write needs a required target: add it by hand", strings.Join(leftOut, ", "))
	}
	k := str("commands")
	if len(leftOut) > 0 {
		var lines []string
		for _, p := range leftOut {
			lines = append(lines, "Left out: "+p+": a write needs a required target: add it by hand (the listing shows no target flag for it).")
		}
		k.HeadComment = strings.Join(lines, "\n")
	}
	doc.Content = append(doc.Content, k, cmds)

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func commandNode(l *Listing, c *Command, o Options, statedRead bool, shared map[string]string) *yaml.Node {
	n := mapping()
	add(n, "path", str(c.Path))
	if c.Tool != "" {
		tool := str(c.Tool)
		tool.LineComment = "the server's name for the tool"
		add(n, "tool", tool)
	}
	summary := c.Summary
	if summary == "" {
		summary = "TODO: write the reviewed summary."
	}
	add(n, "summary", str(summary))

	op, opNote := operationOf(l, c, statedRead)
	opNode := str(op)
	opNode.LineComment = opNote
	add(n, "operation", opNode)
	// A json value is always free-form (D49, D50), and so is its command.
	for _, f := range c.Flags {
		if _, forbidden := o.Forbid[f.Long]; f.Type == TypeJSON && !forbidden {
			add(n, "free_form", boolNode(true))
			break
		}
	}
	// A write is high or critical risk (D146, the write contract).
	risk := str("medium")
	risk.LineComment = "review"
	if op == AccessWrite {
		risk = str("high")
		risk.LineComment = "review: a write is high or critical"
	}
	add(n, "risk", risk)

	from, uses := targetSources(l, c, o, shared)
	target := mapping()
	target.Style = yaml.FlowStyle
	if len(from) > 0 {
		add(target, "required", boolNode(true))
		fs := &yaml.Node{Kind: yaml.SequenceNode, Style: yaml.FlowStyle}
		for _, s := range from {
			fs.Content = append(fs.Content, str(s))
		}
		add(target, "from", fs)
	} else {
		add(target, "required", boolNode(false))
		target.LineComment = "no target flag found: review; the gateway refuses a command whose target cannot be worked out"
	}
	add(n, "target", target)
	if len(uses) > 0 {
		us := &yaml.Node{Kind: yaml.SequenceNode, Style: yaml.FlowStyle}
		for _, u := range uses {
			us.Content = append(us.Content, str(u))
		}
		add(n, "use", us)
	}

	if !c.Described {
		k := str("flags")
		k.HeadComment = "The listing gave no flags or arguments for this command: describe it and add them."
		n.Content = append(n.Content, k, &yaml.Node{Kind: yaml.SequenceNode, Style: yaml.FlowStyle})
		return n
	}
	if len(c.Dropped) > 0 {
		n.Content[0].HeadComment = "The listing also gives flags a grammar cannot name, left out: " + strings.Join(c.Dropped, ", ")
	}
	if len(c.Args) > 0 {
		as := &yaml.Node{Kind: yaml.SequenceNode}
		for _, a := range c.Args {
			an := mapping()
			an.Style = yaml.FlowStyle
			add(an, "name", str(a.Name))
			add(an, "type", str("string"))
			add(an, "required", boolNode(a.Required))
			if a.Variadic {
				an.LineComment = "the CLI takes several; the grammar takes one"
			}
			as.Content = append(as.Content, an)
		}
		add(n, "arguments", as)
	}
	fs := &yaml.Node{Kind: yaml.SequenceNode}
	for _, f := range c.Flags {
		if _, ok := shared[f.Long]; ok {
			continue
		}
		fs.Content = append(fs.Content, flagNode(f, o, true))
	}
	if len(fs.Content) > 0 {
		add(n, "flags", fs)
	}
	return n
}

// operationOf is the operation a draft gives a command, and the note that
// says why: read only when the listing marks it as one, or, for a listing
// with no marker, when it was stated a read; else write.
func operationOf(l *Listing, c *Command, statedRead bool) (string, string) {
	op := AccessWrite
	var note string
	switch {
	case l.HasMarker && c.Access == AccessRead:
		op, note = "read", "the listing marks it as a read"
	case l.HasMarker && c.Access == AccessWrite:
		note = "the listing marks it as a write"
	case l.HasMarker:
		note = "the listing does not say whether it reads or writes, so it stays a write"
	case statedRead:
		op, note = "read", "stated a read when the draft was generated (--read); the listing has no marker"
	default:
		note = "the listing has no read or write marker and it was not stated a read, so it stays a write"
	}
	if c.ReadOnlyHint != nil {
		note += fmt.Sprintf("; the server's readOnlyHint says %t, a suggestion only", *c.ReadOnlyHint)
	}
	return op, note
}

// targetSources are a command's target sources, every flag that names a
// target, in the order of the shared flags, then the command's own; and
// the shared flags it uses.
func targetSources(l *Listing, c *Command, o Options, shared map[string]string) (from, uses []string) {
	for _, g := range l.Globals {
		uses = append(uses, shared[g.Long])
		if _, ok := o.Targets[g.Long]; ok {
			from = append(from, "flag:"+shared[g.Long])
		}
	}
	for _, f := range c.Flags {
		if _, ok := shared[f.Long]; ok {
			continue
		}
		if _, ok := o.Targets[f.Long]; ok {
			from = append(from, "flag:"+strings.TrimPrefix(f.Long, "--"))
		}
	}
	return from, uses
}

func flagNode(f *Flag, o Options, flow bool) *yaml.Node {
	n := mapping()
	if flow {
		n.Style = yaml.FlowStyle
	}
	add(n, "long", str(f.Long))
	if f.Short != "" {
		add(n, "short", str(f.Short))
	}
	if f.Property != "" {
		add(n, "property", str(f.Property))
	}
	add(n, "type", str(f.Type))
	if f.Type == TypeEnum {
		vs := &yaml.Node{Kind: yaml.SequenceNode, Style: yaml.FlowStyle}
		for _, v := range f.Values {
			vs.Content = append(vs.Content, str(v))
		}
		add(n, "values", vs)
	}
	if f.Min != nil {
		add(n, "min", intNode(*f.Min))
	}
	if f.Max != nil {
		add(n, "max", intNode(*f.Max))
	}
	reason, forbidden := o.Forbid[f.Long]
	if f.Type == TypeJSON && !forbidden {
		var sch yaml.Node
		if err := yaml.Unmarshal([]byte(f.Schema), &sch); err == nil && len(sch.Content) == 1 {
			js := sch.Content[0]
			setFlow(js)
			add(n, "json_schema", js)
		}
		add(n, "free_form", boolNode(true))
	}
	if f.Repeatable && f.Type != TypeBool && !forbidden {
		add(n, "repeatable", boolNode(true))
	}
	if kind, ok := o.Targets[f.Long]; ok && !forbidden {
		add(n, "target", str(kind))
	}
	if forbidden {
		add(n, "forbidden", str(reason))
	}
	var notes []string
	if f.Required {
		notes = append(notes, "required by the backend, which refuses a call without it")
	}
	if !forbidden && f.Type == TypeString && looksLikePath(f.Long) {
		notes = append(notes, "may name a local file or folder: review")
	}
	if f.Type == TypeJSON && !forbidden {
		notes = append(notes, "an object or list: one JSON value checked for its top-level type only, or forbid it")
	}
	if f.Untyped {
		notes = append(notes, "the schema gives no type the generator reads: review")
	}
	if f.Number {
		notes = append(notes, "the server says number; drafted as int, which refuses a fraction")
	}
	if f.Note != "" && !forbidden {
		notes = append(notes, f.Note)
	}
	n.LineComment = strings.Join(notes, "; ")
	return n
}

// looksLikePath reports whether a flag's name suggests it carries a path.
func looksLikePath(long string) bool {
	for _, w := range []string{"file", "dir", "path", "folder"} {
		if strings.Contains(long, w) {
			return true
		}
	}
	return false
}

func mapping() *yaml.Node { return &yaml.Node{Kind: yaml.MappingNode} }

func str(s string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s} }

func intNode(n int) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: fmt.Sprint(n)}
}

// setFlow writes a node and everything in it in flow style, on one line.
func setFlow(n *yaml.Node) {
	if n.Kind == yaml.MappingNode || n.Kind == yaml.SequenceNode {
		n.Style = yaml.FlowStyle
	}
	for _, c := range n.Content {
		setFlow(c)
	}
}

func boolNode(b bool) *yaml.Node {
	v := "false"
	if b {
		v = "true"
	}
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: v}
}

func add(m *yaml.Node, key string, v *yaml.Node) {
	m.Content = append(m.Content, str(key), v)
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}
