import { motion } from 'motion/react';
import { reducedMotionNow } from '../lib/motion';
import { Presence } from '../lib/motion';
import { useId, useRef, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { useFocusTrap } from '../lib/a11y';
import { DUR, SPRING_PANEL } from '../lib/motion';
import { Icon } from './Icon';
import './Drawer.css';

interface DrawerProps {
  open: boolean;
  onClose: () => void;
  title: ReactNode;
  eyebrow?: string;
  children: ReactNode;
  footer?: ReactNode;
  width?: number;
}

/** A slide-over panel from the right edge. Modal: focus is trapped and Escape closes it. */
export function Drawer({ open, onClose, title, eyebrow, children, footer, width = 560 }: DrawerProps) {
  return createPortal(
    <Presence>
      {open && (
        <DrawerInner onClose={onClose} title={title} eyebrow={eyebrow} footer={footer} width={width}>
          {children}
        </DrawerInner>
      )}
    </Presence>,
    document.body,
  );
}

function DrawerInner({ onClose, title, eyebrow, children, footer, width }: Omit<DrawerProps, 'open'>) {
  const ref = useRef<HTMLDivElement>(null);
  const closeRef = useRef<HTMLButtonElement>(null);
  const titleId = useId();
  useFocusTrap(ref, true, onClose, closeRef);

  return (
    <div className="drawer-root">
      <motion.div
        className="drawer-scrim"
        onClick={onClose}
        initial={reducedMotionNow() ? false : { opacity: 0 }}
        animate={{ opacity: 1 }}
        exit={{ opacity: 0 }}
        transition={{ duration: DUR.base }}
        aria-hidden="true"
      />
      <motion.div
        ref={ref}
        className="drawer"
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        style={{ width: `min(${width}px, 100vw)` }}
        initial={reducedMotionNow() ? false : { x: '100%' }}
        animate={{ x: 0 }}
        exit={{ x: '100%', transition: { duration: DUR.base, ease: [0.4, 0, 1, 1] } }}
        transition={SPRING_PANEL}
      >
        <header className="drawer-head">
          <div className="drawer-title">
            {eyebrow && <div className="eyebrow">{eyebrow}</div>}
            <h2 id={titleId}>{title}</h2>
          </div>
          <button ref={closeRef} type="button" className="btn ghost small icon-btn" onClick={onClose} aria-label="Close panel">
            <Icon name="close" />
          </button>
        </header>
        <div className="drawer-body">{children}</div>
        {footer && <footer className="drawer-foot">{footer}</footer>}
      </motion.div>
    </div>
  );
}
