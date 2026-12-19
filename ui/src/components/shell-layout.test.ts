// @vitest-environment node
//
// jsdom does no layout, so the phone-width overflow of the top bar cannot be measured in a
// test. This guards the CSS that prevents it instead: the tenant row and its select may
// shrink below their content width, and under 640 px the row takes its own line and wraps.
import { describe, expect, it } from 'vitest';
// Vitest turns CSS imports into empty strings here (test.css is off), so the file is read
// from disk with Node's own fs, reached without @types/node.
type ReadFile = (url: URL, enc: 'utf8') => string;
const nodeFs = (globalThis as unknown as { process: { getBuiltinModule(id: string): { readFileSync: ReadFile } } }).process.getBuiltinModule('node:fs');
const css = nodeFs.readFileSync(new URL('./AppShell.css', import.meta.url), 'utf8').replace(/\r\n/g, '\n');

/** The declarations of `selector` at the top level, or inside the given media query. */
function rule(selector: string, media?: string): string {
  let scope: string;
  if (media) {
    const start = css.indexOf(`@media (${media}){`);
    expect(start).toBeGreaterThanOrEqual(0);
    scope = css.slice(start, css.indexOf('\n}', start));
  } else {
    scope = css.replace(/@media[^{]*\{[\s\S]*?\n\}/g, '');
  }
  const m = new RegExp(`(^|\\n)\\s*${selector.replace('.', '\\.')}\\{([^}]*)\\}`).exec(scope);
  expect(m, `${selector} ${media ?? ''}`).not.toBeNull();
  return m![2]!;
}

describe('top bar at phone width', () => {
  it('lets the tenant row and its select shrink instead of widening the page', () => {
    expect(rule('.tenant')).toMatch(/min-width:0/);
    expect(rule('.tenant')).toMatch(/max-width:100%/);
    expect(rule('.tenant-select')).toMatch(/min-width:0/);
  });

  it('puts the tenant row on its own line under 640 px and lets it wrap', () => {
    const row = rule('.tenant', 'max-width:640px');
    expect(row).toMatch(/flex:1 1 100%/);
    expect(row).toMatch(/flex-wrap:wrap/);
    const select = rule('.tenant-select', 'max-width:640px');
    expect(select).toMatch(/max-width:100%/);
    expect(select).not.toMatch(/max-width:none/);
  });
});
