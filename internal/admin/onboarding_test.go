package admin

import (
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/config"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// hostileHosts are host values that try to move a credential link to
// another host or out of https: a user name, a path, a backslash, a query,
// a fragment, a scheme, a scheme-relative form, a port before a user name,
// a trailing dot, a percent escape, white space, NUL, a newline and a
// right-to-left override. Onboarding refuses each (invalid_upstream) before
// it fills a link.
var hostileHosts = []string{
	"alex@gitlab.example.test",
	"gitlab.example.test/evil.example.test",
	"gitlab.example.test\\evil.example.test",
	"gitlab.example.test?evil.example.test",
	"gitlab.example.test#evil.example.test",
	"https://gitlab.example.test",
	"http://evil.example.test",
	"//evil.example.test",
	"evil.example.test:443@gitlab.example.test",
	"gitlab.example.test:443/evil",
	"gitlab.example.test:",
	"gitlab.example.test.",
	"gitlab.example.test%2f@evil.example.test",
	" gitlab.example.test",
	"gitlab.example.test evil.example.test",
	"gitlab.example.test\x00",
	"gitlab.example.test\n",
	"gitlab.example.test\u202E",
	"\u202Egitlab.example.test",
	"[::1]",
	"-gitlab.example.test",
}

// TestSafeOnboardingRead (D96): a default read passes only when every
// grammar of the pack holds it as a read that never prints a credential or
// reads the working folder; a missing command, an unsafe one, a grammar that
// is not loaded and a pack with no grammar are each refused (fail closed).
func TestSafeOnboardingRead(t *testing.T) {
	read := &pack.Command{Path: "items list", Operation: "read"}
	g := &pack.Grammar{Commands: []*pack.Command{read,
		{Path: "items push", Operation: "write"},
		{Path: "items secret", Operation: "read", ExposesCredentials: true},
		{Path: "items here", Operation: "read", NeedsLocalFiles: true}}}
	pk := &pack.Pack{ID: "fake", Grammars: []pack.GrammarRef{{File: "grammar/1.x.yaml", Grammar: g}}}
	for _, c := range []struct {
		pk   *pack.Pack
		path string
		code string // "" when it passes
	}{
		{pk, "items list", ""},
		{pk, "items gone", "command_not_found"},
		{pk, "items push", "operation_not_available"},
		{pk, "items secret", "operation_not_available"},
		{pk, "items here", "operation_not_available"},
		{&pack.Pack{ID: "fake", Grammars: []pack.GrammarRef{{File: "grammar/1.x.yaml", Grammar: g}, {File: "grammar/2.x.yaml"}}}, "items list", "command_not_found"},
		{&pack.Pack{ID: "fake", Grammars: []pack.GrammarRef{{File: "grammar/1.x.yaml", Grammar: g}, {File: "grammar/2.x.yaml", Grammar: &pack.Grammar{}}}}, "items list", "command_not_found"},
		{&pack.Pack{ID: "fake"}, "items list", "command_not_found"},
	} {
		err := safeOnboardingRead(c.pk, c.path)
		code := ""
		if err != nil {
			e, ok := err.(*apiError)
			if !ok || e.status != 409 {
				t.Errorf("%s (%d grammars): %v is not a 409", c.path, len(c.pk.Grammars), err)
				continue
			}
			code = e.code
		}
		if code != c.code {
			t.Errorf("%s (%d grammars): %q, want %q", c.path, len(c.pk.Grammars), code, c.code)
		}
	}
}

// TestOnboardingLinksStayOnTheHost (threat C15): for
// every shipped pack's credential help link, in both modes, a host value
// that could move the link elsewhere is refused by the check onboarding
// applies to it (config.HostRe, invalid_upstream), and every host value it
// accepts (upper case, a port, an address) fills <host> as the link's host
// and nothing else: the link stays https, carries no user name, and its
// host is the connection's. A link without <host> (twg's, on Atlassian's
// account site) is the pack's own, whatever the host.
func TestOnboardingLinksStayOnTheHost(t *testing.T) {
	for _, h := range hostileHosts {
		if config.HostRe.MatchString(h) {
			t.Errorf("the host check accepts %q", h)
		}
	}
	accepted := []string{"gitlab.example.test", "GITLAB.Example.test", "gitlab.example.test:8443", "gitlab.example.test:99999", "192.0.2.10", "a"}
	for _, h := range accepted {
		if !config.HostRe.MatchString(h) {
			t.Fatalf("the host check refuses %q", h)
		}
	}
	packs, err := pack.LoadDir(filepath.Join("..", "..", "packs"))
	if err != nil {
		t.Fatal(err)
	}
	links := 0
	for _, p := range packs {
		if p.Onboarding == nil {
			continue
		}
		for mode, raw := range map[string]*pack.CredentialHelp{pack.ModeLocal: p.Onboarding.CredentialHelp.Local, pack.ModeDocker: p.Onboarding.CredentialHelp.Docker} {
			if raw == nil || raw.Link == "" {
				continue
			}
			links++
			o := &onboarding{pk: p, ob: p.Onboarding, mode: mode}
			placeholder := strings.Contains(raw.Link, pack.PlaceholderHost)
			if out := helpFor(o, ""); placeholder != out.LinkNeedsHost || (placeholder && out.Link != nil) || (!placeholder && (out.Link == nil || *out.Link != raw.Link)) {
				t.Errorf("%s %s without a host: %+v", p.ID, mode, out)
			}
			for _, host := range accepted {
				out := helpFor(o, host)
				if out == nil || out.Link == nil {
					t.Errorf("%s %s, host %q: no link", p.ID, mode, host)
					continue
				}
				u, err := url.Parse(*out.Link)
				if err != nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" {
					t.Errorf("%s %s, host %q: link %q is not a plain https link (%v)", p.ID, mode, host, *out.Link, err)
					continue
				}
				switch {
				case placeholder && u.Host != host:
					t.Errorf("%s %s, host %q: the link's host is %q", p.ID, mode, host, u.Host)
				case !placeholder && *out.Link != raw.Link:
					t.Errorf("%s %s, host %q: the fixed link became %q", p.ID, mode, host, *out.Link)
				}
			}
		}
	}
	if links < 5 {
		t.Errorf("%d links checked; the shipped packs have more", links)
	}
}

// TestOnboardingErrCode: a storage conflict is a connection name in use
// only in the connection step; in any other step it is a conflict that
// names the step. Codes the steps' own errors carry pass through, and
// anything else is not a step's error (a 500).
func TestOnboardingErrCode(t *testing.T) {
	conflict := fmt.Errorf("writing: %w", storage.ErrConflict)
	for _, c := range []struct {
		err  error
		step string
		code string
		ok   bool
	}{
		{conflict, stepConnection, "name_taken", true},
		{conflict, stepCredential, "step_conflict", true},
		{conflict, stepRule, "step_conflict", true},
		{errf(409, "choice_differs", "x"), stepCredential, "choice_differs", true},
		{&Refusal{Status: 422, Code: "x_code", Message: "x"}, stepReview, "x_code", true},
		{fmt.Errorf("disk full"), stepEnable, "", false},
	} {
		code, msg, ok := errCode(c.err, c.step)
		if code != c.code || ok != c.ok {
			t.Errorf("%v in %s: %q %t", c.err, c.step, code, ok)
		}
		if code == "step_conflict" && msg != "the "+c.step+" step conflicted with a change made at the same time; apply again" {
			t.Errorf("message %q", msg)
		}
	}
}
