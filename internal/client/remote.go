package client

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Remote is a core the client reaches over HTTPS and never starts: a
// docker-mode core (mode 2) in a container on this machine. The client
// is pointed at it with TG_CORE_URL (https://<name>:<port>) and TG_CORE_DIR
// (the core's client folder, mounted on the host), reads the core's token
// and certificate from that folder, and trusts that one certificate:
// never the system's roots, and never another certificate, even one
// valid for the name.
type Remote struct {
	// Base is the core's address: https://<host>:<port>, no path.
	Base string
	// Host is the host and port of Base, as a Host header carries it.
	Host string
	// Port is Base's port.
	Port int
	// Dir is the core's client folder.
	Dir string
	// HTTP trusts only the core's certificate.
	HTTP *http.Client
}

// remoteFromEnv reads TG_CORE_URL and TG_CORE_DIR. It returns nil when
// TG_CORE_URL is not set, so the client works with a local core. An address
// or client folder it refuses is Unavailable.
func remoteFromEnv() (*Remote, error) {
	raw := strings.TrimSpace(os.Getenv(wire.EnvCoreURL))
	if raw == "" {
		return nil, nil
	}
	r, err := NewRemote(raw, strings.TrimSpace(os.Getenv(wire.EnvCoreDir)))
	if err != nil {
		return nil, unavailable(err)
	}
	return r, nil
}

// NewRemote checks a remote core's address and client folder and loads the
// certificate to pin. The address must be https://<host>:<port> with
// nothing else (no user, path, query or fragment): plain http is refused,
// because the token would cross the network in the clear.
func NewRemote(raw, dir string) (*Remote, error) {
	u, err := url.Parse(raw)
	switch {
	case err != nil:
		return nil, fmt.Errorf("%s is not an address", wire.EnvCoreURL)
	case u.Scheme != "https":
		return nil, fmt.Errorf("%s must be an https address (https://<name>:<port>); the client never sends its token to a core over plain http", wire.EnvCoreURL)
	case u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "":
		return nil, fmt.Errorf("%s must be https://<name>:<port>, with no user, path or query", wire.EnvCoreURL)
	}
	host, portText, err := net.SplitHostPort(u.Host)
	port, perr := strconv.Atoi(portText)
	if err != nil || perr != nil || port < 1 || port > 65535 || host == "" {
		return nil, fmt.Errorf("%s must name a port: https://<name>:<port>", wire.EnvCoreURL)
	}
	if dir == "" {
		return nil, fmt.Errorf("%s is set, so %s must name the core's client folder (its token and certificate)", wire.EnvCoreURL, wire.EnvCoreDir)
	}
	if !filepath.IsAbs(dir) {
		return nil, fmt.Errorf("%s must be an absolute path", wire.EnvCoreDir)
	}
	r := &Remote{Base: "https://" + u.Host, Host: u.Host, Port: port, Dir: dir}
	certPEM, err := readSmall(filepath.Join(dir, wire.ClientCertFile), 64<<10)
	if err != nil {
		return nil, fmt.Errorf("the core's certificate is not in %s (%s): %v; has the core started?", wire.EnvCoreDir, wire.ClientCertFile, err)
	}
	if r.HTTP, err = pinnedClient(certPEM, host); err != nil {
		return nil, err
	}
	return r, nil
}

// pinnedClient is an HTTP client that trusts exactly one certificate: the
// pool holds it alone, so the system's roots are never used, the name is
// checked against it as usual, and the certificate the core presents must
// be that very certificate, byte for byte. No proxy, no redirects.
func pinnedClient(certPEM []byte, serverName string) (*http.Client, error) {
	block, _ := pem.Decode(certPEM)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, fmt.Errorf("the core's certificate in %s is not a PEM certificate", wire.ClientCertFile)
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("the core's certificate in %s cannot be read: %v", wire.ClientCertFile, err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	pinned := cert.Raw
	cfg := &tls.Config{
		RootCAs:          pool,
		ServerName:       serverName,
		MinVersion:       tls.VersionTLS13,
		VerifyConnection: pinnedCheck(pinned),
	}
	return &http.Client{
		Transport: &http.Transport{
			Proxy:               nil,
			DialContext:         (&net.Dialer{Timeout: 2 * time.Second}).DialContext,
			TLSClientConfig:     cfg,
			TLSHandshakeTimeout: 10 * time.Second,
			DisableKeepAlives:   true,
			ForceAttemptHTTP2:   false,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}

// errNotPinned is pinnedCheck's refusal.
var errNotPinned = errors.New("the core presented a certificate other than the one in its client folder")

// pinnedCheck is the check made after the usual verification: the
// certificate the core presented must be the pinned one, byte for byte.
func pinnedCheck(pinned []byte) func(tls.ConnectionState) error {
	return func(cs tls.ConnectionState) error {
		if len(cs.PeerCertificates) == 0 || !bytes.Equal(cs.PeerCertificates[0].Raw, pinned) {
			return errNotPinned
		}
		return nil
	}
}

// certificateRefused turns a request error to a remote core whose
// certificate the client refuses (the usual verification against the
// pinned certificate, or the pin itself) into Unavailable, with one message
// whichever request met it: the address, the client folder's certificate
// and the reason, without the request's path. Any other error, and every
// error from a local core, is returned as it is.
func certificateRefused(s *state.CoreState, err error) error {
	if s.URL == "" {
		return err
	}
	var cve *tls.CertificateVerificationError
	reason := ""
	switch {
	case errors.As(err, &cve):
		if cve.Err != nil {
			reason = ": " + cve.Err.Error()
		}
	case errors.Is(err, errNotPinned):
	default:
		return err
	}
	return &Unavailable{Err: &certificateError{
		msg: fmt.Sprintf("the core at %s presented a certificate that does not match the one in %s (%s)%s", s.URL, wire.EnvCoreDir, wire.ClientCertFile, reason),
		err: err,
	}}
}

// certificateError is a refused certificate, with the request's error kept
// for errors.As.
type certificateError struct {
	msg string
	err error
}

func (e *certificateError) Error() string { return e.msg }

func (e *certificateError) Unwrap() error { return e.err }

// state is what the client knows of the remote core, as a CoreState: its
// port, its token (read again from the client folder each time, so a
// restarted core's new token is picked up), its address and the pinned
// HTTP client. There is no pid: the core's process is in its container. A
// token that is missing or not valid is Unavailable.
func (r *Remote) state() (*state.CoreState, error) {
	tok, err := readSmall(filepath.Join(r.Dir, wire.ClientTokenFile), 4<<10)
	if err != nil {
		return nil, unavailable(fmt.Errorf("the core's token is not in %s (%s): %v; has the core started?", wire.EnvCoreDir, wire.ClientTokenFile, err))
	}
	t := strings.TrimSpace(string(tok))
	if t == "" || strings.ContainsFunc(t, func(c rune) bool { return c <= ' ' || c == 0x7f }) {
		return nil, unavailable(fmt.Errorf("the core's token in %s is not valid", wire.ClientTokenFile))
	}
	return &state.CoreState{Port: r.Port, Token: t, URL: r.Base, HTTP: r.HTTP}, nil
}

// readSmall reads a regular file of at most max bytes.
func readSmall(path string, max int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		if inner := errors.Unwrap(err); inner != nil {
			return nil, inner
		}
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, errors.New("too large")
	}
	return data, nil
}
