# Referensi database

> **Status (v2 — diselaraskan dengan [ADR-007](../ai/decisions.md) & [ADR-009](../ai/decisions.md)).** DDL v2 di bawah telah tertanam di `migrations/000001_initial_schema.up.sql` dan **lulus tes integrasi pada `mysql:8.4.3`** (`TestMigrationsAndDDLConstraints`, lihat [worklog](../ai/worklog.md)).

## Aturan umum

- Engine InnoDB, MySQL 8.4 LTS, charset tabel `utf8mb4`.
- Driver aplikasi memakai parameter DSN `parseTime=true&loc=UTC&transaction_isolation=%27READ-COMMITTED%27`. Pool diatur di `internal/repositories/mysql/db.go`: `MaxOpenConns` (`ALURJET_MYSQL_MAX_OPEN_CONNS`, default `20`), `MaxIdleConns = max(MaxOpenConns / 2, 1)`, dan `ConnMaxLifetime = 5m` untuk mencegah koneksi stale setelah `wait_timeout` MySQL.
- Waktu memakai `DATETIME(3)` dalam UTC. Nilai waktu keputusan diambil dari `UTC_TIMESTAMP(3)` MySQL, bukan jam aplikasi. Kolom `updated_at` tidak memakai `ON UPDATE`, sehingga **aplikasi wajib mengisi `updated_at = UTC_TIMESTAMP(3)` pada setiap `UPDATE`**.
- Kolom kunci yang dibandingkan case-sensitive (`slug`, `public_id`, `event_id`, `replay_request_key`, `lease_token`, `outbound_idempotency_key`) memakai `CHARACTER SET ascii COLLATE ascii_bin`. Collation biner membuat `Order-1` dan `order-1` dianggap berbeda.
- `flows.id` dan `executions.id` bertipe `BIGINT UNSIGNED` auto-increment untuk menjaga clustered index tetap urut dan indeks sekunder ringkas. `executions.public_id` adalah UUID v4 `CHAR(36)` huruf kecil unik yang terekspos sebagai `execution_id` pada API ([ADR-007](../ai/decisions.md)).
- `payload_json` dan `flow_snapshot` disimpan sebagai `LONGTEXT` agar token angka JSON asli tidak berubah. MySQL tidak mengkueri isinya.

## ERD

```mermaid
erDiagram
  flows ||--o{ executions : "flow_id"
  executions ||--o{ execution_attempts : "execution_id"
  executions |o--o{ executions : "replayed_from_id"
  flows {
    bigint id PK
    varchar slug UK
  }
  executions {
    bigint id PK
    char public_id UK
    bigint flow_id FK
    bigint replayed_from_id FK
    varchar event_id
    varchar status
    smallint attempts
    datetime available_at
  }
  execution_attempts {
    bigint id PK
    bigint execution_id FK
    smallint attempt_no
  }
```

## DDL

```sql
CREATE TABLE flows (
  id                       BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  slug                     VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  name                     VARCHAR(255) NOT NULL,
  definition_yaml          MEDIUMTEXT NOT NULL,
  compiled_definition_json LONGTEXT NOT NULL,
  created_at               DATETIME(3) NOT NULL DEFAULT (UTC_TIMESTAMP(3)),
  updated_at               DATETIME(3) NOT NULL DEFAULT (UTC_TIMESTAMP(3)),
  PRIMARY KEY (id),
  UNIQUE KEY uq_flows_slug (slug)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE executions (
  id                       BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  public_id                CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  flow_id                  BIGINT UNSIGNED NOT NULL,
  event_id                 VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NULL,
  payload_json             LONGTEXT NOT NULL,
  payload_hash             CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  flow_snapshot            LONGTEXT NOT NULL,
  outbound_idempotency_key VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  replayed_from_id         BIGINT UNSIGNED NULL,
  replay_request_key       VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NULL,
  status                   VARCHAR(16) CHARACTER SET ascii NOT NULL,
  attempts                 SMALLINT UNSIGNED NOT NULL DEFAULT 0,
  available_at             DATETIME(3) NOT NULL,
  lease_until              DATETIME(3) NULL,
  lease_token              CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NULL,
  last_error               VARCHAR(255) NULL,
  created_at               DATETIME(3) NOT NULL DEFAULT (UTC_TIMESTAMP(3)),
  updated_at               DATETIME(3) NOT NULL DEFAULT (UTC_TIMESTAMP(3)),
  PRIMARY KEY (id),
  UNIQUE KEY uq_exec_public_id (public_id),
  UNIQUE KEY uq_exec_flow_event (flow_id, event_id),
  UNIQUE KEY uq_exec_replay (replayed_from_id, replay_request_key),
  KEY ix_exec_ready (status, available_at, id),
  KEY ix_exec_lease (status, lease_until, id),
  KEY ix_exec_flow_status (flow_id, status),
  KEY ix_exec_flow_id (flow_id, id),
  KEY ix_exec_event_id (event_id),
  KEY ix_exec_status_updated (status, updated_at),
  CONSTRAINT fk_exec_flow FOREIGN KEY (flow_id) REFERENCES flows (id),
  CONSTRAINT fk_exec_replayed_from FOREIGN KEY (replayed_from_id) REFERENCES executions (id) ON DELETE SET NULL,
  CONSTRAINT ck_exec_status CHECK (status IN
    ('pending','running','succeeded','dead_letter'))
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE execution_attempts (
  id           BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  execution_id BIGINT UNSIGNED NOT NULL,
  attempt_no   SMALLINT UNSIGNED NOT NULL,
  lease_token  CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  status       VARCHAR(16) CHARACTER SET ascii NOT NULL,
  http_status  SMALLINT UNSIGNED NULL,
  error_code   VARCHAR(64) CHARACTER SET ascii NULL,
  started_at   DATETIME(3) NOT NULL,
  finished_at  DATETIME(3) NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uq_attempt_no (execution_id, attempt_no),
  CONSTRAINT fk_attempt_exec FOREIGN KEY (execution_id) REFERENCES executions (id) ON DELETE CASCADE,
  CONSTRAINT ck_attempt_status CHECK (status IN
    ('running','succeeded','failed','lease_expired'))
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
```

### Catatan

- Status tersimpan hanya 4 nilai: `pending`, `running`, `succeeded`, `dead_letter`. Status `retry_scheduled` pada API dan metrik adalah **status turunan**: `status = 'pending' AND attempts > 0` ([ADR-007](../ai/decisions.md)).
- `UNIQUE(flow_id, event_id)` dan `UNIQUE(replayed_from_id, replay_request_key)` mengizinkan banyak baris dengan nilai `NULL`. Execution hasil replay tidak membawa `event_id`, dan execution webhook tidak membawa `replayed_from_id`.
- `outbound_idempotency_key` diisi dari `public_id` pada ingest dan disalin apa adanya saat replay.
- `replayed_from_id` memakai `ON DELETE SET NULL` dan `execution_attempts.execution_id` memakai `ON DELETE CASCADE` agar pembersihan retensi berjalan bersih. Query API detail/replay wajib melakukan `LEFT JOIN executions parent ON parent.id = e.replayed_from_id` untuk mengembalikan `parent.public_id` (UUID), bukan `BIGINT` internal.
- `last_error` menyimpan kode error dan pesan singkat tanpa payload, token, atau nilai header.
- `status` berupa `VARCHAR` dengan `CHECK` agar migrasi status baru tidak memerlukan `ALTER` enum. MySQL 8.4 menegakkan `CHECK`.
- Kolom waktu memakai default ekspresi `(UTC_TIMESTAMP(3))`. Aplikasi tetap mengisi `available_at` dan `updated_at` secara eksplisit dari `UTC_TIMESTAMP(3)`.

## Query kunci

Detail alur ada di [desain sistem §5](../../SYSTEM_DESIGN.md). Bentuk query:

```sql
-- Claim (transaksi READ COMMITTED; hanya pilih id, muat payload/snapshot setelah lock;
-- lalu SELECT UTC_TIMESTAMP(3) sebagai db_now)
SELECT id FROM executions
WHERE status = 'pending' AND available_at <= UTC_TIMESTAMP(3)
ORDER BY available_at, id
LIMIT 1
FOR UPDATE SKIP LOCKED;

-- Recovery (batas ALURJET_WORKER_RECOVERY_BATCH)
SELECT id FROM executions
WHERE status = 'running' AND lease_until <= UTC_TIMESTAMP(3)
ORDER BY lease_until, id
LIMIT ?
FOR UPDATE SKIP LOCKED;

-- Kuota lunak per flow (tanpa lock row flow; berhenti di ALURJET_MAX_ACTIVE_PER_FLOW)
SELECT COUNT(*) FROM (
  SELECT 1 FROM executions
  WHERE flow_id = ? AND status IN ('pending','running')
  LIMIT ?
) AS t;

-- Detail execution untuk API (resolusi public_id parent replay)
SELECT e.public_id, f.slug, e.status, e.attempts, e.last_error,
       p.public_id AS replayed_from_public_id, e.created_at, e.updated_at
FROM executions e
JOIN flows f ON f.id = e.flow_id
LEFT JOIN executions p ON p.id = e.replayed_from_id
WHERE e.public_id = ?;

-- Retensi batch (hapus terminal lebih tua dari ALURJET_RETENTION_DAYS memakai waktu MySQL)
DELETE FROM executions
WHERE status IN ('succeeded', 'dead_letter')
  AND updated_at < DATE_SUB(UTC_TIMESTAMP(3), INTERVAL ? DAY)
ORDER BY updated_at, id
LIMIT ?;
```

Setelah recovery memilih kandidat, periksa ulang status, token, dan `lease_until <= db_now` dengan waktu MySQL baru, seperti dijelaskan di desain. Rencana eksekusi `EXPLAIN` query claim telah diverifikasi oleh `TestM2Worker_ClaimExplainUsesIndexWithoutFilesort` agar memakai indeks `ix_exec_ready` tanpa filesort.

## Pertumbuhan data dan retensi

`payload_json` dan `flow_snapshot` disimpan sebagai teks biasa (`LONGTEXT`), sehingga tabel `executions` tumbuh seiring jumlah event dan payload dapat berisi data pribadi. Worker menjalankan job retensi bertahap untuk menghapus execution terminal (`succeeded`, `dead_letter`) yang `updated_at`-nya lebih tua dari `ALURJET_RETENTION_DAYS` (default `14`; `0` menonaktifkan) ([ADR-009](../ai/decisions.md)). Execution `pending` dan `running` tidak pernah dihapus.

**Konsekuensi retensi:**
- Jendela deduplikasi webhook sama dengan masa retensi: event yang dikirim ulang setelah baris terminal terhapus akan diproses sebagai execution baru.
- Jika execution asal replay terhapus, `replayed_from_id` pada execution anak menjadi `NULL` (`ON DELETE SET NULL`), sehingga lineage parent tidak lagi tampil di API.

Untuk demo lokal, bersihkan volume dengan `docker compose down -v`. Rencanakan backup `mysqldump` sebelum memakai data nyata.

[Kembali ke indeks dokumentasi](../README.md)
