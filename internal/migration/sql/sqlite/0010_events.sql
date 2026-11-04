-- Solve and verify events kept for search; same as MySQL migration 0010.

CREATE TABLE botguard_event (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  app_id INTEGER NOT NULL,
  at_ms INTEGER NOT NULL,
  type TEXT NOT NULL,
  action TEXT NOT NULL DEFAULT '',
  kind TEXT NOT NULL DEFAULT '',
  result TEXT NOT NULL,
  level TEXT NOT NULL DEFAULT '',
  reasons TEXT NOT NULL DEFAULT '',
  ip_tag TEXT NOT NULL DEFAULT '',
  request_id TEXT NOT NULL DEFAULT '',
  pointer TEXT NOT NULL DEFAULT '',
  device TEXT NOT NULL DEFAULT ''
);
CREATE INDEX idx_event_app_at ON botguard_event (app_id, at_ms);
CREATE INDEX idx_event_at ON botguard_event (at_ms);
