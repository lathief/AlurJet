# Review multi-peran AlurJet

> **Status:** hasil review tanggal 2026-11-26. Penyelarasan desain v0.1.0 (Task 1, termasuk ADR-007, ADR-008, ADR-009, dan aturan prioritas `AGENTS.md`) telah **diterapkan** pada dokumen utama pada 2026-12-09 (branch `docs/pre-dev-spec-refinement`). Verifikasi runtime DDL v2 pada MySQL 8.4 dan implementasi kode dimulai dari ALJ-01 / Task 3. Dokumen ini menyempurnakan [review portofolio](review-portofolio.md). Jika keduanya bertentangan, dokumen ini yang berlaku.

## Tujuan dan sudut pandang

AlurJet dibuat sebagai portofolio untuk melamar posisi backend middle atau senior di perusahaan lokal. Review ini membaca ulang rancangan dari lima sudut pandang: senior backend engineer, senior DevOps, principal engineer, product owner, dan pengguna produk (integrator yang memasang AlurJet).

Saat review, repository berisi dokumen dan belum ada kode. Satu-satunya hal yang terbukti dijalankan adalah DDL v1 pada MySQL 8.4.13. Semua temuan lain adalah analisis rancangan dan belum diuji.

## 1. Senior backend engineer

- **Query claim kemungkinan tidak memakai indeks dengan baik.** `status IN ('pending','retry_scheduled') ... ORDER BY available_at, id LIMIT 1` pada indeks `(status, available_at, id)` kemungkinan memecah scan menjadi dua rentang dan memicu filesort. Hal ini belum diukur dengan `EXPLAIN`. Ukur pada task alur tipis (Task 8). Opsi: `UNION ALL` per status, atau satu status antrean dengan `available_at` di masa depan untuk retry.
- **Replay dengan outbound key yang sama bisa tidak berefek.** Jika target menyimpan hasil (termasuk hasil gagal) per `Idempotency-Key`, request replay dapat menerima respons lama. Ini keputusan yang disengaja, jadi trade-off-nya harus ditulis. Pertimbangkan opsi replay dengan key baru.
- **Kuota ketat memaksa lock row flow pada setiap ingest.** Dedup sudah dijamin unique key. Kuota lunak menghilangkan serialisasi per flow, dan tujuannya (melindungi database) tetap tercapai.
- **Validasi bisnis di worker membuat payload salah tetap mendapat `202`** lalu berakhir `dead_letter` yang tidak bisa diperbaiki lewat replay. Validasi `required` dapat dijalankan sinkron saat ingest dan menghasilkan `422`. Ini dicatat sebagai opsi dan **belum diputuskan**.

## 2. Senior DevOps

- **`.gitattributes` belum ada.** Git memperingatkan konversi LF ke CRLF di mesin Windows. Tambahkan `* text=auto eol=lf`.
- **Benchmark dari Docker Desktop Windows tidak representatif.** Jalankan di Linux dan catat spesifikasi mesin.
- **CI belum memuat** `govulncheck`, pemindaian image (Trivy), dan publikasi image bertag ke GHCR.
- **Metrik tanpa dashboard dan alert.** Sertakan dashboard Grafana (JSON) dan aturan alert, misalnya `alurjet_oldest_ready_age_seconds > 60` selama 5 menit.
- **Kebijakan migrasi belum ada.** Perlu ditulis: status dirty golang-migrate, rollback, dan kompatibilitas versi lama dan baru saat berjalan bersamaan (expand lalu contract).
- **Belum ada SLO.** Usulan dua SLI: p95 waktu dari ingest sampai attempt pertama, dan rasio keberhasilan pengiriman.
- **Korelasi log.** Tambahkan `request_id` agar satu request dapat dilacak sampai `execution_id`.

## 3. Principal engineer

- **Repository masih nol kode.** Risiko terbesar adalah terus menyempurnakan dokumen. Terjemahan Inggris dokumen kunci dipindah ke setelah alur tipis berjalan dan desain beku (v1.0).
- **Satu klaim inti:** "pengiriman at-least-once yang andal di atas MySQL dengan lease fencing". DSL, `headers`, dan fitur lain mendukung klaim itu. Batasi permukaan DSL karena itu biaya non-inti terbesar.
- **Tulis invarian lalu uji dengan injeksi kegagalan.**
  - Tidak ada execution yang hilang.
  - Tidak ada attempt yang difinalisasi dua kali.
  - Paling banyak satu attempt `running` per execution.
  - `attempts` tidak melebihi batas.
  - Skenario: bunuh worker acak di bawah beban, hentikan MySQL sebentar, dan ubah target antara sukses dan gagal.
- **Tabel failure mode** di engineering-notes: MySQL mati, target mati, worker crash, jam bergeser, event duplikat, payload beracun, disk penuh. Untuk tiap kasus: dampak, deteksi, pemulihan.
- **Model ancaman ringkas** (STRIDE sederhana) untuk melengkapi pembahasan SSRF.
- **Garis potong cakupan** bila waktu habis. Urutan buang: dependabot dan fuzz tambahan, keyset pagination, retensi, Swagger. Tidak boleh dibuang: alur tipis, lease dan recovery, SSRF, metrik, dan benchmark.

## 4. Product owner

- **Kontrak inbound tidak sesuai penyedia nyata.** Stripe dan GitHub tidak bisa mengirim `X-Webhook-Token` atau `X-Event-ID`. Solusi: `trigger.eventId` yang dapat dikonfigurasi (header atau JSONPath, cadangan hash body). Dijadwalkan v0.2.0.
- **Tidak ada jeda flow saat target mati dan tidak ada replay massal.** Dijadwalkan v0.2.0.
- **Tidak ada notifikasi dead-letter.** Minimal alert dari metrik (v0.3.0).
- **Pengguna tidak bisa melihat payload atau hasil transform.** Pertimbangkan endpoint admin dengan batas ukuran dan tanpa log (v0.2.0).
- **Persona dan user story belum ada.** Tulis dengan kriteria penerimaan, dan tetapkan satu metrik produk: waktu dari clone sampai pengiriman pertama berhasil di bawah 10 menit.

## 5. Pengguna produk (integrator)

- **Setiap flow baru memerlukan edit env dan restart API** karena token ada di `ALURJET_WEBHOOK_TOKENS_JSON`. Ini gesekan terbesar. Solusi v0.2.0: token dibuat saat flow dibuat, tampil sekali, dan disimpan sebagai hash.
- **Setup awal berat.** Ada lebih dari delapan rahasia dan satu JSON di env. Sediakan `make init` yang membuat `.env` dengan rahasia acak.
- **Pesan error import flow harus menunjuk lokasi.** Contoh: `steps[1].fields.amount: path "$.total" tidak valid`.
- **Tambahkan filter `GET /executions?event_id=`.** Pengguna tahu ID event mereka, bukan `execution_id`.
- **Secret target `ALURJET_FLOW_*` juga memerlukan restart** API dan worker. Tulis di panduan operasional.

## Prioritas

| Prioritas | Perubahan | Biaya | Kapan |
|---|---|---|---|
| Sebelum kode | Kontrak inbound `eventId` dapat dikonfigurasi (keputusan: ditunda ke v0.2.0, ditulis sebagai batasan) | Kecil di desain, sedang di kode | v0.2.0 |
| Sebelum kode | Token webhook di database (keputusan: ditunda ke v0.2.0) | Sedang | v0.2.0 |
| Sebelum kode | Kuota lunak tanpa lock flow | Kecil | Task 1 |
| Sebelum kode | Terjemahan Inggris dipindah setelah desain beku | Nol | v1.0 |
| Sebelum kode | `.gitignore` dan `.gitattributes` | Nol | Selesai (branch `docs/catat-review-master`) |
| Saat membangun | `EXPLAIN` query claim, `request_id`, pesan error berlokasi, filter `event_id`, `make init` | Kecil | Task 3 sampai 8 |
| Saat membangun | Uji invarian dengan injeksi kegagalan | Sedang | v1.0 |
| Setelah jalan | Tabel failure mode, model ancaman, dashboard dan alert, SLO | Kecil sampai sedang | v0.3 dan v1.0 |

## Penyesuaian dari review lanjutan

Review lanjutan dari sudut senior backend, principal engineer, dan DevOps (2026-11-26). Semuanya analisis rancangan. Belum diukur dan **belum diterapkan** pada desain, skema, atau kode. Penerapan mengikuti kolom "Task". Keputusan skema dicatat di [ADR-007](decisions.md).

### Diterapkan ke rencana

| # | Perubahan | Alasan | Task |
|---|---|---|---|
| 1 | Status tersimpan tunggal `pending`. `retry_scheduled` menjadi status turunan (`pending` dengan `attempts > 0`) | Query claim menjadi satu status, menghindari kemungkinan filesort pada `IN (...)`, dan state machine lebih sederhana | 1 (ADR-007) |
| 2 | Query polling hanya memilih `id`. Payload dan snapshot dimuat setelah lock | Payload sampai 1 MiB tidak ikut terbaca pada setiap poll | 8 |
| 3 | Polling adaptif: setelah claim berhasil, poll lagi tanpa menunggu interval | Menurunkan latensi tanpa mengubah desain | 8 |
| 4 | Hormati `Retry-After` dari target pada `429` dan `503` | Header respons sudah dibaca, jadi biayanya kecil | 8 |
| 5 | Tulis batas jaminan fencing token: ia melindungi state, bukan efek samping di target. Worker yang macet melewati lease masih bisa mengirim POST. Yang mencegah efek ganda hanya `Idempotency-Key` di target | Pewawancara senior akan menanyakannya | 1, interview-notes |
| 6 | Tulis bahwa jendela dedup sama dengan masa retensi (14 hari). Event yang diulang setelah itu menjadi execution baru | Batasan yang belum tertulis | 1 |
| 7 | Tambahkan model kapasitas. Contoh perhitungan kasar: payload 1 MiB × 250 aktif per flow = 250 MB per flow | Mengaitkan kuota dengan ukuran data | 1 |
| 8 | Satu `validate` dan satu `transform` per flow | Menghapus aturan urutan dan kerumitan data antara | 5 |
| 9 | OpenAPI saja sebagai kontrak, tanpa Swaggo | Dua sumber kontrak akan menyimpang | 23 |
| 10 | [ROADMAP.md](../../ROADMAP.md) menjadi sumber kebenaran urutan dan status. Kartu ALJ dipetakan ke Task | Tiga rencana dengan penomoran berbeda akan menyimpang | 1 |
| 11 | `stop_grace_period` Compose minimal 30 detik | Default Docker 10 detik lebih pendek dari `ALURJET_SHUTDOWN_TIMEOUT` (20 detik), sehingga worker di-SIGKILL di tengah attempt | 4 |
| 12 | `/metrics` listen di `0.0.0.0` di dalam kontainer. Loopback berlaku pada port yang dipublikasikan (`127.0.0.1:9090:9090`) | Binding loopback di dalam kontainer membuat metrik tidak bisa di-scrape | 3, 4 |
| 13 | Dukungan `*_FILE` untuk rahasia | Praktik standar Docker secrets | 3 |
| 14 | `mem_limit` dan `cpus` di Compose | Membuat benchmark dapat diulang | 4, 11 |
| 15 | Subcommand `alurjet migrate` dengan `go:embed`. Service `migrate` Compose memakai image yang sama | Satu image dan satu versi menjamin skema cocok dengan binary | 4 |
| 16 | CI memakai `services: mysql:8.4` untuk tes integrasi dan menjalankan `go test -race` di runner Linux | Lebih sederhana dan menghilangkan masalah cgo di Windows. `docker-compose.test.yml` tetap untuk lokal | 3 |

### Dihapus atau diperkecil

- Banyak step `transform` berantai (diganti satu `transform`, lihat nomor 8).
- Swaggo (diganti OpenAPI, nomor 9).
- Dependabot dan tracing opsional dihapus dari v0.3 (Task 19 dan 20). SBOM dan cosign tetap karena murah dengan goreleaser.
- Dashboard dan SLO diperkecil menjadi satu dashboard, dua alert, dan dua SLI (Task 17).

### Belum diputuskan

- Validasi `required` sinkron saat ingest (`422`) atau tetap di worker (`dead_letter`).
- Replay dengan outbound key baru sebagai opsi.
- Mempertahankan `ALURJET_DEV_PRIVATE_ORIGIN` atau menggantinya dengan satu flag demo (default mati) dan dialer yang bisa disuntik di tes.
- Menggabungkan dokumen yang tumpang tindih (`faq.md`, `troubleshooting.md`, `monitoring.md`). Dikerjakan bersama Task 1 hanya bila murah.

## Review `master` sebagai patokan awal pengembangan

Review ketiga (2026-11-26) atas seluruh dokumen di `master` dari sudut senior backend, principal engineer, DevOps, dan product owner. Semuanya analisis dokumen. Tidak ada yang dijalankan, dan `SYSTEM_DESIGN.md`, `database.md`, `api.md`, serta `AGENTS.md` belum diubah.

**Kesimpulan:** isinya kuat, tetapi belum layak menjadi patokan karena dokumen saling bertentangan. ADR-007 dan ADR-008 sudah diputuskan, sedangkan desain dan referensi masih memakai versi lama.

### Pertentangan yang harus selesai sebelum kode

Semua baris berstatus **belum diselesaikan** dan dikerjakan di Task 1, kecuali baris 1 yang berupa perubahan satu paragraf di `AGENTS.md`.

| # | Yang bertentangan | Lokasi |
|---|---|---|
| 1 | Aturan prioritas terbalik. `AGENTS.md` menyebut desain menang atas ADR, padahal [implementation-plan.md](implementation-plan.md) menyebut ADR yang berlaku. ADR harus di atas desain | `AGENTS.md`, `implementation-plan.md` |
| 2 | Skema. ADR-007 menetapkan PK `BIGINT`, `public_id`, dan status `pending` tunggal. `database.md` dan desain §4–5 masih UUID sebagai PK dan `retry_scheduled`. `database.md` masih merujuk ADR-004 yang sudah digantikan | `database.md`, `SYSTEM_DESIGN.md` |
| 3 | Kuota. ADR-007 lunak tanpa lock. Desain §5 dan baris "Lock kuota flow" di `verification.md` masih ketat | `SYSTEM_DESIGN.md`, `verification.md` |
| 4 | Port worker. Rencana: worker membuka `/metrics` dan `/healthz`. Desain dan ROADMAP M0 menulis worker tanpa port dan tanpa healthcheck | `SYSTEM_DESIGN.md`, `ROADMAP.md`, ADR-006 |
| 5 | Metrik dan retensi masuk v0.1.0 menurut rencana, tetapi desain tidak punya spesifikasi metrik, `database.md` menyatakan "MVP tidak menghapus data", dan `.env.example` tidak punya `ALURJET_METRICS_ADDR` maupun `ALURJET_RETENTION_*` | `SYSTEM_DESIGN.md`, `database.md`, `.env.example` |
| 6 | Kontrak API. Rencana: OpenAPI saja. Desain §2 dan `README.md` masih Swaggo, dan `api.md` menyebut dokumentasi Swaggo sebagai referensi terbaru | `SYSTEM_DESIGN.md`, `README.md`, `api.md` |
| 7 | Struktur flow. Rencana: satu `validate` dan satu `transform`. Desain §6 masih "1–10 step" | `SYSTEM_DESIGN.md` |
| 8 | Target proyek. Header desain menulis "mid-level backend developer", padahal tujuannya mid/senior | `SYSTEM_DESIGN.md` |
| 9 | Port mock. Desain §8: mock hanya di jaringan Compose. Quickstart memanggil `127.0.0.1:8081/_received` dari host | `SYSTEM_DESIGN.md`, `quickstart.md` |
| 10 | Dua spesifikasi tes: desain §9 dan matriks `verification.md` memuat kasus yang sama dan akan menyimpang | keduanya |

### Temuan baru per peran

**Senior backend**
- Filter "masih punya jatah" pada claim tidak bisa ditulis di SQL karena `maxAttempts` ada di snapshot JSON. Keputusan retry sudah dibuat saat finalisasi, jadi filter itu tidak perlu di claim. Hapus kalimatnya atau simpan `max_attempts` sebagai kolom.
- Replay tidak bisa memperbaiki penyebab dead-letter yang paling umum (URL atau konfigurasi target salah). Diputuskan di [ADR-008](decisions.md): opsi `use_current_flow`.
- Indeks belum lengkap: tidak ada indeks untuk list execution (`flow_id`, `id DESC`) dan untuk retensi (`status`, `updated_at`). `updated_at` memakai `DEFAULT` tanpa `ON UPDATE`, sehingga aturan "aplikasi yang mengisi" harus tertulis.
- Urutan transaksi ingest di desain §5 ditulis ulang setelah kuota tanpa lock. Urutan "flow → execution" tidak relevan lagi.

**Senior principal engineer**
- Tambahkan kriteria "siap menulis kode": sepuluh pertentangan di atas selesai, keputusan terbuka diputuskan, dan DDL baru lulus di MySQL 8.4.
- Rencanakan rinci hanya rilis berikutnya. Task 1–16 cukup rinci, Task 17–25 cukup sebagai butir sampai ada kode.
- Permukaan konfigurasi: 29 variabel di `.env.example`. Lima cocok menjadi konstanta (`RECOVERY_INTERVAL`, `RECOVERY_BATCH`, `MAX_RESPONSE_HEADER_BYTES`, `MAX_FLOW_YAML_BYTES`, `SHUTDOWN_TIMEOUT`).

**Senior DevOps**
- `.gitignore` tidak ada, padahal README menyuruh membuat `.env` berisi rahasia. **Selesai** di branch ini (mengabaikan `.env`, `.env.*` kecuali `.env.example`, dan `.kiro/`).
- `.gitattributes` tidak ada. **Selesai** di branch ini (`* text=auto eol=lf`).
- Versi image belum dipin. `mysql:8.4` bergerak. Pin ke patch atau digest agar benchmark dan CI dapat diulang (Task 4).
- Perlindungan `master`: wajibkan PR dan CI hijau sebelum merge setelah CI ada (Task 3).
- Compose demo: `.dockerignore`, rotasi log (`max-size`), dan healthcheck untuk mock (Task 4).

**Product owner**
- Tulis persona dan satu metrik produk: target waktu dari clone sampai pengiriman pertama berhasil di bawah 10 menit (Task 2, README).
- Kontrak inbound v0.1.0 tidak cocok dengan penyedia nyata (`X-Webhook-Token` dan `X-Event-ID` tidak bisa dikirim GitHub atau Stripe). Dijadwalkan v0.2.0. Tulis sebagai batasan di README.

### Yang tidak perlu

- `review-portofolio.md`: sudah digantikan dokumen ini. Gabung atau hapus.
- `CHANGELOG.md` sebagai log perubahan dokumen. Itu tugas `worklog.md`. Sisakan changelog untuk rilis.
- Dua spesifikasi tes (desain §9 dan `verification.md`). Pilih satu. Saran: `verification.md` yang merinci, dan §9 cukup satu paragraf ringkasan.
- Detail rencana v0.3 dan v1.0 sekarang.
- `docs/faq.md` dan `docs/examples/order-webhook.md`: isinya kecil dan sebagian mengulang `tracking-executions.md`.

### Urutan tindakan

| # | Tindakan | Status |
|---|---|---|
| 1 | `.gitignore` dan `.gitattributes` | Selesai (branch `docs/catat-review-master`) |
| 2 | Keputusan replay dengan flow terkini | Selesai di [ADR-008](decisions.md) dan diselaraskan ke desain/API |
| 3 | Balik aturan prioritas di `AGENTS.md` (ADR di atas desain) | Selesai (`docs/pre-dev-spec-refinement`) |
| 4 | Task 1: selaraskan sepuluh pertentangan & ADR-009 | Selesai (`docs/pre-dev-spec-refinement`); DDL v2 menunggu uji `mysql:8.4` saat ALJ-02 |
| 5 | Putuskan keputusan terbuka yang tersisa | Selesai di [ADR-009](decisions.md) |
| 6 | Mulai ALJ-01 | Siap dimulai setelah PR dokumen di-merge |

## Keputusan terkini

| Topik | Keputusan |
|---|---|
| Skema | PK `BIGINT` dengan `public_id` UUID untuk API. Tabel `flow_versions` **dibatalkan**: snapshot tetap disimpan di execution |
| Kuota per flow | Lunak, tanpa lock row flow. Dedup dijamin unique key. Kelebihan terbatas pada jumlah ingest serentak |
| Kontrak inbound v0.1.0 | Tetap `X-Event-ID` dan `X-Webhook-Token`. Ditulis sebagai batasan. Dapat dikonfigurasi di v0.2.0 |
| Token webhook v0.1.0 | Tetap di `ALURJET_WEBHOOK_TOKENS_JSON`. Pindah ke database (hash, tampil sekali) di v0.2.0 |
| Bahasa dokumen | README dua bahasa (`README.md` Inggris, `README.id.md`). Dokumen kunci (`SYSTEM_DESIGN.md`, ADR, engineering-notes, threat-model) diterjemahkan **setelah desain stabil, pada v1.0** |
| Paginasi | `page` dan `limit` di v0.1.0 |
| Masuk v0.1.0 | `/metrics`, jitter backoff, retensi sederhana, CI sejak awal, skrip beban k6, `make demo`, fuzz test detektor field JSON berulang |
| Dibuang dari v0.1.0 | Dependabot, dashboard Grafana, SLO, model ancaman terpisah (semua pindah ke v0.3 atau v1.0) |
| Status antrean | Tersimpan: `pending`, `running`, `succeeded`, `dead_letter`. `retry_scheduled` menjadi status turunan di API dan metrik ([ADR-007](decisions.md)) |
| Struktur flow | Satu `validate` dan satu `transform` sebelum `http` |
| Kontrak API | OpenAPI sebagai satu-satunya sumber, tanpa Swaggo |
| Sumber kebenaran rencana | [ROADMAP.md](../../ROADMAP.md). Kartu ALJ dipetakan ke Task di [implementation-plan.md](implementation-plan.md) |
| Replay | Default memakai snapshot asal. Opsi `use_current_flow=true` memakai snapshot flow terkini. Payload dan outbound key tetap dari asal ([ADR-008](decisions.md)) |
| Keputusan lama yang tetap | ADR-002 (paket hemat), ADR-003 (`headers` target), ADR-005 (toolchain), ADR-006 (penyederhanaan M2, kecuali healthcheck worker diganti server `/metrics` dan `/healthz`), module `github.com/lathief/AlurJet` |

## Batasan yang diketahui (calon ADR-011)

- Tidak ada lock row flow pada ingest (kuota lunak). Kuota dapat terlampaui sebanyak jumlah ingest serentak.
- Pool worker bersama, sehingga satu flow dengan target lambat dapat menyita slot flow lain.
- Urutan eksekusi tidak dijamin.
- Delivery at-least-once, bukan exactly-once.
- Replay dengan outbound key yang sama mungkin tidak berefek pada target yang menyimpan hasil per key.
- Fencing token melindungi state di database, bukan efek samping di target. Worker yang macet melewati lease masih bisa mengirim POST. Pencegahan efek ganda bergantung pada `Idempotency-Key` di target.
- Jendela dedup sama dengan masa retensi. Event yang diulang setelah baris dihapus menjadi execution baru.
- Kebutuhan data: payload sampai 1 MiB dan snapshot disimpan per execution, jadi 250 execution aktif pada satu flow dapat memakai sekitar 250 MB. Angka ini perhitungan kasar dan belum diukur.

## Peta rilis

Peta ini adalah rencana, bukan status selesai. Roadmap utama ada di [ROADMAP.md](../../ROADMAP.md#peta-rilis-sampai-v10).

| Rilis | Tema | Kriteria selesai |
|---|---|---|
| v0.1.0 | Alur andal end-to-end | Webhook sampai mock, retry, dead-letter, replay, recovery crash, CI hijau, `make demo`, benchmark awal |
| v0.2.0 | Dipakai dengan penyedia nyata | Flow GitHub atau Stripe berjalan tanpa mengubah pengirim, token dikelola lewat API |
| v0.3.0 | Dapat dioperasikan | Dashboard, alert, SLO, kebijakan migrasi, rilis otomatis dengan image bertanda tangan |
| v1.0.0 | Stabil dan terbukti | Kontrak `/api/v1` dibekukan, uji invarian lulus, model ancaman dan review keamanan, dokumen kunci dua bahasa |

Estimasi sekitar 16 minggu solo part-time dan **belum divalidasi**: Fase A 2 hari, v0.1.0 sekitar 6 minggu, v0.2 sekitar 3 minggu, v0.3 sekitar 3 minggu, v1.0 sekitar 2 minggu. Tinjau ulang di akhir Task 4, 11, dan 16.

## Rencana 25 task

| Task | Judul | Bukti selesai |
|---|---|---|
| 1 | Selaraskan desain dengan keputusan terbaru (ADR-007: PK `BIGINT`, `public_id`, status `pending` tunggal, kuota lunak), tulis batas fencing, jendela dedup, model kapasitas, replay `use_current_flow` (ADR-008), sepuluh pertentangan di bagian review `master`, dan pemetaan ALJ ke Task | DDL baru berjalan pada `mysql:8.4` sekali pakai, state machine di desain diperbarui, 0 tautan rusak, variabel `.env.example` dan `configuration.md` cocok |
| 2 | README dua bahasa, roadmap v1.0, dan `make docs-check` | `docs-check` lulus dan gagal bila heading atau blok kode salah satu README diubah |
| 3 | Fondasi, CI (service container `mysql:8.4`, `-race` di Linux), `/healthz`, `/metrics` (listen `0.0.0.0` di kontainer), dukungan `*_FILE` | CI hijau, `/healthz` dan `/metrics` berhasil, konfigurasi salah keluar nonnol tanpa mencetak rahasia |
| 4 | Migrasi (`alurjet migrate` dengan `go:embed`), Compose (`stop_grace_period` 30 detik, `mem_limit`, `cpus`), Dockerfile non-root, mock receiver | Bootstrap dari volume kosong, startup ulang no-op, migrasi rusak menahan API dan worker, worker berhenti bersih saat `docker compose stop` |
| 5 | Parser DSL dan engine (maksimal satu `validate` dan satu `transform`) | Kasus tidak valid ditolak dengan lokasi error (termasuk dua `transform`), token angka keluar identik |
| 6 | Manajemen flow | Import `201`, kode `401`, `415`, `413`, `422`, `409`, `404` teruji |
| 7 | Ingest webhook dengan fuzz test | Request identik memberi ID sama, body beda memberi `409`, kuota penuh memberi `429`, ingest serentak menghasilkan satu baris |
| 8 | Alur tipis end-to-end (worker, claim `SKIP LOCKED` yang memilih `id` saja, polling adaptif, retry dengan jitter, hormati `Retry-After`, `EXPLAIN` claim) | Dua worker tidak mengklaim execution yang sama, `500` menjadi retry lalu sukses dengan key sama, `EXPLAIN` tanpa filesort, satu tes E2E di CI |
| 9 | Pengerasan outbound (SSRF, `headers`) | Target IP privat ditolak, `Authorization` sampai ke mock, nilai header tidak tercatat |
| 10 | Recovery, replay, retensi, `make demo` | Worker dimatikan di tengah attempt lalu dipulihkan, replay serentak menghasilkan satu execution, retensi tidak menghapus `pending` atau `running` |
| 11 | Benchmark k6 dan rilis v0.1.0 | `docs/benchmarks.md` berisi angka, Quickstart dari lingkungan bersih, tag `v0.1.0` |
| 12 | Kontrak inbound `trigger.eventId` dapat dikonfigurasi | ID dari header, body, dan hash teruji, dedup benar untuk ketiganya |
| 13 | Verifikasi HMAC webhook | Tanda tangan benar, salah, dan kedaluwarsa teruji dengan vektor dari penyedia |
| 14 | Token webhook di database dengan rotasi | Webhook diterima tanpa restart, tidak ada token mentah di DB atau log |
| 15 | Pause flow, replay massal, lihat payload | Target dimatikan, flow dijeda, dead-letter direplay massal sampai `succeeded` |
| 16 | Contoh integrasi GitHub nyata dan rilis v0.2.0 | Event GitHub nyata sampai ke tujuan, tag `v0.2.0` |
| 17 | Satu dashboard, dua alert, dua SLI dan SLO | Alert terpicu saat worker dimatikan |
| 18 | Kebijakan migrasi dan kompatibilitas | Migrasi v0.1 ke v0.3 pada data berisi, dua versi berjalan terhadap skema baru |
| 19 | Rilis otomatis (goreleaser, GHCR, SBOM, cosign, govulncheck) | `cosign verify` berhasil pada image rilis percobaan |
| 20 | `request_id` dan rilis v0.3.0 (tracing dihapus) | Satu event dapat dilacak dari `202` sampai attempt lewat log, tag `v0.3.0` |
| 21 | Uji invarian dengan injeksi kegagalan | Lari satu jam tanpa pelanggaran invarian |
| 22 | Model ancaman, tabel failure mode, review keamanan | Tiap baris failure mode menaut ke tes atau metrik |
| 23 | Pembekuan kontrak API (OpenAPI sebagai satu-satunya sumber, tes kontrak, kebijakan deprecation) | Perubahan yang memutus kompatibilitas membuat CI gagal |
| 24 | Dokumen kunci dua bahasa | `docs-check` lulus pada dokumen kunci dan Anda meninjau terjemahan |
| 25 | Interview notes dengan bukti nyata dan rilis v1.0.0 | Quickstart bersih, CI hijau, uji invarian lulus, tag `v1.0.0` |

## Risiko terbuka

- Estimasi belum divalidasi.
- Task 12 sampai 15 mengubah skema dan kontrak. Butuh ADR dan migrasi.
- Task 14 menggantikan bagian ADR-001 tentang token di konfigurasi. Butuh ADR pengganti.
- Perilaku `SKIP LOCKED` konkuren baru terbukti di Task 8 dan 10.
- Proyek ini besar. Jika waktu terbatas, v0.1.0 dan v0.2.0 sudah cukup sebagai portofolio.

Lihat [review portofolio](review-portofolio.md), [catatan wawancara](interview-notes.md), [roadmap](../../ROADMAP.md), dan [catatan keputusan](decisions.md).
