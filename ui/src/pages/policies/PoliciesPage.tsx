import { motion } from 'motion/react';
import { useId, useMemo } from 'react';
import { useSearchParams } from 'react-router-dom';
import { useTenant } from '../../api/ApiContext';
import type { PolicyOwner } from '../../api/types';
import { PageHeader } from '../../components/Page';
import { DUR, EASE_OUT } from '../../lib/motion';
import { PolicyView } from './PolicyView';
import { usePolicyContext } from './shared';
import { Simulator } from './Simulator';
import { VersionHistory } from './VersionHistory';
import './Policies.css';

type View = 'current' | 'history' | 'simulator';
const VIEWS: { v: View; label: string }[] = [
  { v: 'current', label: 'Rules and whitelist' },
  { v: 'history', label: 'Version history' },
  { v: 'simulator', label: 'Simulator' },
];

export function PoliciesPage() {
  const { tenant, tenantId, can, isPlatformAdmin } = useTenant();
  const [params, setParams] = useSearchParams();
  const id = useId();
  const view = (VIEWS.find((x) => x.v === params.get('view'))?.v ?? 'current') as View;
  const platform = isPlatformAdmin && params.get('owner') === 'platform';
  const owner = useMemo<PolicyOwner>(() => (platform ? { kind: 'platform' } : { kind: 'tenant', tenantId: tenantId ?? '' }), [platform, tenantId]);
  const ctx = usePolicyContext(owner);
  const canEdit = platform ? isPlatformAdmin : can('tenant-admin');

  const set = (patch: Record<string, string | null>) =>
    setParams((p) => {
      const n = new URLSearchParams(p);
      for (const [k, v] of Object.entries(patch)) {
        if (v === null) n.delete(k);
        else n.set(k, v);
      }
      return n;
    });

  return (
    <div className="page">
      <PageHeader
        eyebrow={platform ? 'Platform' : (tenant?.name ?? 'Tenant')}
        title="Policies and simulator"
        lead="A request runs only when the platform's policy, the tenant's and the chosen profile's all allow it, and its target is on the whitelists. Every change is a new version with a reason; rollback makes an earlier one current again."
      />

      <div className="policy-bar">
        {isPlatformAdmin && view !== 'simulator' && (
          <fieldset className="field">
            <legend className="label">Policy of</legend>
            <div className="seg">
              {[
                { v: 'tenant', label: tenant?.name ?? 'This tenant' },
                { v: 'platform', label: 'The platform' },
              ].map((o) => {
                const on = (o.v === 'platform') === platform;
                return (
                  <button key={o.v} type="button" aria-pressed={on} onClick={() => set({ owner: o.v === 'platform' ? 'platform' : null })}>
                    {on && <motion.span layoutId={`${id}-owner`} className="seg-fill" transition={{ duration: DUR.base, ease: EASE_OUT }} />}
                    {o.label}
                  </button>
                );
              })}
            </div>
          </fieldset>
        )}
        <nav className="tabs" aria-label="Policy views">
          {VIEWS.map((x) => (
            <button
              key={x.v}
              type="button"
              className={`tab ${view === x.v ? 'on' : ''}`}
              aria-current={view === x.v ? 'page' : undefined}
              onClick={() => set({ view: x.v === 'current' ? null : x.v, section: null })}
            >
              {x.label}
              {view === x.v && <motion.span layoutId={`${id}-tab`} className="tab-line" transition={{ duration: DUR.base, ease: EASE_OUT }} />}
            </button>
          ))}
        </nav>
      </div>

      {!canEdit && view !== 'simulator' && (
        <div className="notice info" role="note">
          You can read this policy. {platform ? 'Only platform administrators change it.' : 'Only administrators of this tenant change it.'}
        </div>
      )}

      {view === 'current' && <PolicyView key={platform ? 'p' : tenantId} owner={owner} ctx={ctx} canEdit={canEdit} focusWhitelist={params.get('section') === 'whitelist'} />}
      {view === 'history' && <VersionHistory key={platform ? 'p' : tenantId} owner={owner} ctx={ctx} canEdit={canEdit} />}
      {view === 'simulator' && <Simulator key={tenantId} ctx={ctx} />}
    </div>
  );
}
