import { defineConfig } from 'vitest/config';
import { loadEnv } from 'vite';
import react from '@vitejs/plugin-react';
import { brandDir } from './scripts/brand-dev.mjs';

// The Go core embeds ui/dist and serves it from its own path, so every asset
// URL is relative ("./assets/...") and routing uses the URL hash.
//
// The brand (./brand/) is read at run time. The default brand is public/brand/, copied to
// dist/brand/. VITE_BRAND_DIR makes the dev and preview servers serve another brand
// folder instead (ui/README.md, "Brands"); it never changes the build.
export default defineConfig(({ mode }) => ({
  base: './',
  plugins: [react(), brandDir(loadEnv(mode, '.', 'VITE_BRAND_DIR').VITE_BRAND_DIR || undefined)],
  server: {
    host: '127.0.0.1',
    port: 5173,
    strictPort: true,
  },
  preview: {
    host: '127.0.0.1',
    port: 4173,
    strictPort: true,
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    sourcemap: false,
  },
  test: {
    environment: 'jsdom',
    setupFiles: ['./src/test/setup.ts'],
    include: ['src/**/*.test.{ts,tsx}'],
    css: false,
  },
}));
