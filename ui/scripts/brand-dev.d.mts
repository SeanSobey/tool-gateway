import type { Plugin } from 'vite';

/** Serves /brand/ from `dir` in the dev and preview servers; does nothing when it is undefined. */
export function brandDir(dir: string | undefined): Plugin;
