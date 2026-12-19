package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/SeanSobey/tool-gateway/internal/credential"
	"github.com/SeanSobey/tool-gateway/internal/state"
)

// The env-file mapping of tg connect (decisions D71 and D72):
// the person's own connect.yaml, in the client's state folder or where
// TG_CONNECT_CONFIG points, says which variable of which env file on their
// machine supplies a pack's secret, so tg connect can read it there instead
// of asking. It is the client's file: the core never reads it, packs never
// hold it, and tg never writes it.
//
//	schema: tg-connect/v0
//	env_files:
//	  team: {path: C:/Users/alex/secrets/team.env}
//	packs:
//	  glab:
//	    "*": {GITLAB_TOKEN: {file: team, key: GL_TOKEN}}
//	  gcx:
//	    uat: {GRAFANA_SERVICE_ACCOUNT_TOKEN: {file: team, key: GRAFANA_UAT}}
//
// Under a pack, an environment's id or label (D83: the label with case
// ignored), or "*" for every environment and for a pack without
// environments; the environment's own entry wins.
//
// An entry may also answer the questions a new connection asks: which login of a pack with
// several (choice, numbered as tg connect --plan shows them), the instance
// NAMEs of a login named per instance (names), and an optional variable
// to go without (the value skip instead of a mapping):
//
//	  notes:
//	    "*":
//	      choice: 1
//	      names: [SVC]
//	      DEMO_SVC_USERNAME: {file: team, key: SVC_USER}
//	      DEMO_SVC_PASSWORD: {file: team, key: SVC_PASSWORD}
//	  consul:
//	    "*": {CONSUL_HTTP_TOKEN: skip}
//
// Each is taken from the environment's own entry, else from "*". Their
// shapes are checked when the file is read; whether they fit the pack (a
// choice it has, NAMEs for a login named per instance, skip for an optional
// variable) is checked against the core's plan before anything changes.

const (
	// EnvConnectConfig overrides where connect.yaml is.
	EnvConnectConfig = "TG_CONNECT_CONFIG"
	// ConnectConfigFile is connect.yaml's name in the client's state folder.
	ConnectConfigFile = "connect.yaml"
	connectSchema     = "tg-connect/v0"
	// maxConnectFile caps connect.yaml and each env file it names.
	maxConnectFile = 1 << 20
)

var (
	secretVarRe = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)
	envKeyRe    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	fileNameRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
)

type connectConfig struct {
	Schema   string                                `yaml:"schema"`
	EnvFiles map[string]connectEnvFile             `yaml:"env_files"`
	Packs    map[string]map[string]connectEnvEntry `yaml:"packs"`
	// source is the file it was read from, for messages.
	source string
}

type connectEnvFile struct {
	Path string `yaml:"path"`
}

type connectEnvMapping struct {
	File string `yaml:"file"`
	Key  string `yaml:"key"`
	// Skip: the variable's value was skip, so an optional variable is gone
	// without; File and Key are then empty.
	Skip bool `yaml:"-"`
}

// connectEnvEntry is one environment's entry under a pack: its variables
// (by name, in capitals) and the answers it gives (choice, names).
type connectEnvEntry struct {
	Vars   map[string]connectEnvMapping
	Choice *int     // 1-based, as tg connect numbers the logins
	Names  []string // the instance NAMEs of a login named per instance
}

// skipValue is the value that goes without an optional variable.
const skipValue = "skip"

// UnmarshalYAML reads an entry: choice and names, and the variables, each
// a {file, key} mapping (no other field) or skip. A key that is neither is
// refused later, in check, as not a variable name.
func (e *connectEnvEntry) UnmarshalYAML(n *yaml.Node) error {
	var raw map[string]yaml.Node
	if err := n.Decode(&raw); err != nil {
		return err
	}
	e.Vars = map[string]connectEnvMapping{}
	for k, v := range raw {
		switch k {
		case "choice":
			var c int
			if v.Kind != yaml.ScalarNode || v.Tag != "!!int" || v.Decode(&c) != nil {
				return fmt.Errorf("line %d: choice must be a number (the login's number, as tg connect --plan shows it)", v.Line)
			}
			e.Choice = &c
		case "names":
			var names []string
			if v.Kind != yaml.SequenceNode || v.Decode(&names) != nil {
				return fmt.Errorf("line %d: names must be a list of instance NAMEs, such as [SVC]", v.Line)
			}
			e.Names = names
		default:
			if v.Kind == yaml.ScalarNode && v.Tag == "!!str" && v.Value == skipValue {
				e.Vars[k] = connectEnvMapping{Skip: true}
				continue
			}
			if v.Kind != yaml.MappingNode {
				return fmt.Errorf("line %d: %s must be {file: <name under env_files>, key: <its name in the env file>} or %s", v.Line, k, skipValue)
			}
			var m map[string]string
			if err := v.Decode(&m); err != nil {
				return fmt.Errorf("line %d: %s: %v", v.Line, k, err)
			}
			for f := range m {
				if f != "file" && f != "key" {
					return fmt.Errorf("line %d: %s: field %s not found: it takes file and key", v.Line, k, f)
				}
			}
			e.Vars[k] = connectEnvMapping{File: m["file"], Key: m["key"]}
		}
	}
	return nil
}

// connectConfigPath is where connect.yaml is, and whether it was named by
// TG_CONNECT_CONFIG (then it must exist).
func connectConfigPath() (string, bool, error) {
	if p := strings.TrimSpace(os.Getenv(EnvConnectConfig)); p != "" {
		if !filepath.IsAbs(p) {
			return "", true, fmt.Errorf("%s must be an absolute path", EnvConnectConfig)
		}
		return filepath.Clean(p), true, nil
	}
	dir, err := state.Dir()
	if err != nil {
		return "", false, err
	}
	return filepath.Join(dir, ConnectConfigFile), false, nil
}

// loadConnectConfig reads connect.yaml: nil, without an error, when there is
// none in the state folder. It must be a regular file of at most 1 MiB, in
// the shape above; anything else is refused, naming the rule.
func loadConnectConfig() (*connectConfig, error) {
	path, named, err := connectConfigPath()
	if err != nil {
		return nil, err
	}
	data, err := readSmallRegular(path)
	if errors.Is(err, os.ErrNotExist) && !named {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	cfg := &connectConfig{source: path}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(cfg); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	if err := cfg.check(); err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	return cfg, nil
}

// readSmallRegular reads a regular file (not a link, not a device) of at
// most maxConnectFile bytes.
func readSmallRegular(path string) ([]byte, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("not a regular file (a link, a folder or a device is refused)")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxConnectFile+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxConnectFile {
		return nil, fmt.Errorf("larger than %d bytes", maxConnectFile)
	}
	return data, nil
}

func (c *connectConfig) check() error {
	if c.Schema != connectSchema {
		return fmt.Errorf("schema must be %s", connectSchema)
	}
	for name, f := range c.EnvFiles {
		switch {
		case !fileNameRe.MatchString(name):
			return fmt.Errorf("env_files: %q is not a name (letters, digits, _ . -, at most 64)", name)
		case f.Path == "" || !filepath.IsAbs(filepath.FromSlash(f.Path)):
			return fmt.Errorf("env_files.%s.path must be an absolute path", name)
		}
	}
	for packID, envs := range c.Packs {
		for env, entry := range envs {
			at := fmt.Sprintf("packs.%s.%s", packID, env)
			if entry.Choice != nil && *entry.Choice < 1 {
				return fmt.Errorf("%s.choice must be 1 or more: the login's number, as tg connect --plan shows it", at)
			}
			if entry.Names != nil && len(entry.Names) == 0 {
				return fmt.Errorf("%s.names must name at least one instance", at)
			}
			seen := map[string]bool{}
			for _, n := range entry.Names {
				switch {
				case !secretVarRe.MatchString(n):
					return fmt.Errorf("%s.names: %q is not a NAME (capitals, digits and _)", at, printable(n))
				case seen[n]:
					return fmt.Errorf("%s.names: %s is given twice", at, n)
				}
				seen[n] = true
			}
			for v, m := range entry.Vars {
				where := fmt.Sprintf("%s.%s", at, v)
				switch {
				case !secretVarRe.MatchString(v):
					return fmt.Errorf("%s: %q is not a variable name (capitals, digits and _), choice or names", at, printable(v))
				case m.Skip:
				case m.File == "":
					return fmt.Errorf("%s.file is required: a name under env_files", where)
				case c.EnvFiles[m.File].Path == "":
					return fmt.Errorf("%s.file: %q is not under env_files", where, m.File)
				case !envKeyRe.MatchString(m.Key):
					return fmt.Errorf("%s.key must be the variable's name in the env file", where)
				}
			}
		}
	}
	return nil
}

// envSource is where one secret comes from in the mapping.
type envSource struct {
	Variable string // the reference's variable
	FileName string // the name under env_files
	Path     string // the env file
	Key      string // the variable's name in the env file
}

// sources lists, for a pack and environment, where each of vars comes
// from; vars the mapping does not name are left out. env is "" for a pack
// without environments.
func (c *connectConfig) sources(packID, env string, vars []string) []envSource {
	return c.sourcesFor(packID, "", env, vars)
}

// sourcesFor is sources for an environment the core resolved: its entry is
// the one under its id, else under its label, the label's case aside (D83).
func (c *connectConfig) sourcesFor(packID, envID, env string, vars []string) []envSource {
	if c == nil {
		return nil
	}
	var out []envSource
	for _, v := range vars {
		m, ok := c.variable(packID, envID, env, v)
		if !ok || m.Skip {
			continue
		}
		out = append(out, envSource{Variable: v, FileName: m.File, Path: filepath.Clean(filepath.FromSlash(c.EnvFiles[m.File].Path)), Key: m.Key})
	}
	return out
}

// variable is a variable's entry for an environment: its own entry's, else
// "*"'s.
func (c *connectConfig) variable(packID, envID, env, v string) (connectEnvMapping, bool) {
	if c == nil {
		return connectEnvMapping{}, false
	}
	envs := c.Packs[packID]
	if own := envEntry(envs, envID, env); own != nil {
		if m, ok := own.Vars[v]; ok {
			return m, true
		}
	}
	all, ok := envs["*"]
	if !ok {
		return connectEnvMapping{}, false
	}
	m, ok := all.Vars[v]
	return m, ok
}

// connectAnswers are the questions connect.yaml answers for a pack and
// environment: the login (choice, 1-based), the instance NAMEs, and the
// variables to go without (skip) or read from an env file (mapped).
type connectAnswers struct {
	choice *int
	names  []string
	skip   map[string]bool
	mapped map[string]bool
}

// answers are the answers for a pack and environment, each from the
// environment's own entry, else from "*".
func (c *connectConfig) answers(packID, envID, env string) connectAnswers {
	a := connectAnswers{skip: map[string]bool{}, mapped: map[string]bool{}}
	if c == nil {
		return a
	}
	envs := c.Packs[packID]
	own := envEntry(envs, envID, env)
	for _, e := range []*connectEnvEntry{own, ptrEntry(envs, "*")} {
		if e == nil {
			continue
		}
		if a.choice == nil {
			a.choice = e.Choice
		}
		if a.names == nil {
			a.names = e.Names
		}
		for v, m := range e.Vars {
			if a.skip[v] || a.mapped[v] {
				continue // the environment's own entry won
			}
			if m.Skip {
				a.skip[v] = true
			} else {
				a.mapped[v] = true
			}
		}
	}
	return a
}

// has reports whether connect.yaml answers any question for the pack.
func (c *connectConfig) has(packID string) bool {
	if c == nil {
		return false
	}
	for _, e := range c.Packs[packID] {
		if e.Choice != nil || e.Names != nil {
			return true
		}
		for _, m := range e.Vars {
			if m.Skip {
				return true
			}
		}
	}
	return false
}

// checkAnswers checks connect.yaml's answers for the run's pack and
// environment against the core's plan, before anything changes: a choice
// the pack has, NAMEs only for a login named per instance, skip only for an
// optional variable. Every mistake is refused, naming the file.
func (r *connectRun) checkAnswers(p *obPlan) error {
	if !r.cfg.has(r.packID) {
		return nil
	}
	a := r.cfg.answers(r.packID, planEnvID(p), r.envName(p))
	where := fmt.Sprintf("%s: packs.%s", r.cfg.source, r.packID)
	if a.choice != nil {
		switch {
		case len(p.Choices) == 0:
			return fmt.Errorf("%s: choice %d, but the pack %s has one login, not several to choose from", where, *a.choice, r.packID)
		case *a.choice > len(p.Choices):
			return fmt.Errorf("%s: choice %d is not one of the pack's logins (1 to %d; tg connect %s --plan lists them)", where, *a.choice, len(p.Choices), r.packID)
		}
	}
	if a.names != nil {
		perInstance := false
		for i, ch := range p.Choices {
			if a.choice != nil && i != *a.choice-1 {
				continue
			}
			for _, v := range ch.Variables {
				perInstance = perInstance || strings.Contains(v, "<NAME>")
			}
		}
		if !perInstance {
			return fmt.Errorf("%s: names, but the pack's login is not named per instance (no <NAME> in its variables)", where)
		}
	}
	var skip []string
	for v := range a.skip {
		skip = append(skip, v)
	}
	sort.Strings(skip)
	for _, v := range skip {
		optional := false
		for _, pv := range p.Variables {
			optional = optional || (pv.Name != nil && *pv.Name == v && !pv.Required)
		}
		if !optional {
			return fmt.Errorf("%s: %s: %s, but %s is not an optional variable of the pack: only an optional one can be gone without", where, v, skipValue, v)
		}
	}
	return nil
}

// planEnvID is the environment's id as the plan resolved it.
func planEnvID(p *obPlan) string {
	if p != nil && p.EnvironmentID != nil {
		return *p.EnvironmentID
	}
	return ""
}

func ptrEntry(envs map[string]connectEnvEntry, k string) *connectEnvEntry {
	if e, ok := envs[k]; ok {
		return &e
	}
	return nil
}

// envEntry is the entry for an environment: the key that is its id, else
// its label as written, else its label in another case (the first such key
// in sorted order). Nil when none is.
func envEntry(envs map[string]connectEnvEntry, id, label string) *connectEnvEntry {
	if id != "" {
		if e := ptrEntry(envs, id); e != nil {
			return e
		}
	}
	if label == "" {
		return nil
	}
	if e := ptrEntry(envs, label); e != nil {
		return e
	}
	keys := make([]string, 0, len(envs))
	for k := range envs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if k != "*" && strings.EqualFold(k, label) {
			return ptrEntry(envs, k)
		}
	}
	return nil
}

// readEnvSecrets reads the keys the sources name from one env file, and
// returns the values by variable. Only those keys are read; the file is
// read as the core reads an env file reference (credential.ReadEnvFile:
// NAME=value lines, a regular file of at most 1 MiB, each value checked as
// a secret), in its own folder, so a link to elsewhere is refused. No value
// is ever in an error.
func readEnvSecrets(path string, srcs []envSource) (map[string]string, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("the env file %s cannot be read: %w", path, errors.Unwrap(err))
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("the env file %s is not a regular file (a link, a folder or a device is refused)", path)
	}
	var keys []string
	for _, s := range srcs {
		keys = append(keys, s.Key)
	}
	sort.Strings(keys)
	keys = slices.Compact(keys)
	vals, err := credential.ReadEnvFile(path, []string{filepath.Dir(path)}, keys)
	if err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	out := map[string]string{}
	for _, s := range srcs {
		out[s.Variable] = vals[s.Key]
	}
	return out, nil
}
