package fakebackend

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// MCPPackOptions shape the fake MCP test pack, whose server is the fake
// backend run as "fakebk mcp" (stdio) or "fakebk mcp-http".
type MCPPackOptions struct {
	// HTTP makes the server speak streamable HTTP instead of stdio.
	HTTP bool
	// Env is added to the pack's environment.set (FAKEMCP_* settings).
	Env map[string]string
	// RequireKey makes FAKE_API_KEY a required credential variable.
	RequireKey bool
	// HasEnvironments marks the repository kind as having environments.
	HasEnvironments bool
	// MaxOutputBytes and TimeoutSeconds are the pack's limits (defaults
	// 1 MiB and 20 s).
	MaxOutputBytes int
	TimeoutSeconds int
	// IdleSeconds is the server's idle time (default 60).
	IdleSeconds int
	// Name is the serverInfo.name the pack expects (default fake-mcp).
	Name string
}

// MCPPackID is the fake MCP pack's id and command word.
const MCPPackID = "fakemcp"

// MCPHostEnv is the variable the fake MCP pack puts the connection's URL in.
const MCPHostEnv = "FAKE_MCP_URL"

const mcpPackTemplate = `schema: tg-pack/v0
id: fakemcp
title: Fake MCP server for tests
adapter: mcp
command: fakemcp
server:
  transport: %s
  command: fakebk
  args: [%s]
%s  name: %s
  start_seconds: 30
  idle_seconds: %d
targets:
  - kind: repository
    has_environments: %t
connection:
  host:
    env: FAKE_MCP_URL
    scheme: https
  credential:
%s    variable_patterns:
      - {prefix: "DEMO_", suffix: "_PASSWORD"}
environment:
  set:
    NO_COLOR: "1"
%s
  never:
    - FAKE_TARGET
limits:
  timeout_seconds: %d
  max_output_bytes: %d
  concurrency: 4
grammars:
  - file: grammar.yaml
    versions: ">=1.0.0 <2.0.0"
tests:
  - tests.yaml
`

const mcpGrammar = `schema: tg-grammar/v0
pack: fakemcp
versions: ">=1.0.0 <2.0.0"
shared_flags:
  repo: {long: --repo, type: string, format: project-path, target: repository}
commands:
  - path: echo
    tool: echo
    summary: Echo the arguments and environment.
    operation: read
    risk: low
    free_form: true
    target: {required: true, from: [flag:repo]}
    use: [repo]
    flags:
      - {long: --label, type: string, repeatable: true}
      - {long: --count, type: int, min: 1, max: 10}
      - {long: --verbose, type: bool}
      - {long: --mode, type: enum, values: [a, b]}
      - {long: --filter, type: json, json_schema: {type: object}, free_form: true}
      - {long: --output-dir, property: output_folder, type: string, gateway_only: true, gateway_value: work_folder}
  - path: structured
    tool: structured
    summary: Answer with structured content.
    operation: read
    risk: low
    target: {required: true, from: [flag:repo]}
    use: [repo]
  - path: sleep
    tool: sleep
    summary: Sleep, then answer.
    operation: read
    risk: low
    target: {required: true, from: [flag:repo]}
    use: [repo]
    flags:
      - {long: --ms, type: int, min: 0, max: 600000}
  - path: crash
    tool: crash
    summary: Crash during the call.
    operation: read
    risk: low
    target: {required: true, from: [flag:repo]}
    use: [repo]
  - path: big
    tool: big
    summary: Answer with a large text.
    operation: read
    risk: low
    target: {required: true, from: [flag:repo]}
    use: [repo]
    flags:
      - {long: --bytes, type: int, min: 0, max: 100000000}
  - path: fail
    tool: fail
    summary: A tool error.
    operation: read
    risk: low
    target: {required: true, from: [flag:repo]}
    use: [repo]
  - path: rpcerror
    tool: rpcerror
    summary: A JSON-RPC error.
    operation: read
    risk: low
    target: {required: true, from: [flag:repo]}
    use: [repo]
  - path: image
    tool: image
    summary: An image and a text.
    operation: read
    risk: low
    target: {required: true, from: [flag:repo]}
    use: [repo]
  - path: write-file
    tool: write_file
    summary: Write a result file into the work folder.
    operation: read
    risk: low
    target: {required: true, from: [flag:repo]}
    use: [repo]
    flags:
      - {long: --output-dir, property: output_folder, type: string, gateway_only: true, gateway_value: work_folder}
  - path: ping-first
    tool: ping_first
    summary: Ping the client, then answer.
    operation: read
    risk: low
    target: {required: true, from: [flag:repo]}
    use: [repo]
  - path: write-thing
    tool: write_thing
    summary: A write that must never run.
    operation: write
    risk: high
    target: {required: true, from: [flag:repo]}
    use: [repo]
`

const mcpTests = `schema: tg-pack-tests/v0
pack: fakemcp
grammar: grammar.yaml
cases:
  - name: echo
    args: [echo, --repo, a/b, --count, "3"]
    expect: accept
    backend_args: [echo, --repo, a/b, --count, "3"]
    tool: echo
    tool_arguments: {repo: a/b, count: 3}
  - name: no target
    args: [echo]
    expect: refuse
    reason: target_missing
`

// WriteMCPPack writes the fake MCP test pack into packsDir/fakemcp.
// packsDir must be a folder the caller owns.
func WriteMCPPack(packsDir string, o MCPPackOptions) error {
	if o.MaxOutputBytes == 0 {
		o.MaxOutputBytes = 1 << 20
	}
	if o.TimeoutSeconds == 0 {
		o.TimeoutSeconds = 20
	}
	if o.IdleSeconds == 0 {
		o.IdleSeconds = 60
	}
	if o.Name == "" {
		o.Name = "fake-mcp"
	}
	transport, arg, httpBlock := "stdio", "mcp", ""
	if o.HTTP {
		transport, arg = "http", "mcp-http"
		httpBlock = "  http: {port_env: FAKE_MCP_PORT, path: /mcp}\n"
	}
	vars := ""
	if o.RequireKey {
		vars = "    variables: [FAKE_API_KEY]\n"
	}
	var extra []string
	for k, v := range o.Env {
		extra = append(extra, fmt.Sprintf("    %s: %q", k, v))
	}
	dir := filepath.Join(packsDir, MCPPackID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	files := map[string]string{
		"pack.yaml": fmt.Sprintf(mcpPackTemplate, transport, arg, httpBlock, o.Name, o.IdleSeconds, o.HasEnvironments, vars,
			strings.Join(extra, "\n"), o.TimeoutSeconds, o.MaxOutputBytes),
		"grammar.yaml": mcpGrammar,
		"tests.yaml":   mcpTests,
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// MCPServerConfig is the config.yaml section that says where a fake MCP
// pack's server is installed: dir must exist; the version is 1.2.3.
func MCPServerConfig(packID, dir string) string {
	return fmt.Sprintf("mcp_servers:\n  %s:\n    dir: %q\n    version: \"1.2.3\"", packID, filepath.ToSlash(dir))
}
