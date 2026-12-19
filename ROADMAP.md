# AlurJet — Roadmap (Mid/Senior Backend Scope)

> **Target:** v0.1.0 sebagai proyek open-source/portfolio yang dapat dijalankan dan diuji. Estimasi 6–8 minggu untuk solo developer part-time; fleksibel menurut waktu yang tersedia.
> **Status:** M0–M4 (`v0.1.0`) selesai diimplementasikan dan diverifikasi; siap di-tag `v0.1.0` setelah PR M4 di-merge ke `master`. Item `v0.2.0`–`v1.0.0` masih berstatus rencana.

## Fokus v0.1.0

**Satu demo yang benar-benar berjalan**: webhook -> validate -> transform -> outbound HTTP -> retry jika gagal -> execution history. Tidak mengejar visual UI, microservices, atau puluhan connector.

| Fase | Estimasi | Hasil yang dapat didemokan |
|---|---|---|
| M0 — Foundation | Minggu 1 | Go/Fiber, MySQL, `alurjet migrate`, Compose, `/healthz`, `/metrics`, `X-Request-ID`, CI |
| M1 — Flow Management | Minggu 2 | YAML parser (`validate? -> transform? -> http`) + API import/list/detail/update flow |
| M2 — Webhook & Worker | Minggu 3–5 | 202 setelah persist, kuota lunak, background worker (`SKIP LOCKED`), HTTP connector + SSRF, jitter/`Retry-After`, recovery minimum |
| M3 — Reliability | Minggu 6–7 | Tes lanjutan retry, recovery, dan race lease; status/history (`?event_id=`); DLQ/replay (`use_current_flow`); retensi 14 hari |
| M4 — Docs, Tests & Release | Minggu 8 | Docs, OpenAPI (`docs/openapi.yaml`), k6 benchmark, `make demo`, v0.1.0 |

Estimasi ini belum divalidasi. Tinjau ulang setelah ALJ-02 selesai dengan kecepatan kerja yang nyata.

## Peta rilis sampai v1.0

> **Rencana, bukan status selesai.** Peta ini berasal dari [review multi-peran](docs/ai/review-multi-peran.md), yang juga memuat rencana 25 task dan alasan tiap keputusan. Milestone M0 sampai M4 di bawah adalah isi rilis v0.1.0 dan telah diselaraskan dengan [ADR-007](docs/ai/decisions.md), [ADR-008](docs/ai/decisions.md), dan [ADR-009](docs/ai/decisions.md). Dokumen ini adalah sumber kebenaran urutan dan status; kartu ALJ dipetakan ke Task di [implementation-plan.md](docs/ai/implementation-plan.md#sumber-kebenaran-dan-pemetaan).

| Rilis | Tema | Kriteria selesai |
|---|---|---|
| v0.1.0 | Alur andal end-to-end | Webhook sampai mock, retry, dead-letter, replay, recovery crash, CI hijau, `make demo`, benchmark awal |
| v0.2.0 | Dipakai dengan penyedia nyata | Flow GitHub atau Stripe berjalan tanpa mengubah pengirim, token dikelola lewat API |
| v0.3.0 | Dapat dioperasikan | Dashboard, alert, SLO, kebijakan migrasi, rilis otomatis dengan image bertanda tangan |
| v1.0.0 | Stabil dan terbukti | Kontrak `/api/v1` dibekukan, uji invarian lulus, model ancaman dan review keamanan, dokumen kunci dua bahasa |

Estimasi total sekitar 16 minggu solo part-time dan belum divalidasi: Fase A 2 hari, v0.1.0 sekitar 6 minggu, v0.2 sekitar 3 minggu, v0.3 sekitar 3 minggu, v1.0 sekitar 2 minggu. Tinjau ulang di akhir Task 4, 11, dan 16. Jika waktu terbatas, v0.1.0 dan v0.2.0 sudah cukup sebagai portofolio.

## M0 — Foundation

- [x] `cmd/alurjet` (subcommand `api`, `worker`, `migrate`, `healthcheck`), `internal/controllers`, `internal/usecases`, `internal/repositories/mysql`, `internal/domain`.
- [x] Setup Fiber dan Compose dengan sumber konfigurasi MySQL yang sama untuk DB, migrator (`alurjet migrate` via `go:embed`), API, dan worker (`stop_grace_period: 30s`, `mem_limit`/`cpus`, rotasi log). API/worker menunggu migrasi sukses.
- [x] Siapkan mock receiver `POST /orders` di jaringan Compose (`127.0.0.1:8081` untuk demo) dengan mode `success`, `fail_once` (500 pertama per outbound key, lalu 200), dan `always_fail`. Mode diatur lewat `ALURJET_MOCK_MODE`. Simpan counter mode `fail_once` selama proses mock hidup.
- [x] `GET /healthz`, `GET /metrics` (`ALURJET_METRICS_ADDR`), `X-Request-ID` middleware, JSON error envelope, dan structured logging via `slog`.
- [x] Manual dependency injection dan 1 contoh unit test usecase.
- [x] Siapkan `README.md`, `.env.example`, dukungan `*_FILE` secrets, CI awal (GitHub Actions dengan `services: mysql:8.4` & `-race`), dan dokumentasi lokal.
- [x] Siapkan `Makefile`, `.golangci.yml`, dan `docker-compose.test.yml` sesuai [panduan pengembangan](docs/getting-started/development.md). Validasi konfigurasi saat startup (nilai positif, `0 < attempt_timeout < lease`, `shutdown_timeout >= attempt_timeout + 10s`, secret minimal 32 karakter).
- [x] `/healthz` memeriksa DB (`PingContext` + status migrasi bersih), graceful shutdown, dan `alurjet healthcheck` untuk Compose healthcheck pada API dan worker ([ADR-009](docs/ai/decisions.md)).

**Done when:** startup dari volume kosong berhasil, startup ulang membuat migrasi no-op, migrasi yang gagal menahan API/worker dan terlihat pada log, serta `go test ./...` lulus. Lihat [kartu tugas awal](docs/ai/implementation-plan.md) untuk langkah implementasi.

## M1 — Flow Management

- [x] Parser YAML strict (field tak dikenal ditolak, anchor/alias ditolak, batas `ALURJET_MAX_FLOW_YAML_BYTES`, pesan error berlokasi) dan validasi `apiVersion`, metadata, slug, trigger, ID step unik, serta urutan tetap maksimal 1 `validate` → 1 `transform` → 1 `http` ([ADR-009](docs/ai/decisions.md)). Resolve URL, validasi template `headers`, dan simpan definisi terkompilasi saat impor/update.
- [x] Engine step `validate` dan `transform`, beserta unit test.
- [x] Tabel `flows`, create/list/detail/update dari endpoint API.
- [x] Admin API key dari environment untuk management endpoints.
- [x] Dokumentasi `docs/guides/flow-configuration.md` dan kontrak OpenAPI (`docs/openapi.yaml`) sesuai kode.

**Done when:** user dapat mengimpor fixture YAML (termasuk yang memakai `headers`), membuat daftar flow, mengambil detail, dan memperbarui flow lewat API. Flow tidak valid menghasilkan `422` dan tidak disimpan. Unit test engine `validate` dan `transform` lulus.

## M2 — Webhook & Worker

- [x] Tabel `executions` (PK `BIGINT` + `public_id` UUID, 4 status tersimpan) dan `execution_attempts`, indeks polling/list/retensi, serta unique key untuk dedup dan nomor attempt ([ADR-007](docs/ai/decisions.md)).
- [x] `POST /api/v1/webhooks/{slug}` dengan token terikat slug, `X-Event-ID`, batas kedalaman JSON 64, dan fuzz test detektor field berulang.
- [x] Terapkan kuota aktif lunak per flow sebelum insert execution baru (`429`, tanpa lock row flow; ambang global ditunda, lihat [ADR-002](docs/ai/decisions.md) & [ADR-007](docs/ai/decisions.md)). Uji target offline dan dedup saat penuh. Simpan execution dengan `available_at` dari MySQL dan flow snapshot terkompilasi sebelum membalas `202`. Uji bahwa execution baru langsung siap diklaim, serta uji ingest serentak dan konflik ID dengan body berbeda.
- [x] Claim `id`-only dengan `FOR UPDATE SKIP LOCKED` (`EXPLAIN` tanpa filesort), polling adaptif, tambah attempt dalam transaksi, lalu finalisasi dengan status, token, dan expiry setelah lock. Uji rollback claim dan penolakan hasil terlambat.
- [x] Linear runner untuk `validate? -> transform? -> http` yang menjaga presisi angka JSON, batas 64 field transform dan batas body final, anggaran attempt, origin allowlist, validasi IP saat dial, penolakan redirect, dan batas header respons target. Body respons ditutup tanpa dibaca. Uji bahwa hasil melebihi batas berakhir `dead_letter` tanpa koneksi keluar. Pemeriksaan IP dilakukan pada setiap alamat yang benar-benar dihubungi (`net.Dialer.Control`), tanpa penolakan DNS campuran terpisah.
- [x] Header target: resolusi template `headers` dari environment saat dispatch. Uji header terkirim ke mock, `HEADER_RESOLVE_FAILED` saat variabel hilang, dan nilai tidak muncul di log, DB, atau response.
- [x] Implementasikan klasifikasi dan finalisasi sukses, retryable (kembali ke `pending` dengan `available_at` masa depan, jitter ±20%, hormati `Retry-After` cap `60s`), serta permanen di M2. Uji satu `500` dari mock Compose `fail_once` yang bisa dijadwalkan ulang, serta `400` dari target khusus integrasi yang menjadi `dead_letter`.
- [x] Jalankan recovery minimum saat startup worker dan berkala. Uji crash setelah mock menerima POST. Attempt pengganti mempertahankan outbound key. Jika jatah habis, tutup sebagai `dead_letter`.
- [x] Pisahkan proses dengan mode `alurjet api` dan `alurjet worker`.
- [x] Tambahkan contoh request/response M2 ke Getting Started (import flow, webhook, dan hasil pada mock lewat `GET /_received`). Langkah list/detail execution dan replay baru tersedia di M3.

**Done when:** event masuk, mock menerima payload hasil transformasi, dan finalisasi menyimpan hasil yang tepat untuk sukses, gagal sementara, atau gagal permanen. Worker yang restart memulihkan attempt dengan lease kedaluwarsa.

## M3 — Reliability & Operations

- [x] Verifikasi retry berulang untuk timeout, HTTP 408/429/5xx, dan kegagalan transport sementara. Uji batas attempts dan backoff, serta `dead_letter` ketika retry habis.
- [x] Perluas tes recovery M2 untuk worker recovery serentak, lock wait melewati expiry, crash pada attempt terakhir, rollback claim, dan batas expiry tepat (`lease_until == db_now`). Tes M2 cukup membuktikan satu claim per execution, penolakan finalisasi setelah expiry, dan satu skenario crash lalu recovery.
- [x] Endpoint list/detail (`flow`, `status`, `event_id`, status turunan `retry_scheduled`) dan replay dari dead-letter (default snapshot lama dan `?use_current_flow=true`, lihat [ADR-008](docs/ai/decisions.md)). Uji dedup request replay serentak, readiness pada polling pertama setelah commit, serta outbound key yang tetap sama.
- [x] Job retensi bertahap (`ALURJET_RETENTION_DAYS`, default 14 hari) yang menghapus execution terminal tanpa menyentuh `pending`/`running` ([ADR-009](docs/ai/decisions.md)).
- [x] Log `request_id`, `execution_id`, `attempt`, dan `error_code` serta pembaruan metrik `/metrics`. Ukur umur execution siap proses, `EXPLAIN` query claim, dan lock wait ketika ingest dan worker berjalan serentak.
- [x] Integration test: 500 → 200, selalu 500, crash pada attempt terakhir, lock wait lewat expiry, dan recovery serentak.
- [x] Verifikasi perintah mock receiver, status, dan riwayat attempt dalam Quickstart.

**Done when:** failure bisa dilacak, retry bekerja, dan execution gagal bisa di-replay.

## M4 — Docs, Tests, and Release

- [x] Pastikan semua contoh di `docs/getting-started/quickstart.md` bisa dijalankan **persis** seperti tertulis.
- [x] Selaraskan `docs/reference/api.md` dan `docs/reference/errors.md` dengan `docs/openapi.yaml`.
- [x] Verifikasi `docs/guides/tracking-executions.md` + `docs/operations/troubleshooting.md` dengan skenario nyata.
- [x] Tambahkan unit tests/controller tests, integration MySQL tests, E2E happy path.
- [x] Setup GitHub Actions minimal: format, tests, build.
- [x] Tambahkan `CONTRIBUTING.md`, `SECURITY.md`, Apache-2.0 `LICENSE`, issue template sederhana.
- [x] Tulis catatan backup dan restore MySQL serta peringatan pertumbuhan data di `docs/operations/deployment.md`.
- [ ] Demo video/GIF opsional; tag **v0.1.0** setelah PR M4 di-merge ke `master`.
- [x] Hapus label “blueprint/belum siap” pada petunjuk yang benar-benar sudah lulus uji.

**Done when:** orang baru bisa clone, configure, run, kirim contoh webhook, dan mengetahui statusnya tanpa bertanya ke pembuat.

## Next backlog (hanya jika MVP selesai)

Item v0.2.0 sampai v1.0 ada di [peta rilis di atas](#peta-rilis-sampai-v10).

Lihat [backlog setelah MVP](docs/post-mvp.md) untuk kandidat yang diurutkan menurut kebutuhan operasional, hasil ukur, dan kriteria selesai.

**Jangan di v0.1.0:** RBAC, multi-tenancy, Kubernetes, visual workflow editor, CEL/scripting, distributed tracing, secret manager buatan sendiri, banyak service.

## Definition of Done untuk setiap issue

- [ ] Perubahan berada di layer yang tepat (controller/usecase/repository).
- [ ] Ada test untuk success dan satu failure case penting.
- [ ] Error dan log cukup membantu debugging, tanpa data rahasia.
- [ ] Endpoint baru terdokumentasi di `docs/openapi.yaml` dan `docs/reference/api.md`.
- [ ] Perubahan behaviour pengguna ditulis di docs dan contoh bila perlu.
- [ ] `gofmt`, `go test ./...`, dan build berhasil. Perubahan transaksi worker, ingest, atau replay memerlukan tes integrasi MySQL pada milestone yang memperkenalkannya.
