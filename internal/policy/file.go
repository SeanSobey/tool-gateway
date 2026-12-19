package policy

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/SeanSobey/tool-gateway/internal/pack"
)

// The policy.yaml file of (schema tg-policy/v0). // policy lives in the database; the core reads this file only to import it,
// once, into the local person's individual tenant (core/importpolicy.go).

// Schema is the accepted value of `schema` in policy.yaml.
const Schema = "tg-policy/v0"

var (
	kindRe = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)
	nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)
)

// File is policy.yaml.
type File struct {
	Schema string      `yaml:"schema"`
	Allow  []FileEntry `yaml:"allow"`
}

// FileEntry is one allow entry of policy.yaml.
type FileEntry struct {
	Name     string              `yaml:"name"`
	Pack     string              `yaml:"pack"`
	Commands []string            `yaml:"commands"`
	Targets  map[string][]string `yaml:"targets"`
}

// Parse validates the content of a policy file. file is used in messages.
// Loading is strict: an unknown field or a bad pattern fails the whole file.
func Parse(file string, data []byte) (*File, error) {
	f := &File{}
	if err := pack.DecodeStrict(file, data, f); err != nil {
		return nil, err
	}
	var problems []string
	add := func(field, format string, a ...any) {
		problems = append(problems, fmt.Sprintf("%s: %s: %s", file, field, fmt.Sprintf(format, a...)))
	}
	if f.Schema != Schema {
		add("schema", "must be %q, found %q", Schema, f.Schema)
	}
	names := map[string]bool{}
	for i, e := range f.Allow {
		field := fmt.Sprintf("allow[%d]", i)
		if e.Name != "" {
			if !nameRe.MatchString(e.Name) {
				add(field+".name", "%q must be letters, digits, dots, dashes and underscores", e.Name)
			} else if names[e.Name] {
				add(field+".name", "%q is used twice", e.Name)
			}
			names[e.Name] = true
		}
		if e.Pack == "" {
			add(field+".pack", "is required")
		}
		if len(e.Commands) == 0 {
			add(field+".commands", "at least one command pattern is required")
		}
		for j, c := range e.Commands {
			// The file never accepted a bare "*"; the database does.
			err := CheckCommandPattern(c)
			if err == nil && c == "*" {
				err = errors.New("must name at least one command word before \"*\"")
			}
			if err != nil {
				add(fmt.Sprintf("%s.commands[%d]", field, j), "%q %v", c, err)
			}
		}
		for kind, pats := range e.Targets {
			kf := field + ".targets." + kind
			if !kindRe.MatchString(kind) {
				add(kf, "%q is not a target kind name", kind)
			}
			if len(pats) == 0 {
				add(kf, "at least one target pattern is required")
			}
			for j, t := range pats {
				if err := CheckTargetPattern(kind, t); err != nil {
					add(fmt.Sprintf("%s[%d]", kf, j), "%q %v", t, err)
				}
			}
		}
	}
	if len(problems) > 0 {
		return nil, errors.New(strings.Join(problems, "\n"))
	}
	return f, nil
}

// CheckPacks reports entries that name a pack, or a target kind, that is not
// loaded. Such an entry is almost certainly a typing mistake.
func (f *File) CheckPacks(packs map[string]*pack.Pack) error {
	var problems []string
	for i, e := range f.Allow {
		pk, ok := packs[e.Pack]
		if !ok {
			problems = append(problems, fmt.Sprintf("allow[%d].pack: no pack %q is loaded", i, e.Pack))
			continue
		}
		for kind := range e.Targets {
			if !HasTargetKind(pk, kind) {
				problems = append(problems, fmt.Sprintf("allow[%d].targets: pack %q has no target kind %q", i, e.Pack, kind))
			} else if parent := pk.ParentKind(kind); parent != "" {
				// The file has no way to name the parent of a secondary
				// target (D56), and importing the rest without it would
				// widen what the file meant.
				problems = append(problems, fmt.Sprintf("allow[%d].targets: %q of pack %q is inside a %s, which this file cannot say; write it with tg admin whitelist add --parent", i, kind, e.Pack, parent))
			}
		}
	}
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "\n"))
	}
	return nil
}

// HasTargetKind reports whether a pack declares a target kind.
func HasTargetKind(pk *pack.Pack, kind string) bool {
	for _, t := range pk.Targets {
		if t.Kind == kind {
			return true
		}
	}
	return false
}

// KindFormats lists, once each, the formats of the flags and arguments that
// name a target of the given kind in any grammar of the pack, and the
// format the pack declares for the kind (TargetKind.Format, D153), so a
// kind no command names yet still has one.
func KindFormats(pk *pack.Pack, kind string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(s *pack.Spec) {
		if s.Target == kind && s.Format != "" && !seen[s.Format] {
			seen[s.Format] = true
			out = append(out, s.Format)
		}
	}
	if t := pk.TargetKind(kind); t != nil && t.Format != "" {
		add(&pack.Spec{Target: kind, Format: t.Format})
	}
	for _, ref := range pk.Grammars {
		if ref.Grammar == nil {
			continue
		}
		for _, f := range ref.Grammar.SharedFlags {
			if f != nil {
				add(&f.Spec)
			}
		}
		for _, cmd := range ref.Grammar.Commands {
			for _, f := range cmd.AllFlags {
				add(&f.Spec)
			}
			for _, a := range cmd.Arguments {
				add(&a.Spec)
			}
		}
	}
	sort.Strings(out)
	return out
}

// HasEnvironments reports whether any of a pack's target kinds belongs to
// environments. A pack without any (glab) takes no environment.
func HasEnvironments(pk *pack.Pack) bool {
	for _, t := range pk.Targets {
		if t.HasEnvironments {
			return true
		}
	}
	return false
}
