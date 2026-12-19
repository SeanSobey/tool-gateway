# tg: an AI tool gateway

**`tg` lets AI agents use your engineering tools through native-shaped commands that are
parsed, checked against policy and logged, without handing them the tools' credentials.**

AI coding agents are most useful when they can reach the systems engineers work in:
GitLab, Salesforce, Jira and Confluence, Grafana, Rundeck, Teams, SQL Server, PostgreSQL,
Consul. The usual way to give them that reach is to hand them each system's CLI and a token.
The agent then has every right the token has, can run any command the CLI offers, and
leaves no record of what it did.

`tg` sits in between. The agent types the command it already knows, with `tg` in front:

```sh
tg glab mr list --repo group/project
```

`tg` parses the arguments against a grammar it holds for that tool, refuses anything the
grammar does not know, checks policy, the target whitelist, scopes and limits, then runs the
real backend (a vendor CLI or an MCP server) with an argument list it rebuilt itself, never
through a shell. Backend credentials stay with the gateway and the backend; the agent never
handles them. Every request, allowed or refused, is logged.

```mermaid
flowchart LR
    agent["AI agent<br/>(shell or MCP client)"] -->|"tg glab mr list ..."| client["tg client"]
    client -->|"loopback HTTP + token"| core
    subgraph core["tg core"]
        direction TB
        parse["parse against<br/>the pack's grammar"] --> policy["policy, whitelist,<br/>scope, limits"] --> cred["connection and<br/>credential"]
    end
    cred -->|"rebuilt argument list,<br/>clean environment"| cli["vendor CLI<br/>glab, sf, twg, gcx, rd, m365,<br/>sqlcmd, psql, consul"]
    cred -->|"tools/call"| mcp["MCP server<br/>(a pack you add)"]
    core --> db[("SQLite: policy,<br/>executions, audit trail")]
    admin["admin UI<br/>(tg ui) and tg admin"] -->|"admin API"| core
```

## Status

Early. **Two modes work end to end.** Local mode: one binary, a core that the client starts
on demand on the same machine. Local Docker mode: the same core in a container on your own
machine, with the client on the host talking to it over HTTPS. Both have packs for nine
systems (reads, and one write so far), policy in a database and the admin UI. It has been built and tested on
Windows. The code builds for Linux, and its tests also run there, in a container with no
network.

The admin UI ships a generic brand; a deployment can serve its own from a brand folder
(`ui.brand_dir` in `config.yaml`; [`docs/guide.md`](docs/guide.md), "Configuration").

Not done yet:

- **Writes are new and few.** A write is denied by default (D146 to D149): it needs the
  pack's write switch in `config.yaml`, an exact allow rule at every policy layer and a write
  whitelist entry for its target, and it runs in local mode only (a core in a container
  refuses it). One shipped command writes so far, `glab mr create`. Approvals are built (an
  `approval` rule makes the command exit 125 until a person runs `tg approve` in their own
  terminal), and so is file transfer for writes (the client reads and writes the files; the
  core sees only placeholders). The twg write commands that use them are being built.
- **The isolated-auth modes (a locked-down container, then hosted) are designed, not
  built**: a core as a shared service, a remote client over HTTPS, a separate OS user or
  container per backend, PostgreSQL, single sign-on.
- **Both local modes are a guard-rail, not a security boundary.** The agent runs as the same
  user as the core (or can run `docker`), and could read its token, edit its database or run
  the backend directly. In both modes the core is one unit of compromise: a malicious
  backend runs as the core's own user and can read every connection's secret and the
  database ([`docs/threat-model.md`](docs/threat-model.md), D88). Only the isolated-auth
  modes are meant to be a boundary.
- **`tg mcp` serves only the gateway's own reads** (who the caller is, the catalog, a
  simulator, history, policy, whitelist and scope). An MCP tool that runs a backend command
  is not built; agents run commands through the `tg` CLI.
- **Free-form queries** (SOQL, JQL, CQL, PromQL, LogQL, SQL) are passed on
  as one permission, bounded by the target whitelist and the backend login. The gateway does
  not look inside them.
- **No OS credential store on Linux** yet: a pack that needs a secret there reads it from
  an env file.
- **Each pack covers a handful of read commands**, and grammars are reviewed by hand.

## Features

- **Native-shaped commands.** `tg <tool> <args>` takes the vendor tool's own arguments and
  returns its output and exit code. Gateway messages go to standard error with a `tg:` prefix.
- **Grammars as an allow-list.** Unknown commands and flags, flag tricks and values that
  would pick another host, org or config file are refused before anything runs.
- **Help and search from the grammar**, showing only what the caller may use
  (`tg glab --help`, `tg catalog search "merge request"`). They never start the backend.
- **Layered policy** in a database: a platform ceiling, a tenant policy and optional
  profiles, each versioned with author and reason, with rollback and a simulator
  (`tg admin policy test`, `tg simulate`).
- **Target whitelists**, per environment where the system has them: repositories, Salesforce
  orgs, Atlassian sites with Jira projects and Confluence spaces, Grafana datasources,
  Rundeck projects, Teams teams, database servers and databases, Consul servers.
- **Argument constraints and limits** on rules: allowed values, bounds, forbidden and fixed
  flags; rate, concurrency, time and output size.
- **Subagent scopes**: a parent agent hands a subagent a token for fewer commands and
  targets, with an expiry and a call budget, that can be revoked with everything made from it.
- **Tenants** (teams, departments, individuals), each with its own connections, policy and
  log; connections pin a backend version.
- **Records**: every request is a row naming the rule and whitelist entry that decided it;
  changes go to a hash-chained audit trail (`tg admin audit verify`).
- **Admin UI** in the browser, opened by `tg ui` with a sign-in link that works once.

  ![The admin UI's home page](docs/images/admin-ui-home.png)

  The home page, the Dashboard, on a demo core with the fake backend: tiles for commands
  discovered, enabled for the tenant and awaiting review, executions in 24 hours and gateway
  time, then an executions-per-hour chart, connection health, recent denied and failed
  requests and live activity.
- **Guided set-up.** `tg connect <pack>` in a terminal, or the admin UI's "Add connection"
  page, sets up a connection, its default reads and an allow rule in one run, asks for
  secrets hidden, and is safe to run again.
- **Environments** (such as dev and UAT) are defined by a platform administrator, with the
  `tg admin environment` commands or the admin UI's Environments page.
- **A team policy bundle**: one team member exports a tenant's policy as a file for git, and
  the others plan and import it (`tg admin policy export`, `tg admin policy import --dry-run`).
- **People and roles**: the admin UI's People page and `tg admin member role` make a member
  an administrator, or an administrator a member.
- **Harness rules for Claude Code**: [`examples/claude-code-settings.json`](examples/claude-code-settings.json)
  allows `tg` and denies the raw tools, to keep agents on `tg` (guide, "Keep agents on tg").
- **Packs are data**: `tg packs check` runs each pack's own test cases, and
  `tg packs generate` and `tg packs diff` draft a grammar from a captured CLI listing or MCP
  tool list and show what changed between versions.

## Packs

A pack is a folder of data files under [`packs/`](packs) that describes one integration:
how to start the backend, its targets, and a grammar of the commands it accepts.

| Pack | System | Backend | Kind | Read commands |
|------|--------|---------|------|---------------|
| `glab` | GitLab | `glab`, the GitLab CLI | CLI | merge requests (list, view), pipeline status, repository view |
| `sf` | Salesforce | `sf`, the Salesforce CLI | CLI | object list and describe, SOQL query, Apex logs (`org display` stays off: it prints a credential) |
| `twg` | Jira and Confluence | `twg`, Atlassian's CLI | CLI | work items (get, search, JQL), Confluence content (get, list), CQL and text search |
| `gcx` | Grafana, Prometheus, Loki | `gcx`, Grafana's CLI | CLI | datasources, PromQL and LogQL queries, labels, series, metadata |
| `rd` | Rundeck | `rd`, the Rundeck CLI (Java) | CLI | projects, readme, ACLs, jobs, executions, metrics, nodes |
| `m365` | Microsoft Teams | `m365`, the CLI for Microsoft 365 (teams commands only) | CLI | teams, channels, members, messages and replies, tabs, settings |
| `sqlcmd` | SQL Server | `sqlcmd`, Microsoft's go-sqlcmd (local mode on Windows) | CLI | one ad-hoc SQL query per call (`tg sqlcmd -S <server> -d <db> -Q "..."`); the login decides what SQL can do |
| `psql` | PostgreSQL | `psql`, PostgreSQL's client (local mode on Windows) | CLI | one ad-hoc SQL query per call (`tg psql -h <server> -d <db> -c "..."`); the login decides what SQL can do |
| `consul` | HashiCorp Consul | `consul`, HashiCorp's CLI (single-dash flags) | CLI | catalog datacenters, nodes and services, members (`tg consul members -http-addr <host>`); over http, no token |

Every pack holds read commands, and the glab pack one write, `glab mr create`, which runs
only where writes are switched on and allowed exactly. A command that acts on a target must name one the
whitelist allows; the backend's own default target is never used. The SQL packs' query is a
read to tg, but tg does not parse SQL: a write the connection's login may make runs and is
logged (D98), so give those connections read-only logins
([`docs/guide.md`](docs/guide.md), "SQL Server and PostgreSQL"). The MCP adapter is built and tested on a fake server; an
MCP pack follows the tool list of one particular server, so each server needs its own grammar
([`docs/pack-format.md`](docs/pack-format.md) section 6).

## Quick start

**Requirements:** Go 1.27.4 or later. Node.js and pnpm only to build the admin UI. The
backend CLIs you want to use, installed and logged in as usual (for the example, `glab`
1.115 or a later 1.x).

**Install.** Either of:

```sh
go install github.com/SeanSobey/tool-gateway/cmd/tg@latest
```

```sh
git clone https://github.com/SeanSobey/tool-gateway.git
cd tool-gateway
CGO_ENABLED=0 go build -o bin/tg ./cmd/tg        # bin/tg.exe on Windows
```

Both give a `tg` without the admin UI: `tg ui` then shows a page saying so, and everything
else works. To embed the UI, build it with pnpm and build `tg` with `-tags tgui`
([`docs/guide.md`](docs/guide.md), "Building with the admin UI").

**Configure.** `tg` keeps its state in one folder: `%LOCALAPPDATA%\tg` on Windows,
`$XDG_STATE_HOME/tg` or `~/.local/state/tg` on Linux, or `$TG_HOME` when set. Copy
[`examples/config.yaml`](examples/config.yaml) there as `config.yaml` and set `packs_dir`
to the absolute path of the repository's `packs` folder.

**First commands.** On first start the core makes you platform administrator of your own
tenant. The simplest first step is the guided set-up, which needs a terminal (PowerShell or
Windows Terminal on Windows). It adds the connection, reviews and enables the pack's default
reads, allows them, asks which targets to whitelist and verifies:

```sh
tg connect glab --host gitlab.example.test     # asks for what it needs; --plan changes nothing
tg connect --status                            # every pack, one line each
```

Or do each step yourself: add a connection, review and enable a command, allow it,
whitelist a project, run it:

```sh
tg core start
tg admin connection add --pack glab --host gitlab.example.test --reason "my GitLab login"
tg admin command review glab mr list --reason "read-only, reviewed"
tg admin command enable glab mr list --reason "I list merge requests"
tg admin policy rule add --effect allow --pack glab --command "mr *" --reason "merge request reads"
tg admin whitelist add --pack glab --kind repository --pattern "group/*" --reason "my group"
tg glab --help
tg glab mr list --repo group/project      # runs glab
tg glab mr list --repo other/project      # refused by the whitelist, exit 121
tg log show --last 5
tg ui                                     # the admin UI, if built in
tg core stop
```

Any `tg` command starts the core when it is not running, and the core stops itself when
idle.

**In a container.** [`docker/`](docker/README.md) has an image and a compose file that run
the core in Docker on your own machine (local Docker mode: a guard-rail, like local mode).

**For an MCP client.** `tg mcp` is a stdio MCP server with eight fixed, read-only tools
(`whoami`, `catalog_search`, `catalog_describe`, `simulate`, `history`, `policy_show`,
`whitelist_show`, `scope_show`). It needs a scope token:

```sh
tg scope create --allow "glab mr list" --target "glab repository group/*" --ttl 8h --max-calls 500
claude mcp add tg --scope local -e TG_SCOPE=<token printed above> -- tg mcp
```

Keep the token out of any file you commit. The [guide](docs/guide.md) has the details,
other clients, and everything else: environments, profiles, scopes, credentials for MCP
packs, exit codes and the full command list.

## How it works

- **One binary, two roles.** `tg <command>` is a thin client: it sends the argument list,
  plus the folder's git remote as a hint, to a core on `127.0.0.1` with a bearer token, and
  prints the answer. `tg serve` is the core. Neither ever starts a shell.
- **The core decides.** It finds the tenant's connection for the pack and environment,
  parses the command against the grammar for the pinned backend version, then checks the
  write class (a read runs on; a write only where writes are switched on), the tenant's
  command switch, the policy layers, the whitelist, the scope
  and the limits. The first refusal decides, and is recorded.
- **The backend runs boxed in.** An argument list rebuilt from the parsed command, an
  environment built from nothing but what the pack names, an empty working folder, no
  standard input, a time limit and an output limit; the whole process tree is stopped on
  either.
- **Packs carry the knowledge.** The core knows two adapter kinds, CLI and MCP; everything
  specific to a system is data in its pack.

Further reading: [architecture](docs/architecture.md), [pack format](docs/pack-format.md),
[threat model](docs/threat-model.md), [data model](docs/data-model.md) and the
[user guide](docs/guide.md).

## Security

- The grammar is an allow-list, and the backend only ever receives an argument list the
  gateway rebuilt from the parsed command, never the caller's raw arguments or a shell.
- Nothing runs by default: a command must be reviewed, enabled for the tenant, allowed by
  every policy layer and, when it has a target, aimed at a whitelisted one. A write also
  needs its pack's write switch, an exact allow rule at every layer and a write whitelist
  entry, and may need a person's approval.
- Secrets for the MCP backends and for `gcx` and `rd` come from the Windows Credential
  Manager or a named env file and go only into that connection's backend environment: never
  logged, stored, returned or shown. The other CLI packs use the developer's own login in
  local mode.
- The core listens on loopback only, requires a token on every request and refuses
  requests from any web page but its own admin UI.
- Backend downloads for the tool store are checked by hash, use https only and refuse
  internal addresses; unpacking refuses links, odd names and oversized archives. Security
  tests cover the token kinds on every route, request limits, the audit chain and the state
  folder's file permissions.
- **The local modes are a guard-rail, not a security boundary**: they reduce mistakes and
  record what happened, but do not stop a determined agent running as the same user, and the
  core is one unit of compromise against a malicious backend. Not built: restricting a
  backend's outbound traffic, shipping logs elsewhere, pinning the core's certificate
  ([`docs/threat-model.md`](docs/threat-model.md)).

**Reporting a vulnerability:** please use a private security advisory on this repository
(Security tab, "Report a vulnerability"), not a public issue.

## Development

```sh
gofmt -l cmd internal                 # prints nothing
go vet ./cmd/... ./internal/...
go test -count=1 ./cmd/... ./internal/...
go run ./cmd/tg packs check           # every pack's own test cases
pnpm --dir ui install --frozen-lockfile && pnpm --dir ui test    # the admin UI
```

Name `./cmd/... ./internal/...`, not `./...` (which walks into `ui/node_modules`), build
with `CGO_ENABLED=0` and always with `-o`. Tests never run a real backend and use no
network: the backend is a fake (`internal/fakebackend`), and each test uses its own
temporary state folder. Rules for contributors and coding agents are in
[`AGENTS.md`](AGENTS.md).

Issues are welcome.

## Licence

Apache License 2.0; see [`LICENSE`](LICENSE).
