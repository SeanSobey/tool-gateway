import { motion } from 'motion/react';
import { reducedMotionNow } from '../lib/motion';
import { Presence } from '../lib/motion';
import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { DUR, EASE_OUT, SPRING_SNAPPY } from '../lib/motion';
import { Icon } from './Icon';
import './Toast.css';

interface ToastItem {
  id: number;
  tone: 'good' | 'crit';
  title: string;
  detail?: string;
}

const ToastContext = createContext<((t: Omit<ToastItem, 'id'>) => void) | null>(null);

const TOAST_MS = 5000;

/** Confirmations for writes. Announced politely; each closes itself after a few seconds. */
export function ToastProvider({ children }: { children: ReactNode }) {
  const [items, setItems] = useState<ToastItem[]>([]);
  const next = useRef(1);
  const timers = useRef(new Map<number, ReturnType<typeof setTimeout>>());

  const dismiss = useCallback((id: number) => {
    setItems((xs) => xs.filter((x) => x.id !== id));
    const t = timers.current.get(id);
    if (t) clearTimeout(t);
    timers.current.delete(id);
  }, []);

  const push = useCallback(
    (t: Omit<ToastItem, 'id'>) => {
      const id = next.current++;
      setItems((xs) => [...xs.slice(-2), { ...t, id }]);
      timers.current.set(
        id,
        setTimeout(() => dismiss(id), TOAST_MS),
      );
    },
    [dismiss],
  );

  useEffect(() => {
    const map = timers.current;
    return () => map.forEach((t) => clearTimeout(t));
  }, []);

  const value = useMemo(() => push, [push]);

  return (
    <ToastContext.Provider value={value}>
      {children}
      <div className="toasts" role="status" aria-live="polite">
        <Presence initial={false}>
          {items.map((t) => (
            <motion.div
              key={t.id}
              layout
              className={`toast ${t.tone}`}
              initial={reducedMotionNow() ? false : { opacity: 0, y: 16, scale: 0.98 }}
              animate={{ opacity: 1, y: 0, scale: 1 }}
              exit={{ opacity: 0, x: 24, transition: { duration: DUR.fast } }}
              transition={{ duration: DUR.base, ease: EASE_OUT }}
            >
              <motion.span
                className="toast-icon"
                initial={reducedMotionNow() ? false : { scale: 0.4, rotate: -30 }}
                animate={{ scale: 1, rotate: 0 }}
                transition={SPRING_SNAPPY}
                aria-hidden="true"
              >
                <Icon name={t.tone === 'good' ? 'check' : 'alert'} size={14} />
              </motion.span>
              <div className="toast-text">
                <b>{t.title}</b>
                {t.detail && <span>{t.detail}</span>}
              </div>
              <button type="button" className="btn ghost small icon-btn" onClick={() => dismiss(t.id)} aria-label="Dismiss message">
                <Icon name="close" size={14} />
              </button>
            </motion.div>
          ))}
        </Presence>
      </div>
    </ToastContext.Provider>
  );
}

export function useToast() {
  const v = useContext(ToastContext);
  if (!v) throw new Error('useToast must be used inside ToastProvider');
  return v;
}
