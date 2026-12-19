import { useId } from 'react';
import type { ArgumentConstraints, CatalogCommand, Constraint, Limits } from '../../api/types';
import { Icon } from '../../components/Icon';

export type ConstraintKind = 'values' | 'range' | 'max_length' | 'forbidden' | 'fixed';

export interface ConstraintRow {
  /** `flag:--per-page` or `argument:id_or_branch`. */
  name: string;
  kind: ConstraintKind;
  values: string;
  min: string;
  max: string;
  maxLength: string;
  fixed: string;
  absent: 'refuse' | 'fill';
  fill: string;
}

export interface LimitsDraft {
  rateCalls: string;
  rateWindow: string;
  concurrency: string;
  timeout: string;
  maxOutput: string;
}

export const EMPTY_LIMITS: LimitsDraft = { rateCalls: '', rateWindow: '', concurrency: '', timeout: '', maxOutput: '' };

const KIND_LABEL: Record<ConstraintKind, string> = {
  values: 'Only these values',
  range: 'A number range',
  max_length: 'At most N characters',
  forbidden: 'Refused',
  fixed: 'Set by the gateway',
};

/**
 * The flags and arguments a constraint may name: those every covered command has, that
 * do not carry the target and that the grammar neither refuses nor reserves.
 */
export function constrainable(covered: CatalogCommand[]): { name: string; type: string }[] {
  if (covered.length === 0) return [];
  const usable = (c: CatalogCommand) => [
    ...c.schema.flags
      // A source names a flag by its key (FlagSpec.name), not its long name.
      .filter((f) => !f.target && !f.forbidden && !f.gateway_only && !c.target_args.from.includes(`flag:${f.name}`))
      .map((f) => ({ name: `flag:${f.long}`, type: f.type })),
    ...c.schema.arguments
      .filter((a) => !a.target && !c.target_args.from.includes(`argument:${a.name}`))
      .map((a) => ({ name: `argument:${a.name}`, type: a.type })),
  ];
  const [first, ...rest] = covered;
  return usable(first!).filter((x) => rest.every((c) => usable(c).some((y) => y.name === x.name)));
}

const num = (s: string) => (s.trim() === '' ? undefined : Number(s.trim()));

/** The rows as the contract's ArgumentConstraints, or the first problem in plain words. */
export function toConstraints(rows: ConstraintRow[]): { ok: ArgumentConstraints } | { error: string } {
  const out: ArgumentConstraints = {};
  for (const r of rows) {
    if (!r.name) return { error: 'Choose the flag or argument each constraint is on.' };
    const [where, name] = r.name.startsWith('flag:') ? (['flags', r.name.slice(5)] as const) : (['arguments', r.name.slice(9)] as const);
    let c: Constraint;
    if (r.kind === 'forbidden') c = { forbidden: true };
    else if (r.kind === 'fixed') {
      if (r.fixed.trim() === '') return { error: `Give the value the gateway sets for ${name}.` };
      c = { fixed: r.fixed.trim() };
    } else if (r.kind === 'max_length') {
      const n = num(r.maxLength);
      if (n === undefined || !Number.isInteger(n) || n < 1 || n > 4096) return { error: `The length limit for ${name} is 1 to 4096 characters.` };
      c = { max_length: n };
    } else {
      if (r.kind === 'values') {
        const vals = r.values.split(',').map((v) => v.trim()).filter(Boolean);
        if (vals.length === 0) return { error: `List the values allowed for ${name}, separated by commas.` };
        c = { values: vals };
      } else {
        const min = num(r.min);
        const max = num(r.max);
        if (min === undefined && max === undefined) return { error: `Give a minimum, a maximum or both for ${name}.` };
        if ((min !== undefined && !Number.isInteger(min)) || (max !== undefined && !Number.isInteger(max))) return { error: `The range for ${name} takes whole numbers.` };
        c = { ...(min !== undefined ? { min } : {}), ...(max !== undefined ? { max } : {}) };
      }
      if (r.absent === 'fill') {
        if (r.fill.trim() === '') return { error: `Give the value filled in when ${name} is left out.` };
        c.absent = { fill: r.fill.trim() };
      } else c.absent = 'refuse';
    }
    (out[where] ??= {})[name] = c;
  }
  return { ok: out };
}

/** The limit fields as the contract's Limits (empty fields left out). */
export function toLimits(d: LimitsDraft): Limits {
  const l: Limits = {};
  if (d.rateCalls.trim() || d.rateWindow.trim()) l.rate = { calls: Number(d.rateCalls), window_seconds: Number(d.rateWindow) };
  if (d.concurrency.trim()) l.concurrency = Number(d.concurrency);
  if (d.timeout.trim()) l.timeout_seconds = Number(d.timeout);
  if (d.maxOutput.trim()) l.max_output_bytes = Number(d.maxOutput);
  return l;
}

export function ConstraintsEditor({
  rows,
  onRows,
  limits,
  onLimits,
  covered,
}: {
  rows: ConstraintRow[];
  onRows: (rows: ConstraintRow[]) => void;
  limits: LimitsDraft;
  onLimits: (l: LimitsDraft) => void;
  covered: CatalogCommand[];
}) {
  const id = useId();
  const names = constrainable(covered);
  const set = (i: number, patch: Partial<ConstraintRow>) => onRows(rows.map((r, j) => (j === i ? { ...r, ...patch } : r)));
  return (
    <div className="constraints span-2">
      <fieldset className="constraint-set">
        <legend className="label">Argument constraints (optional)</legend>
        <p className="field-hint">
          On the flags and arguments of the commands the pattern covers ({covered.length === 0 ? 'none yet: type a pattern' : `${covered.length} command${covered.length === 1 ? '' : 's'}`}). A flag that carries the target takes none: whitelists and scopes limit targets.
        </p>
        {rows.map((r, i) => (
          <div className="constraint-row" key={i}>
            <select className="input" aria-label={`Constraint ${i + 1}: flag or argument`} value={r.name} onChange={(e) => set(i, { name: e.target.value })}>
              <option value="">Flag or argument…</option>
              {names.map((n) => (
                <option key={n.name} value={n.name}>
                  {n.name.replace(/^flag:/, '').replace(/^argument:/, 'argument ')} ({n.type})
                </option>
              ))}
            </select>
            <select className="input" aria-label={`Constraint ${i + 1}: kind`} value={r.kind} onChange={(e) => set(i, { kind: e.target.value as ConstraintKind })}>
              {(Object.keys(KIND_LABEL) as ConstraintKind[]).map((k) => (
                <option key={k} value={k}>
                  {KIND_LABEL[k]}
                </option>
              ))}
            </select>
            <span className="constraint-inputs">
              {r.kind === 'values' && (
                <input className="input mono" aria-label={`Constraint ${i + 1}: values`} placeholder="json, text" value={r.values} onChange={(e) => set(i, { values: e.target.value })} />
              )}
              {r.kind === 'range' && (
                <>
                  <input className="input" aria-label={`Constraint ${i + 1}: minimum`} placeholder="min" inputMode="numeric" value={r.min} onChange={(e) => set(i, { min: e.target.value })} />
                  <input className="input" aria-label={`Constraint ${i + 1}: maximum`} placeholder="max" inputMode="numeric" value={r.max} onChange={(e) => set(i, { max: e.target.value })} />
                </>
              )}
              {r.kind === 'max_length' && (
                <input className="input" aria-label={`Constraint ${i + 1}: characters`} placeholder="200" inputMode="numeric" value={r.maxLength} onChange={(e) => set(i, { maxLength: e.target.value })} />
              )}
              {r.kind === 'fixed' && (
                <input className="input mono" aria-label={`Constraint ${i + 1}: value set by the gateway`} placeholder="json" value={r.fixed} onChange={(e) => set(i, { fixed: e.target.value })} />
              )}
              {r.kind === 'forbidden' && <span className="muted small">The caller may not give it at all.</span>}
            </span>
            {(r.kind === 'values' || r.kind === 'range') && (
              <span className="constraint-absent">
                <select className="input" aria-label={`Constraint ${i + 1}: when left out`} value={r.absent} onChange={(e) => set(i, { absent: e.target.value as 'refuse' | 'fill' })}>
                  <option value="refuse">When left out: refuse the call</option>
                  <option value="fill">When left out: fill in</option>
                </select>
                {r.absent === 'fill' && (
                  <input className="input mono" aria-label={`Constraint ${i + 1}: value filled in`} placeholder="20" value={r.fill} onChange={(e) => set(i, { fill: e.target.value })} />
                )}
              </span>
            )}
            <button type="button" className="btn ghost small" aria-label={`Remove constraint ${i + 1}`} onClick={() => onRows(rows.filter((_, j) => j !== i))}>
              <Icon name="close" />
            </button>
          </div>
        ))}
        <button
          type="button"
          className="btn small"
          disabled={names.length === 0}
          onClick={() => onRows([...rows, { name: '', kind: 'range', values: '', min: '', max: '', maxLength: '', fixed: '', absent: 'refuse', fill: '' }])}
        >
          Add a constraint
        </button>
      </fieldset>
      <fieldset className="constraint-set">
        <legend className="label">Limits (optional)</legend>
        <p className="field-hint">The strictest of the integration’s own limits and every matching allow rule applies. Rate and concurrency count one person’s calls in this tenant.</p>
        <div className="limits-grid">
          <label className="field">
            <span className="label">Calls</span>
            <input className="input" inputMode="numeric" value={limits.rateCalls} onChange={(e) => onLimits({ ...limits, rateCalls: e.target.value })} aria-describedby={`${id}-rate`} />
          </label>
          <label className="field">
            <span className="label">Per seconds</span>
            <input className="input" inputMode="numeric" value={limits.rateWindow} onChange={(e) => onLimits({ ...limits, rateWindow: e.target.value })} aria-describedby={`${id}-rate`} />
          </label>
          <label className="field">
            <span className="label">At a time</span>
            <input className="input" inputMode="numeric" value={limits.concurrency} onChange={(e) => onLimits({ ...limits, concurrency: e.target.value })} />
          </label>
          <label className="field">
            <span className="label">Timeout, seconds</span>
            <input className="input" inputMode="numeric" value={limits.timeout} onChange={(e) => onLimits({ ...limits, timeout: e.target.value })} />
          </label>
          <label className="field">
            <span className="label">Output, bytes</span>
            <input className="input" inputMode="numeric" value={limits.maxOutput} onChange={(e) => onLimits({ ...limits, maxOutput: e.target.value })} />
          </label>
        </div>
        <span id={`${id}-rate`} className="sr-only">
          A rate limit: at most this many calls in this many seconds.
        </span>
      </fieldset>
    </div>
  );
}
