package policy

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/packfixture"
)

// TestConstraintsSingleDash (D125): in a pack whose grammars are
// single-dash, an argument constraint names a flag as the grammar writes
// it, -limit; --limit is refused with that example. A fixed value is put
// into the rebuilt list with the one-dash name.
func TestConstraintsSingleDash(t *testing.T) {
	dir, err := packfixture.WriteDash(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	pk, err := pack.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !singleDashPack(pk) {
		t.Fatal("the dash pack is not single-dash")
	}
	if _, err := ValidateConstraints(json.RawMessage(`{"flags": {"--limit": {"max": 10}}}`), pk, "node list"); err == nil || !strings.Contains(err.Error(), "such as -limit") {
		t.Errorf("--limit in a single-dash pack: %v", err)
	}
	if _, err := ValidateConstraints(json.RawMessage(`{"flags": {"limit": {"max": 10}}}`), pk, "node list"); err == nil {
		t.Error("a name with no dash was taken")
	}
	raw, err := ValidateConstraints(json.RawMessage(`{"flags": {"-limit": {"fixed": 10}, "-stale": {"fixed": true}}}`), pk, "node list")
	if err != nil {
		t.Fatalf("-limit and -stale: %v", err)
	}
	c, err := ParseConstraints(raw)
	if err != nil {
		t.Fatal(err)
	}
	g, _ := pk.Grammar()
	cmd := g.FindCommand("node list")
	req, err := grammar.Parse(g, []string{"node", "list", "-zone", "dc1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := ApplyConstraints(cmd, req, []RuleConstraints{{RuleID: "r1", C: c}}); d != nil {
		t.Fatalf("denied: %s", d.Reason)
	}
	want := []string{"node", "list", "-no-color", "-zone", "dc1", "-stale", "-limit", "10"}
	if !slices.Equal(req.BackendArgs, want) {
		t.Errorf("rebuilt %q, want %q", req.BackendArgs, want)
	}

	// A pack without the header keeps --name.
	demo, err := packfixture.Write(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	dp, err := pack.Load(demo)
	if err != nil {
		t.Fatal(err)
	}
	if singleDashPack(dp) {
		t.Error("the demo pack is single-dash")
	}
	if _, err := ValidateConstraints(json.RawMessage(`{"flags": {"-count": {"max": 5}}}`), dp, "item list"); err == nil || !strings.Contains(err.Error(), "such as --per-page") {
		t.Errorf("-count in a double-dash pack: %v", err)
	}
}
