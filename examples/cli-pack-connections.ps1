# Connections for the CLI packs gcx (Grafana with Prometheus and Loki), rd
# (Rundeck) and m365 (Teams), in the uat environment. Invented names only:
# replace the hosts, uids, project names, ids and file path with yours. Run by a
# tenant administrator. The CLIs themselves must be on PATH when the core starts
# (gcx.exe; m365.cmd from npm, with its node_modules beside it; rd's bin/rd.bat from
# the unpacked rd zip, which is never run: it only says where rd's lib folder is).
# rd is started through Java (D61): config.yaml must name the JDK's java.exe under
# runtimes.java (examples/config.yaml).
#
# A secret never goes on a command line: tg admin credential set reads it from
# standard input (asked for and not shown at a terminal, or piped), and an env file
# reference reads it from the file before each run. Neither is ever printed,
# logged, stored in tg.db or returned by the admin API.

$ErrorActionPreference = 'Stop'

# --- Grafana: a read-only service login in the Windows Credential Manager -------
# gcx has no personal sign-in the gateway can use, so the connection names a
# reference with GRAFANA_USER and GRAFANA_PASSWORD (both), or one with
# GRAFANA_TOKEN alone (a service-account token): one of the two, never both.
$graf = tg admin credential add --provider os_store --vars GRAFANA_USER,GRAFANA_PASSWORD `
    --reason 'Grafana reader for uat' --json | ConvertFrom-Json
tg admin credential set $graf.id GRAFANA_USER --reason 'set the user'          # type it when asked
tg admin credential set $graf.id GRAFANA_PASSWORD --reason 'set the password'  # type it when asked

# gcx always gets GRAFANA_SERVER=https://<host>; --context and --config are refused.
tg admin connection add --pack gcx --host grafana-uat.example.test --env uat `
    --credential $graf.id --reason 'uat Grafana'

# Datasources are targets, by uid, per environment. Find the uids with
# tg --env uat gcx datasources list (once enabled), then whitelist the ones this
# tenant may query in uat.
tg admin whitelist add --pack gcx --kind datasource --pattern prom-uid1 --env uat --reason 'uat Prometheus'
tg admin whitelist add --pack gcx --kind datasource --pattern loki_uid --env uat --reason 'uat Loki'

# --- Rundeck: a read-only API token from an existing env file -------------------
# The file must be inside a folder config.yaml lists under credentials.env_file_dirs
# (D60). Only RD_TOKEN is read from it; RD_URL comes from the connection's host.
$rd = tg admin credential add --provider env_file --file 'C:/path/to/rundeck.env' `
    --vars RD_TOKEN --reason 'uat Rundeck token' --json | ConvertFrom-Json
tg admin connection add --pack rd --host rundeck-uat.example.test --env uat `
    --credential $rd.id --reason 'uat Rundeck'
tg admin whitelist add --pack rd --kind project --pattern billing-uat --env uat --reason 'our project'

# --- Teams: the developer's own m365 sign-in ------------------------------------
# Sign in once yourself (m365 login --authType browser); the gateway never signs in
# or out, and the connection takes no credential reference.
tg admin connection add --pack m365 --host graph.example.test --reason 'Teams reads'   # the host is not used: m365 signs in on its own
# Teams are targets by id (lower-case GUID); find them with
# tg m365 teams team list --joined. A channel entry under a team narrows that team
# to the channels listed ("*" for every channel and for team-level reads).
tg admin whitelist add --pack m365 --kind team --pattern 0b3f2c4e-1111-4222-8333-444455556666 --reason 'our team'
tg admin whitelist add --pack m365 --kind channel --parent 0b3f2c4e-1111-4222-8333-444455556666 --pattern '*' --reason 'every channel of our team'

# Review (platform administrators) and enable (tenant administrators) the reads
# wanted, then allow them in policy:
#   tg admin command review gcx metrics query --reason 'read-only, reviewed'
#   tg admin command enable gcx metrics query --reason 'uat metrics'
#   tg admin policy rule add --effect allow --pack gcx --command 'metrics query' --env uat --reason 'uat metrics'
# Then, as an agent:
#   tg --env uat gcx metrics query 'sum(rate(http_requests_total[5m]))' -d prom-uid1 --since 1h -o json
#   tg --env uat gcx logs query '{app="api"} |= "error"' -d loki_uid --since 30m --limit 50
#   tg --env uat rd executions query -p billing-uat --status failed --recent 1d --max 20
#   tg m365 teams message list --teamId 0b3f2c4e-1111-4222-8333-444455556666 --channelId '19:a1b2c3d4e5f6@thread.tacv2' --since 2025-01-01
