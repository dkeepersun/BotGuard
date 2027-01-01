-- Per-action intent binding and durable consumption switches, policy snapshots,
-- and durable consumed-token ledger.

ALTER TABLE botguard_app_action
  ADD COLUMN require_intent TINYINT(1) NOT NULL DEFAULT 0 COMMENT '1: POST /v1/challenges requires a valid bgi1 intent ticket' AFTER pow_difficulty,
  ADD COLUMN durable_consume TINYINT(1) NOT NULL DEFAULT 0 COMMENT '1: POST /v1/verify records consumed tokens in SQL against Redis failover double-spend' AFTER require_intent;

CREATE TABLE botguard_policy_snapshot (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  app_id BIGINT UNSIGNED NOT NULL,
  policy_version BIGINT UNSIGNED NOT NULL,
  note VARCHAR(255) NOT NULL DEFAULT '',
  actor VARCHAR(64) NOT NULL DEFAULT '',
  snapshot_json MEDIUMTEXT NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  KEY idx_app_id (app_id, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE botguard_consumed_token (
  app_id BIGINT UNSIGNED NOT NULL,
  token_hash CHAR(64) NOT NULL,
  request_id VARCHAR(64) NOT NULL,
  request_digest CHAR(64) NOT NULL,
  outcome VARCHAR(512) NOT NULL,
  consumed_at BIGINT NOT NULL,
  expires_at BIGINT NOT NULL,
  PRIMARY KEY (app_id, token_hash),
  UNIQUE KEY uk_app_request (app_id, request_id),
  KEY idx_expires (expires_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
