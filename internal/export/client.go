package export

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"

	"github.com/SeanSobey/tool-gateway/internal/config"
	"github.com/SeanSobey/tool-gateway/internal/credential"
)

// maxResponseBytes caps an endpoint's answer read back.
const maxResponseBytes = 64 << 10

// errTooLarge is a request body above the size cap: never sent.
var errTooLarge = errors.New("the request body is larger than the size cap")

// statusKey carries a statusBox in the context of one Export call; the
// transport writes the HTTP status of the answer into it, or marks a body
// it refused to send for its size. The exporter reports a refusal only as
// text, and puts 408 and 500 with the permanent ones, so the shipper reads
// the status itself to tell a permanent refusal (4xx but 408 and 429, D108)
// from a passing failure, and a body too large (split, then skipped) from
// both.
type statusKey struct{}

type statusBox struct {
	code     int
	tooLarge bool
}

// statusTransport records each answer's status in the request's statusBox,
// and refuses, unsent, a body above max bytes as it would go on the wire
// (compressed). The exporter's own cap counts bytes before compression and
// is reported only as text, so it is switched off and this one used.
type statusTransport struct {
	base http.RoundTripper
	max  int
}

func (t statusTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	box, _ := r.Context().Value(statusKey{}).(*statusBox)
	if r.Body != nil && r.Body != http.NoBody {
		data, err := io.ReadAll(io.LimitReader(r.Body, int64(t.max)+1))
		_ = r.Body.Close()
		if err != nil {
			return nil, err
		}
		if len(data) > t.max {
			if box != nil {
				box.tooLarge = true
			}
			return nil, errTooLarge
		}
		r = r.Clone(r.Context())
		r.Body = io.NopCloser(bytes.NewReader(data))
		r.ContentLength = int64(len(data))
	}
	resp, err := t.base.RoundTrip(r)
	if resp != nil && box != nil {
		box.code = resp.StatusCode
	}
	return resp, err
}

// tlsConfig is the TLS the exporter uses for https: TLS 1.2 or later, the
// system's roots plus ca_file's certificates. Nil for http (a loopback
// address only, checked by config).
func tlsConfig(cfg *config.OTLPConfig) (*tls.Config, error) {
	if cfg.URL.Scheme != "https" {
		return nil, nil
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if len(cfg.CAPEM) > 0 && !pool.AppendCertsFromPEM(cfg.CAPEM) {
		return nil, errors.New("export.otlp.ca_file holds no PEM certificate")
	}
	return &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}, nil
}

// httpClient is the exporter's own HTTP client: the TLS above, the proxy
// from HTTPS_PROXY and NO_PROXY as the tool store uses (never for a
// loopback address), no redirect followed (a redirect would carry the
// headers and the records to another address; it counts as a passing
// failure), the request time bounded.
func httpClient(cfg *config.OTLPConfig, tc *tls.Config, maxBytes int) *http.Client {
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          4,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
		TLSClientConfig:       tc,
	}
	return &http.Client{
		Transport: statusTransport{base: tr, max: maxBytes},
		Timeout:   cfg.Wait,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// newExporter builds the OTLP/HTTP exporter with every option given
// explicitly, so no OTEL_EXPORTER_OTLP_* variable changes anything: the
// endpoint URL and its path, TLS (none for http, so a certificate variable
// cannot be loaded either), the headers, the timeout, gzip compression, the
// answer size cap, the exporter's own request cap switched off (the
// transport's, on the compressed body, replaces it), and the SDK's own
// retries switched off (the shipper retries, with its cursor, D107).
func newExporter(cfg *config.OTLPConfig, headers map[string]string, maxBytes int) (*otlploghttp.Exporter, error) {
	tc, err := tlsConfig(cfg)
	if err != nil {
		return nil, err
	}
	h := make(map[string]string, len(headers))
	for k, v := range headers {
		h[k] = v
	}
	return otlploghttp.New(context.Background(),
		otlploghttp.WithEndpointURL(cfg.URL.String()),
		otlploghttp.WithURLPath(cfg.URL.Path),
		otlploghttp.WithTLSClientConfig(tc),
		otlploghttp.WithHeaders(h),
		otlploghttp.WithTimeout(cfg.Wait),
		otlploghttp.WithCompression(otlploghttp.GzipCompression),
		otlploghttp.WithRetry(otlploghttp.RetryConfig{Enabled: false}),
		otlploghttp.WithMaxRequestSize(0),
		otlploghttp.WithMaxResponseSize(maxResponseBytes),
		otlploghttp.WithProxy(http.ProxyFromEnvironment),
		otlploghttp.WithHTTPClient(httpClient(cfg, tc, maxBytes)),
	)
}

// readHeaders reads every header's value from its env file (D105). The error
// names the header and the variable, never a value.
func readHeaders(cfg *config.OTLPConfig, envDirs []string) (map[string]string, error) {
	out := map[string]string{}
	for _, name := range cfg.HeaderNames() {
		ref := cfg.Headers[name]
		vals, err := credential.ReadEnvFile(ref.Path, envDirs, []string{ref.Variable})
		if err != nil {
			return nil, fmt.Errorf("export.otlp.headers.%s: %v", name, err)
		}
		out[name] = vals[ref.Variable]
	}
	return out, nil
}
