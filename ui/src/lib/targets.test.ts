// @vitest-environment node
//
// The helpers only arrange and describe what the core sends (D56); they decide nothing.
import { describe, expect, it } from 'vitest';
import { createFixtures } from '../api/mock/fixtures';
import type { CatalogCommand, Command } from '../api/types';
import { constrainable } from '../pages/policies/ConstraintsEditor';
import { describeSource, freeFormWarning } from '../pages/catalog/CommandDetail';
import { normaliseConstraints } from './policy';
import { namesNoneExamples, nestBySite, secondaryKinds, secondarySummary, sourceFlag } from './targets';

const commands = createFixtures(Date.parse('2026-11-28T12:00:00Z')).commands;
const cmd = (pack: string, path: string) => commands.find((c) => c.pack_id === pack && c.path === path)!;

describe('secondary kinds, from the catalog', () => {
  it('finds twg’s project and space inside site, and nothing for glab or sf', () => {
    const kinds = secondaryKinds(commands);
    expect([...(kinds.get('twg') ?? new Map()).entries()].sort()).toEqual([
      ['project', 'site'],
      ['space', 'site'],
    ]);
    expect(kinds.has('glab')).toBe(false);
    expect(kinds.has('sf')).toBe(false);
    // paperback's "project" is a primary kind there.
    expect(kinds.has('paperback')).toBe(false);
  });
});

describe('nesting entries under their site', () => {
  const e = (target_kind: string, pattern: string, parent_target: string | null, pack_id = 'twg') => ({ pack_id, target_kind, pattern, parent_target });

  it('hangs projects and spaces from the site entry, per kind, and notes "*"', () => {
    const rows = nestBySite([e('site', 'a.example.test', null), e('project', 'PROJ', 'a.example.test'), e('space', '*', 'a.example.test'), e('repository', 'group/*', null, 'glab')]);
    expect(rows.map((r) => [r.target, r.entry?.pattern ?? null, r.blocks.map((b) => [b.kind, b.entries.map((x) => x.pattern), b.hasAny])])).toEqual([
      ['a.example.test', 'a.example.test', [['project', ['PROJ'], false], ['space', ['*'], true]]],
      ['group/*', 'group/*', []],
    ]);
  });

  it('still shows the parent of entries whose site has no entry in the list', () => {
    const rows = nestBySite([e('project', 'OPS', 'b.example.test')]);
    expect(rows).toHaveLength(1);
    expect(rows[0]!.entry).toBeNull();
    expect(rows[0]!.target).toBe('b.example.test');
    expect(rows[0]!.blocks[0]!.entries.map((x) => x.pattern)).toEqual(['OPS']);
  });

  it('does not hang a project from a site of another pack, or from a pattern that only covers it', () => {
    const rows = nestBySite([e('site', 'a.example.test', null, 'other'), e('project', 'PROJ', 'a.example.test')]);
    expect(rows).toHaveLength(2);
    expect(rows[0]!.blocks).toEqual([]);
    expect(rows[1]!.entry).toBeNull();
  });
});

describe('what names no project or space', () => {
  it('comes from the catalog, per kind', () => {
    expect(namesNoneExamples(commands, 'twg', 'project')).toBe('a free-form JQL query, jira workitem search, an issue number');
    expect(namesNoneExamples(commands, 'twg', 'space')).toBe('a free-form CQL query, confluence content get, confluence search text');
  });

  it('names a single-dash flag (D125) without its dash', () => {
    const jql = commands.find((c) => c.pack_id === 'twg' && c.free_form && c.target_args.secondary?.kind === 'project' && c.target_args.secondary.from.length === 0)!;
    const oneDash = { ...jql, schema: { ...jql.schema, flags: jql.schema.flags.map((f) => ({ ...f, long: f.long.replace(/^--/, '-') })) } };
    expect(namesNoneExamples([oneDash], 'twg', 'project')).toBe('a free-form JQL query');
  });

  it('falls back to fixed examples per kind while the catalog is not loaded', () => {
    expect(namesNoneExamples(undefined, 'twg', 'project')).toBe('a free-form JQL query, a text search, an issue number');
    expect(namesNoneExamples([], 'twg', 'space')).toBe('a free-form CQL query, a text search, content by id');
  });
});

describe('where a command’s secondary target comes from', () => {
  it('says it plainly, and says nothing for a command with none', () => {
    expect(secondarySummary(cmd('twg', 'jira workitem get'))).toBe('project: from the issue key argument (id): PROJ-123 names PROJ, an issue number names none');
    expect(secondarySummary(cmd('twg', 'confluence content list'))).toBe('space: from --space (required)');
    expect(secondarySummary(cmd('twg', 'jira workitem query'))).toBe('names no project: refused under a project whitelist without *');
    expect(secondarySummary(cmd('glab', 'mr list'))).toBeNull();
    expect(secondarySummary(cmd('sf', 'data query'))).toBeNull();
  });
});

describe('the free-form warning (D49)', () => {
  it('says the site is the only limit, and that a project whitelist needs *', () => {
    const w = freeFormWarning(cmd('twg', 'confluence search query'));
    expect(w).toBe(
      'The gateway never reads cql, so twg confluence search query is limited by its site only: enabling it allows any query the backend login can run on a whitelisted site, in any space the login can see. Under a space whitelist for the site, it runs only where that whitelist holds * for the site.',
    );
  });

  it('says only the target for a command with no secondary target', () => {
    expect(freeFormWarning(cmd('sf', 'data query'))).toBe(
      'The gateway never reads --query, so sf data query is limited by its org only: enabling it allows any query the backend login can run on a whitelisted org.',
    );
  });
});

describe('flag sources, by the flag’s key (FlagSpec.name)', () => {
  // The real paperback shape (the demo grammar): shared flag key `project`, long
  // name `--shelf-id`, and a source `flag:project`.
  const paperback: Pick<Command, 'pack_id' | 'path' | 'schema' | 'target_args'> = {
    pack_id: 'paperback',
    path: 'list-books',
    schema: {
      tool: 'list_books',
      arguments: [],
      flags: [
        { name: 'project', long: '--shelf-id', type: 'string', property: 'shelfId', format: 'shelf-ref', target: 'project' },
        { name: 'limit', long: '--limit', type: 'int', min: 1, max: 50 },
        { name: 'genre', long: '--genre', type: 'string', property: 'genre', format: 'genre-code' },
      ],
    },
    target_args: { kind: 'project', required: true, from: ['flag:project'], secondary: null },
  };

  it('resolves flag:project to --shelf-id, never to a --project made up from the key', () => {
    expect(sourceFlag(paperback, 'flag:project')?.long).toBe('--shelf-id');
    expect(describeSource('flag:project', paperback)).toBe('the --shelf-id flag');
    // A key that is also a long name without dashes resolves the same way.
    expect(describeSource('flag:limit', paperback)).toBe('the --limit flag');
  });

  it('shows the raw source when its key matches no flag of the command', () => {
    expect(sourceFlag(paperback, 'flag:shelf-id')).toBeUndefined();
    expect(describeSource('flag:shelf-id', paperback)).toBe('flag:shelf-id');
    expect(describeSource('flag:nothing', paperback)).toBe('flag:nothing');
    const sec = { ...paperback, target_args: { ...paperback.target_args, secondary: { kind: 'space' as const, required: false, from: ['flag:space'] } } };
    expect(secondarySummary(sec)).toBe('space: from flag:space');
  });

  it('shows the mock’s paperback and forecast commands with their real flags', () => {
    expect(describeSource('flag:project', cmd('paperback', 'list-books'))).toBe('the --shelf-id flag');
    expect(describeSource('flag:project', cmd('paperback', 'get-book'))).toBe('the --shelf-id flag');
    expect(describeSource('flag:station', cmd('forecast', 'get-forecast'))).toBe('the --station flag');
    expect(secondarySummary(cmd('twg', 'confluence content list'))).toBe('space: from --space (required)');
  });

  it('refuses a constraint on a flag a source names by its key, as one that carries the target', () => {
    const noTargetMark = { ...paperback, schema: { ...paperback.schema, flags: paperback.schema.flags.map((f) => (f.name === 'project' ? { ...f, target: undefined } : f)) } };
    expect(normaliseConstraints({ flags: { '--shelf-id': { values: ['shelf-1'] } } }, [noTargetMark])).toEqual({
      error: '--shelf-id carries the target; whitelists and scopes limit targets.',
    });
    expect(normaliseConstraints({ flags: { '--limit': { max: 50 } } }, [paperback])).toMatchObject({ ok: { flags: { '--limit': { max: 50 } } } });
    // The rule form offers no constraint on it either.
    expect(constrainable([noTargetMark as CatalogCommand]).map((x) => x.name)).toEqual(['flag:--limit', 'flag:--genre']);
  });
});
