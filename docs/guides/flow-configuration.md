# Konfigurasi flow YAML

Spesifikasi DSL YAML milik AlurJet `v0.1.0` (terverifikasi oleh parser strict `internal/engine` dan endpoint `POST/PUT /api/v1/flows`).

## Contoh lengkap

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
      timeout: 5s
  retry:
    maxAttempts: 3
    initialDelay: 2s
```

### Root properties

| Field | Wajib | Penjelasan |
|---|---|---|
| `apiVersion` | Ya | Selalu `alurjet/v1` untuk MVP |
| `kind` | Ya | Selalu `Flow` |
| `metadata.name` | Ya | Nama yang ditampilkan (1–255 karakter setelah trim spasi) |
| `metadata.slug` | Ya | ID unik, 1–64 karakter, pola `^[a-z0-9]+(-[a-z0-9]+)*$`. Tidak dapat diubah setelah dibuat |
| `spec.trigger.type` | Ya | Hanya `webhook` |
| `spec.steps` | Ya | Array 1–3 step dengan ID unik dalam **urutan tetap**: maksimal 1 `validate` (opsional) → maksimal 1 `transform` (opsional) → tepat 1 `http` di posisi terakhir ([ADR-009](../ai/decisions.md)) |
| `spec.retry.maxAttempts` | Tidak | Integer `1`–`10`. Default `3`, termasuk percobaan pertama |
| `spec.retry.initialDelay` | Tidak | Durasi `1ms`–`60s`, default `2s`. Backoff eksponensial + jitter ±20% dibatasi `60s` |

## Step yang didukung

**`validate`** (opsional, maksimal 1, hanya di posisi pertama): `required` wajib berisi minimal 1 nama field top-level JSON yang unik dan tidak kosong (`required: []` atau nama duplikat ditolak `422 INVALID_FLOW`) yang harus ada dan tidak `null`. String kosong, `0`, dan `false` dianggap ada. Jika tidak valid, attempt gagal permanen dengan `VALIDATION_FAILED` dan execution berakhir `dead_letter`. Karena validasi berjalan asinkron di worker ([ADR-009](../ai/decisions.md)), payload yang salah tetap menerima `202` saat ingest. Jika masalah ada pada aturan flow, perbaiki flow lalu replay dengan `use_current_flow=true`; jika masalah ada pada data, kirim event baru dengan `X-Event-ID` baru.

**`transform`** (opsional, maksimal 1, sebelum `http`): `fields` wajib berisi 1–64 field (`fields: {}` atau >64 field ditolak `422 INVALID_FLOW`). Gunakan path `$.field` atau `$.nested.field` (nama key tidak boleh mengandung `.`). Jika path ditemukan namun nilainya `null`, nilai `null` diteruskan apa adanya. Jika key tidak ditemukan atau segmen perantara bukan objek (`null`, primitif, atau array), step gagal permanen dengan `MAPPING_PATH_NOT_FOUND`. Tidak mendukung array, literal konstan, ekspresi, atau JS di v0.1.0. Pemetaan mempertahankan token angka JSON, termasuk integer besar dan desimal (misalnya `9007199254740993`). Ukuran dibatasi oleh body masuk (`ALURJET_MAX_PAYLOAD_BYTES`) dan pemeriksaan body final (`ALURJET_MAX_OUTBOUND_BYTES`).

**`http`** (wajib, tepat 1 di posisi terakhir): mengirim JSON aktif ke `url` dengan `method: POST` dan `Content-Type: application/json`. Gunakan timeout positif dengan default `5s` dan maksimum `ALURJET_WORKER_ATTEMPT_TIMEOUT` (nilai di atas batas ditolak `422 INVALID_FLOW` saat import, dan saat runtime tetap dibatasi sisa anggaran attempt). Field `headers` bersifat opsional (lihat bagian Header target). Respons `2xx` berhasil berdasarkan status. Header respons punya batas byte dan worker menutup body tanpa membacanya. HTTP `408`, `429`, `5xx`, timeout, dan kegagalan transport sementara dapat dicoba lagi (pada `429`/`503`, `Retry-After` dihormati hingga cap `60s`). Redirect ditolak. Body JSON hasil serialisasi di atas `ALURJET_MAX_OUTBOUND_BYTES` menghasilkan `OUTBOUND_PAYLOAD_TOO_LARGE` dan `dead_letter` tanpa koneksi outbound. Setiap retry mengulang flow dari payload asli dan memakai outbound `Idempotency-Key` yang sama. Replay juga memakai outbound key asal.

## Contoh input dan output

Input event:

```json
{"order_id":"ORD-001","total":150000}
```

Setelah transform (urutan key deterministik):

```json
{"amount":150000,"orderNumber":"ORD-001"}
```

## Environment variable di URL

Server me-resolve placeholder `${ALURJET_FLOW_TARGET_URL}` saat create/update. Hanya nama berawalan `ALURJET_FLOW_` dengan nilai nonkosong yang diterima. URL akhir harus cocok dengan salah satu origin pada `ALURJET_ALLOWED_ORIGINS` (comma-separated, trim spasi, tanpa path/trailing slash, normalisasi lowercase dan port default `http:80`/`https:443`). HTTPS berlaku untuk target biasa, dengan pengecualian origin demo di konfigurasi Compose (`ALURJET_DEV_PRIVATE_ORIGIN`). Impor ulang flow setelah mengubah variabel. Jangan menaruh secret pada URL atau mencetaknya di log.

## Header target

Step `http` dapat mengirim header tambahan, misalnya untuk autentikasi ke API target. Contoh lengkap: [order-to-api-auth.yaml](../examples/order-to-api-auth.yaml).

```yaml
headers:
  Authorization: "Bearer ${ALURJET_FLOW_TARGET_TOKEN}"
```

- Placeholder harus berawalan `ALURJET_FLOW_` dan variabelnya nonkosong saat create/update, jika tidak flow ditolak dengan `422 INVALID_FLOW`.
- Sistem menyimpan template, bukan nilai. Worker membaca nilai dari environment saat dispatch, sehingga secret tidak masuk database, snapshot, atau response API. API dan worker harus menerima variabel yang sama. Jika variabel hilang atau kosong saat dispatch, attempt gagal permanen dengan `HEADER_RESOLVE_FAILED`.
- Maksimum 10 header. Nama harus token HTTP valid dan nilai tidak boleh memuat CR atau LF.
- Header terlarang: `Host`, `Content-Length`, `Content-Type`, `Transfer-Encoding`, `Connection`, `Idempotency-Key`, dan `Proxy-*`.
- Nilai header tidak dicatat di log dan tidak ditampilkan di API.
- Rotasi secret memerlukan restart API dan worker, tanpa impor ulang flow.

## Aturan parsing YAML

- Body maksimum `ALURJET_MAX_FLOW_YAML_BYTES` (default 64 KiB). Lebih besar menghasilkan `413 PAYLOAD_TOO_LARGE`.
- Field yang tidak dikenal, key YAML duplikat, anchor, alias, dan dokumen YAML ganda ditolak dengan `422 INVALID_FLOW`.
- YAML yang tidak dapat diparse menghasilkan `400 INVALID_YAML`.

## Batasan yang disengaja

- Linear, tidak ada `if`, `switch`, `loop`, atau parallel steps.
- Hanya webhook trigger dan HTTP POST output.
- YAML yang bisa diparse tetapi melanggar DSL menghasilkan `422 INVALID_FLOW`. Slug yang sudah terpakai pada create menghasilkan `409 FLOW_SLUG_CONFLICT`.
- Execution menyimpan definisi terkompilasi saat ingest, termasuk URL teresolusi. Retry dan replay default memakai snapshot itu; replay juga mendukung `?use_current_flow=true` untuk memakai definisi flow terkini ([ADR-008](../ai/decisions.md)). Kebijakan koneksi jaringan yang berlaku tetap diperiksa saat request keluar.
- Pesan error import flow menunjuk lokasi field bermasalah (mis. `spec.steps[1].fields.amount: ...`) agar mudah diperbaiki.

Contoh siap salin: [order-to-api.yaml](../examples/order-to-api.yaml).

[Kembali ke indeks dokumentasi](../README.md)
