# Melacak execution dan riwayat attempt

Panduan ini menjelaskan siklus hidup execution, klasifikasi retry, dan alur replay pada AlurJet `v0.1.0`.

## Alur penggunaan

1. **Buat flow** dalam YAML: tentukan nama/slug, webhook trigger, dan step berurutan.
2. **Import flow** lewat management API dengan admin key.
3. **Kirim event** sebagai JSON ke endpoint webhook yang sesuai slug.
4. **Periksa execution** menggunakan ID dari respons `202`.
5. Jika target bermasalah, periksa riwayat percobaan dan perbaiki target sebelum replay dari `dead_letter`. Jika URL atau konfigurasi flow yang salah, perbarui flow lalu replay dengan `?use_current_flow=true` ([ADR-008](../ai/decisions.md)). Jika payload yang salah, kirim event baru dengan ID baru.

## Istilah utama

| Istilah | Maksud |
|---|---|
| Flow | Resep integrasi yang didefinisikan dalam YAML |
| Trigger | Sumber proses; di MVP hanya webhook |
| Step | Aksi berurutan: validate, transform, HTTP |
| Execution | Satu event yang sedang/selesai diproses |
| Attempt | Satu percobaan menjalankan execution |
| Retry | Penjadwalan ulang ketika gagal sementara |
| Dead-letter | Status akhir ketika event tidak bisa selesai otomatis |
| Replay | Membuat execution baru dari payload dan outbound key asal jika kuota mengizinkan. Default memakai snapshot lama; `?use_current_flow=true` memakai definisi flow terkini |

## Status execution

| Status | Arti | Tindakan pengguna |
|---|---|---|
| `pending` | Event sudah tersimpan (`attempts = 0`), belum diambil worker | Tunggu worker; cek service bila terlalu lama |
| `running` | Worker sedang memproses | Lihat log menggunakan `execution_id` atau `request_id` |
| `retry_scheduled` | Status turunan di API (`pending` dengan `attempts > 0`): terjadi error sementara, percobaan berikutnya terjadwal ([ADR-007](../ai/decisions.md)) | Periksa response/error target |
| `succeeded` | Semua step selesai | Tidak ada |
| `dead_letter` | Gagal permanen atau retry habis | Perbaiki penyebab, kemudian replay manual |

## Kapan retry berjalan?

Default `v0.1.0` memberi **3 attempts**, dengan backoff eksponensial (awal 2 detik, cap 60 detik) ditambah **jitter ±20%**. Timeout, HTTP `408`, `429`, `5xx`, dan kegagalan transport sementara dapat dicoba lagi; pada `429`/`503`, header `Retry-After` dari target dihormati hingga cap `60s` ([ADR-009](../ai/decisions.md)). Error validasi, redirect, dan sebagian besar `4xx` langsung menuju `dead_letter`. Jika worker mati, recovery menutup attempt sebagai `lease_expired`. Jatah yang tersisa menentukan apakah execution dijadwalkan ulang atau berakhir `dead_letter`.

Perhatian: **at-least-once** berarti suatu HTTP request bisa terkirim dua kali dalam skenario crash/network. Target API yang mengubah data sebaiknya menghormati `Idempotency-Key` dari AlurJet. Jaminan terhadap efek ganda bergantung pada berapa lama target menyimpan key.

## Perubahan flow

Mengedit flow memengaruhi **event baru** serta replay yang secara eksplisit mengirim `?use_current_flow=true` ([ADR-008](../ai/decisions.md)). Execution yang sudah masuk menyimpan snapshot terkompilasi, termasuk URL yang sudah teresolusi. Retry otomatis dan replay default tetap menggunakan snapshot asal. Jika nilai variabel URL berubah, impor ulang flow agar event baru memakai nilai tersebut.

Execution terminal (`succeeded`, `dead_letter`) disimpan selama `ALURJET_RETENTION_DAYS` (default 14 hari) sebelum dibersihkan oleh worker. Jendela deduplikasi webhook mengikuti masa retensi tersebut.

## Praktik terbaik

- Pakai slug yang jelas seperti `order-to-api`.
- Berikan `X-Event-ID` unik per event logis. Untuk mengulang request, pakai ID dan byte body yang sama. Konflik payload menghasilkan `409`.
- Gunakan target API yang mendukung idempotency.
- Mulai dengan flow kecil (2–3 steps) dan periksa hasilnya.
- Jangan memasukkan token, password, atau data pribadi sensitif ke log/payload contoh.
- Lihat [pemecahan masalah](../operations/troubleshooting.md) jika eksekusi tertahan.

[Kembali ke indeks dokumentasi](../README.md)
