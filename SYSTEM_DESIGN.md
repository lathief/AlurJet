# AlurJet — System Design

> **Target:** proyek portofolio **mid/senior backend developer**, bukan ESB enterprise.
> **Status:** spesifikasi v0.1.0 (diselaraskan dengan ADR-001 s.d. ADR-009), telah diimplementasikan dan diverifikasi pada M0–M4.
> **Updated:** 2026-12-19

## 1. Tujuan dan ruang lingkup

MVP menyelesaikan satu kasus nyata: **webhook diterima -> JSON divalidasi -> field di-mapping -> POST ke API tujuan -> status bisa ditelusuri**. Jika HTTP tujuan gagal sementara, worker mencoba lagi. Setelah percobaan habis, execution berstatus `dead_letter` dan dapat di-replay manual.

**Masuk MVP:** YAML flow linear (`validate? -> transform? -> http`), CRUD flow sederhana, webhook, worker, retry dengan jitter & `Retry-After`, DLQ, execution history, replay (`use_current_flow`), retensi 14 hari, API key dasar, `slog` + `request_id`, `/metrics` Prometheus, OpenAPI statis, tests, Docker Compose.

**Di luar MVP:** multi-tenant/RBAC, visual builder, message broker, custom scripting/CEL, scheduler, connector SDK, microservices, distributed tracing, management dashboard.

## 2. Teknologi

| Area | Pilihan | Alasan |
|---|---|---|
| Backend | Go 1.23+ dan Fiber v2 | HTTP API sederhana; framework hanya digunakan di controller |
| Database | MySQL 8.4 LTS (InnoDB) | Menyimpan flow, execution, dan background jobs |
| DB access | `database/sql` + `go-sql-driver/mysql` | Query eksplisit, mudah diuji |
| Migration | golang-migrate v4 (`alurjet migrate` + `go:embed`) | Schema terversi dalam satu image yang sama dengan API/worker |
| Jobs | Polling MySQL (`FOR UPDATE SKIP LOCKED`) | Tidak membutuhkan Redis/NATS sejak awal |
| Config | YAML (`gopkg.in/yaml.v3`, `KnownFields(true)`) | Mudah dibaca dan dibagikan pengguna |
| API Contract | OpenAPI statis (`docs/openapi.yaml`) + Markdown | Satu sumber kontrak tanpa drift anotasi Swaggo ([ADR-009](docs/ai/decisions.md)) |
| Observability | `log/slog` (JSON + `request_id`) + Prometheus `/metrics` | Korelasi log dan metrik antrean tanpa stack besar ([ADR-009](docs/ai/decisions.md)) |
| Lint | golangci-lint | Format dan analisis statis yang sama di lokal dan CI |
| Testing | `go test` + integration test MySQL via Compose terpisah | Bukti logic dan transaksi benar |
| Deploy | Docker Compose | Mudah direproduksi oleh reviewer |

Versi dependency dipin di `go.mod`. Tidak perlu mengadopsi banyak library sekaligus. Konvensi koding dan alat bantu ada di [AGENTS.md](AGENTS.md) dan [panduan pengembangan](docs/getting-started/development.md).

## 3. Arsitektur

```mermaid
flowchart TB
  USER[Integrator / Source App] --> CT[HTTP Controllers - Fiber]
  CT --> UC[Usecases]
  UC --> PORT[Repository Interfaces]
  SQL[MySQL Repository] -.implements.-> PORT
  SQL --> DB[(MySQL)]
  WORKER[Background Worker] --> UC
  UC --> ENGINE[Flow Engine]
  ENGINE --> HTTP[HTTP Connector]
  HTTP --> TARGET[External HTTP API]
```

### Aturan setiap layer

- **Controllers:** baca request, middleware, validasi DTO, panggil usecase, ubah result/error menjadi HTTP response. Tidak ada SQL atau aturan retry di sini.
- **Usecases:** orchestration `CreateFlow`, `IngestWebhook`, `GetExecution`, `ReplayExecution`, `ProcessExecution`; tidak mengimpor Fiber atau driver MySQL.
- **Repositories:** implement interface persistence dari usecase/domain, menangani query dan transaksi; tidak memutuskan HTTP response.
- **Engine:** menjalankan step `validate`, `transform`, `http` berurutan; terpisah agar mudah unit test.
- **Worker:** polling execution siap proses, memanggil `ProcessExecution` dan mencatat status. Bisa dijalankan melalui binary yang sama dalam mode `worker`.

Gunakan **dependency injection manual** di startup; tidak perlu DI framework atau layer tambahan yang tidak memberi nilai.

### Bootstrap Compose dari volume kosong

- Gunakan variabel `ALURJET_MYSQL_HOST`, `ALURJET_MYSQL_PORT`, `ALURJET_MYSQL_DATABASE`, `ALURJET_MYSQL_USER`, dan `ALURJET_MYSQL_PASSWORD` sebagai sumber tunggal konfigurasi. Compose memetakan database, user, dan password dari variabel yang sama ke `MYSQL_DATABASE`, `MYSQL_USER`, dan `MYSQL_PASSWORD` pada service `mysql`. Untuk inisialisasi demo, Compose memetakan `ALURJET_MYSQL_ROOT_PASSWORD` ke `MYSQL_ROOT_PASSWORD` hanya pada service `mysql`. Password root berbeda dari kredensial aplikasi. API, worker, dan migrator membangun koneksi dari nilai `ALURJET_MYSQL_*` yang sama. Driver aplikasi memakai waktu UTC dan membaca kolom waktu sebagai timestamp Go.
- Compose menunggu healthcheck MySQL yang dapat menjalankan query ringan pada database yang dikonfigurasi. Setelah itu, service `migrate` satu kali memakai image AlurJet yang sama (`alurjet migrate`, SQL tertanam via `go:embed`) dengan golang-migrate dan keluar `0` pada sukses atau no-op ([ADR-009](docs/ai/decisions.md)). Error migrasi keluar nonnol dan terlihat di status/log service tanpa mencetak kredensial. API dan worker bergantung pada `migrate` dengan `condition: service_completed_successfully`. Keduanya tidak menjalankan migrasi saat startup.
- Compose mengatur `stop_grace_period: 30s` (lebih panjang dari `ALURJET_SHUTDOWN_TIMEOUT` default 25 detik), `mem_limit`/`cpus` untuk benchmark reproducible, serta rotasi log kontainer (`max-size`). Variabel rahasia mendukung pola `*_FILE` untuk Docker secrets.
- Jalur normal dari root adalah `docker compose up --build -d`. Jalankan ulang dengan volume yang sama untuk menguji no-op. Jalankan skenario bootstrap dan migrasi gagal pada project Compose serta volume test terisolasi.

### Struktur direktori

```text
cmd/alurjet/main.go       # subcommand: api, worker, migrate, healthcheck
cmd/mockapi/main.go       # mock receiver untuk demo dan tes
internal/
  config/                 # loader & validator env (+ dukungan *_FILE)
  domain/                 # model, error, repository interfaces
  controllers/            # Fiber handlers, middleware, DTO
  usecases/               # business logic
  repositories/mysql/     # SQL, migrator, dan transaksi
  engine/                 # parser YAML strict, validation, transform, runner
  connectors/http/        # outbound HTTP client & SSRF CIDR guard
  metrics/                # Prometheus registry & /metrics + /healthz handler
  worker/                 # poll adaptif, claim, retry, recovery, retensi
migrations/               # SQL migrasi tertanam via go:embed
benchmarks/               # skrip beban k6 (webhook_ingest.js)
scripts/                  # init-env.sh, demo.sh, dan docscheck
docs/
  openapi.yaml            # Kontrak OpenAPI tunggal (v0.1.0)
  examples/               # Fixture YAML dan JSON
tests/integration/        # tes integrasi MySQL 8.4 (-tags=integration)
README.md                 # README Inggris
README.id.md              # README Indonesia
AGENTS.md
SYSTEM_DESIGN.md
ROADMAP.md
CONTRIBUTING.md
SECURITY.md
LICENSE
.env.example
Dockerfile
docker-compose.yml
docker-compose.test.yml   # MySQL terisolasi untuk tes integrasi
Makefile
.golangci.yml
```

## 4. Data model minimal

| Tabel | Kolom penting | Fungsi |
|---|---|---|
| `flows` | `id`, `slug` (unique), `name`, `definition_yaml`, `compiled_definition_json`, `created_at`, `updated_at` | YAML asli dan definisi aktif yang sudah divalidasi, berisi URL teresolusi dan default |
| `executions` | `id` (`BIGINT` PK), `public_id` (UUID v4 unique), `flow_id`, `event_id` (nullable), `payload_json`, `payload_hash`, `flow_snapshot`, `outbound_idempotency_key`, `replayed_from_id` (nullable, FK `BIGINT` ke `executions.id` `ON DELETE SET NULL`), `replay_request_key` (nullable), `status`, `attempts`, `available_at` (NOT NULL), `lease_until`, `lease_token`, `last_error`, timestamps | Durable queue, state, dan asal replay |
| `execution_attempts` | `id`, `execution_id` (`BIGINT` FK `ON DELETE CASCADE`), `attempt_no`, `lease_token`, `status`, `http_status`, `error_code`, `started_at`, `finished_at` | Riwayat eksekusi dengan status `running`, `succeeded`, `failed`, atau `lease_expired` |

DDL lengkap, tipe kolom, collation, indeks, dan ERD ada di [referensi database](docs/reference/database.md). Ringkasnya ([ADR-007](docs/ai/decisions.md)): `flows.id` dan `executions.id` bertipe `BIGINT UNSIGNED` auto-increment (clustered index urut, indeks sekunder ringkas), `executions.public_id` UUID v4 `CHAR(36)` unik dipakai API sebagai `execution_id`, kolom kunci memakai `ascii_bin` agar perbandingan case-sensitive, dan semua waktu `DATETIME(3)` UTC. Aplikasi mengisi `updated_at = UTC_TIMESTAMP(3)` secara eksplisit pada setiap `UPDATE`.

Buat `UNIQUE(public_id)`, `UNIQUE(flow_id, event_id)`, `UNIQUE(replayed_from_id, replay_request_key)`, dan `UNIQUE(execution_id, attempt_no)`. Simpan event ID dan replay request key dengan perbandingan byte yang case-sensitive. Tambahkan indeks `executions(status, available_at, id)` dan `executions(status, lease_until, id)` untuk worker, `executions(flow_id, status)` untuk kuota, `executions(flow_id, id)` dan `executions(event_id)` untuk query list/filter API, serta `executions(status, updated_at)` untuk batch delete retensi. Simpan waktu dalam UTC dengan presisi milidetik. MVP tidak memerlukan tabel `flow_versions`, job, client, atau secret terpisah. Simpan `payload_json` sebagai teks JSON UTF-8 yang sudah divalidasi (`LONGTEXT`) agar penyimpanan mempertahankan token angka asli. MySQL tidak perlu melakukan query terhadap isi payload.

`POST` dan `PUT` menyimpan YAML asli serta definisi terkompilasi dalam satu transaksi. Ingest menyalin definisi terkompilasi sebagai snapshot dari satu versi flow yang sudah commit. Perubahan YAML atau environment baru berlaku setelah flow diimpor atau diperbarui. Pemeriksaan keamanan jaringan tetap memakai kebijakan yang saat ini aktif saat dispatch.

## 5. Proses webhook dan worker

```mermaid
sequenceDiagram
  participant S as Source App
  participant C as Controller
  participant U as Usecase
  participant M as MySQL
  participant W as Worker
  participant T as Target API
  S->>C: POST /api/v1/webhooks/{slug}
  C->>U: Verify token + parse event
  U->>M: Insert execution (pending) + flow snapshot
  M-->>U: Commit
  C-->>S: 202 Accepted + execution_id
  W->>M: Claim pending job (transaction)
  M-->>W: execution + lease token
  Note over W: Validate and transform snapshot payload
  W->>T: POST with stable outbound idempotency key
  T-->>W: 2xx / 4xx / 5xx
  W->>M: Mark succeeded / pending (retry) / dead_letter
```

### Ingest dan deduplikasi

1. Cocokkan token yang terikat pada slug route, lalu periksa `Content-Type` (parse media type `application/json`, tolak charset selain `utf-8` jika disertakan), ukuran body, `X-Event-ID`, dan pastikan body berisi tepat satu objek JSON UTF-8 dengan kedalaman nesting maksimal 64 level. Tolak nama field berulang di setiap objek, termasuk objek bersarang dan anggota objek di dalam array. Bandingkan nama setelah decoding escape JSON secara case-sensitive. Kembalikan `400 INVALID_JSON` sebelum deduplikasi atau insert jika pemeriksaan gagal. Hitung SHA-256 dari byte body asli tanpa serialisasi ulang. Validasi field bisnis (`required`) dijalankan asinkron oleh worker ([ADR-009](docs/ai/decisions.md)).
2. Setelah autentikasi dan validasi, periksa flow, deduplikasi, dan kapasitas lunak sesuai bagian berikut. Buat `public_id` (UUID v4) dan simpan execution baru `pending` dengan `attempts=0` dan `available_at` dari `UTC_TIMESTAMP(3)` dalam transaksi insert. Simpan snapshot dari versi flow committed dan `outbound_idempotency_key` dari `public_id` tersebut. Kembalikan `202` dengan `execution_id` (`public_id`) setelah commit. Worker dapat mengklaim row itu pada polling pertama setelah commit.
3. Jika unique key `(flow_id, event_id)` bertabrakan, baca execution existing yang sudah commit tanpa mengubahnya. Hash sama mengembalikan `202` dengan `public_id` yang sama dan status (termasuk status turunan `retry_scheduled`) dari hasil pembacaan itu. Hash berbeda mengembalikan `409 EVENT_ID_CONFLICT`. Pengirim harus mengulang byte body yang sama, termasuk whitespace. Unique key adalah pengaman untuk request serentak. Jendela deduplikasi sama dengan masa retensi (`ALURJET_RETENTION_DAYS`, default 14 hari): event yang diulang setelah baris terminal dihapus menjadi execution baru.

### Kapasitas penerimaan execution

- Kebijakan kapasitas dibuat untuk webhook pada M2 dan dipakai ulang untuk replay pada M3. Hitung `pending` (termasuk yang menunggu retry) dan `running` sebagai execution aktif. Status terminal (`succeeded`, `dead_letter`) melepas kapasitas untuk pekerjaan baru.
- Gunakan isolasi transaksi MySQL `READ COMMITTED` yang dikonfigurasi eksplisit melalui parameter DSN (`transaction_isolation='READ-COMMITTED'`). Ingest dan replay **tidak mengunci row flow** ([ADR-007](docs/ai/decisions.md)): baca flow committed, periksa deduplikasi, lalu hitung execution aktif lewat probe berindeks `executions(flow_id, status)` dengan `LIMIT ALURJET_MAX_ACTIVE_PER_FLOW` sebelum insert.
- `ALURJET_MAX_ACTIVE_PER_FLOW` adalah **kuota lunak per flow** untuk melindungi database tanpa menyerialkan ingest per flow. Pada batas ini, kembalikan `429 FLOW_CAPACITY_EXCEEDED` dengan header `Retry-After: 5` (detik). Kuota dapat terlampaui sebanyak jumlah request ingest/replay serentak yang lolos probe bersamaan; ini batasan yang disengaja.
- **Model kapasitas (perkiraan kasar):** dengan payload maks 1 MiB dan default 250 execution aktif per flow, kasus terburuk membutuhkan ~250 MB per flow di tabel `executions` (belum termasuk snapshot & indeks). Angka nyata diukur pada benchmark.
- Ambang global (`ALURJET_ACTIVE_HIGH_WATERMARK`) dan `503 SYSTEM_BACKPRESSURE` ditunda ke [backlog pasca-MVP](docs/post-mvp.md) ([ADR-002](docs/ai/decisions.md)).
- Deduplikasi yang sudah commit tetap memberi `202` dengan `execution_id` yang sama meski antrean penuh. Event ID yang sama dengan body berbeda tetap `409 EVENT_ID_CONFLICT`. Request yang ditolak kapasitas dapat diulang dengan key dan body yang sama.

### Claim, finalisasi, dan recovery

1. Saat slot worker tersedia, cari satu `pending` yang sudah due (`status = 'pending' AND available_at <= UTC_TIMESTAMP(3)`), urutkan berdasarkan `available_at, id`, lalu lock dengan `SELECT id FROM executions ... LIMIT 1 FOR UPDATE SKIP LOCKED` ([ADR-007](docs/ai/decisions.md)). Hanya `id` yang dipilih saat polling; `payload_json` dan `flow_snapshot` baru dimuat setelah lock berhasil. Setelah lock, baca `SELECT UTC_TIMESTAMP(3)` sebagai statement terpisah pada transaksi yang sama dan gunakan sebagai `db_now`, termasuk untuk `lease_until = db_now + lease_duration`. Jika claim berhasil, worker menerapkan **polling adaptif** (segera poll lagi bila slot masih tersedia tanpa menunggu `ALURJET_WORKER_POLL_INTERVAL`).
2. Dalam transaksi claim, ubah status menjadi `running`, naikkan `attempts` satu kali, buat `lease_token` baru, perbarui `updated_at = db_now`, dan buat attempt `running` dengan nomor dan token yang sama. Commit sebelum menjalankan engine atau koneksi HTTP. Selalu lock execution sebelum attempt dalam transaksi yang menyentuh keduanya. Filter jatah attempt tidak perlu di SQL claim karena keputusan jatah habis sudah ditegakkan saat finalisasi dan recovery sebelum mengembalikan status ke `pending`.
3. Batasi seluruh attempt dengan `ALURJET_WORKER_ATTEMPT_TIMEOUT`, termasuk waktu commit claim dan I/O. Mulai mengukur durasi secara monotonic sebelum query waktu MySQL pada claim. Jika setelah commit sisa anggaran waktu sudah ≤ 0, jangan jalankan engine/HTTP; langsung finalisasi attempt sebagai `TARGET_TIMEOUT` memakai context finalisasi DB berbatas waktu (default `5s`). Timeout HTTP efektif adalah nilai terkecil antara timeout step dan sisa anggaran attempt. Saat startup, wajibkan `0 < attempt_timeout < lease_duration` dan `shutdown_timeout >= attempt_timeout + 10s`. Nilai awal: 5s HTTP, 15s attempt, 60s lease, 25s shutdown. Hentikan I/O saat context batal.
4. Untuk semua hasil, lock kembali row execution berdasarkan `id`, lalu ambil `db_now` dari MySQL setelah lock. Finalisasi hanya sah dengan guard berikut:

```sql
WHERE id = ?
  AND status = 'running'
  AND lease_token = ?
  AND lease_until > ?  -- db_now setelah lock
```

5. Jika guard ditolak, rollback dan kembalikan `ErrLostLease` tanpa mengubah execution maupun attempt atau mencatat event transisi. Error query/commit diperlakukan sebagai error infrastruktur. Jika guard lolos, tulis status execution (`succeeded`, `pending` untuk retry, atau `dead_letter`) dan attempt terkait, hasil/error, `updated_at = db_now`, serta `available_at` baru bila retry, lalu kosongkan lease dalam satu transaksi. Rollback jika attempt aktif yang cocok tidak ditemukan. **Batas jaminan fencing token:** fencing melindungi konsistensi state di database, bukan efek samping di target—worker yang macet (mis. GC pause) melewati expiry masih dapat mengirim POST; pencegahan efek ganda di target bergantung pada header `Idempotency-Key`.
6. Recovery minimum wajib mulai M2. Worker memindai lease expired dengan batch terbatas saat startup dan berkala, terlepas dari ada atau tidaknya claim baru. Recovery memilih kandidat `running` dengan `lease_until <= UTC_TIMESTAMP(3)` dan menguncinya dengan `SKIP LOCKED`. Periksa lagi status, token, dan `lease_until <= db_now` setelah lock memakai waktu MySQL baru. Tutup attempt aktif sebagai `lease_expired` dan kosongkan lease. Jika `flow_snapshot` rusak/gagal di-parse, langsung pindahkan ke `dead_letter` agar batch recovery tidak macet. Jika `attempts < maxAttempts`, kembalikan ke `pending` dengan `available_at = db_now + backoff_with_jitter`. Jika jatah habis, pindahkan ke `dead_letter`. Recovery tidak menaikkan `attempts`. Simpan semua perubahan dalam satu transaksi. Claim berikutnya memakai token dan nomor attempt baru.
7. Event transisi hanya dicatat setelah transaksi terkait berhasil commit.

### Batas ukuran JSON keluar

Tiga kontrol membatasi ukuran data ([ADR-002](docs/ai/decisions.md)):

1. Body masuk dibatasi `ALURJET_MAX_PAYLOAD_BYTES` (awal 1 MiB) pada ingest.
2. Step `transform` dibatasi 64 field. Dengan batas ini, pembesaran terburuk akibat satu nilai yang dipetakan berulang terbatas dan dapat dihitung.
3. Body JSON final diperiksa terhadap `ALURJET_MAX_OUTBOUND_BYTES` (awal 1 MiB, harus positif, diperiksa saat startup) sebelum resolusi DNS atau koneksi HTTP, termasuk untuk flow tanpa transform. Tepat pada batas diterima.

Pertahankan token angka asli dan gunakan urutan key deterministik. Jika body final melebihi batas, finalisasi attempt sebagai gagal permanen dengan `OUTBOUND_PAYLOAD_TOO_LARGE` dan execution `dead_letter`. Jangan isi status HTTP target dan jangan jadwalkan ulang. Anggaran byte per step ditunda ke [backlog pasca-MVP](docs/post-mvp.md).

### Operasi proses

- **Health & Metrics:** `GET /healthz` pada API dan `ALURJET_METRICS_ADDR` (default `:9090`, listen `0.0.0.0` di kontainer; dipublikasikan ke `127.0.0.1:9090` untuk API dan `127.0.0.1:9091` untuk worker di Compose) memeriksa DB (`PingContext` + status `schema_migrations` terpasang dan tidak dirty, timeout 1 detik) serta mengembalikan `200 {"status":"ok"}` atau `503 INTERNAL_ERROR` ([ADR-009](docs/ai/decisions.md)). Subcommand `alurjet healthcheck` dipakai oleh Docker Compose healthcheck pada image non-root tanpa shell. Endpoint `/metrics` mengekspos metrik Prometheus tanpa label `slug`: `alurjet_executions{status}` (dengan `retry_scheduled` sebagai status turunan), `alurjet_oldest_ready_age_seconds`, `alurjet_attempts_total{outcome}`, `alurjet_attempt_duration_seconds`, `alurjet_ingest_total{result}`, dan `alurjet_lease_recoveries_total`. Worker memperbarui gauge antrean saat startup dan secara berkala setiap `10s`.
- **Retensi data:** Worker menjalankan pembersihan bertahap saat startup dan setiap `1h` (batch `500`, maks `100` batch per siklus) untuk execution berstatus terminal (`succeeded`, `dead_letter`) yang `updated_at`-nya lebih tua dari `ALURJET_RETENTION_DAYS` (default `14`; `0` menonaktifkan) memakai `DATE_SUB(UTC_TIMESTAMP(3), INTERVAL ? DAY)`. Execution `pending` dan `running` tidak pernah dihapus. Karena `execution_attempts` memakai `ON DELETE CASCADE` dan `replayed_from_id` memakai `ON DELETE SET NULL`, riwayat attempt ikut bersih dan lineage parent yang sudah terhapus menjadi `null`.
- **Graceful shutdown:** saat SIGTERM atau SIGINT, API berhenti menerima koneksi dan menunggu request berjalan. Worker berhenti mengambil claim baru dan menunggu attempt aktif sampai `ALURJET_SHUTDOWN_TIMEOUT` (awal `25s`, dengan `stop_grace_period: 30s` di Compose). Attempt yang belum selesai dipulihkan oleh recovery lease.
- **Multi-instance:** beberapa replika API dan worker didukung karena claim memakai `SKIP LOCKED`. Admin key, peta token webhook, dan variabel `ALURJET_FLOW_*` dibaca saat startup (mendukung `*_FILE`), jadi perubahan memerlukan restart proses.
- **Konkurensi worker:** `ALURJET_WORKER_CONCURRENCY` (awal 4) menentukan jumlah attempt paralel per proses. Recovery berjalan setiap `ALURJET_WORKER_RECOVERY_INTERVAL` (awal 15 detik) dengan batch `ALURJET_WORKER_RECOVERY_BATCH` (awal 50).

### Klasifikasi hasil dan retry

Batasi header respons target melalui `Transport.MaxResponseHeaderBytes` dengan `ALURJET_MAX_RESPONSE_HEADER_BYTES` (awal 64 KiB). Setelah memperoleh status final, klasifikasikan dari status dan tutup `response.Body` tanpa membaca, menyimpan, atau mencatat isinya pada MVP. Gunakan context attempt yang sudah dibatasi waktu. Respons `2xx` tetap sukses ketika body besar atau lambat. Jika transport gagal sebelum status valid, gunakan klasifikasi transport yang ada dan kosongkan `http_status`.

Implementasikan keputusan sukses, retry, dan gagal permanen bersama finalisasi M2. Jika hasilnya retryable dan masih ada jatah, finalisasi menutup attempt saat ini dan mengembalikan status execution ke `pending` (terekspos sebagai `retry_scheduled` di API/metrik karena `attempts > 0`) dengan `available_at` masa depan dalam satu transaksi. Poller hanya mengklaim saat due.

- HTTP `2xx` menyelesaikan execution (`succeeded`). HTTP `408`, `429`, `5xx`, timeout, dan kegagalan transport sementara mencoba lagi bila jatah tersedia.
- Error validasi atau mapping, `OUTBOUND_PAYLOAD_TOO_LARGE`, `HEADER_RESOLVE_FAILED`, penolakan keamanan outbound, kegagalan verifikasi TLS, respons HTTP di luar `2xx`/`408`/`429`/`5xx`, dan error transport yang tidak diklasifikasikan sementara bersifat permanen (`dead_letter`). Hasil retryable dengan jatah habis juga berakhir sebagai `dead_letter`.
- **Backoff & `Retry-After`:** backoff untuk attempt gagal ke-`n` adalah `min(initialDelay × 2^(n-1), 60s)` dengan **jitter ±20%** (sumber acak dapat disuntik untuk tes deterministik). Pada respons `429` atau `503` yang membawa header `Retry-After` valid (detik atau HTTP-date), gunakan nilai tersebut dengan **cap maksimum `60s`** (nilai negatif/invalid kembali ke backoff standar) ([ADR-009](docs/ai/decisions.md)). Hitung `available_at` dari `db_now`. Default 3 attempts dan `initialDelay` 2 detik. Percobaan pertama dihitung saat claim.

### Replay

Hanya execution `dead_letter` yang dapat di-replay. Endpoint `POST /api/v1/executions/{id}/replay` menerima query opsional `use_current_flow` (`true` atau `false`, default `false`, lihat [ADR-008](docs/ai/decisions.md)):
- **Default (`false`):** menyalin payload, snapshot, dan `outbound_idempotency_key` dari execution asal.
- **`use_current_flow=true`:** payload dan `outbound_idempotency_key` tetap dari execution asal, tetapi snapshot diambil dari definisi flow terkini (committed) pada saat replay. `flow_id` tidak berubah.

Replay membuat execution `pending` baru (`attempts=0`, `available_at = UTC_TIMESTAMP(3)`, `replayed_from_id` menunjuk `id` internal asal) tanpa `event_id` sehingga unique key webhook tetap terpisah. Header `Idempotency-Key` pada request replay wajib dan scoped ke ID asal. Insert pertama menerapkan kebijakan kuota lunak flow asal dan mengembalikan `202` setelah commit. Request ulang/serentak dengan key yang sama diperiksa sebelum kuota dan mengembalikan ID replay yang sama (tanpa membandingkan ulang nilai `use_current_flow`). Outbound key tetap dari asal pada v0.1.0; jika payload perlu diganti, kirim event baru dengan `X-Event-ID` baru.

### State machine

Status tersimpan di tabel `executions` terdiri dari 4 nilai (`pending`, `running`, `succeeded`, `dead_letter`). Status `retry_scheduled` pada API dan metrik adalah **status turunan** (`status = 'pending' AND attempts > 0`) ([ADR-007](docs/ai/decisions.md)):

```mermaid
stateDiagram-v2
  [*] --> pending: ingest / replay (attempts = 0)
  pending --> running: claim (attempts + 1)
  running --> succeeded: HTTP 2xx
  running --> pending: retryable failure / lease expired, jatah tersisa (tampil retry_scheduled)
  running --> dead_letter: permanent failure / jatah habis
```

**Semantik at-least-once:** kirim header `Idempotency-Key` dari `outbound_idempotency_key` pada setiap POST, termasuk retry dan replay. Request bisa dikirim lagi setelah timeout atau crash. Pencegahan efek ganda bergantung pada kontrak idempotensi target dan masa berlakunya.

## 6. Flow DSL (MVP)

```yaml
apiVersion: alurjet/v1
kind: Flow
metadata:
  name: Order to API
  slug: order-to-api
spec:
  trigger:
    type: webhook
  steps:
    - id: validate
      type: validate
      required: [order_id, total]
    - id: mapping
      type: transform
      fields:
        orderNumber: "$.order_id"
        amount: "$.total"
    - id: forward
      type: http
      method: POST
      url: "${ALURJET_FLOW_TARGET_URL}/orders"
      headers:                       # opsional
        Authorization: "Bearer ${ALURJET_FLOW_TARGET_TOKEN}"
      timeout: 5s
  retry:
    maxAttempts: 3
    initialDelay: 2s
```

- Flow berisi 1–3 step dalam **urutan tetap**: maksimal satu `validate` (opsional), maksimal satu `transform` (opsional), dan tepat satu `http` di posisi terakhir, dengan ID step unik ([ADR-009](docs/ai/decisions.md)). Setiap attempt menjalankan flow dari payload snapshot awal.
- `validate.required` wajib nonkosong (minimal 1 field top-level); nilai `null` atau tidak ada gagal dengan `VALIDATION_FAILED`. `transform.fields` wajib nonkosong (1–64 field) dan hanya menerima `$.field` atau `$.object.field`. Jika path ditemukan namun nilainya `null`, nilai `null` diteruskan apa adanya; jika segmen perantara bukan objek (`null`/primitif/array) atau key tidak ada, gagal permanen dengan `MAPPING_PATH_NOT_FOUND`. Pertahankan token angka JSON dari ingest, penyimpanan, dan pemetaan sampai serialisasi outbound (`json.RawMessage` / `json.Number`, tanpa `float64`).
- **URL:** resolve placeholder dengan prefix `ALURJET_FLOW_` saat create/update dan simpan hasilnya di definisi terkompilasi. Placeholder yang tidak didukung atau bernilai kosong membuat konfigurasi ditolak (`422 INVALID_FLOW`). Timeout `http` yang melebihi `ALURJET_WORKER_ATTEMPT_TIMEOUT` ditolak `422 INVALID_FLOW` saat import.
- **Header target** ([ADR-003](docs/ai/decisions.md)): saat create/update, validasi bahwa setiap placeholder berawalan `ALURJET_FLOW_` dan variabelnya nonkosong, tetapi simpan template, bukan nilainya. Worker meresolusi nilai dari environment saat dispatch. Secret tidak masuk DB, snapshot, atau response API. Variabel hilang atau kosong saat dispatch menghasilkan kegagalan permanen `HEADER_RESOLVE_FAILED`, sehingga API dan worker harus memakai environment yang sama. Batas: maksimum 10 header, nama berupa token HTTP valid, nilai tanpa CR/LF. Header terlarang: `Host`, `Content-Length`, `Content-Type`, `Transfer-Encoding`, `Connection`, `Idempotency-Key`, `Proxy-*`. Konektor selalu mengirim `Content-Type: application/json`.
- Terapkan batas ukuran body dan kebijakan outbound di §8.

Spesifikasi detail: [docs/guides/flow-configuration.md](docs/guides/flow-configuration.md).

## 7. REST API (kontrak v0.1.0)

| Method | Path | Fungsi |
|---|---|---|
| `GET` | `/healthz` | Health check (juga tersedia di `ALURJET_METRICS_ADDR`) |
| `GET` | `/metrics` | Metrik Prometheus pada `ALURJET_METRICS_ADDR` |
| `POST` | `/api/v1/flows` | Import YAML flow |
| `GET` | `/api/v1/flows` | List flow |
| `GET` | `/api/v1/flows/{slug}` | Detail flow |
| `PUT` | `/api/v1/flows/{slug}` | Update YAML flow |
| `POST` | `/api/v1/webhooks/{slug}` | Terima event -> `202` |
| `GET` | `/api/v1/executions` | List/filter executions (`flow`, `status`, `event_id`, `page`, `limit`) |
| `GET` | `/api/v1/executions/{id}` | Status dan attempt history (berdasarkan `public_id`) |
| `POST` | `/api/v1/executions/{id}/replay` | Replay dead-letter execution (opsional `?use_current_flow=true`) |

Kontrak HTTP lengkap dipelihara di satu sumber OpenAPI statis (`docs/openapi.yaml`), tanpa anotasi Swaggo ([ADR-009](docs/ai/decisions.md)). Semua respons HTTP menyertakan header `X-Request-ID`.

Management API memakai `Authorization: Bearer <ALURJET_ADMIN_API_KEY>`. Webhook memakai header `X-Webhook-Token` dengan token khusus slug dan `X-Event-ID`. Operator memasok objek JSON `ALURJET_WEBHOOK_TOKENS_JSON` ke proses API dengan key slug dan value token. Tolak JSON invalid, slug duplikat, token kosong, token yang sama untuk beberapa slug, dan token yang sama dengan admin key. Flow dapat diimpor sebelum token tersedia. Request tanpa binding atau dengan token salah mendapat `401` generik sebelum lookup flow atau deduplikasi. Setelah token valid, flow yang belum ada tetap mengikuti `404`. Token dikelola terpisah dari YAML, snapshot, dan worker.

MVP tidak menyediakan `DELETE` atau penonaktifan flow, dan slug tidak dapat diubah. `PUT` hanya memperbarui definisi untuk event baru. Execution aktif tetap memakai snapshot lama.

Lihat [referensi API](docs/reference/api.md) untuk kontrak dan contoh request, serta [referensi error HTTP](docs/reference/errors.md).

## 8. Security & logging yang cukup untuk MVP

- Rahasiakan API key/token lewat `.env` dan jangan commit nilainya; aktifkan HTTPS melalui reverse proxy di lingkungan publik.
- Gunakan perbandingan token yang aman terhadap timing pada binding slug yang tepat; batasi body size, timeout, jumlah step, dan concurrency worker.
- Saat create/update, izinkan URL absolut dengan origin yang cocok persis dengan `ALURJET_ALLOWED_ORIGINS` (comma-separated, trim spasi, tanpa path/trailing slash, normalisasi lowercase scheme/host dan port default `http:80`/`https:443`). Tolak userinfo dan fragmen. Gunakan HTTPS untuk target biasa. Ulangi pengecualian & pengecekan origin dengan kebijakan aktif sebelum dispatch, termasuk untuk retry dan replay snapshot lama.
- Gunakan resolver/dialer yang memeriksa IP saat koneksi dibuat, menolak alamat yang tidak dapat dirutekan secara publik (termasuk private, loopback, link-local, carrier-grade NAT, multicast, dan alamat khusus/reserved; normalisasi IPv4-mapped IPv6 sebelum klasifikasi), dan membuka koneksi langsung ke IP yang lolos tanpa resolusi kedua. Pertahankan hostname URL asli untuk HTTP Host dan verifikasi TLS. Karena pemeriksaan berjalan pada setiap alamat yang akan dihubungi, alamat terlarang dalam jawaban DNS tidak pernah dihubungi. MVP tidak menolak jawaban DNS campuran secara terpisah ([ADR-006](docs/ai/decisions.md)). Nonaktifkan redirect dan penggunaan proxy dari environment pada client outbound.
- Profil Compose demo boleh mengizinkan origin HTTP dan IP privat hanya untuk satu origin yang tercantum pada `ALURJET_DEV_PRIVATE_ORIGIN` **dan** allowlist ([ADR-009](docs/ai/decisions.md)). Default runtime untuk pengecualian ini kosong. Loopback, link-local, alamat metadata, multicast, dan unspecified tetap ditolak. Port demo API (`8080`), metrik API (`9090`), metrik worker (`9091`), dan mock receiver (`8081`, untuk inspeksi `/_received` pada Quickstart) hanya dipublikasikan ke `127.0.0.1`.
- Logging JSON via `slog`: `event`, `request_id`, `execution_id`, `flow_slug`, `attempt`, `duration_ms`, `error_code`.
- Jangan mencatat `Authorization`, webhook token, nilai header target, atau payload mentah secara default.
- Brute-force token: MVP belum memiliki rate limit untuk autentikasi gagal. Pasang rate limit di reverse proxy dan gunakan secret acak minimal 32 karakter (diperiksa saat startup). Webhook belum memakai HMAC atau timestamp, jadi replay request oleh pihak yang memegang token tidak dicegah selain lewat dedup event ID. Rotasi admin key dan token dilakukan lewat restart proses.
- Error response ke user memakai `code` dan `message` yang tidak mengandung credential/stack trace.
- Integrasi ini demo self-hosted; jangan menganggapnya enterprise-ready.

## 9. Strategi pengujian

Matriks skenario uji lengkap (unit, controller, fuzz detektor duplicate key JSON, integrasi MySQL `READ COMMITTED`, `EXPLAIN` query claim, race lease dengan barrier/row lock, SSRF dialer terkontrol, `Retry-After`, replay `use_current_flow`, retensi, dan E2E presisi angka) dikelola di satu sumber: [matriks verifikasi](docs/ai/verification.md).

Untuk race lease, seed state dengan waktu MySQL, gunakan waktu keputusan tetap pada unit test predicate, dan sinkronkan urutan lock dengan barrier/lock wait pada integrasi MySQL tanpa `sleep` sebagai penentu urutan. CI minimum menjalankan `gofmt`, `golangci-lint`, `go test -race ./...` (runner Linux), dan tes integrasi MySQL memakai service container `mysql:8.4`.

## 10. Trade-offs & batasan yang diketahui

- **MySQL queue** sederhana dan bebas masalah dual-write, tetapi bukan pengganti broker pada throughput tinggi.
- **Kuota lunak per flow** tanpa lock row flow menghindari serialisasi ingest, dengan konsekuensi kuota dapat terlampaui sebanyak jumlah request serentak ([ADR-007](docs/ai/decisions.md)).
- **Pool worker bersama** belum mengisolasi fairness antar flow: satu flow dengan target lambat dapat menyita slot flow lain.
- **Urutan eksekusi tidak dijamin**, dan **delivery bersifat at-least-once** (bukan exactly-once). Fencing token melindungi state DB, bukan efek samping di target.
- **Jendela dedup = masa retensi** (`ALURJET_RETENTION_DAYS`, default 14 hari). Event yang dikirim ulang setelah baris terminal dihapus menjadi execution baru.
- **Replay dengan outbound key asal** mencegah efek ganda, namun pada target yang menyimpan hasil gagal per `Idempotency-Key`, replay bisa menerima respons lama.
- **Kontrak inbound v0.1.0** mewajibkan `X-Webhook-Token` dan `X-Event-ID` statis; penyedia seperti Stripe/GitHub didukung mulai v0.2.0.
- **Single admin key & tanpa UI**: OpenAPI, `curl`, `/metrics`, dan execution API adalah antarmuka operasional awal.

Lanjutkan implementasi melalui [ROADMAP.md](ROADMAP.md). Dokumentasi penggunaan tersedia di [docs/README.md](docs/README.md).
