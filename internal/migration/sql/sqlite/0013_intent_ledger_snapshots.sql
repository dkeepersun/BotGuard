-- Per-action intent binding and durable consumption switches, policy snapshots,
-- and durable consumed-token ledger; same as MySQL migration 0013.

ALTER TABLE botguard_app_action ADD COLUMN require_intent INTEGER NOT NULL DEFAULT 0;
ALTER TABLE botguard_app_action ADD COLUMN durable_consume INTEGER NOT NULL DEFAULT 0;

CREATE TABLE botguard_policy_snapshot (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  app_id INTEGER NOT NULL,
  policy_version INTEGER NOT NULL,
  note TEXT NOT NULL DEFAULT '',
  actor TEXT NOT NULL DEFAULT '',
  snapshot_json TEXT NOT NULL,
  created_at DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%d %H:%M:%f', 'now'))
);
CREATE INDEX idx_policy_snapshot_app_id ON botguard_policy_snapshot (app_id, id);

CREATE TABLE botguard_consumed_token (
  app_id INTEGER NOT NULL,
  token_hash TEXT NOT NULL,
  request_id TEXT NOT NULL,
  request_digest TEXT NOT NULL,
  outcome TEXT NOT NULL,
  consumed_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  PRIMARY KEY (app_id, token_hash)
);
CREATE UNIQUE INDEX uk_consumed_app_req ON botguard_consumed_token (app_id, request_id);
CREATE INDEX idx_consumed_expires ON botguard_consumed_token (expires_at);
