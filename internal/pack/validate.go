package pack

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/SeanSobey/tool-gateway/internal/xfer"
)

var (
	idRe        = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	kindRe      = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)
	envRe       = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)
	wordRe      = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	sharedKeyRe = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	argNameRe   = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	// A long flag name starts with a lower-case letter or digit; it may hold capitals after that, because m365 names
	// its options in camel case (--teamId) and the rebuilt argument list
	// must use the backend's own name. Flags match exactly, case included.
	longRe  = regexp.MustCompile(`^--[a-z0-9][A-Za-z0-9-]*$`)
	shortRe = regexp.MustCompile(`^-[A-Za-z0-9]$`)
	// In a single-dash grammar (D125) a long name is written with one dash,
	// as Go's flag package documents it (-http-addr); a one-letter name is
	// a long name too (-x).
	singleDashRe = regexp.MustCompile(`^-[a-z0-9][A-Za-z0-9-]*$`)
	rangeRe      = regexp.MustCompile(`^(?:>=|<=|>|<|=)?\d+\.\d+\.\d+(?: (?:>=|<=|>|<|=)?\d+\.\d+\.\d+)*$`)
	exeRe        = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	// A Java class name (D61): dot-separated identifiers, ASCII only.
	mainClassRe  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)*$`)
	folderNameRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)
)

// checker collects the problems found in one file.
type checker struct {
	file string
	errs []error
}

func (c *checker) add(path, format string, args ...any) {
	c.errs = append(c.errs, &Error{File: c.file, Path: path, Msg: fmt.Sprintf(format, args...)})
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

func (c *checker) oneOf(path, v string, list []string) {
	if !contains(list, v) {
		c.add(path, "%q is not one of %s", v, strings.Join(list, ", "))
	}
}

func (c *checker) pack(p *Pack) {
	if p.Schema != SchemaPack {
		c.add("schema", "must be %q, found %q", SchemaPack, p.Schema)
	}
	if !idRe.MatchString(p.ID) {
		c.add("id", "%q must be lower-case letters, digits and dashes", p.ID)
	} else if p.ID != filepath.Base(p.Dir) {
		c.add("id", "%q must match the pack's folder name %q", p.ID, filepath.Base(p.Dir))
	}
	if !idRe.MatchString(p.Command) {
		c.add("command", "%q must be one lower-case word", p.Command)
	} else if contains(Reserved, p.Command) {
		c.add("command", "%q is reserved by tg", p.Command)
	}

	switch p.Adapter {
	case "cli":
		if p.Executable == nil {
			c.add("executable", "is required for adapter cli")
		}
		if p.Server != nil {
			c.add("server", "is only for adapter mcp")
		}
	case "mcp":
		if p.Server == nil {
			c.add("server", "is required for adapter mcp")
		}
		if p.Executable != nil {
			c.add("executable", "is only for adapter cli")
		}
	default:
		c.add("adapter", "%q is not one of cli, mcp", p.Adapter)
	}
	if e := p.Executable; e != nil {
		if !exeRe.MatchString(e.Windows) {
			c.add("executable.windows", "must be a file name, found %q", e.Windows)
		}
		if !exeRe.MatchString(e.Linux) {
			c.add("executable.linux", "must be a file name, found %q", e.Linux)
		}
		if len(e.Version.Args) == 0 {
			c.add("executable.version.args", "is required")
		}
		if s := e.Version.ProbeSeconds; s < 0 || s > MaxProbeSeconds {
			c.add("executable.version.probe_seconds", "%d is out of range: 0 (the default, %d) or 1 to %d", s, DefaultProbeSeconds, MaxProbeSeconds)
		}
		for name, sc := range map[string]*Script{"windows": e.Script.Windows, "linux": e.Script.Linux} {
			if sc == nil {
				continue
			}
			path := "executable.script." + name
			if !exeRe.MatchString(sc.Interpreter) || sc.Interpreter == "." || sc.Interpreter == ".." {
				c.add(path+".interpreter", "%q must be a program name, with no folder", sc.Interpreter)
			}
			if sc.Path == "" || !filepath.IsLocal(filepath.FromSlash(sc.Path)) || strings.Contains(sc.Path, `\`) {
				c.add(path+".path", "%q must be a relative path inside the wrapper's folder, with forward slashes", sc.Path)
			}
			if sc.Args != nil {
				c.add(path+".args", "an interpreter takes no switches of its own: the gateway starts it with the entry script and the request's arguments only; remove args")
			}
		}
		if j := e.Java; j != nil {
			if e.Script.Windows != nil || e.Script.Linux != nil {
				c.add("executable.java", "a pack is started either through an entry script or through Java, not both")
			}
			if !folderNameRe.MatchString(j.WrapperDir) {
				c.add("executable.java.wrapper_dir", "%q must be one folder name: the folder the wrapper sits in", j.WrapperDir)
			}
			if j.ClassPath == "" || !filepath.IsLocal(filepath.FromSlash(j.ClassPath)) || strings.Contains(j.ClassPath, `\`) || strings.ContainsAny(j.ClassPath, ":;*") {
				c.add("executable.java.class_path", "%q must be a relative folder inside the install folder, with forward slashes and no wildcard", j.ClassPath)
			}
			if len(j.MainClass) > 255 || !mainClassRe.MatchString(j.MainClass) {
				c.add("executable.java.main_class", "%q is not a Java class name (dot-separated identifiers of letters, digits and _)", j.MainClass)
			}
		}
		// D102: the arguments the pack itself gives a program that reads an
		// ANSI command line are ASCII, as every value a caller gives it is.
		if e.ANSICommandLine {
			for i, a := range e.Version.Args {
				c.ascii(fmt.Sprintf("executable.version.args[%d]", i), a)
			}
			if imp := p.Connection.Credential.Isolated.Import; imp != nil {
				for i, a := range imp.Args {
					c.ascii(fmt.Sprintf("connection.credential.isolated.import.args[%d]", i), a)
				}
			}
			if o := p.Onboarding; o != nil && o.HostImport != nil {
				for i, a := range o.HostImport.Args {
					c.ascii(fmt.Sprintf("onboarding.host_import.args[%d]", i), a)
				}
			}
		}
		if re, err := regexp.Compile(e.Version.Pattern); err != nil {
			c.add("executable.version.pattern", "is not a valid pattern: %v", err)
		} else if re.NumSubexp() < 1 {
			c.add("executable.version.pattern", "must have a capture group for the version")
		}
	}
	if s := p.Server; s != nil {
		c.server(s)
	}
	// Not available in a container: a reason is required, one line
	// of plain text, because it is what the caller is told.
	if p.Container != nil {
		r := p.Container.Refused
		switch {
		case strings.TrimSpace(r) == "":
			c.add("container.refused", "gives the reason the pack is not available in a container; it is required when container is set")
		case len(r) > 300 || strings.ContainsFunc(r, func(x rune) bool { return x < 0x20 || x == 0x7f }):
			c.add("container.refused", "must be one line of at most 300 characters")
		}
	}
	// Credential variables: MCP packs, and CLI packs whose backend
	// has no personal login (a D52 case), with the
	// same rules.
	c.credentialVariables(p)
	switch p.Connection.Host.Scheme {
	case "":
	case "https", "http":
		if p.Connection.Host.Env == "" {
			c.add("connection.host.scheme", "needs connection.host.env, the variable the URL goes into")
		}
	default:
		c.add("connection.host.scheme", "%q is not https or http", p.Connection.Host.Scheme)
	}

	kinds := map[string]bool{}
	for i, t := range p.Targets {
		path := fmt.Sprintf("targets[%d].kind", i)
		if !kindRe.MatchString(t.Kind) {
			c.add(path, "%q must be a lower-case name", t.Kind)
		} else if kinds[t.Kind] {
			c.add(path, "kind %q is listed twice", t.Kind)
		}
		kinds[t.Kind] = true
	}
	// The connection's host as a target kind (twg's site): a
	// primary kind of this pack, so every command of it has the value to
	// compare.
	if k := p.Connection.Host.Target; k != "" {
		switch t := p.TargetKind(k); {
		case t == nil:
			c.add("connection.host.target", "%q is not a target kind of this pack", k)
		case t.Parent != "":
			c.add("connection.host.target", "%q is a secondary kind; the connection's host can only be a primary target", k)
		}
	}
	// Secondary kinds (D56): nested inside a primary kind of the pack, two
	// levels at most, in the parent's environment.
	for i, t := range p.Targets {
		if t.Parent == "" {
			continue
		}
		path := fmt.Sprintf("targets[%d].parent", i)
		parent := p.TargetKind(t.Parent)
		switch {
		case t.Parent == t.Kind:
			c.add(path, "a kind cannot be its own parent")
		case parent == nil:
			c.add(path, "%q is not a target kind of this pack", t.Parent)
		case parent.Parent != "":
			c.add(path, "%q is itself a secondary kind; targets nest two levels at most", t.Parent)
		}
		if t.HasEnvironments {
			c.add(fmt.Sprintf("targets[%d].has_environments", i), "a secondary kind belongs to its parent's environment and declares none of its own")
		}
	}
	// A kind's format (D153): for a secondary kind, the format of the keys
	// its whitelist entries hold, so a known format that names a key itself
	// (an issue key names a project; it is not one).
	for i, t := range p.Targets {
		if t.Format == "" {
			continue
		}
		path := fmt.Sprintf("targets[%d].format", i)
		switch {
		case t.Parent == "":
			c.add(path, "is only for a secondary kind: a primary kind's entries are target patterns")
		case !slices.Contains(Formats, t.Format):
			c.add(path, "%q is not a format; formats are %s", t.Format, strings.Join(Formats, ", "))
		case ValueFormat(t.Format) != t.Format:
			c.add(path, "%q names a %s rather than being one; give %s", t.Format, ValueFormat(t.Format), ValueFormat(t.Format))
		}
	}

	c.env("connection.host.env", p.Connection.Host.Env)
	for _, k := range sortedKeys(p.Connection.Credential.Host) {
		c.env("connection.credential.host."+k, k)
	}
	c.env("connection.credential.isolated.config_dir_env", p.Connection.Credential.Isolated.ConfigDirEnv)
	c.env("connection.credential.isolated.secret_env", p.Connection.Credential.Isolated.SecretEnv)
	c.isolated(p)
	c.connectionSettings(p)
	for _, k := range sortedKeys(p.Environment.Set) {
		c.env("environment.set."+k, k)
		if strings.EqualFold(k, "PATH") {
			c.add("environment.set."+k, "PATH is not set here; name the programs the backend needs under environment.path")
		}
	}
	passed := map[string]bool{}
	for i, k := range p.Environment.Pass {
		path := fmt.Sprintf("environment.pass[%d]", i)
		if !envRe.MatchString(k) {
			c.add(path, "%q is not a valid environment variable name", k)
			continue
		}
		switch {
		case strings.EqualFold(k, "PATH"):
			c.add(path, "PATH is never passed through; name the programs the backend needs under environment.path")
		case passed[strings.ToUpper(k)]:
			c.add(path, "%q is listed twice", k)
		}
		for s := range p.Environment.Set {
			if strings.EqualFold(s, k) {
				c.add(path, "%q is also in environment.set; a variable is either set or passed through", k)
			}
		}
		passed[strings.ToUpper(k)] = true
	}
	programs := map[string]bool{}
	for i, name := range p.Environment.Path {
		path := fmt.Sprintf("environment.path[%d]", i)
		switch {
		case !exeRe.MatchString(name) || name == "." || name == "..":
			c.add(path, "%q must be a program name, with no folder", name)
		case programs[strings.ToLower(name)]:
			c.add(path, "%q is listed twice", name)
		}
		programs[strings.ToLower(name)] = true
	}
	// Variables that choose the target or carry a credential never come from
	// set or pass: the pack's own never list, plus the variables the gateway
	// itself fills (the connection's host, and in Docker and hosted modes
	// the config folder and the secret).
	never := map[string]string{}
	for i, k := range p.Environment.Never {
		path := fmt.Sprintf("environment.never[%d]", i)
		switch {
		case !envRe.MatchString(k):
			c.add(path, "%q is not a valid environment variable name", k)
		case never[strings.ToUpper(k)] != "":
			c.add(path, "%q is listed twice", k)
		}
		never[strings.ToUpper(k)] = "it is in environment.never"
	}
	for _, own := range []struct{ name, why string }{
		{p.Connection.Host.Env, "the gateway sets it from the connection (connection.host.env)"},
		{p.Connection.Credential.Isolated.ConfigDirEnv, "the gateway sets it in Docker and hosted modes (connection.credential.isolated.config_dir_env)"},
		{p.Connection.Credential.Isolated.SecretEnv, "the gateway sets it in Docker and hosted modes (connection.credential.isolated.secret_env)"},
	} {
		if own.name != "" {
			never[strings.ToUpper(own.name)] = own.why
		}
	}
	for _, k := range p.Connection.Credential.Isolated.OptionalEnv {
		never[strings.ToUpper(k)] = "the gateway sets it in Docker and hosted modes (connection.credential.isolated.optional_env)"
	}
	for k := range p.Connection.Credential.Isolated.Set {
		never[strings.ToUpper(k)] = "the gateway sets it in Docker and hosted modes (connection.credential.isolated.set)"
	}
	if imp := p.Connection.Credential.Isolated.Import; imp != nil && imp.Secret != "" {
		never[strings.ToUpper(imp.Secret)] = "it is the login import's secret, which goes only to the import's standard input (connection.credential.isolated.import.secret)"
	}
	if p.Executable != nil && p.Executable.Java != nil {
		for _, k := range JavaEnvironment {
			never[k] = "it would change the JVM's switches, class path or JDK (Java launch form, D61)"
		}
	}
	// Variables the gateway sets itself on every run (environment.gateway).
	for _, k := range sortedKeys(p.Environment.Gateway) {
		path := "environment.gateway." + k
		switch {
		case !envRe.MatchString(k) || strings.EqualFold(k, "PATH"):
			c.add(path, "%q is not a variable the gateway can set", k)
		case p.Adapter == AdapterMCP:
			c.add(path, "is for CLI packs: an MCP server has no per-call working folder")
		case p.Environment.Gateway[k] != GatewayEnvEmptyConfig:
			c.add(path, "%q is not %s", p.Environment.Gateway[k], GatewayEnvEmptyConfig)
		case credentialName(p, k):
			c.add(path, "%s is also a credential variable", k)
		case never[strings.ToUpper(k)] != "":
			c.add(path, "%s may not be set by the gateway: %s", k, never[strings.ToUpper(k)])
		}
		for _, n := range p.Environment.Never {
			if strings.EqualFold(n, k) {
				c.add(path, "%s is also in environment.never", k)
			}
		}
		never[strings.ToUpper(k)] = "the gateway sets it (environment.gateway)"
	}
	for _, k := range sortedKeys(p.Environment.Set) {
		if why := never[strings.ToUpper(k)]; why != "" {
			c.add("environment.set."+k, "%s may not be set by the pack: %s", k, why)
		}
	}
	for i, k := range p.Environment.Pass {
		if why := never[strings.ToUpper(k)]; why != "" {
			c.add(fmt.Sprintf("environment.pass[%d]", i), "%s may not be passed through: %s", k, why)
		}
	}
	// A credential variable (CLI packs) is
	// filled only from the connection's credential reference: never set or
	// passed by the pack, never also on the never list, which would say
	// the gateway must not fill it, and never a variable the gateway fills
	// itself for another purpose.
	{
		for _, own := range []struct{ name, what string }{
			{p.Connection.Credential.Isolated.ConfigDirEnv, "connection.credential.isolated.config_dir_env"},
			{p.Connection.Credential.Isolated.SecretEnv, "connection.credential.isolated.secret_env"},
		} {
			if own.name != "" && credentialName(p, own.name) {
				c.add(own.what, "%s is also a credential variable (connection.credential)", own.name)
			}
		}
		for _, k := range sortedKeys(p.Environment.Set) {
			if credentialName(p, k) {
				c.add("environment.set."+k, "%s is a credential variable; only the connection's credential reference fills it", k)
			}
		}
		for i, k := range p.Environment.Pass {
			if credentialName(p, k) {
				c.add(fmt.Sprintf("environment.pass[%d]", i), "%s is a credential variable; only the connection's credential reference fills it", k)
			}
		}
		for i, k := range p.Environment.Never {
			if credentialName(p, k) {
				c.add(fmt.Sprintf("environment.never[%d]", i), "%s is also a credential variable (connection.credential); a variable is one or the other", k)
			}
		}
		if h := p.Connection.Host.Env; h != "" && credentialName(p, h) {
			c.add("connection.host.env", "%s is also a credential variable (connection.credential)", h)
		}
		if s := p.Server; s != nil && s.HTTP != nil && s.HTTP.PortEnv != "" {
			pe := s.HTTP.PortEnv
			if credentialName(p, pe) || never[strings.ToUpper(pe)] != "" || strings.EqualFold(pe, p.Connection.Host.Env) {
				c.add("server.http.port_env", "%s is a credential, host or never variable; the port needs a variable of its own", pe)
			}
			for k := range p.Environment.Set {
				if strings.EqualFold(k, pe) {
					c.add("server.http.port_env", "%s is also in environment.set; the gateway sets it", pe)
				}
			}
			for _, k := range p.Environment.Pass {
				if strings.EqualFold(k, pe) {
					c.add("server.http.port_env", "%s is also in environment.pass; the gateway sets it", pe)
				}
			}
		}
	}
	for k, v := range p.Environment.IsolatedConfig {
		switch {
		case !configKeyRe.MatchString(k):
			c.add("environment.isolated_config", "%q must be a setting name: a letter, then letters, digits, _ and -", k)
		case strings.ContainsFunc(v, func(r rune) bool { return r < 0x20 || r == 0x7f }) || len(v) > 1000:
			c.add("environment.isolated_config."+k, "a value is one line of at most 1000 characters")
		}
	}
	// The file the settings are written into, in the connection's config
	// folder: a plain file name, only with settings, and only for a
	// pack whose isolated route names its config folder variable.
	switch f := p.Environment.IsolatedConfigFile; {
	case len(p.Environment.IsolatedConfig) > 0 && f == "":
		c.add("environment.isolated_config_file", "names the file in the connection's config folder the isolated_config settings are written into; it is required with isolated_config")
	case f == "":
	case len(p.Environment.IsolatedConfig) == 0:
		c.add("environment.isolated_config_file", "is only for isolated_config settings")
	case !exeRe.MatchString(f) || f == "." || f == "..":
		c.add("environment.isolated_config_file", "%q must be a file name, with no folder", f)
	case p.Connection.Credential.Isolated.ConfigDirEnv == "":
		c.add("environment.isolated_config_file", "needs connection.credential.isolated.config_dir_env, the folder the file goes into")
	}

	if p.Limits.TimeoutSeconds <= 0 {
		c.add("limits.timeout_seconds", "must be greater than 0")
	}
	if p.Limits.MaxOutputBytes <= 0 {
		c.add("limits.max_output_bytes", "must be greater than 0")
	}
	if p.Limits.Concurrency <= 0 {
		c.add("limits.concurrency", "must be greater than 0")
	}

	if len(p.Grammars) == 0 {
		c.add("grammars", "at least one grammar is required")
	}
	files := map[string]bool{}
	for i, g := range p.Grammars {
		path := fmt.Sprintf("grammars[%d]", i)
		c.localFile(p, path+".file", g.File)
		if files[g.File] {
			c.add(path+".file", "%q is listed twice", g.File)
		}
		files[g.File] = true
		if !rangeRe.MatchString(g.Versions) {
			c.add(path+".versions", "%q is not a version range such as \">=1.2.0 <2.0.0\"", g.Versions)
		}
	}
	if len(p.Tests) == 0 {
		c.add("tests", "at least one test file is required")
	}
	for i, t := range p.Tests {
		c.localFile(p, fmt.Sprintf("tests[%d]", i), t)
	}
}

var (
	programRe  = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	httpPathRe = regexp.MustCompile(`^(/[A-Za-z0-9_.~-]+)+$`)
	prefixRe   = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)
	suffixRe   = regexp.MustCompile(`^[A-Z0-9_]+$`)
	toolRe     = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)
	propertyRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]{0,127}$`)
)

// Bounds of an MCP server's start and idle times, in seconds.
const (
	MaxServerStartSeconds = 300
	MaxServerIdleSeconds  = 24 * 60 * 60
)

// server checks an MCP pack's server block: a program name, an entry
// script inside the install folder, plain arguments, and a transport.
func (c *checker) server(s *Server) {
	if s.Command == "" {
		c.add("server.command", "is required")
	} else if !programRe.MatchString(s.Command) || s.Command == "." || s.Command == ".." {
		c.add("server.command", "%q must be a program name, with no folder", s.Command)
	}
	if s.Script != "" && (!filepath.IsLocal(filepath.FromSlash(s.Script)) || strings.Contains(s.Script, `\`)) {
		c.add("server.script", "%q must be a relative path inside the server's install folder, with forward slashes", s.Script)
	}
	for i, a := range s.Args {
		if a == "" || strings.ContainsFunc(a, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
			c.add(fmt.Sprintf("server.args[%d]", i), "an argument is not empty and holds no control character")
		}
	}
	switch s.Transport {
	case TransportStdio:
		if s.HTTP != nil {
			c.add("server.http", "is only for transport http")
		}
	case TransportHTTP:
		switch {
		case s.HTTP == nil:
			c.add("server.http", "is required for transport http: port_env and path")
		default:
			if !envRe.MatchString(s.HTTP.PortEnv) {
				c.add("server.http.port_env", "%q is not a valid environment variable name", s.HTTP.PortEnv)
			}
			if !httpPathRe.MatchString(s.HTTP.Path) {
				c.add("server.http.path", "%q must be a path such as /mcp: segments of letters, digits and _.~-", s.HTTP.Path)
			}
			for _, seg := range strings.Split(s.HTTP.Path, "/") {
				if seg == "." || seg == ".." {
					c.add("server.http.path", "%q may not hold . or .. segments", s.HTTP.Path)
				}
			}
		}
	default:
		c.add("server.transport", "%q is not one of stdio, http (legacy HTTP with SSE is not supported)", s.Transport)
	}
	if s.Name != "" && strings.TrimSpace(s.Name) != s.Name {
		c.add("server.name", "%q has spaces at an end", s.Name)
	}
	if s.StartSeconds < 0 || s.StartSeconds > MaxServerStartSeconds {
		c.add("server.start_seconds", "must be from 0 (the default) to %d", MaxServerStartSeconds)
	}
	if s.IdleSeconds < 0 || s.IdleSeconds > MaxServerIdleSeconds {
		c.add("server.idle_seconds", "must be from 0 (the default) to %d", MaxServerIdleSeconds)
	}
}

// credentialVariables checks the credential variables of a pack (for MCP
// packs, for CLI packs): valid names, each once, and
// patterns with both a prefix and a suffix. A pack with credential
// variables sets nothing else in local mode (credential.host is empty).
func (c *checker) credentialVariables(p *Pack) {
	cr := p.Connection.Credential
	if p.Adapter != AdapterMCP && len(cr.Variables) == 0 && len(cr.OptionalVariables) == 0 && len(cr.VariablePatterns) == 0 && len(cr.OneOf) == 0 {
		return // a CLI pack with the developer's own login
	}
	seen := map[string]bool{}
	names := func(base string, vars []string, patterns []VariablePattern) {
		for i, v := range vars {
			path := fmt.Sprintf("%s.variables[%d]", base, i)
			switch {
			case !envRe.MatchString(v):
				c.add(path, "%q is not a valid environment variable name", v)
			case strings.EqualFold(v, "PATH"):
				c.add(path, "PATH is never a credential")
			case seen[strings.ToUpper(v)]:
				c.add(path, "%q is listed twice", v)
			}
			seen[strings.ToUpper(v)] = true
		}
		for i, vp := range patterns {
			path := fmt.Sprintf("%s.variable_patterns[%d]", base, i)
			if !prefixRe.MatchString(vp.Prefix) {
				c.add(path+".prefix", "%q must be the start of a variable name: capitals, digits and _, not starting with a digit", vp.Prefix)
			}
			if !suffixRe.MatchString(vp.Suffix) {
				c.add(path+".suffix", "%q must be the end of a variable name: capitals, digits and _", vp.Suffix)
			}
		}
	}
	names("connection.credential", cr.Variables, cr.VariablePatterns)
	// Optional variables (D126): exact names, each once, beside variables
	// only: never with patterns, one_of sets (of which a reference must
	// supply one whole set and nothing else) or the isolated route's secret.
	for i, v := range cr.OptionalVariables {
		path := fmt.Sprintf("connection.credential.optional_variables[%d]", i)
		switch {
		case !envRe.MatchString(v):
			c.add(path, "%q is not a valid environment variable name", v)
		case strings.EqualFold(v, "PATH"):
			c.add(path, "PATH is never a credential")
		case seen[strings.ToUpper(v)]:
			c.add(path, "%q is listed twice, or is also in connection.credential.variables; a variable is required or optional", v)
		}
		seen[strings.ToUpper(v)] = true
		for _, vp := range cr.VariablePatterns {
			if _, ok := vp.match(v); ok {
				c.add(path, "%s is matched by the pattern %s<NAME>%s; name it once", v, vp.Prefix, vp.Suffix)
			}
		}
	}
	if len(cr.OptionalVariables) > 0 && len(cr.OneOf) > 0 {
		c.add("connection.credential.optional_variables", "goes with variables, not one_of: a reference supplies one whole set of one_of and nothing else")
	}
	// Not with patterns either: no pack needs both, and set-up offers optional
	// variables one by one only when nothing else is asked for.
	if len(cr.OptionalVariables) > 0 && len(cr.VariablePatterns) > 0 {
		c.add("connection.credential.optional_variables", "goes with variables, not variable_patterns: name each optional variable exactly")
	}
	// Not beside the isolated route's secret (D126 fix round): a pack with
	// credential variables has no isolated secret (IsolatedSecret is empty),
	// so a glab-like pack that gained an optional variable would run its
	// docker-mode connections without the token secret_env names.
	if len(cr.OptionalVariables) > 0 && (cr.Isolated.SecretEnv != "" || len(cr.Isolated.OptionalEnv) > 0) {
		c.add("connection.credential.optional_variables", "cannot go beside connection.credential.isolated.secret_env or optional_env: a pack with credential variables takes its secrets from them alone, so the isolated secret would never be filled")
	}
	// One of several sets: instead of variables and patterns, two or
	// more sets, none empty, that no name can belong to twice.
	if len(cr.OneOf) > 0 {
		if len(cr.Variables) > 0 || len(cr.VariablePatterns) > 0 {
			c.add("connection.credential.one_of", "replaces variables and variable_patterns; give one or the other")
		}
		if len(cr.OneOf) < 2 {
			c.add("connection.credential.one_of", "lists at least two sets; with one, use variables and variable_patterns")
		}
		for i, s := range cr.OneOf {
			base := fmt.Sprintf("connection.credential.one_of[%d]", i)
			if len(s.Variables) == 0 && len(s.VariablePatterns) == 0 {
				c.add(base, "a set names at least one variable or pattern")
			}
			names(base, s.Variables, s.VariablePatterns)
			for j, other := range cr.OneOf {
				if j == i {
					continue
				}
				for _, v := range s.Variables {
					if other.has(v) && j < i {
						c.add(base, "%s is also in set %d; a name belongs to one set", v, j)
					}
				}
				for _, a := range s.VariablePatterns {
					for _, b := range other.VariablePatterns {
						if j < i && patternsOverlap(a, b) {
							c.add(base, "the pattern %s<NAME>%s can match a name of set %d's pattern %s<NAME>%s; a name belongs to one set", a.Prefix, a.Suffix, j, b.Prefix, b.Suffix)
						}
					}
					for _, v := range other.Variables {
						if _, ok := a.match(v); ok {
							c.add(base, "the pattern %s<NAME>%s matches %s of set %d; a name belongs to one set", a.Prefix, a.Suffix, v, j)
						}
					}
				}
			}
		}
	}
	if len(cr.Host) > 0 {
		c.add("connection.credential.host", "a pack with credential variables sets nothing in local mode beyond them")
	}
}

// patternsOverlap reports whether some name could match both patterns: one
// prefix starts the other and one suffix ends the other.
func patternsOverlap(a, b VariablePattern) bool {
	pre := strings.HasPrefix(a.Prefix, b.Prefix) || strings.HasPrefix(b.Prefix, a.Prefix)
	suf := strings.HasSuffix(a.Suffix, b.Suffix) || strings.HasSuffix(b.Suffix, a.Suffix)
	return pre && suf
}

// configKeyRe is a setting name of environment.isolated_config.
var configKeyRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)

// isolated checks the isolated route's additions: optional variables
// beside the secret variable, variables set only outside local mode, and a
// login import.
func (c *checker) isolated(p *Pack) {
	iso := p.Connection.Credential.Isolated
	seen := map[string]bool{}
	for _, n := range []string{iso.ConfigDirEnv, iso.SecretEnv} {
		if n != "" {
			seen[strings.ToUpper(n)] = true
		}
	}
	own := func(path, name string) {
		switch {
		case !envRe.MatchString(name):
			c.add(path, "%q is not a valid environment variable name", name)
		case strings.EqualFold(name, "PATH"):
			c.add(path, "PATH is never set here")
		case seen[strings.ToUpper(name)]:
			c.add(path, "%s is named twice in the isolated route", name)
		case credentialName(p, name):
			c.add(path, "%s is also a credential variable (connection.credential)", name)
		case strings.EqualFold(name, p.Connection.Host.Env):
			c.add(path, "%s is the host variable", name)
		}
		seen[strings.ToUpper(name)] = true
	}
	if len(iso.OptionalEnv) > 0 && iso.SecretEnv == "" {
		c.add("connection.credential.isolated.optional_env", "goes with secret_env: variables the reference may supply beside the secret")
	}
	for i, k := range iso.OptionalEnv {
		own(fmt.Sprintf("connection.credential.isolated.optional_env[%d]", i), k)
	}
	for _, k := range sortedKeys(iso.Set) {
		own("connection.credential.isolated.set."+k, k)
		if v := iso.Set[k]; strings.ContainsFunc(v, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
			c.add("connection.credential.isolated.set."+k, "a value holds no control character")
		}
	}
	imp := iso.Import
	if imp == nil {
		return
	}
	path := "connection.credential.isolated.import"
	switch {
	case p.Adapter != AdapterCLI:
		c.add(path, "is for CLI packs")
	case iso.SecretEnv != "":
		c.add(path, "replaces secret_env: the secret reaches the backend through the import, not every run's environment")
	case p.HasCredentialVariables():
		c.add(path, "is for a CLI pack without credential variables")
	}
	if imp.Secret == "" {
		c.add(path+".secret", "names the variable of the connection's credential reference written to the import's standard input; it is required")
	} else {
		own(path+".secret", imp.Secret)
	}
	if len(imp.Args) == 0 {
		c.add(path+".args", "the import's arguments are required")
	}
	for i, a := range imp.Args {
		if a == "" || strings.ContainsFunc(a, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
			c.add(fmt.Sprintf("%s.args[%d]", path, i), "an argument is not empty and holds no control character")
		}
	}
	if imp.TimeoutSeconds < 0 || imp.TimeoutSeconds > MaxImportSeconds {
		c.add(path+".timeout_seconds", "must be from 0 (the default, %d) to %d", DefaultImportSeconds, MaxImportSeconds)
	}
}

// HasCredentialVariables reports whether the pack takes secrets from a
// connection's credential reference: always possible for an MCP pack, and
// for a CLI pack that declares credential variables, optional variables
// (D126), patterns or sets. A CLI pack that declares none runs with the
// developer's own login and its connections take only the host provider.
func (p *Pack) HasCredentialVariables() bool {
	cr := p.Connection.Credential
	return p.Adapter == AdapterMCP || len(cr.Variables) > 0 || len(cr.OptionalVariables) > 0 || len(cr.VariablePatterns) > 0 || len(cr.OneOf) > 0
}

// credentialName reports, in any case, whether name is a credential
// variable of the pack.
func credentialName(p *Pack, name string) bool {
	return p.CredentialVariable(strings.ToUpper(name)) || p.CredentialVariable(name)
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func (c *checker) env(path, name string) {
	if name != "" && !envRe.MatchString(name) {
		c.add(path, "%q is not a valid environment variable name", name)
	}
}

// localFile checks that name is a relative path inside the pack folder and
// that the file exists.
func (c *checker) localFile(p *Pack, path, name string) {
	if name == "" || !filepath.IsLocal(filepath.FromSlash(name)) || strings.Contains(name, `\`) {
		c.add(path, "%q must be a relative path inside the pack folder, with forward slashes", name)
		return
	}
	st, err := os.Stat(filepath.Join(p.Dir, filepath.FromSlash(name)))
	if err != nil {
		c.add(path, "%q: %s", name, errText(err))
	} else if !st.Mode().IsRegular() {
		c.add(path, "%q is not a file", name)
	}
}

func (c *checker) grammar(p *Pack, ref *GrammarRef, g *Grammar) {
	if g.Schema != SchemaGrammar {
		c.add("schema", "must be %q, found %q", SchemaGrammar, g.Schema)
	}
	if g.Pack != p.ID {
		c.add("pack", "must be the pack id %q, found %q", p.ID, g.Pack)
	}
	if g.Versions != ref.Versions {
		c.add("versions", "%q differs from %q given for this file in %s", g.Versions, ref.Versions, p.File)
	}
	if g.AtFiles && g.Adapter == AdapterMCP {
		c.add("at_files", "is for CLI packs: an MCP tool's arguments are a JSON object, not an argument list")
	}
	switch {
	case g.FlagStyle == "":
	case g.FlagStyle != FlagStyleSingleDash:
		c.add("flag_style", "%q is not %s; leave it out for --long and -s flags", g.FlagStyle, FlagStyleSingleDash)
	case g.Adapter == AdapterMCP:
		c.add("flag_style", "is for CLI packs: an MCP tool's arguments are a JSON object, not an argument list")
	}
	keys := make([]string, 0, len(g.SharedFlags))
	for key := range g.SharedFlags {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		f := g.SharedFlags[key]
		path := "shared_flags." + key
		if !sharedKeyRe.MatchString(key) {
			c.add(path, "name %q must be lower-case letters, digits and underscores", key)
		}
		if f == nil {
			c.add(path, "is empty")
			continue
		}
		f.Name = key
		c.flag(g, path, f)
	}
	if len(g.Commands) == 0 {
		c.add("commands", "at least one command is required")
	}
	paths := map[string]bool{}
	tools := map[string]bool{}
	flagsOnly := ""
	for i, cmd := range g.Commands {
		path := fmt.Sprintf("commands[%d]", i)
		if cmd == nil {
			c.add(path, "is empty")
			continue
		}
		if paths[cmd.Path] {
			c.add(path+".path", "%q is listed twice", cmd.Path)
		}
		paths[cmd.Path] = true
		// One flags-only command at most: with two, a list of flags could
		// be either.
		if cmd.FlagsOnly {
			if flagsOnly != "" {
				c.add(path+".flags_only", "%q and %q are both flags-only; a grammar holds one at most, since a list of flags could be either", flagsOnly, cmd.Path)
			} else {
				flagsOnly = cmd.Path
			}
		}
		if cmd.Tool != "" {
			if tools[cmd.Tool] {
				c.add(path+".tool", "%q is the tool of another command; one command per tool", cmd.Tool)
			}
			tools[cmd.Tool] = true
		}
		c.command(g, path, cmd)
		// A cached result could outlive the credential it was read with:
		// a CLI pack whose connections take secrets is
		// never cached, as MCP commands are not.
		if p.Adapter == AdapterCLI && p.HasCredentialVariables() && cmd.CacheSeconds != 0 {
			c.add(path+".cache_seconds", "a pack whose connections take credential variables is not cached")
		}
	}
}

// mcpCommand checks what an MCP pack's command needs: the tool it
// calls, flags only (a tool takes named properties, not positions), one
// flag per property, and no read cache.
func (c *checker) mcpCommand(path string, cmd *Command) {
	if cmd.Tool == "" {
		c.add(path+".tool", "is required in an MCP pack: the server's name for the tool")
	} else if !toolRe.MatchString(cmd.Tool) {
		c.add(path+".tool", "%q is not an MCP tool name (1 to 128 letters, digits, _, - and .)", cmd.Tool)
	}
	if len(cmd.Arguments) > 0 {
		c.add(path+".arguments", "an MCP command takes flags only: each tool property is a flag")
	}
	if cmd.CacheSeconds != 0 {
		c.add(path+".cache_seconds", "MCP commands are not cached yet")
	}
	props := map[string]string{}
	for _, f := range cmd.AllFlags {
		name := f.PropertyName()
		if !propertyRe.MatchString(name) {
			c.add(path, "flag %s fills property %q, which is not a property name (a letter or _, then letters, digits, _ and -)", f.Long, name)
		}
		if other, dup := props[name]; dup {
			c.add(path, "flags %s and %s fill the same property %q", other, f.Long, name)
		}
		props[name] = f.Long
	}
}

// flagsOnly checks a flags-only command (SQL packs): a CLI command with no
// positional arguments, so a typed word is never both a command and an
// argument, and with an added or required flag, so its rebuilt list is
// never empty and starts with a flag.
func (c *checker) flagsOnly(g *Grammar, path string, cmd *Command) {
	if !cmd.FlagsOnly {
		return
	}
	fp := path + ".flags_only"
	if g.Adapter == AdapterMCP {
		c.add(fp, "is for CLI packs: an MCP command is a tool call, with no command words")
	}
	if len(cmd.Arguments) > 0 {
		c.add(fp, "a flags-only command takes no positional arguments: its rebuilt list must start with a flag, and a typed word must never be both a command and an argument")
	}
	required := false
	for _, f := range cmd.AllFlags {
		required = required || f.Required
	}
	if len(cmd.AddedFlags) == 0 && !required {
		c.add(fp, "a flags-only command needs an added flag (added_flags) or a required flag, so its rebuilt list is never empty and always starts with a flag")
	}
}

// addedFlags checks the flags the gateway adds to a command (D101): valid
// names, none given twice or shared with a flag of the command (the caller
// could then give or override it), and a value that is one plain line
// that cannot be read as a flag or a file.
func (c *checker) addedFlags(g *Grammar, path string, cmd *Command) {
	if len(cmd.AddedFlags) > 0 && g.Adapter == AdapterMCP {
		c.add(path+".added_flags", "is for CLI packs: an MCP tool takes a JSON object, not an argument list")
	}
	seen := map[string]bool{}
	for i, af := range cmd.AddedFlags {
		ap := fmt.Sprintf("%s.added_flags[%d]", path, i)
		if af == nil {
			c.add(ap, "is empty")
			continue
		}
		c.longName(g, ap+".long", af.Long)
		c.shortName(g, ap+".short", af.Short)
		for _, n := range []string{af.Long, af.Short} {
			if n == "" {
				continue
			}
			if seen[n] {
				c.add(ap, "%s is named twice in added_flags", n)
			}
			seen[n] = true
			for _, f := range cmd.AllFlags {
				if f.Long == n || (f.Short != "" && f.Short == n) {
					c.add(ap, "%s is also a flag of the command; the gateway adds it, so the caller may never give or override it", n)
				}
			}
		}
		if af.From != "" {
			c.addedFrom(ap, cmd, af)
			continue
		}
		if af.Setting != "" {
			// D140: the value is the connection's, from a declared
			// setting; the flag has no value of its own.
			switch {
			case af.Value != "":
				c.add(ap, "takes value or setting, not both: a flag from a connection setting gets the connection's value")
			case !contains(settingNames(g.Settings), af.Setting):
				c.add(ap+".setting", "%q is not one of the pack's connection settings (connection.settings)", af.Setting)
			}
			continue
		}
		v := af.Value
		switch {
		case v == "":
		case len(v) > 200 || strings.TrimSpace(v) != v || strings.ContainsFunc(v, func(r rune) bool { return unicode.IsControl(r) || bidiControl(r) }):
			c.add(ap+".value", "must be one line of at most 200 characters, with no control or bidirectional formatting character and no spaces at an end")
		case strings.HasPrefix(v, "-") || strings.HasPrefix(v, "@"):
			c.add(ap+".value", "%q may not start with - or @, which the backend could read as a flag or a file", v)
		case g.ASCIIOnly:
			c.ascii(ap+".value", v)
		}
	}
}

// addedFrom checks an added flag that takes its value from a value of the
// command (D146, added_flags[].from): the reference name of exactly one flag
// or argument of the command, with no value or setting of its own, whose
// value is one checked value: not bool, repeatable, forbidden,
// gateway_only, free_form, content or json, and a string only with a
// format, so what is copied has a shape the grammar checked.
func (c *checker) addedFrom(ap string, cmd *Command, af *AddedFlag) {
	if af.Value != "" || af.Setting != "" {
		c.add(ap, "takes one of value, setting and from: a flag from a value of the command gets that value")
		return
	}
	name := af.From
	f, a := cmd.TemplateValue(name)
	var spec *Spec
	var what string
	switch {
	case f == nil && a == nil:
		c.add(ap+".from", "%q names no flag or argument of the command (a flag by its reference name: the shared_flags key, or the long name without its dashes)", name)
		return
	case f != nil && a != nil:
		c.add(ap+".from", "%q names both a flag and an argument; rename one", name)
		return
	case f != nil:
		spec, what = &f.Spec, "flag "+f.Long
		switch {
		case f.Repeatable:
			c.add(ap+".from", "%s is repeatable; an added flag takes one value", what)
		case f.Forbidden != "" || f.GatewayOnly:
			c.add(ap+".from", "%s is forbidden or gateway_only, so the command never holds a value for it", what)
		}
	default:
		spec, what = &a.Spec, "argument "+a.Name
	}
	switch {
	case spec.Type == TypeBool || spec.Type == TypeJSON || spec.Type == TypeFile:
		c.add(ap+".from", "%s is a %s; an added flag takes a string, int, enum or date value", what, spec.Type)
	case spec.FreeForm || spec.Content != nil:
		c.add(ap+".from", "%s is free_form or content; an added flag takes a value whose shape the grammar checks", what)
	case spec.Type == TypeString && spec.Format == "":
		c.add(ap+".from", "%s is a string with no format; an added flag copies a value whose shape the grammar checks", what)
	}
}

// settingNameRe is a connection setting's name, settingValueRe one of its
// values (D140): plain lower-case words, so a value can never be read as a
// flag, a file or anything but itself where it is added as --long=<value>.
var (
	settingNameRe  = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
	settingValueRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
)

func settingNames(list []*ConnectionSetting) []string {
	var out []string
	for _, s := range list {
		if s != nil {
			out = append(out, s.Name)
		}
	}
	return out
}

// connectionSettings checks connection.settings (D140): a CLI pack's, each
// with a lower-case name, a description, two to sixteen distinct values of
// lower-case letters, digits and dashes, and a default among them.
func (c *checker) connectionSettings(p *Pack) {
	if len(p.Connection.Settings) > 0 && p.Adapter != AdapterCLI {
		c.add("connection.settings", "is for CLI packs: a setting becomes a flag the gateway adds to the backend's argument list")
	}
	seen := map[string]bool{}
	for i, s := range p.Connection.Settings {
		path := fmt.Sprintf("connection.settings[%d]", i)
		if s == nil {
			c.add(path, "is empty")
			continue
		}
		switch {
		case !settingNameRe.MatchString(s.Name):
			c.add(path+".name", "%q must be 1 to 32 lower-case letters, digits and _, starting with a letter", s.Name)
		case seen[s.Name]:
			c.add(path+".name", "%q is listed twice", s.Name)
		}
		seen[s.Name] = true
		if strings.TrimSpace(s.Description) == "" {
			c.add(path+".description", "is required: the admin UI and tg admin show it to the person choosing a value")
		}
		if len(s.Values) < 2 || len(s.Values) > 16 {
			c.add(path+".values", "lists 2 to 16 values")
		}
		vals := map[string]bool{}
		for j, v := range s.Values {
			switch {
			case !settingValueRe.MatchString(v):
				c.add(fmt.Sprintf("%s.values[%d]", path, j), "%q must be 1 to 32 lower-case letters, digits and dashes, starting with a letter", v)
			case vals[v]:
				c.add(fmt.Sprintf("%s.values[%d]", path, j), "%q is listed twice", v)
			}
			vals[v] = true
		}
		if !vals[s.Default] {
			c.add(path+".default", "%q is not one of the values; the default is the value that adds no flag", s.Default)
		}
	}
}

// settingsUsed refuses a connection setting that no grammar of the pack
// turns into an added flag: it would be a choice that does nothing (D140).
func (c *checker) settingsUsed(p *Pack) {
	used := map[string]bool{}
	for _, ref := range p.Grammars {
		if ref.Grammar == nil {
			return // the grammar's own errors are reported
		}
		for _, cmd := range ref.Grammar.Commands {
			if cmd == nil {
				continue
			}
			for _, af := range cmd.AddedFlags {
				if af != nil && af.Setting != "" {
					used[af.Setting] = true
				}
			}
		}
	}
	for i, s := range p.Connection.Settings {
		if s != nil && !used[s.Name] {
			c.add(fmt.Sprintf("connection.settings[%d]", i), "%q is not named by any added flag (added_flags[].setting) in the pack's grammars, so it would change nothing", s.Name)
		}
	}
}

// ascii checks that a value the pack gives a program that reads an ANSI
// command line (D102) holds no character above U+007F, which Windows could
// turn into another character with best-fit mapping.
func (c *checker) ascii(path, v string) {
	for _, r := range v {
		if r > 0x7f {
			c.add(path, "holds U+%04X; the program reads an ANSI command line (executable.ansi_command_line, D102), so every value it is given is ASCII", r)
			return
		}
	}
}

// bidiControl reports whether r is an invisible bidirectional formatting
// character (D95; the same set as grammar.IsBidiControl).
func bidiControl(r rune) bool {
	return r == 0x061c || r == 0x200e || r == 0x200f || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069)
}

// refusedStart checks a free-form value's refused starts (SQL packs): only
// on a free-form string, at least one entry, each one plain text given once
// (case aside); a prefix does not start with a space (values are compared
// after their leading spaces) and a word holds only letters, digits and _.
func (c *checker) refusedStart(path string, s *Spec) {
	rs := s.RefusedStart
	if rs == nil {
		return
	}
	path += ".refused_start"
	if !s.FreeForm || s.Type != TypeString {
		c.add(path, "is for a free_form string value")
	}
	if len(rs.Prefixes) == 0 && len(rs.Words) == 0 {
		c.add(path, "lists at least one prefix or word")
	}
	plain := func(v string) bool {
		return v != "" && len(v) <= 100 && utf8.ValidString(v) && !strings.ContainsFunc(v, func(r rune) bool { return unicode.IsControl(r) || bidiControl(r) })
	}
	seen := map[string]bool{}
	for i, p := range rs.Prefixes {
		pp := fmt.Sprintf("%s.prefixes[%d]", path, i)
		switch {
		case !plain(p):
			c.add(pp, "a prefix is one line of 1 to 100 characters, with no control or bidirectional formatting character")
		case strings.HasPrefix(p, " "):
			c.add(pp, "%q starts with a space; values are compared after their leading spaces", p)
		case seen["p"+strings.ToLower(p)]:
			c.add(pp, "%q is listed twice", p)
		}
		seen["p"+strings.ToLower(p)] = true
	}
	for i, w := range rs.Words {
		wp := fmt.Sprintf("%s.words[%d]", path, i)
		switch {
		case !plain(w):
			c.add(wp, "a word is 1 to 100 characters, with no control or bidirectional formatting character")
		case strings.ContainsFunc(w, func(r rune) bool { return r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) }):
			c.add(wp, "%q holds a character that is not a letter, digit or _; a word ends at the first such character", w)
		case seen["w"+strings.ToLower(w)]:
			c.add(wp, "%q is listed twice", w)
		}
		seen["w"+strings.ToLower(w)] = true
	}
}

// content checks a content value (D149): a string with nothing else that
// shapes it (no target, format, default, free_form or refused_start), with
// max_bytes from 1 to MaxContentBytes. Each refused entry is plain text of
// one line, given once (case aside); a line start does not start with
// white space, since lines are compared after it.
func (c *checker) content(path string, s *Spec) {
	cr := s.Content
	if cr == nil {
		return
	}
	path += ".content"
	if s.Type != TypeString {
		c.add(path, "is for a string value")
	}
	if s.Target != "" || s.Format != "" || s.DefaultFrom != "" || s.FreeForm || s.RefusedStart != nil {
		c.add(path, "a content value cannot name a target, have a format or a default, be free_form or have refused_start")
	}
	if cr.MaxBytes < 1 || cr.MaxBytes > MaxContentBytes {
		c.add(path+".max_bytes", "is required, 1 to %d (bytes of UTF-8)", MaxContentBytes)
	}
	// No control or invisible format character (Cf, bidirectional controls
	// included): a value never holds one (D151), so such an entry could
	// never match.
	plain := func(v string) bool {
		return v != "" && len(v) <= 100 && utf8.ValidString(v) && !strings.ContainsFunc(v, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) })
	}
	seen := map[string]bool{}
	for i, v := range cr.RefusedLineStart {
		ep := fmt.Sprintf("%s.refused_line_start[%d]", path, i)
		switch {
		case !plain(v):
			c.add(ep, "an entry is one line of 1 to 100 characters, with no control or invisible format character")
		case strings.IndexFunc(v, unicode.IsSpace) == 0:
			c.add(ep, "%q starts with white space; lines are compared after their leading white space", v)
		case seen["l"+strings.ToLower(v)]:
			c.add(ep, "%q is listed twice", v)
		}
		seen["l"+strings.ToLower(v)] = true
	}
	for i, v := range cr.RefusedValues {
		ep := fmt.Sprintf("%s.refused_values[%d]", path, i)
		switch {
		case !plain(v):
			c.add(ep, "an entry is one line of 1 to 100 characters, with no control or invisible format character")
		case seen["v"+strings.ToLower(v)]:
			c.add(ep, "%q is listed twice", v)
		}
		seen["v"+strings.ToLower(v)] = true
	}
}

// fileRules checks a file value's rules (D148, D153; Spec.File): type file and
// a file block go together; the direction is in or out; the kinds are a
// subset of what the direction takes (xfer.KindsFor), each once; max_bytes
// is 1 to xfer.MaxFileBytes; a CLI pack's only (an MCP tool takes no file);
// and nothing else shapes the value (no target, format, default, free_form,
// refused_start or content). The flag-only rules (never positional,
// repeatable or gateway_only) are in flag and command.
func (c *checker) fileRules(g *Grammar, path string, s *Spec) {
	if s.Type != TypeFile {
		if s.File != nil {
			c.add(path+".file", "is only for type file")
		}
		return
	}
	if s.File == nil {
		c.add(path+".file", "a file value needs a file block: direction, kinds and max_bytes")
		return
	}
	fp := path + ".file"
	if g.Adapter != AdapterCLI {
		c.add(fp, "a file is only for a CLI pack's flag")
	}
	if s.Target != "" || s.Format != "" || s.DefaultFrom != "" || s.FreeForm || s.RefusedStart != nil || s.Content != nil {
		c.add(fp, "a file value cannot name a target, have a format or a default, be free_form, have refused_start or be content")
	}
	kinds := xfer.KindsFor(s.File.Direction)
	if kinds == nil {
		c.add(fp+".direction", "%q is not in or out", s.File.Direction)
	}
	if len(s.File.Kinds) == 0 {
		c.add(fp+".kinds", "at least one kind is needed")
	}
	seen := map[string]bool{}
	for i, k := range s.File.Kinds {
		kp := fmt.Sprintf("%s.kinds[%d]", fp, i)
		switch {
		case kinds != nil && !contains(kinds, k):
			c.add(kp, "%q is not a kind a file going %s may be (%s)", k, s.File.Direction, strings.Join(kinds, ", "))
		case seen[k]:
			c.add(kp, "%q is listed twice", k)
		}
		seen[k] = true
	}
	if s.File.MaxBytes < 1 || s.File.MaxBytes > xfer.MaxFileBytes {
		c.add(fp+".max_bytes", "is required, 1 to %d", xfer.MaxFileBytes)
	}
}

func (c *checker) command(g *Grammar, path string, cmd *Command) {
	words := strings.Fields(cmd.Path)
	if len(words) == 0 || strings.Join(words, " ") != cmd.Path {
		c.add(path+".path", "%q must be words separated by single spaces", cmd.Path)
	}
	for _, w := range words {
		if !wordRe.MatchString(w) {
			c.add(path+".path", "word %q must be lower-case letters, digits and dashes", w)
		}
	}
	if strings.TrimSpace(cmd.Summary) == "" {
		c.add(path+".summary", "is required")
	}
	c.oneOf(path+".operation", cmd.Operation, Operations)
	c.oneOf(path+".risk", cmd.Risk, Risks)
	if cmd.CacheSeconds < 0 {
		c.add(path+".cache_seconds", "must not be negative")
	}

	// Arguments. A single-dash grammar has none (D125): Go's flag package
	// stops reading flags at the first positional, and the rebuilt list
	// puts positionals before flags, so the backend would take every flag
	// after one as a positional. Deferred until a pack needs one.
	if len(cmd.Arguments) > 0 && g.SingleDash() {
		c.add(path+".arguments", "a grammar with flag_style %s takes no positional arguments: its backend stops reading flags at the first one", FlagStyleSingleDash)
	}
	argNames := map[string]bool{}
	for i, a := range cmd.Arguments {
		ap := fmt.Sprintf("%s.arguments[%d]", path, i)
		if a == nil {
			c.add(ap, "is empty")
			continue
		}
		if !argNameRe.MatchString(a.Name) {
			c.add(ap+".name", "%q must be lower-case letters, digits and underscores", a.Name)
		} else if argNames[a.Name] {
			c.add(ap+".name", "%q is listed twice", a.Name)
		}
		argNames[a.Name] = true
		c.spec(g, ap, &a.Spec)
		a.NoAtPrefix = g.AtFiles
		a.ASCIIOnly = g.ASCIIOnly
		if a.Type == TypeBool {
			c.add(ap+".type", "an argument cannot be bool")
		}
		if a.Content != nil {
			c.add(ap+".content", "is for a flag: a positional value holds no line break and may not start with a dash")
		}
		if a.Type == TypeFile {
			c.add(ap+".type", "an argument cannot be a file: a file is given to a flag, which the tg client's own table names")
		}
		if a.Required && a.DefaultFrom != "" {
			c.add(ap+".default_from", "a required argument cannot have a default")
		}
		if i < len(cmd.Arguments)-1 && !a.Required && a.DefaultFrom == "" {
			c.add(ap+".required", "only the last argument may be optional without a default")
		}
	}

	// Flags: shared flags named in use, then the command's own.
	cmd.AllFlags = nil
	used := map[string]bool{}
	for i, name := range cmd.Use {
		up := fmt.Sprintf("%s.use[%d]", path, i)
		f, ok := g.SharedFlags[name]
		switch {
		case !ok || f == nil:
			c.add(up, "%q is not in shared_flags", name)
			continue
		case used[name]:
			c.add(up, "%q is listed twice", name)
			continue
		}
		used[name] = true
		cmd.AllFlags = append(cmd.AllFlags, f)
	}
	for i, f := range cmd.Flags {
		fp := fmt.Sprintf("%s.flags[%d]", path, i)
		if f == nil {
			c.add(fp, "is empty")
			continue
		}
		f.Name = strings.TrimPrefix(f.Long, g.FlagPrefix())
		c.flag(g, fp, f)
		cmd.AllFlags = append(cmd.AllFlags, f)
	}
	if g.Adapter == AdapterMCP {
		c.mcpCommand(path, cmd)
	} else {
		if cmd.Tool != "" {
			c.add(path+".tool", "is only for MCP packs")
		}
		for _, f := range cmd.AllFlags {
			if f.Property != "" || f.GatewayValue != "" {
				c.add(path, "flag %s: property and gateway_value are only for MCP packs", f.Long)
			}
		}
	}
	c.flagsOnly(g, path, cmd)
	c.addedFlags(g, path, cmd)
	// A content value is logged as a placeholder and a digest, which only
	// the write path does (D149): on any other command its text would be
	// logged in clear.
	if cmd.Operation != "write" {
		for _, f := range cmd.AllFlags {
			if f.Content != nil {
				c.add(path, "flag %s is content, which only a write's flag may be: the text of a content value is logged as a placeholder and a digest, never in clear, and only a write logs it that way", f.Long)
			}
			// D153, D159: side_effect_free exempts a write from approval;
			// an execute's approval is never waived, and on a read it
			// would mean nothing.
			if f.SideEffectFree {
				c.add(path, "flag %s is side_effect_free, which only a write's flag may be (it exempts a dry run from approval; an execute never is exempt)", f.Long)
			}
		}
	}
	// D153 file flags, following side_effect_free's precedent: a file sent
	// to the backend only on a write (it is logged as a size and a digest,
	// and the write's approval binds it; a read is never approved); a file
	// the backend writes on a read or a write. Never on an execute or a
	// deploy: an execute's file (D159, apex run's code) is its own design.
	for _, f := range cmd.AllFlags {
		if f.File == nil {
			continue
		}
		switch {
		case cmd.Operation != "read" && cmd.Operation != "write":
			c.add(path, "flag %s is a file, which only a read's or a write's flag may be", f.Long)
		case f.File.Direction == xfer.DirIn && cmd.Operation != "write":
			c.add(path, "flag %s is a file going in, which only a write's flag may be: what it sends is logged as a size and a digest and bound by the write's approval", f.Long)
		}
	}
	longs, shorts, names := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, f := range cmd.AllFlags {
		if longs[f.Long] {
			c.add(path, "flag %s is defined twice", f.Long)
		}
		if f.Short != "" && shorts[f.Short] {
			c.add(path, "short flag %s is used by two flags", f.Short)
		}
		if names[f.Name] {
			c.add(path, "flag name %q is used by two flags", f.Name)
		}
		longs[f.Long], names[f.Name] = true, true
		if f.Short != "" {
			shorts[f.Short] = true
		}
	}

	// Target sources.
	tp := path + ".target.from"
	if cmd.Target.Required && len(cmd.Target.From) == 0 {
		c.add(tp, "a required target needs at least one source")
	}
	seen := map[string]bool{}
	sawValueSource, sawHint := false, false
	for i, src := range cmd.Target.From {
		sp := fmt.Sprintf("%s[%d]", tp, i)
		if seen[src] {
			c.add(sp, "%q is listed twice", src)
		}
		seen[src] = true
		kind, name, _ := strings.Cut(src, ":")
		switch kind {
		case "flag":
			f := cmd.FlagByName(name)
			switch {
			case f == nil:
				c.add(sp, "%q: the command has no flag named %q", src, name)
			case f.Target == "":
				c.add(sp, "%q: flag %s does not name a target", src, f.Long)
			case f.Repeatable || f.Forbidden != "" || f.GatewayOnly:
				c.add(sp, "%q: a target flag cannot be repeatable, forbidden or gateway_only", src)
			}
			if sawHint {
				c.add(sp, "%q: flag and argument sources must come before hints", src)
			}
			sawValueSource = true
		case "argument":
			a := cmd.ArgumentByName(name)
			switch {
			case a == nil:
				c.add(sp, "%q: the command has no argument named %q", src, name)
			case a.Target == "":
				c.add(sp, "%q: argument %s does not name a target", src, name)
			}
			if sawHint {
				c.add(sp, "%q: flag and argument sources must come before hints", src)
			}
			sawValueSource = true
		case "hint":
			if !contains(Hints, name) {
				c.add(sp, "%q: unknown hint; known hints are %s", src, strings.Join(Hints, ", "))
			}
			if !sawValueSource {
				c.add(sp, "%q: a hint needs a flag or argument source before it to carry its value to the backend", src)
			}
			sawHint = true
		default:
			c.add(sp, "%q must be flag:<name>, argument:<name> or hint:<name>", src)
		}
	}
	// The command is marked free-form exactly when one of its values is, so
	// the catalog can never hide one.
	freeForm := false
	for _, f := range cmd.AllFlags {
		freeForm = freeForm || f.FreeForm
	}
	for _, a := range cmd.Arguments {
		freeForm = freeForm || (a != nil && a.FreeForm)
	}
	switch {
	case freeForm && !cmd.FreeForm:
		c.add(path+".free_form", "a flag or argument of the command is free_form, so the command must be marked free_form: true")
	case cmd.FreeForm && !freeForm:
		c.add(path+".free_form", "the command is marked free_form but none of its flags or arguments is")
	}
	// Primary sources name primary kinds; a command whose primary kind has
	// secondary kinds must say which one it acts in (D56), so a project or
	// space whitelist can never be skipped by leaving the level out.
	primaryKinds := map[string]bool{}
	for _, src := range cmd.Target.From {
		spec := sourceSpec(cmd, src)
		if spec == nil || spec.Target == "" {
			continue
		}
		primaryKinds[spec.Target] = true
		if parentOf(g, spec.Target) != "" {
			c.add(tp, "%q names %s, a secondary kind; list it under target.secondary", src, spec.Target)
		}
		if spec.Format == "jira-issue" || spec.Format == "jira-issue-key" {
			c.add(tp, "%q: an issue key names a project only as a secondary target", src)
		}
	}
	sec := cmd.Target.Secondary
	secSeen := map[string]bool{}
	if sec == nil {
		for k := range primaryKinds {
			if children := childKinds(g, k); len(children) > 0 {
				c.add(path+".target.secondary", "the command's target is a %s, which has secondary kinds (%s); say which one the command acts in, with from: [] when it can never name one", k, strings.Join(children, ", "))
			}
		}
	} else {
		c.secondary(g, path+".target.secondary", cmd, sec, primaryKinds, secSeen)
	}

	// Anything that names a target must be a target source of its level, so
	// that policy sees every target the backend is told about.
	listed := func(src, kind string) bool {
		if parentOf(g, kind) == "" {
			return seen[src]
		}
		return sec != nil && sec.Kind == kind && secSeen[src]
	}
	for _, f := range cmd.AllFlags {
		if f.Target != "" && !listed("flag:"+f.Name, f.Target) {
			c.add(tp, "flag %s names a target (%s) but is not listed as a source of its level", f.Long, f.Target)
		}
	}
	for _, a := range cmd.Arguments {
		if a != nil && a.Target != "" && !listed("argument:"+a.Name, a.Target) {
			c.add(tp, "argument %s names a target (%s) but is not listed as a source of its level", a.Name, a.Target)
		}
	}
	c.backendTemplate(g, path, cmd)
	c.result(g, path, cmd)
}

// Result templates (D146, D149). Fixed text of stdout_url is a URL path's
// plain characters; of ref, those and a few separators ("!" of a merge
// request, "#" of an issue). Neither holds a space, "%", "?", "\" or a
// control character.
var (
	resultURLTextRe = regexp.MustCompile(`^[A-Za-z0-9/_.~-]+$`)
	resultRefTextRe = regexp.MustCompile(`^[A-Za-z0-9/_.~!#@:-]+$`)
)

// result checks a command's result block (D146, D149): a CLI write's; a
// stdout_url path template that starts with "/", holds {id} exactly once
// and otherwise names values of the command; a ref template with {id}
// exactly once and the same placeholders; and check_with, when given, a
// read of the same grammar.
func (c *checker) result(g *Grammar, path string, cmd *Command) {
	r := cmd.Result
	if r == nil {
		return
	}
	rp := path + ".result"
	switch {
	case g.Adapter != AdapterCLI:
		c.add(rp, "is for CLI packs: the core reads a CLI write's standard output")
		return
	case cmd.Operation != "write":
		c.add(rp, "is for write commands: only a write makes something the log names")
		return
	}
	// The placeholders of stdout_url: ref may name only these, so the
	// reference carries only values the URL also proved.
	inURL := map[string]bool{}
	check := func(field, tmpl string, textRe *regexp.Regexp) {
		fp := rp + "." + field
		if tmpl == "" {
			c.add(fp, "is required")
			return
		}
		if len(tmpl) > 200 {
			c.add(fp, "is at most 200 characters")
			return
		}
		parts, ok := ResultParts(tmpl)
		if !ok {
			c.add(fp, "%q: a brace must be part of a placeholder {name} of lower-case letters, digits, dashes or underscores", tmpl)
			return
		}
		for _, p := range parts {
			if p.Name == "" {
				continue
			}
			if field == "stdout_url" {
				inURL[p.Name] = true
			} else if !inURL[p.Name] && p.Name != ResultIDName {
				c.add(fp, "%q: {%s} is not in stdout_url; the reference carries only values the URL also shows", tmpl, p.Name)
			}
		}
		ids := 0
		for i, p := range parts {
			switch {
			case p.Name == ResultIDName:
				ids++
			case p.Name != "":
				c.resultValue(fp, cmd, p.Name)
			case !textRe.MatchString(p.Text):
				c.add(fp, "%q: the fixed text %q holds a character a result template does not take", tmpl, p.Text)
			}
			if i > 0 && p.Name != "" && parts[i-1].Name != "" {
				c.add(fp, "%q: two placeholders stand side by side, so where one ends cannot be told", tmpl)
			}
		}
		if ids != 1 {
			c.add(fp, "%q: {%s}, the new object's number, must stand exactly once", tmpl, ResultIDName)
		}
		if field == "stdout_url" && (parts[0].Name != "" || !strings.HasPrefix(parts[0].Text, "/") || strings.Contains(tmpl, "//")) {
			c.add(fp, "%q: a URL path starts with one / and holds no //", tmpl)
		}
	}
	check("stdout_url", r.StdoutURL, resultURLTextRe)
	check("ref", r.Ref, resultRefTextRe)
	if r.CheckWith != "" {
		rc := g.FindCommand(r.CheckWith)
		switch {
		case rc == nil:
			c.add(rp+".check_with", "%q is not a command of the grammar", r.CheckWith)
		case rc.Operation != "read":
			c.add(rp+".check_with", "%q is a %s; the gateway names a read to check with", r.CheckWith, rc.Operation)
		}
	}
}

// resultValue checks a result template's placeholder that names a value of
// the command, on added_flags[].from's terms: one flag (by reference name)
// or argument, whose value is one checked value (not bool, json,
// repeatable, forbidden, gateway_only, free_form or content, and a string
// only with a format), so the text the core compares is a shape the grammar
// checked.
func (c *checker) resultValue(fp string, cmd *Command, name string) {
	f, a := cmd.TemplateValue(name)
	var spec *Spec
	var what string
	switch {
	case f == nil && a == nil:
		c.add(fp, "{%s} names no flag or argument of the command (a flag by its reference name: the shared_flags key, or the long name without its dashes)", name)
		return
	case f != nil && a != nil:
		c.add(fp, "{%s} names both a flag and an argument; rename one", name)
		return
	case f != nil:
		spec, what = &f.Spec, "flag "+f.Long
		if f.Repeatable || f.Forbidden != "" || f.GatewayOnly {
			c.add(fp, "{%s}: %s is repeatable, forbidden or gateway_only; a placeholder takes one value the caller gave", name, what)
		}
	default:
		spec, what = &a.Spec, "argument "+a.Name
	}
	switch {
	case spec.Type == TypeBool || spec.Type == TypeJSON || spec.Type == TypeFile:
		c.add(fp, "{%s}: %s is a %s; a placeholder takes a string, int, enum or date value", name, what, spec.Type)
	case spec.FreeForm || spec.Content != nil:
		c.add(fp, "{%s}: %s is free_form or content; a placeholder takes a value whose shape the grammar checks", name, what)
	case spec.Type == TypeString && spec.Format == "":
		c.add(fp, "{%s}: %s is a string with no format; a placeholder takes a value whose shape the grammar checks", name, what)
	}
}

// writeContract checks every write command of the pack's loaded grammars
// (D146), each problem named in its grammar file. It runs once the grammars
// are loaded, as the onboarding check does, so a write that breaks the
// contract is reported beside anything else that names it (onboarding's
// "is a write command").
func (c *checker) writeContract(p *Pack) {
	for _, ref := range p.Grammars {
		if ref.Grammar == nil {
			continue // its own errors are reported
		}
		gc := &checker{file: ref.Grammar.File}
		for i, cmd := range ref.Grammar.Commands {
			if cmd != nil && cmd.Operation == "write" {
				gc.writeCommand(fmt.Sprintf("commands[%d]", i), cmd)
			}
		}
		c.errs = append(c.errs, gc.errs...)
	}
}

// operationsAgree refuses a pack in which one command path has different
// operations in two of its grammars (a read in one, a write in another):
// the catalog keeps one row per path, taken from the first grammar that has
// it, so review, the write's reason and the rule that a bundle, onboarding
// or a policy file never enables a write would see one operation while a
// connection pinned to the other grammar runs the other (D146). The error
// names the path, both grammars and both operations.
func (c *checker) operationsAgree(p *Pack) {
	type first struct{ file, op string }
	seen := map[string]first{}
	for _, ref := range p.Grammars {
		if ref.Grammar == nil {
			continue
		}
		for i, cmd := range ref.Grammar.Commands {
			if cmd == nil {
				continue
			}
			f, ok := seen[cmd.Path]
			if !ok {
				seen[cmd.Path] = first{ref.File, cmd.Operation}
				continue
			}
			if f.op != cmd.Operation {
				gc := &checker{file: ref.Grammar.File}
				gc.add(fmt.Sprintf("commands[%d].operation", i), "%q is %s here and %s in %s; a command has one operation in every grammar of a pack (give the other a new path)",
					cmd.Path, cmd.Operation, f.op, f.file)
				c.errs = append(c.errs, gc.errs...)
			}
		}
	}
}

// writeCommand checks the contract of a write (D146): a required target,
// which the per-target write whitelist checks; no value taken from a client
// hint (neither the target nor a default), so every value of a write is one
// the caller typed; never cached; risk high or critical. execute and deploy
// are not checked here: the core refuses them whatever their grammar says.
func (c *checker) writeCommand(path string, cmd *Command) {
	if !cmd.Target.Required {
		c.add(path+".target.required", "a write must have a required target: the write whitelist checks it")
	}
	for i, src := range cmd.Target.From {
		if strings.HasPrefix(src, "hint:") {
			c.add(fmt.Sprintf("%s.target.from[%d]", path, i), "%q: a write's target is typed by the caller, never taken from a client hint", src)
		}
	}
	for _, f := range cmd.AllFlags {
		if f.DefaultFrom != "" {
			c.add(path, "flag %s of a write has default_from %q; every value of a write is typed by the caller, never taken from a client hint", f.Long, f.DefaultFrom)
		}
	}
	for _, a := range cmd.Arguments {
		if a != nil && a.DefaultFrom != "" {
			c.add(path, "argument %s of a write has default_from %q; every value of a write is typed by the caller, never taken from a client hint", a.Name, a.DefaultFrom)
		}
	}
	if cmd.CacheSeconds != 0 {
		c.add(path+".cache_seconds", "a write is never cached: it must be 0")
	}
	if !contains(WriteRisks, cmd.Risk) {
		c.add(path+".risk", "%q: a write is %s risk", cmd.Risk, strings.Join(WriteRisks, " or "))
	}
}

// Backend templates (D138). A fixed word is a plain word or a flag name;
// a fixed endpoint segment, query name or query value is plain text that
// percent-encoding leaves as it is, so a template can never hold a ":"
// (glab api's placeholders, a "://" that makes the endpoint a URL), "/",
// "?", "&", "=", "%" or "#" of its own.
var (
	templateWordRe    = regexp.MustCompile(`^-{0,2}[A-Za-z0-9][A-Za-z0-9_.-]*$`)
	templateSegmentRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)
	templateNameRe    = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	templateValueRe   = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
)

// backendTemplate checks a command's backend template (D138): a CLI
// command of a GNU-style grammar with a required target from exactly one
// flag or argument (hints may follow), no free-form value, no added flag
// and not flags-only; fixed words that are not the command's own flags;
// placeholders that each name a declared flag or argument, used once, of a
// type whose canonical text says exactly what was checked; and every value
// the caller can give placed in the template, so nothing is dropped
// silently.
func (c *checker) backendTemplate(g *Grammar, path string, cmd *Command) {
	t := cmd.Backend
	if t == nil {
		return
	}
	bp := path + ".backend"
	switch {
	case g.Adapter != AdapterCLI:
		c.add(bp, "is for CLI packs: a template builds a backend argument list")
		return
	case g.SingleDash():
		c.add(bp, "is not for a grammar with flag_style %s (not needed yet)", FlagStyleSingleDash)
		return
	}
	if cmd.FlagsOnly {
		c.add(bp, "a templated command is typed with its command words; it cannot be flags-only")
	}
	if len(cmd.AddedFlags) > 0 {
		c.add(bp, "a templated command's list is the template alone; give fixed words in backend.args, not added_flags")
	}
	if cmd.FreeForm {
		c.add(bp, "a templated command takes no free_form value: every value it fills is typed and checked")
	}
	// The target: required, from one flag or argument (a hint goes into it),
	// and that value is a segment of the endpoint.
	var targetSrc string // flag:<name> or argument:<name>
	for _, src := range cmd.Target.From {
		kind, _, _ := strings.Cut(src, ":")
		if kind == "flag" || kind == "argument" {
			if targetSrc != "" {
				c.add(bp, "a templated command takes its target from one flag or argument; %q and %q are both sources", targetSrc, src)
			}
			targetSrc = src
		}
	}
	if !cmd.Target.Required || targetSrc == "" {
		c.add(bp, "a templated command needs a required target from a flag or argument, which the endpoint names")
	}

	// Fixed words.
	if len(t.Args) == 0 || len(t.Args) > 16 {
		c.add(bp+".args", "lists 1 to 16 fixed words")
	}
	for i, w := range t.Args {
		wp := fmt.Sprintf("%s.args[%d]", bp, i)
		switch {
		case !templateWordRe.MatchString(w):
			c.add(wp, "%q must be a plain word or a flag name (letters, digits, _, . and -; no placeholder)", w)
		case i == 0 && strings.HasPrefix(w, "-"):
			c.add(wp, "%q: the first word is the backend's command word, not a flag", w)
		case strings.HasPrefix(w, "-") && (cmd.FlagByLong(w) != nil || cmd.FlagByShort(w) != nil):
			c.add(wp, "%q is also a flag of the command: a fixed word is never one the caller can give", w)
		}
	}

	// Placeholders: each names one declared value, used once.
	used := map[string]bool{}
	type place struct {
		f       *Flag
		a       *Argument
		segment bool
	}
	source := func(p *place) string {
		if p.f != nil {
			return "flag:" + p.f.Name
		}
		return "argument:" + p.a.Name
	}
	resolve := func(ep, name string, segment bool) *place {
		f, a := cmd.TemplateValue(name)
		switch {
		case f == nil && a == nil:
			c.add(ep, "placeholder {%s} names no flag or argument of the command", name)
			return nil
		case f != nil && a != nil:
			c.add(ep, "placeholder {%s} names both a flag and an argument; rename one", name)
			return nil
		case used[name]:
			c.add(ep, "placeholder {%s} is used twice", name)
			return nil
		case f != nil && f.Type == TypeFile:
			// D153: a file's path exists only in the run's folder; it is
			// never part of an endpoint.
			c.add(ep, "placeholder {%s} is a file flag, which a backend template cannot carry", name)
			return nil
		}
		used[name] = true
		return &place{f: f, a: a, segment: segment}
	}
	var places []*place
	if len(t.Endpoint) < 2 || len(t.Endpoint) > 32 {
		c.add(bp+".endpoint", "lists 2 to 32 segments")
	}
	targetInEndpoint := false
	for i, s := range t.Endpoint {
		sp := fmt.Sprintf("%s.endpoint[%d]", bp, i)
		if name, ok := TemplatePlaceholder(s); ok {
			if i == 0 {
				c.add(sp, "the first segment is fixed text, so the endpoint never starts with a value")
			}
			if p := resolve(sp, name, true); p != nil {
				places = append(places, p)
				targetInEndpoint = targetInEndpoint || source(p) == targetSrc
			}
			continue
		}
		if !templateSegmentRe.MatchString(s) {
			c.add(sp, "%q must be fixed text of letters, digits, _, . and - (not starting with . or -) or a placeholder {name}", s)
		}
	}
	if targetSrc != "" && !targetInEndpoint {
		c.add(bp+".endpoint", "must name the command's target (%s) in a segment, so the endpoint reaches the target the whitelist checked", targetSrc)
	}
	if len(t.Query) > 16 {
		c.add(bp+".query", "lists at most 16 parameters")
	}
	names := map[string]bool{}
	for i, q := range t.Query {
		qp := fmt.Sprintf("%s.query[%d]", bp, i)
		if q == nil {
			c.add(qp, "is empty")
			continue
		}
		if !templateNameRe.MatchString(q.Name) {
			c.add(qp+".name", "%q must be lower-case letters, digits and _, starting with a letter", q.Name)
		} else if names[q.Name] {
			c.add(qp+".name", "%q is listed twice", q.Name)
		}
		names[q.Name] = true
		if name, ok := TemplatePlaceholder(q.Value); ok {
			if p := resolve(qp+".value", name, false); p != nil {
				places = append(places, p)
			}
			continue
		}
		if !templateValueRe.MatchString(q.Value) {
			c.add(qp+".value", "%q must be fixed text of letters, digits, _, . and - or a placeholder {name}", q.Value)
		}
	}

	// What may fill a placeholder.
	for _, p := range places {
		var spec *Spec
		var what string
		// The target is always there: the target is required.
		required := source(p) == targetSrc && cmd.Target.Required
		if p.f != nil {
			spec, what = &p.f.Spec, "flag "+p.f.Long
			required = required || p.f.Required
			switch {
			case p.f.Repeatable:
				c.add(bp, "%s is repeatable; a placeholder takes one value", what)
			case p.f.Forbidden != "" || p.f.GatewayOnly:
				c.add(bp, "%s is forbidden or gateway_only; a placeholder takes a value the caller gives", what)
			}
		} else {
			spec, what = &p.a.Spec, "argument "+p.a.Name
			required = required || p.a.Required
		}
		if spec.Content != nil {
			c.add(bp, "%s is content; a placeholder takes a value of one line and a checked shape", what)
		}
		switch spec.Type {
		case TypeString:
			if spec.Format == "" && spec.MaxLength == nil {
				c.add(bp, "%s fills a placeholder: a string needs a format or a max_length", what)
			}
		case TypeInt, TypeEnum:
		case TypeBool:
			if p.segment {
				c.add(bp, "%s is a bool: it can fill a query parameter (true, or left out), not a segment", what)
			}
		default:
			c.add(bp, "%s is a %s; a placeholder takes a string, int, enum or (in a parameter) bool", what, spec.Type)
		}
		if p.segment {
			// A segment is always there, and its value is one the format,
			// the type or the list says, never "." or "..".
			if !required {
				c.add(bp, "%s fills a segment of the endpoint, so it must be required (or the command's required target)", what)
			}
			if spec.Type == TypeString && spec.Format == "" {
				c.add(bp, "%s fills a segment of the endpoint: a string there needs a format", what)
			}
		}
	}
	// Every value the caller can give is placed, so none is dropped
	// silently.
	for _, f := range cmd.AllFlags {
		if f.Forbidden == "" && !used[f.Name] {
			c.add(bp, "flag %s is not in the template: a templated command places every value the caller can give (forbid it, or leave it out of the grammar)", f.Long)
		}
	}
	for _, a := range cmd.Arguments {
		if a != nil && !used[a.Name] {
			c.add(bp, "argument %s is not in the template: a templated command places every value the caller can give", a.Name)
		}
	}
}

// secondary checks a command's secondary target (D56): a secondary kind of
// the pack whose parent is the command's primary kind, and flag or argument
// sources only, each with a format, so the value the whitelist sees is one
// the grammar itself checked.
func (c *checker) secondary(g *Grammar, path string, cmd *Command, sec *SecondaryTarget, primaryKinds map[string]bool, seen map[string]bool) {
	parent := parentOf(g, sec.Kind)
	switch {
	case sec.Kind == "":
		c.add(path+".kind", "is required")
	case !hasKind(g, sec.Kind):
		c.add(path+".kind", "%q is not a target kind of this pack", sec.Kind)
	case parent == "":
		c.add(path+".kind", "%q is a primary kind; a secondary target names a kind with a parent", sec.Kind)
	}
	if len(cmd.Target.From) == 0 {
		c.add(path, "a command with no primary target cannot have a secondary one")
	}
	for k := range primaryKinds {
		if parent != "" && k != parent {
			c.add(path+".kind", "%s is inside %s, but the command's target can be a %s", sec.Kind, parent, k)
		}
	}
	if sec.Required && len(sec.From) == 0 {
		c.add(path+".from", "a required secondary target needs at least one source")
	}
	for i, src := range sec.From {
		sp := fmt.Sprintf("%s.from[%d]", path, i)
		if seen[src] {
			c.add(sp, "%q is listed twice", src)
		}
		seen[src] = true
		kind, name, _ := strings.Cut(src, ":")
		var spec *Spec
		switch kind {
		case "flag":
			f := cmd.FlagByName(name)
			if f == nil {
				c.add(sp, "%q: the command has no flag named %q", src, name)
				continue
			}
			if f.Repeatable || f.Forbidden != "" || f.GatewayOnly {
				c.add(sp, "%q: a target flag cannot be repeatable, forbidden or gateway_only", src)
			}
			spec = &f.Spec
		case "argument":
			a := cmd.ArgumentByName(name)
			if a == nil {
				c.add(sp, "%q: the command has no argument named %q", src, name)
				continue
			}
			spec = &a.Spec
		default:
			c.add(sp, "%q must be flag:<name> or argument:<name>; a secondary target is never taken from a hint", src)
			continue
		}
		switch {
		case spec.Target != sec.Kind:
			c.add(sp, "%q does not name a %s; give it target: %s", src, sec.Kind, sec.Kind)
		case spec.DefaultFrom != "":
			c.add(sp, "%q: a secondary target is typed by the caller, never filled from a hint", src)
		case spec.Format == "":
			c.add(sp, "%q: a secondary target source needs a format, so the value the whitelist sees is one the grammar checked", src)
		case kindFormat(g, sec.Kind) != "" && ValueFormat(spec.Format) != kindFormat(g, sec.Kind):
			c.add(sp, "%q names a %s of format %s, but the pack says a %s is a %s (targets[].format)", src, sec.Kind, ValueFormat(spec.Format), sec.Kind, kindFormat(g, sec.Kind))
		}
	}
}

// kindFormat returns the format a target kind of the grammar's pack
// declares (TargetKind.Format), or "".
func kindFormat(g *Grammar, kind string) string {
	for _, t := range g.Targets {
		if t.Kind == kind {
			return t.Format
		}
	}
	return ""
}

// sourceSpec returns the spec of a flag:<name> or argument:<name> source,
// or nil.
func sourceSpec(cmd *Command, src string) *Spec {
	kind, name, _ := strings.Cut(src, ":")
	switch kind {
	case "flag":
		if f := cmd.FlagByName(name); f != nil {
			return &f.Spec
		}
	case "argument":
		if a := cmd.ArgumentByName(name); a != nil {
			return &a.Spec
		}
	}
	return nil
}

func hasKind(g *Grammar, kind string) bool {
	for _, t := range g.Targets {
		if t.Kind == kind {
			return true
		}
	}
	return false
}

// parentOf returns the parent of a target kind of the grammar's pack, or "".
func parentOf(g *Grammar, kind string) string {
	for _, t := range g.Targets {
		if t.Kind == kind {
			return t.Parent
		}
	}
	return ""
}

// childKinds lists the secondary kinds whose parent is kind.
func childKinds(g *Grammar, kind string) []string {
	var out []string
	for _, t := range g.Targets {
		if t.Parent == kind {
			out = append(out, t.Kind)
		}
	}
	return out
}

// longName checks a long flag name: --name, or -name in a single-dash
// grammar (D125).
func (c *checker) longName(g *Grammar, path, long string) {
	switch {
	case g.SingleDash() && !singleDashRe.MatchString(long):
		c.add(path, "%q must be - followed by a lower-case letter or digit, then letters, digits and dashes: the grammar's flag_style is %s, so names are written as the backend documents them (-name)", long, FlagStyleSingleDash)
	case !g.SingleDash() && !longRe.MatchString(long):
		c.add(path, "%q must be -- followed by a lower-case letter or digit, then letters, digits and dashes", long)
	}
}

// shortName checks a short flag name: one dash and one letter or digit;
// none in a single-dash grammar (D125), where Go's flag package has no
// short forms and a one-letter flag is a long name, -x.
func (c *checker) shortName(g *Grammar, path, short string) {
	switch {
	case short == "":
	case g.SingleDash():
		c.add(path, "a grammar with flag_style %s has no short flags: its backend reads -x as the long name x; give the flag long: %s instead", FlagStyleSingleDash, short)
	case !shortRe.MatchString(short):
		c.add(path, "%q must be one dash and one letter or digit", short)
	}
}

func (c *checker) flag(g *Grammar, path string, f *Flag) {
	c.longName(g, path+".long", f.Long)
	c.shortName(g, path+".short", f.Short)
	if f.Forbidden != "" && f.GatewayOnly {
		c.add(path, "a flag cannot be both forbidden and gateway_only")
	}
	if f.Repeatable && f.Type == TypeBool {
		c.add(path+".repeatable", "a bool flag cannot be repeatable")
	}
	if f.DefaultFrom != "" && (f.Repeatable || f.Forbidden != "" || f.GatewayOnly) {
		c.add(path+".default_from", "a repeatable, forbidden or gateway_only flag cannot have a default")
	}
	if f.Required {
		switch {
		case g.Adapter == AdapterMCP:
			c.add(path+".required", "a tool's required properties are not repeated in the grammar (the server refuses a call without one); required is for CLI packs")
		case f.Forbidden != "" || f.GatewayOnly:
			c.add(path+".required", "a forbidden or gateway_only flag cannot be required: the caller could never give it")
		case f.DefaultFrom != "":
			c.add(path+".required", "a required flag cannot have a default")
		}
	}
	f.NoAtPrefix = g.AtFiles
	f.ASCIIOnly = g.ASCIIOnly
	if f.FreeForm && (f.Forbidden != "" || f.GatewayOnly) {
		c.add(path+".free_form", "a forbidden or gateway_only flag cannot be free_form")
	}
	if f.Repeatable && f.Type == TypeJSON {
		c.add(path+".repeatable", "a json flag cannot be repeatable; a list is a json value of type array")
	}
	switch {
	case f.MaxCount == 0:
	case !f.Repeatable || f.Forbidden != "" || f.GatewayOnly:
		c.add(path+".max_count", "max_count caps how often a repeatable flag the caller gives may be repeated; this flag is not one")
	case f.MaxCount < 2 || f.MaxCount > MaxFlagCount:
		c.add(path+".max_count", "must be 2 to %d (a flag given once at most is not repeatable)", MaxFlagCount)
	}
	if f.Content != nil && (f.Repeatable || f.Forbidden != "" || f.GatewayOnly) {
		c.add(path+".content", "a content flag is given once by the caller: it cannot be repeatable, forbidden or gateway_only")
	}
	if f.Type == TypeFile && (f.Repeatable || f.GatewayOnly) {
		c.add(path+".file", "a file flag is given once by the caller: it cannot be repeatable or gateway_only")
	}
	// D153 dry run: a switch the caller gives that makes the backend change
	// nothing. The command check refuses it on anything but a write.
	if f.SideEffectFree && (f.Type != TypeBool || f.Repeatable || f.Forbidden != "" || f.GatewayOnly || f.Required || g.Adapter != AdapterCLI) {
		c.add(path+".side_effect_free", "marks a dry-run switch the caller gives: a bool flag of a CLI pack, not repeatable, forbidden, gateway_only or required")
	}
	switch {
	case f.GatewayValue == "":
		if f.GatewayOnly && g.Adapter == AdapterMCP {
			c.add(path+".gateway_value", "a gateway_only flag of an MCP pack says what the gateway sets it to (work_folder)")
		}
	case f.GatewayValue != GatewayValueWorkFolder:
		c.add(path+".gateway_value", "%q is not %s", f.GatewayValue, GatewayValueWorkFolder)
	case !f.GatewayOnly:
		c.add(path+".gateway_value", "only a gateway_only flag has a gateway_value")
	case f.Type != TypeString || f.Repeatable || f.Format != "" || f.Target != "" || f.DefaultFrom != "":
		c.add(path+".gateway_value", "a work folder goes into a plain string flag: not repeatable, no format, target or default")
	}
	c.spec(g, path, &f.Spec)
}

// jsonSchema checks a json value's schema: its top-level type, one
// or more known names, each once. Nothing else of a schema is kept.
func (c *checker) jsonSchema(path string, s *JSONSchema) {
	if len(s.Type) == 0 {
		c.add(path+".type", "is required")
	}
	seen := map[string]bool{}
	for i, t := range s.Type {
		if !contains(JSONTypeNames, t) {
			c.add(fmt.Sprintf("%s.type[%d]", path, i), "%q is not one of %s", t, strings.Join(JSONTypeNames, ", "))
		}
		if seen[t] {
			c.add(fmt.Sprintf("%s.type[%d]", path, i), "%q is listed twice", t)
		}
		seen[t] = true
	}
}

func (c *checker) spec(g *Grammar, path string, s *Spec) {
	if !contains(Types, s.Type) {
		c.add(path+".type", "%q is not one of %s", s.Type, strings.Join(Types, ", "))
	}
	if s.Type == TypeJSON {
		// One JSON value, checked against its declared types only (D50),
		// so it is always free-form, and nothing else applies to it.
		if s.JSONSchema == nil {
			c.add(path+".json_schema", "a json value needs json_schema: the types it is checked against")
		} else {
			c.jsonSchema(path+".json_schema", s.JSONSchema)
		}
		if !s.FreeForm {
			c.add(path+".free_form", "a json value is passed on without the gateway looking inside it beyond its types, so it must be free_form: true")
		}
	} else if s.JSONSchema != nil {
		c.add(path+".json_schema", "is only for type json")
	}
	if s.Type == TypeEnum {
		if len(s.Values) == 0 {
			c.add(path+".values", "an enum needs at least one value")
		}
		vals := map[string]bool{}
		for i, v := range s.Values {
			if v == "" || strings.TrimSpace(v) != v {
				c.add(fmt.Sprintf("%s.values[%d]", path, i), "%q is empty or has spaces at an end", v)
			}
			if vals[v] {
				c.add(fmt.Sprintf("%s.values[%d]", path, i), "%q is listed twice", v)
			}
			vals[v] = true
			if g.ASCIIOnly {
				c.ascii(fmt.Sprintf("%s.values[%d]", path, i), v)
			}
		}
	} else if len(s.Values) > 0 {
		c.add(path+".values", "only an enum has values")
	}
	if (s.Min != nil || s.Max != nil) && s.Type != TypeInt {
		c.add(path, "min and max are only for int")
	}
	if s.Min != nil && s.Max != nil && *s.Min > *s.Max {
		c.add(path+".min", "is greater than max")
	}
	if s.MaxLength != nil {
		if s.Type != TypeString {
			c.add(path+".max_length", "is only for string")
		} else if *s.MaxLength <= 0 {
			c.add(path+".max_length", "must be greater than 0")
		}
	}
	if s.Format != "" {
		if s.Type != TypeString {
			c.add(path+".format", "is only for string")
		}
		c.oneOf(path+".format", s.Format, Formats)
	}
	if s.Target != "" {
		found := false
		for _, t := range g.Targets {
			if t.Kind == s.Target {
				found = true
			}
		}
		if !found {
			c.add(path+".target", "%q is not a target kind of this pack", s.Target)
		}
	}
	if s.FreeForm {
		if s.Type != TypeString && s.Type != TypeJSON {
			c.add(path+".free_form", "only a string or a json value can be free_form")
		}
		if s.Target != "" || s.DefaultFrom != "" || s.Format != "" {
			c.add(path+".free_form", "a free_form value cannot name a target, have a default or a format")
		}
	}
	c.refusedStart(path, s)
	c.content(path, s)
	c.fileRules(g, path, s)
	if s.DefaultFrom != "" {
		kind, name, _ := strings.Cut(s.DefaultFrom, ":")
		if kind != "hint" || !contains(Hints, name) {
			c.add(path+".default_from", "%q must be hint:<name> with one of %s", s.DefaultFrom, strings.Join(Hints, ", "))
		}
		if s.Type == TypeBool {
			c.add(path+".default_from", "a bool cannot have a default")
		}
	}
}

// Credentials in a core that runs in a container (docker mode). There
// the developer's own login in their profile is out of reach, so every
// connection runs on a credential reference that supplies its secrets: a
// pack's credential variables (MCP packs, gcx, rd) or, for a CLI pack that
// declares none, its isolated route's secret variable
// (connection.credential.isolated.secret_env: glab's GITLAB_TOKEN).

// IsolatedSecret is the variable a connection's credential reference fills
// in a container for a pack that declares no credential variables: its
// isolated route's secret variable, or "".
func (p *Pack) IsolatedSecret() string {
	if p.HasCredentialVariables() {
		return ""
	}
	return p.Connection.Credential.Isolated.SecretEnv
}

// ImportSecret is the variable a connection's credential reference fills in
// a container for a pack whose isolated route imports a login (sf's
// SFDX_AUTH_URL), or "". It goes only to the import's standard input.
func (p *Pack) ImportSecret() string {
	if p.HasCredentialVariables() || p.Connection.Credential.Isolated.Import == nil {
		return ""
	}
	return p.Connection.Credential.Isolated.Import.Secret
}

// ContainerVariable reports whether a connection's credential reference may
// supply the named variable in a container: the import's secret, the
// isolated secret variable and its optional companions (twg's
// TWG_USER), or a credential variable.
func (p *Pack) ContainerVariable(name string) bool {
	if s := p.ImportSecret(); s != "" {
		return name == s
	}
	if s := p.IsolatedSecret(); s != "" {
		return name == s || slices.Contains(p.Connection.Credential.Isolated.OptionalEnv, name)
	}
	return p.HasCredentialVariables() && p.CredentialVariable(name)
}

// ContainerRequired lists the variables a connection's credential reference
// must supply in a container by name (a pack with OneOf sets requires one
// whole set, checked by OneOfProblem).
func (p *Pack) ContainerRequired() []string {
	if s := p.ImportSecret(); s != "" {
		return []string{s}
	}
	if s := p.IsolatedSecret(); s != "" {
		return []string{s}
	}
	return p.Connection.Credential.Variables
}

// ContainerProblem says why the pack cannot run in a container, or "": the
// pack says it is not available there (container.refused), or it is a CLI
// pack with neither credential variables nor an isolated secret variable
// nor a login import, so no credential the developer supplies could reach
// it.
func (p *Pack) ContainerProblem() string {
	if r := p.ContainerRefusal(); r != "" {
		return r
	}
	if p.HasCredentialVariables() || p.Connection.Credential.Isolated.SecretEnv != "" || p.Connection.Credential.Isolated.Import != nil {
		return ""
	}
	if p.Connection.Credential.Isolated.ConfigDirEnv == "" {
		return fmt.Sprintf("pack %s declares no isolated route and no credential variables, so a core in a container has no credential to run it with", p.ID)
	}
	return fmt.Sprintf("pack %s's isolated route names no secret variable (connection.credential.isolated.secret_env) or login import, and the pack declares no credential variables, so a core in a container has no credential to run it with", p.ID)
}
