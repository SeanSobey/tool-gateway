import { useId, useState } from 'react';
import { usePolicy, usePolicyChanges } from '../../api/queries';
import type { PolicyDetail, PolicyOwner, RuleCreate, RuleSubjectKind, TargetKind, WhitelistEntryCreate } from '../../api/types';
import { Field, FormDialog } from '../../components/FormDialog';
import { Icon } from '../../components/Icon';
import { useToast } from '../../components/Toast';
import { packLabel } from '../../lib/format';
import {
  WRITE_ENTRY_NOTE,
  normaliseConstraints,
  validateCommandPattern,
  validateLimits,
  validateTargetPattern,
  validateVersionRange,
  validateWriteEntry,
  type EntryAccess,
} from '../../lib/policy';
import { ConstraintsEditor, EMPTY_LIMITS, toConstraints, toLimits, type ConstraintRow, type LimitsDraft } from './ConstraintsEditor';
import type { PolicyContext } from './shared';

function versionToast(detail: PolicyDetail): string {
  return detail.version ? `Version ${detail.version.number} is now current` : 'Policy changed';
}

// ---- add a rule ------------------------------------------------------------------

export function RuleForm({ owner, ctx, open, onClose }: { owner: PolicyOwner; ctx: PolicyContext; open: boolean; onClose: () => void }) {
  return open ? <RuleFormInner owner={owner} ctx={ctx} onClose={onClose} /> : null;
}

function RuleFormInner({ owner, ctx, onClose }: { owner: PolicyOwner; ctx: PolicyContext; onClose: () => void }) {
  const id = useId();
  const { addRule } = usePolicyChanges(owner);
  const toast = useToast();
  const platform = owner.kind === 'platform';
  const [effect, setEffect] = useState<'allow' | 'deny'>('allow');
  const [subjectKind, setSubjectKind] = useState<RuleSubjectKind>('tenant');
  const [subjectId, setSubjectId] = useState('');
  const [pack, setPack] = useState(ctx.packs[0]?.id ?? '');
  const [pattern, setPattern] = useState('');
  const [env, setEnv] = useState('');
  const [range, setRange] = useState('');
  const [touched, setTouched] = useState(false);
  const [constraintRows, setConstraintRows] = useState<ConstraintRow[]>([]);
  const [limits, setLimits] = useState<LimitsDraft>(EMPTY_LIMITS);
  const patternError = touched || pattern ? validateCommandPattern(pattern) : null;
  const rangeError = validateVersionRange(range);
  const covered = ctx.covered(pack, pattern);
  // Pack.has_environments says whether the pack takes an environment at all.
  const envAllowed = ctx.packs.find((p) => p.id === pack)?.has_environments === true;

  const subjectOptions =
    subjectKind === 'profile'
      ? ctx.ownProfiles.filter((p) => p.status === 'active').map((p) => ({ id: p.id, label: p.name }))
      : subjectKind === 'person'
        ? ctx.members.map((m) => ({ id: m.id, label: `${m.display_name} (${m.external_id})` }))
        : platform
          ? ctx.tenants.map((t) => ({ id: t.id, label: t.name }))
          : [];
  const needsSubject = subjectKind !== 'tenant' || (platform && subjectId !== '');

  const validate = () => {
    setTouched(true);
    if (!pack) return 'Choose an integration.';
    const pe = validateCommandPattern(pattern);
    if (pe) return pe;
    if (rangeError) return rangeError;
    if (subjectKind !== 'tenant' && !subjectId) return subjectKind === 'profile' ? 'Choose a profile.' : 'Choose a person.';
    if (effect === 'allow') {
      const c = toConstraints(constraintRows);
      if ('error' in c) return c.error;
      const n = normaliseConstraints(c.ok, covered);
      if ('error' in n) return n.error;
      const l = validateLimits(toLimits(limits));
      if (l) return l;
    }
    return null;
  };

  const submit = async (reason: string) => {
    const c = effect === 'allow' ? toConstraints(constraintRows) : { ok: {} };
    const l = effect === 'allow' ? toLimits(limits) : {};
    const body: RuleCreate = {
      effect,
      ...('ok' in c && Object.keys(c.ok).length ? { argument_constraints: c.ok } : {}),
      ...(Object.keys(l).length ? { limits: l } : {}),
      subject_kind: subjectKind,
      pack_id: pack,
      command_pattern: pattern,
      reason,
      ...(needsSubject && subjectId ? { subject_id: subjectId } : {}),
      ...(env && envAllowed ? { environment_id: env } : {}),
      ...(range.trim() ? { version_range: range.trim() } : {}),
    };
    const detail = await addRule.mutateAsync(body);
    toast({ tone: 'good', title: versionToast(detail), detail: `Added: ${effect} ${pack} "${pattern}".` });
  };

  return (
    <FormDialog
      open
      wide
      onClose={onClose}
      title={platform ? 'Add a rule to the platform policy' : 'Add a rule to the tenant policy'}
      summary={
        platform
          ? 'Platform rules are the ceiling for every tenant: a tenant can never allow what the platform does not. The change is saved as a new version.'
          : 'A tenant rule can only narrow what the platform allows. Deny beats allow; a request no rule allows is denied. The change is saved as a new version.'
      }
      confirmLabel="Add rule"
      validate={validate}
      onSubmit={submit}
    >
      <Field label="Effect" htmlFor={`${id}-effect`}>
        <select id={`${id}-effect`} className="input" value={effect} onChange={(e) => setEffect(e.target.value as 'allow' | 'deny')} data-autofocus>
          <option value="allow">Allow</option>
          <option value="deny">Deny</option>
        </select>
      </Field>
      <Field label="Integration" htmlFor={`${id}-pack`}>
        <select id={`${id}-pack`} className="input" value={pack} onChange={(e) => setPack(e.target.value)}>
          {ctx.packs.map((p) => (
            <option key={p.id} value={p.id}>
              {packLabel(p.id)} ({p.id})
            </option>
          ))}
        </select>
      </Field>
      <Field
        label="Command pattern"
        htmlFor={`${id}-pattern`}
        grow
        hint={
          <>
            Command words, optionally ending in <code>*</code> for every command below: <code>mr *</code>, <code>mr list</code>, or{' '}
            <code>*</code> for every command of the integration.
          </>
        }
        error={patternError}
      >
        <input
          id={`${id}-pattern`}
          className="input mono"
          value={pattern}
          list={`${id}-paths`}
          onChange={(e) => setPattern(e.target.value)}
          onBlur={() => setTouched(true)}
          placeholder="mr *"
          autoComplete="off"
          spellCheck={false}
        />
        <datalist id={`${id}-paths`}>
          {ctx.commandsOf(pack).map((p) => (
            <option key={p} value={p} />
          ))}
        </datalist>
      </Field>
      <Field label="Applies to" htmlFor={`${id}-sk`}>
        <select
          id={`${id}-sk`}
          className="input"
          value={subjectKind}
          onChange={(e) => {
            setSubjectKind(e.target.value as RuleSubjectKind);
            setSubjectId('');
          }}
        >
          <option value="tenant">{platform ? 'Tenants' : 'This tenant'}</option>
          <option value="profile">{platform ? 'A platform profile' : 'A profile of this tenant'}</option>
          <option value="person">{platform ? 'A person' : 'A member'}</option>
        </select>
      </Field>
      {(subjectKind !== 'tenant' || platform) && (
        <Field label={subjectKind === 'profile' ? 'Profile' : subjectKind === 'person' ? 'Person' : 'Which tenants'} htmlFor={`${id}-sid`}>
          <select id={`${id}-sid`} className="input" value={subjectId} onChange={(e) => setSubjectId(e.target.value)}>
            <option value="">{subjectKind === 'tenant' ? 'Every tenant' : 'Choose…'}</option>
            {subjectOptions.map((o) => (
              <option key={o.id} value={o.id}>
                {o.label}
              </option>
            ))}
          </select>
        </Field>
      )}
      <Field
        label="Environment"
        htmlFor={`${id}-env`}
        hint={envAllowed ? 'A rule with an environment matches only requests in it.' : `${packLabel(pack)} has no environments, so its rules take none.`}
      >
        <select id={`${id}-env`} className="input" value={envAllowed ? env : ''} disabled={!envAllowed} onChange={(e) => setEnv(e.target.value)}>
          <option value="">Any environment</option>
          {ctx.environments.map((e) => (
            <option key={e.id} value={e.id}>
              {e.label}
              {e.is_production ? ' (production)' : ''}
            </option>
          ))}
        </select>
      </Field>
      <Field label="Backend versions (optional)" htmlFor={`${id}-range`} hint="Matches only connections pinned inside the range." error={range ? rangeError : null}>
        <input id={`${id}-range`} className="input mono" value={range} onChange={(e) => setRange(e.target.value)} placeholder=">=1.115.0 <2.0.0" spellCheck={false} />
      </Field>
      {effect === 'allow' ? (
        <ConstraintsEditor rows={constraintRows} onRows={setConstraintRows} limits={limits} onLimits={setLimits} covered={covered} />
      ) : (
        <p className="muted small span-2">A deny rule takes no argument constraints or limits.</p>
      )}
    </FormDialog>
  );
}

// ---- add a whitelist entry ------------------------------------------------------------

export function EntryForm({ owner, ctx, open, onClose }: { owner: PolicyOwner; ctx: PolicyContext; open: boolean; onClose: () => void }) {
  return open ? <EntryFormInner owner={owner} ctx={ctx} onClose={onClose} /> : null;
}

function EntryFormInner({ owner, ctx, onClose }: { owner: PolicyOwner; ctx: PolicyContext; onClose: () => void }) {
  const id = useId();
  const { addEntry } = usePolicyChanges(owner);
  const policy = usePolicy(owner);
  const toast = useToast();
  const platform = owner.kind === 'platform';
  const targetPacks = ctx.packs.filter((p) => p.target_kinds.length > 0);
  const [pack, setPack] = useState(targetPacks[0]?.id ?? '');
  const kinds = targetPacks.find((p) => p.id === pack)?.target_kinds ?? [];
  const [kind, setKind] = useState<TargetKind | ''>(kinds[0] ?? '');
  const [subjectKind, setSubjectKind] = useState<'tenant' | 'profile'>('tenant');
  const [subjectId, setSubjectId] = useState('');
  const [pattern, setPattern] = useState('');
  const [parent, setParent] = useState('');
  const [env, setEnv] = useState('');
  const [access, setAccess] = useState<EntryAccess>('read');
  const [touched, setTouched] = useState(false);
  // A project or space inside a site (D56): it names its site, and the server checks the key.
  const parentKind = kind ? ctx.parentKindOf(pack, kind) : null;
  const secondary = parentKind !== null;
  const writeError = validateWriteEntry(access, pattern, { platform, subjectKind, secondary });
  const patternError = !secondary && (touched || pattern) ? validateTargetPattern(pattern, kind) : null;
  const patternShown = patternError ?? (access === 'write' && (touched || pattern) ? writeError : null);
  // Examples from the formats the catalog gives the kinds: a twg site and project, or an m365 team's GUID and a channel id, which holds ":".
  const parentExample = parentKind ? ctx.exampleOf(pack, parentKind, 'jira.example.test') : '';
  const keyExample = secondary ? ctx.exampleOf(pack, kind, kind === 'space' ? 'ENG' : 'PROJ') : '';
  // Only target kinds the pack declares as having environments take one.
  const envAllowed = !!kind && (targetPacks.find((p) => p.id === pack)?.environment_target_kinds ?? []).includes(kind);
  // Sites this policy already lists, offered for the parent.
  const knownParents = secondary
    ? [...new Set((policy.data?.whitelist ?? []).filter((w) => w.pack_id === pack && w.target_kind === parentKind && w.parent_target === null).map((w) => w.pattern))]
    : [];

  const validate = () => {
    setTouched(true);
    if (!pack || !kind) return 'Choose an integration and a target kind.';
    if (secondary) {
      if (!parent.trim()) return `Name the ${parentKind} this ${kind} is in.`;
      if (!pattern) return `Give * or one ${kind} key.`;
    } else {
      const pe = validateTargetPattern(pattern, kind);
      if (pe) return pe;
    }
    if (writeError) return writeError;
    if (subjectKind === 'profile' && !subjectId) return 'Choose a profile.';
    return null;
  };

  const submit = async (reason: string) => {
    const body: WhitelistEntryCreate = {
      subject_kind: subjectKind,
      pack_id: pack,
      target_kind: kind as TargetKind,
      pattern,
      access,
      reason,
      ...(secondary ? { parent_target: parent.trim() } : {}),
      ...(subjectId ? { subject_id: subjectId } : {}),
      ...(env && envAllowed ? { environment_id: env } : {}),
    };
    const detail = await addEntry.mutateAsync(body);
    toast({ tone: 'good', title: versionToast(detail), detail: `Whitelisted ${kind} ${pattern}${secondary ? ` in ${parent.trim()}` : ''}.` });
  };

  return (
    <FormDialog
      open
      wide
      onClose={onClose}
      title={platform ? 'Add to the platform whitelist' : 'Add to the whitelist'}
      summary={
        platform
          ? 'Once the platform has an entry for an integration and target kind, every tenant’s targets must also match a platform entry. The change is saved as a new version.'
          : 'A target must be on this whitelist (and on the chosen profile’s) to be reached. An empty whitelist reaches nothing. The change is saved as a new version.'
      }
      confirmLabel="Add entry"
      validate={validate}
      onSubmit={submit}
    >
      <Field label="Integration" htmlFor={`${id}-pack`}>
        <select
          id={`${id}-pack`}
          className="input"
          value={pack}
          data-autofocus
          onChange={(e) => {
            setPack(e.target.value);
            setKind(targetPacks.find((p) => p.id === e.target.value)?.target_kinds[0] ?? '');
          }}
        >
          {targetPacks.map((p) => (
            <option key={p.id} value={p.id}>
              {packLabel(p.id)} ({p.id})
            </option>
          ))}
        </select>
      </Field>
      <Field label="Target kind" htmlFor={`${id}-kind`} hint={secondary ? `A ${kind} inside a ${parentKind}: it names its ${parentKind} below.` : undefined}>
        <select id={`${id}-kind`} className="input" value={kind} onChange={(e) => setKind(e.target.value as TargetKind)}>
          {kinds.map((k) => {
            const pk = ctx.parentKindOf(pack, k);
            return (
              <option key={k} value={k}>
                {k}
                {pk ? ` (inside a ${pk})` : ''}
              </option>
            );
          })}
        </select>
      </Field>
      {secondary && (
        <Field
          label={`Parent ${parentKind}`}
          htmlFor={`${id}-parent`}
          hint={
            <>
              One exact {parentKind}, such as <code>{parentExample}</code>, not a pattern. Whitelist the {parentKind} itself too.
            </>
          }
        >
          <input
            id={`${id}-parent`}
            className="input mono"
            value={parent}
            list={`${id}-parents`}
            onChange={(e) => setParent(e.target.value)}
            placeholder={parentExample}
            autoComplete="off"
            spellCheck={false}
          />
          <datalist id={`${id}-parents`}>
            {knownParents.map((p) => (
              <option key={p} value={p} />
            ))}
          </datalist>
        </Field>
      )}
      <Field
        label="Pattern"
        htmlFor={`${id}-pattern`}
        grow
        error={patternShown}
        hint={
          secondary ? (
            <>
              <code>*</code> for every {kind} of the {parentKind}, and for commands that name none; or one exact {kind} key such as{' '}
              <code>{keyExample}</code>. Case-sensitive. The gateway checks the key.
            </>
          ) : (
            <>
              An exact target such as <code>group/project</code>, or whole segments followed by <code>/*</code> for everything below, such as{' '}
              <code>group/*</code>. Case-sensitive.
            </>
          )
        }
      >
        <input
          id={`${id}-pattern`}
          className="input mono"
          value={pattern}
          onChange={(e) => setPattern(e.target.value)}
          onBlur={() => setTouched(true)}
          placeholder={secondary ? `${keyExample}, or *` : 'group/*'}
          autoComplete="off"
          spellCheck={false}
        />
      </Field>
      <Field label="Access" htmlFor={`${id}-access`} hint="Read is the default: it lets the read commands reach the target.">
        <select id={`${id}-access`} className="input" value={access} onChange={(e) => setAccess(e.target.value as EntryAccess)}>
          <option value="read">Read</option>
          <option value="write">Write</option>
        </select>
      </Field>
      {access === 'write' && (
        <p className="notice warn span-2 write-entry-note" role="note">
          <Icon name="alert" />
          <span>{WRITE_ENTRY_NOTE}</span>
        </p>
      )}
      {secondary && (
        <p className="notice info span-2 fail-closed-note" role="note">
          <Icon name="alert" />
          <span>
            Once this whitelist has a {kind} entry for a {parentKind}, a command on that {parentKind} must name a listed {kind}. One that names
            none ({ctx.namesNone(pack, kind)}) is refused unless the list holds <code>*</code> for the {parentKind}.
          </span>
        </p>
      )}
      <Field label="Applies to" htmlFor={`${id}-sk`}>
        <select
          id={`${id}-sk`}
          className="input"
          value={subjectKind}
          onChange={(e) => {
            setSubjectKind(e.target.value as 'tenant' | 'profile');
            setSubjectId('');
          }}
        >
          <option value="tenant">{platform ? 'Tenants (the ceiling)' : 'This tenant'}</option>
          <option value="profile">{platform ? 'A platform profile' : 'A profile of this tenant'}</option>
        </select>
      </Field>
      {(subjectKind === 'profile' || platform) && (
        <Field label={subjectKind === 'profile' ? 'Profile' : 'Which tenants'} htmlFor={`${id}-sid`}>
          <select id={`${id}-sid`} className="input" value={subjectId} onChange={(e) => setSubjectId(e.target.value)}>
            <option value="">{subjectKind === 'profile' ? 'Choose…' : 'Every tenant'}</option>
            {(subjectKind === 'profile'
              ? ctx.ownProfiles.filter((p) => p.status === 'active').map((p) => ({ id: p.id, label: p.name }))
              : ctx.tenants.map((t) => ({ id: t.id, label: t.name }))
            ).map((o) => (
              <option key={o.id} value={o.id}>
                {o.label}
              </option>
            ))}
          </select>
        </Field>
      )}
      <Field
        label="Environment"
        htmlFor={`${id}-env`}
        hint={
          envAllowed
            ? 'An entry with an environment matches only requests in it.'
            : secondary
              ? `A ${kind} has no environment of its own: it is in its ${parentKind}’s.`
              : `A ${kind || 'target'} of ${packLabel(pack)} has no environment.`
        }
      >
        <select id={`${id}-env`} className="input" value={envAllowed ? env : ''} disabled={!envAllowed} onChange={(e) => setEnv(e.target.value)}>
          <option value="">Any environment, or none</option>
          {ctx.environments.map((e) => (
            <option key={e.id} value={e.id}>
              {e.label}
              {e.is_production ? ' (production)' : ''}
            </option>
          ))}
        </select>
      </Field>
    </FormDialog>
  );
}
