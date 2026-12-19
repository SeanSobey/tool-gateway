/**
 * Keeps one test's settle() loops from running into the next test.
 *
 * When a test fails or times out while settle() is waiting, the loop would otherwise keep
 * calling act() while the next test renders. React cannot handle overlapping act() scopes:
 * effects stop flushing, and every later test fails ("overlapping act() calls"). So after
 * each test, setup.ts bumps the generation, which makes running loops stop at their next
 * turn, and waits for them to finish before the next test starts.
 */
let generation = 0;
const running = new Set<Promise<unknown>>();

export function currentGeneration(): number {
  return generation;
}

export function trackWait<T>(p: Promise<T>): Promise<T> {
  running.add(p);
  const done = () => running.delete(p);
  p.then(done, done);
  return p;
}

export async function endTestGeneration(): Promise<void> {
  generation += 1;
  await Promise.allSettled([...running]);
}
