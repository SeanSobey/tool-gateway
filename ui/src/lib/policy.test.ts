// @vitest-environment node
//
// The pattern rules must be exactly the core's (internal/policy/pattern.go): the forms
// check with these before anything is sent, and the mock answers with them.
import { describe, expect, it } from 'vitest';
import {
  commandPatternMatches,
  isValidTarget,
  normaliseConstraints,
  secondaryPatternMatches,
  targetPatternCovers,
  targetPatternMatches,
  validateCommandPattern,
  validateSecondaryPattern,
  validateTargetPattern,
  validateWriteEntry,
} from './policy';
import { contentBytesText, safeResultUrl } from './format';
import { contentText } from './catalog';

describe('write entries (D146, D149)', () => {
  const tenantOwn = { platform: false, subjectKind: 'tenant' as const };
  it('takes an exact target for a tenant or a profile', () => {
    expect(validateWriteEntry('write', 'group/project', tenantOwn)).toBeNull();
    expect(validateWriteEntry('write', 'group/project', { platform: true, subjectKind: 'profile' })).toBeNull();
  });
  it('takes group/* only in the platform whitelist for tenants', () => {
    expect(validateWriteEntry('write', 'group/*', { platform: true, subjectKind: 'tenant' })).toBeNull();
    expect(validateWriteEntry('write', 'group/*', tenantOwn)).toMatch(/exact target/);
    expect(validateWriteEntry('write', 'group/*', { platform: true, subjectKind: 'profile' })).toMatch(/exact target/);
    expect(validateWriteEntry('write', 'group/*', { platform: false, subjectKind: 'profile' })).toMatch(/exact target/);
  });
  it('never takes a suffix pattern, and not a project or space inside a site', () => {
    expect(validateWriteEntry('write', '*@example.test', { platform: true, subjectKind: 'tenant' })).toMatch(/suffix/);
    expect(validateWriteEntry('write', 'ABC', { ...tenantOwn, secondary: true })).toMatch(/not a project or space/);
  });
  it('asks nothing of a read entry', () => {
    expect(validateWriteEntry('read', 'group/*', tenantOwn)).toBeNull();
    expect(validateWriteEntry('read', '*@example.test', tenantOwn)).toBeNull();
  });
});

describe('what a write made (result_url, content)', () => {
  it('links only an https address without a login', () => {
    expect(safeResultUrl('https://gitlab.example.test/group/project/-/merge_requests/7')).toBe('https://gitlab.example.test/group/project/-/merge_requests/7');
    for (const bad of ['javascript:alert(1)', 'http://gitlab.example.test/x', 'data:text/html,x', 'ftp://gitlab.example.test/x', 'https://u:p@gitlab.example.test/x', '//gitlab.example.test/x', 'nope', '', null, undefined]) {
      expect(safeResultUrl(bad)).toBeNull();
    }
  });
  it('says a content value as a byte count', () => {
    expect(contentBytesText(1)).toBe('1 byte');
    expect(contentBytesText(0)).toBe('0 bytes');
    expect(contentBytesText(4096)).toBe('4096 bytes');
  });
  it('says a content flag’s limit and what the pack refuses', () => {
    expect(contentText({ max_bytes: 8192, refused_line_start: ['/'], refused_values: ['-'] })).toBe(
      'up to 8192 bytes, not logged in clear (only its length and a digest are kept); no line may start with /; - alone is refused',
    );
    expect(contentText({ max_bytes: 100 })).toBe('up to 100 bytes, not logged in clear (only its length and a digest are kept)');
  });
});

describe('target patterns ("@" and "+" allowed)', () => {
  it.each([
    'dev.user@example.test',
    'dev.user+uat@example.test',
    'group/project',
    'group/*',
    'group/sub/*',
    'my_group/a.b-c',
    'ALPHA',
    'dev.user@example.test/*',
  ])('accepts %s', (p) => {
    expect(validateTargetPattern(p)).toBeNull();
  });

  it.each([
    '',
    '*',
    '/*',
    '/',
    '/group',
    'group/',
    'group//project',
    '.',
    '..',
    'group/../other',
    'group/./a',
    '-group',
    'group/-x',
    'group%2Fproject',
    'group\\project',
    'group project',
    'https://gitlab.example.test/group',
    'group/*/project',
    'gr*oup',
    'group/**',
    'group/a/',
    'dev user@example.test',
    'dev.user@example.test#x',
  ])('refuses %j', (p) => {
    expect(validateTargetPattern(p)).not.toBeNull();
  });

  it('matches whole segments, exactly in case, and nothing that is not a valid target', () => {
    expect(targetPatternMatches('dev.user@example.test', 'dev.user@example.test')).toBe(true);
    expect(targetPatternMatches('dev.user@example.test', 'Dev.user@example.test')).toBe(false);
    expect(targetPatternMatches('group/*', 'group/a')).toBe(true);
    expect(targetPatternMatches('group/*', 'group/a/b')).toBe(true);
    expect(targetPatternMatches('group/*', 'group')).toBe(false);
    expect(targetPatternMatches('group/*', 'group-evil/x')).toBe(false);
    expect(targetPatternMatches('group/*', 'groupx/a')).toBe(false);
    expect(targetPatternMatches('group/*', 'group/../other')).toBe(false);
    expect(targetPatternMatches('group/*', 'group/a/')).toBe(false);
    expect(targetPatternMatches('group/*', 'group/%2e%2e')).toBe(false);
    expect(isValidTarget('dev.user+uat@example.test')).toBe(true);
    expect(isValidTarget('dev.user@example.test/..')).toBe(false);
  });
});

describe('suffix patterns for kind org (D150: *@<domain>)', () => {
  const d = 'sandbox.example.test';
  const s = `*@${d}`;
  // Hostile characters from their code points, never typed raw.
  const rlo = String.fromCodePoint(0x202e);
  const fullAt = String.fromCodePoint(0xff20);

  it.each([s, '*@example', '*@1-2.example-test.x9', `*@${'a'.repeat(253)}`, 'dev.user@example.test', 'a/*'])('accepts %j for org', (p) => {
    expect(validateTargetPattern(p, 'org')).toBeNull();
  });

  it.each([
    '*',
    '*@',
    `**@${d}`,
    '*@*',
    `*@${d}*`,
    'user*@' + d,
    `*@@${d}`,
    `*@user@${d}`,
    `*@${d}/*`,
    `*${fullAt}${d}`,
    '*@Sandbox.example.test',
    `*@.${d}`,
    `*@${d}.`,
    `*@-${d}`,
    `*@${d}-`,
    '*@sandbox..example.test',
    '*@sandbox example.test',
    `*@${d}\n`,
    `*@sandbox${rlo}.example.test`,
    `*@${'a'.repeat(254)}`,
  ])('refuses %j for org', (p) => {
    expect(validateTargetPattern(p, 'org')).not.toBeNull();
  });

  it('refuses the suffix form for every other kind, and without a kind', () => {
    for (const k of ['repository', 'site', 'datasource', 'Org', undefined]) expect(validateTargetPattern(s, k)).not.toBeNull();
    expect(targetPatternMatches(s, `dev.user@${d}`, 'repository')).toBe(false);
    expect(targetPatternMatches(s, `dev.user@${d}`)).toBe(false);
  });

  it('matches the part after the last @, case aside, and nothing else', () => {
    const cases: [string, boolean][] = [
      [`dev.user@${d}`, true],
      [`Dev.User@SANDBOX.Example.TEST`, true],
      [`first@second@${d}`, true],
      [`dev.user@${d}@evil.example.test`, false],
      [`dev.user@evil.${d}`, false],
      [`dev.user@${d}.evil`, false],
      [`dev.user@${d}.`, false],
      [`@${d}`, false],
      [`group/dev.user@${d}`, false],
      [`dev.user${rlo}@${d}`, false],
    ];
    for (const [v, want] of cases) expect(targetPatternMatches(s, v, 'org')).toBe(want);
  });

  it('covers its own domain only; nothing else covers it', () => {
    expect(targetPatternCovers(s, s, 'org')).toBe(true);
    expect(targetPatternCovers(s, `dev.user@${d}`, 'org')).toBe(true);
    expect(targetPatternCovers(s, `dev.user@evil.${d}`, 'org')).toBe(false);
    expect(targetPatternCovers(s, '*@other.example.test', 'org')).toBe(false);
    expect(targetPatternCovers(`dev.user@${d}`, s, 'org')).toBe(false);
    expect(targetPatternCovers('a/*', s, 'org')).toBe(false);
    expect(targetPatternCovers(s, 'a/*', 'org')).toBe(false);
  });
});

describe('secondary patterns (":" allowed, for Teams channel ids)', () => {
  const ch = '19:a1b2c3d4e5f6@thread.tacv2';

  it('takes a channel id as one key and matches it whole and exactly', () => {
    expect(validateSecondaryPattern(ch)).toBeNull();
    expect(validateSecondaryPattern('*')).toBeNull();
    expect(validateSecondaryPattern('PROJ')).toBeNull();
    const cases: [string, string | null, boolean][] = [
      [ch, ch, true],
      ['*', ch, true],
      ['*', null, true],
      [ch, '19:a1b2c3d4e5f6@thread.skype', false],
      [ch, '', false],
      [ch, null, false],
      ['19:a1b2c3d4e5f6', ch, false],
      [ch, `${ch}/x`, false],
    ];
    for (const [p, v, want] of cases) expect(secondaryPatternMatches(p, v)).toBe(want);
  });

  it.each(['19:a b@thread.tacv2', '-19:x', 'a/b:c', '19:x/*', '', '.', '..'])('refuses %j', (p) => {
    expect(validateSecondaryPattern(p)).not.toBeNull();
  });

  it('keeps ":" out of primary targets and patterns', () => {
    expect(isValidTarget('a:b')).toBe(false);
    expect(validateTargetPattern('a:b')).not.toBeNull();
    expect(validateTargetPattern(ch)).not.toBeNull();
  });
});

describe('command patterns', () => {
  it('takes words of lower-case letters, digits and dashes that start with a letter or digit', () => {
    for (const ok of ['*', 'mr *', 'mr list', 'data query', 'jira workitem query', 'mr note *']) expect(validateCommandPattern(ok)).toBeNull();
    for (const bad of ['', '-mr list', 'mr -x', 'mr * list', 'mr li*', 'MR list', 'mr  list', ' mr', 'mr ', 'get_task_log']) {
      expect(validateCommandPattern(bad)).not.toBeNull();
    }
    expect(commandPatternMatches('mr *', 'mr note list')).toBe(true);
    expect(commandPatternMatches('mr *', 'mr')).toBe(false);
    expect(commandPatternMatches('mr *', 'mrx list')).toBe(false);
  });
});

describe('argument constraints on required flags', () => {
  const teamList = {
    pack_id: 'm365',
    path: 'teams team list',
    target_args: { kind: null, required: false, from: [], secondary: null },
    schema: { arguments: [], flags: [{ name: 'joined', long: '--joined', type: 'bool' as const, required: true }] },
  };
  const messageList = {
    pack_id: 'm365',
    path: 'teams message list',
    target_args: { kind: null, required: false, from: [], secondary: null },
    schema: { arguments: [], flags: [{ name: 'since', long: '--since', type: 'date' as const, required: true }] },
  };

  it('refuses forbidding a required flag or fixing a required bool to false, as the core does', () => {
    expect(normaliseConstraints({ flags: { '--joined': { forbidden: true } } }, [teamList])).toEqual({
      error: '--joined of teams team list is required, so forbidding it would refuse every call.',
    });
    expect(normaliseConstraints({ flags: { '--joined': { fixed: false } } }, [teamList])).toEqual({
      error: '--joined of teams team list is a required bool, so fixing it to false would refuse every call.',
    });
    expect(normaliseConstraints({ flags: { '--since': { forbidden: true } } }, [messageList])).toMatchObject({ error: expect.stringMatching(/is required/) });
  });

  it('allows fixing a required bool to true, and an allow-list on a required value', () => {
    expect(normaliseConstraints({ flags: { '--joined': { fixed: true } } }, [teamList])).toEqual({ ok: { flags: { '--joined': { fixed: true } } } });
    expect(normaliseConstraints({ flags: { '--since': { values: ['2026-11-01'] } } }, [messageList])).toEqual({
      ok: { flags: { '--since': { values: ['2026-11-01'], absent: 'refuse' } } },
    });
  });
});
