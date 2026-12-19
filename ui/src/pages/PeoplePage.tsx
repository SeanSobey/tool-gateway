import { motion } from 'motion/react';
import { useId, useState } from 'react';
import { useTenant } from '../api/ApiContext';
import { usePeople, usePeopleChanges } from '../api/queries';
import type { Member, MembershipRole } from '../api/types';
import { Badge } from '../components/Badge';
import { Field, FormDialog, ReasonDialog, type ReasonRequest } from '../components/FormDialog';
import { Icon } from '../components/Icon';
import { PageHeader } from '../components/Page';
import { SkeletonRows } from '../components/Skeleton';
import { EmptyState, ErrorState } from '../components/StateView';
import { useToast } from '../components/Toast';
import { formatDate } from '../lib/format';
import { itemVariants, listVariants, reducedMotionNow, useReducedMotion } from '../lib/motion';
import './PeoplePage.css';

export function PeoplePage() {
  const { tenant, can, me } = useTenant();
  const q = usePeople();
  const { remove, setRole } = usePeopleChanges();
  const toast = useToast();
  const reduce = useReducedMotion();
  const [adding, setAdding] = useState(false);
  const [request, setRequest] = useState<ReasonRequest | null>(null);
  const canManage = can('tenant-admin');
  const members = q.data ?? [];
  // The core refuses to demote or remove the tenant's last administrator (409
  // last_admin), so the page does not offer it (D78).
  const adminCount = members.filter((m) => m.role === 'admin').length;
  const isLastAdmin = (m: Member) => m.role === 'admin' && adminCount <= 1;

  const askRole = (m: Member) => {
    const to: MembershipRole = m.role === 'admin' ? 'member' : 'admin';
    setRequest({
      title: to === 'admin' ? `Make ${m.display_name} an administrator` : `Make ${m.display_name} a member`,
      summary: (
        <p>
          {to === 'admin'
            ? `${m.display_name} will be able to change this tenant’s catalog, policy, profiles, connections and members.`
            : `${m.display_name} will keep reading this tenant and running commands, but no longer change it.`}
        </p>
      ),
      confirmLabel: to === 'admin' ? 'Make administrator' : 'Make member',
      submit: async (reason) => {
        const r = await setRole.mutateAsync({ personId: m.id, role: to, reason });
        toast({ tone: 'good', title: `${r.display_name} is now ${r.role === 'admin' ? 'an administrator' : 'a member'}`, detail: `In ${tenant?.name ?? 'this tenant'}.` });
      },
    });
  };

  const askRemove = (m: Member) =>
    setRequest({
      title: `Remove ${m.display_name}`,
      summary: (
        <p>
          {m.display_name} ({m.external_id}) stops being a member of {tenant?.name ?? 'this tenant'}: their commands here are refused from now on.
          The membership is kept in the history with its end date.
        </p>
      ),
      confirmLabel: 'Remove from tenant',
      danger: true,
      submit: async (reason) => {
        await remove.mutateAsync({ personId: m.id, reason });
        toast({ tone: 'good', title: `Removed ${m.display_name}`, detail: `From ${tenant?.name ?? 'this tenant'}.` });
      },
    });

  return (
    <div className="page">
      <PageHeader
        eyebrow={tenant?.name ?? 'Tenant'}
        title="People"
        lead="Who belongs to this tenant and with which role. Administrators change its catalog, policy, profiles, connections and members; members read them and run commands."
        actions={
          canManage && (
            <button type="button" className="btn primary" onClick={() => setAdding(true)}>
              <Icon name="users" /> Add a person
            </button>
          )
        }
      />
      <section className="panel" aria-labelledby="people-h">
        <div className="panel-head">
          <h2 id="people-h">Members</h2>
          <span className="muted small">{q.data ? `${members.length} ${members.length === 1 ? 'person' : 'people'}` : null}</span>
        </div>
        {q.isLoading ? (
          <SkeletonRows rows={5} cols={4} label="Loading members" />
        ) : q.error ? (
          <ErrorState error={q.error} what="members" onRetry={() => void q.refetch()} />
        ) : members.length === 0 ? (
          <EmptyState title="No members">Nobody belongs to this tenant yet.</EmptyState>
        ) : (
          <div className="tablewrap">
            <table className="data">
              <caption className="sr-only">Members of {tenant?.name}</caption>
              <thead>
                <tr>
                  <th scope="col">Name</th>
                  <th scope="col">OS account</th>
                  <th scope="col">Role</th>
                  <th scope="col">Member since</th>
                  {canManage && <th scope="col"><span className="sr-only">Actions</span></th>}
                </tr>
              </thead>
              <motion.tbody variants={listVariants(members.length, reduce)} initial={reducedMotionNow() ? false : 'hidden'} animate="show">
                {members.map((m) => (
                  <motion.tr key={m.id} variants={itemVariants}>
                    <td>
                      <b>{m.display_name}</b>
                      {m.id === me?.person.id && <span className="muted small"> (you)</span>}
                    </td>
                    <td>
                      <code className="people-account muted" title={m.external_id}>
                        {m.external_id}
                      </code>
                    </td>
                    <td>
                      <Badge tone={m.role === 'admin' ? 'brand' : 'outline'}>{m.role === 'admin' ? 'Administrator' : 'Member'}</Badge>{' '}
                      {m.is_platform_admin && <Badge tone="info">Platform admin</Badge>}
                      {m.status === 'suspended' && <Badge tone="warn">Suspended</Badge>}
                    </td>
                    <td>{formatDate(m.since)}</td>
                    {canManage && (
                      <td className="row-actions">
                        {isLastAdmin(m) ? (
                          <span className="muted small">Last administrator</span>
                        ) : (
                          <>
                            <button
                              type="button"
                              className="btn ghost small"
                              onClick={() => askRole(m)}
                              aria-label={m.role === 'admin' ? `Make ${m.display_name} a member` : `Make ${m.display_name} an administrator`}
                            >
                              {m.role === 'admin' ? 'Make member' : 'Make admin'}
                            </button>
                            <button type="button" className="btn ghost small" onClick={() => askRemove(m)} aria-label={`Remove ${m.display_name}`}>
                              <Icon name="close" /> Remove
                            </button>
                          </>
                        )}
                      </td>
                    )}
                  </motion.tr>
                ))}
              </motion.tbody>
            </table>
          </div>
        )}
      </section>
      <AddMember open={adding} onClose={() => setAdding(false)} />
      <ReasonDialog request={request} onClose={() => setRequest(null)} />
    </div>
  );
}

function AddMember({ open, onClose }: { open: boolean; onClose: () => void }) {
  return open ? <AddMemberInner onClose={onClose} /> : null;
}

function AddMemberInner({ onClose }: { onClose: () => void }) {
  const id = useId();
  const { tenant } = useTenant();
  const { add } = usePeopleChanges();
  const toast = useToast();
  const [ext, setExt] = useState('');
  const [name, setName] = useState('');
  const [role, setRole] = useState<MembershipRole>('member');
  return (
    <FormDialog
      open
      wide
      onClose={onClose}
      title={`Add a person to ${tenant?.name ?? 'this tenant'}`}
      summary={
        <>
          <p>
            In local mode, give the person’s operating-system account: on Windows their SID, on Linux their user name or uid. Someone new to the gateway
            also needs a display name.
          </p>
          <p>
            A local core (modes 1 and 2) serves one person, the one it runs as: adding a colleague here does not let them sign in to it.
          </p>
        </>
      }
      confirmLabel="Add person"
      validate={() => (ext.trim() ? null : 'Give the person’s operating-system account.')}
      onSubmit={async (reason) => {
        const m = await add.mutateAsync({ external_id: ext.trim(), role, reason, ...(name.trim() ? { display_name: name.trim() } : {}) });
        toast({ tone: 'good', title: `Added ${m.display_name}`, detail: `As ${m.role === 'admin' ? 'an administrator' : 'a member'}.` });
      }}
    >
      <Field
        label="OS account"
        htmlFor={`${id}-ext`}
        hint={
          <>
            For example <code>S-1-5-21-1111111111-2222222222-3333333333-1001</code> on Windows, or <code>dana</code> on Linux.
          </>
        }
      >
        <input id={`${id}-ext`} className="input mono" value={ext} onChange={(e) => setExt(e.target.value)} autoComplete="off" spellCheck={false} />
      </Field>
      <Field label="Display name" htmlFor={`${id}-name`} hint="Needed only when the person is new to the gateway.">
        <input id={`${id}-name`} className="input" value={name} onChange={(e) => setName(e.target.value)} maxLength={128} />
      </Field>
      <Field label="Role" htmlFor={`${id}-role`}>
        <select id={`${id}-role`} className="input" value={role} onChange={(e) => setRole(e.target.value as MembershipRole)}>
          <option value="member">Member</option>
          <option value="admin">Administrator</option>
        </select>
      </Field>
    </FormDialog>
  );
}
