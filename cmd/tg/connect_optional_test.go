package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
)

// TestConnectOptionalSecret (D126): tg connect on a pack whose one
// credential variable is optional (the fake pack's FAKE_TOKEN, with
// OptionalToken), on a docker-mode core. The plan marks it optional. In dev
// the person presses Enter: no provider and no secret is asked, the
// credential step is not_needed, and the connection verifies with no
// secret. In sit they answer y: the secret is asked hidden before apply and
// set after it. In uat and prod they answer y and then Enter, or only white
// space (D134), at the hidden prompt: the value is read before apply, so the
// variable is left out and the connection is set up without it, never with
// an empty secret or a reference that holds none.
func TestConnectOptionalSecret(t *testing.T) {
	e := newConnectEnvWith(t, true)

	var pOut, pErr bytes.Buffer
	noTerm := connectDeps{terminal: func() bool { return false }, prompt: &scriptPrompter{t: t}, now: time.Now}
	if code := connectMain([]string{"fake", "--env", "dev", "--plan"}, &pOut, &pErr, noTerm); code != 0 ||
		!strings.Contains(pOut.String(), "secret FAKE_TOKEN (optional): The fake token") || !strings.Contains(flat(pOut.String()), "credential not_needed") {
		t.Errorf("plan: %d\n%s\n%s", code, pOut.String(), pErr.String())
	}

	code, out, errOut, p := e.connect([]qa{
		{want: "upstream host", answer: fakebackend.Host},
		{want: "The fake token (FAKE_TOKEN, optional): y to give it, Enter to skip [y/N]", answer: ""},
		{want: "whitelist which repository?", answer: "2"},
		{want: "whitelist which group?", answer: ""},
	}, "fake", "--env", "dev")
	texts := []string{out, errOut, strings.Join(p.asked, "\n")}
	if code != 0 {
		t.Fatalf("dev without the token: %d\n%s\n%s\n%s", code, out, errOut, e.logs.String())
	}
	for _, want := range []string{"credential not_needed no credential: FAKE_TOKEN is optional and not given", "connection created", "healthy on g/repo-2, exit 0", "fake dev connected"} {
		if !strings.Contains(flat(out), want) {
			t.Errorf("dev output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "== secrets") || strings.Contains(errOut, "where the core keeps the secret") || !strings.Contains(errOut, "no secret: the connection goes without FAKE_TOKEN") {
		t.Errorf("dev asked for a secret:\n%s\n%s", out, errOut)
	}

	code, out, errOut, p = e.connect([]qa{
		{want: "upstream host", answer: fakebackend.Host},
		{want: "(FAKE_TOKEN, optional)", answer: "y"},
		{want: "Enter for " + day(30), answer: ""},
		{secret: true, want: "The fake token (FAKE_TOKEN, not shown; Enter to go without it)", answer: connectToken},
		{want: "whitelist which repository?", answer: "2"},
		{want: "whitelist which group?", answer: ""},
	}, "fake", "--env", "sit")
	texts = append(texts, out, errOut, strings.Join(p.asked, "\n"))
	if code != 0 {
		t.Fatalf("sit with the token: %d\n%s\n%s\n%s", code, out, errOut, e.logs.String())
	}
	for _, want := range []string{"credential created", "== secrets", "FAKE_TOKEN: set", "healthy on g/repo-2, exit 0", "fake sit connected expires " + day(30)} {
		if !strings.Contains(flat(out), want) {
			t.Errorf("sit output lacks %q:\n%s", want, out)
		}
	}

	// y, then Enter (or only spaces, D134) at the hidden prompt: the values
	// are read before apply, so the variable is left out and the connection
	// is set up without it, as with Enter at the first question; nothing is
	// left half made.
	for _, tc := range []struct{ env, answer string }{{"uat", ""}, {"prod", " \t "}} {
		code, out, errOut, p = e.connect([]qa{
			{want: "upstream host", answer: fakebackend.Host},
			{want: "(FAKE_TOKEN, optional)", answer: "y"},
			{want: "Enter for " + day(30), answer: ""},
			{secret: true, want: "The fake token (FAKE_TOKEN, not shown; Enter to go without it)", answer: tc.answer},
			{want: "whitelist which repository?", answer: "2"},
			{want: "whitelist which group?", answer: ""},
		}, "fake", "--env", tc.env)
		texts = append(texts, out, errOut, strings.Join(p.asked, "\n"))
		if code != 0 || !strings.Contains(errOut, "no secret typed for FAKE_TOKEN: the connection goes without it") ||
			!strings.Contains(flat(out), "credential not_needed no credential: FAKE_TOKEN is optional and not given") ||
			strings.Contains(out, "FAKE_TOKEN: set") || !strings.Contains(flat(out), "fake "+tc.env+" connected") {
			t.Errorf("%s, y then %q at the hidden prompt: %d\n%s\n%s\n%s", tc.env, tc.answer, code, out, errOut, e.logs.String())
		}
	}
	var sOut, sErr bytes.Buffer
	if code := connectMain([]string{"--status", "fake", "--env", "uat"}, &sOut, &sErr, noTerm); code != 0 || !strings.Contains(flat(sOut.String()), "fake uat connected") {
		t.Errorf("uat status: %d\n%s\n%s", code, sOut.String(), sErr.String())
	}
	e.noSecrets([]string{connectToken}, texts...)
}
