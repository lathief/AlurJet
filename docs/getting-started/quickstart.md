# Panduan cepat menjalankan flow pertama

Panduan ini telah diverifikasi end-to-end dari volume Docker Compose kosong pada `v0.1.0`. Untuk menjalankan alur happy-path (langkah 1–4) secara otomatis dalam satu perintah, jalankan `make demo`.

Selesaikan [instalasi lokal](installation.md) dan jalankan perintah berikut dari root proyek. Contoh memakai bash. Pada Windows gunakan Git Bash atau WSL, lihat [panduan pengembangan](development.md#windows).

## 1. Import flow YAML

Flow contoh: [`docs/examples/order-to-api.yaml`](../examples/order-to-api.yaml). Untuk target yang memerlukan header autentikasi, lihat [`order-to-api-auth.yaml`](../examples/order-to-api-auth.yaml).

```bash
export ALURJET_ADMIN_API_KEY='isi-sama-dengan-env'

curl -i -X POST http://localhost:8080/api/v1/flows \
  -H "Authorization: Bearer ${ALURJET_ADMIN_API_KEY}" \
  -H 'Content-Type: application/yaml' \
  --data-binary @docs/examples/order-to-api.yaml
```

Respons target: `201 Created` berisi `data.slug = "order-to-api"`.

## 2. Kirim webhook

```bash
export WEBHOOK_TOKEN='isi-token-order-to-api-dari-konfigurasi-server'

curl -i -X POST http://localhost:8080/api/v1/webhooks/order-to-api \
  -H "X-Webhook-Token: ${WEBHOOK_TOKEN}" \
  -H 'X-Event-ID: demo-order-001' \
  -H 'Content-Type: application/json' \
  --data-binary @docs/examples/order-event.json
```

Respons target `202 Accepted`:

```json
{
  "data": {
    "execution_id": "<generated-uuid>",
    "status": "pending"
  }
}
```

`202` berarti diterima dan sudah **disimpan**, bukan berarti outbound HTTP selesai.

## 3. Periksa hasil pada mock

Mock receiver mencatat setiap POST yang diterima (hingga 1.000 entri terbaru). Port mock dipublikasikan hanya ke loopback untuk demo.

```bash
curl http://127.0.0.1:8081/_received
```

Respons memuat body `{"amount":150000,"orderNumber":"ORD-001"}` (urutan key deterministik) dan header `Idempotency-Key` yang sama pada setiap retry. Status akhir dan riwayat attempt dapat diperiksa melalui endpoint execution di langkah 4, metrik Prometheus (`http://127.0.0.1:9090/metrics` untuk API dan `http://127.0.0.1:9091/metrics` untuk worker), maupun log worker (`docker compose logs worker`).

## 4. Periksa execution

```bash
curl -H "Authorization: Bearer ${ALURJET_ADMIN_API_KEY}" \
  'http://localhost:8080/api/v1/executions?flow=order-to-api'

curl -H "Authorization: Bearer ${ALURJET_ADMIN_API_KEY}" \
  'http://localhost:8080/api/v1/executions/<execution_id>'
```

Status akan berubah dari `pending` menjadi `running`, lalu `succeeded`, `retry_scheduled`, atau `dead_letter`.

## 5. Coba error dan retry

Jalankan target mock dalam mode gagal sekali:

```bash
ALURJET_MOCK_MODE=fail_once docker compose up -d mock-api
```

Kirim ulang perintah webhook dengan **ID event baru** (misalnya `demo-order-002`). Untuk outbound key baru, mock mengembalikan `500` pada POST pertama dan `200` pada berikutnya. Periksa `GET /_received` untuk melihat dua POST dengan `idempotency_key` yang sama, lalu periksa detail execution untuk melihat riwayat 2 attempt dan status akhir `succeeded`.

Untuk membuat dead-letter, jalankan `ALURJET_MOCK_MODE=always_fail docker compose up -d mock-api`, lalu kirim event lain dengan ID baru (misalnya `demo-order-003`). Tunggu hingga jatah 3 attempt habis (`status: "dead_letter"`). Sebelum replay, pulihkan target dengan `ALURJET_MOCK_MODE=success docker compose up -d mock-api`.

## 6. Replay execution dead-letter

Isi `EXECUTION_ID` dengan ID execution `dead_letter`, lalu kirim request replay:

```bash
curl -i -X POST "http://localhost:8080/api/v1/executions/${EXECUTION_ID}/replay" \
  -H "Authorization: Bearer ${ALURJET_ADMIN_API_KEY}" \
  -H 'Idempotency-Key: demo-replay-001'
```

Respons `202` berisi ID baru dan `replayed_from_id`. Gunakan key request yang sama bila respons replay hilang. Execution replay meneruskan outbound key dari execution asal. Jika dead-letter disebabkan URL atau konfigurasi flow yang salah, perbarui flow terlebih dahulu lalu tambahkan `?use_current_flow=true` pada URL replay ([ADR-008](../ai/decisions.md)).

## 7. Stop environment

```bash
docker compose down
```

Gunakan `docker compose down -v` **hanya jika memang ingin menghapus volume database lokal**.

Lihat [pelacakan execution](../guides/tracking-executions.md) dan [konfigurasi flow](../guides/flow-configuration.md).

[Kembali ke indeks dokumentasi](../README.md)
