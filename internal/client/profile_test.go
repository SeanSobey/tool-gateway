package client

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestProfileFromSystem (D153): the profile the file rules judge the
// working folder against comes from the system (the token's profile on
// Windows, the passwd entry elsewhere), never from USERPROFILE or HOME,
// which the caller sets. Not parallel: it sets both variables.
func TestProfileFromSystem(t *testing.T) {
	fake := t.TempDir()
	t.Setenv("USERPROFILE", fake)
	t.Setenv("HOME", fake)
	p, err := osProfile()
	if err != nil {
		t.Skipf("the system gives no profile here (%v); the working folder is then no root, which TestWorkRootProfileDots covers", err)
	}
	if p == "" || strings.EqualFold(filepath.Clean(p), filepath.Clean(fake)) {
		t.Errorf("the profile %q came from the variables", p)
	}
	if got := (&Client{}).fileEnv().profile; got != p {
		t.Errorf("the client's file rules use the profile %q, want %q", got, p)
	}
}
