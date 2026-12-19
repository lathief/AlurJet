# Instalasi dan persyaratan

Panduan ini telah diverifikasi end-to-end pada `v0.1.0` menggunakan Docker Compose dari volume kosong.

## 1. Persyaratan

- Docker + Docker Compose v2.
- Terminal dengan `curl` (opsional: GNU Make untuk `make init` / `make demo`).
- Go 1.23+ hanya diperlukan jika menjalankan atau mengembangkan service tanpa Docker.

## 2. Setup

```bash
git clone https://github.com/lathief/AlurJet.git
cd AlurJet
make init
```

Jika tidak menggunakan `make`, salin `.env.example` ke `.env` (`cp .env.example .env`) lalu ganti **`ALURJET_ADMIN_API_KEY`**, token `order-to-api` dalam **`ALURJET_WEBHOOK_TOKENS_JSON`**, **`ALURJET_MYSQL_PASSWORD`**, serta **`ALURJET_MYSQL_ROOT_PASSWORD`** sebelum startup pertama. Compose memakai `ALURJET_MYSQL_DATABASE`, `ALURJET_MYSQL_USER`, dan `ALURJET_MYSQL_PASSWORD` yang sama untuk menyiapkan database dan memberi akses ke migrator, API, dan worker. Password root diberikan hanya ke service MySQL. Compose demo menyertakan `mock-api` dengan `POST /orders`. Pertahankan origin demo dari `.env.example` untuk `ALURJET_FLOW_TARGET_URL`, `ALURJET_ALLOWED_ORIGINS`, dan `ALURJET_DEV_PRIVATE_ORIGIN`. Admin key dan setiap token webhook harus acak dan minimal 32 karakter. `ALURJET_FLOW_TARGET_TOKEN` hanya diperlukan untuk flow yang memakai `headers`. Port API (`8080`, `9090`), worker metrics (`9091`), dan mock receiver (`8081`) dipublikasikan hanya ke `127.0.0.1`. Pengembang yang menjalankan tes dapat melanjutkan ke [panduan pengembangan](development.md).

Jalankan seluruh service dengan perintah di bawah. MySQL harus sehat, lalu service `migrate` keluar sukses sebelum API dan worker dimulai.

```bash
docker compose up --build -d
curl --fail http://localhost:8080/healthz
```

Respons yang diharapkan adalah HTTP `200` dengan body `{"status":"ok"}`. Jika proses tertahan, periksa `docker compose ps -a` dan `docker compose logs migrate`. Error migrasi akan terlihat di log dan API/worker tidak akan dimulai. Perubahan kredensial pada `.env` setelah volume dibuat harus diselaraskan dengan user yang sudah ada di MySQL.

Lanjutkan ke [panduan cepat](quickstart.md) setelah layanan API dapat diakses.

[Kembali ke indeks dokumentasi](../README.md)
