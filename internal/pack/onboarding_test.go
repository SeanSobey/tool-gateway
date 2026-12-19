package pack_test

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/pack"
)

// copyPack copies the shipped pack id into a temporary folder and applies
// each edit (old, new pairs, each old found exactly once in its file).
func copyPack(t *testing.T, id string, edits []edit) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), id)
	if err := os.CopyFS(dir, os.DirFS(filepath.Join("..", "..", "packs", id))); err != nil {
		t.Fatal(err)
	}
	for _, e := range edits {
		file := e.file
		if file == "" {
			file = "pack.yaml"
		}
		full := filepath.Join(dir, filepath.FromSlash(file))
		data, err := os.ReadFile(full)
		if err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(string(data), e.old); n != 1 {
			t.Fatalf("%s/%s holds %q %d times, want once", id, file, e.old, n)
		}
		if err := os.WriteFile(full, []byte(strings.Replace(string(data), e.old, e.new, 1)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

type edit struct{ file, old, new string }

// TestShippedOnboarding: every shipped pack carries an onboarding block that
// loads, with the shape each backend needs (D71), except the SQL packs
// (sqlcmd and psql), which have none: their one command must name a
// database, which onboarding's verify read cannot fill. consul's (D126,
// D131) offers its token as optional.
func TestShippedOnboarding(t *testing.T) {
	packs, err := pack.LoadDir("../../packs")
	if err != nil {
		t.Fatal(err)
	}
	if len(packs) != 9 {
		t.Fatalf("%d packs, want 9", len(packs))
	}
	for _, p := range packs {
		o := p.Onboarding
		if p.ID == "sqlcmd" || p.ID == "psql" {
			if o != nil {
				t.Errorf("%s: an onboarding block, whose verify read could not name a database", p.ID)
			}
			continue
		}
		if o == nil {
			t.Errorf("%s: no onboarding block", p.ID)
			continue
		}
		if o.Verify == nil || len(o.DefaultReads) == 0 || o.CredentialHelp.Local == nil {
			t.Errorf("%s: verify, default_reads or local help missing", p.ID)
		}
		if (o.CredentialHelp.Docker == nil) != (p.ID == "m365") {
			t.Errorf("%s: docker help %v; only m365 (not in a container) has none", p.ID, o.CredentialHelp.Docker)
		}
		if (o.HostImport != nil) != (p.ID == "sf") {
			t.Errorf("%s: host_import %v; only sf has one", p.ID, o.HostImport)
		}
		// Every shipped pack shows an example host, an invented one.
		if !strings.HasSuffix(o.HostExample, ".example.test") {
			t.Errorf("%s: host_example %q is not an invented *.example.test host", p.ID, o.HostExample)
		}
	}
	for _, p := range packs {
		switch p.ID {
		case "glab":
			req, _, _ := p.CredentialTakes(pack.ModeLocal)
			dreq, _, _ := p.CredentialTakes(pack.ModeDocker)
			if len(req) != 0 || strings.Join(dreq, ",") != "GITLAB_TOKEN" {
				t.Errorf("glab takes %v locally and %v in docker mode", req, dreq)
			}
		case "twg":
			dreq, opt, _ := p.CredentialTakes(pack.ModeDocker)
			if strings.Join(dreq, ",") != "TWG_TOKEN" || strings.Join(opt, ",") != "TWG_USER" {
				t.Errorf("twg takes %v and optionally %v in docker mode", dreq, opt)
			}
		case "sf":
			if hi := p.Onboarding.HostImport; hi.Variable != "SFDX_AUTH_URL" || hi.Value != "result.sfdxAuthUrl" || hi.Answers["org"] != "result.username" {
				t.Errorf("sf host_import: %+v", hi)
			}
		case "m365":
			if req, _, _ := p.CredentialTakes(pack.ModeDocker); len(req) != 0 {
				t.Errorf("m365 takes %v in docker mode", req)
			}
		case "consul":
			// D126, D131: the token is optional in both modes, and the
			// verify read names no datacenter, on the connection's host.
			for _, m := range []string{pack.ModeLocal, pack.ModeDocker} {
				req, opt, _ := p.CredentialTakes(m)
				if len(req) != 0 || strings.Join(opt, ",") != "CONSUL_HTTP_TOKEN" {
					t.Errorf("consul takes %v and optionally %v in mode %s", req, opt, m)
				}
			}
			if !p.RequiresNoCredential() || p.Connection.Host.Target != "server" || p.Connection.Host.Env != "" {
				t.Errorf("consul: requires no credential %t, host %+v", p.RequiresNoCredential(), p.Connection.Host)
			}
			if o := p.Onboarding; o.Verify.Command != "catalog datacenters" || len(o.Verify.Args) != 0 ||
				strings.Join(o.DefaultReads, ",") != "catalog datacenters,catalog nodes,catalog services,members" || len(o.TargetsFrom) != 0 {
				t.Errorf("consul onboarding: verify %+v, reads %v, targets_from %v", o.Verify, o.DefaultReads, o.TargetsFrom)
			}
		}
	}
}

// TestOnboardingRefused: the loader refuses an onboarding block that names a
// write or a credential-printing command, runs a shell or anything but the
// pack's own read on the host, holds an unknown placeholder, links over
// http, or asks for a variable the pack does not take; and the other
// checks of docs/pack-format.md section 12.
func TestOnboardingRefused(t *testing.T) {
	for _, tc := range []struct {
		name, pack string
		edits      []edit
		want       []string
	}{
		// Hostile cases the brief names.
		// mr create's result block names mr list to check with, which must
		// be a read: it names mr view instead here, so only the onboarding
		// block is wrong.
		{"a write command as verify", "glab",
			[]edit{{"grammar/1.x.yaml", "  - path: mr list\n    summary: List merge requests in a project or group.\n    operation: read", "  - path: mr list\n    summary: List merge requests in a project or group.\n    operation: write"},
				{"grammar/1.x.yaml", "      check_with: mr list\n", "      check_with: mr view\n"}},
			[]string{"onboarding.verify.command", `"mr list" is a write command; onboarding names reads only`, "onboarding.default_reads[0]"}},
		{"a credential-printing verify (B5)", "sf",
			[]edit{{"", "    command: sobject list\n    args: [--json]", "    command: org display\n    args: [--json]"}, {"", "    - apex list log\n", "    - apex list log\n    - org display\n"}},
			[]string{"onboarding.verify.command", `"org display" prints a credential in its normal output (threat B5)`, "onboarding.default_reads[5]"}},
		{"a shell in host_import", "sf",
			[]edit{{"", `args: [org, display, --verbose, --json, --target-org, "<org>"]`, `args: [cmd.exe, /c, "sf org display --verbose"]`}},
			[]string{"onboarding.host_import.args", "must start with the words of a read command"}},
		{"a program of its own in host_import", "sf",
			[]edit{{"", "    variable: SFDX_AUTH_URL\n", "    variable: SFDX_AUTH_URL\n    program: /bin/sh\n"}},
			[]string{"onboarding.host_import.program", "unknown field"}},
		{"a shell command as an import argument", "sf",
			[]edit{{"", `--target-org, "<org>"]`, `--target-org, "<org>", "; rm -rf ~"]`}},
			[]string{"onboarding.host_import.args", `"org display" takes at most 0 arguments, found 1`}},
		{"an unknown placeholder in a link", "glab",
			[]edit{{"", "?name=tg&scopes=read_api", "?name=tg&scopes=read_api&token=<token>"}},
			[]string{"onboarding.credential_help.docker.link", "<token> is not a placeholder a link may hold"}},
		{"an unknown placeholder in host_import", "sf",
			[]edit{{"", `"<org>"]`, `"<user>"]`}},
			[]string{"onboarding.host_import.args[5]", `"<user>": the one placeholder allowed`}},
		{"an http link", "glab",
			[]edit{{"", `link: "https://<host>/-/`, `link: "http://<host>/-/`}},
			[]string{"onboarding.credential_help.docker.link", `must be an https link, found "http"`}},
		{"a variable the pack does not take", "glab",
			[]edit{{"", "      prompt: Your GitLab personal access token (scope read_api)\n", "      prompt: Your GitLab personal access token (scope read_api)\n    - name: GITLAB_HOST\n      prompt: The host\n"}},
			[]string{"onboarding.variables[1].name", "pack glab does not take GITLAB_HOST"}},

		// The example host: a host name only.
		{"an example host with a scheme", "glab",
			[]edit{{"", "host_example: gitlab.example.test", "host_example: https://gitlab.example.test"}},
			[]string{"onboarding.host_example", `"https://gitlab.example.test" is not a host name`}},
		{"an example host with a path", "glab",
			[]edit{{"", "host_example: gitlab.example.test", "host_example: gitlab.example.test/-/tokens"}},
			[]string{"onboarding.host_example", "is not a host name"}},
		{"an example host with a port", "glab",
			[]edit{{"", "host_example: gitlab.example.test", `host_example: "gitlab.example.test:8443"`}},
			[]string{"onboarding.host_example", "is not a host name"}},
		{"an example host with a user name", "glab",
			[]edit{{"", "host_example: gitlab.example.test", `host_example: "me@gitlab.example.test"`}},
			[]string{"onboarding.host_example", "is not a host name"}},
		{"an example host with a space and markup", "glab",
			[]edit{{"", "host_example: gitlab.example.test", `host_example: "gitlab.example.test <script>"`}},
			[]string{"onboarding.host_example", "is not a host name"}},
		{"an example host with a control character", "glab",
			[]edit{{"", "host_example: gitlab.example.test", `host_example: "gitlab.example.test\e[2J"`}},
			[]string{"onboarding.host_example", "is not a host name"}},
		{"an example host of one label", "glab",
			[]edit{{"", "host_example: gitlab.example.test", "host_example: gitlab"}},
			[]string{"onboarding.host_example", "is not a host name"}},
		{"an example host in capitals", "glab",
			[]edit{{"", "host_example: gitlab.example.test", "host_example: GITLAB.example.test"}},
			[]string{"onboarding.host_example", "is not a host name"}},

		// Links.
		{"a link with a user name", "glab",
			[]edit{{"", `link: "https://<host>/-/`, `link: "https://me:pw@<host>/-/`}},
			[]string{"may not carry a user name or password"}},
		{"a link with a space", "gcx",
			[]edit{{"", `link: "https://<host>/org/serviceaccounts"`, `link: "https://<host>/org/service accounts"`}},
			[]string{"onboarding.credential_help.local.link", "no spaces"}},

		// Variables.
		{"a missing prompt", "glab",
			[]edit{{"", "  variables:\n    - name: GITLAB_TOKEN\n      prompt: Your GitLab personal access token (scope read_api)\n", ""}},
			[]string{"onboarding.variables", "lacks a prompt for GITLAB_TOKEN, which a connection of pack glab needs in docker mode"}},
		{"a variable in the wrong case", "glab",
			[]edit{{"", "    - name: GITLAB_TOKEN\n", "    - name: gitlab_token\n"}},
			[]string{"does not take gitlab_token", "lacks a prompt for GITLAB_TOKEN"}},
		{"a variable listed twice", "gcx",
			[]edit{{"", "      prompt: The Grafana service-account token (Viewer role)\n", "      prompt: The Grafana service-account token (Viewer role)\n    - name: GRAFANA_TOKEN\n      prompt: again\n"}},
			[]string{"onboarding.variables[3]", "GRAFANA_TOKEN is listed twice"}},
		{"a choice too few", "gcx",
			[]edit{{"", "    - Grafana service-account token\n", ""}},
			[]string{"onboarding.choices", "2 sets, found 1 labels"}},
		{"choices without sets", "glab",
			[]edit{{"", "  verify:\n", "  choices: [one, two]\n  verify:\n"}},
			[]string{"onboarding.choices", "does not have"}},
		{"a prompt over two lines", "glab",
			[]edit{{"", "      prompt: Your GitLab personal access token (scope read_api)\n", "      prompt: \"Your token\\nand more\"\n"}},
			[]string{"onboarding.variables[0].prompt", "one line"}},

		// Modes.
		{"docker help for a pack a container cannot run", "m365",
			[]edit{{"", "        signs in or out itself.\n", "        signs in or out itself.\n    docker:\n      text: A token\n"}},
			[]string{"onboarding.credential_help.docker", "not available in a container"}},
		{"no docker help", "glab",
			[]edit{{"", "    docker:\n      text: >-\n        A GitLab personal", "    dockr:\n      text: >-\n        A GitLab personal"}},
			[]string{"onboarding.credential_help.dockr", "unknown field"}},
		{"an unknown field", "glab",
			[]edit{{"", "  verify:\n", "  script: run.sh\n  verify:\n"}},
			[]string{"onboarding.script", "unknown field"}},

		// verify.
		{"no verify", "glab",
			[]edit{{"", "  verify:\n    command: mr list\n    args: [--per-page, \"1\", --output, json]\n", ""}},
			[]string{"onboarding.verify", "is required"}},
		{"verify not enabled", "glab",
			[]edit{{"", glabDefaultReads, "default_reads: [mr view, ci status, repo view, repo list, ci list, ci get, mr approvers, release list, label list]"}},
			[]string{"onboarding.verify.command", `"mr list" is not in onboarding.default_reads`}},
		{"a command that is not in the grammar", "glab",
			[]edit{{"", "    command: mr list\n", "    command: api user\n"}},
			[]string{"onboarding.verify.command", `"api user" is not a command of grammar/1.x.yaml`}},
		{"verify names its target", "glab",
			[]edit{{"", `args: [--per-page, "1", --output, json]`, `args: [--repo, group/project]`}},
			[]string{"onboarding.verify.args[0]", "names the command's target, which the core fills"}},
		{"a placeholder in verify", "glab",
			[]edit{{"", `args: [--per-page, "1", --output, json]`, `args: [--search, "<repository>"]`}},
			[]string{"onboarding.verify.args[1]", "no placeholder is allowed here"}},
		{"a forbidden flag in verify", "glab",
			[]edit{{"", "    command: mr list\n    args: [--per-page, \"1\", --output, json]", "    command: ci status\n    args: [--live]"}},
			[]string{"onboarding.verify.args[0]", `"--live" is forbidden on "ci status"`}},
		{"an unknown flag in verify", "glab",
			[]edit{{"", `args: [--per-page, "1", --output, json]`, `args: [--per-page, "1", --exec, "x"]`}},
			[]string{"onboarding.verify.args[2]", `"--exec" is not a flag of "mr list"`}},
		{"a value out of range", "glab",
			[]edit{{"", `args: [--per-page, "1", --output, json]`, `args: [--per-page, "1000", --output, yaml]`}},
			[]string{"onboarding.verify.args[1]", "out of the flag's range", "onboarding.verify.args[3]", `"yaml" is not one of text, json`}},
		{"a flag=value form", "glab",
			[]edit{{"", `args: [--per-page, "1", --output, json]`, `args: [--per-page=1]`}},
			[]string{"onboarding.verify.args[0]", "give a flag's value as the next argument"}},
		{"a value like a flag", "glab",
			[]edit{{"", `args: [--per-page, "1", --output, json]`, `args: [--search, --all]`}},
			[]string{"onboarding.verify.args[1]", "may not start with a dash"}},
		{"a required flag missing", "m365",
			[]edit{{"", "    command: teams team list\n    args: [--joined, --output, json]\n  # teams", "    command: teams team list\n    args: [--output, json]\n  # teams"}},
			[]string{"onboarding.verify.args", `lacks --joined, which "teams team list" requires`}},
		{"a required secondary target", "twg",
			[]edit{{"", "    command: jira workitem search\n    args: [tg, --limit, \"1\", --output, json]", "    command: confluence content list"}},
			[]string{"onboarding.verify.command", `"confluence content list" must name a space`}},
		{"an @ value where the backend reads files", "rd",
			[]edit{{"", "    command: projects list\n  targets_from:", "    command: projects list\n    args: [--outformat, \"@args.txt\"]\n  targets_from:"}},
			[]string{"onboarding.verify.args[1]", "at_files"}},
		{"a positional beside a target argument", "gcx",
			[]edit{{"", "    command: datasources list\n    args: [--output, json]\n  targets_from:", "    command: datasources get\n    args: [prometheus]\n  targets_from:"}},
			[]string{"onboarding.verify.args", "takes its target as an argument"}},

		// default_reads.
		{"no default reads", "glab",
			[]edit{{"", glabDefaultReads, "default_reads: []"}},
			[]string{"onboarding.default_reads", "at least one is required"}},
		{"a default read twice", "glab",
			[]edit{{"", glabDefaultReads, "default_reads: [mr list, mr view, mr list]"}},
			[]string{"onboarding.default_reads[2]", "listed twice"}},

		// targets_from.
		{"an unknown kind", "gcx",
			[]edit{{"", "    - kind: datasource\n", "    - kind: dashboard\n"}},
			[]string{"onboarding.targets_from[0].kind", `"dashboard" is not a target kind`}},
		{"the connection's host as a choice", "twg",
			[]edit{{"", "  default_reads:\n", "  targets_from:\n    - {kind: site, command: jira workitem search, args: [x], items: $, value: site}\n  default_reads:\n"}},
			[]string{"onboarding.targets_from[0].kind", "is the connection's host"}},
		{"a malformed JSON path", "gcx",
			[]edit{{"", "      value: uid\n", "      value: uid[0]\n"}},
			[]string{"onboarding.targets_from[0].value", "is not a JSON path"}},
		{"a list that needs a kind not yet chosen", "m365",
			[]edit{{"", "    - kind: team\n      command: teams team list\n      args: [--joined, --output, json]\n      items: $\n      value: id\n      label: displayName\n", ""}},
			[]string{"onboarding.targets_from[0].command", "needs a team, which is neither the connection's host nor a kind listed earlier"}},
		{"a list of its own kind", "m365",
			[]edit{{"", "    - kind: team\n      command: teams team list\n", "    - kind: team\n      command: teams channel list\n"}, {"", "      args: [--joined, --output, json]\n      items: $", "      args: [--output, json]\n      items: $"}},
			[]string{"onboarding.targets_from[0].command", `"teams channel list" needs a team itself`}},

		// host_import.
		{"a literal target in host_import", "sf",
			[]edit{{"", `"<org>"]`, `dev.user@example.test]`}},
			[]string{"onboarding.host_import.args[5]", "give the placeholder <org>"}},
		{"host_import without its target", "sf",
			[]edit{{"", `args: [org, display, --verbose, --json, --target-org, "<org>"]`, `args: [org, display, --verbose, --json]`}},
			[]string{"onboarding.host_import.args", "names no org"}},
		{"host_import of a variable not asked for", "sf",
			[]edit{{"", "    variable: SFDX_AUTH_URL\n", "    variable: SF_ACCESS_TOKEN\n"}},
			[]string{"onboarding.host_import.variable", "is not one of onboarding.variables' names"}},
		{"host_import answers for an unknown kind", "sf",
			[]edit{{"", "      org: result.username\n", "      user: result.username\n"}},
			[]string{"onboarding.host_import.answers.user", "not a target kind"}},
		{"host_import without a value path", "sf",
			[]edit{{"", "    value: result.sfdxAuthUrl\n", ""}},
			[]string{"onboarding.host_import.value", "is required"}},
		{"host_import of a write", "sf",
			[]edit{{"grammar/2.x.yaml", "  - path: org display\n    summary: Show an org's details.\n    operation: read", "  - path: org display\n    summary: Show an org's details.\n    operation: write"}},
			[]string{"onboarding.host_import.args", `"org display" is a write command`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := copyPack(t, tc.pack, tc.edits)
			_, err := pack.Load(dir)
			if err == nil {
				t.Fatal("loaded; expected a refusal")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error does not mention %q:\n%v", w, err)
				}
			}
		})
	}
}

// glabDefaultReads is the glab pack's default_reads line, as the edits above
// find it (D156 added mr approvers, release list and label list).
const glabDefaultReads = "default_reads: [mr list, mr view, ci status, repo view, repo list, ci list, ci get, mr approvers, release list, label list]"

// addDefaultRead adds name to the default_reads of the pack.yaml in dir,
// whether the list is written in flow or block style.
func addDefaultRead(t *testing.T, dir, name string) {
	t.Helper()
	file := filepath.Join(dir, "pack.yaml")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	i := strings.Index(text, "\n  default_reads:")
	if i < 0 {
		t.Fatalf("%s has no default_reads", file)
	}
	end := strings.Index(text[i+1:], "\n") + i + 1
	line := text[i+1 : end]
	if strings.Contains(line, "[") {
		line = strings.TrimSuffix(line, "]") + ", " + name + "]"
	} else {
		line += "\n    - " + name
	}
	if err := os.WriteFile(file, []byte(text[:i+1]+line+text[end:]), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestOnboardingNamesSafeReadsOnly (threats C15 and C17),
// driven from the loaded packs: every command a shipped pack's onboarding
// block names (verify, each targets_from read, every default read) is, in
// every grammar of the pack, a read that never prints a credential and never
// reads the caller's working folder. A copy of the pack whose default_reads
// also names a command of its grammar that is not such a read (each such
// command, up to five per pack: sf's credential-printing reads) does not
// load; for a pack whose grammars hold only such reads (the others), the copy turns its first default read into a write. So
// applying onboarding can only ever enable reads (the core's
// TestOnboardingEnablesOnlySafeReads checks the apply itself).
func TestOnboardingNamesSafeReadsOnly(t *testing.T) {
	packs, err := pack.LoadDir("../../packs")
	if err != nil {
		t.Fatal(err)
	}
	safe := func(c *pack.Command) bool {
		return c != nil && c.Operation == "read" && !c.ExposesCredentials && !c.NeedsLocalFiles
	}
	checked := 0
	for _, p := range packs {
		o := p.Onboarding
		if o == nil {
			continue
		}
		checked++
		named := append([]string{o.Verify.Command}, o.DefaultReads...)
		for _, tf := range o.TargetsFrom {
			named = append(named, tf.Command)
		}
		var unsafe []string
		for _, ref := range p.Grammars {
			for _, name := range named {
				if c := ref.Grammar.FindCommand(name); !safe(c) {
					t.Errorf("%s: onboarding names %q, which in %s is not a read it may enable: %+v", p.ID, name, ref.File, c)
				}
			}
			for _, c := range ref.Grammar.Commands {
				if !safe(c) && !slices.Contains(unsafe, c.Path) && len(unsafe) < 5 {
					unsafe = append(unsafe, c.Path)
				}
			}
		}

		// Hostile copies: a default read that is not a safe read.
		for _, name := range unsafe {
			t.Run(p.ID+" "+name, func(t *testing.T) {
				dir := copyPack(t, p.ID, nil)
				addDefaultRead(t, dir, name)
				_, err := pack.Load(dir)
				if err == nil {
					t.Fatalf("a copy of %s whose default_reads names %q loaded", p.ID, name)
				}
				if !strings.Contains(err.Error(), "onboarding.default_reads[") || !strings.Contains(err.Error(), strconv.Quote(name)) {
					t.Errorf("the error does not refuse the default read %q:\n%v", name, err)
				}
			})
		}
		if len(unsafe) == 0 {
			t.Run(p.ID+" a default read made a write", func(t *testing.T) {
				name := o.DefaultReads[0]
				dir := copyPack(t, p.ID, nil)
				file := filepath.Join(dir, filepath.FromSlash(p.Grammars[0].File))
				data, err := os.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
				text := string(data)
				at := strings.Index(text, "  - path: "+name+"\n")
				op := strings.Index(text[at+1:], "    operation: read\n")
				if at < 0 || op < 0 {
					t.Fatalf("%s has no command %q with operation: read", p.Grammars[0].File, name)
				}
				op += at + 1
				text = text[:op] + "    operation: write\n" + text[op+len("    operation: read\n"):]
				if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
				_, err = pack.Load(dir)
				if err == nil || !strings.Contains(err.Error(), strconv.Quote(name)+" is a write command; onboarding names reads only") {
					t.Errorf("a copy whose default read %q is a write: %v", name, err)
				}
			})
		}
	}
	if checked != 7 {
		t.Errorf("%d shipped packs with an onboarding block, want 7", checked)
	}
}

// TestOnboardingAccepted: forms the format allows load.
func TestOnboardingAccepted(t *testing.T) {
	for _, tc := range []struct {
		name, pack string
		edits      []edit
	}{
		{"no block at all", "glab", nil},
		{"an optional variable", "twg", []edit{{"", "      prompt: Your TWG app token\n", "      prompt: Your TWG app token\n    - name: TWG_USER\n      prompt: Your Atlassian account's email (classic token only)\n"}}},
		{"a target taken as an argument", "glab", []edit{{"", "    command: mr list\n    args: [--per-page, \"1\", --output, json]", "    command: repo view\n    args: [--output, json]"}}},
		{"a short flag", "glab", []edit{{"", `args: [--per-page, "1", --output, json]`, `args: [-P, "1", -F, json]`}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := copyPack(t, tc.pack, tc.edits)
			if tc.name == "no block at all" {
				// Cut the block: everything from its comment to the end.
				full := filepath.Join(dir, "pack.yaml")
				data, err := os.ReadFile(full)
				if err != nil {
					t.Fatal(err)
				}
				i := strings.Index(string(data), "\n# Guided set-up")
				if i < 0 {
					t.Fatal("no onboarding comment")
				}
				if err := os.WriteFile(full, data[:i+1], 0o600); err != nil {
					t.Fatal(err)
				}
			}
			p, err := pack.Load(dir)
			if err != nil {
				t.Fatalf("load: %v", err)
			}
			if (p.Onboarding == nil) != (tc.name == "no block at all") {
				t.Errorf("onboarding: %+v", p.Onboarding)
			}
		})
	}
}
