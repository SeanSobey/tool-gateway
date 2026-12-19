package core

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/config"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/webui"
)

const themeScript = "\n      try { document.documentElement.dataset.theme = 'dark'; } catch (e) {}\n    "

// builtUI is a stand-in for the built admin UI, shaped like Vite's output:
// an index.html with one inline script, hashed assets and the default
// brand.
func builtUI() fstest.MapFS {
	return fstest.MapFS{
		"index.html": {Data: []byte(`<!doctype html><html><head><script>` + themeScript + `</script>` +
			`<script type="module" crossorigin src="./assets/index-abc.js"></script>` +
			`<link rel="stylesheet" crossorigin href="./assets/index-abc.css"></head><body><div id="root"></div></body></html>`)},
		"assets/index-abc.js":    {Data: []byte("console.log('ui')")},
		"assets/index-abc.css":   {Data: []byte("body{margin:0}")},
		"assets/inter.woff2":     {Data: []byte("wOF2")},
		"assets/logo.svg":        {Data: []byte("<svg xmlns='http://www.w3.org/2000/svg'/>")},
		"brand/brand.css":        {Data: []byte(":root{--brand:#123456}")},
		"brand/brand.json":       {Data: []byte(`{"name":"Neutral"}`)},
		"brand/logo.svg":         {Data: []byte("<svg xmlns='http://www.w3.org/2000/svg'><script>alert(1)</script></svg>")},
		"brand/notes.txt":        {Data: []byte("not served")},
		"brand/sub/logo.svg":     {Data: []byte("<svg/>")},
		"brand/folder.svg/x.svg": {Data: []byte("<svg/>")},
	}
}

// get sends a GET with no token, as a browser loading the page does.
func (e *env) get(path string, edit func(*http.Request)) (*http.Response, string) {
	e.t.Helper()
	resp, data := e.request(http.MethodGet, path, "", func(r *http.Request) {
		r.Header.Del("Authorization")
		r.Header.Del("Content-Type")
		if edit != nil {
			edit(r)
		}
	})
	return resp, string(data)
}

func checkPageHeaders(t *testing.T, what string, h http.Header) {
	t.Helper()
	csp := h.Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'none'", "script-src 'self'", "style-src 'self'", "connect-src 'self'", "frame-ancestors 'none'", "object-src 'none'", "base-uri 'none'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("%s: CSP %q lacks %q", what, csp, want)
		}
	}
	if strings.Contains(csp, "unsafe-inline") || strings.Contains(csp, "unsafe-eval") {
		t.Errorf("%s: CSP allows inline code: %q", what, csp)
	}
	checkCommonHeaders(t, what, h)
}

func checkCommonHeaders(t *testing.T, what string, h http.Header) {
	t.Helper()
	for k, want := range map[string]string{"X-Content-Type-Options": "nosniff", "Referrer-Policy": "no-referrer", "X-Frame-Options": "DENY",
		"Cross-Origin-Resource-Policy": "same-origin"} {
		if h.Get(k) != want {
			t.Errorf("%s: %s is %q, want %q", what, k, h.Get(k), want)
		}
	}
	for k := range h {
		if strings.HasPrefix(strings.ToLower(k), "access-control-") || strings.EqualFold(k, "Set-Cookie") {
			t.Errorf("%s: sends %s", what, k)
		}
	}
}

// TestUIServing serves a built UI: the page and its assets with their
// types and security headers and no token, the index fallback for the hash
// router, 404 for a missing asset, and the guard's other checks unchanged.
func TestUIServing(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, envOptions{ui: builtUI(), uiBuilt: true}, fakebackend.PackOptions{}, fakebackend.AllowAll)
	sum := sha256.Sum256([]byte(themeScript))
	hash := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	cases := []struct {
		path, ctype, body string
	}{
		{"/", "text/html; charset=utf-8", `<div id="root">`},
		{"/index.html", "text/html; charset=utf-8", `<div id="root">`},
		{"/sign-in", "text/html; charset=utf-8", `<div id="root">`},
		{"/some/deep/route", "text/html; charset=utf-8", `<div id="root">`},
		{"/assets/index-abc.js", "text/javascript; charset=utf-8", "console.log"},
		{"/assets/index-abc.css", "text/css; charset=utf-8", "margin"},
		{"/assets/inter.woff2", "font/woff2", "wOF2"},
		{"/assets/logo.svg", "image/svg+xml", "<svg"},
	}
	for _, c := range cases {
		resp, body := e.get(c.path, nil)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != c.ctype || !strings.Contains(body, c.body) {
			t.Errorf("GET %s: %d %q %.60q", c.path, resp.StatusCode, resp.Header.Get("Content-Type"), body)
		}
		checkPageHeaders(t, c.path, resp.Header)
		if !strings.Contains(resp.Header.Get("Content-Security-Policy"), hash) {
			t.Errorf("GET %s: the CSP does not allow the page's inline script by hash: %s", c.path, resp.Header.Get("Content-Security-Policy"))
		}
	}
	if resp, _ := e.get("/assets/index-abc.js", nil); !strings.Contains(resp.Header.Get("Cache-Control"), "immutable") {
		t.Errorf("assets are not cached: %q", resp.Header.Get("Cache-Control"))
	}
	if resp, _ := e.get("/", nil); resp.Header.Get("Cache-Control") != "no-cache" {
		t.Errorf("the page's Cache-Control: %q", resp.Header.Get("Cache-Control"))
	}
	for _, p := range []string{"/assets/missing.js", "/missing.js", "/assets/", "/assets/sub", "/favicon.ico"} {
		if resp, body := e.get(p, nil); resp.StatusCode != http.StatusNotFound || strings.Contains(body, "root") {
			t.Errorf("GET %s: %d, want 404 and not the page", p, resp.StatusCode)
		}
	}
	// HEAD works; other methods need a token, then find nothing.
	resp, _ := e.request(http.MethodHead, "/", "", func(r *http.Request) { r.Header.Del("Authorization") })
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/html; charset=utf-8" {
		t.Errorf("HEAD /: %d", resp.StatusCode)
	}
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodOptions} {
		resp, _ := e.request(m, "/", "{}", func(r *http.Request) { r.Header.Del("Authorization") })
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s / without a token: %d", m, resp.StatusCode)
		}
	}
	// The guard's checks still apply to the public files.
	port := strconv.Itoa(e.core.Port())
	if resp, _ := e.get("/", func(r *http.Request) { r.Host = "evil.test:" + port }); resp.StatusCode != http.StatusForbidden {
		t.Errorf("a foreign Host: %d", resp.StatusCode)
	}
	if resp, _ := e.get("/", func(r *http.Request) { r.Header.Set("Origin", "http://evil.test") }); resp.StatusCode != http.StatusForbidden {
		t.Errorf("a foreign Origin: %d", resp.StatusCode)
	}
	// The UI paths do not reach the agent endpoints or health.
	for _, p := range []string{"/health", "/agent/v1/exec", "/agent/v1/nothing", "/api/v1/nothing", "/api"} {
		if resp, _ := e.get(p, nil); resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("GET %s without a token: %d", p, resp.StatusCode)
		}
	}
	// A path that tries to leave the UI's files ends in 404: the server
	// cleans ".." (redirecting to the clean path, which the client
	// follows), and what is left names no file. The state folder's
	// config.yaml, which these paths aim at, is never served.
	if _, err := os.Stat(filepath.Join(e.dir, "config.yaml")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		"/assets/../../config.yaml", "/../config.yaml", "/assets/%2e%2e/%2e%2e/config.yaml", "/..%2fconfig.yaml",
		"/assets/..%2f..%2fconfig.yaml", "/assets/..%5c..%5cconfig.yaml", `/assets/..\..\config.yaml`, "/config.yaml",
		"/assets/%00.js", "/.git/config", "/assets/index-abc.js/..%2f..%2fconfig.yaml",
	} {
		resp, body := e.get(p, nil)
		if resp.StatusCode != http.StatusNotFound || strings.Contains(body, "schema:") || strings.Contains(body, `<div id="root">`) {
			t.Errorf("GET %s: %d %.60q (ended at %s), want 404", p, resp.StatusCode, body, resp.Request.URL.Path)
		}
	}
}

// TestUIPlaceholder: a binary built without the UI serves a page that says
// so, with the same headers, and the admin API is unaffected.
func TestUIPlaceholder(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	if e.core.ui.Built() {
		t.Skip("this test binary was built with the tgui tag")
	}
	for _, p := range []string{"/", "/some/route"} {
		resp, body := e.get(p, nil)
		if resp.StatusCode != http.StatusOK || !strings.Contains(body, "not built") || resp.Header.Get("Content-Type") != "text/html; charset=utf-8" {
			t.Errorf("GET %s: %d %.80q", p, resp.StatusCode, body)
		}
		checkPageHeaders(t, p, resp.Header)
		if strings.Contains(resp.Header.Get("Content-Security-Policy"), "sha256-") {
			t.Errorf("the placeholder has no inline script, but the CSP allows one")
		}
	}
	if resp, _ := e.get("/brand/brand.css", nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("the placeholder serves a brand: %d", resp.StatusCode)
	}
	if status, _, _ := e.api(alex, http.MethodGet, "/me", nil); status != http.StatusOK {
		t.Errorf("GET /me: %d", status)
	}
}

func checkBrandHeaders(t *testing.T, what string, h http.Header) {
	t.Helper()
	if h.Get("Content-Security-Policy") != webui.BrandCSP {
		t.Errorf("%s: CSP %q", what, h.Get("Content-Security-Policy"))
	}
	checkCommonHeaders(t, what, h)
}

// TestBrandFromTheUI serves the brand the UI ships with, and refuses every
// name the brand folder does not serve.
func TestBrandFromTheUI(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, envOptions{ui: builtUI(), uiBuilt: true}, fakebackend.PackOptions{}, fakebackend.AllowAll)
	for p, ctype := range map[string]string{"/brand/brand.css": "text/css; charset=utf-8", "/brand/brand.json": "application/json", "/brand/logo.svg": "image/svg+xml"} {
		resp, _ := e.get(p, nil)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != ctype {
			t.Errorf("GET %s: %d %q", p, resp.StatusCode, resp.Header.Get("Content-Type"))
		}
		checkBrandHeaders(t, p, resp.Header)
	}
	hostileBrandPaths(t, e)
}

// hostileBrandPaths checks names the brand folder never serves.
func hostileBrandPaths(t *testing.T, e *env) {
	t.Helper()
	for _, p := range []string{
		"/brand/", "/brand", "/brand/notes.txt", "/brand/brand.js", "/brand/index.html", "/brand/sub/logo.svg",
		"/brand/folder.svg", "/brand/.hidden.svg", "/brand/LOGO.SVG", "/brand/logo.SVG", "/brand/logo.svg.txt",
		"/brand/%2e%2e/index.html", "/brand/..%2findex.html", "/brand/..%5cindex.html", "/brand/sub%2flogo.svg",
		"/brand/%6cogo.svg", "/brand/logo%2esvg", "/brand/logo.svg%00.png", "/brand/..", "/brand/missing.png",
		"/brand/" + strings.Repeat("a", 130) + ".svg",
	} {
		resp, body := e.get(p, nil)
		// The server redirects a path with ".." to its clean form (the
		// client follows); what matters is that nothing under /brand/ is
		// served for it.
		underBrand := strings.HasPrefix(resp.Request.URL.Path, "/brand/")
		if (underBrand && resp.StatusCode == http.StatusOK) || strings.Contains(body, "Neutral") || strings.Contains(body, "brand-custom") || strings.Contains(body, "--brand") {
			t.Errorf("GET %s: %d %.60q (served for %s)", p, resp.StatusCode, body, resp.Request.URL.Path)
		}
	}
}

// TestBrandFromConfig serves the folder config.yaml names in place of the
// UI's brand, refuses links out of it, and falls back with one warning when
// the folder cannot be used.
func TestBrandFromConfig(t *testing.T) {
	t.Parallel()
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.svg")
	if err := os.WriteFile(secret, []byte("<svg>outside</svg>"), 0o600); err != nil {
		t.Fatal(err)
	}
	brand := filepath.Join(t.TempDir(), "brand")
	files := map[string]string{"brand.css": ":root{--brand-custom:1}", "brand.json": `{"name":"brand-custom"}`, "logo.png": "\x89PNG", "mark.webp": "RIFF", "favicon.ico": "\x00\x00\x01\x00", "notes.txt": "no"}
	for name, data := range files {
		if err := os.MkdirAll(brand, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(brand, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(brand, "big.png"), make([]byte, webui.MaxBrandFileBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(brand, "folder.svg"), 0o700); err != nil {
		t.Fatal(err)
	}
	linked := os.Symlink(secret, filepath.Join(brand, "escape.svg")) == nil
	cfg := "ui:\n  brand_dir: " + strconvQuote(filepath.ToSlash(brand))
	e := newEnvWith(t, envOptions{ui: builtUI(), uiBuilt: true}, fakebackend.PackOptions{}, fakebackend.AllowAll, cfg)
	for p, ctype := range map[string]string{"/brand/brand.css": "text/css; charset=utf-8", "/brand/brand.json": "application/json",
		"/brand/logo.png": "image/png", "/brand/mark.webp": "image/webp", "/brand/favicon.ico": "image/x-icon"} {
		resp, body := e.get(p, nil)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != ctype || body != files[strings.TrimPrefix(p, "/brand/")] {
			t.Errorf("GET %s: %d %q %q", p, resp.StatusCode, resp.Header.Get("Content-Type"), body)
		}
		checkBrandHeaders(t, p, resp.Header)
	}
	// The configured folder replaces the UI's brand: the UI's logo.svg
	// is not served from it.
	if resp, _ := e.get("/brand/logo.svg", nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("the UI's logo was served beside the configured brand: %d", resp.StatusCode)
	}
	if resp, _ := e.get("/brand/big.png", nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("a brand file over the size limit: %d", resp.StatusCode)
	}
	if linked {
		if resp, body := e.get("/brand/escape.svg", nil); resp.StatusCode != http.StatusNotFound || strings.Contains(body, "outside") {
			t.Errorf("a link out of the brand folder was followed: %d", resp.StatusCode)
		}
	} else {
		t.Log("this machine cannot make symbolic links; the link case is not run")
	}
	hostileBrandPaths(t, e)
	if strings.Contains(e.logs.String(), "warning") {
		t.Errorf("a usable brand folder logged a warning:\n%s", e.logs.String())
	}

	// A folder that does not exist: one warning, the UI's brand.
	missing := "ui:\n  brand_dir: " + strconvQuote(filepath.ToSlash(filepath.Join(t.TempDir(), "nothing-here")))
	m := newEnvWith(t, envOptions{ui: builtUI(), uiBuilt: true}, fakebackend.PackOptions{}, fakebackend.AllowAll, missing)
	if n := strings.Count(m.logs.String(), "tg: warning: the brand folder"); n != 1 {
		t.Errorf("%d warnings for a missing brand folder:\n%s", n, m.logs.String())
	}
	if resp, body := m.get("/brand/brand.css", nil); resp.StatusCode != http.StatusOK || !strings.Contains(body, "--brand:#123456") {
		t.Errorf("no fallback to the UI's brand: %d %q", resp.StatusCode, body)
	}
	m.get("/brand/brand.json", nil)
	if n := strings.Count(m.logs.String(), "tg: warning: the brand folder"); n != 1 {
		t.Errorf("the warning was repeated: %d", n)
	}
	// A file, not a folder: the same.
	f := "ui:\n  brand_dir: " + strconvQuote(filepath.ToSlash(secret))
	ff := newEnvWith(t, envOptions{ui: builtUI(), uiBuilt: true}, fakebackend.PackOptions{}, fakebackend.AllowAll, f)
	if !strings.Contains(ff.logs.String(), "is not a folder") {
		t.Errorf("a file as the brand folder:\n%s", ff.logs.String())
	}
	resp, _ := ff.get("/brand/brand.css", nil)
	if resp.StatusCode != http.StatusOK {
		t.Errorf("no fallback for a file as the brand folder: %d", resp.StatusCode)
	}
}

func strconvQuote(s string) string { return strconv.Quote(s) }

// TestStaticFilesDoNotKeepTheCoreAlive: the UI's files take no token, so
// fetching them is not activity. A core with a short idle timeout stops
// while a page keeps fetching them; an authenticated API call does count.
func TestStaticFilesDoNotKeepTheCoreAlive(t *testing.T) {
	// Counting, without the clock: a static GET leaves the last activity
	// alone, an admin API call moves it.
	e := newEnvWith(t, envOptions{ui: builtUI(), uiBuilt: true}, fakebackend.PackOptions{}, fakebackend.AllowAll)
	// Serve sets the last activity once, before it starts serving; the
	// test's core runs Serve in a goroutine, so the value is read only
	// after a first request has been answered, which proves Serve has set
	// it. That request is a static GET, so it cannot move the value itself.
	if resp, _ := e.get("/", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("the first static GET: %d", resp.StatusCode)
	}
	before := e.core.lastActive.Load()
	for _, p := range []string{"/", "/assets/index-abc.js", "/brand/brand.css", "/some/route", "/assets/missing.js"} {
		e.get(p, nil)
	}
	if e.core.lastActive.Load() != before {
		t.Error("serving static files counted as activity")
	}
	if status, _, _ := e.api(alex, http.MethodGet, "/me", nil); status != http.StatusOK || e.core.lastActive.Load() == before {
		t.Errorf("an admin API call did not count as activity (status %d)", status)
	}

	// The idle stop, with static GETs arriving all the time.
	dir := t.TempDir()
	packs := filepath.Join(dir, "packs")
	if err := fakebackend.WritePack(packs, fakebackend.PackOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := fakebackend.WriteConfig(dir, packs, "idle_timeout: 300ms"); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(filepath.Join(dir, state.ConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	c, err := New(Options{StateDir: dir, Config: cfg, LocalUser: alex, UI: builtUI(), UIBuilt: true})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Listen(); err != nil {
		t.Fatal(err)
	}
	done := make(chan string, 1)
	go func() { done <- c.Serve(context.Background()) }()
	stop := make(chan struct{})
	served := make(chan int, 1)
	go func() {
		n := 0
		defer func() { served <- n }()
		for {
			select {
			case <-stop:
				return
			default:
			}
			resp, err := http.Get("http://127.0.0.1:" + strconv.Itoa(c.Port()) + "/brand/brand.css")
			if err != nil {
				return // the core has stopped
			}
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				n++
			}
		}
	}()
	select {
	case reason := <-done:
		if !strings.HasPrefix(reason, "idle") {
			t.Errorf("stopped because %q", reason)
		}
	case <-time.After(10 * time.Second):
		c.Stop("test")
		t.Error("static GETs kept the core from stopping when idle")
	}
	close(stop)
	if n := <-served; n == 0 {
		t.Error("no static GET was served while the core ran")
	}
}
