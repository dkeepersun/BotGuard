// node --test packages/browser/test/*.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import crypto from 'node:crypto';
import { readFile } from 'node:fs/promises';
import { argon2id, argon2idRaw, createArgon2idScratch } from '../src/argon2id.js';
import { ALGORITHM, ALGORITHM_ARGON2ID, check, hexToBytes, proofInput, solvePuzzle } from '../src/solver.js';

const shaFixtures = JSON.parse(await readFile(new URL('../../../api/fixtures/pow-sha256-target-v1.json', import.meta.url), 'utf8'));
const argonFixtures = JSON.parse(await readFile(new URL('../../../api/fixtures/pow-argon2id-target-v1.json', import.meta.url), 'utf8'));

// The browser must accept exactly what the Go gateway accepts.
async function verify(c) {
  if (c.algorithm !== ALGORITHM && c.algorithm !== ALGORITHM_ARGON2ID) return false;
  if (!Array.isArray(c.nonces) || c.nonces.length !== c.params.puzzles) return false;
  let target;
  try {
    target = hexToBytes(c.params.target);
  } catch {
    return false;
  }
  for (let i = 0; i < c.nonces.length; i++) {
    const n = c.nonces[i];
    if (!/^(0|[1-9][0-9]{0,19})$/.test(n)) return false;
    try {
      if (!(await check(c.algorithm, c.challenge_id, i, n, target, c.params))) return false;
    } catch {
      return false;
    }
  }
  return true;
}

for (const c of shaFixtures) {
  test(`sha256 fixture: ${c.name}`, async () => {
    assert.equal(await verify(c), c.valid);
  });
}

for (const c of argonFixtures) {
  test(`argon2id fixture: ${c.name}`, async () => {
    assert.equal(await verify(c), c.valid);
  });
}

test('sha256 solver finds the same smallest nonces as the Go reference', async () => {
  const c = shaFixtures.find((f) => f.name.startsWith('solved'));
  const nonces = [];
  for (let i = 0; i < c.params.puzzles; i++) {
    nonces.push((await solvePuzzle(c.algorithm, c.challenge_id, i, c.params.target)).nonce);
  }
  assert.deepEqual(nonces, c.nonces);
});

test('argon2id solver finds the same smallest nonces as the Go reference', async () => {
  for (const c of argonFixtures.filter((f) => f.name.startsWith('solved'))) {
    const nonces = [];
    for (let i = 0; i < c.params.puzzles; i++) {
      const r = await solvePuzzle(c.algorithm, c.challenge_id, i, c.params.target, { params: c.params });
      nonces.push(r.nonce);
    }
    assert.deepEqual(nonces, c.nonces, c.name);
  }
});

test('argon2id matches RFC 9106 §5.3 and OpenSSL across memory sizes', () => {
  const password = new Uint8Array(32).fill(0x01);
  const salt = new Uint8Array(16).fill(0x02);
  const secret = new Uint8Array(8).fill(0x03);
  const associatedData = new Uint8Array(12).fill(0x04);

  const rfcTag = Buffer.from(argon2idRaw(password, salt, {
    memoryKiB: 32,
    iterations: 3,
    lanes: 4,
    tagLen: 32,
    secret,
    associatedData,
  })).toString('hex');
  assert.equal(rfcTag, '0d640df58d78766c08c037a34a8b53c9d01ef0452d75b65eb52520e96b01e659');

  const id = 'AAECAwQFBgcICQoLDA0ODw';
  const idSalt = new Uint8Array(Buffer.from(id, 'base64url'));
  const scratch = createArgon2idScratch(4096);
  const vectors = [
    [64, 1, '0', '635ac95647da6fe372191b454f3806bfa2637962380e105af7b26bda876cf418'],
    [256, 2, '17', '972e37fc8bda66b2f5595f5390f1d6b21a6463667af48fb92542c72b9060bcd7'],
    [1024, 2, '42', '3a7342c5e00d36e78cdf2fb72dd6a6f265e14f562d52cc2995fd28c98190436e'],
    [4096, 2, '7', '85e64401b3475ea7e34cdbde56e32bff5c9b9577ab05a42fd80188d3523462b7'],
  ];
  for (const [mem, passes, nonce, expectedHex] of vectors) {
    const msg = proofInput(ALGORITHM_ARGON2ID, id, 0, nonce);
    const got = Buffer.from(argon2id(msg, idSalt, mem, passes, scratch)).toString('hex');
    assert.equal(got, expectedHex, `mem=${mem} passes=${passes}`);
    if (typeof crypto.argon2Sync === 'function') {
      const want = crypto.argon2Sync('argon2id', {
        message: msg,
        nonce: idSalt,
        parallelism: 1,
        tagLength: 32,
        memory: mem,
        passes,
      }).toString('hex');
      assert.equal(got, want, `openssl cross-check mem=${mem} passes=${passes}`);
    }
  }
});

test('solver can be cancelled for both sha256 and argon2id', async () => {
  const hard = '0000000000000000000000000000000000000000000000000000000000000001';
  assert.equal(await solvePuzzle(ALGORITHM, 'x', 0, hard, { shouldStop: () => true }), null);

  let tries = 0;
  const r = await solvePuzzle(ALGORITHM_ARGON2ID, 'AAECAwQFBgcICQoLDA0ODw', 0, hard, {
    params: { memory_kib: 64, iterations: 1 },
    onAttempts: (n) => { tries += n; },
    shouldStop: () => tries >= 2,
  });
  assert.equal(r, null);
  assert.equal(tries, 2);
});
