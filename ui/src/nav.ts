import type { IconName } from './components/Icon';

export interface NavArea {
  path: string;
  label: string;
  icon: IconName;
  built: boolean;
  /** For areas not built yet: what the page will do, two or three lines. */
  plans?: string[];
  section: 'operate' | 'govern' | 'platform';
  /** Shown to platform administrators only (the operations behind it are x-tg-rule platform-admin). */
  platformAdmin?: boolean;
}

/** The areas this person may see. */
export function visibleNav(isPlatformAdmin: boolean): NavArea[] {
  return NAV.filter((n) => !n.platformAdmin || isPlatformAdmin);
}

// Every area of the admin UI, in the order an administrator uses them.
// Whitelists are part of each policy version, so they live on the policies screen
// (`/whitelists` opens it at the whitelist).
export const NAV: NavArea[] = [
  { path: '/', label: 'Dashboard', icon: 'dashboard', built: true, section: 'operate' },
  { path: '/catalog', label: 'Tool catalog', icon: 'catalog', built: true, section: 'operate' },
  { path: '/executions', label: 'Execution history', icon: 'history', built: true, section: 'operate' },
  { path: '/integrations', label: 'Integrations and connections', icon: 'plug', built: true, section: 'operate' },
  // (D71): the guided set-up of one integration in one environment, as tg connect.
  { path: '/connect', label: 'Add connection', icon: 'bolt', built: true, section: 'operate' },
  // An MCP connection's credential reference; beside the connections that use them.
  { path: '/credentials', label: 'Credential references', icon: 'key', built: true, section: 'operate' },
  { path: '/policies', label: 'Policies and simulator', icon: 'policy', built: true, section: 'govern' },
  { path: '/profiles', label: 'Profiles', icon: 'list', built: true, section: 'govern' },
  { path: '/scopes', label: 'Scopes and sessions', icon: 'key', built: true, section: 'govern' },
  {
    path: '/approvals',
    label: 'Approvals',
    icon: 'approval',
    built: false,
    section: 'govern',
    plans: [
      'Review requests that policy sends to approval, with the exact redacted arguments, and approve or reject them.',
      'Arrives after the MVP, together with write operations.',
    ],
  },
  { path: '/people', label: 'People', icon: 'users', built: true, section: 'platform' },
  { path: '/audit', label: 'Audit log', icon: 'audit', built: true, section: 'platform' },
  // The lock file's versions and their sync. Platform administrators only.
  // D81 to D83: the platform's environments. Platform administrators only.
  { path: '/environments', label: 'Environments', icon: 'monitor', built: true, section: 'platform', platformAdmin: true },
  { path: '/tools', label: 'Tool store', icon: 'database', built: true, section: 'platform', platformAdmin: true },
  { path: '/settings', label: 'Settings', icon: 'settings', built: true, section: 'platform' },
];

export const SECTION_LABEL: Record<NavArea['section'], string> = {
  operate: 'Operate',
  govern: 'Govern',
  platform: 'Platform',
};
