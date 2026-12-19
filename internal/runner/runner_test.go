package runner

import (
	"strings"
	"testing"
)

func TestBuildEnvStartsEmpty(t *testing.T) {
	t.Setenv("TG_RUNNER_CANARY", "x")
	t.Setenv(BaseEnv[0], "base-value")
	env := BuildEnv(BaseEnv, map[string]string{"PAGER": "cat", BaseEnv[0]: "pack-wins"})
	seen := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		if _, dup := seen[envKey(k)]; dup {
			t.Errorf("%s appears twice", k)
		}
		seen[envKey(k)] = v
	}
	if _, ok := seen[envKey("TG_RUNNER_CANARY")]; ok {
		t.Error("a variable outside the lists passed through")
	}
	if _, ok := seen[envKey("PATH")]; ok {
		t.Error("PATH passed through")
	}
	if seen[envKey("PAGER")] != "cat" || seen[envKey(BaseEnv[0])] != "pack-wins" {
		t.Errorf("env %v", env)
	}
}

func TestCommandLineLength(t *testing.T) {
	for _, c := range []struct {
		path string
		args []string
		want int
	}{
		{`C:\x\node.exe`, []string{"a", "b"}, len(`C:\x\node.exe a b`)},
		{`C:\Program Files\node.exe`, []string{"a b", ""}, len(`"C:\Program Files\node.exe" "a b" ""`)},
		{`p`, []string{`say "hi"`}, len(`p "say \"hi\""`)},
		{`p`, []string{`a\ b\`}, len(`p "a\ b\\"`)},
		{`p`, []string{`a\"b c`}, len(`p "a\\\"b c"`)},
		{`p`, []string{"€"}, 3},
	} {
		if got := CommandLineLength(c.path, c.args); got != c.want {
			t.Errorf("%q %q: got %d, want %d", c.path, c.args, got, c.want)
		}
	}
}
