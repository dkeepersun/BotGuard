-- Per-action L4 security tier (standard | strict | fortress) and exact IP
-- bucket binding switch.

ALTER TABLE botguard_app_action
  ADD COLUMN security_level VARCHAR(16) NOT NULL DEFAULT 'standard' COMMENT 'standard | strict | fortress' AFTER durable_consume,
  ADD COLUMN reject_exact_ip_change TINYINT(1) NOT NULL DEFAULT 0 COMMENT '1: reject exact IP bucket (/32 or /64) change across issue/solve/verify' AFTER security_level;
