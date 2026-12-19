import { motion } from 'motion/react';
import { reducedMotionNow } from '../../lib/motion';
import { useReducedMotion } from '../../lib/motion';
import { useEffect, useId, useMemo, useState, type KeyboardEvent } from 'react';
import { useSearchParams } from 'react-router-dom';
import { useTenant } from '../../api/ApiContext';
import { useCatalog, useExecutions, usePeople } from '../../api/queries';
import type { Decision, Execution, ExecutionFilter, ExecutionStatus } from '../../api/types';
import { Badge, DecisionBadge, StatusBadge } from '../../components/Badge';
import { Drawer } from '../../components/Drawer';
import { Icon } from '../../components/Icon';
import { PageHeader } from '../../components/Page';
import { SkeletonRows } from '../../components/Skeleton';
import { EmptyState, ErrorState } from '../../components/StateView';
import { DECISION_LABEL, STATUS_LABEL, formatMs, formatTime, packLabel } from '../../lib/format';
import { DUR, EASE_OUT, staggerFor } from '../../lib/motion';
import { DECISION_SOURCE_SHORT } from '../../lib/policy';
import { ExecutionDetailView } from './ExecutionDetail';
import './Executions.css';

const RANGES = [
  { v: '1h', label: 'Last hour', ms: 3_600_000 },
  { v: '24h', label: '24 hours', ms: 86_400_000 },
  { v: '7d', label: '7 days', ms: 7 * 86_400_000 },
  { v: 'all', label: 'All', ms: 0 },
] as const;
type RangeKey = (typeof RANGES)[number]['v'];

const PAGE_SIZE = 20;

/** A row's name for screen readers: the command, its target, and the project or space inside it (D56). */
export function rowName(e: Pick<Execution, 'pack_id' | 'command_path' | 'target' | 'secondary_target_kind' | 'secondary_target'>): string {
  let s = `${e.pack_id} ${e.command_path ?? '(not in grammar)'}`;
  if (e.target) s += ` on ${e.target}`;
  if (e.secondary_target_kind) s += e.secondary_target ? `, ${e.secondary_target_kind} ${e.secondary_target}` : `, names no ${e.secondary_target_kind}`;
  return s;
}

interface UiFilter {
  range: RangeKey;
  pack_id: string;
  command_path: string;
  decision: '' | Decision;
  status: '' | ExecutionStatus;
  person_id: string;
  target: string;
}

const EMPTY: UiFilter = { range: '24h', pack_id: '', command_path: '', decision: '', status: '', person_id: '', target: '' };

export function ExecutionsPage() {
  const { tenant } = useTenant();
  const [ui, setUi] = useState<UiFilter>(EMPTY);
  const [targetInput, setTargetInput] = useState('');
  const [since, setSince] = useState(() => new Date(Date.now() - 86_400_000).toISOString());
  const [cursors, setCursors] = useState<(string | null)[]>([null]);
  const [params, setParams] = useSearchParams();
  const openId = params.get('id');
  const id = useId();
  const reduce = !!useReducedMotion();

  // Debounce the free-text target filter.
  useEffect(() => {
    const t = setTimeout(() => setUi((u) => (u.target === targetInput ? u : { ...u, target: targetInput })), 250);
    return () => clearTimeout(t);
  }, [targetInput]);

  const update = (patch: Partial<UiFilter>) => {
    setUi((u) => ({ ...u, ...patch }));
    setCursors([null]);
    if (patch.range) {
      const r = RANGES.find((x) => x.v === patch.range)!;
      setSince(r.ms ? new Date(Date.now() - r.ms).toISOString() : '');
    }
  };
  useEffect(() => setCursors([null]), [ui.target, tenant?.id]);

  const cursor = cursors[cursors.length - 1] ?? null;
  const filter: ExecutionFilter = useMemo(
    () => ({
      started_after: since || undefined,
      pack_id: ui.pack_id || undefined,
      command_path: ui.command_path || undefined,
      decision: ui.decision || undefined,
      status: ui.status || undefined,
      person_id: ui.person_id || undefined,
      target: ui.target || undefined,
      cursor,
      limit: PAGE_SIZE,
    }),
    [ui, since, cursor],
  );

  const q = useExecutions(filter);
  const people = usePeople();
  const catalog = useCatalog();
  const packs = useMemo(() => [...new Set((catalog.data ?? []).map((c) => c.pack_id))], [catalog.data]);
  const commandPaths = useMemo(
    () => (catalog.data ?? []).filter((c) => !ui.pack_id || c.pack_id === ui.pack_id),
    [catalog.data, ui.pack_id],
  );
  const personName = (pid: string | null) => (pid ? (people.data?.find((p) => p.id === pid)?.display_name ?? pid) : '—');
  const rows = q.data?.items ?? [];
  const pageKey = JSON.stringify(filter);
  const anyFilter = (Object.keys(EMPTY) as (keyof UiFilter)[]).some((k) => ui[k] !== EMPTY[k]);

  const openRow = (rowId: string) => setParams((p) => {
    const n = new URLSearchParams(p);
    n.set('id', rowId);
    return n;
  });
  const closeRow = () => setParams((p) => {
    const n = new URLSearchParams(p);
    n.delete('id');
    return n;
  });

  return (
    <div className="page">
      <PageHeader
        eyebrow={tenant?.name ?? 'Tenant'}
        title="Execution history"
        lead="Every command agents sent through tg, allowed or not. Arguments are shown after redaction; response bodies are never stored."
      />

      <div className="panel filters ex-filters" role="search" aria-label="Filter executions">
        <fieldset className="field">
          <legend className="label">Time range</legend>
          <div className="seg">
            {RANGES.map((r) => (
              <button key={r.v} type="button" aria-pressed={ui.range === r.v} onClick={() => update({ range: r.v })}>
                {ui.range === r.v && <motion.span layoutId={`${id}-range`} className="seg-fill" transition={{ duration: DUR.base, ease: EASE_OUT }} />}
                {r.label}
              </button>
            ))}
          </div>
        </fieldset>
        <div className="field">
          <label htmlFor={`${id}-pack`}>Integration</label>
          <select id={`${id}-pack`} className="input" value={ui.pack_id} onChange={(e) => update({ pack_id: e.target.value, command_path: '' })}>
            <option value="">All</option>
            {packs.map((p) => (
              <option key={p} value={p}>
                {packLabel(p)}
              </option>
            ))}
          </select>
        </div>
        <div className="field">
          <label htmlFor={`${id}-cmd`}>Command</label>
          <select id={`${id}-cmd`} className="input" value={ui.command_path} onChange={(e) => update({ command_path: e.target.value })}>
            <option value="">All</option>
            {commandPaths.map((c) => (
              <option key={c.id} value={c.path}>
                {ui.pack_id ? c.path : `${c.pack_id} ${c.path}`}
              </option>
            ))}
          </select>
        </div>
        <div className="field">
          <label htmlFor={`${id}-dec`}>Decision</label>
          <select id={`${id}-dec`} className="input" value={ui.decision} onChange={(e) => update({ decision: e.target.value as UiFilter['decision'] })}>
            <option value="">All</option>
            {(Object.keys(DECISION_LABEL) as Decision[]).map((d) => (
              <option key={d} value={d}>
                {DECISION_LABEL[d]}
              </option>
            ))}
          </select>
        </div>
        <div className="field">
          <label htmlFor={`${id}-st`}>Status</label>
          <select id={`${id}-st`} className="input" value={ui.status} onChange={(e) => update({ status: e.target.value as UiFilter['status'] })}>
            <option value="">All</option>
            {(Object.keys(STATUS_LABEL) as ExecutionStatus[]).map((s) => (
              <option key={s} value={s}>
                {STATUS_LABEL[s]}
              </option>
            ))}
          </select>
        </div>
        <div className="field">
          <label htmlFor={`${id}-who`}>Person</label>
          <select id={`${id}-who`} className="input" value={ui.person_id} onChange={(e) => update({ person_id: e.target.value })}>
            <option value="">Everyone</option>
            {(people.data ?? []).map((p) => (
              <option key={p.id} value={p.id}>
                {p.display_name}
              </option>
            ))}
          </select>
        </div>
        <div className="field">
          <label htmlFor={`${id}-tgt`}>Either target contains</label>
          <input
            id={`${id}-tgt`}
            className="input"
            type="search"
            placeholder="e.g. group/project or PROJ"
            value={targetInput}
            onChange={(e) => setTargetInput(e.target.value)}
            aria-describedby={`${id}-tgt-hint`}
          />
          <span id={`${id}-tgt-hint`} className="sr-only">
            Matches either target: the target (a repository, an org, a site), or the project or space inside it.
          </span>
        </div>
        {anyFilter && (
          <button
            type="button"
            className="btn ghost small reset-btn"
            onClick={() => {
              setTargetInput('');
              update({ ...EMPTY });
            }}
          >
            Reset
          </button>
        )}
      </div>

      <section className="panel" aria-labelledby="ex-h">
        <div className="panel-head">
          <h2 id="ex-h">Executions</h2>
          <span className="muted small" aria-live="polite">
            {q.isFetching && !q.isLoading ? 'Updating…' : `Page ${cursors.length}`}
          </span>
        </div>
        {q.isLoading ? (
          <SkeletonRows rows={10} cols={7} label="Loading executions" />
        ) : q.error ? (
          <ErrorState error={q.error} what="executions" onRetry={() => void q.refetch()} />
        ) : rows.length === 0 ? (
          <EmptyState
            kind={anyFilter ? 'search' : 'quiet'}
            title={anyFilter ? 'No executions match these filters' : 'No executions yet'}
          >
            {anyFilter
              ? 'Widen the time range or clear a filter.'
              : `Nothing has been run through tg in ${tenant?.name ?? 'this tenant'}. Executions appear here as soon as an agent sends a command.`}
          </EmptyState>
        ) : (
          <div className="tablewrap">
            <table className="data ex-table">
              <caption className="sr-only">Executions, newest first. Select a row to see its details.</caption>
              <thead>
                <tr>
                  <th scope="col">Time (UTC)</th>
                  <th scope="col">Command</th>
                  <th scope="col">Target</th>
                  <th scope="col">Person</th>
                  <th scope="col">Decision and source</th>
                  <th scope="col">Status</th>
                  <th scope="col" className="num">Gateway</th>
                  <th scope="col" className="num">Backend</th>
                </tr>
              </thead>
              <motion.tbody
                key={pageKey}
                initial={reducedMotionNow() ? false : 'hidden'}
                animate="show"
                variants={{ hidden: {}, show: { transition: reduce ? {} : { staggerChildren: staggerFor(rows.length, 0.02) } } }}
                style={{ opacity: q.isFetching ? 0.6 : 1 }}
              >
                {rows.map((e) => (
                  <motion.tr
                    key={e.id}
                    className={`clickable ${openId === e.id ? 'current' : ''}`}
                    tabIndex={0}
                    aria-label={`${rowName(e)} at ${formatTime(e.started_at)}, ${DECISION_LABEL[e.decision]}. Open details.`}
                    onClick={() => openRow(e.id)}
                    onKeyDown={(ev: KeyboardEvent) => {
                      if (ev.key === 'Enter' || ev.key === ' ') {
                        ev.preventDefault();
                        openRow(e.id);
                      }
                    }}
                    variants={{ hidden: { opacity: 0, y: 4 }, show: { opacity: 1, y: 0, transition: { duration: DUR.base, ease: EASE_OUT } } }}
                  >
                    <td className="nowrap num">{formatTime(e.started_at).replace(' UTC', '')}</td>
                    <td>
                      <code>{e.pack_id} {e.command_path ?? <span className="muted">(not in grammar)</span>}</code>
                    </td>
                    <td className="ex-target">
                      {e.target ?? <span className="muted">—</span>}
                      {e.secondary_target_kind && (
                        <div className="ex-secondary small">
                          {e.secondary_target ? (
                            <>
                              <span className="muted">{e.secondary_target_kind}</span> {e.secondary_target}
                            </>
                          ) : (
                            <span className="muted">no {e.secondary_target_kind}</span>
                          )}
                        </div>
                      )}
                    </td>
                    <td className="nowrap">{personName(e.person_id)}</td>
                    <td>
                      <DecisionBadge decision={e.decision} />
                      <div className="muted small">{DECISION_SOURCE_SHORT[e.decision_source]}</div>
                    </td>
                    <td>
                      <StatusBadge status={e.status} />
                      {e.cache_hit && <Badge tone="info" title="From the read cache or a shared run">Cache</Badge>}
                    </td>
                    <td className={`num ${e.gateway_ms > 50 ? 'over' : ''}`}>{formatMs(e.gateway_ms)}</td>
                    <td className="num">{formatMs(e.status === 'not_run' ? null : e.backend_ms)}</td>
                  </motion.tr>
                ))}
              </motion.tbody>
            </table>
          </div>
        )}
        <nav className="pager" aria-label="Pages">
          <button
            type="button"
            className="btn small"
            disabled={cursors.length <= 1 || q.isFetching}
            onClick={() => setCursors((c) => c.slice(0, -1))}
          >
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

      <Drawer open={!!openId} onClose={closeRow} eyebrow="Execution" title="Execution details" width={600}>
        {openId && <ExecutionDetailView id={openId} />}
      </Drawer>
    </div>
  );
}
