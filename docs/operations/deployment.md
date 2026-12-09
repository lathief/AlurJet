# Deployment dan pembaruan

Rancangan deployment lokal menjalankan API, worker, MySQL, dan mock receiver lewat Docker Compose. Ikuti [instalasi lokal](../getting-started/installation.md) dan [panduan cepat](../getting-started/quickstart.md) setelah artefak runtime tersedia.

## Menyiapkan layanan

1. Tetapkan koneksi MySQL, kredensial, timeout worker, dan allowlist sesuai [referensi konfigurasi](../reference/configuration.md). Compose menggunakan sumber kredensial yang sama untuk MySQL, migrator, dan aplikasi.
2. Tunggu MySQL sehat dan jalankan migrasi yang disertakan rilis (`alurjet migrate`, SQL tertanam via `go:embed`). Pada Compose, service `migrate` memakai image yang sama dan harus selesai sukses sebelum API dan worker dimulai. Jika gagal, periksa status dan log `migrate` sebelum mengulang startup.
3. Jalankan mode `alurjet api` dan `alurjet worker` (Compose memakai `stop_grace_period: 30s` agar graceful shutdown selesai bersih). Lindungi akses API dengan HTTPS di luar demo lokal.
4. Cek `GET /healthz` dan `GET /metrics` pada `ALURJET_METRICS_ADDR` (dipublikasikan ke loopback), lalu kirim event uji dan verifikasi bahwa execution mencapai `succeeded`.

## Pembaruan

Tinjau migrasi dan siapkan pemulihan database sebelum mengubah schema. Periksa execution yang masih tertunda dan pastikan worker versi baru dapat memproses snapshot yang sudah tersimpan. Setelah pembaruan, periksa kesehatan API, riwayat attempt, dan satu pengiriman ke target yang diizinkan.

## Backup, restore, dan pertumbuhan data

Worker menjalankan pembersihan retensi bertahap untuk execution terminal (`succeeded`, `dead_letter`) yang lebih tua dari `ALURJET_RETENTION_DAYS` (default 14 hari; `0` menonaktifkan) ([ADR-009](../ai/decisions.md)). Tabel `executions` menyimpan `payload_json` dan `flow_snapshot` sebagai teks biasa, sehingga ukuran tabel bergantung pada volume event selama jendela retensi dan payload dapat memuat data pribadi. Buat backup logis sebelum pembaruan dan secara berkala (misalnya `mysqldump --single-transaction --routines alurjet > alurjet.sql`; perhatikan dampak read view panjang pada beban tinggi), lalu uji restore pada instance terpisah. Simpan berkas backup dengan kontrol akses yang sama seperti database. Skema lengkap ada di [referensi database](../reference/database.md).

## Beberapa instance dan restart

Beberapa API dan worker dapat berjalan bersamaan. Perubahan admin key, token webhook, atau variabel `ALURJET_FLOW_*` (termasuk secret header target) hanya berlaku setelah proses direstart. API dan worker harus menerima nilai `ALURJET_FLOW_*` yang sama.

Mode `mock-api` dan pengecualian origin privat disiapkan untuk demo lokal. Lihat [pemantauan](monitoring.md) dan [keamanan operasional](security.md).

[Kembali ke indeks dokumentasi](../README.md)
