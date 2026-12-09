# Catatan keputusan AlurJet (ADR)

Keputusan teknis lengkap berada di [desain sistem](../../SYSTEM_DESIGN.md). File ini mencatat alasan, alternatif, dan konsekuensi. Tambahkan ADR baru di bagian bawah dengan nomor berikutnya. Jangan menulis ulang ADR lama. Jika keputusan berubah, tambahkan ADR baru dan ubah status yang lama menjadi `Digantikan oleh ADR-NNN`.

Format: **Status**, **Tanggal**, **Konteks**, **Keputusan**, **Alternatif**, **Konsekuensi**. Bukti eksekusi per tugas masuk ke [worklog](worklog.md).

## Ringkasan

| ADR | Keputusan | Status |
|---|---|---|
| 001 | Kontrak inti blueprint (antrean MySQL, satu HTTP POST terakhir, dedup byte body, replay, token per slug, recovery M2) | Diterima |
| 002 | Paket hemat: tunda ambang global dan anggaran byte per transform | Diterima |
| 003 | Header target lewat template dengan resolusi saat dispatch | Diterima |
| 004 | Skema ID dan collation | Digantikan oleh ADR-007 |
| 005 | Toolchain dan versi | Diterima |
| 006 | Penyederhanaan M2 dan module path | Diterima (bagian healthcheck worker digantikan ADR-009) |
| 007 | Skema antrean: PK `BIGINT`, `public_id`, dan status `pending` tunggal | Diterima |
| 008 | Replay dengan flow terkini (`use_current_flow`) | Diterima |
| 009 | Operabilitas & penyederhanaan v0.1.0 (metrik, worker port, `alurjet migrate`, retensi, DSL 1+1+1, OpenAPI, `X-Request-ID`, `Retry-After` cap) | Diterima |

## ADR-001 — Kontrak inti blueprint

- **Status:** Diterima. **Tanggal:** 2026-11-23 (dicatat ulang 2026-11-26).
- **Konteks:** MVP harus menunjukkan alur webhook sampai HTTP target yang dapat dilacak, dengan perilaku konkurensi yang benar.
- **Keputusan:**

| Keputusan | Dampak implementasi | Rujukan |
|---|---|---|
| MySQL adalah penyimpanan dan antrean | Job langsung siap setelah commit, claim dan riwayat attempt atomik | Desain §§4–5 |
| Tepat satu HTTP POST di step terakhir | Worker dapat mengulang flow dari snapshot pada setiap attempt | Desain §6 |
| Dedup webhook membandingkan byte body | ID sama dan byte berbeda menghasilkan `409`; replay memiliki key request tersendiri | Desain §5 |
| Kapasitas berlaku untuk insert execution baru | Deduplikasi yang sudah commit tetap bisa dibaca. Kuota per flow ketat | Desain §5 |
| Connector memakai status target dan membatasi header | Body target ditutup tanpa dibaca pada MVP | Desain §5 |
| Replay mempertahankan snapshot dan outbound key asal | Perubahan flow berlaku untuk event baru, sedangkan kebijakan outbound aktif tetap diperiksa | Desain §§5, 8 |
| JSON mempertahankan token angka sejak ingest | Worker memeriksa presisi hingga serialisasi POST | Desain §§4–6, 9 |
| Token webhook terikat slug | Satu token untuk satu flow, diatur oleh operator melalui konfigurasi API | Desain §§7–8 |
| Recovery minimum tersedia sejak M2 | Restart worker memulihkan lease expired; retry memakai outbound key yang sama | Desain §5 dan roadmap |

- **Alternatif:** broker pesan (Redis/NATS) ditolak karena menambah komponen operasional tanpa kebutuhan terukur.
- **Konsekuensi:** throughput dibatasi polling MySQL. Evaluasi broker ada di [backlog pasca-MVP](../post-mvp.md).

## ADR-002 — Paket hemat: pemangkasan cakupan

- **Status:** Diterima. **Tanggal:** 2026-11-26.
- **Konteks:** Estimasi 6–8 minggu part-time terlalu optimistis untuk cakupan awal. Ambang global dan anggaran byte per transform paling mahal dibanding manfaat demonya.
- **Keputusan:**
  - Tunda `ALURJET_ACTIVE_HIGH_WATERMARK` dan `503 SYSTEM_BACKPRESSURE`. Kuota per flow (`429 FLOW_CAPACITY_EXCEEDED`) tetap ada.
  - Ganti anggaran byte per transform dengan tiga kontrol: batas payload masuk, maksimum 64 field transform, dan pemeriksaan body final terhadap `ALURJET_MAX_OUTBOUND_BYTES` sebelum DNS.
  - Pertahankan kebijakan jaringan penuh (origin, validasi IP saat dial, tanpa redirect).
- **Alternatif:** mempertahankan semua (ditolak: risiko jadwal), menunda juga replay idempoten (ditolak: replay sudah bagian inti demo).
- **Konsekuensi:** satu error code dan satu variabel lingkungan hilang. Beban global antrean tidak dibatasi, jadi operator bergantung pada kuota per flow dan jumlah flow. Item yang ditunda dicatat di backlog pasca-MVP.

## ADR-003 — Header target lewat template, resolusi saat dispatch

- **Status:** Diterima. **Tanggal:** 2026-11-26.
- **Konteks:** Hampir semua API target memerlukan `Authorization` atau API key. Step `http` awal tidak punya header kustom.
- **Keputusan:** Step `http` menerima `headers`. Nilai memakai placeholder `${ALURJET_FLOW_*}`. Saat create/update, sistem hanya memvalidasi nama placeholder dan variabel nonkosong, lalu menyimpan template. Worker meresolusi dari environment saat dispatch. Batas dan daftar header terlarang ada di [desain §6](../../SYSTEM_DESIGN.md).
- **Alternatif:** menyimpan nilai terkompilasi di snapshot (ditolak: secret masuk DB dan response). Tidak mendukung header (ditolak: demo tidak realistis).
- **Konsekuensi:** API dan worker harus memakai environment yang sama. Rotasi secret tidak memerlukan impor ulang, tetapi memerlukan restart proses. Variabel hilang menghasilkan `HEADER_RESOLVE_FAILED` (permanen). Nilai header tidak pernah dicatat di log atau response.

## ADR-004 — Skema ID dan collation

- **Status:** Digantikan oleh [ADR-007](#adr-007--skema-antrean-pk-bigint-public_id-dan-status-pending-tunggal). **Tanggal:** 2026-11-26.
- **Konteks:** `event_id` dan `replay_request_key` harus dibandingkan case-sensitive. Dokumen memakai ID integer untuk flow dan UUID untuk execution tanpa tipe kolom.
- **Keputusan:** `flows.id` `BIGINT UNSIGNED` auto-increment. `executions.id` UUID v4 `CHAR(36)`. Kolom kunci `ascii_bin`. Waktu `DATETIME(3)` UTC. Skema lengkap di [referensi database](../reference/database.md).
- **Alternatif:** UUID v7 `BINARY(16)` (lebih efisien untuk indeks, lebih sulit dibaca saat debugging).
- **Konsekuensi:** ID mudah dibaca di log dan curl. Indeks UUID acak sedikit kurang efisien, dapat dievaluasi lagi setelah pengukuran.

## ADR-005 — Toolchain dan versi

- **Status:** Diterima. **Tanggal:** 2026-11-26.
- **Konteks:** Dokumen awal tidak menetapkan versi sehingga build dan perilaku dapat berbeda antar mesin.
- **Keputusan:** Go 1.23+, Fiber v2, MySQL 8.4 LTS, golang-migrate v4, `yaml.v3`, golangci-lint. Tes integrasi memakai Docker Compose terpisah (`docker-compose.test.yml`), tanpa testcontainers.
- **Alternatif:** Fiber v3 (ditolak: baru dan API masih berubah), testcontainers-go (ditolak: dependency tambahan).
- **Konsekuensi:** Docker wajib untuk tes integrasi. Pengembangan di Windows dijelaskan di [panduan pengembangan](../getting-started/development.md).

## ADR-006 — Penyederhanaan M2 dan module path

- **Status:** Diterima. **Tanggal:** 2026-11-26.
- **Konteks:** M2 memuat dialer yang mengunci IP, kuota dengan lock flow, claim dan recovery lease, serta matriks tes yang rinci. Estimasi dua minggu tidak realistis. Perlu versi yang sederhana tetapi tetap memenuhi kontrak inti.
- **Keputusan:**
  - Dialer memeriksa setiap alamat yang akan dihubungi lewat `net.Dialer.Control` dengan daftar CIDR eksplisit. Tidak ada penolakan terpisah untuk jawaban DNS campuran. Alamat terlarang tetap tidak pernah dihubungi.
  - Worker tidak memiliki healthcheck Compose. API dan worker tetap menunggu `migrate`.
  - Tes M2 dibatasi pada bukti inti: satu claim per execution, finalisasi setelah expiry ditolak, dan satu skenario crash lalu recovery. Rollback claim, batas expiry tepat, recovery serentak, dan crash pada attempt terakhir dipindah ke M3.
  - Jadwal: M2 minggu 3–5, M3 minggu 6–7, M4 minggu 8. Estimasi ditinjau ulang setelah ALJ-02.
  - Module path adalah `github.com/lathief/AlurJet`. Go 1.23.1 terpasang di mesin pengembangan.
- **Alternatif:** memangkas lease atau kuota dari M2 (ditolak: keduanya kontrak inti). Menunda seluruh pemeriksaan IP (ditolak: risiko SSRF).
- **Konsekuensi:** kebijakan jaringan sedikit lebih longgar secara formal tetapi sama amannya terhadap SSRF. Kegagalan worker terdeteksi dari log atau execution yang tertahan `pending`. Bukti konkurensi yang lebih kuat datang di M3, sehingga M2 dapat dinyatakan selesai sebelum semua race teruji. Modul memakai huruf kapital sesuai nama repository. Go mengizinkannya, tetapi semua impor internal harus memakai kapitalisasi yang sama.

## ADR-007 — Skema antrean: PK `BIGINT`, `public_id`, dan status `pending` tunggal

- **Status:** Diterima. **Tanggal:** 2026-11-26 (diselaraskan ke desain 2026-12-09). Menggantikan ADR-004 dan bagian "kuota per flow ketat" pada ADR-001. DDL baru harus diverifikasi pada MySQL 8.4 sebelum menjadi migrasi di ALJ-02.
- **Konteks:**
  - PK UUID v4 `CHAR(36)` memecah halaman clustered index dan membuat setiap indeks sekunder membawa 36 byte.
  - Query claim `status IN ('pending','retry_scheduled') ORDER BY available_at, id` pada indeks `(status, available_at, id)` kemungkinan memecah scan menjadi dua rentang dan memicu filesort. Hal ini belum diukur.
  - Lock row flow untuk kuota ketat menyerialkan ingest per flow.
- **Keputusan:**
  - `executions.id` bertipe `BIGINT UNSIGNED` auto-increment dan menjadi PK serta target FK, termasuk `execution_attempts.execution_id` dan `replayed_from_id`. `public_id` `CHAR(36)` (UUID v4, unik) dipakai API sebagai `execution_id`. `outbound_idempotency_key` diisi dari `public_id` saat ingest dan disalin saat replay.
  - Tabel `flow_versions` tidak dibuat. `flow_snapshot` tetap disimpan di execution.
  - Status tersimpan: `pending`, `running`, `succeeded`, `dead_letter`. Retry dan recovery lease memindahkan execution kembali ke `pending` dengan `available_at` di masa depan dan `attempts > 0`. Nilai `retry_scheduled` tetap muncul di API, metrik, dan dokumentasi pengguna sebagai status turunan (`pending` dengan `attempts > 0`). Filter `status=retry_scheduled` dipetakan ke kondisi itu.
  - Query claim hanya memilih `id`: `status = 'pending' AND available_at <= db_now ORDER BY available_at, id LIMIT 1 FOR UPDATE SKIP LOCKED`. Payload dan snapshot dimuat setelah lock.
  - Kuota per flow lunak. Execution aktif (`pending` dan `running`) dihitung lewat probe berindeks tanpa lock row flow. Dedup dijamin unique key `(flow_id, event_id)`.
- **Alternatif:**
  - Mempertahankan `retry_scheduled` sebagai status tersimpan dengan `UNION ALL` per status (ditolak: dua status dan dua query untuk satu antrean).
  - UUID v7 `BINARY(16)` sebagai PK (ditolak: sulit dibaca saat debugging, sedangkan `public_id` memberi keterbacaan dengan PK kecil).
  - Tabel `flow_versions` (ditolak: tambahan tabel dan join tanpa manfaat terukur).
  - Kuota ketat dengan lock row flow (ditolak: menyerialkan ingest per flow, padahal tujuannya hanya melindungi database).
- **Konsekuensi:**
  - `pending` punya dua makna (belum pernah dicoba dan menunggu retry) yang dibedakan oleh `attempts`. Metrik `alurjet_executions{status}` menghitung `retry_scheduled` dari kondisi turunan, dan panduan pemecahan masalah menjelaskan "pending terus" untuk kedua kasus.
  - `CHECK` status pada DDL menjadi empat nilai. State machine di desain berubah: `running` kembali ke `pending` saat retry atau lease expired dengan jatah tersisa.
  - Baris `executions` lebih besar karena snapshot disalin per execution. Dampaknya diukur di benchmark (Task 11). Pemisahan ke tabel versi tetap menjadi langkah evolusi bila terbukti perlu.
  - Kuota dapat terlampaui sebanyak jumlah ingest serentak. Ini ditulis sebagai batasan di desain.
  - `EXPLAIN` query claim tetap dijalankan di Task 8 untuk membuktikan indeks `(status, available_at, id)` dipakai tanpa filesort.
  - Dokumen yang diselaraskan di Task 1: `SYSTEM_DESIGN.md` §4–5 (termasuk state machine), `database.md`, `api.md`, `errors.md`, `tracking-executions.md`, `troubleshooting.md`, `monitoring.md`, `verification.md`, `AGENTS.md`, dan `.env.example`.

## ADR-008 — Replay dengan flow terkini (`use_current_flow`)

- **Status:** Diterima. **Tanggal:** 2026-11-26 (diselaraskan ke desain 2026-12-09). Mengubah satu baris pada ADR-001 ("Replay mempertahankan snapshot dan outbound key asal") menjadi default, bukan satu-satunya perilaku.
- **Konteks:** Penyebab dead-letter yang paling umum adalah URL atau konfigurasi target yang salah. Replay memakai snapshot lama, sehingga memperbaiki flow tidak membantu. Pengguna juga tidak punya event asli untuk dikirim ulang, karena event itu berasal dari aplikasi pengirim.
- **Keputusan:**
  - `POST /api/v1/executions/{id}/replay` menerima query `use_current_flow` (`true` atau `false`, default `false`).
  - Default: perilaku lama. Payload, snapshot, dan outbound key disalin dari execution asal.
  - `use_current_flow=true`: payload dan outbound key tetap dari execution asal, tetapi snapshot diambil dari definisi flow terkini pada saat replay (data yang sudah commit). `flow_id` tidak berubah.
  - Request ulang dengan `Idempotency-Key` yang sama mengembalikan replay yang sudah ada tanpa memeriksa nilai `use_current_flow`. Untuk mengubah pilihan, gunakan key baru.
  - Retry otomatis tetap selalu memakai snapshot execution itu sendiri.
  - Kuota per flow, dedup replay `(replayed_from_id, replay_request_key)`, dan pemeriksaan kebijakan outbound saat dispatch tidak berubah.
- **Alternatif:**
  - Selalu memakai flow terkini (ditolak: menghilangkan reproduktibilitas dan invarian "replay memakai definisi yang sama").
  - Mengedit snapshot secara manual (ditolak: permukaan API dan risiko kesalahan bertambah).
  - Meminta pengirim mengirim event baru (ditolak: sering tidak mungkin).
- **Konsekuensi:**
  - Outbound key tetap dari asal. Jika target menyimpan hasil per `Idempotency-Key`, termasuk hasil gagal, replay bisa menerima respons lama. Replay dengan outbound key baru tetap menjadi keputusan terbuka di [review multi-peran](review-multi-peran.md#belum-diputuskan).
  - Flow terkini bisa tidak kompatibel dengan payload lama (misalnya field `required` baru). Hasilnya `VALIDATION_FAILED` dan `dead_letter` lagi. Ini diterima.
  - Tes yang perlu ditambah di `verification.md`: replay default memakai snapshot lama, `use_current_flow=true` memakai snapshot baru, dan key yang sama dengan nilai flag berbeda mengembalikan replay pertama.
  - `quickstart.md` dan `tracking-executions.md` perlu menjelaskan kapan memakai flag ini.

## ADR-009 — Operabilitas, penyederhanaan DSL/API, dan kontrak v0.1.0

- **Status:** Diterima. **Tanggal:** 2026-12-09. Menggantikan bagian "worker tanpa port/healthcheck" pada [ADR-006](#adr-006--penyederhanaan-m2-dan-module-path) dan bagian "retensi ditunda" pada [ADR-002](#adr-002--paket-hemat-pemangkasan-cakupan).
- **Konteks:** Review desain pra-implementasi menemukan inkonsistensi antara blueprint awal dengan keputusan review lanjutan, serta celah operasional (worker tanpa metrik/healthcheck, risiko `Retry-After` tak terbatas, Swaggo rawan menyimpang, rantai banyak `transform` menambah kerumitan tanpa manfaat demo, dan korelasi log belum memiliki `request_id`).
- **Keputusan:**
  - **Observabilitas & port worker:** API dan worker sama-sama mengekspos `/metrics` (Prometheus, tanpa label `slug` ber-kardinalitas tinggi) dan `/healthz` pada `ALURJET_METRICS_ADDR` (default `:9090`, listen `0.0.0.0` di dalam kontainer, dipublikasikan ke `127.0.0.1` pada Compose). Tambahkan subcommand `alurjet healthcheck` agar image non-root tanpa shell tetap dapat diperiksa Compose.
  - **Migrasi satu image:** Tambahkan subcommand `alurjet migrate` yang menanamkan SQL migrasi dengan `go:embed`. Service `migrate` Compose memakai image yang sama dengan API dan worker.
  - **Retry, jitter, dan `Retry-After`:** Terapkan jitter ±20% (sumber acak dapat disuntik untuk tes deterministik) pada backoff eksponensial. Hormati header `Retry-After` dari target pada respons `429` dan `503` (format detik atau HTTP-date), dengan **cap maksimum `60s`** (nilai tidak valid/negatif kembali ke backoff standar) agar target bermasalah tidak menahan kuota aktif flow berlama-lama.
  - **Retensi sederhana:** Worker menghapus execution terminal (`succeeded`, `dead_letter`) lebih tua dari `ALURJET_RETENTION_DAYS` (default `14`, `0` menonaktifkan) secara bertahap. Jendela deduplikasi webhook sama dengan masa retensi.
  - **Penyederhanaan DSL:** Flow dibatasi maksimal **1 `validate` → 1 `transform` → 1 `http`** dalam urutan tetap. Validasi `required` tetap asinkron di worker (`202` saat ingest → `dead_letter`).
  - **Kontrak API tunggal:** Gunakan satu berkas OpenAPI statis (`docs/openapi.yaml`) sebagai sumber kebenaran kontrak HTTP, tanpa anotasi Swaggo.
  - **Pengecualian SSRF dev:** Pertahankan `ALURJET_DEV_PRIVATE_ORIGIN` (satu origin eksplisit di allowlist, default kosong) daripada boolean flag global.
  - **Korelasi request sejak M0:** Pasang middleware `X-Request-ID` (bawaan Fiber) sejak M0 dan sertakan `request_id` di log JSON `slog`.
  - **Keamanan & batas kontrak tambahan:** Replay v0.1.0 hanya mempertahankan outbound key asal (tanpa opsi key baru dulu). Filter `GET /api/v1/executions?flow=tidak-ada` mengembalikan `200` dengan `data: []`. Dukung konvensi `*_FILE` untuk membaca secret dari file (Docker secrets). Batasi kedalaman nesting JSON webhook maksimal 64 level.
- **Alternatif:**
  - Mempertahankan Swaggo dan 1–10 step bebas (ditolak: biaya pemeliharaan dan edge case tidak sebanding untuk v0.1.0).
  - Validasi `required` sinkron saat ingest `422` (ditolak: pengirim webhook sering membuang event saat `4xx`, sedangkan `202` + `dead_letter` + replay `use_current_flow=true` lebih aman).
  - Boolean flag `ALLOW_PRIVATE_IPS` untuk demo (ditolak: risiko SSRF luas bila lupa dimatikan).
- **Konsekuensi:**
  - `go.mod` menambah satu dependency ringan untuk metrik Prometheus (`github.com/prometheus/client_golang`).
  - Batasan yang diketahui tetap dicatat eksplisit di desain: kuota per flow lunak, pool worker bersama (tanpa isolasi fairness per flow), urutan eksekusi tidak dijamin, delivery at-least-once, fencing token melindungi state DB bukan efek samping target, jendela dedup = masa retensi, dan replay dengan outbound key asal dapat menerima respons cache dari target.
