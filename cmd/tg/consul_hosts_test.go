package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestExampleHostsFileConsul (D133): the example hosts file loads strictly,
// lists consul twice in dev on two hosts with a name each, and passes the
// repeat check when the core says consul routes by host, as the shipped
// pack does (connection.host.target); a core that did not would refuse it.
func TestExampleHostsFileConsul(t *testing.T) {
	h, err := loadHostsFile(filepath.Join("..", "..", "examples", "tg-hosts.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	dev := 0
	for _, e := range h.Connections {
		if e.Pack == "consul" && e.Env == "dev" {
			dev++
			if e.Name == "" || !strings.HasSuffix(e.Host, ".example.test") {
				t.Errorf("consul entry %+v: wants its own name and an invented host", e)
			}
		}
	}
	if dev != 2 {
		t.Errorf("%d consul entries in dev, want 2", dev)
	}
	routed := map[string]bool{"glab": false, "sf": false, "twg": true, "gcx": false, "planner": false, "notes": false, "consul": true}
	if err := h.checkRepeats(routed); err != nil {
		t.Errorf("with consul routed by host: %v", err)
	}
	routed["consul"] = false
	if err := h.checkRepeats(routed); err == nil || !strings.Contains(err.Error(), "pack consul takes one connection per environment") {
		t.Errorf("with consul not routed by host: %v", err)
	}
}
