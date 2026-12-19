// Shared pieces of the "Add connection" page: the step list, the secret sending loop,
// and the reason field.

import { useId } from 'react';
import { errorMessage, plainError } from '../../api/errors';
import type { CredentialSecret, OnboardingStep } from '../../api/types';
import { Badge } from '../../components/Badge';
import { Field } from '../../components/FormDialog';
import { STEP_LABEL, STEP_STATE_LABEL, STEP_STATE_TONE } from '../../lib/onboarding';
import { withoutSecret } from './SecretFields';

export function StepList({ steps, label }: { steps: OnboardingStep[]; label: string }) {
  return (
    <ol className="connect-steps" aria-label={label}>
      {steps.map((s) => (
        <li key={s.id} data-step={s.id} data-state={s.state}>
          <span className="connect-step-name">{STEP_LABEL[s.id]}</span>
          <Badge tone={STEP_STATE_TONE[s.state]}>{STEP_STATE_LABEL[s.state]}</Badge>
          <span className="connect-step-detail small">
            {s.detail}
            {s.error_code && s.state === 'failed' && (
              <>
                {' '}
                <span className="muted">({plainError(s.error_code) ?? 'The gateway refused this step.'})</span>
              </>
            )}
          </span>
        </li>
      ))}
    </ol>
  );
}

export interface SecretOutcome {
  set: string[];
  failed: { name: string; message: string }[];
  missing: string[];
}

/**
 * Sends each value in the body of its own PUT .../secrets/{variable}, one after another, and
 * forgets it as soon as its request settles. `values` is emptied before this returns. Only
 * names and the server's words come back. `expiresAt` undefined leaves the reference's expiry as
 * it is; a date sets it; an empty string clears it (the contract's `expires_at`).
 */
export async function sendSecrets(
  setSecret: (credentialId: string, variable: string, body: CredentialSecret) => Promise<unknown>,
  credentialId: string,
  names: string[],
  values: Map<string, string>,
  reason: string,
  expiresAt: string | undefined,
): Promise<SecretOutcome> {
  const out: SecretOutcome = { set: [], failed: [], missing: [] };
  try {
    for (const name of names) {
      let value = values.get(name) ?? '';
      values.delete(name);
      if (!value) {
        out.missing.push(name);
        continue;
      }
      try {
        await setSecret(credentialId, name, { value, reason, ...(expiresAt !== undefined ? { expires_at: expiresAt } : {}) });
        out.set.push(name);
      } catch (err) {
        out.failed.push({ name, message: errorMessage(withoutSecret(err, value)) });
      } finally {
        value = '';
      }
    }
  } finally {
    values.clear();
  }
  return out;
}

export function SecretOutcomeView({ outcome }: { outcome: SecretOutcome }) {
  return (
    <div className="connect-secret-outcome" role="status">
      {outcome.set.length > 0 && (
        <p className="notice good">
          Set {outcome.set.join(', ')}. The gateway's store holds {outcome.set.length === 1 ? 'it' : 'them'}; no screen can show {outcome.set.length === 1 ? 'it' : 'them'}.
        </p>
      )}
      {outcome.failed.length > 0 && (
        <div className="notice crit" role="alert">
          <ul className="connect-plain-list">
            {outcome.failed.map((f) => (
              <li key={f.name}>
                <b>{f.name}</b>: {f.message}
              </li>
            ))}
          </ul>
        </div>
      )}
      {outcome.missing.length > 0 && <p className="notice warn">Still to set: {outcome.missing.join(', ')}.</p>}
    </div>
  );
}

export function ReasonField({ value, onChange, error }: { value: string; onChange: (v: string) => void; error: string | null }) {
  const id = useId();
  return (
    <Field label="Reason" htmlFor={id} error={error} hint="Kept in the audit log with your name and the time. At least 8 characters.">
      <textarea id={id} className="input" value={value} onChange={(e) => onChange(e.target.value)} placeholder="For example: Rundeck reads for the on-call rota" />
    </Field>
  );
}
