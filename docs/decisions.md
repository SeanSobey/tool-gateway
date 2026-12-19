# Decision records

D-numbers identify design decisions; each is described where it is cited.

One short record per decision that had alternatives. Reasons and detail are in
`architecture.md` and `threat-model.md`.

**Status values**

- **Accepted:** decided.
- **Working assumption:** proposed in a draft and not yet reviewed. The build proceeds on
  it, and it can still be changed.

| # | Decision | Status | Rejected alternative |
|---|----------|--------|----------------------|
| 1 | Agents use a CLI, not MCP, as the main interface | Accepted | An MCP endpoint as the main interface |
| 2 | Commands keep the shape of each system's native CLI, behind the prefix `tg` | Accepted | Gateway-specific names with a describe step; a stand-in named after each CLI |
| 3 | Backends: vendor CLI first, then an existing MCP server; a direct API only where we decide to build tooling | Accepted | Adapters built into the gateway over each API |
| 4 | Local mode uses the host's CLIs and the developer's own logins, and is a guard-rail, not a security boundary | Accepted | Service accounts everywhere; forced isolation on laptops |
| 5 | A tenant is an individual, a team or a department inside one organisation. A person can act in several. Platform rules are a ceiling | Accepted | Separate organisations as tenants; one tenant per person |
| 6 | The client and core are written in Go. The admin UI is React and TypeScript | Accepted | TypeScript on Node; .NET |
| 7 | The MVP is read-only, covers the integrations in `packs/`, includes the admin UI, and runs in local and Docker modes. Approvals, hosted mode and more integrations follow it. Amended (D146-D149): writes arrive as a class that denies by default: a per-pack switch, an exact allow rule at every layer, per-target write whitelists. The first is `glab mr create` without approval (D147); approvals arrive with the twg writes. The write class and `glab mr create` are built (local mode only); approvals are built (an `approval` rule effect, exit 125, `tg approve` in the person's terminal); file arguments are built (the client reads and writes files under its own compiled table, the core takes only placeholders), not yet used by a shipped pack; the twg write commands are being built (D153) | Accepted | A four-system MVP; approvals or hosted mode in the MVP |
| 8 | Whitelists of targets per environment, in systems that have targets | Accepted as a requirement. The design in `architecture.md` section 9 is a working assumption | Policy rules only, with no first-class whitelist |
| 9 | Backend installs and upgrades are done in the repository | Accepted. The lock file and `tg tools sync` design is a working assumption | Installs from the admin UI |
| 10 | Client and core in one binary, with the admin UI embedded | Working assumption | Separate client and server packages |
| 11 | An integration is a pack of data files; the core has two adapter kinds, CLI runner and MCP client | Working assumption | A code module per integration |
| 12 | A tool store with one folder per version, and a version pin on each connection | Working assumption | One global version per backend |
| 13 | A small policy evaluator of our own, behind an interface | Accepted. Built: `internal/policy`, semantics in `architecture.md` section 9 | An existing policy language such as Cedar or OPA |
| 14 | SQLite in local and Docker modes, PostgreSQL when hosted, behind one storage interface | Working assumption | PostgreSQL everywhere |
| 15 | The local core listens on loopback HTTP and requires a token kept in a user-only file | Working assumption | A named pipe or Unix socket |
| 16 | An MCP-backed system gets one command per MCP tool | Working assumption | A hand-designed command set per system |
| 17 | The gateway rebuilds the backend's argument list from the parsed command and never passes raw arguments through | Working assumption | Validating the raw arguments and passing them on |
| 18 | One log row per request, with the decision on the same row | Working assumption | Separate execution and decision tables |
| 19 | Five modes (D68), four of them ways to run: (1) local native; (2) local Docker, one person on their own credentials, supplied by them; (3) local Docker with isolated auth: credentials only through the gateway, the agent with no Docker access; (4) remote hosted with isolated auth and a per-person credential on every connection; (5) service accounts, an option per connection in modes 3 and 4. The MVP builds 1 and 2; per-person credentials, enrolment and the OAuth client come with 3 and 4; Teams is left out of 2 to 4. Details in `architecture.md` sections 8 and 10 | Accepted | Three ways to run (local, Docker, hosted) with service accounts per tenant outside local mode; per-person credentials in every container mode, local Docker included; service accounts by default |
| 20 | A pack may require exactly one of several whole credential sets (`one_of`): gcx takes a Grafana login or a token. A connection that supplies neither is refused in every mode, so a system without security can no longer be reached through the `host` provider | Accepted | Reaching a system with no login in local mode; mixing a login for one instance with a key for another in one reference |
