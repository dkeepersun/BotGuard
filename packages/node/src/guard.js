'use strict';

const { isIP } = require('node:net');
const {
  ACTION_PATTERN,
  APP_KEY_PATTERN,
  Client,
  isValidClientIp,
} = require('./client.js');
const { CallerError, UnknownResultError } = require('./errors.js');
const {
  REASON_ORIGIN_NOT_ALLOWED,
  REASON_VERIFY_IP_CHANGED,
  STEP_UP_DEGRADED,
  STEP_UP_FALLBACK,
  STEP_UP_HIGH_RISK,
  VerifyResult,
  isStepUp,
  newRequestId,
} = require('./result.js');

const DEFAULT_TOKEN_FIELD = 'botguard_token';
const TOKEN_HEADER = 'X-BotGuard-Token';

/**
 * Validates a normalized (lowercase, no trailing slash) origin allowlist entry:
 * exact http(s)://host[:port] or subdomain wildcard http(s)://*.host[:port].
 *
 * @param {string} pattern
 * @returns {boolean}
 */
function validOriginPattern(pattern) {
  if (typeof pattern !== 'string' || pattern === '') {
    return false;
  }
  const starCount = (pattern.match(/\*/g) ?? []).length;
  if (starCount > 1 || (starCount === 1 && !pattern.includes('://*.'))) {
    return false;
  }
  const candidate = pattern.replace('://*.', '://x.');
  let u;
  try {
    u = new URL(candidate);
  } catch {
    return false;
  }
  if (u.protocol !== 'https:' && u.protocol !== 'http:') {
    return false;
  }
  if (!u.hostname || u.username !== '' || u.password !== '' || u.search !== '' || u.hash !== '') {
    return false;
  }
  if (u.pathname !== '/') {
    return false;
  }
  // Ensure the raw input had no path component after host[:port]
  const afterScheme = candidate.slice(u.protocol.length + 2);
  if (afterScheme.includes('/') || afterScheme.includes('?') || afterScheme.includes('#') || afterScheme.includes('@')) {
    return false;
  }
  return true;
}

/**
 * Matches a gateway-reported page origin against normalized origin patterns.
 *
 * @param {readonly string[]} patterns
 * @param {string | null | undefined} origin
 * @returns {boolean}
 */
function originAllowed(patterns, origin) {
  if (typeof origin !== 'string' || origin === '') {
    return false;
  }
  const target = origin.toLowerCase();
  for (const p of patterns) {
    const idx = p.indexOf('://*.');
    if (idx === -1) {
      if (p === target) {
        return true;
      }
      continue;
    }
    const prefix = p.slice(0, idx + 3); // "https://"
    const suffix = p.slice(idx + 4);    // ".example.com[:port]"
    if (
      target.length > prefix.length + suffix.length &&
      target.startsWith(prefix) &&
      target.endsWith(suffix)
    ) {
      return true;
    }
  }
  return false;
}

/**
 * Normalizes a request-derived address (host:port, [ipv6]:port, [ipv6], %zone)
 * into a bare IP literal, or '' when empty/unparseable so malformed untrusted
 * headers never trigger a CallerError 500.
 *
 * @param {unknown} raw
 * @returns {string}
 */
function normalizeClientIp(raw) {
  if (typeof raw !== 'string') {
    return '';
  }
  let host = raw.trim();
  if (host === '' || host.includes(',')) {
    return '';
  }
  if (host.startsWith('[')) {
    const closeIdx = host.indexOf(']');
    if (closeIdx === -1) {
      return '';
    }
    const rest = host.slice(closeIdx + 1);
    if (rest !== '' && !/^:\d{1,5}$/.test(rest)) {
      return '';
    }
    host = host.slice(1, closeIdx);
  } else if (isIP(host) === 0) {
    // Possibly IPv4 host:port (single colon)
    const firstColon = host.indexOf(':');
    const lastColon = host.lastIndexOf(':');
    if (firstColon > 0 && firstColon === lastColon && /^\d{1,5}$/.test(host.slice(firstColon + 1))) {
      host = host.slice(0, firstColon);
    }
  }
  const zoneIdx = host.indexOf('%');
  if (zoneIdx !== -1) {
    host = host.slice(0, zoneIdx);
  }
  return isValidClientIp(host) ? host : '';
}

/**
 * Default response status and JSON body for a rejected token.
 *
 * @param {VerifyResult} result
 * @returns {{ status: number, body: { code: string, reason: string | null, message: string } }}
 */
function rejectResponse(result) {
  if (isStepUp(result.reason)) {
    return {
      status: 403,
      body: {
        code: 'BOTGUARD_STEP_UP',
        reason: result.reason,
        message: '需要进一步验证',
      },
    };
  }
  return {
    status: 403,
    body: {
      code: 'BOTGUARD_REJECTED',
      reason: result.reason,
      message: '人机验证未通过，请重新验证',
    },
  };
}

/**
 * Default response status, JSON body, and Retry-After seconds for an SDK error.
 *
 * @param {unknown} err
 * @returns {{ status: number, body: { code: string, message: string }, retryAfter: number | null }}
 */
function errorResponse(err) {
  if (err instanceof UnknownResultError) {
    return {
      status: 503,
      body: {
        code: 'BOTGUARD_UNAVAILABLE',
        message: '人机验证服务暂时不可用，请稍后再试',
      },
      retryAfter: err.retryAfter && err.retryAfter > 0 ? err.retryAfter : null,
    };
  }
  return {
    status: 500,
    body: {
      code: 'BOTGUARD_MISCONFIGURED',
      message: '人机验证配置错误',
    },
    retryAfter: null,
  };
}

/**
 * Extracts a header value from either a Web Standard Request or a Node/Express IncomingMessage.
 *
 * @param {any} req
 * @param {string} name
 * @returns {string}
 */
function readHeader(req, name) {
  if (!req) {
    return '';
  }
  if (req.headers && typeof req.headers.get === 'function') {
    const v = req.headers.get(name);
    return typeof v === 'string' ? v : '';
  }
  if (typeof req.get === 'function') {
    const v = req.get(name);
    if (typeof v === 'string') {
      return v;
    }
  }
  if (req.headers && typeof req.headers === 'object') {
    const v = req.headers[name.toLowerCase()] ?? req.headers[name];
    if (typeof v === 'string') {
      return v;
    }
    if (Array.isArray(v) && typeof v[0] === 'string') {
      return v[0];
    }
  }
  return '';
}

/**
 * Default token extractor supporting both Web Standard Request (without
 * consuming the original body stream, via req.clone()) and Express/Connect req.
 * Never reads URL query parameters so tokens do not leak via access logs.
 *
 * @param {any} req
 * @param {string} field
 * @returns {Promise<string>}
 */
async function defaultTokenFrom(req, field) {
  if (!req) {
    return '';
  }
  // Web Standard Request (Next.js App Router, Remix, Hono, Cloudflare Workers)
  if (req.headers && typeof req.headers.get === 'function' && typeof req.clone === 'function') {
    const contentType = (req.headers.get('content-type') ?? '').toLowerCase();
    if (
      contentType.includes('application/x-www-form-urlencoded') ||
      contentType.includes('multipart/form-data')
    ) {
      try {
        const form = await req.clone().formData();
        const val = form.get(field);
        if (typeof val === 'string' && val !== '') {
          return val;
        }
      } catch {
        // Fall back to header below
      }
    } else if (contentType.includes('application/json')) {
      try {
        const json = await req.clone().json();
        if (json && typeof json === 'object' && typeof json[field] === 'string' && json[field] !== '') {
          return json[field];
        }
      } catch {
        // Fall back to header below
      }
    }
    return readHeader(req, TOKEN_HEADER);
  }

  // Express / Connect / Fastify pre-parsed req.body (never req.query)
  if (req.body && typeof req.body === 'object' && !Buffer.isBuffer(req.body)) {
    const val = req.body[field];
    if (typeof val === 'string' && val !== '') {
      return val;
    }
  }
  return readHeader(req, TOKEN_HEADER);
}

/**
 * Sends a JSON response across Express/Connect and raw node:http ServerResponse.
 *
 * @param {any} res
 * @param {number} status
 * @param {Record<string, unknown>} body
 * @param {Record<string, string>} [headers]
 */
function sendJsonResponse(res, status, body, headers = {}) {
  for (const [k, v] of Object.entries(headers)) {
    if (typeof res.setHeader === 'function') {
      res.setHeader(k, v);
    } else if (typeof res.set === 'function') {
      res.set(k, v);
    }
  }
  if (typeof res.status === 'function' && typeof res.json === 'function') {
    res.status(status).json(body);
    return;
  }
  res.statusCode = status;
  if (typeof res.setHeader === 'function') {
    res.setHeader('Content-Type', 'application/json; charset=utf-8');
  }
  if (typeof res.end === 'function') {
    res.end(JSON.stringify(body));
  }
}

/**
 * Creates a reusable BotGuard route verifier / middleware for a fixed action.
 *
 * Dual invocation support:
 * 1. Web Standard / direct check: `const result = await guard(request)` -> `Promise<VerifyResult>`
 *    (works in Next.js Route Handlers, Remix loaders/actions, Cloudflare Workers, Hono, etc.)
 * 2. Express / Connect middleware: `app.post('/login', guard, handler)` -> `(req, res, next)`
 *    (attaches `req.botguard = result` on pass, or sends 403/500/503 JSON on reject/error)
 *
 * @param {Client} client
 * @param {string} action
 * @param {{
   *   appKey?: string,
   *   tokenField?: string,
   *   tokenFrom?: (req: any) => unknown | Promise<unknown>,
   *   clientIpFrom?: (req: any) => string | null | undefined | Promise<string | null | undefined>,
   *   requestIdFrom?: (req: any) => string | Promise<string>,
   *   resolveIntent?: (req: any) => string | null | undefined | Promise<string | null | undefined>,
   *   allowFallback?: boolean,
   *   allowDegraded?: boolean,
   *   allowHighRisk?: boolean,
   *   rejectIpChange?: boolean,
   *   allowedOrigins?: readonly string[],
   *   onReject?: (req: any, res: any, result: VerifyResult, next: Function) => unknown,
   *   onError?: (req: any, res: any, err: unknown, next: Function) => unknown,
   *   logger?: { error?: (...args: any[]) => void } | null
   * }} [options]
 */
function createGuard(client, action, options = {}) {
  if (!client || typeof client.verify !== 'function') {
    throw new TypeError('botguard: createGuard 需要有效的 Client 实例');
  }
  const appKey = options.appKey ?? client.appKey;
  if (typeof appKey !== 'string' || !APP_KEY_PATTERN.test(appKey)) {
    throw new TypeError('botguard: createGuard 需要合法的 appKey（Client options.appKey 或 createGuard options.appKey）');
  }
  if (typeof action !== 'string' || !ACTION_PATTERN.test(action)) {
    throw new TypeError('botguard: action 格式错误：应为 [a-z0-9_]，1–32 个字符');
  }

  /** @type {string[]} */
  const origins = [];
  if (options.allowedOrigins !== undefined) {
    if (!Array.isArray(options.allowedOrigins)) {
      throw new TypeError('botguard: allowedOrigins 必须为字符串数组');
    }
    for (const rawOrigin of options.allowedOrigins) {
      const normalized = String(rawOrigin).trim().toLowerCase().replace(/\/$/, '');
      if (!validOriginPattern(normalized)) {
        throw new TypeError(
          `botguard: allowedOrigins 来源格式错误：${String(rawOrigin)}（应为 https://host[:port] 或 https://*.host[:port]）`,
        );
      }
      origins.push(normalized);
    }
  }

  const tokenField =
    typeof options.tokenField === 'string' && options.tokenField !== ''
      ? options.tokenField
      : DEFAULT_TOKEN_FIELD;
  const tokenFrom =
    typeof options.tokenFrom === 'function'
      ? options.tokenFrom
      : (req) => defaultTokenFrom(req, tokenField);
  const clientIpFrom = typeof options.clientIpFrom === 'function' ? options.clientIpFrom : null;
  const requestIdFrom =
    typeof options.requestIdFrom === 'function' ? options.requestIdFrom : () => newRequestId();
  if (options.resolveIntent !== undefined && options.resolveIntent !== null && typeof options.resolveIntent !== 'function') {
    throw new TypeError('botguard: resolveIntent 必须为函数');
  }
  const resolveIntent = typeof options.resolveIntent === 'function' ? options.resolveIntent : null;

  const accept = new Set();
  if (options.allowFallback) {
    accept.add(STEP_UP_FALLBACK);
  }
  if (options.allowDegraded) {
    accept.add(STEP_UP_DEGRADED);
  }
  if (options.allowHighRisk) {
    accept.add(STEP_UP_HIGH_RISK);
  }
  const rejectIpChange = Boolean(options.rejectIpChange);
  const onReject = typeof options.onReject === 'function' ? options.onReject : null;
  const onError = typeof options.onError === 'function' ? options.onError : null;
  const logger = options.logger === undefined ? console : options.logger;

  /**
   * Verifies a Web Request or Node/Express req and applies origin, IP-change,
   * and step-up policies.
   *
   * @param {any} req
   * @returns {Promise<VerifyResult>}
   */
  async function check(req) {
    const rawToken = await tokenFrom(req);
    const token = typeof rawToken === 'string' ? rawToken : '';
    const requestId = await requestIdFrom(req);
    const rawIp = clientIpFrom ? await clientIpFrom(req) : '';
    const clientIp = normalizeClientIp(rawIp);
    const rawIntent = resolveIntent ? await resolveIntent(req) : undefined;

    const signal = req && typeof req === 'object' && req.signal instanceof AbortSignal ? req.signal : undefined;
    const res = await client.verify(
      {
        appKey,
        token,
        action,
        requestId,
        clientIp: clientIp || undefined,
        intent: rawIntent !== undefined && rawIntent !== null && rawIntent !== '' ? rawIntent : undefined,
      },
      { signal },
    );

    if (res.passed && origins.length > 0 && !originAllowed(origins, res.origin)) {
      return VerifyResult.ofReject(REASON_ORIGIN_NOT_ALLOWED, res.requestId, res);
    }
    if (res.passed && rejectIpChange && res.ipChanged()) {
      return VerifyResult.ofReject(REASON_VERIFY_IP_CHANGED, res.requestId, res);
    }
    const why = res.stepUp();
    if (why !== null && !accept.has(why)) {
      return VerifyResult.ofReject(why, res.requestId, res);
    }
    return res;
  }

  /**
   * Express / Connect middleware handler `(req, res, next)`.
   *
   * @param {any} req
   * @param {any} res
   * @param {Function} next
   * @returns {Promise<void>}
   */
  async function middleware(req, res, next) {
    try {
      const result = await check(req);
      if (!result.passed) {
        if (onReject) {
          await onReject(req, res, result, next);
          return;
        }
        const reply = rejectResponse(result);
        sendJsonResponse(res, reply.status, reply.body);
        return;
      }
      req.botguard = result;
      if (res && typeof res.locals === 'object' && res.locals !== null) {
        res.locals.botguard = result;
      }
      next();
    } catch (err) {
      if (logger && typeof logger.error === 'function') {
        if (err instanceof CallerError) {
          logger.error('botguard: 核验配置错误，请检查密钥、时钟与应用配置', { action, err });
        } else {
          logger.error('botguard: 核验结果未知，已拒绝本次请求', { action, err });
        }
      }
      if (onError) {
        await onError(req, res, err, next);
        return;
      }
      const reply = errorResponse(err);
      /** @type {Record<string, string>} */
      const extraHeaders = {};
      if (reply.retryAfter !== null) {
        extraHeaders['Retry-After'] = String(reply.retryAfter);
      }
      sendJsonResponse(res, reply.status, reply.body, extraHeaders);
    }
  }

  /**
   * Dual-mode guard callable either as `(request) => Promise<VerifyResult>`
   * or as Express/Connect `(req, res, next) => Promise<void>`.
   *
   * @param {...any} args
   */
  function guard(...args) {
    if (args.length >= 3 && typeof args[2] === 'function') {
      return middleware(args[0], args[1], args[2]);
    }
    return check(args[0]);
  }

  guard.check = check;
  guard.middleware = middleware;
  return guard;
}

module.exports = {
  DEFAULT_TOKEN_FIELD,
  TOKEN_HEADER,
  validOriginPattern,
  originAllowed,
  normalizeClientIp,
  rejectResponse,
  errorResponse,
  createGuard,
};
