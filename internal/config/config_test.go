package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const sample = `schema: tg-config/v0
packs_dir: packs
idle_timeout: 5m
`

const legacySample = sample + `connections:
  - pack: glab
    host: gitlab.example.test
`

func TestParse(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	c, err := Parse(path, []byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if c.Idle != 5*time.Minute || c.Wait != DefaultQueueWait {
		t.Errorf("durations %s %s", c.Idle, c.Wait)
	}
	if c.PacksPath != filepath.Join(filepath.Dir(path), "packs") {
		t.Errorf("packs path %s", c.PacksPath)
	}
}

func TestConnectionsAreNoLongerAccepted(t *testing.T) {
	_, err := Parse("config.yaml", []byte(legacySample))
	if err == nil || !strings.Contains(err.Error(), "connections") {
		t.Fatalf("connections accepted by the strict parser: %v", err)
	}
}

func TestParseLegacy(t *testing.T) {
	c, conns, err := ParseLegacy("config.yaml", []byte(legacySample))
	if err != nil {
		t.Fatal(err)
	}
	if c.Idle != 5*time.Minute || len(conns) != 1 || conns[0].Pack != "glab" || conns[0].Host != "gitlab.example.test" {
		t.Errorf("legacy parse: %+v %+v", c, conns)
	}
	if _, conns, err := ParseLegacy("config.yaml", []byte(sample)); err != nil || conns != nil {
		t.Errorf("a file without connections: %v %v", conns, err)
	}
}

func TestParseIsStrict(t *testing.T) {
	bad := map[string]string{
		"unknown field": sample + "token: x\n",
		"bad idle":      strings.Replace(sample, "5m", "soon", 1),
		"no packs_dir":  strings.Replace(sample, "packs_dir: packs\n", "", 1),
		"wrong schema":  strings.Replace(sample, "v0", "v9", 1),
		"bad wait":      sample + "queue_wait: 2h\n",
	}
	for name, content := range bad {
		if _, err := Parse("config.yaml", []byte(content)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	legacyBad := map[string]string{
		"url host":        strings.Replace(legacySample, "gitlab.example.test", "https://gitlab.example.test", 1),
		"host with path":  strings.Replace(legacySample, "gitlab.example.test", "gitlab.example.test/x", 1),
		"two connections": legacySample + "  - pack: glab\n    host: other.example.test\n",
		"unknown field":   legacySample + "token: x\n",
	}
	for name, content := range legacyBad {
		if _, _, err := ParseLegacy("config.yaml", []byte(content)); err == nil {
			t.Errorf("legacy %s: no error", name)
		}
	}
}

// TestUIBrandDir: ui.brand_dir is optional, made absolute against the
// file's folder, and the ui section is strict like the rest.
func TestUIBrandDir(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	c, err := Parse(path, []byte(sample))
	if err != nil || c.UI.BrandPath != "" {
		t.Fatalf("no ui section: %v %q", err, c.UI.BrandPath)
	}
	c, err = Parse(path, []byte(sample+"ui:\n  brand_dir: brand\n"))
	if err != nil || c.UI.BrandPath != filepath.Join(filepath.Dir(path), "brand") {
		t.Errorf("relative brand_dir: %v %q", err, c.UI.BrandPath)
	}
	abs := filepath.Join(t.TempDir(), "b")
	if c, err = Parse(path, []byte(sample+"ui:\n  brand_dir: "+filepath.ToSlash(abs)+"\n")); err != nil || c.UI.BrandPath != abs {
		t.Errorf("absolute brand_dir: %v %q", err, c.UI.BrandPath)
	}
	if _, err := Parse(path, []byte(sample+"ui:\n  brand: x\n")); err == nil || !strings.Contains(err.Error(), "brand") {
		t.Errorf("an unknown ui field was accepted: %v", err)
	}
}

// TestMCPServers: where an MCP pack's server is installed, with the
// folder made absolute and the version checked.
func TestMCPServers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	c, err := Parse(path, []byte("schema: tg-config/v0\npacks_dir: packs\nmcp_servers:\n  notes:\n    dir: servers/notes\n    version: 0.3.0\n"))
	if err != nil {
		t.Fatal(err)
	}
	s := c.MCPServers["notes"]
	if s == nil || s.Version != "0.3.0" || s.Path != filepath.Join(filepath.Dir(path), "servers", "notes") {
		t.Errorf("mcp_servers %+v", s)
	}
	for _, bad := range []string{
		"mcp_servers:\n  Bad_ID:\n    dir: x\n    version: 1.0.0\n",
		"mcp_servers:\n  notes:\n    version: 1.0.0\n",
		"mcp_servers:\n  notes:\n    dir: x\n    version: latest\n",
		"mcp_servers:\n  notes:\n    dir: x\n    version: 1.0.0\n    url: http://x\n",
	} {
		if _, err := Parse(path, []byte("schema: tg-config/v0\npacks_dir: packs\n"+bad)); err == nil {
			t.Errorf("accepted:\n%s", bad)
		}
	}
}

// TestOfferOSStore: credentials.offer_os_store is on unless it is set to
// false; anything but a boolean is refused.
func TestOfferOSStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	for text, want := range map[string]bool{
		"":                                      true,
		"credentials:\n  offer_os_store: true":  true,
		"credentials:\n  offer_os_store: false": false,
	} {
		c, err := Parse(path, []byte("schema: tg-config/v0\npacks_dir: packs\n"+text+"\n"))
		if err != nil {
			t.Fatalf("%q: %v", text, err)
		}
		if got := c.Credentials.OSStoreOffered(); got != want {
			t.Errorf("%q: offered %t, want %t", text, got, want)
		}
	}
	for _, bad := range []string{"credentials:\n  offer_os_store: no-thanks", "credentials:\n  offer_os_store: [false]"} {
		if _, err := Parse(path, []byte("schema: tg-config/v0\npacks_dir: packs\n"+bad+"\n")); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

// TestWritesSection (D146): writes.enabled is a list of pack ids, each once,
// empty when absent; anything else, and an unknown field, is refused. That
// each names a loaded pack with a write is the core's check at start.
func TestWritesSection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	for text, want := range map[string]string{
		"":                                 "",
		"writes: {}":                       "",
		"writes:\n  enabled: []":           "",
		"writes:\n  enabled: [glab]":       "glab",
		"writes:\n  enabled: [glab, wr-2]": "glab,wr-2",
	} {
		c, err := Parse(path, []byte("schema: tg-config/v0\npacks_dir: packs\n"+text+"\n"))
		if err != nil {
			t.Fatalf("%q: %v", text, err)
		}
		if got := strings.Join(c.Writes.Enabled, ","); got != want {
			t.Errorf("%q: enabled %q, want %q", text, got, want)
		}
	}
	for bad, want := range map[string]string{
		"writes:\n  enabled: [glab, glab]":        `writes.enabled[1]: "glab" is listed twice`,
		"writes:\n  enabled: [Glab]":              `writes.enabled[0]: "Glab" is not a pack id`,
		"writes:\n  enabled: [\"glab \"]":         `"glab " is not a pack id`,
		"writes:\n  enabled: [\"\"]":              `writes.enabled[0]: "" is not a pack id`,
		"writes:\n  enabled: glab":                "writes",
		"writes:\n  enabled: [glab]\n  all: true": "all",
		"writes: [glab]":                          "writes",
	} {
		_, err := Parse(path, []byte("schema: tg-config/v0\npacks_dir: packs\n"+bad+"\n"))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", bad, err, want)
		}
	}
}

// TestEnvFileDirsForwardSlashes: credentials.env_file_dirs takes a folder
// written with forward slashes, as packs_dir and brand_dir are, and keeps
// it in this platform's form; a network folder is refused.
func TestEnvFileDirsForwardSlashes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(t.TempDir(), "config.yaml")
	c, err := Parse(path, []byte("schema: tg-config/v0\npacks_dir: packs\ncredentials:\n  env_file_dirs:\n    - \""+filepath.ToSlash(dir)+"\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Credentials.EnvFilePaths) != 1 || c.Credentials.EnvFilePaths[0] != dir {
		t.Errorf("env_file_dirs %q, want %q", c.Credentials.EnvFilePaths, dir)
	}
	for _, bad := range []string{"//host/share/envs", filepath.ToSlash(dir) + "/../x", "relative/envs"} {
		if _, err := Parse(path, []byte("schema: tg-config/v0\npacks_dir: packs\ncredentials:\n  env_file_dirs:\n    - \""+bad+"\"\n")); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	// The other paths config.yaml takes are made absolute with filepath.Abs,
	// which accepts either separator.
	c, err = Parse(path, []byte("schema: tg-config/v0\npacks_dir: \""+filepath.ToSlash(dir)+"/packs\"\nui:\n  brand_dir: \""+filepath.ToSlash(dir)+"/brand\"\nmcp_servers:\n  notes:\n    dir: \""+filepath.ToSlash(dir)+"/notes\"\n    version: 1.0.0\n"))
	if err != nil || c.PacksPath != filepath.Join(dir, "packs") || c.UI.BrandPath != filepath.Join(dir, "brand") || c.MCPServers["notes"].Path != filepath.Join(dir, "notes") {
		t.Errorf("forward-slash paths: %v %+v", err, c)
	}
}

// TestRuntimesJava: runtimes.java (D61) is cleaned as D60's paths are: an
// absolute local path, forward slashes allowed, kept in this platform's
// form; a relative, network or unclean path is refused.
func TestRuntimesJava(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(t.TempDir(), "config.yaml")
	java := filepath.Join(dir, "jdk", "bin", "java.exe")
	c, err := Parse(path, []byte("schema: tg-config/v0\npacks_dir: packs\nruntimes:\n  java: \""+filepath.ToSlash(java)+"\"\n"))
	if err != nil || c.Runtimes.JavaPath != java {
		t.Fatalf("runtimes.java %q, want %q: %v", c.Runtimes.JavaPath, java, err)
	}
	for _, bad := range []string{"java.exe", "bin/java", "//host/share/java.exe", filepath.ToSlash(dir) + "/../java.exe", filepath.ToSlash(dir) + "//java.exe"} {
		if _, err := Parse(path, []byte("schema: tg-config/v0\npacks_dir: packs\nruntimes:\n  java: \""+bad+"\"\n")); err == nil || !strings.Contains(err.Error(), "runtimes.java") {
			t.Errorf("accepted %s: %v", bad, err)
		}
	}
	c, err = Parse(path, []byte("schema: tg-config/v0\npacks_dir: packs\n"))
	if err != nil || c.Runtimes.JavaPath != "" {
		t.Errorf("no runtimes: %q %v", c.Runtimes.JavaPath, err)
	}
}

func TestToolsSection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	c, err := Parse(path, []byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if c.Tools.LockPath != "" || c.Tools.Timeout != DefaultDownloadTimeout || c.Tools.MaxDownloadBytes != DefaultMaxDownloadMiB<<20 ||
		c.Tools.MaxUnpackedBytes != DefaultMaxUnpackedMiB<<20 {
		t.Errorf("defaults %+v", c.Tools)
	}
	c, err = Parse(path, []byte(sample+"tools:\n  lock_file: tools.lock.yaml\n  download_timeout: 90s\n  max_download_mib: 64\n  max_unpacked_mib: 128\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Tools.LockPath != filepath.Join(filepath.Dir(path), "tools.lock.yaml") || c.Tools.Timeout != 90*time.Second ||
		c.Tools.MaxDownloadBytes != 64<<20 || c.Tools.MaxUnpackedBytes != 128<<20 {
		t.Errorf("resolved %+v", c.Tools)
	}
	for _, bad := range []string{"  download_timeout: soon\n", "  download_timeout: 48h\n", "  max_download_mib: -1\n",
		"  max_unpacked_mib: 99999999\n", "  url: https://downloads.example.test/\n"} {
		if _, err := Parse(path, []byte(sample+"tools:\n"+bad)); err == nil || !strings.Contains(err.Error(), "tools") {
			t.Errorf("%q accepted: %v", bad, err)
		}
	}
}

// TestDockerMode: mode docker and its block: defaults, the shipped
// example, and what is refused. Mode 1 is the default and refuses the block.
func TestDockerMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	c, err := Parse(path, []byte(sample))
	if err != nil || c.Mode != ModeLocal || c.IsDocker() || c.Docker != nil {
		t.Fatalf("the default mode: %v %+v", err, c)
	}
	c, err = Parse(path, []byte(sample+"mode: docker\ndocker:\n  owner: Alex Tester\n"))
	if err != nil {
		t.Fatal(err)
	}
	d := c.Docker
	if !c.IsDocker() || d.Listen != DefaultDockerListen || d.ListenPort != 8443 || d.PublicPort != 8443 ||
		strings.Join(d.Names, ",") != "localhost,127.0.0.1" || d.ClientPath != "" {
		t.Errorf("defaults %+v", d)
	}
	c, err = Parse(path, []byte(sample+"mode: docker\ndocker:\n  owner: Alex Tester\n  listen: 127.0.0.1:0\n  public_port: 9443\n  names: [tg.example.test, \"::1\"]\n  client_dir: client\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Docker.ListenPort != 0 || c.Docker.PublicPort != 9443 || c.Docker.ClientPath != filepath.Join(filepath.Dir(path), "client") {
		t.Errorf("given %+v", c.Docker)
	}
	// The example is for a Linux container; on Windows its folder is
	// given a drive so the rest of it is checked too.
	exPath := filepath.Join("..", "..", "examples", "config.docker.yaml")
	exText, err := os.ReadFile(exPath)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		exText = []byte(strings.ReplaceAll(string(exText), "- /run/tg-env", "- C:/run/tg-env"))
		exText = []byte(strings.ReplaceAll(string(exText), "java: /opt/", "java: C:/opt/"))
	}
	ex, err := Parse(exPath, exText)
	if err != nil || !ex.IsDocker() || ex.Docker.Owner == "" || len(ex.Credentials.EnvFileDirs) != 1 {
		t.Errorf("examples/config.docker.yaml: %v", err)
	}
	// The example names what the image carries (docker/Dockerfile).
	if err == nil && (ex.Runtimes.JavaPath == "" || ex.Tools.LockFile != "/opt/tg/tools.lock.yaml") {
		t.Errorf("examples/config.docker.yaml does not name the image's java and lock file: %+v %+v %v",
			ex.Runtimes, ex.Tools, ex.MCPServers)
	}
	for _, bad := range []struct{ text, want string }{
		{"mode: remote\n", "mode"},
		{"docker:\n  owner: Alex\n", "only read with mode: docker"},
		{"mode: docker\n", "docker.owner"},
		{"mode: docker\ndocker:\n  owner: \"<script>\"\n", "docker.owner"},
		{"mode: docker\ndocker:\n  owner: Alex\n  listen: 8443\n", "docker.listen"},
		{"mode: docker\ndocker:\n  owner: Alex\n  listen: localhost:8443\n", "docker.listen"},
		{"mode: docker\ndocker:\n  owner: Alex\n  public_port: 70000\n", "docker.public_port"},
		{"mode: docker\ndocker:\n  owner: Alex\n  names: [\"*.example.test\"]\n", "docker.names[0]"},
		{"mode: docker\ndocker:\n  owner: Alex\n  names: [Localhost]\n", "docker.names[0]"},
		{"mode: docker\ndocker:\n  owner: Alex\n  names: [localhost, localhost]\n", "listed twice"},
		{"mode: docker\ndocker:\n  owner: Alex\n  port: 1\n", "port"},
		// The client folder is the one bind mount: never the state folder,
		// one that holds it, or one of the state folder's own folders.
		{"mode: docker\ndocker:\n  owner: Alex\n  client_dir: .\n", "is the state folder itself"},
		{"mode: docker\ndocker:\n  owner: Alex\n  client_dir: ..\n", "holds the state folder"},
		{"mode: docker\ndocker:\n  owner: Alex\n  client_dir: tls\n", "tls/, which holds the core's private key"},
		{"mode: docker\ndocker:\n  owner: Alex\n  client_dir: tls/client\n", "tls/"},
		{"mode: docker\ndocker:\n  owner: Alex\n  client_dir: secrets\n", "secrets/, which holds the volume store"},
		{"mode: docker\ndocker:\n  owner: Alex\n  client_dir: connections/x\n", "connections/"},
		{"mode: docker\ndocker:\n  owner: Alex\n  client_dir: client/../tls\n", "tls/"},
	} {
		if _, err := Parse(path, []byte(sample+bad.text)); err == nil || !strings.Contains(err.Error(), bad.want) {
			t.Errorf("%q: %v", bad.text, err)
		}
	}
}

// TestCheckClientDir: the core's own check, against the state folder it
// runs in (absolute paths; a sibling of the state folder and its default
// client/ are fine).
func TestCheckClientDir(t *testing.T) {
	root := t.TempDir()
	st := filepath.Join(root, "state")
	for _, ok := range []string{filepath.Join(st, "client"), filepath.Join(root, "client"), filepath.Join(st, "tlsx")} {
		if err := CheckClientDir(st, ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{st, root, filepath.Join(st, "tls"), filepath.Join(st, "secrets", "x"), filepath.Join(st, "work"), filepath.Join(st, "tools")} {
		if err := CheckClientDir(st, bad); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
	if runtime.GOOS == "windows" {
		if err := CheckClientDir(st, filepath.Join(st, "TLS")); err == nil {
			t.Error("TLS in another case was accepted on Windows")
		}
	}
}
