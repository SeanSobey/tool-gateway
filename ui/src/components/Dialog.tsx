import { motion } from 'motion/react';
import { reducedMotionNow } from '../lib/motion';
import { Presence } from '../lib/motion';
import { useId, useRef, type ReactNode, type RefObject } from 'react';
import { createPortal } from 'react-dom';
import { useFocusTrap } from '../lib/a11y';
import { DUR, EASE_OUT } from '../lib/motion';
import './Dialog.css';

interface DialogProps {
  open: boolean;
  onClose: () => void;
  title: string;
  children: ReactNode;
  initialFocus?: RefObject<HTMLElement | null>;
  labelledBy?: string;
  /** A wider dialog for forms with several fields. */
  wide?: boolean;
}

/** Centred modal dialog that scales in from slightly smaller. */
export function Dialog({ open, onClose, title, children, initialFocus, wide }: DialogProps) {
  return createPortal(
    <Presence>
      {open && (
        <DialogInner onClose={onClose} title={title} initialFocus={initialFocus} wide={wide}>
          {children}
        </DialogInner>
      )}
    </Presence>,
    document.body,
  );
}

function DialogInner({ onClose, title, children, initialFocus, wide }: Omit<DialogProps, 'open'>) {
  const ref = useRef<HTMLDivElement>(null);
  const id = useId();
  useFocusTrap(ref, true, onClose, initialFocus);
  return (
    <div className="dialog-root">
      <motion.div
        className="dialog-scrim"
        aria-hidden="true"
        onClick={onClose}
        initial={reducedMotionNow() ? false : { opacity: 0 }}
        animate={{ opacity: 1 }}
        exit={{ opacity: 0 }}
        transition={{ duration: DUR.fast }}
      />
      <motion.div
        ref={ref}
        role="dialog"
        aria-modal="true"
        aria-labelledby={id}
        className={`dialog ${wide ? 'wide' : ''}`}
        initial={reducedMotionNow() ? false : { opacity: 0, scale: 0.96, y: 8 }}
        animate={{ opacity: 1, scale: 1, y: 0 }}
        exit={{ opacity: 0, scale: 0.97, y: 4 }}
        transition={{ duration: DUR.base, ease: EASE_OUT }}
      >
        <h2 id={id} className="dialog-title">
          {title}
        </h2>
        {children}
      </motion.div>
    </div>
  );
}
