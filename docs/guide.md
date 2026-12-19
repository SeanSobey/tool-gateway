# `tg` user guide

`tg` sits between AI agents and the command-line tools and MCP servers they use. An agent
types a native-shaped command such as `tg glab mr list --repo group/project`; the gateway
parses it against a grammar it holds for that tool, checks policy, and runs the real
backend with an argument list it rebuilt itself. Each integration is a pack of data files
under `packs/`; the format is in [`pack-format.md`](pack-format.md), and the design is in this folder.

## What works now

- `tg [--env <name>] <command-word> <args...>` is a thin client. It sends the arguments,
  plus the current folder's git remote and branch as hints, the tenant (`TG_TENANT`), the
  profile (`TG_PROFILE`), the environment (`--env`, else `TG_ENV`) and the agent kind
  (`TG_CLIENT`), to a local core and prints what comes back. It parses nothing of the pack
  command and loads no pack; `--env` before the command word is the one option it reads.
- The core (`tg serve`) starts on first use, listens on `127.0.0.1` only, requires a
  bearer token on every request, and stops itself after an idle period. Its own token
  (in `core.json`) only obtains a session token; commands and `tg admin` carry the
  session token, which the client keeps per tenant, profile and agent kind and renews
  by itself, or a subagent's scope token from `TG_SCOPE`.
- **Subagent scopes.** `tg scope create` hands a subagent a narrower set of commands,
  targets, environment, expiry and calls than its parent has; the core refuses any part
  that is wider, and counts, expires and revokes it ("Handing a scope to a subagent").
- **An agent's own reads (D58).** `tg whoami`, `tg catalog`, `tg simulate`, `tg history`,
  `tg policy show`, `tg whitelist show` and `tg scope show` tell an agent what it may do
  and why, narrowed by the core to its scope; `tg mcp` serves the same as MCP tools over
  stdio ("What an agent may do, and why").
- **Limits and argument constraints** on rules: rate, concurrency, output size and time
  (the strictest across the pack, the platform, the tenant and the profile wins), and
  allowed values, bounds, lengths, forbidden and fixed flags, checked before the backend's
  argument list is rebuilt.
- The core keeps a SQLite database, `tg.db`, in the state folder: people, tenants,
  memberships, environments, connections, the pack catalog, sessions, every execution and
  a hash-chained audit trail. On first start it creates you (the operating-system user)
  as platform administrator and your individual tenant. It creates no environments: import
  your team's policy (`tg admin policy import`), which brings the team's, or add them as a
  platform administrator (`tg admin environment add`, or the admin UI's Environments page; see
  "Environments").
- Each request is made in one tenant, and optionally one profile. The core refuses a
  tenant you do not belong to, or a profile you may not use (exit 121). It chooses the
  tenant's connection for the pack and environment (none, or more than one: exit 123),
  parses the command against the grammar for the backend version that connection pins
  (refused: exit 120; a command that names no target where one is required, such as sf
  without `-o`, is told which targets of that kind your whitelist allows in that
  environment, "give -o (--target-org), one of the org targets your whitelist allows in
  environment uat: a@example.test, b@example.test", at most ten then "and N more", and
  under a scope token only the scope's own), then checks, in order, the write class (a read
  passes; a write only as "Allowing a write" below says), the tenant's switch for
  the command, the policy (platform, tenant, profile) and the whitelist with the resolved
  target (denied: exit 121). Then it holds the request to the pack's concurrency limit
  (exit 122) and runs the pinned backend with the rebuilt argument list, a clean
  environment, an empty working folder, closed standard input, a time limit and an output
  limit.
- Every request, allowed or not, is a row in the `execution` table of its tenant, naming
  the policy version, rule and whitelist entry that decided it.
- Policy is in the database: one versioned policy for the platform (a ceiling no tenant
  can loosen) and one per tenant, each with rules and a whitelist. Every change is a new
  version with author, time and reason; rollback makes an earlier version current again.
  `tg admin policy test` answers what the gateway would decide, without running anything.
- `tg admin ...` manages tenants, members, connections, policies, whitelists, profiles and
  command settings, and reads packs, commands, executions and the audit trail, through the
  admin API under `/api/v1`.
- `tg <command-word> --help` and `tg glab mr list --help` are answered from the grammar,
  listing only the commands you may use. They never start the backend.
- **Reads run; writes only when allowed.** A command whose grammar `operation` is not
  `read` is refused unless the write class allows it (see "Allowing a write" below).
- An old `policy.yaml` is imported once into your individual tenant and ignored from then
  on (below).
- **The admin UI.** `tg ui` opens the browser admin application, served by the core on
  its own port and signed in as you by a link that works once ("Signing in to the admin
  UI"). A default build serves a page that says the UI was not built; a release build
  embeds it ("Building with the admin UI").
- **Local Docker mode.** With `mode: docker` the same core runs in a container
  on your machine, serving over HTTPS, on credentials you give it; `TG_CORE_URL` and
  `TG_CORE_DIR` point the client on the host at it ("Local Docker mode"). The image and its
  compose file are in `docker/`.

### Salesforce, Jira and Confluence

- **Packs for `sf` and `twg`** (`packs/sf`, `packs/twg`), read commands only, beside `glab`.
  `tg sf data query -o dev.user@example.test -q "SELECT Id FROM Account"`,
  `tg twg jira workitem get PROJ-123 --site jira.example.test`. The target is always given:
  a Salesforce org by its **username** with `--target-org` (a value not shaped like a
  username, such as an alias `example-dev-org`, is refused; an alias shaped like a username
  is passed on as given, and sf resolves it in your own config: a limit of local mode), an
  Atlassian site with `--site`.
  sf's default org, `SF_TARGET_ORG`, `TWG_PROFILE`, twg's default profile and the core's own
  `TWG_SITE` never apply. The gateway sets `TWG_SITE` to the twg
  connection's host, and a `--site` that is not that host is denied (`connection_host`), in
  local mode too: give the twg connection the site as its host (`--host jira.example.test`),
  the host name only, with no port or scheme. Salesforce orgs belong to an environment through the connection
  (`tg --env uat sf ...`), and the whitelist is per environment.
- **Free-form commands** (`sf data query`, `twg jira workitem query` with JQL,
  `twg confluence search query` with CQL) are marked `free_form` in the catalog. The
  gateway does not look inside the query (decision D49): enabling one allows any
  query the login can run against a whitelisted org or site.
- **Jira projects and Confluence spaces** (secondary targets, decision D56) can be
  whitelisted under a site. A project comes only from an issue key (`ABC-123` is project
  `ABC`), a space from `--space`; a query names neither. Once a whitelist lists projects
  (or spaces) for a site, a command must name a listed one, and a command that names none
  (a JQL or CQL query, a text search, an issue number, `confluence content get <id>`) is
  refused unless the list has `*`:

  ```
  tg admin whitelist add --pack twg --kind project --parent jira.example.test --pattern ABC --reason "team project"
  tg admin whitelist add --pack twg --kind space --parent jira.example.test --pattern "*" --reason "any space on our site"
  tg scope create --allow "twg jira *" --target "twg site jira.example.test" --target "twg project ABC jira.example.test"
  ```

  With no project or space entries for a site, the site alone decides, as before. The
  platform's project and space entries are a ceiling, and every execution records both
  targets.
- **Read cache and in-flight sharing.** A command whose grammar gives `cache_seconds`
  (`sf sobject describe`, `sf sobject list`) is answered from memory when the same
  person repeats it in the same tenant, connection, profile and scope with the same
  arguments, and identical requests arriving together share one backend run. Every request
  is still checked, counted against its own limits and scope budget, and logged, with
  `cache_hit` on its row.
- **`tg packs generate`** writes a draft grammar from a captured CLI listing and
  **`tg packs diff`** shows what changed between two listings (two versions of a CLI).

### MCP servers as backends

- **The second adapter kind, MCP** (decision D53): for systems with no usable CLI,
  the core starts the system's MCP server and calls its tools, behind the same `tg` CLI:
  `tg <pack> <tool> --<property> <value>`. One command per tool; the tool's name is mapped
  in the grammar (a tool `demo_search` can be `search`), each tool property is a flag
  (`--item-id` fills `item_id`), and help comes from the reviewed grammar, not from the server.
- **Supervision.** One server process per connection, started on the first command that
  needs it (stdio or streamable HTTP, an argument list, no shell, an environment built from
  nothing), checked with the MCP `initialize` handshake, stopped after the pack's idle time,
  and started again after a crash with a back-off that doubles (1 s, 2 s, 4 s, up to a
  minute). A crash during a call is a gateway error (exit 123) and is logged. Two
  connections never share a process or a credential.
- **Where a server is installed** is said in `config.yaml` (`mcp_servers`, below): the
  folder and the version there. The connection pins that version.
- **Credentials for these servers** (decision D52) come from a credential reference
  the connection names: the **Windows Credential Manager** (`os_store`; `tg admin credential
  set` reads the secret from standard input, never from an argument, and does not echo it),
  or an **env file** (`env_file`, for example an existing `.env`) inside a folder
  `config.yaml` allows (`credentials.env_file_dirs`, D60), from which only the named
  variables are read. Each reference serves one connection. A secret goes only into its connection's server environment: it is
  never logged, stored in the database, put in an audit event, returned by the API or
  shown in the UI.
  ```
  tg admin credential add --provider os_store --vars EXAMPLE_API_KEY --reason "the server's key for uat"
  tg admin credential set <credential-id> EXAMPLE_API_KEY --reason "set the key"     # type it when asked
  tg admin connection add --pack <mcp pack> --host mcp.example.test --env uat --credential <credential-id> --reason "uat server"
  ```
- **`tg packs generate --from mcp`** drafts a grammar from a captured `tools/list` result,
  and `tg packs diff --from mcp` compares two of them, including description changes.

### Grafana, Rundeck and Teams (D53)

- **gcx** (`packs/gcx`): Grafana, with Prometheus and Loki behind it.
  `tg --env uat gcx metrics query 'sum(rate(http_requests_total[5m]))' -d prom-uid1 --since 1h`,
  `tg --env uat gcx logs query '{app="api"} |= "error"' -d loki_uid --limit 50`, and
  datasource lists, labels, series, metadata and metric names. The Grafana server is the
  connection (`GRAFANA_SERVER=https://<host>`); `--context` and `--config` are refused.
  gcx reads only an empty config file the gateway writes for each run (`GCX_CONFIG`), never
  yours.
  The datasource uid is the target, whitelisted per environment, and every query must name
  it with `-d`. PromQL and LogQL are free-form. The login is Grafana basic auth from a
  credential reference (`GRAFANA_USER`, `GRAFANA_PASSWORD`), as for an MCP pack.
- **rd** (`packs/rd`): Rundeck. `tg --env uat rd executions query -p billing-uat --status
  failed --recent 1d --max 20`, and jobs, running executions, metrics, nodes, ACLs and
  readme of a project. The project is the target; commands that take only an execution or
  job id are left out. `RD_URL` comes from the connection, `RD_TOKEN` from a credential
  reference. rd is a Java program: its launchers (a batch file, a shell script) are never
  run; the core starts the JDK's java that `config.yaml` names (`runtimes.java`) as `java
  -cp <rd's jars> org.rundeck.client.tool.Main <arguments>` (D61).
- **m365** (`packs/m365`): Teams through the CLI for Microsoft 365 (teams group only), with
  your own `m365 login`. `tg m365 teams team list --joined`, `tg m365 teams message list
  --teamId <team-guid> --channelId '19:...@thread.tacv2' --since 2025-01-01`, and channels,
  members, tabs, replies and team settings. The team id is the target and the channel a
  target inside it; names are refused. `team list` needs `--joined` and `message list`
  needs `--since`; chats are left out.
- **What a pack can now say:** a CLI pack may take credential variables from a reference
  (`connection.credential.variables`); a flag may be `required`; a grammar may say
  `at_files: true` (the backend reads `@file` values from disk, so they are refused); long
  flag names may be camel case (`--teamId`).
- **`tg packs generate --from gcx|rd|m365`** drafts a grammar from the captures in each
  pack's `listing/` folder. `examples/cli-pack-connections.ps1` sets up the three
  connections.

### SQL Server and PostgreSQL (D97 to D101)

Agents send their ad-hoc SQL through tg, so every query is tracked and logged (D97).

- **What the agent types:** the native command, with no command word.
  `tg --env dev sqlcmd -S sql1.example.test -d AppDb -Q "SELECT TOP 5 * FROM dbo.T"`
  (SQL Server through Microsoft's go-sqlcmd, `packs/sqlcmd`) and
  `tg --env dev psql -h pg1.example.test -d appdb -c "SELECT 1"` (PostgreSQL through
  psql, `packs/psql`). Both are one command, `query` in policy, the catalog and the log; `tg
  sqlcmd query --help` describes it. Output flags are allowed (sqlcmd `-W`, `-s`, `-h`,
  `-y`, `-Y`, `-w`, `--vertical`, `-t`, `-l`, `-b`; psql `-A`, `-t`, `-x`, `--csv`, `-F`,
  `-q`).
- **What the gateway adds** to every run, which the agent may never give: sqlcmd
  `--disable-variable-substitution` (`-x`) and `--application-intent ReadOnly` (`-K`, which
  only routes inside an Always On group and enforces nothing); psql `--no-psqlrc` (`-X`) and
  `--no-password` (`-w`). The server comes from the connection too (`SQLCMDSERVER`,
  `PGHOST`), and `-S`/`-h` must name that same host; psql also gets `PGPORT=5432`,
  `PGSSLMODE=disable`, `PGGSSENCMODE=disable` and `PGCONNECT_TIMEOUT=15`. For a sqlcmd
  connection whose `encrypt` setting is not `default` (below), sqlcmd also gets
  `--encrypt-connection=<the setting>`; the agent can never give `-N` or
  `--encrypt-connection` itself.
- **Several servers in one environment.** A tenant may have a sqlcmd (or psql) connection
  per server in each environment, each with its own login; `-S` (`-h`) picks the connection
  a query runs on, and the whitelist still decides whether that server may be queried. A
  server with no connection in the environment is denied (exit 121) with a message that
  names the servers that have one: `denied: server sql9.example.test has no sqlcmd
  connection: tenant "team" has 2 sqlcmd connections in environment dev, one per server, on:
  sql2.example.test, sql1.example.test`. So a team can group its test servers per
  environment, and a person can keep one environment per server; both work.
- **What is refused:** a server that is not a plain lower-case host name (no port,
  instance, protocol prefix, list or socket folder), a database that is not a plain name (no
  connection string or URI), a query that starts with the client's own commands (sqlcmd:
  `:` or `!`, such as `:!!` which runs a program, or the word ED, EXIT, QUIT, RESET or ON,
  a word ending at the first character that is not a letter, digit or `_`, so
  `EXIT(SELECT 1)` is refused; psql: a backslash, such as `\!` or `\copy ... program`),
  files (`-i`, `-o`, `-f`, `-L`, trace and certificate files), variables (`-v`), another
  login (`-U`, `-P`, `-E`, `-G`, `-W`), another port (`-p`), the server and database lists
  (`-L`, `-l`) and anything not in the grammar.
- **psql takes ASCII only (D102).** psql.exe reads its command line in the Windows code
  page, which can turn a non-ASCII character into another one (a full-width backslash into
  `\`), so any character above U+007F in a psql value is refused, accented and right-to-left
  letters included. Write such characters in SQL instead: `CHR(234)` (an e with a
  circumflex) or `U&'\00EA'`. sqlcmd takes any text (`N'...'`).
- **The login decides what SQL can do (D98).** tg does not parse SQL: enabling `query`
  allows any statement the connection's login may run on a whitelisted server, writes and
  `xp_cmdshell` or `COPY ... TO PROGRAM` included for a sysadmin or superuser login; tg
  logs it, it does not stop it. Use read-only logins for these connections; a SELECT-only check in
  another tool does not apply to queries sent through tg.
- **Setting up** (local mode on Windows only, D100: a core in a container refuses both
  packs). sqlcmd comes from the tool store or from `PATH`; psql only from `PATH`. For the
  tool store, add go-sqlcmd v1.11.0 to your own lock file (the one `tools.lock_file` names;
  `examples/tools.lock.yaml` holds invented entries only) and run `tg tools sync`:
  ```yaml
  - pack: sqlcmd
    version: 1.11.0
    platform: windows-amd64
    url: https://github.com/microsoft/go-sqlcmd/releases/download/v1.11.0/sqlcmd-windows-amd64.zip
    sha256: 61eb3ac8953ee3d9fffdfa9e554642a404822dacbb9195e46fd683e3910b5558
    unpack: zip
    executable: sqlcmd.exe
  ```
  Or put go-sqlcmd's `sqlcmd.exe` on `PATH` yourself. psql has no lock entry (EDB's
  download URL needs a file id a person looks up): unpack EDB's Windows binaries zip and put
  its `pgsql/bin` on `PATH`. Neither pack has guided set-up (its check read would need a
  database), so connect by hand.
  The login is a credential reference with `SQLCMDUSER` and `SQLCMDPASSWORD`, or `PGUSER`
  and `PGPASSWORD` (D99), never your Windows login:
  ```
  tg admin credential add --provider env_file --file <env file> --vars SQLCMDUSER,SQLCMDPASSWORD --reason "test SQL login"
  tg admin connection add --pack sqlcmd --host sql1.example.test --env dev --credential <credential-id> --reason "test SQL Server"
  tg admin command review sqlcmd query --reason "free-form SQL, read-only login"     # platform administrator, once
  tg admin command enable sqlcmd query --reason "test queries"
  tg admin whitelist add --pack sqlcmd --kind server --env dev --pattern sql1.example.test --reason "test server"
  ```
  The connection's host is the server's host name in lower case, as the agent types it. A
  `database` whitelist entry under the server narrows it to named databases. **Another server
  in the same environment** is another connection, with its own name and its own credential
  reference (one reference serves one connection; two references may name the same env
  file when the servers share a login):
  ```
  tg admin credential add --provider env_file --file <env file> --vars SQLCMDUSER,SQLCMDPASSWORD --reason "test SQL login, second server"
  tg admin connection add --pack sqlcmd --name sqlcmd-birch --host sql2.example.test --env dev --credential <credential-id> --reason "second test SQL Server"
  tg admin whitelist add --pack sqlcmd --kind server --env dev --pattern sql2.example.test --reason "second test server"
  ```
  A second connection on a host that already has one in that environment is refused
  (`connection_exists`). **Encryption (D140):** a sqlcmd connection has a setting `encrypt`.
  Every value but `default` is go-sqlcmd's own `--encrypt-connection` value, passed as it
  is; what each does is read from go-sqlcmd v1.11.0 and the go-mssqldb it pins:

  | `encrypt` | Flag | What happens |
  |-----------|------|--------------|
  | `default` (the default) | none | go-sqlcmd's own default: TLS for the login only, with the server's certificate trusted without a check, then the session in clear; no TLS at all when the server says it cannot encrypt, and a failed handshake on one that offers TLS and cannot complete it |
  | `optional` | `--encrypt-connection=optional` | The same, but the certificate is checked |
  | `mandatory` | `--encrypt-connection=mandatory` | The whole session encrypted, the certificate checked (tg has no way to trust an unchecked one, `-C`); refused by a server that cannot encrypt |
  | `strict` | `--encrypt-connection=strict` | TDS 8 strict encryption: TLS before anything else, the certificate always checked |
  | `disable` | `--encrypt-connection=disable` | No TLS at all: the login and every result cross the network in clear |

  For production, `mandatory` or `strict`. A SQL Server that speaks no TLS needs `disable`
  (with no flag or `optional` the TLS handshake fails). **With `disable` the SQL login and
  every result cross the network in clear, and with `default` or `optional` every result
  does: test servers only** (threat model C28). Only a tenant administrator sets it:
  ```
  tg admin connection update <connection> --settings '{"encrypt":"disable"}' --reason "this server speaks no TLS"
  tg admin connection update <connection> --settings '{}' --reason "back to the default"
  ```
  (or the connection's Encrypt field in the admin UI). Any other setting or value is refused
  (`invalid_settings`). Not built: a
  port per connection (psql uses 5432; sqlcmd's default), Windows authentication, Linux.
  sqlcmd's flag names were checked against go-sqlcmd's source. Not yet verified against a real instance: each client's `--version` output, psql's long flag names, and a query
  through tg with `encrypt: disable`.

### Consul (D125, D126, D131, D133)

An environment can hold several Consuls (`packs/consul`, through HashiCorp's `consul` CLI
2.x): a connection per Consul, several in one environment, and every command names the one
it reads.

- **What the agent types:** four reads, each with the Consul as `-http-addr`, a host
  name in lower case with no scheme, port or path:
  `tg --env dev consul catalog datacenters -http-addr consul.birch.example.test`,
  `tg --env dev consul catalog nodes -http-addr consul.birch.example.test -datacenter dc1 -service web`,
  `tg --env dev consul catalog services -http-addr consul.birch.example.test -datacenter dc1 -tags`,
  `tg --env dev consul members -http-addr consul.birch.example.test -status alive`.
  `catalog nodes` and `catalog services` must name the datacenter (`-datacenter`), so consul
  never falls back to its agent's own one unchecked; `catalog datacenters` and `members`
  take none (`-datacenter` there is unknown: consul would only add `?dc=` to a request that
  lists every datacenter anyway). Also allowed: `-stale`, `-detailed`, `-filter` (a Consul filter expression,
  free-form, on `catalog nodes` and `members`), `-near`, `-node-meta`, `-service`, `-node`,
  `-tags`, `-status`.
- **Flags are single-dash (D125):** consul reads its flags as Go's `flag` package does, so
  `-name value` and `--name value` (and `-name=value`, `--name=value`) are the same flag,
  and tg passes it on as `-name`. There are no short flags: `-h`, `-x` and bundles are
  unknown, and a value that starts with a dash is passed joined (`-status=-x`).
- **How the server is reached.** The `-http-addr` the agent typed is the target: it must be
  whitelisted in the environment and be the host of one of the environment's consul
  connections, which it picks (host-target routing, as `-S` for sqlcmd). With two or more
  connections in the environment, a host with none is denied (121) with the hosts that have
  one; with one connection, another host is denied by the whitelist or, if whitelisted, by
  the connection host check (121 either way). tg passes it on as
  `-http-addr <host>` and sets no `CONSUL_HTTP_ADDR`: consul then talks http to port 80 of
  that host. A URL, a port, another
  scheme, a path or upper case is refused, so a connection's host is a plain host name.
- **What is refused:** the login and TLS flags (`-token`, `-token-file`, `-ca-file`,
  `-ca-path`, `-client-cert`, `-client-key`, `-tls-server-name`), `-wan` (the servers of
  every federated datacenter), the Consul Enterprise tenancy flags (`-partition`,
  `-namespace`, `-segment`), any value starting with `@` (consul reads a file) and a filter
  starting with `-` (standard input), node and service names with a slash or anything else
  that could reach another endpoint, and every other consul command (no `kv`, no writes).
  `CONSUL_HTTP_ADDR`, `CONSUL_HTTP_SSL`, `CONSUL_HTTP_TOKEN_FILE`, the TLS, gRPC and
  tenancy variables never reach consul.
- **No token (D126, D131).** A Consul with anonymous read access answers these reads
  without a token, and tg reaches every Consul over http, where a token would cross the
  network in clear: press Enter when `tg connect` offers `CONSUL_HTTP_TOKEN (optional)`. A connection
  without a token reads what the Consul's anonymous access allows.
- **The datacenter whitelist.** A datacenter entry under a server narrows that server: with
  an exact name (`dc1`), `catalog nodes` and `catalog services` on another datacenter are
  denied, and so are `members` and `catalog datacenters`, which name none (D56's rule) and
  cannot name one; `*` lets every datacenter through. With no datacenter entry, the server
  entry alone decides. A Consul with one datacenter needs only its server
  whitelisted. The verify read is `catalog datacenters`, which names none, so an exact datacenter
  entry makes verify report a gap.
- **Setting up.** Install consul 2.1.1 from HashiCorp's releases (the Windows zip holds
  `consul.exe`; put its folder on `PATH`). Then
  `tg connect consul --env dev --host consul.birch.example.test --name consul-birch` per Consul
  (`--name` from the second one on), or the hosts file (several `consul` entries per
  environment, one per Consul, each with its own `name`). By hand:
  ```
  tg admin connection add --pack consul --name consul-birch --host consul.birch.example.test --env dev --reason "birch's Consul"
  tg admin whitelist add --pack consul --kind server --env dev --pattern consul.birch.example.test --reason "birch's Consul"
  ```
  plus a review and enable of the four reads and an allow rule, as for any pack.
- **Local mode only, for now.** A core in a container (docker mode) has no consul: the
  image does not carry it and `docker/tools.lock.yaml` has no consul entry, so its
  commands are refused there until a linux-amd64 entry is added and synced.
- **Not verified against a real instance:** each read against Consul servers older than 2.x, or behind a proxy, `-filter` on `members` (a server that does not know
  the parameter ignores it and returns every member), and whether consul writes anything
  under the home folder.

**Local mode is a guard-rail, not a security boundary.** The agent runs as the same user as
the core. It can read the token file, edit the policy or the database, stop the core, or
run `glab` directly. Local mode reduces mistakes, keeps raw arguments away from the backend
and records what happened; it does not stop a determined or badly injected agent
([`threat-model.md`](threat-model.md) section 5).

## First command

1. Build `tg` (below) and put it on PATH. `glab` must be on PATH and logged in, as usual.
2. Create the state folder and copy `examples/config.yaml` into it as `config.yaml`. Set
   `packs_dir` to this repository's `packs` folder.
3. Add the GitLab connection to your tenant, review and enable the commands you want, and
   allow them with a rule and the projects in your whitelist:

   ```sh
   tg admin connection add --pack glab --host gitlab.example.test --reason "my GitLab login"
   tg admin command review glab mr list --reason "read-only, reviewed"   # platform administrator, once
   tg admin command enable glab mr list --reason "I list merge requests"
   tg admin policy rule add --effect allow --pack glab --command "mr *" --reason "merge request reads"
   tg admin whitelist add --pack glab --kind repository --pattern "group/*" --reason "my group"
   tg glab --help
   tg glab mr list --repo group/project
   tg log show --last 5
   ```

   Or copy `examples/policy.yaml` as `policy.yaml` before the first start: it is imported
   once, with its commands reviewed and enabled (below).

The first command starts the core; later ones reuse it. `tg core status` shows it,
`tg core stop` stops it. The core answers as soon as it has started: it reads the version
of each backend your connections use in the background, so a CLI that is slow on its
first run (sf through node) no longer delays the start. The first command for such a
pack waits for its version to be read (see "Version pins" below).

**Upgrading an older config.** A `config.yaml` that still has `connections` is imported once:
the core adds each to your individual tenant, writes an audit event, and the next command
prints one `tg:` notice. Then remove the `connections` field: from the next start it is an
unknown field like any other, and the core does not start. An old `executions.jsonl` is
left in place, untouched; new records go to the database.

**Upgrading from a policy file.** A `policy.yaml` in the state folder is imported once, on the
first start that sees it, into your individual tenant as that tenant's policy version 1,
in one transaction with its audit events, and the next command prints one `tg:` notice.
Each command pattern becomes an allow rule and each target pattern a whitelist entry; the
read commands the patterns cover are marked reviewed and enabled for the tenant (audit
events say they came from the import), so a working setup keeps working. The import
never widens what the file allowed: the file tied targets
to entries, the database keeps one whitelist per tenant, pack and target kind, so a pack
is imported only when every entry of it lists the same target patterns. Any other pack
gets nothing (no rules, no whitelist, no commands enabled); the notice and `core.log`
name it, and you write its rules with `tg admin policy`.
From then on the file is ignored (one line in `core.log` at each start says so) and can be
removed; policy is managed with `tg admin policy`. A file that does not load stops that
first start: fix it or remove it. If your tenant already has a policy, the file is not
imported, and is ignored. The platform's own policy is created once, on the same first
start: it allows every command of the packs loaded then,
for every tenant, with no platform whitelist; packs loaded later stay closed until a
platform administrator adds a rule (see "Policy").

## The state folder

Everything `tg` writes at run time is in one folder:

| Platform | Folder |
|----------|--------|
| Windows | `%LOCALAPPDATA%\tg` |
| Linux | `$XDG_STATE_HOME/tg`, or `~/.local/state/tg` |
| Either | `$TG_HOME` when set |

| File | What it is |
|------|------------|
| `config.yaml` | Yours: packs folder and idle timeout |
| `policy.yaml` | An older core's policy, if you had one: imported once, then ignored |
| `tg.db`, `tg.db-wal`, `tg.db-shm` | The database (SQLite in WAL mode) |
| `core.json` | The running core's pid, port, token and start time. Removed on a clean stop |
| `core.lock` | Serialises starting a core, so two clients starting at once get one core |
| `sessions.json` | The client's session tokens, one per selection of tenant, profile and agent kind. Plain text, readable only by you, like `core.json` |
| `connect.yaml` | Yours, optional: which env file variable supplies a pack's secret to `tg connect` ("Connect a backend"). `tg` never writes it |
| `core.log` | The core's own messages. Set aside as `core.log.old` above 5 MB |
| `executions.jsonl` | An older core's execution log, if you had one. No longer written |
| `work/` | One empty folder per running backend, removed after the run |
| `tools/` | The tool store: `tools/<pack>/<version>/<platform>/`, one folder per backend version `tg tools sync` installed from the lock file. Never written by anything else, and never removed by `tg` ("Tool store and versions") |
| `tls/`, `client/`, `secrets/`, `connections/` | Docker mode only ("Local Docker mode"): the core's certificate and key; the token and certificate for the client on the host (`docker.client_dir`); the volume store's secrets; each connection's own config folder |

The folder, `core.json` and `tg.db` are created with mode 0700 and 0600 on Unix. On
Windows `tg` sets no ACL of its own: the folder sits in the user's profile and inherits
its per-user ACL, which is what protects the token and the database there.

## Configuration

`config.yaml` (schema `tg-config/v0`; see `examples/config.yaml`) is read when the core
starts. Loading is strict: an unknown field is an error, and a core with a bad
configuration does not start.

| Field | Meaning |
|-------|---------|
| `packs_dir` | The packs folder; a relative path is relative to `config.yaml` |
| `mode`, `docker` | `local` (the default) or `docker`, with its `docker` block: the core in a container ("Local Docker mode"). A `docker` block in local mode is refused |
| `idle_timeout` | Stop after this long idle with nothing in flight. Default `15m` |
| `queue_wait` | How long a request waits for a slot under the pack's concurrency limit. Default `2s`, at most `1m` |
| `ui.brand_dir` | A folder whose `brand.css`, `brand.json` and images (`.svg`, `.png`, `.webp`, `.ico`) the core serves at `/brand/` in place of the brand the UI ships with; a relative path is relative to `config.yaml`. A deployment puts its own brand here (D141; the UI code stays generic, D48). When it is missing or unreadable the core logs one `tg:` warning and serves the UI's own brand |
| `credentials.env_file_dirs` | The only folders an `env_file` credential reference's file may be in, by its real path (links and junctions resolved; network, device and relative paths refused), checked at creation and before every read (D60). With none, no env file can be used |
| `credentials.offer_os_store` | `false` stops guided set-up (`tg connect`, Add connection) offering `os_store`, the Windows Credential Manager, for a new connection's secrets; then it offers only an env file under `credentials.env_file_dirs`, and with none listed a pack that needs secrets cannot be set up ("not available here" names the switch). Absent or `true`: offered where the machine has a store, as before. It changes nothing else: `tg admin credential add --provider os_store`, the secret route and connections already on an `os_store` reference keep working, and a rerun of `tg connect` for such a connection works. Docker mode never offers `os_store`. `scripts/demo-core.ps1` sets it to `false`, so a throwaway core never writes into the real store |
| `runtimes.java` | The JDK's own `java.exe` (`java` on Linux) for a pack started through Java (rd, D61): an absolute local path, forward slashes allowed, cleaned as the env file folders are. It must be a real executable, not a `.bat` or `.cmd` shim or a script |
| `mcp_servers.<pack>.dir`, `.version` | Where an MCP pack's server is installed on this machine (the folder its entry script is in) and the version installed there. A relative path is relative to `config.yaml`. An MCP pack with no entry is loaded, and its commands are refused (exit 123) with a message that says what to add, unless its connection pins a tool store version. `mcp_servers` stays for servers installed by hand (`host` versions) |
| `tools.lock_file` | The lock file, `tools.lock.yaml`: absolute, or relative to `config.yaml`. With none, there are no tool store versions. A lock file with a mistake stops the core from starting, naming the line |
| `tools.download_timeout`, `tools.max_download_mib`, `tools.max_unpacked_mib` | Bounds on one download: its time (default `10m`, at most `24h`), the archive's size (default 512 MiB) and what it unpacks to (default 2048 MiB) |
| `writes.enabled` | D146. A list of pack ids whose write commands may run (`writes: {enabled: [glab]}`), default empty; read at core start. A named pack must be loaded, be a command-line pack (not an MCP pack) and have a write command, or the core does not start (`writes.enabled names pack "x", which is not loaded` / `an mcp pack; only command-line (cli) packs may have writes on` / `which has no write command`). `core.log` says at start which packs have writes on, and a change of the list is recorded in the audit trail (`config.writes`). The one shipped write is `glab mr create`. See "Allowing a write (`glab mr create`)" |
| `export.otlp` | Ships the execution log and the audit trail to an OpenTelemetry endpoint (D103 to D110). Absent: off. See "Ship the logs to Grafana" |

`policy.yaml` (schema `tg-policy/v0`; see `examples/policy.yaml`) is no longer read while
the core runs: it is imported once (above).

## Policy

What a request may do is decided from data in the database, in this order. Each step
can only refuse; the first that refuses decides, and the execution record names it in
`decision_source`.

1. **The command setting** (`command_setting`). Each tenant switches each command on or
   off; a command never switched on is off. Enabling is refused for a command that is not
   a read, and for one that is `new` or `changed` in the catalog: a platform
   administrator reviews it first (`tg admin command review`). A command that changes in
   a later grammar becomes `changed` and is refused until it is reviewed again.
2. **Policy** (`policy`). Three layers, in order: the platform's policy, the tenant's, and
   the chosen profile's (if one is chosen). Every layer must allow. In one layer, a
   matching `deny` rule wins over any `allow`; with no matching rule the layer denies; an
   owner with no policy denies everything. So a tenant can never allow what the platform
   does not. A rule names a pack and a command pattern: exact words (`mr list`), words and
   ` *` (`mr *`: one or more further words, not `mr` itself), or `*` alone (every command).
   It can be limited to a backend version range (`--version-range ">=1.115.0 <2.0.0"`;
   every comparator is checked, and a range that cannot be evaluated makes a deny apply
   and an allow not) or one environment (`--env uat`), and to one person (`--subject person --subject-id ID`).
3. **The whitelist** (`whitelist`), for commands with a target. The target must match the
   platform's whitelist (only when the platform has entries for that pack and target
   kind), the tenant's, and the chosen profile's. An empty tenant or profile whitelist
   reaches nothing. A command whose target cannot be worked out (no flag, argument or
   hint gave one) is refused: the gateway never lets a backend use its own default.
   Patterns are exact (`group/project`) or whole segments and `/*` (`group/*`: anything
   below `group`, at any depth). Matching is case-sensitive; `group-evil/x`,
   `group/../other`, encoded slashes and trailing slashes never match. For sf orgs,
   `*@<sandbox domain>` allows every username in that sandbox (D150; for example
   `*@sandbox.example.test`), so one team entry per environment covers every member. With
   only such an entry, `tg connect sf` asks for your own username in that environment,
   refuses one outside the domain, and verifies on it; the username is not added to the
   whitelist, and the next `tg connect` asks again. In docker mode the login used for the
   host import must fit a suffix entry picked later in the same run; otherwise `tg connect`
   stops before verify and says to rotate with a login the whitelist allows. Inside an Atlassian
   site, entries of kind `project` or `space` (with `--parent <site>`) narrow the site to
   those projects or spaces (`*`: any, and commands that name none); see above.

The platform's policy starts on the first start with
policy in the database (an upgraded database's first start too), with one
rule per loaded pack allowing every command for every tenant, and no whitelist: an open
ceiling that a platform administrator narrows. A pack loaded later has no platform rule,
so nothing of it runs until one is added: the core never widens the platform's policy by
itself. Its commands are refused with `the platform policy does not allow ...` and a second
line naming the fix, which a platform administrator runs (on your own core, you):

```
tg admin policy rule add --platform --effect allow --pack <pack> --command "*" --reason "<why>"
```

`tg <pack> --help` on a command, `tg catalog describe` and the onboarding status's next
step (`tg connect --status`, the admin UI) say the same while the platform has no rule for
the pack. The `approval` effect (D153) grants a write only with a person's approval of
each run: "Approving a write".

**Upgrading to a version with a new pack:** add the platform rule above for each pack the
new version adds, once, before connecting it.

**A command allowed only per environment.** Allow rules are usually written per
environment (onboarding writes one per environment), so `tg catalog describe <pack>
<command>` with no `--env` cannot be allowed. It is refused with
`command_not_allowed`, saying it is allowed with `--env dev, test, staging` (the environments
where it is), rather than reading like a denial; give one of them.

### Argument constraints and limits

An `allow` rule can carry argument constraints and limits (`--argument-constraints` and
`--limits` on `tg admin policy rule add`, as JSON). Every matching allow rule's apply, in
every layer, so the strictest wins.

```sh
tg admin policy rule add --effect allow --pack glab --command "mr list" \
  --argument-constraints '{"flags":{"--per-page":{"max":20,"absent":{"fill":20}},"--output":{"fixed":"json"},"--author":{"values":["alice","bob"]}}}' \
  --limits '{"rate":{"calls":30,"window_seconds":60},"concurrency":2,"timeout_seconds":30}' \
  --reason "merge request lists stay small"
```

- Constraints name flags by their long name and arguments by their name in the grammar:
  `values` (allowed values, compared exactly: no case folding, no Unicode tricks), `min`
  and `max` (numbers), `max_length` (characters), `forbidden: true` (may not appear), and
  `fixed` (the gateway sets it; the caller may not give it at all). They are checked when
  the rule is written, against every command its pattern covers: a flag that does not
  exist, carries the target, or does not fit the kind (`max` on a string) is refused. At
  run time they are applied to the parsed command and the backend's arguments are rebuilt
  from the result, so a fixed flag reaches the backend and nothing else does. A refused
  value exits 121 with `argument_constraint: ...`.
- A flag under `values`, `min` or `max` that the caller leaves out would let the backend
  use its own default, so each such constraint says what happens then (decision
  D46(a)): `"absent": "refuse"`, the default, denies the call (`policy requires
  --author, one of alice, bob`), and `"absent": {"fill": 20}` makes the gateway add the
  value. In the example, `--per-page` is filled with 20 and a call without `--author` is
  refused. If any layer refuses, the call is refused; fills from different layers must
  agree, and two rules of one policy that fill a flag differently cannot both be written.
- A value a constraint names (`values`, `fixed`, a fill) must be one the parser would
  accept there: an argument value can never start with a dash, so it cannot become a flag.
- Limits: `rate` (calls per sliding window, per person and tenant, in memory: a restart
  or a new policy version starts the count again), `concurrency`, `max_output_bytes` and
  `timeout_seconds`. The pack's own limits are the defaults; a rule can only tighten them.
  A limit reached exits 122; a request that ran under tighter limits records them in its
  execution (`effective_limits`).

Every change (`rule add`, `rule remove`, `whitelist add`, `whitelist remove`) makes a new
version holding the whole rule and whitelist set, with author, time and reason. Rule and
entry ids belong to one version: `tg admin policy show` gives the current ids, and an id
listed before a change no longer names anything after it (`entry_not_found`). To remove
several rules or entries from one list, remove each by value instead (`tg admin whitelist
remove --pack P --kind K --pattern PAT`, `tg admin policy rule remove --effect E --pack P
--command PATTERN`, with the other flags the rule or entry was added with). `tg admin
policy rollback <n>` makes version `n` current again; the next change is numbered after the
highest so far. A change applies to the next command, without a restart: the core compiles
each version once and keeps it in memory, and reads only which version is current.

`tg admin policy test [--profile P] [--env E] [--scope ID] [--hint git_remote=...] <command line>`
calls the same function the executor calls, as you, in the selected tenant, with the same
`TG_PROFILE` and `TG_ENV` a real command in this shell would send (its flags take their
place), and prints the decision, its source, the rule, the whitelist entry and the reason.
It runs nothing and writes no execution record. Git hints are not read: give them with
`--hint`.

## Profiles

A profile is a named set of rules and whitelist entries, owned by the platform (any tenant
may use it) or by one tenant. Its rules are rules of its owner's policy with subject
`profile` (`--profile <name>` on `rule add` and `whitelist add`).

- **Choosing one.** `TG_PROFILE` (id or name) for a shell; otherwise the profile stored
  with `tg use --profile <name>`, which applies only to requests in your default tenant.
  `tg use --no-profile` clears it, and so does choosing another default tenant with
  `tg use <tenant>`. With no profile, only the platform and tenant layers apply.
- **Names** are looked up as an id, then among the tenant's own profiles, then among the
  platform's. So a tenant profile cannot take a platform profile's name, nor a platform
  profile a name a tenant uses. An unknown profile, another tenant's, or a disabled one is
  refused with exit 121 and recorded in the tenant's executions.

### The bug-analysis profile

The profile covers, for GitLab: merge requests, issues, pipelines and files, in one
group. `internal/core/policy_db_test.go` (`TestBugAnalysisProfile`) shows what it allows and
refuses with the real glab grammar; `examples/bug-analysis-profile.ps1` has these commands:

```sh
tg admin profile create --platform --name bug-analysis --description "Read merge requests, issues, pipelines and files in one group" --reason "bug analysis for GitLab"
tg admin policy rule add --platform --profile bug-analysis --effect allow --pack glab --command "mr *" --reason "bug analysis reads merge requests"
tg admin policy rule add --platform --profile bug-analysis --effect allow --pack glab --command "issue *" --reason "bug analysis reads issues"
tg admin policy rule add --platform --profile bug-analysis --effect allow --pack glab --command "ci *" --reason "bug analysis reads pipelines"
tg admin policy rule add --platform --profile bug-analysis --effect allow --pack glab --command "repo view" --reason "bug analysis reads files"
tg admin whitelist add --platform --profile bug-analysis --pack glab --kind repository --pattern "group/*" --reason "bug analysis in one group"
tg admin whitelist add --platform --profile bug-analysis --pack glab --kind group --pattern group --reason "bug analysis in one group"
TG_PROFILE=bug-analysis tg glab mr list --repo group/project
```

The glab grammar has no `issue` commands yet; `issue *` allows nothing until it has, and
is written so the profile does not change when they arrive. The grammar has no `glab api`
command either, so a project inside an API path can never be reached. `mr view`, `mr diff`,
`mr note list` and `mr approvers` take a merge request's iid (`42` or `!42`) or
a branch name, never a merge request URL (with or without `https:`), a host and a path, or
`owner:branch` (format `mr-ref`, exit 120): glab would take the project and host from such
a value instead of `--repo`. The profile's `repo view` rule does not cover the `repo`
templated reads below; add them by name if the profile should read file trees, files,
search code or commits. Its `mr *` and `ci *` rules do cover `mr diff`, `mr note list`,
`ci test-summary` and `ci test-report`.

### More GitLab reads (D156)

Dedicated glab commands, from glab v1.115.0's own flags:

```sh
tg glab mr diff [<iid> | <branch>] -R group/project [--raw]
tg glab mr note list [<iid> | <branch>] -R group/project [-t all|general|diff|system] [--state all|resolved|unresolved] [--file <path>] [-F json] [--jq <expr>]
tg glab mr approvers [<iid> | <branch>] -R group/project [-F json] [--jq <expr>]
tg glab release list -R group/project [-p 2] [-P 50] [-F json] [--jq <expr>]
tg glab release view [<tag>] -R group/project [-F json] [--jq <expr>]
tg glab label list (-R group/project | -g group) [-p 2] [-P 50] [-F json] [--jq <expr>]
tg glab ci list -R group/project [--updated-after 2025-01-01T08:00:00Z] [--updated-before 2025-01-08T00:00:00Z]
```

- The merge request is an iid or a branch (`mr-ref`); with none, the client's current
  branch is used, as for `mr view`. `mr diff --color` and `release view --web` are refused,
  and so is `release list --tag` (deprecated in glab: use `release view <tag>`). With no tag,
  `release view` shows the latest release.
- `mr approvers`, `release list` and `label list` are among glab's default reads (onboarding
  reviews and enables them). `mr diff` and `mr note list` are not: a diff and comments may
  hold code and secrets (risk medium); a large diff is cut at the 1 MB output limit (exit
  122). glab's `mr issues` is not offered: it lists the issues the merge request closes in
  any project the login can read, which the whitelist cannot bound.
- `ci list`'s times are UTC, written exactly `YYYY-MM-DDTHH:MM:SSZ` (format `utc-timestamp`):
  a bare date, an offset or a fraction of a second is refused (exit 120), as glab would
  refuse it. Adding the two flags changed `ci list`'s `schema_hash`, so on a core that loads
  this pack `ci list` is reviewed again before it runs.

### Files, trees and code search in GitLab (D138)

glab has no command that lists a project's files at a ref, prints one file or searches its
code, so the glab pack has three reads that each run **one fixed `glab api` GET endpoint**
(pack-format.md section 14). They are typed like any glab command:

```sh
tg glab repo tree [<path>] -R group/project [--ref main] [--recursive] [-p 2] [-P 100]
tg glab repo file <path> -R group/project [--ref v1.2.3]
tg glab repo search-code -R group/project --search "needle filename:*.go" [--ref main] [-p 1] [-P 20]
```

| Command | Runs | Risk |
|---------|------|------|
| `repo tree` | `glab api --method GET projects/<repo>/repository/tree?ref=..&path=..&recursive=true&page=..&per_page=..` | low |
| `repo file` | `glab api --method GET projects/<repo>/repository/files/<path>/raw?ref=..` | medium |
| `repo search-code` | `glab api --method GET projects/<repo>/search?scope=blobs&search=..&ref=..&page=..&per_page=..` | medium |

D156 adds seven more, the same way (pack-format.md section 14 has their endpoints):

```sh
tg glab repo commits -R group/project [--ref main] [--path src/a.go] [--author "Jane Doe"] [--since 2025-01-01T00:00:00Z] [--until 2025-01-08T00:00:00Z] [--first-parent] [--with-stats] [-p 2] [-P 100]
tg glab repo commit <sha> -R group/project
tg glab repo commit-diff <sha> -R group/project [--unidiff] [-p 2] [-P 100]
tg glab repo compare -R group/project --from main --to feature/x [--straight]
tg glab repo commit-mrs <sha> -R group/project [--state opened|closed|locked|merged] [-p 2] [-P 100]
tg glab ci test-summary <pipeline_id> -R group/project
tg glab ci test-report <pipeline_id> -R group/project [-p 2] [-P 100]
```

A `<sha>` is a commit hash, a branch or a tag (`git-ref`); `--since` and `--until` are UTC,
`YYYY-MM-DDTHH:MM:SSZ` (`utc-timestamp`). A revision range (`a..b`), `HEAD~1` or `@{-1}` is
refused: use `repo compare`. `repo compare` never compares from another project
(GitLab's `from_project_id` is never sent) and is not paged, so a large comparison is cut at
the 1 MB limit (exit 122); narrow it with `repo commit-diff`. Risk: `repo commit-diff` and
`repo compare` are medium (code); the others low. Commit lists and commits show authors' and
committers' email addresses. None of the seven is a default read.

- **What the agent controls:** only the values: the project (`-R`, or the git remote hint;
  a whitelisted repository, encoded `group%2Fproject`), a ref (`--ref`, format `git-ref`),
  a path inside the repository (format `repo-path`), the search text (at most 200
  characters), `--recursive`, and the page (`-p`) and page size (`-P`, 1 to 100). Each value
  is percent-encoded once into one segment or one parameter, so it can never add a path
  step, a parameter, a URL or one of glab api's `:fullpath` placeholders. Nothing left out
  is sent: GitLab's own defaults apply (the project's default branch, 20 per page).
- **What it cannot:** any `glab api` flag (`-X`/`--method`, `--paginate`, `-f`, `-F`,
  `--field`, `--raw-field`, `--form`, `--input`, `-H`, `--hostname`, `-i`, `--output`,
  `--silent`) is refused as an unknown flag, and `tg glab api ...` is still refused as an
  unknown command.
- **Review and enabling:** `repo file` and `repo search-code` show file content, which may
  hold secrets, so none of the three is among glab's default reads; a platform
  administrator reviews each and a tenant enables it as any other read. `tg glab repo file
  --help` prints the line that runs.
- **Output:** what GitLab answers, as glab api prints it: JSON for the tree and the search,
  the file's own bytes for `repo file` (cut at the pack's 1 MB output limit, exit 122).
  For a ref or path GitLab does not have, glab api prints GitLab's error body on standard
  output and a `glab: ... (HTTP 404)` line on standard error, and exits non-zero (read from
  glab's source; not yet verified against a real instance).

### Allowing a write (`glab mr create`) (D146 to D149)

**Built: the gateway's side and the `glab mr create` command in the
glab pack, tested on the fake backend; not yet run against a real GitLab.** Writes are denied by default. A write runs only when every step below is done, in mode 1 (local) for now; in docker mode a write is refused (exit 123). What each missing step answers:

| Missing | Exit | Message (start) |
|---------|------|-----------------|
| The switch | 121 | `denied: glab mr create is a write, and writes of glab are off on this core; a platform administrator turns them on with writes: {enabled: [glab]} in config.yaml, then restarts the core` |
| An exact rule at a layer | 121 | `denied: the platform policy does not allow glab mr create` (or `the tenant policy`, `the profile <name> policy`) |
| A write entry | 121 | `denied: the platform whitelist has no write entry for this pack and target kind, ...` |
| The enable | 121 | `denied: glab mr create is not enabled in tenant ...` |
| Under a scope token | 121 | `denied: glab mr create is a write, and a scope never covers a write; it runs only under your own session` |
| Docker mode | 123 | `glab mr create is a write, which runs only on a local core (mode 1) for now; ...` |

1. **The switch.** In `config.yaml` set `writes: {enabled: [glab]}` and restart the core.
2. **A token that can write.** glab needs a token with the `api` scope to create a merge
   request; the pack's reads ask for `read_api`, which cannot write (`tg connect` still asks
   for `read_api`, and says writes need `api`). In mode 1 the core runs glab with your own
   login (`glab auth login`), so it is that login's token that needs `api`. Give a token
   that can write only to a connection you mean to write with, and see threat model C13.
3. **Review** (platform administrator, once): `tg admin command review glab "mr create"
   --reason "..."`.
4. **Rules, at every layer.** An allow rule must name the command **exactly**; `*` and `mr *`
   never match a write, and the platform and the tenant (and the profile, if you use one)
   must each allow it. Put the rate limit on the platform's rule:
   `tg admin policy rule add --platform --effect allow --pack glab --command "mr create"
   --limits '{...}' --reason "..."`, then the same for the tenant without `--platform`. In a
   production environment a rule with no environment list does not match (D144): name the
   environment.
5. **Write whitelist entries**, at the platform and the tenant. The platform's, which is the
   ceiling and may name a whole group:
   `tg admin whitelist add --platform --pack glab --kind repository --pattern <project>
   --access write --reason "<why>"` (`<project>` may also be `group/*` here). Then the
   tenant's, without `--platform`: `tg admin whitelist add --pack glab --kind repository
   --pattern group/project --access write --reason "<why>"`. A tenant's or a profile's write
   entry is one exact project path (`group/*` is refused, `invalid_pattern`); `--env` and
   `--profile` work as for any entry. An entry with the default `--access read` never lets a
   write through, and a write entry never lets a read through: a project the agent should
   also read needs its read entry too. A platform with no write entry for glab refuses
   every write, even though its empty read whitelist sets no ceiling on reads. `tg admin
   whitelist list` shows each entry's `ACCESS`; remove one with the same flags,
   `--access write` included. Write entries never travel in a team bundle: an export
   leaves them out and says so, a bundle that carries one is refused, and an import keeps
   the write entries you have (bundles do not manage them).
6. **Enable, with a reason** (required for a write, at least 8 characters; without one the
   core answers `422 reason_required`): `tg admin command enable glab "mr create" --reason
   "..."`. With the switch off the enable is refused (`409 operation_not_available`), and a
   team bundle, onboarding (`tg connect`) or a policy file never enables a write; an export
   never carries a write's switch and says on standard error how many it left out ("1
   enabled write command(s) left out"; `write_switches_skipped` with `--json`). The rules it
   needs do travel.

A scope never covers a write: `tg scope create` with `glab mr *` is created and covers the
reads only; a scope that names `mr create` itself is refused.

Then, with the branch already pushed by hand (the command never pushes):

```sh
tg glab mr create -R group/project -s my-branch -b main -t "Title" -d "Two
lines" [--draft] [-l label] [-m milestone] [-a username] [--reviewer username]
```

`-R` (the project, `group/project` with no dot in its first segment, so no host), `-t` and
`-s` are required; the project never comes from the git remote. Each of `-l`, `-a` and
`--reviewer` takes one value and may be repeated (a comma is refused: glab would split it),
up to 20 labels, 5 assignees and 5 reviewers (D152; one more is refused, exit 120).
The core runs glab with the list rebuilt from what it checked, the head project and `--yes`
added in front: `glab mr create --head group/project --yes --repo group/project --title Title
--description <the two lines, as one argument> --source-branch my-branch --target-branch
main`. Every other flag
of glab mr create is refused before anything runs (exit 120, `unknown_flag`): `--push`,
`--fill`, `--web`, `--description-file`, `--template`, `--recover`, `--auto-merge`,
`--related-issue`, `--copy-issue-labels`, `--create-source-branch`, `--remove-source-branch`,
`--squash-before-merge`, `--allow-collaboration`, `--no-editor`, `--signoff`, `--wip` and
`--target-project`; `--head` and `--yes` are the gateway's (`forbidden_flag`), and `mr new`
(glab's alias) is not a command.

On success it prints the merge request's address, and `tg history --last 3` shows what it
made after the reason (`[made group/project!42]`; the API's `result_ref` and `result_url`),
with the description in the arguments as `[content: N bytes]` (the log keeps its length and
digest, never its text). The description is up to 8,192 bytes, may hold line breaks and tabs,
and may not have a line that starts with `/` (a GitLab quick action) or be a lone `-`.
Assignees and reviewers are allowed and **notify those people**; `--draft` is the agent's
choice. tg offers no merge, no push, no editor and no file arguments. If a run is stopped
before it finished (its time limit, the output limit, or the client gone), the merge request
may exist, and the gateway says so: `... was stopped before it finished, so what it was making
may exist: check with tg glab mr list on repository group/project before running it again`
(add `--source-branch my-branch` to narrow it).

### Approving a write (D153)

**Built; the twg write commands themselves are not in the pack yet.**
Some writes need a person's approval before they run: those an `approval` rule names (the
twg writes for now); `glab mr create`, under its plain allow rules, does not. A
write that needs one does not run the first time. It exits **125** with empty output, and a
pending request is stored. What an agent prints:

```text
tg: approval pending ap_...: twg confluence content update on page 123 needs a person's
approval; ask them to run tg approve ap_... in their own terminal, then run exactly the same
command again (same files, same contents) within 15 minutes
```

You, the person, then:

1. `tg approvals` lists the pending requests (id, command, target, person, how long they
   have left); `--all` lists every state, `--output json` one JSON object per line.
2. `tg approve ap_...` shows tenant, environment, connection and site, the command, the
   target and the second target (the Jira project or the page), each content value and file
   (flag, name, size, SHA-256), the risk, the rule that asked for approval, the client and the
   times. Then it always pages through what goes out, 40 lines at a time (Enter goes on, `q`
   stops and approves nothing): the arguments the backend would receive, one per line and
   quoted (so `"ABC-1 --site other"` is one argument, not a flag), and the full text of each
   content value. Control characters, line separators, bidirectional and other invisible
   format characters, bytes that are not UTF-8 and the backslash are shown escaped. tg keeps
   the arguments and the text under `TG_HOME/approvals/<id>/` until the request is decided
   or expires, and checks them against the request's hashes before showing them: if they
   changed, the request cannot be approved, only rejected. **Read it: the text is what goes
   out.**
3. After the last page, to approve, type the **last four characters** of the id (in either
   case); anything else leaves it pending (exit 1). To refuse, run
   `tg approve ap_... --reject --reason "why"` (at least 8 characters; no paging).
4. The agent runs exactly the same command again, with the same files and contents. Any
   change (a word, a file, another connection or environment) is a new request. One
   approval allows one run; a pending request expires after 60 minutes, an approved one if
   it is not run within 15 minutes.

`tg approve` works only in a terminal (standard input and error; exit 2 otherwise), and not
under a scope token (`TG_SCOPE`, exit 121): an agent cannot approve through a pipe. In mode 1
you are the person the agent runs as, so this is a guard-rail, not a boundary (threat model
C30): keep the harness rule that stops an agent from running `tg approve`
(`examples/claude-code-settings.json`, the deny list: `Bash(tg approve*)`,
`Bash(tg.exe approve*)`, `PowerShell(tg approve*)` and `PowerShell(tg.exe approve*)`, which
also cover `tg approvals`). Only you (the person who made
the request) and an administrator of the tenant may read or decide a request. A person may
have 20 requests pending in a tenant at most (exit 122 after that). The approval effect is
also in the policy as a rule (`--effect approval`, below) and is never carried by a team
bundle: an export leaves the tenant's approval rules out and says how many, and an import
keeps every approval rule of the tenant's current version, after the file's rules (the plan
lists them under "Approval rules: N kept"), so each core keeps its own. `tg simulate` and `tg admin policy test` answer `approval` (exit 125) for such a
write and make no request; `tg <pack> --help` marks it "(needs approval)".

A flag a pack marks `side_effect_free` (a dry run, such as twg's `confluence content update
--dry-run` once a person has checked it in a sandbox) makes the write need no approval; the
execution says `dry_run`. No shipped pack marks one yet.

### Allowing a Jira or Confluence write (D153)

**Arriving: being built; the twg write commands are not in the pack yet. Built: the
secondary write entries in step 4, and the file rules in step 5 (tg reads and writes the
files; twg's file flags arrive with its write commands).** Everything for a
glab write above applies (the switch, review, an exact rule at every layer, a write whitelist
entry, the enable with a reason), with these differences:

1. **The switch:** `writes: {enabled: [glab, twg]}` in `config.yaml`, then restart the core.
2. **Review and enable** each twg write you mean to use, with a reason, as for `mr create`:
   `tg admin command review twg "confluence content update" --reason "..."`, then `enable`.
3. **Rules with the effect `approval`.** For now, every twg write has an approval rule
   at the platform and an allow rule at the tenant (every layer must grant; if any layer's
   deciding rule is an approval, the run needs approval): `tg admin policy rule add
   --platform --effect approval --pack twg --command "jira workitem comment create"
   --limits '{...}' --reason "..."`, then `--effect allow` for the tenant. A rule with the
   effect `approval` is exact for a write, like an allow, and matches no read. A plain allow
   at every layer (no approval rule) skips the approval for that command, which is your
   decision to make per command, not per target.
4. **Write whitelist entries for the site, the project and the page.** The site first, then
   the second target inside it, with `--parent <site>`:

   ```sh
   tg admin whitelist add --pack twg --kind site --pattern jira.example.test --access write --reason "..."
   tg admin whitelist add --pack twg --kind project --parent jira.example.test --pattern PROJ --access write --reason "..."
   tg admin whitelist add --pack twg --kind page --parent wiki.example.test --pattern 123456 --access write --reason "..."
   ```

   A tenant's or profile's write entry is one exact key or page id (no `*`: refused with
   `422 invalid_pattern`); the platform's entries for tenants may use `*`, the ceiling form
   `tg admin whitelist add --platform --pack twg --kind page --parent wiki.example.test --pattern "*" --access write --reason "..."`.
   A page: `tg admin whitelist add --pack twg --kind page
   --parent site.example.test --pattern 12345 --access write --reason "<why>"`; a project:
   `--kind project --pattern PROJ`. A write in a site needs the site entry and the project or
   page entry at every layer; a write that names no project or page is refused
   (`missing_secondary`). A Jira write names its project through the issue key
   (`PROJ-12`, not a bare number); a Confluence content update needs an entry for the page
   it changes, and a create for the `--parent-id` page it goes under.
5. **Files, not inline text, for Confluence.** `--body-file` and `--edits-file` take a file,
   and `--output-file` writes the result to one, only inside the working folder or
   `%TEMP%\tg-files` (Linux `$TMPDIR/tg-files`; tg does not make it). The working folder does
   not count when it is your profile folder or above it, a dot folder inside your profile
   (`~\.docker`, `~\.claude`, `~\sub\.hidden`; a repository's `.claude\worktrees` outside the
   profile is fine), a drive root, `TG_HOME` or above it, or tg's own folder: work from a
   project folder, or use `tg-files`. A file may be at most 2 MiB, valid
   UTF-8 text (or JSON for `--edits-file`) with an extension `.html .htm .md .txt` (`.json` for
   `--edits-file`), with no dot folder or file in the path (`.git`, `.env`), no Windows short
   name (`CLAUDE~1`: refused on purpose, give the long name), no link, junction or hard link; an output goes to `.json` or `.html`, in a folder that exists, replacing a
   file there but never a folder or link. Confluence
   inline `--body` and `--edits` are refused. tg refuses a file it may not use before anything
   is sent (exit 120, `tg: refused (file): <flag>: <rule>`). `tg approve` shows each file's
   name, size and SHA-256, and the text; changing the file, or naming another, after approving
   makes a new request.
6. **Jira first cut:** summary, description, type, priority, up to 20 labels and one assignee.
   `--reporter`, `--parent`, `--field`, `--fields-json` and the visibility flags are refused
   (exit 120), so a transition that needs fields fails for now.

Sandbox first: `confluence content update --dry-run` needs no approval only after a person
has checked, in a sandbox space, that it makes no version. Until then it asks like any other
write. The design is architecture.md section 10.1, "Twg writes", and the threat model's A25,
A26, B11 and C30.

## Environments

An environment (dev, UAT, production) is one entry in the gateway's own list, which a platform
administrator manages (decisions D81 to D83). Connections, rules, whitelist entries and
scopes belong to an environment; packs whose targets have none (glab) ignore it.

- **Id and label.** Each environment has an **id**, ten lower-case letters and digits
  (`e7k2q9m4xa`) that the core makes, that never changes and is never given to another
  environment, and a **label** (`UAT`), the name people see and type, which a platform
  administrator may change. Everything the gateway stores names the id.
- **Naming one.** Wherever you type an environment (`tg --env`, `TG_ENV`, `--env` on the admin
  commands, `tg connect`, `connect.yaml`) the id or the current label works, the label with
  case ignored. **Use the id in scripts and files**: a label can be changed, and then the old
  one no longer matches. A name the core does not know is refused with the environments it
  has: `no environment "x" on this core; this core has: UAT (e7k2q9m4xa), ...`.
  Reading is by label: connections, rules, whitelist entries, scopes and `tg admin policy test`
  print the label (`UAT`, or `UAT (retired)`), `-` for none; `--json` also carries the id.
- **A new core has none.** Import your team's policy, which brings the team's list with the
  same ids (see "Share a team policy"), or add them: `tg admin environment add --label UAT
  --reason "..."` prints the new id. Until there is one, anything that needs an environment
  (a connection for a pack with environments, `tg connect`, an environment-bound rule) says so
  and how to add one; rules without an environment work.
- **Changing them** is for platform administrators, each change with a reason, kept in the audit
  log: `tg admin environment label|describe|production|move|retire`, or the admin UI's
  **Environments** page (Platform; only platform administrators see it). `production` is a
  mark shown wherever the environment appears; policy decides what runs.
- **Retiring.** A retired environment can no longer be named or chosen, is never changed,
  restored or deleted, and keeps its label in history (shown with a "retired" mark); its label
  may be given to a new environment. The core refuses to retire one while anything uses it: an
  active connection in any tenant, a rule or whitelist entry in a current policy version, or a
  scope that is neither revoked nor expired. The refusal counts each kind and names the
  tenants. Disable or move those first; older policy versions, executions and disabled
  connections do not count.
- **Upgrading an existing core.** Copy its state folder first. On its first start after the
  upgrade the core gives environments that still have the old long ids the short form, and
  records the change in the audit log; from then on only the short form is accepted.

## Share a team policy

Each developer runs their own core, so a team shares its policy as a file (a team policy
bundle, `tg-team-policy/v1`, D77 and D79): a team lead exports their tenant's policy, the
team keeps the file in git and reviews changes to it in merge requests, and each member
imports it into their own core. The file travels only by git: the core never fetches one,
and never reads a path (the client reads the file and sends its text).

**The lead exports and commits it.**

```sh
tg admin policy export --out team/tg-policy.yaml --note "merge request and pipeline reads"
git add team/tg-policy.yaml
git commit -m "tg team policy: merge request and pipeline reads"
```

`export` writes the text exactly as the core made it, to `--out` (an existing file is
refused unless `--force`) or, without `--out`, to standard output. It prints the text's
hash, `sha256:<64 hex digits>`, on standard error, on a line of its own: put it in the
merge request so members can check they import what was reviewed. The bundle's name is
the tenant's name in lower case with dashes (`--name` gives another: 1 to 64 lower-case
letters, digits, dots, dashes and underscores), its version is the number of the policy
version exported, and `--note` is one line of up to 500 characters. The same policy
always gives the same text and hash.

- Use `--out`. A PowerShell redirect (`> file`) may write another encoding (Windows
  PowerShell writes UTF-16), which the import refuses.
- The hash is over the text with CRLF line endings read as LF, so a copy that git checks out
  with CRLF line endings (`core.autocrlf` on Windows) has the lead's hash; any other change,
  a trailing space or a comment, gives another.

**What travels and what never does.** The bundle holds the tenant's current rules and
whitelist entries (for the tenant and for its profiles; a profile by name, an environment as
`{id, label}`), the team's environment list (`environments`: every active environment of the
exporting core, with its id, label, production mark and description), the tenant's own profiles (name, description, status), the commands it has
enabled (pack and path), the packs it uses (each with this core's content hash, for
information), and its active connections as `connections_wanted`: name, pack and
environment only. It never holds a host, a credential or a reference to one, a secret,
a person, a membership, a target, runtime state such as scopes or executions, or the
platform's policy. Rules for one person are left out (`export` says how many): person
ids belong to one core. Write whitelist entries (`--access write`, D146) are left out too,
and counted the same way: a bundle never carries one (a file with `access: write` is
refused), so each is added on the core it is for. A policy with write entries exports the
same text as without them.

**A member pulls, reads the plan, and imports.**

```sh
git pull
tg admin policy import --file team/tg-policy.yaml --dry-run
tg admin policy import --file team/tg-policy.yaml --sha256 <hash from the merge request> --reason "platform team policy, version 12"
```

**On a new core: import first, then connect.** Start a fresh core and add no environments
yourself; import the team's file (dry run, then the import); then run `tg connect` for each
pack and environment the plan lists, pressing Enter at the whitelist question (the team's
picks are already there when the lead exported them; a pick you add here is dropped by the
next import unless it is in your personal file, below; a team file with no whitelist for a
pack and environment leaves that connection at `needs_targets` until something is picked); then, if you like, a second `--dry-run`, which should say
`REMOVED: nothing` and show every command `already enabled`. The other order fails: a pack
with environments cannot be connected before the import creates them (`unknown_environment`),
and an environment you add by hand with a team label stops the import (`label_taken`). If
you added one, start again with a fresh state folder.

The import goes into your selected tenant (`--tenant` for another), and needs a tenant
administrator; the file never names a tenant. It first asks the core for a plan and prints
it; every value in it is printed with control characters replaced, never raw.

- **Replace only.** The import makes one new policy version holding exactly the bundle's
  rules and whitelist entries, so every current rule and entry the bundle does not hold is
  dropped. The plan lists those first, under `REMOVED`, rules for one person among them.
  Write whitelist entries (`access write`, D146) are the exception: bundles never carry
  them, so they do not manage them, and the import keeps every one you have unchanged (the
  plan lists them as `kept (write entries are not managed by bundles)`).
  To keep one, ask the lead to put it in the bundle, or add it again after the import.
  This includes the rules and whitelist picks `tg connect` makes: the lead exports after
  running `tg connect` for every pack and environment, so the file carries each
  `allow <pack> "*"` rule and the picks. A file without them works on the first import (connect
  adds the rule) and then, on the next import, drops the rule, and every command of that pack
  is denied.
- Then the rules and entries added (and how many are kept), the profiles to create (an
  existing profile of the same name is used and never changed; the plan says how it
  differs), the commands to enable, those refused (a command that is not a read, prints a
  credential, or is new, changed, removed or unknown in this core's catalog: it stays off, and the
  rest of the import goes ahead), and the commands left enabled: an import switches no
  command off. On a new core every command is new in its catalog, so the first import
  refuses them all (`review_required`); that is expected, and `tg connect` reviews and
  enables them.
- Connections the bundle wants that this core lacks, each with the `tg connect` line that
  adds it (`tg connect glab --name glab-main`, with `--env <label>` for a pack with
  environments); you type your own host and secret there
  (see "Connect a backend"). An import creates no connection.
- Packs that differ from the exporting core's or are not loaded here, and a warning for
  each allow rule your platform's policy makes inert: such a rule is stored, and allows
  nothing.

**Environments come first in the plan.** Each environment the file lists is matched by its id:

- one this core has: `exists here`, with this core's label. Where the file labels it otherwise
  or marks production otherwise, the plan says so in capitals (`DIFFERS: the team file calls it
  "dev" and does not mark it production; the import changes neither`): an import never changes
  a label or a mark, and every rule line names the environment by this core's label.
- one this core lacks: `WILL BE CREATED` with the file's id, label, description and mark, at
  the end of the list. Only a platform administrator may create an environment (on your own
  core you are one); for anyone else the plan says `NEEDS A PLATFORM ADMINISTRATOR` and the
  import is refused (`platform_admin_required`).
- one this core has retired, or a new one whose label an active environment here already has,
  stops the plan (`environment_retired`, `label_taken`), naming both.

**Line endings in git.** The import checks the sha256 of the file's text with CRLF line endings
read as LF, so a checkout that converts line endings (`core.autocrlf=true`, common on Windows)
still matches; any other change does not. To keep the file exactly as exported anyway, give the
team repository a `.gitattributes` line such as `team/tg-policy.yaml -text`.

**Your own additions: the personal file.** Keep what only you need in a file of your own in
the same format, kept out of git (add it to `.gitignore`), and import it with the team's:

```sh
tg admin policy import --file team/tg-policy.yaml --local my-tg-policy.yaml --dry-run
tg admin policy import --file team/tg-policy.yaml --local my-tg-policy.yaml --reason "team policy v12 and my reads"
```

It only adds: rules (deny rules too), whitelist entries, profiles of its own (a team profile's
name is refused) and enabled commands, after the team's; it cannot remove or change anything
of the team file's, and lists no wanted connections. It may list the environments it uses (by
id, with the team file's label for any the team file lists). In the plan its lines are marked
`(yours)`; a line the team file already has is left out, not refused, and listed under
`Skipped from your personal file ... already in the team file`. Both files are bound to the
plan: `--local-sha256` checks the personal file as `--sha256` checks the team file, and a
file that changed since that hash was taken is refused (`sha256_mismatch`). The version's
reason names both: `import team policy <name> v<version> with personal policy <name>
v<version>: <your reason>`. Your file is your own policy within the same ceiling: it gives you
nothing the platform's policy does not allow.

`--dry-run` stops after the plan and writes nothing; it needs no reason and no terminal.
Without it, the import asks `Import this into <tenant>? [y/N]`, so standard input and
standard error must be a terminal; `--yes` imports without asking, for a script that has
read the plan. `--sha256` (with or without `sha256:`) refuses a file with another hash
(`sha256_mismatch`). The core refuses a file that is not a valid bundle (`invalid_bundle`,
each problem on its own line): more than 256 KiB, not UTF-8, an unknown field, a YAML
anchor or alias, a control, line-separator, bidirectional-formatting or other invisible
format character (zero-width space, byte order mark and the like, D151; one byte order
mark at the very start of the file is accepted as an encoding mark) anywhere
(comments included), an `approval` rule or a rule for a person. A rule or entry this core
would refuse stops the import with the rule's place in the file (`rules[3]: ...`), and
nothing is written.

The plan is bound to the import: if the tenant's policy changes between the plan and your
answer, the import is refused (`version_conflict`) and nothing is written; run it again to
read the new plan. A done import prints the new version number, the profiles created and
the commands enabled and refused. It is recorded as `policy.bundle.import`, with the
version's reason `import team policy <name> v<version>: <your reason>`. To undo it, make
the previous version current again with `tg admin policy rollback <n>`; profiles it
created and commands it enabled stay.

## Handing a scope to a subagent

A parent agent that starts a subagent can give it less than it has itself: a scope.

```powershell
tg scope create --allow "glab mr list" --allow "glab mr view" --target "glab repository group/*" --ttl 30m --max-calls 50
```

It prints the scope, its token once, and the line that hands it over:

```
token (shown once): tg_scope_...
set it for the subagent, and only for the subagent:
  $env:TG_SCOPE = 'tg_scope_...'
```

Put that line in the subagent's environment (its brief or the shell it runs in), not the
parent's. With `TG_SCOPE` set, `tg` sends only that token.

- **What the subagent can do:** the commands the scope's patterns cover, on the targets
  its patterns match (when it lists targets for a pack, a target kind it lists none for
  reaches nothing), in its environment (for packs that have environments), until it
  expires or runs out of calls. Everything else the parent's session allows still applies
  too: policy, the profile, the whitelists, constraints and limits. `tg glab --help` lists
  only what the scope allows.
- **Narrow only.** Every part is checked against the parent when the scope is created, and
  a wider one is refused whole: a command the parent may not run (or a pattern such as
  `glab *` that covers one), a target outside its whitelists, another environment, a
  longer life, or more calls than a parent scope has left. Without `--ttl` a scope lives
  an hour and without `--max-calls` it has 100 calls, both cut to what the parent has
  left. A subagent can create a narrower scope for its own subagent the same way.
- **What a scope token cannot do:** change anything. It can read what applies to it (`tg
  whoami`, `tg catalog`, `tg simulate`, `tg history`, `tg policy show`, `tg whitelist show`,
  `tg scope show`, below) and `tg admin whoami`; every other `tg admin` command is refused,
  reads included.
- **Ending it.** `tg scope revoke <id>` (the parent, or a tenant administrator) revokes the
  scope and every scope created from it at once. `tg scope list` and `tg scope show <id>`
  show calls used and status. A revoked or expired token is refused (exit 121), and the
  client does not try another token.
- **Records.** Every command run under a scope is recorded with the person, the parent's
  session and the scope; creating and revoking scopes are audit events.
- **Check it first:** `tg admin policy test --scope <id> glab mr list --repo group/project`
  decides as the scope's token would, without spending a call.

**In local mode a scope is a guard-rail, not a hard limit.** The subagent runs as you, in
your shell: it can read `core.json` and `sessions.json`, or unset `TG_SCOPE`, and act with
the parent's rights. A scope keeps an obedient or mistaken subagent inside what it was
given; it does not stop one that sets out to get around it. A harness hook that forces the
scope onto every call is later work.

## Keep agents on tg

In local mode and local Docker mode nothing stops an agent from running the real `glab`,
`sf`, `twg` and the others directly. It would skip tg's policy, whitelist and log. Five
steps keep it on tg, from the weakest to the strongest.

- **Tell the agent.** `examples/claude-code-instructions.md` holds a short block for the
  project's `CLAUDE.md` (or your user `CLAUDE.md`): use `tg <pack> ...` for GitLab,
  Salesforce, Atlassian and Grafana, find commands with `tg catalog`
  (with `--env` after the words for a pack with environments), and on a
  refusal (exit 120 to 124) stop and tell the person instead of retrying or working around
  it; on exit 125 (approval pending, D153) ask the person to run `tg approve <id>` in their
  own terminal, never run it itself, and then run the same command again. It steers an
  obedient agent; the next step refuses the raw tools.
- **Permission rules.** `examples/claude-code-settings.json` is a Claude Code `permissions`
  block that allows `tg` and denies the raw tools the packs run (`glab`, `sf`, `twg`, `gcx`,
  `rd`, `m365`, `sqlcmd`, `psql`, `consul`, with their Windows names), for both of Claude Code's shell tools, Bash and
  PowerShell. It also shows how to deny `node` running a skill script that reaches the same
  systems (`example-skill.mjs`) and an MCP server that reaches them (`gitlab`,
  `example-mcp-server`; the names must match your own MCP configuration, `/mcp` lists them). It denies `tg approve` too (`Bash(tg
  approve*)`, `PowerShell(tg approve*)`, and the same with `tg.exe`, D153), so an agent
  cannot approve its own write.
  Merge it into the project's `.claude/settings.json` or your user settings;
  `examples/claude-code-settings.md` says how. An agent that tries `glab mr list` is refused
  and goes back to `tg glab mr list`.
- **They are a guard rail, not a wall.** The rules match the command line Claude Code sees.
  An agent can still reach a tool through its full path, `bash -c` or `pwsh -c`, a script it
  writes and runs, or an interpreter, and a person who allows such a command by hand opens
  the same door. A hard block needs a PreToolUse hook or Claude Code's sandbox. Treat the
  rules as a way to stop mistakes and obedient agents, as with a scope (above).
- **The strongest step: sign the raw tool out.** Once tg holds a connection's login (you gave
  it the secret in `tg connect`), sign the same login out of the tool on your machine, so a
  direct call finds no credentials: `sf org logout` (with `--target-org <org>`, or `--all`),
  `m365 logout`, `twg logout`. For `glab`, `gcx` and `rd`, sign out with the CLI's own logout
  command. Do this only after the tg connection works, and only where you can sign in to the
  tool again. A connection that uses the host login ("your own login", mode 1) runs on the
  tool's own login, so signing out would stop tg too: this step is for connections whose
  secret tg holds itself (an env file, the credential store or the volume).
- **Remove direct MCP entries.** The permission rules above deny the common server names,
  but removing the entry is stronger: if the agent's MCP configuration lists a server for the
  same system (a Grafana or GitLab server, say), remove the entry, so the agent reaches the
  system only through tg. A server under a name the rules do not list is not denied. An MCP
  pack whose server runs with `node` has no command a rule can name; the MCP entry or the
  script rule is the way in.

**Other harnesses (Kiro, Copilot):** no rules ship for them yet. Add the equivalent by hand:
allow `tg`, deny the same tool names in that harness's own rule or hook mechanism.

What stays accepted: an agent that sets out to get around the rules can, and the gateway
cannot tell (threat model A8). Only modes 3 and 4, where your machine holds no credentials
for the tools, are a boundary.

## What an agent may do, and why (D58)

An agent can find out for itself what it may do, without a person opening the admin UI.
Every one of these commands is read-only, takes `--output text|json`, and works the same
with `TG_SCOPE` set (the core then answers only for that scope, its session's profile and
the scopes above it) and without it (for your session's tenant and profile):

```powershell
tg whoami                                   # person, tenant, profile, scope, calls left, expiry, environment
tg catalog search "merge request"           # the commands you may run, with summaries
tg catalog describe glab mr list            # usage, arguments, flags, targets, free-form mark, limits
tg simulate glab mr list --repo group/project   # the decision and the rule that made it; runs and spends nothing
tg history --last 10                        # your own executions (a scope: its own and its children's)
tg policy show --pack glab                  # the rules that apply to you
tg whitelist show                           # the whitelist entries that apply to you, and your own scope's targets
tg scope show                               # your scopes (a scope: itself and the scopes made from it)
```

For a pack with environments, give the environment with `--env`: after the words
(`tg catalog describe gcx datasources list --env dev`) or, as for a pack's command,
before `catalog` (`tg --env dev catalog describe gcx datasources list`); the two mean the
same, and both at once is refused as given twice. `TG_ENV` applies when neither is given. Of
tg's own commands only `catalog` takes `--env` before its word; the others refuse it there
with a message of tg's own.

The core narrows every answer; the client filters nothing. A scope token never sees a
sibling's or its parent's history, the tenant's full rule or whitelist lists, or the
platform's policy (only platform administrators read that; `tg simulate` still names a
platform rule when it is the one that decides). Nothing these commands do is recorded:
like the admin API's reads and `--help`, they write no audit event and no execution row.

### `tg mcp`: the same reads as MCP tools

An agent whose client speaks MCP can use the same reads as eight fixed tools:
`whoami`, `catalog_search`, `catalog_describe`, `simulate`, `history`, `policy_show`,
`whitelist_show` and `scope_show`. The list never grows with the packs or commands, no
tool changes anything, and no tool runs a backend command. `tg mcp` is a stdio server that
the MCP client starts; it takes the scope token from `TG_SCOPE` only (never an argument or
a tool parameter), refuses to start without a usable one, and answers every call for that
scope alone. Create the scope first:

```powershell
tg scope create --allow "glab mr list" --allow "glab mr view" --target "glab repository group/*" --ttl 8h --max-calls 500
```

**Claude Code**: add the server with `claude mcp add`, at local scope so the token stays
out of the project's checked-in `.mcp.json` (invented path; paste the token `tg scope
create` printed):

```powershell
claude mcp add tg --scope local -e TG_SCOPE=<token from tg scope create> -- C:\tools\tg\tg.exe mcp
```

That records the same as this entry under `mcpServers` in a configuration file Claude
Code reads:

```json
{
  "mcpServers": {
    "tg": {
      "type": "stdio",
      "command": "C:\\tools\\tg\\tg.exe",
      "args": ["mcp"],
      "env": { "TG_SCOPE": "<token from tg scope create>" }
    }
  }
}
```

**Kiro**: in `~/.kiro/settings/mcp.json` (the user's), or `.kiro/settings/mcp.json` in a
workspace that is not checked in, with an invented path:

```json
{
  "mcpServers": {
    "tg": {
      "command": "C:\\tools\\tg\\tg.exe",
      "args": ["mcp"],
      "env": { "TG_SCOPE": "<token from tg scope create>" },
      "disabled": false
    }
  }
}
```

- The token sits in the client's configuration file in plain text: keep that file out of
  git (Claude Code's `--scope local`, or a user-level file, not a checked-in `.mcp.json`),
  give the scope only what the agent needs, and a lifetime and call budget to match. When
  it expires or is revoked, every tool answers with the error `scope_unusable` and `tg mcp`
  keeps running; create a new scope and restart the server in the client.
- `tg mcp` writes only JSON-RPC to standard output and one start line to standard error.
  It finds and starts the local core like any `tg` command (`TG_HOME` chooses the state
  folder). It exits 121 when it refuses to start (no scope token, not a scope token, or
  one the core refuses), 2 when given an argument, 0 when the client closes its input, and
  1 when the client sends a message larger than 1 MiB.
- The `simulate` tool sends no hints: `tg mcp`'s working folder is the MCP client's, not
  the folder an agent's command would run in, so it never reads a git remote. Name the
  target explicitly (`--repo group/project`); a command left to take it from the git
  remote is refused (`target_missing`) with a message that says so. `tg simulate` in a
  shell sends that folder's hints, as a command would.
- Tool results hold data from packs, policies and history (summaries, reasons, error
  text): data for the agent to read, not instructions to follow.

## Signing in to the admin UI

```powershell
tg ui                # opens the admin UI in your browser, signed in as you
tg ui --no-browser   # prints the address instead
```

`tg ui` starts the core if it is not running, asks it for a sign-in code with the core's
own token (the way the client asks for a session), and opens
`http://127.0.0.1:<port>/#/sign-in?code=<code>`. When it cannot open a browser, or with
`--no-browser`, it prints that address: open it in a browser on the same machine.

- **The code works once, within a minute.** The core keeps only its hash, in memory, bound
  to you and to that core; a stopped core forgets it. A used, expired or wrong code shows
  the signed-out screen; run `tg ui` again. When 10 attempts with a wrong code have failed
  within the last minute, the core refuses every sign-in, and `tg ui` says so (exit 122).
  The minute slides: sign-in stays blocked for as long as failures keep coming at that
  rate, which means something on this machine is guessing codes. Find and stop it, then run
  `tg ui` again.
- The address carries the code after `#`, which a browser never sends to a server; the UI
  removes it from the address bar at once and exchanges it (`POST /api/v1/auth/exchange`)
  for a session token of client kind `admin-ui`, kept in the tab's `sessionStorage` and sent
  as a bearer token. The core sets no cookie. The session lives 12 hours and is revoked like
  any other (`/scopes` in the UI, or `POST /tenants/{id}/sessions/{id}/revoke`).
- In the UI you act as yourself, with your roles in every tenant, as `tg admin` does.
- `tg ui` refuses to run when `TG_SCOPE` is set (exit 121): a subagent's shell cannot open
  the admin UI.
- The core stops after `idle_timeout` with no requests; the UI then says it cannot reach the
  gateway. Run `tg ui` again.
- The core serves the UI at `/`, its files under `/assets/`, and the brand at `/brand/`
  (`ui.brand_dir`, "Configuration"), without a token, on the same address as the admin API
  and the agent endpoints. Only the core's own origin may call the admin API from a page.

## Tenants and connections

- **You** are the operating-system user the core runs as. The database holds your
  account's stable identifier (the SID on Windows, the uid on Linux) and its name; neither
  is written to a log.
- **Choosing a tenant.** Each request uses `TG_TENANT` (a tenant id or name) when it is
  set, otherwise your default tenant. `tg use <tenant>` sets the default; `tg use` shows
  it. A tenant you are not a current member of is refused with exit 121, the same way
  whether it exists or not, and the attempt is recorded in that tenant's executions (or in
  your default tenant when it does not exist).
- **Agent kind.** `TG_CLIENT` is `claude-code`, `kiro` or `other` (the default; anything
  else counts as `other`).
- **Sessions**. The first command in a shell asks the core for a session token
  for its tenant, profile and agent kind, with the core's own token, and keeps it in
  `sessions.json`; later commands send it. A session lives 12 hours; the client replaces
  one that is about to expire, was revoked, or no longer matches the shell's selection (for
  example after `tg use`), without being asked. Every execution records its session.
- **Connections** belong to a tenant: one tenant's link to one pack, with an upstream
  host, a credential reference, and a pin to a backend version. A CLI pack's connection
  uses `host` (your own login); an MCP pack's, or a CLI pack's that declares credential
  variables (gcx, rd), may name an `os_store` or `env_file` reference whose variables
  the pack takes, and must when the pack needs one (`credential_required`). A tenant has at most one active connection per pack and
  environment, except for a pack whose connection host is a target (sqlcmd's and psql's
  server, twg's site, consul's server): it may have one **per host** in each environment, and
  a second one on the same host is refused (`connection_exists`). A connection may carry
  the settings its pack declares (sqlcmd's `encrypt`, D140), set with `--settings`.
- **Choosing the environment.** Each command chooses its connection before it is parsed:
  `tg --env <env> <pack> ...` (before the command word; the environment's id or label), else `TG_ENV`, else the tenant's
  connection for the pack with no environment. No connection, or more than one, is refused
  with exit 123 and a message naming the environments that have one; the gateway never
  guesses. A pack whose targets have no environments (glab) refuses `--env` and ignores
  `TG_ENV`. With several connections of a pack whose host is a target in the environment,
  the host the command names picks one (`-S` for sqlcmd, `-h` for psql, `--site` for twg); a
  host with no connection there is denied with exit 121, naming the hosts that have one.
- **Version pins.** `tg admin pack list` shows each pack's backend versions. A new
  connection pins the host CLI's version as detected when the core started. The core reads
  that version at start only for a pack some connection uses (or with more than one
  grammar); a CLI that is merely on `PATH` is not run then, and its version is read when its
  first connection is added, so `tg admin pack list` shows no host version for it until
  then. **The version is read in the background**: the core answers as
  soon as it has started, without waiting for any version probe, and `core.log` says "its
  version is read in the background", then the version ("read at start, in the
  background"). A command for that pack, adding a connection for it, onboarding and
  `tg admin pack list` wait for its probe to finish (at most the probe's limit) instead of
  failing; a command for another pack does not wait. `tg status` does not show packs, so
  nothing there says a version is still being read; `core.log` does. Each pack has its own
  probe limit, `executable.version.probe_seconds` in `pack.yaml` (15 s unless the pack sets
  one; sf sets 60, because a cold sf, node loading its files, can take longer than 15 s).
  A version probe that times out or finds no version records the
  version as `unknown`, and **a connection is never pinned to `unknown`**: adding or
  updating a connection reads the version again first, and is refused (422
  `backend_version_required`, "could not be read") if it still cannot be read. After a
  failed probe at start, the first command that needs the pack (also one that was waiting
  for that probe) reads it again, once
  (logged "read again after the last probe failed"); if that fails too, commands are
  refused (exit 123) without probing again until a connection is added or updated, or the
  core restarts. A connection pinned to `unknown` before this rule moves, at start or when
  the version is next read, to the pack's one installed version that a grammar covers
  exactly, if there is exactly one (logged, and audited as `connection.update`); otherwise it
  stays, and you move it with `tg admin connection update`. If the host
  CLI is later upgraded, the old version is marked `retired` and commands through a
  connection that pins it are refused (exit 123) until the pin is moved with
  `tg admin connection update <connection> --backend-version <id>`. A connection can also
  pin a version from the tool store (next section). When the core has no host copy of the
  backend (a CLI not on `PATH`, an MCP server `config.yaml` does not name; in a container,
  glab, gcx and twg), a new connection with no `--backend-version` pins the newest version
  installed in the tool store that the pack's grammar accepts, and `connection add` prints
  `picked: <pack> <version> from the tool store ...`. With neither, it is refused (422
  `backend_version_required`) with a message saying to install the lock file's versions with
  `tg tools sync`. `--backend-version` always wins.
- **A CLI installed after the core started.** The core keeps the `PATH` it started with.
  When a CLI pack's program (or a program its `environment.path` names) was not found then,
  a connection being added or updated, or a command on a host pin, makes the core read
  `PATH` again before refusing (on Windows the machine and user values in the registry, as a
  new terminal would get them; on Linux its own environment only), at most once every 30
  seconds per pack, and logs it. Found, it is used from then on, and its version is read and
  recorded (a version other than the connection's pin is refused, naming both, as after an
  upgrade); the backend still gets no `PATH` but the folders `environment.path` names. The
  test binaries read their own `PATH` instead of the registry, so no test finds a backend
  installed on the machine.
- **The onboarding API** (D71). Instead of the six to nine admin commands per pack and
  environment, a tenant administrator's client can call one API under
  `/tenants/<tenant>/onboarding` (always naming the environment for a pack that has
  environments: its allow rule and whitelist are per environment): `plan` (what would be done and what is needed, for the
  core's mode), `apply` (the credential reference and connection, the review of the pack's
  default reads, which only a platform administrator can do, enabling them, one tenant allow
  rule and the whitelist picks; each step is skipped when already done, so it can be run
  again; it never moves an existing connection to another host: a different host is refused,
  `host_differs`, and you move it deliberately with `tg admin connection update <name> --host
  ...`; for a pack whose host is a target, a different host is another connection, and
  `host` picks the connection in every route), `targets` (the choices for a target kind, from the pack's own listing read),
  `verify` (the pack's cheap read, which sets the connection's health), `rotate` (which
  reference's secrets to replace) and `GET` the status. Secrets never go in these requests:
  they go through the existing secret route (`tg admin credential set`), now with an optional
  expiry date that the status shows. `tg connect` ("Connect a backend") and the admin
  UI's "Add connection" page are built on it (`api/openapi.yaml`, tag `onboarding`).

## Connect a backend

`tg connect` (decisions D71 to D73) sets one pack up in one environment of the
selected tenant in a single guided run, on the onboarding API above. You need to be a
tenant administrator; the review of the pack's default reads needs a platform
administrator (anyone else sees that step `blocked`, and the run carries on).

```powershell
tg connect glab --host gitlab.example.test      # glab has no environments
tg connect sf --env dev --host login.example.test
tg connect gcx --env uat --plan                 # what would be done; changes nothing
tg connect --status                             # every pack, one line each
tg connect gcx --env uat --rotate               # a new secret for an expiring one
```

- **The steps**, each printed with its state: the plan; apply without picks (the credential
  reference and the connection, the review and enabling of the default reads, which include
  the free-form query reads (D73), and the tenant's allow rule `allow <pack> "*"` for the
  environment); the secrets; the whitelist picks; apply with the picks; verify; and the
  pack's status line. Every step that is already done is reported `exists` and kept, so
  running `tg connect` again is safe: a rerun asks only for what is missing (picks, a
  verify), never for a secret already set. After a team import the rule and the picks are
  reported `rule exists` and `whitelist exists` (the picks only when the team file holds
  some for that pack and environment); press Enter at `add more ...?`. A pack with environments needs `--env` (the rule
  and the whitelist are per environment); `TG_ENV` is not read. A host other than the
  existing connection's is refused (`host_differs`): move a connection with `tg admin
  connection update`. **But for a pack whose connection host is a target** (a connection
  per host in each environment, host-target routing: twg's site, consul's server), `--host`
  picks the connection: the host of an existing one sets that one up again,
  and a new host adds another connection beside it. Give it `--name`: when the default
  `<pack>-<env>` is the first one's, the plan says so and `tg connect` stops before it asks
  or sets anything ("give --name"). Without `--host`, when the environment has several,
  the plan names their hosts and the host is asked. `--rotate --host H` replaces the secret of
  the connection on H (refused without `--host` when there are several). Exit codes: 0 when verify succeeds; 1 when a step failed, verify did
  not succeed or the core refused a request (its message and code are printed); 2 for a usage
  error or no terminal; 121 with `TG_SCOPE` set or a tenant you may not use; 124 when the core
  is not available; 130 after Ctrl-C at a hidden prompt.
- **What it asks**, when a new connection needs it: the upstream host when `--host` is not
  given (the question shows the pack's own example host, such as `rundeck.example.test` for
  rd; then it shows the link where the credential is made, when the pack has one), which
  login of a pack that takes one of several (none is preselected), where the core keeps the
  secret when it offers more than one place (the default on Enter; `env_file` then asks for
  the file), and the instance names of a login named per instance (a pattern such as
  `DEMO_<NAME>_USERNAME`). `connect.yaml` (below) can answer the login, the instance names and an
  optional secret instead, and then they are not asked.
- **Optional secrets (D126).** A pack whose credential variables are all optional (a Consul
  without ACLs needs no token) asks about each one: "`<prompt>` (`<NAME>`, optional): y to
  give it, Enter to skip". Press Enter and the connection is set up without it: no store
  question, no secret, and the backend gets none; this also works on a core in a container.
  Answer `y` and you are asked where to keep it and when it expires, then you type it hidden,
  before anything is set up; pressing Enter there, or typing only spaces, still goes without
  it. A connection set up without the token keeps that: to add one later, run `tg admin
  credential add`, then `tg admin connection update <name> --credential <id>`; `--rotate`
  says so. In the admin UI each optional secret is a box ("Give `<NAME>` (optional)"),
  unticked by default. `connect.yaml` can say `skip` for it (not asked, gone without) or map
  it to an env file (not asked, given: read from the file on your `y`).
- **The terminal rule.** The wizard and `--rotate` ask questions and read secrets hidden, so
  standard input and standard error must both be an interactive terminal; otherwise
  `tg connect` refuses (exit 2) before it asks or sends anything. Git Bash's window gives
  programs pipes, not a console: use PowerShell or Windows Terminal. There is no `--yes`, no
  secret flag, and a secret is never read from a pipe (`tg admin credential set` still reads
  one, for scripts). `--plan` and `--status` need no terminal. With `TG_SCOPE` set, every
  form is refused (exit 121), as `tg ui` is. The rule keeps an agent's shell out of the
  questions; it is not a boundary (threat model C14).
- **Secrets.** Each secret is typed hidden, or read from an env file (`connect.yaml`, below),
  or, for sf, from your own sf login (the host import, below). It goes only to the core's
  secret route and is never printed, logged or kept. Before the first secret it asks when the
  secret expires (`YYYY-MM-DD`, optional; Enter takes the date the pack's token link suggests
  when it has one, 30 days ahead for twg, else none; `none` sets none); `--status` shows that
  date. Ctrl-C while a secret is typed turns echo back on before `tg` exits (also for `tg
  admin credential set`). A secret is never empty: Enter, or only spaces or tabs, is refused
  everywhere a secret is given (D134): the hidden prompt, `tg admin credential set`, an env
  file (`" "` included), the admin API and the admin UI; each says the secret is empty.
- **Whitelist picks.** For each target kind the pack can list (a gcx datasource, a Rundeck
  project), the choices are shown numbered, and none is picked unless you pick it: type
  numbers (`1,3`), patterns (`group/*`), or Enter for none. A bare `*` is refused for a
  primary kind (a project, an org): pick values or a pattern. Verify runs on the first exact
  pick of the kind it needs, so a run with no pick ends `needs_targets`; run it again and
  pick one. A kind inside another (a Teams channel in a team) is offered for the parents
  already whitelisted or picked in the run. **A kind that already has entries** (a team
  import, an earlier run) is not asked again: `tg connect` prints `target <kind>: already
  whitelisted: ...` and asks only `add more <kind> to the whitelist? [y/N]`; Enter keeps
  what is there and lists nothing, `y` lists the choices and asks as above.
- **Host import (sf).** In docker mode sf's secret is an SFDX auth URL. `tg connect` offers to
  read it from your own sf login on this machine with `sf org display --verbose --json
  --target-org <org>`: you type the org's username (one name: letters, digits and `_ . @ + -`,
  not starting with a dash, at most 128 characters), it shows the command and the program it
  resolved on this machine with each argument quoted, and it runs exactly that only if you
  answer `y` (Enter is no), each time. **`tg` decides what runs, not the core:** the only host
  import it runs is compiled into it (sf's `org display`, through sf's own launch form), and a
  plan asking for any other program, entry script or argument, or a host import for another
  pack, is refused (you type the secret instead); shells and interpreters such as `cmd`,
  PowerShell, `sh`, `bash` or `python` are never run. It is started as the core starts a
  backend: an argument list, never a shell or a batch file (npm's `sf.cmd` is not run; node
  starts sf's entry script beside it). Its environment is bounded (the profile, application data and
  temp folders, `PATH`, the variables that make Node trust the network's certificates and use
  a proxy, `NO_COLOR`, and the sf pack's own settings, compiled into `tg`: telemetry and the
  update check off, no progress bar; nothing else, so no `TG_` variable, no other `SF_`
  variable and no `NODE_OPTIONS`, and nothing the core's plan names), it is
  stopped after 60 seconds with every process it started, its output is capped at 1 MiB, its
  standard error is dropped, and only its exit code is shown. The auth URL goes straight to
  the secret route; the username is offered as an org pick, not picked until you pick it. The
  core records `host_import_used` on apply as the client's own claim.
- **`connect.yaml`** maps a pack's secret to a variable of an env file on your machine, so
  `tg connect` reads it there instead of asking. It is yours: in the state folder, or where
  `TG_CONNECT_CONFIG` points (then it must exist); `tg` never writes it, and the core and the
  packs never read it.

  ```yaml
  schema: tg-connect/v0
  env_files:
    team: {path: C:/Users/alex/secrets/team.env}
  packs:
    glab:
      "*": {GITLAB_TOKEN: {file: team, key: GL_TOKEN}}
    gcx:
      "*": {GRAFANA_SERVICE_ACCOUNT_TOKEN: {file: team, key: GRAFANA_DEV}}
      uat: {GRAFANA_SERVICE_ACCOUNT_TOKEN: {file: team, key: GRAFANA_UAT}}
  ```

  Under a pack, an environment's id or label (the label with case ignored; the id is safer, as
  a label can be changed) or `"*"` (every environment, and a pack without
  environments); the environment's own entry wins. Before reading, it names the file and the
  variables (never a value) and reads only on `y`. Only the named keys are read; the env file
  is read as the core reads one (`NAME=value` lines, `export` allowed, quotes), and it and
  `connect.yaml` must be regular files (not links) of at most 1 MiB. A mistake in
  `connect.yaml` stops the run before anything is changed; an empty value is refused when
  it is read (`the secret is empty`), and that entry fails.

  A login named per instance is mapped by its full names once the instance is known
  (`DEMO_SVC_USERNAME`, `DEMO_SVC_PASSWORD`), and a pack with several logins
  maps each login's variables.

  **Answers for a new connection.** An entry can also answer the questions a new connection
  asks, so `tg connect` (and `tg connect --all`) does not ask them:

  ```yaml
    example-mcp:
      "*":
        choice: 1                  # the login: its number, as tg connect --plan lists it
        names: [SVC]    # the instance NAMEs of a login named per instance
        DEMO_SVC_USERNAME: {file: team, key: SVC_USER}
        DEMO_SVC_PASSWORD: {file: team, key: SVC_PASSWORD}
    consul:
      "*": {CONSUL_HTTP_TOKEN: skip}   # an optional secret, gone without
  ```

  `choice` is a number from 1; `names` a list of one or more NAMEs (capitals, digits and `_`,
  none twice); `skip` goes in place of a variable's mapping. An optional variable that is
  mapped instead is given without the "y to give it" question (still read only on your `y`
  to the file). Each answer comes from the environment's own entry, else from `"*"`. The
  shapes are checked when the file is read; whether they fit the pack is checked against the
  core's plan before anything is asked or changed: a `choice` the pack does not have (or any
  `choice` for a pack with one login), `names` for a login not named per instance, and
  `skip` for a variable that is not one of the pack's optional ones are refused, naming
  `connect.yaml`, and nothing is set up. `tg connect --all` checks every entry this way
  before the first one runs (`Nothing was run.`). The answers apply to a new connection
  only; an existing one keeps its login.

  A set-up script can write a `connect.yaml` (with a login's `choice` and `names` and
  consul's `skip`) and an empty env file to fill, such as `secrets\tg.env` in the state
  folder.
- **`--log FILE`** (with any form, `--all` too) also appends to the file every line `tg
  connect` prints on standard output and standard error, its `tg:` failure lines included.
  What is never written: a question, a refused answer's reason (it may quote the answer; it
  goes to the terminal only), and a secret typed at a hidden prompt (no secret is ever
  printed). What you type at a visible question is not hidden, though: a host, an instance
  NAME, a whitelist pick or the username of sf's host import appears in the step lines it
  took part in (the plan, apply, `secrets for reference ...: DEMO_SVC_USERNAME, ...`, an
  error), in the file as on the terminal. The file is created if missing, opened, and only
  then checked: it must be a regular file and the very file the path names (a link, a
  folder or a device is refused; on Linux the open itself refuses a link and never waits on
  a FIFO); it is appended to. It is for an
  agent that opened the window for you and must read why an entry failed: a set-up
  script can pass `--log <state folder>\connect.log`.
- **`--status`** prints one line per pack and environment: the state (`not_started`,
  `secret_missing`, `needs_review`, `incomplete`, `needs_targets`, `not_verified`,
  `verify_failed`, `connected`), the secret's expiry (with `expiring` within 14 days, or
  `expired`) or else its age, and the next step as the command to run: `tg connect <pack>
  --env <E>` for most, with `--rotate` for an expiring or expired secret. `--json` prints the
  core's answer as it is, whose `next_step` says the same in plain words and names both `tg
  connect` and Add connection in the admin UI (the admin UI shows that text). An environment
  with several connections of a pack whose host is a target has a line per connection: the
  table then has a HOST column, and each next step names `--host`.
- **`--rotate`** replaces the secrets of the pack's connection in the environment (an
  `os_store` or `volume_store` reference; an env file's secrets are replaced in the file),
  then verifies. It is the way to replace an expired secret. It shows the old secret's
  expiry and asks the new one's: Enter takes the date the pack suggests, or else sets none,
  so an old date never stays on a new secret.
- `--reads a,b` chooses the default reads to review and enable (default: all). `--reason`
  sets the reason the audit trail records (default `set up with tg connect`).

### Every pack at once: `tg connect --all`

`tg connect --all --hosts <file>` (decisions D119 and D120) runs the wizard above for
every pack and environment a hosts file lists, in the file's order, in one terminal, so a
person (or an agent that opens the window for them) answers one window instead of one per
pack and environment. The team lead keeps the hosts file in the team repo beside
`tg-policy.yaml`; it holds hosts, never a secret, and no host goes into this repository.

```yaml
schema: tg-hosts/v0
connections:            # in the order tg connect --all runs them
  - pack: glab          # a pack without environments: no env
    host: gitlab.example.test
  - pack: gcx
    env: dev            # an environment label (or id)
    host: grafana.example.test
  - {pack: gcx, env: test, host: grafana.example.test, name: gcx-test}
setup:                  # for a set-up script and runbook; tg does not read it
  npm_registry: https://npm.example.test
```

```powershell
tg connect --all --hosts C:\src\team\tg\tg-hosts.yaml --plan   # every entry's plan; no terminal needed
tg connect --all --hosts C:\src\team\tg\tg-hosts.yaml          # the run, in PowerShell or Windows Terminal
```

- **The file is read strictly, whole, before anything is asked or sent:** `schema` must be
  `tg-hosts/v0`; each entry has `pack` and `host`, and optionally `env` and `name` (the
  connection's name; default `<pack>` or `<pack>-<env>`), and nothing else; `setup` may hold
  any mapping. A host is a host name with an optional port, as the core takes one (no
  `https://`, no path); a pack and environment listed twice on the same host, or two
  entries with the same connection name, given or default, are refused (case ignored in
  both). A pack and environment may be listed again **on another host** only for a pack
  whose connection host is a target (a connection per host: twg and consul;
  sqlcmd and psql have no guided set-up), each entry with its own `name`; before any entry
  runs, tg asks the core which packs those are, and refuses the file (`Nothing was run.`)
  when a repeated pack is not one of them or is not loaded:
  ```yaml
    - {pack: consul, env: dev, host: consul-a.example.test, name: consul-dev-a}
    - {pack: consul, env: dev, host: consul-b.example.test, name: consul-dev-b}
  ```
  The summary then has a HOST column. Unknown fields, duplicate keys, a second document, YAML
  anchors, aliases, merge keys and tags, a link, a file over 1 MiB, and a control,
  bidirectional-formatting or other invisible format character (D151) anywhere (comments
  included) are refused. A file saved as UTF-8 with or without a byte order mark is
  accepted: one mark at the very start is an encoding mark; anywhere else it is refused. A refused
  file prints its reason and `Nothing was run.`, exit 1.
- **The terminal rule is kept:** the same as `tg connect` (exit 2 with no terminal, 121 with
  `TG_SCOPE` set, no `--yes`, no secret from a flag or a pipe). `--plan` needs no terminal.
  `--env`, `--host`, `--name` and `--reads` are not taken (the file gives them), nor
  `--json`; `--reason` and `--log` are. `connect.yaml`'s answers (`choice`, `names`, `skip`)
  are checked against every entry's plan before the first entry runs. An entry without `env` for a pack with environments fails, asking
  for `env` in the hosts file.
- **An entry already connected** (its status `connected` and nothing in its plan left to do)
  is reported `exists`; nothing is asked or written for it, so a rerun of a finished file
  asks nothing. A connection on another host than the file's is not taken for it (the wizard
  then stops on `host_differs`; for a pack whose host is a target, the entry makes another
  connection on its host instead).
- **Picks after a team import:** when the whitelist already has entries for the pack and
  environment, the picks are skipped and reported `whitelist exists` (add your own with a
  single `tg connect <pack> --env <E>`; a later import keeps such picks only when a personal
  file, `--local`, holds them); otherwise they are asked as in `tg connect`.
- **A secret typed once:** a credential reference stores one connection's secret, so when a
  later entry has the same pack and host as an earlier one and needs the same variables, it
  asks `Use the same GRAFANA_TOKEN as gcx-dev? [Y/n]` (naming the earlier entry's
  connection); Enter or `y` sets the new connection's own reference from the value typed
  earlier in this run, with the same expiry, and asks nothing more for it; `n` asks as usual.
  A second **server** of the same pack (another host, host-target routing) is never offered
  the first one's secret, even when its login is the same: map both entries to the same env
  file in `connect.yaml` to give them one login without typing it twice.
  Only an earlier entry whose every secret was typed at the hidden prompt (not read from an env
  file or by sf's host import) and that then verified is offered again, and not where
  `connect.yaml` maps the variable for the later environment; a secret whose entry failed
  is dropped at once, so a mistyped one is never offered. The values are held in the `tg`
  process's memory until the run ends, and never written, printed or logged.
- **Secrets are sent together:** every secret of a reference is read (typed, or read from
  an env file or sf's login) before the first is sent, so a run that stops at a question
  leaves the reference as it was, never half set. This holds for a single `tg connect` too.
- **The end:** one line per entry (pack, environment, and `connected`, `exists`, `failed` or
  `not run`; with `--plan`, `planned` or `plan failed`). A failed entry does not stop the run;
  the end of input does, and so does a core that cannot be reached (the rest are `not run`).
  Exit 0 only when every entry is connected or exists (with `--plan`, when every plan was
  shown and is available), else 1; 130 after Ctrl-C at a hidden prompt.

### In the admin UI: Add connection

**Add connection** (Operate, `/connect`; also the Add connection button on Integrations, and
Replace secret on a connection row) is the browser's `tg connect`, for tenant administrators.
Choose the integration, the environment (required when the integration has environments) and
the host (the field shows the integration's own example host). The page shows the plan: what you need and a link to where you make it (it opens in
a new tab with no referrer), the login to use where there is a choice, and what each step will
do. Type the secrets into the password fields, give a reason and Apply. The gateway sets up
the connection, its credential reference, the default reads and the allow rule for that
environment, and then the page sends each secret once to the gateway's credential store. Then
tick or type whitelist targets (nothing is ticked for you, and a bare `*` is not accepted), run
verify, and see where the connection stands. Running it again changes nothing that is already
there. Reading a secret from your own CLI login (sf's host import) is only in `tg connect`; in
the browser you paste the value. Teams (`m365`) cannot be set up on a core in a container.
Replace secret shows the current expiry, asks for the new value and an optional expiry date,
sets it, and offers verify.

## Tool store and versions

The tool store holds backend versions installed from a reviewed lock file, so two
connections can run two versions of one backend side by side, and a connection's version
moves forward and back by moving its pin.

- **The lock file**, `tools.lock.yaml` (format: [`pack-format.md`](pack-format.md) section 7;
  example: `examples/tools.lock.yaml`), lists every version this gateway may install: pack,
  version, platform, an https URL, the archive's sha256, how to unpack it, and the program
  in it. It lives in the repository and changes only by review. `config.yaml` names it
  (`tools.lock_file`). The core reads it at start and refuses to start on a lock file with
  a mistake, naming the line.
- **`tg tools sync --reason R`** (platform administrators) installs every entry for this
  machine's platform that is not installed yet: it downloads the archive over https into a
  temporary folder inside the store, checks its sha256 before anything is unpacked, unpacks
  it (no absolute paths, no `..`, no links, no device files, a size bound), checks the
  program is there (on Linux it is made executable), and moves the folder into
  `tools/<pack>/<version>/<platform>/` in one rename. An installed version is never
  overwritten or deleted; one that fails is recorded `failed` with its reason and leaves no
  folder. It exits 1 when any entry is failed. The audit trail records `tools.sync`.
- **`tg tools list`** shows each entry and its state: `declared` (listed, not installed),
  `installed`, `failed` (with the reason), or `other_platform`. It installs nothing.
  Both take `--json`.
- **Each version is a `backend_version` row** with origin `store`, shown by
  `tg admin pack list` beside the host version. At every start the core hashes each
  installed version's program again and compares it with the hash taken at install; a
  program that changed is marked `failed` and a connection pinned to it is refused (exit
  123) with that reason. A folder in the store that sync did not install is never used.
  An entry removed from the lock file becomes `retired`; its folder stays (removing one is
  a later, explicit command).
- **MCP servers.** An MCP pack's lock entry is a prebuilt archive holding the server and
  everything it needs; the gateway never runs `npm` or any installer. A connection pinned
  to it starts the pack's `server.command` and `server.script` from the version's folder,
  one process per connection, so two connections on two versions run two servers.
- **Upgrade and rollback.** Add the new version to the lock file beside the old one, in a
  reviewed change; `tg tools sync`; capture the new version's listing (a person runs the new
  binary's help, or `tools/list` for an MCP server: a real-backend run, done by hand) and
  compare it with the old one's: `tg packs diff --from <format> --old packs/<id>/listing/<old>
  --new <new capture>`. A pack still has exactly one grammar, so versions installed side by
  side share it, and the lock file may only list versions inside its `versions` range (the
  lock parser refuses any other). When the new version needs grammar changes, `tg packs
  generate` drafts them; the pack's one grammar then changes for every version, by review.
  Then move one connection:
  `tg admin connection update <connection> --backend-version <id or version> --reason R`,
  while others stay where they are. Roll back by moving the pin back.
- **Downloads** use Go's own HTTP client with the system's certificates and `HTTPS_PROXY`;
  a redirect to anything but https is refused.


## The admin commands

Every `tg admin` command is a thin call to the admin API. Every one takes `--json`
(lists print JSON Lines, one object per line; single objects print one JSON object) and
`--tenant <tenant>` to act in another tenant than the selected one. Every change needs
`--reason` with at least 8 characters, kept in the audit event, except `command enable`,
`command disable` and `command review`, where `--reason` is optional (any note up to 500
characters, or none).

| Command | What it does |
|---------|--------------|
| `tg admin whoami` | You, your tenants and roles, and the selected tenant |
| `tg admin tenant list\|show [<tenant>]` | Tenants you belong to (all of them for a platform administrator) |
| `tg admin tenant create --name N --kind team\|department\|individual --reason R` | Platform administrators only |
| `tg admin member list` | Current members of the selected tenant, with roles |
| `tg admin member add <external-id> [--name N] [--role member\|admin] --reason R` | Adds a person, creating them the first time (`--name` is then required). In local mode the external id is the person's operating-system account: a SID (`S-1-5-21-...`) on Windows, a user name or uid on Linux. A local core (modes 1 and 2) serves only the person it runs as, so adding a colleague does not let them sign in to it |
| `tg admin member role <person-id> --role admin\|member --reason R` | Makes a member an administrator, or an administrator a member. You may step down yourself while another administrator exists; the tenant's last administrator is refused with `last_admin` (exit 1), with the advice to make someone else an administrator first |
| `tg admin member remove <person-id> --reason R` | Ends the membership; the last administrator cannot be removed (`last_admin`, as for `member role`). The admin UI's People page offers neither change on the last administrator's row |
| `tg admin connection list\|show <connection>` | A connection is named by id or name. The environment is shown by its label (`dev`), with `(retired)` after a retired one's; `--json` gives its id and `environment` (`{id, label, status}`) |
| `tg admin connection add --pack P --host H [--name N] [--env E] [--backend-version V] [--require-exact-grammar] [--settings JSON] --reason R` | `--name` defaults to the pack id |
| `tg admin connection update <connection> [--name] [--host] [--env] [--backend-version] [--require-exact-grammar=true\|false] [--settings] [--enable] --reason R` | |
| `tg admin connection disable <connection> --reason R` | |
| `tg admin credential list` | The tenant's credential references: provider, locator, the variables they supply, when a secret was last set, and removal. Never a secret |
| `tg admin credential add --provider os_store\|env_file [--file PATH] --vars NAME[,NAME...] --reason R` | A reference for an MCP pack's connection. `env_file` names an absolute file; `os_store` keeps one Credential Manager entry per variable, named after the reference |
| `tg admin credential set <credential> <VARIABLE> --reason R` | Reads one secret from standard input (asked for, not shown, at a terminal; or piped) and stores it for an `os_store` reference. Never takes it as an argument |
| `tg admin credential remove <credential> --reason R` | Refused while an active connection uses it; deletes an `os_store` reference's entries |
| `connection add\|update ... --credential <credential>` | Names the reference a connection uses |
| `tg admin environment list [--all]` | The active environments in order: position, label, id, production, status, description; `--all` adds retired ones. Anyone may list them |
| `tg admin environment add --label L [--description D] [--production] --reason R` | Adds an environment at the end of the list and prints its new id, the name to use in scripts and files (platform administrators) |
| `tg admin environment label <env> --label NEW --reason R` | Changes the label; the id stays. `<env>` is an environment's id or current label (platform administrators, as for every change below) |
| `tg admin environment describe <env> --description D --reason R` | Sets the description (at most 200 bytes; `--description ""` clears it) |
| `tg admin environment production <env> --on\|--off --reason R` | Marks it production or not; shown, never enforced |
| `tg admin environment move <env> --to N --reason R` | Moves it to place N among the active environments |
| `tg admin environment retire <env> --reason R` | Retires it for good; refused while anything uses it, with the counts per kind and the tenants |
| `tg admin pack list` | Packs, their backend versions (with the ids pins use), command counts |
| `tg admin command list [--pack P] [--review-state new\|changed\|reviewed\|removed]` | The catalog, with the tenant's setting for each command |
| `tg admin command enable\|disable <pack> <path...> [--reason R]` | Switches a command on or off for the tenant (tenant administrators) |
| `tg admin command review <pack> <path...> [--reason R]` | Marks a new or changed command reviewed (platform administrators); enables it nowhere |
| `tg admin policy list` | Every policy (platform administrators), or the tenant's |
| `tg admin policy show [--platform] [--version N]` | The current (or an earlier) version: rules and whitelist |
| `tg admin policy history [--platform]` | The versions, with author, time and reason |
| `tg admin policy rule add [--platform] --effect allow\|deny\|approval --pack P --command PATTERN [--profile NAME \| --subject tenant\|person --subject-id ID] [--env E] [--version-range R] --reason R` | Makes a new version with the rule; an `approval` rule that names no write is written with a warning (`inert`), as it matches nothing (D153) |
| `tg admin policy rule remove <rule-id> [--platform] --reason R` | Makes a new version without it |
| `tg admin policy rule remove [--platform] --effect E --pack P --command PATTERN [--profile NAME \| --subject K --subject-id ID] [--env E] [--version-range R] --reason R` | The same, finding the rule by value in the current version (exact; a flag left out matches only a rule without it; constraints and limits are not compared). None is `entry_not_found`, two or more `ambiguous_match` with their ids (exit 1) |
| `tg admin policy rollback <version> [--platform] --reason R` | Makes an earlier version current again |
| `tg admin policy export [--out FILE [--force]] [--name NAME] [--note TEXT]` | Writes the tenant's policy as a team policy bundle, to FILE or standard output, and prints its `sha256:` on standard error; never overwrites a file without `--force`. See "Share a team policy" |
| `tg admin policy import --file FILE [--local MINE] --reason R [--dry-run] [--sha256 HEX] [--local-sha256 HEX] [--yes]` | Replaces the tenant's policy with a bundle's, plus your personal file's additions with `--local`: prints the plan (environments, then removals first among the rules) and asks; `--dry-run` only prints it (no reason needed), `--yes` skips the question. `--json` needs `--dry-run` or `--yes` |
| `tg admin policy test [--profile P] [--env E] [--scope ID] [--hint name=value]... [--] <command line>` | The simulator; `--scope` decides as that scope's token would |
| `tg admin whitelist list\|add\|remove [--platform] ...` | `add --pack P --kind K --pattern PAT [--parent TARGET] [--profile NAME \| --subject-tenant T] [--env E] [--access read\|write]` (default `read`; a write entry, D146, see "Allowing a write"); `remove <entry-id>`, or `remove` with the flags `add` took, which finds the entry by value in the current version (exact, case included; a flag left out matches only an entry without it, and no `--access` only a read entry; none is `entry_not_found`, two or more `ambiguous_match`); `list` shows each entry's access |
| `tg admin <noun> --help` | That noun's lines of the usage (`tg admin whitelist --help`), with no core needed |
| `tg admin profile list\|show <profile>\|create --name N [--description D]\|disable <profile> [--platform]` | Profiles of the tenant (and the platform's, which list and show include) |
| `tg admin execution list [--last N] [--pack] [--command] [--decision] [--status] [--person] [--target] [--since] [--until]` | The selected tenant's executions, oldest of the last N first. `--since` takes a time or a duration such as `2h` |
| `tg admin execution show <id>` | One execution with its person and connection |
| `tg admin audit list [--all] [--last N]` | The tenant's audit events; `--all` for every tenant and the platform (platform administrators) |
| `tg admin audit verify` | Walks the hash chain and reports the first break (platform administrators) |
| `tg admin export status` | Where the OpenTelemetry export stands, per stream: since when, the position, rows waiting, the last success, the last error and skipped batches (platform administrators). See "Ship the logs to Grafana" |
| `tg use [<tenant>] [--profile <name> \| --no-profile]` | Shows or sets your default tenant and stored profile |
| `tg log show [--last N] [--json]` | The same as `tg admin execution list` |

**Who may do what.** A platform administrator may do anything, and alone manages the
platform's policy, whitelist and profiles and reviews commands. A tenant administrator
manages their own tenant's members, connections, policy, whitelist, profiles and command
settings. A member may read their own tenant, its policy and profiles, and run the
simulator in it. Nobody reaches another tenant: its endpoints answer 404
`tenant_not_found`, as for a tenant that does not exist. An endpoint without a rule is
refused to everyone.

**Review state** (`new`, `changed`, `reviewed`, `removed`) is recorded when the core starts
and mirrors the packs. A tenant can enable only a `reviewed` read command, and a command
that becomes `changed` stops running until it is reviewed again.

## Ship the logs to Grafana (OpenTelemetry export)

The core keeps its execution log and audit trail in its own database. With an `export.otlp`
block in `config.yaml` it also sends both, as OpenTelemetry log records, to an OTLP/HTTP
endpoint: an OpenTelemetry Collector, or Loki's own OTLP endpoint, so a team sees in Grafana
what agents did, and a copy of the audit chain off the machine shows a deleted or truncated
local log (D103 to D110; architecture.md section 10.1, "OpenTelemetry export"). It is off
until you add the block, and the core works the same without it.

**What is sent.** One record per execution (event `tg.execution`) and one per audit event
(`tg.audit`), with the fields as `tg.` attributes: ids, tenant, person id, session, scope,
agent kind, pack, command, connection, environment, targets, decision and why, status, exit
code, timings and bytes; for audit events their seq, hash and previous hash, actor id, action,
object and reason. Free-form values (a query) are sent as their length and an HMAC
(`len=43 hmac=<hex>`), never as text; the key is made the first time export starts and stays in
`secrets/export/HMAC_KEY` in the state folder. Never sent: the request hash, error texts, audit
before and after images, display names. Resource: `service.name` `tool-gateway`,
`service.version`, `tg.mode`, and `deployment.environment.name` when you set it.

**Switching it on.** Put the header's secret in an env file in a folder
`credentials.env_file_dirs` lists (never in `config.yaml`), then add the block and restart the
core (`tg core stop`; the next command starts it):

```yaml
credentials:
  env_file_dirs: ["C:/Users/you/tg-secrets"]
export:
  otlp:
    # An OpenTelemetry Collector:
    endpoint: https://otel-collector.example.test/v1/logs
    headers:
      Authorization: {env_file: "C:/Users/you/tg-secrets/otlp.env", variable: OTLP_AUTH}
    # ca_file: "C:/Users/you/tg-secrets/collector-ca.pem"   # a private or inspecting CA
    # deployment_environment: dev
    # batch_size: 100       # rows per request, 1 to 1000
    # interval: 10s         # how often new rows are looked for, 1s to 1h
    # timeout: 10s          # one request, 1s to 2m
```

`otlp.env` then holds one line such as `OTLP_AUTH="Bearer <your token>"`. For Loki's OTLP
endpoint the path is `/otlp/v1/logs`, and a multi-tenant Loki takes its tenant in a header:

```yaml
export:
  otlp:
    endpoint: https://loki.example.test/otlp/v1/logs
    headers:
      X-Scope-OrgID: {env_file: "C:/Users/you/tg-secrets/loki.env", variable: LOKI_TENANT}
      Authorization: {env_file: "C:/Users/you/tg-secrets/loki.env", variable: LOKI_AUTH}
```

Loki makes only its default resource attributes (`service.name` among them) into labels; the
`tg.` attributes become structured metadata, with dots as underscores (`tg_decision`). Loki
refuses records older than a week by default; the export starts at the newest row, so that
matters only after an endpoint has been down for that long (such a batch is skipped, below).

The endpoint must be `https`, or `http` to a loopback address such as
`http://127.0.0.1:4318/v1/logs` (a Collector on the same machine); with no user name or
password in it, and with its full path. `OTEL_*` environment variables change nothing: every
setting comes from this block. The SDK would add `OTEL_RESOURCE_ATTRIBUTES` and
`OTEL_SERVICE_NAME` to every record, so the core removes those two from its own environment
when export starts and says so in `core.log`, naming the variable, never its value. A header's
value comes from an env file only (`env_file` and `variable`); the Windows Credential Manager
and the volume store are not offered for export headers (D105). The proxy, as for the tool store, comes from `HTTPS_PROXY` and
`NO_PROXY`. A bad block stops the core from starting, naming the field.

**How it delivers.** The first time it starts, export begins at the newest row: no history is
sent. After that the core sends new rows every `interval` and remembers, per stream, the last
one the endpoint accepted; while the endpoint is down or the core is stopped nothing is lost,
and the backlog goes when it is back (the same row may arrive twice; dedupe on
`tg.execution.id` and `tg.audit.id`). After a failure it waits, longer each time, up to five
minutes. A batch the endpoint refuses for good (an HTTP 4xx other than 408 and 429) is skipped:
`skipped` counts it exactly and `core.log` says so (at most one line a minute per stream), so
those rows are only in the local database. A single row too large to send (above 4 MiB
compressed, which only a very long value could make) is skipped the same way; a large batch is
split instead. Each stream (the audit chain, each tenant's executions) waits after its own
failures, so one failing stream does not hold up the others. The first skip after an accepted batch also writes an `export.batch_skipped` audit
event; further skips before the endpoint accepts a batch again are only counted and logged, so
an endpoint that refuses everything adds one event, not one per round. Errors go to `core.log` with header values masked, one line per
kind a minute.

**Checking it.** `tg admin export status` (platform administrators):

```text
export: on, to https://otel-collector.example.test/v1/logs
STREAM                   SINCE                POSITION  WAITING  LAST SUCCESS         SKIPPED  LAST ERROR
audit chain              2025-01-07 09:00:00  412       0        2025-01-07 10:14:20  0        -
executions of alex.dev   2025-01-07 09:00:00  1893      0        2025-01-07 10:14:20  0        -
```

`waiting` above zero with a recent `last error` means the endpoint is not taking the records;
the error says why. Turning export off keeps the positions; turning it on again sends what was
written in between.

**In local Docker mode (mode 2)** the export runs in the core's container. The container has no
Windows certificate store: on a TLS-inspecting network mount the network's CA with
`compose.ca.yaml` ("Local Docker mode", below), which every program in the container then
trusts, or point `ca_file` at a CA file on a mounted folder; and the container sees only the
proxy variables you give it, not the host's. The env file and the CA file must be on folders
mounted into the container, under `credentials.env_file_dirs`. A Collector on the host is not
on the container's loopback address, so it needs `https`.

## Local Docker mode (mode 2)

The same `tg` can run its core in a container on your own machine, on credentials you give
it, with the client on the host talking to it over HTTPS. It is a guard-rail, as local mode
is, not a boundary: an agent that can run `docker` can open a shell in the container and read
its volume ("What this does not protect", below). This section describes the core and the
client; "The image" (below) builds and starts it, and [`docker/README.md`](../docker/README.md)
has the details.

**Configuration.** The core in the container reads `config.yaml` from its state folder
(`TG_HOME`, on the container's volume):

```yaml
schema: tg-config/v0
packs_dir: /opt/tg/packs
mode: docker
docker:
  owner: Alex Tester            # you: the one person this core serves
  listen: 0.0.0.0:8443          # inside the container; TLS only
  names: [localhost, 127.0.0.1] # the names you reach it by
  public_port: 8443             # the host port mapped to it (docker run -p 8443:8443)
  client_dir: /tg-client        # the folder shared with the host
credentials:
  env_file_dirs: [/run/tg-env]  # folders of env files mounted into the container
```

`examples/config.docker.yaml` has the whole file with comments.

| Field | Meaning |
|-------|---------|
| `mode` | `local` (the default: everything above this section) or `docker` |
| `docker.owner` | Required. Your display name: on first start you become the platform administrator of your own tenant, named after you, as the OS user does in local mode. Letters, digits, spaces, dots, dashes and underscores, at most 64 |
| `docker.listen` | The address and port the core listens on inside the container. Default `0.0.0.0:8443`. Only TLS is served there |
| `docker.names` | The host names and addresses you reach the core by. Its certificate is made for them, and it refuses a request whose `Host` (or browser `Origin`) names anything else. Default `localhost` and `127.0.0.1` |
| `docker.public_port` | The port on your machine that reaches the container. Default the port of `listen` |
| `docker.client_dir` | Where the core writes what the client needs: its token (`core.token`) and its certificate, the public part only (`core.crt`). Default `client/` in the state folder. Make this the one folder you bind-mount to the host. It may not be the state folder itself, a folder that holds it, or one of the state folder's own folders (`tls/`, `secrets/`, `connections/`, `work/`, `tools/`): the core refuses to start, saying why |

Everything else in `config.yaml` means what it means in local mode, except `idle_timeout`:
a core in a container never stops idle. It runs in the foreground as the container's main
process (`tg serve`) and stops on `docker stop`, an interrupt or `tg core stop`.

**On the host,** point `tg` at it:

```powershell
$env:TG_CORE_URL = 'https://localhost:8443'
$env:TG_CORE_DIR = 'C:\tg-client'   # the host side of docker.client_dir
tg core status
```

- The client reads the core's certificate and token from `TG_CORE_DIR`, trusts that
  certificate and nothing else (not your system's certificate store, not another
  certificate for the same name), and sends the token as it does to a local core. A
  certificate that does not match, an `http://` address, or a missing token is refused by
  every command that talks to the core (pack commands, `tg whoami`, `tg core start|stop|status`,
  `tg admin`, `tg use`, `tg scope`, `tg tools`, `tg ui`, `tg mcp` and the agent's reads) with
  exit 124 and the same line on standard error, `tg: the core is not available: ...`, saying
  which.
- It never starts a core: when the container is not running (nothing answers at
  `TG_CORE_URL`), a command exits 124 and says so, except `tg core status`, which prints
  `not answering: ...` and exits 1, as it does when no local core runs, and `tg core stop`,
  which exits 123 because the stop could not be delivered. `tg core start` and
  `tg core status` report the core in the container; `tg core stop` asks it to stop.
- Every other command works as in local mode: pack commands, `tg admin`, `tg scope`, the
  agent's reads and `tg mcp`.
- `tg ui` prints or opens `https://localhost:8443/#/sign-in?code=...` (the name and port of
  `TG_CORE_URL`). Your browser does not know the core's self-signed certificate. The simpler
  way is to accept its warning for that address. You can instead import `core.crt` from the
  client folder into your user's trusted root certificates (on Windows: `certmgr.msc`,
  "Trusted Root Certification Authorities", "Certificates", "All Tasks", "Import"). Know what
  that trusts: the certificate is a plain server certificate, not a CA, so it can vouch only
  for itself, for the names in `docker.names` (by default `localhost` and `127.0.0.1`); but
  its key is in the container's `tls/` folder, so anyone who can read that folder (anything
  with Docker access) can serve those names, and your browser will believe it. Remove it in the
  same place (it is issued to the first of your `docker.names`, organisation "tg core (docker
  mode)": select it and delete it) when you stop using the core, and after each renewal,
  which makes a new certificate you import again.
- The certificate is made on first start, kept in the container's `tls/` folder (its key never
  leaves it), and made again at a start when fewer than 30 days are left or `docker.names`
  changed; the client folder then holds the new one, which the client reads on its next
  command. The token is new at every start, like a local core's.

**Credentials.** The container cannot see your profile, so you give each connection its
credential yourself, one per connection. Two ways:

- **The volume store.** `tg admin credential add --provider volume_store --vars GITLAB_TOKEN
  --reason ...`, then `tg admin credential set <id> GITLAB_TOKEN --reason ...` (the secret is
  read from standard input). The secret is kept as a file, readable only by the core's user,
  in the state folder's `secrets/` on the container's volume: not in the database, never
  returned or logged. It is not encrypted.
- **An env file** in a folder you mount into the container and list under
  `credentials.env_file_dirs`, as in local mode ("Tenants and connections"). This is also how
  to give the container a mounted secret: mount it as an env file.

The host provider (your own logins) and `os_store` (the Windows Credential Manager) are not
available in a container: a reference or connection that names them is refused, and a
connection that still has one (from a database carried over from local mode) is refused
when it runs, until you give it another reference.

What each pack takes from the reference:

| Pack | The reference supplies | Notes |
|------|------------------------|-------|
| GitLab (`glab`) | `GITLAB_TOKEN` | A personal access token, scope `read_api` |
| Jira and Confluence (`twg`) | `TWG_TOKEN` alone | A **TWG app token**, made from twg's own link (below); no `TWG_USER`. The connection's host is the site |
| Grafana (`gcx`) | `GRAFANA_USER` and `GRAFANA_PASSWORD`, **or** `GRAFANA_TOKEN` | Basic auth, or a service-account token. Exactly one of the two, whole; also in local mode |
| Salesforce (`sf`) | `SFDX_AUTH_URL` | Your org login as an SFDX auth URL (below) |
| Rundeck (`rd`) | `RD_TOKEN` | As in local mode |
| Teams (`m365`) | Not available in a container | Its connections are refused, saying why; a `tg m365 ...` command (exit 123, no connection) says it is not available in a container and to use a local core (mode 1), not to add a connection |

A reference that supplies another variable, both of two sets, part of one, or none of what
the pack takes is refused when a connection names it (422 `credential_not_applicable`) and
again when the backend would start (exit 123), naming the variables, never a value.

**Jira and Confluence: the TWG app token.** twg accepts a token made from its own link, the
Atlassian API token page opened as
`https://id.atlassian.com/manage-profile/security/api-tokens?autofillToken=&appId=twg&selectedScopes=all&expiryDays=<days>`
(pick the expiry yourself). Its scopes are "all": **the token can write** to Jira and
Confluence. In the gateway, read-only for twg rests on its grammar and policy (read
commands only, the read-only rule), not on the token, unlike GitLab's `read_api` token;
whether that is acceptable is a decision that is still open (threat model C13).
One token reads both Jira and Confluence, so one twg connection per tenant covers both.
Put it in the reference as `TWG_TOKEN` and nothing else: with `TWG_USER` set twg sends the
token as a classic one (Basic), which is not the route verified for a TWG app token. A generic scoped API token
(one app, read scopes) is refused by twg (401) with or without `TWG_USER`; a classic
unscoped token with `TWG_USER` is untested. Make the connection with the site as its host
(`tg admin connection add --pack twg --host jira.example.test ...`), the host name only: no
port and no scheme, or every command is denied. The gateway sets
`TWG_SITE` to it, without which twg refuses every command (`TWG_DEFAULT_SITE_REQUIRED`),
and denies a `--site` that is not it. No `twg login` and no saved file are needed: twg
fetches the site's cloud id itself and caches it in the connection's `home/`. The pack
sets `DO_NOT_TRACK=1` (stops twg's command telemetry), `TWG_BACKGROUND_UPDATE_CHECK=0` and
`TWG_DISABLE_3P_DATA_TELEMETRY=1` (the last two unverified), in every mode.

**Salesforce: the auth URL.** On your own machine, signed in to the org with sf, run
`sf org display --target-org <your username> --verbose` and copy the "Sfdx Auth Url" value
(`force://...`). It holds a refresh token: treat it as a password. Put it in the connection's
reference (`tg admin credential set <id> SFDX_AUTH_URL --reason "<why>"`, which reads it from standard input,
or an env file). Before the connection's first command the core runs
`sf org login sfdx-url --sfdx-url-stdin -` in the connection's own home folder, writing the
URL to sf's standard input only, never to an argument, a file or the environment; later
commands use that login. When you set the secret again (or the env file changes), the next
command imports it again. If sf refuses the URL, the command is refused (exit 123) with
sf's message, the URL masked; the core log records each import's outcome, never the URL.
Commands name the org by its username (`--target-org`); the import sets no alias.

Each connection runs in its own folder, `connections/<connection id>/` in the state folder:
`home/` is the CLI's config folder (`GLAB_CONFIG_DIR`, `TWG_CONFIG_DIR`) and its home folder,
and `tmp/` its temp folder (`TMPDIR`, `TEMP`, `TMP`). Two connections never share a login
or a temporary file. For GitLab the core writes `telemetry: "false"` into `home/config.yml`
before every command (keeping anything else glab wrote there), so glab sends no usage report
from a fresh folder; a `config.yml` that is not a YAML mapping refuses the command.

**Commands that read your working folder** cannot work against a core in a container, which
cannot see that folder. A grammar marks them (`needs_local_files`); they are refused with a
message (exit 123). No shipped grammar has one today.

### The image

`docker/` holds the image (`Dockerfile`), its entrypoint, `compose.yaml`, `compose.ca.yaml`
and a Linux lock file for the tool store; [`docker/README.md`](../docker/README.md) has every
detail. The image is built on your machine and pushed nowhere. It holds `tg` with the admin
UI, the packs, Node 24, a Java runtime, `sf` and `rd`, at pinned
versions; glab, gcx and twg come from `docker/tools.lock.yaml` through `tg tools sync` into
the state volume. It holds no credential, no network's CA and no backend configuration.

1. **Build**, from the repository root:

   ```powershell
   docker build -f docker/Dockerfile -t tg:local .
   ```

   On a network that inspects TLS, add `--secret id=build_ca,src=<the network's CA, PEM>`: a
   BuildKit secret, never a layer.
2. **Make three things:** an empty client folder (the core writes `core.token` and
   `core.crt` there; it is the only folder the container writes to on your machine), a folder
   of env files with your credentials, and a `config.yaml` copied from
   `examples/config.docker.yaml` with your name as `docker.owner` (it already names the
   image's Java and lock file).
3. **Start it,** from `docker/`, with `TG_CONFIG`, `TG_CLIENT_DIR` and `TG_ENV_DIR` naming
   them: `docker compose up -d`. Compose mounts `config.yaml` and the env-file folder
   read-only, the client folder at `/tg-client`, and the state in the named volume
   `tg-state`; the container runs as uid 10001 on a read-only root filesystem with no
   capabilities, on `127.0.0.1:8443` only. Its healthcheck is a TLS handshake that trusts
   only `core.crt` (no token).
4. **Point the client at it:** `TG_CORE_URL=https://localhost:8443` and `TG_CORE_DIR=<the
   client folder>`, then `tg core status` and `tg whoami` (above).
5. **Install the tool store's backends:** `tg tools sync --reason "first start"`;
   `tg tools list` then shows glab, gcx and twg `installed`. The container has no host copy
   of them, so `tg admin connection add --pack glab ...` with no `--backend-version` pins the
   store's version and says so (`picked: glab 1.115.0 from the tool store ...`); from the next
   start the core log says `pack glab: served from the tool store: glab 1.115.0` where it
   said glab was not found on `PATH`.

**A network that inspects TLS.** The backends and `tg tools sync` need its CA. Put it as PEM
in a folder, set `TG_CA_DIR` to it and add `-f compose.yaml -f compose.ca.yaml` to the compose
command. At every start the entrypoint adds each certificate to the CA bundle Go and Node read
(`/etc/ssl/certs/ca-certificates.crt`) and to Java's own truststore, so `rd` needs no JVM
switch; the image is never changed. Export the whole chain, not one certificate: the one
that issues the sites' certificates (the issuer your browser shows, often an intermediate)
and each certificate above it up to the root, which usually has another name. On Windows,
[`docker/README.md`](../docker/README.md), "A TLS-inspecting network's CA", has the steps:
they follow each certificate's issuer through the root and intermediate stores, and say how
to check that the file holds every certificate the proxy does not send. On Linux, copy the
certificate your administrator installed (often in `/usr/local/share/ca-certificates/`).

**Linux hosts: the client folder's owner.** The core writes `core.token` with mode 0600 as
uid 10001, so on Linux you cannot read it unless your uid matches. Build with
`--build-arg TG_UID=$(id -u) --build-arg TG_GID=$(id -g)` and set `user: "${UID}:${GID}"` in
`compose.yaml`, on a new volume. Docker Desktop for Windows does not enforce the folder's
file modes, so there only the folder's own permissions on your machine protect the token.

`docker compose down -v`
removes the container and the volume, with every secret in it.

### What this does not protect

Mode 2 keeps the same rules, checks and records as local
mode. It does not keep an agent away from your credentials: they are in your env files, in
the container's volume, and in the client folder's token, and an agent that can run `docker`
or read those folders can use them. Keep `TG_CORE_DIR` readable only by you. The image's
settings (read-only root, no capabilities, a user that is not root, the port on loopback
only) limit what a backend can change inside the container and who can reach the port; they
do not keep out anything that can run `docker`. Mode 2 is a guard-rail, like local mode.

## Exit codes

When the backend ran, `tg` exits with the backend's own exit code. Gateway outcomes use
reserved codes, and a `tg:` line on standard error says what happened:

| Code | Meaning |
|------|---------|
| 120 | Refused by the grammar: unknown command or flag, bad value, missing target (the message names the targets your whitelist allows) |
| 121 | Denied: by policy, an argument constraint, the whitelist or the scope, because the command is not enabled in the tenant, not a read, or prints a credential, because you are not a member of the tenant or may not use the profile, because the scope token in `TG_SCOPE` was refused, or because the host the command names is not its connection's (with several connections of a pack in the environment, one per host: a host none of them is on) |
| 122 | A limit: a concurrency or rate limit was reached, the scope has no calls left, or the backend timed out or exceeded the output limit (the output so far is printed) |
| 123 | Gateway error: no connection for the pack and environment (or more than one), a pin the host cannot satisfy, the backend could not be found or started, the command line would be longer than Windows allows (32,767 characters), or the core rejected the request |
| 124 | The core is not available: it could not be reached or started; for a core in a container (`TG_CORE_URL`), also a certificate that does not match, an `http` address or a missing token, on every command that talks to the core |
| 125 | Approval pending (D153): nothing ran; a person must run `tg approve <id>` in their own terminal, then the same command is run again, exactly as it was, within 15 minutes ("Approving a write") |

A backend that itself exits with one of these codes is passed through unchanged; the `tg:`
lines tell the cases apart. `tg`'s own commands (`packs`, `parse`, `core`, `admin`, `use`,
`log`) exit 0, 1 for a failure, or 2 for a usage error; `admin` and `use` exit 121 when the
tenant is not one you may use, and 124 when the core is not available. `tg core status`
exits 1 when no core runs, or, in local Docker mode, when nothing answers at `TG_CORE_URL`;
it exits 124 for the three refusals above. `tg admin audit verify` exits 1 when the chain is
broken.

## Commands

| Command | What it does |
|---------|--------------|
| `tg [--env <env>] <command-word> <args...>` | Runs a pack command through the core, starting the core if needed. `--env` (an environment's id or label) chooses the environment's connection. |
| `tg <command-word> [words] --help` | Help from the grammar, for the commands you may use. `tg <command-word>` alone is the same as `--help`. |
| `tg core start\|stop\|status` | Starts the core if none runs; asks it to stop; shows whether one answers. |
| `tg admin <noun> <verb>` | The admin commands above. Starts the core if needed. |
| `tg use [<tenant>] [--profile <name> \| --no-profile]` | Shows or sets your default tenant and stored profile. |
| `tg scope create\|list\|show\|revoke` | Creates a narrower scope for a subagent and prints its token once; lists, shows and revokes scopes ("Handing a scope to a subagent"). |
| `tg tools sync --reason R \| list` | Installs the versions the lock file lists for this machine into the tool store, or lists every entry and its state ("Tool store and versions"). Platform administrators only. |
| `tg ui [--no-browser]` | Opens the admin UI in your browser, signed in by a link that works once; with `--no-browser` it prints the address ("Signing in to the admin UI"). |
| `tg connect <pack> [--env E] [--host H] [--plan \| --rotate]`, `tg connect --status [--json]` | Sets a backend up in one guided run in an interactive terminal; shows the plan, replaces a secret, or prints each pack's state and next step ("Connect a backend"). |
| `tg connect --all --hosts <file> [--plan]` | Runs the guided set-up for every pack and environment a hosts file lists, in one terminal, offering a verified secret again for the same pack and host ("Every pack at once: `tg connect --all`"). |
| `tg approvals [--all] [--output text\|json]`, `tg approve <id> [--reject --reason R]` | Lists the requests waiting for your approval; shows one and approves it (you type the id's last four characters) or rejects it, in an interactive terminal, never with `TG_SCOPE` ("Approving a write", D153). |
| `tg whoami`, `tg catalog search\|describe`, `tg simulate`, `tg history`, `tg policy show`, `tg whitelist show`, `tg scope show` | The caller's own reads, read-only, under `TG_SCOPE` too; `--output text\|json` ("What an agent may do, and why"). |
| `tg mcp` | The same reads as eight MCP tools over stdio, for an agent's MCP client; needs a scope token in `TG_SCOPE` ("`tg mcp`: the same reads as MCP tools"). |
| `tg log show [--last N] [--json]` | Recent executions of the selected tenant. Starts the core if needed. |
| `tg serve` | Runs the core in the foreground. The client normally starts it detached. |
| `tg version` | Prints the version, Go version, platform and commit. |
| `tg packs list [--dir <path>]` | Lists the packs found, with adapter kind, command word and the number of commands in each grammar. |
| `tg packs check [--dir <path>]` | Loads and validates every pack, runs every case in its test files, prints a line per case and a summary. Exits 1 on any failure. |
| `tg packs generate --from sf\|twg --listing <file> [--describe <folder>] --pack <id> --versions <range> --command <path>... [--read <path>]... [--forbid <--flag>=<reason>]... [--target <--flag>=<kind>]... [--out <file>]` | Writes a draft grammar for the named commands from a listing captured from the CLI (`sf commands --json`, or `twg help-map --all -o json` with a folder of `twg help describe` outputs). A command is a read only when the listing marks it so (twg), or, for sf, which has no marker, when `--read` names it; anything else is a write. A write is drafted as risk `high` with a required target; a write with no target flag is left out and named in a comment above `commands:`, and when every named command is such a write the command fails instead of writing a draft that would not load. Runs no CLI. The draft is for a person to curate ([`pack-format.md`](pack-format.md) section 9). |
| `tg packs diff --from sf\|twg --old <file> --new <file> [--old-describe <folder>] [--new-describe <folder>] [--json]` | Lists commands added, removed and changed (read or write marker, flags added, removed or retyped, arguments) between two listings. |
| `tg packs generate --from mcp --listing <tools.json> [--prefix <p>] [--map <tool>=<words>]... ...` | The same for an MCP server's captured `tools/list` result. A tool becomes a command (its name without the prefix, `_` as `-`), each property a flag typed from its schema (string, enum, boolean; integer and number as int; an array of those as a repeatable flag; an object as one `json` value checked for its top-level type). An MCP listing has no marker the generator trusts: only `--read` makes a read. `tg packs diff --from mcp` also shows changed descriptions and read-only hints. |
| `tg packs generate --from gcx\|rd\|m365 --listing <capture> ...` | The same for gcx's JSON command listing and the parsed help captures of rd and m365 (`packs/<id>/listing/`). None marks reads: only `--read` makes a read. rd's and m365's help gives no types, so values are drafted as strings with a note. `tg packs diff` takes the same formats. |
| `tg parse [--dir <path>] [--hint name=value]... <pack-command> <args...>` | Parses one command and prints the typed request and rebuilt argument list, or the refusal, as JSON. Executes nothing. |

## What the backend sees

- **Arguments:** exactly the list the parser rebuilt. Never a shell, never a joined string.
- **Environment:** built from nothing. On Windows: `SystemRoot`, `SystemDrive`, `windir`,
  `USERPROFILE`, `HOMEDRIVE`, `HOMEPATH`, `USERNAME`, `APPDATA`, `LOCALAPPDATA`, `TEMP`,
  `TMP`. On Linux: `HOME`, `USER`, `LOGNAME`, `XDG_CONFIG_HOME`, `XDG_CACHE_HOME`,
  `XDG_DATA_HOME`, `XDG_STATE_HOME`, `TMPDIR`, `LANG`. Then the variables the pack's
  `environment.pass` names, copied from the core's own environment when set; `PATH` made
  only of the folders where the programs in the pack's `environment.path` were found when
  the core started (sf names `node`; a pack that names none gets no `PATH`); the pack's
  `environment.set` (for sf: `SF_DISABLE_TELEMETRY`, `SF_SKIP_NEW_VERSION_CHECK`,
  `SF_USE_PROGRESS_BAR`, `NODE_USE_SYSTEM_CA=1`, `NO_COLOR`); and the tenant's connection's
  host in the variable the pack's `connection.host.env` names (as `https://<host>` where
  the pack names a scheme: gcx, rd). A CLI pack that declares credential variables (gcx,
  rd) also gets the variables its connection's credential reference supplies, read for
  each run. Nothing else passes: the
  loader refuses a pack whose `set` or `pass` names a variable in its `environment.never`
  list (those that choose the target or carry a credential) or one the gateway fills itself.
  The pack's isolated-credential and config-folder variables are not set in local mode, so
  the developer's own login and configuration are used. In docker mode the home, XDG,
  config-folder and temp variables (`TMPDIR`, `TEMP`, `TMP`) point into the connection's
  own folder, and the pack's `connection.credential.isolated.set` variables are added (sf's
  `SF_USE_GENERIC_UNIX_KEYCHAIN=true`).
- **Program:** never a shell or a batch file (decision D55). A program found on `PATH` that
  is a batch file, or a script whose `#!` line names a shell (rd's launchers), makes its pack
  unusable; it is never started. The same holds for a script's interpreter (a `node.cmd`
  shim ahead of `node.exe` on `PATH`), the java of a Java pack, and every program
  `environment.path` names. rd is started as `<runtimes.java> -cp <jars> <main class>
  <arguments>`, with no other JVM switch and no `JAVA_TOOL_OPTIONS`, `_JAVA_OPTIONS`,
  `JDK_JAVA_OPTIONS`, `CLASSPATH` or `JAVA_HOME`. sf, which npm installs
  on Windows as `sf.cmd`, is started as `node <its run.js> <arguments>`,
  found beside `sf.cmd`; a different layout is refused when the core starts. A command line
  longer than Windows allows (32,767 characters) is refused before anything runs or is
  counted (exit 123).
- **Working folder:** an empty folder under `work/` in the state folder, never the
  caller's folder.
- **Standard input:** the null device. The one exception is sf's login import in docker mode,
  which reads the connection's auth URL there and nothing else.
- **Limits:** the pack's `timeout_seconds` and `max_output_bytes` (standard output and
  error together). On either, the whole process tree is stopped (a job object on Windows,
  a process group on Linux), what was captured is returned with a `tg:` notice, and `tg`
  exits 122. Anything the backend leaves running when it exits is stopped too.

**An MCP server** sees the same: an environment built from the same base list, the
pack's `pass`, `path` and `set`, the connection's address (as `https://<host>` where the
pack names a scheme), the variables its connection's credential reference supplies, and,
over HTTP, the loopback port it must listen on. It runs in an empty folder of its own under
`work/`, removed when it stops, with its standard input and output as the MCP channel. It
is started as the pack's program (from its install folder, else `PATH`) with its entry
script and the pack's arguments, never a shell. A tool's result is printed as structured
content (JSON) when it has any, else as its text; images and other content are counted on
standard error, not shown; a tool error exits 1.

The host executable is resolved once, when the core starts, from the PATH the core
inherited from the client that started it, and its version is read with the pack's
`version.args`. If no grammar covers the pinned version, the pack's grammar is used and
each execution is marked `unverified_version`, unless the connection requires an exact
grammar, in which case the command is refused (exit 123).

## Build and test

Requires Go 1.27.4. Dependencies: the standard library, `gopkg.in/yaml.v3`,
`modernc.org/sqlite` (pure Go, so no C compiler), `golang.org/x/sys` (the Windows Credential
Manager store) and, for the OpenTelemetry log export, `go.opentelemetry.io/otel`, `otel/log`,
`otel/sdk`, `otel/sdk/log`, `otel/exporters/otlp/otlplog/otlploghttp` and
`github.com/go-logr/logr`, with the modules they need. Build with
`CGO_ENABLED=0`.

Windows (PowerShell):

```powershell
$env:CGO_ENABLED = '0'
gofmt -l cmd internal           # prints nothing when the code is formatted
go vet ./cmd/... ./internal/...
go test ./cmd/... ./internal/...
go build -o bin/tg.exe ./cmd/tg
$env:GOOS = 'linux'; go build -o bin/tg ./cmd/tg; Remove-Item Env:GOOS   # Linux binary
```

Linux:

```sh
export CGO_ENABLED=0
gofmt -l cmd internal
go vet ./cmd/... ./internal/...
go test ./cmd/... ./internal/...
go build -o bin/tg ./cmd/tg
GOOS=windows go build -o bin/tg.exe ./cmd/tg
```

### Building with the admin UI

Go builds and tests need no Node: without the `tgui` build tag the binary embeds only a
page that says the UI was not built (`internal/webui/placeholder`). A release build builds
the UI into `internal/webui/dist` (not tracked) and builds `tg` with `-tags tgui`, which
embeds that folder; a `tgui` build without it fails to compile. The UI must be built with
`VITE_API_MODE=http`, or it runs against its in-memory mock.

```powershell
$env:VITE_API_MODE = 'http'
pnpm --dir ui install --frozen-lockfile
pnpm --dir ui build --outDir ../internal/webui/dist --emptyOutDir
Remove-Item Env:VITE_API_MODE
$env:CGO_ENABLED = '0'
go build -tags tgui -o bin/tg.exe ./cmd/tg
```


To try the whole thing without any real backend, `scripts/demo-core.ps1` does the steps
above into a throwaway folder (default `$env:TEMP\tg-demo`), builds the fake backend, points
a copy of the `glab` pack (and, without `-Packs`, of every other pack the fake can stand in
for) at it, seeds a connection, a rule, a whitelist entry and two
executions, and signs you in with `tg ui`. Every `glab` command there runs the fake, which
only echoes its arguments. `-BrandDir <folder>` serves a brand; `-NoBrowser` prints the
sign-in address instead.

To check against a real core, three more switches do the setup in the same run,
all written into `config.yaml` before the core first starts, so nothing needs a restart:

- `-Packs <names>` copies exactly `glab` and those packs. Without it the script copies in
  `glab` and every other pack under `packs/` that the fake can stand in for: all but a pack
  started through Java (`executable.java`; today `rd`), found from the pack files, not a list.
  A CLI pack's executable becomes the
  fake, which reports the lowest version the pack's grammar accepts (`FAKEBK_VERSION` in the
  copy's `environment.set`); a pack started through an entry script (`sf`, `m365`) runs the
  fake directly, and one started through Java (`rd`) is refused with a message. An MCP pack
  gets an `mcp_servers` entry naming a stand-in folder under `<Dir>\mcp-servers` that holds an
  empty entry script, run only if one of its commands is called, with the lowest version its
  grammar accepts. The copies must pass `tg packs check`. A pack copy from an earlier run that
  is not selected again is removed, so a run loads exactly the packs it selects.
- `-EnvFileDir <folder>` names the folder for env file credential references (default
  `<Dir>\envfiles`); it is created if needed and added to `credentials.env_file_dirs`. The
  demo core always has one, because its `config.yaml` also sets
  `credentials.offer_os_store: false`: Add connection and `tg connect` against it offer an env
  file there, never `os_store`, so clicking through never writes a demo secret into the
  machine's real Windows Credential Manager.
- `-LinkFile <file>` writes the single-use sign-in link to that file instead of printing it
  (no browser is opened), so the code does not appear in a transcript.

The script replaces only copies it made and creates nothing outside `-Dir`, except the
`-EnvFileDir` and `-LinkFile` paths you name.

```powershell
./scripts/demo-core.ps1
./scripts/demo-core.ps1 -Dir $env:TEMP\tg-check -NoBrowser -Packs twg,gcx `
  -EnvFileDir $env:TEMP\tg-check\envfiles -LinkFile $env:TEMP\tg-check\link.txt
```

The tests never run a real backend, never touch the real state folder and use no
network: each test sets `TG_HOME` to its own temp folder, and the backend is a fake
(`internal/fakebackend`), a small program (`cmd/fakebk`) that each test package that runs it
builds once into its temp folder with the Go toolchain running the tests, runs once so its slow
first start on Windows falls in setup, and hard-links under the names its packs run (`fakebk`,
`node`, `sf`; a copy only where a link cannot be made), so no test may write to an installed
file. A copy of the whole test binary started too slowly on Windows, and a freshly written
program is slow the first time (decision D84). `cmd/tg`'s `tg` is still a link to its
test binary, and the tool-store tests zip `internal/core`'s test binary as the fake their syncs
install, because a fresh copy of it starts faster the first time than one of the small fake.
Tests in `internal/` use invented people. The end-to-end tests in `cmd/tg` run real `tg`
processes, whose core records the account running the tests in that test's throwaway
database.

Most tests in `internal/core` and the end-to-end tests in `cmd/tg` run in parallel
(`t.Parallel`), each on its own state folder, packs, database and core, so a package fits
Go's 10-minute limit on a loaded Windows machine. A test stays sequential when it sets the
process environment (`t.Setenv`), changes a package variable, writes into the shared folder
the fake is installed in, installs fresh executables through the tool store, or must finish
something inside a short wall-clock window (an idle timeout, a queue wait, a 1 s limit, many
concurrent runs): Go runs every sequential test first, so those keep the conditions they
were written for. The rule is written beside the test helpers (`internal/core`'s `env`,
`cmd/tg`'s `e2e`); a new test follows it.

Measure the gateway's overhead against the 50 ms budget ([`architecture.md`](architecture.md)
section 11):

```sh
TG_MEASURE=200 go test ./cmd/tg -run Measure -v
```

With policy, command settings and the profile read from the database (one
read transaction per request; compiled versions from memory), 200 requests to a warm core
on a Windows developer machine took a median of 3.3 ms of gateway time (p95 6.4 ms) as the
core reports it, the execution record's write included.

With a session or scope token checked on every request (one more read
transaction) and, under a scope, the budget counted (one more write), 200 requests each
to a warm core on the same machine took a median of 3.3 ms of gateway time with a session
token (p95 6.5 ms) and 3.1 ms with a scope token (p95 5.9 ms), as the core reports it.

Fuzz the parser for 30 seconds:

```sh
go test ./internal/grammar -run '^$' -fuzz FuzzParse -fuzztime 30s
```

## Layout

| Folder | What it holds |
|--------|---------------|
| `cmd/tg` | The entry point, subcommand dispatch, `serve`, `admin`, `use` and `log show`. |
| `cmd/fakebk` | The fake backend as a program of its own, for tests only: its `main` runs `internal/fakebackend`. |
| `internal/client` | The thin client: sends requests, calls the admin API, starts and stops the core, reads git hints. |
| `internal/core` | The core: HTTP guard, caller, tenant, profile and connection resolution, the execution pipeline (`decide`, shared with the simulator), help, first-start bootstrap, the pack mirror, the imports of an older `config.yaml` and `policy.yaml`, the platform's first policy, and the supervision of MCP servers and their calls. |
| `internal/admin` | The admin API under `/api/v1`: route table with a rule per route, handlers (policies, profiles, whitelists, command settings, the simulator), response shapes. |
| `internal/storage` | The storage interfaces (`Store`, `Tx`, `TenantScope`, `PlatformScope`), row types and the audit hash chain. |
| `internal/storage/sqlite` | The SQLite implementation and its numbered migrations. |
| `internal/runner` | Runs a CLI backend with its environment, folder, limits and process tree; starts a long-running MCP server the same way. |
| `internal/mcp` | The small MCP client: JSON-RPC over stdio and streamable HTTP, `initialize`, `tools/list`, `tools/call`, results mapped to standard output. |
| `internal/credential` | Credential providers: the Windows Credential Manager behind an interface, a memory store for tests, the env-file reader. |
| `internal/policy` | The evaluator (layers, rules, whitelists, the pattern rules) behind an interface, and the `policy.yaml` reader for the one-time import. |
| `internal/config` | Loads `config.yaml`, and an older `config.yaml`'s connections once for the import. |
| `internal/toolstore` | The tool store: parses `tools.lock.yaml`, downloads over https, checks the sha256, unpacks under the unpack rules and moves a version into place. The core mirrors it into `backend_version` (`internal/core/toolstore.go`). |
| `internal/execlog` | The execution log interface and its database store. |
| `internal/ids` | Sortable unique ids. |
| `internal/redact` | Masks secret-looking values in logged arguments and audit images. |
| `internal/state` | The state folder, the state file, the start lock, process identity checks. |
| `internal/webui` | Serves the embedded admin UI and the brand folder: the placeholder page, or the built UI with `-tags tgui`; content types, the Content-Security-Policy and the other headers. |
| `internal/wire` | Endpoints, request and response bodies, reserved exit codes. |
| `internal/token` | Session and scope tokens and sign-in codes: making them, their shape, their SHA-256 hash. |
| `internal/pack` | Loads and validates `pack.yaml` and grammar files, strictly. |
| `internal/grammar` | Parses arguments against a grammar and rebuilds the backend argument list. |
| `internal/packtest` | Runs a pack's `tests/commands.yaml`. |
| `internal/discover` | Reads captured CLI listings (`sf commands --json`, twg's help map and describe outputs, gcx's command listing, rd's and m365's parsed help) and MCP tool lists, writes draft grammars, and compares two listings. |
| `internal/packfixture`, `internal/fakebackend` | Test fixtures: a demo pack, and a fake backend with its pack. |
| `internal/version` | Version and build information. |
| `packs/` | The integration packs: `glab`, `sf`, `twg`, `gcx`, `rd`, `m365`, `sqlcmd`, `psql` and `consul`. `packs/<id>/listing/` holds the CLI listing or MCP tool list a grammar was drafted from. |
| `docker/` | Local Docker mode's image: the Dockerfile, its entrypoint, `compose.yaml` and `compose.ca.yaml`, and `tools.lock.yaml` for linux-amd64 (glab, gcx, twg, with the vendors' URLs and checksums). `docker/README.md` has the steps. |
| `examples/` | Example `config.yaml`, a `tools.lock.yaml` (invented URLs), a `policy.yaml` to import, the bug-analysis profile's commands, and a subagent scope with constraints and limits. |
