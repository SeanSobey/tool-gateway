// Small illustrations built from simple shapes, coloured from tokens. Decorative.
// One element per drawing has a slow idle float; it stops under reduced motion.
import './Illustration.css';

export type IllustrationKind = 'empty' | 'error' | 'build' | 'search' | 'quiet';

export function Illustration({ kind, size = 132 }: { kind: IllustrationKind; size?: number }) {
  return (
    <svg className="illus" width={size} height={size * 0.75} viewBox="0 0 160 120" aria-hidden="true" focusable="false">
      <ellipse cx="80" cy="108" rx="54" ry="6" className="illus-shadow" />
      {kind === 'empty' && (
        <>
          <rect x="34" y="34" width="76" height="56" rx="8" className="illus-card back" />
          <rect x="46" y="24" width="76" height="56" rx="8" className="illus-card" />
          <rect x="56" y="38" width="40" height="6" rx="3" className="illus-line" />
          <rect x="56" y="50" width="56" height="6" rx="3" className="illus-line soft" />
          <rect x="56" y="62" width="30" height="6" rx="3" className="illus-line soft" />
          <circle cx="122" cy="26" r="9" className="illus-accent float" />
        </>
      )}
      {kind === 'search' && (
        <>
          <rect x="30" y="30" width="80" height="60" rx="8" className="illus-card back" />
          <rect x="42" y="44" width="44" height="6" rx="3" className="illus-line soft" />
          <rect x="42" y="56" width="30" height="6" rx="3" className="illus-line soft" />
          <g className="float">
            <circle cx="104" cy="58" r="18" className="illus-ring" />
            <path d="M117 71 L132 86" className="illus-stroke" />
          </g>
        </>
      )}
      {kind === 'error' && (
        <>
          <rect x="22" y="50" width="44" height="26" rx="6" className="illus-card" />
          <rect x="66" y="58" width="12" height="4" rx="2" className="illus-line" />
          <rect x="66" y="66" width="12" height="4" rx="2" className="illus-line" />
          <g className="float">
            <rect x="94" y="48" width="44" height="30" rx="6" className="illus-card back" />
            <rect x="86" y="58" width="8" height="10" rx="2" className="illus-line soft" />
          </g>
          <path d="M80 36 l4 8 -6 2 4 8" className="illus-stroke accent" />
        </>
      )}
      {kind === 'build' && (
        <>
          <rect x="28" y="70" width="34" height="30" rx="4" className="illus-card" />
          <rect x="64" y="56" width="34" height="44" rx="4" className="illus-card back" />
          <rect x="100" y="80" width="32" height="20" rx="4" className="illus-card" />
          <path d="M46 70 V22 H122 M46 32 L60 22" className="illus-stroke" />
          <g className="float">
            <path d="M112 22 V36" className="illus-stroke" />
            <rect x="104" y="36" width="16" height="12" rx="2" className="illus-accent" />
          </g>
        </>
      )}
      {kind === 'quiet' && (
        <>
          <rect x="30" y="40" width="100" height="50" rx="10" className="illus-card" />
          <path d="M40 72 H60 L66 60 L74 80 L80 66 H120" className="illus-stroke accent" />
          <circle cx="124" cy="34" r="6" className="illus-accent float" />
        </>
      )}
    </svg>
  );
}
