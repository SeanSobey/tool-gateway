import { cleanup } from '@testing-library/react';
import * as React from 'react';
import { afterEach, beforeEach } from 'vitest';
import { endTestGeneration } from './generation';

/**
 * No React owner stacks in tests.
 *
 * React's development build, which tests run, records an "owner stack" for each element
 * it creates, by constructing an Error to capture the call stack. Only React's own console
 * warnings use it, to say which component created an element. React already treats it as
 * best effort: it records at most 10,000 a second and gives every other element its
 * "unknown owner" stack instead. In these screen tests the Error objects were about a third
 * of all rendering time. Pinning React's counter above that limit makes React take its own
 * fallback for every element. Rendering, effects, events and every assertion are the same;
 * a React warning printed during a test loses only the extra owner frames. Production
 * builds never record owner stacks, and this file is loaded only by vitest.
 */
const reactInternals = (React as unknown as Record<string, unknown>).__CLIENT_INTERNALS_DO_NOT_USE_OR_WARN_USERS_THEY_CANNOT_UPGRADE;
if (reactInternals && typeof reactInternals === 'object' && 'recentlyCreatedOwnerStacks' in reactInternals) {
  Object.defineProperty(reactInternals, 'recentlyCreatedOwnerStacks', {
    configurable: true,
    get: () => Number.POSITIVE_INFINITY,
    set: () => {},
  });
}

/**
 * Test switches for media queries. `reduceMotion` defaults to true so screens render
 * their final state at once; tests that check motion turn it off.
 */
export const media = { reduceMotion: true, dark: false };

function matches(query: string): boolean {
  if (query.includes('prefers-reduced-motion')) return media.reduceMotion && query.includes('reduce');
  if (query.includes('prefers-color-scheme: dark')) return media.dark;
  return false;
}

// The contract test runs in the node environment, without a window.
const hasDom = typeof window !== 'undefined';

if (hasDom) Object.defineProperty(window, 'matchMedia', {
  writable: true,
  configurable: true,
  value: (query: string) => ({
    get matches() {
      return matches(query);
    },
    media: query,
    onchange: null,
    addListener: () => {},
    removeListener: () => {},
    addEventListener: () => {},
    removeEventListener: () => {},
    dispatchEvent: () => false,
  }),
});

class NoopObserver {
  observe() {}
  unobserve() {}
  disconnect() {}
  takeRecords() {
    return [];
  }
}
const g = globalThis as unknown as Record<string, unknown>;
g.ResizeObserver ??= NoopObserver;
g.IntersectionObserver ??= NoopObserver;
if (hasDom && !Element.prototype.scrollIntoView) Element.prototype.scrollIntoView = function scrollIntoView() {};

beforeEach(() => {
  media.reduceMotion = true;
  media.dark = false;
  if (!hasDom) return;
  localStorage.clear();
  document.documentElement.removeAttribute('data-theme');
});

afterEach(async () => {
  await endTestGeneration();
  if (hasDom) cleanup();
});
