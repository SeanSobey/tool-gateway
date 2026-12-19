// Package webui serves the admin UI the core embeds, and the brand
// folder the UI loads from /brand/ (D48).
//
// The UI is static files, embedded in the binary. A default build embeds a
// placeholder page that says the UI was not built (embed_placeholder.go),
// so Go builds and tests need no Node; a release build embeds the built UI
// from internal/webui/dist with the tgui build tag (embed_dist.go).
//
// Everything here is public: the guard checks the Host, the Origin and the
// peer, but no token, for GET and HEAD of the paths Serves accepts. The
// files hold nothing secret (they are in the binary), and every response
// says it may not be framed, read cross-origin or sniffed.
package webui

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path"
	"regexp"
	"strings"
	"time"
)

// Embedded returns the UI files embedded in this binary, and whether they
// are the built UI (true) or the placeholder page (false).
func Embedded() (fs.FS, bool) { return embedded() }

// Serves reports whether a path is the UI's: anything but the admin API,
// the agent endpoints and health.
func Serves(p string) bool {
	switch {
	case p == "/api" || strings.HasPrefix(p, "/api/"),
		p == "/agent" || strings.HasPrefix(p, "/agent/"),
		p == "/health":
		return false
	}
	return strings.HasPrefix(p, "/")
}

// BrandPrefix is where the brand folder is served.
const BrandPrefix = "/brand/"

// MaxBrandFileBytes bounds a brand file the core will serve.
const MaxBrandFileBytes = 4 << 20

// BrandCSP is the Content-Security-Policy of every /brand/ response. A brand
// file opened on its own (an SVG most of all) is a document on the core's
// origin; this policy runs no script in it (sandbox without allow-scripts,
// and no script-src), loads nothing but its own inline styles and images
// from the core or data: URLs, and may not be framed. It does not apply
// when the UI uses the file as a stylesheet or an image: then the UI
// page's policy governs.
const BrandCSP = "default-src 'none'; style-src 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'; sandbox"

// Options configure a Server.
type Options struct {
	// Files are the UI's files; nil means the embedded ones.
	Files fs.FS
	// Built says whether Files is the built UI. Ignored when Files is nil.
	Built bool
	// BrandDir is the brand folder from config.yaml (ui.brand_dir), or ""
	// for the brand the UI ships with (brand/ in Files).
	BrandDir string
	// Warn receives a warning, once, when BrandDir cannot be used.
	Warn func(msg string)
	// Logger receives the server's own messages. Nil discards them.
	Logger *log.Logger
}

// Server serves the UI and the brand folder.
type Server struct {
	files    fs.FS
	built    bool
	csp      string
	brand    fs.FS    // the brand folder: brand/ of files, or the configured folder
	brandDir *os.Root // the configured folder, when it could be opened
	logger   *log.Logger
}

// New returns a Server. It reads index.html once to work out the hashes of
// its inline scripts for the page's Content-Security-Policy.
func New(opts Options) *Server {
	s := &Server{files: opts.Files, built: opts.Built, logger: opts.Logger}
	if s.files == nil {
		s.files, s.built = embedded()
	}
	if s.logger == nil {
		s.logger = log.New(io.Discard, "", 0)
	}
	index, _ := fs.ReadFile(s.files, "index.html")
	s.csp = PageCSP(index)
	s.brand, _ = fs.Sub(s.files, "brand")
	if opts.BrandDir != "" {
		root, err := openBrandDir(opts.BrandDir)
		if err != nil {
			if opts.Warn != nil {
				opts.Warn(fmt.Sprintf("warning: the brand folder in config.yaml (ui.brand_dir) cannot be used, so the UI's own brand is served: %v", err))
			}
		} else {
			s.brandDir = root
			s.brand = root.FS()
		}
	}
	return s
}

// openBrandDir opens the configured brand folder as an os.Root, which
// refuses any name that leaves the folder, through ".." or a symbolic link.
func openBrandDir(dir string) (*os.Root, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a folder", dir)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	if _, err := fs.ReadDir(root.FS(), "."); err != nil {
		_ = root.Close()
		return nil, err
	}
	return root, nil
}

// Close releases the brand folder.
func (s *Server) Close() error {
	if s.brandDir != nil {
		return s.brandDir.Close()
	}
	return nil
}

// Built reports whether the server has the built UI, not the placeholder.
func (s *Server) Built() bool { return s.built }

// CSP is the Content-Security-Policy of the UI's own responses.
func (s *Server) CSP() string { return s.csp }

var inlineScriptRe = regexp.MustCompile(`(?is)<script\b([^>]*)>(.*?)</script\s*>`)
var srcAttrRe = regexp.MustCompile(`(?i)\bsrc\s*=`)

// PageCSP is the UI's Content-Security-Policy: everything from the core's
// own origin only, plus the exact inline scripts index.html holds, by
// SHA-256 hash (the built UI has one, which applies the remembered colour
// theme before the first paint). Images may also be data: URLs (the page's
// empty favicon). No inline style, no eval, no plug-ins, no framing, no
// form posts and no <base>.
func PageCSP(index []byte) string {
	script := "script-src 'self'"
	for _, m := range inlineScriptRe.FindAllSubmatch(index, -1) {
		if srcAttrRe.Match(m[1]) {
			continue
		}
		sum := sha256.Sum256(m[2])
		script += " 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	}
	return "default-src 'none'; " + script + "; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self'; " +
		"manifest-src 'self'; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
}

// contentTypes are the types the server sends, by extension. A file of any
// other type is sent as application/octet-stream; the types never come
// from the operating system's registry.
var contentTypes = map[string]string{
	".html":  "text/html; charset=utf-8",
	".js":    "text/javascript; charset=utf-8",
	".mjs":   "text/javascript; charset=utf-8",
	".css":   "text/css; charset=utf-8",
	".json":  "application/json",
	".svg":   "image/svg+xml",
	".png":   "image/png",
	".webp":  "image/webp",
	".ico":   "image/x-icon",
	".woff2": "font/woff2",
	".woff":  "font/woff",
	".txt":   "text/plain; charset=utf-8",
}

func contentType(name string) string {
	if t, ok := contentTypes[path.Ext(name)]; ok {
		return t
	}
	return "application/octet-stream"
}

// common sets the headers every response of this package carries.
func common(h http.Header) {
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
}

// ServeHTTP serves GET and HEAD of a UI path. The guard has checked the
// Host, the Origin and the peer.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	common(h)
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		h.Set("Allow", "GET, HEAD")
		h.Set("Content-Security-Policy", s.csp)
		http.Error(w, "only GET and HEAD are accepted", http.StatusMethodNotAllowed)
		return
	}
	if r.URL.Path == strings.TrimSuffix(BrandPrefix, "/") || strings.HasPrefix(r.URL.Path, BrandPrefix) {
		s.serveBrand(w, r)
		return
	}
	h.Set("Content-Security-Policy", s.csp)
	name := strings.TrimPrefix(r.URL.Path, "/")
	if name == "" {
		name = "index.html"
	}
	// A dot file or folder, or a backslash, is never a UI file and never
	// gets the page in its place.
	if strings.Contains(name, `\`) || strings.HasPrefix(name, ".") || strings.Contains(name, "/.") {
		http.Error(w, "no such file", http.StatusNotFound)
		return
	}
	if fs.ValidPath(name) {
		if data, ok := readRegular(s.files, name, 0); ok {
			s.send(w, r, name, data)
			return
		}
	}
	// The index fallback: the UI routes by the URL hash, so any other
	// path that names no file (no extension, not under assets/) gets the
	// page. A missing asset is 404, never the page in its place.
	if path.Ext(name) != "" || strings.HasPrefix(name, "assets/") {
		http.Error(w, "no such file", http.StatusNotFound)
		return
	}
	data, ok := readRegular(s.files, "index.html", 0)
	if !ok {
		http.Error(w, "the admin UI has no index.html", http.StatusNotFound)
		return
	}
	s.send(w, r, "index.html", data)
}

func (s *Server) send(w http.ResponseWriter, r *http.Request, name string, data []byte) {
	h := w.Header()
	h.Set("Content-Type", contentType(name))
	if strings.HasPrefix(name, "assets/") {
		// Vite names assets by their content: they never change.
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		h.Set("Cache-Control", "no-cache")
	}
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

// brandNameRe is a brand file's name: one path segment, no leading dot.
var brandNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*(\.[A-Za-z0-9_-]+)*$`)

// brandImage are the image types a brand folder may hold.
var brandImage = map[string]bool{".svg": true, ".png": true, ".webp": true, ".ico": true}

// BrandName reports whether a name is one the brand folder serves:
// brand.css, brand.json, or an image (.svg.png.webp.ico, lower
// case), as a single segment of at most 128 characters.
func BrandName(name string) bool {
	if len(name) > 128 || !brandNameRe.MatchString(name) {
		return false
	}
	return name == "brand.css" || name == "brand.json" || brandImage[path.Ext(name)]
}

// serveBrand serves one file of the brand folder. Anything but a plain name
// BrandName accepts is 404: no listing, no subfolders, no encoded
// characters, nothing outside the folder.
func (s *Server) serveBrand(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Security-Policy", BrandCSP)
	notFound := func() { http.Error(w, "no such brand file", http.StatusNotFound) }
	if r.URL.RawPath != "" || strings.Contains(r.URL.EscapedPath(), "%") {
		notFound()
		return
	}
	name, ok := strings.CutPrefix(r.URL.Path, BrandPrefix)
	if !ok || !BrandName(name) || s.brand == nil {
		notFound()
		return
	}
	data, found := readRegular(s.brand, name, MaxBrandFileBytes)
	if !found {
		notFound()
		return
	}
	h.Set("Content-Type", contentType(name))
	h.Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

// readRegular reads a regular file of fsys, at most max bytes when max > 0.
// A folder, a device, a link that leaves an os.Root, or a file too large is
// not found.
func readRegular(fsys fs.FS, name string, max int64) ([]byte, bool) {
	f, err := fsys.Open(name)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || (max > 0 && info.Size() > max) {
		return nil, false
	}
	limit := info.Size() + 1
	if max > 0 && limit > max+1 {
		limit = max + 1
	}
	data, err := io.ReadAll(io.LimitReader(f, limit))
	if err != nil || (max > 0 && int64(len(data)) > max) {
		return nil, false
	}
	return data, true
}
