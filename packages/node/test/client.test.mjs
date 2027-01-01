import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { createRequire } from 'node:module';
import { readFile } from 'node:fs/promises';
import { test } from 'node:test';
import { inspect } from 'node:util';

import {
  CallerError,
  Client,
  MIN_TIMEOUT_MS,
  ProtocolError,
  REASON_EXACT_IP_CHANGED,
  REASON_INTENT_MISMATCH,
  REASON_IP_CHANGED,
  REASON_ORIGIN_NOT_ALLOWED,
  REASON_TOKEN_EXPIRED,
  REASON_TOKEN_INVALID,
  REASON_VERIFY_IP_CHANGED,
  STEP_UP_DEGRADED,
  STEP_UP_FALLBACK,
  STEP_UP_HIGH_RISK,
  Signer,
  TOKEN_HEADER,
  UnknownResultError,
  VerifyResult,
  createGuard,
  hashIntent,
  isCallerError,
  isProtocolError,
  isUnknownResultError,
  newRequestId,
} from '../src/index.js';

const TEST_SECRET_ID = 'key_test_1';
const TEST_SECRET_KEY = 's3cret-key-super-confidential';
const TEST_APP = 'app_test_1';

/**
 * Starts a local mock /v1/verify HTTP server that validates BG1-HMAC-SHA256
 * signatures exactly as the real gateway does.
 *
 * @param {import('node:test').TestContext} t
 * @param {(attempt: number, body: Record<string, string>, req: import('node:http').IncomingMessage, res: import('node:http').ServerResponse) => { status: number, headers?: Record<string, string>, body?: string | Buffer } | void} reply
 */
async function startGateway(t, reply) {
  /** @type {{ body: string, nonce: string, timestamp: string, signed: boolean, path: string }[]} */
  const calls = [];
  let redirectFollowed = false;

  const server = createServer((req, res) => {
    if (req.url === '/redirect-trap') {
      redirectFollowed = true;
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end('{"trap":true}');
      return;
    }

    /** @type {Buffer[]} */
    const chunks = [];
    req.on('data', (c) => chunks.push(c));
    req.on('end', () => {
      const raw = Buffer.concat(chunks);
      const secretId = String(req.headers['x-bg-secret-id'] ?? '');
      const ts = String(req.headers['x-bg-timestamp'] ?? '');
      const nonce = String(req.headers['x-bg-nonce'] ?? '');
      const sig = String(req.headers['x-bg-signature'] ?? '');

      const canonical = Signer.canonical('POST', '/v1/verify', Number(ts), nonce, raw);
      const signed =
        req.method === 'POST' &&
        req.url === '/v1/verify' &&
        secretId === TEST_SECRET_ID &&
        /^-?\d+$/.test(ts) &&
        /^[A-Za-z0-9_-]{16,64}$/.test(nonce) &&
        Signer.verify(TEST_SECRET_KEY, canonical, sig);

      calls.push({
        body: raw.toString('utf8'),
        nonce,
        timestamp: ts,
        signed,
        path: req.url ?? '',
      });

      if (!signed) {
        res.writeHead(401, { 'Content-Type': 'application/json' });
        res.end('{"code":"UNAUTHORIZED","message":"签名错误"}');
        return;
      }

      let parsed = {};
      try {
        parsed = JSON.parse(raw.toString('utf8'));
      } catch {
        parsed = {};
      }

      const out = reply(calls.length, parsed, req, res);
      if (!out) {
        return;
      }
      res.writeHead(out.status, out.headers ?? { 'Content-Type': 'application/json' });
      res.end(out.body ?? '');
    });
  });

  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  t.after(() => server.close());
  const addr = server.address();
  const port = typeof addr === 'object' && addr ? addr.port : 0;

  return {
    url: `http://127.0.0.1:${port}`,
    calls,
    wasRedirectFollowed: () => redirectFollowed,
  };
}

/**
 * @param {Record<string, string>} body
 * @param {Record<string, unknown>} [extra]
 */
function passEnvelope(body, extra = {}) {
  return JSON.stringify({
    code: 'OK',
    data: {
      success: true,
      app_key: body.app_key,
      action: body.action,
      verified_at: 1790000030,
      challenge_kind: 'slider',
      risk_level: 'medium',
      risk_reasons: ['NO_SIGNALS', 3],
      origin: 'https://m.shop.example',
      ...extra,
    },
    request_id: 'gw-req',
  });
}

test('Signer matches api/fixtures/hmac-signature-v1.json and constant-time verify', async () => {
  const fixtureUrl = new URL('../../../api/fixtures/hmac-signature-v1.json', import.meta.url);
  const fixtures = JSON.parse(await readFile(fixtureUrl, 'utf8'));
  assert.ok(Array.isArray(fixtures) && fixtures.length >= 2);

  for (const fx of fixtures) {
    const gotCanonical = Signer.canonical(fx.method, fx.path, fx.timestamp, fx.nonce, fx.body);
    assert.equal(gotCanonical, fx.canonical, `${fx.name}: canonical mismatch`);

    const gotSig = Signer.sign(fx.secret_key, gotCanonical);
    assert.equal(gotSig, fx.signature, `${fx.name}: signature mismatch`);

    assert.equal(Signer.verify(fx.secret_key, gotCanonical, fx.signature), true);
    assert.equal(Signer.verify(fx.secret_key, gotCanonical, fx.signature.toUpperCase()), false);
    assert.equal(Signer.verify(fx.secret_key, gotCanonical, '0'.repeat(64)), false);
    assert.equal(Signer.verify(fx.secret_key, gotCanonical, 'short'), false);
    assert.equal(Signer.verify('wrong-key', gotCanonical, fx.signature), false);
  }

  const nonce = Signer.newNonce();
  assert.match(nonce, /^[A-Za-z0-9_-]{32}$/);
});

test('CommonJS require interoperability shares module singletons', async () => {
  const require = createRequire(import.meta.url);
  const cjs = require('../src/index.js');
  const pkgCjs = require('@botguard/node');
  const pkgEsm = await import('@botguard/node');
  assert.equal(cjs.Client, Client);
  assert.equal(cjs.CallerError, CallerError);
  assert.equal(cjs.VerifyResult, VerifyResult);
  assert.equal(cjs.createGuard, createGuard);
  assert.equal(pkgCjs.Client, Client);
  assert.equal(pkgEsm.Client, Client);
  assert.equal(pkgEsm.CallerError, CallerError);
});

test('Client verify pass, older gateway response, and rejected reasons', async (t) => {
  const gw = await startGateway(t, (_n, b) => ({ status: 200, body: passEnvelope(b) }));
  const client = new Client(`${gw.url}/`, TEST_SECRET_ID, TEST_SECRET_KEY, { appKey: TEST_APP });

  const res = await client.verify({
    appKey: TEST_APP,
    token: 'bgt1.app.x',
    action: 'login',
    requestId: 'r-1',
  });
  assert.equal(res.passed, true);
  assert.equal(res.rejected, false);
  assert.equal(res.reason, null);
  assert.equal(res.appKey, TEST_APP);
  assert.equal(res.action, 'login');
  assert.equal(res.requestId, 'r-1');
  assert.equal(res.verifiedAt, 1790000030);
  assert.equal(res.challengeKind, 'slider');
  assert.equal(res.riskLevel, 'medium');
  assert.deepEqual(res.riskReasons, ['NO_SIGNALS']);
  assert.equal(res.origin, 'https://m.shop.example');
  assert.equal(res.stepUp(), null);
  assert.equal(res.ipChanged(), false);
  assert.equal(gw.calls.length, 1);
  assert.equal(gw.calls[0].signed, true);
  assert.equal(
    gw.calls[0].body,
    '{"app_key":"app_test_1","token":"bgt1.app.x","action":"login","request_id":"r-1"}',
  );
  assert.equal(res.toJSON().verified_at, 1790000030);

  // Older gateway omitting optional risk fields
  const oldGw = await startGateway(t, (_n, b) => ({
    status: 200,
    body: JSON.stringify({
      code: 'OK',
      data: { success: true, app_key: b.app_key, action: 'login', verified_at: 1 },
    }),
  }));
  const oldRes = await new Client(oldGw.url, TEST_SECRET_ID, TEST_SECRET_KEY).verify({
    appKey: TEST_APP,
    token: 'tok',
    action: 'login',
    requestId: 'r-old',
  });
  assert.equal(oldRes.passed, true);
  assert.equal(oldRes.challengeKind, null);
  assert.equal(oldRes.riskLevel, null);
  assert.deepEqual(oldRes.riskReasons, []);
  assert.equal(oldRes.origin, null);

  // Known and unknown future reject reasons
  for (const reason of [REASON_TOKEN_EXPIRED, 'SOME_FUTURE_REASON']) {
    const rejGw = await startGateway(t, () => ({
      status: 200,
      body: JSON.stringify({ code: 'OK', data: { success: false, reason } }),
    }));
    const rejRes = await new Client(rejGw.url, TEST_SECRET_ID, TEST_SECRET_KEY).verify({
      appKey: TEST_APP,
      token: 'tok',
      action: 'login',
      requestId: 'r-rej',
    });
    assert.equal(rejRes.passed, false);
    assert.equal(rejRes.rejected, true);
    assert.equal(rejRes.reason, reason);
  }
});

test('Local validation rejects malformed caller fields and tokens before sending', async (t) => {
  const gw = await startGateway(t, () => ({ status: 200, body: '{}' }));
  const client = new Client(gw.url, TEST_SECRET_ID, TEST_SECRET_KEY, { appKey: TEST_APP });

  for (const badToken of ['', null, undefined, 42, 'has space', '中文', 'a'.repeat(257)]) {
    const res = await client.verify({
      appKey: TEST_APP,
      token: badToken,
      action: 'login',
      requestId: 'r-1',
    });
    assert.equal(res.passed, false);
    assert.equal(res.rejected, true);
    assert.equal(res.reason, REASON_TOKEN_INVALID);
  }

  const badRequests = [
    { appKey: 'short', token: 'tok', action: 'login', requestId: 'r-1', expectRid: 'r-1' },
    { appKey: TEST_APP, token: 'tok', action: 'Login', requestId: 'r-1', expectRid: 'r-1' },
    { appKey: TEST_APP, token: 'tok', action: 'login', requestId: 'bad id', expectRid: null },
  ];
  for (const r of badRequests) {
    await assert.rejects(
      () => client.verify(r),
      (err) => {
        assert.ok(isCallerError(err));
        assert.equal(err.status, 0);
        assert.equal(err.code, 'INVALID_REQUEST');
        assert.equal(err.requestId, r.expectRid);
        return true;
      },
    );
  }

  assert.equal(gw.calls.length, 0);
});

test('client_ip omission when empty, valid IPv4/IPv6 signing, and malformed local rejection', async (t) => {
  for (const ip of ['203.0.113.5', '2001:db8::1', '::ffff:203.0.113.5']) {
    let seenIp = '';
    const gw = await startGateway(t, (_n, b) => {
      seenIp = b.client_ip;
      return {
        status: 200,
        body: passEnvelope(b, { risk_level: 'low', risk_reasons: ['VERIFY_IP_CHANGED'] }),
      };
    });
    const client = new Client(gw.url, TEST_SECRET_ID, TEST_SECRET_KEY, { appKey: TEST_APP });
    const res = await client.verifyToken('tok', 'login', { clientIp: ip });
    assert.equal(res.passed, true);
    assert.equal(seenIp, ip);
    assert.equal(res.ipChanged(), true);
    assert.equal(res.stepUp(), null);
  }

  // Empty / undefined / null clientIp MUST omit client_ip completely
  const gw = await startGateway(t, (_n, b) => ({ status: 200, body: passEnvelope(b) }));
  const client = new Client(gw.url, TEST_SECRET_ID, TEST_SECRET_KEY, { appKey: TEST_APP });
  for (const emptyIp of [undefined, null, '']) {
    await client.verifyToken('tok', 'login', { clientIp: emptyIp });
  }
  for (const call of gw.calls) {
    assert.equal(call.body.includes('client_ip'), false, `unexpected client_ip in ${call.body}`);
  }

  // Malformed non-empty clientIp fails locally as CallerError(INVALID_REQUEST)
  const unusedGw = await startGateway(t, () => ({ status: 200, body: '{}' }));
  const strictClient = new Client(unusedGw.url, TEST_SECRET_ID, TEST_SECRET_KEY, { appKey: TEST_APP });
  for (const badIp of [
    'not-an-ip',
    '203.0.113.5:8080',
    '[2001:db8::1]',
    '[2001:db8::1]:443',
    '203.0.113.0/24',
    ' 203.0.113.5',
    '203.0.113.5 ',
    'fe80::1%en0',
    '1'.repeat(65),
  ]) {
    await assert.rejects(
      () =>
        strictClient.verify({
          appKey: TEST_APP,
          token: 'bad token too',
          action: 'login',
          requestId: 'r-1',
          clientIp: badIp,
        }),
      (err) => {
        assert.ok(err instanceof CallerError);
        assert.equal(err.status, 0);
        assert.equal(err.code, 'INVALID_REQUEST');
        assert.equal(err.requestId, 'r-1');
        return true;
      },
    );
  }
  assert.equal(unusedGw.calls.length, 0);
});

test('HTTP redirects and 4xx (except 429) throw CallerError without following or retrying', async (t) => {
  for (const status of [301, 302, 307, 308]) {
    const gw = await startGateway(t, () => ({
      status,
      headers: { Location: '/redirect-trap' },
      body: '',
    }));
    const client = new Client(gw.url, TEST_SECRET_ID, TEST_SECRET_KEY, {
      appKey: TEST_APP,
      retries: 3,
    });
    await assert.rejects(
      () => client.verifyToken('tok', 'login'),
      (err) => {
        assert.ok(err instanceof CallerError);
        assert.equal(err.status, status);
        return true;
      },
    );
    assert.equal(gw.wasRedirectFollowed(), false, `redirect ${status} must not be followed`);
    assert.equal(gw.calls.length, 1);
  }

  for (const tc of [
    { status: 400, body: '{"code":"INVALID_REQUEST","message":"bad"}', code: 'INVALID_REQUEST' },
    { status: 401, body: '{"code":"UNAUTHORIZED","message":"bad sig"}', code: 'UNAUTHORIZED' },
    { status: 403, body: '{"code":"APP_FORBIDDEN","message":"disabled"}', code: 'APP_FORBIDDEN' },
    { status: 409, body: '{"code":"IDEMPOTENCY_CONFLICT","message":"conflict"}', code: 'IDEMPOTENCY_CONFLICT' },
    { status: 404, body: '<html>nginx</html>', code: null },
  ]) {
    const gw = await startGateway(t, () => ({ status: tc.status, body: tc.body }));
    const client = new Client(gw.url, TEST_SECRET_ID, TEST_SECRET_KEY, {
      appKey: TEST_APP,
      retries: 3,
    });
    await assert.rejects(
      () => client.verifyToken('tok', 'login'),
      (err) => {
        assert.ok(isCallerError(err));
        assert.equal(isUnknownResultError(err), false);
        assert.equal(err.status, tc.status);
        assert.equal(err.code, tc.code);
        return true;
      },
    );
    assert.equal(gw.calls.length, 1);
  }
});

test('Retries 5xx with fresh nonce/signature and identical body, parses Retry-After, never retries 429', async (t) => {
  const gw = await startGateway(t, (n, b) => {
    if (n < 3) {
      return { status: 503, body: '{"code":"UNAVAILABLE","message":"redis down"}' };
    }
    return { status: 200, body: passEnvelope(b) };
  });
  const client = new Client(gw.url, TEST_SECRET_ID, TEST_SECRET_KEY, {
    appKey: TEST_APP,
    retries: 2,
  });
  const res = await client.verify({
    appKey: TEST_APP,
    token: 'tok',
    action: 'login',
    requestId: 'stable-rid-1',
  });
  assert.equal(res.passed, true);
  assert.equal(gw.calls.length, 3);
  assert.notEqual(gw.calls[0].nonce, gw.calls[1].nonce);
  assert.notEqual(gw.calls[1].nonce, gw.calls[2].nonce);
  assert.equal(gw.calls[0].body, gw.calls[1].body);
  assert.equal(gw.calls[1].body, gw.calls[2].body);

  // 503 with delay-seconds Retry-After and retries=0
  const gw503 = await startGateway(t, () => ({
    status: 503,
    headers: { 'Content-Type': 'application/json', 'Retry-After': '7' },
    body: '{"code":"UNAVAILABLE","message":"down"}',
  }));
  await assert.rejects(
    () => new Client(gw503.url, TEST_SECRET_ID, TEST_SECRET_KEY, { appKey: TEST_APP }).verifyToken('tok', 'login'),
    (err) => {
      assert.ok(isUnknownResultError(err));
      assert.equal(err.protocol, false);
      assert.equal(err.status, 503);
      assert.equal(err.code, 'UNAVAILABLE');
      assert.equal(err.retryAfter, 7);
      return true;
    },
  );

  // 429 with HTTP-date Retry-After is never retried even with retries=3
  const fixedNowMs = 1790000000 * 1000;
  const httpDate = new Date(fixedNowMs + 60_000).toUTCString();
  const gw429 = await startGateway(t, () => ({
    status: 429,
    headers: { 'Content-Type': 'application/json', 'Retry-After': httpDate },
    body: '{"code":"RATE_LIMITED","message":"slow down"}',
  }));
  const client429 = new Client(gw429.url, TEST_SECRET_ID, TEST_SECRET_KEY, {
    appKey: TEST_APP,
    retries: 3,
    now: () => fixedNowMs,
  });
  await assert.rejects(
    () => client429.verifyToken('tok', 'login'),
    (err) => {
      assert.ok(err instanceof UnknownResultError);
      assert.equal(err.status, 429);
      assert.equal(err.code, 'RATE_LIMITED');
      assert.equal(err.retryAfter, 60);
      return true;
    },
  );
  assert.equal(gw429.calls.length, 1);
});

test('Protocol errors and oversized (>64 KiB) responses throw ProtocolError without retry', async (t) => {
  const protocolCases = [
    { name: 'not json', status: 200, body: () => 'ok' },
    { name: 'missing success', status: 200, body: () => '{"code":"OK","data":{}}' },
    { name: 'missing reason', status: 200, body: () => '{"code":"OK","data":{"success":false}}' },
    { name: 'wrong code', status: 200, body: () => '{"code":"ERR","data":{"success":true}}' },
    {
      name: 'mismatched action',
      status: 200,
      body: (b) => passEnvelope(b, { action: 'signup' }),
    },
    {
      name: 'mismatched app_key',
      status: 200,
      body: (b) => passEnvelope(b, { app_key: 'app_other_9' }),
    },
    {
      name: 'float verified_at',
      status: 200,
      body: (b) => passEnvelope(b, { verified_at: 1.5 }),
    },
    {
      name: 'string success',
      status: 200,
      body: () => '{"code":"OK","data":{"success":"true"}}',
    },
    {
      name: 'oversized >64 KiB',
      status: 200,
      body: () => `{"x":"${'a'.repeat(70 * 1024)}"}`,
    },
    { name: 'unexpected 204', status: 204, body: () => '' },
  ];

  for (const tc of protocolCases) {
    const gw = await startGateway(t, (_n, b) => ({ status: tc.status, body: tc.body(b) }));
    const client = new Client(gw.url, TEST_SECRET_ID, TEST_SECRET_KEY, {
      appKey: TEST_APP,
      retries: 3,
    });
    await assert.rejects(
      () => client.verifyToken('tok', 'login'),
      (err) => {
        assert.ok(isProtocolError(err), `${tc.name}: expected ProtocolError, got ${err}`);
        assert.ok(isUnknownResultError(err));
        assert.equal(err.protocol, true);
        return true;
      },
    );
    assert.equal(gw.calls.length, 1, `${tc.name}: must not retry protocol error`);
  }
});

test('Network errors, timeouts, and secretKey redaction', async (t) => {
  // Timeout floor and prompt abort on slow server
  const slowGw = await startGateway(t, (_n, _b, _req, res) => {
    const timer = setTimeout(() => {
      res.writeHead(200);
      res.end('{}');
    }, 2000);
    t.after(() => clearTimeout(timer));
  });
  const fastClient = new Client(slowGw.url, TEST_SECRET_ID, TEST_SECRET_KEY, {
    appKey: TEST_APP,
    timeout: 1,
  });
  assert.equal(fastClient.timeout, MIN_TIMEOUT_MS);
  const started = Date.now();
  await assert.rejects(
    () => fastClient.verifyToken('tok', 'login'),
    (err) => {
      assert.ok(err instanceof UnknownResultError);
      assert.equal(err.status, 0);
      assert.equal(err.protocol, false);
      return true;
    },
  );
  assert.ok(Date.now() - started < 1500);

  // Secret redaction across inspect, JSON, toString, and keys
  for (const repr of [
    inspect(fastClient),
    JSON.stringify(fastClient),
    String(fastClient),
    Object.values(fastClient).join(','),
  ]) {
    assert.equal(repr.includes(TEST_SECRET_KEY), false, `secret leaked in: ${repr}`);
  }
  assert.equal(inspect(fastClient).includes('[REDACTED]'), true);
  assert.equal(JSON.stringify(fastClient).includes('[REDACTED]'), true);

  // Constructor validation and unconfigured verifyToken
  assert.throws(() => new Client('https://x.example', '', 'k'), TypeError);
  assert.throws(() => new Client('x.example', 'id', 'k'), TypeError);
  const noApp = new Client('https://x.example', 'id', 'k');
  await assert.rejects(
    () => noApp.verifyToken('tok', 'login'),
    (err) => err instanceof CallerError && err.code === 'NOT_CONFIGURED',
  );
  assert.match(newRequestId(), /^[0-9a-f-]{36}$/);
});

test('createGuard supports Web Standard Request (without consuming body) and Express/Connect middleware', async (t) => {
  const gw = await startGateway(t, (_n, b) => {
    if (b.token !== 'good-tok') {
      return { status: 200, body: '{"code":"OK","data":{"success":false,"reason":"TOKEN_EXPIRED"}}' };
    }
    return { status: 200, body: passEnvelope(b) };
  });
  const client = new Client(gw.url, TEST_SECRET_ID, TEST_SECRET_KEY, { appKey: TEST_APP });
  const guard = createGuard(client, 'login', { logger: null });

  // 1. Web Standard Request (form-urlencoded): downstream handler can still read formData()
  const webFormReq = new Request('https://app.example/login?botguard_token=query-ignored', {
    method: 'POST',
    headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
    body: new URLSearchParams({ username: 'alice', botguard_token: 'good-tok' }),
  });
  const webRes = await guard(webFormReq);
  assert.equal(webRes.passed, true);
  const downstreamForm = await webFormReq.formData();
  assert.equal(downstreamForm.get('username'), 'alice');

  // 2. Web Standard Request (JSON body)
  const webJsonReq = new Request('https://app.example/login', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ username: 'bob', botguard_token: 'good-tok' }),
  });
  assert.equal((await guard(webJsonReq)).passed, true);
  assert.equal((await webJsonReq.json()).username, 'bob');

  // 3. Query string token is never read
  const queryOnlyReq = new Request('https://app.example/login?botguard_token=good-tok', {
    method: 'POST',
  });
  const queryRes = await guard(queryOnlyReq);
  assert.equal(queryRes.passed, false);
  assert.equal(queryRes.reason, REASON_TOKEN_INVALID);

  // 4. Express / Connect middleware pass & reject & error
  const passReq = { body: { botguard_token: 'good-tok' }, headers: {} };
  const passResObj = {
    locals: {},
    statusCode: 200,
    payload: null,
    status(c) {
      this.statusCode = c;
      return this;
    },
    json(b) {
      this.payload = b;
    },
  };
  let nextCalled = false;
  await guard(passReq, passResObj, () => {
    nextCalled = true;
  });
  assert.equal(nextCalled, true);
  assert.equal(passReq.botguard?.passed, true);
  assert.equal(passResObj.locals.botguard?.passed, true);

  const rejReq = { headers: { [TOKEN_HEADER.toLowerCase()]: 'expired-tok' } };
  const rejResObj = {
    statusCode: 200,
    payload: null,
    status(c) {
      this.statusCode = c;
      return this;
    },
    json(b) {
      this.payload = b;
    },
  };
  nextCalled = false;
  await guard(rejReq, rejResObj, () => {
    nextCalled = true;
  });
  assert.equal(nextCalled, false);
  assert.equal(rejResObj.statusCode, 403);
  assert.deepEqual(rejResObj.payload, {
    code: 'BOTGUARD_REJECTED',
    reason: 'TOKEN_EXPIRED',
    message: '人机验证未通过，请重新验证',
  });

  // Error handling in Express middleware (503 Retry-After and 500 misconfigured)
  const errGw = await startGateway(t, () => ({
    status: 503,
    headers: { 'Content-Type': 'application/json', 'Retry-After': '9' },
    body: '{"code":"UNAVAILABLE"}',
  }));
  const errGuard = createGuard(
    new Client(errGw.url, TEST_SECRET_ID, TEST_SECRET_KEY, { appKey: TEST_APP }),
    'login',
    { logger: null },
  );
  const rawRes = {
    statusCode: 0,
    headers: {},
    rawBody: '',
    setHeader(k, v) {
      this.headers[k] = v;
    },
    end(s) {
      this.rawBody = s;
    },
  };
  await errGuard({ body: { botguard_token: 'tok' } }, rawRes, () => {});
  assert.equal(rawRes.statusCode, 503);
  assert.equal(rawRes.headers['Retry-After'], '9');
  assert.equal(JSON.parse(rawRes.rawBody).code, 'BOTGUARD_UNAVAILABLE');
});

test('createGuard step-up, allowedOrigins, clientIpFrom normalization, and rejectIpChange', async (t) => {
  // Step-up priority and allow* overrides
  const stepCases = [
    {
      extra: { challenge_kind: 'fallback', risk_level: 'high', risk_reasons: ['CAPACITY_DEGRADED'] },
      reason: STEP_UP_FALLBACK,
      opt: { allowFallback: true, allowDegraded: true, allowHighRisk: true },
    },
    {
      extra: { challenge_kind: 'invisible', risk_level: 'low', risk_reasons: ['CAPACITY_DEGRADED'] },
      reason: STEP_UP_DEGRADED,
      opt: { allowDegraded: true },
    },
    {
      extra: { challenge_kind: 'spatial', risk_level: 'high', risk_reasons: ['WEBDRIVER'] },
      reason: STEP_UP_HIGH_RISK,
      opt: { allowHighRisk: true },
    },
  ];
  for (const tc of stepCases) {
    const gw = await startGateway(t, (_n, b) => ({ status: 200, body: passEnvelope(b, tc.extra) }));
    const client = new Client(gw.url, TEST_SECRET_ID, TEST_SECRET_KEY, { appKey: TEST_APP });

    const strict = createGuard(client, 'login', { logger: null });
    const held = await strict({ body: { botguard_token: 'tok' } });
    assert.equal(held.passed, false);
    assert.equal(held.reason, tc.reason);
    assert.equal(held.challengeKind, tc.extra.challenge_kind);

    // Express middleware responds with BOTGUARD_STEP_UP
    let status = 0;
    let body = null;
    await strict(
      { body: { botguard_token: 'tok' } },
      {
        status(c) {
          status = c;
          return this;
        },
        json(b) {
          body = b;
        },
      },
      () => {},
    );
    assert.equal(status, 403);
    assert.equal(body.code, 'BOTGUARD_STEP_UP');
    assert.equal(body.reason, tc.reason);

    const relaxed = createGuard(client, 'login', { ...tc.opt, logger: null });
    assert.equal((await relaxed({ body: { botguard_token: 'tok' } })).passed, true);
  }

  // allowedOrigins exact and subdomain wildcard matching
  const originCases = new Map([
    ['https://shop.example.com', true],
    ['https://a.example.org', true],
    ['https://a.b.example.org', true],
    ['https://example.org', false],
    ['https://evil-example.org', false],
    ['https://a.example.org.evil.cn', false],
    ['http://a.example.org', false],
    ['https://a.example.org:8443', false],
    ['', false],
  ]);
  for (const [origin, want] of originCases.entries()) {
    const gw = await startGateway(t, (_n, b) => ({
      status: 200,
      body: passEnvelope(b, { risk_level: 'low', origin: origin || undefined }),
    }));
    const client = new Client(gw.url, TEST_SECRET_ID, TEST_SECRET_KEY, { appKey: TEST_APP });
    const guard = createGuard(client, 'login', {
      allowedOrigins: ['https://shop.example.com', ' HTTPS://*.Example.org/ '],
      logger: null,
    });
    const res = await guard({ body: { botguard_token: 'tok' } });
    assert.equal(res.passed, want, `origin ${JSON.stringify(origin)}`);
    if (!want) {
      assert.equal(res.reason, REASON_ORIGIN_NOT_ALLOWED);
    }
  }

  for (const badOrigin of [
    'shop.example.com',
    'https://',
    'https://a.com/path',
    'https://*.*.a.com',
    'https://a*.com',
    '*',
    'ftp://a.com',
  ]) {
    const dummyClient = new Client('https://x.example', 'id', 'k', { appKey: TEST_APP });
    assert.throws(() => createGuard(dummyClient, 'login', { allowedOrigins: [badOrigin] }), TypeError);
  }

  // clientIpFrom normalization + rejectIpChange
  const ipNormCases = [
    ['203.0.113.9', '203.0.113.9'],
    ['203.0.113.9:54321', '203.0.113.9'],
    ['2001:db8::7', '2001:db8::7'],
    ['[2001:db8::7]:8443', '2001:db8::7'],
    ['[2001:db8::7]', '2001:db8::7'],
    ['[fe80::1%lo0]:1234', 'fe80::1'],
    ['', undefined],
    ['unknown', undefined],
    ['203.0.113.1, 198.51.100.2', undefined],
  ];
  for (const [raw, want] of ipNormCases) {
    let seenBody = {};
    const gw = await startGateway(t, (_n, b) => {
      seenBody = b;
      return { status: 200, body: passEnvelope(b) };
    });
    const guard = createGuard(
      new Client(gw.url, TEST_SECRET_ID, TEST_SECRET_KEY, { appKey: TEST_APP }),
      'login',
      { clientIpFrom: () => raw, logger: null },
    );
    const res = await guard({ body: { botguard_token: 'tok' } });
    assert.equal(res.passed, true);
    assert.equal(seenBody.client_ip, want, `raw IP ${JSON.stringify(raw)}`);
  }

  assert.equal(REASON_EXACT_IP_CHANGED, 'EXACT_IP_CHANGED');
  assert.equal(VerifyResult.EXACT_IP_CHANGED, 'EXACT_IP_CHANGED');
  for (const ipReason of [REASON_IP_CHANGED, REASON_EXACT_IP_CHANGED, REASON_VERIFY_IP_CHANGED]) {
    const gw = await startGateway(t, (_n, b) => ({
      status: 200,
      body: passEnvelope(b, { risk_reasons: [ipReason] }),
    }));
    const client = new Client(gw.url, TEST_SECRET_ID, TEST_SECRET_KEY, { appKey: TEST_APP });
    const allowDefault = createGuard(client, 'login', { logger: null });
    assert.equal((await allowDefault({ body: { botguard_token: 'tok' } })).passed, true);

    const strictIp = createGuard(client, 'login', { rejectIpChange: true, logger: null });
    const held = await strictIp({ body: { botguard_token: 'tok' } });
    assert.equal(held.passed, false);
    assert.equal(held.reason, REASON_VERIFY_IP_CHANGED);
    assert.deepEqual(held.riskReasons, [ipReason]);
  }
});

test('bgi1 intent ticket fixtures (api/fixtures/intent-ticket-v1.json) and signIntent edge cases', async () => {
  assert.equal(REASON_INTENT_MISMATCH, 'INTENT_MISMATCH');
  assert.equal(VerifyResult.INTENT_MISMATCH, 'INTENT_MISMATCH');

  const fixtureUrl = new URL('../../../api/fixtures/intent-ticket-v1.json', import.meta.url);
  const suite = JSON.parse(await readFile(fixtureUrl, 'utf8'));
  assert.equal(suite.version, 'v1');
  assert.equal(suite.scheme, Signer.INTENT_SCHEME);
  assert.equal(suite.prefix, Signer.INTENT_PREFIX);
  assert.ok(Array.isArray(suite.cases) && suite.cases.length >= 15);

  for (const tc of suite.cases) {
    const client = new Client('https://botguard.example.com', tc.secret_id, tc.secret_key, {
      appKey: tc.app_key,
      now: () => tc.now * 1000,
    });
    if (tc.valid) {
      const gotHash = hashIntent(tc.subject);
      assert.equal(gotHash, tc.intent_hash, `${tc.name}: hashIntent`);
      assert.equal(Client.hashIntent(tc.subject), tc.intent_hash);

      const gotCanon = Signer.intentCanonical(tc.app_key, tc.action, tc.exp, gotHash);
      assert.equal(gotCanon, tc.canonical, `${tc.name}: canonical`);
      assert.equal(Signer.sign(tc.secret_key, gotCanon), tc.mac, `${tc.name}: mac`);

      const gotTicket = client.signIntent(tc.action, tc.subject, {
        ttlSeconds: tc.ttl_seconds,
        now: tc.now,
      });
      assert.equal(gotTicket, tc.ticket, `${tc.name}: signIntent`);

      // Also verify Date and Client clock fallback
      const viaClock = client.signIntent(tc.action, tc.subject, { ttlSeconds: tc.ttl_seconds });
      assert.equal(viaClock, tc.ticket, `${tc.name}: signIntent via Client clock`);
    } else {
      assert.throws(
        () =>
          client.signIntent(tc.action, tc.subject, {
            ttlSeconds: tc.ttl_seconds,
            now: tc.now,
          }),
        (err) => {
          assert.ok(isCallerError(err), `${tc.name}: expected CallerError, got ${err}`);
          assert.equal(err.status, 0);
          assert.equal(err.code, tc.error_code);
          return true;
        },
      );
    }
  }

  // Default ttlSeconds = 300, Date object now, lone surrogate rejection, missing appKey, short secretId
  const c = new Client('https://botguard.example.com', TEST_SECRET_ID, TEST_SECRET_KEY, {
    appKey: TEST_APP,
  });
  const defaultTicket = c.signIntent('login', 'user:alice@example.com', {
    now: new Date(1790000000 * 1000),
  });
  assert.equal(defaultTicket.startsWith(`bgi1.${TEST_SECRET_ID}.1790000300.`), true);

  for (const badSubject of ['', null, 42, '\ud800', 'a'.repeat(513), '意'.repeat(171)]) {
    assert.throws(
      () => hashIntent(badSubject),
      (err) => isCallerError(err) && err.code === 'INVALID_REQUEST',
    );
  }
  const noApp = new Client('https://botguard.example.com', TEST_SECRET_ID, TEST_SECRET_KEY);
  assert.throws(
    () => noApp.signIntent('login', 'alice'),
    (err) => isCallerError(err) && err.code === 'INVALID_REQUEST',
  );
  const badSid = new Client('https://botguard.example.com', 'short', TEST_SECRET_KEY, {
    appKey: TEST_APP,
  });
  assert.throws(
    () => badSid.signIntent('login', 'alice'),
    (err) => isCallerError(err) && err.code === 'INVALID_REQUEST',
  );
});

test('/v1/verify intent & intentHash serialization, omission, HMAC signing, local validation, and createGuard resolveIntent', async (t) => {
  const subject = '订单:2026-手机-13800138000';
  const wantHash = hashIntent(subject);

  // 1. Raw intent hashed locally, raw PII omitted, body HMAC-signed
  const gw = await startGateway(t, (_n, b) => ({ status: 200, body: passEnvelope(b) }));
  const client = new Client(gw.url, TEST_SECRET_ID, TEST_SECRET_KEY, { appKey: TEST_APP });

  const res1 = await client.verifyToken('tok', 'login', { intent: subject });
  assert.equal(res1.passed, true);
  assert.equal(gw.calls[0].signed, true);
  assert.equal(gw.calls[0].body.includes('13800138000'), false);
  assert.equal(JSON.parse(gw.calls[0].body).intent_hash, wantHash);
  assert.equal(JSON.parse(gw.calls[0].body).intent, undefined);

  // 2. Pre-hashed intentHash serialized & signed
  const res2 = await client.verify({
    appKey: TEST_APP,
    token: 'tok',
    action: 'login',
    requestId: 'r-hash',
    intentHash: wantHash,
  });
  assert.equal(res2.passed, true);
  assert.equal(gw.calls[1].signed, true);
  assert.equal(JSON.parse(gw.calls[1].body).intent_hash, wantHash);

  // 3. Unset intent / intentHash (undefined, null, '') MUST completely omit intent_hash
  for (const emptyVal of [undefined, null, '']) {
    await client.verifyToken('tok', 'login', { intent: emptyVal, intentHash: emptyVal });
  }
  for (const call of gw.calls.slice(2)) {
    assert.equal(call.body.includes('intent_hash'), false, `unexpected intent_hash in ${call.body}`);
    assert.equal(call.body.includes('intent'), false, `unexpected intent in ${call.body}`);
  }

  // 4. Local CallerError(INVALID_REQUEST) validation before any network call
  const unusedGw = await startGateway(t, () => ({ status: 200, body: '{}' }));
  const strictClient = new Client(unusedGw.url, TEST_SECRET_ID, TEST_SECRET_KEY, { appKey: TEST_APP });
  const badInputs = [
    { intent: 'alice', intentHash: wantHash },
    { intent: 'a'.repeat(513) },
    { intent: '意'.repeat(171) },
    { intent: '\ud800' },
    { intent: 123 },
    { intentHash: wantHash.toUpperCase() },
    { intentHash: 'abc123' },
    { intentHash: ` ${wantHash}` },
    { intentHash: 'g'.repeat(64) },
    { intentHash: 123 },
  ];
  for (const bad of badInputs) {
    await assert.rejects(
      () =>
        strictClient.verify({
          appKey: TEST_APP,
          token: 'bad token too',
          action: 'login',
          requestId: 'r-1',
          ...bad,
        }),
      (err) => {
        assert.ok(err instanceof CallerError);
        assert.equal(err.status, 0);
        assert.equal(err.code, 'INVALID_REQUEST');
        assert.equal(err.requestId, 'r-1');
        return true;
      },
    );
  }
  assert.equal(unusedGw.calls.length, 0);

  // 5. createGuard resolveIntent (both Web Standard Request and Express middleware)
  const guardGw = await startGateway(t, (_n, b) => {
    if (b.intent_hash !== hashIntent('user:alice@example.com')) {
      return { status: 200, body: '{"code":"OK","data":{"success":false,"reason":"INTENT_MISMATCH"}}' };
    }
    return { status: 200, body: passEnvelope(b) };
  });
  const guardClient = new Client(guardGw.url, TEST_SECRET_ID, TEST_SECRET_KEY, { appKey: TEST_APP });
  const intentGuard = createGuard(guardClient, 'login', {
    logger: null,
    resolveIntent: async (req) => {
      if (req && typeof req.clone === 'function') {
        const json = await req.clone().json();
        return json.email ? `user:${json.email}` : '';
      }
      return req?.body?.email ? `user:${req.body.email}` : '';
    },
  });

  const webPass = new Request('https://app.example/login', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ email: 'alice@example.com', botguard_token: 'tok' }),
  });
  assert.equal((await intentGuard(webPass)).passed, true);
  assert.equal((await webPass.json()).email, 'alice@example.com');

  const expressMismatchRes = {
    statusCode: 200,
    payload: null,
    status(c) {
      this.statusCode = c;
      return this;
    },
    json(b) {
      this.payload = b;
    },
  };
  let nextRan = false;
  await intentGuard(
    { body: { email: 'bob@example.com', botguard_token: 'tok' } },
    expressMismatchRes,
    () => {
      nextRan = true;
    },
  );
  assert.equal(nextRan, false);
  assert.equal(expressMismatchRes.statusCode, 403);
  assert.equal(expressMismatchRes.payload.code, 'BOTGUARD_REJECTED');
  assert.equal(expressMismatchRes.payload.reason, REASON_INTENT_MISMATCH);
});
