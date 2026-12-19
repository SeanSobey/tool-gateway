// Fabricated catalog for the mock client. The glab commands and flags are copied from
// packs/glab/grammar/1.x.yaml, and the twg commands (with fewer flags) from
// packs/twg/grammar/1.x.yaml, including where each names its project or space (D56). The
// paperback and forecast commands (MCP packs) are invented demo packs that show the MCP
// features: tool names,
// properties, `json` values, gateway-set flags and targets. The gcx, rd and m365 commands
// (D53) are copied whole from packs/gcx/grammar/1.x.yaml,
// packs/rd/grammar/2.x.yaml and packs/m365/grammar/12.x.yaml: required flags, camel-case
// names, forbidden flags with their reasons, targets (m365's channel inside its team) and
// free-form inputs. Every other command is invented but plausible, written in the native
// shape of that system's CLI or MCP server, and is not taken from a grammar.

import type {
  ArgumentSpec,
  Command,
  CommandSchema,
  FlagSpec,
  Operation,
  ReviewState,
  Risk,
  TargetKind,
} from '../types';

/** Forecast's target kind (a demo MCP grammar): a weather station's site. */
export const STATION_KIND: TargetKind = 'site';

/**
 * m365's target kinds (packs/m365/pack.yaml): the team, and the channel inside it (D56). The
 * contract's `TargetKind` enum does not list them yet (a contract gap, reported with the CLI
 * packs UI); the core sends them as the pack names them, so the mock does too.
 */
export const TEAM = 'team' as string as TargetKind;
export const CHANNEL = 'channel' as string as TargetKind;

/**
 * A flag. Its `name` is the key `flag:<name>` sources use, as the core sets it: the long
 * name without its dashes, unless `name` gives a `shared_flags` key (paperback's `project` is
 * `--shelf-id`).
 */
type Extra = Partial<Omit<FlagSpec, 'long' | 'type'>>;
const f = (long: string, type: FlagSpec['type'], extra: Extra = {}): FlagSpec => ({
  long,
  type,
  ...extra,
  name: extra.name ?? long.replace(/^--/, ''),
});
const arg = (
  name: string,
  type: ArgumentSpec['type'],
  required: boolean,
  extra: Partial<ArgumentSpec> = {},
): ArgumentSpec => ({ name, type, required, ...extra });

// Shared glab flags, as in the grammar's `shared_flags`.
const glab = {
  repo: f('--repo', 'string', { short: '-R', format: 'project-path', target: 'repository' }),
  group: f('--group', 'string', { short: '-g', format: 'group-path', target: 'group' }),
  output: f('--output', 'enum', { short: '-F', values: ['text', 'json'] }),
  jq: f('--jq', 'string', { max_length: 500 }),
  page: f('--page', 'int', { short: '-p', min: 1 }),
  per_page: f('--per-page', 'int', { name: 'per_page', short: '-P', min: 1, max: 100 }),
};

// Shared twg flags, as in its grammar's `shared_flags`.
const twg = {
  site: f('--site', 'string', { short: '-s', format: 'atlassian-site', target: 'site' }),
  output: f('--output', 'enum', { short: '-o', values: ['text', 'json', 'jsonl'] }),
  output_file: f('--output-file', 'string', { name: 'output_file', forbidden: 'Writes a local file.' }),
};

// Shared paperback flags (an MCP pack, invented for the demo: a lending library).
const paperback = {
  project: f('--shelf-id', 'string', { name: 'project', property: 'shelfId', format: 'shelf-ref', target: 'project' }),
  limit: f('--limit', 'int', { min: 1, max: 50 }),
};

// Flags the forecast commands share (an MCP pack, invented for the demo: a weather service).
const wx = {
  station: f('--station', 'string', { format: 'station-code', target: STATION_KIND }),
  subscribe: f('--subscribe', 'bool', { forbidden: 'Not offered: a subscription would send alerts outside the gateway.' }),
  // The server keeps its downloaded charts under this folder; the gateway sets it to the
  // call's own work folder, removed after the call.
  cache_folder: f('--cache-dir', 'string', { property: 'cache_folder', gateway_only: true, gateway_value: 'work_folder' }),
};

export interface CommandSeed {
  pack_id: string;
  path: string;
  operation: Operation;
  risk: Risk;
  description: string;
  /** `secondary` (D56) is left out for a command with none, and becomes null. */
  target: Omit<Command['target_args'], 'secondary'> & { secondary?: Command['target_args']['secondary'] };
  schema: CommandSchema;
  review_state: ReviewState;
  exposes_credentials?: boolean;
  /** D49: the command passes a query on without the gateway reading it. */
  free_form?: boolean;
  needs_local_files?: boolean;
  cache_seconds?: number;
  /** Days before "now" the command was first seen, and last changed. */
  seen_days: number;
  changed_days: number;
}

const json = f('--json', 'bool');
const limit = (max: number) => f('--limit', 'int', { short: '-L', min: 1, max });

// ---- gcx, rd and m365 (D53), copied from their grammars ---------------
// packs/gcx/grammar/1.x.yaml, packs/rd/grammar/2.x.yaml and packs/m365/grammar/12.x.yaml:
// every command, with its shared flags written out in place (`use` first, then its own
// flags), the forbidden ones with the grammar's reason, `required` flags, camel-case long
// names exactly as m365 spells them, targets and free-form inputs. Review states and dates
// are invented.

type Target = CommandSeed['target'];
const noTarget: Target = { kind: null, required: false, from: [] };
const cli = (
  pack_id: string,
  path: string,
  operation: Operation,
  risk: Risk,
  description: string,
  target: Target,
  flags: FlagSpec[],
  extra: { args?: ArgumentSpec[]; free_form?: boolean; review_state?: ReviewState; seen_days?: number } = {},
): CommandSeed => ({
  pack_id,
  path,
  operation,
  risk,
  description,
  target,
  schema: { arguments: extra.args ?? [], flags },
  review_state: extra.review_state ?? 'reviewed',
  ...(extra.free_form ? { free_form: true } : {}),
  seen_days: extra.seen_days ?? 6,
  changed_days: extra.seen_days ?? 6,
});

// gcx's shared flags, under their shared_flags keys.
const BROWSER = 'Opens a browser.';
const gx = {
  datasource: f('--datasource', 'string', { short: '-d', format: 'grafana-uid', target: 'datasource' }),
  config: f('--config', 'string', { forbidden: 'Reads a local config file, which can name another server; the server comes from the connection.' }),
  context: f('--context', 'string', { forbidden: 'Switches to another context and so another server; the server comes from the connection.' }),
  insecure_log_http_payload: f('--insecure-log-http-payload', 'bool', { name: 'insecure_log_http_payload', forbidden: 'Logs raw credentials, tokens and cookies.' }),
  verbose: f('--verbose', 'bool', { short: '-v', forbidden: 'Verbose logs can carry request details (with --insecure-log-http-payload, credentials).' }),
  agent: f('--agent', 'bool'),
  no_color: f('--no-color', 'bool', { name: 'no_color' }),
  no_truncate: f('--no-truncate', 'bool', { name: 'no_truncate' }),
  json: f('--json', 'string', { max_length: 500 }),
  jq: f('--jq', 'string', {
    forbidden: "gcx's jq can read the process environment ($ENV), which holds the connection's credential; use --json to pick fields.",
  }),
  from: f('--from', 'string', { max_length: 64 }),
  to: f('--to', 'string', { max_length: 64 }),
  since: f('--since', 'string', { max_length: 32 }),
  step: f('--step', 'string', { max_length: 32 }),
  error_on_empty: f('--error-on-empty', 'bool', { name: 'error_on_empty' }),
  share_link: f('--share-link', 'bool', { name: 'share_link' }),
  drilldown_link: f('--drilldown-link', 'bool', { name: 'drilldown_link' }),
  open: f('--open', 'bool', { forbidden: BROWSER }),
  open_drilldown: f('--open-drilldown', 'bool', { name: 'open_drilldown', forbidden: BROWSER }),
  expr: f('--expr', 'string', { forbidden: 'Give the expression as the argument.' }),
  force: f('--force', 'bool', { forbidden: 'Bypasses the cost guardrail.' }),
  output_list: f('--output', 'enum', { name: 'output_list', short: '-o', values: ['agents', 'json', 'table', 'yaml'] }),
};
/** config, context, insecure_log_http_payload, verbose, agent, no_color, no_truncate, json, jq: on every gcx command. */
const gxCommon = [gx.config, gx.context, gx.insecure_log_http_payload, gx.verbose, gx.agent, gx.no_color, gx.no_truncate, gx.json, gx.jq];
const gxTarget: Target = { kind: 'datasource', required: true, from: ['flag:datasource'] };
const gxUid: Target = { kind: 'datasource', required: true, from: ['argument:uid'] };
const uidArg = arg('uid', 'string', true, { format: 'grafana-uid', target: 'datasource' });
const exprArg = arg('expr', 'string', true, { max_length: 4000, free_form: true });
const gxMatch = (short?: string) => f('--match', 'string', { ...(short ? { short } : {}), repeatable: true, max_length: 4000, free_form: true });

const GCX_SEEDS: CommandSeed[] = [
  cli('gcx', 'datasources list', 'read', 'low', "List the server's datasources and their uids (not limited by the whitelist).", noTarget, [
    ...gxCommon,
    gx.output_list,
    f('--limit', 'int', { min: 1, max: 1000 }),
    f('--name', 'string', { max_length: 200 }),
    f('--type', 'string', { short: '-t', max_length: 100 }),
  ], { seen_days: 8 }),
  cli('gcx', 'datasources get', 'read', 'low', 'Show one datasource by uid.', gxUid, [
    ...gxCommon,
    f('--output', 'enum', { short: '-o', values: ['agents', 'json', 'text', 'yaml'] }),
  ], { args: [uidArg], seen_days: 8 }),
  cli('gcx', 'datasources health', 'read', 'low', 'Check the health of one datasource by uid.', gxUid, [
    ...gxCommon,
    gx.output_list,
    f('--type', 'string', { short: '-t', forbidden: 'Checks every datasource of a type; name one uid.' }),
  ], { args: [uidArg], seen_days: 8 }),
  cli('gcx', 'metrics query', 'read', 'high', 'Run a PromQL query on one Prometheus datasource. Free-form: any query the login may run.', gxTarget, [
    gx.datasource, ...gxCommon, gx.from, gx.to, gx.since, gx.step, gx.error_on_empty, gx.share_link, gx.drilldown_link, gx.open, gx.open_drilldown, gx.expr,
    f('--time', 'string', { max_length: 64 }),
    f('--output', 'enum', { short: '-o', values: ['agents', 'csv', 'graph', 'json', 'table', 'wide', 'yaml'] }),
  ], { args: [exprArg], free_form: true, seen_days: 8 }),
  cli('gcx', 'metrics labels', 'read', 'medium', 'List the label names, or one label\'s values, of one Prometheus datasource.', gxTarget, [
    gx.datasource, ...gxCommon, gx.output_list,
    f('--label', 'string', { short: '-l', max_length: 200 }),
    f('--metric', 'string', { max_length: 200 }),
    gxMatch(),
  ], { free_form: true, seen_days: 8 }),
  cli('gcx', 'metrics series', 'read', 'medium', 'List the series that match selectors on one Prometheus datasource.', gxTarget, [
    gx.datasource, ...gxCommon, gx.output_list, gx.from, gx.to, gx.since,
    gxMatch(),
  ], { args: [arg('selector', 'string', false, { max_length: 4000, free_form: true })], free_form: true, seen_days: 8 }),
  cli('gcx', 'metrics metadata', 'read', 'low', 'Show metric metadata (type, help, unit) of one Prometheus datasource.', gxTarget, [
    gx.datasource, ...gxCommon, gx.output_list,
    f('--metric', 'string', { short: '-m', max_length: 200 }),
  ], { seen_days: 8 }),
  cli('gcx', 'metrics list-names', 'read', 'low', 'List metric names of one Prometheus datasource.', gxTarget, [
    gx.datasource, ...gxCommon, gx.output_list,
    f('--limit', 'int', { min: 1, max: 10000 }),
    f('--contains', 'string', { max_length: 200 }),
    f('--prefix', 'string', { max_length: 200 }),
    f('--suffix', 'string', { max_length: 200 }),
    gxMatch(),
  ], { free_form: true, seen_days: 8 }),
  cli('gcx', 'logs query', 'read', 'high', 'Run a LogQL query on one Loki datasource and return log lines. Free-form: any query the login may run.', gxTarget, [
    gx.datasource, ...gxCommon, gx.from, gx.to, gx.since, gx.step, gx.error_on_empty, gx.share_link, gx.drilldown_link, gx.open, gx.open_drilldown, gx.expr, gx.force,
    f('--limit', 'int', { min: 1, max: 5000 }),
    f('--output', 'enum', { short: '-o', values: ['agents', 'csv', 'graph', 'json', 'raw', 'table', 'wide', 'yaml'] }),
  ], { args: [exprArg], free_form: true, seen_days: 8 }),
  cli('gcx', 'logs labels', 'read', 'medium', 'List the label names, or one label\'s values, of one Loki datasource.', gxTarget, [
    gx.datasource, ...gxCommon, gx.output_list,
    f('--label', 'string', { short: '-l', max_length: 200 }),
    f('--query', 'string', { short: '-q', max_length: 4000, free_form: true }),
  ], { free_form: true, seen_days: 8 }),
  cli('gcx', 'logs series', 'read', 'medium', 'List the log streams that match stream selectors on one Loki datasource.', gxTarget, [
    gx.datasource, ...gxCommon, gx.output_list,
    gxMatch('-M'),
  ], { free_form: true, seen_days: 8 }),
  cli('gcx', 'logs metrics', 'read', 'high', 'Run a metric LogQL query on one Loki datasource. Free-form: any query the login may run.', gxTarget, [
    gx.datasource, ...gxCommon, gx.from, gx.to, gx.since, gx.step, gx.error_on_empty, gx.share_link, gx.open, gx.expr, gx.force,
    f('--output', 'enum', { short: '-o', values: ['agents', 'csv', 'graph', 'json', 'table', 'wide', 'yaml'] }),
  ], { args: [exprArg], free_form: true, seen_days: 8 }),
  cli('gcx', 'logs query-patterns', 'read', 'high', 'Find recurring log patterns for a LogQL selector on one Loki datasource. Free-form: any query the login may run.', gxTarget, [
    gx.datasource, ...gxCommon, gx.from, gx.to, gx.since, gx.step, gx.expr,
    f('--output', 'enum', { short: '-o', values: ['agents', 'json', 'table', 'wide', 'yaml'] }),
  ], { args: [exprArg], free_form: true, review_state: 'new', seen_days: 2 }),
];

// rd's shared flags, under their shared_flags keys.
const rdf = {
  project: f('--project', 'string', { short: '-p', format: 'rundeck-project', target: 'project' }),
  allow_cross_origin_redirect: f('--allow-cross-origin-redirect', 'bool', {
    name: 'allow_cross_origin_redirect',
    forbidden: 'Would follow a redirect to another host and send the token there.',
  }),
  // rd's short name is -%, which a grammar cannot hold.
  outformat: f('--outformat', 'string', { max_length: 500 }),
  verbose: f('--verbose', 'bool', { short: '-v' }),
};
/** The execution filters executions query and executions metrics share. */
const rdFilters = [
  f('--adhoconly', 'bool', { short: '-A' }),
  f('--jobonly', 'bool', { short: '-J' }),
  f('--recent', 'string', { short: '-d', max_length: 16 }),
  f('--older', 'string', { short: '-O', max_length: 16 }),
  f('--group', 'string', { short: '-g', max_length: 500 }),
  f('--groupexact', 'string', { short: '-G', max_length: 500 }),
  f('--jobids', 'string', { short: '-i', max_length: 200, repeatable: true }),
  f('--jobs', 'string', { short: '-j', max_length: 500, repeatable: true }),
  f('--name', 'string', { short: '-n', max_length: 500 }),
  f('--nameexact', 'string', { short: '-N', max_length: 500 }),
  f('--status', 'enum', { short: '-s', values: ['running', 'succeeded', 'failed', 'aborted'] }),
  f('--user', 'string', { short: '-u', max_length: 200 }),
  f('--xjobids', 'string', { short: '-x', max_length: 200, repeatable: true }),
  f('--xjobs', 'string', { short: '-X', max_length: 500, repeatable: true }),
  f('--xgroup', 'string', { max_length: 500 }),
  f('--xgroupexact', 'string', { max_length: 500 }),
  f('--xname', 'string', { max_length: 500 }),
  f('--xnameexact', 'string', { max_length: 500 }),
];
const rdTarget: Target = { kind: 'project', required: true, from: ['flag:project'] };
const rdList = [rdf.project, rdf.allow_cross_origin_redirect, rdf.outformat, rdf.verbose];

const RD_SEEDS: CommandSeed[] = [
  cli('rd', 'projects list', 'read', 'low', "List the server's projects (not limited by the whitelist).", noTarget, [rdf.allow_cross_origin_redirect, rdf.outformat, rdf.verbose], { seen_days: 4 }),
  cli('rd', 'projects readme get', 'read', 'low', "Show one project's readme.md, or its motd.md with --motd.", rdTarget, [
    rdf.project, rdf.allow_cross_origin_redirect,
    f('--motd', 'bool', { short: '-m' }),
  ], { seen_days: 4 }),
  cli('rd', 'projects acls list', 'read', 'low', "List one project's ACL policy files.", rdTarget, rdList, { seen_days: 4 }),
  cli('rd', 'projects acls get', 'read', 'low', 'Show one ACL policy file of one project.', rdTarget, [
    rdf.project, rdf.allow_cross_origin_redirect,
    f('--name', 'string', { short: '-n', max_length: 200, required: true }),
  ], { seen_days: 4 }),
  cli('rd', 'jobs list', 'read', 'low', 'List the jobs of one project.', rdTarget, [
    ...rdList,
    f('--file', 'string', { short: '-f', forbidden: 'Writes the job definitions to a local file.' }),
    f('--format', 'string', { short: '-F', forbidden: 'Only for --file, which is forbidden.' }),
    f('--group', 'string', { short: '-g', max_length: 500 }),
    f('--groupxact', 'string', { short: '-G', max_length: 500 }),
    f('--idlist', 'string', { short: '-i', max_length: 2000 }),
    f('--job', 'string', { short: '-j', max_length: 500 }),
    f('--jobxact', 'string', { short: '-J', max_length: 500 }),
  ], { seen_days: 4 }),
  cli('rd', 'executions list', 'read', 'low', 'List the running executions of one project.', rdTarget, [
    ...rdList,
    f('--max', 'int', { short: '-m', min: 1, max: 1000 }),
    f('--offset', 'int', { short: '-o', min: 0, max: 1000000 }),
  ], { seen_days: 4 }),
  cli('rd', 'executions query', 'read', 'medium', 'Query the past executions of one project.', rdTarget, [
    ...rdList,
    ...rdFilters,
    f('--max', 'int', { short: '-m', min: 1, max: 1000 }),
    f('--offset', 'int', { short: '-o', min: 0, max: 1000000 }),
    f('--noninteractive', 'bool'),
    f('--autopage', 'bool', { forbidden: 'Loads every page of results; page with --max and --offset.' }),
  ], { seen_days: 4 }),
  cli('rd', 'executions metrics', 'read', 'low', 'Show execution metrics (counts, durations) over a query of one project.', rdTarget, [...rdList, ...rdFilters], { seen_days: 4 }),
  cli('rd', 'nodes list', 'read', 'medium', 'List the nodes of one project, optionally through a node filter. Free-form: any filter.', rdTarget, [
    ...rdList,
    f('--filter', 'string', { short: '-F', max_length: 2000, free_form: true }),
  ], { free_form: true, seen_days: 4 }),
];

// m365's shared flags, under their shared_flags keys. Long names keep m365's camel case
// (--teamId, --channelId): the rebuilt list uses the backend's own spelling.
const mf = {
  output: f('--output', 'enum', { short: '-o', values: ['json', 'text', 'csv', 'md'] }),
  query: f('--query', 'string', { max_length: 500 }),
  verbose: f('--verbose', 'bool', { forbidden: 'Verbose logging can carry request details.' }),
  debug: f('--debug', 'bool', { forbidden: 'Debug logging can carry request headers and tokens.' }),
  team_name: f('--teamName', 'string', { name: 'team_name', forbidden: 'A team name is not unique; give --teamId.' }),
  channel_name: f('--channelName', 'string', { name: 'channel_name', forbidden: 'A channel name is not unique; give --channelId.' }),
};
const mCommon = [mf.output, mf.query, mf.verbose, mf.debug];
const teamId = (short?: string) => f('--teamId', 'string', { ...(short ? { short } : {}), format: 'guid', target: TEAM });
const channelId = (short?: string) => f('--channelId', 'string', { ...(short ? { short } : {}), format: 'teams-channel-id', target: CHANNEL });
/** About the team, in no channel: under a channel whitelist it needs `*` for the team. */
const inTeam = (from = 'flag:teamId'): Target => ({ kind: TEAM, required: true, from: [from], secondary: { kind: CHANNEL, required: false, from: [] } });
const inChannel = (from = 'flag:channelId'): Target => ({ kind: TEAM, required: true, from: ['flag:teamId'], secondary: { kind: CHANNEL, required: true, from: [from] } });

const M365_SEEDS: CommandSeed[] = [
  cli('m365', 'teams team list', 'read', 'low', 'List the teams the signed-in user is a direct member of (needs --joined).', noTarget, [
    ...mCommon,
    f('--joined', 'bool', { short: '-j', required: true }),
    f('--associated', 'bool', { short: '-a', forbidden: 'Includes teams reached only through shared channels; give --joined.' }),
    f('--userId', 'string', { forbidden: "Another user's teams." }),
    f('--userName', 'string', { forbidden: "Another user's teams." }),
  ], { seen_days: 3 }),
  cli('m365', 'teams team get', 'read', 'low', 'Show one team by id.', inTeam('flag:id'), [
    ...mCommon,
    f('--id', 'string', { short: '-i', format: 'guid', target: TEAM }),
    f('--name', 'string', { short: '-n', forbidden: 'A team name is not unique; give --id.' }),
  ], { seen_days: 3 }),
  cli('m365', 'teams team app list', 'read', 'low', 'List the apps installed in one team.', inTeam(), [
    ...mCommon,
    teamId('-i'),
    f('--teamName', 'string', { short: '-n', forbidden: 'A team name is not unique; give --teamId.' }),
  ], { seen_days: 3 }),
  cli('m365', 'teams user list', 'read', 'low', 'List the members of one team.', inTeam(), [
    ...mCommon,
    teamId('-i'),
    f('--role', 'enum', { short: '-r', values: ['Owner', 'Member', 'Guest'] }),
  ], { seen_days: 3 }),
  cli('m365', 'teams channel list', 'read', 'low', 'List the channels of one team.', inTeam(), [
    ...mCommon, mf.team_name,
    teamId('-i'),
    f('--type', 'enum', { values: ['standard', 'private', 'shared'] }),
  ], { seen_days: 3 }),
  cli('m365', 'teams channel get', 'read', 'low', 'Show one channel of one team by id.', inChannel('flag:id'), [
    ...mCommon, mf.team_name,
    teamId(),
    f('--id', 'string', { short: '-i', format: 'teams-channel-id', target: CHANNEL }),
    f('--name', 'string', { forbidden: 'A channel name is not unique; give --id.' }),
    f('--primary', 'bool', { forbidden: 'Picks the General channel whatever --id says; give its --id.' }),
  ], { seen_days: 3 }),
  cli('m365', 'teams channel member list', 'read', 'low', 'List the members of one channel.', inChannel(), [
    ...mCommon, mf.team_name, mf.channel_name,
    teamId('-i'),
    channelId('-c'),
    f('--role', 'enum', { short: '-r', values: ['owner', 'member', 'guest'] }),
  ], { seen_days: 3 }),
  cli('m365', 'teams message list', 'read', 'medium', 'List the messages of one channel since a date (needs --since).', inChannel(), [
    ...mCommon,
    teamId('-i'),
    channelId('-c'),
    f('--since', 'date', { short: '-s', required: true }),
  ], { seen_days: 3 }),
  cli('m365', 'teams message get', 'read', 'medium', 'Show one message of one channel by id.', inChannel(), [
    ...mCommon,
    teamId('-t'),
    channelId('-c'),
    f('--id', 'int', { short: '-i', min: 1 }),
  ], { seen_days: 3 }),
  cli('m365', 'teams message reply list', 'read', 'medium', 'List the replies to one message of one channel.', inChannel(), [
    ...mCommon,
    teamId('-i'),
    channelId('-c'),
    f('--messageId', 'int', { short: '-m', min: 1 }),
  ], { seen_days: 3 }),
  cli('m365', 'teams tab list', 'read', 'low', 'List the tabs of one channel.', inChannel(), [...mCommon, teamId('-i'), channelId('-c')], { seen_days: 3 }),
  cli('m365', 'teams tab get', 'read', 'low', 'Show one tab of one channel by id.', inChannel(), [
    ...mCommon, mf.team_name, mf.channel_name,
    teamId(),
    channelId(),
    f('--id', 'string', { short: '-i', format: 'guid' }),
    f('--name', 'string', { short: '-n', forbidden: 'A tab name is not unique; give --id.' }),
  ], { seen_days: 3 }),
  cli('m365', 'teams funsettings list', 'read', 'low', "Show one team's fun settings.", inTeam(), [...mCommon, teamId('-i')], { seen_days: 3 }),
  cli('m365', 'teams guestsettings list', 'read', 'low', "Show one team's guest settings.", inTeam(), [...mCommon, teamId('-i')], { seen_days: 3 }),
  cli('m365', 'teams membersettings list', 'read', 'low', "Show one team's member settings.", inTeam(), [...mCommon, teamId('-i')], { seen_days: 3 }),
  cli('m365', 'teams messagingsettings list', 'read', 'low', "Show one team's messaging settings.", inTeam(), [...mCommon, teamId('-i')], { seen_days: 3 }),
];

export const COMMAND_SEEDS: CommandSeed[] = [
  // ---- glab: from packs/glab/grammar/1.x.yaml -------------------------------
  {
    pack_id: 'glab',
    path: 'mr list',
    operation: 'read',
    risk: 'low',
    description: 'List merge requests in a project or group.',
    target: { kind: 'repository', required: true, from: ['flag:repo', 'flag:group', 'hint:git_remote'] },
    schema: {
      arguments: [],
      flags: [
        glab.repo,
        glab.group,
        glab.output,
        glab.jq,
        glab.page,
        glab.per_page,
        f('--all', 'bool', { short: '-A' }),
        f('--assignee', 'string', { short: '-a', repeatable: true }),
        f('--author', 'string'),
        f('--closed', 'bool', { short: '-c' }),
        f('--created-after', 'date'),
        f('--created-before', 'date'),
        f('--deployed-after', 'date'),
        f('--deployed-before', 'date'),
        f('--draft', 'bool', { short: '-d' }),
        f('--environment', 'string'),
        f('--label', 'string', { short: '-l', repeatable: true }),
        f('--merged', 'bool', { short: '-M' }),
        f('--milestone', 'string', { short: '-m' }),
        f('--not-draft', 'bool'),
        f('--not-label', 'string', { repeatable: true }),
        f('--order', 'enum', {
          short: '-o',
          values: ['created_at', 'updated_at', 'merged_at', 'title', 'priority', 'label_priority', 'milestone_due', 'popularity'],
        }),
        f('--reviewer', 'string', { short: '-r', repeatable: true }),
        f('--search', 'string', { max_length: 200 }),
        f('--sort', 'enum', { short: '-S', values: ['asc', 'desc'] }),
        f('--source-branch', 'string', { short: '-s' }),
        f('--target-branch', 'string', { short: '-t' }),
      ],
    },
    review_state: 'reviewed',
    cache_seconds: 30,
    seen_days: 12,
    changed_days: 12,
  },
  {
    pack_id: 'glab',
    path: 'mr view',
    operation: 'read',
    risk: 'medium',
    description: 'Show one merge request, optionally with its comments.',
    target: { kind: 'repository', required: true, from: ['flag:repo', 'hint:git_remote'] },
    schema: {
      arguments: [arg('id_or_branch', 'string', false, { default_from: 'hint:git_branch' })],
      flags: [
        glab.repo,
        glab.output,
        glab.jq,
        glab.page,
        glab.per_page,
        f('--comments', 'bool', { short: '-c' }),
        f('--resolved', 'bool'),
        f('--unresolved', 'bool'),
        f('--system-logs', 'bool', { short: '-s' }),
        f('--web', 'bool', { short: '-w', forbidden: 'Opens a browser.' }),
      ],
    },
    review_state: 'reviewed',
    seen_days: 12,
    changed_days: 12,
  },
  {
    pack_id: 'glab',
    path: 'ci status',
    operation: 'read',
    risk: 'low',
    description: 'Show the status of the latest pipeline on a branch.',
    target: { kind: 'repository', required: true, from: ['flag:repo', 'hint:git_remote'] },
    schema: {
      arguments: [],
      flags: [
        glab.repo,
        glab.output,
        glab.jq,
        f('--branch', 'string', { short: '-b', default_from: 'hint:git_branch' }),
        f('--compact', 'bool', { short: '-c' }),
        f('--live', 'bool', { short: '-l', forbidden: 'Runs until the pipeline ends.' }),
        f('--wait', 'bool', { short: '-w', forbidden: 'Runs until the pipeline ends.' }),
      ],
    },
    review_state: 'changed',
    seen_days: 12,
    changed_days: 1,
  },
  {
    pack_id: 'glab',
    path: 'repo view',
    operation: 'read',
    risk: 'medium',
    description: "Show a project's description and README.",
    target: { kind: 'repository', required: true, from: ['argument:repository', 'hint:git_remote'] },
    schema: {
      arguments: [arg('repository', 'string', false, { format: 'project-path', target: 'repository' })],
      flags: [
        glab.output,
        glab.jq,
        f('--branch', 'string', { short: '-b' }),
        f('--web', 'bool', { short: '-w', forbidden: 'Opens a browser.' }),
      ],
    },
    review_state: 'new',
    seen_days: 2,
    changed_days: 2,
  },

  // ---- gh (invented, generic) ------------------------------------------------
  {
    pack_id: 'gh',
    path: 'pr list',
    operation: 'read',
    risk: 'low',
    description: 'List pull requests in a repository.',
    target: { kind: 'repository', required: true, from: ['flag:repo', 'hint:git_remote'] },
    schema: {
      arguments: [],
      flags: [
        f('--repo', 'string', { short: '-R', format: 'owner/repo', target: 'repository' }),
        f('--state', 'enum', { short: '-s', values: ['open', 'closed', 'merged', 'all'] }),
        f('--author', 'string', { short: '-A' }),
        f('--label', 'string', { short: '-l', repeatable: true }),
        limit(100),
        json,
        f('--web', 'bool', { short: '-w', forbidden: 'Opens a browser.' }),
      ],
    },
    review_state: 'reviewed',
    seen_days: 9,
    changed_days: 9,
  },
  {
    pack_id: 'gh',
    path: 'pr view',
    operation: 'read',
    risk: 'medium',
    description: 'Show one pull request and, optionally, its comments.',
    target: { kind: 'repository', required: true, from: ['flag:repo', 'hint:git_remote'] },
    schema: {
      arguments: [arg('number', 'int', true)],
      flags: [
        f('--repo', 'string', { short: '-R', format: 'owner/repo', target: 'repository' }),
        f('--comments', 'bool', { short: '-c' }),
        json,
      ],
    },
    review_state: 'reviewed',
    seen_days: 9,
    changed_days: 9,
  },
  {
    pack_id: 'gh',
    path: 'run list',
    operation: 'read',
    risk: 'low',
    description: 'List recent workflow runs.',
    target: { kind: 'repository', required: true, from: ['flag:repo', 'hint:git_remote'] },
    schema: {
      arguments: [],
      flags: [
        f('--repo', 'string', { short: '-R', format: 'owner/repo', target: 'repository' }),
        f('--branch', 'string', { short: '-b' }),
        f('--status', 'enum', { short: '-s', values: ['queued', 'in_progress', 'completed', 'failure', 'success'] }),
        limit(50),
        json,
      ],
    },
    review_state: 'reviewed',
    seen_days: 9,
    changed_days: 9,
  },
  {
    pack_id: 'gh',
    path: 'repo view',
    operation: 'read',
    risk: 'medium',
    description: "Show a repository's description and README.",
    target: { kind: 'repository', required: true, from: ['argument:repository', 'hint:git_remote'] },
    schema: {
      arguments: [arg('repository', 'string', false, { format: 'owner/repo', target: 'repository' })],
      flags: [json, f('--web', 'bool', { short: '-w', forbidden: 'Opens a browser.' })],
    },
    review_state: 'new',
    seen_days: 1,
    changed_days: 1,
  },
  {
    pack_id: 'gh',
    path: 'pr create',
    operation: 'write',
    risk: 'high',
    description: 'Open a pull request from a branch.',
    target: { kind: 'repository', required: true, from: ['flag:repo', 'hint:git_remote'] },
    schema: {
      arguments: [],
      flags: [
        f('--repo', 'string', { short: '-R', format: 'owner/repo', target: 'repository' }),
        f('--title', 'string', { short: '-t', max_length: 200 }),
        f('--body', 'string', { short: '-b', max_length: 20000 }),
        f('--base', 'string', { short: '-B' }),
        f('--head', 'string', { short: '-H' }),
        f('--draft', 'bool', { short: '-d' }),
      ],
    },
    review_state: 'reviewed',
    seen_days: 9,
    changed_days: 9,
  },
  {
    pack_id: 'gh',
    path: 'pr merge',
    operation: 'write',
    risk: 'critical',
    description: 'Merge a pull request.',
    target: { kind: 'repository', required: true, from: ['flag:repo', 'hint:git_remote'] },
    schema: {
      arguments: [arg('number', 'int', true)],
      flags: [
        f('--repo', 'string', { short: '-R', format: 'owner/repo', target: 'repository' }),
        f('--squash', 'bool', { short: '-s' }),
        f('--delete-branch', 'bool', { short: '-d' }),
        f('--admin', 'bool', { forbidden: 'Bypasses branch protection.' }),
      ],
    },
    review_state: 'reviewed',
    seen_days: 9,
    changed_days: 9,
  },

  // ---- sf (invented, generic) ------------------------------------------------
  {
    pack_id: 'sf',
    path: 'org list',
    operation: 'read',
    risk: 'low',
    description: 'List the orgs this connection is signed in to.',
    target: { kind: null, required: false, from: [] },
    schema: { arguments: [], flags: [json, f('--all', 'bool')] },
    review_state: 'reviewed',
    cache_seconds: 300,
    seen_days: 14,
    changed_days: 14,
  },
  {
    pack_id: 'sf',
    path: 'org display',
    operation: 'read',
    risk: 'high',
    description: 'Show details of an org, including its access token.',
    target: { kind: 'org', required: true, from: ['flag:target-org', 'scope:selected_org'] },
    schema: {
      arguments: [],
      flags: [
        f('--target-org', 'string', { short: '-o', target: 'org', gateway_only: true }),
        json,
        f('--verbose', 'bool', { forbidden: 'Prints the SFDX auth URL.' }),
      ],
    },
    review_state: 'reviewed',
    exposes_credentials: true,
    seen_days: 14,
    changed_days: 14,
  },
  {
    pack_id: 'sf',
    path: 'data query',
    operation: 'read',
    risk: 'high',
    description: 'Run a SOQL query. Free-form: any query the login may run.',
    target: { kind: 'org', required: true, from: ['flag:target-org', 'scope:selected_org'] },
    free_form: true,
    schema: {
      arguments: [],
      flags: [
        f('--query', 'string', { short: '-q', max_length: 4000, free_form: true }),
        f('--target-org', 'string', { short: '-o', target: 'org', gateway_only: true }),
        f('--result-format', 'enum', { short: '-r', values: ['human', 'csv', 'json'] }),
        f('--use-tooling-api', 'bool', { short: '-t' }),
        f('--all-rows', 'bool', { forbidden: 'Includes deleted and archived records.' }),
        f('--file', 'string', { short: '-f', forbidden: 'Reads the query from a local file.' }),
      ],
    },
    review_state: 'changed',
    seen_days: 14,
    changed_days: 3,
  },
  {
    pack_id: 'sf',
    path: 'sobject describe',
    operation: 'read',
    risk: 'low',
    description: "Describe an object's fields and relationships.",
    target: { kind: 'org', required: true, from: ['flag:target-org', 'scope:selected_org'] },
    schema: {
      arguments: [],
      flags: [
        f('--sobject', 'string', { short: '-s', max_length: 80 }),
        f('--target-org', 'string', { short: '-o', target: 'org', gateway_only: true }),
        json,
      ],
    },
    review_state: 'reviewed',
    cache_seconds: 600,
    seen_days: 14,
    changed_days: 14,
  },
  {
    pack_id: 'sf',
    path: 'apex run',
    operation: 'execute',
    risk: 'critical',
    description: 'Run anonymous Apex in an org.',
    target: { kind: 'org', required: true, from: ['flag:target-org', 'scope:selected_org'] },
    schema: {
      arguments: [],
      flags: [
        f('--file', 'string', { short: '-f' }),
        f('--target-org', 'string', { short: '-o', target: 'org', gateway_only: true }),
        json,
      ],
    },
    review_state: 'reviewed',
    needs_local_files: true,
    seen_days: 14,
    changed_days: 14,
  },
  {
    pack_id: 'sf',
    path: 'project deploy start',
    operation: 'deploy',
    risk: 'critical',
    description: 'Deploy metadata from the local project to an org.',
    target: { kind: 'org', required: true, from: ['flag:target-org', 'scope:selected_org'] },
    schema: {
      arguments: [],
      flags: [
        f('--source-dir', 'string', { short: '-d', repeatable: true }),
        f('--target-org', 'string', { short: '-o', target: 'org', gateway_only: true }),
        f('--test-level', 'enum', { short: '-l', values: ['NoTestRun', 'RunSpecifiedTests', 'RunLocalTests', 'RunAllTestsInOrg'] }),
        f('--dry-run', 'bool'),
        f('--wait', 'duration', { short: '-w', max: 60 }),
      ],
    },
    review_state: 'new',
    needs_local_files: true,
    seen_days: 3,
    changed_days: 3,
  },

  // ---- twg: from packs/twg/grammar/1.x.yaml (abridged) ------------------------
  // The site is every command's target; each command also says which project or space
  // inside it it acts in (D56), and from: [] when it can never name one.
  {
    pack_id: 'twg',
    path: 'jira workitem get',
    operation: 'read',
    risk: 'medium',
    description: 'Show one Jira work item (issue) by key or number.',
    target: { kind: 'site', required: true, from: ['flag:site'], secondary: { kind: 'project', required: false, from: ['argument:id'] } },
    schema: {
      arguments: [arg('id', 'string', true, { format: 'jira-issue', target: 'project' })],
      flags: [
        twg.site,
        twg.output,
        f('--fields', 'string', { max_length: 1000 }),
        f('--comments', 'bool'),
        f('--full', 'bool'),
        twg.output_file,
        f('--key', 'string', { forbidden: 'Give one issue key as the argument.' }),
      ],
    },
    review_state: 'reviewed',
    seen_days: 10,
    changed_days: 1,
  },
  {
    pack_id: 'twg',
    path: 'jira workitem search',
    operation: 'read',
    risk: 'medium',
    description: 'Search Jira work items by text, most recently updated first.',
    target: { kind: 'site', required: true, from: ['flag:site'], secondary: { kind: 'project', required: false, from: [] } },
    schema: {
      arguments: [arg('text', 'string', true, { max_length: 500 })],
      flags: [twg.site, twg.output, f('--limit', 'int', { min: 1, max: 100 }), twg.output_file],
    },
    review_state: 'reviewed',
    seen_days: 10,
    changed_days: 1,
  },
  {
    pack_id: 'twg',
    path: 'jira workitem query',
    operation: 'read',
    risk: 'high',
    description: 'Run a JQL query. Free-form: any query the login may run.',
    target: { kind: 'site', required: true, from: ['flag:site'], secondary: { kind: 'project', required: false, from: [] } },
    free_form: true,
    schema: {
      arguments: [arg('jql', 'string', true, { max_length: 4000, free_form: true })],
      flags: [
        twg.site,
        twg.output,
        f('--limit', 'int', { min: 1, max: 100 }),
        f('--jql', 'string', { forbidden: 'Give the JQL as the argument.' }),
        f('--cloud-id', 'string', { forbidden: 'Names another site; the site is the target and comes from --site.' }),
        twg.output_file,
      ],
    },
    review_state: 'reviewed',
    seen_days: 2,
    changed_days: 1,
  },
  {
    pack_id: 'twg',
    path: 'confluence content get',
    operation: 'read',
    risk: 'medium',
    description: 'Show one Confluence page or other content by id.',
    target: { kind: 'site', required: true, from: ['flag:site'], secondary: { kind: 'space', required: false, from: [] } },
    schema: {
      arguments: [arg('id', 'string', true, { format: 'confluence-id' })],
      flags: [
        twg.site,
        twg.output,
        f('--detail', 'enum', { values: ['summary', 'ai_summary', 'full'] }),
        f('--access-link', 'string', { forbidden: 'A full link could name another site.' }),
        twg.output_file,
      ],
    },
    review_state: 'reviewed',
    seen_days: 10,
    changed_days: 1,
  },
  {
    pack_id: 'twg',
    path: 'confluence content list',
    operation: 'read',
    risk: 'low',
    description: 'List the content of one Confluence space.',
    target: { kind: 'site', required: true, from: ['flag:site'], secondary: { kind: 'space', required: true, from: ['flag:space'] } },
    schema: {
      arguments: [],
      flags: [
        twg.site,
        twg.output,
        f('--space', 'string', { format: 'confluence-space', target: 'space' }),
        f('--content-type', 'enum', { values: ['page', 'blogpost', 'whiteboard', 'folder'] }),
        f('--limit', 'int', { min: 1, max: 250 }),
        twg.output_file,
      ],
    },
    review_state: 'reviewed',
    seen_days: 10,
    changed_days: 1,
  },
  {
    pack_id: 'twg',
    path: 'confluence search query',
    operation: 'read',
    risk: 'high',
    description: 'Run a CQL search. Free-form: any query the login may run.',
    target: { kind: 'site', required: true, from: ['flag:site'], secondary: { kind: 'space', required: false, from: [] } },
    free_form: true,
    schema: {
      arguments: [arg('cql', 'string', true, { max_length: 4000, free_form: true })],
      flags: [twg.site, twg.output, f('--limit', 'int', { min: 1, max: 250 }), f('--cql', 'string', { forbidden: 'Give the CQL as the argument.' }), twg.output_file],
    },
    review_state: 'reviewed',
    seen_days: 2,
    changed_days: 1,
  },
  {
    pack_id: 'twg',
    path: 'confluence search text',
    operation: 'read',
    risk: 'medium',
    description: 'Search Confluence pages and blog posts by text.',
    target: { kind: 'site', required: true, from: ['flag:site'], secondary: { kind: 'space', required: false, from: [] } },
    schema: {
      arguments: [arg('text', 'string', true, { max_length: 500 })],
      flags: [twg.site, twg.output, f('--limit', 'int', { min: 1, max: 250 }), twg.output_file],
    },
    review_state: 'reviewed',
    seen_days: 10,
    changed_days: 1,
  },

  // ---- gcx: from packs/gcx/grammar/1.x.yaml -------------------
  ...GCX_SEEDS,

  // ---- paperback: an invented lending library's MCP server (an MCP pack) -------
  // Shared flags come first (`use`), then the command's own, as the core lists them.
  {
    pack_id: 'paperback',
    path: 'list-shelves',
    operation: 'read',
    risk: 'low',
    description: 'List the shelves of the library with their ids, optionally by name. Lists every shelf, whatever the project whitelist holds.',
    target: { kind: null, required: false, from: [] },
    schema: { tool: 'list_shelves', arguments: [], flags: [f('--name', 'string', { max_length: 200 })] },
    review_state: 'reviewed',
    seen_days: 3,
    changed_days: 3,
  },
  {
    pack_id: 'paperback',
    path: 'list-books',
    operation: 'read',
    risk: 'low',
    description: 'List the books on one shelf, optionally of one genre.',
    target: { kind: 'project', required: true, from: ['flag:project'] },
    schema: {
      tool: 'list_books',
      arguments: [],
      // --genre is a filter here, not a second target (D59).
      flags: [paperback.project, paperback.limit, f('--genre', 'string', { property: 'genre', format: 'genre-code' }), f('--available', 'bool')],
    },
    review_state: 'reviewed',
    seen_days: 3,
    changed_days: 3,
  },
  {
    pack_id: 'paperback',
    path: 'get-book',
    operation: 'read',
    risk: 'low',
    description: 'Show one book on one shelf, by its ISBN.',
    target: { kind: 'project', required: true, from: ['flag:project'] },
    schema: { tool: 'get_book', arguments: [], flags: [paperback.project, f('--isbn', 'string', { property: 'isbn', max_length: 17 })] },
    review_state: 'new',
    seen_days: 3,
    changed_days: 3,
  },
  {
    pack_id: 'paperback',
    path: 'list-authors',
    operation: 'read',
    risk: 'low',
    description: 'List the authors the library holds books by.',
    target: { kind: null, required: false, from: [] },
    schema: { tool: 'list_authors', arguments: [], flags: [paperback.limit] },
    review_state: 'reviewed',
    seen_days: 3,
    changed_days: 3,
  },
  {
    pack_id: 'paperback',
    path: 'get-feed-token',
    operation: 'read',
    risk: 'high',
    description: "Show the private feed address of one shelf, with its access token.",
    target: { kind: 'project', required: true, from: ['flag:project'] },
    schema: { tool: 'get_feed_token', arguments: [], flags: [paperback.project] },
    exposes_credentials: true,
    review_state: 'reviewed',
    seen_days: 3,
    changed_days: 3,
  },

  // ---- forecast: an invented weather service's MCP server (an MCP pack) -------
  {
    pack_id: 'forecast',
    path: 'get-forecast',
    operation: 'read',
    risk: 'medium',
    description: 'Get the forecast for one station, for one to seven days.',
    target: { kind: STATION_KIND, required: true, from: ['flag:station'] },
    schema: {
      tool: 'get_forecast',
      arguments: [],
      flags: [
        wx.station,
        wx.subscribe,
        f('--extras', 'json', { json_schema: { type: 'object' }, free_form: true }),
        f('--units', 'string', { max_length: 10 }),
        f('--days', 'int', { min: 1, max: 7 }),
        wx.cache_folder,
      ],
    },
    free_form: true,
    review_state: 'reviewed',
    seen_days: 3,
    changed_days: 3,
  },
  {
    pack_id: 'forecast',
    path: 'list-stations',
    operation: 'read',
    risk: 'low',
    description: 'List the weather stations the service reports for.',
    target: { kind: null, required: false, from: [] },
    schema: { tool: 'list_stations', arguments: [], flags: [] },
    review_state: 'changed',
    seen_days: 3,
    changed_days: 1,
  },
  // ---- dataview via an MCP server (invented, generic) --------------------------
  {
    pack_id: 'dataview',
    path: 'list_reports',
    operation: 'read',
    risk: 'low',
    description: 'List the reports this connection may run.',
    target: { kind: null, required: false, from: [] },
    schema: { arguments: [], flags: [f('--folder', 'string', { max_length: 200 })] },
    review_state: 'reviewed',
    seen_days: 5,
    changed_days: 5,
  },
  {
    pack_id: 'dataview',
    path: 'run_report',
    operation: 'read',
    risk: 'medium',
    description: 'Run one report with its parameters.',
    target: { kind: null, required: false, from: [] },
    schema: {
      arguments: [],
      flags: [f('--report', 'string', { max_length: 200 }), f('--param', 'string', { max_length: 500 })],
    },
    review_state: 'new',
    seen_days: 5,
    changed_days: 5,
  },

  // ---- m365: from packs/m365/grammar/12.x.yaml ---------------
  ...M365_SEEDS,

  // ---- rd: from packs/rd/grammar/2.x.yaml ---------------------
  ...RD_SEEDS,

  // ---- testdesk via an MCP server, proposed (invented, generic) ----------------
  {
    pack_id: 'testdesk',
    path: 'list_plans',
    operation: 'read',
    risk: 'low',
    description: 'List Testdesk plans.',
    target: { kind: null, required: false, from: [] },
    schema: { arguments: [], flags: [] },
    review_state: 'new',
    seen_days: 1,
    changed_days: 1,
  },
  {
    pack_id: 'testdesk',
    path: 'list_runs',
    operation: 'read',
    risk: 'low',
    description: 'List test runs in a project.',
    target: { kind: 'project', required: true, from: ['flag:projectId'] },
    schema: { arguments: [], flags: [f('--projectId', 'int', { target: 'project' }), f('--limit', 'int', { min: 1, max: 100 })] },
    review_state: 'new',
    seen_days: 1,
    changed_days: 1,
  },
  {
    pack_id: 'testdesk',
    path: 'create_run',
    operation: 'write',
    risk: 'high',
    description: 'Create a test run.',
    target: { kind: 'project', required: true, from: ['flag:projectId'] },
    schema: { arguments: [], flags: [f('--projectId', 'int', { target: 'project' }), f('--name', 'string', { max_length: 200 })] },
    review_state: 'new',
    seen_days: 1,
    changed_days: 1,
  },

  // ---- glab's first write (D146/D149), as packs/glab/grammar/1.x.yaml ----
  {
    pack_id: 'glab',
    path: 'mr create',
    operation: 'write',
    risk: 'high',
    description: 'Open a merge request in a permitted project from a branch already pushed to it (a write).',
    target: { kind: 'repository', required: true, from: ['flag:repo'] },
    schema: {
      arguments: [],
      flags: [
        f('--repo', 'string', { short: '-R', format: 'project-path-write', target: 'repository' }),
        f('--title', 'string', { short: '-t', required: true, max_length: 255 }),
        f('--description', 'string', { short: '-d', content: { max_bytes: 8192, refused_line_start: ['/'], refused_values: ['-'] } }),
        f('--source-branch', 'string', { short: '-s', required: true, format: 'git-ref' }),
        f('--draft', 'bool'),
      ],
    },
    review_state: 'reviewed',
    seen_days: 2,
    changed_days: 2,
  },
];

export type { Command };
