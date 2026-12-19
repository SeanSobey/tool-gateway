package main

import (
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

var signInLinkRe = regexp.MustCompile(`(?m)^(http://127\.0\.0\.1:([0-9]+))/#/sign-in\?code=(tg_code_[0-9a-f]{64})$`)

// TestE2ESignInWithTgUI signs in to the admin UI as a browser would,
// through real tg processes: tg ui (with browser opening disabled) starts
// the core and prints the one-time address; the code in it is exchanged
// with no token for an admin-ui session; that token reads GET /me; the
// page is served; and the code does not work twice.
func TestE2ESignInWithTgUI(t *testing.T) {
	t.Parallel()
	e := newE2E(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	code, out, errOut := e.tg("ui", "--no-browser")
	if code != 0 {
		t.Fatalf("tg ui: exit %d\n%s%s\ncore log:\n%s", code, out, errOut, e.coreLog())
	}
	m := signInLinkRe.FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("tg ui printed no sign-in address:\n%s", out)
	}
	origin, signInCode := m[1], m[3]

	exchange := func() (*http.Response, []byte) {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"code": signInCode})
		req, _ := http.NewRequest(http.MethodPost, origin+"/api/v1/auth/exchange", strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin) // as a browser sends it on a same-origin POST
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(resp.Body)
		return resp, data
	}
	resp, data := exchange()
	var session struct {
		Token     string `json:"token"`
		ExpiresAt string `json:"expires_at"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(data, &session) != nil || !strings.HasPrefix(session.Token, "tg_sess_") || session.ExpiresAt == "" {
		t.Fatalf("exchange: %d %s", resp.StatusCode, data)
	}
	if resp.Header.Get("Set-Cookie") != "" {
		t.Error("the exchange set a cookie")
	}

	req, _ := http.NewRequest(http.MethodGet, origin+"/api/v1/me", nil)
	req.Header.Set("Authorization", "Bearer "+session.Token)
	meResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	meData, _ := io.ReadAll(meResp.Body)
	meResp.Body.Close()
	var me struct {
		Person  struct{ ID string } `json:"person"`
		Session struct {
			ClientKind string `json:"client_kind"`
		} `json:"session"`
	}
	if meResp.StatusCode != http.StatusOK || json.Unmarshal(meData, &me) != nil || me.Person.ID == "" || me.Session.ClientKind != storage.ClientAdminUI {
		t.Fatalf("GET /me with the exchanged token: %d %s", meResp.StatusCode, meData)
	}

	// The page the address opens.
	page, err := http.Get(origin + "/")
	if err != nil {
		t.Fatal(err)
	}
	page.Body.Close()
	if page.StatusCode != http.StatusOK || !strings.HasPrefix(page.Header.Get("Content-Type"), "text/html") || page.Header.Get("Content-Security-Policy") == "" {
		t.Errorf("GET /: %d %q", page.StatusCode, page.Header.Get("Content-Type"))
	}

	// Once only.
	if resp, data := exchange(); resp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(data), "invalid_code") {
		t.Errorf("the code worked twice: %d %s", resp.StatusCode, data)
	}
	if strings.Contains(e.coreLog(), signInCode) || strings.Contains(e.coreLog(), session.Token) {
		t.Error("the code or the token reached core.log")
	}

	// A shell with a scope cannot sign in; extra arguments are a usage error.
	e.extra = append(e.extra, wire.EnvScope+"=tg_scope_"+strings.Repeat("0", 64))
	if code, _, errOut := e.tg("ui", "--no-browser"); code != wire.ExitDenied || !strings.Contains(errOut, wire.EnvScope) {
		t.Errorf("tg ui with %s: exit %d %s", wire.EnvScope, code, errOut)
	}
	e.extra = e.extra[:len(e.extra)-1]
	if code, _, _ := e.tg("ui", "now"); code != exitUsage {
		t.Errorf("tg ui now: exit %d", code)
	}

	// After 10 failed exchanges in a minute sign-in is blocked, and tg ui
	// says why instead of printing a link that would not work.
	for i := 0; i < 10; i++ {
		signInCode = "tg_code_" + strings.Repeat("0", 64)
		if resp, _ := exchange(); resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("wrong code %d: %d", i, resp.StatusCode)
		}
	}
	code, out, errOut = e.tg("ui", "--no-browser")
	if code != wire.ExitLimited || !strings.Contains(errOut, "sign-in to the admin UI is blocked") || strings.Contains(out, "http://") {
		t.Errorf("tg ui while sign-in is blocked: exit %d\n%s%s", code, out, errOut)
	}
}
