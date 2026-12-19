import { motion } from 'motion/react';
import { useId, useState } from 'react';
import { useTenant } from '../../api/ApiContext';
import { ApiError } from '../../api/client';
import { plainError } from '../../api/errors';
import { useSyncTools, useToolStore } from '../../api/queries';
import type { ToolAction, ToolEntry, ToolState, ToolsSyncResult } from '../../api/types';
import { Badge } from '../../components/Badge';
import { ReasonDialog, type ReasonRequest } from '../../components/FormDialog';
import { Icon } from '../../components/Icon';
import { PageHeader } from '../../components/Page';
import { SkeletonRows } from '../../components/Skeleton';
import { EmptyState, ErrorState } from '../../components/StateView';
import { useToast } from '../../components/Toast';
import { packLabel, type Tone } from '../../lib/format';
import { DUR, EASE_OUT, Presence, reducedMotionNow } from '../../lib/motion';
import './ToolStorePage.css';

// The tool store: every entry of the reviewed lock file and its state, from the sync
// route's dry run, and the sync itself. Nothing here adds a version, edits the lock file or
// names a URL to install from: the route takes only a reason and dry_run (threat model A11).

const STATE_LABEL: Record<ToolState, string> = { declared: 'Declared', installed: 'Installed', failed: 'Failed', other_platform: 'Other platform' };
const STATE_TONE: Record<ToolState, Tone> = { declared: 'neutral', installed: 'good', failed: 'crit', other_platform: 'outline' };
const ACTION_LABEL: Record<ToolAction, string> = { installed: 'Installed', failed: 'Failed', none: 'No change' };
const ACTION_TONE: Record<ToolAction, Tone> = { installed: 'good', failed: 'crit', none: 'outline' };

/** The refusals of the sync route that say something about the lock file or the store, not about the request. */
const TOOL_REFUSALS = new Set(['no_lock_file', 'lock_file_invalid', 'sync_in_progress', 'platform_not_supported']);

function toolRefusal(error: unknown): ApiError | null {
  return error instanceof ApiError && TOOL_REFUSALS.has(error.code) ? error : null;
}

const entryName = (e: Pick<ToolEntry, 'pack' | 'version' | 'platform'>) => `${e.pack} ${e.version} ${e.platform}`;

type Outcome = { kind: 'done'; result: ToolsSyncResult } | { kind: 'refused'; error: ApiError };

export function ToolStorePage() {
  const { isPlatformAdmin } = useTenant();
  if (!isPlatformAdmin) {
    return (
      <div className="page">
        <PageHeader eyebrow="Whole gateway" title="Tool store" />
        <div className="panel">
          <EmptyState title="Platform administrators only">
            The tool store holds the backend versions the whole gateway runs. Only a platform administrator can see it and sync it.
          </EmptyState>
        </div>
      </div>
    );
  }
  return <ToolStore />;
}

function ToolStore() {
  const q = useToolStore();
  const sync = useSyncTools();
  const toast = useToast();
  const [request, setRequest] = useState<ReasonRequest | null>(null);
  const [outcome, setOutcome] = useState<Outcome | null>(null);
  const listRefusal = toolRefusal(q.error);
  const data = q.data;

  const askSync = () => {
    const mine = data?.entries.filter((e) => e.state === 'declared' || e.state === 'failed') ?? [];
    setRequest({
      title: 'Sync the tool store',
      summary: (
        <>
          <p>
            The gateway reads the lock file again and installs every entry for {data ? <code>{data.platform}</code> : 'this machine'} that is not installed
            yet
            {mine.length > 0 ? `: ${mine.map((e) => `${e.pack} ${e.version}`).join(', ')}` : ''}. Each archive’s SHA-256 is checked before anything is
            unpacked, and an installed version is never replaced.
          </p>
          <p>Versions the lock file no longer lists are retired; their folders stay. The sync is kept in the audit log as tools.sync.</p>
        </>
      ),
      confirmLabel: 'Sync now',
      submit: async (reason) => {
        try {
          const result = await sync.mutateAsync(reason);
          setOutcome({ kind: 'done', result });
          const s = summarise(result);
          toast({ tone: s.failed ? 'crit' : 'good', title: 'Tool store synced', detail: s.text });
        } catch (err) {
          // A refusal about the lock file or the store: the dialog cannot fix it, so it is
          // shown on the screen. Anything else (a reason, a role) stays in the dialog.
          const r = toolRefusal(err);
          if (!r) throw err;
          setOutcome({ kind: 'refused', error: r });
        }
      },
    });
  };

  return (
    <div className="page">
      <PageHeader
        eyebrow="Whole gateway"
        title="Tool store"
        lead="Backend versions the gateway installs into its own store, one folder per version, so connections can pin different versions of one backend side by side."
        actions={
          <button type="button" className="btn primary" onClick={askSync} disabled={sync.isPending || !!request}>
            <Icon name="refresh" /> {sync.isPending ? 'Syncing…' : 'Sync the tool store'}
          </button>
        }
      />
      <div className="notice info tools-only-lock" role="note">
        <Icon name="lock" />
        <span>Versions come only from the reviewed lock file in the repository: nothing here can add a version, change the file or install from anywhere else.</span>
      </div>

      <Presence initial={false}>
        {outcome && (
          <motion.div
            key={outcome.kind === 'done' ? `done-${outcome.result.lock_sha256}-${outcome.result.entries.length}` : `refused-${outcome.error.code}`}
            initial={reducedMotionNow() ? false : { opacity: 0, y: 6 }}
            animate={{ opacity: 1, y: 0 }}
            transition={{ duration: DUR.base, ease: EASE_OUT }}
          >
            {outcome.kind === 'done' ? (
              <SyncResult result={outcome.result} onClose={() => setOutcome(null)} />
            ) : (
              <Refusal error={outcome.error} title="The sync was refused" onClose={() => setOutcome(null)} />
            )}
          </motion.div>
        )}
      </Presence>

      {q.isLoading ? (
        <div className="panel">
          <SkeletonRows rows={6} cols={6} label="Loading the lock file" />
        </div>
      ) : listRefusal ? (
        <Refusal error={listRefusal} title="The lock file cannot be listed" onRetry={() => void q.refetch()} busy={q.isFetching} />
      ) : q.error || !data ? (
        <div className="panel">
          <ErrorState error={q.error} what="the tool store" onRetry={() => void q.refetch()} />
        </div>
      ) : (
        <>
          <LockFile data={data} />
          <Entries entries={data.entries} platform={data.platform} />
          <Retired retired={data.retired} />
        </>
      )}
      <ReasonDialog request={request} onClose={() => setRequest(null)} />
    </div>
  );
}

function summarise(r: ToolsSyncResult) {
  const installed = r.entries.filter((e) => e.action === 'installed').length;
  const failed = r.entries.filter((e) => e.action === 'failed').length;
  const parts = [`${installed} installed`, `${failed} failed`, `${r.retired.length} retired`];
  return { installed, failed, text: `${parts.join(', ')}.` };
}

/** What a sync did to every entry. */
function SyncResult({ result, onClose }: { result: ToolsSyncResult; onClose: () => void }) {
  const id = useId();
  const s = summarise(result);
  return (
    <section className={`panel tools-result ${s.failed ? 'has-failed' : ''}`} role="status" aria-labelledby={`${id}-h`}>
      <div className="panel-head">
        <div>
          <h2 id={`${id}-h`}>Sync result</h2>
          <p className="muted small">Sync finished: {s.text}</p>
        </div>
        <button type="button" className="btn ghost small" onClick={onClose}>
          Close
        </button>
      </div>
      <ul className="tools-result-list">
        {result.entries.map((e) => {
          const other = e.state === 'other_platform';
          return (
            <li key={entryName(e)} aria-label={`${entryName(e)}: ${other ? 'not for this machine' : ACTION_LABEL[e.action].toLowerCase()}`}>
              <span>
                <b>{packLabel(e.pack)}</b> <code>{e.version}</code> <span className="muted small">{e.platform}</span>
              </span>
              {other ? <Badge tone="outline">Not for this machine</Badge> : <Badge tone={ACTION_TONE[e.action]}>{ACTION_LABEL[e.action]}</Badge>}
              {e.action === 'failed' && e.reason && <span className="tools-reason err-text small">{e.reason}</span>}
            </li>
          );
        })}
        {result.retired.map((r) => (
          <li key={r.backend_version_id} aria-label={`${r.pack} ${r.version}: retired`}>
            <span>
              <b>{packLabel(r.pack)}</b> <code>{r.version}</code> <span className="muted small">{r.backend_version_id}</span>
            </span>
            <Badge tone="warn">Retired</Badge>
            <span className="muted small">No longer in the lock file; its folder stays.</span>
          </li>
        ))}
      </ul>
    </section>
  );
}

/** A refusal about the lock file or the store, in plain words; a lock file's mistakes as the server lists them. */
function Refusal({ error, title, onRetry, onClose, busy }: { error: ApiError; title: string; onRetry?: () => void; onClose?: () => void; busy?: boolean }) {
  const id = useId();
  return (
    <section className="panel tools-refusal" role="alert" aria-labelledby={`${id}-h`}>
      <div className="panel-head">
        <h2 id={`${id}-h`}>{title}</h2>
        <div className="tools-refusal-actions">
          {onRetry && (
            <button type="button" className="btn small" onClick={onRetry} disabled={busy}>
              <Icon name="refresh" /> Check again
            </button>
          )}
          {onClose && (
            <button type="button" className="btn ghost small" onClick={onClose}>
              Close
            </button>
          )}
        </div>
      </div>
      <div className="panel-body tools-refusal-body">
        <p>{plainError(error.code) ?? error.message}</p>
        {error.code === 'lock_file_invalid' && (
          <pre className="tools-problems" aria-label="What the gateway found in the lock file">
            {error.message}
          </pre>
        )}
      </div>
    </section>
  );
}

function LockFile({ data }: { data: ToolsSyncResult }) {
  const id = useId();
  const count = (s: ToolState) => data.entries.filter((e) => e.state === s).length;
  const parts = (['installed', 'declared', 'failed', 'other_platform'] as const)
    .filter((s) => count(s) > 0)
    .map((s) => `${count(s)} ${s === 'other_platform' ? 'for another platform' : s}`);
  return (
    <section className="panel" aria-labelledby={`${id}-h`}>
      <div className="panel-head">
        <h2 id={`${id}-h`}>Lock file</h2>
        <span className="muted small">
          {data.entries.length} {data.entries.length === 1 ? 'entry' : 'entries'}
          {parts.length ? `: ${parts.join(', ')}` : ''}
        </span>
      </div>
      <dl className="kv tools-lock">
        <dt>Path</dt>
        <dd>
          <code className="tools-break">{data.lock_file}</code>
        </dd>
        <dt>SHA-256</dt>
        <dd>
          <Hash value={data.lock_sha256} what="the lock file" />
        </dd>
        <dt>This machine</dt>
        <dd>
          <code>{data.platform}</code> <span className="muted small">Only its entries are installed.</span>
        </dd>
      </dl>
    </section>
  );
}

/** A SHA-256, shortened; the whole value on hover and with the copy button. */
function Hash({ value, what }: { value: string; what: string }) {
  const [copied, setCopied] = useState(false);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(value);
      setCopied(true);
    } catch {
      setCopied(false);
    }
  };
  return (
    <span className="tools-hash">
      <code title={value}>
        {value.slice(0, 12)}…
      </code>
      <button type="button" className="btn ghost small" onClick={() => void copy()} aria-label={`Copy the SHA-256 of ${what}`}>
        <Icon name={copied ? 'check' : 'file'} /> {copied ? 'Copied' : 'Copy'}
      </button>
    </span>
  );
}

function Entries({ entries, platform }: { entries: ToolEntry[]; platform: string }) {
  const id = useId();
  return (
    <section className="panel" aria-labelledby={`${id}-h`}>
      <div className="panel-head">
        <h2 id={`${id}-h`}>Entries</h2>
        <span className="muted small">In the lock file’s order</span>
      </div>
      {entries.length === 0 ? (
        <EmptyState kind="quiet" title="The lock file lists no versions">
          Add a version to the lock file in a reviewed change to the repository, then sync.
        </EmptyState>
      ) : (
        <div className="tablewrap">
          <table className="data tools-table">
            <caption className="sr-only">Entries of the lock file, in its order, with each one’s state</caption>
            <thead>
              <tr>
                <th scope="col">Integration</th>
                <th scope="col">Version</th>
                <th scope="col">Platform</th>
                <th scope="col">State</th>
                <th scope="col">Source</th>
                <th scope="col">Archive SHA-256</th>
                <th scope="col">Installed at</th>
              </tr>
            </thead>
            <tbody>
              {entries.map((e) => (
                <tr key={entryName(e)} aria-label={entryName(e)}>
                  <td>
                    <b>{packLabel(e.pack)}</b>
                    <div className="muted small">
                      <code>{e.pack}</code>
                    </div>
                  </td>
                  <td>
                    <code>{e.version}</code>
                    <div className="muted small">tool store</div>
                    {e.backend_version_id && <div className="muted small mono">{e.backend_version_id}</div>}
                  </td>
                  <td className="nowrap">
                    <code>{e.platform}</code>
                    {e.platform === platform && <div className="muted small">this machine</div>}
                  </td>
                  <td>
                    <Badge tone={STATE_TONE[e.state]}>{STATE_LABEL[e.state]}</Badge>
                    {e.state === 'declared' && <div className="muted small">Not installed yet</div>}
                    {e.state === 'failed' && e.reason && <div className="tools-reason err-text small">{e.reason}</div>}
                  </td>
                  <td>
                    <code className="small tools-break">{e.url}</code>
                    <div className="muted small">
                      {e.unpack === 'file' ? 'a bare file' : e.unpack}, starts <code>{e.executable}</code>
                    </div>
                  </td>
                  <td>
                    <Hash value={e.sha256} what={entryName(e)} />
                  </td>
                  <td>{e.install_path ? <code className="small tools-break">{e.install_path}</code> : <span className="muted">—</span>}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}

/**
 * Retired versions: store versions the lock file no longer lists (their folders stay). The
 * list route (a dry run) gives every one: those retired earlier, at a sync or when the core
 * started, and, marked pending, those the next sync will retire.
 */
function Retired({ retired }: { retired: ToolsSyncResult['retired'] }) {
  const id = useId();
  return (
    <section className="panel" aria-labelledby={`${id}-h`}>
      <div className="panel-head">
        <h2 id={`${id}-h`}>Retired versions</h2>
        <span className="muted small">No longer in the lock file. Their folders stay; connections pinned to one are refused.</span>
      </div>
      {retired.length === 0 ? (
        <p className="muted small tools-none">None.</p>
      ) : (
        <ul className="tools-retired">
          {retired.map((r) => (
            <li key={r.backend_version_id} aria-label={`${r.pack} ${r.version}: ${r.pending ? 'retired at the next sync' : 'retired'}`}>
              <b>{packLabel(r.pack)}</b> <code>{r.version}</code> <span className="muted small mono">{r.backend_version_id}</span>
              {r.pending ? <Badge tone="warn">Retired at the next sync</Badge> : <Badge tone="outline">Retired</Badge>}
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}
