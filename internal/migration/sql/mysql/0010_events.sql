-- Solve and verify events kept in the database for search and longer-term
-- statistics (docs/admin.md 事件检索). The gateway writes them in batches,
-- off the request path; admin-web deletes rows older than
-- Cleanup.EventDays. Same redaction as the Redis list: the IP is only a
-- salted hash prefix, and no token, signature or request body is stored.

CREATE TABLE botguard_event (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  app_id BIGINT UNSIGNED NOT NULL,
  at_ms BIGINT NOT NULL COMMENT 'unix milliseconds, as the gateway saw it',
  type VARCHAR(8) NOT NULL COMMENT 'solve or verify',
  action VARCHAR(64) NOT NULL DEFAULT '',
  kind VARCHAR(32) NOT NULL DEFAULT '',
  result VARCHAR(32) NOT NULL COMMENT 'pass or the error / reject code',
  level VARCHAR(8) NOT NULL DEFAULT '',
  reasons VARCHAR(512) NOT NULL DEFAULT '' COMMENT 'risk reason codes as ,A,B, so LIKE ''%,A,%'' finds one',
  ip_tag CHAR(12) NOT NULL DEFAULT '',
  request_id VARCHAR(64) NOT NULL DEFAULT '',
  pointer VARCHAR(8) NOT NULL DEFAULT '',
  device VARCHAR(64) NOT NULL DEFAULT '',
  PRIMARY KEY (id),
  KEY idx_app_at (app_id, at_ms),
  KEY idx_at (at_ms)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
