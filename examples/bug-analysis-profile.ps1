# The bug-analysis profile for GitLab, as tg admin commands.
# Run by a platform administrator. It reads merge requests, issues, pipelines
# and files, in one group. Replace "group" with the group to allow.
#
# A request uses the profile with $env:TG_PROFILE = 'bug-analysis', or
# tg use --profile bug-analysis (default tenant only). The platform's and the
# tenant's own policies still apply: the profile only narrows them, so the
# tenant must allow and enable these commands, and whitelist the group, too.
#
# The glab grammar has no issue commands yet; "issue *" allows nothing until
# it has. It has no "glab api" either, so no project is reachable through an
# API path.

$ErrorActionPreference = 'Stop'
$why = 'bug analysis for GitLab'

tg admin profile create --platform --name bug-analysis `
    --description 'Read merge requests, issues, pipelines and files in one group' --reason $why

foreach ($pattern in 'mr *', 'issue *', 'ci *', 'repo view') {
    tg admin policy rule add --platform --profile bug-analysis --effect allow --pack glab `
        --command $pattern --reason $why
}

tg admin whitelist add --platform --profile bug-analysis --pack glab --kind repository `
    --pattern 'group/*' --reason $why
tg admin whitelist add --platform --profile bug-analysis --pack glab --kind group `
    --pattern 'group' --reason $why

# Check it without running anything:
tg admin policy test --profile bug-analysis glab mr list --repo group/project
tg admin policy test --profile bug-analysis glab mr list --repo other/project
