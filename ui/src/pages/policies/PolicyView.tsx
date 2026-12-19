import { motion } from 'motion/react';
import { useEffect, useId, useMemo, useRef, useState, type Ref } from 'react';
import { usePolicy, usePolicyChanges } from '../../api/queries';
import type { PolicyDetail, PolicyOwner, Rule, WhitelistEntry } from '../../api/types';
import { AccessBadge, Badge } from '../../components/Badge';
import { ReasonDialog, type ReasonRequest } from '../../components/FormDialog';
import { Icon } from '../../components/Icon';
import { SkeletonRows } from '../../components/Skeleton';
import { EmptyState, ErrorState } from '../../components/StateView';
import { useToast } from '../../components/Toast';
import { formatTime, packLabel, relativeTime } from '../../lib/format';
import { DUR, EASE_OUT, SPRING_SNAPPY, itemVariants, listVariants, reducedMotionNow, useReducedMotion } from '../../lib/motion';
import { describeConstraintsAndLimits, describeSubject } from '../../lib/policy';
import { entryKindText, failClosedText, nestBySite, plural, type PrimaryRow } from '../../lib/targets';
import { EntryForm, RuleForm } from './PolicyForms';
import { EnvName } from '../../components/EnvName';
import type { PolicyContext } from './shared';

/** The current version of one owner's policy: its rules and whitelist, with changes. */
export function PolicyView({
  owner,
  ctx,
  canEdit,
  focusWhitelist,
}: {
  owner: PolicyOwner;
  ctx: PolicyContext;
  canEdit: boolean;
  focusWhitelist: boolean;
}) {
  const q = usePolicy(owner);
  const changes = usePolicyChanges(owner);
  const toast = useToast();
  const [ruleOpen, setRuleOpen] = useState(false);
  const [entryOpen, setEntryOpen] = useState(false);
  const [request, setRequest] = useState<ReasonRequest | null>(null);
  const wlRef = useRef<HTMLElement>(null);
  const platform = owner.kind === 'platform';
  const reduce = useReducedMotion();

  useEffect(() => {
    if (focusWhitelist && q.data) wlRef.current?.scrollIntoView({ block: 'start', behavior: reduce ? 'auto' : 'smooth' });
  }, [focusWhitelist, q.data, reduce]);

  if (q.isLoading) return <div className="panel"><SkeletonRows rows={6} cols={5} label="Loading the policy" /></div>;
  if (q.error || !q.data) return <div className="panel"><ErrorState error={q.error} what="the policy" onRetry={() => void q.refetch()} /></div>;
  const d = q.data;

  const removeRule = (r: Rule) =>
    setRequest({
      title: `Remove rule ${r.position}`,
      summary: (
        <>
          <p>
            <b>{r.effect}</b> <code>{r.pack_id} {r.command_pattern}</code> for {describeSubject(r, ctx.names).toLowerCase()}.
          </p>
          <p>The policy is saved as a new version without this rule. Rollback can bring it back.</p>
        </>
      ),
      confirmLabel: 'Remove rule',
      danger: true,
      submit: async (reason) => {
        const next = await changes.removeRule.mutateAsync({ id: r.id, reason });
        toast({ tone: 'good', title: next.version ? `Version ${next.version.number} is now current` : 'Rule removed', detail: `Removed ${r.effect} ${r.pack_id} "${r.command_pattern}".` });
      },
    });

  const removeEntry = (w: WhitelistEntry) =>
    setRequest({
      title: 'Remove whitelist entry',
      summary: (
        <>
          <p>
            <code>{w.pattern}</code> ({entryKindText(w)}, {w.access} access, {packLabel(w.pack_id)}) for {describeSubject(w, ctx.names).toLowerCase()}.
          </p>
          <p>Targets it let through are refused from the next request. Saved as a new version.</p>
        </>
      ),
      confirmLabel: 'Remove entry',
      danger: true,
      submit: async (reason) => {
        const next = await changes.removeEntry.mutateAsync({ id: w.id, reason });
        toast({ tone: 'good', title: next.version ? `Version ${next.version.number} is now current` : 'Entry removed', detail: `Removed ${w.pattern}.` });
      },
    });

  return (
    <>
      <VersionCard detail={d} ctx={ctx} platform={platform} />
      <RulesPanel
        detail={d}
        ctx={ctx}
        canEdit={canEdit}
        onAdd={() => setRuleOpen(true)}
        onRemove={removeRule}
        platform={platform}
      />
      <WhitelistPanel
        ref={wlRef}
        detail={d}
        ctx={ctx}
        canEdit={canEdit}
        onAdd={() => setEntryOpen(true)}
        onRemove={removeEntry}
        platform={platform}
      />
      <RuleForm owner={owner} ctx={ctx} open={ruleOpen} onClose={() => setRuleOpen(false)} />
      <EntryForm owner={owner} ctx={ctx} open={entryOpen} onClose={() => setEntryOpen(false)} />
      <ReasonDialog request={request} onClose={() => setRequest(null)} />
    </>
  );
}

function VersionCard({ detail, ctx, platform }: { detail: PolicyDetail; ctx: PolicyContext; platform: boolean }) {
  const v = detail.version;
  if (!detail.policy || !v) {
    return (
      <section className="panel version-card empty" aria-label="Current version">
        <EmptyState title={platform ? 'The platform has no policy' : 'This tenant has no policy yet'} compact>
          {platform
            ? 'The core creates it on its first start. Until then nothing runs.'
            : 'With no policy the tenant allows nothing. Add a rule below to create version 1.'}
        </EmptyState>
      </section>
    );
  }
  const author = v.author?.display_name ?? (v.author_person_id ? (ctx.names.person?.(v.author_person_id) ?? v.author_person_id) : 'the gateway');
  return (
    <section className="panel version-card" aria-label="Current version">
      <div className="version-num">
        <span className="eyebrow">Current version</span>
        <motion.b
          key={v.number}
          className="num"
          initial={reducedMotionNow() ? false : { scale: 0.6, opacity: 0 }}
          animate={{ scale: 1, opacity: 1 }}
          transition={SPRING_SNAPPY}
          aria-live="polite"
        >
          Version {v.number}
        </motion.b>
      </div>
      <dl className="kv version-kv">
        <dt>Saved</dt>
        <dd>
          {formatTime(v.created_at)} <span className="muted">({relativeTime(v.created_at)})</span> by {author}
        </dd>
        <dt>Reason</dt>
        <dd>{v.reason}</dd>
        <dt>Contents</dt>
        <dd>
          {detail.rules.length} rule{detail.rules.length === 1 ? '' : 's'}, {detail.whitelist.length} whitelist entr
          {detail.whitelist.length === 1 ? 'y' : 'ies'}
        </dd>
      </dl>
    </section>
  );
}

function RulesPanel({
  detail,
  ctx,
  canEdit,
  onAdd,
  onRemove,
  platform,
}: {
  detail: PolicyDetail;
  ctx: PolicyContext;
  canEdit: boolean;
  onAdd: () => void;
  onRemove: (r: Rule) => void;
  platform: boolean;
}) {
  const reduce = useReducedMotion();
  const hId = useId();
  return (
    <section className="panel" aria-labelledby={hId}>
      <div className="panel-head">
        <div>
          <h2 id={hId}>Rules</h2>
          <p className="muted small">
            Deny beats allow; the first matching rule by position is the one named. {platform ? 'The platform is the ceiling.' : 'A request must also be allowed by the platform.'}
          </p>
        </div>
        {canEdit && (
          <button type="button" className="btn small primary" onClick={onAdd}>
            <Icon name="policy" /> Add rule
          </button>
        )}
      </div>
      {detail.rules.length === 0 ? (
        <EmptyState title="No rules" compact>
          Nothing is allowed by this policy. {canEdit ? 'Add an allow rule to open a command.' : ''}
        </EmptyState>
      ) : (
        <div className="tablewrap">
          <table className="data policy-table">
            <caption className="sr-only">Rules of the current version, by position</caption>
            <thead>
              <tr>
                <th scope="col" className="num">#</th>
                <th scope="col">Effect</th>
                <th scope="col">Command</th>
                <th scope="col">Applies to</th>
                <th scope="col">Environment</th>
                <th scope="col">Versions</th>
                <th scope="col">Constraints and limits</th>
                {canEdit && <th scope="col"><span className="sr-only">Actions</span></th>}
              </tr>
            </thead>
            <motion.tbody
              key={detail.version?.id}
              variants={listVariants(detail.rules.length, reduce)}
              initial={reducedMotionNow() ? false : 'hidden'}
              animate="show"
            >
              {detail.rules.map((r) => (
                <motion.tr key={r.id} variants={itemVariants}>
                  <td className="num">{r.position}</td>
                  <td>
                    <Badge tone={r.effect === 'allow' ? 'good' : 'crit'}>{r.effect === 'allow' ? 'Allow' : 'Deny'}</Badge>
                  </td>
                  <td>
                    <code>
                      {r.pack_id} {r.command_pattern}
                    </code>
                  </td>
                  <td>{describeSubject(r, ctx.names)}</td>
                  <td>
                    <EnvName env={r.environment} id={r.environment_id} badge none={<span className="muted">any</span>} />
                  </td>
                  <td>{r.version_range ? <code className="small">{r.version_range}</code> : <span className="muted">any</span>}</td>
                  <td className="constraint-cell">
                    {describeConstraintsAndLimits(r).length === 0 ? (
                      <span className="muted">none</span>
                    ) : (
                      <ul className="limit-list small">
                        {describeConstraintsAndLimits(r).map((x) => (
                          <li key={x}>{x}</li>
                        ))}
                      </ul>
                    )}
                  </td>
                  {canEdit && (
                    <td className="row-actions">
                      <button
                        type="button"
                        className="btn ghost small"
                        onClick={() => onRemove(r)}
                        aria-label={`Remove rule ${r.position}: ${r.effect} ${r.pack_id} ${r.command_pattern}`}
                      >
                        <Icon name="close" /> Remove
                      </button>
                    </td>
                  )}
                </motion.tr>
              ))}
            </motion.tbody>
          </table>
        </div>
      )}
    </section>
  );
}

interface WhitelistPanelProps {
  detail: PolicyDetail;
  ctx: PolicyContext;
  canEdit: boolean;
  onAdd: () => void;
  onRemove: (w: WhitelistEntry) => void;
  platform: boolean;
  ref: Ref<HTMLElement>;
}

/** The whitelist, per subject (the tenant or a profile) and per environment. */
function WhitelistPanel({ detail, ctx, canEdit, onAdd, onRemove, platform, ref }: WhitelistPanelProps) {
  const id = useId();
  const [subject, setSubject] = useState('');
  const [env, setEnv] = useState('');
  const subjects = useMemo(() => {
    const keys = new Map<string, string>();
    for (const w of detail.whitelist) keys.set(`${w.subject_kind}:${w.subject_id ?? ''}`, describeSubject(w, ctx.names));
    return [...keys.entries()];
  }, [detail.whitelist, ctx.names]);
  const rows = detail.whitelist.filter(
    (w) =>
      (!subject || `${w.subject_kind}:${w.subject_id ?? ''}` === subject) &&
      (!env || (env === 'none' ? w.environment_id === null : w.environment_id === env)),
  );
  // Grouped by subject, then environment, in that order.
  const groups = useMemo(() => {
    const g = new Map<string, WhitelistEntry[]>();
    for (const w of rows) {
      const k = `${describeSubject(w, ctx.names)} · ${w.environment_id ? ctx.envName(w.environment_id) : 'any environment'}`;
      g.set(k, [...(g.get(k) ?? []), w]);
    }
    return [...g.entries()];
  }, [rows, ctx]);

  return (
    <section className="panel" aria-labelledby={`${id}-h`} ref={ref} id="whitelist">
      <div className="panel-head">
        <div>
          <h2 id={`${id}-h`}>Whitelist</h2>
          <p className="muted small">
            Which targets {platform ? 'any tenant (the ceiling) or a platform profile' : 'this tenant and its profiles'} may reach, per environment. Kept in the
            same versions as the rules. Projects and spaces sit under their site.
          </p>
        </div>
        {canEdit && (
          <button type="button" className="btn small primary" onClick={onAdd}>
            <Icon name="list" /> Add entry
          </button>
        )}
      </div>
      {detail.whitelist.length > 0 && (
        <div className="wl-filters">
          <div className="field">
            <label htmlFor={`${id}-s`}>Tenant or profile</label>
            <select id={`${id}-s`} className="input" value={subject} onChange={(e) => setSubject(e.target.value)}>
              <option value="">All</option>
              {subjects.map(([k, label]) => (
                <option key={k} value={k}>
                  {label}
                </option>
              ))}
            </select>
          </div>
          <div className="field">
            <label htmlFor={`${id}-e`}>Environment</label>
            <select id={`${id}-e`} className="input" value={env} onChange={(e) => setEnv(e.target.value)}>
              <option value="">All</option>
              <option value="none">Any environment, or none</option>
              {ctx.environments.map((e) => (
                <option key={e.id} value={e.id}>
                  {e.label}
                </option>
              ))}
            </select>
          </div>
        </div>
      )}
      {detail.whitelist.length === 0 ? (
        <EmptyState title="The whitelist is empty" compact>
          {platform
            ? 'The platform sets no ceiling on targets: each tenant’s own whitelist decides.'
            : 'No target can be reached by commands that have one. Commands without a target are not affected.'}
        </EmptyState>
      ) : rows.length === 0 ? (
        <EmptyState kind="search" title="No entries match" compact />
      ) : (
        <div className="wl-groups">
          {groups.map(([label, entries]) => (
            <motion.div
              key={label}
              className="wl-group"
              initial={reducedMotionNow() ? false : { opacity: 0, y: 4 }}
              animate={{ opacity: 1, y: 0 }}
              transition={{ duration: DUR.base, ease: EASE_OUT }}
            >
              <h3 className="wl-group-h">{label}</h3>
              <ul className="wl-list">
                {nestBySite(entries).map((row) => (
                  <li key={row.entry?.id ?? `${row.pack_id} ${row.target}`} className="wl-row">
                    {row.entry ? (
                      <EntryItem w={row.entry} ctx={ctx} canEdit={canEdit} onRemove={onRemove} />
                    ) : (
                      <div className="wl-item wl-parent-only">
                        <span className="wl-pattern">
                          <code>{row.target}</code>
                        </span>
                        <span className="muted small">
                          {ctx.parentKindOf(row.pack_id, row.blocks[0]?.kind ?? '') ?? 'target'} · not on this list itself · {packLabel(row.pack_id)}
                        </span>
                      </div>
                    )}
                    {row.blocks.length > 0 && <SecondaryBlocks row={row} ctx={ctx} canEdit={canEdit} onRemove={onRemove} />}
                  </li>
                ))}
              </ul>
            </motion.div>
          ))}
        </div>
      )}
    </section>
  );
}

/** One whitelist entry: its pattern, kind and level, and a remove button. */
function EntryItem({ w, ctx, canEdit, onRemove }: { w: WhitelistEntry; ctx: PolicyContext; canEdit: boolean; onRemove: (w: WhitelistEntry) => void }) {
  // The level is shown only for packs that have projects or spaces inside a target (D56).
  const leveled = w.level === 'secondary' || ctx.hasSecondary(w.pack_id);
  return (
    <div className={`wl-item ${w.level === 'secondary' ? 'secondary' : ''}`}>
      <span className="wl-pattern">
        <code>{w.pattern}</code>
      </span>
      <AccessBadge access={w.access} />
      <span className="muted small">
        {entryKindText(w)}
        {leveled ? ` · ${w.level}` : ''} · {packLabel(w.pack_id)}
      </span>
      {canEdit && (
        <button type="button" className="btn ghost small" onClick={() => onRemove(w)} aria-label={`Remove whitelist entry ${w.pattern} (${entryKindText(w)}${w.access === 'write' ? ', write' : ''})`}>
          <Icon name="close" /> Remove
        </button>
      )}
    </div>
  );
}

/**
 * The project and space entries of one site, indented under it, each kind with the rule its
 * entries bring: a command on the site must name a listed one, or the list must hold `*`.
 */
function SecondaryBlocks({
  row,
  ctx,
  canEdit,
  onRemove,
}: {
  row: PrimaryRow<WhitelistEntry>;
  ctx: PolicyContext;
  canEdit: boolean;
  onRemove: (w: WhitelistEntry) => void;
}) {
  return (
    <div className="wl-children" role="group" aria-label={`Inside ${row.target}`}>
      {row.blocks.map((b) => (
        <div key={b.kind} className="wl-block">
          <div className="wl-block-h">
            {plural(b.kind)} in <code>{row.target}</code>
          </div>
          <ul className="wl-list">
            {b.entries.map((w) => (
              <li key={w.id}>
                <EntryItem w={w} ctx={ctx} canEdit={canEdit} onRemove={onRemove} />
              </li>
            ))}
          </ul>
          <p className={`wl-rule small ${b.hasAny ? '' : 'closed'}`}>{failClosedText(b.kind, b.parent, b.hasAny, ctx.namesNone(b.pack_id, b.kind))}</p>
        </div>
      ))}
    </div>
  );
}
