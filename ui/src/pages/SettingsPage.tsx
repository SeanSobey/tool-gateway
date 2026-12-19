import { motion } from 'motion/react';
import { useId, useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { useSession, useTenant } from '../api/ApiContext';
import { useMeChanges, useProfiles } from '../api/queries';
import type { PolicyOwner, TenantRole } from '../api/types';
import { Badge } from '../components/Badge';
import { Field, FormDialog } from '../components/FormDialog';
import { Icon } from '../components/Icon';
import { PageHeader } from '../components/Page';
import { useToast } from '../components/Toast';
import { formatDate, formatTime, relativeTime } from '../lib/format';
import { itemVariants, listVariants, reducedMotionNow, useReducedMotion } from '../lib/motion';
import './SettingsPage.css';

export function SettingsPage() {
  const { me, isPlatformAdmin } = useTenant();
  const reduce = useReducedMotion();
  if (!me) return null;
  const p = me.person;
  return (
    <div className="page">
      <PageHeader eyebrow="You" title="Settings" lead="Who the gateway takes you for, your tenants, and the defaults tg use stores for your commands." />
      <motion.div className="settings-grid" variants={listVariants(3, reduce)} initial={reducedMotionNow() ? false : 'hidden'} animate="show">
        <motion.section variants={itemVariants} className="panel who-card" aria-labelledby="who-h">
          <div className="who-avatar" aria-hidden="true">
            {p.display_name
              .split(' ')
              .map((w) => w[0])
              .join('')
              .slice(0, 2)}
          </div>
          <div className="who-text">
            <h2 id="who-h">{p.display_name}</h2>
            <code className="muted">{p.external_id}</code>
            <div className="detail-badges">
              {isPlatformAdmin && <Badge tone="info">Platform administrator</Badge>}
              <Badge tone={p.status === 'active' ? 'good' : 'warn'}>{p.status === 'active' ? 'Active' : 'Suspended'}</Badge>
            </div>
          </div>
        </motion.section>
        <motion.div variants={itemVariants}>
          <SessionPanel />
        </motion.div>
      </motion.div>
      <TenantsPanel />
      <DefaultProfilePanel />
    </div>
  );
}

function SessionPanel() {
  const { state, session } = useSession();
  const { me } = useTenant();
  const s = me?.session ?? null;
  return (
    <section className="panel pad session-panel" aria-labelledby="sess-h">
      <h2 id="sess-h">Session</h2>
      {s && (
        <p className="small">
          <code>{s.id}</code> <span className="muted">· {s.client_kind}{s.expires_at ? ` · ends ${relativeTime(s.expires_at)}` : ''}{s.revoked_at ? ' · revoked' : ''}</span>{' '}
          <Link to="/scopes">Scopes and sessions</Link>
        </p>
      )}
      {state.status === 'mock' ? (
        <p className="muted">Mock data: no gateway is connected, so there is no session. Changes stay in this browser tab.</p>
      ) : state.status === 'signed-in' ? (
        <>
          <p className="muted">
            Signed in through tg ui. The session is kept in this tab only and ends when the tab closes
            {state.expiresAt ? (
              <>
                , or at {formatTime(state.expiresAt)} ({relativeTime(state.expiresAt)})
              </>
            ) : null}
            .
          </p>
          <div>
            <button type="button" className="btn small" onClick={() => session.signOut()}>
              <Icon name="lock" /> Sign out
            </button>
          </div>
        </>
      ) : null}
    </section>
  );
}

function TenantsPanel() {
  const { me, setTenantId, tenantId } = useTenant();
  const { defaultTenant } = useMeChanges();
  const toast = useToast();
  const [choosing, setChoosing] = useState<TenantRole | null>(null);
  if (!me) return null;
  return (
    <section className="panel" aria-labelledby="ten-h">
      <div className="panel-head">
        <h2 id="ten-h">Your tenants</h2>
        <span className="muted small">Your default tenant is where your commands run when TG_TENANT is not set.</span>
      </div>
      {me.memberships.length === 0 ? (
        <p className="pad muted">You are not a member of any tenant.</p>
      ) : (
        <div className="tablewrap">
          <table className="data">
            <thead>
              <tr>
                <th scope="col">Tenant</th>
                <th scope="col">Kind</th>
                <th scope="col">Your role</th>
                <th scope="col">Since</th>
                <th scope="col"><span className="sr-only">Actions</span></th>
              </tr>
            </thead>
            <tbody>
              {me.memberships.map((m) => {
                const isDefault = me.default_tenant_id === m.tenant.id;
                return (
                  <tr key={m.tenant.id}>
                    <td>
                      <b>{m.tenant.name}</b> {isDefault && <Badge tone="brand">Default</Badge>}
                      {m.tenant.id === tenantId && <span className="muted small"> · shown now</span>}
                    </td>
                    <td>{m.tenant.kind}</td>
                    <td>{m.role === 'admin' ? 'Administrator' : 'Member'}</td>
                    <td>{formatDate(m.since)}</td>
                    <td className="row-actions">
                      {m.tenant.id !== tenantId && (
                        <button type="button" className="btn ghost small" onClick={() => setTenantId(m.tenant.id)}>
                          Show
                        </button>
                      )}
                      {!isDefault && (
                        <button type="button" className="btn small" onClick={() => setChoosing(m)} aria-label={`Make ${m.tenant.name} my default tenant`}>
                          Make default
                        </button>
                      )}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
      <FormDialog
        open={!!choosing}
        onClose={() => setChoosing(null)}
        title={choosing ? `Make ${choosing.tenant.name} your default tenant` : ''}
        summary="Your commands run there when TG_TENANT is not set, as after tg use. Your stored profile is cleared, because profiles belong to a tenant."
        confirmLabel="Make default"
        reason="optional"
        onSubmit={async (reason) => {
          const t = await defaultTenant.mutateAsync({ tenant: choosing!.tenant.id, ...(reason ? { reason } : {}) });
          toast({ tone: 'good', title: `${t.name} is your default tenant`, detail: 'Your commands run there when TG_TENANT is not set.' });
        }}
      />
    </section>
  );
}

function DefaultProfilePanel() {
  const id = useId();
  const { me } = useTenant();
  const { defaultProfile } = useMeChanges();
  const toast = useToast();
  const defaultTenantId = me?.default_tenant_id ?? null;
  const owner = useMemo<PolicyOwner | null>(() => (defaultTenantId ? { kind: 'tenant', tenantId: defaultTenantId } : null), [defaultTenantId]);
  const profiles = useProfiles(owner);
  const [open, setOpen] = useState(false);
  const [choice, setChoice] = useState('');
  const current = profiles.data?.find((p) => p.id === me?.default_profile_id);
  const defaultTenant = me?.memberships.find((m) => m.tenant.id === defaultTenantId)?.tenant;

  return (
    <section className="panel pad profile-panel" aria-labelledby={`${id}-h`}>
      <div className="profile-panel-head">
        <div>
          <h2 id={`${id}-h`}>Default profile</h2>
          <p className="muted small">
            Applies to your commands in your default tenant{defaultTenant ? ` (${defaultTenant.name})` : ''} when TG_PROFILE is not set, as after tg use
            --profile.
          </p>
        </div>
        <button
          type="button"
          className="btn small"
          disabled={!defaultTenantId}
          onClick={() => {
            setChoice(current?.id ?? '');
            setOpen(true);
          }}
        >
          Change
        </button>
      </div>
      <p className="profile-current">
        {!defaultTenantId ? (
          <span className="muted">Choose a default tenant first.</span>
        ) : current ? (
          <>
            <code>{current.name}</code> <span className="muted">{current.description}</span>
          </>
        ) : (
          <span className="muted">No profile: your commands are checked against the tenant’s and the platform’s policy only.</span>
        )}
      </p>
      <FormDialog
        open={open}
        onClose={() => setOpen(false)}
        title="Default profile"
        summary={`Stored for ${defaultTenant?.name ?? 'your default tenant'}.`}
        confirmLabel="Save"
        reason="optional"
        onSubmit={async (reason) => {
          const r = await defaultProfile.mutateAsync({ profile: choice, ...(reason ? { reason } : {}) });
          toast({ tone: 'good', title: r.default_profile ? `Default profile: ${r.default_profile.name}` : 'No default profile', detail: 'Applies when TG_PROFILE is not set.' });
        }}
      >
        <Field label="Profile" htmlFor={`${id}-p`} grow>
          <select id={`${id}-p`} className="input" value={choice} onChange={(e) => setChoice(e.target.value)}>
            <option value="">No profile</option>
            {(profiles.data ?? [])
              .filter((p) => p.status === 'active')
              .map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                  {p.tenant_id === null ? ' (platform)' : ''}
                </option>
              ))}
          </select>
        </Field>
      </FormDialog>
    </section>
  );
}
