// Whitelist picks for the "Add connection" page (D71, D72). The listing read answers value
// and label pairs; each is a checkbox, and none is ticked until the person ticks it. A pattern
// can also be typed (`group/*`); a bare `*` is never offered for a primary kind. The picks go to
// the core in one apply, which writes them in one policy version.

import { useId, useState } from 'react';
import { errorMessage } from '../../api/errors';
import { useOnboardingChanges } from '../../api/queries';
import type { OnboardingPlan, OnboardingResult, OnboardingTargetKind, OnboardingTargets, TargetPick } from '../../api/types';
import { Badge } from '../../components/Badge';
import { Field } from '../../components/FormDialog';
import { validateReason } from '../../lib/catalog';
import { pickProblem } from '../../lib/onboarding';
import { ReasonField, StepList } from './steps';

const pickKey = (p: TargetPick) => `${p.kind}\u0000${p.parent_target ?? ''}\u0000${p.pattern}`;
const pickText = (p: TargetPick) => (p.parent_target ? `${p.parent_target}/${p.pattern}` : p.pattern);

export function TargetsStep({ plan, environment }: { plan: OnboardingPlan; environment: string }) {
  const { apply } = useOnboardingChanges();
  const [picks, setPicks] = useState<TargetPick[]>([]);
  const [reason, setReason] = useState('');
  const [touched, setTouched] = useState(false);
  const [result, setResult] = useState<OnboardingResult | null>(null);
  const [error, setError] = useState<string | null>(null);
  const kinds = plan.target_kinds.filter((k) => !k.connection_host);
  if (kinds.length === 0) return <p className="muted">This integration's commands take no target the whitelist needs beyond the connection's own host.</p>;

  const toggle = (p: TargetPick, on: boolean) => setPicks((old) => (on ? (old.some((x) => pickKey(x) === pickKey(p)) ? old : [...old, p]) : old.filter((x) => pickKey(x) !== pickKey(p))));
  const reasonError = touched ? validateReason(reason) : null;

  const submit = async () => {
    setTouched(true);
    setError(null);
    if (picks.length === 0) return setError('Tick or type at least one target first.');
    if (validateReason(reason)) return;
    try {
      const r = await apply.mutateAsync({
        pack_id: plan.pack_id,
        ...(environment ? { environment } : {}),
        targets: picks,
        via: 'ui',
        reason: reason.trim(),
      });
      setResult(r);
      if (r.outcome !== 'failed') setPicks([]);
    } catch (err) {
      setError(errorMessage(err));
    }
  };

  return (
    <div className="connect-targets">
      <p className="muted">
        Agents may name only targets on the whitelist. Tick the ones this tenant needs, or type a pattern; nothing is picked for you. A pattern ends in
        <code>/*</code> to take everything below a prefix; a bare <code>*</code> is never allowed for these.
      </p>
      {kinds.map((k) => (
        <KindPicker key={k.kind} kind={k} plan={plan} environment={environment} picks={picks} onToggle={toggle} />
      ))}
      <section aria-label="Your picks" className="connect-picks">
        <h3>Your picks</h3>
        {picks.length === 0 ? (
          <p className="muted small">None yet.</p>
        ) : (
          <ul className="connect-plain-list">
            {picks.map((p) => (
              <li key={pickKey(p)}>
                <Badge tone="outline">{p.kind}</Badge> <code>{pickText(p)}</code>{' '}
                <button type="button" className="btn ghost small" onClick={() => toggle(p, false)} aria-label={`Remove ${p.kind} ${pickText(p)}`}>
                  Remove
                </button>
              </li>
            ))}
          </ul>
        )}
      </section>
      <ReasonField value={reason} onChange={setReason} error={reasonError} />
      {error && (
        <div className="notice crit" role="alert">
          {error}
        </div>
      )}
      <div className="btnrow">
        <button type="button" className="btn primary" onClick={() => void submit()} disabled={apply.isPending}>
          {apply.isPending ? 'Adding…' : 'Add to the whitelist'}
        </button>
      </div>
      {result && (
        <div className="connect-result">
          <StepList steps={result.steps.filter((s) => s.id === 'rule' || s.id === 'whitelist')} label="What adding the picks did" />
          {result.policy_version_number !== null && <p className="small muted">Written in policy version {result.policy_version_number}.</p>}
        </div>
      )}
    </div>
  );
}

function KindPicker({
  kind,
  plan,
  environment,
  picks,
  onToggle,
}: {
  kind: OnboardingTargetKind;
  plan: OnboardingPlan;
  environment: string;
  picks: TargetPick[];
  onToggle: (p: TargetPick, on: boolean) => void;
}) {
  const id = useId();
  const { targets } = useOnboardingChanges();
  const [listing, setListing] = useState<OnboardingTargets | null>(null);
  const [listError, setListError] = useState<string | null>(null);
  const [pattern, setPattern] = useState('');
  const [parent, setParent] = useState('');
  const [typedError, setTypedError] = useState<string | null>(null);
  const secondary = kind.level === 'secondary';
  const picked = new Set(picks.map(pickKey));

  const list = async () => {
    setListError(null);
    try {
      setListing(
        await targets.mutateAsync({
          pack_id: plan.pack_id,
          ...(environment ? { environment } : {}),
          kind: kind.kind,
          ...(secondary && parent ? { target: parent } : {}),
        }),
      );
    } catch (err) {
      setListing(null);
      setListError(errorMessage(err));
    }
  };

  const addTyped = () => {
    const p = pattern.trim();
    const why = pickProblem(kind.level, p, parent.trim(), kind.kind);
    setTypedError(why);
    if (why) return;
    onToggle({ kind: kind.kind, pattern: p, ...(secondary ? { parent_target: parent.trim() } : {}) }, true);
    setPattern('');
  };

  return (
    <fieldset className="connect-kind">
      <legend>
        {kind.kind}
        {secondary && kind.parent_kind && <span className="muted small"> (inside a {kind.parent_kind})</span>}
      </legend>
      <p className="small">
        <span className="muted">On the whitelist now: </span>
        {kind.whitelist_entries.length ? kind.whitelist_entries.map((e) => <code key={e} className="connect-entry">{e}</code>) : <span className="muted">none</span>}
      </p>
      {secondary && (
        <Field label={`The ${kind.parent_kind ?? 'parent'}`} htmlFor={`${id}-parent`} hint={`Exact. Listing ${kind.kind}s runs inside it, and a typed pattern is kept under it.`}>
          <input id={`${id}-parent`} className="input mono" value={parent} onChange={(e) => setParent(e.target.value)} autoComplete="off" spellCheck={false} />
        </Field>
      )}
      {kind.listable && (
        <div className="btnrow">
          <button type="button" className="btn small" onClick={() => void list()} disabled={targets.isPending}>
            {targets.isPending ? 'Listing…' : `List ${kind.kind}s`}
          </button>
          <span className="muted small">Runs the integration's own listing read through the gateway, as you; only names and labels come back.</span>
        </div>
      )}
      {listError && (
        <div className="notice crit" role="alert">
          {listError}
        </div>
      )}
      {listing && <Listing listing={listing} picked={picked} onToggle={onToggle} />}
      <div className="connect-typed">
        <Field label={`Type a ${kind.kind} pattern`} htmlFor={`${id}-pattern`} error={typedError} hint={secondary ? 'One key, or * for all of them inside the parent.' : 'An exact target, or a prefix ending in /*.'}>
          <input
            id={`${id}-pattern`}
            className="input mono"
            value={pattern}
            onChange={(e) => setPattern(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter') {
                e.preventDefault();
                addTyped();
              }
            }}
            autoComplete="off"
            spellCheck={false}
          />
        </Field>
        <button type="button" className="btn small" onClick={addTyped} aria-label={`Add the typed ${kind.kind}`}>
          Add
        </button>
      </div>
    </fieldset>
  );
}

function Listing({ listing, picked, onToggle }: { listing: OnboardingTargets; picked: Set<string>; onToggle: (p: TargetPick, on: boolean) => void }) {
  if (listing.outcome !== 'listed') {
    const why =
      listing.outcome === 'needs_targets'
        ? `Pick an exact ${listing.needs_kind ?? 'target'} first: the listing runs inside one.`
        : listing.outcome === 'configuration_gap'
          ? `The gateway refused the listing before the backend was asked (${listing.decision ?? 'refused'} by ${listing.decision_source ?? 'the gateway'}).`
          : listing.outcome === 'limited'
            ? 'A limit stopped the listing.'
            : 'The backend failed, or its answer could not be read.';
    return (
      <div className="notice warn" role="status">
        <div>
          {why}
          {listing.messages.length > 0 && (
            <ul className="connect-plain-list small">
              {listing.messages.map((m, i) => (
                <li key={i}>{m}</li>
              ))}
            </ul>
          )}
        </div>
      </div>
    );
  }
  if (listing.choices.length === 0) return <p className="muted small">The listing found none.</p>;
  return (
    <div className="connect-choices" role="group" aria-label={`${listing.kind}s found`}>
      {listing.choices.map((c) => {
        const p: TargetPick = { kind: listing.kind, pattern: c.value, ...(listing.parent_target ? { parent_target: listing.parent_target } : {}) };
        return (
          <label key={c.value} className="check">
            <input type="checkbox" checked={picked.has(pickKey(p))} onChange={(e) => onToggle(p, e.target.checked)} />
            <span>
              {c.label} {c.label !== c.value && <code className="small">{c.value}</code>}
            </span>
          </label>
        );
      })}
      {(listing.truncated || listing.skipped > 0) && (
        <p className="muted small">
          {listing.truncated ? 'Only the first 500 are shown. ' : ''}
          {listing.skipped > 0 ? `${listing.skipped} could not be offered (no usable value). ` : ''}Type a pattern for any other.
        </p>
      )}
    </div>
  );
}
