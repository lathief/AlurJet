# AlurJet

[English](README.md) | [Bahasa Indonesia](README.id.md)

> **A lightweight, self-hosted integration engine for connecting APIs, transforming data, and reliably processing events through declarative YAML workflows.**

AlurJet is an open-source backend built with **Go + Fiber + MySQL 8.4** for receiving webhooks, validating JSON payloads, transforming fields while preserving exact JSON number precision, and delivering them to downstream HTTP APIs via a durable MySQL queue (`FOR UPDATE SKIP LOCKED`) with lease fencing, retries, dead-letter handling, and manual replay.

> **Status: `v0.1.0` ready (M0–M4 implemented and verified end-to-end).** Built for backend engineers and integrators who need reliable at-least-once webhook delivery without running Kafka or a distributed broker. Target onboarding time: **under 10 minutes** from `git clone` to first delivered webhook via Docker Compose ([Quickstart](docs/getting-started/quickstart.md) | [Roadmap](ROADMAP.md)).

## Features (v0.1.0)

- Declarative linear flows in YAML (`validate? -> transform? -> HTTP POST`) with strict parsing, 64-field transform cap, and exact JSON number token preservation.
- Admin Management API (`POST/GET/PUT /api/v1/flows`, `GET /api/v1/executions`, `GET /api/v1/executions/{id}`, `POST /api/v1/executions/{id}/replay`) with static OpenAPI 3.1 contract ([`docs/openapi.yaml`](docs/openapi.yaml)).
- Durable MySQL 8.4 queue (`BIGINT` PK + UUID `public_id`, `FOR UPDATE SKIP LOCKED`, `READ COMMITTED`) with soft per-flow active capacity quota (`429 FLOW_CAPACITY_EXCEEDED`), raw-body SHA-256 webhook deduplication, and batched 14-day terminal retention.
- Background worker with optimistic lease fencing, automatic expired-lease recovery, exponential backoff + ±20% jitter, `Retry-After` cap (`60s`), outbound SSRF CIDR defense, and dispatch-time `${ALURJET_FLOW_*}` target header resolution (never persisted or logged).
- Operational readiness: embedded SQL migrations (`alurjet migrate`), `*_FILE` Docker secret loading, structured JSON `slog` logs with `X-Request-ID`, Prometheus `/metrics` & `/healthz`, `make init`, `make demo`, and reproducible k6 benchmarks ([`docs/benchmarks.md`](docs/benchmarks.md)).

**Not in v0.1.0:** visual workflow builder, Kafka/NATS, multi-tenancy, RBAC, plugin SDK, distributed tracing, and non-HTTP connectors.

## Architecture Flow

```mermaid
flowchart LR
  A[Source App] -->|Webhook| B[AlurJet API]
  B --> C[(MySQL)]
  C --> D[AlurJet Worker]
  D --> E[Validate & Transform]
  E --> F[Target HTTP API]
  D -->|Status, Retry, DLQ| C
```

## Quickstart

Requirements: Docker and Docker Compose (optional: GNU Make / Git Bash). Initialize random local secrets, start the stack, and run the end-to-end demo:

```bash
make init
docker compose up --build -d
curl --fail http://localhost:8080/healthz
make demo
```

Without `make`, copy `.env.example` to `.env`, replace the placeholder secrets (`>= 32` characters for API keys/tokens), run `docker compose up --build -d`, and follow the step-by-step [Quickstart guide](docs/getting-started/quickstart.md) (including retry, dead-letter, and replay scenarios). Sample flow: [`docs/examples/order-to-api.yaml`](docs/examples/order-to-api.yaml).

## Documentation

Full guides and references live in [`docs/README.md`](docs/README.md) (currently written in Indonesian; key English docs are scheduled for `v1.0.0`).

| Need | Document |
|---|---|
| First run & E2E walkthrough | [Quickstart](docs/getting-started/quickstart.md) |
| Flow, execution states, retry & DLQ | [Tracking executions](docs/guides/tracking-executions.md) |
| YAML DSL specification | [Flow configuration](docs/guides/flow-configuration.md) |
| HTTP endpoints, errors & OpenAPI | [API reference](docs/reference/api.md), [Errors](docs/reference/errors.md), [`docs/openapi.yaml`](docs/openapi.yaml) |
| Architecture & database schema | [System Design](SYSTEM_DESIGN.md) & [Database schema](docs/reference/database.md) |
| Local development (including Windows) | [Development guide](docs/getting-started/development.md) |
| Load test & latency numbers | [Benchmarks](docs/benchmarks.md) |
| Deployment, backup & troubleshooting | [Deployment](docs/operations/deployment.md) & [Troubleshooting](docs/operations/troubleshooting.md) |
| Release roadmap & MVP boundaries | [Roadmap](ROADMAP.md) & [Post-MVP backlog](docs/post-mvp.md) |
| Agent rules & design decisions | [AGENTS.md](AGENTS.md), [ADRs](docs/ai/decisions.md), [Changelog](CHANGELOG.md) |

## Tech Stack

- **Go 1.23+**, **Fiber v2** (HTTP controllers only), pragmatic Clean Architecture: **Controller -> Usecase -> Repository**.
- **MySQL 8.4 LTS** (`database/sql` + `go-sql-driver/mysql`, `golang-migrate` via `go:embed`) for flow storage and durable queueing.
- **`log/slog`** (JSON + `request_id`) and **Prometheus `/metrics`** (`:9090` API / `:9091` worker in Compose); static **`docs/openapi.yaml`**.
- **Docker Compose** (multi-stage distroless non-root image) + **GitHub Actions CI** (`gofmt`, `go vet`, `golangci-lint`, `-race` unit tests, `docs-check`, MySQL 8.4 integration tests).

## Known Limitations

- **At-least-once delivery:** outbound requests may be delivered more than once during worker crashes or network timeouts; fencing tokens protect DB state, while target idempotency relies on the outbound `Idempotency-Key` header.
- **`202 Accepted` means persisted, not delivered:** inspect `GET /api/v1/executions/{id}` or worker logs to confirm delivery.
- **Inbound contract (v0.1.0):** webhooks require `X-Webhook-Token` and `X-Event-ID` headers; provider-native formats (GitHub/Stripe HMAC & configurable event IDs) and DB-managed tokens arrive in `v0.2.0`.
- **Soft per-flow quota & retention window:** concurrent ingest requests may slightly exceed `ALURJET_MAX_ACTIVE_PER_FLOW` by concurrency level without row-locking the flow table; webhook deduplication spans `ALURJET_RETENTION_DAYS` (default 14 days).
- **Pre-production notice:** place AlurJet behind TLS and reverse-proxy rate limiting outside local demos, and avoid sensitive production payloads until `v0.2.0+` security hardening and full threat-model review are completed.

## Contributing and License

Contributions are welcome — see [CONTRIBUTING.md](CONTRIBUTING.md) and [SECURITY.md](SECURITY.md). Licensed under the [Apache-2.0 License](LICENSE).
