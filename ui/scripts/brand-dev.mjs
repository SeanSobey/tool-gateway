// Dev and preview only: serves /brand/ from another brand folder, so a brand can be
// previewed without the core and without a rebuild.
//
//   $env:VITE_BRAND_DIR = 'C:\path\to\brand-folder'; pnpm dev
//
// Without VITE_BRAND_DIR the dev server serves the default brand in public/brand/ and the
// preview server the one copied into dist/brand/. A request is answered only with a file
// directly inside the folder (no subfolders, no `..`), so nothing else on disk is reachable.

import { readFileSync, statSync } from 'node:fs';
import { basename, join, resolve } from 'node:path';

const TYPES = {
  '.css': 'text/css; charset=utf-8',
  '.json': 'application/json; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.png': 'image/png',
  '.webp': 'image/webp',
  '.jpg': 'image/jpeg',
  '.jpeg': 'image/jpeg',
  '.ico': 'image/x-icon',
  '.woff2': 'font/woff2',
  '.woff': 'font/woff',
};

/** @param {string | undefined} dir */
export function brandDir(dir) {
  const root = dir ? resolve(dir) : null;
  /** @type {import('vite').Connect.NextHandleFunction} */
  const middleware = (req, res, next) => {
    const url = (req.url ?? '').split('?')[0] ?? '';
    if (!root || !url.startsWith('/brand/')) return next();
    let name;
    try {
      name = decodeURIComponent(url.slice('/brand/'.length));
    } catch {
      return next();
    }
    const ext = name.slice(name.lastIndexOf('.')).toLowerCase();
    if (!name || name !== basename(name) || name.startsWith('.') || !(ext in TYPES)) {
      res.statusCode = 404;
      return res.end();
    }
    const file = join(root, name);
    try {
      if (!statSync(file).isFile()) throw new Error('not a file');
      res.setHeader('Content-Type', TYPES[ext]);
      res.setHeader('Cache-Control', 'no-cache');
      return res.end(readFileSync(file));
    } catch {
      res.statusCode = 404;
      return res.end();
    }
  };
  return {
    name: 'tg-brand-dir',
    configureServer(server) {
      if (root) server.config.logger.info(`  brand folder: ${root}`);
      server.middlewares.use(middleware);
    },
    configurePreviewServer(server) {
      server.middlewares.use(middleware);
    },
  };
}
