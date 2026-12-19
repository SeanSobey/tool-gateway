import { motion } from 'motion/react';
import { reducedMotionNow } from '../lib/motion';
import type { ReactNode } from 'react';
import { ApiError } from '../api/client';
import { errorMessage } from '../api/errors';
import { DUR, EASE_OUT } from '../lib/motion';
import { Icon } from './Icon';
import { Illustration, type IllustrationKind } from './Illustration';
import './StateView.css';

interface StateViewProps {
  kind: IllustrationKind;
  title: string;
  children?: ReactNode;
  action?: ReactNode;
  compact?: boolean;
  role?: 'alert' | 'status';
}

export function StateView({ kind, title, children, action, compact, role }: StateViewProps) {
  return (
    <motion.div
      className={`stateview ${compact ? 'compact' : ''}`}
      role={role}
      initial={reducedMotionNow() ? false : { opacity: 0, y: 6 }}
      animate={{ opacity: 1, y: 0 }}
      transition={{ duration: DUR.base, ease: EASE_OUT }}
    >
      <Illustration kind={kind} size={compact ? 96 : 132} />
      <div className="stateview-text">
        <h3>{title}</h3>
        {children && <div className="stateview-body">{children}</div>}
      </div>
      {action && <div className="stateview-action">{action}</div>}
    </motion.div>
  );
}

export function EmptyState(props: Omit<StateViewProps, 'kind'> & { kind?: IllustrationKind }) {
  return <StateView role="status" {...props} kind={props.kind ?? 'empty'} />;
}

/** Plain words for an error: the contract's stable codes are translated in api/errors.ts. */
export { errorMessage };

export function ErrorState({ error, onRetry, what, compact }: { error: unknown; onRetry?: () => void; what: string; compact?: boolean }) {
  const trace = error instanceof ApiError ? error.traceId : undefined;
  return (
    <StateView
      kind="error"
      role="alert"
      compact={compact}
      title={`Could not load ${what}`}
      action={
        onRetry && (
          <button type="button" className="btn small" onClick={onRetry}>
            <Icon name="refresh" /> Try again
          </button>
        )
      }
    >
      <p>{errorMessage(error)}</p>
      {trace && (
        <p className="muted">
          Trace id <code>{trace}</code>
        </p>
      )}
    </StateView>
  );
}
