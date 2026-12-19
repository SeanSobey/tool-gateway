# A parent agent hands a subagent a narrower scope, and a tenant
# administrator caps what merge request lists may ask for. Invented names only:
# replace "group" with the group to allow.
#
# Run by the parent, in its own shell, with the bug-analysis profile chosen
# (examples/bug-analysis-profile.ps1). The scope can only narrow what this
# session may do: the core refuses any part that is wider.

$ErrorActionPreference = 'Stop'
$env:TG_PROFILE = 'bug-analysis'

# A tenant administrator: every "glab mr list" stays small and returns JSON. The
# constraints are checked against the glab grammar when the rule is written.
tg admin policy rule add --effect allow --pack glab --command 'mr list' `
    --argument-constraints '{"flags":{"--per-page":{"max":20,"absent":{"fill":20}},"--output":{"fixed":"json"}}}' `
    --limits '{"rate":{"calls":30,"window_seconds":60},"timeout_seconds":30}' `
    --reason 'merge request lists stay small'

# The parent: two commands, one group, half an hour, 50 calls. The token is
# printed once, with the line that sets TG_SCOPE for the subagent.
tg scope create --allow 'glab mr list' --allow 'glab mr view' `
    --target 'glab repository group/*' --ttl 30m --max-calls 50 `
    --reason 'subagent reads merge requests'

# In the subagent's environment only (never the parent's):
#   $env:TG_SCOPE = 'tg_scope_...'
#   tg glab mr list --repo group/project      # runs, with --output json and --per-page 20 added
#   tg glab mr list --repo group/project -P 50  # denied: above the maximum 20
#   tg glab ci status --repo group/project    # denied: not in the scope
#   tg admin tenant list                       # denied: a scope token changes and reads nothing

# Check without running or spending a call, then end it when the subagent is done:
#   tg admin policy test --scope <scope-id> glab mr view 12 --repo group/project
#   tg scope revoke <scope-id>
