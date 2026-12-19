package packfixture

import (
	"os"
	"path/filepath"
)

// A fourth test pack, "wr", for the pack-format additions of the write
// commands (D146 to D149) before a shipped pack has a write: a command with
// operation write that meets the write contract (a required target from a
// flag, no hint, no cache, risk high), a content flag (D149) with its
// refused line starts and values, an added flag that copies a checked value
// of the command (added_flags[].from), the result block the core reads a
// write's output by (result: stdout_url, ref, check_with), and the formats
// project-path-write, gitlab-label and gitlab-username. It is shaped like
// glab mr create. Its
// test file holds accepted forms and the hostile ones a YAML file can hold
// as plain text; a lone carriage return, NUL, escape, bidirectional
// formatting characters and the size limit are in the Go tests, which
// build them from code points.
//
// Writes inside a secondary target (D153), shaped like the twg writes to
// come: a site (primary) holding projects and pages (secondary, the page
// kind with its declared format), and three writes on it: jira comment
// create, whose project comes from an issue key (jira-issue-key, never a
// number); jira comment note, whose issue may also be a number (jira-issue),
// so a number names no project and the write is missing_secondary; and
// confluence page update, on one page id. The words are ones the fake
// backend echoes.
//
// File flags (D153), shaped like twg's: confluence page
// put, a write with --body-file and --edits-file (files going in) and
// --output-file (a file coming out), and confluence page get, a read with
// --output-file. The core takes only the tg client's placeholders there
// (tg-file:<n>, tg-out:<n>); the fake reads and writes the files the core
// puts in their place.

// WritesPackYAML is the wr pack.yaml.
const WritesPackYAML = `schema: tg-pack/v0
id: wr
title: Writes
adapter: cli
command: wr
executable:
  windows: wr.exe
  linux: wr
  version:
    args: ["--version"]
    pattern: 'wr (\d+\.\d+\.\d+)'
targets:
  - kind: repository
  - kind: site
  - kind: project
    parent: site
  - kind: page
    parent: site
    format: confluence-id
limits:
  timeout_seconds: 10
  max_output_bytes: 1000
  concurrency: 1
grammars:
  - file: grammar.yaml
    versions: ">=1.0.0 <2.0.0"
tests:
  - tests.yaml
`

// WritesGrammarYAML is the wr grammar: a read, and a write shaped like glab
// mr create.
const WritesGrammarYAML = `schema: tg-grammar/v0
pack: wr
versions: ">=1.0.0 <2.0.0"
commands:
  - path: mr list
    summary: List merge requests.
    operation: read
    risk: low
    target: {required: true, from: [flag:repo, hint:git_remote]}
    flags:
      - {long: --repo, short: -R, type: string, format: project-path, target: repository}
  - path: mr create
    summary: Open a merge request.
    operation: write
    risk: high
    cache_seconds: 0
    target: {required: true, from: [flag:repo]}
    result: {stdout_url: "/{repo}/-/merge_requests/{id}", ref: "{repo}!{id}", check_with: mr list}
    added_flags:
      - {long: --head, short: -H, from: repo}
      - {long: --yes, short: -y}
    flags:
      - {long: --repo, short: -R, type: string, format: project-path-write, target: repository}
      - {long: --title, short: -t, type: string, required: true, max_length: 255}
      - {long: --description, short: -d, type: string, content: {max_bytes: 8192, refused_line_start: ["/"], refused_values: ["-"]}}
      - {long: --source-branch, short: -s, type: string, required: true, format: git-ref}
      - {long: --target-branch, short: -b, type: string, format: git-ref}
      - {long: --label, short: -l, type: string, repeatable: true, format: gitlab-label}
      - {long: --assignee, short: -a, type: string, repeatable: true, format: gitlab-username}
      - {long: --reviewer, type: string, repeatable: true, format: gitlab-username}
      - {long: --draft, type: bool}
      - {long: --push, type: bool, forbidden: Pushes from the working folder.}
  - path: jira comment create
    summary: Comment on a Jira issue, named by its key.
    operation: write
    risk: high
    cache_seconds: 0
    target:
      required: true
      from: [flag:site]
      secondary: {kind: project, required: true, from: [argument:issue]}
    arguments:
      - {name: issue, type: string, required: true, format: jira-issue-key, target: project}
    flags:
      - {long: --site, type: string, format: atlassian-site, target: site}
      - {long: --body, type: string, content: {max_bytes: 8192}}
  - path: jira comment note
    summary: A write whose issue may be a number, which names no project.
    operation: write
    risk: high
    cache_seconds: 0
    target:
      required: true
      from: [flag:site]
      secondary: {kind: project, from: [argument:issue]}
    arguments:
      - {name: issue, type: string, required: true, format: jira-issue, target: project}
    flags:
      - {long: --site, type: string, format: atlassian-site, target: site}
  - path: confluence page update
    summary: Update one Confluence page, named by its id.
    operation: write
    risk: high
    cache_seconds: 0
    target:
      required: true
      from: [flag:site]
      secondary: {kind: page, required: true, from: [argument:id]}
    arguments:
      - {name: id, type: string, required: true, format: confluence-id, target: page}
    flags:
      - {long: --site, type: string, format: atlassian-site, target: site}
      - {long: --title, type: string, max_length: 255}
  - path: confluence page put
    summary: Replace one Confluence page's body from a file, shaped like twg confluence content update.
    operation: write
    risk: high
    cache_seconds: 0
    target:
      required: true
      from: [flag:site]
      secondary: {kind: page, required: true, from: [argument:id]}
    arguments:
      - {name: id, type: string, required: true, format: confluence-id, target: page}
    flags:
      - {long: --site, type: string, format: atlassian-site, target: site}
      - {long: --title, type: string, max_length: 255}
      - {long: --body-file, type: file, file: {direction: in, kinds: [text], max_bytes: 2097152}}
      - {long: --edits-file, short: -e, type: file, file: {direction: in, kinds: [json], max_bytes: 2097152}}
      - {long: --output-file, type: file, file: {direction: out, kinds: [json, html], max_bytes: 2097152}}
  - path: confluence page get
    summary: Read one Confluence page, into a file.
    operation: read
    risk: low
    target:
      required: true
      from: [flag:site]
      secondary: {kind: page, required: true, from: [argument:id]}
    arguments:
      - {name: id, type: string, required: true, format: confluence-id, target: page}
    flags:
      - {long: --site, type: string, format: atlassian-site, target: site}
      - {long: --output-file, short: -O, type: file, file: {direction: out, kinds: [json, html], max_bytes: 2097152}}
`

// WritesTestsYAML is the wr test file.
const WritesTestsYAML = `schema: tg-pack-tests/v0
pack: wr
grammar: grammar.yaml
cases:
  - name: a read
    args: [mr, list, -R, group/project]
    expect: accept
    command: mr list
    target: {kind: repository, value: group/project}
    backend_args: [mr, list, --repo, group/project]
  - name: a write, the head added from the checked repo
    args: [mr, create, -R, group/project, -t, Fix the parser, -s, fix/parser]
    expect: accept
    command: mr create
    target: {kind: repository, value: group/project}
    backend_args: [mr, create, --head, group/project, --yes, --repo, group/project, --title, Fix the parser, --source-branch, fix/parser]
  - name: every accepted flag in long and short forms
    args: [mr, create, --repo=group/sub/project, --title, T, --description, "One line.", -s, a, -b, main, -l, bug fix, --label=needs review, -a, jane.doe, --reviewer, j_smith-2, --draft]
    expect: accept
    backend_args: [mr, create, --head, group/sub/project, --yes, --repo, group/sub/project, --title, T, --description, "One line.", --source-branch, a, --target-branch, main, --label, bug fix, --label, needs review, --assignee, jane.doe, --reviewer, j_smith-2, --draft]
  - name: a description with line feeds and tabs
    args: [mr, create, -R, group/project, -t, T, -s, a, -d, "First line.\n\n\t- an item\nsee a/b and https://example.test/x"]
    expect: accept
    backend_args: [mr, create, --head, group/project, --yes, --repo, group/project, --title, T, --description, "First line.\n\n\t- an item\nsee a/b and https://example.test/x", --source-branch, a]
  - name: a description that starts with a dash is joined
    args: [mr, create, -R, group/project, -t, T, -s, a, -d, "- an item"]
    expect: accept
    backend_args: [mr, create, --head, group/project, --yes, --repo, group/project, --title, T, "--description=- an item", --source-branch, a]
  - name: a slash inside a line
    args: [mr, create, -R, group/project, -t, T, -s, a, -d, "Moves a/b to c/d. /merge is not at a line start"]
    expect: accept
    backend_args: [mr, create, --head, group/project, --yes, --repo, group/project, --title, T, --description, "Moves a/b to c/d. /merge is not at a line start", --source-branch, a]
  - name: a draft set to false is left out
    args: [mr, create, -R, group/project, -t, T, -s, a, --draft=false]
    expect: accept
    backend_args: [mr, create, --head, group/project, --yes, --repo, group/project, --title, T, --source-branch, a]
  - name: a title that starts with a dash is joined
    args: [mr, create, -R, group/project, --title=-x, -s, a]
    expect: accept
    backend_args: [mr, create, --head, group/project, --yes, --repo, group/project, --title=-x, --source-branch, a]

  # The content rules (D149).
  - name: the editor as the description
    args: [mr, create, -R, group/project, -t, T, -s, a, -d, "-"]
    expect: refuse
    reason: bad_format
  - name: the editor as the description, joined
    args: [mr, create, -R, group/project, -t, T, -s, a, --description=-]
    expect: refuse
    reason: bad_format
  - name: a quick action on the first line
    args: [mr, create, -R, group/project, -t, T, -s, a, -d, "/merge"]
    expect: refuse
    reason: bad_format
  - name: a quick action after spaces on a later line
    args: [mr, create, -R, group/project, -t, T, -s, a, -d, "Fix.\n  /merge"]
    expect: refuse
    reason: bad_format
  - name: a quick action after a tab on a later line
    args: [mr, create, -R, group/project, -t, T, -s, a, -d, "Fix.\n\t/approve"]
    expect: refuse
    reason: bad_format
  - name: a quick action in capitals
    args: [mr, create, -R, group/project, -t, T, -s, a, "--description=Fix.\n/MERGE"]
    expect: refuse
    reason: bad_format
  - name: a line feed in a value that is not content
    args: [mr, create, -R, group/project, -t, "T\n/merge", -s, a]
    expect: refuse
    reason: bad_format
  - name: a tab in a value that is not content
    args: [mr, create, -R, group/project, -t, "a\tb", -s, a]
    expect: refuse
    reason: bad_format
  - name: an empty description
    args: [mr, create, -R, group/project, -t, T, -s, a, -d, ""]
    expect: refuse
    reason: bad_format
  - name: a description given twice
    args: [mr, create, -R, group/project, -t, T, -s, a, -d, x, -d, y]
    expect: refuse
    reason: repeated_flag

  # The flags the gateway adds, given by the caller in every form.
  - name: the head given
    args: [mr, create, -R, group/project, -t, T, -s, a, --head, other/project]
    expect: refuse
    reason: forbidden_flag
  - name: the head given joined
    args: [mr, create, -R, group/project, -t, T, -s, a, --head=other/project]
    expect: refuse
    reason: forbidden_flag
  - name: the head given short
    args: [mr, create, -R, group/project, -t, T, -s, a, -H, other/project]
    expect: refuse
    reason: forbidden_flag
  - name: the head given short and attached
    args: [mr, create, -R, group/project, -t, T, -s, a, -Hother/project]
    expect: refuse
    reason: unknown_flag
  - name: the head given short and joined
    args: [mr, create, -R, group/project, -t, T, -s, a, -H=other/project]
    expect: refuse
    reason: unknown_flag
  - name: the head given equal to the repo
    args: [mr, create, -R, group/project, -t, T, -s, a, --head, group/project]
    expect: refuse
    reason: forbidden_flag
  - name: yes given
    args: [mr, create, -R, group/project, -t, T, -s, a, --yes]
    expect: refuse
    reason: forbidden_flag
  - name: yes given short
    args: [mr, create, -R, group/project, -t, T, -s, a, -y]
    expect: refuse
    reason: forbidden_flag
  - name: yes given false
    args: [mr, create, -R, group/project, -t, T, -s, a, --yes=false]
    expect: refuse
    reason: forbidden_flag

  # The write's target and the other values.
  - name: no target
    args: [mr, create, -t, T, -s, a]
    expect: refuse
    reason: target_missing
  - name: the target from a hint
    args: [mr, create, -t, T, -s, a]
    hints: {git_remote: group/project}
    expect: refuse
    reason: target_missing
  - name: a project path that names a host
    args: [mr, create, -R, gitlab.example.test/group/project, -t, T, -s, a]
    expect: refuse
    reason: bad_format
  - name: a first segment with a dot
    args: [mr, create, -R, my.group/project, -t, T, -s, a]
    expect: refuse
    reason: bad_format
  - name: the same path is a read target
    args: [mr, list, -R, my.group/project]
    expect: accept
    backend_args: [mr, list, --repo, my.group/project]
  - name: no title
    args: [mr, create, -R, group/project, -s, a]
    expect: refuse
    reason: missing_argument
  - name: no source branch
    args: [mr, create, -R, group/project, -t, T]
    expect: refuse
    reason: missing_argument
  - name: a branch with a colon
    args: [mr, create, -R, group/project, -t, T, -s, "main:evil"]
    expect: refuse
    reason: bad_format
  - name: a branch that is a flag
    args: [mr, create, -R, group/project, -t, T, --source-branch=-x]
    expect: refuse
    reason: bad_format
  - name: two labels in one value
    args: [mr, create, -R, group/project, -t, T, -s, a, -l, "bug,urgent"]
    expect: refuse
    reason: bad_format
  - name: a label with a quote
    args: [mr, create, -R, group/project, -t, T, -s, a, -l, 'say "hi"']
    expect: refuse
    reason: bad_format
  - name: two assignees in one value
    args: [mr, create, -R, group/project, -t, T, -s, a, -a, "jane,joe"]
    expect: refuse
    reason: bad_format
  - name: an assignee with an at sign
    args: [mr, create, -R, group/project, -t, T, -s, a, -a, "@jane"]
    expect: refuse
    reason: bad_format
  - name: an assignee that is a flag
    args: [mr, create, -R, group/project, -t, T, -s, a, --assignee=-x]
    expect: refuse
    reason: bad_format
  - name: a reviewer with a leading dot
    args: [mr, create, -R, group/project, -t, T, -s, a, --reviewer, .jane]
    expect: refuse
    reason: bad_format
  - name: a refused flag
    args: [mr, create, -R, group/project, -t, T, -s, a, --push]
    expect: refuse
    reason: forbidden_flag
  - name: an unknown flag
    args: [mr, create, -R, group/project, -t, T, -s, a, --fill]
    expect: refuse
    reason: unknown_flag
  - name: a positional
    args: [mr, create, -R, group/project, -t, T, -s, a, extra]
    expect: refuse
    reason: unexpected_argument

  # Writes inside a secondary target (D153). The project of an issue key.
  - name: a comment on an issue key
    args: [jira, comment, create, ABC-1, --site, jira.example.test]
    expect: accept
    command: jira comment create
    target: {kind: site, value: jira.example.test}
    secondary_target: {kind: project, value: ABC}
    backend_args: [jira, comment, create, ABC-1, --site, jira.example.test]
  - name: a key with a digit and an underscore, ten digits
    args: [jira, comment, create, AB_1-1234567890, --site, jira.example.test, --body, "Done."]
    expect: accept
    secondary_target: {kind: project, value: AB_1}
    backend_args: [jira, comment, create, AB_1-1234567890, --site, jira.example.test, --body, "Done."]
  - name: an issue number names no project
    args: [jira, comment, create, "10001", --site, jira.example.test]
    expect: refuse
    reason: bad_format
  - name: a key in lower case
    args: [jira, comment, create, abc-1, --site, jira.example.test]
    expect: refuse
    reason: bad_format
  - name: a key in mixed case
    args: [jira, comment, create, Abc-1, --site, jira.example.test]
    expect: refuse
    reason: bad_format
  - name: a key with no number
    args: [jira, comment, create, ABC-, --site, jira.example.test]
    expect: refuse
    reason: bad_format
  - name: a number with no project
    args: [jira, comment, create, "--site", jira.example.test, "--", "-123"]
    expect: refuse
    reason: bad_format
  - name: a key with a leading dash
    args: [jira, comment, create, --site, jira.example.test, "--", "-ABC-1"]
    expect: refuse
    reason: bad_format
  - name: a key with a leading dash, as a flag
    args: [jira, comment, create, -ABC-1, --site, jira.example.test]
    expect: refuse
    reason: unknown_flag
  - name: issue number zero
    args: [jira, comment, create, ABC-0, --site, jira.example.test]
    expect: refuse
    reason: bad_format
  - name: a leading zero
    args: [jira, comment, create, ABC-01, --site, jira.example.test]
    expect: refuse
    reason: bad_format
  - name: eleven digits
    args: [jira, comment, create, ABC-12345678901, --site, jira.example.test]
    expect: refuse
    reason: bad_format
  - name: two dashes
    args: [jira, comment, create, ABC--1, --site, jira.example.test]
    expect: refuse
    reason: bad_format
  - name: a second number
    args: [jira, comment, create, ABC-1-2, --site, jira.example.test]
    expect: refuse
    reason: bad_format
  - name: a project key that starts with a digit
    args: [jira, comment, create, 1ABC-1, --site, jira.example.test]
    expect: refuse
    reason: bad_format
  - name: a project key that starts with an underscore
    args: [jira, comment, create, _ABC-1, --site, jira.example.test]
    expect: refuse
    reason: bad_format
  - name: a space in the key
    args: [jira, comment, create, "ABC 1", --site, jira.example.test]
    expect: refuse
    reason: bad_format
  - name: a trailing space
    args: [jira, comment, create, "ABC-1 ", --site, jira.example.test]
    expect: refuse
    reason: bad_format
  - name: an issue ARI
    args: [jira, comment, create, "ari:cloud:jira::issue/10001", --site, jira.example.test]
    expect: refuse
    reason: bad_format
  - name: an issue URL
    args: [jira, comment, create, "https://jira.example.test/browse/ABC-1", --site, jira.example.test]
    expect: refuse
    reason: bad_format
  - name: a key with a path
    args: [jira, comment, create, "ABC-1/../XYZ-1", --site, jira.example.test]
    expect: refuse
    reason: bad_format
  - name: no issue
    args: [jira, comment, create, --site, jira.example.test]
    expect: refuse
    reason: missing_argument
  - name: no site
    args: [jira, comment, create, ABC-1]
    expect: refuse
    reason: target_missing

  # A write whose issue may be a number: a number names no project, and a
  # write acts only in a project it names.
  - name: a note on an issue key
    args: [jira, comment, note, ABC-7, --site, jira.example.test]
    expect: accept
    secondary_target: {kind: project, value: ABC}
    backend_args: [jira, comment, note, ABC-7, --site, jira.example.test]
  - name: a note on an issue number
    args: [jira, comment, note, "10001", --site, jira.example.test]
    expect: refuse
    reason: missing_secondary

  # A page, by its id.
  - name: a page update
    args: [confluence, page, update, "12345", --site, jira.example.test, --title, New title]
    expect: accept
    command: confluence page update
    target: {kind: site, value: jira.example.test}
    secondary_target: {kind: page, value: "12345"}
    backend_args: [confluence, page, update, "12345", --site, jira.example.test, --title, New title]
  - name: page zero
    args: [confluence, page, update, "0", --site, jira.example.test]
    expect: refuse
    reason: bad_format
  - name: a page with a leading zero
    args: [confluence, page, update, "012345", --site, jira.example.test]
    expect: refuse
    reason: bad_format
  - name: a page title as the id
    args: [confluence, page, update, Release notes, --site, jira.example.test]
    expect: refuse
    reason: bad_format
  - name: a page URL
    args: [confluence, page, update, "https://jira.example.test/wiki/pages/12345", --site, jira.example.test]
    expect: refuse
    reason: bad_format
  - name: a page ARI
    args: [confluence, page, update, "ari:cloud:confluence::page/12345", --site, jira.example.test]
    expect: refuse
    reason: bad_format
  - name: no page
    args: [confluence, page, update, --site, jira.example.test]
    expect: refuse
    reason: missing_argument

  # File flags (D153): the core takes only the tg client's placeholder,
  # tg-file:<n> at a flag whose file goes in, tg-out:<n> at one whose file
  # comes out; never a path, and never a placeholder anywhere else.
  - name: a body file, an edits file and an output file
    args: [confluence, page, put, "12345", --site, jira.example.test, --body-file, "tg-file:0", -e, "tg-file:1", --output-file, "tg-out:2"]
    expect: accept
    command: confluence page put
    secondary_target: {kind: page, value: "12345"}
    backend_args: [confluence, page, put, "12345", --site, jira.example.test, --body-file, "tg-file:0", --edits-file, "tg-file:1", --output-file, "tg-out:2"]
  - name: a placeholder joined to its flag
    args: [confluence, page, put, "12345", --site, jira.example.test, "--body-file=tg-file:7"]
    expect: accept
    backend_args: [confluence, page, put, "12345", --site, jira.example.test, --body-file, "tg-file:7"]
  - name: a read into an output file, short form
    args: [confluence, page, get, "12345", --site, jira.example.test, -O, "tg-out:0"]
    expect: accept
    command: confluence page get
    backend_args: [confluence, page, get, "12345", --site, jira.example.test, --output-file, "tg-out:0"]
  - name: a path as the body file
    args: [confluence, page, put, "12345", --site, jira.example.test, --body-file, page.html]
    expect: refuse
    reason: bad_format
  - name: a Windows path as the body file
    args: [confluence, page, put, "12345", --site, jira.example.test, --body-file, 'C:\pages\page.html']
    expect: refuse
    reason: bad_format
  - name: a path that climbs out as the output file
    args: [confluence, page, get, "12345", --site, jira.example.test, --output-file, ../../.git/hooks/pre-commit]
    expect: refuse
    reason: bad_format
  - name: the env file as the body file
    args: [confluence, page, put, "12345", --site, jira.example.test, --body-file, .env]
    expect: refuse
    reason: bad_format
  - name: an output placeholder at a flag whose file goes in
    args: [confluence, page, put, "12345", --site, jira.example.test, --body-file, "tg-out:0"]
    expect: refuse
    reason: bad_format
  - name: an input placeholder at a flag whose file comes out
    args: [confluence, page, get, "12345", --site, jira.example.test, --output-file, "tg-file:0"]
    expect: refuse
    reason: bad_format
  - name: a placeholder with a leading zero
    args: [confluence, page, put, "12345", --site, jira.example.test, --body-file, "tg-file:00"]
    expect: refuse
    reason: bad_format
  - name: a placeholder past the last index
    args: [confluence, page, put, "12345", --site, jira.example.test, --body-file, "tg-file:8"]
    expect: refuse
    reason: bad_format
  - name: a placeholder with a sign
    args: [confluence, page, put, "12345", --site, jira.example.test, --body-file, "tg-file:-1"]
    expect: refuse
    reason: bad_format
  - name: a placeholder with a path after it
    args: [confluence, page, put, "12345", --site, jira.example.test, --body-file, "tg-file:0/../x"]
    expect: refuse
    reason: bad_format
  - name: a placeholder in capitals
    args: [confluence, page, put, "12345", --site, jira.example.test, --body-file, "TG-FILE:0"]
    expect: refuse
    reason: bad_format
  - name: an empty body file
    args: [confluence, page, put, "12345", --site, jira.example.test, "--body-file="]
    expect: refuse
    reason: bad_format
  - name: a body file given twice
    args: [confluence, page, put, "12345", --site, jira.example.test, --body-file, "tg-file:0", --body-file, "tg-file:1"]
    expect: refuse
    reason: repeated_flag
  - name: a placeholder in a flag that takes no file
    args: [confluence, page, put, "12345", --site, jira.example.test, --title, "tg-file:0"]
    expect: refuse
    reason: bad_format
  - name: an output placeholder in a flag that takes no file
    args: [confluence, page, put, "12345", --site, jira.example.test, "--title=tg-out:0"]
    expect: refuse
    reason: bad_format
  - name: a placeholder as the site
    args: [confluence, page, put, "12345", --site, "tg-file:0"]
    expect: refuse
    reason: bad_format
  - name: a placeholder as a positional
    args: [jira, comment, note, "tg-file:0", --site, jira.example.test]
    expect: refuse
    reason: bad_format
  - name: a placeholder as content
    args: [jira, comment, create, ABC-1, --site, jira.example.test, --body, "tg-file:0"]
    expect: refuse
    reason: bad_format
  - name: a file flag on a command that has none
    args: [jira, comment, create, ABC-1, --site, jira.example.test, --body-file, "tg-file:0"]
    expect: refuse
    reason: unknown_flag
`

// WritesFiles maps each file name in the wr pack to its content.
func WritesFiles() map[string]string {
	return map[string]string{
		"pack.yaml":    WritesPackYAML,
		"grammar.yaml": WritesGrammarYAML,
		"tests.yaml":   WritesTestsYAML,
	}
}

// WriteWrites writes the wr pack into root/wr, with any file replaced by
// the matching entry in override, and returns the pack folder. root must be
// a folder the caller owns, such as one from t.TempDir().
func WriteWrites(root string, override map[string]string) (string, error) {
	dir := filepath.Join(root, "wr")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	files := WritesFiles()
	for name, content := range override {
		files[name] = content
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			return "", err
		}
	}
	return dir, nil
}
