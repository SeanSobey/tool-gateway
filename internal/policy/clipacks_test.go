package policy

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/pack"
)

// TestChannelKeys: a secondary key may hold ":", so
// a Teams channel id can be a whitelist or scope entry. It is still one key,
// compared whole and exactly; primary targets keep their segment rule.
func TestChannelKeys(t *testing.T) {
	ch := "19:a1b2c3d4e5f6@thread.tacv2"
	if err := CheckSecondaryPattern(ch); err != nil {
		t.Fatalf("a channel id refused: %v", err)
	}
	for _, c := range []struct {
		p, v string
		want bool
	}{
		{ch, ch, true}, {"*", ch, true}, {ch, "19:a1b2c3d4e5f6@thread.skype", false}, {ch, "", false},
		{"19:a1b2c3d4e5f6", ch, false}, {ch, ch + "/x", false},
	} {
		if MatchSecondary(c.p, c.v) != c.want {
			t.Errorf("MatchSecondary(%q, %q)", c.p, c.v)
		}
	}
	for _, bad := range []string{"19:a b@thread.tacv2", "-19:x", "a/b:c", "19:x/*"} {
		if CheckSecondaryPattern(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	// Primary targets do not take ":".
	if ValidTarget("a:b") || CheckTargetPattern("repository", "a:b") == nil {
		t.Error("a primary target took a colon")
	}
}

// TestConstraintsOnRequiredFlags: a rule may not forbid a flag the grammar
// requires, nor fix a required bool to false: either would refuse every
// call. Other constraints on them stay allowed.
func TestConstraintsOnRequiredFlags(t *testing.T) {
	pk, err := pack.Load(filepath.Join("..", "..", "packs", "m365"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		pattern, raw, want string
	}{
		{"teams team list", `{"flags": {"--joined": {"forbidden": true}}}`, "is required"},
		{"teams team list", `{"flags": {"--joined": {"fixed": false}}}`, "required bool"},
		{"teams message list", `{"flags": {"--since": {"forbidden": true}}}`, "is required"},
	} {
		if _, err := ValidateConstraints(json.RawMessage(c.raw), pk, c.pattern); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s %s: %v", c.pattern, c.raw, err)
		}
	}
	if _, err := ValidateConstraints(json.RawMessage(`{"flags": {"--joined": {"fixed": true}}}`), pk, "teams team list"); err != nil {
		t.Errorf("fixing --joined to true: %v", err)
	}
	if _, err := ValidateConstraints(json.RawMessage(`{"flags": {"--since": {"values": ["2025-01-01"]}}}`), pk, "teams message list"); err != nil {
		t.Errorf("an allow-list on --since: %v", err)
	}
}
