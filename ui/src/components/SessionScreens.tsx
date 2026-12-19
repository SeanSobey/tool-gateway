import { motion } from 'motion/react';
import type { ReactNode } from 'react';
import { useClearCacheOnSignOut, useSession } from '../api/ApiContext';
import type { SignedOutReason } from '../api/session';
import { useBrand } from '../brand/BrandContext';
import { DUR, EASE_OUT, SPRING_SNAPPY, reducedMotionNow } from '../lib/motion';
import { Icon } from './Icon';
import './SessionScreens.css';

/**
 * Shows the app only while signed in (or on the mock). Signing in and signed out get
 * their own full-page screens, outside the shell, and the query cache is dropped on
 * sign-out so nothing of the old session stays on screen.
 */
export function SessionGate({ children }: { children: ReactNode }) {
  const { state } = useSession();
  useClearCacheOnSignOut(state);
  if (state.status === 'mock' || state.status === 'signed-in') return <>{children}</>;
  if (state.status === 'signing-in') return <SigningIn />;
  return <SignedOut reason={state.reason} />;
}

const WORDS: Record<SignedOutReason, { title: string; body: string }> = {
  no_session: {
    title: 'Open the admin application with tg ui',
    body: 'This page needs a sign-in from the gateway on this computer. Run tg ui in a terminal: it opens this page signed in.',
  },
  expired: {
    title: 'Your session has ended',
    body: 'Sessions are short-lived. Run tg ui in a terminal to open the admin application signed in again.',
  },
  invalid_code: {
    title: 'This sign-in link has already been used',
    body: 'Each link from tg ui works once and only for a short time. Run tg ui again for a new one.',
  },
  too_many_attempts: {
    title: 'Too many sign-in attempts',
    body: 'The gateway refuses sign-ins for a minute after too many failed ones. Wait a minute, then run tg ui again.',
  },
  refused: {
    title: 'The gateway refused the sign-in',
    body: 'The sign-in request was not accepted. Close other tabs of the admin application, then run tg ui again.',
  },
  unauthorized: {
    title: 'You are signed out',
    body: 'The gateway no longer accepts this session, for example because the core restarted. Run tg ui in a terminal to sign in again.',
  },
  signed_out: {
    title: 'You have signed out',
    body: 'Nothing of the session is kept in this tab. Run tg ui in a terminal to sign in again.',
  },
  unreachable: {
    title: 'The gateway did not answer',
    body: 'The sign-in could not be completed. Check that the core is running, then run tg ui again.',
  },
};

function SessionCard({ children, icon }: { children: ReactNode; icon: 'lock' | 'refresh' }) {
  const brand = useBrand();
  return (
    <main className="session-page">
      <motion.section
        className="session-card panel raised"
        initial={reducedMotionNow() ? false : { opacity: 0, y: 12, scale: 0.98 }}
        animate={{ opacity: 1, y: 0, scale: 1 }}
        transition={{ duration: DUR.slow, ease: EASE_OUT }}
      >
        <header className="session-brand">
          <img src={brand.logoUrl} alt={brand.logoAlt} className="session-logo" />
          <span className="session-brandname">
            <b>{brand.productName}</b>
            <span>Administration</span>
          </span>
        </header>
        <motion.span
          className={`session-icon ${icon === 'refresh' ? 'spin' : ''}`}
          aria-hidden="true"
          initial={reducedMotionNow() ? false : { scale: 0.5, rotate: -20 }}
          animate={{ scale: 1, rotate: 0 }}
          transition={SPRING_SNAPPY}
        >
          <Icon name={icon} size={22} />
        </motion.span>
        {children}
      </motion.section>
    </main>
  );
}

export function SigningIn() {
  return (
    <SessionCard icon="refresh">
      <div role="status" aria-live="polite" className="session-text">
        <h1>Signing you in…</h1>
        <p className="muted">Exchanging the one-time code from tg ui for a session.</p>
      </div>
    </SessionCard>
  );
}

export function SignedOut({ reason }: { reason: SignedOutReason }) {
  const w = WORDS[reason];
  return (
    <SessionCard icon="lock">
      <div className="session-text" role="alert">
        <h1>{w.title}</h1>
        <p className="muted">{w.body}</p>
      </div>
      <div className="session-cmd">
        <span className="eyebrow">In a terminal</span>
        <code>tg ui</code>
      </div>
    </SessionCard>
  );
}
