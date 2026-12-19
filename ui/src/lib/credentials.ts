// Words for credential references (D52). The UI only shows what the core sends: a
// reference's provider, where it finds its secrets and the names of its variables. It never
// has a secret to show: the API never returns one.

import type { Connection, CredentialProvider, CredentialRef, Pack } from '../api/types';

/**
 * The CLI packs whose connections take a credential reference (D53): their
 * CLIs have no personal sign-in, so each pack declares credential variables (gcx: Grafana's
 * basic-auth login; rd: an API token). The contract's `Pack` does not say which packs declare
 * credential variables (a contract gap), so the UI keeps this list; every other CLI pack uses
 * the developer's own login and takes only `host`. The server stays the judge: it refuses a
 * missing reference (`credential_required`) and one that does not fit
 * (`credential_not_applicable`), and the form shows its reason. The SQL packs (sqlcmd, psql;
 * D99) take their SQL login from a reference too.
 */
export const CLI_PACKS_WITH_CREDENTIALS: readonly string[] = ['gcx', 'rd', 'sqlcmd', 'psql'];

/** Whether a pack's connections name a credential reference: every MCP pack, and gcx and rd. */
export function takesCredentialRef(pack: Pick<Pack, 'id' | 'adapter_kind'>): boolean {
  return pack.adapter_kind === 'mcp' || CLI_PACKS_WITH_CREDENTIALS.includes(pack.id);
}

export const PROVIDER_LABEL: Record<CredentialProvider, string> = {
  host: 'Host login',
  os_store: 'Windows Credential Manager',
  env_file: 'Env file',
  mounted: 'Mounted secret',
  secret_manager: 'Secret manager',
  volume_store: 'Container volume store',
};

/** One line on what a provider does, from api/openapi.yaml's CredentialRef. */
export const PROVIDER_HINT: Record<CredentialProvider, string> = {
  host: 'Holds nothing: the backend uses your own login on this computer.',
  os_store: 'One Windows Credential Manager entry per variable, named after the reference. Set each secret here.',
  env_file: 'Reads the variables from an env file you keep, when the server starts.',
  mounted: 'For Docker mode, not built yet.',
  secret_manager: 'For hosted mode, not built yet.',
  volume_store: 'Docker mode: one file per variable on the container\'s own volume. Set each secret here.',
};

/** A reference holds secrets of its own: every provider except `host`. */
export function holdsSecrets(r: Pick<CredentialRef, 'provider'>): boolean {
  return r.provider !== 'host';
}

/** The connections that name each reference (any status), from the tenant's connections. */
export function usersByReference(connections: Connection[]): Map<string, Connection[]> {
  const out = new Map<string, Connection[]>();
  for (const c of connections) {
    const list = out.get(c.credential_ref_id) ?? [];
    list.push(c);
    out.set(c.credential_ref_id, list);
  }
  return out;
}

/** "DEMO_API_KEY" or "DATAVIEW_PASSWORD, DATAVIEW_USERNAME"; "none" for host. */
export function variablesText(r: Pick<CredentialRef, 'variables'>): string {
  return r.variables.length ? r.variables.join(', ') : 'none';
}

/**
 * Variable names typed into a form, split on commas, spaces and line breaks. The core checks
 * them (`invalid_variables`); this only gives early, plain feedback on the contract's pattern.
 */
export function parseVariables(text: string): string[] {
  return text
    .split(/[\s,]+/)
    .map((v) => v.trim())
    .filter(Boolean);
}

const VARIABLE_RE = /^[A-Z_][A-Z0-9_]*$/;

export function variablesProblem(vars: string[]): string | null {
  if (vars.length === 0) return 'Name at least one variable, for example DEMO_API_KEY.';
  if (vars.length > 32) return 'A reference supplies at most 32 variables.';
  const bad = vars.find((v) => !VARIABLE_RE.test(v));
  if (bad) return `${bad} is not a variable name: capitals, digits and _, not starting with a digit.`;
  const dup = vars.find((v, i) => vars.indexOf(v) !== i);
  if (dup) return `${dup} is listed twice.`;
  return null;
}

/** A short name for a reference in a picker or a sentence. */
export function referenceLabel(r: CredentialRef): string {
  return `${r.id} · ${PROVIDER_LABEL[r.provider]}${r.variables.length ? ` · ${variablesText(r)}` : ''}`;
}
