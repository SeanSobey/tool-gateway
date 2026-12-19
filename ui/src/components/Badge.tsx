import { motion } from 'motion/react';
import { reducedMotionNow } from '../lib/motion';
import type { ReactNode } from 'react';
import type { Decision, ExecutionStatus, HealthStatus, Operation, ReviewState, Risk } from '../api/types';
import {
  DECISION_LABEL,
  DECISION_TONE,
  HEALTH_LABEL,
  HEALTH_TONE,
  OPERATION_LABEL,
  OPERATION_TONE,
  REVIEW_LABEL,
  REVIEW_TONE,
  RISK_LABEL,
  RISK_TONE,
  STATUS_LABEL,
  STATUS_TONE,
  type Tone,
} from '../lib/format';
import { DUR, EASE_OUT } from '../lib/motion';
import './Badge.css';

export function Badge({ tone, children, dot, title }: { tone: Tone; children: ReactNode; dot?: boolean; title?: string }) {
  return (
    <span className={`badge ${tone}`} title={title}>
      {dot && <span className="dot" aria-hidden="true" />}
      {children}
    </span>
  );
}

export const RiskBadge = ({ risk }: { risk: Risk }) => <Badge tone={RISK_TONE[risk]}>{RISK_LABEL[risk]}</Badge>;
export const OperationBadge = ({ op }: { op: Operation }) => <Badge tone={OPERATION_TONE[op]}>{OPERATION_LABEL[op]}</Badge>;
/** A whitelist entry's access (D146): read, or write (the entries that let a write command reach a target). */
export const AccessBadge = ({ access }: { access: 'read' | 'write' }) => (
  <Badge tone={access === 'write' ? 'warn' : 'neutral'}>{access === 'write' ? 'Write' : 'Read'}</Badge>
);
export const ReviewBadge = ({ state }: { state: ReviewState }) => (
  <Badge tone={REVIEW_TONE[state]} dot={state === 'new' || state === 'changed'}>
    {REVIEW_LABEL[state]}
  </Badge>
);
export const StatusBadge = ({ status }: { status: ExecutionStatus }) => <Badge tone={STATUS_TONE[status]}>{STATUS_LABEL[status]}</Badge>;

/** Decision badges enter with a small scale so a changed decision is noticed. */
export function DecisionBadge({ decision }: { decision: Decision }) {
  return (
    <motion.span
      className={`badge ${DECISION_TONE[decision]}`}
      initial={reducedMotionNow() ? false : { opacity: 0, scale: 0.85 }}
      animate={{ opacity: 1, scale: 1 }}
      transition={{ duration: DUR.fast, ease: EASE_OUT }}
    >
      {DECISION_LABEL[decision]}
    </motion.span>
  );
}

/** Health with a soft pulse ring on live states (healthy). The pulse is CSS and stops under reduced motion. */
export function HealthBadge({ status }: { status: HealthStatus }) {
  return (
    <span className={`badge ${HEALTH_TONE[status]} health`}>
      <span className={`health-dot ${status === 'healthy' ? 'live' : ''}`} aria-hidden="true" />
      {HEALTH_LABEL[status]}
    </span>
  );
}
