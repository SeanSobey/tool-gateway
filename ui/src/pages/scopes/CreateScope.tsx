import { motion } from 'motion/react';
import { useId, useMemo, useRef, useState } from 'react';
import { useTenant } from '../../api/ApiContext';
import { useCreateScope } from '../../api/queries';
import type { ScopeCreate, ScopeCreated } from '../../api/types';
import { Dialog } from '../../components/Dialog';
import { Field, FormDialog } from '../../components/FormDialog';
import { Icon } from '../../components/Icon';
import { packLabel } from '../../lib/format';
import { DUR, EASE_OUT, reducedMotionNow } from '../../lib/motion';
import { validateCommandPattern, validateTargetPattern } from '../../lib/policy';
import { usePolicyContext } from '../policies/shared';

const TTLS = [
  { v: 900, label: '15 minutes' },
  { v: 1800, label: '30 minutes' },
  { v: 3600, label: '1 hour (default)' },
  { v: 4 * 3600, label: '4 hours' },
  { v: 12 * 3600, label: '12 hours' },
];

interface CmdRow {
  pack: string;
  pattern: string;
}
interface TargetRow {
  pack: string;
  kind: string;
  pattern: string;
  /** The site a project or space pattern is in (D56); unused for a primary kind. */
  parent: string;
}

/**
 * Creates a scope from this browser's session, then shows its token once. The token lives
 * only in this component's state while the dialog is open: it is never stored, cached,
 * logged or shown again.
 */
export function CreateScope({ onClose }: { onClose: () => void }) {
  const [created, setCreated] = useState<ScopeCreated | null>(null);
  // The form closes itself after a successful submit; then the token takes its place.
  const createdRef = useRef(false);
  if (created) {
    return (
      <TokenOnce
        created={created}
        onClose={() => {
          setCreated(null);
          onClose();
        }}
      />
    );
  }
  return (
    <ScopeForm
      onClose={() => {
        if (!createdRef.current) onClose();
      }}
      onCreated={(c) => {
        createdRef.current = true;
        setCreated(c);
      }}
    />
  );
}

function ScopeForm({ onClose, onCreated }: { onClose: () => void; onCreated: (c: ScopeCreated) => void }) {
  const id = useId();
  const { tenantId } = useTenant();
  const owner = useMemo(() => ({ kind: 'tenant' as const, tenantId: tenantId ?? '' }), [tenantId]);
  const ctx = usePolicyContext(owner);
  const create = useCreateScope();
  const firstPack = ctx.packs[0]?.id ?? 'glab';
  const [commands, setCommands] = useState<CmdRow[]>([{ pack: firstPack, pattern: '' }]);
  const [targets, setTargets] = useState<TargetRow[]>([]);
  const [env, setEnv] = useState('');
  const [ttl, setTtl] = useState(3600);
  const [maxCalls, setMaxCalls] = useState('100');
  const targetPacks = ctx.packs.filter((p) => p.target_kinds.length > 0);

  const setCmd = (i: number, patch: Partial<CmdRow>) => setCommands((xs) => xs.map((x, j) => (j === i ? { ...x, ...patch } : x)));
  const setTgt = (i: number, patch: Partial<TargetRow>) => setTargets((xs) => xs.map((x, j) => (j === i ? { ...x, ...patch } : x)));

  const validate = () => {
    if (commands.length === 0) return 'Name at least one command.';
    for (const c of commands) {
      const e = validateCommandPattern(c.pattern);
      if (e) return `${c.pack}: ${e}`;
    }
    for (const t of targets) {
      const parentKind = ctx.parentKindOf(t.pack, t.kind);
      if (parentKind) {
        // A project or space: the gateway checks its key; it needs its site.
        if (!t.parent.trim()) return `${t.pack} ${t.kind}: name the ${parentKind} it is in.`;
        if (!t.pattern) return `${t.pack} ${t.kind}: give * or one ${t.kind} key.`;
        continue;
      }
      const e = validateTargetPattern(t.pattern, t.kind);
      if (e) return `${t.pack} ${t.kind}: ${e}`;
    }
    const n = Number(maxCalls);
    if (!Number.isInteger(n) || n < 1 || n > 1_000_000) return 'The call budget is a whole number from 1 to 1,000,000.';
    return null;
  };

  return (
    <FormDialog
      open
      wide
      onClose={onClose}
      title="New scope"
      summary="Everything here is checked against your session: commands your policies allow and the tenant enabled, targets on your whitelists. Anything wider is refused whole."
      confirmLabel="Create scope"
      reason="optional"
      validate={validate}
      onSubmit={async (reason) => {
        const body: ScopeCreate = {
          commands: commands.map((c) => ({ pack: c.pack, command_pattern: c.pattern })),
          ttl_seconds: ttl,
          max_calls: Number(maxCalls),
          ...(targets.length
            ? {
                targets: targets.map((t) => ({
                  pack: t.pack,
                  target_kind: t.kind,
                  pattern: t.pattern,
                  ...(ctx.parentKindOf(t.pack, t.kind) ? { parent_target: t.parent.trim() } : {}),
                })),
              }
            : {}),
          ...(env ? { environment: env } : {}),
          ...(reason ? { reason } : {}),
        };
        onCreated(await create(body));
      }}
    >
      <fieldset className="scope-rows span-2">
        <legend className="label">Commands</legend>
        {commands.map((c, i) => (
          <div className="scope-row-edit" key={i}>
            <select className="input" aria-label={`Integration of command ${i + 1}`} value={c.pack} onChange={(e) => setCmd(i, { pack: e.target.value })}>
              {ctx.packs.map((p) => (
                <option key={p.id} value={p.id}>
                  {packLabel(p.id)} ({p.id})
                </option>
              ))}
            </select>
            <input
              className="input mono"
              aria-label={`Command pattern ${i + 1}`}
              value={c.pattern}
              placeholder="mr view, or mr *"
              list={`${id}-paths-${i}`}
              onChange={(e) => setCmd(i, { pattern: e.target.value })}
              spellCheck={false}
              autoComplete="off"
              data-autofocus={i === 0 ? true : undefined}
            />
            <datalist id={`${id}-paths-${i}`}>
              {ctx.commandsOf(c.pack).map((p) => (
                <option key={p} value={p} />
              ))}
            </datalist>
            <button type="button" className="btn ghost small" aria-label={`Remove command ${i + 1}`} disabled={commands.length === 1} onClick={() => setCommands((xs) => xs.filter((_, j) => j !== i))}>
              <Icon name="close" />
            </button>
          </div>
        ))}
        <button type="button" className="btn small" onClick={() => setCommands((xs) => [...xs, { pack: firstPack, pattern: '' }])}>
          Add a command
        </button>
      </fieldset>
      <fieldset className="scope-rows span-2">
        <legend className="label">Targets (optional)</legend>
        <p className="field-hint">
          Without targets for an integration, the session’s whitelists apply in full. A target inside another (a Jira project or Confluence
          space in its site, a Teams channel in its team) names its parent, and the scope must list that parent too.
        </p>
        {targets.map((t, i) => {
          const kinds = targetPacks.find((p) => p.id === t.pack)?.target_kinds ?? [];
          const parentKind = ctx.parentKindOf(t.pack, t.kind);
          return (
            <div className={`scope-row-edit ${parentKind ? 'four' : 'three'}`} key={i}>
              <select
                className="input"
                aria-label={`Integration of target ${i + 1}`}
                value={t.pack}
                onChange={(e) => setTgt(i, { pack: e.target.value, kind: targetPacks.find((p) => p.id === e.target.value)?.target_kinds[0] ?? '' })}
              >
                {targetPacks.map((p) => (
                  <option key={p.id} value={p.id}>
                    {packLabel(p.id)}
                  </option>
                ))}
              </select>
              <select className="input" aria-label={`Target kind ${i + 1}`} value={t.kind} onChange={(e) => setTgt(i, { kind: e.target.value })}>
                {kinds.map((k) => {
                  const pk = ctx.parentKindOf(t.pack, k);
                  return (
                    <option key={k} value={k}>
                      {k}
                      {pk ? ` (inside a ${pk})` : ''}
                    </option>
                  );
                })}
              </select>
              {parentKind && (
                <input
                  className="input mono"
                  aria-label={`Parent ${parentKind} of target ${i + 1}`}
                  value={t.parent}
                  placeholder={ctx.exampleOf(t.pack, parentKind, 'jira.example.test')}
                  onChange={(e) => setTgt(i, { parent: e.target.value })}
                  spellCheck={false}
                  autoComplete="off"
                />
              )}
              <input
                className="input mono"
                aria-label={`Target pattern ${i + 1}`}
                value={t.pattern}
                placeholder={parentKind ? `${ctx.exampleOf(t.pack, t.kind, t.kind === 'space' ? 'ENG' : 'PROJ')}, or *` : 'group/project'}
                onChange={(e) => setTgt(i, { pattern: e.target.value })}
                spellCheck={false}
              />
              <button type="button" className="btn ghost small" aria-label={`Remove target ${i + 1}`} onClick={() => setTargets((xs) => xs.filter((_, j) => j !== i))}>
                <Icon name="close" />
              </button>
            </div>
          );
        })}
        <button
          type="button"
          className="btn small"
          onClick={() => setTargets((xs) => [...xs, { pack: targetPacks[0]?.id ?? 'glab', kind: targetPacks[0]?.target_kinds[0] ?? 'repository', pattern: '', parent: '' }])}
        >
          Add a target
        </button>
      </fieldset>
      <Field
        label="Environment"
        htmlFor={`${id}-env`}
        hint={`Applies to integrations with environments (${ctx.packs.filter((p) => p.has_environments).map((p) => packLabel(p.id)).join(', ') || 'none loaded'}); requests must be in it.`}
      >
        <select id={`${id}-env`} className="input" value={env} onChange={(e) => setEnv(e.target.value)}>
          <option value="">Any</option>
          {ctx.environments.map((e) => (
            <option key={e.id} value={e.id}>
              {e.label}
            </option>
          ))}
        </select>
      </Field>
      <Field label="Lives for" htmlFor={`${id}-ttl`} hint="Never past your session’s end.">
        <select id={`${id}-ttl`} className="input" value={ttl} onChange={(e) => setTtl(Number(e.target.value))}>
          {TTLS.map((t) => (
            <option key={t.v} value={t.v}>
              {t.label}
            </option>
          ))}
        </select>
      </Field>
      <Field label="Call budget" htmlFor={`${id}-calls`} hint="Calls the subagent may make. Default 100.">
        <input id={`${id}-calls`} className="input" inputMode="numeric" value={maxCalls} onChange={(e) => setMaxCalls(e.target.value)} />
      </Field>
    </FormDialog>
  );
}

/** Shows a new scope's token this once, with a copy button and the TG_SCOPE line. */
function TokenOnce({ created, onClose }: { created: ScopeCreated; onClose: () => void }) {
  const [copied, setCopied] = useState<'token' | 'sh' | 'ps' | null>(null);
  const sh = `export TG_SCOPE=${created.token}`;
  const ps = `$env:TG_SCOPE = '${created.token}'`;
  const copy = async (what: 'token' | 'sh' | 'ps', text: string) => {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(what);
    } catch {
      setCopied(null);
    }
  };
  return (
    <Dialog open onClose={onClose} title="Scope created: copy its token now" wide>
      <motion.div
        className="token-once"
        initial={reducedMotionNow() ? false : { opacity: 0, y: 6 }}
        animate={{ opacity: 1, y: 0 }}
        transition={{ duration: DUR.base, ease: EASE_OUT }}
      >
        <div className="notice warn" role="note">
          <Icon name="alert" />
          <span>
            This is the only time the token is shown. The gateway keeps only its hash, and this page does not keep it: once you close this, it is
            gone. Hand it to the subagent, not to a file.
          </span>
        </div>
        <div className="token-line">
          <span className="eyebrow">Scope token for {created.scope.id}</span>
          <code className="token-value">{created.token}</code>
          <button type="button" className="btn small" onClick={() => void copy('token', created.token)}>
            <Icon name={copied === 'token' ? 'check' : 'file'} /> {copied === 'token' ? 'Copied' : 'Copy token'}
          </button>
        </div>
        <div className="token-line">
          <span className="eyebrow">For the subagent’s shell (bash)</span>
          <code className="token-value">{sh}</code>
          <button type="button" className="btn small" onClick={() => void copy('sh', sh)}>
            {copied === 'sh' ? 'Copied' : 'Copy line'}
          </button>
        </div>
        <div className="token-line">
          <span className="eyebrow">PowerShell</span>
          <code className="token-value">{ps}</code>
          <button type="button" className="btn small" onClick={() => void copy('ps', ps)}>
            {copied === 'ps' ? 'Copied' : 'Copy line'}
          </button>
        </div>
        <p className="muted small">
          {created.scope.max_calls} calls, until {new Date(created.scope.expires_at).toUTCString()}. With TG_SCOPE set, tg sends this token and nothing else.
        </p>
        <div className="btnrow form-actions">
          <button type="button" className="btn primary" onClick={onClose}>
            I have copied it
          </button>
        </div>
      </motion.div>
    </Dialog>
  );
}
