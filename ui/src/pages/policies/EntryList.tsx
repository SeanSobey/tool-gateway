import type { ReactNode } from 'react';
import type { WhitelistEntry } from '../../api/types';
import { AccessBadge } from '../../components/Badge';
import { nestBySite } from '../../lib/targets';

/**
 * A read-only list of whitelist entries with project and space entries (D56) indented under
 * their site. Entries are nested per subject and environment, so a profile's project never
 * hangs from the tenant's site.
 */
export function NestedEntryList({ entries, meta }: { entries: WhitelistEntry[]; meta: (w: WhitelistEntry) => ReactNode }) {
  const groups = new Map<string, WhitelistEntry[]>();
  for (const w of entries) {
    const k = `${w.subject_kind}:${w.subject_id ?? ''}:${w.environment_id ?? ''}`;
    groups.set(k, [...(groups.get(k) ?? []), w]);
  }
  const rows = [...groups.entries()].flatMap(([k, g]) => nestBySite(g).map((row) => ({ k, row })));
  return (
    <ul className="plain-list">
      {rows.map(({ k, row }) => (
        <li key={`${k} ${row.entry?.id ?? `${row.pack_id} ${row.target}`}`}>
          {row.entry ? (
            <>
              <code>{row.entry.pattern}</code> <AccessBadge access={row.entry.access} />{' '}
              <span className="muted small">{meta(row.entry)}</span>
            </>
          ) : (
            <>
              <code>{row.target}</code> <span className="muted small">not listed itself</span>
            </>
          )}
          {row.blocks.length > 0 && (
            <ul className="plain-list" aria-label={`Inside ${row.target}`}>
              {row.blocks.flatMap((b) => b.entries).map((w) => (
                <li key={w.id}>
                  <code>{w.pattern}</code> <AccessBadge access={w.access} /> <span className="muted small">{meta(w)}</span>
                </li>
              ))}
            </ul>
          )}
        </li>
      ))}
    </ul>
  );
}
