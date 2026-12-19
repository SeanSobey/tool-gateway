import { useId, useState } from 'react';
import { Link } from 'react-router-dom';
import { errorMessage } from '../api/errors';
import { useConnectionChanges, useConnections, useCredentials } from '../api/queries';
import type { Connection, ConnectionUpdate, CredentialRef, Integration } from '../api/types';
import { Field, FormDialog } from '../components/FormDialog';
import { useToast } from '../components/Toast';
import { holdsSecrets, referenceLabel, takesCredentialRef, usersByReference } from '../lib/credentials';
import { packLabel } from '../lib/format';
import { pickable } from '../lib/environments';
import { VERSION_STATUS_LABEL, versionLabel } from '../lib/versions';

const NAME_RE = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/;

export function upstreamProblem(v: string): string | null {
  if (!v.trim()) return 'Give the host name, for example gitlab.example.test.';
  if (v.includes('://') || v.includes('/')) return 'Only the host name and an optional port: no https:// and no path.';
  if (!/^[A-Za-z0-9.-]+(:\d{1,5})?$/.test(v)) return 'Use a host name with an optional port, for example forecast.example.test:8443.';
  return null;
}

/** A connection setting's name as a field label: encrypt becomes Encrypt. */
function settingLabel(name: string): string {
  const words = name.replace(/_/g, ' ');
  return words.charAt(0).toUpperCase() + words.slice(1);
}

/** Add a connection to an integration, or change one. Fields left as they were are not sent. */
export function ConnectionForm({
  integ,
  connection,
  onClose,
}: {
  integ: Integration;
  /** The connection to change; a new one when left out. */
  connection?: Connection;
  onClose: () => void;
}) {
  const id = useId();
  const { create, update } = useConnectionChanges();
  const toast = useToast();
  const editing = !!connection;
  const installed = integ.backend_versions.filter((b) => b.status === 'installed');
  // The connection's own pin when it is no longer installed (failed, retired): shown so the
  // form says what it is pinned to, and not offered.
  const currentPin = connection ? integ.backend_versions.find((b) => b.id === connection.backend_version_id && b.status !== 'installed') : undefined;
  const hostInstalled = installed.find((b) => b.origin === 'host');
  const [name, setName] = useState(connection?.name ?? '');
  const [upstream, setUpstream] = useState(connection?.upstream_url ?? '');
  const [env, setEnv] = useState(connection?.environment_id ?? '');
  const [version, setVersion] = useState(connection?.backend_version_id ?? '');
  const [exact, setExact] = useState(connection?.require_exact_grammar ?? false);
  const [status, setStatus] = useState<'active' | 'disabled'>(connection?.status ?? 'active');
  // The credential reference an MCP connection uses; '' for none (a new connection then
  // gets a host reference, which holds nothing). Gcx and rd
  // connections take one too; any other CLI connection takes only host.
  const isMcp = integ.pack.adapter_kind === 'mcp';
  const takesRef = takesCredentialRef(integ.pack);
  const [credRef, setCredRef] = useState(connection?.credential_ref_id ?? '');
  // D140: the pack's connection settings (sqlcmd's encrypt), each a closed list with a default
  // that adds no flag. A setting the connection does not carry shows its default.
  const declared = integ.pack.connection_settings ?? [];
  const storedSetting = (name: string, def: string) => connection?.settings?.[name] ?? def;
  const [settings, setSettings] = useState<Record<string, string>>(() =>
    Object.fromEntries(declared.map((s) => [s.name, storedSetting(s.name, s.default)])),
  );
  // A pack whose connection host is a target (sqlcmd's server): one connection per host in
  // each environment (host-target routing).
  const hostTarget = integ.pack.host_target ?? null;
  const [touched, setTouched] = useState(false);
  const nameError = (touched || name) && !NAME_RE.test(name) ? 'Letters, digits, dots, dashes and underscores; no spaces. Start with a letter or digit.' : null;
  const upError = touched || upstream ? upstreamProblem(upstream) : null;
  const label = packLabel(integ.pack.id);
  const envAllowed = integ.pack.has_environments;

  const validate = () => {
    setTouched(true);
    if (!NAME_RE.test(name)) return 'The name is not valid: letters, digits, dots, dashes and underscores, no spaces.';
    return upstreamProblem(upstream);
  };

  // The settings to send: those not at their default (the server stores what it checked).
  const chosenSettings = (): Record<string, string> => {
    const out: Record<string, string> = {};
    for (const s of declared) {
      const v = settings[s.name];
      if (v !== undefined && v !== s.default) out[s.name] = v;
    }
    return out;
  };
  const settingsChanged = () => declared.some((s) => settings[s.name] !== storedSetting(s.name, s.default));

  const submit = async (reason: string) => {
    if (!connection) {
      const chosen = chosenSettings();
      const c = await create.mutateAsync({
        pack_id: integ.pack.id,
        name,
        upstream_url: upstream,
        reason,
        ...(env && envAllowed ? { environment_id: env } : {}),
        ...(version ? { backend_version_id: version } : {}),
        ...(exact ? { require_exact_grammar: true } : {}),
        ...(takesRef && credRef ? { credential_ref_id: credRef } : {}),
        ...(Object.keys(chosen).length > 0 ? { settings: chosen } : {}),
      });
      toast({ tone: 'good', title: `Added ${c.name}`, detail: `${label}, not checked yet.` });
      return;
    }
    const body: ConnectionUpdate = { reason };
    if (settingsChanged()) body.settings = chosenSettings();
    if (name !== connection.name) body.name = name;
    if (upstream !== connection.upstream_url) body.upstream_url = upstream;
    if (env !== (connection.environment_id ?? '')) body.environment_id = env;
    if (version && version !== connection.backend_version_id) body.backend_version_id = version;
    if (exact !== connection.require_exact_grammar) body.require_exact_grammar = exact;
    if (status !== connection.status) body.status = status;
    if (takesRef && credRef && credRef !== connection.credential_ref_id) body.credential_ref_id = credRef;
    const c = await update.mutateAsync({ id: connection.id, body });
    toast({ tone: 'good', title: `Saved ${c.name}`, detail: `${label} connection changed.` });
  };

  const oneRule = hostTarget
    ? `A tenant has one active connection per ${hostTarget} in each environment: a command runs on the connection whose host is the ${hostTarget} it names.`
    : 'A tenant has at most one active connection per integration and environment.';
  return (
    <FormDialog
      open
      wide
      onClose={onClose}
      title={editing ? `Change ${connection.name}` : `Add a ${label} connection`}
      summary={
        editing
          ? 'Only the fields you change are sent. The integration cannot change.'
          : isMcp
            ? `The MCP server gets its secrets from the credential reference you choose, and from nowhere else. ${oneRule}`
            : takesRef
              ? `The ${label} CLI has no sign-in of its own: each run gets its secrets from the credential reference you choose, and from nowhere else. ${oneRule}`
              : `In local mode the backend uses your own login on this computer; the gateway stores no secret. ${oneRule}`
      }
      confirmLabel={editing ? 'Save changes' : 'Add connection'}
      validate={validate}
      onSubmit={submit}
    >
      <Field label="Name" htmlFor={`${id}-name`} error={nameError} hint="For example GitLab or Salesforce-uat.">
        <input id={`${id}-name`} className="input" value={name} onChange={(e) => setName(e.target.value)} autoComplete="off" />
      </Field>
      <Field label="Upstream host" htmlFor={`${id}-up`} error={upError} hint="Host name with an optional port; no https:// and no path.">
        <input id={`${id}-up`} className="input mono" value={upstream} onChange={(e) => setUpstream(e.target.value)} placeholder="gitlab.example.test" autoComplete="off" spellCheck={false} />
      </Field>
      <Field
        label="Environment"
        htmlFor={`${id}-env`}
        hint={
          envAllowed
            ? hostTarget
              ? `One active connection per ${hostTarget} in each environment.`
              : 'At most one active connection per environment.'
            : `${label} has no environments, so its connections take none.`
        }
      >
        <select id={`${id}-env`} className="input" value={envAllowed ? env : ''} disabled={!envAllowed && !env} onChange={(e) => setEnv(e.target.value)}>
          <option value="">None</option>
          {connection?.environment && connection.environment.status !== 'active' && (
            <option value={connection.environment.id} disabled>
              {connection.environment.label} (retired)
            </option>
          )}
          {pickable(integ.environments).map((e) => (
            <option key={e.id} value={e.id}>
              {e.label}
              {e.is_production ? ' (production)' : ''}
            </option>
          ))}
        </select>
      </Field>
      <Field
        label="Backend version"
        htmlFor={`${id}-ver`}
        hint="Only installed versions can be pinned. The tool store and the host can hold the same version number: each is listed with where it comes from, and the form sends the one you choose by its id."
      >
        <select id={`${id}-ver`} className="input" value={version} onChange={(e) => setVersion(e.target.value)}>
          {!editing && (
            <option value="">{hostInstalled ? `The installed host version (${hostInstalled.version})` : 'The installed host version (none found)'}</option>
          )}
          {currentPin && (
            <option value={currentPin.id} disabled>
              {versionLabel(currentPin, integ.pack.adapter_kind)}: {VERSION_STATUS_LABEL[currentPin.status]}, the current pin
            </option>
          )}
          {installed.map((b) => (
            <option key={b.id} value={b.id}>
              {versionLabel(b, integ.pack.adapter_kind)}
            </option>
          ))}
        </select>
      </Field>
      {takesRef ? (
        <CredentialPicker id={`${id}-cred`} connection={connection ?? null} value={credRef} onChange={setCredRef} />
      ) : (
        <Field label="Credential" htmlFor={`${id}-cred`} hint="A CLI connection takes no credential reference in local mode.">
          <input id={`${id}-cred`} className="input" value="Host login: holds nothing, the CLI uses your own login" readOnly disabled />
        </Field>
      )}
      {declared.map((s) => (
        <Field key={s.name} label={settingLabel(s.name)} htmlFor={`${id}-set-${s.name}`} hint={s.description}>
          <select
            id={`${id}-set-${s.name}`}
            className="input"
            value={settings[s.name]}
            onChange={(e) => setSettings((cur) => ({ ...cur, [s.name]: e.target.value }))}
          >
            {s.values.map((v) => (
              <option key={v} value={v}>
                {v === s.default ? `${v} (the default)` : v}
              </option>
            ))}
          </select>
        </Field>
      ))}
      {editing && (
        <Field label="Status" htmlFor={`${id}-status`} hint="A disabled connection refuses every command that needs it.">
          <select id={`${id}-status`} className="input" value={status} onChange={(e) => setStatus(e.target.value as 'active' | 'disabled')}>
            <option value="active">Active</option>
            <option value="disabled">Disabled</option>
          </select>
        </Field>
      )}
      <label className="check span-2">
        <input type="checkbox" checked={exact} onChange={(e) => setExact(e.target.checked)} />
        Require a grammar written for exactly this version (refuse the nearest older grammar)
      </label>
    </FormDialog>
  );
}

/**
 * The credential reference an MCP connection, or a gcx or rd connection, uses. References another connection
 * already uses are listed apart and marked: the server refuses them (`credential_shared`),
 * and its answer is shown. Removed references are left out; they are never used again.
 */
function CredentialPicker({
  id,
  connection,
  value,
  onChange,
}: {
  id: string;
  connection: Connection | null;
  value: string;
  onChange: (v: string) => void;
}) {
  const refs = useCredentials();
  const conns = useConnections();
  const users = usersByReference(conns.data ?? []);
  const others = (r: CredentialRef) => (users.get(r.id) ?? []).filter((c) => c.id !== connection?.id);
  const usable = (refs.data ?? []).filter((r) => !r.removed_at && (holdsSecrets(r) || r.id === connection?.credential_ref_id));
  const free = usable.filter((r) => others(r).length === 0);
  const taken = usable.filter((r) => others(r).length > 0);
  const loading = refs.isLoading || conns.isLoading;
  return (
    <Field
      label="Credential reference"
      htmlFor={id}
      error={refs.error ? errorMessage(refs.error) : null}
      hint={
        <>
          Each reference serves one connection. Add references, and set their secrets, on the <Link to="/credentials">Credentials</Link> screen.
        </>
      }
    >
      <select id={id} className="input" value={value} onChange={(e) => onChange(e.target.value)} disabled={loading}>
        {loading && <option value={value}>Loading references…</option>}
        {!loading && !connection && <option value="">None: the host login, which holds nothing</option>}
        {!loading && free.length > 0 && (
          <optgroup label="Not used by another connection">
            {free.map((r) => (
              <option key={r.id} value={r.id}>
                {referenceLabel(r)}
                {r.id === connection?.credential_ref_id ? ' (this connection’s)' : ''}
              </option>
            ))}
          </optgroup>
        )}
        {!loading && taken.length > 0 && (
          <optgroup label="Used by another connection: refused">
            {taken.map((r) => (
              <option key={r.id} value={r.id}>
                {referenceLabel(r)} (used by {others(r).map((c) => c.name).join(', ')})
              </option>
            ))}
          </optgroup>
        )}
      </select>
    </Field>
  );
}
