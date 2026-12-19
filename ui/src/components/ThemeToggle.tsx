import { motion } from 'motion/react';
import { reducedMotionNow } from '../lib/motion';
import { Presence } from '../lib/motion';
import { flushSync } from 'react-dom';
import { useTheme, type ThemeChoice } from '../lib/theme';
import { DUR, EASE_OUT, useReducedMotion } from '../lib/motion';
import { Icon, type IconName } from './Icon';

const ICON: Record<ThemeChoice, IconName> = { system: 'monitor', light: 'sun', dark: 'moon' };
const LABEL: Record<ThemeChoice, string> = { system: 'System', light: 'Light', dark: 'Dark' };
const NEXT: Record<ThemeChoice, ThemeChoice> = { system: 'light', light: 'dark', dark: 'system' };

type DocWithVT = Document & { startViewTransition?: (cb: () => void) => unknown };

/** Cycles System, Light, Dark. The page cross-fades where the browser supports it. */
export function ThemeToggle() {
  const { choice, resolved, setChoice } = useTheme();
  const reduce = useReducedMotion();
  const next = NEXT[choice];

  const onClick = () => {
    const doc = document as DocWithVT;
    if (!reduce && typeof doc.startViewTransition === 'function') {
      doc.startViewTransition(() => flushSync(() => setChoice(next)));
    } else {
      setChoice(next);
    }
  };

  return (
    <button
      type="button"
      className="btn small topbar-btn theme-btn"
      onClick={onClick}
      aria-label={`Theme: ${LABEL[choice]}${choice === 'system' ? ` (${resolved})` : ''}. Switch to ${LABEL[next]}.`}
      title={`Theme: ${LABEL[choice]}. Click for ${LABEL[next]}.`}
    >
      <span className="theme-icon" aria-hidden="true">
        {/* Not popLayout: it injects an inline <style>, which the core's CSP refuses. */}
        <Presence mode="wait" initial={false}>
          <motion.span
            key={choice}
            initial={reducedMotionNow() ? false : { opacity: 0, rotate: -90, scale: 0.6 }}
            animate={{ opacity: 1, rotate: 0, scale: 1 }}
            exit={{ opacity: 0, rotate: 90, scale: 0.6 }}
            transition={{ duration: DUR.base, ease: EASE_OUT }}
            style={{ display: 'inline-flex' }}
          >
            <Icon name={ICON[choice]} />
          </motion.span>
        </Presence>
      </span>
      <span className="topbar-btn-text">{LABEL[choice]}</span>
    </button>
  );
}
