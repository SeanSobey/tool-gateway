import { motion } from 'motion/react';
import { reducedMotionNow } from '../lib/motion';
import { Presence } from '../lib/motion';
import { useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { NavLink, useLocation } from 'react-router-dom';
import { useQueryClient } from '@tanstack/react-query';
import { useMockControls, useTenant } from '../api/ApiContext';
import { useBrand } from '../brand/BrandContext';
import { useFocusTrap } from '../lib/a11y';
import { DUR, EASE_OUT, SPRING_PANEL } from '../lib/motion';
import { SECTION_LABEL, visibleNav, type NavArea } from '../nav';
import { CommandPalette } from './CommandPalette';
import { Icon } from './Icon';
import { ThemeToggle } from './ThemeToggle';
import './AppShell.css';

export function AppShell({ children }: { children: ReactNode }) {
  const brand = useBrand();
  const [paletteOpen, setPaletteOpen] = useState(false);
  const [navOpen, setNavOpen] = useState(false);
  const location = useLocation();

  useEffect(() => setNavOpen(false), [location.pathname]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault();
        setPaletteOpen((o) => !o);
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, []);

  return (
    <div className="shell">
      <a className="skip" href="#main" onClick={(e) => { e.preventDefault(); document.getElementById('main')?.focus(); }}>
        Skip to content
      </a>
      <header className="topbar">
        <div className="topbar-in">
          <button
            type="button"
            className="btn small topbar-btn nav-toggle"
            aria-label="Open navigation"
            aria-expanded={navOpen}
            onClick={() => setNavOpen(true)}
          >
            <Icon name="menu" />
          </button>
          <NavLink to="/" className="logo" aria-label={`${brand.productName}, dashboard`}>
            <img src={brand.logoUrl} alt={brand.logoAlt} className="brand-logo" />
            <span className="brandname">
              <b>{brand.productName}</b>
              <span>Administration</span>
            </span>
          </NavLink>
          <MockMarker />
          <div className="spacer" />
          <button type="button" className="btn small topbar-btn palette-btn" onClick={() => setPaletteOpen(true)} aria-keyshortcuts="Control+K">
            <Icon name="search" />
            <span className="topbar-btn-text">Go to…</span>
            <kbd className="kbd topbar-kbd">Ctrl K</kbd>
          </button>
          <TenantSwitcher />
          <ThemeToggle />
        </div>
      </header>

      <div className="layout">
        <aside className="sidenav" aria-label="Main">
          <NavList />
        </aside>
        <Presence>{navOpen && <MobileNav onClose={() => setNavOpen(false)} />}</Presence>
        <main id="main" className="main" tabIndex={-1}>
          {children}
        </main>
      </div>
      <CommandPalette open={paletteOpen} onClose={() => setPaletteOpen(false)} />
    </div>
  );
}

function NavList() {
  const sections = ['operate', 'govern', 'platform'] as const;
  const { isPlatformAdmin } = useTenant();
  const areas = visibleNav(isPlatformAdmin);
  return (
    <nav aria-label="Areas">
      {sections.map((s) => (
        <div className="nav-section" key={s}>
          <div className="eyebrow nav-eyebrow" id={`nav-${s}`}>
            {SECTION_LABEL[s]}
          </div>
          <ul aria-labelledby={`nav-${s}`}>
            {areas.filter((n) => n.section === s).map((n) => (
              <NavItem key={n.path} area={n} />
            ))}
          </ul>
        </div>
      ))}
    </nav>
  );
}

function NavItem({ area }: { area: NavArea }) {
  return (
    <li>
      <NavLink to={area.path} end={area.path === '/'} className={({ isActive }) => `nav-link ${isActive ? 'active' : ''}`}>
        {({ isActive }) => (
          <>
            {isActive && <motion.span layoutId="nav-active" className="nav-active" transition={SPRING_PANEL} />}
            <Icon name={area.icon} />
            <span className="nav-label">{area.label}</span>
            {!area.built && <span className="nav-soon">Soon</span>}
          </>
        )}
      </NavLink>
    </li>
  );
}

function MobileNav({ onClose }: { onClose: () => void }) {
  const brand = useBrand();
  const ref = useRef<HTMLDivElement>(null);
  useFocusTrap(ref, true, onClose);
  return (
    <div className="mnav-root">
      <motion.div
        className="mnav-scrim"
        aria-hidden="true"
        onClick={onClose}
        initial={reducedMotionNow() ? false : { opacity: 0 }}
        animate={{ opacity: 1 }}
        exit={{ opacity: 0 }}
        transition={{ duration: DUR.fast }}
      />
      <motion.div
        ref={ref}
        className="mnav"
        role="dialog"
        aria-modal="true"
        aria-label="Navigation"
        initial={reducedMotionNow() ? false : { x: '-100%' }}
        animate={{ x: 0 }}
        exit={{ x: '-100%', transition: { duration: DUR.base, ease: EASE_OUT } }}
        transition={SPRING_PANEL}
      >
        <div className="mnav-head">
          <b>{brand.shortName}</b>
          <button type="button" className="btn ghost small icon-btn" onClick={onClose} aria-label="Close navigation">
            <Icon name="close" />
          </button>
        </div>
        <NavList />
      </motion.div>
    </div>
  );
}

/**
 * The tenant the screens work in: the person's memberships, plus every other tenant for
 * a platform administrator. It sets the tenant in each API path; the person's default
 * tenant (what `tg use` stores) is changed in Settings.
 */
function TenantSwitcher() {
  const { options, tenantId, setTenantId, isLoading, role, isPlatformAdmin, me } = useTenant();
  const id = useId();
  const roleText = isPlatformAdmin ? 'Platform admin' : role === 'admin' ? 'Tenant admin' : role === 'member' ? 'Member' : null;
  return (
    <div className="tenant">
      <label htmlFor={id} className="tenant-label">
        Tenant
      </label>
      <select
        id={id}
        className="input tenant-select"
        value={tenantId ?? ''}
        disabled={isLoading || options.length === 0}
        onChange={(e) => setTenantId(e.target.value)}
      >
        {isLoading && <option value="">Loading…</option>}
        {options.map((o) => (
          <option key={o.tenant.id} value={o.tenant.id}>
            {o.tenant.name} ({o.tenant.kind}){o.role === null ? ' · not a member' : ''}
            {me?.default_tenant_id === o.tenant.id ? ' · default' : ''}
          </option>
        ))}
      </select>
      {roleText && (
        <span className="role-chip" title="Your role here. The gateway checks it on every request.">
          {roleText}
        </span>
      )}
    </div>
  );
}

/** Says plainly that the data is fabricated; also holds the preview control to simulate errors. */
function MockMarker() {
  const mock = useMockControls();
  const qc = useQueryClient();
  const [open, setOpen] = useState(false);
  const [failing, setFailing] = useState(mock?.failureMode === 'all');
  const popId = useId();
  const wrapRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!open) return;
    const onDown = (e: MouseEvent) => {
      if (!wrapRef.current?.contains(e.target as Node)) setOpen(false);
    };
    const onKey = (e: KeyboardEvent) => e.key === 'Escape' && setOpen(false);
    document.addEventListener('mousedown', onDown);
    document.addEventListener('keydown', onKey);
    return () => {
      document.removeEventListener('mousedown', onDown);
      document.removeEventListener('keydown', onKey);
    };
  }, [open]);

  if (!mock) return null;
  return (
    <div className="mock-wrap" ref={wrapRef}>
      <button
        type="button"
        className={`mock-marker ${failing ? 'failing' : ''}`}
        aria-expanded={open}
        aria-controls={popId}
        onClick={() => setOpen((o) => !o)}
      >
        Mock data{failing ? ': errors on' : ''}
      </button>
      <Presence>
        {open && (
          <motion.div
            id={popId}
            className="mock-pop panel raised"
            initial={reducedMotionNow() ? false : { opacity: 0, y: -6 }}
            animate={{ opacity: 1, y: 0 }}
            exit={{ opacity: 0, y: -4 }}
            transition={{ duration: DUR.fast }}
          >
            <p>
              Everything on these screens is fabricated and kept in this browser tab. Changes are lost when the page
              reloads. The gateway core is not connected.
            </p>
            <label className="check">
              <input
                type="checkbox"
                checked={failing}
                onChange={(e) => {
                  setFailing(e.target.checked);
                  mock.simulateFailure(e.target.checked ? 'all' : null);
                  void qc.invalidateQueries();
                }}
              />
              Simulate API errors (every request fails)
            </label>
          </motion.div>
        )}
      </Presence>
    </div>
  );
}
