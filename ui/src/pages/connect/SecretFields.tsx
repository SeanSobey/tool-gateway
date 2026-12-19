// The password fields of the "Add connection" page. As SetSecretDialog: each field is
// uncontrolled, so a value never enters React state, a cache, storage or the URL. takeSecrets
// reads every field once, when the form is sent, and empties it at the same moment; the values
// then live only in the sending function's own variables until each one has gone in the body
// of its one PUT .../secrets/{variable}. A field is also emptied when it leaves the page.

import { useId, useRef, type RefObject } from 'react';
import { ApiError } from '../../api/client';
import { Field } from '../../components/FormDialog';
import { promptFor } from '../../lib/onboarding';

export type SecretInputs = RefObject<Map<string, HTMLInputElement>>;

/** Reads each named field once and empties it. Names whose field is empty are left out. */
export function takeSecrets(inputs: SecretInputs, names: string[]): Map<string, string> {
  const out = new Map<string, string>();
  for (const name of names) {
    const el = inputs.current.get(name);
    if (!el) continue;
    if (el.value) out.set(name, el.value);
    el.value = '';
  }
  return out;
}

/** Empties every field. */
export function clearSecrets(inputs: SecretInputs): void {
  for (const el of inputs.current.values()) el.value = '';
}

/** The names whose field is empty, read without keeping the values. */
export function emptySecrets(inputs: SecretInputs, names: string[]): string[] {
  // D134: a value of only spaces or tabs is no secret, as an empty one is.
  return names.filter((n) => !inputs.current.get(n)?.value.trim());
}

/** The core never quotes a secret in an error; this keeps it so if one ever did. */
export function withoutSecret(err: unknown, value: string): unknown {
  if (err instanceof ApiError && value && err.message.includes(value)) {
    return new ApiError(err.status, err.code, err.message.split(value).join('[hidden]'), err.traceId);
  }
  return err;
}

export function SecretFields({ names, prompts, inputs, where }: { names: string[]; prompts: Map<string, string>; inputs: SecretInputs; where: string }) {
  const id = useId();
  // One callback per field, kept for the field's life: React calls it with null only when the
  // field leaves the page, and the field is emptied then.
  const callbacks = useRef(new Map<string, (el: HTMLInputElement | null) => void>());
  const refFor = (name: string) => {
    let cb = callbacks.current.get(name);
    if (!cb) {
      cb = (el) => {
        const map = inputs.current;
        if (el) map.set(name, el);
        else {
          const old = map.get(name);
          if (old) old.value = '';
          map.delete(name);
        }
      };
      callbacks.current.set(name, cb);
    }
    return cb;
  };
  return (
    <div className="connect-secrets">
      {names.map((name, i) => (
        <Field
          key={name}
          label={`Value of ${name}`}
          htmlFor={`${id}-${i}`}
          hint={
            <>
              {promptFor(name, prompts) || 'The secret.'} Sent once, in one request to {where}; the field is emptied as soon as it is sent.
            </>
          }
        >
          <input
            id={`${id}-${i}`}
            ref={refFor(name)}
            className="input mono"
            type="password"
            autoComplete="new-password"
            spellCheck={false}
            autoCapitalize="off"
            autoCorrect="off"
          />
        </Field>
      ))}
    </div>
  );
}
