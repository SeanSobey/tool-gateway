package discover

import (
	"fmt"
	"io"
	"sort"
	"strings"
)

// Change is what changed in one command between two listings.
type Change struct {
	Path string `json:"path"`
	// Access is "old -> new" when the read or write marker changed.
	Access       string   `json:"access,omitempty"`
	FlagsAdded   []string `json:"flags_added,omitempty"`
	FlagsRemoved []string `json:"flags_removed,omitempty"`
	// FlagsChanged says, per flag, what changed: its type, enum values,
	// short name, or whether it repeats or is required.
	FlagsChanged []string `json:"flags_changed,omitempty"`
	ArgsChanged  string   `json:"args_changed,omitempty"`
	// MCP tool lists: the tool's description changed (its text can
	// carry instructions aimed at an agent; threat B3), or its
	// readOnlyHint did.
	DescriptionChanged bool   `json:"description_changed,omitempty"`
	Hint               string `json:"hint,omitempty"`
	// Undescribed is true when one of the two listings gives no flags for
	// the command (a twg help map without a describe file), so its flags
	// could not be compared.
	Undescribed bool `json:"undescribed,omitempty"`
}

// DiffResult is the discovery diff of two listings.
type DiffResult struct {
	Added   []string `json:"added"`
	Removed []string `json:"removed"`
	Changed []Change `json:"changed"`
	// GlobalsChanged lists changes to the flags every command takes.
	GlobalsChanged *Change `json:"globals_changed,omitempty"`
}

// Diff compares two listings of the same CLI: commands added, removed, and
// changed (access marker, flags added, removed or retyped, arguments).
func Diff(old, cur *Listing) *DiffResult {
	r := &DiffResult{Added: []string{}, Removed: []string{}, Changed: []Change{}}
	for _, p := range cur.Paths() {
		if old.Commands[p] == nil {
			r.Added = append(r.Added, p)
		}
	}
	for _, p := range old.Paths() {
		oc, nc := old.Commands[p], cur.Commands[p]
		if nc == nil {
			r.Removed = append(r.Removed, p)
			continue
		}
		ch := Change{Path: p}
		if oc.Access != nc.Access {
			ch.Access = accessName(oc.Access) + " -> " + accessName(nc.Access)
		}
		if oc.Described && nc.Described {
			ch.FlagsAdded, ch.FlagsRemoved, ch.FlagsChanged = diffFlags(oc.Flags, nc.Flags)
			if a, b := argsText(oc.Args), argsText(nc.Args); a != b {
				ch.ArgsChanged = a + " -> " + b
			}
		} else if oc.Described != nc.Described {
			ch.Undescribed = true
		}
		if old.Format == FormatMCP {
			ch.DescriptionChanged = oc.Description != nc.Description
			if a, b := hintText(oc.ReadOnlyHint), hintText(nc.ReadOnlyHint); a != b {
				ch.Hint = "readOnlyHint " + a + " -> " + b
			}
		}
		if ch.Access != "" || len(ch.FlagsAdded)+len(ch.FlagsRemoved)+len(ch.FlagsChanged) > 0 || ch.ArgsChanged != "" || ch.Undescribed ||
			ch.DescriptionChanged || ch.Hint != "" {
			r.Changed = append(r.Changed, ch)
		}
	}
	if a, rm, c := diffFlags(old.Globals, cur.Globals); len(a)+len(rm)+len(c) > 0 {
		r.GlobalsChanged = &Change{Path: "(global flags)", FlagsAdded: a, FlagsRemoved: rm, FlagsChanged: c}
	}
	return r
}

// hintText shows a readOnlyHint, or its absence.
func hintText(h *bool) string {
	if h == nil {
		return "(none)"
	}
	return fmt.Sprint(*h)
}

func accessName(a string) string {
	if a == AccessNone {
		return "unmarked"
	}
	return a
}

func diffFlags(old, cur []*Flag) (added, removed, changed []string) {
	om, nm := map[string]*Flag{}, map[string]*Flag{}
	for _, f := range old {
		om[f.Long] = f
	}
	for _, f := range cur {
		nm[f.Long] = f
	}
	for _, f := range cur {
		if om[f.Long] == nil {
			added = append(added, f.Long)
		}
	}
	for _, f := range old {
		n := nm[f.Long]
		if n == nil {
			removed = append(removed, f.Long)
			continue
		}
		var what []string
		if f.Type != n.Type {
			what = append(what, "type "+f.Type+" -> "+n.Type)
		} else if strings.Join(f.Values, "|") != strings.Join(n.Values, "|") {
			what = append(what, "values "+strings.Join(f.Values, "|")+" -> "+strings.Join(n.Values, "|"))
		}
		if f.Short != n.Short {
			what = append(what, fmt.Sprintf("short %q -> %q", f.Short, n.Short))
		}
		if f.Repeatable != n.Repeatable {
			what = append(what, fmt.Sprintf("repeatable %t -> %t", f.Repeatable, n.Repeatable))
		}
		if f.Required != n.Required {
			what = append(what, fmt.Sprintf("required %t -> %t", f.Required, n.Required))
		}
		if f.Property != n.Property {
			what = append(what, fmt.Sprintf("property %q -> %q", f.Property, n.Property))
		}
		if intText(f.Min) != intText(n.Min) || intText(f.Max) != intText(n.Max) {
			what = append(what, fmt.Sprintf("bounds %s..%s -> %s..%s", intText(f.Min), intText(f.Max), intText(n.Min), intText(n.Max)))
		}
		if f.Description != n.Description {
			what = append(what, "description changed")
		}
		if f.Number != n.Number {
			what = append(what, fmt.Sprintf("number %t -> %t", f.Number, n.Number))
		}
		if f.Schema != n.Schema {
			what = append(what, "schema "+f.Schema+" -> "+n.Schema)
		}
		if len(what) > 0 {
			changed = append(changed, f.Long+": "+strings.Join(what, ", "))
		}
	}
	sort.Strings(added)
	sort.Strings(removed)
	sort.Strings(changed)
	return added, removed, changed
}

func intText(n *int) string {
	if n == nil {
		return ""
	}
	return fmt.Sprint(*n)
}

func argsText(args []*Arg) string {
	if len(args) == 0 {
		return "(none)"
	}
	var parts []string
	for _, a := range args {
		s := a.Name
		if a.Variadic {
			s += "..."
		}
		if a.Required {
			s = "<" + s + ">"
		} else {
			s = "[" + s + "]"
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, " ")
}

// Write prints the diff for a person: one line per command added or
// removed, and an indented line per change.
func (r *DiffResult) Write(w io.Writer) {
	for _, p := range r.Added {
		fmt.Fprintf(w, "+ %s\n", p)
	}
	for _, p := range r.Removed {
		fmt.Fprintf(w, "- %s\n", p)
	}
	changes := r.Changed
	if r.GlobalsChanged != nil {
		changes = append([]Change{*r.GlobalsChanged}, changes...)
	}
	for _, c := range changes {
		fmt.Fprintf(w, "~ %s\n", c.Path)
		if c.Access != "" {
			fmt.Fprintf(w, "    access: %s\n", c.Access)
		}
		for _, f := range c.FlagsAdded {
			fmt.Fprintf(w, "    flag added: %s\n", f)
		}
		for _, f := range c.FlagsRemoved {
			fmt.Fprintf(w, "    flag removed: %s\n", f)
		}
		for _, f := range c.FlagsChanged {
			fmt.Fprintf(w, "    flag changed: %s\n", f)
		}
		if c.ArgsChanged != "" {
			fmt.Fprintf(w, "    arguments: %s\n", c.ArgsChanged)
		}
		if c.DescriptionChanged {
			fmt.Fprintf(w, "    description changed: read it before the tool is reviewed again\n")
		}
		if c.Hint != "" {
			fmt.Fprintf(w, "    %s (a suggestion, never proof)\n", c.Hint)
		}
		if c.Undescribed {
			fmt.Fprintf(w, "    flags not compared: one listing does not describe the command\n")
		}
	}
	fmt.Fprintf(w, "%d added, %d removed, %d changed\n", len(r.Added), len(r.Removed), len(changes))
}
