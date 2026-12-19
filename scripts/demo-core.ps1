<#
.SYNOPSIS
  Starts a throwaway tg core with the admin UI, on the fake backend, for a person to inspect.

.DESCRIPTION
  Builds the UI (VITE_API_MODE=http) and tg with -tags tgui, builds the fake backend from the
  internal/core test binary, copies the glab pack (and any -Packs) with its executable switched
  to the fake (and, when -Packs is not given, every other pack under packs/ that the fake can
  stand in for: all but those started through Java, today rd), writes a config in a throwaway TG_HOME, seeds the environments dev, test, staging and
  prod (a fresh core has none), a connection, an enabled command, a tenant rule, a whitelist
  entry and two executions, then runs `tg ui`.

  The demo core never offers os_store (the machine's real Windows Credential Manager) to guided
  onboarding: config.yaml sets credentials.offer_os_store: false and lists an env-file folder, so
  "Add connection" and `tg connect` against it read a pack's secrets from an env file in that
  folder, and never write one into the real store.

  Nothing here can reach GitLab or any other system: every CLI pack command runs the fake, which
  only echoes its arguments, and an MCP pack's server is an empty stand-in script. The real
  state folder is never touched. Every change to config.yaml is made before the core first
  starts, so no restart is needed. Stop the core with `tg core stop` (using the environment
  lines the script prints) or let it stop when idle.

.PARAMETER Dir
  Folder for the build, packs and TG_HOME. Default: $env:TEMP\tg-demo.

.PARAMETER BrandDir
  Optional brand folder to serve (see ui/README.md). Default: the UI's own default brand.

.PARAMETER NoBrowser
  Print the sign-in address instead of opening the browser.

.PARAMETER NoSeed
  Skip the demo data.

.PARAMETER Packs
  Which packs from packs/ to copy in. Not given: glab and every pack the fake can stand in for
  (all but those started through Java, today rd). Given (twg,gcx): exactly glab plus
  those. A CLI pack's executable is
  pointed at the fake, which reports the lowest version the pack's grammar accepts; a pack
  started through an interpreter (sf, m365) runs the fake directly, and one started through
  Java (rd) is refused. An MCP pack gets an mcp_servers entry naming a stand-in folder under
  $Dir\mcp-servers that holds an empty entry script (run only if a command of the pack is
  called) and the lowest version its grammar accepts.

.PARAMETER EnvFileDir
  A folder for env file credential references: created if missing and added to
  credentials.env_file_dirs. Default: $Dir\envfiles. There is always one, since the demo core
  offers no os_store (credentials.offer_os_store: false).

.PARAMETER LinkFile
  Write the single-use sign-in link to this file instead of printing it (implies -NoBrowser),
  so the code never appears in a transcript.

.EXAMPLE
  ./scripts/demo-core.ps1
  ./scripts/demo-core.ps1 -BrandDir C:/path/to/brand -NoBrowser
  ./scripts/demo-core.ps1 -Packs twg,gcx -EnvFileDir $env:TEMP\tg-demo\envfiles -LinkFile $env:TEMP\tg-demo\link.txt
#>
[CmdletBinding()]
param(
  [string]$Dir = (Join-Path $env:TEMP 'tg-demo'),
  [string]$BrandDir,
  [switch]$NoBrowser,
  [switch]$NoSeed,
  [string[]]$Packs = @(),
  [string]$EnvFileDir,
  [string]$LinkFile
)
$ErrorActionPreference = 'Stop'

$repo = Split-Path -Parent $PSScriptRoot
$go = Get-Command go -ErrorAction SilentlyContinue
if (-not $go) {
  $candidate = 'C:\Program Files\Go\bin\go.exe'
  if (-not (Test-Path $candidate)) { throw 'Go is not on PATH and not at C:\Program Files\Go\bin.' }
  $env:PATH = "C:\Program Files\Go\bin;$env:PATH"
}
if (-not (Get-Command pnpm -ErrorAction SilentlyContinue)) { throw 'pnpm is not on PATH.' }

$Dir = [IO.Path]::GetFullPath($Dir)
$bin = Join-Path $Dir 'bin'
$packsDir = Join-Path $Dir 'packs'
$tgHome = Join-Path $Dir 'home'
$mcpRoot = Join-Path $Dir 'mcp-servers'
if (-not $EnvFileDir) { $EnvFileDir = Join-Path $Dir 'envfiles' }

# Every path this script creates or replaces must be inside $Dir.
function Assert-InsideDir([string]$path, [string]$root) {
  $full = [IO.Path]::GetFullPath($path)
  if (-not $full.StartsWith($root.TrimEnd('\') + '\', [StringComparison]::OrdinalIgnoreCase)) {
    throw "$full is not inside $root; not touching it."
  }
  return $full
}

# The packs asked for, checked before anything is built: names of packs in the repository.
$extra = @()
$asked = @($Packs | ForEach-Object { $_ -split ',' } | ForEach-Object { $_.Trim() } | Where-Object { $_ })
if ($asked.Count -eq 0) {
  # No -Packs: every pack the fake can stand in for. A CLI pack with an executable.java block
  # starts through Java, which the fake cannot replace (rd), so it is left out; the rest of
  # packs/ is found from the pack files, not a list here.
  # Not $dir: PowerShell names ignore case, so it would overwrite the -Dir parameter.
  foreach ($packDir in (Get-ChildItem -Directory (Join-Path $repo 'packs') | Sort-Object Name)) {
    $file = Join-Path $packDir.FullName 'pack.yaml'
    if (-not (Test-Path $file)) { continue }
    $text = Get-Content -Raw $file
    $exe = [regex]::Match($text, '(?ms)^executable:\r?\n.*?(?=^\S|\z)')
    if ($exe.Success -and $exe.Value -match '(?m)^  java:') { continue }
    if ($packDir.Name -ne 'glab') { $extra += $packDir.Name }
  }
}
foreach ($name in $asked) {
  if ($name -notmatch '^[a-z][a-z0-9-]*$') { throw "-Packs: '$name' is not a pack name." }
  if (-not (Test-Path (Join-Path $repo "packs\$name\pack.yaml"))) { throw "-Packs: there is no pack '$name' in $repo\packs." }
  if ($name -ne 'glab' -and $extra -notcontains $name) { $extra += $name }
}

New-Item -ItemType Directory -Force $bin, $packsDir, $tgHome | Out-Null
Write-Host "tg demo in $Dir"

# 1. The UI in HTTP mode, embedded with -tags tgui (docs/guide.md, "Building with the admin UI").
$env:NODE_USE_SYSTEM_CA = '1'
$env:VITE_API_MODE = 'http'
try {
  pnpm --dir (Join-Path $repo 'ui') install --frozen-lockfile | Out-Null
  pnpm --dir (Join-Path $repo 'ui') build --outDir ../internal/webui/dist --emptyOutDir 2>&1 | Out-Null
  if ($LASTEXITCODE -ne 0) { throw 'UI build failed.' }
} finally { Remove-Item Env:VITE_API_MODE -ErrorAction SilentlyContinue }

$env:CGO_ENABLED = '0'
go -C $repo build -tags tgui -o (Join-Path $bin 'tg.exe') ./cmd/tg
if ($LASTEXITCODE -ne 0) { throw 'tg build failed.' }
# The internal/core test binary acts as the fake backend when started as fakebk.
go -C $repo test -c -o (Join-Path $bin 'fakebk.exe') ./internal/core
if ($LASTEXITCODE -ne 0) { throw 'fake backend build failed.' }

# 2. The packs, pointed at the fake. A copy this script made is inside $packsDir and holds
#    pack.yaml; only such a copy is replaced, and one no longer asked for is removed so a
#    later run loads exactly the packs it selects.
function Copy-DemoPack([string]$name) {
  $dst = Assert-InsideDir (Join-Path $packsDir $name) $packsDir
  if (Test-Path $dst) {
    if (-not (Test-Path (Join-Path $dst 'pack.yaml'))) { throw "$dst exists but is not a pack copy; not touching it." }
    Remove-Item -Recurse -Force $dst
  }
  Copy-Item -Recurse (Join-Path $repo "packs\$name") $dst
  return $dst
}
$wanted = @('glab') + $extra
foreach ($old in (Get-ChildItem -Directory $packsDir)) {
  if ($wanted -contains $old.Name) { continue }
  $oldDir = Assert-InsideDir $old.FullName $packsDir
  if (-not (Test-Path (Join-Path $oldDir 'pack.yaml'))) { Write-Warning "$oldDir is not a pack copy; left alone."; continue }
  Remove-Item -Recurse -Force $oldDir
}

$glab = Copy-DemoPack 'glab'
$packFile = Join-Path $glab 'pack.yaml'
$pack = Get-Content -Raw $packFile
$pack = $pack.Replace('windows: glab.exe', 'windows: fakebk.exe').Replace("pattern: 'glab (", "pattern: 'fakebk (")
$pack = $pack -replace '(?m)^(\s*linux:\s*)glab(\s*)$', '${1}fakebk${2}'
Set-Content -NoNewline -Path $packFile -Value $pack
if ($pack -notmatch 'fakebk\.exe' -or $pack -notmatch "pattern: 'fakebk \(") { throw 'Could not point the glab pack at the fake backend.' }

# The lowest version a pack's grammar accepts (its versions range starts with >=).
function Get-LowestVersion([string]$name, [string]$text) {
  $m = [regex]::Match($text, '(?m)^\s*versions:\s*["'']?>=\s*(\d+\.\d+\.\d+)')
  if (-not $m.Success) { throw "pack ${name}: its grammar's versions range has no >= lower bound to give the fake." }
  return $m.Groups[1].Value
}

# Replaces exactly one match of $pattern in $text, or fails naming what could not be done.
function Set-Once([string]$name, [string]$text, [string]$pattern, [string]$value, [string]$what) {
  $n = [regex]::Matches($text, $pattern).Count
  if ($n -ne 1) { throw "pack ${name}: could not point it at the fake backend ($what matched $n times)." }
  return [regex]::Replace($text, $pattern, $value.Replace('$', '$$'))
}

# A CLI pack: the fake becomes its executable and answers its version probe with the lowest
# version the grammar accepts (FAKEBK_VERSION in the pack's environment.set, which is what
# reaches the backend).
function Set-FakeCLI([string]$name, [string]$file) {
  $text = Get-Content -Raw $file
  $nl = if ($text.Contains("`r`n")) { "`r`n" } else { "`n" }
  $exe = [regex]::Match($text, '(?ms)^executable:\r?\n.*?(?=^\S)')
  if (-not $exe.Success) { throw "pack ${name}: no executable block to point at the fake backend." }
  $block = $exe.Value
  if ($block -match '(?m)^  java:') {
    throw "pack ${name} starts through Java (executable.java, runtimes.java); -Packs cannot point it at the fake backend. Leave it out."
  }
  # An entry script (sf, m365) is dropped: the fake is the executable itself.
  $block = $block -replace '(?m)^  script:\r?\n(?:^(?:    .*)?\r?\n)*', ''
  $block = Set-Once $name $block '(?m)^  windows:[^\r\n]*' '  windows: fakebk.exe' 'executable.windows'
  $block = Set-Once $name $block '(?m)^  linux:[^\r\n]*' '  linux: fakebk' 'executable.linux'
  $block = Set-Once $name $block '(?m)^    args:[^\r\n]*' '    args: ["--version"]' 'executable.version.args'
  $block = Set-Once $name $block '(?m)^    pattern:[^\r\n]*' "    pattern: 'fakebk (\d+\.\d+\.\d+)'" 'executable.version.pattern'
  $text = $text.Substring(0, $exe.Index) + $block + $text.Substring($exe.Index + $exe.Length)
  $version = Get-LowestVersion $name $text
  $text = Set-Once $name $text '(?m)^environment:\r?\n  set:\r?\n' "environment:${nl}  set:${nl}    FAKEBK_VERSION: `"$version`"${nl}" 'environment.set'
  Set-Content -NoNewline -Path $file -Value $text
  return $version
}

# glab answers its version probe the same way: through environment.set, since a backend gets
# only the environment its pack gives it, never the core's own.
$pack = Get-Content -Raw $packFile
$nl = if ($pack.Contains("`r`n")) { "`r`n" } else { "`n" }
$glabVersion = Get-LowestVersion 'glab' $pack
$pack = Set-Once 'glab' $pack '(?m)^environment:\r?\n  set:\r?\n' "environment:${nl}  set:${nl}    FAKEBK_VERSION: `"$glabVersion`"${nl}" 'environment.set'
Set-Content -NoNewline -Path $packFile -Value $pack

# An MCP pack: a stand-in install folder holding an empty entry script, which is run only if a
# command of the pack is called, and the lowest version the grammar accepts.
function New-StandInServer([string]$name, [string]$file) {
  $text = Get-Content -Raw $file
  $m = [regex]::Match($text, '(?ms)^server:\r?\n.*?^  script:\s*["'']?([A-Za-z0-9._/-]+)')
  if (-not $m.Success -or $m.Groups[1].Value -match '(^|/)\.\.(/|$)') { throw "pack ${name}: no server.script to stand in for." }
  $standIn = Assert-InsideDir (Join-Path $mcpRoot $name) $Dir
  $entry = Assert-InsideDir (Join-Path $standIn ($m.Groups[1].Value -replace '/', '\')) $standIn
  New-Item -ItemType Directory -Force (Split-Path -Parent $entry) | Out-Null
  if ((Test-Path $entry) -and (Get-Item $entry).Length -gt 0) { throw "$entry exists and is not empty, so not a stand-in this script made; not touching it." }
  Set-Content -NoNewline -Path $entry -Value ''
  return @{ Dir = $standIn; Version = (Get-LowestVersion $name $text) }
}

$mcpServers = [ordered]@{}
$cliVersions = [ordered]@{}
foreach ($name in $extra) {
  $copy = Copy-DemoPack $name
  $file = Join-Path $copy 'pack.yaml'
  $adapter = [regex]::Match((Get-Content -Raw $file), '(?m)^adapter:\s*(\w+)').Groups[1].Value
  switch ($adapter) {
    'cli' { $cliVersions[$name] = Set-FakeCLI $name $file }
    'mcp' { $mcpServers[$name] = New-StandInServer $name $file }
    default { throw "pack ${name}: adapter '$adapter' is not one -Packs knows." }
  }
}
if ($extra.Count -gt 0) {
  # The copies must still load and pass their own test cases (local; no core is started).
  $env:TG_HOME = $tgHome
  $check = & (Join-Path $bin 'tg.exe') packs check --dir $packsDir 2>&1
  if ($LASTEXITCODE -ne 0) { $check | Write-Host; throw "tg packs check failed on the pack copies in $packsDir." }
}

# 3. Config in the throwaway TG_HOME, complete before the core first starts.
function ConvertTo-YamlPath([string]$p) { return '"' + ($p -replace '\\', '/') + '"' }
$cfg = @(
  'schema: tg-config/v0'
  "packs_dir: $($packsDir -replace '\\', '/')"
  'idle_timeout: 60m'
  'queue_wait: 2s'
)
if ($BrandDir) {
  $cfg += 'ui:'
  $cfg += "  brand_dir: $(([IO.Path]::GetFullPath($BrandDir)) -replace '\\', '/')"
}
if ($mcpServers.Count -gt 0) {
  $cfg += 'mcp_servers:'
  foreach ($name in $mcpServers.Keys) {
    $cfg += "  ${name}:"
    $cfg += "    dir: $(ConvertTo-YamlPath $mcpServers[$name].Dir)"
    $cfg += "    version: $($mcpServers[$name].Version)"
  }
}
# Onboarding never offers os_store here, so a demo secret never reaches the machine's real
# Windows Credential Manager; it offers the env-file folder instead.
$EnvFileDir = [IO.Path]::GetFullPath($EnvFileDir)
New-Item -ItemType Directory -Force $EnvFileDir | Out-Null
$cfg += 'credentials:'
$cfg += '  offer_os_store: false'
$cfg += '  env_file_dirs:'
$cfg += "    - $(ConvertTo-YamlPath $EnvFileDir)"
Set-Content -Path (Join-Path $tgHome 'config.yaml') -Value $cfg

# 4. Environment for every tg call here, and for the core it starts.
$env:TG_HOME = $tgHome
$env:PATH = "$bin;$env:PATH"
$tg = Join-Path $bin 'tg.exe'

# 5. Demo data. A second run finds most of it already there; those errors are ignored.
if (-not $NoSeed) {
  $r = 'demo data for inspection'
  # A fresh core has no environments (D83). The demo's are dev, test, staging and prod (prod marked
  # production), brought in as a team's policy bundle brings them: a bundle that lists only
  # environments, imported first (an import replaces the tenant's policy, which is empty then).
  # The ids are new on every run, so a second run's import is refused (an active environment
  # has each label already) and changes nothing.
  $alphabet = 'abcdefghijklmnopqrstuvwxyz0123456789'
  function New-DemoEnvironmentId { -join (1..10 | ForEach-Object { $alphabet[(Get-Random -Maximum 36)] }) }
  $envBundle = Assert-InsideDir (Join-Path $Dir 'demo-environments.yaml') $Dir
  $envLines = @(
    'schema: tg-team-policy/v1'
    'name: demo-environments'
    'version: 1'
    'note: the demo core''s environments'
    'environments:'
  )
  foreach ($e in @(@('dev', 'false', 'Development'), @('test', 'false', 'Test'), @('staging', 'false', 'Staging'), @('prod', 'true', 'Production'))) {
    $envLines += "  - {id: $(New-DemoEnvironmentId), label: $($e[0]), production: $($e[1]), description: $($e[2])}"
  }
  Set-Content -Path $envBundle -Value $envLines
  $seed = @(
    @('admin', 'policy', 'import', '--file', $envBundle, '--yes', '--reason', $r),
    @('admin', 'connection', 'add', '--pack', 'glab', '--host', 'gitlab.example.test', '--name', 'gitlab', '--reason', $r),
    @('admin', 'command', 'review', 'glab', 'mr', 'list', '--reason', $r),
    @('admin', 'command', 'review', 'glab', 'mr', 'view', '--reason', $r),
    @('admin', 'command', 'enable', 'glab', 'mr', 'list', '--reason', $r),
    @('admin', 'command', 'enable', 'glab', 'mr', 'view', '--reason', $r),
    @('admin', 'policy', 'rule', 'add', '--effect', 'allow', '--pack', 'glab', '--command', 'mr *', '--reason', $r),
    @('admin', 'whitelist', 'add', '--pack', 'glab', '--kind', 'repository', '--pattern', 'group/*', '--reason', $r)
  )
  foreach ($a in $seed) { & $tg @a 2>&1 | Out-Null }
  & $tg glab mr list --repo group/project --output json 2>&1 | Out-Null   # allowed, runs the fake
  & $tg glab mr list --repo other/project 2>&1 | Out-Null                 # denied by the whitelist
  Write-Host 'seeded: environments dev, test, staging and prod (prod production), connection gitlab, mr list and mr view enabled, rule "mr *", whitelist group/*, two executions'
}
foreach ($name in $cliVersions.Keys) { Write-Host "pack ${name}: CLI on the fake, reporting version $($cliVersions[$name])" }
foreach ($name in $mcpServers.Keys) { Write-Host "pack ${name}: MCP stand-in in $($mcpServers[$name].Dir), version $($mcpServers[$name].Version)" }
Write-Host "env file folder: $EnvFileDir (onboarding offers no os_store on this core)"

# 6. Sign in.
Write-Host ''
Write-Host 'To run tg against this core in another shell:'
Write-Host "  `$env:TG_HOME = '$tgHome'; `$env:PATH = '$bin;' + `$env:PATH"
Write-Host ''
if ($LinkFile) {
  # The link carries a single-use code: it goes to the file, never to the output.
  $LinkFile = [IO.Path]::GetFullPath($LinkFile)
  $out = & $tg ui --no-browser
  if ($LASTEXITCODE -ne 0) { throw "tg ui failed (exit $LASTEXITCODE)." }
  $link = $out | Where-Object { $_ -match '^https?://\S+sign-in\?code=' } | Select-Object -First 1
  if (-not $link) { throw 'tg ui printed no sign-in link.' }
  $until = ($out | Where-Object { $_ -match 'until (\S+?):?$' } | Select-Object -First 1) -replace '.*until (\S+?):?$', '$1'
  New-Item -ItemType Directory -Force (Split-Path -Parent $LinkFile) | Out-Null
  Set-Content -Path $LinkFile -Value $link
  Write-Host "Wrote the sign-in link to $LinkFile. It works once, until $until; run tg ui again for a new one."
} elseif ($NoBrowser) { & $tg ui --no-browser } else { & $tg ui }
