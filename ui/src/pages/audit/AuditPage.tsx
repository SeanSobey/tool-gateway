import { motion } from 'motion/react';
import { useEffect, useId, useState, type KeyboardEvent } from 'react';
import { useTenant } from '../../api/ApiContext';
import { errorMessage } from '../../api/errors';
import { useAudit, useVerifyAudit } from '../../api/queries';
import type { AuditEvent } from '../../api/types';
import { Badge } from '../../components/Badge';
import { Drawer } from '../../components/Drawer';
import { Icon } from '../../components/Icon';
import { PageHeader } from '../../components/Page';
import { SkeletonRows } from '../../components/Skeleton';
import { EmptyState, ErrorState } from '../../components/StateView';
import { formatTime } from '../../lib/format';
import { DUR, EASE_OUT, Presence, SPRING_SNAPPY, reducedMotionNow, staggerFor, useReducedMotion } from '../../lib/motion';
import './Audit.css';

const PAGE_SIZE = 25;

function actionTone(action: string) {
  if (action.endsWith('.disable') || action.endsWith('.end') || action === 'policy.rollback') return 'warn' as const;
  if (action === 'membership.role.set') return 'info' as const;
  if (action.endsWith('.create') || action.endsWith('.enable')) return 'good' as const;
  return 'neutral' as const;
}

export function AuditPage() {
  const { tenant, tenantId, isPlatformAdmin } = useTenant();
  const [scope, setScope] = useState<'tenant' | 'all'>('tenant');
  const [cursors, setCursors] = useState<(string | null)[]>([null]);
  const [openSeq, setOpenSeq] = useState<number | null>(null);
  const id = useId();
  const reduce = useReducedMotion();
  const cursor = cursors[cursors.length - 1] ?? null;
  const q = useAudit(scope, cursor, PAGE_SIZE);
  const rows = q.data?.items ?? [];
  const opened = rows.find((e) => e.seq === openSeq) ?? null;

  useEffect(() => setCursors([null]), [scope, tenantId]);

  return (
    <div className="page">
      <PageHeader
        eyebrow={scope === 'all' ? 'Whole gateway' : (tenant?.name ?? 'Tenant')}
        title="Audit log"
        lead="Every administrative change, newest first, with who made it, when and why. Each row carries a hash of the one before it, so a gap or an edit can be detected."
      />

      <div className="audit-bar">
        {isPlatformAdmin && (
          <fieldset className="field">
            <legend className="label">Events of</legend>
            <div className="seg">
              {(
                [
                  { v: 'tenant', label: tenant?.name ?? 'This tenant' },
                  { v: 'all', label: 'The whole gateway' },
                ] as const
              ).map((o) => (
                <button key={o.v} type="button" aria-pressed={scope === o.v} onClick={() => setScope(o.v)}>
                  {scope === o.v && <motion.span layoutId={`${id}-scope`} className="seg-fill" transition={{ duration: DUR.base, ease: EASE_OUT }} />}
                  {o.label}
                </button>
              ))}
            </div>
          </fieldset>
        )}
      </div>

      {isPlatformAdmin && <VerifyPanel />}

      <section className="panel" aria-labelledby={`${id}-h`}>
        <div className="panel-head">
          <h2 id={`${id}-h`}>Events</h2>
          <span className="muted small" aria-live="polite">
            {q.isFetching && !q.isLoading ? 'Updating…' : `Page ${cursors.length}`}
          </span>
        </div>
        {q.isLoading ? (
          <SkeletonRows rows={8} cols={5} label="Loading audit events" />
        ) : q.error ? (
          <ErrorState error={q.error} what="audit events" onRetry={() => void q.refetch()} />
        ) : rows.length === 0 ? (
          <EmptyState kind="quiet" title="No events yet">
            Changes to this tenant's catalog, policy, profiles, connections and members appear here.
          </EmptyState>
        ) : (
          <div className="tablewrap">
            <table className="data audit-table">
              <caption className="sr-only">Audit events, newest first. Select a row to see the change.</caption>
              <thead>
                <tr>
                  <th scope="col" className="num">#</th>
                  <th scope="col">Time (UTC)</th>
                  <th scope="col">Action</th>
                  <th scope="col">Object</th>
                  <th scope="col">By</th>
                  <th scope="col">Reason</th>
                </tr>
              </thead>
              <motion.tbody
                key={`${scope}-${cursor}`}
                initial={reducedMotionNow() ? false : 'hidden'}
                animate="show"
                variants={{ hidden: {}, show: { transition: reduce ? {} : { staggerChildren: staggerFor(rows.length, 0.02) } } }}
              >
                {rows.map((e) => (
                  <motion.tr
                    key={e.seq}
                    className={`clickable ${openSeq === e.seq ? 'current' : ''}`}
                    tabIndex={0}
                    aria-label={`Event ${e.seq}: ${e.action} on ${e.object_kind} ${e.object_id}. Open details.`}
                    onClick={() => setOpenSeq(e.seq)}
                    onKeyDown={(ev: KeyboardEvent) => {
                      if (ev.key === 'Enter' || ev.key === ' ') {
                        ev.preventDefault();
                        setOpenSeq(e.seq);
                      }
                    }}
                    variants={{ hidden: { opacity: 0, y: 4 }, show: { opacity: 1, y: 0, transition: { duration: DUR.base, ease: EASE_OUT } } }}
                  >
                    <td className="num">{e.seq}</td>
                    <td className="nowrap num">{formatTime(e.at).replace(' UTC', '')}</td>
                    <td>
                      <Badge tone={actionTone(e.action)}>{e.action}</Badge>
                      {e.tenant_id === null && <span className="muted small"> platform</span>}
                    </td>
                    <td className="audit-object">
                      <span className="muted small">{e.object_kind}</span> <code>{e.object_id}</code>
                    </td>
                    <td className="nowrap">{actorName(e)}</td>
                    <td className="audit-reason">{e.reason}</td>
                  </motion.tr>
                ))}
              </motion.tbody>
            </table>
          </div>
        )}
        <nav className="pager" aria-label="Pages">
          <button type="button" className="btn small" disabled={cursors.length <= 1 || q.isFetching} onClick={() => setCursors((c) => c.slice(0, -1))}>
            <Icon name="chevron" className="flip" /> Newer
          </button>
          <span className="muted small">
            Page {cursors.length} · {PAGE_SIZE} per page
          </span>
          <button
            type="button"
            className="btn small"
            disabled={!q.data?.next_cursor || q.isFetching}
            onClick={() => q.data?.next_cursor && setCursors((c) => [...c, q.data!.next_cursor])}
          >
            Older <Icon name="chevron" />
          </button>
        </nav>
      </section>

      <Drawer open={!!opened} onClose={() => setOpenSeq(null)} eyebrow="Audit event" title={opened ? `#${opened.seq} ${opened.action}` : ''} width={620}>
        {opened && <EventDetail e={opened} />}
      </Drawer>
    </div>
  );
}

/** The actor by name, as the core sends it (also someone who is no longer a member). */
function actorName(e: AuditEvent): string {
  return e.actor?.display_name ?? (e.actor_person_id ? e.actor_person_id : 'the gateway');
}

function EventDetail({ e }: { e: AuditEvent }) {
  return (
    <>
      <dl className="kv">
        <dt>When</dt>
        <dd>{formatTime(e.at)}</dd>
        <dt>By</dt>
        <dd>{actorName(e)}</dd>
        <dt>Object</dt>
        <dd>
          {e.object_kind} <code>{e.object_id}</code>
        </dd>
        <dt>Where</dt>
        <dd>{e.tenant_id === null ? 'Platform' : <code>{e.tenant_id}</code>}</dd>
        <dt>Reason</dt>
        <dd>{e.reason}</dd>
      </dl>
      <div className="audit-diff">
        <div>
          <div className="eyebrow">Before</div>
          <pre className="code-block">{e.before === null || e.before === undefined ? 'nothing' : JSON.stringify(e.before, null, 2)}</pre>
        </div>
        <div>
          <div className="eyebrow">After</div>
          <pre className="code-block">{e.after === null || e.after === undefined ? 'nothing' : JSON.stringify(e.after, null, 2)}</pre>
        </div>
      </div>
      <dl className="kv">
        <dt>Hash</dt>
        <dd>
          <code className="small">{e.hash}</code>
        </dd>
        <dt>Previous hash</dt>
        <dd>
          <code className="small">{e.prev_hash}</code>
        </dd>
      </dl>
    </>
  );
}

/** Checks the whole hash chain (what `tg admin audit verify` calls). Platform administrators. */
function VerifyPanel() {
  const v = useVerifyAudit();
  const r = v.data;
  return (
    <section className="panel verify-panel" aria-labelledby="verify-h">
      <div className="verify-head">
        <div>
          <h2 id="verify-h">Audit chain</h2>
          <p className="muted small">Reads every row and checks each one’s hash and its link to the row before.</p>
        </div>
        <button type="button" className="btn small primary" onClick={() => v.mutate()} disabled={v.isPending}>
          <Icon name="checkCircle" /> {v.isPending ? 'Checking…' : 'Check the chain'}
        </button>
      </div>
      <Presence initial={false}>
        {v.error ? (
          <motion.div key="e" className="notice crit" role="alert" initial={reducedMotionNow() ? false : { opacity: 0 }} animate={{ opacity: 1 }}>
            {errorMessage(v.error)}
          </motion.div>
        ) : r ? (
          <motion.div
            key={`${r.ok}-${r.last_seq}`}
            className={`verify-result ${r.ok ? 'ok' : 'broken'}`}
            role="status"
            initial={reducedMotionNow() ? false : { opacity: 0, y: 6 }}
            animate={{ opacity: 1, y: 0 }}
            transition={{ duration: DUR.base, ease: EASE_OUT }}
          >
            <motion.span className="verify-icon" aria-hidden="true" initial={reducedMotionNow() ? false : { scale: 0.4 }} animate={{ scale: 1 }} transition={SPRING_SNAPPY}>
              <Icon name={r.ok ? 'check' : 'alert'} size={18} />
            </motion.span>
            <div>
              <b>{r.ok ? `The chain holds: ${r.checked} rows checked.` : `The chain is broken at row ${r.break_seq}.`}</b>
              {!r.ok && r.problem && <p>{r.problem}</p>}
              <p className="muted small">
                Last row {r.last_seq}, hash <code>{r.last_hash.slice(0, 16)}…</code>. Keep the last hash somewhere else: a later check can then see rows
                removed from the end.
              </p>
            </div>
          </motion.div>
        ) : null}
      </Presence>
    </section>
  );
}
