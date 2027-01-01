-- Per-action L4 security tier (standard | strict | fortress) and exact IP
-- bucket binding switch; same as MySQL migration 0014.

ALTER TABLE botguard_app_action ADD COLUMN security_level TEXT NOT NULL DEFAULT 'standard';
ALTER TABLE botguard_app_action ADD COLUMN reject_exact_ip_change INTEGER NOT NULL DEFAULT 0;
