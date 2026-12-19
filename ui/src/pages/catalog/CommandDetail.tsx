import { motion } from 'motion/react';
import { reducedMotionNow } from '../../lib/motion';
import { Presence } from '../../lib/motion';
import { useId } from 'react';
import type { ArgumentSpec, CatalogCommand, FlagSpec } from '../../api/types';
import { Badge, OperationBadge, ReviewBadge, RiskBadge } from '../../components/Badge';
import { Icon } from '../../components/Icon';
import { Switch } from '../../components/Switch';
import { canEnable, canMarkReviewed, contentText, isEnabled } from '../../lib/catalog';
import { formatDate, formatTime, packLabel } from '../../lib/format';
import { DUR } from '../../lib/motion';
import { secondarySummary, sourceFlag } from '../../lib/targets';

/**
 * A target source in words. `flag:<name>` names the flag whose key (`FlagSpec.name`) is
 * `<name>`, shown by its real long name; a key that matches no flag of the command is shown
 * as the raw source, never as a flag name made up from the key.
 */
export function describeSource(s: string, cmd: Pick<CatalogCommand, 'schema'>): string {
  const [kind, name] = s.split(':');
  switch (kind) {
    case 'flag': {
      const flag = sourceFlag(cmd, s);
      return flag ? `the ${flag.long} flag` : s;
    }
    case 'argument':
      return `the ${name} argument`;
    case 'hint':
      return name === 'git_remote'
        ? "the client's git remote (a hint, checked like a flag)"
        : name === 'git_branch'
          ? "the client's current branch (a hint)"
          : `the client hint ${name}`;
    case 'scope':
      return `the ${name?.replace(/_/g, ' ')} chosen for the session`;
    default:
      return s;
  }
}

function bounds(f: FlagSpec | ArgumentSpec): string[] {
  const out: string[] = [];
  if ('values' in f && f.values) out.push(`one of ${f.values.join(', ')}`);
  if ('min' in f && f.min !== undefined && 'max' in f && f.max !== undefined) out.push(`${f.min} to ${f.max}`);
  else if ('min' in f && f.min !== undefined) out.push(`at least ${f.min}`);
  else if ('max' in f && f.max !== undefined) out.push(`at most ${f.max}`);
  if ('max_length' in f && f.max_length !== undefined) out.push(`up to ${f.max_length} characters`);
  if (f.format) out.push(`format ${f.format}`);
  if ('repeatable' in f && f.repeatable) out.push('repeatable');
  return out;
}

/**
 * A value the gateway passes on without looking inside it: `free_form`, or a `json` value,
 * which the pack format makes free-form always (it is checked for its top-level type
 * only).
 */
export function isFreeForm(f: Pick<FlagSpec | ArgumentSpec, 'free_form' | 'type'>): boolean {
  return !!f.free_form || f.type === 'json';
}

/** The free-form input of a command: the flags and arguments the gateway passes on unread. */
export function freeFormInputs(cmd: Pick<CatalogCommand, 'schema'>): string[] {
  return [...cmd.schema.flags.filter(isFreeForm).map((f) => f.long), ...cmd.schema.arguments.filter(isFreeForm).map((a) => a.name)];
}

/** What the gateway sets a `gateway_only` flag of an MCP command to (`gateway_value`). */
const GATEWAY_VALUE: Record<string, string> = {
  work_folder: "the call's own work folder, removed after the call",
};

/**
 * What a `required` flag means (`FlagSpec.required`): the gateway refuses a
 * call without it (`missing_argument`), and a required bool must be true. The grammar uses it
 * to force a bound the backend treats as optional, such as m365's `teams team list --joined`.
 */
export function requiredText(f: Pick<FlagSpec, 'type'>): string {
  return f.type === 'bool' ? 'The gateway refuses a call without it, or with it set to false.' : 'The gateway refuses a call without it.';
}

/** "one JSON value, an object" from a `json` value's `json_schema` (its top-level type only). */
function jsonShape(f: FlagSpec): string {
  const t = f.json_schema?.type;
  const types = t === undefined ? [] : Array.isArray(t) ? t : [t];
  return types.length ? `one JSON value: ${types.join(' or ')}, checked for that type only` : 'one JSON value, checked to be well formed only';
}

/** Notes a command's grammar carries in its comments, which the contract has no field for. The demo data has none. */
const COMMAND_CAVEATS: Record<string, string[]> = {};

export function commandCaveats(cmd: Pick<CatalogCommand, 'pack_id' | 'path'>): string[] {
  return COMMAND_CAVEATS[`${cmd.pack_id} ${cmd.path}`] ?? [];
}

function CaveatNotice({ caveats }: { caveats: string[] }) {
  return (
    <section className="notice warn caveat-notice" aria-label="Checks the project only">
      <Icon name="alert" />
      <div style={{ display: 'grid', gap: 6 }}>
        <b>Checks the project only: shows every environment's deployments.</b>
        {caveats.map((c) => (
          <span key={c}>{c}</span>
        ))}
      </div>
    </section>
  );
}

/** The MCP tool a command calls, in the server's own name. */
function McpToolCard({ cmd, tool }: { cmd: CatalogCommand; tool: string }) {
  return (
    <section className="detail-card mcp-card" aria-label="MCP tool">
      <div className="eyebrow">MCP tool</div>
      <div>
        Calls <code>{tool}</code> on the {packLabel(cmd.pack_id)} server. Each flag fills one of the tool's properties; whether it reads or writes comes
        from the reviewed grammar, never from the server's own hints.
      </div>
    </section>
  );
}

/**
 * D49: what enabling a free-form command allows, said plainly. The gateway never reads the
 * query, so the command is limited by its target (for twg, its site) only; under a project
 * or space whitelist (D56) it runs only where that whitelist holds `*` for the site.
 */
export function freeFormWarning(cmd: Pick<CatalogCommand, 'pack_id' | 'path' | 'schema' | 'target_args'>): string {
  const inputs = freeFormInputs(cmd);
  const what = inputs.length ? inputs.join(', ') : 'its query';
  const kind = cmd.target_args.kind ?? 'target';
  const sec = cmd.target_args.secondary;
  const base = `The gateway never reads ${what}, so ${cmd.pack_id} ${cmd.path} is limited by its ${kind} only: enabling it allows any query the backend login can run on a whitelisted ${kind}`;
  if (!sec) return `${base}.`;
  return `${base}, in any ${sec.kind} the login can see. Under a ${sec.kind} whitelist for the ${kind}, it runs only where that whitelist holds * for the ${kind}.`;
}

function FreeFormNotice({ cmd }: { cmd: CatalogCommand }) {
  return (
    <section className="notice warn free-form-notice" aria-label="Free-form command">
      <Icon name="alert" />
      <div>
        <b>Free-form command.</b> {freeFormWarning(cmd)} Whitelists and scopes still limit which {cmd.target_args.kind ?? 'target'} it reaches.
      </div>
    </section>
  );
}

export function CommandDetail({
  cmd,
  onToggle,
  onReview,
  lockedReason = null,
  canReview = false,
}: {
  cmd: CatalogCommand;
  onToggle: (cmd: CatalogCommand, next: boolean) => void;
  onReview: (cmd: CatalogCommand) => void;
  /** Set when the person's role cannot switch commands in this tenant. */
  lockedReason?: string | null;
  /** Platform administrators mark commands reviewed. */
  canReview?: boolean;
}) {
  const enabled = isEnabled(cmd);
  const check = canEnable(cmd);
  const blocked = lockedReason !== null || (!enabled && !check.ok);
  const reasonId = useId();
  const flags = cmd.schema.flags;
  const args = cmd.schema.arguments;
  // Where the project or space inside the target comes from (D56); null for glab and sf.
  const secondary = secondarySummary(cmd);
  const tool = cmd.schema.tool;
  const caveats = commandCaveats(cmd);

  return (
    <>
      <p>{cmd.description}</p>
      <div className="detail-badges">
        <OperationBadge op={cmd.operation} />
        <RiskBadge risk={cmd.risk} />
        {/* Not popLayout: it injects an inline <style>, which the core's CSP refuses. */}
        <Presence mode="wait" initial={false}>
          <motion.span key={cmd.review_state} initial={reducedMotionNow() ? false : { opacity: 0, scale: 0.8 }} animate={{ opacity: 1, scale: 1 }} exit={{ opacity: 0, scale: 0.8 }} transition={{ duration: DUR.fast }}>
            <ReviewBadge state={cmd.review_state} />
          </motion.span>
        </Presence>
        {tool && <Badge tone="info">MCP tool</Badge>}
        {cmd.free_form && <Badge tone="warn">Free-form</Badge>}
        {cmd.exposes_credentials && <Badge tone="crit">Exposes credentials</Badge>}
        {cmd.needs_local_files && <Badge tone="warn">Needs local files</Badge>}
      </div>

      {cmd.operation === 'write' && (
        <section className="notice warn write-notice" aria-label="Write command">
          <Icon name="alert" />
          <div>
            <b>Write command.</b> It changes something in the system it runs against. It runs only where writes are switched on for {packLabel(cmd.pack_id)} at
            this core, on a target with a write entry on the whitelist. Enabling it needs a reason of at least 8 characters.
          </div>
        </section>
      )}
      {tool && <McpToolCard cmd={cmd} tool={tool} />}
      {caveats.length > 0 && <CaveatNotice caveats={caveats} />}
      {cmd.free_form && <FreeFormNotice cmd={cmd} />}

      <section className="detail-card enable-card" aria-label="Enable for this tenant">
        <div className="enable-row">
          <div>
            <div className="eyebrow">For this tenant</div>
            <b>{enabled ? 'Enabled: agents in scope may run it' : 'Disabled: every call is denied'}</b>
            {cmd.setting?.changed_at && (
              <div className="muted small">Last changed {formatTime(cmd.setting.changed_at)}</div>
            )}
          </div>
          <Switch
            checked={enabled}
            label={`Enable ${cmd.pack_id} ${cmd.path}`}
            onChange={(next) => onToggle(cmd, next)}
            blocked={blocked}
            describedBy={blocked ? reasonId : undefined}
          />
        </div>
        {lockedReason && (
          <div id={check.ok ? reasonId : undefined} className="notice info">
            <Icon name="lock" />
            <span>{lockedReason}</span>
          </div>
        )}
        {!check.ok && (
          <div id={reasonId} className={`notice ${check.code === 'operation_not_available' ? 'warn' : 'info'}`}>
            <Icon name={check.code === 'operation_not_available' ? 'lock' : 'alert'} />
            <div style={{ display: 'grid', gap: 8 }}>
              <span>{check.reason}</span>
              {canMarkReviewed(cmd) && !canReview && (
                <span className="small">A platform administrator marks commands reviewed.</span>
              )}
              {canMarkReviewed(cmd) && canReview && (
                <span>
                  <button type="button" className="btn small primary" onClick={() => onReview(cmd)}>
                    <Icon name="checkCircle" /> Mark reviewed
                  </button>
                </span>
              )}
            </div>
          </div>
        )}
      </section>

      <section aria-labelledby={`${reasonId}-t`}>
        <h3 id={`${reasonId}-t`} className="detail-h">
          Target
        </h3>
        <dl className="kv">
          <dt>Kind</dt>
          <dd>{cmd.target_args.kind ?? 'None: this command has no target, so whitelists do not apply'}</dd>
          <dt>Required</dt>
          <dd>{cmd.target_args.required ? 'Yes: refused when no target can be worked out' : 'No'}</dd>
          <dt>Comes from</dt>
          <dd>
            {cmd.target_args.from.length === 0 ? (
              '—'
            ) : (
              <ol className="from-list">
                {cmd.target_args.from.map((s) => (
                  <li key={s}>
                    {describeSource(s, cmd)} <code className="muted">{s}</code>
                  </li>
                ))}
              </ol>
            )}
          </dd>
          {secondary && cmd.target_args.secondary && (
            <>
              <dt>Inside the {cmd.target_args.kind ?? 'target'}</dt>
              <dd className="secondary-source">
                <span>{secondary}</span>
                <span className="muted small">
                  {cmd.target_args.secondary.from.length === 0
                    ? `It can never name a ${cmd.target_args.secondary.kind}: under a ${cmd.target_args.secondary.kind} whitelist for the ${cmd.target_args.kind ?? 'target'} it runs only where that whitelist holds *.`
                    : `Under a ${cmd.target_args.secondary.kind} whitelist for the ${cmd.target_args.kind ?? 'target'}, only a listed ${cmd.target_args.secondary.kind} (or any, with *) gets through.`}
                </span>
              </dd>
            </>
          )}
        </dl>
      </section>

      <section aria-labelledby={`${reasonId}-f`}>
        <h3 id={`${reasonId}-f`} className="detail-h">
          Flags <span className="muted">({flags.length})</span>
        </h3>
        {flags.length === 0 ? (
          <p className="muted">This command takes no flags.</p>
        ) : (
          <div className="tablewrap detail-table">
            <table className="data">
              <thead>
                <tr>
                  <th scope="col">Flag</th>
                  <th scope="col">Type</th>
                  <th scope="col">Bounds and notes</th>
                </tr>
              </thead>
              <tbody>
                {flags.map((f) => (
                  <tr key={f.long} className={f.forbidden ? 'forbidden' : ''} aria-label={`Flag ${f.long}`}>
                    <td>
                      <code>{f.long}</code>
                      {f.short && <code className="muted"> {f.short}</code>}
                    </td>
                    <td>{f.type}</td>
                    <td>
                      <div className="notes">
                        {f.forbidden && <Badge tone="crit">Refused: {f.forbidden}</Badge>}
                        {f.required && (
                          <>
                            <Badge tone="info">Required: enforced by the gateway</Badge>
                            <span>{requiredText(f)}</span>
                          </>
                        )}
                        {isFreeForm(f) && <Badge tone="warn">Free-form: not inspected</Badge>}
                        {f.content && <Badge tone="info">Content</Badge>}
                        {f.content && <span>{contentText(f.content)}</span>}
                        {f.type === 'json' && <span>{jsonShape(f)}</span>}
                        {f.gateway_only && <Badge tone="info">Set by the gateway</Badge>}
                        {f.gateway_only && f.gateway_value && (
                          <span>
                            On every call, to {GATEWAY_VALUE[f.gateway_value] ?? f.gateway_value}. A caller may not give it.
                          </span>
                        )}
                        {f.target && <Badge tone="brand">Target: {f.target}</Badge>}
                        {f.property && (
                          <span className="muted">
                            Tool property <code>{f.property}</code>
                          </span>
                        )}
                        {f.default_from && <span className="muted">Default from {describeSource(f.default_from, cmd)}</span>}
                        {bounds(f).map((b) => (
                          <span key={b}>{b}</span>
                        ))}
                        {!f.forbidden && !f.required && !isFreeForm(f) && !f.content && !f.gateway_only && !f.target && !f.property && !f.default_from && bounds(f).length === 0 && (
                          <span className="muted">No limits</span>
                        )}
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <section aria-labelledby={`${reasonId}-a`}>
        <h3 id={`${reasonId}-a`} className="detail-h">
          Arguments <span className="muted">({args.length})</span>
        </h3>
        {args.length === 0 ? (
          <p className="muted">No positional arguments.</p>
        ) : (
          <div className="tablewrap detail-table">
            <table className="data">
              <thead>
                <tr>
                  <th scope="col">Name</th>
                  <th scope="col">Type</th>
                  <th scope="col">Notes</th>
                </tr>
              </thead>
              <tbody>
                {args.map((a) => (
                  <tr key={a.name}>
                    <td>
                      <code>{a.name}</code>
                    </td>
                    <td>{a.type}</td>
                    <td>
                      <div className="notes">
                        <span>{a.required ? 'Required' : 'Optional'}</span>
                        {isFreeForm(a) && <Badge tone="warn">Free-form: not inspected</Badge>}
                        {a.target && <Badge tone="brand">Target: {a.target}</Badge>}
                        {a.default_from && <span className="muted">Default from {describeSource(a.default_from, cmd)}</span>}
                        {bounds(a).map((b) => (
                          <span key={b}>{b}</span>
                        ))}
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <section aria-labelledby={`${reasonId}-g`}>
        <h3 id={`${reasonId}-g`} className="detail-h">
          Grammar and handling
        </h3>
        <dl className="kv">
          <dt>Backend versions</dt>
          <dd>
            <code>{cmd.grammar_version_range}</code> ({packLabel(cmd.pack_id)} grammar <code>{cmd.grammar_id}</code>)
          </dd>
          <dt>Backend</dt>
          <dd>{tool ? <>MCP server, tool <code>{tool}</code></> : 'CLI, started with an argument list'}</dd>
          <dt>Exposes credentials</dt>
          <dd>{cmd.exposes_credentials ? 'Yes: its output contains a secret' : 'No'}</dd>
          <dt>Needs local files</dt>
          <dd>{cmd.needs_local_files ? "Yes: reads files from the caller's working folder" : 'No'}</dd>
          <dt>Result cache</dt>
          <dd>{cmd.cache_seconds > 0 ? `${cmd.cache_seconds} s, per connection and identity` : 'Never cached'}</dd>
          <dt>First seen</dt>
          <dd>{formatDate(cmd.first_seen_at)}</dd>
          <dt>Last changed</dt>
          <dd>{formatDate(cmd.changed_at)}</dd>
          <dt>Schema hash</dt>
          <dd>
            <code>{cmd.schema_hash}</code>
          </dd>
        </dl>
      </section>
    </>
  );
}
