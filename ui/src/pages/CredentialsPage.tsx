// Credential references (decisions D52 and D60): where an MCP connection's secrets
// are, and which variables they fill. The page lists the tenant's references with the
// connections that use them, creates `os_store` and `env_file` references, sets an
// `os_store` reference's secrets one variable at a time, and removes references.
//
// A secret is typed only into the password field of SetSecretDialog. The field is not
// controlled: the value is never in React state. It is read once when the form is sent, goes
// into the body of one PUT, and the field is emptied as the request is sent and again when it
// settles. It is not put in a URL, storage, a cache, a log or a message; the API never
// returns one, so nothing here can show one.

import { motion } from 'motion/react';
import { useEffect, useId, useMemo, useRef, useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { useTenant } from '../api/ApiContext';
import { ApiError } from '../api/client';
import { useConnections, useCredentialChanges, useCredentials, useSetCredentialSecret } from '../api/queries';
import type { Connection, CredentialRef } from '../api/types';
import { Badge } from '../components/Badge';
import { Field, FormDialog, ReasonDialog, type ReasonRequest } from '../components/FormDialog';
import { Icon } from '../components/Icon';
import { PageHeader } from '../components/Page';
import { SkeletonRows } from '../components/Skeleton';
import { EmptyState, ErrorState } from '../components/StateView';
import { useToast } from '../components/Toast';
import { PROVIDER_HINT, PROVIDER_LABEL, holdsSecrets, parseVariables, usersByReference, variablesProblem, variablesText } from '../lib/credentials';
import { formatDate, relativeTime } from '../lib/format';
import { itemVariants, listVariants, reducedMotionNow, useReducedMotion } from '../lib/motion';
import './CredentialsPage.css';

export function CredentialsPage() {
  const { tenant, can } = useTenant();
  const refs = useCredentials();
  const conns = useConnections();
  const { remove } = useCredentialChanges();
  const toast = useToast();
  const reduce = !!useReducedMotion();
  const canManage = can('tenant-admin');
  const [params] = useSearchParams();
  const focus = params.get('ref');
  const [creating, setCreating] = useState(false);
  const [secretFor, setSecretFor] = useState<{ ref: CredentialRef; variable: string } | null>(null);
  const [request, setRequest] = useState<ReasonRequest | null>(null);
  const [showHost, setShowHost] = useState(false);

  const users = useMemo(() => usersByReference(conns.data ?? []), [conns.data]);
  const all = refs.data ?? [];
  // References that hold secrets first, newest id last; removed ones at the end.
  const withSecrets = all.filter(holdsSecrets).sort((a, b) => Number(!!a.removed_at) - Number(!!b.removed_at) || a.id.localeCompare(b.id));
  const hostRefs = all.filter((r) => !holdsSecrets(r));
  const shown = showHost ? [...withSecrets, ...hostRefs] : withSecrets;

  useEffect(() => {
    if (!focus || !refs.data) return;
    const el = document.getElementById(`cred-${focus}`);
    el?.scrollIntoView({ block: 'center', behavior: reduce ? 'auto' : 'smooth' });
    el?.focus({ preventScroll: true });
  }, [focus, refs.data, reduce]);

  const askRemove = (r: CredentialRef) => {
    const using = users.get(r.id) ?? [];
    const active = using.filter((c) => c.status === 'active');
    const disabled = using.filter((c) => c.status === 'disabled');
    setRequest({
      title: `Remove credential reference ${r.id}`,
      summary: (
        <>
          <p>
            Removes the {PROVIDER_LABEL[r.provider]} reference <code>{r.id}</code>
            {r.variables.length > 0 && (
              <>
                {' '}
                with {r.variables.length === 1 ? 'its variable' : `its ${r.variables.length} variables`} <code>{variablesText(r)}</code>
              </>
            )}
            . It is kept, marked removed, and never used again.
          </p>
          {r.provider === 'os_store' && (
            <p>
              Its Windows Credential Manager {r.variables.length === 1 ? 'entry is' : 'entries are'} deleted:{' '}
              <code>{r.variables.map((v) => `${r.locator}${v}`).join(', ')}</code>.
            </p>
          )}
          {r.provider === 'env_file' && (
            <p>
              The env file <code>{r.locator}</code> itself is not touched.
            </p>
          )}
          {active.length > 0 && (
            <p className="warn-text">
              Active connection {active.map((c) => c.name).join(', ')} uses it, so the gateway will refuse until that connection has another
              reference or is disabled.
            </p>
          )}
          {disabled.length > 0 && <p>Disabled connection {disabled.map((c) => c.name).join(', ')} still names it, and cannot run with it again.</p>}
        </>
      ),
      confirmLabel: 'Remove reference',
      danger: true,
      submit: async (reason) => {
        await remove.mutateAsync({ id: r.id, reason });
        toast({ tone: 'good', title: `Removed ${r.id}`, detail: 'It is never used again.' });
      },
    });
  };

  return (
    <div className="page">
      <PageHeader
        eyebrow={tenant?.name ?? 'Tenant'}
        title="Credential references"
        lead="A credential reference says where a backend's secrets are (an MCP server's, or a CLI's with no sign-in of its own, such as gcx or rd) and which variables of its environment they fill. Each connection names its own; the gateway's database holds the reference, never a secret, and no screen can show one."
        actions={
          <>
            <Link className="btn" to="/integrations">
              <Icon name="plug" /> Connections
            </Link>
            {canManage && (
              <button type="button" className="btn primary" onClick={() => setCreating(true)}>
                <Icon name="key" /> New reference
              </button>
            )}
          </>
        }
      />

      <section className="panel" aria-labelledby="cred-h">
        <div className="panel-head">
          <h2 id="cred-h">This tenant's references</h2>
          {hostRefs.length > 0 && (
            <button type="button" className="btn ghost small" aria-pressed={showHost} onClick={() => setShowHost((x) => !x)}>
              {showHost ? 'Hide' : 'Show'} {hostRefs.length} host {hostRefs.length === 1 ? 'reference' : 'references'}
            </button>
          )}
        </div>
        {refs.isLoading || conns.isLoading ? (
          <SkeletonRows rows={5} cols={5} label="Loading credential references" />
        ) : refs.error || conns.error ? (
          <ErrorState error={refs.error ?? conns.error} what="credential references" onRetry={() => void (refs.error ? refs.refetch() : conns.refetch())} />
        ) : shown.length === 0 ? (
          <EmptyState title="No credential references yet">
            Most CLI connections use your own login and need none. An MCP connection that needs a secret, such as Library's API key, names one, and so
            does a Grafana or Rundeck connection, whose CLI has no sign-in of its own: create it here, then choose it on the connection.
          </EmptyState>
        ) : (
          <div className="tablewrap">
            <table className="data cred-table">
              <caption className="sr-only">Credential references of this tenant</caption>
              <thead>
                <tr>
                  <th scope="col">Reference</th>
                  <th scope="col">Variables</th>
                  <th scope="col">Used by</th>
                  <th scope="col">State</th>
                  {canManage && (
                    <th scope="col">
                      <span className="sr-only">Actions</span>
                    </th>
                  )}
                </tr>
              </thead>
              <motion.tbody variants={listVariants(shown.length, reduce)} initial={reducedMotionNow() ? false : 'hidden'} animate="show">
                {shown.map((r) => (
                  <ReferenceRow
                    key={r.id}
                    r={r}
                    using={users.get(r.id) ?? []}
                    highlighted={focus === r.id}
                    canManage={canManage}
                    onSetSecret={(variable) => setSecretFor({ ref: r, variable })}
                    onRemove={() => askRemove(r)}
                  />
                ))}
              </motion.tbody>
            </table>
          </div>
        )}
        {!showHost && hostRefs.length > 0 && (
          <p className="muted small cred-foot">
            {hostRefs.length} host {hostRefs.length === 1 ? 'reference is' : 'references are'} not listed: one for each connection that uses your own login. They
            hold nothing.
          </p>
        )}
      </section>

      <EnvFileNote />

      {creating && <CreateReference onClose={() => setCreating(false)} />}
      {secretFor && <SetSecretDialog target={secretFor} onClose={() => setSecretFor(null)} />}
      <ReasonDialog request={request} onClose={() => setRequest(null)} />
    </div>
  );
}

function ReferenceRow({
  r,
  using,
  highlighted,
  canManage,
  onSetSecret,
  onRemove,
}: {
  r: CredentialRef;
  using: Connection[];
  highlighted: boolean;
  canManage: boolean;
  onSetSecret: (variable: string) => void;
  onRemove: () => void;
}) {
  const removed = !!r.removed_at;
  const settable = canManage && !removed && r.provider === 'os_store';
  return (
    <motion.tr variants={itemVariants} id={`cred-${r.id}`} tabIndex={-1} className={`${removed ? 'cred-removed' : ''} ${highlighted ? 'cred-focus' : ''}`}>
      <td>
        <div className="cred-ref">
          <b>{PROVIDER_LABEL[r.provider]}</b>
          <code className="small">{r.id}</code>
          {r.provider === 'env_file' ? (
            <span className="small">
              <span className="muted">File </span>
              <code className="cred-path">{r.locator}</code>
            </span>
          ) : r.provider === 'os_store' ? (
            <span className="muted small">
              Entries <code>{r.locator}&lt;variable&gt;</code>
            </span>
          ) : (
            <span className="muted small">{PROVIDER_HINT[r.provider]}</span>
          )}
        </div>
      </td>
      <td>
        {r.variables.length === 0 ? (
          <span className="muted">None</span>
        ) : (
          <ul className="cred-vars" aria-label={`Variables of ${r.id}`}>
            {r.variables.map((v) => (
              <li key={v}>
                <code>{v}</code>
                {settable && (
                  <button type="button" className="btn ghost small" onClick={() => onSetSecret(v)} aria-label={`Set ${v} of ${r.id}`}>
                    Set secret
                  </button>
                )}
              </li>
            ))}
          </ul>
        )}
      </td>
      <td>
        {using.length === 0 ? (
          <span className="muted">Not used</span>
        ) : (
          <ul className="cred-users">
            {using.map((c) => (
              <li key={c.id}>
                <Link to={`/integrations?pack=${encodeURIComponent(c.pack_id)}`}>{c.name}</Link>
                {c.status === 'disabled' && (
                  <>
                    {' '}
                    <Badge tone="neutral">Disabled</Badge>
                  </>
                )}
              </li>
            ))}
          </ul>
        )}
      </td>
      <td>
        {removed ? (
          <>
            <Badge tone="crit">Removed</Badge>
            <div className="muted small">{formatDate(r.removed_at)}: never used again</div>
          </>
        ) : r.provider === 'os_store' ? (
          r.rotated_at ? (
            <>
              <Badge tone="good">Active</Badge>
              <div className="muted small">A secret was last set {relativeTime(r.rotated_at)}</div>
            </>
          ) : (
            <>
              <Badge tone="warn">No secret set</Badge>
              <div className="muted small">Set each variable before a connection uses it</div>
            </>
          )
        ) : (
          <>
            <Badge tone="good">Active</Badge>
            {r.provider === 'env_file' && <div className="muted small">Read when the server starts</div>}
          </>
        )}
        {r.last_check_status && r.last_check_status !== 'ok' && <div className="muted small">Last check: {r.last_check_status}</div>}
      </td>
      {canManage && (
        <td className="row-actions">
          {!removed && (
            <button type="button" className="btn ghost small" onClick={onRemove} aria-label={`Remove ${r.id}`}>
              Remove
            </button>
          )}
        </td>
      )}
    </motion.tr>
  );
}

/** D60: where an env file may be. The server checks it; the browser never does. */
function EnvFileNote() {
  return (
    <section className="panel cred-note" aria-label="About env files">
      <Icon name="file" />
      <div>
        <b>Env files.</b> An env file reference names a file that must lie inside a folder this machine's <code>config.yaml</code> lists under{' '}
        <code>credentials.env_file_dirs</code>. Network paths (<code>\\server\share</code> or <code>//server/share</code>) and relative paths are refused. The gateway checks the
        path when the reference is created and before every read; with no folder listed, no env file can be used.
      </div>
    </section>
  );
}

function CreateReference({ onClose }: { onClose: () => void }) {
  const id = useId();
  const { create } = useCredentialChanges();
  const toast = useToast();
  const [provider, setProvider] = useState<'os_store' | 'env_file'>('os_store');
  const [variables, setVariables] = useState('');
  const [file, setFile] = useState('');
  const [touched, setTouched] = useState(false);
  const vars = parseVariables(variables);
  const varError = touched || variables ? variablesProblem(vars) : null;
  const fileError = provider === 'env_file' && touched && !file.trim() ? "Give the env file's full path." : null;

  const validate = () => {
    setTouched(true);
    const v = variablesProblem(vars);
    if (v) return v;
    // Only that it is filled: the path itself is the server's to judge (D60).
    if (provider === 'env_file' && !file.trim()) return "Give the env file's full path.";
    return null;
  };

  const submit = async (reason: string) => {
    const r = await create.mutateAsync({ provider, variables: vars, reason, ...(provider === 'env_file' ? { file: file.trim() } : {}) });
    toast({
      tone: 'good',
      title: `Added ${r.id}`,
      detail: provider === 'os_store' ? 'Set its secrets next, one variable at a time.' : 'Choose it on the connection that should use it.',
    });
  };

  return (
    <FormDialog
      open
      wide
      onClose={onClose}
      title="New credential reference"
      summary="A reference names where an MCP server's secrets are and which variables they fill. It never holds a secret itself, and each reference serves one connection."
      confirmLabel="Add reference"
      validate={validate}
      onSubmit={submit}
    >
      <Field label="Where the secrets are" htmlFor={`${id}-prov`} hint={PROVIDER_HINT[provider]}>
        <select id={`${id}-prov`} className="input" value={provider} onChange={(e) => setProvider(e.target.value as 'os_store' | 'env_file')}>
          <option value="os_store">{PROVIDER_LABEL.os_store}</option>
          <option value="env_file">{PROVIDER_LABEL.env_file}</option>
        </select>
      </Field>
      <Field
        label="Variables"
        htmlFor={`${id}-vars`}
        error={varError}
        hint="The names the server reads from its environment, separated by commas or spaces. For example DEMO_API_KEY."
      >
        <input
          id={`${id}-vars`}
          className="input mono"
          value={variables}
          onChange={(e) => setVariables(e.target.value)}
          placeholder="DEMO_API_KEY"
          autoComplete="off"
          spellCheck={false}
        />
      </Field>
      {provider === 'env_file' && (
        <div className="span-2 cred-file">
          <Field
            label="Env file"
            htmlFor={`${id}-file`}
            error={fileError}
            hint={
              <>
                The full local path of the file, with backslashes or forward slashes. It must be inside a folder this machine's <code>config.yaml</code> lists under{' '}
                <code>credentials.env_file_dirs</code>; network paths are refused. The gateway checks it, not this page.
              </>
            }
          >
            <input
              id={`${id}-file`}
              className="input mono"
              value={file}
              onChange={(e) => setFile(e.target.value)}
              placeholder="C:\env-files\paperback.env"
              autoComplete="off"
              spellCheck={false}
            />
          </Field>
        </div>
      )}
    </FormDialog>
  );
}

/**
 * Sets one secret. The password field is uncontrolled, so the value never enters React
 * state; it is read when the form is sent and the field is emptied at once, and again when
 * the request settles, whether it succeeded or failed. setCredentialSecret is called
 * directly, not through a React Query mutation, which would keep the value in its cache.
 */
function SetSecretDialog({ target, onClose }: { target: { ref: CredentialRef; variable: string }; onClose: () => void }) {
  const id = useId();
  const field = useRef<HTMLInputElement>(null);
  const setSecret = useSetCredentialSecret();
  const toast = useToast();
  const { ref, variable } = target;
  const empty = () => {
    if (field.current) field.current.value = '';
  };
  // Also when the dialog closes without sending.
  useEffect(() => empty, []);

  const submit = async (reason: string) => {
    let value = field.current?.value ?? '';
    empty();
    try {
      await setSecret(ref.id, variable, { value, reason });
    } catch (err) {
      // The core never quotes a secret in an error; this keeps it so if one ever did.
      if (err instanceof ApiError && value && err.message.includes(value)) {
        throw new ApiError(err.status, err.code, err.message.split(value).join('[hidden]'), err.traceId);
      }
      throw err;
    } finally {
      value = '';
      empty();
    }
    toast({ tone: 'good', title: `Set ${variable} of ${ref.id}`, detail: 'The Windows Credential Manager holds it. It is never shown.' });
  };

  return (
    <FormDialog
      open
      onClose={onClose}
      title={`Set ${variable} of ${ref.id}`}
      summary={
        <>
          <p>
            The value goes to the Windows Credential Manager entry <code>{`${ref.locator}${variable}`}</code> and nowhere else: not the gateway's database or
            logs, and not the audit log, which records only that {variable} was set. It is never shown again, here or anywhere.
          </p>
          <p>A server of a connection that uses this reference starts again with it on its next call.</p>
        </>
      }
      confirmLabel="Set secret"
      validate={() => (field.current?.value.trim() ? null : `Type the value of ${variable}.`)}
      onSubmit={submit}
    >
      <div className="span-2">
        <Field label={`Value of ${variable}`} htmlFor={`${id}-secret`} hint="Typed here and sent once. The field is emptied as soon as it is sent.">
          <input
            ref={field}
            id={`${id}-secret`}
            className="input mono"
            type="password"
            autoComplete="new-password"
            spellCheck={false}
            autoCapitalize="off"
            autoCorrect="off"
          />
        </Field>
      </div>
    </FormDialog>
  );
}
