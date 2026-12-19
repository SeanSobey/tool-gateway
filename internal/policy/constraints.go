package policy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// Argument constraints.
//
// A rule's argument_constraints limit the values of named flags and
// arguments of the commands the rule covers:
//
//	{"flags":     {"--per-page": {"max": 20}, "--output": {"fixed": "json"}},
//	 "arguments": {"id_or_branch": {"max_length": 40}}}
//
// Flags are named by their long name with its dashes, arguments by their
// name in the grammar. The kinds:
//
//   - values: an allow-list. Every value given must be one of them, compared
//     exactly, byte for byte, after the grammar's own canonical form (an int
//     "007" is 7). No case folding and no Unicode normalisation, so a
//     look-alike never matches.
//   - min, max: bounds for an int.
//   - max_length: the most characters (Unicode code points) of a string.
//   - forbidden: true. The flag or argument may not appear at all, whether
//     the caller typed it or anything else (a hint) supplied it.
//   - fixed: the gateway sets this value and the caller may not give the
//     flag or argument at all (even with the same value).
//   - absent (decision D46(a)), on a constraint with values, min or
//     max: what happens when the request carries no value at all, which
//     would otherwise let the backend use its own default. "refuse" (the
//     default when left out, and stored explicitly) denies the call with a
//     message naming the flag and the bound; {"fill": v} makes the gateway
//     add v before the backend arguments are rebuilt.
//
// fixed and forbidden stand alone, and take no absent; the others combine.
// A rule is checked when it is written, against every command its pattern
// covers in every grammar of the pack: the flag or argument must exist in
// each, must not carry the target (targets are limited by whitelists), must
// not be one the grammar forbids or reserves for the gateway, and its type
// must fit each kind: values for string, enum, int and date; min and max
// for int; max_length for string. A values entry, a fixed value and a fill
// value must be one the parser itself would accept there: a flag value as
// that flag's spec allows, an argument value as a positional (never
// starting with a dash, so it cannot become a flag). A fill value must also
// meet the constraint it belongs to. No regular expressions.
//
// At decision time the constraints of every matching allow rule, in every
// layer, apply together: their intersection. Fixed values are set first
// (two different ones deny); then, for a name with no value, any
// constraint that refuses absence denies, and otherwise the fills, which
// must all agree (else the call denies), are added; then every constraint
// is checked against what the request carries. Within one policy, two allow
// rules covering a common command may not fill one name differently (the
// rule write fails). A constraint that cannot be evaluated (the rule's text
// does not decode, or names a flag or argument the matched command lacks, as
// a later grammar might) denies: it fails closed. The backend arguments are
// rebuilt from the result, and every value is checked once more as the
// parser checks it (grammar.Rebuild).

// Constraint limits one flag or argument. Values, Fixed and Absent.Fill
// hold canonical text, as the grammar produces it.
type Constraint struct {
	Values    []string `json:"values,omitempty"`
	Min       *int     `json:"min,omitempty"`
	Max       *int     `json:"max,omitempty"`
	MaxLength *int     `json:"max_length,omitempty"`
	Forbidden bool     `json:"forbidden,omitempty"`
	Fixed     *string  `json:"fixed,omitempty"`
	Absent    *Absent  `json:"absent,omitempty"`
}

// bounded reports whether the constraint bounds the value (values, min or
// max), so that an absent value matters.
func (k *Constraint) bounded() bool { return k.Values != nil || k.Min != nil || k.Max != nil }

// Absent is what a bounded constraint does when the value is missing:
// refuse (Fill nil) or fill.
type Absent struct {
	Fill *string
}

// MarshalJSON writes "refuse" or {"fill": "<value>"}.
func (a Absent) MarshalJSON() ([]byte, error) {
	if a.Fill == nil {
		return []byte(`"refuse"`), nil
	}
	return json.Marshal(map[string]string{"fill": *a.Fill})
}

// UnmarshalJSON reads the stored form.
func (a *Absent) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		if s != "refuse" {
			return fmt.Errorf("absent %q is neither \"refuse\" nor a fill", s)
		}
		*a = Absent{}
		return nil
	}
	var f struct {
		Fill *string `json:"fill"`
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil || f.Fill == nil {
		return errors.New(`absent must be "refuse" or {"fill": value}`)
	}
	*a = Absent{Fill: f.Fill}
	return nil
}

// Constraints are a rule's argument constraints.
type Constraints struct {
	Flags     map[string]*Constraint `json:"flags,omitempty"`
	Arguments map[string]*Constraint `json:"arguments,omitempty"`
}

// Empty reports whether there is nothing to check.
func (c *Constraints) Empty() bool {
	return c == nil || (len(c.Flags) == 0 && len(c.Arguments) == 0)
}

// rawConstraint is what a rule's author writes: values and fixed may be
// strings, whole numbers or (fixed only) booleans.
type rawConstraint struct {
	Values    []json.RawMessage `json:"values"`
	Min       *number           `json:"min"`
	Max       *number           `json:"max"`
	MaxLength *number           `json:"max_length"`
	Forbidden *bool             `json:"forbidden"`
	Fixed     json.RawMessage   `json:"fixed"`
	Absent    json.RawMessage   `json:"absent"`
}

type rawConstraints struct {
	Flags     map[string]*rawConstraint `json:"flags"`
	Arguments map[string]*rawConstraint `json:"arguments"`
}

// MaxConstraintValues caps the length of one values list.
const MaxConstraintValues = 100

// strictDecode decodes one JSON object into v, refusing unknown fields,
// trailing data and anything that is not an object.
func strictDecode(raw json.RawMessage, v any) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return errors.New("must be a JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	dec.UseNumber()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("holds more than one JSON value")
	}
	return nil
}

// target is one flag or argument a constraint names, in one command.
type target struct {
	what string // for messages: "--per-page of mr list"
	spec *pack.Spec
	flag *pack.Flag
	arg  *pack.Argument
}

// covered returns the commands of every grammar of the pack that a command
// pattern covers.
func covered(pk *pack.Pack, pattern string) []*pack.Command {
	var out []*pack.Command
	for _, ref := range pk.Grammars {
		if ref.Grammar == nil {
			continue
		}
		for _, c := range ref.Grammar.Commands {
			if MatchCommand(pattern, c.Path) {
				out = append(out, c)
			}
		}
	}
	return out
}

// allowCovered returns the commands of every grammar of the pack that an
// allow rule with this pattern matches (MatchRule): as covered, but a write
// only when the pattern names it exactly (D146), since "*" and "mr *" never
// match one. A rule's argument constraints are checked against these only
// (constraints are for allow rules), so adding a write to a pack never
// makes a wildcard rule's constraints invalid (glab mr
// create beside an "allow glab mr *" that constrains --output).
func allowCovered(pk *pack.Pack, pattern string) []*pack.Command {
	var out []*pack.Command
	for _, c := range covered(pk, pattern) {
		if MatchRule(storage.EffectAllow, pattern, c.Path, c.Operation) {
			out = append(out, c)
		}
	}
	return out
}

// singleDashPack reports whether every loaded grammar of the pack writes its
// flags with one dash (flag_style single_dash, D125).
func singleDashPack(pk *pack.Pack) bool {
	n := 0
	for _, ref := range pk.Grammars {
		if ref.Grammar == nil {
			continue
		}
		if !ref.Grammar.SingleDash() {
			return false
		}
		n++
	}
	return n > 0
}

// ValidateConstraints checks a rule's argument_constraints completely
// against every command the rule's pattern covers in the pack's grammars
// (as an allow rule matches them: a write only by its exact path,
// allowCovered), and returns the normalised form to store ("{}" for none).
// An absent, null or empty value is no constraints.
func ValidateConstraints(raw json.RawMessage, pk *pack.Pack, pattern string) (json.RawMessage, error) {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 || string(t) == "null" {
		return json.RawMessage("{}"), nil
	}
	var rc rawConstraints
	if err := strictDecode(t, &rc); err != nil {
		return nil, fmt.Errorf("argument_constraints %v; it takes \"flags\" and \"arguments\", each an object of constraints by name", err)
	}
	out := &Constraints{}
	if len(rc.Flags)+len(rc.Arguments) == 0 {
		return json.RawMessage("{}"), nil
	}
	cmds := allowCovered(pk, pattern)
	if len(cmds) == 0 {
		return nil, fmt.Errorf("argument_constraints need a command pattern that covers at least one command of %s's grammar, so they can be checked; %q covers none", pk.ID, pattern)
	}
	// Flags are named by their long name as the grammar writes it: --name,
	// or -name in a pack whose grammars are single-dash (D125).
	single := singleDashPack(pk)
	prefix, example := "--", "--per-page"
	if single {
		prefix, example = "-", "-limit"
	}
	for _, name := range sortedKeys(rc.Flags) {
		if !strings.HasPrefix(name, prefix) || (single && strings.HasPrefix(name, "--")) {
			return nil, fmt.Errorf("argument_constraints: flags are named by their long name, such as %s; %q is not one", example, name)
		}
		var ts []target
		for _, c := range cmds {
			f := c.FlagByLong(name)
			if f == nil {
				return nil, fmt.Errorf("argument_constraints: %s is not a flag of %s %s, which the pattern %q covers", name, pk.ID, c.Path, pattern)
			}
			ts = append(ts, target{what: name + " of " + c.Path, spec: &f.Spec, flag: f})
		}
		c, err := normalise(rc.Flags[name], ts)
		if err != nil {
			return nil, fmt.Errorf("argument_constraints: %s: %v", name, err)
		}
		if out.Flags == nil {
			out.Flags = map[string]*Constraint{}
		}
		out.Flags[name] = c
	}
	for _, name := range sortedKeys(rc.Arguments) {
		var ts []target
		for _, c := range cmds {
			a := c.ArgumentByName(name)
			if a == nil {
				return nil, fmt.Errorf("argument_constraints: %s is not an argument of %s %s, which the pattern %q covers", name, pk.ID, c.Path, pattern)
			}
			ts = append(ts, target{what: "argument " + name + " of " + c.Path, spec: &a.Spec, arg: a})
		}
		c, err := normalise(rc.Arguments[name], ts)
		if err != nil {
			return nil, fmt.Errorf("argument_constraints: argument %s: %v", name, err)
		}
		if out.Arguments == nil {
			out.Arguments = map[string]*Constraint{}
		}
		out.Arguments[name] = c
	}
	data, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func sortedKeys[T any](m map[string]T) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// smallInt reads a JSON number that must be a whole number.
func smallInt(n *number, what string) (*int, error) {
	if n == nil {
		return nil, nil
	}
	v, err := strconv.ParseInt(n.String(), 10, 32)
	if err != nil {
		return nil, fmt.Errorf("%s must be a whole number", what)
	}
	i := int(v)
	return &i, nil
}

// valueText turns a written value into the text the grammar would check.
func valueText(raw json.RawMessage, allowBool bool) (string, error) {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, nil
	}
	var b bool
	if allowBool && json.Unmarshal(raw, &b) == nil {
		return strconv.FormatBool(b), nil
	}
	var n json.Number
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&n) == nil {
		if _, err := strconv.ParseInt(n.String(), 10, 64); err == nil {
			return n.String(), nil
		}
	}
	if allowBool {
		return "", errors.New("must be a string, a whole number or true or false")
	}
	return "", errors.New("must be a string or a whole number")
}

// normalise checks one written constraint against every flag or argument it
// names and returns it in canonical form.
func normalise(rc *rawConstraint, ts []target) (*Constraint, error) {
	if rc == nil {
		return nil, errors.New("needs at least one of values, min, max, max_length, forbidden or fixed")
	}
	c := &Constraint{}
	var err error
	if c.Min, err = smallInt(rc.Min, "min"); err != nil {
		return nil, err
	}
	if c.Max, err = smallInt(rc.Max, "max"); err != nil {
		return nil, err
	}
	if c.MaxLength, err = smallInt(rc.MaxLength, "max_length"); err != nil {
		return nil, err
	}
	kinds := 0
	if rc.Values != nil {
		kinds++
	}
	if c.Min != nil || c.Max != nil {
		kinds++
	}
	if c.MaxLength != nil {
		kinds++
	}
	if rc.Forbidden != nil {
		if !*rc.Forbidden {
			return nil, errors.New("forbidden takes only true; leave it out otherwise")
		}
		c.Forbidden = true
	}
	hasFixed := len(bytes.TrimSpace(rc.Fixed)) > 0 && string(bytes.TrimSpace(rc.Fixed)) != "null"
	switch {
	case kinds == 0 && !c.Forbidden && !hasFixed:
		return nil, errors.New("needs at least one of values, min, max, max_length, forbidden or fixed")
	case c.Forbidden && (kinds > 0 || hasFixed):
		return nil, errors.New("forbidden stands alone")
	case hasFixed && kinds > 0:
		return nil, errors.New("fixed stands alone")
	}
	if c.Min != nil && c.Max != nil && *c.Min > *c.Max {
		return nil, errors.New("min is above max")
	}
	if c.MaxLength != nil && (*c.MaxLength < 1 || *c.MaxLength > grammar.MaxValueLength) {
		return nil, fmt.Errorf("max_length must be from 1 to %d", grammar.MaxValueLength)
	}
	if rc.Values != nil && (len(rc.Values) == 0 || len(rc.Values) > MaxConstraintValues) {
		return nil, fmt.Errorf("values must list from 1 to %d values", MaxConstraintValues)
	}
	for _, t := range ts {
		if t.spec.Target != "" {
			return nil, fmt.Errorf("%s carries the target; targets are limited by whitelists and scopes, not constraints", t.what)
		}
		if t.flag != nil && (t.flag.Forbidden != "" || t.flag.GatewayOnly) {
			return nil, fmt.Errorf("%s can never be given (the grammar forbids it or reserves it for the gateway)", t.what)
		}
		typ := t.spec.Type
		if rc.Values != nil && typ == pack.TypeBool {
			return nil, fmt.Errorf("values does not fit %s, a bool; use fixed or forbidden", t.what)
		}
		if (rc.Values != nil || hasFixed) && typ == pack.TypeJSON {
			// A json value is free-form (D49, D50): a rule may forbid it,
			// not compare or set its contents.
			return nil, fmt.Errorf("%s is a json value; a rule can only forbid it", t.what)
		}
		if (rc.Values != nil || hasFixed) && typ == pack.TypeFile {
			// D153: a file flag's value is the client's placeholder, never a
			// path or a value a rule could name.
			return nil, fmt.Errorf("%s is a file; a rule can only forbid it", t.what)
		}
		if (c.Min != nil || c.Max != nil) && typ != pack.TypeInt {
			return nil, fmt.Errorf("min and max fit only an int; %s is a %s", t.what, typ)
		}
		if c.MaxLength != nil && typ != pack.TypeString {
			return nil, fmt.Errorf("max_length fits only a string; %s is a %s", t.what, typ)
		}
		if c.Forbidden {
			if t.spec.DefaultFrom != "" {
				return nil, fmt.Errorf("%s is always filled from a hint, so forbidding it would refuse every call", t.what)
			}
			if (t.arg != nil && t.arg.Required) || (t.flag != nil && t.flag.Required) {
				return nil, fmt.Errorf("%s is required, so forbidding it would refuse every call", t.what)
			}
		}
	}
	// Values, fixed and fill must be values the parser itself accepts in
	// every command: a flag value as that flag's spec allows, an argument
	// value as a positional (never starting with a dash). They are stored in
	// the canonical form it gives.
	canonical := func(raw json.RawMessage, allowBool bool) (string, error) {
		text, err := valueText(raw, allowBool)
		if err != nil {
			return "", err
		}
		out := ""
		for i, t := range ts {
			var canon string
			if t.arg != nil {
				canon, err = grammar.CheckArgumentValue(t.arg, text)
			} else {
				canon, err = grammar.CheckFlagValue(t.flag, text)
			}
			if err != nil {
				return "", fmt.Errorf("%q does not fit %s: %v", text, t.what, err)
			}
			if i > 0 && canon != out {
				return "", fmt.Errorf("%q has different canonical forms in the commands the pattern covers", text)
			}
			out = canon
		}
		return out, nil
	}
	seen := map[string]bool{}
	for _, raw := range rc.Values {
		v, err := canonical(raw, false)
		if err != nil {
			return nil, fmt.Errorf("values: %v", err)
		}
		if seen[v] {
			return nil, fmt.Errorf("values lists %q twice", v)
		}
		seen[v] = true
		c.Values = append(c.Values, v)
	}
	if hasFixed {
		v, err := canonical(rc.Fixed, true)
		if err != nil {
			return nil, fmt.Errorf("fixed: %v", err)
		}
		for _, t := range ts {
			if t.flag != nil && t.flag.Required && t.flag.Type == pack.TypeBool && v != "true" {
				return nil, fmt.Errorf("%s is a required bool, so fixing it to %s would refuse every call", t.what, v)
			}
		}
		c.Fixed = &v
	}
	// What a bounded constraint does when the value is missing: refuse
	// unless the rule says to fill, and a fill must meet the constraint.
	hasAbsent := len(bytes.TrimSpace(rc.Absent)) > 0 && string(bytes.TrimSpace(rc.Absent)) != "null"
	switch {
	case hasAbsent && !c.bounded():
		return nil, errors.New("absent goes with values, min or max, not with fixed, forbidden or max_length alone")
	case c.bounded() && !hasAbsent:
		c.Absent = &Absent{}
	case hasAbsent:
		var word string
		if json.Unmarshal(rc.Absent, &word) == nil {
			if word != "refuse" {
				return nil, errors.New(`absent is "refuse" or {"fill": value}`)
			}
			c.Absent = &Absent{}
			break
		}
		var fill struct {
			Fill json.RawMessage `json:"fill"`
		}
		if err := strictDecode(rc.Absent, &fill); err != nil || len(bytes.TrimSpace(fill.Fill)) == 0 || string(bytes.TrimSpace(fill.Fill)) == "null" {
			return nil, errors.New(`absent is "refuse" or {"fill": value}`)
		}
		v, err := canonical(fill.Fill, false)
		if err != nil {
			return nil, fmt.Errorf("absent fill: %v", err)
		}
		if why := c.violation(v); why != "" {
			return nil, fmt.Errorf("absent fill %q does not meet the constraint: %s", v, why)
		}
		c.Absent = &Absent{Fill: &v}
	}
	return c, nil
}

// violation says how a value breaks the constraint's values, min, max or
// max_length, or "" when it meets them.
func (k *Constraint) violation(v string) string {
	if k.Values != nil && !containsString(k.Values, v) {
		return "it takes only " + strings.Join(k.Values, ", ")
	}
	if k.Min != nil || k.Max != nil {
		n, err := strconv.Atoi(v)
		if err != nil {
			return "it is not a whole number"
		}
		if k.Min != nil && n < *k.Min {
			return fmt.Sprintf("it is below the minimum %d", *k.Min)
		}
		if k.Max != nil && n > *k.Max {
			return fmt.Sprintf("it is above the maximum %d", *k.Max)
		}
	}
	if k.MaxLength != nil && utf8.RuneCountInString(v) > *k.MaxLength {
		return fmt.Sprintf("it is longer than %d characters", *k.MaxLength)
	}
	return ""
}

// bound describes what a bounded constraint requires, for the message when
// the value is missing: "at most 20", "from 2 to 9", "one of a, b".
func (k *Constraint) bound() string {
	var parts []string
	switch {
	case k.Min != nil && k.Max != nil:
		parts = append(parts, fmt.Sprintf("from %d to %d", *k.Min, *k.Max))
	case k.Min != nil:
		parts = append(parts, fmt.Sprintf("at least %d", *k.Min))
	case k.Max != nil:
		parts = append(parts, fmt.Sprintf("at most %d", *k.Max))
	}
	if k.Values != nil {
		parts = append(parts, "one of "+strings.Join(k.Values, ", "))
	}
	return strings.Join(parts, ", ")
}

// ParseConstraints decodes a rule's stored constraints. Anything that does
// not decode is an error, and the rule then denies.
func ParseConstraints(raw json.RawMessage) (*Constraints, error) {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 || string(t) == "{}" {
		return &Constraints{}, nil
	}
	c := &Constraints{}
	dec := json.NewDecoder(bytes.NewReader(t))
	dec.DisallowUnknownFields()
	if err := dec.Decode(c); err != nil {
		return nil, err
	}
	for _, m := range []map[string]*Constraint{c.Flags, c.Arguments} {
		for name, k := range m {
			if k == nil {
				return nil, fmt.Errorf("constraint %s is empty", name)
			}
		}
	}
	return c, nil
}

// RuleConstraints are the constraints of one matching allow rule.
type RuleConstraints struct {
	RuleID    string
	VersionID string
	Layer     string // the layer the rule was matched in (Decision.RuleLayer)
	C         *Constraints
	Err       error // the stored text did not decode
}

// ConstraintDenial says which rule's constraint refused a request.
type ConstraintDenial struct {
	RuleID, VersionID, Layer string
	Reason                   string // for the record and the caller; never quotes the value given
}

// ApplyConstraints checks a parsed request against the constraints of every
// matching allow rule, sets the values that rules fix, and rebuilds the
// backend argument list from the result, so the list the backend receives
// is what was checked. It returns nil when the request may go on.
func ApplyConstraints(cmd *pack.Command, req *grammar.Request, rules []RuleConstraints) *ConstraintDenial {
	deny := func(rc RuleConstraints, format string, a ...any) *ConstraintDenial {
		return &ConstraintDenial{RuleID: rc.RuleID, VersionID: rc.VersionID, Layer: rc.Layer,
			Reason: fmt.Sprintf("argument_constraint: "+format, a...) + fmt.Sprintf(" (rule %s)", rc.RuleID)}
	}
	has := false
	for _, rc := range rules {
		if rc.Err != nil {
			return deny(rc, "the rule's constraints cannot be read, so the request is denied")
		}
		if !rc.C.Empty() {
			has = true
		}
	}
	if !has {
		return nil
	}
	if cmd == nil {
		return deny(rules[0], "the command is not in the grammar")
	}
	if req.Values == nil {
		req.Values = map[string][]string{}
	}
	if req.Arguments == nil {
		req.Arguments = map[string]string{}
	}
	// Every name must exist in the matched command.
	for _, rc := range rules {
		for name := range rc.C.Flags {
			if cmd.FlagByLong(name) == nil {
				return deny(rc, "%s is not a flag of %s, so the constraint cannot be evaluated", name, cmd.Path)
			}
		}
		for name := range rc.C.Arguments {
			if cmd.ArgumentByName(name) == nil {
				return deny(rc, "argument %s is not an argument of %s, so the constraint cannot be evaluated", name, cmd.Path)
			}
		}
	}
	// Fixed values first: the caller may not give them, and two rules must
	// agree.
	type fixed struct {
		val string
		rc  RuleConstraints
	}
	fixedFlags, fixedArgs := map[string]fixed{}, map[string]fixed{}
	for _, rc := range rules {
		for _, name := range sortedKeys(rc.C.Flags) {
			k := rc.C.Flags[name]
			if k.Fixed == nil {
				continue
			}
			if prev, ok := fixedFlags[name]; ok && prev.val != *k.Fixed {
				return deny(rc, "rules fix %s to different values", name)
			}
			if req.GivenFlags[name] {
				return deny(rc, "%s is set by the gateway; leave it out", name)
			}
			fixedFlags[name] = fixed{*k.Fixed, rc}
		}
		for _, name := range sortedKeys(rc.C.Arguments) {
			k := rc.C.Arguments[name]
			if k.Fixed == nil {
				continue
			}
			if prev, ok := fixedArgs[name]; ok && prev.val != *k.Fixed {
				return deny(rc, "rules fix argument %s to different values", name)
			}
			if req.GivenArgs[name] {
				return deny(rc, "argument %s is set by the gateway; leave it out", name)
			}
			fixedArgs[name] = fixed{*k.Fixed, rc}
		}
	}
	for name, f := range fixedFlags {
		if fl := cmd.FlagByLong(name); fl.Type == pack.TypeBool && f.val == "false" {
			delete(req.Values, name)
			continue
		}
		req.Values[name] = []string{f.val}
	}
	for name, f := range fixedArgs {
		req.Arguments[name] = f.val
	}
	// Then names with no value at all under a bounded constraint (values,
	// min or max): any rule that refuses absence (the default) denies;
	// otherwise every such rule fills, they must agree, and the value is
	// added, to be checked below like any other.
	for _, isArg := range []bool{false, true} {
		of := func(rc RuleConstraints) map[string]*Constraint {
			if isArg {
				return rc.C.Arguments
			}
			return rc.C.Flags
		}
		names := map[string]bool{}
		for _, rc := range rules {
			for n := range of(rc) {
				names[n] = true
			}
		}
		for _, name := range sortedKeys(names) {
			what := name
			_, present := req.Arguments[name]
			if isArg {
				what = "argument " + name
			} else {
				present = len(req.Values[name]) > 0
			}
			if present {
				continue
			}
			for _, rc := range rules {
				if k := of(rc)[name]; k != nil && k.bounded() && (k.Absent == nil || k.Absent.Fill == nil) {
					return deny(rc, "policy requires %s, %s", what, k.bound())
				}
			}
			var fill *string
			for _, rc := range rules {
				k := of(rc)[name]
				if k == nil || !k.bounded() {
					continue
				}
				if fill != nil && *fill != *k.Absent.Fill {
					return deny(rc, "rules fill %s with different values", what)
				}
				fill = k.Absent.Fill
			}
			switch {
			case fill == nil:
			case isArg:
				req.Arguments[name] = *fill
			default:
				req.Values[name] = []string{*fill}
			}
		}
	}
	// Then every constraint against what the request now carries.
	for _, rc := range rules {
		for _, name := range sortedKeys(rc.C.Flags) {
			if d := check(rc.C.Flags[name], req.Values[name], name, rc, deny); d != nil {
				return d
			}
		}
		for _, name := range sortedKeys(rc.C.Arguments) {
			var vals []string
			if v, ok := req.Arguments[name]; ok {
				vals = []string{v}
			}
			if d := check(rc.C.Arguments[name], vals, "argument "+name, rc, deny); d != nil {
				return d
			}
		}
	}
	args, err := grammar.RebuildWith(cmd, req.Values, req.Arguments, req.Settings)
	if err != nil {
		return deny(rules[0], "the arguments could not be rebuilt: %v", err)
	}
	req.BackendArgs = args
	return nil
}

func check(k *Constraint, vals []string, what string, rc RuleConstraints, deny func(RuleConstraints, string, ...any) *ConstraintDenial) *ConstraintDenial {
	if k.Forbidden && len(vals) > 0 {
		return deny(rc, "%s may not be given", what)
	}
	if k.Fixed != nil && (len(vals) > 1 || (len(vals) == 1 && vals[0] != *k.Fixed)) {
		return deny(rc, "%s is set by the gateway", what)
	}
	for _, v := range vals {
		if k.Values != nil && !containsString(k.Values, v) {
			return deny(rc, "%s takes only %s", what, strings.Join(k.Values, ", "))
		}
		if k.Min != nil || k.Max != nil {
			n, err := strconv.Atoi(v)
			if err != nil {
				return deny(rc, "%s is not a whole number", what)
			}
			if k.Min != nil && n < *k.Min {
				return deny(rc, "%s is below the minimum %d", what, *k.Min)
			}
			if k.Max != nil && n > *k.Max {
				return deny(rc, "%s is above the maximum %d", what, *k.Max)
			}
		}
		if k.MaxLength != nil && utf8.RuneCountInString(v) > *k.MaxLength {
			return deny(rc, "%s is longer than %d characters", what, *k.MaxLength)
		}
	}
	return nil
}

func containsString(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// ConflictingFills reports a flag or argument that two rules of one policy
// fill with different values when absent, if their patterns cover a common
// command of the pack; "" when there is none. Such a rule is refused when
// written: the call could never satisfy both.
func ConflictingFills(pk *pack.Pack, patA string, a json.RawMessage, patB string, b json.RawMessage) string {
	ca, errA := ParseConstraints(a)
	cb, errB := ParseConstraints(b)
	if errA != nil || errB != nil || ca.Empty() || cb.Empty() {
		return ""
	}
	common := false
	// Both are allow rules (constraints are for allow rules only), so a
	// write is common only to rules that name it exactly (D146).
	for _, x := range allowCovered(pk, patA) {
		if MatchRule(storage.EffectAllow, patB, x.Path, x.Operation) {
			common = true
			break
		}
	}
	if !common {
		return ""
	}
	differ := func(m1, m2 map[string]*Constraint, label string) string {
		for _, name := range sortedKeys(m1) {
			k1, k2 := m1[name], m2[name]
			if k2 == nil || k1.Absent == nil || k2.Absent == nil || k1.Absent.Fill == nil || k2.Absent.Fill == nil {
				continue
			}
			if *k1.Absent.Fill != *k2.Absent.Fill {
				return label + name
			}
		}
		return ""
	}
	if n := differ(ca.Flags, cb.Flags, ""); n != "" {
		return n
	}
	return differ(ca.Arguments, cb.Arguments, "argument ")
}
