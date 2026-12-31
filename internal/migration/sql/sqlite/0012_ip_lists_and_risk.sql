-- Per-app IP/CIDR allow/block list entries and custom risk thresholds; same as MySQL migration 0012.

ALTER TABLE botguard_app ADD COLUMN risk_medium INTEGER NOT NULL DEFAULT 0;
ALTER TABLE botguard_app ADD COLUMN risk_high INTEGER NOT NULL DEFAULT 0;

CREATE TABLE botguard_list_entry (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  app_id INTEGER NOT NULL,
  cidr TEXT NOT NULL,
  effect TEXT NOT NULL,
  remark TEXT NOT NULL DEFAULT '',
  expires_at DATETIME NULL,
  created_at DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%d %H:%M:%f', 'now'))
);
CREATE UNIQUE INDEX uk_list_app_cidr ON botguard_list_entry (app_id, cidr);
CREATE INDEX idx_list_app_effect ON botguard_list_entry (app_id, effect);
CREATE INDEX idx_list_expires ON botguard_list_entry (expires_at);
