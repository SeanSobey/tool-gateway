package main

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"github.com/SeanSobey/tool-gateway/internal/config"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/policy"
)

// The hosts file of tg connect --all (decisions D119 and D120): a team
// keeps it in its repository beside tg-policy.yaml, and it names
// each pack and environment to connect and its upstream host, in the order
// the run takes them. tg reads it strictly and never writes it; it holds no
// secret. setup is for a set-up script and its runbook: tg accepts any
// mapping there and does not read it.
//
// A pack and environment are listed once, but for a pack whose connection
// host is a target (host-target routing), which may be listed once per
// host, each with a name of its own (the default name, <pack>-<env>, would
// be the same for both). Of the shipped packs those are sqlcmd, psql and
// twg, and sqlcmd and psql have no onboarding block, so they are set up
// with tg admin connection add, not here.
//
//	schema: tg-hosts/v0
//	connections:
//	  - {pack: glab, host: gitlab.example.test}
//	  - {pack: sf, env: dev, host: login.example.test}
//	setup:
//	  npm_registry: https://npm.example.test

const hostsSchema = "tg-hosts/v0"

var (
	// hostsPackRe is a pack id, as config.yaml's packs take one.
	hostsPackRe = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	// hostsNameRe is a connection name, as the core checks one
	// (internal/admin, connectionNameRe).
	hostsNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

type hostsFile struct {
	Schema      string         `yaml:"schema"`
	Connections []hostsEntry   `yaml:"connections"`
	Setup       map[string]any `yaml:"setup"`
}

// hostsEntry is one pack in one environment. Env is empty for a pack
// without environments; Name is empty for the default name (<pack> or
// <pack>-<env>).
type hostsEntry struct {
	Pack string `yaml:"pack"`
	Env  string `yaml:"env"`
	Host string `yaml:"host"`
	Name string `yaml:"name"`
}

// repeats are the entries that list a pack and environment an earlier
// entry lists too (on another host; the loader refuses the same host), by
// index, each with the index of the first.
func (h *hostsFile) repeats() map[int]int {
	out := map[int]int{}
	for i, e := range h.Connections {
		for j := 0; j < i; j++ {
			o := h.Connections[j]
			if o.Pack == e.Pack && strings.EqualFold(o.Env, e.Env) {
				out[i] = j
				break
			}
		}
	}
	return out
}

// checkRepeats refuses a hosts file that lists a pack and environment more
// than once for a pack the core does not route by host (host-target
// routing): only a pack whose connection host is a target (sqlcmd, psql)
// may have several connections in one environment, one per host. hostRouted
// says, per pack id the core has loaded, whether it is one. It is checked
// before any entry runs.
func (h *hostsFile) checkRepeats(hostRouted map[string]bool) error {
	rep := h.repeats()
	idx := make([]int, 0, len(rep))
	for i := range rep {
		idx = append(idx, i)
	}
	slices.Sort(idx)
	for _, i := range idx {
		e, j := h.Connections[i], rep[i]
		routed, known := hostRouted[e.Pack]
		switch {
		case !known:
			return fmt.Errorf("connections[%d] (%s) repeats connections[%d]: pack %s is not loaded on this core, so whether it takes a connection per host cannot be told", i, e.label(), j, e.Pack)
		case !routed:
			return fmt.Errorf("connections[%d] (%s) repeats connections[%d]: pack %s takes one connection per environment (its host is not a target it routes by), so each environment is listed once", i, e.label(), j, e.Pack)
		}
	}
	return nil
}

// hostRoutedPacks asks the core which of its packs route by host: every
// loaded pack, true for one whose connection host is a target.
func (r *connectRun) hostRoutedPacks() (map[string]bool, error) {
	items, err := listAll[integrationJSON](r.c, tpath(r.t, "/integrations"), url.Values{}, 0)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, it := range items {
		out[it.Pack.ID] = it.Pack.HostTarget != nil && *it.Pack.HostTarget != ""
	}
	return out, nil
}

// label is the entry in a few words: the pack, and its environment.
func (e hostsEntry) label() string {
	if e.Env == "" {
		return e.Pack
	}
	return e.Pack + " in " + e.Env
}

// connName is the entry's connection name: name, else the core's default,
// <pack> or <pack>-<env> (an env given as an id defaults to the label's
// name on the core, which the file cannot know).
func (e hostsEntry) connName() string {
	switch {
	case e.Name != "":
		return e.Name
	case e.Env != "":
		return e.Pack + "-" + e.Env
	}
	return e.Pack
}

// loadHostsFile reads and checks a hosts file: a regular file of at most
// 1 MiB, one YAML document in the shape above, no unknown field, duplicate
// key, anchor, alias, merge key or tag, and no control or bidirectional
// character anywhere in the text (comments included), so the text a person
// reviews is the text read. Every entry is checked before anything runs.
func loadHostsFile(path string) (*hostsFile, error) {
	data, err := readSmallRegular(path)
	if err != nil {
		return nil, fmt.Errorf("the hosts file %s: %v", path, err)
	}
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("the hosts file %s: is not valid UTF-8", path)
	}
	if err := checkHostsText(data); err != nil {
		return nil, fmt.Errorf("the hosts file %s: %v", path, err)
	}
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, fmt.Errorf("the hosts file %s: %v", path, err)
	}
	if err := checkHostsNodes(&root); err != nil {
		return nil, fmt.Errorf("the hosts file %s: %v", path, err)
	}
	h := &hostsFile{}
	if err := pack.DecodeStrict("the hosts file "+path, data, h); err != nil {
		return nil, err
	}
	if err := h.check(); err != nil {
		return nil, fmt.Errorf("the hosts file %s: %v", path, err)
	}
	return h, nil
}

// checkHostsText refuses a lone carriage return and every character
// policy.BadText refuses (control characters, tabs included, the line and
// paragraph separators, bidirectional formatting and, from D151, every
// other invisible format character), anywhere in the text, but for one
// byte order mark at the very start (an encoding mark).
func checkHostsText(data []byte) error {
	text := string(data)
	line := 1
	for i, r := range text {
		switch {
		case r == '\n':
			line++
			continue
		case r == '\r' && i+1 < len(text) && text[i+1] == '\n':
			continue
		case i == 0 && r == policy.ByteOrderMark:
			continue // an encoding mark at the very start only (D151)
		}
		if why := policy.BadText(string(r)); why != "" {
			return fmt.Errorf("line %d %s (comments included)", line, why)
		}
	}
	return nil
}

// checkHostsNodes refuses YAML anchors, aliases, merge keys and explicit
// tags anywhere in the tree.
func checkHostsNodes(n *yaml.Node) error {
	switch {
	case n.Kind == yaml.AliasNode || n.Anchor != "":
		return fmt.Errorf("line %d: YAML anchors and aliases are not accepted", n.Line)
	case n.Style&yaml.TaggedStyle != 0:
		return fmt.Errorf("line %d: explicit YAML tags are not accepted", n.Line)
	case n.Kind == yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			if k := n.Content[i]; k.Tag == "!!merge" || k.Value == "<<" {
				return fmt.Errorf("line %d: YAML merge keys are not accepted", k.Line)
			}
		}
	}
	for _, c := range n.Content {
		if err := checkHostsNodes(c); err != nil {
			return err
		}
	}
	return nil
}

func (h *hostsFile) check() error {
	if h.Schema != hostsSchema {
		return fmt.Errorf("schema must be %s", hostsSchema)
	}
	if len(h.Connections) == 0 {
		return errors.New("connections must list at least one pack")
	}
	type key struct{ pack, env string }
	seen := map[key][]int{}
	names := map[string]int{}
	for i, e := range h.Connections {
		where := fmt.Sprintf("connections[%d]", i)
		switch {
		case e.Pack == "":
			return fmt.Errorf("%s: pack is required", where)
		case !hostsPackRe.MatchString(e.Pack):
			return fmt.Errorf("%s: pack %q is not a pack id (lower-case letters, digits and -)", where, e.Pack)
		case e.Host == "":
			return fmt.Errorf("%s (%s): host is required", where, e.Pack)
		case !config.HostRe.MatchString(e.Host):
			return fmt.Errorf("%s (%s): host %q must be a host name with an optional port, with no scheme or path", where, e.Pack, e.Host)
		case e.Name != "" && !hostsNameRe.MatchString(e.Name):
			return fmt.Errorf("%s (%s): name %q is not a connection name (1 to 64 letters, digits, dots, dashes or underscores)", where, e.Pack, e.Name)
		}
		if e.Env != "" {
			l, err := policy.CheckEnvironmentLabel(e.Env)
			if err != nil {
				return fmt.Errorf("%s (%s): env: %v", where, e.Pack, err)
			}
			if l != e.Env {
				return fmt.Errorf("%s (%s): env %q has spaces around it", where, e.Pack, e.Env)
			}
		}
		// An environment's label is the same label in any case (D83). A
		// pack and environment may be listed again only on another host
		// (host-target routing: a pack whose connection host is a target,
		// such as sqlcmd's server, has a connection per host); which packs
		// those are is the core's to say, so checkRepeats checks it before
		// anything runs. Host names are compared with case ignored.
		k := key{e.Pack, strings.ToLower(e.Env)}
		for _, j := range seen[k] {
			if strings.EqualFold(h.Connections[j].Host, e.Host) {
				return fmt.Errorf("%s (%s) repeats connections[%d] on the same host %s: each pack, environment and host is listed once", where, e.label(), j, e.Host)
			}
		}
		seen[k] = append(seen[k], i)
		// Connection names, given or the default, are compared with case
		// ignored.
		n := strings.ToLower(e.connName())
		if j, ok := names[n]; ok {
			return fmt.Errorf("%s (%s): its connection name %q is also connections[%d]'s (names are compared with case ignored; give name to tell them apart)",
				where, e.label(), e.connName(), j)
		}
		names[n] = i
	}
	return nil
}
