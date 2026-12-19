// GENERATED from api/openapi.yaml by `pnpm gen:api` (openapi-typescript). Do not edit.
// `pnpm gen:api --check` (run by `pnpm test`) fails when this file is stale.

export interface paths {
    "/auth/exchange": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Exchange a sign-in code from `tg ui` for a session token. The one operation that takes no token.
         * @description The code comes from the link `tg ui` opens; the core issued it to the person who ran
         *     `tg ui`, keeps only its hash, in memory, and accepts it once, within 60 seconds. The
         *     answer is a session token for that person, client kind `admin-ui`, bound to their
         *     default tenant (else their first membership) and no profile; on this API it acts as
         *     its person in every tenant they may reach. It lives 12 hours and can be revoked like
         *     any session. Keep it in `sessionStorage` and send it as `Authorization: Bearer`; the
         *     core never sets a cookie.
         *
         *     A wrong, used or expired code gets `401 invalid_code`, whatever was wrong with it. A
         *     code is used up when it is presented, even when the exchange then fails. After 10
         *     failed exchanges in a minute the core refuses every exchange, good codes included,
         *     with `429 too_many_attempts` until the minute has room; the minute slides, so
         *     failures that keep coming at that rate keep sign-in blocked while they continue. A
         *     request that sends an
         *     `Authorization` header gets `400 token_not_accepted` and its code is not read.
         */
        post: operations["exchangeSignInCode"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/me": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * Who the caller is, their memberships and the tenant their requests run in.
         * @description The selected tenant is the one named in the `X-TG-Tenant` header (id or name; what
         *     `TG_TENANT` sets), else the caller's default tenant. When neither gives a tenant the
         *     caller may use, `selected_tenant` is null and `selected_error` says why. `session` is
         *     the session the token names (or the scope's session), and `scope` the scope, for a
         *     scope token.
         */
        get: operations["getMe"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/me/default-tenant": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        /**
         * Choose the caller's default tenant (what `tg use` calls).
         * @description The caller must be a member of the tenant, platform administrator or not, because the
         *     default is used to run commands. The reason is optional and defaults to
         *     "chosen with tg use". Writes `person.default_tenant.set` unless nothing changes.
         */
        put: operations["setDefaultTenant"];
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** Tenants the caller belongs to (all tenants for a platform administrator). */
        get: operations["listTenants"];
        put?: never;
        /**
         * Create a team or department tenant. Writes `tenant.create`.
         * @description The creator is not made a member; add administrators with `POST /tenants/{tenant_id}/people`.
         */
        post: operations["createTenant"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** One tenant. */
        get: operations["getTenant"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/people": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** People with a current membership in the tenant, with their role. */
        get: operations["listPeople"];
        put?: never;
        /**
         * Add a person to the tenant, creating the person the first time they are added anywhere.
         * @description Writes `membership.create`, and `person.create` for a new person.
         */
        post: operations["addMember"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/people/{person_id}/remove": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * End a person's membership. Writes `membership.end`.
         * @description The membership row is kept with `until` set. The tenant's last administrator cannot be removed.
         */
        post: operations["removeMember"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/people/{person_id}/role": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        /**
         * Make a current member an administrator, or an administrator a member. Writes `membership.role.set`.
         * @description The tenant's last administrator cannot be made a member, as they cannot be removed.
         */
        put: operations["setMemberRole"];
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/credentials": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** The tenant's credential references, removed ones included. References only; never a secret. */
        get: operations["listCredentials"];
        put?: never;
        /**
         * Add a credential reference for an MCP backend (D52). Writes `credential_ref.create`.
         * @description `os_store` keeps one entry per variable in the Windows Credential Manager, under a name the
         *     gateway derives from the reference's id; set each with PUT .../secrets/{variable}.
         *     `volume_store` (docker mode) keeps them the same way, as files 0600 in the state
         *     folder's `secrets/` on the container's volume. A local core refuses `volume_store` and a
         *     core in docker mode refuses `os_store` (`invalid_provider`).
         *     `env_file` reads the variables, when a server starts, from the file it names, which must lie,
         *     by its real path, inside a folder `credentials.env_file_dirs` in config.yaml lists (D60;
         *     checked here and before every read). A connection names a reference with
         *     `credential_ref_id`; each reference serves one connection.
         */
        post: operations["createCredential"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/credentials/{credential_id}/secrets/{variable}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        /**
         * Set one secret of an `os_store` or `volume_store` reference. Writes `credential_ref.secret.set`, which holds the variable's name, never its value.
         * @description The record (`rotated_at`, the audit event) is committed first, then the store is written; when
         *     the store refuses, `credential_ref.secret.set_failed` is recorded and the answer is 502.
         *     The value goes to the credential store only. It is never stored in the database, logged,
         *     put in an audit event or returned, and an error never quotes it. `rotated_at` is set; a
         *     running server of a connection that uses the reference is replaced on its next call.
         */
        put: operations["setCredentialSecret"];
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/credentials/{credential_id}/remove": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Remove a credential reference. Writes `credential_ref.remove`.
         * @description Refused while an active connection uses it. The removal is committed first, then an
         *     `os_store` reference's entries are deleted from the credential store; an entry the store will
         *     not delete is named in a 502 `store_failed`, behind a reference that is already removed. The
         *     reference is kept, marked removed, and never used again.
         */
        post: operations["removeCredential"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/dashboard": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * Counts and 24-hour figures for the dashboard.
         * @description Built from the database on each request, in one read transaction of aggregate
         *     queries; no row of the window is read into the core. `command_counts`: `discovered`
         *     is every catalog command not removed, in every pack; `awaiting_review` the catalog's
         *     commands that are `new` or `changed`; `enabled` the tenant's settings switched on for
         *     a command that is not removed. `connection_health` counts the tenant's active
         *     connections by `last_health_status`. `volume_24h` is 24 buckets, one per hour (UTC):
         *     the current hour and the 23 before it, oldest first, counting the tenant's executions
         *     by decision; the window's rows are a range of the `(tenant_id, id)` index, since ids
         *     start with their time. `gateway_ms` is the 50th and 95th percentile (nearest rank) of
         *     the gateway's own time over those executions, `samples` how many there were (both
         *     percentiles are 0 when there were none), and `budget_ms` the target of
         *     `docs/architecture.md` section 11.
         */
        get: operations["getDashboard"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/commands": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * The tool catalog as seen by one tenant.
         * @description Every `command` row, joined with this tenant's `command_setting` (null when never set,
         *     which means disabled) and its grammar's version range. Sorted by pack, then path.
         */
        get: operations["listCommands"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/command-settings/{pack_id}/{command_path}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        /**
         * Switch a command on or off for one tenant.
         * @description Writes an audit event (`command.enable` or `command.disable`) with the reason, which is
         *     optional (D54): switching a reviewed read command on or off is routine, so a note is
         *     welcome but not demanded. A `command.enable` event's after image also carries the
         *     command's `operation` (D146).
         *     Enabling is refused with 409 when the command is a `write` of a pack whose writes are off
         *     on this core (config.yaml `writes.enabled`, D146), or its operation is neither `read` nor
         *     `write`, or it `exposes_credentials` (`operation_not_available`), or its review
         *     state is `new` or `changed` (`review_required`), or `removed` (`command_removed`).
         *     Enabling a write needs a reason of at least 8 characters (D149, `422 reason_required`).
         *     Only this route enables a write: a bundle import, onboarding and the personal policy
         *     file never do. Disabling is always allowed.
         *     Setting the value already set changes nothing and writes no event. A command with no
         *     setting is disabled. The executor refuses a command that is not enabled (decision
         *     source `command_setting`, exit 121), and also one enabled but `new` or `changed` since
         *     (it must be reviewed again). Errors: `404 command_not_found`, `422 missing_field`
         *     (`enabled`), `422 invalid_reason`, `422 reason_required` (a write).
         */
        put: operations["setCommandEnabled"];
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/commands/{command_id}/review": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Mark a new or changed command as reviewed. Platform administrators only.
         * @description Sets `review_state` to `reviewed` and writes `command.review`. Does not enable the
         *     command for any tenant. The reason is optional (D54); a missing or blank one is
         *     recorded as empty. Errors: `404 command_not_found`, `409 already_reviewed`,
         *     `409 command_removed`, `422 invalid_reason`.
         */
        post: operations["markCommandReviewed"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/executions": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** Execution history, newest first. */
        get: operations["listExecutions"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/executions/{execution_id}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * One execution with the rule, whitelist entry, person and connection that explain it.
         * @description The rule, whitelist entry and policy version number are looked up in the tenant's policy, then (for platform administrators only) in the platform's; otherwise they are null while their ids stay on the execution.
         */
        get: operations["getExecution"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/integrations": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * Every pack with its backend versions and grammars, and this tenant's connections.
         * @description Version probes run in the background after the core starts; this list waits for the probes still pending (each bounded by its pack's probe limit) so the versions it shows are the ones read.
         */
        get: operations["listIntegrations"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/connections": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** The tenant's connections, active and disabled. */
        get: operations["listConnections"];
        put?: never;
        /**
         * Add a connection. Writes `credential_ref.create` and `connection.create`.
         * @description A new connection is `active` and `not_checked`. In local mode its credential is a
         *     reference to the host provider, which holds nothing: the backend uses the person's own
         *     login. With no `backend_version_id`, the installed host version is used; when the core
         *     has no host copy of the backend (in docker mode, none in its container), the newest
         *     installed tool store version the pack's grammar accepts; with neither,
         *     `422 backend_version_required`, naming `tg tools sync`. A host version whose probe failed
         *     (recorded as `unknown`) is read again first and never pinned, defaulted or named: still
         *     unread, it is `422 backend_version_required` saying it could not be read. A tenant has at most one active
         *     connection per pack and environment; but a pack whose connection host is a target
         *     (`Pack.host_target`, e.g. sqlcmd and psql's `server`) may have several in one environment,
         *     each on its own host (compared with case ignored), and a command runs on the one whose host
         *     it names (host-target routing). Two on one host are `409 connection_exists`.
         */
        post: operations["createConnection"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/connections/{connection_id}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** One connection. */
        get: operations["getConnection"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        /**
         * Change a connection. A field left out is unchanged. Writes `connection.update`.
         * @description The pack cannot change. A change that would change nothing is `422 no_change`.
         */
        patch: operations["updateConnection"];
        trace?: never;
    };
    "/tenants/{tenant_id}/connections/{connection_id}/disable": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /** Disable a connection. Writes `connection.disable`. */
        post: operations["disableConnection"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/audit-events": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** The tenant's audit events, newest first. */
        get: operations["listTenantAudit"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/audit-events": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** Every audit event, platform and tenant, newest first. */
        get: operations["listAllAudit"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/audit-events/verify": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** Check the whole audit hash chain (what `tg admin audit verify` calls). */
        get: operations["verifyAudit"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/me/default-profile": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        /**
         * Store the caller's profile (what `tg use --profile` and `--no-profile` call).
         * @description The stored profile applies to requests in the caller's default tenant when `TG_PROFILE`
         *     is not set; in any other tenant only `TG_PROFILE` chooses a profile. It must be a
         *     profile the default tenant may use (its own or a platform profile, found by id, then by
         *     name among the tenant's own, then among the platform's) and active. An empty `profile`
         *     clears it. A change of default tenant (`PUT /me/default-tenant`) clears it too, with its
         *     own audit event. The reason is optional and defaults to "chosen with tg use --profile".
         *     Writes `person.default_profile.set` unless nothing changes.
         */
        put: operations["setDefaultProfile"];
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/policies": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** Every policy, the platform's first, then each tenant's, with its current version number. */
        get: operations["listPolicies"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/platform/policy": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * The platform's policy, its current version, rules and whitelist (the ceiling for every tenant).
         * @description `policy` and `version` are null when the platform has none; the core creates it on the first start that finds none.
         */
        get: operations["getPlatformPolicy"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/platform/policy/versions": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** The platform policy's versions, newest first. */
        get: operations["listPlatformPolicyVersions"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/platform/policy/versions/{number}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** One version of the platform policy, with its rules and whitelist as they were. */
        get: operations["getPlatformPolicyVersion"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/platform/policy/rules": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Add a rule to the platform policy, as a new version.
         * @description A platform rule with subject `tenant` and no `subject_id` applies to every tenant; with a
         *     tenant id or name, to that tenant only. Subject `profile` names a platform profile (id
         *     or name); subject `person` a person. Writes `policy.version.create` (and
         *     `policy.create` when the platform had no policy).
         */
        post: operations["addPlatformRule"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/platform/policy/rules/{rule_id}/remove": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Remove a rule of the current version, as a new version.
         * @description Every version holds its own copy of the rules, so `rule_id` is the id in the current version.
         */
        post: operations["removePlatformRule"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/platform/policy/whitelist": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Add an entry to the platform whitelist, as a new version.
         * @description Platform entries with subject `tenant` are a ceiling: once the platform has an entry for
         *     a pack and target kind (for every tenant, or for the request's tenant), a target must
         *     match one of them as well as the tenant's whitelist; likewise, once it has secondary
         *     entries (projects or spaces, D56) of a kind for a site, a command on that site must name
         *     a project or space one of them matches (`*` also lets through one that names none).
         *     Subject `profile` gives a platform
         *     profile its whitelist.
         */
        post: operations["addPlatformWhitelistEntry"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/platform/policy/whitelist/{entry_id}/remove": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /** Remove an entry of the current version's whitelist, as a new version. */
        post: operations["removePlatformWhitelistEntry"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/platform/policy/rollback": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Make an earlier version of the platform policy current again.
         * @description Moves `current_version_id`; no version is written or changed. The next change makes a
         *     new version, numbered after the highest so far, from the version made current here.
         *     Writes `policy.rollback`.
         */
        post: operations["rollbackPlatformPolicy"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/platform/profiles": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** The platform's profiles, by name. */
        get: operations["listPlatformProfiles"];
        put?: never;
        /**
         * Create a platform profile, which any tenant may choose. Writes `profile.create`.
         * @description A new profile has no rules; add them with subject `profile` to the platform policy.
         */
        post: operations["createPlatformProfile"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/platform/profiles/{profile_id}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** One platform profile with its rules and whitelist entries in the current platform policy. */
        get: operations["getPlatformProfile"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/platform/profiles/{profile_id}/disable": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /** Disable a platform profile. Requests that choose it are then refused (121). Writes `profile.disable`. */
        post: operations["disablePlatformProfile"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/policy": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * The tenant's policy, its current version, rules and whitelist.
         * @description `policy` and `version` are null when the tenant has none, which means it allows nothing.
         */
        get: operations["getTenantPolicy"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/policy/versions": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** The tenant policy's versions, newest first. */
        get: operations["listTenantPolicyVersions"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/policy/versions/{number}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** One version of the tenant policy, with its rules and whitelist as they were. */
        get: operations["getTenantPolicyVersion"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/policy/rules": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Add a rule to the tenant policy, as a new version.
         * @description Subject `tenant` (the default) applies to the tenant itself; `subject_id` may be left out
         *     or name the tenant, nothing else. Subject `profile` names one of the tenant's own
         *     profiles; `person` a current member. A tenant rule can only narrow what the platform
         *     allows. Writes `policy.version.create` (and `policy.create` for the first).
         */
        post: operations["addTenantRule"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/policy/rules/{rule_id}/remove": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /** Remove a rule of the current version, as a new version. */
        post: operations["removeTenantRule"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/policy/whitelist": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /** Add an entry to the tenant's whitelist (or one of its profiles'), as a new version. */
        post: operations["addTenantWhitelistEntry"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/policy/whitelist/{entry_id}/remove": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /** Remove an entry of the current version's whitelist, as a new version. */
        post: operations["removeTenantWhitelistEntry"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/policy/rollback": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /** Make an earlier version of the tenant policy current again. Writes `policy.rollback`. */
        post: operations["rollbackTenantPolicy"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/policy/export": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * The tenant's policy as a team policy bundle (`tg-team-policy/v1`), with the text's sha256. Writes nothing.
         * @description The bundle holds the current version's rules and whitelist entries (subjects `tenant`
         *     and `profile`; a profile and an environment by name), the tenant's own profiles (name,
         *     description, status), its enabled commands (pack and path; never a write's switch, D146,
         *     which each core's administrator enables with a reason: those are left out and counted in
         *     `write_switches_skipped`) and its active connections as
         *     `connections_wanted` (name, pack, environment: never a host, reference or secret). Rules
         *     for one person are left out and counted in `person_rules_skipped`, and write whitelist
         *     entries (D146) in `write_entries_skipped`, so a policy without write entries exports the
         *     same text as before writes; approval rules (D153) in `approval_rules_skipped` (an import
         *     keeps each core's own). `version` is the
         *     current version's number. The text is written in a stable form, so the same policy gives
         *     the same text and hash. The hash is `sha256:` and the hex of the SHA-256 of the text with
         *     every CRLF line ending written as LF, so a copy checked out with CRLF line endings has the
         *     same hash; any other change gives another. `404 version_not_found` when the tenant has no policy version;
         *     `422 invalid_bundle` when the policy does not make a bundle that loads (over a cap, a
         *     description with a control character, or a `name` the format refuses); a profile's
         *     description or an environment's label or description stored with a character a bundle
         *     refuses (an invisible format character from before D151) is named: `profile <name>: its
         *     description holds ...`, `environment <id>: its description holds ...`.
         */
        get: operations["exportTenantPolicyBundle"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/policy/import-plan": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * What importing a team policy bundle into the tenant would do. Writes nothing; takes no reason.
         * @description Replace only (D79): the import writes one new version holding exactly the bundle's
         *     rules and whitelist entries, so `rules.removed` and `whitelist.removed` list every rule and
         *     entry of the current version it would drop (rules for one person among them, counted in
         *     `person_rules_removed`), against the version numbered `base_version` (0 when the tenant
         *     has none), which the import must carry as `expect_version`. Write whitelist entries (D146)
         *     are the exception: a bundle never carries one, so the import carries every write entry of
         *     the current version into the new version unchanged, listed in `whitelist.write_kept`, never
         *     in `whitelist.removed`. Approval rules (D153) likewise: a bundle never carries one, so the
         *     import carries every approval rule of the current version into the new version
         *     unchanged, after the files' rules, listed in `rules.approval_kept`, never in
         *     `rules.removed`; one whose constraints would fill a name differently from a file's rule
         *     for a command both cover stops the import with that rule's `invalid_argument_constraints`.
         *     A text may start with one byte order mark (D151; the hash is over
         *     the text as sent, mark included); one anywhere else is `invalid_bundle`. Profiles are matched by name
         *     among the tenant's own or created;
         *     an existing one is never changed (`differences` says how it differs). Commands are enabled
         *     as `PUT .../command-settings` enables them; one that cannot be is `refused` with that
         *     route's code, and the others go ahead. Commands enabled here that the bundle does not
         *     list stay enabled (`commands_left_enabled`): the import replaces the policy version, not
         *     the command switches. Connections the bundle wants are reported, never created. A
         *     `warnings` entry `inert_by_ceiling` names an allow rule for which the platform's policy
         *     allows this tenant none of the commands it covers: it is stored, and decides nothing.
         *     Every rule and entry is checked as `POST .../policy/rules` and `POST .../policy/whitelist`
         *     check it, against the bundle's own rules and entries before it; the first one refused
         *     stops the plan with that route's code (`RuleInvalid`, `WhitelistInvalid`,
         *     `duplicate_rule`, `duplicate_entry`), its message starting with its place in the bundle
         *     (`rules[3]: ...`). A profile the tenant cannot create is `409 name_taken` (a platform
         *     profile's name). The bundle's text is `422 invalid_bundle` when it does not load (the
         *     format's own checks: schema, unknown fields, duplicate keys, a second document, YAML
         *     anchors, aliases, merge keys or tags, depth, caps, names, control, line-separator and bidirectional
         *     characters anywhere in the text, comments included, `approval`, a person subject). With `sha256` given, a text with another hash (line endings aside)
         *     is `409 sha256_mismatch`. The text is at most 256 KiB (`422 invalid_bundle`); the body at
         *     most twelve times that plus 16 KiB, room for two accepted texts JSON-escaped (`400
         *     invalid_body`).
         *     Environments (D83): the bundle names each by id with its label beside it, and lists them
         *     in `environments`; `environments` in the plan says per environment `exists`, `create` or
         *     `needs_platform_admin`. An id this core retired is `409 environment_retired`; a missing id
         *     whose label an active environment here has (case aside) is `409 label_taken`. The
         *     optional `local` is the member's personal file: the same format and checks (every
         *     problem prefixed `local: `; its subjects may also name the team file's profiles), adding
         *     rules, whitelist entries, profiles and commands after the team's, never removing or
         *     changing them: a profile it lists with a team profile's name, an environment labelled
         *     otherwise or wanted connections are `422 invalid_bundle`; a rule, entry or command the
         *     team file has already is left out and listed in `rules.skipped`, `whitelist.skipped` or
         *     `commands` (action `skipped`) as `already in the team file`; a repeat within the
         *     personal file is refused as in any file. Every added line carries `source`, `team` or
         *     `local`. A label that is an environment's id (here or in the files) is `422
         *     invalid_label`. An export lists every active environment of the exporting core.
         */
        post: operations["planTenantPolicyBundleImport"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/policy/import": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Import a team policy bundle into the tenant, as one new version. Writes `policy.bundle.import`; each step writes its own events.
         * @description Does what import-plan says, all or nothing in one transaction: creates the profiles
         *     (`profile.create`), writes the new version (`policy.version.create`, and `policy.create`
         *     for the tenant's first), then enables the commands (`command.enable` for each switched
         *     on; a refusal is reported in `plan.commands`, not fatal). The import is bound to its
         *     plan: `sha256` must be the hash import-plan returned for the same text, line endings aside (`409
         *     sha256_mismatch` otherwise), and `expect_version` the plan's `base_version`, the number
         *     of the tenant's current policy version when it was planned (0 for none). When the
         *     tenant's current version is another one by then, the plan's list of what the import
         *     drops no longer holds, and the import is refused `409 version_conflict` with nothing
         *     written: plan again. `reason` is the person's, required as for every change (`422
         *     reason_required` below 8 characters); the version's reason, and every event's, is
         *     `import team policy <name> v<version>: <reason>`. The bundle's note is in the plan and
         *     in the audit images (`bundle.note` on `policy.version.create`, `bundle_note` on
         *     `policy.bundle.import`).
         *     `policy.bundle.import` has object kind `policy_bundle` and the text's sha256 as its id;
         *     its `after` names the version written, the bundle's name and version, and the counts,
         *     profiles, commands and connections of the plan. The checks and codes are import-plan's;
         *     an unknown pack, profile or environment in a rule stops the import before anything is
         *     written. Roll an import back with `POST .../policy/rollback`.
         *     Environments (D83): the missing ones are created first, with the bundle's id, label,
         *     description and flag, at the end of the list (`environment.create` each, platform-level,
         *     with the import's reason; `created` in `plan.environments`). Only a platform
         *     administrator's import creates one: for anyone else the import is `403
         *     platform_admin_required`, naming them, with nothing written. With `local`, the personal
         *     file's text must come with the `local_sha256` its plan returned; the version's rules are
         *     the team file's, then the personal file's, and its reason is `import team policy <name>
         *     v<version> with personal policy <name> v<version>: <reason>`. `policy.bundle.import`
         *     then also names `local_bundle`, `local_bundle_version` and `local_sha256` (the hex digits
         *     in four groups of 16, which the audit redactor keeps whole), and `environments_created`.
         */
        post: operations["importTenantPolicyBundle"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/profiles": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** The profiles the tenant may use, its own by name, then the platform's by name. */
        get: operations["listTenantProfiles"];
        put?: never;
        /** Create a profile of the tenant. Writes `profile.create`. */
        post: operations["createTenantProfile"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/profiles/{profile_id}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * One of the tenant's profiles, or a platform profile.
         * @description A tenant profile comes with its rules and whitelist entries in the tenant's current
         *     version. A platform profile's `rules` and `whitelist` are null unless the caller is a
         *     platform administrator, because they are part of the platform policy. Another tenant's
         *     profile is `404 profile_not_found`.
         */
        get: operations["getTenantProfile"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/profiles/{profile_id}/disable": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /** Disable one of the tenant's profiles. Writes `profile.disable`. */
        post: operations["disableTenantProfile"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/policy-test": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * The simulator (`tg admin policy test`). What the executor would decide, as the caller, in the tenant.
         * @description Calls the same function the executor calls, with the caller as the person and the tenant
         *     in the path, so the two cannot disagree: decision, decision source, reason, policy
         *     version, rule and whitelist entry are what the execution log would hold. It runs no
         *     backend, takes no concurrency slot and writes nothing (no execution row, no session).
         *     `environment` is treated as the gateway option `--env`, `environment_var` as `TG_ENV`,
         *     and `profile` as `TG_PROFILE`; with no profile, the caller's stored profile applies when
         *     the tenant is their default. `tg admin policy test` sends the shell's `TG_PROFILE` and
         *     `TG_ENV`, with its `--profile` and `--env` flags in their place, so it decides as a
         *     real command in the same shell would.
         */
        post: operations["testPolicy"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/scopes": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** Scopes in the tenant, newest first. A member sees their own; an administrator every one. */
        get: operations["listScopes"];
        put?: never;
        /**
         * Create a narrower scope for a subagent (`tg scope create`). Returns its token once.
         * @description Created from the caller's session, or with a scope token from that scope (a child).
         *     The tenant must be the session's (`409 scope_tenant` otherwise). Every part is checked
         *     against the parent and refused with `403 wider_than_parent` when it is wider:
         *     each command a pattern covers must be a read the tenant enabled, reviewed, and allowed
         *     by every policy layer of the session (in the scope's environment) and by every scope
         *     above; a scope never covers a write (D146): a wildcard pattern (`mr *`) skips writes
         *     and covers the reads, a pattern that names a write exactly, or covers only writes, is
         *     refused, and the executor denies every write under a scope token (decision source
         *     `scope`); each target pattern must be within the session's whitelists and within the
         *     patterns of every scope above that lists targets for that pack; a secondary pattern (a
         *     Jira project or Confluence space in a site, D56) names its site in `parent_target`, the
         *     scope must list that site too, and the pattern must be within every whitelist and every
         *     scope above that lists that kind for the site (`*` only where each such one has `*`);
         *     the environment must
         *     be the parent scope's when it has one (a child that names none takes it); the expiry
         *     may not outlive the session or any scope above; `max_calls` may not exceed the parent
         *     scope's remaining calls. Without `ttl_seconds` a scope lives an hour, and without
         *     `max_calls` it has 100 calls, each cut to what the parent has left. A child does not
         *     draw from its parent's budget. `reason` is optional. Writes `scope.create`. The token
         *     is in the response once and is stored only as a hash.
         */
        post: operations["createScope"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/scopes/{scope_id}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** One scope. A member sees their own (`404 scope_not_found` for another's); an administrator any. */
        get: operations["getScope"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/scopes/{scope_id}/revoke": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Revoke a scope and every scope created from it, in one statement (`tg scope revoke`).
         * @description The scope's own person or a tenant administrator. `reason` is optional. Writes
         *     `scope.revoke` with the ids revoked. `409 already_revoked` when the whole tree already is.
         */
        post: operations["revokeScope"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/sessions/{session_id}/revoke": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Revoke a session and every scope descended from it.
         * @description The session's own person or a tenant administrator. The token stops working at once
         *     (`401 session_revoked`); a client then obtains a new session. `reason` is optional.
         *     Writes `session.revoke`.
         */
        post: operations["revokeSession"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/me/caller": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * Who the caller is to the gateway and what bounds it (`tg whoami`, MCP tool `whoami`).
         * @description The person, the tenant and profile the token's session is bound to, the session, the
         *     scope of a scope token and the ids of the scopes above it, and the caller's limits: the
         *     earliest expiry of the session and every scope in the chain, the calls the token's own
         *     scope has left (a child does not draw from its parent), and the environment the chain
         *     holds requests to. Unlike `GET /me` it lists no other tenant: a scope token sees only
         *     its own. Takes no query parameters (`400 invalid_parameter` for any).
         */
        get: operations["getCaller"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/me/catalog": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * The commands the caller could run (`tg catalog search`, MCP tool `catalog_search`).
         * @description Only the commands help lists for the caller: reads the tenant enabled, reviewed, that
         *     print no credential, allowed by every policy layer (with the session's profile, in the
         *     environment's connection), and, for a scope token, by every scope of the chain
         *     (commands and environment). `q` is matched, ignoring case, against the command word,
         *     the path and the summary. Ordered by pack id and path. A command that prints a
         *     credential is never listed, so `exposes_credentials` is always false here.
         */
        get: operations["searchCallerCatalog"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/me/catalog/{pack_id}/{command_path}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * One command the caller could run (`tg catalog describe`, MCP tool `catalog_describe`).
         * @description From the grammar of the connection the caller would use: usage, arguments and flags
         *     the caller may give (forbidden and gateway-set flags are left out), where the target
         *     and the secondary target (D56) come from, the free-form and credential marks, and the
         *     pack's own limits (a rule may set tighter ones; the simulator shows them). `pack_id`
         *     may also be the pack's command word; `command_path` is URL-encoded (`mr%20list`). A
         *     command the caller may not run is `403 command_not_allowed`.
         */
        get: operations["describeCallerCommand"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/me/simulate": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * What the executor would decide for a command line, as the caller's token (`tg simulate`, MCP tool `simulate`).
         * @description The simulator (`POST /tenants/{tenant_id}/policy-test`) as the token itself: a session
         *     token in the tenant and profile it is bound to, a scope token with its scope chain, its
         *     constraints, the rate limits and the budget as they stand. It runs no backend, spends
         *     neither a rate limit nor the budget, and writes nothing. The answer is the
         *     simulator's, with the rule and entries that decided.
         *     A caller the core refuses (no longer a member, a profile that is gone, a scope token
         *     sent with another tenant or profile) gets `403 caller_refused`, as on every other read,
         *     not a 200 with a denial. No hints are taken from anywhere but `hints`: `tg simulate`
         *     sends the shell's, `tg mcp` sends none.
         */
        post: operations["simulateAsCaller"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/me/executions": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * The caller's own executions, newest first (`tg history`, MCP tool `history`).
         * @description For a session token, the person's own executions in the session's tenant (narrower than
         *     `GET /tenants/{tenant_id}/executions`, which shows a member every execution of the
         *     tenant). For a scope token, only the executions made under the scope or a scope created
         *     from it, at any depth: never a sibling's, a parent's or another person's.
         */
        get: operations["listCallerExecutions"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/me/policy": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * The rules and whitelist entries that apply to the caller (`tg policy show`, `tg whitelist show`, MCP tools `policy_show` and `whitelist_show`).
         * @description The tenant layer, and the profile layer of a tenant profile, of the tenant's current
         *     policy version: only the rules and entries (primary and secondary, D56) whose subject
         *     is the caller (every tenant, the tenant, the person, or the profile), never the
         *     tenant's full lists. For a scope token, further, only the rules a request under the
         *     chain could match (a command the pattern covers that every scope allows, in the
         *     chain's environment) and the entries it could pass (every scope that lists targets for
         *     the pack lists a pattern that meets the entry), and `scopes` lists the token's own scope's
         *     target patterns only (the scopes above it may narrow further, and the rules and entries
         *     listed are already those the whole chain can reach). The platform's policy and a platform profile's
         *     rules are never listed (only platform administrators read them); `hidden` names them,
         *     and the simulator still shows a rule of theirs when it is the one that decides; a
         *     decision's reason (in the simulator and the history) can name the platform rule that
         *     decided.
         */
        get: operations["getCallerPolicy"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/me/scopes": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * The caller's own scopes, newest first (`tg scope show`, MCP tool `scope_show`).
         * @description For a session token, the person's own scopes in the session's tenant (an administrator
         *     sees only their own here). For a scope token, its own scope and every scope created
         *     from it, at any depth.
         */
        get: operations["listCallerScopes"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/me/approvals": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * The approval requests the caller may decide, newest first (`tg approvals`; D153).
         * @description A write whose policy decision is an approval does not run the first time: the core
         *     makes a pending request (exit 125 to the agent) bound to the request's hash and its
         *     tenant, person, profile, environment, connection and backend version. This lists, in
         *     the tenant of the caller's session, the caller's own requests, and every person's for
         *     an administrator of the tenant. Requests past their deadline are marked `expired`
         *     first. A scope token is refused (`403 scope_forbidden`): a scope never approves.
         */
        get: operations["listApprovals"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/me/approvals/{approval_id}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * One approval request, with the text of each content value while it is pending (`tg approve`; D153).
         * @description What a person reads before deciding: the tenant, environment, connection and its host,
         *     the command, its target and secondary target, the arguments as logged (a content value
         *     as `[content: N bytes]`), each content value's flag, size and SHA-256, and, while the
         *     request is pending, its text and the clear arguments (`request_arguments`), both kept
         *     under `TG_HOME/approvals/<id>/` until the request is decided or expires (the database
         *     keeps only sizes and hashes). Before answering, the core checks the kept arguments
         *     against `request_hash` and each text against its size and SHA-256: a mismatch, or
         *     anything missing, is `409 approval_content_changed`, and the request can then only be
         *     rejected. The text is the value exactly as it would be sent: a client escapes control
         *     and bidirectional characters before it shows it. Only the requester and an
         *     administrator of the tenant may read a request; anyone else gets
         *     `404 approval_not_found`, as for an id that does not exist.
         */
        get: operations["getApproval"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/me/approvals/{approval_id}/approve": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Approve a pending request (`tg approve`; D153).
         * @description The requester or an administrator of the tenant approves a pending request before its
         *     deadline (60 minutes after it was made). The approved request must then be used within
         *     15 minutes, by a rerun with exactly the same binding, and allows one run. Writes
         *     `approval.approve` in the tenant's audit chain; the kept content is removed. `tg approve`
         *     asks a person at an interactive terminal to type the id's last four characters before
         *     it calls this. The reason is optional.
         */
        post: operations["approveApproval"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/me/approvals/{approval_id}/reject": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Reject a pending request, with a reason (`tg approve --reject`; D153).
         * @description As approve, but the request becomes `rejected` and never runs; a rerun of the same
         *     command makes a new pending request. Writes `approval.reject`; the kept content is
         *     removed. A reason of at least 8 characters is required.
         */
        post: operations["rejectApproval"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/platform/tools/sync": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Install what the lock file lists into the tool store, or, with dry_run, report its state.
         * @description What `tg tools sync` and `tg tools list` call. The core reads the lock file that
         *     `config.yaml` names (`tools.lock_file`) again, checks it whole against the loaded packs,
         *     and installs every entry for this machine's platform whose folder is not in the tool
         *     store yet: download over https (redirects only to https, a size and time bound), check
         *     the archive's SHA-256 against the entry before anything is unpacked, unpack under the
         *     unpack rules, check the executable, then one rename into
         *     `tools/<pack>/<version>/<platform>/` in the state folder. An installed version is
         *     never overwritten or deleted. A failed entry leaves no folder and is recorded
         *     `failed` with its reason. Then, in one transaction, every lock entry for this platform
         *     is mirrored into `backend_version` (origin `store`), an entry no longer listed is
         *     retired (its folder stays), and `tools.sync` is written, naming the lock file and its
         *     hash and what was installed, failed and retired.
         *
         *     This is the only route that installs anything, and it installs only what the reviewed
         *     lock file lists: no route adds to the lock file, edits it, or installs from a URL, a
         *     file or a version given in a request. A scope token is refused (`403 scope_forbidden`),
         *     and so is anyone who is not a platform administrator (`403 forbidden`). Moving a
         *     connection to an installed version is `PATCH .../connections/{connection_id}` with
         *     `backend_version_id`.
         *
         *     With `dry_run` true nothing is downloaded or written and no reason is needed: the
         *     answer is the state of every entry as it stands.
         *
         *     Errors: `409 no_lock_file` (config.yaml names none), `422 lock_file_invalid` (the
         *     message lists every problem with its line; nothing was installed),
         *     `409 sync_in_progress` (another sync is running), `409 platform_not_supported` (this
         *     machine's platform is not one a lock file may name, `windows-amd64` or `linux-amd64`, so the
         *     store has nothing to list or install; asked of a dry run too), `422 reason_required`,
         *     `501 not_available` (this gateway has no tool store).
         */
        post: operations["syncTools"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/platform/export/status": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * Where the OpenTelemetry export of executions and audit events stands (D103 to D110).
         * @description What `tg admin export status` calls. One entry per stream the export has a cursor for:
         *     the audit chain first, then each tenant's executions. A cursor is the last `seq` the
         *     endpoint accepted, or skipped after a permanent refusal (D108); `waiting` counts the rows
         *     after it. Cursors made under an earlier configuration are shown even when export is no
         *     longer configured (`configured` false), and shipping resumes from them when it is again.
         *
         *     Read only: no route changes the export (`config.yaml`'s `export.otlp` does). The answer
         *     holds no header value, no HMAC key and no record; `last_error` is redacted. A scope token
         *     is refused (`403 scope_forbidden`), and so is anyone who is not a platform administrator
         *     (`403 forbidden`). `501 not_available`: this gateway has no export.
         */
        get: operations["getExportStatus"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/environments": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * The environments, active first, each group in position order (D81 to D83).
         * @description One platform-wide list. A fresh core has none: a team's policy bundle brings its list
         *     (`POST .../policy/import` creates the missing ones), or a platform administrator adds
         *     them here. Anyone signed in reads it; a scope token is refused.
         */
        get: operations["listEnvironments"];
        put?: never;
        /**
         * Add an environment at the end of the list. Writes `environment.create`.
         * @description The id is made by the core: ten characters of `[a-z0-9]` from a cryptographic random
         *     source, drawn again when an environment has it as its id or (case aside) as its label, never reused. The label is trimmed and is
         *     1 to 64 printable characters with no control, line-separator or bidirectional-formatting
         *     character, unique among active environments case aside (a retired environment's label may
         *     be used again), and no environment's id, active or retired, case aside (`422 invalid_label`), so an id a person types names one environment; the description likewise, at most 200 bytes. `is_production` is only
         *     shown, never enforced; zero or several environments may have it.
         */
        post: operations["createEnvironment"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/environments/{environment_id}/label": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Change an environment's label. Writes `environment.label`.
         * @description The id stays, so every rule, entry, connection and scope keeps naming the environment.
         *     What people type (`--env`, `TG_ENV`, the `tg connect` configuration, a script) names it by
         *     the new label or its id from now on. The label's rules are `POST /environments`'s.
         */
        post: operations["labelEnvironment"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/environments/{environment_id}/describe": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Change an environment's description. Writes `environment.describe`.
         * @description At most 200 bytes, trimmed, the label's characters; empty clears it.
         */
        post: operations["describeEnvironment"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/environments/{environment_id}/production": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Mark an environment production or not. Writes `environment.production.set`.
         * @description Its own audited action: the flag is shown (a badge, " (production)"), never enforced.
         */
        post: operations["setEnvironmentProduction"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/environments/{environment_id}/move": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Move an environment in the list. Writes `environment.move`.
         * @description `position` is the 1-based place among the active environments the environment is to have;
         *     the others close up around it, and the active ones are numbered 1, 2, 3 in the new order.
         *     Retired ones keep their numbers and are listed after the active ones.
         */
        post: operations["moveEnvironment"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/environments/{environment_id}/retire": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Retire an environment. Writes `environment.retire`.
         * @description A retired environment is kept (rows name it; history shows it), never written to again, never
         *     restored and never deleted; people can no longer name it, and its label may be given to a new
         *     one. Refused `409 environment_in_use` while anything uses it: an active connection in any
         *     tenant, a rule or whitelist entry in the current version of any policy (the platform's or a
         *     tenant's, profile rules included), or a scope neither revoked nor expired. The message counts
         *     each kind and names the tenants, never a row. Older policy versions, executions, audit events,
         *     disabled connections and expired or revoked scopes do not keep it in use.
         */
        post: operations["retireEnvironment"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/onboarding": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * Where each pack's onboarding stands in the tenant (D71); what `tg connect --status` shows.
         * @description One item per active connection of every pack that has an onboarding block, and one
         *     `not_started` item (environment null) for such a pack with no active connection; with
         *     `pack_id` and `environment`, those only. With `environment` alone, packs without
         *     environments are left out; with a `pack_id` that has none, `environment` is refused
         *     (`environment_not_applicable`). Never paged: at most packs times environments.
         *     Writes nothing. `state`, in the order a person meets the gaps: `not_started`,
         *     `secret_missing` (an `os_store` or `volume_store` reference whose secrets were never set;
         *     tracked per reference, not per variable), `needs_review` (a default read is new or
         *     changed in the catalog), `incomplete` (the verify read is not enabled, or the tenant's
         *     allow rule is missing), `needs_targets` (the verify read needs a target of a kind with no
         *     exact whitelist entry), `not_verified` (never verified, or the secret changed since),
         *     `verify_failed`, `connected`. `expiry_state` (D72) is `expiring` within 14 days of the
         *     reference's person-entered `expires_at`, `expired` after it, `ok` before, `none` without
         *     one; `secret_age_days` is the age of the last secret set. A pack whose connection host
         *     is a target (host-target routing) has one item per active connection in an environment
         *     that has several, in host order, each with its `host`. Errors: `422 no_onboarding`
         *     (no loaded pack of that id has a block), `environment_not_applicable`,
         *     `unknown_environment`.
         */
        get: operations["getOnboardingStatus"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/onboarding/plan": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * What apply would do for one pack in one environment, and what the person must supply. Writes nothing; takes no reason.
         * @description Reads the pack's onboarding block (pack-format.md section 12) for the core's mode
         *     (`local` or `docker`): the credential help (its link with `<host>` filled from `host` or
         *     the existing connection; null with `link_needs_host` when neither is known), the
         *     variables the mode asks for with their prompts, the one_of sets (`choices`), the
         *     providers offered for a new reference (docker mode `volume_store`, local mode `os_store`
         *     where the machine has a store the gateway can use and config.yaml does not switch it off
         *     with `credentials.offer_os_store: false`; `env_file` in either only when config.yaml
         *     lists `credentials.env_file_dirs`, D72), the pack's example host (`host_example`), a
         *     suggested expiry in days when the
         *     mode's help link carries `expiryDays`, the host import's executable data when the mode
         *     asks for its variable (the client runs it, never the core; D72: the client loads no
         *     packs), the state of each step, each default read, and each target kind with the
         *     tenant's whitelist patterns for it. With `available` false the pack cannot be set up
         *     here: `unavailable_reason` says why (a pack a container cannot run in docker mode, with
         *     its `container.refused` reason; a local core with no store for the pack's secrets, unless
         *     the pack's connection already exists) and `setup` the step that would make it possible. Step states: `create`, `exists`,
         *     `not_needed`, `blocked`, `needs_input`; the `verify` step is listed for what
         *     follows apply. A pack with environments is set up in one: without `environment`, the
         *     `connection`, `rule` and `whitelist` steps are `needs_input`, naming the tenant's
         *     environments (apply refuses `environment_required`). Errors as for apply's checks:
         *     `unknown_pack`, `no_onboarding`,
         *     `environment_not_applicable`, `unknown_environment`, `invalid_upstream`,
         *     `invalid_reads`, `too_many_targets`, `unknown_target_kind`, `invalid_pattern`,
         *     `invalid_parent_target`, `invalid_choice`, `invalid_variables`, `variables_required`,
         *     `credential_not_applicable`, `provider_not_offered`, `invalid_field` (422); `409
         *     operation_not_available` or `command_not_found` when a default read of the pack's block is
         *     not, in every grammar of the pack, a read that never prints a credential or reads the
         *     caller's working folder (D96; the loader refuses such a block, this is checked again before
         *     anything is read or written). A credential
         *     step that cannot go ahead (`choice_differs`), or a connection step whose `host` is not the
         *     existing connection's (`host_differs`), is shown `blocked` with its code. For a pack whose
         *     connection host is a target (`Pack.host_target`, host-target routing) the connection is
         *     the environment's active one on `host` (case aside); another `host` is a new connection
         *     beside the others (`create`, never `host_differs`), and with no `host` and several
         *     connections in the environment the connection step is `needs_input`, naming their hosts.
         *     A new host with no `name`, where another connection in the environment already has the
         *     default name, is `needs_input` too ("give name: ..."), and apply refuses it
         *     (`missing_field`) before anything is written.
         */
        post: operations["planOnboarding"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/onboarding/apply": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Set a pack up in one environment, step by step, idempotently (D71 to D73). Writes `onboarding.apply`; each step writes its own events.
         * @description The steps, in order, each found by its natural key first and reported `exists` when
         *     already done, so a rerun changes nothing that is there:
         *     1. `credential` and `connection`, in one transaction: the tenant's active connection for
         *        the pack and environment, else a new credential reference (what `POST
         *        .../credentials` checks) and a new connection (what `POST .../connections` checks;
         *        pinned as it pins). A connection whose reference supplies another one_of set, another
         *        provider or other variables than asked is refused `409 choice_differs` (D72:
         *        replacing a reference is not built). A `host` other than the existing connection's is
         *        refused `422 host_differs`, and nothing is written: onboarding never moves a connection,
         *        whose secret and whitelist entries would go with it to another server; move it
         *        deliberately with `PATCH .../connections/{connection_id}` (`tg admin connection update
         *        <name> --host ...`). For a pack whose connection host is a target (host-target
         *        routing) the connection is the environment's active one on `host`, and another `host`
         *        makes a new connection beside the others (which needs a name of its own: with the
         *        default name taken in the environment, `missing_field` before anything is written);
         *        with no `host` and several, `missing_field` names their hosts. In local
         *        mode a CLI pack without credential
         *        variables takes the host provider (`not_needed`). A pack whose credential variables
         *        are all optional (D126, `connection.credential.optional_variables`) takes the host
         *        provider, in either mode, when `variables` names none of them (`not_needed`, and the
         *        backend gets no secret); a `provider` or `file` with no variable is `422
         *        invalid_variables`. Naming them makes a reference as for a required one.
         *     2. `review`: the default reads that are new or changed in the catalog, reviewed only
         *        when the caller is a platform administrator; anyone else gets `blocked` with
         *        `needs_platform_admin` (D72: no queue).
         *     3. `enable`: every chosen default read that is reviewed, free-form reads included
         *        (D73), refused as `PUT .../command-settings` refuses it.
         *     4. `rule` and `whitelist`, in one policy version: the one tenant allow rule (D72)
         *        `allow <pack> "*"` in the connection's environment, no constraints or limits, and the
         *        whitelist picks in that environment, each checked as `POST .../policy/whitelist`
         *        checks it (no bare `*` for a primary kind). Rule and picks that are there count as
         *        `exists`; with nothing new, no version is written.
         *
         *     `blocked` and `needs_input` do not stop the run. The first step that fails stops it:
         *     the later ones are `skipped`, and a rerun re-evaluates from the start. A failed step
         *     carries the code of its admin route (`ConnectionInvalid`, `WhitelistInvalid` and the
         *     others; `name_taken` for a connection name in use in the connection step, `step_conflict`
         *     for a change made at the same time in any other step). When the connection step fails,
         *     a reference it would have created is `skipped` (rolled back with it); an existing one, or
         *     the host provider, keeps its state. The answer is 200 once a step ran;
         *     `outcome` is `complete`, `incomplete` (something blocked or needs input) or `failed`.
         *     No secret is ever in this body: `secrets_needed` names the variables to set with `PUT
         *     .../credentials/{credential_id}/secrets/{variable}` (all of the reference's until a
         *     secret of it was set). The reused steps' events carry the reason with `(onboarding run
         *     <run_id>)`. `onboarding.apply` holds the run id, the pack, environment, picks, reads,
         *     each step's state and code, `via` and `host_import_used` (as `{value,
         *     client_asserted: true}`: the core cannot check it), and never a secret.
         *
         *     Before any step: `422 reason_required`, `invalid_via`, `invalid_field` (host_import_used
         *     for a pack without a host import), `missing_field` (no host for a new connection, a
         *     choice, file or variables the credential needs), `environment_required` (a pack with
         *     environments, and none given: the allow rule and the whitelist picks are per environment,
         *     D72, and one without an environment would hold in every one), `host_differs` (a host other than the
         *     existing connection's), `onboarding_unavailable` (plan's
         *     `available` false), and the plan's checks, `409 operation_not_available` and
         *     `command_not_found` for an unsafe default read (D96) included; `409 choice_differs`,
         *     `credential_not_found` or
         *     `credential_not_applicable` (the existing connection's reference is missing, or is the host
         *     provider where the core's mode needs a reference).
         */
        post: operations["applyOnboarding"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/onboarding/rotate": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Name the reference and the variables whose secrets are to be replaced. Writes `onboarding.rotate`; never takes or returns a secret.
         * @description Resolves the reference from the pack and environment (the tenant's active connection;
         *     for a pack with several in the environment, host-target routing, the one on `host`).
         *     The client then sets each variable with `PUT .../credentials/{credential_id}/secrets/{variable}`,
         *     with an optional `expires_at` (D72), and runs verify. Errors: `404 connection_not_found`;
         *     `422 host_required` (several connections in the environment and no `host`, naming their
         *     hosts);
         *     `409 nothing_to_rotate` (the host provider: the person's own login, or a connection set up
         *     without its optional variables, D126),
         *     `env_file_reference` (the secrets are in the env file the reference names; replace them
         *     there), `credential_not_found`, `credential_removed`, `provider_not_available`,
         *     `provider_has_no_store`, and `operation_not_available` or `command_not_found` when a
         *     default read of the pack's block is not a read onboarding may enable (D96, checked before
         *     anything is read or written, as for plan); `503 store_unavailable`; `422
         *     reason_required` and the plan's pack and environment checks.
         */
        post: operations["rotateOnboarding"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/onboarding/targets": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Run the pack's listing read for a target kind and return only value and label pairs. Takes no reason.
         * @description Runs the kind's `targets_from` read through the core's normal path as the caller
         *     (decide, then run, like an agent's request; never from the read cache), recorded in the
         *     execution log under a session of client kind `onboarding` (D72). The read's target, when
         *     it needs one, is `target`, else the connection's host (`connection.host.target`), else
         *     the first exact whitelist pattern of that kind; with none, `outcome` is
         *     `needs_targets` and `needs_kind` names the kind, and nothing runs. Only the pairs
         *     extracted at the pack's JSON paths leave the core, never the output: a value is a
         *     string or number of one line of at most 200 characters (a longer one is skipped,
         *     never cut, and counted in `skipped`), each once; a label is cut to 200 characters; at
         *     most 500 pairs (`truncated`). None is preselected (D71). `parent_target` is the target
         *     the listing ran on, for a secondary kind (a channel's team). `outcome`: `listed`,
         *     `configuration_gap` (policy, the whitelist, a command setting or the gateway refused
         *     the read, so the backend was not asked), `limited`, `failed` (the backend failed, or
         *     its answer could not be read: the message says so without quoting it), `needs_targets`.
         *     For a pack with several connections in the environment (host-target routing) `host`
         *     picks the one; without it, `422 host_required`, naming their hosts. The read runs on that
         *     connection when it names its host, which a read on the connection's host does. A
         *     `target` of the connection's host kind (twg's site, sqlcmd's server) must be that
         *     connection's host, case aside (`422 invalid_target` otherwise), so a read never runs on
         *     another connection than the one whose health verify sets.
         *     Errors: `404 connection_not_found`; `409 command_not_found`, `operation_not_available`
         *     (the read is not one onboarding may run); `422 not_listable` (no read lists the kind),
         *     `invalid_target`, `host_required`, and the plan's pack and environment checks; `501 not_available`.
         */
        post: operations["listOnboardingTargets"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/tenants/{tenant_id}/onboarding/verify": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Run the pack's verify read and set the connection's health. Writes `onboarding.verify`; the reason is optional.
         * @description Runs the block's verify read as targets runs its listing (decide, then run, as the
         *     caller; recorded under a session of client kind `onboarding`; never from the cache),
         *     on `target`, else the connection's host, else the first exact whitelist pattern of the
         *     kind the read needs (`needs_targets` without one; nothing runs). Only the decision, its
         *     source, the exit code, the timings and the gateway's messages are answered; the output
         *     is dropped in the core. `outcome`: `healthy` (exit 0), `failing` (the backend ran and
         *     failed), `configuration_gap` (policy, the whitelist, a command setting or the gateway
         *     refused it: the backend was not asked), `limited`, `needs_targets`. `healthy` and
         *     `failing` set the connection's `last_health_status` and `last_health_at`; the others
         *     leave them. `onboarding.verify` names the outcome, decision, exit code, health and
         *     execution id. The reason is optional, as for command review (D54): a given one is 1 to
         *     500 characters with no control character (`422 invalid_reason`); without one the event
         *     records `verified with onboarding`. Errors as for targets, but `not_listable`.
         */
        post: operations["verifyOnboarding"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
}
export type webhooks = Record<string, never>;
export interface components {
    schemas: {
        Error: {
            error: {
                /**
                 * @description Stable machine-readable code. General codes: `unauthenticated` (401),
                 *     `forbidden` (403), `not_found`, `tenant_not_found` (404),
                 *     `method_not_allowed` (405), `unsupported_media_type` (415), `invalid_body`,
                 *     `invalid_parameter`, `invalid_cursor` (400), `reason_required` (422),
                 *     `internal` (500). Each operation lists its own.
                 */
                code: string;
                /** @description Plain text for a person. */
                message: string;
                trace_id?: string;
                /** @description Not sent yet. */
                details?: {
                    [key: string]: unknown;
                };
            };
        };
        /** @description Sortable unique text id. */
        Id: string;
        /** Format: date-time */
        Time: string;
        Tenant: {
            id: components["schemas"]["Id"];
            /** @enum {string} */
            kind: "individual" | "team" | "department";
            name: string;
            /** @enum {string} */
            status: "active" | "suspended";
            created_at: components["schemas"]["Time"];
        };
        Person: {
            id: components["schemas"]["Id"];
            display_name: string;
            external_id: string;
            is_platform_admin: boolean;
            /** @enum {string} */
            status: "active" | "suspended";
        };
        /** @description A person in one tenant. `until` is set only on a membership just ended. */
        Member: components["schemas"]["Person"] & {
            /** @enum {string} */
            role: "member" | "admin";
            since: components["schemas"]["Time"];
            /** Format: date-time */
            until: string | null;
        };
        TenantRole: {
            tenant: components["schemas"]["Tenant"];
            /** @enum {string} */
            role: "member" | "admin";
            since: components["schemas"]["Time"];
        };
        Me: {
            person: components["schemas"]["Person"];
            memberships: components["schemas"]["TenantRole"][];
            default_tenant_id: string | null;
            /** @description The profile `tg use --profile` stored; it applies in the default tenant when `TG_PROFILE` is not set. */
            default_profile_id: string | null;
            selected_tenant: components["schemas"]["Tenant"] | null;
            /**
             * @description `header` when the request named a tenant, `default` when the default was used.
             * @enum {string|null}
             */
            selected_by: "header" | "default" | null;
            /** @description Why no tenant is selected */
            selected_error: string | null;
            /** @description The session the token names */
            session: components["schemas"]["Session"] | null;
            /** @description The scope */
            scope: components["schemas"]["Scope"] | null;
        };
        TenantCreate: {
            /** @enum {string} */
            kind: "individual" | "team" | "department";
            name: string;
            reason: string;
        };
        DefaultTenantChange: {
            /** @description Tenant id or name. */
            tenant: string;
            reason?: string;
        };
        MemberAdd: {
            external_id: string;
            /** @description Required when the person is new to the gateway; ignored otherwise. */
            display_name?: string;
            /**
             * @default member
             * @enum {string}
             */
            role?: "member" | "admin";
            reason: string;
        };
        ReasonOnly: {
            reason: string;
        };
        /**
         * @description A target kind. `site` is an Atlassian site; `project` and `space` are also the secondary kinds inside a site (a Jira project, a Confluence space; D56), and `page` a Confluence page inside a site, named by its numeric id (D153; write entries only until a command names one). `cluster`, `project` and `environment` are also kinds an MCP pack may declare. `datasource` is a Grafana datasource uid (`gcx`); `project` is also a Rundeck project (`rd`); `team` is a Microsoft Teams team id and `channel` a channel id inside it, a secondary kind (`m365`). `server` is a database server's host name and `database` a database on it, a secondary kind (the SQL packs `sqlcmd` and `psql`, D97); `server` is also a Consul host and `datacenter` a Consul datacenter inside it, a secondary kind (`consul`, D133).
         * @enum {string}
         */
        TargetKind: "org" | "repository" | "group" | "site" | "project" | "environment" | "space" | "page" | "cluster" | "datasource" | "team" | "channel" | "server" | "database" | "datacenter";
        Pack: {
            /** @description Also the command word after tg, e.g. glab. */
            id: string;
            /** @enum {string} */
            adapter_kind: "cli" | "mcp";
            title: string;
            target_kinds: components["schemas"]["TargetKind"][];
            content_hash: string;
            loaded_at: components["schemas"]["Time"];
            /** @description True when any of the pack's target kinds belongs to an environment. A pack without environments refuses an environment on a connection, a rule or a whitelist entry, and the `--env` option (`environment_not_applicable`). */
            has_environments: boolean;
            /** @description The target kinds the pack declares as having environments, from the loaded pack. Empty for a pack the core has not loaded. */
            environment_target_kinds: components["schemas"]["TargetKind"][];
            /** @description The target kind the connection's host is (`connection.host.target`, e.g. sqlcmd's `server`), or null. A pack with one may have several active connections in one environment, each on its own host (compared with case ignored), and a command runs on the one whose host it names (host-target routing). Null for a pack the core has not loaded. */
            host_target: components["schemas"]["TargetKind"] | null;
            /** @description The settings a connection of the pack may carry (D140, `connection.settings`), from the loaded pack. Empty for most packs and for a pack the core has not loaded. */
            connection_settings: components["schemas"]["ConnectionSettingDecl"][];
        };
        ConnectionSettingDecl: {
            /** @description The key in a connection's `settings` object, e.g. `encrypt`. */
            name: string;
            description: string;
            /** @description The values the setting takes. */
            values: string[];
            /** @description The value a connection without the setting has; it adds no flag. */
            default: string;
        };
        BackendVersion: {
            id: components["schemas"]["Id"];
            pack_id: string;
            version: string;
            /** @enum {string} */
            origin: "store" | "host";
            source_url: string | null;
            checksum: string | null;
            install_path: string;
            /** @enum {string} */
            status: "declared" | "installed" | "failed" | "retired";
            /** @description Why the version is failed or retired, for example the tool store's check that failed; null otherwise. */
            status_reason: string | null;
            /** Format: date-time */
            checked_at: string | null;
        };
        Grammar: {
            id: components["schemas"]["Id"];
            pack_id: string;
            /**
             * @description The grammar file's path inside the pack
             * @example grammar/1.x.yaml
             */
            file: string;
            /** @example >=1.115.0 <2.0.0 */
            version_range: string;
            content_hash: string;
            loaded_at: components["schemas"]["Time"];
        };
        /** @description One flag of a command, in the grammar file's field names. Optional fields are left out when empty. */
        FlagSpec: {
            /**
             * @description The flag's key: the `shared_flags` key, or the long name without its dashes. `target.from` and `target_args.secondary.from` entries (`flag:<name>`) refer to it; for example `flag:project` can be `--project-id`. In the stored schema only; not part of `schema_hash`.
             * @example repo
             * @example project
             */
            name: string;
            /** @example --repo */
            long: string;
            short?: string;
            /**
             * @description `json` (MCP packs). `file` (D153): the caller names a file, which the tg client reads or writes under its own compiled table; the core takes only the client's placeholder (`tg-file:<n>`, `tg-out:<n>`). See `file`.
             * @enum {string}
             */
            type: "string" | "int" | "bool" | "enum" | "date" | "duration" | "json" | "file";
            values?: string[];
            min?: number;
            max?: number;
            max_length?: number;
            repeatable?: boolean;
            /** @description D152, on a repeatable flag: how many times the caller may give it at most (glab mr create: --assignee and --reviewer 5, --label 20); one more is refused (repeated_flag). Left out when there is no cap; part of `schema_hash`. */
            max_count?: number;
            format?: string;
            target?: components["schemas"]["TargetKind"];
            /** @example hint:git_branch */
            default_from?: string;
            /** @description Present when the gateway refuses this flag; the reason. */
            forbidden?: string;
            /** @description The gateway sets this flag; the caller may not. Named as in the pack format. */
            gateway_only?: boolean;
            /** @description Present (true) when the caller must give the flag (a required bool must be true), such as m365 teams team list --joined. */
            required?: boolean;
            /** @description Present (true) when the value is passed to the backend without the gateway looking inside it, such as a query (D49). */
            free_form?: boolean;
            /** @description MCP packs: the tool property the flag fills, when it is not the long name without its dashes. */
            property?: string;
            /**
             * @description MCP packs: what the gateway sets a gateway_only flag to on every call; work_folder is the call's own work folder, removed after it.
             * @enum {string}
             */
            gateway_value?: "work_folder";
            /** @description D153: present (true) on a write's bool flag that makes the backend change nothing (a dry run): a request that gives it needs no approval, and its execution has `dry_run`. Only a write's flag; part of `schema_hash`. */
            side_effect_free?: boolean;
            /** @description For type json: the top-level type the value is checked against, and nothing else. */
            json_schema?: {
                type?: string | string[];
            };
            refused_start?: components["schemas"]["RefusedStart"];
            content?: components["schemas"]["ContentRules"];
            file?: components["schemas"]["FileRules"];
        };
        /** @description A file flag (type `file`, D148, D153, pack-format.md section 16): which way the file goes, the kinds it may be and its size limit. Present only on a file flag; part of `schema_hash`. Which flags the client actually reads or writes is its own compiled table, never this. */
        FileRules: {
            /**
             * @description `in`: the backend reads the file (a body the client sends); `out`: the backend writes it (a result the client saves where the caller asked).
             * @enum {string}
             */
            direction: "in" | "out";
            /** @description A subset of text and json for `in`; of text, json and html for `out`. */
            kinds: ("text" | "json" | "html")[];
            max_bytes: number;
        };
        /** @description A content flag (D149, pack-format.md section 16): a string value that may hold line feeds and tabs (a CRLF becomes LF; a lone CR, every other control character, every bidirectional formatting character and every other invisible format character, Unicode category Cf such as zero-width spaces and joiners, the word joiner, a byte order mark, a soft hyphen and tag characters (D151), are refused), bounded by `max_bytes` instead of the parser's limit for other values, and logged as a byte count and digest, never as text. Present only on a content flag; in the stored schema, and part of `schema_hash` through the command's own hashed entry. */
        ContentRules: {
            /** @description The value's limit in bytes of UTF-8, after CRLF becomes LF. */
            max_bytes: number;
            /** @description What no line may start with, after its leading white space and invisible format characters, compared without regard to case: `/` (GitLab quick actions) in an MR description. */
            refused_line_start?: string[];
            /** @description Whole values refused, compared without regard to case: `-`, which glab reads as "open an editor". */
            refused_values?: string[];
        };
        /** @description SQL packs: what a free-form value may not start with, after its leading spaces, compared without regard to case: `prefixes`, and whole first words (`words`, a word ending at the first character that is not a letter, digit or `_`, or at the end of the value). It keeps a backend's own commands out of a query (psql's `\` meta-commands; sqlcmd's `:` and `!` commands and EXIT, QUIT and the rest). Present only when the grammar gives one. */
        RefusedStart: {
            prefixes?: string[];
            words?: string[];
        };
        /** @description One positional argument, in the grammar file's field names. Optional fields are left out when empty. */
        ArgumentSpec: {
            name: string;
            /**
             * @description `json` (MCP packs).
             * @enum {string}
             */
            type: "string" | "int" | "bool" | "enum" | "date" | "duration" | "json";
            required: boolean;
            values?: string[];
            min?: number;
            max?: number;
            max_length?: number;
            format?: string;
            target?: components["schemas"]["TargetKind"];
            default_from?: string;
            /** @description Present (true) when the value is passed to the backend without the gateway looking inside it, such as a query (D49). */
            free_form?: boolean;
            refused_start?: components["schemas"]["RefusedStart"];
        };
        /** @description A row of the `command` table (the tool catalog). */
        Command: {
            id: components["schemas"]["Id"];
            grammar_id: components["schemas"]["Id"];
            pack_id: string;
            /** @example mr list */
            path: string;
            /** @enum {string} */
            operation: "read" | "write" | "execute" | "deploy";
            /** @enum {string} */
            risk: "low" | "medium" | "high" | "critical";
            /** @description Which target kind the command acts on and where the target comes from, tried in order. */
            target_args: {
                kind: components["schemas"]["TargetKind"] | null;
                required: boolean;
                /**
                 * @example [
                 *       "flag:repo",
                 *       "hint:git_remote"
                 *     ]
                 */
                from: string[];
                /** @description The secondary target the command acts in inside its target (D56): a Jira project or a Confluence space inside the site. `from` lists the flags and arguments that name it (never a hint); empty when the command can never name one (a JQL or CQL query, content by id), and then a project or space whitelist for the site refuses it unless it holds `*`. Null for a command with no secondary target (every glab and sf command). */
                secondary: {
                    kind: components["schemas"]["TargetKind"];
                    required: boolean;
                    /**
                     * @example [
                     *       "argument:id"
                     *     ]
                     * @example [
                     *       "flag:space"
                     *     ]
                     * @example []
                     */
                    from: string[];
                } | null;
            };
            exposes_credentials: boolean;
            needs_local_files: boolean;
            cache_seconds: number;
            /** @description True when the command carries a free-form input (a SOQL, JQL or CQL query) that the gateway passes on without inspecting it (D49). Enabling it is one whole permission: it allows any such query the backend login can run against a whitelisted target. */
            free_form: boolean;
            /** @description The command's arguments and flags, with shared flags written out in place in rebuild order. Both lists are always present. */
            schema: {
                arguments: components["schemas"]["ArgumentSpec"][];
                flags: components["schemas"]["FlagSpec"][];
                /** @description MCP packs: the tool the command calls, in the server's own name; left out for a CLI command. */
                tool?: string;
            };
            /** @description `sha256:` and the hex SHA-256 of the whole grammar entry (not only `schema`), so a change to operation, risk, target or a shared flag marks the command `changed`. */
            schema_hash: string;
            description: string;
            /** @enum {string} */
            review_state: "new" | "changed" | "reviewed" | "removed";
            first_seen_at: components["schemas"]["Time"];
            changed_at: components["schemas"]["Time"];
        };
        CommandSetting: {
            tenant_id: components["schemas"]["Id"];
            pack_id: string;
            command_path: string;
            enabled: boolean;
            changed_by: string | null;
            /** Format: date-time */
            changed_at: string | null;
        };
        CommandSettingChange: {
            enabled: boolean;
            /** @description Optional (D54): the change is routine, and its audit event records who changed what and when without a note. Kept in the audit event when given; a missing or blank reason is recorded as empty. Trimmed; no control characters. */
            reason?: string;
        };
        CatalogCommand: components["schemas"]["Command"] & {
            setting: components["schemas"]["CommandSetting"] | null;
            grammar_version_range: string;
        };
        /** @description An environment (D81 to D83). The id never changes and is never reused: ten characters of `[a-z0-9]` (D85: older ids were replaced once, at start-up). The label is the name people type and see. `name` repeats the label for clients written before labels. */
        Environment: {
            /** @example e7k2q9m4xa */
            id: string;
            /** @description Always null; environments are the platform's. */
            tenant_id: string | null;
            /** @example UAT */
            label: string;
            /** @description The label again. */
            name: string;
            description: string;
            /** @description Shown */
            is_production: boolean;
            /** @description The place in the list; active ones are listed first. */
            position: number;
            /** @enum {string} */
            status: "active" | "retired";
            retired_at: components["schemas"]["Time"] | null;
        };
        EnvironmentList: {
            items: components["schemas"]["Environment"][];
        };
        /** @description The environment a stored row names (a connection, a rule, a whitelist entry, a scope, an execution), resolved from every environment, so a retired one keeps its label (D83). `status` is `active` or `retired` (`unknown` only for an id with no row, which the database rules out). Pickers use `GET /environments?status=active` or the integrations view's `environments`, which list active ones only. */
        EnvironmentRef: {
            id: string;
            label: string;
            /** @enum {string} */
            status: "active" | "retired" | "unknown";
        };
        EnvironmentCreate: {
            label: string;
            description?: string;
            /** @default false */
            is_production?: boolean;
            reason: string;
        };
        EnvironmentLabelChange: {
            label: string;
            reason: string;
        };
        EnvironmentDescribeChange: {
            description: string;
            reason: string;
        };
        EnvironmentProductionChange: {
            is_production: boolean;
            reason: string;
        };
        EnvironmentMove: {
            /** @description The 1-based place among the active environments. */
            position: number;
            reason: string;
        };
        EnvironmentRetire: {
            reason: string;
        };
        /** @description A reference to secrets: where they are and which variables they fill. Never a secret (D52). `host` holds nothing (the backend uses the person's own login); `os_store` keeps one entry per variable in the Windows Credential Manager, named `tg/<id>/<variable>`, so `locator` is `tg/<id>/`; `env_file` reads the variables from the file `locator` names; `volume_store` (docker mode) keeps one file per variable in the state folder's `secrets/<id>/`, with `locator` `tg/<id>/` as for `os_store`. `mounted` and `secret_manager` are not built (a mounted secret is an env file in a mounted folder). */
        CredentialRef: {
            id: components["schemas"]["Id"];
            tenant_id: components["schemas"]["Id"];
            /** @enum {string} */
            provider: "host" | "os_store" | "env_file" | "volume_store" | "mounted" | "secret_manager";
            locator: string;
            /** Format: date-time */
            expires_at: string | null;
            /**
             * Format: date-time
             * @description When a secret was last set (os_store
             */
            rotated_at: string | null;
            /** Format: date-time */
            last_check_at: string | null;
            last_check_status: string | null;
            /** @description The variables the reference supplies to a server's environment, by name. Empty for `host`. */
            variables: string[];
            /**
             * Format: date-time
             * @description When the reference was removed; a removed reference is never used again.
             */
            removed_at: string | null;
        };
        /** @description A new credential reference. `file` is required for `env_file` and refused for `os_store` and `volume_store`. `os_store` only in local mode, `volume_store` only in docker mode. */
        CredentialCreate: {
            /** @enum {string} */
            provider: "os_store" | "env_file" | "volume_store";
            /** @description For `env_file`: the env file's absolute, clean path. */
            file?: string;
            variables: string[];
            reason: string;
        };
        /** @description One secret for an `os_store` or `volume_store` reference. It goes to the credential store only; it is never stored in the database, logged, put in an audit event or returned. */
        CredentialSecret: {
            value: string;
            reason: string;
            /**
             * @description Optional (D72): the day the secret expires, as the person enters it (YYYY-MM-DD, after today, at most 3660 days ahead; never read from the secret), kept on the reference as its `expires_at` (the start of that day, UTC) and shown by onboarding status. Left out, the reference keeps its expiry; an empty string clears it.
             * @example 2027-01-31
             */
            expires_at?: string;
        };
        CredentialPage: {
            items: components["schemas"]["CredentialRef"][];
            next_cursor: string | null;
        };
        /**
         * @description `connection.last_health_status`. `not_checked` until onboarding verify sets `healthy` or `failing`; nothing else writes it yet.
         * @enum {string}
         */
        HealthStatus: "healthy" | "degraded" | "failing" | "not_checked";
        Connection: {
            id: components["schemas"]["Id"];
            tenant_id: components["schemas"]["Id"];
            pack_id: string;
            environment_id: string | null;
            /** @description The environment environment_id names, resolved from every environment: a retired one keeps its label, with status retired (D83). Null for none. */
            environment?: components["schemas"]["EnvironmentRef"] | null;
            name: string;
            /**
             * @description A host name with an optional port, no scheme or path.
             * @example gitlab.example.test
             */
            upstream_url: string;
            credential_ref_id: components["schemas"]["Id"];
            backend_version_id: string | null;
            require_exact_grammar: boolean;
            /** @description The connection's settings (D140): only those the pack declares (`Pack.connection_settings`), each one of its values, e.g. `{"encrypt": "disable"}` for sqlcmd. A setting left out has its default, which adds no flag. */
            settings: {
                [key: string]: string;
            };
            /** @enum {string} */
            status: "active" | "disabled";
            /** Format: date-time */
            last_health_at: string | null;
            last_health_status: components["schemas"]["HealthStatus"];
            created_at: components["schemas"]["Time"];
        };
        ConnectionCreate: {
            pack_id: string;
            name: string;
            upstream_url: string;
            /** @description Environment id or name. Only for a pack whose targets have environments. */
            environment_id?: string;
            /** @description Backend version id or version. Must be installed. Defaults to the installed host version, or, with no host copy, the newest installed tool store version the grammar accepts. */
            backend_version_id?: string;
            require_exact_grammar?: boolean;
            /** @description Only the settings the pack declares, each one of its values (D140); anything else is `invalid_settings`. Stored as checked. */
            settings?: {
                [key: string]: string;
            };
            /** @description The tenant's credential reference the connection uses. Left out, the connection gets a new `host` reference, which holds nothing; a pack that needs a variable (an MCP pack, or a CLI pack such as rd or gcx) refuses that (`credential_required`), as every pack does in docker mode but one whose credential variables are all optional (D126). */
            credential_ref_id?: string;
            reason: string;
        };
        ConnectionUpdate: {
            name?: string;
            upstream_url?: string;
            /** @description Environment id or name; an empty string clears it. */
            environment_id?: string;
            backend_version_id?: string;
            require_exact_grammar?: boolean;
            /** @description Replaces the connection's settings: only those the pack declares, each one of its values (D140); `{}` clears them. */
            settings?: {
                [key: string]: string;
            };
            /** @enum {string} */
            status?: "active" | "disabled";
            /** @description The tenant's credential reference the connection uses from now on. */
            credential_ref_id?: string;
            reason: string;
        };
        /** @description One pack with what the integrations screen needs, in one response. */
        Integration: {
            pack: components["schemas"]["Pack"];
            backend_versions: components["schemas"]["BackendVersion"][];
            grammars: components["schemas"]["Grammar"][];
            connections: components["schemas"]["Connection"][];
            credential_refs: components["schemas"]["CredentialRef"][];
            environments: components["schemas"]["Environment"][];
            command_count: number;
        };
        /**
         * @description A row of `rule`. Rules belong to one policy version and are never changed; each version
         *     holds its own copy, so a rule's id is per version. Order within a version is
         *     `position`. `command_pattern` is command words, optionally ending in ` *` (one or more
         *     further words), or `*` alone (every command).
         */
        Rule: {
            id: components["schemas"]["Id"];
            policy_version_id: components["schemas"]["Id"];
            /** @description Null for a platform rule. */
            tenant_id: string | null;
            position: number;
            /**
             * @description `approval` (D153): a grant on the condition that a person approves each run (`tg approve`); it matches only a write it names exactly, never a read. Deny beats approval, approval beats allow, and an approval at any layer makes the run need approval.
             * @enum {string}
             */
            effect: "allow" | "deny" | "approval";
            /** @enum {string} */
            subject_kind: "tenant" | "profile" | "person";
            /** @description Null for a platform rule that applies to every tenant. */
            subject_id: string | null;
            pack_id: string;
            /** @example mr * */
            command_pattern: string;
            version_range: string | null;
            environment_id: string | null;
            /** @description The environment environment_id names, resolved from every environment: a retired one keeps its label, with status retired (D83). Null for none. */
            environment?: components["schemas"]["EnvironmentRef"] | null;
            argument_constraints: components["schemas"]["ArgumentConstraints"];
            limits: components["schemas"]["Limits"];
        };
        /** @description A row of `whitelist_entry`. Entries are versioned with the policy they belong to. A primary entry names a target (a repository, an org, a site); a secondary entry (D56) names a Jira project, a Confluence space or a Confluence page (D153) inside one site, its `parent_target`. When a whitelist has any secondary entries of a kind for a site, a command on that site must name a matching project or space, and one that names none passes only an entry `*`; with none, the site alone decides. An entry's `access` (D146) is `read` or `write`: a read counts only read entries and a write only write entries, so a write entry never changes a read decision; a layer (the platform's included) with no write entry for the pack and kind denies a write. A write inside a site (D153) needs a write entry for the site and one for its project or page at every layer, and must name the project or page. */
        WhitelistEntry: {
            id: components["schemas"]["Id"];
            policy_version_id: components["schemas"]["Id"];
            /** @description Null for a platform entry. */
            tenant_id: string | null;
            position: number;
            /** @enum {string} */
            subject_kind: "tenant" | "profile";
            /** @description Null for a platform entry that applies to every tenant. */
            subject_id: string | null;
            pack_id: string;
            target_kind: components["schemas"]["TargetKind"];
            /**
             * @description A primary entry: exact (`group/project`), or whole segments ending in `/*` (`group/*`, every target below `group` at any depth); for target kind `org` only, also `*@<domain>` (D150: every username whose part after its last `@` is the domain, case aside; the domain is lower-case letters, digits, `.` and `-`). A secondary entry: one key (`ABC`, or a Teams channel id, which may contain `:`), or `*` (any secondary target of the parent, and a command that names none). Case-sensitive, but for the domain of a `*@<domain>` entry.
             * @example group/*
             * @example ABC
             * @example *
             */
            pattern: string;
            /** @description When set */
            environment_id: string | null;
            /** @description The environment environment_id names, resolved from every environment: a retired one keeps its label, with status retired (D83). Null for none. */
            environment?: components["schemas"]["EnvironmentRef"] | null;
            /**
             * @description `secondary` for an entry inside a parent target (D56), else `primary`.
             * @enum {string}
             */
            level: "primary" | "secondary";
            /** @description The site a secondary entry belongs to, exactly (`jira.example.test`); null for a primary entry. */
            parent_target: string | null;
            /**
             * @description `read` (every entry made before writes, and the default) or `write` (D146): a write counts only `write` entries, a read only `read` entries.
             * @enum {string}
             */
            access: "read" | "write";
        };
        Policy: {
            id: components["schemas"]["Id"];
            /** @description Null for the platform's policy. */
            tenant_id: string | null;
            /**
             * @example platform
             * @example tenant
             */
            name: string;
            current_version_id: string | null;
            current_version_number: number | null;
            created_at: components["schemas"]["Time"];
        };
        PolicyListItem: components["schemas"]["Policy"] & {
            tenant: components["schemas"]["Tenant"] | null;
        };
        PolicyVersion: {
            id: components["schemas"]["Id"];
            policy_id: components["schemas"]["Id"];
            tenant_id: string | null;
            number: number;
            author_person_id: string | null;
            /** @description The author by name, also one who is not a current member; null when there is none. */
            author: components["schemas"]["PersonName"] | null;
            reason: string;
            created_at: components["schemas"]["Time"];
            current: boolean;
        };
        /** @description One version of a policy with its whole rule and whitelist set. `policy` and `version` are null for an owner with no policy. */
        PolicyDetail: {
            policy: components["schemas"]["Policy"] | null;
            version: components["schemas"]["PolicyVersion"] | null;
            rules: components["schemas"]["Rule"][];
            whitelist: components["schemas"]["WhitelistEntry"][];
            /** @description About the change just made, which was made (D153): `inert`, an approval rule whose pattern names no write of the pack, so it matches nothing. Left out when there are none. */
            warnings?: {
                /** @enum {string} */
                code: "inert";
                message: string;
            }[];
        };
        RuleCreate: {
            /**
             * @description `approval` (D153) grants a write it names exactly on the condition that a person approves each run. One whose pattern names no write of the pack (a read, `*`, `mr *`) is written but matches nothing, and the answer carries the warning `inert`. A team bundle never carries one.
             * @enum {string}
             */
            effect: "allow" | "deny" | "approval";
            /**
             * @default tenant
             * @enum {string}
             */
            subject_kind?: "tenant" | "profile" | "person";
            /** @description A tenant (platform rules only; id or name), a profile of the policy's owner (id or name), or a person id. */
            subject_id?: string;
            pack_id: string;
            /**
             * @example mr *
             * @example mr list
             * @example *
             */
            command_pattern: string;
            /** @example >=1.115.0 <2.0.0 */
            version_range?: string;
            /** @description An environment id or name; only for packs with environments. */
            environment_id?: string;
            /** @description Checked in full when written, against every command the pattern covers in the pack's grammars, and stored normalised (`invalid_argument_constraints` otherwise). Values may be written as strings or whole numbers; they are stored in the grammar's canonical form. Allow rules only. */
            argument_constraints?: components["schemas"]["ArgumentConstraints"];
            /** @description Checked in full when written (`invalid_limits` otherwise). Allow rules only. */
            limits?: components["schemas"]["Limits"];
            reason: string;
        };
        WhitelistEntryCreate: {
            /**
             * @default tenant
             * @enum {string}
             */
            subject_kind?: "tenant" | "profile";
            subject_id?: string;
            pack_id: string;
            target_kind: components["schemas"]["TargetKind"];
            /**
             * @description For a primary kind, a target pattern; for a secondary kind (a kind the pack declares inside another), `*` or one key that passes the format of the value the kind names (twg: `jira-project`, upper case, for a project; `confluence-space` for a space; `confluence-id`, a page's numeric id, for a page, the format the pack declares for the kind), and for a space not all digits (twg may read it as a space id) and not a personal space `~x` (reachable only through `*`). Otherwise `invalid_pattern`, with a message naming the format or the rule. A write entry's rules are under `access`.
             * @example group/*
             * @example group/project
             * @example ABC
             * @example 12345
             * @example *
             */
            pattern: string;
            environment_id?: string;
            /**
             * @description Required for a secondary kind (D56), and refused for a primary one (`invalid_parent_target`): one exact target of the parent kind that the pack's grammar would accept there (a lower-case site name for twg), not a pattern.
             * @example jira.example.test
             */
            parent_target?: string;
            /**
             * @description D146: `read` when left out. Given, exactly `read` or `write` in lower case (`Write`, `rw` and an empty value are `invalid_access`). A write entry's pattern is exact. For a primary kind (D149) it is one target: a suffix pattern is `invalid_pattern` everywhere, and `group/*` is `invalid_pattern` but in the platform's whitelist for tenants (subject `tenant`), the ceiling. For a secondary kind (D153: any secondary kind, for example a Jira project key or a Confluence page id, with its `parent_target` site; it takes effect only when a write names that kind) it is one key: `*` is `invalid_pattern` but in that same ceiling. A platform profile's entry is exact too. A write inside a site needs a write entry for the site as well, at every layer.
             * @default read
             * @enum {string}
             */
            access?: "read" | "write";
            reason: string;
        };
        PolicyRollback: {
            /** @description The number of the version to make current. */
            version: number;
            reason: string;
        };
        BundleExport: {
            /** @description The bundle's text, `tg-team-policy/v1` YAML. */
            bundle: string;
            /** @description `sha256:` and the 64 lower-case hex digits of the SHA-256 of the text with every CRLF written as LF: a CRLF copy of the file has the same hash. */
            sha256: string;
            name: string;
            /** @description The number of the policy version exported. */
            version: number;
            /** @description Rules for one person left out; person ids belong to one core. */
            person_rules_skipped: number;
            /** @description Write whitelist entries (`access: write`, D146) left out: a bundle never carries one; each is added on the core it is for. */
            write_entries_skipped: number;
            /** @description Enabled write commands (D146) left out of `commands.enabled`: a bundle never enables a write; each core's administrator enables one there, with a reason. */
            write_switches_skipped: number;
            /** @description Approval rules (D153) left out: a bundle never carries one, and an import keeps each core's own (`rules.approval_kept`). */
            approval_rules_skipped: number;
        };
        BundlePlanInput: {
            /** @description The bundle's text, as the file holds it, at most 256 KiB; the body is at most twelve times that plus 16 KiB (room for two texts). */
            bundle: string;
            /** @description Optional; a text with another hash (line endings aside, as in `BundleExport`) is refused. */
            sha256?: string;
            /** @description Optional: the member's personal file (D83), the same format, at most 256 KiB. Its rules, entries, profiles and commands are added after the team's. */
            local?: string;
            /** @description Optional; as `sha256`, for `local`. */
            local_sha256?: string;
        };
        BundleImportInput: {
            /** @description The bundle's text, as the file holds it, at most 256 KiB; the body is at most twelve times that plus 16 KiB (room for two texts). */
            bundle: string;
            /** @description The hash import-plan returned for this text; the text may differ from the planned one in its line endings only. */
            sha256: string;
            /** @description The personal file planned with the bundle, if any. */
            local?: string;
            /** @description Required with `local`: the `local_sha256` import-plan returned. `local_sha256` without `local` is `422 missing_field`. */
            local_sha256?: string;
            /** @description The `base_version` import-plan returned: the tenant's current policy version when it was planned, 0 for none. */
            expect_version: number;
            reason: string;
        };
        BundleSubject: {
            /**
             * @description `person` only for a removed rule of the current version; a bundle never holds one.
             * @enum {string}
             */
            kind: "tenant" | "profile" | "person";
            /** @description The profile's name; for a removed person rule, the person's id. Absent for tenant. */
            name?: string;
        };
        /** @description An environment as a bundle names it (D83), by id with its label beside it. */
        BundleEnvRef: {
            id: string;
            label: string;
        };
        BundleRule: {
            /** @description The rule's id for a rule of the current version (a removed or kept one); null for the bundle's. */
            id: string | null;
            /**
             * @description For an added or skipped rule, the file it comes from: `team` (the bundle) or `local` (the personal file); null for a removed or kept one.
             * @enum {string|null}
             */
            source: "team" | "local" | null;
            /** @description For a skipped rule, why: `already in the team file`; for a kept approval rule, `kept: approval rules are not managed by bundles`; null otherwise. */
            message?: string | null;
            /**
             * @description `approval` (D153) only in a plan's `rules.approval_kept`: a bundle's text never holds it (`422 invalid_bundle`).
             * @enum {string}
             */
            effect: "allow" | "deny" | "approval";
            subject: components["schemas"]["BundleSubject"];
            pack: string;
            command: string;
            /** @description The environment; absent for none. */
            environment?: components["schemas"]["BundleEnvRef"];
            version_range?: string;
            /** @description The rule's argument_constraints; absent for none. */
            constraints?: {
                [key: string]: unknown;
            };
            /** @description The rule's limits; absent for none. */
            limits?: {
                [key: string]: unknown;
            };
        };
        BundleEntry: {
            /** @description The entry's id for an entry of the current version (a removed one); null for the bundle's. */
            id: string | null;
            /**
             * @description As for `BundleRule`.
             * @enum {string|null}
             */
            source: "team" | "local" | null;
            /** @description As for `BundleRule`. */
            message?: string | null;
            subject: components["schemas"]["BundleSubject"];
            pack: string;
            target_kind: components["schemas"]["TargetKind"];
            pattern: string;
            environment?: components["schemas"]["BundleEnvRef"];
            parent_target?: string;
            /**
             * @description Absent for a read entry. A bundle never carries a write entry (D146): a file with `access: write` is refused (`422 invalid_bundle`) and an export leaves write entries out. Only a plan's `write_kept` shows `write`: the current version's write entries, which an import keeps.
             * @enum {string}
             */
            access?: "read" | "write";
        };
        BundleCommandRef: {
            pack: string;
            path: string;
        };
        BundlePlan: {
            /** @description The tenant the import is for, the one in the path (a bundle never names one). */
            tenant: {
                id: components["schemas"]["Id"];
                name: string;
            };
            bundle: {
                name: string;
                version: number;
                note: string;
            };
            /** @description The text's hash */
            sha256: string;
            /** @description The personal file's header when one was given; null otherwise. */
            local: {
                name: string;
                version: number;
                note: string;
            } | null;
            /** @description The personal file's hash */
            local_sha256: string | null;
            /** @description The environments the files list (D83), the team's first. `exists`: this core has the id, active; `label`, `production` and `description` are then this core's, never the file's, and `label_differs` and `production_differs` give both values where the file differs (an import changes neither; every rule and entry line of the plan names the environment by this core's `{id, label}`). `create`: missing here; the import creates it with this id, label, description and flag, at the end of the list (`created` in an import's answer). `needs_platform_admin`: missing, and the caller is not a platform administrator, who alone may create one: the import is refused `403 platform_admin_required`. An id this core has retired stops the plan `409 environment_retired`; a missing id whose label an active environment here has (case aside) stops it `409 label_taken`; a missing id that is a label here (active or retired) or in either file, or a label that is an id here, stops it `422 invalid_label`, naming both. */
            environments: {
                id: string;
                label: string;
                production: boolean;
                description: string;
                /** @enum {string} */
                source: "team" | "local";
                /** @enum {string} */
                action: "exists" | "create" | "created" | "needs_platform_admin";
                /** @description For `exists`, when the file labels the environment otherwise; null when it agrees, and for an environment the import creates. */
                label_differs: {
                    /** @description This core's label. */
                    here: string;
                    /** @description The file's label. */
                    file: string;
                } | null;
                /** @description For `exists`, when the file's production flag differs; null otherwise. */
                production_differs: {
                    /** @description This core's flag. */
                    here: boolean;
                    /** @description The file's flag. */
                    file: boolean;
                } | null;
                message: string | null;
            }[];
            /** @description The number of the tenant's current policy version, which the import replaces; 0 when it has none. The import carries it as `expect_version`. */
            base_version: number;
            rules: {
                added: components["schemas"]["BundleRule"][];
                /** @description Every rule of the current version the import drops. Never an approval rule (see `approval_kept`). */
                removed: components["schemas"]["BundleRule"][];
                /** @description The current version's approval rules (D153), which the import carries into the new version unchanged, after the files' rules: bundles never carry approval rules, so they do not manage them. `id` is the rule's current id, `source` null, `message` `kept: approval rules are not managed by bundles`, `effect` approval. */
                approval_kept: components["schemas"]["BundleRule"][];
                kept: number;
                person_rules_removed: number;
                /** @description The personal file's rules the team file has already (D83): left out, never refused; `source` local, `message` `already in the team file`. */
                skipped: components["schemas"]["BundleRule"][];
            };
            whitelist: {
                added: components["schemas"]["BundleEntry"][];
                /** @description Every read entry of the current version the import drops. Never a write entry (see `write_kept`). */
                removed: components["schemas"]["BundleEntry"][];
                /** @description The read entries both the files and the current version hold. */
                kept: number;
                /** @description The personal file's entries the team file has already */
                skipped: components["schemas"]["BundleEntry"][];
                /** @description The current version's write entries (`access: write`, D146), which the import carries into the new version unchanged: bundles never carry write entries, so they do not manage them. `id` is the entry's current id, `source` null, `message` `kept: write entries are not managed by bundles`. */
                write_kept: components["schemas"]["BundleEntry"][];
            };
            profiles: {
                name: string;
                description: string;
                /** @enum {string} */
                status: "active" | "disabled";
                /** @enum {string} */
                source: "team" | "local";
                /** @enum {string} */
                action: "create" | "exists";
                /** @description How an existing profile differs from the bundle's; an import does not change it. */
                differences: string[];
            }[];
            commands: {
                pack_id: string;
                path: string;
                /** @enum {string} */
                source: "team" | "local";
                /**
                 * @description `enable` in a plan; `enabled` once an import switched it on; `skipped` for a personal file's command the team file lists (message `already in the team file`).
                 * @enum {string}
                 */
                action: "enable" | "enabled" | "already_enabled" | "refused" | "skipped";
                /** @description For `refused`: `command_not_found`, `operation_not_available`, `review_required` or `command_removed`. */
                code: string | null;
                message: string | null;
            }[];
            /** @description Commands enabled here that the bundle does not list; an import leaves them enabled. */
            commands_left_enabled: components["schemas"]["BundleCommandRef"][];
            connections_wanted: {
                name: string;
                pack_id: string;
                /** @description The environment's label: this core's when it has the id, the bundle's otherwise. */
                environment: string | null;
                environment_id: string | null;
                note: string;
                /**
                 * @description An import creates no connection.
                 * @enum {string}
                 */
                state: "exists" | "disabled" | "differs" | "missing";
                message: string | null;
            }[];
            /** @description The packs the bundle's header names, with the exporting core's content hash and this core's. */
            packs: {
                pack_id: string;
                bundle: string;
                local: string | null;
                /** @enum {string} */
                state: "same" | "differs" | "missing";
            }[];
            warnings: {
                /** @description The rule's index in its file. */
                rule: number;
                /** @enum {string} */
                source: "team" | "local";
                /** @enum {string} */
                code: "inert_by_ceiling";
                message: string;
            }[];
        };
        BundleImport: {
            plan: components["schemas"]["BundlePlan"];
            policy: components["schemas"]["PolicyDetail"];
        };
        Profile: {
            id: components["schemas"]["Id"];
            /** @description Null for a platform profile */
            tenant_id: string | null;
            /** @example bug-analysis */
            name: string;
            description: string;
            /** @enum {string} */
            status: "active" | "disabled";
            created_at: components["schemas"]["Time"];
            /** @description The profile's rules in its owner's current version. Null in lists, and for a platform profile read by someone who is not a platform administrator. */
            rules: components["schemas"]["Rule"][] | null;
            whitelist: components["schemas"]["WhitelistEntry"][] | null;
        };
        ProfileCreate: {
            name: string;
            /** @description One line: a control character, a line separator, a bidirectional formatting character or any other invisible format character (Unicode category Cf, D151) is `422 invalid_description`, so a bundle export can always carry it. */
            description?: string;
            reason: string;
        };
        DefaultProfileChange: {
            /** @description A profile id or name; empty clears the stored profile. */
            profile: string;
            reason?: string;
        };
        SimulateRequest: {
            /**
             * @example [
             *       "glab",
             *       "mr",
             *       "list",
             *       "--repo",
             *       "group/project"
             *     ]
             */
            args: string[];
            /** @description As a client would send them: `git_remote`, `git_branch`. */
            hints?: {
                [key: string]: string;
            };
            /** @description As `TG_PROFILE`. `tg admin policy test` sends its `--profile` flag */
            profile?: string;
            /** @description As the gateway option `--env` (refused by a pack without environments). */
            environment?: string;
            /** @description As `TG_ENV` (ignored by a pack without environments). `tg admin policy test` sends the shell's `TG_ENV`. */
            environment_var?: string;
            /** @description A scope id in the tenant (`tg admin policy test --scope`): decide as that scope's token would, with its session's tenant and profile, the scope and every scope above it, and the budget as it stands, which the simulator does not spend. The caller must own the scope or administer the tenant (`404 scope_not_found` otherwise). */
            scope?: string;
        };
        SimulateResult: {
            decision: components["schemas"]["Decision"];
            decision_source: components["schemas"]["DecisionSource"];
            decision_reason: string;
            /** @description What tg would exit with: 0 when it would run, or a gateway code. */
            exit_code: number;
            /** @description True when every check passed, the gateway's own preconditions included. */
            would_run: boolean;
            messages: string[];
            pack_id: string | null;
            command_path: string | null;
            target_kind: string | null;
            target: string | null;
            connection_id: string | null;
            environment_id: string | null;
            profile_id: string | null;
            policy_version_id: string | null;
            rule_id: string | null;
            whitelist_entry_id: string | null;
            scope_id: string | null;
            effective_limits: components["schemas"]["EffectiveLimits"] | null;
            error: string | null;
            /** @description The rule `rule_id` names, with its layer. Shown to every caller of the simulator, a platform rule included, because the rule that decided is what explains the decision (architecture section 9); no other platform rule is shown. */
            rule: components["schemas"]["DecidingRule"] | null;
            /** @description The entry `whitelist_entry_id` names, the platform's included. */
            whitelist_entry: components["schemas"]["WhitelistEntry"] | null;
            /** @description The secondary kind the command acts in inside its target (D56: `project`, `space`), as the execution log would hold it; null for a command with none. */
            secondary_target_kind: string | null;
            /** @description The project or space the command names; null when it names none (a query, an issue number, content by id). */
            secondary_target: string | null;
            /** @description The entry that let the secondary target through, kept when a later step then refused the request, like `whitelist_entry_id`; null when policy or the whitelist denied it, or no whitelist lists that kind for the site. */
            secondary_whitelist_entry_id: string | null;
            /** @description The entry `secondary_whitelist_entry_id` names, the platform's included. */
            secondary_whitelist_entry: components["schemas"]["WhitelistEntry"] | null;
            /** @description The tenant's switch for the command as the request reached it (D142): the row that decided, and whether it is on. Null when the request was refused before the switch was checked (an unknown command, no connection, a write, a command that prints a credential). Always sent; left out of `required` until the UI's mock sends it. */
            command_setting?: components["schemas"]["SimulatedSetting"] | null;
            /** @description The environment list of the rule `rule_id` names (D143), in the environments' order: null when the rule names none (every environment) or no rule is named; an empty array for a listed rule with no ids, which a deny matches everywhere and an allow nowhere. Always sent; left out of `required` as `command_setting` is. */
            rule_environments?: components["schemas"]["EnvironmentRef"][] | null;
        };
        /** @description The switch row that decided a simulated request (D142). `row` is `environment` (the row for the request's environment, which `environment_id` names), `every` (the row for every environment; `environment_id` null) or `none` (no row: the command is disabled; `environment_id` null). The row for the request's environment wins over the one for every environment; a request with no environment sees only the latter. Review is checked after the switch whichever row decided. */
        SimulatedSetting: {
            environment_id: string | null;
            enabled: boolean;
            /** @enum {string} */
            row: "environment" | "every" | "none";
        };
        /** @description A rule with the policy layer the evaluator matched it in: `platform`, `tenant` or `profile` (the chosen profile's rules, whether the profile is the platform's or the tenant's). The layer is the evaluator's, not worked out from the rule: a platform profile's rule has no tenant and is still `profile`. */
        DecidingRule: components["schemas"]["Rule"] & {
            /** @enum {string} */
            layer: "platform" | "tenant" | "profile";
        };
        /** @description A person as another record names them. Only the id and display name; never the external id. */
        PersonName: {
            id: components["schemas"]["Id"];
            display_name: string;
        };
        SignInExchange: {
            /** @description The code from the `tg ui` link: `tg_code_` and 64 lower-case hex digits. */
            code: string;
        };
        SignInSession: {
            /** @description A session token (`tg_sess_...`), shown this once. */
            token: string;
            expires_at: components["schemas"]["Time"];
        };
        MemberRoleChange: {
            /** @enum {string} */
            role: "member" | "admin";
            reason: string;
        };
        ReasonOptional: {
            reason?: string;
        };
        /**
         * @description Constraints on named flags (by long name, with the dashes) and arguments (by name) of
         *     the commands a rule covers. All matching allow rules apply together. No regular
         *     expressions. `{}` for none.
         * @example {
         *       "flags": {
         *         "--per-page": {
         *           "max": 20,
         *           "absent": {
         *             "fill": 20
         *           }
         *         },
         *         "--output": {
         *           "fixed": "json"
         *         }
         *       },
         *       "arguments": {
         *         "id_or_branch": {
         *           "max_length": 40
         *         }
         *       }
         *     }
         */
        ArgumentConstraints: {
            flags?: {
                [key: string]: components["schemas"]["Constraint"];
            };
            arguments?: {
                [key: string]: components["schemas"]["Constraint"];
            };
        };
        /**
         * @description `values` (an allow-list, compared exactly after the grammar's canonical form; string,
         *     enum, int and date flags), `min` and `max` (int), `max_length` (characters; string),
         *     `forbidden` (true: may not appear, from the caller or a hint), `fixed` (the gateway sets
         *     it; the caller may not give it at all). `fixed` and `forbidden` stand alone. A flag that
         *     carries the target, or one the grammar forbids or reserves for the gateway, takes none.
         *     Every value (in `values`, `fixed` and a fill) must be one the parser accepts there: an
         *     argument value never starts with a dash, so it cannot become a flag. `absent`
         *     (decision D46(a)), only with `values`, `min` or `max`: `refuse` (the default, stored
         *     explicitly) denies a call that leaves the flag or argument out, naming the bound;
         *     `{fill: value}` adds the value, which must meet the constraint, before the backend
         *     arguments are rebuilt. If any matching rule refuses, the call is refused; fills must
         *     agree (two rules of one policy that fill a name differently are refused when written;
         *     across layers the call is denied).
         */
        Constraint: {
            values?: (string | number)[];
            min?: number;
            max?: number;
            max_length?: number;
            /** @constant */
            forbidden?: true;
            fixed?: string | number | boolean;
            absent?: "refuse" | {
                fill: string | number;
            };
        };
        /**
         * @description A rule's limits; `{}` for none. Across the pack's own limits and every matching allow
         *     rule the strictest applies: the smallest timeout and output size, and every rule's
         *     concurrency and rate limit at once. Rate and concurrency count one person's calls in one
         *     tenant that the rule allowed, in memory (they start again when the core restarts or a
         *     new policy version gives the rule a new id).
         */
        Limits: {
            rate?: {
                calls: number;
                window_seconds: number;
            };
            concurrency?: number;
            max_output_bytes?: number;
            timeout_seconds?: number;
        };
        /** @description The limits a request ran (or would run) under, recorded when a rule made them tighter than the pack's. */
        EffectiveLimits: {
            timeout_seconds?: number;
            max_output_bytes?: number;
            pack_concurrency?: number;
            concurrency?: {
                rule_id?: string;
                max?: number;
            }[];
            rates?: {
                rule_id?: string;
                calls?: number;
                window_seconds?: number;
            }[];
        };
        /** @description A session. Its token is never shown; only its hash is stored. */
        Session: {
            id: components["schemas"]["Id"];
            tenant_id: components["schemas"]["Id"];
            person_id: components["schemas"]["Id"];
            profile_id: string | null;
            /** @enum {string} */
            client_kind: "claude-code" | "kiro" | "other";
            /** Format: date-time */
            started_at: string;
            /** Format: date-time */
            expires_at: string | null;
            /** Format: date-time */
            revoked_at: string | null;
        };
        ScopeCommand: {
            pack_id: string;
            /** @example mr view */
            command_pattern: string;
        };
        ScopeTarget: {
            pack_id: string;
            target_kind: string;
            /**
             * @description As `WhitelistEntry.pattern`: a primary pattern, or a secondary key (which may contain `:`) or `*`.
             * @example group/*
             * @example ABC
             * @example *
             */
            pattern: string;
            /** @description The site a secondary pattern (a Jira project or Confluence space, D56) belongs to; null for a primary pattern. */
            parent_target: string | null;
        };
        /**
         * @description A row of `scope`. At decision time a request with its token must pass the scope and every
         *     scope above it: command patterns; for a pack the scope lists targets for, a target
         *     matching one of its patterns of that kind (a kind with none reaches nothing), and when
         *     it lists secondary patterns of the command's secondary kind for that target (D56), a
         *     project or space one of them matches (`*` also for a command that names none); its
         *     environment, for packs with environments; its expiry; its own budget.
         */
        Scope: {
            id: components["schemas"]["Id"];
            tenant_id: components["schemas"]["Id"];
            session_id: components["schemas"]["Id"];
            parent_scope_id: string | null;
            person_id: components["schemas"]["Id"];
            allowed_commands: components["schemas"]["ScopeCommand"][];
            allowed_targets: components["schemas"]["ScopeTarget"][];
            environment_id: string | null;
            /** @description The environment environment_id names, resolved from every environment: a retired one keeps its label, with status retired (D83). Null for none. */
            environment?: components["schemas"]["EnvironmentRef"] | null;
            max_calls: number;
            calls_used: number;
            calls_left: number;
            /** Format: date-time */
            created_at: string;
            /** Format: date-time */
            expires_at: string;
            /** Format: date-time */
            revoked_at: string | null;
            /** @enum {string} */
            status: "active" | "expired" | "revoked" | "spent";
        };
        ScopeCreate: {
            commands: {
                /** @description A pack id or command word. */
                pack: string;
                /**
                 * @example mr view
                 * @example mr *
                 */
                command_pattern: string;
            }[];
            targets?: {
                pack: string;
                target_kind: string;
                pattern: string;
                /** @description Required for a secondary kind (D56): the exact site the project or space is in, which the scope must also list. Refused for a primary kind. */
                parent_target?: string;
            }[];
            /** @description An environment id or name. */
            environment?: string;
            ttl_seconds?: number;
            max_calls?: number;
            reason?: string;
        };
        ScopeCreated: {
            scope: components["schemas"]["Scope"];
            /** @description The scope token, shown this once. Hand it to the subagent in `TG_SCOPE`. */
            token: string;
        };
        ScopePage: {
            items: components["schemas"]["Scope"][];
            next_cursor: string | null;
        };
        /**
         * @description D153, migration 0012: `pending` moves to `approved`, `rejected`, `cancelled` or `expired` (after 60 minutes); `approved` to `used` (one run) or `expired` (not run within 15 minutes). No route cancels a request yet.
         * @enum {string}
         */
        ApprovalState: "pending" | "approved" | "rejected" | "expired" | "cancelled" | "used";
        /**
         * @description A row of `approval_request` (D153; data-model.md section 29), with the names a person
         *     reads. The binding (tenant, person, profile, environment, connection, backend version,
         *     `request_hash`) never changes; a rerun uses an approval only when all of it is the
         *     same. `arguments` is the logged argument list (a content value as
         *     `[content: N bytes]`).
         */
        Approval: {
            /** @example ap_01JFQ7Z3K4M5N6P7Q8R9S0T1V2 */
            id: string;
            tenant: components["schemas"]["NamedRef"];
            person: components["schemas"]["PersonName"];
            profile: components["schemas"]["NamedRef"] | null;
            state: components["schemas"]["ApprovalState"];
            pack_id: string;
            /** @description The pack's command word. */
            command: string;
            command_path: string;
            risk: string | null;
            /** @description The client kind of the session the request was made in. */
            client: string | null;
            /** @description The approval rule that asked for approval (the first, platform first). */
            rule_id: string | null;
            policy_version_id: string | null;
            request_hash: string;
            target_kind: string | null;
            target: string | null;
            secondary_target_kind: string | null;
            secondary_target: string | null;
            /** @description The argument list as the execution log keeps it: redacted, a content value as `[content: N bytes]`. */
            arguments: string[];
            /** @description The rebuilt arguments in clear, exactly as the request hash covers them (content values in full), in `GET /me/approvals/{approval_id}` for a pending request once checked against `request_hash`; null otherwise and in a list. Kept with the content under `TG_HOME/approvals/<id>/` and removed with it. Show each one quoted and escaped. */
            request_arguments: string[] | null;
            content: {
                flag: string;
                bytes: number;
                sha256: string;
                /** @description D153: a file the client attached and the backend would read (its `name` is its path inside the client's root); `text` is its content. A file the backend writes carries nothing to approve and is not listed. */
                file: boolean;
                name: string | null;
                /** @description The value as it would be sent, in `GET /me/approvals/{approval_id}` while the request is pending, once its length and SHA-256 are checked against `bytes` and `sha256`; null otherwise and in a list. Escape control and bidirectional characters before showing it. */
                text: string | null;
            }[];
            environment: components["schemas"]["EnvironmentRef"] | null;
            connection: {
                id: string;
                name: string | null;
                /** @description The connection's host (a twg site, a GitLab host). */
                host: string | null;
            };
            backend_version_id: string | null;
            created_at: components["schemas"]["Time"];
            expires_at: components["schemas"]["Time"];
            /** Format: date-time */
            decided_at: string | null;
            /** @description The person who approved or rejected it. */
            decided_by: string | null;
            reason: string | null;
            /** Format: date-time */
            used_at: string | null;
            /** @description The execution that used it. */
            execution_id: string | null;
        };
        ApprovalPage: {
            items: components["schemas"]["Approval"][];
            next_cursor: string | null;
        };
        ApprovalDecision: {
            /** @description Optional to approve; at least 8 characters to reject. No control characters. */
            reason?: string;
        };
        PolicyListPage: {
            items: components["schemas"]["PolicyListItem"][];
            next_cursor: string | null;
        };
        PolicyVersionPage: {
            items: components["schemas"]["PolicyVersion"][];
            next_cursor: string | null;
        };
        ProfilePage: {
            items: components["schemas"]["Profile"][];
            next_cursor: string | null;
        };
        /**
         * @description `approval` (D153): the request needs a person's approval; a pending request was made (or one with the same binding reused) and nothing ran (exit 125).
         * @enum {string}
         */
        Decision: "allow" | "deny" | "refused" | "limited" | "approval";
        /**
         * @description Which check decided, in pipeline order: `gateway` (the caller, tenant, profile, or the
         *     connection and its pin; also a write in a core in a container, exit 123), `grammar`,
         *     `write_class` (D146: a write of a pack whose writes are off, config.yaml
         *     `writes.enabled`), `read_only` (an `execute` or `deploy` command), `command_setting` (not
         *     enabled for the tenant, or changed since reviewed), `policy` (a rule layer denied, or an
         *     argument constraint of a matching rule; an allow also has source `policy`; a write needs
         *     an allow naming it exactly at every layer), `whitelist` (the target, or no target),
         *     `scope` (the scope a scope token carries, or its spent budget; a write under a
         *     scope token, which a scope never covers), `limit` (a rate or concurrency limit),
         *     `approval` (D153: a write that needs a person's approval and has no approved request
         *     with its binding, decision `approval`; or a person with 20 requests pending, decision
         *     `limited`).
         * @enum {string}
         */
        DecisionSource: "grammar" | "write_class" | "read_only" | "command_setting" | "policy" | "whitelist" | "scope" | "limit" | "approval" | "gateway";
        /** @enum {string} */
        ExecutionStatus: "ok" | "backend_error" | "timeout" | "output_limit" | "not_run" | "canceled";
        /**
         * @description A row of the `execution` table. `arguments` is the rebuilt backend argument list after
         *     redaction, so a refused request has none. `policy_version_id`, `rule_id` and
         *     `whitelist_entry_id` are row ids of `policy_version`, `rule` and `whitelist_entry` (of the
         *     tenant's or the platform's policy): on an allow, the allow rule of the last layer (the
         *     profile's, else the tenant's), its version, and the matching whitelist entry; on a policy
         *     denial, the version of the layer that denied and its deny rule (null when no rule
         *     allowed); on a whitelist denial, the version whose whitelist denied and no rule. A
         *     request the whitelists let through and a later step denied (the scope, an argument
         *     constraint, a rate limit) keeps the entries that let its targets through, as does a
         *     `limited` one.
         */
        Execution: {
            id: components["schemas"]["Id"];
            tenant_id: components["schemas"]["Id"];
            person_id: string | null;
            session_id: string | null;
            scope_id: string | null;
            trace_id: string;
            /** @description Null when the first word named no pack. */
            pack_id: string | null;
            /** @description Null when the command was not in the grammar. */
            command_path: string | null;
            connection_id: string | null;
            environment_id: string | null;
            /** @description The environment environment_id names, resolved from every environment: a retired one keeps its label, with status retired (D83). Null for none. */
            environment?: components["schemas"]["EnvironmentRef"] | null;
            backend_version_id: string | null;
            grammar_id: string | null;
            unverified_version: boolean;
            target_kind: components["schemas"]["TargetKind"] | null;
            target: string | null;
            /** @enum {string|null} */
            operation: "read" | "write" | "execute" | "deploy" | null;
            /** @enum {string|null} */
            risk: "low" | "medium" | "high" | "critical" | null;
            arguments: string[];
            request_hash: string | null;
            decision: components["schemas"]["Decision"];
            decision_source: components["schemas"]["DecisionSource"];
            policy_version_id: string | null;
            rule_id: string | null;
            /** @description The whitelist entry that let the target through, kept when a later step (the scope, an argument constraint, a rate limit) then refused the request; null when policy or the whitelist denied it, or the command has no target. */
            whitelist_entry_id: string | null;
            decision_reason: string;
            status: components["schemas"]["ExecutionStatus"];
            /** @description The exit code `tg` returned to the agent: the backend's own, or one of the gateway's codes (120 and up) when it did not run. */
            exit_code: number;
            started_at: components["schemas"]["Time"];
            gateway_ms: number;
            /** @description 0 when the backend did not run. */
            backend_ms: number;
            result_bytes: number;
            truncated: boolean;
            /** @description True when no backend ran for this request: its output came from the read cache, or from a run shared with identical requests in flight. The request was still checked, counted and logged. */
            cache_hit: boolean;
            error: string | null;
            /** @description The limits the request ran under, when a rule made them tighter than the pack's. */
            effective_limits: components["schemas"]["EffectiveLimits"] | null;
            /** @description Targets (D56): the secondary kind the command acts in inside its target (`project`, `space`); null for a command with none, and on rows from before secondary targets. */
            secondary_target_kind: string | null;
            /** @description The project or space the command named; null when it named none (a JQL or CQL query, an issue number, content by id). */
            secondary_target: string | null;
            /** @description The whitelist entry that let the secondary target through (the last whitelist, profile else tenant, that lists that kind for the site); kept when a later step (the scope, an argument constraint, a rate limit) then refused the request, like `whitelist_entry_id`; null when policy or the whitelist denied it, or when no whitelist lists that kind for the site. */
            secondary_whitelist_entry_id: string | null;
            /**
             * @description D146: what a write made, from the pack's result template (`result.ref`); set only when the write exited 0 and its standard output was exactly the one https URL its `result.stdout_url` expects (the connection's host, the command's own values, a numeric id). Null otherwise, and for every read.
             * @example group/project!42
             */
            result_ref: string | null;
            /** @description D146: the address of what a write made: the URL it printed, under the same terms as `result_ref`. */
            result_url: string | null;
            /** @description D149: the content values a write sent (a flag marked content, such as an MR description), one element each; their text is never kept: `arguments` holds `[content: N bytes]` in its place. Null when there are none. */
            content: components["schemas"]["ContentValue"][] | null;
            /**
             * @description D153: the approval request this run used (approved to used, one run); null when the run needed none, and for a request that was not run (a pending one's id is in `decision_reason`).
             * @example ap_01JFQ7Z3K4M5N6P7Q8R9S0T1V2
             */
            approval_id: string | null;
            /** @description D153: the request gave a flag its pack marks `side_effect_free` (a dry run), which needs no approval. */
            dry_run: boolean;
        };
        ContentValue: {
            /** @example --description */
            flag: string;
            /** @description The value's length in bytes of UTF-8 */
            bytes: number;
            /**
             * @description SHA-256 of the value as the backend received it, `sha256:` and hex. The OpenTelemetry export ships an HMAC of it, never the digest itself (D106).
             * @example sha256:9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08
             */
            sha256: string;
            /** @description D153: present (true) for a file rather than a content value: `arguments` holds `[file: N bytes]` (or `[file: output]`) in its place. */
            file?: boolean;
            /** @description D153, a file: its path inside the client's root (the working folder or the temp folder's tg-files), with forward slashes, for display. */
            name?: string;
            /**
             * @description D153, a file: `in`, a file the client sent; `out`, one the backend wrote, whose `bytes` and `sha256` are what the core returned (0 and empty when nothing came back).
             * @enum {string}
             */
            direction?: "in" | "out";
        };
        ExecutionDetail: components["schemas"]["Execution"] & {
            rule: components["schemas"]["Rule"] | null;
            whitelist_entry: components["schemas"]["WhitelistEntry"] | null;
            /** @description The entry `secondary_whitelist_entry_id` names, on the same terms as `whitelist_entry`. */
            secondary_whitelist_entry: components["schemas"]["WhitelistEntry"] | null;
            person: components["schemas"]["Person"] | null;
            connection: components["schemas"]["Connection"] | null;
            policy_version_number: number | null;
        };
        VolumeBucket: {
            hour: components["schemas"]["Time"];
            allow: number;
            deny: number;
            refused: number;
            limited: number;
        };
        DashboardSummary: {
            generated_at: components["schemas"]["Time"];
            command_counts: {
                discovered: number;
                enabled: number;
                awaiting_review: number;
            };
            /** @description The tenant's active connections by `last_health_status`; the keys are the values of `HealthStatus`. */
            connection_health: {
                healthy: number;
                degraded: number;
                failing: number;
                not_checked: number;
            };
            volume_24h: components["schemas"]["VolumeBucket"][];
            gateway_ms: {
                p50: number;
                p95: number;
                /** @example 50 */
                budget_ms: number;
                /** @description How many executions the percentiles are over. */
                samples: number;
            };
        };
        TenantPage: {
            items: components["schemas"]["Tenant"][];
            next_cursor: string | null;
        };
        MemberPage: {
            items: components["schemas"]["Member"][];
            next_cursor: string | null;
        };
        ConnectionPage: {
            items: components["schemas"]["Connection"][];
            next_cursor: string | null;
        };
        AuditPage: {
            items: components["schemas"]["AuditEvent"][];
            next_cursor: string | null;
        };
        /** @description One row of the hash-chained audit log. `before` and `after` are redacted copies of the object. */
        AuditEvent: {
            seq: number;
            id: components["schemas"]["Id"];
            /** @description Null for a platform-level event. */
            tenant_id: string | null;
            actor_person_id: string | null;
            /** @description The actor by name, also one who is not a current member; null when there is none. */
            actor: components["schemas"]["PersonName"] | null;
            /**
             * @example tenant.create
             * @example person.create
             * @example person.default_tenant.set
             * @example person.default_profile.set
             * @example membership.create
             * @example membership.end
             * @example membership.role.set
             * @example environment.create
             * @example credential_ref.create
             * @example connection.create
             * @example connection.update
             * @example connection.disable
             * @example connection.import
             * @example command.review
             * @example command.enable
             * @example command.disable
             * @example policy.create
             * @example policy.version.create
             * @example policy.rollback
             * @example policy.import
             * @example policy.bundle.import
             * @example profile.create
             * @example profile.disable
             * @example tools.sync
             */
            action: string;
            object_kind: string;
            object_id: string;
            /** @description The object before the change */
            before: unknown;
            /** @description The object after the change */
            after: unknown;
            reason: string;
            at: components["schemas"]["Time"];
            prev_hash: string;
            hash: string;
        };
        ToolsSyncRequest: {
            /** @description Required, at least 8 characters, unless dry_run is true. Kept in the tools.sync audit event. */
            reason?: string;
            /**
             * @description Report the state of every entry and change nothing (no download, no write, no audit event).
             * @default false
             */
            dry_run?: boolean;
        };
        ToolsSyncResult: {
            /** @description The lock file's path as the core read it. */
            lock_file: string;
            /** @description The SHA-256 of the lock file's content */
            lock_sha256: string;
            /**
             * @description This machine's platform; only its entries are installed. The platforms a lock file may name; on any other the route answers 409 platform_not_supported.
             * @enum {string}
             */
            platform: "windows-amd64" | "linux-amd64";
            dry_run: boolean;
            /** @description Every lock entry, in the file's order. */
            entries: components["schemas"]["ToolEntry"][];
            /** @description Store versions the lock file no longer lists; their folders stay. A sync lists the versions it retired. A dry run lists every retired store version: those retired earlier, at a sync or when the core started, and, with pending true, those the next sync will retire. */
            retired: components["schemas"]["RetiredTool"][];
        };
        ToolEntry: {
            pack: string;
            /** @example 1.9.1 */
            version: string;
            /** @enum {string} */
            platform: "windows-amd64" | "linux-amd64";
            /** @description The https URL the archive is downloaded from. */
            url: string;
            /** @description The archive's SHA-256 from the lock file */
            sha256: string;
            /** @enum {string} */
            unpack: "zip" | "tar.gz" | "file";
            /** @description The file the version starts */
            executable: string;
            /**
             * @description The backend version's status, or other_platform for an entry this machine does not install.
             * @enum {string}
             */
            state: "declared" | "installed" | "failed" | "other_platform";
            /**
             * @description What this call did to the entry; always none for a dry run.
             * @enum {string}
             */
            action: "none" | "installed" | "failed";
            /** @description Why the version is failed. */
            reason: string | null;
            /** @description The backend_version row; null for another platform. */
            backend_version_id: string | null;
            /** @description For an installed CLI the executable, for an MCP server its folder; null otherwise. */
            install_path: string | null;
        };
        ExportStatus: {
            /** @description `config.yaml` has `export.otlp`. */
            configured: boolean;
            /** @description The URL records are sent to; null when not configured. Never holds a user name or password (refused by config). */
            endpoint: string | null;
            /** @description The audit chain first, then each tenant's executions by tenant id. A stream export never started for is absent. */
            streams: components["schemas"]["ExportStream"][];
        };
        ExportStream: {
            /** @enum {string} */
            stream: "audit" | "execution";
            /** @description The tenant whose executions this is; null for the audit chain. */
            tenant_id: string | null;
            tenant_name: string | null;
            enabled_at: components["schemas"]["Time"];
            /** @description The last seq shipped, or skipped after a permanent refusal (D108). */
            position: number;
            /** @description Rows after the position */
            waiting: number;
            /**
             * Format: date-time
             * @description When the endpoint last accepted a batch.
             */
            last_success_at: string | null;
            /** @description The last failure, redacted: header values and secret shapes masked. */
            last_error: string | null;
            /** Format: date-time */
            last_error_at: string | null;
            /** @description Batches the endpoint refused for good and that were skipped. The first skip after an accepted batch wrote an export.batch_skipped audit event; later skips of the same episode are only counted. */
            skipped_batches: number;
        };
        RetiredTool: {
            pack: string;
            version: string;
            backend_version_id: components["schemas"]["Id"];
            /** @description True in a dry run for a version the next sync will retire; until then it keeps its earlier status. False for a version already retired, and in a sync's answer. */
            pending: boolean;
        };
        AuditVerifyResult: {
            /** @description Rows read. */
            checked: number;
            /** @description True when the whole chain holds. */
            ok: boolean;
            /** @description Present when not ok; the first row that does not fit */
            break_seq?: number;
            /** @description Present when not ok; what is wrong with that row. */
            problem?: string;
            last_seq: number;
            /** @description Keep it elsewhere so a later check can see rows removed from the end. */
            last_hash: string;
        };
        CatalogCommandPage: {
            items: components["schemas"]["CatalogCommand"][];
            next_cursor: string | null;
        };
        ExecutionPage: {
            items: components["schemas"]["Execution"][];
            next_cursor: string | null;
        };
        IntegrationPage: {
            items: components["schemas"]["Integration"][];
            next_cursor: string | null;
        };
        NamedRef: {
            id: string;
            name: string;
        };
        /** @description The caller of the caller's own reads (D58). */
        Caller: {
            person: components["schemas"]["PersonName"];
            tenant: components["schemas"]["NamedRef"];
            profile: components["schemas"]["NamedRef"] | null;
            session: components["schemas"]["Session"];
            /** @description The scope of a scope token. */
            scope: components["schemas"]["Scope"] | null;
            /** @description The scopes above it, its parent first; empty for a session token or a scope made from a session. */
            scope_chain: components["schemas"]["Id"][];
            limits: {
                /**
                 * Format: date-time
                 * @description The earliest expiry of the session and every scope in the chain.
                 */
                expires_at: string;
                /** @description Calls the token's own scope has left; null for a session token. */
                calls_left: number | null;
                max_calls: number | null;
                /** @description The environment the scope chain holds requests to. */
                environment: components["schemas"]["NamedRef"] | null;
            };
        };
        CallerCatalogItem: {
            /** @description D153: policy grants the command to the caller only with a person's approval of each run (exit 125, `tg approve`). */
            needs_approval: boolean;
            pack_id: string;
            /** @description The pack's command word. */
            command: string;
            /** @example mr list */
            path: string;
            /** @description From the pack's grammar: data, not instructions. */
            summary: string;
            operation: string;
            risk: string;
            /** @description One value carries a whole query, which the gateway does not inspect (D49). */
            free_form: boolean;
            /** @description Always false here; such a command never runs. */
            exposes_credentials: boolean;
            target_kind: string | null;
            /** @description The kind the command acts in inside its target (D56). */
            secondary_target_kind: string | null;
        };
        CallerCatalogPage: {
            items: components["schemas"]["CallerCatalogItem"][];
            next_cursor: string | null;
        };
        /** @description An argument (by name) or a flag (by long form) the caller may give. */
        CallerValue: {
            name: string;
            short: string | null;
            required: boolean;
            repeatable: boolean;
            type: string;
            format: string | null;
            values: string[];
            min: number | null;
            max: number | null;
            max_length: number | null;
            /** @description The target kind the value names. */
            target: string | null;
            free_form: boolean;
        };
        CallerTarget: {
            kind: string;
            required: boolean;
            /** @description Where it comes from, in order: flags (`--repo`), arguments (`<issue>`) and hints (`hint:git_remote`). */
            from: string[];
            has_environments: boolean;
        };
        CallerCommand: components["schemas"]["CallerCatalogItem"] & {
            usage: string;
            needs_local_files: boolean;
            cache_seconds: number;
            arguments: components["schemas"]["CallerValue"][];
            flags: components["schemas"]["CallerValue"][];
            target: components["schemas"]["CallerTarget"] | null;
            secondary_target: components["schemas"]["CallerTarget"] | null;
            limits: {
                timeout_seconds: number;
                max_output_bytes: number;
                concurrency: number;
            };
            /** @description The help text `tg <pack> <command> --help` prints. */
            help: string;
        };
        CallerSimulateRequest: {
            /**
             * @example [
             *       "glab",
             *       "mr",
             *       "list",
             *       "--repo",
             *       "group/project"
             *     ]
             */
            args: string[];
            /** @description As a client would send them: `git_remote`, `git_branch`. */
            hints?: {
                [key: string]: string;
            };
            /** @description As the gateway option `--env`. */
            environment?: string;
            /** @description As `TG_ENV`. */
            environment_var?: string;
        };
        CallerPolicy: {
            layers: {
                /** @enum {string} */
                layer: "tenant" | "profile";
                /** @description The policy version; null when the tenant has no policy, which denies everything. */
                version: {
                    id: string;
                    number: number;
                } | null;
                rules: components["schemas"]["Rule"][];
                whitelist: components["schemas"]["WhitelistEntry"][];
            }[];
            /** @description Layers that also apply but are not listed to the caller. */
            hidden: ("platform" | "profile")[];
            /** @description The token's own scope's target patterns and environment, for a scope token; empty for a session token. The scopes above it may narrow further. */
            scopes: {
                scope_id: string;
                allowed_targets: components["schemas"]["ScopeTarget"][];
                environment_id: string | null;
                /** @description The environment environment_id names, resolved from every environment: a retired one keeps its label, with status retired (D83). Null for none. */
                environment: components["schemas"]["EnvironmentRef"] | null;
            }[];
        };
        /** @description A whitelist pick: a target kind of the pack and a pattern, checked as `POST .../policy/whitelist` checks one (exact, or ending in `/*`, for kind `org` also `*@<domain>`, never a bare `*` for a primary kind; `*` or one key with its `parent_target` for a secondary kind). None is ever preselected (D71). */
        TargetPick: {
            kind: components["schemas"]["TargetKind"];
            /**
             * @example group/project
             * @example group/*
             */
            pattern: string;
            /** @description For a secondary kind only. */
            parent_target?: string;
        };
        /** @description What plan takes, and apply with `via` and a reason. Never a secret. */
        OnboardingInput: {
            pack_id: string;
            /** @description An environment name or id. Required for a pack with environments (`environment_required`); refused for one without (`environment_not_applicable`). */
            environment?: string;
            /**
             * @description The connection's upstream host, as `upstream_url`; needed to create one. A different host than an existing connection's is refused (`host_differs`); onboarding never moves a connection.
             * @example gitlab.example.test
             */
            host?: string;
            /** @description The new connection's name; default `<pack>`, or `<pack>-<environment>`. */
            name?: string;
            /** @description The index of one of `connection.credential.one_of`'s sets (the plan's `choices`). Required for a pack with more than one when it has no reference yet. */
            choice?: number;
            /**
             * @description For a new reference; default the first the plan offers.
             * @enum {string}
             */
            provider?: "os_store" | "env_file" | "volume_store";
            /** @description For `env_file`: the env file's absolute path, inside a folder `credentials.env_file_dirs` lists. */
            file?: string;
            /** @description Names a new reference supplies beyond the required ones: an instance of each pattern of the chosen set (`DEMO_SVC_USERNAME`, `DEMO_SVC_PASSWORD`), or an optional variable. */
            variables?: string[];
            /** @description The default reads to review and enable, each at most once; left out, all of them. */
            reads?: string[];
            targets?: components["schemas"]["TargetPick"][];
        };
        OnboardingApply: components["schemas"]["OnboardingInput"] & {
            /**
             * @description The client.
             * @enum {string}
             */
            via: "cli" | "ui";
            /** @description What the client says: it filled a secret from the person's own CLI login (the host import). Recorded as the client's assertion. */
            host_import_used?: boolean;
            reason: string;
        };
        OnboardingStep: {
            /** @enum {string} */
            id: "credential" | "connection" | "review" | "enable" | "rule" | "whitelist" | "verify";
            /**
             * @description plan: create, exists, not_needed, blocked, needs_input; apply: created, exists, not_needed, needs_input, skipped, blocked, failed.
             * @enum {string}
             */
            state: "create" | "created" | "exists" | "not_needed" | "needs_input" | "skipped" | "blocked" | "failed";
            detail: string;
            /** @description For `failed`, the code the step's admin route would answer; for `blocked`, `needs_platform_admin` or the code that blocks it. */
            error_code: string | null;
        };
        OnboardingVariable: {
            name: string | null;
            /** @description A variable pattern, `prefix<NAME>suffix`. */
            pattern: string | null;
            prompt: string;
            /** @description False for a variable the reference may supply and need not: an optional variable (D126; with none required, the person may give none), a companion of the isolated secret (twg's `TWG_USER`), or a pattern outside a one_of set. */
            required: boolean;
            /** @description The one_of set it belongs to; null when every set needs it. */
            choice: number | null;
        };
        /** @description The host import's executable data (D72): the client starts the pack's own program on the person's machine as the core would in local mode (an argument list, never a shell; `internal/hostexec`), with their confirmation. The core never runs it (B5). */
        OnboardingHostImport: {
            variable: string;
            /** @description Fixed; `<kind>` is the person's answer for a target of that kind. */
            args: string[];
            /** @description The JSON path of the secret in the answer. */
            value: string;
            /** @description Target kind to the JSON path of a non-secret answer. */
            answers: {
                [key: string]: string;
            };
            executable: {
                windows: string;
                linux: string;
                script: {
                    windows: components["schemas"]["HostScript"] | null;
                    linux: components["schemas"]["HostScript"] | null;
                };
                java: {
                    wrapper_dir: string;
                    class_path: string;
                    main_class: string;
                } | null;
            };
            client_only: boolean;
        };
        HostScript: {
            interpreter: string;
            /** @description Relative to the wrapper's folder. */
            path: string;
        };
        OnboardingPlan: {
            pack_id: string;
            /** @enum {string} */
            mode: "local" | "docker";
            environment_id: string | null;
            environment: string | null;
            available: boolean;
            unavailable_reason: string | null;
            /** @description The set-up step that would make the pack available here. */
            setup: string | null;
            /** @description The pack's invented example of the connection's host (`onboarding.host_example`, such as gitlab.example.test), for the host field's placeholder; null when the pack gives none. */
            host_example: string | null;
            help: {
                text: string;
                /** @description An https link with the host filled; open it with no referrer. */
                link: string | null;
                link_needs_host: boolean;
            } | null;
            /** @description The providers offered for a new reference, the default first; empty when none is needed or a reference exists. */
            providers: {
                /** @enum {string} */
                provider: "os_store" | "env_file" | "volume_store";
                default: boolean;
            }[];
            variables: components["schemas"]["OnboardingVariable"][];
            choices: {
                index: number;
                label: string;
                variables: string[];
            }[];
            /** @description The set chosen */
            choice: number | null;
            /** @description The `expiryDays` of the mode's help link, a default for the person's expiry (D72). */
            suggested_expiry_days: number | null;
            host_import: components["schemas"]["OnboardingHostImport"] | null;
            connection_id: string | null;
            steps: components["schemas"]["OnboardingStep"][];
            reads: {
                path: string;
                /** @enum {string} */
                state: "enabled" | "will_enable" | "will_review" | "needs_review" | "unavailable";
                /** @description A free-form read (a query) */
                free_form: boolean;
            }[];
            target_kinds: {
                kind: components["schemas"]["TargetKind"];
                /** @enum {string} */
                level: "primary" | "secondary";
                parent_kind: components["schemas"]["TargetKind"] | null;
                /** @description The connection's host is the target of this kind (twg's site). */
                connection_host: boolean;
                /** @description A read lists its choices (onboarding targets). */
                listable: boolean;
                /** @description The tenant's patterns for the kind in the environment (`<pattern> in <parent>` for a secondary one). */
                whitelist_entries: string[];
            }[];
        };
        OnboardingResult: {
            run_id: components["schemas"]["Id"];
            pack_id: string;
            environment_id: string | null;
            /** @enum {string} */
            outcome: "complete" | "incomplete" | "failed";
            steps: components["schemas"]["OnboardingStep"][];
            credential_ref_id: string | null;
            connection_id: string | null;
            /** @description The policy version the rule and picks were written in; null when nothing new was written. */
            policy_version_number: number | null;
            /** @description The variables to set through the secret route; names only. */
            secrets_needed: string[];
            /**
             * @description What is left, in plain words for the person (set the secrets, ask a platform
             *     administrator, pick targets, check that the connection works); never an API path. An
             *     API client sets each variable of `secrets_needed` with `PUT
             *     /tenants/{tenant_id}/credentials/{credential_ref_id}/secrets/{variable}`, applies again
             *     after a review or with `targets`, then calls `POST .../onboarding/verify`.
             */
            next: string;
        };
        OnboardingRotate: {
            pack_id: string;
            environment?: string;
            /** @description Picks the connection when the environment has several of a pack with a host target (host-target routing). */
            host?: string;
            reason: string;
        };
        OnboardingRotation: {
            pack_id: string;
            environment_id: string | null;
            connection_id: components["schemas"]["Id"];
            credential_ref_id: components["schemas"]["Id"];
            /** @enum {string} */
            provider: "os_store" | "volume_store";
            variables: string[];
            /** Format: date-time */
            rotated_at: string | null;
            /** Format: date-time */
            expires_at: string | null;
            suggested_expiry_days: number | null;
            /**
             * @description What to do, in plain words for the person; never an API path. An API client sets each
             *     of `variables` with `PUT
             *     /tenants/{tenant_id}/credentials/{credential_ref_id}/secrets/{variable}` (with
             *     `expires_at` when the new secret has one), then calls `POST .../onboarding/verify`.
             */
            next: string;
        };
        OnboardingTargetsRequest: {
            pack_id: string;
            environment?: string;
            /** @description Picks the connection when the environment has several of a pack with a host target (host-target routing). */
            host?: string;
            kind: components["schemas"]["TargetKind"];
            /** @description An exact target for the listing read itself (a team for its channels), instead of the connection's host or the first exact whitelist pattern; checked like any request's. */
            target?: string;
        };
        OnboardingVerifyRequest: {
            pack_id: string;
            environment?: string;
            /** @description Picks the connection when the environment has several of a pack with a host target (host-target routing). */
            host?: string;
            /** @description An exact target for the verify read */
            target?: string;
            /** @description Optional. */
            reason?: string;
        };
        /** @description What a run of an onboarding read answers; null when nothing ran. */
        OnboardingRun: {
            execution_id: string | null;
            /** @enum {string|null} */
            decision: "allow" | "deny" | "refused" | "limited" | null;
            decision_source: string | null;
            exit_code: number | null;
            gateway_ms: number | null;
            backend_ms: number | null;
            /** @description The gateway's own messages; never the backend's output. */
            messages: string[];
        };
        OnboardingVerify: components["schemas"]["OnboardingRun"] & {
            pack_id: string;
            environment_id: string | null;
            connection_id: components["schemas"]["Id"];
            /** @enum {string} */
            outcome: "healthy" | "failing" | "configuration_gap" | "limited" | "needs_targets";
            needs_kind: components["schemas"]["TargetKind"] | null;
            /** @description The target the read ran on. */
            target: string | null;
            health: components["schemas"]["HealthStatus"];
        };
        OnboardingTargets: components["schemas"]["OnboardingRun"] & {
            pack_id: string;
            environment_id: string | null;
            connection_id: components["schemas"]["Id"];
            kind: components["schemas"]["TargetKind"];
            /** @enum {string} */
            outcome: "listed" | "configuration_gap" | "limited" | "failed" | "needs_targets";
            needs_kind: components["schemas"]["TargetKind"] | null;
            parent_target: string | null;
            choices: {
                value: string;
                label: string;
            }[];
            truncated: boolean;
            /** @description Items whose value was missing */
            skipped: number;
        };
        OnboardingStatus: {
            pack_id: string;
            environment_id: string | null;
            environment: string | null;
            /** @enum {string} */
            state: "not_started" | "secret_missing" | "needs_review" | "incomplete" | "needs_targets" | "not_verified" | "verify_failed" | "connected";
            /**
             * @description The next step in plain words for the person, naming both front ends (`tg connect
             *     <pack> --env <environment>` and Add connection in the admin UI), with `--rotate` or
             *     Replace secret for an expiring or expired secret; never an API path. An API client
             *     works from `state`: `not_started`, `incomplete` and `needs_targets` call plan and
             *     apply (with `targets`); `secret_missing` sets the reference's secrets with `PUT
             *     .../credentials/{credential_id}/secrets/{variable}`; `needs_review` needs a platform
             *     administrator's apply; `not_verified` and `verify_failed` call verify; an expiring
             *     secret calls rotate.
             */
            next_step: string;
            connection_id: string | null;
            /** @description The connection's upstream host; null with no connection. A pack with a host target may have several items in one environment, one per host (host-target routing). */
            host: string | null;
            credential_ref_id: string | null;
            provider: string | null;
            /** Format: date-time */
            rotated_at: string | null;
            /**
             * Format: date-time
             * @description The person-entered expiry (D72).
             */
            expires_at: string | null;
            /** @enum {string} */
            expiry_state: "none" | "ok" | "expiring" | "expired";
            secret_age_days: number | null;
            /** Format: date-time */
            last_verify_at: string | null;
            last_health_status: components["schemas"]["HealthStatus"] | null;
        };
        OnboardingStatusList: {
            items: components["schemas"]["OnboardingStatus"][];
        };
    };
    responses: {
        /** @description An error. */
        Error: {
            headers: {
                [name: string]: unknown;
            };
            content: {
                "application/json": components["schemas"]["Error"];
            };
        };
        /** @description `unauthenticated`, `session_expired`, `session_revoked`, `scope_unusable` (the scope, or one above it, is revoked or expired). */
        CallerUnusable: {
            headers: {
                [name: string]: unknown;
            };
            content: {
                "application/json": components["schemas"]["Error"];
            };
        };
        /** @description `caller_refused`: the person is suspended or no longer a member, the profile is gone, or a scope token was sent with another tenant or profile. */
        CallerRefused: {
            headers: {
                [name: string]: unknown;
            };
            content: {
                "application/json": components["schemas"]["Error"];
            };
        };
        /** @description `session_mismatch`: the session token is bound to another tenant or profile than the selection headers resolve to. */
        SessionMismatch: {
            headers: {
                [name: string]: unknown;
            };
            content: {
                "application/json": components["schemas"]["Error"];
            };
        };
        /** @description `reason_required`, `missing_field`, `invalid_field` (pack on update), `invalid_name`, `invalid_upstream`, `unknown_pack`, `environment_not_applicable`, `unknown_environment`, `backend_version_required`, `unknown_backend_version`, `backend_version_not_installed`, `invalid_settings`, `invalid_status`, `no_change`; `unknown_credential`, `credential_not_applicable` (a CLI pack with no credential variables takes only `host`; an MCP pack, or a CLI pack that declares credential variables (rd, gcx), only a reference whose variables it takes and that supplies every one it needs; for a pack that takes one of several sets (gcx), exactly one whole set: both, none or part of one is refused), `credential_required`. In docker mode every connection names a `volume_store` or `env_file` reference (`credential_required` without one, `credential_not_applicable` for `host` or `os_store`), but for a pack whose credential variables are all optional (D126), which may name none and gets the `host` reference that holds nothing; the reference supplies the pack's credential variables or, for a CLI pack that declares none, its isolated route's secret variable (and its optional companions, twg's `TWG_USER`) or its login import's secret (sf's `SFDX_AUTH_URL`); a pack a core in a container cannot run (Teams, or a CLI pack with none of these) is `not_in_container`. A removed reference is `credential_removed` (409); one another connection already uses, active or not, is `credential_shared` (409). `ambiguous_backend_version`: the version text names a host and a tool store version that are both installed; give the id. */
        ConnectionInvalid: {
            headers: {
                [name: string]: unknown;
            };
            content: {
                "application/json": components["schemas"]["Error"];
            };
        };
        /** @description `reason_required`, `invalid_effect` (not allow, deny or approval), `invalid_argument_constraints`, `invalid_limits`, `not_on_deny` (constraints or limits on a deny rule), `unknown_pack`, `invalid_command_pattern`, `invalid_version_range`, `environment_not_applicable`, `unknown_environment`, `invalid_subject`, `missing_field`, `unknown_tenant`, `unknown_profile`, `unknown_person`. */
        RuleInvalid: {
            headers: {
                [name: string]: unknown;
            };
            content: {
                "application/json": components["schemas"]["Error"];
            };
        };
        /** @description `reason_required`, `unknown_pack`, `unknown_target_kind`, `invalid_pattern` (also a write entry's pattern that is not one exact target or key where D149 and D153 ask for one, such as a tenant's `*` for a project or page), `invalid_parent_target` (a secondary kind with no parent or one the grammar refuses, or a primary kind with one), `invalid_access` (an access other than `read` or `write`), `environment_not_applicable`, `unknown_environment`, `invalid_subject`, `missing_field`, `unknown_tenant`, `unknown_profile`. */
        WhitelistInvalid: {
            headers: {
                [name: string]: unknown;
            };
            content: {
                "application/json": components["schemas"]["Error"];
            };
        };
    };
    parameters: {
        TenantId: string;
        /** @description Opaque cursor from a previous page's `next_cursor`. Omit for the first page. */
        Cursor: string;
        Limit: number;
        ConnectionId: string;
        /** @description A policy version's number (1, 2, 3). */
        VersionNumber: number;
        RuleId: string;
        EntryId: string;
        /** @description The environment's id (ten characters of [a-z0-9]), never its label. */
        EnvironmentId: string;
        ProfileId: string;
        ScopeId: string;
        /** @description The tenant to run in, by id or name. What `TG_TENANT` sets in the client. */
        TenantHeader: string;
        /** @description The profile, by id or name: what `TG_PROFILE` sets in the client (D58). On the caller's own reads, this header and `X-TG-Tenant` may only repeat what the token's session is bound to: a session token bound elsewhere gets `409 session_mismatch` (the client gets a new session and asks again), a scope token `403 caller_refused`. */
        ProfileHeader: string;
        /** @description An environment name or id, read as `TG_ENV` is (a pack without environments ignores it); without it, the scope's environment, or none. An environment the tenant does not have is `422 unknown_environment`. */
        CallerEnvironment: string;
    };
    requestBodies: never;
    headers: never;
    pathItems: never;
}
export type $defs = Record<string, never>;
export interface operations {
    exchangeSignInCode: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["SignInExchange"];
            };
        };
        responses: {
            /** @description The session token, shown this once. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["SignInSession"];
                };
            };
            /** @description `token_not_accepted`, `invalid_body`. */
            400: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `invalid_code`: unknown, used or expired. */
            401: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `too_many_attempts`. */
            429: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    getMe: {
        parameters: {
            query?: never;
            header?: {
                /** @description The tenant to run in, by id or name. What `TG_TENANT` sets in the client. */
                "X-TG-Tenant"?: components["parameters"]["TenantHeader"];
            };
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The caller. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Me"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    setDefaultTenant: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["DefaultTenantChange"];
            };
        };
        responses: {
            /** @description The tenant now chosen. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Tenant"];
                };
            };
            /** @description `tenant_not_found`: no such tenant, or the caller is not a member. */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    listTenants: {
        parameters: {
            query?: {
                /** @description Opaque cursor from a previous page's `next_cursor`. Omit for the first page. */
                cursor?: components["parameters"]["Cursor"];
                limit?: components["parameters"]["Limit"];
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description A page of tenants. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["TenantPage"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    createTenant: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["TenantCreate"];
            };
        };
        responses: {
            /** @description The new tenant. */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Tenant"];
                };
            };
            /** @description `name_taken`. */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `reason_required`, `invalid_kind`, `invalid_name`. */
            422: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    getTenant: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The tenant. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Tenant"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    listPeople: {
        parameters: {
            query?: {
                /** @description Opaque cursor from a previous page's `next_cursor`. Omit for the first page. */
                cursor?: components["parameters"]["Cursor"];
                limit?: components["parameters"]["Limit"];
            };
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description A page of members. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["MemberPage"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    addMember: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["MemberAdd"];
            };
        };
        responses: {
            /** @description The new member. */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Member"];
                };
            };
            /** @description `already_member`. */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `reason_required`, `invalid_role`, `invalid_external_id`, `invalid_display_name`, `display_name_required` (the person is new). */
            422: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    removeMember: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
                person_id: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["ReasonOnly"];
            };
        };
        responses: {
            /** @description The membership as ended. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Member"];
                };
            };
            /** @description `member_not_found`. */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `last_admin`. */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    setMemberRole: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
                person_id: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["MemberRoleChange"];
            };
        };
        responses: {
            /** @description The member with the new role. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Member"];
                };
            };
            /** @description `member_not_found`. */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `last_admin`. */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `reason_required`, `invalid_role`, `no_change` (the member already has that role). */
            422: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    listCredentials: {
        parameters: {
            query?: {
                /** @description Opaque cursor from a previous page's `next_cursor`. Omit for the first page. */
                cursor?: components["parameters"]["Cursor"];
                limit?: components["parameters"]["Limit"];
            };
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description A page of credential references. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["CredentialPage"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    createCredential: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["CredentialCreate"];
            };
        };
        responses: {
            /** @description The new reference. */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["CredentialRef"];
                };
            };
            /** @description `reason_required`, `invalid_provider`, `missing_field`, `invalid_field`, `invalid_file` (not a local absolute path, not inside an allowed folder, or not a readable regular file), `invalid_variables`. */
            422: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    setCredentialSecret: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
                credential_id: string;
                variable: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["CredentialSecret"];
            };
        };
        responses: {
            /** @description The reference, with the new `rotated_at`. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["CredentialRef"];
                };
            };
            /** @description `credential_not_found`. */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `credential_removed`, `provider_has_no_store` (not an `os_store` or `volume_store` reference), `provider_not_available` (an `os_store` reference in docker mode, or a `volume_store` one in local mode). */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `reason_required`, `invalid_secret` (empty, longer than 8192 bytes, not UTF-8, or a control character), `unknown_variable`, `invalid_expiry` (`expires_at` is not a date, not after today, or too far ahead). */
            422: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `store_failed`: the credential store refused it, after the record was committed (`credential_ref.secret.set_failed`). */
            502: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `store_unavailable`: this core has no credential store. */
            503: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    removeCredential: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
                credential_id: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["ReasonOnly"];
            };
        };
        responses: {
            /** @description The removed reference. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["CredentialRef"];
                };
            };
            /** @description `credential_not_found`. */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `credential_removed`, `credential_in_use`. */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `store_failed`: the reference is removed, and the credential store kept the entries the message names. */
            502: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `store_unavailable`: this core has no credential store. */
            503: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    getDashboard: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The summary. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["DashboardSummary"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    listCommands: {
        parameters: {
            query?: {
                pack_id?: string;
                review_state?: "new" | "changed" | "reviewed" | "removed";
                /** @description Opaque cursor from a previous page's `next_cursor`. Omit for the first page. */
                cursor?: components["parameters"]["Cursor"];
                limit?: components["parameters"]["Limit"];
            };
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description A page of catalog commands. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["CatalogCommandPage"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    setCommandEnabled: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
                pack_id: string;
                /** @description The command path, URL-encoded (`mr%20list`). */
                command_path: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["CommandSettingChange"];
            };
        };
        responses: {
            /** @description The setting as stored. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["CommandSetting"];
                };
            };
            409: components["responses"]["Error"];
            422: components["responses"]["Error"];
            default: components["responses"]["Error"];
        };
    };
    markCommandReviewed: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                command_id: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": {
                    /** @description Optional (D54): the change is routine, and its audit event records who changed what and when without a note. Kept in the audit event when given; a missing or blank reason is recorded as empty. Trimmed; no control characters. */
                    reason?: string;
                };
            };
        };
        responses: {
            /** @description The command after the change. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Command"];
                };
            };
            409: components["responses"]["Error"];
            default: components["responses"]["Error"];
        };
    };
    listExecutions: {
        parameters: {
            query?: {
                started_after?: string;
                started_before?: string;
                pack_id?: string;
                command_path?: string;
                decision?: components["schemas"]["Decision"];
                status?: components["schemas"]["ExecutionStatus"];
                person_id?: string;
                /** @description Case-insensitive substring match on the target or the secondary target (a Jira project or Confluence space, D56). */
                target?: string;
                /** @description Opaque cursor from a previous page's `next_cursor`. Omit for the first page. */
                cursor?: components["parameters"]["Cursor"];
                limit?: components["parameters"]["Limit"];
            };
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description A page of executions. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ExecutionPage"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    getExecution: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
                execution_id: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The execution. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ExecutionDetail"];
                };
            };
            /** @description `execution_not_found`. */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    listIntegrations: {
        parameters: {
            query?: {
                /** @description Opaque cursor from a previous page's `next_cursor`. Omit for the first page. */
                cursor?: components["parameters"]["Cursor"];
                limit?: components["parameters"]["Limit"];
            };
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description A page of integrations. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["IntegrationPage"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    listConnections: {
        parameters: {
            query?: {
                /** @description Opaque cursor from a previous page's `next_cursor`. Omit for the first page. */
                cursor?: components["parameters"]["Cursor"];
                limit?: components["parameters"]["Limit"];
            };
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description A page of connections. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ConnectionPage"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    createConnection: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["ConnectionCreate"];
            };
        };
        responses: {
            /** @description The new connection. */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Connection"];
                };
            };
            /** @description `name_taken`, `connection_exists` (an active one for that pack and environment, or, for a pack with a host target, on that host in that environment). */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            422: components["responses"]["ConnectionInvalid"];
            default: components["responses"]["Error"];
        };
    };
    getConnection: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
                connection_id: components["parameters"]["ConnectionId"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The connection. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Connection"];
                };
            };
            /** @description `connection_not_found`. */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    updateConnection: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
                connection_id: components["parameters"]["ConnectionId"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["ConnectionUpdate"];
            };
        };
        responses: {
            /** @description The connection after the change. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Connection"];
                };
            };
            /** @description `connection_not_found`. */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `name_taken`, `connection_exists`. */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            422: components["responses"]["ConnectionInvalid"];
            default: components["responses"]["Error"];
        };
    };
    disableConnection: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
                connection_id: components["parameters"]["ConnectionId"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["ReasonOnly"];
            };
        };
        responses: {
            /** @description The connection, now disabled. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Connection"];
                };
            };
            /** @description `connection_not_found`. */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `already_disabled`. */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    listTenantAudit: {
        parameters: {
            query?: {
                /** @description Opaque cursor from a previous page's `next_cursor`. Omit for the first page. */
                cursor?: components["parameters"]["Cursor"];
                limit?: components["parameters"]["Limit"];
            };
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description A page of audit events. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["AuditPage"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    listAllAudit: {
        parameters: {
            query?: {
                /** @description Opaque cursor from a previous page's `next_cursor`. Omit for the first page. */
                cursor?: components["parameters"]["Cursor"];
                limit?: components["parameters"]["Limit"];
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description A page of audit events. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["AuditPage"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    verifyAudit: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The result. A broken chain is still 200, with `ok` false. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["AuditVerifyResult"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    setDefaultProfile: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["DefaultProfileChange"];
            };
        };
        responses: {
            /** @description The profile now stored, or null. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        default_profile: components["schemas"]["Profile"] | null;
                    };
                };
            };
            /** @description `profile_not_found`: no such profile available in the default tenant. */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `profile_disabled`, or `no_default_tenant` (choose a tenant first). */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    listPolicies: {
        parameters: {
            query?: {
                /** @description Opaque cursor from a previous page's `next_cursor`. Omit for the first page. */
                cursor?: components["parameters"]["Cursor"];
                limit?: components["parameters"]["Limit"];
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description A page of policies. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["PolicyListPage"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    getPlatformPolicy: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The current version. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["PolicyDetail"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    listPlatformPolicyVersions: {
        parameters: {
            query?: {
                /** @description Opaque cursor from a previous page's `next_cursor`. Omit for the first page. */
                cursor?: components["parameters"]["Cursor"];
                limit?: components["parameters"]["Limit"];
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description A page of versions. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["PolicyVersionPage"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    getPlatformPolicyVersion: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description A policy version's number (1, 2, 3). */
                number: components["parameters"]["VersionNumber"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The version. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["PolicyDetail"];
                };
            };
            /** @description `version_not_found`. */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    addPlatformRule: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["RuleCreate"];
            };
        };
        responses: {
            /** @description The new current version. */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["PolicyDetail"];
                };
            };
            /** @description `duplicate_rule`. */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            422: components["responses"]["RuleInvalid"];
            default: components["responses"]["Error"];
        };
    };
    removePlatformRule: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                rule_id: components["parameters"]["RuleId"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["ReasonOnly"];
            };
        };
        responses: {
            /** @description The new current version. */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["PolicyDetail"];
                };
            };
            /** @description `rule_not_found`: no such rule in the current version. */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    addPlatformWhitelistEntry: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["WhitelistEntryCreate"];
            };
        };
        responses: {
            /** @description The new current version. */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["PolicyDetail"];
                };
            };
            /** @description `duplicate_entry`. */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            422: components["responses"]["WhitelistInvalid"];
            default: components["responses"]["Error"];
        };
    };
    removePlatformWhitelistEntry: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                entry_id: components["parameters"]["EntryId"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["ReasonOnly"];
            };
        };
        responses: {
            /** @description The new current version. */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["PolicyDetail"];
                };
            };
            /** @description `entry_not_found`. */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    rollbackPlatformPolicy: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["PolicyRollback"];
            };
        };
        responses: {
            /** @description The version now current. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["PolicyDetail"];
                };
            };
            /** @description `version_not_found`. */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `already_current`; `environment_retired`: the version's rules or whitelist entries name a retired environment (named by label and id), and a retired environment is never used again (D83). */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    listPlatformProfiles: {
        parameters: {
            query?: {
                /** @description Opaque cursor from a previous page's `next_cursor`. Omit for the first page. */
                cursor?: components["parameters"]["Cursor"];
                limit?: components["parameters"]["Limit"];
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description A page of profiles. `rules` and `whitelist` are not filled in a list. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ProfilePage"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    createPlatformProfile: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["ProfileCreate"];
            };
        };
        responses: {
            /** @description The profile. */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Profile"];
                };
            };
            /** @description `name_taken`: a platform profile has that name, or a tenant profile does (a platform profile may not take a name any tenant uses). */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `reason_required`, `invalid_name`, `invalid_description`. */
            422: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    getPlatformProfile: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                profile_id: components["parameters"]["ProfileId"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The profile. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Profile"];
                };
            };
            /** @description `profile_not_found`. */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    disablePlatformProfile: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                profile_id: components["parameters"]["ProfileId"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["ReasonOnly"];
            };
        };
        responses: {
            /** @description The profile. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Profile"];
                };
            };
            /** @description `profile_not_found`. */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `already_disabled`. */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    getTenantPolicy: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The current version. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["PolicyDetail"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    listTenantPolicyVersions: {
        parameters: {
            query?: {
                /** @description Opaque cursor from a previous page's `next_cursor`. Omit for the first page. */
                cursor?: components["parameters"]["Cursor"];
                limit?: components["parameters"]["Limit"];
            };
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description A page of versions. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["PolicyVersionPage"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    getTenantPolicyVersion: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
                /** @description A policy version's number (1, 2, 3). */
                number: components["parameters"]["VersionNumber"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The version. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["PolicyDetail"];
                };
            };
            /** @description `version_not_found`. */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    addTenantRule: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["RuleCreate"];
            };
        };
        responses: {
            /** @description The new current version. */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["PolicyDetail"];
                };
            };
            /** @description `duplicate_rule`. */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            422: components["responses"]["RuleInvalid"];
            default: components["responses"]["Error"];
        };
    };
    removeTenantRule: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
                rule_id: components["parameters"]["RuleId"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["ReasonOnly"];
            };
        };
        responses: {
            /** @description The new current version. */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["PolicyDetail"];
                };
            };
            /** @description `rule_not_found`: no such rule in the tenant's current version. */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    addTenantWhitelistEntry: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["WhitelistEntryCreate"];
            };
        };
        responses: {
            /** @description The new current version. */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["PolicyDetail"];
                };
            };
            /** @description `duplicate_entry`. */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            422: components["responses"]["WhitelistInvalid"];
            default: components["responses"]["Error"];
        };
    };
    removeTenantWhitelistEntry: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
                entry_id: components["parameters"]["EntryId"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["ReasonOnly"];
            };
        };
        responses: {
            /** @description The new current version. */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["PolicyDetail"];
                };
            };
            /** @description `entry_not_found`. */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    rollbackTenantPolicy: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["PolicyRollback"];
            };
        };
        responses: {
            /** @description The version now current. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["PolicyDetail"];
                };
            };
            /** @description `version_not_found`. */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `already_current`; `environment_retired`: the version's rules or whitelist entries name a retired environment (named by label and id), and a retired environment is never used again (D83). */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    exportTenantPolicyBundle: {
        parameters: {
            query?: {
                /** @description The bundle's name, 1 to 64 lower-case letters, digits, dots, dashes and underscores; default the tenant's name in lower case with its spaces as dashes. */
                name?: string;
                /** @description The bundle's note, one line of at most 500 characters; default none. */
                note?: string;
            };
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The bundle. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["BundleExport"];
                };
            };
            /** @description `version_not_found`. */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `environment_retired`: the current version still names a retired environment (named by label and id), which a bundle never carries. An export lists every active environment, never a retired one. */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `invalid_bundle`. */
            422: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    planTenantPolicyBundleImport: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["BundlePlanInput"];
            };
        };
        responses: {
            /** @description The plan. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["BundlePlan"];
                };
            };
            /** @description `sha256_mismatch`, `name_taken`, `duplicate_rule`, `duplicate_entry`, `environment_retired`, `label_taken`. */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `invalid_bundle`, `missing_field`, and the codes of `RuleInvalid` and `WhitelistInvalid`. */
            422: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    importTenantPolicyBundle: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["BundleImportInput"];
            };
        };
        responses: {
            /** @description What was done, and the new current version. */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["BundleImport"];
                };
            };
            /** @description `platform_admin_required`: the import would create an environment, and the caller is not a platform administrator. */
            403: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `version_conflict` (the tenant's policy version is not the plan's `base_version`), `sha256_mismatch`, `name_taken`, `duplicate_rule`, `duplicate_entry`, `environment_retired`, `label_taken`. */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `reason_required`, `invalid_bundle`, `missing_field` (no `bundle`, `sha256` or `expect_version`; `local` without `local_sha256` or the reverse), and the codes of `RuleInvalid` and `WhitelistInvalid`. */
            422: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    listTenantProfiles: {
        parameters: {
            query?: {
                /** @description Opaque cursor from a previous page's `next_cursor`. Omit for the first page. */
                cursor?: components["parameters"]["Cursor"];
                limit?: components["parameters"]["Limit"];
            };
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description A page of profiles. `rules` and `whitelist` are not filled in a list. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ProfilePage"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    createTenantProfile: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["ProfileCreate"];
            };
        };
        responses: {
            /** @description The profile. */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Profile"];
                };
            };
            /** @description `name_taken`: the tenant has a profile with that name, or a platform profile does (a tenant profile would otherwise replace it for the tenant's members, since names resolve among the tenant's own first). */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `reason_required`, `invalid_name`, `invalid_description`. */
            422: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    getTenantProfile: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
                profile_id: components["parameters"]["ProfileId"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The profile. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Profile"];
                };
            };
            /** @description `profile_not_found`. */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    disableTenantProfile: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
                profile_id: components["parameters"]["ProfileId"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["ReasonOnly"];
            };
        };
        responses: {
            /** @description The profile. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Profile"];
                };
            };
            /** @description `profile_not_found` (a platform profile is not the tenant's to disable). */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `already_disabled`. */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    testPolicy: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["SimulateRequest"];
            };
        };
        responses: {
            /** @description The decision. A denial is still 200. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["SimulateResult"];
                };
            };
            /** @description `missing_field`: no command line. */
            422: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    listScopes: {
        parameters: {
            query?: {
                /** @description Opaque cursor from a previous page's `next_cursor`. Omit for the first page. */
                cursor?: components["parameters"]["Cursor"];
                limit?: components["parameters"]["Limit"];
            };
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description A page of scopes. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ScopePage"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    createScope: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["ScopeCreate"];
            };
        };
        responses: {
            /** @description The scope and its token. */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ScopeCreated"];
                };
            };
            /** @description `wider_than_parent`, `scope_forbidden`, `forbidden`. */
            403: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `scope_tenant`, `parent_unusable` (the parent session or scope expired or was revoked). */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `missing_field`, `too_many`, `unknown_pack`, `invalid_command_pattern`, `no_command` (a pattern that covers no command), `unknown_target_kind`, `invalid_pattern`, `invalid_parent_target` (a secondary pattern with no parent, or whose parent the scope does not also list; a primary pattern with one), `duplicate`, `unknown_environment`, `invalid_ttl`, `invalid_max_calls`, `too_deep`. */
            422: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    getScope: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
                scope_id: components["parameters"]["ScopeId"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The scope. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Scope"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    revokeScope: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
                scope_id: components["parameters"]["ScopeId"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["ReasonOptional"];
            };
        };
        responses: {
            /** @description What was revoked. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        scope_id: components["schemas"]["Id"];
                        revoked: components["schemas"]["Id"][];
                    };
                };
            };
            default: components["responses"]["Error"];
        };
    };
    revokeSession: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
                session_id: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["ReasonOptional"];
            };
        };
        responses: {
            /** @description What was revoked. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        session_id: components["schemas"]["Id"];
                        revoked_scopes: components["schemas"]["Id"][] | null;
                    };
                };
            };
            /** @description `session_not_found`: no such session, or another person's and the caller is not an administrator of the tenant. */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    getCaller: {
        parameters: {
            query?: never;
            header?: {
                /** @description The tenant to run in, by id or name. What `TG_TENANT` sets in the client. */
                "X-TG-Tenant"?: components["parameters"]["TenantHeader"];
                /** @description The profile, by id or name: what `TG_PROFILE` sets in the client (D58). On the caller's own reads, this header and `X-TG-Tenant` may only repeat what the token's session is bound to: a session token bound elsewhere gets `409 session_mismatch` (the client gets a new session and asks again), a scope token `403 caller_refused`. */
                "X-TG-Profile"?: components["parameters"]["ProfileHeader"];
            };
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The caller. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Caller"];
                };
            };
            401: components["responses"]["CallerUnusable"];
            403: components["responses"]["CallerRefused"];
            409: components["responses"]["SessionMismatch"];
            default: components["responses"]["Error"];
        };
    };
    searchCallerCatalog: {
        parameters: {
            query?: {
                q?: string;
                pack_id?: string;
                /** @description An environment name or id, read as `TG_ENV` is (a pack without environments ignores it); without it, the scope's environment, or none. An environment the tenant does not have is `422 unknown_environment`. */
                environment?: components["parameters"]["CallerEnvironment"];
                /** @description Opaque cursor from a previous page's `next_cursor`. Omit for the first page. */
                cursor?: components["parameters"]["Cursor"];
                limit?: components["parameters"]["Limit"];
            };
            header?: {
                /** @description The tenant to run in, by id or name. What `TG_TENANT` sets in the client. */
                "X-TG-Tenant"?: components["parameters"]["TenantHeader"];
                /** @description The profile, by id or name: what `TG_PROFILE` sets in the client (D58). On the caller's own reads, this header and `X-TG-Tenant` may only repeat what the token's session is bound to: a session token bound elsewhere gets `409 session_mismatch` (the client gets a new session and asks again), a scope token `403 caller_refused`. */
                "X-TG-Profile"?: components["parameters"]["ProfileHeader"];
            };
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description A page of commands. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["CallerCatalogPage"];
                };
            };
            /** @description `invalid_parameter` (an unknown or repeated parameter, `q` too long), `invalid_cursor`. */
            400: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            401: components["responses"]["CallerUnusable"];
            403: components["responses"]["CallerRefused"];
            /** @description `pack_not_found`. */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            409: components["responses"]["SessionMismatch"];
            /** @description `unknown_environment`. */
            422: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    describeCallerCommand: {
        parameters: {
            query?: {
                /** @description An environment name or id, read as `TG_ENV` is (a pack without environments ignores it); without it, the scope's environment, or none. An environment the tenant does not have is `422 unknown_environment`. */
                environment?: components["parameters"]["CallerEnvironment"];
            };
            header?: {
                /** @description The tenant to run in, by id or name. What `TG_TENANT` sets in the client. */
                "X-TG-Tenant"?: components["parameters"]["TenantHeader"];
                /** @description The profile, by id or name: what `TG_PROFILE` sets in the client (D58). On the caller's own reads, this header and `X-TG-Tenant` may only repeat what the token's session is bound to: a session token bound elsewhere gets `409 session_mismatch` (the client gets a new session and asks again), a scope token `403 caller_refused`. */
                "X-TG-Profile"?: components["parameters"]["ProfileHeader"];
            };
            path: {
                pack_id: string;
                command_path: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The command. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["CallerCommand"];
                };
            };
            401: components["responses"]["CallerUnusable"];
            /** @description `command_not_allowed`, `caller_refused`. */
            403: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `pack_not_found`, `command_not_found`. */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            409: components["responses"]["SessionMismatch"];
            /** @description `unknown_environment`. */
            422: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    simulateAsCaller: {
        parameters: {
            query?: never;
            header?: {
                /** @description The tenant to run in, by id or name. What `TG_TENANT` sets in the client. */
                "X-TG-Tenant"?: components["parameters"]["TenantHeader"];
                /** @description The profile, by id or name: what `TG_PROFILE` sets in the client (D58). On the caller's own reads, this header and `X-TG-Tenant` may only repeat what the token's session is bound to: a session token bound elsewhere gets `409 session_mismatch` (the client gets a new session and asks again), a scope token `403 caller_refused`. */
                "X-TG-Profile"?: components["parameters"]["ProfileHeader"];
            };
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["CallerSimulateRequest"];
            };
        };
        responses: {
            /** @description The decision. A denial is still 200. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["SimulateResult"];
                };
            };
            /** @description `invalid_body` (not one JSON object, or an unknown field), `invalid_parameter` (any query parameter). */
            400: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            401: components["responses"]["CallerUnusable"];
            403: components["responses"]["CallerRefused"];
            409: components["responses"]["SessionMismatch"];
            /** @description `missing_field`: no command line. */
            422: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    listCallerExecutions: {
        parameters: {
            query?: {
                pack_id?: string;
                command_path?: string;
                decision?: components["schemas"]["Decision"];
                status?: components["schemas"]["ExecutionStatus"];
                /** @description Opaque cursor from a previous page's `next_cursor`. Omit for the first page. */
                cursor?: components["parameters"]["Cursor"];
                limit?: components["parameters"]["Limit"];
            };
            header?: {
                /** @description The tenant to run in, by id or name. What `TG_TENANT` sets in the client. */
                "X-TG-Tenant"?: components["parameters"]["TenantHeader"];
                /** @description The profile, by id or name: what `TG_PROFILE` sets in the client (D58). On the caller's own reads, this header and `X-TG-Tenant` may only repeat what the token's session is bound to: a session token bound elsewhere gets `409 session_mismatch` (the client gets a new session and asks again), a scope token `403 caller_refused`. */
                "X-TG-Profile"?: components["parameters"]["ProfileHeader"];
            };
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description A page of executions. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ExecutionPage"];
                };
            };
            /** @description `invalid_parameter`, `invalid_cursor`. */
            400: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            401: components["responses"]["CallerUnusable"];
            403: components["responses"]["CallerRefused"];
            409: components["responses"]["SessionMismatch"];
            default: components["responses"]["Error"];
        };
    };
    getCallerPolicy: {
        parameters: {
            query?: {
                pack_id?: string;
            };
            header?: {
                /** @description The tenant to run in, by id or name. What `TG_TENANT` sets in the client. */
                "X-TG-Tenant"?: components["parameters"]["TenantHeader"];
                /** @description The profile, by id or name: what `TG_PROFILE` sets in the client (D58). On the caller's own reads, this header and `X-TG-Tenant` may only repeat what the token's session is bound to: a session token bound elsewhere gets `409 session_mismatch` (the client gets a new session and asks again), a scope token `403 caller_refused`. */
                "X-TG-Profile"?: components["parameters"]["ProfileHeader"];
            };
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description What applies. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["CallerPolicy"];
                };
            };
            401: components["responses"]["CallerUnusable"];
            403: components["responses"]["CallerRefused"];
            /** @description `pack_not_found`. */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            409: components["responses"]["SessionMismatch"];
            default: components["responses"]["Error"];
        };
    };
    listCallerScopes: {
        parameters: {
            query?: {
                /** @description Opaque cursor from a previous page's `next_cursor`. Omit for the first page. */
                cursor?: components["parameters"]["Cursor"];
                limit?: components["parameters"]["Limit"];
            };
            header?: {
                /** @description The tenant to run in, by id or name. What `TG_TENANT` sets in the client. */
                "X-TG-Tenant"?: components["parameters"]["TenantHeader"];
                /** @description The profile, by id or name: what `TG_PROFILE` sets in the client (D58). On the caller's own reads, this header and `X-TG-Tenant` may only repeat what the token's session is bound to: a session token bound elsewhere gets `409 session_mismatch` (the client gets a new session and asks again), a scope token `403 caller_refused`. */
                "X-TG-Profile"?: components["parameters"]["ProfileHeader"];
            };
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description A page of scopes. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ScopePage"];
                };
            };
            401: components["responses"]["CallerUnusable"];
            403: components["responses"]["CallerRefused"];
            409: components["responses"]["SessionMismatch"];
            default: components["responses"]["Error"];
        };
    };
    listApprovals: {
        parameters: {
            query?: {
                state?: components["schemas"]["ApprovalState"];
                /** @description Opaque cursor from a previous page's `next_cursor`. Omit for the first page. */
                cursor?: components["parameters"]["Cursor"];
                limit?: components["parameters"]["Limit"];
            };
            header?: {
                /** @description The tenant to run in, by id or name. What `TG_TENANT` sets in the client. */
                "X-TG-Tenant"?: components["parameters"]["TenantHeader"];
                /** @description The profile, by id or name: what `TG_PROFILE` sets in the client (D58). On the caller's own reads, this header and `X-TG-Tenant` may only repeat what the token's session is bound to: a session token bound elsewhere gets `409 session_mismatch` (the client gets a new session and asks again), a scope token `403 caller_refused`. */
                "X-TG-Profile"?: components["parameters"]["ProfileHeader"];
            };
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description A page of requests (no content text). */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ApprovalPage"];
                };
            };
            /** @description `invalid_parameter`, `invalid_cursor`. */
            400: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            401: components["responses"]["CallerUnusable"];
            403: components["responses"]["CallerRefused"];
            409: components["responses"]["SessionMismatch"];
            default: components["responses"]["Error"];
        };
    };
    getApproval: {
        parameters: {
            query?: never;
            header?: {
                /** @description The tenant to run in, by id or name. What `TG_TENANT` sets in the client. */
                "X-TG-Tenant"?: components["parameters"]["TenantHeader"];
                /** @description The profile, by id or name: what `TG_PROFILE` sets in the client (D58). On the caller's own reads, this header and `X-TG-Tenant` may only repeat what the token's session is bound to: a session token bound elsewhere gets `409 session_mismatch` (the client gets a new session and asks again), a scope token `403 caller_refused`. */
                "X-TG-Profile"?: components["parameters"]["ProfileHeader"];
            };
            path: {
                approval_id: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The request. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Approval"];
                };
            };
            /** @description `invalid_parameter` (any query parameter). */
            400: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            401: components["responses"]["CallerUnusable"];
            403: components["responses"]["CallerRefused"];
            /** @description `approval_not_found`. */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `approval_content_changed` (the kept arguments or text of a pending request are missing or do not match its hashes), `session_mismatch`. */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    approveApproval: {
        parameters: {
            query?: never;
            header?: {
                /** @description The tenant to run in, by id or name. What `TG_TENANT` sets in the client. */
                "X-TG-Tenant"?: components["parameters"]["TenantHeader"];
                /** @description The profile, by id or name: what `TG_PROFILE` sets in the client (D58). On the caller's own reads, this header and `X-TG-Tenant` may only repeat what the token's session is bound to: a session token bound elsewhere gets `409 session_mismatch` (the client gets a new session and asks again), a scope token `403 caller_refused`. */
                "X-TG-Profile"?: components["parameters"]["ProfileHeader"];
            };
            path: {
                approval_id: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["ApprovalDecision"];
            };
        };
        responses: {
            /** @description The request, now approved. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Approval"];
                };
            };
            /** @description `invalid_body`, `invalid_parameter`. */
            400: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            401: components["responses"]["CallerUnusable"];
            403: components["responses"]["CallerRefused"];
            /** @description `approval_not_found`. */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `approval_not_pending` (approved, rejected, expired, cancelled or used already), `approval_content_changed` (the kept arguments or text no longer match the request's hashes: nothing is marked; reject it instead), `session_mismatch`. */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `invalid_reason`. */
            422: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    rejectApproval: {
        parameters: {
            query?: never;
            header?: {
                /** @description The tenant to run in, by id or name. What `TG_TENANT` sets in the client. */
                "X-TG-Tenant"?: components["parameters"]["TenantHeader"];
                /** @description The profile, by id or name: what `TG_PROFILE` sets in the client (D58). On the caller's own reads, this header and `X-TG-Tenant` may only repeat what the token's session is bound to: a session token bound elsewhere gets `409 session_mismatch` (the client gets a new session and asks again), a scope token `403 caller_refused`. */
                "X-TG-Profile"?: components["parameters"]["ProfileHeader"];
            };
            path: {
                approval_id: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["ApprovalDecision"];
            };
        };
        responses: {
            /** @description The request, now rejected. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Approval"];
                };
            };
            /** @description `invalid_body`, `invalid_parameter`. */
            400: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            401: components["responses"]["CallerUnusable"];
            403: components["responses"]["CallerRefused"];
            /** @description `approval_not_found`. */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `approval_not_pending`, `session_mismatch`. */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `reason_required`, `invalid_reason`. */
            422: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    syncTools: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["ToolsSyncRequest"];
            };
        };
        responses: {
            /** @description Every lock entry with its state, and the store versions retired. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ToolsSyncResult"];
                };
            };
            409: components["responses"]["Error"];
            422: components["responses"]["Error"];
            501: components["responses"]["Error"];
            default: components["responses"]["Error"];
        };
    };
    getExportStatus: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The export's state. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ExportStatus"];
                };
            };
            501: components["responses"]["Error"];
            default: components["responses"]["Error"];
        };
    };
    listEnvironments: {
        parameters: {
            query?: {
                /** @description `active` or `retired`; both when absent (`400 invalid_parameter` otherwise). */
                status?: "active" | "retired";
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The environments. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["EnvironmentList"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    createEnvironment: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["EnvironmentCreate"];
            };
        };
        responses: {
            /** @description The environment, with its new id. */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Environment"];
                };
            };
            /** @description `label_taken`: an active environment has that label, case aside. `environment_exists` (an import creating an environment whose id is taken) does not happen here. */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `reason_required`, `missing_field`, `invalid_label`, `invalid_description`. */
            422: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    labelEnvironment: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description The environment's id (ten characters of [a-z0-9]), never its label. */
                environment_id: components["parameters"]["EnvironmentId"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["EnvironmentLabelChange"];
            };
        };
        responses: {
            /** @description The environment as it is now. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Environment"];
                };
            };
            /** @description `environment_not_found`: no environment has that id (the path takes the id, never the label). */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `unchanged` (the change changes nothing), `environment_retired` (a retired environment is never changed), `label_taken`. */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `reason_required`, `missing_field`, `invalid_label`. */
            422: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    describeEnvironment: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description The environment's id (ten characters of [a-z0-9]), never its label. */
                environment_id: components["parameters"]["EnvironmentId"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["EnvironmentDescribeChange"];
            };
        };
        responses: {
            /** @description The environment as it is now. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Environment"];
                };
            };
            /** @description `environment_not_found`: no environment has that id (the path takes the id, never the label). */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `unchanged` (the change changes nothing), `environment_retired` (a retired environment is never changed). */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `reason_required`, `missing_field`, `invalid_description`. */
            422: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    setEnvironmentProduction: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description The environment's id (ten characters of [a-z0-9]), never its label. */
                environment_id: components["parameters"]["EnvironmentId"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["EnvironmentProductionChange"];
            };
        };
        responses: {
            /** @description The environment as it is now. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Environment"];
                };
            };
            /** @description `environment_not_found`: no environment has that id (the path takes the id, never the label). */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `unchanged` (the change changes nothing), `environment_retired` (a retired environment is never changed). */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `reason_required`, `missing_field`. */
            422: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    moveEnvironment: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description The environment's id (ten characters of [a-z0-9]), never its label. */
                environment_id: components["parameters"]["EnvironmentId"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["EnvironmentMove"];
            };
        };
        responses: {
            /** @description The environment as it is now. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Environment"];
                };
            };
            /** @description `environment_not_found`: no environment has that id (the path takes the id, never the label). */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `unchanged` (the change changes nothing), `environment_retired` (a retired environment is never changed). */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `reason_required`, `missing_field`, `invalid_position` (outside 1 to the number of active environments). */
            422: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    retireEnvironment: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description The environment's id (ten characters of [a-z0-9]), never its label. */
                environment_id: components["parameters"]["EnvironmentId"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["EnvironmentRetire"];
            };
        };
        responses: {
            /** @description The environment as it is now. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Environment"];
                };
            };
            /** @description `environment_not_found`: no environment has that id (the path takes the id, never the label). */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `unchanged` (the change changes nothing), `environment_retired` (a retired environment is never changed), `environment_in_use`. */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            /** @description `reason_required`, `missing_field`. */
            422: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Error"];
                };
            };
            default: components["responses"]["Error"];
        };
    };
    getOnboardingStatus: {
        parameters: {
            query?: {
                pack_id?: string;
                environment?: string;
            };
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The status of each. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["OnboardingStatusList"];
                };
            };
            422: components["responses"]["Error"];
            default: components["responses"]["Error"];
        };
    };
    planOnboarding: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["OnboardingInput"];
            };
        };
        responses: {
            /** @description The plan. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["OnboardingPlan"];
                };
            };
            409: components["responses"]["Error"];
            422: components["responses"]["Error"];
            default: components["responses"]["Error"];
        };
    };
    applyOnboarding: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["OnboardingApply"];
            };
        };
        responses: {
            /** @description What each step did. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["OnboardingResult"];
                };
            };
            409: components["responses"]["Error"];
            422: components["responses"]["Error"];
            default: components["responses"]["Error"];
        };
    };
    rotateOnboarding: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["OnboardingRotate"];
            };
        };
        responses: {
            /** @description The reference and its variables. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["OnboardingRotation"];
                };
            };
            404: components["responses"]["Error"];
            409: components["responses"]["Error"];
            422: components["responses"]["Error"];
            default: components["responses"]["Error"];
        };
    };
    listOnboardingTargets: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["OnboardingTargetsRequest"];
            };
        };
        responses: {
            /** @description The pairs, or why there are none. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["OnboardingTargets"];
                };
            };
            404: components["responses"]["Error"];
            409: components["responses"]["Error"];
            422: components["responses"]["Error"];
            default: components["responses"]["Error"];
        };
    };
    verifyOnboarding: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                tenant_id: components["parameters"]["TenantId"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["OnboardingVerifyRequest"];
            };
        };
        responses: {
            /** @description The outcome. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["OnboardingVerify"];
                };
            };
            404: components["responses"]["Error"];
            409: components["responses"]["Error"];
            422: components["responses"]["Error"];
            default: components["responses"]["Error"];
        };
    };
}
