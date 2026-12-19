package fakebackend

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// PackOptions set the limits and version range of the fake test pack.
type PackOptions struct {
	TimeoutSeconds int
	MaxOutputBytes int
	Concurrency    int
	// Versions is the grammar's version range. The fake reports 1.2.3.
	Versions string
	// Env is added to the pack's environment.set.
	Env map[string]string
	// HasEnvironments marks the repository target kind as belonging to
	// environments, so connections and rules of the pack take one.
	HasEnvironments bool
	// OptionalTarget adds the read command "list", whose target is
	// optional in the grammar (from --repo or the git remote hint).
	OptionalTarget bool
	// CacheSeconds, above zero, adds the read command "cached", whose
	// results may be reused for that long (the read cache and in-flight
	// sharing).
	CacheSeconds int
	// LocalFiles adds the read command "files", which the grammar marks
	// needs_local_files (it reads the caller's working folder), so a core
	// in a container refuses it.
	LocalFiles bool
	// ContainerRefused, when set, is the pack's container.refused reason:
	// a core in a container refuses its connections.
	ContainerRefused string
	// Listing adds the read command "items", which takes no target and
	// whose answer is a JSON list of repositories (the
	// onboarding target listing): --count N items, --width W pads each
	// path to W characters, --hostile adds items a listing must skip.
	Listing bool
	// Onboarding, when set, is appended to pack.yaml as it is: the pack's
	// onboarding block, starting with "onboarding:".
	Onboarding string
	// OptionalToken makes FAKE_TOKEN an optional credential variable
	// (connection.credential.optional_variables, D126) instead of the
	// isolated route's secret: a connection may supply it or not, in either
	// mode, and the backend gets it only when it does.
	OptionalToken bool
	// HostTarget adds the target kind server (with environments when
	// HasEnvironments is set) and makes it the connection's host
	// (connection.host.target: host-target routing), with the read command
	// "nodes", whose target is the server --server names: a tenant may then
	// have several fake connections in one environment, one per host.
	HostTarget bool
}

// hostTargetCommand is the grammar entry PackOptions.HostTarget adds.
const hostTargetCommand = `  - path: nodes
    summary: List the nodes of one server (host-target routing).
    operation: read
    risk: low
    target: {required: true, from: [flag:server]}
    flags:
      - {long: --server, type: string, format: hostname, target: server}
      - {long: --label, type: string}
`

// The fake pack's credential block, and the one OptionalToken gives it.
const (
	isolatedTokenBlock = "  credential:\n    host: {}\n    isolated:\n      config_dir_env: FAKE_CONFIG_DIR\n      secret_env: FAKE_TOKEN\n"
	optionalTokenBlock = "  credential:\n    optional_variables: [FAKE_TOKEN]\n    isolated:\n      config_dir_env: FAKE_CONFIG_DIR\n"
)

func (o PackOptions) withDefaults() PackOptions {
	if o.TimeoutSeconds == 0 {
		o.TimeoutSeconds = 20
	}
	if o.MaxOutputBytes == 0 {
		o.MaxOutputBytes = 1 << 20
	}
	if o.Concurrency == 0 {
		o.Concurrency = 4
	}
	if o.Versions == "" {
		o.Versions = ">=1.0.0 <2.0.0"
	}
	return o
}

// The pack's fixed environment settings, which tests check reach the backend.
const (
	PackPager   = "cat"
	PackNoColor = "1"
	HostEnv     = "FAKE_HOST"
)

const packTemplate = `schema: tg-pack/v0
id: fake
title: Fake backend for tests
adapter: cli
command: fake
executable:
  windows: fakebk.exe
  linux: fakebk
  version:
    args: ["--version"]
    pattern: 'fakebk (\d+\.\d+\.\d+)'
targets:
  - kind: repository
    has_environments: %t
  - kind: group
connection:
  host:
    env: FAKE_HOST
  credential:
    host: {}
    isolated:
      config_dir_env: FAKE_CONFIG_DIR
      secret_env: FAKE_TOKEN
%senvironment:
  set:
    PAGER: "cat"
    NO_COLOR: "1"
%s
limits:
  timeout_seconds: %d
  max_output_bytes: %d
  concurrency: %d
grammars:
  - file: grammar.yaml
    versions: "%s"
tests:
  - tests.yaml
`

const grammarTemplate = `schema: tg-grammar/v0
pack: fake
versions: "%s"
shared_flags:
  repo: {long: --repo, short: -R, type: string, format: project-path, target: repository}
  group: {long: --group, short: -g, type: string, format: group-path, target: group}
commands:
  - path: echo
    summary: Print the arguments, environment and folder as JSON.
    operation: read
    risk: low
    target: {required: true, from: [flag:repo, flag:group, hint:git_remote]}
    use: [repo, group]
    flags:
      - {long: --code, type: int, min: 0, max: 255}
      - {long: --stderr, type: string}
      - {long: --secret, type: string}
      - {long: --label, short: -l, type: string, repeatable: true}
      - {long: --web, short: -w, type: bool, forbidden: Opens a browser.}
      - {long: --host, type: string, gateway_only: true}
  - path: show
    summary: Show one item.
    operation: read
    risk: low
    target: {required: true, from: [flag:repo, hint:git_remote]}
    arguments:
      - {name: id, type: int, required: true, min: 1}
    use: [repo]
  - path: sleep
    summary: Sleep, then print slept.
    operation: read
    risk: low
    target: {required: true, from: [flag:repo, hint:git_remote]}
    use: [repo]
    flags:
      - {long: --ms, type: int, min: 0, max: 600000}
  - path: flood
    summary: Write output without end.
    operation: read
    risk: low
    target: {required: true, from: [flag:repo, hint:git_remote]}
    use: [repo]
  - path: spawn
    summary: Start a child process.
    operation: read
    risk: low
    target: {required: true, from: [flag:repo, hint:git_remote]}
    use: [repo]
    flags:
      - {long: --exit, type: bool}
  - path: push
    summary: A write that must never run.
    operation: write
    risk: high
    target: {required: true, from: [flag:repo]}
    use: [repo]
%s`

const testsYAML = `schema: tg-pack-tests/v0
pack: fake
grammar: grammar.yaml
cases:
  - name: echo
    args: [echo, --repo, a/b]
    expect: accept
    backend_args: [echo, --repo, a/b]
  - name: no target
    args: [echo]
    expect: refuse
    reason: target_missing
`

// WritePack writes the fake test pack into packsDir/fake. packsDir must be a
// folder the caller owns.
func WritePack(packsDir string, o PackOptions) error {
	o = o.withDefaults()
	dir := filepath.Join(packsDir, "fake")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var extra []string
	optional := ""
	if o.OptionalTarget {
		optional = optionalTargetCommand
	}
	if o.CacheSeconds > 0 {
		optional += fmt.Sprintf(cachedCommand, o.CacheSeconds)
	}
	if o.LocalFiles {
		optional += localFilesCommand
	}
	if o.Listing {
		optional += listingCommand
	}
	if o.HostTarget {
		optional += hostTargetCommand
	}
	container := ""
	if o.ContainerRefused != "" {
		container = fmt.Sprintf("container:\n  refused: %q\n", o.ContainerRefused)
	}
	for k, v := range o.Env {
		extra = append(extra, fmt.Sprintf("    %s: %q", k, v))
	}
	packYAML := fmt.Sprintf(packTemplate, o.HasEnvironments, container, strings.Join(extra, "\n"), o.TimeoutSeconds, o.MaxOutputBytes, o.Concurrency, o.Versions) + o.Onboarding
	if o.OptionalToken {
		if !strings.Contains(packYAML, isolatedTokenBlock) {
			return fmt.Errorf("the fake pack's credential block is not %q", isolatedTokenBlock)
		}
		packYAML = strings.Replace(packYAML, isolatedTokenBlock, optionalTokenBlock, 1)
	}
	if o.HostTarget {
		for _, r := range [][2]string{
			{"  - kind: group\n", fmt.Sprintf("  - kind: group\n  - kind: server\n    has_environments: %t\n", o.HasEnvironments)},
			{"    env: FAKE_HOST\n", "    env: FAKE_HOST\n    target: server\n"},
		} {
			if strings.Count(packYAML, r[0]) != 1 {
				return fmt.Errorf("the fake pack.yaml does not hold %q once", r[0])
			}
			packYAML = strings.Replace(packYAML, r[0], r[1], 1)
		}
	}
	files := map[string]string{
		"pack.yaml":    packYAML,
		"grammar.yaml": fmt.Sprintf(grammarTemplate, o.Versions, optional),
		"tests.yaml":   testsYAML,
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// Host is the upstream host test connections use.
const Host = "fake.example.test"

// WriteConfig writes config.yaml into stateDir. extra is appended as more
// top-level YAML lines. Connections are in the database.
func WriteConfig(stateDir, packsDir string, extra ...string) error {
	content := fmt.Sprintf("schema: tg-config/v0\npacks_dir: %q\n", filepath.ToSlash(packsDir))
	for _, e := range extra {
		content += e + "\n"
	}
	return os.WriteFile(filepath.Join(stateDir, "config.yaml"), []byte(content), 0o600)
}

// WriteLegacyConfig writes config.yaml as earlier versions did, with one connection
// for the fake pack.
func WriteLegacyConfig(stateDir, packsDir string, extra ...string) error {
	return WriteConfig(stateDir, packsDir, append([]string{"connections:\n  - pack: fake\n    host: " + Host}, extra...)...)
}

// WritePolicy writes policy.yaml into stateDir.
func WritePolicy(stateDir, content string) error {
	return os.WriteFile(filepath.Join(stateDir, "policy.yaml"), []byte(content), 0o600)
}

// AllowAll is a policy that allows every fake command on repository a/b and
// below group g.
const AllowAll = `schema: tg-policy/v0
allow:
  - name: fake-all
    pack: fake
    commands: ["echo", "show", "sleep", "flood", "spawn", "push"]
    targets:
      repository: ["a/b", "g/*"]
      group: ["g"]
`

// optionalTargetCommand is the grammar entry PackOptions.OptionalTarget adds.
const optionalTargetCommand = `  - path: list
    summary: List items; the target is optional in the grammar.
    operation: read
    risk: low
    target: {required: false, from: [flag:repo, hint:git_remote]}
    use: [repo]
`

// localFilesCommand is the grammar entry PackOptions.LocalFiles adds.
const localFilesCommand = `  - path: files
    summary: Read files in the caller's working folder.
    operation: read
    risk: low
    needs_local_files: true
    target: {required: true, from: [flag:repo, hint:git_remote]}
    use: [repo]
`

// listingCommand is the grammar entry PackOptions.Listing adds.
const listingCommand = `  - path: items
    summary: List repositories as JSON (not limited by the whitelist).
    operation: read
    risk: low
    target: {required: false, from: []}
    flags:
      - {long: --count, type: int, min: 0, max: 5000}
      - {long: --width, type: int, min: 0, max: 1000}
      - {long: --hostile, type: bool}
`

// cachedCommand is the grammar entry PackOptions.CacheSeconds adds.
const cachedCommand = `  - path: cached
    summary: Print like echo; the result may be reused.
    operation: read
    risk: low
    cache_seconds: %d
    target: {required: true, from: [flag:repo, hint:git_remote]}
    use: [repo]
    flags:
      - {long: --gate, type: string}
      - {long: --label, type: string}
      - {long: --size, type: int, min: 0, max: 1000000}
      - {long: --code, type: int, min: 0, max: 255}
`
