-- Where the console sends alerts (docs/deploy.md 告警通知). The address and
-- signing secret are credentials, sealed with the KEK like app secrets
-- (config_ciphertext holds alert.Target as JSON); host is only a hint for the
-- page. muted_rules lists what the channel does not want, so rules added
-- later reach existing channels. version counts edits.

CREATE TABLE botguard_alert_channel (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  channel_key VARCHAR(40) NOT NULL,
  name VARCHAR(64) NOT NULL,
  kind VARCHAR(16) NOT NULL,
  host VARCHAR(255) NOT NULL DEFAULT '',
  signed TINYINT(1) NOT NULL DEFAULT 0 COMMENT 'has a signing secret',
  config_ciphertext VARBINARY(4096) NOT NULL,
  config_kek_id VARCHAR(32) NOT NULL,
  muted_rules VARCHAR(255) NOT NULL DEFAULT '',
  enabled TINYINT(1) NOT NULL DEFAULT 1,
  version BIGINT NOT NULL DEFAULT 1,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_channel_key (channel_key)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
