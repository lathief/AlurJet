# AlurJet

> **A lightweight, self-hosted integration engine for connecting APIs, transforming data, and reliably processing events through declarative workflows.**

AlurJet adalah proyek open-source berbasis **Go + Fiber + MySQL** untuk menerima webhook, memvalidasi payload JSON, mengubah field, dan mengirimkannya ke HTTP API lain. Eksekusi diproses di background, memiliki retry dan riwayat status yang bisa diperiksa.

> **Status: pengembangan aktif (Phase M0–M3 selesai; M4 rilis v0.1.0 tersisa).** Pondasi Go/Fiber, migrasi SQL tertanam (`alurjet migrate`), `/healthz`, `/metrics`, parser YAML strict & engine `validate`/`transform`, CRUD `/api/v1/flows`, webhook ingest (`POST /api/v1/webhooks/{slug}` dengan dedup & kuota lunak), background worker (`SKIP LOCKED`, fencing token, retry jitter/`Retry-After`, recovery lease, retensi 14 hari), outbound HTTP connector + SSRF CIDR defense, execution list/detail & replay API (`use_current_flow`), `mock-api`, Docker Compose, dan CI sudah tersedia. Finalisasi dokumentasi, benchmark k6, `make demo`, dan rilis `v0.1.0` dijadwalkan pada M4 ([Roadmap](ROADMAP.md)).

## Fitur MVP (target v0.1.0)

- Flow linear urutan tetap: `validate? -> transform? -> HTTP POST` lewat YAML.
- Management API untuk membuat, memperbarui, dan melihat flow.
- MySQL untuk menyimpan flow, execution sebagai antrean (`SKIP LOCKED`), riwayat percobaan, dan retensi data terminal (default 14 hari).
- Background worker dengan retry terbatas (jitter & `Retry-After`), DLQ status, dan replay manual (termasuk opsi `use_current_flow=true`).
- Admin API key dan token webhook unik per flow, dikelola lewat konfigurasi server (mendukung `*_FILE`).
- JSON logs (`slog` + `X-Request-ID`), Prometheus `/metrics`, kontrak OpenAPI statis (`docs/openapi.yaml`), unit/integration tests, Docker Compose.

**Belum termasuk:** visual builder, Kafka/NATS, multi-tenant, RBAC, plugin SDK, distributed tracing, dan connector selain HTTP.

## Ilustrasi alur

```mermaid
flowchart LR
  A[Source App] -->|Webhook| B[AlurJet API]
  B --> C[(MySQL)]
  C --> D[AlurJet Worker]
  D --> E[Validate & Transform]
  E --> F[Target HTTP API]
  D -->|Status, Retry, DLQ| C
```

## Quickstart (setelah aplikasi tersedia)

Persyaratan: Docker dan Docker Compose. Siapkan konfigurasi dan jalankan service:

```bash
cp .env.example .env
# Ganti key, token, kedua password MySQL, dan periksa origin tujuan.
docker compose up --build -d
curl --fail http://localhost:8080/healthz
```

Berikutnya ikuti [Panduan cepat](docs/getting-started/quickstart.md) untuk mengimpor flow, mengirim webhook, dan memeriksa hasilnya. Contoh flow ada di [`docs/examples/order-to-api.yaml`](docs/examples/order-to-api.yaml).

## Dokumentasi

Mulai dari [indeks dokumentasi](docs/README.md) untuk melihat panduan integrasi, referensi, dan operasional.

| Kebutuhan | Dokumen |
|---|---|
| Mulai dari nol dan coba flow pertama | [Panduan cepat](docs/getting-started/quickstart.md) |
| Memahami flow, execution, retry, dan DLQ | [Pelacakan execution](docs/guides/tracking-executions.md) |
| Menulis konfigurasi YAML | [Konfigurasi flow](docs/guides/flow-configuration.md) |
| Endpoint dan format request/response | [Referensi API](docs/reference/api.md) |
| Struktur code, database dan layer | [System Design](SYSTEM_DESIGN.md) dan [Skema database](docs/reference/database.md) |
| Menyiapkan lingkungan pengembangan (termasuk Windows) | [Panduan pengembangan](docs/getting-started/development.md) |
| Masalah umum dan solusinya | [Pemecahan masalah](docs/operations/troubleshooting.md) |
| Tahapan implementasi & batasan MVP | [Roadmap](ROADMAP.md) |
| Menyiapkan pekerjaan agent implementasi | [Paket kerja agent](docs/ai/implementation-plan.md) dan [AGENTS.md](AGENTS.md) |
| Meninjau perubahan blueprint | [Changelog](CHANGELOG.md) |
| Menilai pekerjaan setelah MVP | [Backlog setelah MVP](docs/post-mvp.md) |

## Tech stack

- Go, Fiber (HTTP controller), Clean Architecture pragmatis: **Controller -> Usecase -> Repository**.
- MySQL (flow storage dan durable queue sederhana).
- `slog` (JSON + `request_id`) dan Prometheus `/metrics` untuk observabilitas; kontrak OpenAPI statis (`docs/openapi.yaml`).
- Docker Compose untuk demo lokal; `go test` untuk testing.

## Batasan penting

- **At-least-once delivery**: request ke target dapat dikirim ulang. Gunakan `X-Event-ID` inbound dan dukungan idempotency dari target jika tersedia.
- `202 Accepted` berarti **berhasil disimpan**, belum tentu sudah terkirim ke target.
- Flow hanya step berurutan; belum ada percabangan/loop.
- Header autentikasi ke target didukung lewat `headers` dengan placeholder `${ALURJET_FLOW_*}`. Nilainya dibaca dari environment worker saat dispatch dan tidak disimpan di database.
- Kontrak inbound v0.1.0 mewajibkan header `X-Webhook-Token` dan `X-Event-ID` (penyedia seperti GitHub/Stripe didukung mulai v0.2.0). Jendela deduplikasi sama dengan masa retensi (default 14 hari).
- Jangan gunakan untuk payload sensitif/production sebelum security, backup, dan load tests selesai.

## Kontribusi dan lisensi

Panduan kontribusi dan berkas lisensi dijadwalkan pada milestone rilis. Lisensi yang direncanakan adalah **Apache-2.0**. Lihat [roadmap](ROADMAP.md).
