# tg admin UI

React, TypeScript and Vite. The core embeds `dist/` and serves it on its own address;
routing uses the URL hash.

```powershell
pnpm install --frozen-lockfile
pnpm dev          # mock data (VITE_API_MODE unset)
pnpm test         # gen:api --check, check-generic, then vitest; a cold run is `pnpm exec vitest --clearCache` first
pnpm gen:api      # regenerate src/api/schema.gen.ts after a contract change
pnpm typecheck
pnpm build        # VITE_API_MODE=http for the real client
```

## Two clients, one interface

`src/api/client.ts` is the typed client every screen uses. Each method is one operation
of `api/openapi.yaml`; methods that take a `PolicyOwner` map to the platform's or the
tenant's operation of the same name.

- `VITE_API_MODE=http`: `HttpApiClient` against `./api/v1`, with sign-in.
- unset: `MockApiClient` (`src/api/mock`), fixtures in memory. It checks each operation's
  `x-tg-rule`, reasons, enable rules and policy versions as the core does and answers with
  the contract's error codes, so screens show the same words against both. Its decision
  function (`mock/engine.ts`) follows `docs/architecture.md` section 9 and also produces
  the fabricated execution history, so history, simulator and policy agree.

Screens show stable error codes in plain words (`src/api/errors.ts`), never the raw code.

## Sign-in (local mode)

`tg ui` opens `http://127.0.0.1:<port>/#/sign-in?code=<code>`. At start, before the router
reads the address, `takeSignInCode` removes the code with `history.replaceState`; the code
is then posted to `POST /api/v1/auth/exchange` (`exchangeSignInCode`) without an
`Authorization` header. `401 invalid_code`, `429 too_many_attempts` and
`400 token_not_accepted` each have their own signed-out screen.

- The token is kept in `sessionStorage` only (`tg.session.token`, with `tg.session.expires_at`):
  never `localStorage`, never a cookie. It goes out only as `Authorization: Bearer`.
- Requests are same-origin, `credentials: 'omit'`, `cache: 'no-store'`, and say
  `referrerPolicy: 'same-origin'` explicitly, GETs included. Never `no-referrer`: under the
  Fetch standard a same-origin POST, PUT or PATCH with that policy carries `Origin: null`,
  which the core refuses (it accepts only its own exact origin). The core's
  `Referrer-Policy: no-referrer` response header still keeps the address from other sites.
  `src/api/contract.test.ts` checks every request the client and the exchange send.
- Any 401 clears the token, drops the query cache and shows the signed-out screen, which
  says to run `tg ui`. An expired `expires_at` counts as signed out.
- Errors carry only what the server said. Nothing logs the token.
- The exchange's types come from the contract (`SignInExchange`, `SignInSession`).

## Types from the contract

`pnpm gen:api` (`scripts/gen-api.mjs`) generates `src/api/schema.gen.ts` from
`../api/openapi.yaml` with openapi-typescript (`defaultNonNullable: false`, so a property
with a default stays optional in request bodies). The output is checked in.
`src/api/types.ts` takes every API type name from it, query parameters included, so a
contract change the UI does not follow fails `pnpm typecheck`.

- `pnpm gen:api --check` exits 1 when the checked-in file differs from what the contract
  gives. `pnpm test` runs it before vitest, so a stale file fails the test run. (It is not
  a vitest test: generating takes seconds and would race vitest's per-test time limit.)
- `src/api/contract.test.ts` fails when the HTTP client sends a request that is not an
  operation of the contract, or a query parameter the operation does not list.

**TypeScript 5 for the generator only**. openapi-typescript
7.13.0 declares `typescript ^5.x` as a peer dependency and calls TypeScript 5's compiler API
(`ts.factory`). The UI uses TypeScript 7.0.2, whose package exports no compiler API. pnpm
resolves a peer from the project, so `pnpm.overrides` (`openapi-typescript>typescript`)
and `pnpm.packageExtensions` both left it on 7 (tried with pnpm 10.12). `ui/.pnpmfile.cjs`
therefore turns that peer into openapi-typescript's own dependency, `typescript ^5.9.3`:
`pnpm why typescript` shows 5.9.3 under openapi-typescript and 7.0.2 for the UI.
`pnpm typecheck` and `pnpm build` use 7. TypeScript 5 is a build-time tool only and never
reaches `dist/`. pnpm records the hook's checksum in the lockfile (`pnpmfileChecksum`).

## Brands

The UI is generic (decision D48). Its look comes at run time from a **brand folder**
served at `./brand/` next to the page; nothing is rebuilt to change it, and neither the code
nor the bundle holds any company's name, logo or colours (`scripts/check-generic.mjs`
fails if one appears under `src/`, `public/` or in `index.html`, or if the built-in default
logo differs from `public/brand/logo.svg`). `pnpm test` runs it before vitest, next to
`gen:api --check`. It was the vitest file `src/brand/generic.test.ts` (2 tests, so vitest
counts 2 fewer since the move): its 114 synchronous file reads took 0.1 s alone but up to
4.9 s while the other test workers started, close to vitest's per-test limit.

- The core serves `/brand/` from a configured folder, and falls back to the default brand
  built into the UI: `public/brand/`, copied to `dist/brand/`.
- `index.html` links `./brand/brand.css` in the head, so the colours apply before first
  paint. `src/main.tsx` reads `./brand/brand.json` before the first render
  (`src/brand/brand.ts`); if it cannot be read, the default brand applies and nothing is
  logged. The title and favicon are set from it.

**A brand folder** holds:

| File | What it is |
|------|------------|
| `brand.css` | The colours. `--brand` is required; the rest are optional, each derived from `--brand` when left out. The list, with each default and what it is for, is `src/styles/brand-contract.css`: `--brand`, `--brand-strong`, `--brand-text`, `--brand-ink`, `--on-brand`, `--accent`, `--accent-soft`, `--grad-brand`, `--grad-brand-strong`, `--grad-brand-soft`, `--grad-page`, `--glow-brand`, `--glow-focus`, `--font-ui`. Values set in `:root` apply in both themes unless also set for dark (copy the two dark blocks of `public/brand/brand.css`). Check contrast: white on `--brand-strong` and `--brand-text` on the surfaces at 4.5:1 or more. A brand font is loaded with `@font-face` in this file. |
| `brand.json` | `product_name` (beside the logo, and the page title), `short_name` (the mobile navigation heading; defaults to the product name), `logo` `{ "file", "alt" }` and optionally `favicon` (defaults to the logo). File names are plain names in the folder (`logo.svg`), never paths or URLs; anything else falls back to the default. |
| the logo | SVG, PNG, WebP, JPEG or ICO, shown 34 px high (28 px on phones). |

The brand's colours sit in a cascade layer in the app (`@layer brand-defaults`), so the
brand's own values always win, whatever order the sheets load in.

**Preview a brand in dev** without the core: point the dev (or preview) server at the
folder. It then serves `/brand/` from there instead of `public/brand/` (only files directly
in the folder; `scripts/brand-dev.mjs`). Reload the page after editing a brand file.

```powershell
$env:VITE_BRAND_DIR = 'C:\path\to\brand-folder'; pnpm dev
Remove-Item Env:VITE_BRAND_DIR
```

## Rules decided while building

- **Free-form commands (D49).** A command with `free_form` (a SOQL, JQL or CQL query the gateway
  passes on unread) is marked in the catalog tree and its detail, with its free-form flag or
  argument; the enable dialog says that the gateway never reads the query, so the command is
  limited by its target only (for twg, its site), and, for a command with a secondary target,
  that under a project or space whitelist it runs only where that whitelist holds `*` for the
  site. Never "a whitelisted project": that was never true. The reason stays optional (D54).
- **Secondary targets (D56, targets).** A twg request carries a site and a Jira project or
  Confluence space inside it. The UI arranges and describes what the core sends and decides
  nothing (`src/lib/targets.ts`):
  - Which kinds are secondary, and their parent kind, comes from the catalog
    (`Command.target_args.kind` and `.secondary.kind`): the contract's `Pack` has no such list.
  - Whitelists (tenant, profile, platform) and scope details hang project and space entries
    under their site's entry, per kind, with the rule they bring in the contract's words: with
    any entries of a kind for a site, a command must name a listed one, and one that names
    none passes only `*`. Entries of a pack with secondary kinds show their level.
  - The entry and scope forms ask a secondary kind for its parent site (or an m365 channel for its team) and send `parent_target`; they check only
    that both are filled. The core judges the key and the
    site, and its `invalid_pattern` and `invalid_parent_target` reasons are shown after the
    plain words (`src/api/errors.ts`, `WITH_DETAIL`).
  - The simulator and execution history show the second target ("names no project" when the
    command names none) and its whitelist entry only for a command that has a secondary kind,
    so glab and sf show one target as before. The history's target filter matches either
    target.
  - The catalog says where a command's secondary target comes from ("space: from --space
    (required)", "names no space: refused under a space whitelist without *").
  - The mock's twg commands follow `packs/twg/grammar/1.x.yaml` (fewer flags), and its
    decision function and scope checks follow the core's for secondary targets, with the
    core's reason texts.
- **Credential-exposing commands** can never be enabled (the core answers 409
  `operation_not_available`): the switch is locked and says why.
- **Credential references (D52, D60)** have their own screen, `/credentials`, beside
  Integrations and connections: the tenant's references with provider, where the secrets are
  (`tg/<id>/<variable>` entries, or the env file's path), variable names, the connections
  that use each (joined from `listConnections`; the contract's `CredentialRef` does not say)
  and removed ones; creating `os_store` and `env_file` references; setting an `os_store`
  reference's secrets one variable at a time; removing, with a dialog that names the
  reference, its variables and the store entries that go (an env file is not touched). Host
  references hold nothing and are listed only on request. The env file form says the file
  must be inside a folder `credentials.env_file_dirs` lists and that network paths are
  refused; the browser checks only that the path is filled, and the core's `invalid_file`
  reason is shown after the plain words. Which variables of a reference are set is not in
  the contract, only `rotated_at`, so the screen says when a secret was last set.
- **A secret is typed once.** Only into `SetSecretDialog`'s password field (autocomplete
  off), which is uncontrolled, so the value never enters React state. It is read when the
  form is sent, the field is emptied at once and again when the request settles, success or
  failure, and it goes in the body of one `PUT .../secrets/{variable}`.
  `setCredentialSecret` is called directly, not through React Query, whose mutation cache
  would keep it. It is never in a URL, storage, a cookie, a log, a toast or the mock's data,
  and if a server message ever quoted it the dialog would hide it. The API never returns a
  secret, so nothing can show one (`src/pages/credentials.test.tsx` checks the DOM, storage,
  caches, the console and the mock).
- **Connections and references.** An MCP connection's create and change forms take a
  reference (`credential_ref_id`): removed ones are not offered, and ones another connection
  uses are listed apart, marked, and refused by the server (`credential_shared`, shown in
  plain words with the server's reason). A CLI connection takes none (host), except gcx and
  rd (below). The connections table shows each connection's
  reference and variables, linked to the credentials screen.
- **MCP commands in the catalog.** A command with `schema.tool` is marked MCP in the
  tree and its detail names the tool; a flag's `property` is shown as the tool property; a
  `gateway_only` flag with `gateway_value` says what the gateway sets it to and that a caller
  may not give it; a `json` value is free-form (as the pack format makes it) with the
  top-level type its `json_schema` allows. Targets show as for CLI packs.
- **Notes the contract has no field for** are kept in `src/pages/catalog/CommandDetail.tsx`
  (`COMMAND_CAVEATS`), keyed by pack and command; the demo data has none.
- **The mock follows.** Its two MCP packs and their commands are demo data; CLI connections have host references (gcx's,
  an `os_store` one), MCP connections `os_store` or `env_file`
  ones; it applies the core's credential checks with
  its codes and messages (`invalid_file` for a path outside `MOCK_ENV_FILE_DIRS`,
  `credential_shared`, `credential_required`, `credential_not_applicable`,
  `credential_in_use`), and `simulateCredentialStore('refuse' | 'unavailable')` gives the
  store's 502 `store_failed` and 503 `store_unavailable`. It never keeps a secret's value.
  Its env file check follows the core's: forward slashes are the same path as backslashes
  (stored with backslashes), and `\\host\share` and `//host/share` are refused.
- **Target sources name a flag by its key.** A `flag:<name>` entry in `target_args.from` or
  `.secondary.from` names the flag whose `FlagSpec.name` is `<name>`: a `shared_flags` key,
  or the long name without its dashes. Library's `flag:project` is `--shelf-id`. The
  catalog shows the real long name (`sourceFlag` in `src/lib/targets.ts`), and a key that
  matches no flag is shown as the raw source, never as a name made up from the key. The rule
  form, the constraint check and the mock's decision function resolve sources the same way;
  the mock's flags carry their `name` as the core sets it.
- **Patterns** follow `internal/policy/pattern.go` exactly (`src/lib/policy.ts`): target
  segments of `[A-Za-z0-9_.@+-]`, never `.` or `..`, never starting with `-`, exact or
  `prefix/*`; command words start with a letter or digit. A secondary key
  is `*` or one key of `[A-Za-z0-9_.@+:-]`, so a Teams channel id (`19:…@thread.tacv2`) can
  be an entry; primary targets still take no `:` (`validateSecondaryPattern`,
  `secondaryPatternMatches`).

- **The (D53): gcx, rd and m365.**
  - The catalog marks a `required` flag "Required: enforced by the gateway", with what that
    means (a call without it is refused; a required bool must also be true), for example
    m365's `teams team list --joined` and `teams message list --since`. Flag names are shown
    exactly as the contract gives them: m365's camel case (`--teamId`) is never folded.
  - The whitelist and scope forms take a secondary key with `:`; as before they check only
    that the key and its parent are filled, and the server judges the key (its format, here
    `teams-channel-id`) and the parent (a team's lower-case GUID). Its `invalid_pattern` and
    `invalid_parent_target` reasons follow the plain words, which now say "the parent target"
    rather than "the site". The forms' examples come from the formats the catalog gives each
    kind (`kindFormats`, `formatExample` in `src/lib/targets.ts`).
  - gcx and rd connections take a credential reference, as MCP connections do: their CLIs
    have no personal sign-in (gcx needs `GRAFANA_USER` and `GRAFANA_PASSWORD`, rd
    `RD_TOKEN`). The contract's `Pack` does not say which packs declare credential variables,
    so `CLI_PACKS_WITH_CREDENTIALS` in `src/lib/credentials.ts` lists them; every other CLI
    pack (glab, sf, twg, m365) keeps `host`. The server's `credential_required` and
    `credential_not_applicable` are shown in plain words with its reason.
  - The mock's gcx, rd and m365 packs and commands are copied whole from their grammars
    (`src/api/mock/commands.ts`); it applies the core's credential rule to CLI packs
    (`MOCK_PACK_CREDENTIALS` holds gcx's and rd's variables), refuses a missing required flag
    or a required bool set to false with the core's words, refuses a value starting with `@`
    for rd and m365 (their grammars' `at_files`, which the contract does not carry:
    `MOCK_AT_FILES_PACKS`), and matches secondary keys as `MatchSecondary` does.
  - The contract's `TargetKind` enum has no `team` or `channel` yet, though m365 declares
    both; the mock casts them (`TEAM`, `CHANNEL` in `src/api/mock/commands.ts`), and the
    screens show whatever kind the core sends.

- **The tool store** has its own screen, `/tools` ("Tool store", in the Platform section),
  for platform administrators only: the navigation and the command palette leave it out for
  anyone else (`platformAdmin` in `src/nav.ts`), and at its address they see a short notice and
  nothing is requested. On open it calls `POST /platform/tools/sync` with `dry_run: true` and
  lists every lock entry in the file's order: pack, version (with its `backend_version_id`),
  platform, state (`declared`, `installed`, `failed` with the reason, `other_platform`),
  source URL, unpack kind and executable, the archive's SHA-256 shortened (the whole value as
  the title and through a copy button) and the install path. The lock file's path, SHA-256 and
  this machine's platform are at the top; one line says versions come only from the reviewed
  lock file. Nothing on the screen edits the lock file or takes a URL (threat model A11).
  - **Sync** asks for a reason (8 characters or more) and calls the route without `dry_run`;
    the button is off while it runs. Its result lists every entry with what the sync did
    (installed, failed with the reason, no change, not for this machine) and the versions it
    retired; the listing, every tenant's integrations and the audit pages are then read again.
  - **Refusals.** `no_lock_file`, `sync_in_progress` and `lock_file_invalid` are about the lock
    file or the store, not the request, so a sync refused with one closes the dialog and shows
    it on the screen, in plain words; a dry run refused with one replaces the listing, with a
    "Check again" button. For `lock_file_invalid` the server's message, which names each
    mistake's line, follows in a monospace block. `reason_required` and the like stay in the
    dialog, as everywhere.
  - **Retired versions.** The route reports only the versions a call retires (in a dry run,
    those the next sync would retire); versions retired earlier, by a sync or when the core
    started, are not in its answer. The screen lists both: the dry run's as "Retired at the
    next sync", and store versions whose status is `retired` in the integrations
    (`GET .../integrations`, `BackendVersion.status`) as "Retired".
- **Versions by origin.** The same version text can be installed on the host and in the
  tool store, so a version is never shown or offered by its text alone: the integrations list,
  a connection's pin and the connection form name its origin (`src/lib/versions.ts`: "tool
  store", "host CLI", or "host install" for an MCP server installed by hand). The connection
  form sends the chosen version's id, never its text; left on the default it sends none, and
  the core takes the installed host version. A pin that is no longer installed is shown in the
  form, disabled. `ambiguous_backend_version` is shown in plain words with the server's message,
  which names both ids.
- **The mock's tool store** (`MOCK_LOCK_ENTRIES` in `src/api/mock/fixtures.ts`, invented
  `downloads.example.test` URLs) follows the core's sync: a dry run writes nothing; a sync
  installs each entry of its platform (`windows-amd64`) whose version is not installed, fails
  the one whose download does not match (dataview, with the core's checksum message), retires
  the store version the lock file no longer lists (glab 1.116.0), mirrors the rows and writes
  `tools.sync`. Two entries are for Linux; glab 1.118.2 is installed both on the host and in
  the store. It refuses a reason under 8 characters, a body field other than `reason` and
  `dry_run`, a second sync while one is answering (`sync_in_progress`), and, through
  `simulateLockFile('missing' | 'invalid')` and `simulateSyncRunning(true)`, the core's
  `no_lock_file`, `lock_file_invalid` (each problem with its line) and a sync from a terminal.
  Version text naming two installed rows gets `ambiguous_backend_version`. rd's version is a
  host one: rd starts through the Java launch form, which the lock parser refuses.
- **Environments.** Whether a pack takes an environment comes from `Pack.has_environments`,
  and which of its target kinds do from `Pack.environment_target_kinds`: the rule,
  whitelist, connection and scope forms and the simulator's `--env` use them, never a list
  in the UI.
- **No inline styles from motion.** The core's CSP refuses inline `<style>` elements, so
  the UI does not use `AnimatePresence`'s `popLayout` mode, which injects one.

- **Roles.** The UI hides or locks what the person's role cannot do (platform
  administrator, tenant administrator, member, from `GET /me`), with the reason shown; the
  server stays the authority and the mock refuses the same calls.
- **Tenant switcher.** Memberships from `GET /me`, plus every tenant for a platform
  administrator (`GET /tenants`, marked "not a member"). The choice sets the tenant in API
  paths and is remembered in `localStorage` (`tg.tenant`). The default tenant (`tg use`) is
  changed in Settings with `PUT /me/default-tenant`.
- **Whitelists** are part of each policy version, so they are edited on the policies
  screen (per tenant or profile and per environment); `/whitelists` opens it there.
- **Dashboard.** The endpoint is not built (`x-tg-implemented: false`). A 404, 405 or 501
  shows "not available yet", not an error.
- **Scopes and sessions** have their own screen, `/scopes`: the tenant's scopes as a
  tree (a member sees their own, an administrator every one), each with commands, targets,
  environment, expiry, budget used and left, parent, scopes below and revocation; create,
  revoke (the dialog names every scope below that goes with it) and revoking this browser's
  session (which revokes its scopes and, in http mode, signs the tab out). A scope is created
  only in its session's tenant (`scope_tenant`), so the button is off in another tenant.
- **A scope token is shown once.** The browser holds a session token, never a scope token.
  `createScope` is called directly, not through React Query, so its answer sits in no cache;
  the token lives only in the dialog's state, with a copy button and the `TG_SCOPE` line for
  bash and PowerShell, and is gone when the dialog closes. It is never stored, logged or
  shown again (`src/pages/scopes.test.tsx` checks storage, console, caches and the audit log).
- **Argument constraints and limits** can be set on allow rules in the rule form
  (values, a number range, a length, refused, set by the gateway; for values and ranges what
  happens when the flag is left out: refuse, or fill a value), checked as you type with the
  same rules the mock applies (`lib/policy.ts`: `normaliseConstraints`, `validateLimits`).
  The rules table, the simulator and execution details show them in words.
- **The mock follows**: sessions and scopes (narrow-only checks part by part,
  `wider_than_parent`, cascading revocation, budgets), argument constraints with `absent`,
  and `effective_limits`. `MockApiClient.createChildScope` stands in for a subagent's
  scope token, for tests.
- **Reasons.** A change form asks for a reason of at least 8 characters (`FormDialog`),
  except where the contract makes it optional: the defaults `tg use` sets, scopes and
  sessions, and (decision D54) enabling, disabling and marking a command reviewed.
  There it is a one-line note that may stay empty (left out of the request), at most 500
  characters with no control characters (`invalid_reason` otherwise), and Enter submits,
  so the catalog stays quick.
- **Tests and React Query.** React Query delivers answers to components in a later task.
  `src/test/render.tsx` counts those undelivered notices as busy, so `settle()` cannot stop
  between an answer and the requests it leads to (who you are, the tenant list, the page).
- **Tests and speed.** No test may come near vitest's 5-second limit, and none is given more
  time. Screen tests use `setupUser()` from `src/test/user.ts` (userEvent with no pause
  between events) and `fill()` to paste longer text into fields that react only to their
  value; keys the app listens for (Enter, arrows) are still sent as keys. A test that needs
  the app's requests done waits for them with `settle()` or `mark()`, never on userEvent's
  pauses. Event-loop turns come from `nextTurn()` (`src/test/turn.ts`), which keeps the loop
  from sleeping a Windows timer tick (about 15.6 ms) per turn. `src/test/setup.ts` turns off
  React's development owner stacks, which cost about a third of render time. Files that need
  no DOM say `// @vitest-environment node`, and a file that renders the app calls `warmUp()`
  at the top so one-off costs fall outside its first test.
- **Add connection.** `/connect`, for tenant administrators: choose, plan, secrets and
  apply, whitelist targets, verify, summary. `?mode=rotate&pack=&env=` replaces a connection's
  secrets. The URL holds only the pack and the environment. Secrets follow "A secret is typed
  once" (SecretFields: uncontrolled fields, read once, one PUT each). The mock's onboarding
  (`src/api/mock/onboarding.ts`) follows `internal/admin/onboarding.go`, with the packs'
  onboarding blocks copied from `packs/*/pack.yaml` and canned listing answers. The secret PUT
  records only `rotated_at` and the person-entered `expires_at`. `simulateCoreMode('docker')`
  gives a volume-store core that refuses m365, and `simulateOnboardingRun(pack, 'failing')`
  makes a verify or listing fail with exit 1.
