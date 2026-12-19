// Words and small checks for the "Add connection" page (on's onboarding API). The core
// decides every step; the page only arranges and describes what it answers.

import type { OnboardingPlan, OnboardingStatus, OnboardingStepId, OnboardingStepState, OnboardingVariable, OnboardingVerify } from '../api/types';
import type { Tone } from './format';
import { isValidTarget, validateSecondaryPattern, validateTargetPattern } from './policy';

export const STEP_LABEL: Record<OnboardingStepId, string> = {
  credential: 'Credential reference',
  connection: 'Connection',
  review: 'Review of the reads',
  enable: 'Reads switched on',
  rule: 'Allow rule',
  whitelist: 'Whitelist',
  verify: 'Verify',
};

export const STEP_STATE_LABEL: Record<OnboardingStepState, string> = {
  create: 'Will be done',
  created: 'Done',
  exists: 'Already there',
  not_needed: 'Not needed',
  needs_input: 'Needs input',
  skipped: 'Skipped',
  blocked: 'Blocked',
  failed: 'Failed',
};

export const STEP_STATE_TONE: Record<OnboardingStepState, Tone> = {
  create: 'info',
  created: 'good',
  exists: 'good',
  not_needed: 'neutral',
  needs_input: 'warn',
  skipped: 'neutral',
  blocked: 'warn',
  failed: 'crit',
};

export const READ_STATE_LABEL: Record<OnboardingPlan['reads'][number]['state'], string> = {
  enabled: 'On',
  will_enable: 'Will be switched on',
  will_review: 'Will be reviewed, then switched on',
  needs_review: 'Waits for a platform administrator’s review',
  unavailable: 'Not available',
};

export const STATUS_LABEL: Record<OnboardingStatus['state'], string> = {
  not_started: 'Not set up',
  secret_missing: 'Secret not set',
  needs_review: 'Reads wait for review',
  incomplete: 'Incomplete',
  needs_targets: 'Needs a target',
  not_verified: 'Not verified',
  verify_failed: 'Verify failed',
  connected: 'Connected',
};

export const STATUS_TONE: Record<OnboardingStatus['state'], Tone> = {
  not_started: 'neutral',
  secret_missing: 'warn',
  needs_review: 'warn',
  incomplete: 'warn',
  needs_targets: 'warn',
  not_verified: 'info',
  verify_failed: 'crit',
  connected: 'good',
};

export const VERIFY_LABEL: Record<OnboardingVerify['outcome'], string> = {
  healthy: 'Healthy',
  failing: 'The backend failed',
  configuration_gap: 'Refused by the gateway',
  limited: 'Limited',
  needs_targets: 'Needs a target',
};

export const VERIFY_TONE: Record<OnboardingVerify['outcome'], Tone> = {
  healthy: 'good',
  failing: 'crit',
  configuration_gap: 'warn',
  limited: 'info',
  needs_targets: 'warn',
};

/**
 * The help link, only when it is an https address (the plan says so; the page checks again
 * before it renders a link). Anything else is shown as no link.
 */
export function safeHelpLink(link: string | null | undefined): string | null {
  if (!link) return null;
  try {
    const u = new URL(link);
    return u.protocol === 'https:' ? u.toString() : null;
  } catch {
    return null;
  }
}

/** The day `days` after today (UTC), as the date field and the secret route take it. */
export function dayAfter(days: number, now = Date.now()): string {
  return new Date(now + days * 86_400_000).toISOString().slice(0, 10);
}

/** Variables of a pattern set, for one instance name: `DEMO_<NAME>_USER` with EAST gives `DEMO_EAST_USER`. */
export function instanceVariables(patterns: string[], name: string): string[] {
  return patterns.map((p) => p.split('<NAME>').join(name));
}

/** An instance name as the variable names take it: capitals, digits and _. */
export function instanceProblem(name: string): string | null {
  if (!name) return 'Give the name, for example EAST_1.';
  if (!/^[A-Z0-9_]+$/.test(name)) return 'Capitals, digits and _ only, for example EAST_1.';
  return null;
}

/** The variables the plan asks for in the chosen set: names, and the set's patterns. */
export function chosenVariables(vars: OnboardingVariable[], choice: number | null): { names: string[]; patterns: string[]; prompts: Map<string, string> } {
  const inSet = vars.filter((v) => v.required && (v.choice === null || v.choice === choice));
  const prompts = new Map<string, string>();
  for (const v of vars) prompts.set(v.name ?? v.pattern ?? '', v.prompt);
  return {
    names: inSet.filter((v) => v.name).map((v) => v.name!),
    patterns: inSet.filter((v) => v.pattern).map((v) => v.pattern!),
    prompts,
  };
}

/**
 * The plan's optional variables by name when the pack requires none and has no credential sets
 * (D126: every credential variable is one the person may give or not, such as consul's token);
 * otherwise none, and a pack that requires a secret is asked for it as before (its optional
 * companions, such as twg's TWG_USER in docker mode, are not offered). As `tg connect` decides it.
 */
export function optionalOnly(vars: OnboardingVariable[], choices: number): string[] {
  if (choices > 0) return [];
  const out: string[] = [];
  for (const v of vars) {
    if (v.required || v.pattern) return [];
    if (v.name) out.push(v.name);
  }
  return out;
}

/** The prompt for a variable: its own, or its pattern's. */
export function promptFor(variable: string, prompts: Map<string, string>): string {
  const own = prompts.get(variable);
  if (own) return own;
  for (const [key, prompt] of prompts) {
    if (!key.includes('<NAME>')) continue;
    const [prefix = '', suffix = ''] = key.split('<NAME>');
    if (variable.length > prefix.length + suffix.length && variable.startsWith(prefix) && variable.endsWith(suffix)) return prompt;
  }
  return '';
}

/**
 * A typed whitelist pick, checked early as the core checks it (D72: no bare `*` for a primary
 * kind; the person picks or types a pattern such as `group/*`, or for kind org `*@<domain>`,
 * D150). The core stays the judge.
 */
export function pickProblem(level: 'primary' | 'secondary', pattern: string, parent: string, kind?: string): string | null {
  if (level === 'primary') {
    if (pattern === '*' || pattern === '/*') return 'A bare * is not allowed here: type an exact target, or a prefix such as group/*.';
    return validateTargetPattern(pattern, kind);
  }
  if (!parent) return 'Name the parent target as well.';
  if (!isValidTarget(parent)) return 'The parent target is not a valid target value.';
  const why = validateSecondaryPattern(pattern);
  return why ? `The pattern ${why}.` : null;
}

/**
 * Every code an onboarding step can carry (`OnboardingStep.error_code`), from api/openapi.yaml:
 * apply's own (`name_taken`, `step_conflict`, `needs_platform_admin`, and the plan's
 * `choice_differs`, `host_differs` and credential checks), and those of the admin routes each
 * step reuses: creating a reference, ConnectionInvalid, reviewing and switching on a command,
 * RuleInvalid and WhitelistInvalid. Each has plain words in api/errors.ts (onboarding.test.ts).
 */
export const STEP_ERROR_CODES: readonly string[] = [
  // apply and plan
  'name_taken', 'step_conflict', 'needs_platform_admin', 'choice_differs', 'host_differs', 'credential_not_found',
  'invalid_choice', 'variables_required', 'provider_not_offered', 'invalid_field', 'missing_field',
  // creating a reference
  'reason_required', 'invalid_provider', 'invalid_file', 'invalid_variables', 'provider_not_available', 'store_unavailable',
  // ConnectionInvalid
  'invalid_name', 'invalid_upstream', 'unknown_pack', 'environment_not_applicable', 'unknown_environment',
  'backend_version_required', 'unknown_backend_version', 'backend_version_not_installed', 'invalid_settings', 'invalid_status',
  'no_change', 'unknown_credential', 'credential_not_applicable', 'credential_required', 'not_in_container',
  'credential_removed', 'credential_shared', 'ambiguous_backend_version', 'connection_exists',
  // review and enable
  'command_not_found', 'command_removed', 'already_reviewed', 'operation_not_available', 'review_required',
  // RuleInvalid and WhitelistInvalid
  'effect_reserved', 'invalid_effect', 'invalid_argument_constraints', 'invalid_limits', 'not_on_deny', 'invalid_command_pattern',
  'invalid_version_range', 'invalid_subject', 'unknown_tenant', 'unknown_profile', 'unknown_person',
  'unknown_target_kind', 'invalid_pattern', 'invalid_parent_target',
];
