// Generates src/api/schema.gen.ts from ../api/openapi.yaml with openapi-typescript, or,
// with --check, fails when the checked-in file differs from what the contract gives.
//
//   pnpm gen:api            write src/api/schema.gen.ts
//   pnpm gen:api --check    exit 1 when it is stale
//
// openapi-typescript needs TypeScript 5's compiler API; the UI uses TypeScript 7, which
// has none. ui/.pnpmfile.cjs gives openapi-typescript its own TypeScript 5. See
// ui/README.md, "Types from the contract". `pnpm test` runs --check first.

import { readFileSync, writeFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

const contract = new URL('../../api/openapi.yaml', import.meta.url);
const target = fileURLToPath(new URL('../src/api/schema.gen.ts', import.meta.url));
const check = process.argv.includes('--check');

const HEADER = `// GENERATED from api/openapi.yaml by \`pnpm gen:api\` (openapi-typescript). Do not edit.
// \`pnpm gen:api --check\` (run by \`pnpm test\`) fails when this file is stale.

`;

let openapiTS;
let astToString;
try {
  ({ default: openapiTS, astToString } = await import('openapi-typescript'));
} catch (e) {
  console.error('openapi-typescript is not installed. Run pnpm install in ui/.');
  console.error(String(e && e.message ? e.message : e));
  process.exit(2);
}

let generated;
try {
  const ast = await openapiTS(contract, { defaultNonNullable: false, alphabetize: false });
  generated = HEADER + astToString(ast);
} catch (e) {
  console.error('openapi-typescript failed. With TypeScript 7 it cannot work: it needs TypeScript 5\'s compiler API.');
  console.error(String(e && e.message ? e.message : e));
  process.exit(2);
}

if (check) {
  let current = '';
  try {
    current = readFileSync(target, 'utf8');
  } catch {
    /* missing counts as stale */
  }
  if (current.replace(/\r\n/g, '\n') !== generated.replace(/\r\n/g, '\n')) {
    console.error('src/api/schema.gen.ts is stale against api/openapi.yaml. Run pnpm gen:api and commit the result.');
    process.exit(1);
  }
  console.log('src/api/schema.gen.ts matches api/openapi.yaml.');
} else {
  writeFileSync(target, generated);
  console.log('Wrote src/api/schema.gen.ts.');
}
