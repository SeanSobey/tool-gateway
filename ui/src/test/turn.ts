/**
 * One event-loop turn for tests that count turns instead of milliseconds.
 *
 * The turn ends when a setTimeout(0) fires, as it always has: every timer queued before it
 * (React Query's notices, the mock client's zero latency, a fake fetch's answer) has run
 * first, in the order Node keeps timers. What this adds is that the event loop is never
 * left idle while that timer is due. An idle Node event loop on Windows sleeps until the
 * next system timer tick, about 15.6 ms, to fire a 1 ms timer, so a test that waits a few
 * dozen turns spent most of its time asleep, and longer on a busy machine. Here a chain
 * of setImmediate callbacks keeps the loop polling until the timer fires, then stops.
 * Which timers run before the turn ends, and in what order, does not change; only the
 * sleep goes.
 *
 * setImmediate is Node's; the test environments (jsdom and node) both have it. Without
 * it, the turn is a plain setTimeout(0).
 */
const immediate = (globalThis as unknown as { setImmediate?: (cb: () => void) => unknown }).setImmediate;

export function nextTurn(): Promise<void> {
  return new Promise<void>((resolve) => {
    let fired = false;
    setTimeout(() => {
      fired = true;
      resolve();
    }, 0);
    if (!immediate) return;
    const spin = () => {
      if (!fired) immediate(spin);
    };
    immediate(spin);
  });
}
