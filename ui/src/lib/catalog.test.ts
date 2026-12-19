// @vitest-environment node
//
// Pure functions over the mock fixtures: no DOM, so no jsdom to build for this file.
import { describe, expect, it } from 'vitest';
import { createFixtures } from '../api/mock/fixtures';
import type { CatalogCommand } from '../api/types';
import { EMPTY_FILTERS, buildTree, canEnable, canMarkReviewed, filterCommands, isFiltered, needsReason, validateReason } from './catalog';

const cmds: CatalogCommand[] = createFixtures(Date.parse('2026-11-28T12:00:00Z')).commands.map((c) =>
  c.pack_id === 'glab' && c.path === 'mr list'
    ? { ...c, setting: { tenant_id: 't', pack_id: 'glab', command_path: 'mr list', enabled: true, changed_by: null, changed_at: null } }
    : c,
);

describe('enable rules', () => {
  it('allows reviewed read commands', () => {
    expect(canEnable({ operation: 'read', review_state: 'reviewed' })).toEqual({ ok: true });
  });

  it.each(['execute', 'deploy'] as const)('refuses %s commands', (op) => {
    const r = canEnable({ operation: op, review_state: 'reviewed' });
    expect(r.ok).toBe(false);
    if (!r.ok) {
      expect(r.code).toBe('operation_not_available');
      expect(r.reason).toMatch(/not available/);
    }
  });

  it('allows a reviewed write (the server decides whether the pack’s writes are on) and asks a reason for it', () => {
    expect(canEnable({ operation: 'write', review_state: 'reviewed' })).toEqual({ ok: true });
    expect(needsReason({ operation: 'write' })).toBe(true);
    expect(needsReason({ operation: 'read' })).toBe(false);
  });

  it.each(['new', 'changed'] as const)('refuses %s commands until reviewed', (state) => {
    const r = canEnable({ operation: 'read', review_state: state });
    expect(r.ok).toBe(false);
    if (!r.ok) expect(r.code).toBe('review_required');
    expect(canMarkReviewed({ review_state: state })).toBe(true);
  });

  it('checks the operation before the review state', () => {
    const r = canEnable({ operation: 'deploy', review_state: 'new' });
    expect(!r.ok && r.code).toBe('operation_not_available');
  });

  it('refuses removed commands', () => {
    expect(canEnable({ operation: 'read', review_state: 'removed' }).ok).toBe(false);
    expect(canMarkReviewed({ review_state: 'reviewed' })).toBe(false);
  });

  it('requires a reason of some length', () => {
    expect(validateReason('')).not.toBeNull();
    expect(validateReason('short')).not.toBeNull();
    expect(validateReason('Needed for triage')).toBeNull();
  });
});

describe('catalog filters', () => {
  it('returns everything with no filters', () => {
    expect(filterCommands(cmds, EMPTY_FILTERS)).toHaveLength(cmds.length);
    expect(isFiltered(EMPTY_FILTERS)).toBe(false);
  });

  it('searches names, descriptions and flags, all words must match', () => {
    expect(filterCommands(cmds, { ...EMPTY_FILTERS, text: 'glab mr list' }).map((c) => c.path)).toEqual(['mr list']);
    const byFlag = filterCommands(cmds, { ...EMPTY_FILTERS, text: '--target-branch' });
    expect(byFlag.map((c) => `${c.pack_id} ${c.path}`)).toEqual(['glab mr list']);
    expect(filterCommands(cmds, { ...EMPTY_FILTERS, text: 'pipeline' }).some((c) => c.path === 'ci status')).toBe(true);
    expect(filterCommands(cmds, { ...EMPTY_FILTERS, text: 'nothing-matches-this' })).toEqual([]);
  });

  it('filters by integration, operation, risk, review state and enabled state together', () => {
    const f = { ...EMPTY_FILTERS, packs: ['glab', 'gh'], operations: ['read' as const], risks: ['low' as const] };
    const r = filterCommands(cmds, f);
    expect(r.length).toBeGreaterThan(0);
    expect(r.every((c) => ['glab', 'gh'].includes(c.pack_id) && c.operation === 'read' && c.risk === 'low')).toBe(true);
    expect(isFiltered(f)).toBe(true);

    const review = filterCommands(cmds, { ...EMPTY_FILTERS, review: ['new', 'changed'] });
    expect(review.every((c) => c.review_state === 'new' || c.review_state === 'changed')).toBe(true);

    expect(filterCommands(cmds, { ...EMPTY_FILTERS, enabled: 'enabled' }).map((c) => c.path)).toEqual(['mr list']);
    expect(filterCommands(cmds, { ...EMPTY_FILTERS, enabled: 'disabled' })).toHaveLength(cmds.length - 1);

    const crit = filterCommands(cmds, { ...EMPTY_FILTERS, risks: ['critical'] });
    expect(crit.every((c) => c.risk === 'critical' && c.operation !== 'read')).toBe(true);
  });

  it('covers all four operations and risk levels in the fixtures', () => {
    expect(new Set(cmds.map((c) => c.operation))).toEqual(new Set(['read', 'write', 'execute', 'deploy']));
    expect(new Set(cmds.map((c) => c.risk))).toEqual(new Set(['low', 'medium', 'high', 'critical']));
    expect(new Set(cmds.map((c) => c.review_state))).toEqual(new Set(['new', 'changed', 'reviewed']));
  });
});

describe('catalog tree', () => {
  it('groups by integration, then the first word of the path', () => {
    const tree = buildTree(cmds.filter((c) => c.pack_id === 'glab' || c.pack_id === 'paperback'));
    const glab = tree.find((p) => p.pack_id === 'glab')!;
    expect(glab.groups.map((g) => g.key)).toEqual(['ci', 'mr', 'repo']);
    expect(glab.groups.find((g) => g.key === 'mr')!.commands.map((c) => c.path)).toEqual(['mr create', 'mr list', 'mr view']);
    const demoPack = tree.find((p) => p.pack_id === 'paperback')!;
    expect(demoPack.groups).toHaveLength(1);
    expect(demoPack.groups[0]!.key).toBe('');
    // Every command of the demo grammar, each one word.
    expect(demoPack.total).toBe(5);
  });
});
