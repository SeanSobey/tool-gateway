import { useEffect, useId, useRef, useState, type FormEvent, type ReactNode } from 'react';
import { errorMessage } from '../api/errors';
import { MAX_NOTE_LENGTH, validateNote, validateReason } from '../lib/catalog';
import { Dialog } from './Dialog';
import './FormDialog.css';

export interface ReasonRequest {
  title: string;
  /** One or two sentences: what will change, for whom. */
  summary: ReactNode;
  confirmLabel: string;
  submit: (reason: string) => Promise<unknown>;
  /** Text for the danger style (removing, disabling, rolling back). */
  danger?: boolean;
  /** `optional` only where the contract allows no reason (D54: the catalog's switches and reviews). */
  reason?: 'required' | 'optional';
}

/** Asks for the reason that goes into the audit log, then runs the change. */
export function ReasonDialog({ request, onClose }: { request: ReasonRequest | null; onClose: () => void }) {
  return (
    <FormDialog
      open={!!request}
      onClose={onClose}
      title={request?.title ?? ''}
      summary={request?.summary}
      confirmLabel={request?.confirmLabel ?? 'Save'}
      danger={request?.danger}
      reason={request?.reason}
      onSubmit={(reason) => request!.submit(reason)}
    />
  );
}

interface FormDialogProps {
  open: boolean;
  onClose: () => void;
  title: string;
  summary?: ReactNode;
  confirmLabel: string;
  /** Runs the change. A rejection is shown in the dialog in plain words; it stays open. */
  onSubmit: (reason: string) => Promise<unknown>;
  /** Checks the other fields before anything is sent; returns what is wrong, or null. */
  validate?: () => string | null;
  /**
   * `optional` only where the contract allows no reason: the defaults `tg use` sets, scopes
   * and sessions, and (D54) the catalog's switches and reviews. Everything else requires one
   * of at least 8 characters.
   */
  reason?: 'required' | 'optional';
  danger?: boolean;
  wide?: boolean;
  children?: ReactNode;
}

/**
 * A change form in a dialog. A change takes a reason of at least 8 characters, kept in the
 * audit log (the API refuses less with `reason_required`), except where the contract makes
 * it optional: then it is a one-line note, empty or up to 500 characters with no control
 * characters (`invalid_reason` otherwise), and Enter submits.
 */
export function FormDialog(props: FormDialogProps) {
  return (
    <Dialog open={props.open} onClose={props.onClose} title={props.title} wide={props.wide}>
      {props.open && <FormBody {...props} />}
    </Dialog>
  );
}

function FormBody({ onClose, summary, confirmLabel, onSubmit, validate, reason: mode = 'required', danger, children }: FormDialogProps) {
  const [reason, setReason] = useState('');
  const [touched, setTouched] = useState(false);
  const [busy, setBusy] = useState(false);
  const [fieldError, setFieldError] = useState<string | null>(null);
  const [serverError, setServerError] = useState<string | null>(null);
  const ref = useRef<HTMLTextAreaElement>(null);
  const noteRef = useRef<HTMLInputElement>(null);
  const formRef = useRef<HTMLFormElement>(null);
  const id = useId();
  const reasonError = (r: string) => (mode === 'optional' ? validateNote(r) : validateReason(r));
  const error = touched ? reasonError(reason) : null;

  useEffect(() => {
    // The first field, else the reason.
    const first = formRef.current?.querySelector<HTMLElement>('[data-autofocus], input, select');
    (first ?? ref.current ?? noteRef.current)?.focus();
  }, []);

  const onFormSubmit = async (e: FormEvent) => {
    e.preventDefault();
    setTouched(true);
    const fe = validate?.() ?? null;
    setFieldError(fe);
    if (fe) return;
    if (reasonError(reason)) {
      (ref.current ?? noteRef.current)?.focus();
      return;
    }
    setBusy(true);
    setServerError(null);
    try {
      await onSubmit(reason.trim());
      onClose();
    } catch (err) {
      setServerError(errorMessage(err));
      setBusy(false);
    }
  };

  return (
    <form ref={formRef} onSubmit={onFormSubmit} noValidate className="form-dialog">
      {summary && <div className="muted form-summary">{summary}</div>}
      {children && <div className="form-fields">{children}</div>}
      <div className="field">
        <label htmlFor={`${id}-reason`}>{mode === 'optional' ? 'Reason (optional)' : 'Reason'}</label>
        {mode === 'required' ? (
          <textarea
            ref={ref}
            id={`${id}-reason`}
            className="input"
            value={reason}
            onChange={(e) => setReason(e.target.value)}
            onBlur={() => setTouched(true)}
            aria-invalid={!!error}
            aria-describedby={`${id}-hint${error ? ` ${id}-err` : ''}`}
            placeholder="For example: needed by the bug-analysis profile for merge request triage"
            required
          />
        ) : (
          <input
            ref={noteRef}
            id={`${id}-reason`}
            className="input"
            value={reason}
            maxLength={MAX_NOTE_LENGTH + 1}
            onChange={(e) => setReason(e.target.value)}
            onBlur={() => setTouched(true)}
            aria-invalid={!!error}
            aria-describedby={`${id}-hint${error ? ` ${id}-err` : ''}`}
            placeholder="A short note, if you like"
            autoComplete="off"
          />
        )}
        <span id={`${id}-hint`} className="field-hint">
          {mode === 'required'
            ? 'Kept in the audit log with your name and the time. At least 8 characters.'
            : 'Kept in the audit log with your name and the time. Leave it empty if there is nothing to add.'}
        </span>
        {error && (
          <span id={`${id}-err`} className="field-error" role="alert">
            {error}
          </span>
        )}
      </div>
      {fieldError && (
        <div className="notice warn" role="alert">
          {fieldError}
        </div>
      )}
      {serverError && (
        <div className="notice crit" role="alert">
          {serverError}
        </div>
      )}
      <div className="btnrow form-actions">
        <button type="button" className="btn" onClick={onClose} disabled={busy}>
          Cancel
        </button>
        <button type="submit" className={`btn primary ${danger ? 'danger' : ''}`} disabled={busy}>
          {busy ? 'Saving…' : confirmLabel}
        </button>
      </div>
    </form>
  );
}

/** A labelled field for a FormDialog, with an optional hint and inline error. */
export function Field({
  label,
  hint,
  error,
  children,
  htmlFor,
  grow,
}: {
  label: string;
  hint?: ReactNode;
  error?: string | null;
  children: ReactNode;
  htmlFor: string;
  grow?: boolean;
}) {
  return (
    <div className={`field ${grow ? 'grow' : ''}`}>
      <label htmlFor={htmlFor}>{label}</label>
      {children}
      {hint && <span className="field-hint">{hint}</span>}
      {error && <span className="field-error">{error}</span>}
    </div>
  );
}
