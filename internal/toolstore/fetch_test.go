package toolstore

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// d92 is the part of the refusal every internal-address test looks for.
const d92 = "downloads may not reach internal addresses"

// TestInternalAddr checks the D92 classifier over IPv4, IPv6 and the
// IPv4-mapped and -compatible forms. The public addresses are values only:
// nothing here dials them.
func TestInternalAddr(t *testing.T) {
	internal := []string{
		// IPv4
		"127.0.0.1", "127.255.255.254", // loopback
		"10.0.0.1", "10.255.255.255", "172.16.0.1", "172.31.255.255", "192.168.0.1", "192.168.255.255", // RFC 1918
		"169.254.0.1", "169.254.169.254", // link-local, the cloud metadata address
		"0.0.0.0", "0.1.2.3", // unspecified, "this network"
		"100.64.0.0", "100.127.255.255", // carrier-grade NAT
		"224.0.0.1", "239.255.255.250", // multicast
		// IPv6
		"::1", "::", // loopback, unspecified
		"fc00::1", "fd12:3456:789a::1", // ULA
		"fe80::1", "fe80::1%eth0", "febf::1", // link-local, with a zone
		"ff02::1", "ff05::2", "ff0e::1", // multicast
		// IPv4-mapped and IPv4-compatible forms
		"::ffff:127.0.0.1", "::ffff:10.0.0.1", "::ffff:169.254.169.254", "::ffff:100.64.0.1", "::ffff:0.0.0.0",
		"::127.0.0.1", "::10.0.0.1", "::192.168.1.1",
		// reserved 240.0.0.0/4 with the broadcast address, site-local fec0::/10
		"240.0.0.1", "250.1.2.3", "255.255.255.255", "fec0::1", "feff::1",
		"198.18.0.1", "198.19.255.255", // benchmarking 198.18.0.0/15
		// NAT64 (last four bytes) and 6to4 (bytes 2 to 5) carrying an internal IPv4
		"64:ff9b::10.0.0.1", "64:ff9b::127.0.0.1", "64:ff9b::169.254.169.254",
		"64:ff9b:1::10.0.0.1", "64:ff9b:1:ffff::192.168.1.1",
		"64:ff9b:1:a00:0:100:808:808", // /48 layout 10.0.0.1, last four bytes 8.8.8.8
		"64:ff9b:1:808:8:800:a00:1",   // /48 layout 8.8.8.8, last four bytes 10.0.0.1
		"2002:0a00:0001::1", "2002:7f00:0001::", "2002:a9fe:a9fe:1::1",
	}
	public := []string{
		"8.8.8.8", "1.1.1.1", "2606:4700::1111", "2001:4860:4860::8888", "::ffff:8.8.8.8",
		// just outside the internal ranges
		"11.0.0.0", "9.255.255.255", "172.15.255.255", "172.32.0.0", "192.167.255.255", "192.169.0.0",
		"169.253.255.255", "169.255.0.0", "100.63.255.255", "100.128.0.0", "1.0.0.0", "223.255.255.255",
		"198.17.255.255", "198.20.0.0",
		// NAT64 and 6to4 carrying a public IPv4
		"64:ff9b::8.8.8.8", "2002:0808:0808::1",
		"64:ff9b:1::1.1.1.1", "64:ff9b:1::8.8.8.8", // /96 inside the /48: the zero /48 position is skipped
		"64:ff9b:1:808:8:800:808:808", // 8.8.8.8 in both /48 layouts
	}
	for _, s := range internal {
		if !internalAddr(netip.MustParseAddr(s)) {
			t.Errorf("%s: public, want internal", s)
		}
	}
	for _, s := range public {
		if internalAddr(netip.MustParseAddr(s)) {
			t.Errorf("%s: internal, want public", s)
		}
	}
	if !internalAddr(netip.Addr{}) {
		t.Error("the zero address is not internal")
	}
}

// countingTLSServer is an httptest TLS server that counts the connections
// it accepts, so a test can show a refused dial never reached it.
func countingTLSServer(t *testing.T, h http.Handler) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var conns atomic.Int64
	srv := httptest.NewUnstartedServer(h)
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			conns.Add(1)
		}
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv, &conns
}

// TestNewHTTPClientRefusesInternalAddress: the default client refuses a
// local server on 127.0.0.1 before any connection (so before TLS, and the
// server's certificate does not matter), with the D92 message, and a store
// with no injected client fails the install and leaves nothing.
func TestNewHTTPClientRefusesInternalAddress(t *testing.T) {
	srv, conns := countingTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("x"))
	}))
	dst := filepath.Join(t.TempDir(), "download")
	_, err := fetch(context.Background(), NewHTTPClient(), srv.URL+"/x", dst, 10)
	if err == nil || !strings.Contains(err.Error(), d92) || !strings.Contains(err.Error(), "refused 127.0.0.1") {
		t.Fatalf("fetch from 127.0.0.1: %v", err)
	}
	if _, err := os.Lstat(dst); err == nil {
		t.Error("a refused download created its file")
	}

	st := &Store{Root: filepath.Join(t.TempDir(), "tools"), Timeout: time.Minute, MaxDownload: 1 << 20, MaxUnpacked: 1 << 20}
	e := &Entry{Pack: "fake", Version: "1.5.0", Platform: CurrentPlatform(), URL: srv.URL + "/x", SHA256: hexSum([]byte("x")),
		Unpack: UnpackFile, Executable: exeName()}
	if _, err := st.Install(context.Background(), e); err == nil || !strings.Contains(err.Error(), d92) {
		t.Errorf("install with the default client: %v", err)
	}
	assertNothingLeft(t, st)
	if n := conns.Load(); n != 0 {
		t.Errorf("the server accepted %d connections", n)
	}
}

// tlsTrusting is a TLS configuration that trusts srv's certificate, the
// certificate every httptest TLS server shares (127.0.0.1::1 and
// example.com).
func tlsTrusting(srv *httptest.Server) *tls.Config {
	return srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
}

// TestGuardChecksEveryRedirect: the dial-time check runs on every
// connection, so a redirect to an internal address is refused like a first
// request. The classifier is the test's own (only 127.0.0.2 is internal),
// so the first hop can reach the local server; nothing listens on
// 127.0.0.2, and nothing is dialled there.
func TestGuardChecksEveryRedirect(t *testing.T) {
	var hits atomic.Int64
	srv, _ := countingTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, "https://127.0.0.2:1/x", http.StatusFound)
	}))
	internal := func(a netip.Addr) bool { return a == netip.MustParseAddr("127.0.0.2") }
	c := newGuardedClient(guard{proxy: func(*http.Request) (*url.URL, error) { return nil, nil },
		lookup: noLookup(t), internal: internal, tls: tlsTrusting(srv)})
	defer c.CloseIdleConnections()
	_, err := fetch(context.Background(), c, srv.URL+"/start", filepath.Join(t.TempDir(), "d"), 10)
	if err == nil || !strings.Contains(err.Error(), d92) || !strings.Contains(err.Error(), "refused 127.0.0.2") {
		t.Fatalf("redirect to an internal address: %v", err)
	}
	if hits.Load() != 1 {
		t.Errorf("the first hop was served %d times", hits.Load())
	}
}

// noLookup is a resolver for tests that must not resolve anything.
func noLookup(t *testing.T) func(context.Context, string, string) ([]netip.Addr, error) {
	return func(_ context.Context, _, host string) ([]netip.Addr, error) {
		t.Errorf("resolved %s", host)
		return nil, errors.New("no resolving in this test")
	}
}

// TestCheckHostShape: a host that is not plain ASCII, or is only numbers
// and dots without being a valid literal address, is refused; plain names
// and valid literals pass.
func TestCheckHostShape(t *testing.T) {
	refused := []string{"\uff11\uff12\uff17.\uff10.\uff10.\uff11", "b\u00fccher.example.test", "example.com\u3002",
		"2130706433", "127.1", "0x7f.1", "0x7f000001", "017700000001", "127.0.0.1.", "0X7F.0.0.1", "10.0.0.1.1"}
	for _, h := range refused {
		err := checkHostShape(h)
		if err == nil || !strings.Contains(err.Error(), d92) {
			t.Errorf("%q: %v", h, err)
			continue
		}
		for _, r := range err.Error() {
			if r >= 0x80 || isControl(r) {
				t.Errorf("%q: the message carries %U", h, r)
			}
		}
	}
	for _, h := range []string{"example.com", "gitlab.example.test", "8.8.8.8", "127.0.0.1", "::1", "fe80::1%eth0",
		"1e100.net", "123.example.test", "0x7f.example.test", "deadbeef", ""} {
		if err := checkHostShape(h); err != nil {
			t.Errorf("%q refused: %v", h, err)
		}
	}
}

// TestGuardRefusesHostShapesDirect: without a proxy the same shapes are
// refused before anything is resolved or dialled.
func TestGuardRefusesHostShapesDirect(t *testing.T) {
	c := newGuardedClient(guard{proxy: func(*http.Request) (*url.URL, error) { return nil, nil },
		lookup: noLookup(t), internal: internalAddr})
	defer c.CloseIdleConnections()
	for _, tc := range []struct{ url, want string }{
		{"https://\uff11\uff12\uff17.\uff10.\uff10.\uff11/file", "is not plain ASCII"},
		{"https://2130706433/file", "is a number that is not a plain address"},
		{"https://127.1/file", "is a number that is not a plain address"},
		{"https://0x7f.1/file", "is a number that is not a plain address"},
		{"https://127.0.0.1./file", "is a number that is not a plain address"},
	} {
		_, err := fetch(context.Background(), c, tc.url, filepath.Join(t.TempDir(), "d"), 10)
		if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), d92) {
			t.Errorf("%q: %v", tc.url, err)
		}
	}
}

// fakeProxy is a local CONNECT proxy: it records each CONNECT target and
// tunnels every one to the same local TLS server, whatever host it names.
type fakeProxy struct {
	ln      net.Listener
	backend string
	conns   atomic.Int64
	mu      sync.Mutex
	targets []string
	open    []net.Conn
}

func newFakeProxy(t *testing.T, backend string) *fakeProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &fakeProxy{ln: ln, backend: backend}
	go p.serve()
	t.Cleanup(func() {
		ln.Close()
		p.mu.Lock()
		defer p.mu.Unlock()
		for _, c := range p.open {
			c.Close()
		}
	})
	return p
}

func (p *fakeProxy) serve() {
	for {
		c, err := p.ln.Accept()
		if err != nil {
			return
		}
		p.conns.Add(1)
		go p.tunnel(c)
	}
}

func (p *fakeProxy) tunnel(c net.Conn) {
	p.mu.Lock()
	p.open = append(p.open, c)
	p.mu.Unlock()
	req, err := http.ReadRequest(bufio.NewReader(c))
	if err != nil || req.Method != http.MethodConnect {
		c.Close()
		return
	}
	p.mu.Lock()
	p.targets = append(p.targets, req.Host)
	p.mu.Unlock()
	b, err := net.Dial("tcp", p.backend)
	if err != nil {
		c.Close()
		return
	}
	p.mu.Lock()
	p.open = append(p.open, b)
	p.mu.Unlock()
	if _, err := io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		c.Close()
		b.Close()
		return
	}
	go func() { _, _ = io.Copy(b, c); b.Close() }()
	_, _ = io.Copy(c, b)
	c.Close()
}

func (p *fakeProxy) seen() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.targets...)
}

// TestGuardThroughProxy: with a proxy, the connection to the proxy is
// allowed although it sits on 127.0.0.1, and the target host is checked
// before each request and each redirect: a literal internal address, a
// name that resolves to one (or to one among several), and a name that
// cannot be resolved are refused without the proxy being asked; a name
// that resolves to a public address goes through the proxy. The resolver
// is the test's own and the proxy tunnels to a local server: nothing
// reaches a network.
func TestGuardThroughProxy(t *testing.T) {
	srv, _ := countingTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/file":
			_, _ = w.Write([]byte("through the proxy"))
		case "/to-internal":
			http.Redirect(w, r, "https://10.1.2.3/file", http.StatusFound)
		case "/to-internal-name":
			http.Redirect(w, r, "https://mirror.example.test/file", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	proxy := newFakeProxy(t, srv.Listener.Addr().String())
	proxyURL := &url.URL{Scheme: "http", Host: proxy.ln.Addr().String()}
	names := map[string][]string{
		"example.com":         {"8.8.8.8", "2606:4700::1111"},
		"mirror.example.test": {"10.1.2.3"},
		"mixed.example.test":  {"8.8.8.8", "192.168.1.10"},
		"mapped.example.test": {"::ffff:169.254.169.254"},
	}
	var lookups atomic.Int64
	lookup := func(_ context.Context, _, host string) ([]netip.Addr, error) {
		lookups.Add(1)
		var out []netip.Addr
		for _, s := range names[host] {
			out = append(out, netip.MustParseAddr(s))
		}
		if out == nil {
			return nil, errors.New("no such host")
		}
		return out, nil
	}
	client := func() *http.Client {
		return newGuardedClient(guard{proxy: func(*http.Request) (*url.URL, error) { return proxyURL, nil },
			lookup: lookup, internal: internalAddr, tls: tlsTrusting(srv)})
	}
	port := strconv.Itoa(srv.Listener.Addr().(*net.TCPAddr).Port)
	at := func(host, path string) string {
		return "https://" + net.JoinHostPort(host, port) + path
	}

	refused := []struct{ name, url, want string }{
		{"literal private address", "https://10.1.2.3/file", "refused 10.1.2.3: " + d92},
		{"literal metadata address", "https://169.254.169.254/latest", "refused 169.254.169.254: " + d92},
		{"literal IPv6 ULA", "https://[fd00::1]/file", "refused fd00::1: " + d92},
		{"name resolving to a private address", "https://mirror.example.test/file", "refused mirror.example.test: it resolves to 10.1.2.3"},
		{"name with one private address among public ones", "https://mixed.example.test/file", "it resolves to 192.168.1.10"},
		{"name resolving to a mapped link-local address", "https://mapped.example.test/file", "refused mapped.example.test"},
		{"name that does not resolve", "https://unknown.example.test/file", "could not be resolved here"},
		{"fullwidth digits", "https://\uff11\uff12\uff17.\uff10.\uff10.\uff11/file", "is not plain ASCII"},
		{"decimal shorthand", "https://2130706433/file", "is a number that is not a plain address"},
		{"short dotted form", "https://127.1/file", "is a number that is not a plain address"},
		{"hex form", "https://0x7f.1/file", "is a number that is not a plain address"},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			before := proxy.conns.Load()
			c := client()
			defer c.CloseIdleConnections()
			_, err := fetch(context.Background(), c, tc.url, filepath.Join(t.TempDir(), "d"), 100)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %v, want %q", err, tc.want)
			}
			if n := proxy.conns.Load() - before; n != 0 {
				t.Errorf("the proxy was asked %d times", n)
			}
		})
	}

	t.Run("public name goes through the proxy", func(t *testing.T) {
		c := client()
		defer c.CloseIdleConnections()
		before := len(proxy.seen())
		sum, err := fetch(context.Background(), c, at("example.com", "/file"), filepath.Join(t.TempDir(), "d"), 100)
		if err != nil {
			t.Fatal(err)
		}
		if sum != hexSum([]byte("through the proxy")) {
			t.Errorf("sum %s", sum)
		}
		if got := proxy.seen()[before:]; len(got) != 1 || got[0] != net.JoinHostPort("example.com", port) {
			t.Errorf("the proxy was asked for %v", got)
		}
	})

	for _, path := range []string{"/to-internal", "/to-internal-name"} {
		t.Run("redirect "+path, func(t *testing.T) {
			c := client()
			defer c.CloseIdleConnections()
			before := len(proxy.seen())
			_, err := fetch(context.Background(), c, at("example.com", path), filepath.Join(t.TempDir(), "d"), 100)
			if err == nil || !strings.Contains(err.Error(), "resolves to 10.1.2.3") && !strings.Contains(err.Error(), "refused 10.1.2.3: "+d92) {
				t.Fatalf("redirect to an internal target: %v", err)
			}
			if got := proxy.seen()[before:]; len(got) != 1 {
				t.Errorf("the proxy was asked for %v, want only the first hop", got)
			}
		})
	}
	if lookups.Load() == 0 {
		t.Error("no name was resolved")
	}
}
