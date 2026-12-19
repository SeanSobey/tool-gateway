import { motion } from 'motion/react';
import { useId, useMemo, useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { useTenant } from '../api/ApiContext';
import { useProfile, useProfileChanges, useProfiles } from '../api/queries';
import type { PolicyOwner, Profile } from '../api/types';
import { Badge } from '../components/Badge';
import { Drawer } from '../components/Drawer';
import { Field, FormDialog, ReasonDialog, type ReasonRequest } from '../components/FormDialog';
import { Icon } from '../components/Icon';
import { PageHeader } from '../components/Page';
import { SkeletonCards, SkeletonRows } from '../components/Skeleton';
import { EmptyState, ErrorState } from '../components/StateView';
import { useToast } from '../components/Toast';
import { formatDate, packLabel } from '../lib/format';
import { itemVariants, listVariants, reducedMotionNow, useReducedMotion } from '../lib/motion';
import { describeSubject } from '../lib/policy';
import { entryKindText } from '../lib/targets';
import { NestedEntryList } from './policies/EntryList';
import { usePolicyContext } from './policies/shared';
import { EnvName } from '../components/EnvName';
import './ProfilesPage.css';

const NAME_RE = /^[a-z0-9][a-z0-9._-]{0,63}$/;

export function ProfilesPage() {
  const { tenant, tenantId, can, isPlatformAdmin } = useTenant();
  const owner = useMemo<PolicyOwner>(() => ({ kind: 'tenant', tenantId: tenantId ?? '' }), [tenantId]);
  const q = useProfiles(owner);
  const changes = useProfileChanges();
  const toast = useToast();
  const reduce = useReducedMotion();
  const [params, setParams] = useSearchParams();
  const openId = params.get('profile');
  const [creating, setCreating] = useState(false);
  const [request, setRequest] = useState<ReasonRequest | null>(null);
  const profiles = q.data ?? [];
  const opened = profiles.find((p) => p.id === openId) ?? null;
  const canManage = (p: Profile) => (p.tenant_id === null ? isPlatformAdmin : can('tenant-admin'));

  const open = (p: Profile) => setParams((x) => {
    const n = new URLSearchParams(x);
    n.set('profile', p.id);
    return n;
  });
  const close = () => setParams((x) => {
    const n = new URLSearchParams(x);
    n.delete('profile');
    return n;
  });

  const askDisable = (p: Profile) =>
    setRequest({
      title: `Disable profile ${p.name}`,
      summary: (
        <>
          <p>
            Requests that choose {p.name} are refused from now on{p.tenant_id === null ? ', in every tenant' : ''}. A profile is never deleted;
            its rules stay in the policy versions.
          </p>
        </>
      ),
      confirmLabel: 'Disable profile',
      danger: true,
      submit: async (reason) => {
        await changes.disable.mutateAsync({ owner: p.tenant_id === null ? { kind: 'platform' } : owner, id: p.id, reason });
        toast({ tone: 'good', title: `Disabled ${p.name}`, detail: 'Requests that choose it are refused.' });
      },
    });

  return (
    <div className="page">
      <PageHeader
        eyebrow={tenant?.name ?? 'Tenant'}
        title="Profiles"
        lead="A profile is a named set of allowed commands and targets, such as bug-analysis. Its rules and whitelist are part of its owner's policy; a request that chooses it must be allowed by the profile as well as by the tenant and the platform."
        actions={
          (can('tenant-admin') || isPlatformAdmin) && (
            <button type="button" className="btn primary" onClick={() => setCreating(true)}>
              <Icon name="list" /> New profile
            </button>
          )
        }
      />

      <section className="panel" aria-labelledby="prof-h">
        <div className="panel-head">
          <h2 id="prof-h">Profiles this tenant may use</h2>
          <span className="muted small">Its own first, then the platform’s. Choose one with TG_PROFILE, or store it in Settings.</span>
        </div>
        {q.isLoading ? (
          <SkeletonCards count={3} height={110} label="Loading profiles" />
        ) : q.error ? (
          <ErrorState error={q.error} what="profiles" onRetry={() => void q.refetch()} />
        ) : profiles.length === 0 ? (
          <EmptyState title="No profiles yet">A profile narrows what an agent may do for one kind of work. Create one to begin.</EmptyState>
        ) : (
          <motion.ul className="prof-list" variants={listVariants(profiles.length, reduce)} initial={reducedMotionNow() ? false : 'hidden'} animate="show">
            {profiles.map((p) => (
              <motion.li key={p.id} variants={itemVariants} className={`prof-card ${p.status}`}>
                <button type="button" className="prof-open" onClick={() => open(p)} aria-label={`Show profile ${p.name}`}>
                  <span className="prof-name">
                    <code>{p.name}</code>
                  </span>
                  <span className="prof-desc muted">{p.description || 'No description.'}</span>
                </button>
                <div className="prof-meta">
                  <Badge tone={p.tenant_id === null ? 'info' : 'outline'}>{p.tenant_id === null ? 'Platform' : 'This tenant'}</Badge>
                  <Badge tone={p.status === 'active' ? 'good' : 'neutral'}>{p.status === 'active' ? 'Active' : 'Disabled'}</Badge>
                  <span className="muted small">since {formatDate(p.created_at)}</span>
                  {canManage(p) && p.status === 'active' && (
                    <button type="button" className="btn ghost small" onClick={() => askDisable(p)} aria-label={`Disable profile ${p.name}`}>
                      Disable
                    </button>
                  )}
                </div>
              </motion.li>
            ))}
          </motion.ul>
        )}
      </section>

      <ScopesLink />

      <Drawer open={!!opened} onClose={close} eyebrow="Profile" title={opened ? <code className="title-code">{opened.name}</code> : ''} width={600}>
        {opened && <ProfileDetail profile={opened} />}
      </Drawer>
      <CreateProfile open={creating} onClose={() => setCreating(false)} />
      <ReasonDialog request={request} onClose={() => setRequest(null)} />
    </div>
  );
}

function ProfileDetail({ profile }: { profile: Profile }) {
  const { tenantId } = useTenant();
  const owner = useMemo<PolicyOwner>(() => ({ kind: 'tenant', tenantId: tenantId ?? '' }), [tenantId]);
  const q = useProfile(owner, profile.id);
  const ctx = usePolicyContext(owner);
  if (q.isLoading) return <SkeletonRows rows={5} cols={3} label="Loading the profile" />;
  if (q.error || !q.data) return <ErrorState error={q.error} what="this profile" onRetry={() => void q.refetch()} compact />;
  const p = q.data;
  return (
    <>
      <p>{p.description || <span className="muted">No description.</span>}</p>
      <dl className="kv">
        <dt>Owner</dt>
        <dd>{p.tenant_id === null ? 'The platform: any tenant may choose it' : 'This tenant'}</dd>
        <dt>Status</dt>
        <dd>{p.status === 'active' ? 'Active' : 'Disabled: requests that choose it are refused'}</dd>
        <dt>Created</dt>
        <dd>{formatDate(p.created_at)}</dd>
      </dl>
      {p.rules === null ? (
        <div className="notice info">
          <Icon name="lock" />
          <span>Its rules and whitelist are part of the platform policy, which only platform administrators can read.</span>
        </div>
      ) : (
        <>
          <section aria-label="Rules">
            <h3 className="detail-h">Rules ({p.rules.length})</h3>
            {p.rules.length === 0 ? (
              <p className="muted">
                No rules yet, so it allows nothing. Add rules with subject “profile {p.name}” on the{' '}
                {p.tenant_id === null ? 'platform' : 'tenant'} policy.
              </p>
            ) : (
              <ul className="plain-list">
                {p.rules.map((r) => (
                  <li key={r.id}>
                    <Badge tone={r.effect === 'allow' ? 'good' : 'crit'}>{r.effect}</Badge> <code>{r.pack_id} {r.command_pattern}</code>
                    {r.environment_id ? (
                      <span className="muted small">
                        {' · '}
                        <EnvName env={r.environment} id={r.environment_id} suffix=" only" />
                      </span>
                    ) : null}
                  </li>
                ))}
              </ul>
            )}
          </section>
          <section aria-label="Whitelist">
            <h3 className="detail-h">Whitelist ({p.whitelist?.length ?? 0})</h3>
            {(p.whitelist ?? []).length === 0 ? (
              <p className="muted">No entries: commands with a target reach nothing through this profile.</p>
            ) : (
              <NestedEntryList
                entries={p.whitelist ?? []}
                meta={(w) => (
                  <>
                    {entryKindText(w)} · {packLabel(w.pack_id)} · {describeSubject(w, ctx.names)}
                    {w.environment_id ? (
                      <>
                        {' · '}
                        <EnvName env={w.environment} id={w.environment_id} suffix=" only" />
                      </>
                    ) : null}
                  </>
                )}
              />
            )}
          </section>
        </>
      )}
    </>
  );
}

function CreateProfile({ open, onClose }: { open: boolean; onClose: () => void }) {
  return open ? <CreateProfileInner onClose={onClose} /> : null;
}

function CreateProfileInner({ onClose }: { onClose: () => void }) {
  const id = useId();
  const { tenantId, tenant, can, isPlatformAdmin } = useTenant();
  const changes = useProfileChanges();
  const toast = useToast();
  const [name, setName] = useState('');
  const [description, setDescription] = useState('');
  const [ownerKind, setOwnerKind] = useState<'tenant' | 'platform'>(can('tenant-admin') ? 'tenant' : 'platform');
  const nameError = name && !NAME_RE.test(name) ? 'Lower-case letters, digits, dots, dashes and underscores; start with a letter or digit.' : null;

  return (
    <FormDialog
      open
      wide
      onClose={onClose}
      title="New profile"
      summary="A new profile allows nothing until rules with subject “profile” are added to its owner's policy."
      confirmLabel="Create profile"
      validate={() => (!name ? 'Give the profile a name.' : nameError)}
      onSubmit={async (reason) => {
        const owner: PolicyOwner = ownerKind === 'platform' ? { kind: 'platform' } : { kind: 'tenant', tenantId: tenantId! };
        const p = await changes.create.mutateAsync({ owner, body: { name, reason, ...(description ? { description } : {}) } });
        toast({ tone: 'good', title: `Created ${p.name}`, detail: 'Add rules for it on the policies screen.' });
      }}
    >
      <Field label="Name" htmlFor={`${id}-name`} error={nameError} hint="For example bug-analysis.">
        <input id={`${id}-name`} className="input mono" value={name} onChange={(e) => setName(e.target.value)} autoComplete="off" spellCheck={false} />
      </Field>
      {isPlatformAdmin && (
        <Field label="Owner" htmlFor={`${id}-owner`} hint="A platform profile can be chosen in every tenant.">
          <select id={`${id}-owner`} className="input" value={ownerKind} onChange={(e) => setOwnerKind(e.target.value as 'tenant' | 'platform')}>
            {can('tenant-admin') && <option value="tenant">{tenant?.name ?? 'This tenant'}</option>}
            <option value="platform">The platform</option>
          </select>
        </Field>
      )}
      <Field label="Description" htmlFor={`${id}-desc`} grow hint="One line: what kind of work it is for. Up to 500 characters.">
        <input id={`${id}-desc`} className="input" value={description} maxLength={500} onChange={(e) => setDescription(e.target.value)} />
      </Field>
    </FormDialog>
  );
}

/** Scopes narrow a session for a subagent; they have their own screen. */
function ScopesLink() {
  return (
    <section className="panel scopes-link" aria-labelledby="scopes-h">
      <div className="scopes-text">
        <h2 id="scopes-h">Narrower still: scopes</h2>
        <p className="muted">
          A profile shapes a whole session. To give one subagent fewer commands, targets or calls than your session has, create a scope.
        </p>
      </div>
      <Link to="/scopes" className="btn small">
        <Icon name="key" /> Scopes and sessions
      </Link>
    </section>
  );
}
