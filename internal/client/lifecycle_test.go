package client

import (
	"strings"
	"testing"
)

// TestCoreEnvHasNoToken: a core the client starts never inherits a scope
// token (D58: tg mcp, or any tg run under TG_SCOPE, may be what starts the
// core), keeps everything else it needs, and is pinned to the state folder.
func TestCoreEnvHasNoToken(t *testing.T) {
	in := []string{"PATH=/usr/bin", "TG_SCOPE=tg_scope_" + strings.Repeat("a", 64), "tg_scope=lower", "TG_API_TOKEN=x",
		"TG_TENANT=team-a", "TG_HOME=/elsewhere", "HOME=/home/someone"}
	got := coreEnv(in, "/state")
	joined := "\n" + strings.Join(got, "\n") + "\n"
	for _, gone := range []string{"TG_SCOPE=", "tg_scope=", "TG_API_TOKEN=", "TG_HOME=/elsewhere", "tg_scope_"} {
		if strings.Contains(joined, gone) {
			t.Errorf("the core's environment holds %q: %v", gone, got)
		}
	}
	for _, kept := range []string{"\nPATH=/usr/bin\n", "\nTG_TENANT=team-a\n", "\nHOME=/home/someone\n", "\nTG_HOME=/state\n"} {
		if !strings.Contains(joined, kept) {
			t.Errorf("the core's environment lacks %q: %v", strings.TrimSpace(kept), got)
		}
	}
}
