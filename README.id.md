# AlurJet

[English](README.md) | [Bahasa Indonesia](README.id.md)

> **Mesin integrasi self-hosted yang ringan untuk menghubungkan API, mentransformasi data, dan memproses event secara andal lewat workflow YAML deklaratif.**

AlurJet adalah backend open-source berbasis **Go + Fiber + MySQL 8.4** untuk menerima webhook, memvalidasi payload JSON, memetakan field sambil mempertahankan presisi angka JSON, dan mengirimkannya ke HTTP API tujuan melalui antrean MySQL durable (`FOR UPDATE SKIP LOCKED`) lengkap dengan lease fencing, retry, dead-letter, dan replay manual.

> **Status: siap rilis `v0.1.0` (M0–M4 telah diimplementasikan dan diverifikasi end-to-end).** Dirancang untuk backend engineer dan integrator yang membutuhkan pengiriman webhook at-least-once yang andal tanpa mengoperasikan Kafka atau broker terdistribusi. Target waktu onboarding: **di bawah 10 menit** dari `git clone` hingga webhook pertama terkirim lewat Docker Compose ([Panduan cepat](docs/getting-started/quickstart.md) | [Roadmap](ROADMAP.md)).

## Fitur (v0.1.0)

- Flow linear deklaratif dalam YAML (`validate? -> transform? -> HTTP POST`) dengan parser ketat, batas 64 field transform, dan pelestarian token angka JSON persis.
- Management API admin (`POST/GET/PUT /api/v1/flows`, `GET /api/v1/executions`, `GET /api/v1/executions/{id}`, `POST /api/v1/executions/{id}/replay`) dengan kontrak OpenAPI 3.1 statis ([`docs/openapi.yaml`](docs/openapi.yaml)).
- Antrean MySQL 8.4 durable (PK `BIGINT` + `public_id` UUID, `FOR UPDATE SKIP LOCKED`, `READ COMMITTED`) dengan kuota aktif lunak per flow (`429 FLOW_CAPACITY_EXCEEDED`), deduplikasi webhook berbasis SHA-256 byte mentah, serta retensi bertahap 14 hari untuk data terminal.
- Background worker dengan fencing token optimistik, pemulihan lease kedaluwarsa otomatis, backoff eksponensial + jitter ±20%, penghormatan `Retry-After` (maks `60s`), proteksi SSRF daftar blokir CIDR, dan resolusi header target `${ALURJET_FLOW_*}` saat dispatch (tidak disimpan di DB atau log).
- Kesiapan operasional: migrasi SQL tertanam (`alurjet migrate`), dukungan rahasia berbasis berkas `*_FILE`, log JSON `slog` + `X-Request-ID`, Prometheus `/metrics` & `/healthz`, `make init`, `make demo`, dan benchmark k6 yang dapat diulang ([`docs/benchmarks.md`](docs/benchmarks.md)).

**Belum termasuk di v0.1.0:** visual workflow builder, Kafka/NATS, multi-tenancy, RBAC, plugin SDK, distributed tracing, dan connector selain HTTP.

## Ilustrasi Alur

```mermaid
flowchart LR
  A[Source App] -->|Webhook| B[AlurJet API]
  B --> C[(MySQL)]
  C --> D[AlurJet Worker]
  D --> E[Validate & Transform]
  E --> F[Target HTTP API]
  D -->|Status, Retry, DLQ| C
```

## Panduan Cepat

Persyaratan: Docker dan Docker Compose (opsional: GNU Make / Git Bash). Buat rahasia lokal acak, jalankan seluruh layanan, lalu jalankan demo end-to-end:

```bash
make init
docker compose up --build -d
curl --fail http://localhost:8080/healthz
make demo
```

Tanpa `make`, salin `.env.example` ke `.env`, ganti semua placeholder rahasia (minimal 32 karakter untuk API key/token), jalankan `docker compose up --build -d`, lalu ikuti langkah rinci di [Panduan cepat](docs/getting-started/quickstart.md) (termasuk skenario retry, dead-letter, dan replay). Contoh flow: [`docs/examples/order-to-api.yaml`](docs/examples/order-to-api.yaml).

## Dokumentasi

Indeks lengkap panduan dan referensi tersedia di [`docs/README.md`](docs/README.md).

| Kebutuhan | Dokumen |
|---|---|
| Mulai dari nol dan coba flow pertama | [Panduan cepat](docs/getting-started/quickstart.md) |
| Memahami flow, status execution, retry, dan DLQ | [Pelacakan execution](docs/guides/tracking-executions.md) |
| Spesifikasi DSL YAML | [Konfigurasi flow](docs/guides/flow-configuration.md) |
| Endpoint HTTP, katalog error, dan OpenAPI | [Referensi API](docs/reference/api.md), [Error HTTP](docs/reference/errors.md), [`docs/openapi.yaml`](docs/openapi.yaml) |
| Arsitektur dan skema database | [System Design](SYSTEM_DESIGN.md) dan [Skema database](docs/reference/database.md) |
| Menyiapkan lingkungan pengembangan (termasuk Windows) | [Panduan pengembangan](docs/getting-started/development.md) |
| Hasil uji beban dan latensi | [Benchmark](docs/benchmarks.md) |
| Deployment, backup, dan pemecahan masalah | [Deployment](docs/operations/deployment.md) dan [Pemecahan masalah](docs/operations/troubleshooting.md) |
| Peta rilis dan batasan MVP | [Roadmap](ROADMAP.md) dan [Backlog setelah MVP](docs/post-mvp.md) |
| Panduan agent dan catatan keputusan | [AGENTS.md](AGENTS.md), [ADR](docs/ai/decisions.md), [Changelog](CHANGELOG.md) |

## Tech Stack

- **Go 1.23+**, **Fiber v2** (hanya di lapisan controller HTTP), Clean Architecture pragmatis: **Controller -> Usecase -> Repository**.
- **MySQL 8.4 LTS** (`database/sql` + `go-sql-driver/mysql`, `golang-migrate` via `go:embed`) untuk penyimpanan flow dan antrean durable.
- **`log/slog`** (JSON + `request_id`) dan **Prometheus `/metrics`** (`:9090` API / `:9091` worker di Compose); kontrak statis **`docs/openapi.yaml`**.
- **Docker Compose** (image multi-stage distroless non-root) + **GitHub Actions CI** (`gofmt`, `go vet`, `golangci-lint`, unit test `-race`, `docs-check`, dan tes integrasi MySQL 8.4).

## Batasan yang Diketahui

- **Pengiriman at-least-once:** request outbound dapat terkirim lebih dari sekali pada skenario crash worker atau timeout jaringan; fencing token melindungi state di database, sementara pencegahan efek ganda di target bergantung pada header outbound `Idempotency-Key`.
- **`202 Accepted` berarti tersimpan, bukan selesai terkirim:** periksa `GET /api/v1/executions/{id}` atau log worker untuk memastikan hasil pengiriman.
- **Kontrak inbound (v0.1.0):** webhook mewajibkan header `X-Webhook-Token` dan `X-Event-ID`; dukungan penyedia nyata (GitHub/Stripe HMAC & event ID fleksibel) serta token di database dijadwalkan pada `v0.2.0`.
- **Kuota lunak per flow dan jendela retensi:** ingest serentak dapat sedikit melebihi `ALURJET_MAX_ACTIVE_PER_FLOW` sesuai konkurensi tanpa lock row flow; jendela deduplikasi webhook mengikuti `ALURJET_RETENTION_DAYS` (default 14 hari).
- **Catatan pra-produksi:** pasang AlurJet di belakang TLS dan rate limit reverse proxy di luar demo lokal, dan hindari payload produksi sensitif hingga pengerasan keamanan `v0.2.0+` dan review model ancaman selesai.

## Kontribusi dan Lisensi

Kontribusi sangat terbuka — baca [CONTRIBUTING.md](CONTRIBUTING.md) dan [SECURITY.md](SECURITY.md). Proyek ini berlisensi [Apache-2.0](LICENSE).
