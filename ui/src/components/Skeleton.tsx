import type { CSSProperties, ReactNode } from 'react';

export function Skeleton({ width = '100%', height = 12, style }: { width?: number | string; height?: number; style?: CSSProperties }) {
  return <span className="skel" style={{ width, height, ...style }} aria-hidden="true" />;
}

/** A labelled loading region: screen readers hear the label, sighted users see shimmer. */
export function Loading({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div role="status" aria-live="polite" aria-busy="true">
      <span className="sr-only">{label}</span>
      {children}
    </div>
  );
}

export function SkeletonRows({ rows = 6, cols = 5, label = 'Loading' }: { rows?: number; cols?: number; label?: string }) {
  return (
    <Loading label={label}>
      <div style={{ display: 'grid', gap: 12, padding: 16 }}>
        {Array.from({ length: rows }, (_, r) => (
          <div key={r} style={{ display: 'grid', gridTemplateColumns: `repeat(${cols}, minmax(0, 1fr))`, gap: 14 }}>
            {Array.from({ length: cols }, (_, c) => (
              <Skeleton key={c} width={`${55 + ((r * 7 + c * 13) % 40)}%`} />
            ))}
          </div>
        ))}
      </div>
    </Loading>
  );
}

export function SkeletonCards({ count = 4, height = 96, label = 'Loading' }: { count?: number; height?: number; label?: string }) {
  return (
    <Loading label={label}>
      <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(180px, 1fr))', gap: 14 }}>
        {Array.from({ length: count }, (_, i) => (
          <div key={i} className="panel pad" style={{ display: 'grid', gap: 10, minHeight: height }}>
            <Skeleton width="45%" height={10} />
            <Skeleton width="60%" height={22} />
            <Skeleton width="80%" height={10} />
          </div>
        ))}
      </div>
    </Loading>
  );
}
