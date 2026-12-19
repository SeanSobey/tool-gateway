package grammar

import (
	"strings"
	"testing"
)

// TestConsulFormats: the consul pack's two formats (D133). A datacenter is
// Consul's own name rule (lower-case letters, digits, _ and -) without a
// leading dash; a node or service name, which consul puts into a URL path,
// holds no slash, percent sign, question mark or anything else that could
// reach another endpoint, and never starts with a dot or a dash.
func TestConsulFormats(t *testing.T) {
	cases := map[string]struct{ good, bad []string }{
		"consul-datacenter": {
			good: []string{"dc1", "acme-like_dc-2", "_x", "1", "a" + strings.Repeat("b", 63)},
			bad: []string{"", "DC1", "Dc1", "dc.1", "-dc1", "dc 1", "dc1/x", "dc1&dc=dc2", "dc1?x", "dc1%2F", "@dc1", "dc1:8500",
				"http://dc1", "a" + strings.Repeat("b", 64), "dc1" + string(rune(0x202E)), "dc" + string(rune(0x2013)) + "1"},
		},
		"consul-name": {
			good: []string{"web", "node-web-01.lab", "_agent", "Web_API", "0f6e1c2a-5b3d-4e7f-9a8b-1c2d3e4f5a6b", "a" + strings.Repeat("b", 127)},
			bad: []string{"", ".", "..", ".web", "-web", "web/x", "../../kv/x", "web?dc=dc2", "web%2F..", "web#x", "web x", `web\x`,
				"web:8080", "@web", "a" + strings.Repeat("b", 128), "web" + string(rune(0x200F))},
		},
	}
	for format, c := range cases {
		if !HasFormat(format) {
			t.Fatalf("no checker for %s", format)
		}
		for _, v := range c.good {
			if !CheckFormat(format, v) {
				t.Errorf("%s refused %q", format, v)
			}
		}
		for _, v := range c.bad {
			if CheckFormat(format, v) {
				t.Errorf("%s accepted %q", format, v)
			}
		}
	}
}
