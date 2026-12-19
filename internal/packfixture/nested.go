package packfixture

import (
	"os"
	"path/filepath"
)

// A second test pack, "nest", with nested target kinds (decision
// D56): a site, and a project and a space inside it. Its "issue get"
// command names the project two ways, a --project flag and the key part of
// an issue key argument, which the twg pack cannot show because twg has no
// --project flag on any command it lists.

// NestedPackYAML is the nest pack.yaml.
const NestedPackYAML = `schema: tg-pack/v0
id: nest
title: Nest
adapter: cli
command: nest
executable:
  windows: nest.exe
  linux: nest
  version:
    args: ["--version"]
    pattern: 'nest (\d+\.\d+\.\d+)'
targets:
  - kind: site
  - kind: project
    parent: site
  - kind: space
    parent: site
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

// NestedGrammarYAML is the nest grammar.
const NestedGrammarYAML = `schema: tg-grammar/v0
pack: nest
versions: ">=1.0.0 <2.0.0"
shared_flags:
  site:
    long: --site
    short: -s
    type: string
    format: atlassian-site
    target: site
commands:
  - path: issue get
    summary: Show one issue.
    operation: read
    risk: low
    target:
      required: true
      from: [flag:site]
      secondary:
        kind: project
        from: [flag:project, argument:id]
    arguments:
      - { name: id, type: string, required: true, format: jira-issue, target: project }
    use: [site]
    flags:
      - { long: --project, type: string, format: jira-project, target: project }
  - path: issue query
    summary: Run a query.
    operation: read
    risk: low
    free_form: true
    target:
      required: true
      from: [flag:site]
      secondary:
        kind: project
        from: []
    arguments:
      - { name: q, type: string, required: true, free_form: true }
    use: [site]
  - path: page list
    summary: List pages.
    operation: read
    risk: low
    target:
      required: true
      from: [flag:site]
      secondary:
        kind: space
        required: true
        from: [flag:space]
    use: [site]
    flags:
      - { long: --space, type: string, format: confluence-space, target: space }
      - { long: --title, type: string, max_length: 50 }
`

// NestedTestsYAML is the nest test file.
const NestedTestsYAML = `schema: tg-pack-tests/v0
pack: nest
grammar: grammar.yaml
cases:
  - name: issue
    args: [issue, get, ABC-1, --site, jira.example.test]
    expect: accept
    target: { kind: site, value: jira.example.test }
    secondary_target: { kind: project, value: ABC }
    backend_args: [issue, get, ABC-1, --site, jira.example.test]
`

// NestedFiles maps each file name in the nest pack to its content.
func NestedFiles() map[string]string {
	return map[string]string{
		"pack.yaml":    NestedPackYAML,
		"grammar.yaml": NestedGrammarYAML,
		"tests.yaml":   NestedTestsYAML,
	}
}

// WriteNested writes the nest pack into root/nest, with any file replaced
// by the matching entry in override, and returns the pack folder. root must
// be a folder the caller owns, such as one from t.TempDir().
func WriteNested(root string, override map[string]string) (string, error) {
	dir := filepath.Join(root, "nest")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	files := NestedFiles()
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
