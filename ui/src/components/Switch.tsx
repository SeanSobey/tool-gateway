import { motion } from 'motion/react';
import { forwardRef } from 'react';
import { SPRING_SNAPPY } from '../lib/motion';
import './Switch.css';

interface SwitchProps {
  checked: boolean;
  onChange: (next: boolean) => void;
  label: string;
  /** Visible "On"/"Off" beside the switch. */
  showText?: boolean;
  /**
   * The change is not allowed. The switch stays focusable (aria-disabled) so its reason,
   * given through `describedBy`, can still be reached; clicking calls `onBlocked`.
   */
  blocked?: boolean;
  onBlocked?: () => void;
  busy?: boolean;
  describedBy?: string;
  tabIndex?: number;
}

/** An on/off switch. The thumb slides with a spring; the state is also given as text. */
export const Switch = forwardRef<HTMLButtonElement, SwitchProps>(function Switch(
  { checked, onChange, label, showText = true, blocked, onBlocked, busy, describedBy, tabIndex },
  ref,
) {
  return (
    <span className="switch-wrap">
      <button
        ref={ref}
        type="button"
        role="switch"
        aria-checked={checked}
        aria-label={label}
        aria-describedby={describedBy}
        aria-disabled={blocked || busy || undefined}
        aria-busy={busy || undefined}
        tabIndex={tabIndex}
        className={`switch ${checked ? 'on' : ''} ${busy ? 'busy' : ''} ${blocked ? 'blocked' : ''}`}
        onClick={(e) => {
          e.stopPropagation();
          if (busy) return;
          if (blocked) onBlocked?.();
          else onChange(!checked);
        }}
        onKeyDown={(e) => {
          if (e.key === 'Enter' || e.key === ' ') e.stopPropagation();
        }}
      >
        <span className="switch-track" aria-hidden="true">
          <motion.span className="switch-thumb" layout transition={SPRING_SNAPPY} />
        </span>
      </button>
      {showText && (
        <span className={`switch-text ${checked ? 'on' : ''}`} aria-hidden="true">
          {checked ? 'On' : 'Off'}
        </span>
      )}
    </span>
  );
});
