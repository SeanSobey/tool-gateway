package packfixture

import (
	"os"
	"path/filepath"
)

// A third test pack, "dash", for two pack-format additions that no shipped
// pack uses yet: a grammar whose flags are written with one dash, as Go's
// flag package reads them (flag_style: single_dash, D125), and a credential
// variable that is optional (connection.credential.optional_variables,
// D126). It is shaped like a Go CLI that talks to one server over http: the
// server and its login are the connection's, so the flags that would name
// another are forbidden. Its test file holds the accepted forms and the
// hostile ones a single-dash parser must refuse; the hostile characters
// (unicode dashes) are in the Go tests, which build them from code points.

// DashPackYAML is the dash pack.yaml.
const DashPackYAML = `schema: tg-pack/v0
id: dash
title: Dash
adapter: cli
command: dash
executable:
  windows: dash.exe
  linux: dash
  version:
    args: ["-version"]
    pattern: 'dash v(\d+\.\d+\.\d+)'
targets:
  - kind: zone
    has_environments: true
connection:
  host:
    env: DASH_ADDR
    scheme: http
  credential:
    optional_variables: [DASH_TOKEN]
environment:
  never: [DASH_TOKEN_FILE, DASH_CACERT]
limits:
  timeout_seconds: 10
  max_output_bytes: 1000
  concurrency: 1
grammars:
  - file: grammar.yaml
    versions: ">=1.0.0 <2.0.0"
tests:
  - tests.yaml
onboarding:
  credential_help:
    local:
      text: Usually nothing; a read token only when the server asks for one. Press Enter to go without.
    docker:
      text: Usually nothing; a read token only when the server asks for one. Press Enter to go without.
  host_example: dash.example.test
  variables:
    - {name: DASH_TOKEN, prompt: A read token for the server}
  verify:
    command: zone list
  default_reads: [zone list, node list, member list]
`

// DashGrammarYAML is the dash grammar: single-dash flags, at_files, a
// required whitelisted target on node list, forbidden flags that would name
// another server or login, an added flag, a repeatable flag and a free-form
// filter that may not start with a dash (stdin).
const DashGrammarYAML = `schema: tg-grammar/v0
pack: dash
versions: ">=1.0.0 <2.0.0"
flag_style: single_dash
at_files: true
shared_flags:
  addr: {long: -http-addr, type: string, forbidden: "The server is the connection's."}
  token: {long: -token, type: string, forbidden: "The login is the connection's."}
  zone: {long: -zone, type: string, format: pg-database, target: zone}
  stale: {long: -stale, type: bool}
commands:
  - path: zone list
    summary: List the zones.
    operation: read
    risk: low
    target: {required: false, from: []}
    use: [stale, addr, token]
  - path: node list
    summary: List the nodes of one zone.
    operation: read
    risk: low
    free_form: true
    target: {required: true, from: [flag:zone]}
    added_flags:
      - {long: -no-color}
    use: [zone, stale, addr, token]
    flags:
      - {long: -detailed, type: bool}
      - {long: -near, type: string, max_length: 128}
      - {long: -node-meta, type: string, repeatable: true, max_length: 256}
      - {long: -limit, type: int, min: 1, max: 100}
      - {long: -filter, type: string, free_form: true, max_length: 2000, refused_start: {prefixes: ["-"]}}
      - {long: -wide, type: bool, forbidden: Lists the nodes of every federated zone.}
  - path: member list
    summary: List the members.
    operation: read
    risk: low
    target: {required: false, from: []}
    use: [addr, token]
    flags:
      - {long: -detailed, type: bool}
      - {long: -status, type: string, max_length: 256}
`

// DashTestsYAML is the dash test file.
const DashTestsYAML = `schema: tg-pack-tests/v0
pack: dash
grammar: grammar.yaml
cases:
  - name: zone list
    args: [zone, list]
    expect: accept
    command: zone list
    backend_args: [zone, list]
  - name: one dash and a separate value
    args: [node, list, -zone, dc1]
    expect: accept
    command: node list
    target: {kind: zone, value: dc1}
    backend_args: [node, list, -no-color, -zone, dc1]
  - name: two dashes are read as the same flag and rebuilt with one
    args: [node, list, --zone, dc1]
    expect: accept
    target: {kind: zone, value: dc1}
    backend_args: [node, list, -no-color, -zone, dc1]
  - name: one dash and an equals sign
    args: [node, list, -zone=dc1]
    expect: accept
    target: {kind: zone, value: dc1}
    backend_args: [node, list, -no-color, -zone, dc1]
  - name: two dashes and an equals sign
    args: [node, list, --zone=dc1]
    expect: accept
    target: {kind: zone, value: dc1}
    backend_args: [node, list, -no-color, -zone, dc1]
  - name: flags in grammar order
    args: [node, list, -near, web, -detailed, -zone, dc1, -stale]
    expect: accept
    backend_args: [node, list, -no-color, -zone, dc1, -stale, -detailed, -near, web]
  - name: a value that starts with a dash is joined
    args: [node, list, -zone, dc1, -near, -x]
    expect: accept
    backend_args: [node, list, -no-color, -zone, dc1, -near=-x]
  - name: a value that looks like a flag of the command is a value
    args: [node, list, -zone, dc1, -near, -stale]
    expect: accept
    backend_args: [node, list, -no-color, -zone, dc1, -near=-stale]
  - name: a joined value that starts with a dash
    args: [node, list, -zone, dc1, -near=-x]
    expect: accept
    backend_args: [node, list, -no-color, -zone, dc1, -near=-x]
  - name: a repeatable flag repeated in both forms
    args: [node, list, -zone, dc1, -node-meta, rack=a, --node-meta=zone=b]
    expect: accept
    backend_args: [node, list, -no-color, -zone, dc1, -node-meta, rack=a, -node-meta, zone=b]
  - name: an int
    args: [node, list, -zone, dc1, -limit, "5"]
    expect: accept
    backend_args: [node, list, -no-color, -zone, dc1, -limit, "5"]
  - name: a free-form filter
    args: [node, list, -zone, dc1, -filter, 'Meta.rack == "a"']
    expect: accept
    backend_args: [node, list, -no-color, -zone, dc1, -filter, 'Meta.rack == "a"']
  - name: the end of flags with nothing after it
    args: [node, list, -zone, dc1, --]
    expect: accept
    backend_args: [node, list, -no-color, -zone, dc1]
  - name: a bool set to false is left out
    args: [member, list, -detailed=false]
    expect: accept
    backend_args: [member, list]
  - name: a bool with two dashes set to true
    args: [member, list, --detailed=true]
    expect: accept
    backend_args: [member, list, -detailed]
  - name: no target
    args: [node, list]
    expect: refuse
    reason: target_missing
  - name: a non-repeatable flag repeated
    args: [node, list, -zone, dc1, -zone, dc2]
    expect: refuse
    reason: repeated_flag
  - name: a non-repeatable flag repeated in the other form
    args: [node, list, -zone, dc1, --zone=dc2]
    expect: refuse
    reason: repeated_flag
  - name: a bool repeated
    args: [member, list, -detailed, --detailed]
    expect: refuse
    reason: repeated_flag
  - name: another server
    args: [node, list, -zone, dc1, -http-addr, "http://other.example.test:8500"]
    expect: refuse
    reason: forbidden_flag
  - name: another login with two dashes
    args: [zone, list, --token, x]
    expect: refuse
    reason: forbidden_flag
  - name: a forbidden bool set to false
    args: [node, list, -zone, dc1, -wide=false]
    expect: refuse
    reason: forbidden_flag
  - name: the added flag typed
    args: [node, list, -zone, dc1, -no-color]
    expect: refuse
    reason: forbidden_flag
  - name: the added flag typed with two dashes
    args: [node, list, -zone, dc1, --no-color]
    expect: refuse
    reason: forbidden_flag
  - name: three dashes
    args: [node, list, ---zone, dc1]
    expect: refuse
    reason: unknown_flag
  - name: two dashes and an equals sign only
    args: [zone, list, --=x]
    expect: refuse
    reason: unknown_flag
  - name: one dash and an equals sign only
    args: [zone, list, -=x]
    expect: refuse
    reason: unknown_flag
  - name: a name in another case
    args: [node, list, -Zone, dc1]
    expect: refuse
    reason: unknown_flag
  - name: a short name
    args: [node, list, -z, dc1]
    expect: refuse
    reason: unknown_flag
  - name: bundled bools
    args: [node, list, -zone, dc1, -sd]
    expect: refuse
    reason: unknown_flag
  - name: an attached value
    args: [node, list, -zonedc1]
    expect: refuse
    reason: unknown_flag
  - name: help is not a flag of the backend
    args: [zone, list, -h]
    expect: refuse
    reason: unknown_flag
  - name: a flag abbreviation
    args: [node, list, -zone, dc1, -det]
    expect: refuse
    reason: unknown_flag
  - name: a value of the wrong format
    args: [node, list, -zone=-x]
    expect: refuse
    reason: bad_format
  - name: an empty value
    args: [node, list, -zone=]
    expect: refuse
    reason: bad_format
  - name: a file as the filter
    args: [node, list, -zone, dc1, -filter, "@f"]
    expect: refuse
    reason: bad_format
  - name: standard input as the filter
    args: [node, list, -zone, dc1, -filter, "-"]
    expect: refuse
    reason: bad_format
  - name: standard input as the filter, joined
    args: [node, list, -zone, dc1, -filter=-]
    expect: refuse
    reason: bad_format
  - name: a bool given a word
    args: [zone, list, -stale=yes]
    expect: refuse
    reason: bad_format
  - name: a bool given 1
    args: [zone, list, -stale=1]
    expect: refuse
    reason: bad_format
  - name: an int out of range
    args: [node, list, -zone, dc1, -limit, "0"]
    expect: refuse
    reason: out_of_range
  - name: a flag with no value at the end
    args: [node, list, -zone, dc1, -limit]
    expect: refuse
    reason: missing_argument
  - name: a lone dash
    args: [zone, list, "-"]
    expect: refuse
    reason: unexpected_argument
  - name: a positional
    args: [node, list, -zone, dc1, extra]
    expect: refuse
    reason: unexpected_argument
  - name: a flag after the end of flags
    args: [node, list, -zone, dc1, --, -stale]
    expect: refuse
    reason: unexpected_argument
  - name: an unknown command
    args: [kv, get, x]
    expect: refuse
    reason: unknown_command
  - name: a flag before the command words
    args: [-stale, zone, list]
    expect: refuse
    reason: unknown_command
`

// DashFiles maps each file name in the dash pack to its content.
func DashFiles() map[string]string {
	return map[string]string{
		"pack.yaml":    DashPackYAML,
		"grammar.yaml": DashGrammarYAML,
		"tests.yaml":   DashTestsYAML,
	}
}

// WriteDash writes the dash pack into root/dash, with any file replaced by
// the matching entry in override, and returns the pack folder. root must be
// a folder the caller owns, such as one from t.TempDir().
func WriteDash(root string, override map[string]string) (string, error) {
	dir := filepath.Join(root, "dash")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	files := DashFiles()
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
