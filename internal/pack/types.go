// Package pack loads and validates integration packs: pack.yaml and the grammar
// files it names. The format is described in docs/pack-format.md (version 0).
//
// Loading is strict: an unknown field, a wrong schema value or a reference to
// something that does not exist is an error that names the file and the path of
// the offending field.
package pack

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Schema values accepted in version 0.
const (
	SchemaPack    = "tg-pack/v0"
	SchemaGrammar = "tg-grammar/v0"
	SchemaTests   = "tg-pack-tests/v0"
)

// Value types a flag or argument may have.
const (
	TypeBool   = "bool"
	TypeString = "string"
	TypeInt    = "int"
	TypeEnum   = "enum"
	TypeDate   = "date"
	// TypeJSON is one JSON value (an MCP tool argument of type object
	// or array), checked against the top-level type its json_schema
	// declares and nothing else (D50). It is always free_form.
	TypeJSON = "json"
	// TypeFile is a file instead of a value (D148, D153; Spec.File): the
	// caller names a file, the tg client reads or writes it under its own
	// compiled table, and the core receives only a placeholder (tg-file:<n>,
	// tg-out:<n>), for which it puts a path in the run's own folder.
	TypeFile = "file"
)

// Types lists every value type.
var Types = []string{TypeBool, TypeString, TypeInt, TypeEnum, TypeDate, TypeJSON, TypeFile}

// Adapter kinds.
const (
	AdapterCLI = "cli"
	AdapterMCP = "mcp"
)

// Transports an MCP server may speak. Legacy HTTP with SSE is not
// supported.
const (
	TransportStdio = "stdio"
	TransportHTTP  = "http"
)

// GatewayEnvEmptyConfig is the one kind of environment.gateway: an empty
// config file ("{}") in the run's own working folder.
const GatewayEnvEmptyConfig = "empty_config"

// GatewayValueWorkFolder is the one value of a flag's gateway_value: the
// gateway sets the flag to the call's own work folder.
const GatewayValueWorkFolder = "work_folder"

// Formats lists the named value checks a grammar may use in `format`. The
// grammar package implements each of them.
var Formats = []string{"project-path", "group-path",
	"sf-username", "sf-id", "sf-sobject", "sf-api-version",
	"atlassian-site", "jira-issue", "jira-issue-key", "jira-project", "confluence-id", "confluence-space",
	"grafana-uid", "rundeck-project", "guid", "teams-channel-id",
	"hostname", "mssql-database", "pg-database",
	"git-ref", "repo-path", "consul-datacenter", "consul-name",
	"project-path-write", "gitlab-label", "gitlab-username",
	"mr-ref",
	"utc-timestamp"}

// MaxContentBytes caps a content value (D149, Spec.Content) in bytes of
// UTF-8, after CRLF becomes LF, whatever its max_bytes says. A content value
// is the one place a value may be longer than the parser's limit for every
// other value (grammar.MaxValueLength, 4096 bytes); this keeps it bounded,
// so a rebuilt command line stays inside what Windows passes on with room
// for its escaping.
const MaxContentBytes = 8192

// Risks a write command may carry (D146): a write is high or critical.
var WriteRisks = []string{"high", "critical"}

// Hints lists the context hints a client may send. A grammar may refer to them
// in `target.from` and `default_from` as `hint:<name>`.
var Hints = []string{"git_remote", "git_branch"}

// Operations lists the accepted values of a command's `operation`.
var Operations = []string{"read", "write", "execute", "deploy"}

// Risks lists the accepted values of a command's `risk`.
var Risks = []string{"low", "medium", "high", "critical"}

// Pack is one integration, loaded from packs/<id>/pack.yaml together with its
// grammar files.
type Pack struct {
	Schema     string       `yaml:"schema"`
	ID         string       `yaml:"id"`
	Title      string       `yaml:"title"`
	Adapter    string       `yaml:"adapter"`
	Command    string       `yaml:"command"`
	Executable *Executable  `yaml:"executable"`
	Server     *Server      `yaml:"server"`
	Targets    []TargetKind `yaml:"targets"`
	Connection Connection   `yaml:"connection"`
	// Container, when set, says the pack is not available in a core that
	// runs in a container (docker mode): its connections are refused
	// there, with the reason given (m365, whose sign-in cannot be supplied
	// to a container, D63).
	Container   *Container   `yaml:"container"`
	Environment Environment  `yaml:"environment"`
	Limits      Limits       `yaml:"limits"`
	Grammars    []GrammarRef `yaml:"grammars"`
	Tests       []string     `yaml:"tests"`
	// Onboarding is the data the guided set-up of a connection reads
	// (decision D71): what to create, which variables to
	// ask for, a read that checks the connection, where whitelist choices
	// come from and which reads to enable. Optional; data only.
	Onboarding *Onboarding `yaml:"onboarding"`

	// Dir is the pack's folder. It is set by the loader, not read from YAML.
	Dir string `yaml:"-"`
	// File is the path of pack.yaml. It is set by the loader.
	File string `yaml:"-"`
}

// Executable says how to find a CLI backend and read its version.
type Executable struct {
	Windows string       `yaml:"windows"`
	Linux   string       `yaml:"linux"`
	Version VersionProbe `yaml:"version"`
	// Script, per platform, says that the program found on PATH is only a
	// wrapper (npm's sf.cmd) and the gateway starts the CLI's own entry
	// script with an interpreter instead, as an argument list: no shell
	// ever reads the arguments (decision D55).
	Script ScriptByPlatform `yaml:"script"`
	// Java (decision D61) says the CLI is a Java program: the
	// program found on PATH (rd.bat, rd) is only a wrapper that says where
	// the CLI is installed, and the gateway starts the JDK's java, which
	// config.yaml names (runtimes.java), as java -cp <jars> <main class>
	// <arguments>. Not with Script.
	Java *JavaLaunch `yaml:"java"`
	// ANSICommandLine (decision D102) says the program reads its
	// command line through an ANSI main on Windows (psql.exe, a C program;
	// java.exe for rd): Windows converts the command line to the code page
	// with best-fit mapping, so a full-width backslash (U+FF3C) arrives as
	// "\" and a full-width quote (U+FF02) as a quote that splits the
	// argument. The parser then refuses every character above U+007F in
	// every value of the pack (Spec.ASCIIOnly). Go and Node programs read
	// the wide command line and need no mark.
	ANSICommandLine bool `yaml:"ansi_command_line"`
}

// JavaLaunch is the Java launch form (D61). The wrapper must sit in a folder
// named WrapperDir (rd's bin); that folder's parent is the install folder,
// and ClassPath, relative to it, is the folder whose .jar files make the
// class path (rd's lib), listed by the core in a stable order. MainClass is
// the class java starts.
type JavaLaunch struct {
	WrapperDir string `yaml:"wrapper_dir"`
	ClassPath  string `yaml:"class_path"`
	MainClass  string `yaml:"main_class"`
}

// JavaEnvironment lists the variables that would add JVM switches or class
// path entries, or pick another JDK: a pack with a Java launch form may not
// set or pass them, and the core never gives them to java (D61).
var JavaEnvironment = []string{"JAVA_TOOL_OPTIONS", "_JAVA_OPTIONS", "JDK_JAVA_OPTIONS", "CLASSPATH", "JAVA_HOME"}

// ScriptByPlatform holds the entry script, if any, for each platform.
type ScriptByPlatform struct {
	Windows *Script `yaml:"windows"`
	Linux   *Script `yaml:"linux"`
}

// Script is how to start a CLI through its entry script: Interpreter (a
// program name) run with Path, then the backend's arguments, and nothing
// else: an interpreter takes no switches of its own, because a
// switch can load or run code.
// The interpreter is taken from the wrapper's own folder when it is there,
// else from the core's PATH; Path is relative to the wrapper's folder and
// must exist when the core starts, or the pack cannot run.
type Script struct {
	Interpreter string `yaml:"interpreter"`
	// Args is read only so that a pack that still gives interpreter
	// switches is refused with a clear message; it is never used.
	Args []string `yaml:"args"`
	Path string   `yaml:"path"`
}

// VersionProbe is how the gateway reads a CLI's version: run it with Args and
// take the first capture group of Pattern from its output.
type VersionProbe struct {
	Args    []string `yaml:"args"`
	Pattern string   `yaml:"pattern"`
	// ProbeSeconds is how long the probe may take before it is stopped and
	// the version is unknown: 0 (the default, DefaultProbeSeconds) or 1 to
	// MaxProbeSeconds. A CLI started through node whose cold start is slow
	// (sf) sets more. The probe runs in the background at start, so a longer
	// limit never delays the core's start; a request that needs the
	// version waits for it.
	ProbeSeconds int `yaml:"probe_seconds"`
}

// DefaultProbeSeconds and MaxProbeSeconds bound a version probe
// (VersionProbe.ProbeSeconds).
const (
	DefaultProbeSeconds = 15
	MaxProbeSeconds     = 120
)

// Limit is the probe's time limit: ProbeSeconds, or def when the pack sets
// none.
func (v VersionProbe) Limit(def time.Duration) time.Duration {
	if v.ProbeSeconds > 0 {
		return time.Duration(v.ProbeSeconds) * time.Second
	}
	return def
}

// Server says how to start an MCP backend. The gateway starts one
// process per connection, on demand, with an argument list and no shell:
// Command (a program name, found in the server's install folder, else on
// the core's PATH), then Script (a file inside the install folder, made
// absolute), then Args. The install folder and the installed version come
// from config.yaml (mcp_servers) in local mode.
type Server struct {
	Command   string   `yaml:"command"`
	Script    string   `yaml:"script"`
	Args      []string `yaml:"args"`
	Transport string   `yaml:"transport"`
	// HTTP is for transport http: the variable that tells the server the
	// loopback port to listen on, and the endpoint's path.
	HTTP *ServerHTTP `yaml:"http"`
	// Name, when set, is the serverInfo.name the server must report in its
	// initialize answer; a server that reports another name is stopped and
	// refused, so a connection never talks to the wrong server.
	Name string `yaml:"name"`
	// StartSeconds bounds the start and the initialize handshake;
	// IdleSeconds is how long a server may sit unused before the core
	// stops it. Each has a default when 0.
	StartSeconds int `yaml:"start_seconds"`
	IdleSeconds  int `yaml:"idle_seconds"`
}

// ServerHTTP is how the gateway reaches a server that speaks streamable
// HTTP: it picks a free loopback port and passes it in PortEnv, then posts
// to http://127.0.0.1:<port><Path>.
type ServerHTTP struct {
	PortEnv string `yaml:"port_env"`
	Path    string `yaml:"path"`
}

// TargetKind is a kind of thing a command can act on, such as a repository.
//
// Parent, when set, makes this a secondary kind nested inside another kind
// of the pack (decision D56): a Jira project or a Confluence space
// inside an Atlassian site. The parent is a primary kind (it has no parent
// itself), so targets nest two levels at most. A secondary kind belongs to
// its parent's environment and declares none of its own.
//
// Format, for a secondary kind only, names the format of the keys a
// whitelist entry of the kind holds (twg's page: confluence-id, D153). A
// secondary entry's exact key must pass the format of the value every
// source of the kind names; the declared format is one of them, so a kind
// that no command names yet (a page, before the Confluence writes) can still
// take exact entries, and a source of the kind must name values of that
// format (ValueFormat).
type TargetKind struct {
	Kind            string `yaml:"kind"`
	Description     string `yaml:"description"`
	HasEnvironments bool   `yaml:"has_environments"`
	Parent          string `yaml:"parent"`
	Format          string `yaml:"format"`
}

// ValueFormat is the format of the secondary target a value of the given
// format names (D56): an issue key (jira-issue, jira-issue-key) names a
// jira-project key; a value of any other format names a value of that
// format.
func ValueFormat(format string) string {
	switch format {
	case "jira-issue", "jira-issue-key":
		return "jira-project"
	}
	return format
}

// Container is what a pack says about running in a container. The
// one field, Refused, is the reason the pack is not available there; a
// pack without the block is.
type Container struct {
	Refused string `yaml:"refused"`
}

// ContainerRefusal is the reason the pack is not available in a core that
// runs in a container, or "" when it is.
func (p *Pack) ContainerRefusal() string {
	if p.Container == nil {
		return ""
	}
	return p.Container.Refused
}

// Connection says how a connection's address and credential reach the backend.
//
// Settings (decision D140) are the per-connection choices a tenant
// administrator may make, each a closed list of values with a default: a
// grammar's added flag names one (added_flags[].setting), and the gateway
// adds that flag, as --long=<value>, to every rebuilt list of a connection
// whose value is not the default. A connection's settings are refused when
// written unless each names a declared setting and one of its values. The
// caller can never give the flag (it is an added flag).
type Connection struct {
	Host       ConnectionHost       `yaml:"host"`
	Credential Credential           `yaml:"credential"`
	Settings   []*ConnectionSetting `yaml:"settings"`
}

// ConnectionSetting is one setting a connection of the pack may carry
// (D140): its name (the key in the connection's settings object), what it
// does, its values and the value a connection without it has. The default
// adds no flag.
type ConnectionSetting struct {
	Name        string   `yaml:"name" json:"name"`
	Description string   `yaml:"description" json:"description"`
	Values      []string `yaml:"values" json:"values"`
	Default     string   `yaml:"default" json:"default"`
}

// ConnectionSetting returns the pack's setting with the given name, or nil.
func (p *Pack) ConnectionSetting(name string) *ConnectionSetting {
	for _, s := range p.Connection.Settings {
		if s != nil && s.Name == name {
			return s
		}
	}
	return nil
}

// HostRouted reports whether the pack's connection host is a target
// (connection.host.target): a tenant may then have several active
// connections of the pack in one environment, each on its own host, and a
// command runs on the one whose host it names (host-target routing).
func (p *Pack) HostRouted() bool {
	return p != nil && p.Connection.Host.Target != ""
}

// SettingFlags reads a connection's stored settings (a JSON object) and
// returns the values that add a flag: each declared setting whose value is
// not its default, by name. A key the pack does not declare, a value that
// is not a string, or one that is not among the setting's values is an
// error; the admin API refuses them when they are written, so one here was
// stored some other way.
func (p *Pack) SettingFlags(raw []byte) (map[string]string, error) {
	vals, err := p.CheckSettings(raw)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for name, v := range vals {
		if s := p.ConnectionSetting(name); s != nil && v != s.Default {
			out[name] = v
		}
	}
	return out, nil
}

// CheckSettings checks a connection's settings object against the pack's
// declared settings and returns its values by name. Empty input is no
// settings.
func (p *Pack) CheckSettings(raw []byte) (map[string]string, error) {
	out := map[string]string{}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return out, nil
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, fmt.Errorf("settings must be a JSON object")
	}
	names := make([]string, 0, len(obj))
	for k := range obj {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		s := p.ConnectionSetting(k)
		if s == nil {
			var known []string
			for _, d := range p.Connection.Settings {
				if d != nil {
					known = append(known, d.Name)
				}
			}
			if len(known) == 0 {
				return nil, fmt.Errorf("pack %s takes no connection settings; %q is not one", p.ID, printableName(k))
			}
			return nil, fmt.Errorf("pack %s has no connection setting %q; its settings are: %s", p.ID, printableName(k), strings.Join(known, ", "))
		}
		v, ok := obj[k].(string)
		if !ok || !slices.Contains(s.Values, v) {
			return nil, fmt.Errorf("setting %s takes one of %s", s.Name, strings.Join(s.Values, ", "))
		}
		out[k] = v
	}
	return out, nil
}

// printableName quotes a name from outside for a message, cut to 64
// characters, with every character that is not a plain printable one
// replaced by ?.
func printableName(s string) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n == 64 {
			b.WriteString("...")
			break
		}
		if r < 0x20 || r > 0x7e {
			r = '?'
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}

// ConnectionHost names the variable that carries the upstream address.
//
// Scheme, when set (https or http), makes the value a URL: the gateway
// sets the variable to <scheme>://<upstream>, for a server that takes a URL
// and would fall back to a built-in host without one. A pack with Env set
// never starts an MCP server for a connection without an upstream address.
//
// Target, when set (twg), names the primary target kind the
// connection's upstream address is: a command whose target of that kind is
// another value (case aside) is denied, so the target the whitelist checked
// and the host the backend is pointed at are one (twg's --site and
// TWG_SITE).
type ConnectionHost struct {
	Env    string `yaml:"env"`
	Scheme string `yaml:"scheme"`
	Target string `yaml:"target"`
}

// Credential says what to set in local mode (Host) and in Docker and hosted
// modes (Isolated).
//
// Variables and VariablePatterns (MCP packs, and CLI packs for a backend with
// no personal login such as rd and gcx) name
// the variables a connection's credential reference may put into the
// backend's environment: each exact name in Variables is required (the
// backend does not start without it), and a name matching a pattern is
// optional. Any other name is refused, when the connection is written and
// when the backend starts. A CLI pack that declares none keeps the
// developer's own login (the host provider only).
//
// OneOf replaces Variables and VariablePatterns when a backend takes
// one of several logins (gcx: basic auth or a token; a pack with
// per-instance patterns: a user and password or an API key per instance): a reference supplies exactly one of the
// sets, the whole of it, and nothing from another (OneOfProblem).
//
// OptionalVariables (D126) are exact names a reference may supply and need
// not: consul's CONSUL_HTTP_TOKEN, which a Consul without ACLs does not
// ask for. A pack whose credential variables are all optional
// (RequiresNoCredential) may have connections that supply none, in every
// mode, docker mode included; the backend then gets none of them.
type Credential struct {
	Host              map[string]string  `yaml:"host"`
	Isolated          IsolatedCredential `yaml:"isolated"`
	Variables         []string           `yaml:"variables"`
	OptionalVariables []string           `yaml:"optional_variables"`
	VariablePatterns  []VariablePattern  `yaml:"variable_patterns"`
	OneOf             []CredentialSet    `yaml:"one_of"`
}

// CredentialSet is one of the sets a reference may supply (Credential.OneOf).
// Its exact names are all required; its patterns go together by the part
// between prefix and suffix: a name of one pattern needs the name with the
// same part for every other pattern of the set (DEMO_SVC_USERNAME needs
// DEMO_SVC_PASSWORD).
type CredentialSet struct {
	Variables        []string          `yaml:"variables"`
	VariablePatterns []VariablePattern `yaml:"variable_patterns"`
}

// VariablePattern matches a variable name by its start and its end, both
// required, so a pattern can never match every name.
type VariablePattern struct {
	Prefix string `yaml:"prefix"`
	Suffix string `yaml:"suffix"`
}

// match reports whether name is longer than the pattern's prefix and suffix
// together and starts and ends with them, and returns the part between.
func (vp VariablePattern) match(name string) (string, bool) {
	if len(name) > len(vp.Prefix)+len(vp.Suffix) && strings.HasPrefix(name, vp.Prefix) && strings.HasSuffix(name, vp.Suffix) {
		return name[len(vp.Prefix) : len(name)-len(vp.Suffix)], true
	}
	return "", false
}

// has reports whether the set allows name: one of its exact names, or a
// name one of its patterns matches.
func (s CredentialSet) has(name string) bool {
	if slices.Contains(s.Variables, name) {
		return true
	}
	for _, vp := range s.VariablePatterns {
		if _, ok := vp.match(name); ok {
			return true
		}
	}
	return false
}

// describe names the set for a message: its exact names, and its patterns
// as DEMO_<NAME>_PASSWORD, joined with "and".
func (s CredentialSet) describe() string {
	parts := append([]string(nil), s.Variables...)
	for _, vp := range s.VariablePatterns {
		parts = append(parts, vp.Prefix+"<NAME>"+vp.Suffix)
	}
	return strings.Join(parts, " and ")
}

// CredentialVariable reports whether a credential reference may supply the
// named variable to this pack's server: an exact name of Variables or
// OptionalVariables, a name longer than a pattern's prefix and suffix
// together that starts and ends with them, or a name one of the OneOf sets
// allows.
func (p *Pack) CredentialVariable(name string) bool {
	cr := p.Connection.Credential
	if (CredentialSet{Variables: cr.Variables, VariablePatterns: cr.VariablePatterns}).has(name) || slices.Contains(cr.OptionalVariables, name) {
		return true
	}
	for _, s := range cr.OneOf {
		if s.has(name) {
			return true
		}
	}
	return false
}

// CredentialNames lists every exact credential variable name of the pack:
// Variables, OptionalVariables and the exact names of every OneOf set.
func (p *Pack) CredentialNames() []string {
	out := append(append([]string(nil), p.Connection.Credential.Variables...), p.Connection.Credential.OptionalVariables...)
	for _, s := range p.Connection.Credential.OneOf {
		out = append(out, s.Variables...)
	}
	return out
}

// CredentialNeeds names what a connection's credential reference must
// supply, for a message: the required variables, or the OneOf sets as
// "one of: A and B; or C".
func (p *Pack) CredentialNeeds() string {
	cr := p.Connection.Credential
	if len(cr.OneOf) > 0 {
		var sets []string
		for _, s := range cr.OneOf {
			sets = append(sets, s.describe())
		}
		return "one of: " + strings.Join(sets, "; or ")
	}
	if len(cr.Variables) == 0 && len(cr.OptionalVariables) > 0 {
		return strings.Join(cr.OptionalVariables, ", ") + " (optional)"
	}
	return strings.Join(cr.Variables, ", ")
}

// NeedsCredential reports whether a connection of the pack must name a
// credential reference that supplies something: the pack requires
// variables by name, or one of its OneOf sets.
func (p *Pack) NeedsCredential() bool {
	return len(p.Connection.Credential.Variables) > 0 || len(p.Connection.Credential.OneOf) > 0
}

// RequiresNoCredential reports whether every credential variable of the
// pack is optional (D126): it declares optional_variables and requires
// nothing (no variables, no one_of sets; patterns are optional too). A
// connection of such a pack may then supply no secret in any mode, docker
// mode included, where every other connection must name a reference the
// developer supplies.
func (p *Pack) RequiresNoCredential() bool {
	cr := p.Connection.Credential
	return len(cr.OptionalVariables) > 0 && len(cr.Variables) == 0 && len(cr.OneOf) == 0
}

// OneOfProblem says why the variables a reference supplies do not make one
// of the pack's OneOf sets, or "" when they do (or the pack has none):
// every name must belong to a set, all of them to the same set (never
// both), some set must be named (never neither), and that set must be
// whole: every exact name, and for each name of a pattern the name with the
// same part for every other pattern of the set. It names variables, never
// values.
func (p *Pack) OneOfProblem(names []string) string {
	sets := p.Connection.Credential.OneOf
	if len(sets) == 0 {
		return ""
	}
	chosen := -1
	for _, n := range names {
		in := -1
		for i, s := range sets {
			if s.has(n) {
				in = i
				break
			}
		}
		switch {
		case in < 0:
			return fmt.Sprintf("it supplies %s, which pack %s does not take (it takes %s)", n, p.ID, p.CredentialNeeds())
		case chosen >= 0 && in != chosen:
			return fmt.Sprintf("it supplies variables of two sets (%s, and %s); pack %s takes %s, never more than one set", sets[chosen].describe(), sets[in].describe(), p.ID, p.CredentialNeeds())
		}
		chosen = in
	}
	if chosen < 0 {
		return fmt.Sprintf("it supplies none of what pack %s takes, %s", p.ID, p.CredentialNeeds())
	}
	s := sets[chosen]
	var missing []string
	for _, v := range s.Variables {
		if !slices.Contains(names, v) {
			missing = append(missing, v)
		}
	}
	for _, n := range names {
		for _, vp := range s.VariablePatterns {
			part, ok := vp.match(n)
			if !ok {
				continue
			}
			for _, other := range s.VariablePatterns {
				if want := other.Prefix + part + other.Suffix; !slices.Contains(names, want) && !slices.Contains(missing, want) {
					missing = append(missing, want)
				}
			}
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return fmt.Sprintf("it supplies part of the set %s and lacks %s", s.describe(), strings.Join(missing, ", "))
	}
	return ""
}

// IsolatedCredential names the config folder and secret variables used in
// Docker and hosted modes.
//
// OptionalEnv names variables the reference may also supply beside
// SecretEnv (twg's TWG_USER, for a classic token). Set names
// variables set on every run in those modes and never in local mode (sf's
// SF_USE_GENERIC_UNIX_KEYCHAIN). Import is a login import the core
// runs once per connection and secret, instead of putting a secret into
// every run (sf's auth URL).
type IsolatedCredential struct {
	ConfigDirEnv string            `yaml:"config_dir_env"`
	SecretEnv    string            `yaml:"secret_env"`
	OptionalEnv  []string          `yaml:"optional_env"`
	Set          map[string]string `yaml:"set"`
	Import       *CredentialImport `yaml:"import"`
}

// CredentialImport is a login import (data only): in docker mode the
// core runs the pack's own program with Args (after its entry script, if
// any), in the connection's environment and config folder, with the
// variable Secret of the connection's credential reference written to its
// standard input and nowhere else: never an argument, a file or the
// environment. It runs before a connection's first run, and again whenever
// the secret's stamp changes.
type CredentialImport struct {
	Secret         string   `yaml:"secret"`
	Args           []string `yaml:"args"`
	TimeoutSeconds int      `yaml:"timeout_seconds"`
}

// Bounds of a login import's time limit, in seconds.
const (
	DefaultImportSeconds = 120
	MaxImportSeconds     = 600
)

// Timeout is the import's time limit.
func (ci *CredentialImport) Timeout() time.Duration {
	if ci.TimeoutSeconds > 0 {
		return time.Duration(ci.TimeoutSeconds) * time.Second
	}
	return DefaultImportSeconds * time.Second
}

// Environment is what a backend's environment holds beyond the fixed base
// list: variables set on every run, variables passed through from the core's
// own environment, the programs it must find on PATH, and settings written
// into an isolated config folder.
type Environment struct {
	Set map[string]string `yaml:"set"`
	// Pass names variables copied from the core's own environment when they
	// are set there. PATH may not be named: Path decides it.
	Pass []string `yaml:"pass"`
	// Path names programs the backend must find by name, such as node for a
	// CLI started through a wrapper script. The backend's PATH holds only
	// the folders where these were found on the core's PATH when the core
	// started; with none, the backend gets no PATH at all.
	Path []string `yaml:"path"`
	// Never names variables that choose the backend's target or carry a
	// credential (SF_TARGET_ORG, TWG_SITE, GITLAB_TOKEN). set and pass may
	// not name them, nor the variables the gateway fills itself
	// (connection.host.env and the isolated credential variables).
	Never []string `yaml:"never"`
	// IsolatedConfig holds settings written, in docker mode, into the file
	// IsolatedConfigFile names inside the connection's config folder (glab's telemetry: "false" in config.yml).
	IsolatedConfig     map[string]string `yaml:"isolated_config"`
	IsolatedConfigFile string            `yaml:"isolated_config_file"`
	// Gateway names variables the gateway itself sets on every run, to a
	// value of the kind given. The one kind
	// is empty_config: the core writes "{}" into a file inside the run's own
	// working folder and sets the variable to its path, so the backend reads
	// that config file and no other (gcx's GCX_CONFIG).
	Gateway map[string]string `yaml:"gateway"`
}

// Limits are the time, output and concurrency limits for a backend.
type Limits struct {
	TimeoutSeconds int `yaml:"timeout_seconds"`
	MaxOutputBytes int `yaml:"max_output_bytes"`
	Concurrency    int `yaml:"concurrency"`
}

// GrammarRef names a grammar file and the backend versions it covers. Grammar
// is filled by the loader.
type GrammarRef struct {
	File     string `yaml:"file"`
	Versions string `yaml:"versions"`

	Grammar *Grammar `yaml:"-"`
}

// Grammar is the allow-list of commands for one range of backend versions.
type Grammar struct {
	Schema   string `yaml:"schema"`
	Pack     string `yaml:"pack"`
	Versions string `yaml:"versions"`
	// AtFiles says that the backend's own parser reads an argument that
	// starts with "@" as the name of a local file whose contents it uses
	// instead (picocli's argument files in rd, m365's option values from
	// a file). The gateway then refuses every value, flag, argument or
	// hint, that starts with "@", free-form ones included: such a value
	// would make the backend read a file the caller chose.
	AtFiles bool `yaml:"at_files"`
	// FlagStyle says how the backend's own parser reads its flags (D125).
	// Empty is the GNU style: long names --name, short names -x. single_dash
	// is Go's flag package (consul and other Go CLIs): every name is long and
	// written with one dash (-http-addr), --name is read as the same flag,
	// and there are no short names, bundles or positional arguments. The
	// grammar's long names are then written -name, which is also how the
	// rebuilt list gives them to the backend.
	FlagStyle   string           `yaml:"flag_style"`
	SharedFlags map[string]*Flag `yaml:"shared_flags"`
	Commands    []*Command       `yaml:"commands"`

	// File is the grammar file's path. It is set by the loader.
	File string `yaml:"-"`
	// Targets are the target kinds of the pack, copied by the loader.
	Targets []TargetKind `yaml:"-"`
	// Adapter is the pack's adapter kind, copied by the loader.
	Adapter string `yaml:"-"`
	// ASCIIOnly is the pack's executable.ansi_command_line (D102), copied
	// by the loader; it sets Spec.ASCIIOnly on every flag and argument.
	ASCIIOnly bool `yaml:"-"`
	// Settings are the pack's connection settings (D140), copied by the
	// loader, so the parser can check a setting value it is given.
	Settings []*ConnectionSetting `yaml:"-"`
}

// Command is one accepted command.
type Command struct {
	Path               string      `yaml:"path"`
	Summary            string      `yaml:"summary"`
	Operation          string      `yaml:"operation"`
	Risk               string      `yaml:"risk"`
	Target             Target      `yaml:"target"`
	Arguments          []*Argument `yaml:"arguments"`
	Use                []string    `yaml:"use"`
	Flags              []*Flag     `yaml:"flags"`
	ExposesCredentials bool        `yaml:"exposes_credentials"`
	NeedsLocalFiles    bool        `yaml:"needs_local_files"`
	CacheSeconds       int         `yaml:"cache_seconds"`
	// FreeForm marks a command one of whose flags or arguments carries a
	// free-form input (a query) that the gateway passes on without looking
	// inside (D49, D50). Enabling it allows any such input the backend's
	// login can run against a whitelisted target. It must be true exactly
	// when one of the command's flags or arguments is marked free_form.
	FreeForm bool `yaml:"free_form"`
	// Tool is the MCP tool the command calls (required in MCP packs,
	// refused in CLI packs): the server's own name for it, such as
	// demo_search, while Path holds tg's command words (search).
	Tool string `yaml:"tool"`
	// FlagsOnly (SQL packs, following D97) marks a command the caller types
	// with no command words, and whose rebuilt backend list holds none: tg
	// sqlcmd -S <server> -d <db> -Q <query>. Its Path still names it for
	// policy, logs and help, but a typed word never matches it. It takes no
	// positional arguments, and it needs an added or required flag, so its
	// rebuilt list always starts with a flag (sqlcmd reads a first word as a
	// subcommand, psql as a database name). A grammar holds one at most.
	FlagsOnly bool `yaml:"flags_only"`
	// AddedFlags (decision D101) are flags with fixed values the
	// gateway puts into every rebuilt list of the command, right after the
	// command words, in the order listed (sqlcmd's
	// --disable-variable-substitution and --application-intent ReadOnly).
	// The caller can never give one: its names are refused (forbidden_flag),
	// and no flag of the command may share them. A flag that would undo one
	// (psql's --password beside --no-password) is listed as forbidden.
	AddedFlags []*AddedFlag `yaml:"added_flags"`
	// Backend (decision D138) is a fixed backend template: the
	// rebuilt list is the template's words, then one endpoint built from
	// its fixed segments and the command's own typed values, each
	// percent-encoded once, and nothing else (glab's repo tree, repo file
	// and repo search-code run glab api --method GET <endpoint>). The
	// caller's flags and arguments only fill its placeholders. CLI packs
	// only; see docs/pack-format.md section 14.
	Backend *BackendTemplate `yaml:"backend"`
	// Result (D146, D149; CLI writes only) says how the core reads what a
	// write made from its output: the one URL it prints on success, from
	// which the execution's result_ref and result_url are taken, and the
	// read the gateway names when a run is stopped before it finished. See
	// docs/pack-format.md section 16.
	Result *Result `yaml:"result"`

	// AllFlags is the command's flags in rebuild order: the shared flags named
	// in Use, in listed order, then Flags. It is set by the loader.
	AllFlags []*Flag `yaml:"-"`
}

// Target says whether a command must have a target and where it comes from.
//
// Secondary, in a pack with nested target kinds, says which secondary kind
// the command acts in inside its primary target (a Jira project inside the
// site) and where its value comes from. Every command whose primary target
// is of a kind that has secondary kinds must declare one, even when it can
// never name one (empty From): the gateway then knows the command acts in
// a project or space it cannot see, and a project or space whitelist
// refuses it unless it holds "*" for the site.
type Target struct {
	Required  bool             `yaml:"required"`
	From      []string         `yaml:"from"`
	Secondary *SecondaryTarget `yaml:"secondary"`
}

// SecondaryTarget is the secondary target of a command: its kind, whether
// the command must name one, and the flag and argument sources that name
// it (flag:<name> or argument:<name>; never a hint). Every source that has
// a value must name the same target; see docs/pack-format.md section 4.1.
type SecondaryTarget struct {
	Kind     string   `yaml:"kind"`
	Required bool     `yaml:"required"`
	From     []string `yaml:"from"`
}

// AddedFlag is one flag the gateway adds to a command's rebuilt list (D101):
// its long name, optionally its short name (so a caller who types either is
// told the gateway sets it), and its value. With no value the flag is
// passed bare, as a true bool is; with one, as --long value.
//
// Setting (D140), instead of a value, names one of the pack's connection
// settings (connection.settings): the flag is added, as --long=<value>,
// only for a connection whose value of that setting is not the default,
// and the value is the connection's. Its names are refused from the caller
// like any added flag's, whatever the connection's value.
//
// From (D146), instead of a value, names one of the command's own flags (by
// its reference name, as target.from does: the shared_flags key, or the
// long name without its dashes) or arguments: the flag is added with that
// value as the parser checked it (glab mr create's --head from repo, so the
// head project is the checked target and never one glab works out from its
// working folder). The value is never taken from the caller in any other
// way: the flag's names are refused like any added flag's. A request in
// which the named value is absent is refused.
type AddedFlag struct {
	Long    string `yaml:"long" json:"long"`
	Short   string `yaml:"short" json:"short,omitempty"`
	Value   string `yaml:"value" json:"value,omitempty"`
	Setting string `yaml:"setting" json:"setting,omitempty"`
	From    string `yaml:"from" json:"from,omitempty"`
}

// Text is the flag as it is added: the long name, then its value if any;
// for a flag from a connection setting, --long=<setting>; for one from a
// value of the command, --long <name>.
func (a *AddedFlag) Text() string {
	switch {
	case a.Setting != "":
		return a.Long + "=<" + a.Setting + ">"
	case a.From != "":
		return a.Long + " <" + a.From + ">"
	case a.Value == "":
		return a.Long
	}
	return a.Long + " " + a.Value
}

// AddedFlag returns the command's added flag with the given long or short
// name (with its dashes), or nil.
func (c *Command) AddedFlag(name string) *AddedFlag {
	for _, a := range c.AddedFlags {
		if a != nil && name != "" && (a.Long == name || a.Short == name) {
			return a
		}
	}
	return nil
}

// BackendTemplate is a command's fixed backend template (D138). The rebuilt
// argument list is Args, word for word, then one element, the endpoint: the
// Endpoint segments joined with "/", then, when any parameter has a value,
// "?" and the Query parameters that have one, in order, as name=value joined
// with "&". A segment or parameter value is fixed text, or a placeholder
// "{name}" that names one of the command's own flags (by its reference
// name: the shared_flags key, or the long name without its dashes) or
// arguments; a placeholder's value is percent-encoded once, every byte but
// A-Z, a-z, 0-9, "-", ".", "_" and "~", so a value can never add a segment,
// a parameter or a character the backend would read itself (glab api's
// ":fullpath" placeholders, a "://" that makes the endpoint a URL). A
// parameter whose value is absent, or a bool that is false, is left out.
type BackendTemplate struct {
	Args     []string         `yaml:"args" json:"args"`
	Endpoint []string         `yaml:"endpoint" json:"endpoint"`
	Query    []*TemplateParam `yaml:"query" json:"query,omitempty"`
}

// TemplateParam is one query parameter of a backend template: its name, and
// its value, fixed text or a placeholder.
type TemplateParam struct {
	Name  string `yaml:"name" json:"name"`
	Value string `yaml:"value" json:"value"`
}

// Result is a write command's result block (D146, D149, pack-format.md
// section 16).
type Result struct {
	// StdoutURL is the path of the one https URL the command prints on
	// standard output when it succeeds, as a template:
	// "/{repo}/-/merge_requests/{id}". {id} is the new object's number (1 to
	// 10 digits) and stands exactly once; every other placeholder is a
	// value of the command by reference name, as added_flags[].from names
	// one.
	StdoutURL string `yaml:"stdout_url"`
	// Ref is the template of the execution's result_ref, with the same
	// placeholders: "{repo}!{id}" gives group/project!42.
	Ref string `yaml:"ref"`
	// CheckWith, optional, is a read command of the same grammar (its
	// path, "mr list") the gateway names when a run of the write is stopped
	// before it finished (a timeout, or the caller went away), since the
	// object may exist; with none the message names no command.
	CheckWith string `yaml:"check_with"`
}

// ResultPart is one piece of a result template: fixed text, or the name of
// a placeholder ("id", or a value of the command).
type ResultPart struct {
	Text string
	Name string
}

// ResultIDName is the placeholder of the new object's number in a result
// template.
const ResultIDName = "id"

// ResultParts splits a result template into fixed text and placeholders
// ({name}). ok is false when a brace is not part of a placeholder of one or
// more letters, digits, dashes or underscores.
func ResultParts(tmpl string) (parts []ResultPart, ok bool) {
	for tmpl != "" {
		i := strings.IndexAny(tmpl, "{}")
		if i < 0 {
			parts = append(parts, ResultPart{Text: tmpl})
			break
		}
		if tmpl[i] == '}' {
			return nil, false
		}
		if i > 0 {
			parts = append(parts, ResultPart{Text: tmpl[:i]})
		}
		end := strings.IndexByte(tmpl[i:], '}')
		if end < 0 {
			return nil, false
		}
		name := tmpl[i+1 : i+end]
		if !resultNameRe.MatchString(name) {
			return nil, false
		}
		parts = append(parts, ResultPart{Name: name})
		tmpl = tmpl[i+end+1:]
	}
	return parts, true
}

var resultNameRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

// TemplatePlaceholder returns the name a template element "{name}" holds,
// and false for fixed text.
func TemplatePlaceholder(s string) (string, bool) {
	if len(s) > 2 && strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") {
		return s[1 : len(s)-1], true
	}
	return "", false
}

// TemplateValue returns the flag (by reference name) or the argument a
// template placeholder names; nil, nil when it names neither.
func (c *Command) TemplateValue(name string) (*Flag, *Argument) {
	return c.FlagByName(name), c.ArgumentByName(name)
}

// Text is the template as it runs, with each placeholder shown as <name>,
// for help: "api --method GET projects/<repo>/repository/tree?ref=<ref>".
// Parameters with no value are left out of what runs.
func (t *BackendTemplate) Text() string {
	show := func(s string) string {
		if n, ok := TemplatePlaceholder(s); ok {
			return "<" + n + ">"
		}
		return s
	}
	var segs []string
	for _, s := range t.Endpoint {
		segs = append(segs, show(s))
	}
	endpoint := strings.Join(segs, "/")
	var params []string
	for _, q := range t.Query {
		if q != nil {
			params = append(params, q.Name+"="+show(q.Value))
		}
	}
	if len(params) > 0 {
		endpoint += "?" + strings.Join(params, "&")
	}
	return strings.Join(append(append([]string(nil), t.Args...), endpoint), " ")
}

// SettingAllows reports whether v is one of the values of the pack's
// connection setting name (D140), as the loader copied them into the
// grammar.
func (g *Grammar) SettingAllows(name, v string) bool {
	for _, s := range g.Settings {
		if s != nil && s.Name == name {
			return slices.Contains(s.Values, v)
		}
	}
	return false
}

// FlagStyleSingleDash is the one value of a grammar's flag_style (D125): Go
// flag package style, every name long and written with one dash.
const FlagStyleSingleDash = "single_dash"

// SingleDash reports whether the grammar's flags are written with one dash
// (flag_style: single_dash, D125).
func (g *Grammar) SingleDash() bool {
	return g != nil && g.FlagStyle == FlagStyleSingleDash
}

// FlagPrefix is how the grammar's long flag names start: "-" in a
// single-dash grammar (D125), else "--".
func (g *Grammar) FlagPrefix() string {
	if g.SingleDash() {
		return "-"
	}
	return "--"
}

// FlagsOnlyCommand returns the grammar's flags-only command, or nil.
func (g *Grammar) FlagsOnlyCommand() *Command {
	for _, c := range g.Commands {
		if c != nil && c.FlagsOnly {
			return c
		}
	}
	return nil
}

// SecondaryKind is the secondary target kind the command acts in, or "".
func (c *Command) SecondaryKind() string {
	if c.Target.Secondary == nil {
		return ""
	}
	return c.Target.Secondary.Kind
}

// Spec holds the value checks shared by flags and arguments.
type Spec struct {
	Type        string   `yaml:"type"`
	Values      []string `yaml:"values"`
	Min         *int     `yaml:"min"`
	Max         *int     `yaml:"max"`
	MaxLength   *int     `yaml:"max_length"`
	Format      string   `yaml:"format"`
	Target      string   `yaml:"target"`
	DefaultFrom string   `yaml:"default_from"`
	// FreeForm marks a string the gateway passes on without looking inside
	// it (a query: D49, D50). The parser checks it like any other string, so
	// it can never become a flag.
	FreeForm bool `yaml:"free_form"`
	// JSONSchema is what a json value is checked against: types only.
	JSONSchema *JSONSchema `yaml:"json_schema"`
	// RefusedStart (SQL packs, following D97) lists what a free-form string
	// value may not start with, after leading spaces: prefixes, and whole
	// first words (a word ends at the first character that is not a
	// letter, digit or underscore), both compared without regard to case. It keeps a backend's own commands
	// out of a query (psql's \ meta-commands, sqlcmd's:!! and EXIT).
	RefusedStart *RefusedStart `yaml:"refused_start"`
	// Content (D149) marks a string flag whose value is text for people to
	// read, such as a merge request's description, and holds its rules
	// (ContentRules). Never a target, a format, a default or free_form;
	// never a positional value.
	Content *ContentRules `yaml:"content"`
	// File (D148, D153) holds a file flag's rules (type file): which way the
	// file goes, its kinds and its size limit. Never a positional, a target,
	// a format, a default, free_form, repeatable or gateway_only.
	File *FileRules `yaml:"file"`

	// NoAtPrefix is set by the loader on every flag and argument of a
	// grammar with at_files: a value that starts with "@" is refused.
	NoAtPrefix bool `yaml:"-"`
	// ASCIIOnly is set by the loader on every flag and argument of a pack
	// whose executable reads an ANSI command line (D102): a value holding
	// any character above U+007F is refused.
	ASCIIOnly bool `yaml:"-"`
}

// ContentRules are a content value's rules (D149, Spec.Content). The value
// may hold line feeds and tabs: a CRLF becomes LF, and a lone CR, every
// other control character and every bidirectional formatting character
// (D95) are refused. It is bounded by MaxBytes instead of the parser's limit
// for every other value, and the parsed request marks it, so the log can
// keep a placeholder and a digest instead of the text.
type ContentRules struct {
	// MaxBytes is the value's limit in bytes of UTF-8, after CRLF becomes
	// LF: required, 1 to MaxContentBytes.
	MaxBytes int `yaml:"max_bytes" json:"max_bytes"`
	// RefusedLineStart lists what no line of the value may start with,
	// after the line's leading white space (spaces, tabs and other Unicode
	// spaces) and invisible format characters, compared without regard to
	// case: GitLab's quick actions ("/") in a description.
	RefusedLineStart []string `yaml:"refused_line_start" json:"refused_line_start,omitempty"`
	// RefusedValues lists whole values the value may not be, compared
	// without regard to case: "-", which glab reads as "open an editor".
	RefusedValues []string `yaml:"refused_values" json:"refused_values,omitempty"`
}

// FileRules are a file flag's rules (D148, D153, Spec.File; pack-format.md
// section 16). Pack data only declares the flag: which flags the client may
// read or write is the client's own compiled table, never the pack's
// (threat model C14).
type FileRules struct {
	// Direction is "in" (the backend reads the file: a body to send) or
	// "out" (the backend writes it: a result to bring back).
	Direction string `yaml:"direction" json:"direction"`
	// Kinds are the kinds of file the flag takes: a subset of text and json
	// for "in"; of text, json and html for "out" (xfer.KindsFor).
	Kinds []string `yaml:"kinds" json:"kinds"`
	// MaxBytes is the file's limit in bytes: 1 to xfer.MaxFileBytes (2 MiB).
	MaxBytes int `yaml:"max_bytes" json:"max_bytes"`
}

// RefusedStart is what a free-form value may not start with (Spec's
// RefusedStart): Prefixes, and first Words.
type RefusedStart struct {
	Prefixes []string `yaml:"prefixes" json:"prefixes,omitempty"`
	Words    []string `yaml:"words" json:"words,omitempty"`
}

// JSONSchema is the part of a JSON schema a json value is checked against:
// its top-level type, and nothing else (D50: the gateway checks the
// value's type, not its contents).
type JSONSchema struct {
	Type JSONTypes `yaml:"type" json:"type,omitempty"`
}

// JSONTypes is a JSON schema type: one name, or a list of names.
type JSONTypes []string

// UnmarshalYAML reads one type name or a list of them.
func (t *JSONTypes) UnmarshalYAML(n *yaml.Node) error {
	switch n.Kind {
	case yaml.ScalarNode:
		*t = JSONTypes{n.Value}
		return nil
	case yaml.SequenceNode:
		var list []string
		if err := n.Decode(&list); err != nil {
			return err
		}
		*t = list
		return nil
	}
	return fmt.Errorf("line %d: a json_schema type is a name or a list of names", n.Line)
}

// JSONTypeNames lists the type names a json_schema may use.
var JSONTypeNames = []string{"object", "array", "string", "number", "integer", "boolean", "null"}

// MaxFlagCount is the highest max_count a grammar may give a repeatable
// flag (D152).
const MaxFlagCount = 100

// Flag is one flag of a command.
type Flag struct {
	Long       string `yaml:"long"`
	Short      string `yaml:"short"`
	Repeatable bool   `yaml:"repeatable"`
	// MaxCount (D152), on a repeatable flag, is how many times the caller
	// may give it at most (2 to MaxFlagCount; 0 is no cap): one more is
	// refused before anything runs (repeated_flag), naming the flag and the
	// cap. glab mr create's --assignee and --reviewer take 5, --label 20.
	MaxCount    int    `yaml:"max_count"`
	GatewayOnly bool   `yaml:"gateway_only"`
	Forbidden   string `yaml:"forbidden"`
	// Required makes the caller give the flag: a command without it is
	// missing_argument, and a required bool flag must be true. It forces a
	// bounding option the backend would otherwise treat as optional, such
	// as m365's teams team list --joined. It is checked again
	// when the backend arguments are rebuilt after argument constraints.
	Required bool `yaml:"required"`
	// Property is the MCP tool property the flag fills (MCP packs);
	// empty means the long name without its dashes. A tool's property
	// names keep their own spelling (doc_id, projectId) and the flag keeps
	// tg's (--doc-id, --project-id).
	Property string `yaml:"property"`
	// GatewayValue, on a gateway_only flag of an MCP pack, is what the
	// gateway sets it to on every call: work_folder, the call's own
	// work folder, which the gateway creates before the call and removes
	// after it.
	GatewayValue string `yaml:"gateway_value"`
	// SideEffectFree (D153, W4) marks a write's bool flag that makes the
	// backend change nothing (twg confluence content update --dry-run): a
	// request that gives it is exempt from approval, and its execution row
	// says dry_run. It still needs the write class, the enable, a rule and
	// the whitelist. Only a write's flag may carry it (D159: never an
	// execute's), and it is in schema_hash. A pack sets it only once a
	// person has confirmed against a sandbox that the run creates nothing.
	SideEffectFree bool `yaml:"side_effect_free"`
	Spec           `yaml:",inline"`

	// Name is how `target.from` refers to the flag: the shared_flags key for a
	// shared flag, or the long name without its dashes. Set by the loader.
	Name string `yaml:"-"`
}

// Argument is one positional argument of a command.
type Argument struct {
	Name     string `yaml:"name"`
	Required bool   `yaml:"required"`
	Spec     `yaml:",inline"`
}

// Grammar returns the grammar the gateway uses for this pack.
// Version selection is not built yet, so a pack must have exactly one grammar.
func (p *Pack) Grammar() (*Grammar, error) {
	if len(p.Grammars) != 1 || p.Grammars[0].Grammar == nil {
		return nil, &Error{File: p.File, Path: "grammars", Msg: "a pack needs exactly one grammar for now; version selection is not built yet"}
	}
	return p.Grammars[0].Grammar, nil
}

// TargetKind returns the pack's target kind with the given name, or nil.
func (p *Pack) TargetKind(kind string) *TargetKind {
	for i := range p.Targets {
		if p.Targets[i].Kind == kind {
			return &p.Targets[i]
		}
	}
	return nil
}

// ParentKind returns the parent kind of a target kind of the pack: "" for a
// primary kind or a kind the pack does not declare.
func (p *Pack) ParentKind(kind string) string {
	if t := p.TargetKind(kind); t != nil {
		return t.Parent
	}
	return ""
}

// FindCommand returns the command with the given path, or nil.
func (g *Grammar) FindCommand(path string) *Command {
	for _, c := range g.Commands {
		if c.Path == path {
			return c
		}
	}
	return nil
}

// PropertyName is the MCP tool property a flag fills: Property, else the
// long name without its dashes.
func (f *Flag) PropertyName() string {
	if f.Property != "" {
		return f.Property
	}
	return strings.TrimPrefix(f.Long, "--")
}

// FlagByLong returns the command's flag with the given long name (with its
// dashes), or nil.
func (c *Command) FlagByLong(long string) *Flag {
	for _, f := range c.AllFlags {
		if f.Long == long {
			return f
		}
	}
	return nil
}

// FlagByShort returns the command's flag with the given short name (with its
// dash), or nil.
func (c *Command) FlagByShort(short string) *Flag {
	for _, f := range c.AllFlags {
		if f.Short != "" && f.Short == short {
			return f
		}
	}
	return nil
}

// FlagByName returns the command's flag with the given reference name, or nil.
func (c *Command) FlagByName(name string) *Flag {
	for _, f := range c.AllFlags {
		if f.Name == name {
			return f
		}
	}
	return nil
}

// ArgumentByName returns the command's argument with the given name, or nil.
func (c *Command) ArgumentByName(name string) *Argument {
	for _, a := range c.Arguments {
		if a.Name == name {
			return a
		}
	}
	return nil
}
