package client

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// TestRemoteAddress: a remote core is named by https://<host>:<port>
// and nothing else, with an absolute client folder that holds a PEM
// certificate.
func TestRemoteAddress(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []struct{ url, dir, want string }{
		{"http://localhost:8443", dir, "https"},
		{"https://localhost", dir, "port"},
		{"https://user@localhost:8443", dir, "no user"},
		{"https://localhost:8443/api", dir, "no user, path"},
		{"https://localhost:8443/?x=1", dir, "no user, path"},
		{"https://localhost:8443", "", wire.EnvCoreDir},
		{"https://localhost:8443", "relative", "absolute"},
		{"https://localhost:8443", dir, "certificate"},
	} {
		if _, err := NewRemote(c.url, c.dir); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s %q: %v", c.url, c.dir, err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, wire.ClientCertFile), []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewRemote("https://localhost:8443", dir); err == nil || !strings.Contains(err.Error(), "not a PEM certificate") {
		t.Errorf("a file that is not a certificate: %v", err)
	}
}

// TestOpenableLinks: OpenBrowser opens only a sign-in address of the
// client's own core: loopback http for a local core, exactly TG_CORE_URL's
// https host and port for a remote one.
func TestOpenableLinks(t *testing.T) {
	code := "tg_code_" + strings.Repeat("a", 64)
	local := &Client{}
	remote := &Client{Remote: &Remote{Base: "https://localhost:8443", Host: "localhost:8443", Port: 8443}}
	for _, c := range []struct {
		c    *Client
		link string
		ok   bool
	}{
		{local, "http://127.0.0.1:5000/#/sign-in?code=" + code, true},
		{local, "https://localhost:8443/#/sign-in?code=" + code, false},
		{remote, "https://localhost:8443/#/sign-in?code=" + code, true},
		{remote, "http://127.0.0.1:5000/#/sign-in?code=" + code, false},
		{remote, "https://localhost:9443/#/sign-in?code=" + code, false},
		{remote, "https://gateway.example.test:8443/#/sign-in?code=" + code, false},
		{remote, "https://localhost:8443/other#/sign-in?code=" + code, false},
		{remote, "https://localhost:8443/#/elsewhere", false},
		{remote, "https://localhost:8443/#/sign-in?code=x\"&calc", false},
	} {
		if got := c.c.openable(c.link); got != c.ok {
			t.Errorf("%s (remote %t): %t", c.link, c.c.Remote != nil, got)
		}
	}
	link, err := remoteSignInURL(remote.Remote, code)
	if err != nil || link != "https://localhost:8443/#/sign-in?code="+code || !remote.openable(link) {
		t.Errorf("remote sign-in link %q: %v", link, err)
	}
	if _, err := remoteSignInURL(remote.Remote, "not-a-code"); err == nil {
		t.Error("a code of the wrong shape was put in a link")
	}
}

// selfSigned makes a self-signed server leaf for name, as a docker-mode
// core does.
func selfSigned(t *testing.T, name string) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), DNSNames: []string{name},
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	c, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// serveTLS starts a TLS server on the loopback address that presents cert
// (with key) and answers 200 to anything; it returns the server's address.
func serveTLS(t *testing.T, cert *x509.Certificate, key *ecdsa.PrivateKey) string {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("{}")) }))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{cert.Raw}, PrivateKey: key}}, MinVersion: tls.VersionTLS13}
	srv.Config.ErrorLog = log.New(io.Discard, "", 0) // the refused handshakes are expected
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv.URL
}

// TestCertificateRefused: a remote core whose certificate the client
// refuses is Unavailable, with one message naming the address and the
// client folder's certificate, whether the usual verification refused it
// (another certificate for the same name) or the byte-for-byte pin alone
// did (a certificate issued by the pinned one); other errors, and a local
// core's, are left as they are.
func TestCertificateRefused(t *testing.T) {
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature, BasicConstraintsValid: true}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, _ := x509.ParseCertificate(caDER)
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leafTmpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "127.0.0.1"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, ca, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(leafDER)
	addr := serveTLS(t, leaf, leafKey)
	pemOf := func(c *x509.Certificate) []byte {
		return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})
	}
	for _, c := range []struct {
		name   string
		pinned *x509.Certificate
		reason string
	}{
		// The leaf verifies against the CA, so only the pin refuses it.
		{"the pin alone", ca, ""},
		{"another certificate", selfSigned(t, "127.0.0.1"), "x509: "},
	} {
		hc, err := pinnedClient(pemOf(c.pinned), "127.0.0.1")
		if err != nil {
			t.Fatal(err)
		}
		s := &state.CoreState{URL: addr, Token: "t", HTTP: hc}
		req, _ := http.NewRequest(http.MethodGet, addr+"/x", nil)
		err = do(s, req, &struct{}{})
		want := "the core is not available: the core at " + addr + " presented a certificate that does not match the one in " + wire.EnvCoreDir + " (" + wire.ClientCertFile + ")"
		if !IsUnavailable(err) || !strings.HasPrefix(err.Error(), want) || !strings.Contains(err.Error(), c.reason) || strings.Contains(err.Error(), "/x") {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	// A request error that is not about the certificate, and a local core's.
	other := errors.New("connection reset")
	if got := certificateRefused(&state.CoreState{URL: addr}, other); got != other {
		t.Errorf("another error: %v", got)
	}
	cve := &tls.CertificateVerificationError{Err: errors.New("x509: bad")}
	if got := certificateRefused(&state.CoreState{Port: 1}, cve); got != error(cve) {
		t.Errorf("a local core's error: %v", got)
	}
	// One wrapping only.
	if err := unavailable(unavailable(other)); err.Error() != "the core is not available: connection reset" {
		t.Errorf("wrapped twice: %v", err)
	}
}

// TestPinnedCheck: after the usual verification, the client accepts only
// the very certificate in the client folder: another certificate for the
// same name, which a pool holding both would verify, is refused by the
// byte-for-byte check alone.
func TestPinnedCheck(t *testing.T) {
	pinned, other := selfSigned(t, "localhost"), selfSigned(t, "localhost")
	check := pinnedCheck(pinned.Raw)
	if err := check(tls.ConnectionState{PeerCertificates: []*x509.Certificate{pinned}}); err != nil {
		t.Errorf("the pinned certificate: %v", err)
	}
	// Both verify against a pool that holds both: only the pin tells them
	// apart.
	pool := x509.NewCertPool()
	pool.AddCert(pinned)
	pool.AddCert(other)
	if _, err := other.Verify(x509.VerifyOptions{Roots: pool, DNSName: "localhost"}); err != nil {
		t.Fatalf("the other certificate does not verify against the pool: %v", err)
	}
	if err := check(tls.ConnectionState{PeerCertificates: []*x509.Certificate{other}}); err == nil {
		t.Error("another certificate with the same name passed the pin")
	}
	if err := check(tls.ConnectionState{}); err == nil {
		t.Error("no certificate passed the pin")
	}
}

// fakeRemoteCore is a stand-in for a docker-mode core: a TLS server with its
// own certificate and core token, which issues one session token for that
// token and records the Authorization header of every request it gets.
type fakeRemoteCore struct {
	url, coreToken, sessionToken string
	certPEM                      []byte
	mu                           sync.Mutex
	seen                         []string // "path token"
}

func (f *fakeRemoteCore) got() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.seen...)
}

func newFakeRemoteCore(t *testing.T, name string) *fakeRemoteCore {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "127.0.0.1"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeRemoteCore{coreToken: "core-token-" + name, sessionToken: "tg_sess_" + strings.Repeat(name[:1], 64),
		certPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		f.mu.Lock()
		f.seen = append(f.seen, r.URL.Path+" "+tok)
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == wire.PathSession && tok == f.coreToken:
			_ = json.NewEncoder(w).Encode(wire.SessionResponse{Token: f.sessionToken, SessionID: "session-" + name, TenantID: "tenant-" + name,
				ExpiresAt: time.Now().Add(12 * time.Hour)})
		case r.URL.Path == wire.PathHelp && tok != "":
			_ = json.NewEncoder(w).Encode(wire.ExecResponse{Messages: []string{"answered by " + name}})
		default:
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(wire.ErrorBody{Error: "missing or wrong token", Code: wire.CodeUnauthenticated})
		}
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}, MinVersion: tls.VersionTLS13}
	srv.Config.ErrorLog = log.New(io.Discard, "", 0) // the refused handshake below is expected
	srv.StartTLS()
	t.Cleanup(srv.Close)
	f.url = srv.URL
	return f
}

// TestClientFollowsSwappedFolder (D90, threat model: the client
// folder) records today's accepted behaviour in modes 1 and 2. The client
// folder (TG_CORE_DIR) is the client's trust root: each tg command builds
// its client from TG_CORE_URL and the folder's core.crt, and reads
// core.token again for every request. So once core.crt and core.token are
// replaced with a second core's, and the address points at that core, the
// next command sends its requests there: the core token from the folder,
// the session that core issues, and the scope token in TG_SCOPE, which the
// first core issued. Nothing remembers the first core's certificate. A swap
// of the folder alone, with the address unchanged, is refused by the pin.
//
// Pinning the core's certificate on first use is the requirement for remote
// cores (modes 3 and 4, D90); it is not built, and this test changes when it
// is.
func TestClientFollowsSwappedFolder(t *testing.T) {
	a, b := newFakeRemoteCore(t, "alpha"), newFakeRemoteCore(t, "bravo")
	folder := t.TempDir()
	put := func(f *fakeRemoteCore) {
		t.Helper()
		for name, data := range map[string][]byte{wire.ClientCertFile: f.certPEM, wire.ClientTokenFile: []byte(f.coreToken + "\n")} {
			if err := os.WriteFile(filepath.Join(folder, name), data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Setenv(state.EnvHome, t.TempDir()) // the session cache; never the real state folder
	for _, v := range []string{wire.EnvScope, wire.EnvTenant, wire.EnvProfile, wire.EnvClient} {
		t.Setenv(v, "")
	}
	t.Setenv(wire.EnvCoreDir, folder)
	// help sends one help request as a new tg command does.
	help := func() (int, string) {
		t.Helper()
		c, err := New()
		if err != nil {
			t.Fatal(err)
		}
		var out, errb strings.Builder
		code := c.Help([]string{"fake"}, "", &out, &errb)
		return code, errb.String()
	}

	// First use: core alpha.
	put(a)
	t.Setenv(wire.EnvCoreURL, a.url)
	if code, msg := help(); code != 0 || !strings.Contains(msg, "answered by alpha") {
		t.Fatalf("alpha: exit %d, %s", code, msg)
	}
	if got := strings.Join(a.got(), "\n"); got != wire.PathSession+" "+a.coreToken+"\n"+wire.PathHelp+" "+a.sessionToken {
		t.Fatalf("alpha received:\n%s", got)
	}

	// The folder is swapped, the address unchanged: alpha's certificate no
	// longer matches the folder's, so the client refuses alpha and sends it
	// nothing, bravo's token included.
	put(b)
	if code, msg := help(); code != wire.ExitUnavailable || !strings.Contains(msg, "presented a certificate that does not match") {
		t.Errorf("folder swapped, address unchanged: exit %d, %s", code, msg)
	}
	if n := len(a.got()); n != 2 {
		t.Errorf("alpha received %d requests after the folder was swapped", n-2)
	}

	// Folder and address swapped: the next command goes to bravo, with the
	// token from the folder, and uses the session bravo issues. Alpha's
	// cached session is not sent (the cache is keyed by the address).
	t.Setenv(wire.EnvCoreURL, b.url)
	if code, msg := help(); code != 0 || !strings.Contains(msg, "answered by bravo") {
		t.Fatalf("bravo: exit %d, %s", code, msg)
	}
	if got := strings.Join(b.got(), "\n"); got != wire.PathSession+" "+b.coreToken+"\n"+wire.PathHelp+" "+b.sessionToken {
		t.Errorf("bravo received:\n%s", got)
	}

	// A scope token alpha issued, in TG_SCOPE, goes to whichever core the
	// folder and address name: here bravo. This is the accepted risk of D90.
	scope := "tg_scope_" + strings.Repeat("a", 64)
	t.Setenv(wire.EnvScope, scope)
	if code, msg := help(); code != 0 || !strings.Contains(msg, "answered by bravo") {
		t.Fatalf("bravo with a scope: exit %d, %s", code, msg)
	}
	if got := b.got(); got[len(got)-1] != wire.PathHelp+" "+scope {
		t.Errorf("bravo's last request carried %q", got[len(got)-1])
	}
	t.Setenv(wire.EnvScope, "")

	// Within one command the token is read from the folder for every
	// request: a token replaced between two requests is the one sent next.
	c, err := New()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, wire.ClientTokenFile), []byte("core-token-replaced\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := c.readState()
	if err != nil || s.Token != "core-token-replaced" {
		t.Errorf("the token after it was replaced: %+v %v", s, err)
	}
	for _, line := range a.got() {
		if strings.Contains(line, b.coreToken) || strings.Contains(line, b.sessionToken) || strings.Contains(line, scope) {
			t.Errorf("alpha received bravo's material or the scope: %q", line)
		}
	}
}
