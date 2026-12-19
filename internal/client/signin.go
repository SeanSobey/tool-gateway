package client

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/token"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// SignInLink starts the core if none answers, asks it for a single-use
// sign-in code with the core's own token (as for a session), and returns
// the admin UI's address with the code in its fragment:
// http://127.0.0.1:<port>/#/sign-in?code=<code>, or for a remote core
// https://<name>:<port>/#/sign-in?code=<code> with TG_CORE_URL's name
// and port. The fragment never reaches a server; the UI takes the code out
// of the address bar at once and exchanges it for a session token.
func (c *Client) SignInLink() (string, time.Time, error) {
	s, err := c.readState()
	if err != nil {
		if s, err = c.Ensure(); err != nil {
			return "", time.Time{}, unavailable(err)
		}
	}
	ask := func() (*wire.SignInCodeResponse, error) {
		resp := &wire.SignInCodeResponse{}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return resp, post(ctx, s, wire.PathSignInCode, s.Token, wire.SignInCodeRequest{}, resp)
	}
	resp, err := ask()
	if err != nil && isDialError(err) {
		if s, err = c.Ensure(); err != nil {
			return "", time.Time{}, unavailable(err)
		}
		resp, err = ask()
	}
	if err != nil {
		var es *errStatus
		if errors.As(err, &es) {
			return "", time.Time{}, &APIError{Status: es.code, Code: es.reason, Message: es.msg}
		}
		return "", time.Time{}, unavailable(err)
	}
	var link string
	if c.Remote != nil {
		link, err = remoteSignInURL(c.Remote, resp.Code)
	} else {
		link, err = signInURL(s.Port, resp.Code)
	}
	if err != nil {
		return "", time.Time{}, err
	}
	return link, resp.ExpiresAt, nil
}

// remoteSignInURL builds a remote core's sign-in address from its checked
// address (NewRemote) and a code of the expected shape.
func remoteSignInURL(r *Remote, code string) (string, error) {
	if !token.IsCode(code) {
		return "", errors.New("the core sent a sign-in code of the wrong shape")
	}
	return r.Base + "/#/sign-in?code=" + url.QueryEscape(code), nil
}

// signInURL builds the sign-in address from a port and a code, both checked:
// nothing the core sent is put in an address, or handed to a browser,
// unless it has the exact shape expected.
func signInURL(port int, code string) (string, error) {
	if port < 1 || port > 65535 {
		return "", fmt.Errorf("the core's port %d is not valid", port)
	}
	if !token.IsCode(code) {
		return "", errors.New("the core sent a sign-in code of the wrong shape")
	}
	return "http://127.0.0.1:" + strconv.Itoa(port) + "/#/sign-in?code=" + url.QueryEscape(code), nil
}

// OpenBrowser opens an address in the default browser, with an argument
// list and no shell: rundll32's URL handler on Windows, open on macOS,
// xdg-open elsewhere. It accepts only a sign-in address of this client's
// core: an http address on the loopback host, as signInURL makes, or, for
// a remote core, an https address on exactly TG_CORE_URL's host and
// port, as remoteSignInURL makes; nothing else. It does not wait for the
// browser.
func (c *Client) OpenBrowser(link string) error {
	if !c.openable(link) {
		return errors.New("only the core's own address is opened")
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", link)
	case "darwin":
		cmd = exec.Command("open", link)
	default:
		cmd = exec.Command("xdg-open", link)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// openable reports whether OpenBrowser may open link: a sign-in address of
// this client's core, of the exact shape SignInLink builds.
func (c *Client) openable(link string) bool {
	u, err := url.Parse(link)
	if err != nil || u.User != nil || u.Path != "/" || u.RawQuery != "" || !strings.HasPrefix(u.Fragment, "/sign-in?code=") ||
		strings.ContainsAny(link, " \t\r\n\"'<>\\") {
		return false
	}
	if c.Remote != nil {
		return u.Scheme == "https" && u.Host == c.Remote.Host
	}
	return u.Scheme == "http" && u.Hostname() == "127.0.0.1"
}
