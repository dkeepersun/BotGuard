'use strict';

const { randomUUID } = require('node:crypto');

const REASON_TOKEN_INVALID = 'TOKEN_INVALID';
const REASON_TOKEN_EXPIRED = 'TOKEN_EXPIRED';
const REASON_TOKEN_CONSUMED = 'TOKEN_CONSUMED';
const REASON_APP_MISMATCH = 'APP_MISMATCH';
const REASON_ACTION_MISMATCH = 'ACTION_MISMATCH';
const REASON_ORIGIN_NOT_ALLOWED = 'ORIGIN_NOT_ALLOWED';
const REASON_INTENT_MISMATCH = 'INTENT_MISMATCH';

const STEP_UP_FALLBACK = 'STEP_UP_FALLBACK';
const STEP_UP_DEGRADED = 'STEP_UP_DEGRADED';
const STEP_UP_HIGH_RISK = 'STEP_UP_HIGH_RISK';

const REASON_IP_CHANGED = 'IP_CHANGED';
const REASON_EXACT_IP_CHANGED = 'EXACT_IP_CHANGED';
const REASON_VERIFY_IP_CHANGED = 'VERIFY_IP_CHANGED';

const KIND_FALLBACK = 'fallback';
const RISK_HIGH = 'high';
const RISK_CAPACITY_DEGRADED = 'CAPACITY_DEGRADED';

/**
 * Generates a cryptographically random UUID v4 suitable for request_id.
 *
 * @returns {string}
 */
function newRequestId() {
  return randomUUID();
}

/**
 * Reports whether reason is one of the step-up reason codes.
 *
 * @param {string | null | undefined} reason
 * @returns {boolean}
 */
function isStepUp(reason) {
  return (
    reason === STEP_UP_FALLBACK ||
    reason === STEP_UP_DEGRADED ||
    reason === STEP_UP_HIGH_RISK
  );
}

/**
 * Immutable Passed or Rejected verification outcome.
 * Caller errors and unknown outcomes are thrown as CallerError or
 * UnknownResultError instead, so misconfiguration never masquerades as a user
 * failing the captcha.
 */
class VerifyResult {
  static TOKEN_INVALID = REASON_TOKEN_INVALID;
  static TOKEN_EXPIRED = REASON_TOKEN_EXPIRED;
  static TOKEN_CONSUMED = REASON_TOKEN_CONSUMED;
  static APP_MISMATCH = REASON_APP_MISMATCH;
  static ACTION_MISMATCH = REASON_ACTION_MISMATCH;
  static ORIGIN_NOT_ALLOWED = REASON_ORIGIN_NOT_ALLOWED;
  static INTENT_MISMATCH = REASON_INTENT_MISMATCH;

  static STEP_UP_FALLBACK = STEP_UP_FALLBACK;
  static STEP_UP_DEGRADED = STEP_UP_DEGRADED;
  static STEP_UP_HIGH_RISK = STEP_UP_HIGH_RISK;

  static IP_CHANGED = REASON_IP_CHANGED;
  static EXACT_IP_CHANGED = REASON_EXACT_IP_CHANGED;
  static VERIFY_IP_CHANGED = REASON_VERIFY_IP_CHANGED;

  /**
   * @param {{
   *   passed: boolean,
   *   reason?: string | null,
   *   appKey?: string | null,
   *   action?: string | null,
   *   verifiedAt?: number | null,
   *   requestId: string,
   *   challengeKind?: string | null,
   *   riskLevel?: string | null,
   *   riskReasons?: readonly string[],
   *   origin?: string | null
   * }} init
   */
  constructor(init) {
    const ok = Boolean(init.passed);
    this.passed = ok;
    this.rejected = !ok;
    this.reason = !ok && typeof init.reason === 'string' && init.reason !== '' ? init.reason : null;
    this.appKey = typeof init.appKey === 'string' && init.appKey !== '' ? init.appKey : null;
    this.action = typeof init.action === 'string' && init.action !== '' ? init.action : null;
    this.verifiedAt = typeof init.verifiedAt === 'number' ? init.verifiedAt : null;
    this.requestId = String(init.requestId ?? '');
    this.challengeKind = typeof init.challengeKind === 'string' && init.challengeKind !== '' ? init.challengeKind : null;
    this.riskLevel = typeof init.riskLevel === 'string' && init.riskLevel !== '' ? init.riskLevel : null;
    this.riskReasons = Object.freeze(
      Array.isArray(init.riskReasons) ? init.riskReasons.filter((r) => typeof r === 'string') : [],
    );
    this.origin = typeof init.origin === 'string' && init.origin !== '' ? init.origin : null;
    Object.freeze(this);
  }

  /**
   * @param {{
   *   appKey: string,
   *   action: string,
   *   verifiedAt: number,
   *   requestId: string,
   *   challengeKind?: string | null,
   *   riskLevel?: string | null,
   *   riskReasons?: readonly string[],
   *   origin?: string | null
   * }} fields
   * @returns {VerifyResult}
   */
  static ofPass(fields) {
    return new VerifyResult({
      passed: true,
      reason: null,
      appKey: fields.appKey,
      action: fields.action,
      verifiedAt: fields.verifiedAt,
      requestId: fields.requestId,
      challengeKind: fields.challengeKind ?? null,
      riskLevel: fields.riskLevel ?? null,
      riskReasons: fields.riskReasons ?? [],
      origin: fields.origin ?? null,
    });
  }

  /**
   * @param {string} reason
   * @param {string} [requestId]
   * @param {Partial<VerifyResult>} [extra]
   * @returns {VerifyResult}
   */
  static ofReject(reason, requestId = '', extra = {}) {
    return new VerifyResult({
      passed: false,
      reason,
      requestId,
      appKey: extra.appKey ?? null,
      action: extra.action ?? null,
      verifiedAt: extra.verifiedAt ?? null,
      challengeKind: extra.challengeKind ?? null,
      riskLevel: extra.riskLevel ?? null,
      riskReasons: extra.riskReasons ?? [],
      origin: extra.origin ?? null,
    });
  }

  /**
   * Returns the step-up reason when a passed token was earned on a low-cost
   * path or scored high risk (STEP_UP_FALLBACK, STEP_UP_DEGRADED,
   * STEP_UP_HIGH_RISK in contract priority order), or null when none applies.
   *
   * @returns {string | null}
   */
  stepUp() {
    if (!this.passed) {
      return null;
    }
    if (this.challengeKind === KIND_FALLBACK) {
      return STEP_UP_FALLBACK;
    }
    if (this.riskReasons.includes(RISK_CAPACITY_DEGRADED)) {
      return STEP_UP_DEGRADED;
    }
    if (this.riskLevel === RISK_HIGH) {
      return STEP_UP_HIGH_RISK;
    }
    return null;
  }

  /**
   * Reports whether a passed token switched network prefixes (IPv4 /24 or
   * IPv6 /48) or exact IP buckets (IPv4 /32 or IPv6 /64) between issue, solve,
   * and verify (IP_CHANGED, EXACT_IP_CHANGED, or VERIFY_IP_CHANGED).
   *
   * @returns {boolean}
   */
  ipChanged() {
    return (
      this.passed &&
      (this.riskReasons.includes(REASON_VERIFY_IP_CHANGED) ||
        this.riskReasons.includes(REASON_IP_CHANGED) ||
        this.riskReasons.includes(REASON_EXACT_IP_CHANGED))
    );
  }

  /**
   * Serializes the outcome using contract snake_case field names.
   *
   * @returns {Record<string, unknown>}
   */
  toJSON() {
    return {
      passed: this.passed,
      reason: this.reason,
      app_key: this.appKey,
      action: this.action,
      verified_at: this.verifiedAt,
      request_id: this.requestId,
      challenge_kind: this.challengeKind,
      risk_level: this.riskLevel,
      risk_reasons: [...this.riskReasons],
      origin: this.origin,
    };
  }
}

module.exports = {
  REASON_TOKEN_INVALID,
  REASON_TOKEN_EXPIRED,
  REASON_TOKEN_CONSUMED,
  REASON_APP_MISMATCH,
  REASON_ACTION_MISMATCH,
  REASON_ORIGIN_NOT_ALLOWED,
  REASON_INTENT_MISMATCH,
  STEP_UP_FALLBACK,
  STEP_UP_DEGRADED,
  STEP_UP_HIGH_RISK,
  REASON_IP_CHANGED,
  REASON_EXACT_IP_CHANGED,
  REASON_VERIFY_IP_CHANGED,
  KIND_FALLBACK,
  RISK_HIGH,
  RISK_CAPACITY_DEGRADED,
  newRequestId,
  isStepUp,
  VerifyResult,
};
