import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { readFile } from 'node:fs/promises';
import { test } from 'node:test';

import {
  CallerError,
  Client,
  ProtocolError,
  Signer,
  UnknownResultError,
  VerifyResult,
  isCallerError,
  isProtocolError,
  isUnknownResultError,
} from '../src/index.js';

const SECRET_ID = 'key_fixture_1';
const SECRET_KEY = 's3cret-fixture-key-for-outcomes-test';

test('shared cross-language verify-outcomes-v1.json contract fixtures', async (t) => {
  const fixtureUrl = new URL('../../../api/fixtures/verify-outcomes-v1.json', import.meta.url);
  const suite = JSON.parse(await readFile(fixtureUrl, 'utf8'));
  assert.equal(suite.version, 'v1');
  assert.ok(Array.isArray(suite.cases) && suite.cases.length >= 20);

  /** @type {{ status: number, headers: Record<string, string>, body: string }} */
  let currentResponse = { status: 200, headers: {}, body: '{}' };
  let calls = 0;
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
      const ts = String(req.headers['x-bg-timestamp'] ?? '');
      const nonce = String(req.headers['x-bg-nonce'] ?? '');
      const sig = String(req.headers['x-bg-signature'] ?? '');
      const canonical = Signer.canonical('POST', '/v1/verify', Number(ts), nonce, raw);
      const signed =
        req.method === 'POST' &&
        req.url === '/v1/verify' &&
        req.headers['x-bg-secret-id'] === SECRET_ID &&
        Signer.verify(SECRET_KEY, canonical, sig);

      calls += 1;
      if (!signed) {
        res.writeHead(401, { 'Content-Type': 'application/json' });
        res.end('{"code":"UNAUTHORIZED","message":"bad test signature"}');
        return;
      }

      res.writeHead(currentResponse.status, currentResponse.headers);
      res.end(currentResponse.body);
    });
  });

  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  t.after(() => server.close());
  const addr = server.address();
  const port = typeof addr === 'object' && addr ? addr.port : 0;
  const endpoint = `http://127.0.0.1:${port}`;

  const verifyReq = {
    appKey: suite.request.app_key,
    action: suite.request.action,
    token: suite.request.token,
    requestId: suite.request.request_id,
  };

  for (const tc of suite.cases) {
    await t.test(tc.name, async () => {
      currentResponse = {
        status: tc.response.status,
        headers: tc.response.headers ?? {},
        body: tc.response.body ?? '',
      };
      calls = 0;
      redirectFollowed = false;

      const exp = tc.expect;
      const nonRetryable =
        exp.outcome === 'caller_error' ||
        (exp.outcome === 'unknown' && (exp.protocol === true || exp.status === 429));

      const client = new Client(endpoint, SECRET_ID, SECRET_KEY, {
        appKey: suite.request.app_key,
        retries: nonRetryable ? 2 : 0,
      });

      if (exp.outcome === 'passed') {
        const res = await client.verify(verifyReq);
        assert.equal(calls, 1);
        assert.equal(redirectFollowed, false);
        assert.ok(res instanceof VerifyResult);
        assert.equal(res.passed, true);
        assert.equal(res.rejected, false);
        assert.equal(res.reason, null);
        assert.equal(res.appKey, verifyReq.appKey);
        assert.equal(res.action, verifyReq.action);
        assert.equal(res.requestId, verifyReq.requestId);
        assert.equal(res.verifiedAt, exp.verified_at);
        assert.equal(res.challengeKind, exp.challenge_kind);
        assert.equal(res.riskLevel, exp.risk_level);
        assert.deepEqual([...res.riskReasons], exp.risk_reasons);
        assert.equal(res.origin, exp.origin);
        assert.equal(res.stepUp(), exp.step_up);
        assert.equal(res.ipChanged(), exp.ip_changed);
        return;
      }

      if (exp.outcome === 'rejected') {
        const res = await client.verify(verifyReq);
        assert.equal(calls, 1);
        assert.equal(redirectFollowed, false);
        assert.ok(res instanceof VerifyResult);
        assert.equal(res.passed, false);
        assert.equal(res.rejected, true);
        assert.equal(res.reason, exp.reason);
        assert.equal(res.requestId, verifyReq.requestId);
        assert.equal(res.stepUp(), null);
        assert.equal(res.ipChanged(), false);
        return;
      }

      if (exp.outcome === 'caller_error') {
        await assert.rejects(
          () => client.verify(verifyReq),
          (err) => {
            assert.ok(err instanceof CallerError);
            assert.equal(isCallerError(err), true);
            assert.equal(isUnknownResultError(err), false);
            assert.equal(isProtocolError(err), false);
            assert.equal(err.status, exp.status);
            assert.equal(err.code, exp.code);
            assert.equal(err.requestId, verifyReq.requestId);
            return true;
          },
        );
        assert.equal(calls, 1);
        assert.equal(redirectFollowed, false);
        return;
      }

      if (exp.outcome === 'unknown') {
        await assert.rejects(
          () => client.verify(verifyReq),
          (err) => {
            assert.ok(err instanceof UnknownResultError);
            assert.equal(isUnknownResultError(err), true);
            assert.equal(isCallerError(err), false);
            assert.equal(err instanceof ProtocolError, exp.protocol);
            assert.equal(isProtocolError(err), exp.protocol);
            assert.equal(err.protocol, exp.protocol);
            assert.equal(err.status, exp.status);
            assert.equal(err.code, exp.code);
            assert.equal(err.retryAfter, exp.retry_after_seconds);
            assert.equal(err.requestId, verifyReq.requestId);
            return true;
          },
        );
        assert.equal(calls, 1);
        assert.equal(redirectFollowed, false);
        return;
      }

      assert.fail(`unexpected fixture outcome: ${String(exp.outcome)}`);
    });
  }
});
