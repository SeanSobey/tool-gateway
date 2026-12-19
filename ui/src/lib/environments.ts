// Environments (D81 to D83): one platform-wide list. Each has an id that never changes and a
// label people see, which may change. Everything stored names the id; the screens show the
// label. Pickers offer the active environments in position order and send the id; displays of
// a stored reference show its label, with a "retired" mark for a retired environment.

import type { Environment, EnvironmentRef } from '../api/types';

/** The environments a picker offers: active ones, in position order. */
export function pickable(envs: readonly Environment[] | undefined): Environment[] {
  return (envs ?? []).filter((e) => e.status === 'active').sort((a, b) => a.position - b.position);
}

/**
 * The environment a person named in a link or a field: an active one by its id, else by its
 * label with case ignored, as the core finds `--env`.
 */
export function findEnvironment(envs: readonly Environment[] | undefined, ref: string | null | undefined): Environment | undefined {
  const r = (ref ?? '').trim();
  if (!r) return undefined;
  const active = pickable(envs);
  return active.find((e) => e.id === r) ?? active.find((e) => e.label.toLowerCase() === r.toLowerCase());
}

/** What a display shows for a stored environment: the view's reference, else the list's row, else the id. */
export interface EnvShown {
  id: string;
  label: string;
  retired: boolean;
  production: boolean;
}

export function envShown(
  ref: EnvironmentRef | null | undefined,
  id: string | null | undefined,
  all: readonly Environment[] | undefined,
): EnvShown | null {
  const envId = ref?.id ?? id ?? null;
  if (!envId) return null;
  const row = (all ?? []).find((e) => e.id === envId);
  return {
    id: envId,
    label: ref?.label ?? row?.label ?? envId,
    retired: (ref?.status ?? row?.status) === 'retired',
    production: row?.is_production === true,
  };
}

/** The label as plain text, " (retired)" after a retired one's; null for none. */
export function envText(shown: EnvShown | null): string | null {
  if (!shown) return null;
  return shown.retired ? `${shown.label} (retired)` : shown.label;
}
