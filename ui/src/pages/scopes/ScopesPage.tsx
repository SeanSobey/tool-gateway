import { motion } from 'motion/react';
import { useId, useMemo, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import { useSession, useTenant } from '../../api/ApiContext';
import { usePeople, useScopeChanges, useScopes } from '../../api/queries';
import type { Scope, Session } from '../../api/types';
import { Badge } from '../../components/Badge';
import { Drawer } from '../../components/Drawer';
import { FormDialog } from '../../components/FormDialog';
import { Icon } from '../../components/Icon';
import { PageHeader } from '../../components/Page';
import { SkeletonRows } from '../../components/Skeleton';
import { EmptyState, ErrorState } from '../../components/StateView';
import { useToast } from '../../components/Toast';
import { formatTime, packLabel, relativeTime } from '../../lib/format';
import { DUR, EASE_OUT, itemVariants, listVariants, reducedMotionNow, useReducedMotion } from '../../lib/motion';
import { usePolicyContext } from '../policies/shared';
import { entryKindText, failClosedText, nestBySite, plural } from '../../lib/targets';
import { CreateScope } from './CreateScope';
import { EnvName } from '../../components/EnvName';
import './Scopes.css';

export const STATUS_TONE = { active: 'good', expired: 'neutral', revoked: 'crit', spent: 'warn' } as const;
export const STATUS_LABEL = { active: 'Active', expired: 'Expired', revoked: 'Revoked', spent: 'Budget spent' } as const;

/** The scope and every scope created from it, as the core revokes them together. */
export function descendants(all: Scope[], root: Scope): Scope[] {
  const out: Scope[] = [];
  const walk = (id: string) => {
    for (const s of all.filter((x) => x.parent_scope_id === id)) {
      out.push(s);
      walk(s.id);
    }
  };
  walk(root.id);
  return out;
}

/** Scopes with children under their parent, depth first, newest roots first. */
function asTree(all: Scope[]): { scope: Scope; depth: number }[] {
  const ids = new Set(all.map((s) => s.id));
  const out: { scope: Scope; depth: number }[] = [];
  const add = (s: Scope, depth: number) => {
    out.push({ scope: s, depth });
    all.filter((x) => x.parent_scope_id === s.id).forEach((c) => add(c, depth + 1));
  };
  all.filter((s) => !s.parent_scope_id || !ids.has(s.parent_scope_id)).forEach((s) => add(s, 0));
  return out;
}

export function ScopesPage() {
  const { tenant, tenantId, me, can } = useTenant();
  const q = useScopes();
  const people = usePeople();
  const reduce = useReducedMotion();
  const [params, setParams] = useSearchParams();
  const openId = params.get('scope');
  const [creating, setCreating] = useState(false);
  const scopes = useMemo(() => q.data ?? [], [q.data]);
  const tree = useMemo(() => asTree(scopes), [scopes]);
  const opened = scopes.find((s) => s.id === openId) ?? null;
  const session = me?.session ?? null;
  const sessionHere = !!session && !session.revoked_at && session.tenant_id === tenantId;
  const who = (id: string) => people.data?.find((p) => p.id === id)?.display_name ?? id;

  const open = (id: string) =>
    setParams((x) => {
      const n = new URLSearchParams(x);
      n.set('scope', id);
      return n;
    });
  const close = () =>
    setParams((x) => {
      const n = new URLSearchParams(x);
      n.delete('scope');
      return n;
    });

  return (
    <div className="page">
      <PageHeader
        eyebrow={tenant?.name ?? 'Tenant'}
        title="Scopes and sessions"
        lead="A scope narrows a session for a subagent: some commands, some targets, one environment, an expiry and a call budget. It can only be narrower than the session or scope it comes from. Revoking a scope revokes every scope created from it."
        actions={
          <button type="button" className="btn primary" onClick={() => setCreating(true)} disabled={!sessionHere}>
            <Icon name="key" /> New scope
          </button>
        }
      />

      <SessionCard session={session} scopes={scopes} />

      {!sessionHere && session && (
        <div className="notice info" role="note">
          Your session belongs to another tenant. A scope is created in its session’s tenant: switch to it to create one.
        </div>
      )}

      <section className="panel" aria-labelledby="scopes-h">
        <div className="panel-head">
          <h2 id="scopes-h">Scopes</h2>
          <span className="muted small">{can('tenant-admin') ? 'Every scope in this tenant, newest first.' : 'Your own scopes, newest first.'}</span>
        </div>
        {q.isLoading ? (
          <SkeletonRows rows={4} cols={5} label="Loading scopes" />
        ) : q.error ? (
          <ErrorState error={q.error} what="scopes" onRetry={() => void q.refetch()} />
        ) : scopes.length === 0 ? (
          <EmptyState title="No scopes yet">
            Create one to hand a subagent fewer commands than you have. Agents create them with tg scope create too.
          </EmptyState>
        ) : (
          <motion.ul className="scope-list" variants={listVariants(tree.length, reduce)} initial={reducedMotionNow() ? false : 'hidden'} animate="show">
            {tree.map(({ scope: s, depth }) => (
              <motion.li key={s.id} variants={itemVariants} className={`scope-row ${s.status}`} style={{ paddingLeft: 12 + depth * 22 }}>
                {depth > 0 && <span className="scope-branch" aria-hidden="true" style={{ left: depth * 22 - 8 }} />}
                <button type="button" className="scope-open" onClick={() => open(s.id)} aria-label={`Show scope ${s.id}`}>
                  <span className="scope-cmds">
                    {s.allowed_commands.map((c) => (
                      <code key={`${c.pack_id} ${c.command_pattern}`}>
                        {c.pack_id} {c.command_pattern}
                      </code>
                    ))}
                  </span>
                  <span className="muted small">
                    {s.id}
                    {depth > 0 ? ' · child scope' : ''}
                    {s.person_id !== me?.person.id ? ` · ${who(s.person_id)}` : ''}
                  </span>
                </button>
                <Budget scope={s} compact />
                <span className="scope-meta">
                  <Badge tone={STATUS_TONE[s.status]}>{STATUS_LABEL[s.status]}</Badge>
                  <span className="muted small">
                    {s.status === 'revoked' && s.revoked_at ? `revoked ${relativeTime(s.revoked_at)}` : s.status === 'expired' ? `expired ${relativeTime(s.expires_at)}` : `expires ${relativeTime(s.expires_at)}`}
                  </span>
                </span>
              </motion.li>
            ))}
          </motion.ul>
        )}
      </section>

      <Drawer open={!!opened} onClose={close} eyebrow="Scope" title={opened?.id ?? ''} width={620}>
        {opened && <ScopeDetail scope={opened} all={scopes} onOpen={open} who={who} />}
      </Drawer>
      {creating && <CreateScope onClose={() => setCreating(false)} />}
    </div>
  );
}

/** Calls used and left, as a bar that fills with motion. */
export function Budget({ scope: s, compact }: { scope: Scope; compact?: boolean }) {
  const pct = s.max_calls > 0 ? Math.min(100, (s.calls_used / s.max_calls) * 100) : 100;
  return (
    <span className={`budget ${compact ? 'compact' : ''}`} aria-label={`${s.calls_used} of ${s.max_calls} calls used, ${s.calls_left} left`}>
      <span className="budget-track" aria-hidden="true">
        <motion.span
          className={`budget-fill ${s.calls_left === 0 ? 'spent' : pct > 80 ? 'high' : ''}`}
          initial={reducedMotionNow() ? false : { scaleX: 0 }}
          animate={{ scaleX: pct / 100 }}
          transition={{ duration: DUR.slow, ease: EASE_OUT }}
        />
      </span>
      <span className="small num">
        {s.calls_used} / {s.max_calls}
        {!compact && <span className="muted"> · {s.calls_left} left</span>}
      </span>
    </span>
  );
}

function ScopeDetail({ scope: s, all, onOpen, who }: { scope: Scope; all: Scope[]; onOpen: (id: string) => void; who: (id: string) => string }) {
  const { tenantId } = useTenant();
  const owner = useMemo(() => ({ kind: 'tenant' as const, tenantId: tenantId ?? '' }), [tenantId]);
  const ctx = usePolicyContext(owner);
  const { revokeScope } = useScopeChanges();
  const toast = useToast();
  const [confirm, setConfirm] = useState(false);
  const below = descendants(all, s);
  const liveBelow = below.filter((x) => !x.revoked_at);
  const parent = s.parent_scope_id ? all.find((x) => x.id === s.parent_scope_id) : undefined;

  return (
    <>
      <div className="detail-badges">
        <Badge tone={STATUS_TONE[s.status]}>{STATUS_LABEL[s.status]}</Badge>
        {s.parent_scope_id ? <Badge tone="outline">Child scope</Badge> : <Badge tone="outline">From a session</Badge>}
      </div>
      <section aria-label="Budget" className="scope-budget-card">
        <div className="eyebrow">Call budget</div>
        <Budget scope={s} />
        <p className="muted small">A child scope has its own budget; it does not draw from this one.</p>
      </section>
      <section aria-label="Commands">
        <h3 className="detail-h">Commands</h3>
        <ul className="plain-list">
          {s.allowed_commands.map((c) => (
            <li key={`${c.pack_id} ${c.command_pattern}`}>
              <code>
                {c.pack_id} {c.command_pattern}
              </code>{' '}
              <span className="muted small">{packLabel(c.pack_id)}</span>
            </li>
          ))}
        </ul>
      </section>
      <section aria-label="Targets">
        <h3 className="detail-h">Targets</h3>
        {s.allowed_targets.length === 0 ? (
          <p className="muted">Not narrowed: the session’s whitelists apply in full.</p>
        ) : (
          <ul className="plain-list">
            {nestBySite(s.allowed_targets).map((row) => (
              <li key={`${row.pack_id} ${row.entry?.target_kind ?? ''} ${row.target}`}>
                {row.entry ? (
                  <>
                    <code>{row.entry.pattern}</code> <span className="muted small">{row.entry.target_kind} · {packLabel(row.entry.pack_id)}</span>
                  </>
                ) : (
                  <>
                    <code>{row.target}</code> <span className="muted small">not listed itself · {packLabel(row.pack_id)}</span>
                  </>
                )}
                {row.blocks.map((b) => (
                  <div key={b.kind} className="scope-secondary" role="group" aria-label={`${plural(b.kind)} in ${b.parent}`}>
                    <ul className="plain-list">
                      {b.entries.map((t) => (
                        <li key={t.pattern}>
                          <code>{t.pattern}</code> <span className="muted small">{entryKindText(t)}</span>
                        </li>
                      ))}
                    </ul>
                    <p className={`muted small scope-rule ${b.hasAny ? '' : 'closed'}`}>{failClosedText(b.kind, b.parent, b.hasAny, ctx.namesNone(b.pack_id, b.kind))}</p>
                  </div>
                ))}
              </li>
            ))}
          </ul>
        )}
      </section>
      <dl className="kv">
        <dt>Environment</dt>
        <dd>
          <EnvName env={s.environment} id={s.environment_id} none={<span className="muted">Any (packs with environments use the request’s)</span>} />
        </dd>
        <dt>Person</dt>
        <dd>{who(s.person_id)}</dd>
        <dt>Created</dt>
        <dd>{formatTime(s.created_at)}</dd>
        <dt>Expires</dt>
        <dd>
          {formatTime(s.expires_at)} <span className="muted">({relativeTime(s.expires_at)})</span>
        </dd>
        <dt>Revoked</dt>
        <dd>{s.revoked_at ? formatTime(s.revoked_at) : <span className="muted">No</span>}</dd>
        <dt>Parent</dt>
        <dd>
          {s.parent_scope_id ? (
            parent ? (
              <button type="button" className="link-btn" onClick={() => onOpen(parent.id)}>
                {parent.id}
              </button>
            ) : (
              <code>{s.parent_scope_id}</code>
            )
          ) : (
            <span className="muted">None: created from session <code>{s.session_id}</code></span>
          )}
        </dd>
        <dt>Scopes below</dt>
        <dd>
          {below.length === 0 ? (
            <span className="muted">None</span>
          ) : (
            <span className="btnrow">
              {below.map((b) => (
                <button key={b.id} type="button" className="link-btn" onClick={() => onOpen(b.id)}>
                  {b.id}
                </button>
              ))}
            </span>
          )}
        </dd>
      </dl>
      {!s.revoked_at && (
        <div className="btnrow">
          <button type="button" className="btn small" onClick={() => setConfirm(true)}>
            <Icon name="lock" /> Revoke scope{liveBelow.length ? ` and ${liveBelow.length} below` : ''}
          </button>
        </div>
      )}
      <FormDialog
        open={confirm}
        onClose={() => setConfirm(false)}
        title={`Revoke scope ${s.id}`}
        summary={
          <>
            <p>Its token stops working at once.</p>
            {liveBelow.length > 0 ? (
              <p>
                <b>
                  {liveBelow.length} scope{liveBelow.length === 1 ? '' : 's'} created from it {liveBelow.length === 1 ? 'is' : 'are'} revoked too:
                </b>{' '}
                {liveBelow.map((x) => x.id).join(', ')}.
              </p>
            ) : (
              <p>No scope was created from it.</p>
            )}
          </>
        }
        confirmLabel={liveBelow.length ? `Revoke ${liveBelow.length + 1} scopes` : 'Revoke scope'}
        reason="optional"
        danger
        onSubmit={async (reason) => {
          const r = await revokeScope.mutateAsync({ id: s.id, ...(reason ? { reason } : {}) });
          toast({ tone: 'good', title: `Revoked ${r.revoked.length} scope${r.revoked.length === 1 ? '' : 's'}`, detail: r.revoked.join(', ') });
        }}
      />
    </>
  );
}

/** The session this browser holds, with revoke: its scopes go with it. */
function SessionCard({ session, scopes }: { session: Session | null; scopes: Scope[] }) {
  const { tenants } = useTenant();
  const { session: browser } = useSession();
  const { revokeSession } = useScopeChanges();
  const toast = useToast();
  const [confirm, setConfirm] = useState(false);
  const id = useId();
  if (!session) return null;
  const live = scopes.filter((x) => x.session_id === session.id && (x.status === 'active' || x.status === 'spent'));
  return (
    <section className="panel session-card-panel" aria-labelledby={`${id}-h`}>
      <div className="session-card-main">
        <span className="session-card-icon" aria-hidden="true">
          <Icon name="key" size={18} />
        </span>
        <div>
          <h2 id={`${id}-h`}>Your session</h2>
          <p className="muted small">
            <code>{session.id}</code> · {session.client_kind} · in {tenants.find((t) => t.id === session.tenant_id)?.name ?? session.tenant_id} · started{' '}
            {relativeTime(session.started_at)}
            {session.expires_at ? ` · ends ${relativeTime(session.expires_at)}` : ''}
          </p>
          <p className="muted small">This browser holds a session token, never a scope token. Its token is kept in this tab only.</p>
        </div>
      </div>
      {!session.revoked_at && (
        <button type="button" className="btn small" onClick={() => setConfirm(true)}>
          Revoke session
        </button>
      )}
      <FormDialog
        open={confirm}
        onClose={() => setConfirm(false)}
        title="Revoke your session"
        summary={
          <>
            <p>The session’s token stops working at once{browser.getState().status === 'signed-in' ? ', so this tab signs out: run tg ui to sign in again' : ''}.</p>
            <p>
              <b>
                {live.length === 0 ? 'It has no live scopes.' : `${live.length} scope${live.length === 1 ? '' : 's'} descended from it ${live.length === 1 ? 'is' : 'are'} revoked too.`}
              </b>
            </p>
          </>
        }
        confirmLabel="Revoke session"
        reason="optional"
        danger
        onSubmit={async (reason) => {
          const r = await revokeSession.mutateAsync({ tenantId: session.tenant_id, id: session.id, ...(reason ? { reason } : {}) });
          toast({ tone: 'good', title: 'Session revoked', detail: `${(r.revoked_scopes ?? []).length} scopes revoked with it.` });
          if (browser.getState().status === 'signed-in') browser.signOut();
        }}
      />
    </section>
  );
}
