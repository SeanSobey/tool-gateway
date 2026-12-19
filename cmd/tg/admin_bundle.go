package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/SeanSobey/tool-gateway/internal/client"
	"github.com/SeanSobey/tool-gateway/internal/policy"
)

// tg admin policy export and import: the team policy bundle (D77, D79).
// A team lead exports the tenant's policy to a file the team
// keeps in git; a member plans an import of that file into their own
// tenant, reads what it would add and drop, and applies it. The client
// reads the file and sends its text: the core never reads a path. Replace
// only: the plan lists every rule and whitelist entry the import drops.
//
// Every value of a plan, from the bundle or from the tenant's policy, is
// printed through printable, never raw. The bundle's text itself is
// written byte for byte (its hash is over those bytes): to the --out file,
// or to standard output when no file is named.

// bundleExportJSON is the core's answer to GET .../policy/export.
type bundleExportJSON struct {
	Bundle             string `json:"bundle"`
	SHA256             string `json:"sha256"`
	Name               string `json:"name"`
	Version            int    `json:"version"`
	PersonRulesSkipped int    `json:"person_rules_skipped"`
	// WriteEntriesSkipped counts the write whitelist entries left out
	// (D146).
	WriteEntriesSkipped int `json:"write_entries_skipped"`
	// WriteSwitchesSkipped counts the enabled write commands left out
	// (D146).
	WriteSwitchesSkipped int `json:"write_switches_skipped"`
	// ApprovalRulesSkipped counts the approval rules left out (D153).
	ApprovalRulesSkipped int `json:"approval_rules_skipped"`
}

type bundleSubjectJSON struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// bundleEnvJSON is an environment as a bundle names it (D83): its id, and
// its label, which is what the plan prints.
type bundleEnvJSON struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// envWords is how a plan line names an environment: its label.
func envWords(e *bundleEnvJSON) string {
	if e == nil {
		return ""
	}
	return e.Label
}

type bundleRuleJSON struct {
	ID           *string           `json:"id"`
	Source       *string           `json:"source"`
	Message      *string           `json:"message"`
	Effect       string            `json:"effect"`
	Subject      bundleSubjectJSON `json:"subject"`
	Pack         string            `json:"pack"`
	Command      string            `json:"command"`
	Environment  *bundleEnvJSON    `json:"environment"`
	VersionRange string            `json:"version_range"`
	Constraints  json.RawMessage   `json:"constraints"`
	Limits       json.RawMessage   `json:"limits"`
}

type bundleEntryJSON struct {
	ID           *string           `json:"id"`
	Source       *string           `json:"source"`
	Message      *string           `json:"message"`
	Subject      bundleSubjectJSON `json:"subject"`
	Pack         string            `json:"pack"`
	TargetKind   string            `json:"target_kind"`
	Pattern      string            `json:"pattern"`
	Environment  *bundleEnvJSON    `json:"environment"`
	ParentTarget string            `json:"parent_target"`
	// Access is set only for a write entry (D146), which only a plan's
	// write_kept list shows.
	Access string `json:"access"`
}

// bundlePlanJSON is the core's plan (import-plan), and the plan part of an
// import's answer. Only the fields the CLI prints are listed.
type bundlePlanJSON struct {
	Tenant struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"tenant"`
	Bundle struct {
		Name    string `json:"name"`
		Version int    `json:"version"`
		Note    string `json:"note"`
	} `json:"bundle"`
	SHA256 string `json:"sha256"`
	// Local is the personal file's header (D83); nil without one.
	Local *struct {
		Name    string `json:"name"`
		Version int    `json:"version"`
		Note    string `json:"note"`
	} `json:"local"`
	LocalSHA256  *string             `json:"local_sha256"`
	BaseVersion  int                 `json:"base_version"`
	Environments []bundleEnvPlanJSON `json:"environments"`
	Rules        struct {
		Added              []bundleRuleJSON `json:"added"`
		Removed            []bundleRuleJSON `json:"removed"`
		Kept               int              `json:"kept"`
		PersonRulesRemoved int              `json:"person_rules_removed"`
		Skipped            []bundleRuleJSON `json:"skipped"`
		// ApprovalKept are the current version's approval rules, which the
		// import keeps (D153).
		ApprovalKept []bundleRuleJSON `json:"approval_kept"`
	} `json:"rules"`
	Whitelist struct {
		Added   []bundleEntryJSON `json:"added"`
		Removed []bundleEntryJSON `json:"removed"`
		Kept    int               `json:"kept"`
		Skipped []bundleEntryJSON `json:"skipped"`
		// WriteKept are the current version's write entries, which the
		// import keeps (D146).
		WriteKept []bundleEntryJSON `json:"write_kept"`
	} `json:"whitelist"`
	Profiles []struct {
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Status      string   `json:"status"`
		Source      string   `json:"source"`
		Action      string   `json:"action"`
		Differences []string `json:"differences"`
	} `json:"profiles"`
	Commands []struct {
		PackID  string  `json:"pack_id"`
		Path    string  `json:"path"`
		Source  string  `json:"source"`
		Action  string  `json:"action"`
		Code    *string `json:"code"`
		Message *string `json:"message"`
	} `json:"commands"`
	CommandsLeftEnabled []struct {
		Pack string `json:"pack"`
		Path string `json:"path"`
	} `json:"commands_left_enabled"`
	ConnectionsWanted []struct {
		Name        string  `json:"name"`
		PackID      string  `json:"pack_id"`
		Environment *string `json:"environment"`
		Note        string  `json:"note"`
		State       string  `json:"state"`
		Message     *string `json:"message"`
	} `json:"connections_wanted"`
	Packs []struct {
		PackID string  `json:"pack_id"`
		Bundle string  `json:"bundle"`
		Local  *string `json:"local"`
		State  string  `json:"state"`
	} `json:"packs"`
	Warnings []struct {
		Rule    int    `json:"rule"`
		Source  string `json:"source"`
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"warnings"`
}

// bundleEnvPlanJSON is what a plan says about one environment a file lists
// (D83): it exists here, it will be created (create; created once
// imported), or creating it needs a platform administrator. For one that
// exists, label, production and description are this core's, and the two
// marks say where the file differs (an import changes neither).
type bundleEnvPlanJSON struct {
	ID           string `json:"id"`
	Label        string `json:"label"`
	Production   bool   `json:"production"`
	Description  string `json:"description"`
	Source       string `json:"source"`
	Action       string `json:"action"`
	LabelDiffers *struct {
		Here string `json:"here"`
		File string `json:"file"`
	} `json:"label_differs"`
	ProductionDiffers *struct {
		Here bool `json:"here"`
		File bool `json:"file"`
	} `json:"production_differs"`
	Message *string `json:"message"`
}

// envDifferences says how a file's environment differs from this core's,
// in words, or "" when it agrees: the file's label and production flag.
func envDifferences(e *bundleEnvPlanJSON) string {
	if e.LabelDiffers == nil && e.ProductionDiffers == nil {
		return ""
	}
	file := "the team file"
	if e.Source == "local" {
		file = "your personal file"
	}
	var parts []string
	if e.LabelDiffers != nil {
		parts = append(parts, fmt.Sprintf("calls it %q", printable(e.LabelDiffers.File)))
	}
	if e.ProductionDiffers != nil {
		if e.ProductionDiffers.File {
			parts = append(parts, "marks it production")
		} else {
			parts = append(parts, "does not mark it production")
		}
	}
	what := "neither"
	if len(parts) == 1 {
		what = "nothing here"
	}
	return fmt.Sprintf("DIFFERS: %s %s; the import changes %s", file, strings.Join(parts, " and "), what)
}

// bundleImportJSON is the core's answer to POST .../policy/import.
type bundleImportJSON struct {
	Plan   bundlePlanJSON   `json:"plan"`
	Policy policyDetailJSON `json:"policy"`
}

// ---- export ----

func (x *adminCtx) policyExport() int {
	if !x.noArgs(0) {
		return x.usage("policy export takes flags only")
	}
	out := x.o.get("out")
	force := x.o.get("force") == "true"
	switch {
	case x.o.has("out") && strings.TrimSpace(out) == "":
		return x.usage("--out needs a file name")
	case force && !x.o.has("out"):
		return x.usage("--force goes with --out")
	}
	// Checked before the core is asked, and again when the file is made.
	if out != "" && !force {
		if _, err := os.Lstat(out); err == nil {
			fmt.Fprintf(x.stderr, "tg: %s exists; give --force to replace it\n", printable(out))
			return exitFailed
		}
	}
	t, err := x.tenant()
	if err != nil {
		return x.fail(err)
	}
	q := url.Values{}
	for _, f := range []string{"name", "note"} {
		if x.o.has(f) {
			q.Set(f, x.o.get(f))
		}
	}
	path := tpath(t, "/policy/export")
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var raw json.RawMessage
	if err := x.c.API("GET", path, nil, &raw); err != nil {
		return x.bundleFail(err, t, false, bundleHashes{})
	}
	var exp bundleExportJSON
	if err := json.Unmarshal(raw, &exp); err != nil || exp.Bundle == "" || exp.SHA256 == "" {
		return x.fail(fmt.Errorf("unexpected answer from the core: %v", err))
	}
	if out == "" {
		if x.json() {
			return x.printJSON(raw)
		}
		// Byte for byte: the hash is over this text.
		if _, err := io.WriteString(x.stdout, exp.Bundle); err != nil {
			return x.fail(err)
		}
		x.exportNotes(t, &exp, "")
		return exitOK
	}
	if err := writeBundleFile(out, exp.Bundle, force); err != nil {
		fmt.Fprintf(x.stderr, "tg: %s\n", printable(err.Error()))
		return exitFailed
	}
	if x.json() {
		return x.printJSON(map[string]any{"file": out, "name": exp.Name, "version": exp.Version, "sha256": exp.SHA256,
			"person_rules_skipped": exp.PersonRulesSkipped, "write_entries_skipped": exp.WriteEntriesSkipped,
			"write_switches_skipped": exp.WriteSwitchesSkipped, "approval_rules_skipped": exp.ApprovalRulesSkipped})
	}
	x.exportNotes(t, &exp, out)
	return exitOK
}

// exportNotes says on standard error what was exported, and the hash, on a
// line of its own so it can be copied into a merge request.
func (x *adminCtx) exportNotes(t *tenantJSON, exp *bundleExportJSON, file string) {
	where := "standard output"
	if file != "" {
		where = file
	}
	fmt.Fprintf(x.stderr, "tg: team policy %s version %d of tenant %s, written to %s\n", printable(exp.Name), exp.Version, printable(t.Name), printable(where))
	if exp.PersonRulesSkipped > 0 {
		fmt.Fprintf(x.stderr, "tg: %d rule(s) for one person left out: a bundle never holds them\n", exp.PersonRulesSkipped)
	}
	if exp.WriteEntriesSkipped > 0 {
		fmt.Fprintf(x.stderr, "tg: %d write whitelist entr(y/ies) left out: a bundle never holds them; add each on the core it is for with tg admin whitelist add --access write\n", exp.WriteEntriesSkipped)
	}
	if exp.WriteSwitchesSkipped > 0 {
		fmt.Fprintf(x.stderr, "tg: %d enabled write command(s) left out: a bundle never enables a write; enable each on the core it is for with tg admin command enable <pack> <command> --reason \"<why>\"\n", exp.WriteSwitchesSkipped)
	}
	if exp.ApprovalRulesSkipped > 0 {
		fmt.Fprintf(x.stderr, "tg: %d approval rule(s) left out: a bundle never holds them, and an import keeps each core's own; add each on the core it is for with tg admin policy rule add --effect approval\n", exp.ApprovalRulesSkipped)
	}
	fmt.Fprintln(x.stderr, printable(exp.SHA256))
}

// writeBundleFile writes the text to path, refusing an existing file unless
// force. The file is the person's own, for git: no secret is in it.
func writeBundleFile(path, text string, force bool) error {
	flags := os.O_WRONLY | os.O_CREATE | os.O_EXCL
	if force {
		flags = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	}
	f, err := os.OpenFile(path, flags, 0o644)
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("%s exists; give --force to replace it", path)
	}
	if err != nil {
		return err
	}
	if _, err := io.WriteString(f, text); err != nil {
		f.Close()
		return fmt.Errorf("writing %s: %v", path, err)
	}
	return f.Close()
}

// ---- import ----

var hexSHA256 = regexp.MustCompile(`^[0-9a-f]{64}$`)

// sha256Flag reads --sha256: the 64 hex digits, with or without the
// "sha256:" that export prints.
func sha256Flag(v string) (string, error) {
	h := strings.ToLower(strings.TrimSpace(v))
	h = strings.TrimPrefix(h, "sha256:")
	if !hexSHA256.MatchString(h) {
		return "", errors.New("--sha256 is the hash tg admin policy export printed: sha256: and 64 hex digits")
	}
	return "sha256:" + h, nil
}

// readBundleFile reads a bundle file of at most the core's text cap,
// checking the size before reading it all. The text must be UTF-8: JSON
// would otherwise change it on the way, and with it its hash.
func readBundleFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a file", path)
	}
	tooBig := func(n int64) error {
		return fmt.Errorf("%s is %d bytes; a team policy bundle is at most %d", path, n, policy.MaxBundleBytes)
	}
	if fi.Size() > policy.MaxBundleBytes {
		return "", tooBig(fi.Size())
	}
	data, err := io.ReadAll(io.LimitReader(f, policy.MaxBundleBytes+1))
	if err != nil {
		return "", err
	}
	switch {
	case len(data) > policy.MaxBundleBytes:
		return "", tooBig(int64(len(data)))
	case len(data) == 0:
		return "", fmt.Errorf("%s is empty", path)
	case !utf8.Valid(data):
		return "", fmt.Errorf("%s is not UTF-8 text; a team policy bundle is UTF-8", path)
	}
	return string(data), nil
}

func (x *adminCtx) policyImport() int {
	if !x.noArgs(0) {
		return x.usage("policy import takes flags only")
	}
	file := x.o.get("file")
	if strings.TrimSpace(file) == "" {
		return x.usage("policy import needs --file FILE, the team policy bundle")
	}
	dry := x.o.get("dry-run") == "true"
	yes := x.o.get("yes") == "true"
	// A dry run changes nothing and takes no reason; one given is ignored,
	// so the same line runs again without --dry-run.
	reason := ""
	if !dry {
		r, err := x.requireReason()
		if err != nil {
			return x.usage(err.Error())
		}
		reason = r
	}
	sum := ""
	if x.o.has("sha256") {
		s, err := sha256Flag(x.o.get("sha256"))
		if err != nil {
			return x.usage(err.Error())
		}
		sum = s
	}
	// The personal file (D83): same checks as the team file; its hash is
	// given with --local-sha256.
	localFile := x.o.get("local")
	if x.o.has("local") && strings.TrimSpace(localFile) == "" {
		return x.usage("--local needs a file name, your personal policy file")
	}
	localSum := ""
	if x.o.has("local-sha256") {
		if localFile == "" {
			return x.usage("--local-sha256 goes with --local")
		}
		s, err := sha256Flag(x.o.get("local-sha256"))
		if err != nil {
			return x.usage(strings.Replace(err.Error(), "--sha256", "--local-sha256", 1))
		}
		localSum = s
	}
	if x.json() && !dry && !yes {
		return x.usage("--json prints no plan to read before the question: give --dry-run, or --yes to import without asking")
	}
	if !dry && !yes && !x.deps.terminal() {
		fmt.Fprint(x.stderr, "tg: tg admin policy import shows the plan and asks before it imports, so standard input and standard error\n"+
			"must both be an interactive terminal, and here they are not. Read the plan with --dry-run; a script that has\n"+
			"read it imports with --yes.\n")
		return exitUsage
	}
	text, err := readBundleFile(file)
	if err != nil {
		fmt.Fprintf(x.stderr, "tg: %s\n", printable(err.Error()))
		return exitFailed
	}
	h := bundleHashes{team: policy.BundleHash([]byte(text)), teamGiven: sum, mineGiven: localSum}
	mine := ""
	if localFile != "" {
		if mine, err = readBundleFile(localFile); err != nil {
			fmt.Fprintf(x.stderr, "tg: %s\n", printable(err.Error()))
			return exitFailed
		}
		h.mine = policy.BundleHash([]byte(mine))
	}
	t, err := x.tenant()
	if err != nil {
		return x.fail(err)
	}

	body := map[string]any{"bundle": text}
	if sum != "" {
		body["sha256"] = sum
	}
	if localFile != "" {
		body["local"] = mine
		if localSum != "" {
			body["local_sha256"] = localSum
		}
	}
	var raw json.RawMessage
	if err := x.c.API("POST", tpath(t, "/policy/import-plan"), body, &raw); err != nil {
		return x.bundleFail(err, t, true, h)
	}
	var plan bundlePlanJSON
	if err := json.Unmarshal(raw, &plan); err != nil {
		return x.fail(fmt.Errorf("unexpected answer from the core: %v", err))
	}
	if plan.SHA256 != h.team {
		// The core hashed other text than the file holds.
		return x.fail(fmt.Errorf("the core planned text with %s, but the file has %s; nothing was imported", printable(plan.SHA256), h.team))
	}
	if planned := deref(plan.LocalSHA256); planned != h.mine {
		return x.fail(fmt.Errorf("the core planned a personal file with %q, but --local has %q; nothing was imported", printable(planned), h.mine))
	}
	if x.json() && dry {
		return x.printJSON(raw)
	}
	if !x.json() {
		x.printBundlePlan(&plan)
	}
	if dry {
		fmt.Fprintln(x.stdout, "\nDry run: nothing was imported. To import, run the same command without --dry-run, with --reason.")
		return exitOK
	}
	if !yes {
		answer, err := x.deps.prompt.line(fmt.Sprintf("\nImport this into %s? [y/N]: ", printable(plan.Tenant.Name)))
		a := strings.ToLower(strings.TrimSpace(answer))
		if err != nil || (a != "y" && a != "yes") {
			fmt.Fprintln(x.stderr, "tg: nothing was imported")
			return exitFailed
		}
	}

	// The texts read once, planned and printed are the texts imported, each
	// bound to the hash the plan returned for it.
	body = map[string]any{"bundle": text, "sha256": plan.SHA256, "expect_version": plan.BaseVersion, "reason": reason}
	if localFile != "" {
		body["local"] = mine
		body["local_sha256"] = deref(plan.LocalSHA256)
	}
	raw = nil
	if err := x.c.API("POST", tpath(t, "/policy/import"), body, &raw); err != nil {
		h.teamGiven, h.mineGiven = "", ""
		return x.bundleFail(err, t, true, h)
	}
	if x.json() {
		return x.printJSON(raw)
	}
	var res bundleImportJSON
	if err := json.Unmarshal(raw, &res); err != nil {
		return x.fail(fmt.Errorf("unexpected answer from the core: %v", err))
	}
	x.printBundleImport(&res)
	return exitOK
}

// bundleHashes are the files' own hashes (the team file's and the personal
// file's, "" without one) and those --sha256 and --local-sha256 gave.
type bundleHashes struct {
	team, teamGiven, mine, mineGiven string
}

// bundleFail prints a refused export, or a refused plan or import
// (importing), in plain words. h holds the files' hashes and the ones the
// flags gave, when known.
func (x *adminCtx) bundleFail(err error, t *tenantJSON, importing bool, h bundleHashes) int {
	var ae *client.APIError
	if !errors.As(err, &ae) {
		return x.fail(err)
	}
	tenant := printable(t.Name)
	switch ae.Code {
	case "invalid_bundle":
		if importing {
			what := "the team policy bundle is"
			if h.mine != "" {
				what = "the team policy bundle or your personal file (lines starting local:) is"
			}
			fmt.Fprintf(x.stderr, "tg: %s not valid (invalid_bundle); nothing was imported:\n", what)
		} else {
			fmt.Fprintln(x.stderr, "tg: the export was refused (invalid_bundle):")
		}
		for _, line := range strings.Split(ae.Message, "\n") {
			if line = strings.TrimSpace(line); line != "" {
				fmt.Fprintf(x.stderr, "  %s\n", printable(line))
			}
		}
	case "sha256_mismatch":
		switch {
		case h.teamGiven != "" && h.teamGiven != h.team:
			fmt.Fprintf(x.stderr, "tg: the file's hash is %s, not the %s given with --sha256 (sha256_mismatch): it is not the bundle you meant to import.\n"+
				"Check the file and the commit you pulled. Nothing was imported.\n", printable(h.team), printable(h.teamGiven))
		case h.mineGiven != "" && h.mineGiven != h.mine:
			fmt.Fprintf(x.stderr, "tg: your personal file's hash is %s, not the %s given with --local-sha256 (sha256_mismatch): it changed\n"+
				"since that hash was taken. Read the plan again with --dry-run. Nothing was imported.\n", printable(h.mine), printable(h.mineGiven))
		default:
			fmt.Fprintf(x.stderr, "tg: the text is not the text that was planned (sha256_mismatch): %s. Nothing was imported. Run the import again.\n", printable(ae.Message))
		}
	case "platform_admin_required":
		fmt.Fprintf(x.stderr, "tg: the import would create environments this core does not have, and only a platform administrator may create one\n"+
			"(platform_admin_required): %s\n"+
			"Ask a platform administrator to import it, or to add them with tg admin environment add. Nothing was imported.\n", printable(ae.Message))
	case "environment_retired":
		if !importing {
			fmt.Fprintf(x.stderr, "tg: the policy names an environment this core has retired, so it cannot be exported (environment_retired): %s\n", printable(ae.Message))
			break
		}
		fmt.Fprintf(x.stderr, "tg: the file names an environment this core has retired (environment_retired): %s\n"+
			"A retired environment is never used again; ask the lead to move the rules to another. Nothing was imported.\n", printable(ae.Message))
	case "label_taken":
		fmt.Fprintf(x.stderr, "tg: the file brings an environment whose label one of this core's environments already has (label_taken): %s\n"+
			"Nothing was imported.\n", printable(ae.Message))
	case "invalid_label":
		fmt.Fprintf(x.stderr, "tg: the file gives an environment a label that is an environment's id (invalid_label): %s\nNothing was imported.\n", printable(ae.Message))
	case "version_conflict":
		fmt.Fprintf(x.stderr, "tg: the policy of tenant %s changed after the plan was made (version_conflict), so the plan's list of what\n"+
			"the import drops no longer holds. Nothing was imported. Run the import again to see the new plan.\n", tenant)
	case "reason_required":
		fmt.Fprintln(x.stderr, "tg: an import needs --reason with at least 8 characters (reason_required); nothing was imported")
	case "version_not_found":
		fmt.Fprintf(x.stderr, "tg: tenant %s has no policy version to export (version_not_found)\n", tenant)
	default:
		fmt.Fprintf(x.stderr, "tg: %s (%s)\n", printable(ae.Message), printable(ae.Code))
	}
	return adminExit(err)
}

// ---- printing a plan ----

func subjectWords(s bundleSubjectJSON) string {
	if s.Kind == "tenant" || s.Name == "" {
		return printable(s.Kind)
	}
	return printable(s.Kind + " " + s.Name)
}

// rawText is a rule's constraints or limits as one line, or "" for none.
func rawText(r json.RawMessage) string {
	s := strings.TrimSpace(string(r))
	if s == "" || s == "null" || s == "{}" {
		return ""
	}
	return printable(s)
}

func bundleRuleText(r *bundleRuleJSON) string {
	parts := []string{printable(r.Effect), subjectWords(r.Subject), printable(r.Pack), strconv.Quote(printable(r.Command))}
	if env := envWords(r.Environment); env != "" {
		parts = append(parts, "env "+printable(env))
	}
	if r.VersionRange != "" {
		parts = append(parts, "versions "+strconv.Quote(printable(r.VersionRange)))
	}
	if c := rawText(r.Constraints); c != "" {
		parts = append(parts, "constraints "+c)
	}
	if l := rawText(r.Limits); l != "" {
		parts = append(parts, "limits "+l)
	}
	return strings.Join(parts, "  ")
}

func bundleEntryText(e *bundleEntryJSON) string {
	parts := []string{subjectWords(e.Subject), printable(e.Pack), printable(e.TargetKind), printable(e.Pattern)}
	if e.ParentTarget != "" {
		parts = append(parts, "in "+printable(e.ParentTarget))
	}
	if env := envWords(e.Environment); env != "" {
		parts = append(parts, "env "+printable(env))
	}
	if e.Access != "" && e.Access != "read" {
		parts = append(parts, "access "+printable(e.Access))
	}
	return strings.Join(parts, "  ")
}

func idText(id *string) string {
	if id == nil {
		return ""
	}
	return printable(*id) + "  "
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// connectLine is the tg connect command that adds a wanted connection.
func connectLine(pack, name string, env *string) string {
	s := "tg connect " + printable(pack) + " --name " + printable(name)
	if env != nil && *env != "" {
		s += " --env " + printable(*env)
	}
	return s
}

// skipWhy is why a line of the personal file was left out.
func skipWhy(m *string) string {
	if m == nil || *m == "" {
		return "already in the team file"
	}
	return *m
}

// yours marks a line that comes from the personal file (D83).
func yours(source *string) string {
	if source != nil && *source == "local" {
		return "  (yours)"
	}
	return ""
}

// printEnvironmentPlan prints the plan's environments section (D83): what
// the files' environments are on this core, and what the import creates.
func (x *adminCtx) printEnvironmentPlan(p *bundlePlanJSON) {
	w := x.stdout
	fmt.Fprintln(w)
	if len(p.Environments) == 0 {
		fmt.Fprintln(w, "ENVIRONMENTS: the files name none.")
		return
	}
	fmt.Fprintln(w, "ENVIRONMENTS the files list:")
	needs := 0
	for _, e := range p.Environments {
		name := printable(e.Label) + " (" + printable(e.ID) + ")"
		if e.Production {
			name += ", production"
		}
		src := ""
		if e.Source == "local" {
			src = "  (yours)"
		}
		var what string
		differs := ""
		switch e.Action {
		case "exists":
			what = "exists here"
			if differs = envDifferences(&e); differs != "" {
				what += "; " + differs
			}
		case "create", "created":
			what = "WILL BE CREATED here with this id, label and production flag, at the end of the list"
			if e.Action == "created" {
				what = "created"
			}
		case "needs_platform_admin":
			what = "NEEDS A PLATFORM ADMINISTRATOR: this core does not have it, and only a platform administrator may create it"
			needs++
		default:
			what = printable(e.Action)
		}
		fmt.Fprintf(w, "  %s: %s%s\n", name, what, src)
		if e.Message != nil && *e.Message != "" && differs == "" {
			fmt.Fprintf(w, "      %s\n", printable(*e.Message))
		}
	}
	if needs > 0 {
		fmt.Fprintf(w, "  The import will be refused (platform_admin_required) until a platform administrator imports it or adds %s.\n",
			plural(needs, "this environment", "these environments"))
	}
}

func (x *adminCtx) printBundlePlan(p *bundlePlanJSON) {
	w := x.stdout
	fmt.Fprintf(w, "Import of team policy %s version %d into tenant %s\n", printable(p.Bundle.Name), p.Bundle.Version, printable(p.Tenant.Name))
	if p.Bundle.Note != "" {
		fmt.Fprintf(w, "  note:     %s\n", printable(p.Bundle.Note))
	}
	fmt.Fprintf(w, "  sha256:   %s\n", printable(p.SHA256))
	if p.Local != nil {
		fmt.Fprintf(w, "  with your personal policy %s version %d (lines marked (yours); it only adds)\n", printable(p.Local.Name), p.Local.Version)
		if p.Local.Note != "" {
			fmt.Fprintf(w, "  its note: %s\n", printable(p.Local.Note))
		}
		fmt.Fprintf(w, "  its sha256: %s\n", printable(deref(p.LocalSHA256)))
	}
	if p.BaseVersion > 0 {
		fmt.Fprintf(w, "  replaces: version %d of the tenant's policy\n", p.BaseVersion)
	} else {
		fmt.Fprintln(w, "  replaces: nothing; the tenant has no policy version yet")
	}

	// The environments first: what the files' environments are here.
	x.printEnvironmentPlan(p)

	// Removals first: replace only, so the import drops them.
	nr, ne := len(p.Rules.Removed), len(p.Whitelist.Removed)
	fmt.Fprintln(w)
	if nr+ne == 0 {
		fmt.Fprintln(w, "REMOVED: nothing; every current rule and whitelist entry is in the bundle.")
	} else {
		fmt.Fprintf(w, "REMOVED: the import replaces the tenant's policy and DROPS %s and %s the bundle does not hold:\n",
			plural(nr, "rule", "rules"), plural(ne, "whitelist entry", "whitelist entries"))
		for i := range p.Rules.Removed {
			fmt.Fprintf(w, "  - rule   %s%s\n", idText(p.Rules.Removed[i].ID), bundleRuleText(&p.Rules.Removed[i]))
		}
		for i := range p.Whitelist.Removed {
			fmt.Fprintf(w, "  - entry  %s%s\n", idText(p.Whitelist.Removed[i].ID), bundleEntryText(&p.Whitelist.Removed[i]))
		}
		if p.Rules.PersonRulesRemoved > 0 {
			fmt.Fprintf(w, "  %s for one person: a bundle never holds those; add them again after the import if they are still wanted.\n",
				plural(p.Rules.PersonRulesRemoved, "removed rule is", "removed rules are"))
		}
	}

	fmt.Fprintf(w, "\nRules: %d added, %d kept\n", len(p.Rules.Added), p.Rules.Kept)
	for i := range p.Rules.Added {
		fmt.Fprintf(w, "  + rule   %s%s\n", bundleRuleText(&p.Rules.Added[i]), yours(p.Rules.Added[i].Source))
	}
	if n := len(p.Rules.ApprovalKept); n > 0 {
		// D153: bundles never carry approval rules, so an import keeps them.
		fmt.Fprintf(w, "Approval rules: %d kept (approval rules are not managed by bundles)\n", n)
		for i := range p.Rules.ApprovalKept {
			fmt.Fprintf(w, "  = rule   %s%s  (kept: approval rules are not managed by bundles)\n", idText(p.Rules.ApprovalKept[i].ID), bundleRuleText(&p.Rules.ApprovalKept[i]))
		}
	}
	fmt.Fprintf(w, "Whitelist entries: %d added, %d kept\n", len(p.Whitelist.Added), p.Whitelist.Kept)
	for i := range p.Whitelist.Added {
		fmt.Fprintf(w, "  + entry  %s%s\n", bundleEntryText(&p.Whitelist.Added[i]), yours(p.Whitelist.Added[i].Source))
	}
	if n := len(p.Whitelist.WriteKept); n > 0 {
		// D146: bundles never carry write entries, so an import keeps them.
		fmt.Fprintf(w, "Write whitelist entries: %d kept (write entries are not managed by bundles)\n", n)
		for i := range p.Whitelist.WriteKept {
			fmt.Fprintf(w, "  = entry  %s%s  (kept: write entries are not managed by bundles)\n", idText(p.Whitelist.WriteKept[i].ID), bundleEntryText(&p.Whitelist.WriteKept[i]))
		}
	}
	if n := len(p.Rules.Skipped) + len(p.Whitelist.Skipped); n > 0 {
		fmt.Fprintf(w, "Skipped from your personal file: %s already in the team file (left out, not refused):\n", plural(n, "line is", "lines are"))
		for i := range p.Rules.Skipped {
			fmt.Fprintf(w, "  = rule   %s  (%s)\n", bundleRuleText(&p.Rules.Skipped[i]), printable(skipWhy(p.Rules.Skipped[i].Message)))
		}
		for i := range p.Whitelist.Skipped {
			fmt.Fprintf(w, "  = entry  %s  (%s)\n", bundleEntryText(&p.Whitelist.Skipped[i]), printable(skipWhy(p.Whitelist.Skipped[i].Message)))
		}
	}

	if len(p.Profiles) > 0 {
		fmt.Fprintln(w, "\nProfiles:")
		for _, pr := range p.Profiles {
			line := fmt.Sprintf("  %-7s %s (%s)", printable(pr.Action), printable(pr.Name), printable(pr.Status))
			if pr.Description != "" {
				line += ": " + printable(pr.Description)
			}
			if pr.Source == "local" {
				line += "  (yours)"
			}
			fmt.Fprintln(w, line)
			for _, d := range pr.Differences {
				fmt.Fprintf(w, "          %s\n", printable(d))
			}
		}
	}

	var enable, already, refused, skipped []string
	for _, c := range p.Commands {
		name := printable(c.PackID + " " + c.Path)
		if c.Source == "local" && c.Action != "skipped" {
			name += "  (yours)"
		}
		switch c.Action {
		case "skipped":
			skipped = append(skipped, fmt.Sprintf("%s (%s)", name, printable(skipWhy(c.Message))))
		case "enable", "enabled":
			enable = append(enable, name)
		case "already_enabled":
			already = append(already, name)
		default:
			refused = append(refused, fmt.Sprintf("%s: %s (%s)", name, printable(deref(c.Message)), printable(deref(c.Code))))
		}
	}
	printList := func(title string, items []string) {
		if len(items) == 0 {
			return
		}
		fmt.Fprintf(w, "%s\n", title)
		for _, it := range items {
			fmt.Fprintf(w, "  %s\n", it)
		}
	}
	fmt.Fprintln(w)
	if len(p.Commands) == 0 {
		fmt.Fprintln(w, "Commands: the bundle enables none.")
	}
	printList("Commands to enable:", enable)
	printList("Commands already enabled:", already)
	printList("Commands REFUSED (they stay off; the rest of the import goes ahead):", refused)
	printList("Commands skipped from your personal file:", skipped)
	var left []string
	for _, c := range p.CommandsLeftEnabled {
		left = append(left, printable(c.Pack+" "+c.Path))
	}
	printList("Commands left enabled (enabled here, not in the bundle; an import switches no command off):", left)

	if len(p.ConnectionsWanted) > 0 {
		fmt.Fprintln(w, "\nConnections the bundle wants (an import creates none):")
		for _, c := range p.ConnectionsWanted {
			fmt.Fprintf(w, "  %s  pack %s  env %s  %s\n", printable(c.Name), printable(c.PackID), printable(envText(c.Environment)), printable(c.State))
			if c.Note != "" {
				fmt.Fprintf(w, "      note: %s\n", printable(c.Note))
			}
			if c.Message != nil && *c.Message != "" {
				fmt.Fprintf(w, "      %s\n", printable(*c.Message))
			}
			if c.State == "missing" {
				fmt.Fprintf(w, "      add it with: %s\n", connectLine(c.PackID, c.Name, c.Environment))
			}
		}
	}

	var packs []string
	for _, pk := range p.Packs {
		switch pk.State {
		case "same":
		case "missing":
			packs = append(packs, fmt.Sprintf("%s: not loaded here; its rules and commands cannot apply", printable(pk.PackID)))
		default:
			packs = append(packs, fmt.Sprintf("%s: %s (bundle %s, here %s)", printable(pk.PackID), printable(pk.State), printable(pk.Bundle), printable(deref(pk.Local))))
		}
	}
	if len(packs) > 0 {
		fmt.Fprintln(w)
		printList("Packs that differ from the exporting core's:", packs)
	}

	if len(p.Warnings) > 0 {
		fmt.Fprintln(w, "\nWarnings:")
		for _, wn := range p.Warnings {
			place := "rules"
			if wn.Source == "local" {
				place = "local: rules"
			}
			fmt.Fprintf(w, "  %s[%d]: %s (%s)\n", place, wn.Rule, printable(wn.Message), printable(wn.Code))
		}
	}
}

func (x *adminCtx) printBundleImport(r *bundleImportJSON) {
	w := x.stdout
	p := &r.Plan
	number := "?"
	if r.Policy.Version != nil {
		number = strconv.Itoa(r.Policy.Version.Number)
	}
	fmt.Fprintf(w, "\nImported team policy %s version %d into tenant %s: its policy is now at version %s.\n",
		printable(p.Bundle.Name), p.Bundle.Version, printable(p.Tenant.Name), number)
	var created, enabled, refused []string
	for _, pr := range p.Profiles {
		if pr.Action == "create" {
			created = append(created, printable(pr.Name))
		}
	}
	for _, c := range p.Commands {
		name := printable(c.PackID + " " + c.Path)
		switch c.Action {
		case "enabled":
			enabled = append(enabled, name)
		case "refused":
			refused = append(refused, fmt.Sprintf("%s (%s)", name, printable(deref(c.Code))))
		}
	}
	none := func(items []string) string {
		if len(items) == 0 {
			return "none"
		}
		return strings.Join(items, ", ")
	}
	var envs []string
	for _, e := range p.Environments {
		if e.Action == "created" || e.Action == "create" {
			envs = append(envs, printable(e.Label)+" ("+printable(e.ID)+")")
		}
	}
	fmt.Fprintf(w, "  environments created: %s\n  profiles created: %s\n  commands enabled: %s\n  commands refused: %s\n", none(envs), none(created), none(enabled), none(refused))
	var missing []string
	for _, c := range p.ConnectionsWanted {
		if c.State == "missing" {
			missing = append(missing, connectLine(c.PackID, c.Name, c.Environment))
		}
	}
	if len(missing) > 0 {
		fmt.Fprintln(w, "Connections still to add, each with your own host and secret:")
		for _, m := range missing {
			fmt.Fprintf(w, "  %s\n", m)
		}
	}
	if p.BaseVersion > 0 {
		fmt.Fprintf(w, "To make the previous policy current again: tg admin policy rollback %d --reason \"...\" (profiles created and commands enabled stay)\n", p.BaseVersion)
	}
}
