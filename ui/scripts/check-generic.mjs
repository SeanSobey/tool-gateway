// The UI is generic (decision D48): no company's name, logo or colour in the app's own
// files. A company's look comes only from its brand folder, outside the repository. This
// reads every file under ui/src and ui/public, and ui/index.html, and allows nothing. It also
// checks that the default logo built into the UI is the one shipped in public/brand/.
//
//   node scripts/check-generic.mjs                 check ui/
//   node scripts/check-generic.mjs --root <dir>    check a copy laid out like ui/
//
// `pnpm test` runs it before vitest, next to `gen:api --check`. It was a vitest test until
// its 114 synchronous file reads, 0.1 s alone, took up to 4.9 s while the other test workers
// started, close to vitest's per-test time limit. It is a check of the source tree, not of
// how the UI behaves.

import { readFileSync, readdirSync } from 'node:fs';
import { join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const at = process.argv.indexOf('--root');
const root = at > 0 && process.argv[at + 1] ? resolve(process.argv[at + 1]) : fileURLToPath(new URL('..', import.meta.url));

// A deployment with its own brand names it here (TG_BRAND_WORDS, comma-separated: its company's
// name, short name and brand colours), so the generic UI is checked never to carry them.
const FORBIDDEN = (process.env.TG_BRAND_WORDS ?? '').split(',').map((w) => w.trim()).filter((w) => w.length > 2);

function files(dir) {
  return readdirSync(join(root, dir), { recursive: true, withFileTypes: true })
    .filter((d) => d.isFile())
    .map((d) => join(d.parentPath, d.name));
}

const problems = [];
const all = [...files('src'), ...files('public'), join(root, 'index.html')];
if (all.length <= 50) problems.push(`only ${all.length} files found under ${root}; expected more than 50`);
const decoder = new TextDecoder();
for (const f of all) {
  const text = decoder.decode(readFileSync(f)).toLowerCase();
  for (const word of FORBIDDEN) if (text.includes(word.toLowerCase())) problems.push(`${f}: ${word}`);
}

const shipped = readFileSync(join(root, 'public', 'brand', 'logo.svg'), 'utf8');
const builtIn = readFileSync(join(root, 'src', 'brand', 'default-logo.svg'), 'utf8');
if (builtIn !== shipped) problems.push('src/brand/default-logo.svg differs from public/brand/logo.svg: the built-in default logo must be the shipped one');

if (problems.length) {
  console.error('check-generic: the UI must carry no company brand (D48):');
  for (const p of problems) console.error(`  ${p}`);
  process.exit(1);
}
console.log(`check-generic: no company brand in ${all.length} files, and the default logo matches.`);
