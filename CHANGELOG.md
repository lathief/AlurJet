# Changelog AlurJet

## [0.1.0] — 2026-12-19 (Phase M0–M4 Complete)

### Phase M4 — Docs, Benchmark, Open-Source Hygiene & Release Readiness (Task 2, Task 11)

- **Verifikasi End-to-End & Benchmark k6 (`benchmarks/webhook_ingest.js`, `docs/benchmarks.md`):**
  - Verifikasi Quickstart bersih dari volume Docker Compose kosong (migrasi `go:embed`, import flow, webhook ingest `202`, pengiriman `mock-api`, retry `fail_once`, `always_fail` → `dead_letter`, replay dengan pewarisan `Idempotency-Key`, `/metrics` API `:9090` & worker `:9091`, dan graceful stop `1.0s`).
  - Benchmark k6 (`grafana/k6:0.54.0`) untuk profil steady-state (`20 req/s` × `30s`: 601/601 `202`, `p95 = 81.22ms`, 0 hilang) dan burst (`80 req/s` × `15s`: 546 `202` + 634 `429 FLOW_CAPACITY_EXCEEDED`, 0 error tak terduga, 546/546 tuntas terkirim).
  - Membatasi riwayat in-memory `cmd/mockapi` (`maxReceivedHistory = 1000`) agar aman selama benchmark panjang dalam batas `mem_limit: 128m`.
- **Otomasi Developer & CI (`Makefile`, `scripts/`, `.github/workflows/ci.yml`):**
  - Menambahkan `make init` (`scripts/init-env.sh`), `make demo` (`scripts/demo.sh`), `make benchmark`, dan `make docs-check` (`scripts/docscheck` + unit test) yang juga dijalankan di CI untuk memverifikasi paritas heading/blok kode README dua bahasa dan validitas seluruh tautan Markdown lokal.
- **Dokumentasi Dua Bahasa, Penyelarasan & Hygiene Open-Source:**
  - Menyediakan README dua bahasa (`README.md` Inggris dan `README.id.md` Indonesia), menyelaraskan `docs/openapi.yaml` (`0.1.0`), `docs/reference/{api,errors,configuration}.md`, `docs/getting-started/*`, `docs/guides/*`, `docs/operations/*` (termasuk perintah backup/restore MySQL dan peringatan pertumbuhan data), dan menghapus label rancangan/belum siap pada panduan yang telah lulus uji.
  - Menambahkan `LICENSE` (Apache-2.0), `CONTRIBUTING.md`, `SECURITY.md`, serta `.github/ISSUE_TEMPLATE/{bug_report,feature_request}.md`.

### 2026-12-17 — Phase M3: Reliability & Operations (Task 10)

- **Execution Inspection & Replay API (`internal/controllers/execution_controller.go`, `internal/usecases/execution_query.go`):**
  - Endpoint `GET /api/v1/executions` dengan filter `flow` (slug tak dikenal mengembalikan `200` `data: []`, ADR-009), `status` (termasuk status turunan `retry_scheduled` vs `pending` disjoin, ADR-007), `event_id`, dan paginasi `page`/`limit` urut `created_at DESC, id DESC`.
  - Endpoint `GET /api/v1/executions/{id}` berbasis `public_id` (UUID v4) dengan self-join parent `replayed_from_id` (UUID) dan `attempt_history` terurut tanpa membocorkan payload, hasil transform, header, atau token.
  - Endpoint `POST /api/v1/executions/{id}/replay` dari status `dead_letter` dengan `Idempotency-Key`, query opsional `?use_current_flow=true|false` (ADR-008), deduplikasi sebelum kuota lunak per flow (`429 FLOW_CAPACITY_EXCEEDED` + `Retry-After: 5`), dan pewarisan `outbound_idempotency_key` asal.
- **Perbaikan Routing Middleware Fiber (`internal/controllers/server.go`):** Membatasi `AdminAuthMiddleware` langsung pada rute `/api/v1/flows*` dan `/api/v1/executions*` agar prefix grup `/api/v1` Fiber tidak mencegat `POST /api/v1/webhooks/:slug`, serta menambahkan `error_code` ke log JSON request HTTP.
- **Retensi Data Terminal (`internal/worker/runner.go`, `internal/repositories/mysql/execution_repository.go`):** Menambahkan job retensi bertahap (`ALURJET_RETENTION_DAYS`, default `14`, `0` menonaktifkan, batch `LIMIT 500`) di worker yang menghapus execution terminal (`succeeded`, `dead_letter`) memakai waktu MySQL `UTC_TIMESTAMP(3)` tanpa menyentuh `pending`/`running` (cascade `execution_attempts`, `SET NULL` pada `replayed_from_id` anak).
- **Suite Tes Integrasi Reliabilitas MySQL 8.4 (`tests/integration/reliability_m3_test.go`):** Menguji retry berulang (`408`/`429`/`500`/`503`/timeout/transport + `Retry-After` cap `60s`), rollback claim, batas expiry tepat (`lease_until == db_now`) & lock-wait melewati expiry dengan row lock MySQL, crash pada attempt terakhir & 4 worker recovery serentak (`SKIP LOCKED`), replay `use_current_flow=false/true` & dedup serentak, retensi + `ON DELETE SET NULL`, serta metrik `oldest_ready_age_seconds` dan ingest/worker serentak.
- **Kontrak OpenAPI:** Menambahkan `/api/v1/executions`, `/api/v1/executions/{id}`, dan `/api/v1/executions/{id}/replay` ke `docs/openapi.yaml` (`0.1.0-m3`).

### 2026-12-15 — Phase M2: Webhook & Worker (`ALJ-05` s.d. `ALJ-08`)

- **Webhook Ingestion, Deduplikasi & Kuota Lunak (`ALJ-05`):** Endpoint `POST /api/v1/webhooks/{slug}` mengikuti urutan validasi ketat (token terikat slug `401` → `Content-Type` `application/json` `415` → ukuran body `413` → `X-Event-ID` `400` → validasi JSON UTF-8 objek tunggal, depth ≤ 64, tanpa key duplikat + native Go fuzz test `FuzzValidateWebhookJSON` → cek flow `404` → deduplikasi SHA-256 byte mentah `202`/`409` → kuota aktif lunak `429` dengan `Retry-After: 5`).
- **Outbound HTTP Connector & SSRF Defense (`ALJ-06`):** Pemeriksaan batas `ALURJET_MAX_OUTBOUND_BYTES`, validasi ulang origin aktif & HTTPS (dengan pengecualian tunggal `ALURJET_DEV_PRIVATE_ORIGIN`), resolusi template `headers` saat dispatch tanpa menyimpan/log secret (ADR-003), daftar blokir CIDR eksplisit (termasuk normalisasi IPv4-mapped IPv6) pada DNS filter + `net.Dialer.Control`, penolakan redirect & proxy env, batas header respons, penutupan body tanpa dibaca, dan parsing `Retry-After` pada `429`/`503` (cap `60s`, ADR-009).
- **Worker Claim, Fencing Token, Retry & Lease Recovery (`ALJ-07`, `ALJ-08`):** Query claim `id`-only `SELECT ... FOR UPDATE SKIP LOCKED` (memakai `ix_exec_ready` tanpa filesort), polling adaptif, `ProcessExecution` dengan anggaran waktu monotonic `ALURJET_WORKER_ATTEMPT_TIMEOUT`, finalisasi *fencing token* optimistik (`ErrLostLease`), backoff eksponensial + jitter ±20%, pembaruan metrik Prometheus antrean, recovery lease minimum saat startup & berkala, *wiring* `alurjet api`/`worker`, serta suite tes integrasi MySQL 8.4 (`tests/integration/webhook_ingest_test.go`, `tests/integration/worker_m2_test.go`).
- **Kontrak OpenAPI:** Menambahkan endpoint `POST /api/v1/webhooks/{slug}` dan skema `WebhookIngestResponse` ke `docs/openapi.yaml` (`0.1.0-m2`).

### 2026-12-10 — Phase M1: Flow Management (`ALJ-03`, `ALJ-04`)

- **Parser YAML Strict & Compiler (`internal/engine`):** Parsing ketat (`gopkg.in/yaml.v3`, `KnownFields(true)`, menolak anchor/alias, dokumen ganda, dan key duplikat), validasi DSL urutan tetap maksimal 1 `validate` → 1 `transform` → 1 `http` (ADR-009) dengan lokasi error, resolusi URL `${ALURJET_FLOW_*}` terhadap `ALURJET_ALLOWED_ORIGINS` & `ALURJET_DEV_PRIVATE_ORIGIN`, serta validasi template `headers` tanpa menyimpan secret di definisi terkompilasi (ADR-003).
- **DSL Runner (`validate`/`transform`):** Eksekusi validasi field `required` dan pemetaan hingga 64 field (`$.field`, `$.nested.field`) berbasis `json.RawMessage` yang mempertahankan presisi token angka JSON (`9007199254740993`, `0.123456789012345678901`) tanpa konversi `float64`.
- **Flow Management API & MySQL Repository:** Endpoint `POST/GET /api/v1/flows` dan `GET/PUT /api/v1/flows/{slug}` dengan `AdminAuthMiddleware` (*constant-time comparison*), validasi `Content-Type` (`application/yaml`, opsional `charset=utf-8`), batas `ALURJET_MAX_FLOW_YAML_BYTES`, repository MySQL + tes integrasi `mysql:8.4.3`, dan pembaruan `docs/openapi.yaml`.

### 2026-12-10 — Phase M0: Foundation (`ALJ-01`, `ALJ-02`)

- **Modul & CLI:** Inisialisasi `go.mod` (`github.com/lathief/AlurJet`), subcommand `alurjet api|worker|migrate|healthcheck`, manual DI, dan graceful shutdown (`ALURJET_SHUTDOWN_TIMEOUT`).
- **Konfigurasi & Observabilitas:** Loader & validator konfigurasi ketat (dukungan `*_FILE`, normalisasi origin, batas secret ≥ 32 karakter), server Fiber v2 dengan `X-Request-ID`, `slog` JSON, amplop error standar, `/healthz` (cek koneksi DB + status `schema_migrations` tidak dirty), dan Prometheus `/metrics` pada `ALURJET_METRICS_ADDR` (`:9090`).
- **Migrasi & Infrastruktur:** Migrasi SQL tertanam (`go:embed`, `migrations/000001_initial_schema.{up,down}.sql` sesuai DDL v2 ADR-007), tes integrasi MySQL (`tests/integration/migration_test.go`), `cmd/mockapi` (`success`/`fail_once`/`always_fail` + `/_received`), multi-stage distroless non-root `Dockerfile`, `docker-compose.yml` (`mysql:8.4.3`, `stop_grace_period: 30s`), `docker-compose.test.yml`, `Makefile`, `.golangci.yml`, `docs/openapi.yaml` awal, dan GitHub Actions CI.

## Unreleased — Perubahan blueprint

Entri ini mencatat perubahan dokumen dan kontrak rancangan yang tersedia di folder ini. Status rilis runtime menunggu implementasi dan verifikasi.

### 2026-11-26 — Penyesuaian dari review lanjutan (backend, principal, DevOps)

- Mencatat [ADR-007](docs/ai/decisions.md): PK `BIGINT` dengan `public_id`, status tersimpan `pending` tunggal (`retry_scheduled` menjadi status turunan), dan kuota lunak. ADR-004 digantikan.
- Menambahkan bagian "Penyesuaian dari review lanjutan" di [review multi-peran](docs/ai/review-multi-peran.md): 16 perubahan rencana, daftar yang dihapus, dan keputusan yang belum diambil. Task 1, 3, 4, 5, 8, 17, 19, 20, dan 23 disesuaikan.
- Menambahkan batasan fencing token, jendela dedup, dan perkiraan kebutuhan data. Memetakan kartu ALJ ke Task dan menetapkan ROADMAP.md sebagai sumber kebenaran rencana.
- Desain, skema (`database.md`), kontrak API, dan kode belum diubah. Penyelarasannya adalah Task 1.

### 2026-11-26 — Review multi-peran dan peta rilis sampai v1.0

- Mencatat review multi-peran dan peta rilis sampai v1.0 di [review multi-peran](docs/ai/review-multi-peran.md), dengan ringkasan di [ROADMAP.md](ROADMAP.md#peta-rilis-sampai-v10).
- Mengubah keputusan: `flow_versions` dibatalkan, kuota per flow menjadi lunak, dan terjemahan dokumen kunci ditunda ke v1.0.
- Menyelaraskan [review portofolio](docs/ai/review-portofolio.md) dan [catatan wawancara](docs/ai/interview-notes.md) dengan keputusan tersebut.
- Desain, skema, kontrak API, dan kode belum diubah. Penerapannya dimulai dari Task 1.

### 2026-11-26 — Penutupan celah dokumen awal

- Menerapkan paket hemat ([ADR-002](docs/ai/decisions.md)): `ALURJET_ACTIVE_HIGH_WATERMARK`, `503 SYSTEM_BACKPRESSURE`, dan anggaran byte per transform ditunda ke [backlog pasca-MVP](docs/post-mvp.md). Batas ukuran kini berupa payload masuk, maksimum 64 field transform, dan body final. Entri di bawah yang menyebut ambang global atau anggaran per transform sudah digantikan.
- Menambahkan `headers` pada step `http` dengan resolusi saat dispatch ([ADR-003](docs/ai/decisions.md)) dan fixture [order-to-api-auth.yaml](docs/examples/order-to-api-auth.yaml).
- Menambahkan [referensi database](docs/reference/database.md) dengan DDL dan ERD, katalog error HTTP dan error attempt lengkap, kontrak response flow, paginasi, dan format waktu.
- Menetapkan toolchain dan konvensi koding ([ADR-005](docs/ai/decisions.md)), [panduan pengembangan](docs/getting-started/development.md) termasuk Windows, serta variabel konfigurasi baru (concurrency worker, recovery, shutdown, pool koneksi, batas YAML).
- Mendokumentasikan `/healthz` yang memeriksa DB, graceful shutdown, dukungan multi-instance, rate limit dan rotasi token, serta backup dan pertumbuhan data.
- Memecah kartu kerja agent menjadi ALJ-00 sampai ALJ-08, memisahkan Quickstart M2 dari M3, dan mengubah catatan keputusan menjadi format ADR.

- Menyederhanakan M2 ([ADR-006](docs/ai/decisions.md)): tanpa penolakan DNS campuran terpisah dan tanpa healthcheck worker, tes M2 dibatasi pada bukti inti dan sisanya pindah ke M3. Jadwal menjadi M2 minggu 3–5, M3 minggu 6–7, M4 minggu 8. Module path ditetapkan `github.com/lathief/AlurJet`.

### Fondasi dan kontrak rancangan

- Memperjelas antrean MySQL, transaksi claim dan attempt, pemeriksaan lease setelah lock dengan waktu MySQL, recovery pada attempt terakhir, dan klasifikasi retry HTTP termasuk `408`.
- Membatasi flow pada satu HTTP POST terakhir. Menetapkan deduplikasi webhook berdasarkan ID dan byte body, snapshot terkompilasi, serta replay dengan key request tersendiri dan outbound key yang diwarisi.
- Merinci kebijakan origin dan IP tujuan, penolakan redirect, pengecualian mock lokal, dan skenario demo retry serta replay.

### Dokumentasi dan verifikasi blueprint

- Menata dokumentasi menjadi panduan instalasi dan quickstart, panduan integrasi, referensi, operasional, contoh, serta FAQ.
- Menyelaraskan path YAML dan JSON di `docs/examples/`, tautan, dan contoh cURL.
- Menetapkan `available_at` dari MySQL untuk webhook baru dan replay, serta kontrak agar angka JSON berpresisi tinggi tetap utuh hingga outbound POST.

- Menyelaraskan M2 dengan finalisasi retry yang atomik dan recovery lease minimum. Verifikasi retry berulang, recovery serentak, serta replay ada di M3.
- Mengikat token webhook ke slug dan membatasi byte keluaran setiap transform sebelum alokasi serta pengiriman.
- Menambahkan kuota execution per flow, ambang global, dan batas header respons HTTP target.
- Memperjelas bahwa tes presisi membandingkan token angka body POST tanpa konversi `float64`.

- Menetapkan penolakan nama field JSON berulang sebelum deduplikasi dan penyimpanan.
- Menentukan fixture HTTP integrasi khusus untuk respons `400`, dengan mode mock Compose tetap untuk demo `200` dan `500`.

- Menetapkan bootstrap Compose dengan satu sumber konfigurasi MySQL dan startup API/worker setelah migrasi sukses.
- Menambahkan batas byte JSON outbound dan kegagalan permanen sebelum koneksi untuk hasil yang melebihinya.

### Penyiapan kerja agent

- Menambahkan [kartu tugas awal](docs/ai/implementation-plan.md), [matriks verifikasi](docs/ai/verification.md), [catatan keputusan](docs/ai/decisions.md), dan [format handoff](docs/ai/worklog.md).
- Menambahkan [backlog setelah MVP](docs/post-mvp.md) dengan prasyarat, pemicu, dan kriteria selesai per kandidat.

Lihat [desain sistem](SYSTEM_DESIGN.md) untuk kontrak lengkap dan [roadmap](ROADMAP.md) untuk status tahapan implementasi.
