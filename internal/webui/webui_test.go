package webui

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func TestPageCSPHashesOnlyInlineScripts(t *testing.T) {
	inline := "\n var t = 1;\n"
	page := []byte(`<head><script>` + inline + `</script><script type="module" crossorigin src="./assets/a.js"></script>` +
		`<SCRIPT SRC="x.js"></SCRIPT><style>p{}</style></head>`)
	sum := sha256.Sum256([]byte(inline))
	want := "script-src 'self' 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "';"
	csp := PageCSP(page)
	if !strings.Contains(csp, want) || strings.Count(csp, "sha256-") != 1 {
		t.Errorf("CSP %q, want %q", csp, want)
	}
	if strings.Contains(csp, "unsafe") {
		t.Errorf("CSP allows unsafe code: %q", csp)
	}
	if got := PageCSP(nil); strings.Contains(got, "sha256-") || !strings.Contains(got, "script-src 'self';") {
		t.Errorf("CSP of no page: %q", got)
	}
}

func TestBrandName(t *testing.T) {
	for name, want := range map[string]bool{
		"brand.css": true, "brand.json": true, "logo.svg": true, "logo-dark.png": true, "mark_2.webp": true, "favicon.ico": true,
		"logo.min.svg": true,
		"":             false, ".svg": false, ".hidden.svg": false, "logo.SVG": false, "brand.js": false, "other.css": false,
		"other.json": false, "index.html": false, "a/b.svg": false, `a\b.svg`: false, "..": false, "../x.svg": false,
		"x..svg": false, "logo.svg ": false, " logo.svg": false, "lo go.svg": false, "logo.svg\x00.png": false,
		strings.Repeat("a", 125) + ".svg": false, "notes.txt": false, "logo.gif": false,
	} {
		if BrandName(name) != want {
			t.Errorf("BrandName(%q) = %t", name, !want)
		}
	}
}

func TestServes(t *testing.T) {
	for p, want := range map[string]bool{"/": true, "/index.html": true, "/assets/a.js": true, "/brand/brand.css": true, "/x": true,
		"/api": false, "/api/v1/me": false, "/api/": false, "/agent/v1/exec": false, "/agent": false, "/health": false, "": false} {
		if Serves(p) != want {
			t.Errorf("Serves(%q) = %t", p, !want)
		}
	}
}

// TestBrandLinkOutOfTheFolder: a symbolic link in the brand folder to a
// file outside it is never followed (os.Root); a relative link to a file
// inside it is. Skipped where this account cannot make links (Windows
// without developer mode).
func TestBrandLinkOutOfTheFolder(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	secret := filepath.Join(outside, "secret.svg")
	if err := os.WriteFile(secret, []byte("<svg>outside</svg>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "inside.svg"), []byte("<svg>inside</svg>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(dir, "escape.svg")); err != nil {
		t.Skipf("cannot make a symbolic link here: %v", err)
	}
	if err := os.Symlink("inside.svg", filepath.Join(dir, "alias.svg")); err != nil {
		t.Fatal(err)
	}
	// os.Root treats every absolute link as an escape, even one that names a
	// file inside the folder, so it is not followed either.
	if err := os.Symlink(filepath.Join(dir, "inside.svg"), filepath.Join(dir, "absolute.svg")); err != nil {
		t.Fatal(err)
	}
	s := New(Options{Files: fstest.MapFS{"index.html": {Data: []byte("<p>")}}, Built: true, BrandDir: dir})
	defer s.Close()
	for p, want := range map[string]int{"/brand/escape.svg": 404, "/brand/alias.svg": 200, "/brand/absolute.svg": 404,
		"/brand/inside.svg": 200} {
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, p, nil))
		if w.Code != want || strings.Contains(w.Body.String(), "outside") {
			t.Errorf("GET %s: %d %q, want %d", p, w.Code, w.Body.String(), want)
		}
	}
}
