-- Per-app IP/CIDR allow/block list entries and custom risk score thresholds.
-- risk_medium / risk_high of 0 fall back to the gateway's global Risk settings.

ALTER TABLE botguard_app
  ADD COLUMN risk_medium INT NOT NULL DEFAULT 0 COMMENT '0 uses gateway Risk.MediumThreshold' AFTER ui_config,
  ADD COLUMN risk_high INT NOT NULL DEFAULT 0 COMMENT '0 uses gateway Risk.HighThreshold' AFTER risk_medium;

CREATE TABLE botguard_list_entry (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  app_id BIGINT UNSIGNED NOT NULL,
  cidr VARCHAR(64) NOT NULL COMMENT 'canonical IPv4/IPv6 CIDR from netip.ParsePrefix',
  effect VARCHAR(16) NOT NULL COMMENT 'block or allow',
  remark VARCHAR(255) NOT NULL DEFAULT '',
  expires_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_app_cidr (app_id, cidr),
  KEY idx_app_effect (app_id, effect),
  KEY idx_expires (expires_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
