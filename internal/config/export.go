package config

import (
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/SeanSobey/tool-gateway/internal/credential"
)

// The export section's defaults and bounds (D105).
const (
	DefaultExportTimeout   = 10 * time.Second
	DefaultExportInterval  = 10 * time.Second
	DefaultExportBatchSize = 100
	MaxExportBatchSize     = 1000
	MaxExportHeaders       = 16
	// maxCAFile caps ca_file, in bytes.
	maxCAFile = 1 << 20
)

// ExportConfig is the export section of config.yaml (D103 to D110).
type ExportConfig struct {
	// OTLP sends the execution log and the audit trail as OpenTelemetry log
	// records to an OTLP/HTTP endpoint (a Collector, or Loki's OTLP
	// endpoint). Absent means export is off.
	OTLP *OTLPConfig `yaml:"otlp"`
}

// OTLPConfig is export.otlp in config.yaml (D105). Every value the
// exporter uses comes from here; no OTEL_* environment variable changes it.
type OTLPConfig struct {
	// Endpoint is the full URL records are posted to, path included
	// (https://collector.example.test/v1/logs, or Loki's
	// https://loki.example.test/otlp/v1/logs). https, or http to a loopback
	// address only.
	Endpoint string `yaml:"endpoint"`
	// Headers are sent with every request, each by name, its value read
	// from a credential reference: never written in this file.
	Headers map[string]*HeaderRef `yaml:"headers"`
	// CAFile is a PEM file of CA certificates trusted besides the system's
	// (a TLS-inspecting network, a container, a private CA). Optional.
	CAFile string `yaml:"ca_file"`
	// Timeout bounds one export request (default 10s, 1s to 2m).
	Timeout string `yaml:"timeout"`
	// BatchSize is the most rows one request carries (default 100, 1 to
	// 1000).
	BatchSize int `yaml:"batch_size"`
	// Interval is how often the shipper looks for new rows (default 10s, 1s
	// to 1h).
	Interval string `yaml:"interval"`
	// DeploymentEnvironment, when set, is the deployment.environment.name
	// resource attribute (such as dev or prod).
	DeploymentEnvironment string `yaml:"deployment_environment"`

	// Resolved values, set by Load.
	URL    *url.URL      `yaml:"-"`
	CAPath string        `yaml:"-"`
	CAPEM  []byte        `yaml:"-"`
	Wait   time.Duration `yaml:"-"` // Timeout with its default
	Every  time.Duration `yaml:"-"` // Interval with its default
	Batch  int           `yaml:"-"` // BatchSize with its default
}

// HeaderRef is where one header's value comes from: a variable of an env
// file, in a folder credentials.env_file_dirs lists (D52, D60). The value is
// read when export starts and again before each request, so a rotated file
// is picked up; it never appears in a message, a log or an answer.
type HeaderRef struct {
	EnvFile  string `yaml:"env_file"`
	Variable string `yaml:"variable"`

	// Path is EnvFile checked, set by Load.
	Path string `yaml:"-"`
}

// errHeaderValue refuses a header written with its value. The decoder's own
// message would quote the start of the value; this one never does.
var errHeaderValue = errors.New("export.otlp.headers: a header's value is never written in config.yaml; give a credential reference instead: {env_file: <an env file in a folder credentials.env_file_dirs lists>, variable: <the name in it>}")

// UnmarshalYAML reads a header's credential reference strictly: a mapping
// of env_file and variable only, each a string, given once. Anything else
// (a value written in the file above all) is refused with a message that
// quotes none of it.
func (h *HeaderRef) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return errHeaderValue
	}
	seen := map[string]bool{}
	for i := 0; i+1 < len(node.Content); i += 2 {
		k, v := node.Content[i], node.Content[i+1]
		if k.Kind != yaml.ScalarNode || (k.Value != "env_file" && k.Value != "variable") || seen[k.Value] {
			return errors.New("export.otlp.headers: a credential reference takes env_file and variable only, each once")
		}
		seen[k.Value] = true
		if v.Kind != yaml.ScalarNode || (v.Tag != "" && v.Tag != "!!str") {
			return fmt.Errorf("export.otlp.headers: %s must be a string", k.Value)
		}
		if k.Value == "env_file" {
			h.EnvFile = v.Value
		} else {
			h.Variable = v.Value
		}
	}
	return nil
}

// HeaderNames returns the header names, sorted.
func (o *OTLPConfig) HeaderNames() []string {
	names := make([]string, 0, len(o.Headers))
	for n := range o.Headers {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// reservedHeaders are set by the exporter or the HTTP client; a header of
// the same name in config.yaml is refused.
var reservedHeaders = map[string]bool{
	"content-type": true, "content-encoding": true, "content-length": true, "user-agent": true,
	"host": true, "transfer-encoding": true, "connection": true, "te": true, "trailer": true, "upgrade": true,
}

// headerNameRe is an HTTP header name (a token).
var headerNameRe = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]{1,64}$")

// deploymentEnvRe is deployment_environment: a short plain name.
var deploymentEnvRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// resolve checks export.otlp and fills its resolved values. envDirs are
// credentials.env_file_dirs, already checked.
func (o *OTLPConfig) resolve(envDirs []string, add func(field, format string, a ...any)) {
	const base = "export.otlp"
	o.URL = nil
	u, problem := checkEndpoint(o.Endpoint)
	if problem != "" {
		add(base+".endpoint", "%s", problem)
	} else {
		o.URL = u
	}
	if len(o.Headers) > MaxExportHeaders {
		add(base+".headers", "lists %d headers; at most %d", len(o.Headers), MaxExportHeaders)
	}
	for _, name := range o.HeaderNames() {
		ref := o.Headers[name]
		field := base + ".headers." + name
		switch {
		case !headerNameRe.MatchString(name):
			add(base+".headers", "%q is not an HTTP header name", name)
			continue
		case reservedHeaders[strings.ToLower(name)]:
			add(field, "is set by the exporter itself and cannot be given")
			continue
		case ref == nil || (ref.EnvFile == "" && ref.Variable == ""):
			add(field, "has no credential reference: give env_file (an env file in a folder credentials.env_file_dirs lists) and variable (the name in it); the value is never written in config.yaml")
			continue
		}
		if ref.Variable == "" || !credential.VariableRe.MatchString(ref.Variable) {
			add(field+".variable", "%q is not a variable name such as OTLP_TOKEN (upper-case letters, digits and underscores)", ref.Variable)
		}
		ref.Path = ""
		if ref.EnvFile == "" {
			add(field+".env_file", "is required: the env file that holds %s", ref.Variable)
			continue
		}
		p, err := credential.CheckLocalPath(ref.EnvFile, "env file")
		if err != nil {
			add(field+".env_file", "%v", err)
			continue
		}
		inside := false
		for _, d := range envDirs {
			inside = inside || (sameOrInside(p, d) && !sameOrInside(d, p))
		}
		if !inside {
			add(field+".env_file", "is not inside a folder credentials.env_file_dirs lists")
			continue
		}
		ref.Path = p
	}
	o.CAPath, o.CAPEM = "", nil
	if o.CAFile != "" {
		if o.URL != nil && o.URL.Scheme != "https" {
			add(base+".ca_file", "is used only with an https endpoint")
		} else if p, pem, err := readCAFile(o.CAFile); err != nil {
			add(base+".ca_file", "%v", err)
		} else {
			o.CAPath, o.CAPEM = p, pem
		}
	}
	o.Wait = DefaultExportTimeout
	if o.Timeout != "" {
		d, err := time.ParseDuration(o.Timeout)
		if err != nil || d < time.Second || d > 2*time.Minute {
			add(base+".timeout", "%q is not a duration from 1s to 2m such as 10s", o.Timeout)
		}
		o.Wait = d
	}
	o.Every = DefaultExportInterval
	if o.Interval != "" {
		d, err := time.ParseDuration(o.Interval)
		if err != nil || d < time.Second || d > time.Hour {
			add(base+".interval", "%q is not a duration from 1s to 1h such as 10s", o.Interval)
		}
		o.Every = d
	}
	o.Batch = o.BatchSize
	if o.Batch == 0 {
		o.Batch = DefaultExportBatchSize
	}
	if o.Batch < 1 || o.Batch > MaxExportBatchSize {
		add(base+".batch_size", "%d is not a number from 1 to %d", o.BatchSize, MaxExportBatchSize)
	}
	if o.DeploymentEnvironment != "" && !deploymentEnvRe.MatchString(o.DeploymentEnvironment) {
		add(base+".deployment_environment", "%q must be 1 to 64 letters, digits, dots, dashes or underscores, starting with a letter or digit", o.DeploymentEnvironment)
	}
}

// checkEndpoint checks export.otlp.endpoint and returns it parsed, or why it
// is refused. The message quotes the URL only when it holds no user name or
// password.
func checkEndpoint(s string) (*url.URL, string) {
	if s == "" {
		return nil, "is required: the full URL records are sent to, such as https://collector.example.test/v1/logs"
	}
	if strings.ContainsFunc(s, func(r rune) bool { return r <= 0x20 || r == 0x7f }) {
		return nil, "holds white space or a control character"
	}
	u, err := url.Parse(s)
	if err != nil {
		return nil, "is not a URL"
	}
	switch {
	case u.User != nil:
		return nil, "holds a user name or password; give credentials as a header with a credential reference (export.otlp.headers)"
	case u.Scheme != "https" && u.Scheme != "http":
		return nil, fmt.Sprintf("%q must start with https:// (or http:// to a loopback address)", s)
	case u.Opaque != "" || u.Host == "" || u.Hostname() == "":
		return nil, fmt.Sprintf("%q names no host", s)
	case u.RawQuery != "" || u.ForceQuery || u.Fragment != "":
		return nil, fmt.Sprintf("%q may not have a query or a fragment", s)
	case u.Path == "" || u.Path == "/":
		return nil, fmt.Sprintf("%q names no path; give the full path, such as /v1/logs (a Collector) or /otlp/v1/logs (Loki)", s)
	}
	if port := u.Port(); port != "" {
		var n int
		if _, err := fmt.Sscanf(port, "%d", &n); err != nil || n < 1 || n > 65535 || fmt.Sprint(n) != port {
			return nil, fmt.Sprintf("%q has a port that is not from 1 to 65535", s)
		}
	}
	if u.Scheme == "http" {
		ip := net.ParseIP(u.Hostname())
		if ip == nil || !ip.IsLoopback() {
			return nil, fmt.Sprintf("%q uses http, which is allowed only to a loopback address (such as http://127.0.0.1:4318/v1/logs); use https", s)
		}
	}
	return u, ""
}

// readCAFile checks ca_file's path, reads it and checks that it holds at
// least one PEM certificate.
func readCAFile(p string) (string, []byte, error) {
	path, err := credential.CheckLocalPath(p, "CA file")
	if err != nil {
		return "", nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return "", nil, fmt.Errorf("the CA file cannot be read: %v", unwrapPath(err))
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return "", nil, fmt.Errorf("the CA file is not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxCAFile+1))
	if err != nil {
		return "", nil, fmt.Errorf("the CA file cannot be read")
	}
	if len(data) > maxCAFile {
		return "", nil, fmt.Errorf("the CA file is larger than %d bytes", maxCAFile)
	}
	if !x509.NewCertPool().AppendCertsFromPEM(data) {
		return "", nil, fmt.Errorf("the CA file holds no PEM certificate")
	}
	return path, data, nil
}

// unwrapPath drops the path an *os.PathError repeats.
func unwrapPath(err error) error {
	if pe, ok := err.(*os.PathError); ok {
		return pe.Err
	}
	return err
}
