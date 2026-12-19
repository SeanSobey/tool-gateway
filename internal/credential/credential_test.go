package credential

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// writeEnv writes an env file into a folder of its own, returned as the one
// folder allowed (credentials.env_file_dirs).
func writeEnv(t *testing.T, content string) (string, []string) {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "test.env")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p, []string{dir}
}

func TestReadEnvFile(t *testing.T) {
	p, dirs := writeEnv(t, strings.Join([]string{
		"# comment",
		"",
		"PLAIN=plain-value-1",
		"export EXPORTED=exported-2",
		`DOUBLE="with \"quotes\" and # hash"`,
		`SINGLE='single # kept'  # comment`,
		"TRAILING=value-3 # comment",
		"  SPACED  =  spaced-4  ",
		"UNWANTED=never-read",
		"CRLF=crlf-5\r",
	}, "\n"))
	got, err := ReadEnvFile(p, dirs, []string{"PLAIN", "EXPORTED", "DOUBLE", "SINGLE", "TRAILING", "SPACED", "CRLF"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"PLAIN": "plain-value-1", "EXPORTED": "exported-2", "DOUBLE": `with "quotes" and # hash`,
		"SINGLE": "single # kept", "TRAILING": "value-3", "SPACED": "spaced-4", "CRLF": "crlf-5"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	if _, ok := got["UNWANTED"]; ok || len(got) != len(want) {
		t.Errorf("read more than was named: %v", got)
	}
}

// TestBlankSecretRefused (decision D134): a secret of only spaces or
// tabs is refused wherever an empty one is, with the same message: by
// CheckSecret (the secret route, the core's run-time check, the host
// import), by the env file reader, quoted or not, and by the volume store.
func TestBlankSecretRefused(t *testing.T) {
	for _, s := range []string{"", " ", "   ", "\t", " \t ", "\t\t"} {
		if err := CheckSecret(s); err == nil || err.Error() != "the secret is empty" {
			t.Errorf("CheckSecret(%q): %v", s, err)
		}
	}
	if err := CheckSecret(" a "); err != nil {
		t.Errorf("a secret with spaces around it: %v", err)
	}
	for _, content := range []string{`A=" "` + "\n", `A='   '` + "\n", "A=\"\t\"\n", "A=' \t '\n"} {
		p, dirs := writeEnv(t, content)
		if _, err := ReadEnvFile(p, dirs, []string{"A"}); err == nil || !strings.Contains(err.Error(), "the secret is empty") {
			t.Errorf("%q: %v", content, err)
		}
	}
	v := &Volume{Root: t.TempDir()}
	if err := v.Set(Target("ref1", "A"), "  "); err == nil || !strings.Contains(err.Error(), "the secret is empty") {
		t.Errorf("the volume store took a blank secret: %v", err)
	}
	if _, err := v.Get(Target("ref1", "A")); !errors.Is(err, ErrNotFound) {
		t.Errorf("a blank secret was stored: %v", err)
	}
}

func TestReadEnvFileRefusals(t *testing.T) {
	for _, c := range []struct{ content, want string }{
		{"A=1\nA=2\n", "gives A twice"},
		{"B=1\n", "does not give A"},
		{"A=\n", "the secret is empty"},
		{`A="open` + "\n", "no closing double quote"},
		{`A='open` + "\n", "no closing single quote"},
		{`A="x" y` + "\n", "text after the closing quote"},
		{`A="line\nbreak"` + "\n", "control character"},
	} {
		p, dirs := writeEnv(t, c.content)
		_, err := ReadEnvFile(p, dirs, []string{"A"})
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v, want %q", c.content, err, c.want)
		}
		// A refusal never quotes a value.
		if err != nil && strings.Contains(err.Error(), "line\\nbreak") {
			t.Errorf("the error quotes the value: %v", err)
		}
	}
	big, dirs := writeEnv(t, "A="+strings.Repeat("x", MaxEnvFile)+"\n")
	if _, err := ReadEnvFile(big, dirs, []string{"A"}); err == nil {
		t.Error("a file above the size limit was read")
	}
}

// TestEnvFileFolders: an env file must lie inside a folder config.yaml
// lists (decision D60), by its real path; network, device and
// relative paths and .. parts are refused, at creation and on every read.
func TestEnvFileFolders(t *testing.T) {
	allowed := t.TempDir()
	outside := t.TempDir()
	in := filepath.Join(allowed, "ok.env")
	out := filepath.Join(outside, "other.env")
	for _, p := range []string{in, out} {
		if err := os.WriteFile(p, []byte("A=value-1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dirs := []string{allowed}
	if got, err := ReadEnvFile(in, dirs, []string{"A"}); err != nil || got["A"] != "value-1" {
		t.Fatalf("allowed file: %v", err)
	}
	if _, err := CheckEnvFile(in, dirs); err != nil || EnvFileStamp(in, dirs) == "" {
		t.Errorf("an allowed file: %v", err)
	}
	sep := string(filepath.Separator)
	refused := map[string]string{
		out: "not inside a folder",
		allowed + sep + ".." + sep + filepath.Base(outside) + sep + "other.env": `".." part`,
		"relative.env":                        "absolute",
		allowed:                               "not inside a folder", // the folder itself, not a file below it
		filepath.Join(allowed, "missing.env"): "cannot be read",
		`\\server\share\keys.env`:             "network or device",
		`\\?\C:\keys.env`:                     "network or device",
		`\\.\C:\keys.env`:                     "network or device",
		`\??\C:\keys.env`:                     "network or device",
		"//server/share/keys.env":             "network or device",
	}
	for p, want := range refused {
		_, err := ReadEnvFile(p, dirs, []string{"A"})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", p, err, want)
		}
		if _, err := CheckEnvFile(p, dirs); err == nil {
			t.Errorf("%s passed CheckEnvFile", p)
		}
		if EnvFileStamp(p, dirs) != "" {
			t.Errorf("%s was stamped", p)
		}
	}
	if _, err := ReadEnvFile(in, nil, []string{"A"}); err == nil || !strings.Contains(err.Error(), "env_file_dirs") {
		t.Errorf("no folders allowed: %v", err)
	}
	// Links inside the allowed folder that lead out of it are refused: to
	// a file, and to a folder.
	link := filepath.Join(allowed, "link.env")
	if err := os.Symlink(out, link); err != nil {
		t.Logf("symbolic links cannot be made here (%v); the link cases are not exercised", err)
		return
	}
	if _, err := ReadEnvFile(link, dirs, []string{"A"}); err == nil || !strings.Contains(err.Error(), "not inside") {
		t.Errorf("a link out of the folder: %v", err)
	}
	dirLink := filepath.Join(allowed, "sub")
	if err := os.Symlink(outside, dirLink); err == nil {
		if _, err := ReadEnvFile(filepath.Join(dirLink, "other.env"), dirs, []string{"A"}); err == nil {
			t.Error("a file reached through a folder link out of the allowed folder was read")
		}
	}
}

func TestCheckEnvFileDir(t *testing.T) {
	for p, ok := range map[string]bool{t.TempDir(): true, "relative": false, "": false, "//server/share": false, `\\server\share`: false} {
		if _, err := CheckEnvFileDir(p); (err == nil) != ok {
			t.Errorf("%q: %v", p, err)
		}
	}
}

func TestCheckSecretAndMemory(t *testing.T) {
	for s, ok := range map[string]bool{"abc": true, "": false, "a\tb": false, "a\x7fb": false, string([]byte{0xff}): false,
		strings.Repeat("x", MaxSecret): true, strings.Repeat("x", MaxSecret+1): false} {
		if err := CheckSecret(s); (err == nil) != ok {
			t.Errorf("%.20q: %v", s, err)
		}
	}
	m := NewMemory()
	if _, err := m.Get("tg/x/A"); !errors.Is(err, ErrNotFound) {
		t.Errorf("empty store: %v", err)
	}
	_ = m.Set(Target("ref1", "A"), "s1")
	if v, err := m.Get("tg/ref1/A"); err != nil || v != "s1" {
		t.Errorf("get: %q %v", v, err)
	}
	_ = m.Delete("tg/ref1/A")
	_ = m.Delete("tg/ref1/A")
	if len(m.Names()) != 0 {
		t.Errorf("names %v", m.Names())
	}
}

// TestOSStoreIntegration writes, reads and deletes one entry in the real
// Windows Credential Manager. It runs only when TG_TEST_WINCRED=1 is set:
// no ordinary test run touches the real store. The entry's name is
// tg-test/<random>/VALUE, outside the tg/ names the gateway uses, and it is
// deleted at the end.
func TestOSStoreIntegration(t *testing.T) {
	if os.Getenv("TG_TEST_WINCRED") != "1" {
		t.Skip("set TG_TEST_WINCRED=1 to run against the real Windows Credential Manager")
	}
	s := OSStore()
	name := "tg-test/" + filepath.Base(t.TempDir()) + "/VALUE"
	const secret = "integration-test-value-5e6f"
	t.Cleanup(func() { _ = s.Delete(name) })
	if _, err := s.Get(name); !errors.Is(err, ErrNotFound) {
		t.Fatalf("before: %v", err)
	}
	if err := s.Set(name, secret); err != nil {
		t.Fatal(err)
	}
	if v, err := s.Get(name); err != nil || v != secret {
		t.Fatalf("read back: ok %t, %v", v == secret, err)
	}
	if err := s.Set(name, secret+"-2"); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.Get(name); v != secret+"-2" {
		t.Error("the second write did not replace the first")
	}
	if err := s.Delete(name); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(name); !errors.Is(err, ErrNotFound) {
		t.Errorf("after delete: %v", err)
	}
	if err := s.Delete(name); err != nil {
		t.Errorf("deleting a missing entry: %v", err)
	}
}

// TestEnvFileOutsideIsNotOpened: a path outside every allowed folder is
// refused on the path alone, before it is opened, so a link on it (to a
// network share, say) is never followed. A path that does not exist shows
// it: the refusal is the containment one, not "cannot be read".
func TestEnvFileOutsideIsNotOpened(t *testing.T) {
	allowed := t.TempDir()
	dirs := []string{allowed}
	parent := filepath.Dir(allowed)
	for _, p := range []string{
		filepath.Join(parent, "no-such-folder", "link", "x.env"),     // outside, never created
		allowed + "-other" + string(filepath.Separator) + "x.env",    // a prefix, not a folder below
		filepath.Join(filepath.Dir(parent), "elsewhere", "keys.env"), // further out
	} {
		_, err := ReadEnvFile(p, dirs, []string{"A"})
		if err == nil || !strings.Contains(err.Error(), "not inside a folder") || strings.Contains(err.Error(), "cannot be read") {
			t.Errorf("%s: %v", p, err)
		}
	}
	// Inside, by the path as given: opened, and found missing.
	if _, err := ReadEnvFile(filepath.Join(allowed, "missing.env"), dirs, []string{"A"}); err == nil || !strings.Contains(err.Error(), "cannot be read") {
		t.Errorf("a missing file inside: %v", err)
	}
	if runtime.GOOS == "windows" {
		// Windows paths compare without regard to case.
		if err := os.WriteFile(filepath.Join(allowed, "ok.env"), []byte("A=v\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadEnvFile(filepath.Join(strings.ToUpper(allowed), "ok.env"), dirs, []string{"A"}); err != nil {
			t.Errorf("another case of the allowed folder: %v", err)
		}
	}
}

// TestForwardSlashPaths: a folder and a file given with forward slashes,
// as config.yaml writes paths, or with mixed separators, are the same paths
// in this platform's form; what is not clean is refused naming the rule it
// broke; a network path is refused in any form.
func TestForwardSlashPaths(t *testing.T) {
	allowed := t.TempDir()
	file := filepath.Join(allowed, "planner.env")
	if err := os.WriteFile(file, []byte("A=v\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	slashDir := filepath.ToSlash(allowed)
	dir, err := CheckEnvFileDir(slashDir)
	if err != nil || dir != allowed {
		t.Fatalf("a folder with forward slashes: %q %v", dir, err)
	}
	for _, p := range []string{filepath.ToSlash(file), slashDir + string(filepath.Separator) + "planner.env", file} {
		got, err := CheckEnvFile(p, []string{slashDir})
		if err != nil || got != file {
			t.Errorf("%s: %q %v", p, got, err)
		}
		if vals, err := ReadEnvFile(p, []string{slashDir}, []string{"A"}); err != nil || vals["A"] != "v" {
			t.Errorf("reading %s: %v", p, err)
		}
		if EnvFileStamp(p, []string{slashDir}) == "" {
			t.Errorf("%s was not stamped", p)
		}
	}
	for p, want := range map[string]string{
		slashDir + "/../x.env":      `".." part`,
		slashDir + "/./planner.env": `"." part`,
		slashDir + "//planner.env":  "doubled separator",
		slashDir + "/":              "ends with a separator",
		"//host/share/planner.env":  "network or device",
		`\host\share\planner.env`:   "network or device",
		`/\host\share\planner.env`:  "network or device",
		"relative/planner.env":      "absolute",
	} {
		if _, err := CheckEnvFile(p, []string{slashDir}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", p, err, want)
		}
	}
	if _, err := CheckEnvFileDir("//host/share/envs"); err == nil || !strings.Contains(err.Error(), "network or device") {
		t.Errorf("a network folder: %v", err)
	}
}
