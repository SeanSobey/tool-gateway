package policy

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// The team policy bundle (decisions D77 and D79): one
// tenant's policy, profiles and enabled commands as a YAML file a team keeps
// in git, which each member imports into their own core. The core's export,
// plan and import are in internal/admin (bundle.go).
//
// A bundle holds rules (subjects tenant and profile, a profile by name, an
// environment by id with its label beside it), whitelist entries, profiles
// (name, description, status), the enabled commands (pack and path), the
// connections a member needs (name, pack, environment and a note; never a
// host), and the team's environments (D83: id, label, production flag,
// description; every one the file names, and an export lists every active
// one), which an import creates where they are missing. It never
// holds any other id, a credential or reference, a secret, a host, a person,
// a target, runtime state or the platform's policy: the schema has no field
// for any of them, and an unknown field is an error.
//
// An environment is named by its id, which never changes and is never
// reused, with its label beside it for the reader: Parse refuses an id the
// file's environments do not list, and a label other than that entry's, so
// a file cannot show production under another environment's label.
//
// Parse is strict: the decoding of packs (unknown fields, duplicate keys, an
// empty file and a second document are errors), plus caps on the size, the
// nesting depth and every list, no YAML aliases, anchors, merge keys or
// explicit tags, and no control or bidirectional-formatting character in any
// key or value (so every value is one line, and no text reads differently
// from what it holds). Marshal writes a bundle in a stable form, so the same
// policy gives the same text and the same hash.

// BundleSchema is the accepted value of `schema` in a team policy bundle.
const BundleSchema = "tg-team-policy/v1"

// Caps of a bundle.
const (
	// MaxBundleBytes caps the text. The admin API's body cap for the
	// import routes is the same, so the JSON around the text makes the
	// practical limit a little lower.
	MaxBundleBytes = 256 << 10
	// MaxBundleDepth caps the nesting of mappings and sequences.
	MaxBundleDepth   = 16
	MaxBundleRules   = 1000
	MaxBundleEntries = 1000
	// MaxBundleCommands caps the enabled commands listed.
	MaxBundleCommands    = 5000
	MaxBundleProfiles    = 200
	MaxBundleConnections = 200
	MaxBundlePacks       = 64
	// MaxBundleEnvironments caps the environments listed (D83).
	MaxBundleEnvironments = 100
	// MaxBundleText caps a note, in characters, and a profile description,
	// in bytes as the profile route caps it, so an import is never looser
	// than a hand edit.
	MaxBundleText = 500
	// MaxBundleVersion caps the lead's version counter.
	MaxBundleVersion = 1_000_000_000
	// maxBundleProblems caps how many problems one error lists.
	maxBundleProblems = 25
)

// Bundle is a team policy bundle (tg-team-policy/v1).
type Bundle struct {
	Schema string `yaml:"schema" json:"schema"`
	// Name names the team's policy: lower-case letters, digits, dots,
	// dashes and underscores, at most 64.
	Name string `yaml:"name" json:"name"`
	// Version is the lead's counter: the version number of the exported
	// policy. It is shown, not compared.
	Version int    `yaml:"version" json:"version"`
	Note    string `yaml:"note,omitempty" json:"note,omitempty"`
	// Packs are the packs the bundle names, with the exporting core's
	// content hash of each. Informational: a plan reports a difference.
	Packs map[string]string `yaml:"packs,omitempty" json:"packs,omitempty"`
	// Environments are the team's environments (D83): every one the
	// file's rules, entries and wanted connections name, and others; an
	// export writes every active environment of the exporting core.
	Environments      []BundleEnvironment `yaml:"environments,omitempty" json:"environments,omitempty"`
	Profiles          []BundleProfile     `yaml:"profiles,omitempty" json:"profiles,omitempty"`
	Rules             []BundleRule        `yaml:"rules,omitempty" json:"rules,omitempty"`
	Whitelist         []BundleEntry       `yaml:"whitelist,omitempty" json:"whitelist,omitempty"`
	Commands          BundleCommands      `yaml:"commands,omitempty" json:"commands"`
	ConnectionsWanted []BundleConnection  `yaml:"connections_wanted,omitempty" json:"connections_wanted,omitempty"`
}

// BundleSubject is the subject of a rule or an entry: kind tenant (the
// importing tenant; no name) or profile (by name).
type BundleSubject struct {
	Kind string `yaml:"kind" json:"kind"`
	Name string `yaml:"name,omitempty" json:"name,omitempty"`
}

// BundleEnvironment is an environment a bundle names: its id (either id
// form), label, production flag and description, as the exporting core has
// them. An import creates it with the same id where it is missing.
type BundleEnvironment struct {
	ID          string `yaml:"id" json:"id"`
	Label       string `yaml:"label" json:"label"`
	Production  bool   `yaml:"production" json:"production"`
	Description string `yaml:"description,omitempty" json:"description,omitempty"`
}

// BundleEnvRef names an environment where a rule, an entry or a wanted
// connection holds one: the id, and the label beside it, which must be the
// label the file's environments give that id.
type BundleEnvRef struct {
	ID    string `yaml:"id" json:"id"`
	Label string `yaml:"label" json:"label"`
}

// BundleProfile is a profile of the tenant.
type BundleProfile struct {
	Name        string `yaml:"name" json:"name"`
	Description string `yaml:"description,omitempty" json:"description,omitempty"`
	// Status is active or disabled; empty means active.
	Status string `yaml:"status,omitempty" json:"status,omitempty"`
}

// BundleRule is a rule. Constraints and Limits are the rule's
// argument_constraints and limits, in the form the admin API takes.
type BundleRule struct {
	Effect       string         `yaml:"effect" json:"effect"`
	Subject      BundleSubject  `yaml:"subject" json:"subject"`
	Pack         string         `yaml:"pack" json:"pack"`
	Command      string         `yaml:"command" json:"command"`
	Environment  *BundleEnvRef  `yaml:"environment,omitempty" json:"environment,omitempty"`
	VersionRange string         `yaml:"version_range,omitempty" json:"version_range,omitempty"`
	Constraints  map[string]any `yaml:"constraints,omitempty" json:"constraints,omitempty"`
	Limits       map[string]any `yaml:"limits,omitempty" json:"limits,omitempty"`
}

// BundleEntry is a whitelist entry.
type BundleEntry struct {
	Subject      BundleSubject `yaml:"subject" json:"subject"`
	Pack         string        `yaml:"pack" json:"pack"`
	TargetKind   string        `yaml:"target_kind" json:"target_kind"`
	Pattern      string        `yaml:"pattern" json:"pattern"`
	Environment  *BundleEnvRef `yaml:"environment,omitempty" json:"environment,omitempty"`
	ParentTarget string        `yaml:"parent_target,omitempty" json:"parent_target,omitempty"`
	// Access is the entry's access (D146): left out for a read entry, so a
	// bundle without write entries keeps its text and hash. A bundle never
	// carries a write entry for now: ParseBundle refuses "write" (threat
	// model C16, C29) and an export leaves write entries out. Only an
	// import plan's write_kept shows "write": the current version's write
	// entries, which an import carries into the new version unchanged.
	Access string `yaml:"access,omitempty" json:"access,omitempty"`
}

// BundleCommands lists the commands the bundle enables.
type BundleCommands struct {
	Enabled []BundleCommand `yaml:"enabled,omitempty" json:"enabled"`
}

// BundleCommand is one command of a pack, by its path.
type BundleCommand struct {
	Pack string `yaml:"pack" json:"pack"`
	Path string `yaml:"path" json:"path"`
}

// BundleConnection is a connection the team uses, for the member to set up
// themselves: never a host, a reference or a secret.
type BundleConnection struct {
	Name        string        `yaml:"name" json:"name"`
	Pack        string        `yaml:"pack" json:"pack"`
	Environment *BundleEnvRef `yaml:"environment,omitempty" json:"environment,omitempty"`
	Note        string        `yaml:"note,omitempty" json:"note,omitempty"`
}

var (
	// BundleNameRe is a bundle's and a profile's name.
	BundleNameRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	bundlePackRe   = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)
	bundleKindRe   = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	bundlePathRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*( [a-z0-9][a-z0-9-]*)*$`)
	bundleConnRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	bundlePackHash = regexp.MustCompile(`^[A-Za-z0-9:._+-]{1,128}$`)
)

// Bundle limits on single values, in bytes.
const (
	maxBundlePattern = 256
	maxBundlePath    = 200
	maxBundleJSON    = 16 << 10 // one rule's constraints or limits, as JSON
)

// BundleHash is the hash of a bundle's text: "sha256:" and 64 lower-case hex
// digits of the SHA-256 of the text with every "\r\n" written as "\n". A
// bundle's line ends only with "\n" or "\r\n" (checkRawText refuses a lone
// "\r"), so a copy that git checked out with CRLF line endings has the same
// hash as the file the lead exported, and any other change gives another.
// Export prints it, a plan returns it, and an import must carry the hash of
// the text it sends.
func BundleHash(text []byte) string {
	sum := sha256.Sum256(bytes.ReplaceAll(text, []byte("\r\n"), []byte("\n")))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// BadText says why s cannot be bundle text, or "" when it can: a control
// character (line breaks and tabs included), a Unicode line or paragraph
// separator, a bidirectional-formatting character, or any other invisible
// format character (Unicode category Cf, D151: zero-width spaces and
// joiners, the word joiner, a byte order mark, a soft hyphen, tag
// characters), any of which would make the text read differently from what
// it holds. The message names the code point, never the text.
func BadText(s string) string {
	if !utf8.ValidString(s) {
		return "is not valid UTF-8"
	}
	for _, r := range s {
		switch {
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f):
			return fmt.Sprintf("holds the control character U+%04X; every value is one line of text", r)
		case r == 0x2028 || r == 0x2029:
			return fmt.Sprintf("holds the line separator U+%04X; every value is one line of text", r)
		case grammar.IsBidiControl(r):
			return fmt.Sprintf("holds the bidirectional formatting character U+%04X", r)
		case grammar.IsFormatChar(r):
			return fmt.Sprintf("holds the invisible format character U+%04X (Unicode category Cf)", r)
		}
	}
	return ""
}

// ParseBundle decodes and checks a bundle's text: everything that needs
// neither the database nor the packs. The core checks the rest (packs,
// commands, constraints against the grammar, environments, profiles that
// exist) when it plans an import.
func ParseBundle(data []byte) (*Bundle, error) { return parseBundle(data, nil) }

// ParseLocalBundle parses a member's personal file (D83), which is a bundle
// whose rules and whitelist entries may also name the team bundle's
// profiles without listing them. A profile it lists is a profile of its
// own; the core refuses one that has a team profile's name.
func ParseLocalBundle(data []byte, team *Bundle) (*Bundle, error) {
	known := map[string]bool{}
	if team != nil {
		for _, p := range team.Profiles {
			known[p.Name] = true
		}
	}
	return parseBundle(data, known)
}

// parseBundle is ParseBundle; teamProfiles are more profile names a
// subject may name (a personal file's team's).
func parseBundle(data []byte, teamProfiles map[string]bool) (*Bundle, error) {
	const file = "bundle"
	if len(data) > MaxBundleBytes {
		return nil, fmt.Errorf("%s: is %d bytes; a bundle is at most %d", file, len(data), MaxBundleBytes)
	}
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("%s: is not valid UTF-8", file)
	}
	if err := checkRawText(data); err != nil {
		return nil, fmt.Errorf("%s: %v", file, err)
	}
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, fmt.Errorf("%s: %v", file, err)
	}
	if err := checkBundleNodes(&root, "", 0); err != nil {
		return nil, fmt.Errorf("%s: %v", file, err)
	}
	b := &Bundle{}
	if err := pack.DecodeStrict(file, data, b); err != nil {
		return nil, err
	}
	if err := b.check(teamProfiles); err != nil {
		return nil, err
	}
	return b, nil
}

// ByteOrderMark is U+FEFF. A file's text may start with one (an editor's
// encoding mark); anywhere else BadText refuses it as a format character
// (D151).
const ByteOrderMark = 0xFEFF

// checkRawText checks the whole text, comments included, before it is
// parsed. A byte order mark at offset 0, and only there, is accepted. A line ends only with "\n" or "\r\n": YAML also breaks a line at a
// lone "\r", NEL (U+0085) and the line and paragraph separators (U+2028,
// U+2029), so a comment holding one of them would show as one comment line
// in an editor or a merge request and still hide YAML the parser reads.
// Every other control character (tabs included) and every
// bidirectional-formatting character is refused anywhere, for the same
// reason: the text a reviewer sees must be the text that is read.
func checkRawText(data []byte) error {
	line := 1
	text := string(data)
	for i, r := range text {
		switch {
		case i == 0 && r == ByteOrderMark:
			// One byte order mark at the very start is an encoding mark, not
			// text (D151): accepted there only. The hash stays over the raw
			// bytes, so the file keeps the hash it had before D151.
			continue
		case r == '\n':
			line++
			continue
		case r == '\r':
			if i+1 < len(text) && text[i+1] == '\n' {
				continue
			}
			return fmt.Errorf("line %d: holds a carriage return that does not end a line; a line ends with \\n or \\r\\n", line)
		}
		if why := BadText(string(r)); why != "" {
			return fmt.Errorf("line %d: %s (comments included)", line, why)
		}
	}
	return nil
}

// checkBundleNodes walks the YAML tree before it is decoded: no alias,
// anchor, merge key or explicit tag, no deeper than MaxBundleDepth, and no
// scalar (key or value) that BadText refuses.
func checkBundleNodes(n *yaml.Node, path string, depth int) error {
	if n.Kind == yaml.AliasNode || n.Anchor != "" {
		return fmt.Errorf("%s: YAML anchors and aliases are not accepted", where(path))
	}
	if n.Style&yaml.TaggedStyle != 0 {
		return fmt.Errorf("%s: explicit YAML tags are not accepted", where(path))
	}
	switch n.Kind {
	case yaml.MappingNode, yaml.SequenceNode:
		depth++
		if depth > MaxBundleDepth {
			return fmt.Errorf("%s: nested deeper than %d levels", where(path), MaxBundleDepth)
		}
	case yaml.ScalarNode:
		if why := BadText(n.Value); why != "" {
			return fmt.Errorf("%s: %s", where(path), why)
		}
	}
	switch n.Kind {
	case yaml.DocumentNode:
		for _, c := range n.Content {
			if err := checkBundleNodes(c, path, depth); err != nil {
				return err
			}
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			if k.Tag == "!!merge" || k.Value == "<<" {
				return fmt.Errorf("%s: YAML merge keys are not accepted", where(path))
			}
			p := k.Value
			if path != "" {
				p = path + "." + k.Value
			}
			if err := checkBundleNodes(k, path, depth); err != nil {
				return err
			}
			if err := checkBundleNodes(v, p, depth); err != nil {
				return err
			}
		}
	case yaml.SequenceNode:
		for i, c := range n.Content {
			if err := checkBundleNodes(c, fmt.Sprintf("%s[%d]", path, i), depth); err != nil {
				return err
			}
		}
	}
	return nil
}

func where(path string) string {
	if path == "" {
		return "the document"
	}
	return path
}

// check validates the decoded bundle. teamProfiles are profile names a
// subject may name besides the bundle's own (a personal file's team's).
func (b *Bundle) check(teamProfiles map[string]bool) error {
	var problems []string
	add := func(field, format string, a ...any) {
		problems = append(problems, fmt.Sprintf("bundle: %s: %s", field, fmt.Sprintf(format, a...)))
	}
	if b.Schema != BundleSchema {
		add("schema", "must be %q, found %q", BundleSchema, b.Schema)
	}
	if !BundleNameRe.MatchString(b.Name) {
		add("name", "%q must be 1 to 64 lower-case letters, digits, dots, dashes and underscores, starting with a letter or digit", b.Name)
	}
	if b.Version < 1 || b.Version > MaxBundleVersion {
		add("version", "must be a whole number from 1 to %d", MaxBundleVersion)
	}
	checkText := func(field, s string) {
		if utf8.RuneCountInString(s) > MaxBundleText {
			add(field, "is longer than %d characters", MaxBundleText)
		}
	}
	checkText("note", b.Note)
	if len(b.Packs) > MaxBundlePacks {
		add("packs", "lists %d packs; at most %d", len(b.Packs), MaxBundlePacks)
	}
	for _, id := range sortedKeys(b.Packs) {
		if !bundlePackRe.MatchString(id) {
			add("packs", "%q is not a pack id", id)
		}
		if !bundlePackHash.MatchString(b.Packs[id]) {
			add("packs."+id, "%q is not a pack version or hash", b.Packs[id])
		}
	}

	profiles := map[string]bool{}
	if len(b.Profiles) > MaxBundleProfiles {
		add("profiles", "lists %d profiles; at most %d", len(b.Profiles), MaxBundleProfiles)
	}
	for i, p := range b.Profiles {
		field := fmt.Sprintf("profiles[%d]", i)
		switch {
		case !BundleNameRe.MatchString(p.Name):
			add(field+".name", "%q must be 1 to 64 lower-case letters, digits, dots, dashes and underscores", p.Name)
		case profiles[p.Name]:
			add(field+".name", "%q is listed twice", p.Name)
		}
		profiles[p.Name] = true
		if len(p.Description) > MaxBundleText {
			add(field+".description", "is longer than %d bytes", MaxBundleText)
		}
		switch p.Status {
		case "", storage.StatusActive, storage.StatusDisabled:
		default:
			add(field+".status", "must be active or disabled, found %q", p.Status)
		}
	}

	subject := func(field string, s BundleSubject) {
		switch s.Kind {
		case storage.SubjectTenant:
			if s.Name != "" {
				add(field+".name", "a tenant subject is the importing tenant and takes no name")
			}
		case storage.SubjectProfile:
			if !profiles[s.Name] && !teamProfiles[s.Name] {
				add(field+".name", "%q is not one of the bundle's profiles", s.Name)
			}
		case storage.SubjectPerson:
			add(field+".kind", "a rule for one person does not travel in a bundle")
		default:
			add(field+".kind", "must be tenant or profile, found %q", s.Kind)
		}
	}
	// The environments: ids of either form, each once; labels and
	// descriptions as the environment routes take them, already trimmed,
	// labels unique case aside (as among a core's active environments).
	envLabel := map[string]string{}
	seenEnv := map[string]bool{}
	if len(b.Environments) > MaxBundleEnvironments {
		add("environments", "lists %d environments; at most %d", len(b.Environments), MaxBundleEnvironments)
	}
	for i, e := range b.Environments {
		field := fmt.Sprintf("environments[%d]", i)
		switch {
		case IsOldEnvironmentID(e.ID):
			add(field+".id", "%q is an environment id from before short ids (D85), which cores no longer use: re-export from an upgraded core", e.ID)
		case !IsEnvironmentID(e.ID):
			add(field+".id", "%q is not an environment id (10 lower-case letters and digits)", e.ID)
		case seenEnv[e.ID]:
			add(field+".id", "%q is listed twice", e.ID)
		}
		seenEnv[e.ID] = true
		label, err := CheckEnvironmentLabel(e.Label)
		switch {
		case err != nil:
			add(field+".label", "%v", err)
		case label != e.Label:
			add(field+".label", "%q has spaces at its ends", e.Label)
		}
		for j, o := range b.Environments {
			if j < i && o.ID != e.ID && SameEnvironmentLabel(o.Label, e.Label) {
				add(field+".label", "%q is also the label of environments[%d]; labels are unique, case aside", e.Label, j)
			}
			if strings.EqualFold(o.ID, e.Label) {
				add(field+".label", "%q is the id of environments[%d]; a label may not be an environment's id", e.Label, j)
			}
		}
		if desc, err := CheckEnvironmentDescription(e.Description); err != nil {
			add(field+".description", "%v", err)
		} else if desc != e.Description {
			add(field+".description", "has spaces at its ends")
		}
		if _, ok := envLabel[e.ID]; !ok {
			envLabel[e.ID] = e.Label
		}
	}
	environment := func(field string, env *BundleEnvRef) {
		if env == nil {
			return
		}
		label, ok := envLabel[env.ID]
		switch {
		case !ok:
			add(field+".id", "%q is not one of the bundle's environments", env.ID)
		case env.Label != label:
			add(field+".label", "%q is not the label the bundle's environments give %s (%q)", env.Label, env.ID, label)
		}
	}
	packID := func(field, id string) {
		if !bundlePackRe.MatchString(id) {
			add(field, "%q is not a pack id", id)
		}
	}

	if len(b.Rules) > MaxBundleRules {
		add("rules", "lists %d rules; at most %d", len(b.Rules), MaxBundleRules)
	}
	for i, r := range b.Rules {
		field := fmt.Sprintf("rules[%d]", i)
		switch r.Effect {
		case storage.EffectAllow, storage.EffectDeny:
		case storage.EffectApproval:
			add(field+".effect", "a team bundle never carries an approval rule (D153); a platform or tenant administrator writes one with tg admin policy rule add --effect approval")
		default:
			add(field+".effect", "must be allow or deny, found %q", r.Effect)
		}
		subject(field+".subject", r.Subject)
		packID(field+".pack", r.Pack)
		if err := CheckCommandPattern(r.Command); err != nil {
			add(field+".command", "%q %v", r.Command, err)
		}
		environment(field+".environment", r.Environment)
		if r.VersionRange != "" {
			if err := pack.CheckVersionRange(r.VersionRange); err != nil || strings.TrimSpace(r.VersionRange) != r.VersionRange {
				add(field+".version_range", "must be comparators such as \">=1.115.0 <2.0.0\"")
			}
		}
		constraints, err := BundleObjectJSON(r.Constraints)
		if err != nil {
			add(field+".constraints", "%v", err)
		}
		limits, err := BundleObjectJSON(r.Limits)
		if err != nil {
			add(field+".limits", "%v", err)
		} else if _, err := ValidateLimits(limits); err != nil {
			add(field+".limits", "%v", err)
		}
		if r.Effect == storage.EffectDeny && (len(constraints) > 0 || len(limits) > 0) {
			add(field, "argument constraints and limits narrow what an allow rule allows; a deny rule takes neither")
		}
	}

	if len(b.Whitelist) > MaxBundleEntries {
		add("whitelist", "lists %d entries; at most %d", len(b.Whitelist), MaxBundleEntries)
	}
	for i, e := range b.Whitelist {
		field := fmt.Sprintf("whitelist[%d]", i)
		subject(field+".subject", e.Subject)
		packID(field+".pack", e.Pack)
		if !bundleKindRe.MatchString(e.TargetKind) {
			add(field+".target_kind", "%q is not a target kind", e.TargetKind)
		}
		if e.Pattern == "" || len(e.Pattern) > maxBundlePattern {
			add(field+".pattern", "is required, at most %d characters", maxBundlePattern)
		}
		if len(e.ParentTarget) > maxBundlePattern {
			add(field+".parent_target", "is longer than %d characters", maxBundlePattern)
		}
		environment(field+".environment", e.Environment)
		switch e.Access {
		case "", storage.AccessRead:
		case storage.AccessWrite:
			add(field+".access", "write entries do not travel in a bundle: a platform or tenant administrator adds each one on the core with tg admin whitelist add --access write")
		default:
			add(field+".access", "must be read (or left out), found %q", e.Access)
		}
	}

	if len(b.Commands.Enabled) > MaxBundleCommands {
		add("commands.enabled", "lists %d commands; at most %d", len(b.Commands.Enabled), MaxBundleCommands)
	}
	commands := map[BundleCommand]bool{}
	for i, c := range b.Commands.Enabled {
		field := fmt.Sprintf("commands.enabled[%d]", i)
		packID(field+".pack", c.Pack)
		if len(c.Path) > maxBundlePath || !bundlePathRe.MatchString(c.Path) {
			add(field+".path", "%q is not a command path (command words separated by single spaces)", c.Path)
		}
		if commands[c] {
			add(field, "%s %s is listed twice", c.Pack, c.Path)
		}
		commands[c] = true
	}

	if len(b.ConnectionsWanted) > MaxBundleConnections {
		add("connections_wanted", "lists %d connections; at most %d", len(b.ConnectionsWanted), MaxBundleConnections)
	}
	conns := map[string]bool{}
	for i, c := range b.ConnectionsWanted {
		field := fmt.Sprintf("connections_wanted[%d]", i)
		switch {
		case !bundleConnRe.MatchString(c.Name):
			add(field+".name", "%q must be 1 to 64 letters, digits, dots, dashes and underscores", c.Name)
		case conns[c.Name]:
			add(field+".name", "%q is listed twice", c.Name)
		}
		conns[c.Name] = true
		packID(field+".pack", c.Pack)
		environment(field+".environment", c.Environment)
		checkText(field+".note", c.Note)
	}

	if len(problems) > 0 {
		if len(problems) > maxBundleProblems {
			n := len(problems) - maxBundleProblems
			problems = append(problems[:maxBundleProblems], fmt.Sprintf("bundle: and %d more problems", n))
		}
		return errors.New(strings.Join(problems, "\n"))
	}
	return nil
}

// MarshalBundle writes a bundle as YAML in a stable form: fields in a
// fixed order, lists in the order given, map keys sorted. Marshalling what
// ParseBundle read from MarshalBundle's text gives that text again.
func MarshalBundle(b *Bundle) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(b); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// BundleObjectJSON turns a rule's constraints or limits, as decoded from a
// bundle, into the JSON the admin API takes; nil for none. A mapping key
// that is not a string, or a value JSON cannot hold, is an error.
func BundleObjectJSON(m map[string]any) (json.RawMessage, error) {
	if len(m) == 0 {
		return nil, nil
	}
	data, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("must be a mapping of names to values: %v", err)
	}
	if len(data) > maxBundleJSON {
		return nil, fmt.Errorf("is longer than %d bytes as JSON", maxBundleJSON)
	}
	return data, nil
}

// BundleObject turns a stored rule's constraints or limits (normalised
// JSON) into the form a bundle holds; nil for none. Whole numbers become
// integers, so the YAML writes them as written.
func BundleObject(raw json.RawMessage) (map[string]any, error) {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 || string(t) == "{}" || string(t) == "null" {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(t))
	dec.UseNumber()
	var v map[string]any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	out, _ := numbersOf(v).(map[string]any)
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func numbersOf(v any) any {
	switch x := v.(type) {
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return i
		}
		if f, err := x.Float64(); err == nil {
			return f
		}
		return x.String()
	case map[string]any:
		for k, val := range x {
			x[k] = numbersOf(val)
		}
		return x
	case []any:
		for i := range x {
			x[i] = numbersOf(x[i])
		}
		return x
	}
	return v
}

// SortBundleCommands sorts commands by pack, then path.
func SortBundleCommands(cs []BundleCommand) {
	sort.Slice(cs, func(i, j int) bool {
		if cs[i].Pack != cs[j].Pack {
			return cs[i].Pack < cs[j].Pack
		}
		return cs[i].Path < cs[j].Path
	})
}

// CoveredPaths lists, once each and sorted, the command paths of every
// grammar of the pack that a command pattern covers.
func CoveredPaths(pk *pack.Pack, pattern string) []string {
	seen := map[string]bool{}
	var out []string
	for _, c := range covered(pk, pattern) {
		if !seen[c.Path] {
			seen[c.Path] = true
			out = append(out, c.Path)
		}
	}
	sort.Strings(out)
	return out
}

// CoveredOperations maps each command path of every grammar of the pack
// that a command pattern covers to its operation, for CeilingAllows. A path
// that is a read in one grammar and something else in another maps to the
// stricter (not read).
func CoveredOperations(pk *pack.Pack, pattern string) map[string]string {
	out := map[string]string{}
	for _, c := range covered(pk, pattern) {
		if op, ok := out[c.Path]; !ok || op == OperationRead {
			out[c.Path] = c.Operation
		}
	}
	return out
}

// CeilingAllows reports whether the platform's rules (the ceiling) could let
// anyone in a tenant run at least one of the commands of a pack, for a
// tenant allow rule with environment list envIDs (nil for a rule that names
// none, which holds in every environment; D143). An import warns about a
// rule for which they cannot: the rule is stored, but the ceiling makes it
// decide nothing.
//
// The answer leans towards "allows", so a warning is never given for a rule
// that could decide something for someone. Platform rules for every tenant
// or this tenant count; so does a platform allow for one person (the
// evaluator matches person subjects in the platform layer), whoever the
// person is, since a tenant's members change. An allow with a version
// range counts as allowing, and so does one whose list meets the tenant
// rule's (they share an environment, or either has none); a listed allow
// with no ids matches nothing and does not count. A deny counts only when
// it holds for every request the tenant rule covers: for the whole tenant
// (never one person's), with no version range, and with a list that covers
// every environment of the tenant rule's (none covers every one; a listed
// deny with no ids matches everything, so it covers too).
//
// ops gives each command's operation (pack.Command.Operation; a command it
// does not name is a read). For a write a platform allow counts only when its
// pattern is the command exactly, as the evaluator matches it (MatchRule,
// D146): "*" does not count as covering one. A platform approval rule (D153)
// counts as allowing, as the evaluator grants with it; it never matches a
// read. The production rule (D144) is
// not applied here, since the tenant rule's environments may or may not be
// production; that leans towards "allows", as above.
func CeilingAllows(platform *Set, tenantID, packID string, commands []string, ops map[string]string, envIDs []string) bool {
	if platform == nil {
		return false
	}
	for _, cmd := range commands {
		allow, deny := false, false
		op := ops[cmd]
		for i := range platform.Rules {
			ru := &platform.Rules[i]
			if ru.Pack != packID || !MatchRule(ru.Effect, ru.Pattern, cmd, op) {
				continue
			}
			forTenant := ru.SubjectKind == storage.SubjectTenant && (ru.SubjectID == "" || ru.SubjectID == tenantID)
			forPerson := ru.SubjectKind == storage.SubjectPerson && ru.SubjectID != ""
			switch {
			case ru.Effect == storage.EffectDeny && forTenant:
				failClosed := ru.Environments != nil && len(ru.Environments) == 0
				if failClosed || (ru.VersionRange == "" && EnvironmentsCover(ru.Environments, envIDs)) {
					deny = true
				}
			case GrantEffect(ru.Effect) && (forTenant || forPerson):
				if EnvironmentsMeet(ru.Environments, envIDs) {
					allow = true
				}
			}
		}
		if allow && !deny {
			return true
		}
	}
	return false
}
