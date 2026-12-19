import type { ReactNode } from 'react';
import { useEnvironments } from '../api/queries';
import type { EnvironmentRef } from '../api/types';
import { envShown, envText } from '../lib/environments';
import { Badge } from './Badge';

/**
 * A stored environment as the screens show it (D83): its label, with a "Retired" badge for a
 * retired one. The view's `environment` reference comes first; without one the id is looked up
 * in the environment list (which holds retired ones too). `badge` shows the label as a badge,
 * red for a production environment.
 */
export function EnvName({
  env,
  id,
  badge,
  none = null,
  suffix,
}: {
  env?: EnvironmentRef | null;
  id?: string | null;
  badge?: boolean;
  none?: ReactNode;
  suffix?: string;
}) {
  const all = useEnvironments();
  const shown = envShown(env, id, all.data);
  if (!shown) return <>{none}</>;
  const label = suffix ? `${shown.label}${suffix}` : shown.label;
  return (
    <span className="env-name" title={shown.id}>
      {badge ? <Badge tone={shown.production && !shown.retired ? 'crit' : 'outline'}>{label}</Badge> : label}
      {shown.retired && (
        <>
          {' '}
          <Badge tone="neutral" title={`${shown.label} (${shown.id}) is retired: kept for history, never used again`}>
            Retired
          </Badge>
        </>
      )}
    </span>
  );
}

/** The same as text, for places that take a string (" (retired)" after a retired one's). */
export function useEnvText() {
  const all = useEnvironments();
  return (env: EnvironmentRef | null | undefined, id: string | null | undefined) => envText(envShown(env, id, all.data));
}
