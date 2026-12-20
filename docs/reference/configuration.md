# Referensi konfigurasi lingkungan

Tabel ini mengikuti nilai contoh di [.env.example](../../.env.example). Nilai contoh digunakan untuk demo lokal dan perlu diganti sesuai lingkungan.

| Variabel | Nilai contoh | Kegunaan |
|---|---|---|
| `ALURJET_HTTP_ADDR` | `:8080` | Alamat listener API |
| `ALURJET_METRICS_ADDR` | `:9090` | Alamat listener `/metrics` dan `/healthz` pada API dan worker (`0.0.0.0:9090` di dalam kontainer; dipublikasikan ke `127.0.0.1:9090` untuk API dan `127.0.0.1:9091` untuk worker pada Compose) |
| `ALURJET_MYSQL_HOST`, `ALURJET_MYSQL_PORT` | `mysql`, `3306` | Host dan port MySQL untuk API, worker, serta migrator |
| `ALURJET_MYSQL_DATABASE`, `ALURJET_MYSQL_USER` | `alurjet`, `alurjet` | Database dan user bersama. Compose memakai nilai yang sama untuk menyiapkan MySQL |
| `ALURJET_MYSQL_PASSWORD` | Placeholder | Password user aplikasi dan migrator (mendukung `ALURJET_MYSQL_PASSWORD_FILE`). Ganti sebelum volume demo diinisialisasi |
| `ALURJET_MYSQL_ROOT_PASSWORD` | Placeholder | Password root yang terpisah, hanya untuk inisialisasi service MySQL pada Compose demo |
| `ALURJET_ADMIN_API_KEY` | Placeholder | Rahasia untuk management API (mendukung `ALURJET_ADMIN_API_KEY_FILE`) |
| `ALURJET_WEBHOOK_TOKENS_JSON` | `{"order-to-api":"<token>"}` | Peta slug ke token unik untuk proses API (default `{}` bila kosong; mendukung `ALURJET_WEBHOOK_TOKENS_JSON_FILE`). Siapkan token untuk setiap flow yang menerima webhook |
| `ALURJET_FLOW_TARGET_URL` | `http://mock-api:8081` | Origin yang dipakai oleh flow contoh |
| `ALURJET_ALLOWED_ORIGINS` | `http://mock-api:8081` | Allowlist origin (default kosong; comma-separated, tanpa path/trailing slash; dinormalisasi lowercase dan port default) |
| `ALURJET_DEV_PRIVATE_ORIGIN` | `http://mock-api:8081` | Pengecualian satu origin untuk demo privat. Kosongkan di luar demo |
| `ALURJET_MOCK_MODE` | `success` | Mode mock receiver. Pilihan lain adalah `fail_once` dan `always_fail` |
| `ALURJET_WORKER_POLL_INTERVAL` | `2s` | Interval polling worker saat antrean kosong |
| `ALURJET_WORKER_ATTEMPT_TIMEOUT` | `15s` | Anggaran waktu satu attempt (termasuk claim commit & HTTP) |
| `ALURJET_WORKER_LEASE_DURATION` | `60s` | Durasi lease execution |
| `ALURJET_MAX_PAYLOAD_BYTES` | `1048576` | Batas ukuran body payload masuk |
| `ALURJET_MAX_OUTBOUND_BYTES` | `1048576` | Batas byte body JSON final sebelum DNS dan koneksi outbound. Harus positif |
| `ALURJET_MAX_ACTIVE_PER_FLOW` | `250` | Kuota lunak per flow untuk execution aktif (`pending` dan `running`) |
| `ALURJET_WORKER_CONCURRENCY` | `4` | Jumlah attempt paralel per proses worker |
| `ALURJET_RETENTION_DAYS` | `14` | Masa simpan execution terminal (`succeeded`, `dead_letter`) dalam hari (`0` menonaktifkan). Menentukan jendela dedup |
| `ALURJET_MYSQL_MAX_OPEN_CONNS` | `20` | Batas koneksi terbuka ke MySQL per proses (`MaxIdleConns = max(MaxOpenConns/2, 1)` & `ConnMaxLifetime = 5m` diatur otomatis) |
| `ALURJET_MOCK_PORT` | `8081` | Port mock receiver di jaringan Compose (dipublikasikan ke `127.0.0.1:8081` untuk demo) |
| `ALURJET_FLOW_*` (mis. `ALURJET_FLOW_TARGET_TOKEN`) | Placeholder | Variabel yang dirujuk flow (mendukung `<VAR>_FILE`). Dipakai untuk URL (saat import) dan `headers` (saat dispatch). API dan worker harus menerima nilai yang sama |
| `ALURJET_LOG_LEVEL` | `info` | Level log aplikasi (`debug`, `info`, `warn`/`warning`, `error`) |

### Parameter tuning opsional (punya default di aplikasi)

Variabel berikut tidak wajib diisi di `.env`; cukup ubah bila diperlukan:

| Variabel | Default | Kegunaan |
|---|---|---|
| `ALURJET_MAX_RESPONSE_HEADER_BYTES` | `65536` | Batas byte header respons HTTP target |
| `ALURJET_MAX_FLOW_YAML_BYTES` | `65536` | Batas ukuran body YAML pada create/update flow |
| `ALURJET_WORKER_RECOVERY_INTERVAL` | `15s` | Jeda antar pemindaian lease kedaluwarsa |
| `ALURJET_WORKER_RECOVERY_BATCH` | `50` | Jumlah maksimum execution yang dipulihkan per pemindaian |
| `ALURJET_SHUTDOWN_TIMEOUT` | `25s` | Waktu tunggu attempt & request berjalan saat SIGTERM (harus `>= attempt_timeout + 10s`; Compose `stop_grace_period: 30s`) |

### Validasi startup & konvensi rahasia

- Variabel wajib tanpa default pada binary aplikasi: `ALURJET_MYSQL_PASSWORD` (juga untuk `alurjet migrate`) dan `ALURJET_ADMIN_API_KEY` (untuk `alurjet api`/`worker`); `ALURJET_MYSQL_ROOT_PASSWORD` hanya dipakai oleh service `mysql` di `docker-compose.yml`.
- Batas ukuran dan kapasitas harus positif; `ALURJET_RETENTION_DAYS >= 0`.
- `ALURJET_ADMIN_API_KEY` dan setiap token webhook harus acak dan minimal 32 karakter, unik antar slug, dan berbeda dari admin key; startup gagal (exit nonnol tanpa mencetak nilai rahasia) bila tidak terpenuhi.
- Wajib `0 < ALURJET_WORKER_ATTEMPT_TIMEOUT < ALURJET_WORKER_LEASE_DURATION` dan `ALURJET_SHUTDOWN_TIMEOUT >= ALURJET_WORKER_ATTEMPT_TIMEOUT + 10s`.
- **Konvensi `*_FILE`:** untuk variabel rahasia (`ALURJET_MYSQL_PASSWORD`, `ALURJET_ADMIN_API_KEY`, `ALURJET_WEBHOOK_TOKENS_JSON`, dan `ALURJET_FLOW_*`), jika `<VAR>_FILE` diset, aplikasi membaca nilainya dari berkas tersebut (whitespace/newline di ujung di-trim). Jika keduanya diset sekaligus, startup gagal dengan error konfigurasi jelas.
- Ambang global antrean (`ALURJET_ACTIVE_HIGH_WATERMARK`) ditunda ke [backlog pasca-MVP](../post-mvp.md).

Semua variabel dibaca saat startup. Perubahan nilai, termasuk rotasi token dan `ALURJET_FLOW_*`, memerlukan restart proses. Konfigurasi timeout HTTP pada flow dibatasi oleh anggaran attempt. Jika variabel URL berubah, impor ulang atau perbarui flow untuk menerapkannya ke event baru. Snapshot lama tetap memakai URL yang sudah tersimpan.

Lihat [konfigurasi YAML](../guides/flow-configuration.md), [keamanan](../operations/security.md), dan [deployment](../operations/deployment.md).

[Kembali ke indeks dokumentasi](../README.md)
