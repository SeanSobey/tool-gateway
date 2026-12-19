import { motion } from 'motion/react';
import { reducedMotionNow } from '../lib/motion';
import { useMemo, useRef, useState } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { useTenant } from '../api/ApiContext';
import { useDashboard, useExecutions, useIntegrations } from '../api/queries';
import type { Decision, Execution, VolumeBucket } from '../api/types';
import { Badge, DecisionBadge, HealthBadge, StatusBadge } from '../components/Badge';
import { Icon } from '../components/Icon';
import { PageHeader } from '../components/Page';
import { Skeleton, SkeletonCards, SkeletonRows, Loading } from '../components/Skeleton';
import { EmptyState, ErrorState } from '../components/StateView';
import { isNotAvailable } from '../api/errors';
import { DECISION_LABEL, formatHour, formatMs, fullName, packLabel, relativeTime } from '../lib/format';
import { useLiveInterval } from '../lib/live';
import { DUR, EASE_OUT, Presence, itemVariants, listVariants, useCountUp, usePageVisible, useReducedMotion } from '../lib/motion';
import { envShown, envText } from '../lib/environments';
import './DashboardPage.css';


export function DashboardPage() {
  const { tenant } = useTenant();
  return (
    <div className="page">
      <PageHeader
        eyebrow={tenant ? tenant.name : 'Tenant'}
        title="Dashboard"
        lead="Connections, the command catalog and what agents ran in the last 24 hours."
      />
      <Kpis />
      <div className="dash-grid">
        <VolumeChart />
        <HealthPanel />
      </div>
      <div className="dash-grid">
        <RecentProblems />
        <LiveFeed />
      </div>
    </div>
  );
}

// ---- KPIs --------------------------------------------------------------------

/**
 * The dashboard endpoint is not built in the core yet (x-tg-implemented: false). Until it
 * is, its absence is a calm note, not an error.
 */
function SummaryNotAvailable() {
  return (
    <section className="panel dash-na" aria-label="Summary">
      <EmptyState kind="build" title="The summary is not available yet" compact>
        The gateway core does not serve the dashboard figures in this version. The catalog, execution history and
        integrations below have the same information.
      </EmptyState>
      <div className="btnrow dash-na-links">
        <Link to="/catalog" className="btn small">Tool catalog</Link>
        <Link to="/executions" className="btn small">Execution history</Link>
        <Link to="/integrations" className="btn small">Integrations</Link>
      </div>
    </section>
  );
}

function Kpis() {
  const q = useDashboard();
  const reduce = !!useReducedMotion();
  if (q.isLoading) return <SkeletonCards count={5} label="Loading summary" />;
  if (isNotAvailable(q.error)) return <SummaryNotAvailable />;
  if (q.error || !q.data) return <div className="panel"><ErrorState error={q.error} what="the summary" onRetry={() => void q.refetch()} compact /></div>;
  const d = q.data;
  const total = d.volume_24h.reduce((n, b) => n + b.allow + b.deny + b.refused + b.limited, 0);
  const blocked = d.volume_24h.reduce((n, b) => n + b.deny + b.refused, 0);
  return (
    <motion.ul className="kpis" variants={listVariants(5, reduce)} initial={reducedMotionNow() ? false : 'hidden'} animate="show" aria-label="Summary">
      <Kpi label="Commands discovered" value={d.command_counts.discovered} sub="across all integrations" to="/catalog" />
      <Kpi label="Enabled for this tenant" value={d.command_counts.enabled} sub="everything else is denied" to="/catalog" />
      <Kpi
        label="Awaiting review"
        value={d.command_counts.awaiting_review}
        sub="new or changed; cannot be enabled yet"
        tone={d.command_counts.awaiting_review > 0 ? 'warn' : undefined}
        to="/catalog"
      />
      <Kpi label="Executions, 24 h" value={total} sub={`${blocked} denied or refused`} to="/executions" />
      <GatewayKpi p50={d.gateway_ms.p50} p95={d.gateway_ms.p95} budget={d.gateway_ms.budget_ms} samples={d.gateway_ms.samples} />
    </motion.ul>
  );
}

function Kpi({ label, value, sub, tone, to }: { label: string; value: number; sub: string; tone?: 'warn'; to: string }) {
  const shown = useCountUp(value);
  return (
    <motion.li variants={itemVariants} className={`panel kpi ${tone ?? ''}`}>
      <Link to={to} className="kpi-link">
        <span className="eyebrow">{label}</span>
        <span className="kpi-value num" aria-hidden="true">
          {shown}
        </span>
        <span className="sr-only">{value}</span>
        <span className="kpi-sub">{sub}</span>
      </Link>
    </motion.li>
  );
}

function GatewayKpi({ p50, p95, budget, samples }: { p50: number; p95: number; budget: number; samples: number }) {
  const shown = useCountUp(p95);
  const over = p95 > budget;
  const pct = Math.min(100, (p95 / (budget * 1.5)) * 100);
  return (
    <motion.li variants={itemVariants} className={`panel kpi ${over ? 'crit' : ''}`}>
      <div className="kpi-link">
        <span className="eyebrow">Gateway time, p95</span>
        <span className="kpi-value num">
          <span aria-hidden="true">{shown}</span>
          <span className="sr-only">{p95}</span>
          <small> ms</small>
        </span>
        <div className="meter" role="img" aria-label={`p95 ${p95} ms against a ${budget} ms budget`}>
          <motion.span
            className={`meter-fill ${over ? 'over' : ''}`}
            initial={reducedMotionNow() ? false : { scaleX: 0 }}
            animate={{ scaleX: pct / 100 }}
            transition={{ duration: DUR.slow, ease: EASE_OUT, delay: 0.15 }}
          />
          <span className="meter-budget" style={{ left: `${(1 / 1.5) * 100}%` }} />
        </div>
        <span className="kpi-sub">
          p50 {p50} ms · budget {budget} ms {over ? '· over budget' : '· within budget'}
        </span>
        <span className="kpi-sub">{samples === 0 ? 'No calls in the last 24 hours' : `based on ${samples} call${samples === 1 ? '' : 's'}`}</span>
      </div>
    </motion.li>
  );
}

// ---- chart -------------------------------------------------------------------

// The volume's series: every decision but approval (D153), which the core's
// buckets do not count yet.
const SERIES: { key: Exclude<Decision, 'approval'>; label: string }[] = [
  { key: 'allow', label: DECISION_LABEL.allow },
  { key: 'limited', label: DECISION_LABEL.limited },
  { key: 'refused', label: DECISION_LABEL.refused },
  { key: 'deny', label: DECISION_LABEL.deny },
];

function bucketTotal(b: VolumeBucket) {
  return b.allow + b.limited + b.refused + b.deny;
}

function VolumeChart() {
  const q = useDashboard();
  const [hover, setHover] = useState<number | null>(null);
  const buckets = q.data?.volume_24h ?? [];
  const max = Math.max(4, ...buckets.map(bucketTotal));
  const niceMax = Math.ceil(max / 4) * 4;

  return (
    <section className="panel chart-panel" aria-labelledby="vol-h">
      <div className="panel-head">
        <h2 id="vol-h">Executions per hour</h2>
        <ul className="legend" aria-label="Legend">
          {SERIES.map((s) => (
            <li key={s.key}>
              <i className={`sw ${s.key}`} aria-hidden="true" />
              {s.label}
            </li>
          ))}
        </ul>
      </div>
      <div className="panel-body">
        {q.isLoading ? (
          <Loading label="Loading chart">
            <div className="chart-skel">
              {Array.from({ length: 24 }, (_, i) => (
                <Skeleton key={i} height={30 + ((i * 37) % 120)} />
              ))}
            </div>
          </Loading>
        ) : isNotAvailable(q.error) ? (
          <EmptyState kind="build" title="Not available yet" compact>
            The gateway does not serve the hourly figures in this version. Execution history has every request.
          </EmptyState>
        ) : q.error ? (
          <ErrorState error={q.error} what="execution volume" onRetry={() => void q.refetch()} compact />
        ) : buckets.every((b) => bucketTotal(b) === 0) ? (
          <EmptyState kind="quiet" title="No executions in the last 24 hours" compact>
            When agents run commands through tg in this tenant, they are counted here by hour.
          </EmptyState>
        ) : (
          <div className="chart" onMouseLeave={() => setHover(null)}>
            <div className="chart-y" aria-hidden="true">
              {[niceMax, niceMax / 2, 0].map((v) => (
                <span key={v}>{v}</span>
              ))}
            </div>
            <div className="chart-plot" role="group" aria-label="Executions per hour, last 24 hours, UTC">
              <div className="chart-grid" aria-hidden="true">
                <span />
                <span />
                <span />
              </div>
              {buckets.map((b, i) => {
                const total = bucketTotal(b);
                const label = `${formatHour(b.hour)} UTC: ${total} executions, ${b.allow} allowed, ${b.limited} limited, ${b.refused} refused, ${b.deny} denied`;
                return (
                  <div
                    key={b.hour}
                    className={`chart-col ${hover === i ? 'hover' : ''}`}
                    tabIndex={0}
                    role="img"
                    aria-label={label}
                    onMouseEnter={() => setHover(i)}
                    onFocus={() => setHover(i)}
                    onBlur={() => setHover(null)}
                  >
                    <motion.div
                      className="chart-stack"
                      style={{ height: `${(total / niceMax) * 100}%` }}
                      initial={reducedMotionNow() ? false : { scaleY: 0 }}
                      animate={{ scaleY: 1 }}
                      transition={{ duration: DUR.slow, ease: EASE_OUT, delay: i * 0.01 }}
                    >
                      {SERIES.map((s) =>
                        b[s.key] > 0 ? <span key={s.key} className={`seg-${s.key}`} style={{ flexGrow: b[s.key] }} /> : null,
                      )}
                    </motion.div>
                    {i % 6 === 0 && (
                      <span className="chart-x" aria-hidden="true">
                        {formatHour(b.hour)}
                      </span>
                    )}
                  </div>
                );
              })}
              <Presence>
                {hover !== null && buckets[hover] && (
                  <motion.div
                    className="chart-tip"
                    role="presentation"
                    aria-hidden="true"
                    style={{ left: `${Math.min(84, Math.max(16, ((hover + 0.5) / buckets.length) * 100))}%`, x: '-50%' }}
                    initial={reducedMotionNow() ? false : { opacity: 0, y: 4 }}
                    animate={{ opacity: 1, y: 0 }}
                    exit={{ opacity: 0 }}
                    transition={{ duration: DUR.fast }}
                  >
                    <b>{formatHour(buckets[hover].hour)} UTC</b>
                    {SERIES.map((s) => (
                      <span key={s.key}>
                        <i className={`sw ${s.key}`} />
                        {s.label} <b className="num">{buckets[hover]![s.key]}</b>
                      </span>
                    ))}
                  </motion.div>
                )}
              </Presence>
            </div>
          </div>
        )}
      </div>
    </section>
  );
}

// ---- health ------------------------------------------------------------------

function HealthPanel() {
  const q = useIntegrations();
  const reduce = !!useReducedMotion();
  const conns = useMemo(
    () =>
      (q.data ?? []).flatMap((i) =>
        i.connections.map((c) => ({ ...c, env: envText(envShown(c.environment, c.environment_id, i.environments)) })),
      ),
    [q.data],
  );
  const order = { failing: 0, degraded: 1, not_checked: 2, healthy: 3 } as const;
  const sorted = [...conns].sort((a, b) => order[a.last_health_status] - order[b.last_health_status]);
  const counts = conns.reduce<Record<string, number>>((acc, c) => ((acc[c.last_health_status] = (acc[c.last_health_status] ?? 0) + 1), acc), {});

  return (
    <section className="panel" aria-labelledby="health-h">
      <div className="panel-head">
        <h2 id="health-h">Connection health</h2>
        <Link to="/integrations" className="small-link">
          All integrations
        </Link>
      </div>
      {q.isLoading ? (
        <SkeletonRows rows={5} cols={2} label="Loading connection health" />
      ) : q.error ? (
        <ErrorState error={q.error} what="connection health" onRetry={() => void q.refetch()} compact />
      ) : conns.length === 0 ? (
        <EmptyState title="No connections in this tenant" compact>
          Connections link this tenant to a system in an environment. None are set up yet.
        </EmptyState>
      ) : (
        <>
          <div className="health-summary">
            <span>
              <b className="num">{counts.healthy ?? 0}</b> healthy
            </span>
            <span>
              <b className="num">{counts.degraded ?? 0}</b> degraded
            </span>
            <span>
              <b className="num">{counts.failing ?? 0}</b> failing
            </span>
            <span>
              <b className="num">{counts.unknown ?? 0}</b> not checked
            </span>
          </div>
          <motion.ul className="health-list" variants={listVariants(sorted.length, reduce)} initial={reducedMotionNow() ? false : 'hidden'} animate="show">
            {sorted.map((c) => (
              <motion.li key={c.id} variants={itemVariants}>
                <div className="health-name">
                  <b>{c.name}</b>
                  <span className="muted">
                    {packLabel(c.pack_id)}
                    {c.env ? ` · ${c.env}` : ''}
                  </span>
                </div>
                <HealthBadge status={c.last_health_status} />
              </motion.li>
            ))}
          </motion.ul>
        </>
      )}
    </section>
  );
}

// ---- recent problems -----------------------------------------------------------

function isProblem(e: Execution) {
  return e.decision === 'deny' || e.decision === 'refused' || e.status === 'backend_error' || e.status === 'timeout';
}

function RecentProblems() {
  const [since] = useState(() => new Date(Date.now() - 24 * 3_600_000).toISOString());
  const q = useExecutions({ started_after: since, limit: 200 });
  const navigate = useNavigate();
  const reduce = !!useReducedMotion();
  const items = (q.data?.items ?? []).filter(isProblem).slice(0, 7);

  return (
    <section className="panel" aria-labelledby="prob-h">
      <div className="panel-head">
        <h2 id="prob-h">Recent denied and failed</h2>
        <Link to="/executions" className="small-link">
          Execution history
        </Link>
      </div>
      {q.isLoading ? (
        <SkeletonRows rows={5} cols={3} label="Loading recent problems" />
      ) : q.error ? (
        <ErrorState error={q.error} what="recent executions" onRetry={() => void q.refetch()} compact />
      ) : items.length === 0 ? (
        <EmptyState kind="quiet" title="Nothing denied or failed in 24 hours" compact>
          Denials, refusals, backend errors and timeouts show up here.
        </EmptyState>
      ) : (
        <motion.ul className="problem-list" variants={listVariants(items.length, reduce)} initial={reducedMotionNow() ? false : 'hidden'} animate="show">
          {items.map((e) => (
            <motion.li key={e.id} variants={itemVariants}>
              <button type="button" className="problem" onClick={() => navigate(`/executions?id=${encodeURIComponent(e.id)}`)}>
                <span className="problem-main">
                  <code>{fullName(e.pack_id, e.command_path)}</code>
                  <span className="muted problem-reason">{e.error ?? e.decision_reason}</span>
                </span>
                <span className="problem-side">
                  {e.decision === 'allow' || e.decision === 'limited' ? <StatusBadge status={e.status} /> : <DecisionBadge decision={e.decision} />}
                  <span className="muted small">{relativeTime(e.started_at)}</span>
                </span>
              </button>
            </motion.li>
          ))}
        </motion.ul>
      )}
    </section>
  );
}

// ---- live feed ---------------------------------------------------------------

function LiveFeed() {
  const [paused, setPaused] = useState(false);
  const visible = usePageVisible();
  const interval = useLiveInterval();
  const live = !paused && visible && interval !== false;
  const q = useExecutions({ limit: 8 }, { refetchInterval: live ? interval : false });
  const firstIds = useRef<Set<string> | null>(null);
  const items = q.data?.items ?? [];
  if (firstIds.current === null && q.data) firstIds.current = new Set(items.map((i) => i.id));

  return (
    <section className="panel" aria-labelledby="live-h">
      <div className="panel-head">
        <h2 id="live-h" className="live-title">
          <span className={`live-dot ${live ? 'on' : ''}`} aria-hidden="true" />
          Live activity
        </h2>
        <div className="btnrow">
          <span className="muted small" aria-live="polite">
            {paused ? 'Paused' : !visible ? 'Paused while the tab is hidden' : interval ? `Updates every ${interval / 1000} s` : 'Live updates are off'}
          </span>
          <button type="button" className="btn small" aria-pressed={paused} onClick={() => setPaused((p) => !p)}>
            <Icon name={paused ? 'play' : 'pause'} />
            {paused ? 'Resume' : 'Pause'}
          </button>
        </div>
      </div>
      {q.isLoading ? (
        <SkeletonRows rows={6} cols={3} label="Loading live activity" />
      ) : q.error ? (
        <ErrorState error={q.error} what="live activity" onRetry={() => void q.refetch()} compact />
      ) : items.length === 0 ? (
        <EmptyState kind="quiet" title="No activity yet" compact>
          Commands run through tg in this tenant appear here as they happen.
        </EmptyState>
      ) : (
        <ul className="feed">
          <Presence initial={false}>
            {items.map((e) => (
              <motion.li
                key={e.id}
                layout="position"
                initial={reducedMotionNow() ? false : { opacity: 0, y: -14 }}
                animate={{ opacity: 1, y: 0 }}
                exit={{ opacity: 0 }}
                transition={{ duration: DUR.base, ease: EASE_OUT }}
                className={firstIds.current?.has(e.id) ? '' : 'fresh'}
              >
                <Link to={`/executions?id=${encodeURIComponent(e.id)}`} className="feed-item">
                  <code className="feed-cmd">{fullName(e.pack_id, e.command_path)}</code>
                  <span className="feed-target muted">{e.target ?? 'no target'}</span>
                  <span className="feed-side">
                    <DecisionBadge decision={e.decision} />
                    <span className="muted small num">{formatMs(e.gateway_ms)}</span>
                  </span>
                </Link>
              </motion.li>
            ))}
          </Presence>
        </ul>
      )}
      {items.length > 0 && (
        <div className="feed-foot muted small">
          <Badge tone="neutral">Mock</Badge> New executions are generated by the mock client while this page is open.
        </div>
      )}
    </section>
  );
}
