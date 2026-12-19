# tool-gateway: instructions for coding agents

`tg` is a gateway between AI agents and an organisation's engineering systems. An agent runs
a native-shaped command (`tg glab mr list --repo group/project`); the gateway parses it
against a grammar, checks policy, runs the real backend and logs the request. Go for the
client and core in one binary; React, TypeScript and Vite for the admin UI in `ui/`.

## Read before changing anything

- `docs/architecture.md`, with section 10.1 for rules decided while building.
- `docs/pack-format.md` and `packs/glab/` before touching packs, grammars or the parser.
- `docs/data-model.md` before touching storage; `docs/threat-model.md` before touching the
  parser, the runner, the core's HTTP guard or anything that handles credentials.
- `docs/decisions.md`: which decisions are accepted and which are working assumptions.

## Build and test

Go may not be on `PATH` in a fresh shell on Windows: use `C:\Program Files\Go\bin\go.exe`
or prepend that folder. There is no `make`.

```powershell
gofmt -l cmd internal                      # must print nothing
go vet ./cmd/... ./internal/...
go test -count=1 ./cmd/... ./internal/...
go run ./cmd/tg packs check                # every pack's own test cases
$env:GOOS = 'linux'; go vet ./cmd/... ./internal/...; go build -o NUL ./cmd/tg; Remove-Item Env:GOOS
# Linux test compile: build each test binary without running it (go test under GOOS=linux
# tries to run Linux binaries on Windows and fails with "not a valid Win32 application").
$env:GOOS = 'linux'; foreach ($p in (go list ./cmd/... ./internal/...)) { go test -c -o NUL $p }; Remove-Item Env:GOOS
```

- Always name `./cmd/... ./internal/...`. Never `./...`: it walks into `ui/node_modules`.
- Always build with `-o` (`-o NUL`, or a path in a temp folder). A bare `go build ./cmd/tg`
  leaves `tg.exe` in the repository root.
- `CGO_ENABLED=0`. The code must build for Windows and Linux.
- **The tests need the Go toolchain at run time.** The test packages that run the fake
  backend build `cmd/fakebk` in their `TestMain` with the Go toolchain running the tests
  (no network: the module and the standard library only), so it must be present (D84).
- **On Windows a freshly written executable can be slow on its first run** (a virus scanner
  may inspect it). Before choosing a mechanism that writes or copies binaries, measure a fresh
  copy's first run, not only warm starts. Tests build the fake once,
  run it once in `TestMain` and hard-link its copies (D87).
- UI, from `ui/`: `pnpm install --frozen-lockfile`, `pnpm test`, `pnpm build`, `pnpm dev`.
  A cold test run is `pnpm exec vitest --clearCache` first.
- **Go needs no Node.** Without the `tgui` build tag the binary embeds a placeholder page
  (`internal/webui/placeholder`); every command above builds and tests that way. A release
  build builds the UI into `internal/webui/dist` (untracked) with `VITE_API_MODE=http`, then
  `go build -tags tgui`; the steps are in `docs/guide.md`, "Building with the admin UI". Never
  commit `internal/webui/dist`.
- **A core to look at:** `scripts/demo-core.ps1` builds with the UI, runs on the fake backend
  in a throwaway `TG_HOME` (default `$env:TEMP\tg-demo`), seeds demo data and runs `tg ui`.
  It is for a person inspecting the app; tests never use it. Without `-Packs` it loads glab
  and every pack the fake can stand in for (all but `rd`, which starts through Java).
- **Screenshots of a demo core:** `node scripts/screenshot.mjs <url> <out.png>` drives
  headless Edge (no dependencies; `--replace <regex> <text>`, `--width`, `--height`, `--wait`,
  `--edge`) for pictures in the docs. A demo tenant is named after the OS user, so always
  `--replace` that name with an invented one. Never use it on a real core. It prints only the
  output path: the URL carries a sign-in code.

## Rules

- **Never run a real backend from tests or while developing.** No `glab`, `sf`, `twg`,
  `gcx` or any other backend, and no call to GitLab or any other real system. Tests use
  the fake backend in `internal/fakebackend`. A live check is run by a person, or with
  their explicit go-ahead for that one run.
- **Never touch the real state folder.** Tests set `TG_HOME` to `t.TempDir()`. Manual runs
  set `TG_HOME` to a throwaway folder and stop every core they start.
- **No `os_store` in manual or demo runs.** Manual runs, demo cores (`scripts/demo-core.ps1`)
  and browser checks never put a secret in the Windows Credential Manager; use an `env_file`
  reference (`volume_store` in docker mode) in the throwaway `TG_HOME`. One set by mistake:
  `tg admin connection disable`, then `tg admin credential remove`, then check `cmdkey /list`.
- **Backends are started with an argument list.** Never a shell, never a string built
  from input. The backend's arguments are rebuilt from the parsed command; raw arguments
  are never passed through.
- **The client runs only what it allows itself.** It never runs a program, or passes
  arguments, that a core, plan or pack names unless an allow list compiled into the client
  accepts it; shells and interpreters are refused (`docs/architecture.md` §10.1,
  the host import; threat model C14).
- **Packs are data only.** No scripts or code in a pack. A change to a grammar comes with
  test cases in the pack's `tests/commands.yaml`, including hostile ones.
- **Do not weaken a test to make it pass.** No raised timeouts, no retries, no dependence
  on wall-clock speed. If a pack test case looks wrong, say so and leave it.
- **Tenant data is reached only through a tenant-bound storage handle.** SQL is always
  parameterised.
- **Removing files** goes through the guarded helpers in `internal/state`, which refuse
  anything outside the state folder, a folder the code created, or the temp folder.
- **No secrets, tokens, real hostnames or real people** in code, tests, examples, logs or
  documents. Use `gitlab.example.test`, `group/project` and invented names.
- **Hostile characters are written as escapes** (`\u202E`, `\x1b`) in test inputs, never raw;
  `TestNoHiddenCharacters` (cmd/tg) fails on a raw one in any tracked or untracked (not ignored) text file.
  **Gotcha:** an agent's edit tool can turn a typed backslash-u escape into the raw
  character. In Go, write the character as
  `rune(0x202E)` or `string(rune(0x202E))`; in YAML and Markdown, where a backslash-u escape
  is needed, write a placeholder and replace it with a one-replacement script, then grep the
  file for raw characters before reporting.
- **Dependencies need a reason.** Go: the standard library, `gopkg.in/yaml.v3`,
  `modernc.org/sqlite` and `golang.org/x/sys` (the Windows Credential Manager store, D52). **The
  OpenTelemetry export (D104, approved, `internal/export`):** `go.opentelemetry.io/otel`,
  `otel/log`, `otel/sdk`, `otel/sdk/log` (v1.48.0) and
  `otel/exporters/otlp/otlplog/otlploghttp` (v0.24.0, not stable: pinned exactly; never
  `otlploggrpc`), and `github.com/go-logr/logr` (the SDK's logger interface, which the export
  points at core.log); their own requirements come with them (`go.mod`). **Test-only:**
  `github.com/spf13/pflag` v1.0.10, the parser glab pins, for the differential check of tg's
  parser (D57); and, as imports of tg's own code, `go.opentelemetry.io/proto/slim/otlp` and
  `google.golang.org/protobuf`, which the exporter needs in the binary and the export's tests
  use to decode what a fake receiver gets. Only `_test.go` files may import these, and
  `TestPflagIsTestOnly` (cmd/tg) fails if any other file does. UI: what is in
  `ui/package.json`. Ask before adding another.
- **Keep the documents true.** A rule decided while building goes into the relevant file
  under `docs/` in the same change.
- **`.tools/`** holds downloaded backends and is not tracked. Do not edit or commit it.
- Commit only when asked, with no attribution lines.
