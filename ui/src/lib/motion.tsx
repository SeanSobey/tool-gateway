// Motion tokens for `motion` (Framer Motion), mirroring the CSS tokens in
// styles/tokens.css, plus the reduced-motion plumbing.

import { AnimatePresence, MotionConfig, type Transition, type Variants } from 'motion/react';
import { useEffect, useRef, useState, type ComponentProps, type ReactNode } from 'react';

export const DUR = { instant: 0.08, fast: 0.15, base: 0.24, slow: 0.36 } as const;
export const EASE_OUT = [0.2, 0.8, 0.2, 1] as const;
export const EASE_IN_OUT = [0.65, 0, 0.35, 1] as const;
export const SPRING_PANEL: Transition = { type: 'spring', stiffness: 420, damping: 40, mass: 0.9 };
export const SPRING_SNAPPY: Transition = { type: 'spring', stiffness: 600, damping: 34 };

/** Total stagger budget for a list entrance, in seconds. */
export const STAGGER_BUDGET = 0.6;

export function staggerFor(count: number, perItem = 0.04): number {
  if (count <= 1) return 0;
  return Math.min(perItem, (STAGGER_BUDGET - DUR.base) / count);
}

const REDUCE_QUERY = '(prefers-reduced-motion: reduce)';

/**
 * The reduced-motion setting right now, for use in render. Entrance states use it as
 * `initial={reducedMotionNow() ? false : {...}}`, so with reduced motion an element is
 * rendered in its final state from the first paint instead of being moved there on the
 * next animation frame.
 */
export function reducedMotionNow(): boolean {
  return typeof window !== 'undefined' && !!window.matchMedia?.(REDUCE_QUERY).matches;
}

/**
 * Whether the person asked for reduced motion. Read from matchMedia directly and kept
 * live (motion's own hook caches the first answer for the whole page).
 */
export function useReducedMotion(): boolean {
  const [reduce, setReduce] = useState(() => typeof window !== 'undefined' && !!window.matchMedia?.(REDUCE_QUERY).matches);
  useEffect(() => {
    const mq = window.matchMedia?.(REDUCE_QUERY);
    if (!mq) return;
    setReduce(mq.matches);
    const on = () => setReduce(mq.matches);
    mq.addEventListener?.('change', on);
    return () => mq.removeEventListener?.('change', on);
  }, []);
  return reduce;
}

/**
 * AnimatePresence that steps aside under reduced motion, so leaving elements are
 * removed at once instead of after an (instant) exit animation on the next frame.
 */
export function Presence({ children, ...props }: ComponentProps<typeof AnimatePresence>) {
  const reduce = useReducedMotion();
  if (reduce) return <>{children}</>;
  return <AnimatePresence {...props}>{children}</AnimatePresence>;
}

/** Wraps the app: with reduced motion set, every motion animation is instant. */
export function MotionRoot({ children }: { children: ReactNode }) {
  const reduce = useReducedMotion();
  return (
    <MotionConfig
      reducedMotion={reduce ? 'always' : 'never'}
      transition={reduce ? { duration: 0 } : { duration: DUR.base, ease: EASE_OUT }}
    >
      {children}
    </MotionConfig>
  );
}

export function useMotionOK(): boolean {
  return !useReducedMotion();
}

export function listVariants(count: number, reduce: boolean): Variants {
  return {
    hidden: {},
    show: { transition: reduce ? {} : { staggerChildren: staggerFor(count), delayChildren: 0.02 } },
  };
}

export const itemVariants: Variants = {
  hidden: { opacity: 0, y: 6 },
  show: { opacity: 1, y: 0, transition: { duration: DUR.base, ease: EASE_OUT } },
};

/** Counts from the previous value to `target`. Reduced motion shows the target at once. */
export function useCountUp(target: number, duration = 700): number {
  const reduce = useReducedMotion();
  const [value, setValue] = useState(reduce ? target : 0);
  const shownRef = useRef(reduce ? target : 0);

  useEffect(() => {
    const show = (v: number) => {
      shownRef.current = v;
      setValue(v);
    };
    if (reduce || typeof requestAnimationFrame === 'undefined') {
      show(target);
      return;
    }
    const from = shownRef.current;
    if (from === target) {
      show(target);
      return;
    }
    let raf = 0;
    let start: number | null = null;
    const tick = (t: number) => {
      // Time from the first frame, so a backgrounded tab starts the count when shown.
      start ??= t;
      const p = Math.min(1, Math.max(0, (t - start) / duration));
      const eased = 1 - Math.pow(1 - p, 3);
      show(Math.round(from + (target - from) * eased));
      if (p < 1) raf = requestAnimationFrame(tick);
    };
    raf = requestAnimationFrame(tick);
    return () => cancelAnimationFrame(raf);
  }, [target, duration, reduce]);

  return value;
}

/** True while the document is visible. Timers use it to stop when the tab is hidden. */
export function usePageVisible(): boolean {
  const [visible, setVisible] = useState(() => typeof document === 'undefined' || document.visibilityState !== 'hidden');
  useEffect(() => {
    const on = () => setVisible(document.visibilityState !== 'hidden');
    document.addEventListener('visibilitychange', on);
    return () => document.removeEventListener('visibilitychange', on);
  }, []);
  return visible;
}
