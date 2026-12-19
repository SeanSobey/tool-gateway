import { motion } from 'motion/react';
import { useId, useMemo, useState, type FormEvent } from 'react';
import { useTenant } from '../../api/ApiContext';
import { errorMessage } from '../../api/errors';
import { useIntegrations, useProfiles, useScopes, useSimulate } from '../../api/queries';
import type { DecidingRule, PolicyOwner, SimulateRequest, SimulateResult } from '../../api/types';
import { Badge, DecisionBadge } from '../../components/Badge';
import { Icon } from '../../components/Icon';
import { EmptyState } from '../../components/StateView';
import { packLabel } from '../../lib/format';
import { DUR, EASE_OUT, Presence, reducedMotionNow } from '../../lib/motion';
import { DECISION_SOURCE_LABEL, DECISION_SOURCE_SHORT, describeEffectiveLimits, describeSubject, splitCommandLine } from '../../lib/policy';
import { entryKindText, plural } from '../../lib/targets';
import type { PolicyContext } from './shared';

const EXAMPLES = [
  'glab mr list --repo group/project',
  'glab mr list --repo group-other/project',
  'sf sobject describe --target-org dev-org --sobject Account',
  'twg jira workitem get --site jira.example.test PROJ-123',
  'twg jira workitem search --site jira.example.test "login timeout"',
];

/**
 * The simulator: what the executor would decide for a command line, as you, in this
 * tenant. It calls the same function the executor calls and runs nothing.
 */
export function Simulator({ ctx }: { ctx: PolicyContext }) {
  const id = useId();
  const { tenant, tenantId, me, isPlatformAdmin } = useTenant();
  const owner = useMemo<PolicyOwner | null>(() => (tenantId ? { kind: 'tenant', tenantId } : null), [tenantId]);
  const profiles = useProfiles(owner);
  const sim = useSimulate();
  const scopes = useScopes();
  const [scope, setScope] = useState('');
  const [line, setLine] = useState('');
  const [profile, setProfile] = useState('');
  const [env, setEnv] = useState('');
  const [envVar, setEnvVar] = useState('');
  const [remote, setRemote] = useState('');
  const [branch, setBranch] = useState('');
  const [inputError, setInputError] = useState<string | null>(null);
  const isDefault = me?.default_tenant_id === tenantId;
  // The pack the command line names: one without environments refuses --env.
  const linePack = ctx.packs.find((p) => p.id === splitCommandLine(line)[0]);
  const envAllowed = !linePack || linePack.has_environments;
  const stored = isDefault && me?.default_profile_id ? profiles.data?.find((p) => p.id === me.default_profile_id) : undefined;

  const run = (e: FormEvent) => {
    e.preventDefault();
    const args = splitCommandLine(line);
    if (args.length === 0) {
      setInputError('Type a command line, for example glab mr list --repo group/project.');
      return;
    }
    setInputError(null);
    const hints: Record<string, string> = {};
    if (remote.trim()) hints.git_remote = remote.trim();
    if (branch.trim()) hints.git_branch = branch.trim();
    const body: SimulateRequest = {
      args,
      ...(profile ? { profile } : {}),
      ...(env && envAllowed ? { environment: env } : {}),
      ...(envVar ? { environment_var: envVar } : {}),
      ...(Object.keys(hints).length ? { hints } : {}),
      ...(scope ? { scope } : {}),
    };
    sim.mutate(body);
  };

  return (
    <div className="sim-grid">
      <section className="panel sim-form" aria-labelledby={`${id}-h`}>
        <div className="panel-head">
          <div>
            <h2 id={`${id}-h`}>Simulator</h2>
            <p className="muted small">
              What tg would decide if you ran this in {tenant?.name ?? 'this tenant'}. Nothing runs and nothing is logged.
            </p>
          </div>
        </div>
        <form className="panel-body sim-fields" onSubmit={run} noValidate>
          <div className="field sim-line">
            <label htmlFor={`${id}-line`}>Command line</label>
            <div className="sim-line-box">
              <span className="sim-prompt" aria-hidden="true">
                tg
              </span>
              <input
                id={`${id}-line`}
                className="input mono"
                value={line}
                onChange={(e) => setLine(e.target.value)}
                placeholder="glab mr list --repo group/project"
                autoComplete="off"
                spellCheck={false}
                aria-invalid={!!inputError}
                aria-describedby={`${id}-ex`}
              />
            </div>
            {inputError && (
              <span className="field-error" role="alert">
                {inputError}
              </span>
            )}
            <span id={`${id}-ex`} className="field-hint sim-examples">
              Try:{' '}
              {EXAMPLES.map((x) => (
                <button key={x} type="button" className="link-btn" onClick={() => setLine(x)}>
                  <code>{x}</code>
                </button>
              ))}
            </span>
          </div>
          <div className="field">
            <label htmlFor={`${id}-profile`}>Profile (TG_PROFILE)</label>
            <select id={`${id}-profile`} className="input" value={profile} onChange={(e) => setProfile(e.target.value)}>
              <option value="">{stored ? `None set: your stored profile ${stored.name} applies` : 'None'}</option>
              {(profiles.data ?? []).map((p) => (
                <option key={p.id} value={p.name} disabled={p.status !== 'active'}>
                  {p.name}
                  {p.tenant_id === null ? ' (platform)' : ''}
                  {p.status !== 'active' ? ' (disabled)' : ''}
                </option>
              ))}
            </select>
          </div>
          <div className="field">
            <label htmlFor={`${id}-env`}>Environment (--env)</label>
            <select id={`${id}-env`} className="input" value={envAllowed ? env : ''} disabled={!envAllowed} onChange={(e) => setEnv(e.target.value)}>
              <option value="">None</option>
              {ctx.environments.map((x) => (
                <option key={x.id} value={x.id}>
                  {x.label}
                </option>
              ))}
            </select>
          </div>
          <div className="field">
            <label htmlFor={`${id}-scope`}>As a scope (TG_SCOPE)</label>
            <select id={`${id}-scope`} className="input" value={scope} onChange={(e) => setScope(e.target.value)}>
              <option value="">No scope: your session</option>
              {(scopes.data ?? []).map((s) => (
                <option key={s.id} value={s.id}>
                  {s.id} · {s.allowed_commands.map((c) => `${c.pack_id} ${c.command_pattern}`).join(', ')}
                  {s.status !== 'active' ? ` (${s.status})` : ` (${s.calls_left} calls left)`}
                </option>
              ))}
            </select>
            <span className="field-hint">Decides as that scope’s token would, with its session’s profile. The simulator spends no calls.</span>
          </div>
          <details className="sim-more">
            <summary>Shell settings and hints</summary>
            <div className="sim-more-fields">
              <div className="field">
                <label htmlFor={`${id}-envvar`}>TG_ENV</label>
                <select id={`${id}-envvar`} className="input" value={envVar} onChange={(e) => setEnvVar(e.target.value)}>
                  <option value="">Not set</option>
                  {ctx.environments.map((x) => (
                    <option key={x.id} value={x.id}>
                      {x.label}
                    </option>
                  ))}
                </select>
              </div>
              <div className="field">
                <label htmlFor={`${id}-remote`}>Git remote (hint)</label>
                <input id={`${id}-remote`} className="input mono" value={remote} onChange={(e) => setRemote(e.target.value)} placeholder="group/project" />
              </div>
              <div className="field">
                <label htmlFor={`${id}-branch`}>Git branch (hint)</label>
                <input id={`${id}-branch`} className="input mono" value={branch} onChange={(e) => setBranch(e.target.value)} placeholder="main" />
              </div>
            </div>
          </details>
          <div className="btnrow">
            <button type="submit" className="btn primary" disabled={sim.isPending}>
              <Icon name="bolt" /> {sim.isPending ? 'Deciding…' : 'Simulate'}
            </button>
            {isPlatformAdmin && <span className="muted small">You are a platform administrator; the decision is still made as you, in this tenant.</span>}
          </div>
        </form>
      </section>

      <section className="panel sim-result" aria-label="Decision" aria-live="polite">
        <Presence mode="wait" initial={false}>
          {sim.error ? (
            <motion.div key="err" className="panel-body" initial={reducedMotionNow() ? false : { opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }}>
              <div className="notice crit" role="alert">
                {errorMessage(sim.error)}
              </div>
            </motion.div>
          ) : sim.data ? (
            <ResultView key={JSON.stringify(sim.variables)} result={sim.data} ctx={ctx} />
          ) : (
            <motion.div key="idle" initial={reducedMotionNow() ? false : { opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }}>
              <EmptyState kind="quiet" title="No decision yet" compact>
                Type a command line and choose Simulate. The answer names the check that decided, the rule and the whitelist entries (the
                target’s and, for a project or space inside it, that one’s), as the execution log would.
              </EmptyState>
            </motion.div>
          )}
        </Presence>
      </section>
    </div>
  );
}

const LAYER_LABEL: Record<DecidingRule['layer'], string> = {
  platform: 'Platform layer',
  tenant: 'Tenant layer',
  profile: 'Profile layer',
};

function ResultView({ result: r, ctx }: { result: SimulateResult; ctx: PolicyContext }) {
  const integrations = useIntegrations();
  // The core sends the deciding rule, with its layer, and the whitelist entry whole.
  const rule = r.rule;
  const entry = r.whitelist_entry;
  const connection = (integrations.data ?? []).flatMap((i) => i.connections).find((c) => c.id === r.connection_id);
  const profile = r.profile_id ? ctx.allProfiles.get(r.profile_id) : undefined;

  return (
    <motion.div
      className={`sim-answer ${r.decision}`}
      initial={reducedMotionNow() ? false : { opacity: 0, y: 10 }}
      animate={{ opacity: 1, y: 0 }}
      exit={{ opacity: 0, y: -6, transition: { duration: DUR.fast } }}
      transition={{ duration: DUR.base, ease: EASE_OUT }}
    >
      <div className="sim-answer-head">
        <DecisionBadge decision={r.decision} />
        <Badge tone={r.would_run ? 'good' : 'neutral'}>{r.would_run ? 'Would run' : 'Would not run'}</Badge>
        <span className="muted small num">exit {r.exit_code}</span>
      </div>
      <p className="sim-reason">{r.decision_reason}</p>
      <dl className="kv">
        <dt>Decided by</dt>
        <dd>
          <b>{DECISION_SOURCE_SHORT[r.decision_source]}</b> <span className="muted">· {DECISION_SOURCE_LABEL[r.decision_source]}</span>
        </dd>
        <dt>Command</dt>
        <dd>{r.pack_id ? <code>{r.pack_id} {r.command_path ?? '(not in the grammar)'}</code> : <span className="muted">No integration</span>}</dd>
        <dt>Rule</dt>
        <dd>
          {rule ? (
            <>
              <Badge tone={rule.effect === 'allow' ? 'good' : 'crit'}>{rule.effect}</Badge> <code>{rule.pack_id} {rule.command_pattern}</code>{' '}
              <span className="muted small">
                · rule {rule.position} · applies to {describeSubject(rule, ctx.names).toLowerCase()}
              </span>
              <div className="sim-layer">
                <Badge tone="outline">{LAYER_LABEL[rule.layer]}</Badge>
              </div>
            </>
          ) : r.rule_id ? (
            <code>{r.rule_id}</code>
          ) : (
            <span className="muted">None</span>
          )}
        </dd>
        <dt>Whitelist entry</dt>
        <dd>
          {entry ? (
            <>
              <code>{entry.pattern}</code> <span className="muted small">· {entry.target_kind} · {describeSubject(entry, ctx.names)}</span>
            </>
          ) : r.whitelist_entry_id ? (
            <code>{r.whitelist_entry_id}</code>
          ) : (
            <span className="muted">None</span>
          )}
        </dd>
        <dt>Target</dt>
        <dd>{r.target ? <><code>{r.target}</code> <span className="muted">({r.target_kind})</span></> : <span className="muted">{r.target_kind ? 'Not worked out' : 'No target'}</span>}</dd>
        {r.secondary_target_kind && (
          <>
            <dt>Inside the target</dt>
            <dd className="sim-secondary">
              {r.secondary_target ? (
                <>
                  <code>{r.secondary_target}</code> <span className="muted">({r.secondary_target_kind}{r.target ? ` in ${r.target}` : ''})</span>
                </>
              ) : (
                <>
                  <Badge tone="warn">Names no {r.secondary_target_kind}</Badge>{' '}
                  <span className="muted small">
                    Under a {r.secondary_target_kind} whitelist for the {r.target_kind ?? 'target'}, it runs only where that whitelist holds *.
                  </span>
                </>
              )}
            </dd>
            <dt>{r.secondary_target_kind[0]!.toUpperCase() + r.secondary_target_kind.slice(1)} whitelist entry</dt>
            <dd>
              {r.secondary_whitelist_entry ? (
                <>
                  <code>{r.secondary_whitelist_entry.pattern}</code>{' '}
                  <span className="muted small">
                    · {entryKindText(r.secondary_whitelist_entry)} · {describeSubject(r.secondary_whitelist_entry, ctx.names)}
                  </span>
                </>
              ) : r.secondary_whitelist_entry_id ? (
                <code>{r.secondary_whitelist_entry_id}</code>
              ) : (
                <span className="muted">
                  None: no whitelist lists {plural(r.secondary_target_kind)} for this {r.target_kind ?? 'target'}, or the request was denied at or before the
                  whitelist
                </span>
              )}
            </dd>
          </>
        )}
        <dt>Connection</dt>
        <dd>{connection ? `${connection.name} (${packLabel(connection.pack_id)})` : <span className="muted">{r.connection_id ?? 'None'}</span>}</dd>
        <dt>Environment</dt>
        <dd>{r.environment_id ? ctx.envName(r.environment_id) : <span className="muted">None</span>}</dd>
        <dt>Profile</dt>
        <dd>{profile ? profile.name : r.profile_id ? <code>{r.profile_id}</code> : <span className="muted">None</span>}</dd>
        <dt>Policy version</dt>
        <dd>{r.policy_version_id ? <code>{r.policy_version_id}</code> : <span className="muted">None</span>}</dd>
        <dt>Scope</dt>
        <dd>{r.scope_id ? <code>{r.scope_id}</code> : <span className="muted">None</span>}</dd>
        <dt>Limits</dt>
        <dd>
          {r.effective_limits && describeEffectiveLimits(r.effective_limits).length ? (
            <ul className="limit-list">
              {describeEffectiveLimits(r.effective_limits).map((x) => (
                <li key={x}>{x}</li>
              ))}
            </ul>
          ) : (
            <span className="muted">The integration’s own</span>
          )}
        </dd>
      </dl>
      {r.messages.length > 0 && (
        <ul className="sim-messages">
          {r.messages.map((m) => (
            <li key={m}>{m}</li>
          ))}
        </ul>
      )}
      {r.error && <div className="notice warn">{r.error}</div>}
    </motion.div>
  );
}
