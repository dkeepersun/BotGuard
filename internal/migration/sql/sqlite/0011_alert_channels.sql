-- Where the console sends alerts; same as MySQL migration 0011.

CREATE TABLE botguard_alert_channel (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  channel_key TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL,
  kind TEXT NOT NULL,
  host TEXT NOT NULL DEFAULT '',
  signed INTEGER NOT NULL DEFAULT 0,
  config_ciphertext BLOB NOT NULL,
  config_kek_id TEXT NOT NULL,
  muted_rules TEXT NOT NULL DEFAULT '',
  enabled INTEGER NOT NULL DEFAULT 1,
  version INTEGER NOT NULL DEFAULT 1,
  created_at DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%d %H:%M:%f', 'now'))
);
