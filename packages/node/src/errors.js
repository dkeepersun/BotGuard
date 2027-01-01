'use strict';

/**
 * Base class of every SDK error; none of them means "verification passed".
 */
class BotGuardError extends Error {
  /**
   * @param {string} message
   * @param {{ status?: number, code?: string | null, requestId?: string | null, cause?: unknown }} [options]
   */
  constructor(message, options = {}) {
    super(message, options.cause !== undefined ? { cause: options.cause } : undefined);
    this.name = new.target.name;
    this.status = typeof options.status === 'number' ? options.status : 0;
    this.code = typeof options.code === 'string' && options.code !== '' ? options.code : null;
    this.requestId = typeof options.requestId === 'string' && options.requestId !== '' ? options.requestId : null;
  }

  /** Alias for HTTP status code (0 when no response was received). */
  get httpStatus() {
    return this.status;
  }

  /** Alias for contract error code (null when none was returned). */
  get errorCode() {
    return this.code;
  }
}

/**
 * Caller or configuration error: malformed appKey/action/requestId/clientIp
 * (status 0, nothing sent), or any 3xx/4xx response except 429 (bad secret,
 * clock skew, disabled app, idempotency conflict, redirect, wrong endpoint).
 * Retrying the same request cannot succeed; alert operators.
 */
class CallerError extends BotGuardError {}

/**
 * Unknown verification outcome: 429, 5xx, network failure, timeout, or a
 * response that broke the v1 contract. The gateway may already have consumed
 * the token, so do not run the business operation; retry with the same
 * requestId if appropriate.
 */
class UnknownResultError extends BotGuardError {
  /**
   * @param {string} message
   * @param {{ status?: number, code?: string | null, requestId?: string | null, retryAfter?: number | null, protocol?: boolean, cause?: unknown }} [options]
   */
  constructor(message, options = {}) {
    super(message, options);
    this.retryAfter = typeof options.retryAfter === 'number' ? options.retryAfter : null;
    this.protocol = Boolean(options.protocol);
  }
}

/**
 * Contract protocol violation (non-JSON body, missing success/reason, a pass
 * for a different appKey or action, body over 64 KiB, or unexpected 2xx).
 * Treated as an UnknownResultError with protocol=true and never retried.
 */
class ProtocolError extends UnknownResultError {
  /**
   * @param {string} message
   * @param {{ status?: number, code?: string | null, requestId?: string | null, cause?: unknown }} [options]
   */
  constructor(message, options = {}) {
    super(message, { ...options, protocol: true, retryAfter: null });
  }
}

/**
 * @param {unknown} err
 * @returns {err is CallerError}
 */
function isCallerError(err) {
  return err instanceof CallerError;
}

/**
 * @param {unknown} err
 * @returns {err is UnknownResultError}
 */
function isUnknownResultError(err) {
  return err instanceof UnknownResultError;
}

/**
 * @param {unknown} err
 * @returns {err is ProtocolError}
 */
function isProtocolError(err) {
  return err instanceof ProtocolError;
}

module.exports = {
  BotGuardError,
  CallerError,
  UnknownResultError,
  ProtocolError,
  isCallerError,
  isUnknownResultError,
  isProtocolError,
};
