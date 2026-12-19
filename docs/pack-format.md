# Pack format, version 0

**Status:** version 0; the format may still change. `packs/glab/` is the worked example for CLI packs.

A **pack** is everything the gateway knows about one integration. It is data only: no
scripts, no code. Adding an integration means adding a pack.

## 1. Files

A pack is a folder:

```
packs/<id>/
  pack.yaml              the integration: adapter, targets, credentials, environment, limits
  grammar/<name>.yaml    the accepted commands for one range of backend versions
  tests/commands.yaml    sample commands and what the gateway must do with each
  listing/               the CLI's own command listing the grammar was drafted from:
                         test data for the generator and the discovery diff; never loaded
                         by the core
tools.lock.yaml          in the repository: the backend versions that may be installed
                         (section 7); config.yaml's tools.lock_file names it
```

## 2. `pack.yaml`

| Field | Meaning |
|-------|---------|
| `schema` | `tg-pack/v0` |
| `id` | The pack's name. Unique. |
| `adapter` | `cli` or `mcp` |
| `command` | The word an agent types after `tg` |
| `executable` | For `cli`: the program's file name per platform, and how to read its version: `version.args`, and `version.pattern`, whose first capture group is the version, `MAJOR.MINOR.PATCH` (a suffix after the patch number is ignored) or, from the SQL packs, `MAJOR.MINOR` in digits only, read as `MAJOR.MINOR.0` (psql reports `17.12`). Grammar ranges stay three-part |
| `executable.version.probe_seconds` | How long the version probe may run before it is stopped and the version recorded as `unknown`: `0` or absent (the default, 15 s), or 1 to 120 (the loader refuses anything else). The core reads the versions of the packs in use in the background after it starts (architecture.md section 10.1), so a longer limit never delays the start; it bounds how long the first request that needs the version (a command, a connection write, `tg admin pack list`) may wait. For a CLI that is slow on its first run: sf sets 60 (node loading the CLI from a cold disk took longer than 15 s) |
| `executable.script.<windows\|linux>` | When the program found is only a wrapper (npm's `sf.cmd`): `interpreter` (a program name) and `path` (the entry script, relative to the wrapper's folder). The gateway starts the interpreter, from the wrapper's folder if there else from `PATH`, with the script and the request's arguments and nothing else: an interpreter takes no switches of its own, and a pack that gives `args` is refused; it never runs the wrapper (D55). A missing script makes the pack unusable |
| `executable.ansi_command_line` | Decision D102: `true` for a program that reads its command line through an ANSI `main` on Windows (psql.exe; java.exe, so rd). Windows converts such a command line to the code page with best-fit mapping, so a full-width backslash (U+FF3C) reaches the program as `\` and a full-width quote (U+FF02) as `"`, which splits an argument. The parser then refuses every value holding a character above U+007F (section 4.1), and the loader refuses one in the values the pack itself gives the program (added flag values, enum values, the version probe's, login import's and host import's arguments). Go and Node programs read the wide command line and are not marked |
| `executable.java` | The Java launch form (decision D61), for a CLI that is a Java program (rd); not with `script`. `wrapper_dir`: the one folder name the launcher found on `PATH` sits in (rd's `bin`; its parent is the install folder; the launcher is never run). `class_path`: a folder relative to the install folder, forward slashes, no wildcard (rd's `lib`). `main_class`: dot-separated ASCII identifiers (`org.rundeck.client.tool.Main`). The core starts `config.yaml`'s `runtimes.java` as exactly `java -cp <every .jar in class_path, sorted, joined> <main_class> <rebuilt arguments>`. Such a pack may not set or pass `JAVA_TOOL_OPTIONS`, `_JAVA_OPTIONS`, `JDK_JAVA_OPTIONS`, `CLASSPATH` or `JAVA_HOME`, and the core removes them from java's environment (architecture.md section 10.1) |
| `server` | For `mcp`: how to start the server and which transport it speaks; section 6 |
| `targets` | The kinds of thing a command can act on, and whether each belongs to an environment. A kind with `parent` (secondary targets, D56) is a secondary kind inside that primary kind: twg's `project` and `space` inside `site`. Two levels at most (the parent has no parent), and a secondary kind has no `has_environments` of its own: it is in its parent's environment. A kind named `org` (sf's) also takes whitelist entries of the suffix form `*@<domain>` (D150, architecture.md section 9 "Pattern rules"); no other kind does. `format` (secondary kind only; D153, built): the format of an entry's keys (a key format, not `jira-issue`/`jira-issue-key`); every source of the kind must name values of it. twg `page`: `confluence-id` |
| `connection.host` | How the connection's upstream address reaches the backend: `env`, the variable, and `scheme`, `https` or `http`, which makes the value `<scheme>://<upstream>` for a server that takes a URL. An MCP server of a pack with `env` is never started for a connection without a valid upstream address. The upstream address goes into `env` in lower case (host names are case-insensitive). `env` is set in every mode (there is no host variable for docker mode only). `target`: a primary target kind of the pack that the connection's upstream address is (twg: `{env: TWG_SITE, target: site}`). A command whose target of that kind is not the connection's address, compared without regard to case, is denied after policy and the whitelist allowed it (exit 121, decision source `gateway`, reason `connection_host: ...`), so the target the whitelist checked is the host the backend is pointed at. The loader refuses an unknown kind and a secondary kind. From host-target routing (D133), a pack with `target` (sqlcmd, psql, twg, consul) may have **several active connections in one environment**, each on its own host (two on one host, case aside, are refused), and a command runs on the one whose host it names: the target is the routing key (architecture.md section 10.1, "Host-target routing"). Every other pack keeps one per environment |
| `connection.settings` | Decision D140, CLI packs only: settings a tenant administrator may choose per connection, each a closed list. `name` (1 to 32 lower-case letters, digits and `_`, a letter first; the key in the connection's `settings` object), `description` (required: the admin UI and `tg admin` show it), `values` (2 to 16 distinct values, each 1 to 32 lower-case letters, digits and `-`, a letter first, so a value can never be read as a flag, a file or anything but itself) and `default` (one of the values; the value of a connection without the setting, which **adds no flag**). A setting becomes a flag only through a grammar's added flag that names it (`added_flags[].setting`, section 3): for a connection whose value is not the default, the gateway adds `--long=<value>` (joined, so a backend flag whose value is optional, such as go-sqlcmd's `-N`, never reads past it); the caller can never give it. The loader refuses a setting no added flag of any grammar names. The admin API refuses a connection setting the pack does not declare or a value outside its list (`422 invalid_settings`); the core refuses to run a connection whose stored value is not one (123). sqlcmd: `encrypt` (`default`, the default, adds nothing; `mandatory`, `strict`, `optional`, `disable`, go-sqlcmd's own values, section 13) |
| `connection.credential.host` | What to set in local mode. Normally nothing, so the developer's own login is used |
| `connection.credential.isolated` | What to set outside mode 1 (local native), in modes 2 to 4 (local Docker, and the isolated-auth modes 3 and 4; architecture.md section 10): the config folder variable (`config_dir_env`) and the secret variable (`secret_env`), and `optional_env`, `set` and `import` (below). Used in a core in a container: `config_dir_env` is set to the connection's own folder, `<state>/connections/<connection id>/home` (which also becomes the backend's home folder; `TMPDIR`, `TEMP` and `TMP` are `<state>/connections/<connection id>/tmp`), and, for a CLI pack that declares no credential variables, `secret_env` is the one variable the connection's credential reference must supply, filled from it on every run (glab's `GITLAB_TOKEN`, twg's `TWG_TOKEN`). A CLI pack with no `secret_env`, no `import` and no credential variables cannot run in a container (its connections are refused there) |
| `connection.credential.isolated.optional_env` | Variables the connection's credential reference may supply beside `secret_env` (and only with it), filled the same way; none is required. twg's `TWG_USER`, for a classic token beside `TWG_TOKEN` (untested; the TWG app token twg runs on is used without it). Not set, passed, a credential variable, the host variable or named twice in the route |
| `connection.credential.isolated.set` | Variables set on every run in docker mode and never in local mode (sf's `SF_USE_GENERIC_UNIX_KEYCHAIN: "true"`, which makes sf keep its key in a file in the connection's home on Linux and is ignored on Windows). A value is one line; not `PATH`, a credential variable, the host variable, or a variable `environment.set`, `pass` or `gateway` also names |
| `connection.credential.isolated.import` | CLI packs without credential variables or `secret_env`: a login import, data only. `secret`: the variable of the connection's credential reference that is written, followed by a line break, to the import's standard input and nowhere else (never an argument, a file or any run's environment; required). `args`: the arguments, after the pack's entry script if it has one (required; each non-empty, no control character; no placeholder). `timeout_seconds`: 0 (the default, 120) to 600. In docker mode the core runs the pack's program with these arguments, in the run's environment and the connection's own folders, before the connection's first run and again whenever the secret's stamp changes (the reference, a secret set again, the env file's size or time, or the arguments); concurrent first runs of one connection import once. Its outcome (never the secret) goes to `core.log`; a failed import (start, time limit, output above 256 KiB, a non-zero exit) refuses the run, exit 123, with the end of its standard error masked (the secret and each of its parts of eight characters or more, then the redaction patterns), and is tried again on the next run. In a container the reference supplies exactly `secret`. sf: `secret: SFDX_AUTH_URL`, `args: [org, login, sfdx-url, --sfdx-url-stdin, "-"]`. Local mode never imports |
| `container.refused` | The reason the pack is not available in a core that runs in a container (docker mode). One line of plain text, at most 300 characters, shown to the caller. A core in docker mode refuses such a pack's connections when they are written and at run time. `m365` sets it (Teams is left out of modes 2 to 4, D63). A pack without the block runs in a container |
| `connection.credential.one_of` | Instead of `variables` and `variable_patterns` (never beside them), two or more sets, each a `variables` list, a `variable_patterns` list or both, for a backend that takes one of several logins (gcx: `GRAFANA_USER` and `GRAFANA_PASSWORD`, or `GRAFANA_TOKEN`; or, by pattern, `DEMO_<NAME>_USERNAME` and `DEMO_<NAME>_PASSWORD`, or `DEMO_<NAME>_API_KEY`). A connection's reference supplies exactly one set, whole: every name in one set (never names of two sets, never none), every exact name of it, and, for a set with patterns, for each name one pattern matches the name with the same part between prefix and suffix for every other pattern of the set (`DEMO_SVC_USERNAME` needs `DEMO_SVC_PASSWORD`). One set covers the whole reference, so a reference cannot mix a password for one instance with a key for another. Checked by name, never by value, when a connection names the reference (422 `credential_not_applicable`, also for a new connection with none: `credential_required`) and when the backend starts (exit 123), in every mode. The loader refuses an empty set, a single set, a name in two sets, a pattern that matches another set's name, and two patterns of different sets that could match one name (one prefix starts the other and one suffix ends the other). The names are credential variables for every other rule of this table |
| `connection.credential.variables`, `variable_patterns` | MCP packs, and CLI packs whose backend has no personal login (`gcx`, `rd`): the variables a connection's credential reference may put into the backend's environment. Each exact name in `variables` is required (the backend does not start without it, and a connection without a reference that supplies it is refused); a name matching a pattern (`{prefix, suffix}`, both required) is optional. Any other name is refused when the connection is written and when the backend starts. A credential variable may not also be set, passed, on the `never` list, the host variable, the HTTP port variable or an isolated config-folder or secret variable; a pack with credential variables sets nothing in `credential.host`. A CLI pack that declares none keeps the developer's own login, and its connections take only the `host` provider |
| `connection.credential.optional_variables` | Decision D126: exact names a connection's credential reference may supply and need not, in every mode (consul's `CONSUL_HTTP_TOKEN`, which a Consul without ACLs does not ask for). They are credential variables for every other rule of this table (never set, passed, on the `never` list, the host or an isolated variable), are listed once, and may not also be in `variables`. They go beside `variables` only: never with `variable_patterns` or `one_of`, and never beside the isolated route's `secret_env` or `optional_env` (a pack with credential variables has no isolated secret, so that secret would never be filled in docker mode). A pack that declares them and requires nothing (no `variables`, no `one_of`; `Pack.RequiresNoCredential`) may have connections that supply none, **in docker mode too**: such a connection gets the `host` reference, which holds nothing, and its backend gets none of the variables. A reference that names one must hold it (a store reference with no secret set refuses the run, exit 123, as for a required one), and an empty secret, or one of only white space (D134), is never stored (`invalid_secret`). Onboarding offers each as optional (below and section 12). With a required variable beside them, a connection must name a reference again. A pack with them is never cached (it takes credential variables) |
| `environment.set` | Variables set on every run: no update checks, no usage reports, no pager, no colour. Not `PATH` |
| `environment.pass` | Variables copied from the core's own environment when they are set there. Not `PATH`, and not a variable also in `set` |
| `environment.never` | Variables that choose the backend's target or carry a credential. `set` and `pass` may not name them, nor `connection.host.env` and the isolated config-folder and secret variables, which only the gateway fills. Any case |
| `environment.path` | Programs the backend must find by name, such as `node`. The backend's `PATH` holds only the folders where these were found on the core's `PATH` when the core started; a program not found makes the pack unusable until it is found, either when the core restarts or when a connection or command makes the core read `PATH` again (at most every 30 s per pack; architecture.md §10.1, "Reading PATH again"), and then only its folder is added. With none, the backend has no `PATH` |
| `environment.isolated_config` | Settings written into an isolated config folder: a name (a letter, then letters, digits, `_` and `-`) and a one-line value. In docker mode, the core makes them hold before every run (and before an MCP server starts) in the file `isolated_config_file` names, in the connection's config folder: a missing file is written with the settings alone (0600); in a file the backend has written each setting is a top-level key of its YAML mapping, set to the value as a quoted string when missing or different, and everything else is kept; the file is written only when something changed, through a rename. A file that is not a YAML mapping (or larger than 1 MiB, or not a regular file) refuses the run, exit 123. glab: `telemetry: "false"` in `config.yml`. Never in local mode |
| `environment.isolated_config_file` | The file the settings go into, a plain file name in the folder `connection.credential.isolated.config_dir_env` names (required with settings, and only with them) |
| `environment.gateway` | CLI packs: variables the gateway sets on every run, by kind. The one kind is `empty_config`: the core writes `{}` into a file in the run's own working folder and sets the variable to its path (gcx's `GCX_CONFIG`, so no config of the developer's is read). Not also set, passed, on the `never` list or a credential variable |
| `limits` | Time limit, output limit and concurrency for this backend |
| `grammars` | The grammar files and the backend version range each covers |
| `tests` | The test files |
| `onboarding` | Decision D71, optional: what guided set-up of a connection reads: credential help per mode, prompts for the credential variables, an optional host import, a verify read, where whitelist choices come from, and the reads to enable. Section 12 |

The backend starts with a clean environment. Only the variables named in the pack, plus a
short fixed list the operating system needs, are passed to it. The fixed list is in
`guide.md` ("What the backend sees"). It has no `PATH` unless the pack names programs in
`environment.path`, and then only their folders, so a backend cannot start a pager, editor
or browser by name. All of this is pack data: the core has no special case for any backend.

Telemetry and update-check switches are pack data too (`environment.set`). The variables
that move a CLI's config folder and logins (`connection.credential.isolated`) are recorded
for modes 2 to 4 (architecture.md section 10) and are never set in mode 1, local native,
where the developer's own logins are used (D14, D22).

## 3. Grammar files

A grammar is an allow-list. A command, flag or argument that is not in it is refused.

**Header:** `schema: tg-grammar/v0`, the pack id, and the backend version range.
`at_files: true` (CLI packs only) says that the backend's own parser reads
an argument that starts with `@` as the name of a local file whose contents it uses instead
(picocli's argument files in `rd`, option values from a file in `m365`); the gateway then
refuses every value that starts with `@` (section 4.1).
`flag_style: single_dash` (decision D125, CLI packs only) says the backend reads its
flags as Go's standard `flag` package does (consul and other Go CLIs): every name is long and
written with one dash, as the backend documents it. Left out, the style is the GNU one
(`--long`, `-s`), and nothing changes for any existing grammar. In a single-dash grammar:

- every `long` (flags, shared flags, `added_flags`) is `-` and a lower-case letter or digit,
  then letters, digits and dashes (`long: -http-addr`); a one-letter flag is `long: -x`;
- `short` is refused (Go's `flag` has no short forms), and so are positional `arguments`
  (Go's `flag` stops reading flags at the first positional, and the rebuilt list puts
  positionals first; deferred until a pack needs one);
- a flag's reference name (`flag:<name>`, an argument constraint's key without the dash) is
  the long name without its one dash;
- an argument constraint names a flag `-name`; an onboarding read's fixed arguments name it
  `-name`.

```yaml
# the dash test pack (internal/packfixture/singledash.go), excerpt
schema: tg-grammar/v0
pack: dash
versions: ">=1.0.0 <2.0.0"
flag_style: single_dash
at_files: true
shared_flags:
  addr: {long: -http-addr, type: string, forbidden: "The server is the connection's."}
  zone: {long: -zone, type: string, format: pg-database, target: zone}
commands:
  - path: node list
    target: {required: true, from: [flag:zone]}
    added_flags:
      - {long: -no-color}
    use: [zone, addr]
    flags:
      - {long: -detailed, type: bool}
      - {long: -node-meta, type: string, repeatable: true, max_length: 256}
# tg dash node list --zone dc1 -node-meta=rack=a -detailed
#   runs: dash node list -no-color -zone dc1 -detailed -node-meta rack=a

# pack.yaml: the token is optional (D126)
connection:
  host: {env: DASH_ADDR, scheme: http}
  credential:
    optional_variables: [DASH_TOKEN]
```

The `schema_hash` is unchanged by the header: the hashed long names carry the style.

**`shared_flags`:** flags used by several commands, pulled into a command by name with
`use`.

**Each entry under `commands`:**

| Field | Meaning |
|-------|---------|
| `path` | The command words, for example `mr list`. With the pack id this is the stable name that policy and logs use |
| `summary` | The reviewed text shown in help and search |
| `operation` | `read`, `write`, `execute` or `deploy`. A `write` must meet the write contract of section 16 (D146; the loader checks it, and the core's write class decides whether it runs); `execute` and `deploy` are refused by the core |
| `risk` | `low`, `medium`, `high` or `critical` |
| `target.required` | Whether the command must have a target |
| `target.from` | Where the target comes from, tried in order: `flag:<name>`, `argument:<name>`, `hint:<name>` |
| `target.secondary` | Secondary targets (D56): the secondary target the command acts in inside its target. `kind` (a secondary kind whose parent is the command's target kind), `required` (default false), and `from`: the `flag:<name>` and `argument:<name>` sources that name it, never a hint; `from: []` when the command can never name one (a query, content by id). Required on every command whose target kind has secondary kinds (section 4.1) |
| `arguments` | Positional arguments, in order |
| `use` | Names of shared flags |
| `flags` | Flags specific to this command |
| `exposes_credentials` | True when the command's normal output contains a secret. Such commands stay disabled |
| `needs_local_files` | True when the command reads the caller's working folder. A core in a container refuses such a command (exit 123, with a message saying why); a local core runs it. No shipped grammar sets it yet. `at_files` and `gateway_value: work_folder` need no such mark: values starting with `@` are refused in every mode, and the work folder is the core's own |
| `cache_seconds` | How long a result may be reused, and whether identical requests in flight share one run. 0, the default, means never (architecture.md section 10.1, "Read cache and in-flight sharing") |
| `free_form` | True when one of the command's flags or arguments is `free_form` (section 10), and only then: the loader refuses a mismatch. Shown in the catalog |
| `tool` | MCP packs: the tool the command calls, in the server's own name (`demo_search`); required there, refused in CLI packs. One command per tool |
| `flags_only` | SQL packs (following D97), CLI packs only: the command is typed with no command words, and its rebuilt list holds none (`tg sqlcmd -S <server> -d <db> -Q <query>`). `path` still names it for policy, logs and help. Section 13 |
| `added_flags` | SQL packs (decision D101), CLI packs only: flags with fixed values the gateway adds to every rebuilt list of the command, each `long`, optional `short`, optional `value` (none: passed bare). From D140 an added flag may name a connection setting instead of a value (`setting`, a name from `connection.settings`, section 2; not with `value`): it is added as `--long=<value>` only for a connection whose value of that setting is not the default. The caller can never give one, whatever the connection's settings. Section 13. **D146:** an added flag may instead take `from: <name>`, the reference name of one of the command's own flags or arguments, and is added with a copy of the value it was checked as (`--head` from `repo`); `from` is exclusive with `value` and `setting`, and the caller can never give the added flag. Section 16 |
| `result` | Decisions D146 and D149, CLI packs, write commands only: `stdout_url`, a template for the path of the one URL the command prints on success, and `ref`, the template of the execution's `result_ref`, from which the core takes `result_ref` and `result_url`; optional `check_with`, the read the gateway names when a run of the write is stopped before it finished. Section 16 |
| `backend` | Decision D138, CLI packs only: a backend template. The rebuilt list is the template's fixed words (`args`), then one endpoint built from fixed segments (`endpoint`) and query parameters (`query`) whose values are fixed text or a placeholder `{name}` filled from the command's own typed values, each percent-encoded once; the caller's flags and arguments appear nowhere else. Section 14 |

**Each flag or argument:**

| Field | Meaning |
|-------|---------|
| `long`, `short` | The flag's names. Arguments have `name`. A long name is `--` and a lower-case letter or digit, then letters, digits and dashes: capitals are allowed after the first character, because `m365` names its options in camel case (`--teamId`) and the rebuilt list uses the backend's own name. Flags match exactly, case included. In a single-dash grammar (D125, section 3) a long name is `-name` and there is no `short` |
| `required` | CLI packs only: the caller must give the flag (`missing_argument` otherwise), and a required bool must be true. It forces a bounding option the backend treats as optional (`m365 teams team list --joined`). Not on a forbidden, gateway_only or defaulted flag; MCP packs do not repeat a tool's required properties |
| `type` | `bool`, `string`, `int`, `enum`, `date`; `json` (section 6). There is no decimal type: no pack needs one, and a tool property the server calls `number` is drafted as `int` |
| `values` | For `enum` |
| `min`, `max`, `max_length` | Bounds |
| `format` | A named check, for example `project-path` |
| `repeatable` | The flag may be given more than once |
| `max_count` | Decision D152, on a repeatable flag the caller gives (not `forbidden` or `gateway_only`): how many times it may be given at most, 2 to 100. One more, in any form, is `repeated_flag`, with a message naming the flag and the cap. Part of `schema_hash` and the stored schema. Section 16 |
| `target` | This value names a target of the given kind: a primary kind for a `target.from` source, the secondary kind for a `target.secondary.from` source. With format `jira-issue`, a value names the project of the issue key (section 4.1) |
| `default_from` | A hint that fills the value when the caller gives none |
| `gateway_only` | The gateway sets this flag; the caller may not |
| `forbidden` | The flag exists in the CLI but is always refused. The text is the reason shown |
| `free_form` | The value is passed on without the gateway looking inside it, such as a query (section 10). String or json only; not a target, no default, no format; a forbidden or gateway_only flag cannot be free-form |
| `refused_start` | SQL packs, on a free-form string only: `prefixes` and first `words` (a word ends at the first character that is not a letter, digit or `_`) the value may not start with after its leading spaces, compared without regard to case; a backend's own commands in a query (psql's `\`, sqlcmd's `:` and `EXIT`). Section 13 |
| `content` | Decisions D146 and D149, on a string flag of a write command that is not a target: `{max_bytes, refused_line_start, refused_values}`; the value is text with line feeds and tabs (a description), up to `max_bytes` (at most 8,192). Section 16 |
| `property` | MCP packs: the tool property the flag fills, when it is not the long name without its dashes (`--doc-id` fills `doc_id`, `--project-id` fills `projectId`) |
| `gateway_value` | MCP packs, on a `gateway_only` string flag: what the gateway sets it to on every call. The one value is `work_folder`, the call's own work folder, created before the call and removed after it. The value is checked as the parser checks that flag before it is sent |
| `json_schema` | For `json`: the top-level `type` the value is checked against, a name or a list of `object`, `array`, `string`, `number`, `integer`, `boolean`, `null`. Nothing else of a schema is kept or checked (any other key is refused) |

## 4. Rules the gateway applies to every command

1. **Parse, then rebuild.** The caller's arguments are parsed against the grammar. The
   backend receives a new argument list built from the parsed form: long flag names, one
   canonical order, `--flag=value` where a value starts with a dash (`-flag=value` in a
   single-dash grammar). The caller's raw arguments are never passed on.
2. **Unknown means refused.** The refusal lists what the command accepts.
3. **Every target is resolved.** If `target.required` is true and no source in
   `target.from` yields one, the command is refused. The gateway never lets the backend
   fall back to its own default.
4. **Hints are untrusted.** A hint is checked by `format` and by policy exactly like a
   flag.
5. **Formats are strict.** `project-path` accepts path segments only: no URL, no `..`, no
   leading dash.
6. **Help is served from the grammar,** filtered to what the caller may use.

### 4.1 Parsing in detail

How `internal/grammar` applies the rules above in version 0. Where the format left a
choice, the stricter reading was taken.

**Command and flags**

- The command path is the longest leading run of arguments that matches a command. Flags
  before the command words do not match, so they give `unknown_command`.
- A flags-only command (section 13) is never matched by words, not even its own path: it is
  the command when no word command matches and the caller typed nothing or a first argument
  that starts with a dash. A grammar without one keeps `unknown_command` for such a list.
- Flag styles: `--long value`, `--long=value`, `-s value`. Bundled (`-Ac`), attached
  (`-Rfoo`) and `-s=value` short forms are `unknown_flag`.
- In a single-dash grammar (`flag_style: single_dash`, D125): `-name value`, `-name=value`,
  and the same with two dashes (`--name`, which Go's `flag` reads as the same flag); the
  name ends at the first `=` and matches exactly, case included. Rebuilt as `-name`. There
  are no short names, so `-abc` is the name `abc` (no bundles), and `-x`, `-h` and `-help`
  are `unknown_flag` unless the grammar names them. Three dashes (`---name`), `--=x` and
  `-=x` are `unknown_flag`. A dash that is not U+002D (an en dash, a minus sign, a
  full-width hyphen) is not a dash: a token starting with one is a positional, which such a
  grammar never takes (`unexpected_argument`). Everything below (bools, values that start
  with a dash, `--` and `-`, repeats, `forbidden`, `gateway_only`, `added_flags`) is as for
  any grammar. `internal/grammar/goflag_diff_test.go` checks every accepted case and some
  200 generated ones against Go's `flag` (the standard library, so no dependency), and logs
  what `flag` does with each form tg refuses on purpose (a repeated flag, which `flag`
  takes as the last; `-b=1`; a positional; a flag after `--`).
- A bool flag is bare or `--long=true|false`; any other `=` value is `bad_format`. A bool
  flag never takes the next argument as its value.
- Any other flag always takes the next argument as its value, even one that starts with a
  dash or is `--`. A flag with no argument after it is `missing_argument`.
- `--` ends flag parsing. Extra positionals are `unexpected_argument`.
- A non-repeatable flag given twice, bool flags included, is `repeated_flag`, and so is a
  repeatable flag given more times than its `max_count` (D152; "--assignee may be given at
  most 5 times").
- A `forbidden` flag is `forbidden_flag`, even as `--flag=false`. A `gateway_only` flag
  given by the caller is also `forbidden_flag`, and so is a flag the gateway adds
  (`added_flags`, D101), by its long or short name, in any form.
- A refusal lists the command's flags and arguments, leaving out `forbidden` and
  `gateway_only` flags, and marks required flags. `unknown_command` lists the commands.
- A `required` flag that is missing, or a required bool given as
  `=false`, is `missing_argument`. The check runs again when the backend arguments are
  rebuilt after argument constraints, so what runs always carries it; a rule may not
  forbid a required flag or fix a required bool to false (refused when written).

**Values** (flags, arguments and hints alike)

- An empty value, a value with a control character or invalid UTF-8 is `bad_format`. So is
  a value with an invisible bidirectional formatting character (U+061C, U+200E, U+200F,
  U+202A to U+202E, U+2066 to U+2069; decision D95), free-form values included,
  as policy bundles and environment labels refuse them (`grammar.IsBidiControl`): such a
  character makes a logged or displayed argument read in another order than it holds.
  Right-to-left letters are accepted. From D151 every other invisible format character
  (Unicode category Cf) is refused the same way, in every value the parser reads (flags,
  arguments, hints, values a backend template encodes, content values): zero-width space and
  joiners (U+200B to U+200D), the word joiner (U+2060), a byte order mark (U+FEFF), a soft
  hyphen (U+00AD) and the tag characters (U+E0001 to U+E007F) among them (`bad_format`;
  `grammar.IsFormatChar`). The message names the character, never the value. A value longer
  than 4096 bytes is `out_of_range`, whatever the grammar says. The one exception to the
  control and length rules is a `content` flag's value (D149, section 16): line feeds and
  tabs are accepted, and its own `max_bytes`, at most 8,192, replaces the 4096-byte cap.
  Format characters stay refused there too.
- In a pack whose `executable.ansi_command_line` is true (D102: psql, rd), a value holding
  any character above U+007F is `bad_format`, in the same way: flag values, `--flag=value`,
  positionals, hints, secondary targets and values an argument constraint sets. The message
  names the code point, never the value. Right-to-left and accented letters are refused
  there too; a query writes them in its own language (`CHR(234)`).
- `int` is an optional minus sign and up to 18 digits; it is passed on in plain decimal
  (`007` becomes `7`). `enum` matches exactly, case included. `date` is `YYYY-MM-DD` or an
  RFC 3339 timestamp with a time zone. A wrong type or failed `format` is `bad_format`;
  `min`, `max` and `max_length` (counted in characters) failures are `out_of_range`.
- `project-path`: two or more segments of `[A-Za-z0-9_.-]` separated by single `/`; no
  segment `.` or `..` or starting with a dash; so no scheme, host, whitespace or leading
  or trailing slash. `group-path`: the same with one or more segments. D146:
  `project-path-write`, `gitlab-label` and `gitlab-username` are the formats of the write
  commands (section 16).
- Target formats. Each refuses a URL, an ARI or anything else that could name another host:
  - `sf-username`: a Salesforce username, email-shaped (`dev.user@example.test`): a local
    part of letters, digits, `.`, `_`, `+`, `-` not starting with `.` or `-`, `@`, then
    two or more dot-separated labels of letters, digits and inner dashes; 80 characters at
    most. A value not shaped like a username is refused; an alias shaped like one passes
    and sf resolves it (architecture.md section 9, "Salesforce orgs").
  - `sf-id`: 15 or 18 letters and digits. `sf-sobject`: a letter, then up to 79 letters,
    digits and `_`. `sf-api-version`: `NN.0` or `NNN.0`.
  - `atlassian-site`: a host name in lower case: dot-separated labels of `[a-z0-9]` and
    inner dashes, 253 characters at most; no scheme, port or path.
  - `jira-issue`: a key (`PROJ-123`: an upper-case project key, a dash, a number) or a
    number. `jira-project` (secondary targets): a project key, exactly the part of a `jira-issue`
    key before the dash (`[A-Z][A-Z0-9_]*`, 100 characters at most). `jira-issue-key` (D153,
    built): `PROJ-123` only: the project key as `jira-project`, a dash, 1-10 ASCII digits, no
    leading zero; names the project; never a primary target. `confluence-id`: a
    number. `confluence-space`: a space key of `[A-Za-z0-9_]`,
    `:` and `-`, optionally after `~`; no `/`.
  - `grafana-uid`, a Grafana uid (a datasource's): letters, digits, `_`
    and `-`, 40 characters at most, not starting with a dash, so never a name or a URL;
    `rundeck-project`, a Rundeck project name (letters, digits, `_`, `.`, `+`, `-`, not
    starting with `.` or `-`, 100 characters at most); `guid`, a GUID in its canonical
    lower-case form (a Teams team's id), so one id has one spelling and a whitelist entry
    and a request compare equal or differ; `teams-channel-id`, a Teams channel id
    (`19:<letters, digits, _ and ->@thread.tacv2` or `@thread.skype`), never a name or a
    link.
  - SQL packs: `hostname`, a database server's host name in lower case (the
    `atlassian-site` check: dot-separated labels of `[a-z0-9]` and inner dashes, 253
    characters at most), so no port, instance, comma, path, backslash, scheme or user name
    (sqlcmd's `tcp:host\instance,port`, psql's host lists and socket folders); the parser
    compares it to the whitelist as any target. `mssql-database`
    (`[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}`) and `pg-database` (`[A-Za-z0-9_][A-Za-z0-9_.-]{0,62}`):
    a database name (for example `ops-work`), never `=`, `:`, `/`, a space or a quote,
    so libpq never reads it as a connection string or URI.
  - Backend templates (D138, section 14): `git-ref`, a branch, tag or commit name of
    letters, digits, `.`, `_`, `+`, `-` and `/`, at most 255 characters, following git
    check-ref-format for those characters: not starting with `-`, `/` or `.`, no `..`, no
    `//`, not ending with `/` or `.`, no component starting with `.` or ending with
    `.lock`; so never `:` (glab api's `:branch`, a URL), `%`, `?`, `#`, `&`, `=`, `@`, a
    backslash or a space. `repo-path`, a path inside a repository: segments separated by
    single `/` (no leading or trailing `/`, no empty segment), none `.` or `..`, not
    starting with `-`, at most 1024 bytes in UTF-8 (at most 3072 once percent-encoded), with
    no `%`, `?`, `#`, `&`, `:` or backslash, no Unicode format character (category Cf:
    U+00AD, U+200B to U+200F, U+2060 to U+2064, U+FEFF, the bidirectional controls and the
    rest) and no character that reads as a slash, a backslash or a dot (U+2215, U+2044,
    U+FF0F, U+29F8, U+2571, U+FF3C, U+29F5, U+29F9, U+FE68, U+2024, U+2025, U+FF0E, U+3002,
    U+FE52, U+FF61; D138); any other character a file name may hold (spaces, other
    scripts) is accepted.
  - The consul pack (D133, section 15): `consul-datacenter`, a Consul datacenter
    (`[a-z0-9_][a-z0-9_-]{0,63}`: Consul's own rule for the name, lower case, without a
    leading dash), and `consul-name`, a node or service name or a node id
    (`[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}`), which consul puts into a URL path, so no `/`, `%`,
    `?`, `#` or leading `.` that could reach another endpoint.
  - `utc-timestamp` (D156): a moment in UTC written exactly `YYYY-MM-DDTHH:MM:SSZ`
    (`2025-01-01T08:00:00Z`): ASCII digits, an upper-case `T` and `Z`, no fraction of a
    second, no other offset, no space, and a date and time that exist (no February 30, hour
    24 or second 60). It is the one form glab v1.115.0's `ci list --updated-after` and
    `--updated-before` parse (`time.Parse` with the layout `2006-01-02T15:04:05Z`) and the
    form GitLab's API docs give for the commit list's `since` and `until`. Unlike a `date`
    value, a string with this format may fill a backend template's placeholder (section 14).
  - `mr-ref` (every glab merge request argument: `mr view`'s and, since D156, `mr diff`'s,
    `mr note list`'s and `mr approvers`'s, typed or from the branch hint;
    glab finds each with the same `mrutils.MRFromArgs`): a merge request's
    iid (`42` or `!42`: 1 to 10 digits, no leading zero, so never `0`, `!0` or `042`), or a
    branch name. glab v1.115.0 reads the argument first as a merge request URL, with or
    without a scheme (`//host/group/project/-/merge_requests/1`), and the URL's project and
    host replace `--repo` (`mrutils.go`, `resolveMRTarget`; `cmdutils/url_parser.go`), then as
    a number (`strconv.Atoi` after one `!`, so a sign too), then as a branch, where
    `OWNER:branch` names a fork's owner. So a value glab would read as a number (an optional
    `!`, an optional sign, digits) must be an iid, and a branch must pass `git-ref` and hold
    no `://`, `:`, `@` or whitespace, not start with `/`, and, when it holds a `/`, have no
    `.` in its first segment, so it never reads as a host and a path
    (`gitlab.example.test/group/project/-/merge_requests/1`; a branch such as `v1.2/fix` is
    refused with it, `release/1.2` and `v1.2.3` are accepted).
- A positional value may not start with a dash, even after `--` or when it comes from a
  hint, because the rebuilt list could not tell it from a flag: `bad_format`.
- In a grammar with `at_files: true`, a value that starts with `@` is
  `bad_format`, whatever its type, free-form values included, whether typed, from a hint or
  set by a constraint (`grammar.CheckFlagValue` refuses it too): the backend would read the
  file it names. The message does not quote the value. An `@` inside a value is not
  affected.

**Targets and hints**

- `flag:<name>` names a shared flag by its `shared_flags` key, or a command's own flag by
  its long name without the dashes.
- The known hints are `git_remote` and `git_branch`. Any other hint name in a grammar is a
  load error.
- Hint sources come after every flag and argument source in `target.from`, and at least
  one flag or argument source must come before a hint. A target taken from a hint is
  checked against, and passed on through, the first flag or argument source in the list,
  so the backend is always told the target explicitly.
- Every flag or argument that has `target` must be listed in `target.from` (a primary kind)
  or `target.secondary.from` (the command's secondary kind). A target flag cannot be
  repeatable, forbidden or gateway_only.
- One primary target per request: if a second flag or argument that names a primary target
  also has a value, the command is `unexpected_argument`, because policy would check only
  one of them.
- A value with `default_from: hint:<name>` takes the hint when the caller gives none. With
  no value and no hint it is `missing_argument`.

**Secondary targets** (decision D56)

- A command whose primary target kind has secondary kinds in the pack must have
  `target.secondary`, or the pack does not load; a command that can never name one says
  `from: []`. Its primary sources must all be of the secondary kind's parent.
- A secondary source is a flag or an argument (never a hint) whose `target` is the
  secondary kind, with a `format` (so the value the whitelist sees is one the grammar
  checked) and no `default_from`. `jira-issue` may not carry a primary target.
- The value a source names: for format `jira-issue`, the project key of an issue key
  (`ABC-123` names `ABC`) and nothing for an issue number; for any other format, the value.
- Every source with a value must name the same target, or the command is
  `unexpected_argument` (`--project XYZ` with issue `ABC-1`). A value that names none (an
  issue number) makes the request name none, even beside a source that names one, because
  the backend acts on that value too. A `required` secondary target that is not named is
  `target_missing`.
- The gateway injects nothing at this level: no hint, no default, no value from a query.

Example (twg):

```yaml
# pack.yaml
targets:
  - kind: site
  - kind: project
    parent: site
  - kind: space
    parent: site
# grammar
  - path: jira workitem get
    target:
      required: true
      from: [flag:site]
      secondary:
        kind: project
        from: [argument:id]
    arguments:
      - { name: id, type: string, required: true, format: jira-issue, target: project }
  - path: jira workitem query
    target:
      required: true
      from: [flag:site]
      secondary: { kind: project, from: [] }   # the JQL is never read (D49)
```

**Checked against pflag** (D57). For packs whose backend parses with cobra and spf13/pflag
(`glab`, and `gcx`), `internal/grammar/pflag_diff_test.go` builds a
pflag flag set from each command's grammar flags and parses every rebuilt list tg accepts
(the pack's accepted cases and about 670 generated ones for glab, 1,670 for gcx): pflag must accept it and see the same values and positionals.
The forms tg refuses on purpose are listed there with what pflag v1.0.10 does instead:
bundled, attached and `-s=value` shorts, a forbidden flag set to false, `--bool=1`, a
non-repeatable flag given twice (pflag keeps the last), an empty `--flag=` (pflag takes the empty string), a
value below an int's minimum, a positional starting with a dash after `--`, and a second
positional (pflag accepts all of these). One difference the grammar cannot see: pflag splits
a string-slice flag's value on commas, so `--label a,b` may be two labels to glab; an
allow-list constraint compares the whole value, so this cannot widen access. A command with
a backend template (D138, section 14) is adapted, not left out: its rebuilt list is `glab
api`'s, so pflag parses it with glab api's own flags as v1.115.0 declares them and must see
`--method GET`, no other flag, and the endpoint as the one positional, which must decode,
once, to the request's values (`compareTemplate`, `internal/grammar/template_test.go`).

**Rebuilt argument list:** the command words (none for a flags-only command); the flags the
gateway adds (`added_flags`, D101), in listed order, each as `--flag` or `--flag value`, and
one from a connection setting (D140) as `--flag=<value>` only when the connection's value is
not the default; the
positional arguments in declared order;
then the flags in grammar order (`use` entries in listed order, then `flags`), by long
name, as `--flag value`, or as one element `--flag=value` when the value starts with a
dash. True bool flags appear bare and false ones are left out. A repeatable flag repeats
in the order given. A command with a backend template (D138) is rebuilt as its template
instead: the fixed words and one endpoint, and nothing else (section 14).

**Loading**

- Unknown fields, duplicate keys, an empty file and a second YAML document are errors.
- The pack's `id` equals its folder name. Its `command` is not one of tg's own words
  (`version`, `packs`, `parse`, `help`, `serve`, `search`, `tools`, `core`, `log`), and no
  two packs share an `id` or a `command`.
- A grammar's `versions` equals the range given for it in `pack.yaml`. Grammar and test
  file paths are relative, inside the pack folder, with forward slashes. All three limits
  are greater than 0.
- An argument cannot be bool, or both required and defaulted. Only the last argument may
  be optional without a `default_from`.
- A bool flag cannot be repeatable. `default_from` is not allowed on a bool, repeatable,
  forbidden or gateway_only flag.
- `free_form` as in the tables above; a command's `free_form` must equal whether any of
  its flags (shared ones included) or arguments is.
- `flags_only`, `added_flags` and `refused_start` as section 13 says.
- `environment.set` and `environment.pass` never name `PATH` (in any case), a name is not
  in both, and `environment.path` lists program names with no folder, each once.
- Until backend versions are detected, `tg parse` needs a pack with exactly one grammar.

## 5. Tests

`tests/commands.yaml` lists cases. Each has the arguments as typed, any hints, and the
expected result: `accept` with the command, the target and the exact argument list for
the backend, or `refuse` with a reason code.

Reason codes in version 0: `unknown_command`, `unknown_flag`, `forbidden_flag`,
`repeated_flag`, `unexpected_argument`, `missing_argument`, `bad_format`, `out_of_range`,
`target_missing`; and, since D153 (built), `missing_secondary` (exit 120): a write whose
command acts in a secondary kind names none.

An `accept` case must give `backend_args`; `command`, `target` and `secondary_target`
(secondary targets: `{kind, value}`, or `{kind}` alone for a command that must name none) are compared when
given. In an MCP pack a case may also give `tool` and `tool_arguments`, the tools/call
the gateway sends, compared as JSON values (a `gateway_value` is set only at run time and is
not part of it). A `refuse` case gives only a reason.

Every pack must include cases for: each flag style the real CLI accepts, a value that
looks like a flag, `--` handling, a hostile target, and each forbidden flag.

## 6. MCP packs

The same files, with these differences. The fake MCP pack in `internal/fakebackend` is a
worked example; an MCP pack's `listing/` folder holds the `tools/list` result its grammar
was drafted from.

```yaml
adapter: mcp
server:
  transport: stdio          # or http (streamable HTTP); legacy HTTP with SSE is refused
  command: node             # a program name: found in the install folder, else on PATH
  script: dist/index.js     # optional: a file inside the install folder, passed first
  args: []                  # optional: fixed arguments after the script
  name: example-mcp-server  # optional: the serverInfo.name initialize must report
  start_seconds: 60         # bound on start-up and the handshake (default 30, at most 300)
  idle_seconds: 900         # stopped after this long unused (default 900, at most a day)
# for transport http:
#  http: {port_env: PORT, path: /mcp}  # the gateway picks a free loopback port
connection:
  host: {env: EXAMPLE_URL, scheme: https}
  credential:
    variables: [EXAMPLE_API_KEY]                          # required
    variable_patterns: [{prefix: "DEMO_", suffix: "_PASSWORD"}]  # optional, by shape
```

- **Where the server is.** The install folder and the version installed there come from
  `config.yaml` (`mcp_servers.<pack>.dir` and `.version`) for a server installed by hand (a
  `host` version), or from the tool store (section 7): a connection pinned to a store
  version starts `command` and `script` from that version's folder, found the same way. The core checks, when it starts, that the folder exists, that the
  script is a file in it and that the program is found; otherwise the pack loads and its
  commands are refused with a message that says what is missing. A connection pins the
  version `config.yaml` names, as it pins a CLI's detected version.
- **One command per tool.** `tool` holds the server's name for it; `path` holds tg's command
  words, which follow the usual pattern rules (lower-case letters, digits and dashes), so
  `demo_get_doc` becomes `get-doc` through the mapping, never through a looser pattern (D50).
  An MCP command takes **flags only**: each tool property is a flag, its long name tg's
  spelling (`--doc-id`) and `property` the server's (`doc_id`) when they differ. Positional
  arguments are refused, and so is `cache_seconds` (MCP results are not cached).
- **Types from the schema.** A drafted grammar maps `string` to string (enum when the
  schema lists values), `integer` and `number` to int (with whole-number bounds; a number is
  drafted as an int, which refuses a fraction: narrower, never wider),
  `boolean` to bool, and an array of those to a repeatable flag. An **object argument** (or
  an array of objects) is, per pack, either `forbidden` or one `json` value: one JSON value,
  checked to be well formed, a single value, with no key given twice, at most 64 levels
  deep, and of the top-level type its `json_schema` declares, and
  nothing else (D50). A `json` value is always `free_form`, and so is its command; a rule may
  forbid it, not constrain its contents. Its canonical text is the compacted JSON, which the
  execution log records and the server receives as a JSON value.
- **A tool's required properties are not repeated in the grammar**: the
  server refuses a call that lacks one, and a missing property reaches nothing a present one
  would not. A property that names a target is required through `target.required`, which
  is a safety check, as for a CLI.
- **What the server receives.** The arguments object is built from the values the backend
  argument list was rebuilt from, after argument constraints: a string, enum or date as a
  JSON string, an int as a JSON number, a bool as `true` or `false` (a flag given
  `=false` sends `false`), a `json` value as itself, a repeatable flag as an array. Every
  value is checked again as the parser checks it, so a constraint's fixed or fill value can
  never carry another type. The execution log keeps the rebuilt argument list as for a CLI.
- **Values the gateway sets.** A `gateway_only` flag in an MCP pack must say what the gateway
  sets it to (`gateway_value`); the one value today is `work_folder`, the call's own work
  folder, for a server that writes result files (an `output_folder` property, say).
- **Read or write comes from the grammar.** A server's annotations (`readOnlyHint`,
  `destructiveHint`) are never trusted: backend tests found them wrong in both directions. A
  tool the grammar does not mark `read` cannot be enabled or run; a write tool may be listed
  in the catalog and never runs. Help comes from the reviewed grammar, not from the server's
  descriptions.
- **Targets.** As for a CLI pack, from flags the grammar names. A tool that cannot name its
  target, so would reach targets the whitelist never saw, is left out of the grammar
  (a status tool that checks every instance, or a tool that acts on a resource by its own
  id).
- **Results.** Structured content is printed as JSON on standard output; otherwise the text
  items, each ending with a line break. Other content (images, audio, resources and links to
  them) is counted on standard error and not shown. A tool error (`isError`) prints its text
  on standard error and exits 1; a JSON-RPC error exits 1 with its message on standard error.
  The output limit cuts the printed result (exit 122); a single message larger than the
  output limit plus 1 MiB stops the server, since the rest of the stream cannot be trusted.

## 7. `tools.lock.yaml`

The list of backend versions the gateway may install into its tool store. Changing it is a
reviewed change to the repository: `tg tools sync` installs only what it lists, so an agent,
or anything acting through the admin API, can at most install a reviewed, checksummed
version. `config.yaml` names it (`tools.lock_file`, absolute or relative to the config
file); with none there are no store versions. `examples/tools.lock.yaml` is a worked
example with invented URLs.

```yaml
schema: tg-lock/v0
tools:
  - pack: gcx
    version: 1.9.1
    platform: windows-amd64
    url: https://downloads.example.test/gcx/v1.9.1/gcx_1.9.1_windows_amd64.zip
    sha256: 0000000000000000000000000000000000000000000000000000000000000000
    unpack: zip
    executable: gcx.exe
```

| Field | Meaning |
|-------|---------|
| `pack` | A loaded pack's id. A CLI pack started through an entry script or the Java launch form (sf, rd) cannot be installed from the store yet |
| `version` | `MAJOR.MINOR.PATCH` in digits, inside the `versions` range of the pack's grammar. A pack has exactly one grammar today, so every version of a pack, host or store, uses it; a version outside its range is refused |
| `platform` | `windows-amd64` or `linux-amd64`. Only the entries for the core's own platform are installed; others are listed as `other_platform`. A core on any other platform has no tool store: a sync or dry run is refused (`409 platform_not_supported`) |
| `url` | An `https` URL with a host, no user name or password and no fragment |
| `sha256` | The archive's SHA-256: 64 hex characters (either case) |
| `unpack` | `zip`, `tar.gz`, or `file` (the download is the program itself, written under the name `executable` gives) |
| `executable` | The file the version starts, relative to its folder: forward slashes, each segment letters, digits, `.`, `-`, `_` or `+`, never `.` or `..`, no drive. For a CLI pack its name is the program `pack.yaml` names for that platform (`executable.windows` or `.linux`); for an MCP pack it is `server.script`, or, with no script, `server.command` (`.exe` added on Windows). A `.bat`, `.cmd` or `.ps1` is refused (D55) |

**Strict parsing.** An unknown or repeated field, a missing or empty field, and a second
entry for the same pack, version and platform are refused, and so is every check above.
Every problem names its line (`tools.lock.yaml:6: tools[0].url: must be an https URL`); a
lock file with any problem is refused whole, the core does not start on it, and a sync
installs nothing.

**What a sync does** (`tg tools sync`, `POST /platform/tools/sync`, platform administrators
only, never a scope token), for each entry of this platform whose folder is not in the
store:

1. Download the URL into a temporary folder inside the store (`tools/.sync-*`), with Go's
   own HTTP client: the system's certificate pool, `HTTPS_PROXY`, redirects only to
   `https` (at most five), status 200 only, and bounds on time (`tools.download_timeout`,
   default 10 minutes) and size (`tools.max_download_mib`, default 512). A body shorter
   than its declared length is refused.
2. Check the archive's SHA-256 against the entry before anything is unpacked.
3. Unpack: entries are plain files and folders only. An absolute name, a drive, a
   backslash, `..`, a symbolic or hard link, a device file or pipe, a name given twice,
   more than 200,000 entries, or files adding up to more than `tools.max_unpacked_mib`
   (default 2048) are refused. No mode from the archive is kept; on Linux the named
   executable, and nothing else, is made executable.
4. Check the executable is a plain file, and record its own SHA-256.
5. Move the unpacked folder to `<state folder>/tools/<pack>/<version>/<platform>/` in one
   rename (tried again for up to about 200 ms when Windows refuses it for a moment, as a
   virus scanner holding the new program can make it do, as for `core.json`).

An installed version's folder is never overwritten or deleted. An entry that fails leaves
no folder (the temporary folder is removed through `internal/state`'s guarded helpers) and
its version is recorded `failed` with the reason; the next sync tries it again. The
gateway never runs a program it downloaded during a sync, nor any installer or package
manager.

**At every start** the core mirrors the lock file's entries for its platform into
`backend_version` (origin `store`, data-model.md): `declared` until installed;
`installed` while its folder is there, it was installed from the archive the entry names,
and its executable still has the hash recorded at install; `failed` with a reason
otherwise (a program changed since install, a folder sync never made, a lock entry whose
sha256 changed for a version already installed, a missing MCP script); `retired` once
the entry leaves the lock file (its folder stays; removing it is a later, explicit
command). A connection pins a store version like a host one, and is refused, with the
reason, while it is not installed.

**MCP packs.** An MCP lock entry is a prebuilt archive: the server with everything it
needs, unpacked like a CLI. The core starts the pack's `server.command` (from the version's
folder, else from `PATH`, as for a host install) with `server.script` from that folder.
`mcp_servers` in `config.yaml` stays for servers installed by hand.

## 8. Open points

- Whether one grammar file per major version is the right grain, or one per release.
- Free-form arguments are described (section 10), and the gateway does not check
  inside them (D49, D50). `glab api` stays out of the grammar as a command; since D138 a
  grammar may run fixed GET endpoints of it through a backend template (section 14).
- How output shaping is declared: field selection and size limits per command.
- Whether `project-path` should also accept a URL on the connection's own host.

## 9. Generating a grammar and discovery

A grammar is drafted from the CLI's own listing, then curated by a person. Nothing here runs
a CLI: a person captures the listing (telemetry and update checks off) and the gateway reads
the file.

```
tg packs generate --from sf --listing packs/sf/listing/sf-2.126.4-commands.json \
  --pack sf --versions ">=2.126.4 <3.0.0" \
  --command "data query" --read "data query" \
  --forbid "--file=Reads a local file." --target "--target-org=org"
tg packs generate --from twg --listing packs/twg/listing/twg-1.4.6-help-map.json \
  --describe packs/twg/listing/twg-1.4.6-describe --pack twg --versions ">=1.4.6 <2.0.0" \
  --command "jira workitem get" --forbid "--output-file=Writes a local file." --target "--site=site"
tg packs diff --from sf --old <older listing> --new <newer listing>
```

- **Listings read:** `sf commands --json` (every command with its flags; no read or write
  marker), and `twg help-map --all -o json` (every command; a name ending in `*` writes,
  one ending in `?` has unknown access; the global flags on one line) with a folder of
  `twg help describe "<path>" -o json` outputs for the commands' flags and arguments.
  Hidden commands, hidden or deprecated sf flags, and flag aliases are left out. `--from gcx`, `--from rd` and `--from m365` are in section 11.
- **Never a read it cannot prove.** The draft says `operation: read` only when the twg help
  map marks the command plain, or, for sf, when the person names it with `--read`.
  Everything else, `?` included, is `write`, which can never be enabled. A `--read` for a
  command the listing marks as a write or unknown is an error.
- **Targets:** every flag named with `--target` names that kind and makes the target
  required. A read with no such flag gets `required: false` and a comment: the gateway
  refuses a command whose target cannot be worked out, so a reviewer must decide. A write
  is drafted to keep the write contract (section 16, D146), so the draft loads: `risk: high`
  (with a review comment; a read is drafted `medium`) and a required target. A write with no
  target flag is left out of the draft and named in a comment above `commands` ("a write
  needs a required target: add it by hand"); when every command named is such a write,
  there is no draft and the command fails. A draft
  has no `target.secondary`: for a pack with secondary kinds (twg) the reviewer adds one to
  every command, and the pack does not load until each command has it (section 4.1).
- **Types:** `bool`, `enum` (sf's `options`, twg's `{a|b}`) or `string`. A reviewer narrows
  strings (`int`, bounds, a `format`, `max_length`), adds `free_form`, and forbids flags
  that read or write local files (the draft flags names with `file`, `dir`, `path` or
  `folder`).
- **Discovery diff:** commands added and removed, and per command the read or write marker
  changed, flags added or removed, flags retyped (type, enum values, short name,
  repeatable, required) and arguments changed. For twg, flags are compared only where both
  versions have a describe output. The catalog's review states (`new`, `changed`) remain
  the gate for what runs; the diff tells the reviewer what to look at.
- **Listings in the repository:** `packs/<id>/listing/` keeps the listing each grammar was
  drafted from, checked for user names, paths and other personal details before it was
  added. The core never reads it.
- **MCP tool lists.** `--from mcp` reads a captured `tools/list` result (the result
  object, a JSON-RPC response holding it, or a capture file with `tools` among other
  fields). A tool's command words are its name without `--prefix`, in lower case, with `_`
  and spaces as dashes; `--map <tool>=<words>` names them where that rule gives none or the
  wrong ones, and two tools that would make one command are an error. Each input-schema
  property becomes a flag as section 6 says, with a comment where the schema requires it (the
  server refuses a call without it; tg does not repeat that check, which would close nothing),
  for a property that may name a file or folder, an object or list (forbid it or keep it as
  one `json` value), a `number` drafted as an `int`, or a type the generator cannot
  read. There is no marker the generator trusts: a draft says `read` only for a command
  named with `--read`, and notes the server's `readOnlyHint` as a suggestion. The diff of two
  tool lists also reports a tool whose description changed (its text can carry instructions
  aimed at an agent, threat B3), a changed `readOnlyHint`, and per flag a changed property
  name, bounds, declared types or description.

## 10. Free-form commands (decisions D49 and D50)

Some commands carry a whole query in one value: `sf data query --query <SOQL>`, `twg jira
workitem query <JQL>`, `twg confluence search query <CQL>`. The gateway wraps the tool layer
(D50): it checks commands, flags and arguments by type, targets, policy, limits and scopes,
and **does not parse or restrict the contents of a free-form value**.

- Such a value is marked `free_form: true`, and so is its command. The parser checks it as
  any string (not empty, no control or bidirectional formatting character (D95), at most
  4096 bytes, and as a positional it
  may not start with a dash; a flag value that starts with a dash is passed as
  `--flag=value`), so it can never become a flag.
- **One whole permission** (D49): enabling a free-form command allows any query the backend
  login can run against a target on the whitelist. It is enabled per tenant like any read
  command, and still bounded by its target (the org or site must be on the whitelist), by
  policy, limits and scopes, and by what the login itself may read. The catalog and the
  admin API show `free_form` so the UI can say so.
- **Deferred** (D49): no SOQL, JQL or CQL parsing; no limits by Salesforce object or field,
  Jira project or Confluence space inside a query; no row limit inside the query. A project or space whitelist (targets, D56) refuses a free-form query (which names none)
  unless it holds `*` for the site. Where a
  command takes a space as a flag (`twg confluence content list --space`), it is a secondary
  target, limited by whitelists and scopes (section 4.1); before secondary targets, a rule limited
  it with an argument constraint (`values`).
- Flags around a free-form value stay in the grammar where a rule may want to forbid them
  with an argument constraint (`sf data query --use-tooling-api` and `--all-rows`, D51).

## 11. CLI packs for Grafana, Rundeck and Teams (decision D53)

`packs/gcx/`, `packs/rd/` and `packs/m365/` are CLI packs in the pattern of glab, sf and twg:
read-only, with what each CLI's help shows as a write, sign-in, configuration or free-form
HTTP left out (each grammar's header lists it). Their `listing/` folders keep the captures
the grammars were drafted from; nothing here ever ran the CLIs.

```
tg packs generate --from gcx --listing packs/gcx/listing/gcx-1.9.1-help.json --pack gcx \
  --versions ">=1.9.1 <2.0.0" --command "metrics query" --read "metrics query" \
  --forbid "--context=Switches the server." --target "--datasource=datasource"
tg packs generate --from rd --listing packs/rd/listing/rd-2.2.1-help.json --pack rd ...
tg packs generate --from m365 --listing packs/m365/listing/m365-12.0.0-help.json --pack m365 ...
```

- **Listings read.** `gcx`: the JSON of `gcx commands -o json --flat` (each command's path,
  description, positional usage and local flags typed by cobra: `bool`, `string`, `int`,
  `stringArray`), with some commands' `--help` text; the global flags are the union of the
  help texts' "Global Flags:" sections; a command gcx marks Grafana Cloud only says so in
  its summary. `rd` and `m365` have no listing of their own: the captures are their `--help`
  text parsed into JSON. rd's flags are boolean, string or list (a repeatable string); a
  short name a grammar cannot hold (`-%`) is dropped and a long one it cannot hold (the
  capture's `--component[`) is named in the draft. m365's option specs give `<x>` (a
  required option), `[x]` (optional) or no value (drafted as a bool); names keep their camel
  case; a command whose options were not captured is not described.
- **No marker, no types.** None of the three marks reads and writes, so a draft says read
  only for a command named with `--read`. rd and m365 give no types: a value is drafted as
  a string with a note, and the reviewer chose int, enum, date and formats from the help's
  wording; each grammar says where it guessed.
- **Server and credential.** The server is the connection, never a flag: `GRAFANA_SERVER`
  and `RD_URL`, each set to `https://<the connection's upstream>` (`connection.host` with a
  scheme, checked as the admin API checks it; a CLI pack with a host variable never runs
  without a valid one). gcx's login (basic auth, or a service-account token, as
  `one_of` sets) and rd's token are credential variables (section 2). m365 keeps the
  developer's own sign-in.
- **Targets.** gcx: the datasource (`grafana-uid`), primary, with environments, because the
  server is fixed per connection and environment and a datasource uid belongs to one server.
  rd: the project (`rundeck-project`), with environments. m365: the team (`guid`), with the
  channel (`teams-channel-id`) a secondary kind inside it (D56). Names are refused where a
  CLI takes an id or a name. Architecture.md section 9 has the details.
- **Forced limits:** `m365 teams team list` only with `--joined`, and
  `teams message list` only with `--since` (both `required`); m365 12 has no row-limit
  option on any teams list command. gcx refuses `--limit 0` (unbounded) on `logs query` and
  `metrics list-names`; rd refuses `executions query --autopage`. A tenant that wants a
  limit set when the caller gives none writes an argument constraint with
  `"absent": {"fill": N}` (architecture.md section 9); no other mechanism was
  needed.
- **Lists bounded by their target** (decision D62): the m365 lists that m365 12
  cannot limit and that act on one team or channel (`channel list`, `channel member list`,
  `user list`, `team app list`, `tab list`, `message reply list` and the settings lists)
  stay in the grammar, bounded by the whitelisted team or channel and the pack's time and
  output limits.
- **rd** starts through the Java launch form (`executable.java`, D61); gcx through its own
  program with `GCX_CONFIG` set by `environment.gateway`.
- **No cache with credentials**: a CLI pack that declares credential
  variables may not give a command `cache_seconds`.

## 12. Onboarding (decision D71)

Setting up a backend by hand takes six to nine admin commands per pack and environment: a credential reference and its secret, the connection, a review and
enable per read, one tenant allow rule, the whitelist, and ids found by running a read
first. D71 replaces that with guided onboarding: one core operation per pack and
environment (plan, apply, rotate, status) with `tg connect` and the admin UI's
"Add connection" page on top. The optional `onboarding` block is the data they read,
so that onboarding needs no pack-specific code. It is data only: text, links with named
placeholders, command words, fixed argument lists and JSON paths. Nothing in it is a
script, a shell or a text that is run.

```yaml
onboarding:
  host_example: gitlab.example.test
  credential_help:
    local:
      text: >-
        Nothing to create: sign in once with glab auth login on this machine.
    docker:
      text: A GitLab personal access token with the read_api scope.
      link: "https://<host>/-/user_settings/personal_access_tokens?name=tg&scopes=read_api"
  variables:
    - {name: GITLAB_TOKEN, prompt: Your GitLab personal access token (scope read_api)}
  verify:
    command: mr list
    args: [--per-page, "1", --output, json]
  default_reads: [mr list, mr view, ci status, repo view, repo list, ci list, ci get, mr approvers, release list, label list]

# sf (excerpt): the client may fetch the auth URL from the person's own sf login
  host_import:
    variable: SFDX_AUTH_URL
    args: [org, display, --verbose, --json, --target-org, "<org>"]
    value: result.sfdxAuthUrl
    answers: {org: result.username}

# an MCP pack (excerpt): where the whitelist choices come from
  targets_from:
    - {kind: project, command: list-projects, items: $, value: Id, label: Name}
```

| Field | Meaning |
|-------|---------|
| `host_example` | Optional: an invented host of the kind the connection's host is, shown as the example where the person types the host (the admin UI's placeholder, `tg connect`'s question; the plan's `host_example`). A host name in lower case of two labels or more, with no scheme, user name, port or path. Every shipped pack has one, an invented `*.example.test` host (`TestShippedOnboarding`); never a real host |
| `credential_help.local`, `credential_help.docker` | Per mode (`config.yaml`'s `mode`: `local` is mode 1, `docker` mode 2), what the person creates and where: `text`, one line of at most 600 characters, and an optional `link`. Local mode often needs nothing (the developer's own CLI login). Both are required, except that a pack a container cannot run (`container.refused`) has no `docker` entry (the loader refuses one): in docker mode the onboarding shows the `container.refused` reason. Modes 3 and 4 are not built; their onboarding is decided with them |
| `variables` | A one-line prompt (at most 200 characters) per credential variable: `name`, an exact variable, or `pattern`, one of the pack's patterns written `prefix<NAME>suffix` (`DEMO_<NAME>_PASSWORD`). Not per mode: which of them a mode asks for follows from `connection.credential` (below), so the two cannot drift |
| `choices` | One label per set of `connection.credential.one_of`, in order (one line, at most 100 characters). The person picks one set, and only its variables are asked for. Only with `one_of`, and then required |
| `host_import` | Optional, CLI packs only: a step the **client** may run on the person's machine, with their confirmation, to fetch one variable's value. `variable`: one of `variables`' names. `args`: the arguments after the pack's own program, which the client starts as the core starts it in local mode (the program `executable` names, through its entry script or Java launch form; never a shell); a fixed list that starts with the words of a read command of the grammar. `value`: the JSON path of the secret in the program's answer. `answers`: optional, target kind to the JSON path of a non-secret answer the import can also fill (sf's username as the org) |
| `verify` | The one cheap read the core runs, through the normal command path, after saving a connection, to show it works: `command`, a read of the grammar, and `args`, fixed arguments after its words. Required |
| `targets_from` | Optional, per target kind: a read whose answer lists the choices for the whitelist. `kind`, `command` and `args` as for `verify`; `items`, the JSON path of the list in the answer; `value` and `label`, the paths inside each item of the value the whitelist gets and of what the person is shown (the value when `label` is empty). Choices are offered, never preselected (D71). Left out where no read of the grammar lists the kind |
| `default_reads` | The read commands offered for review and enabling on a new connection. Required. `verify` and every `targets_from` command must be among them, since they run through the normal command path |

**Which variables a mode asks for** (`Pack.CredentialTakes`). A pack with credential
variables (`connection.credential.variables`, `variable_patterns`, `one_of`; every MCP
pack) takes the same ones in both modes. A CLI pack without them takes nothing in local
mode (the developer's own login) and, in docker mode, the isolated route's `secret_env`
(with `optional_env`, which is optional) or its login import's `secret`. A pack a container
cannot run takes nothing in docker mode. The loader refuses a prompt for a variable or
pattern the pack takes in no mode, and requires a prompt for every variable a mode needs:
every exact name of `variables` and of every `one_of` set, every pattern of a `one_of` set,
`secret_env` and the import's `secret`. `optional_env` and patterns outside a set may be
left out (twg's `TWG_USER`, an untested route, has no prompt). `optional_variables` (D126)
are taken in both modes as optional, and their prompts may be left out too.

**Optional variables in set-up** (D126). For a pack whose credential variables are all
optional, the plan lists each with `required: false` and its credential step is
`not_needed` while none is named. `tg connect` asks for each "`<prompt>` (`<NAME>`,
optional): y to give it, Enter to skip"; with none given it asks no provider, makes no
reference and sets no secret. The admin UI shows a box per variable ("Give `<NAME>`
(optional)"), unticked; where the secret is kept is asked only once one is ticked. Apply with
no variables makes the connection on the `host` reference, which holds nothing; apply with a
`provider` or `file` but no variable is `422 invalid_variables`; apply naming them makes a
reference as for a required variable. `tg connect` reads the values of those answered `y`
before apply, hidden, so Enter (or only white space, D134) at one's prompt leaves it out and
the connection goes without it; an empty value is never stored. A connection made without them keeps that: naming one on a
rerun is `409 choice_differs`, `--rotate` is `409 nothing_to_rotate`, and a token is added
by hand (`tg admin credential add`, then `tg admin connection update <name> --credential
<id>`).

**Targets.** The arguments of `verify` and `targets_from` never name the command's target:
the core adds it through the command's first flag or argument source, from the
connection's host when the target kind is `connection.host.target` (twg's site), else from
the person's first whitelist pick of that kind (glab's repository, sf's org, gcx's
datasource). A command whose target is optional is run without one. A command
that must name a secondary target cannot be used (the core has nothing to fill it with).
A `targets_from` command for a secondary kind takes the kind's parent as its target (m365's
channels of a picked team); any other target it needs must be the connection's host or a
kind listed earlier in `targets_from`, so the core can fill it in order.

**Placeholders.** A `link` may hold only `<host>`, the connection's host, filled by the
core. A `host_import` argument may be only `<kind>`, the whole value of a flag or argument
that names a target of that kind: the person's answer, which the client is to check as the
grammar checks that flag before running anything. There is no other placeholder, and
none in `verify` or `targets_from`, whose arguments are fixed. A text is shown as written.

**JSON paths** are `$` (the whole value) or keys of letters, digits, `_` and `-` separated
by dots (`result.sfdxAuthUrl`); no index or wildcard.

**What the loader checks** (in `pack.yaml`, after the grammars load; each problem names its
field):

- Unknown fields, in the block and in each entry, as everywhere in the format.
- `host_example`: a lower-case host name of two labels or more, at most 253 characters; no
  scheme, user name, port, path, space or control character.
- `link`: an `https` URL with a host, no user name or password, no space or backslash, at
  most 1000 characters, and no placeholder but `<host>`.
- Every command named (`verify`, `targets_from`, `default_reads`, the start of the host
  import's `args`) is in every grammar of the pack and is a `read`; never one that reads
  the caller's working folder (`needs_local_files`), and never one that prints a credential
  (`exposes_credentials`, threat B5), except the host import, which runs on the person's
  machine and never through the gateway (sf's `org display` is the point of it).
- Fixed arguments: each flag is one of the command's, by its long or short name, never
  forbidden or `gateway_only`, given once unless repeatable, with its value as the next
  argument (no `--flag=value`); a value is not empty, holds no control character, does not
  start with a dash (nor with `@` in an `at_files` grammar), is one of an enum's values, is
  a whole number within an int's bounds, and is within `max_length`. Positional values fill
  the command's arguments in order. Every `required` flag and required argument the core
  does not fill is given (m365's `--joined`). In `verify` and `targets_from` no argument
  names the command's target, and a command that takes its target as an argument takes no
  other positional. In the host import a target value is its placeholder, and a command that
  needs a target names it, so the program never falls back to a default of its own. A
  `format` is not checked here (the grammar package does that when the command runs).
- `variables`, `choices` and `host_import.variable` agree with `connection.credential` as
  above; `host_import.answers` names target kinds of the pack; `targets_from` names each
  kind once, never the connection's host's kind, and never with a command that needs that
  kind itself; JSON paths are well formed.

**Not in the block.** The rule: onboarding is to write one tenant allow rule per
connection, and its shape would be the same for every pack (the pack, every command, the connection's
environment), with the per-tenant enable switch on `default_reads` as the narrowing, so
the block does not repeat it. The person's own env-file mapping (which of their variables
holds which secret) is their own configuration (D71), never a shared pack's.

**Review state.** Adding or changing the block changes `pack.yaml` and so the pack's
content hash, but no grammar entry, so no command's `schema_hash` moves and no command goes
back to review.

**Unverified in the shipped packs** (each marked by a comment where it is): the Grafana
service-account and Rundeck profile page paths; gcx's `datasources list`
answer being a list at the top; m365's channel list fields; rd's whole JSON answer (rd has
not been run against a server); twg's verify read (`jira workitem search`, not run against a real instance);
sf's `result.username`. The GitLab token link and the TWG app token link are as recorded in
`guide.md`.

## 13. SQL packs (decisions D97 to D101)

`packs/sqlcmd/` (SQL Server through Microsoft's go-sqlcmd) and `packs/psql/` (PostgreSQL
through psql) carry an agent's ad-hoc SQL, so every query is tracked and logged (D97). The
agent types the native command: `tg sqlcmd -S sql1.example.test -d appdb -Q "SELECT 1"`,
`tg psql -h pg1.example.test -d appdb -c "SELECT 1"`. Each has one command, `query`, a
read of risk high whose query is one free-form flag (D49): tg does not parse SQL, so the
connection's login decides what a query can read or change (D98; guide.md, "SQL Server and
PostgreSQL"). The server is the primary target (`server`, per environment, the connection's
host through `connection.host.target`), the database a required secondary one (`database`).
The login is the connection's credential (`SQLCMDUSER` and `SQLCMDPASSWORD`, `PGUSER` and
`PGPASSWORD`; D99). Both are refused in a container (`container.refused`, D100). Neither has
an onboarding block: its verify read is required, and the one command must name a database,
which onboarding cannot fill (section 12); onboarding also types a command's words, which a
flags-only command does not take.

```yaml
commands:
  - path: query
    operation: read
    risk: high
    free_form: true
    flags_only: true
    target:
      required: true
      from: [flag:server]
      secondary: {kind: database, required: true, from: [flag:database-name]}
    added_flags:
      - {long: --disable-variable-substitution, short: -x}
      - {long: --application-intent, short: -K, value: ReadOnly}
    flags:
      - {long: --server, short: -S, type: string, format: hostname, target: server}
      - {long: --database-name, short: -d, type: string, format: mssql-database, target: database}
      - long: --query
        short: -Q
        type: string
        required: true
        max_length: 4000
        free_form: true
        refused_start:
          prefixes: [":", "!"]
          words: [ED, EXIT, QUIT, RESET, "ON"]
```

- **Flags-only command** (`flags_only`). sqlcmd reads a first word such as `query`,
  `config` or `install` as a subcommand of its modern CLI, and psql reads one as a database
  name, so the rebuilt list must start with a flag. Such a command is typed with no command
  words and its rebuilt list holds none; its `path` only names it (policy, logs, help, the
  catalog). It is matched when no word command matches and the caller typed nothing or a
  first argument that starts with a dash; a typed word, its own path included, never matches
  it (`unknown_command`, whose message says the command takes no word). The loader refuses
  it in an MCP pack, a second one in a grammar (a list of flags could be either), any
  positional argument (a typed word must never be both a command and an argument, and a
  positional would come first in the rebuilt list), and a flags-only command with neither an
  added flag nor a required flag (its list could be empty). Word commands beside it load:
  with no positionals, a list is one or the other.
- **Flags the gateway adds** (`added_flags`, D101). Listed per command; put into every rebuilt
  list right after the command words, before positionals and the caller's flags, in the order
  listed: `--long` alone, or `--long value`. sqlcmd: `--disable-variable-substitution` (`-x`,
  no `$(var)` substitution) and `--application-intent ReadOnly` (`-K`; it only routes inside
  an Always On group and enforces nothing); psql: `--no-psqlrc` (`-X`) and `--no-password`
  (`-w`). The caller can never give one: its long or short name, in any form, is
  `forbidden_flag` ("added by the gateway"). They are not values of the request, so an
  argument constraint can neither see nor change them, and `Rebuild` puts them back. The
  loader refuses an added flag that shares a long or short name with a flag of the command
  (the caller could give or override it), a name given twice, an MCP pack, and a value that
  is not one plain line of at most 200 characters or that starts with `-` or `@`. A flag
  that would undo one (psql's `--password`, `-W`, beside `--no-password`) is a `forbidden`
  flag of the grammar with that reason; any other flag is refused as unknown anyway. Help
  shows them as added by the gateway.
- **A flag from a connection setting** (D140). sqlcmd declares `connection.settings: [{name:
  encrypt, values: [default, mandatory, strict, optional, disable], default: default}]`, and
  its `query` adds `{long: --encrypt-connection, short: -N, setting: encrypt}`: a connection
  with any value but `default` gets `--encrypt-connection=<value>` right after the fixed
  added flags; `default`, or no setting, adds nothing, so go-sqlcmd's own default applies.
  The values are go-sqlcmd's own canonical ones, passed as they are (its short forms and
  synonyms, `m`, `true`, `no` and the rest, are not tg's values). What each does, read from
  go-sqlcmd v1.11.0 (`cmd/sqlcmd/sqlcmd.go`: `-N` defaults to `default`, line 479; the
  accepted values, lines 543-551; `s`, `o`, `m` map to `strict`, `optional`, `mandatory` and
  anything else is passed on, lines 770-779; `pkg/sqlcmd/connect.go`: `default` puts no
  `encrypt` into the connection string, lines 168-170) and go-mssqldb v1.12.0, which it pins
  (`msdsn/conn_str.go`, `parseTLS`, lines 305-362; `tds.go`, lines 1057 and 1264-1305):
  `default` is `EncryptionOff` with the server's certificate trusted unchecked (no `encrypt`
  parameter sets `trustServerCert`), so TLS for the login packet only and the session in
  clear after it (and no TLS at all when the server answers that it cannot encrypt);
  `optional` is `EncryptionOff` with the certificate checked; `mandatory` is
  `EncryptionRequired`, the whole session in TLS, refused by a server that cannot encrypt;
  `strict` is `EncryptionStrict` (TDS 8), the certificate always checked; `disable` is
  `EncryptionDisabled`, no TLS at all. The grammar has no `-C` (trust the server
  certificate), so `optional`, `mandatory` and `strict` always check it. The value is joined
  to the flag because `-N` takes an optional argument. `-N` and `--encrypt-connection`, in any form, stay
  `forbidden_flag` from the caller ("set by the gateway from the connection's encrypt
  setting"), whatever the connection's value; before D140 the grammar listed it as a
  `forbidden` flag. The connection's values reach the parser (`grammar.ParseWith`), are kept
  on the request (`Request.Settings`) so a rebuild after argument constraints
  (`RebuildWith`) and the log's free-form positions keep the flag, and are checked against
  the declaration there too (a wrong one is the gateway's error, 123, never a refusal). Pack
  test cases give them with `settings: {encrypt: disable}`. Why a server that cannot speak TLS needs it: with no flag or `optional` the TLS handshake
  (both do one for the login) fails, and `disable` works; with `disable` the login and the
  results cross the network in clear, and with `default` or `optional` the results do
  (threat model C28).
- **Several servers per environment** (host-target routing). The server is the connection's
  host (`connection.host.target: server`), so a tenant may have a sqlcmd (or psql) connection
  per server in one environment, and `-S` (`-h`) picks the one a command runs on
  (architecture.md section 10.1). Each has its own credential reference.
- **Refused starts** (`refused_start`). A free-form string may list `prefixes` and
  first `words` it may not start with. The value's leading spaces are skipped (only spaces:
  a tab is a control character, refused before this, so a value is one line); then each
  prefix is compared with its start and each word with its first word (up to the first
  character that is not a letter, digit or `_`, or the end), without regard to case (Go's
  simple case folding, the one go-sqlcmd's `(?i)` command patterns use). So `EXIT(SELECT 1)`
  and `ON ERROR` start with the words `EXIT` and `ON`, and `EDITION_X` does not start with
  `ED`. A match is `bad_format`, with a message that names the entry and never
  quotes the value; a later colon, backslash or word is not looked at. The same check holds
  for a value an argument constraint sets. psql `-c`: a value whose first character is `\`
  runs one meta-command (`\!`, `\copy ... program`, `\g |cmd`, `\o`, `\i`, `\w`, `\e`,
  `\cd`, `\setenv`, `\lo_export`), otherwise psql sends the whole string to the server, so
  `prefixes: ["\\"]` (stricter than psql, which looks only at the first character). sqlcmd
  `-Q`: go-sqlcmd's command patterns (`pkg/sqlcmd/commands.go`) match only at the start of a
  line, after spaces and tabs: `:!!` runs a program, `:r` reads a file, `:connect`,
  `:setvar`, `:out`, `:error`, `:listvar`, `:list` and `:xml` need their colon, and `!!`,
  `ED`, `EXIT`, `QUIT`, `RESET` and `ON ERROR` may go without it (`EXIT(query)` runs the
  query and exits). So `prefixes: [":", "!"]` and `words: [ED, EXIT, QUIT, RESET, ON]`;
  the word rule is stricter than go-sqlcmd's patterns (`QUIT;` and `ED-x` are refused too).
  `GO`, the batch terminator, is not refused: in `-Q` text it ends the one batch, which
  then runs (or, empty, does nothing), once. The loader
  allows `refused_start` only on a free-form string, requires an entry, and refuses an empty
  or multi-line entry, a prefix starting with a space, a word holding anything but letters,
  digits and `_`, and an entry given twice (case aside).
- **ASCII-only values for psql** (D102, `executable.ansi_command_line`, section 2). psql.exe
  reads an ANSI command line, so a full-width backslash or quote in a value tg accepted would
  reach it as `\` or `"` (on cp1252: `-c "\uFF3C! calc"` became `\! calc`, and a
  full-width quote let a second `-c`, `-o` or `-f` in). Every psql value is therefore ASCII
  only; go-sqlcmd is a Go program and takes any text. rd (java.exe) carries the same mark.
  The mark is in `pack.yaml`, so it changes the pack's content hash, not a command's
  `schema_hash` (the hash covers grammar entries only, as for `at_files`).
- **Formats:** `hostname`, `mssql-database`, `pg-database` (section 4.1).
- **Two-part versions:** a version probe that captures `MAJOR.MINOR` reads as
  `MAJOR.MINOR.0` (section 2, `executable`).
- **Catalog.** `flags_only`, `added_flags` and `refused_start` are in a command's
  `schema_hash`, so changing one sends the command back to review; each is left out of the
  hashed entry when empty, so no earlier command's hash moved. The stored schema (the admin
  API's `Command.schema`) shows `refused_start` on its flag; the added flags and the
  flags-only mark are in the help text only (`tg <pack> <path> --help`, and the command
  detail's help text). **Known gap:** the admin API's command schema does not show the added
  flags, so the admin UI's review page cannot show what the gateway adds to a command it is
  asked to review; the reviewer reads the help text or the grammar (no
  contract change for now).
- **Flags that would undo an added flag** are `forbidden` flags of the grammar with that
  reason (psql's `-W`); there is no field naming them.
- **Flag names checked against the source.** sqlcmd's grammar was checked flag by flag
  (short and long name, value type) against go-sqlcmd's `cmd/sqlcmd/sqlcmd.go`; psql's
  long names were not checked against psql's documentation (nothing was downloaded) and
  stay unverified against a real instance.
- **Not built** (D100 and the decisions): Linux (`.tar.bz2` unpacking),
  Windows authentication, a port per connection (psql's `PGPORT` is 5432 in the pack
  and `-p` is forbidden; sqlcmd's server takes no port), and any SQL parsing or SELECT-only
  check (D98).

## 14. Backend templates (decision D138)

Some reads have no command of their own in a CLI, only a generic API route: glab has no
command that lists a project's files at a ref, prints a file or searches code, only `glab
api <endpoint>`, which reaches any path on the server (threat model A3, A4). A **backend
template** maps one tg command to one fixed endpoint of such a route, filled only from the
command's own typed, checked values. The caller types a native-shaped command; the template
decides everything else.

```yaml
  - path: repo file
    summary: Show the raw content of one file of a project at a ref (GET projects/:id/repository/files/:file_path/raw).
    operation: read
    risk: medium
    target:
      required: true
      from: [flag:repo, hint:git_remote]
    arguments:
      - { name: path, type: string, required: true, format: repo-path }
    use: [repo]
    flags:
      - { long: --ref, short: -r, type: string, format: git-ref }
    backend:
      args: [api, --method, GET]
      endpoint: [projects, "{repo}", repository, files, "{path}", raw]
      query:
        - { name: ref, value: "{ref}" }
# tg glab repo file src/main.go -R group/project --ref v1.2.3
#   runs: glab api --method GET projects/group%2Fproject/repository/files/src%2Fmain.go/raw?ref=v1.2.3
```

| Field | Meaning |
|-------|---------|
| `args` | The fixed words, 1 to 16, in order: each a plain word or a flag name (letters, digits, `_`, `.`, `-`; no placeholder), the first one a word (the backend's command word) |
| `endpoint` | The endpoint's path, 2 to 32 segments joined with `/`. The first is fixed text; each other is fixed text (letters, digits, `_`, `.`, `-`, not starting with `.` or `-`) or a placeholder `{name}` |
| `query` | Up to 16 parameters, in order, each `name` (lower-case letters, digits, `_`) and `value`: fixed text (letters, digits, `_`, `.`, `-`) or a placeholder `{name}` |

**Placeholders.** `{name}` names one of the command's flags by its reference name (the
`shared_flags` key, or the long name without its dashes, as `target.from` does) or one of
its arguments; a name that is both is refused. Each placeholder is filled with the value the
parser accepted (after argument constraints, section 9 of architecture.md: the template is
rebuilt from the constrained values like any list), **percent-encoded once**: every byte but
`A-Z`, `a-z`, `0-9`, `-`, `.`, `_` and `~` becomes `%XX` (`grammar.EncodeComponent`). So
`/` is `%2F` (a project path `group/project` is `group%2Fproject` and a file path
`a/b.go` is `a%2Fb.go`, as GitLab's API asks), and `:`, `?`, `#`, `&`, `=`, `+`, `%`,
spaces and every non-ASCII byte are encoded too: a value is always exactly one segment or
one parameter value, never a path step, a second parameter, a URL or a backend's own syntax.
A parameter whose value is absent, or a bool that is false, is left out (the backend's
default applies: GitLab's default branch, 20 per page); a true bool is `true`.

**Rebuild.** The list is `args`, then the endpoint: the segments joined with `/`, then `?`
and the parameters that have a value, as `name=value` joined with `&`, when any has one.
Nothing else: no command words, no added flags, no flag or positional of the caller's. A
segment value of `.` or `..` is refused even past the format (`bad_format`), and a segment
with no value is `missing_argument`. An endpoint longer than 4096 bytes once encoded is
`out_of_range` (D138: each value has its own bound, but encoding can triple one, so
the whole endpoint is bounded too and the request line stays near 4 KB; for glab a
`repo-path` is at most 1024 bytes, 3072 encoded, and a `git-ref` 255 characters).

**What the loader refuses** (each names its field):

- a template in an MCP pack, or in a `flag_style: single_dash` grammar (not needed yet);
- a templated command that is `flags_only`, has `added_flags` (fixed words go in `args`) or
  is `free_form` (every value it fills is typed and checked: a templated command takes no
  free-form value);
- a target that is not required, that comes from more than one flag or argument (hints may
  follow the one; a hint's value goes into it), or whose value is not a segment of the
  endpoint, so the endpoint always reaches the target the whitelist checked;
- a fixed word that is also a long or short name of one of the command's flags (a fixed
  word is never one the caller can give), a word holding anything but the characters
  above, a first word that is a flag, and no words;
- a fixed segment, parameter name or fixed parameter value outside the characters above
  (so a template holds no `:`, `/`, `?`, `&`, `=`, `%` or `#` of its own), a placeholder as
  the first segment, a parameter name given twice;
- a placeholder that names no flag or argument, names both, or is used twice;
- a placeholder filled by a repeatable, forbidden or gateway-only flag, a `date` or `json`
  value, a string with neither a `format` nor a `max_length`, or a bool in a segment;
- in a segment: a value that may be absent (it must be the required target, a `required`
  flag or a required argument), or a string without a `format`;
- a flag (other than a forbidden one) or an argument of the command that is in no
  placeholder: every value the caller can give is placed, so none is dropped silently.

**What the loader does not check** (D138): the meaning of the template. It checks the
template's shape and that no value can change it, not what the fixed text asks the backend
to do: a pack author could write `--method DELETE`, `--paginate` or another flag of the
backend among the fixed words, or a parameter named `sudo` or `private_token`, and it would
load. The control for that is review: a template is grammar content, so it is in the
command's `schema_hash` and a new or changed template sends the command back to review
before any tenant can run it, and a change to a shipped pack is a reviewed repository
change. Nothing checks that a command marked `operation: read` has a template that only
reads; the reviewer does.

**The catalog.** The template is in the command's `schema_hash` (left out of the hashed entry
when there is none, so no earlier hash moved), so a changed endpoint sends the command back
to review. It is not in the stored schema the admin API shows (the known gap of section 13
for added flags); `tg <pack> <path> --help` and the command detail's help text show it as
`Runs: glab api --method GET projects/<repo>/repository/files/<path>/raw?ref=<ref>`.

**Checks.** The pack's test cases give the exact rebuilt list. The pflag differential parses
it with glab api's own flags (section 4.1); `FuzzParse` checks every accepted templated list
against its template (the fixed words, one endpoint that decodes once to the request's
values, holds no `://` and nothing glab's placeholder pattern matches, and stays on the
host when read as glab reads it) and rebuilds it from the typed values; a templated list is
not re-parsed as a caller's input, since it is the backend's.

**glab's ten commands** (`packs/glab/grammar/1.x.yaml`), each `args: [api, --method,
GET]`. The first three (D138) have endpoints from GitLab's REST API docs
(`doc/api/repositories.md`, "List repository tree"; `doc/api/repository_files.md`, "Retrieve
a raw file from a repository"; `doc/api/search.md`, "Search a project", scope `blobs`; fetched
read-only from gitlab-org/gitlab); the other seven (D156) from
docs.gitlab.com's `api/commits`, `api/repositories` ("Compare branches, tags or commits") and
`api/pipelines` ("Get a pipeline's test report" and its summary), read. The docs
are current GitLab, not pinned to any server version. No path of the seven is a glab
command or alias at v1.115.0 (`internal/commands/project/repo.go`, `ci/ci.go`;
`TestTemplatePathsAreNotGlabCommands`). Every `page` is 1 or more and every `per_page` 1 to
100 (the shared flags):

| Command | Endpoint | Values | Risk |
|---------|----------|--------|------|
| `repo tree [<path>]` | `projects/{repo}/repository/tree` | `ref`, `path`, `recursive`, `page`, `per_page` | low |
| `repo file <path>` | `projects/{repo}/repository/files/{path}/raw` | `ref` | medium |
| `repo search-code --search <text>` | `projects/{repo}/search` with `scope=blobs` | `search` (at most 200 characters), `ref`, `page`, `per_page` | medium |
| `repo commits` | `projects/{repo}/repository/commits` | `ref_name` (`--ref`, `git-ref`), `path` (`repo-path`), `author` (at most 255 characters), `since`, `until` (`utc-timestamp`), `first_parent`, `with_stats`, `page`, `per_page` | low |
| `repo commit <sha>` | `projects/{repo}/repository/commits/{sha}` | the commit (`git-ref`: a hash, branch or tag) in the path | low |
| `repo commit-diff <sha>` | `projects/{repo}/repository/commits/{sha}/diff` | `unidiff`, `page`, `per_page` | medium |
| `repo compare --from <ref> --to <ref>` | `projects/{repo}/repository/compare` | `from`, `to` (both required, `git-ref`), `straight` | medium |
| `repo commit-mrs <sha>` | `projects/{repo}/repository/commits/{sha}/merge_requests` | `state` (`opened`, `closed`, `locked`, `merged`), `page`, `per_page` | low |
| `ci test-summary <pipeline_id>` | `projects/{repo}/pipelines/{pipeline_id}/test_report_summary` | the pipeline (an int, 1 or more) in the path | low |
| `ci test-report <pipeline_id>` | `projects/{repo}/pipelines/{pipeline_id}/test_report` | `page`, `per_page` | low |

Left out: the tree's keyset pagination (`pagination`, `page_token`) and `with_last_commit`,
the file's `lfs`, and the search's other parameters (`search_type`, `regex`,
`num_context_lines` and the scopes other than `blobs`). Of D156's: the commit list's `all`
(every commit of every branch, `ref_name` ignored), `order`, `follow` and `trailers`; the
commit's `stats` (GitLab's default, true, applies); the compare's **`from_project_id`, which
compares from another project and is never sent**, and its `unidiff`; the test summary's
paging. `ref_name` takes a revision range in GitLab (`a..b`), which `git-ref` refuses (no
`..`), as it refuses `HEAD~1`, `@{-1}` and `:id`. A commit in the path is one encoded
segment, so a branch `feature/x` is sent as `feature%2Fx`; that GitLab finds the branch from
that form is **not yet verified against a real instance**. The compare has no paging: a large answer is cut at
the pack's 1 MB output limit (exit 122), and GitLab sets `compare_timeout: true` when it gave
up. `TestShippedTemplates` (`internal/pack`) checks every shipped template is `api --method
GET` and names no `from_project_id`, `sudo`, `private_token` or `all` parameter. The search text may use GitLab's own
filters (`filename:`, `path:`, `extension:`), which narrow inside the project; it is not
free-form in tg's sense (a plain string, bounded and encoded), though GitLab reads it as a
query.

**How glab api reads the list** (read from glab v1.115.0's source, fetched read-only from
gitlab-org/cli at tag `v1.115.0`; `internal/commands/api/api.go`, `http.go`,
`internal/api/client.go`, `internal/cmdutils/factory.go` and `repo_override.go`), and why no
value can steer it:

- **A full URL or another host.** `httpRequest` (`http.go` lines 26-33) uses the endpoint as
  the whole URL when it contains `://`; otherwise it appends it, without a leading `/`, to the
  host's `/api/v4/` base URL, and `graphql` alone is the GraphQL route. A template has no `:`
  of its own and every value's `:` and `/` are encoded, so the endpoint never holds `://`,
  never starts with `/` and is never `graphql` (its first segment is fixed). The host is
  `--hostname` when given, else the git remote of glab's working folder, else the default
  host (`api.go` lines 345-355, `factory.go` lines 103-112: `GITLAB_HOST` from the
  connection); `--hostname` is never in a rebuilt list.
- **Placeholders.** `fillPlaceholders` (`api.go` lines 514-629, called on the endpoint at
  line 293) replaces `:fullpath`, `:id`, `:branch`, `:repo`, `:namespace`, `:group`,
  `:user`, `:username` and the combined forms anywhere in the endpoint, query included, with
  values from the working folder's git repository; there is no switch to turn this off. A
  template's fixed text holds no `:`, and every value's `:` is `%3A`, so nothing matches.
  `git-ref` and `repo-path` refuse `:` even before encoding.
- **The method.** `--method` defaults to `GET`, and only when it is not given do fields or
  `--input` switch it to `POST` (`api.go` lines 237, 256 and 301-303). The template gives
  `--method GET`, and no field, form, input, header, `--paginate`, `--include`, `--silent` or
  `--output` flag can be given: none is a flag of a templated command (`unknown_flag`).
- **A query string in the endpoint.** For a GET, fields would be added as a query
  (`parseQuery`, `http.go` lines 39-43 and 99-146); with none, the endpoint is passed to
  `url.Parse` unchanged (line 69) and `http.NewRequestWithContext` (`client.go` line 495), so
  its encoded path (`RawPath`) and query reach GitLab as built.
- **Output.** A JSON answer is printed as received when colour is off (`NO_COLOR=1` is set by
  the pack), anything else, such as a raw file, is copied as it is (`processResponse`,
  `api.go` lines 394-455); an error status prints the body and a `glab: ...` line on
  standard error and exits non-zero.
- **The repository override.** glab's root adds a hidden `-R` and reads `GITLAB_REPO` on
  every command, `api` included (`internal/commands/root.go` line 214,
  `repo_override.go` lines 36-60); the repository it names becomes glab api's base
  repository, whose host is then the request's (`api.go` lines 345-355). Neither is ever in
  a templated list (`-R` is the command's own target flag, never passed on as a flag) or in
  the backend's environment, which holds only what the pack names. Since D138
  the glab pack's `environment.never` lists `GITLAB_REPO` and the other variables that
  would move glab to another repository or host, sign it in another way or make it print
  what it sends (`GITLAB_URL`, `GLAB_DEBUG_HTTP`, `GLAB_DEBUG`, `GLAB_ENABLE_CI_AUTOLOGIN`,
  `CI_JOB_TOKEN`, `CI_SERVER_FQDN`, `GITLAB_CI`, `REMOTE_ALIAS`, `GIT_REMOTE_URL_VAR`,
  `GLAB_IS_OAUTH2`), so a pack edit can never set or pass one (`TestGlabNeverVariables`).

## 15. The consul pack (decisions D125, D126, D131 and D133)

`packs/consul/` reads a Consul through HashiCorp's `consul` CLI (grammar `2.x.yaml`,
`>=2.0.0 <3.0.0`, written from consul 2.1.1's help in `listing/` and its source). It is the
first shipped pack with a single-dash grammar (D125) and an optional credential variable
(D126, `CONSUL_HTTP_TOKEN`), and the fourth with a host-routed connection (D133).

```yaml
# pack.yaml (excerpt)
targets:
  - {kind: server, has_environments: true}
  - {kind: datacenter, parent: server}
connection:
  host:
    target: server          # no env: the address is the command's -http-addr
  credential:
    optional_variables: [CONSUL_HTTP_TOKEN]
# grammar (excerpt)
flag_style: single_dash
at_files: true
shared_flags:
  server: {long: -http-addr, type: string, format: hostname, target: server}
  datacenter: {long: -datacenter, type: string, format: consul-datacenter, target: datacenter}
```

- **Commands:** `catalog datacenters`, `catalog nodes`, `catalog services`, `members`, all
  reads of risk low. The server (`-http-addr`) is required on every one. The datacenter is a
  secondary target: required on `catalog nodes` and `catalog services`, and `from: []` on
  `catalog datacenters` and `members`. consul's `-datacenter` on `catalog datacenters` is
  left out of the grammar: it only adds `?dc=` to `/v1/catalog/datacenters`, which lists
  every datacenter, so naming one would pass an exact datacenter entry while reading all of
  them.
- **How the address reaches consul.** `connection.host` has `target: server` and no `env`:
  the target flag is rebuilt like any flag, so consul gets `-http-addr <host>`, the host the
  parser checked, the whitelist allowed and routing matched to the connection; setting
  `CONSUL_HTTP_ADDR` as well would give consul the address twice. Read from consul v2.1.1:
  `-http-addr` is merged over `CONSUL_HTTP_ADDR` and the default `localhost:8500`
  (`command/flags/http.go` 37 and 170; `api/api.go` 475-483); with no `://` the address is
  used as it is, with the scheme `http` (`api/api.go` 477 and 738-771, where only `http://`,
  `https://` and `unix://` prefixes are read), and the request URL is
  `http://<host>/v1/...` (`api/api.go` 1064-1068), so port 80. Only `CONSUL_HTTP_SSL` could
  change the scheme (509-522); it is under `environment.never`, with the other `CONSUL_`
  variables the CLI reads for a connection, login, TLS, gRPC or tenancy (from `api/api.go`
  and consul 2.1.1's binary), every one but the token. Because the target must be a plain host name, a connection's host
  must be one too: a connection on `host:port` is never matched by a command.
- **Values that are files or other endpoints.** consul reads `@file` and `-` (standard input)
  for `-filter` (`command/helpers/helpers.go`, `LoadDataSource`): `at_files: true` and
  `refused_start: {prefixes: ["-"]}` on `-filter`. `-node` and `-service` go into the URL
  path, so they take `consul-name` (section 4.1). The login, TLS, `-wan` and Enterprise
  tenancy flags are `forbidden`.
- **A flag that does nothing.** consul 2.1.1 accepts `-stale` on the catalog commands, but
  none of the four passes it to the API; it is allowed as consul documents it.
- **Local mode only, for now.** `docker/tools.lock.yaml` has no consul entry and the image
  does not carry it, so a core in a container has no consul and refuses its commands. The
  onboarding block's `docker` help says so; it is kept for when a linux-amd64 entry is added.
- **Onboarding:** `host_example: consul.example.test`, the token offered as optional with
  help that says not to give one (every Consul tg reaches is reached over http), `verify:
  catalog datacenters` (no datacenter, on the connection's host), the four reads as
  `default_reads`, and no `targets_from` (datacenters are typed).
- **Test support:** the fake backend echoes `catalog` and `members`, so core tests see the
  rebuilt `-http-addr` (`internal/core/consulpack_test.go`).

## 16. Write commands (decisions D146 to D149)

**Status.** Built: the write contract, the `content` mark, `added_flags[].from` and the
three formats below in the loader and the parser (`internal/pack`,
`internal/grammar`), and the `result` block, the logging of content values as a placeholder
and a digest and the core's write class (`internal/core/writes.go`). The `wr` test
pack in `internal/packfixture` shows them all, and the core's tests run it on the fake
backend. A write runs only when the core's write class lets it through (architecture.md
sections 9 and 10.1, "Writes"). The first shipped write is `glab mr create` (`packs/glab/grammar/1.x.yaml`, written from glab v1.115.0's source), with its cases in
`packs/glab/tests/commands.yaml`; `TestGlabMrCreate` (`internal/core`) runs it from the real
pack on the fake backend.

**The write contract.** A command with `operation: write` loads only if it has:

- `target.required: true`, the target a `target:`-kind value the grammar checks (never from a
  hint: no `hint:` source in `target.from`), so a write always names where it acts and the
  write whitelist can check it;
- no `default_from` on any of its flags or arguments: every value of a write is typed by the
  caller, never filled from a client hint;
- `cache_seconds: 0` (a write is never reused or shared; the loader refuses any other value,
  as for MCP results);
- `risk: high` or `critical`.

**One operation per path.** A command path has the same `operation` in every grammar of a
pack, or the pack does not load (the error names the path, both grammar files and both
operations): the catalog keeps one row per path, taken from the first grammar that has it,
and review, the write's reason and the rule that a bundle, onboarding or a policy file never
enables a write all read that row. A path whose operation changes between backend versions
needs a new path.

The contract is checked once the pack's grammars are loaded, beside the onboarding block, so
a write that breaks it is reported together with anything else that names it (onboarding's
"is a write command"). `execute` and `deploy` are not checked by the loader: the core refuses
them, whatever their grammar says. Whether a write may run is not the pack's decision: the
core's `writes.enabled` switch, the rules, the whitelist and the tenant's enable decide
(architecture.md sections 9 and 10.1, "Writes"). `tg packs generate` drafts writes that keep
the contract (section 9).

**The `content` mark.** A string flag marked `content: {max_bytes: N, refused_line_start:
[...], refused_values: [...]}` carries text with line breaks. It replaces the rule that
refuses every control character, for that flag only:

- a line feed and a tab are accepted; every carriage return followed by a line feed is turned
  into a line feed, and the value passed on and checked is the result; a lone carriage
  return, NUL, escape and every other control character is refused (`bad_format`), and so is
  every invisible format character (Unicode category Cf: the bidirectional controls of D95,
  and from D151 zero-width spaces and joiners, the word joiner, a byte order mark, a soft
  hyphen and the tag characters), the message naming the code point;
- `max_bytes` is **required**, 1 to 8,192: the value's cap in bytes of UTF-8, counted after
  CRLF becomes LF (`out_of_range`). It replaces the 4,096-byte cap of every other value; 8,192
  is a hard limit in the code (`pack.MaxContentBytes`), so a content value is the one place a
  value may be longer, and never longer than that. `max_length` (characters) may be given too;
- `refused_line_start`: a line that starts with one of these strings is refused
  (`bad_format`; `["/"]`: GitLab quick actions such as `/merge`, D147). Every line is
  compared, the first included, after its leading white space (spaces, tabs and every other
  Unicode space, such as a no-break or an ideographic space), without regard to case. (The
  comparison also skips invisible format characters, but since D151 a value never holds one:
  it is refused for itself first.) An entry is plain text of 1 to 100 characters, with no
  control or invisible format character, not starting with white space, listed once;
- `refused_values`: values refused whole, compared without regard to case (`["-"]`: glab
  opens an editor for `-`); a value such as `- an item` or ` -` is not refused. An entry is
  plain text of 1 to 100 characters, with no control or invisible format character, listed
  once;
- **content only on writes:** the loader refuses a content flag on any command whose
  `operation` is not `write`, a shared flag used by such a command included. Only the write
  path logs a content value as a placeholder and a digest; a read would log the text in
  clear;
- a refusal never quotes the value: it names the rule, the line number or the entry;
- the flag is a string given once by the caller: never a positional argument, a target, a
  `format`, a `default_from`, `free_form` or `refused_start`, and never repeatable,
  `forbidden` or `gateway_only`. It cannot fill a backend template's placeholder (section 14);
- the parsed request names its content flags, and the grammar package gives their positions
  in the rebuilt list (`ContentPositions`). Those positions are **free-form positions for the
  export** (D106), so the export never ships the text; the command's own `free_form` mark and
  the catalog are unchanged. The core logs the value as a placeholder and a digest
  (`[content: N bytes]` in the arguments, or `--flag=[content: N bytes]` for a value joined
  to its flag; the execution row's `content` holds the flag, the byte count and a SHA-256
  digest; threat model C5 and C25); `request_hash` still covers the text;
- a change to a flag's content rules sends the command back to review (they are in its
  `schema_hash`), and the stored schema shows them on the flag (`FlagSpec.content`).

`runner.CommandLineLength` stays the backstop for the whole command line. That an argument
holding a line feed and a tab reaches a backend written in Go intact is shown on Windows by
`TestWriteClassRuns` and, from the real glab pack, `TestGlabMrCreate` (the fake backend
records the value it received); a Linux run and glab itself (a run against a real instance) are
still to show it.

**`added_flags[].from`.** An added flag (section 3) may take `from: <name>` instead of a
`value` or a `setting` (exactly one of the three): `<name>` is the reference name of one of
the command's own flags (the `shared_flags` key, or the long name without its dashes, as
`target.from` names flags) or the name of one of its arguments. The flag is added right after
the command words with a copy of the value that flag or argument was checked as (`--head`
takes the `--repo` value), as `--long value`, or `--long=value` when the value starts with a
dash. The source must hold one value of a shape the grammar checks: not bool or json, not
repeatable, `forbidden`, `gateway_only`, `free_form` or content, and a string only with a
`format`. A request in which the source has no value is refused (`missing_argument`), so the
added flag is never left out. The caller can never give the added flag, in any form (long,
short, `=`): `forbidden_flag`, as for every added flag. So the backend sees only what the
gateway checked and the caller cannot name a second project. `from` is in the command's
`schema_hash`.

**`result`.** A write command's block for what the core reads from its output, CLI packs only
(the loader refuses it on any other command or in an MCP pack):

```yaml
result: {stdout_url: "/{repo}/-/merge_requests/{id}", ref: "{repo}!{id}", check_with: mr list}
```

- `stdout_url` (required): the path of the one URL the command prints on success, as a
  template. It starts with one `/` and holds no `//`; its fixed text is letters, digits and
  `/ _ . ~ -` (no space, `%`, `?`, `#` or `\`); `{id}`, the new object's number, stands
  exactly once; every other placeholder `{name}` is the reference name of one of the
  command's own flags (the `shared_flags` key, or the long name without its dashes) or
  arguments, on `added_flags[].from`'s terms (one checked value: not bool or json, not
  repeatable, `forbidden`, `gateway_only`, `free_form` or content, and a string only with a
  `format`); two placeholders never stand side by side.
- `ref` (required): the template of the execution's `result_ref`, with `{id}` exactly once
  and no placeholder that `stdout_url` does not have, so the reference carries only values
  the URL also showed; fixed text as above plus `! # @ :`.
- `check_with` (optional): the path of a read command of the same grammar, which the
  gateway names when a run of the write is stopped before it finished.

The core accepts the output only for exit 0 with standard output exactly one line (one line
feed or CRLF at its end, or none) of printable ASCII with no space, `%`, `?`, `#` or `\`:
scheme `https`, no user name, query or fragment, a host equal to the connection's (case
aside; the connection's upstream host, with its port if it has one), and a path equal to the
template with `{id}` a number of 1 to 10 digits and every other placeholder the command's
own checked value, exactly (case included: a project GitLab shows in other capitals gives no
reference). It then sets the execution's `result_ref` (`group/project!42`) and `result_url`;
otherwise both stay empty and the output is returned as it is. A write that times out,
reaches the output limit or is cancelled answers with the gateway's message that what it
was making may exist: "check with tg <pack> <check_with> on <kind> <target> before running it
again", or with no `check_with` "check before running it again" (architecture.md section
10.1, "Writes"). The block is not part of `schema_hash`: it changes how the output is read,
not what runs.

**New formats for writes** (section 4.1 lists the rest):

- `project-path-write`: `project-path` with no `.` in the first segment, so a path cannot
  name another host (glab reads three segments with a host first as that host). It is the
  target format of a write on a repository, and the write whitelist's entries match it. A
  GitLab group whose name holds a dot cannot be written to.
- `gitlab-label`: a label, 1 to 255 characters, no `,` or `"` (pflag reads a slice flag's
  value as comma-separated values with quoting), no control or bidirectional character
  (refused before any format); spaces and other scripts are accepted.
- `gitlab-username`: a GitLab username for `--assignee` and `--reviewer` (D149): letters,
  digits, `_`, `.` and `-`, the first not `-` or `.` (so never `@` or a flag); at most 255
  characters; not ending in `.`, `.git` or `.atom` (case aside); so no `,` (pflag splits
  slices as CSV). Taken from GitLab's namespace path rule (`lib/gitlab/path_regex.rb`) as
  remembered, **not confirmed against GitLab's source** (D149: accepted as built).
  Where GitLab's own rule is stricter, GitLab refuses the name; tg never passes one that
  breaks the rule above.
- `git-ref` (existing) is the branch format.

**Worked example:** `glab mr create`, as shipped in `packs/glab/grammar/1.x.yaml` (written
from glab v1.115.0's `internal/commands/mr/create/mr_create.go` and
`docs/source/mr/create.md`; the grammar's comments, left out here, give the reason for each
flag):

```yaml
  - path: mr create
    summary: Open a merge request in a whitelisted project from a branch already pushed to it (a write).
    operation: write
    risk: high
    cache_seconds: 0
    target:
      required: true
      from: [flag:repo]
    result:
      stdout_url: "/{repo}/-/merge_requests/{id}"
      ref: "{repo}!{id}"
      check_with: mr list
    added_flags:
      - { long: --head, short: -H, from: repo }
      - { long: --yes, short: -y }
    flags:
      - { long: --repo, short: -R, type: string, format: project-path-write, target: repository }
      - { long: --title, short: -t, type: string, required: true, max_length: 255 }
      - long: --description
        short: -d
        type: string
        content: { max_bytes: 8192, refused_line_start: ["/"], refused_values: ["-"] }
      - { long: --source-branch, short: -s, type: string, required: true, format: git-ref }
      - { long: --target-branch, short: -b, type: string, format: git-ref }
      - { long: --label, short: -l, type: string, repeatable: true, max_count: 20, format: gitlab-label }
      - { long: --milestone, short: -m, type: string, max_length: 255 }
      - { long: --assignee, short: -a, type: string, repeatable: true, max_count: 5, format: gitlab-username }
      - { long: --reviewer, type: string, repeatable: true, max_count: 5, format: gitlab-username }
      - { long: --draft, type: bool }
```

**`max_count`** (decision D152). A repeatable flag may carry `max_count: N`, the
most times the caller may give it, 2 to 100 (`pack.MaxFlagCount`); the loader refuses it on
a flag that is not repeatable, or is `forbidden` or `gateway_only`. The parser counts every
form together (`--assignee u`, `-a u`, `--assignee=u`) and refuses the one over the cap
before anything runs: `repeated_flag`, "--assignee may be given at most 5 times" (the
message names the flag and the cap, never a value). It is in the command's `schema_hash`,
so a change sends the command back to review, and in the stored schema
(`FlagSpec.max_count`). `glab mr create` caps `--assignee` and `--reviewer` at 5 and
`--label` at 20, since each assignee and reviewer is a person GitLab notifies. Any flag may
carry one, not only a write's.

**For the twg writes (decision D153): being built. Built so far: the secondary write
entries, kind `page` and format `jira-issue-key`, `side_effect_free` (approvals) and the `file` flag type (marked below); the `result` forms
are not in the loader yet, and no shipped pack has a file flag until the twg write grammar.**
Design: architecture.md section 10.1, "Twg writes"; threat model A25, A26, B11.

- **`file` flag type (built).** A flag of `type: file` with a block
  `file: {direction: in|out, kinds: [...], max_bytes: N}` carries a file instead of a value:

  ```yaml
  - {long: --body-file, type: file, file: {direction: in, kinds: [text], max_bytes: 2097152}}
  - {long: --output-file, short: -O, type: file, file: {direction: out, kinds: [json, html], max_bytes: 2097152}}
  ```

  `direction` `in` sends a file the caller names to the
  backend (twg's `--body-file`, `--edits-file`); `out` brings a file back (`--output-file`).
  `kinds` is a subset of `text` and `json` for `in` (and of `text`, `json` and `html` for
  `out`), each once; `max_bytes` 1 to 2 MiB (2097152). A file going in may be text
  (`.html .htm .md .txt`) or json (`.json`); one coming out json (`.json`), html (`.html`) or
  text (`.md .txt`). The flag is given once by the caller: never positional, a target, a
  `format`, a `default_from`, `free_form`, `refused_start`, content, repeatable or
  `gateway_only`; only on a CLI pack; a file going in only on a write (what it sends is
  logged as a size and a digest and bound by the write's approval; a read is never
  approved), a file coming out on a read or a write, never on an execute or a deploy (as
  `side_effect_free`; an execute's file is a separate design). An added
  flag's `from`, a `result` placeholder and a backend template never take a file flag, and a
  rule's argument constraint can only forbid one. Pack data only declares the flag:
  which flags the client may read or write is the client's own compiled table, never the
  pack's (threat model C14). The parser takes only the client's placeholder of the flag's
  direction (`tg-file:<n>` in, `tg-out:<n>` out, `n` 0 to 7 with no leading zero) and refuses
  a path or the other direction (`bad_format`), and refuses a placeholder in every other
  value, a hint included; the core substitutes a path in a fresh run folder only when it
  runs. The `file` block is in `schema_hash` and the stored schema (`FlagSpec.file`). D51's
  refusal of path flags stays for every flag not of this type (`TestFileFlags`,
  `TestFilePlaceholders`; the wr fixture's `confluence page put` and `confluence page get`
  hold the cases a YAML file can).
- **`side_effect_free: true`** on a flag (for example `--dry-run`; built):
  a command run with it set true creates nothing, so it is exempt from an approval rule (it
  still needs the write class, the enable, an exact rule and the whitelist). The loader
  accepts it only on a bool flag of a CLI pack's write command that is not repeatable,
  forbidden, `gateway_only` or required (a shared flag a read uses is refused there too; an
  execute's flag never takes it, D159); it is in `schema_hash` and the stored schema
  (`FlagSpec.side_effect_free`). A pack sets it only after a person has confirmed against a
  sandbox that the run creates nothing; no shipped pack does yet. The execution row says
  `dry_run` whenever a write gives such a flag set true (`--dry-run=false` is no dry run).
- **`result` forms.** Besides `stdout_url`, a `result` block may be `json_ref: "data.key"`,
  `json_url: "..."` and `check_with`: standard output is JSON (depth and size bounded), the
  value at the `json_ref` path is the reference, and it is accepted only when it matches the
  command's own format (a Jira issue key in the whitelisted project; a page id with its version
  number). A command has one form or the other. Not part of `schema_hash`.
- **Secondary write entries and kind `page` (built).** `pack.yaml`
  declares, for twg, secondary kind `page` (format `confluence-id`) and `project` (no
  format), parent kind `site` (`flag:site`). Secondary write entries are accepted for any
  secondary kind and take effect only when a write names that kind; their patterns are exact
  keys or page ids (the platform may use `*` for tenants). A write that acts in a secondary
  kind must name it, refused at parse time with `missing_secondary`; only the project of an
  issue key counts.
- **Format `jira-issue-key` (built):** `PROJ-123` only: the project key as `jira-project`, a
  dash, 1-10 ASCII digits, no leading zero; names the project; never a primary target. An
  issue number alone, or an ARI, is refused, and a write that names no project or page is
  `missing_secondary` (`TestJiraIssueKeyFormat`, `TestWriteMissingSecondary`).

`tg glab mr create -R group/project -t T -s feature/x -d "<two lines>"` is rebuilt as
`mr create --head group/project --yes --repo group/project --title T --description <two
lines> --source-branch feature/x`: the added flags come first, `--head` a copy of the
checked `--repo`, so glab never takes the head project from the core's working folder.
Every other flag of glab mr create is left out of the grammar, so each is `unknown_flag`:
`--push`, `--fill`, `--fill-commit-body`, `--web`, `--recover`, `--description-file`,
`--template`, `--auto-merge`, `--related-issue`, `--copy-issue-labels`,
`--create-source-branch`, `--remove-source-branch`, `--squash-before-merge`,
`--allow-collaboration`, `--no-editor`, `--signoff`, `--wip` and the hidden
`--target-project`; `--head`, `-H`, `--yes` and `-y` from the caller are `forbidden_flag`;
glab's alias `mr new` is `unknown_command`. `--assignee` and `--reviewer` are accepted
(D149), `--draft` is optional and the gateway does not add it (glab puts `Draft: ` before
the title). `GITLAB_HEAD_REPO` is in the pack's `never` list. The pack's test file holds
every flag accepted and refused in its long, short and `=` forms and the hostile values
(quick-action lines after spaces, a tab, CRLF or a Unicode space; a lone `-`; a lone
carriage return, NUL, escape; invisible format characters; 8,193 bytes; a host in the
project path; comma-joined labels and usernames; `@user`). The pflag differential check
(D57, `internal/grammar/pflag_diff_test.go`) parses every accepted list with the added
flags declared as glab declares them and `--label`, `--assignee` and `--reviewer` as string
slices, which pflag splits at commas.
