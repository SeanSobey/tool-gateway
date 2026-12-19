// Package config loads config.yaml from the state folder: where the packs
// are and how long the core may sit idle. Connections live in the database;
// an older file that still lists them can be read once, with
// LoadLegacy, so the core can import them.
//
// Loading is strict, like pack loading: unknown fields and duplicate keys are
// errors.
package config

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/credential"
	"github.com/SeanSobey/tool-gateway/internal/pack"
)

// Schema is the accepted value of `schema`.
const Schema = "tg-config/v0"

// Defaults.
const (
	DefaultIdleTimeout = 15 * time.Minute
	DefaultQueueWait   = 2 * time.Second

	// The tool store's download and unpack bounds, each per lock entry.
	DefaultDownloadTimeout = 10 * time.Minute
	DefaultMaxDownloadMiB  = 512
	DefaultMaxUnpackedMiB  = 2048
	// MaxSizeMiB is the largest value either size bound accepts (64 GiB).
	MaxSizeMiB = 64 << 10
)

// HostRe accepts a host name or address with an optional port: no scheme, no
// path, no user name.
var HostRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?(:[0-9]{1,5})?$`)

// Modes the core runs in (architecture.md section 10).
const (
	// ModeLocal is mode 1, local native: the client starts the core on the
	// loopback address, and backends use the developer's own logins.
	ModeLocal = "local"
	// ModeDocker is mode 2, local Docker: the core runs in a container
	// on the developer's machine, listens with TLS, and every connection
	// runs on a credential the developer supplied explicitly.
	ModeDocker = "docker"
)

// Docker mode's defaults.
const (
	DefaultDockerListen = "0.0.0.0:8443"
	// DefaultClientDir is the client folder, relative to the state folder.
	DefaultClientDir = "client"
)

// DefaultDockerNames are the names a docker-mode core's certificate holds
// and its Host and Origin checks accept, by default.
var DefaultDockerNames = []string{"localhost", "127.0.0.1"}

// Config is config.yaml.
type Config struct {
	Schema string `yaml:"schema"`
	// Mode is local (the default) or docker.
	Mode string `yaml:"mode"`
	// Docker configures docker mode; only with mode: docker.
	Docker      *DockerConfig `yaml:"docker"`
	PacksDir    string        `yaml:"packs_dir"`
	IdleTimeout string        `yaml:"idle_timeout"`
	QueueWait   string        `yaml:"queue_wait"`
	// UI configures the admin UI the core serves.
	UI UIConfig `yaml:"ui"`
	// MCPServers says, per MCP pack id, where its server is installed on
	// this machine and which version is there (local mode).
	MCPServers map[string]*MCPServer `yaml:"mcp_servers"`
	// Credentials configures the credential providers.
	Credentials CredentialsConfig `yaml:"credentials"`
	// Runtimes names programs the core starts packs with (D61): Java for a
	// pack with a Java launch form (rd).
	Runtimes RuntimesConfig `yaml:"runtimes"`
	// Tools configures the tool store: the lock file that lists every
	// backend version tg tools sync may install, and the bounds of a
	// download.
	Tools ToolsConfig `yaml:"tools"`
	// Export ships the execution log and the audit trail off the machine
	// through OpenTelemetry (D103 to D110). Absent means off.
	Export ExportConfig `yaml:"export"`
	// Writes switches write commands on per pack (D146, D139): only a
	// write of a pack listed in writes.enabled may run, and then only as
	// the rest of the write class allows. Absent or empty means none.
	Writes WritesConfig `yaml:"writes"`

	// Resolved values, set by Load.
	PacksPath string        `yaml:"-"`
	Idle      time.Duration `yaml:"-"`
	Wait      time.Duration `yaml:"-"`
}

// DockerConfig is the docker section of config.yaml (mode 2). The core
// runs in the foreground as the container's main process, with no idle
// stop, and listens on Listen with TLS only.
type DockerConfig struct {
	// Owner is the display name of the one developer the core is set up
	// for. They become the platform administrator of their own tenant at
	// first start, as the OS user does in local mode. Required.
	Owner string `yaml:"owner"`
	// Listen is the address the core listens on inside the container, with
	// TLS only (default 0.0.0.0:8443).
	Listen string `yaml:"listen"`
	// Names are the host names and addresses the client and the browser
	// use for the core: the certificate is made for them, and the Host and
	// Origin checks accept them (default localhost and 127.0.0.1).
	Names []string `yaml:"names"`
	// PublicPort is the port on the host that reaches the core (docker run
	// -p <public>:<listen port>). Default: the port of Listen; with port 0
	// there (tests), the port the core is given.
	PublicPort int `yaml:"public_port"`
	// ClientDir is the folder the core writes the client's token and its
	// certificate (public part only) into, meant to be the only bind mount
	// shared with the host. Absolute, or relative to config.yaml's folder;
	// default client/ in the state folder.
	ClientDir string `yaml:"client_dir"`

	// Resolved values, set by Load: ClientPath is ClientDir made absolute
	// ("" for the default, which the core puts in its state folder), and
	// ListenPort the port of Listen.
	ClientPath string `yaml:"-"`
	ListenPort int    `yaml:"-"`
}

// WritesConfig is the writes section of config.yaml (D146).
type WritesConfig struct {
	// Enabled lists the pack ids whose write commands may run. The core
	// refuses to start when one names a pack it has not loaded, a pack that
	// is not a command-line (cli) pack, or a pack with no write command (it
	// checks against the packs; Load checks the shape: pack ids, each once).
	Enabled []string `yaml:"enabled"`
}

// IsDocker reports whether the configuration runs the core in docker mode.
func (c *Config) IsDocker() bool { return c != nil && c.Mode == ModeDocker }

// UIConfig is the ui section of config.yaml.
type UIConfig struct {
	// BrandDir is a folder whose brand.css, brand.json and images the core
	// serves at /brand/ in place of the brand the UI ships with (D48). A
	// relative path is taken relative to the file's folder.
	BrandDir string `yaml:"brand_dir"`

	// BrandPath is BrandDir made absolute, set by Load; "" when not set.
	BrandPath string `yaml:"-"`
}

// RuntimesConfig is the runtimes section of config.yaml (D61).
type RuntimesConfig struct {
	// Java is the JDK's java program (java.exe on Windows): an absolute,
	// local, plain path, cleaned as D60's paths are. The core checks when
	// it starts that it is a real executable, not a batch file or a script.
	Java string `yaml:"java"`

	// JavaPath is Java, checked, set by Load; "" when not set.
	JavaPath string `yaml:"-"`
}

// ToolsConfig is the tools section of config.yaml.
type ToolsConfig struct {
	// LockFile is tools.lock.yaml, absolute or relative to config.yaml's
	// folder. With none, there are no store versions: the core installs
	// nothing and retires every store version it recorded before.
	LockFile string `yaml:"lock_file"`
	// DownloadTimeout bounds one download (a duration such as 10m).
	DownloadTimeout string `yaml:"download_timeout"`
	// MaxDownloadMiB bounds one downloaded archive; MaxUnpackedMiB bounds
	// what one archive unpacks to. 0 takes the default.
	MaxDownloadMiB int `yaml:"max_download_mib"`
	MaxUnpackedMiB int `yaml:"max_unpacked_mib"`

	// Resolved values, set by Load: LockPath is LockFile made absolute (""
	// when not set), and the bounds with their defaults applied.
	LockPath         string        `yaml:"-"`
	Timeout          time.Duration `yaml:"-"`
	MaxDownloadBytes int64         `yaml:"-"`
	MaxUnpackedBytes int64         `yaml:"-"`
}

// CredentialsConfig is the credentials section of config.yaml.
type CredentialsConfig struct {
	// EnvFileDirs are the only folders an env_file credential reference's
	// file may be in (decision D60): absolute, local, clean paths.
	// With none, no env file can be used.
	EnvFileDirs []string `yaml:"env_file_dirs"`

	// EnvFilePaths is EnvFileDirs, checked, set by Load.
	EnvFilePaths []string `yaml:"-"`

	// OfferOSStore, set to false, stops guided onboarding (tg connect, Add
	// connection) offering os_store for a new credential reference in local
	// mode (O follow-ups): a throwaway core (scripts/demo-core.ps1) never
	// writes a secret into the machine's real Windows Credential Manager.
	// Absent or true: offered where the machine has a store, as before. It
	// changes only what onboarding offers and its reasons; the credential
	// routes and existing os_store references are not affected. Docker mode
	// never offers os_store, so there it changes nothing.
	OfferOSStore *bool `yaml:"offer_os_store"`
}

// OSStoreOffered reports whether onboarding may offer os_store
// (credentials.offer_os_store is absent or true).
func (c CredentialsConfig) OSStoreOffered() bool { return c.OfferOSStore == nil || *c.OfferOSStore }

// MCPServer is where one MCP pack's server is installed: the folder its
// entry script is in, and the version installed there. The core does not ask
// the server for its version; the person who installed it says it here, and
// a connection pins it as it pins a CLI's detected version.
type MCPServer struct {
	Dir     string `yaml:"dir"`
	Version string `yaml:"version"`

	// Path is Dir made absolute, set by Load.
	Path string `yaml:"-"`
}

var (
	packIDRe  = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	versionRe = regexp.MustCompile(`^\d+\.\d+\.\d+$`)
)

// Connection is a connection as wrote it in config.yaml: one per
// pack, with only the host.
type Connection struct {
	Pack string `yaml:"pack"`
	Host string `yaml:"host"`
}

// legacyFile is config.yaml as wrote it.
type legacyFile struct {
	Config      `yaml:",inline"`
	Connections []Connection `yaml:"connections"`
}

// Load reads and validates the configuration file at path. A relative
// packs_dir is taken relative to the file's folder.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(path, data)
}

// Parse validates the content of a configuration file. path is used for
// messages and to resolve a relative packs_dir.
func Parse(path string, data []byte) (*Config, error) {
	c := &Config{}
	if err := pack.DecodeStrict(filepath.ToSlash(path), data, c); err != nil {
		return nil, err
	}
	if err := c.resolve(path, nil); err != nil {
		return nil, err
	}
	return c, nil
}

// dockerNameRe is a host name a docker-mode core may be reached by: lower
// case, letters, digits, dots and dashes, no wildcard.
var dockerNameRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*$`)

// ownerRe is a docker-mode owner's display name: the rule a tenant name
// follows, because it names the owner's individual tenant at first start.
var ownerRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._-]{0,63}$`)

// resolve checks the docker section and fills the defaults.
func (d *DockerConfig) resolve(path string, add func(field, format string, a ...any)) {
	d.Owner = strings.TrimSpace(d.Owner)
	switch {
	case d.Owner == "":
		add("docker.owner", "is required in docker mode: the display name of the developer the core is set up for")
	case !ownerRe.MatchString(d.Owner):
		add("docker.owner", "%q must be 1 to 64 letters, digits, spaces, dots, dashes or underscores, starting with a letter or digit (it also names their tenant)", d.Owner)
	}
	if d.Listen == "" {
		d.Listen = DefaultDockerListen
	}
	host, port, err := net.SplitHostPort(d.Listen)
	n, perr := strconv.Atoi(port)
	switch {
	case err != nil || perr != nil || n < 0 || n > 65535:
		add("docker.listen", "%q is not an address and port such as 0.0.0.0:8443", d.Listen)
	case host != "" && net.ParseIP(host) == nil:
		add("docker.listen", "%q must name an IP address (or none) and a port", d.Listen)
	default:
		d.ListenPort = n
	}
	if d.PublicPort == 0 {
		d.PublicPort = d.ListenPort
	} else if d.PublicPort < 1 || d.PublicPort > 65535 {
		add("docker.public_port", "%d is not a port from 1 to 65535", d.PublicPort)
	}
	if len(d.Names) == 0 {
		d.Names = append([]string(nil), DefaultDockerNames...)
	}
	if len(d.Names) > 16 {
		add("docker.names", "lists %d names; at most 16", len(d.Names))
	}
	seen := map[string]bool{}
	for i, n := range d.Names {
		field := fmt.Sprintf("docker.names[%d]", i)
		switch {
		case net.ParseIP(n) != nil:
		case len(n) > 253 || !dockerNameRe.MatchString(n):
			add(field, "%q is not a host name in lower case or an IP address (no port, no wildcard)", n)
		}
		if seen[n] {
			add(field, "%q is listed twice", n)
		}
		seen[n] = true
	}
	d.ClientPath = ""
	if d.ClientDir != "" {
		p := d.ClientDir
		if !filepath.IsAbs(p) {
			p = filepath.Join(filepath.Dir(path), p)
		}
		if abs, err := filepath.Abs(p); err == nil {
			d.ClientPath = abs
		}
	}
	// config.yaml sits in the state folder, so its folder is the state
	// folder here; the core checks again against the one it runs in.
	if err := CheckClientDir(filepath.Dir(path), ClientFolder(d, filepath.Dir(path))); err != nil {
		add("docker.client_dir", "%v", err)
	}
}

// ClientFolder is the client folder of a docker block: client_dir made
// absolute, else client/ in the state folder.
func ClientFolder(d *DockerConfig, stateDir string) string {
	if d != nil && d.ClientPath != "" {
		return d.ClientPath
	}
	return filepath.Join(stateDir, DefaultClientDir)
}

// stateFolders are the state folder's own folders that must never be in
// the one bind mount the host shares, with what each holds.
var stateFolders = []struct{ name, holds string }{
	{"tls", "the core's private key"},
	{"secrets", "the volume store's secrets"},
	{"connections", "each connection's logins"},
	{"work", "the backends' working folders"},
	{"tools", "the tool store"},
}

// CheckClientDir refuses a client folder that would share with the host
// what must stay in the container: the state folder itself (its database,
// secrets/ and tls/), a folder that holds the state folder, or a folder
// that is or lies inside one of the state folder's own folders (tls/ would
// put the token beside the core's key). The check is on the paths as
// given, made absolute and clean; links are not followed.
func CheckClientDir(stateDir, clientDir string) error {
	s, err := filepath.Abs(stateDir)
	if err != nil {
		return err
	}
	c, err := filepath.Abs(clientDir)
	if err != nil {
		return err
	}
	if sameOrInside(c, s) && sameOrInside(s, c) {
		return fmt.Errorf("%q is the state folder itself; the one folder shared with the host would expose tg.db, secrets/ and tls/: give a folder of its own, such as the default client/", clientDir)
	}
	if sameOrInside(s, c) {
		return fmt.Errorf("%q holds the state folder; the folder shared with the host would expose tg.db, secrets/ and tls/: give a folder of its own, such as the default client/", clientDir)
	}
	for _, f := range stateFolders {
		if sameOrInside(c, filepath.Join(s, f.name)) {
			return fmt.Errorf("%q is in the state folder's %s/, which holds %s and must never be shared with the host: give a folder of its own, such as the default client/", clientDir, f.name, f.holds)
		}
	}
	return nil
}

// sameOrInside reports whether p is dir or lies below it, by whole path
// elements, without regard to case on Windows.
func sameOrInside(p, dir string) bool {
	if runtime.GOOS == "windows" {
		p, dir = strings.ToLower(p), strings.ToLower(dir)
	}
	rel, err := filepath.Rel(dir, p)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

// LoadLegacy reads a configuration file that may still hold's
// `connections` list. It returns the configuration, the connections (nil
// when the file has none) and any problem. Only the core's import uses it.
func LoadLegacy(path string) (*Config, []Connection, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	return ParseLegacy(path, data)
}

// ParseLegacy is LoadLegacy on the file's content.
func ParseLegacy(path string, data []byte) (*Config, []Connection, error) {
	f := &legacyFile{}
	if err := pack.DecodeStrict(filepath.ToSlash(path), data, f); err != nil {
		return nil, nil, err
	}
	c := f.Config
	if err := c.resolve(path, f.Connections); err != nil {
		return nil, nil, err
	}
	return &c, f.Connections, nil
}

// resolve checks the fields and sets the resolved values.
func (c *Config) resolve(path string, conns []Connection) error {
	file := filepath.ToSlash(path)
	var problems []string
	add := func(field, format string, a ...any) {
		problems = append(problems, fmt.Sprintf("%s: %s: %s", file, field, fmt.Sprintf(format, a...)))
	}
	if c.Schema != Schema {
		add("schema", "must be %q, found %q", Schema, c.Schema)
	}
	if c.PacksDir == "" {
		add("packs_dir", "is required")
	} else {
		p := c.PacksDir
		if !filepath.IsAbs(p) {
			p = filepath.Join(filepath.Dir(path), p)
		}
		if abs, err := filepath.Abs(p); err == nil {
			c.PacksPath = abs
		}
	}
	switch c.Mode {
	case "":
		c.Mode = ModeLocal
	case ModeLocal, ModeDocker:
	default:
		add("mode", "%q is not local or docker", c.Mode)
	}
	if c.Mode == ModeDocker {
		if c.Docker == nil {
			c.Docker = &DockerConfig{}
		}
		c.Docker.resolve(path, add)
	} else if c.Docker != nil {
		add("docker", "is only read with mode: docker")
	}
	c.Idle = DefaultIdleTimeout
	if c.IdleTimeout != "" {
		d, err := time.ParseDuration(c.IdleTimeout)
		if err != nil || d <= 0 {
			add("idle_timeout", "%q is not a positive duration such as 15m", c.IdleTimeout)
		}
		c.Idle = d
	}
	if c.UI.BrandDir != "" {
		p := c.UI.BrandDir
		if !filepath.IsAbs(p) {
			p = filepath.Join(filepath.Dir(path), p)
		}
		if abs, err := filepath.Abs(p); err == nil {
			c.UI.BrandPath = abs
		}
	}
	for id, s := range c.MCPServers {
		field := "mcp_servers." + id
		if !packIDRe.MatchString(id) {
			add(field, "%q is not a pack id", id)
		}
		if s == nil {
			add(field, "is empty")
			continue
		}
		if s.Dir == "" {
			add(field+".dir", "is required")
		} else {
			p := s.Dir
			if !filepath.IsAbs(p) {
				p = filepath.Join(filepath.Dir(path), p)
			}
			if abs, err := filepath.Abs(p); err == nil {
				s.Path = abs
			}
		}
		if !versionRe.MatchString(s.Version) {
			add(field+".version", "%q is not a version such as 1.2.3", s.Version)
		}
	}
	c.Tools.LockPath = ""
	if c.Tools.LockFile != "" {
		p := c.Tools.LockFile
		if !filepath.IsAbs(p) {
			p = filepath.Join(filepath.Dir(path), p)
		}
		if abs, err := filepath.Abs(p); err == nil {
			c.Tools.LockPath = abs
		}
	}
	c.Tools.Timeout = DefaultDownloadTimeout
	if c.Tools.DownloadTimeout != "" {
		d, err := time.ParseDuration(c.Tools.DownloadTimeout)
		if err != nil || d <= 0 || d > 24*time.Hour {
			add("tools.download_timeout", "%q is not a duration from 1s to 24h such as 10m", c.Tools.DownloadTimeout)
		}
		c.Tools.Timeout = d
	}
	for _, b := range []struct {
		field string
		val   int
		def   int
		out   *int64
	}{{"tools.max_download_mib", c.Tools.MaxDownloadMiB, DefaultMaxDownloadMiB, &c.Tools.MaxDownloadBytes},
		{"tools.max_unpacked_mib", c.Tools.MaxUnpackedMiB, DefaultMaxUnpackedMiB, &c.Tools.MaxUnpackedBytes}} {
		n := b.val
		if n == 0 {
			n = b.def
		}
		if n < 1 || n > MaxSizeMiB {
			add(b.field, "%d is not a size in MiB from 1 to %d", b.val, MaxSizeMiB)
		}
		*b.out = int64(n) << 20
	}
	c.Runtimes.JavaPath = ""
	if c.Runtimes.Java != "" {
		if p, err := credential.CheckLocalPath(c.Runtimes.Java, "java program"); err != nil {
			add("runtimes.java", "%v", err)
		} else {
			c.Runtimes.JavaPath = p
		}
	}
	c.Credentials.EnvFilePaths = nil
	for i, d := range c.Credentials.EnvFileDirs {
		path, err := credential.CheckEnvFileDir(d)
		if err != nil {
			add(fmt.Sprintf("credentials.env_file_dirs[%d]", i), "%v", err)
			continue
		}
		c.Credentials.EnvFilePaths = append(c.Credentials.EnvFilePaths, path)
	}
	if c.Export.OTLP != nil {
		c.Export.OTLP.resolve(c.Credentials.EnvFilePaths, add)
	}
	writes := map[string]bool{}
	for i, id := range c.Writes.Enabled {
		field := fmt.Sprintf("writes.enabled[%d]", i)
		switch {
		case !packIDRe.MatchString(id):
			add(field, "%q is not a pack id", id)
		case writes[id]:
			add(field, "%q is listed twice", id)
		}
		writes[id] = true
	}
	c.Wait = DefaultQueueWait
	if c.QueueWait != "" {
		d, err := time.ParseDuration(c.QueueWait)
		if err != nil || d < 0 || d > time.Minute {
			add("queue_wait", "%q is not a duration from 0s to 1m", c.QueueWait)
		}
		c.Wait = d
	}
	seen := map[string]bool{}
	for i, conn := range conns {
		field := fmt.Sprintf("connections[%d]", i)
		if conn.Pack == "" {
			add(field+".pack", "is required")
		} else if seen[conn.Pack] {
			add(field+".pack", "%q has a second connection; this file allows one per pack", conn.Pack)
		}
		seen[conn.Pack] = true
		if !HostRe.MatchString(conn.Host) {
			add(field+".host", "%q must be a host name with an optional port, with no scheme or path", conn.Host)
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("%s", strings.Join(problems, "\n"))
	}
	return nil
}
