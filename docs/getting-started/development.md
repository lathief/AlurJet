# Panduan pengembangan

Panduan ini mencakup perintah pengembangan, pengujian, dan pemeriksaan dokumentasi untuk AlurJet `v0.1.0`. Catatan verifikasi rilis tersimpan di [worklog](../ai/worklog.md).

## Persyaratan

| Alat | Versi |
|---|---|
| Go | 1.23.1 atau lebih baru |
| Docker dan Docker Compose | v2 |
| golangci-lint | `v2.1.6` (sesuai `.golangci.yml` v2 dan `.github/workflows/ci.yml`) |
| GNU Make | opsional, perintah setara tersedia di bawah |

## Perintah harian

| Target | Fungsi |
|---|---|
| `make init` | Membuat `.env` dari `.env.example` dengan rahasia acak (tidak menimpa `.env` yang ada) |
| `make fmt` | `gofmt -s -w .` pada seluruh modul |
| `make lint` | `golangci-lint run ./...` memakai `.golangci.yml` (`govet`, `errcheck`, `staticcheck`, `gosec`) |
| `make test` | `go test ./... -count=1` (tanpa database) |
| `make test-race` | `go test -race ./... -count=1` |
| `make test-integration` | Menjalankan tes MySQL 8.4 terisolasi, lihat bagian berikut |
| `make docs-check` | Memverifikasi paritas `README.md`/`README.id.md` dan seluruh tautan Markdown lokal |
| `make build` | Membangun binary `bin/alurjet` dan `bin/mockapi` |
| `make up` / `make down` | `docker compose up --build -d` dan `docker compose down` |
| `make demo` | Menjalankan alur demo happy-path terhadap stack Compose yang sedang berjalan |
| `make benchmark` | Menjalankan beban k6 (`benchmarks/webhook_ingest.js`) lewat `grafana/k6:0.54.0` |

## Tes integrasi

Tes integrasi memakai build tag `integration` dan Compose terpisah agar tidak menyentuh data demo.

```bash
docker compose -p alurjet-test -f docker-compose.test.yml up -d --wait
go test -tags=integration ./tests/integration/... -count=1
docker compose -p alurjet-test -f docker-compose.test.yml down -v
```

- `docker-compose.test.yml` menjalankan MySQL 8.4 sekali pakai pada port loopback yang dipetakan acak. Alamatnya dibaca oleh tes dari `ALURJET_TEST_MYSQL_DSN`, yang dicetak oleh `make test-integration`.
- Tes memakai migrasi aktual dari `migrations/`. Setiap paket tes membuat database sendiri.
- Hindari `sleep` untuk mengatur urutan. Gunakan barrier dan row lock seperti dijelaskan di [matriks verifikasi](../ai/verification.md).
- `go test -race` memerlukan cgo. Jika compiler C tidak tersedia, jalankan lewat kontainer: `docker run --rm -v "$PWD":/src -w /src golang:1.23.1 go test -race ./... -count=1`.

## Windows

Mesin pengembangan Windows dapat memakai salah satu cara berikut.

1. **Git Bash atau WSL (disarankan).** Contoh `curl` dan `export` di dokumentasi dapat disalin apa adanya.
2. **PowerShell.** Gunakan `curl.exe` (bukan alias `curl`), `$env:NAMA='nilai'` pengganti `export`, dan backtick `` ` `` pengganti `\` di akhir baris.
3. Simpan berkas `.sh`, `.yaml`, dan `.sql` dengan akhir baris LF. Atur `git config core.autocrlf input` agar migrasi dan skrip tidak rusak.

## Konvensi singkat

Aturan lengkap ada di [AGENTS.md](../../AGENTS.md). Ringkasnya:

- Kode, identifier, error code, dan log memakai bahasa Inggris. Dokumentasi memakai bahasa Indonesia.
- `context.Context` menjadi argumen pertama fungsi yang melakukan I/O. Bungkus error dengan `%w`. Jangan `panic` di jalur request.
- Tes bergaya table-driven. Tidak ada I/O jaringan nyata pada tes unit.
- Jangan mencatat token, nilai header, atau payload mentah.

## Proses runtime

- **Graceful shutdown:** SIGTERM menghentikan polling baru, menunggu attempt aktif sampai `ALURJET_SHUTDOWN_TIMEOUT`, lalu keluar. Attempt yang tidak selesai dipulihkan oleh recovery lease.
- **Multi-instance:** beberapa API dan worker aman dijalankan bersamaan karena claim memakai `SKIP LOCKED`. Admin key, token webhook, dan variabel `ALURJET_FLOW_*` dibaca saat startup, jadi perubahan memerlukan restart. API dan worker harus menerima nilai `ALURJET_FLOW_*` yang sama.
- **Health & metrics:** `GET /healthz` dan `GET /metrics` tersedia pada API maupun worker melalui `ALURJET_METRICS_ADDR` (default `:9090` di kontainer; dipublikasikan ke `127.0.0.1:9090` untuk API dan `127.0.0.1:9091` untuk worker di Compose), dan Compose memakai `alurjet healthcheck` untuk kedua service ([ADR-009](../ai/decisions.md)).

[Kembali ke indeks dokumentasi](../README.md)
