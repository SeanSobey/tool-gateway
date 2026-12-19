package main

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// tg connect --all --hosts FILE (decisions D119 and D120): the
// wizard for every pack and environment of the team's hosts file, in its
// order, in one terminal, so a person answers one window instead of one per
// pack and environment. The terminal rule is kept (D119): the same checks as
// tg connect, no --yes, and every secret typed hidden or read as tg connect
// reads it. What the run adds to the wizard:
//
//   - An entry already connected (its status is connected and its plan has
//     nothing to do) is reported exists, and nothing is asked or written.
//   - After a team import, an entry whose pack and environment already have
//     whitelist entries skips the picks (reported whitelist exists).
//   - Secrets typed once: a reference stores its own secret and serves one
//     connection only (data-model.md, "One connection per reference"), so a
//     later entry of the same pack and host that needs the same variables
//     is asked "Use the same ... as <connection>? [Y/n]" and, on yes, its own
//     reference is set from the values typed earlier in this run. Only an
//     entry whose every variable was typed at the hidden prompt (not read
//     from an env file or by the host import) and whose verify then
//     succeeded hands its values on; a failed entry's are dropped. They are
//     held in this process's memory for the run only, never written, printed
//     or logged.
//   - A failed entry does not stop the run; the end of input, or a core
//     that cannot be reached, does (the rest are reported not run).

// connectBatch is one run of tg connect --all.
type connectBatch struct {
	// typed are the secrets typed in this run, by pack and host.
	typed map[string]*batchSecret
}

// batchSecret is a reference's secrets typed in this run.
type batchSecret struct {
	conn   string            // the connection they were typed for
	vars   []string          // the variables, sorted
	values map[string]string // by variable
	expiry *string           // the expiry given with them (nil: none sent)
}

func batchKey(packID, host string) string { return packID + " " + strings.ToLower(host) }

// reusable is what an earlier entry typed for the same pack and host and the
// same variables, when the person may be offered it: nil outside --all, for
// a rotation, and when connect.yaml maps one of the variables for this
// environment or the host import serves one (those are read as tg connect
// reads them).
func (b *connectBatch) reusable(r *connectRun, p *obPlan, vars []string, rotating bool) *batchSecret {
	if b == nil || rotating || r.host == "" {
		return nil
	}
	prev := b.typed[batchKey(r.packID, r.host)]
	if prev == nil || !slices.Equal(prev.vars, sortedCopy(vars)) {
		return nil
	}
	envID := ""
	if p != nil && p.EnvironmentID != nil {
		envID = *p.EnvironmentID
	}
	if len(r.cfg.sourcesFor(r.packID, envID, r.envName(p), vars)) > 0 {
		return nil
	}
	if p != nil && p.HostImport != nil && p.HostImport.ClientOnly && slices.Contains(vars, p.HostImport.Variable) {
		return nil
	}
	return prev
}

// remember holds an entry's typed secrets (r.held) for the later entries of
// the run, named after the entry's connection; the first entry's are kept.
// The caller calls it only once the entry verified.
func (b *connectBatch) remember(r *connectRun) {
	h := r.held
	r.held = nil
	if b == nil || h == nil || r.host == "" {
		return
	}
	k := batchKey(r.packID, r.host)
	if b.typed[k] != nil {
		return
	}
	h.conn = r.connName(nil)
	if r.connID != "" {
		var c connectionJSON
		if err := r.c.API("GET", tpath(r.t, "/connections/"+url.PathEscape(r.connID)), nil, &c); err == nil && c.Name != "" {
			h.conn = c.Name
		}
	}
	b.typed[k] = h
}

func sortedCopy(s []string) []string {
	c := slices.Clone(s)
	slices.Sort(c)
	return c
}

// confirmYes asks a yes-or-no question whose answer is yes on Enter.
func (r *connectRun) confirmYes(question string) (bool, error) {
	a, err := r.ask(question+" [Y/n]: ", func(a string) error {
		switch strings.ToLower(a) {
		case "", "y", "yes", "n", "no":
			return nil
		}
		return errors.New("answer y or n")
	})
	if err != nil {
		return false, err
	}
	a = strings.ToLower(a)
	return a != "n" && a != "no", nil
}

// whitelisted reports whether the tenant's whitelist has entries for the
// pack and environment (any target kind), as the core's whitelist step
// counts them.
func whitelisted(p *obPlan) bool {
	for _, k := range p.TargetKinds {
		if len(k.WhitelistEntries) > 0 {
			return true
		}
	}
	return false
}

// entryText is the pack and its environment, for messages.
func (r *connectRun) entryText(p *obPlan) string {
	if env := r.envName(p); env != "" {
		return r.packID + " in " + env
	}
	return r.packID
}

// command is the single tg connect for this pack and environment, and the
// host when the hosts file lists the pack and environment once per host.
func (r *connectRun) command(p *obPlan) string {
	cmd := "tg connect " + r.packID
	if env := r.envName(p); env != "" {
		cmd += " --env " + env
	}
	if r.manyHosts && r.host != "" {
		cmd += " --host " + r.host
	}
	return cmd
}

// connName is the connection's name: --name or the hosts file's, else the
// core's default (<pack>, or <pack>-<environment>).
func (r *connectRun) connName(p *obPlan) string {
	switch {
	case r.name != "":
		return r.name
	case r.envName(p) != "":
		return r.packID + "-" + r.envName(p)
	}
	return r.packID
}

// all is tg connect --all: each entry of the hosts file in order (with
// planOnly, its plan), then one line per entry.
func (r *connectRun) all(h *hostsFile, planOnly bool) int {
	batch := &connectBatch{typed: map[string]*batchSecret{}}
	// The typed secrets are dropped when the run ends.
	defer clear(batch.typed)
	n := len(h.Connections)
	results := make([]string, n)
	failed, stopped := 0, false
	// The entries of a pack and environment listed once per host.
	many := map[int]bool{}
	for i, j := range h.repeats() {
		many[i], many[j] = true, true
	}
	// connect.yaml's answers (a login, instance NAMEs, skip) are checked
	// against every entry's plan before the first entry runs, so a wrong
	// one changes nothing. An entry whose plan cannot be had is left to
	// its own run, which reports why.
	if !planOnly {
		for i, e := range h.Connections {
			if !r.cfg.has(e.Pack) {
				continue
			}
			er := &connectRun{c: r.c, x: r.x, t: r.t, deps: r.deps, out: r.out, errOut: r.errOut, cfg: r.cfg,
				packID: e.Pack, env: e.Env, host: e.Host, name: e.Name, manyHosts: many[i]}
			p, err := er.plan()
			if err != nil || !p.Available {
				continue
			}
			if err := er.checkAnswers(p); err != nil {
				fmt.Fprintf(r.errOut, "tg: %s on %s: %s\nNothing was run.\n", printable(e.label()), printable(e.Host), printable(err.Error()))
				return exitFailed
			}
		}
	}
	for i, e := range h.Connections {
		if stopped {
			results[i], failed = "not run", failed+1
			continue
		}
		fmt.Fprintf(r.out, "\n==== %s on %s (%d of %d)\n", printable(e.label()), printable(e.Host), i+1, n)
		er := &connectRun{c: r.c, x: r.x, t: r.t, deps: r.deps, out: r.out, errOut: r.errOut, asked: r.asked, cfg: r.cfg,
			packID: e.Pack, env: e.Env, host: e.Host, name: e.Name, reason: r.reason, batch: batch, manyHosts: many[i]}
		var code int
		if planOnly {
			code = er.planOnly()
			results[i] = "planned"
		} else {
			results[i], code = er.connectEntry()
		}
		if code != exitOK {
			failed++
			if planOnly {
				results[i] = "plan failed"
			} else {
				results[i] = "failed"
			}
			if er.noAnswer || code == wire.ExitUnavailable {
				stopped = true
			}
		}
	}
	fmt.Fprintln(r.out, "\n==== tg connect --all")
	// With a pack and environment listed once per host (host-target
	// routing), each line names its host.
	withHost := len(h.repeats()) > 0
	var rows [][]string
	for i, e := range h.Connections {
		env := e.Env
		if env == "" {
			env = "-"
		}
		if withHost {
			rows = append(rows, []string{e.Pack, env, printable(e.Host), results[i]})
			continue
		}
		rows = append(rows, []string{e.Pack, env, results[i]})
	}
	if withHost {
		table(r.out, "PACK\tENVIRONMENT\tHOST\tRESULT", rows)
	} else {
		table(r.out, "PACK\tENVIRONMENT\tRESULT", rows)
	}
	if failed == 0 {
		return exitOK
	}
	switch {
	case planOnly:
		fmt.Fprintf(r.errOut, "tg: %d of %d plans could not be shown or are not available\n", failed, n)
	case stopped:
		fmt.Fprintf(r.errOut, "tg: %d of %d entries are not connected; the run stopped (what was done is kept): run tg connect --all again\n", failed, n)
	default:
		fmt.Fprintf(r.errOut, "tg: %d of %d entries are not connected; fix what each says and run tg connect --all again (what was done is kept)\n", failed, n)
	}
	return exitFailed
}

// connectEntry runs one entry: exists when it is already connected, else
// the wizard.
func (r *connectRun) connectEntry() (string, int) {
	if r.alreadyConnected() {
		return "exists", exitOK
	}
	code := r.wizard()
	if code != exitOK {
		// A secret that did not verify is never offered again.
		r.held = nil
		return "failed", code
	}
	r.batch.remember(r)
	return "connected", exitOK
}

// alreadyConnected reports, and prints, an entry that is connected and has
// nothing left to do: its status is connected, and its plan (with the
// entry's host, so a different host is not taken for it) has every step
// but verify done or not needed. Nothing is asked or written. Any error
// leaves it to the wizard, which reports it.
func (r *connectRun) alreadyConnected() bool {
	q := url.Values{"pack_id": {r.packID}}
	if r.env != "" {
		q.Set("environment", r.env)
	}
	var list struct {
		Items []obStatus `json:"items"`
	}
	if err := r.c.API("GET", r.path("?"+q.Encode()), nil, &list); err != nil {
		return false
	}
	// With several connections in the environment (host-target routing),
	// the entry's own host's line.
	list.Items = r.ownStatus(list.Items)
	if len(list.Items) != 1 || list.Items[0].State != "connected" {
		return false
	}
	p, err := r.plan()
	if err != nil || !p.Available || p.ConnectionID == nil {
		return false
	}
	for _, s := range p.Steps {
		if s.ID != "verify" && s.State != "exists" && s.State != "not_needed" {
			return false
		}
	}
	// The plan's steps, but verify, which only says it would run again.
	shown := *p
	shown.Steps = slices.DeleteFunc(slices.Clone(p.Steps), func(s obStep) bool { return s.ID == "verify" })
	fmt.Fprintln(r.out, "== plan")
	r.printPlan(&shown, false)
	fmt.Fprintf(r.out, "== exists\n  connected and verified; nothing asked (%s checks it again)\n", printable(r.command(p)))
	st := list.Items[0]
	table(r.out, "PACK\tENVIRONMENT\tSTATE\tSECRET\tNEXT", [][]string{{st.PackID, envText(st.Environment), st.State, secretText(&st), nextText(&st)}})
	return true
}
