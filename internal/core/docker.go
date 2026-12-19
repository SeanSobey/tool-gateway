package core

// Docker mode (mode 2; architecture.md section 10.1): the core
// runs in a container on the developer's own machine, as the container's
// main process. It listens on docker.listen with TLS only, with a
// self-signed certificate it makes for docker.names; the loopback-peer rule
// is replaced by TLS plus the token on every request. It writes the
// client's token and the certificate (public part only) into the client
// folder, the host's one bind mount. Every connection runs on a credential
// the developer supplied (volume_store or env_file), in a config folder of
// its own.

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/config"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"

	"gopkg.in/yaml.v3"
)

// Files of docker mode.
const (
	// TLSDir holds the core's certificate and key, in the state folder.
	TLSDir   = "tls"
	CertFile = "core.crt"
	KeyFile  = "core.key"
	// ConnectionsDir holds each connection's own config folder in docker
	// mode: connections/<connection id>/home.
	ConnectionsDir = "connections"
)

// Certificate lifetime: made for a year, renewed at start when fewer than
// 30 days are left.
const (
	certLifetime = 365 * 24 * time.Hour
	certRenewal  = 30 * 24 * time.Hour
	// certBackdate allows for a clock behind the core's (the host's and the
	// container's clocks are the same machine's, so a little is enough).
	certBackdate = 5 * time.Minute
)

// dockerOwnerID is the external id of the one person a docker-mode core is
// set up for. It is fixed, so a changed display name in config.yaml is the
// same person.
const dockerOwnerID = "docker-owner"

// CoreCert is the certificate a docker-mode core serves.
type CoreCert struct {
	TLS tls.Certificate
	// PEM is the certificate alone, for the client to pin.
	PEM []byte
	// Made says it was made (or made again) by this start.
	Made     bool
	NotAfter time.Time
}

// EnsureCertificate returns the core's certificate from dir (the state
// folder's tls/), making a new one when there is none, when it cannot be
// read, when it does not hold exactly names, or when fewer than 30 days of
// it are left at now. A new certificate is self-signed, ECDSA P-256, for
// names (host names and IP addresses), valid from a few minutes before now
// for a year. The key file is written 0600; both files are written through
// a temporary file and a rename. It is a plain leaf, never a CA (no
// CertSign): its key sits in the container's state folder, where anything
// with Docker access can read it, so a browser that trusts the certificate
// must trust it for its own names and nothing else.
func EnsureCertificate(dir string, names []string, now time.Time) (*CoreCert, error) {
	certPath, keyPath := filepath.Join(dir, CertFile), filepath.Join(dir, KeyFile)
	if cc, err := loadCertificate(certPath, keyPath); err == nil {
		leaf := cc.TLS.Leaf
		// A certificate an earlier build made as a CA is never reused.
		if cc.NotAfter.Sub(now) >= certRenewal && !now.Before(leaf.NotBefore) && sameNames(leaf, names) && !leaf.IsCA && leaf.KeyUsage&x509.KeyUsageCertSign == 0 {
			return cc, nil
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: names[0], Organization: []string{"tg core (docker mode)"}},
		NotBefore:             now.Add(-certBackdate),
		NotAfter:              now.Add(certLifetime),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  false,
	}
	for _, n := range names {
		if ip := net.ParseIP(n); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else {
			tmpl.DNSNames = append(tmpl.DNSNames, n)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	// The key first: a certificate is never on disk without its key.
	if err := state.WriteFileAtomic(dir, KeyFile, keyPEM); err != nil {
		return nil, fmt.Errorf("writing the core's key: %w", err)
	}
	if err := state.WriteFileAtomic(dir, CertFile, certPEM); err != nil {
		return nil, fmt.Errorf("writing the core's certificate: %w", err)
	}
	cc, err := loadCertificate(certPath, keyPath)
	if err != nil {
		return nil, err
	}
	cc.Made = true
	return cc, nil
}

// loadCertificate reads the certificate and key, and the certificate alone
// as PEM.
func loadCertificate(certPath, keyPath string) (*CoreCert, error) {
	pair, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return nil, err
	}
	if pair.Leaf == nil {
		if pair.Leaf, err = x509.ParseCertificate(pair.Certificate[0]); err != nil {
			return nil, err
		}
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]})
	return &CoreCert{TLS: pair, PEM: certPEM, NotAfter: pair.Leaf.NotAfter}, nil
}

// sameNames reports whether a certificate holds exactly names.
func sameNames(leaf *x509.Certificate, names []string) bool {
	var have []string
	have = append(have, leaf.DNSNames...)
	for _, ip := range leaf.IPAddresses {
		have = append(have, ip.String())
	}
	want := make([]string, 0, len(names))
	for _, n := range names {
		if ip := net.ParseIP(n); ip != nil {
			n = ip.String()
		}
		want = append(want, n)
	}
	sort.Strings(have)
	sort.Strings(want)
	return slices.Equal(have, want)
}

// listenDocker is Listen in docker mode: the certificate (made or renewed
// on the core's clock), a TLS-only listener on docker.listen, and the
// client's material written into the client folder.
func (c *Core) listenDocker() error {
	d := c.cfg.Docker
	cc, err := EnsureCertificate(filepath.Join(c.stateDir, TLSDir), d.Names, c.now())
	if err != nil {
		return fmt.Errorf("the core's certificate: %w", err)
	}
	if cc.Made {
		c.logger.Printf("made a certificate for %s, valid until %s", strings.Join(d.Names, ", "), cc.NotAfter.UTC().Format(time.RFC3339))
	}
	l, err := net.Listen("tcp", d.Listen)
	if err != nil {
		return err
	}
	c.port = l.Addr().(*net.TCPAddr).Port
	c.publicPort = d.PublicPort
	if c.publicPort == 0 {
		c.publicPort = c.port
	}
	c.listener = tls.NewListener(l, &tls.Config{
		Certificates: []tls.Certificate{cc.TLS},
		MinVersion:   tls.VersionTLS13,
		NextProtos:   []string{"http/1.1"},
	})
	if err := writeClientMaterial(c.clientDir, c.token, cc.PEM); err != nil {
		_ = c.listener.Close()
		return fmt.Errorf("writing the client's token and certificate into %s: %w", c.clientDir, err)
	}
	return nil
}

// writeClientMaterial writes the core's token (0600) and its certificate,
// the public part only, into the client folder (0700), each through a
// temporary file and a rename. The key never leaves the state folder.
func writeClientMaterial(dir, token string, certPEM []byte) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := state.WriteFileAtomic(dir, wire.ClientCertFile, certPEM); err != nil {
		return err
	}
	return state.WriteFileAtomic(dir, wire.ClientTokenFile, []byte(token+"\n"))
}

// ClientDir is the folder a docker-mode core writes the client's material
// into: docker.client_dir, else client/ in the state folder.
func ClientDir(cfg *config.Config, stateDir string) string {
	return config.ClientFolder(cfg.Docker, stateDir)
}

// PublicPort is the port the Host and Origin checks accept: in docker mode
// the host's port that reaches the container (docker.public_port), else the
// port the core listens on.
func (c *Core) PublicPort() int {
	if c.docker {
		return c.publicPort
	}
	return c.port
}

// Docker reports whether the core runs in docker mode.
func (c *Core) Docker() bool { return c.docker }

// dockerHosts are the Host header values a docker-mode core accepts: each
// public name with the public port.
func (c *Core) dockerHosts() []string {
	p := strconv.Itoa(c.publicPort)
	out := make([]string, 0, len(c.cfg.Docker.Names))
	for _, n := range c.cfg.Docker.Names {
		out = append(out, net.JoinHostPort(n, p))
	}
	return out
}

// connIDRe is a connection id that may name a folder.
var connIDRe = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z_-]{0,63}$`)

// connectionDir is a connection's own folder in docker mode,
// <state>/connections/<connection id>, and its home (config) and temp
// folders inside it, home/ and tmp/, created on first use, 0700. Two
// connections never share one, whatever their pack. The folder itself also
// holds the login import's stamp, outside the backend's home.
func (c *Core) connectionDir(conn *storage.Connection) (dir, home, tmp string, err error) {
	if !connIDRe.MatchString(conn.ID) {
		return "", "", "", fmt.Errorf("connection %s has an id that cannot name a folder", conn.Name)
	}
	root := filepath.Join(c.stateDir, ConnectionsDir)
	dir = filepath.Join(root, conn.ID)
	home, tmp = filepath.Join(dir, "home"), filepath.Join(dir, "tmp")
	for _, d := range []string{root, dir, home, tmp} {
		if err := os.Mkdir(d, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", "", "", fmt.Errorf("creating connection %s's folders: %v", conn.Name, err)
		}
	}
	return dir, home, tmp, nil
}

// isolationEnv is what docker mode adds to a connection's backend
// environment: its own config folder, set as the pack's isolated config
// variable when it has one, and as the home folder the runner's base list
// would otherwise take from the core's own environment (HOME and the XDG
// folders under it on Linux; USERPROFILE, APPDATA and LOCALAPPDATA on
// Windows), so no backend reads or writes a login outside its connection's
// folder; its own temp folder (TMPDIR, TEMP and TMP), so connections
// share no temporary files either; and the pack's isolated.set variables.
// It also writes the pack's isolated_config settings into their file
// in the config folder (glab's telemetry). Nothing in local mode,
// which redirects nothing (D14, D22).
func (c *Core) isolationEnv(p *pack.Pack, conn *storage.Connection) (map[string]string, error) {
	out := map[string]string{}
	if !c.docker || conn == nil {
		return out, nil
	}
	_, home, tmp, err := c.connectionDir(conn)
	if err != nil {
		return nil, err
	}
	// One writer per connection at a time: two first runs at once would
	// otherwise both read a missing file and race to write it.
	mu, _ := c.configLocks.LoadOrStore(conn.ID, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	err = writeIsolatedConfig(p, home)
	mu.(*sync.Mutex).Unlock()
	if err != nil {
		return nil, fmt.Errorf("writing %s's settings into connection %s's config folder: %v", p.ID, conn.Name, err)
	}
	for k, v := range p.Connection.Credential.Isolated.Set {
		out[k] = v
	}
	out["TMPDIR"], out["TEMP"], out["TMP"] = tmp, tmp, tmp
	if runtime.GOOS == "windows" {
		out["USERPROFILE"] = home
		out["APPDATA"] = filepath.Join(home, "AppData", "Roaming")
		out["LOCALAPPDATA"] = filepath.Join(home, "AppData", "Local")
		out["HOMEDRIVE"] = filepath.VolumeName(home)
		out["HOMEPATH"] = strings.TrimPrefix(home, filepath.VolumeName(home))
	} else {
		out["HOME"] = home
		out["XDG_CONFIG_HOME"] = filepath.Join(home, ".config")
		out["XDG_CACHE_HOME"] = filepath.Join(home, ".cache")
		out["XDG_DATA_HOME"] = filepath.Join(home, ".local", "share")
		out["XDG_STATE_HOME"] = filepath.Join(home, ".local", "state")
	}
	if v := p.Connection.Credential.Isolated.ConfigDirEnv; v != "" {
		out[v] = home
	}
	return out, nil
}

// containerRefusal says why a command cannot run in docker mode, or "": the
// pack is not available in a container, no credential the developer
// supplies can reach it, or the command reads the caller's working folder
// (needs_local_files), which a core in a container cannot see.
func (c *Core) containerRefusal(p *pack.Pack, cmd *pack.Command) string {
	if !c.docker {
		return ""
	}
	if why := p.ContainerProblem(); why != "" {
		return "not available in a core in a container: " + why
	}
	if cmd != nil && cmd.NeedsLocalFiles {
		return fmt.Sprintf("%s %s reads files in your working folder, which a core in a container cannot see; run it against a local core (mode 1)", p.Command, cmd.Path)
	}
	return ""
}

// maxConfigFile bounds the isolated config file the core reads back.
const maxConfigFile = 1 << 20

// writeIsolatedConfig makes the pack's environment.isolated_config settings
// hold in the file environment.isolated_config_file names in the
// connection's config folder (glab's telemetry: "false" in
// config.yml): a missing file is written with the settings alone; a file
// the backend has written since keeps everything else, and each setting
// that is missing or differs is set (a top-level key of the YAML mapping,
// as a quoted string). The file is written only when something changed,
// 0600, through a temporary file and a rename. A file that is not a YAML
// mapping refuses the run: the settings could not be made to hold.
func writeIsolatedConfig(p *pack.Pack, home string) error {
	name := p.Environment.IsolatedConfigFile
	if name == "" || len(p.Environment.IsolatedConfig) == 0 {
		return nil
	}
	path := filepath.Join(home, name)
	var doc yaml.Node
	data, err := readSmallFile(path, maxConfigFile)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return err
	default:
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return fmt.Errorf("%s is not YAML: %v", name, err)
		}
	}
	if doc.Kind == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return fmt.Errorf("%s is not a YAML mapping", name)
	}
	m := doc.Content[0]
	keys := make([]string, 0, len(p.Environment.IsolatedConfig))
	for k := range p.Environment.IsolatedConfig {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	changed := data == nil
	for _, k := range keys {
		want := p.Environment.IsolatedConfig[k]
		found := false
		for i := 0; i+1 < len(m.Content); i += 2 {
			if m.Content[i].Value != k {
				continue
			}
			found = true
			v := m.Content[i+1]
			if v.Kind != yaml.ScalarNode || v.Value != want {
				m.Content[i+1] = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: want, Style: yaml.DoubleQuotedStyle}
				changed = true
			}
		}
		if !found {
			m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: k},
				&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: want, Style: yaml.DoubleQuotedStyle})
			changed = true
		}
	}
	if !changed {
		return nil
	}
	out, err := yaml.Marshal(&doc)
	if err != nil {
		return err
	}
	return state.WriteFileAtomic(home, name, out)
}

// readSmallFile reads a regular file of at most limit bytes.
func readSmallFile(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > limit {
		return nil, fmt.Errorf("%s is not a regular file of at most %d bytes", filepath.Base(path), limit)
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if data == nil {
		data = []byte{}
	}
	return data, nil
}
