import { createHash, createHmac, randomBytes, timingSafeEqual } from 'node:crypto';

/**
 * BG1-HMAC-SHA256 request signing over exact UTF-8 request body bytes.
 * Matches internal/service/signature and api/fixtures/hmac-signature-v1.json.
 */
export class Signer {
  static SCHEME = 'BG1-HMAC-SHA256';
  static VERIFY_PATH = '/v1/verify';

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
