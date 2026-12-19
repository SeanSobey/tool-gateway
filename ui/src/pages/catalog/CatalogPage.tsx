import { useMemo, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import { useTenant } from '../../api/ApiContext';
import { useCatalog, useMarkReviewed, useSetCommandEnabled } from '../../api/queries';
import type { CatalogCommand } from '../../api/types';
import { Drawer } from '../../components/Drawer';
import { PageHeader } from '../../components/Page';
import { SkeletonRows } from '../../components/Skeleton';
import { EmptyState, ErrorState } from '../../components/StateView';
import { useToast } from '../../components/Toast';
import { EMPTY_FILTERS, canEnable, contentFlags, filterCommands, isFiltered, needsReason, type CatalogFilters as Filters } from '../../lib/catalog';
import { packLabel } from '../../lib/format';
import { CatalogFilters } from './CatalogFilters';
import { CATALOG_TREE_ID, CatalogTree, branchIdsOf } from './CatalogTree';
import { CommandDetail, commandCaveats, freeFormWarning } from './CommandDetail';
import { ReasonDialog, type ReasonRequest } from './ReasonDialog';
import './Catalog.css';

export function CatalogPage() {
  const q = useCatalog();
  const { tenant, can } = useTenant();
  // The server is the authority; this only spares people a refusal they could predict.
  const lockedReason = can('tenant-admin') ? null : 'Only an administrator of this tenant can switch commands on or off.';
  const canReview = can('platform-admin');
  const [filters, setFilters] = useState<Filters>(EMPTY_FILTERS);
  const [params, setParams] = useSearchParams();
  const selectedId = params.get('command');
  const [request, setRequest] = useState<ReasonRequest | null>(null);
  const [busyId, setBusyId] = useState<string | null>(null);
  const setEnabled = useSetCommandEnabled();
  const markReviewed = useMarkReviewed();
  const toast = useToast();

  const all = useMemo(() => q.data ?? [], [q.data]);
  const shown = useMemo(() => filterCommands(all, filters), [all, filters]);
  // Both buttons act on the filtered tree, so they read the branches of what is shown.
  const [collapsed, setCollapsed] = useState<Set<string>>(new Set());
  const branchIds = useMemo(() => branchIdsOf(shown), [shown]);
  const nothingCollapsed = !branchIds.some((id) => collapsed.has(id));
  const everythingCollapsed = branchIds.every((id) => collapsed.has(id));
  const packs = useMemo(() => [...new Set(all.map((c) => c.pack_id))], [all]);
  const selected = all.find((c) => c.id === selectedId) ?? null;
  const tenantName = tenant?.name ?? 'this tenant';

  const open = (cmd: CatalogCommand) => setParams((p) => {
    const n = new URLSearchParams(p);
    n.set('command', cmd.id);
    return n;
  });
  const close = () => setParams((p) => {
    const n = new URLSearchParams(p);
    n.delete('command');
    return n;
  });

  const requestToggle = (cmd: CatalogCommand, next: boolean) => {
    if (lockedReason) {
      open(cmd);
      return;
    }
    if (next) {
      const check = canEnable(cmd);
      if (!check.ok) {
        open(cmd);
        return;
      }
    }
    const name = `${cmd.pack_id} ${cmd.path}`;
    setRequest({
      title: next ? `Enable ${name}` : `Disable ${name}`,
      summary: next ? (
        <>
          {cmd.free_form && (
            <p className="notice warn free-form-confirm" role="note">
              <b>Free-form: any query.</b> {freeFormWarning(cmd)}
            </p>
          )}
          {commandCaveats(cmd).length > 0 && (
            <p className="notice warn caveat-confirm" role="note">
              <b>Checks the project only.</b> {commandCaveats(cmd)[0]}
            </p>
          )}
          {needsReason(cmd) && (
            <p className="notice warn write-confirm" role="note">
              <b>Write command.</b> It changes something in the system it runs against. It needs writes switched on for {packLabel(cmd.pack_id)} at this
              core, a write entry on the whitelist for the target, and a reason of at least 8 characters, kept in the audit log.
              {contentFlags(cmd).length > 0 && ` ${contentFlags(cmd).map((f) => `${f.long} (up to ${f.content!.max_bytes} bytes)`).join(', ')} is content: its text is never logged.`}
            </p>
          )}
          <p>{`Agents in ${tenantName} whose policy, profile and scope allow it will be able to run ${name}. Policy and whitelists still apply.`}</p>
        </>
      ) : (
        `Every call to ${name} from ${tenantName} will be denied from now on.`
      ),
      confirmLabel: next ? 'Enable command' : 'Disable command',
      // D54: switching a reviewed read command is routine; a note is welcome, not demanded.
      // D149: enabling a write needs a reason of 8 or more characters (disabling stays optional).
      reason: next && needsReason(cmd) ? 'required' : 'optional',
      submit: async (reason) => {
        setBusyId(cmd.id);
        try {
          await setEnabled.mutateAsync({ cmd, enabled: next, reason });
          toast({ tone: 'good', title: `${next ? 'Enabled' : 'Disabled'} ${name}`, detail: `For ${tenantName}${reason ? ', with your note' : ''}.` });
        } finally {
          setBusyId(null);
        }
      },
    });
  };

  const requestReview = (cmd: CatalogCommand) => {
    const name = `${cmd.pack_id} ${cmd.path}`;
    setRequest({
      title: `Mark ${name} reviewed`,
      summary:
        cmd.review_state === 'new'
          ? `Confirm you have checked this new command's flags, risk and target. It stays disabled until someone enables it.`
          : `Confirm you have checked what changed in this command since its last review. It stays as it is until someone enables it.`,
      confirmLabel: 'Mark reviewed',
      reason: 'optional',
      submit: async (reason) => {
        await markReviewed.mutateAsync({ cmd, reason });
        toast({ tone: 'good', title: `${name} marked reviewed`, detail: 'It can now be enabled per tenant.' });
      },
    });
  };

  const awaiting = all.filter((c) => c.review_state === 'new' || c.review_state === 'changed').length;

  return (
    <div className="page">
      <PageHeader
        eyebrow={tenant?.name ?? 'Tenant'}
        title="Tool catalog"
        lead="Every command the gateway knows, grouped by integration. A command runs only when it is enabled here and policy allows it. New and changed commands need a review first. A write command also needs writes switched on for its integration at this core, and a reason when you enable it; execute and deploy commands are not available."
      />
      <CatalogFilters value={filters} onChange={setFilters} packs={packs} />

      <section className="panel" aria-labelledby="tree-h">
        <div className="panel-head">
          <h2 id="tree-h">Commands</h2>
          <p className="muted small" aria-live="polite">
            {q.data ? (
              <>
                Showing <b className="num">{shown.length}</b> of <b className="num">{all.length}</b>
                {awaiting > 0 && <> · {awaiting} awaiting review</>}
              </>
            ) : null}
          </p>
          {q.data && shown.length > 0 && (
            <div className="tree-actions" role="group" aria-label="Open or close every group">
              <button type="button" className="btn small" aria-controls={CATALOG_TREE_ID} disabled={nothingCollapsed} onClick={() => setCollapsed(new Set())}>
                Expand all
              </button>
              <button type="button" className="btn small" aria-controls={CATALOG_TREE_ID} disabled={everythingCollapsed} onClick={() => setCollapsed(new Set(branchIds))}>
                Collapse all
              </button>
            </div>
          )}
        </div>
        {q.data && shown.length > 0 && (
          <p className="tree-help muted small">
            Arrow keys move through the tree, Right and Left open and close, Enter opens a command, Tab reaches its switch.
          </p>
        )}
        {q.isLoading ? (
          <SkeletonRows rows={8} cols={4} label="Loading the catalog" />
        ) : q.error ? (
          <ErrorState error={q.error} what="the catalog" onRetry={() => void q.refetch()} />
        ) : all.length === 0 ? (
          <EmptyState title="The catalog is empty">
            No packs are loaded. Commands appear here once the core has read a pack's grammar.
          </EmptyState>
        ) : shown.length === 0 ? (
          <EmptyState
            kind="search"
            title="No commands match these filters"
            action={
              isFiltered(filters) && (
                <button type="button" className="btn small" onClick={() => setFilters(EMPTY_FILTERS)}>
                  Clear filters
                </button>
              )
            }
          >
            Try fewer filters, or search for part of a command such as “list”.
          </EmptyState>
        ) : (
          <CatalogTree commands={shown} collapsed={collapsed} onCollapsedChange={setCollapsed} selectedId={selectedId} onOpen={open} onToggle={requestToggle} busyId={busyId} lockedReason={lockedReason} />
        )}
      </section>

      <Drawer
        open={!!selected}
        onClose={close}
        eyebrow={selected ? `${packLabel(selected.pack_id)} · command` : undefined}
        title={selected ? <code className="title-code">{`${selected.pack_id} ${selected.path}`}</code> : ''}
        width={620}
      >
        {selected && (
          <CommandDetail cmd={selected} onToggle={requestToggle} onReview={requestReview} lockedReason={lockedReason} canReview={canReview} />
        )}
      </Drawer>
      <ReasonDialog request={request} onClose={() => setRequest(null)} />
    </div>
  );
}
