// The contract's stable error codes, said in plain words for people. The server's own
// message is shown only for a code not listed here.

import { ApiError } from './client';

const PLAIN: Record<string, string> = {
  // general
  unauthenticated: 'You are signed out. Run tg ui in a terminal to sign in again.',
  forbidden: 'Your role does not allow this. Ask an administrator of this tenant, or a platform administrator.',
  not_found: 'That no longer exists. Reload the page to see the current state.',
  tenant_not_found: 'That tenant does not exist, or you are not a member of it.',
  invalid_body: 'The gateway could not read the request. Reload the page and try again.',
  invalid_parameter: 'The gateway refused a value in the request. Reload the page and try again.',
  invalid_cursor: 'The list moved on since this page was loaded. Start again from the first page.',
  reason_required: 'Give a reason of at least 8 characters. It is kept in the audit log.',
  invalid_reason: 'The note can be at most 500 characters, on one line, without tabs or other control characters.',
  missing_field: 'A required field is empty.',
  invalid_field: 'One of the fields cannot be changed.',
  no_change: 'Nothing would change: it is already so.',
  internal: 'The gateway failed. See core.log with the trace id.',
  // sign-in (waiting for the contract)
  invalid_code: 'This sign-in link has already been used or has expired. Run tg ui again for a new one.',
  too_many_attempts: 'Too many sign-in attempts in the last minute. Wait a minute, then run tg ui again.',
  token_not_accepted: 'The sign-in request was refused because it carried a token. Run tg ui again.',
  // catalog
  operation_not_available:
    'This command cannot be enabled:',
  review_required: 'This command is new or has changed since it was last reviewed. A platform administrator must mark it reviewed before it can be enabled.',
  command_removed: 'This command is no longer in the grammar, so it cannot be enabled or reviewed.',
  command_not_found: 'That command is not in the catalog any more. Reload the page.',
  already_reviewed: 'Someone has already marked this command reviewed.',
  // people
  already_member: 'That person is already a member of this tenant.',
  member_not_found: 'That person is not a member of this tenant any more.',
  last_admin: 'This is the tenant’s last administrator. Make someone else an administrator first.',
  invalid_role: 'Choose member or administrator.',
  invalid_external_id: 'The login name is not valid. Use the person’s operating-system or directory login.',
  invalid_display_name: 'The display name is not valid (1 to 128 characters).',
  display_name_required: 'This person is new to the gateway: give a display name as well.',
  // names
  name_taken: 'That name is already taken. Choose another.',
  invalid_name: 'The name is not valid. Use letters, digits, dots, dashes and underscores, starting with a letter or digit.',
  invalid_description: 'The description was refused:',
  // environments (D81 to D83). Where the server says which environment, how many of each kind
  // use it and in which tenants, it follows the plain words (WITH_DETAIL).
  invalid_label: 'The label was refused:',
  label_taken: 'Another active environment already has that label (labels are unique, case aside):',
  invalid_position: 'That place is outside the list:',
  unchanged: 'Nothing was changed: it is already so.',
  environment_retired: 'That environment is retired, and a retired environment is never changed or used again:',
  environment_not_found: 'That environment no longer exists. Reload the page.',
  environment_in_use: 'The environment is still in use, so it was not retired. Disable or move what uses it first:',
  platform_admin_required: 'Only a platform administrator may create environments:',
  // connections
  // The server's message follows (WITH_DETAIL): which connection, and, for a pack whose host is
  // a target (one connection per host in an environment), on which host.
  connection_exists: 'An active connection is in the way. Disable it first, or edit it:',
  invalid_settings: 'The connection settings were refused:',
  connection_not_found: 'That connection no longer exists. Reload the page.',
  already_disabled: 'It is already disabled.',
  invalid_upstream: 'Give a host name, with an optional port, and no https:// or path. For example gitlab.example.test.',
  unknown_pack: 'The gateway has no integration with that name.',
  environment_not_applicable: 'This integration’s targets have no environments, so leave the environment empty.',
  unknown_environment: 'That environment does not exist here:',
  backend_version_required:
    'No backend version is installed: the gateway has no host copy of it, and the tool store has no installed version its grammar accepts. A platform administrator installs one with tg tools sync.',
  unknown_backend_version: 'That backend version is not known for this integration.',
  backend_version_not_installed: 'That backend version is not installed yet. Choose an installed one.',
  // The server's message names both versions by id and origin (WITH_DETAIL).
  ambiguous_backend_version:
    'That version number is installed twice, once on the host and once in the tool store, so the gateway cannot tell which one is meant. Choose the version from the list, which names where each one comes from.',
  // the tool store. For lock_file_invalid the Tool store screen shows the server's
  // message, which names each mistake's line, in a block of its own.
  no_lock_file:
    'This gateway has no lock file: config.yaml names none (tools.lock_file), so there is nothing to list or install. Add one in a reviewed change to the repository and restart the core.',
  lock_file_invalid: 'The lock file has mistakes, so the gateway refused it whole and installed nothing. Fix them in a reviewed change to the repository.',
  // The core runs on a platform no lock file can name.
  platform_not_supported:
    'The core runs on a platform the tool store does not install for (only windows-amd64 and linux-amd64), so there is nothing to list or install here.',
  sync_in_progress: 'Another sync of the tool store is running, from this screen or from tg tools sync in a terminal. Try again when it has finished.',
  invalid_status: 'The status must be active or disabled.',
  // credential references. The server's message never quotes a secret; where it says
  // which connection, file or variable, it follows the plain words (WITH_DETAIL).
  credential_shared: 'Each connection has its own credential reference, and another connection already uses this one. Create a new reference for this connection.',
  credential_in_use: 'An active connection still uses this reference. Give that connection another reference, or disable it, first.',
  credential_removed: 'That credential reference was removed and can never be used again. Create a new one.',
  credential_not_found: 'That credential reference does not exist in this tenant. Reload the page.',
  unknown_credential: 'This tenant has no such credential reference. Reload the page.',
  credential_not_applicable: 'This integration cannot use that credential reference:',
  credential_required: 'This integration needs secrets from a credential reference. Choose one, or create one on the Credentials screen first.',
  invalid_provider: 'Choose the Windows Credential Manager or an env file.',
  invalid_variables: 'The variable names were refused:',
  invalid_file: 'The gateway refused the env file:',
  provider_has_no_store: 'Only a Windows Credential Manager reference keeps its secrets in the gateway’s store. An env file reference reads them from its file: change the file instead.',
  invalid_secret: 'The gateway refused the secret:',
  unknown_variable: 'That reference does not supply this variable:',
  store_failed: 'The Windows Credential Manager refused the change. The gateway recorded the attempt.',
  store_unavailable: 'This core has no credential store (the Windows Credential Manager is used on Windows only). Use an env file reference instead.',
  // the person-entered expiry on the secret route (D72)
  invalid_expiry: 'The expiry date must be a day after today, at most ten years ahead.',
  provider_not_available: 'This core cannot write that reference’s secrets: its store belongs to the other mode (the Windows Credential Manager to a local core, the volume store to a core in a container).',
  // guided onboarding. Where the server's message says which pack, host,
  // reference or environment, it follows the plain words (WITH_DETAIL).
  no_onboarding: 'This integration has no guided set-up. Add its connection on the Integrations screen instead.',
  onboarding_unavailable: 'This integration cannot be set up on this gateway:',
  environment_required: 'Choose an environment: this integration’s allow rule and whitelist are per environment.',
  host_differs: 'The connection is already on another host, and onboarding never moves a connection (its secret and whitelist would go with it).',
  choice_differs: 'The connection already has a credential reference of another kind, and onboarding does not replace it.',
  invalid_choice: 'Choose one of the credential sets the plan offers.',
  invalid_reads: 'Only the integration’s default reads can be enabled here:',
  too_many_targets: 'At most 100 whitelist picks at once.',
  variables_required: 'Give the instance name for the credential set:',
  provider_not_offered: 'This gateway does not offer that place for the secrets:',
  invalid_via: 'The gateway refused the request. Reload the page and try again.',
  invalid_target: 'That is not a valid target value.',
  not_listable: 'No read lists these: type a pattern instead.',
  not_available: 'This gateway cannot run onboarding reads.',
  nothing_to_rotate: 'This connection uses your own login on this machine, so there is no secret to replace here: sign in again with the backend’s own CLI.',
  env_file_reference: 'This connection reads its secrets from an env file: replace them in that file.',
  step_conflict: 'Something changed at the same time. Apply again.',
  needs_platform_admin: 'A platform administrator must review these reads first.',
  not_in_container: 'This integration cannot run in a core in a container. Use a local core for it.',
  // policy
  duplicate_rule: 'The current version already has exactly this rule.',
  duplicate_entry: 'The whitelist already has exactly this entry.',
  effect_reserved: 'Approval rules arrive after the MVP. Choose allow or deny.',
  invalid_effect: 'Choose allow or deny.',
  invalid_argument_constraints: 'The argument constraints cannot be stored:',
  invalid_limits: 'The limits cannot be stored:',
  not_on_deny: 'A deny rule takes no argument constraints or limits.',
  invalid_command_pattern: 'The command pattern is not valid. Use command words separated by single spaces, optionally ending in “ *”, or “*” alone.',
  invalid_version_range: 'The version range is not valid, for example >=1.115.0 <2.0.0.',
  invalid_subject: 'That subject is not allowed here. A tenant’s rule can name only the tenant itself, one of its own profiles or a current member.',
  unknown_tenant: 'No tenant has that id or name.',
  unknown_profile: 'No profile of this owner has that id or name.',
  unknown_person: 'No person has that id.',
  unknown_target_kind: 'This integration has no targets of that kind.',
  // The server's reason follows (WITH_DETAIL): which format or rule the pattern failed, such as a
  // personal space (reachable only through *) or an all-digit space key (the backend may read it as an id).
  invalid_pattern: 'The gateway refused the pattern:',
  invalid_access: 'The gateway refused the access of this entry:',
  // The parent is a twg site or an m365 team: the server's reason names which.
  invalid_parent_target: 'The gateway refused the parent target:',
  rule_not_found: 'That rule is not in the current version any more. Reload the policy.',
  entry_not_found: 'That entry is not in the current version any more. Reload the policy.',
  version_not_found: 'That version does not exist.',
  already_current: 'That version is already the current one.',
  // profiles
  profile_not_found: 'That profile does not exist, or this tenant may not use it.',
  profile_disabled: 'That profile is disabled. Choose an active one.',
  no_default_tenant: 'Choose a default tenant first.',
  // sessions and scopes
  session_expired: 'Your session has ended. Run tg ui in a terminal to sign in again.',
  session_revoked: 'Your session was revoked. Run tg ui in a terminal to sign in again.',
  scope_unusable: 'That scope has expired or was revoked.',
  scope_forbidden: 'A scope token cannot do this: only reading who it is and creating a narrower scope.',
  session_mismatch: 'Your session belongs to another tenant or profile. Reload the page.',
  wider_than_parent: 'The scope would be wider than what you may do, so nothing was created.',
  scope_tenant: 'A scope is created in its session’s tenant. Switch to that tenant first.',
  parent_unusable: 'The session or scope it would come from has expired or was revoked.',
  too_many: 'Too many commands or targets: at most 50 commands and 100 targets.',
  no_command: 'A command pattern covers no command:',
  duplicate: 'A command or target is listed twice.',
  invalid_ttl: 'The lifetime is 1 second to 7 days.',
  invalid_max_calls: 'The call budget is 1 to 1,000,000 calls.',
  too_deep: 'Scopes stand at most 8 deep.',
  scope_not_found: 'That scope does not exist, or it is not yours to see.',
  session_not_found: 'That session does not exist, or it is not yours.',
  already_revoked: 'It is already revoked.',
};

/** Codes whose own message says which part failed: it follows the plain words. */
const WITH_DETAIL = new Set([
  // Host-target routing and D140: which connection and host, which setting and values.
  'connection_exists',
  'invalid_settings',
  'wider_than_parent',
  'invalid_argument_constraints',
  'invalid_limits',
  'no_command',
  'invalid_pattern',
  'invalid_access',
  // D146: why the command cannot be enabled (the pack's writes are off, a credential in its output).
  'operation_not_available',
  'invalid_parent_target',
  // Which connection, file, variable or store entry; never a secret's value.
  'credential_shared',
  'credential_in_use',
  'credential_not_applicable',
  'credential_required',
  'invalid_variables',
  'invalid_file',
  'invalid_secret',
  'unknown_variable',
  'store_failed',
  // Which two versions, by id and origin.
  'ambiguous_backend_version',
  // Which pack, host, reference, environment, read or provider.
  'onboarding_unavailable',
  'environment_required',
  'host_differs',
  'choice_differs',
  'invalid_reads',
  'variables_required',
  'provider_not_offered',
  'invalid_target',
  'env_file_reference',
  // D83: which environment, label or place; for one in use, the counts per kind and tenants.
  'invalid_description',
  'invalid_label',
  'label_taken',
  'invalid_position',
  'environment_retired',
  'environment_in_use',
  'platform_admin_required',
  'unknown_environment',
]);

/** Plain words for a stable error code, or null for a code without a text here. */
export function plainError(code: string): string | null {
  return PLAIN[code] ?? null;
}

/** What to show a person for any thrown value. */
export function errorMessage(error: unknown): string {
  if (error instanceof ApiError) {
    const plain = plainError(error.code);
    if (plain && WITH_DETAIL.has(error.code)) return `${plain} ${error.message}`;
    return plain ?? error.message;
  }
  if (error instanceof Error) return error.message;
  return 'Something went wrong.';
}

/** The `dashboard` endpoint is not built yet; these answers mean "not there", not a failure. */
export function isNotAvailable(error: unknown): boolean {
  return (
    error instanceof ApiError &&
    (error.status === 404 || error.status === 405 || error.status === 501) &&
    error.code !== 'tenant_not_found'
  );
}
