# Benchmark awal AlurJet v0.1.0

Dokumen ini mencatat hasil pengukuran beban awal memakai skrip k6 [`benchmarks/webhook_ingest.js`](../benchmarks/webhook_ingest.js) terhadap stack `docker-compose.yml` standar (`api`, `worker`, `mysql:8.4.3`, dan `mock-api`).

> **Catatan lingkungan:** angka di bawah diukur pada **Docker Desktop di Windows 11 Pro** (virtualisasi WSL2/Linux container). Seperti dicatat di [review multi-peran](ai/review-multi-peran.md), hasil dari Docker Desktop Windows memiliki overhead I/O dan jaringan virtual sehingga **bukan angka produksi bare-metal Linux**. Gunakan perintah reproduksi di bawah pada host Linux untuk angka produksi.

## Spesifikasi lingkungan uji

| Komponen | Nilai |
|---|---|
| Tanggal pengukuran | 2026-12-19 |
| Host | Windows 11 Pro, Intel Core i7-1255U (10 core / 12 thread), RAM 15.7 GB |
| Container runtime | Docker Engine 29.10.2 (Compose v2) |
| Load generator | `grafana/k6:0.54.0` pada jaringan bridge `alurjet_default` (`http://api:8080`) |
| Batas resource Compose | `api`: 0.5 CPU / 256 MB, `worker`: 0.5 CPU / 256 MB (`ALURJET_WORKER_CONCURRENCY=4`), `mysql:8.4.3`: 1.0 CPU / 512 MB, `mock-api`: 0.25 CPU / 128 MB |
| Konfigurasi relevan | `ALURJET_MAX_ACTIVE_PER_FLOW=250`, `ALURJET_MYSQL_MAX_OPEN_CONNS=20`, `ALURJET_WORKER_POLL_INTERVAL=2s` |
| Flow uji | `order-to-api` (`validate` → `transform` → `POST http://mock-api:8081/orders`) |

## Ringkasan hasil pengukuran

### 1. Beban stabil (*steady-state*) — `20 req/s` selama `30s`

| Metrik | Hasil terukur |
|---|---|
| Total request | 601 (`20.02 req/s`) |
| `202 Accepted` (`alurjet_bench_accepted`) | 601 (100.0%) |
| `429 FLOW_CAPACITY_EXCEEDED` | 0 |
| Error tak terduga (`5xx` / `400` / `401`) | 0 (0.00%) |
| Latensi ingest `avg` / `med` | `28.60 ms` / `22.13 ms` |
| Latensi ingest `p(90)` / `p(95)` / `max` | `59.72 ms` / `81.22 ms` / `156.12 ms` |
| Pengiriman worker berhasil (`succeeded`) | 601 / 601 (0 hilang, 0 retry, 0 lease recovery) |
| Rata-rata durasi attempt outbound (`alurjet_attempt_duration_seconds`) | ~`86.9 ms` |
| Antrean tersisa setelah drain (`pending` / `running` / `oldest_ready_age_seconds`) | `0` / `0` / `0` |

### 2. Beban lonjakan (*burst* & kuota lunak) — `80 req/s` selama `15s`

| Metrik | Hasil terukur |
|---|---|
| Total request terkirim | 1.180 (`78.59 req/s`, 21 dropped iterations pada batas 60 VUs) |
| `202 Accepted` (`alurjet_bench_accepted`) | 546 (`36.37 req/s`) |
| `429 FLOW_CAPACITY_EXCEEDED` (`alurjet_bench_capacity_429`) | 634 (`42.23 req/s`) |
| Error tak terduga (`5xx` / `400` / `401`) | 0 (0.00%) |
| Latensi semua respons `avg` / `med` / `p(95)` | `104.71 ms` / `53.70 ms` / `416.90 ms` |
| Latensi khusus `202` `avg` / `med` / `p(95)` | `154.20 ms` / `87.91 ms` / `498.01 ms` |
| Pengiriman worker berhasil (`succeeded` delta) | 546 / 546 (100% dari `202` tuntas, 0 hilang, 0 lease recovery) |
| Rata-rata durasi attempt outbound | ~`118.4 ms` (~33–36 execution/detik pada 4 worker slot & 1.0 CPU MySQL) |
| Antrean tersisa setelah drain | `0` (`oldest_ready_age_seconds = 0`) |

## Interpretasi teknis

- **Tidak ada execution hilang:** seluruh `601 + 546 = 1.147` request `202` dari kedua profil tuntas mencapai `succeeded` dengan `0` `lease_recoveries_total`.
- **Kuota lunak bekerja melindungi DB:** pada lonjakan `80 req/s` yang melampaui kecepatan drain 1 worker (`~35 exec/s` pada limit `0.5 CPU` worker + `1.0 CPU` MySQL), API mulai mengembalikan `429 FLOW_CAPACITY_EXCEEDED` dengan `Retry-After: 5` tanpa menghasilkan satu pun `500 INTERNAL_ERROR`.
- **Bottleneck utama pada konfigurasi Compose default:** CPU limit `mysql` (1.0 CPU) + `worker` (0.5 CPU, `concurrency=4`) menentukan laju drain berkelanjutan sekitar `~35 exec/s`. Menaikkan alokasi CPU MySQL dan `ALURJET_WORKER_CONCURRENCY` (atau menambah replika worker) meningkatkan kapasitas drain.

## Cara mengulang benchmark (Linux / macOS / Git Bash)

Pastikan stack Compose berjalan dan flow `order-to-api` sudah diimpor (`make init && docker compose up --build -d && make demo`), lalu jalankan:

```bash
# Steady-state default (20 req/s selama 30s)
make benchmark

# Profil burst kustom (80 req/s selama 15s)
ALURJET_BENCH_RPS=80 ALURJET_BENCH_DURATION=15s make benchmark
```

Periksa metrik setelah selesai:

```bash
curl -s http://127.0.0.1:9090/metrics | grep '^alurjet_'
curl -s http://127.0.0.1:9091/metrics | grep '^alurjet_'
```

[Kembali ke indeks dokumentasi](README.md)
