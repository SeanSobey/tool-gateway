// The "Add connection" page (decisions D71 to D73): the guided set-up of one
// integration in one environment, on the core's onboarding API, the same flow `tg connect`
// offers in a terminal. Choose, read the plan, type the secrets and apply, pick whitelist
// targets, verify, and see where it stands. `?mode=rotate` replaces a connection's secrets.
//
// Secrets: typed only into SecretFields' uncontrolled password inputs, read once when the form
// is sent and emptied at once, then sent each in the body of its own PUT .../secrets/{variable}
// after apply (or rotate) has named the reference. Never in React state, a cache, storage or
// the URL; no onboarding request carries one. The host import (reading the secret from the
// person's own CLI login) is not offered in a browser: the page says to paste the value, or to
// use `tg connect`.

import { useEffect, useId, useMemo, useRef, useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { useTenant } from '../../api/ApiContext';
import { errorMessage } from '../../api/errors';
import { useCredentials, useIntegrations, useOnboardingChanges, useOnboardingPlan, useOnboardingStatus, useSetCredentialSecret } from '../../api/queries';
import type { Integration, OnboardingInput, OnboardingPlan, OnboardingProvider, OnboardingResult, OnboardingRotation, OnboardingStatus } from '../../api/types';
import { Badge } from '../../components/Badge';
import { Field } from '../../components/FormDialog';
import { Icon } from '../../components/Icon';
import { PageHeader } from '../../components/Page';
import { SkeletonRows } from '../../components/Skeleton';
import { EmptyState, ErrorState } from '../../components/StateView';
import { validateReason } from '../../lib/catalog';
import { PROVIDER_LABEL } from '../../lib/credentials';
import { findEnvironment, pickable } from '../../lib/environments';
import { formatDate, packLabel } from '../../lib/format';
import { chosenVariables, dayAfter, instanceProblem, instanceVariables, optionalOnly, READ_STATE_LABEL, safeHelpLink, STATUS_LABEL, STATUS_TONE } from '../../lib/onboarding';
import { upstreamProblem } from '../ConnectionForm';
import { clearSecrets, emptySecrets, SecretFields, takeSecrets } from './SecretFields';
import { ReasonField, SecretOutcomeView, sendSecrets, StepList, type SecretOutcome } from './steps';
import { Summary, VerifyStep } from './VerifyStep';
import { TargetsStep } from './TargetsStep';
import './Connect.css';

export function ConnectPage() {
  const { tenant, can } = useTenant();
  const [params] = useSearchParams();
  const rotate = params.get('mode') === 'rotate';
  const pack = params.get('pack') ?? '';
  const env = params.get('env') ?? '';
  return (
    <div className="page connect">
      <PageHeader
        eyebrow={tenant?.name ?? 'Tenant'}
        title={rotate ? 'Replace a secret' : 'Add connection'}
        lead={
          rotate
            ? 'Type the new secret of a connection. It goes to the gateway’s credential store and nowhere else; then verify that the connection still works.'
            : 'Set up one integration in one environment, step by step: the connection, its credential reference, the reads it may run, the allow rule and the whitelist. Each step is checked first and done once, so running it again changes nothing that is already there. tg connect offers the same in a terminal.'
        }
        actions={
          <Link className="btn" to="/integrations">
            <Icon name="plug" /> Integrations
          </Link>
        }
      />
      {!can('tenant-admin') ? (
        <div className="panel">
          <EmptyState title="Tenant administrators only">Setting up a connection changes this tenant’s connections, policy and whitelist. Ask an administrator of this tenant.</EmptyState>
        </div>
      ) : rotate ? (
        <RotateFlow packId={pack} env={env} />
      ) : (
        <AddFlow initialPack={pack} initialEnv={env} />
      )}
    </div>
  );
}

// ---- add: choose, then the pack's own flow ------------------------------------------------

function AddFlow({ initialPack, initialEnv }: { initialPack: string; initialEnv: string }) {
  const id = useId();
  const integrations = useIntegrations();
  const status = useOnboardingStatus();
  const [packId, setPackId] = useState(initialPack);
  // The environment's id (D83); a link may name it by its label, which is resolved below.
  const [envRef, setEnv] = useState(initialEnv);
  const [host, setHost] = useState('');
  const [hostSent, setHostSent] = useState('');
  const [name, setName] = useState('');
  const [nameSent, setNameSent] = useState('');
  const guided = useMemo(() => new Set((status.data?.items ?? []).map((i) => i.pack_id)), [status.data]);
  const integ = integrations.data?.find((i) => i.pack.id === packId);
  const envFound = findEnvironment(integ?.environments, envRef);
  const env = envFound?.id ?? envRef;
  const envLabel = envFound?.label ?? envRef;
  // The integration's own example host (the plan's host_example, as tg connect shows it) for
  // the host field's placeholder. It is the query PackFlow makes before a host is given, so
  // the two share one request.
  const examplePlan = useOnboardingPlan(packId && guided.has(packId) ? { pack_id: packId, ...(env ? { environment: env } : {}) } : null);
  const hostExample = examplePlan.data?.pack_id === packId ? (examplePlan.data.host_example ?? undefined) : undefined;
  const hostError = host ? upstreamProblem(host) : null;
  const commitHost = () => setHostSent(host && !upstreamProblem(host) ? host : '');
  const commitName = () => setNameSent(name.trim());

  if (integrations.isLoading || status.isLoading) return <SkeletonRows rows={4} cols={3} label="Loading integrations" />;
  if (integrations.error) {
    return (
      <div className="panel">
        <ErrorState error={integrations.error} what="integrations" onRetry={() => void integrations.refetch()} />
      </div>
    );
  }
  const all = integrations.data ?? [];

  return (
    <>
      <section className="panel connect-section" aria-labelledby={`${id}-choose`}>
        <div className="panel-head">
          <h2 id={`${id}-choose`}>1. Choose</h2>
        </div>
        <div className="panel-body connect-grid">
          <Field label="Integration" htmlFor={`${id}-pack`} hint={status.error ? errorMessage(status.error) : 'Integrations without a guided set-up are added on the Integrations screen.'}>
            <select
              id={`${id}-pack`}
              className="input"
              value={packId}
              onChange={(e) => {
                setPackId(e.target.value);
                setEnv('');
                setHost('');
                setHostSent('');
              }}
            >
              <option value="">Choose an integration</option>
              {all.map((i) => (
                <option key={i.pack.id} value={i.pack.id} disabled={!!status.data && !guided.has(i.pack.id)}>
                  {packLabel(i.pack.id)} ({i.pack.id}){status.data && !guided.has(i.pack.id) ? ': no guided set-up' : ''}
                </option>
              ))}
            </select>
          </Field>
          {integ?.pack.has_environments && (
            <Field label="Environment" htmlFor={`${id}-env`} hint="Required: the allow rule and the whitelist this sets up hold in this environment only." error={env ? null : 'Choose an environment.'}>
              <select id={`${id}-env`} className="input" value={env} onChange={(e) => setEnv(e.target.value)} required>
                <option value="">Choose an environment</option>
                {pickable(integ.environments).map((e) => (
                  <option key={e.id} value={e.id}>
                    {e.label}
                    {e.is_production ? ' (production)' : ''}
                  </option>
                ))}
              </select>
            </Field>
          )}
          {integ && (
            <>
              <Field label="Host" htmlFor={`${id}-host`} error={hostError} hint="The system’s host name, with an optional port; no https:// and no path. Needed for a new connection.">
                <input
                  id={`${id}-host`}
                  className="input mono"
                  value={host}
                  onChange={(e) => setHost(e.target.value)}
                  onBlur={commitHost}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter') commitHost();
                  }}
                  placeholder={hostExample}
                  autoComplete="off"
                  spellCheck={false}
                />
              </Field>
              <Field label="Connection name (optional)" htmlFor={`${id}-name`} hint={`Left empty: ${envLabel ? `${integ.pack.id}-${envLabel}` : integ.pack.id}.`}>
                <input
                  id={`${id}-name`}
                  className="input"
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  onBlur={commitName}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter') commitName();
                  }}
                  autoComplete="off"
                />
              </Field>
            </>
          )}
        </div>
      </section>
      {integ && (
        <PackFlow
          key={`${packId}|${env}`}
          integ={integ}
          env={env}
          host={hostSent}
          name={nameSent}
          hostNow={host && !hostError ? host : ''}
          nameNow={name.trim()}
        />
      )}
      {!integ && status.data && <TenantStatus items={status.data.items} />}
    </>
  );
}

function TenantStatus({ items }: { items: OnboardingStatus[] }) {
  if (items.length === 0) return null;
  return (
    <section className="panel" aria-label="Where each integration stands">
      <div className="panel-head">
        <h2>Where each integration stands</h2>
      </div>
      <div className="tablewrap">
        <table className="data">
          <thead>
            <tr>
              <th scope="col">Integration</th>
              <th scope="col">Environment</th>
              <th scope="col">State</th>
              <th scope="col">Next</th>
            </tr>
          </thead>
          <tbody>
            {items.map((i) => (
              <tr key={`${i.pack_id}|${i.environment_id ?? ''}`}>
                <td>{packLabel(i.pack_id)}</td>
                <td>{i.environment ?? '—'}</td>
                <td>
                  <Badge tone={STATUS_TONE[i.state]}>{STATUS_LABEL[i.state]}</Badge>
                </td>
                <td className="small">{i.next_step}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  );
}

// ---- one pack in one environment ----------------------------------------------------------

/**
 * `host` and `name` are what the plan is asked with (taken when the field is left); `hostNow`
 * and `nameNow` are the fields as they are now, which apply sends.
 */
function PackFlow({ integ, env, host, name, hostNow, nameNow }: { integ: Integration; env: string; host: string; name: string; hostNow: string; nameNow: string }) {
  const id = useId();
  const pack = integ.pack;
  const [choice, setChoice] = useState<number | null>(null);
  const [provider, setProvider] = useState<OnboardingProvider | ''>('');
  const [file, setFile] = useState('');
  const [fileSent, setFileSent] = useState('');
  const [instance, setInstance] = useState('');
  // The chosen set's variables for the instance name, once it is a valid name (names only).
  const [instanceVars, setInstanceVars] = useState<string[]>([]);
  // D126: the optional variables the person chose to give (names only); none ticked, no reference.
  const [optionalChosen, setOptionalChosen] = useState<string[]>([]);
  const [result, setResult] = useState<OnboardingResult | null>(null);

  const planInput = useMemo<OnboardingInput>(() => {
    const variables = [...instanceVars, ...optionalChosen];
    return {
      pack_id: pack.id,
      ...(env ? { environment: env } : {}),
      ...(host ? { host } : {}),
      ...(name ? { name } : {}),
      ...(choice !== null ? { choice } : {}),
      ...(provider ? { provider } : {}),
      ...(provider === 'env_file' && fileSent ? { file: fileSent } : {}),
      ...(variables.length ? { variables } : {}),
    };
  }, [pack.id, env, host, name, choice, provider, fileSent, instanceVars, optionalChosen]);
  const plan = useOnboardingPlan(planInput);

  if (plan.isLoading) return <SkeletonRows rows={5} cols={3} label="Loading the plan" />;
  if (plan.error && !plan.data) {
    return (
      <div className="panel">
        <ErrorState error={plan.error} what="the plan" onRetry={() => void plan.refetch()} />
      </div>
    );
  }
  const p = plan.data!;
  const connectionId = result?.connection_id ?? p.connection_id;
  const label = packLabel(pack.id);

  if (!p.available) {
    return (
      <section className="panel connect-section" aria-label="Not available here">
        <div className="panel-body">
          <div className="notice warn" role="alert">
            <div>
              <b>{label} cannot be set up on this gateway.</b> {p.unavailable_reason}
              {p.setup && <p className="small">To make it possible: {p.setup}</p>}
            </div>
          </div>
        </div>
      </section>
    );
  }

  const currentChoice = choice ?? p.choice;
  const { patterns, prompts } = chosenVariables(p.variables, currentChoice);
  const credStep = p.steps.find((s) => s.id === 'credential');
  const link = safeHelpLink(p.help?.link);
  // D126: every credential variable optional. Where to keep a secret is asked only once one is
  // chosen; with none, apply sends no provider or variables.
  const optional = p.connection_id ? [] : optionalOnly(p.variables, p.choices.length);
  const askProvider = optional.length === 0 || optionalChosen.length > 0;
  const toggleOptional = (variable: string, on: boolean) => {
    const next = on ? [...optionalChosen.filter((x) => x !== variable), variable] : optionalChosen.filter((x) => x !== variable);
    setOptionalChosen(next);
    if (next.length === 0) {
      setProvider('');
      setFile('');
      setFileSent('');
    }
  };

  return (
    <>
      <section className="panel connect-section" aria-labelledby={`${id}-plan`}>
        <div className="panel-head">
          <h2 id={`${id}-plan`}>2. The plan</h2>
          <Badge tone="outline">{p.mode === 'docker' ? 'Core in a container' : 'Local core'}</Badge>
        </div>
        <div className="panel-body connect-body">
          {plan.error && (
            <div className="notice crit" role="alert">
              {errorMessage(plan.error)}
            </div>
          )}
          {p.connection_id && (
            <p className="notice info">
              This tenant already has an active {label} connection{p.environment ? ` in ${p.environment}` : ''}. Applying checks it and adds only what is missing; it never moves the connection
              to another host.
            </p>
          )}
          {p.help && (
            <div className="connect-help">
              <h3>What you need</h3>
              <p>{p.help.text}</p>
              {link ? (
                <p>
                  <a href={link} target="_blank" rel="noopener noreferrer" referrerPolicy="no-referrer">
                    Open the page where you create it <Icon name="arrowRight" />
                  </a>
                </p>
              ) : p.help.link_needs_host ? (
                <p className="muted small">The link to the page where you create it opens once the host is given.</p>
              ) : null}
            </div>
          )}
          {p.host_import && (
            <p className="notice info">
              In a browser you paste the value of {p.host_import.variable}. Reading it from your own {pack.id} login on this machine is offered only by <code>tg connect {pack.id}</code> in a terminal,
              with your confirmation.
            </p>
          )}
          {p.choices.length > 1 && (
            <fieldset className="connect-choice">
              <legend>Which login</legend>
              {p.choices.map((c) => (
                <label key={c.index} className="check">
                  <input
                    type="radio"
                    name={`${id}-choice`}
                    checked={currentChoice === c.index}
                    disabled={!!p.connection_id}
                    onChange={() => {
                      setChoice(c.index);
                      setInstance('');
                      setInstanceVars([]);
                    }}
                  />
                  <span>
                    {c.label} <span className="muted small">({c.variables.join(', ')})</span>
                  </span>
                </label>
              ))}
              {p.connection_id && <p className="muted small">The connection’s reference already supplies one; onboarding does not replace it.</p>}
            </fieldset>
          )}
          {optional.length > 0 && (
            <fieldset className="connect-choice">
              <legend>Optional secrets</legend>
              {optional.map((v) => (
                <label key={v} className="check">
                  <input type="checkbox" checked={optionalChosen.includes(v)} onChange={(e) => toggleOptional(v, e.target.checked)} />
                  <span>
                    Give {v} <span className="muted small">(optional{prompts.get(v) ? `: ${prompts.get(v)}` : ''})</span>
                  </span>
                </label>
              ))}
              <p className="muted small">Left unticked, the connection is set up without it, and the backend gets none.</p>
            </fieldset>
          )}
          {p.providers.length > 1 && askProvider && (
            <div className="connect-grid">
              <Field label="Where the secrets are kept" htmlFor={`${id}-prov`}>
                <select id={`${id}-prov`} className="input" value={provider || p.providers.find((x) => x.default)?.provider || ''} onChange={(e) => setProvider(e.target.value as OnboardingProvider)}>
                  {p.providers.map((x) => (
                    <option key={x.provider} value={x.provider}>
                      {PROVIDER_LABEL[x.provider]}
                    </option>
                  ))}
                </select>
              </Field>
              {provider === 'env_file' && (
                <Field label="Env file" htmlFor={`${id}-file`} hint="The file’s full local path, inside a folder config.yaml lists under credentials.env_file_dirs. The gateway reads the secrets from it; none is typed here.">
                  <input
                    id={`${id}-file`}
                    className="input mono"
                    value={file}
                    onChange={(e) => setFile(e.target.value)}
                    onBlur={() => setFileSent(file.trim())}
                    autoComplete="off"
                    spellCheck={false}
                  />
                </Field>
              )}
            </div>
          )}
          {patterns.length > 0 && credStep?.state !== 'exists' && (
            <div className="connect-grid">
              <Field
                label="Instance name"
                htmlFor={`${id}-instance`}
                error={instance ? instanceProblem(instance) : null}
                hint={`The NAME in ${patterns.join(' and ')}, as the server’s configuration names it.`}
              >
                <input
                  id={`${id}-instance`}
                  className="input mono"
                  value={instance}
                  onChange={(e) => setInstance(e.target.value.toUpperCase())}
                  onBlur={() => setInstanceVars(instanceProblem(instance) ? [] : instanceVariables(patterns, instance))}
                  autoComplete="off"
                  spellCheck={false}
                />
              </Field>
            </div>
          )}
          <h3>The steps</h3>
          <StepList steps={p.steps} label="What applying would do" />
          {p.reads.length > 0 && (
            <details className="connect-reads">
              <summary>The {p.reads.length} reads it switches on</summary>
              <ul className="connect-plain-list">
                {p.reads.map((r) => (
                  <li key={r.path}>
                    <code>
                      {pack.id} {r.path}
                    </code>{' '}
                    <span className="muted small">{READ_STATE_LABEL[r.state]}</span>
                    {r.free_form && (
                      <>
                        {' '}
                        <Badge tone="info">Free-form</Badge>
                      </>
                    )}
                  </li>
                ))}
              </ul>
              <p className="muted small">Free-form reads pass a query on unread, limited by the target only; they are switched on as the others are (D73).</p>
            </details>
          )}
        </div>
      </section>

      <SetupStep
        integ={integ}
        plan={p}
        env={env}
        input={{ ...planInput, ...(hostNow ? { host: hostNow } : {}), ...(nameNow ? { name: nameNow } : {}) }}
        result={result}
        onResult={setResult}
      />

      {connectionId && (
        <>
          <section className="panel connect-section" aria-labelledby={`${id}-targets`}>
            <div className="panel-head">
              <h2 id={`${id}-targets`}>4. Whitelist targets</h2>
            </div>
            <div className="panel-body connect-body">
              <TargetsStep plan={p} environment={env} />
            </div>
          </section>
          <section className="panel connect-section" aria-labelledby={`${id}-verify`}>
            <div className="panel-head">
              <h2 id={`${id}-verify`}>5. Verify</h2>
            </div>
            <div className="panel-body connect-body">
              <VerifyStep packId={pack.id} environment={env} />
            </div>
          </section>
          <section className="panel connect-section" aria-labelledby={`${id}-summary`}>
            <div className="panel-head">
              <h2 id={`${id}-summary`}>6. Where it stands</h2>
            </div>
            <div className="panel-body connect-body">
              <Summary packId={pack.id} environment={env} hasEnvironments={pack.has_environments} />
            </div>
          </section>
        </>
      )}
    </>
  );
}

// ---- secrets and apply --------------------------------------------------------------------

function SetupStep({
  integ,
  plan,
  env,
  input,
  result,
  onResult,
}: {
  integ: Integration;
  plan: OnboardingPlan;
  env: string;
  /** What apply sends: the plan's input, with the host and name as the fields hold them now. */
  input: OnboardingInput;
  result: OnboardingResult | null;
  onResult: (r: OnboardingResult) => void;
}) {
  const id = useId();
  const pack = integ.pack;
  const { apply, refresh } = useOnboardingChanges();
  const setSecret = useSetCredentialSecret();
  const credentials = useCredentials();
  const status = useOnboardingStatus({ pack_id: pack.id, ...(pack.has_environments && env ? { environment: env } : {}) }, { enabled: !!plan.connection_id });
  const inputs = useRef(new Map<string, HTMLInputElement>());
  const [reason, setReason] = useState('');
  const [touched, setTouched] = useState(false);
  const [expiry, setExpiry] = useState(plan.suggested_expiry_days ? dayAfter(plan.suggested_expiry_days) : '');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // Names only: the variables this page has set since the last apply, what the last sending
  // did, and whether typed values were dropped because the reference needed none.
  const [setNames, setSetNames] = useState<string[]>([]);
  const [outcome, setOutcome] = useState<SecretOutcome | null>(null);
  // Typed values that were not sent: the reference's secrets were set before, or a step failed.
  const [dropped, setDropped] = useState<'set-before' | 'failed' | null>(null);
  useEffect(() => () => clearSecrets(inputs), []);

  const credStep = plan.steps.find((s) => s.id === 'credential');
  const chosen = chosenVariables(plan.variables, input.choice ?? plan.choice);
  const providerNow = input.provider ?? plan.providers.find((x) => x.default)?.provider ?? null;
  const statusItem = status.data?.items[0];
  const existingRef = statusItem?.credential_ref_id ? credentials.data?.find((r) => r.id === statusItem.credential_ref_id) : undefined;

  // The variables to type: a new reference's (the chosen set's names and instances), or an
  // existing reference's whose secrets were never set; after apply, those still to set.
  const applied = !!result && result.outcome !== 'failed' && !!result.credential_ref_id;
  let names: string[] = [];
  if (applied && result.secrets_needed.length > 0) names = result.secrets_needed.filter((n) => !setNames.includes(n));
  else if (!applied && credStep?.state === 'create' && providerNow !== 'env_file') names = [...chosen.names, ...(input.variables ?? [])];
  else if (!applied && credStep?.state === 'exists' && statusItem?.state === 'secret_missing' && existingRef) names = existingRef.variables;
  // After apply, only the secrets are left to send: no second apply.
  const secretsOnly = applied && names.length > 0;

  const blockers: string[] = [];
  if (!secretsOnly) {
    if (pack.has_environments && !env) blockers.push('Choose an environment first.');
    if (!plan.connection_id && !input.host) blockers.push('Give the host first.');
    if (credStep?.state === 'needs_input') blockers.push(credStep.detail);
    for (const s of plan.steps) if (s.state === 'blocked' && (s.id === 'credential' || s.id === 'connection')) blockers.push(s.detail);
  }
  const reasonError = touched ? validateReason(reason) : null;

  const submit = async () => {
    setTouched(true);
    setError(null);
    if (blockers.length > 0 || validateReason(reason)) return;
    const empty = emptySecrets(inputs, names);
    if (empty.length) {
      setError(`Type the value of ${empty.join(', ')}.`);
      return;
    }
    // Read once and emptied at once: from here the values live only in this function.
    const values = takeSecrets(inputs, names);
    setBusy(true);
    try {
      let r = result;
      let todo = names;
      if (!secretsOnly) {
        r = await apply.mutateAsync({ ...input, via: 'ui', reason: reason.trim() });
        onResult(r);
        setSetNames([]);
        setOutcome(null);
        todo = r.outcome !== 'failed' && r.credential_ref_id ? r.secrets_needed : [];
      }
      setDropped(values.size > 0 && todo.length === 0 ? (r?.outcome === 'failed' ? 'failed' : 'set-before') : null);
      if (r?.credential_ref_id && todo.length > 0) {
        const sent = await sendSecrets(setSecret, r.credential_ref_id, todo, values, reason.trim(), expiry || undefined);
        setOutcome(sent);
        setSetNames((old) => [...new Set([...(secretsOnly ? old : []), ...sent.set])]);
        refresh();
      }
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      values.clear();
      clearSecrets(inputs);
      setBusy(false);
    }
  };

  return (
    <section className="panel connect-section" aria-labelledby={`${id}-setup`}>
      <div className="panel-head">
        <h2 id={`${id}-setup`}>3. Secrets and apply</h2>
      </div>
      <div className="panel-body connect-body">
        {credStep?.state === 'not_needed' &&
          (optionalOnly(plan.variables, plan.choices.length).length > 0 ? (
            <p className="muted">No secret: the connection goes without {optionalOnly(plan.variables, plan.choices.length).join(', ')}, and the backend gets none. Applying sets up the rest.</p>
          ) : (
            <p className="muted">No secret: {packLabel(pack.id)} runs with your own login on this machine. Applying sets up the rest.</p>
          ))}
        {providerNow === 'env_file' && credStep?.state === 'create' && <p className="muted">No secret is typed here: the gateway reads them from the env file.</p>}
        {names.length > 0 && (
          <>
            <SecretFields names={names} prompts={chosen.prompts} inputs={inputs} where={`the gateway’s ${plan.mode === 'docker' ? 'volume store' : 'credential store'}`} />
            <Field
              label="Expires on (optional)"
              htmlFor={`${id}-expiry`}
              hint={
                plan.suggested_expiry_days
                  ? `The day the secret stops working, as you made it; filled with the help link’s ${plan.suggested_expiry_days} days. Never read from the secret.`
                  : 'The day the secret stops working, if it has one. Never read from the secret.'
              }
            >
              <input id={`${id}-expiry`} className="input" type="date" value={expiry} min={dayAfter(1)} onChange={(e) => setExpiry(e.target.value)} />
            </Field>
          </>
        )}
        <ReasonField value={reason} onChange={setReason} error={reasonError} />
        {blockers.length > 0 && (
          <ul className="notice warn connect-plain-list" aria-label="Before applying">
            {blockers.map((b) => (
              <li key={b}>{b}</li>
            ))}
          </ul>
        )}
        {error && (
          <div className="notice crit" role="alert">
            {error}
          </div>
        )}
        <div className="btnrow">
          <button type="button" className="btn primary" onClick={() => void submit()} disabled={busy}>
            {busy ? 'Working…' : secretsOnly ? 'Set the remaining secrets' : names.length > 0 ? 'Apply and set the secrets' : result ? 'Apply again' : 'Apply'}
          </button>
        </div>
        {outcome && <SecretOutcomeView outcome={outcome} />}
        {dropped === 'set-before' && (
          <p className="notice info">The reference’s secrets were set before, so nothing typed was sent. Replace them with Replace secret on the Integrations screen.</p>
        )}
        {dropped === 'failed' && <p className="notice warn">Nothing typed was sent, because a step failed. Type the secrets again when you apply again.</p>}
        {result && (
          <div className="connect-result">
            <p>
              <Badge tone={result.outcome === 'complete' ? 'good' : result.outcome === 'failed' ? 'crit' : 'warn'}>
                {result.outcome === 'complete' ? 'Applied' : result.outcome === 'failed' ? 'A step failed' : 'Applied, with steps left'}
              </Badge>{' '}
              <span className="small muted">Run {result.run_id}</span>
            </p>
            <StepList steps={result.steps} label="What applying did" />
            {result.outcome === 'failed' && <p className="small">Fix what the failed step says and apply again: the steps already done are kept.</p>}
          </div>
        )}
      </div>
    </section>
  );
}

// ---- rotate -------------------------------------------------------------------------------

function RotateFlow({ packId, env: envRef }: { packId: string; env: string }) {
  const id = useId();
  const integrations = useIntegrations();
  const integ = integrations.data?.find((i) => i.pack.id === packId);
  // The link names the environment by its id, or by its label (D83).
  const envFound = findEnvironment(integ?.environments, envRef);
  const env = envFound?.id ?? envRef;
  const envLabel = envFound?.label ?? envRef;
  const plan = useOnboardingPlan(integ ? { pack_id: packId, ...(env && integ.pack.has_environments ? { environment: env } : {}) } : null);
  const credentials = useCredentials();
  const { rotate, refresh } = useOnboardingChanges();
  const setSecret = useSetCredentialSecret();
  const inputs = useRef(new Map<string, HTMLInputElement>());
  const [reason, setReason] = useState('');
  const [touched, setTouched] = useState(false);
  const [expiry, setExpiry] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [rotation, setRotation] = useState<OnboardingRotation | null>(null);
  const [outcome, setOutcome] = useState<SecretOutcome | null>(null);
  useEffect(() => () => clearSecrets(inputs), []);

  if (integrations.isLoading || plan.isLoading || credentials.isLoading) return <SkeletonRows rows={4} cols={3} label="Loading the connection" />;
  if (integrations.error || credentials.error) {
    return (
      <div className="panel">
        <ErrorState
          error={integrations.error ?? credentials.error}
          what={integrations.error ? 'integrations' : 'credential references'}
          onRetry={() => void (integrations.error ? integrations.refetch() : credentials.refetch())}
        />
      </div>
    );
  }
  if (!integ) {
    return (
      <div className="panel">
        <EmptyState title="No such integration">The address names no integration of this gateway. Open Replace secret from a connection on the Integrations screen.</EmptyState>
      </div>
    );
  }
  if (plan.error) {
    return (
      <div className="panel">
        <ErrorState error={plan.error} what="the connection" onRetry={() => void plan.refetch()} />
      </div>
    );
  }
  const p = plan.data!;
  const conn = integ.connections.find((c) => c.id === p.connection_id);
  const ref = credentials.data?.find((r) => r.id === conn?.credential_ref_id);
  if (!conn || !ref) {
    return (
      <div className="panel">
        <EmptyState title="No connection to replace a secret of">
          This tenant has no active {packLabel(packId)} connection{envLabel ? ` in ${envLabel}` : ''}. <Link to={`/connect?pack=${encodeURIComponent(packId)}`}>Add one</Link> first.
        </EmptyState>
      </div>
    );
  }
  // Sent as it is, empty included: an empty date clears the old expiry, so a new secret never
  // inherits the date of the one it replaces.
  const expiryValue = expiry ?? (p.suggested_expiry_days ? dayAfter(p.suggested_expiry_days) : '');
  const currentExpiry = ref.expires_at;
  const names = ref.variables;
  const prompts = chosenVariables(p.variables, p.choice).prompts;
  const link = safeHelpLink(p.help?.link);
  const reasonError = touched ? validateReason(reason) : null;

  const submit = async () => {
    setTouched(true);
    setError(null);
    if (validateReason(reason)) return;
    const empty = emptySecrets(inputs, names);
    if (empty.length) {
      setError(`Type the value of ${empty.join(', ')}.`);
      return;
    }
    const values = takeSecrets(inputs, names);
    setBusy(true);
    try {
      const r = await rotate.mutateAsync({ pack_id: packId, ...(env && integ.pack.has_environments ? { environment: env } : {}), reason: reason.trim() });
      setRotation(r);
      setOutcome(await sendSecrets(setSecret, r.credential_ref_id, r.variables, values, reason.trim(), expiryValue));
      refresh();
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      values.clear();
      clearSecrets(inputs);
      setBusy(false);
    }
  };

  return (
    <>
      <section className="panel connect-section" aria-labelledby={`${id}-rotate`}>
        <div className="panel-head">
          <h2 id={`${id}-rotate`}>
            {conn.name}: {packLabel(packId)}
            {envLabel ? ` in ${envLabel}` : ''}
          </h2>
          <Badge tone="outline">{PROVIDER_LABEL[ref.provider]}</Badge>
        </div>
        <div className="panel-body connect-body">
          <p className="muted">
            Reference <code>{ref.id}</code>, on <code>{conn.upstream_url}</code>. {ref.rotated_at ? 'A secret was last set before.' : 'No secret was set yet.'}
          </p>
          {p.help && (
            <div className="connect-help">
              <p>{p.help.text}</p>
              {link && (
                <p>
                  <a href={link} target="_blank" rel="noopener noreferrer" referrerPolicy="no-referrer">
                    Open the page where you create it <Icon name="arrowRight" />
                  </a>
                </p>
              )}
            </div>
          )}
          {p.host_import && (
            <p className="notice info">
              In a browser you paste the value. Reading it from your own {packId} login is offered only by <code>tg connect {packId}</code> in a terminal.
            </p>
          )}
          {ref.provider === 'host' || ref.provider === 'env_file' ? (
            <p className="notice warn">
              {ref.provider === 'host'
                ? 'This connection uses your own login on this machine: there is no secret to replace here. Sign in again with the backend’s own CLI.'
                : `This connection reads its secrets from the env file ${ref.locator}: replace them in that file.`}
            </p>
          ) : (
            <>
              <SecretFields names={names} prompts={prompts} inputs={inputs} where={`the gateway’s ${p.mode === 'docker' ? 'volume store' : 'credential store'}`} />
              <Field
                label="Expires on (optional)"
                htmlFor={`${id}-expiry`}
                hint={
                  <>
                    The day the new secret stops working, if it has one. Never read from the secret.{' '}
                    {currentExpiry
                      ? `The current secret ${Date.parse(currentExpiry) <= Date.now() ? 'expired' : 'expires'} on ${formatDate(currentExpiry)}; left empty, that date is cleared when you replace it.`
                      : 'Left empty, the reference has no expiry.'}
                  </>
                }
              >
                <input id={`${id}-expiry`} className="input" type="date" value={expiryValue} min={dayAfter(1)} onChange={(e) => setExpiry(e.target.value)} />
              </Field>
              <ReasonField value={reason} onChange={setReason} error={reasonError} />
              {error && (
                <div className="notice crit" role="alert">
                  {error}
                </div>
              )}
              <div className="btnrow">
                <button type="button" className="btn primary" onClick={() => void submit()} disabled={busy}>
                  {busy ? 'Working…' : 'Replace the secret'}
                </button>
              </div>
              {outcome && <SecretOutcomeView outcome={outcome} />}
            </>
          )}
        </div>
      </section>
      {rotation && outcome && outcome.set.length > 0 && (
        <section className="panel connect-section" aria-labelledby={`${id}-verify`}>
          <div className="panel-head">
            <h2 id={`${id}-verify`}>Verify</h2>
          </div>
          <div className="panel-body connect-body">
            <VerifyStep packId={packId} environment={env && integ.pack.has_environments ? env : ''} />
            <Summary packId={packId} environment={env && integ.pack.has_environments ? env : ''} hasEnvironments={integ.pack.has_environments} />
          </div>
        </section>
      )}
    </>
  );
}
