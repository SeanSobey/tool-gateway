package toolstore

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// maxRedirects bounds the redirects one download follows.
const maxRedirects = 5

// NewHTTPClient is the client downloads use when none is given: Go's own
// transport, which trusts the system's certificate pool and honours
// HTTPS_PROXY (and NO_PROXY). Every redirect must stay on https, and no
// connection may reach an internal address (D92, internalAddr): a lock file
// cannot point a sync at a metadata service or an admin page on a private
// network. There is no setting that turns this off and no host allow list.
//
// Without a proxy the check is made at dial time on the address actually
// dialled (net.Dialer.Control), after DNS, so a host name that resolves to
// an internal address and every redirect are covered, and the name cannot
// resolve differently between the check and the connection. Through a proxy
// the connection to the proxy is allowed wherever it is (a person configured
// it); the target is checked before each request instead (guardTransport).
func NewHTTPClient() *http.Client {
	return newGuardedClient(guard{
		proxy:    http.ProxyFromEnvironment,
		lookup:   net.DefaultResolver.LookupNetIP,
		internal: internalAddr,
	})
}

// guard is what a guarded client is built from. Tests give their own proxy,
// resolver, classifier and TLS settings; NewHTTPClient gives the real ones.
type guard struct {
	// proxy picks the proxy for a request, nil for none.
	proxy func(*http.Request) (*url.URL, error)
	// lookup resolves a target host when the request goes through a proxy.
	lookup func(ctx context.Context, network, host string) ([]netip.Addr, error)
	// internal says whether an address may not be reached.
	internal func(netip.Addr) bool
	// tls, when set, replaces the transports' TLS settings (tests trust
	// their local server's certificate this way).
	tls *tls.Config
}

// newGuardedClient builds the client NewHTTPClient describes from g.
func newGuardedClient(g guard) *http.Client {
	dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}

	direct := http.DefaultTransport.(*http.Transport).Clone()
	direct.Proxy = nil
	direct.DialContext = guardedDial(dialer, g.internal)

	// viaProxy dials only proxies: its Proxy fails rather than fall back to
	// a direct connection, which would bypass the dial-time check.
	viaProxy := http.DefaultTransport.(*http.Transport).Clone()
	viaProxy.Proxy = func(req *http.Request) (*url.URL, error) {
		u, err := g.proxy(req)
		if err == nil && u == nil {
			return nil, errors.New("no proxy for a request sent through one")
		}
		return u, err
	}
	viaProxy.DialContext = dialer.DialContext

	if g.tls != nil {
		direct.TLSClientConfig = g.tls.Clone()
		viaProxy.TLSClientConfig = g.tls.Clone()
	}
	return &http.Client{
		Transport:     &guardTransport{g: g, direct: direct, viaProxy: viaProxy},
		CheckRedirect: httpsOnly,
	}
}

// guardTransport sends a request that uses no proxy through direct, whose
// dialer refuses internal addresses, and one that uses a proxy through
// viaProxy after checking its target host. The client calls RoundTrip
// again for every redirect, so each redirect is checked the same way.
type guardTransport struct {
	g        guard
	direct   *http.Transport
	viaProxy *http.Transport
}

func (t *guardTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// Both paths first refuse a host whose shape could hide an internal
	// address from the checks below (checkHostShape).
	if err := checkHostShape(req.URL.Hostname()); err != nil {
		closeBody(req)
		return nil, err
	}
	p, err := t.g.proxy(req)
	if err != nil {
		closeBody(req)
		return nil, err
	}
	if p == nil {
		return t.direct.RoundTrip(req)
	}
	// The proxy resolves the target and connects to it, so the check is made
	// here, on this machine's answer for the name, before the request is
	// sent. If the name later resolves differently for the proxy (DNS
	// rebinding, or a proxy that sees another DNS view), that is the proxy's
	// concern: the gateway cannot see the address the proxy connects to.
	if err := t.checkTarget(req.Context(), req.URL.Hostname()); err != nil {
		closeBody(req)
		return nil, err
	}
	return t.viaProxy.RoundTrip(req)
}

// CloseIdleConnections lets http.Client.CloseIdleConnections reach both
// transports.
func (t *guardTransport) CloseIdleConnections() {
	t.direct.CloseIdleConnections()
	t.viaProxy.CloseIdleConnections()
}

// checkHostShape refuses, on every path and before anything is resolved or
// dialled, a host that is not plain ASCII and one made only of numbers
// (decimal, or hex with 0x) and dots that is not a valid literal address.
// Go's transport sends a proxy the IDNA-mapped name, so fullwidth digits
// reach it as 127.0.0.1, and a proxy (or a resolver) may read shorthand
// such as 2130706433, 127.1 or 0x7f.1 as an address; neither would be
// seen as internal by checkTarget. Without an IDNA package (no new
// dependency) such hosts are refused outright, internationalised names
// included.
func checkHostShape(host string) error {
	for i := 0; i < len(host); i++ {
		if host[i] >= 0x80 {
			return fmt.Errorf("refused %s: the host is not plain ASCII, and downloads may not reach internal addresses, which such a name can hide", strconv.QuoteToASCII(host))
		}
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return nil
	}
	if numericHost(host) {
		return fmt.Errorf("refused %s: the host is a number that is not a plain address, and downloads may not reach internal addresses, which such a number can name", host)
	}
	return nil
}

// numericHost reports whether every non-empty dot-separated label of host
// is decimal digits or 0x followed by hex digits, and there is at least one.
func numericHost(host string) bool {
	numeric := false
	for _, l := range strings.Split(host, ".") {
		if l == "" {
			continue
		}
		digits, set := l, "0123456789"
		if len(l) >= 2 && l[0] == '0' && (l[1] == 'x' || l[1] == 'X') {
			digits, set = l[2:], "0123456789abcdefABCDEF"
		}
		if strings.Trim(digits, set) != "" {
			return false
		}
		numeric = true
	}
	return numeric
}

// checkTarget refuses a host that is, or resolves to, an internal address.
// A literal address is checked as it is. A name is resolved and refused if
// any of its addresses is internal, or if it cannot be resolved here, since
// then nothing shows that it is not internal.
func (t *guardTransport) checkTarget(ctx context.Context, host string) error {
	if a, err := netip.ParseAddr(host); err == nil {
		if t.g.internal(a) {
			return &internalAddressError{host: host}
		}
		return nil
	}
	addrs, err := t.g.lookup(ctx, "ip", host)
	if err != nil || len(addrs) == 0 {
		return fmt.Errorf("refused %s: it could not be resolved here to check that it is not an internal address (%v)", host, err)
	}
	for _, a := range addrs {
		if t.g.internal(a) {
			return &internalAddressError{host: host, addr: a.String()}
		}
	}
	return nil
}

func closeBody(req *http.Request) {
	if req.Body != nil {
		_ = req.Body.Close()
	}
}

// guardedDial dials with d, refusing at dial time any address internal
// reports. The hook sees the address actually connected to, after DNS, so
// there is no gap between the check and the connection.
func guardedDial(d *net.Dialer, internal func(netip.Addr) bool) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, _, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		dd := &net.Dialer{Timeout: d.Timeout, KeepAlive: d.KeepAlive,
			Control: func(_, address string, _ syscall.RawConn) error {
				ap, err := netip.ParseAddrPort(address)
				if err != nil {
					// Not an address this check understands: refused.
					return &internalAddressError{host: host, addr: address}
				}
				if internal(ap.Addr()) {
					e := &internalAddressError{host: host}
					if ap.Addr().WithZone("").String() != host {
						e.addr = ap.Addr().String()
					}
					return e
				}
				return nil
			}}
		return dd.DialContext(ctx, network, addr)
	}
}

// internalAddressError is the D92 refusal. It names the host and, when the
// host is a name, the internal address it resolved to.
type internalAddressError struct {
	host string
	addr string
}

func (e *internalAddressError) Error() string {
	if e.addr == "" {
		return fmt.Sprintf("refused %s: downloads may not reach internal addresses (loopback, private, link-local and the like)", e.host)
	}
	return fmt.Sprintf("refused %s: it resolves to %s, and downloads may not reach internal addresses (loopback, private, link-local and the like)", e.host, e.addr)
}

// internalPrefixes are the internal ranges netip has no method for.
var internalPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),     // "this network" (RFC 1122); 0.0.0.0 reaches the machine itself
	netip.MustParsePrefix("100.64.0.0/10"), // shared address space, carrier-grade NAT (RFC 6598)
	netip.MustParsePrefix("198.18.0.0/15"), // benchmarking (RFC 2544)
	netip.MustParsePrefix("240.0.0.0/4"),   // reserved (RFC 1112), including the broadcast 255.255.255.255
	netip.MustParsePrefix("fec0::/10"),     // site-local, deprecated (RFC 3879)
}

// IPv6 ranges that carry an IPv4 address; the IPv4 address is classified.
var (
	nat64Prefixes = []netip.Prefix{
		netip.MustParsePrefix("64:ff9b::/96"),   // NAT64 well-known prefix (RFC 6052)
		netip.MustParsePrefix("64:ff9b:1::/48"), // NAT64 local-use prefix (RFC 8215)
	}
	sixToFour = netip.MustParsePrefix("2002::/16") // 6to4 (RFC 3056)
)

// internalAddr reports whether a download may not reach a: loopback,
// private (RFC 1918, IPv6 ULA fc00::/7), link-local (169.254.0.0/16,
// fe80::/10), unspecified, multicast, "this network" 0.0.0.0/8,
// carrier-grade NAT 100.64.0.0/10, benchmarking 198.18.0.0/15, reserved
// 240.0.0.0/4 (with
// 255.255.255.255) and site-local fec0::/10. An IPv6 address that carries an
// IPv4 one is classified by the IPv4 address: IPv4-mapped (::ffff:a.b.c.d),
// IPv4-compatible (::a.b.c.d), NAT64 (64:ff9b::/96, the last four bytes;
// 64:ff9b:1::/48, both RFC 6052's /48 layout, bytes 6-7 and 9-10, and the
// last four bytes, internal if either is; an all-zero /48 position is
// skipped) and 6to4 (2002::/16, bytes 2 to
// 5). Teredo (2001::/32)
// is not unpacked. An invalid address counts as internal.
func internalAddr(a netip.Addr) bool {
	if !a.IsValid() {
		return true
	}
	a = a.WithZone("")
	if a.Is4In6() {
		a = a.Unmap()
	} else if a.Is6() {
		b := a.As16()
		switch {
		case [12]byte(b[:12]) == [12]byte{}:
			a = netip.AddrFrom4([4]byte(b[12:])) // IPv4-compatible, including :: and ::1
		case nat64Prefixes[0].Contains(a):
			a = netip.AddrFrom4([4]byte(b[12:]))
		case nat64Prefixes[1].Contains(a):
			// RFC 6052's layout for a /48 (bytes 6-7 and 9-10, byte 8 is
			// the u octet), or a /96 inside the /48 (the last four bytes):
			// internal if either is. An all-zero /48 position is the /96
			// setup, which the last four bytes cover.
			if mid := [4]byte{b[6], b[7], b[9], b[10]}; mid != [4]byte{} && internalAddr(netip.AddrFrom4(mid)) {
				return true
			}
			a = netip.AddrFrom4([4]byte(b[12:]))
		case sixToFour.Contains(a):
			a = netip.AddrFrom4([4]byte(b[2:6]))
		}
	}
	if a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsMulticast() || a.IsUnspecified() {
		return true
	}
	for _, p := range internalPrefixes {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// httpsOnly refuses a redirect to anything but https, and more than
// maxRedirects of them.
func httpsOnly(req *http.Request, via []*http.Request) error {
	if req.URL.Scheme != "https" {
		return fmt.Errorf("refused a redirect to a %s URL; downloads use https only", req.URL.Scheme)
	}
	if req.URL.User != nil {
		return errors.New("refused a redirect to a URL with a user name")
	}
	if len(via) >= maxRedirects {
		return fmt.Errorf("stopped after %d redirects", maxRedirects)
	}
	return nil
}

// fetch downloads url into the file dst (created, never replaced) and
// returns the SHA-256 of what it wrote, in hex. It refuses a status other
// than 200, a body longer than max bytes (by its declared length, or by
// what arrives), a body shorter than its declared length, and a redirect
// away from https. The client's own CheckRedirect is replaced, so a client
// a test injects is held to the same rules. The internal-address guard
// (D92) is part of NewHTTPClient's transport, not of fetch: an injected
// client is not given it, which is how tests reach their local server.
func fetch(ctx context.Context, client *http.Client, url, dst string, max int64) (string, error) {
	if client == nil {
		client = NewHTTPClient()
	}
	c := *client
	c.CheckRedirect = httpsOnly
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	if req.URL.Scheme != "https" {
		return "", fmt.Errorf("refused a %s URL; downloads use https only", req.URL.Scheme)
	}
	resp, err := c.Do(req)
	if err != nil {
		return "", fmt.Errorf("download failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download failed: the server answered %s", resp.Status)
	}
	if resp.ContentLength > max {
		return "", fmt.Errorf("the download is %d bytes, above the limit of %d (tools.max_download_mib)", resp.ContentLength, max)
	}
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, max+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	switch {
	case err != nil:
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return "", fmt.Errorf("the download was cut short after %d bytes", n)
		}
		return "", fmt.Errorf("download failed after %d bytes: %v", n, err)
	case n > max:
		return "", fmt.Errorf("the download is above the limit of %d bytes (tools.max_download_mib)", max)
	case resp.ContentLength >= 0 && n != resp.ContentLength:
		return "", fmt.Errorf("the download was cut short: %d of %d bytes", n, resp.ContentLength)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
