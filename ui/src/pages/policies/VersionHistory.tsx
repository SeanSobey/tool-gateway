import { motion } from 'motion/react';
import { useId, useState } from 'react';
import { usePolicyChanges, usePolicyVersion, usePolicyVersions } from '../../api/queries';
import type { PolicyOwner, PolicyVersion } from '../../api/types';
import { Badge } from '../../components/Badge';
import { Drawer } from '../../components/Drawer';
import { ReasonDialog, type ReasonRequest } from '../../components/FormDialog';
import { Icon } from '../../components/Icon';
import { SkeletonRows } from '../../components/Skeleton';
import { EmptyState, ErrorState } from '../../components/StateView';
import { useToast } from '../../components/Toast';
import { formatTime, packLabel, relativeTime } from '../../lib/format';
import { itemVariants, listVariants, reducedMotionNow, useReducedMotion } from '../../lib/motion';
import { describeSubject } from '../../lib/policy';
import { entryKindText } from '../../lib/targets';
import { NestedEntryList } from './EntryList';
import { EnvName } from '../../components/EnvName';
import type { PolicyContext } from './shared';

/** Every version of one owner's policy, newest first, with a look at each and rollback. */
export function VersionHistory({ owner, ctx, canEdit }: { owner: PolicyOwner; ctx: PolicyContext; canEdit: boolean }) {
  const q = usePolicyVersions(owner);
  const { rollback } = usePolicyChanges(owner);
  const toast = useToast();
  const [viewing, setViewing] = useState<number | null>(null);
  const [request, setRequest] = useState<ReasonRequest | null>(null);
  const reduce = useReducedMotion();
  const hId = useId();
  const versions = q.data ?? [];
  const current = versions.find((v) => v.current);
  const author = (v: PolicyVersion) =>
    v.author?.display_name ?? (v.author_person_id ? (ctx.names.person?.(v.author_person_id) ?? v.author_person_id) : 'the gateway');

  const askRollback = (v: PolicyVersion) =>
    setRequest({
      title: `Roll back to version ${v.number}`,
      summary: (
        <>
          <p>
            Version {v.number} becomes current again{current ? `, replacing version ${current.number}` : ''}. No version is changed or removed;
            the next change is numbered after the highest so far.
          </p>
          <p className="small">Version {v.number} was saved because: “{v.reason}”</p>
        </>
      ),
      confirmLabel: `Roll back to version ${v.number}`,
      danger: true,
      submit: async (reason) => {
        await rollback.mutateAsync({ version: v.number, reason });
        toast({ tone: 'good', title: `Version ${v.number} is now current`, detail: 'Rolled back. The next request uses it.' });
      },
    });

  return (
    <section className="panel" aria-labelledby={hId}>
      <div className="panel-head">
        <h2 id={hId}>Version history</h2>
        <span className="muted small">Every change makes a new version with its author, time and reason.</span>
      </div>
      {q.isLoading ? (
        <SkeletonRows rows={5} cols={4} label="Loading versions" />
      ) : q.error ? (
        <ErrorState error={q.error} what="the versions" onRetry={() => void q.refetch()} />
      ) : versions.length === 0 ? (
        <EmptyState title="No versions yet" compact>
          The first change to this policy creates version 1.
        </EmptyState>
      ) : (
        <motion.ol className="versions-list" variants={listVariants(versions.length, reduce)} initial={reducedMotionNow() ? false : 'hidden'} animate="show">
          {versions.map((v) => (
            <motion.li key={v.id} variants={itemVariants} className={`version-row ${v.current ? 'current' : ''}`} layout="position">
              <span className="version-dot" aria-hidden="true" />
              <div className="version-main">
                <div className="version-title">
                  <b>Version {v.number}</b>
                  {v.current && <Badge tone="brand">Current</Badge>}
                  <span className="muted small">
                    {formatTime(v.created_at)} · {relativeTime(v.created_at)} · {author(v)}
                  </span>
                </div>
                <p className="version-reason">{v.reason}</p>
              </div>
              <div className="btnrow version-actions">
                <button type="button" className="btn small" onClick={() => setViewing(v.number)} aria-label={`Show version ${v.number}`}>
                  Show
                </button>
                {canEdit && !v.current && (
                  <button type="button" className="btn small" onClick={() => askRollback(v)} aria-label={`Roll back to version ${v.number}`}>
                    <Icon name="refresh" /> Roll back
                  </button>
                )}
              </div>
            </motion.li>
          ))}
        </motion.ol>
      )}
      <Drawer open={viewing !== null} onClose={() => setViewing(null)} eyebrow="Policy version" title={viewing !== null ? `Version ${viewing}` : ''} width={640}>
        {viewing !== null && <VersionDetail owner={owner} number={viewing} ctx={ctx} />}
      </Drawer>
      <ReasonDialog request={request} onClose={() => setRequest(null)} />
    </section>
  );
}

function VersionDetail({ owner, number, ctx }: { owner: PolicyOwner; number: number; ctx: PolicyContext }) {
  const q = usePolicyVersion(owner, number);
  if (q.isLoading) return <SkeletonRows rows={6} cols={3} label="Loading the version" />;
  if (q.error || !q.data) return <ErrorState error={q.error} what="this version" onRetry={() => void q.refetch()} compact />;
  const d = q.data;
  return (
    <>
      {d.version && (
        <dl className="kv">
          <dt>Saved</dt>
          <dd>{formatTime(d.version.created_at)}</dd>
          <dt>Reason</dt>
          <dd>{d.version.reason}</dd>
          <dt>State</dt>
          <dd>{d.version.current ? 'Current' : 'Not current'}</dd>
        </dl>
      )}
      <section aria-label="Rules as they were">
        <h3 className="detail-h">Rules ({d.rules.length})</h3>
        {d.rules.length === 0 ? (
          <p className="muted">No rules.</p>
        ) : (
          <ol className="plain-list">
            {d.rules.map((r) => (
              <li key={r.id}>
                <Badge tone={r.effect === 'allow' ? 'good' : 'crit'}>{r.effect}</Badge> <code>{r.pack_id} {r.command_pattern}</code>{' '}
                <span className="muted small">
                  {describeSubject(r, ctx.names)}
                  {r.environment_id ? (
                    <>
                      {' · '}
                      <EnvName env={r.environment} id={r.environment_id} suffix=" only" />
                    </>
                  ) : null}
                </span>
              </li>
            ))}
          </ol>
        )}
      </section>
      <section aria-label="Whitelist as it was">
        <h3 className="detail-h">Whitelist ({d.whitelist.length})</h3>
        {d.whitelist.length === 0 ? (
          <p className="muted">No entries.</p>
        ) : (
          <NestedEntryList
            entries={d.whitelist}
            meta={(w) => (
              <>
                {entryKindText(w)} · {packLabel(w.pack_id)} · {describeSubject(w, ctx.names)}
                {w.environment_id ? (
                  <>
                    {' · '}
                    <EnvName env={w.environment} id={w.environment_id} suffix=" only" />
                  </>
                ) : null}
              </>
            )}
          />
        )}
      </section>
    </>
  );
}
