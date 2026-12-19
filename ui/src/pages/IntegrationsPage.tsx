import { motion } from 'motion/react';
import { reducedMotionNow } from '../lib/motion';
import { useReducedMotion } from '../lib/motion';
import { useEffect, useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { useTenant } from '../api/ApiContext';
import { useConnectionChanges, useIntegrations, useOnboardingStatus } from '../api/queries';
import type { BackendVersion, Connection, Integration } from '../api/types';
import { ReasonDialog, type ReasonRequest } from '../components/FormDialog';
import { Icon } from '../components/Icon';
import { useToast } from '../components/Toast';
import { ConnectionForm } from './ConnectionForm';
import { Badge, HealthBadge } from '../components/Badge';
import { PageHeader } from '../components/Page';
import { SkeletonCards } from '../components/Skeleton';
import { EmptyState, ErrorState } from '../components/StateView';
import { formatDate, packLabel, relativeTime } from '../lib/format';
import { itemVariants, listVariants } from '../lib/motion';
import { PROVIDER_LABEL, variablesText } from '../lib/credentials';
import { originLabel, VERSION_STATUS_LABEL } from '../lib/versions';
import { EnvName } from '../components/EnvName';
import './IntegrationsPage.css';

const BV_TONE = { installed: 'good', declared: 'neutral', failed: 'crit', retired: 'outline' } as const;

export function IntegrationsPage() {
  const q = useIntegrations();
  const { tenant, can } = useTenant();
  const reduce = !!useReducedMotion();
  const canManage = can('tenant-admin');
  // Which integrations have a guided set-up: only those offer Replace secret.
  const onboarding = useOnboardingStatus({}, { enabled: canManage });
  const guided = new Set((onboarding.data?.items ?? []).map((i) => i.pack_id));
  const { disable } = useConnectionChanges();
  const toast = useToast();
  const [form, setForm] = useState<{ integ: Integration; connection?: Connection } | null>(null);
  const [request, setRequest] = useState<ReasonRequest | null>(null);
  const askDisable = (c: Connection) =>
    setRequest({
      title: `Disable ${c.name}`,
      summary: `Commands that need this connection are refused from now on. It stays in the list as disabled and can be switched on again by editing it.`,
      confirmLabel: 'Disable connection',
      danger: true,
      submit: async (reason) => {
        await disable.mutateAsync({ id: c.id, reason });
        toast({ tone: 'good', title: `Disabled ${c.name}`, detail: 'Commands that need it are refused.' });
      },
    });
  const [params] = useSearchParams();
  const focusPack = params.get('pack');

  useEffect(() => {
    if (!focusPack || !q.data) return;
    const el = document.getElementById(`pack-${focusPack}`);
    el?.scrollIntoView({ block: 'start', behavior: reduce ? 'auto' : 'smooth' });
    el?.focus({ preventScroll: true });
  }, [focusPack, q.data, reduce]);

  return (
    <div className="page">
      <PageHeader
        eyebrow={tenant?.name ?? 'Tenant'}
        title="Integrations and connections"
        lead="Each integration is a pack: one backend, a CLI or an MCP server, and the grammars for its versions. Connections link this tenant to a system in an environment and pin a backend version."
        actions={
          <>
            <Link className="btn" to="/credentials">
              <Icon name="key" /> Credential references
            </Link>
            {canManage && (
              <Link className="btn primary" to="/connect">
                <Icon name="bolt" /> Add connection
              </Link>
            )}
          </>
        }
      />
      {q.isLoading ? (
        <SkeletonCards count={6} height={160} label="Loading integrations" />
      ) : q.error ? (
        <div className="panel">
          <ErrorState error={q.error} what="integrations" onRetry={() => void q.refetch()} />
        </div>
      ) : !q.data || q.data.length === 0 ? (
        <div className="panel">
          <EmptyState title="No integrations loaded">No packs were found. Packs are read from the repository when the core starts.</EmptyState>
        </div>
      ) : (
        <motion.div className="integ-list" variants={listVariants(q.data.length, reduce)} initial={reducedMotionNow() ? false : 'hidden'} animate="show">
          {q.data.map((i) => (
            <IntegrationCard
              key={i.pack.id}
              integ={i}
              highlighted={focusPack === i.pack.id}
              canManage={canManage}
              guided={guided.has(i.pack.id)}
              onAdd={() => setForm({ integ: i })}
              onEdit={(c) => setForm({ integ: i, connection: c })}
              onDisable={askDisable}
            />
          ))}
        </motion.div>
      )}
      {form && <ConnectionForm integ={form.integ} connection={form.connection} onClose={() => setForm(null)} />}
      <ReasonDialog request={request} onClose={() => setRequest(null)} />
    </div>
  );
}

function IntegrationCard({
  integ,
  highlighted,
  canManage,
  guided,
  onAdd,
  onEdit,
  onDisable,
}: {
  integ: Integration;
  highlighted: boolean;
  canManage: boolean;
  /** The pack has a guided set-up, so its connections offer Replace secret. */
  guided: boolean;
  onAdd: () => void;
  onEdit: (c: Connection) => void;
  onDisable: (c: Connection) => void;
}) {
  const { pack, backend_versions, grammars, connections, credential_refs } = integ;
  const versionOf = (id: string | null): BackendVersion | undefined => (id ? backend_versions.find((b) => b.id === id) : undefined);
  const pinsUsed = new Set(connections.map((c) => c.backend_version_id));

  return (
    <motion.section
      variants={itemVariants}
      id={`pack-${pack.id}`}
      tabIndex={-1}
      className={`panel integ ${highlighted ? 'highlight' : ''}`}
      aria-labelledby={`pack-${pack.id}-h`}
    >
      <div className="integ-head">
        <div className="integ-title">
          <h2 id={`pack-${pack.id}-h`}>{packLabel(pack.id)}</h2>
          <span className="muted small">
            <code>tg {pack.id}</code> · {pack.title}
          </span>
        </div>
        <div className="detail-badges">
          <Badge tone={pack.adapter_kind === 'cli' ? 'neutral' : 'info'}>{pack.adapter_kind === 'cli' ? 'CLI adapter' : 'MCP adapter'}</Badge>
          <Badge tone="outline">{integ.command_count} commands</Badge>
          {pack.target_kinds.length > 0 ? (
            <Badge tone="outline">Targets: {pack.target_kinds.join(', ')}</Badge>
          ) : (
            <Badge tone="outline">No targets</Badge>
          )}
          {canManage && (
            <button type="button" className="btn small" onClick={onAdd} aria-label={`Add a ${packLabel(pack.id)} connection`}>
              <Icon name="plug" /> Add connection
            </button>
          )}
        </div>
      </div>

      <div className="integ-meta">
        <div>
          <div className="eyebrow">Backend versions</div>
          {backend_versions.length === 0 ? (
            <p className="muted small">None in the lock file yet. A version must be added in the repository before a connection can use this pack.</p>
          ) : (
            <ul className="versions">
              {backend_versions.map((b) => (
                <li key={b.id} className="version" aria-label={`${b.version}, ${originLabel(b.origin, pack.adapter_kind)}, ${b.status}${pinsUsed.has(b.id) ? ', pinned' : ''}`} title={b.id}>
                  <code>{b.version}</code>
                  <span className="muted small">{originLabel(b.origin, pack.adapter_kind)}</span>
                  <Badge tone={BV_TONE[b.status]}>{b.status}</Badge>
                  {pinsUsed.has(b.id) && <span className="pin small">pinned</span>}
                  {b.status === 'failed' && b.status_reason && <span className="err-text small version-reason">{b.status_reason}</span>}
                </li>
              ))}
            </ul>
          )}
        </div>
        <div>
          <div className="eyebrow">Grammar</div>
          {grammars.map((g) => (
            <p key={g.id} className="small">
              <code>{g.version_range}</code> <span className="muted">loaded {formatDate(g.loaded_at)}</span>
            </p>
          ))}
        </div>
      </div>

      {connections.length === 0 ? (
        <div className="integ-empty muted small">No connections for this tenant.</div>
      ) : (
        <div className="tablewrap">
          <table className="data integ-table">
            <caption className="sr-only">Connections of {packLabel(pack.id)} for this tenant</caption>
            <thead>
              <tr>
                <th scope="col">Connection</th>
                <th scope="col">Environment</th>
                <th scope="col">Upstream</th>
                <th scope="col">Version pin</th>
                <th scope="col">Credential</th>
                <th scope="col">Health</th>
                {canManage && <th scope="col"><span className="sr-only">Actions</span></th>}
              </tr>
            </thead>
            <tbody>
              {connections.map((c) => {
                const cred = credential_refs.find((r) => r.id === c.credential_ref_id);
                const v = versionOf(c.backend_version_id);
                const expired = cred?.expires_at && Date.parse(cred.expires_at) < Date.now();
                const soon = cred?.expires_at && !expired && Date.parse(cred.expires_at) - Date.now() < 14 * 86_400_000;
                return (
                  <tr key={c.id} className={c.status === 'disabled' ? 'conn-disabled' : ''}>
                    <td>
                      <b>{c.name}</b>
                      {c.status === 'disabled' && (
                        <div>
                          <Badge tone="neutral">Disabled</Badge>
                        </div>
                      )}
                      {c.require_exact_grammar && <div className="muted small">Exact grammar required</div>}
                      {/* D140: settings that are not the pack's default, such as sqlcmd's encrypt. */}
                      {Object.entries(c.settings ?? {}).map(([k, v]) => (
                        <div key={k} className="muted small">
                          {k}: {String(v)}
                        </div>
                      ))}
                    </td>
                    <td>
                      <EnvName env={c.environment} id={c.environment_id} badge none={<span className="muted">none</span>} />
                    </td>
                    <td>
                      <code className="small">{c.upstream_url}</code>
                    </td>
                    <td className="nowrap">
                      {v ? (
                        <>
                          <code>{v.version}</code> <span className="muted small">{originLabel(v.origin, pack.adapter_kind)}</span>
                          {v.status !== 'installed' && (
                            <div>
                              <Badge tone={BV_TONE[v.status]}>{VERSION_STATUS_LABEL[v.status]}</Badge>
                              {v.status === 'failed' && v.status_reason && <div className="err-text small">{v.status_reason}</div>}
                            </div>
                          )}
                        </>
                      ) : (
                        '—'
                      )}
                    </td>
                    <td>
                      {cred ? (
                        <div className="conn-cred">
                          <span>{PROVIDER_LABEL[cred.provider]}</span>
                          {cred.provider === 'host' ? (
                            <span className="muted small">Holds nothing: your own login</span>
                          ) : (
                            <>
                              <Link className="small mono" to={`/credentials?ref=${encodeURIComponent(cred.id)}`} aria-label={`Credential reference ${cred.id} of ${c.name}`}>
                                {cred.id}
                              </Link>
                              <span className="muted small mono">{variablesText(cred)}</span>
                            </>
                          )}
                          {cred.removed_at && <Badge tone="crit">Removed</Badge>}
                          {cred.expires_at && (
                            <span className={`small ${expired ? 'err-text' : soon ? 'warn-text' : 'muted'}`}>
                              {expired ? 'Expired ' : 'Expires '}
                              {relativeTime(cred.expires_at)}
                            </span>
                          )}
                        </div>
                      ) : (
                        '—'
                      )}
                    </td>
                    <td>
                      <HealthBadge status={c.last_health_status} />
                      <div className="muted small">
                        {c.last_health_at ? `checked ${relativeTime(c.last_health_at)}` : 'never checked'}
                        {cred?.last_check_status && cred.last_check_status !== 'ok' ? ` · ${cred.last_check_status}` : ''}
                      </div>
                    </td>
                    {canManage && (
                      <td className="row-actions">
                        <button type="button" className="btn ghost small" onClick={() => onEdit(c)} aria-label={`Change ${c.name}`}>
                          Change
                        </button>
                        {guided && c.status === 'active' && cred && !cred.removed_at && (cred.provider === 'os_store' || cred.provider === 'volume_store') && (
                          <Link
                            className="btn ghost small"
                            to={`/connect?mode=rotate&pack=${encodeURIComponent(pack.id)}${c.environment_id ? `&env=${encodeURIComponent(c.environment_id)}` : ''}`}
                            aria-label={`Replace the secret of ${c.name}`}
                          >
                            Replace secret
                          </Link>
                        )}
                        {c.status === 'active' && (
                          <button type="button" className="btn ghost small" onClick={() => onDisable(c)} aria-label={`Disable ${c.name}`}>
                            Disable
                          </button>
                        )}
                      </td>
                    )}
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
    </motion.section>
  );
}
