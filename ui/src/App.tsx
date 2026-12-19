import { motion } from 'motion/react';
import type { ReactNode } from 'react';
import { reducedMotionNow } from './lib/motion';
import { Navigate, useLocation, useRoutes, type RouteObject } from 'react-router-dom';
import { useTenant } from './api/ApiContext';
import { AppShell } from './components/AppShell';
import { EmptyState, ErrorState } from './components/StateView';
import { SkeletonCards } from './components/Skeleton';
import { DUR, EASE_OUT } from './lib/motion';
import { NAV } from './nav';
import { AuditPage } from './pages/audit/AuditPage';
import { CatalogPage } from './pages/catalog/CatalogPage';
import { DashboardPage } from './pages/DashboardPage';
import { EnvironmentsPage } from './pages/EnvironmentsPage';
import { ExecutionsPage } from './pages/executions/ExecutionsPage';
import { ConnectPage } from './pages/connect/ConnectPage';
import { CredentialsPage } from './pages/CredentialsPage';
import { IntegrationsPage } from './pages/IntegrationsPage';
import { NotBuiltPage } from './pages/NotBuiltPage';
import { PeoplePage } from './pages/PeoplePage';
import { PoliciesPage } from './pages/policies/PoliciesPage';
import { ProfilesPage } from './pages/ProfilesPage';
import { ScopesPage } from './pages/scopes/ScopesPage';
import { SettingsPage } from './pages/SettingsPage';
import { ToolStorePage } from './pages/tools/ToolStorePage';

const routes: RouteObject[] = [
  { path: '/', element: <DashboardPage /> },
  { path: '/catalog', element: <CatalogPage /> },
  { path: '/executions', element: <ExecutionsPage /> },
  { path: '/integrations', element: <IntegrationsPage /> },
  { path: '/connect', element: <ConnectPage /> },
  { path: '/credentials', element: <CredentialsPage /> },
  { path: '/policies', element: <PoliciesPage /> },
  { path: '/whitelists', element: <Navigate to="/policies?section=whitelist" replace /> },
  { path: '/profiles', element: <ProfilesPage /> },
  { path: '/scopes', element: <ScopesPage /> },
  { path: '/people', element: <PeoplePage /> },
  { path: '/audit', element: <AuditPage /> },
  { path: '/environments', element: <EnvironmentsPage /> },
  { path: '/tools', element: <ToolStorePage /> },
  { path: '/settings', element: <SettingsPage /> },
  ...NAV.filter((n) => !n.built).map((n) => ({ path: n.path, element: <NotBuiltPage area={n} /> })),
  { path: '*', element: <Navigate to="/" replace /> },
];

/**
 * Routes inside the shell. A page enters with a short fade and rise; the old page is
 * removed at once, so a route change never waits for an exit animation.
 */
export function App() {
  const location = useLocation();
  const element = useRoutes(routes, location);
  return (
    <AppShell>
      <motion.div
        key={location.pathname}
        initial={reducedMotionNow() ? false : { opacity: 0, y: 8 }}
        animate={{ opacity: 1, y: 0 }}
        transition={{ duration: DUR.base, ease: EASE_OUT }}
      >
        <WhoGate>{element}</WhoGate>
      </motion.div>
    </AppShell>
  );
}

/** The screens need to know who the person is and which tenant they work in. */
function WhoGate({ children }: { children: ReactNode }) {
  const { me, tenant, isLoading, error, refetch } = useTenant();
  if (isLoading) return <SkeletonCards count={4} label="Loading who you are" />;
  if (error || !me) {
    return (
      <div className="panel">
        <ErrorState error={error} what="who you are" onRetry={refetch} />
      </div>
    );
  }
  if (!tenant) {
    return (
      <div className="panel">
        <EmptyState title="You are not a member of any tenant">
          Ask a tenant administrator to add you with your login name ({me.person.external_id}), then reload this page.
        </EmptyState>
      </div>
    );
  }
  return <>{children}</>;
}
