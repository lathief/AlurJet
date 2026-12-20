# Referensi API HTTP

Kontrak OpenAPI 3.1 tunggal dipelihara di [`docs/openapi.yaml`](../openapi.yaml) (`v0.1.0`, tanpa Swaggo, lihat [ADR-009](../ai/decisions.md)). Seluruh endpoint di bawah telah diimplementasikan dan terverifikasi lewat unit test, tes integrasi MySQL 8.4, dan Quickstart Docker Compose.

**Base URL (local):** `http://localhost:8080`  
**Management auth:** `Authorization: Bearer <ALURJET_ADMIN_API_KEY>`  
**Webhook auth:** `X-Webhook-Token: <token untuk slug tujuan>` dan `X-Event-ID: <unique-event-id>`

## Daftar endpoint

| Method | Endpoint | Auth | Status sukses |
|---|---|---|---|
| GET | `/healthz` | Tidak | 200 |
| GET | `/healthz` & `/metrics` (`ALURJET_METRICS_ADDR`) | Tidak (loopback) | 200 |
| POST | `/api/v1/flows` | Admin | 201 |
| GET | `/api/v1/flows` | Admin | 200 |
| GET | `/api/v1/flows/{slug}` | Admin | 200 |
| PUT | `/api/v1/flows/{slug}` | Admin | 200 |
| POST | `/api/v1/webhooks/{slug}` | Webhook | 202 |
| GET | `/api/v1/executions?flow={slug}&status={status}&event_id={id}` | Admin | 200 |
| GET | `/api/v1/executions/{id}` | Admin | 200 |
| POST | `/api/v1/executions/{id}/replay?use_current_flow={bool}` | Admin | 202 |

## Create / update flow

`POST /api/v1/flows` atau `PUT /api/v1/flows/{slug}` menggunakan `Content-Type: application/yaml` dan raw YAML body.

```bash
curl -X POST http://localhost:8080/api/v1/flows \
  -H "Authorization: Bearer ${ALURJET_ADMIN_API_KEY}" \
  -H 'Content-Type: application/yaml' \
  --data-binary @docs/examples/order-to-api.yaml
```

Contoh respons `201` (create) dan `200` (update):

```json
{"data":{"id":1,"slug":"order-to-api","name":"Order to API","created_at":"2026-11-26T08:00:00.000Z","updated_at":"2026-11-26T08:00:00.000Z"}}
```

`PUT` memperbarui konfigurasi untuk event baru. Jika slug di body dan URL berbeda, balas `422 INVALID_FLOW`. `POST` dengan slug yang sudah ada mengembalikan `409 FLOW_SLUG_CONFLICT`. `PUT` untuk slug yang belum ada mengembalikan `404 FLOW_NOT_FOUND`. YAML yang tidak dapat diparse menghasilkan `400 INVALID_YAML`, body melebihi `ALURJET_MAX_FLOW_YAML_BYTES` menghasilkan `413`, dan media type selain `application/yaml` (parameter `charset=utf-8` diterima, charset lain ditolak) menghasilkan `415`. MVP tidak menyediakan `DELETE` flow dan slug tidak dapat diubah.

## Flow list / detail

- **Detail:** `GET /api/v1/flows/{slug}` mengembalikan `data` berisi `id`, `slug`, `name`, `definition_yaml` (YAML asli), `created_at`, dan `updated_at`. Definisi terkompilasi dan nilai header tidak dikembalikan.
- **List:** `GET /api/v1/flows` mengembalikan `data` array ringkas (`id`, `slug`, `name`, `created_at`, `updated_at`) dengan paginasi seperti pada execution.

## Konvensi umum

- Format waktu adalah RFC 3339 UTC dengan milidetik, misalnya `2026-11-26T08:00:00.000Z`.
- Setiap respons HTTP menyertakan header `X-Request-ID` (meneruskan nilai dari request bila ada, atau membuat UUID baru) yang juga dicatat di log `slog` sebagai `request_id` ([ADR-009](../ai/decisions.md)).
- `Content-Type` diperiksa menggunakan parsing media type (`mime.ParseMediaType`): `application/json` (webhook) atau `application/yaml` (flow), dengan `charset=utf-8` opsional (charset lain ditolak `415`).
- Paginasi memakai `page` (mulai `1`, default `1`) dan `limit` (default `20`, rentang `1`–`100`). Nilai di luar rentang atau bukan integer menghasilkan `400 INVALID_PARAMETER`. Response list memuat `data` array serta `page`, `limit`, dan `total` di objek `meta`. Urutan default `created_at DESC, id DESC`.
- Respons `429` memuat `Retry-After: 5`.

## Webhook ingest

Isi `WEBHOOK_TOKEN` dengan token untuk slug `order-to-api`. Slug tanpa binding dan token yang salah menghasilkan `401` yang sama. Slug yang sudah terikat token valid tetapi belum diimpor menghasilkan `404`.

```bash
curl -X POST http://localhost:8080/api/v1/webhooks/order-to-api \
  -H "X-Webhook-Token: ${WEBHOOK_TOKEN}" \
  -H 'X-Event-ID: order-001' \
  -H 'Content-Type: application/json' \
  --data-binary @docs/examples/order-event.json
```

Respons `202`:

```json
{"data":{"execution_id":"<uuid>","status":"pending"}}
```

`X-Event-ID` wajib, sepanjang 1–128 karakter ASCII tercetak tanpa spasi, dan dibandingkan secara case-sensitive dalam satu flow. ID dan byte body yang sama mengembalikan `202` dengan execution ID lama (`public_id`) dan status saat dibaca (termasuk status turunan `retry_scheduled`). ID sama dengan byte body berbeda, termasuk perubahan whitespace, mengembalikan `409 EVENT_ID_CONFLICT`. Jendela deduplikasi sama dengan masa retensi (`ALURJET_RETENTION_DAYS`, default 14 hari). Body webhook harus berisi satu objek JSON UTF-8 dengan kedalaman nesting maksimal 64 level. Nama field berulang pada objek mana pun, termasuk objek bersarang atau di dalam array, menghasilkan `400 INVALID_JSON` sebelum deduplikasi dan penyimpanan execution. Nama dibandingkan setelah escape JSON didecode, secara case-sensitive. Validasi field bisnis terjadi secara asinkron setelah ingest.

Webhook baru dapat menerima `429 FLOW_CAPACITY_EXCEEDED` dengan `Retry-After: 5` (kuota lunak per flow, [ADR-007](../ai/decisions.md)). Deduplikasi untuk event yang sudah commit tetap berlaku saat kapasitas penuh. Urutan pemeriksaan lengkap ada di [referensi error](errors.md#urutan-validasi-webhook).

## Execution list / detail

- List: `GET /api/v1/executions?flow={slug}&status={status}&event_id={id}&page=&limit=` mengembalikan `data` array ringkas (`execution_id`, `flow_slug`, `status`, `attempts`, `created_at`, `updated_at`) dan `meta` paginasi.
  - Nilai `status` yang valid: `pending`, `running`, `retry_scheduled` (status turunan untuk `pending` dengan `attempts > 0`, [ADR-007](../ai/decisions.md)), `succeeded`, `dead_letter`. Nilai selain daftar tersebut menghasilkan `400 INVALID_PARAMETER`.
  - Filter `flow` untuk slug yang belum terdaftar mengembalikan `200` dengan `data: []` dan `meta.total: 0` ([ADR-009](../ai/decisions.md)).
- Detail: `GET /api/v1/executions/{id}` memakai `public_id` (UUID v4). Path `{id}` yang bukan UUID valid menghasilkan `400 INVALID_PARAMETER`; UUID valid yang tidak ditemukan menghasilkan `404 EXECUTION_NOT_FOUND`. Field `data` berisi `execution_id`, `flow_slug`, `status`, `attempts`, `last_error`, `replayed_from_id` (UUID `public_id` parent hasil self-join, atau `null` jika bukan replay atau parent sudah terhapus retensi), `created_at`, `updated_at`, dan `attempt_history` (diurutkan `attempt_no ASC`). Setiap entri riwayat memuat `attempt`, `status`, `http_status`, `error_code`, `started_at`, dan `finished_at`. Field tanpa nilai bernilai `null`.
- Jangan kembalikan payload lengkap, hasil transform, nilai header, atau token dalam response list/detail pada MVP. Operator memakai log dan `execution_id` untuk debugging.

Contoh detail:

```json
{
  "data": {
    "execution_id": "<uuid>",
    "flow_slug": "order-to-api",
    "status": "retry_scheduled",
    "attempts": 1,
    "last_error": "TARGET_STATUS_RETRYABLE: target returned 503",
    "replayed_from_id": null,
    "created_at": "2026-11-26T08:00:00.000Z",
    "updated_at": "2026-11-26T08:00:03.120Z",
    "attempt_history": [
      {
        "attempt": 1,
        "status": "failed",
        "http_status": 503,
        "error_code": "TARGET_STATUS_RETRYABLE",
        "started_at": "2026-11-26T08:00:01.000Z",
        "finished_at": "2026-11-26T08:00:03.100Z"
      }
    ]
  }
}
```

## Replay

Kirim `POST /api/v1/executions/{id}/replay` tanpa body, dengan query opsional `use_current_flow=true|false` (default `false`, [ADR-008](../ai/decisions.md)). Nilai selain `true`/`false` menghasilkan `400 INVALID_PARAMETER`. Header `Idempotency-Key` wajib, sepanjang 1–128 karakter ASCII tercetak tanpa spasi dan dibandingkan secara case-sensitive. Sumber replay harus berstatus `dead_letter`.

```json
{"data":{"execution_id":"<uuid-replay>","replayed_from_id":"<uuid-asal>","status":"pending"}}
```

- **Default (`use_current_flow=false`):** menyalin payload, snapshot lama, dan `outbound_idempotency_key` asal.
- **`use_current_flow=true`:** menyalin payload dan `outbound_idempotency_key` asal, tetapi mengambil snapshot dari definisi flow terkini (committed) pada saat replay. Berguna setelah memperbaiki URL atau konfigurasi target.
- Request ulang dengan `Idempotency-Key` yang sama untuk execution asal yang sama mengembalikan `202` dengan ID replay yang sama dan status saat dibaca, tanpa memeriksa ulang nilai `use_current_flow`. Gunakan key baru untuk mengubah pilihan.
- Key baru membuat execution bila kuota lunak per flow asal mengizinkan (jika tidak, `429 FLOW_CAPACITY_EXCEEDED`). Sumber yang belum `dead_letter` menghasilkan `409 REPLAY_NOT_ALLOWED`, path `{id}` bukan UUID valid menghasilkan `400 INVALID_PARAMETER`, dan ID yang tidak ada menghasilkan `404 EXECUTION_NOT_FOUND`.
- Outbound key tetap dari asal pada v0.1.0 ([ADR-009](../ai/decisions.md)). Target yang tidak mendukung atau sudah menyimpan hasil error per outbound key dapat mengulang atau mengembalikan respons lama.

Lihat [error HTTP](errors.md) serta [panduan cepat](../getting-started/quickstart.md). Kontrak lengkap dipelihara di `docs/openapi.yaml`.

[Kembali ke indeks dokumentasi](../README.md)
