package pack

import (
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Guided onboarding of a connection (decision D71). A pack
// may carry an onboarding block: data the core's onboarding (plan, apply,
// rotate, status) and its two front ends, `tg connect` and the
// admin UI's "Add connection" page, read so that setting up a backend needs
// no pack-specific code. It holds text, links with named placeholders,
// command words, fixed argument lists and JSON paths; never a script, a shell
// or free text that is run. docs/pack-format.md section 12 describes it.

// The modes an onboarding block describes: config.yaml's `mode` values.
// Local mode is mode 1 (the developer's own logins); docker mode is mode 2,
// where the pack's isolated route applies.
const (
	ModeLocal  = "local"
	ModeDocker = "docker"
)

// PlaceholderHost is the one placeholder a credential_help link may hold:
// the connection's host (its upstream address), filled by the core.
const PlaceholderHost = "<host>"

// Onboarding is a pack's onboarding block.
type Onboarding struct {
	// CredentialHelp says, per mode, what the person creates and where.
	CredentialHelp CredentialHelpByMode `yaml:"credential_help"`
	// HostExample is an invented host name of the kind the connection's
	// host is (gitlab.example.test): what the front ends show as the example
	// where the person types the host. Optional; a host name only, with no
	// scheme, port or path.
	HostExample string `yaml:"host_example"`
	// Variables gives a one-line prompt for each credential variable the
	// core may ask for. Which of them a mode asks for follows from
	// connection.credential (CredentialTakes), so they are not repeated per
	// mode.
	Variables []OnboardingVariable `yaml:"variables"`
	// Choices labels connection.credential.one_of's sets, in their order:
	// the person picks one, and only its variables are asked for.
	Choices []string `yaml:"choices"`
	// HostImport is a step the client may run on the person's machine, with
	// their confirmation, to fetch one variable's value.
	HostImport *HostImport `yaml:"host_import"`
	// Verify is the cheap read the core runs after saving a connection.
	Verify *OnboardingRead `yaml:"verify"`
	// TargetsFrom says, per target kind, which read lists the choices the
	// person may pick for the whitelist. None is ever preselected (D71).
	TargetsFrom []TargetsFrom `yaml:"targets_from"`
	// DefaultReads are the read commands offered for review and enabling
	// on a new connection.
	DefaultReads []string `yaml:"default_reads"`
}

// CredentialHelpByMode holds the credential help for each mode. A pack a
// container cannot run (container.refused) has none for docker mode.
type CredentialHelpByMode struct {
	Local  *CredentialHelp `yaml:"local"`
	Docker *CredentialHelp `yaml:"docker"`
}

// CredentialHelp is one mode's help: one line of text, and optionally an
// https link that may hold the placeholder <host>.
type CredentialHelp struct {
	Text string `yaml:"text"`
	Link string `yaml:"link"`
}

// OnboardingVariable is the prompt for one credential variable: Name, an
// exact variable, or Pattern, one of the pack's variable patterns written
// as prefix<NAME>suffix (DEMO_<NAME>_PASSWORD).
type OnboardingVariable struct {
	Name    string `yaml:"name"`
	Pattern string `yaml:"pattern"`
	Prompt  string `yaml:"prompt"`
}

// HostImport is a step the client runs on the person's machine, on their
// confirmation, to fetch the value of Variable: the pack's own program
// (started as the core starts it in local mode, never through a shell) with
// Args, a fixed list that starts with the words of a read command of the
// pack's grammar and may hold, as whole values of target flags, the
// placeholder <kind> of that flag's target kind (the person's answer).
// Value is the JSON path of the secret in the program's answer; Answers maps
// a target kind to the JSON path of a non-secret answer it can also fill.
type HostImport struct {
	Variable string            `yaml:"variable"`
	Args     []string          `yaml:"args"`
	Value    string            `yaml:"value"`
	Answers  map[string]string `yaml:"answers"`
}

// OnboardingRead is a read the core runs through the normal command path:
// the command's words and fixed arguments after them. The target, when the
// command needs one, is not among them: the core adds it through the
// command's first flag or argument source, from the connection's host when
// the target kind is connection.host.target, else from the person's first
// whitelist pick of that kind.
type OnboardingRead struct {
	Command string   `yaml:"command"`
	Args    []string `yaml:"args"`
}

// TargetsFrom is a read whose answer lists the choices for one target kind:
// Items is the JSON path of the list in the answer, Value and Label the
// paths, inside each item, of the value the whitelist gets and of what the
// person is shown (the value when Label is empty).
type TargetsFrom struct {
	Kind           string `yaml:"kind"`
	OnboardingRead `yaml:",inline"`
	Items          string `yaml:"items"`
	Value          string `yaml:"value"`
	Label          string `yaml:"label"`
}

// JSON paths: "$" for the whole value, or keys separated by dots.
var (
	jsonPathRe    = regexp.MustCompile(`^(\$|[A-Za-z_][A-Za-z0-9_-]*(\.[A-Za-z_][A-Za-z0-9_-]*)*)$`)
	placeholderRe = regexp.MustCompile(`<[^<>]*>`)
	// hostExampleRe is a host name of two labels or more, in lower case: no
	// scheme, user name, port or path.
	hostExampleRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)
)

// CredentialTakes lists what a connection's credential reference supplies
// in a mode: the variables it must supply (for a pack with one_of sets,
// every set's, since the person picks one), the variables it may supply
// (optional_variables in both modes, D126), and its patterns, each marked
// true when a set needs it. Local mode for a
// CLI pack without credential variables takes nothing (the developer's own
// login); docker mode then takes the isolated route's secret_env (with its
// optional_env) or its login import's secret. A pack a container cannot run
// takes nothing in docker mode.
func (p *Pack) CredentialTakes(mode string) (required, optional []string, patterns map[string]bool) {
	patterns = map[string]bool{}
	cr := p.Connection.Credential
	if mode == ModeDocker && p.ContainerRefusal() != "" {
		return nil, nil, patterns
	}
	if p.HasCredentialVariables() {
		required = append(required, cr.Variables...)
		optional = append(optional, cr.OptionalVariables...)
		for _, vp := range cr.VariablePatterns {
			patterns[vp.Prefix+"<NAME>"+vp.Suffix] = false
		}
		for _, s := range cr.OneOf {
			required = append(required, s.Variables...)
			for _, vp := range s.VariablePatterns {
				patterns[vp.Prefix+"<NAME>"+vp.Suffix] = true
			}
		}
		return required, optional, patterns
	}
	if mode != ModeDocker {
		return nil, nil, patterns
	}
	iso := cr.Isolated
	if iso.SecretEnv != "" {
		required = append(required, iso.SecretEnv)
		optional = append(optional, iso.OptionalEnv...)
	}
	if iso.Import != nil && iso.Import.Secret != "" {
		required = append(required, iso.Import.Secret)
	}
	return required, optional, patterns
}

// RequiredTargetKind is the target kind a command must be given (the kind of
// its first flag or argument source), or "" when its target is optional.
func (c *Command) RequiredTargetKind() string {
	if !c.Target.Required {
		return ""
	}
	for _, src := range c.Target.From {
		kind, name, _ := strings.Cut(src, ":")
		switch kind {
		case "flag":
			if f := c.FlagByName(name); f != nil {
				return f.Target
			}
		case "argument":
			if a := c.ArgumentByName(name); a != nil {
				return a.Target
			}
		}
	}
	return ""
}

// found is a command named by the onboarding block, in one grammar.
type found struct {
	g   *Grammar
	cmd *Command
}

func hasControl(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f })
}

// onboarding checks a pack's onboarding block (D71) against the pack and
// its loaded grammars.
func (c *checker) onboarding(p *Pack) {
	o := p.Onboarding
	if o == nil {
		return
	}
	refused := p.ContainerRefusal() != ""
	c.credentialHelp("onboarding.credential_help.local", o.CredentialHelp.Local)
	switch {
	case refused && o.CredentialHelp.Docker != nil:
		c.add("onboarding.credential_help.docker", "the pack is not available in a container (container.refused), so docker mode has no onboarding; leave it out")
	case !refused:
		c.credentialHelp("onboarding.credential_help.docker", o.CredentialHelp.Docker)
	}
	if h := o.HostExample; h != "" && (len(h) > 253 || !hostExampleRe.MatchString(h)) {
		c.add("onboarding.host_example", "%q is not a host name: give one in lower case, such as gitlab.example.test, with no scheme, port or path", h)
	}
	c.onboardingVariables(p, o)
	c.hostImport(p, o)

	// default_reads: reads of the grammar, each once, never a command that
	// prints a credential.
	if len(o.DefaultReads) == 0 {
		c.add("onboarding.default_reads", "lists the read commands offered for review and enabling on a new connection; at least one is required")
	}
	reads := map[string]bool{}
	for i, name := range o.DefaultReads {
		path := fmt.Sprintf("onboarding.default_reads[%d]", i)
		if reads[name] {
			c.add(path, "%q is listed twice", name)
		}
		reads[name] = true
		c.onboardingCommand(p, path, name, false)
	}
	enabled := func(path, name string) {
		if name != "" && !reads[name] {
			c.add(path, "%q is not in onboarding.default_reads; the core runs it through the normal command path, so it must be one of the reads enabled", name)
		}
	}

	// verify: one read the core runs after saving the connection.
	if v := o.Verify; v == nil {
		c.add("onboarding.verify", "is required: the read the core runs after saving a connection, to show it works")
	} else {
		enabled("onboarding.verify.command", v.Command)
		for _, f := range c.onboardingCommand(p, "onboarding.verify.command", v.Command, false) {
			c.onboardingArgs("onboarding.verify.args", f.g, f.cmd, v.Args, false)
			if s := f.cmd.Target.Secondary; s != nil && s.Required {
				c.add("onboarding.verify.command", "%q must name a %s, which the core cannot fill; pick a read that needs none", v.Command, s.Kind)
			}
		}
	}

	// targets_from: per target kind, a read whose answer lists the choices.
	listed := map[string]bool{}
	for i, tf := range o.TargetsFrom {
		path := fmt.Sprintf("onboarding.targets_from[%d]", i)
		k := p.TargetKind(tf.Kind)
		switch {
		case k == nil:
			c.add(path+".kind", "%q is not a target kind of this pack", tf.Kind)
		case listed[tf.Kind]:
			c.add(path+".kind", "%q is listed twice", tf.Kind)
		case tf.Kind == p.Connection.Host.Target:
			c.add(path+".kind", "%q is the connection's host (connection.host.target); there is nothing to choose", tf.Kind)
		}
		enabled(path+".command", tf.Command)
		for _, f := range c.onboardingCommand(p, path+".command", tf.Command, false) {
			c.onboardingArgs(path+".args", f.g, f.cmd, tf.Args, false)
			if s := f.cmd.Target.Secondary; s != nil && s.Required {
				c.add(path+".command", "%q must name a %s, which the core cannot fill", tf.Command, s.Kind)
			}
			need := f.cmd.RequiredTargetKind()
			switch {
			case k == nil:
			case need == tf.Kind:
				c.add(path+".command", "%q needs a %s itself, so it cannot list them", tf.Command, need)
			case k.Parent != "" && need != k.Parent:
				c.add(path+".command", "%q lists %s, which sit inside a %s: the command must take that %s as its target", tf.Command, tf.Kind, k.Parent, k.Parent)
			case need != "" && need != p.Connection.Host.Target && !listed[need]:
				c.add(path+".command", "%q needs a %s, which is neither the connection's host nor a kind listed earlier in targets_from", tf.Command, need)
			}
		}
		c.jsonPath(path+".items", tf.Items, true)
		c.jsonPath(path+".value", tf.Value, true)
		c.jsonPath(path+".label", tf.Label, false)
		listed[tf.Kind] = true
	}
}

// line checks a one-line text of at most max characters.
func (c *checker) line(path, s string, max int) {
	switch {
	case strings.TrimSpace(s) == "":
		c.add(path, "is required")
	case utf8.RuneCountInString(s) > max || hasControl(s) || !utf8.ValidString(s):
		c.add(path, "must be one line of at most %d characters", max)
	}
}

func (c *checker) credentialHelp(path string, h *CredentialHelp) {
	if h == nil {
		c.add(path, "is required: what the person creates, and where, for this mode")
		return
	}
	c.line(path+".text", h.Text, 600)
	c.link(path+".link", h.Link)
}

// link checks a credential_help link: an https URL with a host, no user
// name or password, and no placeholder but <host>.
func (c *checker) link(path, link string) {
	if link == "" {
		return
	}
	if len(link) > 1000 || hasControl(link) || strings.ContainsAny(link, " \\") {
		c.add(path, "must be one URL of at most 1000 characters, with no spaces or backslashes")
		return
	}
	for _, ph := range placeholderRe.FindAllString(link, -1) {
		if ph != PlaceholderHost {
			c.add(path, "%s is not a placeholder a link may hold; the one placeholder is %s, the connection's host", ph, PlaceholderHost)
			return
		}
	}
	if strings.ContainsAny(strings.ReplaceAll(link, PlaceholderHost, ""), "<>") {
		c.add(path, "holds a < or > outside the placeholder %s", PlaceholderHost)
		return
	}
	u, err := url.Parse(strings.ReplaceAll(link, PlaceholderHost, "host.example.test"))
	switch {
	case err != nil:
		c.add(path, "is not a URL: %v", err)
	case u.Scheme != "https":
		c.add(path, "must be an https link, found %q", u.Scheme)
	case u.Host == "":
		c.add(path, "must name a host")
	case u.User != nil:
		c.add(path, "may not carry a user name or password")
	}
}

// jsonPath checks a JSON path: "$" or dot-separated keys.
func (c *checker) jsonPath(path, v string, required bool) {
	switch {
	case v == "" && required:
		c.add(path, "is required: a JSON path, $ for the whole value or keys separated by dots (result.username)")
	case v != "" && (len(v) > 200 || !jsonPathRe.MatchString(v)):
		c.add(path, "%q is not a JSON path: $ for the whole value, or keys of letters, digits, _ and - separated by dots", v)
	}
}

// onboardingVariables checks the prompts against connection.credential: a
// variable or pattern the pack takes in some mode, each once, and every one
// a connection needs in a mode present.
func (c *checker) onboardingVariables(p *Pack, o *Onboarding) {
	required, optional := map[string]string{}, map[string]bool{}
	patterns := map[string]bool{}
	for _, mode := range []string{ModeLocal, ModeDocker} {
		req, opt, pats := p.CredentialTakes(mode)
		for _, n := range req {
			if _, ok := required[n]; !ok {
				required[n] = mode
			}
		}
		for _, n := range opt {
			optional[n] = true
		}
		for pt, need := range pats {
			patterns[pt] = patterns[pt] || need
		}
	}
	seen := map[string]bool{}
	for i, v := range o.Variables {
		path := fmt.Sprintf("onboarding.variables[%d]", i)
		key := v.Name
		switch {
		case (v.Name == "") == (v.Pattern == ""):
			c.add(path, "names one variable: name, or pattern for one of the pack's variable patterns")
		case v.Name != "":
			if _, ok := required[v.Name]; !ok && !optional[v.Name] {
				c.add(path+".name", "pack %s does not take %s in any mode (connection.credential)", p.ID, v.Name)
			}
		default:
			key = v.Pattern
			if _, ok := patterns[v.Pattern]; !ok {
				c.add(path+".pattern", "pack %s has no variable pattern %s (connection.credential; written prefix<NAME>suffix)", p.ID, v.Pattern)
			}
		}
		if key != "" && seen[key] {
			c.add(path, "%s is listed twice", key)
		}
		seen[key] = true
		c.line(path+".prompt", v.Prompt, 200)
	}
	for _, n := range sortedKeys(required) {
		if !seen[n] {
			c.add("onboarding.variables", "lacks a prompt for %s, which a connection of pack %s needs in %s mode", n, p.ID, required[n])
		}
	}
	pts := make([]string, 0, len(patterns))
	for pt := range patterns {
		pts = append(pts, pt)
	}
	sort.Strings(pts)
	for _, pt := range pts {
		if patterns[pt] && !seen[pt] {
			c.add("onboarding.variables", "lacks a prompt for the pattern %s, which a credential set of pack %s needs", pt, p.ID)
		}
	}
	sets := len(p.Connection.Credential.OneOf)
	switch {
	case sets == 0 && len(o.Choices) > 0:
		c.add("onboarding.choices", "labels connection.credential.one_of's sets, which this pack does not have")
	case sets > 0 && len(o.Choices) != sets:
		c.add("onboarding.choices", "gives one label per set of connection.credential.one_of, in order: %d sets, found %d labels", sets, len(o.Choices))
	}
	for i, ch := range o.Choices {
		c.line(fmt.Sprintf("onboarding.choices[%d]", i), ch, 100)
	}
}

// hostImport checks the client-side import step: a CLI pack's own program,
// with a fixed list that starts with a read command of its grammar, only
// target placeholders, and well-formed JSON paths.
func (c *checker) hostImport(p *Pack, o *Onboarding) {
	hi := o.HostImport
	if hi == nil {
		return
	}
	const path = "onboarding.host_import"
	if p.Adapter != AdapterCLI {
		c.add(path, "is for CLI packs: the client runs the pack's own program on the person's machine")
	}
	listed := false
	for _, v := range o.Variables {
		if v.Name != "" && v.Name == hi.Variable {
			listed = true
		}
	}
	if !listed {
		c.add(path+".variable", "%q is not one of onboarding.variables' names; the import fills one of them", hi.Variable)
	}
	if len(hi.Args) == 0 {
		c.add(path+".args", "is required: the arguments after the pack's own program, starting with a read command's words")
	}
	for _, ref := range p.Grammars {
		g := ref.Grammar
		if g == nil || len(hi.Args) == 0 {
			continue
		}
		var cmd *Command
		n := 0
		for i := len(hi.Args); i > 0 && cmd == nil; i-- {
			if cmd = g.FindCommand(strings.Join(hi.Args[:i], " ")); cmd != nil {
				n = i
			}
		}
		if cmd == nil {
			c.add(path+".args", "must start with the words of a read command of %s: the client runs the pack's own program and nothing else", ref.File)
			continue
		}
		if !c.readCommand(path+".args", ref.File, cmd.Path, cmd, true) {
			continue
		}
		c.onboardingArgsFrom(path+".args", n, g, cmd, hi.Args[n:], true)
	}
	c.jsonPath(path+".value", hi.Value, true)
	for _, kind := range sortedKeys(hi.Answers) {
		if p.TargetKind(kind) == nil {
			c.add(path+".answers."+kind, "%q is not a target kind of this pack", kind)
		}
		c.jsonPath(path+".answers."+kind, hi.Answers[kind], true)
	}
}

// onboardingCommand finds a command the block names in every loaded grammar
// and checks it is a read that may be enabled: never one that reads the
// caller's working folder, and never one that prints a credential, but for
// the host import (credentials true), which runs on the person's machine
// and never through the gateway.
func (c *checker) onboardingCommand(p *Pack, path, name string, credentials bool) []found {
	if name == "" {
		c.add(path, "is required: a command of the pack's grammar")
		return nil
	}
	var out []found
	for _, ref := range p.Grammars {
		g := ref.Grammar
		if g == nil {
			continue
		}
		cmd := g.FindCommand(name)
		if c.readCommand(path, ref.File, name, cmd, credentials) {
			out = append(out, found{g, cmd})
		}
	}
	return out
}

// readCommand reports whether cmd, the command name found in the grammar
// file (nil when it is not there), is a read the block may name, and says
// why not.
func (c *checker) readCommand(path, file, name string, cmd *Command, credentials bool) bool {
	switch {
	case cmd == nil:
		c.add(path, "%q is not a command of %s", name, file)
	case cmd.Operation != "read":
		c.add(path, "%q is a %s command; onboarding names reads only", name, cmd.Operation)
	case cmd.ExposesCredentials && !credentials:
		c.add(path, "%q prints a credential in its normal output (threat B5) and stays disabled; onboarding never enables or runs it", name)
	case cmd.NeedsLocalFiles:
		c.add(path, "%q reads the caller's working folder, which a core in a container cannot see", name)
	default:
		return true
	}
	return false
}

// onboardingArgs checks the fixed arguments given after a command's words.
func (c *checker) onboardingArgs(path string, g *Grammar, cmd *Command, args []string, imp bool) {
	c.onboardingArgsFrom(path, 0, g, cmd, args, imp)
}

// onboardingArgsFrom checks a fixed argument list, args, whose first
// element is element `at` of the list the field holds. Flags are known flags
// of the command, never forbidden or set by the gateway, by name with the
// value as the next argument; values are checked by type, never start with
// a dash, and hold no placeholder. In a read the core runs (imp false) the
// target is left out, since the core fills it; in the host import (imp true)
// a target value is the placeholder of its kind, the person's answer.
func (c *checker) onboardingArgsFrom(path string, at int, g *Grammar, cmd *Command, args []string, imp bool) {
	elem := func(i int) string { return fmt.Sprintf("%s[%d]", path, at+i) }
	given := map[*Flag]bool{}
	var positionals []int
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "" || len(a) > 4096 || hasControl(a) {
			c.add(elem(i), "an argument is not empty, at most 4096 bytes, and holds no control character")
			continue
		}
		if !strings.HasPrefix(a, "-") {
			positionals = append(positionals, i)
			continue
		}
		if strings.Contains(a, "=") {
			c.add(elem(i), "%q: give a flag's value as the next argument", a)
			continue
		}
		// A flag by its name as the grammar writes it: --long or -s, or in a
		// single-dash grammar (D125) -long.
		var f *Flag
		if strings.HasPrefix(a, "--") || g.SingleDash() {
			f = cmd.FlagByLong(a)
		} else {
			f = cmd.FlagByShort(a)
		}
		switch {
		case f == nil:
			c.add(elem(i), "%q is not a flag of %q", a, cmd.Path)
			continue
		case f.Forbidden != "" || f.GatewayOnly:
			c.add(elem(i), "%q is forbidden on %q or set by the gateway", a, cmd.Path)
			continue
		case given[f] && !f.Repeatable:
			c.add(elem(i), "%q is given twice", a)
		}
		given[f] = true
		if f.Target != "" && !imp {
			c.add(elem(i), "%q names the command's target, which the core fills (the connection's host or a whitelist pick); leave it out", a)
		}
		if f.Type == TypeBool {
			continue
		}
		if i+1 >= len(args) {
			c.add(elem(i), "%q needs a value", a)
			continue
		}
		i++
		c.fixedValue(elem(i), g, &f.Spec, args[i], imp)
	}
	targetArg := false
	for _, a := range cmd.Arguments {
		if a.Target != "" {
			targetArg = true
		}
	}
	switch {
	case len(positionals) > 0 && targetArg && !imp:
		c.add(path, "%q takes its target as an argument, which the core fills; give no other argument", cmd.Path)
	case len(positionals) > len(cmd.Arguments):
		c.add(path, "%q takes at most %d arguments, found %d", cmd.Path, len(cmd.Arguments), len(positionals))
	default:
		for j, i := range positionals {
			c.fixedValue(elem(i), g, &cmd.Arguments[j].Spec, args[i], imp)
		}
		for j, a := range cmd.Arguments {
			if a.Required && j >= len(positionals) && (imp || a.Target == "") {
				c.add(path, "lacks the argument %s, which %q requires", a.Name, cmd.Path)
			}
		}
	}
	for _, f := range cmd.AllFlags {
		if f.Required && !given[f] && (imp || f.Target == "") {
			c.add(path, "lacks %s, which %q requires", f.Long, cmd.Path)
		}
	}
	// The host import names its target, so the program never falls back to
	// a default of its own (an sf default org).
	if kind := cmd.RequiredTargetKind(); imp && kind != "" {
		named := false
		for f := range given {
			named = named || f.Target != ""
		}
		for j := range positionals {
			named = named || (j < len(cmd.Arguments) && cmd.Arguments[j].Target != "")
		}
		if !named {
			c.add(path, "names no %s: %q needs one, given as <%s>", kind, cmd.Path, kind)
		}
	}
}

// fixedValue checks one fixed value against its flag's or argument's spec.
func (c *checker) fixedValue(path string, g *Grammar, s *Spec, v string, imp bool) {
	if strings.ContainsAny(v, "<>") {
		switch {
		case !imp:
			c.add(path, "%q: no placeholder is allowed here; the core fills the target itself", v)
		case s.Target == "" || v != "<"+s.Target+">":
			c.add(path, "%q: the one placeholder allowed is a whole value of a flag or argument that names a target, <kind> of its kind", v)
		}
		return
	}
	switch {
	case imp && s.Target != "":
		c.add(path, "%q names a %s: give the placeholder <%s>, the person's answer", v, s.Target, s.Target)
	case strings.HasPrefix(v, "-"):
		c.add(path, "%q: a value may not start with a dash", v)
	case g.AtFiles && strings.HasPrefix(v, "@"):
		c.add(path, "%q: a value starting with @ is refused in this grammar (at_files)", v)
	case s.Type == TypeEnum && !contains(s.Values, v):
		c.add(path, "%q is not one of %s", v, strings.Join(s.Values, ", "))
	case s.Type == TypeInt:
		n, err := strconv.Atoi(v)
		switch {
		case err != nil:
			c.add(path, "%q is not a whole number", v)
		case s.Min != nil && n < *s.Min, s.Max != nil && n > *s.Max:
			c.add(path, "%d is out of the flag's range", n)
		}
	case s.MaxLength != nil && utf8.RuneCountInString(v) > *s.MaxLength:
		c.add(path, "%q is longer than %d characters", v, *s.MaxLength)
	}
}
