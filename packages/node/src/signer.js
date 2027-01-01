'use strict';

const { createHash, createHmac, randomBytes, timingSafeEqual } = require('node:crypto');
const { CallerError } = require('./errors.js');

const MAX_INTENT_SUBJECT_BYTES = 512;
const INTENT_HASH_PATTERN = /^[0-9a-f]{64}$/;

const LONE_SURROGATE_RE = /[\uD800-\uDBFF](?![\uDC00-\uDFFF])|(?<![\uD800-\uDBFF])[\uDC00-\uDFFF]/;

/**
 * Computes the 64-character lowercase hex SHA-256 digest of subject's exact
 * UTF-8 bytes (without trimming whitespace). Empty strings, lone UTF-16
 * surrogates, non-strings, or strings exceeding 512 UTF-8 bytes throw
 * CallerError with code 'INVALID_REQUEST'.
 *
 * @param {string} subject
 * @returns {string}
 */
function hashIntent(subject) {
  if (typeof subject !== 'string' || subject.length === 0 || LONE_SURROGATE_RE.test(subject)) {
    throw new CallerError('BotGuard intent subject 格式错误：应为 1–512 字节的合法 UTF-8 字符串', {
      status: 0,
      code: 'INVALID_REQUEST',
    });
  }
  const raw = Buffer.from(subject, 'utf8');
  if (raw.byteLength < 1 || raw.byteLength > MAX_INTENT_SUBJECT_BYTES) {
    throw new CallerError('BotGuard intent subject 格式错误：应为 1–512 字节的合法 UTF-8 字符串', {
      status: 0,
      code: 'INVALID_REQUEST',
    });
  }
  return createHash('sha256').update(raw).digest('hex');
}

/**
 * BG1-HMAC-SHA256 request signing over exact UTF-8 request body bytes.
 * Matches internal/service/signature and api/fixtures/hmac-signature-v1.json.
 */
class Signer {
  static SCHEME = 'BG1-HMAC-SHA256';
  static VERIFY_PATH = '/v1/verify';
  static INTENT_SCHEME = 'BG1-INTENT-HMAC-SHA256';
  static INTENT_PREFIX = 'bgi1';
  static hashIntent = hashIntent;

  static HEADER_SECRET_ID = 'X-BG-Secret-Id';
  static HEADER_TIMESTAMP = 'X-BG-Timestamp';
  static HEADER_NONCE = 'X-BG-Nonce';
  static HEADER_SIGNATURE = 'X-BG-Signature';

  /**
   * Builds the canonical string to sign for a request.
   *
   * @param {string} method
   * @param {string} path
   * @param {number} timestamp Unix seconds
   * @param {string} nonce
   * @param {string | Uint8Array} body Exact UTF-8 body bytes or string
   * @returns {string}
   */
  static canonical(method, path, timestamp, nonce, body) {
    const raw = typeof body === 'string' ? Buffer.from(body, 'utf8') : Buffer.from(body);
    const bodyHash = createHash('sha256').update(raw).digest('hex');
    return `${Signer.SCHEME}\n${method}\n${path}\n${String(timestamp)}\n${nonce}\n${bodyHash}`;
  }

  /**
   * Builds the canonical string to sign for a bgi1 pre-signed intent ticket.
   *
   * @param {string} appKey
   * @param {string} action
   * @param {string | number} exp
   * @param {string} intentHash
   * @returns {string}
   */
  static intentCanonical(appKey, action, exp, intentHash) {
    return `${Signer.INTENT_SCHEME}\n${appKey}\n${action}\n${String(exp)}\n${intentHash}`;
  }

  /**
   * Computes lowercase hex HMAC-SHA256 signature over canonical string.
   *
   * @param {string | Uint8Array} secretKey
   * @param {string} canonical
   * @returns {string}
   */
  static sign(secretKey, canonical) {
    const key = typeof secretKey === 'string' ? Buffer.from(secretKey, 'utf8') : Buffer.from(secretKey);
    return createHmac('sha256', key).update(canonical, 'utf8').digest('hex');
  }

  /**
   * Constant-time verification of a 64-char lowercase hex signature.
   *
   * @param {string | Uint8Array} secretKey
   * @param {string} canonical
   * @param {string} signature
   * @returns {boolean}
   */
  static verify(secretKey, canonical, signature) {
    if (typeof signature !== 'string' || !/^[0-9a-f]{64}$/.test(signature)) {
      return false;
    }
    const expected = Buffer.from(Signer.sign(secretKey, canonical), 'hex');
    const actual = Buffer.from(signature, 'hex');
    return expected.length === actual.length && timingSafeEqual(expected, actual);
  }

  /**
   * Generates a 32-character base64url CSPRNG nonce.
   *
   * @returns {string}
   */
  static newNonce() {
    return randomBytes(24).toString('base64url');
  }

  /**
   * Generates BG1-HMAC-SHA256 authentication headers for one verify attempt.
   * Every retry must call this again with a fresh timestamp and nonce.
   *
   * @param {string} secretId
   * @param {string | Uint8Array} secretKey
   * @param {string | Uint8Array} body
   * @param {number} [timestamp]
   * @param {string} [nonce]
   * @returns {Record<string, string>}
   */
  static headers(
    secretId,
    secretKey,
    body,
    timestamp = Math.floor(Date.now() / 1000),
    nonce = Signer.newNonce(),
  ) {
    const canonical = Signer.canonical('POST', Signer.VERIFY_PATH, timestamp, nonce, body);
    return {
      [Signer.HEADER_SECRET_ID]: secretId,
      [Signer.HEADER_TIMESTAMP]: String(timestamp),
      [Signer.HEADER_NONCE]: nonce,
      [Signer.HEADER_SIGNATURE]: Signer.sign(secretKey, canonical),
    };
  }
}

module.exports = {
  MAX_INTENT_SUBJECT_BYTES,
  INTENT_HASH_PATTERN,
  hashIntent,
  Signer,
};
