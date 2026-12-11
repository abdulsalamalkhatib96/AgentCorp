# Production candidate operations

This is a release candidate, not a certification of internet-facing production readiness. Use a private staging network first. The default Compose deployment remains loopback-only. Legacy JSON mode is not a SaaS mode.

## Separate web and worker processes

All processes use the same PostgreSQL database and master key. Set AGENTCORP_PROCESS=web on HTTP replicas and AGENTCORP_PROCESS=worker on worker replicas; all is the local default. The existing database queues use SKIP LOCKED and fenced leases. Unknown remote outcomes are not replayed. Multiple worker processes share queues; there is no external autoscaler or workflow resumption after tools. Use controlled rolling changes and stop older workers before migrating.

For a hardened TLS staging endpoint, set AGENTCORP_PUBLIC_ORIGIN=https://office.example.com:8443, AGENTCORP_PORT=8443, AGENTCORP_BIND=0.0.0.0, AGENTCORP_TLS_CERT and AGENTCORP_TLS_KEY to mounted PEM paths, and all seven flags AGENTCORP_ENFORCE_CREDITS=1, AGENTCORP_RLS_READS=1, AGENTCORP_SHARED_RATE_LIMIT=1, AGENTCORP_RLS_WRITES=1, AGENTCORP_RLS_WORKERS=1, AGENTCORP_RLS_RUNTIME=1, AGENTCORP_ENFORCE_MODEL_BUDGET=1 on every replica, with verified model and MCP cost ceilings. Use a PostgreSQL connection with sslmode=verify-full and a trusted CA. Terminate TLS in the app; forwarded host, scheme and IP headers are not trusted. This configuration is intentionally not a reverse-proxy recipe. Certificates, firewall, DNS, host and managed database provisioning are operator responsibilities.

Create a dedicated database owner/runtime account (non-superuser, NOBYPASSRLS) for the database, then as DBA create the read role:

```sql
CREATE ROLE agentcorp_tenant_reader NOLOGIN NOBYPASSRLS NOCREATEDB NOCREATEROLE;
GRANT agentcorp_tenant_reader TO agentcorp_runtime;
```

Replace agentcorp_runtime with your actual runtime role. App startup installs scoped read policies and grants; the runtime still owns the database tables and bypasses RLS for mutations and global worker operations. The restricted reader is used only inside authorized API projection transactions, with transaction-local tenant/user settings and role recheck. It cannot select password hashes, API keys, or MCP bearer tokens. This is defense-in-depth for reads, not complete database isolation; separate writer/worker roles and forced RLS remain required before broad public launch.

## Provision and manage entitlements

Use a trusted operator shell or secret manager; there is no public registration, checkout, payment webhook, or online subscription processor. No credit mutation endpoint is exposed to company users.

- Set AGENTCORP_OPERATOR_COMMAND=provision, AGENTCORP_OPERATOR_EMAIL, AGENTCORP_OPERATOR_PASSWORD and AGENTCORP_OPERATOR_COMPANY_NAME. Run the binary against the configured database and master key. It creates a tenant and initial owner transactionally and returns the company ID. Deliver the initial password privately; change it after first login.
- Set AGENTCORP_OPERATOR_COMMAND=credit, AGENTCORP_OPERATOR_COMPANY_ID, AGENTCORP_OPERATOR_OPERATION (unique invoice/operation reference), AGENTCORP_OPERATOR_PLAN (trial/starter/business/enterprise), AGENTCORP_OPERATOR_STATUS (active/suspended), AGENTCORP_OPERATOR_CREDITS (0–1,000,000) and AGENTCORP_OPERATOR_VALID_UNTIL (RFC3339 timestamp). Run the binary. The operation is idempotent for identical parameters; conflicting reuse fails. Grants add credits and set plan/status/expiry. To suspend use a new operation ID, zero credits and suspended status.
- Unset the operator command and its secrets before starting a normal instance.

A credit is a fixed execution unit, not money, tokens, or a priced subscription invoice. In enforced mode each non-demo provider call and remote MCP tools/call consumes one credit atomically before dispatch. Demo runs and built-in artifacts do not consume credits. Zero balance, expired or suspended entitlement prevents new metered calls. An uncertain attempt retains its reservation; no automatic refund or retry. The customer may still pay the external provider separately. Actual USD caps, tax, invoices, refunds, payment processor reconciliation, and real subscription lifecycle integration are not implemented. Plan names are metadata, not distinct feature entitlements.

## Operations

GET /healthz reports process liveness; GET /readyz checks DB and schema version. GET /ops/metrics returns unlabeled aggregate Prometheus-format counters and queue depths only when a configured AGENTCORP_OPS_TOKEN (at least 32 bytes) is supplied as a Bearer token. Never put secrets into URLs. HTTP metrics are process-local; queue depths are shared DB values. Workers without HTTP have no separate metrics endpoint. Shared DB fixed-window limits enforce per-IP API and login limits, plus fleet-wide login cap. Direct peer IP is used, not spoofable forwarded headers. These limits are not a substitute for network DDoS controls or a WAF.

## Backups and restoration

Use a PostgreSQL client matching the server major version, PGHOST/PGPORT/PGDATABASE/PGUSER/PGPASSFILE and PGSSLMODE=verify-full, with a private password file and trusted CA. Run sh ops/backup.sh /secure/backup-directory. It creates a custom archive and SHA-256 manifest. Backups contain private company data and must be encrypted at rest/offsite by the operator; the master key must be stored separately in a secure recovery location. Do not commit either to Git. Restrict filesystem access.

Test restoration into a newly created empty database (never the live database). Pre-create the required tenant reader role when restoring a database containing RLS policies. Set AGENTCORP_RESTORE_CONFIRM to the new database name and run sh ops/restore.sh /secure/backup-directory/agentcorp-....dump. The script verifies the checksum, refuses nonempty databases and restores in one transaction without owner/ACL restoration. Reapply reader grants using normal startup, use the original master key, and verify isolation, provider decryption and workflow state. Define retention, RPO/RTO, PITR and restore drills separately.

## Release gates still outstanding

- Forced RLS and separate minimally privileged write and worker DB roles, penetration test, secret rotation, SSO/MFA, account recovery and verified tenant onboarding.
- True monetary budget reservation tied to verified model prices and max billable usage; payment gateway, subscriptions, webhook reconciliation, invoice/refund/tax support.
- Isolated arbitrary code execution, resumable tool DAG, cross-provider compensation, external provider and MCP testing.
- Distributed tracing/OpenTelemetry, production load/chaos tests, backup drills, infrastructure deployment and alerting.
- Semantic retrieval, marketplace, localization and office designer remain beyond this candidate.

### Scoped administrative writes (RC.2)

Create `agentcorp_tenant_writer` as `NOLOGIN NOBYPASSRLS NOCREATEDB NOCREATEROLE` and grant role membership to the actual database runtime account. Enable `AGENTCORP_RLS_WRITES=1` with scoped reads. Department creation, objective/knowledge creation and archival, organization role assignments, and their audit inserts execute in a restricted RLS transaction after locking and rechecking the real actor's membership. Other writes, credential operations and background workers still use the broader runtime account. This is deliberately partial write isolation, not forced RLS across the entire system. Do not expose the release candidate to public traffic.

### Conservative model cost reservation (RC.2)

Optional AGENTCORP_ENFORCE_MODEL_BUDGET=1 requires credit enforcement and AGENTCORP_MODEL_RATE_CEILINGS, a JSON object keyed by exact model ID. Each entry has positive integer max_input_tokens, input_microusd_per_million, output_microusd_per_million. Operator must verify actual context ceiling and worst-case rates for pinned model snapshots. Reserve ceil((max_input_tokens*input_microusd_per_million+1200*output_microusd_per_million)/1000000) micro-USD per model invocation. Credits and reserve are consumed in one transaction. Unpriced models or insufficient/expired budget fail before model dispatch. No automatic refunds; no prices bundled. Hard ceiling on configured reservations, not on provider invoices; pricing changes, misconfiguration, separately billed capabilities and MCP charges are excluded. Operator command budget uses AGENTCORP_OPERATOR_BUDGET_MICROUSD, AGENTCORP_OPERATOR_COMPANY_ID, AGENTCORP_OPERATOR_OPERATION, AGENTCORP_OPERATOR_VALID_UNTIL. Grants are additive and idempotent. No payment initiated.

### Restricted Python sandbox (RC.3)

The existing tool queue includes workspace.run_python with a code string. Grant it explicitly and approve exact requests. A dedicated Linux worker only (AGENTCORP_PROCESS=worker) may enable AGENTCORP_SANDBOX_ENABLED=1, AGENTCORP_SANDBOX_DOCKER (absolute binary path), AGENTCORP_SANDBOX_SOCKET (absolute rootless daemon socket path), AGENTCORP_SANDBOX_IMAGE (operator-reviewed, pre-pulled Python image by immutable sha256 digest, no image volumes). Do not mount the Docker socket into the web application or the default Compose container. Use a dedicated non-root sandbox host with rootless Docker, systemd/cgroup v2 resource delegation and the default seccomp profile. The worker checks the daemon and image before dispatch. No host mounts, network, arbitrary CLI flags, shell, or inherited credentials. Limits: 128 MiB memory, 0.5 CPU, 32 PIDs, 15 seconds, bounded stdout/stderr, read-only root with a small tmpfs. Failed/uncertain execution is not replayed. Sandbox credits are charged when enabled. Ordinary workers skip sandbox calls. Configure at least one sandbox worker before granting the tool; otherwise approved calls remain queued. These controls are not proof of hostile-code isolation: independent container security review and actual rootless deployment tests are required before exposing to untrusted customers.

### Explicit compensation

An administrator may link a proposed compensating tool call to a confirmed successful original call, potentially using another MCP connection. The inverse must be separately granted and approved with exact arguments; one inverse per original. The linked result records execution status, not a guarantee of external reversal. Unknown outcomes, arbitrary inferred inverses, and automatic reverse-order saga rollback are not supported. External service reconciliation remains required.

### Stripe-hosted subscriptions (RC.3)

Only one payment integration is included. Create a fixed-price, quantity-one USD subscription in Stripe (hosted invoices/checkout managed by the operator). Register its exact IDs using AGENTCORP_OPERATOR_COMMAND=stripe-bind and AGENTCORP_OPERATOR_COMPANY_ID, AGENTCORP_STRIPE_SUBSCRIPTION_ID, AGENTCORP_STRIPE_CUSTOMER_ID, AGENTCORP_STRIPE_PRICE_ID, AGENTCORP_OPERATOR_PLAN, AGENTCORP_OPERATOR_CREDITS, AGENTCORP_STRIPE_MINIMUM_PAID (USD cents), AGENTCORP_STRIPE_LIVE (0 for test, 1 for live). Each tenant has one immutable binding in this candidate; plan changes, re-subscription, refunds, discounts, multi-line invoices, prorations and taxes requiring reconciliation are operator-managed. No prices are bundled. Register before payment or replay a valid signed event after binding.

Configure a Stripe snapshot webhook endpoint at /api/billing/stripe/webhook, explicitly pinned to API version 2024-10-28.acacia, for invoice.payment_succeeded and customer.subscription.deleted only. Set AGENTCORP_STRIPE_WEBHOOK_SECRET and AGENTCORP_STRIPE_LIVE on the HTTP process with credit enforcement. Live mode requires TLS origin. The endpoint authenticates the exact raw body and a timestamp within five minutes, verifies mode and account, matches invoice/customer/subscription/price/quantity/currency/amount and period against the operator binding, and atomically credits paid periods once. Failed invoices grant nothing; existing entitlement expiry applies. Cancellation suspends entitlement permanently for that binding; delayed events do not reactivate it. Manual suspension remains effective after paid events. No client callback can grant credits. No card details are stored. See https://docs.stripe.com/api/invoices/object?api-version=2024-10-28.acacia and https://docs.stripe.com/webhooks. Test with Stripe test mode before any real payment; no live payment or Stripe account is configured by this implementation. Refunds/disputes and plan changes are not automated and require operator reconciliation before general availability.

### Extended scoped writes

The optional tenant writer also handles mission creation/approval/cancellation, roster changes, provider creation (write-only encrypted key), memory, delegation/meetings/schedules/decisions, tool grants/proposals/approval/compensation and MCP connection registration (write-only token). Member policy permits creation of awaiting-approval missions only. Global identity/account provisioning, billing reconciliation and workers retain the runtime owner. This is not full forced RLS.

### Refund and dispute holds

Add charge.refunded and charge.dispute.created to the pinned Stripe webhook. A paid invoice must include its charge ID. A signed refund (including partial) or dispute stores a durable charge hold and suspends the matching company's entitlement without attempting to claw back already-used credits. A hold arriving before invoice delivery blocks that invoice's grant. No money is refunded by AgentCorp; the operator reconciles the balance and may reactivate through the existing operator credit command. Legacy invoices without a charge ID require manual reconciliation if no invoice/customer link is present in the refund event. Dispute resolution does not automatically reactivate service. Configure and test the actual Stripe account before launch.

### Trace export and load verification

Optional AGENTCORP_OTLP_TRACES_ENDPOINT accepts a trusted operator-managed OTLP/HTTP JSON collector endpoint ending in /v1/traces (HTTPS, or loopback HTTP). Bounded batches and timeouts drop telemetry rather than block execution. HTTP route templates and worker operation names are recorded without request bodies, prompts, credentials or tenant labels. Mission and linked tool spans share a deterministic hashed trace identifier; the exporter is deliberately minimal, not the full OpenTelemetry SDK or propagated parent-child spans. The CI load smoke test asserts the 100-active-mission queue cap under 120 submissions from 8 concurrent clients. Production latency/throughput and host security still require staging measurements.

### MCP reservation ceilings

When model-budget enforcement is enabled, remote MCP dispatches share the same cost reservation balance. Set AGENTCORP_MCP_COST_CEILINGS to a JSON object keyed by configured server alias, then exact tool name, with positive integer micro-USD ceiling per invocation. Missing prices fail closed before tools/call. The existing credit and monetary reservation are atomic. Operator ceilings must cover actual externally billed effects; arbitrary external side effects cannot be guaranteed financially by this application. Sandbox is resource-limited and credit-metered, not a provider-invoice budget.

### Actual sandbox acceptance check

On the dedicated Linux rootless Docker worker with the approved digest-pinned image already pulled, export the existing AGENTCORP_SANDBOX_DOCKER, AGENTCORP_SANDBOX_SOCKET and AGENTCORP_SANDBOX_IMAGE settings and run AGENTCORP_SANDBOX_INTEGRATION=1 go test -run '^TestRootlessSandboxIntegration$' -count=1 -v. This exercises the real container user, capability state, no-new-privileges, root mount, lack of default network route, temp storage, credential isolation, deadline and cleanup. It intentionally skips on ordinary CI. It is not a substitute for an independent container escape/security assessment.

### Scoped workers

Create `agentcorp_tenant_worker NOLOGIN NOBYPASSRLS NOCREATEDB NOCREATEROLE` as a role and grant it to the actual runtime account. With scoped reads and `AGENTCORP_RLS_WORKERS=1`, mission and tool checkpoints, meeting completion, scheduled occurrence mutation, tool reconciliation, provider credential reads, agent memory/catalog reads and usage reservations use a transaction-local tenant-restricted role. Identity/password/session, payment administration and credit grants are not accessible to that role. Global claims, expiry sweeps, bootstrap and operator/payment transactions still require the runtime owner. This reduces accidental cross-tenant mutations but is not forced RLS for the entire database or protection from a compromised runtime owner. Stop older workers before enabling.

### Reverse-order mission compensation

For failed/cancelled missions, the existing Tools page accepts a batch of exact inverse requests (`original_id`, `agent_id`, `request`), one per confirmed successful original tool. The database derives reverse order from durable original-call creation order; blocking tool nodes execute serially. Proposals commit together, with individual approval required before dispatch. Later inverses cannot be claimed until every preceding inverse succeeds. A failed, unknown or rejected inverse rejects remaining pending/queued inverses. Missions containing incomplete or ambiguous original calls require external reconciliation; no automatic inference, exactly-once remote guarantee, or semantic proof of reversal. Manual single-call compensation is retained. Schema version 12.

### Dispatcher and identity transaction roles

Create `agentcorp_dispatcher` and `agentcorp_identity` as NOLOGIN NOBYPASSRLS NOCREATEDB NOCREATEROLE roles, grant them to the runtime database account, then set AGENTCORP_RLS_RUNTIME=1 with AGENTCORP_RLS_WORKERS=1 and AGENTCORP_RLS_READS=1. Global queue claims retrieve identifiers first, then switch to the tenant worker role inside the same transaction to read payloads. Lease expiry and blocked-compensation sweeps use the dispatcher role. It can read task steps for recovery but cannot read goals/plans, tool arguments/results or provider credentials. Login, session lookup, logout, password change and company listing use the identity role, with transaction-local email/user/session-hash scope. Password changes invalidate all existing sessions for that user. Membership checks use user scope. The runtime owner still handles provisioning, membership administration, Stripe/operator reconciliation and migrations. These are restricted transaction roles, not full forced RLS or isolation from a compromised runtime database principal.

### Restricted billing transactions

When AGENTCORP_RLS_RUNTIME=1, also create and grant the NOLOGIN NOBYPASSRLS NOCREATEDB NOCREATEROLE role `agentcorp_billing` before startup. Signed payment reconciliation, subscription binding, refund/dispute holds and operator credit/budget grants use this role. It has no workforce, identity, credential or usage-ledger access. It has cross-company payment administration access by design; operator commands and signed webhook validation remain the authorization boundaries. Operator commands require the roles to have been installed by startup. The runtime owner still handles migrations, initial provisioning, membership administration and global maintenance. Do not treat this as protection against compromise of the runtime owner.

### TLS fail-closed release configuration

Explicit TLS origin now requires all scoped database roles, shared rate limiting, execution credits and financial reservations; incomplete configurations fail at startup. These flags do not authorize public deployment and do not substitute for real acceptance tests. Keep the candidate on private staging until actual Stripe test-mode invoices/refunds, selected model/MCP pricing and dispatch, rootless sandbox acceptance, security review, load testing and recovery objectives are verified. The runtime owner can still bypass RLS; migrations, provisioning, membership administration and maintenance remain privileged. No stable release tag is implied by successful CI.
