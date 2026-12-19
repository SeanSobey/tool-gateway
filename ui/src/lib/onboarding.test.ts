// @vitest-environment node
import { describe, expect, it } from 'vitest';
import { plainError } from '../api/errors';
import { chosenVariables, instanceProblem, instanceVariables, pickProblem, promptFor, safeHelpLink, STEP_ERROR_CODES } from './onboarding';

describe('the Add connection page’s checks', () => {
  it('renders a help link only when it is https', () => {
    expect(safeHelpLink('https://gitlab.example.test/-/user_settings/personal_access_tokens?name=tg&scopes=read_api')).toBe(
      'https://gitlab.example.test/-/user_settings/personal_access_tokens?name=tg&scopes=read_api',
    );
    for (const bad of ['http://gitlab.example.test/', 'javascript:alert(1)', 'data:text/html,hi', '//gitlab.example.test/x', 'gitlab.example.test', '', null, undefined]) {
      expect(safeHelpLink(bad)).toBeNull();
    }
  });

  it('refuses a bare * for a primary kind, and checks a typed pattern as the core does', () => {
    expect(pickProblem('primary', '*', '')).toMatch(/bare \* is not allowed/);
    expect(pickProblem('primary', '/*', '')).toMatch(/bare \* is not allowed/);
    expect(pickProblem('primary', 'group/*', '')).toBeNull();
    expect(pickProblem('primary', 'group/project', '')).toBeNull();
    for (const bad of ['../etc', 'group/../x', '-rf', 'group/*/x', 'a b', 'group//x', '']) expect(pickProblem('primary', bad, '')).not.toBeNull();
    // D150: *@<domain> for kind org only.
    expect(pickProblem('primary', '*@sandbox.example.test', '', 'org')).toBeNull();
    expect(pickProblem('primary', '*@sandbox.example.test', '', 'repository')).not.toBeNull();
    expect(pickProblem('primary', '*@sandbox.example.test', '')).not.toBeNull();
    expect(pickProblem('primary', '*@', '', 'org')).not.toBeNull();
    expect(pickProblem('primary', '*', '', 'org')).toMatch(/bare \* is not allowed/);
    expect(pickProblem('secondary', '*', 'jira.example.test')).toBeNull();
    expect(pickProblem('secondary', '19:general0example@thread.tacv2', '0a1b2c3d-1111-4222-8333-444455556666')).toBeNull();
    expect(pickProblem('secondary', 'PROJ', '')).toMatch(/parent/);
    expect(pickProblem('secondary', 'PROJ', '../site')).toMatch(/parent target is not a valid target value/);
    expect(pickProblem('secondary', 'a/b', 'jira.example.test')).not.toBeNull();
    expect(pickProblem('secondary', '-x', 'jira.example.test')).not.toBeNull();
  });

  it('names the instance variables of a pattern set, and their prompts', () => {
    expect(instanceVariables(['DEMO_<NAME>_USER', 'DEMO_<NAME>_PASS'], 'EAST_1')).toEqual(['DEMO_EAST_1_USER', 'DEMO_EAST_1_PASS']);
    expect(instanceProblem('logs')).not.toBeNull();
    expect(instanceProblem('EAST-1')).not.toBeNull();
    expect(instanceProblem('EAST_1')).toBeNull();
    const vars = [
      { name: null, pattern: 'DEMO_<NAME>_USER', prompt: "The instance's user name", required: true, choice: 0 },
      { name: null, pattern: 'DEMO_<NAME>_KEY', prompt: "The instance's API key", required: true, choice: 1 },
    ];
    const set0 = chosenVariables(vars, 0);
    expect(set0.patterns).toEqual(['DEMO_<NAME>_USER']);
    expect(promptFor('DEMO_EAST_USER', set0.prompts)).toBe("The instance's user name");
    expect(chosenVariables(vars, null).patterns).toEqual([]);
  });

  it('has plain words for every code an onboarding step can carry', () => {
    expect(STEP_ERROR_CODES.filter((c) => !plainError(c))).toEqual([]);
  });
});
