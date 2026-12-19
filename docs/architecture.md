# AI Tool Gateway — architecture proposal

**Status:** design document; sections marked As built describe the implementation.

`tg` is the gateway's command.

## 1. What the design has to achieve

| Requirement | Where the design answers it |
|-------------|-----------------------------|
| Agents use a CLI, in the native shape of each system's own CLI, behind a prefix | Sections 3 and 5 |
| Backends are existing vendor CLIs and MCP servers; APIs only by decision | Section 4 |
| A new integration is easy to add | Section 4: an integration is a pack of data files, not core code |
| Several versions of a backend can run at the same time | Section 6 |
| Runs locally, in Docker, or hosted | Section 10 |
| Tenants are teams, departments or individuals; platform rules cap them | Sections 7 and 8 |
| Whitelists of targets per environment (orgs, repositories, deployment environments) | Section 9 |
| A subagent can be given a narrower tool set than its parent | Section 7 |
| Fast | Sections 9 and 11 |
| Browser admin application in the MVP | Section 12 |

## 2. Overview

```
Agent (Claude Code first; Kiro later)
   |  runs:  tg glab mr list --repo group/project
   v
tg client            thin: sends the arguments, prints the answer.
   |                 Holds no integration credentials. Makes no decisions.
   v  local socket, or HTTPS when hosted
tg core              one process, modular:
   |   identity and scopes -> grammar parse -> policy -> limits -> approval
   |   -> execute -> shape and redact the response -> log
   |   also: catalog, backend manager, credential broker, admin API and UI
   v
Adapters             two kinds in the MVP:
   |   CLI runner   starts a pinned vendor CLI with an argument list
   |   MCP client   calls a tool on an MCP server the core keeps running
   v
glab, sf, twg, gcx, rd, m365, sqlcmd, psql, consul ...   and   MCP servers
   v
GitLab, Salesforce, Jira, Confluence, Grafana, Loki, Rundeck, Teams, SQL Server,
PostgreSQL, Consul and others
```

One binary plays both roles: `tg <command>` is the client, `tg serve` is the core. The
admin UI is built to static files and served by the core.

Agents reach the core in one of two ways, both through the same policy, limits and
execution log:

- **The `tg` CLI**, the main interface in every mode. In local mode it starts and talks to
  a core on the same machine; with Docker or hosted mode it talks to the remote core over
  HTTPS. Same binary, same commands (section 10).
- **An MCP front end**, after the MVP, for agents that have no shell. It exposes a small
  fixed set of discovery tools, not one tool per command (section 3), so a client never
  loads a large tool list it will not use. Its read-only part is built (D58): `tg mcp`, a
  stdio server the agent's MCP client starts with a scope token (section 10.1, "D58").

## 3. The agent's view

- **Native commands.** `tg glab mr list --repo group/project --state opened` takes the
  arguments `glab` takes and returns what `glab` returns, including its exit code.
- **Help.** `tg glab --help` and `tg glab mr --help` are answered from the grammar, without
  starting `glab`, and show only what the caller may use.
- **Search.** `tg search "pipeline status"` finds commands across all integrations the
  caller may use. This is the one verb the gateway adds.
- **MCP-backed systems** follow the same pattern: `tg <pack> <tool> --<argument>`,
  with one command per MCP tool and help generated from the tool's schema.
- **Gateway messages** go to standard error with a `tg:` prefix, so they never mix with
  the backend's output. Gateway outcomes use reserved exit codes: denied, approval
  pending, limit reached, gateway error.
- **Large results** are cut at a size limit with a notice that says how much was cut and
  how to get the rest (a file in local mode, a result id when hosted).
- **Context hints.** `glab` works out the project from the git remote of the folder it
  runs in. When the core runs elsewhere it cannot see that folder, so the client sends
  the folder's remote and branch as hints. The core treats a hint like any other argument:
  it is checked by policy before it is used.

Nothing about a tool enters the model's context until the agent asks for help or search.
For `glab` and `sf`, which models already know, an agent can often skip both.

**Agents without a shell** (after the MVP) get the same view through an MCP front end
served by the core, built on **dynamic discovery**:

- A small, fixed set of tools mirrors the CLI: search the catalog (`tg search`), describe
  one command (`--help`), and run a native-shaped command line. Exact names are settled
  when it is built.
- Search and describe return only the commands the caller's policy, profile and scope
  allow, as the CLI's help does.
- The tool list never grows with the number of integrations or commands, so connecting
  costs the same few tool definitions whether the catalog holds ten commands or a
  thousand. One MCP tool per command was rejected for that reason.
- A run goes through the same parse, policy, limits, execution and log as a CLI call;
  the front end is another client, not another path.

**As built in D58: the read-only tools.** `tg mcp` serves eight fixed
tools over stdio, each one of the caller's own reads under `/api/v1/me` that the CLI also
calls: `whoami`, `catalog_search`, `catalog_describe` (the search and describe above),
`simulate`, `history`, `policy_show`, `whitelist_show`, `scope_show`. The run tool is not
built; it is one more entry in the same fixed list. The details are in section 10.1, "D58".

## 4. Integrations are packs

Adding an integration must not mean changing the core. The core knows two adapter kinds.
Everything specific to one system lives in a pack: a folder of data files.

```
packs/glab/
  pack.yaml            id, adapter kind (cli or mcp), command name, how to detect the version,
                       install recipes, how credentials and environments are injected
  grammar/1.x.yaml     the commands, flags and arguments for a version range
  defaults.yaml        suggested read-only profile; everything else starts disabled
  tests/               sample commands with the decision each must produce
```

**The grammar** is the centre of a pack. For each command it records:

- the command path, its flags and positional arguments, with types;
- whether it reads, writes, executes or deploys, and its risk level;
- which arguments name a resource (the project, org, index or space), so policy can match
  on them;
- which flags the gateway sets itself and the caller may not (host, org, profile, config
  file);
- whether a result may be cached, and for how long;
- whether the command depends on files in the caller's working folder.

**Where a grammar comes from**

- *CLI packs:* a generator reads the CLI's own command listing where it has one, and its
  help text where it does not. A person then marks read or write and the risk. What the
  CLIs offer:
  - `twg help-map --all -o json` lists its commands and already marks which ones write.
  - `sf commands --json` lists its commands with their flags, but has no read or write
    marker and is slow, so it is read once per version.
  - `glab` has no JSON listing. Its command tree can be walked through the completion
    interface, and read or write has to be marked by hand.
- *MCP packs:* the generator reads the server's tool list. Each tool becomes a command and
  each schema property a flag. The server's own "read-only" hints are treated as a
  suggestion to the reviewer, never as fact.

**Discovery** is the same generator run against an installed version and compared with
the catalog. New and changed commands appear in the admin UI, disabled, for review.

**Free-form arguments** carry a whole query or request in one value. It was decided
(D49, D50) that the gateway wraps the tool layer and does not inspect what is
inside such a value; the checks first proposed here (a parsed SOQL query matched against
objects and fields, project and space limits inside JQL and CQL) are deferred. As built:

| Route | What the gateway does |
|-------|-----------------------|
| `glab api` | Not in the grammar: refused. Since D138, three reads (`repo tree`, `repo file`, `repo search-code`) each run one fixed GET endpoint of it through a backend template, filled only from typed values (section 10.1) |
| `sf data query` | Free-form: one whole permission, bounded by the org whitelist, policy, limits, scopes and the login (section 9) |
| `sf apex run` and every sf command that writes or executes | Not in the grammar: refused |
| `twg` with JQL or CQL | Free-form, as `sf data query`, bounded by the site whitelist |
| Loki queries | A CLI pack (`gcx`) after D53; the same principle applies |

**Adding an integration, start to finish:** write `pack.yaml`, run the generator, review
the grammar, add the pack's tests, register a connection with credentials, enable the
commands wanted. No core release is needed when packs are loaded from a folder.

**A third adapter kind,** calling an API directly, is added only by a design decision
for a system. It plugs into the same contract.

## 5. The path of one command

1. **Client.** Sends the arguments as a list, never as a shell string, with the session
   token, the chosen tenant, any scope token and the context hints.
2. **Identity.** The core resolves the person, tenant, profile and scope chain.
3. **Resolve.** Integration → the tenant's connection for the chosen environment → the
   backend version pinned on that connection → the grammar for that version.
4. **Parse.** The arguments are parsed against the grammar into a typed request: command
   path, flags, resources, operation type, risk. Anything not in the grammar is refused,
   and the refusal lists what is accepted.
5. **Policy.** Platform rules, then tenant rules, then the profile, then the scope. The
   result is allow, deny, approval required, or allow with restrictions. No matching rule
   means deny. **D146, built:** before policy, the read-only rule is now the write-class
   check (section 9, "Writes"): a write is denied unless its pack's `writes.enabled` switch
   is on, it never runs under a scope token, and for now it runs in mode 1 only (a
   write in docker mode is refused, exit 123, since a docker connection's token is
   `read_api`; threat model C13); `execute` and `deploy` keep the read-only refusal.
6. **Limits.** Rate and concurrency, per identity and per backend.
7. **Approval,** if required. The request is stored with a hash of its typed form and the
   client exits with "approval pending" (exit 125). **Built (D153):** a
   person approves it in their own terminal with `tg approve <id>` (the admin UI does not list
   pending requests yet), then the agent runs exactly the same command
   again, with the same files, within 15 minutes; the binding must match exactly and one
   approval allows one run (section 9, "Approvals"). This replaces the earlier text, which
   said "in the admin UI".
8. **Execute.** The adapter runs the backend with the connection's credentials injected
   (section 8), a clean environment, a time limit and an output limit.
9. **Shape.** Size limit, redaction of secrets and of fields that policy withholds.
10. **Log.** The decision and the execution are recorded. The client receives the output
    and the exit code.

Steps 2 to 6 use data held in memory. Step 8 is where almost all the time goes.

## 6. Versions side by side

Three different things have versions, and each is handled separately.

| What | Example | How it is handled |
|------|---------|-------------------|
| The backend program | `glab` 1.115.0 and a later release; an MCP server at a pinned version | A tool store with one folder per version; installs never overwrite |
| The grammar | Commands that exist in one release and not another | Each grammar file states the version range it covers |
| The upstream server | An older server now, a newer one later | Each connection names its server and the backend version that suits it |

- **Tool store.** `tools/<pack>/<version>/<platform>/` in the state folder, each with a
  recorded source and checksum (built; section 10.1). Installing a new version adds a folder. In local mode there is also a `host` entry: the
  CLI already on the machine, with its version detected at start-up.
- **Connections pin a version.** A connection is one tenant's link to one system in one
  environment: upstream address, credential reference, backend version. Two connections
  can pin different versions of the same backend and run at the same time. Example:
  an older production server through one backend version, and a test instance on a newer
  server through the current one.
- **Policy survives upgrades.** Rules refer to command paths (`glab mr list`), optionally
  limited to a version range, so an upgrade does not orphan them.
- **Installs and upgrades are done in the repository.** A lock file in the repository
  lists every backend version the gateway may use, with its source and checksum. Adding or
  upgrading a backend is a reviewed change to that file. `tg tools sync` then fetches what
  the lock file names into the tool store and verifies each checksum. The admin UI shows
  versions and the command diff. Sync is one platform-administrator route that installs
  only what the lock file lists, and refuses scope tokens, so an agent cannot trigger an
  install, and nothing can install a version the lock file does not name (section 10.1).
- **Upgrade and rollback.** Add the new version to the lock file beside the old one, sync,
  run discovery, review what changed, move the connection's pin. Rolling back is moving
  the pin back.
- **A host version with no matching grammar** uses the nearest older grammar and the
  execution is marked "unverified version" in the log. An administrator can require an
  exact match instead.
- **MCP servers** are versioned the same way. The core runs one server process per
  connection, so two versions of one server never share a process.

## 7. Identity, tenants and scopes

- **People and tenants.** A tenant is an individual, a team or a department. A person can
  belong to several and chooses one per session (`tg use <tenant>`, or a variable in the
  shell). Platform administrators sit above tenants.
- **Profiles.** A profile is a named set of allowed commands with restrictions, owned by
  the platform or a tenant: bug analysis, development, deployment and so on.
- **What a session may do** is the overlap of four things: the platform's rules, the
  tenant's rules, the profile, and the scope if there is one. Each can only narrow.
- **Subagent scopes.** A parent creates a scope and hands the token to the subagent:

  ```
  tg scope create --allow "glab mr view" --allow "gcx metrics query" --env uat --ttl 30m --max-calls 200
  ```

  The core checks every part of the new scope against the parent's own permissions and
  refuses anything wider. The scope is stored by the core, so it can expire, run out of
  calls or be revoked. Every execution under it is logged with the chain: person, parent
  session, scope.
- **How hard the limit is.** A scope is a hard limit when the subagent cannot reach the
  parent's token, as in a separate process or container. In a shared shell it is a
  guard-rail. A harness hook that forces the scope onto every `tg` call can close that gap
  later.

**As built.** The rules decided while building:

- **Three tokens.** The core's own token (in `core.json`) only obtains a session token
  (`POST /agent/v1/session`), checks health and stops the core. Every exec, help and admin
  request carries a session token (`tg_sess_...`) or a scope token (`tg_scope_...`); the
  core's own token is refused there, and a session or scope token is refused on the
  session, health and stop endpoints. A token is 32 random bytes; only its SHA-256 is
  stored; it is shown once, when it is issued, and compared in constant time.
- **Sessions.** A session is issued to the person the core identifies (in local mode the
  operating-system user) for the selection the client sends: `TG_TENANT`, `TG_PROFILE`,
  `TG_CLIENT` (normalised to `claude-code`, `kiro` or `other`). It is bound to the tenant
  and profile that selection resolves to, lives 12 hours, and can be revoked
  (`POST /tenants/{id}/sessions/{session_id}/revoke`, by its person or a tenant
  administrator), which revokes its scopes too. When the selection does not resolve (a
  tenant the person is not in, a profile they may not use), the session is bound to their
  default tenant, else their first membership, and no profile, so the request that
  follows is refused and logged by the executor exactly as before; a person in no tenant
  gets no session. On every request the core still resolves the caller, tenant and profile
  from the database (membership, suspension, profile status); when a session token's
  selection resolves to another tenant or profile than the session's, the core answers
  `409 session_mismatch` without deciding or logging anything, and the client gets a new
  session and sends the request once more. The person of a session or scope token is the
  session's: the identification hook is used only when a session is issued.
- **The client keeps sessions** in `sessions.json` in the state folder, one per selection,
  across core restarts, and replaces one that has less than an hour left, or that the
  core refuses (401, or 409 `session_mismatch`), once per request. The file holds tokens
  in plain text, like `core.json`, readable only by the user: in local mode that is the
  guard-rail it already was.
- **Scopes reach the client through `TG_SCOPE`.** `tg scope create` prints the token once,
  with the line that sets `TG_SCOPE` for the subagent. A client with `TG_SCOPE` set sends
  that token and nothing else; when the core refuses it the client stops (exit 121) and
  never falls back to a session or the core's own token. It still reads `core.json` for the
  port and to start the core. With a scope token, the tenant and profile are the scope's
  session's; a `TG_TENANT` or `TG_PROFILE` that names another is refused (121, source
  `gateway`), and the stored `tg use --profile` default does not apply.
- **A scope token cannot change anything.** On the admin API it may call `GET /me` and
  `POST /tenants/{id}/scopes` (a narrower child), and from D58 the caller's own reads under
  `/me` (section 10.1, "D58"), which the core narrows to the scope; nothing else, reads
  included (`403 scope_forbidden`, decided before the route's own rule). Every route names its rule
  for scope callers in the route table; a route without one is refused and fails
  `TestEveryRouteHasAScopeRule`, and the contract marks the allowed ones `x-tg-scope:
  allowed`. A revoked or expired scope token is refused on the admin API (401) and denied
  and logged on exec (121, source `scope`).
- **Scope contents:** command patterns per pack, target patterns per pack and target kind
  (the policy's pattern rules), an optional environment, an expiry and a call budget. A
  request under a scope must pass the scope and every scope above it: a command one of
  each scope's patterns covers; for a pack a scope lists targets for, a target one of its
  patterns of that kind matches, and a kind with no pattern reaches nothing; a scope that
  lists no targets for a pack does not narrow that pack's targets (the whitelists still
  apply in full). A scope's environment applies to packs that have environments: the
  request must be in it, and a request that names no environment (`--env`, `TG_ENV`) uses
  it to choose the connection. Packs without environments (glab) ignore it. (This target
  rule was accepted as built, D46(b).) A scope can also list
  Jira projects and Confluence spaces of a site it lists (section 9, "As built:
  secondary targets").
- **Narrow only, checked part by part** when a scope is created, in the write transaction
  that stores it, against the session and every scope above: every command a pattern
  covers in the pack's grammars must be a read the tenant enabled and that is reviewed,
  allowed by every policy layer of the session (in the scope's environment; a version
  range counts only for a request's pinned version, so a version-ranged allow does not
  count here) and by every scope above; a pattern that covers no command is refused; every
  target a pattern matches must be reachable through the session's whitelists (the
  platform's when it has entries, the tenant's, the profile's) and through the patterns of
  every scope above that lists targets for that pack; the environment must be one of the
  tenant's, and the parent scope's when it has one (a child that names none takes it); the
  expiry may not outlive the session or any scope above; the budget may not exceed the
  parent scope's remaining calls. Anything wider is refused whole
  (`403 wider_than_parent`). Without `--ttl` a scope lives an hour, and without
  `--max-calls` it has 100 calls, each cut to what the parent has left; a default never
  asks for more than the parent may give. Scopes stand at most 8 deep.
- **Budget and expiry.** A call is counted against the scope's own budget right before
  the backend runs, in one atomic statement that also checks revocation and expiry, so
  concurrent calls never overspend. Calls that are refused, and calls whose backend never
  starts (the call is given back, the one decrement the schema allows), are not counted. A child does
  not draw from its parent's budget for now: a parent can hand out several children
  whose budgets together exceed its own remaining calls. A spent budget is decision
  `limited`, source `scope`, exit 122.
- **Revocation** of a scope revokes every scope created from it, in one statement; of a
  session, every scope descended from it. A scope token cannot revoke anything, its own
  scope included; its person or a tenant administrator can (`tg scope revoke`).
- **Logging.** Every execution under a scope records the person, the scope's session and
  the scope. Creating and revoking a scope, and revoking a session, write audit events;
  issuing a session does not (accepted as built, D46(b)). The reason is optional
  when creating or revoking a scope and when revoking a session (D46(b)).
- **Local mode.** A scope is a guard-rail there, not a hard limit: the subagent shares the
  parent's shell and user, can read `core.json` and `sessions.json`, and can unset
  `TG_SCOPE`. It stops a subagent that follows its instructions, or makes an honest
  mistake, from doing more than it was given; it does not stop one that sets out to get
  around it. A harness hook that forces the scope onto every call is later work.
- **Kiro** uses the same CLI. Nothing in the design depends on Claude Code; what is not
  built yet is Kiro's instruction file and its agent rules.

## 8. Credentials

The core has a credential broker with interchangeable providers. The database stores
references, never the secrets.

The modes are numbered as in section 10: 1 local native, 2 local Docker, 3 local Docker with
isolated auth, 4 remote hosted with isolated auth.

| Provider | Used in | What it does |
|----------|---------|--------------|
| Host | Mode 1 | Holds nothing. The CLI runs with the developer's own login |
| OS credential store (`os_store`) | Mode 1 | Holds secrets for backends that have no per-developer login. Built on Windows (the Credential Manager) |
| Env file (`env_file`) | Modes 1 and 2 | Reads named variables from a file the reference names, such as an existing `.env`. Built; in mode 2 the folder is mounted into the container and listed in its `config.yaml` (D60) |
| Mounted secrets | Mode 2 | Reads secrets the developer gives the container. Built as an env file in a mounted folder (`env_file`): no separate provider |
| Volume store (`volume_store`) | Mode 2 | Holds secrets set through the core's API (`tg admin credential set`) in the container's state volume, as `os_store` does on Windows: one file per variable, 0600, not encrypted. Built (section 10.1) |
| Per-person store | Mode 3 | The container's encrypted store, keyed by connection and person, filled only by enrolment or the core's OAuth sign-in. Planned, after the MVP |
| Secret manager | Mode 4 | The per-person store's back end when hosted. Chosen per deployment |

Each pack says how a credential reaches its backend: which variables, which config folder.
Outside mode 1 each connection gets its own config folder, so tenants never share a
login. Mode 1 sets none of these, so the developer's own login is used.

| CLI | Variable that moves its config and logins | Tested |
|-----|-------------------------------------------|--------|
| `glab` | `GLAB_CONFIG_DIR` | Yes, with an empty folder |
| `sf` | `USERPROFILE` on Windows (`HOME` has no effect there); `HOME` on Linux is expected, untested | Yes on Windows, with an empty folder |
| `twg` | `TWG_CONFIG_DIR` (undocumented) or `APPDATA` | Yes, with an empty folder |

Still to prove: that a real login made inside a redirected folder stays entirely inside
it. What a review of each CLI's documentation and installed source found, not yet run
with a real login (a working note):

- **`sf`** encrypts the tokens in `<home>/.sfdx/<username>.json` with a key that on Windows
  is the plain file `<home>/.sfdx/key.json`, not the Credential Manager, so the key follows
  the `USERPROFILE` redirect with the logins. On Linux sf uses that file when
  `SF_USE_GENERIC_UNIX_KEYCHAIN=true` is set; otherwise it tries libsecret and falls back to
  the file when libsecret is missing.
- **`twg`**'s default store is a plain file in its config folder, which follows the
  redirect. Its opt-in encrypted store keeps a root key apart from the database: on Windows
  in the Credential Manager, per Windows user, so a `TWG_CONFIG_DIR` redirect separates the
  database but not the key; on Linux, which has no OS vault for it, in
  `TWG_AUTH_STORAGE_KEY`.
- **`glab`** keeps a real login in the OS keyring by default, outside `GLAB_CONFIG_DIR`
  (only an empty folder was tested), so the folder alone is not proven to isolate a real
  login. A token given in `GITLAB_TOKEN` is not stored.

Each pack also carries the settings that keep its backend quiet. In testing, `glab` with a
fresh config sent a usage report to the public gitlab.com and checked for updates. The
pack must switch both off.

Credentials are never sent to the client, written to a log or returned by the API.

**As built (decision D52): credentials for MCP servers.**

- **A reference per connection.** A connection names a credential reference of its tenant
  (`credential_ref`). The reference says the provider and which variables it supplies, by
  name; the database never holds a value. `host` holds nothing (CLI packs, and MCP packs
  that need no secret). An MCP pack says which variables a reference may supply
  (`connection.credential.variables`, each required, and `variable_patterns`, by prefix and
  suffix), and a connection is refused (422) when its reference supplies another name or
  lacks a required one; the same check runs again when a server starts. A CLI pack's
  connection takes only `host` (a CLI pack may also declare
  credential variables; below). **A reference serves one connection**: a
  connection that names a reference another connection already uses, active or disabled, is
  refused (409 `credential_shared`), so two connections never share secrets.
- **`os_store`: the Windows Credential Manager**, through `advapi32` with
  `golang.org/x/sys/windows` (approved), behind the `credential.Store` interface. One
  generic credential per variable, named `tg/<reference id>/<variable>`: the name comes from
  the gateway's own id, so a reference can never read another program's entry. `tg admin
  credential set <id> <variable>` reads the secret from standard input (not echoed at a
  terminal; never an argument) and sends it in the body of `PUT
  .../credentials/{id}/secrets/{variable}`. The core first commits `rotated_at` and the
  audit event `credential_ref.secret.set` (which names the variable, never the value), then
  writes the store; when the store refuses, `credential_ref.secret.set_failed` is recorded
  and the call answers 502. So a commit that fails writes no secret, and a secret is never set
  without its record (data-model.md section 18). The API never returns a value, and its
  errors never quote one (the secret's body is decoded without echoing the decoder's
  error). Removing a reference commits the removal first, then deletes its entries, so no
  entry is ever gone behind a reference that still looks active; an entry the store keeps is
  named in the answer, behind a reference nothing reads again. Removal is refused while an
  active connection uses the reference, and a removed reference is kept, marked, and never
  used again. On
  Linux the store is not available yet (every call fails with a message); local
  Docker mode will use env files, mounted secrets or its volume store. Tests use
  `credential.Memory`; one integration test runs against the real store only when `TG_TEST_WINCRED=1`.
- **`env_file`**: the reference names an absolute, clean, local path, with forward slashes
  or the platform's separator (converted to the platform's form before any check, and
  stored and used in that form; the folders in `config.yaml` likewise) (UNC `\\host\share`,
  device `\\?\` and `\\.\` and relative paths are refused) of a file that lies inside a folder
  `config.yaml` lists under `credentials.env_file_dirs` (decision D60; with none, no
  env file can be used). The path as given must lie under one of the folders first (whole
  path elements, case-insensitive on Windows), checked before anything is opened, so a link
  on a path outside every folder, to a network share say, is never followed. Then the folder
  check is made on the file's **real path**, worked out from
  the open handle (every symbolic link, junction and mount point resolved: Windows'
  `GetFinalPathNameByHandle`, `/proc/self/fd` on Linux) against each folder's real path, so
  `..`, a link or a junction cannot leave the folder, and the file is then read from that same
  handle, so it cannot be swapped between the check and the read. It is checked when the
  reference is created and again before every read; the server's fingerprint looks at the
  file only when it passes. The file (a regular file, at most 1 MiB) is read as
  `NAME=value` lines (comments, `export`, single and double quotes) and only the
  reference's variables are kept. A variable that is missing, given twice, empty or holds a
  control character refuses the start, naming the variable and line, never the value. Tenant
  administrators may still create references: the folders are the machine owner's choice of
  files any tenant administrator of this core may use.
- **Where a secret goes.** Only into the environment of its own connection's server
  process, read when that process starts. It is not logged: when a server fails, the end of
  its standard error is logged with every secret of its connection replaced by
  `[redacted]` and the redaction patterns applied. It is not in the database, an execution
  row, an audit event, an API answer, the UI (which shows API answers), the cache key or the
  server's fingerprint (which holds `rotated_at` and the env file's size and time, so a new
  secret starts a new server without the core holding the old one).

**As built (D52 applied to CLI packs, D53): `gcx`, `rd` and `m365`.**

- **A CLI pack may declare credential variables**, with the MCP rules
  (pack-format.md section 2): `gcx` needs `GRAFANA_USER` and `GRAFANA_PASSWORD` (Grafana
  basic auth, the login the backend tests proved), `rd` needs `RD_TOKEN`. Neither CLI has a
  personal sign-in the gateway could use, which is D52's case. A connection of such a pack
  must name an `os_store` or `env_file` reference that supplies every required variable
  and nothing the pack does not take (422 `credential_required` or
  `credential_not_applicable` otherwise); one reference per connection; D60's folder rule
  for env files; nothing set in `credential.host`. A CLI pack that declares none (glab, sf,
  twg, m365) is unchanged in local mode: the developer's own login, and its connections take
  only `host`. Each of the four also declares an isolated route for Docker and hosted modes
  (`connection.credential.isolated`, never set in local mode; built for mode 2):
  glab a config folder and a token (`GLAB_CONFIG_DIR`, `GITLAB_TOKEN`), sf `HOME` and
  an auth-URL import (`SFDX_AUTH_URL`, replacing `SF_ACCESS_TOKEN`), twg
  `TWG_CONFIG_DIR` and `TWG_TOKEN` with an optional `TWG_USER`, m365 `HOME`. For glab the folder alone is not proven to isolate a
  real login, which glab keeps in the OS keyring by default (above).
  A service-account token for Grafana (`GRAFANA_TOKEN`) was not offered then: the format
  could not say "these two or that one". It can (`connection.credential.one_of`,
  pack-format.md section 2): gcx takes basic auth or the token, exactly one of the two, and
  the token is no longer under `never`.
- **Where a CLI secret goes.** The secrets are read from the store or the env file for each
  run, after the decision and before anything is counted (a missing or unreadable secret is
  exit 123, naming the variable, and spends no rate limit or scope call), and go only into
  that run's environment (`runEnv`): never into the plan, the cache key, a log, the
  database, an execution row, an audit event, an API answer or an error. The simulator
  reads none. The version probe gets none. `TestCLISecretsAppearNowhere` searches the API
  answers, execution rows, audit events, the core log and the database file. What a CLI
  prints on its standard output or error goes to the caller like any output, as for an MCP
  server's normal output; commands that print a credential are left out of the grammars
  (rd's tokens and keys) or forbidden (gcx's `--insecure-log-http-payload`, `--verbose`,
  and `--jq`, whose jq can read the process environment, `$ENV`).
- **The server comes from the connection**, through `connection.host` with a scheme:
  `GRAFANA_SERVER` and `RD_URL` are `https://<upstream>`, the upstream checked as the
  admin API checks it. Before D53 a CLI pack's host variable got the upstream as
  stored, unchecked (no shipped pack had one); now a CLI pack with a host variable never
  runs for a connection without a valid upstream (exit 123), like an MCP server.
- **m365 keeps the user's own sign-in** (`host`, like glab). `m365 login` is run by the
  person, never by the gateway (login, logout and `connection` commands are out of the
  grammar). m365 finds its sign-in under the user's home folder: on Windows
  `%USERPROFILE%\.cli-m365-connection.json`, the DPAPI-protected MSAL cache beside it and
  `.config\configstore`, with its cache under `%TEMP%`; on Linux under `$HOME` (untested).
  The runner's fixed base list already passes those variables (`USERPROFILE`, `APPDATA`,
  `LOCALAPPDATA`, `TEMP`, `TMP`; `HOME`, the XDG folders and `TMPDIR` on Linux; guide.md "What
  the backend sees"), and nothing else is added: no `PATH` beyond node's folder, no
  `CLIMICROSOFT365_TENANT` or `CLIMICROSOFT365_ENTRAAPPID` (both under `never`; the sign-in
  records its app and tenant, so no read needs them, and no connection setting supplies
  them). On Linux the keytar store needs D-Bus (`DBUS_SESSION_BUS_ADDRESS`), which is not
  passed. Without a reachable keyring m365 falls back to a plaintext MSAL cache file under
  the home (`.cli-m365-msal-cache.json`, mode 0600): found in its code by a review of its
  source, not yet run. With a keyring, the cache is one keyring entry whose name is fixed and
  does not depend on the home, so two identities in redirected homes under one OS user would
  share it.

| CLI | Variable that moves its config and logins | Tested |
|-----|-------------------------------------------|--------|
| `gcx` | `GCX_CONFIG` (a config file; must exist) | Yes, with `{}`. The gateway sets it on every run to a `{}` file in the run's own working folder (`environment.gateway`), so the developer's config is not read |
| `rd` | None: `RD_URL` and `RD_TOKEN` per run; no stored login | Yes (offline) |
| `m365` | `USERPROFILE` on Windows; `HOME` expected on Linux, separating identities only where no keyring is reachable (above) | Yes on Windows; Linux untested |

### Backend credentials by mode (decisions D63 and D66 to D68)

Mode 1 is built (the rest of section 8). Mode 2's core and client are built (section
10.1): the volume store, env files in mounted folders, one config folder per
connection from the pack's isolated route, the host provider and `os_store` refused, m365
refused. The pack changes in the mode 2 table below are built (section 10.1);
the image and its compose file are built (section 10.1). Modes 3 to 5 are planned. This subsection records how authentication is meant to work in each mode
of section 10, and what must be settled first.

**Two hops, in every mode.**

1. **Agent to core: who is asking.** The agent holds only a `tg` token, a person's session
   or a subagent's scope (D58). It never holds a backend credential. In mode 1 the
   client finds the core on loopback with the token file only the user can read. Against a
   container or a remote core the same `tg` CLI and `tg mcp` send that token over HTTPS
   (D42), and the scope narrows every answer as it does locally. People sign in to a hosted
   core (mode 4) with single sign-on, the method still to be chosen (section 15).
2. **Core to backend: which credential runs the command.** The core picks the connection
   (tenant, environment, target), fetches that connection's credential from its provider and
   puts it only into that one backend process's environment or config folder. The caller
   never sees it.

**What changes away from the developer's profile.** Mode 1 leans on the `host` provider:
the CLI uses logins already in the developer's profile. A container or a server has none,
so every connection needs a credential the core can reach. Each connection also runs with
its own empty config folder (`GLAB_CONFIG_DIR`, `TWG_CONFIG_DIR`, `USERPROFILE`/`HOME` for
`sf`, a gateway-written `GCX_CONFIG` for `gcx`), so tenants never share a login and no CLI
picks up someone else's configuration. Who supplies the credential is what separates modes
2, 3 and 4.

**Whose identity the backend sees.** There are three ways to fill those credentials:

| Way | What the backend sees | Cost |
|-----|-----------------------|------|
| Service account per tenant or connection | One technical identity; only `tg`'s audit log names the person and agent | One secret per connection; `tg`'s whitelists carry all the narrowing |
| Per-person token | The real person, under the backend's own permissions as well as `tg`'s | A secret per person per system, with rotation |
| Delegated sign-in (OAuth, Entra on-behalf-of) | The real person, with no hand-made tokens | A sign-in flow and refresh-token storage per backend |

**The choice per mode** (D63, amended by D66 to D68), so that each backend's own
audit trail still names a person and the backend's own permissions still apply where it can:
mode 2 runs on the developer's own credentials, which is the per-person way with one person
and no machinery; modes 3 and 4 require a per-person credential on every connection, by
delegated sign-in where a backend supports it; a service account is the per-connection
option of mode 5, never the default. Teams (`m365`) is left out of modes 2, 3 and 4.

**Mode 2: the developer's own credentials, supplied by them (D67).** The core serves one
person, so each connection has one credential, as in mode 1: no per-person store, no
enrolment and no OAuth client. The container cannot see the host profile, so the developer
supplies each credential explicitly: an env file in a folder mounted into the container and
listed under `credentials.env_file_dirs` (D60), a secret mounted into the container, or
`tg admin credential set` into the volume store. One reference per connection, as today.
Personal tokens are preferred; where a system has only shared logins, the developer uses
what they already have. An `m365` connection is refused. Mode 2
is not a boundary (section 10; threat model section 3).

| Backend | The developer's own credential | Carried by | Pack change |
|---------|--------------------------------|------------|-------------|
| `glab` | A personal access token, scope `read_api` | `GITLAB_TOKEN`, with `GLAB_CONFIG_DIR` (the pack's isolated route); glab's `telemetry: "false"` written into the folder's `config.yml` | None: the route is declared. A token in `GITLAB_TOKEN` is not stored, so glab's keyring (above) is not involved |
| `sf` | Their own org login, exported once on the host as an SFDX auth URL (it holds a refresh token) | An auth-URL import (`sf org login sfdx-url --sfdx-url-stdin -`) that the core runs to seed the connection's home (`HOME`, with `SF_USE_GENERIC_UNIX_KEYCHAIN=true`); the auth URL itself is the secret, written to sf's standard input only | the import (`isolated.import`) replaces `SF_ACCESS_TOKEN` as the isolated secret. That variable only feeds `org login access-token`, and the pack lists it under `never` |
| `twg` | A TWG app token: an API token made from twg's own link (the Atlassian API token page with `appId=twg&selectedScopes=all`), scopes "all", **write included**; one token reads Jira and Confluence. A generic scoped API token is refused by twg (401). **Read-only for twg rests on the gateway's grammar and policy alone**, unlike glab's `read_api` token: a decision recorded as open | `TWG_TOKEN` alone (twg sends it as Bearer when `TWG_USER` is unset), with `TWG_CONFIG_DIR`, and `TWG_SITE` = the connection's host; `TWG_USER` only for an untested classic-token route | Built (section 10.1): `secret_env: TWG_TOKEN`, `optional_env: [TWG_USER]`, `connection.host: {env: TWG_SITE, target: site}`, telemetry switches in `environment.set` |
| `gcx` | The Grafana login they already have (basic auth), or a Viewer service-account token where they have one | `GRAFANA_USER` and `GRAFANA_PASSWORD`, or `GRAFANA_TOKEN` | `one_of` the two sets, in every mode |
| `rd` | A personal API token of a read-only Rundeck user | `RD_TOKEN` | None |
| `m365` | Left out of mode 2 | | |

**Modes 3 and 4: a per-person credential on every connection (D66, D68).** Built first in
mode 3, on one machine for one person, and reused by mode 4 for many.

- **Keyed by connection and person.** A credential belongs to one connection and one person.
  Mode 3 has one person but keys its store the same way, so mode 4 needs no new design.
- **Enrolment.** A person enters a token for a connection on an enrolment page the core
  serves, behind that person's own sign-in. The secret goes into the store and nowhere else.
  No session or scope token an agent holds can enrol, read or replace a credential, and the
  agent's endpoints have no route for it.
- **The OAuth client.** For a backend with a sign-in flow, the core runs the sign-in itself
  (the person's browser is sent back to the core), keeps the refresh token in the store under
  (connection, person), refreshes it and keeps the rotated one, and puts only a short-lived
  access token into each run. A hosted MCP server with its own sign-in needs this.
- **Expiry.** The store records each credential's expiry where the backend gives one; the
  admin UI and `tg` warn the person ahead of it; an expired credential is treated as missing.
- **Refused when missing.** A command on a connection for which its person holds no usable
  credential is refused, naming the connection and how to enrol. It never falls back to
  another person's credential or a shared one.
- **Scopes act as their person.** A subagent's scope runs with the credential of the person
  at the head of its chain, narrowed by `tg`'s policy, profile and scope; the backend's own
  permissions apply on top.
- **Where the store lives.** Mode 3: the container's encrypted store on its volume; the
  agent's shell has no Docker access, so it cannot reach the store or its key. Mode 4: a
  secret manager.

How each backend gets a per-person credential, from a review of each CLI's documentation and
installed source (no real login run; its results are a working note). The way is chosen per
backend; the review's reading
is that per-person fits `glab` and `rd` through the CLI, fits `sf` and `twg` with admin
set-up, and is blocked for `gcx`, which would run as a service account (mode 5) or stay
out.

| Backend | Per-person credential | Admin set-up it needs | Service account instead (mode 5) |
|---------|-----------------------|-----------------------|----------------------------------|
| `glab` | The person's personal access token, `read_api`, by enrolment. OAuth sign-in by device flow only from GitLab 17.9 | Personal tokens allowed; the maximum token life, if one is enforced | A service account per connection, added only to the wanted projects |
| `sf` | A JWT login per person per org (a key each). The core's OAuth sign-in with the refresh token imported as an auth URL was not examined | An OAuth app in each org (new connected apps are restricted by default; external client apps), set so admin-approved users are pre-authorised; a read-only permission set for each person. High-assurance orgs cannot use JWT | One JWT integration user per org with a read-only permission set |
| `twg` | The person's scoped read API token (at most a year), by enrolment. `TWG_OAUTH_ACCESS_TOKEN` takes a delegated token, but nothing documents who may mint one | API tokens not blocked by an authentication policy | An Atlassian service account with scoped tokens (a few are free, more need a paid plan); whether twg accepts its token is unverified |
| `gcx` | None practical: Grafana forwards an OAuth identity only from Grafana to a datasource, and per person would mean one Grafana service account per person | | A service account per instance, Viewer role, token with an expiry (needs the `GRAFANA_TOKEN` pack change) |
| `rd` | The person's own API token with a read-only role subset, by enrolment; the API has no delegated sign-in | A read-only group; token creation allowed for people; renewal within the instance's maximum token life | A service user per environment with a short-lived token |
| `m365` | Left out (Teams). An on-behalf-of exchange would fit, but m365 cannot take a supplied token, so it would need the core to call Graph itself | | |

**Mode 5: service accounts, a per-connection option.** Not a way to run. In modes 3 and 4 a
connection may be marked as using a service account: for a system with no personal identity
the gateway can use, or by choice. The connection then holds one credential, in
the same store, instead of one per person, and every person it serves runs as that account.
The backend's log names the service account; `tg`'s execution log names the person and the
agent. Threat C7 applies: the account may reach more than the person, so `tg`'s whitelists
carry the narrowing. Mode 2 has nothing to mark: its one credential is the developer's own,
or a shared login they already hold.

**First, a full review of every connection.** Before any connection's design for modes 3 and
4 is chosen, each backend gets a review that answers:

- which identities it supports (personal tokens, OAuth or delegated sign-in, service
  accounts) and which a given instance has enabled;
- the narrowest read-only scope or role each identity can be given;
- whether the login can run headless (device code, web login and browser sign-in cannot
  run in a container without a seeded config folder or a delegated flow);
- where the CLI keeps its login and keys, and whether that stays inside a redirected config
  folder: `twg`'s encrypted store keeps a root key in the Windows Credential Manager,
  `m365` uses a keyring entry with a fixed name on Linux when one is reachable, and `sf`
  keeps its key in a file in the home (section 8, above);
- how a token is rotated and revoked, and how the backend logs the identity.

The review covers every pack: `glab`, `sf`, `twg`, `gcx`, `rd` and `m365`, and each pack
added later. Its results decide, per pack, which of the three
ways is used in modes 3 and 4.

The review reads vendor documentation and the installed tools' source,
with no backend run; its per-backend results (summarised in the tables above) are a working
note until a way is chosen for each backend.

**Open before mode 2 is complete.** The open points of modes 3 and 4 are in section 15.

- ~~**The pack changes** in the mode 2 table~~: built (sf's auth-URL import, twg's
  `TWG_TOKEN` and gcx's `GRAFANA_TOKEN` as one of two sets). Not yet run against a real backend or on Linux.
- **Linux key stores.** Known from documentation and source (the review, not run): `twg` has
  no OS vault on Linux, its default store is a plain file in the config folder, and its
  encrypted store takes the root key from `TWG_AUTH_STORAGE_KEY`; `m365` falls back to a
  plaintext cache file under the home without a reachable keyring, and with one shares a
  fixed-name entry across homes (m365 is left out of the container); `sf` uses its key file
  when `SF_USE_GENERIC_UNIX_KEYCHAIN=true`, which the sf pack sets in docker mode. Still open: which store each of them uses in a
  container, how `TWG_AUTH_STORAGE_KEY` (under `never` in the twg pack) would reach twg if
  its encrypted store is used, and a run on Linux to confirm each.
- ~~**Commands that read local files**~~: built. The grammar marks them
  (`needs_local_files`) and a core in a container refuses them with a message; no shipped
  grammar marks one today.
- ~~**glab's telemetry in a fresh config folder**~~: built. `environment.isolated_config`
  (glab's `telemetry: "false"`) is written into `config.yml` in the connection's folder before
  every run. Still to confirm against a real instance: that this setting stops the report.

## 9. Policy

- **Rules are data.** A rule has an effect (allow, deny, require approval), who it applies
  to, an integration and command pattern (`glab mr *`), an environment, resource matchers,
  argument constraints and limits.
- **Evaluation.** Deny beats approval, approval beats allow, and no match means deny.
  Platform rules are evaluated first and act as a ceiling: a tenant cannot allow what the
  platform denies or sends to approval.
- **Explainable.** Every decision records the rule that produced it. The simulator in the
  admin UI calls the same function the executor calls.
- **Versioned.** Each change creates a new version with author, time, reason and the
  previous value. Rollback restores a version.
- **Fast.** Rules are compiled when they change and held in memory, so a decision needs no
  database read.

A small evaluator of our own, behind an interface, was accepted (`decisions.md` row 13) and built (`internal/policy`). The alternative was an
existing policy language (section 14, decision 5).

**As built.** The rules decided while building, which the points above
summarise:

- **Owners and layers.** The platform and each tenant own at most one policy. A request is
  checked against layers in this order: the platform's policy, the tenant's, and the chosen
  profile's when one is chosen. Every layer must allow, so each can only narrow, and a
  tenant can never allow what the platform does not. An owner with no policy, or no current
  version, denies everything.
- **Within a layer.** The rules that match the request are found: pack, command pattern,
  subject, and the optional version range and environment. A matching `deny` wins over any
  `allow`, naming the first deny rule by position; otherwise the first matching `approval`
  (D153, built: a grant on the condition that a person approves each run, matching only a
  write it names exactly) grants with approval; otherwise the first matching `allow` by
  position allows; otherwise the layer denies and names no rule. See "Approvals" under
  "Writes" below.
- **Subjects.** In the platform and tenant layers, rules with subject `tenant` (no subject
  id: every tenant; or the request's tenant) and `person` (the request's person) apply. The
  profile layer uses the rules, in the profile owner's policy, whose subject is that
  profile. A tenant's rule can name only the tenant itself, one of its own profiles, or a
  current member.
- **Command patterns** are command words separated by single spaces (lower-case letters,
  digits and dashes). The last word may be `*`, matching one or more further whole words:
  `mr *` covers `mr list` and `mr note list`, not `mr` or `mrx list`. `*` alone covers every
  command of the pack. `*` anywhere else, or inside a word, is refused. A pattern is not
  checked against the grammar, so a profile can be written for commands a later grammar
  adds; one that matches nothing allows nothing.
- **Optional matchers.** A version range matches only a request whose connection pins a
  backend version inside it. A range is checked comparator by comparator when written, and
  one that cannot be evaluated at decision time (an unknown version, or a range that does
  not parse) fails closed: it matches for a deny rule and not for an allow rule. A rule's
  environments (a list since D143) match only requests in one of them; a rule without a list
  matches any environment or none. A listed rule with no ids (only a hand-made row: the
  API, the bundle and storage refuse one) fails closed the same way: a deny matches every
  request, an allow none. Deny beats allow whatever the lists: a deny for `[uat]` refuses
  in uat over an allow for every environment, and nowhere else.
- **What a decision names.** On an allow: the allow rule of the last layer (the profile's,
  else the tenant's) and its policy version, plus the matching whitelist entry. On a policy
  denial: the version of the first layer that denied and its deny rule (none when no rule
  allowed). On a whitelist denial: the version whose whitelist denied, and no rule. Rules
  have positions and versions never change, so the same request against the same versions
  always gives the same decision and names the same rule.
- **Argument constraints and limits** are columns of `rule`; the core enforces them (below).

**As built: argument constraints and limits.**

- **Whose apply.** On an allow, the constraints and limits of every matching allow rule
  in every layer apply together (not only the rule the decision names): their
  intersection. A deny rule takes neither (refused when written).
- **The constraint vocabulary.** On flags (by long name, with the dashes) and arguments
  (by name) of the matched command: `values` (an allow-list), `min` and `max` (int),
  `max_length` (characters, that is Unicode code points), `forbidden` (`true`: the flag
  or argument may not appear at all, whether typed or filled from a hint) and `fixed`
  (the gateway sets the value and the caller may not give the flag at all, even with the
  same value). `fixed` and `forbidden` stand alone; the others combine. No regular
  expressions. Values compare exactly, byte for byte, after the grammar's canonical form
  (an int `007` is `7`), with no case folding or Unicode normalisation, so look-alikes,
  zero-width and combining characters never match.
- **Checked when written, in full**, against every command the rule's pattern covers in
  every grammar of the pack: the flag or argument must exist in each; it may not carry
  the target (targets are limited by whitelists and scopes) or be one the grammar forbids
  or reserves for the gateway; the type must fit each kind (`values` for string, enum,
  int and date; `min` and `max` for int; `max_length` for string); every value, a fixed
  value and a fill value must be one the parser itself accepts there, and are stored in
  its canonical form: a flag value as that flag's spec allows, an argument value as a
  positional, which never starts with a dash, so a constraint can never turn a value into
  a flag; `forbidden` is refused on a required argument
  or one always filled from a hint. A pattern that covers no command cannot take
  constraints. Unknown keys, strings where numbers belong, empty constraints and empty
  lists are refused. The stored form is the normalised JSON.
- **Absent values** (decision D46(a)). A constraint with `values`, `min` or `max`
  says what happens when the request carries no value for its flag or argument, which
  would otherwise let the backend use its own default: `"absent": "refuse"` (the default
  when left out, and stored explicitly) denies the call, naming the flag and the bound
  (`policy requires --per-page, at most 20`); `"absent": {"fill": <value>}` makes the
  gateway add the value before the backend arguments are rebuilt, so the rebuilt list is
  what was checked. A fill must meet its own constraint and the grammar (as above).
  `absent` is refused alongside `fixed` or `forbidden`, or on `max_length` alone. Across
  rules: if any matching rule refuses absence, the call is refused; otherwise every
  matching rule's fill must agree, and the filled value is then checked against every
  constraint, so the strictest still applies. Two allow rules of one policy whose
  patterns cover a common command may not fill one name differently (the rule write
  fails, `invalid_argument_constraints`); fills that disagree across policies (layers)
  deny the call.
- **Applied before the backend arguments are rebuilt.** After policy, the whitelist and
  the scope: fixed values are set, absent values are refused or filled, every constraint
  is checked against what the request now carries, and the backend argument list is
  rebuilt from the result (`grammar.Rebuild`, which checks every value again exactly as
  the parser does), so what runs is what was checked. A denial is decision `deny`,
  source `policy`, naming the rule whose constraint refused (`argument_constraint:
  ...`); the reason never quotes the caller's value. Two rules fixing one flag to
  different values deny.
- **Fail closed.** A rule whose stored constraints or limits do not decode, or a
  constraint naming a flag or argument the matched command lacks (as a later grammar
  might), denies every request the rule would allow.
- **Limits:** `rate` (`calls` in a sliding window of `window_seconds`), `concurrency`,
  `max_output_bytes`, `timeout_seconds`. With the pack's own limits as defaults, the
  strictest wins: the smallest timeout and output size go to the runner, and every rule's
  rate and concurrency limit applies at once. A rule's rate and concurrency count the
  calls of one person in one tenant that the rule allowed. The counts are in memory, keyed
  by rule id: they start again when the core restarts, and when a new policy version gives
  the rule a new id. `decide` checks the rate without counting (so the simulator sees it);
  the executor then takes the pack's own slot (waiting up to the queue wait) and the
  working folder, then counts every rate and takes every concurrency slot at once, all or
  nothing, without waiting, then counts the scope's budget. Only calls whose backend
  starts stay counted: one the budget stops gives its rate hits back, and one whose
  backend cannot start gives back its rate hits and its budget call. Reaching a limit is decision
  `limited`, source `limit`, exit 122. When a request runs under limits
  tighter than the pack's, the execution row records them (`effective_limits`).
- **Versions.** Every change (a rule or whitelist entry added or removed) writes a new
  version holding the whole rule and whitelist set, copied with new ids and positions 1, 2,
  3, with author, time and a required reason, and an audit event in the same transaction.
  Nothing is edited in place (triggers refuse updates and deletes of versions, rules and
  entries). A rule's id therefore belongs to one version. Rollback moves the policy's
  `current_version_id` to an earlier version, with a `policy.rollback` event; the next
  change is numbered after the highest number so far.
- **Compiled in memory.** Each version is compiled once, the first time it is current for
  a request, and kept by version id. Versions never change, so the cache is never stale;
  each request reads only which version is current (in the read transaction it already
  makes), so a change applies to the next request without a restart and the decision itself
  reads nothing.
- **The platform's first policy**. On the first start with
  policy in the database, including the first start on an older database,
  the core creates the platform policy once, version 1, with one rule per loaded pack allowing every
  command (`*`) for every tenant, and no platform whitelist. The ceiling starts open for the
  packs loaded then; a pack loaded later has no platform rule and nothing of it runs until
  a platform administrator adds one. Tenants still allow nothing until their own policy
  does, and commands are off per tenant until enabled. The platform's policy is never
  widened automatically for a pack loaded later: while the platform's current version has no rule at all for a pack, a
  policy refusal by the platform layer (no rule matched), help's denial of a whole command,
  `GET /me/catalog/{pack}/{path}`'s `command_not_allowed` and the onboarding status's
  `next_step` add `admin.PlatformRuleHint`, which names
  `tg admin policy rule add --platform --effect allow --pack <p> --command "*" --reason ...`
  (`TestPlatformRuleHint`).
- **Command settings and review.** A per-tenant switch per command, off by default.
  Enabling is refused for a command that is not a read, or is `new`, `changed` or `removed`
  in the catalog; review is for platform administrators. The executor refuses a command
  that is not enabled, and one that became `new` or `changed` after it was enabled (it must
  be reviewed again).
- **The simulator** (`tg admin policy test`, `POST /tenants/{id}/policy-test`) runs the
  executor's own `decide` function, as the caller in the tenant, with no backend, no
  concurrency slot and no write. `tg admin policy test` sends the shell's `TG_PROFILE` and
  `TG_ENV` as a real command would, with its `--profile` and `--env` flags in their place.
  It takes `--scope <id>` (`scope` in the body): it then decides as that
  scope's token would, with the scope's session's tenant and profile, the scope and every
  scope above it, its constraints and the rate limits as they stand, and spends neither
  the budget nor a rate limit. The caller must own the scope or administer the tenant.

**As built: free-form input, Salesforce orgs and Atlassian sites.**

- **The gateway wraps the tool layer** (standing principle, decision D50). It checks commands, flags and arguments by type, targets, policy, limits and
  scopes. It does not parse, inspect or restrict the contents of free-form inputs (queries,
  API paths, request bodies, scripts), unless decided otherwise, case by case. A
  pack that seems to need a deeper check does not get one built without that decision.
- **Free-form commands are one whole permission** (decision D49). `sf data query`,
  `twg jira workitem query` (JQL) and `twg confluence search query` (CQL) are marked
  `free_form` in the grammar and the catalog. Enabling one allows any query the backend
  login can run against a whitelisted target; it is still bounded by the target, policy,
  limits, scopes and the login. The query text is an ordinary string to the parser and can
  never become a flag. Checks by Salesforce object, field or row count, and by Jira project
  or Confluence space inside a query, are deferred (pack-format.md section 10).
- **Salesforce orgs** (target kind `org`, with environments). The org is always passed with
  `--target-org`; a command without it is refused (`target_missing`), so sf's configured
  default org, and `SF_TARGET_ORG`, never apply (the runner passes neither). An org is named
  by its **username**, the only name the gateway can check: `--target-org` takes the
  `sf-username` format (email-shaped), and a value not shaped like a username
  (`example-dev-org`) is refused by the grammar (`bad_format`). The grammar cannot tell a
  username from an alias shaped like one (`my-alias@example.test`): such a value passes, is
  passed to sf exactly as given, and is the string the whitelist checks. sf looks a value up
  as an alias before it treats it as a username, so **in local mode** an email-shaped alias
  in the developer's own sf config can point a whitelisted value at another org. That is an
  accepted limit of local mode (D12: a guard-rail; an agent that can edit the alias store
  can run sf directly; threat model A4); the gateway does not read sf's files to find out.
  In Docker and hosted modes each connection has its own config folder, so the gateway
  controls the alias store there. Whitelist matching of an exact entry
  is exact, case included: `Dev.User@example.test` does not match an entry
  `dev.user@example.test` (fail closed; Salesforce usernames themselves are not case
  sensitive, so write entries as the login is written). A suffix entry `*@<domain>` (D150,
  "Pattern rules" below) is the one exception: it compares the domain without regard to
  ASCII case, and it widens the alias limit above. Any email-shaped alias ending in that
  domain passes the whitelist, and in local mode sf resolves it to whatever org the alias
  names, production included; with exact entries only an alias equal to a whitelisted
  username could do that. Same accepted limit (D12, A4). Target segments accept `@` and `+`
  for this. An org belongs to an environment through the connection: `tg --env uat
  sf ...` uses the tenant's uat connection, and only entries for uat (or for no
  environment) let an org through, so a dev org cannot be reached through the prod
  connection or the other way round. `--target-org` given twice is `repeated_flag`, and its
  deprecated aliases (`--targetusername`, `-u`) are unknown flags.
- **Atlassian sites** (target kind `site`, no environments). Every twg command takes the
  site with `--site` (`atlassian-site`: a lower-case host name), required, so `TWG_PROFILE`
  and twg's saved default profile never apply, and the core's own `TWG_SITE` never reaches
  twg. The gateway (section 10.1) sets `TWG_SITE` to the connection's host,
  and a `--site` that is not that host is denied. Values that could name another
  site are refused: `--cloud-id`, inline GraphQL variables and input JSON, access links,
  and URLs or ARIs as issue or content ids. Jira projects and Confluence spaces are
  secondary targets inside the site targets (decision D56; "As built: secondary
  targets" below), so `--space` is limited by whitelists and scopes, no longer by an
  argument constraint.
- **Commands that print a credential stay off** (threat model B5). A grammar entry with
  `exposes_credentials: true` (sf's `org display`, which prints the org's access token)
  cannot be enabled (409 `operation_not_available`), is not enabled by the policy file
  import, is not listed as usable in help, and is refused by the executor even if a setting
  says enabled (decision `deny`, source `command_setting`).

### Targets and whitelists per environment

A **target** is the thing inside a system that a command acts on.

| System | Targets |
|--------|---------|
| Salesforce | Orgs |
| GitLab, GitHub | Repositories and groups or organisations |
| Jira, Confluence | Projects and spaces |
| Grafana, Prometheus, Loki | Datasources, by uid; the Grafana instance is the connection |
| Rundeck | Projects; the server is the connection |
| Microsoft Teams | Teams, with channels inside them; the tenant is the signed-in user's |

- **Packs declare targets.** Each pack names its target kinds and, for every command,
  which argument carries the target. A pack for a system with no such notion says so, and
  whitelists do not apply to it.
- **Targets belong to environments.** A Salesforce org is dev, test, staging or production. A
  deployment tool's environment maps directly. A repository has no environment, so its whitelist is
  a single list.
- **A whitelist** says which targets a tenant, profile or scope may reach in each
  environment. Entries can be exact or a pattern such as `group/*`. An empty whitelist
  means nothing is reachable. The platform can set its own whitelist as a ceiling.
- **The gateway resolves the target of every command before it runs.** If the caller named
  none, the gateway supplies the one selected for the session. It never lets a CLI fall
  back to its own default, such as the default org in `sf`. A command whose target cannot
  be worked out is refused.
- **Free-form routes are covered too.** A free-form command's target is a flag outside the
  query (the org of `sf data query`, the site of a JQL or CQL search) and is checked the
  same way; nothing is read from inside the query (D49). `glab api`, whose target would be
  inside its path, is not in the grammar; D138's templated reads put the whitelisted target
  into a fixed endpoint themselves (section 10.1).
- **In the admin UI** a whitelist is edited by picking from the targets the connection can
  see, not by typing rule syntax.

**As built.**

- **Subjects.** Whitelist entries have subject `tenant` or `profile`, and belong to a policy
  version like rules. The platform's entries with subject `tenant` (every tenant, or one
  tenant) are the ceiling.
- **Three whitelists.** A target must match the platform's whitelist when the platform has
  entries for that pack and target kind (in any environment; otherwise the platform sets no
  ceiling for it), the tenant's, and the chosen profile's. An empty tenant or profile
  whitelist reaches nothing for a pack with targets. A command whose grammar names no
  target source is not checked against whitelists.
- **Pattern rules.** A target, and a pattern, is one or more segments separated by single
  slashes; a segment is letters, digits, `_`, `.` and `-`, is not `.` or `..`, and does not
  start with `-`. A pattern is exact, or whole segments followed by `/*`, which matches any
  target with at least one more segment, at any depth (`group/*` matches `group/a` and
  `group/a/b`, not `group`, `group-evil/x` or `groupx/a`). Matching is exact in case. A
  value that is not a valid target matches nothing, so `group/../other`, `group%2Fa`,
  `group/a/`, a URL or a backslash never match, even under `group/*` (the grammar's own
  formats refuse most of them first).
- **Suffix patterns for sf orgs (D150).** For target kind `org` only (sf's org, named by its
  username), a pattern may also be `*@<domain>`: a leading `*`, an ASCII `@`, then a domain of
  lower-case letters, digits, `.` and `-`, not starting or ending with `.` or `-`, no `..`, at
  most 253 characters. It matches a target that is one segment with something before its last
  `@` when the part after that `@` equals the domain, case aside (ASCII):
  `*@sandbox.example.test` matches `Dev.User@SANDBOX.example.test`, not
  `user@evil.sandbox.example.test`, `user@sandbox.example.test.evil` or
  `user@sandbox.example.test.`. Bare `*`, `*@`, a second `@`, any other `*`, white space,
  controls, bidi and a look-alike `@` are refused when written, and the form is refused for
  every other kind (`invalid_pattern`, "only target kind org"). Coverage (a scope within the
  whitelists, an entry within the platform ceiling): a suffix covers itself and exact
  usernames in its domain; an exact entry or a `/*` prefix never covers a suffix. Every
  pattern check and match takes the entry's kind (`internal/policy/pattern.go`
  `CheckTargetPattern`, `MatchTarget`; `scope.go` `TargetPatternCovers`). With only a suffix
  entry for an environment, `tg connect sf` asks for the person's own username there, refuses
  one outside the domain, and verifies on it: in docker mode through the existing host import
  (`sf org display` on that username), in local mode through the gateway's own verify read
  (`sobject list`), so no new host import exists (C14). The username is not stored: a later
  `tg connect` asks again. The kind is matched by name (`org`); only sf has it today.
- **Environments.** An entry with environments (a list since D143) matches only requests in
  one of them; without a list, any environment or none (glab's repositories have none). A
  listed entry with no ids (hand-made only) matches nothing.
- **No fallback.** A command with target sources whose target was not worked out (no flag,
  argument or hint gave one, as for an optional target) is denied with source `whitelist`:
  the gateway never lets a backend use its own default.
- **`glab api`.** The glab grammar has no `api` command, so every form of it is refused by
  the grammar (pack test cases), and no target can be reached through an API path. Adding it
  would need the target extracted from the path first. D138 went the other way: a backend
  template builds the path from the target, so the target is never read out of a path
  (section 10.1, "Backend templates").

**As built: secondary targets (decision D56).** Whitelists can name
Jira projects and Confluence spaces under an Atlassian site, so a request carries up to two
targets.

- **Two levels, nested, declared by the pack.** A target kind with `parent` (pack-format.md
  section 2) is a secondary kind inside a primary one: twg's `project` and `space` inside
  `site`. Two levels at most; a secondary kind has no environments of its own (it is in its
  parent's). glab and sf declare none and work as before.
- **Every command on a site says which level it acts in** (`target.secondary`), and the
  loader refuses a command whose primary kind has secondary kinds and that does not, so the
  project or space level can never be skipped by leaving it out. A command that can never
  name one (a JQL or CQL query, a text search, content by id) declares the kind with no
  sources.
- **Where a project or space comes from: a typed flag or argument only** (D50): `--space`,
  and the project key inside a Jira issue key argument (`ABC-123` names `ABC`) through the
  `jira-issue` format; a bare issue number names none. Never a hint, never a default, never
  the inside of a query (D49), and the gateway never asks Jira or Confluence. Every source
  that has a value must name the same one: two that disagree are refused
  (`unexpected_argument`), and a value that names none (an issue number beside a project
  flag) leaves the request naming none, because the backend would act on that value too.
  twg 1.4.6 has no `--project` flag on the commands in the grammar, so for twg the project
  comes only from an issue key; the `jira-project` format is there for a pack that has one.
  `confluence content list` must name a space (twg requires `--space`; `target_missing`
  otherwise).
- **The rule at every layer** (platform ceiling, tenant, profile). For the request's site,
  a layer's entries of the command's secondary kind (in any environment) decide: with none,
  the layer does not narrow that level and the site alone decides, as before D56; with any,
  the request passes only an entry in its environment that matches, either `*` (any project
  or space of that site, and a command that names none) or the exact key it names. So under
  a project list without `*`, a query, a text search, an issue number and `confluence content
  get` are refused (decision `deny`, source `whitelist`, naming the version whose whitelist
  refused). The platform's entries are a ceiling like its site entries: a tenant entry for a
  project the platform's list excludes adds nothing, and a platform `*` does not widen a
  tenant's list. The decision names, besides the site's entry, the matching secondary entry
  of the last whitelist that has entries for that kind (profile, else tenant).
- **Entries.** A secondary entry names its parent, one exact site (`parent_target`), which
  must pass the grammar's own format for that kind (`atlassian-site`), since an entry for a
  site no request can name would narrow nothing; its pattern is `*` or one exact key, exact
  in case. An exact key must pass the format of the value the kind's sources name (for twg,
  `jira-project` for a project, since an issue key argument names its project key, and
  `confluence-space` for a space; added after D56), for the same reason:
  `abc` or `A.B` as a project would count as narrowing the site while matching nothing. A
  kind no command names takes only `*`. A personal space key (`~alex`) is refused (personal
  spaces are reachable only through `*`), and so is an all-digit space key: twg's `--space`
  also takes a space id, so an entry `12345` meant as a key could reach the space with that
  id. A request may still give `--space 12345`; only `*` lets it through. A primary entry
  takes no parent. An entry stored at the wrong level (which the admin API never writes)
  counts as an entry and matches nothing. `policy.yaml` cannot express a parent, so a file
  naming a secondary kind does not load.
- **Environments.** Whether a layer has secondary entries of a kind for a site is decided in
  any environment; only an entry in the request's environment, or in none, matches. So an
  entry for prod alone narrows a dev request at that level to nothing
  (`TestSecondaryEnvironmentCounting`). twg's kinds have no environments, so today this is
  reached only by a pack whose primary kind has them.
- **Scopes.** A scope may list secondary patterns with their site; it must list that site
  too. Its patterns are checked as whitelist entries are (above). At request time a scope
  that lists patterns of the command's secondary kind for the site lets through only a
  match (`*` also for none); one that lists none does not narrow that level; a pattern
  stored at the wrong level (no site) narrows and matches nothing, as for whitelists. When
  created, each secondary pattern must be within every whitelist of the session and every
  scope above that lists that kind for the site (only `*` covers `*`), so a child cannot add
  a project its parent lacks.
- **What runs is what was checked.** After the rules' argument constraints have set or
  filled values, the executor works the targets out again from the values the backend
  arguments are rebuilt from; if either differs from what policy, the whitelists and the
  scope checked, the request is denied (source `policy`). Constraints on a value that names
  a target are refused when a rule is written; this catches one stored before D56 made
  `--space` a target.
- **The simulator** returns the secondary kind, target and entry as the execution row holds
  them, and the entry itself. The execution row records both targets (data-model.md
  section 17).
- **Not covered** (threat model A4): which projects a JQL query or which spaces a CQL query
  reach (D49), and how twg resolves a `--space` value that is a key of one space and the name
  of another.

**As built: Grafana datasources, Rundeck projects, Teams teams and
channels** (decision D53). The existing target model: target kinds, environments
and D56's secondary level; no new level, no parallel whitelist.

- **Grafana datasources** (pack `gcx`, kind `datasource`, with environments). The Grafana
  server is the connection (`GRAFANA_SERVER`), never named by the caller: `--context` and
  `--config`, which would pick another server, are forbidden on every command,
  `GCX_CONTEXT` is under `never`, and `GCX_CONFIG` always names an empty config file the
  core writes into the run's own working folder (`environment.gateway`), so
  gcx reads no config of the developer's. The datasource is the **primary** target,
  not a D56 secondary under the server: a secondary kind needs a primary target the request
  names (pack-format.md section 4.1), and the server is never named; it is the connection,
  one per environment (each environment's Grafana may be its own host). So an entry
  (environment, uid) means that datasource on that environment's server, exactly as a
  Salesforce org belongs to its environment's connection, and a uid whitelisted for uat is
  refused through the prod connection. A query command (metrics and logs queries, labels,
  series, metadata, names, patterns) must name its datasource with `-d`
  (`target_missing` otherwise), because gcx would otherwise use the default datasource of a
  config context; `datasources get` and `health` take the uid as their argument (health
  without one, which checks every datasource, is refused). Uids are `grafana-uid`: never a
  name or a URL. `datasources list` takes no target and lists every datasource's name, type
  and uid whatever the whitelist says, so an agent can find the uids it may query. PromQL, LogQL and series selectors are free-form (D49, D50):
  enabling a query command allows any query the login may run on a whitelisted datasource.
  Dashboards, alert rules and resources have no target the whitelist could check and are
  left out.
- **Rundeck projects** (pack `rd`, kind `project`, with environments). `RD_URL` is the
  connection; no flag selects a server, and `--allow-cross-origin-redirect` (which would
  send the token to another host) is forbidden. Every command names its project with `-p`
  (`rundeck-project`; `target_missing` otherwise, so `RD_PROJECT`, also under `never`, never
  applies). Commands addressed only by an execution or job id (`executions info|state|
  follow`, `jobs info|forecast`, `jobs files`) cannot say their project, so they are left
  out. Server-wide reads (system info, metrics,
  scheduler, users, plugins) have no project and are left out; `projects list` takes no
  target and lists names whatever the whitelist says. A node filter is free-form.
  rd 2.2.1 starts through `bin/rd.bat` on Windows and `bin/rd`, a `#!/bin/sh` script, on
  Linux, which the core never runs (D55); it starts through the Java launch form instead
  (decision D61; section 10.1, "Java launch form").
- **Teams and channels** (pack `m365`, kinds `team` and `channel`, the channel a secondary
  kind inside its team, D56; no environments). The tenant is the signed-in user's: the
  connection. The team is named by its id only (`--teamId`, or `--id` on `team get`;
  format `guid`, canonical lower case); `--teamName`, `--channelName` and `--name` are
  forbidden, because display names are not unique and a whitelist entry could not say what
  a name reaches. The channel (`--channelId`, or `--id` on `channel get`;
  `teams-channel-id`) is required where a command acts in one (message, member and tab
  reads); team-level commands (`team get`, `channel list`, `user list`, team apps and
  settings) declare the channel level with no source, so a layer that lists channels for a
  team without `*` refuses them, as D56 refuses a JQL query under a project list.
  `channel get --primary`, which picks the General channel whatever `--id` says, is
  forbidden. Secondary keys may now hold `:` (a channel id is `19:...@thread.tacv2`); a
  secondary key is compared whole and exactly, so this widens no entry, and primary targets
  keep their segment rule. **Chats are left out**: a chat belongs to no team, so no
  whitelist could check it, `chat list` has no bound (it can return thousands of chats and run for minutes) and
  `chat message list` pulls a chat's whole history without a date. Tenant-wide reads (the
  app catalog, call records, usage reports) and the user's own meetings have no team and
  are left out too. `teams team list` takes no target and lists the user's own teams.
- **Forced limits**. `teams team list` only with `--joined` (without it m365 lists
  every team in the tenant) and `teams message list` only with `--since`, both through
  the grammar's `required` (pack-format.md section 3). m365 12 has no row-limit option on
  any teams list command, so the other lists are bounded by their team or channel and
  every run by the pack's limits (60 s, 1 MB, the whole process tree stopped). A gateway
  that sets a limit when the caller gives none needs a limit flag; where one exists (gcx
  `--limit`, rd `--max`) a tenant can write an argument constraint with
  `"absent": {"fill": N}`, and the grammars refuse the unbounded values
  (`--limit 0`, `--autopage`).
- **Values the backend would read as a file.** rd's picocli reads an argument that starts
  with `@` as a file of more arguments, and m365 reads an option value that starts with `@`
  from a file. Their grammars say `at_files: true`, and the parser refuses every such value,
  free-form ones included (pack-format.md section 4.1).

**As built for the SQL packs: database servers and databases** (decisions D97 to
D101). Packs `sqlcmd` (SQL Server, go-sqlcmd) and `psql` (PostgreSQL), kinds `server` (with
environments) and `database` (a D56 secondary kind inside it). Unlike Grafana, the server
here is named by the caller (`-S`, `-h`, format `hostname`) as the primary target and is
also the connection's host (`connection.host.target`, as twg's site): `SQLCMDSERVER` and
`PGHOST` are set from the connection, and a server that is not that host is denied after
the whitelist allowed it, so the request names the server and the whitelist and the client
see the same one. The database is required (`-d`, `mssql-database` or `pg-database`, never a
connection string), so the client's or login's default database never applies; a database
whitelist under a server narrows what `-d` names, but SQL inside the query can name another
database of the server (`USE`, three-part names), which tg does not read (D98). The one
command, `query`, is typed with no command word (`flags_only`), the gateway adds the client
switches that keep a run non-interactive and free of startup files and variable
substitution (`added_flags`, D101), and the client's own commands are refused at the start
of the query (`refused_start`); pack-format.md section 13. Logins are SQL logins from the
connection's credential reference (D99). Local mode on Windows only (D100); both packs
carry `container.refused`. psql runs at most two at a time (`limits.concurrency`), so a shared server's
connection limit is respected.

**Writes (decisions D146 to D149; built; the first is glab's
`mr create`).** Writes arrive as
a class that denies by default (`decisions.md` row 7). Where it differs
from the points above:

- **The write-class check replaced the read-only rule** at the same place in `decide`
  (`writeClass`, `internal/core/writes.go`). A read is unchanged. A write is denied (121,
  decision source `write_class`) unless its pack is in the config's `writes.enabled`; a
  write under a scope token is denied (source `scope`); in docker mode it is refused (123,
  source `gateway`), writes being mode 1 only for now (D149); `execute` and `deploy`
  keep the read-only refusal (source `read_only`). The tenant's command setting and review
  then apply, and `commandUsable` also refuses (source `command_setting`, "review it again")
  a request whose parsed operation differs from the catalog row's, the operation review and
  the enable rules saw (the loader refuses a pack whose grammars disagree on a path's
  operation, so this only catches a row from before). Help and the catalog
  (`allowedCommand`) list a write only when the same checks pass (D58).
- **An exact allow at every layer.** An allow rule matches a write only when its pattern is
  the command exactly: `*` and `mr *` never match one (`policy.MatchRule`). A deny rule still
  matches by pattern (`deny glab *` blocks writes). Every layer (platform, tenant, profile
  when chosen) must allow, as always; the platform's first policy (`allow <pack> *`) does not
  allow a write, so a platform administrator adds the exact rule. The simulator, help and the
  catalog use the same matcher as exec (D58), and the platform-ceiling warning
  (`CeilingAllows`) knows each command's operation, so a `*` allow does not count as covering
  a write (a tenant rule that covers a write only by a wildcard is not counted either; the
  production rule below is not applied there, which leans towards "allows"). A rule's
  argument constraints are checked when written against the commands the allow rule can
  match, so a wildcard's constraints skip the writes it never matches, and two rules' fills
  conflict on a write only when both name it (`policy.ValidateConstraints`,
  `ConflictingFills`; `allow glab mr *` constraining `--output` stays valid
  beside `mr create`, which has no `--output`; `TestWildcardConstraintsSkipWrites`).
- **D144, production.** An allow rule with no environment list does not match a write whose
  environment is marked production (`is_production`), so a write in a production
  environment needs a rule that names the environment, at every layer. The request carries
  the operation and the environment's production flag (`policy.Request.EnvironmentProduction`)
  for this, looked up by the request's own environment id; an id whose flag cannot be found
  counts as production (fail closed). Reads are unchanged.
- **The write whitelist (built).** A whitelist entry has an `access`, `read`
  (the default) or `write` (data-model.md section 28). A write counts only `write` entries
  and a read only `read` entries (`policy.Entry.Grants`; an operation that is neither
  counts none), so a write entry never changes a read decision. A layer with no write entry
  denies a write, the platform layer included (where an empty read whitelist sets no
  ceiling), and so does the secondary level (D56) for a write. A tenant's and a profile's
  write entries are exact project paths; `group/*` only in the platform's entries for
  tenants; never a suffix pattern (D149, `policy.CheckWriteEntry`). An entry inside a
  parent target is a secondary write entry (D153, below). The CLI is `tg admin whitelist add|remove ... --access write`. A bundle
  never carries a write entry: a parse refuses one, an export leaves them out and counts
  them, and an import, which does not manage them, carries every write entry of the current
  version into the new one unchanged (`write_kept` in the plan). The evaluator itself fails
  closed on a write entry D149 does not allow there (one that reached the database some
  other way): it counts as an entry of its layer and lets nothing through.
- **Secondary write entries (D153, built).** Secondary write entries
  (any secondary kind, for example a Jira project key or a Confluence page id, with
  `--parent <site>`; they take effect only when a write names that kind) are exact at tenant, tenant
  profile and platform profile; `*` only in the platform's whitelist for tenants. A write in
  a site needs a site write entry and a project or page write entry at every layer. A stored
  entry that breaks the rule counts as an entry and matches nothing. A write naming no
  project or page is refused (`missing_secondary`) and is also denied by the evaluator. A
  refused secondary write pattern is `422 invalid_pattern` (`TestSecondaryWriteEntries`,
  `TestSecondaryWriteRuns`).
- **Approvals (decisions D147 and D153; built: `internal/core/approvals.go`,
  `internal/admin/approvals.go`, `cmd/tg/approve.go`, migration 0012; the decisions made
  while building are under "As built" at the end of this block).**
  - **The effect.** A rule's `approval` effect is a grant with a condition. It matches like
    an allow: exactly, for a write (`policy.MatchRule`, D144's production rule included for
    what it grants), and it never matches a read; a rule written with a pattern that covers
    no write warns `inert`. D144 limits what an approval rule with no environment list
    grants in production, never what it demands: in production it still makes the write
    need approval whenever another rule of its layer grants it (decided while building,
    `TestApprovalNeverDropsInProduction`). Within a layer deny beats approval and approval beats allow. Across layers
    every layer must grant, and if the deciding rule of any layer is an approval the result
    is approval, so a tenant can never remove a platform approval. An approval rule's
    constraints and limits apply as an allow's. `Decision` gains an approval flag and the
    rule's id; `AllowsCommand`, `CeilingAllows` and the simulator count an approval as a
    grant, and help and the catalog show "needs approval". A team bundle keeps refusing the
    effect. A deployment may give every twg write an approval rule; a plain allow rule for one
    command is also possible. There is no per-target exemption (rules have no target matcher).
  - **Where.** In `decide`, after the rate-limit check and before the gateway
    preconditions (step 7 above). `decide` writes nothing (the simulator and onboarding
    call it): it returns the plan, or the outcome `approval`; `execute` makes the record. An
    approved, unexpired, unused record with the same binding lets the plan run; otherwise
    `execute` makes (or reuses, with the same binding) a pending record, answers decision
    `approval`, source `approval`, exit **125** (`ExitApprovalPending`, beside 120 to 124;
    a backend's own 125 still passes through). At most 20 pending per person, else 122.
  - **Binding.** `request_hash` (the rebuilt arguments) extended, only when files are
    attached, with `files: [{index, flag, sha256, bytes, name}]` (a file's path is a random
    run folder and is never hashed; existing hashes are unchanged), plus the tenant, person,
    profile, environment, connection and backend version ids, so a moved pin or another
    connection fails closed. Policy is not bound: `decide` runs again on the rerun.
  - **Time and use.** A pending request expires after 60 minutes; an approved one must be rerun
    within 15 minutes; one approval allows one run: in `run`, after the limits, one atomic
    `UPDATE ... SET state='used' WHERE id=? AND state='approved' AND expires_at>now`, put
    back to approved if the backend never started.
  - **`tg approve <id>`** refuses unless standard input and standard error are terminals and
    with `TG_SCOPE` set; the API (`/me/approvals/{id}`, approve and reject) refuses a scope
    token. The approver is the requesting person or a tenant administrator (mode 1: the same
    person). It shows tenant, environment, connection and site, command, target and
    secondary, each content value and file (flag, name, bytes, hash), risk, rule, client and
    times, with control and bidirectional characters escaped, then pages through the clear
    arguments (one per line, quoted) and every kept text before it asks. Approve by typing
    the last four characters of the id; `--reject --reason` rejects. `tg approvals` lists pending. Pending content
    (inline values and file bytes) is kept under `TG_HOME/approvals/<id>/` through the
    guarded helpers and removed when decided or expired; the database row keeps only hashes
    (data-model.md section 29). Audit: `approval.request|approve|reject|cancel` in the
    tenant's chain; the run is the execution row with `approval_id`.
  - **What the agent sees.** Exit 125, empty standard output, and on standard error `tg:
    approval pending ap_...: twg confluence content update on page 123 needs a person's
    approval; ask them to run tg approve ap_... in their own terminal, then run exactly the
    same command again (same files, same contents) within 15 minutes`.
  - **Dry run.** A flag marked `side_effect_free: true` (pack-format.md section 16) is exempt
    from approval, but only once a person has confirmed against a sandbox that it creates no
    version (twg `confluence content update --dry-run`); it still needs the write class, the
    enable, a rule and the whitelist, and the execution row says `dry_run`.
  - `glab mr create` is unaffected: its plain allow rules never make an approval row (a test
    asserts it, `TestPlainAllowMakesNoApproval`). A person approving in mode 1 is the same
    person as the agent's user, so modes 1 and 2 are a guard-rail here too (threat model A8,
    C30), and the harness's deny rule for `tg approve` (`examples/claude-code-settings.json`,
    `Bash(tg approve*)`, `Bash(tg.exe approve*)`, `PowerShell(tg approve*)` and
    `PowerShell(tg.exe approve*)`, which also cover `tg approvals`) is part of it.
  - **As built.**
    - *Storage of the effect.* `rule.effect`'s CHECK (migration 0002) takes allow and deny
      only, and SQLite cannot widen a CHECK without rebuilding a table that `rule_environment`
      references and the guard triggers cover, so migration 0012 adds `rule.approval` (0 or
      1, only on effect allow): an approval rule is stored as allow with approval 1 and read
      back as `approval` (`TestApprovalRuleStored`). A core older than 0012 refuses the
      database, so none reads one as a plain allow.
    - *Writing a rule.* `checkRule` takes allow, deny and approval; an approval rule whose
      pattern names no write of any of the pack's grammars (a read, `*`, `mr *`) is written,
      and the answer carries `warnings: [{code: inert}]`, which `tg admin policy rule add`
      prints on standard error. A team bundle never carries the effect (its parse refuses it).
      As write entries are (D146), approval rules are not managed by bundles: an export
      leaves the tenant's approval rules out and counts them (`approval_rules_skipped`), and
      an import (team file or `--local`) carries every approval rule of the current version
      into the new version unchanged, after the files' rules, listing them in the plan's
      `rules.approval_kept` and counting them in the audit summary
      (`approval_rules_kept`). A kept rule must still fit beside the files' rules (`fits`:
      no two rules fill one name differently for a command both cover), or the import is
      refused, naming it (`TestApprovalRulesBundle`). The platform's policy is never touched
      by an import.
    - *Within a layer and across.* `layerDecision` names the first approval rule when one
      matches, else the first allow; every matching allow and approval rule's constraints
      and limits apply. An approval rule that D144 holds back from granting (no environment
      list, a write in production) still demands approval (`Rule.demandsApproval`): when
      another rule of the layer grants, the layer grants with approval, names that rule, and
      its constraints and limits apply too; alone, it grants nothing. `Decision.Approval` names the first approval rule (platform first),
      with its version and layer; a later layer's denial clears it. `AllowsCommand` counts an
      approval as a grant and `NeedsApproval` says it is one; `CeilingAllows` counts a
      platform approval rule that names the write.
    - *Where in the pipeline.* `decide` sets the plan's need after the rate-limit check
      (unless the request is a dry run) and still runs the gateway's preconditions, so a
      pending request is made only for a command that could run. `execute` runs the approval
      step: an approved request with the binding lets the plan run; otherwise a pending one
      with the binding is reused or a new one made (`ap_` and an `ids.New` id), and the
      execution row says decision `approval`, source `approval`, exit 125, with the pending
      id in `decision_reason`. Its `approval_id` stays null: the column names only the
      approval a run used. A person with 20 requests pending in the tenant gets decision
      `limited`, source `approval`, exit 122, and nothing is made. `run` refuses a plan that
      needs approval and has none to use (onboarding and any other caller), and one for an
      MCP pack or a shared run.
    - *Use.* In `run`, after the limits and the scope's budget, one `UPDATE ... SET
      state='used', used_at, execution_id WHERE state='approved' AND expires_at>now`; when it
      moves nothing (used or expired meanwhile) the limits are given back and the request
      becomes a new pending one (125). A backend that never starts gives the approval back
      (`used` to `approved`, `used_at` and `execution_id` cleared, only by the execution that
      used it), and the row names no approval (`TestApprovalGivenBack`).
    - *Kept content.* Before the request is stored, `TG_HOME/approvals/<id>/` (folder 0700,
      `state.WriteFileAtomic`) gets `request.json`, the very document `request_hash` hashes
      (pack, command, target and the clear rebuilt arguments, content values in full; the
      execution log keeps the arguments redacted), and the text of each content value as
      `content-<n>.txt`, in the order of the row's `content`; a reused or refused request's
      copy is removed at once. `GET /me/approvals/{id}` returns, for a pending request, the
      arguments (`request_arguments`) and each text only after checking them: the
      document's SHA-256 must be `request_hash` and each text's length and SHA-256 the
      row's; a mismatch or a missing file answers `409 approval_content_changed`, and approve
      checks the same and refuses alike, marking nothing (reject still works;
      `TestApprovalKeptChecked`). The folder is removed (`state.RemoveTree`, only a folder
      named by an approval id inside `approvals/`) when the request is decided or found
      expired.
    - *Expiry.* Requests past their deadline are marked `expired` when the approval step
      runs, when a person lists, reads or decides, at core start, and by the serve loop's
      tick at most once a minute (`sweepApprovalsEvery`, `TestApprovalSweptOnTimer`), which
      also removes every kept folder that is not a pending request's; a folder made in the
      last minute is left for the next sweep, as it may belong to a request the approval
      step has not stored yet. With nothing kept, the sweep reads the folder and writes
      nothing.
    - *Deciders.* The routes resolve the caller in the tenant of the session (as the
      caller's reads do) and refuse a scope token (`403 scope_forbidden`). The requester and
      an administrator of the tenant may list, read and decide; anyone else gets
      `404 approval_not_found`. Approve takes an optional reason, reject one of at least 8
      characters. No route cancels a request: the `cancelled` state and `approval.cancel`
      exist for when one does.
    - *`tg approve`* shows the request on standard error with every value escaped
      (control characters, C1, the line separators, bidirectional and other Cf characters,
      the backslash and bytes that are not UTF-8, as `\x..` or `\u....`), then always pages
      through what goes out, 40 lines at a time: the clear arguments, one per line and
      Go-quoted (`strconv.Quote`, so `"x --site other"` reads as one argument; a content
      value is named and shown in full below), then each content text, numbered. `q` or the
      end of input stops and approves nothing; the question comes only after the last page,
      and a wrong answer leaves the request pending (exit 1). `--reject --reason` skips the
      paging. There is no `--show-content` flag (the paging is not optional). Without a
      terminal it exits 2; with `TG_SCOPE` set, 121 (`TestApproveReview`, `TestE2EApprove`).
    - *Dry run.* `side_effect_free` is allowed only on a bool flag of a CLI pack's write
      that is not repeatable, forbidden, gateway-only or required. The execution's `dry_run`
      is set whenever a write gives such a flag set true, whether or not an approval rule
      applied; `--dry-run=false` is no dry run.
    - *The simulator* answers decision `approval`, source `approval`, exit 125 and
      `would_run: false` for a plan that needs approval, with a message, and writes nothing.
      Help lists such a command with "(needs approval)", describes it with a "Needs
      approval" line, and the caller's catalog sets `needs_approval`.
    - *Not built here:* the UI's approvals list and the dashboard's count of `approval`
      decisions (a later UI step; the dashboard's volume leaves them out for now). The files
      element of the binding is built with file transfer (section 10.1,
      "Twg writes"): `request_hash` covers each attached file's index, flag, SHA-256, size and
      name only when there are files.

## 10. Ways to run

There are four ways to run the core and one per-connection option (D68). The MVP
builds modes 1 and 2; modes 3, 4 and 5 follow it.

| Mode | Who the core serves | Where it runs | Where backend credentials come from | Boundary | When |
|------|---------------------|---------------|-------------------------------------|----------|------|
| 1. Local native | One person | On the developer's machine, as their OS user | Their own logins in their profile (`host`), or the Windows Credential Manager and env files (D52, D60) | Guard-rail only | Built |
| 2. Local Docker | One person | In a container on the developer's own machine | Their own credentials, supplied by them: env files or mounted secrets they manage, or set through the core's API into its store on a Docker volume. One credential per connection | Guard-rail only: an agent that can run `docker` can reach into the container | MVP; the core and client built |
| 3. Local Docker with isolated auth | One person | In a container on the developer's own machine; the agent's shell has no Docker access | Only through the gateway: an enrolment page or an OAuth sign-in the core runs; kept only in the container's encrypted store, keyed by connection and person | A boundary on that one machine, while the agent has no Docker access | After the MVP |
| 4. Remote hosted with isolated auth | Many people, by single sign-on | A shared service behind TLS | A per-person credential on every connection (D66), enrolled or by OAuth sign-in, in a secret manager; refused when missing | A boundary | After the MVP |
| 5. Service accounts | Not a way to run: an option per connection in modes 3 and 4 | | One technical identity for the connection, held as its mode holds credentials | As its mode | With modes 3 and 4 |

| | 1. Local native | 2. Local Docker | 3. Local Docker, isolated auth | 4. Remote hosted |
|---|-------|--------|--------|--------|
| Processes | Client starts the core on first use; the core stops when idle | Core in a container; client on the host | As mode 2 | Core as a shared service behind TLS |
| Storage | SQLite file in the user's profile | SQLite on a volume | SQLite and the encrypted store on a volume | PostgreSQL and a secret manager |
| Backends | Host CLIs, plus the tool store | Tool store inside the image or a volume | As mode 2 | Tool store on the server |
| Identity | The signed-in OS user; their individual tenant by default | The one developer the core is set up for | As mode 2 | Single sign-on, method deferred |
| Admin UI | On localhost | On the container's port | On the container's port, with the enrolment page | Behind sign-in, with the enrolment page |
| Agent interface | `tg` CLI to the local core | `tg` CLI to the container over HTTPS | As mode 2 | `tg` CLI to the service over HTTPS |
| | MCP front end, after the MVP | MCP front end, after the MVP | MCP front end, after the MVP | MCP front end, after the MVP |

- **Mode 1, local native.** The core runs on the developer's machine as their OS user and
  the backends use the developer's own logins, or secrets from the Credential Manager or an
  env file (section 8). One person per core. It is a guard-rail, not a boundary: the agent
  runs as the same user and could go around the gateway. Section 10.1 records it as built.
- **Mode 2, local Docker.** The same single person, with the core in a container on
  their own machine. The container cannot see the host profile, so the developer supplies
  each credential explicitly, preferably a personal token, and uses the shared login they
  already have where a system has no other. One credential per
  connection, as in mode 1; each connection runs with its own config folder. No per-person
  store, enrolment or OAuth. Teams (`m365`) is left out. Not a hard boundary: an agent that
  can run `docker` can reach into the container (section 8, "Backend credentials by mode").
- **Mode 3, local Docker with isolated auth (after the MVP).** The same single-machine
  container, but credentials enter only through the gateway (an enrolment page or an OAuth
  sign-in the core runs) and live only in the container's encrypted store, and the agent's
  shell has no Docker access, so it cannot reach them. Per-person credential handling,
  enrolment and the OAuth client are first built here.
- **Mode 4, remote hosted with isolated auth (after the MVP).** A shared core for many
  people, with single sign-on and a secret manager. Every connection uses a per-person
  credential (D66): keyed by connection and person, enrolled by the person or obtained by
  OAuth sign-in, refused (never shared) when missing, its expiry tracked and warned. Agents
  and subagent scopes act as their person, narrowed by `tg`'s policy.
- **Mode 5, service accounts (with modes 3 and 4).** A per-connection option for a system
  with no personal identity, or by choice. The backend's log names the service
  account; `tg`'s own record names the person and the agent.
- **One codebase.** The modes differ only in which storage, credential and identity
  providers are switched on.
- **The CLI in every mode**. With a container or hosted core running, an
  agent on a developer machine keeps using the thin `tg` CLI with the same commands,
  pointed at the remote core by configuration. It is the alternative to the MCP front end
  for agents that have a shell. The client still holds no integration credentials; the
  core does.
- **Local mode stays**. The other modes do not replace mode 1: a
  developer can still run the core on their own machine with their own logins. Which core
  a client uses is configuration, not a different build.
- **Local core.** It listens on the loopback address only and requires a random token kept
  in a file that only the user can read. This is a common pattern for local helper processes.
- **Commands that need local files.** When the core runs in a container or away from the
  agent's machine, a command that reads the working folder cannot work as it stands. The
  grammar marks these commands. Read-only MVP commands rarely need local files; where they
  do, the context hints in section 3 cover the common case.

### 10.1 Local mode as built (D58), and local Docker mode

Rules decided while building the first working core, the database, tenants and
admin API, policy in the database (the policy rules themselves are
in section 9), tokens, scopes, limits and constraints (the rules themselves are
in sections 7 and 9), and the admin UI's serving and sign-in (at the end). `guide.md`
has the user's view; `data-model.md` section 12 has the storage rules.

- **Transport.** Loopback HTTP on a port the OS picks. The state file `core.json` holds
  pid, port, a 32-byte random token (hex), start time, the executable and the process's
  creation time. Every request, `/health` included, needs `Authorization: Bearer`, compared
  in constant time over SHA-256 digests. That token only obtains a session
  token and acts on the core itself; the other endpoints take session or scope tokens
  (section 7). A request is refused when its `Host` is not
  `127.0.0.1:<port>` or `localhost:<port>`, when it carries an `Origin` header (even an
  empty one), or when its peer is not a loopback address. The exec, help and stop
  endpoints, and the session endpoint, take only `POST` with `application/json`, decoded strictly (unknown fields are
  refused, 1 MiB at most). No CORS headers are ever sent.
- **Stop endpoint.** `POST /agent/v1/stop` asks the core to stop; requests in flight
  finish first. `tg core stop` uses it. Any holder of the token can call it, which is
  within threat A10.
- **Help routing.** The client sends a request to the help endpoint when its last
  argument is `--help` or `-h`, or when it has only the command word. Apart from the
  gateway option `--env` before the command word, this is the only thing the
  client looks at in the arguments. Help requests are not written to the execution log.
- **Starting and stale state.** A client that cannot reach the core takes an OS-level
  exclusive lock on `core.lock` (a no-share open on Windows, `flock` on Unix; released if
  the process dies; the file is never removed), re-reads the state file, and starts
  `tg serve` detached only if no core answers. A state file whose core does not answer
  (three health checks, one second each) is replaced when its pid is gone, belongs to
  another program, or cannot be inspected by this user. If the pid is confirmed to be the
  recorded core (same executable and same creation time on Windows; same executable,
  start time and `serve` argument from `/proc` on Linux), it is killed first. If the pid
  exists but cannot be checked, the client refuses with exit 124 and leaves it alone. The
  core writes the state file only after it is listening, and removes it on a clean stop
  only if it still records its own pid and token.
- **Order in the pipeline**. The caller, tenant and profile (not a member, or a
  profile that is unknown, another tenant's or disabled: 121, source `gateway`), then the
  pack by command word (120), then the tenant's connection for the pack and environment
  (none or more than one: 123, source `gateway`; for a pack whose connection host is a target,
  several are the candidates, and the parse picks one: "Host-target routing" at the end of
  this section), then the grammar for the backend version
  that connection pins, then the parse (120), then the write-class check (D146, built; it
  replaced the read-only rule: 121 with source `write_class`, `scope` or, for `execute` and
  `deploy`, `read_only`; 123 for a write in docker mode; "Writes (D146 to D149)" at the end of
  this section), then the
  tenant's command setting (121, source `command_setting`), then policy (121, `policy`),
  then the whitelist (121, `whitelist`), then the gateway's own preconditions on the pin
  (123), then the concurrency slot (122), then the run. Everything up to the pin checks is
  one function, `decide`, which the simulator also calls. A refusal lists what the command
  accepts only when the caller may use that command (enabled, reviewed, and allowed by
  every policy layer); an unknown command lists only the commands the caller may use. A
  denial says what was denied and never what would be allowed. Each record names the step
  that decided in `decision_source`. Scopes and limits insert, after the whitelist: the scope of a
  scope token (121, source `scope`; a spent budget 122), the argument constraints of the
  matching rules (121, source `policy`), applied to the parsed command before the backend
  arguments are rebuilt, and rate limits (122, source `limit`); a revoked or expired scope
  is refused right after the caller (121, `scope`). In the executor, after the pack's
  concurrency slot and the working folder: every rule rate and concurrency limit at once
  (122, `limit`), then the scope's budget (122, `scope`); a backend that does not start
  gives both back. A session token whose selection resolves elsewhere is
  answered 409 before any of this, with nothing logged.
- **The connection before the parse.** The connection is chosen first, then
  the grammar for its pinned version, then the command is parsed. A pack has exactly one
  grammar today, so the choice returns it. The run path already picks the grammar by the
  pinned version (tool store versions included); allowing more than one grammar per pack is
  still to be built, and will not change the order. With several connections of a pack whose
  connection host is a target, the connection is known only once the command names its host:
  the command is routed by a parse with the candidates' grammars, then parsed again with the
  chosen connection's own ("Host-target routing" below).
- **Environment per command**. The gateway option `tg --env <name> <pack> ...`,
  else `TG_ENV`, else no environment. With an environment, the tenant's active connection
  for the pack in it; with none, its active connection with no environment. No connection,
  or more than one, is refused (123) with a message naming the environments that exist or
  that have a connection; the gateway never guesses. (For a pack whose connection host is a
  target, several are allowed, one per host, and the command's host chooses: "Host-target
  routing" below.) A pack whose target kinds have no
  environments (glab) refuses `--env` and ignores `TG_ENV`, so a shell-wide `TG_ENV` for
  another system does not break it. `--env` takes a name or id, once, before the command
  word.
- **Profiles**. `TG_PROFILE` (id or name), else the profile stored on the person
  by `tg use --profile` (`person.default_profile_id`), which applies only when the request
  is in the person's default tenant. Changing the default tenant clears it, with its own
  audit event; `tg use --no-profile` clears it too. A profile is looked up by id (the
  tenant's own or a platform profile), then by name among the tenant's own, then among the
  platform's; another tenant's is never found. Because of that order, a tenant profile may
  not take a platform profile's name and a platform profile may not take a name any tenant
  uses (409 `name_taken`), so a tenant cannot silently replace a platform profile for its
  members. A stored profile that is no longer available
  is refused with a message saying so, not dropped silently. The session row records the
  profile, and the session key includes it.
- **Policy in the database**. `policy.yaml` is no longer read while the core
  runs. The first start that finds it, with no `policy.import` audit event anywhere,
  imports it into the local person's individual tenant as that tenant's policy version 1,
  in one write transaction with its events (`policy.create`, `policy.import`, and
  `command.review` and `command.enable` for the read commands its patterns cover, whose
  reasons say they came from the import), and queues one `tg:` notice. The import never
  widens what the file allowed: the file tied targets to
  entries and the database keeps one whitelist per tenant and pack, so a pack is imported
  only when every entry of it lists the same target patterns per kind (an entry with no
  targets differs from one with targets). Any other pack gets nothing: no rules, no
  whitelist entries and no commands enabled; the notice and the core log name it and say
  to write its rules with `tg admin policy`. If no pack passes, no policy is created and
  the `policy.import` event records that nothing was imported. Later starts log one line
  saying the file is ignored. A file that does not load (strict, packs and target
  kinds checked) stops that first start. A tenant that already has a policy is not
  overwritten: the import is recorded as skipped. Before the import, the first start with
  policy in the database creates the platform policy (section 9).
- **Output.** Standard output and error are buffered in the core up to the pack's
  `max_output_bytes` combined, not streamed. Streaming is left for later.
- **Process tree.** On Windows the backend is created suspended, assigned to a job object
  that kills its processes when closed, then resumed, so nothing it starts can be outside
  the job. On Unix it gets its own process group. The tree is stopped on timeout, on
  overflow, when the client goes away, and after the backend exits. A descendant that
  starts its own session escapes on Unix; that is accepted for local mode.
- **Hints.** The client reads `git remote get-url origin` and
  `git rev-parse --abbrev-ref HEAD`, each with a two-second timeout and no shell, and only
  when a `.git` entry exists in the folder or a parent (or `GIT_DIR` is set), because each
  git call costs a process start. Remotes other than `origin` are not read.
- **Reserved command words.** `core` and `log` join the words a pack may not take;
  the admin API adds `admin` and `use`; D58 adds `scope` and `ui` (already used but missing
  from the list) and its own `whoami`, `catalog`, `simulate`, `history`, `policy`,
  `whitelist` and `mcp`. `TestTopLevelWordsAreReserved` (cmd/tg) reads `main.go` and fails
  when a top-level word is not in `pack.Reserved`.

Storage, tenants and the admin API:

- **Storage.** A SQLite file, `tg.db`, behind the interfaces in `internal/storage`. Every
  query runs in a transaction that hands out tenant-bound handles and an explicitly named
  platform handle, so a tenant filter cannot be forgotten (threat C1). The SQL lives only
  in `internal/storage/sqlite` and is plain, with `?` parameters. Writes are serialised.
  Details in `data-model.md` section 12.
- **Identity in local mode.** The person is the operating-system user the core runs as
  (SID on Windows, uid on Linux, from the standard library). Every request on the agent
  and admin endpoints is that person; the core has an `Identify` hook so tests can act as
  other people, and Docker and hosted modes will replace it. The external id and account
  name are kept only in the database: logs and messages name the person by row id. The hook is consulted only when a session is issued; later requests are the
  session's person.
- **Tenant per request.** The client sends `TG_TENANT` (in the exec body, and as
  `X-TG-Tenant` on admin calls) and `TG_CLIENT`. The core uses `TG_TENANT`, else the
  person's default tenant (`tg use`), and checks a current membership on every request;
  help is refused the same way. A refusal is logged as described in `data-model.md`
  section 12.
- **Sessions.** One `session` row per person, tenant, profile and client kind per
  core run, kept in memory after the first insert. No token yet. (Later replaced
  by session tokens kept by the client: section 7.)
- **Connections.** Read from the database on every request (one read transaction with the
  caller checks), so an admin change applies to the next command without a restart.
  `config.yaml` no longer holds connections; an older file's are imported once.
- **Execution log.** Rows of `execution`, written synchronously before the response. The
  measured cost is a few milliseconds (measured in guide.md); a queue
  off the critical path is left until it is needed and can be made crash-safe.
- **Admin API.** Under `/api/v1` on the same listener, behind the same guard (token, Host,
  no Origin, loopback). `api/openapi.yaml` is its contract and was reconciled with the code;
  later work added its endpoints to it, and the dashboard, the last one marked
  `x-tg-implemented: false`, was built. A test (`internal/admin/contract_test.go`)
  checks that the contract and the route table list the same routes with the same rules.
  Conventions:
  tenant in the path, cursor paging (`cursor`, `limit` up to 200, `{items, next_cursor}`),
  one error shape `{"error":{"code","message","trace_id"}}`. Request bodies are strict JSON
  (unknown fields refused, 1 MiB). Authorisation is decided from the route table before the
  handler runs: platform administrator, tenant administrator, tenant member, or any
  authenticated person; a route without a rule is refused to everyone (threat C2). A caller
  outside the tenant in the path gets 404 `tenant_not_found`, as for a missing tenant; a
  member without the role gets 403. Every change needs a reason of at least 8 characters
  and writes its audit event in the same transaction (threat C4). The reason is optional
  when choosing a default tenant or profile, for scopes and session revocation (D46b, a
  default text is recorded), and for marking a command reviewed and enabling or disabling
  a command (D54: routine changes whose event already says who changed
  what and when). For those two a missing or blank reason is recorded as empty, and a
  given one is trimmed and kept at any length from 1 to 500 characters, with no control
  characters (422 `invalid_reason` otherwise); `TestOnlyTheseRoutesTakeNoReason` checks,
  from the route table, that no other route accepts a missing reason. The guard's refusal of
  any `Origin` header gained a same-origin exception (below).
- **`tg admin`.** Each command is one or a few API calls (`GET /me` resolves the selected
  tenant first). Lists print tables, or JSON Lines with `--json`.
- **Pins in local mode.** A connection pins a `backend_version` row. A host CLI upgrade
  retires the old row and the connection is refused until its pin is moved, so a pin means
  something for host versions too. A pin may also name an installed tool store
  version (below); with no host copy, a new connection's default pin is one (below).

Tokens, scopes, limits and constraints (the rules are in sections 7 and 9):

- **The admin API authorises by person.** A session token is bound to a tenant and
  profile for agent commands, but on the admin API it acts as its person with that
  person's roles in any tenant, as before (`tg admin --tenant` keeps working). Only the
  scope routes use the session's tenant: a scope is created in it.
- **Exit codes.** A refused scope token exits 121 (`tg: the scope token in TG_SCOPE was
  refused`); a person the core cannot issue a session to (unknown, or in no tenant) exits
  121 with the core's message. Nothing else changed.
- **Measured cost.** One more read transaction per request (the token) and, under a scope,
  one more write (the budget). The guide (`guide.md`) has the measurement.

The admin UI in the core (served by the core, sign-in, the dashboard; the UI itself is in
section 12):

- **The guard's same-origin exception.** An `Origin` header is accepted only when there is
  exactly one and it is exactly the core's own origin, `http://127.0.0.1:<port>` or
  `http://localhost:<port>` (the two hosts the Host check accepts), and only on the paths a
  browser page uses: the UI's files and `/api/v1/`. Any other value is refused (403
  `origin_not_allowed`): another scheme, port or host, a longer host, upper case, a path or
  trailing slash, `null`, an empty value. The agent endpoints and `/health` still refuse any
  `Origin` header. The Host and loopback-peer checks are unchanged and come first. No CORS
  headers are sent, so a cross-origin page still cannot read an answer or send a
  preflighted request.
- **What takes no token.** GET and HEAD of the UI's paths (anything but `/api/`, `/agent/`
  and `/health`), and `POST /api/v1/auth/exchange`. The exchange's rule in the route table
  is `unauthenticated`, the only route with it (`TestOnlyTheExchangeIsUnauthenticated`), and
  the guard asks the route table, not a list of its own. A request to the exchange that sends
  an `Authorization` header is refused (400 `token_not_accepted`) without reading the code.
  Every other method on a UI path needs a token, then finds nothing.
- **Sign-in by one-time link** (D45). `tg ui` gets a code from
  `POST /agent/v1/sign-in-code` with the core's own token (a session or scope token is
  refused there, as on the session endpoint) and opens
  `http://127.0.0.1:<port>/#/sign-in?code=<code>`. The code is `tg_code_` and 32 random
  bytes in hex; the core keeps its SHA-256, in memory, with the person it identified, for 60
  seconds; at most 16 are outstanding (the oldest is dropped). A code is removed when it is
  presented, so it is single use even when the exchange then fails. A wrong, used or expired
  code gets 401 `invalid_code`. After 10 failed exchanges within a minute (per core, a
  sliding window), every exchange is refused with 429 `too_many_attempts`, good codes
  included, without looking at the code, until the window has room; the code endpoint then
  refuses too (429, with a message `tg ui` prints, exit 122), so the person learns why.
  Because the window slides, failures that keep coming at more than 10 a minute keep
  sign-in blocked for as long as they continue (accepted: whoever sends them is already
  local, threat model C3). The exchange issues a
  session token of client kind `admin-ui`, bound to the person's default tenant (else their
  first membership) and no profile, for 12 hours; a person who has left every tenant, or is
  suspended, gets `invalid_code`. Codes and tokens are masked by the redaction patterns and
  appear in no log, error or audit event; issuing an admin-ui session writes no audit event,
  like any session. `tg ui` refuses to run with `TG_SCOPE` set (121), prints the address
  when it cannot open a browser or is given `--no-browser`, and opens the browser with an
  argument list (`rundll32 url.dll,FileProtocolHandler` on Windows, `xdg-open` on Linux),
  only for an `http://127.0.0.1` address it built from a checked port and code.
- **Serving the UI.** The core embeds the UI (`internal/webui`): with the `tgui` build tag
  the built files from `internal/webui/dist`, otherwise a placeholder page that says the UI
  was not built, so Go builds and tests need no Node. Paths that name no file and have no
  extension get `index.html` (the UI routes by the URL hash); a missing file with an
  extension, anything under `assets/`, and any path with a dot file or folder or a backslash
  is 404. Content types come from a fixed table, never the operating system. Every
  response carries `X-Content-Type-Options: nosniff`,
  `Referrer-Policy: no-referrer`, `X-Frame-Options: DENY`,
  `Cross-Origin-Resource-Policy: same-origin` and `Cross-Origin-Opener-Policy: same-origin`;
  hashed assets are cached for a year, the page is `no-cache`. Serving these files is not
  activity: it does not hold off the idle stop, so a page elsewhere that fetches them
  cannot keep the core running. Only requests that pass authentication, and the sign-in
  exchange, count.
- **The UI's Content-Security-Policy:** `default-src 'none'; script-src 'self'
  'sha256-...'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src
  'self'; manifest-src 'self'; object-src 'none'; base-uri 'none'; form-action 'none';
  frame-ancestors 'none'`. The hashes are those of the inline scripts in the embedded
  `index.html`, computed when the core starts (the built UI has one, which applies the
  remembered colour theme before the first paint). `data:` images are for the page's empty
  favicon. No inline style and no `unsafe-*`: the UI's `motion` library injects a `<style>`
  element for its `popLayout` animations, which this policy blocks; those animations lose
  their absolute positioning while they run, nothing else.
- **The brand folder** (D48). `/brand/` serves `brand.css`, `brand.json` and images
  (`.svg`, `.png`, `.webp`, `.ico`, lower-case extensions) from one folder: `ui.brand_dir`
  in `config.yaml`, else `brand/` of the embedded UI. Only a single path segment that names
  such a file is served, at most 4 MiB, regular files only; anything else is 404: no
  listing, no subfolder, no percent-encoded character at all, no dot file. The configured
  folder is opened as an `os.Root`, so neither `..` nor a symbolic link can leave it; a link
  inside the folder is followed only when it is relative, and an absolute link is refused
  like an escape, even one naming a file in the folder. When
  it is missing or unreadable at start, the core logs one `tg:` warning (and queues it for
  the next client message) and serves the UI's own brand. A configured folder replaces the
  UI's brand whole: a file it lacks is 404, not filled in from the default. Every `/brand/`
  response carries `Content-Security-Policy: default-src 'none'; style-src 'unsafe-inline';
  img-src 'self' data:; frame-ancestors 'none'; sandbox`, because an SVG opened on its own
  is a document on the core's origin: it runs no script and loads nothing but its own
  styles and images. When the UI uses the file as a stylesheet or an image, the page's
  policy applies, and it allows both from `'self'`.
- **The dashboard** is built per request from aggregate queries in one read transaction:
  command counts by review state, the tenant's enabled settings, its active connections by
  health, and its executions of the current hour and the 23 before it, grouped by hour and
  decision and by `gateway_ms`. The window is a range of the `(tenant_id, id)` index from
  `ids.Floor` of its start (ids begin with their time), checked again on `started_at`, so the
  cost follows the window's rows, not the table, and no row is read into the core. The
  percentiles are nearest-rank over those counts.
- **A member's role** can be changed (`PUT /tenants/{id}/people/{person_id}/role`, tenant
  administrators, reason required, `membership.role.set`); the last administrator cannot be
  demoted, as they cannot be removed.
- **Names and explanations for the UI.** Audit events carry `actor` and policy versions
  `author`: the person's id and display name only, so the UI can name a person who is no
  longer a member; there is no general person lookup. The simulator's result carries the
  rule that decided, with the layer the evaluator matched it in (`platform`, `tenant`, or
  `profile` for a platform or tenant profile's rule), and the whitelist
  entry, to every member who may run it, a platform rule included: that one rule is the
  explanation (section 9), and no other platform rule is shown. Packs say which target kinds
  have environments (`has_environments`, `environment_target_kinds`).

The sf and twg packs, the runner's environment and the read cache:

- **The backend's environment is pack data.** The runner builds it from nothing: the fixed
  base list (guide.md, "What the backend sees"), the variables the pack's
  `environment.pass` names (copied from the core's environment when set), `PATH` made only
  of the folders where the programs in `environment.path` were found on the core's `PATH`
  when the core started (none: no `PATH`), the pack's `environment.set`, and the
  connection's host variable. A program in `environment.path` that is not found makes the
  pack unusable (logged at start, exit 123 per request). sf names `node`; its pack sets
  `SF_DISABLE_TELEMETRY`, `SF_SKIP_NEW_VERSION_CHECK`, `SF_USE_PROGRESS_BAR=false`,
  `NODE_USE_SYSTEM_CA=1` (for networks with an inspecting proxy) and `NO_COLOR`. twg sets `NO_COLOR` and `NODE_USE_SYSTEM_CA`, and
  `DO_NOT_TRACK=1`, `TWG_BACKGROUND_UPDATE_CHECK=0` and
  `TWG_DISABLE_3P_DATA_TELEMETRY=1`. **Local mode redirects nothing**
  (D14, D22): the variables that move a CLI's config folder and logins (`HOME` or
  `USERPROFILE` for sf, `TWG_CONFIG_DIR` for twg) and its secret variable are recorded in
  the pack for Docker and hosted modes and never set here, so the developer's own logins
  are used. Variables from the core's environment that select a target (`SF_TARGET_ORG`,
  `TWG_SITE`, `TWG_PROFILE`) never reach a backend (twg's `TWG_SITE` is set from the
  connection instead). A pack lists such variables, and those
  that carry a credential, under `environment.never`, and the loader refuses a pack whose
  `environment.set` or `environment.pass` names one of them, or a variable the gateway
  fills itself (`connection.host.env`, and the isolated config-folder and secret
  variables). So `GITLAB_HOST` reaches glab only from the tenant's connection, never from
  the pack or the core's environment.
- **Entry scripts, no shell** (decision D55). No backend is ever started through a
  shell, a Windows batch file included. npm installs sf on Windows as `sf.cmd`, a batch
  file that runs `"<folder>\node.exe" --no-deprecation "<folder>\node_modules\@salesforce\cli\bin\run.js" %*`
  (read from the npm install's `sf.cmd`). The pack says so as data
  (`executable.script.windows`: interpreter `node` and the entry script relative to the
  wrapper's folder). The interpreter gets no switches of its own: not even
  `--no-deprecation`, so an occasional Node deprecation warning on stderr is accepted, and a
  pack that gives interpreter `args` does not load, and the core, when it starts, finds
  `sf.cmd` on `PATH` only to learn the folder, takes `node` from that folder as the
  wrapper does (else from `PATH`), and checks that the entry script is a file there. Each
  request then starts `node` with the script and the rebuilt arguments as one
  argument list, like every other backend, so `%`, `"` and anything a shell would act on
  reach sf unchanged (a SOQL `LIKE '%x%'` works). A wrapper with no such script beside it
  (the vendor's own installer, which lays sf out differently) makes the pack unusable, with
  a message that says so; the batch file is never run. On Linux, npm's `sf` is a link to the
  same `run.js`, started through its `#!` line with the argument list intact. The core refuses, when it starts, every program it would
  start or a backend would find by name that is a Windows batch file (`.bat`, `.cmd`, which
  Go would hand to `cmd.exe`), a PowerShell script (`.ps1`), or a script whose first line
  is a `#!` naming a shell (`sh`, `bash`, `dash`, `ash`, `ksh`, `mksh`, `zsh`, `csh`,
  `tcsh`, `fish`, `busybox`, `pwsh`, `powershell`), directly or through `env`, with or
  without env's options and assignments (`env -S bash -e`, `env -Sbash`, `env -i -u HOME
  FOO=1 sh`): the program itself when it is started directly, a script's interpreter (a
  `node` found on `PATH` can be a version manager's `node.cmd` shim ahead of `node.exe`),
  the Java launch form's java, and every program `environment.path` names. The pack is then
  unusable with a message naming D55, and the program is never started, not even for its
  version. A `#!` naming node (npm's links) is not a shell. rd's launchers are both kinds,
  and are never run: rd starts through the Java launch form below.
- **Java launch form** (decision D61). For a CLI that is a Java program (rd), the
  pack gives `executable.java`: `wrapper_dir` (the folder the launcher sits in, rd's `bin`),
  `class_path` (a folder relative to the install folder, rd's `lib`) and `main_class`
  (`org.rundeck.client.tool.Main`, checked as dot-separated ASCII identifiers, so never a
  switch). The core finds the launcher on `PATH` the way it finds every CLI pack's program
  (`rd.bat`, `rd`), only to learn the install folder: the launcher's folder must be named
  `wrapper_dir`, and its parent is the install folder; the launcher is never run. The
  program started is the JDK's java that `config.yaml` names (`runtimes.java`, an absolute
  local path cleaned as D60's are, forward slashes included), which must be a regular file,
  an `.exe` on Windows and on Linux an executable that is not a script, and pass the shell
  guard. The core lists the regular `.jar` files directly in the class path folder itself,
  sorts them by name, joins them with the platform's list separator (a jar whose path holds
  that separator is refused), and passes no wildcard. The argument list is exactly `java -cp
  <jars> <main class> <rebuilt arguments>`: no other JVM switch, and nothing of the caller's
  before the main class (the java launcher reads `@argfiles` only before the main class, so
  rd's own `@` refusal, `at_files`, still matters after it). `JAVA_TOOL_OPTIONS`,
  `_JAVA_OPTIONS` and `JDK_JAVA_OPTIONS` (which inject JVM switches), `CLASSPATH` and
  `JAVA_HOME` may not be set or passed by such a pack, and the core removes them from
  java's environment whatever it holds. A `.hotspotrc` (or `.hotspot_compiler`) is read only
  from the working folder, and a product JDK reads it only when `-XX:Flags=` names it (a
  debug build reads it by default, as far as known; not checked on a JDK here); no such
  switch is passed and the working folder is the run's own empty folder, so none applies.
  `TestRdJavaLaunch` runs rd through the form with the fake as java;
  `TestJavaLaunchWithARealJDK` compiles a tiny class and runs it through a real JDK when
  `TG_TEST_JDK` names one or `javac` is on `PATH` with `jar` beside it, and skips, saying
  so, otherwise.
- **Gateway-written config files**. `environment.gateway` names variables
  the gateway sets on every CLI run. The one kind, `empty_config`, is a file holding `{}`
  that the core writes into the run's own working folder (removed with it) and names in the
  variable. gcx's `GCX_CONFIG` uses it, so gcx never reads the developer's own config
  (whose current context could name another server, switch TLS checks off or bring a
  token). Such a variable may not also be set, passed, on the `never` list or a credential
  variable. MCP packs cannot use it.
- **The read cache and credentials**. A CLI pack whose connections take
  credential variables may not give a command `cache_seconds`, as MCP commands may not, and
  the cache key holds the connection's credential reference and the time its secret was
  last set, so a changed credential never serves an old result.
- **Command-line length.** Windows limits a process's command line to 32,767 characters.
  The core counts the command line the operating system would get (program and arguments,
  quoted as Go quotes them) and refuses a request above 32,766 characters before anything
  is counted (exit 123, status `not_run`), on every platform alike. sf's `--query` and
  twg's JQL and CQL take at most 4,000 characters (every value is also capped at 4,096
  bytes by the parser).
- **Read cache and in-flight sharing.** For commands whose grammar entry has
  `cache_seconds` above zero only (the grammar is where a person decided a result may be
  reused): after `decide` has passed in full, the request is counted against every rule
  rate and concurrency limit, all or nothing, and its scope's budget, then (a) served from
  the cache when a fresh entry exists under its key, or (b) joins the identical run already
  in flight, or (c) starts one, which takes the pack's concurrency slot (waiting up to the
  queue wait) and a working folder. For these commands the counting therefore comes before
  the pack's slot, not after it as for other commands. A run that never starts (the pack's
  slot not free, a working folder or start failure) gives every joined request its counts
  back, each with the same outcome. The run's context ends only when every request waiting
  on it has gone, so one caller leaving stops nothing for the others; that caller's row
  says `canceled`.
- **The key** is the SHA-256 of: tenant, person, profile, the scope of a scope token (the
  token's own scope, not its parents), connection, its environment and upstream address,
  pinned backend version, executable, pack, command and the backend argument list after
  argument constraints, and the effective time and output limits. A result therefore never
  crosses tenants, people, profiles, scopes, connections, versions or argument lists.
- **What is stored:** the standard output and error of a run that ended with exit code 0,
  not cut by the output or time limit, exactly as the caller received them. The gateway
  does not redact output, so neither does the cache; it lives in the core's memory only,
  never on disk, and empties when the core stops. Bounds: 64 MiB of output and keys and
  4,096 entries per core, least recently used first out; an entry larger than the whole
  bound is not stored; an entry expires `cache_seconds` after its run ended (the core's
  clock).
- **Each request is its own row.** A request served from the cache or from another's run
  is logged with `cache_hit` true, the run's status, `backend_ms` 0 for a cache entry (for a
  shared run, the time it waited), and the caller's own decision, rule, whitelist entry and
  limits. It
  was checked by policy, the whitelist and its scope before the cache was looked at, so a
  policy change, a revoked scope or a spent budget applies to cached results at once.
- **Which commands are cacheable:** `sf sobject describe` and `sf sobject list` (300
  seconds). Queries, work items and pages are not cached.

MCP backends (the MCP adapter, supervision and credential providers; the targets are in section 9 and
the credentials in section 8):

- **The MCP client** (`internal/mcp`) is the gateway's own, with no SDK: JSON-RPC 2.0 over
  stdio (one JSON message per line; one reader hands each response to the call waiting for
  its id, so calls overlap) and over streamable HTTP (a POST per message, the answer one
  JSON message or an event stream; `Mcp-Session-Id` and `MCP-Protocol-Version` sent after
  the handshake; a DELETE ends the session; no proxy, no redirects, loopback only). It asks
  for protocol version 2025-11-25 and accepts 2025-11-25, 2025-06-18, 2025-03-26 and, on
  stdio only, 2024-11-05 (over HTTP that version meant HTTP with SSE, which is not
  supported). The handshake also requires the `tools` capability and, where the pack names
  one, the server's name. It answers a server's ping, refuses every other server request
  (sampling, elicitation, roots) with "method not found", and ignores notifications and
  lines that are not JSON-RPC. A call whose context ends sends `notifications/cancelled`.
- **The run path.** An MCP command goes through `decide` exactly as a CLI command (so the
  simulator and the executor agree), with two more preconditions at the end: the pin must be
  the host version `config.yaml` names or an installed tool store version, and a pack with
  `connection.host.env` needs a connection whose upstream address passes the admin API's
  host check (123 otherwise; the server is never started). The executor then takes the
  pack's slot, makes the call's work folder, builds the tool's arguments from the values the
  backend list was rebuilt from (plus a `gateway_value`, checked as the parser checks that
  flag), counts every limit and the scope's budget as `run` does, gets the connection's
  server, and calls the tool with the effective time limit. Nothing is spent when no server
  could be used. Results: section 6 of pack-format.md. A timeout is exit 122; the call is
  cancelled on the server (the notice is sent in the background, never waited on) and the
  **server is stopped at once**, since it may be wedged (stuck, or no longer reading its
  input); the next call starts it again after back-off. So a stuck server is never reused,
  and cannot hold off its own idle stop by being called.
- **A server that stops reading its input.** Writes to its stdin block once the pipe is full.
  No caller waits on one: each write runs on its own goroutine and the call gives up at its
  time limit or when the connection ends; closing the client never touches the pipe, and
  stopping a server closes its input on a goroutine of its own and stops the process tree
  when the grace runs out (at once for a server that failed a call), which ends any blocked
  write. The idle sweep and the core's shutdown therefore never wait on such a server
  (`TestMCPServerThatStopsReading`, `TestMCPIdleStopOfAWedgedServer`).
- **Supervision** (`internal/core/servers.go`). One server per connection, started on demand
  as an argument list (the pack's program from the install folder, else `PATH`; its entry
  script; its fixed arguments), with no shell, in an empty folder of its own under `work/`,
  with an environment built from nothing (the base list, `pass`, `path`, `set`, the host
  variable, over HTTP the port variable, and the connection's secrets), as a process tree
  held like a CLI backend's (job object, process group). Health is the `initialize`
  handshake, within the pack's start time; over HTTP connection failures are retried until
  then. A server is reused while its fingerprint (connection, address, credential reference
  and its `rotated_at`, the env file's size and time, the pin, the program) is unchanged; a
  changed one is replaced, the old one stopped when its last call ends. A server unused for
  its idle time is stopped by a sweep on the serve loop's tick, on the core's clock; a stop
  closes standard input (an MCP server's signal to exit) on a goroutine of its own, waits up
  to two seconds for the exit, then stops the tree, and removes the folder; a server that
  failed a call is stopped at once. A crash during a call (the stream ends) answers that call
  with a gateway error (exit 123, status `backend_error`); what is left of the tree is stopped,
  and once the process has been collected and its standard error read to the end (no timer),
  the end of it is logged, masked: every secret of the connection is replaced in the whole kept
  text (the last 12 KiB, room for the longest secret) before it is cut for the log, a leading
  fragment of a secret where the kept bytes begin inside one is masked too, and an
  `initialize` error, which can quote the server, is masked the same way. A server that will
  not start, fails the handshake, crashes during a call, times out or is found dead while idle
  counts a failure; the next start waits a back-off of
  1 s, doubling per failure in a row up to a minute, and a call during it is refused at once
  (123, nothing started), so no test or caller sleeps; a successful call resets the count. A
  configuration problem (no address, a missing secret) refuses the call without counting a
  failure. A message larger than the output limit plus 1 MiB stops the server. The core stops
  every server when it closes.
- **What is shared.** Nothing between connections: two tenants' connections to one server
  kind get two processes, each with its own secrets (`TestMCPTwoConnectionsStaySeparate`).
  Within a connection the one process serves every caller who may use it, as a CLI login
  does in local mode.

D58 (the gateway's own functions for agents, read-only, as CLI commands
and as MCP tools):

- **The read surface: seven admin API routes under `/me`** (`api/openapi.yaml`, tag
  `caller`), each `x-tg-rule: authenticated` and `x-tg-scope: allowed`: `GET /me/caller`
  (who the caller is: person, tenant, profile, session, scope and the scopes above it, and
  the caller's limits: the earliest expiry of the session and the chain, the calls its own
  scope has left, the chain's environment), `GET /me/catalog` and
  `GET /me/catalog/{pack_id}/{command_path}` (search and describe), `POST /me/simulate`,
  `GET /me/executions`, `GET /me/policy` (rules and whitelist entries, both levels) and
  `GET /me/scopes`. They take only the query parameters they list, each once, short and
  printable (`400 invalid_parameter` otherwise), so a misspelt or extra filter never reads
  as "no filter". The existing admin reads were not opened to scope tokens: none of them
  gives a narrowed view (a member reads every execution of the tenant, the tenant's whole
  policy and every one of their own scopes), so the new routes are the only reads a scope
  token has besides `GET /me`.
- **The caller is resolved as a command is** (`resolveCall`): the token's person, the tenant
  and profile its session is bound to, and for a scope token the scope and every scope
  above it. The selection headers `X-TG-Tenant` and, new, `X-TG-Profile` (the client sends
  `TG_PROFILE` on every admin call) may only repeat the session's tenant and profile: a
  session token bound elsewhere gets `409 session_mismatch`, which the client answers by
  getting a new session, as for commands; a scope token gets `403 caller_refused`. A
  revoked or expired scope (or one under a revoked or expired parent or session) gets `401
  scope_unusable` on every read, at start and mid-session. Every read resolves the caller first,
  before it looks at a pack, a cursor or a filter, so a refused caller never gets an
  empty page.
- **A core started by the client holds no token.** The client starts `tg serve` with its
  own environment (the core needs `PATH` to find the backends) minus `TG_SCOPE` and any
  other `TG_` variable whose name holds `TOKEN`, compared ignoring case, and with
  `TG_HOME` pinned (`coreEnv`, `TestCoreEnvHasNoToken`). This holds for every command,
  so a core that `tg mcp` or a subagent's `tg` happens to start never inherits that
  subagent's scope token: the core reads tokens only from requests.
- **Narrowing, in the core** (`internal/core/reads.go`), the same for the CLI and `tg mcp`:
  - *Catalog and describe:* only the commands help lists, through the same test
    (`allowedCommand`): reads the tenant enabled, reviewed, that print no credential,
    allowed by every policy layer with the session's profile in the environment's
    connection, and, under a scope, by every scope of the chain. D58 made that test also
    hold a scope chain to its environment, as `CheckScopes` does, so help and the catalog
    never list a command that a scope's environment would deny. A description of a command
    the caller may not run is `403 command_not_allowed`; the grammar itself is not secret
    (packs are in the repository), so an unknown command is `404 command_not_found`.
  - *Simulate:* `decide` as the token itself, exactly as the executor then decides (a
    session in its bound tenant and profile; a scope with its chain, constraints, rate
    limits and budget as they stand), spending nothing. It shows the deciding rule and
    entries as the admin simulator does. A refused caller gets `403 caller_refused`
    here too, before `decide` runs, not a 200 with a denial. It uses only the hints the
    request carries: `tg simulate` sends the shell's git remote and branch as a command
    would; `tg mcp` sends none, because its working folder is the MCP client's, not the
    folder the agent's command would run in, so a target left to a hint is missing
    (`target_missing`) and the tool says to name it explicitly.
  - *History:* a session token sees its person's own executions in the session's tenant
    (narrower than the admin read, which shows a member the whole tenant); a scope token
    only those made under its scope or a scope created from it, at any depth (a recursive
    query over `scope.parent_scope_id`), never a sibling's, a parent's or the session's own.
  - *Policy and whitelists:* from the tenant's current version, the tenant layer and, for a
    tenant profile, the profile layer, only the rules and entries whose subject is the
    caller (`policy.AppliesTo`: every tenant, the tenant, the person, the profile); never
    another member's person rules. Under a scope, further, only rules a request under the
    chain could match (a command the rule's pattern covers that every scope allows, in the
    chain's environment) and entries it could pass (its pack has such a command; every
    scope that lists targets for the pack lists a pattern that meets the entry, for a
    secondary entry one that matches its site and, where the scope lists that kind for the
    site, a key that meets it). The platform's policy and a platform profile's rules are
    never listed, because only platform administrators read them through the admin API;
    the answer names them in `hidden`, and the simulator still shows a rule of theirs when
    it is the one that decides, which is what a member could already learn; likewise a
    decision's reason (in the simulator and in the history) can name the platform rule
    that decided. Of the scope chain only the token's own scope's
    target patterns are listed: the chain can only narrow, so its own list
    is what applies, with the entries already cut to what the whole chain can reach; the
    scopes above it may narrow further, and listing them would show a child its parent's
    wider patterns and other packs.
  - *Scopes:* a session token sees its person's own scopes in the session's tenant (an
    administrator only their own here); a scope token its own scope and its subtree.
- **The CLI words** (`cmd/tg/self.go`): `tg whoami`, `tg catalog search|describe`,
  `tg simulate`, `tg history`, `tg policy show`, `tg whitelist show`, and `tg scope show`
  with no id (with an id under `TG_SCOPE`, picked from the scope's own subtree, which the
  core lists). Human-readable output, or `--output json`. Each calls the routes above with
  this shell's token (`TG_SCOPE` when set, else the session for the selection), so the same
  command answers for a scope or a session. The existing `tg admin` reads and `tg log show`
  are unchanged and stay refused to a scope token; `tg admin policy test` and `tg simulate`
  share their printing.
- **`tg mcp`, the stdio MCP server** (`internal/mcp/server.go`, `internal/agentmcp`). The
  agent's MCP client starts it; it takes the scope token from `TG_SCOPE` only (an argument
  is refused without being echoed, and no tool has a token parameter), checks it with `GET
  /me/caller` before serving, and refuses to start, with a plain message and exit 121, when
  it is missing, not a scope token (a session token included), unknown, revoked or expired.
  It reuses the MCP client's framing (one JSON-RPC message per line, read by the same
  `readLines` with a 1 MiB cap), message and error types and protocol list. `initialize`
  answers with the client's protocol version when it is one of 2025-11-25, 2025-06-18,
  2025-03-26 and 2024-11-05, else the newest, which the client may refuse; the capabilities
  are `tools` only (`listChanged: false`). Hostile clients are treated as the client treats
  hostile servers: an oversized line ends the session; a line that is not JSON is a parse
  error and a batch or a non-2.0 message an invalid request (null id); an id that is not a
  string or integer is refused; responses (every id is unknown: the server sends no
  requests) and notifications are ignored; anything but `initialize` and `ping` before
  `initialize` is refused; any other method is "method not found". Requests are handled one
  at a time.
- **The tool list is fixed and small**: eight tools, in a fixed order, under 6 KB together,
  whatever the catalog holds (D41, D2). Each input schema is a closed object
  (`additionalProperties: false`), and the arguments are checked against the very schema
  `tools/list` shows (`mcp.Schema.Validate`) before the tool runs: an unknown or repeated
  property, null, a wrong type, a number that is not whole, a value out of bounds or not of
  its pattern (a pack id, a command path) is refused as the tool error `invalid_arguments`.
  An unknown tool name is JSON-RPC error -32602. Lists are paged (default 20, at most 50),
  `history` takes `fields`, and a structured result above 64 KiB is the tool error
  `result_too_large`. Errors come back as tool results with `isError` and the gateway's
  stable code (the admin API's: `scope_unusable`, `command_not_allowed`, `pack_not_found`,
  ...; or `invalid_arguments`, `result_too_large`, `unavailable`, `internal`). A result's
  data is its structured content; its one text item holds a short summary, written from
  counts, ids and fixed words only, followed by the same JSON for clients that do not read
  structured content. No result carries instructions: summaries, reasons and error text from
  packs, policies and history are data (threat model A15). Adding the run tool (or search
  over more than the catalog) is one more entry in `agentmcp.Tools`.
- **Logging: neither the audit trail nor the execution log** records these reads. Reads
  through the admin API have never been recorded (audit events are for changes, threat C4),
  help is not written to the execution log (section 10.1, "Help routing"), and the
  simulator writes nothing; the caller's reads follow all three, through the CLI and `tg
  mcp` alike. A refused caller is answered (401, 403 or 409) before anything is decided,
  so nothing is written to `core.log` for it, the simulator included (its caller is checked
  before `decide`, whose `request refused` line is therefore written only if the caller
  changes between the two checks); a server failure goes to `core.log` with a trace id, as
  for every admin route. `tg mcp` writes one start line (scope and tenant ids)
  to its standard error. What an agent then runs is recorded as before.
- **Storage:** no schema change. `ExecutionFilter.ScopeSubtree` and `ScopeFilter.Subtree`
  add one recursive query each, through the tenant-bound handle (data-model.md section 19).

Versions and installs (the tool store; the format is in pack-format.md section 7, the
rows in data-model.md section 20):

- **Where versions live.** `<state folder>/tools/<pack>/<version>/<platform>/`, platform
  `windows-amd64` or `linux-amd64`. The repository's `.tools/` is a developer's download
  folder and is never read. Each version is a `backend_version` row with origin `store`.
- **The lock file is the only source.** `tools.lock.yaml`, named by `config.yaml`
  (`tools.lock_file`), is parsed strictly and refused whole on any mistake, naming the line;
  the core does not start on one. Sync is one admin API route, `POST /platform/tools/sync`
  (`tg tools sync`; with `dry_run`, `tg tools list`), rule platform-admin, scope tokens
  refused (D58). It reads the lock file again and installs only what it lists, so an agent,
  or anything that reaches the admin API, can at most install a version someone reviewed,
  with its checksum. No route adds to the lock file, edits it, or installs from a URL, file
  or version given in a request; the body takes only `reason` and `dry_run` (unknown
  fields refused), and `TestStoreSyncIsForPlatformAdminsOnly` checks, over the route table,
  that no other route names tools, installs, locks or downloads. The lock file's review and
  the protection of the branch that holds it are the control (threat model A11, B1).
- **Install.** Per entry of the core's platform whose folder is missing: download into a
  temporary folder inside the store (Go's HTTP client, the system's certificate pool,
  `HTTPS_PROXY`, redirects only to https, at most five; time and size bounds from config),
  check the archive's SHA-256 before unpacking, unpack (zip, tar.gz or a bare file; no
  absolute paths, drives, backslashes, colons (so no alternate data streams), control
  characters, `..`, links, device files or repeated names; an entry and size bound; into a
  folder that must be empty and not a link), check the executable is a plain file and
  record its SHA-256, then one rename into place. Windows device names (`CON`, `aux`,
  `COM1`) are refused where Go's `filepath.IsLocal` calls them one (Windows; with an
  extension, such as `nul.txt`, only on Windows versions that still reserve it) and are
  ordinary file names elsewhere; two names differing only in case are refused as a name
  given twice on a file system that folds case (files are created exclusively, never
  replaced) and are two files elsewhere (D94). A version's folder is never
  overwritten or deleted; a failure leaves no folder and records `failed` with the reason.
  The download is guarded against internal addresses (next item). One sync runs at a time (409
  `sync_in_progress`). The rows and the `tools.sync` audit event are written in one
  transaction. Nothing downloaded is run during a sync (no version probe: the version is
  the lock file's).
- **Downloads never reach internal addresses (D92).** The default download client
  (`toolstore.NewHTTPClient`) refuses to connect to a loopback, private (RFC 1918, IPv6 ULA
  `fc00::/7`), link-local (`169.254.0.0/16`, `fe80::/10`), unspecified (and `0.0.0.0/8`),
  multicast, carrier-grade NAT (`100.64.0.0/10`), benchmarking (`198.18.0.0/15`), reserved
  (`240.0.0.0/4`, with `255.255.255.255`) or site-local (`fec0::/10`) address. An IPv6
  address that carries an IPv4 one is judged by the IPv4 address: IPv4-mapped,
  IPv4-compatible, NAT64 (`64:ff9b::/96`, the last four bytes; `64:ff9b:1::/48`, both RFC
  6052's /48 layout, bytes 6-7 and 9-10, skipped when all zero, and the last four bytes,
  internal if either is) and 6to4 (`2002::/16`, bytes 2 to 5); Teredo (`2001::/32`) is not
  unpacked. So a lock file cannot point a sync at a metadata service or an admin page on a
  private network. On both paths, before anything is resolved or dialled, a host that is
  not plain ASCII is refused (Go's transport sends a proxy the IDNA-mapped name, so
  fullwidth digits arrive as `127.0.0.1`; with no IDNA package, internationalised names are
  refused too), and so is one made only of numbers (decimal, or hex with `0x`) and dots
  that is not a valid literal address (`2130706433`, `127.1`, `0x7f.1`, `127.0.0.1.`),
  which a proxy or resolver may read as an address. Without a proxy the check is a
  `net.Dialer` `Control` hook on the address actually dialled, after DNS: a name that resolves to an internal
  address and every redirect are covered, and nothing can change between the check and the
  connection. With `HTTPS_PROXY` the connection to the proxy is allowed wherever the proxy
  is (a person configured it); before each request and each redirect the target host is
  resolved here and refused if any of its addresses is internal, or if it cannot be
  resolved (a literal address is checked as it is). The proxy then resolves the name
  itself, so a different answer for the proxy (rebinding, another DNS view) is the proxy's
  concern. The message names the host and says downloads may not reach internal addresses.
  There is no setting to turn the guard off and no host allow list (both rejected in D92),
  so a lock file pointing at an internal mirror (an artefact server on a private network)
  is refused. A client injected through `Store.Client` (`core.Options.ToolsHTTPClient`,
  set only by tests, which reach their local server that way) is held to https and the
  redirect rules but does not get the guard, and follows an https redirect to another host.
  Tests: `TestInternalAddr`, `TestNewHTTPClientRefusesInternalAddress`,
  `TestGuardChecksEveryRedirect`, `TestGuardThroughProxy`, `TestCheckHostShape`,
  `TestGuardRefusesHostShapesDirect`, `TestInstallRedirectToAnotherHost`.
- **At every start** the lock file is mirrored inside the pack mirror's transaction: an
  installed version's executable is hashed again and compared with the hash recorded at
  install; a mismatch, a folder the gateway has no record of installing, a changed sha256
  for an installed version, or (CLI) a program that is a shell script (D55) marks it
  `failed` with the reason, and a connection pinned to it is refused (123) with that reason.
  An entry gone from the lock file is `retired`; its folder stays (removal is a later,
  explicit command). Temporary folders left by an interrupted sync are removed.
- **Running a store version.** A CLI pin runs the row's `install_path`, the executable, with
  the pack's environment (its `environment.path` folders are looked up whatever the host
  has). An MCP pin starts the pack's `server.command` and `server.script` from the version's
  folder, found as for a host install; one process per connection, so two connections on
  two versions run two servers, and the pin is part of the server's fingerprint.
  `mcp_servers` in `config.yaml` stays for host-installed servers. A pack started through an
  entry script or the Java launch form (sf, rd) cannot be installed from the store yet: the
  lock parser refuses it.
- **Upgrade and rollback.** Install beside (a reviewed lock change, then sync), capture the
  new version's listing by hand (a real-backend run, done by a person), `tg packs diff`
  against the old listing, `tg packs generate` for a draft where the grammar must change,
  then `tg admin connection update --backend-version`; roll back by moving the pin back.
  `tg tools diff` is not built: the existing diff compares captured listings, not grammar
  files, so it would not be a thin wrapper. One grammar per pack is still required, so the
  versions installed side by side share the pack's grammar, and the lock parser refuses a
  version outside its range.

Local Docker mode (mode 2: the core and the client; the image and the pack credential
changes for sf, twg and gcx follow below; decisions D63, D67 and D68):

- **The mode is configuration.** `config.yaml` takes `mode: local | docker` (default `local`)
  and, only with `mode: docker`, a `docker` block: `owner` (required), `listen` (default
  `0.0.0.0:8443`), `names` (default `localhost` and `127.0.0.1`), `public_port` (default the
  port of `listen`) and `client_dir` (default `client/` in the state folder). A `docker` block
  in local mode is refused, like any mistake in the file. One binary; mode 1 is unchanged in
  every respect (the whole existing suite runs in it).
- **Serving.** In docker mode `tg serve` is the container's main process: it runs in the
  foreground, never stops idle (`idle_timeout` is not used), stops on an interrupt, `SIGTERM`
  (`docker stop`) or `tg core stop`, and writes no `core.json` (no client in the container
  finds or starts it). It listens on `docker.listen` with **TLS only** (TLS 1.3, HTTP/1.1); a
  plain HTTP request to the port gets Go's 400 and nothing else.
- **The guard in docker mode.** The loopback-peer rule is replaced: the peer is whatever
  Docker's port mapping makes it, so a request is served only when it came over TLS (`403
  tls_required` otherwise, a check that holds even if the listener changed) and carries the
  token, on every path that takes one. The Host check accepts each of `docker.names` with
  `docker.public_port` (a name in any case); the Origin exception accepts exactly
  `https://<name>:<public port>` for those names, on the same paths as in mode 1. Everything
  else of the guard is unchanged: no CORS headers, the same public paths, the same token kinds
  per endpoint.
- **The certificate.** At start the core reads `tls/core.crt` and `tls/core.key` in the state
  folder and makes a new pair when there is none, when it cannot be read, when it does not
  hold exactly `docker.names`, when it is a CA, or when fewer than 30 days of it are left: self-signed, ECDSA
  P-256, the names as DNS names or IP addresses, valid from five minutes before the core's
  clock for a year, the key file 0600, both written through a temporary file and a rename
  (`EnsureCertificate`, which takes the clock; `TestDockerCertificate`). It is a plain leaf,
  never a CA: key usage digital signature only (no certificate signing), extended key usage
  server authentication, `IsCA` false. Its key sits in the container's `tls/`, readable by
  anything with Docker access (threat model A9), so a CA there would let whoever reads it mint
  certificates a browser that trusts it accepts for any site; a leaf is trusted for its own
  names only. Go's verifier accepts a self-signed leaf that is itself in the pool, so the
  client trusts it by putting it alone in its pool.
- **The client folder.** After listening, the core writes its token (`core.token`, 0600,
  new at every start as in mode 1) and its certificate, the public part only (`core.crt`),
  into `docker.client_dir` (0700), each through a rename. The key never leaves the state
  folder. The folder is meant to be the only bind mount the host shares with the container,
  so `client_dir` is refused, when `config.yaml` is loaded and again when the core starts,
  if it is the state folder itself, holds it, or is or lies inside one of the state folder's
  own folders (`tls/`, `secrets/`, `connections/`, `work/`, `tools/`), naming the reason
  (`config.CheckClientDir`; by the paths as given, made absolute and clean, without regard to
  case on Windows; links are not followed).
- **How the client finds and trusts the core.** On the host, `TG_CORE_URL=https://<name>:<port>`
  and `TG_CORE_DIR=<the client folder>` point the same `tg` at it. The address must be
  `https` with a port and nothing else (an `http` address is refused before anything is
  sent: the token would cross in the clear). The client reads the certificate once and the
  token on every command (so a restarted core's new token is picked up), and its HTTP client
  trusts that certificate only: a pool holding it alone (never the system's roots), the
  usual name check against it, and a check that the certificate presented is that very one,
  byte for byte; no proxy, no redirects. It sends the core's token only to obtain a session,
  as in mode 1, and never starts a core: a core that does not answer is exit 124 with a
  message saying so. Sessions are cached in the client's own state folder as in mode 1, under
  a key that includes the core's address. `tg core status` and `start` report the remote
  core, `tg core stop` asks it to stop (Docker's restart policy decides what then happens).
- **One exit code for a refused core.** The client's refusals of a remote core (an address
  `NewRemote` refuses, such as `http://`; a token missing from or not valid in the client
  folder; a certificate the pinned transport refuses, by the usual verification or by the
  pin) are one typed error, `client.Unavailable` ("the core is not available: ..."), made in
  the client package (`remoteFromEnv`, `Remote.state`, `certificateRefused` on every request
  to a remote core). Every command maps it to exit 124 with that same `tg:` line, whichever
  request met it: the certificate message names the address and the client folder's
  certificate, never the request's path. `tg core status` keeps exit 1 (stdout
  `not answering: ...`) for a remote core that simply does not answer, as for a local core
  that does not run, and `tg core stop` keeps 123 for it; only the refusals are 124 there.
  Mode 1's messages and codes are unchanged (its "the core is not available" errors are the
  same type, with the same text).
- **Sign-in.** `tg ui` prints or opens `https://<name>:<port>/#/sign-in?code=<code>`, with
  the name and port of `TG_CORE_URL`; `OpenBrowser` accepts, for a remote core, an `https`
  address on exactly that host and port with a `/#/sign-in?code=` fragment, and nothing
  else. The browser sees a self-signed certificate (guide.md says how to trust it).
- **Identity.** The one developer the core is set up for is a person with the fixed external
  id `docker-owner` and the display name `docker.owner` (which also names their tenant, so it
  follows the tenant name rule). At first start they become the platform administrator of
  their own individual tenant, exactly as the OS user does in mode 1 (`Bootstrap`). There is
  nobody else: every request is that person.
- **No operating system store.** A docker-mode core never opens the operating system's
  credential store: unless a test passes one, its `os_store` store refuses every call.
- **Credentials in docker mode.** The host provider and `os_store` are refused when a
  reference is created (`422 invalid_provider`), when a connection is written (`422
  credential_not_applicable`, or `credential_required` for a new connection that names no
  reference) and at run time (exit 123), each with a message naming mode 2's two ways:
  - `volume_store` (`credential.Volume`): secrets set through the existing `PUT
    .../credentials/{id}/secrets/{variable}` (`tg admin credential set`) are kept as files
    `<state>/secrets/<reference id>/<variable>`, 0600 in folders 0700, written through a
    temporary file and a rename, under the same names as `os_store` (`tg/<id>/<variable>`;
    any other shape is refused before a path is made). Never in the database, never
    returned, never logged. It is a guard-rail store, not encrypted: the volume is the
    developer's own, and anyone who can open a shell in the container can read it (threat
    model section 3). Removal goes through the guarded helper in `internal/state`. A local
    core refuses `volume_store`; a docker core refuses `os_store`.
  - `env_file` (D60) works as in mode 1, with `credentials.env_file_dirs` naming folders
    mounted into the container. A mounted secret is an env file in a mounted folder; there
    is no separate provider.
- **The isolated route.** In docker mode every connection runs on its credential reference:
  the pack's credential variables (an MCP pack's, gcx, rd), or, for a CLI pack that declares
  none, its isolated route's secret variable (`connection.credential.isolated.secret_env`,
  glab's `GITLAB_TOKEN`), required (`pack.ContainerVariable`, `ContainerRequired`). Each
  connection also gets its own config folder, `<state>/connections/<connection id>/home`,
  created on first use with mode 0700: set as the pack's `config_dir_env` when it has one,
  and as the home folder the runner's base list would otherwise copy from the core's
  environment (`HOME` and the XDG folders under it on Linux; `USERPROFILE`, `APPDATA`,
  `LOCALAPPDATA`, `HOMEDRIVE` and `HOMEPATH` on Windows), for CLI runs and MCP servers alike
  (`isolationEnv`). So two connections of one pack never share a folder or a credential
  (`TestDockerConnectionsAreIsolated`). A CLI pack with neither credential variables nor an
  isolated secret variable has no credential a developer could supply: it is refused in
  docker mode (`not_in_container`); twg was too, until its pack declared its token. The pack routes (below) also give each
  connection its own temp folder and write `environment.isolated_config` into its config file.
- **Packs a container cannot run.** `container.refused` (pack-format.md section 2) gives the
  reason; m365 sets it (Teams is left out of modes 2 to 4). In docker mode such a connection
  is refused when written (`422 not_in_container`) and at run time (exit 123, after the
  decision, so the simulator agrees).
- **Commands that need the working folder.** The grammar marks them with
  `needs_local_files: true` (pack-format.md section 3); in docker mode such a command is
  refused at run time with exit 123 and a message saying the core in a container cannot see
  the caller's folder. No shipped grammar sets it today. `at_files` needs nothing new: a value
  starting with `@` is refused in every mode. A `gateway_value: work_folder` flag is the
  core's own work folder, which the container has, so it works unchanged.
- **The read cache and env files.** A cacheable command's key now also holds an env file
  reference's size and modification time (as an MCP server's fingerprint does), so a changed
  file never serves an old result; in mode 1 no cacheable command reads an env file, so
  nothing changes there.
- **Tests** (`internal/core/docker_test.go`, `cmd/tg/docker_e2e_test.go`):
  `TestDockerConnectionsAreIsolated`, `TestDockerSecretsAppearNowhere` (API answers, the core
  log, execution rows, audit events, the database file and the client folder, searched for
  both providers' secrets), `TestDockerMissingCredential`, `TestDockerRefusals` (host,
  os_store, m365, the working folder, and mode 1's refusal of `volume_store`),
  `TestDockerGuard` (a peer off the loopback address with and without TLS and the token, the
  names, the port and the origins; mode 1 still refuses it), `TestDockerTransport` (plain
  HTTP, a missing token, a client pinned to another certificate, an `http` address),
  `TestDockerCertificate` (a plain leaf, never a CA; an old CA certificate is replaced),
  `TestDockerOwner` (the serve loop's idle decision, asked directly), `TestPinnedCheck`
  (`internal/client`: the byte-for-byte pin alone refuses another certificate for the same
  name), `TestCheckClientDir` and `TestDockerMode` (`internal/config`), `TestServeDocker`
  (`cmd/tg`: `tg serve`'s own docker path, started and stopped in the test), and
  `TestDockerModeClient`, which drives the
  real `tg` client against a docker-mode core: admin commands, `tg admin credential set`
  into the volume store, a pack command, `tg ui`'s https link, and exit 124 with one `tg:`
  line for a wrong certificate, an `http` address and a missing token on every command that
  talks to the core (a pack command, `whoami`, `core status|start|stop`, `admin`, `use`,
  `tools list`, `scope list`, `catalog search`, `ui`), and for a core that does not answer
  (but 1 for `core status`, 123 for `core stop`), with no core ever started by the client;
  `TestCertificateRefused` (`internal/client`: both kinds of certificate refusal become
  `Unavailable` with one message, other errors and a local core's are left alone).

Pack credential routes (mode 2's routes, section 8's mode 2 table; the format
is in pack-format.md section 2, the files in data-model.md section 22):

- **One of several sets** (`connection.credential.one_of`). gcx takes `GRAFANA_USER` and
  `GRAFANA_PASSWORD` or `GRAFANA_TOKEN`; a pack may also give its sets as variable patterns
  (a format feature; no shipped pack uses `variable_patterns`: for example
  `DEMO_<NAME>_USERNAME` and `DEMO_<NAME>_PASSWORD`, or `DEMO_<NAME>_API_KEY`, per instance). `pack.OneOfProblem` decides, by name only: one
  set, whole, nothing else. It runs in both modes when a connection names a reference
  (`checkConnectionCredential`, `checkContainerCredential`: 422 `credential_not_applicable`;
  `credential_required` for a new connection with none) and when the backend starts
  (`credentialsFor`, before any secret is read: exit 123 for a CLI, the server not started for
  MCP). A reference's variables never change after it is made, so the connection checks are
  the "reference written" checks. One set covers the whole reference: a pack with per-instance
  patterns cannot mix a password for one instance with a key for another, and a connection
  with no login at all is refused.
- **twg** declares `secret_env: TWG_TOKEN` with `optional_env: [TWG_USER]`, so the pack's
  `not_in_container` refusal no longer applies; mode 1 is unchanged (host login; the
  core's own `TWG_TOKEN` never passes, it is under `never`). In practice twg also needs a site before any command (below).
- **sf's login import** (`isolated.import`, `internal/core/loginimport.go`). In docker mode,
  `runEnv` reads the reference's `SFDX_AUTH_URL` like any isolated secret, takes it out of the
  run's environment, and `ensureImported` runs the pack's program (its entry script first, if
  the pin is the host's) with `org login sfdx-url --sfdx-url-stdin -`, the run's environment
  and the connection's home, and the URL plus a line break on standard input
  (`runner.Spec.Stdin`, the only standard input the runner ever gives). One import per
  connection at a time (a lock per connection id, whose wait ends with the caller's
  context); the run that imports already holds a slot of the pack's concurrency limit, so the
  import is counted under it. On success it writes
  `connections/<id>/import.stamp` (a hash of the reference's id, provider, locator, variables,
  `rotated_at`, the env file's stamp, the pack and the arguments: no secret) and logs
  `sf: imported the login of connection <name> from credential reference <id>`; the next run
  with the same stamp skips it, a secret set again or a changed env file imports again. A
  failure (start, time limit, overflow, non-zero exit) is logged and refuses the run (exit 123)
  with sf's standard error tail masked (`secretPieces`: the URL and each part of it of eight
  characters or more, then `redact.Value`), writes no stamp, and is retried on the next run.
  The pack also sets `SF_USE_GENERIC_UNIX_KEYCHAIN=true` through `isolated.set` (docker mode
  only). No alias is set: commands name the org by username, which is how sf files the
  imported login. `SF_ACCESS_TOKEN` and `SFDX_AUTH_URL` are under `never`.
- **Per-connection folders.** `connectionDir` makes `connections/<id>/home` and
  `connections/<id>/tmp` (0700); `isolationEnv` sets `TMPDIR`, `TEMP` and `TMP` to the latter
  (CLI runs and MCP servers), adds `isolated.set`, and makes `environment.isolated_config`
  hold in `isolated_config_file` (`writeIsolatedConfig`: yaml.v3 nodes, other keys kept,
  written only on a change, a file that is not a mapping refuses the run), one writer per
  connection at a time. `state.WriteFileAtomic` now gives each write a temporary file of its
  own (`os.CreateTemp`), so two writers of one file never clash.
- **Probing at start**. The database is opened before the packs are
  resolved; a CLI pack is version-probed at start only when a connection of any tenant names
  it (read through each tenant's handle), an older `config.yaml` connection names it, or it
  has more than one grammar. Another pack's program is found and checked (wrapper, shell,
  `PATH` programs) but not run: `unprobed` in the pack's probe view, its `host` rows left as they are,
  and `core.log` says so. What a probe found (version, grammar, verified, host row, unprobed)
  is one immutable `probeView` behind an `atomic.Pointer`: requests read it once per
  decision, and a late probe builds the new view aside and stores it whole after its row is
  recorded, so no reader sees a version without its grammar or row. `probeLate` reads the version and mirrors the host row once, when
  `POST .../connections` names the pack (the admin API's `ProbeBackend`, before its
  transaction) or, defensively, before a run on a host pin. The smaller change was chosen over
  a fully lazy probe: packs in use are probed as the core starts, so their first command
  usually does not wait (see the next point for how they are probed).
- **Start probes run in the background** (replaces "start waits
  for every probe"). A slow CLI's cold-start probe can exceed the limit and delay the first command. `New` now only resolves every pack (program, wrapper, `PATH` programs, the
  grammar chosen with no version) and marks the packs it would have probed (a connection of
  any tenant names it, or it has several grammars) `pending` (`packState.pending`), with
  `unprobed` views; the mirror leaves their `host` rows as they are, and `moveUnknownPins`
  at start skips them. As `New` returns, `startProbes` runs `probeStart` for each pending
  pack in the background, at most `startProbeWorkers` (4) at once, so the core listens and
  answers (status, other packs' commands) at once whatever a CLI's cold start costs; `core.log`
  says "its version is read in the background", then "read at start, in the background" or
  "version unknown (...)". Only a pack an older `config.yaml`'s connection names is still
  probed inside `New`, for its one-time import's pin, and that probe is capped at the
  default limit (15 s) whatever the pack's own (sf's 60 s), because the client gives a new
  core 20 s to answer. **How a request waits:** every probe of a pack runs under the pack's
  `probeMu`, and `probeStart` runs only while the pack is still pending, so a request that
  needs the version takes the lock: it waits for the probe that runs (bounded by the probe's
  limit), or, when no worker has started it yet (the bound is full), runs that same start
  probe itself; either way the start probe runs once. The requests that need the version
  are: a command (`decide` calls `versionBeforeCall` **before it reads the caller's
  connection**, when the pack's start probe is pending or its one re-read of a failed probe
  is not spent, so a pin on `unknown` that the probe moves is decided on the moved pin, not
  refused for the old one; a run on a host pin of a pack nobody used at start is still read
  by `backendFor` → `probeLate`), a connection write and onboarding (`probeNow`), the
  integrations list behind `tg admin pack list` (admin `AwaitVersions` → `awaitVersions`,
  which waits for the start workers, `probesDone`, and so keeps their bound and never probes
  a pack nobody uses), and help, the catalog and describe for a pack with several grammars
  and no pin (`grammarNow`: the version picks the grammar; the loader still takes one grammar
  per pack, so this waits for nothing yet). A request for another pack never touches this
  pack's lock, and help, the catalog and describe for a pinned connection or a one-grammar
  pack need no version. The earlier probe rules stay: a failed start probe is `unknown` and never
  pinned, and the first command reads it again once (a command that waited for a start probe
  that failed takes that one re-read at once). After every probe, read or failed,
  `moveUnknownPins` runs, as it did at start: with the host's version unknown, a pin can
  still move to the pack's one verified installed tool store version. Every probe, a
  request's too, runs under the core's `probeCtx` (not the request's context) inside
  `trackProbe` (a read lock on `probeRun`, taken inside the pack's probe lock); `Close`
  cancels `probeCtx`, takes `probeRun` for writing to wait for them (a probe stopped then
  records nothing), and waits for the start workers, before the work folder and the database
  go. Nothing shows "reading" while a probe runs: `tg status` and `tg core status` show no
  pack, and the pack list waits instead; only `core.log` says it. `Core.probeWaiters` counts
  the requests parked waiting for a version: a test hook, so a test sees a request is parked
  before it releases a held probe. Tests: the test env waits for the start probes
  (`probesDone`) unless `env.background` is set; `TestStartProbesRunInTheBackground` (a held
  probe: health, another pack's command and help answer, the pack's command and the pack list
  are seen parked, then run on and show the one probe's version),
  `TestUnknownPinMovesBeforeTheFirstCommand`, `TestOnboardingWaitsForTheStartProbe`,
  `TestGrammarNowWaitsForAPendingVersion` (in-memory packs), `TestFailedBackgroundProbeNeverPins`,
  `TestFailedProbeMovesUnknownPinToStoreVersion`, `TestPackProbeLimitIsHonoured`; all assert
  on order and state, never on durations. A probe a test holds and then releases, which must
  then succeed, is held at `Options.ProbeHook` (test-only, nil in production): the core calls it with the pack and the probe's limit under the pack's probe
  lock, before the program starts and before the limit counts, and a test's `probeGate`
  blocks there until the test opens it (or the core closes), so no hold eats into the limit
  however loaded the machine is; the gate also records each probe's limit, which is how
  `TestStartProbesRunInTheBackground` shows the pack's own limit ran (another pack's probe
  on the core's default). Before, that test gave the core a 300 ms default, and the other
  pack's probe, which must succeed, failed under load ("version probe timed out after
  300ms"). A probe that must fail is still held by the fake (`FAKEBK_PROBE_HOLD`) under a
  short limit.
- **A pack's own probe limit**. `executable.version.probe_seconds` (0, the
  default 15 s, or 1 to 120) bounds the pack's version probe (`runner.Probe` takes the limit;
  the core's context gives the runner 5 s more, `probeGrace`); sf sets 60. Since start no
  longer waits for probes, a longer limit only bounds how long the first request that needs
  the version may wait. `Options.ProbeTimeout` (tests) replaces only the default; a pack's
  own limit wins.
- **A failed probe is never a pin**. A probe that times out
  (the pack's limit, `probe_seconds` or 15 s; earlier, the core's 20 s and
  `runner.Probe`'s fixed 15 s) or finds no version leaves
  `probeErr` in the view and the version `admin.UnknownVersion` (`unknown`), recorded as a
  host row as before. `applyConnection` refuses to pin a row whose version is `unknown`,
  defaulted or named (422 `backend_version_required`, "could not be read"). Creating or
  onboarding a connection, and an update that names `backend_version_id`, read a failed
  probe again first (`probeNow`, every time: a person waits). After a failed probe at start
  the first command for the pack reads it again **once** (`probeLate`, from
  `versionBeforeCall`, before the caller's pin is read; `packState.retried`),
  so a broken CLI never makes every command wait for the limit; a second failure refuses
  (exit 123) naming the probe's error until a connection is written or the core restarts.
  A command never waits behind another probe of a failed version (an administrator's that
  hangs): with its retry spent, or the probe lock held, it goes on with the view it has
  (only a version never read is waited for). A connection write runs at most one probe: when
  reading PATH again found the CLI, that read its version, and no second probe follows.
  **Choice for the cold start**: the one lazy re-read stays, and a
  slow CLI's pack now also gets a longer first probe (`probe_seconds`). That was not possible
  while start waited for every probe, because the client waits 20 s for a new core to answer
  (`client.StartTimeout`) and a longer first probe would have turned a slow CLI into a core
  that "did not answer"; with the probes in the background (above) start no longer waits.
  The first slow run (an antivirus scan of a new executable, node loading a CLI's files from a cold disk)
  still warms the program, so a re-read is fast. A connection already
  pinned to an `unknown` row moves, at start (after the mirror and the legacy import; for a
  pack whose start probe is pending, once that probe has run) and after every later probe
  (also one that failed), to the pack's installed version that a grammar covers
  exactly, only when there is exactly one (`moveUnknownPins`: `connection.update` audited by
  the core's own person, and a `core.log` line); otherwise it stays.
  `TestUnknownProbeIsNeverPinned` uses the fake's `FAKEBK_PROBE_HOLD` (no answer while a
  file the test creates exists, so a held probe fails however fast the fake starts; every
  probe meant to succeed has the default limit), `Options.ProbeTimeout`, and checks only the
  core's own state and log.
- **Reading PATH again**. The core keeps the `PATH` it started with, so
  a CLI installed since stayed "not found" until a restart. The host program's resolution
  (program, entry script, `environment.path` folders, `exeErr`) is now part of the immutable
  probe view, so it can be replaced while requests read it. When a CLI pack's program or an
  `environment.path` program was not found (`pathMiss`), `pathAgain` reads `PATH` again
  for a request that would otherwise be refused (a connection written through the admin
  API or onboarding, a command on a host pin), at most once per 30 s per pack
  (`pathReadEvery`; a request inside it is refused with no read and no log line, so an agent
  retrying in a loop neither floods `core.log` nor waits on slow folders); it takes the
  probe lock only when something is missing: on Windows the registry's machine and user
  `Path` values, expanded (`systemPath`, read only); on Linux the core's own environment.
  It logs the read and its outcome; found, the pack's view is replaced (version unread, so
  `probeLate` reads and mirrors it next); not found, the start view stays. The PATH read is
  used only to find programs (absolute folders only): backends still get no `PATH` beyond
  the `environment.path` folders. A production core reads the registry; production code
  does not import `testing`. The test binaries call `core.UseProcessPath()` first in their
  `TestMain` (internal/core's, and cmd/tg's before it acts as `tg`, so a core started as a
  child `tg serve` is covered too): every core they create without `Options.PathSource`
  then reads its own `PATH`, never the registry, so no test can find and probe a backend
  installed on the machine; `Options.PathSource` lets a test supply one
  (`TestPathReadAgain`, which also covers a CLI found with another version than the pin,
  refused naming both, and `TestPathReadAgainFindsEnvironmentPath`: an `environment.path`
  program found only there puts exactly its folder on the backend's `PATH`). MCP packs and
  the tool store's `storeErr` are not read again.
- **Describing a command with no environment**. Allow rules are per
  environment and an environment's rules apply through its connection, so
  `GET /me/catalog/{pack}/{path}` with no `environment` is `command_not_allowed` for such a
  command. When the pack has environments and the read named none, the core resolves the
  caller once per active environment of the tenant (as a read with that `--env` would be)
  and, when the command is allowed in some, the message says so: "allowed with --env dev,
  uat". The code stays `command_not_allowed` (`TestDescribeNamesTheEnvironments`).
- **A missing target names the whitelisted ones** (every pack,
  not only sf). When a command the caller may use is refused because its required primary
  target is missing (`target_missing`; the parser marks it `Refusal.PrimaryMissing`, never
  serialised), the refusal adds a line naming the targets of that kind the caller could
  give: "give -o (--target-org), one of the org targets your whitelist allows in environment
  uat: a@example.test, b@example.test", the first 10 then "and N more" (`cappedList`, shared
  with the routing denial's hosts). The whitelist is known there: the call's compiled layers
  (`cl.layers`). Listed are only the **tenant** policy's entries that apply to the caller (the
  tenant layer, and the profile layer for a profile of the tenant, as `GET /me/policy` shows
  them), of the pack and kind, primary, in the request's environment (no environment, or
  the connection's), each kept only when every layer's whitelist covers it
  (`policy.WhitelistCovers`): the platform's ceiling and a platform profile's entries can
  only remove a pattern, never add or show one. Under a scope token the patterns are
  narrowed to the scope's own target patterns, a wider entry shown as the scope's pattern,
  so a scope learns nothing beyond what it may use. Nothing is listed for a command the
  caller may not use, for a secondary target (a Jira project), or when no entry remains
  (`TestTargetMissingNamesWhitelistedTargets`).
- **Removing by value**. Rule and entry ids are minted per policy
  version, so ids listed before a change name nothing after it. `tg admin whitelist remove`
  and `tg admin policy rule remove` also take the flags `add` takes: the client reads the
  current version and removes the one row that matches exactly (a flag left out matches only
  a row without it; a rule's constraints and limits are not compared), by its id, through
  the same route. None is `entry_not_found`, several `ambiguous_match` with their ids (both
  client-side, exit 1). No API change (`TestE2ERemoveByValue`).
- **The tool store's contract.** `POST /platform/tools/sync` documents `501 not_available`;
  `ToolsSyncResult.platform` is the same enum as `ToolEntry.platform`; `BackendVersion` gains
  `status_reason`; a dry run lists every retired store version of the loaded packs, those
  already retired and, with `pending: true` (a new field of `RetiredTool`), those the next
  sync will retire. On a platform a lock file cannot name (anything but `windows-amd64` and
  `linux-amd64`) the route answers `409 platform_not_supported`, dry run included, so the
  answer's `platform` is always in the enum. The
  Tool store page reads its retired list from the dry run alone, and the integrations page
  shows a failed version's reason.
- **Connection output**. `tg admin connection add`, `show`, `update`,
  `disable` and `list` print the environment's name, read once from the tenant's
  environments (the first item of `GET .../integrations`); `--json` keeps the id.
- **Tests:** `TestDockerTwgToken`, `TestOneOfCredentialSets`, `TestSfLoginImport`,
  `TestDockerIsolatedConfigAndTemp`, `TestDockerParallelFirstRuns`, `TestUnusedPackIsNotProbed`,
  `TestLateProbeWhileServing`, `TestStoreLockChanges` (the dry run's retired list and
  `status_reason`), `TestStoreOtherPlatform` (`internal/core`); `TestWriteFileAtomicConcurrent`
  (`internal/state`); `TestOneOfProblem`,
  `TestM7bPackFields` (`internal/pack`); `TestConnectionOutputNamesTheEnvironment`
  (`cmd/tg`); the Tool store and integrations tests in `ui/src/pages/tools.test.tsx`. Not
  run: any real backend, Linux, or a container; the import's `-` for standard input is read
  from oclif's convention, not from a run.

The image (mode 2's image and compose file, decisions D69 and D70; `docker/`, with its
steps in `docker/README.md` and guide.md, "Local Docker mode"):

- **Built locally only.** No registry; nothing is pushed. Every base image is pinned by
  digest (`debian:13-slim`, `node:24.23.0-trixie-slim`, `golang:1.27.4-trixie`,
  `eclipse-temurin:21.0.13.1_2-jre-noble`), every package by version or lock file
  (`ca-certificates` and, in a build stage, `unzip` by Debian version; pnpm 10.12.1 and
  `ui/pnpm-lock.yaml`; `go.sum`; sf 2.126.4 with its own shrinkwrap;
  rd 2.2.1 by the sha256 of the vendor's archive). Downloads go to the
  public registries only: the npm registry is named in the Dockerfile, and a build machine behind TLS inspection passes the network's CA as a
  BuildKit secret (`build_ca`), never a layer. The Go build runs with `GOPROXY=off` after
  `go mod download`.
- **Stages.** The UI (`VITE_API_MODE=http`, `pnpm install --frozen-lockfile`); `tg`
  (`CGO_ENABLED=0 go build -trimpath -tags tgui`, the UI embedded); sf
  (`npm install --global --ignore-scripts`); rd (the release zip, `ADD --checksum`). The
  final image is `debian:13-slim` with `ca-certificates`, the `node` program, the Temurin
  JRE at `/opt/java/openjdk`, sf at `/usr/local/lib/node_modules/@salesforce/cli` with
  `/usr/local/bin/sf` linked to its `run.js` (which starts through `#!/usr/bin/env -S node
  --no-deprecation`), rd at `/opt/rd` (its `bin/rd` on `PATH` says where it is; it is never
  run), the packs at
  `/opt/tg/packs` and `docker/tools.lock.yaml` at `/opt/tg/tools.lock.yaml`.
  `examples/config.docker.yaml` names them (`runtimes.java`,
  `tools.lock_file`). glab, gcx and twg come only from the lock file: versions 1.115.0,
  1.9.1 and 1.4.6, the ones their grammars were written from, with the vendors' release URLs
  and the sha256 values of the vendors' own checksum files.
- **Runtime.** uid and gid 10001 (build arguments `TG_UID`, `TG_GID`), `HOME=/home/tg`,
  `TG_HOME=/var/lib/tg` on the named volume, `docker.client_dir=/tg-client` the only
  writable bind mount, env files read-only at `/run/tg-env`, `config.yaml` mounted read-only
  at `$TG_HOME/config.yaml`. Compose: `read_only`, tmpfs `/tmp` and `/home/tg` (mode 1777:
  a tmpfs otherwise takes the image folder's 0700 with root as owner), `cap_drop: [ALL]`,
  `no-new-privileges`, `init: true` (an init as process 1 reaps what a backend leaves
  behind), `restart: unless-stopped`, `127.0.0.1:8443:8443`. The core's own home must be
  writable because a version probe runs with the core's `HOME` (`backendEnv` takes it from
  the base list) and sf writes `~/.sf` even for `--version`; the entrypoint refuses to start
  when it is not. Connections still run in their own homes on the volume.
- **The mounted CA** (D70 point 4). At build time `/etc/ssl/certs/ca-certificates.crt` and
  the JRE's `lib/security/cacerts` become links into `/tmp/tg-trust`, and the image's own
  files move to `/opt/tg/trust`. At every start the entrypoint (`docker/entrypoint.sh`, as
  the container's user) copies both into `/tmp/tg-trust`, splits every PEM certificate in
  `/run/tg-ca/*.pem` and `*.crt` (line endings made LF), appends each to the bundle and
  imports each into the truststore with `keytool -importcert`, makes the folder read-only
  and runs `tg serve`. Go (`tg`, glab, gcx) and Node (sf, with
  `NODE_USE_SYSTEM_CA`) read the bundle; Java reads its default truststore, so rd needs no
  JVM switch (D61). With nothing mounted the image's own files are used unchanged. A file
  with no certificate, or one keytool refuses, stops the container. `compose.ca.yaml` adds
  the mount (`TG_CA_DIR`).
- **Healthcheck.** A TLS handshake to `127.0.0.1:8443` from `node`, trusting only
  `/tg-client/core.crt` (the name is not checked, so it holds whatever `docker.names` are),
  ended cleanly. It sends no token. Chosen over a bare TCP connect, which makes the core log
  "TLS handshake error ... EOF" at every check, and over `tg core status`, which needs the
  token and a client state folder.
- **The ignore file** is `docker/Dockerfile.dockerignore` (BuildKit reads `<Dockerfile>.dockerignore`
  beside the Dockerfile when the context is the repository root): everything is left out,
  then `go.mod`, `go.sum`, `cmd/`, `internal/`, `packs/`, `ui/` (without `node_modules`,
  `dist` and `.npmrc`) and the two `docker/` files the image copies are let back in. Env
  files, and any `config.yaml`, `.npmrc` and `secrets/` folder, are left out
  wherever they are (`**/` patterns), so a stray one in a copied folder never reaches a build
  layer; `TestDockerBuildContext` (cmd/tg) checks the patterns and the files a COPY would
  bring in from the working tree.
- **Verified:** the build, a compose start and a CA mount. Not checked: a backend command
  against a real system, a Linux host and the `TG_UID` build.

Fixes from verification in mode 2:

- **The default pin**. A connection written with no
  `backend_version_id` pins the installed host version, as before, when the core has its own
  copy of the backend (a CLI on `PATH`, an MCP server `mcp_servers` names). When it has
  none (a container has no glab, gcx or twg), it pins the newest installed tool store
  version the pack's grammar accepts (`admin.DefaultVersion`, versions compared by
  `pack.CompareVersions`); an installed store row is always one of the core's own platform,
  since the store is mirrored for that platform at every start and after every sync. The
  same rule in both modes; no setting. An explicit version still wins. With neither, `422
  backend_version_required` says the core (or its container) has no host copy and the store
  has no installed version, and names `tg tools sync`. `tg admin connection add` with no
  `--backend-version` prints `picked: <pack> <version> from the tool store ...` (or `..., the
  core's host copy`), read from the integrations view: the contract is unchanged but for
  descriptions.
- **The start log**. For a pack the core has no copy of, the line is written after
  the store is mirrored: `pack <id>: served from the tool store: <id> <versions>` (the
  installed store versions connections pin, and the default above) when the store serves it,
  else the old line (`... was not found on PATH when the core started`, or the missing
  `mcp_servers` entry) (`logStoreServed`).
- **No connection in docker mode for a pack a container cannot run**. The exit 123
  message says the tenant has no connection and a core in a container cannot have one, with
  the pack's `not_in_container` reason (plus "use a local core (mode 1)" when the reason is
  the generic one), instead of suggesting `tg admin connection add`, which is refused.
- **Known behaviour, left as it is:** an MCP server's error reported inside a successful
  answer is exit 0, and the agent
  reads the body; an sf login import and an MCP server's start are counted in the
  first command's `gateway_ms`, not `backend_ms`.
- **Tests:** `TestDefaultPinFromToolStore`, `TestDockerDefaultPinFromToolStore`,
  `TestDockerNoConnectionForRefusedPack` (`internal/core`), `TestCompareVersions`
  (`internal/pack`), `TestConnectionAddSaysWhichVersionItPicked` (`cmd/tg`).

The twg pack in docker mode (twg 1.4.6):

- **What twg needs.** twg refuses every site command without `TWG_SITE` or a saved
  default site (`TWG_DEFAULT_SITE_REQUIRED`, even with `--site`), and has no
  non-interactive login. With `TWG_SITE` and a **TWG app token** in `TWG_TOKEN`, no
  `TWG_USER` and an empty config folder, twg sends the token as Bearer (`TWG_USER` unset),
  fetches the cloud id from the site itself and caches it in its config folder, so no login
  import and no seeded `auth.conf` are needed. Other token types are not covered here.
- **The site comes from the connection.** The twg pack sets `connection.host: {env:
  TWG_SITE, target: site}`: the gateway sets `TWG_SITE` to the connection's host (still
  under `never`, so never from `set`, `pass`, the core's environment or the credential
  reference), and `--site` stays required. `TWG_DOMAIN`, twg's fallback for the site
  (`TWG_SITE ?? TWG_DOMAIN` in its code), joins `never`. The value of every pack's host
  variable is now the connection's host in lower case (`upstreamValue`; host names are
  case-insensitive and `--site` is always lower case), for MCP servers too; a scheme is
  kept as it was. A twg connection host with a port passes the admin API's host check but
  matches no `--site`, so every command is denied: the guide says host name only. `connection.host.target` is a new pack field
  (pack-format.md section 2): it names the primary target kind the connection's host is, and
  a command whose target of that kind is not the host (compared without regard to case) is
  denied after policy and the whitelist allowed it (exit 121, decision source `gateway`,
  reason `connection_host: ...`; `hostTargetMismatch` in `internal/core/exec.go`), in the
  simulator too. A tenant has one active twg connection (sites have no environments), so it
  cannot be routed to another: twg reaches one site per tenant, the connection's. A site
  outside the whitelist is still denied by the whitelist first, so the message naming the
  connection's host is shown only for a whitelisted site. (Changed by host-target routing: a tenant may now have a twg connection per site, and with more than one the
  command's `--site` picks it before the whitelist is looked at; with one, all of this
  holds as written.)
- **Mode 1.** The format has no host variable for docker mode only, so `TWG_SITE` and the
  site check apply in local mode too. With the developer's own twg login `TWG_SITE` is
  expected to be harmless (it is the site twg would use anyway);
  a mode 1 tenant whose twg connection's host is not the site it uses must set the host to
  that site.
- **Telemetry**. `environment.set` adds `DO_NOT_TRACK: "1"` (no
  command telemetry spool), `TWG_BACKGROUND_UPDATE_CHECK: "0"` and
  `TWG_DISABLE_3P_DATA_TELEMETRY: "1"` (from twg's code, effect unverified), in every mode.
  `TWG_TOKEN_MODE`, removed in twg 1.4.6 and an error when set, joins `never`.
- **The token**. One TWG app token covers Jira and Confluence, so one connection per
  tenant is enough. Its scopes are all, write included: read-only for twg rests on the gateway's grammar and policy,
  unlike glab's `read_api` token. Which token type to use is a deployment's choice (threat model, C13).
- **Review state.** pack.yaml changed, so the twg pack's content hash moves; no grammar
  entry changed, so no command's `schema_hash` moves and no twg command goes back to review.
- **Tests:** `TestDockerTwgSiteFromConnection`, `TestTwgSiteIsConnectionHost`
  (`internal/core`), `TestConnectionHostTarget` (`internal/pack`), and the twg pack's site
  cases (`packs/twg/tests/commands.yaml`).

The onboarding data in packs (decision D71: guided onboarding, one core
operation per pack and environment with `tg connect` and the admin UI's "Add connection"
page on top) is data and loader checks only: no API, CLI or UI, and
nothing runs.

- **The block.** `onboarding` in `pack.yaml` (pack-format.md section 12): credential help
  per mode (`local`, `docker`) with an optional https link that may hold `<host>`; a prompt
  per credential variable, with labels for `one_of` sets; an optional host import (a fixed
  read of the pack's own program, which the client may run on the person's machine with
  their confirmation, and JSON paths to the secret and to non-secret answers); one verify
  read; per target kind the read that lists whitelist choices (offered, never preselected);
  and the reads to review and enable. Checked by the loader (`internal/pack/onboarding.go`),
  so `tg packs check` and every core start refuse a pack whose block is wrong.
- **Derived, not repeated.** Which variables a mode asks for follows from
  `connection.credential` (`Pack.CredentialTakes`): the same in both modes for a pack with
  credential variables; nothing in local mode and the isolated route's secret in docker
  mode for one without. The target of the verify and list reads is filled by the core from
  the connection's host (`connection.host.target`) or the person's first whitelist pick,
  through the command's first target source (`Command.RequiredTargetKind`). The one tenant
  allow rule has the same shape for every pack, so the block holds none.
- **Every shipped pack then carried a block.** glab: a `read_api` token in docker mode, verify `mr
  list`. gcx: basic auth or a service-account token (a choice) in both modes, verify and
  datasource choices from `datasources list`. twg: a TWG app token from twg's own link in
  docker mode, verify `jira workitem search` on the connection's site. sf: an SFDX auth URL
  in docker mode, with a host import from `sf org display --verbose --json`, verify `sobject
  list`. rd: an API token, project choices from `projects list`. m365:
  local mode only (no docker help, which the loader refuses for a pack with
  `container.refused`), team and channel choices.
- **Review state.** Only `pack.yaml` changed: the packs' content hashes move, no grammar
  entry does, so no command goes back to review.
- **Tests:** `TestShippedOnboarding`, `TestOnboardingRefused` (a write or credential-printing
  verify, a shell or another program in the host import, an unknown placeholder, an http
  link, a variable the pack does not take, and the other checks), `TestOnboardingAccepted`
  (`internal/pack`).

The core onboarding API (decisions D71, D72 and D73; the CLI wizard `tg
connect` and the admin UI's "Add connection" page are both built on this contract):

- **Routes**, under `/tenants/{tenant_id}/onboarding` (`internal/admin/onboarding.go`): `plan`,
  `apply`, `rotate`, `targets`, `verify` (POST, tenant administrators) and `GET` the status
  (tenant members). A scope token is refused on all of them through the route table. plan and
  targets take no reason (plan writes nothing; a listing is a read, as exec is), verify an
  optional one (D54's rule; `verified with onboarding` without one), apply and rotate a
  required one. No onboarding body ever holds a secret: secrets go only through `PUT
  .../credentials/{id}/secrets/{variable}`, which gains an optional person-entered
  `expires_at` (D72, never read from the secret).
- **One path per step.** The admin handlers' bodies became helpers that run inside the
  caller's transaction, and apply calls the same ones: `newCredentialRef` and
  `insertCredentialRef` (credentials), `insertConnection` (connections), `reviewCommand`
  (command review), `switchCommand` (enable), `writePolicyVersion` with `sameRule` and `sameEntry`
  (rule and whitelist). So onboarding checks exactly what the routes check and writes the same
  events.
- **apply's steps**, each found by its natural key first and reported `exists` when done: (1)
  the credential reference and the connection, in one transaction (the tenant's active
  connection for the pack and environment, else a new reference and connection; a reference
  that supplies another one_of set, provider or variables than asked is refused `409
  choice_differs`, D72; a host other than the existing connection's is refused `422
  host_differs` and nothing is written, since moving a connection would carry its secret and
  whitelist entries to another server: a person moves it deliberately with `tg admin
  connection update <name> --host ...`); (2) review of the default reads
  that are new or changed, only by a platform administrator, anyone else `blocked:
  needs_platform_admin` (D72: no queue); (3) enable every reviewed chosen read, free-form
  reads included (D73), refused as the route refuses a non-read, a credential-printing or a
  new or changed command; (4) the one tenant allow rule `allow <pack> "*"` in the
  connection's environment with no constraints or limits (D72), and the whitelist picks,
  checked as the whitelist route checks them (no bare `*` for a primary kind), in one policy
  version, none when nothing is new. A pack with environments is onboarded in one: without
  `environment`, apply is refused `422 environment_required` and plan shows the connection,
  rule and whitelist steps `needs_input`, so no environment-less rule or entry (which would
  hold in every environment, prod included) is ever written. `blocked` and `needs_input` do not stop a run; the first
  `failed` step does, the later ones are `skipped`, and a rerun re-evaluates from the start.
  The answer is 200 once a step ran, with each step's state and code.
- **Default reads are checked before anything else (D96).** Plan, apply, verify,
  rotate and the target listing check every default read of the pack's block against every grammar of
  the pack while resolving the request, before anything is read or written: a read that is
  missing is `409 command_not_found`, one that is not a read, prints a credential or reads the
  caller's working folder `409 operation_not_available` (`safeOnboardingRead`), so such a
  block fails the whole run and no step runs (no connection, no review, no enable). The
  loader already refuses such a block; this does not rely on it. Rejected: refusing in
  the review step only (the connection would be written first), and the loader as the only
  control (`TestOnboardingRunsReadsOnly`).
- **Providers and modes** (D72). A new reference is `volume_store` in docker mode and
  `os_store` in local mode where the machine has a store the gateway can use (Windows;
  `core.osStoreOffered`) and `config.yaml` does not switch it off (`credentials.offer_os_store:
  false`, "Onboarding follow-ups" below), and `env_file` in either only when `config.yaml` lists
  `credentials.env_file_dirs`. A pack that needs secrets on a local Linux core without
  `env_file_dirs` is `available: false`, with the set-up step. A pack a container cannot run
  (m365) is `available: false` in docker mode with its `container.refused` reason. In local
  mode a CLI pack without credential variables takes the host provider (`not_needed`).
- **verify and targets** (`internal/core/onboard.go`, `runOnboardingRead`) build the command
  line from the pack's block (the command's words, its fixed arguments, then the target
  through the command's first flag or argument source: the request's `target`, else the
  connection's host when its kind is `connection.host.target`, else the first exact whitelist
  pattern of the kind; with none, `needs_targets` and nothing runs) and run it through
  `decide` then `run` as the person, as the simulator decides, never from the read cache. A
  read that is not a read or prints a credential is refused before decide, and decide denies
  it again. The execution row is written as exec writes it, in a token-less session of client
  kind `onboarding` (D72). verify answers the decision, its source, the exit code, timings and
  the gateway's messages, sets the connection's health (`healthy`, `failing`) when the backend
  ran, and writes `onboarding.verify`; a refusal by policy, the whitelist, a command setting
  or the gateway is `configuration_gap`. targets keeps only the value and label pairs at the
  pack's JSON paths (values of one line and at most 200 characters, never cut; labels cut to
  200; at most 500, `truncated`); the output itself never leaves the core.
- **rotate** resolves the reference from the pack and environment, refuses the host provider
  (`nothing_to_rotate`) and env files (`env_file_reference`), names the variables to set and
  writes `onboarding.rotate`. **status** works out, per connection, `not_started`,
  `secret_missing`, `needs_review`, `incomplete`, `needs_targets`, `not_verified`,
  `verify_failed` or `connected`, with the expiry (`expiring` within 14 days) or the secret's
  age.
- **Host import** stays client-side. The core's entry-script resolution and its shell
  check moved unchanged into `internal/hostexec` (`EntryScript`, `ShellWrapper`,
  `FirstLine`), so the client starts sf's `org display` as the core would; plan returns the
  executable data the client needs (the client loads no packs, D72).
- **Not built here:** replacing a reference after a changed one_of choice (refused instead),
  a review queue, the TTY rule, the client's env-file mapping and host import, the UI
  page. A session token can already call every admin route (`internal/core/auth.go`);
  onboarding adds no boundary there.
- **Tests:** `TestOnboardingLocalFlow`, `TestOnboardingTenantAdminCannotReview`,
  `TestOnboardingPartialFailureAndRerun`, `TestOnboardingReadsThroughDecide`,
  `TestOnboardingTargetCaps`, `TestOnboardingDockerUnavailableForM365`,
  `TestOnboardingChoiceDiffers`, `TestOnboardingLinuxLocalWithoutEnvFiles`,
  `TestOnboardingDockerExpiryAndRotate`, `TestOnboardingRotateHostLogin`,
  `TestOnboardingVerifyReason`, `TestOnboardingShippedPacksInDocker`,
  `TestOnboardingSecretsAppearNowhere` (`internal/core`), and the route-table, scope, reason
  and contract tests, which cover the new routes.

`tg connect` (decisions D71 and D72; `cmd/tg/connect.go`,
`connect_hostimport.go`, `connect_config.go`; the guide's "Connect a backend"). A client of
the onboarding API only: it adds no route, field or rule in the core. `connect` joins the
command words a pack may not take (`pack.Reserved`).

- **The run.** plan; the questions a new connection needs (host, one_of set, provider when
  more than one is offered, an env file for `env_file`, instance names for a set of variable
  patterns); apply without picks; the secrets apply names (`secrets_needed`); plan again; the
  picks; apply with the picks (and `host_import_used`) only when there are picks or a host
  import ran; verify; the status line. Exit 0 only when verify is `healthy`. A pack with
  environments is refused without `--env` before anything is asked (the plan's `rule` step
  is `needs_input` only then); `TG_ENV` is not read, so a shell's default never chooses the
  environment a rule is written for. The default reasons are `set up with tg connect`
  (apply and each secret) and `secret replaced with tg connect --rotate` (rotate and each
  secret it sets); `--reason` replaces them.
- **Terminal rule.** The wizard and `--rotate` need standard input and standard error to be
  terminals (`isTerminal` in `cmd/tg/secret_*.go`: the console-mode and termios calls
  `noEcho` uses; false on other platforms), checked before the client is made; `--plan` and
  `--status` need none. `TG_SCOPE` set refuses every form (121), as `tg ui`. Questions go to
  standard error and are read from one buffered reader on standard input, so a line typed
  ahead is not lost; a secret is read with echo off, at most 8192 bytes. No `--yes`, no
  secret flag, no secret from a pipe. The terminal check and the questions are injected
  (`connectDeps`) for tests: no pty is available.
- **Expiry.** Asked once per run before the first secret, for the reference: Enter takes
  today plus the plan's (or rotate's) `suggested_expiry_days`, else nothing is sent; `none`
  sends `""` (clears it). `--rotate` first shows the reference's current expiry, and Enter
  without a suggestion sends `""`, so an old (perhaps past) date never stays on the new
  secret.
- **Picks.** Per target kind in the plan's order, primary kinds first: the listing (targets)
  when the kind is listable, plus the host import's answer for the kind, numbered, none
  preselected; numbers and patterns mixed, a pattern checked with `policy.CheckTargetPattern`
  and a bare `*` refused for a primary kind before the API checks it again. A secondary kind
  is offered per exact parent value whitelisted or picked in the run (`parent_target`); its
  listing for a parent picked in the same run is refused by the whitelist until the second
  apply, so it falls back to typed patterns. A kind that is the connection's host (twg's
  site) is skipped. Listed values and labels, step details, help text and the gateway's
  messages are printed with control characters replaced.
- **Host import** (threat model C14). **The client decides what runs, not the plan**
  (tightening D72): a compiled-in allow list
  (`hostImportForms` in `cmd/tg/connect_hostimport.go`) holds the one host import the
  client runs today, sf's: pack `sf`, program `sf.cmd` (Windows, with node and sf's own
  entry script `node_modules/@salesforce/cli/bin/run.js` beside it) or `sf` (Linux),
  arguments exactly `org display --verbose --json --target-org <org>`, variable
  `SFDX_AUTH_URL`, value `result.sfdxAuthUrl`, answer `org: result.username`. The plan's
  `host_import` must equal that form in every part (program, entry script, arguments,
  variable, paths; no Java launch); anything else, and any pack without a form, is refused
  before anything is asked, naming the pack, and the person types the secret instead.
  `TestHostImportFormsMatchPacks` checks that the list equals the shipped packs' blocks.
  Regardless of the list, shells and general interpreters are refused by name (`cmd`,
  `powershell`, `pwsh`, `sh`, `bash`, `zsh`, `dash` and the other shells, `wscript`,
  `cscript`, `mshta`, `python`, `perl`, `ruby`, `java`, `node` and others, with any
  executable extension or version suffix), in the plan and again on the resolved program
  and the file a link resolves to; node passes only as the interpreter of sf's own entry
  script. A fixed argument may hold no white space, no control character (C0, C1) and no
  bidi control; exactly one argument is the `<kind>` placeholder, and the person's value
  must be one target segment (`policy.ValidTarget`, no `/`, at most 128). The program is
  resolved **once** (found on `PATH`, `hostexec.EntryScript`, `hostexec.ShellWrapper`, as
  the core does): the confirmation shows the command as the person knows it and the
  resolved program path with each argument quoted one by one (through `printable`), and
  exactly that path and list run on a `y` (Enter is no). It runs through `internal/runner`
  (an argument list, the null device for standard input, the person's home folder as
  working folder, a job object or process group stopped as a whole after 60 seconds,
  standard output and error together capped at 1 MiB). The environment is
  `runner.BaseEnv`, `PATH` (sf's `#!` line on Linux finds node through it; the plan does
  not carry the pack's `environment.path`), `NODE_USE_SYSTEM_CA`, `NODE_EXTRA_CA_CERTS`,
  `SSL_CERT_FILE`, `SSL_CERT_DIR`, the proxy variables, `NO_COLOR=1`, and the form's own
  settings (sf's `environment.set`, compiled in; "Onboarding follow-ups" below): no `TG_` variable,
  no `SF_` variable but those settings, no other `NODE_` variable. Standard error is dropped; a failure shows the exit code, the
  time limit, the cap or "not JSON" / "no text at <path>", never the output. The value must
  pass `credential.CheckSecret` and goes only to the secret route; an answer that is a
  valid target segment and not the secret itself is offered as a pick. **Residual:** the
  list trusts whatever `sf` (or the node beside `sf.cmd`) is first on the person's `PATH`,
  as the person's own shell would; a hostile core can still withhold the host import or
  send a plan the client refuses, but can no longer choose the program or its arguments.
  A new host import needs a new `tg` release.
- **Hidden reads and Ctrl-C.** While a secret is typed with echo off (`tg connect` and `tg
  admin credential set`), an interrupt (SIGINT, or CTRL_C_EVENT on Windows) restores the
  terminal, ends the line and exits 130 (`guardEcho`, `cmd/tg/secret_interrupt.go`);
  otherwise nothing changes.
- **`connect.yaml`** (`schema: tg-connect/v0`; in `state.Dir()`, or `TG_CONNECT_CONFIG`, which
  must then exist and be absolute): strict YAML (unknown fields refused), a regular file
  (`Lstat`: a link is refused) of at most 1 MiB, every mapping naming an `env_files` entry
  with an absolute path and a key. An env file is read with `credential.ReadEnvFile` with its
  own folder as the allowed one (so its real path must be where it is named), after the same
  `Lstat` check; only the mapped keys are read. One confirmation per env file names the file
  and each variable with its key, never a value. Never written. **Answers:** an environment's entry may also hold `choice` (an integer from 1, the
  login's number as the wizard lists `p.Choices`), `names` (a non-empty list of NAMEs,
  `secretVarRe`, none twice) and, in place of a variable's mapping, the string `skip`; a key
  is otherwise a variable name (`connectEnvEntry.UnmarshalYAML` decodes by hand, so a mapping
  with a field but `file` and `key`, a quoted or non-integer choice, or any other scalar is
  refused, as `KnownFields` would). Each answer comes from the environment's own entry, else
  `"*"`. `checkAnswers` checks them against the plan before anything is asked or applied: the
  choice within the plan's choices (none for a pack with one login), names only where the
  chosen login (or, with no choice given, some login) has a `<NAME>` pattern, skip only for a
  plan variable that is named and not required; `tg connect --all` runs it on every entry's
  plan before the first entry (`Nothing was run.`; an entry whose plan fails is left to its
  own run). They answer only a new connection's questions (`gatherInputs`): a skipped
  optional variable is not offered, a mapped one is given without the y question (read on
  the file's confirmation as any mapping).
- **`tg connect --log FILE`**: the run's standard output and standard error
  writers are wrapped (`teeWriter`, `cmd/tg/connect_log.go`) so every byte tg writes through
  them is also appended to the file (created 0600 if missing; a failed write is reported once
  and logging stops). The file is opened first and checked after: `f.Stat()` must be a
  regular file and `os.SameFile` with `os.Lstat(path)`, itself regular, so a link, folder or
  device is refused and a swap between check and open cannot pass; on Unix the open adds
  `O_NOFOLLOW` and `O_NONBLOCK` (`connect_log_unix.go`), so a link fails to open and a FIFO
  never blocks (`TestConnectLogFile`, `TestConnectLogFIFO`). On Windows a link is followed
  by the open and refused by the check, so a dangling link's target may be created empty
  before the refusal. The prompter writes the questions to the real standard error, and
  `ask`'s refusal reasons go to `connectRun.asked` (the real standard error), so no question
  and no reason quoting an answer reaches the file, and no secret typed at a hidden prompt
  is printed anywhere. **Visible answers do reach it** in the lines of the steps that used
  them, as on the terminal: the host (plan and apply lines), instance NAMEs (`secrets for
  reference ...: DEMO_<NAME>_USERNAME`), whitelist picks (apply and verify lines) and a host
  import's username (its `prepare` error on `r.errOut`).
- **Tests** (`cmd/tg/connect_test.go`, against a docker-mode core in the test process on the
  fake pack and a copy of the sf pack with its real launch form, the fake laid out as npm
  lays out sf and node): `TestConnectWizard` (end to end, rerun, `--rotate`, `--status`,
  `--plan`), `TestConnectHostImport` (and `--rotate` clearing an old expiry) and
  `TestConnectHostImportDeclined` (the fake's `org display` stands in for sf),
  `TestConnectEnvFileMapping`, `TestConnectRefusals` (no terminal, `TG_SCOPE`, flags, the real
  `isTerminal` on a pipe, a file and the null device, the real `tg` from a pipe),
  `TestConnectHostImportRun` (the allow list: plans naming cmd.exe, sh, bash, PowerShell,
  python, node -e, another entry script, arguments, paths or pack refused before any
  question; white space, control and bidi characters; argv, entry script, the resolved path
  confirmed, refused values, a link to a shell, time limit, cap, no output or standard
  error quoted, an answer equal to the secret, the bounded environment against
  `runner.BaseEnv` and a literal list), `TestHostImportFormsMatchPacks`, `TestGuardEcho`,
  `TestConnectConfig`, `TestConnectGatherInputs`, `TestConnectReadLine`,
  `TestConnectStatusText`. Each run's output, the questions, the core log, the audit trail
  and every file in the core's and the client's state folders and the person's home (but the
  core's secret store and the fake's own login file) are checked for every secret used.
- **A reference's secrets are sent together**: every value of a
  reference (hidden prompts, env-file reads, the host import) is read before the first is
  sent, in the wizard and `--rotate`, because the first `PUT .../secrets/<var>` sets
  `rotated_at` and the plan then stops naming the others: a stop at a question leaves the
  reference unset, not half set. Only a core refusal between two PUTs can still leave it
  partly set.
- **`tg connect --all --hosts <file>`** (D119, `cmd/tg/connect_all.go`, `connect_hosts.go`):
  the wizard once per entry of a `tg-hosts/v0` file (a file a team can keep with its policy, D120), under the same terminal rule (no TTY exit 2, `TG_SCOPE` 121, no `--yes`); `--plan`
  needs no terminal. The file is loaded strictly before anything is asked (a link, over
  1 MiB, not UTF-8, control or bidi characters anywhere, YAML anchors, aliases, merge keys or
  tags, unknown fields, a bad pack, host (`config.HostRe`), label or name, a repeated pack and
  environment, or connection names, given or default, equal with case ignored); `setup` is an
  opaque mapping for set-up tools. An entry that is `connected` with a clean plan is
  `exists`; picks are skipped when the whitelist has entries for the pack and environment (a
  single `tg connect` instead asks per kind with entries only `add more <kind> to the
  whitelist? [y/N]`, default no, and lists the choices only on yes); a
  failed entry does not stop the run, the end of input or an unreachable core (124) does and
  the rest are `not run`; exit 0 only when every entry is connected or exists. **Held
  secrets:** a reference serves one connection (`credential_shared`), so reuse sets a later
  connection's own reference from values held in memory for the run: only values typed at the
  hidden prompt (none from an env file, the host import or an earlier reuse), handed to the
  run only after that entry's verify is healthy, keyed by pack and host (case ignored), first
  verified entry kept; offered to a later entry of the same pack and host that needs exactly
  the same variables and has none mapped in `connect.yaml` or served by the host import, as
  `Use the same <VARS> as <connection>? [Y/n]`, with the earlier expiry; never written,
  printed or logged, and dropped when the run ends. Tests `TestConnectHostsFile`,
  `TestConnectAllRefusals`, `TestConnectAllTwoHosts`; the connect fixes in `cmd/tg/connect_flow_test.go`
  (`TestConnectYAMLAnswersShape`, `TestConnectYAMLAnswersGatherInputs`,
  `TestConnectYAMLSkipAndLog`, `TestGlobalEnvBeforeCatalog`, `TestClientHelp`).

The admin UI "Add connection" page (`ui/src/pages/connect/`), on the onboarding API's frozen contract
(decisions D71 to D73):

- Plan and status are React Query queries; apply, rotate, targets and verify are mutations.
  No body or answer of theirs holds a secret.
- Secrets go only through `setCredentialSecret`, called directly as in `SetSecretDialog`,
  after apply or rotate has named the reference. The password inputs are uncontrolled: read
  once on submit and emptied at once. A value lives only in the sending function until its
  PUT settles, and an error that quoted it has it replaced.
- A partial failure keeps the names of the variables already set (names only) and offers "Set
  the remaining secrets", which sends only the PUTs, because `secrets_needed` is per
  reference. Values typed for a reference whose secrets are already set are dropped and the
  page says so; rotation is only through Replace secret, which shows the current expiry and
  clears it when no new date is given, so a replaced secret never keeps an old one.
- The help link is rendered only when it is https, with `rel="noopener noreferrer"` and no
  referrer. Target checkboxes start unticked (D71); a typed primary pattern of `*` is refused
  in the page before the core refuses it (D72). The host import is never offered in the
  browser. Optional variables are not offered, and all default reads are enabled (D73).
- Tests: `src/pages/connect.test.tsx`, `src/api/mock/onboarding.test.ts`,
  `src/lib/onboarding.test.ts`; the secret checks cover the DOM, inputs, storage, cookie, URL,
  both caches, React's own state, the mock's database and the console.

Onboarding follow-ups, four fixes (D71 to D74):

- **`credentials.offer_os_store: false`** in `config.yaml` stops onboarding offering
  `os_store` for a new reference in local mode (`config.CredentialsConfig.OSStoreOffered`,
  admin `OSStoreSwitchedOff`, `offeredProviders`). Absent or true: offered where the machine
  has a store (Windows), as before. It changes only what onboarding offers and its reasons:
  with nothing else offered (no `env_file_dirs`), plan is `available: false`, and the reason
  names the switch only on a machine with a store. The credential routes and existing
  `os_store` references are not affected: in local mode a pack whose connection already
  exists is never unavailable for want of a place for new secrets, so a rerun, the secret
  route and rotate keep working on an `os_store` reference with the switch off. Docker mode
  never offers `os_store`, so the switch changes nothing there. `scripts/demo-core.ps1`
  always writes the switch off and an env-file folder (`-EnvFileDir`, default
  `<Dir>\envfiles`) into `credentials.env_file_dirs`, so clicking through the demo never
  writes a demo token into the real Windows Credential Manager.
- **The host field's example** is the pack's own `onboarding.host_example` (pack-format.md
  section 12; every pack with an onboarding block, invented `*.example.test` hosts), returned as the plan's
  `host_example` (null without one). Nothing in a pack already named an example host, so it
  is one optional field, checked by the loader as a lower-case host name (no scheme, user,
  port or path). The admin UI's placeholder and `tg connect`'s host question show it (the UI
  reads it from the plan query the page makes before a host is given, one request); without
  one the CLI asks for "a host name, no https:// and no path" and the UI shows no
  placeholder.
- **Plain-word next steps.** apply's `next`, rotate's `next` and status's `next_step` tell
  a person what to do in plain words ("Set the secret GITLAB_TOKEN; then check that the
  connection works"; status names `tg connect <pack> --env <E>` and Add connection in the
  admin UI, and `--rotate` or Replace secret for an expiring secret), never an API path; the
  API paths an API client needs are in `api/openapi.yaml`'s descriptions of those fields. A
  repeated sentence is said once. The meaning of each state is unchanged.
- **sf's host import runs with the pack's `environment.set`, never the plan's (D74).** The
  allow-list form (`hostImportForms`) holds the sf pack's settings (`SF_DISABLE_TELEMETRY`,
  `SF_SKIP_NEW_VERSION_CHECK`, `SF_USE_PROGRESS_BAR`, `NODE_USE_SYSTEM_CA`, `NO_COLOR`),
  compiled in, and the host-import process gets them over the bounded environment;
  `TestHostImportFormsMatchPacks` requires them to equal the shipped pack's
  `environment.set`. The client takes no environment variable from a plan: the plan's
  contract has no such field, and a plan that carries one anyway (`environment`, `env`,
  `set`, `pass`, naming `NODE_OPTIONS` or a target org) is **ignored**, not refused: the
  client decodes only the fields it knows, so such a plan is accepted as the form it
  otherwise equals and runs exactly that form (a hostile core could otherwise run code on
  the person's machine through `NODE_OPTIONS`). A new setting for a host import needs a new
  `tg` release, as a new form does.
- **Tests:** `TestOnboardingOSStoreSwitch`, `TestOnboardingPlainNext` and the exact texts in
  `TestOnboardingLocalFlow` and `TestOnboardingTenantAdminCannotReview` (`internal/core`),
  `TestOfferOSStore` (`internal/config`), the host-example cases of `TestShippedOnboarding`
  and `TestOnboardingRefused` (`internal/pack`), `TestConnectGatherInputs`,
  `TestConnectHostImportRun` (a plan naming `NODE_OPTIONS` changes nothing that runs; the
  fake's org display records the settings' values) and `TestHostImportFormsMatchPacks`
  (`cmd/tg`), and in the UI `connect.test.tsx` (each pack's placeholder) and the mock's
  onboarding test.

Environments (decisions D81 to D83, and D85 for short ids; the CLI is `tg admin
environment`, the admin UI page `EnvironmentsPage`). Environments are one platform-wide list a
platform administrator manages; they are no longer four names made at first start.

- **Identity.** An environment has an `id` that never changes and is never reused, and a
  `label`, the name people type and see, which may change. New ids are ten characters of
  `[a-z0-9]` from `crypto/rand` (`policy.NewEnvironmentID`), drawn again when an environment
  has the id, or has it as its label (case aside, retired ones too), or it is the new
  environment's own label. That is the only id form (`policy.IsEnvironmentID`); a bundle carrying
  an older id is refused ("re-export from an upgraded core").
- **Short ids, once (D85).** Environments made before D85 had 26-character sortable ids. At
  start-up, after the migrations and `Bootstrap`, `core.RekeyEnvironments` gives each such
  environment the id `policy.DerivedEnvironmentID` makes from its old one (the first ten
  characters of the lower-case base-36 SHA-256 of the old id: the same on every core, so an
  environment cores share through a team's bundle keeps one id), or a random one under the
  id rules when the derived one is an environment's id or label, case aside. In one write
  transaction it moves every row that names the old id (connections, executions, rules and
  whitelist entries of every policy version, scopes, and since migration 0010 the
  environment lists `rule_environment`, `whitelist_entry_environment` and
  `scope_environment` and the switch rows of `command_setting`, D142 and D143:
  `PlatformScope.RekeyEnvironments`), and appends one `environment.rekey` event per
  environment (before `{id: old}`, after `{id: new, label, id_source: derived|random}`,
  reason "short environment ids (D85)", the local person as actor). Past audit events keep the ids they recorded: the chain is never rewritten. A
  database whose ids are all short is not written to, so a second start changes nothing. **This
  is the one, transactional, audited exception to the append-only and never-changed rules**:
  inside that transaction `RekeyEnvironments` (`internal/storage/sqlite/rekey.go`) drops the
  guard triggers `execution_no_update`, `rule_no_update`, `whitelist_entry_no_update`,
  `scope_fixed`, `rule_environment_no_update`, `whitelist_entry_environment_no_update` and
  `scope_environment_no_update` (`command_setting` has none; the re-key deletes no row and
  never sets a scope's `environments_listed`, so the delete guards and
  `scope_environments_fixed` stay), defers foreign keys (`PRAGMA defer_foreign_keys`),
  updates, puts each trigger back with the definition the database held (the migrations'
  text), and refuses to commit
  while `PRAGMA foreign_key_check` reports an environment reference broken; a failure rolls
  everything back, triggers included. No other code drops a trigger
  (`TestOnlyRekeyDropsGuards` searches the Go and SQL sources). A person upgrading copies the
  state folder first, so the database from before can be put back.
  The label is trimmed, 1 to 64 characters, each printable, with no control, line-separator,
  bidirectional-formatting or other invisible format (Cf, D151) character
  (`policy.CheckEnvironmentLabel`), never an environment's
  id (active or retired, case aside: `422 invalid_label`, on create, on a new label and for
  an environment a bundle would create, and within one bundle file), so an id a person types
  always names one environment, and unique among
  active environments case aside (`strings.EqualFold`; the unique index
  `environment_active_label` backs it for ASCII); a retired environment's label may be used
  again, since nothing refers to a label. A description is 0 to 200 bytes of the same
  characters. `is_production` is shown, never enforced; zero or several may have it.
  `position` orders the list; `status` is `active` or `retired`, with `retired_at`.
- **No environments at first start.** `Bootstrap` creates none; a state folder that has some
  keeps them. A team's bundle brings its list, or a platform administrator adds them. Test
  helpers add four environments themselves, prod among them (`seedEnvironments` in `internal/core`,
  `seedTestEnvironments` in `cmd/tg`), and `scripts/demo-core.ps1` imports a bundle that
  lists only those four (prod production) before its other demo data.
- **Naming one.** Everything that refers to an environment holds its id. Where a person types
  one (`--env`, `TG_ENV`, a rule's, an entry's or a connection's `environment_id`, a scope's
  `environment`, `?environment=` on the catalog reads, onboarding and so `tg connect`), the id
  or the current label is accepted: an active environment by id first, then by label case aside
  (`admin.FindEnvironment`). The `tg connect` configuration file and scripts keep the text a
  person wrote, so a label changed later stops matching there until it is edited.
- **One message.** Every site that cannot find one says `no environment "x" on this core; this
  core has: UAT (e7k2q9m4xa), ...` (active ones, in order), `... on this core (retired); ...`
  when x is a retired one's id or label, and on a core with none `no environment "x" on this
  core; this core has no environments yet: add one with tg admin environment add --label NAME,
  or import your team's policy (tg admin policy import)` (`admin.UnknownEnvironmentMessage`,
  code `unknown_environment` where the site has one, the exit-123 message on the command path).
  Onboarding a pack with environments without naming one on a core with none says the same
  (`environment_required`, the plan's steps `needs_input`). Pickers and anything a person
  chooses from (the integrations view's `environments`, `GET /environments?status=active`)
  list active environments only.
- **Showing a stored reference.** The views of rows that hold an environment id (connections,
  in the integrations view and the connection routes; rules and whitelist entries, in policy
  versions, profiles, executions' details and the simulator; scopes; executions) carry
  `environment` beside `environment_id`: `{id, label, status}` (`EnvironmentRef`),
  resolved from every environment (`EnvironmentIndex`, read once per request or in the
  route's transaction), so a disabled connection, an older version's rule, a revoked scope or
  an execution in a retired environment still shows its label, with `status` `retired` for
  the UI to mark. Audit images keep the id alone (`environment` null).
- **Management** (`internal/admin/environments.go`). `GET /environments` (anyone signed in;
  `?status=active|retired`; active first, each group by position). `POST /environments`
  (`label`, `description`, `is_production`, `reason`; `201` with the new id, appended at the
  end), `POST /environments/{id}/label`, `/describe`, `/production` (`is_production`, its own
  action), `/move` (`position`: the 1-based place among the active environments; the others
  close up and the active ones are numbered 1, 2, 3; retired ones keep their numbers) and
  `/retire`, each with a reason, platform administrators only (tenant administrators and
  members `403`, a scope token `403 scope_forbidden`). `{id}` is the id only (`404
  environment_not_found` for a label). A change route takes only its own field (`400
  invalid_body` for another one). A change that changes nothing is `409 unchanged`; any write to
  a retired environment `409 environment_retired`; no restore and no delete (a trigger refuses
  `DELETE`). Other codes: `invalid_label`, `invalid_description`, `invalid_position`,
  `missing_field`, `label_taken` (409). Each write and its audit event (`environment.create`,
  `.label`, `.describe`, `.production.set`, `.move`, `.retire`, platform-level, object kind
  `environment`, the row before and after, the reason) share one write transaction.
- **Retire** is refused `409 environment_in_use` while an active connection in any tenant, a
  rule or whitelist entry in the current version of any policy (the platform's or a tenant's;
  profile rules are in those), or a scope neither revoked nor expired uses the environment
  (`PlatformScope.EnvironmentUse`, read in the write transaction). The message counts each
  kind and names the tenants (`the platform` for its own policy), never a row. Older policy
  versions, executions, audit events, disabled connections and expired or revoked scopes do
  not keep it in use, and keep naming its id. Nothing brings a retired environment back into
  use: `POST .../policy/rollback` refuses `409 environment_retired`, naming them by label and
  id, a version whose rules or whitelist entries name one (`retiredIn`); an export never lists
  one, and refuses `409 environment_retired` while the current version still names one (so
  another core never creates it active); a bundle naming an id this core retired is refused
  (below).
- **The move's audit event** records, in its `after` image, the whole new order of the active
  environments (`order`: id, label, position), since the others are renumbered without
  events of their own. Audit images hold environment ids only (`environment` null in a view
  written to an image, such as `scope.create`'s).
- **The API view** (`EnvironmentView`): `id`, `tenant_id` (always null), `label`, `name`
  (a deprecated copy of the label, kept for clients written before labels; tg and the admin UI
  read `label`), `description`, `is_production`, `position`, `status`, `retired_at`.
- **Clients.** `tg admin environment list|add|label|describe|production|move|retire`
  (`cmd/tg/admin_env.go`) and the admin UI's Environments page (platform administrators
  change; anyone signed in reads). Every picker, in the UI and the CLI, the Simulator and
  Create scope included, sends the environment's id, never its label. A UI view of a stored
  row shows the view's `environment` reference, and falls back to `GET /environments` when a
  view carries none. After an environment change the UI refreshes its tenant-keyed queries,
  so pickers and views show the new list and labels.
- **Tests:** `TestEnvironmentMigration` and `TestEnvironmentRows` (`internal/storage/sqlite`),
  `TestNewEnvironmentID` and `TestCheckEnvironmentLabel` (`internal/policy`),
  `TestFreshCoreHasNoEnvironments`, `TestEnvironmentManagement`,
  `TestEnvironmentRetireInUse` (with the retired-environment views), `TestEnvironmentResolution`,
  `TestEnvironmentSelection` and the environment routes in `TestAdminRoleTable`
  (`internal/core`), `TestNewEnvironmentIDAvoidsLabels` (`internal/admin`),
  `TestParseLocalBundle` and `TestDerivedEnvironmentID` (`internal/policy`); for D85
  `TestRekeyEnvironments` and `TestOnlyRekeyDropsGuards` (`internal/storage/sqlite`),
  `TestEnvironmentRekeyOnUpgrade` and `TestEnvironmentRekeyCollision` (`internal/core`); and
  `TestE2EEnvironmentCommands`, `TestE2EEnvironmentTenantAdmin` and
  `TestE2EEnvironmentEmptyCore` (`cmd/tg`) and `environments.test.tsx` (UI).

Team policy bundle (decisions D77 and D79, with a CLI and a UI; the
threats are C16 to C22 in threat-model.md). When each person runs their own core,
a team shares its policy as data: a lead exports it, the team keeps the file in git, and
each member imports it into their own core.

- **The format, `tg-team-policy/v1`** (`internal/policy/bundle.go`): `schema`, `name` (the
  profile name pattern: 1 to 64 lower-case letters, digits, `.`, `_`, `-`), `version` (the
  lead's counter, 1 or more; shown, never compared), `note`, `packs` (pack id to the exporting
  core's content hash, informational), `environments` (D83: `id`, `label`, `production`,
  `description`: the team's environment list, which holds every environment the file names;
  an export writes every active environment of the exporting core in its order, and a parse
  accepts environments nothing names), `profiles` (name, description, status),
  `rules` (effect, subject `tenant` or `profile` by name, pack, command pattern, environment as
  `{id, label}`, version range, constraints and limits as the admin API takes them), `whitelist`
  (subject, pack, target kind, pattern, environment as `{id, label}`, parent target),
  `commands.enabled` (pack and path) and `connections_wanted` (name, pack, environment as
  `{id, label}`, note). An environment is named by its id, which never changes and is never
  reused, with its label beside it for the reader; `ParseBundle` refuses an id the file's
  `environments` do not list and a label other than that entry's (exactly), so a file cannot
  show production under another environment's label. v1 was changed in place for this (it was
  unreleased): an environment by name alone is refused. No other field holds an id, and none a
  host, a credential or reference, a secret, a person, a target, runtime state or the
  platform's policy. The functions are `ParseBundle`, `MarshalBundle` and `BundleHash`
  (`policy.Parse` stays the `tg-policy/v0` reader, unchanged).
- **Strict and capped.** `ParseBundle` first scans the raw text, comments included
  (`checkRawText`): a line ends only with `\n` or `\r\n`, and every other control character
  (tabs, a lone `\r`, NEL U+0085), the line and paragraph separators U+2028 and U+2029 and
  every bidirectional-formatting character is refused anywhere, and from D151 every other
  invisible format character (Unicode category Cf: zero-width spaces and joiners, the word
  joiner, a byte order mark, a soft hyphen, tag characters), but for one byte order mark at
  offset 0, an editor's encoding mark, accepted there only (the hash stays over the raw
  bytes, mark included, as before D151; the `tg-hosts/v0` file likewise), the message
  naming the code point, never the text (`policy.BadText`, which also checks environment
  labels and descriptions and the `tg-hosts/v0` file of `tg connect`). YAML breaks a line at a lone
  CR, NEL, LS and PS, so a comment holding one would show as one comment line in an editor or
  a merge request and still hide YAML that is read (a "disabled" `allow *`); the text a
  reviewer sees must be the text that is read. It then decodes with `pack.DecodeStrict`
  (unknown fields, duplicate keys, an empty text and a second document refused), after a walk
  of the YAML tree that refuses anchors, aliases, merge keys and explicit tags, nesting deeper
  than 16, and any key or value holding the same characters, escaped forms such as `"\t"`
  included: every value is one line that reads as it is held. Caps: 256 KiB of text
  (`MaxBundleBytes`), 1000 rules, 1000 whitelist entries, 5000 commands, 200 profiles, 200
  connections, 64 packs, 100 environments, 500 characters for a note, 500 bytes for a profile
  description (the profile route's own cap, so an import is never looser than a hand edit),
  16 KiB of JSON for one rule's constraints or limits; an environment's id is the short form,
  each listed once, its label and description follow the environment routes' rules (already
  trimmed in the file) and labels are unique case aside; an error lists at most
  25 problems. Parse also refuses what needs no database: `approval`, a `person` subject ("a
  rule for one person does not travel"), a tenant subject with a name, a profile subject the
  bundle does not list, a bad command pattern, version range or limits, constraints or limits
  on a deny rule, and names outside the patterns (packs `[a-z][a-z0-9-]`, environments as
  profiles, connections as the connection routes, command paths as command words).
- **One text, one hash.** `MarshalBundle` writes fields in a fixed order, lists in the order
  given (rules and entries in position order, profiles by name, commands by pack then path,
  connections by name) and map keys sorted; marshalling what it parses gives the same text.
  The hash (`BundleHash`) is `sha256:` and the hex of the SHA-256 of the text with every `\r\n`
  written as `\n`, the only other line end the parser accepts (a lone `\r` is refused): a copy
  that git checked out with CRLF line endings (`core.autocrlf` on Windows) has the export's
  hash, plans with the lead's `--sha256` and imports a plan made from the LF text. It is not a
  canonical form beyond that, so a comment, a blank line or a trailing space changes it.
- **Routes** (`internal/admin/bundle.go`), tenant administrators only, a scope token refused:
  `GET /tenants/{tenant_id}/policy/export`, `POST .../policy/import-plan` and `POST
  .../policy/import`. The tenant is the one in the path; a bundle never names one. The body of
  the two POST routes is capped at twelve times the text cap plus 16 KiB, room for two texts
  (the bundle and a personal file, D83) (`decodeLimit`,
  `maxBundleBody`; `400 invalid_body` beyond): a bundle holds no control character but the
  line break, so a character escapes in a JSON string to at most six bytes (Go's
  `encoding/json`, which tg's client uses, writes `<`, `>` and `&`, which version ranges hold,
  as `\u003c` and the like), and any text the format accepts, an export at the cap included,
  fits (`TestBundleAtTheTextCap`). Each decoded text is still capped at 256 KiB (`422
  invalid_bundle`).
- **Export** writes the tenant's current version: every rule but those for one person (left
  out and counted, `person_rules_skipped`), every entry, the tenant's own profiles, the enabled
  commands, the active connections (name, pack, environment only) and the team's environment
  list (`environments`: every active environment in this core's order, whether or not anything
  names it, so a member's core gets the team's whole list; a retired one is not listed, and
  none is in use by anything current; `TestBundleEnvironments`). `version` is the
  current version's number; `name` defaults to the tenant's name in lower case with spaces as
  dashes, `note` to none (query parameters set them). The packs header holds the `pack` row's
  content hash (the sha256 over pack.yaml and its grammar files that the mirror computes), so
  two checkouts with other line endings differ: the plan reports it, nothing more. Export parses
  its own text and refuses one that would not load (`422 invalid_bundle`: over a cap, or a
  profile description with a tab); a profile's description, or an environment's label or
  description, stored with a character a bundle refuses (an invisible format character from
  before D151; creating a profile refuses one) is refused naming it
  (`profile old: its description holds the invisible format character U+200B ...`). An
  enabled write is never exported (D146): it is left out and counted in
  `write_switches_skipped`. A tenant with no version is `404 version_not_found`.
- **Plan** (writes nothing; no reason) resolves the bundle in a read transaction, in this
  order: environments (D83), by id: an id this core has, active, is `exists`, shown as this
  core has it (its `label`, `production` and `description`, never the file's), with
  `label_differs` and `production_differs` (`{here, file}`) where the file differs: a file
  cannot present this core's production environment under another label or as not
  production, and an import changes neither; every added, skipped or removed rule and entry
  line of the plan names its environment by this core's `{id, label}` (the label it will be
  created with, for a new one), the file's label appearing only in the difference marks. A
  missing id that is a label here (active or retired) or in either file, case aside, stops
  the plan `422 invalid_label`, naming both (an id may not be a label: rule 1 above). An id
  this core has retired stops the plan `409 environment_retired`, naming it; a missing id whose
  label an active environment here has (case aside) stops it `409 label_taken`, naming both ids
  and saying to change this core's label first or start again with a fresh state folder (not
  to retire it: an environment in use cannot be retired); any other missing id is
  `create` (with the file's id, label, description and flag, at the end of the list), or
  `needs_platform_admin` when the caller is not a platform administrator, who alone may create
  an environment (in local mode the caller is both); then profiles (matched by name among the tenant's own; otherwise to be created, refused
  `409 name_taken` for a platform profile's name through `profileNameFree`, which
  `createProfile` now uses too; an existing profile is never changed, and `differences` says
  how its description or status differs), then each rule through `checkRule` and
  `checkedRule.fits`, the write-time checks extracted from `addRule` (effect, pack, command
  pattern, constraints against every command the pattern covers, limits, nothing on a deny,
  version range; then duplicate and conflicting fills) so the two cannot drift, against the
  bundle's rules before it; then each entry as `addWhitelistEntry` checks it (`checkPack`,
  target kind, `checkTargetLevel`, `sameEntry`). A rule's or entry's environment is the id the
  file names (one here or one the import creates). The
  first refusal stops the plan with that route's status and code, its message starting with
  the place in the bundle (`rules[3]: ...`; a duplicate names the earlier one as
  `(rules[0])`). The diff matches rules with `sameRule` and entries with `sameEntry`, each
  current row used once: `added`, `removed` (with ids, person rules counted) and `kept`,
  against the version numbered `base_version` (0 when the tenant has none).
  Commands go through `enableRefusal`, the refusal check extracted from `switchCommand`:
  `enable`, `already_enabled`, or `refused` with `command_not_found`,
  `operation_not_available`, `review_required` or `command_removed`.
  `commands_left_enabled` lists commands enabled here that the bundle does not list.
  `connections_wanted` are `exists`, `disabled`, `differs` (a connection of that name for
  another pack or environment, compared by environment id) or `missing`, each with its
  environment's label (this core's when it has the id) and `environment_id`; `packs` are
  `same`, `differs` or `missing`. Every added rule, entry, profile, command and environment
  says where it comes from: `source` `team` or `local` (null on a removed row).
- **Inert by the ceiling.** A warning `inert_by_ceiling` names each allow rule for which the
  platform's current version allows nobody in this tenant any of the commands the rule covers
  in the pack's grammars (`policy.CeilingAllows`). The test leans to "allows": platform allows
  for every tenant or this tenant count, and so does a platform allow for one person (the
  evaluator matches person subjects in the platform layer), whoever the person is, since a
  tenant's members change; an allow with a version range counts as allowing; a deny counts
  only when it holds for every request the rule covers (for the whole tenant, never one
  person's, with no version range, and in every environment or exactly the rule's); and a
  rule with no environment is allowed by a platform rule in any environment. So the warning
  is never given for a rule that could decide something for someone; a rule whose pattern
  covers no command of the grammar gets none. The rule is stored all the same, and the evaluator applies the
  ceiling at decision time as for any tenant rule.
- **Import** is bound to its plan and needs the person's reason. The body carries the
  `sha256` the plan returned for the same text (`409 sha256_mismatch` for any other, compared
  exactly; the text may differ from the planned one in its line endings only; the message
  holds for the plan given a `sha256` and for the import alike), `expect_version`, the plan's `base_version` (the number of the tenant's current
  version when it was planned, 0 for none), and `reason` (`checkReason`, as every change:
  `422 reason_required`); a missing `bundle`, `sha256` or `expect_version` is `422
  missing_field`. It re-runs the plan inside one write transaction and refuses `409
  version_conflict`, writing nothing, when the current version is no longer the plan's base:
  the plan's list of what the import drops would not be what it drops. An import that would
  create an environment for a caller who is not a platform administrator is refused `403
  platform_admin_required`, naming the environments, with nothing written. Then it creates
  the missing environments (`environment.create` each, platform-level, with the import's
  reason; `created` in the answer's `plan.environments`), inserts the
  profiles (`profile.create` each), writes one version with exactly the bundle's rules and
  entries through `storage.WriteVersion` (`policy.create` for the tenant's first,
  `policy.version.create`), switches the commands on through `switchCommand`
  (`command.enable` each; a refusal is reported in the answer's `plan.commands`, not fatal),
  and appends `policy.bundle.import`. The version and every event carry the reason `import
  team policy <name> v<version>: <reason>`, the person's reason after the bundle's name and
  version; the bundle's note is not in it but in the plan and the audit images.
  `policy.bundle.import` has object kind `policy_bundle` and the text's sha256 as its object
  id: the audit redactor masks any unbroken run of 40 characters or more in `before` and
  `after`, so the hash cannot travel there (as for `tools.sync`); its `after` names the
  version written and the base version, the bundle's name, version and note, the counts, the
  profiles created, the commands enabled and refused, the connections not here and the
  warnings, and `environments_created` (their ids). The `policy.version.create` event's
  `after` adds `bundle` (name, version and note). Answer `201`: the plan as done (`enabled` for a command switched on now) and the new
  version. Import-plan writes nothing and takes no reason (`TestOnlyTheseRoutesTakeNoReason`
  lists it).
- **Replace only (D79).** An import never merges: no rule keys, no read-back from the audit
  log, no `--allow-older`, no bundle status. What a member wants beyond the bundle they add
  after the import, or ask the lead to add. Command switches are not replaced: commands
  enabled here and not in the bundle stay enabled, which the plan says. The way back is `POST
  .../policy/rollback`; created profiles and enabled commands stay.
- **The personal file (D83).** A member may keep a file of their own, git-ignored, in the same
  format, that adds to the team's on their own core: `import-plan` and `import` take it as
  `local` beside `bundle`. It is parsed with the same checks (a `local: ` prefix on every
  problem) and lists the environments it names as a bundle does. It adds only: rules (deny
  rules too), whitelist entries, profiles and enabled commands, after the team's; the new
  version's rules are the team file's, then the personal file's, in that order. Its rules and
  entries may name the team file's profiles without listing them (`policy.ParseLocalBundle`);
  a profile it lists is a new profile of its own and may not have a team profile's name (`422
  invalid_bundle`, "cannot redefine the team's"). A rule, whitelist entry or enabled command
  that equals one of the team file's is left out, not refused: the plan lists it under
  `rules.skipped`, `whitelist.skipped` or `commands` (action `skipped`), `source` `local`,
  message `already in the team file`, and `policy.bundle.import` counts them
  (`local_skipped`). A repeat within the personal file is still refused as in any file (`409
  duplicate_rule` or `duplicate_entry` naming the earlier one as `(local: rules[0])`; a
  command listed twice by the format). An environment id the team file labels otherwise, or a
  label it gives another id, is `422 invalid_bundle`, and `connections_wanted` in it is `422
  invalid_bundle` (wanted connections are the team's). Places in it are named `local: rules[0]`. The plan
  returns `local` (its name, version and note) and `local_sha256`; an import with `local`
  must carry `local_sha256` (`422 missing_field` without it, and for `local_sha256` without
  `local`; `409 sha256_mismatch` for a text changed since the plan, either one). The version's
  reason, and every event's, is `import team policy <name> v<version> with personal policy
  <name> v<version>: <reason>`; `policy.version.create` adds `local_bundle` (name, version,
  note), and `policy.bundle.import` adds `local_bundle`, `local_bundle_version` and
  `local_sha256`, the hash written as `sha256:` and its hex digits in four groups of 16 so the
  redactor's 40-character rule leaves it whole (the team's hash stays the event's object id).
  The file is the member's own policy, within their own ceiling: it adds no trust (threat
  model C16). The CLI takes it as `tg admin policy import --file TEAM --local MINE
  [--local-sha256 H]` and prints the plan's environments first (this core's label, the file's
  differences, what will be created), then the removals, then the additions (the personal
  file's marked `(yours)`), then the skipped repeats ("already in the team file").
- **The CLI (`cmd/tg/admin_bundle.go`; the environment verbs `tg admin environment
  list|add|label|describe|production|move|retire` are in `cmd/tg/admin_env.go`).** `tg admin
  policy export [--out FILE [--force]]
  [--name] [--note]` writes the core's text byte for byte, to FILE (an existing file refused
  without `--force`, checked before the core is asked and again with `O_EXCL`; no temporary
  file) or to standard output, never both; the hash goes to standard error on a line of its
  own. `--json` with `--out` prints file, name, version, sha256 and `person_rules_skipped`,
  without the text; without `--out`, the core's answer. `tg admin policy import --file FILE`
  reads the file itself (a regular file, its size checked against `MaxBundleBytes` before it
  is read in full and again after, not empty, UTF-8: JSON would replace invalid bytes and so
  change the hash), plans, checks the plan's hash is its own `BundleHash` of the file, prints
  the plan (removals first; every value through `printable`), then asks `Import this into
  <tenant>? [y/N]` and imports with the plan's `sha256` and `base_version`. `--dry-run` stops
  after the plan and needs no reason and no terminal (a reason given is ignored, so the same
  line runs again without it); otherwise `--reason` (8 characters) is required, and standard
  input and standard error must be terminals unless `--yes` (exit 2). `--json` needs
  `--dry-run` (the core's plan) or `--yes` (the core's import answer). A no, an empty answer
  or the end of input imports nothing (exit 1). `--sha256` takes the 64 hex digits with or
  without `sha256:`, in either case (exit 2 for anything else). Refusals are worded per code
  (`invalid_bundle` one problem per line, `sha256_mismatch`, `version_conflict`,
  `reason_required`), exit 1. A done import prints the new version, the profiles created,
  the commands enabled and refused, a `tg connect` line per missing connection and the
  rollback to the base version. The question goes through `adminCtx.deps` (`connectDeps`, as
  `tg connect`), which the tests replace. `printable` (shared with `tg connect`) replaces
  control characters, U+2028, U+2029 and the bidirectional-formatting characters.
- **Tests:** `TestBundleGoldenRoundTrip`, `TestBundleRefused`, `TestBundleHoldsNoHostOrSecret`
  and `TestCeilingAllows` (`internal/policy`); `TestBundleExportPlanImport`,
  `TestBundleAuthorisation`, `TestBundleCeiling`, `TestBundlePlanBinding`,
  `TestBundleHostile`, `TestBundleAtTheTextCap`, `TestBundleEnvironments`,
  `TestPersonalPolicyFile` and the three routes in `TestAdminRoleTable`
  (`internal/core`); `TestE2EPolicyBundleExport`, `TestE2EPolicyBundleImport`,
  `TestE2EPolicyBundleHostileFiles`, `TestE2EPolicyBundleCRLF`,
  `TestE2EPolicyBundlePlanPrintsStoredValues`, `TestPolicyBundleImportAsks`,
  `TestE2EPolicyBundleLocal`, `TestE2EPolicyBundleRelabelledEnvironment` and `TestPrintable`
  (`cmd/tg`).

OpenTelemetry export (decisions D103 to D110; `internal/export`; the threats are A10,
C4 and C25 in threat-model.md; the user's view is guide.md, "Ship the logs to Grafana"). The
core publishes its execution log and audit trail as OpenTelemetry log records to the OTLP/HTTP
endpoint `config.yaml` names (`export.otlp`), a Collector or Loki's OTLP endpoint. Off unless
configured.

- **A shipper reading committed rows (D107).** One goroutine in the core, started by `Serve`
  only when `export.otlp` is set, on a ticker of `interval` (first round at once). Each round
  makes any missing cursor, then sends batches of up to `batch_size` rows from the audit chain
  (read through the platform handle) and from each tenant's executions (each read through that
  tenant's own handle), until none is left or one fails. The records are built through an SDK
  `LoggerProvider` whose one processor only collects them, and the batch is handed to the
  `otlploghttp` exporter's `Export` directly: no `BatchProcessor`, no queue, so a record is in
  memory only while its batch is sent. A cursor moves only after `Export` returned nil:
  delivery is at least once; receivers dedupe on `tg.execution.id` and `tg.audit.id`.
- **Order and cursors.** Executions take an integer `seq` at insert from a one-row counter
  (`execution_seq`, `UPDATE ... RETURNING` inside the inserting write transaction), so seqs rise
  in commit order: SQLite has one writer at a time, and in PostgreSQL the counter row's lock is
  held until commit, which gives the same order; a reader never sees a seq above one not yet
  committed. Audit events already have `seq` (chained). Cursors (`export_cursor`, migration
  0009): one per tenant for its executions, one for the audit chain with the hash of its last
  shipped event; each keeps when export started for it, the last success, the last error
  (redacted) and its time, and the number of skipped batches. A cursor never moves back, is
  never deleted and keeps its stream, tenant and start (triggers). A move names the position it
  moves from, so a second core on the same database cannot move it twice.
- **First enable (D108).** With no audit cursor, export is being enabled for the first time:
  every cursor starts at its stream's newest row, so no history is sent. A tenant made later
  starts at 0. Rows written before migration 0009 have no `seq` and are never read. Turning
  export off keeps the cursors; turning it on again sends the backlog.
- **Errors (D108).** The exporter reports an HTTP refusal only as text (and counts 408 and 500
  as permanent), so the exporter is given an HTTP client of the shipper's whose transport
  records each answer's status. A permanent refusal (4xx but 408 and 429; or a 2xx partial
  success that rejected records, which would be rejected again) skips the batch: in one write
  transaction the cursor moves past it, `skipped_batches` rises with the error, and core.log
  gets a line, on every skip. Only the first skip after an accepted batch (the cursor's
  `refusing` flag was clear) also writes an `export.batch_skipped` audit event (tenant-level for
  executions, platform-level for the audit chain; no actor; `after` names the seqs, the status
  and the error), in the same transaction: an endpoint that refuses the audit stream for good,
  the skip events included, adds one event per episode, not one per round
  (`TestSkipEventOncePerEpisode`). Anything else (no answer, a timeout, 408, 429, 5xx, a 3xx: redirects are not followed,
  as they would carry the headers and records elsewhere) keeps the cursor, records the error,
  and backs off: from `interval`, doubling per failure, at most 5 minutes, each wait drawn
  between half and all of it. **Each stream backs off on its own** (the audit chain, and each
  tenant's executions): a round leaves out the streams that are waiting and ships the others,
  so one stream's failure never stops another (`TestFailingStreamDoesNotStopOthers`). The SDK's
  own retries are off (`RetryConfig{Enabled: false}`): the shipper retries with its cursor.
  The skip lines in core.log follow the one-line-per-kind-a-minute rule below; the exact count
  is the cursor's `skipped_batches`.
- **Size.** The shipper's transport refuses, unsent, a request body above 4 MiB as it would go
  on the wire (gzip-compressed); the exporter's own cap (on the uncompressed body, reported only
  as text) is switched off. A batch refused for size is halved until a part fits, which is sent;
  a single record that cannot fit (a long non-free-form value: denied requests are logged too)
  is skipped as a permanent refusal (D108), so the stream goes on (`TestOversizedRecordSkipped`).
- **One sanitiser for error text.** Every error text the export keeps or writes (the cursor's
  `last_error`, core.log, the skip event's `after`) goes through `errorLog.Redact`: known
  secrets and the redaction patterns masked, invalid UTF-8 replaced, every rune that is not
  printable (control, bidirectional, line separators, tag and other format characters) turned
  into a space, at most 500 bytes. The skip event's `after` image is built with
  `encoding/json`, so it is always valid JSON (`TestHostileRefusalText`).
- **Stop.** `Serve` stops the shipper after requests in flight finish: a batch in flight gets 5
  seconds to finish, then its request is cancelled; its cursor has not moved. The grace timer is
  injectable, so `TestStopIsBounded` ends it itself and fails, rather than hangs, if Stop does not
  wait for it or does not return after it.
- **Every exporter option explicit, so no `OTEL_*` variable changes anything:** the endpoint
  URL and its path, TLS (`nil` for http, so no certificate variable is read; for https TLS 1.2+
  with the system's roots plus `ca_file`), the headers, the timeout, gzip compression, the
  answer size cap (64 KiB), the exporter's request cap off (the transport's is used, above), no
  retries, and the HTTP client (proxy from
  `HTTPS_PROXY`/`NO_PROXY`, as the tool store's; never for loopback). The provider is given its
  attribute limits (128 attributes, no value length limit) explicitly too. **The resource**
  (`service.name` `tool-gateway`, `service.version`, `tg.mode`, `deployment.environment.name`
  when configured) is built schemaless from config and the build; the SDK merges
  `OTEL_RESOURCE_ATTRIBUTES` and `OTEL_SERVICE_NAME` into any resource a provider is given, with
  no way to stop it, so the shipper removes those two variables from the core's own environment
  before it builds the provider (no backend receives the core's environment beyond
  `runner.BaseEnv`), writing one core.log line per variable that was set, naming it, never its
  value; it refuses to start if a record's resource is not exactly the configured one (D105). `TestOTELEnvironmentChangesNothing` sets every such variable.
- **Records (D103, D106, D109).** Event names `tg.execution` and `tg.audit` (the record's
  event name and an `event.name` attribute); timestamp the execution's start or the event's
  time; severity INFO; the body a short summary. Execution attributes: `tg.seq`,
  `tg.execution.id`, `tg.trace_id`, `tg.tenant.id`, `tg.person.id`, `tg.session.id`,
  `tg.scope.id`, `tg.agent.kind` (the session's client kind), `tg.pack`, `tg.command`,
  `tg.connection.id`, `tg.environment.id`, `tg.backend_version.id`, `tg.target.kind`,
  `tg.target`, `tg.secondary_target.kind`, `tg.secondary_target`, `tg.operation`, `tg.risk`,
  `tg.arguments`, `tg.decision`, `tg.decision.source`, `tg.decision.reason`,
  `tg.policy_version.id`, `tg.rule.id`, `tg.whitelist_entry.id`,
  `tg.secondary_whitelist_entry.id`, `tg.status`, `tg.exit_code`, `tg.gateway_ms`,
  `tg.backend_ms`, `tg.result_bytes`, `tg.truncated`, `tg.cache_hit`; an empty one is left
  out. Never `request_hash` (a plain SHA-256 over every argument, free-form values included),
  the error text or a display name. `tg.arguments` is the redacted list the row holds with each
  free-form element replaced by `len=<n> hmac=<hex>` (n in UTF-8 bytes; a value joined to its
  flag because it starts with a dash keeps the flag: `--query=len=<n> hmac=<hex>`). Audit
  attributes: `tg.audit.seq`, `tg.audit.id`, `tg.audit.hash`, `tg.audit.prev_hash`,
  `tg.tenant.id`, `tg.person.id` (the actor), `tg.audit.action`, `tg.audit.object.kind`,
  `tg.audit.object.id`, `tg.audit.reason`; never `before` or `after`. A shipped event whose
  `prev_hash` is not the last shipped hash is still sent, with a line in core.log.
- **Free-form positions (D106).** The grammar knows which flags and arguments are free-form;
  `grammar.FreeFormPositions` rebuilds the list from the request's values as `Rebuild` does,
  refuses one that differs, and names the positions; the core stores them in
  `execution.free_form_positions` at insert. Should they ever be unknown for a parsed request,
  every position counts as free-form (logged), so nothing is shipped as text by mistake.
- **The HMAC key (D110).** 32 bytes from `crypto/rand`, made the first time export starts and
  never rotated, kept as hex in `<state>/secrets/export/HMAC_KEY` through the volume store's
  guarded file handling (0600 in 0700 folders, links refused, removal only through
  `internal/state`), with an exclusive create (`Volume.Create`: written whole to a temporary
  file, then hard-linked into place, which fails if the name exists), so of two cores starting
  together on a fresh state folder one makes it and the other reads it back
  (`TestKeyMadeOnce`, `TestVolumeCreateIsExclusive`); on a file system without hard links it
  falls back to the temporary-file-and-rename write, where the last writer wins. HMAC-SHA-256 over `tenant_id`, a zero byte and the redacted
  value, in hex. A malformed key stops the core with a message; the gateway never replaces it.
- **Headers (D105)** come from credential references in `config.yaml` (an env file in a folder
  `credentials.env_file_dirs` lists, and a variable), read before every request, so a rotated
  file is picked up (the exporter is rebuilt when a value changes); an unreadable one is a
  passing failure. A value written in `config.yaml` is refused with a message that does not
  quote it. Only `env_file` references are taken for headers (D105, settled
  after the first build).
- **Errors to core.log.** The SDK's error handler and logger (`otel.SetErrorHandler`,
  `otel.SetLogger`) and the shipper's own lines go through the one sanitiser (above), which
  also masks every header value of eight characters or more (and each such part of one) and the
  key, and one writer that writes one line per kind a minute, saying how many were held back. A
  shorter header value (a Loki tenant id such as `1`) is not masked, as it would mask that text
  everywhere; the exporter never puts a header value in an error.
- **Status.** `GET /platform/export/status` and `tg admin export status`, platform
  administrators only, a scope token refused: per stream the start, the position, the rows
  waiting, the last success, the last error (redacted) and the skipped batches; no header
  value, key or record.
- **Not built:** metrics, the core's operational log, a UI page, gRPC (D103, D104). Turning the
  key over or replaying history are not offered.
- **Tests:** `TestShipRecords`, `TestFirstEnableStartsAtNewest`, `TestDownThenUp`,
  `TestRestartMidBacklog`, `TestPermanentRefusalSkipped`, `TestHangAndBusyKeepCursor`,
  `TestOTELEnvironmentChangesNothing`, `TestSecretsAppearNowhere`, `TestTenantHandles`,
  `TestBackoffBounded`, `TestErrorLogRedactsAndLimits`, `TestStopIsBounded`,
  `TestSkipEventOncePerEpisode`, `TestKeyMadeOnce`, `TestHostileRefusalText`,
  `TestOversizedRecordSkipped` and `TestFailingStreamDoesNotStopOthers` (`internal/export`, against a fake OTLP receiver on the loopback address, with the test's
  clock); `TestVolumeCreateIsExclusive` (`internal/credential`); `TestExportMigration` and
  `TestExportCursors` (`internal/storage/sqlite`);
  `TestExportConfig` (`internal/config`); `TestFreeFormPositionsEveryPack` and
  `TestFreeFormPositionsRefuseAnotherList` (`internal/grammar`); `TestExportFromCore` and
  `TestExportStatusWhenOff` (`internal/core`).

Single-dash grammars and optional secrets (decisions D125 and D126, for Go CLIs such
as consul; pack-format.md sections 2, 3, 4.1 and 12; threat model A2 and C27). The consul
pack uses both ("The consul pack" below); the test pack `dash`
(`internal/packfixture/singledash.go`) and the fake pack's `OptionalToken` option exercise
them too.

- **Parsing a single-dash grammar (D125).** `grammar.Parse` takes a token that starts with a
  dash as a flag name up to the first `=`, `-name` or `--name` alike (the two-dash form is
  looked up as `-name`), exact, case included; there is no short-name branch, so `-abc` is
  the name `abc` and the "give each short flag separately" message never applies. `---name`
  and `--=x` are `unknown_flag`. Everything after the lookup is shared with the GNU style:
  forbidden, `gateway_only` and added flags, repeats, bools, a value that starts with a dash
  taking the next token, `--` and `-`. The rebuild writes `f.Long`, so it needs no change:
  `-name`, `-name=value` for a value that starts with a dash. The loader keeps the one-dash
  names in the grammar, refuses a `short`, a two-dash `long` and positional `arguments`
  there, and sets a flag's reference name to its long name without the one dash.
- **Where the dash matters elsewhere.** An argument constraint names a flag as the grammar
  writes it: `-name` in a pack whose grammars are all single-dash, `--name` elsewhere
  (`policy.ValidateConstraints`). An onboarding read's fixed arguments look `-name` up as a
  long name in such a grammar (`pack.onboardingArgsFrom`). The log's redaction
  (`redact.Args`) treats every element that starts with a dash as a flag name, in every
  grammar: in a rebuilt list a separate value or a positional never starts with one.
  `FuzzParse` and `TestFreeFormPositionsEveryPack` take the flag prefix from the grammar, and
  run the dash test pack beside every pack in `packs/`.
- **An optional secret (D126).** `connection.credential.optional_variables` are credential
  variables that need not be supplied. `Pack.RequiresNoCredential` is true when a pack
  declares them and requires nothing (no `variables`, no `one_of`). Only then may a connection
  go without a reference in docker mode: `applyConnection` skips the `credential_required`
  rule, `insertConnection` gives it the `host` reference (which holds nothing; the column is
  `NOT NULL`, so a connection always names a reference), `checkContainerCredential` accepts
  that `host` reference on an update, and the core's `credentialsFor` accepts it at run time
  and supplies no secret. Local mode changes too: such a pack never needed a reference
  there, and it still runs on the `host` reference (nothing supplied), but since the pack now
  has credential variables (`HasCredentialVariables`), a local connection may also name an
  `os_store` or `env_file` reference supplying them, and `runEnv` reads that reference and
  gives its values to the backend, where a CLI pack without credential variables takes only
  `host`. A reference that names an optional variable is checked and read as for a required
  one. The loader keeps optional variables beside required `variables` only: never with
  `variable_patterns` (no pack needs both, and set-up offers them one by one), `one_of`, or
  the isolated route's `secret_env` or `optional_env` (a pack with credential variables has
  no isolated secret, so a glab-like pack that gained an optional variable would run its
  docker-mode connections without the token `secret_env` names).
- **Set-up with an optional secret.** Onboarding's plan lists each with `required: false`;
  with no `variables` the credential step is `not_needed` ("no credential: X is optional and
  not given") and apply makes the connection on the `host` reference; a `provider` or `file`
  with no variable is `422 invalid_variables`; naming them makes a reference as for a
  required one. The pack is available on a core with no store offered (the person goes
  without), and naming a variable there is `provider_not_offered`. A connection made without
  them keeps that: naming one on a rerun is `choice_differs`, and rotate is
  `nothing_to_rotate` with how to add a token by hand. `tg connect` asks for each "(optional):
  y to give it, Enter to skip" when the plan requires no variable and has no choices; with
  none given it asks no provider and sets no secret; `--all` does the same per entry. For
  those answered `y` it reads the values (expiry, env-file mapping, hidden prompt) **before
  apply**, as the admin UI does, so Enter (or only white space) at one's hidden prompt leaves
  it out ("the connection goes without it"); with none left it applies with no provider or
  variables, and nothing is left half made. A pack that requires a secret is unchanged: its
  values are read after apply, and an empty answer stops the run before any secret is sent
  (the reference stays `secret_missing`). The
  admin UI shows a box per variable, unticked, and asks where to keep it only once one is
  ticked; the mock follows the core.
- **No empty or blank secret.** Checked while building: an empty
  value is refused wherever a secret is written. Decision D134: so is a value that is
  only white space (spaces, tabs), with the same message, in every place: `tg connect`'s
  hidden prompt ("no secret was typed", before anything is sent; for a chosen optional
  variable it means skip), `tg admin credential set` (from a terminal or a pipe), values
  `connect.yaml` maps from an env file (quoted `" "` included), the secret route (`422
  invalid_secret`, "the secret is empty"), the core's run-time check, the host import, the
  stores and the env file reader (all through `credential.CheckSecret`), and the admin UI's
  secret fields ("Type the value of X.") and the mock. An empty or blank answer for a
  required variable stops `tg connect` and leaves the reference without a secret
  (`secret_missing`), never with an empty one. A secret with spaces around other characters
  is kept as typed.
- **Tests:** `TestDashFixtureLoads`, `TestSingleDashGrammarRules`,
  `TestSingleDashOnboardingArgs`, `TestOptionalVariablesRules` and
  `TestNoShippedPackRequiresNoCredential` (`internal/pack`); `TestSingleDashCases`,
  `TestSingleDashHostile`, `TestSingleDashRebuild`, `TestGoFlagAgreesOnAcceptedCases`,
  `TestGoFlagAgreesOnGeneratedCases` and `TestTgIsStricterThanGoFlag` (`internal/grammar`);
  `TestConstraintsSingleDash` (`internal/policy`); `TestArgsSingleDash` (`internal/redact`);
  `TestOptionalSecretDocker`, `TestOptionalSecretRequiredStillRequired` and
  `TestOptionalSecretOnboarding` (`internal/core`); `TestConnectOptionalSecret`,
  `TestBlankSecretReadSecret`, `TestBlankSecretEnvMapped` and `TestConnectBlankSecretRequired`
  (`cmd/tg`); `TestBlankSecretRefused` (`internal/credential`);
  the mock's and the Add connection page's optional-secret cases (`ui`).

Host-target routing and connection settings (D133 and D140; pack-format.md sections 2, 3 and 13; data-model.md, `connection`; threat model A4, A20
and C28):

- **Host-target routing.** One mechanism for every pack whose `connection.host.target` is set
  (sqlcmd's and psql's `server`, twg's `site` and consul's `server`): a tenant may
  have several active connections of the pack in one environment (or, for twg, with none),
  each on its own host, and a command runs on the one whose host is the target it names. Two
  active ones on one host, compared with case ignored, are refused when a connection is
  created, moved or enabled (`409 connection_exists`, naming the host; `connectionExists` in
  `internal/admin/handlers.go`). Every other pack keeps one per environment, and two active
  ones written past the API are still refused at run time (123, "disable all but one").
- **The routing step** (`routeByHost`, `internal/core/route.go`). `chooseConnection` reads
  the environment's active connections; with one, it is the connection, before the parse,
  as before, and nothing below applies. With several, they are the candidates (sorted
  by name) with their pinned versions, all read in the request's one read transaction. After
  the pack's grammar check, the command is parsed with each distinct grammar of the
  candidates in turn, until one accepts it; refused by all, it is refused with the first
  grammar's refusal (120, source `grammar`, no connection recorded). The accepted parse's
  primary target of the host kind picks the candidate whose host equals it, case aside.
  Named none, or a host no candidate is on: denied, exit 121, source `gateway`, reason
  `connection_host: ...`, the exit the guide gives for policy and target refusals, with a
  message that names the environment's connected hosts (the tenant's own data): `denied:
  server other.example.test has no sqlcmd connection: tenant "x" has 2 sqlcmd connections in
  environment dev, one per server, on: sql1.example.test, sql4.example.test` (at most ten
  hosts, sorted, then "and N more"; "with no environment" for twg). Two candidates on one
  host (data the API refuses): 123, "disable all but one".
- **The grammar and version question.** The grammar depends on the connection's pinned
  version, and with several candidates the connection is known only after a parse. The
  answer: route with a parse, then parse again with the chosen connection's own grammar
  (with its settings, below), and use only that second parse for everything after; it must
  name the same host (`routeDisagrees`), or the request is denied (121, source `gateway`,
  "the command was routed to connection c by server a, but the grammar of that
  connection's backend version reads server b from it; nothing runs"). So a command is
  never checked under one version's grammar and run under another's. Chosen over requiring
  one grammar range across the candidates (which would refuse an environment while its
  pins are being moved) and over parsing with every grammar and requiring agreement (the
  second parse already is the one that counts). Today a pack has exactly one grammar
  (`Pack.Grammar`, until version selection is built), so every candidate resolves to it and
  the two parses always agree; the check is there for when that changes, and is tested on
  its own (`TestRouteDisagrees`). Two connections pinning different versions under the one
  grammar each run their own executable and record their own version, and one outside the
  grammar's range is marked unverified on its own records only (`TestHostRoutingVersions`).
- **Before policy and the whitelist, and why.** Routing comes right after the parse, before
  the write-class check (once the read-only rule), the command setting, policy, the
  whitelist and the scope, because
  those are decided under the chosen connection: a rule can match a backend version, and the
  connection's pinned version is the one that runs. So a host with no connection is refused
  by routing whether it is whitelisted or not (it has no connection to decide under), and a
  host that has one is then checked by policy and the whitelist exactly as with one
  connection. After routing, the connection host check (`hostTargetMismatch`) still runs and
  always agrees.
- **What is recorded.** A routed request's record names the chosen connection
  (`connection_id`), its environment and pinned version, as any other. A request refused
  before a connection was chosen records the environment and no connection. The request hash
  (`requestHash`) holds the pack, command, target and rebuilt arguments, not the connection:
  within an environment the target is the host, which names one connection, so two
  connections never share a hash for one command there (across environments they could, as
  before). The read cache key holds the connection id, its environment, upstream and
  credential reference (`resultKey`, `internal/core/cache.go`), so a result never crosses
  connections.
- **Help and the catalog** with several candidates show the grammar chosen at start (the
  pack's one grammar today), with the candidates' environment for the scope check.
- **Onboarding and `tg connect`.** Onboarding's connection for a pack whose host is a target
  is the environment's one on the request's `host` (`readSituation`): another host is a new
  connection beside the others (`create`, never `host_differs`, which still holds for every
  other pack), and with no `host` and several, plan's connection step is `needs_input` naming
  their hosts, apply refuses `missing_field`, and rotate, verify and targets take `host` and
  refuse `422 host_required` without it. `tg connect <pack> --env E --host H` therefore adds a
  connection when H is new (it needs `--name`: the default `<pack>-<env>` is the first
  one's); without `--host` the wizard shows the hosts, asks for one and plans again for it;
  `--rotate` takes `--host`. The status route has one item per connection in such an
  environment, each with its `host`; `tg connect --status` then adds a HOST column, and its
  next step names `--host`. The verify read runs on the connection's host (its target), so it
  routes to that connection; an explicit `target` of the host kind must be that host, case
  aside, or verify and targets refuse it (`422 invalid_target`, `explicitHostTarget`), so a
  read never runs on another connection than the one whose health and audit event it
  writes. A new host without `--name` is shown in the plan's
  connection step before apply: the default name is taken, so give `--name`. **Not built:** the mock's onboarding (UI) still keeps one
  connection per environment.
- **The hosts file** (`cmd/tg/connect_hosts.go`). A pack and environment may be listed again
  only on another host (the same host, case aside, is refused at load) and with a name of
  its own (the existing name rule refuses two default names). Whether the pack routes by host
  is the core's to say: before any entry runs, `tg connect --all` reads the integrations
  (`Pack.host_target`) and refuses the file ("Nothing was run") when a repeated pack does not
  route by host or is not loaded. Its summary then adds a HOST column, and an entry's
  "checks it again" command names `--host`.
- **Credentials.** Each connection keeps its own reference (one connection per reference,
  `credential_shared`); two references may name the same env file, so a second server with
  the same login maps the same file in `connect.yaml`. `tg connect --all` offers a typed
  secret again only for the same pack **and host** (`batchKey`), so a second server in the
  environment is asked its own, even when its login is the same: decided here, to keep a
  secret typed for one server from reaching another by a hosts-file entry (threat model
  C26); the env-file mapping is the way to give two servers one login without typing it.
  **Not covered:** sqlcmd and psql have no onboarding block (pack-format.md section 13), so
  they are still added with `tg admin connection add`; `tg connect` and the hosts file serve
  host-routed packs that have one (twg and consul).
- **Connection settings (D140).** A pack declares `connection.settings` (a closed list per
  setting, with a default that adds no flag), and a grammar's added flag names one
  (`added_flags[].setting`); the gateway then adds `--long=<value>` for a connection whose
  value is not the default. Data only: no setting is known to the core by name. Extending
  `added_flags` was chosen over a new mechanism: an added flag already is "a flag the caller
  can never give and the gateway puts in", and `gateway_value` is for MCP flags. The
  connection's values reach the parser (`grammar.ParseWith`), live on the request
  (`Request.Settings`) so the rebuild after argument constraints (`RebuildWith`) and the free
  form positions (`FreeFormPositions`) keep the flag, and are checked against the pack there
  and when written: the admin API stores only declared names with listed values
  (`Pack.CheckSettings`, `422 invalid_settings`), and a stored value the pack does not take
  stops the run (123, naming `tg admin connection update --settings`). Set with `tg admin
  connection add|update --settings '{"encrypt":"mandatory"}'` or the admin UI's field (a
  select per setting, the default marked); `--settings '{}'` clears them. The record's
  arguments show the flag, as it ran. sqlcmd's `encrypt` is the one setting so far.
- **Tests:** `TestHostRouting`, `TestHostRoutingConnectionRules`,
  `TestHostRoutingPackWithoutHostTarget`, `TestHostRoutingVersions`, `TestRouteDisagrees` and
  `TestEncryptSetting` (`internal/core`); `TestConnectionSettingsLoader` and
  `TestConnectionSettingsShipped` (`internal/pack`); `TestParseWithSettings` and `FuzzParse`
  with settings (`internal/grammar`); `TestConnectHostsFileRepeats`, `TestConnectSecondHost`
  and `TestConnectAllTwoHosts` (`cmd/tg`, on the fake pack's `HostTarget` option); sqlcmd's
  `encrypt` cases (`packs/sqlcmd/tests/commands.yaml`); the admin UI's second SQL Server
  connection case (`ui`).

Backend templates (decision D138; pack-format.md section 14; threat model A3 and A4):

- **The mechanism.** A grammar command may carry `backend`: fixed words, an endpoint of fixed
  segments and placeholders, and query parameters. Its rebuilt list is the words and one
  endpoint (`rebuildTemplate`, `internal/grammar/parse.go`), filled from the parsed values
  (or the values after argument constraints: `RebuildWith` goes through the same rebuild),
  each percent-encoded once (`EncodeComponent`, every byte but RFC 3986's unreserved ones),
  with an absent parameter or a false bool left out. Data only: the core knows no endpoint
  by name. The loader's rules (`backendTemplate`, `internal/pack/validate.go`) make the
  whitelisted target a segment of the endpoint, refuse free-form values, added flags,
  flags-only commands and MCP packs, keep `:` and the other separators out of the template's
  own text, and refuse a template that leaves a value the caller can give out of it. Chosen
  over a list of words with inline placeholders: a structured endpoint makes "one value,
  one segment or one parameter" hold by construction, and optional parameters need no
  syntax of their own.
- **glab's three reads.** `repo tree`, `repo file` and `repo search-code` run `glab api
  --method GET` on `projects/<repo>/repository/tree`, `.../repository/files/<path>/raw` and
  `.../search?scope=blobs`, with the formats `git-ref` and `repo-path` and a 200-character
  search text; risk low, medium and medium, and none among glab's default reads. No output
  flag of glab api is offered: what GitLab answers is what the agent gets, cut by the pack's
  output limit. Help prints the template as it runs (`Runs: glab api --method GET ...`,
  `internal/core/help.go`).
- **The catalog and review.** The template is in the command's `schema_hash`
  (`schemaCommand.Backend`, `internal/core/mirror.go`, omitted when empty so no earlier hash
  moved), not in the stored schema the admin API returns (as for added flags; the help text
  shows it). The pflag differential checks a templated list with glab api's own flags; the
  fuzz invariants check it against its template and glab's reading of it.
- **The fake backend** echoes `api` as it echoes `mr`, `ci` and `repo`, so a core test sees
  the exact list (`TestGlabTemplates`).
- **Hardening (D138).** The glab pack's `environment.never` gained the variables that would
  move glab to another repository or host, sign it in another way or make it print what it
  sends (pack-format.md section 14); `repo-path` refuses Unicode format characters and
  look-alike slashes and dots and is bounded in bytes; an encoded endpoint over 4096 bytes
  is `out_of_range`; the pflag differential supplies a templated command's required flags,
  so its other flags are probed too.
- **Tests:** `TestShippedTemplates`, `TestTemplateLoader`, `TestGlabNeverVariables` and `TestTemplateFormats`
  (`internal/pack`); `TestTemplateFormats`, `TestEncodeComponent`, `TestTemplateRebuild`,
  `TestTemplateHostile`, the pflag differential's and `FuzzParse`'s template checks
  (`internal/grammar`); `TestGlabTemplates` and `TestCommandHashesUnchanged`
  (`internal/core`); 101 cases in `packs/glab/tests/commands.yaml`.

The consul pack (decisions D125, D126, D131 and D133; pack-format.md section 15;
guide.md, "Consul"; threat model A21):

- **The address is the target flag, not a variable.** consul's `connection.host` has
  `target: server` and no `env`: the command's `-http-addr` is rebuilt like any flag, so
  consul gets `-http-addr <host>`, the value the parser checked (`hostname`), the whitelist
  allowed and routing matched to the connection; the gateway sets no `CONSUL_HTTP_ADDR`, so
  consul never has two addresses to choose between. consul reads a bare host as
  `http://<host>` on port 80 (consul v2.1.1, `api/api.go` 477 and 738-771, 1064-1068); the
  one variable that would switch it to https, `CONSUL_HTTP_SSL`, is under `never`. Chosen
  over `connection.host {env: CONSUL_HTTP_ADDR, target: server, scheme: http}`, which would
  have set the variable as well as the flag the grammar rebuilds anyway.
- **Several Consuls per environment (D133).** One consul connection per Consul, several in an
  environment, picked by `-http-addr` (host-target routing, above). The datacenter is a D56
  secondary target under the server, required where consul would otherwise use its agent's
  own (`catalog nodes`, `catalog services`), and not taken by `catalog datacenters`, whose
  `?dc=` would let it pass an exact datacenter entry while listing every datacenter.
- **No token over http (D126, D131).** `CONSUL_HTTP_TOKEN` is the pack's only credential
  variable and is optional, so a connection may have none in either mode (the `host`
  reference). Nothing refuses a token on a consul connection; the onboarding help and the
  guide advise against a token on a Consul reached over plain http (consul reads a bare host as http).
- **Two formats** (`consul-datacenter`, `consul-name`, `internal/grammar/formats.go`): a
  datacenter as Consul names it, and a node or service name that consul puts into its URL
  path, with nothing that could reach another endpoint.
- **Not shipped as a program:** tg carries the pack, not `consul.exe`; the person installs
  consul 2.1.1 and puts it on `PATH`. Local mode only for now: the image and
  `docker/tools.lock.yaml` have no consul, so a core in a container refuses its commands.
- **Tests:** `TestConsulPackOnTheFake`, `TestConsulHostRouting` and `TestConsulOnboarding`
  (`internal/core`, on a copy of the pack run by the fake, which echoes `catalog` and
  `members`); `TestConsulFormats` and the goflag differential check over the pack's cases
  (`internal/grammar`); `TestShippedOnboarding` and `TestNoShippedPackRequiresNoCredential`
  (`internal/pack`); `TestExampleHostsFileConsul` (`cmd/tg`); the pack's own cases
  (`packs/consul/tests/commands.yaml`).

Environment lists and the switch per environment (decisions D142, D143 and D145;
data-model.md section 27 for storage). Built in steps: storage holds the lists and the
per-environment switch rows, and evaluation reads them. The admin API, bundle, CLI and UI
still take and show one environment:

- **Rules and entries match by membership.** A rule or whitelist entry with a list matches a
  request only in one of its environments; with none, in any environment or none
  (`policy.InEnvironments`). A listed row with no ids, which only a hand-made row can be
  (the API, the bundle and `storage.WriteVersion` refuse one), fails closed as a version
  range that cannot be evaluated does: a deny rule matches every request, an allow rule and
  an entry match none. Deny beats allow inside a layer whatever the lists, and every
  matching allow's constraints and limits still apply.
- **Scopes.** A scope that lists environments holds a request for a pack with environments
  to one of them (`scope <id> allows only environments <ids>`, or `environment <id>` for
  one); packs without environments ignore the list; a listed scope with no ids allows
  nothing for any pack (`policy.ScopeEnvironmentRefusal`, shared by `CheckScopes`, the
  catalog and help, and the target line of a `target_missing` refusal). A chain holds a
  request to the intersection of every listing scope's list (`chainEnvironments`): with one
  environment in common it chooses the connection when the request names none; with
  several it chooses none and exit 123 says `this scope allows environments dev, test: name
  one with --env` (labels), from exec and from help alike; with none in common nothing runs,
  for every pack, packs without environments included: `scopes <ids> share no environment, so they allow nothing`
  (`policy.ChainEnvironmentRefusal`, checked by `CheckScopes`, the catalog and help, the
  target line and the caller's policy view).
- **Scope creation.** A child's environments must be within every listing scope above it
  (a subset of their intersection, `wider_than_parent` naming the scope and its list); a
  child that names none takes the intersection, and is refused when it is empty. The
  command, switch and whitelist checks run once per environment the new scope lists, and
  every one must pass; the refusal names the environment when there are several. A scope
  with no list is checked with no environment, as before.
- **The switch per environment (D142).** `policy.CommandSwitch(rows, env)` decides from a
  command's rows: the row for the request's environment, else the row for every
  environment, else off. A request with no environment (a pack without environments, or a
  connection with none) sees only the every-environment row. The command's review is
  checked after the switch whichever row decided: an environment row never skips it.
  `commandUsable` takes the environment, so exec, help and the catalog agree per
  environment (D58). The refusal's reason names the deciding row by id
  (`command_setting: fake echo is not enabled (setting for environment <id>)`, `(setting for
  every environment)` or `(no setting)`); the person's message names the environment by
  label with the fix (`... is not enabled in tenant "t" in environment uat; a tenant
  administrator enables it there with: tg admin command enable fake echo --env uat --reason
  "<why>"`; the CLI's `--env` there comes later). Rejected: one switch with
  per-environment deny rules (D142).
- **The ceiling warning.** `CeilingAllows` takes the tenant rule's list: a platform allow
  counts when the lists meet (or either has none; a listed allow with no ids never counts),
  a deny only when its list covers every environment of the tenant rule's (none covers
  only none; a listed deny with no ids covers everything).
- **The simulator** adds `command_setting {environment_id, enabled, row: environment|every|none}`
  (null when the request was refused before the switch) and `rule_environments` (the
  deciding rule's list, null for none); `tg admin policy test` prints `command setting:
  enabled (row for uat)` and `rule: <id> (environment uat)` or `(environments dev, test)`.
- **Views.** The admin and caller views, the bundle export and the
  import plan still carry one environment per row (`storage.OneEnvironment`, marked
  in the code). A row they cannot carry, a list of two or more or a
  hand-made listed row with no ids, is refused with an error naming the row (500 `internal`,
  the row named in core.log), never written or shown with no environment, which would read
  as every environment. So the simulator refuses a decision whose rule lists
  two environments, and a scope that takes two from a hand-made parent is not created; a
  scope's audit image carries the whole list instead (`scopeAuditImage`), so revoking such
  a scope is never refused. The export also refuses (500, the row named in core.log) while
  the tenant has any switch row for one environment: written with the every-environment
  rows alone, "on, but off in uat" would come out on everywhere.
- **Tests:** `TestEnvironmentListRules`, `TestCheckScopesEnvironmentLists`,
  `TestCommandSwitchPrecedence`, `TestEnvironmentListHelpers` and `TestCeilingAllows`
  (`internal/policy`); `TestCommandUsablePrecedence`, `TestEnvironmentListRulesDecide`,
  `TestEnvironmentListExportRefusesTwo`, `TestExportRefusesEnvironmentSwitch`,
  `TestScopeChainNoCommonEnvironmentWithoutEnvironments`, `TestSwitchPerEnvironment`,
  `TestSwitchWithoutEnvironments` and `TestScopeEnvironmentLists` (`internal/core`);
  `TestE2EPolicyTestSwitchAndRuleEnvironments` (`cmd/tg`); `TestEnvironmentListsMigration`
  with two policy versions (`internal/storage/sqlite`).

Writes (decisions D146 to D149; threat model A22 to
A24, B10 and C29; pack-format.md section 16; data-model.md section 28). Planned in steps: the parser
and loader, storage and the whitelist, the core's write class, the `glab mr create`
grammar and fake, then the UI. **Built:** the parser and loader, storage and the
whitelist (migration 0011, the write whitelist and its API, CLI and bundle rules;
section 9, "Writes", and data-model.md section 28) and the core's write class (`internal/core/writes.go`, on the fixture pack `wr`) and the first shipped write, `glab mr
create` (the glab grammar from glab v1.115.0's source, `GITLAB_HEAD_REPO` in the
pack's `never` list, the pack's write token text, the fake backend's `mr create` as glab
prints it with a trip-wire for every flag of glab mr create tg never passes, long and short
forms, the D152 repeat caps (`max_count`), and `TestGlabMrCreate`
running the real pack on the fake). **Not yet:** the UI shows none of it, and no
write has run against a real GitLab, and whether the installed glab matches v1.115.0 is not checked.

- **Config.** `writes: {enabled: [glab]}` in `config.yaml`, default empty, decoded strictly
  (pack ids, each once) and read at core start. A named pack must be loaded, be a
  command-line pack (adapter `cli`: MCP writes are not designed, and the `result` block is
  for CLI packs only) and have at least one `operation: write` command, or the core does not
  start (`checkWrites`).
  `core.log` says at start which packs have writes on ("writes: on for packs ..." or
  "writes: off for every pack"). When the set differs from the one the last `config.writes`
  audit event recorded (platform-level, object `config`/`writes`, before and after
  `{"enabled": [...]}` sorted), a new event is written; with no event yet, only when the set
  is not empty.
- **Enable rules.** A write command can be enabled only when its pack is in the set and the
  command is reviewed (as for every command), and **a reason of at least 8 characters is
  required** for a write (D149, overriding D54 for writes: `422 reason_required`); a write
  of a pack not in the set is `409 operation_not_available`. The `command.enable` audit
  image carries `operation`. Bundle import, onboarding and the personal policy file never
  enable a write (they pass no set, so `enableRefusal` refuses every write; the one-time
  policy.yaml import enables reads only), a bundle's `access: write` entry is refused, and an
  export never writes a write switch: it leaves each out and counts it
  (`write_switches_skipped`; `tg admin policy export` says so on standard error). The rules
  travel: a rule is not a switch.
- **Scopes.** A scope never covers a write: a write under a scope token is denied (121,
  source `scope`, "a scope never covers a write"), and a wildcard pattern (`glab mr *`) is
  created as before but skips writes, so it is never refused for covering one and never
  grants one. A pattern that names a write exactly, or a wildcard that covers only writes, is
  refused (`403 wider_than_parent`).
- **`--head` from `--repo`.** glab resolves the head project of `mr create` from the git
  remotes of its working folder, and the core runs backends in `TG_HOME/work/run-*`, which
  a `TG_HOME` inside a checkout would change; so the grammar adds `--head` equal to the
  checked `--repo` (`added_flags[].from`, pack-format.md section 16) and `--yes`, and the
  pack's `never` list holds `GITLAB_HEAD_REPO`. The backend's environment is an
  allow list (`runner.BaseEnv`, the pack's `set` and `pass`, what the gateway fills), so
  the core's own variables never reach glab; the `never` list stops the pack from setting
  or passing one. It holds every variable glab v1.115.0 reads that
  can change the host, protocol, TLS, credentials, user, git remote or repository, or that
  names or starts another program (editor, browser, the Duo and Orbit helpers), derived
  from glab's config schema (the derivation is in `packs/glab/pack.yaml`;
  `TestGlabNeverList` fails if one is removed, `TestGlabMrCreate` sets them all in the
  core's environment and checks glab's has none but the connection's `GITLAB_HOST`).
- **A project path that starts with the host.** glab reads `HOST/GROUP/PROJECT` when the
  first segment is its default host (`GITLAB_HOST`, glrepo/repo.go). `project-path-write`
  refuses a dotted first segment; for a connection host with no dot (`gitlab`), the core
  denies a write whose `project-path-write` value's first segment equals the connection's
  host name, case aside and without the port (121, decision source `gateway`, reason
  `connection_host: a write's project starts with the connection's host`;
  `writeHostSegment`, checked right after the write class, before the switch and policy;
  two-segment paths included; `TestGlabWriteHostSegment`). Reads are unaffected.
- **Result reference.** The command's `result` block (pack-format.md section 16) gives a
  `stdout_url` path template and a `ref` template. On exit 0 with standard output exactly one
  line (one line feed, or CRLF, at its end, or none) of printable ASCII with no space, `%`,
  `?`, `#` or `\`, an https URL with no user, query or fragment, the connection's host
  (case aside; a host with a port must match it with the port), and a path equal to the
  template with `{id}` 1 to 10 digits and every other placeholder the command's own checked
  value (exactly, case included), the core fills the execution's `result_ref`
  (`group/project!42`) and `result_url` before the row is inserted (rows are insert-only);
  otherwise both are empty and the output is returned as it is (`resultOf`).
- **Stopped writes.** A write that times out, reaches the output limit or is cancelled adds
  the gateway's message: "<pack> <command> was stopped before it finished, so what it was
  making may exist: check with tg <pack> <check_with> on <kind> <target> before running it
  again", naming the read the result block's `check_with` gives, or "check before running it
  again" with none.
- **Execution log.** A `content` value is logged as `[content: N bytes]` in the arguments
  (`--flag=[content: N bytes]` for a value joined to its flag) at both places `decide` sets
  the arguments (`logArguments`), and as a `content` element (flag, bytes, `sha256:` digest)
  on the row; `request_hash` still covers the full text. Should the positions ever fail to
  match, no argument is logged (`[arguments withheld: content]`). The OpenTelemetry export
  ships `tg.content` as flag, length and HMAC over the row's digest (never the digest
  itself) and `tg.result_ref`, never `result_url` (threat model C25). The API's `Execution`
  and `tg history` (as `[made group/project!42]` after the reason) show the result.
- **Tests:** `TestWriteClassRules`, `TestWriteClassRuns`, `TestWriteClassResults`,
  `TestWriteResultOf`, `TestWriteClassTimeout`, `TestWriteClassSwitchAndEnable`,
  `TestWriteClassScopes`, `TestWriteClassProduction`, `TestProductionFlagFailsClosed`,
  `TestWriteClassOperationDrift`, `TestWriteClassNeverImported`,
  `TestWriteClassDocker`, `TestWritesConfigChecked`, `TestBadTextNeverReachesAnExport`,
  and for the shipped write `TestGlabMrCreate`, `TestGlabNeverList`,
  `TestGlabWriteHostSegment` and `TestFakeMrCreateTripWire`
  (`internal/core`); the glab pack's `mr create` cases (`tg packs check`) and the pflag
  differential check of them (`TestPflagAgreesOnAcceptedCases`,
  `TestPflagAgreesOnGeneratedCases`, `internal/grammar`); `TestWriteNeedsExactAllowAtEveryLayer`,
  `TestWriteProductionNeedsListedRule`, `TestWriteEntryNotExactFailsClosed`, `TestMatchRule`,
  `TestCeilingAllows` (`internal/policy`); `TestResultBlock`,
  `TestOperationsAgreeAcrossGrammars`, `TestMaxCountRules` (`internal/pack`); `TestMaxCount`
  (`internal/grammar`, D152);
  `TestWritesSection` (`internal/config`); `TestExecutionResultColumns`
  (`internal/storage/sqlite`); `TestShipWriteRecord` (`internal/export`).
- **What followed without rework.** Approvals were reserved here (section 9): the
  `approval` effect, a step after limits, a third outcome of the write gate, and an exit
  code 125 beside 120 to 124; `request_hash` already binds the text. **Built (D153):** section 9, "Approvals". **Files (`tg-file:<n>`, D148) built:** the "File transfer" bullet of the block below.

Twg writes (decision D153; **being built: the secondary write entries and kind
`page`, approvals (section 9, "Approvals") and file transfer are built (marked below); the
twg write grammar and the UI are not in the code yet, so no shipped
pack has a file flag**; threat model A25, A26, B11 and C30; pack-format.md section 16; data-model.md section 29).
Jira and Confluence writes run on the write class above, with approvals (section 9) and file
arguments. Planned in steps: the secondary write entries and kind `page`; approvals; file transfer;
the twg write grammar, fake and tests; the UI;
then a full test run and a run against a real instance.

- **Which twg commands.** `jira workitem create`, `transition`, `comment create`, `comment
  update`, and `confluence content create` and `update`; `jira workitem update` follows a
  recapture of its help (a capture of twg 1.4.6 had it empty). Every write is risk
  high, `cache_seconds: 0` and has a required target. Left out: delete, trash, purge, move,
  archive, clone, bulk, permissions, restrictions, status, set-owner, public-link, approvals.
  Jira first cut (D153): summary, description, type, priority, labels (at most 20) and one
  assignee; reporter, parent, `--field` and `--fields-json` and the visibility flags are
  refused, so a transition that needs fields fails until `--field` is designed. Confluence
  bodies come from files only: inline `--body`, `--edits` and the header-image and context
  flags are refused.
- **Gateway flags.** The gateway adds `--yes` only on Jira create, content create and content
  update (the only commands that have it), and `-o json --output-summary none` on every
  write; the caller may not give `--yes`, `-y`, `-o`, `--output-summary`, `--select` or
  `--agent-fields` on a write. `jira workitem transition` is read-only in twg without
  `--transition-id`, so the write grammar requires it. The pack's `never` list gains
  `TWG_AGENT_DEFAULTS` and `TWG_MODE`.
- **Secondary write entries and kind `page`. D153 (built):** secondary write entries (Jira
  project key, Confluence page id, with `--parent <site>`) are exact at tenant, tenant profile
  and platform profile; `*` only in the platform's whitelist for tenants. A write in a site
  needs a site write entry and a project or page write entry at every layer. A stored entry
  that breaks the rule counts as an entry and matches nothing. A write naming no project or
  page is refused (`missing_secondary`) and is also denied by the evaluator. A refused
  secondary write pattern is `422 invalid_pattern`. Design as first written: A write on a Jira project or a Confluence page
  needs a write entry inside the site: new secondary kinds `project` (the Jira project key,
  from `--space`, `--id` or `--issue-id`, format `jira-project`, an issue key giving
  `missing_secondary`) and `page` (a Confluence page id from the positional id or
  `--parent-id`, format `confluence-id`), with parent kind `site`. Secondary write entries
  are exact keys or page ids at the tenant, and `*` only in the platform's entries for
  tenants; D149's check runs in the secondary level too and fails closed. `tg admin whitelist
  add --pack twg --kind page --parent <site> --pattern <id> --access write`. A content create
  acts on its required `--parent-id` page; `--space-id` is accepted as given if a check
  against a real instance shows Confluence refuses a parent in another space.
- **File transfer (D148 built into the client). Built:**
  `internal/xfer` (the rules both sides share: placeholders, kinds and extensions, name and
  path-part checks, the text and JSON checks, `ReadFile`), `internal/client/files.go` (the
  table, the roots, reading, saving outputs), `internal/core/files.go` (matching, checking,
  placing, reading back), the `file` type in `internal/pack` and `internal/grammar`, the
  fake's file side (`internal/fakebackend`) and the wr fixture's `confluence page put` and
  `confluence page get` (`internal/packfixture`). No shipped pack has a file flag until the
  twg write grammar (`TestShippedFileRowsMatchTwg` says so and skips until then). A table
  compiled into the client (never
  taken from the core, a plan or a pack: threat model C14) names, per pack, command, flag
  (long, short and `=` forms), direction, kind and size limit: `confluence content create|update
  --body-file` (in, text), `content update --edits-file` (in, json) and `content get|update|create
  --output-file` (out, json or html; D51 is amended only for the paths this table names)
  (`client.ShippedFileRows`; tests add the wr fixture's rows through a hook, the client's
  `FileRows` and cmd/tg's `fileRows`, set only in the test binary). A test checks the
  table against the shipped twg grammar. The roots are the working folder and
  `%TEMP%\tg-files` (Linux `$TMPDIR/tg-files`; tg never makes it, and a `tg-files` that is a
  link or junction is no root); the working folder is refused as a root when it
  is the profile folder or a folder above it, a drive root, `TG_HOME` or a folder above it, or
  the client's folder, and when it lies under the profile with a
  part between the profile and it that starts with a dot or is a short name: the profile's own
  `.docker`, `.ssh`, `.aws`, `.claude`, `.vscode` or `CLAUDE~1`, or `<profile>\sub\.hidden`
  ("it is inside a dot folder of the profile ..."), so `cd ~/.docker; tg ... --edits-file
  config.json` never reads the registry's credentials. A dot part above or outside the
  profile is no reason: a worktree under a repository's `.claude\worktrees` (outside the
  profile) stays a root. `tg-files` is held to the same rule. The profile comes from the
  system, never from `USERPROFILE` or `HOME`, which the caller sets: on Windows the process
  token's profile folder (`GetUserProfileDirectory`), elsewhere the passwd entry of the
  process's user id (`user.LookupId`, not `user.Current`, which falls back to `$HOME`). When it
  cannot be had, the working folder is no root ("the profile folder cannot be had from the
  system ..."), and `tg-files` is one only if no part of its real path is a dot part or a short
  name, since where the profile lies cannot be told. Tests set the profile directly, never
  through the environment. Every one of these is judged on real paths: each
  root, the profile, `TG_HOME` and the client's folder is taken both as given and by its real
  path, read from an open handle (`xfer.RealDir`, `xfer.FinalPath`: every junction, link and
  short name resolved; Windows `GetFinalPathNameByHandle`, Linux `/proc/self/fd`), so a working
  folder reached through a junction (`C:\Documents and Settings\<user>`) is still the profile;
  a root whose real path cannot be had is no root. The `os.Root` is opened on the root's real
  path, and the file opened for reading, the temporary file of an output and the output's
  folder right before the rename are each checked again from their own handle: the real path
  must lie inside the root's real path with no part that is a dot or short name and nothing
  under `TG_HOME` or the client's folder, else the file is refused ("its real path, read from
  the open file, is not a plain path inside its root ..."); a real path that cannot be had is
  refused too (fail closed). On Windows `os.Root` itself does not cross a junction inside the
  root; elsewhere it follows a relative link that stays inside the root, and the real-path
  check is what refuses it. **Residual:** between the output folder's last check and the
  rename itself, `os.Root` still follows a relative link inside the root, so in that window an
  output may land in a dot folder, or in `TG_HOME` or the client's folder when either lies
  inside the working folder; the rule against a root in the profile's dot folders closes the
  likely cases (threat model A26). The client matches the command by the longest run of leading words
  its table has for the pack's word, and finds the flags in the arguments up to `--`; a file
  flag given twice, more than 8 files, or a caller argument (or `--flag=` value) that starts
  with `tg-file:` or `tg-out:` is refused. A refusal by the client is exit 120 with a `tg:
  refused (file): <flag>: <rule>` line and never reaches the core; the path and the content
  are never quoted.
  - **Refused input:** a UNC or device path, `\\?\`, a drive-relative path, a `:` in a segment
    (alternate data stream), a short (8.3) name (a `~` and digits at the end of a part or
    before its extension, such as `CLAUDE~1`, `PROGRA~2.TXT`: refused by its shape on every
    platform, on purpose, since a dot folder's short name has no dot and would pass the dot
    rule; a path typed absolute is checked for it only below its root, since a temp folder is
    often a short name), reserved device names (refused by name on every platform, whatever
    `os.Root` does: `CON`, `NUL`, `COM0`-`COM9`, `LPT0`-`LPT9`, `CONIN$`, `CONOUT$`, `CLOCK$`, with
    any extension), a part ending in a dot or a space, a control, bidirectional or invisible
    character in the path, any link or junction at any segment (each segment looked at with
    Lstat; on Windows any reparse point), a
    file with more than one hard link, a file that is not regular, anything under `TG_HOME` or
    the client folder, a segment that starts with `.` (`.env`, `.git`, `.ssh`, and so `..`), and
    an extension the flag's kinds do not take (in: `.html .htm .md .txt` are text, `.json` is
    json). The file is opened once inside `os.Root` (`xfer.ReadFile`): looked at with Lstat,
    opened, the open handle checked to be the very file looked at (`os.SameFile`, so a file
    swapped in between is refused, while the old file still exists: one removed and replaced
    may get its freed inode, as Linux gives at once, and pass; a swapped-in file is in any case
    held to every other rule, a regular file with one hard link whose real path lies inside the
    root with no dot or short-name part, so inode reuse gives nothing those checks do not
    already refuse) with one hard link, its size taken from the handle, read
    through a limit of the size plus one, and refused if it grew or shrank. Text must be valid
    UTF-8 with no NUL and no control character but TAB, LF and CR; a
    bidirectional control is refused, other invisible format characters are allowed (page emoji
    use zero-width joiners) and shown escaped by `tg approve`. JSON must parse as one value, at
    most 32 deep. The core checks the text rules again on the bytes it receives.
  - **Wire.** `ExecRequest.Files` is a list of `{index, flag, direction, name, sha256, bytes,
    data}`: `data` is the file's bytes as base64 (encoding/json's form for `[]byte`, as
    `ExecResponse.Stdout`); a file the backend writes is an element too, with direction `out`,
    its name (for its extension) and no data. The
    argument carries a placeholder, `tg-file:<n>` (in) or `tg-out:<n>` (out), `n` 0 to 7 with no
    leading zero, and the client
    refuses a caller argument that already starts with either. `ExecResponse.Files` carries
    `{index, sha256, bytes, data}` for outputs. The core accepts a placeholder only at a flag
    whose grammar type is `file` with the same direction (the parser refuses one in any other
    flag, positional, content value or hint, and anything but a placeholder at a file flag, so a
    client that does not know a flag, and sends the path, is refused `bad_format`), and
    refuses (exit 120, `refused: file`) more than 8 files, a placeholder elsewhere, a file
    without a placeholder, a placeholder without a file, a repeated index, an index out of
    range, a file whose flag or direction is not its placeholder's, a name the client would
    not send or a kind the flag does not take, a file over the flag's `max_bytes`, a size or
    hash mismatch, text that breaks the rules, and data for an output. A rule's argument
    constraint may only forbid a file flag (`values` or `fixed` refused, as for json). A
    request with files never shares a run or a cached result.
    In `run`, after the run folder is made, it writes `in-<n>.<ext>` and substitutes the path
    (only after the program's own leading arguments, each placeholder exactly once; the
    command line's length is checked again with the paths), and reads `out-<n>.<ext>` back
    through `os.Root` with `xfer.ReadFile` (a plain regular file with one hard link, within the
    flag's `max_bytes` and the pack's `max_output_bytes`, whichever is less); a missing or
    refused output is a message to the caller, not a file. The run folder is removed by
    `state.RemoveTree`.
  - **Output on the client.** Only to the path that came from the caller's own arguments, inside
    the roots, with one of `.json .html .md .txt` that the flag's kinds take (`.json` json,
    `.html` html, `.md .txt` text), no dot segment, in a folder that exists, written to a
    temporary file and renamed in the same folder (through `os.Root`, the path looked at again
    before writing and before the rename); replacing a regular file is allowed, a folder, link,
    junction or device is refused, and a path the core names is never used: a returned file is
    written only for an index the caller's arguments gave an output, after its size and SHA-256
    are checked. An output that cannot be written is a `tg: refused (file)` line, and a run that
    otherwise exited 0 then exits 123. So is an output the command asked for that never came
    back (the backend wrote none, or the core refused what it wrote): "no file came back from
    the backend, so nothing was written; a file already at that path is not this run's output"
    (the core's own exit stays the backend's; the client makes it 123). Only when the command
    exited 0: a command the core refused, one waiting for approval, or a backend that failed,
    with no file back, ends with its own exit and no word about the output. An older file at that
    path is left as it is, never removed, and never reported as the result.
  - **Limits.** 2 MiB per file; the exec body limit is 8 MiB only on `/exec` with files and
    1 MiB otherwise (refused above 1 MiB after decoding, counted as the body is read); help and
    stop refuse files. Base64 makes bytes a third larger, so the 8 MiB body holds about 6 MiB of
    files: three files of 2 MiB fit, not the eight a request may name; a body over the limit is
    refused (400), so too many large files fail closed.
  - **Log.** A file is logged as `[file: N bytes]` (an output as `[file: output]`) in the
    arguments, and its row in `content` gains `file`, `name` and `direction` (an output's size
    and SHA-256 are what came back); the export ships a length and an HMAC (D106) and
    ` file=in` or ` file=out`, never text or the name. `request_hash` gains `files` (index, flag,
    SHA-256, size, name; an output's SHA-256 and size empty) only when there are files, so every
    earlier hash is unchanged (`TestRequestHashWithoutFiles` pins one): a changed file, or the
    same file under another name, is a new approval request. A pending request keeps each file
    the backend would read under `TG_HOME/approvals/<id>/` with the content values
    (data-model.md section 29); `tg approve` shows each file's flag, name, size and SHA-256 and
    pages its text, and names a placeholder argument by what it stands for.
  - **The loader** (pack-format.md section 16) takes `type: file` with a `file` block only on
    a CLI pack's flag: a file going in only on a write, a file coming out on a read or a write,
    never on an execute or a deploy (following `side_effect_free`'s precedent; an execute's
    file is a separate design).
  - **Tests:** `TestFilesRun`, `TestFilesRefused`, `TestFilesBodyLimit`, `TestFilesOutputs`,
    `TestFilesApproval`, `TestRequestHashWithoutFiles` (`internal/core`); `TestAttachFiles`,
    `TestAttachRefused`, `TestWorkRoot`, `TestWorkRootThroughJunction`,
    `TestSwapToJunctionBeforeOpen`, `TestSwapOutputFolder` (on Windows, where `os.Root` refuses
    the junction first, both also call the real-path check directly on a handle opened through
    it), `TestWorkRootProfileDots`, `TestProfileFromSystem`, `TestShortNames` (Windows; skipped
    on a volume with 8.3 names off), `TestSaveOutputs`, `TestShippedFileRows` (`internal/client`); `TestParsePlaceholder`, `TestSegments`, `TestCheckName`,
    `TestCheckContent`, `TestReadFile` (`internal/xfer`); `TestFileFlags` (`internal/pack`);
    `TestFilePlaceholders` and the wr fixture's file cases (`internal/grammar`); `TestE2EFiles`,
    `TestShippedFileRowsMatchTwg`, `TestApproveShowsFiles` (`cmd/tg`).
- **Result.** The `result` block gains the form `json_ref` and `json_url` (pack-format.md section
  16): standard output must be JSON of bounded depth and size, and the reference is accepted
  only when it matches the command's format (a Jira key in the whitelisted project; a page id
  and version). twg's real output paths are not yet verified against a real instance.
- **Not yet verified against a real instance:** that Jira or twg refuses a comment that does not belong to
  the named issue (otherwise the project check can be got round); that Confluence refuses a
  parent outside `--space-id`; that `--dry-run` creates no version; twg's JSON for each write
  and whether a piped `-o json` prints a YAML envelope.

## 11. Performance

Vendor CLIs typically take one to three seconds to start, and a real command costs more.
The backend's own start-up is therefore the floor for a CLI-backed
command, and the design aims to add as little as possible on top and to avoid the backend
entirely where that is safe.

- **Thin client.** It does no parsing and loads no catalog: connect, send, print. A native
  binary typically starts in around 10 ms (to be measured once scaffolded).
- **Warm core.** Catalog, grammars and compiled policy stay in memory. The local core
  starts on first use and stays up while in use.
- **Help and search without the backend.** Both are answered from the grammar.
- **Warm MCP servers.** The core keeps each server running and reuses it, so an MCP-backed
  command costs a round trip, not a process start. Idle servers are stopped.
- **Read cache.** A command marked cacheable in its grammar (describing a Salesforce
  object, listing projects) is served from a short-lived cache. The cache key includes the
  connection and the identity, so nothing crosses tenants or people. Built
  (section 10.1, "Read cache and in-flight sharing").
- **In-flight sharing.** Identical read commands issued at the same moment by the same
  identity share one execution. Built for cacheable commands only.
- **Bounded pools.** Each backend has a concurrency limit, so twenty agents cannot start
  twenty copies of `sf` at once.
- **Streaming.** Output is passed through as it arrives and cut at the limit, not held in
  memory.
- **Logging off the hot path.** Execution records go through a durable local queue and are
  written in batches. A write operation waits for its decision record to be safely queued
  before it runs.
- **Budget.** The gateway's own overhead per command should stay under 50 ms in local mode,
  not counting the backend. This becomes a tracked metric.

## 12. Admin API and UI

- **One API.** A versioned REST API (`/api/v1`) with an OpenAPI description serves the
  browser UI, the `tg admin` commands and automation.
- **UI.** React and TypeScript, built to static files and embedded in the binary, with its
  API client generated from the OpenAPI description.
- **Served by the core.** The core serves the UI on its own port: the page at `/`, its
  files under `/assets/`, the brand at `/brand/` (`brand.css`, `brand.json`, images; the
  folder `ui.brand_dir` names in `config.yaml`, else the brand the UI ships with), beside
  `/api/v1/` and the agent endpoints, which are unchanged. The static files and the brand
  take no token and are not part of the API contract; every API call but the sign-in
  exchange takes a session or scope token.
  A default build embeds a placeholder page; a release build embeds the built UI
  (`-tags tgui`). The headers, the Content-Security-Policies and the brand rules are in
  section 10.1.
- **Sign-in in local mode (D45).** `tg ui` opens the UI with a link that works
  once, within a minute; the UI exchanges the code in it for a session token of client kind
  `admin-ui`, kept in the tab's `sessionStorage` and sent as a bearer token, never a cookie
  (section 10.1). Modes 3 and 4 will need their own sign-in (section 15).
- **MVP screens:** dashboard; integrations and connections, with version pins and install
  state; the catalog as a command tree with read or write, risk, enable and disable, and
  the discovery diff; policies with the simulator; profiles, agents and scopes; approvals;
  execution and audit history; settings.

## 13. Data and logs

**Main records** (all carry a tenant, except platform-level ones): tenants, people,
memberships; packs, backend versions, grammars, commands; connections and credential
references; per-tenant command settings; profiles and rules; policies, versions and rules;
scopes; approval requests and decisions; executions and decisions; audit events; health.

- **Storage interface.** One set of queries, two engines: SQLite for local and Docker,
  PostgreSQL when hosted. Schema changes ship as migrations for both.
- **Executions** are append-only and partitioned by month when hosted.
- **Audit events** are chained: each record carries a hash of the one before it, so a gap
  or an edit is detectable.
- **Payloads.** Arguments are logged after redaction. Response bodies are not logged by
  default; size, duration and status are.
- **Shipping (built, D103 to D110).** The execution log and the audit trail go as
  OpenTelemetry log records to the OTLP/HTTP endpoint `config.yaml` names (a Collector, or Loki's
  OTLP endpoint, so Grafana shows them), off unless configured. A shipper in the core sends
  committed rows after a cursor and moves it only once the endpoint accepted them, so nothing is
  lost while the endpoint is down; free-form values leave as a length and an HMAC, audit events
  with their seq and hashes so a receiver sees a gap or a truncation. The gateway keeps its own
  local log and works without it. Metrics and the core's operational log are not shipped.
  Section 10.1, "OpenTelemetry export".

## 14. Decisions

Proposed in the first draft:

| # | Decision | Proposal | Main alternative |
|---|----------|----------|------------------|
| 1 | Language for the client and core | Go: one static binary for client, core and embedded UI; fast start; strong at running and supervising processes | TypeScript on Node with Fastify: matches common MCP tooling and the MCP reference SDK, but needs a Node runtime on every machine and starts slower |
| 2 | Client and core in one binary | Yes | Separate client and server packages |
| 3 | Integrations as data packs with two adapter kinds | Yes | A code module per integration |
| 4 | Version handling | Tool store plus a version pin per connection | One global version per backend |
| 5 | Policy engine | Our own small evaluator behind an interface | An existing policy language such as Cedar or OPA |
| 6 | Storage | SQLite locally and in Docker, PostgreSQL hosted, behind one interface | PostgreSQL everywhere |
| 7 | Local transport | Loopback HTTP with a token file | Named pipe or Unix socket |
| 8 | Approval flow for a CLI | Exit with "pending" (125), approve with `tg approve` in a terminal (D153, built), run the same command again | The command blocks until approved |
| 9 | Shape for MCP-backed systems | One command per MCP tool | A hand-designed command set per system |

Decision 1: Go for the client and core. The admin UI stays
React and TypeScript. The alternatives considered were TypeScript on Node, which matches common MCP tooling, and .NET with ahead-of-time compilation. All are built except the hosted part of
decision 6 (PostgreSQL for a hosted core).

To verify when scaffolding: the Go MCP client library's support for the stdio and HTTP
transports MCP servers use, and a pure-Go SQLite driver that needs no C compiler
on Windows. Both are settled: the core uses `modernc.org/sqlite` with `CGO_ENABLED=0` on
Windows and Linux, and has a small MCP client of its own (section 10.1), with no SDK.

## 15. Risks and open points

- **MVP size.** The shipped integrations plus the admin UI is a large scope. The pack model keeps the
  cost per integration low, but each still needs a reviewed grammar and tests.
- **Grammar accuracy.** A wrong grammar either blocks valid commands or lets a flag
  through unchecked. Mitigation: generate from the CLI itself, refuse anything unknown,
  and test each pack with sample commands.
- **Free-form arguments** are the hardest part to make safe, Salesforce queries most of
  all. The MVP should open them narrowly.
- **The vendor CLIs are slow.** Vendor CLIs typically take one to three seconds to start. The cache helps for repeated reads only.
- **Credential separation** by config folder works for glab, sf and twg with an empty
  folder. It is not yet proven with a real login inside the folder.
- **Backends contact their vendors.** `glab` sent a usage report and an update check. Each
  pack has to switch such behaviour off, and each new backend has to be checked for it.
- **Local mode is not a security boundary.** The documentation must
  say it plainly. Neither is local Docker mode (mode 2): an agent that can run `docker`
  reaches into the container. Only modes 3 and 4 are meant to be a boundary.
- **MCP backends in local mode** need credentials kept per connection, not in a shared `.env` file.
  Settled (D52) and built: the Windows Credential Manager or a named
  env file, per connection (section 8).
- **Tokens for the UI and a remote core.** The browser UI signs in by a
  one-time link from `tg ui`, which the core's own token obtains (section 10.1).
  In mode 2 the core still serves one person, so that token serves as in mode 1, sent over
  HTTPS; section 10.1 settles how it reaches the client on the host (the core writes it, with its
  certificate, into the client folder the host mounts). Against a
  hosted core (mode 4) the session endpoint needs a real sign-in
  instead of the core's own token, and the admin API, which today authorises a session
  token as its person in any tenant, may need to honour the session's tenant binding.
  Rate counts are per core process; several cores behind one database would each keep
  their own.
- **Open for modes 3 and 4** (section 8, "Backend credentials by mode"):
  - **The way per backend.** Per-person or a service account (mode 5) for each backend, which depends on the versions, licences, enabled identities and admin set-up of each system.
  - **Mode 3's store key.** Where the encrypted store's key lives so the container can use
    it and the agent cannot, and how the store is backed up and restored.
  - **Keeping the agent off Docker in mode 3.** How the agent's shell is denied the Docker
    socket and the container's volume, how a person checks that it is, and what the gateway
    does when it cannot tell (the boundary holds only while this is true).
  - **Telling the person from the agent.** The enrolment page and the OAuth sign-in must
    need the person's own sign-in, which an agent in the same session cannot obtain; in mode
    3 the core's own token, which today obtains a sign-in link, must be out of the agent's
    reach too.
  - **The OAuth client.** Which backends it serves first (a hosted MCP server with its own sign-in needs it;
    GitLab's device flow needs version 17.9 or later; twg's delegated token has no
    documented issuer), how the core receives the redirect in a container and when hosted,
    and how rotated refresh tokens are kept so a failed write never loses the only valid one.
  - **Expiry and renewal.** How far ahead the person is warned, and how short-lived tokens
    (a system's maximum token life) are renewed without the agent.
  - **Headless per-person logins** for `sf` (a JWT key per person, or the core's OAuth
    sign-in imported as an auth URL) and `twg`.
  - **Systems with no personal route** (`gcx`): service accounts, or left out of those
    modes. Every backend must verify its system's TLS certificate; check this for each one
    before a hosted core sends a key across the network.
  - **Single sign-on and where hosted mode runs** (mode 4), and **the secret manager**.
  - **Several people on one hosted core:** the admin API honouring a session's tenant
    binding (above), and rate counts across core processes.
