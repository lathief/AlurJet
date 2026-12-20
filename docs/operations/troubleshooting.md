# Pemecahan masalah

Panduan diagnosis operasional untuk AlurJet `v0.1.0` (nama service sesuai `docker-compose.yml`: `api`, `worker`, `migrate`, `mysql`, `mock-api`).

## Diagnosa cepat

```bash
# Cek HTTP API
curl -i http://localhost:8080/healthz

# Cek container dan logs (jika memakai Docker Compose)
docker compose ps
docker compose logs --tail=100 api
docker compose logs --tail=100 worker
```

| Masalah | Penyebab yang mungkin | Tindakan |
|---|---|---|
| `401 Unauthorized` saat API flow | Admin key tidak cocok | Cocokkan `Authorization: Bearer ...` dengan `ALURJET_ADMIN_API_KEY` |
| `401 Unauthorized` saat webhook | Token webhook salah | Periksa `X-Webhook-Token` dan entri slug tujuan pada `ALURJET_WEBHOOK_TOKENS_JSON` |
| `400 Bad Request` | JSON invalid atau `X-Event-ID` tidak ada | Validasi JSON serta header |
| `409 EVENT_ID_CONFLICT` | ID pernah dipakai dengan byte body berbeda | Ulangi body asli atau gunakan ID baru untuk event logis baru |
| `422 INVALID_FLOW` | Step/field YAML tidak didukung | Lihat [konfigurasi flow](../guides/flow-configuration.md) |
| API atau worker belum mulai setelah Compose boot | Migrasi gagal atau MySQL belum sehat | Periksa `docker compose ps -a` dan `docker compose logs migrate`. Cocokkan database, user, serta password pada server dan `.env` |
| `OUTBOUND_PAYLOAD_TOO_LARGE` pada attempt | Body JSON final melebihi `ALURJET_MAX_OUTBOUND_BYTES` | Ringkas field yang dipetakan. Execution `dead_letter` tanpa request ke target |
| `HEADER_RESOLVE_FAILED` pada attempt | Variabel `ALURJET_FLOW_*` untuk `headers` hilang atau kosong di environment worker | Samakan environment API dan worker, restart worker, lalu kirim event baru (validasi dan kegagalan konfigurasi bersifat permanen) |
| `VALIDATION_FAILED` atau `MAPPING_PATH_NOT_FOUND` | Payload tidak memuat field yang dibutuhkan flow | Perbaiki data dan kirim event baru dengan `X-Event-ID` baru. Replay memakai payload yang sama sehingga hasilnya tetap gagal |
| `/healthz` mengembalikan `503` | Database tidak dapat dijangkau, migrasi belum terpasang, atau status `schema_migrations` dirty | Periksa MySQL, kredensial `ALURJET_MYSQL_*`, dan `docker compose logs migrate` |
| `429 FLOW_CAPACITY_EXCEEDED` | Execution aktif flow mencapai `ALURJET_MAX_ACTIVE_PER_FLOW` | Periksa target yang lambat atau offline. Ulangi request yang sama setelah `Retry-After` |
| Webhook `202` tapi status terus `pending` | Worker mati, koneksi MySQL gagal, atau execution sedang menunggu jadwal retry (`attempts > 0` tampil sebagai `retry_scheduled` di API) | `docker compose ps`, cek `/metrics` (`alurjet_oldest_ready_age_seconds`), dan log worker |
| Status `retry_scheduled` (status turunan dari `pending` + `attempts > 0`) | Target timeout, 408, 429, 5xx, atau lease attempt habis | Cek target API, URL, DNS, dan log dengan `execution_id` |
| Status `dead_letter` | Validation error atau retry habis | Periksa riwayat attempt. Replay setelah target pulih, atau perbarui flow lalu replay dengan `?use_current_flow=true` ([ADR-008](../ai/decisions.md)) |
| Flow benar tapi target tidak dihubungi | Host tidak diizinkan / resolusi URL salah | Cek origin snapshot, `ALURJET_ALLOWED_ORIGINS`, dan pengecualian `ALURJET_DEV_PRIVATE_ORIGIN` di profil demo |
| Event dikirim ulang tetapi tidak ada execution baru | `X-Event-ID` sama untuk flow yang sama | Gunakan ID baru hanya untuk event baru, bukan retry event lama |
| Worker crash saat berjalan | Lease belum expired | Periksa recovery. Attempt lama harus menjadi `lease_expired`; jika itu attempt terakhir, execution harus menjadi `dead_letter` |

## Memahami error tanpa membocorkan rahasia

Gunakan `execution_id` untuk mencari log dari request inbound hingga pengiriman outbound. Field penting: `event`, `flow_slug`, `attempt`, `duration_ms`, `error_code`. Jangan tempelkan raw API key, webhook token, header Authorization, atau payload personal di issue publik.

## Jika belum terselesaikan

Saat melaporkan issue, sertakan versi AlurJet, cara menjalankan (Docker/local), YAML minimal tanpa secret, langkah reproduksi, expected/actual result, dan log yang sudah disanitasi.

[Kembali ke indeks dokumentasi](../README.md)
