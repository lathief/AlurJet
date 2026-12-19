# Handoff implementasi AlurJet

Catat satu entri per pekerjaan. Gunakan ID kartu atau issue, dan sertakan commit jika tersedia. Tandai hasil sebagai `LULUS`, `GAGAL`, atau `BELUM DIJALANKAN` sesuai bukti. Sertakan alasan dan prasyarat untuk pemeriksaan yang tertunda.

## Entri awal — Paket kerja agent

- **Status:** dokumen perencanaan disiapkan. Implementasi runtime belum dimulai di snapshot ini.
- **Perubahan:** kartu tugas awal, skenario verifikasi, catatan keputusan, changelog blueprint, dan backlog setelah MVP.
- **Verifikasi dokumentasi:** pemeriksaan PowerShell lulus untuk 148 tautan relatif, struktur Markdown, dan tiga kartu tugas awal.
- **Verifikasi runtime:** belum dijalankan. Server dan suite pengujian belum tersedia.
- **Tugas terdekat:** [ALJ-01 — Fondasi API dan lingkungan demo](implementation-plan.md).

## Review lanjutan — Kontrak worker dan tes penerimaan

- **Status:** pembaruan blueprint selesai.
- **Verifikasi dokumentasi:** Dokumen M2/M3 dan kriteria finalisasi dicocokkan. Matriks tes presisi memeriksa token angka pada POST tanpa konversi float64. Pemeriksaan tautan dan keberadaan fixture cURL lulus.
- **Verifikasi runtime:** belum dijalankan karena suite dan runtime belum tersedia.
- **Tugas berikutnya:** kartu fondasi yang tercantum pada entri awal.

## Review tiga proyek — batas transform, recovery, dan autentikasi

- **Kontrak** — anggaran byte berlaku pada setiap transform dan hasil akhir. Recovery minimum pindah ke M2. Token webhook terikat slug melalui `ALURJET_WEBHOOK_TOKENS_JSON`. Blueprint, template konfigurasi, panduan integrasi, roadmap, dan skenario uji sudah diselaraskan.
- **Bukti** — pemeriksaan Python dan `bash -n` lulus untuk 148 tautan, contoh Bash/JSON, fixture event, dan binding token pada slug demo.
- **Tahap berikutnya** — ALJ-01 untuk fondasi. Tes crash worker, isolasi token, dan konsumsi memori mengikuti runtime M2.

## Review lanjutan — kapasitas antrean dan respons target

- **Kontrak** — dedup mendahului kuota ketat per flow dan ambang operasional global. Worker memakai header respons berbatas serta klasifikasi berdasarkan status. Body ditutup tanpa pembacaan aplikasi. Webhook menerapkan kuota di M2 dan replay memakainya di M3.
- **Bukti** — pemeriksaan Python dan `bash -n` mencakup 148 tautan lokal, contoh Bash/JSON, dan kecocokan tiga variabel baru antara blueprint, template, serta referensi konfigurasi.
- **Berikutnya** — ALJ-01. Uji antrean penuh, replay idempoten, dan respons target lambat setelah runtime tersedia.

> Catatan: empat entri di atas dibuat sebelum format tanggal dan ID tugas diwajibkan, sehingga tidak memuat keduanya. Angka "148 tautan" pada entri lama adalah hasil saat itu dan sudah tidak berlaku. Entri baru mengikuti format di bawah.

## 2026-11-26 — ALJ-00 Penutupan celah dokumen

- **Tujuan dan status:** selesai. Menutup celah dokumen awal sebelum kode ditulis dan menerapkan paket hemat.
- **Berkas:** branch `docs/perbaikan-dokumen-awal`. Diubah: `AGENTS.md`, `SYSTEM_DESIGN.md`, `ROADMAP.md`, `README.md`, `CHANGELOG.md`, `.env.example`, `docs/ai/*`, `docs/post-mvp.md`, `docs/reference/{api,errors,configuration}.md`, `docs/guides/{flow-configuration,sending-webhooks}.md`, `docs/getting-started/{installation,quickstart}.md`, `docs/operations/*`. Baru: `docs/reference/database.md`, `docs/getting-started/development.md`, `docs/examples/order-to-api-auth.yaml`. Dihapus: `docs/ai/review-gap-dokumentasi.md`.
- **Perintah yang dijalankan dan hasil:**
  - Pemeriksaan tautan relatif dan anchor dengan skrip Node pada seluruh `*.md`: 218 tautan, 0 rusak.
  - Pemeriksaan kecocokan variabel `.env.example` dengan `configuration.md`: semua cocok. Satu-satunya variabel yang hanya ada di dokumen adalah `ALURJET_ACTIVE_HIGH_WATERMARK`, yang sengaja disebut sebagai fitur yang ditunda.
  - DDL dari `database.md` diterapkan pada `mysql:8.4` (8.4.13) sekali pakai: tiga tabel terbentuk tanpa error. `event_id` `Order-1` dan `order-1` sama-sama diterima, duplikat `Order-1` ditolak (`ERROR 1062`, unique key `uq_exec_flow_event`), status di luar daftar ditolak (`ERROR 3819`, `ck_exec_status`), dan `SELECT ... FOR UPDATE SKIP LOCKED` dapat dijalankan pada query bentuk claim.
- **Pemeriksaan tertunda:** perilaku `SKIP LOCKED` di bawah konkurensi (dua transaksi) belum diuji, dan dokumentasi resmi MySQL 8.4 tentang locking reads tidak dapat diambil (timeout). Uji pada kartu ALJ-07. Fixture YAML baru belum diparse oleh parser nyata karena belum ada kode. Semua perintah curl dan Compose pada dokumen masih target.
- **Keputusan yang berubah:** [ADR-002 sampai ADR-005](decisions.md).
- **Risiko terbuka:** `docker-compose.yml`, `Dockerfile`, `migrations/`, `LICENSE`, `CONTRIBUTING.md`, dan `SECURITY.md` belum ada (dijadwalkan di ALJ-02 dan M4). Estimasi jadwal 6–8 minggu belum divalidasi ulang setelah pemangkasan.
- **Tugas berikutnya:** [ALJ-01](implementation-plan.md) (fondasi Go, konfigurasi, `/healthz`). Prasyarat: Go 1.23+ terpasang.

## 2026-11-26 — Catat review multi-peran dan peta rilis v1.0

- **Tujuan dan status:** selesai. Mencatat hasil review multi-peran dan rencana v0.1.0 sampai v1.0, serta menyelaraskan dokumen review yang ada. Hanya perubahan Markdown. Desain, skema, API, `AGENTS.md`, `.env.example`, dan kode **tidak diubah**.
- **Berkas:** branch `docs/perbaikan-dokumen-awal` (identik dengan `master` saat mulai, karena PR #2 sudah di-merge). Baru: `docs/ai/review-multi-peran.md`. Diubah: `docs/ai/review-portofolio.md`, `docs/ai/interview-notes.md`, `ROADMAP.md`, `docs/README.md`, `CHANGELOG.md`, dan worklog ini. Belum di-commit.
- **Perintah yang dijalankan dan hasil:** pemeriksaan tautan relatif dan anchor dengan skrip Node sementara (sudah dihapus) pada 31 berkas `.md`: 259 tautan, 0 rusak. Pencarian `flow_versions` dan `flow_version_id`: tersisa hanya sebagai catatan pembatalan.
- **Pemeriksaan tertunda:** tidak ada klaim baru yang terbukti. Hanya DDL v1 pada MySQL 8.4.13 yang terbukti (lihat entri ALJ-00). `EXPLAIN` query claim, perilaku `SKIP LOCKED` konkuren, kuota lunak, dan semua metrik masih **Rancangan**.
- **Keputusan yang berubah:** `flow_versions` dibatalkan, kuota per flow lunak, terjemahan dokumen kunci ditunda ke v1.0. ADR-007 sampai ADR-010 belum ditulis di [decisions.md](decisions.md).
- **Risiko terbuka:** `database.md`, `SYSTEM_DESIGN.md`, `api.md`, `AGENTS.md`, dan `.env.example` masih memakai skema v1 dan kuota ketat sampai Task 1. Estimasi sekitar 16 minggu belum divalidasi.
- **Tugas berikutnya:** Task 1 pada [rencana 25 task](review-multi-peran.md#rencana-25-task): selaraskan desain dengan keputusan sederhana. Prasyarat: persetujuan pemilik proyek untuk mengubah dokumen desain.

## 2026-11-26 — Penyesuaian dari review lanjutan (backend, principal, DevOps)

- **Tujuan dan status:** selesai. Mencatat penyesuaian rencana dari review lanjutan. Hanya perubahan Markdown. `SYSTEM_DESIGN.md`, `database.md`, `api.md`, `AGENTS.md`, `.env.example`, dan kode **tidak diubah**.
- **Berkas:** branch `docs/penyesuaian-review-lanjutan` (dari `master` setelah PR #3). Diubah: `docs/ai/decisions.md` (ADR-007 baru, ADR-004 digantikan), `docs/ai/review-multi-peran.md`, `docs/ai/interview-notes.md`, `docs/ai/implementation-plan.md`, `ROADMAP.md`, `CHANGELOG.md`, dan worklog ini. Belum di-commit.
- **Perintah yang dijalankan dan hasil:** pemeriksaan tautan relatif dan anchor dengan skrip Node sementara (sudah dihapus). Hasil: 31 berkas `.md`, 278 tautan, 0 rusak, dan heading ADR-007 ada.
- **Pemeriksaan tertunda:** tidak ada klaim baru yang terbukti. `EXPLAIN` claim tanpa filesort, `SKIP LOCKED` konkuren, status `pending` tunggal, dan kuota lunak masih **Rancangan**. DDL baru belum dijalankan. DDL di `database.md` masih v1 (UUID sebagai PK, status `retry_scheduled`).
- **Keputusan yang berubah:** [ADR-007](decisions.md). Tiga hal masih belum diputuskan: validasi sinkron `required`, replay dengan key baru, dan `ALURJET_DEV_PRIVATE_ORIGIN` versus flag demo.
- **Risiko terbuka:** desain dan referensi lain (`SYSTEM_DESIGN.md` §4–5, `database.md`, `api.md`, `errors.md`, `tracking-executions.md`, `troubleshooting.md`, `monitoring.md`, `verification.md`) masih memakai skema dan status lama sampai Task 1. Daftar milestone M0–M4 di ROADMAP.md belum mencerminkan semua penyesuaian.
- **Tugas berikutnya:** Task 1 pada [rencana 25 task](review-multi-peran.md#rencana-25-task). Prasyarat: persetujuan pemilik proyek untuk mengubah dokumen desain.

## 2026-11-26 — Catat review `master`, `.gitignore`, dan ADR-008

- **Tujuan dan status:** selesai. Mencatat review ketiga atas dokumen di `master`, membuat `.gitignore` dan `.gitattributes`, dan menulis ADR-008 (replay dengan flow terkini). `SYSTEM_DESIGN.md`, `database.md`, `api.md`, `AGENTS.md`, `.env.example`, dan kode **tidak diubah**.
- **Berkas:** branch `docs/catat-review-master` (dari `master` di commit `30f3a1f`). Baru: `.gitignore`, `.gitattributes`. Diubah: `docs/ai/decisions.md` (ADR-008), `docs/ai/review-multi-peran.md` (bagian "Review `master`"), `docs/ai/review-portofolio.md` (penomoran ADR yang direncanakan bergeser: operabilitas ADR-009, bahasa ADR-010, batasan ADR-011), dan worklog ini. Belum di-commit.
- **Perintah yang dijalankan dan hasil:** `git check-ignore -v` mengonfirmasi `.env`, `.env.local`, dan `.kiro/` diabaikan sementara `.env.example` tidak. `git status` setelah `.gitattributes` hanya menampilkan berkas yang memang diubah, jadi tidak ada berkas lama yang berubah karena normalisasi akhir baris. Pemeriksaan tautan dan anchor pada 31 berkas `.md` (folder `.kiro` dikecualikan): 287 tautan, 0 rusak.
- **Pemeriksaan tertunda:** sepuluh pertentangan antar-dokumen di review `master` belum diselesaikan. ADR-008 belum tercermin di `api.md`, desain §5, `verification.md`, dan `quickstart.md`.
- **Keputusan yang berubah:** [ADR-008](decisions.md). Masih terbuka: validasi `required` sinkron, replay dengan outbound key baru, dan `ALURJET_DEV_PRIVATE_ORIGIN` versus flag demo.
- **Risiko terbuka:** aturan prioritas di `AGENTS.md` masih menyebut desain di atas ADR, bertentangan dengan `implementation-plan.md`. Belum diubah karena di luar lingkup pekerjaan ini.
- **Tugas berikutnya:** balik aturan prioritas di `AGENTS.md`, lalu Task 1 pada [rencana 25 task](review-multi-peran.md#rencana-25-task).

## 2026-12-09 — Penyelarasan pra-implementasi (Task 1 & ADR-009)

- **Tujuan dan status:** selesai (docs-only). Menutup seluruh temuan audit pra-implementasi (Principal, Backend, DevOps), membalik aturan prioritas di `AGENTS.md` (ADR di atas desain), mencatat [ADR-009](decisions.md), dan menyelaraskan seluruh dokumen utama terhadap ADR-007, ADR-008, dan ADR-009.
- **Berkas:** branch `docs/pre-dev-spec-refinement` (dari `master` di commit `3dea359`). Diubah: `AGENTS.md`, `SYSTEM_DESIGN.md`, `ROADMAP.md`, `README.md`, `.env.example`, `docs/README.md`, `docs/ai/{decisions,implementation-plan,review-multi-peran,verification,worklog}.md`, `docs/reference/{database,configuration,api,errors}.md`, `docs/guides/{flow-configuration,sending-webhooks,tracking-executions}.md`, `docs/getting-started/{development,quickstart}.md`, `docs/operations/{deployment,monitoring,security,troubleshooting}.md`, dan `docs/faq.md`.
- **Perintah yang dijalankan dan hasil:** verifikasi tautan relatif Markdown, validasi sintaks diagram Mermaid, dan pencocokan variabel `.env.example` terhadap `configuration.md` (lihat laporan PR).
- **Pemeriksaan tertunda:** DDL v2 pada `docs/reference/database.md` (PK `BIGINT` + `public_id`, 4 status, indeks baru, `ON DELETE`) belum dijalankan pada instance `mysql:8.4` karena perubahan ini murni dokumentasi; verifikasi runtime dijadwalkan sebagai langkah pertama ALJ-02 sebelum migrasi dikunci.
- **Keputusan yang berubah:** [ADR-009](decisions.md) ditambahkan; [ADR-007](decisions.md) dan [ADR-008](decisions.md) berstatus diterapkan di desain.
- **Risiko terbuka:** `docs/openapi.yaml`, `go.mod`, `Dockerfile`, `docker-compose.yml`, dan `migrations/` belum dibuat (dimulai pada ALJ-01 dan ALJ-02).
- **Tugas berikutnya:** merge PR `docs/pre-dev-spec-refinement`, lalu mulai [ALJ-01](implementation-plan.md) (fondasi Go, konfigurasi, `/healthz`, `/metrics`, `X-Request-ID`, CI).

## 2026-12-10 — Phase M0: Foundation (`ALJ-01`, `ALJ-02`)

- **Tujuan dan status:** selesai di branch `feat/m0-foundation`. Membangun pondasi Go/Fiber, konfigurasi, `/healthz`, `/metrics`, migrasi SQL tertanam DDL v2, mock receiver, Dockerfile/Compose, dan CI.
- **Berkas:** `go.mod`, `go.sum`, `Makefile`, `.golangci.yml`, `Dockerfile`, `.dockerignore`, `docker-compose.yml`, `docker-compose.test.yml`, `.github/workflows/ci.yml`, `cmd/alurjet/main.go`, `cmd/mockapi/{main,main_test}.go`, `internal/{config,controllers,domain,metrics,repositories/mysql,usecases,worker}/*`, `migrations/{embed.go,000001_initial_schema.up.sql,000001_initial_schema.down.sql}`, `tests/integration/migration_test.go`, `docs/openapi.yaml`, `README.md`, `ROADMAP.md`, `CHANGELOG.md`, `docs/ai/implementation-plan.md`, dan worklog ini.
- **Perintah yang dijalankan dan hasil:**
  - `gofmt -l .`: LULUS (0 berkas tidak terformat).
  - `go vet ./...` dan `go vet -tags=integration ./tests/integration/...`: LULUS.
  - `go test -race -count=1 ./...`: LULUS (seluruh 5 paket tes lulus tanpa data race).
  - `go test -tags=integration -v -race -count=1 ./tests/integration/...` pada `mysql:8.4.3` (`docker-compose.test.yml`): LULUS (`TestMigrationsAndDDLConstraints`, 0.12s — memverifikasi DDL v2, no-op restart, case-sensitive `event_id`, `1062` duplikat, `3819` CHECK 4 status, dan deteksi migrasi dirty).
  - `go build ./cmd/alurjet` dan `go build ./cmd/mockapi`: LULUS.
  - `docker compose --env-file .env.example config --quiet` dan `docker compose -f docker-compose.test.yml config --quiet`: LULUS.
  - Pemeriksaan batas layer (`go list`): `internal/usecases` dan `internal/domain` bersih dari Fiber/MySQL; Fiber hanya di `internal/controllers`.
  - Pemeriksaan tautan Markdown: 345 tautan, 0 rusak; 32 variabel `.env.example` cocok 100% dengan `configuration.md`.
- **Pemeriksaan tertunda:** `golangci-lint` lokal belum terpasang (akan berjalan via `golangci/golangci-lint-action@v7` pada GitHub Actions CI); `docker compose up --build -d` penuh (stack 5 kontainer) dapat dijalankan lokal atau dicek saat demo.
- **Keputusan yang berubah:** tidak ada; mengikuti ADR-005, ADR-007, dan ADR-009.
- **Risiko terbuka:** pastikan CI job `lint-and-unit` dan `integration` hijau pada PR sebelum merge ke `master`.
- **Tugas berikutnya:** merge PR `feat/m0-foundation`, lalu mulai Phase M1 (`ALJ-03`, `ALJ-04` — parser YAML strict, engine `validate`/`transform`, dan CRUD Flow API).

## 2026-12-10 — Phase M1: Flow Management (`ALJ-03`, `ALJ-04`)

- **Tujuan dan status:** selesai di branch `feat/m1-flow-management`. Mengimplementasikan parser YAML strict, compiler DSL `1+1+1`, engine `validate`/`transform` presisi tinggi, Flow MySQL repository, Flow usecase, admin auth middleware, dan REST API `/api/v1/flows`.
- **Berkas:** `go.mod`, `go.sum`, `cmd/alurjet/main.go`, `internal/config/flowenv.go`, `internal/domain/flow.go`, `internal/engine/{parser,parser_test,runner,runner_test}.go`, `internal/repositories/mysql/flow_repository.go`, `internal/usecases/{flow,flow_test}.go`, `internal/controllers/{middleware,flow_controller,flow_controller_test,server,server_test}.go`, `tests/integration/flow_repository_test.go`, `docs/openapi.yaml`, `README.md`, `ROADMAP.md`, `CHANGELOG.md`, `docs/ai/implementation-plan.md`, dan worklog ini.
- **Perintah yang dijalankan dan hasil:**
  - `gofmt -l .`: LULUS (0 berkas tidak terformat).
  - `go vet ./...` dan `go vet -tags=integration ./tests/integration/...`: LULUS.
  - `go test -race -count=1 ./...`: LULUS (seluruh 6 paket tes lulus tanpa data race, termasuk fixture `order-to-api.yaml` & `order-to-api-auth.yaml` dan tes presisi angka JSON).
  - `go test -tags=integration -v -race -count=1 ./tests/integration/...` pada `mysql:8.4.3` (`docker-compose.test.yml`): LULUS (`TestFlowRepository_CRUD` 0.11s & `TestMigrationsAndDDLConstraints` 0.11s).
  - `go build ./cmd/alurjet` & pemeriksaan batas layer (`go list`): LULUS (`internal/usecases` bersih dari Fiber/MySQL).
- **Pemeriksaan tertunda:** `golangci-lint` lokal belum terpasang (dijalankan otomatis via `golangci/golangci-lint-action@v7` di CI pada PR).
- **Keputusan yang berubah:** tidak ada; mematuhi ADR-003, ADR-005, ADR-007, dan ADR-009.
- **Risiko terbuka:** pastikan CI job `lint-and-unit` dan `integration` hijau pada PR sebelum merge ke `master`.
- **Tugas berikutnya:** merge PR `feat/m1-flow-management`, lalu mulai Phase M2 (`ALJ-05` s.d. `ALJ-08` — webhook ingest, dedup, fuzz test, worker `SKIP LOCKED`, HTTP connector SSRF, fencing token, dan recovery minimum).

## 2026-12-15 — Phase M2: Webhook & Worker (`ALJ-05` s.d. `ALJ-08`)

- **Tujuan dan status:** selesai di branch `feat/m2-webhook-worker`. Mengimplementasikan webhook ingestion + deduplikasi + kuota lunak + native Go fuzz test (`ALJ-05`), outbound HTTP connector + SSRF CIDR defense + `Retry-After` (`ALJ-06`), worker `SKIP LOCKED` claim + fencing token + backoff jitter (`ALJ-07`), serta minimum lease recovery + suite tes integrasi MySQL 8.4 (`ALJ-08`).
- **Berkas:** `cmd/alurjet/main.go`, `internal/domain/execution.go`, `internal/engine/{jsonvalidate,jsonvalidate_test}.go`, `internal/usecases/{webhook,webhook_test,execution,execution_test}.go`, `internal/repositories/mysql/execution_repository.go`, `internal/connectors/http/{ipcheck,connector,connector_test}.go`, `internal/controllers/{middleware,server,webhook_controller,webhook_controller_test}.go`, `internal/worker/{runner,runner_test}.go`, `tests/integration/{webhook_ingest_test,worker_m2_test}.go`, `docs/openapi.yaml`, `README.md`, `ROADMAP.md`, `CHANGELOG.md`, `docs/ai/implementation-plan.md`, dan worklog ini.
- **Perintah yang dijalankan dan hasil:**
  - `gofmt -l .`: LULUS (0 berkas tidak terformat).
  - `go vet ./...` dan `go vet -tags=integration ./tests/integration/...`: LULUS.
  - `go test -race -count=1 ./...`: LULUS (seluruh 8 paket tes lulus tanpa data race).
  - `go test -fuzz=FuzzValidateWebhookJSON -fuzztime=3s ./internal/engine`: LULUS (36.882 eksekusi fuzz, 72 input menarik baru, 0 panic/fail).
  - `go test -tags=integration -c -o NUL ./tests/integration/...`: LULUS (kompilasi suite integrasi bersih).
  - `go build ./cmd/alurjet` dan `go build ./cmd/mockapi`: LULUS.
  - Pemeriksaan batas layer (`go list`): `internal/domain` dan `internal/usecases` bersih dari Fiber/MySQL; Fiber hanya di `internal/controllers`.
- **Pemeriksaan tertunda:**
  - Eksekusi runtime `go test -tags=integration -v -race ./tests/integration/...` melawan kontainer `mysql:8.4.3` lokal gagal dimulai karena daemon Docker Desktop sedang tidak aktif di host Windows saat pengerjaan; suite integrasi sudah terverifikasi kompilasi dan akan dieksekusi otomatis oleh GitHub Actions CI (`services: mysql:8.4.3`) pada PR.
  - `golangci-lint` lokal belum terpasang (dijalankan otomatis via `golangci/golangci-lint-action@v7` di CI pada PR).
- **Keputusan yang berubah:** tidak ada; mematuhi ADR-002, ADR-003, ADR-006, ADR-007, dan ADR-009.
- **Risiko terbuka:** pastikan CI job `lint-and-unit` dan `integration` (MySQL 8.4.3 nyata, termasuk `EXPLAIN` `ix_exec_ready`) hijau pada PR sebelum merge ke `master`.
- **Tugas berikutnya:** merge PR `feat/m2-webhook-worker`, lalu mulai Phase M3 (`feat/m3-reliability-operations` — execution list/detail API, replay `use_current_flow`, retensi 14 hari, dan tes konkurensi recovery lanjutan).

## 2026-12-17 — Phase M3: Reliability & Operations (Task 10)

- **Tujuan dan status:** selesai di branch `feat/m3-reliability-operations`. Mengimplementasikan endpoint list/detail execution dan replay (`use_current_flow`, ADR-008), job retensi bertahap 14 hari (ADR-009), perbaikan isolasi `AdminAuthMiddleware` terhadap rute webhook, logging `error_code` pada request HTTP, serta suite tes integrasi reliabilitas & lease race MySQL 8.4.
- **Berkas:** `cmd/alurjet/main.go`, `internal/domain/{execution,execution_test}.go`, `internal/repositories/mysql/execution_repository.go`, `internal/usecases/{execution_query,execution_query_test,execution_test}.go`, `internal/controllers/{execution_controller,execution_controller_test,server,server_test}.go`, `internal/worker/{runner,runner_test}.go`, `tests/integration/reliability_m3_test.go`, `docs/openapi.yaml`, `docs/getting-started/quickstart.md`, `ROADMAP.md`, `README.md`, `CHANGELOG.md`, `docs/ai/implementation-plan.md`, dan worklog ini.
- **Perintah yang dijalankan dan hasil:**
  - `gofmt -l .`: LULUS (0 berkas tidak terformat).
  - `go vet ./...` dan `go vet -tags=integration ./tests/integration/...`: LULUS.
  - `go test -race -count=1 ./...`: LULUS (seluruh 9 paket tes lulus tanpa data race).
  - `go test -tags=integration -v -race -count=1 ./tests/integration/...` pada `mysql:8.4.3` (`docker-compose.test.yml`): LULUS (13/13 tes lulus dalam 18.3s, mencakup `TestM3Retries_408_429_5xx_Timeout_RetryAfterAndExhaustedDeadLetter`, `TestM3ClaimRollback_FailedAttemptInsertLeavesExecutionClaimable`, `TestM3LeaseExpiry_ExactBoundaryAndLockWaitPastExpiry`, `TestM3Recovery_CrashOnFinalAttemptAndConcurrentRecoveryWorkers`, `TestM3ExecutionAPI_ListDetailAndReplayWithUseCurrentFlow`, dan `TestM3RetentionAndConcurrentIngestWorkerMetrics`).
  - `go build ./cmd/alurjet` dan `go build ./cmd/mockapi`: LULUS.
  - Pemeriksaan batas layer (`go list`): `internal/domain` dan `internal/usecases` bersih dari Fiber/MySQL; Fiber hanya di `internal/controllers`.
- **Pemeriksaan tertunda:** `golangci-lint` v2 belum terpasang lokal (masih v1.61.0 di host Windows; `golangci-lint` v2.1.6 berjalan otomatis via GitHub Actions CI pada PR).
- **Keputusan yang berubah:** tidak ada; mematuhi ADR-007, ADR-008, dan ADR-009.
- **Risiko terbuka:** pastikan CI job `lint-and-unit` dan `integration` hijau pada PR sebelum merge ke `master`.
- **Tugas berikutnya:** merge PR `feat/m3-reliability-operations`, lalu mulai Phase M4 (`feat/m4-docs-benchmark-v010` — verifikasi Quickstart bersih, benchmark k6, `make demo`, `CONTRIBUTING.md`/`SECURITY.md`/`LICENSE`, dan rilis `v0.1.0`).

### 2026-12-19 — Phase M4: Docs, Benchmark, Open-Source Hygiene & Release `v0.1.0` (Task 2, Task 11)

- **Status:** selesai pada branch `feat/m4-docs-benchmark-v010` (siap PR ke `master` dan tagging `v0.1.0` setelah merge).
- **Perubahan:**
  - **Otomasi & Benchmark:** menambahkan `benchmarks/webhook_ingest.js`, `docs/benchmarks.md`, `scripts/init-env.sh`, `scripts/demo.sh`, `scripts/docscheck/{main.go,main_test.go}`, target `Makefile` (`init`, `demo`, `docs-check`, `benchmark`), step `docs-check` di `.github/workflows/ci.yml`, serta batas riwayat `maxReceivedHistory = 1000` di `cmd/mockapi/main.go`.
  - **Hygiene Open-Source:** menambahkan `LICENSE` (Apache-2.0), `CONTRIBUTING.md`, `SECURITY.md`, dan `.github/ISSUE_TEMPLATE/{bug_report,feature_request}.md`.
  - **Penyelarasan Dokumentasi & README Dua Bahasa:** membuat `README.md` (Inggris) dan `README.id.md` (Indonesia) dengan paritas struktural 1:1; menyelaraskan `docs/openapi.yaml` (`0.1.0`), `docs/reference/{api,errors,configuration}.md`, `docs/getting-started/{installation,quickstart,development}.md`, `docs/guides/{tracking-executions,flow-configuration,sending-webhooks}.md`, `docs/examples/order-webhook.md`, `docs/operations/{deployment,monitoring,troubleshooting}.md`, `docs/faq.md`, `docs/README.md`, `SYSTEM_DESIGN.md`, `ROADMAP.md`, `docs/ai/{implementation-plan,verification}.md`, dan `CHANGELOG.md`; menghapus label rancangan/belum siap pada panduan yang lulus uji.
- **Verifikasi yang dijalankan:**
  - **Clean Docker Compose Quickstart E2E:** `docker compose up --build -d` dari volume kosong (`mysql:8.4.3` healthy, `migrate` exited 0, `api`/`worker`/`mock-api` healthy) → `GET /healthz` (`200`, `X-Request-ID`), `POST /api/v1/flows` (`201`), `POST /api/v1/webhooks/order-to-api` (`202`), `GET :8081/_received` (`{"amount":150000,"orderNumber":"ORD-001"}`), `GET /api/v1/executions` & detail (`succeeded`), `fail_once` (2 attempts: 500 → 200 dengan outbound key sama), `always_fail` (3 attempts → `dead_letter`), `POST /replay` (`202` → `succeeded` dengan outbound key asal), `/metrics` API (`:9090`) & worker (`:9091`), log JSON tanpa rahasia, dan `docker compose stop worker api` selesai bersih dalam `1.0s`.
  - **Benchmark k6 (`grafana/k6:0.54.0` pada `alurjet_default`):** steady-state `20 req/s × 30s` (601/601 `202`, `p95 = 81.22ms`, 601/601 `succeeded`, 0 error) dan burst `80 req/s × 15s` (546 `202` + 634 `429 FLOW_CAPACITY_EXCEEDED`, `0.00%` error tak terduga, 546/546 `succeeded`, `0` `lease_recoveries_total`, `oldest_ready_age_seconds = 0`).
  - **Suite Go & Docs:** `go run ./scripts/docscheck` PASS, `gofmt -l .` bersih, `go vet ./...` & `go vet -tags=integration ./tests/integration/...` PASS, `go test -race -count=1 ./...` PASS, `go build ./cmd/alurjet` & `./cmd/mockapi` PASS, dan `go test -tags=integration -race -count=1 ./tests/integration/...` pada `mysql:8.4.3` PASS (`17.310s`).
- **Pemeriksaan tertunda:** `golangci-lint` v2 belum terpasang lokal (masih v1.61.0 di Windows; CI GitHub Actions menjalankan `v2.1.6` pada PR).
- **Keputusan yang berubah:** tidak ada; seluruh kontrak mengikuti ADR-001 s.d. ADR-009.
- **Risiko terbuka:** angka benchmark diambil pada Docker Desktop Windows (dicatat eksplisit di `docs/benchmarks.md`); ulangi `make benchmark` di Linux untuk angka produksi.
- **Tugas berikutnya:** merge PR `feat/m4-docs-benchmark-v010` ke `master`, buat tag rilis `v0.1.0`, lalu lanjut ke Phase `v0.2.0` (`feat/v0.2.0-providers-db-tokens`).

## Format entri

```text
Tanggal dan ID tugas:
Tujuan dan status:
Berkas atau commit:
Perintah yang dijalankan, hasil, dan lokasi bukti:
Pemeriksaan tertunda dan alasannya:
Keputusan yang berubah (tautan ke decisions.md):
Risiko atau blocker yang masih terbuka:
Satu tugas berikutnya dan prasyaratnya:
```

Lihat [kriteria verifikasi](verification.md), [catatan keputusan](decisions.md), dan [changelog blueprint](../../CHANGELOG.md).
