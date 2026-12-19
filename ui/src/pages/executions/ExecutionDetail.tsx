import { motion } from 'motion/react';
import { reducedMotionNow } from '../../lib/motion';
import { useExecution } from '../../api/queries';
import { Badge, DecisionBadge, StatusBadge } from '../../components/Badge';
import { Loading, Skeleton } from '../../components/Skeleton';
import { ErrorState } from '../../components/StateView';
import { OPERATION_LABEL, RISK_LABEL, contentBytesText, formatBytes, formatMs, formatTime, packLabel, safeResultUrl } from '../../lib/format';
import { DUR, EASE_OUT } from '../../lib/motion';
import { DECISION_SOURCE_LABEL, DECISION_SOURCE_SHORT, describeEffectiveLimits, describeSubject } from '../../lib/policy';
import { entryKindText, plural } from '../../lib/targets';
import { EnvName } from '../../components/EnvName';
import { Link } from 'react-router-dom';

const BUDGET_MS = 50;

export function ExecutionDetailView({ id }: { id: string }) {
  const q = useExecution(id);
  if (q.isLoading) {
    return (
      <Loading label="Loading execution">
        <div style={{ display: 'grid', gap: 12 }}>
          <Skeleton width="40%" height={22} />
          <Skeleton height={60} />
          <Skeleton width="70%" />
          <Skeleton width="55%" />
          <Skeleton height={120} />
        </div>
      </Loading>
    );
  }
  if (q.error || !q.data) return <ErrorState error={q.error} what="this execution" onRetry={() => void q.refetch()} compact />;
  const e = q.data;
  const ran = e.status !== 'not_run';
  const total = e.gateway_ms + e.backend_ms;

  return (
    <>
      <div className="ex-head">
        <code className="ex-cmd">
          {e.pack_id} {e.command_path ?? '(not in grammar)'}
        </code>
        <div className="detail-badges">
          <DecisionBadge decision={e.decision} />
          <StatusBadge status={e.status} />
          {e.operation && <Badge tone="neutral">{OPERATION_LABEL[e.operation]}</Badge>}
          {e.risk && <Badge tone="outline">{RISK_LABEL[e.risk]}</Badge>}
          {e.cache_hit && <Badge tone="info">No backend run</Badge>}
          {e.unverified_version && <Badge tone="warn">Unverified version</Badge>}
          {e.truncated && <Badge tone="warn">Output truncated</Badge>}
        </div>
        <span className="muted small">{formatTime(e.started_at)}</span>
      </div>

      <section className={`decision-card ${e.decision}`} aria-label="Decision">
        <div className="eyebrow">Why</div>
        <p>{e.decision_reason}</p>
        <dl className="kv">
          <dt>Decided by</dt>
          <dd>
            <b>{DECISION_SOURCE_SHORT[e.decision_source]}</b> <span className="muted">· {DECISION_SOURCE_LABEL[e.decision_source]}</span>
          </dd>
          <dt>Rule</dt>
          <dd>
            {e.rule ? (
              <>
                <b>{e.rule.effect}</b> <code>{e.rule.pack_id} {e.rule.command_pattern}</code>{' '}
                <span className="muted">
                  · rule {e.rule.position} · {describeSubject(e.rule)}
                  {e.rule.environment_id ? (
                    <>
                      {' · '}
                      <EnvName env={e.rule.environment} id={e.rule.environment_id} suffix=" only" />
                    </>
                  ) : null}
                </span>
              </>
            ) : e.rule_id ? (
              <>
                <code>{e.rule_id}</code> <span className="muted">(a platform rule; only platform administrators see its details)</span>
              </>
            ) : (
              <span className="muted">None: {e.decision === 'allow' ? 'no rule was recorded' : 'no rule allowed it, or a check before policy decided'}</span>
            )}
          </dd>
          <dt>Whitelist entry</dt>
          <dd>
            {e.whitelist_entry ? (
              <>
                <code>{e.whitelist_entry.pattern}</code>{' '}
                <span className="muted">
                  · {e.whitelist_entry.target_kind} · {e.whitelist_entry.access} access · {describeSubject(e.whitelist_entry)}
                  {e.whitelist_entry.environment_id ? (
                    <>
                      {' · '}
                      <EnvName env={e.whitelist_entry.environment} id={e.whitelist_entry.environment_id} suffix=" only" />
                    </>
                  ) : null}
                </span>
              </>
            ) : e.whitelist_entry_id ? (
              <code>{e.whitelist_entry_id}</code>
            ) : (
              <span className="muted">{e.target_kind ? 'None matched' : 'Not checked: the command has no target'}</span>
            )}
          </dd>
          {e.secondary_target_kind && (
            <>
              <dt>{e.secondary_target_kind[0]!.toUpperCase() + e.secondary_target_kind.slice(1)} whitelist entry</dt>
              <dd>
                {e.secondary_whitelist_entry ? (
                  <>
                    <code>{e.secondary_whitelist_entry.pattern}</code>{' '}
                    <span className="muted">
                      · {entryKindText(e.secondary_whitelist_entry)} · {describeSubject(e.secondary_whitelist_entry)}
                    </span>
                  </>
                ) : e.secondary_whitelist_entry_id ? (
                  <code>{e.secondary_whitelist_entry_id}</code>
                ) : (
                  <span className="muted">
                    None: no whitelist lists {plural(e.secondary_target_kind)} for this {e.target_kind ?? 'target'}, or the request was denied at or before the
                    whitelist
                  </span>
                )}
              </dd>
            </>
          )}
          <dt>Policy version</dt>
          <dd>
            {e.policy_version_id ? (
              <>
                <code>{e.policy_version_id}</code>
                {e.policy_version_number !== null && <> (version {e.policy_version_number})</>}
              </>
            ) : (
              <span className="muted">None</span>
            )}
          </dd>
        </dl>
      </section>

      <section aria-label="Timing">
        <h3 className="detail-h">Timing</h3>
        <div className="timing">
          <TimingBar label="Gateway" ms={e.gateway_ms} total={total} tone={e.gateway_ms > BUDGET_MS ? 'crit' : 'good'} note={e.gateway_ms > BUDGET_MS ? `over the ${BUDGET_MS} ms budget` : `within the ${BUDGET_MS} ms budget`} />
          <TimingBar label="Backend" ms={ran ? e.backend_ms : null} total={total} tone="info" note={!ran ? 'not run' : e.cache_hit ? 'from the cache or a shared run' : undefined} />
        </div>
      </section>

      <section aria-label="Request">
        <h3 className="detail-h">Request</h3>
        <dl className="kv">
          <dt>Target</dt>
          <dd>{e.target ? <><code>{e.target}</code> <span className="muted">({e.target_kind})</span></> : 'None'}</dd>
          {e.secondary_target_kind && (
            <>
              <dt>Inside the target</dt>
              <dd>
                {e.secondary_target ? (
                  <>
                    <code>{e.secondary_target}</code> <span className="muted">({e.secondary_target_kind})</span>
                  </>
                ) : (
                  <span className="muted">Names no {e.secondary_target_kind}</span>
                )}
              </dd>
            </>
          )}
          <dt>Person</dt>
          <dd>{e.person?.display_name ?? e.person_id}</dd>
          <dt>Connection</dt>
          <dd>{e.connection ? `${e.connection.name} (${packLabel(e.connection.pack_id)})` : '—'}</dd>
          <dt>Backend version</dt>
          <dd>
            <code>{e.backend_version_id ?? '—'}</code>
            {e.unverified_version && <span className="muted"> · no exact grammar for this host version; nearest older grammar used</span>}
          </dd>
          <dt>Session</dt>
          <dd><code>{e.session_id}</code></dd>
          <dt>Scope</dt>
          <dd>
            {e.scope_id ? (
              <Link to={`/scopes?scope=${encodeURIComponent(e.scope_id)}`}>
                <code>{e.scope_id}</code>
              </Link>
            ) : (
              'None (session only)'
            )}
          </dd>
          <dt>Limits</dt>
          <dd>
            {e.effective_limits && describeEffectiveLimits(e.effective_limits).length ? (
              <ul className="limit-list">
                {describeEffectiveLimits(e.effective_limits).map((x) => (
                  <li key={x}>{x}</li>
                ))}
              </ul>
            ) : (
              <span className="muted">The integration’s own</span>
            )}
          </dd>
          <dt>Trace id</dt>
          <dd><code>{e.trace_id}</code></dd>
          <dt>Request hash</dt>
          <dd>{e.request_hash ? <code>{e.request_hash}</code> : <span className="muted">—</span>}</dd>
        </dl>
        <div className="args">
          <div className="eyebrow">Arguments, after redaction</div>
          <pre className="code-block">{JSON.stringify(e.arguments, null, 2)}</pre>
        </div>
      </section>

      <section aria-label="Result">
        <h3 className="detail-h">Result</h3>
        <dl className="kv">
          <dt>Status</dt>
          <dd><StatusBadge status={e.status} /></dd>
          <dt>Exit code</dt>
          <dd className="num">{e.exit_code}</dd>
          <dt>Result size</dt>
          <dd className="num">{ran ? formatBytes(e.result_bytes) : '—'}{e.truncated ? ' (cut at the size limit)' : ''}</dd>
          <dt>Cache</dt>
          <dd>
            {e.cache_hit
              ? 'No backend ran for this request: its output came from the read cache, or from a run shared with identical requests in flight. It was still checked, counted and logged.'
              : 'The backend ran for this request.'}
          </dd>
          {e.result_ref !== null && (
            <>
              <dt>What it made</dt>
              <dd>
                {(() => {
                  const href = safeResultUrl(e.result_url);
                  return href ? (
                    <a href={href} target="_blank" rel="noopener noreferrer">
                      {e.result_ref}
                    </a>
                  ) : (
                    <span>
                      {e.result_ref}
                      {e.result_url ? <span className="muted"> ({e.result_url}, not linked: only an https address is)</span> : null}
                    </span>
                  );
                })()}
              </dd>
            </>
          )}
          {e.content && e.content.length > 0 && (
            <>
              <dt>Content sent</dt>
              <dd>
                <ul className="limit-list" aria-label="Content values">
                  {e.content.map((c) => (
                    <li key={c.flag}>
                      <code>{c.flag}</code>: {contentBytesText(c.bytes)} <span className="muted">(the text is never logged)</span>
                    </li>
                  ))}
                </ul>
              </dd>
            </>
          )}
          {e.error && (
            <>
              <dt>Error</dt>
              <dd className="err-text">{e.error}</dd>
            </>
          )}
        </dl>
      </section>
    </>
  );
}

function TimingBar({ label, ms, total, tone, note }: { label: string; ms: number | null; total: number; tone: 'good' | 'crit' | 'info'; note?: string }) {
  const pct = ms && total ? Math.max(2, (ms / total) * 100) : 0;
  return (
    <div className="tbar">
      <div className="tbar-label">
        <b>{label}</b>
        <span className="num">{formatMs(ms)}</span>
        {note && <span className="muted small">{note}</span>}
      </div>
      <div className="tbar-track" aria-hidden="true">
        <motion.span
          className={`tbar-fill ${tone}`}
          initial={reducedMotionNow() ? false : { scaleX: 0 }}
          animate={{ scaleX: pct / 100 }}
          transition={{ duration: DUR.slow, ease: EASE_OUT, delay: 0.1 }}
        />
      </div>
    </div>
  );
}
