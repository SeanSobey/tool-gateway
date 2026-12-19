// Verify and the summary of the "Add connection" page. Verify runs the integration's own
// verify read through the gateway, as the person (decide, then run); the page shows what the
// core answers: the outcome, the exit code, the timings, and for a refusal by configuration the
// decision and where it came from. The backend's output never reaches the browser.

import { useState } from 'react';
import { Link } from 'react-router-dom';
import { errorMessage } from '../../api/errors';
import { useOnboardingChanges, useOnboardingStatus } from '../../api/queries';
import type { OnboardingVerify } from '../../api/types';
import { Badge, HealthBadge } from '../../components/Badge';
import { formatDate, formatMs, packLabel, relativeTime } from '../../lib/format';
import { STATUS_LABEL, STATUS_TONE, VERIFY_LABEL, VERIFY_TONE } from '../../lib/onboarding';

export function VerifyStep({ packId, environment }: { packId: string; environment: string }) {
  const { verify } = useOnboardingChanges();
  const [result, setResult] = useState<OnboardingVerify | null>(null);
  const [error, setError] = useState<string | null>(null);

  const run = async () => {
    setError(null);
    try {
      setResult(await verify.mutateAsync({ pack_id: packId, ...(environment ? { environment } : {}) }));
    } catch (err) {
      setResult(null);
      setError(errorMessage(err));
    }
  };

  return (
    <div className="connect-verify">
      <p className="muted">Runs {packLabel(packId)}'s verify read through the gateway, as you, and records it in the execution history. Its output stays in the gateway.</p>
      <div className="btnrow">
        <button type="button" className="btn primary" onClick={() => void run()} disabled={verify.isPending}>
          {verify.isPending ? 'Verifying…' : 'Run verify'}
        </button>
      </div>
      {error && (
        <div className="notice crit" role="alert">
          {error}
        </div>
      )}
      {result && <VerifyResult r={result} />}
    </div>
  );
}

function VerifyResult({ r }: { r: OnboardingVerify }) {
  return (
    <div className="connect-verify-result" role="status" aria-label="Verify result">
      <p>
        <Badge tone={VERIFY_TONE[r.outcome]}>{VERIFY_LABEL[r.outcome]}</Badge>{' '}
        {r.outcome === 'healthy' && 'The backend answered.'}
        {r.outcome === 'failing' && 'The backend ran and failed: check the secret and the host, then verify again.'}
        {r.outcome === 'configuration_gap' && 'The gateway refused the read before the backend was asked: the policy, the whitelist or a command setting is missing something.'}
        {r.outcome === 'limited' && 'A limit stopped the read.'}
        {r.outcome === 'needs_targets' && `Verify runs on one ${r.needs_kind ?? 'target'}: pick an exact one above first.`}
      </p>
      <dl className="kv">
        {r.decision && (
          <>
            <dt>Decision</dt>
            <dd>
              {r.decision}
              {r.decision !== 'allow' && r.decision_source ? `, by ${r.decision_source}` : ''}
            </dd>
          </>
        )}
        {r.target && (
          <>
            <dt>Target</dt>
            <dd>
              <code>{r.target}</code>
            </dd>
          </>
        )}
        {r.exit_code !== null && (
          <>
            <dt>Exit code</dt>
            <dd className="num">{r.exit_code}</dd>
          </>
        )}
        {r.gateway_ms !== null && (
          <>
            <dt>Time</dt>
            <dd className="num">
              gateway {formatMs(r.gateway_ms)}, backend {formatMs(r.backend_ms)}
            </dd>
          </>
        )}
        <dt>Health</dt>
        <dd>
          <HealthBadge status={r.health} />
        </dd>
        {r.execution_id && (
          <>
            <dt>Recorded as</dt>
            <dd>
              <Link to={`/executions?id=${encodeURIComponent(r.execution_id)}`}>execution {r.execution_id}</Link>
            </dd>
          </>
        )}
      </dl>
      {r.messages.length > 0 && (
        <ul className="connect-plain-list small" aria-label="The gateway's messages">
          {r.messages.map((m, i) => (
            <li key={i}>{m}</li>
          ))}
        </ul>
      )}
    </div>
  );
}

/** Where the connection stands now, with links to everything onboarding touched. */
export function Summary({ packId, environment, hasEnvironments }: { packId: string; environment: string; hasEnvironments: boolean }) {
  const status = useOnboardingStatus({ pack_id: packId, ...(hasEnvironments && environment ? { environment } : {}) });
  const item = status.data?.items.find((i) => (i.environment_id ?? '') === environment || (i.environment ?? '') === environment) ?? status.data?.items[0];
  return (
    <div className="connect-summary">
      {status.error ? (
        <p className="notice crit">{errorMessage(status.error)}</p>
      ) : item ? (
        <dl className="kv">
          <dt>State</dt>
          <dd>
            <Badge tone={STATUS_TONE[item.state]}>{STATUS_LABEL[item.state]}</Badge> <span className="small muted">Next: {item.next_step}</span>
          </dd>
          {item.credential_ref_id && (
            <>
              <dt>Secret</dt>
              <dd>
                {item.rotated_at ? `last set ${relativeTime(item.rotated_at)}` : 'not set'}
                {item.expires_at && `, expires ${formatDate(item.expires_at)}${item.expiry_state === 'expiring' ? ' (soon)' : item.expiry_state === 'expired' ? ' (expired)' : ''}`}
              </dd>
            </>
          )}
          <dt>Last verified</dt>
          <dd>{item.last_verify_at ? relativeTime(item.last_verify_at) : 'never'}</dd>
        </dl>
      ) : (
        <p className="muted">Loading where it stands…</p>
      )}
      <ul className="connect-links" aria-label="Where to look next">
        <li>
          <Link to={`/integrations?pack=${encodeURIComponent(packId)}`}>The connection on Integrations</Link>
        </li>
        {item?.credential_ref_id && (
          <li>
            <Link to={`/credentials?ref=${encodeURIComponent(item.credential_ref_id)}`}>Its credential reference</Link>
          </li>
        )}
        <li>
          <Link to="/catalog">The reads in the tool catalog</Link>
        </li>
        <li>
          <Link to="/policies">The allow rule and the whitelist</Link>
        </li>
        <li>
          <Link to={`/executions`}>The execution history</Link>
        </li>
      </ul>
    </div>
  );
}
