# AgentCorp HQ — v1.0.0-rc.1 SaaS Platform (release candidate)

AgentCorp is a local AI workforce control room. This branch introduces a PostgreSQL-backed enterprise mode while preserving the v0.1 local JSON demo. The new 3D headquarters uses Three.js/WebGL 2; the original Canvas office remains available as a fallback.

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

This is a development foundation, not an internet-facing enterprise SaaS. Before production: HTTPS and deployment-aware rate limiting, DB RLS defense-in-depth, invitation and recovery workflows, secrets rotation, per-tenant usage/budget enforcement and quotas, paginated histories, migration versioning and upgrade strategy, backup/restore drills, dependency/security audits, full CRUD and multilingual UI, observability, multi-worker operational validation and end-to-end browser tests. Isolated general-purpose execution remains future work.

## Advanced missions (v0.3)

Enterprise mode offers optional dynamic multi-agent workflows. Choose a planner and limits and obtain owner/admin approval before planning. Live OpenAI proposes a goal-specific graph using the approved employee snapshot; demo constructs a deterministic illustrative graph. Invalid graphs fail closed. Legacy missions remain sequential.

- Typed text/report outputs, typed edges, validated acyclic graph, bounded parallel waves. Only declared predecessor results reach each node.
- Report JSON contains summary, decision (accept/revise), feedback. A revise decision inserts a repair node and rewires downstream dependencies; at most two repairs, no recursive repairs. Unknown outcomes are not replayed.
- Maximum attempts 2–30 including planning, parallelism 1–4, fixed completion cap 1200 per call, 90s deadline and bounded context bytes. Reported token threshold is checked between waves and may be exceeded by a wave; not a hard token or monetary budget. Unknown usage may be unreported.
- Opt-in memory reads and stores up to five recent artifacts per tenant/employee, truncated to 1500 bytes. Content may be sent to configured providers. Admins can clear memory; running opted-in jobs may repopulate it. Mission history remains. No semantic search or secret filtering.
- Mission details display dependency list, usage and replan events. No visual DAG editor yet.
- Schema version 2 adds advanced state and memory. Stop older workers before upgrading. Existing tasks remain sequential.

Tests use mocked models and PostgreSQL, not real paid API calls. Browser visual E2E remains unverified. Arbitrary goal-wide replanning and general typed collection fan-out are future work.

## Real execution and MCP (v0.4)

Open Enterprise settings → Tool control center. Each company has a built-in workspace.write_artifact tool that creates a durable text artifact in PostgreSQL, not a host filesystem file. No grant is enabled by default. An owner/admin grants an exact tool to an enabled employee, proposes exact JSON arguments, then separately approves the call. Approved calls enter an independent durable queue. Reject pending/queued calls or revoke grants/disable connections to prevent subsequent dispatches. Already dispatched requests cannot be undone.

### Remote MCP

Set AGENTCORP_MCP_ENDPOINTS to a JSON object of aliases and exact HTTPS endpoints (e.g. {"my-server":"https://mcp.example.com/mcp"}). Use your own trusted endpoint; example is not a real server. Restart after configuration changes. No URL supplied by a model or ordinary tenant is used. In Tool control center select the alias, enter an optional bearer credential and connect. Discovery uses initialize, notifications/initialized and tools/list. Supported revisions are 2025-03-26, 2025-06-18 and 2025-11-25 handshake-era Streamable HTTP, with bounded JSON/SSE response handling, optional session header and up to three catalog pages/100 tools. The 2026 stateless revision, stdio, OAuth discovery/refresh, resources, prompts, sampling, elicitation, server callbacks and session termination are not supported. No automatic HTTP redirects/proxies; port 443 and public IPv4 DNS answers only; dial a checked address with TLS hostname verification. An operator-controlled trusted server can itself perform any actions it exposes; this is not an isolation guarantee on the remote service.

Only supported strict JSON Schema object contracts are imported (nested typed properties, required fields, arrays, enum, primitive constraints). Unsupported keywords/open objects are rejected or omitted; unknown arguments are always rejected. On execution, rediscover and compare the approved schema hash before dispatch. Credentials encrypted with AES-GCM, never returned by the API; replace by registering a new connection and disabling the old one. Do not put secrets in tool arguments/results, which are visible to company administrators and proposal artifacts may be visible in mission history.

### AI integration

Advanced missions may explicitly enable tool proposals. The live planner can choose a leaf tool_request node only; its assigned employee receives its current granted tools and generates exact structured arguments. Validated proposals are inserted in the same transaction as mission completion. Mission approval does not authorize external effects; the tool call still needs its own human approval. A completed mission means proposals were prepared, not executed. Tool results and artifacts appear in Tool control center; they do not automatically resume the DAG or become model input. Demo does not generate tool proposals. Manual proposals work without a paid model.

### Execution safety

Durable SKIP LOCKED queue, fenced leases, immutable arguments, transactional state/audit, live grant and approver membership rechecks, per-company active queue cap, bounded I/O and timeout. Internal artifact creation and success transition share a transaction. Ambiguous remote outcomes and expired leases are marked unknown; never automatically retried. Remote tools may have side effects even if they report an error. No arbitrary shell, host filesystem, Docker execution or generalized sandbox. No exactly-once guarantee for remote side effects. All external operations require human approval. In-flight revocation cannot undo dispatch; remote schema changes require re-registration/new proposal. No generic rollback or compensation.

Schema version 3 adds tool tables and seeds the built-in catalog for new/existing companies. Stop older instances before upgrade. Local-only development preview: not production-ready. Tests use local mock MCP servers and PostgreSQL, not real third-party credentials or paid models.

## Advanced 3D headquarters (v0.5)

Open /office3d.html from the classic office or enterprise settings. The new renderer uses Three.js r180, local ES modules, WebGL 2, orthographic camera and OrbitControls. It includes procedural low-poly robot avatars with articulated walking limbs, department work pods, desks, review lounge, shared-mission room, and execution hub. Drag/zoom/pan, select an avatar or accessible workforce row, focus/reset camera, switch rendering quality, and filter/page by actual department. Up to 16 enabled agents appear per page, with bounded department selector (100). Room assignments visualize actual server state: running tool, concurrent mission work, planning, waiting for approval, queued, idle. Rooms are symbolic and do not create tool calls; v0.6 also projects real meeting participation. Motion is interpolated, not a physics simulation; no imported character assets or room editor.

Build assets before running Go directly: install Node.js 22+, run npm ci, npm run build:office, then go run . The vendor directory is generated and embedded into the Go binary; no CDN or browser network dependency is used. Docker builds the vendor assets in a separate Node stage. If WebGL 2 or the built assets are unavailable, the accessible workforce inspector still works, with a classic Canvas office link. Reduced motion, responsive layout, render cleanup and low-quality setting are supported.

The read-only /api/office projection polls every two seconds while visible. It includes employee/department metadata and bounded aggregated mission/tool activity, but excludes goals, tool arguments/results, provider secrets and agent memory. Existing tenant/RBAC guards apply. Disconnection displays stale data rather than fabricating live activity. A new PostgreSQL schema version 4 adds partial indexes for active-work projection. Existing data is unchanged. SSE/WebSocket push, persistent custom layout, multi-floor navigation, collision-aware pathfinding and richer meeting interactions are future work.

Tests: npm run test:office, go test -race ./..., and npm run test:browser against an instance at localhost:18080 (override AGENTCORP_BROWSER_URL). CI installs Playwright Chromium and collects desktop/mobile screenshots. Browser tests use a live local demo API and fixture-driven activity transitions; PostgreSQL tests exercise actual workflow and tool state, tenant isolation, pagination and data minimization. No paid model calls or external MCP services required.

## Autonomous company (v0.6)

Enterprise settings → Company strategy (/company.html). Assign an executive and department managers from enabled employees in the same company. The executive is the default chair in the API; the selected department manager becomes the planner of delegated objectives. This is a two-level organizational assignment model, not arbitrary hierarchy or an unconstrained AI CEO.

Create objectives with a completed-mission target. Delegate to a managed department (manager + up to 11 other enabled employees). The generated advanced mission is approval-gated, has at most 8 model attempts, parallelism 2, reported token threshold 15,000; tool proposals and memory are disabled. KPI progress counts completed linked missions, not verified revenue or business outcomes. Knowledge articles are tenant-scoped and explicitly attached (up to three; combined goal/context ≤4000 bytes). Content is untrusted input, may be sent to model providers, and is not a vector-search knowledge base. Archiving blocks future attachment, not prior snapshots.

Meetings: select 2–6 enabled participants and chair, submit, approve the linked mission in Company strategy or Mission control. Each participant receives prior contributions in sequence, then the chair generates structured minutes and up to five proposed decisions assigned to existing managed departments. Decisions cannot authorize tools; a human delegates or rejects each pending decision once. Delegation creates an approval-gated follow-up mission. Demo participation disables actionable decisions. Transcripts and minutes persist; the 3D office reflects active meeting participants. No real-time voice, open-ended conversational rounds, or automatic approval of decisions.

Schedules: fixed UTC elapsed intervals (60–43200 minutes), first occurrence now or specified RFC3339 timestamp, 1–30 occurrences, at most 20 enabled schedules/company. Owner-only explicit auto-queue policy permits model execution under the above limits, never tools or memory. Otherwise each occurrence awaits approval. A durable scheduler uses transactional row locks, unique occurrence keys, a current membership recheck, and department/knowledge validation. It coalesces missed times and skips overlapping active occurrences. Invalid configuration pauses the schedule; administrators can disable future runs, not cancel already created tasks. No cron/RRULE/timezone-specific recurrence or hard monetary budget. Local preview only; auto execution may cost money. Stop old workers before schema version 5 upgrade.

## SaaS release candidate (v1.0.0-rc.1)

Adds operator-managed tenant provisioning, time-limited entitlements and prepaid execution credits with atomic reservations; a tenant billing/usage dashboard at /billing.html; shared PostgreSQL rate limits; restricted RLS read projections; explicit direct TLS staging configuration; separate web/worker modes; health, readiness and protected operational metrics; backup/restore scripts. These are production-oriented foundations, not a general availability release. See [operations guide](ops/PRODUCTION.md) for setup, security boundaries and remaining release gates. Local preview remains the default.

## Durable tool continuation (v1.0.0-rc.2)

Advanced missions with tools enabled may use a `tool_result` node. Its model generates a structured proposal; the call and suspended graph are committed together. The mission waits without retaining a worker lease. A separate administrator approval is required. After a successful tool call, a reconciliation transaction binds the bounded JSON result to the node and queues the existing graph for continuation. Completed model nodes and the planner are not replayed. A failed, rejected, unknown or oversized result fails the mission; no automatic external retry. Legacy `tool_request` leaves retain their proposal-only semantics. Only one blocking tool node per execution wave. Tool results are untrusted inputs and visible in mission history; do not use tools returning secrets. Stop old workers before schema v7 migration.

Cancellation of a waiting mission is allowed only while its tool is still pending/queued: rejection and mission cancellation commit together. A running or already resolved tool cannot be undone by mission cancellation.

## Secure execution candidate (RC.3)

Adds the opt-in rootless Python sandbox tool and explicitly linked compensating operations using the existing approval/queue model. See ops/PRODUCTION.md for prerequisites and security limits. The default local deployment never accesses Docker. Real sandbox host verification and generalized saga compensation remain release gates.

Stripe subscription reconciliation is optional and operator-configured. Hosted payment and subscriptions are handled by Stripe; the application only verifies signed webhook events and applies matching paid periods or cancellation. See the operations guide for its narrow supported contract. No Stripe keys or account were configured.
