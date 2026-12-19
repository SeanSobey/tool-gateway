# Claude Code permission rules for tg

`claude-code-settings.json` is a `permissions` block for Claude Code. It allows `tg` and
denies the raw command-line tools that tg's packs run, so an agent that reaches for `glab`
or `sf` is refused and told to use `tg`. The user guide, "Keep agents on tg", says what the
rules do and do not do. In short: they are a guard rail, not a wall.

## Where it goes

Merge the block into one of these files. Do not replace the file: keep its other settings,
and add these entries to an existing `permissions.allow` and `permissions.deny` list.

- The project's `.claude/settings.json` (shared with the team through git), or
  `.claude/settings.local.json` (yours only).
- Your own user settings file, `settings.json` in your `.claude` folder in your home
  folder, to apply to every project.

Deny rules win over allow rules in Claude Code (deny, then ask, then allow; an allow rule
cannot carve an exception out of a deny rule), so the deny list holds even where another
file allows a tool. Rules are written as `Bash(glab *)`, the form Claude Code's permission
dialog writes; `Bash(glab:*)` means the same.

Each rule is there twice: once for the `Bash` tool and once for the `PowerShell` tool, which
Claude Code uses on Windows and which has rules of its own. A deny rule also catches the
command inside a compound line (`tg ... && glab ...`). The rule syntax and its limits are in
Claude Code's documentation: https://code.claude.com/docs/en/permissions

## What is denied, and why

Each name comes from a pack's `executable:` in `packs/*/pack.yaml`, with both the bare name
and the Windows name the pack gives. A rule matches the name followed by a space, so
`glab *` does not cover `glab.exe`, which is why both are listed.

| Tool | Pack | Names denied |
|------|------|--------------|
| GitLab | `glab` | `glab`, `glab.exe` |
| Salesforce | `sf` | `sf`, `sf.cmd` |
| Atlassian | `twg` | `twg`, `twg.exe` |
| Grafana | `gcx` | `gcx`, `gcx.exe` |
| Rundeck | `rd` | `rd`, `rd.bat` |
| Teams | `m365` | `m365`, `m365.cmd` |
| SQL Server | `sqlcmd` | `sqlcmd`, `sqlcmd.exe` |
| PostgreSQL | `psql` | `psql`, `psql.exe` |
| Consul | `consul` | `consul`, `consul.exe` |

An MCP pack whose server runs through `node` and a script has no
command of its own, so there is no command name to deny, and denying `node` would break
ordinary work. Two other doors need their own rules, and the file has them.

### `tg approve` (D153)

`Bash(tg approve*)`, `Bash(tg.exe approve*)`, `PowerShell(tg approve*)` and
`PowerShell(tg.exe approve*)` deny the agent `tg approve` (by either name), the command a
person runs in their own terminal to approve a write that exited 125 ("approval pending").
In modes 1 and 2 the agent runs as the person, so tg's own checks (a terminal on standard
input and error, no `TG_SCOPE`) are a guard-rail: an agent that opened a new console window
could get past them. This rule, and the person reading what they approve, are the rest of
the guard (threat model C30). Deny wins over the `tg *` allow above. The rule also covers
`tg approvals` (the list), which an agent does not need: the 125 message names the id.

### Skill scripts run with `node`

Some agent skills call a system with a small script run by `node`. These rules deny `node`
(and `node.exe`) running such a script, as an example, for Bash and PowerShell:

- `node *example-skill.mjs*`

The `*` before the script name makes the rule match a bare name, a relative path and a full
path, quoted or not (`node example-skill.mjs`, `node "C:\skills\example\example-skill.mjs" ...`), and the
`*` after it matches the script's arguments. Other `node` commands are not touched. If your
skill script has another file name, add a rule of the same shape for it.

### MCP servers

`mcp__<server>__*` denies every tool of one MCP server. The file denies the servers that
cover systems tg covers:

| Server name | System |
|-------------|--------|
| `gitlab` | GitLab (its own MCP endpoint) |
| `example-mcp-server` | Any other system tg covers: one rule per server, under its own name |

These are example names. A rule matches
the name your own configuration gives the server, so check yours before merging: run `/mcp`
in Claude Code to list the servers, or look in your `.mcp.json` and settings files. Rename
or add a rule for each server of yours that reaches GitLab, Salesforce, Atlassian or Grafana. A name with a dot or space has them replaced by `_` in the rule.
Removing the MCP entry is still the stronger step (see the guide).

## After merging

Check with `/permissions` in Claude Code that the rules are listed. Rules match the command
as written, so a full path to the program (`C:\tools\glab.exe`), or a shell or interpreter
that starts it (`bash -c "glab ..."`, `pwsh -c "glab ..."`), gets around them; Claude Code's
documentation says the same of its own rules. That is why the guide also says to sign the
raw tools out. The `node` rules have the same limits: a script copied under another name,
or started through `bash -c`, is not matched. A hard block needs a PreToolUse hook or Claude
Code's sandbox, which this example does not provide.

These rules only stop the mistake. Tell the agent to use tg in the first place with the
block in `claude-code-instructions.md`, and merge both files.

None of these rules has been tried in a live Claude Code session. Try each kind once after
merging: `glab --version`, `node example-skill.mjs` (any script of that name) and a call to one
of the denied MCP servers should each be refused, and `tg whoami` should run without a
prompt.
