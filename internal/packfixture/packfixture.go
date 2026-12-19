// Package packfixture writes a small, valid test pack named "demo" into a
// folder that a test owns, so that tests can load it or change one file and
// check the error. Only tests import it.
package packfixture

import (
	"os"
	"path/filepath"
	"strings"
)

// PackYAML is the demo pack.yaml.
const PackYAML = `schema: tg-pack/v0
id: demo
title: Demo
adapter: cli
command: demo
executable:
  windows: demo.exe
  linux: demo
  version:
    args: ["--version"]
    pattern: 'demo (\d+\.\d+\.\d+)'
targets:
  - kind: repository
  - kind: group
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

// GrammarYAML is the demo grammar.
const GrammarYAML = `schema: tg-grammar/v0
pack: demo
versions: ">=1.0.0 <2.0.0"
shared_flags:
  repo:
    long: --repo
    short: -R
    type: string
    format: project-path
    target: repository
  group:
    long: --group
    short: -g
    type: string
    format: group-path
    target: group
commands:
  - path: item list
    summary: List items.
    operation: read
    risk: low
    target:
      required: true
      from: [flag:repo, flag:group, hint:git_remote]
    use: [repo, group]
    flags:
      - { long: --all, short: -A, type: bool }
      - { long: --count, short: -n, type: int, min: 1, max: 10 }
      - { long: --label, short: -l, type: string, repeatable: true }
      - { long: --since, type: date }
      - { long: --sort, type: enum, values: [asc, desc] }
      - { long: --name, type: string, max_length: 5 }
      - { long: --host, type: string, gateway_only: true }
      - { long: --web, short: -w, type: bool, forbidden: Opens a browser. }
  - path: item
    summary: Say hello.
    operation: read
    risk: low
    target:
      required: false
  - path: item view
    summary: View one repository.
    operation: read
    risk: medium
    target:
      required: true
      from: [argument:repository, hint:git_remote]
    arguments:
      - { name: repository, type: string, format: project-path, target: repository }
    flags:
      - { long: --branch, type: string, default_from: "hint:git_branch" }
  - path: item show
    summary: Show one item.
    operation: read
    risk: low
    target:
      required: false
    arguments:
      - { name: id, type: int, required: true, min: 1 }
      - { name: note, type: string }
`

// TestsYAML is the demo test file.
const TestsYAML = `schema: tg-pack-tests/v0
pack: demo
grammar: grammar.yaml
cases:
  - name: list
    args: [item, list, --repo, a/b]
    expect: accept
    command: item list
    target: { kind: repository, value: a/b }
    backend_args: [item, list, --repo, a/b]
  - name: no target
    args: [item, list]
    expect: refuse
    reason: target_missing
`

// Files maps each file name in the demo pack to its content.
func Files() map[string]string {
	return map[string]string{
		"pack.yaml":    PackYAML,
		"grammar.yaml": GrammarYAML,
		"tests.yaml":   TestsYAML,
	}
}

// Write writes the demo pack into root/demo, with any file replaced by the
// matching entry in override, and returns the pack folder. root must be a
// folder the caller owns, such as one from t.TempDir().
func Write(root string, override map[string]string) (string, error) {
	dir := filepath.Join(root, "demo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	files := Files()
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

// Replace returns s with old replaced by new once. It reports false when old
// is not in s, so a test can fail instead of silently testing the unchanged
// fixture.
func Replace(s, old, new string) (string, bool) {
	if !strings.Contains(s, old) {
		return s, false
	}
	return strings.Replace(s, old, new, 1), true
}
