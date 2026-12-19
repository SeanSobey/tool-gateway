// Environments (decisions D81 to D83): the platform's one list. Each environment has an
// id that never changes and is never reused, and a label people see, which may change; rules,
// whitelist entries, connections and scopes hold the id. Platform administrators add, relabel,
// describe, mark production, reorder and retire environments here, each with a reason kept in
// the audit log. A retired environment is never changed, restored or deleted: it stays, collapsed
// at the end, so history keeps its label. Everyone else does not see the page.

import { useId, useState } from 'react';
import { useTenant } from '../api/ApiContext';
import { useEnvironmentChanges, useEnvironments } from '../api/queries';
import type { Environment } from '../api/types';
import { Badge } from '../components/Badge';
import { Drawer } from '../components/Drawer';
import { Field, FormDialog, ReasonDialog, type ReasonRequest } from '../components/FormDialog';
import { Icon } from '../components/Icon';
import { PageHeader } from '../components/Page';
import { SkeletonRows } from '../components/Skeleton';
import { EmptyState, ErrorState } from '../components/StateView';
import { useToast } from '../components/Toast';
import { formatDate } from '../lib/format';
import { pickable } from '../lib/environments';
import './EnvironmentsPage.css';

const LEAD =
  'One list for the whole gateway. An environment’s id never changes and is never reused: scripts, TG_ENV, connect.yaml and team policy files should name it by its id. The label is what people see and type, and can be changed.';

export function EnvironmentsPage() {
  const { isPlatformAdmin } = useTenant();
  if (!isPlatformAdmin) {
    return (
      <div className="page">
        <PageHeader eyebrow="Whole gateway" title="Environments" />
        <div className="panel">
          <EmptyState title="Platform administrators only">
            The environments are the whole gateway’s. Only a platform administrator can see this page and change them.
          </EmptyState>
        </div>
      </div>
    );
  }
  return <Environments />;
}

type Editing = { kind: 'add' } | { kind: 'label'; env: Environment } | { kind: 'describe'; env: Environment };

function Environments() {
  const q = useEnvironments();
  const changes = useEnvironmentChanges();
  const toast = useToast();
  const [editing, setEditing] = useState<Editing | null>(null);
  const [request, setRequest] = useState<ReasonRequest | null>(null);
  const [managing, setManaging] = useState<string | null>(null);
  const all = q.data ?? [];
  const active = pickable(all);
  const managed = managing ? active.find((e) => e.id === managing) : undefined;
  const retired = all.filter((e) => e.status === 'retired').sort((a, b) => a.position - b.position);

  const askProduction = (e: Environment) => {
    const on = !e.is_production;
    setRequest({
      title: on ? `Mark ${e.label} as production` : `Mark ${e.label} as not production`,
      summary: (
        <p>
          {on
            ? `${e.label} is then shown as production wherever it appears. The mark is shown, never enforced: policy decides what runs.`
            : `${e.label} is then no longer shown as production. Policy is not changed.`}
        </p>
      ),
      confirmLabel: on ? 'Mark production' : 'Mark not production',
      submit: async (reason) => {
        await changes.production.mutateAsync({ id: e.id, is_production: on, reason });
        toast({ tone: 'good', title: on ? `${e.label} is production` : `${e.label} is not production` });
      },
    });
  };

  const askMove = (e: Environment, to: number) =>
    setRequest({
      title: `Move ${e.label} ${to < e.position ? 'up' : 'down'}`,
      summary: <p>{`${e.label} becomes number ${to} of ${active.length}. Lists and pickers show the environments in this order.`}</p>,
      confirmLabel: 'Move',
      submit: async (reason) => {
        await changes.move.mutateAsync({ id: e.id, position: to, reason });
        toast({ tone: 'good', title: `Moved ${e.label}`, detail: `Now number ${to}.` });
      },
    });

  const askRetire = (e: Environment) =>
    setRequest({
      title: `Retire ${e.label}`,
      summary: (
        <>
          <p>
            {e.label} (<code>{e.id}</code>) can no longer be chosen or named. It is kept, so history still shows its label, and it is never
            restored or deleted. Its label may be given to a new environment.
          </p>
          <p>The gateway refuses while anything uses it: an active connection, a rule or whitelist entry in a current policy, or a live scope.</p>
        </>
      ),
      confirmLabel: 'Retire environment',
      danger: true,
      submit: async (reason) => {
        await changes.retire.mutateAsync({ id: e.id, reason });
        toast({ tone: 'good', title: `Retired ${e.label}`, detail: 'It is kept for history and never used again.' });
      },
    });

  return (
    <div className="page">
      <PageHeader
        eyebrow="Whole gateway"
        title="Environments"
        lead={LEAD}
        actions={
          <button type="button" className="btn primary" onClick={() => setEditing({ kind: 'add' })}>
            <Icon name="plug" /> Add an environment
          </button>
        }
      />
      <section className="panel" aria-labelledby="env-h">
        <div className="panel-head">
          <h2 id="env-h">Active environments</h2>
          <span className="muted small">{q.data ? `${active.length} in this order` : null}</span>
        </div>
        {q.isLoading ? (
          <SkeletonRows rows={4} cols={5} label="Loading environments" />
        ) : q.error ? (
          <ErrorState error={q.error} what="environments" onRetry={() => void q.refetch()} />
        ) : active.length === 0 ? (
          <EmptyState title="No environments yet">
            A new gateway has none. Add them here, or import your team’s policy (<code>tg admin policy import</code>), which brings the team’s list.
          </EmptyState>
        ) : (
          <div className="tablewrap">
            <table className="data env-table">
              <caption className="sr-only">Active environments, in order</caption>
              <thead>
                <tr>
                  <th scope="col">#</th>
                  <th scope="col">Label</th>
                  <th scope="col">Id</th>
                  <th scope="col">Production</th>
                  <th scope="col">Status</th>
                  <th scope="col">
                    <span className="sr-only">Actions</span>
                  </th>
                </tr>
              </thead>
              <tbody>
                {active.map((e, i) => (
                  <tr key={e.id} aria-label={e.label}>
                    <td className="muted">{i + 1}</td>
                    <td>
                      <b>{e.label}</b>
                      {e.description ? <div className="muted small">{e.description}</div> : null}
                    </td>
                    <td>
                      <EnvId id={e.id} label={e.label} />
                    </td>
                    <td>{e.is_production ? <Badge tone="crit">Production</Badge> : <span className="muted">no</span>}</td>
                    <td>
                      <Badge tone="good">Active</Badge>
                    </td>
                    <td className="row-actions">
                      <button type="button" className="btn ghost small" onClick={() => setManaging(e.id)} aria-label={`Manage ${e.label}`}>
                        Manage
                      </button>
                      <button
                        type="button"
                        className="btn ghost small icon-btn"
                        disabled={i === 0}
                        onClick={() => askMove(e, i)}
                        aria-label={`Move ${e.label} up`}
                        title={`Move ${e.label} up`}
                      >
                        <Icon name="arrowUp" />
                      </button>
                      <button
                        type="button"
                        className="btn ghost small icon-btn"
                        disabled={i === active.length - 1}
                        onClick={() => askMove(e, i + 2)}
                        aria-label={`Move ${e.label} down`}
                        title={`Move ${e.label} down`}
                      >
                        <Icon name="arrowDown" />
                      </button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>
      {retired.length > 0 && (
        <section className="panel" aria-label="Retired environments">
          <details className="env-retired">
            <summary>
              Retired ({retired.length}) <span className="muted small">kept for history; never changed, restored or used again</span>
            </summary>
            <ul className="plain-list">
              {retired.map((e) => (
                <li key={e.id} aria-label={`${e.label}, retired`}>
                  <b>{e.label}</b> <EnvId id={e.id} label={e.label} /> <Badge tone="neutral">Retired</Badge>
                  {e.retired_at ? <span className="muted small"> {formatDate(e.retired_at)}</span> : null}
                  {e.description ? <div className="muted small">{e.description}</div> : null}
                </li>
              ))}
            </ul>
          </details>
        </section>
      )}
      <Drawer open={!!managed} onClose={() => setManaging(null)} eyebrow="Environment" title={managed?.label ?? ''} width={440}>
        {managed && (
          <ManageEnvironment
            env={managed}
            onLabel={() => {
              setManaging(null);
              setEditing({ kind: 'label', env: managed });
            }}
            onDescribe={() => {
              setManaging(null);
              setEditing({ kind: 'describe', env: managed });
            }}
            onProduction={() => {
              setManaging(null);
              askProduction(managed);
            }}
            onRetire={() => {
              setManaging(null);
              askRetire(managed);
            }}
          />
        )}
      </Drawer>
      {editing && <EditDialog editing={editing} onClose={() => setEditing(null)} />}
      <ReasonDialog request={request} onClose={() => setRequest(null)} />
    </div>
  );
}

/** What one environment is, and the four actions that change it (each opens its own dialog with a reason). */
function ManageEnvironment(props: { env: Environment; onLabel: () => void; onDescribe: () => void; onProduction: () => void; onRetire: () => void }) {
  const { env } = props;
  return (
    <div className="env-manage">
      <dl className="env-facts">
        <dt>Label</dt>
        <dd>{env.label}</dd>
        <dt>Id</dt>
        <dd>
          <EnvId id={env.id} label={env.label} />
        </dd>
        <dt>Description</dt>
        <dd>{env.description ? env.description : <span className="muted">none</span>}</dd>
        <dt>Production</dt>
        <dd>{env.is_production ? <Badge tone="crit">Production</Badge> : <span className="muted">no</span>}</dd>
        <dt>Status</dt>
        <dd>
          <Badge tone="good">Active</Badge>
        </dd>
      </dl>
      <div className="env-manage-actions">
        <button type="button" className="btn" onClick={props.onLabel} aria-label={`Change the label of ${env.label}`}>
          Change label
        </button>
        <button type="button" className="btn" onClick={props.onDescribe} aria-label={`Describe ${env.label}`}>
          Describe
        </button>
        <button
          type="button"
          className="btn"
          onClick={props.onProduction}
          aria-label={env.is_production ? `Mark ${env.label} as not production` : `Mark ${env.label} as production`}
        >
          {env.is_production ? 'Mark not production' : 'Mark production'}
        </button>
        <button type="button" className="btn" onClick={props.onRetire} aria-label={`Retire ${env.label}`}>
          Retire
        </button>
      </div>
    </div>
  );
}

/** The id, muted, with a copy button: what scripts and files should name. */
function EnvId({ id, label }: { id: string; label: string }) {
  const [copied, setCopied] = useState(false);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(id);
      setCopied(true);
    } catch {
      setCopied(false);
    }
  };
  return (
    <span className="env-id">
      <code className="muted">{id}</code>
      <button type="button" className="btn ghost small" onClick={() => void copy()} aria-label={`Copy the id of ${label}`}>
        <Icon name={copied ? 'check' : 'file'} /> {copied ? 'Copied' : 'Copy'}
      </button>
    </span>
  );
}

/** Add, change a label, or describe: one field and the reason. */
function EditDialog({ editing, onClose }: { editing: Editing; onClose: () => void }) {
  const id = useId();
  const changes = useEnvironmentChanges();
  const toast = useToast();
  const env = editing.kind === 'add' ? null : editing.env;
  const [label, setLabel] = useState(env?.label ?? '');
  const [description, setDescription] = useState(env?.description ?? '');
  const [production, setProduction] = useState(false);

  const title = editing.kind === 'add' ? 'Add an environment' : editing.kind === 'label' ? `Change the label of ${env!.label}` : `Describe ${env!.label}`;
  const validate = () => {
    if (editing.kind !== 'describe' && !label.trim()) return 'Give a label, 1 to 64 characters.';
    if (editing.kind !== 'describe' && [...label.trim()].length > 64) return 'A label is at most 64 characters.';
    if (editing.kind !== 'label' && new TextEncoder().encode(description.trim()).length > 200) return 'A description is at most 200 bytes.';
    return null;
  };
  const submit = async (reason: string) => {
    if (editing.kind === 'add') {
      const e = await changes.create.mutateAsync({ label: label.trim(), reason, is_production: production, ...(description.trim() ? { description: description.trim() } : {}) });
      toast({ tone: 'good', title: `Added ${e.label}`, detail: `Its id is ${e.id}: name it by this id in scripts and files.` });
    } else if (editing.kind === 'label') {
      const e = await changes.label.mutateAsync({ id: editing.env.id, label: label.trim(), reason });
      toast({ tone: 'good', title: `${editing.env.label} is now ${e.label}`, detail: `Its id stays ${e.id}.` });
    } else {
      const e = await changes.describe.mutateAsync({ id: editing.env.id, description: description.trim(), reason });
      toast({ tone: 'good', title: `Described ${e.label}` });
    }
  };
  return (
    <FormDialog
      open
      onClose={onClose}
      title={title}
      summary={
        editing.kind === 'add' ? (
          <p>The gateway gives the environment an id of ten lower-case letters and digits that never changes. It goes at the end of the list.</p>
        ) : editing.kind === 'label' ? (
          <p>
            The id <code>{env!.id}</code> stays, so every rule, whitelist entry, connection and scope keeps naming this environment. Anything that names it by
            its old label (a script, TG_ENV, connect.yaml) stops matching.
          </p>
        ) : undefined
      }
      confirmLabel={editing.kind === 'add' ? 'Add environment' : 'Save'}
      validate={validate}
      onSubmit={submit}
    >
      {editing.kind !== 'describe' && (
        <Field label="Label" htmlFor={`${id}-label`} hint="1 to 64 characters; unique among active environments, case aside. For example UAT.">
          <input id={`${id}-label`} className="input" value={label} onChange={(e) => setLabel(e.target.value)} autoComplete="off" />
        </Field>
      )}
      {editing.kind !== 'label' && (
        <Field label="Description" htmlFor={`${id}-desc`} hint="Optional, at most 200 bytes. Empty clears it.">
          <input id={`${id}-desc`} className="input" value={description} onChange={(e) => setDescription(e.target.value)} autoComplete="off" />
        </Field>
      )}
      {editing.kind === 'add' && (
        <div className="field">
          <label className="check">
            <input type="checkbox" checked={production} onChange={(e) => setProduction(e.target.checked)} /> Production
          </label>
          <span className="field-hint">Shown wherever the environment appears; never enforced.</span>
        </div>
      )}
    </FormDialog>
  );
}
