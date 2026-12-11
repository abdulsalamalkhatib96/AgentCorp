# AgentCorp HQ — v0.3.0 Advanced Multi-Agent Engine (development preview)

AgentCorp is a local AI workforce control room. This branch introduces a PostgreSQL-backed enterprise mode while preserving the v0.1 local JSON demo. The office remains an isometric Canvas projection; it is not yet a WebGL-based 3D simulation.

## Start enterprise mode

1. Install Docker Engine with Docker Compose v2.
2. Copy .env.example to .env. Generate independent secrets: `openssl rand -hex 24` for the PostgreSQL password and `openssl rand -base64 32` for AGENTCORP_MASTER_KEY. Use a unique strong bootstrap password (12–72 bytes). Set DATABASE_URL using the generated PostgreSQL password; the hex format avoids URL escaping issues.
3. Run `docker compose up --build`.
4. Visit http://localhost:8080/enterprise.html, sign in with your bootstrap credentials, choose the company, then open the virtual office.

The database port is not published. The app is published only on the loopback interface. Keep .env private. The master key is required on every restart; securely back it up separately from the database. Losing it renders existing encrypted provider keys unreadable. Do not expose this preview to the Internet or through a reverse proxy.

To run without containers, install Go 1.23+ and PostgreSQL 16, export the required environment variables, run `go mod download`, then `go run .`. The server creates the first schema on startup and creates the initial owner only if the user table is empty. Bootstrap environment values do not overwrite existing credentials. Change your initial password after setup.

## Local legacy mode

Without DATABASE_URL, run `go run .` to use the v0.1 JSON demo and legacy OpenAI environment provider. This mode does not have authentication and only binds to localhost. JSON tasks are not automatically migrated to the enterprise database.

## Enterprise capabilities

- PostgreSQL schema installed in a transaction under an advisory lock.
- Companies with scoped memberships; roles owner, admin, member and viewer.
- Password authentication (bcrypt cost 12), hashed opaque 12-hour sessions, HttpOnly/SameSite cookies, password change and session revocation.
- Owner-managed account creation, role changes and membership removal. No public signup, account invitations, SSO, MFA or account recovery.
- Company-scoped departments, employee creation and enable/disable, per-agent provider selection, execution position and role instructions. The office shows the first four enabled agents; the employee list shows all.
- OpenAI connections stored using AES-256-GCM with tenant/connection-bound associated data; keys are write-only in the application. Demo provider remains scripted. Connections are immutable in this preview; key rotation/revocation and external vault integration are pending. There is no arbitrary model endpoint.
- Approval-gated tasks store a snapshot of enabled agents (1–12), then execute sequentially. Only owners/admins can approve or cancel before execution.
- PostgreSQL durable pending queue, SKIP LOCKED claims, fenced 120-second leases, checkpointed results, expired-lease failure recovery. In-flight requests with uncertain outcomes are never retried automatically, avoiding intentional duplicate billable calls. Exactly-once external execution is not guaranteed.
- Transactional audit trail for company-scoped writes and task terminal outcomes; latest 100 entries shown. This is not an immutable external compliance log.
- Local enterprise management interface and the original virtual office.

## Authorization

| Operation | Owner | Admin | Member | Viewer |
|---|---|---|---|---|
| Read company missions/agents/departments | yes | yes | yes | yes |
| Create mission | yes | yes | yes | no |
| Approve/cancel queued mission | yes | yes | no | no |
| Create departments/agents/providers, disable agents | yes | yes | no | no |
| Read members/providers/audit | yes | yes | no | no |
| Provision users, change/revoke memberships | yes | no | no | no |
| Create another company | yes | no | no | no |

The API verifies the session and membership on every tenant request. Tenant relationships use composite foreign keys. Authorization is enforced in application queries, not PostgreSQL RLS. A client-supplied X-Company-ID is never sufficient authorization. Browser writes require a same-origin JSON request.

## Testing

```sh
go mod tidy -diff
go mod verify
go vet ./...
go test -race -count=1 ./...
go build ./...
node --check web/app.js
node --check web/enterprise.js
```

Set AGENTCORP_TEST_DATABASE_URL to a disposable PostgreSQL URL to run enterprise integration tests. Tests create and drop their own randomly named schemas; the DB role must have schema creation privileges. CI includes PostgreSQL 16. No real paid provider calls are made in tests.

## Scope and limitations

This is a development foundation, not an internet-facing enterprise SaaS. Before production: HTTPS and deployment-aware rate limiting, DB RLS defense-in-depth, invitation and recovery workflows, secrets rotation, per-tenant usage/budget enforcement and quotas, paginated histories, migration versioning and upgrade strategy, backup/restore drills, dependency/security audits, full CRUD and multilingual UI, observability, multi-worker operational validation and end-to-end browser tests. External tools, MCP and 3D expansion remain future phases.

## Advanced missions (v0.3)

Enterprise mode offers optional dynamic multi-agent workflows. Choose a planner and limits and obtain owner/admin approval before planning. Live OpenAI proposes a goal-specific graph using the approved employee snapshot; demo constructs a deterministic illustrative graph. Invalid graphs fail closed. Legacy missions remain sequential.

- Typed text/report outputs, typed edges, validated acyclic graph, bounded parallel waves. Only declared predecessor results reach each node.
- Report JSON contains summary, decision (accept/revise), feedback. A revise decision inserts a repair node and rewires downstream dependencies; at most two repairs, no recursive repairs. Unknown outcomes are not replayed.
- Maximum attempts 2–30 including planning, parallelism 1–4, fixed completion cap 1200 per call, 90s deadline and bounded context bytes. Reported token threshold is checked between waves and may be exceeded by a wave; not a hard token or monetary budget. Unknown usage may be unreported.
- Opt-in memory reads and stores up to five recent artifacts per tenant/employee, truncated to 1500 bytes. Content may be sent to configured providers. Admins can clear memory; running opted-in jobs may repopulate it. Mission history remains. No semantic search or secret filtering.
- Mission details display dependency list, usage and replan events. No visual DAG editor yet.
- Schema version 2 adds advanced state and memory. Stop older workers before upgrading. Existing tasks remain sequential.

Tests use mocked models and PostgreSQL, not real paid API calls. Browser visual E2E remains unverified. External execution, arbitrary goal-wide replanning and general typed collection fan-out are future work.
