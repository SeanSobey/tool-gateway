package pack_test

import (
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/packfixture"
)

// TestConnectionHostTarget: connection.host.target (twg's
// site) names a primary target kind of the pack; the loader refuses an
// unknown kind and a secondary one, and the twg pack sets TWG_SITE from the
// connection's host, which is its site.
func TestConnectionHostTarget(t *testing.T) {
	host := func(body string) string { return "connection:\n  host:\n" + body }
	for _, tc := range []struct {
		name, new string
		want      []string // nil: loads
	}{
		{"a primary kind", host("    env: NEST_SITE\n    target: site\n"), nil},
		{"a primary kind without a host variable", host("    target: site\n"), nil},
		{"an unknown kind", host("    env: NEST_SITE\n    target: board\n"), []string{"connection.host.target", `"board" is not a target kind`}},
		{"a secondary kind", host("    env: NEST_SITE\n    target: project\n"), []string{"connection.host.target", `"project" is a secondary kind`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			content, ok := packfixture.Replace(packfixture.NestedPackYAML, "limits:\n", tc.new+"limits:\n")
			if !ok {
				t.Fatal("nested pack.yaml has no limits")
			}
			dir, err := packfixture.WriteNested(t.TempDir(), map[string]string{"pack.yaml": content})
			if err != nil {
				t.Fatal(err)
			}
			p, err := pack.Load(dir)
			if tc.want == nil {
				if err != nil || p.Connection.Host.Target != "site" {
					t.Fatalf("load: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("expected an error, got none")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error does not mention %q:\n%v", w, err)
				}
			}
		})
	}

	packs, err := pack.LoadDir("../../packs")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range packs {
		if p.ID != "twg" {
			continue
		}
		h := p.Connection.Host
		if h.Env != "TWG_SITE" || h.Target != "site" || h.Scheme != "" {
			t.Errorf("twg's connection host: %+v", h)
		}
		for _, k := range []string{"TWG_SITE", "TWG_TOKEN_MODE"} {
			if _, ok := p.Environment.Set[k]; ok {
				t.Errorf("twg sets %s", k)
			}
		}
		never := map[string]bool{}
		for _, k := range p.Environment.Never {
			never[k] = true
		}
		for _, k := range []string{"TWG_SITE", "TWG_DOMAIN", "TWG_TOKEN_MODE"} {
			if !never[k] {
				t.Errorf("twg's never list lacks %s", k)
			}
		}
		if p.Environment.Set["DO_NOT_TRACK"] != "1" {
			t.Error("twg does not set DO_NOT_TRACK=1")
		}
		return
	}
	t.Fatal("no twg pack")
}

// TestConnectionHostNeverFromEnvironment (threat A4): for
// every shipped pack whose connection's host goes into a variable
// (connection.host.env: twg's TWG_SITE, glab's GITLAB_HOST, gcx's
// GRAFANA_SERVER and the rest), that variable comes from the connection
// only: a copy of the pack that passes it through from the core's
// environment, or sets it to a fixed host, does not load. twg's fallback
// for the site, TWG_DOMAIN, is refused the same way.
func TestConnectionHostNeverFromEnvironment(t *testing.T) {
	packs, err := pack.LoadDir("../../packs")
	if err != nil {
		t.Fatal(err)
	}
	const anchor = "\nenvironment:\n  set:\n"
	checked := 0
	for _, p := range packs {
		names := []string{p.Connection.Host.Env}
		if p.ID == "twg" {
			names = append(names, "TWG_DOMAIN")
		}
		if names[0] == "" {
			continue
		}
		for _, name := range names {
			for _, tc := range []struct{ how, new string }{
				{"passed through", "\nenvironment:\n  pass: [" + name + "]\n  set:\n"},
				{"set", "\nenvironment:\n  set:\n    " + name + ": other.example.test\n"},
			} {
				t.Run(p.ID+" "+name+" "+tc.how, func(t *testing.T) {
					dir := copyPack(t, p.ID, []edit{{"", anchor, tc.new}})
					_, err := pack.Load(dir)
					if err == nil {
						t.Fatalf("a pack whose %s is %s loaded", name, tc.how)
					}
					if !strings.Contains(err.Error(), name) {
						t.Errorf("the error does not name %s:\n%v", name, err)
					}
				})
				checked++
			}
		}
	}
	if checked < 2*5 {
		t.Errorf("%d cases; every shipped pack with connection.host.env should be checked", checked)
	}
}
