# Pemantauan dan log

Gunakan `request_id` (`X-Request-ID`) dan `execution_id` untuk menghubungkan respons webhook, detail execution, dan log API serta worker. Log terstruktur (`log/slog` JSON) memakai field `event`, `request_id`, `execution_id`, `flow_slug`, `attempt`, `duration_ms`, dan `error_code`.

API dan worker mengekspos metrik Prometheus di `/metrics` pada `ALURJET_METRICS_ADDR` (default `:9090` di dalam kontainer; pada Compose dipublikasikan ke `127.0.0.1:9090` untuk API dan `127.0.0.1:9091` untuk worker, tanpa label `slug`):
- `alurjet_executions{status}` (`pending`, `retry_scheduled`, `running`, `succeeded`, `dead_letter`) dan `alurjet_oldest_ready_age_seconds`: diperbarui oleh worker saat startup dan secara berkala setiap `10s`.
- `alurjet_attempts_total{outcome}` (`succeeded`, `retry_scheduled`, `dead_letter`) dan `alurjet_attempt_duration_seconds`: dicatat oleh worker setelah finalisasi commit berhasil.
- `alurjet_ingest_total{result}` (`accepted`, `deduplicated`, `unauthorized`, `invalid`, `payload_too_large`, `not_found`, `conflict`, `capacity_exceeded`, `error`): dicatat oleh API pada jalur webhook.
- `alurjet_lease_recoveries_total`: dicatat oleh worker setiap batch pemulihan lease kedaluwarsa ([ADR-009](../ai/decisions.md)).

| Sinyal | Yang perlu diperiksa |
|---|---|
| Banyak execution lama pada `pending` | Worker berjalan, koneksi MySQL, dan hasil polling |
| Lonjakan `retry_scheduled` | Status HTTP target, timeout, serta riwayat attempt |
| Attempt `lease_expired` berulang | Restart worker, durasi pekerjaan, dan kegagalan recovery |
| `429` saat ingest/replay | Jumlah execution aktif per flow, umur antrean, serta kegagalan target |
| `/healthz` mengembalikan `503` | Koneksi/kredensial MySQL, status kontainer database, atau `schema_migrations` belum terpasang / dirty |
| Peningkatan `dead_letter` | Error permanen, konfigurasi outbound, atau jatah attempt habis |

Pada deployment Compose, gunakan `docker compose logs --tail=100 api worker`. Periksa hasil dan riwayat attempt melalui [API detail execution](../reference/api.md). Saat melaporkan masalah, sertakan ID dan timestamp serta redaksi kredensial dan data sensitif.

Lihat [pemecahan masalah](troubleshooting.md).

[Kembali ke indeks dokumentasi](../README.md)
