import { act, cleanup, render, screen } from '@testing-library/react';
import { QueryClient, notifyManager } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import { App } from '../App';
import { AppProviders } from '../AppProviders';
import { MockApiClient } from '../api/mock/mockClient';
import type { Brand } from '../brand/brand';
import { currentGeneration, trackWait } from './generation';
import { nextTurn } from './turn';

export function makeMock() {
  return new MockApiClient({ latency: [0, 0], liveTraffic: false });
}

/**
 * React Query tells components about an answer in a later task (setTimeout 0), after the
 * query itself has stopped fetching. Until that notice is delivered, the components have
 * not re-rendered and have not started the requests the answer leads to (who you are,
 * then the tenant list, then the page's own data), so the app is still busy. The
 * scheduler below is React Query's own (setTimeout 0); it only counts what is waiting.
 */
let undeliveredNotices = 0;
notifyManager.setScheduler((cb) => {
  undeliveredNotices += 1;
  setTimeout(() => {
    undeliveredNotices -= 1;
    cb();
  }, 0);
});

function busy(qc: QueryClient, client: MockApiClient): boolean {
  return undeliveredNotices > 0 || client.pending > 0 || qc.isFetching() > 0 || qc.isMutating() > 0;
}

/**
 * Waits for the app to finish talking to the mock client and for React to render the
 * result. It counts event-loop turns (nextTurn() in turn.ts), not milliseconds, so machine
 * speed cannot end it early. It needs a positive signal: when `minAnswers` is set, at least that many
 * requests must have been answered since `since` (a count taken before the action, so an
 * answer that arrives before settle() is called still counts) before "nothing pending" counts, so it
 * cannot return before the first request has even started. It then needs three quiet
 * turns in a row, because an answer can start follow-up requests (the tenant list, then
 * the page's own queries).
 */
export function settle(qc: QueryClient, client: MockApiClient, opts: SettleOptions = {}): Promise<void> {
  return trackWait(settleLoop(qc, client, opts));
}

interface SettleOptions {
  since?: number;
  minAnswers?: number;
  maxTurns?: number;
}

async function settleLoop(
  qc: QueryClient,
  client: MockApiClient,
  { since = client.answered, minAnswers = 0, maxTurns = 300 }: SettleOptions,
): Promise<void> {
  const start = since;
  const myGeneration = currentGeneration();
  let quiet = 0;
  for (let i = 0; i < maxTurns; i++) {
    if (currentGeneration() !== myGeneration) throw new Error('settle(): the test that started this wait has already ended');
    await act(async () => {
      await nextTurn();
    });
    const enough = client.answered - start >= minAnswers;
    if (enough && !busy(qc, client)) {
      quiet += 1;
      if (quiet >= 3) return;
    } else {
      quiet = 0;
    }
  }
  throw new Error(
    `settle(): not settled after ${maxTurns} turns (answered ${client.answered - start}, wanted ${minAnswers}; ` +
      `pending ${client.pending}, fetching ${qc.isFetching()}, mutating ${qc.isMutating()})`,
  );
}

/** Renders the whole app at `path` against a fresh, instant mock client, and waits for its data. */
export async function renderApp(path = '/', client: MockApiClient = makeMock(), brand?: Brand) {
  const qc = new QueryClient({
    defaultOptions: {
      queries: { retry: false, refetchOnWindowFocus: false, staleTime: Infinity },
      mutations: { retry: false },
    },
  });
  const before = client.answered;
  const utils = render(
    <AppProviders client={client} mock={client} queryClient={qc} liveIntervalMs={false} brand={brand}>
      <MemoryRouter initialEntries={[path]}>
        <App />
      </MemoryRouter>
    </AppProviders>,
  );
  // Every screen loads who the person is first, so at least one answer must arrive.
  await settle(qc, client, { since: before, minAnswers: 1 });
  /** Call before an action; await the result after it to wait for the requests it makes. */
  const mark = () => {
    const since = client.answered;
    return (minAnswers = 1) => settle(qc, client, { since, minAnswers });
  };
  return { ...utils, client, qc, mark, settle: () => settle(qc, client) };
}

/**
 * Renders the app once and queries it by role, then removes it. The first render and
 * the first role query in a worker pay one-off costs (module code paths compiled on first
 * use, jsdom's default styles, the role tables in @testing-library/dom). Test files call
 * this at the top level, during collection, so those costs never land inside the first
 * test and count against its time limit.
 */
export async function warmUp(): Promise<void> {
  await renderApp('/catalog');
  screen.getAllByRole('link');
  screen.getAllByRole('treeitem');
  screen.getByRole('navigation', { name: 'Areas' });
  cleanup();
}