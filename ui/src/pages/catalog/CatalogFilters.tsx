import { motion } from 'motion/react';
import { reducedMotionNow } from '../../lib/motion';
import { Presence } from '../../lib/motion';
import { useId } from 'react';
import type { Operation, ReviewState, Risk } from '../../api/types';
import { Icon } from '../../components/Icon';
import { EMPTY_FILTERS, isFiltered, type CatalogFilters as Filters, type EnabledFilter } from '../../lib/catalog';
import { OPERATION_LABEL, REVIEW_LABEL, RISK_LABEL, packLabel } from '../../lib/format';
import { DUR, EASE_OUT } from '../../lib/motion';

const OPS: Operation[] = ['read', 'write', 'execute', 'deploy'];
const RISKS: Risk[] = ['low', 'medium', 'high', 'critical'];
const REVIEWS: ReviewState[] = ['new', 'changed', 'reviewed'];
const ENABLED: { v: EnabledFilter; label: string }[] = [
  { v: 'all', label: 'All' },
  { v: 'enabled', label: 'On' },
  { v: 'disabled', label: 'Off' },
];

function toggle<T>(xs: T[], x: T): T[] {
  return xs.includes(x) ? xs.filter((y) => y !== x) : [...xs, x];
}

interface Props {
  value: Filters;
  onChange: (f: Filters) => void;
  packs: string[];
}

export function CatalogFilters({ value, onChange, packs }: Props) {
  const id = useId();
  const set = (patch: Partial<Filters>) => onChange({ ...value, ...patch });

  const chips: { key: string; label: string; remove: () => void }[] = [
    ...value.packs.map((p) => ({ key: `p-${p}`, label: packLabel(p), remove: () => set({ packs: value.packs.filter((x) => x !== p) }) })),
    ...value.operations.map((o) => ({ key: `o-${o}`, label: OPERATION_LABEL[o], remove: () => set({ operations: toggle(value.operations, o) }) })),
    ...value.risks.map((r) => ({ key: `r-${r}`, label: RISK_LABEL[r], remove: () => set({ risks: toggle(value.risks, r) }) })),
    ...value.review.map((r) => ({ key: `v-${r}`, label: REVIEW_LABEL[r], remove: () => set({ review: toggle(value.review, r) }) })),
    ...(value.enabled !== 'all'
      ? [{ key: 'e', label: value.enabled === 'enabled' ? 'Enabled' : 'Disabled', remove: () => set({ enabled: 'all' }) }]
      : []),
    ...(value.text.trim() ? [{ key: 't', label: `“${value.text.trim()}”`, remove: () => set({ text: '' }) }] : []),
  ];

  return (
    <div className="panel filters" role="search" aria-label="Filter commands">
      <div className="filters-row">
        <div className="field grow">
          <label htmlFor={`${id}-q`}>Search</label>
          <div className="search-box">
            <Icon name="search" />
            <input
              id={`${id}-q`}
              className="input"
              type="search"
              placeholder="Command, description or flag, e.g. “mr list” or “--repo”"
              value={value.text}
              onChange={(e) => set({ text: e.target.value })}
            />
          </div>
        </div>
        <div className="field">
          <label htmlFor={`${id}-pack`}>Integration</label>
          <select
            id={`${id}-pack`}
            className="input"
            value=""
            onChange={(e) => e.target.value && set({ packs: toggle(value.packs, e.target.value) })}
          >
            <option value="">{value.packs.length ? `${value.packs.length} selected, add…` : 'All integrations'}</option>
            {packs.map((p) => (
              <option key={p} value={p}>
                {value.packs.includes(p) ? '✓ ' : ''}
                {packLabel(p)} ({p})
              </option>
            ))}
          </select>
        </div>
        <fieldset className="field">
          <legend className="label">Enabled</legend>
          <div className="seg">
            {ENABLED.map((o) => (
              <button key={o.v} type="button" aria-pressed={value.enabled === o.v} onClick={() => set({ enabled: o.v })}>
                {value.enabled === o.v && <motion.span layoutId={`${id}-seg`} className="seg-fill" transition={{ duration: DUR.base, ease: EASE_OUT }} />}
                {o.label}
              </button>
            ))}
          </div>
        </fieldset>
      </div>
      <div className="filters-row">
        <ToggleGroup legend="Operation" options={OPS} labels={OPERATION_LABEL} value={value.operations} onToggle={(o) => set({ operations: toggle(value.operations, o) })} />
        <ToggleGroup legend="Risk" options={RISKS} labels={{ low: 'Low', medium: 'Medium', high: 'High', critical: 'Critical' }} value={value.risks} onToggle={(r) => set({ risks: toggle(value.risks, r) })} />
        <ToggleGroup legend="Review" options={REVIEWS} labels={REVIEW_LABEL} value={value.review} onToggle={(r) => set({ review: toggle(value.review, r) })} />
      </div>
      <div className="chips-row" aria-live="polite">
        <span className="sr-only">{chips.length ? `${chips.length} filters active` : 'No filters active'}</span>
        <ul className="chips" aria-label="Active filters">
          <Presence initial={false}>
            {chips.map((c) => (
              <motion.li
                key={c.key}
                layout
                initial={reducedMotionNow() ? false : { opacity: 0, scale: 0.85 }}
                animate={{ opacity: 1, scale: 1 }}
                exit={{ opacity: 0, scale: 0.85, transition: { duration: DUR.fast } }}
                transition={{ duration: DUR.base, ease: EASE_OUT }}
              >
                <button type="button" className="chip" onClick={c.remove} aria-label={`Remove filter ${c.label}`}>
                  {c.label}
                  <Icon name="close" size={12} />
                </button>
              </motion.li>
            ))}
          </Presence>
        </ul>
        <Presence>
          {isFiltered(value) && (
            <motion.button
              type="button"
              className="btn ghost small"
              onClick={() => onChange(EMPTY_FILTERS)}
              initial={reducedMotionNow() ? false : { opacity: 0 }}
              animate={{ opacity: 1 }}
              exit={{ opacity: 0 }}
              transition={{ duration: DUR.fast }}
            >
              Clear all
            </motion.button>
          )}
        </Presence>
      </div>
    </div>
  );
}

function ToggleGroup<T extends string>({
  legend,
  options,
  labels,
  value,
  onToggle,
}: {
  legend: string;
  options: T[];
  labels: Record<T, string>;
  value: T[];
  onToggle: (v: T) => void;
}) {
  return (
    <fieldset className="field">
      <legend className="label">{legend}</legend>
      <div className="toggles">
        {options.map((o) => (
          <button key={o} type="button" className={`toggle ${value.includes(o) ? 'on' : ''}`} aria-pressed={value.includes(o)} onClick={() => onToggle(o)}>
            {value.includes(o) && <Icon name="check" size={12} />}
            {labels[o]}
          </button>
        ))}
      </div>
    </fieldset>
  );
}
