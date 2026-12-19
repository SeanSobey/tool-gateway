package grammar_test

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/pack"
)

// TestParseWithSettings (D140): the sqlcmd query with a connection whose
// encrypt setting is not the default carries --encrypt-connection=<value>
// right after the fixed added flags, and with the default (or none) carries
// nothing; a setting the pack does not declare, or a value it does not
// take, is an error that is not a refusal (the gateway's data is wrong, not
// the caller's command); a rebuild after argument constraints and the
// free-form positions keep the flag; the caller can never give it.
func TestParseWithSettings(t *testing.T) {
	p, err := pack.Load(filepath.Join("..", "..", "packs", "sqlcmd"))
	if err != nil {
		t.Fatal(err)
	}
	g, _ := p.Grammar()
	args := []string{"-S", "sql1.example.test", "-d", "AppDb", "-Q", "SELECT 1"}
	base := "--disable-variable-substitution|--application-intent|ReadOnly|"
	rest := "--server|sql1.example.test|--database-name|AppDb|--query|SELECT 1"
	for _, c := range []struct {
		settings map[string]string
		want     string
	}{
		{nil, base + rest},
		{map[string]string{}, base + rest},
		{map[string]string{"encrypt": "default"}, base + rest},
		{map[string]string{"encrypt": "mandatory"}, base + "--encrypt-connection=mandatory|" + rest},
		{map[string]string{"encrypt": "strict"}, base + "--encrypt-connection=strict|" + rest},
		{map[string]string{"encrypt": "optional"}, base + "--encrypt-connection=optional|" + rest},
		{map[string]string{"encrypt": "disable"}, base + "--encrypt-connection=disable|" + rest},
	} {
		req, err := grammar.ParseWith(g, args, nil, c.settings)
		if err != nil {
			t.Fatalf("%v: %v", c.settings, err)
		}
		if got := strings.Join(req.BackendArgs, "|"); got != c.want {
			t.Errorf("%v: %q, want %q", c.settings, got, c.want)
		}
		cmd := g.FindCommand(req.Command)
		again, err := grammar.RebuildWith(cmd, req.Values, req.Arguments, req.Settings)
		if err != nil || strings.Join(again, "|") != c.want {
			t.Errorf("%v: rebuilt %q %v", c.settings, again, err)
		}
		pos, err := grammar.FreeFormPositions(cmd, req)
		if err != nil || len(pos) != 1 || req.BackendArgs[pos[0]] != "SELECT 1" {
			t.Errorf("%v: free-form positions %v %v", c.settings, pos, err)
		}
	}
	// Wrong settings are the gateway's error, never a refusal.
	for _, s := range []map[string]string{
		{"encrypt": "Disable"},
		{"encrypt": "--trust-server-certificate"},
		{"encrypt": ""},
		{"tls": "off"},
	} {
		_, err := grammar.ParseWith(g, args, nil, s)
		var ref *grammar.Refusal
		if err == nil || errors.As(err, &ref) {
			t.Errorf("%v: %v, want an error that is not a refusal", s, err)
		}
	}
	// The caller can never give the flag, whatever the connection's value.
	for _, extra := range [][]string{{"-N"}, {"-N", "disable"}, {"--encrypt-connection", "disable"}, {"--encrypt-connection=strict"}, {"--encrypt-connection="}} {
		for _, s := range []map[string]string{nil, {"encrypt": "disable"}} {
			_, err := grammar.ParseWith(g, append(append([]string(nil), args...), extra...), nil, s)
			var ref *grammar.Refusal
			if !errors.As(err, &ref) || ref.Reason != grammar.ForbiddenFlag || !strings.Contains(ref.Message, "connection's encrypt setting") {
				t.Errorf("%q with %v: %v", extra, s, err)
			}
		}
	}
	// A pack with no settings takes none.
	glab, err := pack.Load(filepath.Join("..", "..", "packs", "glab"))
	if err != nil {
		t.Fatal(err)
	}
	gg, _ := glab.Grammar()
	if _, err := grammar.ParseWith(gg, []string{"mr", "list", "--repo", "group/project"}, nil, map[string]string{"encrypt": "disable"}); err == nil {
		t.Error("glab took a setting")
	}
}
