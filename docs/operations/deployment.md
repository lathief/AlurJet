# Deployment dan pembaruan

Deployment lokal menjalankan API, worker, MySQL 8.4, migrator, dan mock receiver lewat Docker Compose (`docker-compose.yml`). Ikuti [instalasi lokal](../getting-started/installation.md) dan [panduan cepat](../getting-started/quickstart.md) untuk verifikasi awal.

## Menyiapkan layanan

1. Tetapkan koneksi MySQL, kredensial, timeout worker, dan allowlist sesuai [referensi konfigurasi](../reference/configuration.md). Compose menggunakan sumber kredensial yang sama untuk MySQL, migrator, dan aplikasi.
2. Tunggu MySQL sehat dan jalankan migrasi yang disertakan rilis (`alurjet migrate`, SQL tertanam via `go:embed`). Pada Compose, service `migrate` memakai image yang sama dan harus selesai sukses sebelum API dan worker dimulai. Jika gagal, periksa status dan log `migrate` sebelum mengulang startup.
3. Jalankan mode `alurjet api` dan `alurjet worker` (Compose memakai `stop_grace_period: 30s` agar graceful shutdown selesai bersih). Lindungi akses API dengan HTTPS di luar demo lokal.
4. Cek `GET /healthz` dan `GET /metrics` pada `ALURJET_METRICS_ADDR` (dipublikasikan ke loopback), lalu kirim event uji dan verifikasi bahwa execution mencapai `succeeded`.

## Pembaruan

Tinjau migrasi dan siapkan pemulihan database sebelum mengubah schema. Periksa execution yang masih tertunda dan pastikan worker versi baru dapat memproses snapshot yang sudah tersimpan. Setelah pembaruan, periksa kesehatan API, riwayat attempt, dan satu pengiriman ke target yang diizinkan.

## Backup, restore, dan pertumbuhan data

Worker menjalankan pembersihan retensi bertahap untuk execution terminal (`succeeded`, `dead_letter`) yang lebih tua dari `ALURJET_RETENTION_DAYS` (default 14 hari; `0` menonaktifkan) ([ADR-009](../ai/decisions.md)).

### Peringatan pertumbuhan data

Tabel `executions` menyimpan `payload_json` dan `flow_snapshot` sebagai teks biasa (tanpa enkripsi aplikasi) hingga masa retensi berakhir. Dengan batas default `ALURJET_MAX_PAYLOAD_BYTES=1048576` (1 MiB), 250 execution aktif pada satu flow berpotensi memakai hingga ~250 MB untuk payload saja, belum termasuk riwayat execution terminal selama 14 hari dan tabel `execution_attempts`. Pantau kapasitas disk MySQL, kecilkan `ALURJET_MAX_PAYLOAD_BYTES` atau `ALURJET_RETENTION_DAYS` bila perlu, dan hindari mengirim payload sensitif sebelum audit keamanan `v1.0.0`.

### Backup dan restore MySQL

Buat backup logis sebelum pembaruan skema dan secara berkala, lalu uji restore pada instance terpisah:

```bash
# Backup (Compose) — perhatikan dampak read view panjang pada beban tinggi
docker compose exec -T mysql mysqldump -u"$ALURJET_MYSQL_USER" -p"$ALURJET_MYSQL_PASSWORD" \
  --single-transaction --routines "$ALURJET_MYSQL_DATABASE" > alurjet-backup.sql

# Restore ke instance MySQL terpisah (hentikan API & worker sebelum restore ke DB aktif)
docker compose exec -T mysql mysql -u"$ALURJET_MYSQL_USER" -p"$ALURJET_MYSQL_PASSWORD" \
  "$ALURJET_MYSQL_DATABASE" < alurjet-backup.sql
```

Simpan berkas backup dengan kontrol akses yang sama ketatnya seperti database karena memuat payload mentah. Skema lengkap ada di [referensi database](../reference/database.md).

## Beberapa instance dan restart

Beberapa API dan worker dapat berjalan bersamaan. Perubahan admin key, token webhook, atau variabel `ALURJET_FLOW_*` (termasuk secret header target) hanya berlaku setelah proses direstart. API dan worker harus menerima nilai `ALURJET_FLOW_*` yang sama.

Mode `mock-api` dan pengecualian origin privat disiapkan untuk demo lokal. Lihat [pemantauan](monitoring.md) dan [keamanan operasional](security.md).

[Kembali ke indeks dokumentasi](../README.md)
