// Expand all and Collapse all on the catalog page. Nothing waits on the clock.
import { act, screen, within } from '@testing-library/react';
import { setupUser } from '../../test/user';
import { describe, expect, it } from 'vitest';
import { renderApp, warmUp } from '../../test/render';

await warmUp();

const tree = () => screen.getByRole('tree', { name: /Commands by integration/ });
const expandAll = () => screen.getByRole('button', { name: 'Expand all' }) as HTMLButtonElement;
const collapseAll = () => screen.getByRole('button', { name: 'Collapse all' }) as HTMLButtonElement;
const packs = () => within(tree()).getAllByRole('treeitem').filter((el) => el.getAttribute('aria-level') === '1');
const commandCount = () => within(tree()).queryAllByRole('treeitem').filter((el) => el.hasAttribute('aria-selected')).length;

describe('catalog Expand all and Collapse all', () => {
  it('start with everything open: Expand all is disabled, and both point at the tree', async () => {
    await renderApp('/catalog');
    expect(expandAll().disabled).toBe(true);
    expect(collapseAll().disabled).toBe(false);
    expect(expandAll().getAttribute('aria-controls')).toBe(tree().id);
    expect(collapseAll().getAttribute('aria-controls')).toBe(tree().id);
    expect(tree().id).not.toBe('');
  });

  it('collapse every branch and open them again, on a filtered tree', async () => {
    const user = setupUser();
    await renderApp('/catalog');
    await user.type(screen.getByLabelText('Search'), 'mr list');
    expect(commandCount()).toBeGreaterThan(0);
    const shownCommands = commandCount();

    await user.click(collapseAll());
    expect(commandCount()).toBe(0);
    expect(packs().length).toBeGreaterThan(0);
    for (const p of packs()) expect(p.getAttribute('aria-expanded')).toBe('false');
    expect(collapseAll().disabled).toBe(true);
    expect(expandAll().disabled).toBe(false);

    await user.click(expandAll());
    expect(commandCount()).toBe(shownCommands);
    expect(expandAll().disabled).toBe(true);
    expect(collapseAll().disabled).toBe(false);
  });

  it('enables both once one branch is closed by hand', async () => {
    const user = setupUser();
    await renderApp('/catalog');
    const pack = packs()[0]!;
    act(() => pack.focus());
    await user.keyboard('{Enter}');
    expect(pack.getAttribute('aria-expanded')).toBe('false');
    expect(expandAll().disabled).toBe(false);
    expect(collapseAll().disabled).toBe(false);
  });

  it('keeps the arrow keys working after Collapse all, and moves a hidden active row to its pack', async () => {
    const user = setupUser();
    await renderApp('/catalog');
    const cmd = within(tree()).getAllByRole('treeitem').find((el) => el.hasAttribute('aria-selected'))!;
    act(() => cmd.focus());
    expect(cmd.getAttribute('tabindex')).toBe('0');

    await user.click(collapseAll());
    const first = packs()[0]!;
    // The only tab stop in the tree is now a visible row: the pack that held the command.
    const stops = within(tree()).getAllByRole('treeitem').filter((el) => el.getAttribute('tabindex') === '0');
    expect(stops.length).toBe(1);
    expect(stops[0]!.getAttribute('aria-level')).toBe('1');

    act(() => first.focus());
    await user.keyboard('{End}');
    const all = packs();
    expect(document.activeElement).toBe(all[all.length - 1]);
    await user.keyboard('{Home}');
    expect(document.activeElement).toBe(all[0]);
    if (all.length > 1) {
      await user.keyboard('{ArrowDown}');
      expect(document.activeElement).toBe(all[1]);
    }
    await user.keyboard('{Home}{ArrowRight}');
    expect(all[0]!.getAttribute('aria-expanded')).toBe('true');
    await user.keyboard('{ArrowDown}');
    expect(document.activeElement?.getAttribute('aria-level')).not.toBe('1');
  });

  it('leaves the open command detail alone', async () => {
    const user = setupUser();
    await renderApp('/catalog');
    await user.type(screen.getByLabelText('Search'), 'mr list');
    await user.click(screen.getByRole('treeitem', { name: /^glab mr list/ }));
    expect(screen.getByRole('dialog', { name: /glab mr list/ })).toBeTruthy();

    await user.click(collapseAll());
    expect(screen.getByRole('dialog', { name: /glab mr list/ })).toBeTruthy();
    await user.click(expandAll());
    expect(screen.getByRole('dialog', { name: /glab mr list/ })).toBeTruthy();
  });
});
