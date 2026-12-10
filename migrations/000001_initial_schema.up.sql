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
