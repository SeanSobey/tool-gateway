package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"
)

// Credential references (decision D52): tg admin credential
// list | add | set | remove. A reference says where a connection's secrets
// are; set reads one secret from standard input, never from an argument,
// never echoed, and sends it to the core, which writes it to the credential
// store. No command prints a secret.

type credentialJSON struct {
	ID        string     `json:"id"`
	Provider  string     `json:"provider"`
	Locator   string     `json:"locator"`
	Variables []string   `json:"variables"`
	RotatedAt *time.Time `json:"rotated_at"`
	RemovedAt *time.Time `json:"removed_at"`
}

func timeOrDash(t *time.Time) string {
	if t == nil {
		return "-"
	}
	return localTime(*t)
}

func (x *adminCtx) credentialList() int {
	if !x.noArgs(0) {
		return x.usage("credential list takes no arguments")
	}
	t, err := x.tenant()
	if err != nil {
		return x.fail(err)
	}
	items, err := listAll[credentialJSON](x.c, tpath(t, "/credentials"), url.Values{}, 0)
	if err != nil {
		return x.fail(err)
	}
	if x.json() {
		return printLines(x.stdout, items)
	}
	var rows [][]string
	for _, c := range items {
		vars := strings.Join(c.Variables, ",")
		if vars == "" {
			vars = "-"
		}
		rows = append(rows, []string{c.ID, c.Provider, c.Locator, vars, timeOrDash(c.RotatedAt), timeOrDash(c.RemovedAt)})
	}
	table(x.stdout, "ID\tPROVIDER\tLOCATOR\tVARIABLES\tSECRET_SET\tREMOVED", rows)
	return exitOK
}

func (x *adminCtx) printCredential(c *credentialJSON) int {
	if x.json() {
		return x.printJSON(c)
	}
	fmt.Fprintf(x.stdout, "id:         %s\nprovider:   %s\nlocator:    %s\nvariables:  %s\nsecret set: %s\nremoved:    %s\n",
		c.ID, c.Provider, c.Locator, strings.Join(c.Variables, ", "), timeOrDash(c.RotatedAt), timeOrDash(c.RemovedAt))
	return exitOK
}

func (x *adminCtx) credentialAdd() int {
	if !x.noArgs(0) {
		return x.usage("credential add takes flags only")
	}
	reason, err := x.requireReason()
	if err != nil {
		return x.usage(err.Error())
	}
	provider := x.o.get("provider")
	if provider == "" || x.o.get("vars") == "" {
		return x.usage("credential add needs --provider and --vars")
	}
	var vars []string
	for _, v := range strings.Split(x.o.get("vars"), ",") {
		if v = strings.TrimSpace(v); v != "" {
			vars = append(vars, v)
		}
	}
	body := map[string]any{"provider": provider, "variables": vars, "reason": reason}
	if x.o.has("file") {
		body["file"] = x.o.get("file")
	}
	t, err := x.tenant()
	if err != nil {
		return x.fail(err)
	}
	var c credentialJSON
	if err := x.c.API("POST", tpath(t, "/credentials"), body, &c); err != nil {
		return x.fail(err)
	}
	return x.printCredential(&c)
}

// secretInput is where tg admin credential set reads the secret from.
var secretInput io.Reader = os.Stdin

func (x *adminCtx) credentialSet() int {
	if len(x.o.pos) != 2 {
		return x.usage("credential set takes a credential reference and a variable; the secret is read from standard input")
	}
	reason, err := x.requireReason()
	if err != nil {
		return x.usage(err.Error())
	}
	t, err := x.tenant()
	if err != nil {
		return x.fail(err)
	}
	ref, variable := x.o.pos[0], x.o.pos[1]
	secret, err := readSecret(secretInput, x.stderr, variable)
	if err != nil {
		fmt.Fprintf(x.stderr, "tg: %v\n", err)
		return exitUsage
	}
	var c credentialJSON
	err = x.c.API("PUT", tpath(t, "/credentials/"+url.PathEscape(ref)+"/secrets/"+url.PathEscape(variable)),
		map[string]string{"value": secret, "reason": reason}, &c)
	secret = ""
	if err != nil {
		return x.fail(err)
	}
	return x.printCredential(&c)
}

func (x *adminCtx) credentialRemove() int {
	if len(x.o.pos) != 1 {
		return x.usage("credential remove takes one credential reference")
	}
	reason, err := x.requireReason()
	if err != nil {
		return x.usage(err.Error())
	}
	t, err := x.tenant()
	if err != nil {
		return x.fail(err)
	}
	var c credentialJSON
	if err := x.c.API("POST", tpath(t, "/credentials/"+url.PathEscape(x.o.pos[0])+"/remove"), map[string]string{"reason": reason}, &c); err != nil {
		return x.fail(err)
	}
	return x.printCredential(&c)
}

// maxSecretInput caps what is read for one secret, in bytes.
const maxSecretInput = 8192

// readSecret reads one secret. From a terminal it asks on standard error
// and turns echo off while the line is typed; from a pipe or file it reads
// everything, up to maxSecretInput bytes. One trailing line break is
// dropped. The secret is never written anywhere but the request.
func readSecret(in io.Reader, prompt io.Writer, variable string) (string, error) {
	if f, ok := in.(*os.File); ok {
		if restore, isTerm := noEcho(f); isTerm {
			defer guardEcho(restore, prompt)()
			fmt.Fprintf(prompt, "secret for %s (not shown): ", variable)
			line, err := bufio.NewReaderSize(f, maxSecretInput+2).ReadString('\n')
			fmt.Fprintln(prompt)
			if err != nil && !errors.Is(err, io.EOF) {
				return "", errors.New("could not read the secret")
			}
			return trimSecret(line)
		}
	}
	data, err := io.ReadAll(io.LimitReader(in, maxSecretInput+3))
	if err != nil {
		return "", errors.New("could not read the secret from standard input")
	}
	return trimSecret(string(data))
}

func trimSecret(s string) (string, error) {
	s = strings.TrimSuffix(s, "\n")
	s = strings.TrimSuffix(s, "\r")
	switch {
	case strings.TrimSpace(s) == "":
		// D134: only white space is no secret, as an empty line is.
		return "", errors.New("no secret on standard input; type it when asked, or pipe it in (never put it on the command line)")
	case len(s) > maxSecretInput:
		return "", fmt.Errorf("the secret is longer than %d bytes", maxSecretInput)
	}
	return s, nil
}
