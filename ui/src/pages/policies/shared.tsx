import { useMemo } from 'react';
import { useTenant } from '../../api/ApiContext';
import { useCatalog, useEnvironments, useIntegrations, usePeople, useProfiles } from '../../api/queries';
import type { Pack, PolicyOwner, Profile } from '../../api/types';
import { envShown, envText, pickable } from '../../lib/environments';
import { commandPatternMatches, validateCommandPattern, type SubjectNames } from '../../lib/policy';
import { formatExample, kindFormats, namesNoneExamples, secondaryKinds } from '../../lib/targets';

/**
 * What the policy forms and tables need to show names instead of ids: packs and their
 * target kinds, environments, the owner's profiles, the tenant's members and tenants.
 */
export function usePolicyContext(owner: PolicyOwner) {
  const { tenants, tenantId } = useTenant();
  const integrations = useIntegrations();
  const envs = useEnvironments();
  const catalog = useCatalog();
  const people = usePeople();
  // The owner's own profiles (a tenant's list also has the platform's, after its own).
  const profilesQ = useProfiles(owner);
  const tenantProfilesQ = useProfiles(tenantId ? { kind: 'tenant', tenantId } : null);

  return useMemo(() => {
    const packs: Pack[] = (integrations.data ?? []).map((i) => i.pack);
    // Pickers: the active environments in position order (D83); they send the id.
    const environments = pickable(envs.data);
    const ownerId = owner.kind === 'platform' ? null : owner.tenantId;
    const ownProfiles: Profile[] = (profilesQ.data ?? []).filter((p) => p.tenant_id === ownerId);
    const allProfiles = new Map<string, Profile>();
    for (const p of [...(profilesQ.data ?? []), ...(tenantProfilesQ.data ?? [])]) allProfiles.set(p.id, p);
    const members = people.data ?? [];
    const names: SubjectNames = {
      tenant: (id) => tenants.find((t) => t.id === id)?.name,
      profile: (id) => allProfiles.get(id)?.name,
      person: (id) => members.find((m) => m.id === id)?.display_name,
    };
    /** A stored environment id as text: its label, " (retired)" after a retired one's. */
    const envName = (id: string | null) => envText(envShown(null, id, envs.data));
    const commandsOf = (packId: string) => (catalog.data ?? []).filter((c) => c.pack_id === packId).map((c) => c.path);
    /** The catalog commands a valid pattern covers in a pack (not removed ones). */
    const covered = (packId: string, pattern: string) =>
      validateCommandPattern(pattern)
        ? []
        : (catalog.data ?? []).filter((c) => c.pack_id === packId && c.review_state !== 'removed' && commandPatternMatches(pattern, c.path));
    // Which kinds are a project or space inside another (D56), from the catalog: the contract
    // has no list of a pack's kinds with their parents.
    const secondary = secondaryKinds(catalog.data ?? []);
    /** The kind a secondary kind sits inside (`site`), or null for a primary kind. */
    const parentKindOf = (packId: string, kind: string) => secondary.get(packId)?.get(kind) ?? null;
    /** Whether a pack has any kind inside another (twg), so its entries show their level. */
    const hasSecondary = (packId: string) => secondary.has(packId);
    /** What names no project or space of a pack (from the catalog), for the `*` rule's text. */
    const namesNone = (packId: string, kind: string) => namesNoneExamples(catalog.data, packId, kind);
    /**
     * An example value of a kind, from the formats the catalog gives it (a channel id for an
     * m365 channel, a GUID for its team), else `fallback`; for the forms' hints.
     */
    const exampleOf = (packId: string, kind: string, fallback: string) => formatExample(kindFormats(catalog.data, packId, kind), fallback);
    return { packs, environments, ownProfiles, allProfiles, members, tenants, names, envName, commandsOf, covered, parentKindOf, hasSecondary, namesNone, exampleOf };
  }, [integrations.data, envs.data, catalog.data, people.data, profilesQ.data, tenantProfilesQ.data, tenants, owner]);
}

export type PolicyContext = ReturnType<typeof usePolicyContext>;
