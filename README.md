# AgentCorp HQ

**An interactive local AI workforce control room.** v0.1.0 preview.

AgentCorp HQ is an intentionally small, dependency-free Go application with an embedded responsive frontend. Its office uses an interactive isometric projection of XYZ geometry on Canvas, not a WebGL engine. Four sequential agents exchange outputs in an approval-gated workflow.

## Quick start

Requires Go 1.23+ and a modern browser. No package installation required.

```sh
git clone https://github.com/abdulsalamalkhatib96/AgentCorp.git
cd AgentCorp
go run .
# Visit http://localhost:8080
```

By default the application is in explicitly labelled **demo mode**. Demo responses are scripted, not AI-generated. Create a mission, approve it, and watch the four agents run.

For actual model-backed analysis:

```sh
export OPENAI_API_KEY='your-key'
export OPENAI_MODEL='gpt-4.1-mini' # optional; choose a model available to your account
go run .
```

The key is used server-side only. Live mode sends the mission and preceding step outputs to OpenAI's Chat Completions endpoint. The four agents produce plans, critiques and implementation suggestions; they **cannot** execute shell commands, browse, change repositories or send messages. Do not enter secrets or sensitive data. Provider fees apply. No actual paid model call was performed during local verification.

## Features

- Interactive isometric office, camera rotation, zoom, selectable agents, actual execution status.
- Mission control, explicit approval, cancellation before execution, sequential planner/analyst/engineer/reviewer dataflow.
- Local atomic JSON persistence, single worker, restart interruption detection, failure propagation.
- Provider interface, demo provider, OpenAI adapter, reported token usage. Four calls per task, 1,200 max completion tokens per call, 90-second step deadline. These are bounds, not a monetary budget.
- English interface with partial Arabic/RTL support. Polling every 1.5 seconds (not WebSockets).
- Same-origin JSON mutations, local Host validation, CSP and other basic response headers.

## Architecture

```text
Browser / embedded assets
          | HTTP + JSON
          v
Go API -> Engine -> atomic JSON state
             | single worker
             v
     planner -> analyst -> engineer -> reviewer
             | Provider interface
             v
         Demo / OpenAI
```

`AGENTCORP_PORT` optionally changes the local listening port (1024–65535). `AGENTCORP_DATA` optionally changes the data file location. Run a single instance with exclusive ownership of the data file. By design the server binds to 127.0.0.1:8080 and has no authentication. **Do not expose it publicly or through a reverse proxy.** Running cancellation, database migration, multi-process locking, user isolation, secret management, pricing/budget enforcement, tools, dynamic agent topology, durable workflows, and full Arabic localization are not implemented.

## Development

```sh
gofmt -w *.go
go vet ./...
go test -race ./...
node --check web/app.js
go build ./...
```

Never commit API keys or local mission data. No license has been selected for this preview.

## Roadmap

1. P0: authentication, organizations, role policies, PostgreSQL, transactional durable job leasing, idempotency and safe retries.
2. P0: typed task contracts, dynamic dependency graph, validation, replanning, token and monetary budget policies.
3. P0: scoped integrations and isolated execution with human approvals, audit trails and secret isolation.
4. P1: configurable workforce, meetings, knowledge retrieval, web-based event stream, richer 3D office and full i18n.
5. P2: cloud deployment, billing, observability, marketplace and enterprise governance.

This is a working local preview, not a production SaaS or an autonomous company.
