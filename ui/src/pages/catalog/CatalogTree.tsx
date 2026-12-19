import { motion } from 'motion/react';
import { reducedMotionNow } from '../../lib/motion';
import { Presence } from '../../lib/motion';
import { useEffect, useMemo, useRef, useState, type Dispatch, type SetStateAction, type FocusEvent, type KeyboardEvent, type ReactNode } from 'react';
import type { CatalogCommand } from '../../api/types';
import { Badge, OperationBadge, ReviewBadge, RiskBadge } from '../../components/Badge';
import { Icon } from '../../components/Icon';
import { Switch } from '../../components/Switch';
import { buildTree, canEnable, isEnabled, type TreePack } from '../../lib/catalog';
import { packLabel } from '../../lib/format';
import { DUR, EASE_OUT } from '../../lib/motion';

interface Node {
  id: string;
  kind: 'pack' | 'group' | 'command';
  parent: string | null;
  level: number;
  cmd?: CatalogCommand;
}

const packNodeId = (p: string) => `p:${p}`;
const groupNodeId = (p: string, g: string) => `g:${p}:${g}`;
const cmdNodeId = (c: CatalogCommand) => `c:${c.id}`;

function flatten(tree: TreePack[], expanded: Set<string>): Node[] {
  const out: Node[] = [];
  for (const p of tree) {
    const pid = packNodeId(p.pack_id);
    out.push({ id: pid, kind: 'pack', parent: null, level: 1 });
    if (!expanded.has(pid)) continue;
    for (const g of p.groups) {
      if (g.key === '') {
        for (const c of g.commands) out.push({ id: cmdNodeId(c), kind: 'command', parent: pid, level: 2, cmd: c });
        continue;
      }
      const gid = groupNodeId(p.pack_id, g.key);
      out.push({ id: gid, kind: 'group', parent: pid, level: 2 });
      if (!expanded.has(gid)) continue;
      for (const c of g.commands) out.push({ id: cmdNodeId(c), kind: 'command', parent: gid, level: 3, cmd: c });
    }
  }
  return out;
}

function allBranchIds(tree: TreePack[]): string[] {
  return tree.flatMap((p) => [
    packNodeId(p.pack_id),
    ...p.groups.filter((g) => g.key !== '').map((g) => groupNodeId(p.pack_id, g.key)),
  ]);
}

/** The id of the tree element, for aria-controls on the buttons that drive it. */
export const CATALOG_TREE_ID = 'catalog-tree';

/** Every pack and group node id of the tree these commands make (what Collapse all collapses). */
export function branchIdsOf(commands: CatalogCommand[]): string[] {
  return allBranchIds(buildTree(commands));
}

interface TreeProps {
  commands: CatalogCommand[];
  /** Branch ids that are closed. Held by the page so its Expand all and Collapse all can set them. */
  collapsed: Set<string>;
  onCollapsedChange: Dispatch<SetStateAction<Set<string>>>;
  selectedId: string | null;
  onOpen: (cmd: CatalogCommand) => void;
  onToggle: (cmd: CatalogCommand, next: boolean) => void;
  busyId: string | null;
  /** Set when the person's role cannot switch commands; the switches say why. */
  lockedReason?: string | null;
}

/**
 * Integration > command group > command, as an ARIA tree with roving focus.
 * Arrows move, Right/Left expand and collapse, Home/End jump, Enter opens a command,
 * Tab reaches the focused command's switch.
 */
export function CatalogTree({ commands, collapsed, onCollapsedChange: setCollapsed, selectedId, onOpen, onToggle, busyId, lockedReason = null }: TreeProps) {
  const tree = useMemo(() => buildTree(commands), [commands]);
  const expanded = useMemo(() => new Set(allBranchIds(tree).filter((id) => !collapsed.has(id))), [tree, collapsed]);
  const nodes = useMemo(() => flatten(tree, expanded), [tree, expanded]);
  // Every node with its parent, as if all were open: a hidden active row is replaced by its nearest visible ancestor.
  const parentOf = useMemo(() => new Map(flatten(tree, new Set(allBranchIds(tree))).map((n) => [n.id, n.parent])), [tree]);
  const [activeId, setActiveId] = useState<string | null>(null);
  const refs = useRef(new Map<string, HTMLElement>());

  const visibleActive = useMemo(() => {
    let id: string | null = activeId;
    while (id && !nodes.some((n) => n.id === id)) id = parentOf.get(id) ?? null;
    return id ?? nodes[0]?.id ?? null;
  }, [activeId, nodes, parentOf]);
  const active = visibleActive;

  useEffect(() => {
    if (activeId && visibleActive !== activeId) setActiveId(visibleActive);
  }, [visibleActive, activeId]);

  // Focus moves after React has rendered the new active item (no frame timing involved).
  const pendingFocus = useRef<string | null>(null);
  useEffect(() => {
    const id = pendingFocus.current;
    if (!id) return;
    const el = refs.current.get(id);
    if (el) {
      pendingFocus.current = null;
      el.focus();
    }
  });
  const focusNode = (id: string | undefined) => {
    if (!id) return;
    pendingFocus.current = id;
    setActiveId(id);
  };

  const toggleBranch = (id: string, open?: boolean) =>
    setCollapsed((s) => {
      const n = new Set(s);
      const isOpen = !n.has(id);
      const want = open ?? !isOpen;
      if (want) n.delete(id);
      else n.add(id);
      return n;
    });

  const onKeyDown = (e: KeyboardEvent, node: Node) => {
    const i = nodes.findIndex((n) => n.id === node.id);
    const branch = node.kind !== 'command';
    const isOpen = branch && expanded.has(node.id);
    switch (e.key) {
      case 'ArrowDown':
        e.preventDefault();
        focusNode(nodes[i + 1]?.id);
        break;
      case 'ArrowUp':
        e.preventDefault();
        focusNode(nodes[i - 1]?.id);
        break;
      case 'Home':
        e.preventDefault();
        focusNode(nodes[0]?.id);
        break;
      case 'End':
        e.preventDefault();
        focusNode(nodes[nodes.length - 1]?.id);
        break;
      case 'ArrowRight':
        e.preventDefault();
        if (branch && !isOpen) toggleBranch(node.id, true);
        else if (branch) focusNode(nodes[i + 1]?.id);
        break;
      case 'ArrowLeft':
        e.preventDefault();
        if (branch && isOpen) toggleBranch(node.id, false);
        else if (node.parent) focusNode(node.parent);
        break;
      case 'Enter':
      case ' ':
        e.preventDefault();
        if (branch) toggleBranch(node.id);
        else if (node.cmd) onOpen(node.cmd);
        break;
    }
  };

  const itemProps = (node: Node): ItemProps => ({
    ref: (el: HTMLElement | null) => {
      if (el) refs.current.set(node.id, el);
      else refs.current.delete(node.id);
    },
    tabIndex: node.id === active ? 0 : -1,
    onKeyDown: (e: KeyboardEvent) => {
      if (e.target === e.currentTarget) onKeyDown(e, node);
    },
    onFocus: (e: FocusEvent) => {
      if (e.target === e.currentTarget) setActiveId(node.id);
    },
  });
  const propsFor = (id: string, fallback: Omit<Node, 'id'>) => itemProps(nodes.find((n) => n.id === id) ?? { id, ...fallback });

  return (
    <ul role="tree" id={CATALOG_TREE_ID} aria-label="Commands by integration" className="tree">
      <Presence initial={false}>
        {tree.map((p) => {
          const pid = packNodeId(p.pack_id);
          const open = expanded.has(pid);
          const enabledCount = p.groups.reduce((n, g) => n + g.commands.filter(isEnabled).length, 0);
          return (
            <motion.li
              key={pid}
              role="treeitem"
              aria-expanded={open}
              aria-level={1}
              aria-label={`${packLabel(p.pack_id)}, ${p.total} commands, ${enabledCount} enabled`}
              className="tree-pack"
              layout="position"
              initial={reducedMotionNow() ? false : { opacity: 0 }}
              animate={{ opacity: 1 }}
              exit={{ opacity: 0 }}
              transition={{ duration: DUR.base, ease: EASE_OUT }}
              {...propsFor(pid, { kind: 'pack', parent: null, level: 1 })}
            >
              <div
                className="tree-row pack-row"
                aria-hidden="true"
                onClick={() => {
                  setActiveId(pid);
                  toggleBranch(pid);
                }}
              >
                <Chevron open={open} />
                <span className="pack-name">{packLabel(p.pack_id)}</span>
                <code className="muted">{p.pack_id}</code>
                <span className="spacer" />
                <span className="pack-count muted">
                  <b className="num">{enabledCount}</b> of <b className="num">{p.total}</b> enabled
                </span>
              </div>
              <Presence initial={false}>
                {open && (
                  <motion.ul
                    role="group"
                    className="tree-group"
                    initial={reducedMotionNow() ? false : { opacity: 0, y: -6 }}
                    animate={{ opacity: 1, y: 0 }}
                    exit={{ opacity: 0, transition: { duration: DUR.fast } }}
                    transition={{ duration: DUR.base, ease: EASE_OUT }}
                  >
                    {p.groups.map((g) =>
                      g.key === '' ? (
                        g.commands.map((c) => (
                          <CommandItem
                            key={c.id}
                            cmd={c}
                            level={2}
                            selected={selectedId === c.id}
                            busy={busyId === c.id}
                            isActive={active === cmdNodeId(c)}
                            props={propsFor(cmdNodeId(c), { kind: 'command', parent: pid, level: 2 })}
                            onOpen={onOpen}
                            onToggle={onToggle}
                            lockedReason={lockedReason}
                            onActivate={() => setActiveId(cmdNodeId(c))}
                          />
                        ))
                      ) : (
                        <GroupItem
                          key={g.key}
                          packId={p.pack_id}
                          groupKey={g.key}
                          commands={g.commands}
                          open={expanded.has(groupNodeId(p.pack_id, g.key))}
                          props={propsFor(groupNodeId(p.pack_id, g.key), { kind: 'group', parent: pid, level: 2 })}
                          onToggleOpen={() => {
                            setActiveId(groupNodeId(p.pack_id, g.key));
                            toggleBranch(groupNodeId(p.pack_id, g.key));
                          }}
                        >
                          {g.commands.map((c) => (
                            <CommandItem
                              key={c.id}
                              cmd={c}
                              level={3}
                              selected={selectedId === c.id}
                              busy={busyId === c.id}
                              isActive={active === cmdNodeId(c)}
                              props={propsFor(cmdNodeId(c), { kind: 'command', parent: groupNodeId(p.pack_id, g.key), level: 3 })}
                              onOpen={onOpen}
                              onToggle={onToggle}
                              lockedReason={lockedReason}
                              onActivate={() => setActiveId(cmdNodeId(c))}
                            />
                          ))}
                        </GroupItem>
                      ),
                    )}
                  </motion.ul>
                )}
              </Presence>
            </motion.li>
          );
        })}
      </Presence>
    </ul>
  );
}

interface ItemProps {
  ref: (el: HTMLElement | null) => void;
  tabIndex: number;
  onKeyDown: (e: KeyboardEvent) => void;
  onFocus: (e: FocusEvent) => void;
}

function Chevron({ open }: { open: boolean }) {
  return (
    <motion.span className="chev" animate={{ rotate: open ? 90 : 0 }} transition={{ duration: DUR.fast, ease: EASE_OUT }} aria-hidden="true">
      <Icon name="chevron" size={14} />
    </motion.span>
  );
}

function GroupItem({
  packId,
  groupKey,
  commands,
  open,
  props,
  onToggleOpen,
  children,
}: {
  packId: string;
  groupKey: string;
  commands: CatalogCommand[];
  open: boolean;
  props: ItemProps;
  onToggleOpen: () => void;
  children: ReactNode;
}) {
  const enabled = commands.filter(isEnabled).length;
  return (
    <motion.li
      role="treeitem"
      aria-expanded={open}
      aria-level={2}
      aria-label={`${packId} ${groupKey}, ${commands.length} commands, ${enabled} enabled`}
      className="tree-groupitem"
      layout="position"
      transition={{ duration: DUR.base, ease: EASE_OUT }}
      {...props}
    >
      <div className="tree-row group-row" aria-hidden="true" onClick={onToggleOpen}>
        <Chevron open={open} />
        <code>
          {packId} {groupKey}
        </code>
        <span className="spacer" />
        <span className="muted small">
          {commands.length} command{commands.length === 1 ? '' : 's'}
        </span>
      </div>
      <Presence initial={false}>
        {open && (
          <motion.ul
            role="group"
            className="tree-group"
            initial={reducedMotionNow() ? false : { opacity: 0, y: -6 }}
            animate={{ opacity: 1, y: 0 }}
            exit={{ opacity: 0, transition: { duration: DUR.fast } }}
            transition={{ duration: DUR.base, ease: EASE_OUT }}
          >
            {children}
          </motion.ul>
        )}
      </Presence>
    </motion.li>
  );
}

function CommandItem({
  cmd,
  level,
  selected,
  busy,
  isActive,
  props,
  onOpen,
  onToggle,
  onActivate,
  lockedReason,
}: {
  cmd: CatalogCommand;
  level: number;
  selected: boolean;
  busy: boolean;
  isActive: boolean;
  props: ItemProps;
  onOpen: (c: CatalogCommand) => void;
  onToggle: (c: CatalogCommand, next: boolean) => void;
  onActivate: () => void;
  lockedReason: string | null;
}) {
  const enabled = isEnabled(cmd);
  const check = canEnable(cmd);
  const blocked = lockedReason !== null || (!enabled && !check.ok);
  const why = lockedReason ?? (check.ok ? '' : check.reason);
  const reasonId = `why-${cmd.id}`;
  return (
    <motion.li
      role="treeitem"
      aria-level={level}
      aria-selected={selected}
      aria-label={`${cmd.pack_id} ${cmd.path}. ${cmd.operation}, ${cmd.risk} risk, ${cmd.review_state}${cmd.free_form ? ', free-form' : ''}${cmd.exposes_credentials ? ', shows a credential' : ''}${cmd.schema.tool ? `, MCP tool ${cmd.schema.tool}` : ''}, ${enabled ? 'enabled' : 'disabled'}.`}
      className={`tree-cmd ${selected ? 'selected' : ''} ${enabled ? 'is-on' : ''}`}
      layout="position"
      initial={reducedMotionNow() ? false : { opacity: 0, y: 4 }}
      animate={{ opacity: 1, y: 0 }}
      exit={{ opacity: 0 }}
      transition={{ duration: DUR.base, ease: EASE_OUT }}
      {...props}
      onClick={() => {
        onActivate();
        onOpen(cmd);
      }}
    >
      <div className="tree-row cmd-row">
        <span className="cmd-name" aria-hidden="true">
          <code>{cmd.path}</code>
          <span className="cmd-desc muted">{cmd.description}</span>
        </span>
        <span className="cmd-badges" aria-hidden="true">
          <OperationBadge op={cmd.operation} />
          <RiskBadge risk={cmd.risk} />
          <ReviewBadge state={cmd.review_state} />
          {cmd.free_form && <Badge tone="warn">Free-form</Badge>}
          {cmd.exposes_credentials && <Badge tone="crit">Shows a credential</Badge>}
          {cmd.schema.tool && <Badge tone="info">MCP</Badge>}
        </span>
        <span className="cmd-switch">
          <Switch
            checked={enabled}
            label={`Enable ${cmd.pack_id} ${cmd.path}`}
            onChange={(next) => onToggle(cmd, next)}
            blocked={blocked}
            onBlocked={() => onOpen(cmd)}
            busy={busy}
            describedBy={blocked ? reasonId : undefined}
            tabIndex={isActive ? 0 : -1}
          />
          {blocked && (
            <span id={reasonId} className="sr-only">
              {why}
            </span>
          )}
        </span>
      </div>
    </motion.li>
  );
}
