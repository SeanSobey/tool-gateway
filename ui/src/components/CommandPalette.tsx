import { motion } from 'motion/react';
import { reducedMotionNow } from '../lib/motion';
import { Presence } from '../lib/motion';
import { useEffect, useId, useMemo, useRef, useState, type KeyboardEvent } from 'react';
import { createPortal } from 'react-dom';
import { useNavigate } from 'react-router-dom';
import { useTenant } from '../api/ApiContext';
import { useCatalog } from '../api/queries';
import { useFocusTrap } from '../lib/a11y';
import { packLabel } from '../lib/format';
import { DUR, EASE_OUT } from '../lib/motion';
import { visibleNav } from '../nav';
import { Icon, type IconName } from './Icon';
import './CommandPalette.css';

interface PaletteItem {
  id: string;
  group: 'Screens' | 'Integrations' | 'Commands';
  label: string;
  hint: string;
  icon: IconName;
  to: string;
  keywords: string;
}

const MAX_PER_GROUP = 7;

export function CommandPalette({ open, onClose }: { open: boolean; onClose: () => void }) {
  return createPortal(<Presence>{open && <PaletteInner onClose={onClose} />}</Presence>, document.body);
}

function PaletteInner({ onClose }: { onClose: () => void }) {
  const navigate = useNavigate();
  const catalog = useCatalog();
  const { isPlatformAdmin } = useTenant();
  const [query, setQuery] = useState('');
  const [active, setActive] = useState(0);
  const ref = useRef<HTMLDivElement>(null);
  const inputRef = useRef<HTMLInputElement>(null);
  const listId = useId();
  useFocusTrap(ref, true, onClose, inputRef);

  const all = useMemo<PaletteItem[]>(() => {
    const screens: PaletteItem[] = visibleNav(isPlatformAdmin).map((n) => ({
      id: `nav:${n.path}`,
      group: 'Screens',
      label: n.label,
      hint: n.built ? 'Screen' : 'Screen, not built yet',
      icon: n.icon,
      to: n.path,
      keywords: n.label.toLowerCase(),
    }));
    const cmds = catalog.data ?? [];
    const packIds = [...new Set(cmds.map((c) => c.pack_id))];
    const integrations: PaletteItem[] = packIds.map((p) => ({
      id: `pack:${p}`,
      group: 'Integrations',
      label: packLabel(p),
      hint: `${p} · connections and versions`,
      icon: 'plug',
      to: `/integrations?pack=${encodeURIComponent(p)}`,
      keywords: `${p} ${packLabel(p)}`.toLowerCase(),
    }));
    const commands: PaletteItem[] = cmds.map((c) => ({
      id: `cmd:${c.id}`,
      group: 'Commands',
      label: `${c.pack_id} ${c.path}`,
      hint: c.description,
      icon: 'command',
      to: `/catalog?command=${encodeURIComponent(c.id)}`,
      keywords: `${c.pack_id} ${c.path} ${packLabel(c.pack_id)} ${c.description}`.toLowerCase(),
    }));
    return [...screens, ...integrations, ...commands];
  }, [catalog.data, isPlatformAdmin]);

  const results = useMemo(() => {
    const words = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
    const matched = all.filter((i) => words.every((w) => i.keywords.includes(w)));
    const out: PaletteItem[] = [];
    for (const g of ['Screens', 'Integrations', 'Commands'] as const) {
      out.push(...matched.filter((i) => i.group === g).slice(0, words.length ? MAX_PER_GROUP : g === 'Commands' ? 4 : MAX_PER_GROUP));
    }
    return out;
  }, [all, query]);

  useEffect(() => setActive(0), [query]);

  const go = (item: PaletteItem | undefined) => {
    if (!item) return;
    onClose();
    navigate(item.to);
  };

  const onKeyDown = (e: KeyboardEvent) => {
    if (e.key === 'ArrowDown') {
      e.preventDefault();
      setActive((a) => Math.min(results.length - 1, a + 1));
    } else if (e.key === 'ArrowUp') {
      e.preventDefault();
      setActive((a) => Math.max(0, a - 1));
    } else if (e.key === 'Enter') {
      e.preventDefault();
      go(results[active]);
    }
  };

  useEffect(() => {
    document.getElementById(`${listId}-${active}`)?.scrollIntoView({ block: 'nearest' });
  }, [active, listId]);

  let lastGroup = '';
  return (
    <div className="palette-root">
      <motion.div
        className="palette-scrim"
        aria-hidden="true"
        onClick={onClose}
        initial={reducedMotionNow() ? false : { opacity: 0 }}
        animate={{ opacity: 1 }}
        exit={{ opacity: 0 }}
        transition={{ duration: DUR.fast }}
      />
      <motion.div
        ref={ref}
        className="palette"
        role="dialog"
        aria-modal="true"
        aria-label="Go to a screen, integration or command"
        initial={reducedMotionNow() ? false : { opacity: 0, y: -12, scale: 0.98 }}
        animate={{ opacity: 1, y: 0, scale: 1 }}
        exit={{ opacity: 0, y: -8, scale: 0.98, transition: { duration: DUR.fast } }}
        transition={{ duration: DUR.base, ease: EASE_OUT }}
      >
        <div className="palette-search">
          <Icon name="search" size={18} />
          <input
            ref={inputRef}
            className="palette-input"
            role="combobox"
            aria-expanded="true"
            aria-controls={listId}
            aria-activedescendant={results[active] ? `${listId}-${active}` : undefined}
            aria-autocomplete="list"
            aria-label="Search screens, integrations and commands"
            placeholder="Go to… (try “mr list” or “paperback”)"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={onKeyDown}
          />
          <kbd className="kbd">Esc</kbd>
        </div>
        <ul id={listId} role="listbox" className="palette-list" aria-label="Results">
          {results.length === 0 && (
            <li className="palette-empty" role="presentation">
              Nothing matches “{query}”.
            </li>
          )}
          <Presence initial={false}>
            {results.map((item, i) => {
              const header = item.group !== lastGroup ? item.group : null;
              lastGroup = item.group;
              return (
                <motion.li
                  key={item.id}
                  layout="position"
                  role="presentation"
                  initial={reducedMotionNow() ? false : { opacity: 0 }}
                  animate={{ opacity: 1 }}
                  exit={{ opacity: 0 }}
                  transition={{ duration: DUR.fast }}
                >
                  {header && (
                    <div className="palette-group" aria-hidden="true">
                      {header}
                    </div>
                  )}
                  <div
                    id={`${listId}-${i}`}
                    role="option"
                    aria-selected={i === active}
                    className={`palette-item ${i === active ? 'active' : ''}`}
                    onMouseMove={() => setActive(i)}
                    onClick={() => go(item)}
                  >
                    {i === active && <motion.span layoutId="palette-active" className="palette-active" transition={{ duration: DUR.fast }} />}
                    <span className="palette-icon">
                      <Icon name={item.icon} />
                    </span>
                    <span className="palette-label">
                      <span className={item.group === 'Commands' ? 'mono-text' : ''}>{item.label}</span>
                      <span className="palette-hint">{item.hint}</span>
                    </span>
                    <span className="sr-only">{item.group}</span>
                    {i === active && <Icon name="arrowRight" className="palette-go" />}
                  </div>
                </motion.li>
              );
            })}
          </Presence>
        </ul>
        <div className="palette-foot" aria-hidden="true">
          <span>
            <kbd className="kbd">↑</kbd> <kbd className="kbd">↓</kbd> move
          </span>
          <span>
            <kbd className="kbd">Enter</kbd> open
          </span>
        </div>
      </motion.div>
    </div>
  );
}
