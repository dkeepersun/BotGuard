'use strict';

const { isIP } = require('node:net');
const { inspect } = require('node:util');
const { CallerError, ProtocolError, UnknownResultError } = require('./errors.js');
const { VerifyResult, newRequestId } = require('./result.js');
const { INTENT_HASH_PATTERN, MAX_INTENT_SUBJECT_BYTES, Signer, hashIntent } = require('./signer.js');

const DEFAULT_TIMEOUT_MS = 3000;
const MIN_TIMEOUT_MS = 50;
const MAX_RESPONSE_BYTES = 64 * 1024;
const DEFAULT_INTENT_TTL_SECONDS = 300;
const MIN_INTENT_TTL_SECONDS = 1;
const MAX_INTENT_TTL_SECONDS = 86400;

const APP_KEY_PATTERN = /^[A-Za-z0-9_-]{8,64}$/;
const SECRET_ID_PATTERN = /^[A-Za-z0-9_-]{8,64}$/;
const ACTION_PATTERN = /^[a-z0-9_]{1,32}$/;
const REQUEST_ID_PATTERN = /^[A-Za-z0-9_-]{1,64}$/;
const TOKEN_PATTERN = /^[A-Za-z0-9._-]{1,256}$/;

const LONE_SURROGATE_RE = /[\uD800-\uDBFF](?![\uDC00-\uDFFF])|(?<![\uD800-\uDBFF])[\uDC00-\uDFFF]/;

const HTTP_DATE_PREFIX = /^(?:Mon|Tue|Wed|Thu|Fri|Sat|Sun|Monday|Tuesday|Wednesday|Thursday|Friday|Saturday|Sunday),?\s/i;

/**
 * @param {unknown} timeout
 * @returns {number}
 */
function clampTimeout(timeout) {
  if (typeof timeout !== 'number' || !Number.isFinite(timeout) || timeout <= 0) {
    return DEFAULT_TIMEOUT_MS;
  }
  return timeout < MIN_TIMEOUT_MS ? MIN_TIMEOUT_MS : timeout;
}

/**
 * Validates a bare IPv4 or IPv6 literal without port, brackets, CIDR, zone
 * suffix, or surrounding whitespace, at most 64 characters.
 *
 * @param {unknown} value
 * @returns {boolean}
 */
function isValidClientIp(value) {
  if (typeof value !== 'string' || value.length === 0 || value.length > 64) {
    return false;
  }
  if (value.trim() !== value || value.includes('%')) {
    return false;
  }
  return isIP(value) !== 0;
}

/**
 * Parses an RFC 9110 Retry-After header as delay-seconds or HTTP-date.
 * Returns null when absent or unparseable, 0 for an HTTP-date in the past.
 *
 * @param {string | null | undefined} header
 * @param {number} nowMs
 * @returns {number | null}
 */
function parseRetryAfter(header, nowMs) {
  if (typeof header !== 'string') {
    return null;
  }
  const value = header.trim().replace(/\s+/g, ' ');
  if (value === '') {
    return null;
  }
  if (/^\d+$/.test(value)) {
    const secs = Number.parseInt(value, 10);
    return Number.isSafeInteger(secs) ? secs : null;
  }
  if (!HTTP_DATE_PREFIX.test(value)) {
    return null;
  }
  const atMs = Date.parse(value);
  if (Number.isNaN(atMs)) {
    return null;
  }
  return Math.max(0, Math.floor((atMs - nowMs) / 1000));
}

/**
 * Reads a fetch Response body capped at MAX_RESPONSE_BYTES.
 *
 * @param {Response} resp
 * @returns {Promise<{ text: string, truncated: boolean }>}
 */
async function readBoundedBody(resp) {
  if (resp.body && typeof resp.body.getReader === 'function') {
    const reader = resp.body.getReader();
    /** @type {Buffer[]} */
    const chunks = [];
    let total = 0;
    try {
      while (true) {
        const { done, value } = await reader.read();
        if (done) {
          break;
        }
        if (value && value.byteLength > 0) {
          total += value.byteLength;
          if (total > MAX_RESPONSE_BYTES) {
            await reader.cancel().catch(() => {});
            return { text: '', truncated: true };
          }
          chunks.push(Buffer.from(value.buffer, value.byteOffset, value.byteLength));
        }
      }
    } finally {
      reader.releaseLock();
    }
    return { text: Buffer.concat(chunks, total).toString('utf8'), truncated: false };
  }

  if (typeof resp.arrayBuffer === 'function') {
    const buf = Buffer.from(await resp.arrayBuffer());
    if (buf.byteLength > MAX_RESPONSE_BYTES) {
      return { text: '', truncated: true };
    }
    return { text: buf.toString('utf8'), truncated: false };
  }

  const text = typeof resp.text === 'function' ? await resp.text() : '';
  if (Buffer.byteLength(text, 'utf8') > MAX_RESPONSE_BYTES) {
    return { text: '', truncated: true };
  }
  return { text, truncated: false };
}

/**
 * Server-side BotGuard verification client (/v1/verify).
 */
class Client {
  static hashIntent = hashIntent;

  /** @type {Buffer} */
  #secretKey;
  /** @type {typeof globalThis.fetch} */
  #fetch;
  /** @type {() => number} */
  #now;

  /**
   * @param {string} endpoint Gateway base URL, e.g. https://captcha.example.com
   * @param {string} secretId
   * @param {string} secretKey
   * @param {{
   *   appKey?: string,
   *   timeout?: number,
   *   retries?: number,
   *   fetch?: typeof globalThis.fetch,
   *   now?: () => number
   * }} [options]
   */
  constructor(endpoint, secretId, secretKey, options = {}) {
    if (typeof secretId !== 'string' || secretId === '' || typeof secretKey !== 'string' || secretKey === '') {
      throw new TypeError('botguard: secretId 和 secretKey 不能为空');
    }
    if (typeof endpoint !== 'string' || (!endpoint.startsWith('https://') && !endpoint.startsWith('http://'))) {
      throw new TypeError(`botguard: endpoint 必须以 http:// 或 https:// 开头：${String(endpoint)}`);
    }
    const fetchImpl = options.fetch ?? globalThis.fetch;
    if (typeof fetchImpl !== 'function') {
      throw new TypeError('botguard: fetch 不可用，请使用 Node.js 18+ 或传入自定义 fetch');
    }

    this.url = endpoint.replace(/\/+$/, '') + Signer.VERIFY_PATH;
    this.secretId = secretId;
    this.#secretKey = Buffer.from(secretKey, 'utf8');
    this.appKey = typeof options.appKey === 'string' && options.appKey !== '' ? options.appKey : null;
    this.timeout = clampTimeout(options.timeout);
    this.retries =
      typeof options.retries === 'number' && Number.isFinite(options.retries)
        ? Math.max(0, Math.trunc(options.retries))
        : 0;
    this.#fetch = fetchImpl;
    this.#now = typeof options.now === 'function' ? options.now : () => Date.now();
  }

  /**
   * Pre-signs an offline bgi1 business intent ticket for action and subject
   * using the client's configured appKey, secretId, and secretKey.
   *
   * @param {string} action
   * @param {string} subject
   * @param {{ ttlSeconds?: number, now?: number | Date }} [options]
   * @returns {string}
   */
  signIntent(action, subject, options = {}) {
    if (options === null || typeof options !== 'object' || Array.isArray(options)) {
      throw new CallerError('BotGuard 签发意图凭证失败，options 必须为对象', {
        status: 0,
        code: 'INVALID_REQUEST',
      });
    }
    const { ttlSeconds = DEFAULT_INTENT_TTL_SECONDS, now } = options;

    /** @type {number} */
    let nowSec;
    if (now === undefined || now === null) {
      nowSec = Math.floor(this.#now() / 1000);
    } else if (now instanceof Date) {
      nowSec = Math.floor(now.getTime() / 1000);
    } else if (typeof now === 'number' && Number.isSafeInteger(now)) {
      nowSec = now;
    } else {
      nowSec = Number.NaN;
    }

    /** @type {string | null} */
    let bad = null;
    if (typeof this.appKey !== 'string' || !APP_KEY_PATTERN.test(this.appKey)) {
      bad = 'app_key 格式错误：应通过 appKey 选项配置 [A-Za-z0-9_-]，8–64 个字符';
    } else if (!SECRET_ID_PATTERN.test(this.secretId)) {
      bad = 'secret_id 格式错误：应为 [A-Za-z0-9_-]，8–64 个字符';
    } else if (this.#secretKey.byteLength === 0) {
      bad = 'secret_key 不能为空';
    } else if (typeof action !== 'string' || !ACTION_PATTERN.test(action)) {
      bad = 'action 格式错误：应为 [a-z0-9_]，1–32 个字符，并由后端写死';
    } else if (
      typeof ttlSeconds !== 'number' ||
      !Number.isSafeInteger(ttlSeconds) ||
      ttlSeconds < MIN_INTENT_TTL_SECONDS ||
      ttlSeconds > MAX_INTENT_TTL_SECONDS
    ) {
      bad = 'ttlSeconds 超出范围：应为 1–86400 的整数秒';
    } else if (!Number.isSafeInteger(nowSec) || nowSec <= 0) {
      bad = 'now 时间戳无效';
    }
    if (bad !== null) {
      throw new CallerError(`BotGuard 签发意图凭证失败，${bad}`, {
        status: 0,
        code: 'INVALID_REQUEST',
      });
    }

    const intentHash = hashIntent(subject);
    const expStr = String(nowSec + ttlSeconds);
    const canonical = Signer.intentCanonical(this.appKey, action, expStr, intentHash);
    const mac = Signer.sign(this.#secretKey, canonical);
    return `${Signer.INTENT_PREFIX}.${this.secretId}.${expStr}.${intentHash}.${mac}`;
  }

  /**
   * Convenience one-liner using the default appKey passed to new Client(...).
   *
   * @param {unknown} token
   * @param {string} action
   * @param {{
   *   requestId?: string,
   *   clientIp?: string | null,
   *   intent?: string | null,
   *   intentHash?: string | null,
   *   signal?: AbortSignal
   * }} [options]
   * @returns {Promise<VerifyResult>}
   */
  async verifyToken(token, action, options = {}) {
    if (!this.appKey) {
      throw new CallerError('verifyToken 需要在构造 Client 时传入 appKey 选项', {
        status: 0,
        code: 'NOT_CONFIGURED',
      });
    }
    return this.verify(
      {
        appKey: this.appKey,
        token: typeof token === 'string' ? token : '',
        action,
        requestId: options.requestId ?? newRequestId(),
        clientIp: options.clientIp,
        intent: options.intent,
        intentHash: options.intentHash,
      },
      { signal: options.signal },
    );
  }

  /**
   * Verifies a single token against /v1/verify.
   *
   * @param {{
   *   appKey: string,
   *   token: unknown,
   *   action: string,
   *   requestId: string,
   *   clientIp?: string | null,
   *   intent?: string | null,
   *   intentHash?: string | null
   * }} request
   * @param {{ signal?: AbortSignal }} [options]
   * @returns {Promise<VerifyResult>}
   */
  async verify(request, options = {}) {
    if (!request || typeof request !== 'object') {
      throw new CallerError('BotGuard 请求未发送，request 必须为对象', {
        status: 0,
        code: 'INVALID_REQUEST',
      });
    }
    const resolvedIntentHash = this.#checkCallerFields(request);

    if (typeof request.token !== 'string' || !TOKEN_PATTERN.test(request.token)) {
      return VerifyResult.ofReject(VerifyResult.TOKEN_INVALID, request.requestId);
    }

    /** @type {Record<string, string>} */
    const payload = {
      app_key: request.appKey,
      token: request.token,
      action: request.action,
      request_id: request.requestId,
    };
    if (request.clientIp !== undefined && request.clientIp !== null && request.clientIp !== '') {
      payload.client_ip = request.clientIp;
    }
    if (resolvedIntentHash !== '') {
      payload.intent_hash = resolvedIntentHash;
    }
    const bodyBytes = Buffer.from(JSON.stringify(payload), 'utf8');

    for (let attempt = 0; ; attempt += 1) {
      try {
        return await this.#attempt(request, bodyBytes, options.signal);
      } catch (err) {
        const retryable =
          err instanceof UnknownResultError &&
          !err.protocol &&
          !(err instanceof ProtocolError) &&
          err.status !== 429 &&
          !options.signal?.aborted;
        if (!retryable || attempt >= this.retries) {
          throw err;
        }
      }
    }
  }

  /**
   * @param {{
   *   appKey: unknown,
   *   action: unknown,
   *   requestId: unknown,
   *   clientIp?: unknown,
   *   intent?: unknown,
   *   intentHash?: unknown
   * }} req
   * @returns {string}
   */
  #checkCallerFields(req) {
    const hasIntent = req.intent !== undefined && req.intent !== null && req.intent !== '';
    const hasIntentHash = req.intentHash !== undefined && req.intentHash !== null && req.intentHash !== '';
    /** @type {string | null} */
    let bad = null;
    let resolvedIntentHash = '';

    if (typeof req.appKey !== 'string' || !APP_KEY_PATTERN.test(req.appKey)) {
      bad = 'app_key 格式错误：应为 [A-Za-z0-9_-]，8–64 个字符';
    } else if (typeof req.action !== 'string' || !ACTION_PATTERN.test(req.action)) {
      bad = 'action 格式错误：应为 [a-z0-9_]，1–32 个字符，并由后端写死';
    } else if (typeof req.requestId !== 'string' || !REQUEST_ID_PATTERN.test(req.requestId)) {
      bad = 'request_id 格式错误：应为 [A-Za-z0-9_-]，1–64 个字符';
    } else if (
      req.clientIp !== undefined &&
      req.clientIp !== null &&
      req.clientIp !== '' &&
      !isValidClientIp(req.clientIp)
    ) {
      bad = 'client_ip 格式错误：应为合法的 IPv4 或 IPv6 地址（不含端口）';
    } else if (hasIntent && hasIntentHash) {
      bad = 'intent 与 intentHash 不能同时传入';
    } else if (hasIntent) {
      if (
        typeof req.intent !== 'string' ||
        LONE_SURROGATE_RE.test(req.intent) ||
        Buffer.byteLength(req.intent, 'utf8') > MAX_INTENT_SUBJECT_BYTES
      ) {
        bad = 'intent 格式错误：应为 1–512 字节的合法 UTF-8 字符串';
      } else {
        resolvedIntentHash = hashIntent(req.intent);
      }
    } else if (hasIntentHash) {
      if (typeof req.intentHash !== 'string' || !INTENT_HASH_PATTERN.test(req.intentHash)) {
        bad = 'intentHash 格式错误：应为 64 位小写十六进制 SHA-256';
      } else {
        resolvedIntentHash = req.intentHash;
      }
    }

    if (bad !== null) {
      const rid =
        typeof req.requestId === 'string' && REQUEST_ID_PATTERN.test(req.requestId)
          ? req.requestId
          : null;
      throw new CallerError(`BotGuard 请求未发送，${bad}`, {
        status: 0,
        code: 'INVALID_REQUEST',
        requestId: rid,
      });
    }
    return resolvedIntentHash;
  }

  /**
   * @param {{ appKey: string, action: string, requestId: string }} req
   * @param {Buffer} bodyBytes
   * @param {AbortSignal | undefined} callerSignal
   * @returns {Promise<VerifyResult>}
   */
  async #attempt(req, bodyBytes, callerSignal) {
    const nowMs = this.#now();
    const timestamp = Math.floor(nowMs / 1000);
    const headers = {
      'Content-Type': 'application/json',
      ...Signer.headers(this.secretId, this.#secretKey, bodyBytes, timestamp, Signer.newNonce()),
    };

    const ac = new AbortController();
    const timer = setTimeout(() => {
      ac.abort(new Error(`timeout after ${this.timeout}ms`));
    }, this.timeout);

    /** @type {(() => void) | null} */
    let onCallerAbort = null;
    if (callerSignal) {
      if (callerSignal.aborted) {
        clearTimeout(timer);
        throw new UnknownResultError('BotGuard 请求已取消', {
          status: 0,
          requestId: req.requestId,
          cause: callerSignal.reason ?? new Error('aborted'),
        });
      }
      onCallerAbort = () => ac.abort(callerSignal.reason ?? new Error('aborted'));
      callerSignal.addEventListener('abort', onCallerAbort, { once: true });
    }

    /** @type {Response} */
    let resp;
    try {
      resp = await this.#fetch(this.url, {
        method: 'POST',
        headers,
        body: bodyBytes,
        redirect: 'manual',
        signal: ac.signal,
      });
    } catch (err) {
      clearTimeout(timer);
      if (callerSignal && onCallerAbort) {
        callerSignal.removeEventListener('abort', onCallerAbort);
      }
      throw new UnknownResultError(
        `BotGuard 网络错误：${err instanceof Error ? err.message : String(err)}`,
        { status: 0, requestId: req.requestId, cause: err },
      );
    }

    if (resp.type === 'opaqueredirect') {
      clearTimeout(timer);
      if (callerSignal && onCallerAbort) {
        callerSignal.removeEventListener('abort', onCallerAbort);
      }
      throw new CallerError('BotGuard 返回了重定向响应，请检查 endpoint 与网关配置', {
        status: resp.status || 302,
        requestId: req.requestId,
      });
    }

    const status = resp.status;
    /** @type {{ text: string, truncated: boolean }} */
    let bodyRead;
    try {
      bodyRead = await readBoundedBody(resp);
    } catch (err) {
      throw new UnknownResultError(
        `BotGuard 读取响应失败：${err instanceof Error ? err.message : String(err)}`,
        { status, requestId: req.requestId, cause: err },
      );
    } finally {
      clearTimeout(timer);
      if (callerSignal && onCallerAbort) {
        callerSignal.removeEventListener('abort', onCallerAbort);
      }
    }

    if (bodyRead.truncated) {
      throw new ProtocolError(`BotGuard 响应体超过大小上限（HTTP ${status}）`, {
        status,
        requestId: req.requestId,
      });
    }

    /** @type {any} */
    let parsed = null;
    let isObject = false;
    try {
      parsed = JSON.parse(bodyRead.text);
      isObject = typeof parsed === 'object' && parsed !== null && !Array.isArray(parsed);
    } catch {
      isObject = false;
    }

    const code = isObject && typeof parsed.code === 'string' && parsed.code !== '' ? parsed.code : null;
    const message =
      isObject && typeof parsed.message === 'string' ? parsed.message : `HTTP ${status}`;

    if (status === 200) {
      return this.#parseOk(req, isObject ? parsed : null);
    }
    if (status === 429 || (status >= 500 && status <= 599)) {
      const retryHeader = typeof resp.headers?.get === 'function' ? resp.headers.get('retry-after') : null;
      const retryAfter = parseRetryAfter(retryHeader, this.#now());
      throw new UnknownResultError(message, {
        status,
        code,
        requestId: req.requestId,
        retryAfter,
      });
    }
    if (status >= 300 && status <= 499) {
      const errMsg =
        code === null
          ? `BotGuard 返回 HTTP ${status}，请检查 endpoint 与网关配置`
          : message;
      throw new CallerError(errMsg, {
        status,
        code,
        requestId: req.requestId,
      });
    }
    throw new ProtocolError(`BotGuard 返回了契约之外的 HTTP ${status}`, {
      status,
      code,
      requestId: req.requestId,
    });
  }

  /**
   * @param {{ appKey: string, action: string, requestId: string }} req
   * @param {Record<string, any> | null} env
   * @returns {VerifyResult}
   */
  #parseOk(req, env) {
    const data = env && env.code === 'OK' ? env.data : null;
    if (
      typeof data !== 'object' ||
      data === null ||
      Array.isArray(data) ||
      typeof data.success !== 'boolean'
    ) {
      throw new ProtocolError('BotGuard 响应格式不符合契约', {
        status: 200,
        requestId: req.requestId,
      });
    }

    if (data.success === false) {
      if (typeof data.reason !== 'string' || data.reason === '') {
        throw new ProtocolError('BotGuard 拒绝结果缺少 reason', {
          status: 200,
          requestId: req.requestId,
        });
      }
      return VerifyResult.ofReject(data.reason, req.requestId);
    }

    if (
      data.app_key !== req.appKey ||
      data.action !== req.action ||
      typeof data.verified_at !== 'number' ||
      !Number.isSafeInteger(data.verified_at)
    ) {
      throw new ProtocolError('BotGuard 通过结果与请求的 app_key/action 不符', {
        status: 200,
        requestId: req.requestId,
      });
    }

    const riskReasons = Array.isArray(data.risk_reasons)
      ? data.risk_reasons.filter((v) => typeof v === 'string')
      : [];

    return VerifyResult.ofPass({
      appKey: data.app_key,
      action: data.action,
      verifiedAt: data.verified_at,
      requestId: req.requestId,
      challengeKind: typeof data.challenge_kind === 'string' ? data.challenge_kind : null,
      riskLevel: typeof data.risk_level === 'string' ? data.risk_level : null,
      riskReasons,
      origin: typeof data.origin === 'string' ? data.origin : null,
    });
  }

  toJSON() {
    return {
      url: this.url,
      secretId: this.secretId,
      secretKey: '[REDACTED]',
      appKey: this.appKey,
      timeout: this.timeout,
      retries: this.retries,
    };
  }

  toString() {
    return `botguard.Client{url: ${this.url}, secretId: ${this.secretId}, secretKey: [REDACTED], appKey: ${this.appKey ?? ''}}`;
  }

  [inspect.custom]() {
    return `Client { url: '${this.url}', secretId: '${this.secretId}', secretKey: '[REDACTED]', appKey: ${this.appKey === null ? 'null' : `'${this.appKey}'`} }`;
  }
}

module.exports = {
  DEFAULT_TIMEOUT_MS,
  MIN_TIMEOUT_MS,
  MAX_RESPONSE_BYTES,
  DEFAULT_INTENT_TTL_SECONDS,
  MIN_INTENT_TTL_SECONDS,
  MAX_INTENT_TTL_SECONDS,
  APP_KEY_PATTERN,
  SECRET_ID_PATTERN,
  ACTION_PATTERN,
  REQUEST_ID_PATTERN,
  TOKEN_PATTERN,
  isValidClientIp,
  parseRetryAfter,
  Client,
};
