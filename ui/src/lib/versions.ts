// Backend versions as people see them. The same version text can be installed twice,
// on the host and in the tool store, so a version is never shown or offered by its text
// alone: its origin always goes with it, and forms send its id.

import type { AdapterKind, BackendVersion } from '../api/types';

/** Where a version comes from: the tool store, or the machine (a CLI on it, or an MCP server installed by hand). */
export function originLabel(origin: BackendVersion['origin'], adapter: AdapterKind): string {
  if (origin === 'store') return 'tool store';
  return adapter === 'mcp' ? 'host install' : 'host CLI';
}

/** The version and its origin, for lists and choices: `1.118.2 (tool store)`. */
export function versionLabel(b: Pick<BackendVersion, 'version' | 'origin'>, adapter: AdapterKind): string {
  return `${b.version} (${originLabel(b.origin, adapter)})`;
}

/** The status in words, as a connection's pin shows it. */
export const VERSION_STATUS_LABEL: Record<BackendVersion['status'], string> = {
  installed: 'installed',
  declared: 'not installed',
  failed: 'failed',
  retired: 'retired',
};
