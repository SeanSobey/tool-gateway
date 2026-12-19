package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
)

// Decision D134: a secret that is only spaces or tabs is refused
// wherever an empty one is, with the same message. The core's side (the
// secret route, the stores, the env file reader) is CheckSecret's, tested
// in internal/credential and internal/core; these are the client's paths.

// TestBlankSecretReadSecret: tg admin credential set, from a pipe or a
// terminal line, refuses only white space as it refuses nothing.
func TestBlankSecretReadSecret(t *testing.T) {
	var prompt bytes.Buffer
	_, empty := readSecret(strings.NewReader("\n"), &prompt, "X")
	if empty == nil {
		t.Fatal("an empty line was taken")
	}
	for _, in := range []string{" \n", "   ", "\t\n", " \t \r\n"} {
		_, err := readSecret(strings.NewReader(in), &prompt, "X")
		if err == nil || err.Error() != empty.Error() {
			t.Errorf("%q: %v, want %v", in, err, empty)
		}
	}
	if got, err := readSecret(strings.NewReader(" a \n"), &prompt, "X"); err != nil || got != " a " {
		t.Errorf("a secret with spaces around it: %q %v", got, err)
	}
}

// TestBlankSecretEnvMapped: a value connect.yaml maps from an env file that
// is only white space, quoted or not, is refused as an empty one is.
func TestBlankSecretEnvMapped(t *testing.T) {
	for _, content := range []string{"A_KEY=\n", "A_KEY=\" \"\n", "A_KEY='  '\n", "A_KEY=\"\t\"\n"} {
		dir := t.TempDir()
		file := filepath.Join(dir, "tg.env")
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := readEnvSecrets(file, []envSource{{Variable: "X", Key: "A_KEY"}})
		if err == nil || !strings.Contains(err.Error(), "the secret is empty") {
			t.Errorf("%q: %v", content, err)
		}
	}
}

// TestConnectBlankSecretRequired: at tg connect's hidden prompt for a
// required secret (the fake pack's FAKE_TOKEN in docker mode), spaces are
// no secret: the run stops with the empty answer's message and sends
// nothing, so the reference stays without one (secret_missing).
func TestConnectBlankSecretRequired(t *testing.T) {
	e := newConnectEnv(t)
	code, out, errOut, _ := e.connect([]qa{
		{want: "upstream host", answer: fakebackend.Host},
		{want: "Enter for " + day(30), answer: ""},
		{secret: true, want: "The fake token (FAKE_TOKEN, not shown)", answer: "   "},
	}, "fake", "--env", "dev")
	if code == 0 || !strings.Contains(errOut, "no secret was typed for FAKE_TOKEN") || strings.Contains(out, "FAKE_TOKEN: set") {
		t.Errorf("spaces for a required secret: %d\n%s\n%s", code, out, errOut)
	}
}
